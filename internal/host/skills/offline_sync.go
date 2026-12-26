package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/processlock"
)

func init() { host.Register("sync", offlineSyncMain) }

const (
	offlinePushBatch  = 50  // the server's per-request maximum
	offlinePullLimit  = 200 // records per pull page
	offlinePullPages  = 1000
	offlineSyncWait   = 50 * time.Second // past the 45 seconds the server gives a request, so its own answer comes back
	offlineRefreshGap = 2 * time.Minute  // opportunistic refresh at most this often
)

// offlineSyncInterval is ARKISM_SYNC_INTERVAL: the stdio router's periodic sync.
// The default is off. A router that is online already refreshes the cache
// after a successful call (at most every offlineRefreshGap), which keeps it
// warm while it is used; a timer would add a request from every open agent
// session even when nothing is used, and nothing changes offline anyway.
// Set e.g. ARKISM_SYNC_INTERVAL=15m to also sync while idle (at least 1m).
func offlineSyncInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("ARKISM_SYNC_INTERVAL"))
	if raw == "" || raw == "0" || raw == "off" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0
	}
	return max(d, time.Minute)
}

// offlineSyncReport is what one sync did.
type offlineSyncReport struct {
	Pushed, Applied, Duplicate, Conflicts, Rejected, Retry int
	Sending                                                bool // another arkism process is sending the queue
	Memories, Skills, Tombstones, Pages                    int
	Cacheable                                              bool
	Cursor                                                 string
}

// syncNoToken: the token file of the queued writes cannot be read.
type syncNoToken struct{ error }

// syncRefused is a status the server answered a sync request with.
type syncRefused struct{ routerRefusal }

func (e syncRefused) Error() string {
	return fmt.Sprintf("sync refused: http_%d", int(e.routerRefusal))
}

// syncRequest calls the server outside the tool path (never the offline write
// capture): GET when payload is nil. A transport failure is routerUnreachable.
func syncRequest(ctx context.Context, base, path string, payload any, tokenFile string) (map[string]any, error) {
	tok, err := readToken(tokenFile)
	if err != nil {
		return nil, syncNoToken{err}
	}
	method, body := http.MethodGet, io.Reader(nil)
	if payload != nil {
		raw, err := host.Dumps(payload, host.DumpOpts{NoASCII: true})
		if err != nil {
			return nil, err
		}
		method, body = http.MethodPost, strings.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, offlineSyncWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Arkism-Transport", "mcp")
	req.Header.Set("Content-Type", "application/json")
	res, err := host.DoJSON(http.DefaultClient, req)
	if code := host.HTTPCode(err); code != 0 {
		return nil, syncRefused{routerRefusal(code)}
	}
	if err != nil {
		return nil, routerUnreachable("Arkism request failed")
	}
	return res, nil
}

// offlineNodeID names this computer to the server (origin_node) without its host name.
func offlineNodeID() (string, error) {
	path := filepath.Join(offlineSyncDir, "node-id")
	if raw, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(raw)) != "" {
		return strings.TrimSpace(string(raw)), nil
	}
	if err := os.MkdirAll(offlineSyncDir, 0o700); err != nil {
		return "", err
	}
	id := "node-" + randHex(8)
	return id, os.WriteFile(path, []byte(id+"\n"), 0o600)
}

// runOfflineSync pushes the queued writes, then pulls changes into the cache.
// The pull cursor moves only together with the page it answered, in one
// SQLite transaction, so a failed apply pulls the same page again next time.
func runOfflineSync(reset bool) (offlineSyncReport, error) {
	rep := offlineSyncReport{}
	adoptOldQueues()
	db, err := openOfflineDB(true)
	if err != nil {
		return rep, err
	}
	defer db.close()
	if reset {
		if err := db.purge(); err != nil {
			return rep, err
		}
	}
	pushErr := pushOffline(context.Background(), db, &rep)
	if isRouterUnreachable(pushErr) || routerBusy(pushErr) {
		return rep, pushErr
	}
	if err := pullOffline(db, &rep); err != nil { // a refused write does not keep the cache old
		return rep, errors.Join(pushErr, err)
	}
	return rep, errors.Join(pushErr, keepOfflineSpaceTools(db, rep.Cacheable))
}

// pushOffline sends the queue, one process at a time: agents run several routers over one queue.
func pushOffline(ctx context.Context, db *offlineDB, rep *offlineSyncReport) error {
	if n, err := db.countPending(); err != nil || n == 0 {
		return err
	}
	unlock, err := processlock.Acquire(db.path + ".push")
	if err != nil {
		rep.Sending = true
		return nil
	}
	defer unlock()
	pending, err := db.pending()
	if err != nil || len(pending) == 0 {
		return err
	}
	node, err := offlineNodeID()
	if err != nil {
		return err
	}
	var refused []error
	for len(pending) > 0 {
		var batch []offlineMutation
		if batch, pending, err = nextPushBatch(db, pending); err != nil {
			return errors.Join(append(refused, err)...)
		}
		if len(batch) == 0 {
			continue
		}
		err := pushOfflineBatch(ctx, db, node, batch, rep)
		if err == nil {
			continue
		}
		code, next := pushFailure(err)
		if code != "" && ctx.Err() == nil {
			for _, m := range batch {
				_ = db.retryLater(m.MutationID, code)
			}
		}
		if refused = append(refused, err); !next {
			break
		}
	}
	return errors.Join(refused...)
}

// nextPushBatch takes the next writes that go out together, in queue order: one run of one token (skill usage is
// recorded under the agent token). The server makes the last save of a checkpoint the current one, so a save_work
// waits for the next batch, or the next try, while an earlier save of the same checkpoint is still queued.
func nextPushBatch(db *offlineDB, pending []offlineMutation) (batch, rest []offlineMutation, err error) {
	saves := map[string]bool{}
	for i, m := range pending {
		if len(batch) == offlinePushBatch || len(batch) > 0 && m.TokenFile != batch[0].TokenFile {
			return batch, pending[i:], nil
		}
		if m.Kind == "save_work" {
			payload, err := host.Loads(m.Payload)
			if err != nil {
				return nil, nil, err
			}
			id := str(asMap(payload)["id"])
			if saves[id] {
				return batch, pending[i:], nil
			}
			if waits, err := db.saveQueued(id, m.Seq); err != nil {
				return nil, nil, err
			} else if waits {
				continue
			}
			saves[id] = true
		}
		batch = append(batch, m)
	}
	return batch, nil, nil
}

// pushFailure is the short code of a batch that did not go out ("" for a fault of this computer), and whether the
// next batch may still: a refusal is about this batch or its token, a server that is away or busy is about all.
func pushFailure(err error) (code string, next bool) {
	var noToken syncNoToken
	status := host.HTTPCode(err)
	switch {
	case errors.As(err, &noToken):
		return "token_unreadable", true
	case status != 0:
		return fmt.Sprintf("http_%d", status), !routerBusy(err) && status != http.StatusTooManyRequests
	case isRouterUnreachable(err):
		return "no_answer", false
	}
	return "", false
}

func pushOfflineBatch(ctx context.Context, db *offlineDB, node string, batch []offlineMutation, rep *offlineSyncReport) error {
	mutations := make([]any, 0, len(batch))
	for _, m := range batch {
		payload, err := host.Loads(m.Payload)
		if err != nil {
			return err
		}
		item := host.Obj{{Key: "mutation_id", Value: m.MutationID}, {Key: "kind", Value: m.Kind}, {Key: "payload", Value: payload}}
		if m.BaseRevision != nil {
			item.Set("base_revision", *m.BaseRevision)
		}
		mutations = append(mutations, item)
	}
	res, err := syncRequest(ctx, db.base, "/v1/sync/push", host.Obj{{Key: "scope", Value: db.scope}, {Key: "origin_node", Value: node}, {Key: "mutations", Value: mutations}}, batch[0].TokenFile)
	if err != nil {
		return err
	}
	rep.Pushed += len(batch)
	for _, raw := range asList(res["results"]) {
		if err := settleOffline(db, asMap(raw), rep); err != nil {
			return err
		}
	}
	return nil
}

func settleOffline(db *offlineDB, r map[string]any, rep *offlineSyncReport) error {
	id, status, reason := str(r["mutation_id"]), str(r["status"]), str(r["reason"])
	if status == "duplicate" && r["original_status"] == "rejected" { // refused by a push whose answer never came
		status, reason = "rejected", "refused_before"
	}
	switch {
	case status == "rejected" && truthy(r["retryable"]):
		rep.Retry++
		return db.retryLater(id, reason)
	case status == "rejected":
		rep.Rejected++
	case status == "applied":
		rep.Applied++
	case status == "duplicate":
		rep.Duplicate++
	case status == "conflict_recorded":
		rep.Conflicts++
	default:
		return fmt.Errorf("sync: unknown push status %q", status)
	}
	return db.settle(id, status, reason)
}

func pullOffline(db *offlineDB, rep *offlineSyncReport) error {
	cursor, err := db.cursor()
	if err != nil {
		return err
	}
	hub, _ := newRouterClient() // seeds load_skill's own offline cache; nil leaves it alone
	for rep.Pages < offlinePullPages {
		page, err := syncRequest(context.Background(), db.base, "/v1/sync/pull?"+scopeQueryAll()+"&cursor="+url.QueryEscape(cursor)+"&limit="+fmt.Sprint(offlinePullLimit), nil, routerTokenFile)
		if err != nil {
			return err
		}
		next := str(page["next_cursor"])
		if next == "" {
			return errors.New("sync: the server answered no cursor")
		}
		if err := db.tx(func() error { return applyOfflinePage(db, hub, page, next, rep) }); err != nil {
			return err
		}
		rep.Pages++
		cursor, rep.Cursor = next, next
		if !truthy(page["more"]) {
			return nil
		}
	}
	return errors.New("sync: too many pages; run arkism sync again")
}

// applyOfflinePage keeps one pull page and its cursor (inside the caller's transaction).
func applyOfflinePage(db *offlineDB, hub *hubClient, page map[string]any, next string, rep *offlineSyncReport) error {
	rep.Cacheable = page["cacheable"] == true
	var err error
	if !rep.Cacheable { // an encrypted space: its plaintext never stays on this computer
		err = dropOfflineRecords(db, hub)
	} else if err = keepOfflineRecords(db, hub, page, rep); err == nil {
		err = applyOfflineTombstones(db, hub, asList(page["tombstones"]), rep)
	}
	if err != nil {
		return err
	}
	return db.setCursor(next)
}

func dropOfflineRecords(db *offlineDB, hub *hubClient) error {
	if err := dropOfflineSkills(db, hub); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM memories`, `DELETE FROM skills`} {
		if err := db.exec(q); err != nil {
			return err
		}
	}
	return nil
}

func keepOfflineRecords(db *offlineDB, hub *hubClient, page map[string]any, rep *offlineSyncReport) error {
	for _, raw := range asList(page["memories"]) {
		if err := db.putMemory(asMap(raw)); err != nil {
			return err
		}
		rep.Memories++
	}
	for _, raw := range asList(page["skills"]) {
		item := asMap(raw)
		if hub != nil && hub.resolveCheckItem(item, "") != nil {
			continue // a skill whose content does not match its hash is not kept
		}
		if err := db.putSkill(item); err != nil {
			return err
		}
		rep.Skills++
	}
	return nil
}

func applyOfflineTombstones(db *offlineDB, hub *hubClient, tombstones []any, rep *offlineSyncReport) error {
	for _, raw := range tombstones {
		t := asMap(raw)
		id, query := str(t["id"]), ""
		switch str(t["collection"]) {
		case "memories":
			query = `DELETE FROM memories WHERE id=?`
		case "skills":
			query = `DELETE FROM skills WHERE skill_id=?`
			if hub != nil {
				hub.discard(id + "@latest-approved")
			}
		default:
			continue
		}
		if err := db.exec(query, id); err != nil {
			return err
		}
		rep.Tombstones++
	}
	return nil
}

func dropOfflineSkills(db *offlineDB, hub *hubClient) error {
	if hub == nil {
		return nil
	}
	rows, err := db.rows("skills")
	for _, r := range rows {
		hub.discard(str(r.body["skill_id"]) + "@latest-approved")
	}
	return err
}

var (
	offlineSyncMu   sync.Mutex // one sync of this process at a time
	offlineLastMu   sync.Mutex
	offlineLastSync time.Time
)

// backgroundOfflineSync syncs unless another sync of this process runs; errors
// are left for the next attempt (an unreachable server is the normal case).
func backgroundOfflineSync() {
	if !offlineSyncMu.TryLock() {
		return
	}
	defer offlineSyncMu.Unlock()
	_, _ = runOfflineSync(false)
}

// noteRouterOnline sends the queued writes and refreshes an existing cache (at most every
// offlineRefreshGap) in the background after a call reached the server; without a cache it does nothing.
func noteRouterOnline() {
	path, err := offlineCachePath()
	if err != nil {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	offlineSend.noteOnline()
	offlineLastMu.Lock()
	due := time.Since(offlineLastSync) >= offlineRefreshGap
	if due {
		offlineLastSync = time.Now()
	}
	offlineLastMu.Unlock()
	if due {
		go backgroundOfflineSync()
	}
}

// startOfflineSync turns the offline cache on for the stdio router, starts the sender of the
// write queue, and the periodic sync when ARKISM_SYNC_INTERVAL asks for one. stop ends the sender.
func startOfflineSync() (stop func()) {
	routerOffline = true
	offlineSend, stop = startOfflineSender()
	every := offlineSyncInterval()
	if every <= 0 {
		return stop
	}
	go func() {
		backgroundOfflineSync()
		for range time.Tick(every) {
			backgroundOfflineSync()
		}
	}()
	return stop
}

// useAppConnection points a sync run by hand at the Arkism of the desktop app, which otherwise only the agents it
// starts are told about. Settings of this command win.
func useAppConnection() {
	_, url := host.LookupClientSetting("ARKISM_URL")
	_, token := host.LookupClientSetting("ARKISM_TOKEN_FILE")
	app, ok := host.LocalApp()
	if url || token || !ok {
		return
	}
	routerBaseURL, routerTokenFile = app.URL, app.TokenFile
	agentTokenFile = host.Env("ARKISM_AGENT_TOKEN_FILE", app.TokenFile)
	for key, value := range map[string]string{"ARKISM_WORKSPACE": app.Scope.WorkspaceID, "ARKISM_PROJECT": app.Scope.ProjectID, "ARKISM_USER": app.Scope.UserID} {
		if value != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, value)
		}
	}
}

func offlineSyncMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	reset, forget := false, false
	for _, a := range args {
		switch a {
		case "--reset":
			reset = true
		case "--clear-rejected":
			forget = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "usage: arkism sync [--reset] [--clear-rejected]\n\nSends the writes queued while Arkism was unreachable or busy, then pulls changed memories and approved skills into this computer's offline cache. A running MCP router sends its queue by itself; this sends it now.\n--reset drops the cached records first and pulls everything again (the queue is kept).\n--clear-rejected forgets the writes the server refused.\nARKISM_SYNC_INTERVAL (for example 15m) also syncs the MCP router periodically; it is off by default.")
			return 0
		default:
			fmt.Fprintln(stderr, "usage: arkism sync [--reset] [--clear-rejected]")
			return 2
		}
	}
	useAppConnection()
	offlineSyncMu.Lock()
	rep, err := runOfflineSync(reset)
	offlineSyncMu.Unlock()
	othersErr := pushOtherQueues(context.Background(), &rep)
	fmt.Fprintf(stdout, "pushed %d (applied %d, duplicate %d, conflict %d, rejected %d, retry later %d)\n",
		rep.Pushed, rep.Applied, rep.Duplicate, rep.Conflicts, rep.Rejected, rep.Retry)
	if rep.Sending {
		fmt.Fprintln(stdout, "a running agent session is sending the queue now")
	}
	refusedErr := showRejected(stdout, forget)
	if err = errors.Join(err, othersErr, refusedErr); err != nil {
		fmt.Fprintln(stderr, "arkism sync: "+err.Error())
		return 1
	}
	if !rep.Cacheable {
		fmt.Fprintln(stdout, "this space is not cached offline (encrypted); the local copy was removed")
	}
	fmt.Fprintf(stdout, "pulled %d memories, %d skills, %d removals in %d pages\n", rep.Memories, rep.Skills, rep.Tombstones, rep.Pages)
	return 0
}
