package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

func TestDrainWorkerJobsRunsQueuedJobsInOneRound(t *testing.T) {
	calls := 0
	got := drainWorkerJobs(context.Background(), time.Minute, func(context.Context) error {
		calls++
		if calls > 3 {
			return memory.ErrNotFound
		}
		return nil
	})
	if got != 3 || calls != 4 {
		t.Fatal("queued jobs not drained in one round", got, calls)
	}
}

func TestDrainWorkerJobsStopsAtFailureBudgetAndCap(t *testing.T) {
	calls := 0
	if got := drainWorkerJobs(context.Background(), time.Minute, func(context.Context) error { calls++; return errors.New("job failed") }); got != 0 || calls != 1 {
		t.Fatal("a failing job must end the round", got, calls)
	}
	calls = 0
	if got := drainWorkerJobs(context.Background(), 0, func(context.Context) error { calls++; return nil }); got != 1 || calls != 1 {
		t.Fatal("a spent budget must end the round after the job it ran", got, calls)
	}
	if got := drainWorkerJobs(context.Background(), time.Minute, func(context.Context) error { return nil }); got != workerDrainJobs {
		t.Fatal("a round must stop at the job cap", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls = 0
	if got := drainWorkerJobs(ctx, time.Minute, func(context.Context) error { calls++; cancel(); return nil }); got != 1 || calls != 1 {
		t.Fatal("a cancelled round must stop", got, calls)
	}
}
