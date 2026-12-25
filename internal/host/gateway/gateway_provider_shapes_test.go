package gateway

import (
	"strings"
	"testing"
)

func shapeChunk(delta, finish string) string {
	if finish != "null" {
		finish = `"` + finish + `"`
	}
	return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + finish + "}]}\n\n"
}

// Valid Chat answers that differ in detail pass at the Chat and the Messages entrance.
func TestProviderAnswerShapes(t *testing.T) {
	const plain = `{"prompt_tokens":4,"completion_tokens":4,"total_tokens":8}`
	const beside = `{"prompt_tokens":1259,"completion_tokens":55,"total_tokens":1479,"completion_tokens_details":{"reasoning_tokens":165}}`
	json := func(message, reason, usage string) string {
		return `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":` + message + `,"finish_reason":"` + reason + `"}],"usage":` + usage + `}`
	}
	tail := func(usage string) string {
		return `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":` + usage + "}\n\ndata: [DONE]\n\n"
	}
	call := func(args string) string {
		return `{"role":"assistant","tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"first","arguments":"` + args + `"}}]}`
	}
	later := `{"tool_calls":[{"index":0,"id":"","type":"function","function":{"name":"","arguments":"\"Hangzhou\"}"}}]}`
	for _, c := range []struct {
		name, kind, wire string
		chat, messages   []string // what each entrance's answer holds
	}{
		{"reasoning beside completion", "application/json", json(`{"role":"assistant","content":"hi"}`, "stop", beside),
			[]string{`"completion_tokens":220`, `"total_tokens":1479`}, []string{`"input_tokens":1259`, `"output_tokens":220`}},
		{"no tool arguments", "application/json", json(call(""), "tool_calls", plain),
			[]string{`"arguments":"{}"`}, []string{`"input":{}`, `"tool_use"`}},
		{"stream reasoning beside completion", "text/event-stream", shapeChunk(`{"role":"assistant","content":"hi"}`, "null") + shapeChunk(`{}`, "stop") + tail(beside),
			[]string{`"completion_tokens":220`, "[DONE]"}, []string{`"output_tokens":220`, "message_stop"}},
		{"stream no tool arguments", "text/event-stream", shapeChunk(call(""), "null") + shapeChunk(`{}`, "tool_calls") + tail(plain),
			[]string{`"arguments":"{}"`, "[DONE]"}, []string{`"partial_json":"{}"`, "message_stop"}},
		{"stream blank id and name later", "text/event-stream", shapeChunk(call(`{\"city\":`), "null") + shapeChunk(later, "null") + shapeChunk(`{}`, "tool_calls") + tail(plain),
			[]string{"Hangzhou", "[DONE]"}, []string{`"partial_json":"{\"city\":\"Hangzhou\"}"`, "message_stop"}},
	} {
		stream := c.kind != "application/json"
		m := newMessagesFixture(t)
		m.replies["first"] = upstreamReply{200, c.kind, []byte(c.wire)}
		shapeHolds(t, c.name+" (messages)", m.post(messagesWith(t, "stream", stream, "tools", `[{"name":"first","input_schema":{"type":"object"}}]`)), c.messages)

		f := newFixture(t)
		f.route(func(string) *where { return f.chatWhere("first") })
		f.replies["first"] = upstreamReply{200, c.kind, []byte(c.wire)}
		body := `{"model":"custom-test/first","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"first","parameters":{"type":"object"}}}]`
		if stream {
			body += `,"stream":true,"stream_options":{"include_usage":true}`
		}
		shapeHolds(t, c.name+" (chat)", f.post(body+"}"), c.chat)
	}
}

func shapeHolds(t *testing.T, name string, r response, parts []string) {
	t.Helper()
	text := strings.ReplaceAll(strings.ReplaceAll(string(r.body), `": `, `":`), `, "`, `,"`)
	if r.status != 200 || strings.Contains(text, `"error"`) {
		t.Errorf("%s: %d %s", name, r.status, text)
		return
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%s: no %s in %s", name, part, text)
		}
	}
}

// Counts that do not add up, and arguments that are not an object, stay refused.
func TestProviderAnswerShapesStillRefused(t *testing.T) {
	for _, usage := range []string{`{"prompt_tokens":4,"completion_tokens":4,"total_tokens":9}`,
		`{"prompt_tokens":4,"completion_tokens":4,"total_tokens":9,"completion_tokens_details":{"reasoning_tokens":2}}`} {
		value, _ := Parse(`{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":` + usage + `}`)
		if _, err := NativeResponse(value, "m"); err == nil {
			t.Error("accepted", usage)
		}
	}
	value, _ := Parse(`{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"f","arguments":"[]"}}]},"finish_reason":"tool_calls"}]}`)
	if _, err := NativeResponse(value, "m"); err == nil {
		t.Error("accepted a list as arguments")
	}
}
