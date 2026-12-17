package memory

// One runner per scope: besides the job lease, a dream holds a per-scope lock for its whole run. On
// Postgres it is a session advisory lock (pg_try_advisory_lock), so a second worker process, a lease
// that expired under a slow run, or a one-shot memoryd -consolidate never runs the same scope's dream
// at the same time. A store without one falls back to a lock inside this process.

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// errDreamBusy: another runner holds the scope's dream; the caller skips this run.
var errDreamBusy = errors.New("dream: another runner holds this scope")

// dreamLocker is a store that can hold one scope's dream across processes.
type dreamLocker interface {
	TryLockDream(context.Context, Scope) (release func(), ok bool, err error)
}

// dreamLocks is the in-process fallback: one mutex per scope's dream job.
var dreamLocks sync.Map

// TryLockDream takes the scope's dream lock on its own pooled session and keeps it until release.
func (p *Postgres) TryLockDream(ctx context.Context, scope Scope) (func(), bool, error) {
	if checkScope(scope) != nil {
		return nil, false, ErrInvalid
	}
	return p.tryAdvisoryLock(ctx, "arkism.dream:"+dreamJobID(scope))
}

// tryAdvisoryLock takes a session advisory lock on key on its own pooled session and keeps it
// until release; ok is false while another session holds it.
func (p *Postgres) tryAdvisoryLock(ctx context.Context, key string) (func(), bool, error) {
	if p.pool == nil {
		return nil, false, ErrInvalid
	}
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return nil, false, ErrUnavailable
	}
	var ok bool
	if err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,0))`, key).Scan(&ok); err != nil {
		_ = conn.Hijack().Close(context.WithoutCancel(ctx)) // a cancelled call may still hold the session lock
		return nil, false, ErrUnavailable
	}
	if !ok {
		conn.Release()
		return nil, false, nil
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(cleanup, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, key).Scan(&released); err != nil || !released {
			_ = conn.Hijack().Close(cleanup) // closing the session drops the lock
			return
		}
		conn.Release()
	}
	return release, true, nil
}

// lockDream takes the scope's dream lock; errDreamBusy when another runner holds it.
func (s *Service) lockDream(ctx context.Context, scope Scope) (func(), error) {
	if locker, ok := s.Repo.(dreamLocker); ok {
		release, held, err := locker.TryLockDream(ctx, scope)
		if err != nil {
			return nil, err
		}
		if !held {
			return nil, errDreamBusy
		}
		return release, nil
	}
	m, _ := dreamLocks.LoadOrStore(dreamJobID(scope), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, errDreamBusy
	}
	return mu.Unlock, nil
}

// withDreamLock runs fn while holding the scope's dream lock. A held lock is logged and returned as
// errDreamBusy without running fn.
func (s *Service) withDreamLock(ctx context.Context, scope Scope, fn func() error) error {
	release, err := s.lockDream(ctx, scope)
	if errors.Is(err, errDreamBusy) {
		slog.Info("dream skipped: another runner holds this scope", "scope", dreamJobID(scope))
	}
	if err != nil {
		return err
	}
	defer release()
	return fn()
}
