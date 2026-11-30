package capture

import (
	"encoding/json"
	"os"
	"testing"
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
