package memory

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"
)

// ARKISM_AUDIT_EXPIRY_SPEED_ROWS=N measures execute-mode audit expiry over N
// expired rows mixed with as many recent ones. It is a manual measurement, not
// a CI check: CI leaves the variable unset.
func TestAuditExpirySpeed(t *testing.T) {
	rows, _ := strconv.Atoi(os.Getenv("ARKISM_AUDIT_EXPIRY_SPEED_ROWS"))
	if rows < 1 {
		t.Skip("ARKISM_AUDIT_EXPIRY_SPEED_ROWS is not set")
	}
	p := isolatedPostgres(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-40 * 24 * time.Hour)
	recent := time.Now().UTC().Add(-time.Hour)
	insert := `INSERT INTO memory_records(collection,id,workspace_id,project_id,user_id,agent_id,revision,status,kind,updated_at,payload,doc)
SELECT 'audit_events',$1||i,'w','p'||(i%7),'','',1,'active','allow:read',$2::timestamptz+(i||' milliseconds')::interval,'{}'::bytea,'{}'::jsonb FROM generate_series(1,$3::integer) i`
	if _, err := p.pool.Exec(ctx, insert, "old-", old, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, insert, "new-", recent, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `ANALYZE memory_records`); err != nil {
		t.Fatal(err)
	}
	cutoff := old.Add(24 * time.Hour)
	start := time.Now()
	n, err := p.ExpireAuditEvents(ctx, cutoff, true)
	elapsed := time.Since(start)
	if err != nil || n != int64(rows) {
		t.Fatal(n, err)
	}
	t.Logf("deleted %d of %d audit rows in %s (%.0f rows/min)", n, 2*rows, elapsed.Round(time.Millisecond), float64(n)/elapsed.Minutes())
}
