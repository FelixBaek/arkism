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
//   - Each session has its own loaded skills, version pins and canary arm, kept apart per caller and
//     space, as every stdio router has its own.
//   - The tools keep process-wide state, so they run one at a time. A request body is read before its
//     turn, ping needs none, and waiting for a workflow gives the turn away between looks.

import (
	"context"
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
	mcpSkillsLimit  = 32 // callers and spaces one session keeps skill state for
)

var mcpNamespace = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type mcpHTTP struct {
	token    [32]byte   // sha256 of the bearer token
	oauth    *mcpOAuth  // nil unless ARKISM_MCP_OAUTH=on (router_oauth.go)
	mu       sync.Mutex // guards sessions and when each was last used
	sessions map[string]*mcpSession
	tools    sync.Mutex // held while a tool runs; guards every session's skill state
	now      func() time.Time
}

// mcpSession is one Mcp-Session-Id: when it was last used, and its skill state by caller and space.
type mcpSession struct {
	seen   time.Time
	skills map[string]*skillSession
}

// skillsFor is the skill state of the caller and space of the request being served.
func (s *mcpSession) skillsFor(grant *oauthGrant) *skillSession {
	key := host.MustDumps(host.Scope(), host.DumpOpts{SortKeys: true})
	if grant != nil {
		key += grant.ID
	}
	state, ok := s.skills[key]
	if !ok {
		if len(s.skills) >= mcpSkillsLimit {
			clear(s.skills)
		}
		state = newSkillSession()
		s.skills[key] = state
	}
	return state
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
	return &mcpHTTP{token: sha256.Sum256([]byte(tok)), sessions: map[string]*mcpSession{}, now: time.Now}, nil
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

// session is the live session the request names, or a new one for initialize; nil when the request
// must be refused. A full table drops the session unused for longest, whose client then gets the
// answer for an ended session and starts again.
func (s *mcpHTTP) session(r *http.Request, initialize bool) (string, *mcpSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	oldest := ""
	for id, ses := range s.sessions {
		if now.Sub(ses.seen) > mcpSessionIdle {
			delete(s.sessions, id)
		} else if oldest == "" || ses.seen.Before(s.sessions[oldest].seen) {
			oldest = id
		}
	}
	id := r.Header.Get("Mcp-Session-Id")
	if initialize {
		if len(s.sessions) >= mcpSessionLimit {
			delete(s.sessions, oldest)
		}
		id = randHex(16)
		s.sessions[id] = &mcpSession{skills: map[string]*skillSession{}}
	}
	ses := s.sessions[id]
	if ses != nil {
		ses.seen = now
	}
	return id, ses
}

// turn handles one message with the session's skill state, after the tools of other requests.
func (s *mcpHTTP) turn(ses *mcpSession, grant *oauthGrant, line string, run func(func()) error) (string, error) {
	s.tools.Lock()
	defer s.tools.Unlock()
	var out strings.Builder
	err := run(func() {
		ses.skillsFor(grant).serve(func() { handleRouterMessage(&out, line, nil) })
	})
	return strings.TrimSpace(out.String()), err
}

// mcpWaitPoll is how often a waiting call looks at its run.
var mcpWaitPoll = 2 * time.Second

// wait handles one message. A call that waits for a workflow run looks at it again and again instead of
// holding its turn, so other clients are answered meanwhile.
func (s *mcpHTTP) wait(ctx context.Context, line string, turn func(line string) (string, error)) (string, error) {
	first, id, wait := waitingCall(line)
	if wait <= 0 {
		return turn(line)
	}
	end := time.Now().Add(wait)
	answer, err := turn(first)
	for err == nil {
		look, open := lookAgain(answer, id)
		left := time.Until(end)
		if !open || left <= 0 {
			break
		}
		select {
		case <-ctx.Done():
			return answer, nil
		case <-time.After(min(mcpWaitPoll, left)):
		}
		next, lookErr := turn(look)
		if lookErr != nil || field(asMap(answerResult(next)), "structuredContent") == nil {
			break // the last answer still names the run
		}
		answer = next
	}
	return answer, err
}

// waitingCall is line without its wait, its request id and the wait it asked for; 0 for any other message.
func waitingCall(line string) (string, any, time.Duration) {
	v, err := loadsStrict(line)
	m, ok := v.(map[string]any)
	if err != nil || !ok || m["method"] != "tools/call" || m["id"] == nil {
		return line, nil, 0
	}
	params, _ := m["params"].(map[string]any)
	args, _ := params["arguments"].(map[string]any)
	name := params["name"]
	if args == nil || name != "run_workflow" && name != "wait_workflow" && name != "decide_workflow" {
		return line, nil, 0
	}
	wait, err := workflowWait(args)
	if err != nil {
		return line, nil, 0 // the tool refuses it
	}
	args["wait_seconds"] = 0
	return host.MustDumps(m, host.DumpOpts{Compact: true, NoASCII: true}), m["id"], wait
}

func answerResult(answer string) any {
	v, _ := loadsStrict(answer)
	return asMap(v)["result"]
}

// lookAgain is the next wait_workflow call for an answer whose run goes on; false when it ended or a person must act.
func lookAgain(answer string, id any) (string, bool) {
	run := asMap(field(asMap(answerResult(answer)), "structuredContent"))
	if run["terminal"] != false || run["requires_decision"] == true || truthy(run["waiting"]) || !truthy(run["run_id"]) {
		return "", false
	}
	return host.MustDumps(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": "wait_workflow",
		"arguments": map[string]any{"run_id": run["run_id"], "run_kind": run["run_kind"], "wait_seconds": 0}}}, host.DumpOpts{Compact: true, NoASCII: true}), true
}

// namespaceHeaders name the environment the tools read their project and agent from.
var namespaceHeaders = []struct{ header, env string }{{"X-Arkism-Project", "ARKISM_PROJECT"}, {"X-Arkism-Agent", "ARKISM_AGENT"}}

func namespaceError(r *http.Request) error {
	for _, o := range namespaceHeaders {
		if v := r.Header.Get(o.header); v != "" && !mcpNamespace.MatchString(v) {
			return fmt.Errorf("%s must be 1-128 letters, digits or . _ : -", o.header)
		}
	}
	return nil
}

// withNamespace runs fn with the request's project and agent in the environment the tools read.
func withNamespace(r *http.Request, fn func()) error {
	if err := namespaceError(r); err != nil {
		return err
	}
	vars := map[string]string{}
	for _, o := range namespaceHeaders {
		if v := r.Header.Get(o.header); v != "" {
			vars[o.env] = v
		}
	}
	defer setEnv(vars)()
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
	switch r.Method {
	case http.MethodDelete:
		s.mu.Lock()
		delete(s.sessions, r.Header.Get("Mcp-Session-Id"))
		s.mu.Unlock()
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
	method := ""
	if !strings.HasPrefix(line, "[") {
		if v, err := loadsStrict(line); err == nil {
			method = str(asMap(v)["method"])
		}
	}
	id, session := s.session(r, method == "initialize")
	if session == nil {
		mcpFail(w, http.StatusNotFound, -32001, "unknown or expired Mcp-Session-Id: send initialize again")
		return
	}
	var answer string
	switch {
	case method == "ping" && grant == nil && namespaceError(r) == nil:
		var out strings.Builder
		handleRouterMessage(&out, line, nil) // reads no tool state
		answer = strings.TrimSpace(out.String())
	case grant != nil: // workflow tools are never offered to a grant
		answer, err = s.turn(session, grant, line, func(fn func()) error { return withGrant(grant, r, fn) })
	default:
		answer, err = s.wait(r.Context(), line, func(line string) (string, error) {
			return s.turn(session, nil, line, func(fn func()) error { return withNamespace(r, fn) })
		})
	}
	if err != nil {
		mcpFail(w, http.StatusBadRequest, -32602, err.Error())
		return
	}
	w.Header().Set("Mcp-Session-Id", id)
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
