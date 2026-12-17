package skills

// Remote MCP: `arkism skill-router --http ADDR` serves the same tools over MCP Streamable HTTP
// (POST /mcp with one JSON-RPC message or a batch, answered as application/json), so an agent on
// another machine connects with a URL and a bearer token instead of running a local client.
//
//   - The caller must send Authorization: Bearer <token>, where the token is the content of
//     ARKISM_MCP_HTTP_TOKEN_FILE (compared in constant time). Without that file the server refuses
//     to start. The server's own credential (ARKISM_TOKEN_FILE) never leaves this process.
//   - With ARKISM_MCP_OAUTH=on and ARKISM_PUBLIC_URL, cloud assistants may sign in with OAuth
//     instead (router_oauth.go); the static token keeps working unchanged.
//   - X-Arkism-Project and X-Arkism-Agent pick the project and agent of one request (letters, digits,
//     '.', '_', ':', '-', at most 128); the workspace and user stay this server's own.
//   - initialize issues an Mcp-Session-Id; a later request must carry a live one. DELETE ends it.
//   - A browser Origin other than a loopback one is refused (DNS rebinding).
//   - The tools keep process-wide state, so requests are handled one at a time.

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

const (
	mcpHTTPBodyMax  = 4 << 20
	mcpSessionIdle  = 24 * time.Hour
	mcpSessionLimit = 1024
)

var mcpNamespace = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type mcpHTTP struct {
	token    [32]byte  // sha256 of the bearer token
	oauth    *mcpOAuth // nil unless ARKISM_MCP_OAUTH=on (router_oauth.go)
	mu       sync.Mutex
	sessions map[string]time.Time
	now      func() time.Time
}

// newMCPHTTP reads the bearer token file; an empty or unreadable one is an error.
func newMCPHTTP(tokenFile string) (*mcpHTTP, error) {
	if tokenFile == "" {
		return nil, errors.New("ARKISM_MCP_HTTP_TOKEN_FILE is required: the remote MCP never runs without a token")
	}
	tok, err := readToken(tokenFile)
	if err != nil || len(tok) < 16 {
		return nil, errors.New("the remote MCP token file is missing, unreadable or shorter than 16 characters")
	}
	return &mcpHTTP{token: sha256.Sum256([]byte(tok)), sessions: map[string]time.Time{}, now: time.Now}, nil
}

func (s *mcpHTTP) authorized(r *http.Request) bool {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(strings.TrimSpace(bearer)))
	return ok && subtle.ConstantTimeCompare(sum[:], s.token[:]) == 1
}

// caller decides who sends the request: the static token (grant nil), an OAuth grant, or no one.
// It answers the refusal itself and returns false then.
func (s *mcpHTTP) caller(w http.ResponseWriter, r *http.Request) (*oauthGrant, bool) {
	if s.authorized(r) {
		return nil, true
	}
	challenge := `Bearer realm="arkism-mcp"`
	if s.oauth != nil {
		challenge = s.oauth.challenge()
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && strings.TrimSpace(bearer) != "" {
			g, err := s.oauth.grant(r.Context(), strings.TrimSpace(bearer))
			if err == nil {
				return g, true
			}
			if !errors.Is(err, errOAuthToken) {
				mcpFail(w, http.StatusServiceUnavailable, -32000, err.Error())
				return nil, false
			}
			challenge += `, error="invalid_token"`
		}
	}
	w.Header().Set("WWW-Authenticate", challenge)
	mcpFail(w, http.StatusUnauthorized, -32001, "a valid bearer token is required")
	return nil, false
}

// originAllowed refuses a browser page on another host: only loopback origins may call.
func originAllowed(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func mcpFail(w http.ResponseWriter, status int, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, host.MustDumps(host.Obj{{Key: "jsonrpc", Value: "2.0"}, {Key: "id", Value: nil},
		{Key: "error", Value: host.Obj{{Key: "code", Value: code}, {Key: "message", Value: msg}}}}, host.DumpOpts{Compact: true, NoASCII: true}))
}

// session checks the request's session id, or issues one for initialize. It returns the id to send
// back and false when the request must be refused.
func (s *mcpHTTP) session(r *http.Request, initialize bool) (string, bool) {
	now := s.now()
	for id, seen := range s.sessions {
		if now.Sub(seen) > mcpSessionIdle {
			delete(s.sessions, id)
		}
	}
	if initialize {
		if len(s.sessions) >= mcpSessionLimit {
			return "", false
		}
		id := randHex(16)
		s.sessions[id] = now
		return id, true
	}
	id := r.Header.Get("Mcp-Session-Id")
	if _, live := s.sessions[id]; !live {
		return "", false
	}
	s.sessions[id] = now
	return id, true
}

// withNamespace runs fn with the request's project and agent in the environment the tools read.
func withNamespace(r *http.Request, fn func()) error {
	type override struct{ header, env string }
	var restore []func()
	defer func() {
		for _, f := range restore {
			f()
		}
	}()
	for _, o := range []override{{"X-Arkism-Project", "ARKISM_PROJECT"}, {"X-Arkism-Agent", "ARKISM_AGENT"}} {
		v := r.Header.Get(o.header)
		if v == "" {
			continue
		}
		if !mcpNamespace.MatchString(v) {
			return fmt.Errorf("%s must be 1-128 letters, digits or . _ : -", o.header)
		}
		prev, had := os.LookupEnv(o.env)
		_ = os.Setenv(o.env, v)
		restore = append(restore, func() {
			if had {
				_ = os.Setenv(o.env, prev)
			} else {
				_ = os.Unsetenv(o.env)
			}
		})
	}
	fn()
	return nil
}

func (s *mcpHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.oauth != nil && s.oauth.serve(w, r) {
		return
	}
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	if !originAllowed(r) {
		mcpFail(w, http.StatusForbidden, -32000, "origin not allowed")
		return
	}
	grant, ok := s.caller(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodDelete:
		delete(s.sessions, r.Header.Get("Mcp-Session-Id"))
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		mcpFail(w, http.StatusMethodNotAllowed, -32000, "this server answers POST; it opens no event stream")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpHTTPBodyMax+1))
	if err != nil || len(body) > mcpHTTPBodyMax {
		mcpFail(w, http.StatusRequestEntityTooLarge, -32600, "the request body is unreadable or larger than 4 MiB")
		return
	}
	line := strings.TrimSpace(string(body))
	initialize := strings.Contains(line, `"initialize"`) && !strings.HasPrefix(line, "[")
	if initialize {
		if v, err := loadsStrict(line); err != nil || getOr(asMap(v), "method", "") != "initialize" {
			initialize = false
		}
	}
	id, ok := s.session(r, initialize)
	if !ok {
		mcpFail(w, http.StatusNotFound, -32001, "unknown or expired Mcp-Session-Id: send initialize again")
		return
	}
	var out strings.Builder
	run := withNamespace
	if grant != nil {
		run = func(r *http.Request, fn func()) error { return withGrant(grant, r, fn) }
	}
	if err := run(r, func() { handleRouterMessage(&out, line, nil) }); err != nil {
		mcpFail(w, http.StatusBadRequest, -32602, err.Error())
		return
	}
	w.Header().Set("Mcp-Session-Id", id)
	answer := strings.TrimSpace(out.String())
	if answer == "" { // notifications and responses alone are accepted without a body
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, answer)
}

// serveRouterHTTP listens on addr until the server fails.
func serveRouterHTTP(addr string, stderr io.Writer) int {
	srv, err := newMCPHTTP(os.Getenv("ARKISM_MCP_HTTP_TOKEN_FILE"))
	if err == nil {
		srv.oauth, err = newMCPOAuth(os.Getenv("ARKISM_MCP_OAUTH"), os.Getenv("ARKISM_PUBLIC_URL"), routerBaseURL)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	hs := &http.Server{Addr: addr, Handler: srv, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: 10 * time.Minute}
	fmt.Fprintf(stderr, "arkism remote MCP listening on http://%s/mcp\n", addr)
	if err := hs.ListenAndServe(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
