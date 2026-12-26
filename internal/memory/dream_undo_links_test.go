package memory

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func eachDreamStore(t *testing.T, check func(*testing.T, dreamSeed)) {
	t.Run("fake", func(t *testing.T) { check(t, newDreamSeed(t, nil)) })
	t.Run("postgres", func(t *testing.T) { check(t, newDreamSeed(t, isolatedPostgres(t))) })
}

// One run retires a memory and then the one it was kept for: undoing the run puts both back.
func TestDreamUndoWholeRunWithARowChangedTwice(t *testing.T) {
	eachDreamStore(t, func(t *testing.T, s dreamSeed) {
		n := s.f.create(s.f.agent, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "답변은 이제 영어로 쓴다", Sources: refs(s.f.source()), Generator: &Generator{Model: "m", PromptVersion: "v1", PipelineVersion: "v1"}}))
		dreamPatch(t, s.f, "memory_candidates", n.ID, func(r *Record) {
			r.Classification = &CandidateClassification{Risk: "low", Relation: "newer_version", DupHint: s.keep.ID}
		})
		item := s.run(t)
		twice := 0
		for _, c := range item.Run.Changes {
			if slices.ContainsFunc(c.Rows, func(r dreamRow) bool { return r.ID == s.keep.ID }) {
				twice++
			}
		}
		if twice < 2 {
			t.Fatalf("the run touched the kept memory %d times", twice)
		}
		out, err := s.f.svc.UndoDream(testCtx, s.f.human, item.ID, DreamUndoInput{Scope: scopeA})
		if err != nil || len(out.Conflicts) != 0 || len(out.Undone) != len(item.Run.Changes) {
			t.Fatalf("undone %v, conflicts %v, err %v", out.Undone, out.Conflicts, err)
		}
		for _, id := range []string{s.retire.ID, s.keep.ID, s.old.ID} {
			if got := s.status(t, colMemories, id); got != statusActive {
				t.Errorf("%s is %s", id, got)
			}
		}
	})
}

// A person's edit between two changes still blocks the older one.
func TestFollowUndoneRowStopsAtAnotherWriter(t *testing.T) {
	older := []DreamChange{{Rows: []dreamRow{{Collection: colMemories, ID: "m", AfterRevision: 3}}}}
	followUndoneRow(older, dreamRow{Collection: colMemories, ID: "m", BeforeRevision: 4, AfterRevision: 5}, 6)
	if got := older[0].Rows[0].AfterRevision; got != 3 {
		t.Fatalf("after revision = %d", got)
	}
	followUndoneRow(older, dreamRow{Collection: colMemories, ID: "m", BeforeRevision: 3, AfterRevision: 5}, 6)
	if got := older[0].Rows[0].AfterRevision; got != 6 {
		t.Fatalf("after revision = %d", got)
	}
}

func TestDreamUndoDropsSupersedeLinks(t *testing.T) {
	eachDreamStore(t, func(t *testing.T, s dreamSeed) {
		item := s.run(t)
		before, err := s.f.svc.Repo.Get(testCtx, colMemories, scopeA, s.retire.ID)
		if err != nil || before.SupersededBy == nil {
			t.Fatal("the run did not supersede", err)
		}
		if _, err := s.f.svc.UndoDream(testCtx, s.f.human, item.ID, DreamUndoInput{Scope: scopeA}); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{s.retire.ID, s.keep.ID, s.old.ID} {
			r, err := s.f.svc.Repo.Get(testCtx, colMemories, scopeA, id)
			if err != nil || r.Status != statusActive || r.SupersededBy != nil || len(r.Supersedes) != 0 {
				t.Errorf("%s: status %s, superseded by %v, supersedes %v, err %v", r.Text, r.Status, r.SupersededBy, r.Supersedes, err)
			}
		}
		rels, err := s.f.svc.Repo.ListRecordsByStatus(testCtx, scopeA, "memory_relations", statusActive, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rels {
			if r.Kind == GraphSupersedes {
				t.Errorf("relation %v is still active", r.Relations)
			}
		}
	})
}

// ruleCapture is a rule the user stated, noticed (turn_completed) or ordered (explicit_remember).
func ruleCapture(t *testing.T, f *fixture, eventType, event, text string) CaptureItem {
	t.Helper()
	at := time.Now().UTC().Add(-time.Minute)
	out, err := f.svc.Capture(testCtx, f.human, CaptureInput{Scope: scopeA, Event: CaptureEvent{ID: event, Type: eventType, OriginProduct: "claude", SessionID: "s1", OccurredAt: &at}, Generator: &Generator{Model: "m", PromptVersion: "v1", PipelineVersion: "v1"},
		Claims: []CaptureClaim{{Subject: "규칙", Text: text, Kind: "procedural", Basis: "explicit_user", Reason: "said so", Rule: "always"}}})
	if err != nil || out.Items[0].CandidateID == "" {
		t.Fatal(out, err)
	}
	return out.Items[0]
}

// approvedRule is a rule that waited and a person approved.
func approvedRule(t *testing.T, f *fixture, event, text string) Record {
	t.Helper()
	c, err := f.svc.Repo.Get(testCtx, "memory_candidates", scopeA, ruleCapture(t, f, "turn_completed", event, text).CandidateID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// orderedRule is a rule the user ordered, in force without a review.
func orderedRule(t *testing.T, f *fixture, event, text string) Record {
	t.Helper()
	item := ruleCapture(t, f, "explicit_remember", event, text)
	if item.Status != "accepted" || item.MemoryID == "" {
		t.Fatalf("%+v", item)
	}
	return f.get(f.human, colMemories, scopeA, item.MemoryID)
}

func enforcedRules(t *testing.T, f *fixture) []string {
	t.Helper()
	list, err := f.svc.directives(testCtx, scopeA, "context")
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, d := range list {
		out = append(out, d.Text)
	}
	slices.Sort(out)
	return out
}

func TestRestoredRuleIsEnforcedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		pg   bool
		rule func(*testing.T, *fixture, string, string) Record
	}{"fake": {false, approvedRule}, "postgres": {true, approvedRule}, "ordered": {false, orderedRule}, "ordered, postgres": {true, orderedRule}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if c.pg {
				f.svc.Repo = isolatedPostgres(t)
			}
			first := c.rule(t, f, "ev-1", "항상 커밋 전에 린트를 돌린다")
			first = f.transition(f.human, colMemories, first.ID, ChangeInput{Scope: scopeA, ExpectedRevision: first.Revision, Status: "rejected"})
			approvedRule(t, f, "ev-2", "항상 테스트를 먼저 쓴다") // retires the removed rule's directive
			if _, err := f.svc.RestoreMemory(testCtx, f.human, first.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: first.Revision}); err != nil {
				t.Fatal(err)
			}
			if got := enforcedRules(t, f); len(got) != 2 {
				t.Fatalf("enforced rules = %v", got)
			}
			all, err := f.svc.ListDirectives(testCtx, f.human, scopeA, 50, "")
			if err != nil || len(all.Items) != 2 {
				t.Fatalf("%d directives, want the retired one back and no copy: %v", len(all.Items), err)
			}
		})
	}
}

// The same for a rule whose end date passed: a later date brings the memory back, and its rule with it.
func TestLaterEndDateEnforcesTheRuleAgain(t *testing.T) {
	eachRuleStore(t, func(t *testing.T, f *fixture) {
		first := approvedRule(t, f, "ev-1", "항상 커밋 전에 린트를 돌린다")
		at := time.Now().UTC().Add(400 * time.Millisecond)
		first, err := f.svc.SetMemoryExpiry(testCtx, f.human, first.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: first.Revision, ExpiresAt: &at})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(at) + 50*time.Millisecond)
		approvedRule(t, f, "ev-2", "항상 테스트를 먼저 쓴다") // retires the expired rule's directive
		if got := enforcedRules(t, f); len(got) != 1 {
			t.Fatalf("enforced rules = %v", got)
		}
		later := time.Now().UTC().Add(time.Hour)
		if _, err = f.svc.SetMemoryExpiry(testCtx, f.human, first.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: first.Revision, ExpiresAt: &later}); err != nil {
			t.Fatal(err)
		}
		if got := enforcedRules(t, f); len(got) != 2 {
			t.Fatalf("enforced rules = %v", got)
		}
	})
}

func eachRuleStore(t *testing.T, check func(*testing.T, *fixture)) {
	t.Run("fake", func(t *testing.T) { check(t, newFixture(t)) })
	t.Run("postgres", func(t *testing.T) {
		f := newFixture(t)
		f.svc.Repo = isolatedPostgres(t)
		check(t, f)
	})
}

// A rule a person turned off stays off when its memory is removed and brought back.
func TestRestoreKeepsARuleThePersonTurnedOff(t *testing.T) {
	f := newFixture(t)
	first := approvedRule(t, f, "ev-1", "항상 커밋 전에 린트를 돌린다")
	list, err := f.svc.ListDirectives(testCtx, f.human, scopeA, 50, "")
	if err != nil || len(list.Items) != 1 {
		t.Fatal(list, err)
	}
	d, off := list.Items[0], false
	if _, err = f.svc.UpdateDirective(testCtx, f.human, d.ID, DirectiveInput{Scope: scopeA, Title: d.Title, Rule: d.Rule, Priority: d.Priority, AppliesTo: d.AppliesTo, Active: &off, ExpectedRevision: d.Revision}); err != nil {
		t.Fatal(err)
	}
	first = f.transition(f.human, colMemories, first.ID, ChangeInput{Scope: scopeA, ExpectedRevision: first.Revision, Status: "rejected"})
	if _, err = f.svc.RestoreMemory(testCtx, f.human, first.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: first.Revision}); err != nil {
		t.Fatal(err)
	}
	if got := enforcedRules(t, f); len(got) != 0 {
		t.Fatalf("enforced rules = %v", got)
	}
}

// A rule a person deleted stays deleted when its memory is removed and brought back, and the note
// that keeps it so carries none of its text.
func TestRestoreKeepsARuleThePersonDeleted(t *testing.T) {
	eachRuleStore(t, checkRestoreKeepsDeletedRule)
}

func checkRestoreKeepsDeletedRule(t *testing.T, f *fixture) {
	first := approvedRule(t, f, "ev-1", "항상 커밋 전에 린트를 돌린다")
	list, err := f.svc.ListDirectives(testCtx, f.human, scopeA, 50, "")
	if err != nil || len(list.Items) != 1 {
		t.Fatal(list, err)
	}
	if err = f.svc.DeleteDirective(testCtx, f.human, list.Items[0].ID, DirectiveDeleteInput{Scope: scopeA, ExpectedRevision: list.Items[0].Revision}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		first = f.transition(f.human, colMemories, first.ID, ChangeInput{Scope: scopeA, ExpectedRevision: first.Revision, Status: "rejected"})
		if first, err = f.svc.RestoreMemory(testCtx, f.human, first.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: first.Revision}); err != nil {
			t.Fatal(err)
		}
		if got := enforcedRules(t, f); len(got) != 0 {
			t.Fatalf("enforced rules = %v", got)
		}
	}
	checkDeletedRuleNote(t, f, first.ID)
	approvedRule(t, f, "ev-2", "항상 테스트를 먼저 쓴다")
	if got := enforcedRules(t, f); len(got) != 1 {
		t.Fatalf("another rule is not enforced: %v", got)
	}
}

// checkDeletedRuleNote expects one note of the deletion that names neither the rule nor its memory.
func checkDeletedRuleNote(t *testing.T, f *fixture, memoryID string) {
	t.Helper()
	jobs, err := f.svc.Repo.ListRecords(testCtx, scopeA, colJobs, 1000)
	if err != nil {
		t.Fatal(err)
	}
	notes := 0
	for _, j := range jobs {
		if !strings.HasPrefix(j.ID, "deleted-rule-") {
			continue
		}
		notes++
		if text := structuredText(j); strings.Contains(text, "린트") || strings.Contains(text, memoryID) {
			t.Fatalf("the note names the rule: %+v", j)
		}
	}
	if notes != 1 {
		t.Fatalf("%d notes", notes)
	}
}
