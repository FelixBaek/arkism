package memory

import (
	"errors"
	"testing"
	"time"
)

func keptHeader(t *testing.T, f *fixture, id string) Record {
	t.Helper()
	h, err := f.svc.Repo.Get(testCtx, colSessionArchives, scopeA, id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func expireArchives(t *testing.T, f *fixture) []string {
	t.Helper()
	out, err := f.svc.ExpireSessionArchives(testCtx, f.human, SessionArchiveExpireInput{Scope: scopeA})
	if err != nil {
		t.Fatal(err)
	}
	return out.Expired
}

func TestCitedConversationIsKept(t *testing.T) { testCitedConversationIsKept(t, nil) }
func TestPostgresCitedConversationIsKept(t *testing.T) {
	testCitedConversationIsKept(t, isolatedPostgres(t))
}

func testCitedConversationIsKept(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	kept, _ := originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "남는 대화"}, "표로 보여 주세요")
	tagged, _ := originArchive(t, f, *now, "tagged-session", SessionArchiveAbout{}, "그림으로 보여 주세요")
	loose, _ := originArchive(t, f, *now, "loose-session", SessionArchiveAbout{}, "아무 기억도 없는 대화")
	memory := originMemory(t, f, scopeA, "rollout-2026-12-01T10-00-00-"+originSession, "사용자는 표를 좋아한다.", nil)
	originMemory(t, f, scopeA, "tagged-session", "사용자는 그림을 좋아한다.", nil)

	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 1 || got[0] != loose {
		t.Fatalf("expired %v, want only the one no memory cites", got)
	}
	for _, id := range []string{kept, tagged} {
		h := keptHeader(t, f, id)
		if h.Status != statusActive || h.SessionArchive.KeptAt == nil || !h.ExpiresAt.Equal(now.Add(archiveKeepLease)) || len(h.SessionArchive.Chunks) != 1 {
			t.Fatalf("not kept: %+v %+v", h, h.SessionArchive)
		}
	}
	if view, err := f.svc.SessionTranscript(testCtx, f.human, SessionTranscriptInput{Scope: scopeA, ArchiveID: kept, Limit: 5}); err != nil || len(view.Items) != 1 || !view.Archives[0].Kept {
		t.Fatalf("kept text: %+v %v", view, err)
	}
	// It goes on for as long as the memory does.
	since := *keptHeader(t, f, kept).SessionArchive.KeptAt
	for range 5 {
		*now = now.Add(archiveKeepLease + time.Minute)
		if got := expireArchives(t, f); len(got) != 0 {
			t.Fatalf("expired %v while cited", got)
		}
	}
	if h := keptHeader(t, f, kept); !h.SessionArchive.KeptAt.Equal(since) {
		t.Fatalf("kept since %v, was %v", h.SessionArchive.KeptAt, since)
	}
	// The memory goes: the normal period runs from the time that is noticed, then the text goes too.
	m := f.get(f.human, colMemories, scopeA, memory)
	f.transition(f.human, colMemories, memory, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"})
	*now = now.Add(archiveKeepLease + time.Minute)
	if got := expireArchives(t, f); len(got) != 0 {
		t.Fatalf("expired %v at once after the memory went", got)
	}
	if h := keptHeader(t, f, kept); h.SessionArchive.KeptAt != nil || !h.ExpiresAt.Equal(now.Add(SessionArchiveTTL)) {
		t.Fatalf("released: %v %+v", h.ExpiresAt, h.SessionArchive)
	}
	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 1 || got[0] != kept {
		t.Fatalf("expired %v, want the released one", got)
	}
}

func TestKeepForMemoriesSwitch(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	if got, err := f.svc.SessionArchiveSettings(testCtx, f.human, scopeA); err != nil || !got.KeepForMemories {
		t.Fatalf("default: %+v %v", got, err)
	}
	off := false
	if got, err := f.svc.SetSessionArchiveSettings(testCtx, f.human, SessionArchiveSettingsInput{Scope: scopeA, Days: 7, KeepForMemories: &off}); err != nil || got.KeepForMemories {
		t.Fatalf("off: %+v %v", got, err)
	}
	// An app that does not know the switch changes the days only.
	if got, err := f.svc.SetSessionArchiveSettings(testCtx, f.human, SessionArchiveSettingsInput{Scope: scopeA, Days: 7}); err != nil || got.KeepForMemories {
		t.Fatalf("days only: %+v %v", got, err)
	}
	id, _ := originArchive(t, f, *now, originSession, SessionArchiveAbout{}, "표로 보여 주세요")
	originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 1 || got[0] != id {
		t.Fatalf("switched off, expired %v", got)
	}
	if lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}}); err != nil || len(lost.Items) != 0 {
		t.Fatalf("switched off, asked for %+v %v", lost, err)
	}
}

// The worker keeps them as well, for every space at once, before their time and after a server stood still.
func TestPostgresWorkerKeepsCitedConversations(t *testing.T) {
	p := isolatedPostgres(t)
	f, now := archiveSearchFixture(t, p)
	cited, _ := originArchive(t, f, *now, originSession, SessionArchiveAbout{}, "표로 보여 주세요")
	loose, _ := originArchive(t, f, *now, "loose-session", SessionArchiveAbout{}, "아무 기억도 없는 대화")
	originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	run := func(want int) {
		t.Helper()
		if n, err := f.svc.KeepCitedArchives(testCtx); err != nil || n != want {
			t.Fatalf("renewed %d (%v), want %d", n, err, want)
		}
	}
	run(0) // nothing is near its time
	*now = now.Add(SessionArchiveTTL - archiveKeepRenew + time.Minute)
	run(1)
	run(0) // and it holds until the lease nears its end
	before := keptHeader(t, f, loose)
	*now = now.Add(30 * 24 * time.Hour) // the server stood still: the text is still there
	run(1)
	if h := keptHeader(t, f, cited); h.Status != statusActive || !h.ExpiresAt.After(*now) {
		t.Fatalf("not kept: %+v", h)
	}
	if h := keptHeader(t, f, loose); h.Revision != before.Revision {
		t.Fatal("an uncited conversation was touched")
	}
}

func TestLostConversationComesBack(t *testing.T) { testLostConversationComesBack(t, nil) }
func TestPostgresLostConversationComesBack(t *testing.T) {
	testLostConversationComesBack(t, isolatedPostgres(t))
}

func testLostConversationComesBack(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	raw := jsonLine(map[string]string{"role": "user", "content": "표로 보여 주세요"})
	id, in := originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "돌아올 대화"}, "표로 보여 주세요")
	loose, other := originArchive(t, f, *now, "loose-session", SessionArchiveAbout{}, "표로 보여 주세요")
	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 2 {
		t.Fatalf("expired %v", got)
	}
	memory := originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	ask := func(device string) []SessionArchiveLostItem {
		t.Helper()
		out, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{device}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Items
	}
	if got := ask("desk"); len(got) != 1 || got[0].ID != id || got[0].SessionID != originSession || got[0].Origin != "codex" {
		t.Fatalf("lost: %+v", got)
	}
	if got := ask("another-computer"); len(got) != 0 {
		t.Fatalf("another computer is told: %+v", got)
	}
	f.auth.actors[f.agent] = actor("agent-1", "agent", true, "read", "write")
	if _, err := f.svc.LostSessionArchives(testCtx, f.agent, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}}); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent asks for the list: %v", err)
	}
	for _, c := range []*SessionArchiveCommitInput{&in, &other} {
		c.ObservedAt = *now
		originUpload(t, f, c, raw)
	}
	// The ordinary upload of an expired one still changes nothing.
	if out, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err != nil || out.State == sessionArchiveStateActive {
		t.Fatalf("came back without being asked: %+v %v", out, err)
	}
	in.Restore, other.Restore = true, true
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, other); !errors.Is(err, ErrConflict) {
		t.Fatalf("one no memory cites came back: %v", err)
	}
	out, err := f.svc.CommitSessionArchive(testCtx, f.human, in)
	if err != nil || out.State != sessionArchiveStateActive {
		t.Fatalf("restore: %+v %v", out, err)
	}
	if c := originOf(t, f, f.human, memory).Conversation; c.FullText != conversationAvailable || c.ArchiveID != id || c.Title != "돌아올 대화" {
		t.Fatalf("after: %+v", c)
	}
	if h := keptHeader(t, f, loose); h.Status == statusActive {
		t.Fatal("the other one is active")
	}
	if got := ask("desk"); len(got) != 0 {
		t.Fatalf("still asked for: %+v", got)
	}
}
