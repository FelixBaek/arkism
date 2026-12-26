package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// Antigravity gets its hooks, the MCP server and the rules where it is installed, without making Gemini CLI look
// installed; what the person has there stays, a reconnect changes nothing, and disconnecting gives the files back.
func TestInstAntigravityIsConnectedAndTakenOut(t *testing.T) {
	root := instInstallFixture(t)
	instRun(t, root)
	if exists(filepath.Join(root, ".gemini")) {
		t.Fatal("absent Antigravity written")
	}
	config := filepath.Join(root, ".gemini", "config")
	hooks, servers, rules := filepath.Join(config, "hooks.json"), filepath.Join(config, "mcp_config.json"), filepath.Join(root, ".gemini", "GEMINI.md")
	const mine = `{"lint": {"enabled": false, "PostToolUse": [{"matcher": "write_file", "hooks": [{"command": "keep"}]}]}, "arkism": {"Stop": [{"command": "mine too"}]}}`
	for path, text := range map[string]string{filepath.Join(root, ".gemini", "antigravity-cli", "settings.json"): `{}`, hooks: mine,
		servers: "", // as Antigravity's first start leaves it
		rules:   "# Mine\n\nKeep this rule.\n"} {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o600)
	}
	instRun(t, root)
	once := instTree(t, filepath.Join(root, ".gemini"))
	instRun(t, root)
	if again := instTree(t, filepath.Join(root, ".gemini")); !eq(anyMap(once), anyMap(again)) {
		t.Fatal("a second connection changed files", once, again)
	}
	client := filepath.Join(root, ".config", "arkism", instClient)
	command, _ := instAgyCommand(client, instClient != "arkism")
	ours := []any{map[string]any{"type": "command", "command": command, "timeout": 45}}
	want := map[string]any{"lint": instLoad(t, hooks)["lint"],
		"arkism": map[string]any{"Stop": []any{map[string]any{"command": "mine too"}}, "SessionStart": ours, "PreInvocation": ours}}
	if got := instLoad(t, hooks); !eq(got, want) || !strings.Contains(host.MustDumps(got["lint"], host.DumpOpts{}), "keep") {
		t.Fatal(got)
	}
	if got := instLoad(t, servers); !eq(got, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": client, "args": []any{"windows", "mcp", "antigravity"}}}}) {
		t.Fatal(got)
	}
	if text := lfText(t, rules); !strings.Contains(text, "Keep this rule.") || strings.Count(text, "`skill-router` MCP") == 0 {
		t.Fatal(text)
	}
	if exists(filepath.Join(root, ".gemini", "settings.json")) {
		t.Fatal("Gemini CLI was connected without being there")
	}

	if _, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local")); err != nil {
		t.Fatal(err)
	}
	before, _ := loadObjBytes([]byte(mine))
	if got := instLoad(t, hooks); !eq(got, before) {
		t.Fatal("hooks not given back", got)
	}
	if got := instLoad(t, servers); len(got["mcpServers"].(map[string]any)) != 0 || lfText(t, rules) != "# Mine\n\nKeep this rule.\n" {
		t.Fatal("something of ours was left", got, lfText(t, rules))
	}
	for path, text := range instTree(t, filepath.Join(root, ".gemini")) {
		if instClientIn(text) {
			t.Fatal("still names our program", path)
		}
	}
}

func anyMap(in map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Switched off in Antigravity itself, the hook, the server and its tools stay off through a reconnect.
func TestInstAntigravityKeepsWhatThePersonSwitchedOff(t *testing.T) {
	root := instInstallFixture(t)
	config := filepath.Join(root, ".gemini", "config")
	os.MkdirAll(filepath.Join(root, ".gemini", "antigravity"), 0o755)
	instRun(t, root)
	hooks, servers := filepath.Join(config, "hooks.json"), filepath.Join(config, "mcp_config.json")
	hook := instLoad(t, hooks)
	hook["arkism"].(map[string]any)["enabled"] = false
	server := instLoad(t, servers)
	entry := server["mcpServers"].(map[string]any)["skill-router"].(map[string]any)
	entry["disabled"], entry["disabledTools"], entry["command"] = true, []any{"remember"}, filepath.Join(root, "older", ".config", "arkism", "arkism")
	os.WriteFile(hooks, []byte(dumps(hook)), 0o600)
	os.WriteFile(servers, []byte(dumps(server)), 0o600)
	instRun(t, root)
	if got := instLoad(t, hooks)["arkism"].(map[string]any); got["enabled"] != false || len(got) != 3 {
		t.Fatal(got)
	}
	got := instLoad(t, servers)["mcpServers"].(map[string]any)["skill-router"].(map[string]any)
	if got["disabled"] != true || !eq(got["disabledTools"], []any{"remember"}) || got["command"] != filepath.Join(root, ".config", "arkism", instClient) {
		t.Fatal(got)
	}
}

func TestInstAntigravityLeavesAnUnreadableFileAlone(t *testing.T) {
	for file, text := range map[string]string{"hooks.json": `{"arkism": [1]}`, "mcp_config.json": `{"mcpServers": {"skill-router": {"command": "mine"}}}`} {
		root := instInstallFixture(t)
		config := filepath.Join(root, ".gemini", "config")
		os.MkdirAll(config, 0o755)
		os.MkdirAll(filepath.Join(root, ".gemini", "antigravity"), 0o755)
		os.WriteFile(filepath.Join(config, file), []byte(text), 0o600)
		before := instTree(t, filepath.Join(root, ".gemini"))
		summary, _, err := instInstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
		if err != nil {
			t.Fatal(err)
		}
		if skipped, _ := summary.Get("skipped"); !eq(skipped, []any{filepath.Join(config, file)}) || !eq(anyMap(before), anyMap(instTree(t, filepath.Join(root, ".gemini")))) {
			t.Fatal(file, skipped)
		}
	}
}

// cmd.exe loses a quoted program followed by arguments, so the Windows line has neither quotes nor spaces.
func TestInstAntigravityWindowsCommand(t *testing.T) {
	root := t.TempDir()
	for name, want := range map[string]string{
		"felix":      filepath.Join(root, "felix", ".config", "arkism", "hook-antigravity.cmd"),
		"felix baek": `..\..\.config\arkism\hook-antigravity.cmd`,
	} {
		home := filepath.Join(root, name)
		folder := filepath.Join(home, ".config", "arkism")
		s := newInstSaver(folder, "")
		if err := instAntigravity(s, home, filepath.Join(folder, "arkism.exe"), true); err != nil {
			t.Fatal(err)
		}
		hook := instLoad(t, filepath.Join(home, ".gemini", "config", "hooks.json"))["arkism"].(map[string]any)["PreInvocation"].([]any)[0].(map[string]any)
		if hook["command"] != want || !instOurs(host.Obj{{Key: "command", Value: want}}) {
			t.Fatal(hook)
		}
		if wrapper := lfText(t, filepath.Join(folder, "hook-antigravity.cmd")); wrapper != "@echo off\n\"%~dp0arkism.exe\" windows hook antigravity\n" {
			t.Fatal(wrapper)
		}
	}
}
