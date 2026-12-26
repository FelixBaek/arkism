package capture

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// fakeResponses serves the Responses protocol on a fixed 28xxx loopback port: reply builds the answer body (status
// is the HTTP status). It records each request's body and headers.
type seenRequest struct {
	body   map[string]any
	header http.Header
}

func fakeResponses(t *testing.T, port string, status int, reply map[string]any) (string, *[]seenRequest) {
	t.Helper()
	var seen []seenRequest
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Skip("test port busy:", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, seenRequest{body, r.Header.Clone()})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return srv.URL, &seen
}

func completed(text string) map[string]any {
	return map[string]any{"status": "completed", "output": []any{
		map[string]any{"type": "reasoning", "content": []any{}},
		map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": text}}}}}
}

func opencodeEnv(t *testing.T, base string) {
	t.Setenv("ARKISM_CONFIG", "")
	t.Setenv("ARKISM_REVIEW_PROVIDER", "openai-compatible")
	t.Setenv("ARKISM_REVIEW_PROTOCOL", "responses")
	t.Setenv("ARKISM_REVIEW_BASE_URL", base+"/v1")
	t.Setenv("ARKISM_REVIEW_API_KEY", testReviewKey)
	t.Setenv("ARKISM_REVIEW_MODEL", "gpt-6-luna")
}

const oneClaim = `{"claims": [{"subject": "user", "text": "The user prefers tabs.", "kind": "user", "quote": "I prefer tabs", "reason": "stated",
"confidence": 0.9, "supersedes_id": null, "risk": "low", "risk_reasons": [], "dup_hint": "", "occurred_from": "", "occurred_to": "",
"rule": "", "decision_status": "", "temporary": false, "entities": [], "relations": []}]}`

var sessionHex = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestExtractionRunsOnTheResponsesEndpointWithSessionAndAgentHeaders(t *testing.T) {
	url, seen := fakeResponses(t, "28471", 200, completed("```json\n"+oneClaim+"\n```"))
	opencodeEnv(t, url)
	model := reviewAPIPrefix + "gpt-6-luna"
	call := func(sid string) any {
		defer useModelSession(sid)()
		out, err := llmReal("SYSTEM", "USER MESSAGES", model, 30*time.Second, claimsSchema, "claims")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := call("session-1")
	if list, _ := out.([]any); len(list) != 1 {
		t.Fatal(out)
	}
	call("session-1")
	call("session-2")
	if len(*seen) != 3 {
		t.Fatal(len(*seen))
	}
	first := (*seen)[0]
	if got := first.header.Get("Authorization"); got != "Bearer "+testReviewKey {
		t.Fatal("auth", got)
	}
	if ua := first.header.Get("User-Agent"); !strings.HasPrefix(ua, "arkism/") || strings.Contains(ua, "Go-http-client") {
		t.Fatal("user agent", ua)
	}
	s1, s1again, s2 := first.header.Get("X-Opencode-Session"), (*seen)[1].header.Get("X-Opencode-Session"), (*seen)[2].header.Get("X-Opencode-Session")
	if !sessionHex.MatchString(s1) || s1 != s1again || s1 == s2 || strings.Contains(s1, "session-1") {
		t.Fatal("session ids", s1, s1again, s2)
	}
	body := first.body
	if body["model"] != "gpt-6-luna" || body["store"] != false || !strings.Contains(body["instructions"].(string), "SYSTEM") ||
		!strings.Contains(body["instructions"].(string), `"claims"`) || body["temperature"] != nil || body["messages"] != nil {
		t.Fatal(body)
	}
	if host.MustDumps(body["text"], host.DumpOpts{}) != `{"format": {"type": "json_object"}}` ||
		host.MustDumps(body["input"], host.DumpOpts{}) != `[{"content": [{"text": "USER MESSAGES", "type": "input_text"}, {"text": "Answer in JSON.", "type": "input_text"}], "role": "user"}]` {
		t.Fatal(body)
	}
}

func TestExtractionOnTheEndpointFailsClosed(t *testing.T) {
	for i, tc := range []struct {
		name   string
		status int
		reply  map[string]any
		code   string
	}{
		{"not json", 200, completed("I cannot help with that"), "review_api_no_json"},
		{"missing field", 200, completed(`{"claims": [{"subject": "user", "text": "x"}]}`), "review_api_no_json"},
		{"bad enum", 200, completed(strings.Replace(oneClaim, `"low"`, `"maybe"`, 1)), "review_api_no_json"},
		{"extra field", 200, completed(strings.Replace(oneClaim, `"relations": []`, `"relations": [], "secret": "x"`, 1)), "review_api_no_json"},
		{"refused", 200, map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "refusal", "refusal": "no"}}}}}, "review_api_no_json"},
		{"incomplete", 200, map[string]any{"status": "incomplete", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": oneClaim}}}}}, "review_api_no_json"},
		{"missing session", 400, map[string]any{"error": map[string]any{"type": "MissingSessionID", "message": "key " + testReviewKey}}, "review_api_http_400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, _ := fakeResponses(t, "2848"+string(rune('0'+i)), tc.status, tc.reply)
			opencodeEnv(t, url)
			_, err := llmReal("s", "u", reviewAPIPrefix+"gpt-6-luna", 30*time.Second, claimsSchema, "claims")
			if err == nil || !strings.Contains(err.Error(), tc.code) || strings.Contains(err.Error(), testReviewKey) || strings.Contains(err.Error(), url) {
				t.Fatal(err)
			}
		})
	}
	t.Run("unknown protocol", func(t *testing.T) {
		opencodeEnv(t, "https://llm.example")
		t.Setenv("ARKISM_REVIEW_PROTOCOL", "grpc")
		if _, err := llmReal("s", "u", reviewAPIPrefix+"x", time.Second, claimsSchema, "claims"); err == nil || !strings.Contains(err.Error(), "review_api_bad_protocol") {
			t.Fatal(err)
		}
	})
}

func TestServerCaptureSettingsComeFromTheClientFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "opencode.key")
	if err := os.WriteFile(keyFile, []byte("\ufefffile-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "client.env")
	lines := "ARKISM_REFLECT_MODEL=openai-compatible:gpt-6-luna\nARKISM_REVIEW_PROVIDER=openai-compatible\nARKISM_REVIEW_PROTOCOL=responses\nARKISM_REVIEW_BASE_URL=https://opencode.example/go/v1\n" +
		"ARKISM_REVIEW_MODEL=gpt-6-luna\nARKISM_REVIEW_API_KEY_FILE=" + keyFile + "\nARKISM_REVIEW_API_KEY=inline-key-is-ignored\n"
	if err := os.WriteFile(conf, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ARKISM_REFLECT_MODEL", "ARKISM_REVIEW_PROVIDER", "ARKISM_REVIEW_PROTOCOL", "ARKISM_REVIEW_BASE_URL", "ARKISM_REVIEW_MODEL", "ARKISM_REVIEW_API_KEY_FILE", "ARKISM_REVIEW_API_KEY", "ARKISM_REVIEW_FALLBACK_MODEL"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("ARKISM_CONFIG", conf)
	if model, _ := reviewCall(); model != reviewAPIPrefix+"gpt-6-luna" {
		t.Fatal(model)
	}
	if p, ok := reviewProtocol(); !ok || p != "responses" {
		t.Fatal(p, ok)
	}
	// The reflection model comes from the same file, and matches the review model in what the host reports.
	keep := reflectModel
	t.Cleanup(func() { reflectModel = keep })
	reflectModel = host.ClientSetting("ARKISM_REFLECT_MODEL", "sonnet")
	if _, reflect := RoleDefaults(); reflect != reviewAPIPrefix+"gpt-6-luna" {
		t.Fatal(reflect)
	}
	// The key is never read from the shared file itself, only from the file it names.
	if k := reviewAPIKey("https://opencode.example/go/v1"); k != "file-key" {
		t.Fatal(k)
	}
	if !apiConfigured() {
		t.Fatal("configured from the file")
	}
}

func TestAnEndpointExtractorIsKeptOverRolePicksAndReportedAsReady(t *testing.T) {
	t.Setenv("ARKISM_CONFIG", "")
	keep, keepVia := capModel, modelVia
	t.Cleanup(func() { capModel, modelVia = keep, keepVia })
	capModel = reviewAPIPrefix + "gpt-6-luna"
	capGetKeep := capGet
	t.Cleanup(func() { capGet = capGetKeep })
	capGet = func(string, time.Duration) (map[string]any, error) {
		return map[string]any{"providers": map[string]any{"roles": map[string]any{"extract": map[string]any{"model": "gpt-5-codex", "via": "subscription"}}}}, nil
	}
	useRoleModels()
	if capModel != reviewAPIPrefix+"gpt-6-luna" {
		t.Fatal("a role pick replaced the endpoint model", capModel)
	}
	if claudeName(capModel) != capModel {
		t.Fatal(claudeName(capModel))
	}
	t.Setenv("ARKISM_REVIEW_BASE_URL", "https://opencode.example/go/v1")
	t.Setenv("ARKISM_REVIEW_PROTOCOL", "responses")
	t.Setenv("ARKISM_REVIEW_API_KEY", "k")
	st := ExtractorStatus(capGet)
	if cli, _ := st.Get("cli"); cli != "api" {
		t.Fatal(st)
	}
	if state, _ := st.Get("state"); state != "ready" {
		t.Fatal(st)
	}
	t.Setenv("ARKISM_REVIEW_API_KEY", "")
	t.Setenv("ARKISM_REVIEW_API_KEY_FILE", "")
	keysKeep := host.KeysFile
	t.Cleanup(func() { host.KeysFile = keysKeep })
	host.KeysFile = filepath.Join(t.TempDir(), "keys.json")
	if state, _ := ExtractorStatus(capGet).Get("state"); state != "not_configured" {
		t.Fatal(state)
	}
}

func TestSchemaAnswer(t *testing.T) {
	schema := `{"type": "object", "additionalProperties": false, "required": ["a"], "properties": {"a": {"type": "array", "minItems": 1, "maxItems": 2,
"items": {"anyOf": [{"type": "string", "maxLength": 3}, {"type": "null"}]}}, "n": {"type": "integer", "minimum": 0, "maximum": 5}, "e": {"enum": ["x", 1]}}}`
	for in, want := range map[string]bool{
		`{"a": ["abc"]}`:              true,
		`{"a": [null, "x"], "n": 5}`:  true,
		`{"a": ["x"], "e": 1}`:        true,
		`{"a": ["x"], "e": "x"}`:      true,
		`{"a": []}`:                   false,
		`{"a": ["x", "y", "z"]}`:      false,
		`{"a": ["abcd"]}`:             false,
		`{"a": [1]}`:                  false,
		`{"a": ["x"], "n": 1.5}`:      false,
		`{"a": ["x"], "n": 6}`:        false,
		`{"a": ["x"], "e": "y"}`:      false,
		`{"a": ["x"], "other": true}`: false,
		`{"n": 1}`:                    false,
	} {
		out, err := loadObj([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if got := schemaAnswer(out, schema); got != want {
			t.Errorf("%s: got %v", in, got)
		}
	}
	if schemaAnswer(map[string]any{}, "not a schema") {
		t.Fatal("an unreadable schema accepts nothing")
	}
	// Every capture schema sent to the endpoint is one the checker reads.
	for _, s := range []string{claimsSchema, captureSchema(assistantResultsMode), reflectSchema, autosaveSchema, reviewSchema, sessionSchemaJSON, siSchema} {
		var v any
		if json.Unmarshal([]byte(s), &v) != nil {
			t.Fatal("schema is not JSON")
		}
	}
}
