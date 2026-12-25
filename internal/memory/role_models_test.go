package memory

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// 설정 › 역할별 모델: only valid picks are stored, a report keeps them, and the read adds what runs by default.
func TestRoleModelSetReadAndClear(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.SetRoleModel(testCtx, f.agent, ProviderRoleModel{Scope: scopeA, Role: "extract", Model: "haiku 4.5", Provider: "anthropic"}); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent picked a role model", err)
	}
	for _, bad := range []ProviderRoleModel{
		{Scope: scopeA, Role: "nope", Model: "fixed"},
		{Scope: scopeA, Role: "route_judge", Model: "gpt"},
		{Scope: scopeA, Role: "skill_judge", Model: "chat"},
		{Scope: scopeA, Role: "skill_candidates", Model: "9"},
		{Scope: scopeA, Role: "skill_candidates", Model: "04"},
		{Scope: scopeA, Role: "extract", Model: "gemini-3-flash", Provider: "openai"}, // the host would run it on Gemini
		{Scope: scopeA, Role: "extract", Model: "antigravity-gemini-3.8-flash-low", Provider: "antigravity"},
		{Scope: scopeA, Role: "extract", Model: "grok-4", Provider: "xai"},
		{Scope: scopeA, Role: "reflect", Model: "grok-4", Provider: "xai"},
		{Scope: scopeA, Role: "skill_summary", Model: "gpt-6-sol", Provider: "openai"}, // the host has only Claude's program for it
		{Scope: scopeA, Role: "skill_summary", Model: "antigravity-gemini-3.8-flash-low", Provider: "google"},
		{Scope: scopeA, Role: "extract", Model: "basic"},
		{Scope: scopeA, Role: "skill_scan", Off: []string{"other"}},
		{Scope: scopeA, Role: "skill_scan", Off: []string{"cisco", "cisco"}},
		{Scope: scopeA, Role: "reflect", Model: "sonnet 5.5", Provider: "anthropic", Off: []string{"cisco"}},
		{Scope: scopeA, Role: "embed", Model: "x"},
	} {
		if _, err := f.svc.SetRoleModel(testCtx, f.human, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("bad pick accepted", bad, err)
		}
	}
	for _, ok := range []ProviderRoleModel{
		{Scope: scopeA, Role: "reflect", Model: "antigravity-gemini-3.8-flash-low", Provider: "google"},
		{Scope: scopeA, Role: "reflect", Model: "gpt-6-sol", Provider: "openai"},
		{Scope: scopeA, Role: "extract", Model: "antigravity-gemini-3.8-flash-low", Provider: "google"},
		{Scope: scopeA, Role: "extract", Model: "gpt-6-sol", Provider: "openai"}, // 기억 추출 also runs on Codex and Gemini
		{Scope: scopeA, Role: "extract", Model: "gemini-3-flash", Provider: "google"},
		{Scope: scopeA, Role: "extract", Model: "haiku 4.5", Provider: "anthropic"},
		{Scope: scopeA, Role: "skill_summary", Model: "basic"},
		{Scope: scopeA, Role: "skill_judge", Model: "fixed"},
		{Scope: scopeA, Role: "skill_candidates", Model: "4"},
		{Scope: scopeA, Role: "skill_scan", Off: []string{"cisco"}},
	} {
		if _, err := f.svc.SetRoleModel(testCtx, f.human, ok); err != nil {
			t.Fatal(ok, err)
		}
	}
	defaults := map[string]string{"extract": "haiku", "reflect": "sonnet", "skill_summary": "basic", "skill_scan": "spector,cisco"}
	if _, err := f.svc.ReportProviders(testCtx, f.runner(), ProvidersReport{Scope: scopeA, Providers: &[]Provider{}, RoleDefaults: defaults}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReportProviders(testCtx, f.runner(), ProvidersReport{Scope: scopeA, RoleDefaults: map[string]string{"route_judge": "clef"}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("the runner reported a memoryd role", err)
	}
	f.svc.SkillCandidates = 6
	got, err := f.svc.Providers(testCtx, f.human, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	p := got.Providers
	if p.Roles["extract"].Model != "haiku 4.5" || p.Roles["skill_scan"].Off[0] != "cisco" || p.Roles["skill_candidates"].Model != "4" {
		t.Fatal("picks", p.Roles)
	}
	if p.RoleDefaults["extract"] != "haiku" || p.RoleDefaults["skill_judge"] != "fixed" || p.RoleDefaults["skill_candidates"] != "6" || p.RoleDefaults["embed"] != f.emb.Space() {
		t.Fatal("defaults", p.RoleDefaults)
	}
	if !slices.Equal(p.RoleOptions["extract"], []string{"anthropic", "openai", "google"}) || !slices.Equal(p.RoleOptions["reflect"], p.RoleOptions["extract"]) || !slices.Equal(p.RoleOptions["route_judge"], []string{"fixed"}) || !slices.Equal(p.RoleOptions["embed"], []string{f.emb.Space()}) {
		t.Fatal("options", p.RoleOptions)
	}
	if r, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "skill_scan"}); err != nil || len(r.Providers.Roles["skill_scan"].Off) != 0 {
		t.Fatal("clear", err)
	}
	// #466: each model change keeps its before and after; an off-list change is not a model change.
	if _, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "extract", Model: "sonnet 5.5", Provider: "anthropic"}); err != nil {
		t.Fatal(err)
	}
	changes, extract := decisionsOf(f.repo, "role_model_changed"), []string{}
	for _, r := range changes {
		if r.Audit.ReasonCode == "extract" {
			extract = append(extract, r.Audit.Reason)
		}
	}
	slices.Sort(extract)
	if len(changes) != 10 || !slices.Equal(extract, []string{"- -> antigravity-gemini-3.8-flash-low", "antigravity-gemini-3.8-flash-low -> gpt-6-sol", "gemini-3-flash -> haiku 4.5", "gpt-6-sol -> gemini-3-flash", "haiku 4.5 -> sonnet 5.5"}) {
		t.Fatalf("role model history: %d changes, extract %q", len(changes), extract)
	}
}

// 구독/API: a CLI role's pick keeps how it is billed; a billing only goes with a model of the pick's own provider.
func TestRoleModelKeepsBilling(t *testing.T) {
	f := newFixture(t)
	for _, bad := range []ProviderRoleModel{
		{Scope: scopeA, Role: "extract", Model: "sonnet 5.5", Provider: "anthropic", Via: "card"},
		{Scope: scopeA, Role: "route_judge", Model: "jev", Via: "api"},
		{Scope: scopeA, Role: "skill_summary", Model: "basic", Via: "subscription"},
		{Scope: scopeA, Role: "extract", Via: "api"},
		{Scope: scopeA, Role: "extract", Model: "antigravity-gemini-3.8-flash-low", Provider: "google", Via: "api"}, // Antigravity's program takes no key
	} {
		if _, err := f.svc.SetRoleModel(testCtx, f.human, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("bad billing accepted", bad, err)
		}
	}
	r, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "reflect", Model: "sonnet 5.5", Provider: "anthropic", Via: "api"})
	if err != nil || r.Providers.Roles["reflect"].Via != "api" {
		t.Fatal("api pick", err)
	}
	if r, err = f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "reflect", Model: "sonnet 5.5", Provider: "anthropic", Via: "subscription"}); err != nil || r.Providers.Roles["reflect"].Via != "subscription" {
		t.Fatal("subscription pick", err)
	}
	reasons := []string{}
	for _, d := range decisionsOf(f.repo, "role_model_changed") {
		reasons = append(reasons, d.Audit.Reason)
	}
	slices.Sort(reasons)
	if !slices.Equal(reasons, []string{"- -> sonnet 5.5 (api)", "sonnet 5.5 (api) -> sonnet 5.5 (subscription)"}) {
		t.Fatalf("a billing change is a change: %q", reasons)
	}
	if _, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "extract", Model: "gpt-6-sol", Provider: "openai", Via: "api"}); err != nil {
		t.Fatal("codex billing", err)
	}
	if _, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: "extract", Model: "antigravity-gemini-3.8-flash-low", Provider: "google", Via: "subscription"}); err != nil {
		t.Fatal("Antigravity is a subscription", err)
	}
	if _, err := f.svc.SetAssistModel(testCtx, f.human, ProviderAssistModel{Scope: scopeA, Model: "antigravity-gemini-3.8-flash-low", Provider: "google", Via: "subscription"}); err != nil {
		t.Fatal("the app sends the billing of the group it was picked from", err)
	}
}

// route_skills runs the judge and the candidate count picked for the scope, and the defaults without a pick.
func TestRouteSkillsUsesPickedJudgeAndCount(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"design-review", "design-review-b", "design-review-c"} {
		if _, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/skills/" + id + "/SKILL.md", Content: "---\nname: " + id + "\n---\nReview.", Analysis: detailedSkillAnalysis()}); err != nil {
			t.Fatal(err)
		}
	}
	used, seen := "", 0
	judge := func(name string) SkillJudge {
		return judgeFunc(func(_ context.Context, _ string, c []SkillCandidate) (RouteResult, error) {
			used, seen = name, len(c)
			return RouteResult{SelectedID: c[0].ID, Provider: "test", Judgments: []SkillJudgment{{ID: c[0].ID, Suitability: 3, Confidence: 1}}}, nil
		})
	}
	f.svc.Router, f.svc.Judges, f.svc.SkillCandidates = judge("default"), map[string]SkillJudge{"jev": judge("jev")}, 1
	route := func(want string, n int) {
		t.Helper()
		used, seen = "", 0
		if _, err := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: "design review"}); err != nil {
			t.Fatal(err)
		}
		if used != want || seen != n {
			t.Fatalf("judge %q saw %d, want %q with %d", used, seen, want, n)
		}
	}
	route("default", 1)
	set := func(role, model string) {
		if _, err := f.svc.SetRoleModel(testCtx, f.human, ProviderRoleModel{Scope: scopeA, Role: role, Model: model}); err != nil {
			t.Fatal(err)
		}
	}
	set("skill_judge", "jev")
	set("skill_candidates", "3") // more than the server's 1: the one search already holds them
	route("jev", 3)
	set("skill_candidates", "2")
	route("jev", 2)
	set("skill_judge", "clef") // not on this server: the default judges
	route("default", 2)
	set("skill_judge", "fixed")
	route("", 0)
}

// 라우팅 판정 uses the picker picked for the scope; fixed skips it.
func TestModelPickerFollowsPick(t *testing.T) {
	def, jev := &fakePicker{}, &fakePicker{}
	s := &Service{ModelPicker: def, Pickers: map[string]ModelPicker{"jev": jev}}
	p := &Providers{Roles: map[string]ProviderRole{"route_judge": {Model: "jev"}}}
	if s.modelPicker(p.role("route_judge")) != jev || s.modelPicker((*Providers)(nil).role("route_judge")) != def {
		t.Fatal("picked picker")
	}
	p.Roles["route_judge"] = ProviderRole{Model: "fixed"}
	if s.modelPicker(p.role("route_judge")) != nil {
		t.Fatal("fixed still picks")
	}
	if got := engineName(s.Pickers, s.Pickers["jev"]); got != "jev" {
		t.Fatal("engine name", got)
	}
}

// POST /v1/providers merges role_defaults per key: a capture that reports only 기억 추출 and 반성·검토 keeps the
// runner's other host roles, and memoryd's own roles still come from memoryd on every read.
func TestProvidersReportMergesRoleDefaults(t *testing.T) {
	f := newFixture(t)
	runner := f.runner()
	post := func(body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/providers", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+runner)
		w := httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
	}
	scope := `{"workspace_id":"ws-a","project_id":"proj-a"}`
	post(`{"scope":` + scope + `,"role_defaults":{"extract":"haiku","reflect":"sonnet","skill_summary":"basic","skill_scan":"spector"}}`)
	post(`{"scope":` + scope + `,"role_defaults":{"extract":"openai-compatible:gpt-6-luna","reflect":"sonnet,openai-compatible:gpt-6-luna"}}`)
	r, err := f.svc.Providers(testCtx, runner, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	d := r.Providers.RoleDefaults
	if d["extract"] != "openai-compatible:gpt-6-luna" || d["reflect"] != "sonnet,openai-compatible:gpt-6-luna" || d["skill_summary"] != "basic" || d["skill_scan"] != "spector" {
		t.Fatal("merged", d)
	}
	if d["embed"] == "" || d["route_judge"] == "" || d["skill_judge"] == "" || d["skill_candidates"] == "" {
		t.Fatal("memoryd's own roles", d)
	}
	// memoryd's own roles cannot be written: the report is refused whole
	req := httptest.NewRequest("POST", "/v1/providers", strings.NewReader(`{"scope":`+scope+`,"role_defaults":{"embed":"none"}}`))
	req.Header.Set("Authorization", "Bearer "+runner)
	w := httptest.NewRecorder()
	Handler(f.svc).ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("embed written: HTTP %d", w.Code)
	}
}
