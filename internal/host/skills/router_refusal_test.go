package skills

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// An MCP error names the server's error code and detail (an expired handoff), masked and capped.
func TestRouterRequestPassesServerReason(t *testing.T) {
	swapRouter(t)
	bodies := map[string]string{
		"/expired": `{"code":"revision_conflict","detail":"handoff expired at 2026-12-17T01:02:03Z"}`,
		"/newer":   `{"code":"revision_conflict","detail":"revision: sent 3, stored 5"}`,
		"/secret":  `{"code":"invalid_request","detail":"token ghp_abcdefghijklmnopqrstuvwxyz123456\nnext line"}`,
		"/long":    `{"code":"invalid_request","detail":"` + strings.Repeat("x", 2000) + `"}`,
		"/odd":     `{"code":"Not A Code","detail":"anything"}`,
		"/plain":   `not json`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, bodies[r.URL.Path])
	}))
	defer srv.Close()
	routerBaseURL = srv.URL
	routerTokenFile = filepath.Join(t.TempDir(), "token")
	write(t, routerTokenFile, "router-token\n")
	for path, check := range map[string]func(string) bool{
		"/expired": func(m string) bool {
			return strings.HasSuffix(m, "(HTTP 409; revision_conflict: handoff expired at 2026-12-17T01:02:03Z)") // no revision helps here
		},
		"/newer": func(m string) bool {
			return strings.Contains(m, "sent 3, stored 5") && strings.Contains(m, "retry with the current revision")
		},
		"/secret": func(m string) bool {
			return !strings.Contains(m, "ghp_") && strings.Contains(m, "[REDACTED]") && !strings.Contains(m, "\n")
		},
		"/long":  func(m string) bool { return len(m) < maxServerReason+300 && strings.Contains(m, "…") },
		"/odd":   func(m string) bool { return !strings.Contains(m, "anything") && strings.Contains(m, "(HTTP 409)") },
		"/plain": func(m string) bool { return !strings.Contains(m, "not json") && strings.Contains(m, "(HTTP 409)") },
	} {
		_, err := routerRequest(path, map[string]any{"a": 1})
		if err == nil || host.HTTPCode(err) != http.StatusConflict || !check(err.Error()) {
			t.Errorf("%s: %v", path, err)
		}
	}
}
