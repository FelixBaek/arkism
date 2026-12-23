package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestManagedLocalCommandScope(t *testing.T) {
	for _, key := range []string{"ARKISM_URL", "ARKISM_TOKEN_FILE", "ARKISM_ORIGIN", "ARKISM_CLIENT", "ARKISM_PC_LOCAL", "ARKISM_REPO_TAGS", "ARKISM_RUNTIME", "ARKISM_PROJECT", "ARKISM_WORKSPACE", "ARKISM_USER"} {
		t.Setenv(key, "")
	}
	var c winLocalConn
	if err := json.Unmarshal([]byte(`{"mode":"local","scope":{"workspace_id":"ws-a","project_id":"proj-a","user_id":"user-a"}}`), &c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_PROJECT", "explicit-project")
	if _, err := winLocalCommand(c, "codex", "mcp"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ARKISM_WORKSPACE") != "ws-a" || os.Getenv("ARKISM_PROJECT") != "explicit-project" || os.Getenv("ARKISM_USER") != "user-a" {
		t.Fatal("local agent scope did not respect profile and explicit override")
	}
	t.Setenv("ARKISM_USER", "")
	if _, err := winLocalCommand(winLocalConn{}, "codex", "mcp"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ARKISM_USER") != "" {
		t.Fatal("legacy profile changed default scope")
	}
}

// An MCP client starts its router again after a drop, and the app's settings may have changed by then.
func TestLocalSettingsAreReadAgain(t *testing.T) {
	for _, key := range []string{"ARKISM_URL", "ARKISM_TOKEN_FILE", "ARKISM_ORIGIN", "ARKISM_CLIENT", "ARKISM_PC_LOCAL", "ARKISM_REPO_TAGS", "ARKISM_RUNTIME", "ARKISM_PROJECT", "ARKISM_USER", "ARKISM_SKILL_MAX_CHARS", "ARKISM_MCP_SESSION"} {
		t.Setenv(key, "")
	}
	t.Setenv("ARKISM_WORKSPACE", "explicit")
	t.Cleanup(func() { clear(winLocalSet) })
	dir := t.TempDir()
	budget := filepath.Join(dir, "codex-skill-max-chars.txt")
	if err := os.WriteFile(budget, []byte("1000"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := winLocalConn{TokenFile: filepath.Join(dir, "agent.token")}
	c.Scope.WorkspaceID, c.Scope.ProjectID, c.Scope.UserID = "ws", "first", "user"
	check := func(project, user, chars string) {
		t.Helper()
		if _, err := winLocalCommand(c, "codex", "mcp"); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"ARKISM_WORKSPACE": "explicit", "ARKISM_PROJECT": project, "ARKISM_USER": user, "ARKISM_SKILL_MAX_CHARS": chars, "ARKISM_MCP_SESSION": host.MCPSession} {
			if got := os.Getenv(key); got != want {
				t.Fatalf("%s=%q, want %q", key, got, want)
			}
		}
	}
	check("first", "user", "1000")
	c.Scope.ProjectID, c.Scope.UserID = "second", ""
	if err := os.Remove(budget); err != nil {
		t.Fatal(err)
	}
	check("second", "", "")
}
