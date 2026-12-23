package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Default local addresses of the API and the model gateway; ARKISM_URL, ARKISM_GATEWAY_LISTEN and --listen/--url override them.
const (
	DefaultListen        = "127.0.0.1:8091"
	DefaultURL           = "http://" + DefaultListen
	DefaultGatewayListen = "127.0.0.1:8099"
)

// Settings shared by every tool that talks to the Arkism API.
var (
	Home      = homeDir()
	BaseURL   = strings.TrimRight(ClientSetting("ARKISM_URL", installed(DefaultURL, "http://127.0.0.1:1")), "/")
	TokenFile = ClientSetting("ARKISM_TOKEN_FILE", installed("/srv/arkism/config/owner.token", "no-owner-token-in-tests"))
	// CaptureState is the capture client's state dir (spool, metrics).
	CaptureState = Env("ARKISM_CAPTURE_STATE", filepath.Join(Home, ".local/state/arkism-capture"))
	// ClaudeBin is the Claude Code CLI the capture client runs for extraction.
	ClaudeBin = claudeBin(Env("ARKISM_CAPTURE_CLAUDE", "claude"))
	// AgentsState holds agents.json, provider keys and runner tokens (was arkism_crew.STATE).
	AgentsState = Env("ARKISM_AGENTS_STATE", filepath.Join(Home, ".config/arkism"))
	SkillsRoot  = Env("ARKISM_SKILLS_ROOT", filepath.Join(Home, "skills"))
	McpRoot     = Env("ARKISM_MCP_ROOT", filepath.Join(Home, "mcp"))
	PluginsRoot = Env("ARKISM_PLUGINS_ROOT", filepath.Join(Home, "plugins"))
	DataDir     = Env("ARKISM_DATA_DIR", filepath.Join(Home, ".local/share/arkism"))
	// Client and Session label this process's requests (X-Arkism-Client, X-Arkism-Session) so the server's
	// recall receipts say which coding agent and session got the memories. A hook sets them; empty sends none.
	Client, Session string
)

// installed is a default that names this computer's own Arkism. Under `go test` it is inTests, a place
// where nothing answers: a test that sets no server of its own must fail, not read or write the live
// one of the computer it runs on. A value set in the environment still wins.
func installed(def, inTests string) string {
	if testing.Testing() {
		return inTests
	}
	return def
}

// claudeBin turns a Windows npm shim (claude.cmd / claude.ps1) into the claude.exe behind it.
// Going through cmd.exe re-parses the arguments and breaks the JSON schema and the empty
// --tools value the extractor passes, so the CLI answers without structured output.
func claudeBin(name string) string {
	if runtime.GOOS != "windows" {
		return name
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return name
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".cmd" && ext != ".bat" && ext != ".ps1" {
		return path
	}
	for _, exe := range []string{
		filepath.Join(filepath.Dir(path), "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
		filepath.Join(Home, ".local", "bin", "claude.exe"),
	} {
		if info, err := os.Stat(exe); err == nil && !info.IsDir() {
			return exe
		}
	}
	return path
}

func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// DefaultClientConfig is the optional client settings file of a server install. A Docker
// install whose API is published on another address writes ARKISM_URL there once, so
// the arkism tool run over SSH (hooks, the skill router) finds the API without a wrapper.
const DefaultClientConfig = "/srv/arkism/config/client.env"

// clientConfigKeys are the settings the client file may hold; every other line is ignored. Besides the API
// address and token file, it may say which model the server-side capture runs (the PC hook drain, started over SSH
// without a shell profile): the extraction model and the reviewer's API provider. Keys themselves stay out of it
// (the file may be 0644); ARKISM_REVIEW_API_KEY_FILE names a 0600 file instead.
var clientConfigKeys = map[string]bool{"ARKISM_URL": true, "ARKISM_TOKEN_FILE": true,
	"ARKISM_CAPTURE_MODEL": true, "ARKISM_REFLECT_MODEL": true, "ARKISM_REVIEW_PROVIDER": true, "ARKISM_REVIEW_PROTOCOL": true, "ARKISM_REVIEW_BASE_URL": true,
	"ARKISM_REVIEW_MODEL": true, "ARKISM_REVIEW_API_KEY_FILE": true, "ARKISM_REVIEW_FALLBACK_MODEL": true}

// ClientSetting is name from the environment when set (an empty value counts as set,
// like Env), else from the client settings file (ARKISM_CONFIG, default
// DefaultClientConfig; a missing or unreadable file is no file), else def.
func ClientSetting(name, def string) string {
	if v, ok := LookupClientSetting(name); ok {
		return v
	}
	return def
}

// LookupClientSetting is ClientSetting that also says whether name is set at all.
func LookupClientSetting(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	v, ok := readClientConfig(Env("ARKISM_CONFIG", installed(DefaultClientConfig, "")))[name]
	return v, ok
}

// readClientConfig reads KEY=VALUE lines (blank lines and # comments skipped, an
// optional "export " prefix and one pair of surrounding quotes removed).
func readClientConfig(path string) map[string]string {
	out := map[string]string{}
	if path == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 64<<10 {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || !clientConfigKeys[key] {
			continue
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		out[key] = value
	}
	return out
}

// Env is os.getenv(name, def): an empty value counts as set, like Python.
func Env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

// Scope is the memory scope every request carries.
func Scope() map[string]any {
	return map[string]any{
		"workspace_id": Env("ARKISM_WORKSPACE", "default"),
		"project_id":   Env("ARKISM_PROJECT", "default"),
		"user_id":      Env("ARKISM_USER", "management:owner"),
		"agent_id":     Env("ARKISM_AGENT", ""),
	}
}

// NowISO is UTC with milliseconds and a Z, like 2026-10-11T03:04:05.678Z.
func NowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Metric appends one event line to the capture metrics log.
func Metric(fields map[string]any) error {
	if err := os.MkdirAll(CaptureState, 0o777); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(CaptureState, "metrics.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	defer f.Close()
	row := Obj{{"ts", NowISO()}}
	for _, k := range sortedKeys(fields) {
		row.Set(k, fields[k])
	}
	_, err = f.WriteString(MustDumps(row, DumpOpts{NoASCII: true}) + "\n")
	return err
}

// AtomicWrite replaces path so a kill mid-write never leaves a torn file (mode 0600).
func AtomicWrite(path, text string) error {
	// Each writer owns an exclusively created file. A predictable temporary
	// name could follow a foreign link or collide with another state writer.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".arkism-state-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_, writeErr := tmp.WriteString(text)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := replaceAtomicWrite(name, path); err != nil {
		return err
	}
	return nil
}

// HTTPError is a non-2xx answer (urllib's HTTPError).
type HTTPError struct {
	Code int
	Body []byte
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP Error %d", e.Code) }

// HTTPCode returns the status of an *HTTPError in err, or 0.
func HTTPCode(err error) int {
	var h *HTTPError
	if errors.As(err, &h) {
		return h.Code
	}
	return 0
}

// UnreachableError is a request that never reached the Arkism API: no connection was made.
type UnreachableError struct{ Err error }

func (e *UnreachableError) Error() string { return e.Err.Error() }
func (e *UnreachableError) Unwrap() error { return e.Err }

// Unreachable reports whether err is an *UnreachableError.
func Unreachable(err error) bool {
	var u *UnreachableError
	return errors.As(err, &u)
}

// direct never uses a proxy from the environment (urllib ProxyHandler({})).
var direct = &http.Client{Transport: &http.Transport{Proxy: nil}}

func tokenFrom(file string) (string, error) {
	raw, err := os.ReadFile(file)
	return strings.TrimSpace(string(raw)), err
}

// Get calls the Arkism API with the owner token and decodes the JSON answer.
func Get(path string, timeout time.Duration) (map[string]any, error) {
	return call(TokenFile, http.MethodGet, path, nil, timeout)
}

// GetWith is Get under the credential in tokenFile instead of TokenFile.
func GetWith(tokenFile, path string, timeout time.Duration) (map[string]any, error) {
	return call(tokenFile, http.MethodGet, path, nil, timeout)
}

// PostWith is Post under the credential in tokenFile instead of TokenFile.
func PostWith(tokenFile, path string, payload any, timeout time.Duration) (map[string]any, error) {
	return call(tokenFile, http.MethodPost, path, payload, timeout)
}

// Post sends payload as JSON with the owner token and decodes the JSON answer.
func Post(path string, payload any, timeout time.Duration) (map[string]any, error) {
	return call(TokenFile, http.MethodPost, path, payload, timeout)
}

// RuntimeID, when set, is the server instance id that the TokenFile credential is bound to
// (a managed PC's capture identity); it is sent only with that credential.
var RuntimeID string

// callLimit is the shared deadline of the API calls between LimitCalls and its end.
type callLimit struct {
	mu    sync.Mutex
	until time.Time
}

// afterTimeout is what is left for the remaining calls once one call got no answer in time.
const afterTimeout = 2 * time.Second

var calls atomic.Pointer[callLimit]

// LimitCalls makes all later Arkism API calls of this process share total, until the returned
// function runs. A hook uses it: a hung server then costs the agent seconds, not one timeout per call.
func LimitCalls(total time.Duration) (end func()) {
	calls.Store(&callLimit{until: time.Now().Add(total)})
	return func() { calls.Store(nil) }
}

// room is the time one call may take, at most timeout.
func (l *callLimit) room(timeout time.Duration) time.Duration {
	if l == nil {
		return timeout
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return min(timeout, time.Until(l.until))
}

// timedOut shortens what is left after a call without an answer.
func (l *callLimit) timedOut() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if at := time.Now().Add(afterTimeout); at.Before(l.until) {
		l.until = at
	}
}

func call(tokenFile, method, path string, payload any, timeout time.Duration) (map[string]any, error) {
	tok, err := tokenFrom(tokenFile)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if payload != nil {
		raw, err := Dumps(payload, DumpOpts{})
		if err != nil {
			return nil, err
		}
		body = strings.NewReader(raw)
	}
	limit := calls.Load()
	ctx, cancel := context.WithTimeout(context.Background(), limit.room(timeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Arkism-Host", MachineKind())
	if Client != "" {
		req.Header.Set("X-Arkism-Client", Client)
	}
	if Session != "" {
		req.Header.Set("X-Arkism-Session", Session)
	}
	if RuntimeID != "" && tokenFile == TokenFile {
		// The capture identity's writes are bound to the server instance it was issued by.
		req.Header.Set("X-Arkism-Runtime-Id", RuntimeID)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	out, err := DoJSON(direct, req)
	if errors.Is(err, context.DeadlineExceeded) {
		limit.timedOut()
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		err = &UnreachableError{err}
	}
	return out, err
}

// DoJSON runs req and decodes a JSON object answer; a non-2xx status is an *HTTPError.
func DoJSON(client *http.Client, req *http.Request) (map[string]any, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &HTTPError{Code: resp.StatusCode, Body: raw}
	}
	v, err := Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("json: answer is not an object")
	}
	return obj, nil
}

// aggregateOptInTaken is set once the server answers a request that carried aggregate_items: it
// knows the field, so a later 400 is a bad request and is not sent twice.
var aggregateOptInTaken atomic.Bool

// ForgetAggregateOptIn clears what this process learned about the server (tests, a changed server).
func ForgetAggregateOptIn() { aggregateOptInTaken.Store(false) }

// DropAggregateOptIn reports whether err is an older server rejecting the unknown aggregate_items
// opt-in, and removes it from body so the caller asks once more without it. Such a server answers
// every bad request with the same 400, so the only proof is that it never accepted the field.
func DropAggregateOptIn(body map[string]any, err error) bool {
	if body["aggregate_items"] == nil {
		return false
	}
	if err == nil {
		aggregateOptInTaken.Store(true)
	}
	if HTTPCode(err) != 400 || aggregateOptInTaken.Load() {
		return false
	}
	delete(body, "aggregate_items")
	return true
}

// Search recalls memories for query; on an embedder outage it keeps lexical recall
// within the same time budget instead of returning nothing.
func Search(query string, limit int, timeout time.Duration) ([]any, error) {
	return SearchTo(query, limit, timeout, "internal")
}

// SearchTo is Search for a destination: "external:<name>" makes the server pass every hit through its transfer policy.
func SearchTo(query string, limit int, timeout time.Duration, destination string) ([]any, error) {
	deadline := time.Now().Add(timeout)
	if r := []rune(query); len(r) > 1000 { // the server rejects queries over 1000 runes
		query = string(r[:1000])
	}
	body := map[string]any{"scope": Scope(), "query": query, "modes": []any{"exact", "fts", "vector"}, "purpose": "answer",
		"destination": destination, "limit": limit, "max_chars": 6000, "aggregate_items": true}
	res, err := Post("/v1/search", body, timeout)
	if DropAggregateOptIn(body, err) && time.Until(deadline) > 0 {
		res, err = Post("/v1/search", body, time.Until(deadline))
	}
	if err != nil {
		if HTTPCode(err) != 503 || time.Until(deadline) <= 0 {
			return nil, err
		}
		body["modes"] = []any{"exact", "fts"}
		res, err = Post("/v1/search", body, time.Until(deadline))
		if err != nil {
			return nil, err
		}
		return items(res), nil
	}
	if degraded, _ := res["degraded"].([]any); contains(degraded, "memory_vector_unavailable") {
		_ = Metric(map[string]any{"event": "recall_degraded", "reason": "memory_vector_unavailable"})
		if remaining := time.Until(deadline); remaining > 0 {
			retry, err := Post("/v1/search", body, remaining)
			if err == nil {
				res = retry
			} else if code := HTTPCode(err); code != 0 && code != 503 {
				return nil, err
			} // a 503 or network error keeps the first, lexical answer
		}
	}
	return items(res), nil
}

func items(res map[string]any) []any {
	list, _ := res["items"].([]any)
	return list
}

func contains(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// AgentOff reports whether the owner took agent id off in 설정 › 에이전트 (agents.json "removed").
func AgentOff(id string) bool {
	raw, err := os.ReadFile(filepath.Join(AgentsState, "agents.json"))
	if err != nil {
		return false
	}
	var reg struct {
		Removed []string `json:"removed"`
	}
	if json.Unmarshal(raw, &reg) != nil {
		return false
	}
	for _, r := range reg.Removed {
		if r == id {
			return true
		}
	}
	return false
}

// MachineKind is the machine this process runs on for the server's saved-from label (X-Arkism-Host):
// "pc" when the Windows app launched it (ARKISM_CLIENT=pc), else "server", as the capture locator says.
func MachineKind() string {
	if os.Getenv("ARKISM_CLIENT") == "pc" {
		return "pc"
	}
	return "server"
}
