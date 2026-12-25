package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestDeletingAMemoryClearsDigestsAtOnce(t *testing.T) {
	f := newFixture(t)
	a, b := f.digestMemory("decision", "키 보관은 금고"), f.digestMemory("decision", "키는 금고에 보관")
	active := f.approveDigest("topic", f.proposeTopic("키 보관", "키는 금고에 보관한다.", memRefs(a, b)))
	other := f.proposeTopic("금고", "금고에 둔다.", memRefs(a, b)) // an open candidate holds the same text
	if err := f.svc.Delete(testCtx, f.human, "memories", b.ID, ChangeInput{Scope: scopeA, ExpectedRevision: b.Revision}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{active.ID, other.ID} {
		r := f.repo.store[colTopicDigests][recKey(scopeA, id)]
		if r.Text != "" || r.Summary != "" || r.Digest.Title != "" || r.Status != "stale" || !r.ContentErased {
			t.Fatalf("digest %s kept text after its memory was deleted: %+v", id, r)
		}
	}
	if rec, _ := f.svc.RecallDigests(testCtx, f.agent, DigestRecallInput{Scope: scopeA, Query: "금고"}); len(rec.Items) != 0 {
		t.Fatal("recall after erasure")
	}
}

func TestErasingASourceDeletesItsDigests(t *testing.T) {
	f := newFixture(t)
	a, b := f.digestMemory("decision", "배포 창은 금요일 금지"), f.digestMemory("decision", "금요일 배포 금지")
	v := f.approveDigest("topic", f.proposeTopic("배포 창", "금요일에는 배포하지 않는다.", memRefs(a, b)))
	src := f.repo.store[colTopicDigests][recKey(scopeA, v.ID)].Sources[0]
	srcRec := f.repo.store["sources"][recKey(scopeA, src.SourceID)]
	if err := f.svc.Delete(testCtx, f.human, "sources", srcRec.ID, ChangeInput{Scope: scopeA, ExpectedRevision: srcRec.Revision}); err != nil {
		t.Fatal(err)
	}
	token := erasureWorker(f)
	f.auth.actors[token] = actor("eraser-1", "service", true, "erase", "embed", "read")
	for i := 0; i < 50; i++ {
		// Embedding jobs of the erased memories fail on their own; only an empty queue ends the loop.
		if err := f.svc.WorkOnce(testCtx, token); errors.Is(err, ErrNotFound) {
			break
		}
	}
	if _, err := f.repo.Get(testCtx, colTopicDigests, scopeA, v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("digest survived the erasure of its source", err)
	}
}

// Permanently deleting a rule memory erases the rule made from it, by delete and by source erasure.
func TestErasingARuleMemoryErasesItsDirective(t *testing.T) {
	for _, bySource := range []bool{false, true} {
		f := newFixture(t)
		rule := CaptureClaim{Subject: "ids", Text: "항상 주민번호 앞자리를 가린다", Kind: "procedural", Basis: "explicit_user", Reason: "instruction", Rule: "always"}
		m := b1Approve(t, f, b1Candidate(t, f, "erase-rule", rule).ID)
		m = f.get(f.human, colMemories, scopeA, m.ID)
		if len(f.repo.store[colDirectives]) != 1 {
			t.Fatal("the rule has no directive")
		}
		if bySource {
			src := f.repo.store["sources"][recKey(scopeA, m.Sources[0].SourceID)]
			if err := f.svc.Delete(testCtx, f.human, "sources", src.ID, ChangeInput{Scope: scopeA, ExpectedRevision: src.Revision}); err != nil {
				t.Fatal(err)
			}
			token := erasureWorker(f)
			f.auth.actors[token] = actor("eraser-1", "service", true, "erase", "embed", "read")
			for i := 0; i < 50 && !errors.Is(f.svc.WorkOnce(testCtx, token), ErrNotFound); i++ {
			}
		} else if err := f.svc.Delete(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision}); err != nil {
			t.Fatal(err)
		}
		if left := f.repo.store[colDirectives]; len(left) != 0 {
			t.Fatalf("by source %v: the erased rule is still stored: %+v", bySource, left)
		}
	}
}

// A rule a person rewrote keeps their text and loses its link; one they only saved again is still the memory's text.
func TestErasingARuleMemoryKeepsAPersonsOwnRule(t *testing.T) {
	for text, kept := range map[string]bool{"항상 bun을 사용한다": true, "항상 pnpm을 사용한다": false} {
		f, old, _ := b1RuleAndCorrection(t)
		dirs, err := f.svc.directives(testCtx, scopeA, "context")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.svc.UpdateDirective(testCtx, f.human, dirs[0].ID, DirectiveInput{Scope: scopeA, ExpectedRevision: dirs[0].Revision, Title: "도구", Rule: text, Priority: 7, AppliesTo: "both"}); err != nil {
			t.Fatal(err)
		}
		old = f.get(f.human, colMemories, scopeA, old.ID)
		if err = f.svc.Delete(testCtx, f.human, colMemories, old.ID, ChangeInput{Scope: scopeA, ExpectedRevision: old.Revision}); err != nil {
			t.Fatal(err)
		}
		dirs, err = f.svc.directives(testCtx, scopeA, "context")
		if err != nil || len(dirs) == 1 != kept {
			t.Fatalf("%s: %+v %v", text, dirs, err)
		}
		if kept && (dirs[0].Text != text || dirs[0].Proposal != nil || dirs[0].Directive.Independent || dirs[0].Directive.Priority != 7) {
			t.Fatalf("the person's rule changed or kept its link: %+v", dirs[0])
		}
	}
}

// Space repair erases the rules of memories deleted before a deletion reached them.
func TestSpaceRepairErasesRulesOfDeletedMemories(t *testing.T) {
	f, old, _ := b1RuleAndCorrection(t)
	delete(f.repo.store[colMemories], recKey(scopeA, old.ID))
	for _, execute := range []bool{false, true} {
		out, err := f.svc.RepairSpace(testCtx, scopeA, execute)
		if err != nil || out.ErasedRules != 1 {
			t.Fatal(out, err)
		}
		if left := len(f.repo.store[colDirectives]); left != 1 == !execute {
			t.Fatal("execute", execute, "left", left)
		}
	}
}

// insertBehindNewer stores r behind 1001 copies of newer.
func insertBehindNewer(t *testing.T, p *Postgres, col string, r, newer Record) {
	t.Helper()
	err := p.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		for i := range 1001 {
			newer.ID = fmt.Sprintf("newer-%04d", i)
			if err := tx.Insert(ctx, col, newer); err != nil {
				return err
			}
		}
		return tx.Insert(ctx, col, r)
	})
	if err != nil {
		t.Fatal(col, err)
	}
}

// Derived text behind a thousand newer rows is erased as well.
func TestPostgresErasureReachesPastTheNewestThousandRows(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	m := f.activeMemory("고래상어 창고 비밀번호 규칙")
	old := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Millisecond)
	ref := []Ref{{Collection: colMemories, ID: m.ID, Revision: m.Revision}}
	row := func(id string, at time.Time) Record {
		return Record{ID: id, Scope: scopeA, Kind: "semantic", Status: statusActive, Revision: 1, Text: "고래상어", CreatedAt: at, UpdatedAt: at}
	}
	derived, digest, obs, model := row("old", old), row("old", old), row("old", old), row("old", old)
	derived.DreamDerivedFrom, digest.Digest = []string{m.ID}, &DigestData{Title: "고래상어", Members: ref}
	obs.Observation = &ObservationData{SourceMemories: ref}
	model.Text, model.MentalModel = "", &MentalModelData{Title: "창고", Query: "창고", Active: &DerivedRevision{Status: statusActive, Text: "고래상어", Citations: []Ref{{Collection: colMemories, ID: "old", Revision: 1}}}}
	rows := map[string]Record{colMemories: derived, colTopicDigests: digest, colObservations: obs, colMentalModels: model}
	for col, r := range rows {
		newer := row("newer", old.Add(time.Hour))
		newer.Text = "다른 내용"
		switch col {
		case colTopicDigests:
			newer.Digest = &DigestData{}
		case colObservations:
			newer.Observation = &ObservationData{}
		case colMentalModels:
			newer.MentalModel = &MentalModelData{}
		}
		insertBehindNewer(t, p, col, r, newer)
	}
	if err := f.svc.Delete(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision}); err != nil {
		t.Fatal(err)
	}
	for col := range rows {
		r, err := p.Get(testCtx, col, scopeA, "old")
		if err != nil || r.Text != "" || r.Digest != nil && r.Digest.Title != "" || r.MentalModel != nil && r.MentalModel.Active != nil {
			t.Errorf("%s keeps erased text: %+v %v", col, r, err)
		}
	}
}
