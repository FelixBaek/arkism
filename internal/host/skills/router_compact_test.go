package skills

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/memory"
)

func compactFixture(n int) []memory.Record {
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	scope := memory.Scope{WorkspaceID: "default", ProjectID: "default", UserID: "management:owner"}
	hash := strings.Repeat("ab12", 16)
	rows := make([]memory.Record, n)
	for i := range rows {
		rows[i] = memory.Record{ID: fmt.Sprintf("%032d", i+1), Scope: scope, Kind: "decision", Status: "active", Revision: int64(i + 2),
			Text: fmt.Sprintf("결제 서버 %d번은 매주 화요일 오전에 배포하고, 배포 전에 백업을 확인한다.", i), Reach: "general", ContentHash: hash, Tags: []string{"deploy"},
			CreatedAt: at, UpdatedAt: at, CollectedAt: &at, CreatedByType: "human",
			Sources:         []memory.SourceRef{{SourceID: fmt.Sprintf("%032d", 900+i), Locator: "message:1", Span: &memory.SourceSpan{ContentHash: hash, Start: 0, End: 40}}},
			ArchiveMessages: []memory.ArchiveMessageRef{{ArchiveID: "a1", SHA256: hash, MessageSHA256: hash}},
			Embedding:       &memory.Embedding{Provider: "tei", Model: "multilingual-embedding-model", Revision: hash[:40], Dimension: 1024, Space: hash, EmbeddedAt: at, ContentHash: hash}}
	}
	return rows
}

func compactAnswer(t *testing.T, tool, args string, reply any) (map[string]any, int, int) {
	t.Helper()
	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	fakeRequest(t, string(raw))
	out, err := callTool(tool, j(t, args))
	if err != nil {
		t.Fatal(tool, err)
	}
	text := str(field(asList(field(out, "content"))[0], "text"))
	return j(t, text), len(raw), len(text)
}

// Lists leave out hashes, embedding data and the repeated scope, and keep what other tools take.
func TestMemoryListsAreCompact(t *testing.T) {
	swapRouter(t)
	t.Setenv("ARKISM_REPO", "")
	hash := strings.Repeat("ab12", 16)
	rows := compactFixture(20)
	rows[7].Scope.ProjectID = "other"

	page, before, after := compactAnswer(t, "browse_memory", `{"kind":"memories"}`, map[string]any{"items": rows, "next_cursor": "n"})
	t.Logf("browse_memory memories, 20 rows: server page %d bytes, answer %d bytes", before, after)
	items := asList(page["items"])
	first := asMap(items[0])
	if after*10 > before*7 || asMap(page["scope"])["user_id"] != "management:owner" || first["scope"] != nil || first["embedding"] != nil || first["content_hash"] != nil {
		t.Fatal(before, after, first)
	}
	if asMap(asMap(items[7])["scope"])["project_id"] != "other" {
		t.Fatal("a row of another scope lost it")
	}
	source := asMap(asList(first["sources"])[0])
	if first["id"] != rows[0].ID || host.MustDumps(first["revision"], host.DumpOpts{}) != "2" || first["text"] != rows[0].Text || first["updated_at"] == nil || source["source_id"] == nil || asMap(source["span"])["content_hash"] != nil {
		t.Fatal(first)
	}
	if ref := asMap(asList(first["archive_messages"])[0]); ref["sha256"] != hash || ref["message_sha256"] != hash {
		t.Fatal("read_session_message can no longer open", ref)
	}

	var hits []memory.Hit
	for _, r := range rows[:6] {
		hits = append(hits, memory.Hit{ID: r.ID, Revision: r.Revision, Kind: r.Kind, Status: r.Status, Text: r.Text, Sources: r.Sources, CollectedAt: r.CollectedAt, Score: .04, Lanes: []string{"keyword", "vector"}, VectorMatch: &memory.VectorMatch{Space: hash, Distance: .2, MaxDistance: .4}})
	}
	recalled, _, size := compactAnswer(t, "recall", `{"query":"결제 서버 배포"}`, map[string]any{"items": hits})
	text := host.MustDumps(recalled, host.DumpOpts{NoASCII: true})
	t.Logf("recall, %d rows: answer %d bytes, hashes %d", len(asList(recalled["memories"])), size, strings.Count(text, hash))
	if strings.Contains(text, hash) || len(asList(recalled["memories"])) == 0 || !strings.Contains(text, `"distance"`) {
		t.Fatal(text)
	}

	one, _, _ := compactAnswer(t, "browse_memory", `{"kind":"directives","id":"x"}`, rows[0])
	if asMap(one["item"])["content_hash"] != hash {
		t.Fatal("one record is no longer whole")
	}

	// A profile's entries repeat its text: the agent gets the text and the ids to read a memory whole with.
	at := rows[0].UpdatedAt
	profile := memory.Profile{Scope: rows[0].Scope, Text: "## 규칙", Authority: "data_only_untrusted", Sections: []memory.ProfileSection{{Name: "rules"}}}
	for _, r := range rows {
		profile.Sections[0].Items = append(profile.Sections[0].Items, memory.ProfileItem{ID: r.ID, Revision: r.Revision, Kind: r.Kind, Text: r.Text, Reach: r.Reach, Scope: r.Scope, UpdatedAt: at})
		profile.MemoryIDs = append(profile.MemoryIDs, r.ID)
	}
	got, before, after := compactAnswer(t, "get_profile", `{}`, profile)
	t.Logf("get_profile, 20 items: server %d bytes, answer %d bytes", before, after)
	if ids := asList(got["memory_ids"]); got["text"] != "## 규칙" || len(ids) != len(rows) || ids[0] != rows[0].ID || got["sections"] != nil || got["scope"] != nil {
		t.Fatal(got)
	}
}
