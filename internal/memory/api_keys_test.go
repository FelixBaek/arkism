package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

// keyRepo adds API keys to the fake repository the way migration 0019 keeps them: a digest, never the key.
type keyRepo struct {
	*fakeRepo
	mu   sync.Mutex
	keys map[string]*fakeAPIKey // by digest hex
	now  func() time.Time
}

type fakeAPIKey struct {
	APIKey
	digest string
}

func (k *keyRepo) active(digest string) (*fakeAPIKey, bool) {
	key, ok := k.keys[digest]
	return key, ok && key.RevokedAt == nil && key.ExpiresAt.After(k.now())
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (k *keyRepo) CreateAPIKey(_ context.Context, _ string, n newAPIKey) (APIKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	out := APIKey{ID: n.ID, Kind: "api_key", Name: n.Name, Hint: n.Hint, WorkspaceID: n.Scope.WorkspaceID, ProjectID: n.Scope.ProjectID, UserID: n.Scope.UserID,
		Access: n.Access, CreatedBy: "human-1", CreatedAt: now, ExpiresAt: now.Add(time.Duration(n.TTLHours) * time.Hour), Status: "active"}
	k.keys[hex.EncodeToString(n.Digest[:])] = &fakeAPIKey{APIKey: out, digest: hex.EncodeToString(n.Digest[:])}
	return out, nil
}

func (k *keyRepo) ListAPIKeys(_ context.Context, _ string, scope Scope) ([]APIKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []APIKey
	for _, key := range k.keys {
		if key.WorkspaceID == scope.WorkspaceID && key.ProjectID == scope.ProjectID {
			out = append(out, key.APIKey)
		}
	}
	return out, nil
}

func (k *keyRepo) RevokeAPIKey(_ context.Context, _ string, scope Scope, id string) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, key := range k.keys {
		if key.ID == id && key.WorkspaceID == scope.WorkspaceID && key.ProjectID == scope.ProjectID {
			if key.RevokedAt != nil {
				return false, nil
			}
			now := k.now()
			key.RevokedAt, key.RevokeReason = &now, "owner"
			return true, nil
		}
	}
	return false, ErrNotFound
}

func (k *keyRepo) AppTokenSession(_ context.Context, token string) (AppTokenSession, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	key, ok := k.active(tokenDigest(token))
	if !ok {
		return AppTokenSession{}, false, nil
	}
	return AppTokenSession{ID: key.ID, Name: key.Name, Access: key.Access, Scope: Scope{WorkspaceID: key.WorkspaceID, ProjectID: key.ProjectID, UserID: key.UserID}}, true, nil
}

func (k *keyRepo) TouchAPIKey(_ context.Context, token string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key, ok := k.active(tokenDigest(token)); ok {
		now := k.now()
		key.LastUsedAt = &now
	}
	return nil
}

// The fake repository's tokens each hold one space, so a routePrincipal route resolves to it.
func (f *fakeRepo) PrincipalSpaces(_ context.Context, _, _, workspace string) ([]Scope, error) {
	if workspace != "" && workspace != scopeA.WorkspaceID {
		return nil, nil
	}
	return []Scope{scopeA}, nil
}

func (k *keyRepo) PrincipalSpaces(context.Context, string, string, string) ([]Scope, error) {
	return []Scope{scopeA}, nil
}

// keyAuth answers for a key the way the database does: its own principal, its action set, its one space,
// and nothing once revoked or expired.
type keyAuth struct {
	base *fakeAuth
	repo *keyRepo
}

func (a *keyAuth) Authorize(ctx context.Context, token string, req Authorization) (Decision, error) {
	if !strings.HasPrefix(token, AppTokenPrefix) {
		return a.base.Authorize(ctx, token, req)
	}
	a.repo.mu.Lock()
	key, ok := a.repo.active(tokenDigest(token))
	a.repo.mu.Unlock()
	if !ok {
		return Decision{}, ErrDenied
	}
	allowed := slices.Contains(fakeKeyActions[key.Access], req.Action) || key.Access == "write" && slices.Contains(fakeKeyActions["read"], req.Action)
	sameSpace := req.Scope.WorkspaceID == key.WorkspaceID && req.Scope.ProjectID == key.ProjectID
	return Decision{Allowed: allowed && sameSpace, PrincipalID: apiKeyPrincipalPrefix + key.ID, Role: roleAgent, Scope: req.Scope, ExternalTransfer: true, ContentSafe: true}, nil
}

// fakeKeyActions copies arkism.api_key_actions (migration 0019); "write" lists only what it adds.
var fakeKeyActions = map[string][]string{
	"read": {"db:read", "db:write", "external:transfer", "external:embedding", "context:read",
		"read:memories", "read:memory_at", "read:memory_list", "search:memories", "read:sources",
		"read:topic_digests", "read:user_digests", "read:memory_relations", "read:entities", "read:mental_models",
		"read:observations", "read:directives", "read:work_checkpoints"},
	"write": {"read:memory_candidates", "write:memory_candidates", "write:sources",
		"write:work_checkpoints", "write:execution_traces", "write:maintenance_proposals"},
}

type keyHarness struct {
	t    *testing.T
	f    *fixture
	repo *keyRepo
	h    http.Handler
	now  time.Time // the fake store's clock
}

func newKeyHarness(t *testing.T) *keyHarness {
	t.Helper()
	f := newFixture(t)
	f.auth.actors[f.human].verbs["manage"] = true
	kh := &keyHarness{t: t, f: f, now: time.Now()}
	kh.repo = &keyRepo{fakeRepo: f.repo, keys: map[string]*fakeAPIKey{}, now: func() time.Time { return kh.now }}
	f.svc.Repo, f.svc.Auth = kh.repo, &keyAuth{base: f.auth, repo: kh.repo}
	kh.h = handler(f.svc, 10*time.Second)
	return kh
}

func (kh *keyHarness) call(method, target, token string, body any) (int, map[string]any, string) {
	kh.t.Helper()
	var req *http.Request
	if body != nil {
		raw, _ := json.Marshal(body)
		req = httptest.NewRequest(method, target, strings.NewReader(string(raw)))
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	kh.h.ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func (kh *keyHarness) create(access, user string) (string, string) {
	kh.t.Helper()
	code, out, body := kh.call("POST", "/v1/api-keys", kh.f.human, map[string]any{
		"scope": map[string]string{"workspace_id": scopeA.WorkspaceID, "project_id": scopeA.ProjectID, "user_id": user}, "name": "Assistant", "access": access})
	if code != http.StatusCreated {
		kh.t.Fatalf("create: %d %s", code, body)
	}
	key, _ := out["key"].(string)
	meta, _ := out["api_key"].(map[string]any)
	id, _ := meta["id"].(string)
	return key, id
}

const keyListPath = "/v1/api-keys?workspace_id=ws-a&project_id=proj-a"

func TestAPIKeyShownOnceAndStoredAsDigest(t *testing.T) {
	kh := newKeyHarness(t)
	key, id := kh.create("write", "")
	if !strings.HasPrefix(key, AppTokenPrefix) || len(key) != len(AppTokenPrefix)+43 || !secretscan.Contains("my key is "+key) {
		t.Fatalf("key shape %q", key)
	}
	stored, ok := kh.repo.keys[tokenDigest(key)]
	if !ok || stored.ID != id || stored.Hint != key[:10] {
		t.Fatal("the store does not hold the digest", stored)
	}
	raw, _ := json.Marshal(kh.repo.keys)
	if strings.Contains(string(raw), key) || strings.Contains(string(raw), key[10:]) {
		t.Fatal("the store holds the key")
	}
	code, out, body := kh.call("GET", keyListPath, kh.f.human, nil)
	if code != 200 || strings.Contains(body, key[10:]) || len(out["items"].([]any)) != 1 {
		t.Fatalf("list: %d %s", code, body)
	}
	item := out["items"].([]any)[0].(map[string]any)
	if item["status"] != "active" || item["hint"] != key[:10] || item["access"] != "write" {
		t.Fatal(item)
	}
	kinds := map[string]bool{}
	for _, rec := range kh.f.repo.store["audit_events"] {
		kinds[rec.Kind] = true
	}
	if !kinds["api_key.create"] {
		t.Fatal("create not audited", kinds)
	}
}

func TestAPIKeyManagementIsOwnerOnly(t *testing.T) {
	kh := newKeyHarness(t)
	key, _ := kh.create("write", "")
	body := map[string]any{"scope": map[string]string{"workspace_id": "ws-a", "project_id": "proj-a"}, "name": "x", "access": "read"}
	for name, token := range map[string]string{"agent": kh.f.agent, "key": key} {
		if code, _, _ := kh.call("POST", "/v1/api-keys", token, body); code != http.StatusForbidden {
			t.Fatalf("%s made a key: %d", name, code)
		}
		if code, _, _ := kh.call("GET", keyListPath, token, nil); code != http.StatusForbidden {
			t.Fatalf("%s listed keys: %d", name, code)
		}
	}
	for name, bad := range map[string]map[string]any{
		"access":  {"scope": body["scope"], "name": "x", "access": "admin"},
		"expiry":  {"scope": body["scope"], "name": "x", "access": "read", "expires_in_days": 91},
		"name":    {"scope": body["scope"], "name": "", "access": "read"},
		"secret":  {"scope": body["scope"], "name": "sk-" + strings.Repeat("a1", 12), "access": "read"},
		"unknown": {"scope": body["scope"], "name": "x", "access": "read", "role": "human"},
	} {
		if code, _, _ := kh.call("POST", "/v1/api-keys", kh.f.human, bad); code < 400 || code >= 500 {
			t.Fatalf("%s accepted: %d", name, code)
		}
	}
}

func TestAPIKeyUseRevokeAndExpiry(t *testing.T) {
	kh := newKeyHarness(t)
	key, id := kh.create("read", "")
	if code, out, body := kh.call("GET", "/v1/assistant/session", key, nil); code != 200 || out["project_id"] != "proj-a" {
		t.Fatalf("session: %d %s", code, body)
	}
	if kh.repo.keys[tokenDigest(key)].LastUsedAt == nil {
		t.Fatal("use not recorded")
	}
	// Scope limits: a read key cannot write, and cannot leave its space.
	if code, _, _ := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "likes tea"}); code != http.StatusForbidden {
		t.Fatalf("a read key remembered: %d", code)
	}
	if code, _, _ := kh.call("GET", "/v1/memories?workspace_id=ws-b&project_id=proj-b", key, nil); code != http.StatusForbidden {
		t.Fatalf("a key left its space: %d", code)
	}
	if code, _, _ := kh.call("DELETE", "/v1/api-keys/"+id+"?workspace_id=ws-a&project_id=proj-a", key, nil); code != http.StatusForbidden {
		t.Fatalf("a key revoked itself: %d", code)
	}
	if code, _, body := kh.call("DELETE", "/v1/api-keys/"+id+"?workspace_id=ws-a&project_id=proj-a", kh.f.human, nil); code != 200 {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if code, _, _ := kh.call("GET", "/v1/assistant/session", key, nil); code != http.StatusForbidden {
		t.Fatalf("a revoked key works: %d", code)
	}
	revoked := false
	for _, rec := range kh.f.repo.store["audit_events"] {
		revoked = revoked || rec.Kind == "api_key.revoke"
	}
	if !revoked {
		t.Fatal("revoke not audited")
	}
	// Expiry.
	other, _ := kh.create("read", "")
	kh.repo.keys[tokenDigest(other)].ExpiresAt = time.Now().Add(-time.Minute)
	if code, _, _ := kh.call("GET", "/v1/assistant/session", other, nil); code != http.StatusForbidden {
		t.Fatalf("an expired key works: %d", code)
	}
	_, out, _ := kh.call("GET", keyListPath, kh.f.human, nil)
	statuses := map[any]bool{}
	for _, item := range out["items"].([]any) {
		statuses[item.(map[string]any)["status"]] = true
	}
	if !statuses["revoked"] || !statuses["expired"] {
		t.Fatal(statuses)
	}
}

func TestAssistantAPIHappyPath(t *testing.T) {
	kh := newKeyHarness(t)
	key, _ := kh.create("write", "u1")
	// An active memory in the key's user scope to recall and list.
	userScope := Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, UserID: "u1"}
	kh.f.captureAndReview(kh.f.human, captureInput(userScope, "e-tea", explicit("아침에는 녹차를 마신다")))
	code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "Prefers short answers", "basis": "explicit_user"})
	if code != 200 || out["status"] != "candidate" || out["candidate_id"] == "" {
		t.Fatalf("remember: %d %s", code, body)
	}
	cand := kh.f.get(kh.f.human, "memory_candidates", userScope, out["candidate_id"].(string))
	if cand.Scope.UserID != "u1" || cand.Status != "candidate" {
		t.Fatal("remembered outside the key's user scope or activated without review", cand.Scope, cand.Status)
	}
	code, out, body = kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "녹차", "limit": 3})
	if code != 200 || out["authority"] != AuthorityDataOnly || len(out["items"].([]any)) == 0 {
		t.Fatalf("recall: %d %s", code, body)
	}
	if code, out, body = kh.call("GET", "/v1/assistant/memories?limit=5", key, nil); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("list: %d %s", code, body)
	}
	memID := out["items"].([]any)[0].(map[string]any)["id"].(string)
	if code, _, _ := kh.call("GET", "/v1/assistant/memories?workspace_id=ws-b", key, nil); code != http.StatusBadRequest {
		t.Fatalf("a scope parameter was accepted: %d", code)
	}
	if code, out, body = kh.call("GET", "/v1/assistant/profile", key, nil); code != 200 || len(out["facts"].([]any)) != 1 {
		t.Fatalf("profile: %d %s", code, body)
	}
	if code, out, body = kh.call("POST", "/v1/assistant/forget", key, map[string]any{"memory_id": memID}); code != 200 || out["status"] != "proposed" {
		t.Fatalf("forget: %d %s", code, body)
	}
	if mem := kh.f.get(kh.f.human, "memories", userScope, memID); mem.Status != "active" {
		t.Fatal("forget deleted the memory without the owner", mem.Status)
	}
}

// Without a daily candidate allowance remember is a server problem (503), not bad input; a spent
// allowance is 429. Recall keeps working either way.
func TestAssistantRememberRefusalsKeepTheirStatus(t *testing.T) {
	kh := newKeyHarness(t)
	key, _ := kh.create("write", "u1")
	kh.f.svc.CandidateDailyLimit = 0
	if code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "I prefer morning meetings before 10am."}); code != http.StatusServiceUnavailable || out["code"] != "dependency_unavailable" {
		t.Fatalf("remember without an allowance: %d %s", code, body)
	}
	kh.f.svc.CandidateDailyLimit = 1
	if code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "I prefer morning meetings before 10am."}); code != 200 || out["status"] != "candidate" {
		t.Fatalf("remember with an allowance: %d %s", code, body)
	}
	if code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": "My team meets on Thursdays."}); code != http.StatusTooManyRequests || out["code"] != "candidate_daily_limit" {
		t.Fatalf("remember past the allowance: %d %s", code, body)
	}
	if code, _, body := kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "meetings"}); code != 200 {
		t.Fatalf("recall: %d %s", code, body)
	}
}

func TestAssistantAPIRefusesSecretsAndBadInput(t *testing.T) {
	kh := newKeyHarness(t)
	key, _ := kh.create("write", "")
	secret := "deploy key ghp_" + strings.Repeat("Ab3", 12)
	if code, out, body := kh.call("POST", "/v1/assistant/remember", key, map[string]any{"text": secret}); code != http.StatusUnprocessableEntity || out["code"] != "secret_detected" {
		t.Fatalf("secret: %d %s", code, body)
	}
	for name, bad := range map[string]map[string]any{
		"empty":   {"text": " "},
		"kind":    {"text": "x", "kind": "rule"},
		"scope":   {"text": "x", "scope": map[string]string{"workspace_id": "ws-b"}},
		"basis":   {"text": "x", "basis": "owner_approved"},
		"toolong": {"text": strings.Repeat("a", 4001)},
	} {
		if code, _, _ := kh.call("POST", "/v1/assistant/remember", key, bad); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if code, _, _ := kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "x", "limit": 50}); code != http.StatusBadRequest {
		t.Fatalf("limit: %d", code)
	}
	if code, _, _ := kh.call("POST", "/v1/assistant/recall", "", map[string]any{"query": "x"}); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
}

func TestAssistantOpenAPIDocument(t *testing.T) {
	kh := newKeyHarness(t)
	req := httptest.NewRequest("GET", "/v1/assistant/openapi.json", nil)
	req.Host = "arkism.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	kh.h.ServeHTTP(w, req)
	var doc map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
		t.Fatalf("document: %d", w.Code)
	}
	servers, _ := doc["servers"].([]any)
	if len(servers) != 1 || servers[0].(map[string]any)["url"] != "https://arkism.example.com" {
		t.Fatal(doc["servers"])
	}
	paths := doc["paths"].(map[string]any)
	for _, p := range []string{"/v1/assistant/remember", "/v1/assistant/recall", "/v1/assistant/profile", "/v1/assistant/memories", "/v1/assistant/forget"} {
		if paths[p] == nil {
			t.Fatal("missing", p)
		}
		if _, ok := httpRoutePolicies[strings.ToUpper(firstMethod(paths[p].(map[string]any)))+" "+p]; !ok {
			t.Fatal("no route for", p)
		}
	}
	req = httptest.NewRequest("GET", "/v1/assistant/openapi.json", nil)
	req.Host = `evil"},{"url":"x`
	w = httptest.NewRecorder()
	kh.h.ServeHTTP(w, req)
	if json.Unmarshal(w.Body.Bytes(), &doc) != nil || strings.Contains(w.Body.String(), "evil") {
		t.Fatal("a bad host reached the document")
	}
}

func firstMethod(ops map[string]any) string {
	for m := range ops {
		return m
	}
	return ""
}
