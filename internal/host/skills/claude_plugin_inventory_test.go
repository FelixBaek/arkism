package skills

import (
	"encoding/json"
	"github.com/FelixBaek/arkism/internal/host"
	"testing"
	"time"
)

func TestClaudePluginInventoryRefreshKeepsFailureAndClearsRealEmpty(t *testing.T) {
	useLegacyCodexPluginFixture(t)
	old := agentRun
	t.Cleanup(func() { agentRun = old })
	previous := []any{map[string]any{"name": "probe@local", "version": "1.0", "agents": map[string]any{"claude_code": "off"}}}
	for _, tc := range []struct {
		raw  string
		err  error
		want int
	}{{"", errTimeoutExpired, 1}, {"{}", nil, 1}, {"[]", nil, 0}} {
		agentRun = func(_ time.Duration, args ...string) (string, error) {
			if args[0] == claudeBin {
				return tc.raw, tc.err
			}
			return `{"installed":[]}`, nil
		}
		got := inventoryPlugins(previous)
		if len(got) != tc.want {
			t.Fatalf("inventory size %d want %d", len(got), tc.want)
		}
		if len(got) > 0 {
			r := got[0].(host.Obj)
			if objGet(r, "note") == nil || objGet(objGet(r, "agents").(host.Obj), "claude_code") != "off" {
				b, _ := json.Marshal(r)
				t.Fatal(string(b))
			}
		}
	}
}
