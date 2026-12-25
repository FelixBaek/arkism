package skills

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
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
		if agent == "codex" { // a config other users could read is closed to them
			if err := os.WriteFile(path, []byte("model = \"m\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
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
	agentRun = func(time.Duration, ...string) (string, error) {
		t.Fatal("a key on a command line")
		return "", nil
	}
	oldCodex := codexServers
	codexServers = func() map[string]any { return codexFile.servers() }
	t.Cleanup(func() { codexServers = oldCodex })
	for agent, file := range map[string]string{"gemini": ".gemini/settings.json", "codex": ".codex/config.toml"} {
		path := filepath.Join(home, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := addServer(keyRequest(agent, map[string]any{"command": []any{"npx", "server"}, "secret_names": []any{"GITHUB_TOKEN"}, "_secrets": map[string]any{"GITHUB_TOKEN": "k-2"}})); err != nil {
			t.Fatal(agent, err)
		}
		got := map[string]any{"gemini": mcpFileAgents[0].servers(), "codex": codexFile.servers()}[agent]
		notes := asMap(asMap(got)["notes"])
		if notes["command"] != "npx" || orMap(notes["env"])["GITHUB_TOKEN"] != "k-2" {
			t.Fatal(agent, got)
		}
		if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
			t.Fatal(agent, st.Mode())
		}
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

// The key is gone after one handoff, so an add whose report was lost is reported again and not run again.
func TestMCPAddResultSurvivesALostReport(t *testing.T) {
	home, oldState := secretHome(t), agentsState
	agentsState = filepath.Join(home, "state")
	t.Cleanup(func() { agentsState = oldState })
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{"command": []any{"npx", "server"}, "secret_names": []any{"TOKEN"}}
	round := func(keys any) host.Obj {
		t.Helper()
		req := keyRequest("gemini", fields)
		if keys != nil {
			req["_secrets"] = keys
		}
		results, _, _, err := syncAgentsApply(map[string]any{"requests": []any{req}})
		if err != nil || len(results) != 1 {
			t.Fatal(results, err)
		}
		return results[0].(host.Obj)
	}
	first := round(map[string]any{"TOKEN": "k-secret"})
	if str(objGet(first, "status")) != "done" {
		t.Fatal(first)
	}
	raw, err := os.ReadFile(addResultsPath())
	if err != nil || strings.Contains(string(raw), "k-secret") {
		t.Fatal("the result file is missing or holds the key", err)
	}
	if again := round(nil); str(objGet(again, "status")) != "done" || str(objGet(again, "id")) != "1" {
		t.Fatal("a finished add was reported as failed", again)
	}
	if kept := loadAddResults(map[string]any{"requests": []any{map[string]any{"id": "1", "kind": "mcp_add", "status": "done"}}}); len(kept) != 0 {
		t.Fatal("kept after the server recorded it", kept)
	}
}

// A handoff that fails holds back only the requests that wait for a key, and not past the key's own limit.
func TestFailedKeyHandoffLeavesOtherSwitchesAlone(t *testing.T) {
	status, body := 503, `{"code":"unavailable"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	oldURL, oldToken, oldState := host.BaseURL, host.TokenFile, host.CaptureState
	t.Cleanup(func() { host.BaseURL, host.TokenFile, host.CaptureState = oldURL, oldToken, oldState })
	host.BaseURL, host.CaptureState = srv.URL, t.TempDir()
	host.TokenFile = filepath.Join(t.TempDir(), "owner.token")
	if err := os.WriteFile(host.TokenFile, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	doc := func(at time.Time) (map[string]any, map[string]any, map[string]any) {
		add := map[string]any{"id": "1", "kind": "mcp_add", "status": "pending", "secret_names": []any{"TOKEN"}, "requested_at": at.Format(time.RFC3339Nano)}
		other := map[string]any{"id": "2", "kind": "mcp", "status": "pending"}
		return map[string]any{"requests": []any{add, other}}, add, other
	}
	d, add, other := doc(now)
	collectSecrets(d, now)
	if add["status"] != "waiting" || other["status"] != "pending" {
		t.Fatal(add, other)
	}
	d, add, _ = doc(now.Add(-time.Hour))
	collectSecrets(d, now)
	if add["status"] != "pending" || add["_secrets"] != nil {
		t.Fatal("a lost key must be reported", add)
	}
	status, body = 200, `{"items":[{"id":"1","secrets":{"TOKEN":"k"}}]}`
	d, add, _ = doc(now)
	collectSecrets(d, now)
	if add["status"] != "pending" || orMap(add["_secrets"])["TOKEN"] != "k" {
		t.Fatal(add)
	}
}
