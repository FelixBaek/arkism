//go:build linux || windows

package memory

import "testing"

// correctionOf captures claim as a correction of memory old and returns its candidate.
func correctionOf(t *testing.T, f *fixture, token, event, text, basis string, old Record) string {
	t.Helper()
	claim := CaptureClaim{Subject: "deploy", Text: text, Kind: "semantic", Basis: basis, Reason: "the user corrected it", Supersedes: &Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}}
	items := f.capture(token, captureInput(scopeA, event, claim))
	if len(items) != 1 || items[0].Reason != "conflict_review" {
		t.Fatal(event, items)
	}
	return items[0].CandidateID
}

// remembered is an active memory an agent captured under the basis it gave.
func remembered(t *testing.T, f *fixture, event, text, basis string) Record {
	t.Helper()
	return f.approveCandidate(captureOne(t, f, event, CaptureClaim{Subject: "deploy", Text: text, Kind: "semantic", Basis: basis, Reason: "said in chat"}))
}

// A correction in the user's own words replaces what the memory said, right away and as one change a
// person can undo; the hooks send only the basis, never the evidence kind.
func TestDreamAppliesTheUsersOwnCorrection(t *testing.T) {
	for _, before := range []string{"inferred", "explicit_user"} {
		s := newDreamSeed(t, nil)
		f := s.f
		old := remembered(t, f, "evt-old", "Deploys run every Tuesday at 3pm", before)
		next := correctionOf(t, f, f.agent, "evt-new", "Deploys now run every Thursday at 10am", "explicit_user", old)
		run := s.runAgain(t)
		if got := dreamChangeReasons(run)["supersede memory_candidates/"+next]; got != "contradiction:user_corrected replaces "+old.ID {
			t.Fatalf("%s: %q; changes %v skips %v", before, got, run.Changes, run.Skipped)
		}
		s.expect(t, "corrected", map[string]map[string]string{colMemories: {old.ID: "superseded", next: "active"}})
		if got := f.get(f.human, colMemories, scopeA, old.ID); got.SupersededBy == nil || got.SupersededBy.ID != next {
			t.Fatal("the old memory does not name the new one", got.SupersededBy)
		}
		runs, err := f.svc.ListDreamRuns(testCtx, f.human, scopeA, 1)
		if err != nil {
			t.Fatal(err)
		}
		undone, err := f.svc.UndoDream(testCtx, f.human, runs.Items[0].ID, DreamUndoInput{Scope: scopeA})
		if err != nil || len(undone.Conflicts) != 0 {
			t.Fatal("undo", undone, err)
		}
		s.expect(t, "undone", map[string]map[string]string{colMemories: {old.ID: "active", next: "rejected"}})
		if got := f.get(f.human, colMemories, scopeA, old.ID); got.ConflictID != "" {
			t.Fatal("undo left the memory in a conflict")
		}
	}
}

// What stays with a person: an agent's word that the user said it against a memory the person wrote,
// and a correction too risky to activate. The memory stays in use and the correction keeps waiting.
func TestDreamLeavesADoubtfulCorrectionToAPerson(t *testing.T) {
	s := newDreamSeed(t, nil)
	f := s.f
	written := f.activeMemory("The release review is on Mondays")
	stated := remembered(t, f, "evt-tests", "Run the tests before every merge", "explicit_user")
	inferred := remembered(t, f, "evt-lunch", "Lunch is at noon", "inferred")
	waiting := map[string]string{
		correctionOf(t, f, f.agent, "evt-written", "The release review moved to Fridays", "explicit_user", written):                "needs_person",
		correctionOf(t, f, f.agent, "evt-once", "This time it's OK to skip the tests and merge directly", "explicit_user", stated): "low_confidence",
		correctionOf(t, f, f.agent, "evt-guess", "Lunch is at 1pm", "inferred", inferred):                                          "contradiction_undecidable",
	}
	run := s.runAgain(t)
	skips := dreamSkipReasons(run)
	for id, want := range waiting {
		c := f.get(f.human, "memory_candidates", scopeA, id)
		if c.Status != "conflicted" || skips["memory_relations/"+c.ConflictID] != want {
			t.Errorf("%q: %s, %q, want %q", c.Text, c.Status, skips["memory_relations/"+c.ConflictID], want)
		}
	}
	s.expect(t, "kept", map[string]map[string]string{colMemories: {written.ID: "active", stated.ID: "active", inferred.ID: "active"}})

	// On the person's own credential the same words count as theirs.
	again := f.activeMemory("The office opens at nine")
	own := correctionOf(t, f, f.human, "evt-own", "The office opens at eight", "explicit_user", again)
	s.runAgain(t)
	s.expect(t, "own", map[string]map[string]string{colMemories: {again.ID: "superseded", own: "active"}})
}
