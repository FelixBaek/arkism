//go:build linux || windows

package memory

import (
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// keepArchive stores one conversation of a given age and names it by its position in that order.
func keepArchive(t *testing.T, f *fixture, now time.Time, hoursAgo int, said, summary string) string {
	t.Helper()
	raw, id := jsonLine(map[string]any{"role": "user", "content": said}), ContentHash("ordered-"+strconv.Itoa(hoursAgo))
	chunk, err := f.svc.UploadSessionArchiveChunk(testCtx, f.human, SessionArchiveChunkInput{Scope: scopeA, ParentID: id, SHA256: ContentHash(string(raw)), Data: base64.StdEncoding.EncodeToString(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.CommitSessionArchive(testCtx, f.human, SessionArchiveCommitInput{Scope: scopeA, ID: id, SessionID: "session-" + strconv.Itoa(hoursAgo), Device: "test", Origin: "codex", Format: "jsonl", ObservedAt: now.Add(-time.Duration(hoursAgo) * time.Hour), SHA256: ContentHash(string(raw)), Chunks: []string{chunk.ID}, Text: summary}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSessionArchivesNewestFirst(t *testing.T) { testArchivesNewestFirst(t, nil) }
func TestPostgresSessionArchivesNewestFirst(t *testing.T) {
	testArchivesNewestFirst(t, isolatedPostgres(t))
}

// More conversations than one slice opens, and the only matches are among the oldest.
func testArchivesNewestFirst(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	const kept = archiveSearchPage + 6
	want := make([]string, kept)
	for hour := range kept {
		said, summary := "날씨 이야기", "오늘의 대화"
		if hour >= kept-2 {
			said, summary = "환율 계산기를 고쳤다", "Redis 설정 대화"
		}
		want[hour] = keepArchive(t, f, *now, hour, said, summary)
	}

	var got []string
	list := SessionArchiveListInput{Scope: scopeA, Limit: 10}
	for {
		page, err := f.svc.ListSessionArchives(testCtx, f.human, list)
		if err != nil || page.Authority != AuthorityDataOnly {
			t.Fatalf("list: %q %v", page.Authority, err)
		}
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		if list.After = page.Next; page.Next == "" {
			break
		}
		other := list
		other.Query = "다른 말"
		if _, err = f.svc.ListSessionArchives(testCtx, f.human, other); !errors.Is(err, ErrInvalid) {
			t.Fatal("a cursor served another query", err)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("list is not newest first: %v want %v", got, want)
	}
	named, err := f.svc.ListSessionArchives(testCtx, f.human, SessionArchiveListInput{Scope: scopeA, Limit: 10, Query: "redis"})
	if err != nil || len(named.Items) != 2 || named.Items[0].ID != want[kept-2] {
		t.Fatalf("letter case hid a conversation: %+v %v", named, err)
	}

	page, err := f.svc.SearchSessionArchiveMessages(testCtx, f.agent, ArchiveSearchInput{Scope: scopeA, Query: "환율 계산기"})
	if err != nil || len(page.Items) != 2 || page.Items[0].Ref.ArchiveID != want[kept-2] || page.Items[1].Ref.ArchiveID != want[kept-1] || page.Next != "" {
		t.Fatalf("first page of a search: %+v %v", page, err)
	}
	one, err := f.svc.SearchSessionArchiveMessages(testCtx, f.agent, ArchiveSearchInput{Scope: scopeA, Query: "환율 계산기", Limit: 1})
	if err != nil || len(one.Items) != 1 || one.Next == "" {
		t.Fatalf("limited search: %+v %v", one, err)
	}
	next, err := f.svc.SearchSessionArchiveMessages(testCtx, f.agent, ArchiveSearchInput{Scope: scopeA, Query: "환율 계산기", Limit: 1, After: one.Next})
	if err != nil || len(next.Items) != 1 || next.Items[0].Ref.ArchiveID != want[kept-1] {
		t.Fatalf("second page: %+v %v", next, err)
	}

	on := true
	putSettings(t, f, scopeA, SpaceConfigInput{ExpectedRevision: -1, RecallSessionArchives: &on})
	if lane := f.search(f.human, SearchInput{Scope: scopeA, Query: "환율", Modes: []string{"fts"}}); len(lane.Sessions) != 2 {
		t.Fatalf("an answer search missed an older conversation: %+v", lane.Sessions)
	}
}

func TestSessionArchiveQueryCountsCharacters(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	long := strings.Repeat("가", 256)
	id := keepArchive(t, f, *now, 0, long, long)
	list, err := f.svc.ListSessionArchives(testCtx, f.human, SessionArchiveListInput{Scope: scopeA, Limit: 10, Query: long})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != id {
		t.Fatal("256 Korean characters refused by the list", err)
	}
	page, err := f.svc.SearchSessionArchiveMessages(testCtx, f.agent, ArchiveSearchInput{Scope: scopeA, Query: long})
	if err != nil || len(page.Items) != 1 {
		t.Fatal("256 Korean characters refused by the search", err)
	}
	long += "가"
	if _, err = f.svc.ListSessionArchives(testCtx, f.human, SessionArchiveListInput{Scope: scopeA, Limit: 10, Query: long}); !errors.Is(err, ErrInvalid) {
		t.Fatal("257 characters listed", err)
	}
	if _, err = f.svc.SearchSessionArchiveMessages(testCtx, f.agent, ArchiveSearchInput{Scope: scopeA, Query: long}); !errors.Is(err, ErrInvalid) {
		t.Fatal("257 characters searched", err)
	}
	if !validMemoryListQuery(strings.Repeat("가", 256)) || validMemoryListQuery(long) {
		t.Fatal("the memory list counts something else")
	}
}
