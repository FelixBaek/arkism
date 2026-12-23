package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Disconnecting takes out exactly what connecting put in: the user's own hooks, MCP servers and
// notes stay, files the installer created are removed, and every change is backed up.
func TestInstUninstallUndoesTheInstallAndKeepsEverythingElse(t *testing.T) {
	root := instInstallFixture(t)
	codex := filepath.Join(root, ".codex")
	os.MkdirAll(codex, 0o755)
	os.WriteFile(filepath.Join(codex, "config.toml"), []byte("[mcp_servers.other]\ncommand=\"keep\"\n"), 0o644)
	os.WriteFile(filepath.Join(codex, "hooks.json"), []byte(`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "keep hook"}]}]}}`), 0o644)
	os.WriteFile(filepath.Join(codex, "AGENTS.md"), []byte("# Mine\n\n## Other\nKeep this rule.\n"), 0o644)
	os.MkdirAll(filepath.Join(root, ".claude"), 0o755)
	os.WriteFile(filepath.Join(root, ".claude", "settings.json"), []byte(`{"model": "opus", "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "mine"}]}]}}`), 0o644)
	os.WriteFile(filepath.Join(root, ".claude.json"), []byte(`{"mcpServers": {"mine": {"command": "x"}}}`), 0o644)
	desktopDir := filepath.Join(root, "local", "Claude-Data", "claude_pzs8sxrjxfjjc")
	if err := os.MkdirAll(desktopDir, 0o755); err != nil {
		t.Fatal(err)
	}
	desktopConfig := filepath.Join(desktopDir, "claude_desktop_config.json")
	if err := os.WriteFile(desktopConfig, []byte(`{"mcpServers":{"arkism":{"command":"previous/arkism.exe","args":["windows","mcp","claude_code"],"env":{"ARKISM_PROJECT":"trial"}},"mine":{"command":"keep"}},"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	instRun(t, root)
	connected := instLoad(t, desktopConfig)["mcpServers"].(map[string]any)
	arkism, ok := connected["arkism"].(map[string]any)
	command, _ := arkism["command"].(string)
	if !ok || filepath.Base(command) != instClient ||
		!eq(arkism["args"], []any{"windows", "mcp", "claude_code"}) || !eq(arkism["env"], map[string]any{"ARKISM_PROJECT": "trial"}) || connected["mine"] == nil {
		t.Fatal("Claude-Data desktop connection was not preserved and registered")
	}

	summary, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	if err != nil {
		t.Fatal(err)
	}
	config := lfText(t, filepath.Join(codex, "config.toml"))
	if strings.Contains(config, "skill-router") || !strings.Contains(config, "[mcp_servers.other]\ncommand=\"keep\"") {
		t.Fatal(config)
	}
	hooks := instLoad(t, filepath.Join(codex, "hooks.json"))["hooks"].(map[string]any)
	if len(hooks) != 1 || !eq(hooks["Stop"].([]any)[0].(map[string]any)["hooks"], []any{map[string]any{"type": "command", "command": "keep hook"}}) {
		t.Fatal(hooks)
	}
	settings := instLoad(t, filepath.Join(root, ".claude", "settings.json"))
	if settings["model"] != "opus" || len(settings["hooks"].(map[string]any)) != 1 {
		t.Fatal(settings)
	}
	servers := instLoad(t, filepath.Join(root, ".claude.json"))["mcpServers"].(map[string]any)
	desktop := instLoad(t, desktopConfig)
	remaining := desktop["mcpServers"].(map[string]any)
	if desktop["theme"] != "dark" || len(remaining) != 1 || remaining["mine"] == nil {
		t.Fatal("disconnection changed unrelated Claude-Data settings")
	}
	if len(servers) != 1 || servers["mine"] == nil {
		t.Fatal(servers)
	}
	guide := lfText(t, filepath.Join(codex, "AGENTS.md"))
	if guide != "# Mine\n\n## Other\nKeep this rule.\n" {
		t.Fatalf("%q", guide)
	}
	// Created by the installer only: gone again.
	for _, path := range []string{filepath.Join(root, ".zcode", "AGENTS.md"), filepath.Join(root, ".claude", "CLAUDE.md"), filepath.Join(root, ".config", "arkism", "hook-codex.cmd")} {
		if exists(path) {
			raw, _ := os.ReadFile(path)
			t.Fatalf("%s left: %q", path, raw)
		}
	}
	zcode := instLoad(t, filepath.Join(root, ".zcode", "cli", "config.json"))
	if s := zcode["mcp"].(map[string]any)["servers"].(map[string]any); s["arkism"] != nil {
		t.Fatal(zcode)
	}
	files, _ := summary.Get("files")
	backup, _ := summary.Get("backup")
	manifest := instLoad(t, filepath.Join(backup.(string), "manifest.json"))
	if len(files.([]any)) == 0 || len(manifest) != len(files.([]any)) {
		t.Fatal(files, manifest)
	}
	// Running it again changes nothing and leaves no empty backup folder.
	again, _, err := instUninstall(root, filepath.Join(root, "roaming"), filepath.Join(root, "local"))
	againFiles, _ := again.Get("files")
	againBackup, _ := again.Get("backup")
	if err != nil || len(againFiles.([]any)) != 0 || exists(againBackup.(string)) {
		t.Fatal(again, err)
	}
}

// Asking for help must not connect or disconnect anything.
func TestInstallCommandsStopOnUnknownArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // a regression must not reach the real settings
	var out, errs strings.Builder
	if instMain([]string{"--help"}, nil, &out, &errs) != 2 || uninstMain([]string{"--help"}, nil, &out, &errs) != 2 {
		t.Fatal("unknown argument ran the command")
	}
	if out.Len() != 0 || strings.Count(errs.String(), "usage: arkism ") != 2 {
		t.Fatal(out.String(), errs.String())
	}
}

func TestInstClaudePreservesOccupiedConnectionName(t *testing.T) {
	root := instInstallFixture(t)
	dir := filepath.Join(root, "local", "Claude-Data", "claude_existing")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "claude_desktop_config.json")
	original := []byte(`{"mcpServers":{"arkism":{"command":"C:/bin/custom-arkism.exe","args":["read"],"env":{"PROJECT":"other"}}},"theme":"dark"}`)
	if err := os.WriteFile(config, original, 0600); err != nil {
		t.Fatal(err)
	}
	roaming, local := filepath.Join(root, "roaming"), filepath.Join(root, "local")
	result, _, err := instInstall(root, roaming, local)
	if err != nil {
		t.Fatal(err)
	}
	skipped, _ := result.Get("skipped")
	if !eq(skipped, []any{config}) {
		t.Errorf("skipped = %v, want only the occupied config", skipped)
	}
	check := func() {
		t.Helper()
		raw, err := os.ReadFile(config)
		if err != nil || string(raw) != string(original) {
			t.Fatal("occupied config changed", err)
		}
	}
	check()
	if _, _, err := instUninstall(root, roaming, local); err != nil {
		t.Fatal(err)
	}
	check()
}
