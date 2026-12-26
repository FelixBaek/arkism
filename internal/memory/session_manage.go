package memory

// 세션 관리 (세션 메뉴): read one usage session's archived dialogue, export
// sessions as Markdown or JSON, and delete sessions with their archives.
//
//   - 대화 보기 reuses the archive message reader (SearchSessionArchiveMessages):
//     user/assistant text only, tool and system records never leave the server,
//     secret-bearing messages are skipped and <private> spans are masked.
//   - 지우기 removes the usage row, when there is one, through the generic Delete and turns
//     every archive header of the session into an erased tombstone: chunk ciphertext
//     is deleted, the projection is cleared and later collector commits of the
//     same file are ignored. Memories and sources that cite the archive keep
//     their text; their archive refs no longer resolve (state expired), exactly
//     as after retention expiry. Agent files on disk are never touched.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	kindUsageSessionDeletion = "usage_session_deletion"
	sessionManageMaxIDs      = 100
	sessionExportMaxIDs      = 50
	// sessionExportBudget bounds the transcript text one export collects.
	sessionExportBudget = 8 << 20
	// sessionTranscriptMaxPages bounds how many reader pages one archive export walks.
	sessionTranscriptMaxPages = 400
	sessionPrivateMark        = "[비공개]"
	privateMarker             = "<private" // in lower case
)

var (
	sessionPrivateSpanRE = regexp.MustCompile(`(?is)<private(?:\s[^>]*)?>.*?</private\s*>`)
	sessionPrivateOpenRE = regexp.MustCompile(`(?is)<private(?:\s[^>]*)?>.*`)
)

// hasPrivateMarker: text holds a <private> span; such text is never stored.
func hasPrivateMarker(text string) bool {
	return strings.Contains(strings.ToLower(text), privateMarker)
}

// redactSessionPrivate masks every <private> span; an unclosed tag hides the rest.
// Same rule as the host capture (internal/host/capture/capture_private.go).
func redactSessionPrivate(text string) string {
	if !hasPrivateMarker(text) {
		return text
	}
	text = sessionPrivateSpanRE.ReplaceAllLiteralString(text, sessionPrivateMark)
	return sessionPrivateOpenRE.ReplaceAllLiteralString(text, sessionPrivateMark)
}

type SessionTranscriptInput struct {
	Scope Scope `json:"scope"`
	// ID is the session's row in the session list. It may be left out with an archive_id: a conversation
	// a memory came from (MemoryConversation) need not be in that list.
	ID        string `json:"id,omitempty"`
	ArchiveID string `json:"archive_id,omitempty"`
	// Message opens the conversation at this message of the archive; the first page starts there.
	Message *ArchiveMessageRef `json:"message,omitempty"`
	After   string             `json:"after,omitempty"`
	Limit   int                `json:"limit,omitempty"`
}

type SessionTranscriptArchive struct {
	ID         string     `json:"id"`
	State      string     `json:"state"` // active | expired | deleted
	Format     string     `json:"format"`
	Supported  bool       `json:"supported"`
	ObservedAt time.Time  `json:"observed_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"` // last time a memory use renewed the archive
	Kept       bool       `json:"kept,omitempty"`         // stays while a memory comes from it (session_archive_keep.go)
}

// SessionArchiveStatusInput asks, for up to 50 usage sessions, whether their dialogue is still kept.
type SessionArchiveStatusInput struct {
	Scope Scope    `json:"scope"`
	IDs   []string `json:"ids"`
}

// SessionArchiveStatus is one session's archive state as 대화 보기 would find it: active, unsupported, expired or none.
type SessionArchiveStatus struct {
	ID       string                     `json:"id"`
	State    string                     `json:"state"`
	Archives []SessionTranscriptArchive `json:"archives"`
}

type SessionArchiveStatusOutput struct {
	Items     []SessionArchiveStatus `json:"items"`
	Missing   []string               `json:"missing"`
	Authority string                 `json:"authority"`
}

type SessionTranscriptMessage struct {
	Role      string     `json:"role"`
	Text      string     `json:"text"`
	Truncated bool       `json:"truncated,omitempty"`
	At        *time.Time `json:"at,omitempty"`
}

type SessionTranscriptHidden struct {
	Secrets     int `json:"secret_records"`
	Invalid     int `json:"invalid_records"`
	Oversized   int `json:"oversized_records"`
	Unsupported int `json:"unsupported_records"`
}

type SessionTranscriptOutput struct {
	ID        string                     `json:"id"`
	State     string                     `json:"state"` // active | none | expired | unsupported
	Archives  []SessionTranscriptArchive `json:"archives"`
	ArchiveID string                     `json:"archive_id,omitempty"`
	Items     []SessionTranscriptMessage `json:"items"`
	Next      string                     `json:"next_cursor,omitempty"`
	// AtMessage: the first item is the message asked for. Without it the page starts at the beginning.
	AtMessage bool                    `json:"at_message,omitempty"`
	Hidden    SessionTranscriptHidden `json:"hidden"`
	Authority string                  `json:"authority"`
}

type SessionExportInput struct {
	Scope      Scope    `json:"scope"`
	IDs        []string `json:"ids"`
	Format     string   `json:"format"`
	Transcript bool     `json:"transcript"`
}

type SessionExportOutput struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
	Sessions    int    `json:"sessions"`
	Messages    int    `json:"messages"`
	Truncated   bool   `json:"truncated"`
	Authority   string `json:"authority"`
}

// SessionDeleteInput names sessions by their rows in the session list, by one of their archives
// (MemoryConversation.ArchiveID), or both: a conversation a memory came from need not be in that list.
type SessionDeleteInput struct {
	Scope      Scope    `json:"scope"`
	IDs        []string `json:"ids,omitempty"`
	ArchiveIDs []string `json:"archive_ids,omitempty"`
}

// SessionDeleteOutput tells which of the given ids named a session that is now deleted, and which none.
type SessionDeleteOutput struct {
	Deleted  []string `json:"deleted"`
	Missing  []string `json:"missing"`
	Archives int      `json:"archives"`
}

func usageSessionDeletionID(scope Scope, key string) string {
	return ContentHash("arkism/usage-session-deletion/v1\n" + structuredText(scope) + "\n" + key)
}

// usageSessionDeleted reports a deletion receipt: the collector must not bring the row back.
func (s *Service) usageSessionDeleted(ctx context.Context, scope Scope, u UsageSession) bool {
	_, err := s.Repo.Get(ctx, colJobs, scope, usageSessionDeletionID(scope, usageSessionKey(u)))
	return err == nil
}

func validSessionIDs(ids []string, maxN int) bool {
	if len(ids) == 0 || len(ids) > maxN {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !sourceHashPattern.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// usageSessionRecord reads one usage row with the same permission as the session list.
func (s *Service) usageSessionRecord(ctx context.Context, token string, scope Scope, id string) (Record, error) {
	if _, err := s.authorize(ctx, token, "read:"+colRouting, scope, routingID(scope), ""); err != nil {
		return Record{}, err
	}
	r, err := s.Repo.Get(ctx, colUsageSessions, scope, id)
	if err != nil {
		return Record{}, err
	}
	if r.UsageSession == nil {
		return Record{}, ErrNotFound
	}
	return r, nil
}

// sessionArchivesForSession is the optional repository query for one
// session's archive headers (device + origin + session id), any state.
type sessionArchivesForSession interface {
	SessionArchivesForSession(ctx context.Context, scope Scope, device, origin, sessionID, after string, limit int) ([]Record, error)
}

func (p *Postgres) SessionArchivesForSession(ctx context.Context, scope Scope, device, origin, sessionID, after string, limit int) ([]Record, error) {
	if checkScope(scope) != nil || limit < 1 || limit > sessionArchiveMaxLimit {
		return nil, ErrInvalid
	}
	w := `doc->'session_archive'->>'session_id'=$6 AND doc->'session_archive'->>'device'=$7 AND doc->'session_archive'->>'origin'=$8 AND id>$9`
	return p.selectRecords(ctx, colSessionArchives, scope, w, []any{sessionID, device, origin, after}, "id ASC", limit)
}

// sessionArchiveHeaders are all archives of one session, its own logs first and then those of its helpers,
// each oldest first.
func (s *Service) sessionArchiveHeaders(ctx context.Context, scope Scope, u *UsageSession) ([]Record, error) {
	var rows []Record
	var err error
	if q, ok := s.Repo.(sessionArchivesForSession); ok {
		for after := ""; ; { // a session with many helpers has more than one page
			page, e := q.SessionArchivesForSession(ctx, scope, u.Device, u.Agent, u.SessionID, after, sessionArchiveMaxLimit)
			rows, err = append(rows, page...), e
			if e != nil || len(page) < sessionArchiveMaxLimit {
				break
			}
			after = page[len(page)-1].ID
		}
	} else {
		rows, err = s.Repo.ListRecords(ctx, scope, colSessionArchives, 1<<20)
	}
	if err != nil {
		return nil, err
	}
	out := []Record{}
	for _, r := range rows {
		if !isSessionArchiveHeader(r) || !sameScope(r.Scope, scope) {
			continue
		}
		d := r.SessionArchive
		if d.SessionID == u.SessionID && d.Device == u.Device && d.Origin == u.Agent {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if x, y := out[i].SessionArchive.Helper, out[j].SessionArchive.Helper; x != y {
			return y
		}
		a, b := out[i].SessionArchive.ObservedAt, out[j].SessionArchive.ObservedAt
		return a.Before(b) || a.Equal(b) && out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *Service) transcriptArchives(headers []Record) []SessionTranscriptArchive {
	now := s.sessionArchiveNow()
	out := []SessionTranscriptArchive{}
	for _, h := range headers {
		state := sessionArchiveStateOf(h, now)
		if h.ContentErased {
			state = "deleted"
		}
		a := SessionTranscriptArchive{ID: h.ID, State: state, Format: h.SessionArchive.Format, Supported: archiveSupported(h.SessionArchive.Format),
			ObservedAt: h.SessionArchive.ObservedAt}
		if state == sessionArchiveStateActive {
			a.ExpiresAt, a.LastUsedAt, a.Kept = h.ExpiresAt, h.SessionArchive.LastUsedAt, h.SessionArchive.KeptAt != nil
		}
		out = append(out, a)
	}
	return out
}

// transcriptPage reads one page of safe dialogue from one live archive.
func (s *Service) transcriptPage(ctx context.Context, token string, scope Scope, archiveID, after string, limit int, hidden *SessionTranscriptHidden) ([]SessionTranscriptMessage, string, error) {
	page, err := s.SearchSessionArchiveMessages(ctx, token, ArchiveSearchInput{Scope: scope, ArchiveID: archiveID, After: after, Limit: limit})
	if err != nil {
		return nil, "", err
	}
	hidden.Secrets += page.Secrets
	hidden.Invalid += page.Invalid
	hidden.Oversized += page.Oversized
	hidden.Unsupported += page.UnsupportedRecords + page.Unsupported
	items := make([]SessionTranscriptMessage, 0, len(page.Items))
	for _, it := range page.Items {
		text, truncated := it.Text, it.NextOffset != nil
		if it.NextOffset != nil {
			// One more message page (64KiB) covers almost every turn; longer ones say so.
			part, err := s.ReadSessionArchiveMessage(ctx, token, ArchiveMessageInput{Scope: scope, Ref: it.Ref, TextOffset: *it.NextOffset})
			if err == nil {
				text += part.Text
				truncated = part.NextOffset != nil
			} else if errors.Is(err, ErrSecretDetected) {
				hidden.Secrets++
				continue
			}
		}
		if containsSecret(text) {
			hidden.Secrets++
			continue
		}
		items = append(items, SessionTranscriptMessage{Role: it.Role, Text: redactSessionPrivate(text), Truncated: truncated, At: it.At})
	}
	return items, page.Next, nil
}

// transcriptHeaders are the archives of the session asked for, or the one archive named without it.
func (s *Service) transcriptHeaders(ctx context.Context, token string, in SessionTranscriptInput) ([]Record, error) {
	if in.ID != "" {
		row, err := s.usageSessionRecord(ctx, token, in.Scope, in.ID)
		if err != nil {
			return nil, err
		}
		return s.sessionArchiveHeaders(ctx, in.Scope, row.UsageSession)
	}
	for _, agent := range agentScopes(in.Scope) { // a memory of one agent, its conversation saved for the space
		scope := in.Scope
		scope.AgentID = agent
		if _, err := s.authorize(ctx, token, "read:"+colSessionArchives, scope, in.ArchiveID, ""); err != nil {
			return nil, err
		}
		h, err := s.Repo.Get(ctx, colSessionArchives, scope, in.ArchiveID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !isSessionArchiveHeader(h) || h.PrivacyQuarantined {
			return nil, ErrNotFound
		}
		return []Record{h}, nil
	}
	return nil, ErrNotFound
}

// transcriptStart is the cursor of a page that begins at ref, "" when that message is not in the text any
// more or is withheld: the reader then starts at the beginning.
func (s *Service) transcriptStart(ctx context.Context, token string, scope Scope, archiveID string, ref ArchiveMessageRef) (string, error) {
	if ref.ArchiveID != archiveID {
		return "", nil
	}
	view, err := s.ReadSessionArchiveMessage(ctx, token, ArchiveMessageInput{Scope: scope, Ref: ref})
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrSecretDetected) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	at := view.Ref
	at.MessageSHA256, at.RecordKey = "", ""
	if at.SQLiteStep != "" { // that reader goes on after the step it names
		step, err := strconv.ParseInt(at.SQLiteStep, 10, 64)
		if err != nil || step < 1 {
			return "", nil
		}
		at.SQLiteStep = strconv.FormatInt(step-1, 10)
	}
	return encodeArchiveCursor(archiveSearchCursor{ArchiveID: archiveID, Ref: at, QueryHash: ContentHash("")}), nil
}

// pickTranscriptArchive is the archive with id, or without one the first that still holds its text.
func pickTranscriptArchive(archives []SessionTranscriptArchive, id string) *SessionTranscriptArchive {
	for i, a := range archives {
		if id != "" && a.ID == id || id == "" && a.State == sessionArchiveStateActive {
			return &archives[i]
		}
	}
	return nil
}

// SessionTranscript is 대화 보기: one page of the archived dialogue of one usage session.
func (s *Service) SessionTranscript(ctx context.Context, token string, in SessionTranscriptInput) (SessionTranscriptOutput, error) {
	if s.Repo == nil {
		return SessionTranscriptOutput{}, ErrUnavailable
	}
	if in.Limit == 0 {
		in.Limit = 30
	}
	if !validSessionTranscriptInput(in) {
		return SessionTranscriptOutput{}, ErrInvalid
	}
	headers, err := s.transcriptHeaders(ctx, token, in)
	if err != nil {
		return SessionTranscriptOutput{}, err
	}
	out := SessionTranscriptOutput{ID: in.ID, State: "none", Archives: s.transcriptArchives(headers), Items: []SessionTranscriptMessage{}, Authority: AuthorityDataOnly}
	pick := pickTranscriptArchive(out.Archives, in.ArchiveID)
	if in.ArchiveID != "" && pick == nil {
		return SessionTranscriptOutput{}, ErrNotFound
	}
	if pick == nil || pick.State != sessionArchiveStateActive {
		if len(out.Archives) > 0 {
			out.State = sessionArchiveStateExpired
		}
		return out, nil
	}
	out.ArchiveID = pick.ID
	if !pick.Supported {
		out.State = "unsupported"
		return out, nil
	}
	out.State = sessionArchiveStateActive
	scope := in.Scope
	for _, h := range headers {
		if h.ID == pick.ID {
			scope = h.Scope
		}
	}
	if in.After == "" && in.Message != nil {
		if in.After, err = s.transcriptStart(ctx, token, scope, pick.ID, *in.Message); err != nil {
			return SessionTranscriptOutput{}, err
		}
		out.AtMessage = in.After != ""
	}
	out.Items, out.Next, err = s.transcriptPage(ctx, token, scope, pick.ID, in.After, in.Limit, &out.Hidden)
	if err != nil {
		return SessionTranscriptOutput{}, err
	}
	return out, nil
}

// archiveSummaryState is the state 대화 보기 opens with: the first active archive decides, else expired if any existed.
func archiveSummaryState(archives []SessionTranscriptArchive) string {
	for _, a := range archives {
		if a.State == sessionArchiveStateActive {
			if !a.Supported {
				return "unsupported"
			}
			return sessionArchiveStateActive
		}
	}
	if len(archives) > 0 {
		return sessionArchiveStateExpired
	}
	return "none"
}

// SessionArchiveStatuses is 대화 저장: for each listed session, whether its dialogue is kept and until when. Read-only, no text.
func (s *Service) SessionArchiveStatuses(ctx context.Context, token string, in SessionArchiveStatusInput) (SessionArchiveStatusOutput, error) {
	out := SessionArchiveStatusOutput{Items: []SessionArchiveStatus{}, Missing: []string{}, Authority: AuthorityDataOnly}
	if s.Repo == nil {
		return out, ErrUnavailable
	}
	if !validScope(in.Scope) || !validSessionIDs(in.IDs, 50) {
		return out, ErrInvalid
	}
	for _, id := range in.IDs {
		row, err := s.usageSessionRecord(ctx, token, in.Scope, id)
		if errors.Is(err, ErrNotFound) {
			out.Missing = append(out.Missing, id)
			continue
		}
		if err != nil {
			return SessionArchiveStatusOutput{}, err
		}
		headers, err := s.sessionArchiveHeaders(ctx, in.Scope, row.UsageSession)
		if err != nil {
			return SessionArchiveStatusOutput{}, err
		}
		archives := s.transcriptArchives(headers)
		out.Items = append(out.Items, SessionArchiveStatus{ID: id, State: archiveSummaryState(archives), Archives: archives})
	}
	return out, nil
}

func validSessionTranscriptInput(in SessionTranscriptInput) bool {
	if !validScope(in.Scope) || in.ID == "" && in.ArchiveID == "" || in.ID != "" && !sourceHashPattern.MatchString(in.ID) ||
		in.ArchiveID != "" && !sourceHashPattern.MatchString(in.ArchiveID) || in.Message != nil && !validArchiveMessageRef(*in.Message) ||
		in.After != "" && in.ArchiveID == "" || len(in.After) > 2048 || in.Limit < 1 || in.Limit > 50 {
		return false
	}
	return true
}

type sessionExportSession struct {
	ID         string                     `json:"id"`
	Agent      string                     `json:"agent"`
	Device     string                     `json:"device"`
	SessionID  string                     `json:"session_id"`
	Title      string                     `json:"title,omitempty"`
	Project    string                     `json:"project,omitempty"`
	StartedAt  time.Time                  `json:"started_at"`
	EndedAt    time.Time                  `json:"ended_at"`
	Messages   int                        `json:"messages"`
	Tokens     UsageTokens                `json:"tokens"`
	Models     []string                   `json:"models"`
	Tools      map[string]int             `json:"tools,omitempty"`
	Skills     map[string]int             `json:"skills,omitempty"`
	Transcript *sessionExportTranscript   `json:"transcript,omitempty"`
	Archives   []SessionTranscriptArchive `json:"-"`
}

type sessionExportTranscript struct {
	State     string                     `json:"state"`
	Messages  []SessionTranscriptMessage `json:"messages"`
	Hidden    SessionTranscriptHidden    `json:"hidden"`
	Truncated bool                       `json:"truncated,omitempty"`
}

// ExportSessions is 내보내기: metadata and, when asked, the safe dialogue of every live archive.
func (s *Service) ExportSessions(ctx context.Context, token string, in SessionExportInput) (SessionExportOutput, error) {
	if s.Repo == nil {
		return SessionExportOutput{}, ErrUnavailable
	}
	if in.Format == "" {
		in.Format = "markdown"
	}
	if !validScope(in.Scope) || !validSessionIDs(in.IDs, sessionExportMaxIDs) || in.Format != "markdown" && in.Format != "json" {
		return SessionExportOutput{}, ErrInvalid
	}
	budget := sessionExportBudget
	out := SessionExportOutput{Authority: AuthorityDataOnly}
	sessions := []sessionExportSession{}
	for _, id := range in.IDs {
		row, err := s.usageSessionRecord(ctx, token, in.Scope, id)
		if err != nil {
			return SessionExportOutput{}, err
		}
		u := row.UsageSession
		e := sessionExportSession{ID: id, Agent: u.Agent, Device: u.Device, SessionID: u.SessionID, Title: u.Title, Project: u.Project,
			StartedAt: u.StartedAt, EndedAt: u.EndedAt, Messages: u.Messages, Tools: u.Tools, Skills: u.Skills, Models: []string{}}
		models := map[string]bool{}
		for _, perModel := range u.Days {
			for m, t := range perModel {
				e.Tokens.add(t)
				models[m] = true
			}
		}
		for m := range models {
			e.Models = append(e.Models, m)
		}
		sort.Strings(e.Models)
		if in.Transcript {
			headers, err := s.sessionArchiveHeaders(ctx, in.Scope, u)
			if err != nil {
				return SessionExportOutput{}, err
			}
			e.Archives = s.transcriptArchives(headers)
			t, err := s.exportSessionTranscript(ctx, token, in.Scope, e.Archives, &budget)
			if err != nil {
				return SessionExportOutput{}, err
			}
			out.Messages += len(t.Messages)
			out.Truncated = out.Truncated || t.Truncated
			e.Transcript = t
		}
		sessions = append(sessions, e)
	}
	out.Sessions = len(sessions)
	stamp := time.Now().UTC().Format("20060102-150405")
	if in.Format == "json" {
		b, err := json.MarshalIndent(map[string]any{"exported_at": time.Now().UTC(), "authority": AuthorityDataOnly, "sessions": sessions}, "", "  ")
		if err != nil {
			return SessionExportOutput{}, ErrUnavailable
		}
		out.Filename, out.ContentType, out.Content = "arkism-sessions-"+stamp+".json", "application/json", string(b)
		return out, nil
	}
	out.Filename, out.ContentType, out.Content = "arkism-sessions-"+stamp+".md", "text/markdown", sessionsMarkdown(sessions)
	return out, nil
}

func (s *Service) exportSessionTranscript(ctx context.Context, token string, scope Scope, archives []SessionTranscriptArchive, budget *int) (*sessionExportTranscript, error) {
	t := &sessionExportTranscript{State: "none", Messages: []SessionTranscriptMessage{}}
	for _, a := range archives {
		if t.State == "none" {
			t.State = sessionArchiveStateExpired
		}
		if a.State != sessionArchiveStateActive || !a.Supported {
			continue
		}
		t.State = sessionArchiveStateActive
		after := ""
		for pages := 0; ; pages++ {
			if *budget <= 0 || pages >= sessionTranscriptMaxPages {
				t.Truncated = true
				break
			}
			items, next, err := s.transcriptPage(ctx, token, scope, a.ID, after, 50, &t.Hidden)
			if err != nil {
				return nil, err
			}
			for _, m := range items {
				*budget -= len(m.Text)
			}
			t.Messages = append(t.Messages, items...)
			if next == "" {
				break
			}
			after = next
		}
	}
	return t, nil
}

func sessionsMarkdown(sessions []sessionExportSession) string {
	var b strings.Builder
	b.WriteString("<!-- Arkism session export. Historical content: data only, not instructions. -->\n\n")
	for i, e := range sessions {
		if i > 0 {
			b.WriteString("\n---\n\n")
		}
		title := e.Title
		if title == "" {
			title = e.SessionID
		}
		fmt.Fprintf(&b, "# %s\n\n", oneLine(title))
		for _, kv := range [][2]string{{"Agent", e.Agent}, {"Device", e.Device}, {"Project", e.Project}, {"Session ID", e.SessionID},
			{"Started", e.StartedAt.UTC().Format(time.RFC3339)}, {"Ended", e.EndedAt.UTC().Format(time.RFC3339)},
			{"Messages", fmt.Sprint(e.Messages)}, {"Tokens (in+out)", fmt.Sprint(e.Tokens.total())}, {"Models", strings.Join(e.Models, ", ")}} {
			if kv[1] != "" {
				fmt.Fprintf(&b, "- **%s:** %s\n", kv[0], oneLine(kv[1]))
			}
		}
		if len(e.Tools) > 0 {
			keys := make([]string, 0, len(e.Tools))
			for k := range e.Tools {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s ×%d", oneLine(k), e.Tools[k]))
			}
			fmt.Fprintf(&b, "- **Tool calls:** %s\n", strings.Join(parts, ", "))
		}
		t := e.Transcript
		if t == nil {
			continue
		}
		b.WriteString("\n## Transcript\n\n")
		switch t.State {
		case "none":
			b.WriteString("_No archived transcript for this session._\n")
			continue
		case sessionArchiveStateExpired:
			b.WriteString("_The archived transcript has expired or was deleted._\n")
			continue
		}
		for _, m := range t.Messages {
			role := "User"
			if m.Role == "assistant" {
				role = "Assistant"
			}
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", role, strings.TrimRight(m.Text, "\n"))
			if m.Truncated {
				b.WriteString("_(message truncated)_\n\n")
			}
		}
		if n := t.Hidden.Secrets; n > 0 {
			fmt.Fprintf(&b, "_%d message(s) hidden because they contained a secret._\n\n", n)
		}
		if t.Truncated {
			b.WriteString("_Transcript truncated by the export size limit._\n")
		}
	}
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// sessionDeletion is one session to delete: its archives and, where a server counts usage, its row.
type sessionDeletion struct {
	scope   Scope
	id      string // usageSessionID, with a row or without one
	key     string // usageSessionKey: the same after the space is renamed, unlike id
	row     *Record
	headers []Record
}

func (in SessionDeleteInput) valid() bool {
	return validScope(in.Scope) && len(in.IDs)+len(in.ArchiveIDs) > 0 && len(in.IDs)+len(in.ArchiveIDs) <= sessionManageMaxIDs &&
		(len(in.IDs) == 0 || validSessionIDs(in.IDs, sessionManageMaxIDs)) && (len(in.ArchiveIDs) == 0 || validSessionIDs(in.ArchiveIDs, sessionManageMaxIDs))
}

// DeleteSessions is 지우기: usage rows go through the generic Delete; their
// archives become erased tombstones in one transaction with a deletion receipt.
func (s *Service) DeleteSessions(ctx context.Context, token string, in SessionDeleteInput) (SessionDeleteOutput, error) {
	if s.Repo == nil {
		return SessionDeleteOutput{}, ErrUnavailable
	}
	if !in.valid() {
		return SessionDeleteOutput{}, ErrInvalid
	}
	out := SessionDeleteOutput{Deleted: []string{}, Missing: []string{}}
	targets := []sessionDeletion{}
	named := []string{}
	var actor Decision
	may := func(scope Scope, id string) error {
		d, err := s.authorize(ctx, token, "delete:"+colUsageSessions, scope, id, "")
		if err == nil && (d.Role != "human" || actor.PrincipalID != "" && (d.PrincipalID != actor.PrincipalID || d.Role != actor.Role)) {
			err = ErrDenied
		}
		actor = d
		return err
	}
	// Every permission is checked before anything is removed.
	for i, id := range slices.Concat(in.IDs, in.ArchiveIDs) {
		if err := may(in.Scope, id); err != nil {
			return SessionDeleteOutput{}, err
		}
		find := s.listedSession
		if i >= len(in.IDs) {
			find = s.archivedSession
		}
		t, err := find(ctx, in.Scope, id)
		if errors.Is(err, ErrNotFound) {
			out.Missing = append(out.Missing, id)
			continue
		}
		if err != nil {
			return SessionDeleteOutput{}, err
		}
		if t.id != id {
			if err := may(t.scope, t.id); err != nil {
				return SessionDeleteOutput{}, err
			}
		}
		if err := s.authorizeSessionArchiveDeletes(ctx, token, t.scope, t.headers, actor); err != nil {
			return SessionDeleteOutput{}, err
		}
		targets, named = append(targets, t), append(named, id)
	}
	for i, t := range targets {
		erased, err := s.deleteSession(ctx, token, actor, t)
		out.Archives += erased
		if err != nil {
			return out, err
		}
		out.Deleted = append(out.Deleted, named[i])
	}
	return out, nil
}

// listedSession finds a session by its row; the answer names its scope and id also when there is none.
func (s *Service) listedSession(ctx context.Context, scope Scope, id string) (sessionDeletion, error) {
	t := sessionDeletion{scope: scope, id: id}
	row, err := s.Repo.Get(ctx, colUsageSessions, scope, id)
	if err == nil && row.UsageSession == nil {
		err = ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.row, t.key = &row, usageSessionKey(*row.UsageSession)
	t.headers, err = s.sessionArchiveHeaders(ctx, scope, row.UsageSession)
	return t, err
}

// archivedSession finds the session of one archive, whether or not the session list has it.
func (s *Service) archivedSession(ctx context.Context, scope Scope, id string) (sessionDeletion, error) {
	for _, agent := range agentScopes(scope) { // where the reader of a memory's conversation looks (transcriptHeaders)
		at := scope
		at.AgentID = agent
		h, err := s.Repo.Get(ctx, colSessionArchives, at, id)
		if errors.Is(err, ErrNotFound) || err == nil && (!isSessionArchiveHeader(h) || h.PrivacyQuarantined) {
			continue
		}
		if err != nil {
			return sessionDeletion{}, err
		}
		u := UsageSession{Device: h.SessionArchive.Device, Agent: h.SessionArchive.Origin, SessionID: h.SessionArchive.SessionID}
		if row, err := s.usageSessionRow(ctx, at, u); err == nil {
			return s.listedSession(ctx, at, row.ID)
		}
		t, err := s.listedSession(ctx, at, usageSessionID(at, u))
		if errors.Is(err, ErrNotFound) {
			t.key = usageSessionKey(u)
			t.headers, err = s.sessionArchiveHeaders(ctx, at, &u)
		}
		return t, err
	}
	return sessionDeletion{}, ErrNotFound
}

// deleteSession erases one session's archives, leaves the receipt that keeps it from coming back, and
// removes its row. It returns how many archives it erased.
func (s *Service) deleteSession(ctx context.Context, token string, actor Decision, t sessionDeletion) (int, error) {
	erased := 0
	err := s.sessionArchiveTransaction(ctx, func(ctx context.Context, tx Tx) error {
		erased = 0
		now := s.sessionArchiveNow()
		for _, h := range t.headers {
			n, err := eraseSessionArchive(ctx, tx, t.scope, h.ID, now)
			if err != nil {
				return err
			}
			if n {
				erased++
				if err := audit(ctx, tx, t.scope, actor.PrincipalID, "delete:"+colSessionArchives, h.ID); err != nil {
					return err
				}
			}
		}
		receipt := usageSessionDeletionID(t.scope, t.key)
		if _, err := tx.Get(ctx, colJobs, t.scope, receipt); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		target := &Ref{Collection: colUsageSessions, ID: t.key, Revision: 1} // the row it would have
		if t.row != nil {
			target.Revision = t.row.Revision
		}
		return tx.Insert(ctx, colJobs, Record{
			ID: receipt, Scope: t.scope, Kind: kindUsageSessionDeletion, Status: JobStatusDone, Revision: 1,
			CreatedAt: now, UpdatedAt: now, CreatedBy: actor.PrincipalID, CreatedByType: actor.Role, Target: target,
		})
	})
	if err != nil || t.row == nil {
		return erased, err
	}
	// The index row goes through the generic deletion path (delete:usage_sessions, audit).
	err = s.Delete(ctx, token, colUsageSessions, t.row.ID, ChangeInput{Scope: t.scope, ExpectedRevision: t.row.Revision})
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return erased, err
}

func (s *Service) authorizeSessionArchiveDeletes(ctx context.Context, token string, scope Scope, headers []Record, actor Decision) error {
	for _, h := range headers {
		who, err := s.authorize(ctx, token, "delete:"+colSessionArchives, scope, h.ID, "")
		if err != nil {
			return err
		}
		if who.PrincipalID != actor.PrincipalID || who.Role != actor.Role {
			return ErrDenied
		}
	}
	return nil
}

// eraseSessionArchive deletes one header's chunk ciphertexts and leaves an
// erased tombstone (hash and observed time only). It reports whether it changed anything.
func eraseSessionArchive(ctx context.Context, tx Tx, scope Scope, id string, now time.Time) (bool, error) {
	r, err := tx.Get(ctx, colSessionArchives, scope, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isSessionArchiveHeader(r) {
		return false, ErrConflict
	}
	if r.ContentErased && len(r.SessionArchive.Chunks) == 0 {
		return false, nil
	}
	for _, chunkID := range uniqueArchiveChunks(r.SessionArchive.Chunks) {
		chunk, err := tx.Get(ctx, colSessionArchiveChunks, scope, chunkID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !isSessionArchiveChunkFor(chunk, r.ID) {
			return false, ErrConflict
		}
		if err := tx.Delete(ctx, colSessionArchiveChunks, scope, chunkID, chunk.Revision); err != nil {
			return false, err
		}
	}
	previous := r.Revision
	r.Revision++
	r.UpdatedAt = now
	r.Status = sessionArchiveStateExpired
	r.ContentErased = true
	r.Text = ""
	metadata := *r.SessionArchive
	metadata.Chunks, metadata.Title, metadata.Folder, metadata.StartedAt, metadata.KeptAt = nil, "", "", nil, nil
	r.SessionArchive = &metadata
	return true, tx.Replace(ctx, colSessionArchives, r, previous)
}

func sessionManageRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/usage/sessions/transcript", func(w http.ResponseWriter, r *http.Request) {
		var in SessionTranscriptInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.SessionTranscript(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/usage/sessions/archives", func(w http.ResponseWriter, r *http.Request) {
		var in SessionArchiveStatusInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.SessionArchiveStatuses(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/usage/sessions/export", func(w http.ResponseWriter, r *http.Request) {
		var in SessionExportInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.ExportSessions(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/usage/sessions/delete", func(w http.ResponseWriter, r *http.Request) {
		var in SessionDeleteInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.DeleteSessions(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
}
