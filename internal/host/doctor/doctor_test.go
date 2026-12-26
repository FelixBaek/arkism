package doctor

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/host/capture"
	"github.com/FelixBaek/arkism/internal/host/skills"
	"github.com/FelixBaek/arkism/internal/processlock"
)

type fixture struct {
	t        *testing.T
	home     string
	env      *env
	installs int
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// healthy builds a temp home with the app in local mode, Claude and Codex connected, and
// an empty capture queue.
func healthy(t *testing.T, ready int) *fixture {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(ready)
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	f := &fixture{t: t, home: home}
	f.env = &env{
		home:      home,
		connPath:  filepath.Join(home, "data", "dev.arkism.desktop", "runtime", "agents.json"),
		goos:      runtime.GOOS,
		lookPath:  func(name string) (string, error) { return filepath.Join(home, "bin", name), nil },
		http:      srv.Client(),
		serverURL: srv.URL,
		serverDoctor: func() ([]byte, error) {
			return []byte(`{"ok": true, "checks": [{"id": "server.readyz", "status": "ok", "message": "ready"}]}`), nil
		},
		freeBytes: func(string) (uint64, error) { return 10 << 30, nil },
		runInstall: func() ([]string, error) {
			f.installs++
			f.writeAgents(true)
			return nil, nil
		},
	}
	token := filepath.Join(home, "data", "dev.arkism.desktop", "runtime", "token")
	write(t, token, "SECRET-TOKEN-VALUE", 0o600)
	write(t, f.env.connPath, jsonText(t, map[string]any{"mode": "local", "url": srv.URL, "token_file": token}), 0o600)
	write(t, f.env.client(), "#!/bin/sh\n", 0o755)
	f.writeAgents(true)
	if err := os.MkdirAll(filepath.Join(f.env.folder(), "local-capture-claude_code", "spool"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.env.folder(), "capture.json"), `{"paused": false, "exclude": ["/private/a", "/private/b"]}`, 0o600)
	return f
}

func (f *fixture) writeAgents(withStop bool) {
	client := f.env.client()
	handler := []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": `"` + client + `" windows hook claude_code`}}}}
	hooks := map[string]any{}
	for _, ev := range hookEvents4 {
		hooks[ev] = handler
	}
	write(f.t, filepath.Join(f.home, ".claude", "settings.json"), jsonText(f.t, map[string]any{"hooks": hooks, "theme": "dark"}), 0o600)
	write(f.t, filepath.Join(f.home, ".claude.json"), jsonText(f.t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": client, "args": []any{"windows", "mcp", "claude_code"}}}}), 0o600)
	codex := map[string]any{}
	for _, ev := range hookEvents4 {
		if ev != "Stop" || withStop {
			codex[ev] = handler
		}
	}
	write(f.t, filepath.Join(f.home, ".codex", "hooks.json"), jsonText(f.t, map[string]any{"hooks": codex}), 0o600)
	write(f.t, filepath.Join(f.home, ".codex", "config.toml"), "model = \"x\"\n\n[mcp_servers.skill-router]\ncommand = \""+client+"\"\nargs = [\"windows\", \"mcp\", \"codex\"]\n", 0o600)
}

func (f *fixture) run(args ...string) (int, Report, string) {
	f.t.Helper()
	var out, errb bytes.Buffer
	code := runMain(f.env, append([]string{"--json"}, args...), &out, &errb)
	var r Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		f.t.Fatalf("bad JSON %q: %v", out.String(), err)
	}
	if strings.Contains(out.String(), "SECRET") || strings.Contains(out.String(), "/private/") {
		f.t.Fatalf("report leaks a secret, message text or folder: %s", out.String())
	}
	return code, r, out.String()
}

func find(t *testing.T, r Report, id string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s in %+v", id, r.Checks)
	return Check{}
}

func TestHealthy(t *testing.T) {
	f := healthy(t, http.StatusOK)
	code, r, raw := f.run()
	if code != 0 || !r.OK || r.Summary[Warn] != 0 || r.Summary[Fail] != 0 {
		t.Fatalf("code %d report %s", code, raw)
	}
	for _, id := range []string{"app.connection", "app.token", "app.readyz", "client", "agent.claude", "agent.codex", "cli.claude", "cli.codex", "queue.claude_code", "capture.settings", "disk"} {
		find(t, r, id)
	}
	if got := find(t, r, "capture.settings").Details["excluded"]; got != float64(2) {
		t.Fatalf("excluded = %v", got)
	}
	var text bytes.Buffer
	if runMain(f.env, nil, &text, &text) != 0 || !strings.Contains(text.String(), "[정상] agent.claude") {
		t.Fatalf("text report: %s", text.String())
	}
}

func TestServerModeAndReadyzDown(t *testing.T) {
	f := healthy(t, http.StatusServiceUnavailable)
	_, r, _ := f.run()
	if c := find(t, r, "app.readyz"); c.Status != Fail {
		t.Fatalf("readyz %+v", c)
	}
	write(t, f.env.connPath, `{"mode": "server"}`, 0o600)
	code, r, _ := f.run()
	if code != 0 || find(t, r, "app.connection").Details["mode"] != "server" {
		t.Fatalf("server mode: %d %+v", code, r.Checks)
	}
}

// On a PC whose agents use a server, the report covers the way there and what waits at both ends:
// everything on this computer can be right while nothing is captured.
func TestServerDeliveryProblemsAreReported(t *testing.T) {
	f := healthy(t, http.StatusOK)
	write(t, f.env.connPath, `{"mode": "server"}`, 0o600)
	code, r, raw := f.run()
	if code != 0 || r.Summary[Warn] != 0 || find(t, r, "server.ssh").Status != OK {
		t.Fatalf("healthy server: %d %s", code, raw)
	}

	outbox := filepath.Join(f.env.folder(), "spool", "claude_code")
	prompt := func(name string, seconds int) {
		t.Helper()
		write(t, filepath.Join(outbox, name), `{"prompt": "SECRET"}`, 0o600)
		if err := os.Chtimes(filepath.Join(outbox, name), timeAgo(seconds), timeAgo(seconds)); err != nil {
			t.Fatal(err)
		}
	}
	prompt("a.json", 0)
	if code, r, _ = f.run(); code != 0 || find(t, r, "unsent.claude_code").Status != OK {
		t.Fatalf("a prompt on its way is not a problem: %+v", find(t, r, "unsent.claude_code"))
	}
	prompt("b.json", 3*86400)
	prompt(".expiry-receipts/c.json", 2*86400)
	prompt(".expiry-receipts/d.json", 8*86400)
	f.env.serverDoctor = func() ([]byte, error) { return nil, errors.New("ssh_failed") }
	code, r, _ = f.run()
	if c := find(t, r, "unsent.claude_code"); code != 1 || find(t, r, "server.ssh").Status != Fail || c.Status != Warn || !strings.Contains(c.Message, "2건, 가장 오래된 것 3일 전") {
		t.Fatalf("server down: %d %+v", code, r.Checks)
	}
	if c := find(t, r, "expired"); c.Status != Warn || c.Details["expired"] != float64(1) {
		t.Fatalf("expired: %+v", c)
	}
	f.env.serverDoctor = func() ([]byte, error) { return nil, capture.ErrServerClient }
	if _, r, _ = f.run(); find(t, r, "server.client").Status != Fail {
		t.Fatalf("no arkism on the server: %+v", r.Checks)
	}

	// The server's own findings about capture are repeated, its other ones are not this computer's.
	f.env.serverDoctor = func() ([]byte, error) {
		return []byte(`{"checks": [{"id": "server.readyz", "status": "fail", "message": "down", "fix": "start it"},
			{"id": "queue.pc-claude_code", "status": "warn", "message": "실패 4건"}, {"id": "queue.server", "status": "ok"},
			{"id": "agent.codex", "status": "fail"}, {"id": "capture.settings", "status": "warn", "message": "수집 일시정지됨"}]}`), nil
	}
	code, r, _ = f.run()
	if c := find(t, r, "server.readyz"); code != 1 || c.Status != Fail || c.Fix != "서버에서: start it" {
		t.Fatalf("server API: %+v", c)
	}
	if c := find(t, r, "server.queue.pc-claude_code"); c.Status != Warn || c.Message != "서버: 실패 4건" {
		t.Fatalf("server queue: %+v", c)
	}
	find(t, r, "server.capture.settings")
	for _, c := range r.Checks {
		if c.ID == "server.agent.codex" || c.ID == "server.queue.server" {
			t.Fatalf("repeated %+v", c)
		}
	}
	f.env.serverDoctor = func() ([]byte, error) { return []byte("usage"), nil }
	if _, r, _ = f.run(); find(t, r, "server.doctor").Status != Warn {
		t.Fatalf("no report: %+v", r.Checks)
	}
	// 0.1.48 answers, but says nothing about its API (which was down here) or its queues.
	f.env.serverDoctor = func() ([]byte, error) { return os.ReadFile(filepath.Join("testdata", "server-0.1.48.json")) }
	if _, r, _ = f.run(); find(t, r, "server.doctor").Status != Warn {
		t.Fatalf("an old server: %+v", r.Checks)
	}
}

// A job that waited a whole day means that nobody drains the queue or the model keeps failing.
func TestStaleQueueIsReported(t *testing.T) {
	f := healthy(t, http.StatusOK)
	job := filepath.Join(f.env.folder(), "local-capture-claude_code", "spool", "a.json")
	write(t, job, `{"queued_at": "`+timeAgo(3600).UTC().Format(time.RFC3339)+`", "last_error": "session_batch_wait"}`, 0o600)
	if _, r, _ := f.run(); find(t, r, "queue.claude_code").Status != OK {
		t.Fatalf("an hour is normal: %+v", find(t, r, "queue.claude_code"))
	}
	write(t, job, `{"queued_at": "`+timeAgo(2*86400).UTC().Format(time.RFC3339)+`", "last_error": "login_needed"}`, 0o600)
	if _, r, _ := f.run(); !strings.Contains(find(t, r, "queue.claude_code").Message, "최근 오류 login_needed, 가장 오래된 대기 건은 2일 전") {
		t.Fatalf("stale: %+v", find(t, r, "queue.claude_code"))
	}
	write(t, job, `{}`, 0o600)
	if err := os.Chtimes(job, timeAgo(2*86400), timeAgo(2*86400)); err != nil {
		t.Fatal(err)
	}
	if _, r, _ := f.run(); !strings.Contains(find(t, r, "queue.claude_code").Message, "대기 건은 2일 전") {
		t.Fatalf("never tried: %+v", find(t, r, "queue.claude_code"))
	}
}

func TestMissingHooksFixReinstalls(t *testing.T) {
	f := healthy(t, http.StatusOK)
	f.writeAgents(false)
	os.Remove(filepath.Join(f.home, ".claude.json"))
	code, r, _ := f.run()
	if code != 1 || find(t, r, "agent.codex").Status != Fail || !strings.Contains(find(t, r, "agent.codex").Message, "Stop") {
		t.Fatalf("codex: %d %+v", code, find(t, r, "agent.codex"))
	}
	if c := find(t, r, "agent.claude"); c.Status != Fail || !strings.Contains(c.Message, "skill-router") {
		t.Fatalf("claude: %+v", c)
	}
	code, r, _ = f.run("--fix")
	if code != 0 || f.installs != 1 || r.Fixes[0].ID != "fix.install" || r.Fixes[0].Status != OK {
		t.Fatalf("fix: %d installs %d %+v", code, f.installs, r.Fixes)
	}
	f.env.runInstall = func() ([]string, error) { return nil, errors.New("boom") }
	if runtime.GOOS == "windows" {
		// Windows has no execute bit; a missing client is the Windows way to break it.
		os.Remove(f.env.client())
	} else {
		os.Chmod(f.env.client(), 0o644)
	}
	_, r, _ = f.run("--fix")
	if r.Fixes[0].Status != Fail || find(t, r, "client").Status != Fail {
		t.Fatalf("failed install: %+v", r)
	}
}

func TestFailedSpoolAndRequeue(t *testing.T) {
	f := healthy(t, http.StatusOK)
	q := filepath.Join(f.env.folder(), "local-capture-claude_code")
	write(t, filepath.Join(q, "failed", "a.json"), `{"session_id": "s1", "turns": ["SECRET message text"], "attempts": 5, "last_error": "http_503", "queued_at": "2026-10-13T00:00:00Z"}`, 0o600)
	write(t, filepath.Join(q, "failed", "b.json"), `{"attempts": 5, "last_error": "SECRET free text, not a code"}`, 0o600)
	os.Chtimes(filepath.Join(q, "failed", "b.json"), timeAgo(3600), timeAgo(3600))
	write(t, filepath.Join(q, "spool", "c.json"), `{"attempts": 1}`, 0o600)
	write(t, filepath.Join(f.env.folder(), "capture.json"), `{"paused": true}`, 0o600)

	code, r, _ := f.run()
	c := find(t, r, "queue.claude_code")
	if code != 0 || c.Status != Warn || c.Details["failed"] != float64(2) || c.Details["spool"] != float64(1) || c.Details["last_error"] != "http_503" {
		t.Fatalf("queue: %d %+v", code, c)
	}
	if s := find(t, r, "capture.settings"); s.Status != Warn || s.Details["paused"] != true {
		t.Fatalf("settings: %+v", s)
	}

	_, r, _ = f.run("--fix")
	if f.installs != 0 {
		t.Fatalf("installer ran for a healthy setup")
	}
	if c := find(t, r, "queue.claude_code"); c.Status != OK || c.Details["spool"] != float64(3) || c.Details["failed"] != float64(0) {
		t.Fatalf("after fix: %+v fixes %+v", c, r.Fixes)
	}
	if r.Fixes[0].ID != "fix.requeue.claude_code" || !strings.Contains(r.Fixes[0].Message, "2건") {
		t.Fatalf("fixes: %+v", r.Fixes)
	}
	var job map[string]any
	data, _ := os.ReadFile(filepath.Join(q, "spool", "a.json"))
	if err := json.Unmarshal(data, &job); err != nil {
		t.Fatal(err)
	}
	if job["attempts"] != float64(0) || job["last_error"] != nil || job["session_id"] != "s1" || job["queued_at"] != "2026-10-13T00:00:00Z" {
		t.Fatalf("requeued job: %v", job)
	}
}

// A queue that only waits for the server or the model is a warning too: its conversations are deleted after a week.
func TestQueueThatOnlyWaits(t *testing.T) {
	f := healthy(t, http.StatusOK)
	q := filepath.Join(f.env.folder(), "local-capture-claude_code")
	ago := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format("2006-01-02T15:04:05.000Z") }
	retry := time.Now().Add(50 * time.Minute).Unix()
	job := func(name string, v map[string]any) {
		write(t, filepath.Join(q, "spool", name), jsonText(t, v), 0o600)
	}
	job("new.json", map[string]any{"queued_at": ago(time.Minute)})
	job("turn.json", map[string]any{"queued_at": ago(time.Minute), "last_error": "archive_prompt_pending", "archive_retry_after": retry})
	if _, r, _ := f.run(); find(t, r, "queue.claude_code").Status != OK {
		t.Fatalf("a queue at work: %+v", find(t, r, "queue.claude_code"))
	}
	job("old.json", map[string]any{"queued_at": ago(76 * time.Hour), "last_error": "extractor_exit_1", "outage_waits": 80, "archive_retry_after": retry, "text": "SECRET", "captured": true})
	_, r, _ := f.run()
	c := find(t, r, "queue.claude_code")
	if c.Status != Warn || c.Details["last_error"] != "extractor_exit_1" || c.Details["stuck"] != float64(1) || !strings.Contains(c.Message, "extractor_exit_1") || !strings.Contains(c.Message, "3일 전") || c.Fix == "" {
		t.Fatalf("waiting queue: %+v", c)
	}
	// A running drain owns the jobs; --fix leaves them to it.
	old := func() map[string]any {
		t.Helper()
		data, err := readJSON(filepath.Join(q, "spool", "old.json"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	unlock, err := processlock.Acquire(filepath.Join(q, "drain.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if f.run("--fix"); old()["archive_retry_after"] == nil {
		t.Fatal("changed a job under a running drain")
	}
	unlock()
	_, r, _ = f.run("--fix")
	if r.Fixes[0].ID != "fix.resend.claude_code" || !strings.Contains(r.Fixes[0].Message, "1건") || find(t, r, "queue.claude_code").Status != OK {
		t.Fatalf("fix: %+v", r)
	}
	if got := old(); got["archive_retry_after"] != nil || got["outage_waits"] != nil || got["captured"] != true || got["text"] != "SECRET" {
		t.Fatalf("job after fix: %v", got)
	}
	// What a queue deleted unsent is not silently gone.
	write(t, filepath.Join(q, "spool", ".expiry-receipts", strings.Repeat("a", 64)+".json"), `{"removal_verified": true, "last_error": "extractor_exit_1"}`, 0o600)
	_, r, _ = f.run()
	if c := find(t, r, "queue.claude_code"); c.Status != Warn || c.Details["expired"] != float64(1) || c.Details["last_error"] != "extractor_exit_1" {
		t.Fatalf("expired copies: %+v", c)
	}
}

func TestNoAgentsAndMissingCLIs(t *testing.T) {
	f := healthy(t, http.StatusOK)
	os.RemoveAll(filepath.Join(f.home, ".claude"))
	os.RemoveAll(filepath.Join(f.home, ".codex"))
	f.env.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	f.env.freeBytes = func(string) (uint64, error) { return 1 << 30, nil }
	code, r, _ := f.run()
	if code != 0 || find(t, r, "agents").Status != Warn || find(t, r, "cli.claude").Status != Warn || find(t, r, "disk").Status != Warn {
		t.Fatalf("%d %+v", code, r.Checks)
	}
}

// Antigravity's program is named only where it is installed, with what a person can do about it.
func TestAntigravityCLI(t *testing.T) {
	f := healthy(t, http.StatusOK)
	var installed, signedIn, refused bool
	f.env.agy = func() (bool, bool, bool) { return installed, signedIn, refused }
	_, r, _ := f.run()
	for _, c := range r.Checks {
		if c.ID == "cli.agy" {
			t.Fatalf("not installed, and nobody asked for it: %+v", c)
		}
	}
	for _, want := range []struct {
		signedIn, refused bool
		status, said, fix string
	}{
		{true, false, OK, "로그인됨", ""},
		{false, false, Warn, "로그인되어 있지 않음", "agy login --no-browser"},
		{true, true, Warn, host.GeminiRefused, "역할별 모델"},
	} {
		installed, signedIn, refused = true, want.signedIn, want.refused
		code, r, _ := f.run()
		if c := find(t, r, "cli.agy"); code != 0 || c.Status != want.status || !strings.Contains(c.Message, want.said) || !strings.Contains(c.Fix, want.fix) {
			t.Fatalf("%d %+v", code, c)
		}
	}
}

func TestWindowsClaudeShim(t *testing.T) {
	f := healthy(t, http.StatusOK)
	f.env.goos = "windows"
	npm := filepath.Join(f.home, "npm")
	write(t, filepath.Join(npm, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"), "", 0o755)
	f.env.lookPath = func(name string) (string, error) { return filepath.Join(npm, name+".cmd"), nil }
	_, r, _ := f.run()
	c := find(t, r, "cli.claude")
	if c.Details["npm_shim"] != true || c.Details["native_exe"] != true {
		t.Fatalf("%+v", c)
	}
}

func timeAgo(seconds int) time.Time { return time.Now().Add(-time.Duration(seconds) * time.Second) }

func TestCaptureSettingsFailClosedDiagnostics(t *testing.T) {
	e := &env{home: t.TempDir()}
	path := filepath.Join(e.folder(), "capture.json")
	checkEnabled := func() {
		t.Helper()
		c := e.checkSettings()
		if c.Status != OK || c.Details["paused"] != false || c.Details["excluded"] != 0 {
			t.Fatalf("ordinary settings: %+v", c)
		}
	}
	checkEnabled()
	for _, text := range []string{`{}`, `{"future":{"paused":null}}`, `{"paused":false,"exclude":[],"instructions":""}`, `{}` + strings.Repeat(" ", (1<<20)-2)} {
		write(t, path, text, 0o600)
		checkEnabled()
	}
	for _, text := range []string{"", `null`, `[]`, `{`, `{"paused":null}`, `{"Paused":null}`, `{"paused":"false"}`,
		`{"exclude":null}`, `{"exclude":[null]}`, `{"exclude":[1]}`, `{"instructions":null}`, `{"instructions":3}`, `{} {}`, "{\"instructions\":\"\xff\"}",
		strings.Repeat(" ", (1<<20)+1)} {
		write(t, path, text, 0o600)
		c := e.checkSettings()
		if c.Status != Warn || c.Details["paused"] != true || !strings.Contains(c.Message, "중단") || strings.Contains(c.Message, "기본값") {
			t.Fatalf("invalid settings reported enabled/defaults: %+v", c)
		}
		if c.Details["settings_path"] != path || !strings.Contains(c.Fix, "읽기 권한") || !strings.Contains(c.Fix, "JSON") || !strings.Contains(c.Fix, "다시 여세요") || strings.Contains(c.Fix, "다시 저장") {
			t.Fatalf("invalid settings recovery is unavailable: %+v", c)
		}
	}
	write(t, path, `{"Paused":true,"Exclude":["/synthetic/project"],"Instructions":"public note"}`, 0o600)
	if c := e.checkSettings(); c.Status != Warn || c.Details["paused"] != true || c.Details["excluded"] != 1 {
		t.Fatalf("case-insensitive settings: %+v", c)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if c := e.checkSettings(); c.Status != Warn || c.Details["paused"] != true {
		t.Fatalf("directory settings: %+v", c)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), path); err != nil {
			t.Fatal(err)
		}
		if c := e.checkSettings(); c.Status != Warn || c.Details["paused"] != true {
			t.Fatalf("dangling settings link: %+v", c)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	checkEnabled()
}

// Hermes Agent is checked where its home exists: config.yaml must start our client as a server and for both hooks,
// and the person must have allowed the hooks in Hermes.
func TestHermesAgentConnection(t *testing.T) {
	t.Setenv("HERMES_HOME", "")
	f := healthy(t, http.StatusOK)
	home := host.HermesHome(f.home)
	cfg := filepath.Join(home, "config.yaml")
	check := func() Check {
		t.Helper()
		_, r, _ := f.run()
		return find(t, r, "agent.hermes")
	}
	write(t, cfg, "model:\n  default: x\nmcp_servers:\n  arkism:\n    command: other\n", 0o600)
	if c := check(); c.Status != Fail || !strings.Contains(c.Message, "config.yaml MCP(arkism)") || !strings.Contains(c.Message, "훅 없음(pre_llm_call,post_llm_call)") {
		t.Fatal(c)
	}
	text := "model:\n  default: x  # mine\nmcp_servers:\n  arkism:\n    command: \"" + f.env.client() + "\"\n    args:\n      - windows\n      - mcp\n      - hermes\n"
	command := host.HermesHookCommand(f.env.client())
	var approvals []any
	for _, event := range host.HermesHookEvents {
		var err error
		if text, err = host.YAMLHookAdd(text, event, command, 30); err != nil {
			t.Fatal(err)
		}
		approvals = append(approvals, map[string]any{"event": event, "command": command})
	}
	write(t, cfg, text, 0o600)
	if c := check(); c.Status != Warn || !strings.Contains(c.Fix, "hermes chat") || len(c.Details["waiting"].([]any)) != 2 {
		t.Fatal("not allowed yet:", c)
	}
	write(t, filepath.Join(home, "shell-hooks-allowlist.json"), host.MustDumps(map[string]any{"approvals": approvals}, host.DumpOpts{}), 0o600)
	if c := check(); c.Status != OK || !strings.Contains(c.Message, "훅·MCP") {
		t.Fatal(c)
	}
}

// A settings file that is not JSON cannot be repaired by the installer: the check names the file and
// asks for the edit first, and --fix says which file it left alone. An empty file is only not connected yet.
func TestUnreadableSettingsAreNamed(t *testing.T) {
	f := healthy(t, http.StatusOK)
	broken := filepath.Join(f.home, ".claude.json")
	write(t, broken, `{"mcpServers": `, 0o600)
	_, r, _ := f.run()
	if c := find(t, r, "agent.claude"); c.Status != Fail || c.Message != "claude 연결 빠짐: .claude.json 읽기 실패" || !strings.HasPrefix(c.Fix, ".claude.json의 JSON 문법") {
		t.Fatalf("%+v", c)
	}
	f.env.runInstall = func() ([]string, error) { return []string{broken}, nil }
	code, r, _ := f.run("--fix")
	if code != 1 || r.Fixes[0].Status != Fail || !strings.HasSuffix(r.Fixes[0].Message, ": ~/.claude.json") {
		t.Fatalf("%d %+v", code, r.Fixes)
	}
	// Codex is repaired in the same run, and a skipped file of an agent no check covers is only a warning.
	f.writeAgents(false)
	write(t, broken, `{"mcpServers": `, 0o600)
	foreign := filepath.Join(f.home, ".config", "opencode", "opencode.json")
	f.env.runInstall = func() ([]string, error) {
		f.writeAgents(true)
		write(t, broken, `{"mcpServers": `, 0o600)
		return []string{broken, foreign}, nil
	}
	code, r, _ = f.run("--fix")
	if code != 1 || len(r.Fixes) != 3 || r.Fixes[0].Status != OK || !strings.HasSuffix(r.Fixes[0].Message, ": codex") ||
		r.Fixes[1].Status != Fail || !strings.HasSuffix(r.Fixes[1].Message, ": ~/.claude.json") ||
		r.Fixes[2].Status != Warn || !strings.HasSuffix(r.Fixes[2].Message, ": ~/.config/opencode/opencode.json") {
		t.Fatalf("%d %+v", code, r.Fixes)
	}
	f.writeAgents(false)
	f.env.runInstall = func() ([]string, error) { f.writeAgents(true); return []string{foreign}, nil }
	code, r, _ = f.run("--fix")
	if code != 0 || len(r.Fixes) != 2 || r.Fixes[0].Status != OK || r.Fixes[1].Status != Warn {
		t.Fatalf("a repair that worked: %d %+v", code, r.Fixes)
	}
	f.writeAgents(false)
	f.env.runInstall = func() ([]string, error) { return nil, nil }
	code, r, _ = f.run("--fix")
	if code != 1 || len(r.Fixes) != 1 || r.Fixes[0].Status != Fail || !strings.HasSuffix(r.Fixes[0].Message, ": codex") {
		t.Fatalf("a repair that changed nothing: %d %+v", code, r.Fixes)
	}
	write(t, broken, "\n", 0o600)
	_, r, _ = f.run()
	if c := find(t, r, "agent.claude"); c.Status != Fail || !strings.Contains(c.Message, "MCP(skill-router) 없음") || strings.Contains(c.Fix, "JSON") {
		t.Fatalf("%+v", c)
	}
}

// A managed desktop's MCP settings run the managed client, not the installed one: that is connected,
// not missing, and --fix must not reinstall over the managed settings.
func TestManagedMCPClientCountsAsConnected(t *testing.T) {
	f := healthy(t, http.StatusOK)
	managed := filepath.Join(f.home, "local", "dev.arkism.desktop", "managed-agent-client", "arkism.exe")
	f.env.managedClient = managed
	write(t, filepath.Join(f.home, ".claude.json"), jsonText(t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": managed, "args": []any{"windows", "mcp", "claude_code"}}}}), 0o600)
	write(t, filepath.Join(f.home, ".codex", "config.toml"), "[mcp_servers.skill-router]\ncommand = '"+managed+"'\nargs = [\"windows\", \"mcp\", \"codex\"]\n", 0o600)
	_, r, _ := f.run()
	for _, id := range []string{"agent.claude", "agent.codex"} {
		if c := find(t, r, id); c.Status != OK {
			t.Fatalf("%s: %+v", id, c)
		}
	}
	// Another program under a similar name is still not ours.
	write(t, filepath.Join(f.home, ".claude.json"), jsonText(t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": filepath.Join(f.home, "other", "arkism.exe")}}}), 0o600)
	if _, r, _ = f.run(); find(t, r, "agent.claude").Status != Fail {
		t.Fatal("foreign command accepted")
	}
	f.env.managedClient = ""
	write(t, filepath.Join(f.home, ".claude.json"), jsonText(t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": managed}}}), 0o600)
	if _, r, _ = f.run(); find(t, r, "agent.claude").Status != Fail {
		t.Fatal("managed client accepted where there is none")
	}
}

// Antigravity keeps its connection beside Gemini CLI's, and each is asked for only where it is installed.
func TestAntigravityIsConnectedByNamedHooks(t *testing.T) {
	f := healthy(t, http.StatusOK)
	config := filepath.Join(f.home, ".gemini", "config")
	hooks, servers := filepath.Join(config, "hooks.json"), filepath.Join(config, "mcp_config.json")
	if err := os.MkdirAll(filepath.Join(f.home, ".gemini", "antigravity-cli"), 0o700); err != nil {
		t.Fatal(err)
	}
	status := func() Check {
		t.Helper()
		_, r, raw := f.run()
		if strings.Contains(raw, "agent.gemini") {
			t.Fatal("Gemini CLI is not here", raw)
		}
		return find(t, r, "agent.antigravity")
	}
	write(t, servers, "", 0o600) // as Antigravity's first start leaves it
	if c := status(); c.Status != Fail || !strings.Contains(c.Message, "SessionStart,PreInvocation") || !strings.Contains(c.Message, "mcp_config.json MCP") {
		t.Fatalf("not connected: %+v", c)
	}
	connect := func(command string, more string) {
		handler := jsonText(t, []any{map[string]any{"type": "command", "command": command}})
		write(t, hooks, `{"lint": {"PostToolUse": []}, "arkism": {`+more+`"SessionStart": `+handler+`, "PreInvocation": `+handler+`}}`, 0o600)
		write(t, servers, jsonText(t, map[string]any{"mcpServers": map[string]any{"skill-router": map[string]any{"command": f.env.client()}}}), 0o600)
	}
	for _, command := range []string{`"` + f.env.client() + `" windows hook antigravity`, `C:\Users\x\.config\arkism\hook-antigravity.cmd`,
		`..\..\.config\arkism\hook-antigravity.cmd`} {
		connect(command, "")
		if c := status(); c.Status != OK {
			t.Fatalf("%s: %+v", command, c)
		}
	}
	connect(`"`+f.env.client()+`" windows hook antigravity`, `"enabled": false, `)
	if c := status(); c.Status != OK {
		t.Fatalf("switched off by the person: %+v", c)
	}
	connect("/usr/bin/other hook", "")
	if c := status(); c.Status != Fail {
		t.Fatalf("a hook of another program: %+v", c)
	}
	write(t, hooks, `{"arkism": `, 0o600)
	if c := status(); c.Status != Fail || !strings.Contains(c.Fix, "hooks.json의 JSON 문법") {
		t.Fatalf("broken file: %+v", c)
	}
	// Gemini CLI installed as well: two agents, two rows.
	write(t, filepath.Join(f.home, ".gemini", "settings.json"), `{}`, 0o600)
	if _, r, _ := f.run(); find(t, r, "agent.gemini").Status != Fail || find(t, r, "agent.antigravity").Status != Fail {
		t.Fatalf("%+v", r.Checks)
	}
}

// On a server install the hooks and MCP entries run the server's client and the queues live in the
// state folder: that is connected, not broken, and --fix must not install a PC client over it.
func TestServerInstallIsConnected(t *testing.T) {
	f := healthy(t, http.StatusOK)
	server := filepath.Join(f.home, "srv", "bin", "arkism")
	write(t, server, "#!/bin/sh\n", 0o755)
	os.Remove(f.env.client())
	os.RemoveAll(filepath.Join(f.home, ".codex"))
	handler := []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "env ARKISM_ORIGIN=claude_code " + server + " capture hook"}}}}
	hooks := map[string]any{}
	for _, ev := range hookEvents4 {
		hooks[ev] = handler
	}
	settings := filepath.Join(f.home, ".claude", "settings.json")
	write(t, settings, jsonText(t, map[string]any{"hooks": hooks}), 0o600)
	write(t, filepath.Join(f.home, ".claude.json"), jsonText(t, map[string]any{"mcpServers": map[string]any{
		"skill-router": map[string]any{"command": server, "args": []any{"skill-router"}}}}), 0o600)
	if code, r, _ := f.run(); code != 1 || find(t, r, "client").Status != Fail || find(t, r, "agent.claude").Status != Fail {
		t.Fatalf("a PC accepted a server path: %d %+v", code, r.Checks)
	}

	f.env.serverClient, f.env.stateDir = server, filepath.Join(f.home, "state")
	write(t, filepath.Join(f.env.stateDir, "arkism-capture-pc-codex", "failed", "a.json"), `{"attempts": 5, "last_error": "http_503"}`, 0o600)
	if err := os.MkdirAll(filepath.Join(f.env.stateDir, "arkism-capture"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.home, ".gemini"), 0o700); err != nil { // a folder nobody connected
		t.Fatal(err)
	}
	code, r, raw := f.run()
	if code != 0 || find(t, r, "client").Status != OK || find(t, r, "agent.claude").Status != OK || find(t, r, "agent.gemini").Status != Warn {
		t.Fatalf("server install: %d %s", code, raw)
	}
	if find(t, r, "queue.server").Status != OK || find(t, r, "queue.pc-codex").Status != Warn {
		t.Fatalf("server queues: %s", raw)
	}

	delete(hooks, "Stop")
	write(t, settings, jsonText(t, map[string]any{"hooks": hooks}), 0o600)
	code, r, raw = f.run("--fix")
	if code != 1 || f.installs != 0 || find(t, r, "agent.claude").Status != Fail || !strings.Contains(find(t, r, "agent.claude").Fix, server) {
		t.Fatalf("broken server hook: %d installs %d %s", code, f.installs, raw)
	}
	if c := find(t, r, "queue.pc-codex"); c.Status != OK || c.Details["spool"] != float64(1) {
		t.Fatalf("requeue: %+v", c)
	}
}

// Server mode asks the server and counts the prompts that wait on this PC.
func TestServerModeReportsUnreachableServerAndUnsentPrompts(t *testing.T) {
	f := healthy(t, http.StatusOK)
	write(t, f.env.connPath, `{"mode": "server"}`, 0o600)
	for _, name := range []string{"a.json", "b.json"} {
		path := filepath.Join(f.env.folder(), "spool", "codex", name)
		write(t, path, `{"prompt": "SECRET"}`, 0o600)
		if err := os.Chtimes(path, timeAgo(120), timeAgo(120)); err != nil { // a new one is still on its way
			t.Fatal(err)
		}
	}
	f.env.serverDoctor = func() ([]byte, error) { return nil, errors.New("SECRET host") }
	code, r, _ := f.run()
	if c := find(t, r, "server.ssh"); code != 1 || c.Status != Fail || c.Fix == "" {
		t.Fatalf("server: %d %+v", code, c)
	}
	if c := find(t, r, "unsent.codex"); c.Status != Warn || c.Details["unsent"] != float64(2) {
		t.Fatalf("unsent: %+v", c)
	}
	// No connection file: a PC with the installed client warns, the server itself is not asked.
	os.Remove(f.env.connPath)
	if _, r, _ := f.run(); find(t, r, "server.ssh").Status != Warn {
		t.Fatalf("no file: %+v", r.Checks)
	}
	os.Remove(f.env.client())
	_, r, _ = f.run()
	for _, c := range r.Checks {
		if c.ID == "server.ssh" {
			t.Fatalf("server asked without a client: %+v", c)
		}
	}
}

// The server install of a real computer: agents name /srv/.../bin/arkism, a small script that starts arkism.bin beside
// it, and nothing sets ARKISM_SERVER_BIN. A doctor started by that script finds Hermes Agent connected, does not call
// folders broken that never named Arkism, and --fix changes no agent setting.
func TestServerDoctorStartedByTheScriptAgentsName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a server install is not on Windows")
	}
	if args := os.Getenv("ARKISM_TEST_DOCTOR"); args != "" {
		os.Exit(doctorMain(strings.Fields(args), nil, os.Stdout, os.Stderr))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	home, bin := t.TempDir(), t.TempDir()
	program, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(bin, "arkism")
	write(t, script+".bin", string(program), 0o755)
	write(t, script, "#!/bin/sh\nexec \"${0%/*}/arkism.bin\" -test.run='^TestServerDoctorStartedByTheScriptAgentsName$' \"$@\"\n", 0o755)
	config := filepath.Join(home, ".hermes", "config.yaml")
	hermes := "model:\n  default: x  # mine\nmcp_servers:\n  arkism:\n    command: " + script + "\n    args: [skill-router]\n    enabled: true\n"
	settings := map[string]string{config: hermes, filepath.Join(home, ".claude", "settings.json"): `{"theme": "dark"}`,
		filepath.Join(home, ".claude.json"): `{"projects": {}}`, filepath.Join(home, ".gemini", "settings.json"): `{}`}
	for path, text := range settings {
		write(t, path, text, 0o600)
	}
	doctor := func(args string) (r Report) {
		t.Helper()
		cmd := exec.Command(script)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
			"XDG_STATE_HOME=" + filepath.Join(home, "state"), "ARKISM_CONFIG=" + filepath.Join(home, "none"), "ARKISM_URL=" + srv.URL,
			"ARKISM_SYNC_STATE=" + filepath.Join(home, "sync"), "ARKISM_TEST_DOCTOR=" + args}
		out, err := cmd.Output()
		if json.Unmarshal(out, &r) != nil {
			t.Fatalf("%v %s", err, out)
		}
		return r
	}
	for _, args := range []string{"--json", "--json --fix"} {
		r := doctor(args)
		if c := find(t, r, "agent.hermes"); !r.OK || c.Status != OK {
			t.Fatalf("%s: %+v", args, r)
		}
		if c := find(t, r, "client"); c.Message != "서버 클라이언트 있음" {
			t.Fatalf("%s: %+v", args, c)
		}
		for _, id := range []string{"agent.claude", "agent.gemini"} {
			if c := find(t, r, id); c.Status != Warn || !strings.Contains(c.Message, "연결하지 않음") {
				t.Fatalf("%s: %+v", args, c)
			}
		}
		for path, text := range settings {
			if got, err := os.ReadFile(path); err != nil || string(got) != text {
				t.Fatalf("%s changed %s: %q %v", args, path, got, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "arkism", "arkism")); err == nil {
		t.Fatal("--fix installed a PC client on a server")
	}
}

// What agents could not save shows as a warning with how many and how old, never what it says.
func TestWritesThatWaitOnThisComputer(t *testing.T) {
	f := healthy(t, http.StatusOK)
	var writes skills.OfflineWrites
	var failed error
	f.env.offlineWrites = func() (skills.OfflineWrites, error) { return writes, failed }
	_, r, raw := f.run()
	if strings.Contains(raw, "offline.writes") || r.Summary[Warn] != 0 {
		t.Fatal(raw)
	}
	writes = skills.OfflineWrites{Queued: 2, OldestQueued: timeAgo(3 * 3600)}
	code, r, _ := f.run()
	if c := find(t, r, "offline.writes"); code != 0 || c.Status != Warn || !strings.Contains(c.Message, "2건") || !strings.Contains(c.Message, "3시간 전") ||
		!strings.HasSuffix(c.Fix, "arkism sync") || strings.Contains(c.Message, "받지 않은") {
		t.Fatalf("%d %+v", code, c)
	}
	// Why they wait shows, and what a person has to do about it.
	for reason, fix := range map[string]string{"http_401": "토큰 파일", "token_unreadable": "토큰 파일", "http_503": "서버가 답하면"} {
		writes.Error = reason
		if _, r, _ = f.run(); !strings.HasSuffix(find(t, r, "offline.writes").Message, "최근 오류 "+reason) || !strings.Contains(find(t, r, "offline.writes").Fix, fix) {
			t.Fatalf("%s: %+v", reason, find(t, r, "offline.writes"))
		}
	}
	writes.Error = ""
	writes.Rejected, writes.OldestRejected = 1, timeAgo(2*86400)
	if _, r, _ = f.run(); !strings.Contains(find(t, r, "offline.writes").Message, "서버가 받지 않은 것 1건(가장 오래된 것 2일 전)") {
		t.Fatalf("%+v", r.Checks)
	}
	failed = errors.New("SECRET path")
	if _, r, _ = f.run(); find(t, r, "offline.writes").Status != Warn {
		t.Fatalf("%+v", r.Checks)
	}
	// The agents of a PC that uses a server run its router there: the server's own count is repeated.
	f.env.offlineWrites = nil
	write(t, f.env.connPath, `{"mode": "server"}`, 0o600)
	f.env.serverDoctor = func() ([]byte, error) {
		return []byte(`{"checks": [{"id": "server.readyz", "status": "ok"}, {"id": "offline.writes", "status": "warn", "message": "2건", "fix": "arkism sync"}]}`), nil
	}
	if _, r, _ = f.run(); find(t, r, "server.offline.writes").Fix != "서버에서: arkism sync" {
		t.Fatalf("%+v", r.Checks)
	}
}
