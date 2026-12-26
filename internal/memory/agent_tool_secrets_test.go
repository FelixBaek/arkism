package memory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A new MCP server's key reaches the host once and never enters the record, its answer or the handed-out request.
func TestMCPAddKeyIsHandedOutOnceAndNeverStored(t *testing.T) {
	f := newFixture(t)
	const key = "Bearer sk-mcp-very-secret-0123456789"
	add := AgentToolSwitch{Scope: scopeA, Agent: "claude_code", Kind: "mcp_add", Name: "notes", Enabled: true,
		URL: "https://mcp.example.com/mcp", Secrets: []AgentToolSecret{{Name: "Authorization", Value: key}}}
	r, err := f.svc.RequestAgentTool(testCtx, f.human, add)
	if err != nil {
		t.Fatal(err)
	}
	q := r.AgentTools.Requests[0]
	if len(q.SecretNames) != 1 || q.SecretNames[0] != "Authorization" {
		t.Fatal(q.SecretNames)
	}
	stored, err := f.svc.AgentTools(testCtx, f.human, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{r, stored} {
		if raw, _ := json.Marshal(v); strings.Contains(string(raw), "very-secret") {
			t.Fatal("the key is in the record")
		}
	}
	runner := f.runner()
	f.auth.actors[f.agent] = actor("agent-1", "agent", true, append([]string{"handoff"}, allVerbs...)...)
	if _, err := f.svc.AgentToolHandoff(testCtx, f.agent, scopeA); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent collected the key", err)
	}
	req := httptest.NewRequest("GET", "/v1/agent_tools/handoff?workspace_id="+scopeA.WorkspaceID+"&project_id="+scopeA.ProjectID, nil)
	req.Header.Set("Authorization", "Bearer "+runner)
	w := httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	var page AgentToolHandoffPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].ID != q.ID || page.Items[0].Secrets["Authorization"] != key {
		t.Fatal(w.Code, w.Body.String())
	}
	if again, err := f.svc.AgentToolHandoff(testCtx, runner, scopeA); err != nil || len(again.Items) != 0 {
		t.Fatal("handed out twice", again, err)
	}
	if _, err := f.svc.AgentToolHandoff(testCtx, testPrincipalToken("nobody"), scopeA); err == nil {
		t.Fatal("handed to a stranger")
	}
}

// A key nobody can collect any more is forgotten at once: its request was replaced or never stored.
func TestMCPAddKeyIsDroppedWithItsRequest(t *testing.T) {
	f := newFixture(t)
	add := AgentToolSwitch{Scope: scopeA, Agent: "codex", Kind: "mcp_add", Name: "notes", Enabled: true,
		URL: "https://mcp.example.com/mcp", Secrets: []AgentToolSecret{{Name: "X-API-Key", Value: "v-1"}}}
	if _, err := f.svc.RequestAgentTool(testCtx, f.human, add); err != nil {
		t.Fatal(err)
	}
	add.Secrets[0].Value = "v-2"
	r, err := f.svc.RequestAgentTool(testCtx, f.human, add)
	if err != nil {
		t.Fatal(err)
	}
	held := f.svc.agentToolSecrets.keys
	if v, ok := held[r.AgentTools.Requests[0].ID]; len(held) != 1 || !ok || v.headers["X-API-Key"] != "v-2" {
		t.Fatal("the replaced request's key was kept, or the new one lost", len(held), ok)
	}
	f.svc.Repo = failingTransactions{f.svc.Repo}
	add.Name = "other"
	if _, err := f.svc.RequestAgentTool(testCtx, f.human, add); err == nil {
		t.Fatal("stored without a transaction")
	}
	if len(held) != 1 {
		t.Fatal("the key of a request that was not stored was kept")
	}
}

type failingTransactions struct{ Repository }

func (failingTransactions) Transaction(context.Context, func(context.Context, Tx) error) error {
	return ErrUnavailable
}

func TestMCPAddKeyExpires(t *testing.T) {
	f := newFixture(t)
	in := AgentToolSwitch{Scope: scopeA, Secrets: []AgentToolSecret{{Name: "TOKEN", Value: "v"}}}
	f.svc.holdAgentToolSecrets("q", in)
	if _, ok := f.svc.agentToolSecrets.takeHeld("q", scopeA, time.Now().Add(providerKeyTTL+time.Second)); ok {
		t.Fatal("kept past its time")
	}
}

func TestMCPAddKeyValidation(t *testing.T) {
	f := newFixture(t)
	url := AgentToolSwitch{Scope: scopeA, Agent: "codex", Kind: "mcp_add", Name: "n", Enabled: true, URL: "https://mcp.example.com/mcp"}
	cmd := AgentToolSwitch{Scope: scopeA, Agent: "codex", Kind: "mcp_add", Name: "n", Enabled: true, Command: []string{"npx", "server"}}
	for name, c := range map[string]struct {
		base AgentToolSwitch
		list []AgentToolSecret
		ok   bool
	}{
		"header":          {url, []AgentToolSecret{{"X-API-Key", "v"}}, true},
		"variable":        {cmd, []AgentToolSecret{{"GITHUB_TOKEN", "v"}}, true},
		"two":             {cmd, []AgentToolSecret{{"A", "v"}, {"B", "v"}}, true},
		"same header":     {url, []AgentToolSecret{{"X-Key", "v"}, {"x-key", "v"}}, false},
		"host header":     {url, []AgentToolSecret{{"Host", "v"}}, false},
		"header as env":   {cmd, []AgentToolSecret{{"X-API-Key", "v"}}, false},
		"no name":         {url, []AgentToolSecret{{"", "v"}}, false},
		"no value":        {url, []AgentToolSecret{{"X-API-Key", ""}}, false},
		"two lines":       {url, []AgentToolSecret{{"X-API-Key", "a\nInjected: b"}}, false},
		"space around":    {url, []AgentToolSecret{{"X-API-Key", " v"}}, false},
		"nine":            {cmd, []AgentToolSecret{{"A", "v"}, {"B", "v"}, {"C", "v"}, {"D", "v"}, {"E", "v"}, {"F", "v"}, {"G", "v"}, {"H", "v"}, {"I", "v"}}, false},
		"on another kind": {AgentToolSwitch{Scope: scopeA, Agent: "codex", Kind: "mcp", Name: "n", Enabled: true}, []AgentToolSecret{{"A", "v"}}, false},
	} {
		in := c.base
		in.Secrets = c.list
		if _, err := f.svc.RequestAgentTool(testCtx, f.human, in); (err == nil) != c.ok || err != nil && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A key in the address or the arguments would be stored: still refused.
	cmd.Command = []string{"npx", "--token", "ghp_0123456789abcdefghijklmnopqrstuvwxyz"}
	if _, err := f.svc.RequestAgentTool(testCtx, f.human, cmd); !errors.Is(err, ErrSecretDetected) {
		t.Fatal(err)
	}
}

// ARKISM_AUDIT_BODIES records requests and answers. A key somebody types looks like any other text, so a
// route that carries one is left out altogether.
func TestMCPAddKeyIsInNoRecordedBody(t *testing.T) {
	f := newFixture(t)
	f.svc.AuditBodies = true
	h, runner, key := Handler(f.svc), f.runner(), "plain words as a key"
	call := func(token, method, path string, body any) string {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, r); w.Code != 200 {
			t.Fatal(method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	call(f.human, "POST", "/v1/agent_tools/requests", AgentToolSwitch{Scope: scopeA, Agent: "codex", Kind: "mcp_add", Name: "notes", Enabled: true,
		URL: "https://mcp.example.com/mcp", Secrets: []AgentToolSecret{{Name: "X-API-Key", Value: key}}})
	if got := call(runner, "GET", "/v1/agent_tools/handoff?workspace_id="+scopeA.WorkspaceID+"&project_id="+scopeA.ProjectID, nil); !strings.Contains(got, key) {
		t.Fatal("not handed out", got)
	}
	rows, _ := json.Marshal(f.repo.rows("audit_events"))
	if strings.Contains(string(rows), key) || !strings.Contains(string(rows), "agent_tools") {
		t.Fatal("audit rows of the key", string(rows))
	}
}
