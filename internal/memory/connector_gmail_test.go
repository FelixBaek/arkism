package memory

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeGmail serves the Gmail v1 routes the connector calls. A message
// matches a query when the query (less any after: term) is in its subject.
type fakeGmail struct {
	mu       sync.Mutex
	messages map[string]fakeMail
	history  []map[string]any
	lists    []string
	gone     bool // the history id is too old
}

type fakeMail struct {
	Subject, Body, HTML string
	Labels              []string
}

func (g *fakeGmail) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer acc-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	switch p := strings.TrimPrefix(r.URL.Path, "/gmail/v1/users/me"); {
	case p == "/profile":
		_ = json.NewEncoder(w).Encode(map[string]string{"emailAddress": "owner@example.com", "historyId": driveItoa(len(g.history))})
	case p == "/labels":
		_ = json.NewEncoder(w).Encode(map[string]any{"labels": []map[string]string{{"id": "Label_7", "name": "Arkism"}, {"id": "INBOX", "name": "INBOX"}}})
	case p == "/messages":
		g.lists = append(g.lists, q.Get("q")+"|"+strings.Join(q["labelIds"], ","))
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": g.match(q)})
	case strings.HasPrefix(p, "/messages/"):
		g.message(w, strings.TrimPrefix(p, "/messages/"))
	case p == "/history":
		if g.gone {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		from := driveAtoi(q.Get("startHistoryId"))
		_ = json.NewEncoder(w).Encode(map[string]any{"history": g.history[min(from, len(g.history)):], "historyId": driveItoa(len(g.history))})
	default:
		http.NotFound(w, r)
	}
}

func (g *fakeGmail) match(q map[string][]string) []map[string]string {
	text := ""
	for _, f := range strings.Fields(strings.Join(q["q"], " ")) {
		if !strings.HasPrefix(f, "after:") {
			text = strings.TrimSpace(text + " " + f)
		}
	}
	out := []map[string]string{}
	for id, m := range g.messages {
		if strings.Contains(m.Subject, text) && !slices.ContainsFunc(q["labelIds"], func(l string) bool { return !slices.Contains(m.Labels, l) }) {
			out = append(out, map[string]string{"id": id, "threadId": id})
		}
	}
	return out
}

func (g *fakeGmail) message(w http.ResponseWriter, id string) {
	m, ok := g.messages[id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	parts := []map[string]any{{"mimeType": "text/html", "filename": "", "body": map[string]string{"data": enc(m.HTML)}}}
	if m.Body != "" {
		parts = append(parts, map[string]any{"mimeType": "text/plain", "filename": "", "body": map[string]string{"data": enc(m.Body)}})
	}
	parts = append(parts, map[string]any{"mimeType": "text/plain", "filename": "secret.txt", "body": map[string]string{"attachmentId": "a1"}})
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "internalDate": "1765000000000", "payload": map[string]any{"mimeType": "multipart/mixed",
		"headers": []map[string]string{{"name": "Subject", "value": m.Subject}, {"name": "From", "value": "Dana <dana@example.com>"}, {"name": "Date", "value": "Mon, 1 Dec 2026 10:00:00 +0000"}},
		"parts":   parts}})
}

func (g *fakeGmail) set(id string, m fakeMail) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.messages[id] = m
}

func (g *fakeGmail) event(kind, id string, labels ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if kind == "messagesDeleted" {
		delete(g.messages, id)
	}
	g.history = append(g.history, map[string]any{"id": driveItoa(len(g.history) + 1), kind: []map[string]any{{"message": map[string]string{"id": id}, "labelIds": labels}}})
}

func gmailFixture(t *testing.T) (*fixture, *fakeGmail) {
	t.Helper()
	f, _ := connectorFixture(t)
	g := &fakeGmail{messages: map[string]fakeMail{}}
	srv := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(srv.Close)
	tokens := httptest.NewServer(http.HandlerFunc((&fakeDocs{items: map[string]fakeDoc{}}).serve))
	t.Cleanup(tokens.Close)
	f.svc.ConnectorApps["google"] = ConnectorApp{ClientID: "client-1", ClientSecret: "secret-1"}
	f.svc.connectorURLs["gmail:api"], f.svc.connectorURLs["gmail:token"] = srv.URL, tokens.URL+"/token"
	auth, err := f.svc.AuthorizeConnector(testCtx, f.human, "gmail", WikiScopeInput{Scope: scopeA})
	if err != nil || !strings.Contains(auth.AuthorizationURL, "gmail.readonly") {
		t.Fatalf("authorize %+v %v", auth, err)
	}
	if _, err = f.svc.CompleteConnector(testCtx, stateOf(t, auth.AuthorizationURL), "good", ""); err != nil {
		t.Fatal(err)
	}
	return f, g
}

func TestGmailConnectorNeedsAFilterAndReadsOnlyMatches(t *testing.T) {
	f, g := gmailFixture(t)
	empty := ConnectorConfig{}
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "gmail", ConnectorInput{Scope: scopeA, Config: &empty}); err == nil {
		t.Fatal("a Gmail connector without a query or label was accepted")
	}
	// Not configured yet: a run reads nothing rather than the whole mailbox.
	if got, err := f.svc.SyncConnector(testCtx, f.human, "gmail", ConnectorSyncInput{Scope: scopeA}); err == nil && got.Stats.Imported > 0 {
		t.Fatalf("read without a filter %+v", got)
	}
	cfg := ConnectorConfig{Query: "[release]", Labels: []string{"arkism"}}
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "gmail", ConnectorInput{Scope: scopeA, Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	g.set("m1", fakeMail{Subject: "[release] Falcon 2.1", Body: "Falcon 2.1 ships on Friday.", Labels: []string{"Label_7"}})
	g.set("m2", fakeMail{Subject: "[release] Falcon 2.2", HTML: "<p>Falcon 2.2 <b>slips</b> a week.</p><script>x()</script>", Labels: []string{"Label_7"}})
	g.set("m3", fakeMail{Subject: "Lunch", Body: "Pizza?", Labels: []string{"Label_7"}})
	g.set("m4", fakeMail{Subject: "[release] unlabeled", Body: "Not for Arkism.", Labels: []string{"INBOX"}})
	got, err := f.svc.SyncConnector(testCtx, f.human, "gmail", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 2 {
		t.Fatalf("first %+v %v lists=%v", got, err, g.lists)
	}
	if g.lists[0] != "[release]|Label_7" {
		t.Fatalf("list request %q", g.lists[0])
	}
	if connectorCandidate(f, "Falcon 2.2 slips a week.").ID == "" || connectorCandidate(f, "Pizza").ID != "" {
		t.Fatal("html body not stored as text, or an unmatched message stored")
	}
	if v, _ := f.svc.GetConnector(testCtx, f.human, scopeA, "gmail"); v.Account != "owner@example.com" {
		t.Fatalf("account %+v", v)
	}
	// Later runs: new matches since the last run, deletes and removed labels from the history.
	g.set("m5", fakeMail{Subject: "[release] Falcon 2.3", Body: "Falcon 2.3 adds export.", Labels: []string{"Label_7"}})
	g.event("messagesDeleted", "m1")
	g.event("labelsRemoved", "m2", "Label_7")
	got, err = f.svc.SyncConnector(testCtx, f.human, "gmail", ConnectorSyncInput{Scope: scopeA})
	if err != nil || got.Stats.Imported != 1 || got.Stats.Removed != 2 || !strings.Contains(g.lists[len(g.lists)-1], "after:") {
		t.Fatalf("incremental %+v %v lists=%v", got, err, g.lists)
	}
	// A history too old to read lists the matches again.
	g.mu.Lock()
	g.gone = true
	g.mu.Unlock()
	if got, err = f.svc.SyncConnector(testCtx, f.human, "gmail", ConnectorSyncInput{Scope: scopeA}); err != nil || got.Error != "" {
		t.Fatalf("resync %+v %v", got, err)
	}
}

func TestGmailConnectorRefusesAnUnknownLabel(t *testing.T) {
	f, _ := gmailFixture(t)
	cfg := ConnectorConfig{Labels: []string{"Nope"}}
	if _, err := f.svc.UpdateConnector(testCtx, f.human, "gmail", ConnectorInput{Scope: scopeA, Config: &cfg}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.SyncConnector(testCtx, f.human, "gmail", ConnectorSyncInput{Scope: scopeA})
	if !errors.Is(err, errConnectorProvider) || got.Error != "connector_provider_error" || got.Stats.Imported != 0 {
		t.Fatalf("unknown label %+v %v", got, err)
	}
}
