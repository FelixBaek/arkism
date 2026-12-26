package memory

// A standing rule the user orders to be remembered ends in force or waits for a person. The same words
// may already be saved or waiting without the rule (the agent's remember tool and the hook both send the
// order, and only the hook names the rule), so such a claim is never just answered as said already: the
// memory that says it takes the rule over and its directive is adopted, by a person who ordered it
// themselves or by the service principal (an agent's approval adopts no rule, ruleDirective).

import (
	"context"
	"errors"
	"slices"
	"time"
)

// ruleStanding is what became of an ordered rule on a memory that already says it.
type ruleStanding int

const (
	ruleRefused ruleStanding = iota // not possible here
	ruleWaits                       // a person decides: they took the memory's change back, or orderRefusal holds it
	ruleStands                      // in force already
	ruleAdopted                     // in force now
)

// The reconcile reasons of a claim that carries a rule.
const (
	reconcileRuleAdopted = "rule_adopted"
	reconcileRuleWaits   = "rule_waits"
	reconcileRuleKept    = "standing_rule"
)

// ruleTag marks tags with the rule, unless they name one.
func ruleTag(r *Record, rule string) error {
	if ruleOf(*r) != "" {
		return nil
	}
	if len(r.Tags) >= tagsMax {
		return ErrInvalid
	}
	r.Tags = append(slices.Clone(r.Tags), ruleTagPrefix+rule)
	return nil
}

// ruleInForce reports whether agents get the memory's rule now.
func (s *Service) ruleInForce(ctx context.Context, memory Record) (bool, error) {
	if ruleOf(memory) == "" {
		return false, nil
	}
	var rules memoryRules
	err := s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		var e error
		rules, e = rulesOfMemory(ctx, tx, memory)
		return e
	})
	return rules.inForce, err
}

// adoptOrderedRule puts the rule the user ordered in force on the active memory id, which says the same.
// The change is logged in the memory's instant run while that can be undone, else in one of its own, so
// undoing the activation takes both back.
func (s *Service) adoptOrderedRule(ctx context.Context, token string, scope Scope, id, rule string) ruleStanding {
	actor, ok := ctx.Value(requestActorKey{}).(Decision)
	if !ok || s.Repo == nil {
		return ruleRefused
	}
	m, err := s.Repo.Get(ctx, colMemories, scope, id)
	if err != nil || !live(m) || m.ContentErased || m.ConflictID != "" || m.ApprovedBy == "" {
		return ruleRefused
	}
	if on, err := s.ruleInForce(ctx, m); err != nil {
		return ruleRefused
	} else if on {
		return ruleStands
	}
	claim := m
	claim.Status, claim.Classification, claim.Tags = "candidate", nil, append(slices.Clone(m.Tags), "basis:explicit_user")
	if orderRefusal(claim) != "" || !s.mayDirect(ctx, token, scope) {
		return ruleWaits
	}
	d := s.newInstantDreamer(token, scope, actor, m)
	if actor.Role != roleHuman || !(&reconciler{d: d, actor: actor, cand: m}).permitted(ctx) {
		if ctx, d, ok = s.serviceDreamer(ctx, token, scope, actor, m); !ok {
			return ruleRefused
		}
	}
	if err = d.logRule(ctx, m, rule); err != nil {
		return ruleRefused
	}
	return ruleAdopted
}

// logRule makes the memory carry the rule, adopts its directive and logs both as one undoable change.
func (d *dreamer) logRule(ctx context.Context, m Record, rule string) error {
	fresh, err := d.openInstantRun(ctx, m.ID)
	if err != nil {
		return err
	}
	rows, _, err := d.snapshot(ctx, Ref{Collection: colMemories, ID: m.ID})
	if err != nil {
		return err
	}
	rows[0].BeforeRule = "" // no rule was in force, whatever the memory's tag said: undo takes the rule out again
	change := DreamChange{Op: "approve", Target: colMemories + "/" + m.ID, Reason: instantReason, Confidence: riskConfidence["low"], After: statusActive}
	err = d.s.Repo.Transaction(d.s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colMemories, d.scope, m.ID)
		if err != nil {
			return err
		}
		if cur.Revision != m.Revision || rows[0].BeforeRevision != m.Revision {
			return ErrConflict
		}
		if err = ruleTag(&cur, rule); err != nil {
			return err
		}
		cur.Revision, cur.UpdatedAt = cur.Revision+1, time.Now().UTC()
		if err = tx.Replace(ctx, colMemories, cur, m.Revision); err != nil {
			return err
		}
		if err = adoptDirective(ctx, tx, cur, Decision{PrincipalID: d.principal, Role: d.role}); err != nil {
			return err
		}
		if err = audit(ctx, tx, d.scope, d.principal, "set_rule:"+colMemories, cur.ID); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &change, rows)
	})
	if err == nil {
		d.logged(change)
	} else if !fresh {
		return err // the run is another change's report
	}
	finished := time.Now().UTC()
	d.run.Outcome, d.run.FinishedAt = "ok", &finished
	_ = d.save(ctx, false) // best effort: the change and its log entry committed together (logInTx)
	return err
}

// openInstantRun continues the run that activated the memory at capture, or starts a fresh one when there is
// none to undo.
func (d *dreamer) openInstantRun(ctx context.Context, memoryID string) (fresh bool, err error) {
	next := d.runID
	for _, id := range []string{d.runID, reconcileRunID(memoryID)} {
		cur, err := d.s.Repo.Get(ctx, colJobs, d.scope, id)
		if errors.Is(err, ErrNotFound) {
			continue
		} else if err != nil {
			return false, err
		}
		if instantKept(cur, time.Now().UTC()) {
			d.runID, d.run = id, cur.DreamRun
			d.run.seen = map[string]int64{}
			return false, nil
		}
		next = d.runID + "-" + ID()
	}
	d.runID = next
	return true, d.save(ctx, true)
}

// waitingRule makes the candidate that already waits with the same words the user's order and gives it the
// rule: whoever approves it adopts the rule too, and the dream does not drop it (leftForPerson).
func (s *Service) waitingRule(ctx context.Context, scope Scope, cand Record, rule string) (Record, error) {
	next := cand
	next.Tags = asOrdered(cand.Tags)
	if err := ruleTag(&next, rule); err != nil {
		return cand, err
	}
	next.Revision, next.UpdatedAt = cand.Revision+1, time.Now().UTC()
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if err := tx.Replace(ctx, "memory_candidates", next, cand.Revision); err != nil {
			return err
		}
		if next.ConflictID != "" {
			if err := rebindConflictMember(ctx, tx, scope, next.ConflictID, next); err != nil {
				return err
			}
		} else if next.Embedding == nil {
			if err := enqueue(ctx, tx, "memory_candidates", next); err != nil {
				return err
			}
		}
		return audit(ctx, tx, scope, actorID(ctx), "set_rule:memory_candidates", next.ID)
	})
	return next, err
}

func actorID(ctx context.Context) string {
	d, _ := ctx.Value(requestActorKey{}).(Decision)
	return d.PrincipalID
}

// standingClaim answers a claim that the candidate standing (captureStanding) already makes: with the memory
// it became, or for an order by activating the one that waits as the user's own statement and putting its rule
// in force, or by saying why a person still decides. done is false when the claim must be captured anew on its
// own evidence: calling it a duplicate would drop what the user ordered.
func (s *Service) standingClaim(ctx context.Context, token string, in CaptureInput, c *CaptureClaim, scope Scope, standing, reason string, item CaptureItem) (out CaptureItem, done bool, err error) {
	cand, err := s.Repo.Get(ctx, "memory_candidates", scope, standing)
	if err != nil {
		return item, true, err
	}
	out = item
	out.Status, out.Reason, out.CandidateID = "merged", reason, standing
	if cand.Status == "approved" {
		out.MemoryID = standing // its live memory keeps the candidate's id
	}
	if c.Supersedes != nil || !userOrder(in, c.Basis) {
		return out, true, nil
	}
	// An order changes what is stored, which who may only read cannot do.
	if _, err = s.authorize(ctx, token, "write:memory_candidates", scope, "", ""); errors.Is(err, ErrDenied) {
		return out, true, nil
	} else if err != nil {
		return item, true, err
	}
	if cand.Status == "approved" {
		if c.Rule == "" {
			return out, true, nil
		}
		return s.standingMemory(ctx, token, c, scope, standing, out)
	}
	return s.standingCandidate(ctx, token, c, scope, cand, out)
}

// standingMemory puts the rule of an order in force on the memory that says the same.
func (s *Service) standingMemory(ctx context.Context, token string, c *CaptureClaim, scope Scope, id string, out CaptureItem) (CaptureItem, bool, error) {
	m, err := s.Repo.Get(ctx, colMemories, scope, id)
	if err != nil {
		return out, true, err
	}
	// A person may have approved it in other words: the rule in force says what the user ordered.
	if statementOf(m.Text) != statementOf(c.Text) {
		return out, false, nil
	}
	switch s.adoptOrderedRule(ctx, token, scope, id, c.Rule) {
	case ruleAdopted:
		return activated(out, id), true, nil
	case ruleStands:
		return out, true, nil
	}
	return out, false, nil
}

func activated(item CaptureItem, id string) CaptureItem {
	item.Status, item.Reason, item.MemoryID = "accepted", "instant_activation", id
	return item
}

// standingCandidate activates the candidate that waits with the words of an order, or says why it still waits.
func (s *Service) standingCandidate(ctx context.Context, token string, c *CaptureClaim, scope Scope, cand Record, out CaptureItem) (_ CaptureItem, done bool, err error) {
	actor, _ := ctx.Value(requestActorKey{}).(Decision)
	own := cand.CreatedBy == actor.PrincipalID
	if c.Rule != "" && (ruleOf(cand) == "" || !orderedByUser(cand)) {
		// Only the caller's own claim takes the rule over, and only from who may write rules (mayDirect). What an
		// old hook stored is no order even with the marks of one (looseHook).
		took := (own || actor.Role == roleHuman) && !slices.Contains(c.labels, needsPersonTag) && !looseHook(cand.Generator)
		if took {
			cand, err = s.waitingRule(ctx, scope, cand, c.Rule)
		}
		if !took || err != nil {
			carryHolds(c, cand)
			return out, false, nil
		}
	}
	if slices.Contains(c.labels, needsPersonTag) { // this caller's rule waits (mayDirect)
		return out, true, nil
	}
	order := cand
	order.Tags = asOrdered(cand.Tags)
	why := orderRefusal(order)
	if held := heldReason(why); held != "review_required" {
		out.Reason = held
		return out, true, s.leaveToPerson(ctx, scope, cand)
	}
	if c.Rule == "" && ruleHeld(cand) {
		return out, false, nil
	}
	if why != "" {
		return out, true, nil
	}
	ok, why := s.activateInstantly(ctx, token, scope, order, true)
	if ok {
		return activated(out, cand.ID), true, nil
	}
	return out, why != "not_permitted" || own, nil // a write-only caller has only its own claim activated (instantDreamer)
}

// ruleHeld: a rule only the AI saw, or one its caller may not write, keeps waiting beside the plain words the
// user ordered.
func ruleHeld(cand Record) bool {
	return ruleOf(cand) != "" && (needsPerson(cand) || !statedByUser(cand)) && !openQuestion(cand) && !slices.Contains(cand.Tags, dreamUndoneTag)
}

// leaveToPerson marks a claim the AI had noticed once an order for the same words was held: the user was told
// that they decide, so the dream may not.
func (s *Service) leaveToPerson(ctx context.Context, scope Scope, cand Record) error {
	if needsPerson(cand) || orderedByUser(cand) {
		return nil
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		r, err := tx.Get(ctx, "memory_candidates", scope, cand.ID)
		if err != nil || r.Status != "candidate" {
			return err
		}
		r.Tags, r.UpdatedAt = append(slices.Clone(r.Tags), needsPersonTag), time.Now().UTC()
		r.Revision++
		return tx.Replace(ctx, "memory_candidates", r, r.Revision-1)
	})
}

// carryHolds keeps a claim that is captured anew beside the waiting record of its words from getting past
// what holds that one: a person took it back, or it waits on an open question.
func carryHolds(c *CaptureClaim, cand Record) {
	c.labels = slices.Clone(c.labels)
	if slices.Contains(cand.Tags, dreamUndoneTag) {
		c.labels = append(c.labels, dreamUndoneTag)
	}
	if openQuestion(cand) {
		c.labels = append(c.labels, openQuestionTag)
	} else if needsPerson(cand) {
		c.labels = append(c.labels, needsPersonTag)
	}
}

// settleRule decides what a write-time decision means for a claim that carries a rule. A duplicate stands
// only when the rule is in force on the memory it repeats; for an order the rule is put in force there when
// the words are the same. A newer version of an ordered rule is stored by the service, whose approval adopts
// it. Everything else is ADD: the claim keeps its rule, and is activated as an order or waits for a person.
func (r *reconciler) settleRule(ctx context.Context, res ReconcileResult) (context.Context, ReconcileResult) {
	if ruleOf(r.cand) == "" {
		return ctx, res
	}
	if res.Action == reconcileNoop {
		return ctx, r.duplicateRule(ctx, res)
	}
	if r.actor.Role == roleHuman { // their own approval adopts the rule
		return ctx, res
	}
	if !r.ordered {
		return ctx, reconcileAdded(reconcileRuleKept)
	}
	svcCtx, d, ok := r.d.s.serviceDreamer(ctx, r.d.token, r.d.scope, r.actor, r.cand)
	if !ok {
		return ctx, reconcileAdded("not_permitted")
	}
	r.d.token, r.d.principal, r.d.role = d.token, d.principal, d.role
	return svcCtx, res
}

func (r *reconciler) duplicateRule(ctx context.Context, res ReconcileResult) ReconcileResult {
	old, err := r.d.s.Repo.Get(ctx, colMemories, r.d.scope, res.TargetIDs[0])
	if err != nil {
		return reconcileAdded("target_unavailable")
	}
	same := statementOf(old.Text) == statementOf(r.cand.Text)
	if same && r.ordered {
		switch r.d.s.adoptOrderedRule(ctx, r.d.token, r.d.scope, old.ID, ruleOf(r.cand)) {
		case ruleStands:
			return res
		case ruleAdopted:
			res.Reason = reconcileRuleAdopted
			return res
		case ruleWaits:
			return reconcileAdded(reconcileRuleWaits)
		}
		return reconcileAdded(reconcileRuleKept)
	}
	if same || res.Reason == "model" && ruleOf(old) == ruleOf(r.cand) {
		if on, err := r.d.s.ruleInForce(ctx, old); err == nil && on {
			return res
		}
	}
	return reconcileAdded(reconcileRuleKept)
}
