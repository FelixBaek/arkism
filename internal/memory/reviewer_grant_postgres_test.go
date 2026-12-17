package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The desktop app registers its AI reviewer with exactly ReviewerActions.
func TestReviewerActionsMatchTheDesktopGrant(t *testing.T) {
	src, err := os.ReadFile("../../desktop/src-tauri/src/runtime.rs")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const REVIEWER_ACTIONS: &str = "([^"]+)";`).FindSubmatch(src)
	if m == nil {
		t.Fatal("runtime.rs has no REVIEWER_ACTIONS")
	}
	if got, want := string(m[1]), strings.Join(ReviewerActions, ","); got != want {
		t.Fatalf("desktop grants %q, the reviewer needs %q", got, want)
	}
	for _, a := range ReviewerActions {
		if a == "*" || strings.HasPrefix(a, "transition:") || strings.HasPrefix(a, "write:") || strings.HasPrefix(a, "delete:") {
			t.Fatalf("reviewer grant %q is wider than the review needs", a)
		}
	}
}

// A service principal holding only ReviewerActions can do everything `arkism capture review` does over HTTP
// (list the waiting candidates, search and read the memories it compares, classify) and nothing that
// decides or writes memory.
func TestPostgresReviewerGrantListsSearchesAndClassifiesOnly(t *testing.T) {
	admin := isolatedPostgres(t)
	ctx := context.Background()
	scope := Scope{WorkspaceID: "org-a", ProjectID: "project-a", UserID: "u1"}
	now := time.Now().UTC()
	source := Record{ID: "src-timeout", Scope: scope, Kind: "document", Status: "active", Revision: 1, Text: "The API timeout is 30 seconds.", CreatedAt: now, UpdatedAt: now}
	refs := []SourceRef{{SourceID: source.ID, Locator: "chunk:1"}}
	mem := Record{ID: "mem-timeout", Scope: scope, Revision: 1, Status: "active", Kind: "semantic", Text: "The API timeout is 30 seconds.", Keywords: []string{"timeout"}, Sources: refs, SourceEventID: source.ID, Sensitivity: "internal", VerificationStatus: VerificationVerified, ApprovedBy: "u1", CreatedAt: now, UpdatedAt: now, EffectiveAt: &now}
	cand := Record{ID: "cand-timeout", Scope: scope, Revision: 1, Status: "candidate", Kind: "semantic", Text: "The API timeout is now 60 seconds.", Sources: refs, CreatedAt: now, UpdatedAt: now}
	for _, row := range []struct {
		col string
		r   Record
	}{{"sources", source}, {colMemories, mem}, {"memory_candidates", cand}} {
		if err := admin.Insert(ctx, row.col, row.r); err != nil {
			t.Fatal(err)
		}
	}
	grant := PrincipalGrant{PrincipalID: ReviewerPrincipal, Role: roleService, Token: testPrincipalToken("desktop reviewer grant fixture"), OrganizationID: scope.WorkspaceID, ProjectID: scope.ProjectID, Actions: ReviewerActions}
	if err := admin.ProvisionPrincipal(ctx, grant); err != nil {
		t.Fatal(err)
	}
	app := restrictedPostgres(t, admin)
	auth, err := NewPostgresAuthorizer(app)
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(&Service{Repo: app, Auth: auth})
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	q := url.Values{"workspace_id": {scope.WorkspaceID}, "project_id": {scope.ProjectID}, "user_id": {scope.UserID}}.Encode()
	if code, out := call("GET", "/v1/memory_candidates?"+q+"&status=candidate&limit=100", nil); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("list %d %v", code, out)
	}
	search := map[string]any{"scope": scope, "query": "API timeout", "modes": []string{"exact", "fts"}, "kinds": []string{"semantic", "user", "lesson", "decision", "procedural"}, "purpose": "answer", "destination": "internal", "limit": 4}
	if code, out := call("POST", "/v1/search", search); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("search %d %v", code, out)
	}
	if code, _ := call("GET", "/v1/memories/"+mem.ID+"?"+q, nil); code != 200 {
		t.Fatalf("read memory %d", code)
	}
	classify := map[string]any{"scope": scope, "expected_revision": 1, "risk": "medium", "dup_hint": mem.ID, "relation": "newer_version"}
	if code, out := call("POST", "/v1/memory_candidates/"+cand.ID+"/classify", classify); code != 200 || out["status"] != "candidate" {
		t.Fatalf("classify %d %v", code, out)
	}
	for _, denied := range []struct{ method, path string }{
		{"POST", "/v1/memory_candidates/" + cand.ID + "/review"},
		{"POST", "/v1/memory_candidates/review_batch"},
		{"POST", "/v1/memories"},
		{"DELETE", "/v1/memories/" + mem.ID},
		{"POST", "/v1/capture"},
	} {
		body := map[string]any{"scope": scope, "expected_revision": 2, "action": "approve", "items": []any{map[string]any{"id": cand.ID, "expected_revision": 2, "action": "approve"}}}
		if code, _ := call(denied.method, denied.path, body); code != 403 {
			t.Fatalf("%s %s = %d, want refused", denied.method, denied.path, code)
		}
	}
	if got, err := admin.Get(ctx, "memory_candidates", scope, cand.ID); err != nil || got.Status != "candidate" || got.Classification == nil || got.Classification.By != ReviewerPrincipal {
		t.Fatalf("%+v %v", got, err)
	}
}
