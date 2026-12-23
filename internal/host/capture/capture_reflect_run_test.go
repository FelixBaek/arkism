package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

// reflectDirs points every agent log root at empty temp folders; the returned folder is the
// Claude projects root.
func reflectDirs(t *testing.T) string {
	t.Helper()
	p, c, z := capProjects, capCodexSessions, capZcodeDB
	t.Cleanup(func() { capProjects, capCodexSessions, capZcodeDB = p, c, z })
	capProjects, capCodexSessions, capZcodeDB = t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "none.sqlite")
	capAgentOff = func(string) bool { return false }
	return capProjects
}

func writeSession(t *testing.T, projects, sid string, rows ...string) string {
	t.Helper()
	dir := filepath.Join(projects, "-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func appendRows(t *testing.T, path string, rows ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(rows, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

func readReflectState(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(capState, "reflect.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}
	} else if err != nil {
		t.Fatal(err)
	}
	return mustLoad(t, string(raw))
}

const (
	userRow = `{"type": "user", "entrypoint": "cli", "message": {"content": "%s"}}`
	aiRow   = `{"type": "assistant", "message": {"content": [{"type": "text", "text": "%s"}]}}`
)

func row(format, text string) string { return strings.Replace(format, "%s", text, 1) }

// reflectServer answers the lesson listings and candidate reads reflectRun makes, and records posts.
func reflectServer(t *testing.T) *[]string {
	t.Helper()
	var posts []string
	capGet = func(path string, _ time.Duration) (map[string]any, error) {
		switch {
		case strings.HasPrefix(path, "/v1/memories?"):
			return mustLoad(t, `{"items": [{"id": "m1", "status": "active", "text": "배포 전에 확인한다"}]}`), nil
		case strings.HasPrefix(path, "/v1/memory_candidates?") && strings.Contains(path, "kind=lesson"):
			return mustLoad(t, `{"items": [{"id": "c1", "status": "candidate"}]}`), nil
		case strings.HasPrefix(path, "/v1/memory_candidates?"):
			return map[string]any{"items": []any{}}, nil // aiReview: nothing waiting
		}
		return map[string]any{"revision": 1, "status": "candidate"}, nil
	}
	capPost = func(path string, body any, _ time.Duration) (map[string]any, error) {
		posts = append(posts, path+" "+host.MustDumps(body, host.DumpOpts{NoASCII: true}))
		if path == "/v1/capture" {
			return mustLoad(t, `{"items": [{"status": "candidate", "reason": "review_required", "candidate_id": "n1"}]}`), nil
		}
		return map[string]any{}, nil
	}
	return &posts
}

func TestCaptureReflectRunReadsEachSessionOnceAndRemembersHowFar(t *testing.T) {
	capFake(t)
	projects := reflectDirs(t)
	posts := reflectServer(t)
	path := writeSession(t, projects, "s1", row(userRow, "테스트 안 돌렸잖아"), row(aiRow, "죄송합니다"), row(userRow, "다시 해"))
	// an old session never seen before is outside the window and is not read
	old := writeSession(t, projects, "s0", row(userRow, "옛날 일"), row(userRow, "또 옛날 일"))
	touch(t, old, timeNow()-reflectWindow-60)
	var prompts []string
	llm = func(_, user, model string, _ time.Duration, _, key string) (any, error) {
		prompts = append(prompts, user)
		if model != reflectModel || key != "claims" {
			t.Fatal(model, key)
		}
		return []any{map[string]any{"subject": "검증", "text": "완료 전에 테스트를 돌린다.", "quote": "테스트 안 돌렸잖아", "action": "new"}}, nil
	}
	if err := reflectRun(false, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 {
		t.Fatal(prompts)
	}
	if !strings.Contains(prompts[0], "EXISTING LESSONS:\nA m1: 배포 전에 확인한다\nC c1: \n") ||
		!strings.HasSuffix(prompts[0], "SESSION LOG:\n사용자: 테스트 안 돌렸잖아\nAI: 죄송합니다\n사용자: 다시 해") {
		t.Fatal(prompts[0])
	}
	info, _ := os.Stat(path)
	state := readReflectState(t)
	if n, _ := num(state[path]); int64(n) != info.Size() || len(state) != 1 {
		t.Fatal(state)
	}
	// the user's objection waits for a person with its risk call; nothing is approved or put on trial
	var capture string
	for _, p := range *posts {
		if strings.Contains(p, "/review") {
			t.Fatal(p)
		}
		if strings.HasPrefix(p, "/v1/capture ") {
			capture = p
		}
	}
	if !strings.Contains(capture, `"claude-code:s1:reflect:`) || !strings.Contains(capture, `"risk": "medium"`) || len(trialState()) != 0 {
		t.Fatal(*posts, trialState())
	}

	// nothing new: no model call
	if err := reflectRun(false, &bytes.Buffer{}); err != nil || len(prompts) != 1 {
		t.Fatal(err, prompts)
	}
	// one more user line is too little: the offset stays where it was so the line is read again
	appendRows(t, path, row(userRow, "그리고"))
	if err := reflectRun(false, &bytes.Buffer{}); err != nil || len(prompts) != 1 {
		t.Fatal(err, prompts)
	}
	if n, _ := num(readReflectState(t)[path]); int64(n) != info.Size() {
		t.Fatal(readReflectState(t))
	}
	appendRows(t, path, row(userRow, "아직도 틀렸어"))
	if err := reflectRun(false, &bytes.Buffer{}); err != nil || len(prompts) != 2 {
		t.Fatal(err, prompts)
	}
	if !strings.HasSuffix(prompts[1], "SESSION LOG:\n사용자: 그리고\n사용자: 아직도 틀렸어") {
		t.Fatal(prompts[1])
	}
}

func TestCaptureReflectRunSkipsHeadlessAndKeepsGoingPastAFailure(t *testing.T) {
	capFake(t)
	projects := reflectDirs(t)
	reflectServer(t)
	headless := writeSession(t, projects, "a-headless", `{"type": "user", "entrypoint": "sdk-cli", "message": {"content": "너는 요약기다"}}`,
		`{"type": "user", "entrypoint": "sdk-cli", "message": {"content": "요약해"}}`)
	broken := writeSession(t, projects, "b-broken", row(userRow, "하나"), row(userRow, "둘"))
	young := writeSession(t, projects, "c-young", row(userRow, "처음"))
	var events []string
	metric = func(kvs ...host.KV) {
		for _, e := range kvs {
			if e.Key == "event" {
				events = append(events, str(e.Value))
			}
		}
	}
	calls := 0
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		calls++
		return nil, runtimeErr("extractor_exit_1")
	}
	if err := reflectRun(false, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	state := readReflectState(t)
	info, _ := os.Stat(headless)
	if n, _ := num(state[headless]); int64(n) != info.Size() || calls != 1 {
		t.Fatal(state, calls)
	}
	for _, unread := range []string{broken, young} { // known, so a later run reads them: the failed one again, the short one when it grows
		if n, has := state[unread]; !has || n != json.Number("0") {
			t.Fatal(state)
		}
	}
	found := false
	for _, e := range events {
		found = found || e == "reflection_failure"
	}
	if !found {
		t.Fatal(events)
	}
}

// A run that fails, or that comes late because the computer was off, loses no session.
func TestCaptureReflectReadsASessionAfterAFailedRun(t *testing.T) {
	capFake(t)
	projects := reflectDirs(t)
	reflectServer(t)
	get, start := capGet, timeNow()
	read, answer := map[string]int{}, error(nil)
	llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) {
		_, user, _ = strings.Cut(user, "SESSION LOG:\n사용자: ")
		read[strings.Fields(user)[0]]++
		return []any{}, answer
	}
	session := func(name string, at float64) {
		t.Helper()
		touch(t, writeSession(t, projects, name, row(userRow, name+" 하나"), row(userRow, "둘")), at)
	}
	// runAt is a run at a time in seconds from the start, which the state file then carries.
	runAt := func(at float64) error {
		t.Helper()
		timeNow = func() float64 { return start + at }
		defer touch(t, filepath.Join(capState, "reflect.json"), start+at)
		return reflectRun(false, &bytes.Buffer{})
	}
	const hour = 3600
	session("a-model", start-hour)
	answer = runtimeErr("extractor_no_json")
	if err := runAt(0); err != nil || read["a-model"] != 1 {
		t.Fatal(err, read)
	}
	session("b-server", start+hour)
	capGet = func(string, time.Duration) (map[string]any, error) { return nil, &host.HTTPError{Code: 503} }
	if err := runAt(3 * hour); err == nil {
		t.Fatal("the server is away")
	}
	capGet, answer = get, nil
	session("c-off", start+4*hour) // then the computer sleeps for a day
	if err := runAt(28 * hour); err != nil || !reflect.DeepEqual(read, map[string]int{"a-model": 2, "b-server": 1, "c-off": 1}) {
		t.Fatal(err, read)
	}
	if err := runAt(31 * hour); err != nil || len(read) != 3 || read["a-model"] != 2 {
		t.Fatal("a finished session was read again", err, read)
	}
	// a session that never succeeds is given up after a week
	session("d-bad", start+31*hour)
	answer = runtimeErr("extractor_no_json")
	for _, at := range []float64{32 * hour, 100 * hour, 31*hour + reflectKeep + 1, 31*hour + reflectKeep + hour} {
		if err := runAt(at); err != nil {
			t.Fatal(err)
		}
	}
	if read["d-bad"] != 2 {
		t.Fatal(read)
	}
	// with the model away the rest of the sessions wait for the next run
	for _, name := range []string{"e1", "e2", "e3"} {
		session(name, start+31*hour+reflectKeep+2*hour)
	}
	answer = runtimeErr("extractor_missing")
	if err := runAt(31*hour + reflectKeep + 3*hour); err != nil || read["e2"] != 1 || read["e3"] != 0 {
		t.Fatal(err, read)
	}
}

// Two sessions the model never answers for do not keep the ones after them from being read.
func TestCaptureReflectReadsPastSessionsThatAlwaysFail(t *testing.T) {
	for name, cause := range map[string]error{"refused": runtimeErr("extractor_exit_1"), "timeout": errTimeoutExpired} {
		t.Run(name, func(t *testing.T) {
			capFake(t)
			projects, start := reflectDirs(t), timeNow()
			reflectServer(t)
			read := map[string]int{}
			llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) {
				_, user, _ = strings.Cut(user, "SESSION LOG:\n사용자: ")
				sid, _, _ := strings.Cut(user, " ")
				if read[sid]++; strings.HasSuffix(sid, "bad") {
					return nil, cause
				}
				return []any{}, nil
			}
			var bad string
			for _, sid := range []string{"a-bad", "b-bad", "c-good", "d-good"} {
				path := writeSession(t, projects, sid, row(userRow, sid+" 하나"), row(userRow, "둘"))
				touch(t, path, start)
				if sid == "b-bad" {
					bad = path
				}
			}
			run := func(at float64) {
				t.Helper()
				timeNow = func() float64 { return start + at*3600 }
				if err := reflectRun(false, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
			}
			for n := range 2 {
				run(float64(3 * n))
			}
			if read["c-good"] != 1 || read["d-good"] != 1 {
				t.Fatal("a session that fails keeps the others from being read", read)
			}
			for n := range 2 * capMaxAttempts {
				run(float64(3 * (n + 2)))
			}
			if want := map[string]int{"a-bad": capMaxAttempts, "b-bad": capMaxAttempts, "c-good": 1, "d-good": 1}; !reflect.DeepEqual(read, want) {
				t.Fatal(read)
			}
			// What is typed there afterwards is read on its own.
			appendRows(t, bad, row(userRow, "e-good 하나"), row(userRow, "둘"))
			touch(t, bad, timeNow())
			if run(40); read["e-good"] != 1 || read["b-bad"] != capMaxAttempts {
				t.Fatal(read)
			}
		})
	}
}

func TestCaptureReflectLeavesOutChatsWhileCaptureIsOff(t *testing.T) {
	dir := capFake(t)
	projects := reflectDirs(t)
	reflectServer(t)
	settings, work := filepath.Join(dir, "capture.json"), filepath.Join(dir, "secret")
	os.MkdirAll(work, 0o755)
	at := time.Now().Add(-time.Hour)
	next := func() time.Time { // everything below happens a minute after what is above it
		at = at.Add(time.Minute)
		timeNow = func() float64 { return float64(at.Unix()) }
		return at
	}
	row := func(folder, text string) string {
		return dumps(host.Obj{{Key: "type", Value: "user"}, {Key: "entrypoint", Value: "cli"}, {Key: "timestamp", Value: next().UTC().Format(time.RFC3339Nano)}, {Key: "cwd", Value: folder}, {Key: "message", Value: host.Obj{{Key: "content", Value: text}}}})
	}
	var sent string
	llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) { sent += user; return []any{}, nil }
	run := func() {
		t.Helper()
		if err := reflectRun(false, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	noteCaptureSettings("", next()) // Arkism was here before any of it
	excluded := writeSession(t, projects, "excluded", row(work, "비밀 하나"), row(work, "비밀 둘"))
	open := writeSession(t, projects, "open", row(dir, "말 하나"), row(dir, "말 둘"))
	capZcodeDB = filepath.Join(dir, "zcode.sqlite")
	db, err := sqlite.Open(capZcodeDB)
	if err != nil {
		t.Fatal(err)
	}
	data := `{"role":"user","semantics":{"origin":"real_user"}}`
	err = db.Exec(`CREATE TABLE session (id, time_updated, task_type, parent_id, directory); CREATE TABLE message (id, session_id, sequence, data); CREATE TABLE part (message_id, sequence, data);
		INSERT INTO session VALUES ('z', ` + strconv.FormatInt(int64(timeNow()*1000), 10) + `, 'interactive', NULL, '` + work + `');
		INSERT INTO message VALUES ('m1', 'z', 0, '` + data + `'), ('m2', 'z', 1, '` + data + `');
		INSERT INTO part VALUES ('m1', 0, '{"type":"text","text":"비밀 셋"}'), ('m2', 0, '{"type":"text","text":"비밀 넷"}')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, settings, `{"exclude":["`+filepath.ToSlash(work)+`"]}`, next())
	run()
	if !strings.Contains(sent, "말 둘") || strings.Contains(sent, "비밀") {
		t.Fatal(sent)
	}
	appendRows(t, open, row(dir, "앞 하나"), row(dir, "앞 둘")) // typed before the pause: read after it
	writeAt(t, settings, `{"paused":true}`, next())
	appendRows(t, open, row(dir, "비밀 다섯"), row(dir, "비밀 여섯"))
	run()
	if strings.Contains(sent, "앞 둘") {
		t.Fatal("read while paused", sent)
	}
	writeAt(t, settings, `{}`, next())
	run()
	if !strings.Contains(sent, "앞 둘") {
		t.Fatal("what was typed before the pause was lost", sent)
	}
	loadSpaceConfig = func() (map[string]any, error) { return map[string]any{"extraction_enabled": false}, nil }
	appendRows(t, open, row(dir, "비밀 일곱"), row(dir, "비밀 여덟"))
	run()
	loadSpaceConfig = func() (map[string]any, error) { return map[string]any{"extraction_enabled": true}, nil }
	capAgentOff = func(string) bool { return true }
	next()
	run()
	appendRows(t, open, row(dir, "비밀 아홉"), row(dir, "비밀 열"))
	next()
	run()
	capAgentOff = func(string) bool { return false }
	next()
	run()
	appendRows(t, open, row(dir, "뒤 하나"), row(dir, "뒤 둘"))
	appendRows(t, excluded, row(dir, "뒤 셋"), row(dir, "뒤 넷"))
	run()
	if !strings.Contains(sent, "뒤 둘") || !strings.Contains(sent, "뒤 넷") || strings.Contains(sent, "비밀") {
		t.Fatal(sent)
	}
}

func TestCaptureReflectDryRunPrintsLessonsAndWritesNothing(t *testing.T) {
	capFake(t)
	projects := reflectDirs(t)
	posts := reflectServer(t)
	writeSession(t, projects, "s1", row(userRow, "또 그 경로 틀렸어"), row(userRow, "확인해"))
	llm = func(string, string, string, time.Duration, string, string) (any, error) {
		return []any{map[string]any{"subject": "경로", "text": "경로를 먼저 확인한다.", "quote": "또 그 경로 틀렸어", "action": "replace", "target_id": "m1"},
			map[string]any{"subject": "추측", "text": "없는 인용.", "quote": "그런 말 없음", "action": "new"}}, nil
	}
	var out bytes.Buffer
	if err := reflectRun(true, &out); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err, out.String())
	}
	ls := got["lessons"].([]any)
	if got["origin"] != "claude_code" || got["session"] != "s1" || len(ls) != 1 {
		t.Fatal(got)
	}
	l := ls[0].(map[string]any)
	if l["action"] != "replace" || l["target"] != "m1" || l["from_user"] != true {
		t.Fatal(l)
	}
	if len(*posts) != 0 || len(readReflectState(t)) != 0 {
		t.Fatal(*posts, readReflectState(t))
	}
}

func TestCaptureReflectRunBusyLockAndBadStateAndServerErrors(t *testing.T) {
	capFake(t)
	reflectDirs(t)
	capGet = func(string, time.Duration) (map[string]any, error) { t.Fatal("read while locked"); return nil, nil }
	lock, err := lockFile(filepath.Join(capState, "reflect.lock"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := reflectRun(false, &bytes.Buffer{}); err != nil { // another run holds it: nothing to do
		t.Fatal(err)
	}
	lock.Close()

	os.WriteFile(filepath.Join(capState, "reflect.json"), []byte("{torn"), 0o600)
	if err := reflectRun(false, &bytes.Buffer{}); err == nil {
		t.Fatal("torn state accepted")
	}
	os.WriteFile(filepath.Join(capState, "reflect.json"), []byte("[]"), 0o600) // not an object: start over
	capGet = func(string, time.Duration) (map[string]any, error) { return nil, &host.HTTPError{Code: 500} }
	if err := reflectRun(false, &bytes.Buffer{}); host.HTTPCode(err) != 500 {
		t.Fatal(err)
	}
}

func TestCaptureChatsListsEveryAgent(t *testing.T) {
	capFake(t)
	projects := reflectDirs(t)
	claude := writeSession(t, projects, "cs", row(userRow, "안녕"))
	day := filepath.Join(capCodexSessions, "2026", "10", "15")
	os.MkdirAll(day, 0o700)
	codex := filepath.Join(day, "rollout-x.jsonl")
	os.WriteFile(codex, []byte(`{"type": "session_meta", "payload": {"originator": "codex-tui"}}`+"\n"), 0o600)
	capZcodeDB = filepath.Join(t.TempDir(), "z.sqlite")
	db, err := sqlite.Open(capZcodeDB)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Exec(`CREATE TABLE session (id, time_updated, task_type, parent_id); CREATE TABLE message (id, session_id, sequence, data);
		CREATE TABLE part (id, message_id, sequence, data);
		INSERT INTO session VALUES ('zs', 1760000000000, 'interactive', NULL), ('sub', 1, 'interactive', 'zs'), ('bg', 1, 'background', NULL);
		INSERT INTO message VALUES ('m0', 'zs', 0, '{"role": "user", "semantics": {"origin": "real_user"}}'), ('m1', 'zs', 4, '{"role": "user"}'),
			('s0', 'sub', 0, '{}'), ('b0', 'bg', 0, '{}');
		INSERT INTO part VALUES ('p0', 'm0', 0, '{"type": "text", "text": "이거 해줘"}');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	all, err := chats()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, c := range all {
		keys = append(keys, c.origin+"="+c.key)
	}
	if !reflect.DeepEqual(keys, []string{"claude_code=" + claude, "codex=" + codex, "zcode=zcode:zs"}) {
		t.Fatal(keys)
	}
	z := all[2]
	if z.sid != "zs" || z.size != 5 || z.mtime != 1760000000 {
		t.Fatal(z)
	}
	if r, err := z.read(0, nil); err != nil || !reflect.DeepEqual(r.lines, []string{"사용자: 이거 해줘"}) || r.end != 5 {
		t.Fatal(r, err)
	}
	if all[1].sid != "rollout-x" {
		t.Fatal(all[1])
	}
}

func TestCaptureTailKeepsTheLastWholeLinesThatFit(t *testing.T) {
	lines := []string{"aaaa", "bb", "c"}
	for limit, want := range map[int][]string{100: lines, 5: {"bb", "c"}, 4: {"c"}, 1: {}, 2: {"c"}} {
		if got := tail(lines, limit); !reflect.DeepEqual(append([]string{}, got...), want) {
			t.Fatal(limit, got)
		}
	}
}

func TestCaptureToolErrorJoinsTextBlocks(t *testing.T) {
	got := toolError(map[string]any{"content": []any{map[string]any{"text": " exit 1 "}, map[string]any{"type": "image"}, "skip"}})
	if got != "도구 실패: exit 1" {
		t.Fatalf("%q", got)
	}
	if got := toolError(map[string]any{"content": 3}); got != "도구 실패: " {
		t.Fatalf("%q", got)
	}
	if _, _, err := userLines(5); err == nil {
		t.Fatal("number content accepted")
	}
	if lines, n, err := userLines(nil); err != nil || lines != nil || n != 0 {
		t.Fatal(lines, n, err)
	}
}

// With the session processor on, reflect still asks the reviewer about waiting candidates (the review
// screen's AI advice came from nowhere else).
func TestCaptureReflectWithSessionProcessorClassifiesWaiting(t *testing.T) {
	capFake(t)
	reflectDirs(t)
	reflectServer(t)
	t.Setenv("ARKISM_SESSION_PROCESSOR", "1")
	t.Setenv("ARKISM_HARNESS_TOKEN_FILE", filepath.Join(t.TempDir(), "harness.token"))
	t.Setenv("ARKISM_SHARED_AUDIENCE_SCOPE", "")
	keep := host.TokenFile
	t.Cleanup(func() { host.TokenFile = keep })
	get := capGet
	var listed []string
	capGet = func(path string, d time.Duration) (map[string]any, error) {
		if strings.Contains(path, "status=candidate") || strings.Contains(path, "status=conflicted") {
			listed = append(listed, path)
		}
		return get(path, d)
	}
	var stderr bytes.Buffer
	if code := captureMain([]string{"reflect"}, nil, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if len(listed) != 2 {
		t.Fatal(listed)
	}
}
