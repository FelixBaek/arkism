package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/FelixBaek/arkism/internal/host/desktopcontrol"
	"github.com/FelixBaek/arkism/internal/memory"
)

func serveDaemon(ctx context.Context, svc *memory.Service, cfg daemonOptions) error {
	role := "server"
	if cfg.Worker {
		role = "worker"
	}
	control, err := desktopcontrol.FromEnvironment(role, os.Stdin, os.Stdout)
	if err != nil {
		return err
	}
	if cfg.Worker {
		return serveDaemonWorker(ctx, svc, cfg, control)
	}
	return serveDaemonHTTP(ctx, svc, cfg, control)
}

func serveDaemonHTTP(ctx context.Context, svc *memory.Service, cfg daemonOptions, control *desktopcontrol.Controller) error {
	handler := memory.Handler(svc)
	if cfg.Recovery {
		if svc.Public != nil {
			return daemonUsageError{"recovery mode is local only: turn ARKISM_PUBLIC off"}
		}
		handler = memory.RecoveryHandler(svc)
	}
	server := &http.Server{Addr: cfg.Listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return during("the listen address", err, "-listen")
	}
	secured, err := publicListener(svc.Public, listener)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	listener = secured
	background, err := newDaemonDynamicsBackground(ctx, svc, cfg, control)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	slog.Info("memory API starting", "address", listener.Addr().String(), "recovery", cfg.Recovery)
	return serveMemoryServer(ctx, server, listener, control, background)
}

type daemonWorkerStep struct {
	service                  *memory.Service
	token                    string
	recovery, noAgentRuntime bool
	noBackups                bool
	expiryScope              memory.Scope
	expiryDays               int
	nextSweep, nextWatch     time.Time
	nextDeriveSeed           time.Time
	nextBatchResume          time.Time
	nextLeaseSweep           time.Time
	nextEvaluationSettle     time.Time
	nextConnectorSync        time.Time
	nextBackupExpiry         time.Time
	nextFileCleanup          time.Time
	nextArchiveKeep          time.Time
	cleanedFiles             string // where the file cleanup goes on
}

func serveDaemonWorker(ctx context.Context, svc *memory.Service, cfg daemonOptions, control *desktopcontrol.Controller) error {
	token := os.Getenv("MEMORY_WORKER_TOKEN")
	if token == "" {
		return daemonUsageError{"MEMORY_WORKER_TOKEN is not set; the worker needs a service token (guide/server.md)"}
	}
	scope, days, err := candidateSweepConfig()
	if err != nil {
		return during("the candidate expiry settings", err, "MEMORY_CANDIDATE_EXPIRY_SCOPE", "MEMORY_CANDIDATE_EXPIRY_DAYS")
	}
	worker := &daemonWorkerStep{service: svc, token: token, recovery: cfg.Recovery, noAgentRuntime: privacyNoAgentRuntime(),
		noBackups: os.Getenv("MEMORY_PRIVACY_NO_BACKUPS") == "true", expiryScope: scope, expiryDays: days}
	interval := 2 * time.Second
	if cfg.dynamicsPlan != nil {
		interval = time.Duration(cfg.dynamicsPlan.config.Limits.PollIntervalNS)
	}
	return runMemoryWorker(ctx, control, interval, worker.run, worker.beside()...)
}

// privacyNoAgentRuntime: the worker finishes a deletion itself unless the deployment says an
// external agent runtime records that step (MEMORY_PRIVACY_NO_AGENT_RUNTIME=false). Waiting by
// default left a deleted source's text in the database on every server installed by hand.
func privacyNoAgentRuntime() bool { return envSwitch("MEMORY_PRIVACY_NO_AGENT_RUNTIME", true) }

func (w *daemonWorkerStep) run(ctx context.Context) {
	op, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if w.noAgentRuntime {
		if _, err := w.service.RunPrivacyRuntimeStep(op, w.token); err != nil && !errors.Is(err, memory.ErrNotFound) {
			slog.Warn("privacy runtime step deferred")
		}
	}
	if !w.recovery && w.expiryDays > 0 && time.Now().After(w.nextSweep) {
		if err := sweepCandidates(op, w.service, w.token, w.expiryScope, w.expiryDays); err != nil {
			slog.Warn("candidate expiry deferred; check scoped expiry permission")
		}
		w.nextSweep = time.Now().Add(time.Hour)
	}
	// Skill watches roll a worse applied version back even when nobody opens the skill.
	if !w.recovery && time.Now().After(w.nextWatch) {
		if _, err := w.service.RunSkillWatches(op, w.token); err != nil {
			slog.Warn("skill watch check deferred; retried next hour")
		}
		w.nextWatch = time.Now().Add(time.Hour)
	}
	// The derive scheduler (MEMORY_DERIVE_SCHEDULE=on) also covers scopes written before it ran.
	if !w.recovery && time.Now().After(w.nextDeriveSeed) {
		if _, err := w.service.SeedDeriveSchedules(op); err != nil {
			slog.Warn("derive schedule seed deferred; retried next hour")
		}
		w.nextDeriveSeed = time.Now().Add(time.Hour)
	}
	w.leaseSweep(op)
	w.evaluationSettle(op)
	// Extraction jobs waiting on a provider batch resume at start and hourly, without their owner's poll.
	if !w.recovery && time.Now().After(w.nextBatchResume) {
		if _, err := w.service.ResumeExtractBatches(op, w.token); err != nil {
			slog.Warn("extraction batch resume deferred; retried next hour")
		}
		w.nextBatchResume = time.Now().Add(time.Hour)
	}
	w.connectorPass(op)
	w.fileCleanup(op)
	w.archiveKeep(op)
	w.backupExpiry(op)
	slog.Debug("memory worker iteration")
	drainWorkerJobs(op, workerDrainBudget, func(ctx context.Context) error { return w.service.WorkOnce(ctx, w.token) })
}

// One round keeps claiming queued jobs for up to workerDrainBudget (and workerDrainJobs jobs) before the
// loop's pause. Claiming a single job per round capped the worker at one job per poll interval (2s), so a
// burst of approvals waited minutes for embeddings; an idle queue still pauses after its first empty claim.
// The budget stays at the poll interval so a desktop pause, which waits for the running round, is not held
// much longer than one slow job held it before.
const (
	workerDrainBudget = 2 * time.Second
	workerDrainJobs   = 256
)

// drainWorkerJobs calls work until the queue is empty (ErrNotFound), a job fails, the budget is spent or
// the round's context ends. It returns how many calls found work.
func drainWorkerJobs(ctx context.Context, budget time.Duration, work func(context.Context) error) int {
	until := time.Now().Add(budget)
	for n := 0; n < workerDrainJobs; n++ {
		if err := work(ctx); err != nil {
			if !errors.Is(err, memory.ErrNotFound) {
				slog.Warn("memory job deferred; see scoped job status")
			}
			return n
		}
		if ctx.Err() != nil || !time.Now().Before(until) {
			return n + 1
		}
	}
	return workerDrainJobs
}

// leaseSweep settles, once a minute, file extractions and wiki builds whose run died and
// left them "running" with a lapsed lease.
func (w *daemonWorkerStep) leaseSweep(op context.Context) {
	if w.recovery || time.Now().Before(w.nextLeaseSweep) {
		return
	}
	if _, err := w.service.ReclaimExpiredJobLeases(op); err != nil {
		slog.Warn("expired job lease sweep deferred; retried next minute")
	}
	w.nextLeaseSweep = time.Now().Add(time.Minute)
}

// evaluationSettle cancels, at start and hourly, the waiting evaluation records of memories that
// were changed or deleted since.
func (w *daemonWorkerStep) evaluationSettle(op context.Context) {
	if w.recovery || time.Now().Before(w.nextEvaluationSettle) {
		return
	}
	if _, err := w.service.SettleMemoryEvaluations(op); err != nil {
		slog.Warn("memory evaluation settling deferred; retried next hour")
	}
	w.nextEvaluationSettle = time.Now().Add(time.Hour)
}

// fileCleanup removes, at start and hourly, the stored files that nothing uses any more: a deleted space
// leaves its attachments. One page a round, so a large space does not hold up the other jobs.
func (w *daemonWorkerStep) fileCleanup(op context.Context) {
	if w.recovery || time.Now().Before(w.nextFileCleanup) {
		return
	}
	next, err := w.service.CollectReleasedBlobs(op, w.token, w.cleanedFiles)
	if err != nil {
		slog.Warn("some stored files of deleted records are still there; retried next hour")
	}
	if w.cleanedFiles = next; next == "" {
		w.nextFileCleanup = time.Now().Add(time.Hour)
	}
}

// archiveKeep keeps, at start and hourly, the conversations that active memories come from.
func (w *daemonWorkerStep) archiveKeep(op context.Context) {
	if w.recovery || time.Now().Before(w.nextArchiveKeep) {
		return
	}
	if _, err := w.service.KeepCitedArchives(op); err != nil {
		slog.Warn("conversations of memories not all kept; retried next hour")
	}
	w.nextArchiveKeep = time.Now().Add(time.Hour)
}

// backupExpiry completes, at start and hourly, the deletions that wait until no backup holds the deleted
// text any more, where the owner says there are no backups (MEMORY_PRIVACY_NO_BACKUPS=true). Everywhere
// else `arkism backup-retention` or memoryd --privacy-backup-expiry names the oldest backup that is left.
func (w *daemonWorkerStep) backupExpiry(op context.Context) {
	if !w.noBackups || w.recovery || time.Now().Before(w.nextBackupExpiry) {
		return
	}
	n, err := w.service.ExpirePrivacyBackups(op, w.token, time.Now())
	if err != nil {
		slog.Warn("a deletion that waits for backups to expire is not complete; retried next hour")
	}
	if n == 0 || err != nil { // else more may wait: the next round looks again
		w.nextBackupExpiry = time.Now().Add(time.Hour)
	}
}

// connectorPass gives the connectors whose schedule is on (MEMORY_CONNECTOR_SYNC=on) a turn every
// five minutes, and the next one sooner while they have work: once the other jobs had as much time.
func (w *daemonWorkerStep) connectorPass(op context.Context) {
	if w.recovery || time.Now().Before(w.nextConnectorSync) {
		return
	}
	start, pause := time.Now(), 5*time.Minute
	n, err := w.service.RunConnectorSyncs(op, w.token)
	if err != nil {
		slog.Warn("connector sync deferred; retried in five minutes")
	}
	if n > 0 {
		pause = time.Since(start)
	}
	w.nextConnectorSync = time.Now().Add(pause)
}
