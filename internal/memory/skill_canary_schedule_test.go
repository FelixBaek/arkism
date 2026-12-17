package memory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// scheduledCanary is a canary fixture whose baseline is as long as its candidate (so the default
// token margin passes), with run counts the test sets and a worker allowed to apply skills.
func scheduledCanary(t *testing.T) (canarySkill, *canaryOutcomeRepo) {
	t.Helper()
	c := canarySkillFixtureWith(t, "# Review\nCheck the result before you report it done.")
	c.approve(t)
	c.f.auth.actors[c.f.work] = actor("worker-1", "service", true, "read", "embed", "apply")
	counts := &canaryOutcomeRepo{Repository: c.f.svc.Repo, outcomes: map[string][2]int{}}
	c.f.svc.Repo = counts
	return c, counts
}

// runCanaryJob claims the trial's evaluation job as the worker would and runs it, a worker
// interval after the canary started.
func (c canarySkill) runCanaryJob(t *testing.T, trialID string) Record {
	t.Helper()
	return c.claimCanaryJob(t, trialID, 30*24*time.Hour)
}

// claimCanaryJob claims and runs the trial's evaluation job age after the canary started.
func (c canarySkill) claimCanaryJob(t *testing.T, trialID string, age time.Duration) Record {
	t.Helper()
	svc := c.f.svc
	id := skillCanaryEvalID(scopeA, trialID)
	var job Record
	err := svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colJobs, scopeA, id)
		if err != nil {
			return err
		}
		job = cur
		job.Status, job.LeaseToken, job.LeaseUntil, job.Attempts, job.Revision = JobStatusRunning, "lease-"+ID(), time.Now().UTC().Add(2*time.Minute), cur.Attempts+1, cur.Revision+1
		return tx.Replace(ctx, colJobs, job, cur.Revision)
	})
	if err != nil {
		t.Fatal("claim canary job", err)
	}
	skillCanaryNow = func() time.Time { return time.Now().Add(age) }
	defer func() { skillCanaryNow = time.Now }()
	success, handled, err := svc.runClaimedJob(testCtx, c.f.work, &job)
	if err != nil {
		t.Fatal("run canary job", err)
	}
	if !handled {
		if err = svc.Repo.FinishJob(testCtx, job, success); err != nil {
			t.Fatal("finish canary job", err)
		}
	}
	after, err := svc.Repo.Get(testCtx, colJobs, scopeA, id)
	if err != nil {
		t.Fatal("read canary job", err)
	}
	return after
}

func dueIn(t *testing.T, job Record, want time.Duration) {
	t.Helper()
	if job.Status != JobStatusPending || job.RunAt == nil || time.Until(*job.RunAt) < want-time.Minute || time.Until(*job.RunAt) > want+time.Minute {
		t.Fatalf("job not due in %s: %s %v", want, job.Status, job.RunAt)
	}
}

// canaryAudit is the evaluation audit rows and decision records of a trial.
func (c canarySkill) canaryAudit(trialID string) (evaluations, decisions []Record) {
	for _, r := range c.f.repo.rows("audit_events") {
		if r.Target == nil || r.Target.ID != trialID {
			continue
		}
		if strings.HasPrefix(r.Kind, "evaluate:skill_canary:") {
			evaluations = append(evaluations, r)
		}
		if strings.HasPrefix(r.Kind, decisionKindPrefix+"skill_canary_") {
			decisions = append(decisions, r)
		}
	}
	return evaluations, decisions
}

func (c canarySkill) checkAutoAudit(t *testing.T, trialID, decision, kind, stats string) {
	t.Helper()
	evaluations, decisions := c.canaryAudit(trialID)
	if len(evaluations) != 1 || evaluations[0].Kind != "evaluate:skill_canary:"+decision || evaluations[0].CreatedBy != skillCanaryAutoActor {
		t.Fatalf("evaluation audit: %+v", evaluations)
	}
	if len(decisions) != 1 || decisions[0].Kind != decisionKindPrefix+kind || decisions[0].CreatedBy != skillCanaryAutoActor || decisions[0].Audit == nil ||
		decisions[0].Audit.ReasonCode != decision || !strings.Contains(decisions[0].Audit.Reason, stats) {
		t.Fatalf("decision record: %+v", decisions)
	}
}

// The scheduled job waits for samples, stops a worse canary, promotes a good one (reversibly)
// and audits each decision as auto:canary with the stats.
func TestScheduledSkillCanaryEvaluation(t *testing.T) {
	c, counts := scheduledCanary(t)
	trial := c.startCanary(t, "auto-first", 30)
	job, err := c.f.svc.Repo.Get(testCtx, colJobs, scopeA, skillCanaryEvalID(scopeA, trial.ID))
	if err != nil || job.Kind != skillCanaryEvalKind || job.SkillID != c.skillID || job.Target == nil || job.Target.ID != trial.ID {
		t.Fatal("start queued no evaluation", job, err)
	}
	dueIn(t, job, skillCanaryEvalFirstClaim)

	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {12, 0}})
	dueIn(t, c.runCanaryJob(t, trial.ID), skillCanaryEvalDefault)
	if cur, _ := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID); cur.Status != "active" {
		t.Fatal("insufficient samples changed the canary", cur.Status)
	}
	if evaluations, decisions := c.canaryAudit(trial.ID); len(evaluations)+len(decisions) != 0 {
		t.Fatal("insufficient samples were audited as a decision")
	}

	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {40, 20}})
	if done := c.runCanaryJob(t, trial.ID); done.Status != JobStatusDone {
		t.Fatal("a rolled back canary kept its job", done.Status)
	}
	stopped, err := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID)
	if err != nil || stopped.Status != "stopped" || stopped.SkillTrial.StoppedBy != "worker-1" {
		t.Fatal("worse canary not stopped", stopped.Status, err)
	}
	c.checkAutoAudit(t, trial.ID, skillCanaryRollback, "skill_canary_rolled_back", "40 runs 20 failed rate 0.500")
	c.checkAutoPromotion(t, counts)
}

// E2E round 3: the API process's interval set the first evaluation, so a worker given 1m still
// waited the API's 6h. The job is due a minute after the start; the worker's first claim defers it
// to its own interval after the start and evaluates nothing before that.
func TestScheduledSkillCanaryFirstRunFollowsWorkerInterval(t *testing.T) {
	c, counts := scheduledCanary(t)
	t.Setenv("MEMORY_SKILL_CANARY_EVAL_EVERY", "24h") // the API process
	trial := c.startCanary(t, "first-run", 30)
	job, err := c.f.svc.Repo.Get(testCtx, colJobs, scopeA, skillCanaryEvalID(scopeA, trial.ID))
	if err != nil {
		t.Fatal(err)
	}
	dueIn(t, job, skillCanaryEvalFirstClaim)
	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {40, 20}})
	t.Setenv("MEMORY_SKILL_CANARY_EVAL_EVERY", "10m") // the worker
	dueIn(t, c.claimCanaryJob(t, trial.ID, 0), 10*time.Minute)
	if cur, _ := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID); cur.Status != "active" {
		t.Fatal("evaluated before the worker's interval", cur.Status)
	}
	if done := c.claimCanaryJob(t, trial.ID, 11*time.Minute); done.Status != JobStatusDone {
		t.Fatal("not evaluated after the worker's interval", done.Status)
	}
}

func (c canarySkill) checkAutoPromotion(t *testing.T, counts *canaryOutcomeRepo) {
	t.Helper()
	second := c.startCanary(t, "auto-second", 30)
	counts.set(map[string][2]int{c.base.Record.ID: {40, 3}, c.approved.ID: {40, 4}})
	// The worker outside its scheduled job has no policy to promote on its own.
	if _, err := c.f.svc.EvaluateSkillCanary(testCtx, c.f.work, c.skillID, SkillCanaryEvaluateInput{Scope: scopeA}); !errors.Is(err, ErrDenied) {
		t.Fatal("worker promoted outside the schedule", err)
	}
	if done := c.runCanaryJob(t, second.ID); done.Status != JobStatusDone {
		t.Fatal("a promoted canary kept its job", done.Status)
	}
	parent, err := c.f.svc.Repo.Get(testCtx, colSkills, scopeA, c.skillID)
	if err != nil || parent.ActiveVersion != c.approved.ID {
		t.Fatal("scheduled promotion did not activate the canary", err)
	}
	c.checkAutoAudit(t, second.ID, skillCanaryPromote, "skill_canary_promoted", "40 runs 4 failed rate 0.900")
	// The imported baseline was never evaluated, so going back to it takes a fresh evaluation.
	base, err := c.f.svc.Repo.Get(testCtx, colSkillVersions, scopeA, c.base.Record.ID)
	if err != nil || base.Status != "superseded" {
		t.Fatal("promotion did not supersede the baseline", base.Status, err)
	}
	pass, target := true, Ref{Collection: colSkillVersions, ID: base.ID, Revision: base.Revision}
	ev := c.f.create(c.f.human2, "evaluations", CreateInput{Scope: scopeA, Text: "Baseline still works", Sources: refs(c.f.source()), Target: &target, Evaluation: &Evaluation{EvalType: "user_rating", Passed: &pass}})
	back, err := c.f.svc.ApplySkill(testCtx, c.f.human, c.skillID, ChangeInput{Scope: scopeA, ExpectedRevision: parent.Revision, VersionID: base.ID, ValidationID: ev.ID}, true)
	if err != nil || back.ActiveVersion != c.base.Record.ID {
		t.Fatal("automatic promotion not reversible", back.ActiveVersion, err)
	}
}

// With the schedule off the job evaluates nothing and looks again later.
func TestScheduledSkillCanaryEvaluationOff(t *testing.T) {
	c, counts := scheduledCanary(t)
	t.Setenv("MEMORY_SKILL_CANARY_EVAL_EVERY", "0")
	trial := c.startCanary(t, "auto-off", 30)
	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {40, 20}})
	dueIn(t, c.runCanaryJob(t, trial.ID), skillCanaryEvalDefault)
	if cur, _ := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID); cur.Status != "active" {
		t.Fatal("the off schedule stopped a canary", cur.Status)
	}
	auto := skillCanaryAuto{scope: scopeA, skillID: c.skillID, trialID: trial.ID, actorID: "worker-1"}
	if canaryAutoDecides(contextWith(auto), Decision{PrincipalID: "worker-1", Role: roleService}, scopeA, c.skillID, trial.ID) {
		t.Fatal("the policy path is open while the schedule is off")
	}
	t.Setenv("MEMORY_SKILL_CANARY_EVAL_EVERY", "90m")
	if done := c.runCanaryJob(t, trial.ID); done.Status != JobStatusDone {
		t.Fatal("switching the schedule on did not evaluate a running canary", done.Status)
	}
}

func TestSkillCanaryEvalEvery(t *testing.T) {
	for raw, want := range map[string]time.Duration{"": skillCanaryEvalDefault, "0": 0, "0s": 0, "30m": 30 * time.Minute, "10s": skillCanaryEvalDefault, "bad": skillCanaryEvalDefault, "800h": skillCanaryEvalDefault} {
		t.Setenv("MEMORY_SKILL_CANARY_EVAL_EVERY", raw)
		if got := skillCanaryEvalEvery(); got != want {
			t.Fatalf("%q: %s, want %s", raw, got, want)
		}
	}
}

// Without the use events Postgres keeps, the job ends and leaves the canary alone.
func TestScheduledSkillCanaryEvaluationSkipsOtherStores(t *testing.T) {
	c := canarySkillFixture(t)
	c.approve(t)
	c.f.auth.actors[c.f.work] = actor("worker-1", "service", true, "read", "embed", "apply")
	// Only the repository interface: no use-event counts, as on a store other than Postgres.
	c.f.svc.Repo = struct{ Repository }{c.f.svc.Repo}
	trial := c.startCanary(t, "auto-store", 30)
	if done := c.runCanaryJob(t, trial.ID); done.Status != JobStatusDone {
		t.Fatal("job kept without use events", done.Status)
	}
	if cur, _ := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID); cur.Status != "active" {
		t.Fatal("canary changed without use events", cur.Status)
	}
}

// Concurrent evaluations apply and audit one decision; a held lock defers the job and makes a
// person's evaluate call a conflict.
func TestScheduledSkillCanaryEvaluationAppliesOnce(t *testing.T) {
	c, counts := scheduledCanary(t)
	trial := c.startCanary(t, "auto-race", 30)
	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {40, 20}})

	release, err := c.f.svc.lockSkillCanary(testCtx, scopeA, c.skillID)
	if err != nil {
		t.Fatal("lock", err)
	}
	dueIn(t, c.runCanaryJob(t, trial.ID), skillCanaryEvalBusyWait)
	if _, err = c.f.svc.EvaluateSkillCanary(testCtx, c.f.human, c.skillID, SkillCanaryEvaluateInput{Scope: scopeA}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "holds its lock") {
		t.Fatal("evaluation ran while another held the canary", err)
	}
	release()

	auto := skillCanaryAuto{scope: scopeA, skillID: c.skillID, trialID: trial.ID, actorID: "worker-1"}
	var wg sync.WaitGroup
	var mu sync.Mutex
	applied := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := c.f.svc.evaluateSkillCanary(contextWith(auto), c.f.work, c.skillID, SkillCanaryEvaluateInput{Scope: scopeA})
			if err != nil && !errors.Is(err, errSkillCanaryBusy) && !errors.Is(err, ErrNotFound) {
				t.Error("concurrent evaluation", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if err == nil && out.Applied {
				applied++
			}
		}()
	}
	wg.Wait()
	evaluations, decisions := c.canaryAudit(trial.ID)
	if applied != 1 || len(evaluations) != 1 || len(decisions) != 1 {
		t.Fatalf("applied %d times, %d audits, %d decisions", applied, len(evaluations), len(decisions))
	}
}

func contextWith(auto skillCanaryAuto) context.Context {
	return context.WithValue(testCtx, skillCanaryAutoKey{}, auto)
}
