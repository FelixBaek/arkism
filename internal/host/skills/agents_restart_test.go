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
	p := filepath.Join(home, file)
	write(t, p, text)
	old := time.Now().Add(-time.Hour) // the time tells a new file; its inode may be the old one's, freed by the first of the two writes
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	// A second name keeps the old file: without it the disk may give its number to the new one.
	if err := os.Link(p, filepath.Join(t.TempDir(), "before")); err != nil {
		t.Fatal(err)
	}
	if err := mcpRestart(agent, "wake", loadStash()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(p)
	if err != nil || after.ModTime().Before(old.Add(time.Minute)) {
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

// Another server is written in one line under [mcp_servers]: a table cannot be added to such a file. The restart
// says so before it takes anything out, so the server stays on and nothing is left in the stash.
func TestRestartLeavesAFileAloneThatWouldNotTakeTheEntryBack(t *testing.T) {
	home := mcpHome(t, map[string]any{})
	p := filepath.Join(home, ".codex/config.toml")
	text := "[mcp_servers]\nnotes = { command = \"notes-mcp\" }\n\n" + codexConfig[strings.Index(codexConfig, "[mcp_servers.wake]"):]
	write(t, p, text)
	if err := mcpRestart("codex", "wake", loadStash()); err == nil || strings.Contains(err.Error(), "꺼진 상태") {
		t.Fatal(err)
	}
	if got := mcpRead(t, p); got != text {
		t.Fatalf("the config was changed: %q", got)
	}
	if left := orMap(loadStash()["codex"]); len(left) != 0 {
		t.Fatal("stashed", left)
	}
}

// 켜기 after a restart that was stopped halfway puts the kept text back. Codex's own program would add the server
// without its working folder, its time limit and its list of tools.
func TestSwitchOnPutsBackWhatARestartKept(t *testing.T) {
	home := mcpHome(t, map[string]any{})
	calls := fakeAgentRun(t)
	p := filepath.Join(home, ".codex/config.toml")
	text, _, _ := strings.Cut(codexConfig, "\n[mcp_servers.wake.env]") // one with keys never goes to that program
	write(t, p, text)
	if err := codexFile.switchMCP("wake", false, loadStash()); err != nil || strings.Contains(mcpRead(t, p), "wake-mcp") {
		t.Fatal("not taken out", err)
	}
	if err := mcpSwitch("codex", "wake", true, loadStash()); err != nil {
		t.Fatal(err)
	}
	if got := mcpRead(t, p); got != text || len(*calls) != 0 {
		t.Fatalf("%q %v", got, *calls)
	}
}

// The ordinary switch in Codex: off goes through Codex's own program, and on gives back everything the entry had. Its
// list of servers says nothing of the time limit, and its program cannot add a server with headers.
func TestCodexOffAndOnKeepsTheWholeEntry(t *testing.T) {
	const entry = "[mcp_servers.docs]\nurl = \"https://docs.example/mcp\"\nbearer_token_env_var = \"DOCS_TOKEN\"\nstartup_timeout_sec = 40\nhttp_headers = { X-Team = \"a\" }\n"
	home := mcpHome(t, map[string]any{})
	p := filepath.Join(home, ".codex/config.toml")
	write(t, p, codexConfig+"\n"+entry)
	codexServers = func() map[string]any {
		_, _, defs, err := codexFile.load()
		if err != nil {
			t.Fatal(err)
		}
		live := map[string]any{}
		for name, d := range defs {
			live[name] = d.canon
		}
		return live
	}
	agentRun = func(_ time.Duration, args ...string) (string, error) {
		if args[2] != "remove" {
			t.Fatal("not the way back", args)
		}
		out, err := codexFile.remove(mcpRead(t, p), args[3])
		if err != nil {
			t.Fatal(err)
		}
		write(t, p, out)
		return "", nil
	}
	for _, name := range []string{"docs", "wake"} {
		for _, on := range []bool{false, true} {
			if err := mcpSwitch("codex", name, on, loadStash()); err != nil {
				t.Fatal(name, on, err)
			}
			if has := codexServers()[name] != nil; has != on {
				t.Fatal(name, on, mcpRead(t, p))
			}
		}
	}
	if got := strings.TrimRight(mcpRead(t, p), "\n") + "\n"; got != strings.Replace(codexConfig, "\n[mcp_servers.wake]", "\n"+entry+"\n[mcp_servers.wake]", 1) {
		t.Fatalf("%q", got)
	}
}

// What was kept without the text of the entry, for example before an update, still knows the variable of the sign-in.
func TestCodexOnKeepsTheSignInVariableNextToHeaders(t *testing.T) {
	home := mcpHome(t, map[string]any{})
	p := filepath.Join(home, ".codex/config.toml")
	write(t, p, codexConfig)
	if err := saveStash(map[string]any{"codex": map[string]any{"docs": map[string]any{"type": "http", "url": "https://docs.example/mcp",
		"bearer_token_env_var": "DOCS_TOKEN", "headers": map[string]any{"X-Team": "a"}, "_enabled": true}}}); err != nil {
		t.Fatal(err)
	}
	if err := mcpSwitch("codex", "docs", true, loadStash()); err != nil {
		t.Fatal(err)
	}
	want := "[mcp_servers.docs]\nurl = \"https://docs.example/mcp\"\nbearer_token_env_var = \"DOCS_TOKEN\"\nhttp_headers = { X-Team = \"a\" }\n"
	if got := mcpRead(t, p); got != codexConfig+"\n"+want {
		t.Fatalf("%q", got)
	}
}

// An agent whose settings cannot be read looks as if it had no server at all. What is kept for this one may then be
// all there is of it, so it is not thrown away.
func TestRemoveKeepsTheSettingsWhenAnAgentCannotBeRead(t *testing.T) {
	for _, c := range []struct{ name, file, text, label string }{
		{"a file agent", ".gemini/settings.json", "{ not json", "Gemini CLI"},
		{"Codex", ".codex/config.toml", "[mcp_servers.wake\n", "Codex"},
		{"Codex, whose program did not answer", ".codex/config.toml", codexConfig, "Codex"},
		{"Claude Code", ".claude.json", "{ not json", "Claude Code"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := mcpHome(t, map[string]any{})
			stash := map[string]any{"grok": map[string]any{"wake": map[string]any{"type": "stdio", "command": "wake-mcp"}}}
			if err := saveStash(stash); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(home, c.file), c.text)
			err := applyRequest(map[string]any{"agent": "shared", "kind": "mcp_remove", "name": "wake", "enabled": false}, loadStash())
			if err == nil || !strings.HasPrefix(err.Error(), c.label+"의 설정을 읽지 못해") {
				t.Fatal(err)
			}
			if orMap(loadStash()["grok"])["wake"] == nil {
				t.Fatal("the kept settings are gone")
			}
		})
	}
}
