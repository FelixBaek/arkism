package memory

import (
	"slices"
	"testing"
)

func TestPrioritizeNamedSkill(t *testing.T) {
	generic := SkillCandidate{ID: "generic", Kind: "skill", SkillID: "design/brand", Name: "brand"}
	target := SkillCandidate{ID: "pinned", Kind: "skill", SkillID: "codex/brand-guidelines", Name: "brand-guidelines"}
	duplicate := SkillCandidate{ID: "copy", Kind: "skill", SkillID: "elsewhere/brand-guidelines", Name: target.Name}
	for _, tc := range []struct {
		query      string
		candidates []SkillCandidate
		winner     string
	}{
		{" BRAND-GUIDELINES ", []SkillCandidate{generic, target}, "pinned"},
		{"find brand-guidelines", []SkillCandidate{generic, target}, ""},
		{"brand-guidelines", []SkillCandidate{generic, target, duplicate}, ""},
		{"codex/brand-guidelines", []SkillCandidate{generic, duplicate, target}, "pinned"},
		{"/brand-guidelines", []SkillCandidate{generic, target}, "pinned"},
		{"@brand-guidelines", []SkillCandidate{generic, target}, "pinned"},
		{"$codex/brand-guidelines check this page", []SkillCandidate{generic, duplicate, target}, "pinned"},
		{"brand-guidelines", []SkillCandidate{generic, {ID: "extra", Kind: "plugin", Name: target.Name}}, ""},
	} {
		before := slices.Clone(tc.candidates)
		ok := prioritizeNamedSkill(tc.query, tc.candidates)
		if ok != (tc.winner != "") || ok && tc.candidates[0].ID != tc.winner {
			t.Fatal(tc.query, ok, tc.candidates)
		}
		ids := func(cs []SkillCandidate) []string {
			var out []string
			for _, c := range cs {
				if c.ID != tc.winner {
					out = append(out, c.ID)
				}
			}
			return out
		}
		if !slices.Equal(ids(before), ids(tc.candidates)) {
			t.Fatal("changed alternative order")
		}
	}
}

func TestRouteLiteralSkillWithOneCandidate(t *testing.T) {
	f := newFixture(t)
	ids := map[string]string{}
	for _, name := range []string{"brand", "artifact-template-brand-guidelines", "brand-guidelines"} {
		a := detailedSkillAnalysis()
		a.Name = name
		a.Description = "Use brand-guidelines when preparing branded assets."
		id := "design/" + name
		record, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: "/skills/" + id + "/SKILL.md", Content: "# " + name + "\nUse brand-guidelines.", Analysis: a})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = record.Record.ID
	}
	result, err := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: "brand-guidelines", Modes: []string{"exact", "fts"}, Limit: 1})
	if err != nil || result.SelectedID != ids["brand-guidelines"] || len(result.Judgments) != 1 || result.Judgments[0].ID != result.SelectedID {
		t.Fatal(result, err)
	}
}
