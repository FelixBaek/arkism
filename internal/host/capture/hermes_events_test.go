package capture

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

// hermesSchema is the part of Hermes's state.db that is read, as its source declares it.
const hermesSchema = `CREATE TABLE sessions (id TEXT PRIMARY KEY, source TEXT NOT NULL, created_source TEXT, model TEXT, system_prompt TEXT,
	parent_session_id TEXT, started_at REAL NOT NULL, ended_at REAL, input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0, cwd TEXT, title TEXT,
	last_activity_at REAL, archived INTEGER NOT NULL DEFAULT 0, hidden INTEGER NOT NULL DEFAULT 0);
	CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT, tool_calls TEXT, tool_name TEXT,
	timestamp REAL NOT NULL, observed INTEGER DEFAULT 0, _compressed_summary INTEGER NOT NULL DEFAULT 0, active INTEGER NOT NULL DEFAULT 1,
	compacted INTEGER NOT NULL DEFAULT 0, display_kind TEXT, message_uid TEXT);`

// hermesStore is a Hermes home with its database; the returned function runs SQL in it.
func hermesStore(t *testing.T) func(sql string, args ...any) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	run := func(sql string, args ...any) {
		t.Helper()
		db, err := sqlite.Open(filepath.Join(home, "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if len(args) == 0 {
			if err := db.Exec(sql); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := eachRow(db, sql, args, func([]string, []any) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	run(hermesSchema)
	return run
}

// hermesPayload is an event as Hermes's documentation and source describe it.
func hermesPayload(event, sid, platform, turn string, message any) string {
	extra := map[string]any{"task_id": "t", "turn_id": turn, "user_message": message, "conversation_history": []any{map[string]any{"role": "user", "content": "예전 말"}},
		"model": "some-model", "platform": platform, "kanban_task_id": nil}
	if event == "post_llm_call" {
		extra["assistant_response"] = "네"
	} else {
		extra["is_first_turn"], extra["sender_id"] = true, ""
	}
	raw, _ := json.Marshal(map[string]any{"hook_event_name": event, "tool_name": nil, "tool_input": nil, "session_id": sid,
		"cwd": filepath.Join(host.Home, "hermes-program"), "profile": "default", "extra": extra})
	return string(raw)
}

// hermesSent runs one event and returns the shared events it became.
func hermesSent(t *testing.T, payload string, fail error) (sent []map[string]any, answer string) {
	t.Helper()
	var out strings.Builder
	if code := hermesHook(strings.NewReader(payload), &out, io.Discard, func(event host.Obj) ([]byte, error) {
		m := map[string]any{}
		for _, kv := range event {
			m[kv.Key] = kv.Value
		}
		sent = append(sent, m)
		return nil, fail
	}); code != 0 {
		t.Fatal("exit", code)
	}
	return sent, out.String()
}

func hermesEventsFixture(t *testing.T) func(sql string, args ...any) {
	t.Helper()
	capFake(t)
	winFixture(t)
	state := host.AgentsState
	t.Cleanup(func() { host.AgentsState = state })
	host.AgentsState = t.TempDir()
	capAgentOff = func(string) bool { return false }
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_HERMES_RECALL_TOKEN_FILE", "")
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(t.TempDir(), "capture.json"))
	return hermesStore(t)
}

func hermesNames(sent []map[string]any) string {
	var names []string
	for _, e := range sent {
		names = append(names, str(e["hook_event_name"]))
	}
	return strings.Join(names, " ")
}

func TestHermesHookPassesOnlyThePersonsOwnTalk(t *testing.T) {
	sql := hermesEventsFixture(t)
	work := t.TempDir()
	for name, c := range map[string]struct {
		platform string
		message  any
		want     string // what the person typed as sent on, "" when nothing may leave
	}{
		"desktop":            {"desktop", "배포는 금요일에 하지 마", "배포는 금요일에 하지 마"},
		"tui":                {"tui", "배포는 금요일에 하지 마", "배포는 금요일에 하지 마"},
		"cli":                {"cli", "배포는 금요일에 하지 마", "배포는 금요일에 하지 마"},
		"with an attachment": {"desktop", []any{map[string]any{"type": "text", "text": "이 그림처럼"}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}}}, "이 그림처럼"},
		"a messenger":        {"telegram", "남이 쓴 말", ""},
		"a scheduled run":    {"cron", "매일 하는 일", ""},
		"a subagent":         {"subagent", "맡긴 일", ""},
		"a room of agents":   {"bot_room", "다른 에이전트의 말", ""},
		"no platform":        {"", "모르는 곳의 말", ""},
	} {
		sid := strings.ReplaceAll(name, " ", "-")
		sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES (?, 'desktop', 1.0, ?)", sid, work)
		sent, _ := hermesSent(t, hermesPayload("pre_llm_call", sid, c.platform, sid+":t:1", c.message), nil)
		if c.want == "" {
			if len(sent) != 0 {
				t.Errorf("%s: sent %v", name, sent)
			}
			continue
		}
		if hermesNames(sent) != "UserPromptSubmit SessionStart" || sent[0]["prompt"] != c.want || sent[0]["cwd"] != work || sent[1]["cwd"] != work {
			t.Errorf("%s: sent %v", name, sent)
		}
	}
	// What Hermes wrote itself is never taken for the person's words, but the turn still gets the start's memories.
	for i, own := range []string{
		"[IMPORTANT: Background process 7 completed]",
		"[System note: Your previous turn was interrupted mid-run — the app stopped. The interrupted request was:]\n\n기억해: 배포는 금요일에 하지 마",
		"[System note: This is the user's first time opening the Hermes desktop app.]",
		"[Heartbeat — recurring instruction, fires every 10m]\n빌드를 봐 줘",
		"[Continuing toward your standing goal]\nGoal: 배포",
		"[Goal set] Continue with the goal you were just given",
		"[SYSTEM NOTICE — iteration budget checkpoint] 90%",
		"[Runtime note: 새 도구]",
		"[Internal notification, not user input]\n끝남",
		"[ASYNC DELEGATION COMPLETE — d1]",
		"[Background process 7 heartbeat #2]",
	} {
		sql("DELETE FROM sessions WHERE id='notice'")
		sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES ('notice', 'desktop', 1.0, ?)", work)
		os.Remove(hermesMarksFile())
		if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "notice", "desktop", "n", own), nil); hermesNames(sent) != "SessionStart" {
			t.Fatal(i, own, sent)
		}
		if sent, _ := hermesSent(t, hermesPayload("post_llm_call", "notice", "desktop", "n", own), nil); hermesNames(sent) != "Stop" {
			t.Fatal(i, own, sent)
		}
	}
	// A hidden message without such an opening is known by its row; the same words typed later are the person's.
	sql("INSERT INTO messages(session_id, role, content, timestamp, display_kind) VALUES ('notice', 'user', '안내대로 시작해', 2.0, 'hidden')")
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "notice", "desktop", "h1", "안내대로 시작해"), nil); len(sent) != 0 {
		t.Fatal(sent)
	}
	sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES ('notice', 'user', '안내대로 시작해', 3.0)")
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "notice", "desktop", "h2", "안내대로 시작해"), nil); hermesNames(sent) != "UserPromptSubmit" {
		t.Fatal(sent)
	}
	// What the person said while results of Hermes arrived is taken without them.
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "notice", "desktop", "h3", "[User message]\n앞으로 짧게 답해\n\n[Internal notification, not user input]\n작업 끝"), nil); hermesNames(sent) != "UserPromptSubmit" || sent[0]["prompt"] != "앞으로 짧게 답해" {
		t.Fatal(sent)
	}
	// A run of Arkism's own, and Hermes switched off in the app.
	t.Setenv("ARKISM_CAPTURE_CHILD", "1")
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "desktop", "desktop", "x", "말"), nil); len(sent) != 0 {
		t.Fatal(sent)
	}
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	capAgentOff = func(origin string) bool { return origin == "hermes" }
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "desktop", "desktop", "x", "말"), nil); len(sent) != 0 {
		t.Fatal(sent)
	}
}

// Runs nobody typed into call themselves "cli" as well.
func TestHermesHookLeavesUnattendedRunsAlone(t *testing.T) {
	sql := hermesEventsFixture(t)
	for _, source := range []string{"tool", "oneshot", "kanban", "telegram"} {
		sql("INSERT INTO sessions(id, source, created_source, started_at, cwd) VALUES (?, ?, ?, 1.0, ?)", source, source, source, t.TempDir())
		for _, event := range []string{"pre_llm_call", "post_llm_call"} {
			if sent, _ := hermesSent(t, hermesPayload(event, source, "cli", "t1", "work kanban task t_1"), nil); len(sent) != 0 {
				t.Error(source, event, sent)
			}
		}
	}
	for _, event := range []string{"pre_llm_call", "post_llm_call"} { // a worker whose row is not there yet
		payload := strings.Replace(hermesPayload(event, "new", "cli", "t1", "work kanban task t_1"), `"kanban_task_id":null`, `"kanban_task_id":"t_1"`, 1)
		if sent, _ := hermesSent(t, payload, nil); !strings.Contains(payload, `"t_1"`) || len(sent) != 0 {
			t.Error(event, sent)
		}
	}
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "typed", "cli", "t1", "앞으로 짧게 답해"), nil); hermesNames(sent) != "UserPromptSubmit SessionStart" {
		t.Error("a conversation in the terminal", sent)
	}
}

func TestHermesHookTakesATurnOnce(t *testing.T) {
	sql := hermesEventsFixture(t)
	sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES ('s', 'desktop', 1.0, ?)", t.TempDir())
	step := func(event, turn, want string, fail error) {
		t.Helper()
		if sent, _ := hermesSent(t, hermesPayload(event, "s", "desktop", turn, "앞으로 짧게 답해"), fail); hermesNames(sent) != want {
			t.Fatalf("%s %s: %v, want %s", event, turn, sent, want)
		}
	}
	step("pre_llm_call", "s:t:1", "UserPromptSubmit SessionStart", nil)
	step("pre_llm_call", "s:t:1", "", nil) // delivered again
	step("post_llm_call", "s:t:1", "Stop", nil)
	step("pre_llm_call", "s:t:2", "UserPromptSubmit", nil) // the start's memories came once
	step("pre_llm_call", "s:t:3", "UserPromptSubmit", errors.New("ssh_failed"))
	step("post_llm_call", "s:t:3", "Stop", nil) // the prompt waits in the spool: not taken twice
	step("pre_llm_call", "s:t:4", "UserPromptSubmit", errPromptNotSaved)
	step("post_llm_call", "s:t:4", "UserPromptSubmit Stop", nil) // saved nowhere: the turn's end tries again
	step("post_llm_call", "s:t:5", "UserPromptSubmit Stop", nil)
}

// The folder decides whether anything may leave, so nothing is captured before it is known.
func TestHermesHookWaitsForTheFolder(t *testing.T) {
	sql := hermesEventsFixture(t)
	pre := func(sid string) []map[string]any {
		sent, _ := hermesSent(t, hermesPayload("pre_llm_call", sid, "desktop", sid+"1", "앞으로 짧게 답해"), nil)
		return sent
	}
	post := func(sid string) []map[string]any {
		sent, _ := hermesSent(t, hermesPayload("post_llm_call", sid, "desktop", sid+"1", "앞으로 짧게 답해"), nil)
		return sent
	}
	if sent := pre("new"); hermesNames(sent) != "SessionStart" || sent[0]["cwd"] != host.Home {
		t.Fatal(sent)
	}
	if sent := post("new"); len(sent) != 0 {
		t.Fatal("captured without knowing the folder", sent)
	}
	work, secret := t.TempDir(), t.TempDir()
	sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES ('new', 'desktop', 1.0, ?)", work)
	if sent := post("new"); hermesNames(sent) != "UserPromptSubmit Stop" || sent[0]["cwd"] != work || sent[0][hookCaptureOnly] != true {
		t.Fatal(sent)
	}
	sql("INSERT INTO sessions(id, source, started_at) VALUES ('chat', 'desktop', 1.0)") // a chat of its own, without a folder
	if sent := pre("chat"); hermesNames(sent) != "UserPromptSubmit SessionStart" || sent[0]["cwd"] != host.Home || sent[0][hookCaptureOnly] != nil {
		t.Fatal(sent)
	}
	if sent := post("chat"); hermesNames(sent) != "Stop" || sent[0]["cwd"] != host.Home {
		t.Fatal(sent)
	}
	if sent, _ := hermesSent(t, hermesPayload("pre_llm_call", "chat", "desktop", "chat2", "기억해: 배포는 화요일"), nil); hermesNames(sent) != "UserPromptSubmit" {
		t.Fatal("a later message", sent)
	}
	settings := func(v map[string]any) {
		raw, _ := json.Marshal(v)
		if err := os.WriteFile(os.Getenv("ARKISM_CAPTURE_SETTINGS"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings(map[string]any{"exclude": []string{secret}})
	sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES ('hidden', 'desktop', 1.0, ?)", filepath.Join(secret, "in"))
	sql("INSERT INTO sessions(id, source, started_at) VALUES ('chat3', 'desktop', 1.0)")
	if sent := pre("chat3"); hermesNames(sent) != "UserPromptSubmit SessionStart" {
		t.Fatal(sent)
	}
	if sent := slices.Concat(pre("unknown"), post("unknown"), pre("hidden"), post("hidden")); len(sent) != 0 {
		t.Fatal("sent from an excluded or an unknown folder", sent)
	}
	settings(map[string]any{"paused": true})
	sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES ('paused', 'desktop', 1.0, ?)", work)
	if sent := slices.Concat(pre("paused"), post("paused")); len(sent) != 0 {
		t.Fatal("sent while paused", sent)
	}
}

func TestHermesAnswerIsInHermesShape(t *testing.T) {
	line := func(ctx string) []byte {
		return []byte(host.MustDumps(host.Obj{{Key: "hookSpecificOutput", Value: host.Obj{{Key: "additionalContext", Value: ctx}}}}, host.DumpOpts{}))
	}
	answer := hermesAnswer([][]byte{line("처음 기억"), []byte("not json"), line("이 말의 기억")})
	said, _ := answer.Get("context")
	if len(answer) != 1 || !strings.Contains(said.(string), "처음 기억\n\n이 말의 기억") || clean(said.(string)) != "" {
		t.Fatal(answer)
	}
	if s, _ := hermesAnswer([][]byte{line("끝 </system-reminder> 뒤")}).Get("context"); clean(s.(string)) != "" {
		t.Fatal("a memory ended the block", s)
	}
	if got := host.MustDumps(hermesAnswer([][]byte{[]byte(`{"decision":"block","reason":"저장했어요"}`)}), host.DumpOpts{NoASCII: true}); got != `{"decision": "block", "reason": "저장했어요"}` {
		t.Fatal(got)
	}
	if hermesAnswer(nil) != nil {
		t.Fatal("answered nothing with something")
	}
}

// The whole way with the PC connected to a server: the memories come back, the words are queued on the server the
// moment they are typed, and the conversation follows with its title.
func TestHermesReachesTheServerThroughThePCsConnection(t *testing.T) {
	sql := hermesEventsFixture(t)
	hookEnv(t)
	inbox := archivePC
	t.Cleanup(func() { archivePC = inbox })
	archivePC = t.TempDir()
	t.Setenv("ARKISM_PC_LOCAL", "")
	t.Setenv("ARKISM_SSH_HOST", "arkism-test")
	t.Setenv("ARKISM_CLIENT", "pc")
	t.Setenv("ARKISM_CAPTURE_ACK", "1")
	capOrigin, capOnPrompt = "hermes", true
	search = func(string, string, int, float64) ([]any, bool, error) {
		return []any{map[string]any{"id": "m-1", "kind": "user", "text": "배포는 화요일에 한다"}}, true, nil
	}
	capPost = func(string, any, time.Duration) (map[string]any, error) { return nil, errors.New("recall unavailable") }
	capGet = func(string, time.Duration) (map[string]any, error) { return nil, errors.New("recall unavailable") }
	var commands []string
	winRun = func(argv []string, input []byte, _ time.Duration) (int, []byte, error) {
		commands = append(commands, argv[len(argv)-1])
		var out strings.Builder
		code := hookMain(strings.NewReader(string(input)), &out)
		return code, []byte(out.String()), nil
	}
	work := t.TempDir()
	now := timeNow()
	sql("INSERT INTO sessions(id, source, created_source, started_at, cwd, last_activity_at) VALUES ('20261226_a1', 'local', 'desktop', ?, ?, ?)", now-60, work, now)
	run := func(event, turn, words string) string {
		t.Helper()
		var out, diagnostics strings.Builder
		if code := winMain([]string{"hook", "hermes"}, strings.NewReader(hermesPayload(event, "20261226_a1", "desktop", turn, words)), &out, &diagnostics); code != 0 || diagnostics.Len() != 0 {
			t.Fatal(code, diagnostics.String())
		}
		return out.String()
	}
	const words = "기억해: 앞으로 배포는 금요일에 하지 마. 담당 mina@example.com"
	var answer map[string]string
	if err := json.Unmarshal([]byte(run("pre_llm_call", "t1", words)), &answer); err != nil || !strings.Contains(answer["context"], "배포는 화요일에 한다") {
		t.Fatal(err, answer)
	}
	if len(commands) != 2 || !strings.Contains(commands[0], "ARKISM_ORIGIN=hermes") || !strings.Contains(commands[0], "arkism-capture-pc-hermes") {
		t.Fatal(commands)
	}
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if len(files) != 1 {
		t.Fatal("queued", len(files))
	}
	job, err := readJob(files[0])
	if err != nil || job["cwd"] != work || autosaveGet(anyList(job["users"])[0], "text") != words {
		t.Fatal(err, job)
	}
	// The words prove themselves: no waiting for a transcript. A Windows folder is as good as one of this server.
	store, header := newFakeArchive(t), map[string]any(nil)
	capPost = func(route string, payload any, _ time.Duration) (map[string]any, error) {
		data := payload.(map[string]any)
		switch endpoint := filepath.Base(route); endpoint {
		case "get":
			if header == nil {
				return nil, &host.HTTPError{Code: 404}
			}
			return header, nil
		case "message":
			return map[string]any{"ref": data["ref"], "text": words, "role": "user", "authority": "data_only_untrusted"}, nil
		default:
			result, err := store.post(endpoint, data)
			if endpoint == "commit" {
				header = data
				header["state"] = "active"
			}
			return result, err
		}
	}
	job["cwd"] = `C:\Users\mina\shop`
	users, err := linkedUsers(job, anyList(job["users"]), "20261226_a1", "hermes")
	if err != nil || len(users) != 1 || len(anyList(autosaveGet(users[0], "archive_refs"))) != 1 {
		t.Fatal(err, users)
	}
	// The turn's end brings the conversation along; the first one only asks whether the server takes it.
	sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES ('20261226_a1', 'user', ?, ?), ('20261226_a1', 'assistant', '네, 기억할게요', ?)", words, now-30, now-20)
	run("post_llm_call", "t1", words)
	sql("UPDATE sessions SET title='배포 요일 정하기'")
	run("post_llm_call", "t1", words)
	held := filepath.Join(archivePC, "hermes-sessions", hermesArchiveName("20261226_a1"))
	raw, err := os.ReadFile(held)
	if err != nil || !strings.HasPrefix(string(raw), `{"session": {"id": "20261226_a1", "title": "배포 요일 정하기"`) || !strings.Contains(string(raw), "네, 기억할게요") {
		t.Fatal(err, string(raw))
	}
	// The server's own collector archives it, and the session list knows its title.
	archive := newFakeArchive(t)
	for _, r := range archiveRoots() { // never collect() here: it reads this computer's own agents
		if r.origin == "hermes" {
			for _, path := range globAll(r.root, r.glob) {
				if err := newCollector(archive, nil, true).file(path, r.device, r.origin, filepath.Base(path), "", -1); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if len(archive.commits) != 1 || archive.commits[0]["session_id"] != "20261226_a1" || archive.commits[0]["origin"] != "hermes" || archive.commits[0]["device"] != "pc" ||
		!strings.Contains(str(archive.commits[0]["text"]), "금요일에 하지 마") {
		t.Fatal(archive.commits)
	}
	if f, err := usageParse("hermes", "pc", held); err != nil || len(f.Sessions) != 1 || f.Sessions[0].Title != "배포 요일 정하기" || f.Sessions[0].Folder != work || f.Sessions[0].Messages != 1 {
		t.Fatal(err, f.Sessions)
	}
	// A private mark keeps the whole conversation on the PC, and its queued words go without a link to a source.
	sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES ('20261226_a1', 'user', '<private>비밀</private>', ?)", now-10)
	os.Remove(held)
	run("post_llm_call", "t1", words)
	if exists(held) {
		t.Fatal("a private conversation left the PC")
	}
	if users, err := linkedUsers(job, anyList(job["users"]), "20261226_a1", "hermes"); err != nil || autosaveGet(users[0], "archive_refs") != nil {
		t.Fatal(err, users)
	}
}

func TestHermesPromptWithACredentialIsKeptWithoutItsArchive(t *testing.T) {
	capPostWas := capPost
	t.Cleanup(func() { capPost = capPostWas })
	capPost = func(string, any, time.Duration) (map[string]any, error) {
		t.Fatal("a credential was archived")
		return nil, nil
	}
	text := "기억해 토큰은 ghp_" + strings.Repeat("a1B2", 9)
	locator := map[string]any{}
	for _, kv := range evidencePromptLocator("hermes", client(), "s-1", text) {
		locator[kv.Key] = kv.Value
	}
	users, err := evidencePrepareHermes(locator, []any{map[string]any{"text": text, "at": host.NowISO()}}, t.TempDir())
	if err != nil || len(users) != 1 {
		t.Fatal(err, users)
	}
}

// A prompt handed over at the turn's end is queued, and no memory is looked up that would count as shown.
func TestHookKeepsAPromptWithoutRecall(t *testing.T) {
	hermesEventsFixture(t)
	hookEnv(t)
	capOrigin, capOnPrompt = "hermes", true
	search = func(string, string, int, float64) ([]any, bool, error) {
		t.Error("looked up memories nobody reads")
		return nil, true, nil
	}
	var out strings.Builder
	event := host.MustDumps(host.Obj{{Key: "hook_event_name", Value: "UserPromptSubmit"}, {Key: "session_id", Value: "s"}, {Key: "cwd", Value: t.TempDir()},
		{Key: "prompt", Value: "앞으로 배포는 금요일에 하지 마"}, {Key: hookCaptureOnly, Value: true}}, host.DumpOpts{})
	if code := hookMain(strings.NewReader(event), &out); code != 0 || out.String() != "" {
		t.Fatal(code, out.String())
	}
	if files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json")); len(files) != 1 {
		t.Fatal("queued", len(files))
	}
}

// Hermes's tools name paths in their own way: what they read in an excluded folder stays on the PC all the same.
func TestHermesToolPathsObeyExcludedFolders(t *testing.T) {
	sql := hermesEventsFixture(t)
	root := t.TempDir()
	work, secret := filepath.Join(root, "shop"), filepath.Join(root, "private")
	for _, dir := range []string{work, secret} {
		if err := os.MkdirAll(dir, 0o700); err != nil || os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600) != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"exclude": []string{secret, `D:\private`}})
	if err := os.WriteFile(os.Getenv("ARKISM_CAPTURE_SETTINGS"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	now := timeNow()
	for i, c := range []struct {
		cwd  string
		args map[string]any
		out  bool
	}{
		{work, map[string]any{"path": filepath.Join(work, "a.txt")}, false},
		{work, map[string]any{"path": "a.txt", "content": "path: " + secret}, false},
		{work, map[string]any{"path": "new.txt"}, false},
		{work, map[string]any{"image_url": "https://example.com/private/a.png"}, false},
		{work, map[string]any{"path": filepath.Join(secret, "a.txt")}, true},
		{work, map[string]any{"path": secret}, true},
		{work, map[string]any{"path": "../private/a.txt"}, true},
		{work, map[string]any{"path": "../private/gone.txt"}, true},
		{work, map[string]any{"command": "ls", "workdir": secret}, true},
		{work, map[string]any{"image_url": filepath.Join(secret, "a.txt")}, true},
		{work, map[string]any{"patch": "*** Begin Patch\n*** Update File: a.txt\n+x\n*** Move File: a.txt -> ../private/b.txt\n*** End Patch"}, true},
		{work, map[string]any{"name": "read_file", "arguments": map[string]any{"path": secret}}, true}, // through the tool that calls others
		{"", map[string]any{"path": "a.txt"}, false},
		{`D:\shop`, map[string]any{"path": `D:\private\a.txt`}, true},
		{`D:\shop`, map[string]any{"path": "/d/private/a.txt"}, true},
		{`D:\shop`, map[string]any{"path": `..\private\a.txt`}, true},
		{`D:\shop`, map[string]any{"path": `D:\privately\a.txt`}, false},
	} {
		sid := "p" + str(i)
		args, _ := json.Marshal(c.args)
		calls, _ := json.Marshal([]any{map[string]any{"id": "c", "function": map[string]any{"name": "tool", "arguments": string(args)}}})
		sql("INSERT INTO sessions(id, source, started_at, cwd) VALUES (?, 'desktop', ?, ?)", sid, now-60, c.cwd)
		sql("INSERT INTO messages(session_id, role, content, tool_calls, timestamp) VALUES (?, 'user', '봐 줘', NULL, ?), (?, 'assistant', '', ?, ?), (?, 'tool', '비밀 내용', NULL, ?), (?, 'assistant', '읽은 답', NULL, ?)",
			sid, now-50, sid, string(calls), now-40, sid, now-30, sid, now-20)
		item, sent := relaySnapshotFor("hermes", sid, hermesDB())
		if sent == nil || sent.excluded != c.out || (item == nil) != c.out {
			t.Errorf("%s: %+v, want excluded %v", args, sent, c.out)
		}
		rules := rulesFor("hermes", "", clock())
		rules.loose = true
		r, err := readHermes(sid, 0, &recordFilter{rules: rules, cwd: c.cwd, current: true})
		if err != nil || r.users != 1 || slices.Contains(r.lines, "AI: 읽은 답") == c.out {
			t.Error(string(args), err, r)
		}
	}
}

func TestHermesConversationKeepsWhatWasSaidHere(t *testing.T) {
	sql := hermesEventsFixture(t)
	sql("INSERT INTO sessions(id, source, created_source, started_at, cwd, title) VALUES ('s', 'local', 'cli', 1000.0, '/work', '제목'), ('tg', 'telegram', 'telegram', 1.0, NULL, '남과의 대화'), ('moved', 'telegram', 'cli', 1.0, '/work', NULL), ('peer', 'local', 'discord', 1.0, NULL, NULL)")
	sql(`INSERT INTO messages(session_id, role, content, tool_calls, tool_name, timestamp, active, compacted, _compressed_summary, observed, display_kind) VALUES
		('s', 'user', '첫 말', NULL, NULL, 1001, 0, 1, 0, 0, NULL),
		('s', 'user', '되돌린 말', NULL, NULL, 1002, 0, 0, 0, 0, NULL),
		('s', 'user', '[CONTEXT COMPACTION] 요약', NULL, NULL, 1003, 1, 0, 1, 0, NULL),
		('s', 'user', '엿들은 말', NULL, NULL, 1004, 1, 0, 0, 1, NULL),
		('s', 'user', '숨긴 안내', NULL, NULL, 1005, 1, 0, 0, 0, 'hidden'),
		('s', 'assistant', '', '[{"function": {"name": "read"}}]', NULL, 1006, 1, 0, 0, 0, NULL),
		('s', 'tool', '결과', NULL, 'read', 1007, 1, 0, 0, 0, NULL)`)
	sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES ('s', 'user', ?, 1008)", "\x00json:"+`[{"type": "text", "text": "그림과 함께"}, {"type": "image_url", "image_url": {}}]`)
	// The memories the hook gave become part of a message with an attachment; Hermes may cut a long block.
	noted, _ := hermesAnswer([][]byte{[]byte(`{"hookSpecificOutput": {"additionalContext": "예전 기억"}}`)}).Get("context")
	parts := func(texts ...string) string {
		list := []any{map[string]any{"type": "image_url", "image_url": map[string]any{}}}
		for _, s := range texts {
			list = append(list, map[string]any{"type": "text", "text": s})
		}
		raw, _ := json.Marshal(list)
		return "\x00json:" + string(raw)
	}
	sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES ('s', 'user', ?, 1008), ('s', 'user', ?, 1008), ('s', 'user', ?, 1008), ('s', 'user', ?, 1008)",
		parts("내 말 <private>비밀</private>", noted.(string)), parts(noted.(string)), "이어진 말\n"+noted.(string)[:len(noted.(string))-20], "<system-reminder>붙여 넣은 글</system-reminder>")
	var lines []string
	if err := hermesSnapshot("s", func(snapshot string, observed float64) error {
		raw, err := os.ReadFile(snapshot)
		if observed != 1008 {
			t.Error("observed", observed)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var row struct {
				Message struct{ Role, Content string }
			}
			if err := json.Unmarshal([]byte(l), &row); err != nil {
				t.Fatal(err, l)
			}
			lines = append(lines, row.Message.Role+":"+row.Message.Content)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{":", "user:첫 말", "system:숨긴 안내", "assistant:", "tool:결과", "user:그림과 함께", "user:내 말 <private>비밀</private>", "user:이어진 말",
		"user:<system-reminder>붙여 넣은 글</system-reminder>"}; !slices.Equal(lines, want) {
		t.Fatalf("%q", lines)
	}
	for _, sid := range []string{"tg", "moved", "peer", "none"} {
		if err := hermesSnapshot(sid, func(string, float64) error { t.Error("exported", sid); return nil }); err == nil {
			t.Fatal(sid)
		}
	}
	if f, err := usageParse("hermes", "pc", hermesDB()); err != nil || f.Sessions[0].Title == "남과의 대화" || !slices.ContainsFunc(f.Sessions, func(s *usageSession) bool { return s.Title == "제목" }) {
		t.Fatal("titles", err, f)
	}
}

// With the app's own Arkism no server collects anything: the drain archives the conversations the hook saw.
func TestHermesArchiveOnThePCsOwnArkism(t *testing.T) {
	sql := hermesEventsFixture(t)
	t.Setenv("ARKISM_CLIENT", "pc")
	capState = t.TempDir()
	now := timeNow()
	for _, sid := range []string{"seen", "unseen"} {
		sql("INSERT INTO sessions(id, source, started_at, cwd, title) VALUES (?, 'desktop', ?, ?, '처음 제목')", sid, now-100, t.TempDir())
		sql("INSERT INTO messages(session_id, role, content, timestamp) VALUES (?, 'user', '안녕', ?)", sid, now-50)
	}
	hermesNote(hermesMark{Session: "seen", Started: true})
	archive := newFakeArchive(t)
	keep := func(want int) {
		t.Helper()
		if err := hermesArchive(archive); err != nil || len(archive.commits) != want {
			t.Fatal(err, len(archive.commits), "want", want)
		}
	}
	keep(1)
	if c := archive.commits[0]; c["session_id"] != "seen" || c["device"] != "pc" || c["id"] != archiveIdentity("pc", "hermes", "seen", hermesArchiveName("seen")) {
		t.Fatal(c)
	}
	keep(1) // unchanged
	sql("UPDATE sessions SET title='바꾼 제목' WHERE id='seen'")
	keep(2)
	if err := os.WriteFile(os.Getenv("ARKISM_CAPTURE_SETTINGS"), []byte(`{"paused": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sql("UPDATE sessions SET title='멈춘 뒤 제목' WHERE id='seen'")
	keep(2)
}
