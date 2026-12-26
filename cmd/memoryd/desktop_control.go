package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/host/desktopcontrol"
	"github.com/FelixBaek/arkism/internal/memory"
)

func memoryWorkerRound(ctx context.Context, gate *desktopcontrol.Gate, round func(context.Context)) bool {
	if gate == nil {
		round(ctx)
		return true
	}
	release, err := gate.Enter(desktopcontrol.Round)
	if err != nil {
		return false
	}
	defer release()
	round(ctx)
	return true
}

func memoryWorkerLoop(ctx context.Context, gate *desktopcontrol.Gate, stop <-chan struct{}, interval time.Duration, round func(context.Context)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		default:
		}
		memoryWorkerRound(ctx, gate, round)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// The admission covers the entire privacy/WorkOnce round, including its deferred
// FinishJob. Idle timer waits are not active work and can be stopped immediately.
// Each beside runs in a loop of its own next to round, under the same admission and
// stop: the worker ends when all of them have.
func runMemoryWorker(ctx context.Context, control *desktopcontrol.Controller, interval time.Duration, round func(context.Context), beside ...func(context.Context)) error {
	loops := func(gate *desktopcontrol.Gate, stop <-chan struct{}) {
		var running sync.WaitGroup
		for _, work := range beside {
			running.Go(func() { memoryWorkerLoop(ctx, gate, stop, interval, work) })
		}
		memoryWorkerLoop(ctx, gate, stop, interval, round)
		running.Wait()
	}
	if control == nil {
		loops(nil, nil)
		return nil
	}
	stop, done := make(chan struct{}), make(chan struct{})
	shutdown := func(ctx context.Context) error {
		close(stop)
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return desktopcontrol.ErrTimeout
		}
	}
	if err := control.Start(shutdown); err != nil {
		return err
	}
	loops(control.Admission(), stop)
	close(done)
	if control.Requested() {
		return control.AwaitShutdown()
	}
	return ctx.Err()
}

func serveMemoryServer(ctx context.Context, server *http.Server, listener net.Listener, control *desktopcontrol.Controller, backgrounds ...*memoryServerBackground) (result error) {
	background := firstMemoryServerBackground(backgrounds)
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		result = errors.Join(result, background.stop(stop))
	}()
	if control != nil {
		// Both the outer request and the actual mux work inside TimeoutHandler
		// retain admission; a timed-out response is not proof of idle model work.
		server.Handler = memory.WithRequestWork(server.Handler, control.Admission().Middleware)
		if err := control.Start(func(ctx context.Context) error {
			if err := shutdownMemoryServer(ctx, server, background); err != nil {
				return desktopcontrol.ErrStop
			}
			return nil
		}); err != nil {
			return errors.Join(err, listener.Close())
		}
	}
	background.start()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = shutdownMemoryServer(shutdown, server, background)
		case <-done:
		}
	}()
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	if control != nil && control.Requested() {
		// Serve returns before Shutdown's final result/receipt is accounted for.
		return errors.Join(err, control.AwaitShutdown())
	}
	return err
}

// A background producer starts only after control has registered its synchronous
// stop callback. The nil producer preserves the existing server lifecycle.
type memoryServerBackground struct {
	stopMu      sync.Mutex
	stopFailure error
	startWork   func()
	stopWork    func(context.Context) error
}

func firstMemoryServerBackground(backgrounds []*memoryServerBackground) *memoryServerBackground {
	if len(backgrounds) > 0 {
		return backgrounds[0]
	}
	return nil
}
func (b *memoryServerBackground) start() {
	if b != nil && b.startWork != nil {
		b.startWork()
	}
}
func (b *memoryServerBackground) stop(ctx context.Context) error {
	if b == nil || b.stopWork == nil {
		return nil
	}
	err := b.stopWork(ctx)
	b.stopMu.Lock()
	defer b.stopMu.Unlock()
	if b.stopFailure == nil {
		b.stopFailure = err
	}
	return b.stopFailure
}
func shutdownMemoryServer(ctx context.Context, server *http.Server, b *memoryServerBackground) error {
	backgroundErr := b.stop(ctx)
	return errors.Join(backgroundErr, server.Shutdown(ctx))
}
