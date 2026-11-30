package capture

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
