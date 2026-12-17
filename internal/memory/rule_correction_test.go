package memory

import "testing"

// b1RuleAndCorrection approves the rule "항상 pnpm을 사용한다" (with its directive) and captures the user's
// correction, which the extractor returned as a decision (E2E round 3, B1).
func b1RuleAndCorrection(t *testing.T) (*fixture, Record, Record) {
	t.Helper()
	f := newFixture(t)
	rule := CaptureClaim{Subject: "package manager", Text: "항상 pnpm을 사용한다", Kind: "procedural", Basis: "explicit_user", Reason: "instruction", Rule: "always"}
	old := b1Approve(t, f, b1Candidate(t, f, "b1-rule", rule).ID)
	if dirs, e := f.svc.directives(testCtx, scopeA, "context"); e != nil || len(dirs) != 1 {
		t.Fatal("the rule has no directive", dirs, e)
	}
	fix := CaptureClaim{Subject: "package manager", Text: "pnpm 대신 이제부터 bun을 쓴다", Kind: "decision", Basis: "explicit_user", Reason: "correction"}
	c := b1Candidate(t, f, "b1-fix", fix)
	return f, old, c
}

func b1Candidate(t *testing.T, f *fixture, event string, claim CaptureClaim) Record {
	t.Helper()
	items := f.capture(f.human, captureInput(scopeA, event, claim))
	if len(items) != 1 || items[0].CandidateID == "" {
		t.Fatalf("want one candidate, got %+v", items)
	}
	return f.get(f.human, "memory_candidates", scopeA, items[0].CandidateID)
}

func b1Approve(t *testing.T, f *fixture, id string) Record {
	t.Helper()
	c := f.get(f.human, "memory_candidates", scopeA, id)
	m, e := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"})
	if e != nil {
		t.Fatal(e)
	}
	return m
}

// checkB1Rule: the correction is the rule now, and the next session is told the new rule, not the old one.
func checkB1Rule(t *testing.T, f *fixture, next Record) {
	t.Helper()
	if next.Kind != "procedural" || ruleOf(next) != "always" {
		t.Fatalf("the correction lost the rule: kind %q rule %q", next.Kind, ruleOf(next))
	}
	dirs, e := f.svc.directives(testCtx, scopeA, "context")
	if e != nil || len(dirs) != 1 || dirs[0].Text != next.Text {
		t.Fatal("the next session is not told the corrected rule", dirs, e)
	}
}

// Approving the correction with replace_old keeps it a rule.
func TestCorrectedRuleStaysARuleWhenItsReviewReplacesTheOld(t *testing.T) {
	f, old, c := b1RuleAndCorrection(t)
	marked, e := f.svc.Conflict(testCtx, f.human, ConflictInput{Scope: scopeA, Action: "mark", Reason: "changed rule", Hold: "second",
		Memories: []Ref{{Collection: colMemories, ID: old.ID, Revision: old.Revision}, {Collection: "memory_candidates", ID: c.ID, Revision: c.Revision}}})
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range marked.Memories {
		if r.ID == old.ID {
			old = r
		} else {
			c = r
		}
	}
	next, e := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve", OperationID: "b1-review",
		Conflict: &CandidateReviewConflict{ID: marked.Relation.ID, ExpectedRevision: marked.Relation.Revision, Memory: Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}, Resolution: "replace_old", Reason: "explicit correction"}})
	if e != nil {
		t.Fatal(e)
	}
	checkB1Rule(t, f, next)
}

// Resolving a conflict between two memories for the correction keeps it a rule and makes it the directive.
func TestCorrectedRuleStaysARuleWhenAConflictKeepsTheCorrection(t *testing.T) {
	f, old, c := b1RuleAndCorrection(t)
	next := b1Approve(t, f, c.ID)
	marked, e := f.svc.Conflict(testCtx, f.human, ConflictInput{Scope: scopeA, Action: "mark", Reason: "changed rule",
		Memories: []Ref{{Collection: colMemories, ID: old.ID, Revision: old.Revision}, {Collection: colMemories, ID: next.ID, Revision: next.Revision}}})
	if e != nil {
		t.Fatal(e)
	}
	out, e := f.svc.Conflict(testCtx, f.human, ConflictInput{Scope: scopeA, Memories: marked.Relation.Relations, Action: "resolve", Reason: "the newer rule",
		ConflictID: marked.Relation.ID, ExpectedRevision: marked.Relation.Revision, Resolution: "second_supersedes_first"})
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range out.Memories {
		if r.ID == next.ID {
			checkB1Rule(t, f, r)
			return
		}
	}
	t.Fatal("the correction is missing", out.Memories)
}

// A decision replacing a decision, or a fact replacing a lesson, keeps its own kind.
func TestKeepRuleOnlyCarriesARule(t *testing.T) {
	for _, c := range []struct{ old, next, want string }{{"decision", "decision", "decision"}, {"lesson", "semantic", "semantic"}, {"procedural", "user", "user"}, {"procedural", "semantic", "procedural"}} {
		old, next := Record{Kind: c.old}, Record{Kind: c.next}
		keepRule(&old, &next)
		if next.Kind != c.want || ruleOf(next) != "" {
			t.Errorf("%s over %s: %s %q", c.next, c.old, next.Kind, ruleOf(next))
		}
	}
}
