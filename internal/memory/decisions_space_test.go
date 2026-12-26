//go:build linux || windows

package memory

import "testing"

// A cleared space is one row in the audit log that carries the number; every memory counts.
func TestClearingASpaceCountsEachMemory(t *testing.T) {
	f := newFixture(t)
	seedSpace(f, scopeA)
	_, err := f.svc.ClearSpaceMemories(testCtx, f.human, scopeA, "proj-a", "")
	fail(t, err)
	requireCounted(t, f, nil, "memory_deleted/cleared", "memory_deleted/cleared")
	if rows := decisionsOf(f.repo, "memory_deleted"); len(rows) != 1 || rows[0].Audit.Count != 2 {
		t.Fatalf("want one row that counts 2: %+v", rows)
	}
	sum, err := f.svc.DecisionSummary(testCtx, f.human, scopeA, "day", 1)
	if err != nil || len(sum.Rows) != 1 || sum.Rows[0].Count != 2 {
		t.Fatalf("summary %+v %v", sum, err)
	}
	_, err = f.svc.ClearSpaceMemories(testCtx, f.human, scopeA, "proj-a", "") // nothing left to delete
	fail(t, err)
	if rows := decisionsOf(f.repo, "memory_deleted"); len(rows) != 1 {
		t.Fatalf("an empty space was counted: %+v", rows)
	}
}

// Clearing because a proposal asked for it is that proposal's answer, and nothing else.
func TestAnAcceptedClearIsCountedAsTheProposalOnly(t *testing.T) {
	f := newFixture(t)
	seedSpace(f, scopeA)
	p, err := f.svc.ProposeMaintenance(testCtx, f.agent, changeInput(ChangeRequest{Action: "memories_clear"}))
	fail(t, err)
	before := countedSoFar(f)
	done, err := f.svc.DecideMaintenance(testCtx, f.human, p.ID, MaintenanceDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "accept", Confirm: "proj-a"})
	if err != nil || done.Status != "accepted" || spaceRows(f, scopeA)[colMemories] != 0 {
		t.Fatalf("not carried out: %+v %v", done, err)
	}
	requireCounted(t, f, before, "dreaming_accept/memories_clear")
}

// The clear and the proposal's answer stand or fall together.
func TestAClearWhoseProposalCannotCloseClearsNothing(t *testing.T) {
	f := newFixture(t)
	seedSpace(f, scopeA)
	p, err := f.svc.ProposeMaintenance(testCtx, f.agent, changeInput(ChangeRequest{Action: "memories_clear"}))
	fail(t, err)
	before := countedSoFar(f)
	f.repo.failAudit = true
	if _, err = f.svc.DecideMaintenance(testCtx, f.human, p.ID, MaintenanceDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "accept", Confirm: "proj-a"}); err == nil {
		t.Fatal("accepted without its audit row")
	}
	f.repo.failAudit = false
	requireCounted(t, f, before)
	if n := spaceRows(f, scopeA)[colMemories]; n != 2 {
		t.Fatal("memories left:", n)
	}
}
