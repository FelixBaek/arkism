package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// waitFor polls until ok or fails after five seconds.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// A job beside the rounds may wait minutes for another server. The rounds (indexing, maintenance)
// go on meanwhile, and the worker ends only when that job has.
func TestWorkerRoundsGoOnWhileAJobBesideThemWaits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var rounds, beside atomic.Int32
	go func() {
		done <- runMemoryWorker(ctx, nil, time.Millisecond, func(context.Context) { rounds.Add(1) }, func(context.Context) {
			if beside.Add(1) == 1 {
				close(started)
				<-release
			}
		})
	}()
	<-started
	seen := rounds.Load()
	waitFor(t, "the rounds waited for the job beside them", func() bool { return rounds.Load() > seen+3 })
	if beside.Load() != 1 {
		t.Fatal("a job started again while it was running")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("the worker ended while a job was still running")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestWorkerPauseWaitsForAJobBesideTheRounds(t *testing.T) {
	f := newMemoryControlFixture(t, "worker")
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- runMemoryWorker(context.Background(), f.control, time.Hour, func(context.Context) {}, func(context.Context) { close(started); <-release })
	}()
	f.receive("ready")
	<-started
	f.request(1, "pause", 0)
	f.receive("busy")
	close(release)
	waitFor(t, "the finished job kept the worker busy", func() bool {
		idle, err := f.control.Admission().Pause(90)
		if err != nil {
			t.Fatal(err)
		}
		return idle && f.control.Admission().Resume(90) == nil
	})
	f.request(2, "pause", 0)
	f.receive("idle")
	f.request(3, "stop", 2)
	f.receive("stopped")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryWorkerRunsNothingBesideItsRounds(t *testing.T) {
	if n := len((&daemonWorkerStep{recovery: true}).beside()); n != 0 {
		t.Fatalf("%d jobs beside a recovery worker", n)
	}
	if n := len((&daemonWorkerStep{}).beside()); n != 1+memory.WebhookLanes {
		t.Fatalf("%d jobs beside an ordinary worker, want the wiki builds and the webhook lanes", n)
	}
}
