package memory

import (
	"slices"
	"strings"
	"testing"
)

func TestSkillCategoryAndCategoryFilter(t *testing.T) {
	for id, want := range map[string]string{
		"agent/mattpocock-skills/skills/engineering/code-review": "engineering",
		"agent/k-skill/skills/korean-spell":                      "k-skill",
		"agent/crewai-felix":                                     "general",
		"design/Figma/figma-use":                                 "figma",
	} {
		if got := SkillCategory(id); got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
	all := []SkillCandidate{{Kind: "skill", SkillID: "a/engineering/x"}, {Kind: "skill", SkillID: "a/system/y"}, {Kind: "mcp", SkillID: "engineering/z"}}
	extras := []SkillCandidate{{Kind: "mcp"}}
	if got, ex := inSkillCategory(slices.Clone(all), extras, ""); len(got) != 3 || len(ex) != 1 {
		t.Fatal("no category changed the candidates", got, ex)
	}
	got, ex := inSkillCategory(slices.Clone(all), extras, " Engineering ")
	if len(got) != 1 || got[0].SkillID != "a/engineering/x" || ex != nil {
		t.Fatal(got, ex)
	}
	if validSkillRouteInput(SearchInput{Category: strings.Repeat("x", 129)}) {
		t.Fatal("an overlong category was accepted")
	}
}
