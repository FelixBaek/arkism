package memory

// Scheduled canary evaluation. Starting a canary queues one job for it (skill_canary_eval), due a
// minute later. The server's worker claims it and evaluates the canary every
// MEMORY_SKILL_CANARY_EVAL_EVERY of the worker's own environment (default 6h; 0 turns it off),
// the first time that long after the canary started: the API process's value plays no part
// and runs the evaluation of POST /v1/skills/{id}/canary/evaluate with its own token and the
// default thresholds. With enough runs on both arms it promotes the canary or stops it; with too
// few it looks again after the next interval. The worker decides only through canaryAutoDecides:
// a service principal, inside this job, for this job's own skill, trial and candidate, while the
// schedule is on. A person's evaluate call and the job share one lock per skill (an advisory lock
// on Postgres), so two evaluations never both apply. Each automated decision is audited with the
// actor auto:canary and both arms' stats; a promotion stays reversible by
// POST /v1/skills/{id}/rollback. Only Postgres keeps the use events; on another store the job ends.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	skillCanaryEvalKind     = "skill_canary_eval"
	skillCanaryAutoActor    = "auto:canary"
	skillCanaryEvalDefault  = 6 * time.Hour
	skillCanaryEvalBusyWait = time.Minute
	// skillCanaryEvalFirstClaim is when the worker first claims a new canary's job, to schedule
	// the first evaluation by its own interval.
	skillCanaryEvalFirstClaim = time.Minute
)

// skillCanaryNow is the clock the first-evaluation wait reads (tests move it).
var skillCanaryNow = time.Now

// errSkillCanaryBusy: another evaluation holds this skill's canary; the caller skips this run.
var errSkillCanaryBusy = errors.New("skill canary: another evaluation holds this skill")

// errSkillCanaryLocked is the 409 a caller gets while errSkillCanaryBusy holds.
var errSkillCanaryLocked = reasonError{ErrConflict, "canary: another evaluation of this skill (a scheduled one included) holds its lock; try again when it finishes"}

// skillCanaryEvalEvery reads MEMORY_SKILL_CANARY_EVAL_EVERY: a Go duration from 1m to 30d, 0
// turns the scheduled evaluation off, anything else keeps the 6h default.
func skillCanaryEvalEvery() time.Duration {
	raw := strings.TrimSpace(os.Getenv("MEMORY_SKILL_CANARY_EVAL_EVERY"))
	d, err := time.ParseDuration(raw)
	if raw == "0" || err == nil && d == 0 {
		return 0
	}
	return SettingIn("MEMORY_SKILL_CANARY_EVAL_EVERY", time.Minute, 30*24*time.Hour, skillCanaryEvalDefault, time.ParseDuration)
}

func skillCanaryEvalID(scope Scope, trialID string) string {
	return "canary-eval-" + ContentHash(structuredText(scope)+"/"+trialID)
}

// enqueueSkillCanaryEval queues the scheduled evaluation of a canary that just started. It is
// queued while the schedule is off too, so switching it on later covers running canaries. The job
// is due soon whatever this process's interval: the worker's first claim defers it to the
// worker's own interval after the start (skillCanaryJobStep), since the API and the worker may be
// configured apart.
func enqueueSkillCanaryEval(ctx context.Context, tx Tx, trial Record) error {
	now := time.Now().UTC()
	at := now.Add(skillCanaryEvalFirstClaim)
	ref := Ref{Collection: colSkillTrials, ID: trial.ID, Revision: trial.Revision}
	return tx.Insert(ctx, colJobs, Record{ID: skillCanaryEvalID(trial.Scope, trial.ID), Scope: trial.Scope, Kind: skillCanaryEvalKind, Status: JobStatusPending, Revision: 1,
		Target: &ref, SkillID: trial.SkillID, RunAt: &at, CreatedBy: trial.CreatedBy, CreatedByType: trial.CreatedByType, CreatedAt: now, UpdatedAt: now})
}

type skillCanaryAutoKey struct{}

// skillCanaryAuto is the canary one scheduled job may decide on. Only runSkillCanaryJob sets it
// (versionID once the evaluation read the candidate), never a request.
type skillCanaryAuto struct {
	scope              Scope
	skillID, trialID   string
	versionID, actorID string
}

func skillCanaryAutoFrom(ctx context.Context) (skillCanaryAuto, bool) {
	auto, ok := ctx.Value(skillCanaryAutoKey{}).(skillCanaryAuto)
	return auto, ok
}

// canaryAutoDecides is the policy path for the worker's automated canary decision: the worker's
// own service principal, inside the scheduled job, for that job's skill and its trial or
// candidate version, while the schedule is on. It stands in for the skill automation policy and
// trial evidence a service principal otherwise needs to apply a version or stop a trial.
func canaryAutoDecides(ctx context.Context, d Decision, scope Scope, skillID, id string) bool {
	auto, ok := skillCanaryAutoFrom(ctx)
	return ok && d.Role == roleService && d.PrincipalID == auto.actorID && skillCanaryEvalEvery() > 0 &&
		auto.scope == scope && auto.skillID == skillID && id != "" && (id == auto.trialID || id == auto.versionID)
}

// skillCanaryLocker is a store that can hold one skill's canary evaluation across processes.
type skillCanaryLocker interface {
	TryLockSkillCanary(context.Context, Scope, string) (release func(), ok bool, err error)
}

// skillCanaryLocks is the in-process fallback: one mutex per skill's canary.
var skillCanaryLocks sync.Map

// TryLockSkillCanary takes the skill's canary evaluation lock on its own pooled session.
func (p *Postgres) TryLockSkillCanary(ctx context.Context, scope Scope, skillID string) (func(), bool, error) {
	if checkScope(scope) != nil {
		return nil, false, ErrInvalid
	}
	return p.tryAdvisoryLock(ctx, "arkism.skill_canary:"+skillCanaryPointerID(scope, skillID))
}

// lockSkillCanary takes the skill's canary evaluation lock; errSkillCanaryBusy when held.
func (s *Service) lockSkillCanary(ctx context.Context, scope Scope, skillID string) (func(), error) {
	if locker, ok := s.Repo.(skillCanaryLocker); ok {
		release, held, err := locker.TryLockSkillCanary(ctx, scope, skillID)
		if err != nil {
			return nil, err
		}
		if !held {
			return nil, errSkillCanaryBusy
		}
		return release, nil
	}
	m, _ := skillCanaryLocks.LoadOrStore(skillCanaryPointerID(scope, skillID), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, errSkillCanaryBusy
	}
	return mu.Unlock, nil
}

// runSkillCanaryJob runs one claimed evaluation job; success and handled settle the claim as in
// runClaimedJob. A finished canary ends the job; otherwise it is due again later.
func (s *Service) runSkillCanaryJob(ctx context.Context, workerToken string, job Record) (bool, bool, error) {
	after, err := s.skillCanaryJobStep(ctx, workerToken, job)
	if err != nil {
		return false, false, err
	}
	if after == 0 {
		return true, false, nil
	}
	err = s.deferClaimedJob(ctx, job, after)
	return false, err == nil, err
}

// skillCanaryJobStep evaluates the job's canary and says when to look again (0: never).
func (s *Service) skillCanaryJobStep(ctx context.Context, workerToken string, job Record) (time.Duration, error) {
	every := skillCanaryEvalEvery()
	if job.Target == nil || job.Target.Collection != colSkillTrials || job.SkillID == "" {
		return 0, nil
	}
	if every == 0 {
		return skillCanaryEvalDefault, nil // off: look again later in case it is switched on
	}
	if wait := job.CreatedAt.Add(every).Sub(skillCanaryNow()); wait > 0 {
		return wait, nil // the first evaluation is one worker interval after the canary started
	}
	if _, ok := s.Repo.(skillRunOutcomeCounter); !ok {
		return 0, nil // only Postgres keeps the use events the arms are counted from
	}
	actor, err := s.authorize(ctx, workerToken, "apply:skills", job.Scope, job.SkillID, "")
	if err != nil {
		slog.Warn("skill canary: the worker token may not apply skills; see guide/server.md", "job", job.ID)
		return every, nil
	}
	auto := skillCanaryAuto{scope: job.Scope, skillID: job.SkillID, trialID: job.Target.ID, actorID: actor.PrincipalID}
	out, err := s.evaluateSkillCanary(context.WithValue(ctx, skillCanaryAutoKey{}, auto), workerToken, job.SkillID, SkillCanaryEvaluateInput{Scope: job.Scope})
	switch {
	case errors.Is(err, errSkillCanaryBusy):
		return skillCanaryEvalBusyWait, nil
	case errors.Is(err, ErrNotFound):
		return 0, nil // the canary ended: stopped, promoted, expired or replaced
	case errors.Is(err, ErrDenied), errors.Is(err, ErrConflict):
		slog.Warn("skill canary: scheduled evaluation not applied", "job", job.ID, "error", err)
		return every, nil
	case err != nil:
		return 0, err
	case out.Applied:
		return 0, nil
	}
	return every, nil
}

// skillCanaryStatsReason is the audited summary of both arms: counts and rates, no skill text.
func skillCanaryStatsReason(out SkillCanaryEvaluation) string {
	return fmt.Sprintf("stable v%d %d runs %d failed rate %.3f tokens %d; canary v%d %d runs %d failed rate %.3f tokens %d; min %d margin %.2f token margin %.2f",
		out.Stable.Version, out.Stable.Runs, out.Stable.Failed, out.Stable.SuccessRate, out.Stable.InjectedTokens,
		out.Canary.Version, out.Canary.Runs, out.Canary.Failed, out.Canary.SuccessRate, out.Canary.InjectedTokens,
		out.MinSamples, out.Margin, out.TokenMargin)
}

// skillCanaryDecisionKind names the decision record of an applied evaluation.
func skillCanaryDecisionKind(decision string) string {
	if decision == skillCanaryPromote {
		return "skill_canary_promoted"
	}
	return "skill_canary_rolled_back"
}

// startSkillCanary makes trial the skill's canary and queues its scheduled evaluation.
func startSkillCanary(ctx context.Context, tx Tx, trial Record) error {
	if err := pointSkillCanary(ctx, tx, trial); err != nil {
		return err
	}
	return enqueueSkillCanaryEval(ctx, tx, trial)
}
