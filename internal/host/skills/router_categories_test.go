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

// An agent connection reads the skill catalog in the user's agent-less scope, where
// skills are imported, and keeps its agent scope for everything else.
func TestAgentConnectionReadsSkillsInTheUserScope(t *testing.T) {
	t.Setenv("ARKISM_AGENT", "reviewer")
	t.Setenv("ARKISM_USER", "management:owner")
	t.Setenv("ARKISM_WORKSPACE", "default")
	t.Setenv("ARKISM_PROJECT", "default")
	payload, _ := routePayload("write go tests", "")
	scope := payload["scope"].(map[string]any)
	if scope["agent_id"] != "" || scope["user_id"] != "management:owner" {
		t.Fatalf("route scope = %v", scope)
	}
	if q := skillScopeQuery(); q != "workspace_id=default&project_id=default&user_id=management%3Aowner&agent_id=" {
		t.Fatalf("skill scope query = %s", q)
	}
	if c, err := newHubClient("http://x", "t", skillScope(), t.TempDir(), 0); err != nil || c.scope["agent_id"] != "" {
		t.Fatalf("hub scope = %v %v", c, err)
	}
	if scopeQueryAll() == skillScopeQuery() {
		t.Fatal("memory tools must keep the agent scope")
	}
}
