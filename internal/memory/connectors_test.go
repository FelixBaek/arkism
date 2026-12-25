package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocs is a provider server for the connector tests: an OAuth token
// endpoint, a change feed the test edits between runs and the documents it names.
type fakeDocs struct {
	mu       sync.Mutex
	items    map[string]fakeDoc
	removed  []string
	version  int
	page     int // changes per answer; 0 gives all of them at once
	limited  bool
	expire   string         // an access token the API refuses as expired
	once     string         // set: the one good refresh token ref-N, used up by its use; only acc-N is good with it
	stale    string         // a feed cursor it no longer knows
	fail     map[string]int // documents it answers with an error status
	onRead   func(id string)
	onToken  func() // before a renewed grant is handed out
	grants   []url.Values
	revoked  []string
	accesses []string
	lists    []string // the feed cursors asked for
	reads    []string // the documents read
}

type fakeDoc struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Text    string `json:"-"`
	Version int    `json:"-"`
}

func (f *fakeDocs) put(id, title, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version++
	f.items[id] = fakeDoc{ID: id, Title: title, Text: text, Version: f.version}
	f.removed = removeString(f.removed, id)
}

func (f *fakeDocs) drop(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version++
	delete(f.items, id)
	f.removed = append(f.removed, id)
}

func (f *fakeDocs) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/token":
		_ = r.ParseForm()
		f.grants = append(f.grants, r.PostForm)
		f.token(w, r.PostForm)
	case "/revoke":
		_ = r.ParseForm()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
	case "/api/changes", "/api/doc":
		access := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.accesses = append(f.accesses, access)
		switch {
		case f.limited:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case access == f.expire || !strings.HasPrefix(access, "acc-") || f.once != "" && access[4:] != f.once[4:]:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/doc":
			f.doc(w, r.URL.Query().Get("id"))
		default:
			f.changes(w, r.URL.Query().Get("cursor"))
		}
	default:
		http.NotFound(w, r)
	}
}

// doc answers with one document's text.
func (f *fakeDocs) doc(w http.ResponseWriter, id string) {
	f.reads = append(f.reads, id)
	if f.onRead != nil {
		f.mu.Unlock()
		f.onRead(id)
		f.mu.Lock()
	}
	d, ok := f.items[id]
	switch {
	case f.fail[id] != 0:
		w.WriteHeader(f.fail[id])
	case !ok:
		w.WriteHeader(http.StatusNotFound)
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"text": d.Text})
	}
}

// set changes the server's settings between two runs.
func (f *fakeDocs) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// calls returns the feed cursors and documents asked for since the last call.
func (f *fakeDocs) calls() (lists, reads []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	lists, reads, f.lists, f.reads = f.lists, f.reads, nil, nil
	return lists, reads
}

func (f *fakeDocs) token(w http.ResponseWriter, form url.Values) {
	if form.Get("client_id") != "client-1" || form.Get("client_secret") != "secret-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case form.Get("grant_type") == "authorization_code" && form.Get("code") == "good" && form.Get("code_verifier") != "":
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "acc-1", "refresh_token": "ref-1", "expires_in": 3600})
	case form.Get("grant_type") == "refresh_token" && f.once != "":
		if form.Get("refresh_token") != f.once {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := len(f.grants)
		f.once = fmt.Sprintf("ref-%d", n)
		if ready := f.onToken; ready != nil {
			f.onToken = nil
			f.mu.Unlock()
			ready()
			f.mu.Lock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprintf("acc-%d", n), "refresh_token": fmt.Sprintf("ref-%d", n), "expires_in": 3600})
	case form.Get("grant_type") == "refresh_token" && form.Get("refresh_token") == "ref-1":
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "acc-2", "expires_in": 3600})
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// changes answers with what changed since the cursor, oldest first; more says that the page was full.
func (f *fakeDocs) changes(w http.ResponseWriter, cursor string) {
	f.lists = append(f.lists, cursor)
	if cursor != "" && cursor == f.stale {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	since := 0
	_ = json.Unmarshal([]byte(cursor), &since)
	changed := []fakeDoc{}
	for _, d := range f.items {
		if d.Version > since {
			changed = append(changed, d)
		}
	}
	slices.SortFunc(changed, func(a, b fakeDoc) int { return a.Version - b.Version })
	out := map[string]any{"items": changed, "removed": f.removed, "cursor": fmt.Sprint(f.version)}
	if f.page > 0 && len(changed) > f.page {
		changed = changed[:f.page]
		out = map[string]any{"items": changed, "cursor": fmt.Sprint(changed[f.page-1].Version), "more": true}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// The test provider reads the fake change feed.
func init() {
	registerConnector(&connectorProvider{name: "testdocs", description: "test documents", api: "https://docs.invalid",
		oauth: connectorOAuth{App: "testapp", AuthURL: "https://docs.invalid/authorize", TokenURL: "https://docs.invalid/token", RevokeURL: "https://docs.invalid/revoke", Scopes: []string{"read"}},
		list: func(ctx context.Context, c *connectorCall, _ ConnectorConfig, cursor string) (connectorPage, error) {
			var res struct {
				Items   []fakeDoc
				Removed []string
				Cursor  string
				More    bool
			}
			if err := c.getJSON(ctx, "/api/changes", url.Values{"cursor": {cursor}}, &res); err != nil {
				return connectorPage{}, err
			}
			page := connectorPage{Removed: res.Removed, Cursor: res.Cursor, More: res.More}
			for _, it := range res.Items {
				ref := ConnectorRef{ID: it.ID, Title: it.Title}
				if !strings.HasPrefix(it.ID, "mail-") { // a mail has no link
					ref.URL = "https://docs.invalid/d/" + it.ID
				}
				page.Items = append(page.Items, ref)
			}
			return page, nil
		},
		read: func(ctx context.Context, c *connectorCall, ref *ConnectorRef) (string, error) {
			var res struct{ Text string }
			err := c.getJSON(ctx, "/api/doc", url.Values{"id": {ref.ID}}, &res)
			return res.Text, err
		}})
}

func connectorFixture(t *testing.T) (*fixture, *fakeDocs) {
	t.Helper()
	f := newFixture(t)
	docs := &fakeDocs{items: map[string]fakeDoc{}}
	srv := httptest.NewServer(http.HandlerFunc(docs.serve))
	t.Cleanup(srv.Close)
	f.svc.ConnectorKey = make([]byte, 32)
	f.svc.ConnectorApps = map[string]ConnectorApp{"testapp": {ClientID: "client-1", ClientSecret: "secret-1"}}
	f.svc.ConnectorRedirectURL = "http://127.0.0.1:7777/v1/connectors/oauth/callback"
	f.svc.connectorURLs = map[string]string{"testdocs:token": srv.URL + "/token", "testdocs:revoke": srv.URL + "/revoke", "testdocs:api": srv.URL}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks)}, false); err != nil {
		t.Fatal(err)
	}
	return f, docs
}

// connectTestDocs runs the authorization flow the way a browser would.
func connectTestDocs(t *testing.T, f *fixture) {
	t.Helper()
	auth, err := f.svc.AuthorizeConnector(testCtx, f.human, "testdocs", WikiScopeInput{Scope: scopeA})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(auth.AuthorizationURL)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("redirect_uri") != f.svc.ConnectorRedirectURL || q.Get("client_id") != "client-1" {
		t.Fatalf("authorize url %s", auth.AuthorizationURL)
	}
	if err = completeTestDocs(f, auth); err != nil {
		t.Fatal(err)
	}
	// A state is used once.
	if err = completeTestDocs(f, auth); !errors.Is(err, ErrInvalid) {
		t.Fatalf("state replay %v", err)
	}
}

// completeTestDocs comes back from the provider's sign-in page.
func completeTestDocs(f *fixture, auth ConnectorAuthorization) error {
	u, _ := url.Parse(auth.AuthorizationURL)
	_, err := f.svc.CompleteConnector(testCtx, u.Query().Get("state"), "good", "")
	return err
}

// longText has parts of n sentences, each of which is a chunk of its own.
func longText(parts, n int) string {
	var b strings.Builder
	for i := range parts {
		fmt.Fprintf(&b, "Part %d. %s\n\n", i, strings.Repeat("The team ships on Fridays. ", n))
	}
	return b.String()
}

func TestConnectorOwnerOnlyAndOffByDefault(t *testing.T) {
	f := newFixture(t)
	list, err := f.svc.ListConnectors(testCtx, f.human, scopeA)
	if err != nil || list.Scheduled {
		t.Fatalf("list %+v %v", list, err)
	}
	for _, v := range list.Items {
		if v.Available || v.Enabled || v.State != connectorNotConnected {
			t.Fatalf("connector on by default: %+v", v)
		}
	}
	if _, err = f.svc.ListConnectors(testCtx, f.agent, scopeA); !errors.Is(err, ErrDenied) {
		t.Fatalf("agent %v", err)
	}
	other := Scope{WorkspaceID: "ws-a", ProjectID: "proj-a", UserID: "human-2"}
	if _, err = f.svc.GetConnector(testCtx, f.human, other, "testdocs"); !errors.Is(err, ErrDenied) {
		t.Fatalf("other person's space %v", err)
	}
	if _, err = f.svc.GetConnector(testCtx, f.human, scopeA, "nope"); !errors.Is(err, errConnectorUnknown) {
		t.Fatalf("unknown %v", err)
	}
	if _, err = f.svc.AuthorizeConnector(testCtx, f.human, "testdocs", WikiScopeInput{Scope: scopeA}); !errors.Is(err, errConnectorNotConfigured) {
		t.Fatalf("unconfigured %v", err)
	}
	on := true
	if _, err = f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Enabled: &on}); !errors.Is(err, errConnectorNotConnected) {
		t.Fatalf("schedule before connect %v", err)
	}
	bad := 5
	if _, err = f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Interval: &bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("interval %v", err)
	}
	if code, status := errorResponse(errConnectorNotConnected); code != "connector_not_connected" || status != http.StatusConflict {
		t.Fatalf("code %s %d", code, status)
	}
}

func TestConnectorGrantIsSealedAndNeverShown(t *testing.T) {
	f, docs := connectorFixture(t)
	connectTestDocs(t, f)
	r, err := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if err != nil || r.Connector == nil || r.Connector.State != connectorConnected || r.Connector.Owner != "human-1" {
		t.Fatalf("record %+v %v", r, err)
	}
	raw, _ := json.Marshal(r)
	view, _ := f.svc.GetConnector(testCtx, f.human, scopeA, "testdocs")
	shown, _ := json.Marshal(view)
	for _, b := range []string{string(raw), string(shown), r.Connector.SealedToken} {
		if strings.Contains(b, "acc-1") || strings.Contains(b, "ref-1") {
			t.Fatalf("token in the clear: %s", b)
		}
	}
	if g, err := f.svc.openGrant(scopeA, "testdocs", r.Connector.SealedToken); err != nil || g.Access != "acc-1" || g.Refresh != "ref-1" {
		t.Fatalf("grant %+v %v", g, err)
	}
	// The grant is bound to its space: another scope cannot open it.
	if _, err := f.svc.openGrant(scopeB, "testdocs", r.Connector.SealedToken); err == nil {
		t.Fatal("grant opened under another scope")
	}
	if len(docs.grants) != 1 || docs.grants[0].Get("redirect_uri") != f.svc.ConnectorRedirectURL {
		t.Fatalf("grants %+v", docs.grants)
	}
	if _, err := f.svc.CompleteConnector(testCtx, "unknown-state", "good", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown state %v", err)
	}
	out, err := f.svc.DisconnectConnector(testCtx, f.human, "testdocs", ConnectorDisconnect{Scope: scopeA})
	if err != nil || out.State != connectorNotConnected || len(docs.revoked) != 1 || docs.revoked[0] != "ref-1" {
		t.Fatalf("disconnect %+v %v %v", out, err, docs.revoked)
	}
	if r, _ = connectorDoc(testCtx, f.repo, scopeA, "testdocs"); r.Connector.SealedToken != "" {
		t.Fatal("grant kept after disconnect")
	}
}

func TestConnectorSyncImportsUpdatesAndDeletes(t *testing.T) {
	f, docs := connectorFixture(t)
	connectTestDocs(t, f)
	docs.put("a", "Release plan", "Project Falcon ships on Fridays.")
	docs.put("b", "Tabs", "The team indents with tabs.")

	dry, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA, DryRun: true})
	if err != nil || !dry.DryRun || dry.Stats.Imported != 2 || len(dry.Preview) != 2 || len(f.repo.rows("memory_candidates")) != 0 {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	if r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs"); r.Connector.Cursor != "" || len(r.Connector.Items) != 0 {
		t.Fatalf("dry run stored %+v", r.Connector)
	}

	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 2 || got.State != connectorConnected || len(f.repo.rows("memory_candidates")) != 2 {
		t.Fatalf("sync %+v %v candidates=%d", got, err, len(f.repo.rows("memory_candidates")))
	}
	c := connectorCandidate(f, "Project Falcon ships on Fridays.")
	if c.ID == "" || !containsString(c.Tags, "meta:connector=testdocs") {
		t.Fatalf("candidate %+v", c)
	}
	src := connectorSource(t, f, "Project Falcon")
	if src.SourceRef != "testdocs:https://docs.invalid/d/a" {
		t.Fatalf("source provenance %q", src.SourceRef)
	}

	// Nothing changed: the cursor skips everything.
	again, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil || again.Stats != (ConnectorStats{}) {
		t.Fatalf("again %+v %v", again, err)
	}

	docs.put("a", "Release plan", "Project Falcon ships on Thursdays.")
	docs.drop("b")
	next, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil || next.Stats.Updated != 1 || next.Stats.Removed != 1 {
		t.Fatalf("update/remove %+v %v", next, err)
	}
	r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if _, ok := r.Connector.Items["b"]; ok || len(r.Connector.Items) != 1 || len(r.Connector.Pending) != 0 {
		t.Fatalf("items %+v pending %v", r.Connector.Items, r.Connector.Pending)
	}
	tabs := connectorCandidate(f, "The team indents with tabs.")
	if tabs.Status != "rejected" {
		t.Fatalf("removed item's candidate %s", tabs.Status)
	}
}

// connectorSource is the evidence source holding text.
func connectorSource(t *testing.T, f *fixture, text string) Record {
	t.Helper()
	for _, s := range f.repo.rows("sources") {
		if strings.Contains(s.Text, text) {
			return s
		}
	}
	t.Fatalf("no source holds %q", text)
	return Record{}
}

// A page that left the service and came back, or a service connected again, is stored again
// with the same text; only a text a person deleted here stays out, and the card says which.
func TestConnectorBringsBackWhatItRemoved(t *testing.T) {
	f, docs := connectorFixture(t)
	connectTestDocs(t, f)
	const text = "Project Falcon ships on Fridays."
	run := func(want ConnectorStats) ConnectorSyncResult {
		t.Helper()
		got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
		if err != nil || got.Stats != want {
			t.Fatalf("sync %+v %v, want %+v", got, err, want)
		}
		return got
	}
	docs.put("a", "Release plan", text)
	run(ConnectorStats{Imported: 1})
	docs.drop("a")
	run(ConnectorStats{Removed: 1})
	docs.put("a", "Release plan", text)
	run(ConnectorStats{Imported: 1})
	if c := connectorCandidate(f, text); c.Status != "candidate" {
		t.Fatalf("a restored page gives no candidate: %+v", c)
	}
	if _, err := f.svc.DisconnectConnector(testCtx, f.human, "testdocs", ConnectorDisconnect{Scope: scopeA, RemoveDocuments: true}); err != nil {
		t.Fatal(err)
	}
	connectTestDocs(t, f)
	run(ConnectorStats{Imported: 1})
	if c := connectorCandidate(f, text); c.Status != "candidate" {
		t.Fatalf("a service connected again gives no candidate: %+v", c)
	}

	src := connectorSource(t, f, "Falcon")
	if err := f.svc.Delete(testCtx, f.human, "sources", src.ID, ChangeInput{Scope: scopeA, ExpectedRevision: src.Revision}); err != nil {
		t.Fatal(err)
	}
	docs.drop("a")
	run(ConnectorStats{Removed: 1})
	docs.put("a", "Release plan", text)
	got := run(ConnectorStats{Skipped: 1})
	want := []ExtractSkip{{Locator: "Release plan", Reason: "source_deleted"}}
	v, err := f.svc.GetConnector(testCtx, f.human, scopeA, "testdocs")
	if err != nil || !slices.Equal(got.Skipped, want) || !slices.Equal(v.Skipped, want) {
		t.Fatalf("a deleted text: run %+v, card %+v %v", got.Skipped, v.Skipped, err)
	}
	docs.put("b", "Tabs", "The team indents with tabs.")
	run(ConnectorStats{Imported: 1})
	if v, err = f.svc.GetConnector(testCtx, f.human, scopeA, "testdocs"); err != nil || len(v.Skipped) != 0 {
		t.Fatalf("the card still lists an earlier run: %+v %v", v.Skipped, err)
	}
}

func TestConnectorSyncGatesSecretsAndWaitsOnRateLimit(t *testing.T) {
	f, docs := connectorFixture(t)
	connectTestDocs(t, f)
	docs.put("k", "Keys", "deploy key api_key=sk-abcdefghijklmnop1234567890")
	docs.put("n", "Notes", "Lunch is at noon.")
	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	// The secret is masked by the same gate as any upload, and the run says so.
	if err != nil || got.Stats.Imported != 2 || len(got.Skipped) != 1 || got.Skipped[0].Reason != "privacy_redacted:1" || got.Skipped[0].Locator != "Keys" {
		t.Fatalf("secret item %+v %v", got, err)
	}
	for _, s := range f.repo.rows("sources") {
		if strings.Contains(s.Text, "sk-abcdefghijklmnop") {
			t.Fatal("secret stored")
		}
	}
	docs.mu.Lock()
	docs.limited = true
	docs.mu.Unlock()
	before, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	limited, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil || limited.Error != "connector_rate_limited" {
		t.Fatalf("rate limited %+v %v", limited, err)
	}
	after, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if after.Connector.Cursor != before.Connector.Cursor || after.Connector.LastError != "connector_rate_limited" {
		t.Fatalf("cursor moved on a rate limit %+v", after.Connector)
	}
}

func TestConnectorRefreshesAnExpiredGrant(t *testing.T) {
	f, docs := connectorFixture(t)
	connectTestDocs(t, f)
	docs.put("a", "Plan", "Falcon ships soon.")
	docs.mu.Lock()
	docs.expire = "acc-1"
	docs.mu.Unlock()
	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 1 {
		t.Fatalf("sync %+v %v", got, err)
	}
	r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	g, err := f.svc.openGrant(scopeA, "testdocs", r.Connector.SealedToken)
	if err != nil || g.Access != "acc-2" || g.Refresh != "ref-1" {
		t.Fatalf("refreshed grant %+v %v", g, err)
	}
	// A refused refresh asks the owner to connect again.
	docs.mu.Lock()
	docs.expire = "acc-2"
	docs.mu.Unlock()
	f.svc.ConnectorApps["testapp"] = ConnectorApp{ClientID: "client-1", ClientSecret: "rotated"}
	_, err = f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	r, _ = connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if !errors.Is(err, errConnectorAuth) || r.Connector.State != connectorNeedsAuth {
		t.Fatalf("needs reauth %v %+v", err, r.Connector)
	}
}

// A server that holds only the session-archive key seals grants under a key derived from it. Once it gets a
// connector key of its own, that one seals and the derived one still opens. A grant neither opens asks the owner
// to connect again, and the provider hears nothing of it.
func TestConnectorKeyDerivedFromTheArchiveKey(t *testing.T) {
	archive := []byte(strings.Repeat("a", 32))
	derived, err := DeriveConnectorKey(archive)
	webhook, _ := DeriveWebhookKey(archive)
	space, _ := DeriveSpaceKEK(archive)
	if err != nil || len(derived) != 32 || string(derived) == string(archive) || string(derived) == string(webhook) || string(derived) == string(space) {
		t.Fatal("derived key", err, len(derived))
	}
	if _, err = DeriveConnectorKey([]byte("short")); !errors.Is(err, ErrInvalid) {
		t.Fatal("a short archive key was taken", err)
	}
	f, docs := connectorFixture(t)
	f.svc.ConnectorKey = nil
	if _, err = f.svc.AuthorizeConnector(testCtx, f.human, "testdocs", WikiScopeInput{Scope: scopeA}); !errors.Is(err, errConnectorNotConfigured) {
		t.Fatal("connecting began without a key", err)
	}
	f.svc.ConnectorKey = derived
	connectTestDocs(t, f)
	sync := func(id, text string) (ConnectorSyncResult, error) {
		t.Helper()
		docs.put(id, "Plan "+id, text)
		return f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	}
	own := []byte(strings.Repeat("o", 32))
	f.svc.ConnectorKey, f.svc.ConnectorKeyBefore = own, derived
	docs.set(func() { docs.expire = "acc-1" })
	if got, err := sync("a", "Falcon ships on Fridays."); err != nil || got.Stats.Imported != 1 {
		t.Fatalf("not read under the earlier key %+v %v", got, err)
	}
	// The grant renewed on the way needs the new key alone.
	f.svc.ConnectorKeyBefore = nil
	if got, err := sync("b", "Indent with tabs."); err != nil || got.Stats.Imported != 1 {
		t.Fatalf("not read under the new key alone %+v %v", got, err)
	}
	f.svc.ConnectorKey = derived
	calls := len(docs.accesses)
	_, err = sync("c", "Lunch is at noon.")
	v, _ := f.svc.GetConnector(testCtx, f.human, scopeA, "testdocs")
	if !errors.Is(err, errConnectorAuth) || v.State != connectorNeedsAuth || v.LastError != errConnectorAuth.Error() || v.Running || v.Items != 2 || len(docs.accesses) != calls {
		t.Fatalf("a grant nobody can open: %v %+v, %d calls", err, v, len(docs.accesses)-calls)
	}
	connectTestDocs(t, f)
	docs.set(func() { docs.expire = "" })
	if got, err := sync("d", "The office has a cat."); err != nil || got.Stats.Imported != 2 {
		t.Fatalf("connected again it did not go on %+v %v", got, err)
	}
}

func TestConnectorScheduleRunsOnlyWhenOn(t *testing.T) {
	f, _ := connectorFixture(t)
	connectTestDocs(t, f)
	on, every := true, 30
	v, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Enabled: &on, Interval: &every})
	if err != nil || !v.Enabled || v.Interval != 30 || v.NextSyncAt == nil {
		t.Fatalf("enable %+v %v", v, err)
	}
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 0 || err != nil {
		t.Fatalf("schedule off still ran %d %v", n, err)
	}
	if time.Until(*v.NextSyncAt) > time.Minute {
		t.Fatalf("first run not due %v", v.NextSyncAt)
	}
}

// connectorCandidate is the newest candidate holding the text.
func connectorCandidate(f *fixture, text string) Record {
	out := Record{}
	for _, c := range f.repo.rows("memory_candidates") {
		if strings.Contains(c.Text, text) && !c.CreatedAt.Before(out.CreatedAt) {
			out = c
		}
	}
	return out
}

// scheduledRepo lists connectors across scopes like the Postgres store.
type scheduledRepo struct{ *fakeRepo }

func (r scheduledRepo) ScheduledConnectors(_ context.Context, limit int) ([]Record, error) {
	out := []Record{}
	for _, row := range r.rows(colConnectors) {
		if row.Connector != nil && row.Connector.Enabled {
			out = append(out, row)
		}
	}
	slices.SortStableFunc(out, func(a, b Record) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	return out[:min(limit, len(out))], nil
}

func TestConnectorWorkerRunLeavesDeletesForTheOwner(t *testing.T) {
	f, docs := connectorFixture(t)
	f.svc.Repo = scheduledRepo{f.repo}
	f.svc.ConnectorSchedule = true
	f.auth.actors[f.work] = actor("worker-1", "service", true, allVerbs...)
	connectTestDocs(t, f)
	on := true
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	docs.put("a", "Plan", "Falcon ships on Fridays.")
	docs.put("b", "Tabs", "Indent with tabs.")
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
		t.Fatalf("worker run %d %v", n, err)
	}
	r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if len(r.Connector.Items) != 2 || r.Connector.NextSyncAt == nil || time.Until(*r.Connector.NextSyncAt) < 30*time.Minute {
		t.Fatalf("after worker run %+v", r.Connector)
	}
	// Not due again yet: the next pass runs nothing.
	if n, _ := f.svc.RunConnectorSyncs(testCtx, f.work); n != 0 {
		t.Fatalf("ran before due: %d", n)
	}
	docs.drop("b")
	r.Connector.NextSyncAt = ptr(time.Now().Add(-time.Second))
	if err := f.repo.Replace(testCtx, colConnectors, r, r.Revision); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
		t.Fatalf("second worker run %d %v", n, err)
	}
	r, _ = connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if len(r.Connector.Pending) != 1 || len(r.Connector.Items) != 2 {
		t.Fatalf("worker deleted or forgot the item: %+v", r.Connector)
	}
	got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA})
	r, _ = connectorDoc(testCtx, f.repo, scopeA, "testdocs")
	if err != nil || got.Stats.Removed != 1 || len(r.Connector.Pending) != 0 || len(r.Connector.Items) != 1 {
		t.Fatalf("owner run %+v %v %+v", got, err, r.Connector)
	}
}

// A worker run may not delete, so a page can come back before the owner's run: it is not deleted then.
func TestConnectorKeepsAPageThatCameBackBeforeItsDelete(t *testing.T) {
	f, docs := connectorFixture(t)
	f.svc.Repo, f.svc.ConnectorSchedule = scheduledRepo{f.repo}, true
	f.auth.actors[f.work] = actor("worker-1", "service", true, allVerbs...)
	connectTestDocs(t, f)
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "testdocs", ConnectorInput{Scope: scopeA, Enabled: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	pass := func() Connector {
		t.Helper()
		r, _ := connectorDoc(testCtx, f.repo, scopeA, "testdocs")
		r.Connector.NextSyncAt = ptr(time.Now().Add(-time.Second))
		if err := f.repo.Replace(testCtx, colConnectors, r, r.Revision); err != nil {
			t.Fatal(err)
		}
		if n, err := f.svc.RunConnectorSyncs(testCtx, f.work); n != 1 || err != nil {
			t.Fatalf("worker run %d %v", n, err)
		}
		r, _ = connectorDoc(testCtx, f.repo, scopeA, "testdocs")
		return *r.Connector
	}
	docs.put("a", "Plan", "Falcon ships on Fridays.")
	pass()
	docs.drop("a")
	if c := pass(); len(c.Pending) != 1 {
		t.Fatalf("pending %+v", c)
	}
	docs.put("a", "Plan", "Falcon ships on Fridays.")
	if c := pass(); len(c.Pending) != 0 || len(c.Items) != 1 {
		t.Fatalf("still waits to be deleted: %+v", c)
	}
	if got, err := f.svc.SyncConnector(testCtx, f.human, "testdocs", ConnectorSyncInput{Scope: scopeA}); err != nil || got.Stats.Removed != 0 {
		t.Fatalf("owner run %+v %v", got, err)
	}
	if src := connectorSource(t, f, "Falcon"); src.Status != "active" {
		t.Fatalf("source %+v", src)
	}
}

func TestConnectorCallbackPageIsPublicAndQuiet(t *testing.T) {
	f, _ := connectorFixture(t)
	h := Handler(f.svc)
	req := httptest.NewRequest(http.MethodGet, "/v1/connectors/oauth/callback?state=nope&code=x", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Not connected") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("callback %d %s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/connectors?workspace_id=ws-a&project_id=proj-a", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("list without a token %d", w.Code)
	}
}

// connectorHTTPContractResponses drives every owner route through real HTTP
// routing for the OpenAPI response validator, against the fake provider.
func connectorHTTPContractResponses(t *testing.T) []apiContractCase {
	t.Helper()
	f, docs := connectorFixture(t)
	docs.put("d1", "Plan", "Falcon ships on Fridays.")
	c := &contractHTTP{t: t, f: f, scope: scopeA, seen: map[string]bool{}}
	c.call("GET /v1/connectors", "", nil, nil)
	c.call("POST /v1/connectors/{provider}/authorize", "testdocs", WikiScopeInput{Scope: scopeA}, nil)
	connectTestDocs(t, f)
	c.call("GET /v1/connectors/{provider}", "testdocs", nil, nil)
	interval := 120
	c.call("PATCH /v1/connectors/{provider}", "testdocs", ConnectorInput{Scope: scopeA, Interval: &interval}, nil)
	c.call("POST /v1/connectors/{provider}/sync", "testdocs", ConnectorSyncInput{Scope: scopeA}, nil)
	c.call("POST /v1/connectors/{provider}/disconnect", "testdocs", ConnectorDisconnect{Scope: scopeA, RemoveDocuments: true}, nil)
	return c.cases
}
