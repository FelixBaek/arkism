package memory

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSkillInvocationPolicy(t *testing.T) {
	for _, tc := range []struct {
		text   string
		manual bool
	}{
		{"\ufeff---\r\nname: demo\r\ndisable-model-invocation: true # direct only\r\n---\r\nBody", true},
		{"---\ndisable-model-invocation: false\n---", false},
		{"---\nname: demo\n---\ndisable-model-invocation: true", false},
		{"---\ndescription: |\n  disable-model-invocation: true\n---", false},
		{"---\ndisable-model-invocation: invalid\n---", true},
		{"A normal Markdown skill", false},
	} {
		if skillInvocationPolicy(tc.text).Manual != tc.manual {
			t.Errorf("policy for %q", tc.text)
		}
	}
}

func TestRouteManualSkillRequiresAnExplicitName(t *testing.T) {
	f := newFixture(t)
	ids := map[string]string{}
	for _, id := range []string{"design-review", "alternative-review"} {
		content := "---\nname: " + id + "\n"
		if id == "design-review" {
			content += "disable-model-invocation: true\n"
		}
		content += "---\nReview the design."
		imp, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/skills/" + id + "/SKILL.md", Content: content, Analysis: detailedSkillAnalysis()})
		if err != nil {
			t.Fatal(err)
		}
		ids[id] = imp.Record.ID
	}
	for _, tc := range []struct {
		q      string
		manual bool
	}{
		{"design review", false}, {"design-review", true}, {"/design-review", true}, {"$design-review", true}, {"@design-review", true},
	} {
		out, err := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: tc.q})
		if err != nil {
			t.Fatal(err)
		}
		want := ids["alternative-review"]
		if tc.manual {
			want = ids["design-review"]
		}
		if len(out.Judgments) != 1 || out.Judgments[0].ID != want {
			t.Errorf("%q: %+v", tc.q, out)
		}
	}
	for _, q := range []string{"please implement the change", "explain /implement", "/implement-other"} {
		if namesManualSkill(q, "x/implement") {
			t.Fatalf("ordinary request treated as command: %s", q)
		}
	}
	if !namesManualSkill("/implement change the fixture", "x/implement") {
		t.Fatal("lost command arguments")
	}
}

func TestRoutingLoadBudgetUsesUnicodeAndPreservesEligibleAlternatives(t *testing.T) {
	rows := []SkillCandidate{{ID: "long", SkillID: "long-skill", Name: "long-skill", Kind: "skill"}, {ID: "short", SkillID: "short-skill", Name: "short-skill", Kind: "skill"}}
	versions := map[string]Record{"long": {Sources: []SourceRef{{SourceID: "a"}}}, "short": {Sources: []SourceRef{{SourceID: "b"}}}}
	sources := map[string]Record{"a": {Text: "한글😀"}, "b": {Text: "한글"}}
	for _, tc := range []struct {
		query string
		limit int
		want  string
	}{
		{"find a skill", 2, "short"}, {"long-skill", 2, ""}, {"long-skill", 3, "long,short"}, {"find a skill", 0, ""},
	} {
		known := map[string]bool{"long": true, "short": true}
		got := filterSkillLoadBudget(tc.query, tc.limit, append([]SkillCandidate(nil), rows...), versions, sources, known)
		var ids []string
		for _, v := range got {
			ids = append(ids, v.ID)
		}
		if strings.Join(ids, ",") != tc.want || len(known) != len(ids) {
			t.Errorf("%+v: candidates %v, known %v", tc, ids, known)
		}
	}
}

func TestRouteLoadBudgetHeader(t *testing.T) {
	f := newFixture(t)
	analyzedSkill(t, f)
	for _, tc := range []struct {
		value  string
		status int
	}{{"-1", 400}, {"wide", 400}, {"0", 200}, {"40000", 200}, {"", 200}} {
		req := httptest.NewRequest("POST", "/v1/skills/route", strings.NewReader(structuredText(SearchInput{Scope: scopeA, Query: "index"})))
		req.Header.Set("Authorization", "Bearer "+f.human)
		if tc.value != "" {
			req.Header.Set("X-Arkism-Skill-Max-Chars", tc.value)
		}
		res := httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("header %q: %d", tc.value, res.Code)
		}
	}
}
