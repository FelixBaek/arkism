package memory

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The server model's calls name Arkism and carry a conversation id, which OpenCode Go requires
// (MissingSessionID without it). A fixed 28xxx loopback port stands in for the provider.
func TestLLMChatSendsAgentAndSessionHeaders(t *testing.T) {
	var seen []http.Header
	missing := false
	ln, err := net.Listen("tcp", "127.0.0.1:28493")
	if err != nil {
		t.Skip("test port busy:", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/go/v1/responses" || body["model"] != "gpt-6-luna" || body["store"] != false {
			t.Errorf("request %s %v", r.URL.Path, body)
		}
		if missing || r.Header.Get("X-Opencode-Session") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": {"type": "MissingSessionID"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{
			map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}})
	}))
	server.Listener.Close()
	server.Listener = ln
	server.Start()
	defer server.Close()
	cfg, err := ApplyLLMPreset(LLMConfig{APIKey: "k", Model: "gpt-6-luna", Protocol: llmProtocolResponses}, "", server.URL+"/go/v1", "")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context) {
		t.Helper()
		if reply, err := cfg.chat(ctx, chatRequest{provider: "skill_llm", user: "hi", maxTokens: 9}); err != nil || reply.text != "ok" {
			t.Fatal(reply, err)
		}
	}
	job := WithLLMSession(testCtx, "wiki-job\x00job-7")
	ask(job)
	ask(job)
	ask(WithLLMSession(testCtx, "wiki-job\x00job-8"))
	ask(testCtx)
	reflect := withNewLLMSession(testCtx)
	ask(reflect)
	ask(withNewLLMSession(reflect)) // an inner call keeps the outer conversation
	hex := regexp.MustCompile(`^[0-9a-f]{32}$`)
	ids := make([]string, len(seen))
	for i, h := range seen {
		ids[i] = h.Get("X-Opencode-Session")
		if !hex.MatchString(ids[i]) || strings.Contains(ids[i], "job") {
			t.Fatal("session id", ids[i])
		}
		if ua := h.Get("User-Agent"); !strings.HasPrefix(ua, "arkism/") {
			t.Fatal("user agent", ua)
		}
		if h.Get("Authorization") != "Bearer k" {
			t.Fatal("auth", h.Get("Authorization"))
		}
	}
	if ids[0] != ids[1] || ids[0] == ids[2] || ids[3] == ids[0] || ids[4] != ids[5] || ids[4] == ids[3] {
		t.Fatal("one id per conversation", ids)
	}
	// A provider that still refuses fails closed: no text, an error the caller can classify.
	missing = true
	if _, err := cfg.chat(job, chatRequest{provider: "skill_llm", user: "hi", maxTokens: 9}); err == nil {
		t.Fatal("refused call answered", err)
	}
}
