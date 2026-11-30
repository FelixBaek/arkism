package memory

import "testing"

func TestRoutineSkillRequest(t *testing.T) {
	for _, q := range []string{"좋은 아침이야", "안녕하세요!", "  GOOD    MORNING!", "2 더하기 3은 얼마야?", "What is 19 divided by 2?", "-4.5 × 3"} {
		if !routineSkillRequest(q) {
			t.Errorf("missed routine request %q", q)
		}
	}
	for _, q := range []string{"좋은 아침 인사말을 윤문해줘", "morning", "Run the good morning skill", "use a calculator for 2+3", "2+3 in SQL", "12/5 파일 열기", "12/5", "2026-11", "2 더하기 3 계산 과정을 설명하는 수업자료를 만들어줘", "brand-guidelines", "engineering-workflow-ko"} {
		if routineSkillRequest(q) {
			t.Errorf("suppressed task %q", q)
		}
	}
}

func TestRouteSkillsRoutineWithAvailableTools(t *testing.T) {
	f := newFixture(t)
	extra := []SkillCandidate{{ID: "mcp-calculator", Kind: "mcp", Name: "calculator", Description: "Arithmetic"}}
	for _, q := range []string{"좋은 아침이야", "2 더하기 3은 얼마야?"} {
		out, e := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: q, ExtraCandidates: extra})
		if e != nil || out.SelectedID != "" || len(out.Judgments) != 0 || out.RouteID == "" || out.Authority != AuthorityDataOnly {
			t.Fatalf("routine route: %+v %v", out, e)
		}
	}
	for _, q := range []string{"use calculator for 2 + 3", "calculator"} {
		out, e := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: q, ExtraCandidates: extra})
		if e != nil || out.SelectedID != extra[0].ID {
			t.Fatalf("tool request: %+v %v", out, e)
		}
	}
	extra[0].Name = "hello"
	out, e := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: "hello", ExtraCandidates: extra})
	if e != nil || out.SelectedID != extra[0].ID {
		t.Fatalf("explicit name: %+v %v", out, e)
	}
}

func TestRoutineCandidateUsesDeclaredTrigger(t *testing.T) {
	if !routineCandidateMatches("안녕하세요", SkillCandidate{Name: "welcome", UseWhen: []string{"안녕하세요"}}) {
		t.Fatal("lost explicit greeting trigger")
	}
	if routineCandidateMatches("좋은 아침이야", SkillCandidate{Name: "morning", UseWhen: []string{"아침 브리프 보여줘"}}) {
		t.Fatal("greeting requested a briefing")
	}
}
