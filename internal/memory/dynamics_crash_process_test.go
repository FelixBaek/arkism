package memory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// dynamicsCrashChild runs inside a separate worker test process. "claim" takes the
// lease and reports it, then waits to be killed; "drain" runs one ordinary worker
// round and reports its result instead of failing, so the parent judges it.
func dynamicsCrashChild(t *testing.T, svc *Service, token string, scope Scope) {
	t.Helper()
	switch os.Getenv("SYS05_CRASH_CHILD_ROLE") {
	case "claim":
		ctx, err := svc.nativeActor(testCtx, token, scope, "write:jobs")
		if err != nil {
			t.Fatal(err)
		}
		claim, err := svc.claimDynamics(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("claimed %s pid=%d\n", claim.ID, os.Getpid())
		select {}
	case "apply":
		// The apply transaction does all its writes and then waits, uncommitted, to be killed.
		pg := svc.Repo.(*Postgres)
		hold := &dynamicsCrashInApply{Postgres: pg}
		svc.Repo = hold
		ctx, err := svc.nativeActor(testCtx, token, scope, "write:jobs")
		if err != nil {
			t.Fatal(err)
		}
		claim, err := svc.claimDynamics(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		hold.armed = true
		t.Fatal("apply returned instead of waiting:", svc.applyDynamicsClaim(ctx, token, scope, claim))
	case "probe":
		// The parent starts this process before enqueueing. Waiting for its signal
		// keeps process/PG startup outside the original, unchanged lease window.
		fmt.Println("probe ready")
		if line, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil || line != "drain\n" {
			t.Fatal("probe signal", line, err)
		}
		report := dynamicsCrashProbeReport{StartedNS: dynamicsNowNS(), Result: "ok"}
		if err := svc.WorkDynamicsOnce(testCtx, token); err != nil {
			report.Result = err.Error()
		}
		report.FinishedNS = dynamicsNowNS()
		raw, err := json.Marshal(report)
		dynamicsRebindExpect(t, err, nil, "probe report")
		fmt.Printf("probe %s\n", raw)
	case "drain":
		dynamicsCrashDrainChild(t, svc, token, scope)
	default:
		t.Fatal("unknown crash child role")
	}
}

func dynamicsCrashDrainChild(t *testing.T, svc *Service, token string, scope Scope) {
	t.Helper()
	// Expose the same configured substep deadline to the test report. A
	// dependency failure without deadline evidence must not be retried blindly.
	var injection *dynamicsCrashPublishDeadline
	if mode := os.Getenv("SYS05_CRASH_PUBLISH_DEADLINE"); mode != "" {
		bound, err := svc.nativeActor(testCtx, token, scope, "write:jobs")
		dynamicsRebindExpect(t, err, nil, "deadline injection actor")
		row, err := svc.Repo.Get(bound, colJobs, scope, dynamicsCoordinatorID(scope))
		dynamicsRebindExpect(t, err, nil, "deadline injection coordinator")
		target := min(row.DynamicsLoad.Head+svc.DynamicsLoad.config.Limits.BatchLimit, row.DynamicsLoad.Tail)
		if mode == "final" {
			target = row.DynamicsLoad.Tail
		}
		injection = &dynamicsCrashPublishDeadline{Postgres: svc.Repo.(*Postgres), scope: scope, targetHead: target, generation: row.DynamicsLoad.PublicationGeneration}
		svc.Repo = injection
	}
	ctx, cancel := context.WithTimeout(testCtx, time.Duration(svc.DynamicsLoad.config.Limits.WorkerSubstepTimeoutNS))
	defer cancel()
	report := dynamicsCrashDrainReport{Result: "ok"}
	if err := svc.WorkDynamicsOnce(ctx, token); err != nil {
		report.Result = err.Error()
	}
	report.DeadlineExceeded = errors.Is(ctx.Err(), context.DeadlineExceeded)
	report.InjectedAfterCommit = injection != nil && injection.injected
	if report.InjectedAfterCommit {
		report.DeadlineExceeded = report.DeadlineExceeded || injection.substepExpired
		report.InjectedHead = injection.targetHead
		report.InjectedGeneration = injection.generation
	}
	raw, err := json.Marshal(report)
	dynamicsRebindExpect(t, err, nil, "drain report")
	fmt.Printf("drain %s\n", raw)
}

// Let a real apply commit, then consume the unchanged worker deadline before
// publication. No write is rolled back or forged; a later process must publish it.
type dynamicsCrashPublishDeadline struct {
	*Postgres
	scope          Scope
	targetHead     int64
	generation     int64
	injected       bool
	substepExpired bool
}

func (r *dynamicsCrashPublishDeadline) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	committedTarget := false
	err := r.Postgres.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		row, err := tx.Get(ctx, colJobs, r.scope, dynamicsCoordinatorID(r.scope))
		if err == nil {
			committedTarget = row.DynamicsLoad.Head == r.targetHead && row.DynamicsLoad.PublicationGeneration == r.generation
		}
		return err
	})
	if err == nil && committedTarget && !r.injected {
		r.injected = true
		<-ctx.Done()
		r.substepExpired = errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	return err
}

// dynamicsCrashInApply passes transactions through until armed; the armed one runs
// its body and then reports and blocks before commit.
type dynamicsCrashInApply struct {
	*Postgres
	armed bool
}

func (r *dynamicsCrashInApply) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	return r.Postgres.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		err := fn(ctx, tx)
		if err == nil && r.armed {
			fmt.Printf("in-apply pid=%d\n", os.Getpid())
			select {}
		}
		return err
	})
}

func dynamicsCrashCommand(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig, role string) *exec.Cmd {
	t.Helper()
	binary, err := os.Executable()
	dynamicsRebindExpect(t, err, nil, "test binary")
	raw, err := json.Marshal(cfg)
	dynamicsRebindExpect(t, err, nil, "config")
	command := exec.Command(binary, "-test.run=^TestDynamicsSnapshotRefreshWorkerProcess$", "-test.count=1", "-test.timeout=30s")
	command.Env = append(dynamicsRefreshChildEnv(p, raw), "SYS05_CRASH_CHILD_ROLE="+role)
	return command
}

// dynamicsCrashDrain runs one worker round in a fresh process and returns its report line.
func dynamicsCrashDrain(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig) string {
	return dynamicsCrashDrainRound(t, p, cfg, "").Result
}

type dynamicsCrashDrainReport struct {
	Result              string `json:"result"`
	DeadlineExceeded    bool   `json:"deadline_exceeded"`
	InjectedAfterCommit bool   `json:"injected_after_commit"`
	InjectedHead        int64  `json:"injected_head,omitempty"`
	InjectedGeneration  int64  `json:"injected_generation"`
}

func dynamicsCrashDrainRound(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig, inject string) dynamicsCrashDrainReport {
	t.Helper()
	command := dynamicsCrashCommand(t, p, cfg, "drain")
	if inject != "" {
		command.Env = append(command.Env, "SYS05_CRASH_PUBLISH_DEADLINE="+inject)
	}
	out, err := command.CombinedOutput()
	dynamicsRebindExpect(t, err, nil, "drain process "+string(out))
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "drain ") {
			var report dynamicsCrashDrainReport
			dynamicsRebindExpect(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "drain ")), &report), nil, "drain report")
			return report
		}
	}
	t.Fatalf("drain process gave no report: %s", out)
	return dynamicsCrashDrainReport{}
}

type dynamicsCrashProbeReport struct {
	StartedNS  int64  `json:"started_ns"`
	FinishedNS int64  `json:"finished_ns"`
	Result     string `json:"result"`
}

// Prepare a separate replacement worker before the accepted entry's wait clock
// starts. Read its report before Wait: the race detector's process-exit delay is
// not part of the worker operation and must not consume the live-lease probe.
func dynamicsCrashReadyProbe(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig) func() dynamicsCrashProbeReport {
	t.Helper()
	command := dynamicsCrashCommand(t, p, cfg, "probe")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	input, err := command.StdinPipe()
	dynamicsRebindExpect(t, err, nil, "probe input")
	output, err := command.StdoutPipe()
	dynamicsRebindExpect(t, err, nil, "probe output")
	dynamicsRebindExpect(t, command.Start(), nil, "probe process")
	used := false
	t.Cleanup(func() {
		_ = input.Close()
		if !used || t.Failed() {
			_ = command.Process.Kill()
		}
		if err := command.Wait(); err != nil && !t.Failed() {
			t.Errorf("probe process: %v %s", err, stderr.String())
		}
	})
	reader := bufio.NewReader(output)
	line, err := reader.ReadString('\n')
	if err != nil || line != "probe ready\n" {
		t.Fatalf("probe not ready: %q %v", line, err)
	}
	return func() dynamicsCrashProbeReport {
		t.Helper()
		if used {
			t.Fatal("probe reused")
		}
		used = true
		_, err := fmt.Fprintln(input, "drain")
		dynamicsRebindExpect(t, err, nil, "probe signal")
		line, err := reader.ReadString('\n')
		var report dynamicsCrashProbeReport
		if err != nil || !strings.HasPrefix(line, "probe ") || json.Unmarshal([]byte(strings.TrimPrefix(line, "probe ")), &report) != nil {
			t.Fatalf("probe gave no timed report: %q %v", line, err)
		}
		return report
	}
}

// dynamicsCrashFixture is dynamicsRefreshFixture with an explicit lease length and
// queue wait limit (0 keeps the fixture's).
func dynamicsCrashFixture(t *testing.T, leaseNS, maxWaitNS int64) (*nativePGFixture, DynamicsLoadConfig) {
	t.Helper()
	p, shadow, _ := nativeSearchPGFixture(t)
	dynamicsUseLogin(t, p)
	cfg := dynamicsFixtureConfig()
	cfg.Profile = "readonly-process-fixture-v1"
	cfg.Limits.AllowedFreshnessNS = int64(30 * time.Second)
	cfg.Limits.LeaseNS = leaseNS
	if maxWaitNS > 0 {
		cfg.Limits.MaxWaitNS = maxWaitNS
	}
	runtime := dynamicsFixtureRuntime(t, cfg)
	p.checker.DynamicsLoad, p.worker.DynamicsLoad, p.worker.NativeSearchShadow = runtime, runtime, shadow
	return p, cfg
}

// dynamicsCrashKill starts a claiming worker process, kills it with SIGKILL once it
// holds the lease and checks that the dead lease still blocks a new process.
func dynamicsCrashKill(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig, events int, role string, probe func() dynamicsCrashProbeReport) (*DynamicsLoadPayload, int64, string) {
	t.Helper()
	queued := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad.Count
	claim := dynamicsCrashCommand(t, p, cfg, role)
	var stderr bytes.Buffer
	claim.Stderr = &stderr
	stdout, err := claim.StdoutPipe()
	dynamicsRebindExpect(t, err, nil, "claim pipe")
	dynamicsRebindExpect(t, claim.Start(), nil, "claim process")
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, map[string]string{"claim": "claimed ", "apply": "in-apply "}[role]) {
		_ = claim.Process.Kill()
		_ = claim.Wait()
		t.Fatalf("claim process did not report a claim: %q %v %s", line, err, stderr.String())
	}
	dynamicsRebindExpect(t, claim.Process.Kill(), nil, "SIGKILL")
	if err = claim.Wait(); err == nil {
		t.Fatal("killed worker exited cleanly")
	}
	killedAt := dynamicsNowNS()
	held := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad
	if held.LeaseToken == "" || held.LeaseUntilNS <= killedAt || held.Count != queued || len(p.rows(t, "event")) != events {
		t.Fatalf("dead worker's lease not held or state changed: %+v", held)
	}
	earlyReport := probe()
	if earlyReport.StartedNS < killedAt || earlyReport.FinishedNS < earlyReport.StartedNS || earlyReport.FinishedNS >= held.LeaseUntilNS {
		t.Fatalf("early probe did not complete within the held lease: killed=%d started=%d finished=%d lease_until=%d; no live-lease conclusion", killedAt, earlyReport.StartedNS, earlyReport.FinishedNS, held.LeaseUntilNS)
	}
	t.Logf("live-lease probe: killed=%d started=%d finished=%d lease_until=%d", killedAt, earlyReport.StartedNS, earlyReport.FinishedNS, held.LeaseUntilNS)
	early := earlyReport.Result
	if after := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad; after.Count != queued || after.LeaseToken != held.LeaseToken || len(p.rows(t, "event")) != events {
		t.Fatalf("a new process took a live lease (%s): %+v", early, after)
	}
	time.Sleep(time.Duration(held.LeaseUntilNS-dynamicsNowNS()) + 50*time.Millisecond)
	return held, killedAt, early
}

// A worker process killed with SIGKILL while it holds a lease must neither lose nor
// double-apply the accepted update. A new process cannot claim before the lease
// expires. The config keeps the lease shorter than the queue wait limit, so a new process
// draining right after the dead lease takes a new lease and applies once; a drain that
// only comes after the wait limit fails the entry closed as queue_wait_exhausted and
// publication stays withheld until an explicit repair. A
// process killed inside its apply transaction, after all writes and before commit,
// must leave nothing applied, and the next process applies once.
func TestDynamicsWorkerProcessCrashPG(t *testing.T) {
	report := map[string]any{"protocol": "sys05-b-worker-crash-v1", "killed_signal": "SIGKILL"}
	for _, c := range []struct {
		name, role      string
		leaseNS, lateNS int64
	}{{"lease_within_wait", "claim", int64(2 * time.Second), 0}, {"drained_after_wait", "claim", int64(4 * time.Second), int64(1500 * time.Millisecond)}, {"killed_inside_apply_transaction", "apply", int64(2 * time.Second), 0}} {
		t.Run(c.name, func(t *testing.T) { report[c.name] = dynamicsCrashCase(t, c.leaseNS, c.lateNS, c.role) })
	}
	out, err := json.Marshal(report)
	dynamicsRebindExpect(t, err, nil, "report")
	t.Logf("%s", out)
}

func dynamicsCrashCase(t *testing.T, leaseNS, lateNS int64, role string) map[string]any {
	t.Helper()
	p, cfg := dynamicsCrashFixture(t, leaseNS, 0)
	probe := dynamicsCrashReadyProbe(t, p, cfg)
	p.accept(t)
	events := len(p.rows(t, "event"))
	if q := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad; q.Count != 1 {
		t.Fatalf("fixture did not queue one update: %d", q.Count)
	}
	held, killedAt, early := dynamicsCrashKill(t, p, cfg, events, role, probe)
	time.Sleep(time.Duration(lateNS))
	late := dynamicsCrashDrain(t, p, cfg)
	after := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad
	entry, err := p.admin.Get(testCtx, colJobs, scopeA, dynamicsEntryID(scopeA, held.Head+1))
	dynamicsRebindExpect(t, err, nil, "entry row")
	applied := len(p.rows(t, "event")) - events
	row := map[string]any{"killed_in": role, "lease_ns": leaseNS, "max_wait_ns": cfg.Limits.MaxWaitNS, "drain_delay_after_lease_ns": lateNS, "lease_left_at_kill_ns": held.LeaseUntilNS - killedAt,
		"early_drain": early, "late_drain": late, "applied_events": applied, "withheld_after": after.Withheld,
		"lease_generation_before": held.LeaseGeneration, "lease_generation_after": after.LeaseGeneration,
		"entry_status": entry.Status, "entry_reason": entry.DynamicsLoad.Reason, "entry_attempts": entry.DynamicsLoad.Attempts}
	if lateNS == 0 {
		if late != "ok" || after.Count != 0 || after.Withheld || after.LeaseGeneration <= held.LeaseGeneration || applied != 1 || entry.Status != JobStatusDone || entry.DynamicsLoad.Attempts != 2 {
			t.Fatalf("recovery inside the wait limit: %v %+v", row, after)
		}
		readonly, token := dynamicsRefreshReader(t, p, cfg, false)
		dynamicsAssertRefreshUnchanged(t, p, readonly, token, true)
		published := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad.PublicationGeneration
		if published < 1 {
			t.Fatal("recovered update was not published")
		}
		row["published_generation"] = published
		return row
	}
	if after.Count != 0 || !after.Withheld || applied != 0 || late == "ok" || entry.Status != JobStatusFailed || entry.DynamicsLoad.Reason != "queue_wait_exhausted" || entry.DynamicsLoad.Attempts != 1 {
		t.Fatalf("drain after the wait limit did not fail closed: %v %+v", row, after)
	}
	// The failed entry is terminal: repair releases the hold and nothing is applied later.
	dynamicsRebindExpect(t, p.worker.RepairDynamicsPublication(testCtx, p.workerToken, scopeA), nil, "repair")
	row["drain_after_repair"] = dynamicsCrashDrain(t, p, cfg)
	repaired := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad
	if repaired.Withheld || repaired.Count != 0 || len(p.rows(t, "event")) != events {
		t.Fatalf("repair after a failed crash entry: %+v", repaired)
	}
	row["withheld_after_repair"] = repaired.Withheld
	return row
}

// dynamicsCrashFullQueue fills the queue with four updates on one trace and drains
// it with new worker processes; with crash, the first worker dies inside its apply
// transaction and an admission is tried while its lease is held.
func dynamicsCrashFullQueue(t *testing.T, crash bool, inject string) map[string]any {
	t.Helper()
	// The wait limit leaves room for the dead lease plus several drain processes on a
	// slow race runner; this test is about the full queue, not the wait limit.
	p, cfg := dynamicsCrashFixture(t, int64(2*time.Second), int64(30*time.Second))
	var probe func() dynamicsCrashProbeReport
	if crash {
		probe = dynamicsCrashReadyProbe(t, p, cfg)
	}
	p.accept(t)
	for i := 1; i < int(cfg.Limits.QueueCountLimit); i++ {
		p.in.EventID = fmt.Sprintf("crash-load-%d", i)
		p.accept(t)
	}
	events := len(p.rows(t, "event"))
	if q := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad; q.Count != cfg.Limits.QueueCountLimit {
		t.Fatalf("queue not full: %d", q.Count)
	}
	out := map[string]any{"queue_limit": cfg.Limits.QueueCountLimit, "batch_limit": cfg.Limits.BatchLimit}
	if crash {
		dynamicsCrashKill(t, p, cfg, events, "apply", probe)
		p.in.EventID = "crash-load-overflow"
		_, err := p.checker.RecordMemoryOutcome(testCtx, p.checkerToken, p.in)
		if !errors.Is(err, ErrDynamicsQueueFull) {
			t.Fatal("admission while full and the dead lease held:", err)
		}
		out["admission_while_held"] = err.Error()
	}
	rounds := dynamicsCrashDrainQueue(t, p, cfg, inject)
	var drains []string
	for _, round := range rounds {
		drains = append(drains, round.Result)
	}
	q := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad
	done := 0
	for i := int64(1); i <= q.Head; i++ {
		entry, err := p.admin.Get(testCtx, colJobs, scopeA, dynamicsEntryID(scopeA, i))
		dynamicsRebindExpect(t, err, nil, "entry row")
		if entry.Status == JobStatusDone {
			done++
		}
	}
	out["drains"], out["events_added"], out["entries_done"] = drains, len(p.rows(t, "event"))-events, done
	out["rounds"] = rounds
	out["count_after"], out["head_after"], out["withheld_after"], out["published_generation"] = q.Count, q.Head, q.Withheld, q.PublicationGeneration
	return out
}

// A committed final apply may still owe publication. Stay within the original
// four rounds, and require an error-free round that advances publication after
// the queue becomes empty; an earlier prefix's generation is not completion.
func dynamicsCrashDrainQueue(t *testing.T, p *nativePGFixture, cfg DynamicsLoadConfig, inject string) []dynamicsCrashDrainReport {
	t.Helper()
	var rounds []dynamicsCrashDrainReport
	for round := 0; round < 4; round++ {
		before := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad.PublicationGeneration
		report := dynamicsCrashDrainRound(t, p, cfg, inject)
		if report.Result != "ok" && !((report.Result == ErrUnavailable.Error() || report.Result == context.DeadlineExceeded.Error()) && report.DeadlineExceeded) {
			t.Fatalf("unexpected drain failure: %+v", report)
		}
		rounds = append(rounds, report)
		q := dynamicsRebindCoordinator(t, p.admin).DynamicsLoad
		if report.Result == "ok" && q.Count == 0 && q.PublicationGeneration > before {
			return rounds
		}
	}
	t.Fatalf("queue publication did not complete within four rounds: %+v", rounds)
	return nil
}

// A full queue when the worker dies inside its first apply: a new admission is
// refused as queue full while the dead lease is held, and after the lease new
// processes finish all four entries in order with no hold. The four updates share
// one trace, so native duplicate suppression applies; the crash run must add the
// same native events as an uncrashed run of the same plan.
func TestDynamicsWorkerProcessCrashUnderFullQueuePG(t *testing.T) {
	report := map[string]any{"protocol": "sys05-b-worker-crash-full-queue-v1"}
	for _, crash := range []bool{false, true} {
		name := map[bool]string{false: "no_crash", true: "crash_in_first_apply"}[crash]
		t.Run(name, func(t *testing.T) { report[name] = dynamicsCrashFullQueue(t, crash, "") })
	}
	out, err := json.Marshal(report)
	dynamicsRebindExpect(t, err, nil, "report")
	t.Logf("%s", out)
	base, ok := report["no_crash"].(map[string]any)
	run, ran := report["crash_in_first_apply"].(map[string]any)
	if !ok || !ran {
		// Subtests without PostgreSQL skip; a failed subtest has already failed this test.
		t.Skip("a subtest produced no report")
	}
	for _, r := range []map[string]any{base, run} {
		if r["count_after"] != int64(0) || r["head_after"] != int64(4) || r["entries_done"] != 4 || r["withheld_after"] != false || r["published_generation"].(int64) < 1 {
			t.Fatalf("full queue did not finish cleanly: %s", out)
		}
	}
	if run["events_added"] != base["events_added"] {
		t.Fatalf("crash changed the native events: %s", out)
	}
}

func TestDynamicsWorkerPublishesAfterFinalApplyDeadlinePG(t *testing.T) {
	for _, mode := range []string{"batch", "final"} {
		t.Run(mode, func(t *testing.T) { dynamicsAssertPublicationAfterDeadline(t, mode) })
	}
}

func dynamicsAssertPublicationAfterDeadline(t *testing.T, mode string) {
	t.Helper()
	report := dynamicsCrashFullQueue(t, false, mode)
	rounds := report["rounds"].([]dynamicsCrashDrainReport)
	t.Logf("publication after committed apply deadline: %+v", report)
	injectedFinalApply := false
	for _, round := range rounds {
		if round.InjectedAfterCommit && round.InjectedHead == 4 && round.DeadlineExceeded {
			injectedFinalApply = true
			if report["published_generation"].(int64) <= round.InjectedGeneration {
				t.Fatal("final committed apply was not followed by a new publication")
			}
			if mode == "final" && round.InjectedGeneration < 1 {
				t.Fatal("final-only fixture did not preserve an earlier prefix publication")
			}
		}
	}
	if len(rounds) < 2 || len(rounds) > 4 || !injectedFinalApply || rounds[len(rounds)-1].Result != "ok" ||
		report["count_after"] != int64(0) || report["head_after"] != int64(4) || report["entries_done"] != 4 ||
		report["events_added"] != 1 || report["withheld_after"] != false || report["published_generation"].(int64) < 1 {
		t.Fatalf("committed queue must publish within the existing four rounds: %+v", report)
	}
}
