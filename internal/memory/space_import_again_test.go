//go:build linux || windows

package memory

import (
	"fmt"
	"testing"
)

// What a person imports is that person's kept memories and does not use up the daily limit for AI-written
// candidates; an agent's copy does, and the report says so.
func TestSpaceImportSaysWhyMemoriesWereNotTaken(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 4; i++ {
		f.activeMemory(fmt.Sprintf("팀 규칙 %d번: 배포 단계 %d을 확인한다", i, i*7), "rule")
	}
	f.svc.CandidateDailyLimit = 3
	clone := func() SpaceReport {
		job, err := f.svc.CloneSpace(testCtx, f.agent, scopeA, SpaceCloneInput{Target: scopeB})
		if err != nil {
			t.Fatal(err)
		}
		return *waitSpaceJob(t, f, scopeA, job.ID).Report
	}
	report := clone()
	if report.Imported != 3 || report.Rejected != 1 || len(report.Skipped) != 0 {
		t.Fatalf("report = %+v", report)
	}
	want := SpaceSkip{Section: colMemories, Reason: ErrCandidateQuota.Error(), Count: 1}
	if len(report.RejectedReasons) != 1 || report.RejectedReasons[0] != want {
		t.Fatalf("reasons = %+v", report.RejectedReasons)
	}
	if own := importBundle(t, f, scopeB, exportBundle(t, f, scopeA, SpaceExportInput{}), ""); own.Imported+own.Merged != 4 || own.Rejected != 0 {
		t.Fatalf("a person's import stopped at the daily limit: %+v", own)
	}
	f.svc.CandidateDailyLimit = 50 // the next day
	if again := clone(); again.Imported+again.Merged != 4 || again.Rejected != 0 {
		t.Fatalf("the rest was not taken: %+v", again)
	}
}

func TestSpaceImportAgainAddsNoDefinitionCopies(t *testing.T) {
	t.Run("fake", func(t *testing.T) { checkSpaceImportAgain(t, newFixture(t)) })
	t.Run("postgres", func(t *testing.T) {
		f := newFixture(t)
		f.svc.Repo = isolatedPostgres(t)
		checkSpaceImportAgain(t, f)
	})
}

func checkSpaceImportAgain(t *testing.T, f *fixture) {
	in := directiveInput("단위", "항상 미터법을 쓴다", "both", 7)
	in.Scope = scopeA
	if _, err := f.svc.CreateDirective(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateMentalModel(testCtx, f.human, MentalModelInput{Scope: scopeA, Title: "배포 습관", Query: "우리는 어떻게 배포하나", Refresh: MentalModelRefresh{Mode: "manual"}}); err != nil {
		t.Fatal(err)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	if r := importBundle(t, f, scopeB, bundle, ""); r.Imported != 2 {
		t.Fatalf("first import = %+v", r)
	}
	if r := importBundle(t, f, scopeB, bundle, ""); r.Imported != 0 || r.Merged != 2 {
		t.Fatalf("second import = %+v", r)
	}
	for _, col := range []string{colDirectives, colMentalModels} {
		rows, err := f.svc.Repo.ListRecords(testCtx, scopeB, col, 10)
		if err != nil || len(rows) != 1 {
			t.Errorf("%s: %d copies, %v", col, len(rows), err)
		}
	}
	// The same title with another text is another rule.
	in.Rule = "항상 섭씨를 쓴다"
	if _, err := f.svc.CreateDirective(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	if r := importBundle(t, f, scopeB, exportBundle(t, f, scopeA, SpaceExportInput{}), ""); r.Imported != 1 || r.Merged != 2 {
		t.Fatalf("third import = %+v", r)
	}
}
