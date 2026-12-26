package capture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestHermesNativeHookRequiresItsOwnReaderAndLocalEndpoint(t *testing.T) {
	dir := winFixture(t)
	token := filepath.Join(dir, "test.token")
	if err := os.WriteFile(token, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", "")
	for _, url := range []string{"http://127.0.0.1:12345", "http://127.0.0.1:12345/foreign", "https://example.invalid"} {
		raw, err := json.Marshal(winLocalConn{Mode: "local", URL: url, TokenFile: token})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(winLocalConnPath(), raw, 0600); err != nil {
			t.Fatal(err)
		}
		var out, diagnostics strings.Builder
		payload := []byte(`{"hook_event_name":"pre_llm_call","extra":{"user_message":"private fixture marker"}}`)
		if code := winHermesTurn(payload, &out, &diagnostics); code != 0 || out.Len() != 0 || diagnostics.Len() == 0 || strings.Contains(diagnostics.String(), "private fixture marker") {
			t.Fatal("invalid connection must return no context and a content-free diagnostic")
		}
	}
}

func TestHermesStoreLauncherUsesLocalProjectOnlyFromInstalledPayload(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows Store launcher")
	}
	root, project := t.TempDir(), t.TempDir()
	reported := filepath.Join(root, "WindowsApps", "NousResearchInc.HermesAgent_1_x64__sznbd6dv1j3v4", "app", "resources", "agent-payload", "hermes-agent")
	if err := os.MkdirAll(reported, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ProgramFiles", root)
	makeHermesSession(t, project)
	t.Setenv("TERMINAL_CWD", t.TempDir())
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(root, "settings.json"))
	if hermesWorkingDirectory(reported, "session-1") != "" {
		t.Fatal("accepted a package path from a different process directory")
	}
	t.Chdir(reported)
	if got := hermesWorkingDirectory(reported, "session-1"); got != project {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(project, ".arkism-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !captureSkipped(hermesWorkingDirectory(reported, "session-1")) {
		t.Fatal("excluded terminal project accepted")
	}
	if hermesWorkingDirectory(reported, "unknown-session") != "" {
		t.Fatal("used an unrelated session or the terminal fallback")
	}
}

func TestHermesManagedProfileSeparatesReadOnlyAndCapture(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "reader")
	if err := os.WriteFile(token, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	c := winLocalConn{Mode: "local", URL: "http://127.0.0.1:12345", TokenFile: token}
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", "")
	if _, ok := winHermesEnvironment(c); ok {
		t.Fatal("missing external reader")
	}
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", token)
	env, ok := winHermesEnvironment(c)
	if !ok || !slices.Contains(env, "ARKISM_HERMES_READ_ONLY=1") {
		t.Fatal("reader profile")
	}
	c.CaptureTokenFile = token
	if _, ok := winHermesEnvironment(c); ok {
		t.Fatal("missing DB identity")
	}
	if err := os.WriteFile(filepath.Join(dir, "capture.runtime-id"), []byte(strings.Repeat("a", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	c.Scope.WorkspaceID = "qa"
	if _, ok := winHermesEnvironment(c); ok {
		t.Fatal("partial scope")
	}
	c.Scope.ProjectID = "project"
	c.Scope.UserID = "user"
	env, ok = winHermesEnvironment(c)
	if !ok || !slices.Contains(env, "ARKISM_HERMES_READ_ONLY=0") {
		t.Fatal("capture helper")
	}
	c.Scope.UserID = "other"
	other, ok := winHermesEnvironment(c)
	if !ok || env[len(env)-1] == other[len(other)-1] {
		t.Fatal("different users shared a capture spool")
	}
}

func TestHermesLegacyScopeBindsTheQueuedTurnToItsUserAndAgent(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "capture.token")
	for name, body := range map[string]string{token: "synthetic", filepath.Join(dir, "capture.runtime-id"): strings.Repeat("b", 64)} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := winLocalConn{Mode: "local", URL: "http://127.0.0.1:12345", CaptureTokenFile: token}
	t.Setenv("ARKISM_WORKSPACE", "trial")
	t.Setenv("ARKISM_PROJECT", "example")
	t.Setenv("ARKISM_AGENT", "")
	seen := map[string]bool{}
	for _, tc := range []struct{ user, agent string }{{"a", ""}, {"b", ""}, {"b", "assistant"}} {
		t.Setenv("ARKISM_USER", tc.user)
		t.Setenv("ARKISM_AGENT", tc.agent)
		settings, ok := winHermesEnvironment(c)
		if !ok || !slices.Contains(settings, "ARKISM_USER="+tc.user) {
			t.Fatal("missing client scope")
		}
		var state string
		for _, setting := range settings {
			if strings.HasPrefix(setting, "ARKISM_CAPTURE_STATE=") {
				state = setting
			}
		}
		if state == "" || seen[state] {
			t.Fatal("two different scopes share the same queue")
		}
		seen[state] = true
	}
}

// The Windows wrapper invokes its own executable. Dispatch that one child
// invocation to the real hook so this test exercises its pipes and environment.
func TestMain(m *testing.M) {
	if os.Getenv("ARKISM_TEST_HERMES_CHILD") == "1" && slices.Equal(os.Args[1:], []string{"capture", "hermes-turn"}) {
		os.Exit(hermesHookMainWithDiagnostic(os.Stdin, os.Stdout, os.Stderr))
	}
	// A test that names no settings of its own must not note anything beside this computer's.
	dir, err := os.MkdirTemp("", "capture-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "capture.json"))
	os.Setenv("ARKISM_AGY_BIN", filepath.Join(dir, "no-agy")) // nor start this computer's program
	os.Setenv("HERMES_HOME", filepath.Join(dir, "no-hermes")) // nor read this computer's conversations
	host.AgentsState, capState = dir, filepath.Join(dir, "state")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestHermesNativeReaderSubprocessUsesProfileAndFiltersContext(t *testing.T) {
	dir := winFixture(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HERMES_HOME", dir)
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("ARKISM_AGENTS_STATE", dir)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_TEST_HERMES_CHILD", "1")
	t.Setenv("ARKISM_RECALL_BUDGET", "user=2:1500")
	t.Setenv("ARKISM_HERMES_RECALL_DESTINATION", "external:qa")
	t.Setenv("ARKISM_HERMES_RECALL_MODEL", "test-model")
	reader := filepath.Join(dir, "reader.token")
	if err := os.WriteFile(reader, []byte("synthetic-reader"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", reader)
	requests := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.URL.Path != "/v1/search" || r.Header.Get("Authorization") != "Bearer synthetic-reader" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "invalid fixture request", 400)
			return
		}
		requests <- body
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"items":[{"id":"qa-public","kind":"user","sensitivity":"internal","text":"Synthetic orchard note."},{"id":"qa-private","kind":"user","sensitivity":"private","text":"Hidden orchard note."}]}`))
	}))
	defer server.Close()
	profile := winLocalConn{Mode: "local", URL: server.URL, TokenFile: reader}
	profile.Scope.WorkspaceID, profile.Scope.ProjectID, profile.Scope.UserID = "test", "qa", "owner"
	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(winLocalConnPath(), raw, 0600); err != nil {
		t.Fatal(err)
	}
	event := map[string]any{"hook_event_name": "pre_llm_call", "session_id": "orchard", "cwd": dir,
		"extra": map[string]any{"turn_id": "orchard:one", "platform": "cli", "model": "test-model", "user_message": "Recall the orchard note."}}
	var out, diagnostic strings.Builder
	if winHermesTurn([]byte(dumps(event)), &out, &diagnostic) != 0 || diagnostic.Len() != 0 || !strings.Contains(out.String(), "Synthetic orchard note.") || strings.Contains(out.String(), "Hidden orchard note.") {
		t.Fatalf("unexpected hook result: %s %s", out.String(), diagnostic.String())
	}
	select {
	case req := <-requests:
		scope := req["scope"].(map[string]any)
		if scope["user_id"] != "owner" || scope["workspace_id"] != "test" || scope["project_id"] != "qa" || req["destination"] != "external:qa" {
			t.Fatal("incorrect search scope")
		}
	default:
		t.Fatal("missing search request")
	}
}

func makeHermesSession(t *testing.T, project string) {
	t.Helper()
	profile := t.TempDir()
	t.Setenv("HERMES_HOME", profile)
	db, err := sqlite.Open(filepath.Join(profile, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Exec("CREATE TABLE sessions(id TEXT PRIMARY KEY,cwd TEXT)"); err != nil {
		t.Fatal(err)
	}
	stmt, _, err := db.Prepare("INSERT INTO sessions VALUES ('session-1',?)")
	if err != nil {
		t.Fatal(err)
	}
	if err = stmt.BindText(1, project); err != nil {
		t.Fatal(err)
	}
	if err = stmt.Exec(); err != nil {
		t.Fatal(err)
	}
	stmt.Close()
}

func TestHermesSessionProjectReadsOnlyRequestedSession(t *testing.T) {
	t.Setenv("HERMES_HOME", t.TempDir())
	if project := hermesSessionProject("session-1"); project != "" {
		t.Fatal("missing store returned a project")
	}
	want := t.TempDir()
	makeHermesSession(t, want)
	if got := hermesSessionProject("session-1"); got != want {
		t.Fatalf("project = %q", got)
	}
	if got := hermesSessionProject("other"); got != "" {
		t.Fatal("used another session's working folder")
	}
}

func TestHermesStoreSessionFolderValidation(t *testing.T) {
	payload, project := t.TempDir(), t.TempDir()
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	makeHermesSession(t, project)
	if hermesStoreWorkingDirectory(payload, "session-1") != "" {
		t.Fatal("accepted the wrong process folder")
	}
	t.Chdir(payload)
	if got := hermesStoreWorkingDirectory(payload, "session-1"); got != project {
		t.Fatal("missing the bound project", got)
	}
	if got := hermesStoreWorkingDirectory(payload, "foreign"); got != "" {
		t.Fatal("searched outside the bound session", got)
	}
	makeHermesSession(t, "relative")
	if got := hermesStoreWorkingDirectory(payload, "session-1"); got != "" {
		t.Fatal("accepted a relative project", got)
	}
	makeHermesSession(t, filepath.Join(project, "missing"))
	if got := hermesStoreWorkingDirectory(payload, "session-1"); got != "" {
		t.Fatal("accepted a missing project", got)
	}
}

func TestHermesSessionDatabaseWithoutWorkspaceColumn(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("HERMES_HOME", profile)
	db, err := sqlite.Open(filepath.Join(profile, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = db.Exec("CREATE TABLE sessions(id TEXT PRIMARY KEY)")
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	if got := hermesSessionProject("session-1"); got != "" {
		t.Fatal("returned project from incompatible session schema", got)
	}
}
