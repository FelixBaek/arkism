package memory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// N goroutines race for one key through the real upsert; exactly one wins.
func TestPostgresTaskLeaseConcurrentAcquire(t *testing.T) {
	p := isolatedPostgres(t)
	const n = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	won := make([]bool, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, won[i], errs[i] = p.AcquireTaskLease(testCtx, scopeA, "file:internal/mcp/server.go", fmt.Sprintf("holder-%d", i), time.Minute)
		}()
	}
	close(start)
	wg.Wait()
	wins := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if won[i] {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("wins = %d", wins)
	}
}

func TestPostgresTaskLeaseRenewExpireRelease(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	key := "task:migration-0014"
	first, err := f.svc.AcquireTaskLease(testCtx, f.agent, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"})
	if err != nil || !first.Acquired || first.Lease.ExpiresAt.Sub(first.Lease.AcquiredAt) != 300*time.Second {
		t.Fatalf("first = %+v %v", first, err)
	}
	other, err := f.svc.AcquireTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"})
	if err != nil || other.Acquired || other.Lease.Holder != first.Lease.Holder {
		t.Fatalf("other = %+v %v", other, err)
	}
	renewed, err := f.svc.AcquireTaskLease(testCtx, f.agent, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1", TTLSeconds: 3600})
	if err != nil || !renewed.Acquired || !renewed.Lease.AcquiredAt.Equal(first.Lease.AcquiredAt) || !renewed.Lease.ExpiresAt.After(first.Lease.ExpiresAt) {
		t.Fatalf("renewed = %+v %v", renewed, err)
	}
	if _, err := f.svc.ReleaseTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("foreign release = %v", err)
	}
	if listed, err := f.svc.ListTaskLeases(testCtx, f.human, scopeA, 0); err != nil || len(listed.Items) != 1 || listed.Items[0].Holder != first.Lease.Holder {
		t.Fatalf("listed = %+v %v", listed, err)
	}
	// Run the lease out, then another holder takes it over.
	if _, err := p.q().Exec(testCtx, `UPDATE task_leases SET acquired_at=now()-interval '2 hours', expires_at=now()-interval '1 hour' WHERE resource_key=$1`, key); err != nil {
		t.Fatal(err)
	}
	if listed, err := f.svc.ListTaskLeases(testCtx, f.human, scopeA, 0); err != nil || len(listed.Items) != 0 {
		t.Fatalf("expired listed = %+v %v", listed, err)
	}
	taken, err := f.svc.AcquireTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"})
	if err != nil || !taken.Acquired || taken.Lease.Holder == first.Lease.Holder || !taken.Lease.AcquiredAt.After(first.Lease.AcquiredAt) {
		t.Fatalf("takeover = %+v %v", taken, err)
	}
	for _, want := range []bool{true, false} {
		out, err := f.svc.ReleaseTaskLease(testCtx, f.human, TaskLeaseInput{Scope: scopeA, ResourceKey: key, SessionID: "s1"})
		if err != nil || out.Released != want {
			t.Fatalf("release = %+v %v, want %v", out, err, want)
		}
	}
	if _, _, err := p.AcquireTaskLease(testCtx, scopeA, "bad-ttl", "h", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero ttl = %v", err)
	}
}

// A restricted role writes leases only where its token holds db:write.
func TestPostgresTaskLeaseRowLevelSecurity(t *testing.T) {
	admin := isolatedPostgres(t)
	token := testPrincipalToken("lease-rls-token")
	if err := admin.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: "lease-agent", Role: roleAgent, Token: token,
		OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"db:read", "db:write"}}); err != nil {
		t.Fatal(err)
	}
	app := restrictedPostgres(t, admin)
	var role string
	if err := app.pool.QueryRow(testCtx, "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(testCtx, "GRANT SELECT,INSERT,UPDATE,DELETE ON task_leases TO "+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	ctx := boundContext(token)
	if _, won, err := app.AcquireTaskLease(ctx, scopeA, "file:a", "h1", time.Minute); err != nil || !won {
		t.Fatalf("own space = %v %v", won, err)
	}
	if _, won, err := app.AcquireTaskLease(ctx, scopeA, "file:a", "h1", 2*time.Minute); err != nil || !won {
		t.Fatalf("renew = %v %v", won, err)
	}
	if _, _, err := app.AcquireTaskLease(ctx, scopeB, "file:a", "h1", time.Minute); err == nil {
		t.Fatal("a token without the space wrote a lease")
	}
	if rows, err := app.ListTaskLeases(ctx, scopeB, 10); err != nil || len(rows) != 0 {
		t.Fatalf("foreign list = %+v %v", rows, err)
	}
	if released, _, err := app.ReleaseTaskLease(ctx, scopeA, "file:a", "h1"); err != nil || !released {
		t.Fatalf("release = %v %v", released, err)
	}
	if _, _, err := app.AcquireTaskLease(context.Background(), scopeA, "file:b", "h1", time.Minute); err == nil {
		t.Fatal("an unbound context wrote a lease")
	}
}

// Two agents claim one packet through Postgres; one wins, one is told it is claimed.
func TestPostgresHandoffClaimOnce(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	created, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("pg-1"))
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, token := range []string{f.agent, f.human} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = f.svc.ClaimHandoff(testCtx, token, HandoffClaimInput{Scope: scopeA, HandoffID: created.HandoffID})
		}()
	}
	close(start)
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("claims = %v", errs)
	}
	for _, err := range errs {
		if err != nil && !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.ClaimHandoff(testCtx, f.agent, HandoffClaimInput{Scope: scopeA}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("newest open after claim = %v", err)
	}
	fresh, err := f.svc.CreateHandoff(testCtx, f.agent, handoffInput("pg-2"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.ClaimHandoff(testCtx, f.human, HandoffClaimInput{Scope: scopeA}); err != nil || got.HandoffID != fresh.HandoffID {
		t.Fatalf("newest open = %+v %v", got, err)
	}
}
