package memory

import (
	"context"
	"errors"
	"time"
)

// Jobs not run through ClaimJob take their lease in their own run (a file
// extraction under its uploader's token, a wiki build). ClaimJob reclaims an
// expired lease of its own kinds on the next claim; nothing reclaimed these, so
// a run that died (process restart, cancelled request, a call that never
// returned) left its job "running" with a lapsed lease for good.
var leaseReclaimKinds = []string{fileExtractJobKind, wikiJobKind}

const (
	// leaseReclaimGrace leaves a run whose last save just missed its lease a
	// moment to renew it before the sweep settles the job.
	leaseReclaimGrace = time.Minute
	leaseReclaimLimit = 100
	// jobLeaseExpired is the error code a reclaimed job keeps.
	jobLeaseExpired = "lease_expired"
)

var errLeaseReclaimSkipped = errors.New("lease reclaim skipped")

// expiredLeaseLister is the cross-scope read the sweep needs (Postgres).
type expiredLeaseLister interface {
	ExpiredJobLeases(ctx context.Context, kinds []string, before time.Time, limit int) ([]Record, error)
}

// releaseExpiredLease settles a job whose lease lapsed. A wiki build goes back
// to pending while it has attempts left and fails after wikiMaxAttempts. A
// file extraction cannot be resumed by the worker (it runs as its uploader),
// so it is failed at the chunk it reached, which its owner's run resumes; one
// waiting on a provider batch goes back to waiting so the worker's batch resume
// picks it up again. It reports whether r is a job it settles.
func releaseExpiredLease(r *Record, now time.Time) bool {
	switch {
	case r.Kind == wikiJobKind && wikiJobOf(*r) != nil:
		job := *wikiJobOf(*r)
		job.Error = jobLeaseExpired
		r.Status = JobStatusPending
		if r.Attempts >= wikiMaxAttempts {
			r.Status, job.FinishedAt = JobStatusFailed, &now
		}
		r.Wiki = &WikiRecord{Job: &job}
	case r.Kind == fileExtractJobKind && r.FileExtract != nil:
		if r.FileExtract.Batch != nil {
			r.Status, r.FileExtract.Error = JobStatusRetry, extractBatchPending
		} else {
			r.Status, r.FileExtract.Error = JobStatusFailed, jobLeaseExpired
		}
	default:
		return false
	}
	r.LeaseToken, r.LeaseUntil, r.UpdatedAt = "", time.Time{}, now
	return true
}

// ReclaimExpiredJobLeases settles the file extraction and wiki build jobs
// whose run lost its lease, and returns how many it settled. Each job is
// rechecked under its revision, so a run that renewed its lease meanwhile
// keeps it.
func (s *Service) ReclaimExpiredJobLeases(ctx context.Context) (int, error) {
	lister, ok := s.Repo.(expiredLeaseLister)
	if !ok {
		return 0, nil
	}
	now := time.Now().UTC()
	cutoff := now.Add(-leaseReclaimGrace)
	rows, err := lister.ExpiredJobLeases(ctx, leaseReclaimKinds, cutoff, leaseReclaimLimit)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, row := range rows {
		err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			cur, err := tx.Get(ctx, colJobs, row.Scope, row.ID)
			if err != nil {
				return err
			}
			if cur.Status != JobStatusRunning || cur.Revision != row.Revision || cur.LeaseToken != row.LeaseToken || cur.LeaseUntil.After(cutoff) {
				return errLeaseReclaimSkipped
			}
			if !releaseExpiredLease(&cur, now) {
				return errLeaseReclaimSkipped
			}
			prev := cur.Revision
			cur.Revision++
			return tx.Replace(ctx, colJobs, cur, prev)
		})
		switch {
		case err == nil:
			n++
		case errors.Is(err, errLeaseReclaimSkipped), errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict):
		default:
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return n, firstErr
}

// ExpiredJobLeases lists running jobs of kinds across scopes whose lease ended
// at or before before, oldest lease first.
func (p *Postgres) ExpiredJobLeases(ctx context.Context, kinds []string, before time.Time, limit int) ([]Record, error) {
	if len(kinds) == 0 || limit <= 0 {
		return nil, ErrInvalid
	}
	return p.jobRows(ctx, `SELECT payload FROM memory_records WHERE collection='jobs' AND kind=ANY($1::text[]) AND status=$2 AND lease_until<=$3 ORDER BY lease_until,id LIMIT $4`, kinds, JobStatusRunning, before.UTC(), limit)
}

// jobRows decodes the payloads of a query that reads jobs across scopes.
func (p *Postgres) jobRows(ctx context.Context, query string, args ...any) ([]Record, error) {
	rows, e := p.q().Query(ctx, query, args...)
	if e != nil {
		return nil, pgErr(e)
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, ErrUnavailable
		}
		r, e := pgDecode(b)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, pgErr(rows.Err())
}
