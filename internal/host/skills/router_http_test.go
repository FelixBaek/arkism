package skills

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// mcpOpen starts a session and returns its id.
func mcpOpen(t *testing.T, url string) string {
	t.Helper()
	res, out := mcpPost(t, url, "remote-token-0123456789", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, nil)
	id := res.Header.Get("Mcp-Session-Id")
	if res.StatusCode != http.StatusOK || id == "" {
		t.Fatal("initialize:", res.StatusCode, out)
	}
	return id
}

// Remote callers are different agents: a version one session pinned, the skills it loaded, its
// canary arm and its inbox do not reach the next session, nor another project of the same session.
func TestRemoteMCPSessionsKeepTheirOwnSkills(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "the-process") // what the serving process belongs to names no caller
	latest, ids := 2, map[int]string{2: vid("2"), 3: vid("3")}
	h := versionHub(t, &latest, ids)
	routerRuntime = "codex"
	srv := mcpTestServer(t)
	load := func(session, ref string, headers map[string]string) string {
		_, out := mcpPost(t, srv.URL, "remote-token-0123456789", session,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"load_skill","arguments":{"skill_id":"`+ref+`"}}}`, headers)
		if e := asMap(out["error"]); len(e) != 0 {
			return str(e["message"])
		}
		return str(asMap(asMap(out["result"])["structuredContent"])["ref"])
	}
	arm := func() any { return h.payloads[len(h.payloads)-1]["canary_session"] }
	first := mcpOpen(t, srv.URL)
	if got := load(first, "agent/x", nil); got != "agent/x@2" {
		t.Fatal(got)
	}
	firstArm := arm() // asked with the first load; a pinned skill needs none
	latest = 3        // approved while the first session is open
	if got := load(first, "agent/x", nil); got != "agent/x@2" {
		t.Fatal("the open session changed its version:", got)
	}
	second := mcpOpen(t, srv.URL)
	if got := load(second, "agent/x", nil); got != "agent/x@3" || firstArm == nil || arm() == nil || arm() == firstArm {
		t.Fatal("a new session took over another caller's pin or canary arm:", got)
	}
	if got := load(second, "agent/x@2", nil); !strings.Contains(got, "skill_version_not_session_pinned") {
		t.Fatal(got)
	}
	if got := load(first, "agent/x", map[string]string{"X-Arkism-Project": "other"}); got != "agent/x@3" {
		t.Fatal("another project of the session took over the pin:", got)
	}
	if got := load(first, "agent/x", nil); got != "agent/x@2" {
		t.Fatal("the session lost its pin:", got)
	}
	if len(loadedSkills) != 0 || remoteSession || routerSessionKey() != "the-process" {
		t.Fatal("a remote session's state stayed in the process")
	}
}

// One HTTP router serves many kinds of client, so it is started without a runtime of its own: a skill use is
// still recorded, under a name that claims no client, and loading stays free of any client's compatibility.
func TestRemoteMCPRecordsSkillUseWithoutARuntime(t *testing.T) {
	swapRouter(t)
	latest := 1
	h := versionHub(t, &latest, map[int]string{1: vid("1")})
	resolve := h.answer
	h.answer = func(p map[string]any) any {
		if p["agent_run"] != nil {
			return map[string]any{"trace": map[string]any{"id": "tr"}, "run": map[string]any{"id": "run"}}
		}
		item := resolve(p).(map[string]any)
		asMap(asList(item["items"])[0])["compatibility"] = map[string]any{"codex": "unsupported"}
		return item
	}
	oldAgent := agentTokenFile
	agentTokenFile = routerTokenFile
	t.Cleanup(func() { agentTokenFile = oldAgent })
	t.Setenv("ARKISM_AGENT", "")
	routerRuntime = ""
	srv := mcpTestServer(t)
	session := mcpOpen(t, srv.URL)
	for _, call := range []string{`{"name":"load_skill","arguments":{"skill_id":"agent/x"}}`,
		`{"name":"record_skill_usage","arguments":{"ref":"agent/x@1","status":"success"}}`} {
		_, out := mcpPost(t, srv.URL, "remote-token-0123456789", session, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":`+call+`}`, nil)
		if result := asMap(out["result"]); result == nil || truthy(result["isError"]) {
			t.Fatal(call, canon(t, out))
		}
	}
	sent := h.payloads[len(h.payloads)-1]
	event := asMap(asMap(asList(sent["events"])[0])["payload"])
	if event["runtime"] != "mcp_client" || event["version_id"] != vid("1") || asMap(sent["scope"])["agent_id"] != "mcp_client" {
		t.Fatal(canon(t, sent))
	}
}

// A full session table makes room by ending the session unused for longest, not by refusing.
func TestRemoteMCPSessionLimitDropsTheOldest(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &mcpHTTP{sessions: map[string]*mcpSession{}, now: func() time.Time { now = now.Add(time.Second); return now }}
	for i := range mcpSessionLimit {
		s.sessions["s"+strconv.Itoa(i)] = &mcpSession{seen: s.now()}
	}
	req := func(id string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		r.Header.Set("Mcp-Session-Id", id)
		return r
	}
	if _, ses := s.session(req("s0"), false); ses == nil { // the oldest is in use again
		t.Fatal("a live session was refused")
	}
	id, ses := s.session(req(""), true)
	if ses == nil || len(s.sessions) != mcpSessionLimit || s.sessions[id] != ses {
		t.Fatal("a new client was refused at the limit")
	}
	if s.sessions["s0"] == nil || s.sessions["s1"] != nil {
		t.Fatal("the session unused for longest must go")
	}
	if _, ses := s.session(req("s1"), false); ses != nil {
		t.Fatal("a dropped session still answers")
	}
}
