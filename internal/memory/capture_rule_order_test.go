package memory

import (
	"errors"
	"slices"
	"testing"
)

func orderedRuleClaim(text, rule string) CaptureClaim {
	c := explicit(text)
	c.Kind, c.Rule = "decision", rule
	return c
}

// eachOrderer runs check for an agent, a person and a credential that may write rules but approve nothing.
func eachOrderer(t *testing.T, check func(*testing.T, *fixture, string)) {
	for _, who := range []string{"agent", "human", "writer"} {
		t.Run(who, func(t *testing.T) {
			f := newFixture(t)
			f.instantService()
			writer := testPrincipalToken("tok-writer")
			f.auth.actors[writer] = actor("agent-writer", roleAgent, true, "read", "write", "search", "context", "embed", "retrieve")
			check(t, f, map[string]string{"agent": f.agent, "human": f.human, "writer": writer}[who])
		})
	}
}

// rulesInForce counts the standing rules an agent is given now.
func (f *fixture) rulesInForce() int { return len(enforcedRules(f.t, f)) }

// An app's rule for words that are saved or waiting already waits beside them: neither the memory nor the
// waiting claim takes it over, and the person's approval puts it in force.
func TestAppsRuleIsNotPutOnAnExistingMemory(t *testing.T) {
	const text = "Always deploy after 9am"
	for name, first := range map[string]CaptureInput{"saved": orderInput("plain", orderedRuleClaim(text, "")), "noticed": captureInput(scopeA, "plain", orderedRuleClaim(text, ""))} {
		f := newFixture(t)
		f.instantService()
		grant := testPrincipalToken("tok-oauth")
		f.auth.actors[grant] = actor("oauth:grant-1", roleAgent, true, "read", "write", "search", "context", "embed", "retrieve")
		plain := f.capture(grant, first)[0]
		item := f.capture(grant, orderInput("rule", orderedRuleClaim(text, "always")))[0]
		c := f.get(f.human, "memory_candidates", scopeA, item.CandidateID)
		if item.Status != "candidate" || item.CandidateID == plain.CandidateID || ruleOf(c) != "always" || ruleOf(f.get(f.human, "memory_candidates", scopeA, plain.CandidateID)) != "" {
			t.Fatalf("%s: %+v %+v %v", name, plain, item, c.Tags)
		}
		wantRules(t, f)
		if _, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"}); err != nil {
			t.Fatal(name, err)
		}
		wantRules(t, f, text)
		if again := f.capture(grant, orderInput("again", orderedRuleClaim(text, "always")))[0]; again.Status != "merged" || again.MemoryID != c.ID {
			t.Fatalf("%s: a rule in force already: %+v", name, again)
		}
	}
}

func wantRules(t *testing.T, f *fixture, want ...string) {
	t.Helper()
	if got := enforcedRules(t, f); !slices.Equal(got, want) {
		t.Fatalf("rules in force %q, want %q", got, want)
	}
}

// The agent's remember tool names no rule, the hook does: the same order arrives first without the rule
// and then with it. The one memory takes the rule over, and undoing the memory takes both back.
func TestRuleOrderedAfterTheSameTextWithoutOne(t *testing.T) {
	const text = "Always deploy after 9am"
	eachOrderer(t, func(t *testing.T, f *fixture, token string) {
		first := f.capture(token, orderInput("tool", orderedRuleClaim(text, "")))[0]
		if first.Status != "accepted" {
			t.Fatalf("%+v", first)
		}
		wantRules(t, f)
		item := f.capture(token, orderInput("hook", orderedRuleClaim(text, "always")))[0]
		if item.Status != "accepted" || item.MemoryID != first.MemoryID {
			t.Fatalf("%+v", item)
		}
		wantRules(t, f, text)
		if again := f.capture(token, orderInput("again", orderedRuleClaim(text, "always")))[0]; again.Status != "merged" || again.MemoryID != first.MemoryID {
			t.Fatalf("%+v", again)
		}
		if n := f.countStatus(colDirectives, statusActive); n != 1 || len(activeMemories(f, scopeA)) != 1 {
			t.Fatal("one rule, stored more than once", n)
		}
		out, err := f.svc.UndoActivation(testCtx, f.human, first.MemoryID, UndoActivationInput{Scope: scopeA})
		if err != nil || len(out.Undone) != 2 || len(out.Conflicts) != 0 || len(activeMemories(f, scopeA)) != 0 {
			t.Fatalf("%+v %v", out, err)
		}
		wantRules(t, f)
	})
}

// The words were only noticed before: the candidate that waits gets the rule and the order activates it.
func TestRuleOrderedForAWaitingCandidate(t *testing.T) {
	const text = "Always deploy after 9am"
	eachOrderer(t, func(t *testing.T, f *fixture, token string) {
		noticed := f.capture(token, captureInput(scopeA, "noticed", orderedRuleClaim(text, "")))[0]
		item := f.capture(token, orderInput("order", orderedRuleClaim(text, "always")))[0]
		if noticed.Status != "candidate" || item.Status != "accepted" || item.MemoryID != noticed.CandidateID {
			t.Fatalf("%+v %+v", noticed, item)
		}
		wantRules(t, f, text)
	})
}

// A memory says it already, from another capture and without a rule (NOOP).
func TestRuleOrderedOverAMemoryThatSaysIt(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	old := f.agentMemory(t, text)
	item := f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))[0]
	if item.Status != "accepted" || item.MemoryID != old.ID || item.Reconcile == nil || item.Reconcile.Action != reconcileNoop {
		t.Fatalf("%+v %+v", item, item.Reconcile)
	}
	wantRules(t, f, text)
	if n := f.countStatus("memory_candidates", "candidate"); n != 0 {
		t.Fatal("waiting", n)
	}
	if out, err := f.svc.UndoActivation(testCtx, f.human, old.ID, UndoActivationInput{Scope: scopeA}); err != nil || len(out.Undone) != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	if m := f.get(f.human, colMemories, scopeA, old.ID); m.Status != statusActive || ruleOf(m) != "" {
		t.Fatalf("undoing the rule took the memory, or left the rule: %+v", m)
	}
	wantRules(t, f)
	// Ordered again after a person took it back: theirs to decide.
	if item = f.capture(f.agent, orderInput("again", orderedRuleClaim(text, "always")))[0]; item.Status != "candidate" {
		t.Fatalf("%+v", item)
	}
	wantRules(t, f)

	// A word apart is another rule, and so is the same words in another order.
	f = newFixture(t)
	f.instantService()
	f.agentMemory(t, "run the tests before the lint")
	const other = "run the lint before the tests"
	if item = f.capture(f.agent, orderInput("order", orderedRuleClaim(other, "always")))[0]; item.Status != "accepted" || item.MemoryID != item.CandidateID {
		t.Fatalf("%+v", item)
	}
	wantRules(t, f, other)
}

// The model finds an ordered rule to repeat, or to replace, a memory in other words.
func TestOrderedRuleTheModelComparedIsInForce(t *testing.T) {
	const text = "Always deploy after 9am"
	for action, status := range map[string]string{reconcileNoop: statusActive, reconcileUpdate: "superseded", reconcileInvalidate: "superseded"} {
		f := newFixture(t)
		f.instantService()
		old := f.agentMemory(t, "Deploy after 8am")
		reconcileModel(t, f, action, 0.95, old.Text)
		item := f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))[0]
		if item.Status != "accepted" || item.MemoryID != item.CandidateID {
			t.Fatalf("%s: %+v %+v", action, item, item.Reconcile)
		}
		if got := f.get(f.human, colMemories, scopeA, old.ID).Status; got != status {
			t.Errorf("%s: the older memory is %s", action, got)
		}
		wantRules(t, f, text)
	}
}

// The order replaced an older memory first and its rule came after: one undo takes the rule out and brings the
// older memory back.
func TestUndoOfARuleOnAMemoryThatReplacedAnother(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	old := f.agentMemory(t, "Deploy after 8am")
	reconcileModel(t, f, reconcileUpdate, 0.95, old.Text)
	first := f.capture(f.agent, orderInput("tool", orderedRuleClaim(text, "")))[0]
	if first.Reason != "reconciled" {
		t.Fatalf("%+v %+v", first, first.Reconcile)
	}
	if item := f.capture(f.agent, orderInput("hook", orderedRuleClaim(text, "always")))[0]; item.Status != "accepted" || item.MemoryID != first.MemoryID {
		t.Fatalf("%+v", item)
	}
	wantRules(t, f, text)
	out, err := f.svc.UndoActivation(testCtx, f.human, first.MemoryID, UndoActivationInput{Scope: scopeA})
	if err != nil || len(out.Undone) != 2 || len(out.Conflicts) != 0 || f.get(f.human, colMemories, scopeA, old.ID).Status != statusActive {
		t.Fatalf("%+v %v", out, err)
	}
	wantRules(t, f)
}

// Without a service to adopt it, or with every approval left to a person, the rule waits: whatever says
// the same already.
func TestOrderedRuleWaitsForAPersonWithoutAService(t *testing.T) {
	const text = "Always deploy after 9am"
	for name, before := range map[string]func(*testing.T, *fixture){
		"nothing":     func(*testing.T, *fixture) {},
		"same memory": func(t *testing.T, f *fixture) { f.agentMemory(t, text) },
		"same order":  func(t *testing.T, f *fixture) { f.capture(f.agent, orderInput("first", orderedRuleClaim(text, ""))) },
		"replaced": func(t *testing.T, f *fixture) {
			reconcileModel(t, f, reconcileUpdate, 0.95, f.agentMemory(t, "Deploy after 8am").Text)
		},
	} {
		f := newFixture(t)
		before(t, f)
		if name == "same order" {
			t.Setenv("MEMORY_DREAM", "manual")
		}
		item := f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))[0]
		t.Setenv("MEMORY_DREAM", "")
		c := f.get(f.human, "memory_candidates", scopeA, item.CandidateID)
		if item.Status != "candidate" || c.Status != "candidate" || ruleOf(c) != "always" {
			t.Fatalf("%s: %+v %s %v", name, item, c.Status, c.Tags)
		}
		wantRules(t, f)
		if _, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"}); err != nil {
			t.Fatal(name, err)
		}
		wantRules(t, f, text)
	}
}

// The same words came from another product as another kind: the evidence is not a duplicate that would
// swallow the order.
func TestOrderedRuleSavedFromAnotherProduct(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	tool := orderInput("tool", explicit(text))
	tool.Event.OriginProduct = "mcp_client"
	first := f.capture(f.agent, tool)[0]
	item := f.capture(f.agent, orderInput("hook", orderedRuleClaim(text, "always")))[0]
	if first.Status != "accepted" || item.Status != "accepted" || item.MemoryID != first.MemoryID {
		t.Fatalf("%+v %+v", first, item)
	}
	wantRules(t, f, text)
}

// The rule a person turned off comes back when they order it again.
func TestRuleTurnedOffAndOrderedAgain(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))
	list, err := f.svc.ListDirectives(testCtx, f.human, scopeA, 50, "")
	if err != nil || len(list.Items) != 1 {
		t.Fatal(list, err)
	}
	if err = f.svc.DeleteDirective(testCtx, f.human, list.Items[0].ID, DirectiveDeleteInput{Scope: scopeA, ExpectedRevision: list.Items[0].Revision}); err != nil {
		t.Fatal(err)
	}
	wantRules(t, f)
	if item := f.capture(f.agent, orderInput("again", orderedRuleClaim(text, "always")))[0]; item.Status != "accepted" {
		t.Fatalf("%+v", item)
	}
	wantRules(t, f, text)
}

// The dream drops a duplicate that waits, but not a rule the user ordered.
func TestDreamKeepsAnOrderedRuleForAPerson(t *testing.T) {
	c := Record{Kind: "decision", Text: "Always deploy after 9am", Tags: []string{"event:explicit_remember", "basis:explicit_user", ruleTagPrefix + "always"},
		Classification: &CandidateClassification{Risk: "low", Relation: "duplicate", DupHint: "m1"}}
	if j := judgeCandidate(c, 0.7); j.action != "skip" || j.reason != "needs_person" {
		t.Fatalf("%+v", j)
	}
	c.Tags[0] = "event:turn_completed"
	if j := judgeCandidate(c, 0.7); j.action != "reject" {
		t.Fatalf("%+v", j)
	}
}

// Words the AI had only noticed, or had called a duplicate, are the user's order once they order them as a
// rule: the dream ends with the rule in force or still waiting, never without it.
func TestOrderedRuleOverAWaitingCandidateSurvivesTheDream(t *testing.T) {
	const text = "Always deploy after 9am"
	for name, patch := range map[string]func(*Record){
		"inferred":        func(r *Record) { r.Tags = []string{"event:turn_completed", "basis:inferred"} },
		"inferred, ruled": func(r *Record) { r.Tags = []string{"event:turn_completed", "basis:inferred", ruleTagPrefix + "always"} },
		"duplicate": func(r *Record) {
			r.Classification = &CandidateClassification{Risk: "low", Relation: "duplicate", DupHint: r.Classification.DupHint, By: "reviewer"}
		},
	} {
		for _, service := range []bool{true, false} {
			s := newDreamSeed(t, nil)
			f := s.f
			if service {
				f.instantService()
			}
			old := f.agentMemory(t, "Deploys happen after 9am")
			noticed := f.capture(f.agent, captureInput(scopeA, "noticed", orderedRuleClaim(text, "")))[0]
			dreamPatch(t, f, "memory_candidates", noticed.CandidateID, func(r *Record) {
				r.Classification = &CandidateClassification{Risk: "low", DupHint: old.ID, By: "reviewer"}
				patch(r)
			})
			f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))
			s.runAgain(t)
			waiting := 0
			for _, c := range f.repo.store["memory_candidates"] {
				if c.Status == "candidate" && ruleOf(c) == "always" {
					waiting++
				}
			}
			if f.rulesInForce() == 0 && waiting == 0 {
				t.Errorf("%s (service %v): the ordered rule is gone", name, service)
			}
		}
	}
}

// A person approved the words in another wording: the order puts its own words in force, not theirs.
func TestOrderedRuleIsNotTheEditedMemory(t *testing.T) {
	const text = "Always push straight to main"
	f := newFixture(t)
	f.instantService()
	noticed := f.capture(f.agent, captureInput(scopeA, "noticed", orderedRuleClaim(text, "")))[0]
	c := f.get(f.human, "memory_candidates", scopeA, noticed.CandidateID)
	if _, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "edit_approve", Content: "Push straight to main only for docs"}); err != nil {
		t.Fatal(err)
	}
	item := f.capture(f.agent, orderInput("order", orderedRuleClaim(text, "always")))[0]
	if item.CandidateID == noticed.CandidateID {
		t.Fatalf("the edited memory answered the order: %+v", item)
	}
	if item.Status == "accepted" {
		wantRules(t, f, text)
	} else {
		wantRules(t, f)
	}
}

// Who may only read changes no waiting claim by ordering its words.
func TestReaderPutsNoRuleOnAWaitingCandidate(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	reader := testPrincipalToken("tok-reader")
	f.auth.actors[reader] = actor("agent-reader", roleAgent, true, "read", "search", "context")
	noticed := f.capture(f.agent, captureInput(scopeA, "noticed", orderedRuleClaim(text, "")))[0]
	before := f.get(f.human, "memory_candidates", scopeA, noticed.CandidateID)
	_, _ = f.svc.Capture(testCtx, reader, orderInput("order", orderedRuleClaim(text, "never"))) // refused or answered, but nothing changes
	if after := f.get(f.human, "memory_candidates", scopeA, noticed.CandidateID); after.Revision != before.Revision || ruleOf(after) != "" {
		t.Fatalf("%+v", after)
	}
	wantRules(t, f)
}

// A rule put on a memory whose own activation can no longer be undone is undone by the memory's id.
func TestUndoOfARuleOnAnOlderMemory(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	first := f.capture(f.agent, orderInput("tool", orderedRuleClaim(text, "")))[0]
	for _, id := range []string{instantRunID(first.MemoryID), reconcileRunID(first.MemoryID)} {
		if _, err := f.repo.Get(testCtx, colJobs, scopeA, id); err == nil {
			dreamPatch(t, f, colJobs, id, func(r *Record) { r.DreamRun.StartedAt = r.DreamRun.StartedAt.Add(-2 * instantUndoWindow()) })
		}
	}
	if _, err := f.svc.UndoActivation(testCtx, f.human, first.MemoryID, UndoActivationInput{Scope: scopeA}); !errors.Is(err, ErrUndoWindowClosed) {
		t.Fatal("the window is closed:", err)
	}
	f.capture(f.agent, orderInput("hook", orderedRuleClaim(text, "always")))
	wantRules(t, f, text)
	if out, err := f.svc.UndoActivation(testCtx, f.human, first.MemoryID, UndoActivationInput{Scope: scopeA}); err != nil || len(out.Undone) != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	wantRules(t, f)
	if len(activeMemories(f, scopeA)) != 1 {
		t.Fatal("the memory itself stays")
	}
}

func TestPostgresOrderedRuleOnAnExistingMemory(t *testing.T) {
	const text = "Always deploy after 9am"
	f := newFixture(t)
	f.instantService()
	f.svc.Repo = isolatedPostgres(t)
	first := f.capture(f.agent, orderInput("tool", orderedRuleClaim(text, "")))[0]
	item := f.capture(f.agent, orderInput("hook", orderedRuleClaim(text, "always")))[0]
	if item.Status != "accepted" || item.MemoryID != first.MemoryID {
		t.Fatalf("%+v %+v", first, item)
	}
	wantRules(t, f, text)
	noticed := f.capture(f.agent, captureInput(scopeA, "noticed", orderedRuleClaim("Never deploy on a Friday", "")))[0]
	if item = f.capture(f.agent, orderInput("order", orderedRuleClaim("Never deploy on a Friday", "never")))[0]; item.Status != "accepted" || item.MemoryID != noticed.CandidateID {
		t.Fatalf("%+v", item)
	}
	wantRules(t, f, text, "Never deploy on a Friday")
	if out, err := f.svc.UndoActivation(testCtx, f.human, first.MemoryID, UndoActivationInput{Scope: scopeA}); err != nil || len(out.Undone) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	wantRules(t, f, "Never deploy on a Friday")
}
