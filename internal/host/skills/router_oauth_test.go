package skills

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const oauthTestStatic = "remote-token-0123456789"

// oauthFakeServer stands in for the Arkism server: the grants behind two access
// tokens, a token for another endpoint, and the space settings.
type oauthFakeServer struct {
	mu   sync.Mutex
	seen []string // method path auth, per request
	srv  *httptest.Server
}

func newOAuthFakeServer(t *testing.T, resource string) *oauthFakeServer {
	f := &oauthFakeServer{}
	grants := map[string]map[string]any{
		"access-read":  {"grant_id": "0123456789abcdef0123456789abcdef", "workspace_id": "ws", "project_id": "assist", "access": "read", "resource": resource, "audience_ok": true},
		"access-write": {"grant_id": "fedcba9876543210fedcba9876543210", "workspace_id": "ws", "project_id": "assist", "access": "write", "resource": resource, "audience_ok": true},
		"access-other": {"grant_id": "00000000000000000000000000000000", "workspace_id": "ws", "project_id": "assist", "access": "write", "resource": "https://other.example/mcp", "audience_ok": false},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.Path+" "+auth+" "+r.Host)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/oauth/session":
			g, ok := grants[auth]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"invalid_token"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(g)
		case r.URL.Path == "/.well-known/oauth-authorization-server", strings.HasPrefix(r.URL.Path, "/oauth/"):
			_, _ = io.WriteString(w, `{"issuer":"forwarded"}`)
		case strings.HasSuffix(r.URL.Path, "/config/effective"):
			_, _ = io.WriteString(w, `{"config":{"mcp_tools":[]},"server_mcp_tools":[]}`)
		default:
			_, _ = io.WriteString(w, `{"tools":[]}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *oauthFakeServer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func oauthRouter(t *testing.T) (*httptest.Server, *oauthFakeServer) {
	t.Helper()
	const public = "https://arkism.example.com"
	fake := newOAuthFakeServer(t, public+"/mcp")
	file := filepath.Join(t.TempDir(), "mcp.token")
	if err := os.WriteFile(file, []byte(oauthTestStatic), 0o600); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "router.token")
	if err := os.WriteFile(own, []byte("router-own-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	prevBase, prevToken, prevAgent := routerBaseURL, routerTokenFile, agentTokenFile
	routerBaseURL, routerTokenFile, agentTokenFile = fake.srv.URL, own, own
	t.Cleanup(func() { routerBaseURL, routerTokenFile, agentTokenFile = prevBase, prevToken, prevAgent })
	t.Setenv("ARKISM_WORKSPACE", "home-ws")
	t.Setenv("ARKISM_PROJECT", "home")
	s, err := newMCPHTTP(file)
	if err != nil {
		t.Fatal(err)
	}
	if s.oauth, err = newMCPOAuth("on", public, fake.srv.URL); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, fake
}

func TestRemoteMCPOAuthSettings(t *testing.T) {
	if o, err := newMCPOAuth("", "", "http://127.0.0.1:1"); o != nil || err != nil {
		t.Fatal("OAuth is on by default")
	}
	for _, public := range []string{"", "http://arkism.example.com", "https://arkism.example.com/base", "https://u@arkism.example.com"} {
		if _, err := newMCPOAuth("on", public, "http://127.0.0.1:1"); err == nil {
			t.Fatal("accepted public URL", public)
		}
	}
	if _, err := newMCPOAuth("maybe", "https://arkism.example.com", "http://127.0.0.1:1"); err == nil {
		t.Fatal("accepted an unknown mode")
	}
	if o, err := newMCPOAuth("on", "http://127.0.0.1:8443", "http://127.0.0.1:1"); err != nil || o.resource != "http://127.0.0.1:8443/mcp" {
		t.Fatal("loopback http refused", err)
	}
	// Off: the discovery and authorization routes do not exist.
	srv := mcpTestServer(t)
	for _, path := range []string{oauthPRMPath, oauthPRMPath + "/mcp", "/.well-known/oauth-authorization-server", "/oauth/token"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatal(path, res.StatusCode)
		}
	}
	res, _ := mcpPost(t, srv.URL, "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, nil)
	if res.Header.Get("WWW-Authenticate") != `Bearer realm="arkism-mcp"` {
		t.Fatal("challenge changed while OAuth is off:", res.Header.Get("WWW-Authenticate"))
	}
}

func TestRemoteMCPOAuthDiscovery(t *testing.T) {
	srv, fake := oauthRouter(t)
	res, _ := mcpPost(t, srv.URL, "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, nil)
	want := `Bearer resource_metadata="https://arkism.example.com/.well-known/oauth-protected-resource/mcp", scope="arkism:read arkism:write"`
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") != want {
		t.Fatal("challenge:", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	for _, path := range []string{oauthPRMPath, oauthPRMPath + "/mcp"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var prm map[string]any
		_ = json.NewDecoder(res.Body).Decode(&prm)
		res.Body.Close()
		if prm["resource"] != "https://arkism.example.com/mcp" || prm["authorization_servers"].([]any)[0] != "https://arkism.example.com" {
			t.Fatal("metadata:", prm)
		}
	}
	// The authorization server routes are forwarded with the server's own Host and no credential.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/oauth/token", strings.NewReader("grant_type=x"))
	req.Header.Set("Authorization", "Bearer "+oauthTestStatic)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	seen := fake.requests()
	last := seen[len(seen)-1]
	if !strings.Contains(string(body), "forwarded") || last != "POST /oauth/token  "+strings.TrimPrefix(fake.srv.URL, "http://") {
		t.Fatal("proxy:", string(body), last)
	}
}

func oauthSession(t *testing.T, url, token string) string {
	t.Helper()
	res, out := mcpPost(t, url, token, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, nil)
	if res.StatusCode != http.StatusOK || out["result"] == nil {
		t.Fatal("initialize:", token, res.StatusCode, out)
	}
	return res.Header.Get("Mcp-Session-Id")
}

func oauthToolNames(t *testing.T, url, token, session string) map[string]bool {
	t.Helper()
	_, out := mcpPost(t, url, token, session, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	names := map[string]bool{}
	for _, raw := range asList(asMap(out["result"])["tools"]) {
		names[str(asMap(raw)["name"])] = true
	}
	return names
}

func TestRemoteMCPOAuthGrants(t *testing.T) {
	srv, fake := oauthRouter(t)
	for _, token := range []string{"access-unknown", "access-other"} {
		res, _ := mcpPost(t, srv.URL, token, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, nil)
		if res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Fatal(token, res.StatusCode, res.Header.Get("WWW-Authenticate"))
		}
	}
	session := oauthSession(t, srv.URL, "access-read")
	read := oauthToolNames(t, srv.URL, "access-read", session)
	if !read["recall"] || !read["read_space_config"] || read["remember"] || read["run_workflow"] || read["router_status"] || read["handoff_work"] {
		t.Fatal("read tools:", read)
	}
	write := oauthToolNames(t, srv.URL, "access-write", session)
	if !write["remember"] || !write["save_work"] || write["run_workflow"] || write["code_search_symbols"] {
		t.Fatal("write tools:", write)
	}
	_, out := mcpPost(t, srv.URL, "access-read", session, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"remember","arguments":{"text":"x"}}}`, nil)
	if out["error"] == nil && asMap(out["result"])["isError"] != true {
		t.Fatal("a read grant ran remember:", out)
	}
	// A call runs with the grant's token in the grant's space; the router's own token stays home.
	_, out = mcpPost(t, srv.URL, "access-read", session, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read_space_config","arguments":{}}}`, nil)
	if out["error"] != nil {
		t.Fatal("read_space_config:", out)
	}
	oauthCheckNoMixing(t, fake.requests())
	if !slicesContain(fake.requests(), "GET /v1/spaces/ws/assist/config/effective access-read") {
		t.Fatal("the grant's space was not read with its token:", fake.requests())
	}
	res, _ := mcpPost(t, srv.URL, "access-read", session, `{"jsonrpc":"2.0","id":5,"method":"ping"}`, map[string]string{"X-Arkism-Project": "home"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatal("a grant reached another project:", res.StatusCode)
	}
	if os.Getenv("ARKISM_PROJECT") != "home" || oauthCall != nil {
		t.Fatal("the grant leaked past its request")
	}
	// The static token still runs as before, in the router's own space with its own token.
	static := oauthSession(t, srv.URL, oauthTestStatic)
	if names := oauthToolNames(t, srv.URL, oauthTestStatic, static); !names["run_workflow"] {
		t.Fatal("static token lost tools:", names)
	}
}

func slicesContain(list []string, prefix string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// oauthCheckNoMixing: the router's own token never reads the grant's space, and
// the grant's token never reads the router's.
func oauthCheckNoMixing(t *testing.T, seen []string) {
	t.Helper()
	for _, r := range seen {
		if strings.Contains(r, "router-own-token") && strings.Contains(r, "/assist/") || strings.Contains(r, "access-read") && strings.Contains(r, "/home/") {
			t.Fatal("credential and space mixed:", r)
		}
	}
}

// Cloud connectors send requests at once. The tools keep process-wide state (the space in the
// environment, the credential), so the server runs one tool call at a time; concurrent requests
// from the static token, two grants and another project must each still see only their own space
// and credential. CI runs this under -race.
func TestRemoteMCPConcurrentRequestsKeepTheirOwnSpace(t *testing.T) {
	srv, fake := oauthRouter(t)
	type caller struct{ token, project, wantPath string }
	callers := []caller{
		{"access-read", "", "/v1/spaces/ws/assist/config/effective access-read"},
		{"access-write", "", "/v1/spaces/ws/assist/config/effective access-write"},
		{oauthTestStatic, "", "/v1/spaces/home-ws/home/config/effective router-own-token"},
		{oauthTestStatic, "side", "/v1/spaces/home-ws/side/config/effective router-own-token"},
	}
	sessions := make([]string, len(callers))
	for i, c := range callers {
		sessions[i] = oauthSession(t, srv.URL, c.token)
	}
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for round := 0; round < 8; round++ {
		for i, c := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				headers := map[string]string{}
				if c.project != "" {
					headers["X-Arkism-Project"] = c.project
				}
				res, out := mcpPostAsync(srv.URL, c.token, sessions[i], `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read_space_config","arguments":{}}}`, headers)
				if res != http.StatusOK || out["error"] != nil {
					errs <- c.token + " " + c.project
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal("concurrent call failed:", e)
	}
	oauthCheckNoMixing(t, fake.requests())
	for _, c := range callers {
		if !slicesContain(fake.requests(), "GET "+c.wantPath) {
			t.Fatal("missing", c.wantPath)
		}
	}
	if os.Getenv("ARKISM_PROJECT") != "home" || oauthCall != nil {
		t.Fatal("a request leaked its space")
	}
}

// mcpPostAsync is mcpPost for goroutines: it reports instead of failing the test.
func mcpPostAsync(url, token, session, body string, headers map[string]string) (int, map[string]any) {
	req, _ := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", session)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}
