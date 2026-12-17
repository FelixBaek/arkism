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
)

func init() { host.Register("sync", offlineSyncMain) }

const (
	offlinePushBatch  = 50  // the server's per-request maximum
	offlinePullLimit  = 200 // records per pull page
	offlinePullPages  = 1000
	offlineSyncWait   = 30 * time.Second
	offlineRefreshGap = 2 * time.Minute // opportunistic refresh at most this often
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
	Rejections                                             []string
	Memories, Skills, Tombstones, Pages                    int
	Cacheable                                              bool
	Cursor                                                 string
}

// syncRequest calls the server outside the tool path (never the offline write
// capture): GET when payload is nil. A transport failure is routerUnreachable.
func syncRequest(path string, payload any, tokenFile string) (map[string]any, error) {
	tok, err := readToken(tokenFile)
	if err != nil {
		return nil, err
	}
	method, body := http.MethodGet, io.Reader(nil)
	if payload != nil {
		raw, err := host.Dumps(payload, host.DumpOpts{NoASCII: true})
		if err != nil {
			return nil, err
		}
		method, body = http.MethodPost, strings.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), offlineSyncWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(routerBaseURL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Arkism-Transport", "mcp")
	req.Header.Set("Content-Type", "application/json")
	res, err := host.DoJSON(http.DefaultClient, req)
	if code := host.HTTPCode(err); code != 0 {
		return nil, fmt.Errorf("sync refused: http_%d", code)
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
	if err := pushOffline(db, &rep); err != nil {
		return rep, err
	}
	if err := pullOffline(db, &rep); err != nil {
		return rep, err
	}
	return rep, keepOfflineSpaceTools(db, rep.Cacheable)
}

func pushOffline(db *offlineDB, rep *offlineSyncReport) error {
	pending, err := db.pending()
	if err != nil || len(pending) == 0 {
		return err
	}
	node, err := offlineNodeID()
	if err != nil {
		return err
	}
	// Writes go in queue order, in runs of one token (skill usage is recorded under the agent token).
	for start := 0; start < len(pending); {
		end := start + 1
		for end < len(pending) && end-start < offlinePushBatch && pending[end].TokenFile == pending[start].TokenFile {
			end++
		}
		if err := pushOfflineBatch(db, node, pending[start:end], rep); err != nil {
			return err
		}
		start = end
	}
	return nil
}

func pushOfflineBatch(db *offlineDB, node string, batch []offlineMutation, rep *offlineSyncReport) error {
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
	res, err := syncRequest("/v1/sync/push", host.Obj{{Key: "scope", Value: host.Scope()}, {Key: "origin_node", Value: node}, {Key: "mutations", Value: mutations}}, batch[0].TokenFile)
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
	switch {
	case status == "rejected" && truthy(r["retryable"]):
		rep.Retry++
		return db.retryLater(id, reason)
	case status == "rejected":
		rep.Rejected++
		rep.Rejections = append(rep.Rejections, id+": "+reason)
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
		page, err := syncRequest("/v1/sync/pull?"+scopeQueryAll()+"&cursor="+url.QueryEscape(cursor)+"&limit="+fmt.Sprint(offlinePullLimit), nil, routerTokenFile)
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

// noteRouterOnline refreshes an existing cache (and sends queued writes) in the
// background after a call reached the server; without a cache it does nothing.
func noteRouterOnline() {
	path, err := offlineCachePath()
	if err != nil {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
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

// startOfflineSync turns the offline cache on for the stdio router and starts
// the periodic sync when ARKISM_SYNC_INTERVAL asks for one.
func startOfflineSync() {
	routerOffline = true
	every := offlineSyncInterval()
	if every <= 0 {
		return
	}
	go func() {
		backgroundOfflineSync()
		for range time.Tick(every) {
			backgroundOfflineSync()
		}
	}()
}

func offlineSyncMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	reset := false
	for _, a := range args {
		switch a {
		case "--reset":
			reset = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "usage: arkism sync [--reset]\n\nSends the writes queued while Arkism was unreachable, then pulls changed memories and approved skills into this computer's offline cache.\n--reset drops the cached records first and pulls everything again (the queue is kept).\nARKISM_SYNC_INTERVAL (for example 15m) also syncs the MCP router periodically; it is off by default.")
			return 0
		default:
			fmt.Fprintln(stderr, "usage: arkism sync [--reset]")
			return 2
		}
	}
	offlineSyncMu.Lock()
	rep, err := runOfflineSync(reset)
	offlineSyncMu.Unlock()
	fmt.Fprintf(stdout, "pushed %d (applied %d, duplicate %d, conflict %d, rejected %d, retry later %d)\n",
		rep.Pushed, rep.Applied, rep.Duplicate, rep.Conflicts, rep.Rejected, rep.Retry)
	for _, r := range rep.Rejections {
		fmt.Fprintln(stdout, "  rejected "+r)
	}
	if err != nil {
		fmt.Fprintln(stderr, "arkism sync: "+err.Error())
		return 1
	}
	if !rep.Cacheable {
		fmt.Fprintln(stdout, "this space is not cached offline (encrypted); the local copy was removed")
	}
	fmt.Fprintf(stdout, "pulled %d memories, %d skills, %d removals in %d pages\n", rep.Memories, rep.Skills, rep.Tombstones, rep.Pages)
	return 0
}
