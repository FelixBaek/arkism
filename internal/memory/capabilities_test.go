package memory

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

func TestCapabilitiesProbe(t *testing.T) {
	f := newFixture(t)
	caps, err := f.svc.Capabilities(testCtx, f.human, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.Actions) != len(capabilityCatalog) {
		t.Fatalf("action count = %d, want %d", len(caps.Actions), len(capabilityCatalog))
	}
	if !caps.Actions["read_sources"] || !caps.Actions["review_decide"] {
		t.Fatal("human token must read and review")
	}
	if !caps.Advisory || caps.Principal == "" || caps.Role != "human" {
		t.Fatalf("identity: %q %q advisory=%v", caps.Principal, caps.Role, caps.Advisory)
	}
	if !caps.RecordLevels {
		t.Fatal("the app asks for the shared and agent levels only of a server that says it knows them")
	}
	if !caps.PrivacySearch {
		t.Fatal("the app searches a whole space for personal data only on a server that says it can")
	}
	// The service refuses these for agents regardless of policy allowance.
	agentCaps, err := f.svc.Capabilities(testCtx, f.agent, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if agentCaps.Role != "agent" {
		t.Fatalf("agent role = %q", agentCaps.Role)
	}
	for _, key := range []string{"review_list", "review_decide", "supersede", "delete_memories", "delete_sources"} {
		if agentCaps.Actions[key] {
			t.Fatalf("agent must not be offered %s", key)
		}
	}
	if !agentCaps.Actions["read_sources"] {
		t.Fatal("agent read must stay visible")
	}
}

func TestCapabilitiesFailClosed(t *testing.T) {
	f := newFixture(t)
	f.svc.Auth = unavailableAuthorizer
	if _, err := f.svc.Capabilities(testCtx, callerToken, scopeA); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("capabilities = %v, want ErrUnavailable", err)
	}
	if _, err := f.svc.Capabilities(testCtx, callerToken, Scope{WorkspaceID: "ws-a"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("invalid scope = %v, want ErrDenied", err)
	}
}

// An account without one catalogue action still opens the app; the missing one reads false.
func TestCapabilitiesReportADeniedActionAsFalse(t *testing.T) {
	f := newFixture(t)
	member := testPrincipalToken("tok-member")
	f.auth.actors[member] = actor("member", "human", true, "read", "write", "search", "context", "review", "transition")
	caps, err := f.svc.Capabilities(testCtx, member, scopeA)
	if err != nil || len(caps.Actions) != len(capabilityCatalog) || caps.Principal != "member" || !caps.Actions["read_memories"] || !caps.Actions["review_decide"] {
		t.Fatalf("%+v %v", caps, err)
	}
	for _, key := range []string{"delete_memories", "delete_sources", "delete_spaces"} {
		if allowed, listed := caps.Actions[key]; allowed || !listed {
			t.Fatalf("%s = %v (listed %v), want false", key, allowed, listed)
		}
	}
}

// denied probes must not contend with their own audit
// transactions and exhaust PostgreSQL serializable retries into HTTP 503.
func TestPostgresCapabilityDenialsRemainForbidden(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	if err := p.ProvisionPrincipal(testCtx, PrincipalGrant{
		PrincipalID: "skill-reader", Role: "human", Token: f.human,
		OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID,
		Actions: []string{"db:read", "db:write", "read:skills"},
	}); err != nil {
		t.Fatal(err)
	}
	cfg := p.pool.Config().Copy()
	cfg.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(testCtx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := &Postgres{pool: pool}
	auth, err := NewPostgresAuthorizer(store)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Repo, f.svc.Auth = store, auth
	for i := 0; i < 20; i++ {
		ctx := ContextWithPostgresToken(context.WithValue(testCtx, auditRequestKey{}, ID()), f.human)
		caps, err := f.svc.Capabilities(ctx, f.human, scopeA)
		if !errors.Is(err, ErrDenied) || caps.Actions != nil {
			t.Fatalf("probe %d: expected denial without partial result, got %v", i, err)
		}
	}
}

// The app asks for this list when a person signs in, so one who may only read must get an answer: true for
// what they hold, false for the rest.
func TestPostgresCapabilitiesOfAReadOnlyPerson(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	if err := p.ProvisionPrincipal(testCtx, PrincipalGrant{
		PrincipalID: "reader", Role: roleHuman, Token: f.human,
		OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID,
		Actions: []string{"db:read", "db:write", "read:sources", "read:memories"},
	}); err != nil {
		t.Fatal(err)
	}
	auth, err := NewPostgresAuthorizer(p)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Repo, f.svc.Auth = p, auth
	caps, err := f.svc.Capabilities(ContextWithPostgresToken(testCtx, f.human), f.human, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if caps.Principal != "reader" || caps.Role != roleHuman || len(caps.Actions) != len(capabilityCatalog) {
		t.Fatalf("%+v", caps)
	}
	for key, held := range caps.Actions {
		if held != (key == "read_sources" || key == "read_memories") {
			t.Errorf("%s = %v", key, held)
		}
	}
	// Asking is not trying: no refusal is recorded.
	var recorded int
	if err := p.q().QueryRow(testCtx, `SELECT count(*) FROM memory_records WHERE collection=$1`, "audit_events").Scan(&recorded); err != nil || recorded != 0 {
		t.Fatal("audit rows", recorded, err)
	}
}
