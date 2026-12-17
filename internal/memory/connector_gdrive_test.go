package memory

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// fakeDrive serves the Drive v3 routes the connector calls, from an in-memory drive.
type fakeDrive struct {
	mu      sync.Mutex
	files   map[string]gdriveFile
	bodies  map[string]string
	changes []map[string]any // the changes feed; a page token is an index into it
	queries []string
	exports []string
	limited bool
}

func newFakeDrive() *fakeDrive {
	return &fakeDrive{files: map[string]gdriveFile{}, bodies: map[string]string{}}
}

func (d *fakeDrive) put(f gdriveFile, body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.files[f.ID], d.bodies[f.ID] = f, body
	d.changes = append(d.changes, map[string]any{"fileId": f.ID, "removed": false, "file": f})
}

func (d *fakeDrive) remove(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.files, id)
	d.changes = append(d.changes, map[string]any{"fileId": id, "removed": true})
}

func (d *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer acc-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if d.limited {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"errors":[{"reason":"userRateLimitExceeded"}]}}`))
		return
	}
	p := r.URL.Path
	switch {
	case p == "/drive/v3/changes/startPageToken":
		_ = json.NewEncoder(w).Encode(map[string]string{"startPageToken": driveItoa(len(d.changes))})
	case p == "/drive/v3/files":
		d.queries = append(d.queries, r.URL.Query().Get("q"))
		files := []gdriveFile{}
		for _, f := range d.files {
			files = append(files, f)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
	case p == "/drive/v3/changes":
		from := driveAtoi(r.URL.Query().Get("pageToken"))
		_ = json.NewEncoder(w).Encode(map[string]any{"changes": d.changes[min(from, len(d.changes)):], "newStartPageToken": driveItoa(len(d.changes))})
	case p == "/drive/v3/about":
		_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]string{"emailAddress": "owner@example.com"}})
	case strings.HasSuffix(p, "/export"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/drive/v3/files/"), "/export")
		d.exports = append(d.exports, id+":"+r.URL.Query().Get("mimeType"))
		d.body(w, id)
	case strings.HasPrefix(p, "/drive/v3/files/") && r.URL.Query().Get("alt") == "media":
		d.body(w, strings.TrimPrefix(p, "/drive/v3/files/"))
	default:
		http.NotFound(w, r)
	}
}

func (d *fakeDrive) body(w http.ResponseWriter, id string) {
	if _, ok := d.files[id]; !ok {
		http.NotFound(w, nil)
		return
	}
	_, _ = w.Write([]byte(d.bodies[id]))
}

func driveItoa(n int) string { b, _ := json.Marshal(n); return string(b) }
func driveAtoi(s string) int {
	var n int
	_ = json.Unmarshal([]byte(s), &n)
	return n
}

func gdriveFixture(t *testing.T) (*fixture, *fakeDrive) {
	t.Helper()
	f, _ := connectorFixture(t)
	drive := newFakeDrive()
	srv := httptest.NewServer(http.HandlerFunc(drive.serve))
	t.Cleanup(srv.Close)
	tokens := httptest.NewServer(http.HandlerFunc((&fakeDocs{items: map[string]fakeDoc{}}).serve))
	t.Cleanup(tokens.Close)
	f.svc.ConnectorApps["google"] = ConnectorApp{ClientID: "client-1", ClientSecret: "secret-1"}
	f.svc.connectorURLs["gdrive:api"], f.svc.connectorURLs["gdrive:token"] = srv.URL, tokens.URL+"/token"
	auth, err := f.svc.AuthorizeConnector(testCtx, f.human, "gdrive", WikiScopeInput{Scope: scopeA})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(auth.AuthorizationURL, "access_type=offline") || !strings.Contains(auth.AuthorizationURL, "drive.readonly") {
		t.Fatalf("authorize url %s", auth.AuthorizationURL)
	}
	if _, err = f.svc.CompleteConnector(testCtx, stateOf(t, auth.AuthorizationURL), "good", ""); err != nil {
		t.Fatal(err)
	}
	return f, drive
}

func stateOf(t *testing.T, raw string) string {
	t.Helper()
	i := strings.Index(raw, "?")
	q, err := url.ParseQuery(raw[i+1:])
	if err != nil {
		t.Fatal(err)
	}
	return q.Get("state")
}

func TestGDriveConnectorListsThenFollowsChanges(t *testing.T) {
	f, drive := gdriveFixture(t)
	view, _ := f.svc.GetConnector(testCtx, f.human, scopeA, "gdrive")
	if view.Account != "owner@example.com" || view.State != connectorConnected {
		t.Fatalf("view %+v", view)
	}
	drive.put(gdriveFile{ID: "doc1", Name: "Plan", MIMEType: gdriveDocMIME, ModifiedTime: "2026-12-01T10:00:00Z", WebViewLink: "https://docs.google.com/document/d/doc1/edit"}, "Falcon ships on Fridays.")
	drive.put(gdriveFile{ID: "txt1", Name: "notes.md", MIMEType: "text/markdown", ModifiedTime: "2026-12-01T10:00:00Z"}, "\uFEFFIndent with tabs.")
	drive.put(gdriveFile{ID: "img1", Name: "photo.png", MIMEType: "image/png"}, "binary")
	got, err := f.svc.SyncConnector(testCtx, f.human, "gdrive", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 2 || len(drive.exports) != 1 || drive.exports[0] != "doc1:text/plain" {
		t.Fatalf("first listing %+v %v exports=%v", got, err, drive.exports)
	}
	if !strings.Contains(drive.queries[0], "trashed=false") || !strings.Contains(drive.queries[0], gdriveDocMIME) {
		t.Fatalf("query %q", drive.queries[0])
	}
	r, _ := f.repo.Get(testCtx, colConnectors, scopeA, connectorID("gdrive"))
	if !strings.Contains(r.Connector.Cursor, `"changes"`) {
		t.Fatalf("cursor after the listing %q", r.Connector.Cursor)
	}
	// Changes: one edited, one deleted, one added that is not a supported type.
	drive.put(gdriveFile{ID: "doc1", Name: "Plan", MIMEType: gdriveDocMIME, ModifiedTime: "2026-12-02T10:00:00Z"}, "Falcon ships on Thursdays.")
	drive.remove("txt1")
	drive.put(gdriveFile{ID: "sheet", Name: "Budget", MIMEType: "application/vnd.google-apps.spreadsheet"}, "x")
	got, err = f.svc.SyncConnector(testCtx, f.human, "gdrive", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Updated != 1 || got.Stats.Removed != 1 || got.Stats.Imported != 0 {
		t.Fatalf("changes %+v %v", got, err)
	}
	if connectorCandidate(f, "Falcon ships on Thursdays.").ID == "" {
		t.Fatal("updated text not stored")
	}
}

func TestGDriveConnectorFoldersAndRateLimit(t *testing.T) {
	f, drive := gdriveFixture(t)
	bad := ConnectorConfig{Folders: []string{"x' or '1'='1"}}
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "gdrive", ConnectorInput{Scope: scopeA, Config: &bad}); err == nil {
		t.Fatal("a folder id with a quote was accepted")
	}
	cfg := ConnectorConfig{Folders: []string{"folderA"}}
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "gdrive", ConnectorInput{Scope: scopeA, Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	drive.put(gdriveFile{ID: "in", Name: "In", MIMEType: "text/plain", Parents: []string{"folderA"}}, "inside")
	drive.put(gdriveFile{ID: "out", Name: "Out", MIMEType: "text/plain", Parents: []string{"folderB"}}, "outside")
	got, err := f.svc.SyncConnector(testCtx, f.human, "gdrive", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 1 || !strings.Contains(drive.queries[0], "'folderA' in parents") {
		t.Fatalf("folders %+v %v %v", got, err, drive.queries)
	}
	drive.mu.Lock()
	drive.limited = true
	drive.mu.Unlock()
	got, err = f.svc.SyncConnector(testCtx, f.human, "gdrive", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Error != "connector_rate_limited" {
		t.Fatalf("rate limit %+v %v", got, err)
	}
}
