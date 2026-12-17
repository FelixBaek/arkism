package memory

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"
)

func apiKeyPGAllowed(t *testing.T, p *Postgres, token, action string) bool {
	t.Helper()
	auth, err := NewPostgresAuthorizer(p)
	if err != nil {
		t.Fatal(err)
	}
	d, err := auth.Authorize(testCtx, token, Authorization{Action: action, Scope: scopeA})
	return err == nil && d.Allowed
}

func newAPIKeyPG(t *testing.T, p *Postgres, owner, access, user string) (string, APIKey) {
	t.Helper()
	key, id, err := mintAppToken()
	if err != nil {
		t.Fatal(err)
	}
	scope := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: user}
	k, err := p.CreateAPIKey(testCtx, owner, newAPIKey{ID: id, Digest: sha256.Sum256([]byte(key)), Name: "assistant", Hint: key[:10], Scope: scope, Access: access, TTLHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	return key, k
}

func newAPIKeyPGFixture(t *testing.T) (p *Postgres, owner, agent string) {
	t.Helper()
	p = isolatedPostgres(t)
	owner, agent = testPrincipalToken("apikey-owner"), testPrincipalToken("apikey-agent")
	for _, g := range []PrincipalGrant{
		{PrincipalID: "management:owner", Role: roleHuman, Token: owner, OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}},
		{PrincipalID: "agent", Role: roleAgent, Token: agent, OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}},
	} {
		if err := p.ProvisionPrincipal(testCtx, g); err != nil {
			t.Fatal(err)
		}
	}
	return p, owner, agent
}

func assertAPIKeyActions(t *testing.T, p *Postgres, key string, allowed, refused []string) {
	t.Helper()
	for _, action := range allowed {
		if !apiKeyPGAllowed(t, p, key, action) {
			t.Fatal("the key may not", action)
		}
	}
	for _, action := range refused {
		if apiKeyPGAllowed(t, p, key, action) {
			t.Fatal("the key may", action)
		}
	}
}

// Only the owner makes and lists keys; each key is its own principal with a fixed action set,
// and its session names the space, user and access.
func TestPostgresAPIKeyCreateAndActions(t *testing.T) {
	p, owner, agent := newAPIKeyPGFixture(t)
	if _, err := p.CreateAPIKey(testCtx, agent, newAPIKey{ID: ID(), Digest: sha256.Sum256([]byte("x")), Name: "n", Hint: "ark_abcdef", Scope: scopeA, Access: "read", TTLHours: 1}); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent made a key: %v", err)
	}
	readKey, read := newAPIKeyPG(t, p, owner, "read", "alice")
	if read.CreatedBy != "management:owner" || !read.ExpiresAt.After(time.Now().Add(23*time.Hour)) {
		t.Fatalf("created = %+v", read)
	}
	assertAPIKeyActions(t, p, readKey, []string{"read:memories", "search:memories", "read:user_digests"},
		[]string{"write:memory_candidates", "write:maintenance_proposals", "write:memories", "delete:memories", "transition:memories", "manage:api_keys", "apply:skills"})
	writeKey, _ := newAPIKeyPG(t, p, owner, "write", "")
	assertAPIKeyActions(t, p, writeKey, []string{"write:memory_candidates", "write:maintenance_proposals"}, []string{"transition:memories", "manage:api_keys", "delete:memories"})
	session, found, err := p.AppTokenSession(testCtx, readKey)
	if err != nil || !found || session.Scope.UserID != "alice" || session.Scope.ProjectID != scopeA.ProjectID || session.Access != "read" {
		t.Fatalf("session = %+v %v %v", session, found, err)
	}
	if _, found, _ := p.AppTokenSession(testCtx, owner); found {
		t.Fatal("the owner token has a key session")
	}
	if _, err := p.ListAPIKeys(testCtx, agent, scopeA); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent listed keys: %v", err)
	}
}

// Use is recorded; revoke, expiry and erasing the space each end a key.
func TestPostgresAPIKeyUseAndEnd(t *testing.T) {
	p, owner, _ := newAPIKeyPGFixture(t)
	readKey, read := newAPIKeyPG(t, p, owner, "read", "alice")
	if err := p.TouchAPIKey(testCtx, readKey); err != nil {
		t.Fatal(err)
	}
	list, err := p.ListAPIKeys(testCtx, owner, scopeA)
	if err != nil || len(list) != 1 || list[0].LastUsedAt == nil || list[0].UserID != "alice" || list[0].Hint != readKey[:10] {
		t.Fatalf("list = %+v %v", list, err)
	}
	if changed, err := p.RevokeAPIKey(testCtx, owner, scopeA, read.ID); err != nil || !changed {
		t.Fatal(changed, err)
	}
	assertAPIKeyActions(t, p, readKey, nil, []string{"read:memories"})
	if _, err := p.RevokeAPIKey(testCtx, owner, scopeA, ID()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key = %v", err)
	}
	// Expiry is the principal token's own expiry.
	writeKey, write := newAPIKeyPG(t, p, owner, "write", "")
	if _, err := p.q().Exec(testCtx, `UPDATE principal_token_history SET issued_at=now()-interval '2 hours', expires_at=now()-interval '1 hour' WHERE principal_id=$1`, "app:"+write.ID); err != nil {
		t.Fatal(err)
	}
	assertAPIKeyActions(t, p, writeKey, nil, []string{"read:memories"})
	if _, found, _ := p.AppTokenSession(testCtx, writeKey); found {
		t.Fatal("an expired key has a session")
	}
	// Erasing the space ends its keys that are not revoked yet: the expired one and the new one.
	thirdKey, _ := newAPIKeyPG(t, p, owner, "read", "")
	if n, err := p.revokeAPIKeySpace(boundContext(owner), scopeA); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	assertAPIKeyActions(t, p, thirdKey, nil, []string{"read:memories"})
}
