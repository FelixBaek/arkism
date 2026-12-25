package memory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// hostOnlyRoutes hand out a secret the person typed, or record what the person's own host tools saw and did.
var hostOnlyRoutes = []struct {
	method, path string
	body         map[string]any
}{
	{"GET", "/v1/providers/handoff", nil},
	{"POST", "/v1/providers", map[string]any{"scope": scopeA, "providers": []Provider{}}},
	{"GET", "/v1/discord/handoff", nil},
	{"POST", "/v1/discord/report", map[string]any{"scope": scopeA, "bot_id": "b", "state": "connected", "guilds": []any{}, "channels": []any{}, "missing": []any{}}},
	{"POST", "/v1/agent_tools", map[string]any{"scope": scopeA, "servers": []any{}, "plugins": []any{}}},
	{"POST", "/v1/agent_tools/requests/r1/login", map[string]any{"scope": scopeA, "status": "waiting", "auth_url": loginAuthURL}},
	{"POST", "/v1/code_reviews", map[string]any{"scope": scopeA, "repos": []any{}, "items": []any{}}},
}

func (f *fixture) http(token, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	q := url.Values{"workspace_id": {scopeA.WorkspaceID}, "project_id": {scopeA.ProjectID}, "user_id": {scopeA.UserID}, "agent_id": {scopeA.AgentID}}
	req := httptest.NewRequest(method, path+"?"+q.Encode(), strings.NewReader(structuredText(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	return w
}

// An agent token may be registered with every action, so the role refuses it: over HTTP and in the service.
func TestAgentTokenCannotActAsTheHost(t *testing.T) {
	f := newMeetingFixture(t)
	runner := f.runner()
	f.auth.actors[f.agent] = actor("agent-1", roleAgent, true, append([]string{"handoff"}, allVerbs...)...)
	if _, err := f.svc.AddProviderKey(testCtx, f.human, ProviderKeyInput{Scope: scopeA, Provider: "openai", Name: "회사 키", Key: testProviderKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateDiscordBot(testCtx, f.human, DiscordBotCreate{Scope: scopeA, Bot: DiscordBotInput{Name: "회의봇", Token: fakeBotToken}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range hostOnlyRoutes {
		if w := f.http(f.agent, r.method, r.path, r.body); w.Code != 403 || strings.Contains(w.Body.String(), testProviderKey) || strings.Contains(w.Body.String(), fakeBotToken) {
			t.Errorf("%s %s with an agent token = %d", r.method, r.path, w.Code)
		}
		if policy := httpRoutePolicies[r.method+" "+strings.Replace(r.path, "/r1/", "/{id}/", 1)]; len(policy.roles) == 0 {
			t.Errorf("%s %s names no role", r.method, r.path)
		}
	}
	_, handoff := f.svc.ProviderHandoff(testCtx, f.agent, scopeA)
	_, report := f.svc.ReportProviders(testCtx, f.agent, ProvidersReport{Scope: scopeA, Providers: &[]Provider{}})
	_, bots := f.svc.DiscordHandoff(testCtx, f.agent, scopeA)
	_, bot := f.svc.ReportDiscord(testCtx, f.agent, DiscordReport{Scope: scopeA, BotID: "b", State: "connected"})
	_, tools := f.svc.ReportAgentTools(testCtx, f.agent, AgentToolsReport{Scope: scopeA})
	_, reviews := f.svc.ReportCodeReviews(testCtx, f.agent, CodeReviewsReport{Scope: scopeA})
	for name, err := range map[string]error{"provider handoff": handoff, "provider report": report, "discord handoff": bots, "discord report": bot, "tool report": tools, "code review report": reviews} {
		if !errors.Is(err, ErrDenied) {
			t.Errorf("%s with an agent token: %v", name, err)
		}
	}
	// The refused calls took nothing: the host still collects both secrets.
	page, err := f.svc.ProviderHandoff(testCtx, runner, scopeA)
	if err != nil || len(page.Items) != 1 || page.Items[0].Key != testProviderKey {
		t.Fatal("the runner lost the key", len(page.Items), err)
	}
	list, err := f.svc.DiscordHandoff(testCtx, tokHost, scopeA)
	if err != nil || len(list.Items) != 1 || list.Items[0].Token != fakeBotToken {
		t.Fatal("the host lost the bot token", len(list.Items), err)
	}
}

// The desktop app runs the host tools with the owner's token, a server with a service token: both keep working.
func TestHostToolsKeepTheirRoutes(t *testing.T) {
	f := newMeetingFixture(t)
	verbs := append([]string{"handoff"}, allVerbs...)
	f.auth.actors[f.human] = actor("human-1", roleHuman, true, verbs...)
	f.auth.actors["tok-host-tools"] = actor("arkism-host", roleService, true, verbs...)
	for _, token := range []string{f.human, "tok-host-tools"} {
		for _, r := range hostOnlyRoutes {
			w := f.http(token, r.method, r.path, r.body)
			if want := map[bool]int{false: 200, true: 404}[strings.Contains(r.path, "/r1/") || r.path == "/v1/discord/report"]; w.Code != want {
				t.Errorf("%s %s = %d, want %d: %s", r.method, r.path, w.Code, want, w.Body.String())
			}
		}
	}
}

// The automatic review carries out a reviewer's verdict without a person, so an agent may not file one.
func TestAgentTokenCannotJudgeCandidates(t *testing.T) {
	f := newFixture(t)
	f.auth.actors[f.agent] = actor("agent-1", roleAgent, true, append([]string{"classify"}, allVerbs...)...)
	c := f.create(f.human, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "배포는 금요일에 한다", Sources: refs(f.source())}))
	in := CandidateClassifyInput{Scope: scopeA, ExpectedRevision: c.Revision, Risk: "low", Verdict: &CandidateVerdict{Action: "keep"}}
	ask := CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: c.ID, Text: c.Text}}}
	if _, err := f.svc.ClassifyCandidate(testCtx, f.agent, c.ID, in); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent judged a proposal", err)
	}
	if _, err := f.svc.PrescoreCandidates(testCtx, f.agent, ask); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent asked the review engine", err)
	}
	for path, body := range map[string]any{"/v1/memory_candidates/" + c.ID + "/classify": in, "/v1/memory_candidates/prescore": ask} {
		if w := f.http(f.agent, "POST", path, body); w.Code != 403 {
			t.Errorf("POST %s with an agent token = %d", path, w.Code)
		}
	}
	if got := f.get(f.human, "memory_candidates", scopeA, c.ID); got.Classification != nil && got.Classification.Verdict != nil {
		t.Fatal("a refused verdict was stored")
	}
	for _, role := range []string{roleHuman, roleService, roleClassifier} {
		f.auth.actors["tok-reviewer"] = actor("reviewer", role, true, "classify", "read")
		if _, err := f.svc.PrescoreCandidates(testCtx, "tok-reviewer", ask); err != nil {
			t.Fatal(role, err)
		}
	}
}

// The same with the real authorizer and the grant existing installs gave their agents: every action.
func TestPostgresAgentWithEveryActionCannotTakeAProviderKey(t *testing.T) {
	admin := isolatedPostgres(t)
	ctx := context.Background()
	scope := Scope{WorkspaceID: "org-a", ProjectID: "project-a"}
	token := map[string]string{}
	for principal, role := range map[string]string{"owner": roleHuman, "worker": roleService, "agent": roleAgent} {
		token[principal] = testPrincipalToken("host only " + principal)
		if err := admin.ProvisionPrincipal(ctx, PrincipalGrant{PrincipalID: principal, Role: role, Token: token[principal], OrganizationID: scope.WorkspaceID, ProjectID: scope.ProjectID, Actions: []string{"*"}}); err != nil {
			t.Fatal(err)
		}
	}
	app := restrictedPostgres(t, admin)
	auth, err := NewPostgresAuthorizer(app)
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(&Service{Repo: app, Auth: auth})
	call := func(principal, method, path string, body any) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path+"?workspace_id="+scope.WorkspaceID+"&project_id="+scope.ProjectID, strings.NewReader(structuredText(body)))
		req.Header.Set("Authorization", "Bearer "+token[principal])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, out := call("owner", "POST", "/v1/providers/keys", ProviderKeyInput{Scope: scope, Provider: "openai", Name: "work", Key: testProviderKey}); code != 200 {
		t.Fatal("add key", code, out)
	}
	if code, out := call("agent", "GET", "/v1/providers/handoff", nil); code != 403 || strings.Contains(out, testProviderKey) {
		t.Fatal("an agent token collected the typed key", code)
	}
	if code, _ := call("agent", "POST", "/v1/providers", ProvidersReport{Scope: scope, Providers: &[]Provider{}}); code != 403 {
		t.Fatal("an agent token reported the providers", code)
	}
	code, out := call("worker", "GET", "/v1/providers/handoff", nil)
	var page ProviderHandoffPage
	if err := json.Unmarshal([]byte(out), &page); err != nil || code != 200 || len(page.Items) != 1 || page.Items[0].Key != testProviderKey {
		t.Fatal("the runner did not get the key", code, err)
	}
}
