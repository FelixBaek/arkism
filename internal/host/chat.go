package host

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/buildinfo"
)

// One OpenAI-compatible chat completions call asking for a JSON object, shared by the skill analysis
// (sync-skills, ARKISM_SKILL_LLM_*) and the capture AI reviewer (ARKISM_REVIEW_PROVIDER=openai-compatible).

// ChatPayload is the request for url (the full .../chat/completions address): temperature 0, a JSON object answer
// and no thinking, except on Anthropic's compatible endpoint, which refuses json_object and temperature (400) and
// has no enable_thinking (callers unfence its reply).
func ChatPayload(url, model, system, user string) Obj {
	payload := Obj{{Key: "model", Value: model}}
	if !strings.Contains(url, "api.anthropic.com") {
		payload = append(payload, KV{Key: "temperature", Value: 0}, KV{Key: "response_format", Value: Obj{{Key: "type", Value: "json_object"}}}, KV{Key: "enable_thinking", Value: false})
	}
	return append(payload, KV{Key: "messages", Value: []any{
		Obj{{Key: "role", Value: "system"}, {Key: "content", Value: system}},
		Obj{{Key: "role", Value: "user"}, {Key: "content", Value: user}}}})
}

// ResponsesJSONNote ends the input of a Responses request that asks for a json_object answer: the protocol
// refuses that format (400) unless an input message, not the instructions, names JSON.
const ResponsesJSONNote = "Answer in JSON."

// ResponsesPayload is the same request in the Responses protocol (POST .../responses): the system prompt as
// instructions, the user text as one input message, a JSON object answer, and store:false so the provider keeps
// nothing between calls. No temperature: reasoning models on this protocol refuse it.
func ResponsesPayload(model, system, user string) Obj {
	return Obj{{Key: "model", Value: model}, {Key: "instructions", Value: system},
		{Key: "input", Value: []any{Obj{{Key: "role", Value: "user"}, {Key: "content", Value: []any{
			Obj{{Key: "type", Value: "input_text"}, {Key: "text", Value: user}},
			Obj{{Key: "type", Value: "input_text"}, {Key: "text", Value: ResponsesJSONNote}}}}}}},
		{Key: "text", Value: Obj{{Key: "format", Value: Obj{{Key: "type", Value: "json_object"}}}}},
		{Key: "store", Value: false}}
}

// ResponsesText is the output text of a completed Responses answer; ok is false for any other status (an
// incomplete or failed answer, a refusal-only answer has no output_text) so callers fail closed.
func ResponsesText(res map[string]any) (text string, ok bool) {
	if res["status"] != "completed" {
		return "", false
	}
	output, _ := res["output"].([]any)
	var b strings.Builder
	for _, item := range output {
		m, _ := item.(map[string]any)
		if m["type"] != "message" {
			continue
		}
		parts, _ := m["content"].([]any)
		for _, p := range parts {
			part, _ := p.(map[string]any)
			if s, isText := part["text"].(string); isText && part["type"] == "output_text" {
				b.WriteString(s)
			}
		}
	}
	return b.String(), b.Len() > 0
}

// UserAgent is how Arkism names itself to a model provider: arkism/<release> ("dev" outside a release build).
// Some providers (OpenCode Go) ask clients for their own name instead of a library's default.
func UserAgent() string { return "arkism/" + buildinfo.Version }

// ModelSessionID is the conversation id sent as x-opencode-session: a hash of id, so the header is stable for one
// conversation and never carries the id itself. OpenCode Go refuses a chat request without one
// (MissingSessionID); other providers ignore it. An empty id gets a fresh random one.
func ModelSessionID(id string) string {
	if id == "" {
		b := make([]byte, 16)
		rand.Read(b)
		return hex.EncodeToString(b)
	}
	sum := sha256.Sum256([]byte("arkism-model-session\x00" + id))
	return hex.EncodeToString(sum[:16])
}

// PostJSONAuth sends payload as JSON with the Authorization header auth and decodes the object answer; non-2xx is
// an *HTTPError. The credential travels only in that header.
func PostJSONAuth(client *http.Client, url, auth string, payload any, timeout time.Duration) (map[string]any, error) {
	return PostJSONHeaders(client, url, http.Header{"Authorization": {auth}}, payload, timeout)
}

// PostJSONHeaders is PostJSONAuth with any request headers (Authorization among them).
func PostJSONHeaders(client *http.Client, url string, header http.Header, payload any, timeout time.Duration) (map[string]any, error) {
	body, err := Dumps(payload, DumpOpts{})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[http.CanonicalHeaderKey(k)] = v
	}
	req.Header.Set("Content-Type", "application/json")
	return DoJSON(client, req)
}

// ChatText is the first choice's message text of a chat completions answer; missing names the absent part
// ("choices" or "content") when there is none.
func ChatText(res map[string]any) (text, missing string) {
	choices, _ := res["choices"].([]any)
	if len(choices) == 0 {
		return "", "choices"
	}
	first, _ := choices[0].(map[string]any)
	message, _ := first["message"].(map[string]any)
	text, ok := message["content"].(string)
	if !ok {
		return "", "content"
	}
	return text, ""
}
