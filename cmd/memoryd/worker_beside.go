package main

import (
	"context"

	"github.com/FelixBaek/arkism/internal/memory"
)

// beside lists the jobs that wait for another server: a model that writes a wiki page, the
// receivers of webhooks. Each has a loop of its own next to the worker's rounds, so indexing
// and the maintenance steps never wait for it.
func (w *daemonWorkerStep) beside() []func(context.Context) {
	if w.recovery {
		return nil
	}
	jobs := []func(context.Context){w.wikiBuilds}
	webhooks := w.service.NewWebhookSender(w.token)
	for range memory.WebhookLanes {
		jobs = append(jobs, func(ctx context.Context) { drainWorkerJobs(ctx, workerDrainBudget, webhooks.SendNext) })
	}
	return jobs
}

// wikiBuilds writes the wiki drafts people asked for, one build at a time.
func (w *daemonWorkerStep) wikiBuilds(ctx context.Context) {
	drainWorkerJobs(ctx, workerDrainBudget, func(ctx context.Context) error { return w.service.RunWaitingWikiJob(ctx, w.token) })
}
