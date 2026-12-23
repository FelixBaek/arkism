package host

import (
	"os"
	"strings"
	"testing"
)

// The routers that one MCP client starts after lost connections are one session, so a lease stays its own.
func TestMCPSessionIsTheOneOfTheClient(t *testing.T) {
	label := strings.Repeat("ab", 16)
	t.Setenv("ARKISM_MCP_SESSION", label)
	if got := mcpSession(); got != label {
		t.Fatal(got)
	}
	if v, set := os.LookupEnv("ARKISM_MCP_SESSION"); set {
		t.Fatal("an agent started from here would share the session", v)
	}
	seen := map[string]bool{label: true}
	for _, bad := range []string{"", "short", label + "\nx", strings.ToUpper(label)} {
		t.Setenv("ARKISM_MCP_SESSION", bad)
		got := mcpSession()
		if !mcpSessionRx.MatchString(got) || seen[got] {
			t.Fatalf("%q gave %q", bad, got)
		}
		seen[got] = true
	}
	payload, err := handoffPayload("acquire_lease", map[string]any{"resource_key": "file:a"})
	if err != nil || payload["session_id"] != "mcp-"+MCPSession {
		t.Fatal(payload, err)
	}
}
