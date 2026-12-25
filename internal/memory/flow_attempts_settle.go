package memory

import (
	"context"
	"errors"

	"github.com/FelixBaek/arkism/internal/prices"
)

func (s *Service) SettleFlowAttempt(ctx context.Context, token, runID, id string, in FlowAttemptSettleInput) (FlowAttemptReservation, error) {
	if !validScope(in.Scope) || !validRunLabel(runID, 256) || !validRunLabel(id, 128) || !validFlowAttemptUsage(in.FlowAttemptUsage) {
		return FlowAttemptReservation{}, ErrInvalid
	}
	d, e := s.flowAttemptActor(ctx, token, runID, in.Scope)
	if e != nil {
		return FlowAttemptReservation{}, e
	}
	ctx = bindRequestActor(ctx, d)
	var out FlowAttemptReservation
	e = flowAttemptTransaction(ctx, s.Repo, func(ctx context.Context, tx Tx) error {
		_, root, e := s.flowAccountingRuns(ctx, tx, token, runID, in.Scope, in.LeaseToken, true)
		if e != nil {
			return e
		}
		out, e = settleFlowAttempt(ctx, tx, root, runID, id, in.FlowAttemptUsage, d)
		return e
	})
	return out, e
}

func settleFlowAttempt(ctx context.Context, tx Tx, root Record, runID, id string, u FlowAttemptUsage, actor Decision) (FlowAttemptReservation, error) {
	r, e := tx.Get(ctx, colJobs, root.Scope, id)
	if e != nil {
		return FlowAttemptReservation{}, e
	}
	if r.Kind != flowAttemptKind || r.FlowAttempt == nil || r.ContentErased || r.PrivacyQuarantined {
		return FlowAttemptReservation{}, ErrNotFound
	}
	a := *r.FlowAttempt
	if a.RootID != root.ID || a.RunID != runID {
		return FlowAttemptReservation{}, ErrConflict
	}
	hash := ContentHash(structuredText(u))
	if a.SettlementHash != "" {
		if a.SettlementHash != hash {
			return FlowAttemptReservation{}, ErrConflict
		}
		return flowAttemptView(r, false), nil
	}
	b := cloneFlowBudget(root.FlowBudget)
	pending, ok := b.Pending[id]
	if !ok || pending.RunID != runID || pending.NodeID != a.NodeID || pending.Attempt != a.Attempt {
		return FlowAttemptReservation{}, ErrConflict
	}
	accountFlowSettlement(b, a, u)
	if u.Status == "unknown" {
		pending.Unknown = true
		b.Pending[id] = pending
	} else {
		delete(b.Pending, id)
	}
	a.Status, a.Settlement, a.SettlementHash = u.Status, &u, hash
	r.FlowAttempt, root.FlowBudget = &a, b
	if e = replaceFlowAccounting(ctx, tx, colJobs, &r); e != nil {
		return FlowAttemptReservation{}, e
	}
	if e = replaceFlowAccounting(ctx, tx, colCrewRuns, &root); e != nil {
		return FlowAttemptReservation{}, e
	}
	return flowAttemptView(r, false), audit(ctx, tx, root.Scope, actor.PrincipalID, "settle:flow_attempt", id)
}

// dropLostFlowAttempts closes the calls that the run's last executor left open or could not tell the outcome of. A new
// executor takes over, so no answer can come any more: they hold no slot and do not block the step from asking again.
func dropLostFlowAttempts(ctx context.Context, tx Tx, run *Record) error {
	root := run
	if run.CrewRun.ParentID != "" { // the budget is the root run's
		r, e := tx.Get(ctx, colCrewRuns, run.Scope, run.CrewRun.RootID)
		if errors.Is(e, ErrNotFound) {
			return nil
		}
		if e != nil {
			return e
		}
		root = &r
	}
	b, lost := cloneFlowBudget(root.FlowBudget), 0
	for id, pending := range b.Pending {
		if pending.RunID != run.ID {
			continue
		}
		delete(b.Pending, id)
		lost++
		if !pending.Unknown { // an unknown outcome was counted when it was reported
			b.UnknownUsage++
			b.UnknownCost++
		}
	}
	if lost == 0 {
		return nil
	}
	root.FlowBudget = b
	if root == run {
		return nil // the caller stores the run
	}
	return replaceFlowAccounting(ctx, tx, colCrewRuns, root)
}

func accountFlowSettlement(b *FlowBudget, a FlowAttempt, u FlowAttemptUsage) {
	tokens := u.InputTokens + u.OutputTokens
	switch {
	case !u.UsageKnown:
		b.UnknownUsage++
	case u.Estimated:
		b.EstimatedTokens += tokens
	default:
		b.CommittedTokens += tokens
		if u.Status != "unknown" {
			b.ReservedTokens -= a.ReservedTokens
		}
	}
	if u.CostUSD == nil {
		b.UnknownCost++
		if u.UsageKnown {
			if cost, ok := prices.Cost(a.Model, u.InputTokens, u.OutputTokens); ok {
				b.EstimatedCostUSD += cost
			}
		}
		return
	}
	if u.Estimated {
		b.EstimatedCostUSD += *u.CostUSD
		return
	}
	b.CommittedCostUSD += *u.CostUSD
	if u.Status != "unknown" {
		b.ReservedCostUSD = max(0, b.ReservedCostUSD-a.ReservedCostUSD)
	}
}
