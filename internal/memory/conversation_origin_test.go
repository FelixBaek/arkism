package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const originSession = "5b1f6c1e-0a52-4c1e-9d53-0c7a2f1be001"

// originArchive keeps one conversation of codex session sid with what its log says about it.
func originArchive(t *testing.T, f *fixture, now time.Time, sid string, about SessionArchiveAbout, lines ...string) (string, SessionArchiveCommitInput) {
	t.Helper()
	return originLog(t, f, now, "origin-archive "+sid, sid, about, lines...)
}

// originLog keeps the log called name: a session has one of its own and one for each helper.
func originLog(t *testing.T, f *fixture, now time.Time, name, sid string, about SessionArchiveAbout, lines ...string) (string, SessionArchiveCommitInput) {
	t.Helper()
	var raw []byte
	for i, line := range lines {
		raw = append(raw, jsonLine(map[string]string{"role": []string{"user", "assistant"}[i%2], "content": line})...)
	}
	id := ContentHash(name)
	in := SessionArchiveCommitInput{Scope: scopeA, ID: id, SessionID: sid, Device: "desk", Origin: "codex", Format: "jsonl", ObservedAt: now, SHA256: ContentHash(string(raw)), Text: "tail", SessionArchiveAbout: about}
	originUpload(t, f, &in, raw)
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	return id, in
}

func sessionArchiveChunkOf(id string, raw []byte) SessionArchiveChunkInput {
	return SessionArchiveChunkInput{Scope: scopeA, ParentID: id, SHA256: ContentHash(string(raw)), Data: base64.StdEncoding.EncodeToString(raw)}
}

func originUpload(t *testing.T, f *fixture, in *SessionArchiveCommitInput, raw []byte) {
	t.Helper()
	out, err := f.svc.UploadSessionArchiveChunk(testCtx, f.human, sessionArchiveChunkOf(in.ID, raw))
	if err != nil {
		t.Fatal(err)
	}
	in.Chunks = []string{out.ID}
}

// originMemory saves and approves one memory that codex session sid told; change may add to the capture.
func originMemory(t *testing.T, f *fixture, scope Scope, sid, text string, change func(*CaptureInput)) string {
	t.Helper()
	in := captureInput(scope, "origin-"+ContentHash(sid + text)[:20], explicit(text))
	in.Event.OriginProduct, in.Event.SessionID, in.Generator.PipelineVersion = "codex", sid, "codex-hook-v1"
	if change != nil {
		change(&in)
	}
	items := f.captureAndReview(f.human, in)
	if len(items) != 1 || items[0].MemoryID == "" {
		t.Fatalf("not saved: %+v", items)
	}
	return items[0].MemoryID
}

// originEdit changes a stored row in a way no writer may, as an older version left it.
func originEdit(f *fixture, col, id string, change func(*Record)) {
	f.repo.mu.Lock()
	defer f.repo.mu.Unlock()
	r := f.repo.store[col][recKey(scopeA, id)]
	change(&r)
	f.repo.store[col][recKey(scopeA, id)] = r
}

// statementCounter counts every statement group: the store sends each statement in a batch of its own.
type statementCounter struct{ queryCounter }

func (c *statementCounter) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *statementCounter) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (c *statementCounter) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

func originOf(t *testing.T, f *fixture, token, id string) MemoryConversationsItem {
	t.Helper()
	out, err := f.svc.MemoryConversations(testCtx, token, MemoryConversationsInput{Scope: scopeA, IDs: []string{id}})
	if err != nil || len(out.Items) != 1 || out.Authority != AuthorityDataOnly {
		t.Fatalf("conversation of %s: %+v %v", id, out, err)
	}
	return out.Items[0]
}

func TestMemoryConversation(t *testing.T) { testMemoryConversation(t, nil) }
func TestPostgresMemoryConversation(t *testing.T) {
	testMemoryConversation(t, isolatedPostgres(t))
}

func testMemoryConversation(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	started := now.Add(-3 * time.Hour)
	about := SessionArchiveAbout{Title: "가사 다듬기", Folder: "/home/u/projects/songbook", StartedAt: &started}
	archive, _ := originArchive(t, f, *now, originSession, about, "후렴은 짧게 가자", "네, 짧게 하겠습니다", "앞으로 가사는 짧게 써 주세요")
	page, err := f.svc.SearchSessionArchiveMessages(testCtx, f.human, ArchiveSearchInput{Scope: scopeA, Query: "앞으로 가사는", Limit: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("message: %+v %v", page, err)
	}
	ref := page.Items[0].Ref

	// A memory that names the message: everything about the conversation, and where to open it.
	cited := originMemory(t, f, scopeA, originSession, "사용자는 짧은 가사를 좋아한다.", func(in *CaptureInput) { in.Claims[0].ArchiveMessages = []ArchiveMessageRef{ref} })
	c := originOf(t, f, f.human, cited).Conversation
	if !c.Known || c.Agent != "codex" || c.Title != "가사 다듬기" || c.Project != "songbook" || c.Folder != about.Folder || c.Device != "desk" ||
		c.FullText != conversationAvailable || c.ArchiveID != archive || c.SessionID != originSession || c.Message == nil || c.Message.ArchiveID != archive || c.At == nil {
		t.Fatalf("cited: %+v", c)
	}
	// The app opens it at that message, without a row in the session list.
	view, err := f.svc.SessionTranscript(testCtx, f.human, SessionTranscriptInput{Scope: scopeA, ArchiveID: c.ArchiveID, Message: c.Message, Limit: 10})
	if err != nil || !view.AtMessage || len(view.Items) != 1 || view.Items[0].Text != "앞으로 가사는 짧게 써 주세요" {
		t.Fatalf("opened: %+v %v", view, err)
	}
	if view, err = f.svc.SessionTranscript(testCtx, f.human, SessionTranscriptInput{Scope: scopeA, ArchiveID: c.ArchiveID, Limit: 10}); err != nil || view.AtMessage || len(view.Items) != 3 {
		t.Fatalf("from the start: %+v %v", view, err)
	}
	if _, err = f.svc.SessionTranscript(testCtx, f.human, SessionTranscriptInput{Scope: scopeA, Limit: 10}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no conversation named: %v", err)
	}

	// Only the session id was saved: the same conversation, without a message.
	named := originMemory(t, f, scopeA, originSession, "사용자는 후렴을 두 번 넣는다.", nil)
	if c = originOf(t, f, f.human, named).Conversation; !c.Known || c.ArchiveID != archive || c.Title != "가사 다듬기" || c.Message != nil {
		t.Fatalf("by session: %+v", c)
	}
	source := f.get(f.human, colMemories, scopeA, named).Sources[0].SourceID
	stored, err := f.svc.Repo.Get(testCtx, "sources", scopeA, source)
	if err != nil || stored.Conversation == nil || stored.Conversation.SessionID != originSession {
		t.Fatalf("the source does not keep its session: %+v %v", stored.Conversation, err)
	}

	// Where a server counts usage, the session's row names it.
	row := sessionManageUsage(t, f, *now, "counted-session")
	counted := originMemory(t, f, scopeA, "counted-session", "사용자는 코드를 표로 정리한다.", nil)
	if c = originOf(t, f, f.human, counted).Conversation; c.UsageSessionID != row || c.Title != "세션 counted-session" || c.Project != "arkism" || c.FullText != conversationNone || c.ArchiveID != "" {
		t.Fatalf("by session row: %+v", c)
	}

	// No session anywhere: who and when, and nothing made up.
	plain := originMemory(t, f, scopeA, "", "사용자는 오전에 회의를 한다.", nil)
	if c = originOf(t, f, f.human, plain).Conversation; c.Known || c.Agent != "codex" || c.At == nil || c.Title != "" || c.Project != "" || c.FullText != conversationNone {
		t.Fatalf("unknown: %+v", c)
	}

	// The time is over: the name stays, the text is gone, and the date it went is told.
	uncited := originMemory(t, f, scopeA, "gone-session-0001", "사용자는 저녁에 글을 쓴다.", nil)
	gone, _ := originArchive(t, f, *now, "gone-session-0001", SessionArchiveAbout{Title: "저녁 글쓰기"}, "저녁에 글을 써요")
	expired, err := f.svc.Repo.Get(testCtx, colSessionArchives, scopeA, gone)
	if err != nil {
		t.Fatal(err)
	}
	*now = expired.ExpiresAt.Add(time.Minute)
	c = originOf(t, f, f.human, uncited).Conversation
	if c.FullText != conversationExpired || c.ArchiveID != "" || c.ExpiredAt == nil || !c.ExpiredAt.Equal(*expired.ExpiresAt) || c.Title != "저녁 글쓰기" || c.Deleted {
		t.Fatalf("expired: %+v", c)
	}
}

// Two conversations behind one merged memory are both told; the same one twice is told once.
func TestMemoryConversationsOfMergedMemory(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	first := originMemory(t, f, scopeA, "merge-one", "사용자는 표를 좋아한다.", func(in *CaptureInput) { in.Event.ConversationTitle = "표 이야기" })
	second := originMemory(t, f, scopeA, "merge-two", "사용자는 그래프도 좋아한다.", nil)
	third := originMemory(t, f, scopeA, "merge-one", "사용자는 색을 줄인다.", nil)
	other := f.get(f.human, colMemories, scopeA, second).Sources
	same := f.get(f.human, colMemories, scopeA, third).Sources
	originEdit(f, colMemories, first, func(r *Record) { r.Sources = append(append(r.Sources, other...), same...) })
	item := originOf(t, f, f.human, first)
	if item.Conversation.Title != "표 이야기" || len(item.Others) != 1 || item.Others[0].SessionID != "merge-two" {
		t.Fatalf("merged at %v: %+v", *now, item)
	}
}

func TestConversationTitleAndLink(t *testing.T) {
	f, _ := archiveSearchFixture(t, nil)
	link := "https://chat.example.com/c/42"
	id := originMemory(t, f, scopeA, "", "사용자는 듀엣 가사를 쓴다.", func(in *CaptureInput) {
		in.Event.ConversationTitle, in.Event.ConversationURL = "듀엣 가사", link
	})
	if c := originOf(t, f, f.human, id).Conversation; !c.Known || c.Title != "듀엣 가사" || c.URL != link {
		t.Fatalf("named by the caller: %+v", c)
	}
	secret := "ghp_" + strings.Repeat("Ab3", 12)
	for name, bad := range map[string]struct {
		title, link string
		want        error
	}{
		"long title":      {strings.Repeat("가", conversationTitleMax+1), "", ErrInvalid},
		"two lines":       {"one\ntwo", "", ErrInvalid},
		"private span":    {"plan <private>x</private>", "", ErrInvalid},
		"secret title":    {"deploy with " + secret, "", ErrSecretDetected},
		"plain http":      {"", "http://chat.example.com/c/42", ErrInvalid},
		"script":          {"", "javascript:alert(1)", ErrInvalid},
		"user in link":    {"", "https://me:pw@chat.example.com/", ErrInvalid},
		"space in link":   {"", "https://chat.example.com/a b", ErrInvalid},
		"long link":       {"", "https://chat.example.com/" + strings.Repeat("a", conversationURLMax), ErrInvalid},
		"secret in link":  {"", "https://chat.example.com/?t=" + secret, ErrSecretDetected},
		"no host in link": {"", "https:///c/42", ErrInvalid},
		"password part":   {"", "https://chat.example.com/c/42?pw=hunter2secret", ErrInvalid},
		"token part":      {"", "https://chat.example.com/c/42?a=1&Access_Token=abc", ErrInvalid},
		"escaped name":    {"", "https://chat.example.com/c/42?%70w=hunter2secret", ErrInvalid},
		"key after #":     {"", "https://chat.example.com/c/42#key=c2VjcmV0LWtleS1mb3ItdGhpcy1jaGF0", ErrInvalid},
		"escaped secret":  {"", "https://chat.example.com/?t=" + strings.Replace(secret, "g", "%67", 1), ErrSecretDetected},
		"escaped twice":   {"", "https://chat.example.com/?t=" + strings.Replace(secret, "g", "%2567", 1), ErrSecretDetected},
		"turned link":     {"", "https://chat.example.com/\u202ec/42", ErrInvalid},
	} {
		in := captureInput(scopeA, "bad-title", explicit("사용자는 산책을 좋아한다."))
		in.Event.ConversationTitle, in.Event.ConversationURL = bad.title, bad.link
		if _, err := f.svc.Capture(testCtx, f.human, in); !errors.Is(err, bad.want) {
			t.Errorf("%s: %v, want %v", name, err, bad.want)
		}
	}
}

// A title in the agent's own log goes through the same check: with a secret it is left out, never shown.
func TestArchiveTitleWithSecretIsLeftOut(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	secret := "ghp_" + strings.Repeat("Ab3", 12)
	id, _ := originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "use " + secret, Folder: "/home/u/songbook"}, "안녕하세요")
	h, err := f.svc.Repo.Get(testCtx, colSessionArchives, scopeA, id)
	if err != nil || h.SessionArchive.Title != "" || h.SessionArchive.Folder != "/home/u/songbook" {
		t.Fatalf("stored: %+v %v", h.SessionArchive, err)
	}
	// A row written with one before the check still never shows it.
	originEdit(f, colSessionArchives, id, func(r *Record) {
		a := *r.SessionArchive
		a.Title = "use " + secret
		r.SessionArchive = &a
	})
	memory := originMemory(t, f, scopeA, originSession, "사용자는 인사를 먼저 한다.", nil)
	item := originOf(t, f, f.human, memory)
	if raw, _ := json.Marshal(item); strings.Contains(string(raw), secret) || item.Conversation.Title != "" {
		t.Fatalf("a secret was shown: %s", raw)
	}
}

// Sources written before they kept the session id have it inside source_ref, or not at all.
func TestOldSourceConversation(t *testing.T) {
	uuid := originSession
	for ref, want := range map[string]string{
		"capture:turn_completed:codex:" + uuid + ":event-1":              uuid,
		"capture:turn_completed:claude-code:pc:" + uuid + ":event-1":     uuid,
		"capture:explicit_remember:mcp:0123456789abcdef":                 "",
		"capture:turn_completed:codex:event-1":                           "",
		"capture:turn_completed:some-app:" + uuid + ":event":             "",
		"https://example.com/a":                                          "",
		"":                                                               "",
		"capture:turn_completed:codex:rollout-2026-12-01-" + uuid + ":1": "rollout-2026-12-01-" + uuid,
	} {
		if got := sourceRefSession(ref); got != want {
			t.Errorf("%q = %q, want %q", ref, got, want)
		}
	}
	f, now := archiveSearchFixture(t, nil)
	archive, _ := originArchive(t, f, *now, "rollout-2026-12-01T10-00-00-"+uuid, SessionArchiveAbout{Title: "예전 대화"}, "안녕하세요")
	id := originMemory(t, f, scopeA, "", "사용자는 아침 산책을 한다.", nil)
	source := f.get(f.human, colMemories, scopeA, id).Sources[0].SourceID
	originEdit(f, "sources", source, func(r *Record) { r.Conversation, r.SourceRef = nil, "capture:turn_completed:codex:"+uuid+":event-1" })
	if c := originOf(t, f, f.human, id).Conversation; c.ArchiveID != archive || c.Title != "예전 대화" {
		t.Fatalf("old source: %+v", c)
	}
	originEdit(f, "sources", source, func(r *Record) { r.SourceRef = "capture:turn_completed:codex:event-1" })
	if c := originOf(t, f, f.human, id).Conversation; c.Known || c.Agent != "codex" || c.ArchiveID != "" {
		t.Fatalf("old source without a session: %+v", c)
	}
}

// Deleting a session takes its text and its title; the memory stays and says the conversation is gone.
func TestMemoryConversationOfDeletedSession(t *testing.T) { testDeletedConversation(t, nil) }
func TestPostgresMemoryConversationOfDeletedSession(t *testing.T) {
	testDeletedConversation(t, isolatedPostgres(t))
}

func testDeletedConversation(t *testing.T, repo Repository) {
	f, now := archiveSearchFixture(t, repo)
	sid := "deleted-session"
	raw := jsonLine(map[string]string{"role": "user", "content": "비밀 계획을 세우자"})
	in := SessionArchiveCommitInput{Scope: scopeA, ID: ContentHash("deleted-archive"), SessionID: sid, Device: "test", Origin: "codex", Format: "jsonl", ObservedAt: *now,
		SHA256: ContentHash(string(raw)), Text: "tail", SessionArchiveAbout: SessionArchiveAbout{Title: "비밀 계획", Folder: "/home/u/plan"}}
	originUpload(t, f, &in, raw)
	if _, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	row := sessionManageUsage(t, f, *now, sid)
	id := originMemory(t, f, scopeA, sid, "사용자는 계획을 먼저 세운다.", nil)
	if c := originOf(t, f, f.human, id).Conversation; c.FullText != conversationAvailable {
		t.Fatalf("before: %+v", c)
	}
	if out, err := f.svc.DeleteSessions(testCtx, f.human, SessionDeleteInput{Scope: scopeA, IDs: []string{row}}); err != nil || out.Archives != 1 {
		t.Fatalf("delete: %+v %v", out, err)
	}
	item := originOf(t, f, f.human, id)
	raw, _ = json.Marshal(item)
	if c := item.Conversation; c.FullText != conversationExpired || !c.Deleted || c.ArchiveID != "" || c.ExpiredAt == nil || strings.Contains(string(raw), "비밀 계획") || strings.Contains(string(raw), "/home/u/plan") {
		t.Fatalf("after: %s", raw)
	}
	// The host is never asked for it, and a restore of it is refused although the memory cites it.
	lost, err := f.svc.LostSessionArchives(testCtx, f.human, SessionArchiveLostInput{Scope: scopeA, Devices: []string{"test"}})
	if err != nil || len(lost.Items) != 0 {
		t.Fatalf("a deleted session is asked for: %+v %v", lost, err)
	}
	in.Restore = true
	if out, err := f.svc.CommitSessionArchive(testCtx, f.human, in); err == nil && out.State == sessionArchiveStateActive {
		t.Fatalf("a deleted session came back: %+v", out)
	}
	h, err := f.svc.Repo.Get(testCtx, colSessionArchives, scopeA, in.ID)
	if err != nil || h.Status == statusActive || h.SessionArchive.Title != "" || len(h.SessionArchive.Chunks) != 0 {
		t.Fatalf("header after: %+v %v", h, err)
	}
}

// What an app's credential reads: who, title, project name and time, and no way to the text.
func TestConversationForAPIKey(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "가사 다듬기", Folder: "/home/u/projects/songbook"}, "후렴은 짧게")
	id := originMemory(t, f, scopeA, originSession, "사용자는 짧은 후렴을 좋아한다.", nil)
	key := testPrincipalToken("origin-key")
	f.auth.actors[key] = actor(apiKeyPrincipalPrefix+"0123456789abcdef0123456789abcdef", "agent", true, "read", "search", "context", "!read:"+colSessionArchives)
	item := originOf(t, f, key, id)
	c := item.Conversation
	if c.Title != "가사 다듬기" || c.Project != "songbook" || c.Agent != "codex" || c.FullText != conversationNone || c.ArchiveID != "" || c.At == nil {
		t.Fatalf("for a key: %+v", c)
	}
	recall, err := f.svc.AssistantRecall(testCtx, key, scopeA, AssistantRecallInput{Query: "후렴", Limit: 3})
	if err != nil || len(recall.Items) != 1 || recall.Items[0].Conversation == nil || recall.Items[0].Conversation.Title != "가사 다듬기" {
		t.Fatalf("assistant recall: %+v %v", recall, err)
	}
	for _, v := range []any{item, recall.Items[0].Conversation} { // the session: tag of a memory was there before
		raw, _ := json.Marshal(v)
		for _, private := range []string{"/home/u", "desk", originSession, "archive_id", "usage_session_id"} {
			if strings.Contains(string(raw), private) {
				t.Errorf("a key reads %q: %s", private, raw)
			}
		}
	}
	// A key that already may read conversations is told where the text is, still without paths.
	f.auth.actors[key] = actor(apiKeyPrincipalPrefix+"0123456789abcdef0123456789abcdef", "agent", true, "read", "search")
	if c = originOf(t, f, key, id).Conversation; c.FullText != conversationAvailable || c.ArchiveID == "" || c.Folder != "" || c.Device != "" {
		t.Fatalf("for a key with the right: %+v", c)
	}
}

// An agent on this computer without the right to conversations or the session list: the same as an app reads.
func TestConversationForAgentWithoutTheRights(t *testing.T) {
	f, now := archiveSearchFixture(t, nil)
	originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "가사 다듬기", Folder: "/home/u/projects/songbook"}, "후렴은 짧게")
	id := originMemory(t, f, scopeA, originSession, "사용자는 짧은 후렴을 좋아한다.", nil)
	sessionManageUsage(t, f, *now, "counted-session")
	counted := originMemory(t, f, scopeA, "counted-session", "사용자는 코드를 표로 정리한다.", nil)
	agent := testPrincipalToken("origin-agent")
	see := func(rights ...string) (MemoryConversation, MemoryConversation) {
		t.Helper()
		f.auth.actors[agent] = actor("agent-1", "agent", true, append([]string{"read", "search"}, rights...)...)
		return originOf(t, f, agent, id).Conversation, originOf(t, f, agent, counted).Conversation
	}
	a, b := see("!read:"+colSessionArchives, "!read:"+colRouting)
	for _, c := range []MemoryConversation{a, b} {
		if c.Title == "" || c.Project == "" || c.Folder != "" || c.Device != "" || c.SessionID != "" || c.UsageSessionID != "" || c.ArchiveID != "" {
			t.Fatalf("without either right: %+v", c)
		}
	}
	if _, b = see("!read:" + colSessionArchives); b.SessionID != "counted-session" || b.UsageSessionID == "" {
		t.Fatalf("with the session list: %+v", b)
	}
	if a, b = see("!read:" + colRouting); a.SessionID != originSession || a.Device != "desk" || a.Folder == "" || b.UsageSessionID != "" {
		t.Fatalf("with the conversations: %+v %+v", a, b)
	}
}

// A chat link opens the chat for whoever holds it, so another app never gets it.
func TestChatLinkGoesToItsOwnApp(t *testing.T) {
	f, _ := archiveSearchFixture(t, nil)
	link := "https://chat.example.com/c/42"
	mine, other, agent := testPrincipalToken("link-mine"), testPrincipalToken("link-other"), testPrincipalToken("link-agent")
	f.auth.actors[mine] = actor(apiKeyPrincipalPrefix+strings.Repeat("a", 32), "agent", true, "read", "search")
	f.auth.actors[other] = actor(oauthPrincipalPrefix+strings.Repeat("b", 32), "agent", true, "read", "search")
	f.auth.actors[agent] = actor("agent-1", "agent", true, "read", "search", "!read:"+colSessionArchives)
	id := originMemory(t, f, scopeA, "", "사용자는 듀엣 가사를 쓴다.", func(in *CaptureInput) {
		in.Event.ConversationTitle, in.Event.ConversationURL = "듀엣 가사", link
	})
	source := f.get(f.human, colMemories, scopeA, id).Sources[0].SourceID
	originEdit(f, "sources", source, func(r *Record) { r.CreatedBy = apiKeyPrincipalPrefix + strings.Repeat("a", 32) })
	for name, c := range map[string]struct{ token, want string }{
		"its own key": {mine, link}, "another app": {other, ""}, "an agent without conversations": {agent, ""}, "the owner": {f.human, link},
	} {
		if got := originOf(t, f, c.token, id).Conversation; got.URL != c.want || got.Title != "듀엣 가사" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A link saved before the check is not given out when it carries a credential.
	originEdit(f, "sources", source, func(r *Record) {
		c := *r.Conversation
		c.URL = link + "?pw=hunter2secret"
		r.Conversation = &c
	})
	if got := originOf(t, f, f.human, id).Conversation; got.URL != "" {
		t.Fatalf("a link with a password: %q", got.URL)
	}
}

func TestConversationTitleReadsInOrder(t *testing.T) {
	if got := conversationTitle("invoice \u202egpj.exe\u2069 \u200fend"); got != "invoice gpj.exe end" {
		t.Fatalf("%q", got)
	}
}

// The name of a home folder is the name of the account, not a project.
func TestHomeFolderIsNoProject(t *testing.T) {
	for path, want := range map[string]string{
		"/home/u": "", "/home/u/": "", "/Users/Someone": "", "/root": "", `C:\Users\someone`: "", "c:/Users/someone": "", "/mnt/c/Users/someone": "", "/c/Users/someone": "",
		"/home/u/songbook": "songbook", "/Users/someone/work/app": "app", `D:\code\site`: "site", "owner/repository": "repository", "/srv/home": "home", "/root/tool": "tool",
	} {
		if got := lastFolder(path); got != want {
			t.Errorf("%q = %q, want %q", path, got, want)
		}
	}
	for _, c := range []struct{ project, folder, want string }{
		{"u", "/home/u", ""}, {"Someone", `C:\Users\someone`, ""}, {"", "/home/u", ""}, {"owner/tool", "/home/u", "tool"}, {"songbook", "/home/u/songbook", "songbook"}, {"arkism", "", "arkism"},
	} {
		if got := sessionProject(c.project, c.folder); got != c.want {
			t.Errorf("%q in %q = %q, want %q", c.project, c.folder, got, c.want)
		}
	}
	f, now := archiveSearchFixture(t, nil)
	originArchive(t, f, *now, originSession, SessionArchiveAbout{Title: "짧은 이야기", Folder: "/home/someone"}, "안녕하세요")
	id := originMemory(t, f, scopeA, originSession, "사용자는 인사를 먼저 한다.", nil)
	if c := originOf(t, f, f.human, id).Conversation; c.Title != "짧은 이야기" || c.Project != "" || c.Folder != "/home/someone" {
		t.Fatalf("in a home folder: %+v", c)
	}
}

func TestAssistantRememberNamesItsConversation(t *testing.T) {
	kh := newKeyHarness(t)
	kh.f.instantSpace(t)
	kh.f.instantService()
	key, _ := kh.create("write", "")
	body := map[string]any{"text": "I prefer duet lyrics in every song", "basis": "explicit_user", "conversation_title": "듀엣 가사 쓰기", "conversation_url": "https://chat.example.com/c/7"}
	if code, _, raw := kh.call("POST", "/v1/assistant/remember", key, body); code != 200 {
		t.Fatalf("remember: %d %s", code, raw)
	}
	code, out, raw := kh.call("POST", "/v1/assistant/recall", key, map[string]any{"query": "duet lyrics", "limit": 3})
	if code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("recall: %d %s", code, raw)
	}
	c, _ := out["items"].([]any)[0].(map[string]any)["conversation"].(map[string]any)
	if c["title"] != "듀엣 가사 쓰기" || c["url"] != "https://chat.example.com/c/7" || c["known"] != true {
		t.Fatalf("recalled: %s", raw)
	}
	body["conversation_url"] = "http://chat.example.com/c/7"
	if code, _, _ = kh.call("POST", "/v1/assistant/remember", key, body); code != http.StatusBadRequest {
		t.Fatalf("plain http link: %d", code)
	}
	body["conversation_title"], body["conversation_url"] = "ghp_"+strings.Repeat("Ab3", 12), ""
	if code, _, _ = kh.call("POST", "/v1/assistant/remember", key, body); code != http.StatusUnprocessableEntity {
		t.Fatalf("secret title: %d", code)
	}
}

// Another person's memory, and one that does not exist, are both missing; asking takes at most 50 ids.
func TestPostgresMemoryConversationsStayInScope(t *testing.T) {
	e := newUserScopeEnv(t)
	mine := e.remember(t, e.alice, e.alice, e.aliceS, "The quokka report is due on Friday.")
	theirs := e.remember(t, e.bob, e.bob, e.bobS, "The quokka budget is confidential.")
	var out MemoryConversationsOutput
	if code := e.call(t, e.alice, "POST", "/v1/memories/conversations", MemoryConversationsInput{Scope: e.aliceS, IDs: []string{mine.ID, theirs.ID, "nothing"}}, &out); code != 200 {
		t.Fatal(code)
	}
	if len(out.Items) != 1 || out.Items[0].ID != mine.ID || !slices.Equal(out.Missing, []string{theirs.ID, "nothing"}) {
		t.Fatalf("%+v", out)
	}
	e.want(t, http.StatusForbidden, e.alice, "POST", "/v1/memories/conversations", MemoryConversationsInput{Scope: e.bobS, IDs: []string{theirs.ID}})
	e.want(t, http.StatusBadRequest, e.alice, "POST", "/v1/memories/conversations", MemoryConversationsInput{Scope: e.aliceS})
	many := make([]string, conversationBatchMax+1)
	for i := range many {
		many[i] = fmt.Sprintf("m-%d", i)
	}
	e.want(t, http.StatusBadRequest, e.alice, "POST", "/v1/memories/conversations", MemoryConversationsInput{Scope: e.aliceS, IDs: many})
}

// Fifty memories of fifty conversations cost as many queries as one.
func TestPostgresMemoryConversationsQueryCount(t *testing.T) {
	p := isolatedPostgres(t)
	f, now := archiveSearchFixture(t, p)
	f.svc.CandidateDailyLimit = 200
	archive, _ := originArchive(t, f, *now, "count-0", SessionArchiveAbout{Title: "첫 대화"}, "안녕하세요")
	var ids []string
	for i := range conversationBatchMax {
		sid := fmt.Sprintf("count-%d", i)
		if i > 0 {
			sessionManageUsage(t, f, *now, sid)
		}
		ids = append(ids, originMemory(t, f, scopeA, sid, fmt.Sprintf("사용자는 %d번 방식을 고른다.", i), nil))
	}
	counter := &statementCounter{}
	cfg := p.pool.Config()
	cfg.ConnConfig.Tracer = counter
	counted, err := pgxpool.NewWithConfig(testCtx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer counted.Close()
	old := p.pool
	p.pool = counted
	defer func() { p.pool = old }()
	ask := func(ids []string) (int64, MemoryConversationsOutput) {
		before := counter.n.Load()
		out, err := f.svc.MemoryConversations(testCtx, f.human, MemoryConversationsInput{Scope: scopeA, IDs: ids})
		if err != nil || len(out.Items) != len(ids) {
			t.Fatalf("%d of %d: %v", len(out.Items), len(ids), err)
		}
		return counter.n.Load() - before, out
	}
	ask(ids[:1]) // opens the connection
	one, _ := ask(ids[:1])
	all, out := ask(ids)
	t.Logf("queries: %d for one memory, %d for %d", one, all, len(ids))
	if one == 0 || all > one {
		t.Fatalf("%d queries for %d memories, %d for one", all, len(ids), one)
	}
	if first := out.Items[0].Conversation; first.ArchiveID != archive || first.Title != "첫 대화" {
		t.Fatalf("first: %+v", first)
	}
	for i, item := range out.Items[1:] {
		if want := fmt.Sprintf("세션 count-%d", i+1); item.Conversation.Title != want {
			t.Fatalf("memory %d names %q, want %q", i+1, item.Conversation.Title, want)
		}
	}
}
