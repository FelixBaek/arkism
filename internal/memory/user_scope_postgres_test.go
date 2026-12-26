package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// userScopeEnv is one project shared by two people (alice, bob), an owner who administers it
// (as_user:*) and an agent that works for alice (as_user:team:alice). Everyone holds '*'.
type userScopeEnv struct {
	admin, app                 *Postgres
	svc                        *Service
	server                     *httptest.Server
	alice, bob, owner, aliceAI string
	project, aliceS, bobS      Scope
}

func newUserScopeEnv(t *testing.T) *userScopeEnv {
	t.Helper()
	admin := isolatedPostgres(t)
	app := restrictedPostgres(t, admin)
	var appRole string
	if err := app.pool.QueryRow(testCtx, "SELECT current_user").Scan(&appRole); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(testCtx, "GRANT SELECT,INSERT,UPDATE,DELETE ON execution_traces,source_events,entities,relations,retrieval_traces,sync_tombstones,sync_mutations TO "+pgx.Identifier{appRole}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	return userScopeEnvOn(t, admin, app)
}

func userScopeEnvOn(t *testing.T, admin, app *Postgres) *userScopeEnv {
	t.Helper()
	e := &userScopeEnv{admin: admin, app: app, project: Scope{WorkspaceID: "ws-team", ProjectID: "team"},
		alice: testPrincipalToken("user scope alice"), bob: testPrincipalToken("user scope bob"),
		owner: testPrincipalToken("user scope owner"), aliceAI: testPrincipalToken("user scope alice agent")}
	e.aliceS = Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:alice"}
	e.bobS = Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:bob"}
	for _, g := range []PrincipalGrant{
		{PrincipalID: "team:alice", Role: roleHuman, Token: e.alice, Actions: []string{"*"}},
		{PrincipalID: "team:bob", Role: roleHuman, Token: e.bob, Actions: []string{"*"}},
		{PrincipalID: "team:owner", Role: roleHuman, Token: e.owner, Actions: []string{"*", AsUserAction + "*"}},
		{PrincipalID: "agent:alice", Role: "agent", Token: e.aliceAI, Actions: []string{"*", AsUserAction + "team:alice"}},
	} {
		g.OrganizationID, g.ProjectID = e.project.WorkspaceID, e.project.ProjectID
		if err := admin.ProvisionPrincipal(testCtx, g); err != nil {
			t.Fatal(err)
		}
	}
	auth, err := NewPostgresAuthorizer(e.app)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = &Service{Repo: e.app, Auth: auth, CandidateDailyLimit: 100}
	e.server = httptest.NewServer(Handler(e.svc))
	t.Cleanup(e.server.Close)
	return e
}

func (e *userScopeEnv) call(t *testing.T, token, method, path string, payload any, out any) int {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.server.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: %v %s", method, path, err, data)
		}
	}
	return res.StatusCode
}

func (e *userScopeEnv) want(t *testing.T, code int, token, method, path string, payload any) {
	t.Helper()
	if got := e.call(t, token, method, path, payload, nil); got != code {
		t.Fatalf("%s %s = %d, want %d", method, path, got, code)
	}
}

// propose stores one candidate that waits for review in scope.
func (e *userScopeEnv) propose(t *testing.T, proposer string, scope Scope, text string) Record {
	t.Helper()
	var src, cand Record
	if code := e.call(t, proposer, "POST", "/v1/sources", sourceInput(CreateInput{Scope: scope, Text: text + " (source)"}), &src); code != 201 {
		t.Fatalf("source %d", code)
	}
	in := candidateInput(CreateInput{Scope: scope, Text: text, Keywords: []string{"quokka"}, Sources: refs(src), Generator: &Generator{Model: "synthetic", PromptVersion: "1", PipelineVersion: "1"}})
	if code := e.call(t, proposer, "POST", "/v1/memory_candidates", in, &cand); code != 201 {
		t.Fatalf("candidate %d", code)
	}
	return cand
}

// remember stores one approved memory in scope: the agent proposes it, a person approves it.
func (e *userScopeEnv) remember(t *testing.T, proposer, approver string, scope Scope, text string) Record {
	t.Helper()
	cand := e.propose(t, proposer, scope, text)
	var mem Record
	if code := e.call(t, approver, "POST", "/v1/memory_candidates/"+cand.ID+"/review", CandidateReviewInput{Scope: scope, ExpectedRevision: cand.Revision, Action: "approve"}, &mem); code != 200 {
		t.Fatalf("approve %d", code)
	}
	return mem
}

func (e *userScopeEnv) search(t *testing.T, token string, scope Scope) []string {
	t.Helper()
	var out ContextBundle
	if code := e.call(t, token, "POST", "/v1/search", SearchInput{Scope: scope, Query: "quokka", Modes: []string{"exact", "fts"}, BudgetTokens: 2000, TokenEncoding: "cl100k_base"}, &out); code != 200 {
		t.Fatalf("search %d", code)
	}
	ids := []string{}
	for _, h := range out.Items {
		ids = append(ids, h.ID)
	}
	return ids
}

func userScopeQuery(s Scope) string {
	v := url.Values{"workspace_id": {s.WorkspaceID}, "project_id": {s.ProjectID}}
	if s.UserID != "" {
		v.Set("user_id", s.UserID)
	}
	if s.AgentID != "" {
		v.Set("agent_id", s.AgentID)
	}
	return v.Encode()
}

func hasID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// E2E round 3 B3: two people in one project. Bob must not reach Alice's user scope through any
// read path, the project-level scope stays shared, the owner and Alice's agent reach it.
func TestPostgresUserScopeIsolation(t *testing.T) {
	e := newUserScopeEnv(t)
	private := e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	shared := e.remember(t, e.aliceAI, e.alice, e.project, "The team quokka board lives in the shared wiki")
	t.Run("bob_refused_on_every_path", func(t *testing.T) { e.bobRefused(t, private) })
	t.Run("project_scope_is_shared", func(t *testing.T) { e.projectShared(t, private, shared) })
	t.Run("alice_her_agent_and_the_owner_reach_it", func(t *testing.T) { e.aliceReached(t, private) })
	t.Run("whole_space_changes_need_an_administrator", func(t *testing.T) { e.wholeSpaceRefused(t, private) })
}

func (e *userScopeEnv) bobRefused(t *testing.T, private Record) {
	q := userScopeQuery(e.aliceS)
	e.want(t, 403, e.bob, "POST", "/v1/search", SearchInput{Scope: e.aliceS, Query: "quokka", Modes: []string{"exact", "fts"}})
	for _, path := range []string{
		"/v1/memories?" + q,
		"/v1/memories/" + private.ID + "?" + q,
		"/v1/memories/" + private.ID + "/sources?" + q,
		"/v1/memory_candidates?" + q,
		"/v1/recalls?" + q + "&q=quokka",
		"/v1/memory-graph?" + q,
		"/v1/entities/graph?" + q,
		"/v1/entities?" + q,
		"/v1/retrieval-traces?" + q,
		"/v1/retrieval-traces?" + userScopeQuery(e.project),
		"/v1/sync/pull?" + q,
		"/v1/wiki/pages?" + q,
		"/v1/digests/user/context?" + q,
	} {
		e.want(t, 403, e.bob, "GET", path, nil)
	}
	e.want(t, 403, e.bob, "POST", "/v1/context/build", map[string]any{"scope": e.aliceS, "query": "quokka"})
	e.want(t, 403, e.bob, "DELETE", "/v1/memories/"+private.ID, ChangeInput{Scope: e.aliceS, ExpectedRevision: private.Revision})
	e.want(t, 403, e.bob, "POST", "/v1/memories/"+private.ID+"/supersede", SupersedeInput{Scope: e.aliceS, ExpectedRevision: private.Revision, Reason: "x", NewContent: "y"})
	e.want(t, 403, e.bob, "POST", "/v1/sources", sourceInput(CreateInput{Scope: e.aliceS, Text: "planted by bob"}))
	e.want(t, 403, e.aliceAI, "POST", "/v1/search", SearchInput{Scope: e.bobS, Query: "quokka", Modes: []string{"exact", "fts"}})
}

func (e *userScopeEnv) projectShared(t *testing.T, private, shared Record) {
	for _, token := range []string{e.alice, e.bob, e.owner, e.aliceAI} {
		if ids := e.search(t, token, e.project); !hasID(ids, shared.ID) || hasID(ids, private.ID) {
			t.Fatalf("project search %v", ids)
		}
	}
	if ids := e.search(t, e.bob, e.bobS); len(ids) != 0 {
		t.Fatalf("bob's own scope shows %v", ids)
	}
	e.want(t, 200, e.bob, "GET", "/v1/retrieval-traces?"+userScopeQuery(e.bobS), nil)
}

func (e *userScopeEnv) aliceReached(t *testing.T, private Record) {
	for _, token := range []string{e.alice, e.aliceAI, e.owner} {
		if ids := e.search(t, token, e.aliceS); !hasID(ids, private.ID) {
			t.Fatalf("user scope search %v", ids)
		}
		e.want(t, 200, token, "GET", "/v1/memories/"+private.ID+"?"+userScopeQuery(e.aliceS), nil)
	}
	e.want(t, 200, e.owner, "GET", "/v1/retrieval-traces?"+userScopeQuery(e.project), nil)
}

func (e *userScopeEnv) wholeSpaceRefused(t *testing.T, private Record) {
	if _, err := e.svc.ClearSpaceMemories(ContextWithPostgresToken(testCtx, e.bob), e.bob, e.project, e.project.ProjectID, ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("member cleared the space: %v", err)
	}
	if _, err := e.svc.DeleteSpace(ContextWithPostgresToken(testCtx, e.alice), e.alice, e.project, e.project.ProjectID); !errors.Is(err, ErrDenied) {
		t.Fatalf("member erased the space: %v", err)
	}
	if _, err := e.svc.RenameSpace(ContextWithPostgresToken(testCtx, e.bob), e.bob, e.project, SpaceRenameInput{ProjectID: "elsewhere"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("member renamed the space: %v", err)
	}
	if got, err := e.app.Get(ContextWithPostgresToken(testCtx, e.owner), colMemories, e.aliceS, private.ID); err != nil || got.Status != statusActive {
		t.Fatalf("memory changed: %+v %v", got, err)
	}
}

// Forced RLS refuses other people's user scopes even when the service check is bypassed.
func TestPostgresUserScopeRLS(t *testing.T) {
	e := newUserScopeEnv(t)
	private := e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	count := func(token, table, col string) int {
		t.Helper()
		var n int
		ctx := ContextWithPostgresToken(testCtx, token)
		if err := e.app.q().QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE "+col+"=$1 AND project_id=$2 AND user_id=$3", e.aliceS.WorkspaceID, e.aliceS.ProjectID, e.aliceS.UserID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for table, col := range map[string]string{"memory_records": "workspace_id", "source_events": "organization_id", "entities": "organization_id", "relations": "organization_id"} {
		if n := count(e.bob, table, col); n != 0 {
			t.Fatalf("bob sees %d rows of alice in %s", n, table)
		}
	}
	for _, token := range []string{e.alice, e.aliceAI, e.owner} {
		if n := count(token, "memory_records", "workspace_id"); n == 0 {
			t.Fatal("alice's rows hidden from a principal that may read them")
		}
	}
	bob := ContextWithPostgresToken(testCtx, e.bob)
	if _, err := e.app.Get(bob, colMemories, e.aliceS, private.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob read alice's memory: %v", err)
	}
	tag, err := e.app.q().Exec(bob, "UPDATE memory_records SET updated_at=updated_at WHERE user_id=$1", e.aliceS.UserID)
	if err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("bob updated alice's rows: %v %v", tag, err)
	}
	now := time.Now().UTC()
	planted := Record{ID: ID(), Scope: e.aliceS, Kind: "semantic", Status: statusActive, Revision: 1, Text: "planted", CreatedAt: now, UpdatedAt: now}
	if err := e.app.Insert(bob, colMemories, planted); err == nil {
		t.Fatal("bob wrote into alice's user scope")
	}
	// '*' grants every action, never every user: a principal named '*' gains nothing either.
	var subjects []string
	rows, err := e.app.q().Query(bob, "SELECT subject FROM arkism.permitted_user_scopes() ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, s)
	}
	rows.Close()
	if len(subjects) != 1 || subjects[0] != "team:bob" {
		t.Fatalf("bob's user scopes %v", subjects)
	}
}

// Migration 0020 keeps single-person installs working: the only person of a project administers
// it and the project's agents act for that person; a shared project gets no such grant.
func TestPostgresUserScopeMigrationBackfill(t *testing.T) {
	admin := isolatedPostgresSchema(t, false)
	ctx := context.Background()
	migrations := schemaMigrations()
	before := 0
	for before < len(migrations) && migrations[before].version < 20 {
		before++
	}
	if err := admin.migrateSchema(ctx, migrations[:before]); err != nil {
		t.Fatal(err)
	}
	solo := Scope{WorkspaceID: "default", ProjectID: "default"}
	team := Scope{WorkspaceID: "default", ProjectID: "team"}
	for _, g := range []PrincipalGrant{
		{PrincipalID: "management:owner", Role: roleHuman, OrganizationID: solo.WorkspaceID, ProjectID: solo.ProjectID},
		{PrincipalID: "agent", Role: "agent", OrganizationID: solo.WorkspaceID, ProjectID: solo.ProjectID},
		{PrincipalID: "worker", Role: roleService, OrganizationID: solo.WorkspaceID, ProjectID: solo.ProjectID},
		{PrincipalID: "team:alice", Role: roleHuman, OrganizationID: team.WorkspaceID, ProjectID: team.ProjectID},
		{PrincipalID: "team:bob", Role: roleHuman, OrganizationID: team.WorkspaceID, ProjectID: team.ProjectID},
		{PrincipalID: "team:agent", Role: "agent", OrganizationID: team.WorkspaceID, ProjectID: team.ProjectID},
	} {
		g.Token, g.Actions = testPrincipalToken("backfill "+g.PrincipalID), []string{"*"}
		if err := admin.ProvisionPrincipal(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if err := admin.migrateSchema(ctx, migrations); err != nil {
		t.Fatal(err)
	}
	rows, err := admin.q().Query(ctx, "SELECT principal_id||'@'||project_id||'='||action FROM arkism.principal_permissions WHERE action LIKE 'as\\_user:%' ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	want := []string{"agent@default=as_user:management:owner", "management:owner@default=as_user:*"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("backfill %v, want %v", got, want)
	}
}

// A delegated credential works for its person only: an OAuth grant for the person who approved it,
// an API key for its user while its creator may act for that user. Revoking either ends it.
func TestPostgresUserScopeDelegatedCredentials(t *testing.T) {
	e := newUserScopeEnv(t)
	private := e.remember(t, e.aliceAI, e.alice, e.aliceS, "Alice keeps her draft OKRs in the quokka notebook")
	ws, project := e.project.WorkspaceID, e.project.ProjectID
	delegate := func(id, seed string) string {
		token := testPrincipalToken(seed)
		if err := e.admin.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: id, Role: "agent", Token: token, OrganizationID: ws, ProjectID: project, Actions: []string{"*"}}); err != nil {
			t.Fatal(err)
		}
		return token
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.admin.q().Exec(testCtx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	grant, aliceKey, bobKey := "0123456789abcdef0123456789abcdef", "a0000000000000000000000000000001", "b0000000000000000000000000000002"
	oauth := delegate("oauth:"+grant, "user scope oauth grant")
	exec(`INSERT INTO arkism.oauth_clients(client_id,client_name,redirect_uris) VALUES('client_0123456789abcdefghij','Assistant',ARRAY['https://example.test/cb'])`)
	exec(`INSERT INTO arkism.oauth_grants(id,client_id,workspace_id,project_id,access,resource,granted_by,access_expires_at) VALUES($1,'client_0123456789abcdefghij',$2,$3,'read','https://mcp.example.test/mcp','team:alice',now()+interval '1 hour')`, grant, ws, project)
	alicesKey := delegate("app:"+aliceKey, "user scope alice key")
	forged := delegate("app:"+bobKey, "user scope forged key")
	key := `INSERT INTO arkism.api_keys(id,name,hint,workspace_id,project_id,user_id,access,created_by,expires_at) VALUES($1,'k','ark_abcdef',$2,$3,'team:alice','read',$4,now()+interval '1 hour')`
	exec(key, aliceKey, ws, project, "team:alice")
	exec(key, bobKey, ws, project, "team:bob") // Bob mints a key bound to Alice: it must not open her scope.
	for _, token := range []string{oauth, alicesKey} {
		if ids := e.search(t, token, e.aliceS); !hasID(ids, private.ID) {
			t.Fatalf("delegated credential misses its person's scope: %v", ids)
		}
		e.want(t, 403, token, "POST", "/v1/search", SearchInput{Scope: e.bobS, Query: "quokka", Modes: []string{"exact", "fts"}})
	}
	e.want(t, 403, forged, "POST", "/v1/search", SearchInput{Scope: e.aliceS, Query: "quokka", Modes: []string{"exact", "fts"}})
	exec(`UPDATE arkism.oauth_grants SET revoked_at=now(), revoke_reason='owner' WHERE id=$1`, grant)
	exec(`UPDATE arkism.api_keys SET revoked_at=now(), revoke_reason='owner' WHERE id=$1`, aliceKey)
	for _, token := range []string{oauth, alicesKey} {
		e.want(t, 403, token, "POST", "/v1/search", SearchInput{Scope: e.aliceS, Query: "quokka", Modes: []string{"exact", "fts"}})
	}
}
