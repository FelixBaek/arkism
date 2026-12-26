package skills

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func saveWorkNow(t *testing.T, id, goal string) map[string]any {
	t.Helper()
	out, err := callToolWithOffline("save_work", map[string]any{"id": id, "event_id": "evt-" + goal, "expected_revision": json.Number("0"),
		"package": map[string]any{"title": "t", "goal": goal, "repository": "r", "origin": "o"}})
	if err != nil {
		t.Fatal(err)
	}
	return structuredMap(t, out)
}

func setToken(t *testing.T, path, token string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func routerStatus(t *testing.T) map[string]any {
	t.Helper()
	out, err := callToolWithOffline("router_status", nil)
	if err != nil {
		t.Fatal(err)
	}
	return structuredMap(t, out)
}

// The server makes the last save it gets the current one, so a save never passes an earlier one of the same
// checkpoint that still waits: not on its own call, and not in the queue.
func TestASaveNeverOvertakesAnEarlierOne(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	saveWorkNow(t, "task.x", "OLD")
	b.set(false, 0, "")
	if got := saveWorkNow(t, "task.y", "OTHER"); got["queued"] == true {
		t.Fatal("another checkpoint had to wait", got)
	}
	got := saveWorkNow(t, "task.x", "NEW")
	if got["queued"] != true || got["reason"] != "earlier_save_waits" || !strings.Contains(str(got["note"]), "순서") {
		t.Fatal(got)
	}
	// The server cannot take the first one yet: the second one waits with it.
	b.again = "OLD"
	if !sendOfflineQueue(context.Background()) || len(queuedNow(t)) != 2 {
		t.Fatal(b.saved(), len(queuedNow(t)))
	}
	b.again = ""
	for range 2 {
		sendOfflineQueue(context.Background())
	}
	if want := []string{"OTHER", "OLD", "NEW"}; !slices.Equal(b.saved(), want) || len(queuedNow(t)) != 0 {
		t.Fatalf("%v, want %v", b.saved(), want)
	}
	if got := saveWorkNow(t, "task.x", "NEXT"); got["queued"] == true {
		t.Fatal("nothing waits any more", got)
	}
}

// A save held back behind another goes out at once when the server is there, not after the first wait.
func TestAHeldSaveIsSentAtOnce(t *testing.T) {
	b := newBusyServer(t)
	offlineRetryWaits = []time.Duration{time.Hour}
	var stop func()
	offlineSend, stop = startOfflineSender()
	defer stop()
	b.set(false, 503, "")
	saveWorkNow(t, "task.x", "OLD")
	b.set(false, 0, "")
	saveWorkNow(t, "task.x", "NEW")
	eventually(t, "both sent", func() bool { return slices.Equal(b.saved(), []string{"OLD", "NEW"}) })
}

// A refused token holds up only the writes that name it, and the reason shows; a server that is away stops the round.
func TestARefusedTokenDoesNotBlockTheOthers(t *testing.T) {
	b := newBusyServer(t)
	agentTokenFile = filepath.Join(t.TempDir(), "agent-token")
	setToken(t, agentTokenFile, "revoked-token")
	routerRuntime = "codex"
	loadedSkills["s@1"] = loadedSkill{item: map[string]any{"skill_id": "s", "version": json.Number("1"), "version_id": "skill-" + strings.Repeat("a", 64), "content_hash": strings.Repeat("b", 64)}, started: time.Now()}
	b.set(false, 503, "")
	if out, err := callToolWithOffline("record_skill_usage", map[string]any{"ref": "s@1", "status": "success"}); err != nil {
		t.Fatal(out, err)
	}
	rememberNow(t, "behind it")
	if !sendOfflineQueue(context.Background()) || routerStatusError(t) != "http_503" {
		t.Fatal(routerStatusError(t))
	}
	b.set(false, 0, "")
	b.token = "offline-test-token"
	if !sendOfflineQueue(context.Background()) {
		t.Fatal("the refused write was dropped")
	}
	if stored, _ := b.count(); stored != 1 || len(queuedNow(t)) != 1 {
		t.Fatalf("stored %d, queued %d", stored, len(queuedNow(t)))
	}
	if got := routerStatus(t); got["ready"] != true || canon(t, got["queued_writes"]) != "1" || got["queued_error"] != "http_401" {
		t.Fatal(got)
	}
	if err := os.Remove(agentTokenFile); err != nil {
		t.Fatal(err)
	}
	sendOfflineQueue(context.Background())
	if w, err := CountOfflineWrites(); err != nil || w.Queued != 1 || w.Error != "token_unreadable" {
		t.Fatalf("%+v %v", w, err)
	}
}

func routerStatusError(t *testing.T) string {
	t.Helper()
	db, err := openOfflineDB(false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.close()
	state, err := db.state()
	if err != nil {
		t.Fatal(err)
	}
	return state.queueError
}

// What was queued before the token in the file was replaced, or before the server got another address, is still this
// router's to send. Another agent's queue is not.
func TestTheQueueFollowsANewTokenAndANewAddress(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	rememberNow(t, "before the token changed")
	saveWorkNow(t, "task.x", "OLD")
	setToken(t, routerTokenFile, "a-new-token")
	b.set(false, 0, "")
	if got := saveWorkNow(t, "task.x", "NEW"); got["reason"] != "earlier_save_waits" {
		t.Fatal(got)
	}
	if got := routerStatus(t); canon(t, got["queued_writes"]) != "3" {
		t.Fatal(got)
	}
	for sendOfflineQueue(context.Background()) {
	}
	if stored, _ := b.count(); stored != 1 || !slices.Equal(b.saved(), []string{"OLD", "NEW"}) {
		t.Fatal(stored, b.saved())
	}

	here := routerBaseURL
	routerBaseURL = "http://127.0.0.1:1" // nothing listens: queued as not connected
	rememberNow(t, "before the port changed")
	routerBaseURL = here
	if sendOfflineQueue(context.Background()) {
		t.Fatal("left something")
	}
	if stored, _ := b.count(); stored != 2 {
		t.Fatal(stored)
	}

	mine := routerTokenFile
	routerTokenFile = filepath.Join(t.TempDir(), "another-agent")
	setToken(t, routerTokenFile, "another-agents-token")
	b.set(false, 503, "")
	rememberNow(t, "by another agent")
	b.set(false, 0, "")
	routerTokenFile = mine
	sendOfflineQueue(context.Background())
	if w, err := CountOfflineWrites(); err != nil || w.Queued != 1 {
		t.Fatalf("%+v %v: another agent's write went out under this token", w, err)
	}
}

// arkism sync by hand has no settings of the desktop app: it takes the address and token the app wrote for its
// agents, and never sends a token to a port of this computer that only an old queue names.
func TestSyncByHandUsesTheDesktopApp(t *testing.T) {
	b := newBusyServer(t)
	b.set(false, 503, "")
	rememberNow(t, "from the desktop")
	b.set(false, 0, "")
	app, err := json.Marshal(map[string]any{"mode": "local", "url": routerBaseURL, "token_file": routerTokenFile,
		"scope": map[string]any{"workspace_id": "ws-a", "project_id": "proj-a"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_AGENT_CONNECTION", filepath.Join(t.TempDir(), "agents.json"))
	for _, name := range []string{"ARKISM_URL", "ARKISM_TOKEN_FILE", "ARKISM_AGENT_TOKEN_FILE"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil { // Setenv puts it back afterwards
			t.Fatal(err)
		}
	}
	routerBaseURL, routerTokenFile, agentTokenFile = "http://127.0.0.1:1", filepath.Join(t.TempDir(), "owner.token"), ""
	var out, errOut strings.Builder
	if code := offlineSyncMain(nil, nil, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "on this computer, not the one") {
		t.Fatalf("%d %q", code, errOut.String())
	}
	if _, pushes := b.count(); pushes != 0 {
		t.Fatal("sent to an address only the queue names")
	}
	if err := os.WriteFile(os.Getenv("ARKISM_AGENT_CONNECTION"), app, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_WORKSPACE", "")
	t.Setenv("ARKISM_PROJECT", "")
	pull := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sync/pull" {
			_, _ = w.Write([]byte(pageJSON(nil, nil, "1.1", false, true)))
			return
		}
		b.serve(w, r)
	})
	b.srv.Config.Handler = pull
	out.Reset()
	errOut.Reset()
	if code := offlineSyncMain(nil, nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "pushed 1 (applied 1") {
		t.Fatalf("%d %q %q", code, out.String(), errOut.String())
	}
	if host.Scope()["project_id"] != "proj-a" {
		t.Fatal(host.Scope())
	}
}
