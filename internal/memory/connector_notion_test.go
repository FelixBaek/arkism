package memory

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeNotion serves the Notion token, search, markdown and block routes.
type fakeNotion struct {
	mu       sync.Mutex
	pages    map[string]notionFakePage
	noMD     bool // the markdown route answers 400, so the blocks are read
	versions []string
	tokens   []map[string]string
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
		n.search(w)
	case strings.HasSuffix(p, "/markdown"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/pages/"), "/markdown")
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

func (n *fakeNotion) search(w http.ResponseWriter) {
	ids := make([]string, 0, len(n.pages))
	for id := range n.pages {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return n.pages[ids[i]].Edited > n.pages[ids[j]].Edited })
	results := []map[string]any{}
	for _, id := range ids {
		pg := n.pages[id]
		results = append(results, map[string]any{"object": "page", "id": id, "last_edited_time": pg.Edited, "in_trash": pg.Trash, "url": "https://www.notion.so/" + id,
			"properties": map[string]any{"Name": map[string]any{"type": "title", "title": []map[string]string{{"plain_text": pg.Title}}}}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "results": results, "has_more": false, "next_cursor": nil})
}

func (n *fakeNotion) set(id string, pg notionFakePage) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pages[id] = pg
}

func TestNotionConnectorSyncsEditedPagesAndTrash(t *testing.T) {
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
