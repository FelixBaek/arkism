package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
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
	auth, err := NewPostgresAuthorizer(app)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(c.docs.serve))
	t.Cleanup(srv.Close)
	c.svc = &Service{Repo: app, Auth: auth, ConnectorKey: make([]byte, 32), ConnectorApps: map[string]ConnectorApp{"testapp": {ClientID: "client-1", ClientSecret: "secret-1"}},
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
