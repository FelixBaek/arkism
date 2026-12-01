package memory

import "testing"

func TestCodeEditingRequestDoesNotSelectReadOnlyReview(t *testing.T) {
	review := SkillCandidate{Description: "기존 코드 변경을 읽기 전용으로 검토한다.", AvoidWhen: []string{"파일 수정·커밋이 필요한 작업"}}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"코드를 고치고 테스트한 뒤 변경 내용을 검토해줘", false},
		{"코드를 수정하고 변경 내용을 검토해줘", false},
		{"코드는 수정하지 말고 기존 코드 변경을 검토해줘", true},
		{"기존 코드 변경을 읽기 전용으로 검토해줘", true},
	} {
		eligible := !(codeEditRequest.MatchString(tc.query) && excludesCodeEdits(review))
		if eligible != tc.want {
			t.Errorf("unexpected eligibility for %q", tc.query)
		}
	}
}

func TestExplicitEditingLanguage(t *testing.T) {
	for _, q := range []string{"Please fix the bug and review the patch", "modify this file", "이 파일을 직접 수정해 주세요"} {
		if !codeEditRequest.MatchString(q) {
			t.Errorf("missed %s", q)
		}
	}
	for _, q := range []string{"Review the changes to this file", "Don't modify the code", "코드를 수정한 사람이 남긴 변경 내용을 검토해줘"} {
		if codeEditRequest.MatchString(q) {
			t.Errorf("misread %s", q)
		}
	}
	if excludesCodeEdits(SkillCandidate{Description: "Create a read-only copy", AvoidWhen: []string{"editing unrelated metadata"}}) || excludesCodeEdits(SkillCandidate{Description: "파일 편집 도구", AvoidWhen: []string{"파일 수정 권한이 필요한 특수 환경"}}) {
		t.Fatal("excluded an unrelated skill")
	}
}

func TestRouteReadOnlySkillForExplicitTask(t *testing.T) {
	f := newFixture(t)
	a := detailedSkillAnalysis()
	a.Description = "Read-only design review."
	a.AvoidWhen = []string{"editing files is required"}
	edits := "fix the code and review"
	review := "design review"
	a.UseWhen = []string{edits, review}
	res, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: "design-review", Path: "/skills/design-review/SKILL.md", Content: "---\nname: design-review\n---\n" + edits + "\n" + review, Analysis: a})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{review, edits} {
		out, e := f.svc.RouteSkills(testCtx, f.human, SearchInput{Scope: scopeA, Query: q})
		if e != nil || (q == review && out.SelectedID != res.Record.ID) || (q == edits && len(out.Judgments) > 0) {
			t.Fatalf("%s: %+v %v", q, out, e)
		}
	}
}
