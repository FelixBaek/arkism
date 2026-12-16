package skills

import "testing"

func TestSkillCategoryIsTheFolderASkillSitsIn(t *testing.T) {
	for id, want := range map[string]string{
		"agent/mattpocock-skills/skills/engineering/code-review": "engineering",
		"agent/k-skill/skills/korean-spell":                      "k-skill",
		"agent/crewai-felix":                                     "general",
		"design/Figma/figma-use":                                 "figma",
		"solo":                                                   "general",
	} {
		if got := skillCategory(id); got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
}
