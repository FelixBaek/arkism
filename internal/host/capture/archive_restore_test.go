package capture

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

const lostSID = "0f8fad5b-d9cb-469f-a165-70867728950e"

// The title, folder and start a log states about its own session, and nothing for one that does not.
func TestReadArchiveAbout(t *testing.T) {
	home, _ := archiveHome(t)
	index := usageCodexIndex
	t.Cleanup(func() { usageCodexIndex = index })
	usageCodexIndex = put(t, filepath.Join(home, ".codex/session_index.jsonl"), `{"id":"`+lostSID+`","thread_name":"배포 정리","updated_at":"2026-12-01T00:00:00Z"}`+"\n")
	const at = `"timestamp":"2026-12-01T09:00:00Z"`
	claude := `{"sessionId":"s1","cwd":"/work/songbook",` + at + `,"uuid":"u1","type":"user"}` + "\n"
	for name, c := range map[string]struct{ origin, sid, body, title, folder string }{
		"claude person's title wins": {"claude_code", "s1", claude + `{"type":"ai-title","sessionId":"s1","aiTitle":"자동 제목"}` + "\n" + `{"type":"custom-title","sessionId":"s1","customTitle":"가사 다듬기"}` + "\n", "가사 다듬기", "/work/songbook"},
		"claude automatic title":     {"claude_code", "s1", claude + `{"type":"ai-title","sessionId":"s1","aiTitle":"자동 제목"}` + "\n", "자동 제목", "/work/songbook"},
		"claude other session":       {"claude_code", "s1", claude + `{"type":"custom-title","sessionId":"s2","customTitle":"남의 제목"}` + "\n", "", "/work/songbook"},
		"claude own summary":         {"claude_code", "s1", claude + `{"type":"summary","summary":"요약 제목","leafUuid":"u1"}` + "\n", "요약 제목", "/work/songbook"},
		"claude foreign summary":     {"claude_code", "s1", `{"type":"summary","summary":"다른 대화","leafUuid":"u9"}` + "\n" + claude, "", "/work/songbook"},
		"codex":                      {"codex", lostSID, `{` + at + `,"type":"session_meta","payload":{"id":"` + lostSID + `","cwd":"/work/infra"}}` + "\n", "배포 정리", "/work/infra"},
		"zcode":                      {"zcode", "z1", `{"session":{"id":"z1","title":"표 만들기","directory":"/work/table","time_created":1796115600000}}` + "\n", "표 만들기", "/work/table"},
		"other":                      {"grok", "g1", claude, "", ""},
	} {
		got := readArchiveAbout(put(t, filepath.Join(t.TempDir(), "log.jsonl"), c.body), c.origin, c.sid)
		if got.Title != c.title || got.Folder != c.folder || (got.Started > 0) != (c.folder != "") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestArchiveCommitSaysWhatTheLogSays(t *testing.T) {
	home, _ := archiveHome(t)
	path := put(t, filepath.Join(home, ".claude/projects/p/a.jsonl"), `{"sessionId":"s1","cwd":"/work/songbook","timestamp":"2026-12-01T09:00:00Z","type":"user","message":{"role":"user","content":"안녕"}}`+"\n"+`{"type":"custom-title","sessionId":"s1","customTitle":"가사 다듬기"}`+"\n")
	var commits []map[string]any
	client := posterFunc(func(endpoint string, payload map[string]any) (map[string]any, error) {
		if endpoint == "chunks" {
			return map[string]any{"id": payload["sha256"]}, nil
		}
		seen := map[string]any{}
		for k, v := range payload {
			seen[k] = v
		}
		commits = append(commits, seen)
		if len(commits) == 1 { // a server from before these fields
			return nil, &APIError{Status: 400, Code: "invalid"}
		}
		return map[string]any{"state": "active"}, nil
	})
	c := newCollector(client, &host.Obj{}, true)
	if err := c.file(path, "server", "claude_code", "p/a.jsonl", "", -1); err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0]["title"] != "가사 다듬기" || commits[0]["folder"] != "/work/songbook" || commits[0]["started_at"] == nil {
		t.Fatalf("commits: %v", commits)
	}
	for _, k := range []string{"title", "folder", "started_at", "restore"} {
		if commits[1][k] != nil {
			t.Errorf("sent %s to an older server again", k)
		}
	}
}

// Only the wanted conversations whose own log is still here come back, however old, and only by that log.
func TestRestoreLostConversations(t *testing.T) {
	home, _ := archiveHome(t)
	projects := filepath.Join(home, ".claude/projects")
	line := func(sid, text string) string {
		return `{"sessionId":"` + sid + `","message":{"role":"user","content":"` + text + `"}}` + "\n"
	}
	old := timeNow() - 60*86400
	wanted := put(t, filepath.Join(projects, "p/wanted.jsonl"), line("wanted", "표로 보여 주세요"))
	other := put(t, filepath.Join(projects, "p/other.jsonl"), line("other", "아무도 찾지 않는 대화"))
	reused := put(t, filepath.Join(projects, "p/reused.jsonl"), line("someone-else", "이 파일은 이제 다른 대화"))
	for _, p := range []string{wanted, other, reused} {
		touch(t, p, old)
	}
	id := func(sid, rel string) string { return archiveIdentity("server", "claude_code", sid, rel) }
	item := func(id, sid, device string) any {
		return map[string]any{"id": id, "session_id": sid, "device": device, "origin": "claude_code", "format": "jsonl",
			"sha256": sha256Hex([]byte(line("wanted", "표로 보여 주세요")))}
	}
	fake := newFakeArchive(t)
	asked := 0
	client := posterFunc(func(endpoint string, payload map[string]any) (map[string]any, error) {
		if endpoint != "lost" {
			return fake.post(endpoint, payload)
		}
		asked++
		if payload["after"] != nil {
			return map[string]any{"items": []any{}}, nil
		}
		if devices, _ := payload["devices"].([]string); len(devices) != 1 || devices[0] != "server" {
			t.Errorf("asked for %v", payload["devices"])
		}
		return map[string]any{"next_cursor": id("wanted", "p/wanted.jsonl"), "items": []any{
			item(id("wanted", "p/wanted.jsonl"), "wanted", "server"),
			item(id("reused", "p/reused.jsonl"), "reused", "server"),
			item(id("missing", "p/missing.jsonl"), "missing", "server"),
			item(id("other", "p/other.jsonl"), "other", "another-computer"),
		}}, nil
	})
	state := &host.Obj{}
	c := newCollector(client, state, true)
	c.restoreDaily()
	if len(fake.commits) != 1 || fake.commits[0]["id"] != id("wanted", "p/wanted.jsonl") || fake.commits[0]["restore"] != true || asked != 2 {
		t.Fatalf("asked %d times, commits: %v", asked, fake.commits)
	}
	if c.restoreDaily(); asked != 2 {
		t.Fatal("asked again within a day")
	}
}

func TestRestoreLeavesOffWithoutTheServersHelp(t *testing.T) {
	home, _ := archiveHome(t)
	put(t, filepath.Join(home, ".claude/projects/p/a.jsonl"), `{"sessionId":"a"}`+"\n")
	for _, status := range []int{400, 403, 404, 405} {
		c := newCollector(posterFunc(func(string, map[string]any) (map[string]any, error) { return nil, &APIError{Status: status} }), &host.Obj{}, true)
		if err := c.restoreLost(); err != nil {
			t.Errorf("%d: %v", status, err)
		}
	}
	state := &host.Obj{}
	c := newCollector(posterFunc(func(string, map[string]any) (map[string]any, error) { return nil, &APIError{Status: 503} }), state, true)
	var said strings.Builder
	c.stderr = &said
	c.restoreDaily() // never fails the job, and asks again next hour
	if _, marked := state.Get(archiveLostMark); marked || !strings.Contains(said.String(), "restore:") {
		t.Fatalf("marked %v, said %q", marked, said.String())
	}
}

// lostServer answers "lost" with these items, a page each, and takes uploads like fake.
func lostServer(fake *fakeArchive, asked *[]string, items ...map[string]any) posterFunc {
	return func(endpoint string, payload map[string]any) (map[string]any, error) {
		if endpoint != "lost" {
			return fake.post(endpoint, payload)
		}
		after := sstr(payload["after"])
		if asked != nil {
			*asked = append(*asked, after)
		}
		for i, item := range items {
			if after == "" || i > 0 && items[i-1]["id"] == after {
				reply := map[string]any{"items": []any{item}}
				if i < len(items)-1 {
					reply["next_cursor"] = item["id"]
				}
				return reply, nil
			}
		}
		return map[string]any{"items": []any{}}, nil
	}
}

func lostClaude(sid, rel, text string) map[string]any {
	return map[string]any{"id": archiveIdentity("server", "claude_code", sid, rel), "session_id": sid, "device": "server", "origin": "claude_code", "format": "jsonl", "sha256": sha256Hex([]byte(text))}
}

// A log that went on after its text expired gives back only what the server had: the later lines may have been
// typed while capture was paused.
func TestRestoreSendsOnlyWhatTheServerHad(t *testing.T) {
	home, _ := archiveHome(t)
	archiveTestSettings(t)
	const had = `{"sessionId":"s1","cwd":"/work/songbook","timestamp":"2026-10-01T09:00:00Z","message":{"role":"user","content":"표로 보여 주세요"}}` + "\n"
	const later = `{"sessionId":"s1","message":{"role":"user","content":"멈춘 동안 쓴 말"}}` + "\n" + `{"type":"custom-title","sessionId":"s1","customTitle":"멈춘 동안 붙인 제목"}` + "\n"
	path := put(t, filepath.Join(home, ".claude/projects/p/a.jsonl"), had+later)
	touch(t, path, timeNow()-60*86400)
	aid := archiveIdentity("server", "claude_code", "s1", "p/a.jsonl")
	for name, c := range map[string]struct {
		text string
		want string // what is sent, "" for nothing
	}{
		"the beginning":     {had, had},
		"without a newline": {strings.TrimSuffix(had, "\n"), strings.TrimSuffix(had, "\n")},
		"all of it":         {had + later, had + later},
		"another text":      {strings.ReplaceAll(had, "표로", "그림으로"), ""},
		"not whole lines":   {had[:len(had)-9], ""},
	} {
		fake, state := newFakeArchive(t), &host.Obj{}
		col := newCollector(lostServer(fake, nil, lostClaude("s1", "p/a.jsonl", c.text)), state, true)
		if err := col.restoreLost(); err != nil {
			t.Fatal(err)
		}
		var sent string
		for _, raw := range fake.chunks {
			sent += string(raw)
		}
		if sent != c.want {
			t.Errorf("%s: sent %q", name, sent)
		}
		if c.want == "" {
			if len(fake.commits) != 0 || col.counts.n["log_changed"] != 1 {
				t.Errorf("%s: %v %v", name, fake.commits, col.counts.n)
			}
			continue
		}
		if len(fake.commits) != 1 || fake.commits[0]["restore"] != true || strings.Contains(sstr(fake.commits[0]["text"])+sstr(fake.commits[0]["title"]), "멈춘") != strings.Contains(c.want, "멈춘") {
			t.Errorf("%s: %v", name, fake.commits)
		}
		// The state says what was sent whole, so a cut log is not taken for one that is up to date.
		if _, noted := state.Get(aid); noted != (c.want == had+later) {
			t.Errorf("%s: noted %v", name, noted)
		}
	}
}

// Claude Code writes a log for each helper with the session's own id. The server is told, and a helper's log
// comes back only when a memory names a message in it.
func TestHelperLogs(t *testing.T) {
	home, _ := archiveHome(t)
	archiveTestSettings(t)
	const main, below, beside = `{"sessionId":"s1","isSidechain":false,"message":{"role":"user","content":"안녕"}}` + "\n",
		`{"sessionId":"s1","message":{"role":"user","content":"파일을 찾아라"}}` + "\n",
		`{"sessionId":"s1","isSidechain":true,"message":{"role":"user","content":"시험을 돌려라"}}` + "\n"
	logs := map[string]string{"p/s1.jsonl": main, "p/s1/subagents/agent-a1.jsonl": below, "p/agent-b2.jsonl": beside}
	for rel, body := range logs {
		put(t, filepath.Join(home, ".claude/projects", rel), body)
	}
	fake := newFakeArchive(t)
	newCollector(fake, nil, true).collect()
	marked := map[string]any{}
	for _, c := range fake.commits {
		marked[str(c["id"])] = c["helper"]
	}
	id := func(rel string) string { return archiveIdentity("server", "claude_code", "s1", rel) }
	if len(marked) != 3 || marked[id("p/s1.jsonl")] != nil || marked[id("p/s1/subagents/agent-a1.jsonl")] != true || marked[id("p/agent-b2.jsonl")] != true {
		t.Fatalf("marked: %v", marked)
	}
	named := lostClaude("s1", "p/agent-b2.jsonl", beside)
	named["message_cited"] = true
	fake = newFakeArchive(t)
	c := newCollector(lostServer(fake, nil, lostClaude("s1", "p/s1.jsonl", main), lostClaude("s1", "p/s1/subagents/agent-a1.jsonl", below), named), nil, true)
	if err := c.restoreLost(); err != nil {
		t.Fatal(err)
	}
	back := map[string]bool{}
	for _, c := range fake.commits {
		back[str(c["id"])] = true
	}
	if len(back) != 2 || !back[id("p/s1.jsonl")] || !back[id("p/agent-b2.jsonl")] || c.counts.n["helper_skipped"] != 1 {
		t.Fatalf("came back: %v %v", back, c.counts.n)
	}
}

// A log that was sent before the server took its title is sent once more, and a codex title that changes later
// too: it is kept in another file. A server that refuses the fields is asked again the next day.
func TestArchiveSendsWhatTheServerLacks(t *testing.T) {
	home, _ := archiveHome(t)
	archiveTestSettings(t)
	now := timeNow()
	clock := timeNow
	t.Cleanup(func() { timeNow = clock })
	index := usageCodexIndex
	t.Cleanup(func() { usageCodexIndex = index })
	usageCodexIndex = filepath.Join(home, ".codex/session_index.jsonl")
	put(t, filepath.Join(home, ".codex/sessions/r.jsonl"), `{"type":"session_meta","timestamp":"`+archiveISO(now-60)+`","payload":{"id":"`+lostSID+`","cwd":"/work/infra"}}`+"\n")
	fake, state := newFakeArchive(t), &host.Obj{}
	refuse := false
	client := posterFunc(func(endpoint string, payload map[string]any) (map[string]any, error) {
		if refuse && endpoint == "commit" && payload["folder"] != nil {
			return nil, &APIError{Status: 400, Code: "invalid"}
		}
		return fake.post(endpoint, payload)
	})
	run := func(want int, title any) {
		t.Helper()
		fake.commits = nil
		newCollector(client, state, true).collect()
		if len(fake.commits) != want || want > 0 && fake.commits[0]["title"] != title {
			t.Fatalf("sent %d, want %d with title %v: %v", len(fake.commits), want, title, fake.commits)
		}
	}
	run(1, nil)
	run(0, nil)
	put(t, usageCodexIndex, `{"id":"`+lostSID+`","thread_name":"배포 정리"}`+"\n")
	run(1, "배포 정리")
	run(0, nil)
	aid := archiveIdentity("server", "codex", lostSID, "r.jsonl")
	entry, _ := state.Get(aid)
	old := host.Obj{}
	for _, field := range entry.(host.Obj) { // as an earlier version left it
		if field.Key != "about" {
			old = append(old, field)
		}
	}
	state.Set(aid, old)
	refuse = true
	run(1, nil)
	run(0, nil)
	refuse = false
	timeNow = func() float64 { return now + 86400 }
	run(1, "배포 정리")
	run(0, nil)
}

// A list too long for one run is gone through in several, and then from the beginning again.
func TestRestoreGoesOnWhereItEnded(t *testing.T) {
	home, _ := archiveHome(t)
	archiveTestSettings(t)
	const text = `{"sessionId":"last","message":{"role":"user","content":"표로 보여 주세요"}}` + "\n"
	put(t, filepath.Join(home, ".claude/projects/p/last.jsonl"), text)
	var items []map[string]any
	for range archiveLostPages + 1 { // their logs are gone
		items = append(items, lostClaude("gone", str(len(items)), text))
	}
	items = append(items, lostClaude("last", "p/last.jsonl", text))
	fake, state, asked := newFakeArchive(t), &host.Obj{}, []string{}
	run := func() {
		t.Helper()
		if err := newCollector(lostServer(fake, &asked, items...), state, true).restoreLost(); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if len(asked) != archiveLostPages || len(fake.commits) != 0 {
		t.Fatalf("first run: %d questions, %d sent", len(asked), len(fake.commits))
	}
	run()
	if len(fake.commits) != 1 || asked[archiveLostPages] != items[archiveLostPages-1]["id"] {
		t.Fatalf("second run: %v, %d sent", asked[archiveLostPages:], len(fake.commits))
	}
	asked = nil
	run()
	if asked[0] != "" {
		t.Fatalf("third run began at %q", asked[0])
	}
}
