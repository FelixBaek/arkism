package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/processlock"
)

// busyServer keeps memories by event id as the real one does. While slow it stores what it is sent and answers too
// late; with a status it answers that and stores nothing.
type busyServer struct {
	mu     sync.Mutex
	slow   bool
	status int
	reason string
	stored map[string]string // event id -> text
	pushes int
	refuse bool     // pushed writes are refused for good
	order  []string // the goals of the saved checkpoints as they came
	again  string   // the goal of a pushed save that is answered "later"
	token  string   // when set, the only token the server knows
	srv    *httptest.Server
}

func newBusyServer(t *testing.T) *busyServer {
	t.Helper()
	b := &busyServer{stored: map[string]string{}}
	b.srv = httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.srv.Close)
	offlineRouter(t, b.srv.URL)
	read, write, waits, last, send := routerReadWait, routerWriteWait, offlineRetryWaits, offlineLastSync, offlineSend
	t.Cleanup(func() {
		routerReadWait, routerWriteWait, offlineRetryWaits, offlineLastSync, offlineSend = read, write, waits, last, send
	})
	routerReadWait, routerWriteWait, offlineSend = 50*time.Millisecond, 100*time.Millisecond, nil
	offlineLastSync = time.Now() // the cache was refreshed just now: the 2-minute gap is running
	return b
}

func (b *busyServer) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	b.mu.Lock()
	slow, status, reason := b.slow, b.status, b.reason
	if b.token != "" && r.Header.Get("Authorization") != "Bearer "+b.token {
		status = http.StatusUnauthorized
	}
	answer := any(map[string]any{"status": "ready", "items": []any{map[string]any{"status": "candidate"}}})
	switch {
	case status != 0:
	case r.URL.Path == "/v1/capture":
		b.keep(body)
	case r.URL.Path == "/v1/work-checkpoints/save":
		b.save(body)
	case r.URL.Path == "/v1/sync/push":
		b.pushes++
		results := []any{}
		for _, raw := range asList(body["mutations"]) {
			m := asMap(raw)
			result := map[string]any{"mutation_id": m["mutation_id"], "status": "applied"}
			if b.refuse {
				result = map[string]any{"mutation_id": m["mutation_id"], "status": "rejected", "reason": "secret_detected"}
			} else if payload := asMap(m["payload"]); m["kind"] == "save_work" {
				if goal := str(asMap(payload["package"])["goal"]); goal == b.again {
					result = map[string]any{"mutation_id": m["mutation_id"], "status": "rejected", "reason": "dependency_unavailable", "retryable": true}
				} else {
					b.save(payload)
				}
			} else if m["kind"] == "remember" {
				b.keep(payload)
			}
			results = append(results, result)
		}
		answer = map[string]any{"results": results}
	}
	b.mu.Unlock()
	if slow {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		answer = map[string]any{"code": reason}
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (b *busyServer) save(checkpoint map[string]any) {
	b.order = append(b.order, str(asMap(checkpoint["package"])["goal"]))
}

func (b *busyServer) saved() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.order)
}

func (b *busyServer) keep(capture map[string]any) {
	b.stored[str(asMap(capture["event"])["id"])] = str(asMap(asList(capture["claims"])[0])["text"])
}

func (b *busyServer) set(slow bool, status int, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.slow, b.status, b.reason = slow, status, reason
}

func (b *busyServer) count() (stored, pushes int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.stored), b.pushes
}

func queuedNow(t *testing.T) []offlineMutation {
	t.Helper()
	db, err := openOfflineDB(true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	pending, err := db.pending()
	if err != nil {
		t.Fatal(err)
	}
	return pending
}

func rememberNow(t *testing.T, text string) map[string]any {
	t.Helper()
	out, err := callToolWithOffline("remember", map[string]any{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	return structuredMap(t, out)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

// A server that is only slow is not "not connected": the answer says that the memory may not be saved yet, and the
// queue holds the very same event, so a server that did store it does not store it twice.
func TestBusyServerQueuesTheSameWriteAndSaysSo(t *testing.T) {
	b := newBusyServer(t)
	b.set(true, 0, "")
	got := rememberNow(t, "Release notes are written in Korean")
	note := str(got["note"])
	if got["queued"] != true || got["reason"] != "server_busy" || strings.Contains(note, "연결되지 않아") || !strings.Contains(note, "확인하지 못했습니다") || !strings.Contains(note, "router_status") {
		t.Fatalf("slow server: %v", got)
	}
	pending := queuedNow(t)
	if stored, _ := b.count(); len(pending) != 1 || stored != 1 {
		t.Fatalf("queued %d, stored %d", len(pending), stored)
	}
	payload, err := host.Loads(pending[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, same := b.stored[str(asMap(asMap(payload)["event"])["id"])]; !same {
		t.Fatalf("the queue holds another event than the server got: %s", pending[0].Payload)
	}
	b.set(false, 0, "")
	if rep, err := runOfflineSyncPush(t); err != nil || rep.Applied != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if stored, _ := b.count(); stored != 1 || len(queuedNow(t)) != 0 {
		t.Fatalf("%d memories after the resend, want 1", stored)
	}
}

func runOfflineSyncPush(t *testing.T) (rep offlineSyncReport, err error) {
	t.Helper()
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	return rep, pushOffline(context.Background(), db, &rep)
}

// 502, 503 and 504 mean "not now" and queue every kind of write; any other status is the server's answer and stands.
func TestOnlyABusyStatusQueuesAWrite(t *testing.T) {
	b := newBusyServer(t)
	routerRuntime = "codex"
	loadedSkills["s@1"] = loadedSkill{item: map[string]any{"skill_id": "s", "version": json.Number("1"), "version_id": "skill-" + strings.Repeat("a", 64), "content_hash": strings.Repeat("b", 64)}, started: time.Now()}
	writes := []struct {
		tool string
		args map[string]any
	}{
		{"remember", map[string]any{"text": "Keep this"}},
		{"save_work", map[string]any{"id": "task.busy", "event_id": "evt-busy", "expected_revision": json.Number("0"), "package": map[string]any{"title": "t", "goal": "g", "repository": "r", "origin": "o"}}},
		{"record_memory_usage", map[string]any{"memory_id": "m-a", "event_id": "use-1"}},
		{"record_skill_usage", map[string]any{"ref": "s@1", "status": "success"}},
	}
	for _, status := range []int{502, 503, 504} {
		b.set(false, status, "dependency_unavailable")
		writes[1].args["id"] = fmt.Sprintf("task.busy-%d", status) // a save behind a queued one of its checkpoint waits for that
		for _, w := range writes {
			before := len(queuedNow(t))
			out, err := callToolWithOffline(w.tool, w.args)
			if err != nil || structuredMap(t, out)["reason"] != "server_busy" || len(queuedNow(t)) != before+1 {
				t.Errorf("%d %s: %v %v", status, w.tool, out, err)
			}
		}
	}
	before := len(queuedNow(t))
	writes[1].args["id"] = "task.refused"
	for _, status := range []int{400, 401, 403, 404, 409, 413, 429, 500} {
		b.set(false, status, "refused")
		for _, w := range writes {
			if out, err := callToolWithOffline(w.tool, w.args); err == nil || host.HTTPCode(err) != status {
				t.Errorf("%d %s: %v %v", status, w.tool, out, err)
			}
		}
	}
	if after := len(queuedNow(t)); after != before {
		t.Fatalf("%d refused writes were queued", after-before)
	}
	// A read that is refused as busy keeps that answer, and one that got no answer in time says so.
	b.set(false, 503, "dependency_unavailable")
	if _, err := callToolWithOffline("recall", map[string]any{"query": "deploy"}); host.HTTPCode(err) != 503 {
		t.Fatal(err)
	}
	b.set(true, 0, "")
	out, err := callToolWithOffline("recall", map[string]any{"query": "deploy"})
	if err != nil || !strings.HasPrefix(str(structuredMap(t, out)["offline_note"]), "Arkism 서버가 제때 답하지 않아") {
		t.Fatal(out, err)
	}
	if out, err = callToolWithOffline("router_status", nil); err != nil || !strings.HasPrefix(str(structuredMap(t, out)["reason"]), "the Arkism server is busy: ") {
		t.Fatal(out, err)
	}
}

// A write waits longer than a read, and the whole call stays under the 60 seconds of an MCP call.
func TestAWriteMayTakeLongerThanARead(t *testing.T) {
	if routerWriteWait <= routerReadWait || routerCallWait < routerWriteWait || routerCallWait+5*time.Second >= time.Minute {
		t.Fatal(routerReadWait, routerWriteWait, routerCallWait)
	}
	newBusyServer(t)
	routerWriteWait = 5 * time.Second
	late := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(4 * routerReadWait)
		_, _ = w.Write([]byte("{}"))
	}))
	defer late.Close()
	routerBaseURL = late.URL
	if _, err := routerRequest("/v1/anything", nil); !isRouterTimeout(err) {
		t.Fatal("a read waited", err)
	}
	if _, err := routerRequest("/v1/capture", map[string]any{}); err != nil {
		t.Fatal("a write did not wait", err)
	}
}

// Every write is answered within the time of one call, counted from when the client sent it: also when the settings
// are read first from a slow server, and when several writes came together and are served one after another.
func TestEveryWriteIsAnsweredWithinItsCall(t *testing.T) {
	b := newBusyServer(t)
	b.set(true, 0, "")
	call := routerCallWait
	t.Cleanup(func() { routerCallWait = call })
	routerReadWait, routerWriteWait, routerCallWait = 600*time.Millisecond, 1600*time.Millisecond, 2*time.Second
	spaceToolsFetch = func() (spaceToolLists, error) { // answers just in time
		time.Sleep(routerReadWait - 100*time.Millisecond)
		return spaceToolLists{}, nil
	}
	extToolsFetch = func() ([]json.RawMessage, error) {
		_, err := routerRequest("/v1/extension-tools", nil)
		return nil, err
	}
	in, client, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	answers := make(recoveryOutput, 8)
	done := make(chan struct{})
	go func() { defer close(done); serveRouter(routerLines(in), answers, time.Minute) }()
	begin := time.Now()
	for i := range 3 {
		fmt.Fprintf(client, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"remember","arguments":{"text":"memory %d"}}}`+"\n", i, i)
	}
	for range 3 {
		if msg := <-answers; !strings.Contains(msg, "server_busy") {
			t.Fatal(msg)
		}
	}
	if took := time.Since(begin); took > routerCallWait+time.Second {
		t.Fatalf("the last of three writes was answered after %s, want about %s", took, routerCallWait)
	}
	_ = client.Close()
	<-done
	if n := len(queuedNow(t)); n != 3 || routerCallEnds.Load() != nil {
		t.Fatal(n, routerCallEnds.Load())
	}
}

// The queue of a running router empties itself: by its own retries, with nobody calling a tool.
func TestTheQueueSendsItself(t *testing.T) {
	b := newBusyServer(t)
	offlineRetryWaits = []time.Duration{20 * time.Millisecond, 30 * time.Millisecond}
	var stop func()
	offlineSend, stop = startOfflineSender()
	defer stop()
	b.set(false, 503, "dependency_unavailable")
	rememberNow(t, "one")
	rememberNow(t, "two")
	time.Sleep(100 * time.Millisecond) // several tries fail
	if len(queuedNow(t)) != 2 {
		t.Fatal("a failed try lost a write")
	}
	b.set(false, 0, "")
	eventually(t, "the queue is empty", func() bool { return len(queuedNow(t)) == 0 })
	stored, pushes := b.count()
	if stored != 2 {
		t.Fatal(stored)
	}
	// Empty: no more tries.
	time.Sleep(100 * time.Millisecond)
	if _, now := b.count(); now != pushes {
		t.Fatalf("%d pushes of an empty queue", now-pushes)
	}
}

// A successful call sends at once, inside the 2-minute gap of the cache refresh and long before the next try; a
// router that starts sends what an earlier one left; and one that ends does not wait for its request.
func TestTheQueueIsSentAfterACallAndAfterAStart(t *testing.T) {
	b := newBusyServer(t)
	offlineRetryWaits = []time.Duration{time.Hour}
	var stop func()
	offlineSend, stop = startOfflineSender()
	b.set(false, 503, "dependency_unavailable")
	rememberNow(t, "after a call")
	b.set(false, 0, "")
	time.Sleep(50 * time.Millisecond)
	if len(queuedNow(t)) != 1 {
		t.Fatal("sent before anything said that the server is back")
	}
	rememberNow(t, "a call that works")
	eventually(t, "sent after a call", func() bool { return len(queuedNow(t)) == 0 })
	b.set(false, 503, "dependency_unavailable")
	rememberNow(t, "left over")
	stop()

	b.set(true, 0, "")
	_, stop = startOfflineSender()
	eventually(t, "a push is on its way", func() bool { _, pushes := b.count(); return pushes >= 2 })
	begin := time.Now()
	stop()
	if took := time.Since(begin); took > 2*time.Second {
		t.Fatal("the end of the router waited", took)
	}
	if len(queuedNow(t)) != 1 {
		t.Fatal("a broken off push dropped the write")
	}
	b.set(false, 0, "")
	_, stop = startOfflineSender()
	defer stop()
	eventually(t, "sent after the start", func() bool { return len(queuedNow(t)) == 0 })
	if stored, _ := b.count(); stored != 3 {
		t.Fatal(stored)
	}
}

// Several routers share one queue: while one sends, the others leave it alone and look again later.
func TestOneSenderAtATime(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	rememberNow(t, "shared")
	b.set(false, 0, "")
	path, err := offlineCachePath()
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := processlock.Acquire(path + ".push") // as another process does
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := runOfflineSyncPush(t); err != nil || !rep.Sending || rep.Pushed != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !sendOfflineQueue(context.Background()) {
		t.Fatal("the sender forgot a queue another process holds")
	}
	unlock()
	if sendOfflineQueue(context.Background()) {
		t.Fatal("not sent")
	}
	if stored, pushes := b.count(); stored != 1 || pushes != 1 {
		t.Fatal(stored, pushes)
	}
}

// arkism sync also sends what an agent queued under settings of its own, and shows and forgets refused writes.
func TestSyncSendsOtherQueuesAndShowsRefusedWrites(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	t.Setenv("ARKISM_AGENT", "somebody-else")
	rememberNow(t, "queued by another agent")
	t.Setenv("ARKISM_AGENT", "")
	if w, err := CountOfflineWrites(); err != nil || w.Queued != 1 || w.Rejected != 0 || time.Since(w.OldestQueued) > time.Minute {
		t.Fatalf("%+v %v", w, err)
	}
	b.set(false, 0, "")
	b.refuse = true
	var out, errOut strings.Builder
	offlineSyncMain(nil, nil, &out, &errOut)
	if !strings.Contains(out.String(), "pushed 1 (applied 0, duplicate 0, conflict 0, rejected 1") || !strings.Contains(out.String(), "secret_detected") || strings.Contains(out.String(), "queued by another agent") {
		t.Fatalf("%q %q", out.String(), errOut.String())
	}
	if w, err := CountOfflineWrites(); err != nil || w.Queued != 0 || w.Rejected != 1 || w.OldestRejected.IsZero() {
		t.Fatalf("%+v %v", w, err)
	}
	offlineSyncMain([]string{"--clear-rejected"}, nil, &out, &errOut)
	if w, err := CountOfflineWrites(); err != nil || w.Rejected != 0 {
		t.Fatalf("%+v %v", w, err)
	}
}

// router_status names the queue while the server answers too, so an agent can see that it was sent; and a push that
// was refused although its answer never came is still shown as refused.
func TestStatusCountsTheQueueWhileTheServerAnswers(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	rememberNow(t, "counted")
	b.set(false, 0, "")
	status := func() map[string]any {
		out, err := callToolWithOffline("router_status", nil)
		if err != nil {
			t.Fatal(err)
		}
		return structuredMap(t, out)
	}
	if got := status(); got["ready"] != true || canon(t, got["queued_writes"]) != "1" || canon(t, got["rejected_writes"]) != "0" {
		t.Fatal(got)
	}
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	id := queuedNow(t)[0].MutationID
	if err := settleOffline(db, map[string]any{"mutation_id": id, "status": "duplicate", "original_status": "rejected"}, &offlineSyncReport{}); err != nil {
		t.Fatal(err)
	}
	if got := status(); canon(t, got["queued_writes"]) != "0" || canon(t, got["rejected_writes"]) != "1" {
		t.Fatal(got)
	}
}

// The stdio router itself starts the sender: a session that only opens and closes sends what was left.
func TestTheStdioRouterStartsTheSender(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	rememberNow(t, "left by an earlier session")
	b.set(false, 0, "")
	in, client, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); routerMain(nil, in, &strings.Builder{}, nil) }()
	eventually(t, "sent", func() bool { stored, _ := b.count(); return stored == 1 })
	_ = client.Close()
	<-done
	if !slices.Equal(offlineRetryWaits, []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}) {
		t.Fatal("the waits changed", offlineRetryWaits)
	}
}
