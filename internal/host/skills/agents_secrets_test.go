package skills

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func secretHome(t *testing.T) string {
	t.Helper()
	home, oldHome, oldRun := t.TempDir(), agentsHome, agentRun
	agentsHome = home
	t.Cleanup(func() { agentsHome, agentRun = oldHome, oldRun })
	return home
}

func keyRequest(agent string, extra map[string]any) map[string]any {
	req := map[string]any{"id": "1", "agent": agent, "kind": "mcp_add", "name": "notes", "enabled": true, "status": "pending"}
	for k, v := range extra {
		req[k] = v
	}
	return req
}

func TestMCPAddWritesTheKeyIntoEachAgentsConfig(t *testing.T) {
	home := secretHome(t)
	agentRun = func(time.Duration, ...string) (string, error) { t.Fatal("no CLI for these"); return "", nil }
	oldCodex := codexServers
	codexServers = func() map[string]any { return codexFile.servers() }
	t.Cleanup(func() { codexServers = oldCodex })
	http := map[string]any{"url": "https://mcp.example.com/mcp", "secret_names": []any{"Authorization"}, "_secrets": map[string]any{"Authorization": "Bearer k-1"}}
	for agent, file := range map[string]string{"codex": ".codex/config.toml", "gemini": ".gemini/settings.json", "opencode": ".config/opencode/opencode.json", "cursor": ".cursor/mcp.json"} {
		path := filepath.Join(home, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := addServer(keyRequest(agent, http)); err != nil {
			t.Fatal(agent, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), "Bearer k-1") || !strings.Contains(string(raw), "mcp.example.com") {
			t.Fatal(agent, string(raw), err)
		}
		if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Fatal(agent, st.Mode())
		}
	}
	if err := addServer(keyRequest("codex", http)); err == nil {
		t.Fatal("the same name twice")
	}
}

func TestMCPAddProgramKeyIsAnEnvironmentVariable(t *testing.T) {
	home := secretHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	req := keyRequest("gemini", map[string]any{"command": []any{"npx", "server"}, "secret_names": []any{"GITHUB_TOKEN"}, "_secrets": map[string]any{"GITHUB_TOKEN": "k-2"}})
	if err := addServer(req); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".gemini", "settings.json"))
	if !strings.Contains(string(raw), `"GITHUB_TOKEN": "k-2"`) {
		t.Fatal(string(raw))
	}
}

// A lost key is said, never added without; an error the CLI prints does not carry it.
func TestMCPAddKeyLostOrPrinted(t *testing.T) {
	secretHome(t)
	calls := 0
	agentRun = func(_ time.Duration, args ...string) (string, error) {
		calls++
		return "", errors.New("bad header Bearer k-secret (k-secret)")
	}
	oldClaude := claudeServers
	claudeServers = func() map[string]any { return map[string]any{} }
	t.Cleanup(func() { claudeServers = oldClaude })
	req := keyRequest("claude_code", map[string]any{"url": "https://x.example/mcp", "secret_names": []any{"Authorization"}})
	if err := addServer(req); err == nil || !strings.Contains(err.Error(), "키를 받지 못했어요") || calls != 0 {
		t.Fatal(err, calls)
	}
	req["_secrets"] = map[string]any{"Authorization": "Bearer k-secret"}
	if err := addServer(req); err == nil || strings.Contains(err.Error(), "k-secret") || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestOpenCodeReadsItsJSONCFile(t *testing.T) {
	home := secretHome(t)
	dir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode.jsonc"), []byte(`{"mcp": {"arkism": {"type": "local", "command": ["arkism", "mcp"], "enabled": true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fileAgentServers()["opencode"]; asMap(got["arkism"])["command"] != "arkism" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(`{"mcp": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fileAgentServers()["opencode"]; len(got) != 0 {
		t.Fatal("opencode.json comes first", got)
	}
}
