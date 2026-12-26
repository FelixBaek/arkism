package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

// Tests of sessions with more than one log: the talk with the person and one log for each helper.

const mainLog, helperLogName = "main log", "helper log"

func helperAbout(title string) SessionArchiveAbout {
	return SessionArchiveAbout{Title: title, Helper: true}
}

func TestMemoryOpensTheMainLog(t *testing.T) { testMemoryOpensTheMainLog(t, nil) }
func TestPostgresMemoryOpensTheMainLog(t *testing.T) {
	testMemoryOpensTheMainLog(t, isolatedPostgres(t))
}

func testMemoryOpensTheMainLog(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	main, _ := originLog(t, f, *now, mainLog, originSession, SessionArchiveAbout{Title: "사람과 나눈 대화"}, "표로 보여 주세요")
	helper, _ := originLog(t, f, now.Add(time.Minute), helperLogName, originSession, helperAbout("도우미가 받은 일"), "파일을 찾아라", "찾았습니다")
	id := originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	if c := originOf(t, f, f.human, id).Conversation; c.ArchiveID != main || c.Title != "사람과 나눈 대화" {
		t.Fatalf("the newer helper log was opened: %+v", c)
	}
	// Evidence that names a message in the helper's log still opens it there.
	page, err := f.svc.SearchSessionArchiveMessages(testCtx, f.human, ArchiveSearchInput{Scope: scopeA, ArchiveID: helper, Limit: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("message: %+v %v", page, err)
	}
	cited := originMemory(t, f, scopeA, originSession, "사용자는 파일을 자주 찾는다.", func(in *CaptureInput) { in.Claims[0].ArchiveMessages = []ArchiveMessageRef{page.Items[0].Ref} })
	if c := originOf(t, f, f.human, cited).Conversation; c.ArchiveID != helper || c.Message == nil {
		t.Fatalf("cited in the helper's log: %+v", c)
	}
	// Only a helper's log is left: the memory has no conversation to open rather than the wrong one.
	originLog(t, f, *now, "lone helper", "lone-session", helperAbout("도우미만"), "파일을 찾아라")
	lone := originMemory(t, f, scopeA, "lone-session", "사용자는 파일 이름을 짧게 쓴다.", nil)
	if c := originOf(t, f, f.human, lone).Conversation; c.ArchiveID != "" || c.FullText != conversationNone || c.Title != "" {
		t.Fatalf("only a helper's log: %+v", c)
	}
}

// A log that was collected before logs said what they are learns it from the same upload again.
func TestCollectedLogLearnsWhatItIs(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	id, in := originLog(t, f, *now, helperLogName, originSession, SessionArchiveAbout{}, "파일을 찾아라")
	started := now.Add(-time.Hour)
	in.SessionArchiveAbout = SessionArchiveAbout{Title: "도우미가 받은 일", Folder: "/home/u/songbook", StartedAt: &started, Helper: true}
	in.Chunks = keptHeader(t, f, id).SessionArchive.Chunks
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	if a := keptHeader(t, f, id).SessionArchive; !a.Helper || a.Title != "도우미가 받은 일" || a.Folder != "/home/u/songbook" || a.StartedAt == nil {
		t.Fatalf("still unknown: %+v", a)
	}
}

func TestHelperLogsRunOut(t *testing.T)         { testHelperLogsRunOut(t, nil) }
func TestPostgresHelperLogsRunOut(t *testing.T) { testHelperLogsRunOut(t, isolatedPostgres(t)) }

func testHelperLogsRunOut(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	main, _ := originLog(t, f, *now, mainLog, originSession, SessionArchiveAbout{Title: "사람과 나눈 대화"}, "표로 보여 주세요")
	helper, in := originLog(t, f, *now, helperLogName, originSession, helperAbout("도우미가 받은 일"), "파일을 찾아라")
	originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 1 || got[0] != helper {
		t.Fatalf("expired %v, want the helper's log only", got)
	}
	if h := keptHeader(t, f, main); h.Status != statusActive || h.SessionArchive.KeptAt == nil {
		t.Fatalf("the main log: %+v", h)
	}
	lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}})
	if err != nil || len(lost.Items) != 0 {
		t.Fatalf("a helper's log is asked for: %+v %v", lost, err)
	}
	in.Restore = true
	originUpload(t, f, &in, jsonLine(map[string]string{"role": "user", "content": "파일을 찾아라"}))
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, in); !errors.Is(err, ErrConflict) {
		t.Fatalf("a helper's log came back: %v", err)
	}
}

// Old memories say their session only inside source_ref: shown, kept and brought back by the same rule.
func TestOldSourceKeepsItsConversation(t *testing.T) { testOldSourceKeepsItsConversation(t, nil) }
func TestPostgresOldSourceKeepsItsConversation(t *testing.T) {
	testOldSourceKeepsItsConversation(t, isolatedPostgres(t))
}

func testOldSourceKeepsItsConversation(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	gone, _ := originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "예전 대화"}, "표로 보여 주세요")
	plain, _ := originArchive(t, f, *now, "plain-session-42", SessionArchiveAbout{Title: "다른 이름"}, "그림으로 보여 주세요")
	remember := func(ref, text string) {
		t.Helper()
		at := *now
		source := Record{ID: ContentHash("old source " + ref), Scope: scopeA, Kind: "conversation", Status: statusActive, Revision: 1, CreatedAt: at, UpdatedAt: at, EffectiveAt: &at,
			CreatedBy: "agent-1", CreatedByType: "agent", OriginProduct: "codex", SourceRef: ref, Text: text}
		memory := Record{ID: ContentHash("old memory " + ref), Scope: scopeA, Kind: "preference", Status: statusActive, Revision: 1, CreatedAt: at, UpdatedAt: at, EffectiveAt: &at,
			CreatedBy: "agent-1", CreatedByType: "agent", Text: text, Sources: []SourceRef{{SourceID: source.ID}}}
		if err := f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
			if err := tx.Insert(ctx, "sources", source); err != nil {
				return err
			}
			return tx.Insert(ctx, colMemories, memory)
		}); err != nil {
			t.Fatal(err)
		}
	}
	remember("capture:turn_completed:codex:"+originSession+":event-1", "사용자는 표를 좋아한다.")
	remember("capture:turn_completed:codex:plain-session-42:event-1", "사용자는 그림을 좋아한다.")
	*now = now.Add(SessionArchiveTTL + time.Minute)
	if got := expireArchives(t, f); len(got) != 0 {
		t.Fatalf("expired %v although a memory opens them", got)
	}
	// A server before this rule had let them go: the host is asked for both.
	for _, id := range []string{gone, plain} {
		h := keptHeader(t, f, id)
		revision := h.Revision
		h.Status, h.Revision = sessionArchiveStateExpired, revision+1
		if err := f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error { return tx.Replace(ctx, colSessionArchives, h, revision) }); err != nil {
			t.Fatal(err)
		}
	}
	lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}})
	if err != nil || len(lost.Items) != 2 {
		t.Fatalf("lost: %+v %v", lost, err)
	}
}

// What was typed after the text was kept never comes with it.
func TestRestoreTakesOnlyTheTextThatWasKept(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	id, in := originArchive(t, f, *now, originSession, SessionArchiveAbout{}, "표로 보여 주세요")
	kept := in.SHA256
	originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	originEdit(f, colSessionArchives, id, func(r *Record) { r.Status = sessionArchiveStateExpired })
	*now = now.Add(time.Minute)
	lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}})
	if err != nil || len(lost.Items) != 1 || lost.Items[0].SHA256 != kept {
		t.Fatalf("lost: %+v %v", lost, err)
	}
	line := jsonLine(map[string]string{"role": "user", "content": "표로 보여 주세요"})
	grown := append(append([]byte{}, line...), jsonLine(map[string]string{"role": "user", "content": "멈춘 동안 한 말"})...)
	more := in
	more.Restore, more.SHA256, more.ObservedAt = true, ContentHash(string(grown)), *now
	originUpload(t, f, &more, grown)
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, more); !errors.Is(err, ErrConflict) {
		t.Fatalf("a longer text came back: %v", err)
	}
	if h := keptHeader(t, f, id); h.Status == statusActive {
		t.Fatal("the header is active")
	}
	in.Restore = true
	originUpload(t, f, &in, line)
	if out, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err != nil || out.State != sessionArchiveStateActive {
		t.Fatalf("the same text: %+v %v", out, err)
	}
}

// One session with hundreds of logs does not take the place of another memory's conversation.
func TestPostgresManyLogsOfOneSession(t *testing.T) {
	p := isolatedPostgres(t)
	f, now := archiveSearchFixture(t, p)
	main, _ := originLog(t, f, *now, mainLog, originSession, SessionArchiveAbout{Title: "사람과 나눈 대화"}, "표로 보여 주세요")
	const helpers = 600
	seen := keptHeader(t, f, main)
	if err := p.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		for i := range helpers { // as an older version kept them: nothing says whose log it is
			h := seen
			about := *h.SessionArchive
			about.Title, about.Chunks, about.ObservedAt = "", nil, now.Add(time.Duration(i)*time.Second)
			h.ID, h.Revision, h.SessionArchive = fmt.Sprintf("%064x", i), 1, &about // in front of every other id
			if err := tx.Insert(ctx, colSessionArchives, h); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other, _ := originLog(t, f, *now, "other log", "zz-other-session", SessionArchiveAbout{Title: "다른 대화"}, "그림으로 보여 주세요")
	first := originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	second := originMemory(t, f, scopeA, "zz-other-session", "사용자는 그림을 좋아한다.", nil)
	out, err := f.svc.MemoryConversations(testCtx, f.human, MemoryConversationsInput{Scope: scopeA, IDs: []string{first, second}})
	if err != nil || len(out.Items) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	if a, b := out.Items[0].Conversation, out.Items[1].Conversation; a.ArchiveID != main || b.ArchiveID != other || b.Title != "다른 대화" {
		t.Fatalf("%+v\n%+v", a, b)
	}
	// Deleting the session takes every log, not the first page of them.
	del, err := f.svc.DeleteSessions(testCtx, f.human, SessionDeleteInput{Scope: scopeA, ArchiveIDs: []string{main}})
	if err != nil || del.Archives != helpers+1 || len(del.Deleted) != 1 {
		t.Fatalf("delete: %+v %v", del, err)
	}
	var left int
	if err := p.pool.QueryRow(testCtx, `SELECT count(*) FROM memory_records WHERE collection='session_archives' AND status='active'`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("%d left, want the other one: %v", left, err)
	}
}

// Where a server counts no usage a session has no row. It is deleted by the archive the reader shows.
func TestDeleteConversationWithoutRow(t *testing.T) { testDeleteConversationWithoutRow(t, nil) }
func TestPostgresDeleteConversationWithoutRow(t *testing.T) {
	testDeleteConversationWithoutRow(t, isolatedPostgres(t))
}

func testDeleteConversationWithoutRow(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	main, in := originLog(t, f, *now, mainLog, originSession, SessionArchiveAbout{Title: "지울 대화"}, "표로 보여 주세요")
	helper, _ := originLog(t, f, *now, helperLogName, originSession, helperAbout("도우미가 받은 일"), "파일을 찾아라")
	other, _ := originLog(t, f, *now, "other log", "other-session", SessionArchiveAbout{}, "그림으로 보여 주세요")
	id := originMemory(t, f, scopeA, originSession, "사용자는 표를 좋아한다.", nil)
	missing := ContentHash("missing")
	for name, bad := range map[string]SessionDeleteInput{"nothing": {Scope: scopeA}, "no archive id": {Scope: scopeA, ArchiveIDs: []string{"x"}}, "twice": {Scope: scopeA, ArchiveIDs: []string{main, main}}} {
		if _, err := f.svc.DeleteSessions(testCtx, f.human, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.DeleteSessions(testCtx, f.agent, SessionDeleteInput{Scope: scopeA, ArchiveIDs: []string{main}}); !errors.Is(err, ErrDenied) {
		t.Fatalf("an agent deleted it: %v", err)
	}
	out, err := f.svc.DeleteSessions(testCtx, f.human, SessionDeleteInput{Scope: scopeA, ArchiveIDs: []string{main, missing}})
	if err != nil || out.Archives != 2 || fmt.Sprint(out.Deleted, out.Missing) != fmt.Sprint([]string{main}, []string{missing}) {
		t.Fatalf("delete: %+v %v", out, err)
	}
	for _, id := range []string{main, helper} {
		if h := keptHeader(t, f, id); !h.ContentErased || len(h.SessionArchive.Chunks) != 0 || h.SessionArchive.Title != "" {
			t.Fatalf("not erased: %+v %+v", h, h.SessionArchive)
		}
	}
	if h := keptHeader(t, f, other); h.Status != statusActive || h.ContentErased {
		t.Fatalf("another session went too: %+v", h)
	}
	c := originOf(t, f, f.human, id).Conversation
	if raw, _ := json.Marshal(c); !c.Deleted || c.FullText != conversationExpired || c.Title != "" {
		t.Fatalf("after: %s", raw)
	}
	// Neither the restore nor the collector's next session list brings it back.
	if !f.svc.usageSessionDeleted(testCtx, scopeA, UsageSession{Device: "desk", Agent: "codex", SessionID: originSession}) {
		t.Fatal("no receipt")
	}
	if lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"desk"}}); err != nil || len(lost.Items) != 0 {
		t.Fatalf("asked for: %+v %v", lost, err)
	}
	in.Restore = true
	originUpload(t, f, &in, jsonLine(map[string]string{"role": "user", "content": "표로 보여 주세요"}))
	if out, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err == nil && out.State == sessionArchiveStateActive {
		t.Fatalf("came back: %+v", out)
	}
	// Again: nothing left to erase, and no error.
	if out, err := f.svc.DeleteSessions(testCtx, f.human, SessionDeleteInput{Scope: scopeA, ArchiveIDs: []string{main}}); err != nil || out.Archives != 0 {
		t.Fatalf("again: %+v %v", out, err)
	}
}
