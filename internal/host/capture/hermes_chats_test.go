package capture

import (
	"strings"
	"testing"
)

func TestHermesConversationsCanBeLookedBackOn(t *testing.T) {
	sql := hermesEventsFixture(t)
	reflectDirs(t)
	sql("INSERT INTO sessions(id, source, started_at, cwd, archived) VALUES ('s', 'cli', 1000.0, '/work/shop', 0), ('old', 'cli', 1.0, NULL, 1), ('tg', 'telegram', 1.0, NULL, 0), ('empty', 'cli', 1.0, NULL, 0)")
	sql(`INSERT INTO messages(session_id, role, content, timestamp, _compressed_summary) VALUES ('s', 'user', '운영에 바로 올리지 마 <private>비번</private>', 1001, 0), ('s', 'assistant', '알겠습니다', 1002, 0),
		('old', 'user', '보관한 말', 1003, 0), ('tg', 'user', '남의 말', 1004, 0), ('s', 'user', '[IMPORTANT: Background process 7 completed]', 1005, 0), ('s', 'user', '요약', 1006, 1)`)
	all, err := chats()
	if err != nil || len(all) != 1 || all[0].origin != "hermes" || all[0].sid != "s" || all[0].mtime != 1006 {
		t.Fatal(err, all)
	}
	meta, err := siReadMeta(all[0])
	if err != nil || meta.cwd != "/work/shop" || meta.started.Unix() != 1000 || meta.ended.Unix() != 1006 {
		t.Fatal(err, meta)
	}
	rules := rulesFor("hermes", "", clock())
	rules.loose = true
	r, err := all[0].read(0, all[0].filter(rules, meta.cwd))
	if err != nil || r.users != 1 || len(r.lines) != 2 || !strings.HasPrefix(r.lines[0], "사용자: 운영에 바로 올리지 마") || strings.Contains(r.lines[0], "비번") || r.lines[1] != "AI: 알겠습니다" {
		t.Fatal(err, r)
	}
	if r.end != all[0].size {
		t.Fatal("would be read again and again", r.end, all[0].size)
	}
	if r, err := all[0].read(r.end, nil); err != nil || len(r.lines) != 0 || r.end != all[0].size {
		t.Fatal(err, r)
	}
}
