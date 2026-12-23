package capture

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

type fakeImportServer struct {
	imported map[string]bool
	posts    []host.Obj
}

func (s *fakeImportServer) post(t *testing.T) func(string, any, time.Duration) (map[string]any, error) {
	return func(path string, payload any, _ time.Duration) (map[string]any, error) {
		if path != "/v1/import/sessions" {
			t.Fatal("unexpected post", path)
		}
		body := payload.(host.Obj)
		s.posts = append(s.posts, body)
		dry, _ := body.Get("dry_run")
		sessions, _ := body.Get("sessions")
		var out []any
		for _, raw := range sessions.([]any) {
			sess := raw.(host.Obj)
			id := str(field(sess, "id"))
			cands, _ := field(sess, "candidates").([]any)
			status := "would_import"
			items := []any{}
			switch {
			case s.imported[id]:
				status = "already_imported"
			case len(cands) == 0:
				status = "empty"
			case dry != true:
				status = "imported"
				s.imported[id] = true
			}
			for range cands {
				items = append(items, map[string]any{"status": "candidate", "reason": "review_required"})
			}
			out = append(out, map[string]any{"id": id, "status": status, "items": items})
		}
		return map[string]any{"sessions": out}, nil
	}
}

func writeClaudeSession(t *testing.T, dir, project, sid, cwd string, msgs ...string) string {
	t.Helper()
	p := filepath.Join(dir, project, sid+".jsonl")
	os.MkdirAll(filepath.Dir(p), 0o700)
	var b strings.Builder
	at := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	for i, m := range msgs {
		ts := at.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)
		var rec map[string]any
		if i%2 == 0 {
			rec = map[string]any{"type": "user", "timestamp": ts, "cwd": cwd, "message": map[string]any{"role": "user", "content": m}}
		} else {
			rec = map[string]any{"type": "assistant", "timestamp": ts, "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": m}}}}
		}
		raw, _ := json.Marshal(rec)
		b.Write(raw)
		b.WriteByte('\n')
	}
	os.WriteFile(p, []byte(b.String()), 0o600)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(p, old, old)
	return p
}

func importFake(t *testing.T) (string, *fakeImportServer) {
	t.Helper()
	capFake(t)
	projects := t.TempDir()
	keepP, keepC, keepZ := capProjects, capCodexSessions, capZcodeDB
	t.Cleanup(func() { capProjects, capCodexSessions, capZcodeDB = keepP, keepC, keepZ })
	capProjects, capCodexSessions, capZcodeDB = projects, t.TempDir(), filepath.Join(t.TempDir(), "none.sqlite")
	capAgentOff = func(string) bool { return false }
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "capture.json"))
	srv := &fakeImportServer{imported: map[string]bool{}}
	capPost = srv.post(t)
	capGet = func(string, time.Duration) (map[string]any, error) { return map[string]any{}, nil } // no model picked in the app
	return projects, srv
}

func runImport(t *testing.T, args ...string) map[string]any {
	t.Helper()
	return runImportExit(t, 0, args...)
}

func runImportExit(t *testing.T, want int, args ...string) map[string]any {
	t.Helper()
	var out, errb bytes.Buffer
	if code := importSessionsMain(args, nil, &out, &errb); code != want || (code != 0) != (errb.Len() > 0) {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var v map[string]any
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err, out.String())
	}
	return v
}

func counts(v map[string]any) map[string]any { return v["counts"].(map[string]any) }

func TestImportSessionsDryRunCallsNoModel(t *testing.T) {
	projects, srv := importFake(t)
	work := t.TempDir()
	writeClaudeSession(t, projects, "-p1", "s1", work, "그거 운영에 바로 올리면 안 돼, 스테이징 먼저", "네 알겠습니다", "다음엔 꼭 확인해", "확인하겠습니다")
	ignored := t.TempDir()
	os.WriteFile(filepath.Join(ignored, ".arkism-ignore"), nil, 0o600)
	writeClaudeSession(t, projects, "-p2", "s2", ignored, "비밀 프로젝트 이야기", "응", "더 이야기", "응")
	writeClaudeSession(t, projects, "-p3", "s3", work, "한 줄만")
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		t.Fatal("dry run called the model")
		return nil, nil
	}
	v := runImport(t, "--dry-run")
	c := counts(v)
	if c["found"] != 3.0 || c["to_read"] != 1.0 || c["ignored"] != 1.0 || c["too_short"] != 1.0 || v["mode"] != "dry_run" {
		t.Fatal(c)
	}
	for _, p := range srv.posts {
		if d, _ := p.Get("dry_run"); d != true {
			t.Fatal("dry run wrote")
		}
	}
	if _, err := os.Stat(siLedgerFile()); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the ledger")
	}
	capAgentOff = func(string) bool { return true }
	if c = counts(runImport(t)); c["ignored"] != 3.0 || c["to_read"] != 0.0 {
		t.Fatal("read the sessions of an agent that is off", c)
	}
}

func TestImportSessionsRunIsResumableAndIdempotent(t *testing.T) {
	projects, srv := importFake(t)
	work := t.TempDir()
	writeClaudeSession(t, projects, "-p1", "s1", work,
		"그거 운영에 바로 올리면 안 돼, 스테이징 먼저 <private>비번 hunter2</private>", "네", "앞으로 기본 브랜치는 main으로 해", "알겠습니다")
	calls := 0
	var sawLog string
	llm = func(system, user, _ string, _ time.Duration, _ string, key string) (any, error) {
		calls++
		sawLog = user
		if !strings.Contains(system, "CANDIDATES") || key != "candidates" {
			t.Fatal("prompt")
		}
		return []any{
			map[string]any{"kind": "lesson", "subject": "deploy", "text": "배포 전에는 스테이징에서 먼저 확인한다.", "message": 0, "quote": "운영에 바로 올리면 안 돼", "reason": "user objected"},
			map[string]any{"kind": "decision", "subject": "git", "text": "기본 브랜치는 main.", "message": 2, "quote": "기본 브랜치는 main으로"},
			map[string]any{"kind": "decision", "subject": "x", "text": "지어낸 것", "message": 2, "quote": "없는 문장"},
			map[string]any{"kind": "lesson", "subject": "x", "text": "범위 밖", "message": 99, "quote": "네"},
			map[string]any{"kind": "memory", "subject": "x", "text": "모르는 종류", "message": 1, "quote": "네"},
		}, nil
	}
	v := runImport(t, "--run")
	if strings.Contains(sawLog, "hunter2") || !strings.Contains(sawLog, "[#0] 사용자:") {
		t.Fatal("log sent to the model", sawLog)
	}
	sessions := v["sessions"].([]any)
	s0 := sessions[0].(map[string]any)
	if s0["candidates"] != 2.0 || s0["status"] != "imported" || s0["stored"] != 2.0 {
		t.Fatal(s0)
	}
	// The sent body: stable hashed id, original times, citations.
	last := srv.posts[len(srv.posts)-1]
	sess := field(last, "sessions").([]any)[0].(host.Obj)
	id := str(field(sess, "id"))
	if id != siSessionID("claude_code", "s1") || !strings.HasPrefix(str(field(sess, "ended_at")), "2026-03-01T10:03:00") ||
		!strings.HasPrefix(str(field(sess, "started_at")), "2026-03-01T10:00:00") {
		t.Fatal("session body", sess)
	}
	cand := field(sess, "candidates").([]any)[0].(host.Obj)
	if field(cand, "quote") != "운영에 바로 올리면 안 돼" || field(cand, "message") != 0 {
		t.Fatal("citation", cand)
	}
	info, err := os.Stat(siLedgerFile())
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatal("ledger", err)
	}
	// Re-run: the ledger skips it, no model call.
	again := runImport(t, "--run")
	if calls != 1 || counts(again)["already_imported"] != 1.0 {
		t.Fatal("re-run read the session again", calls, counts(again))
	}
	// A lost ledger is still harmless: the server says already_imported.
	os.Remove(siLedgerFile())
	runImport(t, "--run")
	if len(srv.imported) != 1 {
		t.Fatal("duplicated on the server")
	}
}

func TestImportSessionsFailureIsRetried(t *testing.T) {
	projects, _ := importFake(t)
	for _, sid := range []string{"s1", "s2", "s3"} {
		writeClaudeSession(t, projects, "-p1", sid, t.TempDir(), "하나", "둘", "셋", "넷")
	}
	calls, code := 0, "extractor_missing"
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		calls++
		if code == "" {
			return []any{}, nil
		}
		return nil, runtimeErr(code)
	}
	entry := func() siEntry {
		t.Helper()
		l, err := siLoadLedger()
		if err != nil {
			t.Fatal(err)
		}
		return l.Sessions[siSessionID("claude_code", "s1")]
	}
	// The model is away: the run says so, tries two sessions, and no session comes nearer to being given up.
	for range siMaxAttempts + 1 {
		calls = 0
		v := runImportExit(t, 1, "--run")
		f := v["failures"].([]any)
		if c := counts(v); c["failed"] != 2.0 || c["left_for_next_run"] != 1.0 || calls != 2 || len(f) != 2 || f[0].(map[string]any)["error"] != code {
			t.Fatal(v, calls)
		}
	}
	if e := entry(); e.Status != "failed" || e.Attempts != 0 {
		t.Fatal(e)
	}
	// An answer the session itself spoils is given up after five tries, by name and not as imported.
	code = "extractor_no_json"
	for range siMaxAttempts {
		runImportExit(t, 1, "--run")
	}
	calls = 0
	v := runImport(t, "--run")
	f := v["failures"].([]any)
	if c := counts(v); c["gave_up"] != 3.0 || c["already_imported"] != nil || calls != 0 || len(f) != 3 || f[0].(map[string]any)["error"] != code {
		t.Fatal(v, calls)
	}
	// A run that gave up on an outage, as older versions did, reads the session again; --retry reads all.
	l, _ := siLoadLedger()
	for id, e := range l.Sessions {
		if id == siSessionID("claude_code", "s1") {
			e.Error = "503"
			l.Sessions[id] = e
		}
	}
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	code = ""
	if v = runImport(t, "--run"); calls != 1 || counts(v)["gave_up"] != 2.0 || entry().Status != "done" {
		t.Fatal(v, calls)
	}
	if v = runImport(t, "--run", "--retry"); calls != 3 || counts(v)["gave_up"] != nil || len(v["failures"].([]any)) != 0 {
		t.Fatal(v, calls)
	}
}

// Two sessions the model never answers for are given up in the end and do not hold up the ones after them.
func TestImportSessionsGoesPastSessionsThatAlwaysFail(t *testing.T) {
	for name, cause := range map[string]error{"refused": runtimeErr("extractor_exit_1"), "timeout": errTimeoutExpired} {
		t.Run(name, func(t *testing.T) {
			projects, srv := importFake(t)
			ended := time.Now().Add(-48 * time.Hour)
			for i, sid := range []string{"bad1", "bad2", "good"} { // the oldest is read first
				path := writeClaudeSession(t, projects, "-p1", sid, t.TempDir(), sid+" 하나", "둘", "셋", "넷")
				os.Chtimes(path, ended.Add(time.Duration(i)*time.Minute), ended.Add(time.Duration(i)*time.Minute))
			}
			calls := map[string]int{}
			llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) {
				for _, sid := range []string{"bad1", "bad2"} {
					if strings.Contains(user, sid) {
						calls[sid]++
						return nil, cause
					}
				}
				calls["good"]++
				return []any{map[string]any{"kind": "lesson", "subject": "d", "text": "운영 전 스테이징.", "message": 0, "quote": "good 하나"}}, nil
			}
			for range 2 {
				importSessionsMain([]string{"--run"}, nil, io.Discard, io.Discard)
			}
			if calls["good"] != 1 || !srv.imported[siSessionID("claude_code", "good")] {
				t.Fatal("a session that fails keeps the others from being read", calls)
			}
			for range siMaxAttempts - 2 {
				importSessionsMain([]string{"--run"}, nil, io.Discard, io.Discard)
			}
			c := counts(runImport(t, "--run"))
			if c["gave_up"] != 2.0 || calls["bad1"] != siMaxAttempts || calls["bad2"] != siMaxAttempts || calls["good"] != 1 {
				t.Fatal(c, calls)
			}
		})
	}
}

// An import looks for lessons, so it uses the model that writes them unless its own is named.
func TestImportSessionsUsesTheLessonsModel(t *testing.T) {
	projects, srv := importFake(t)
	keep := reflectModel
	t.Cleanup(func() { reflectModel = keep })
	reflectModel = "openai-compatible:one"
	var used []string
	llm = func(_, _, model string, _ time.Duration, _, _ string) (any, error) {
		used = append(used, model)
		return []any{map[string]any{"kind": "lesson", "subject": "d", "text": "운영 전 스테이징.", "message": 0, "quote": "운영에 바로"}}, nil
	}
	for i, want := range []string{"openai-compatible:one", "haiku"} {
		writeClaudeSession(t, projects, "-p1", "s"+want[:1], t.TempDir(), "운영에 바로 올리지 마", "네", "알겠지?", "네")
		runImport(t, "--run")
		if len(used) != i+1 || used[i] != want {
			t.Fatal(used)
		}
		t.Setenv("ARKISM_IMPORT_MODEL", "haiku")
	}
	for i, want := range []string{"openai-compatible:one", "claude-haiku"} {
		if got := field(field(srv.posts[i], "generator").(host.Obj), "model"); got != want {
			t.Fatal(got)
		}
	}
}

func TestImportSessionsTailSnapshot(t *testing.T) {
	keep := siMaxChars
	t.Cleanup(func() { siMaxChars = keep })
	siMaxChars = 40
	lines := []string{"사용자: 아주 오래된 첫 메시지입니다", "AI: 답", "사용자: 마지막 교정", "AI: 네"}
	kept, offset, log := siLog(lines)
	if offset == 0 || len(kept) == len(lines) || !strings.Contains(log, "생략") || !strings.Contains(log, "[#3] AI: 네") {
		t.Fatal(offset, log)
	}
	// A citation into the dropped head is refused.
	padded := append(make([]string, offset), kept...)
	got := siCheck([]any{map[string]any{"kind": "lesson", "text": "x", "message": 0, "quote": "첫 메시지"}}, padded, offset)
	if len(got) != 0 {
		t.Fatal("cited a message the model never saw", got)
	}
}

func TestImportSessionsArgs(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"--run", "--dry-run"}, {"--run", "--extract"}, {"--since", "어제"}, {"extra"}, {"--limit", "0"}} {
		if importSessionsMain(args, nil, &out, &errb) != 2 {
			t.Fatal("accepted", args)
		}
	}
	if _, err := siSince("2026-01-31"); err != nil {
		t.Fatal(err)
	}
}

func TestImportSessionsExtractPreviewStoresNothing(t *testing.T) {
	projects, srv := importFake(t)
	writeClaudeSession(t, projects, "-p1", "s1", t.TempDir(), "운영에 바로 올리지 마", "네", "알겠지?", "네")
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		return []any{map[string]any{"kind": "lesson", "subject": "d", "text": "운영 전 스테이징.", "message": 0, "quote": "운영에 바로"}}, nil
	}
	v := runImport(t, "--dry-run", "--extract")
	s0 := v["sessions"].([]any)[0].(map[string]any)
	if v["mode"] != "dry_run_extract" || s0["status"] != "would_import" || len(s0["proposals"].([]any)) != 1 || len(srv.imported) != 0 {
		t.Fatal(v)
	}
	if _, err := os.Stat(siLedgerFile()); !os.IsNotExist(err) {
		t.Fatal("preview wrote the ledger")
	}
}
