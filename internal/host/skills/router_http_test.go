package skills

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

const mcpTestToken = "remote-token-0123456789"

func mcpSessionID(t *testing.T, url string, headers map[string]string) string {
	t.Helper()
	res, _ := mcpPost(t, url, mcpTestToken, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, headers)
	id := res.Header.Get("Mcp-Session-Id")
	if id == "" {
		t.Fatal("no session")
	}
	return id
}

func mcpTool(name, args string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

// Each remote session pins its own skill versions, and only what it loaded counts as its use.
func TestRemoteMCPKeepsSkillsPerSession(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_SESSION_ID", "")
	latest, ids := 2, map[int]string{2: vid("2"), 3: vid("3")}
	versionHub(t, &latest, ids)
	srv := mcpTestServer(t)
	one, two := mcpSessionID(t, srv.URL, nil), mcpSessionID(t, srv.URL, nil)
	load := func(session string) string {
		_, out := mcpPost(t, srv.URL, mcpTestToken, session, mcpTool("load_skill", `{"skill_id":"agent/x"}`), nil)
		return str(field(field(out["result"], "structuredContent"), "ref"))
	}
	if ref := load(one); ref != "agent/x@2" {
		t.Fatal(ref)
	}
	latest = 3
	if ref := load(two); ref != "agent/x@3" {
		t.Fatal("a new session got the other session's version:", ref)
	}
	if ref := load(one); ref != "agent/x@2" {
		t.Fatal("the first session lost its version:", ref)
	}
	three := mcpSessionID(t, srv.URL, nil)
	_, out := mcpPost(t, srv.URL, mcpTestToken, three, mcpTool("record_skill_usage", `{"skill_id":"agent/x@2","outcome":"success"}`), nil)
	if out["error"] == nil {
		t.Fatal("recorded a skill this session never loaded:", out)
	}
	if len(loadedSkills) != 0 || remoteSession {
		t.Fatal("session state leaked into the process")
	}
}

// One project's tool list never decides for another.
func TestRemoteMCPToolListIsPerProject(t *testing.T) {
	swapRouter(t)
	srv := mcpTestServer(t)
	spaceToolsFetch = func() (spaceToolLists, error) {
		if os.Getenv("ARKISM_PROJECT") == "small" {
			return spaceToolLists{Space: []string{"router_status"}}, nil
		}
		return spaceToolLists{}, nil
	}
	session := mcpSessionID(t, srv.URL, nil)
	count := func(project string) int {
		_, out := mcpPost(t, srv.URL, mcpTestToken, session, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, map[string]string{"X-Arkism-Project": project})
		return len(asList(field(out["result"], "tools")))
	}
	all := count("big")
	if small := count("small"); small != 1 || all < 10 {
		t.Fatal("small project lists", small, "of", all)
	}
	if again := count("big"); again != all {
		t.Fatal("the small project's list reached the other:", again)
	}
}

// A client that sends its body slowly, or waits for a run, does not hold up another client.
func TestRemoteMCPClientsDoNotBlockEachOther(t *testing.T) {
	swapRouter(t)
	srv := mcpTestServer(t)
	poll, start, wait := mcpWaitPoll, host.StartWorkflow, host.WaitWorkflow
	t.Cleanup(func() { mcpWaitPoll, host.StartWorkflow, host.WaitWorkflow = poll, start, wait })
	mcpWaitPoll = 50 * time.Millisecond
	var looks atomic.Int32
	var done atomic.Bool
	view := func() map[string]any {
		if done.Load() {
			return map[string]any{"run_id": "r1", "run_kind": "workflow", "status": "succeeded", "result": "ok"}
		}
		return map[string]any{"run_id": "r1", "run_kind": "workflow", "status": "running"}
	}
	host.StartWorkflow = func(_, _ string, d time.Duration, _ string) (map[string]any, error) {
		time.Sleep(d)
		return view(), nil
	}
	host.WaitWorkflow = func(id, kind string, d time.Duration) (map[string]any, error) {
		if id != "r1" || kind != "workflow" {
			return nil, errors.New("another run")
		}
		looks.Add(1)
		time.Sleep(d)
		return view(), nil
	}
	session := mcpSessionID(t, srv.URL, nil)

	pr, pw := io.Pipe() // the stalled body
	defer pw.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", pr)
	req.Header.Set("Authorization", "Bearer "+mcpTestToken)
	req.Header.Set("Mcp-Session-Id", session)
	go func() {
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	_, _ = pw.Write([]byte(`{"jsonrpc":`))

	answers := make(chan map[string]any, 1)
	go func() {
		_, out := mcpPost(t, srv.URL, mcpTestToken, session, mcpTool("run_workflow", `{"handle":"x","task":"y","wait_seconds":20}`), nil)
		answers <- out
	}()
	for deadline := time.Now().Add(5 * time.Second); looks.Load() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the waiting call holds its turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	began := time.Now()
	for _, body := range []string{`{"jsonrpc":"2.0","id":2,"method":"ping"}`, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`} {
		if _, out := mcpPost(t, srv.URL, mcpTestToken, session, body, nil); out["result"] == nil {
			t.Fatal(out)
		}
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatal("other requests waited", took)
	}
	done.Store(true)
	select {
	case out := <-answers:
		run := asMap(field(out["result"], "structuredContent"))
		if out["id"] != float64(7) || run["status"] != "succeeded" || run["terminal"] != true {
			t.Fatal(out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting call did not end with its run")
	}
}

// The server's own next_cursor is accepted for every kind; a jobs cursor is longer than 256 characters.
func TestBrowseMemoryAcceptsTheServersCursor(t *testing.T) {
	swapRouter(t)
	for _, kind := range []string{"jobs", "observations", "memories"} {
		calls := fakeRequest(t, `{"items":[]}`)
		if _, err := callTool("browse_memory", map[string]any{"kind": kind, "cursor": strings.Repeat("c", 274)}); err != nil || len(*calls) != 1 {
			t.Fatal(kind, err)
		}
	}
}
