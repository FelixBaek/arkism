package capture

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"

	"github.com/FelixBaek/arkism/internal/host"
)

const relaySID = "50cc2c57-f0a6-412c-b3bb-b99e3c3b9db5"

// relayRow is one Claude Code transcript line.
func relayRow(sid, role, text string) string {
	kind := "user"
	if role == "assistant" {
		kind = "assistant"
	}
	return host.MustDumps(host.Obj{{Key: "type", Value: kind}, {Key: "sessionId", Value: sid},
		{Key: "message", Value: host.Obj{{Key: "role", Value: role}, {Key: "content", Value: text}}}}, host.DumpOpts{NoASCII: true}) + "\n"
}

type relayWorld struct {
	pcProjects, inbox, transcript string
	sends                         int
	lastSent                      map[string]any
	serverOff                     bool // an older server: no receipt
}

// relayFixture is a PC (its Claude projects and launcher state) and a server (its capture
// state and PC inbox) in one process; the launcher's ssh send runs the server's relay step.
func relayFixture(t *testing.T) *relayWorld {
	dir := capFake(t)
	winFixture(t)
	projects, pcRoot := capProjects, archivePC
	t.Cleanup(func() { capProjects, archivePC = projects, pcRoot })
	capProjects = filepath.Join(dir, "pc-home", ".claude", "projects")
	archivePC = filepath.Join(dir, "server", "pc-sessions")
	capOrigin = "claude_code"
	t.Setenv("ARKISM_CLIENT", "pc")
	t.Setenv("ARKISM_PC_LOCAL", "")
	t.Setenv("ARKISM_SSH_HOST", "arkism-test")
	w := &relayWorld{pcProjects: capProjects, inbox: filepath.Join(archivePC, "claude-projects")}
	w.transcript = filepath.Join(capProjects, "C--repo", relaySID+".jsonl")
	os.MkdirAll(filepath.Dir(w.transcript), 0o700)
	winSendHook = func(_ string, data []byte) ([]byte, error) {
		w.sends++
		m, err := loadObjBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		w.lastSent = map[string]any{}
		for k, v := range m {
			w.lastSent[k] = v
		}
		if w.serverOff {
			return []byte{}, nil
		}
		receipt := relayReceive(m, m["hook_event_name"])
		if _, left := m["arkism_transcripts"]; left {
			t.Fatal("relay fields reached the hook handler")
		}
		if receipt == nil {
			return []byte{}, nil
		}
		return []byte(host.MustDumps(host.Obj{{Key: "arkismTranscript", Value: receipt}}, host.DumpOpts{}) + "\n"), nil
	}
	return w
}

func (w *relayWorld) appendPC(t *testing.T, lines ...string) {
	f, err := os.OpenFile(w.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(strings.Join(lines, ""))
	f.Close()
}

func (w *relayWorld) stop(t *testing.T, sid, transcript string) string {
	t.Helper()
	event := host.Obj{{Key: "hook_event_name", Value: "Stop"}, {Key: "session_id", Value: sid}, {Key: "cwd", Value: "C:/repo"},
		{Key: "transcript_path", Value: transcript}}
	out, err := winHook("claude_code", []byte(host.MustDumps(event, host.DumpOpts{})), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (w *relayWorld) held(t *testing.T) []byte {
	raw, _ := os.ReadFile(filepath.Join(w.inbox, "C--repo", relaySID+".jsonl"))
	return raw
}

func TestRelayCarriesPCTranscriptSoTheRealPromptIsProvedAndAForgedOneIsNot(t *testing.T) {
	w := relayFixture(t)
	prompt := "앞으로 답은 짧게 해주세요"
	w.appendPC(t, relayRow(relaySID, "user", prompt), relayRow(relaySID, "assistant", "네"))
	locator := evidencePromptLocator("claude_code", "pc", relaySID, prompt)
	if _, _, _, err := evidenceLocatePrompt(locator); err == nil || err.Error() != "archive_prompt_pending" {
		t.Fatal("found before any relay", err)
	}
	// The first Stop only asks whether the server relays; it carries no transcript bytes.
	if out := w.stop(t, relaySID, w.transcript); out != "" || w.lastSent["arkism_relay"] == nil {
		t.Fatal("receipt leaked into the hook output", out)
	}
	if len(w.held(t)) != 0 {
		t.Fatal("relayed before the server answered")
	}
	w.stop(t, relaySID, w.transcript)
	pc, _ := os.ReadFile(w.transcript)
	if !bytes.Equal(w.held(t), pc) {
		t.Fatalf("server copy %q", w.held(t))
	}
	context, hint, root, err := evidenceLocatePrompt(locator)
	if err != nil || root != w.inbox || hint == nil {
		t.Fatal(err, root)
	}
	if aid, _ := context.Get("archive_id"); aid != archiveIdentity("pc", "claude_code", relaySID, "C--repo/"+relaySID+".jsonl") {
		t.Fatal(context)
	}
	// A prompt the user never typed in that session is not in the transcript: still refused.
	for _, forged := range []string{"앞으로 답은 길게 해주세요", prompt + " "} {
		if _, _, _, err := evidenceLocatePrompt(evidencePromptLocator("claude_code", "pc", relaySID, forged)); err == nil || err.Error() != "archive_prompt_pending" {
			t.Fatal("forged prompt accepted", forged, err)
		}
	}
	// An unfinished line is not sent; finished lines are appended.
	w.appendPC(t, relayRow(relaySID, "user", "다음 질문"), `{"type":"user"`)
	w.stop(t, relaySID, w.transcript)
	pc, _ = os.ReadFile(w.transcript)
	if want := pc[:bytes.LastIndexByte(pc, '\n')+1]; !bytes.Equal(w.held(t), want) {
		t.Fatalf("append: %q", w.held(t))
	}
	// A server copy that no longer matches the PC's is dropped and sent again whole: one hook
	// learns where the server's copy ends, the next finds it differs, the third resends it.
	os.WriteFile(filepath.Join(w.inbox, "C--repo", relaySID+".jsonl"), []byte(relayRow(relaySID, "user", "바뀐 내용")), 0o600)
	w.appendPC(t, `,"x":1}`+"\n")
	for range 3 {
		w.stop(t, relaySID, w.transcript)
	}
	pc, _ = os.ReadFile(w.transcript)
	if !bytes.Equal(w.held(t), pc) {
		t.Fatalf("not repaired: %q", w.held(t))
	}
	sends := w.sends
	w.stop(t, relaySID, w.transcript)
	if _, has := w.lastSent["arkism_transcripts"]; has || w.sends != sends+1 {
		t.Fatal("resent a transcript the server holds")
	}
}

func TestRelayFillsSessionsTheServerIsWaitingFor(t *testing.T) {
	w := relayFixture(t)
	other := "8ccd08d2-e2ef-4f1b-a244-b097a0e23e99"
	otherPath := filepath.Join(w.pcProjects, "C--other", other+".jsonl")
	os.MkdirAll(filepath.Dir(otherPath), 0o700)
	os.WriteFile(otherPath, []byte(relayRow(other, "user", "예전 세션의 질문")), 0o600)
	// A prompt queued on the server before the launcher could relay.
	if _, err := promptCapture(map[string]any{"session_id": other, "prompt": "예전 세션의 질문"}); err != nil {
		t.Fatal(err)
	}
	w.appendPC(t, relayRow(relaySID, "user", "지금 질문"))
	w.stop(t, relaySID, w.transcript) // learns the server relays and what it waits for
	w.stop(t, relaySID, w.transcript)
	held, _ := os.ReadFile(filepath.Join(w.inbox, "C--other", other+".jsonl"))
	if want, _ := os.ReadFile(otherPath); !bytes.Equal(held, want) {
		t.Fatalf("waiting session not relayed: %q", held)
	}
	if _, _, _, err := evidenceLocatePrompt(evidencePromptLocator("claude_code", "pc", other, "예전 세션의 질문")); err != nil {
		t.Fatal(err)
	}
}

func TestRelayOlderServerKeepsHookOutputAndSendsNoTranscript(t *testing.T) {
	w := relayFixture(t)
	w.serverOff = true
	w.appendPC(t, relayRow(relaySID, "user", "질문"))
	for range 2 {
		w.stop(t, relaySID, w.transcript)
		if _, has := w.lastSent["arkism_transcripts"]; has {
			t.Fatal("sent transcript bytes to a server that never answered")
		}
	}
}

func TestRelayNeverSendsPrivateTranscripts(t *testing.T) {
	w := relayFixture(t)
	w.appendPC(t, relayRow(relaySID, "user", "<private>이건 비밀</private> 질문"))
	w.stop(t, relaySID, w.transcript)
	w.stop(t, relaySID, w.transcript)
	if _, has := w.lastSent["arkism_transcripts"]; has || len(w.held(t)) != 0 {
		t.Fatal("private transcript relayed")
	}
}

// The transcript of a session marked private stays on the PC, so the server is told to stop waiting for it.
func TestRelayedPrivateSessionIsCapturedWithoutASourceLink(t *testing.T) {
	w := relayFixture(t)
	other := "8ccd08d2-e2ef-4f1b-a244-b097a0e23e99"
	linked := func(sid, prompt string) ([]any, error) {
		return linkedUsers(map[string]any{"archive_locator": map[string]any{"origin": "claude_code", "device": "pc", "session_id": sid, "prompt_sha256": sha256Hex([]byte(prompt))}},
			[]any{map[string]any{"text": prompt}}, sid, "claude_code")
	}
	pending := func(sid string) {
		t.Helper()
		if _, err := linked(sid, "앞으로 짧게"); err == nil || err.Error() != "archive_prompt_pending" {
			t.Fatal(err)
		}
	}
	for _, sid := range []string{relaySID, other} {
		if _, err := promptCapture(map[string]any{"session_id": sid, "prompt": "앞으로 짧게"}); err != nil {
			t.Fatal(err)
		}
	}
	rows := relayRow(relaySID, "user", "<private>비밀</private>") + relayRow(relaySID, "user", "앞으로 짧게")
	w.appendPC(t, rows)
	os.MkdirAll(filepath.Join(w.pcProjects, "C--other"), 0o700)
	os.WriteFile(filepath.Join(w.pcProjects, "C--other", other+".jsonl"), []byte(strings.ReplaceAll(rows, relaySID, other)), 0o600)
	w.stop(t, relaySID, w.transcript) // learns that the server relays and what it waits for
	pending(relaySID)
	pending(other)
	w.stop(t, relaySID, w.transcript)
	if text := dumps(w.lastSent); strings.Contains(text, "비밀") || len(w.held(t)) != 0 || w.lastSent["arkism_transcripts"] != nil {
		t.Fatal("private transcript left the PC", text)
	}
	for _, sid := range []string{relaySID, other} {
		users, err := linked(sid, "앞으로 짧게")
		if err != nil || len(users) != 1 || field(users[0], "archive_refs") != nil || field(users[0], "archive_ref") != nil {
			t.Fatal(sid, users, err)
		}
	}
	if want := relayWanted(""); len(want) != 0 {
		t.Fatal("still asked for", want)
	}
	pending("00000000-e2ef-4f1b-a244-b097a0e23e99") // a session no PC reported
}

func TestRelayWriteRefusesWhatTheEvidenceCouldNotTrust(t *testing.T) {
	relayFixture(t)
	good := []byte(relayRow(relaySID, "user", "질문"))
	item := func(logical, sid string, offset int, chunk []byte) map[string]any {
		return map[string]any{"origin": "claude_code", "session_id": sid, "logical": logical, "offset": offset,
			"size": offset + len(chunk), "prefix_sha256": sha256Hex(nil), "data_sha256": sha256Hex(chunk),
			"data": base64.StdEncoding.EncodeToString(chunk)}
	}
	for name, c := range map[string]struct {
		item map[string]any
		want string
	}{
		"other session's lines": {item("p/"+relaySID+".jsonl", "8ccd08d2", 0, good), "relay_session_mismatch"},
		"parent path":           {item("../x.jsonl", relaySID, 0, good), "relay_item_invalid"},
		"absolute path":         {item("/etc/x.jsonl", relaySID, 0, good), "relay_item_invalid"},
		"hidden part":           {item("p/.x.jsonl", relaySID, 0, good), "relay_item_invalid"},
		"not jsonl":             {item("p/x.txt", relaySID, 0, good), "relay_item_invalid"},
		"unfinished line":       {item("p/x.jsonl", relaySID, 0, good[:len(good)-1]), "relay_item_invalid"},
		"bad hash": {func() map[string]any {
			m := item("p/x.jsonl", relaySID, 0, good)
			m["data_sha256"] = sha256Hex([]byte("x"))
			return m
		}(), "relay_item_invalid"},
		"other origin": {func() map[string]any { m := item("p/x.jsonl", relaySID, 0, good); m["origin"] = "codex"; return m }(), "relay_item_invalid"},
	} {
		got := relayWrite(c.item)
		if code, _ := got.Get("error"); code != c.want {
			t.Fatal(name, got)
		}
	}
	got := relayWrite(item("p/"+relaySID+".jsonl", relaySID, 0, good))
	if size, _ := got.Get("size"); !eq(size, int64(len(good))) {
		t.Fatal(got)
	}
	// A chunk that does not start where the server's copy ends writes nothing and says where to go on.
	late := item("p/"+relaySID+".jsonl", relaySID, 3*len(good), good)
	if size, _ := relayWrite(late).Get("size"); !eq(size, int64(len(good))) {
		t.Fatal(size)
	}
	// Lines whose relayed copy belongs to another session are never appended.
	other := item("p/"+relaySID+".jsonl", "8ccd08d2", len(good), good)
	other["prefix_sha256"] = sha256Hex(good)
	if code, _ := relayWrite(other).Get("error"); code != "relay_session_mismatch" {
		t.Fatal(code)
	}
}

func TestRelayLogicalPaths(t *testing.T) {
	for logical, ok := range map[string]bool{
		"C--Users-thefe-Source-arkism/" + relaySID + ".jsonl":           true,
		"2026/12/18/rollout-2026-12-18T07-00-00-" + relaySID + ".jsonl": true,
		"s.jsonl": true, "": false, "a/../b.jsonl": false, "a//b.jsonl": false, `a\b.jsonl`: false,
		"C:/x.jsonl": false, "a/b.json": false, "./a.jsonl": false,
	} {
		if relayLogicalOK(logical) != ok {
			t.Error(logical)
		}
	}
}

func TestRelayIgnoresLocalAndNonRelayHooks(t *testing.T) {
	relayFixture(t)
	for _, name := range []string{"SessionStart", "UserPromptSubmit"} {
		event := host.Obj{{Key: "hook_event_name", Value: name}, {Key: "session_id", Value: relaySID}}
		if winRelayAttach("claude_code", &event) != nil {
			t.Fatal(name)
		}
	}
	if stop := (host.Obj{{Key: "hook_event_name", Value: "Stop"}}); winRelayAttach("gemini", &stop) != nil {
		t.Fatal("the app reads this agent's log itself")
	}
	data := map[string]any{"hook_event_name": "Stop", "arkism_relay": 1, "arkism_transcripts": []any{}}
	t.Setenv("ARKISM_CLIENT", "server")
	if relayReceive(data, "Stop") != nil || data["arkism_transcripts"] != nil {
		t.Fatal("a server-local hook accepted a relay", data)
	}
}

// zcodePC makes the test's PC database the one ZCode keeps.
func zcodePC(t *testing.T) string {
	t.Helper()
	db := capZcodeDB
	t.Cleanup(func() { capZcodeDB = db })
	capZcodeDB = filepath.Join(t.TempDir(), "db.sqlite")
	zcodeDB(t, capZcodeDB, false)
	return capZcodeDB
}

func TestRelayCarriesTheZcodeSnapshotThatProvesAPCPrompt(t *testing.T) {
	w := relayFixture(t)
	capOrigin = "zcode"
	database := zcodePC(t)
	stop := func(sid string) {
		t.Helper()
		event := host.Obj{{Key: "hook_event_name", Value: "Stop"}, {Key: "session_id", Value: sid}, {Key: "cwd", Value: "C:/repo"}}
		if _, err := winHook("zcode", []byte(host.MustDumps(event, host.DumpOpts{})), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	change := func(sql string) {
		t.Helper()
		db, err := sqlite.Open(database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	inbox := filepath.Join(archivePC, "zcode-sessions")
	held := func(sid string) string {
		var out string
		_ = pcZcodeSnapshot(inbox, sid, func(target string, _ float64, _ []any) error {
			raw, _ := os.ReadFile(target)
			out = string(raw)
			return nil
		})
		return out
	}
	proved := func(sid, prompt string) error {
		calls := 0
		_, err := evidencePrepareZcode(evidencePromptLocator("zcode", "pc", sid, prompt), []any{map[string]any{"text": prompt}}, inbox,
			func(string, any, time.Duration) (map[string]any, error) {
				calls++
				return nil, &host.HTTPError{Code: 403, Body: []byte("{}")}
			}, map[string]any{})
		if calls > 0 {
			return nil // the prompt was found, and the snapshot is about to be uploaded
		}
		return err
	}
	// A prompt of another session waits on the server from before the relay.
	if _, err := promptCapture(map[string]any{"session_id": "other", "prompt": zcodePrompt}); err != nil {
		t.Fatal(err)
	}
	stop("s") // learns that the server relays
	if held("s") != "" {
		t.Fatal("relayed before the server answered")
	}
	stop("s")
	for _, sid := range []string{"s", "other"} {
		if err := proved(sid, zcodePrompt); err != nil {
			t.Fatal(sid, err)
		}
		if err := proved(sid, "쓴 적 없는 말"); err == nil || err.Error() != "archive_prompt_pending" {
			t.Fatal("forged prompt accepted", sid, err)
		}
	}
	stop("s")
	if _, has := w.lastSent["arkism_transcripts"]; has {
		t.Fatal("resent a snapshot the server holds")
	}
	// The next turn changes rows anywhere in the snapshot, also without changing its size.
	before := held("s")
	change("UPDATE part SET data=replace(data, 'text\": \"', 'text\": \"다') WHERE id='sagent_runtime0'")
	stop("s")
	if now := held("s"); now == before || !strings.HasPrefix(now, `{"session"`) {
		t.Fatalf("not replaced: %q", now)
	}
	change("UPDATE session SET time_updated=time_updated+1 WHERE id='s'")
	before = held("s")
	stop("s")
	if now := held("s"); now == before || len(now) != len(before) {
		t.Fatalf("a snapshot of the same size was not replaced: %q", now)
	}
	// A typed private mark keeps the session on the PC.
	change("UPDATE session SET time_updated=time_updated+1 WHERE id='s'; UPDATE part SET data=replace(data, 'text\": \"', 'text\": \"<private>x</private>') WHERE id='sreal_user0'")
	before = held("s")
	stop("s")
	if _, has := w.lastSent["arkism_transcripts"]; has || held("s") != before {
		t.Fatal("private session relayed")
	}
}

func TestPCLocalModeProvesAZcodePromptInTheAgentsOwnDatabase(t *testing.T) {
	capFake(t)
	zcodePC(t)
	t.Setenv("ARKISM_PC_LOCAL", "1")
	calls := 0
	_, err := evidencePrepareZcode(evidencePromptLocator("zcode", "pc", "s", zcodePrompt), []any{map[string]any{"text": zcodePrompt}},
		filepath.Join(t.TempDir(), "zcode-sessions"), func(route string, body any, _ time.Duration) (map[string]any, error) {
			calls++
			if id := body.(map[string]any)["id"]; route != "/v1/session-archives/get" || id != archiveIdentity("pc", "zcode", "s", "db-session") {
				t.Fatal(route, body)
			}
			return nil, &host.HTTPError{Code: 403, Body: []byte("{}")}
		}, map[string]any{})
	if calls != 1 {
		t.Fatal("the prompt was not found on this PC", err)
	}
}

// A conversation that worked in, or read from, an excluded folder stays on the PC, also when the folder was
// excluded after a prompt of it was queued.
func TestRelayKeepsAnExcludedSessionOnThePC(t *testing.T) {
	w := relayFixture(t)
	other := "8ccd08d2-e2ef-4f1b-a244-b097a0e23e99"
	for _, sid := range []string{relaySID, other} {
		if _, err := promptCapture(map[string]any{"session_id": sid, "prompt": "앞으로 짧게", "cwd": "C:/repo"}); err != nil {
			t.Fatal(err)
		}
	}
	row := func(sid, cwd string, content any, role string) string {
		return dumps(host.Obj{{Key: "type", Value: role}, {Key: "sessionId", Value: sid}, {Key: "cwd", Value: cwd}, {Key: "message", Value: host.Obj{{Key: "role", Value: role}, {Key: "content", Value: content}}}}) + "\n"
	}
	w.appendPC(t, row(relaySID, "C:/repo", "앞으로 짧게", "user"),
		row(relaySID, "C:/repo", []any{host.Obj{{Key: "type", Value: "tool_use"}, {Key: "input", Value: host.Obj{{Key: "file_path", Value: "C:/secret/plan.md"}}}}}, "assistant"))
	os.MkdirAll(filepath.Join(w.pcProjects, "C--secret"), 0o700)
	os.WriteFile(filepath.Join(w.pcProjects, "C--secret", other+".jsonl"), []byte(row(other, "C:/secret", "앞으로 짧게", "user")), 0o600)
	writeAt(t, captureSettingsPath(), `{"exclude":["C:/secret"]}`, time.Now())
	w.stop(t, relaySID, w.transcript) // learns that the server relays and what it waits for
	w.stop(t, relaySID, w.transcript)
	if w.lastSent["arkism_transcripts"] != nil || !eq(w.lastSent["arkism_private_sessions"], []any{relaySID}) || len(globAll(w.inbox, "*.jsonl")) != 0 {
		t.Fatal("an excluded conversation left the PC", w.lastSent)
	}

	w = relayFixture(t)
	capOrigin = "zcode"
	database := zcodePC(t)
	if _, err := promptCapture(map[string]any{"session_id": "s", "prompt": zcodePrompt}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Exec("ALTER TABLE session ADD COLUMN directory; UPDATE session SET directory='C:/secret' WHERE id='s'")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, captureSettingsPath(), `{"exclude":["C:/secret"]}`, time.Now())
	for range 2 {
		event := host.Obj{{Key: "hook_event_name", Value: "Stop"}, {Key: "session_id", Value: "another"}, {Key: "cwd", Value: "C:/repo"}}
		if _, err := winHook("zcode", []byte(dumps(event)), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if w.lastSent["arkism_transcripts"] != nil || w.lastSent["arkism_private_sessions"] != nil || !eq(relayWanted(""), []any{"s"}) {
		t.Fatal("an excluded ZCode conversation left the PC", w.lastSent, relayWanted(""))
	}
}
