package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRetentionBatchResumeAndScopeIsolation(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-40 * 24 * time.Hour)
	cutoff := old.Add(24 * time.Hour)
	for i := 0; i < 1003; i++ {
		r := Record{ID: fmt.Sprintf("old-%04d", i), Scope: Scope{WorkspaceID: "w", ProjectID: fmt.Sprintf("p-%d", i%2)}, Kind: "allow:read", Status: "active", CreatedAt: old, UpdatedAt: old}
		if err := p.Insert(ctx, "audit_events", r); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Insert(ctx, colLLMRequests, Record{ID: "other", Scope: Scope{WorkspaceID: "w", ProjectID: "p"}, Kind: "request", Status: "active", CreatedAt: old, UpdatedAt: old}); err != nil {
		t.Fatal(err)
	}
	if n, e := p.ExpireAuditEventsBatch(ctx, cutoff, 3); e != nil || n != 3 {
		t.Fatal(n, e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if n, e := p.ExpireAuditEventsBatch(cancelled, cutoff, 3); e == nil || n != 0 {
		t.Fatal(n, e)
	}
	// A separate call resumes from committed progress; the wrapper crosses batch boundaries.
	if n, e := p.ExpireAuditEvents(ctx, cutoff, true); e != nil || n != 1000 {
		t.Fatal(n, e)
	}
	if n, e := p.ExpireAuditEventsBatch(ctx, cutoff, 3); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := p.ExpireLLMRequestsBatch(ctx, cutoff, 1); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	for _, limit := range []int{0, 1001} {
		if _, e := p.ExpireAuditEventsBatch(ctx, cutoff, limit); !errors.Is(e, ErrInvalid) {
			t.Fatal(e)
		}
	}
	if _, e := p.ExpireAuditEventsBatch(ContextWithPostgresToken(ctx, "token"), cutoff, 1); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
}

func TestRetentionBatchSizeCrossesBatchesAndUsesOrderIndex(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-40 * 24 * time.Hour)
	recent := time.Now().UTC().Add(-time.Hour)
	cutoff := old.Add(24 * time.Hour)
	for i := 0; i < 25; i++ {
		at := old
		if i%5 == 0 {
			at = recent
		}
		if err := p.Insert(ctx, "audit_events", Record{ID: fmt.Sprintf("a-%02d", i), Scope: Scope{WorkspaceID: "w", ProjectID: "p"}, Kind: "allow:read", Status: "active", CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{-1, MaxRetentionBatch + 1} {
		if err := p.SetRetentionBatch(n); !errors.Is(err, ErrInvalid) {
			t.Fatal(n, err)
		}
	}
	if err := p.SetRetentionBatch(3); err != nil {
		t.Fatal(err)
	}
	if n, err := p.ExpireAuditEvents(ctx, cutoff, false); err != nil || n != 20 {
		t.Fatal(n, err)
	}
	if n, err := p.ExpireAuditEvents(ctx, cutoff, true); err != nil || n != 20 {
		t.Fatal(n, err)
	}
	var left int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM memory_records WHERE collection='audit_events'`).Scan(&left); err != nil || left != 5 {
		t.Fatal(left, err)
	}
	// The batch must read the oldest rows through the retention index, not
	// scan and sort the collection.
	if plan := retentionBatchPlan(t, p, cutoff); !strings.Contains(plan, "memory_records_retention_order") || strings.Contains(plan, "Sort") {
		t.Fatal(plan)
	}
}

func retentionBatchPlan(t *testing.T, p *Postgres, cutoff time.Time) string {
	t.Helper()
	conn, err := p.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err = conn.Exec(context.Background(), `SET enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(context.Background(), `RESET enable_seqscan`)
	rows, err := conn.Query(context.Background(), `EXPLAIN `+retentionBatchSQL["audit_events"], cutoff, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	return plan.String()
}
