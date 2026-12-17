package memory

import (
	"errors"
	"net/http"
	"testing"
)

// instantService gives the service its activation principal: a service role that may review and
// transition, as the deployment's worker may.
func (f *fixture) instantService() string {
	token := testPrincipalToken("tok-activation")
	f.auth.actors[token] = actor("worker-1", roleService, true, "read", "write", "search", "context", "transition", "review", "embed")
	f.svc.ActivationToken = token
	return token
}

// An API key holds only write access, yet a user-stated, low-risk claim in an instant space becomes
// active at capture: the service makes the change. Anything the rules refuse stays a candidate.
func TestInstantActivationForAPIKeys(t *testing.T) {
	kh := newKeyHarness(t)
	kh.f.instantSpace(t)
	kh.f.instantService()
	key, _ := kh.create("write", "")
	code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "I prefer dark mode in every editor", "basis": "explicit_user"})
	if code != 200 || out["status"] != "accepted" || out["reason"] != "instant_activation" || out["memory_id"] == "" {
		t.Fatalf("explicit_user remember: %d %s", code, body)
	}
	memID := out["memory_id"].(string)
	if m := kh.f.get(kh.f.human, colMemories, scopeA, memID); m.Status != statusActive {
		t.Fatal("memory not active", m.Status)
	}
	runs := kh.f.instantRuns(t)
	if len(runs) != 1 || runs[0].ID != instantRunID(memID) {
		t.Fatalf("instant run: %+v", runs)
	}
	code, out, body = kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "dark mode", "limit": 3})
	if items, _ := out["items"].([]any); code != 200 || len(items) == 0 || items[0].(map[string]any)["id"] != memID {
		t.Fatalf("recall: %d %s", code, body)
	}
	// The default basis is inferred, and a sensitive or inferred claim stays a candidate.
	for name, in := range map[string]map[string]any{
		"default":   {"text": "I prefer tabs over spaces"},
		"inferred":  {"text": "I prefer short answers", "basis": "inferred"},
		"sensitive": {"text": "I am allergic to peanuts", "basis": "explicit_user"},
	} {
		if code, out, body = kh.call("POST", "/v1/assistant/remember", key, in); code != 200 || out["status"] != "candidate" || out["memory_id"] != nil {
			t.Fatalf("%s activated: %d %s", name, code, body)
		}
	}
	instantKeyStaysWriteOnly(t, kh, key, memID)
}

// instantKeyStaysWriteOnly: the key still cannot approve a candidate or transition a memory itself.
func instantKeyStaysWriteOnly(t *testing.T, kh *keyHarness, key, memID string) {
	t.Helper()
	cands := kh.f.repo.store["memory_candidates"]
	var cand Record
	for _, c := range cands {
		if c.Status == "candidate" {
			cand = c
		}
	}
	if cand.ID == "" {
		t.Fatal("no candidate left")
	}
	if _, err := kh.f.svc.ReviewCandidate(testCtx, key, cand.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: cand.Revision, Action: "approve"}); !errors.Is(err, ErrDenied) {
		t.Fatal("key approved a candidate", err)
	}
	if _, err := kh.f.svc.ReviewCandidate(testCtx, key, cand.ID, CandidateReviewInput{Automated: true, Scope: scopeA, ExpectedRevision: cand.Revision, Action: "approve"}); !errors.Is(err, ErrDenied) {
		t.Fatal("key approved a candidate as automated", err)
	}
	mem := kh.f.get(kh.f.human, colMemories, scopeA, memID)
	if _, err := kh.f.svc.Transition(testCtx, key, colMemories, memID, ChangeInput{Scope: scopeA, ExpectedRevision: mem.Revision, Status: "rejected", ReasonCode: "wrong"}); !errors.Is(err, ErrDenied) {
		t.Fatal("key transitioned a memory", err)
	}
	path := "/v1/memory_candidates/" + cand.ID + "/review"
	if code, _, body := kh.call("POST", path, key, map[string]any{"scope": scopeA, "expected_revision": cand.Revision, "action": "approve"}); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("review route: %d %s", code, body)
	}
	if got := kh.f.get(kh.f.human, "memory_candidates", scopeA, cand.ID).Status; got != "candidate" {
		t.Fatal("candidate moved", got)
	}
}

// Without a service activation principal a write-only key keeps the old behaviour: review.
func TestInstantActivationWithoutServiceKeepsKeysInReview(t *testing.T) {
	kh := newKeyHarness(t)
	kh.f.instantSpace(t)
	key, _ := kh.create("write", "")
	if code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "I prefer dark mode in every editor", "basis": "explicit_user"}); code != 200 || out["status"] != "candidate" {
		t.Fatalf("activated without a service principal: %d %s", code, body)
	}
}

// An OAuth write grant (migration 0018) holds write but no review or transition grant; it gets the
// same service-made activation, and the same refusals.
func TestInstantActivationForOAuthWriteGrants(t *testing.T) {
	f := newFixture(t)
	f.instantSpace(t)
	f.instantService()
	grant := testPrincipalToken("tok-oauth")
	f.auth.actors[grant] = actor("oauth:grant-1", roleAgent, true, "read", "write", "search", "context", "embed", "retrieve")
	item := f.capture(grant, captureInput(scopeA, "oauth-say", explicit("I prefer dark mode in every editor")))[0]
	if item.Status != "accepted" || item.Reason != "instant_activation" || item.MemoryID == "" {
		t.Fatalf("oauth explicit_user: %+v", item)
	}
	hits := f.search(grant, SearchInput{Scope: scopeA, Query: "dark mode", Modes: []string{"exact", "fts", "vector"}, Limit: 5, MaxChars: 4000})
	if len(hits.Items) == 0 || hits.Items[0].ID != item.MemoryID {
		t.Fatalf("oauth recall: %+v", hits.Items)
	}
	inferred := explicit("The user seems to prefer tabs")
	inferred.Basis = "inferred"
	for name, c := range map[string]CaptureClaim{"inferred": inferred, "sensitive": explicit("I am allergic to peanuts")} {
		if got := f.capture(grant, captureInput(scopeA, "oauth-"+name, c))[0]; got.Status != "candidate" {
			t.Fatalf("oauth %s activated: %+v", name, got)
		}
	}
	cand := Record{}
	for _, c := range f.repo.store["memory_candidates"] {
		if c.Status == "candidate" {
			cand = c
		}
	}
	if _, err := f.svc.ReviewCandidate(testCtx, grant, cand.ID, CandidateReviewInput{Automated: true, Scope: scopeA, ExpectedRevision: cand.Revision, Action: "approve"}); !errors.Is(err, ErrDenied) {
		t.Fatal("oauth grant approved a candidate", err)
	}
}
