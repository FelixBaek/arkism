package memory

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNotion serves the Notion token, search, markdown and block routes.
type fakeNotion struct {
	mu       sync.Mutex
	pages    map[string]notionFakePage
	noMD     bool // the markdown route answers 400, so the blocks are read
	versions []string
	tokens   []map[string]string
	reads    []string // the pages read
	size     int      // results per search answer; 0 gives all
}

type notionFakePage struct {
	Edited, Title, Body string
	Trash               bool
}

func (n *fakeNotion) serve(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.URL.Path == "/v1/oauth/token" {
		n.token(w, r)
		return
	}
	n.versions = append(n.versions, r.Header.Get("Notion-Version"))
	if r.Header.Get("Authorization") != "Bearer ntn-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch p := r.URL.Path; {
	case p == "/v1/search" && r.Method == http.MethodPost:
		n.search(w, r)
	case strings.HasSuffix(p, "/markdown"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/pages/"), "/markdown")
		n.reads = append(n.reads, id)
		pg, ok := n.pages[id]
		switch {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
		case n.noMD:
			w.WriteHeader(http.StatusBadRequest)
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"object": "page_markdown", "markdown": "# " + pg.Title + "\n\n" + pg.Body})
		}
	case strings.HasPrefix(p, "/v1/blocks/"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/blocks/"), "/children")
		rt := []map[string]string{{"plain_text": n.pages[id].Body}}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"id": "b1", "type": "paragraph", "has_children": false, "paragraph": map[string]any{"rich_text": rt}}}, "has_more": false})
	default:
		http.NotFound(w, r)
	}
}

func (n *fakeNotion) token(w http.ResponseWriter, r *http.Request) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("notion-client:notion-secret"))
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	n.tokens = append(n.tokens, body)
	if r.Header.Get("Authorization") != want || r.Header.Get("Content-Type") != "application/json" || body["code"] != "good" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ntn-1", "token_type": "bearer", "refresh_token": "nref-1", "workspace_name": "Felix Notes", "bot_id": "bot"})
}

func (n *fakeNotion) search(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Start string `json:"start_cursor"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	ids := make([]string, 0, len(n.pages))
	for id := range n.pages {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return n.pages[ids[i]].Edited > n.pages[ids[j]].Edited })
	results, next := []map[string]any{}, any(nil)
	if in.Start != "" {
		ids = ids[slices.Index(ids, in.Start):]
	}
	if n.size > 0 && len(ids) > n.size {
		ids, next = ids[:n.size], ids[n.size]
	}
	for _, id := range ids {
		pg := n.pages[id]
		results = append(results, map[string]any{"object": "page", "id": id, "last_edited_time": pg.Edited, "in_trash": pg.Trash, "url": "https://www.notion.so/" + id,
			"properties": map[string]any{"Name": map[string]any{"type": "title", "title": []map[string]string{{"plain_text": pg.Title}}}}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "results": results, "has_more": next != nil, "next_cursor": next})
}

func (n *fakeNotion) set(id string, pg notionFakePage) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pages[id] = pg
}

// connectNotion connects a space to a fake Notion.
func connectNotion(t *testing.T) (*fixture, *fakeNotion) {
	t.Helper()
	f, _ := connectorFixture(t)
	nt := &fakeNotion{pages: map[string]notionFakePage{}}
	srv := httptest.NewServer(http.HandlerFunc(nt.serve))
	t.Cleanup(srv.Close)
	f.svc.ConnectorApps["notion"] = ConnectorApp{ClientID: "notion-client", ClientSecret: "notion-secret"}
	f.svc.connectorURLs["notion:api"], f.svc.connectorURLs["notion:token"] = srv.URL, srv.URL+"/v1/oauth/token"
	auth, err := f.svc.AuthorizeConnector(testCtx, f.human, "notion", WikiScopeInput{Scope: scopeA})
	if err != nil || !strings.Contains(auth.AuthorizationURL, "owner=user") {
		t.Fatalf("authorize %+v %v", auth, err)
	}
	if _, err = f.svc.CompleteConnector(testCtx, stateOf(t, auth.AuthorizationURL), "good", ""); err != nil {
		t.Fatal(err)
	}
	return f, nt
}

func TestNotionConnectorSyncsEditedPagesAndTrash(t *testing.T) {
	f, nt := connectNotion(t)
	if nt.tokens[0]["grant_type"] != "authorization_code" || nt.tokens[0]["redirect_uri"] != f.svc.ConnectorRedirectURL {
		t.Fatalf("token body %v", nt.tokens)
	}
	if v, _ := f.svc.GetConnector(testCtx, f.human, scopeA, "notion"); v.Account != "Felix Notes" {
		t.Fatalf("account %+v", v)
	}
	nt.set("p1", notionFakePage{Edited: "2026-12-01T10:00:00.000Z", Title: "Roadmap", Body: "Falcon ships in March."})
	nt.set("p2", notionFakePage{Edited: "2026-12-02T10:00:00.000Z", Title: "Style", Body: "Use tabs."})
	got, err := f.svc.SyncConnector(testCtx, f.human, "notion", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 2 || nt.versions[0] != notionVersion {
		t.Fatalf("first %+v %v %v", got, err, nt.versions)
	}
	// Only pages edited after the last scan are read again.
	nt.set("p1", notionFakePage{Edited: "2026-12-03T10:00:00.000Z", Title: "Roadmap", Body: "Falcon ships in April."})
	got, err = f.svc.SyncConnector(testCtx, f.human, "notion", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Updated != 1 || got.Stats.Unchanged != 0 {
		t.Fatalf("edit %+v %v", got, err)
	}
	nt.set("p2", notionFakePage{Edited: "2026-12-04T10:00:00.000Z", Title: "Style", Trash: true})
	got, err = f.svc.SyncConnector(testCtx, f.human, "notion", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Removed != 1 {
		t.Fatalf("trash %+v %v", got, err)
	}
	// Without the Markdown route the blocks are read.
	nt.mu.Lock()
	nt.noMD = true
	nt.mu.Unlock()
	nt.set("p3", notionFakePage{Edited: "2026-12-05T10:00:00.000Z", Title: "Ops", Body: "Backups run nightly."})
	got, err = f.svc.SyncConnector(testCtx, f.human, "notion", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 1 || connectorCandidate(f, "Backups run nightly.").ID == "" {
		t.Fatalf("blocks %+v %v", got, err)
	}
}

// Edit times are whole minutes, so an edit in the minute a page was read in does not show. Pages
// edited shortly before a sync are read again by the next one, and older ones are not.
func TestNotionConnectorReadsRecentEditsAgain(t *testing.T) {
	f, nt := connectNotion(t)
	run := func(want ConnectorStats, reads ...string) {
		t.Helper()
		nt.mu.Lock()
		nt.reads = nil
		nt.mu.Unlock()
		got, err := f.svc.SyncConnector(testCtx, f.human, "notion", ConnectorSyncInput{Scope: scopeA})
		if err != nil || got.Stats != want || !slices.Equal(nt.reads, reads) {
			t.Fatalf("sync %+v %v, read %v, want %+v", got, err, nt.reads, want)
		}
	}
	minute := time.Now().UTC().Truncate(time.Minute).Format("2006-01-02T15:04:05.000Z")
	nt.set("old", notionFakePage{Edited: "2026-12-01T10:00:00.000Z", Title: "Roadmap", Body: "Falcon ships in March."})
	nt.set("new", notionFakePage{Edited: minute, Title: "Meeting", Body: "The team meets on Mondays."})
	run(ConnectorStats{Imported: 2}, "new", "old")
	nt.set("new", notionFakePage{Edited: minute, Title: "Meeting", Body: "The team meets on Tuesdays."})
	run(ConnectorStats{Updated: 1}, "new")
	run(ConnectorStats{Unchanged: 1}, "new")
	nt.size = 1 // the listing comes in parts
	run(ConnectorStats{Unchanged: 1}, "new")
	run(ConnectorStats{Unchanged: 1}, "new")

	for _, c := range []struct{ since, top, at, want string }{
		{"2026-12-01T09:00:00Z", "2026-12-01T10:05:00.000Z", "2026-12-01T10:05:40Z", "2026-12-01T09:55:40Z"},
		{"2026-12-01T09:00:00Z", "2026-12-01T10:05:00.000Z", "2026-12-01T10:15:00Z", "2026-12-01T10:05:00.000Z"},
		{"2026-12-01T09:00:00Z", "", "2026-12-01T09:01:00Z", "2026-12-01T09:00:00Z"},
		{"", "", "2026-12-01T09:01:00Z", ""},
	} {
		if got := (notionCursor{Since: c.since, Top: c.top, At: c.at}).after(); got != c.want {
			t.Errorf("after %+v: %q", c, got)
		}
	}
}
