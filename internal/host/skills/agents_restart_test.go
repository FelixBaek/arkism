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
		t.Run(c.agent, func(t *testing.T) { restartKeepsTheFile(t, c.agent, c.file, c.text) })
	}
}

func restartKeepsTheFile(t *testing.T, agent, file, text string) {
	t.Helper()
	home := mcpHome(t, map[string]any{})
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	p := filepath.Join(home, file)
	write(t, p, text)
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := mcpRestart(agent, "wake", loadStash()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(p)
	if err != nil || os.SameFile(before, after) {
		t.Fatal("the config was not written again", err)
	}
	if got := mcpRead(t, p); got != text {
		t.Fatalf("after a restart %q", got)
	}
	if left := orMap(loadStash()[agent]); len(left) != 0 {
		t.Fatal("still stashed", left)
	}

	off := switches[agent]
	if agent == "codex" { // its switch uses the Codex CLI, which is not here
		off = codexFile.switchMCP
	}
	if err := off("wake", false, loadStash()); err != nil || strings.Contains(mcpRead(t, p), "wake-mcp") {
		t.Fatal("not taken out", err)
	}
	if err := mcpRestart(agent, "wake", loadStash()); err != nil {
		t.Fatal(err)
	}
	if got := mcpRead(t, p); got != text {
		t.Fatalf("after a stopped restart %q", got)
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

// listedServer is where the inventory finds a server of Gemini CLI or Grok: in the agent's own file or in the stash.
func listedServer(name string) string {
	var where []string
	held, stash := fileAgentServers(), loadStash()
	for _, agent := range []string{"gemini", "grok"} {
		if held[agent][name] != nil {
			where = append(where, agent)
		}
		if orMap(stash[agent])[name] != nil {
			where = append(where, agent+" stash")
		}
	}
	return strings.Join(where, ", ")
}

// Taking a server off the list drops the settings kept for it, and an entry that an agent has in its own file as
// switched off. While an agent has it on nothing is touched, and doing it twice is no error.
func TestRemoveForgetsAServerThatIsOffEverywhere(t *testing.T) {
	home := mcpHome(t, map[string]any{})
	grok, gemini := filepath.Join(home, ".grok/config.toml"), filepath.Join(home, ".gemini/settings.json")
	write(t, grok, strings.Replace(grokConfig, "command = \"wake-mcp\" # local\n", "command = \"wake-mcp\"\nenabled = false\n", 1))
	write(t, gemini, geminiSettings)
	remove := func(name string) error {
		return applyRequest(map[string]any{"agent": "shared", "kind": "mcp_remove", "name": name, "enabled": false}, loadStash())
	}
	if err := remove("wake"); err == nil || err.Error() != "Gemini CLI에서 아직 켜져 있어요. 먼저 꺼 주세요" {
		t.Fatal(err)
	}
	if got := mcpRead(t, gemini); got != geminiSettings {
		t.Fatalf("a server that is on was touched: %q", got)
	}
	if err := mcpSwitch("gemini", "wake", false, loadStash()); err != nil {
		t.Fatal(err)
	}
	if got := listedServer("wake"); got != "gemini stash, grok" {
		t.Fatal("before the removal", got)
	}
	for range 2 {
		if err := remove("wake"); err != nil {
			t.Fatal(err)
		}
		if got := listedServer("wake"); got != "" || strings.Contains(mcpRead(t, grok), "wake") {
			t.Fatal("still there", got, mcpRead(t, grok))
		}
	}
	if got := listedServer("github"); got != "gemini, grok" {
		t.Fatal("another server went with it", got)
	}
	if err := remove("no such name"); err == nil {
		t.Fatal("a name no agent takes was accepted")
	}
}
