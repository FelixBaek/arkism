package capture

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The AI reviewer's model (tier 3) runs on an agent CLI (claude, codex, gemini, agy) by default. With
// ARKISM_REVIEW_PROVIDER=openai-compatible it asks an OpenAI-compatible endpoint instead, so a cheap model such as
// qwen3.8-flash can review: ARKISM_REVIEW_BASE_URL (https, or http on loopback), ARKISM_REVIEW_MODEL,
// ARKISM_REVIEW_PROTOCOL ("" or "chat" for chat completions, "responses" for the Responses protocol), and the key
// from ARKISM_REVIEW_API_KEY, ARKISM_REVIEW_API_KEY_FILE or a key stored in 설정 › 에이전트 for that base URL.
// The key travels only in the request header, never in logs or errors. When that model fails,
// ARKISM_REVIEW_FALLBACK_MODEL (default sonnet, empty for none) answers through the claude CLI.
//
// The same endpoint runs memory extraction when ARKISM_CAPTURE_MODEL names a model with the openai-compatible:
// prefix (for example openai-compatible:gpt-6-luna), so a server with no agent CLI can drain the PC's hook jobs.
// There ARKISM_REVIEW_FALLBACK_MODEL answers too, but only when it is set (apiFallback).
// Every setting except the key itself may also sit in the client settings file (host.ClientSetting).

const (
	reviewProviderAPI = "openai-compatible"
	// reviewAPIPrefix marks the API model in llm's dispatch; it never reaches a CLI.
	reviewAPIPrefix  = "openai-compatible:"
	reviewAPITimeout = 300 * time.Second
	reviewResponses  = "responses"
)

// reviewProvider is ARKISM_REVIEW_PROVIDER: "" (or "cli") for the agent CLI, openai-compatible for the endpoint.
func reviewProvider() string {
	return strings.ToLower(strings.TrimSpace(host.ClientSetting("ARKISM_REVIEW_PROVIDER", "")))
}

// reviewProtocol is ARKISM_REVIEW_PROTOCOL: "responses", or "" for chat completions ("chat" says the same).
func reviewProtocol() (string, bool) {
	switch p := strings.ToLower(strings.TrimSpace(host.ClientSetting("ARKISM_REVIEW_PROTOCOL", ""))); p {
	case "", "chat", "chat-completions":
		return "", true
	case reviewResponses:
		return p, true
	}
	return "", false
}

// apiModel reports whether model runs on the endpoint rather than a CLI.
func apiModel(model string) bool { return strings.HasPrefix(model, reviewAPIPrefix) }

// reviewCall picks the model and fallback a review batch runs with: the CLI model as before, or the API model
// with the CLI fallback.
func reviewCall() (model, fallback string) {
	if reviewProvider() != reviewProviderAPI {
		return reviewModel, reviewFallbackFor(reviewModel)
	}
	return reviewAPIPrefix + cmp.Or(strings.TrimSpace(host.ClientSetting("ARKISM_REVIEW_MODEL", "")), "qwen3.8-flash"), host.ClientSetting("ARKISM_REVIEW_FALLBACK_MODEL", "sonnet")
}

// apiFallback is the claude CLI model that answers when the endpoint's model cannot extract or reflect: only one the
// operator named in ARKISM_REVIEW_FALLBACK_MODEL. Unset is none here, so no server starts to spend a subscription by itself.
func apiFallback(model string) string {
	if !apiModel(model) {
		return ""
	}
	return strings.TrimSpace(host.ClientSetting("ARKISM_REVIEW_FALLBACK_MODEL", ""))
}

// reviewAPIKey is the endpoint's key: the environment first, then a key file, then a stored key whose address is
// the base URL. "" when none.
func reviewAPIKey(base string) string {
	if k := strings.TrimSpace(os.Getenv("ARKISM_REVIEW_API_KEY")); k != "" {
		return k
	}
	if f := host.ClientSetting("ARKISM_REVIEW_API_KEY_FILE", ""); f != "" {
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

// reviewEndpoint is base's chat completions address (or its responses address for that protocol): https, or plain
// http only on this machine, so the key never travels in the clear.
func reviewEndpoint(base, protocol string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" || u.User != nil {
		return "", false
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return "", false
	}
	path := "/chat/completions"
	if protocol == reviewResponses {
		path = "/responses"
	}
	return strings.TrimRight(u.String(), "/") + path, true
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// apiConfigured reports whether the endpoint can be asked at all: a valid address and protocol and a key.
func apiConfigured() bool {
	protocol, ok := reviewProtocol()
	base := host.ClientSetting("ARKISM_REVIEW_BASE_URL", "")
	if _, valid := reviewEndpoint(base, protocol); !ok || !valid {
		return false
	}
	return reviewAPIKey(base) != ""
}

// modelSession is the conversation the next endpoint calls belong to (a captured session's id); the
// x-opencode-session header is its hash. Calls outside one share this process's random id.
var modelSession struct {
	sync.Mutex
	id string
}

var processModelSession = host.ModelSessionID("")

// useModelSession makes the endpoint calls until the returned restore belong to conversation id ("" keeps the
// process's own id).
func useModelSession(id string) (restore func()) {
	modelSession.Lock()
	prev := modelSession.id
	modelSession.id = id
	modelSession.Unlock()
	return func() {
		modelSession.Lock()
		modelSession.id = prev
		modelSession.Unlock()
	}
}

func currentModelSession() string {
	modelSession.Lock()
	defer modelSession.Unlock()
	if modelSession.id == "" {
		return processModelSession
	}
	return host.ModelSessionID("capture\x00" + modelSession.id)
}

// apiJSON asks the OpenAI-compatible endpoint for one JSON object that follows schema, stated in the prompt since
// the endpoint may have no schema switch, and checks the answer against schema before anyone uses it: an answer
// that is not JSON, breaks the schema or was refused fails closed. Failures are fixed codes: no reply text,
// address or key reaches a log.
func apiJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	protocol, ok := reviewProtocol()
	if !ok {
		return nil, errReviewAPI("bad_protocol")
	}
	base := host.ClientSetting("ARKISM_REVIEW_BASE_URL", "")
	endpoint, ok := reviewEndpoint(base, protocol)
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
	name := strings.TrimPrefix(model, reviewAPIPrefix)
	var payload host.Obj
	if protocol == reviewResponses {
		payload = host.ResponsesPayload(name, prompt, user)
	} else {
		payload = host.ChatPayload(endpoint, name, prompt, user)
	}
	// OpenCode Go refuses a request without a conversation id and asks for the client's own name; others ignore both.
	header := http.Header{"Authorization": {"Bearer " + key}, "User-Agent": {host.UserAgent()}, "X-Opencode-Session": {currentModelSession()}}
	res, err := host.PostJSONHeaders(reviewAPIClient, endpoint, header, payload, timeout)
	if err != nil {
		if code := host.HTTPCode(err); code != 0 {
			return nil, errReviewAPI(fmt.Sprintf("http_%d", code))
		}
		var dial *net.OpError
		if errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &dial) && dial.Op == "dial") {
			return nil, errTimeoutExpired // it took the request and gave no answer in time
		}
		return nil, errReviewAPI("unreachable")
	}
	var text string
	if protocol == reviewResponses {
		text, _ = host.ResponsesText(res)
	} else {
		text, _ = host.ChatText(res)
	}
	out, err := answerObject(text)
	if err != nil || !answerFits(out, schema) {
		return nil, errReviewAPI("no_json")
	}
	return out, nil
}

// answerFits checks an answer that nothing else checked against schema. The review keeps its own check (as before:
// semantic notes are optional there); every other schema is checked whole.
func answerFits(out map[string]any, schema string) bool {
	if schema == reviewSchema {
		return validReviewAnswer(out)
	}
	return schemaAnswer(out, schema)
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
