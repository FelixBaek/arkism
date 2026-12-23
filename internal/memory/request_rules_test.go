package memory

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// A refused request says which field is wrong, so a caller need not guess from the whole document.
func TestRefusedRequestsNameTheField(t *testing.T) {
	f := newFixture(t)
	f.auth.actors[f.human].verbs["manage"] = true
	h := Handler(f.svc)
	scope := `"scope":` + structuredText(scopeA)
	const q = "?workspace_id=ws-a&project_id=proj-a"
	for _, c := range []struct{ method, path, body, field string }{
		{"POST", "/v1/search", `{` + scope + `}`, "query:"},
		{"POST", "/v1/search", `{"query":"x"}`, "scope:"},
		{"POST", "/v1/search", ``, "body: empty"},
		{"POST", "/v1/search", `{"scope":3}`, "scope: wrong JSON type"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","limit":51}`, "limit:"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","purpose":"later"}`, "purpose:"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","timezone":"Mars/Base"}`, "timezone:"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","budget_tokens":5}`, "budget_tokens:"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","modes":["guess"]}`, "modes:"},
		{"POST", "/v1/search", `{` + scope + `,"query":"x","filters":{"statuses":["gone"]}}`, "filters:"},
		{"POST", "/v1/memory/role-search", `{` + scope + `,"query":"x","role":"cook"}`, "role:"},
		{"POST", "/v1/context/build", `{` + scope + `,"task":"x"}`, "token_encoding:"},
		{"POST", "/v1/context/pins", `{` + scope + `}`, "agent:"},
		{"GET", "/v1/profile" + q + "&max_tokens=49", "", "max_tokens: must be 50 to 8000"},
		{"GET", "/v1/profile" + q + "&max_token=60", "", `query: unknown parameter "max_token"`},
		{"GET", "/v1/profile", "", "scope:"},
		{"POST", "/v1/reflect", `{` + scope + `,"query":"x","max_tokens":3}`, "max_tokens:"},
		{"POST", "/v1/reflect", `{` + scope + `,"query":"x","tags_match":"most","tags":["a"]}`, "filters:"},
		{"POST", "/v1/api-keys", `{` + scope + `,"access":"read"}`, "name:"},
		{"POST", "/v1/api-keys", `{` + scope + `,"name":"phone","access":"admin"}`, "access: must be read or write"},
		{"POST", "/v1/api-keys", `{` + scope + `,"name":"phone","access":"read","expires_in_days":900}`, "expires_in_days:"},
		{"POST", "/v1/mental-models/cron-preview", `{` + scope + `,"cron":"often"}`, "cron:"},
		{"DELETE", "/v1/mental-models/m1", ``, "body: empty"},
		{"DELETE", "/v1/mental-models/m1", `{` + scope + `}`, "expected_revision:"},
		{"POST", "/v1/mental-models/m1/review", `{` + scope + `,"expected_revision":1}`, "action:"},
		{"GET", "/v1/digests" + q, "", "kind: must be topic or user"},
		{"GET", "/v1/digests" + q + "&kind=topic&status=old", "", "status:"},
		{"POST", "/v1/digests/plan", `{` + scope + `}`, "kind:"},
		{"GET", "/v1/memories" + q + "&limit=1000", "", "limit: must be 1 to 100"},
		{"GET", "/v1/memories" + q + "&kind=fact", "", "kind:"},
		{"GET", "/v1/memories" + q + "&cursor=x", "", "cursor:"},
		{"GET", "/v1/sources" + q + "&collected_from=yesterday", "", "collected_from:"},
		{"POST", "/v1/memories/at", `{` + scope + `}`, "as_of:"},
		{"POST", "/v1/memories/m1/expiry", `{` + scope + `}`, "expected_revision:"},
		{"POST", "/v1/session-archives/list", `{` + scope + `}`, "limit:"},
		{"POST", "/v1/session-archives/search", `{` + scope + `}`, "q:"},
		{"POST", "/v1/directives", `{` + scope + `,"title":"x"}`, "rule:"},
		{"GET", "/v1/entities" + q + "&limit=5000", "", "limit:"},
		{"GET", "/v1/retrieval-traces" + q + "&kind=all", "", "kind:"},
		{"POST", "/v1/session-messages/send", `{` + scope + `,"event_id":"e1"}`, "target_session:"},
		{"POST", "/v1/task-leases/acquire", `{` + scope + `}`, "resource_key:"},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+f.human)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var got map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != 400 || got["code"] != "invalid_request" || !strings.HasPrefix(got["detail"], c.field) {
			t.Errorf("%s %s %s: %d %s, want %q", c.method, c.path, c.body, w.Code, w.Body.String(), c.field)
		}
	}
}

// A key pasted into the wrong place must not come back in the reason.
func TestRefusalReasonsNeverRepeatASecret(t *testing.T) {
	const key = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	_, err := queryParams("workspace_id=w&"+key+"=1", "workspace_id")
	decodeErr := func(body string) error {
		var in struct {
			At      time.Time          `json:"at"`
			Weights map[string]float64 `json:"weights"`
		}
		d := json.NewDecoder(strings.NewReader(body))
		d.DisallowUnknownFields()
		return invalidf("%s", decodeReason(d.Decode(&in), 64))
	}
	badStatus := checkTransition(testCtx, nil, colMemories, ChangeInput{Status: key}, &Record{Status: "active", Revision: 1}, nil, false, 1)
	for _, err := range []error{err, badStatus, decodeErr(`{"at":"` + key + `"}`), decodeErr(`{"` + key + `":1}`), decodeErr(`{"weights":{"` + key + `":"high"}}`), checkFields(noSecretRule("q", key)), apiKeyInputError(APIKeyInput{Scope: scopeA, Name: key, Access: "read"})} {
		if d := detailOf(t, err); strings.Contains(d, "ghp_") {
			t.Fatal(d)
		}
	}
}

// Every request that carries JSON describes it, so a caller sent to the document by a refusal finds the fields there.
func TestOpenAPIDescribesEveryRequestBody(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			RequestBody json.RawMessage `json:"requestBody"`
		} `json:"paths"`
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, r := range sourceRoutes(t) {
		body := r.method == "POST" || r.method == "PUT" || r.method == "PATCH" || httpRoutePolicies[r.method+" "+r.path].scope == routeJSON
		if op := spec.Paths[strings.ReplaceAll(r.path, "/{$}", "/")][strings.ToLower(r.method)]; body && len(op.RequestBody) == 0 {
			t.Errorf("no requestBody in api/openapi.yaml: %s %s (%s); add it to request_bodies in api/management-contracts.json", r.method, r.path, r.file)
		}
	}
}
