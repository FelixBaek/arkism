package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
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
		payload := strings.NewReader(`{"hook_event_name":"pre_llm_call","extra":{"user_message":"private fixture marker"}}`)
		if code := winHookMain("hermes", payload, &out, &diagnostics); code != 0 || out.Len() != 0 || diagnostics.Len() == 0 || strings.Contains(diagnostics.String(), "private fixture marker") {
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
	t.Setenv("TERMINAL_CWD", project)
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(root, "settings.json"))
	if hermesWorkingDirectory(reported) != "" {
		t.Fatal("accepted a package path from a different process directory")
	}
	t.Chdir(reported)
	if got := hermesWorkingDirectory(reported); got != project {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(project, ".arkism-ignore"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !captureSkipped(hermesWorkingDirectory(reported)) {
		t.Fatal("excluded terminal project accepted")
	}
	t.Setenv("TERMINAL_CWD", "relative")
	if hermesWorkingDirectory(reported) != "" {
		t.Fatal("relative terminal project accepted")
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
