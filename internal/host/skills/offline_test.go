package skills

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// fakeSyncServer answers /v1/sync/pull from pages keyed by cursor and records pushes.
type fakeSyncServer struct {
	mu      sync.Mutex
	pages   map[string]string // cursor -> pull answer
	pushes  []map[string]any
	results func(mutations []any) []any
	down    bool // drop every connection: the server is unreachable at the same URL
	srv     *httptest.Server
}

func newFakeSyncServer(t *testing.T) *fakeSyncServer {
	t.Helper()
	f := &fakeSyncServer{pages: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sync/pull":
			page, ok := f.pages[r.URL.Query().Get("cursor")]
			if !ok {
				http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, page)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sync/push":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.pushes = append(f.pushes, body)
			mutations, _ := body["mutations"].([]any)
			raw, _ := json.Marshal(map[string]any{"results": f.results(mutations), "authority": "data_only"})
			_, _ = w.Write(raw)
		default:
			http.Error(w, "{}", http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSyncServer) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeSyncServer) setPage(cursor, answer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[cursor] = answer
}

// offlineRouter is swapRouter (which keeps the real routerRequest) with a token and the offline cache on.
func offlineRouter(t *testing.T, base string) {
	t.Helper()
	swapRouter(t)
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("offline-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentTok := agentTokenFile
	routerTokenFile, agentTokenFile, routerBaseURL, routerOffline = tok, tok, base, true
	t.Cleanup(func() { agentTokenFile = agentTok })
	t.Setenv("ARKISM_WORKSPACE", "ws-a")
	t.Setenv("ARKISM_PROJECT", "proj-a")
	t.Setenv("ARKISM_AGENT", "bot-offline") // search_knowledge searches for a named agent only
}

// structuredMap is a tool answer's structuredContent as plain JSON values.
func structuredMap(t *testing.T, out host.Obj) map[string]any {
	t.Helper()
	text, err := host.Dumps(structured(t, out), host.DumpOpts{})
	if err != nil {
		t.Fatal(err)
	}
	v, err := host.Loads(text)
	if err != nil {
		t.Fatal(err)
	}
	return asMap(v)
}

const memA = `{"id":"m-a","revision":1,"kind":"decision","status":"active","approved_by":"owner","text":"Deploy the gateway on Mondays only","updated_at":"2026-12-01T00:00:00Z"}`
const memB = `{"id":"m-b","revision":2,"kind":"user","status":"active","approved_by":"owner","text":"Reports are written in Korean","updated_at":"2026-12-02T00:00:00Z"}`

func pageJSON(memories, tombstones []string, next string, more, cacheable bool) string {
	return `{"memories":[` + strings.Join(memories, ",") + `],"skills":[],"tombstones":[` + strings.Join(tombstones, ",") + `],"next_cursor":"` + next +
		`","more":` + map[bool]string{true: "true", false: "false"}[more] + `,"cacheable":` + map[bool]string{true: "true", false: "false"}[cacheable] + `,"authority":"data_only"}`
}

func offlineCursor(t *testing.T) string {
	t.Helper()
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	c, err := db.cursor()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func offlineIDs(t *testing.T) []string {
	t.Helper()
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	rows, err := db.rows("memories")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, str(r.body["id"]))
	}
	return ids
}

func TestOfflineRecallAnswersFromTheCacheOnlyWhenUnreachable(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	srv.setPage("", pageJSON([]string{memA}, nil, "5.1", true, true))
	srv.setPage("5.1", pageJSON([]string{memB}, nil, "9.0", false, true))
	rep, err := runOfflineSync(false)
	if err != nil || rep.Pages != 2 || rep.Memories != 2 || offlineCursor(t) != "9.0" {
		t.Fatalf("sync = %+v %v cursor %q", rep, err, offlineCursor(t))
	}
	srv.setDown(true)
	out, err := callToolWithOffline("recall", map[string]any{"query": "deploy gateway"})
	if err != nil {
		t.Fatal(err)
	}
	got := structuredMap(t, out)
	memories := asList(got["memories"])
	if got["resolution_mode"] != "offline_cache" || got["match"] != "simple_text" || len(memories) != 1 || asMap(memories[0])["id"] != "m-a" {
		t.Fatalf("offline recall = %v", got)
	}
	if out, err = callToolWithOffline("recall", map[string]any{"query": "nothing matches this"}); err != nil || structuredMap(t, out)["result"] != host.NoRelatedMemory {
		t.Fatalf("empty offline recall = %v %v", out, err)
	}
	out, err = callToolWithOffline("search_knowledge", map[string]any{"query": "korean reports"})
	if err != nil || len(asList(structuredMap(t, out)["items"])) != 1 {
		t.Fatalf("offline search_knowledge = %v %v", out, err)
	}
	// The HTTP router and every other caller keep the unreachable error.
	routerOffline = false
	if _, err := callToolWithOffline("recall", map[string]any{"query": "deploy"}); err == nil || err.Error() != "Arkism request failed" {
		t.Fatalf("offline off = %v", err)
	}
}

// A status call answers while the server is down: why, what the cache holds and what waits to be sent.
func TestRouterStatusAnswersWhileTheServerIsDown(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	status := func() map[string]any {
		t.Helper()
		out, err := callToolWithOffline("router_status", map[string]any{})
		if err != nil || field(out, "isError") == true {
			t.Fatal(out, err)
		}
		got := structuredMap(t, out)
		if got["ready"] != false || got["source"] != "arkism" {
			t.Fatal(got)
		}
		return got
	}
	srv.setDown(true)
	if got := status(); !strings.HasPrefix(str(got["reason"]), "the Arkism server cannot be reached: ") || got["offline_cache"] != nil || canon(t, got["queued_writes"]) != "0" || str(got["note"]) == "" {
		t.Fatal("no cache yet", got)
	}
	srv.setDown(false)
	srv.setPage("", pageJSON([]string{memA, memB}, nil, "5.1", false, true))
	if _, err := runOfflineSync(false); err != nil {
		t.Fatal(err)
	}
	srv.setDown(true)
	if _, err := callToolWithOffline("remember", map[string]any{"text": "Release notes are written in Korean"}); err != nil {
		t.Fatal(err)
	}
	got := status()
	if cache := asMap(got["offline_cache"]); canon(t, cache["memories"]) != "2" || str(cache["synced_at"]) == "" || canon(t, got["queued_writes"]) != "1" {
		t.Fatal(got)
	}
	// Reached but not ready: the cache is not used, so nothing says it is. The HTTP router keeps no cache.
	srv.setDown(false)
	if got := status(); !strings.Contains(str(got["reason"]), "HTTP 404") || got["note"] != nil {
		t.Fatal(got)
	}
	routerOffline = false
	if got := status(); len(got) != 3 {
		t.Fatal(got)
	}
}

func TestOfflineRecallWithoutACacheKeepsTheError(t *testing.T) {
	srv := newFakeSyncServer(t)
	srv.setDown(true)
	offlineRouter(t, srv.srv.URL)
	if _, err := callToolWithOffline("recall", map[string]any{"query": "deploy"}); err == nil || err.Error() != "Arkism request failed" {
		t.Fatalf("no cache = %v", err)
	}
}

func TestOfflineCursorMovesOnlyWithAnAppliedPage(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	srv.setPage("", pageJSON([]string{memA}, nil, "5.1", true, true))
	srv.setPage("5.1", pageJSON([]string{memB, `{"revision":1}`}, nil, "9.0", false, true)) // a memory without id fails the page
	if _, err := runOfflineSync(false); err == nil {
		t.Fatal("a page that could not be applied was accepted")
	}
	if c, ids := offlineCursor(t), offlineIDs(t); c != "5.1" || len(ids) != 1 || ids[0] != "m-a" {
		t.Fatalf("after failed page: cursor %q ids %v", c, ids)
	}
	srv.setPage("5.1", pageJSON([]string{memB}, nil, "9.0", false, true))
	srv.setPage("9.0", pageJSON(nil, []string{`{"collection":"memories","id":"m-a"}`}, "12.0", false, true))
	if rep, err := runOfflineSync(false); err != nil || offlineCursor(t) != "9.0" || rep.Memories != 1 {
		t.Fatalf("resume = %+v %v", rep, err)
	}
	if rep, err := runOfflineSync(false); err != nil || rep.Tombstones != 1 || offlineCursor(t) != "12.0" || strings.Join(offlineIDs(t), ",") != "m-b" {
		t.Fatalf("tombstone = %+v %v %v", rep, err, offlineIDs(t))
	}
	// A space that may not be cached (encrypted) drops every cached record.
	srv.setPage("12.0", pageJSON(nil, nil, "13.0", false, false))
	if rep, err := runOfflineSync(false); err != nil || rep.Cacheable || len(offlineIDs(t)) != 0 || offlineCursor(t) != "13.0" {
		t.Fatalf("non-cacheable = %+v %v %v", rep, err, offlineIDs(t))
	}
}

// fakePushResults applies remember, records a conflict for save_work and refuses the rest
// (retryable first, for good once retry is false).
func fakePushResults(mutations []any, retry bool) []any {
	out := []any{}
	for _, raw := range mutations {
		m := asMap(raw)
		r := map[string]any{"mutation_id": m["mutation_id"], "status": "rejected", "reason": "not_found"}
		switch {
		case m["kind"] == "remember":
			r = map[string]any{"mutation_id": m["mutation_id"], "status": "applied"}
		case m["kind"] == "save_work":
			r = map[string]any{"mutation_id": m["mutation_id"], "status": "conflict_recorded", "conflict": map[string]any{"server_revision": 4}}
		case retry:
			r = map[string]any{"mutation_id": m["mutation_id"], "status": "rejected", "reason": "unavailable", "retryable": true}
		}
		out = append(out, r)
	}
	return out
}

// queueOfflineCalls runs the three write tools while the server is down; each answers queued.
func queueOfflineCalls(t *testing.T) []string {
	t.Helper()
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"remember", map[string]any{"text": "Release notes are written in Korean", "kind": "decision"}},
		{"save_work", map[string]any{"id": "task.offline", "event_id": "evt-off", "expected_revision": json.Number("3"), "package": map[string]any{"title": "t", "goal": "g", "repository": "r", "origin": "o"}}},
		{"record_memory_usage", map[string]any{"memory_id": "m-a", "event_id": "use-1"}},
	}
	var ids []string
	for _, c := range calls {
		out, err := callToolWithOffline(c.tool, c.args)
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		got := structuredMap(t, out)
		if got["queued"] != true || !strings.HasPrefix(str(got["mutation_id"]), "offline-") {
			t.Fatalf("%s = %v", c.tool, got)
		}
		ids = append(ids, str(got["mutation_id"]))
	}
	return ids
}

func TestOfflineWritesQueueThenFlushInOrder(t *testing.T) {
	srv := newFakeSyncServer(t)
	srv.setDown(true)
	offlineRouter(t, srv.srv.URL)
	ids := queueOfflineCalls(t)
	// A write the tool itself refuses is not queued.
	if _, err := callToolWithOffline("save_work", map[string]any{"id": "task.offline"}); err == nil {
		t.Fatal("an invalid save_work was queued")
	}
	srv.setDown(false)
	srv.setPage("", pageJSON(nil, nil, "1.0", false, true))
	srv.setPage("1.0", pageJSON(nil, nil, "1.0", false, true))
	retry := true
	srv.results = func(mutations []any) []any { return fakePushResults(mutations, retry) }
	rep, err := runOfflineSync(false)
	if err != nil || rep.Pushed != 3 || rep.Applied != 1 || rep.Conflicts != 1 || rep.Retry != 1 {
		t.Fatalf("first flush = %+v %v", rep, err)
	}
	first := srv.pushes[0]
	mutations := asList(first["mutations"])
	if len(mutations) != 3 || str(first["origin_node"]) == "" || asMap(first["scope"])["workspace_id"] != "ws-a" {
		t.Fatalf("push body = %v", first)
	}
	for i, raw := range mutations {
		m := asMap(raw)
		if m["mutation_id"] != ids[i] {
			t.Fatalf("push order = %v", mutations)
		}
	}
	work := asMap(mutations[1])
	if work["base_revision"] != float64(3) || asMap(work["payload"])["event_id"] != "evt-off" || asMap(asMap(mutations[0])["payload"])["claims"] == nil {
		t.Fatalf("queued payloads = %v", mutations)
	}
	// The retryable write is sent again (same id); a final rejection is kept aside, not resent.
	retry = false
	if rep, err := runOfflineSync(false); err != nil || rep.Pushed != 1 || rep.Rejected != 1 || len(rep.Rejections) != 1 {
		t.Fatalf("second flush = %+v %v", rep, err)
	}
	if asMap(asList(srv.pushes[1]["mutations"])[0])["mutation_id"] != ids[2] {
		t.Fatalf("resend = %v", srv.pushes[1])
	}
	if rep, err := runOfflineSync(false); err != nil || rep.Pushed != 0 {
		t.Fatalf("third flush = %+v %v", rep, err)
	}
}

func TestOfflineSyncFailsWithoutTouchingTheQueueWhenUnreachable(t *testing.T) {
	srv := newFakeSyncServer(t)
	srv.setDown(true)
	offlineRouter(t, srv.srv.URL)
	if _, err := callToolWithOffline("remember", map[string]any{"text": "Keep this one", "kind": "decision"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runOfflineSync(false); !isRouterUnreachable(err) {
		t.Fatalf("sync = %v", err)
	}
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	if n, err := db.countPending(); err != nil || n != 1 {
		t.Fatalf("pending = %d %v", n, err)
	}
}

func TestOfflineSyncCommand(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	srv.setPage("", pageJSON([]string{memA}, nil, "3.0", false, true))
	var out, errOut strings.Builder
	if code := offlineSyncMain(nil, nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "pulled 1 memories") {
		t.Fatalf("arkism sync = %d %q %q", code, out.String(), errOut.String())
	}
	srv.setPage("", pageJSON([]string{memA, memB}, nil, "4.0", false, true))
	out.Reset()
	if code := offlineSyncMain([]string{"--reset"}, nil, &out, &errOut); code != 0 || len(offlineIDs(t)) != 2 || offlineCursor(t) != "4.0" {
		t.Fatalf("arkism sync --reset = %d %q", code, out.String())
	}
	if code := offlineSyncMain([]string{"--bogus"}, nil, &out, &errOut); code != 2 {
		t.Fatal("unknown flag accepted")
	}
}

func TestOfflineSyncInterval(t *testing.T) {
	for raw, want := range map[string]string{"": "0s", "off": "0s", "bad": "0s", "10s": "1m0s", "15m": "15m0s"} {
		t.Setenv("ARKISM_SYNC_INTERVAL", raw)
		if got := offlineSyncInterval().String(); got != want {
			t.Fatalf("%q = %s, want %s", raw, got, want)
		}
	}
}

func TestOfflineLoadSkillFromPulledSkillsAndQueuedUsage(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	item, err := host.Dumps(hubItem("code-review@latest-approved", 1, hubV1, "active"), host.DumpOpts{})
	if err != nil {
		t.Fatal(err)
	}
	srv.setPage("", `{"memories":[],"skills":[`+item+`],"tombstones":[],"next_cursor":"2.0","more":false,"cacheable":true}`)
	if rep, err := runOfflineSync(false); err != nil || rep.Skills != 1 {
		t.Fatalf("sync = %+v %v", rep, err)
	}
	srv.setDown(true)
	out, err := callToolWithOffline("load_skill", map[string]any{"skill_id": "code-review"})
	if err != nil {
		t.Fatal(err)
	}
	loaded := structuredMap(t, out)
	if loaded["resolution_mode"] != "offline_cache_stale" || !strings.Contains(str(loaded["content"]), "Review v1.") {
		t.Fatalf("offline load_skill = %v", loaded)
	}
	out, err = callToolWithOffline("search_knowledge", map[string]any{"query": "review code"})
	if err != nil || len(asList(structuredMap(t, out)["items"])) != 1 {
		t.Fatalf("offline skill search = %v %v", out, err)
	}
	routerRuntime = "codex"
	out, err = callToolWithOffline("record_skill_usage", map[string]any{"ref": loaded["ref"], "status": "success"})
	if err != nil || structuredMap(t, out)["queued"] != true {
		t.Fatalf("offline record_skill_usage = %v %v", out, err)
	}
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	pending, err := db.pending()
	if err != nil || len(pending) != 1 || pending[0].Kind != "record_skill_usage" || pending[0].TokenFile != agentTokenFile || !strings.Contains(pending[0].Payload, `"events"`) {
		t.Fatalf("queued usage = %+v %v", pending, err)
	}
	// A deprecated skill comes back as a tombstone and leaves both caches.
	srv.setDown(false)
	srv.setPage("2.0", pageJSON(nil, []string{`{"collection":"skills","id":"code-review"}`}, "3.0", false, true))
	srv.results = func(m []any) []any {
		return []any{map[string]any{"mutation_id": asMap(m[0])["mutation_id"], "status": "applied"}}
	}
	if rep, err := runOfflineSync(false); err != nil || rep.Tombstones != 1 || rep.Applied != 1 {
		t.Fatalf("tombstone sync = %+v %v", rep, err)
	}
	srv.setDown(true)
	if _, err := callToolWithOffline("load_skill", map[string]any{"skill_id": "code-review"}); err == nil {
		t.Fatal("a removed skill still loads offline")
	}
}

// A router started while the server is down never read the space's tool lists. The lists arkism sync
// kept let it list and run the tools the cache answers, under the same lists; a space that may not be
// cached keeps no lists, so such a router still offers nothing.
func TestOfflineRouterStartedOfflineUsesKeptToolLists(t *testing.T) {
	srv := newFakeSyncServer(t)
	offlineRouter(t, srv.srv.URL)
	stubToolLists(t, spaceToolLists{Space: []string{"recall", "remember", "router_status"}}, nil, nil)
	srv.setPage("", pageJSON([]string{memA}, nil, "2.0", false, true))
	if _, err := runOfflineSync(false); err != nil {
		t.Fatal(err)
	}
	// A new router process: nothing read yet, and the server is unreachable.
	srv.setDown(true)
	stubToolLists(t, spaceToolLists{}, errors.New("down"), nil)
	names := map[string]bool{}
	tools, err := routerTools()
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range tools {
		var tool struct{ Name string }
		_ = json.Unmarshal(raw, &tool)
		names[tool.Name] = true
	}
	if len(names) != 3 || !names["recall"] || !names["remember"] {
		t.Fatalf("tools listed offline = %v", names)
	}
	out, err := callToolWithOffline("recall", map[string]any{"query": "gateway deploy"})
	if err != nil || structuredMap(t, out)["resolution_mode"] != "offline_cache" {
		t.Fatalf("offline recall = %v %v", out, err)
	}
	if out, err = callToolWithOffline("remember", map[string]any{"text": "queued while offline"}); err != nil || structuredMap(t, out)["queued"] != true {
		t.Fatalf("offline remember = %v %v", out, err)
	}
	if _, err = callToolWithOffline("route_skills", map[string]any{"query": "x"}); err == nil || !strings.Contains(err.Error(), "tool_not_enabled") {
		t.Fatalf("a tool the kept lists leave out ran: %v", err)
	}
	// An encrypted space answers cacheable=false: its lists are dropped with its records.
	srv.setDown(false)
	stubToolLists(t, spaceToolLists{Space: []string{"recall"}}, nil, nil)
	srv.setPage("2.0", pageJSON(nil, nil, "3.0", false, false))
	srv.results = func(m []any) []any {
		return []any{map[string]any{"mutation_id": asMap(m[0])["mutation_id"], "status": "applied"}}
	}
	if _, err = runOfflineSync(false); err != nil {
		t.Fatal(err)
	}
	srv.setDown(true)
	stubToolLists(t, spaceToolLists{}, errors.New("down"), nil)
	if tools, _ = routerTools(); len(tools) != 0 {
		t.Fatalf("a space that may not be cached kept its tool lists: %d tools", len(tools))
	}
}
