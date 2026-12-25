package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

const codexConfig = `model = "gpt-5.5"

[profiles.fast]
model = "gpt-5.5-mini"

[mcp_servers.wake]
command = "wake-mcp" # local
args = ["--db", "x"]
cwd = "/srv/wake"
startup_timeout_sec = 40
enabled_tools = ["ring"]

[mcp_servers.wake.env]
A = "2"
`

func mcpRestart(agent, name string, stash map[string]any) error {
	return applyRequest(map[string]any{"agent": agent, "kind": "mcp_restart", "name": name, "enabled": true}, stash)
}

// A restart writes the file anew and leaves every byte of it as it was, also the settings that only that
// agent knows (the samples have the server last: one from the middle moves to the end, as with off and on).
// A sync that was stopped between taking the server out and putting it back ends the same way.
func TestRestartPutsTheSameEntryBack(t *testing.T) {
	for _, c := range []struct{ agent, file, text string }{
		{"gemini", ".gemini/settings.json", geminiSettings},
		{"zcode", ".zcode/cli/config.json", zcodeConfig},
		{"grok", ".grok/config.toml", grokConfig},
		{"codex", ".codex/config.toml", codexConfig},
	} {
		t.Run(c.agent, func(t *testing.T) {
			home := mcpHome(t, map[string]any{})
			t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
			p := filepath.Join(home, c.file)
			write(t, p, c.text)
			before, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := mcpRestart(c.agent, "wake", loadStash()); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(p)
			if err != nil || os.SameFile(before, after) {
				t.Fatal("the config was not written again", err)
			}
			if got := mcpRead(t, p); got != c.text {
				t.Fatalf("after a restart %q", got)
			}
			if left := orMap(loadStash()[c.agent]); len(left) != 0 {
				t.Fatal("still stashed", left)
			}

			off := switches[c.agent]
			if c.agent == "codex" { // its switch uses the Codex CLI, which is not here
				off = codexFile.switchMCP
			}
			if err := off("wake", false, loadStash()); err != nil || strings.Contains(mcpRead(t, p), "wake-mcp") {
				t.Fatal("not taken out", err)
			}
			if err := mcpRestart(c.agent, "wake", loadStash()); err != nil {
				t.Fatal(err)
			}
			if got := mcpRead(t, p); got != c.text {
				t.Fatalf("after a stopped restart %q", got)
			}
		})
	}
}

// A server that an agent does not have is not given to it: only 켜기 copies a definition from another agent.
func TestRestartNeverCopiesAServerFromAnotherAgent(t *testing.T) {
	home := mcpHome(t, map[string]any{"cf": map[string]any{"type": "http", "url": "https://mcp.example/mcp"}})
	p := filepath.Join(home, ".gemini/settings.json")
	write(t, p, geminiSettings)
	if err := mcpRestart("gemini", "cf", loadStash()); err == nil {
		t.Fatal("restarted a server the agent does not have")
	}
	if got := mcpRead(t, p); got != geminiSettings {
		t.Fatalf("%q", got)
	}
	if err := mcpRestart("cursor", "cf", loadStash()); err == nil {
		t.Fatal("restarted for an agent without a switch")
	}
}

func TestRestartOfAClaudeCodeServer(t *testing.T) {
	def := map[string]any{"type": "stdio", "command": "wake-mcp", "args": []any{"--db", "x"}, "env": map[string]any{"A": "1"}}
	live := map[string]any{"wake": def}
	mcpHome(t, live)
	var steps []string
	broken := false
	old := agentRun
	t.Cleanup(func() { agentRun = old })
	agentRun = func(_ time.Duration, args ...string) (string, error) { // the fake CLI edits its own list of servers
		steps = append(steps, args[2])
		switch {
		case args[2] == "remove":
			delete(live, args[3])
		case broken:
			return "", runtimeError{"claude: no space left"}
		default:
			v, err := host.Loads(args[4])
			if err != nil {
				return "", err
			}
			live[args[3]] = v
		}
		return "", nil
	}
	if err := mcpRestart("claude_code", "wake", loadStash()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(steps, " ") != "remove add-json" || canon(t, live["wake"]) != canon(t, def) {
		t.Fatal(steps, live)
	}
	if left := orMap(loadStash()["claude_code"]); len(left) != 0 {
		t.Fatal("still stashed", left)
	}

	// The agent's own program fails to take it back: the person is told that it is off, and nothing is lost.
	broken = true
	err := mcpRestart("claude_code", "wake", loadStash())
	if err == nil || !strings.Contains(err.Error(), "꺼진 상태") || !strings.Contains(err.Error(), "no space left") {
		t.Fatal(err)
	}
	if saved := orMap(loadStash()["claude_code"])["wake"]; canon(t, saved) != canon(t, def) {
		t.Fatal("definition lost", saved)
	}
	broken = false
	if err := mcpSwitch("claude_code", "wake", true, loadStash()); err != nil || canon(t, live["wake"]) != canon(t, def) {
		t.Fatal(err, live)
	}
}
