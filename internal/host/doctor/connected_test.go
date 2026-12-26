package doctor

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// Agents of a server may name its program by any of its paths. The running program knows itself with symlinks
// resolved, so the path it finds beside itself does not replace the usual one.
func TestEveryPathOfTheServersProgramCounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a server install is not on Windows")
	}
	installed := installedServerClient
	t.Cleanup(func() { installedServerClient = installed })
	t.Setenv("ARKISM_SERVER_BIN", "")
	os.Unsetenv("ARKISM_SERVER_BIN") // Setenv puts it back afterwards
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, usual, other := filepath.Join(dir, "data", "arkism"), filepath.Join(dir, "srv", "arkism"), filepath.Join(dir, "other")
	write(t, target, "#!/bin/sh\n", 0o755)
	write(t, target+".bin", "", 0o755)
	write(t, other, "", 0o755)
	if err := os.Symlink(filepath.Join(dir, "data"), filepath.Join(dir, "srv")); err != nil {
		t.Fatal(err)
	}
	installedServerClient = usual
	if got := serverClients(target + ".bin"); !slices.Equal(got, []string{usual, target}) {
		t.Fatal(got)
	}
	t.Setenv("ARKISM_SERVER_BIN", other)
	if got := serverClients(target + ".bin"); !slices.Equal(got, []string{other, usual, target}) {
		t.Fatal(got)
	}
	t.Setenv("ARKISM_SERVER_BIN", filepath.Join(dir, "on-the-server"))
	if got := serverClients(target + ".bin"); got != nil {
		t.Fatal("a PC whose variable names a path of its server", got)
	}
	os.Unsetenv("ARKISM_SERVER_BIN")
	installedServerClient = filepath.Join(dir, "none")
	if got := serverClients(filepath.Join(dir, "other")); got != nil {
		t.Fatal("a PC", got)
	}

	t.Setenv("HERMES_HOME", "")
	f := healthy(t, http.StatusOK)
	f.env.serverClient, f.env.serverNames = usual, []string{usual, target}
	for _, command := range []string{usual, target} {
		write(t, filepath.Join(host.HermesHome(f.home), "config.yaml"), "mcp_servers:\n  arkism:\n    command: "+command+"\n    args: [skill-router]\n", 0o600)
		if _, r, _ := f.run(); find(t, r, "agent.hermes").Status != OK {
			t.Fatalf("%s: %+v", command, find(t, r, "agent.hermes"))
		}
	}
}

// guide/server.md starts the MCP server of a server's agent with env NAME=value and the program: connected. An entry
// that is switched off is neither connected nor broken, and --fix leaves it off.
func TestMCPEntryThroughEnvAndSwitchedOff(t *testing.T) {
	t.Setenv("HERMES_HOME", "")
	f := healthy(t, http.StatusOK)
	hermes, codex := filepath.Join(host.HermesHome(f.home), "config.yaml"), filepath.Join(f.home, ".codex", "config.toml")
	client := f.env.client()
	hook := host.HermesHookCommand(client)
	var approvals []any
	for _, event := range host.HermesHookEvents {
		approvals = append(approvals, map[string]any{"event": event, "command": hook})
	}
	write(t, filepath.Join(filepath.Dir(hermes), "shell-hooks-allowlist.json"), jsonText(t, map[string]any{"approvals": approvals}), 0o600)
	yaml := func(more string) {
		text := "mcp_servers:\n  arkism:\n    command: env\n    args: [ARKISM_RUNTIME=hermes, \"" + client + "\", skill-router]\n" + more
		for _, event := range host.HermesHookEvents {
			var err error
			if text, err = host.YAMLHookAdd(text, event, hook, 30); err != nil {
				t.Fatal(err)
			}
		}
		write(t, hermes, text, 0o600)
	}
	toml := func(more string) {
		write(t, codex, "[mcp_servers.skill-router]\n# "+client+"\ncommand = \"env\"\nargs = [\n  \"ARKISM_RUNTIME=codex\",\n  '"+client+"',\n]\n"+more+"\n[mcp_servers.other]\nenabled = false\n", 0o600)
	}
	yaml("")
	toml("")
	write(t, filepath.Join(f.home, ".claude.json"), jsonText(t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": "env", "args": []any{"ARKISM_RUNTIME=claude_code", client, "skill-router"}}}}), 0o600)
	_, r, _ := f.run()
	for _, id := range []string{"agent.hermes", "agent.codex", "agent.claude"} {
		if c := find(t, r, id); c.Status != OK {
			t.Fatalf("%+v", c)
		}
	}
	yaml("    enabled: false\n")
	toml("enabled = false # not now")
	code, r, _ := f.run("--fix")
	for id, file := range map[string]string{"agent.hermes": "config.yaml", "agent.codex": "config.toml"} {
		if c := find(t, r, id); c.Status != Warn || !strings.Contains(c.Message, "꺼져 있음") || !strings.Contains(c.Fix, file) {
			t.Fatalf("%+v", c)
		}
	}
	if code != 0 || f.installs != 0 {
		t.Fatal("a repair ran for what a person switched off", code, f.installs)
	}
	write(t, codex, "[mcp_servers.skill-router]\ncommand = \"env\"\nargs = [\"other\"]\n# "+client+"\n[mcp_servers.other]\ncommand = '"+client+"'\n", 0o600)
	if _, r, _ = f.run(); find(t, r, "agent.codex").Status != Fail {
		t.Fatal("another entry's program accepted")
	}
}
