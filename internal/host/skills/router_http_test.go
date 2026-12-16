package skills

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func mcpTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	file := filepath.Join(t.TempDir(), "mcp.token")
	if err := os.WriteFile(file, []byte("remote-token-0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newMCPHTTP(""); err == nil {
		t.Fatal("started without a token file")
	}
	s, err := newMCPHTTP(file)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv
}

func mcpPost(t *testing.T, url, token, session, body string, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestRemoteMCPNeedsTokenAndSession(t *testing.T) {
	srv := mcpTestServer(t)
	const token = "remote-token-0123456789"
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	if res, _ := mcpPost(t, srv.URL, "", "", init, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatal("no token:", res.StatusCode)
	}
	if res, _ := mcpPost(t, srv.URL, "wrong-token-0123456789", "", init, nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatal("wrong token:", res.StatusCode)
	}
	if res, _ := mcpPost(t, srv.URL, token, "", init, map[string]string{"Origin": "https://evil.example"}); res.StatusCode != http.StatusForbidden {
		t.Fatal("foreign origin:", res.StatusCode)
	}
	if res, _ := mcpPost(t, srv.URL, token, "", `{"jsonrpc":"2.0","id":2,"method":"ping"}`, nil); res.StatusCode != http.StatusNotFound {
		t.Fatal("no session:", res.StatusCode)
	}
	res, out := mcpPost(t, srv.URL, token, "", init, map[string]string{"Origin": "http://localhost:3000"})
	session := res.Header.Get("Mcp-Session-Id")
	if res.StatusCode != http.StatusOK || session == "" || out["result"] == nil {
		t.Fatal("initialize:", res.StatusCode, out)
	}
	if res, out := mcpPost(t, srv.URL, token, session, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, nil); res.StatusCode != http.StatusOK || out["id"] != float64(2) {
		t.Fatal("ping:", res.StatusCode, out)
	}
	if res, _ := mcpPost(t, srv.URL, token, session, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); res.StatusCode != http.StatusAccepted {
		t.Fatal("notification:", res.StatusCode)
	}
	if res, _ := mcpPost(t, srv.URL, token, session, `{"jsonrpc":"2.0","id":3,"method":"ping"}`, map[string]string{"X-Arkism-Project": "bad project!"}); res.StatusCode != http.StatusBadRequest {
		t.Fatal("bad namespace:", res.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", session)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatal("delete:", err)
	}
	if res, _ := mcpPost(t, srv.URL, token, session, `{"jsonrpc":"2.0","id":4,"method":"ping"}`, nil); res.StatusCode != http.StatusNotFound {
		t.Fatal("ended session still answers:", res.StatusCode)
	}
}

func TestRemoteMCPNamespaceIsPerRequest(t *testing.T) {
	t.Setenv("ARKISM_PROJECT", "home")
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("X-Arkism-Project", "other-project")
	req.Header.Set("X-Arkism-Agent", "codex")
	var during map[string]any
	if err := withNamespace(req, func() { during = host.Scope() }); err != nil {
		t.Fatal(err)
	}
	if during["project_id"] != "other-project" || during["agent_id"] != "codex" {
		t.Fatal("headers not applied", during)
	}
	if after := host.Scope(); after["project_id"] != "home" || after["agent_id"] != os.Getenv("ARKISM_AGENT") {
		t.Fatal("namespace leaked past the request", after)
	}
}
