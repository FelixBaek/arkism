package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// connectorDB is the connector server on PostgreSQL with row-level security, so
// what a request may store depends on the database identity it carries.
type connectorDB struct {
	t     *testing.T
	h     http.Handler
	svc   *Service
	docs  *fakeDocs
	token map[string]string
}

func newConnectorDB(t *testing.T) *connectorDB {
	t.Helper()
	admin := isolatedPostgres(t)
	c := &connectorDB{t: t, docs: &fakeDocs{items: map[string]fakeDoc{}}, token: map[string]string{}}
	for principal, role := range map[string]string{"owner": roleHuman, "second": roleHuman, "worker": roleService} {
		c.token[principal] = testPrincipalToken("connector " + principal)
		for _, project := range []string{"proj-a", "proj-b"} {
			if err := admin.ProvisionPrincipal(context.Background(), PrincipalGrant{PrincipalID: principal, Role: role, Token: c.token[principal],
				OrganizationID: "org-a", ProjectID: project, Actions: []string{"*", "as_user:" + principal}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	app := restrictedPostgres(t, admin)
	var appRole string
	if err := app.pool.QueryRow(context.Background(), "SELECT current_user").Scan(&appRole); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(context.Background(), "GRANT SELECT,INSERT,UPDATE,DELETE ON execution_traces,source_events,entities,relations TO "+pgx.Identifier{appRole}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	auth, err := NewPostgresAuthorizer(app)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(c.docs.serve))
	t.Cleanup(srv.Close)
	c.svc = &Service{Repo: app, Auth: auth, CandidateDailyLimit: 100, ConnectorKey: make([]byte, 32), ConnectorApps: map[string]ConnectorApp{"testapp": {ClientID: "client-1", ClientSecret: "secret-1"}},
		ConnectorRedirectURL: "http://127.0.0.1:7777/v1/connectors/oauth/callback",
		connectorURLs:        map[string]string{"testdocs:token": srv.URL + "/token", "testdocs:revoke": srv.URL + "/revoke", "testdocs:api": srv.URL}}
	c.h = Handler(c.svc)
	return c
}

func connectorDBScope(project string) Scope { return Scope{WorkspaceID: "org-a", ProjectID: project} }

// call sends one request; an empty principal sends no bearer token, like a browser that follows a redirect.
func (c *connectorDB) call(principal, method, path string, body, out any) int {
	c.t.Helper()
	in := ""
	if body != nil {
		in = structuredText(body)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(in))
	if principal != "" {
		req.Header.Set("Authorization", "Bearer "+c.token[principal])
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	if s, ok := out.(*string); ok {
		*s = w.Body.String()
	} else if out != nil && w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			c.t.Fatal(err)
		}
	}
	return w.Code
}

// connect signs in to the provider the way a browser does and answers the page it lands on.
func (c *connectorDB) connect(principal string, scope Scope) (int, string) {
	c.t.Helper()
	var auth ConnectorAuthorization
	if code := c.call(principal, "POST", "/v1/connectors/testdocs/authorize", WikiScopeInput{Scope: scope}, &auth); code != http.StatusOK {
		c.t.Fatal("authorize", code)
	}
	u, err := url.Parse(auth.AuthorizationURL)
	if err != nil {
		c.t.Fatal(err)
	}
	page := ""
	code := c.call("", "GET", "/v1/connectors/oauth/callback?"+url.Values{"state": {u.Query().Get("state")}, "code": {"good"}}.Encode(), nil, &page)
	return code, page
}

func (c *connectorDB) view(principal string, scope Scope) ConnectorView {
	c.t.Helper()
	var v ConnectorView
	q := url.Values{"workspace_id": {scope.WorkspaceID}, "project_id": {scope.ProjectID}}
	if scope.UserID != "" {
		q.Set("user_id", scope.UserID)
	}
	if code := c.call(principal, "GET", "/v1/connectors/testdocs?"+q.Encode(), nil, &v); code != http.StatusOK {
		c.t.Fatal("read connector", code)
	}
	return v
}

func TestPostgresConnectorSignInComesBackWithoutABearerToken(t *testing.T) {
	c := newConnectorDB(t)
	scope := connectorDBScope("proj-a")
	if code, page := c.connect("owner", scope); code != http.StatusOK || !strings.Contains(page, "Connected") || strings.Contains(page, "Not connected") {
		t.Fatal("callback", code, page)
	}
	if v := c.view("owner", scope); v.State != connectorConnected {
		t.Fatalf("not connected after the sign-in: %+v", v)
	}
}

func TestPostgresConnectorIsPerSpace(t *testing.T) {
	c := newConnectorDB(t)
	first, second, own := connectorDBScope("proj-a"), connectorDBScope("proj-b"), connectorDBScope("proj-a")
	own.UserID = "second"
	// A connection stored before each space had its own keeps the shared id it was stored under.
	ctx := ContextWithPostgresToken(context.Background(), c.token["owner"])
	sealed, err := c.svc.sealGrant(first, "testdocs", connectorGrant{Access: "acc-1", Refresh: "ref-1"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err = c.svc.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		return tx.Insert(ctx, colConnectors, Record{ID: connectorID("testdocs"), Scope: first, Kind: connectorKind, Status: statusActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
			Connector: &Connector{Provider: "testdocs", State: connectorConnected, Owner: "owner", SealedToken: sealed, Cursor: "7"}})
	}); err != nil {
		t.Fatal(err)
	}
	if v := c.view("owner", first); v.State != connectorConnected || v.Revision != 1 {
		t.Fatalf("the earlier connection is gone: %+v", v)
	}
	for _, in := range []struct {
		principal string
		scope     Scope
	}{{"owner", second}, {"second", own}} {
		if v := c.view(in.principal, in.scope); v.State != connectorNotConnected {
			t.Fatalf("another space's connection shows in %+v: %+v", in.scope, v)
		}
		if code, page := c.connect(in.principal, in.scope); code != http.StatusOK {
			t.Fatalf("connect in %+v: %d %s", in.scope, code, page)
		}
		if v := c.view(in.principal, in.scope); v.State != connectorConnected {
			t.Fatalf("not connected in %+v: %+v", in.scope, v)
		}
	}
	// Reconnecting and disconnecting touch only their own space, the earlier record included.
	if code, _ := c.connect("owner", first); code != http.StatusOK {
		t.Fatal("reconnect", code)
	}
	if v := c.view("owner", first); v.Revision != 2 {
		t.Fatalf("reconnecting left the earlier record: %+v", v)
	}
	if code := c.call("owner", "POST", "/v1/connectors/testdocs/disconnect", ConnectorDisconnect{Scope: first}, nil); code != http.StatusOK {
		t.Fatal("disconnect", code)
	}
	if a, b, o := c.view("owner", first), c.view("owner", second), c.view("second", own); a.State != connectorNotConnected || b.State != connectorConnected || o.State != connectorConnected {
		t.Fatalf("after disconnecting one: %s %s %s", a.State, b.State, o.State)
	}
}

// sync runs the connector now.
func (c *connectorDB) sync(principal string, scope Scope) ConnectorSyncResult {
	c.t.Helper()
	var out ConnectorSyncResult
	if code := c.call(principal, "POST", "/v1/connectors/testdocs/sync", ConnectorSyncInput{Scope: scope}, &out); code != http.StatusOK {
		c.t.Fatal("sync", code)
	}
	return out
}

func (c *connectorDB) chunks(principal string, scope Scope) {
	c.t.Helper()
	if code := c.call(principal, "PATCH", "/v1/spaces/"+scope.WorkspaceID+"/"+scope.ProjectID+"/config", SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks)}, nil); code != http.StatusOK {
		c.t.Fatal("space settings", code)
	}
}

func TestPostgresConnectorBringsBackWhatItRemoved(t *testing.T) {
	c := newConnectorDB(t)
	scope := connectorDBScope("proj-a")
	c.chunks("owner", scope)
	c.connect("owner", scope)
	const text = "Project Falcon ships on Fridays."
	run := func(step string, want ConnectorStats) {
		t.Helper()
		if got := c.sync("owner", scope); got.Stats != want {
			t.Fatalf("%s: %+v, want %+v", step, got, want)
		}
	}
	waiting := func(step string) {
		t.Helper()
		var list struct{ Items []Record }
		q := url.Values{"workspace_id": {scope.WorkspaceID}, "project_id": {scope.ProjectID}, "status": {"candidate"}}
		if code := c.call("owner", "GET", "/v1/memory_candidates?"+q.Encode(), nil, &list); code != http.StatusOK || len(list.Items) != 1 || !strings.Contains(list.Items[0].Text, text) {
			t.Fatalf("%s: waiting candidates %d %+v", step, code, list.Items)
		}
	}
	c.docs.put("a", "Release plan", text)
	run("first run", ConnectorStats{Imported: 1})
	waiting("first run")
	c.docs.drop("a")
	run("page gone", ConnectorStats{Removed: 1})
	c.docs.put("a", "Release plan", text)
	run("page back", ConnectorStats{Imported: 1})
	waiting("page back")
	if code := c.call("owner", "POST", "/v1/connectors/testdocs/disconnect", ConnectorDisconnect{Scope: scope, RemoveDocuments: true}, nil); code != http.StatusOK {
		t.Fatal("disconnect", code)
	}
	c.connect("owner", scope)
	run("connected again", ConnectorStats{Imported: 1})
	waiting("connected again")

	// A text the person deleted here stays out, and the card says so.
	ctx := ContextWithPostgresToken(context.Background(), c.token["owner"])
	sources, err := c.svc.Repo.ListRecords(ctx, scope, "sources", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		if !src.PrivacyQuarantined {
			if err = c.svc.Delete(ctx, c.token["owner"], "sources", src.ID, ChangeInput{Scope: scope, ExpectedRevision: src.Revision}); err != nil {
				t.Fatal(err)
			}
		}
	}
	c.docs.drop("a")
	run("page gone after the person deleted its text", ConnectorStats{Removed: 1})
	c.docs.put("a", "Release plan", text)
	run("a text the person deleted", ConnectorStats{Skipped: 1})
	if v := c.view("owner", scope); len(v.Skipped) != 1 || v.Skipped[0] != (ExtractSkip{Locator: "Release plan", Reason: "source_deleted"}) {
		t.Fatalf("card: %+v", v.Skipped)
	}
}

// The worker and a person take turns in the same sync, each with its own database identity, and a
// person's run goes on after the request that started it is over.
func TestPostgresConnectorSyncGoesOnAcrossRuns(t *testing.T) {
	c := newConnectorDB(t)
	scope := connectorDBScope("proj-a")
	c.chunks("owner", scope)
	c.connect("owner", scope)
	if code := c.call("owner", "PATCH", "/v1/connectors/testdocs", ConnectorInput{Scope: scope, Enabled: ptr(true)}, nil); code != http.StatusOK {
		t.Fatal("schedule", code)
	}
	c.docs.page = 3
	c.docs.put("long", "Handbook", longText(3, 35))
	for _, id := range []string{"a", "b", "c", "d"} {
		c.docs.put(id, "Doc "+id, "Note "+id+" says the team ships on Fridays.")
	}
	c.svc.ConnectorSchedule, c.svc.connectorTimes = true, connectorTimes{turn: 1, answer: 1}
	turn := func() {
		t.Helper()
		if n, err := c.svc.RunConnectorSyncs(ContextWithPostgresToken(context.Background(), c.token["worker"]), c.token["worker"]); n != 1 || err != nil {
			t.Fatalf("worker turn %d %v", n, err)
		}
	}
	for range 4 { // two pages of the listing, then two chunks of the first document
		turn()
	}
	if v := c.view("owner", scope); v.Waiting != 5 || v.Items != 1 || v.Stats.Imported != 0 {
		t.Fatalf("after four turns %+v", v)
	}
	if got := c.sync("owner", scope); !got.Running {
		t.Fatalf("the request waited for the whole run: %+v", got)
	}
	v := c.view("owner", scope)
	for end := time.Now().Add(20 * time.Second); v.Running && time.Now().Before(end); v = c.view("owner", scope) {
		time.Sleep(20 * time.Millisecond)
	}
	if v.Running || v.Waiting != 0 || v.Stats != (ConnectorStats{Imported: 5}) || v.State != connectorConnected {
		t.Fatalf("in the end %+v", v)
	}
	if lists, reads := c.docs.calls(); strings.Join(lists, ",") != ",3,5" || strings.Join(reads, ",") != "long,long,a,b,c,d" {
		t.Fatalf("asked for lists %q and documents %q", lists, reads)
	}
	var waiting struct{ Items []Record }
	q := url.Values{"workspace_id": {scope.WorkspaceID}, "project_id": {scope.ProjectID}, "status": {"candidate"}, "limit": {"100"}}
	if code := c.call("owner", "GET", "/v1/memory_candidates?"+q.Encode(), nil, &waiting); code != http.StatusOK || len(waiting.Items) != 8 {
		t.Fatalf("candidates %d %d", code, len(waiting.Items))
	}
}

// evidence lists the texts of the space's evidence that a person can still read.
func (c *connectorDB) evidence(principal string, scope Scope) []string {
	c.t.Helper()
	rows, err := c.svc.Repo.ListRecords(ContextWithPostgresToken(context.Background(), c.token[principal]), scope, "sources", 100)
	if err != nil {
		c.t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		if live(r) && !r.PrivacyQuarantined {
			out = append(out, r.Text)
		}
	}
	return out
}

// Two items with the same text have one evidence. What was made from it stays until the last of
// them is gone, and then the evidence of every version goes.
func TestPostgresConnectorKeepsWhatAnotherItemHolds(t *testing.T) {
	c := newConnectorDB(t)
	scope := connectorDBScope("proj-a")
	c.chunks("owner", scope)
	c.connect("owner", scope)
	ctx := ContextWithPostgresToken(context.Background(), c.token["owner"])
	run := func(step string, want ConnectorStats) {
		t.Helper()
		if got := c.sync("owner", scope); got.Stats != want {
			t.Fatalf("%s: %+v, want %+v", step, got, want)
		}
	}
	waiting := func() []Record {
		t.Helper()
		rows, err := c.svc.Repo.ListRecordsByStatus(ctx, scope, "memory_candidates", "candidate", 100)
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(rows, func(r Record) bool { return r.PrivacyQuarantined })
	}
	c.docs.put("mail-1", "Release plan", "Project Falcon ships on Fridays.")
	c.docs.put("mail-2", "Release plan", "Project Falcon ships on Fridays.")
	run("the same mail twice", ConnectorStats{Imported: 2})
	first := waiting()
	if len(first) != 1 || len(c.evidence("owner", scope)) != 1 {
		t.Fatalf("waiting %+v, evidence %q", first, c.evidence("owner", scope))
	}
	c.docs.drop("mail-1")
	run("one copy gone", ConnectorStats{Removed: 1})
	if got := waiting(); len(got) != 1 || got[0].ID != first[0].ID || len(c.evidence("owner", scope)) != 1 {
		t.Fatalf("one copy gone: waiting %+v, evidence %q", got, c.evidence("owner", scope))
	}
	memory, err := c.svc.ReviewCandidate(ctx, c.token["owner"], first[0].ID, CandidateReviewInput{Scope: scope, ExpectedRevision: first[0].Revision, Action: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	c.docs.put("mail-3", "Release plan", "Project Falcon ships on Fridays.")
	run("a third copy", ConnectorStats{Imported: 1})
	c.docs.drop("mail-3")
	run("the third copy gone", ConnectorStats{Removed: 1})
	if m, err := c.svc.Repo.Get(ctx, "memories", scope, memory.ID); err != nil || m.PrivacyQuarantined || m.Status != statusActive {
		t.Fatalf("the memory went with a copy: %+v %v", m, err)
	}
	c.docs.put("mail-2", "Release plan", "Project Falcon ships on Mondays.")
	run("the last copy edited", ConnectorStats{Updated: 1})
	c.docs.drop("mail-2")
	run("the last copy gone", ConnectorStats{Removed: 1})
	if m, err := c.svc.Repo.Get(ctx, "memories", scope, memory.ID); err == nil && !m.PrivacyQuarantined || len(waiting()) != 0 || len(c.evidence("owner", scope)) != 0 {
		t.Fatalf("after the last copy: memory %+v %v, waiting %+v, evidence %q", m, err, waiting(), c.evidence("owner", scope))
	}
}

// Where a space keeps no document text, two items without a link still have their own evidence.
func TestPostgresConnectorItemsWithoutStoredTextDoNotShare(t *testing.T) {
	c := newConnectorDB(t)
	scope := connectorDBScope("proj-a")
	if code := c.call("owner", "PATCH", "/v1/spaces/org-a/proj-a/config", SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks), StoreDocumentText: ptr(false)}, nil); code != http.StatusOK {
		t.Fatal("space settings", code)
	}
	c.connect("owner", scope)
	c.docs.put("mail-1", "Release plan", "Project Falcon ships on Fridays.")
	c.docs.put("mail-2", "Tabs", "The team indents with tabs.")
	if got := c.sync("owner", scope); got.Stats != (ConnectorStats{Imported: 2}) || len(c.evidence("owner", scope)) != 2 {
		t.Fatalf("%+v, evidence %q", got, c.evidence("owner", scope))
	}
}
