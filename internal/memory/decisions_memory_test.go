package memory

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// countedSoFar is every decision so far as "kind/code", sorted; a kind without a code is its name alone.
func countedSoFar(f *fixture) []string {
	out := []string{}
	for _, r := range f.repo.rows("audit_events") {
		if kind, ok := strings.CutPrefix(r.Kind, decisionKindPrefix); ok {
			if r.Audit.ReasonCode != "" {
				kind += "/" + r.Audit.ReasonCode
			}
			for range max(1, r.Audit.Count) {
				out = append(out, kind)
			}
		}
	}
	sort.Strings(out)
	return out
}

// requireCounted fails unless what was counted since before is exactly want.
func requireCounted(t *testing.T, f *fixture, before []string, want ...string) {
	t.Helper()
	got := countedSoFar(f)
	for _, k := range before {
		if i := slices.Index(got, k); i >= 0 {
			got = slices.Delete(got, i, i+1)
		}
	}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("counted %v, want %v", got, want)
	}
}

func fail(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The owner's question: deleted, edited, brought back, erased. Each act on a saved memory is one count, and a
// refused one none.
func TestEveryChangeOfASavedMemoryIsCountedOnce(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("the standup is at ten")
	later := time.Now().Add(48 * time.Hour)
	steps := []struct {
		name string
		do   func() (Record, error)
		want string
	}{
		{"tags", func() (Record, error) {
			return f.svc.SetMemoryTags(testCtx, f.human, m.ID, MemoryTagsInput{Scope: scopeA, ExpectedRevision: m.Revision, Add: []string{"team"}})
		}, "memory_edited/tags"},
		{"reach", func() (Record, error) {
			return f.svc.SetMemoryReach(testCtx, f.human, m.ID, MemoryReachInput{Scope: scopeA, ExpectedRevision: m.Revision, Reach: ReachProject, ReachProject: "owner/mine"})
		}, "memory_edited/reach"},
		{"end date", func() (Record, error) {
			return f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: m.Revision, ExpiresAt: &later})
		}, "memory_edited/expiry"},
		{"review date", func() (Record, error) {
			return f.svc.SetMemoryReviewDue(testCtx, f.human, m.ID, MemoryReviewDueInput{Scope: scopeA, ExpectedRevision: m.Revision, ReviewDueAt: &later})
		}, "memory_edited/review_due"},
		{"delete", func() (Record, error) {
			return f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"})
		}, "memory_deleted/wrong"},
		{"restore", func() (Record, error) {
			return f.svc.RestoreMemory(testCtx, f.human, m.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: m.Revision})
		}, "memory_restored"},
	}
	for _, s := range steps {
		before, stale := countedSoFar(f), m
		next, err := s.do()
		if err != nil {
			t.Fatal(s.name, err)
		}
		requireCounted(t, f, before, s.want)
		before = countedSoFar(f)
		if _, err = s.do(); err == nil { // the same request again: the revision moved on
			t.Fatal(s.name, "took a stale revision", stale.Revision)
		}
		requireCounted(t, f, before)
		m = next
	}
	before := countedSoFar(f)
	fail(t, f.svc.Delete(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision}))
	requireCounted(t, f, before, "memory_deleted/erased")

	// Erasing what was already deleted is its own act, not a second delete.
	gone := f.activeMemory("the retro is on Fridays")
	gone, err := f.svc.Transition(testCtx, f.human, colMemories, gone.ID, ChangeInput{Scope: scopeA, ExpectedRevision: gone.Revision, Status: "rejected"})
	fail(t, err)
	before = countedSoFar(f)
	fail(t, f.svc.Delete(testCtx, f.human, colMemories, gone.ID, ChangeInput{Scope: scopeA, ExpectedRevision: gone.Revision}))
	requireCounted(t, f, before, "memory_erased")
	for _, r := range f.repo.rows("audit_events") {
		if strings.HasPrefix(r.Kind, decisionKindPrefix) && (r.Text != "" || strings.Contains(structuredText(r.Audit), "retro") || strings.Contains(structuredText(r.Audit), "standup")) {
			t.Fatalf("a count carries the memory's words: %+v", r)
		}
	}
}

// A count belongs to its change: when the change does not happen, neither does the count.
func TestARolledBackChangeIsNotCounted(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("the standup is at ten")
	before := countedSoFar(f)
	f.repo.failAudit = true
	if _, err := f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected"}); err == nil {
		t.Fatal("deleted without its audit row")
	}
	f.repo.failAudit = false
	requireCounted(t, f, before)
	if f.get(f.human, colMemories, scopeA, m.ID).Status != statusActive {
		t.Fatal("the delete stayed")
	}
}

func TestSavesAreCountedByWhoDecided(t *testing.T) {
	f := newFixture(t)
	f.instantService()
	byHand := explicit("The meeting is on Tuesday at ten.")
	in := orderInput("by hand", byHand)
	in.Generator.Model = appGenerator
	before := countedSoFar(f)
	first := f.capture(f.human, in)[0]
	if first.Status != "accepted" {
		t.Fatalf("not saved: %+v", first)
	}
	requireCounted(t, f, before, "candidate_approve/by_hand")
	before = countedSoFar(f)
	f.capture(f.human, in) // the same event again, as a client does after a lost answer
	requireCounted(t, f, before)

	ordered := f.capture(f.agent, orderInput("ordered", explicit("The slides are due on Wednesday.")))[0]
	requireCounted(t, f, before, "candidate_approve/ordered")
	before = countedSoFar(f)
	_, err := f.svc.UndoActivation(testCtx, f.human, ordered.MemoryID, UndoActivationInput{Scope: scopeA})
	fail(t, err)
	requireCounted(t, f, before, "dreaming_undone/instant")

	// Without an order the space's own setting saves it: nobody decided.
	f.instantSpace(t)
	before = countedSoFar(f)
	if item := f.capture(f.agent, captureInput(scopeA, "said", explicit("I prefer dark mode in every editor")))[0]; item.Status != "accepted" {
		t.Fatalf("not saved: %+v", item)
	}
	requireCounted(t, f, before, "candidate_approve/automatic")

	// The usual way, in two steps and in one.
	before = countedSoFar(f)
	f.activeMemory("lunch is at noon")
	requireCounted(t, f, before, "candidate_approve")
	before = countedSoFar(f)
	c := f.candidate("lunch is at one")
	_, err = f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "reject", Reason: "not true"})
	fail(t, err)
	requireCounted(t, f, before, "candidate_reject")
	before = countedSoFar(f)
	c = f.candidate("lunch is at two")
	fail(t, f.svc.Delete(testCtx, f.human, "memory_candidates", c.ID, ChangeInput{Scope: scopeA, ExpectedRevision: c.Revision}))
	requireCounted(t, f, before, "candidate_reject/erased")
}

// 고치기 in the app sends the new text as the person's own correction and approves it in place of the old one.
func TestAPersonsCorrectionIsAnEditNotASave(t *testing.T) {
	f := newFixture(t)
	old := f.activeMemory("the standup is at ten")
	fix := explicit("the standup is at eleven")
	fix.Supersedes = &Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}
	in := captureInput(scopeA, "fix", fix)
	in.Event.Type, in.Generator.Model = "user_corrected_fact", appGenerator
	before := countedSoFar(f)
	item := f.capture(f.human, in)[0]
	c := f.get(f.human, "memory_candidates", scopeA, item.CandidateID)
	if c.ConflictID == "" {
		t.Fatalf("the correction is not held against the old memory: %+v", item)
	}
	old = f.get(f.human, colMemories, scopeA, old.ID)
	k := f.get(f.human, colMemoryRelations, scopeA, c.ConflictID)
	saved, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve", OperationID: "fix-1",
		Conflict: &CandidateReviewConflict{ID: k.ID, ExpectedRevision: k.Revision, Memory: Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}, Resolution: "replace_old", Reason: "chosen in the app"}})
	if err != nil || saved.Status != statusActive {
		t.Fatal(saved.Status, err)
	}
	requireCounted(t, f, before, "memory_edited/text")

	before = countedSoFar(f)
	_, err = f.svc.Supersede(testCtx, f.human, saved.ID, SupersedeInput{Scope: scopeA, ExpectedRevision: saved.Revision, Reason: "moved again", NewContent: "the standup is at noon", Sources: refs(f.source())})
	fail(t, err)
	requireCounted(t, f, before, "memory_edited/text")
}

// Answering a proposal is one decision, however many memories it changes.
func TestAProposalsAnswerIsCountedOnce(t *testing.T) {
	f, older, _, in := maintenanceFixture(t)
	p, err := f.svc.ProposeMaintenance(testCtx, f.human, in)
	fail(t, err)
	before := countedSoFar(f)
	_, err = f.svc.DecideMaintenance(testCtx, f.human, p.ID, MaintenanceDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "accept"})
	fail(t, err)
	requireCounted(t, f, before, "dreaming_accept/same_meaning")
	if f.get(f.human, colMemories, scopeA, older.ID).Status != "superseded" {
		t.Fatal("the proposal was not carried out")
	}
	f, _, _, in = maintenanceFixture(t)
	p, err = f.svc.ProposeMaintenance(testCtx, f.human, in)
	fail(t, err)
	before = countedSoFar(f)
	_, err = f.svc.DecideMaintenance(testCtx, f.human, p.ID, MaintenanceDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "forget_both", ReasonCode: "stale"})
	fail(t, err)
	requireCounted(t, f, before, "dreaming_forget_both/same_meaning")
}

// What a dream run does is told apart as automatic, and taking the run back is a person's decision.
func TestADreamsChangesAreCountedAsAutomatic(t *testing.T) {
	s := newDreamSeed(t, nil)
	f := s.f
	before := countedSoFar(f)
	item := s.run(t)
	got := countedSoFar(f)
	if len(got) == len(before) {
		t.Fatal("the run counted nothing", item.Run.Changes)
	}
	for _, k := range before {
		got = slices.Delete(got, slices.Index(got, k), slices.Index(got, k)+1)
	}
	for _, k := range got {
		if !strings.HasSuffix(k, "/"+countedAutomatic) {
			t.Errorf("a dream's change counts as a person's: %s", k)
		}
	}
	if !slices.Contains(got, "memory_expired/automatic") {
		t.Error("the memory whose end date passed is not counted", got)
	}
	out, err := f.svc.UndoDream(testCtx, f.human, item.ID, DreamUndoInput{Scope: scopeA})
	fail(t, err)
	if n := len(decisionsOf(f.repo, "dreaming_undone")); n == 0 || n != len(out.Undone) {
		t.Fatalf("%d undone, %d counted", len(out.Undone), n)
	}
}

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

// Without automatic saving the text a person typed waits, and the app approves it for them.
func TestAHandWrittenMemoryIsByHandAlsoWhenItWaited(t *testing.T) {
	t.Setenv("MEMORY_DREAM", "manual")
	f := newFixture(t)
	f.instantService()
	in := orderInput("by hand", explicit("The meeting is on Tuesday at ten."))
	in.Generator.Model = appGenerator
	item := f.capture(f.human, in)[0]
	c := f.get(f.human, "memory_candidates", scopeA, item.CandidateID)
	if c.Status != "candidate" {
		t.Fatalf("it did not wait: %+v", item)
	}
	before := countedSoFar(f)
	_, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"})
	fail(t, err)
	requireCounted(t, f, before, "candidate_approve/by_hand")

	// What an agent was told to remember, and then waited, is an approval like any other.
	item = f.capture(f.agent, orderInput("ordered", explicit("The slides are due on Wednesday.")))[0]
	c = f.get(f.human, "memory_candidates", scopeA, item.CandidateID)
	before = countedSoFar(f)
	_, err = f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"})
	fail(t, err)
	requireCounted(t, f, before, "candidate_approve")
}

// A new memory chosen over an older one it conflicts with is a save; only a correction (고치기) is an edit.
func TestANewMemoryChosenOverAnOldOneIsNotAnEdit(t *testing.T) {
	r := Record{CreatedByType: roleHuman, Generator: &Generator{Model: appGenerator}, Tags: []string{"event:explicit_remember", "basis:explicit_user"}}
	review := CandidateReviewInput{Action: "approve", Conflict: &CandidateReviewConflict{Resolution: "replace_old"}}
	person := Decision{Role: roleHuman}
	if kind, code := reviewDecision(r, review, person); kind != "candidate_approve" || code != countedByHand {
		t.Fatal(kind, code)
	}
	r.Tags = []string{"event:user_corrected_fact"}
	if kind, code := reviewDecision(r, review, person); kind != "memory_edited" || code != "text" {
		t.Fatal(kind, code)
	}
}

// movedMerge changes a merge's target after the checks and before the decision's transaction.
type movedMerge struct {
	*fakeRepo
	move func()
}

func (r *movedMerge) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	if move := r.move; move != nil {
		r.move = nil
		move()
	}
	return r.fakeRepo.Transaction(ctx, fn)
}

// A merge that cannot finish saves nothing: a memory without its merge_accept would be in no count.
func TestAMergeThatCannotFinishSavesNothing(t *testing.T) {
	f := newMergeFixture(t)
	out, err := f.svc.SubmitMergeVerdicts(testCtx, f.human, MergeSubmitInput{Scope: scopeA, PoolID: f.pool.ID, PoolRevision: f.pool.Revision, Generator: mergeGen,
		Verdicts: []MergeVerdict{{CandidateID: f.c1.ID, Action: "merge", TargetIDs: []string{f.korean.ID, f.tests.ID}, ReasonCode: "same_meaning"}}})
	fail(t, err)
	proposal, before := out.Items[0].Record.ID, countedSoFar(f.fixture)
	memories := len(f.repo.rows(colMemories))
	f.svc.Repo = &movedMerge{fakeRepo: f.repo, move: func() { f.patchRecord(colMemories, scopeA, f.tests.ID, func(r *Record) { r.Revision++ }) }}
	if _, err = f.svc.DecideMergeProposal(testCtx, f.human, proposal, MergeDecision{Scope: scopeA, ExpectedRevision: 1, Decision: "accept"}); !errors.Is(err, ErrConflict) {
		t.Fatal("merged into a changed memory", err)
	}
	f.svc.Repo = f.repo
	requireCounted(t, f.fixture, before)
	if c := f.get(f.human, "memory_candidates", scopeA, f.c1.ID); c.Status != "candidate" || len(f.repo.rows(colMemories)) != memories {
		t.Fatal("saved although the merge did not finish:", c.Status)
	}
	if first := f.get(f.human, colMemories, scopeA, f.korean.ID); first.Status != statusActive {
		t.Fatal("the first target was replaced:", first.Status)
	}
	if got, _ := f.repo.Get(testCtx, colMergeProposals, scopeA, proposal); got.Status != mergeStale {
		t.Fatal("the proposal still waits:", got.Status)
	}
}

// The day counting began does not depend on what a person happened to do first.
func TestDecisionSummarySaysSinceWhenItIsDetailed(t *testing.T) {
	f := newFixture(t)
	today := time.Now().UTC().Format(time.DateOnly)
	if sum, err := f.svc.DecisionSummary(testCtx, f.human, scopeA, "month", 7); err != nil || sum.FirstDay != "" || sum.DetailedSince != today {
		t.Fatalf("nothing counted yet: %+v %v", sum, err)
	}
	fail(t, f.repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		return recordDecision(ctx, tx, scopeA, "human-1", "candidate_approve", "c0", "", "")
	}))
	sum, err := f.svc.DecisionSummary(testCtx, f.human, scopeA, "month", decisionSummaryMax)
	if err != nil || len(sum.Rows) != 1 || sum.DetailedSince != today || sum.FirstDay != today {
		t.Fatalf("after one plain approval: %+v %v", sum, err)
	}
}
