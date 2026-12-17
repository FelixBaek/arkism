package capture

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The AI reviewer's model (tier 3) runs on an agent CLI (claude, codex, gemini) by default. With
// ARKISM_REVIEW_PROVIDER=openai-compatible it asks an OpenAI-compatible chat completions endpoint instead, so a
// cheap model such as qwen3.8-flash can review: ARKISM_REVIEW_BASE_URL (https, or http on loopback),
// ARKISM_REVIEW_MODEL, and the key from ARKISM_REVIEW_API_KEY, ARKISM_REVIEW_API_KEY_FILE or a key stored in
// 설정 › 에이전트 for that base URL. The key travels only in the request header, never in logs or errors.
// When that model fails, ARKISM_REVIEW_FALLBACK_MODEL (default sonnet) answers through the claude CLI.

const (
	reviewProviderAPI = "openai-compatible"
	// reviewAPIPrefix marks the API model in llm's dispatch; it never reaches a CLI or the server.
	reviewAPIPrefix  = "openai-compatible:"
	reviewAPITimeout = 300 * time.Second
)

// reviewProvider is ARKISM_REVIEW_PROVIDER: "" (or "cli") for the agent CLI, openai-compatible for the endpoint.
func reviewProvider() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("ARKISM_REVIEW_PROVIDER")))
}

// reviewCall picks the model and fallback a review batch runs with: the CLI model as before, or the API model
// with the CLI fallback.
func reviewCall() (model, fallback string) {
	if reviewProvider() != reviewProviderAPI {
		return reviewModel, reviewFallbackFor(reviewModel)
	}
	return reviewAPIPrefix + cmp.Or(strings.TrimSpace(os.Getenv("ARKISM_REVIEW_MODEL")), "qwen3.8-flash"), host.Env("ARKISM_REVIEW_FALLBACK_MODEL", "sonnet")
}

// reviewAPIKey is the endpoint's key: the environment first, then a key file, then a stored key whose address is
// the base URL. "" when none.
func reviewAPIKey(base string) string {
	if k := strings.TrimSpace(os.Getenv("ARKISM_REVIEW_API_KEY")); k != "" {
		return k
	}
	if f := os.Getenv("ARKISM_REVIEW_API_KEY_FILE"); f != "" {
		if raw, err := os.ReadFile(f); err == nil {
			return strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
		}
	}
	keys, err := host.LoadKeys()
	if err != nil {
		return ""
	}
	for _, k := range keys {
		addr, _ := k["base_url"].(string)
		key, _ := k["key"].(string)
		if key != "" && addr != "" && strings.TrimRight(addr, "/") == strings.TrimRight(base, "/") {
			return key
		}
	}
	return ""
}

// errReviewAPI is a failed endpoint call, said as a fixed code so no reply text, address or key reaches a log.
func errReviewAPI(code string) error { return runtimeErr("review_api_" + code) }

// reviewAPIClient follows no redirect, so the key is never replayed to another address; tests replace it.
var reviewAPIClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// reviewEndpoint is base's chat completions address: https, or plain http only on this machine, so the key never
// travels in the clear.
func reviewEndpoint(base string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" || u.User != nil {
		return "", false
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return "", false
	}
	return strings.TrimRight(u.String(), "/") + "/chat/completions", true
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// apiJSON asks the OpenAI-compatible endpoint (the shared host chat client) for one JSON object that follows
// schema, stated in the prompt since the endpoint may have no schema switch, and checks the answer's shape before
// anyone uses it. Failures are fixed codes: no reply text, address or key reaches a log.
func apiJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	base := os.Getenv("ARKISM_REVIEW_BASE_URL")
	endpoint, ok := reviewEndpoint(base)
	if !ok {
		return nil, errReviewAPI("bad_base_url")
	}
	key := reviewAPIKey(base)
	if key == "" {
		return nil, errReviewAPI("not_configured")
	}
	timeout := reviewAPITimeout
	if deadline, has := ctx.Deadline(); has {
		timeout = min(timeout, time.Until(deadline))
	}
	prompt := system + "\n\nAnswer with exactly one JSON object that follows this JSON schema, and nothing else:\n" + schema
	res, err := host.PostJSONAuth(reviewAPIClient, endpoint, "Bearer "+key, host.ChatPayload(endpoint, strings.TrimPrefix(model, reviewAPIPrefix), prompt, user), timeout)
	if err != nil {
		if code := host.HTTPCode(err); code != 0 {
			return nil, errReviewAPI(fmt.Sprintf("http_%d", code))
		}
		return nil, errReviewAPI("unreachable")
	}
	text, _ := host.ChatText(res)
	out, err := answerObject(text)
	if err != nil || !validReviewAnswer(out) {
		return nil, errReviewAPI("no_json")
	}
	return out, nil
}

var reviewEnums = map[string][]string{"risk": {"high", "medium", "low"}, "relation": {"", "duplicate", "contradiction", "newer_version"},
	"verdict": {"keep", "fix", "merge", "discard"}}

// validReviewAnswer checks what the claude CLI's schema switch checks for reviewSchema: a decisions list of
// objects whose id and text fields are strings and whose enums hold known values. Anything else is not an answer.
func validReviewAnswer(out map[string]any) bool {
	list, ok := out["decisions"].([]any)
	if !ok {
		return false
	}
	for _, v := range list {
		d, ok := v.(map[string]any)
		if !ok || !reviewStrings(d) {
			return false
		}
		for field, allowed := range reviewEnums {
			if !slices.Contains(allowed, d[field].(string)) {
				return false
			}
		}
		if _, ok := d["risk_reasons"].([]any); !ok {
			return false
		}
	}
	return true
}

func reviewStrings(d map[string]any) bool {
	for _, k := range []string{"id", "risk", "dup_hint", "relation", "verdict", "verdict_text", "verdict_reason"} {
		if _, ok := d[k].(string); !ok {
			return false
		}
	}
	return true
}
