package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What common Chat and Responses clients send and are told: fields that change nothing pass, every refusal
// names its field, and a provider's refusal does not read like the caller's mistake.

func chatRequest(extra string) string {
	return `{"model": "custom-test/first", "messages": [{"role": "user", "content": "hi"}]` + extra + `}`
}

// wantRefusal checks code, param and that the message repeats both for a person.
func wantRefusal(t *testing.T, reply response, status int, code, field string) {
	t.Helper()
	e := at(parsed(t, reply.body), "error")
	message, _ := get(e, "message").(string)
	param, _ := get(e, "param").(string)
	if reply.status != status || get(e, "code") != code || param != field || !strings.HasPrefix(message, code+": ") || !strings.Contains(message, field) {
		t.Fatalf("got %d %s\nwant %d %s about %q", reply.status, reply.body, status, code, field)
	}
}

func TestChatFieldsWithoutEffectAreLeftOut(t *testing.T) {
	f := newFixture(t)
	extras := []string{`"user": "u1"`, `"safety_identifier": "u1"`, `"prompt_cache_key": "k"`, `"metadata": {"a": "b"}`, `"seed": 7`,
		`"logprobs": false`, `"top_logprobs": 0`, `"frequency_penalty": 0`, `"presence_penalty": 0.0`, `"logit_bias": {}`,
		`"service_tier": "auto"`, `"store": false`, `"modalities": ["text"]`, `"response_format": {"type": "text"}`,
		`"stream": null`, `"stop": null, "tools": null, "tool_choice": null, "parallel_tool_calls": null, "max_tokens": null`}
	extras = append(extras, strings.Join(extras[:len(extras)-1], ", "))
	f.native(t)
	for _, extra := range extras {
		f.clear()
		mustStatus(t, f.post(chatRequest(", "+extra)), 200)
		sameJSON(t, f.seenList()[0].body, `{"model": "first", "messages": [{"role": "user", "content": "hi"}]}`)
	}
	f.route(f.defaultWhere)
	delete(f.replies, "first")
	mustStatus(t, f.post(chatRequest(", "+extras[len(extras)-1])), 200)
}

func TestChatRefusalNamesTheField(t *testing.T) {
	f := newFixture(t)
	f.native(t)
	for _, c := range []struct{ extra, code, field string }{
		{`"frequency_penalty": 0.5`, "unsupported_field", "frequency_penalty"},
		{`"logprobs": true`, "unsupported_field", "logprobs"},
		{`"store": true`, "unsupported_field", "store"},
		{`"reasoning_effort": "high"`, "unsupported_field", "reasoning_effort"},
		{`"response_format": {"type": "json_schema", "json_schema": {"name": "a", "schema": {}, "strict": true}}`, "unsupported_field", "response_format.json_schema.strict"},
		{`"tools": [{"type": "function", "function": {"name": "f", "strict": true}}]`, "unsupported_field", "tools[0].function.strict"},
		{`"temperature": 1.5`, "invalid_option", "temperature"},
		{`"max_tokens": 0`, "invalid_option", "max_tokens"},
		{`"n": 2`, "invalid_option", "n"},
		{`"stop": []`, "invalid_option", "stop"},
		{`"stream_options": {"include_usage": true}`, "invalid_option", "stream_options"},
		{`"tool_choice": "required"`, "invalid_tool_choice", "tool_choice"}} {
		wantRefusal(t, f.post(chatRequest(", "+c.extra)), 400, c.code, c.field)
	}
	for messages, field := range map[string]string{
		`[{"role": "user", "name": "kim", "content": "hi"}]`:                                                  "messages[0].name",
		`[{"role": "system", "content": "s"}, {"role": "user", "content": [{"type": "input_audio"}]}]`:        "messages[1].content[0]",
		`[{"role": "user", "content": "hi"}, {"role": "assistant", "refusal": "no"}]`:                         "messages[1].refusal",
		`[{"role": "user", "content": "hi"}, {"role": "assistant", "tool_calls": [{"id": "a", "index": 0}]}]`: "messages[1].tool_calls[0].index"} {
		wantRefusal(t, f.post(`{"model": "custom-test/first", "messages": `+messages+`}`), 400, "unsupported_field", field)
	}
	wantRefusal(t, f.post(`{"messages": [{"role": "user", "content": "hi"}]}`), 400, "invalid_request", "model")
	if f.seenCount() != 0 {
		t.Fatal("a refused request was sent")
	}
	// An unknown name is the caller's own text: it is cut and never breaks the answer.
	reply := f.post(chatRequest(`, "` + strings.Repeat("x", 5000) + `\ud800": 1`))
	if param, _ := at(parsed(t, reply.body), "error", "param").(string); reply.status != 400 || len(param) != 200 {
		t.Fatalf("%d %s", reply.status, reply.body)
	}
}

func TestChatReplyCanBeSentBackAsHistory(t *testing.T) {
	f := newFixture(t)
	f.native(t)
	mustStatus(t, f.post(`{"model": "custom-test/first", "messages": [{"role": "user", "content": "hi"},
		{"role": "assistant", "content": "hello", "refusal": null, "annotations": [], "audio": null, "function_call": null, "tool_calls": null},
		{"role": "assistant", "content": "still here", "tool_calls": [], "annotations": [{"type": "url_citation"}]},
		{"role": "user", "content": "again"}]}`), 200)
	sameJSON(t, at(f.seenList()[0].body, "messages"), `[{"role": "user", "content": "hi"}, {"role": "assistant", "content": "hello"},
		{"role": "assistant", "content": "still here"}, {"role": "user", "content": "again"}]`)
}

func TestResponsesWithoutStoreIsServedAsNotStored(t *testing.T) {
	f := newResponses(t)
	f.respNative()
	f.reply("first", respChatReply(t, "first"))
	for _, extra := range []string{``, `, "store": null`, `, "user": "u1", "service_tier": "default", "top_logprobs": 0`,
		`, "temperature": null, "top_p": null, "tools": null, "metadata": null, "max_output_tokens": null, "stream": null, "truncation": null`} {
		reply := f.post(`{"model": "custom-test/first", "input": "hi"` + extra + `}`)
		if reply.status != 200 || at(parsed(t, reply.body), "store") != false {
			t.Fatalf("%s: %d %s", extra, reply.status, reply.body)
		}
	}
}

func TestResponsesRefusalNamesTheField(t *testing.T) {
	f := newResponses(t)
	f.respNative()
	tool := M{"type": "function", "name": "f", "parameters": M{"type": "object"}}
	for _, c := range []struct {
		key         string
		value       any
		code, field string
	}{
		{"store", true, "unsupported_field", "store"},
		{"previous_response_id", "resp_1", "unsupported_field", "previous_response_id"},
		{"truncation", "auto", "unsupported_field", "truncation"},
		{"max_tool_calls", 3, "unsupported_field", "max_tool_calls"},
		{"reasoning", M{"effort": "enormous"}, "invalid_request", "reasoning"},
		{"text", M{"verbosity": "low"}, "unsupported_field", "text.verbosity"},
		{"tools", []any{tool}, "unsupported_field", "tools[0].strict"},
		{"tools", []any{M{"type": "file_search"}}, "unsupported_field", "tools[0].type"},
		{"temperature", 1.5, "invalid_option", "temperature"},
		{"max_output_tokens", 0, "invalid_option", "max_output_tokens"},
		{"input", []any{M{"role": "user", "content": "hi"}, M{"role": "user", "content": []any{M{"type": "input_audio"}}}}, "unsupported_field", "input[1].content[0]"},
		{"input", []any{M{"type": "function_call_output", "call_id": "orphan", "output": "x"}}, "invalid_tool_sequence", "input"},
	} {
		wantRefusal(t, f.post(responsesRequest(c.key, c.value)), 400, c.code, c.field)
	}
	if f.seenCount() != 0 {
		t.Fatal("a refused request was sent")
	}
}

func TestUnknownModelIsNotFoundAndNamed(t *testing.T) {
	f := newFixture(t)
	f.route(func(string) *where { return nil })
	wantRefusal(t, f.post(chatRequest("")), 404, "model_not_found", "model")
	f.url = f.gw.URL + "/v1/responses"
	wantRefusal(t, f.post(responsesRequest()), 404, "model_not_found", "model")
	f.url = f.gw.URL + "/v1/messages" // its clients read the Messages form
	if reply := f.post(chatRequest(`, "max_tokens": 9`)); reply.status != 400 || at(parsed(t, reply.body), "type") != "error" {
		t.Fatalf("messages: %d %s", reply.status, reply.body)
	}
}

func TestProviderRefusalsKeepTheirMeaningAndWait(t *testing.T) {
	f := newFixture(t)
	status := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("retry-after", "7")
		w.Header().Set("x-private", "host-secret")
		w.WriteHeader(status)
		fmt.Fprint(w, `{"error": {"message": "provider text with host-secret"}}`)
	}))
	t.Cleanup(provider.Close)
	f.route(func(string) *where {
		return &where{kind: "chat", base: provider.URL, key: "host-secret", name: "first"}
	})
	for code, kind := range map[int]string{401: "authentication_error", 402: "invalid_request_error", 403: "permission_error",
		404: "invalid_request_error", 422: "invalid_request_error", 429: "rate_limit_error"} {
		status = code
		f.clear()
		reply := f.post("")
		wantRefusal(t, reply, code, fmt.Sprintf("upstream_http_%d", code), "")
		if at(parsed(t, reply.body), "error", "type") != kind || reply.header.Get("retry-after") != "7" ||
			reply.header.Get("x-private") != "" || strings.Contains(string(reply.body), "provider text") {
			t.Fatalf("%d: %v %s", code, reply.header, reply.body)
		}
	}
	// A group answers with its first member's refusal; the wait of the last one is not that member's.
	status = 429
	f.clear()
	f.setDecision("custom-test/first", "custom-test/backup")
	reply := f.post(`{"model": "group/test", "messages": [{"role": "user", "content": "hi"}]}`)
	wantRefusal(t, reply, 429, "upstream_http_429", "")
	if reply.header.Get("retry-after") != "" {
		t.Fatal(reply.header)
	}
}

func TestSubscriptionTargetsNameTheFieldTheyCannotServe(t *testing.T) {
	f := newFixture(t)
	calls := noExecution(t)
	f.auth = authError("claude_subscription_requires_cli")
	swap(t, &claudeProfile, func(string) (map[string]any, string, error) {
		t.Error("CLI chosen")
		return nil, "", claudeErr("login_unavailable", 503)
	})
	tools := `, "tools": [{"type": "function", "function": {"name": "f"}}]`
	for _, c := range []struct {
		w            *where
		extra, field string
	}{
		{&where{kind: "codex", model: "gpt-test"}, `, "temperature": 0.2`, "temperature"},
		{&where{kind: "codex", model: "gpt-test"}, `, "stop": "x"`, "stop"},
		{&where{kind: "codex", model: "gpt-test"}, `, "max_tokens": 5`, "max_tokens"},
		{&where{kind: "anthropic"}, `, "top_p": 0.2`, "top_p"},
		{&where{kind: "anthropic"}, tools + `, "tool_choice": "required"`, "tool_choice"},
		{&where{kind: "anthropic"}, tools + `, "tool_choice": "auto", "parallel_tool_calls": false`, "parallel_tool_calls"},
		{&where{kind: "google", model: "gemini-test"}, tools + `, "parallel_tool_calls": false`, "parallel_tool_calls"},
		{&where{kind: "cursor", model: "auto"}, tools, "tools"},
	} {
		f.route(func(string) *where { return c.w })
		request := strings.Replace(chatRequest(c.extra), "custom-test/first", "anthropic/claude-test", 1)
		wantRefusal(t, f.post(request), 400, "unsupported_field", c.field)
		f.setDecision("anthropic/claude-test")
		wantRefusal(t, f.post(strings.Replace(request, "anthropic/claude-test", "group/test", 1)), 400, "unsupported_field", c.field)
	}
	f.route(func(string) *where { return &where{kind: "codex", model: "gpt-test"} })
	f.url = f.gw.URL + "/v1/responses"
	wantRefusal(t, f.post(responsesRequest("max_output_tokens", 5)), 400, "unsupported_field", "max_output_tokens")
	if *calls != 0 || f.seenCount() != 0 || f.reportCount() != 0 {
		t.Fatal("a refused request ran")
	}
}

// The server's own model calls ask once more without optional fields when the code says so.
func TestRefusalKeepsTheCodeProgramsLookFor(t *testing.T) {
	raw := string(chatRefusal("unsupported_field", "max_tokens", 400, false))
	if !strings.Contains(raw, `"unsupported_field"`) {
		t.Fatal(raw)
	}
	same(t, parsed(t, chatRefusal("secret upstream text", "", 400, false)), `{"error":{"message":"invalid_request","type":"invalid_request_error","param":null,"code":"invalid_request"}}`)
}
