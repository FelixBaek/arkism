package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type oauthPGFixture struct {
	p        *Postgres
	owner    string
	agent    string
	clientID string
	redirect string
	resource string
}

func newOAuthPGFixture(t *testing.T) *oauthPGFixture {
	t.Helper()
	f := &oauthPGFixture{p: isolatedPostgres(t), owner: testPrincipalToken("oauth-owner"), agent: testPrincipalToken("oauth-agent"),
		clientID: "client_abcdefghijklmnopqrstuv", redirect: "https://claude.ai/api/mcp/auth_callback", resource: "https://arkism.example.com/mcp"}
	for _, g := range []PrincipalGrant{
		{PrincipalID: "management:owner", Role: roleHuman, Token: f.owner, OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}},
		{PrincipalID: "agent", Role: roleAgent, Token: f.agent, OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"*"}},
	} {
		if err := f.p.ProvisionPrincipal(testCtx, g); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.p.RegisterOAuthClient(testCtx, OAuthClient{ID: f.clientID, Name: "Claude", RedirectURIs: []string{f.redirect}}, 10); err != nil {
		t.Fatal(err)
	}
	return f
}

// A full table drops its oldest unapproved client; approved ones and one with a live code stay.
func TestPostgresOAuthFullClientTableMakesRoom(t *testing.T) {
	f := newOAuthPGFixture(t)
	const verifier = "eviction-verifier-0123456789-0123456789-01234"
	f.code(t, "approved", verifier, "read")
	if _, err := f.redeem("approved", verifier, testPrincipalToken("evict-access"), "evict-refresh"); err != nil {
		t.Fatal(err)
	}
	register := func(n int) (string, error) {
		id := fmt.Sprintf("mcp-%032d", n)
		return id, f.p.RegisterOAuthClient(testCtx, OAuthClient{ID: id, Name: "n", RedirectURIs: []string{f.redirect}}, 4)
	}
	var ids []string
	for n := range 3 {
		id, err := register(n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	approved := f.clientID
	f.clientID = ids[0] // the oldest unapproved client is being approved right now
	f.code(t, "pending", verifier, "read")
	newest, err := register(3)
	if err != nil {
		t.Fatalf("a full table refused a new client: %v", err)
	}
	for id, kept := range map[string]bool{approved: true, ids[0]: true, ids[1]: false, ids[2]: true, newest: true} {
		if _, err := f.p.OAuthClientByID(testCtx, id); (err == nil) != kept {
			t.Fatalf("client %s: %v, want kept=%v", id, err, kept)
		}
	}
	if err := f.p.RegisterOAuthClient(testCtx, OAuthClient{ID: "mcp-" + ID(), Name: "n", RedirectURIs: []string{f.redirect}}, 2); !errors.Is(err, errOAuthClientLimit) {
		t.Fatalf("only approved clients are left: %v", err)
	}
}

func (f *oauthPGFixture) code(t *testing.T, secret, verifier, access string) {
	t.Helper()
	_, err := f.p.IssueOAuthCode(boundContext(f.owner), OAuthCode{CodeSHA256: oauthDigest(secret), ClientID: f.clientID, RedirectURI: f.redirect,
		CodeChallenge: oauthS256(verifier), Resource: f.resource, Scope: Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID}, Access: access, TTL: oauthCodeTTL})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *oauthPGFixture) redeem(secret, verifier, access, refresh string) (OAuthGrant, error) {
	return f.p.RedeemOAuthCode(testCtx, OAuthRedemption{CodeSHA256: oauthDigest(secret), ClientID: f.clientID, RedirectURI: f.redirect,
		CodeChallenge: oauthS256(verifier), Resource: f.resource, GrantID: ID(), AccessSHA256: oauthDigest(access), AccessTTL: time.Hour,
		RefreshSHA256: oauthDigest(refresh), RefreshTTL: 24 * time.Hour})
}

func (f *oauthPGFixture) refresh(old, access, refresh string) (OAuthGrant, error) {
	return f.p.RefreshOAuthToken(testCtx, OAuthRefresh{OldSHA256: oauthDigest(old), ClientID: f.clientID, Resource: f.resource,
		AccessSHA256: oauthDigest(access), AccessTTL: time.Hour, RefreshSHA256: oauthDigest(refresh), RefreshTTL: 24 * time.Hour})
}

func pgAllowed(t *testing.T, p *Postgres, token, action string) bool {
	t.Helper()
	auth, err := NewPostgresAuthorizer(p)
	if err != nil {
		t.Fatal(err)
	}
	d, err := auth.Authorize(testCtx, token, Authorization{Action: action, Scope: scopeA})
	return err == nil && d.Allowed
}

const oauthPGVerifier = "verifier-0123456789-0123456789-0123456789-abc"

// The whole grant life in SQL: consent, code, the grant's own principal and its
// action set, rotation, reuse revoking the family, and the owner's list.
func TestPostgresOAuthGrantLifecycle(t *testing.T) {
	f := newOAuthPGFixture(t)
	access1, refresh1 := testPrincipalToken("oauth-access-1"), "refresh-one"
	f.code(t, "code-one", oauthPGVerifier, "read")
	if _, err := f.redeem("code-one", oauthPGVerifier+"x", access1, refresh1); !errors.Is(err, ErrDenied) {
		t.Fatalf("a wrong verifier redeemed: %v", err)
	}
	if _, err := f.redeem("code-one", oauthPGVerifier, access1, refresh1); !errors.Is(err, ErrDenied) {
		t.Fatalf("a burned code redeemed: %v", err)
	}
	f.code(t, "code-two", oauthPGVerifier, "read")
	g, err := f.redeem("code-two", oauthPGVerifier, access1, refresh1)
	if err != nil || g.Access != "read" || g.WorkspaceID != scopeA.WorkspaceID || !g.AccessExpiresAt.After(time.Now()) {
		t.Fatalf("redeem = %+v %v", g, err)
	}
	if !pgAllowed(t, f.p, access1, "read:memories") || !pgAllowed(t, f.p, access1, "search:memories") || !pgAllowed(t, f.p, access1, "external:embedding") {
		t.Fatal("a read grant cannot read")
	}
	for _, action := range []string{"write:memory_candidates", "write:sources", "write:directives", "write:memories", "delete:memories", "apply:skills", "manage:oauth_grants"} {
		if pgAllowed(t, f.p, access1, action) {
			t.Fatal("a read grant may", action)
		}
	}
	session, err := f.p.OAuthTokenSession(boundContext(access1))
	if err != nil || session.ID != g.ID || session.ClientName != "Claude" || session.Resource != f.resource {
		t.Fatalf("session = %+v %v", session, err)
	}
	expireOAuthAccess(t, f.p, access1)
	access2, refresh2 := testPrincipalToken("oauth-access-2"), "refresh-two"
	if _, err := f.refresh(refresh1, access2, refresh2); err != nil {
		t.Fatal(err)
	}
	if !pgAllowed(t, f.p, access2, "read:memories") {
		t.Fatal("rotation lost the new access token")
	}
	if _, err := f.refresh(refresh1, testPrincipalToken("oauth-access-3"), "refresh-three"); !errors.Is(err, errOAuthReused) {
		t.Fatalf("reuse = %v", err)
	}
	if pgAllowed(t, f.p, access2, "read:memories") {
		t.Fatal("reuse left the family alive")
	}
	if _, err := f.refresh(refresh2, testPrincipalToken("oauth-access-4"), "refresh-four"); !errors.Is(err, ErrDenied) {
		t.Fatalf("a revoked grant refreshed: %v", err)
	}
	list, err := f.p.ListOAuthGrants(boundContext(f.owner), scopeA)
	if err != nil || len(list) != 1 || list[0].RevokeReason != "refresh_reuse" || list[0].RevokedAt == nil {
		t.Fatalf("list = %+v %v", list, err)
	}
}

func TestPostgresOAuthOwnerOnly(t *testing.T) {
	f := newOAuthPGFixture(t)
	scope := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID}
	in := OAuthCode{CodeSHA256: oauthDigest("agent-code"), ClientID: f.clientID, RedirectURI: f.redirect, CodeChallenge: oauthS256(oauthPGVerifier),
		Resource: f.resource, Scope: scope, Access: "write", TTL: oauthCodeTTL}
	if _, err := f.p.IssueOAuthCode(boundContext(f.agent), in); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent approved a client: %v", err)
	}
	in.Scope = scopeB
	if _, err := f.p.IssueOAuthCode(boundContext(f.owner), in); !errors.Is(err, ErrDenied) {
		t.Fatalf("an owner approved a space it cannot reach: %v", err)
	}
	in.Scope, in.RedirectURI = scope, "https://evil.example/callback"
	if _, err := f.p.IssueOAuthCode(boundContext(f.owner), in); !errors.Is(err, ErrDenied) {
		t.Fatalf("an unregistered redirect was approved: %v", err)
	}
	if _, err := f.p.ListOAuthGrants(boundContext(f.agent), scope); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent listed grants: %v", err)
	}
	f.code(t, "write-code", oauthPGVerifier, "write")
	access := testPrincipalToken("oauth-write-access")
	g, err := f.redeem("write-code", oauthPGVerifier, access, "write-refresh")
	if err != nil || g.Access != "write" || !pgAllowed(t, f.p, access, "write:memory_candidates") || pgAllowed(t, f.p, access, "write:memories") {
		t.Fatalf("write grant = %+v %v", g, err)
	}
	if _, err := f.p.RevokeOAuthGrant(boundContext(f.agent), scope, g.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent revoked: %v", err)
	}
	if ok, err := f.p.RevokeOAuthGrant(boundContext(f.owner), scope, g.ID); err != nil || !ok {
		t.Fatalf("owner revoke = %v %v", ok, err)
	}
	if pgAllowed(t, f.p, access, "read:memories") {
		t.Fatal("a revoked grant still reads")
	}
	if _, err := f.p.OAuthTokenSession(boundContext(access)); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked session = %v", err)
	}
}

// Code reuse revokes; a client revokes its own token; an erased space ends its grants.
func TestPostgresOAuthCodeReuseAndClientRevoke(t *testing.T) {
	f := newOAuthPGFixture(t)
	f.code(t, "reuse-code", oauthPGVerifier, "read")
	access := testPrincipalToken("oauth-reuse-access")
	if _, err := f.redeem("reuse-code", oauthPGVerifier, access, "reuse-refresh"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.redeem("reuse-code", oauthPGVerifier, testPrincipalToken("other"), "other-refresh"); !errors.Is(err, ErrDenied) {
		t.Fatalf("second redemption = %v", err)
	}
	if pgAllowed(t, f.p, access, "read:memories") {
		t.Fatal("code reuse left the grant alive")
	}
	f.code(t, "client-code", oauthPGVerifier, "read")
	access2 := testPrincipalToken("oauth-client-access")
	if _, err := f.redeem("client-code", oauthPGVerifier, access2, "client-refresh"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := f.p.RevokeOAuthToken(testCtx, oauthDigest("client-refresh"), "client_other_abcdefghijklmn"); ok || err != nil {
		t.Fatalf("another client revoked: %v %v", ok, err)
	}
	if _, ok, err := f.p.RevokeOAuthToken(testCtx, oauthDigest(access2), f.clientID); !ok || err != nil {
		t.Fatalf("client revoke = %v %v", ok, err)
	}
	f.code(t, "space-code", oauthPGVerifier, "read")
	access3 := testPrincipalToken("oauth-space-access")
	if _, err := f.redeem("space-code", oauthPGVerifier, access3, "space-refresh"); err != nil {
		t.Fatal(err)
	}
	if n, err := f.p.revokeOAuthSpace(boundContext(f.agent), Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID}); err != nil || n != 1 {
		t.Fatalf("space revoke = %d %v", n, err)
	}
	if pgAllowed(t, f.p, access3, "read:memories") {
		t.Fatal("an erased space kept its grant")
	}
}

// The application role reaches the OAuth tables only through the functions.
func TestPostgresOAuthTablesClosedToApplication(t *testing.T) {
	f := newOAuthPGFixture(t)
	app := restrictedPostgres(t, f.p)
	var role string
	if err := app.pool.QueryRow(testCtx, "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"oauth_clients", "oauth_grants", "oauth_codes", "oauth_refresh_tokens"} {
		if _, err := app.q().Exec(testCtx, "SELECT 1 FROM "+pgx.Identifier{"arkism", table}.Sanitize()); err == nil {
			t.Fatal("application read", table)
		}
	}
	if _, err := f.p.q().Exec(testCtx, "GRANT EXECUTE ON FUNCTION arkism.oauth_list_grants(text,text) TO "+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ListOAuthGrants(boundContext(f.agent), scopeA); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent through the app role = %v", err)
	}
	if list, err := app.ListOAuthGrants(boundContext(f.owner), scopeA); err != nil || len(list) != 0 {
		t.Fatalf("owner through the app role = %+v %v", list, err)
	}
}

func digestBytes(secret string) []byte {
	d := oauthDigest(secret)
	return d[:]
}

// expireOAuthAccess ages an access token past its hour: it is refused, while
// its refresh token still works.
func expireOAuthAccess(t *testing.T, p *Postgres, access string) {
	t.Helper()
	if _, err := p.q().Exec(testCtx, `UPDATE principal_token_history SET issued_at=now()-interval '2 hours', expires_at=now()-interval '1 hour' WHERE token_sha256=$1`, digestBytes(access)); err != nil {
		t.Fatal(err)
	}
	if pgAllowed(t, p, access, "read:memories") {
		t.Fatal("an expired access token still reads")
	}
	if _, err := p.OAuthTokenSession(boundContext(access)); !errors.Is(err, ErrDenied) {
		t.Fatalf("expired session = %v", err)
	}
}

// A connected assistant may load a skill whose approval rests on an evaluation, and one that may
// write may record its use: both tools are offered to it.
func TestPostgresOAuthLoadsAndRecordsSkills(t *testing.T) {
	pg, f := newOAuthPGFixture(t), newFixture(t)
	f.svc.Repo = pg.p
	in, _ := generationFixture(t, f)
	got, err := f.svc.GenerateSkill(testCtx, f.agent, in)
	if err != nil {
		t.Fatal(err)
	}
	version, _ := applyGeneratedForBasis(t, f, got)
	if version.SkillID == "" || got.ComparisonPlanSHA256 == "" {
		t.Fatal("the skill has no evaluation behind it")
	}
	if f.svc.Auth, err = NewPostgresAuthorizer(pg.p); err != nil {
		t.Fatal(err)
	}
	for _, access := range []string{"read", "write"} {
		token := testPrincipalToken("oauth-skill-" + access)
		pg.code(t, "code-"+access, oauthPGVerifier, access)
		if _, err := pg.redeem("code-"+access, oauthPGVerifier, token, "refresh-"+access); err != nil {
			t.Fatal(err)
		}
		ctx := boundContext(token)
		out, err := f.svc.ResolveSkills(ctx, token, SkillResolveInput{Scope: scopeA, Refs: []string{version.SkillID + "@latest-approved"}})
		if err != nil || len(out.Items) != 1 || out.Items[0].Instructions == "" {
			t.Fatalf("a %s grant cannot load the skill: %+v %v", access, out, err)
		}
		for _, evidence := range []string{"read:evaluations", "read:reflections", "read:agent_runs"} {
			if pgAllowed(t, pg.p, token, evidence) {
				t.Fatalf("a %s grant may %s", access, evidence)
			}
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		usage, _ := json.Marshal(SkillUsage{SkillID: version.SkillID, Version: out.Items[0].Version, VersionID: version.ID, ContentHash: out.Items[0].ContentHash,
			Runtime: "claude_code", Status: "success", StartedAt: now, CompletedAt: now})
		_, err = f.svc.IngestCompletedTrace(ctx, token, TraceIngestInput{Scope: scopeA, TraceID: "trace-" + access, ThreadID: "thread",
			AgentRun: CompletedAgentRunInput{ID: "run-" + access, AgentID: "claude_code", TaskType: "skill_run", Outcome: "success", StartedAt: now, FinishedAt: now, Text: "skill usage"},
			Events:   []TraceEventInput{{ID: "event-" + access, Kind: skillUsageEventKind, OccurredAt: now, Payload: usage}}})
		if access == "write" && err != nil || access == "read" && !errors.Is(err, ErrDenied) {
			t.Fatalf("recording skill use with a %s grant: %v", access, err)
		}
	}
}

// Connections approved before the action sets grew get the two actions with the upgrade, and so do the
// people whose permissions are listed one by one and who could approve such a connection: otherwise the
// upgrade would stop them. Nobody gets an action beyond the access they could approve, or against a no.
func TestPostgresOAuthUpgradeKeepsConnections(t *testing.T) {
	p := isolatedPostgresSchema(t, false)
	historicalSchema(t, p, 22)
	f := &oauthPGFixture{p: p, owner: testPrincipalToken("oauth-owner"), clientID: "client_abcdefghijklmnopqrstuv",
		redirect: "https://claude.ai/api/mcp/auth_callback", resource: "https://arkism.example.com/mcp"}
	var reads, all []string // every action a grant had to hand out before the upgrade, and the right to do so
	if err := p.pool.QueryRow(testCtx, `SELECT array_append(arkism.oauth_actions('read'),'manage:oauth_grants'),
		array_append(arkism.oauth_actions('write'),'manage:oauth_grants')`).Scan(&reads, &all); err != nil {
		t.Fatal(err)
	}
	people := map[string]string{"management:owner": f.owner, "human:listed": testPrincipalToken("oauth-listed"),
		"human:reads": testPrincipalToken("oauth-reads"), "human:refused": testPrincipalToken("oauth-refused")}
	for id, token := range people {
		actions := all
		if id == "management:owner" {
			actions = []string{"*"}
		}
		if err := p.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: id, Role: roleHuman, Token: token,
			OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: actions}); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.RegisterOAuthClient(testCtx, OAuthClient{ID: f.clientID, Name: "Claude", RedirectURIs: []string{f.redirect}}, 10); err != nil {
		t.Fatal(err)
	}
	connect := func(name, by, access string) string {
		t.Helper()
		token := testPrincipalToken("connection-" + name)
		f.owner = people[by]
		f.code(t, "code-"+name, oauthPGVerifier, access)
		if _, err := f.redeem("code-"+name, oauthPGVerifier, token, "refresh-"+name); err != nil {
			t.Fatal(err)
		}
		return token
	}
	read, write, gone := connect("read", "management:owner", "read"), connect("write", "management:owner", "write"), connect("gone", "management:owner", "write")
	listed, lost, refused := connect("listed", "human:listed", "write"), connect("lost", "human:reads", "write"), connect("refused", "human:refused", "write")
	if _, ok, err := p.RevokeOAuthToken(testCtx, oauthDigest(gone), f.clientID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if pgAllowed(t, p, read, "read:skill_evidence") || pgAllowed(t, p, write, "write:agent_runs") {
		t.Fatal("the old schema already granted the actions")
	}
	// human:reads may approve only reading by now, and human:refused was told no for both.
	if _, err := p.pool.Exec(testCtx, `DELETE FROM arkism.principal_permissions WHERE principal_id='human:reads' AND action<>ALL($1)`, reads); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(testCtx, `INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed)
		SELECT 'human:refused',$1,$2,a,false FROM unnest(ARRAY['read:skill_evidence','write:agent_runs']) a`, scopeA.WorkspaceID, scopeA.ProjectID); err != nil {
		t.Fatal(err)
	}
	if err := p.migrateSchema(testCtx, schemaMigrations()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		token               string
		evidence, agentRuns bool
	}{{read, true, false}, {write, true, true}, {gone, false, false}, {listed, true, true}, {lost, true, false}, {refused, false, false},
		{people["human:listed"], true, true}, {people["human:reads"], true, false}, {people["human:refused"], false, false}} {
		if pgAllowed(t, p, want.token, "read:skill_evidence") != want.evidence || pgAllowed(t, p, want.token, "write:agent_runs") != want.agentRuns {
			t.Fatalf("after the upgrade: %+v", want)
		}
	}
	// Approving goes on as before.
	for _, c := range []struct{ by, access string }{{"human:listed", "read"}, {"human:listed", "write"}, {"human:reads", "read"}} {
		if token := connect("new-"+c.by+c.access, c.by, c.access); !pgAllowed(t, p, token, "read:skill_evidence") {
			t.Fatal(c)
		}
	}
	if err := p.migrateSchema(testCtx, schemaMigrations()); err != nil {
		t.Fatal(err)
	}
}
