package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/buildinfo"
	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

func init() { host.Register("replay-deletions", replayMain) }

// replay deletes again, on a restored database, what the old server's list says was deleted: a backup
// brings back everything deleted after it was taken. It talks to memoryd --recovery, where a memory, a
// candidate, a source and a work record are each deleted on a route of their own.
type replay struct {
	base, token string
	execute     bool
	unchecked   bool           // the owner vouches that list and server belong together
	deleted     map[string]int // per collection; in a preview, what would be deleted
	gone        int            // not in the backup, or deleted there already
	expired     int            // session originals past their date
	open        int            // what this run could not do
	asked       map[string]bool
	failed      map[string]bool // scopes where a deletion failed before the backup: what it locked looks gone
	stderr      io.Writer
}

// privacyTargets are the kinds a privacy deletion takes, with the collection they count under and the
// key of the repeated request (memoryd --inspect-restored-recovery finds it by that form).
var privacyTargets = map[string]struct{ collection, key string }{
	"source_event":    {"sources", "restore-source-"},
	"work_checkpoint": {"work_checkpoints", "restore-work-"},
	"trace":           {"execution_traces", "restore-request-"},
	"subject":         {"subjects", "restore-request-"},
}

var recoveryClient = &http.Client{
	Timeout:       2 * time.Minute,
	Transport:     &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func replayMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flags("replay-deletions", stderr)
	input := fs.String("input", "", "the old server's deletion list: memoryd --export-recovery-snapshot, or the answer of POST /v1/deletions/export")
	base := fs.String("url", host.BaseURL, "address of memoryd --recovery on the restored database")
	tokenFile := fs.String("token-file", host.TokenFile, "the owner's token of the time of the backup")
	execute := fs.Bool("execute", false, "delete instead of previewing")
	unchecked := fs.Bool("no-identity-check", false, "go on although the list or the server does not say which database it belongs to")
	if code := parse(fs, args, "input"); code >= 0 {
		return code
	}
	r := &replay{base: strings.TrimRight(*base, "/"), execute: *execute, unchecked: *unchecked, deleted: map[string]int{}, asked: map[string]bool{}, failed: map[string]bool{}, stderr: stderr}
	if err := r.run(*input, *tokenFile); err != nil {
		fmt.Fprintln(stderr, "replay-deletions:", err)
		return 1
	}
	fmt.Fprintln(stdout, host.MustDumps(r.result(), host.DumpOpts{}))
	if r.open > 0 {
		return 1
	}
	return 0
}

func (r *replay) run(input, tokenFile string) error {
	lists, identity, err := readDeletionLists(input)
	if err != nil {
		return err
	}
	if identity == "" && !r.unchecked {
		return fmt.Errorf("%s does not say which database it comes from; nothing was deleted. If you know that it is the list of the server this backup was made of, run this again with --no-identity-check", input)
	}
	token, err := os.ReadFile(tokenFile)
	if err != nil {
		return err
	}
	r.token = strings.TrimSpace(string(token))
	if err := r.connect(identity, 30*time.Second); err != nil {
		return err
	}
	spaces, err := r.spaces()
	if err != nil {
		return err
	}
	for _, list := range lists {
		space := list.Scope["workspace_id"] + "/" + list.Scope["project_id"]
		if held, said := spaces[space]; !held {
			if !said && namesDeletions(list) {
				spaces[space] = false
				r.notDone("the restored database has no space %s that this token opens, so its deletions are left out. If you renamed the space after the backup, repeat the rename (guide/backup-restore.md, step 4) and run this again. If you made it after the backup, there is nothing to do. Otherwise let the token into it with memory-principal (guide/principal-tokens.md)", space)
			}
			continue
		}
		if err := r.replayList(list); err != nil {
			return err
		}
	}
	return nil
}

func namesDeletions(list memory.DeletionLedger) bool {
	return len(list.Targets) > 0 || list.PrivacyRequests != nil &&
		slices.ContainsFunc(*list.PrivacyRequests, func(request memory.RecoveryPrivacyRequest) bool { return request.State != "cancelled" })
}

func (r *replay) result() host.Obj {
	mode, count := "preview", "to_delete"
	if r.execute {
		mode, count = "execute", "deleted"
	}
	found := host.Obj{}
	for _, collection := range []string{"memories", "memory_candidates", "sources", "work_checkpoints", "execution_traces", "subjects"} {
		found.Set(collection, r.deleted[collection])
	}
	return host.Obj{{Key: "mode", Value: mode}, {Key: count, Value: found}, {Key: "already_gone", Value: r.gone},
		{Key: "expired_sessions", Value: r.expired}, {Key: "not_done", Value: r.open}}
}

// readDeletionLists reads the list of every scope (with the identity of its database) or of one scope.
func readDeletionLists(path string) ([]memory.DeletionLedger, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var all struct {
		memory.RecoverySnapshot
		RestoredIdentity string `json:"restored_identity"`
	}
	var one memory.DeletionLedger
	if json.Unmarshal(raw, &all) != nil || json.Unmarshal(raw, &one) != nil {
		return nil, "", fmt.Errorf("%s is not a deletion list", path)
	}
	switch {
	case all.RestoredIdentity != "":
		return nil, "", fmt.Errorf("%s is the list of a restored database; the list of the old one is needed (memoryd --export-recovery-snapshot)", path)
	case all.SourceIdentity != "" && all.Ledgers != nil:
		return all.Ledgers, all.SourceIdentity, nil
	case one.Scope != nil && one.Targets != nil:
		return []memory.DeletionLedger{one}, "", nil
	}
	return nil, "", fmt.Errorf("%s is not a deletion list", path)
}

// connect waits for the recovery API and refuses any other server: deletions may only be repeated on
// the restored database that the list belongs to, and it is not open to anyone else yet.
func (r *replay) connect(identity string, wait time.Duration) error {
	if u, err := url.Parse(r.base); err != nil || u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return fmt.Errorf("--url %s: memoryd --recovery listens on this computer only (http://127.0.0.1:PORT)", r.base)
	}
	var health buildinfo.Health
	for deadline := time.Now().Add(wait); ; time.Sleep(500 * time.Millisecond) {
		response, err := recoveryClient.Get(r.base + "/healthz")
		if err == nil {
			err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&health)
			_ = response.Body.Close()
		}
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no answer at %s; start memoryd --recovery on the restored database first", r.base)
		}
	}
	if health.Status != "recovery" {
		return fmt.Errorf("the server at %s is not memoryd --recovery; nothing was deleted", r.base)
	}
	if identity == "" {
		return nil
	}
	restored, err := r.call(http.MethodGet, "/recovery-identity", nil)
	if host.HTTPCode(err) == http.StatusServiceUnavailable {
		if r.unchecked {
			return nil
		}
		return fmt.Errorf("the server at %s cannot say which database it holds; nothing was deleted. Check its MEMORY_DATABASE_URL and use the memoryd that came with this arkism. If you know that the list belongs to that database, run this again with --no-identity-check", r.base)
	}
	if err != nil {
		return err
	}
	if restored["restored_identity"] != identity {
		return errors.New("the list comes from another Arkism database than the restored one; nothing was deleted")
	}
	return nil
}

// spaces asks which spaces the restored database holds for this token. The backup knows a space that was
// renamed since by its old name, and nothing may be written under the new one: a rename needs a free name.
func (r *replay) spaces() (map[string]bool, error) {
	answer, err := r.call(http.MethodGet, "/recovery-spaces", nil)
	if err != nil && host.HTTPCode(err) != http.StatusUnauthorized {
		return nil, fmt.Errorf("the server at %s does not name its spaces; use the memoryd that came with this arkism: %w", r.base, err)
	}
	spaces := map[string]bool{}
	list, _ := answer["spaces"].([]any)
	for _, item := range list {
		space, _ := item.(map[string]any)
		spaces[fmt.Sprint(space["workspace_id"], "/", space["project_id"])] = true
	}
	if len(spaces) == 0 {
		return nil, errors.New("the token is not accepted: it opens no space of the restored database, which knows the tokens of the time of the backup")
	}
	return spaces, nil
}

// replayList repeats the deletions of one scope. Memories go before the sources they came from, which
// would lock them.
func (r *replay) replayList(list memory.DeletionLedger) error {
	for _, target := range list.Targets {
		switch target.Collection {
		case "memories", "memory_candidates":
			if err := r.deleteRecord(list.Scope, target.Collection, target.ID); err != nil {
				return err
			}
		case "sources", "work_checkpoints": // below
		default:
			r.notDone("%s %s: this arkism cannot delete that kind; use the version of the old server", target.Collection, target.ID)
		}
	}
	if list.PrivacyRequests != nil {
		if err := r.repeatRequests(list.Scope, *list.PrivacyRequests); err != nil {
			return err
		}
	}
	for _, target := range list.Targets {
		var err error
		switch target.Collection {
		case "sources":
			err = r.ask(list.Scope, "source_event", target.ID)
		case "work_checkpoints":
			err = r.ask(list.Scope, "work_checkpoint", target.ID)
		}
		if err != nil {
			return err
		}
	}
	return r.expireSessions(list.Scope)
}

// deleteRecord repeats the deletion of a memory or of a suggestion. A memory approved after the backup is
// still a suggestion there, under the same id and with the same text.
func (r *replay) deleteRecord(scope map[string]string, collection, id string) error {
	key := askKey(scope, collection, id)
	if r.asked[key] {
		return nil
	}
	r.asked[key] = true
	path := "/v1/" + collection + "/" + url.PathEscape(id)
	record, err := r.call(http.MethodGet, path+scopeQuery(scope), nil)
	if err == nil && r.execute {
		_, err = r.call(http.MethodDelete, path, map[string]any{"scope": scope, "expected_revision": record["revision"]})
	}
	if collection == "memories" && host.HTTPCode(err) == http.StatusNotFound {
		return r.deleteRecord(scope, "memory_candidates", id)
	}
	return r.count(collection, id, scope, err)
}

// repeatRequests repeats the privacy deletions of one scope. Those that the restored database knows are
// looked at first: a later request for the same record adds nothing to one that the server finishes.
func (r *replay) repeatRequests(scope map[string]string, requests []memory.RecoveryPrivacyRequest) error {
	var again []memory.RecoveryPrivacyRequest
	for _, request := range requests {
		known, err := r.knownRequest(scope, request)
		if err != nil {
			return err
		}
		if !known && request.State != "cancelled" {
			again = append(again, request)
		}
	}
	for _, request := range again {
		if request.LegalHoldStatus == "held" {
			r.notDone("%s in %s is on legal hold and was not repeated: ask for it again and put it on hold when the API runs, before you start the worker", request.ID, scopeName(scope))
			continue
		}
		for _, id := range request.TargetIDs {
			if err := r.ask(scope, request.TargetType, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// knownRequest tells whether the restored database holds a privacy deletion, because it was asked for
// before the backup. The server finishes such a one by itself, but not one that failed: a later request for
// the same record has to be repeated then. A legal hold is the owner's to set and to release: the recovery
// API can do neither.
func (r *replay) knownRequest(scope map[string]string, request memory.RecoveryPrivacyRequest) (bool, error) {
	answer, err := r.call(http.MethodGet, "/v1/privacy/deletions/"+url.PathEscape(request.ID)+scopeQuery(scope), nil)
	if host.HTTPCode(err) == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return true, r.count(request.TargetType, request.ID, scope, err)
	}
	restored, _ := answer["privacy_deletion"].(map[string]any)
	if restored["state"] == "failed" {
		r.failed[scopeName(scope)] = true
		return request.State == "failed", nil
	}
	for _, id := range request.TargetIDs {
		r.asked[askKey(scope, request.TargetType, id)] = true
	}
	switch held, there := restored["legal_hold_status"] == "held", request.LegalHoldStatus == "held"; {
	case held && !there:
		r.notDone("%s in %s is still on legal hold here, and the old server has released it since the backup: release the hold when the API runs, and the worker finishes the deletion", request.ID, scopeName(scope))
	case there && !held:
		r.notDone("%s in %s was put on legal hold after the backup: put it on hold again when the API runs, before you start the worker", request.ID, scopeName(scope))
	}
	return true, nil
}

// ask requests one privacy deletion under a stable key, so a second run does not ask twice.
func (r *replay) ask(scope map[string]string, targetType, id string) error {
	key := askKey(scope, targetType, id)
	if r.asked[key] {
		return nil
	}
	r.asked[key] = true
	target := privacyTargets[targetType]
	if targetType == "source_event" && !(r.execute && r.failed[scopeName(scope)]) { // the only kind the recovery API can look up
		if _, err := r.call(http.MethodGet, "/v1/sources/"+url.PathEscape(id)+scopeQuery(scope), nil); err != nil {
			return r.count(target.collection, id, scope, err)
		}
	}
	var err error
	if r.execute {
		_, err = r.call(http.MethodPost, "/v1/privacy/deletions", map[string]any{"scope": scope, "target_type": targetType, "target_ids": []string{id},
			"reason": "restore_replay", "idempotency_key": target.key + memory.ContentHash(key)})
	}
	return r.count(target.collection, id, scope, err)
}

// expireSessions removes the session originals whose time ran out since the backup. Nobody can read them
// any more either way, so a private space of somebody else is left to that person's own computer.
func (r *replay) expireSessions(scope map[string]string) error {
	for r.execute {
		out, err := r.call(http.MethodPost, "/v1/session-archives/expire", map[string]any{"scope": scope})
		if host.HTTPCode(err) == http.StatusForbidden {
			return nil
		}
		if err != nil {
			return r.count("session archives", "", scope, err)
		}
		expired, _ := out["expired"].([]any)
		if len(expired) == 0 {
			return nil
		}
		r.expired += len(expired)
	}
	return nil
}

// count files the answer for one record: deleted, already gone, or not done with the server's reason.
// Only a lost connection ends the run.
func (r *replay) count(collection, id string, scope map[string]string, err error) error {
	switch code := host.HTTPCode(err); {
	case err == nil:
		r.deleted[collection]++
	case code == http.StatusNotFound:
		r.gone++
	case code == http.StatusForbidden:
		r.notDone("%s %s in %s: the token may not act there; allow it with memory-principal --users (guide/principal-tokens.md) or run this again with that person's token", collection, id, scopeName(scope))
	case code != 0:
		r.notDone("%s %s in %s: %v", collection, id, scopeName(scope), host.WithServerReason(err))
	default:
		return fmt.Errorf("the recovery API stopped answering; run this again: %w", err)
	}
	return nil
}

func (r *replay) notDone(format string, args ...any) {
	r.open++
	fmt.Fprintf(r.stderr, "replay-deletions: "+format+"\n", args...)
}

func (r *replay) call(method, path string, body any) (map[string]any, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, r.base+path, payload)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return host.DoJSON(recoveryClient, request)
}

func scopeQuery(scope map[string]string) string {
	query := url.Values{}
	for name, value := range scope {
		query.Set(name, value)
	}
	return "?" + query.Encode()
}

func scopeName(scope map[string]string) string {
	return scope["workspace_id"] + "/" + scope["project_id"] + "/" + scope["user_id"] + "/" + scope["agent_id"]
}

func askKey(scope map[string]string, targetType, id string) string {
	return scopeName(scope) + "\n" + targetType + "\n" + id
}
