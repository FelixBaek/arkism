//go:build linux || windows

package memory

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// An obligation waits for an outcome of one exact memory revision. A tag, the
// trash, a replacement or a cleared space left it "pending" for good, and the
// job list showed it as work the server still had to do.
func TestSettleMemoryEvaluationsCancelsWhatNoOutcomeCanMeet(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	now := time.Now().UTC().Truncate(time.Millisecond)
	past := now.Add(-time.Minute)
	add := func(id string, change func(*Record)) string {
		t.Helper()
		m := Record{ID: id, Scope: scopeA, Kind: "lesson", Text: "text of " + id, Status: statusActive, Revision: 2, CreatedAt: now, UpdatedAt: now}
		if err := p.Transaction(testCtx, func(ctx context.Context, tx Tx) error { return enqueueMemoryEvaluation(ctx, tx, m) }); err != nil {
			t.Fatal(err)
		}
		if change != nil {
			change(&m)
		}
		if m.ID != "" {
			if err := p.Insert(testCtx, colMemories, m); err != nil {
				t.Fatal(err)
			}
		}
		return memoryEvaluationID(scopeA, Ref{Collection: colMemories, ID: id, Revision: 2})
	}
	kept := add("current", nil)
	later := now.Add(time.Hour)
	starts := add("starts-later", func(m *Record) { m.EffectiveAt = &later })
	unmet := []string{
		add("tagged", func(m *Record) { m.Revision = 3 }),
		add("trashed", func(m *Record) { m.Status = "trashed" }),
		add("expired", func(m *Record) { m.ExpiresAt = &past }),
		add("cleared", func(m *Record) { m.ID = "" }),
	}
	settled, err := f.svc.SettleMemoryEvaluations(testCtx)
	if err != nil || settled != len(unmet) {
		t.Fatal(settled, err)
	}
	for _, id := range append(unmet, kept, starts) {
		job, err := p.Get(testCtx, colJobs, scopeA, id)
		want := JobStatusPending
		if slices.Contains(unmet, id) {
			want = JobStatusCancelled
		}
		if err != nil || job.Status != want {
			t.Fatal(job.Target, job.Status, err)
		}
	}
	if settled, err = f.svc.SettleMemoryEvaluations(testCtx); err != nil || settled != 0 {
		t.Fatal("a second pass found more", settled, err)
	}
	if body := promText(f.svc.queueFamilies()); strings.Contains(body, memoryEvaluationKind) {
		t.Fatal("the queue gauge counts records no worker claims", body)
	}
	jobs, err := f.svc.ListOperations(testCtx, f.human, OpsListInput{Scope: scopeA})
	if err != nil || len(jobs.Items) != 0 {
		t.Fatal("listed as work", jobs.Items, err)
	}
	if jobs, err = f.svc.ListOperations(testCtx, f.human, OpsListInput{Scope: scopeA, Kind: memoryEvaluationKind, Status: JobStatusPending}); err != nil || len(jobs.Items) != 2 {
		t.Fatal("asked for by kind", jobs.Items, err)
	}
}
