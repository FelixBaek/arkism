package memory

import (
	"context"
	"errors"
	"time"
)

// An evaluation obligation is committed with activation. It is an event-driven
// job: the embedding/erasure worker must not claim it or exhaust retries while
// waiting for an outcome. Recording an independent, rated evaluation settles
// it in that evaluation's transaction. Pending is neither success nor failure.
// Once the memory's revision is gone no outcome can settle it, so the worker
// cancels it (SettleMemoryEvaluations).
const memoryEvaluationKind = "memory_evaluation"

type MemoryEvaluationTracking struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

func memoryEvaluationID(scope Scope, target Ref) string {
	return "me_" + ContentHash(structuredText(struct {
		Scope  Scope
		Target Ref
	}{scope, target}))
}

func enqueueMemoryEvaluation(ctx context.Context, tx Tx, m Record) error {
	target := Ref{Collection: colMemories, ID: m.ID, Revision: m.Revision}
	now := time.Now().UTC()
	return tx.Insert(ctx, "jobs", Record{ID: memoryEvaluationID(m.Scope, target), Scope: m.Scope,
		Kind: memoryEvaluationKind, Status: JobStatusPending, Revision: 1,
		Target: &target, CreatedAt: now, UpdatedAt: now})
}

// Completion records that evidence was received, never that a memory helped.
// Failed independent checks also settle the obligation; self-rating and missing
// observations do not. Historical untracked memories remain compatible.
func recordMemoryEvaluation(ctx context.Context, tx Tx, ev Record) error {
	if ev.Target == nil || ev.Target.Collection != colMemories || ev.Evaluation == nil || ev.Evaluation.EvalType == "model_self" || ev.Evaluation.Passed == nil {
		return nil
	}
	job, err := tx.Get(ctx, "jobs", ev.Scope, memoryEvaluationID(ev.Scope, *ev.Target))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if job.Kind != memoryEvaluationKind || job.Target == nil || *job.Target != *ev.Target {
		return ErrConflict
	}
	if job.Status == JobStatusDone {
		return nil
	}
	if job.Status != JobStatusPending {
		return ErrConflict
	}
	target, err := tx.Get(ctx, colMemories, ev.Scope, ev.Target.ID)
	if err != nil {
		return err
	}
	if target.Revision != ev.Target.Revision || !live(target) || target.ContentErased || target.PrivacyQuarantined {
		return ErrConflict
	}
	if err = checkSources(ctx, tx, target); err != nil {
		return err
	}
	if err = checkEvaluationEvidence(ctx, tx, ev); err != nil {
		return err
	}
	rev := job.Revision
	job.Revision++
	job.Status = JobStatusDone
	job.UpdatedAt = time.Now().UTC()
	job.Relations = []Ref{{Collection: "evaluations", ID: ev.ID, Revision: ev.Revision}}
	return tx.Replace(ctx, "jobs", job, rev)
}

func memoryEvaluationTracking(ctx context.Context, tx Tx, scope Scope, target Ref) (*MemoryEvaluationTracking, error) {
	if target.Collection != colMemories {
		return nil, nil
	}
	job, err := tx.Get(ctx, "jobs", scope, memoryEvaluationID(scope, target))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if job.Kind != memoryEvaluationKind || job.Target == nil || *job.Target != target {
		return nil, ErrConflict
	}
	return &MemoryEvaluationTracking{JobID: job.ID, Status: job.Status}, nil
}

const evaluationSettleBatch = 200

// unmetEvaluationLister is a store that finds, across scopes, the obligations
// no outcome can settle any more (Postgres).
type unmetEvaluationLister interface {
	UnmetMemoryEvaluations(ctx context.Context, now time.Time, limit int) ([]Record, error)
}

// SettleMemoryEvaluations cancels the obligations whose memory was deleted,
// replaced, expired or moved to another revision, and returns how many. One
// pass covers every way a memory changes, and the obligations an older server
// left behind. A memory that becomes active again gets a new obligation then.
func (s *Service) SettleMemoryEvaluations(ctx context.Context) (int, error) {
	lister, ok := s.Repo.(unmetEvaluationLister)
	if !ok {
		return 0, nil
	}
	n := 0
	for {
		rows, err := lister.UnmetMemoryEvaluations(ctx, time.Now().UTC(), evaluationSettleBatch)
		if err != nil {
			return n, err
		}
		before := n
		for _, job := range rows {
			prev := job.Revision
			job.Revision++
			job.Status, job.UpdatedAt = JobStatusCancelled, time.Now().UTC()
			err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return tx.Replace(ctx, colJobs, job, prev) })
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
				continue // settled or erased meanwhile
			}
			if err != nil {
				return n, err
			}
			n++
		}
		if len(rows) < evaluationSettleBatch || n == before {
			return n, nil
		}
	}
}

// UnmetMemoryEvaluations lists waiting obligations whose exact memory revision
// is no longer active. Row security grants by scope, so a memory this caller
// could not read would hide its obligation too.
func (p *Postgres) UnmetMemoryEvaluations(ctx context.Context, now time.Time, limit int) ([]Record, error) {
	return p.jobRows(ctx, `SELECT j.payload FROM memory_records j
LEFT JOIN memory_records m ON m.collection='memories' AND m.workspace_id=j.workspace_id AND m.project_id=j.project_id AND m.user_id=j.user_id AND m.agent_id=j.agent_id AND m.id=j.doc->'target'->>'id'
WHERE j.collection='jobs' AND j.kind=$1 AND j.status='pending' AND (m.id IS NULL OR m.status<>'active' OR m.revision<>(j.doc->'target'->>'revision')::bigint OR (m.doc->'expires_at'->>'$date')::timestamptz<=$2)
ORDER BY j.updated_at,j.id LIMIT $3`, memoryEvaluationKind, now, limit)
}
