//go:build linux || windows

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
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

// A space takes its own export without a second memory: also one that no conversation or import left a mark for, one
// that belongs to a repository, and one with a date. In another space each arrives with its repository and its date.
func TestSpaceImportOfItsOwnExportAddsNothing(t *testing.T) {
	f := newFixture(t)
	day := &RecallTimeWindow{Phrase: "3월 5일", From: time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 3, 6, 0, 0, 0, 0, time.UTC)}
	f.activeMemory("배포는 화요일에 한다")
	for _, r := range []Record{{Kind: "project", Text: "이 저장소는 탭을 쓴다", Tags: []string{"capture", "repo:acme/arkism", "정리"}}, {Kind: "episodic", Text: "어제 새 서버로 옮겼다", Occurred: day},
		{Kind: "rule", Text: "빌드가 실패하면 로그를 먼저 본다"}} {
		r.ID, r.Status, r.Sensitivity = ID(), statusActive, "internal"
		f.put(colMemories, r)
	}
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{Include: []string{colMemories}})
	if r := importBundle(t, f, scopeA, bundle, "approved"); r.Merged != 4 || r.Imported != 0 || len(scopeRecords(f, "memory_candidates", scopeA)) != 1 {
		t.Fatalf("own export = %+v", r)
	}
	if r := importBundle(t, f, scopeB, bundle, "approved"); r.Approved != 4 || r.Merged != 0 {
		t.Fatalf("into another space = %+v", r)
	}
	for _, m := range scopeRecords(f, colMemories, scopeB) {
		wantRepo, wantDay := "", (*RecallTimeWindow)(nil)
		switch m.Text {
		case "이 저장소는 탭을 쓴다":
			wantRepo = "acme/arkism"
		case "어제 새 서버로 옮겼다":
			wantDay = day
		}
		if repoTag(m.Tags) != wantRepo || !sameOccurred(m.Occurred, wantDay) {
			t.Errorf("%q arrived with repository %q and date %+v", m.Text, repoTag(m.Tags), m.Occurred)
		}
	}
	if r := importBundle(t, f, scopeB, exportBundle(t, f, scopeB, SpaceExportInput{Include: []string{colMemories}}), "approved"); r.Merged != 4 || r.Imported != 0 {
		t.Fatalf("the copy's own export = %+v", r)
	}
	// The same words about another repository, or another day, are another memory.
	for old, other := range map[string]string{"repo:acme/arkism": "repo:acme/web", "2026-03-0": "2026-04-0"} {
		m, lines, err := parseSpaceBundle(bundle)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(lines)
		if err = json.Unmarshal([]byte(strings.ReplaceAll(string(raw), old, other)), &lines); err != nil {
			t.Fatal(err)
		}
		r, err := f.svc.runSpaceImport(testCtx, &spaceImporter{s: f.svc, token: f.human, d: Decision{Allowed: true, PrincipalID: "human-1", Role: roleHuman, Scope: scopeA}, scope: scopeA, m: m}, sliceLines(lines))
		if err != nil || r.Merged != 3 || r.Imported != 1 {
			t.Fatalf("with %s = %+v %v", other, r, err)
		}
	}
}

// The deletion of a space takes the row of an import with it. What is not written yet stays out.
func TestSpaceImportStopsWhenItsJobIsGone(t *testing.T) {
	for _, want := range []int{0, spaceImportChunk, spaceImportChunk + 3} {
		f := newFixture(t)
		for i := range spaceImportChunk + 3 {
			f.activeMemory(fmt.Sprintf("팀 규칙 %d번: 배포 단계 %d을 확인한다", i, i*7), "rule")
		}
		m, lines, err := parseSpaceBundle(exportBundle(t, f, scopeA, SpaceExportInput{Include: []string{colMemories}}))
		if err != nil {
			t.Fatal(err)
		}
		imp := &spaceImporter{s: f.svc, token: f.human, d: Decision{Allowed: true, PrincipalID: "human-1", Role: roleHuman, Scope: scopeB}, scope: scopeB, m: m, checked: time.Now().Add(time.Hour), alive: func(context.Context) error {
			if len(scopeRecords(f, "memory_candidates", scopeB)) >= want {
				return ErrNotFound
			}
			return nil
		}}
		if r, err := f.svc.runSpaceImport(testCtx, imp, sliceLines(lines)); !errors.Is(err, ErrNotFound) || r.Imported != want {
			t.Fatalf("gone after %d: %+v %v", want, r, err)
		}
	}
}
