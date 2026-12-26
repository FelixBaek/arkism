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
		return map[string]any{"id": id, "session_id": sid, "device": device, "origin": "claude_code", "format": "jsonl"}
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
