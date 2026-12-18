package memory

import (
	"context"
	"testing"
	"time"
)

func insertLeasedJob(t *testing.T, p *Postgres, r Record) Record {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	r.Scope, r.Revision, r.CreatedAt, r.UpdatedAt = scopeA, 1, now, now
	if r.LeaseToken == "" && r.Status == JobStatusRunning {
		r.LeaseToken = "lease-" + r.ID
	}
	if e := p.Insert(testCtx, colJobs, r); e != nil {
		t.Fatal(e)
	}
	return r
}

// A run that died (restart, cancelled request, a call that never returned)
// left its file extraction or wiki build "running" with a lapsed lease for
// good; nothing but the owner's next run looked at it again.
func TestReclaimExpiredJobLeasesSettlesDeadRuns(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	now := time.Now().UTC()
	lapsed, live := now.Add(-2*leaseReclaimGrace), now.Add(time.Hour)
	wiki := func() *WikiRecord {
		return &WikiRecord{Job: &WikiJob{KnowledgeSourceID: "k", MaxTotalTokens: 1000, RequestedBy: "person"}}
	}
	extract := insertLeasedJob(t, p, Record{ID: "extract-dead", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: lapsed,
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}, {}}, Next: 1}})
	batch := insertLeasedJob(t, p, Record{ID: "extract-batch", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: lapsed,
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}}, Batch: &ExtractBatch{}}})
	held := insertLeasedJob(t, p, Record{ID: "extract-live", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: live,
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}}}})
	justLapsed := insertLeasedJob(t, p, Record{ID: "extract-grace", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: now.Add(-time.Second),
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}}}})
	retry := insertLeasedJob(t, p, Record{ID: "wiki-retry", Kind: wikiJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: lapsed, Wiki: wiki()})
	spent := insertLeasedJob(t, p, Record{ID: "wiki-spent", Kind: wikiJobKind, Status: JobStatusRunning, Attempts: wikiMaxAttempts, LeaseUntil: lapsed, Wiki: wiki()})
	// ClaimJob already reclaims its own kinds; the sweep leaves them to it.
	embedding := insertLeasedJob(t, p, Record{ID: "embedding-claim", Kind: "embedding", Status: JobStatusRunning, Attempts: 1, LeaseUntil: lapsed})

	n, err := f.svc.ReclaimExpiredJobLeases(testCtx)
	if err != nil || n != 4 {
		t.Fatalf("settled %d, %v", n, err)
	}
	get := func(r Record) Record {
		got, e := p.Get(testCtx, colJobs, scopeA, r.ID)
		if e != nil {
			t.Fatal(e)
		}
		return got
	}
	if got := get(extract); got.Status != JobStatusFailed || got.FileExtract.Error != jobLeaseExpired || got.FileExtract.Next != 1 || got.LeaseToken != "" || got.Revision != 2 {
		t.Fatalf("dead extraction: %s %+v", got.Status, got.FileExtract)
	}
	if got := get(batch); got.Status != JobStatusRetry || got.FileExtract.Error != extractBatchPending || got.FileExtract.Batch == nil {
		t.Fatalf("batch extraction must wait for the batch resume again: %s %+v", got.Status, got.FileExtract)
	}
	if got := get(retry); got.Status != JobStatusPending || wikiJobOf(got).Error != jobLeaseExpired || wikiJobOf(got).FinishedAt != nil {
		t.Fatalf("wiki with attempts left: %s %+v", got.Status, wikiJobOf(got))
	}
	if got := get(spent); got.Status != JobStatusFailed || wikiJobOf(got).Error != jobLeaseExpired || wikiJobOf(got).FinishedAt == nil {
		t.Fatalf("wiki out of attempts: %s %+v", got.Status, wikiJobOf(got))
	}
	for _, r := range []Record{held, justLapsed, embedding} {
		if got := get(r); got.Status != JobStatusRunning || got.LeaseToken != r.LeaseToken || got.Revision != 1 {
			t.Fatalf("%s must keep its lease: %s", r.ID, got.Status)
		}
	}
	// The settled view says why.
	if v := viewOperation(get(extract)); v.Status != JobStatusFailed || v.Error != jobLeaseExpired {
		t.Fatalf("operation view: %+v", v)
	}
	if n, err = f.svc.ReclaimExpiredJobLeases(testCtx); err != nil || n != 0 {
		t.Fatalf("second sweep settled %d, %v", n, err)
	}
}

// The sweep rechecks each row: a run that renewed its lease after the list
// was read keeps it.
func TestReclaimExpiredJobLeasesKeepsRenewedLease(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	r := insertLeasedJob(t, p, Record{ID: "extract-renewed", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: time.Now().UTC().Add(-time.Hour),
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}}}})
	rows, err := p.ExpiredJobLeases(testCtx, leaseReclaimKinds, time.Now().UTC(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("listed %d, %v", len(rows), err)
	}
	renewed := rows[0]
	renewed.LeaseUntil = time.Now().UTC().Add(fileExtractJobLease)
	renewed.Revision++
	if e := p.Replace(testCtx, colJobs, renewed, r.Revision); e != nil {
		t.Fatal(e)
	}
	if n, err := f.svc.ReclaimExpiredJobLeases(testCtx); err != nil || n != 0 {
		t.Fatalf("settled %d, %v", n, err)
	}
	if got, _ := p.Get(testCtx, colJobs, scopeA, r.ID); got.Status != JobStatusRunning || got.Revision != renewed.Revision {
		t.Fatalf("renewed lease lost: %s", got.Status)
	}
}

// A wiki build claimed again after every attempt lost its lease stops instead
// of starting one more run that may die the same way.
func TestRunWikiJobStopsAfterLapsedAttempts(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	r := insertLeasedJob(t, p, Record{ID: "wiki-lapsed", Kind: wikiJobKind, Status: JobStatusRunning, Attempts: wikiMaxAttempts, LeaseUntil: time.Now().UTC().Add(-time.Minute),
		Wiki: &WikiRecord{Job: &WikiJob{KnowledgeSourceID: "k", MaxTotalTokens: 1000, RequestedBy: "person"}}})
	got, err := f.svc.RunWikiJob(testCtx, f.human, scopeA, r.ID)
	if err != nil || got.Status != JobStatusFailed || got.Job.Error != jobLeaseExpired {
		t.Fatalf("lapsed wiki job: %+v %v", got, err)
	}
	if row, _ := p.Get(testCtx, colJobs, scopeA, r.ID); row.Attempts != wikiMaxAttempts || row.LeaseToken != "" {
		t.Fatalf("lapsed wiki job ran again: attempts %d", row.Attempts)
	}
}

// A run whose request was cancelled failed its chunk with the cancellation,
// and the failure save ran under the same dead context, so the job stayed
// "running". The failure must be saved anyway.
func TestFailExtractJobSavesAfterCancelledRequest(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	r := insertLeasedJob(t, p, Record{ID: "extract-cancelled", Kind: fileExtractJobKind, Status: JobStatusRunning, Attempts: 1, LeaseUntil: time.Now().UTC().Add(fileExtractJobLease),
		FileExtract: &FileExtractJob{Chunks: []FileExtractChunk{{}, {}}, Next: 1}})
	ctx, cancel := context.WithCancel(testCtx)
	cancel()
	saved, runErr, err := f.svc.failExtractJob(ctx, r, ctx.Err())
	if err != nil || runErr == nil || saved.Status != JobStatusFailed {
		t.Fatalf("failure not saved: %s %v %v", saved.Status, runErr, err)
	}
	if got, _ := p.Get(testCtx, colJobs, scopeA, r.ID); got.Status != JobStatusFailed || got.FileExtract.Error == "" || got.FileExtract.Next != 1 {
		t.Fatalf("stored job: %s %+v", got.Status, got.FileExtract)
	}
}
