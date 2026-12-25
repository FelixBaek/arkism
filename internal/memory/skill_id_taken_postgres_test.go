package memory

import (
	"errors"
	"testing"
)

func TestPostgresSkillIDOfAnotherSpaceIsNamed(t *testing.T) {
	f := newFixture(t)
	f.svc.Repo = isolatedPostgres(t)
	in := ImportSkillInput{Scope: scopeA, SkillID: "recipe", Path: "/skills/recipe/SKILL.md", Content: "# Recipe\nCook.", Analysis: detailedSkillAnalysis()}
	if _, err := f.svc.ImportSkill(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	in.Scope = scopeB
	_, err := f.svc.ImportSkill(testCtx, f.human, in)
	if !errors.Is(err, ErrSkillIDTaken) || !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if code, status := errorResponse(err); code != "skill_id_taken" || status != 409 {
		t.Fatal(code, status)
	}
}
