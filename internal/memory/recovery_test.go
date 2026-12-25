package memory

import (
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestRecoveryRoutes(t *testing.T) {
	h := RecoveryHandler(&Service{Repo: readinessRepo{}})
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/healthz", 200}, {"GET", "/readyz", 503},
		{"GET", "/recovery-identity", 503}, {"GET", "/recovery-spaces", 401},
		{"POST", "/v1/search", 404}, {"POST", "/v1/context", 404},
		{"POST", "/v1/sources", 404}, {"POST", "/v1/deletions/export", 404},
		{"GET", "/v1/skills/example", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code {
			t.Fatalf("%s %s: %d", tc.method, tc.path, w.Code)
		}
	}
}

func TestRecoveryIdentityNotExposedByNormalAPI(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/recovery-identity", "/recovery-spaces"} {
		w := httptest.NewRecorder()
		Handler(f.svc).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatalf("normal API exposed %s: %d", path, w.Code)
		}
	}
}

func TestRecoveryPrivacyPermissionsAndIsolation(t *testing.T) {
	f := newFixture(t)
	server := httptest.NewServer(RecoveryHandler(f.svc))
	defer server.Close()
	request := PrivacyDeletionRequest{Scope: scopeA, IdempotencyKey: "denied", TargetType: "work_checkpoint", TargetIDs: []string{"work"}, Reason: "owner_request"}
	for _, token := range []string{"", f.agent, f.work} {
		want := 403
		if token == "" {
			want = 401
		}
		recoveryHTTP(t, server.URL, token, "POST", "/v1/privacy/deletions", request, nil, want)
	}
	recoveryHTTP(t, server.URL, f.human, "POST", "/v1/privacy/deletions/runtime/claim", PrivacyScopeInput{Scope: scopeA}, nil, 403)
	recoveryHTTP(t, server.URL, f.agent, "POST", "/v1/session-archives/expire", SessionArchiveExpireInput{Scope: scopeA}, nil, 403)
	for _, path := range []string{
		"/v1/work-checkpoints/get", "/v1/work-checkpoints/save", "/v1/session-archives/get",
		"/v1/session-archives/list", "/v1/session-archives/read", "/v1/session-archives/search",
		"/v1/session-archives/used", "/v1/session-archives/commit", "/v1/session-archives/chunks",
		"/v1/privacy/deletions/work/hold", "/v1/privacy/deletions/work/hold/release",
		"/v1/deletions/export",
	} {
		recoveryHTTP(t, server.URL, f.human, "POST", path, map[string]any{"scope": scopeA}, nil, 404)
	}
	recoveryHTTP(t, server.URL, f.human, "POST", "/v1/privacy/deletions/fence", nil, nil, 405)
	recoveryHTTP(t, server.URL, f.human, "GET", "/readyz", nil, nil, 503)
}

// Who repeats a deletion on a restored database needs to know that a record is there, and its revision. The
// recovery listener tells no more than that, and also when the source has expired: an ordinary read refuses
// such a memory.
func TestRecoveryNamesARecordWithoutItsContent(t *testing.T) {
	f := newFixture(t)
	src := f.source()
	candidate := f.create(f.human, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "a private note", Sources: refs(src)}))
	approved := f.transition(f.human, "memory_candidates", candidate.ID, ChangeInput{Scope: scopeA, ExpectedRevision: candidate.Revision, Status: "approved"})
	past := time.Now().Add(-time.Hour)
	f.patchRecord("sources", scopeA, src.ID, func(r *Record) { r.ExpiresAt = &past })
	if _, err := f.svc.Get(testCtx, f.human, colMemories, scopeA, approved.ID); err != ErrDenied {
		t.Fatal("an ordinary read of a memory whose source has expired", err)
	}
	server := httptest.NewServer(RecoveryHandler(f.svc))
	defer server.Close()
	path := func(collection, id string) string {
		return "/v1/" + collection + "/" + id + "?workspace_id=" + scopeA.WorkspaceID + "&project_id=" + scopeA.ProjectID
	}
	for collection, id := range map[string]string{"sources": src.ID, "memories": approved.ID, "memory_candidates": candidate.ID} {
		stored, err := f.repo.Get(testCtx, collection, scopeA, id)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		recoveryHTTP(t, server.URL, f.human, "GET", path(collection, id), nil, &got, 200)
		if want := map[string]any{"collection": collection, "id": id, "revision": float64(stored.Revision)}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", collection, got, want)
		}
		recoveryHTTP(t, server.URL, f.human, "GET", path(collection, "unknown"), nil, nil, 404)
		recoveryHTTP(t, server.URL, "", "GET", path(collection, id), nil, nil, 401)
	}
	f.auth.actors[f.work] = actor("worker-1", "service", true, "embed")
	recoveryHTTP(t, server.URL, f.work, "GET", path("memories", approved.ID), nil, nil, 403)
	f.patchRecord("memories", scopeA, approved.ID, func(r *Record) { r.PrivacyQuarantined = true })
	recoveryHTTP(t, server.URL, f.human, "GET", path("memories", approved.ID), nil, nil, 404)
}
