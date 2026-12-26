package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// profileMemory stores an active memory a person approved, with the given fields.
func (f *fixture) profileMemory(t *testing.T, in CreateInput, reach ...string) Record {
	t.Helper()
	in.Scope = cmp0(in.Scope, scopeA)
	in.Sources = refs(f.source())
	cand := f.create(f.human, "memory_candidates", candidateInput(in))
	review := CandidateReviewInput{Scope: in.Scope, ExpectedRevision: cand.Revision, Action: "approve"}
	if len(reach) == 2 {
		review.Reach, review.ReachProject = reach[0], reach[1]
	}
	m, err := f.svc.ReviewCandidate(testCtx, f.human, cand.ID, review)
	if err != nil || m.Status != statusActive {
		t.Fatal("profile memory", m.Status, err)
	}
	return m
}

func cmp0(s, def Scope) Scope {
	if s == (Scope{}) {
		return def
	}
	return s
}

func profileSectionOf(p Profile, name string) *ProfileSection {
	for i := range p.Sections {
		if p.Sections[i].Name == name {
			return &p.Sections[i]
		}
	}
	return nil
}

func profileIDs(sec *ProfileSection) []string {
	if sec == nil {
		return nil
	}
	ids := []string{}
	for _, it := range sec.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestProfileGroupsMemoriesBySection(t *testing.T) {
	f := newFixture(t)
	rule := f.profileMemory(t, CreateInput{Kind: "procedural", Text: "Always run the tests before a commit", Tags: []string{"rule:always"}})
	pref := f.profileMemory(t, CreateInput{Kind: "user", Text: "Prefers short answers in Korean", Tags: []string{"preference"}})
	fact := f.profileMemory(t, CreateInput{Kind: "user", Text: "Works as a backend engineer in Seoul"})
	proj := f.profileMemory(t, CreateInput{Kind: "decision", Text: "Arkism ships the profile API in 0.1.41", Tags: []string{"repo:arkism"}})
	ent := f.profileMemory(t, CreateInput{Kind: "semantic", Text: "The billing service runs on Postgres", Entities: []EntityInput{{Name: "Billing", Type: "project"}}})
	proc := f.profileMemory(t, CreateInput{Kind: "procedural", Text: "Reviews pull requests in the morning"})
	dropped := f.profileMemory(t, CreateInput{Kind: "decision", Text: "Use MySQL for billing", Tags: []string{"decision_status:dropped"}})
	lesson := f.profileMemory(t, CreateInput{Kind: "lesson", Text: "Flaky tests hide real failures"})
	general := f.profileMemory(t, CreateInput{Kind: "semantic", Text: "Go maps are not ordered"})

	p, err := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"rules": {rule.ID}, "preferences": {pref.ID}, "facts": {fact.ID}, "projects": {ent.ID, proj.ID}, "procedures": {proc.ID}}
	for name, ids := range want {
		got := profileIDs(profileSectionOf(p, name))
		if strings.Join(got, ",") != strings.Join(ids, ",") {
			t.Errorf("%s: got %v want %v", name, got, ids)
		}
	}
	for _, id := range []string{dropped.ID, lesson.ID, general.ID} {
		if strings.Contains(structuredText(p.Sections), id) {
			t.Errorf("memory %s does not belong in the profile", id)
		}
	}
	projects := profileSectionOf(p, "projects")
	if projects.Items[0].Group != "Billing" || projects.Items[1].Group != "arkism" {
		t.Fatalf("project groups: %+v", projects.Items)
	}
	if !strings.Contains(p.Text, "## Standing rules\n- Always run the tests before a commit\n") || !strings.Contains(p.Text, "- [arkism] Arkism ships the profile API in 0.1.41") {
		t.Fatalf("text block:\n%s", p.Text)
	}
	if p.Authority != AuthorityDataOnly || p.Revision == "" || p.Tokens == 0 || p.Tokens > p.MaxTokens || p.Omitted != 0 || p.Scanned != 9 {
		t.Fatalf("profile fields: %+v", p)
	}
	if it := profileSectionOf(p, "rules").Items[0]; it.Revision != rule.Revision || it.Rule != "always" || it.Reach == "" {
		t.Fatalf("provenance: %+v", it)
	}
}

func TestProfileBudgetAndRevision(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 12; i++ {
		f.profileMemory(t, CreateInput{Kind: "user", Text: "Fact number " + strings.Repeat("x", 40) + string(rune('a'+i))})
	}
	rule := f.profileMemory(t, CreateInput{Kind: "procedural", Text: "Never push to main", Tags: []string{"rule:never"}})
	p, err := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, MaxTokens: 80})
	if err != nil {
		t.Fatal(err)
	}
	if p.Tokens > 80 || p.Omitted == 0 || profileSectionOf(p, "facts").Omitted == 0 {
		t.Fatalf("budget not kept: tokens %d omitted %d", p.Tokens, p.Omitted)
	}
	// The first pass gives every section a share: the rule is in, though facts alone would fill the budget.
	if ids := profileIDs(profileSectionOf(p, "rules")); len(ids) != 1 || ids[0] != rule.ID {
		t.Fatalf("rule starved: %v", ids)
	}
	again, _ := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, MaxTokens: 80})
	if again.Revision != p.Revision || again.Text != p.Text {
		t.Fatal("the same memories gave another profile")
	}
	// A change to an included memory changes the revision.
	f.transition(f.human, colMemories, rule.ID, ChangeInput{Scope: scopeA, ExpectedRevision: rule.Revision, Status: "rejected", ReasonCode: "wrong"})
	if after, _ := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, MaxTokens: 80}); after.Revision == p.Revision || profileSectionOf(after, "rules") != nil {
		t.Fatal("a forgotten memory stays in the profile")
	}
}

// The caller sets a budget to save context, so the reply must not repeat every entry next to the text.
func TestProfileReplyStaysNearTheBudget(t *testing.T) {
	f := newFixture(t)
	for i := range 12 {
		f.profileMemory(t, CreateInput{Kind: "user", Text: fmt.Sprintf("사용자는 %d번째 보고서를 한국어로 짧게 받기를 좋아한다", i), Tags: []string{"preference"}})
	}
	rule := f.profileMemory(t, CreateInput{Kind: "procedural", Text: "Never push to main", Tags: []string{"rule:never"}})
	h := Handler(f.svc)
	base := "/v1/profile?workspace_id=" + scopeA.WorkspaceID + "&project_id=" + scopeA.ProjectID + "&max_tokens=400"
	read := func(query string) (Profile, *httptest.ResponseRecorder) {
		t.Helper()
		req := httptest.NewRequest("GET", base+query, nil)
		req.Header.Set("Authorization", "Bearer "+f.agent)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var p Profile
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(query, w.Code, w.Body)
		}
		return p, w
	}
	p, w := read("&include_sections=false")
	// Each line costs its text and one id; everything else in the reply is a few fixed fields.
	if limit := len(p.Text) + 48*len(p.MemoryIDs) + 600; w.Body.Len() > limit || strings.Contains(w.Body.String(), `"sections"`) {
		t.Fatalf("reply of %d bytes for %d bytes of text (limit %d): %s", w.Body.Len(), len(p.Text), limit, w.Body)
	}
	if lines := strings.Count(p.Text, "\n- "); lines != len(p.MemoryIDs) || lines < 2 || p.MemoryIDs[0] != rule.ID {
		t.Fatalf("%d lines, ids %v:\n%s", lines, p.MemoryIDs, p.Text)
	}
	// Without the word the entries come too, as they always did: a client may read them.
	full, _ := read("")
	if asked, _ := read("&include_sections=true"); len(full.Sections) == 0 || len(asked.Sections) != len(full.Sections) {
		t.Fatalf("sections: %d by default, %d when asked for", len(full.Sections), len(asked.Sections))
	}
	ids := []string{}
	for i := range full.Sections {
		ids = append(ids, profileIDs(&full.Sections[i])...)
	}
	if full.Text != p.Text || full.Revision != p.Revision || !slices.Equal(ids, p.MemoryIDs) {
		t.Fatalf("sections %v do not match the ids %v", ids, p.MemoryIDs)
	}
}

// One long memory at the top does not empty its section.
func TestProfileSkipsAnItemThatDoesNotFit(t *testing.T) {
	f := newFixture(t)
	for i := range 5 {
		f.profileMemory(t, CreateInput{Kind: "decision", Text: fmt.Sprintf("short decision %d", i), Tags: []string{"repo:arkism"}})
	}
	long := f.profileMemory(t, CreateInput{Kind: "decision", Text: strings.Repeat("긴 설명 문장입니다 ", 40), Tags: []string{"repo:arkism"}})
	p, err := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	sec := profileSectionOf(p, "projects")
	if sec == nil || len(sec.Items) != 5 || slices.Contains(profileIDs(sec), long.ID) || p.Omitted != 1 || p.Tokens > 100 {
		t.Fatalf("the long memory took the section with it: %d tokens, %d omitted, %+v", p.Tokens, p.Omitted, sec)
	}
}

func TestProfileRespectsPrivacyReachAndScope(t *testing.T) {
	f := newFixture(t)
	private := f.profileMemory(t, CreateInput{Kind: "user", Text: "Has a private hobby", Sensitivity: "private"})
	restricted := f.profileMemory(t, CreateInput{Kind: "user", Text: "Restricted detail", Sensitivity: "restricted"})
	project := f.profileMemory(t, CreateInput{Kind: "decision", Text: "Billing uses Postgres", Tags: []string{"repo:billing"}}, ReachProject, "billing")
	open := f.profileMemory(t, CreateInput{Kind: "user", Text: "Likes tea"})

	p, err := f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, IncludePrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	text := structuredText(p.Sections)
	if strings.Contains(text, private.ID) || strings.Contains(text, restricted.ID) || strings.Contains(text, project.ID) || !strings.Contains(text, open.ID) {
		t.Fatalf("agent profile: %s", text)
	}
	// A person asking for private items gets them; restricted ones never appear.
	if p, err = f.svc.GetProfile(testCtx, f.human, ProfileInput{Scope: scopeA, IncludePrivate: true}); err != nil || !strings.Contains(structuredText(p.Sections), private.ID) || strings.Contains(structuredText(p.Sections), restricted.ID) {
		t.Fatalf("human private profile: %v %v", structuredText(p.Sections), err)
	}
	// A project-reach memory shows for its own project key only.
	if p, err = f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, ProjectKey: "billing"}); err != nil || !strings.Contains(structuredText(p.Sections), project.ID) {
		t.Fatalf("project profile: %v", err)
	}
	// An agent scope also reads the user's own scope, where the user's statements land.
	agentScope := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, AgentID: "agent-x"}
	if p, err = f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: agentScope}); err != nil || !strings.Contains(structuredText(p.Sections), open.ID) {
		t.Fatalf("agent-scope profile: %v", err)
	}
	if _, err = f.svc.GetProfile(testCtx, f.agent, ProfileInput{Scope: scopeA, MaxTokens: 10}); !errors.Is(err, ErrInvalid) {
		t.Fatal("max_tokens below the floor", err)
	}
	if _, err = f.svc.GetProfile(testCtx, "nobody", ProfileInput{Scope: scopeA}); err == nil {
		t.Fatal("unknown caller read the profile")
	}
}

func TestParseProfileQuery(t *testing.T) {
	in, err := parseProfileQuery("workspace_id=w&project_id=p&max_tokens=300&project_key=billing&include_private=true&include_sections=false")
	if err != nil || in.MaxTokens != 300 || in.ProjectKey != "billing" || !in.IncludePrivate || !in.OmitSections || in.Scope.WorkspaceID != "w" {
		t.Fatal(in, err)
	}
	for _, raw := range []string{"workspace_id=w&project_id=p&max_tokens=x", "workspace_id=w&project_id=p&include_private=yes", "workspace_id=w&project_id=p&include_sections=1", "workspace_id=w&project_id=p&other=1", "workspace_id=w&workspace_id=v&project_id=p"} {
		if _, err := parseProfileQuery(raw); !errors.Is(err, ErrInvalid) {
			t.Error("accepted", raw)
		}
	}
}
