package host

import (
	"context"
	"net/http"
	"strings"
	"time"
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

// PostJSONAuth sends payload as JSON with the Authorization header auth and decodes the object answer; non-2xx is
// an *HTTPError. The credential travels only in that header.
func PostJSONAuth(client *http.Client, url, auth string, payload any, timeout time.Duration) (map[string]any, error) {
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
	req.Header.Set("Authorization", auth)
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
