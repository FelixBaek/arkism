package main

import "context"

// beside lists the jobs that wait minutes for another server. Each has a loop of its own
// next to the worker's rounds, so indexing and the maintenance steps never wait for it.
func (w *daemonWorkerStep) beside() []func(context.Context) {
	if w.recovery {
		return nil
	}
	return []func(context.Context){w.wikiBuilds}
}

// wikiBuilds writes the wiki drafts people asked for, one build at a time.
func (w *daemonWorkerStep) wikiBuilds(ctx context.Context) {
	drainWorkerJobs(ctx, workerDrainBudget, func(ctx context.Context) error { return w.service.RunWaitingWikiJob(ctx, w.token) })
}
