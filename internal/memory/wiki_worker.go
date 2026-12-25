package memory

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const (
	// wikiWaitingLimit is how many waiting builds one look at the queue reads.
	wikiWaitingLimit = 20
	// wikiDeniedWait: a build the worker may not run is looked at again this much later.
	wikiDeniedWait = time.Hour
)

// waitingWikiJobLister is the cross-scope read the worker needs (Postgres).
type waitingWikiJobLister interface {
	WaitingWikiJobs(ctx context.Context, now time.Time, limit int) ([]Record, error)
}

// RunWaitingWikiJob runs, with the worker's token, the oldest wiki build that waits in any
// space; ErrNotFound means none does. The model calls take minutes, so the worker runs this
// beside its rounds (cmd/memoryd). RunWikiJob takes the lease, so a build a person starts at
// the same time still runs once. Without a server model the builds wait.
func (s *Service) RunWaitingWikiJob(ctx context.Context, workerToken string) (result error) {
	defer func() {
		if recover() != nil {
			result = ErrUnavailable // the job's lease ends by itself, and the attempt counts
		}
	}()
	lister, ok := s.Repo.(waitingWikiJobLister)
	if !ok || s.Wiki == nil {
		return ErrNotFound
	}
	jobs, err := lister.WaitingWikiJobs(ctx, time.Now().UTC(), wikiWaitingLimit)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return ErrNotFound
	}
	if err := s.CheckRestorePublication(ctx); err != nil {
		return err
	}
	for _, r := range jobs {
		_, err := s.RunWikiJob(ctx, workerToken, r.Scope, r.ID)
		if errors.Is(err, ErrConflict) {
			continue // somebody else runs it
		}
		if errors.Is(err, ErrDenied) {
			slog.Warn("wiki build waits: the worker may not write wiki pages in this space (guide/server.md)", "job", r.ID)
			if err = s.postponeWikiJob(ctx, r, wikiDeniedWait); err != nil {
				return err
			}
			continue
		}
		return err
	}
	return ErrNotFound
}

// postponeWikiJob keeps a waiting job out of the worker's queue for wait. A person can still run it.
func (s *Service) postponeWikiJob(ctx context.Context, r Record, wait time.Duration) error {
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colJobs, r.Scope, r.ID)
		if err != nil || cur.Revision != r.Revision {
			return err // gone, or changed meanwhile: the next look decides
		}
		now := time.Now().UTC()
		at := now.Add(wait)
		cur.RunAt, cur.UpdatedAt = &at, now
		cur.Revision++
		return tx.Replace(ctx, colJobs, cur, r.Revision)
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

// WaitingWikiJobs lists the wiki builds across scopes that are due, the longest untouched first.
func (p *Postgres) WaitingWikiJobs(ctx context.Context, now time.Time, limit int) ([]Record, error) {
	return p.jobRows(ctx, `SELECT payload FROM memory_records WHERE collection='jobs' AND kind=$1 AND status IN ('pending','retry') AND (run_at IS NULL OR run_at<=$2) ORDER BY updated_at,id LIMIT $3`, wikiJobKind, now.UTC(), limit)
}
