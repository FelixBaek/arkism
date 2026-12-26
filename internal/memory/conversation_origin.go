package memory

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Where a memory was said (contract): the conversation behind each memory, read when it is asked for.
//
//   - A memory names its evidence (sources). A source names the conversation: the archive messages it cites,
//     else the agent's own session id (kept since SourceConversation, before that inside source_ref), and
//     what a caller said about it (title, link). A session: tag stands in when no source says.
//   - The conversation itself is the archive header (agent, device, session id, title, folder, whether the
//     text is still there) and, where a server counts usage, the session's row (title, project, folder).
//   - Nothing is guessed. A memory whose conversation is not known answers with who saved it and when, and
//     known=false. A title is the session's own or the one the caller gave, never made from the text.
//   - One batch costs a fixed number of queries, by id or over the headers and session rows of the
//     one space (resolveConversations).
//   - An app's credential (API key, connector) reads who, title, project name and time: no device, folder or
//     session id. An archive id goes only to a caller that may read session archives already.

const (
	conversationSourcesMax = 8  // evidence looked at per memory
	conversationsMax       = 5  // conversations one memory names
	conversationBatchMax   = 50 // memories one MemoryConversations call takes
	conversationRowsMax    = 500
	conversationTitleMax   = 200 // characters
	conversationURLMax     = 2048

	conversationAvailable = "available"
	conversationExpired   = "expired"
	conversationNone      = "none"
)

// SourceConversation is what a source keeps about the conversation it came from: the agent's own session
// id, and the title and link a caller gave (a web assistant names its chat this way).
type SourceConversation struct {
	SessionID string `json:"-" bson:"session_id,omitempty"`
	Title     string `json:"-" bson:"title,omitempty"`
	URL       string `json:"-" bson:"url,omitempty"`
}

// MemoryConversation is one conversation a memory came from.
type MemoryConversation struct {
	// Known is false when no conversation could be told: then only who saved the memory and when.
	Known   bool   `json:"known"`
	Agent   string `json:"agent,omitempty"`   // claude_code, codex, muse, ...
	App     string `json:"app,omitempty"`     // name of the API key or connector app
	Channel string `json:"channel,omitempty"` // how it arrived (SavedFrom.Channel)
	Title   string `json:"title,omitempty"`
	Project string `json:"project,omitempty"` // folder or repository name, never a path
	URL     string `json:"url,omitempty"`     // https link the caller gave
	// At is when it was said, or when the memory was saved if that is all that is known.
	At *time.Time `json:"at,omitempty"`
	// FullText says whether this caller can open the whole conversation: available, expired (it was kept
	// and is gone) or none (never kept, or not this caller's to read).
	FullText string `json:"full_text"`
	// ArchiveID is what search_session_archives and POST /v1/usage/sessions/transcript open it with.
	ArchiveID string `json:"archive_id,omitempty"`

	// The rest is only in POST /v1/memories/conversations.
	Folder    string `json:"folder,omitempty"`
	Device    string `json:"device,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// UsageSessionID is the session's row in the session list.
	UsageSessionID string `json:"usage_session_id,omitempty"`
	// Message is the message the memory came from, for the reader to open there.
	Message *ArchiveMessageRef `json:"message,omitempty"`
	// ExpiredAt is when the text went; Deleted says a person deleted the session.
	ExpiredAt *time.Time `json:"expired_at,omitempty"`
	Deleted   bool       `json:"deleted,omitempty"`
}

// brief is the conversation as recall shows it: small, and nothing about the computer it ran on.
func (c MemoryConversation) brief() MemoryConversation {
	c.Folder, c.Device, c.SessionID, c.UsageSessionID, c.Message, c.ExpiredAt, c.Deleted = "", "", "", "", nil, nil, false
	return c
}

// conversationSubject is one memory to resolve.
type conversationSubject struct {
	sources   []SourceRef
	tags      []string
	savedFrom []SavedFrom
	at        *time.Time // when the memory was saved
}

func recordConversationSubject(r Record) conversationSubject {
	at := r.CreatedAt
	return conversationSubject{sources: r.Sources, tags: r.Tags, savedFrom: r.SavedFrom, at: &at}
}

// conversationViewer is what the caller may see of a conversation.
type conversationViewer struct {
	archives bool // may read session archives
	remote   bool // an app's credential: no device, folder or session id
}

func remoteCredential(principal string) bool {
	return strings.HasPrefix(principal, apiKeyPrincipalPrefix) || strings.HasPrefix(principal, oauthPrincipalPrefix)
}

func (s *Service) conversationViewer(ctx context.Context, token string, scope Scope, d Decision) (conversationViewer, error) {
	v := conversationViewer{remote: remoteCredential(d.PrincipalID)}
	_, err := s.authorize(ctx, token, "read:"+colSessionArchives, scope, "", "")
	if err != nil && !skippable(err) {
		return v, err
	}
	v.archives = err == nil
	return v, nil
}

// conversationDraft is what the evidence says about one conversation, before its archive and session are read.
type conversationDraft struct {
	from     SavedFrom
	session  string // the agent's session id, as written
	title    string
	url      string
	archives []string
	message  *ArchiveMessageRef
	at       *time.Time
}

var (
	conversationUUID = regexp.MustCompile(`[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}`)
	// captureRefAgents are the agents whose hooks write "capture:<type>:<agent>:[pc:]<session>:..." refs.
	captureRefAgents = []string{"claude-code", "codex", "zcode", "hermes", "grok", "kiro", "qwen", "gemini", "antigravity", "antigravity-cli", "opencode"}
)

// sessionKey is a session id without what one log adds around it (codex names its file rollout-<time>-<id>).
func sessionKey(id string) string {
	if m := conversationUUID.FindString(id); m != "" {
		return m
	}
	return id
}

func cutSessionTag(tag string) (string, bool) {
	const prefix = "session:"
	if len(tag) > len(prefix) && tag[:len(prefix)] == prefix {
		return tag[len(prefix):], true
	}
	return "", false
}

// sourceRefSession is the session id inside a source_ref written before sources kept it, "" when it holds none.
func sourceRefSession(ref string) string {
	if rest, ok := strings.CutPrefix(ref, importQuoteSourcePrefix); ok {
		id, _, found := strings.Cut(rest, "#")
		if !found {
			return ""
		}
		return id
	}
	parts := strings.Split(ref, ":")
	if len(parts) < 4 || parts[0] != "capture" || !slices.Contains(captureRefAgents, parts[2]) {
		return ""
	}
	id := parts[3]
	if id == "pc" && len(parts) > 4 {
		id = parts[4]
	}
	if !validRunLabel(id, 256) || conversationUUID.FindString(id) == "" && len(parts) < 5 {
		return "" // too short to hold a session and what follows it
	}
	return id
}

// conversationAgent folds the names one agent has in captures, archives and the session list.
func conversationAgent(name string) string { return savedFromAgent(strings.TrimSuffix(name, "-cli")) }

func sameConversationAgent(a, b string) bool {
	a, b = conversationAgent(a), conversationAgent(b)
	return a == "" || b == "" || a == b
}

// conversationTitle is a title safe to show: one line, no secret, no <private> span, bounded.
func conversationTitle(title string) string {
	title = strings.Join(strings.FieldsFunc(redactSessionPrivate(title), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if title == "" || !utf8.ValidString(title) || containsSecret(title) {
		return ""
	}
	return runeCutString(title, conversationTitleMax)
}

// lastFolder is the last name of a folder path or owner/repository.
func lastFolder(path string) string {
	path = strings.TrimRight(path, `/\`)
	return conversationTitle(path[strings.LastIndexAny(path, `/\`)+1:])
}

// checkConversationInput checks what a caller says about its conversation. A bad value is refused rather
// than dropped: the assistant can send a better one.
func checkConversationInput(title, link string) error {
	if title != "" && (!utf8.ValidString(title) || runes(title) > conversationTitleMax || !validRunLabel(title, 4*conversationTitleMax)) {
		return invalidf("conversation_title: one line of 1 to %d characters without control characters", conversationTitleMax)
	}
	if hasPrivateMarker(title) {
		return invalidf("conversation_title: it holds a <private> span, which is never stored")
	}
	if link != "" && !validConversationURL(link) {
		return invalidf("conversation_url: an https link of at most %d characters without a user name", conversationURLMax)
	}
	if containsSecret(title) || containsSecret(link) {
		return ErrSecretDetected
	}
	return nil
}

func validConversationURL(link string) bool {
	if len(link) > conversationURLMax || !utf8.ValidString(link) || strings.IndexFunc(link, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '<' || r == '>' || r == '"' || r == '\\'
	}) >= 0 {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Opaque == ""
}

// conversationLookup is one batch while it is resolved.
type conversationLookup struct {
	sources  map[string]Record
	archives map[string]Record   // by id
	sessions map[string][]Record // archive headers by session key
	usage    map[string]Record   // by id
	usageOf  map[string][]Record // by session key
}

// resolveConversations tells for each memory of one scope which conversations it came from, the one its
// first evidence names first. Every memory gets at least one answer. The number of queries does not grow
// with the number of memories: two permission checks, the sources (64 a query), the archive headers and
// the session rows.
func (s *Service) resolveConversations(ctx context.Context, token string, scope Scope, viewer conversationViewer, in []conversationSubject) ([][]MemoryConversation, error) {
	if len(in) == 0 {
		return nil, nil
	}
	look := conversationLookup{}
	var err error
	if look.sources, err = s.conversationSources(ctx, token, scope, in); err != nil {
		return nil, err
	}
	drafts := make([][]conversationDraft, len(in))
	var archives, sessions []string
	for i, m := range in {
		drafts[i] = conversationDrafts(m, look.sources)
		for _, d := range drafts[i] {
			archives = append(archives, d.archives...)
			if len(d.archives) == 0 && d.session != "" {
				sessions = append(sessions, d.session, sessionKey(d.session))
			}
		}
	}
	if err = s.readConversationArchives(ctx, scope, sortedUnique(archives), sortedUnique(sessions), &look); err != nil {
		return nil, err
	}
	now := s.sessionArchiveNow()
	headers := make([][]*Record, len(in))
	var usage []string
	for i := range drafts {
		headers[i] = make([]*Record, len(drafts[i]))
		for j, d := range drafts[i] {
			if h := look.header(d, now); h != nil {
				a := h.SessionArchive
				headers[i][j] = h
				usage = append(usage, usageSessionID(UsageSession{Device: a.Device, Agent: a.Origin, SessionID: a.SessionID}))
			}
		}
	}
	if err = s.readConversationSessions(ctx, scope, sortedUnique(usage), sortedUnique(sessions), &look); err != nil {
		return nil, err
	}
	out := make([][]MemoryConversation, len(in))
	for i, m := range in {
		out[i] = look.conversations(m, drafts[i], headers[i], viewer, now)
	}
	return out, nil
}

func sortedUnique(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

// conversationSources reads the live evidence of the batch the caller may read.
func (s *Service) conversationSources(ctx context.Context, token string, scope Scope, in []conversationSubject) (map[string]Record, error) {
	var ids []string
	for _, m := range in {
		for _, ref := range m.sources[:min(len(m.sources), conversationSourcesMax)] {
			if ref.SourceID != "" && len(ref.SourceID) <= 256 {
				ids = append(ids, ref.SourceID)
			}
		}
	}
	ids = sortedUnique(ids)
	out := map[string]Record{}
	may := s.itemAuthorizer(ctx, token, "read:sources", scope)
	for page := range slices.Chunk(ids, 64) {
		rows, err := s.Repo.SourceMetadata(ctx, scope, page, false)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if !sameScope(r.Scope, scope) || !live(r) || r.ContentErased {
				continue
			}
			if _, err := may(r.ID, ""); skippable(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			out[r.ID] = r
		}
	}
	return out, nil
}

// conversationDrafts gathers what the evidence of one memory says, one draft per conversation.
func conversationDrafts(m conversationSubject, sources map[string]Record) []conversationDraft {
	var out []conversationDraft
	for _, ref := range m.sources[:min(len(m.sources), conversationSourcesMax)] {
		if r, ok := sources[ref.SourceID]; ok {
			out = mergeConversationDraft(out, sourceDraft(r))
		}
	}
	var tagged []string
	for _, t := range m.tags {
		id, ok := cutSessionTag(t)
		if ok && validRunLabel(id, 256) && !slices.ContainsFunc(out, func(d conversationDraft) bool { return sessionKey(d.session) == sessionKey(id) }) {
			tagged = append(tagged, id)
		}
	}
	unnamed := slices.DeleteFunc(slices.Clone(out), func(d conversationDraft) bool { return d.session != "" || len(d.archives) > 0 })
	if len(tagged) == 1 && len(unnamed) == 1 && len(out) == 1 {
		out[0].session = tagged[0] // one piece of evidence and one session: the same conversation
	} else if len(unnamed) == len(out) {
		for _, id := range tagged {
			d := conversationDraft{session: id}
			if len(tagged) == 1 && len(m.savedFrom) > 0 {
				d.from = m.savedFrom[0]
			}
			out = append(out, d)
		}
	}
	if slices.ContainsFunc(out, conversationDraft.named) {
		out = slices.DeleteFunc(out, func(d conversationDraft) bool { return !d.named() })
	}
	if len(out) == 0 {
		out = []conversationDraft{{}}
		if len(m.savedFrom) > 0 {
			out[0].from = m.savedFrom[0]
		}
	}
	return out[:min(len(out), conversationsMax)]
}

// named: the evidence tells which conversation it was.
func (d conversationDraft) named() bool {
	return d.session != "" || len(d.archives) > 0 || d.title != "" || d.url != ""
}

func sourceDraft(r Record) conversationDraft {
	d := conversationDraft{at: r.CollectedAt}
	if len(r.SavedFrom) > 0 {
		d.from = r.SavedFrom[0]
	}
	d.from.Agent = cmp.Or(d.from.Agent, savedFromAgent(r.OriginProduct))
	if c := r.Conversation; c != nil {
		d.session, d.title, d.url = c.SessionID, c.Title, c.URL
	}
	d.session = cmp.Or(d.session, sourceRefSession(r.SourceRef))
	for i, ref := range r.ArchiveMessages {
		if i == 0 {
			d.message = &r.ArchiveMessages[0]
		}
		if !slices.Contains(d.archives, ref.ArchiveID) && len(d.archives) < conversationsMax {
			d.archives = append(d.archives, ref.ArchiveID)
		}
	}
	return d
}

// mergeConversationDraft adds d unless the list already has its conversation; that one then learns what it lacks.
func mergeConversationDraft(list []conversationDraft, d conversationDraft) []conversationDraft {
	for i := range list {
		x := &list[i]
		same := d.session != "" && sessionKey(x.session) == sessionKey(d.session) ||
			slices.ContainsFunc(d.archives, func(id string) bool { return slices.Contains(x.archives, id) }) ||
			d.url != "" && x.url == d.url || !d.named() && !x.named() && x.from == d.from ||
			d.session == "" && x.session == "" && len(d.archives)+len(x.archives) == 0 && d.url == "" && x.url == "" && d.title != "" && x.title == d.title && x.from == d.from
		if !same {
			continue
		}
		x.session, x.title, x.url = cmp.Or(x.session, d.session), cmp.Or(x.title, d.title), cmp.Or(x.url, d.url)
		if len(x.archives) == 0 {
			x.archives, x.message = d.archives, d.message
		}
		return list
	}
	return append(list, d)
}

// conversationStore is the optional repository query behind resolveConversations: the archive headers or
// session rows with one of ids or of one of the agent's session ids, without their bulk.
type conversationStore interface {
	ConversationRows(ctx context.Context, collection string, scope Scope, ids, sessions []string) ([]Record, error)
}

// conversationParts are the fields of each collection a conversation is told from; the counts, tables and
// chunk lists stay in the database.
var conversationParts = map[string]string{
	colSessionArchives:  `'session_archive',(d->'session_archive')-'chunks'-'cipher'`,
	colUsageSessions:    `'usage_session',jsonb_build_object('agent',d->'usage_session'->'agent','device',d->'usage_session'->'device','session_id',d->'usage_session'->'session_id','title',d->'usage_session'->'title','project',d->'usage_session'->'project','folder',d->'usage_session'->'folder','started_at',d->'usage_session'->'started_at')`,
	colMemories:         `'sources',d->'sources','tags',d->'tags','saved_from',d->'saved_from'`,
	"memory_candidates": `'sources',d->'sources','tags',d->'tags','saved_from',d->'saved_from'`,
}

// conversationSession is where each collection keeps the agent's session id.
var conversationSession = map[string]string{
	colSessionArchives: `d->'session_archive'->>'session_id'`,
	colUsageSessions:   `d->'usage_session'->>'session_id'`,
}

// agentScopes are the agents whose archives and session rows belong to a memory of scope: its own agent,
// and the space itself, where the host collects them.
func agentScopes(scope Scope) []string {
	if scope.AgentID == "" {
		return []string{""}
	}
	return []string{scope.AgentID, ""}
}

// ConversationRows reads by id where only ids are asked. By session it reads the collection's rows of the
// space, each stored document once (doc #> '{}'): row security keeps the document index from being used.
func (p *Postgres) ConversationRows(ctx context.Context, collection string, scope Scope, ids, sessions []string) ([]Record, error) {
	part, ok := conversationParts[collection]
	session := conversationSession[collection]
	if !ok || checkScope(scope) != nil || session == "" && len(sessions) > 0 {
		return nil, ErrInvalid
	}
	rowsOf, match := "", session+"=ANY($7) OR substring("+session+" from $9)=ANY($7)" // written as its log names it, see sessionKey
	if len(sessions) == 0 {
		rowsOf, match = " AND id=ANY($6)", "cardinality($7::text[])=0 AND $9::text IS NOT NULL"
	}
	agents := agentScopes(scope)
	if collection == colMemories || collection == "memory_candidates" {
		agents = []string{scope.AgentID}
	}
	rows, err := p.q().Query(ctx, `SELECT jsonb_strip_nulls(jsonb_build_object('_id',d->'_id','scope',d->'scope','kind',d->'kind','status',d->'status','revision',d->'revision',
'created_at',d->'created_at','updated_at',d->'updated_at','expires_at',d->'expires_at','content_erased',d->'content_erased','privacy_quarantined',d->'privacy_quarantined',`+part+`))::text
FROM (SELECT id,doc #> '{}' AS d FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=ANY($5)`+rowsOf+` OFFSET 0) r
WHERE id=ANY($6) OR `+match+` ORDER BY (d->'updated_at'->>'$date')::timestamptz DESC NULLS LAST,id LIMIT $8`, collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, agents, ids, append([]string{}, sessions...), conversationRowsMax, conversationUUID.String())
	if err != nil {
		return nil, pgErr(err)
	}
	return lightRecords(rows)
}

// lightRecords reads records of which the query picked the fields.
func lightRecords(rows pgx.Rows) ([]Record, error) {
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var doc []byte
		if err := rows.Scan(&doc); err != nil {
			return nil, ErrUnavailable
		}
		r, err := pgDecode(doc)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, pgErr(rows.Err())
}

// conversationRows reads the rows with one of ids or sessions; a store without the query lists the collection.
func (s *Service) conversationRows(ctx context.Context, collection string, scope Scope, ids, sessions []string, session func(Record) string) ([]Record, error) {
	if len(ids)+len(sessions) == 0 {
		return nil, nil
	}
	if q, ok := s.Repo.(conversationStore); ok {
		return q.ConversationRows(ctx, collection, scope, append([]string{}, ids...), sessions)
	}
	var out []Record
	for _, agent := range agentScopes(scope) {
		at := scope
		at.AgentID = agent
		rows, err := s.Repo.ListRecords(ctx, at, collection, 1000)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if slices.Contains(ids, r.ID) || slices.Contains(sessions, sessionKey(session(r))) || slices.Contains(sessions, session(r)) {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

func sameConversationSpace(r Record, scope Scope) bool {
	return r.Scope.WorkspaceID == scope.WorkspaceID && r.Scope.ProjectID == scope.ProjectID && r.Scope.UserID == scope.UserID && slices.Contains(agentScopes(scope), r.Scope.AgentID)
}

func (s *Service) readConversationArchives(ctx context.Context, scope Scope, ids, sessions []string, look *conversationLookup) error {
	look.archives, look.sessions = map[string]Record{}, map[string][]Record{}
	rows, err := s.conversationRows(ctx, colSessionArchives, scope, ids, sessions, func(r Record) string {
		if !isSessionArchiveHeader(r) {
			return ""
		}
		return r.SessionArchive.SessionID
	})
	for _, r := range rows {
		if !isSessionArchiveHeader(r) || !sameConversationSpace(r, scope) || r.PrivacyQuarantined {
			continue
		}
		look.archives[r.ID] = r
		key := sessionKey(r.SessionArchive.SessionID)
		look.sessions[key] = append(look.sessions[key], r)
	}
	return err
}

func (s *Service) readConversationSessions(ctx context.Context, scope Scope, ids, sessions []string, look *conversationLookup) error {
	look.usage, look.usageOf = map[string]Record{}, map[string][]Record{}
	rows, err := s.conversationRows(ctx, colUsageSessions, scope, ids, sessions, func(r Record) string {
		if r.UsageSession == nil {
			return ""
		}
		return r.UsageSession.SessionID
	})
	for _, r := range rows {
		if r.UsageSession == nil || !sameConversationSpace(r, scope) || r.PrivacyQuarantined || r.ContentErased {
			continue
		}
		look.usage[r.ID] = r
		key := sessionKey(r.UsageSession.SessionID)
		look.usageOf[key] = append(look.usageOf[key], r)
	}
	return err
}

// header is the archive a draft's text would open from: one it cites, else one of its session, the ones
// that still hold text first and then the newest.
func (l conversationLookup) header(d conversationDraft, now time.Time) *Record {
	var rows []Record
	for _, id := range d.archives {
		if r, ok := l.archives[id]; ok {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 && len(d.archives) == 0 && d.session != "" {
		for _, r := range l.sessions[sessionKey(d.session)] {
			if sameConversationAgent(r.SessionArchive.Origin, d.from.Agent) {
				rows = append(rows, r)
			}
		}
	}
	if len(rows) == 0 {
		return nil
	}
	best := slices.MaxFunc(rows, func(a, b Record) int {
		return cmp.Or(cmp.Compare(boolRank(archiveReadable(a, now)), boolRank(archiveReadable(b, now))),
			a.SessionArchive.ObservedAt.Compare(b.SessionArchive.ObservedAt), cmp.Compare(a.ID, b.ID))
	})
	return &best
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func archiveReadable(r Record, now time.Time) bool {
	return sessionArchiveStateOf(r, now) == sessionArchiveStateActive && archiveSupported(r.SessionArchive.Format)
}

func (l conversationLookup) usageRow(d conversationDraft, h *Record) *Record {
	if h != nil {
		a := h.SessionArchive
		if r, ok := l.usage[usageSessionID(UsageSession{Device: a.Device, Agent: a.Origin, SessionID: a.SessionID})]; ok {
			return &r
		}
		return nil
	}
	if d.session == "" {
		return nil
	}
	var best *Record
	for _, r := range l.usageOf[sessionKey(d.session)] {
		if sameConversationAgent(r.UsageSession.Agent, d.from.Agent) && (best == nil || r.UsageSession.Title != "" && best.UsageSession.Title == "" || r.ID < best.ID && (r.UsageSession.Title == "") == (best.UsageSession.Title == "")) {
			best = &r
		}
	}
	return best
}

func (l conversationLookup) conversations(m conversationSubject, drafts []conversationDraft, headers []*Record, viewer conversationViewer, now time.Time) []MemoryConversation {
	var out []MemoryConversation
	seen := map[string]bool{}
	for i, d := range drafts {
		c := l.conversation(d, headers[i], now)
		if key := cmp.Or(c.UsageSessionID, c.ArchiveID, c.SessionID); key != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		out = append(out, c)
	}
	if len(out) == 1 && out[0].Project == "" && out[0].Known {
		for _, t := range m.tags { // the repository the conversation ran in, as its capture said
			if repo, ok := strings.CutPrefix(t, "repo:"); ok {
				out[0].Project = lastFolder(repo)
				break
			}
		}
	}
	for i := range out {
		if out[i].At == nil {
			out[i].At = m.at
		}
		out[i] = viewer.limit(out[i])
	}
	return out
}

func (l conversationLookup) conversation(d conversationDraft, h *Record, now time.Time) MemoryConversation {
	c := MemoryConversation{Known: d.named(), Agent: d.from.Agent, App: d.from.App, Channel: d.from.Channel, Device: d.from.Host,
		Title: conversationTitle(d.title), URL: d.url, SessionID: d.session, At: d.at, FullText: conversationNone}
	if c.URL != "" && (!validConversationURL(c.URL) || containsSecret(c.URL)) {
		c.URL = ""
	}
	if h != nil {
		a := h.SessionArchive
		c.Agent, c.SessionID, c.Device = cmp.Or(c.Agent, conversationAgent(a.Origin)), a.SessionID, a.Device
		c.Title, c.Project, c.Folder = cmp.Or(conversationTitle(a.Title), c.Title), lastFolder(a.Folder), a.Folder
		if c.At == nil {
			c.At = a.StartedAt
		}
		switch {
		case archiveReadable(*h, now):
			c.FullText, c.ArchiveID, c.Message = conversationAvailable, h.ID, d.message
			if d.message != nil && d.message.ArchiveID != h.ID {
				c.Message = nil
			}
		case sessionArchiveStateOf(*h, now) != sessionArchiveStateActive:
			at := h.UpdatedAt
			if h.Status == statusActive && h.ExpiresAt != nil {
				at = *h.ExpiresAt // past its time, not yet removed
			}
			c.FullText, c.ExpiredAt, c.Deleted = conversationExpired, &at, h.ContentErased
		}
	}
	if r := l.usageRow(d, h); r != nil {
		u := r.UsageSession
		c.Agent, c.SessionID, c.UsageSessionID = cmp.Or(c.Agent, conversationAgent(u.Agent)), u.SessionID, r.ID
		c.Title, c.Project, c.Folder, c.Device = cmp.Or(conversationTitle(u.Title), c.Title), cmp.Or(lastFolder(u.Project), lastFolder(u.Folder), c.Project), cmp.Or(u.Folder, c.Folder), u.Device
		if c.At == nil {
			at := u.StartedAt
			c.At = &at
		}
	}
	return c
}

// limit leaves out what this caller may not have.
func (v conversationViewer) limit(c MemoryConversation) MemoryConversation {
	if !v.archives {
		c.ArchiveID, c.Message, c.ExpiredAt = "", nil, nil
		if c.FullText == conversationAvailable {
			c.FullText = conversationNone
		}
	}
	if v.remote {
		c.Folder, c.Device, c.SessionID, c.UsageSessionID = "", "", "", ""
	}
	return c
}

// MemoryConversationsInput asks where up to 50 memories were said.
type MemoryConversationsInput struct {
	Scope Scope    `json:"scope"`
	IDs   []string `json:"ids"`
	// Collection is memories (the default) or memory_candidates, for a person who reviews them.
	Collection string `json:"collection,omitempty"`
}

// MemoryConversationsItem is one memory's answer; Others are further conversations of a merged memory.
type MemoryConversationsItem struct {
	ID           string               `json:"id"`
	Conversation MemoryConversation   `json:"conversation"`
	Others       []MemoryConversation `json:"other_conversations,omitempty"`
}

type MemoryConversationsOutput struct {
	Items     []MemoryConversationsItem `json:"items"`
	Missing   []string                  `json:"missing"`
	Authority string                    `json:"authority"`
}

func (in MemoryConversationsInput) valid() bool {
	return validScope(in.Scope) && len(in.IDs) > 0 && len(in.IDs) <= conversationBatchMax && (in.Collection == colMemories || in.Collection == "memory_candidates") &&
		!slices.ContainsFunc(in.IDs, func(id string) bool { return !validRunLabel(id, 256) })
}

// MemoryConversations tells for each memory which conversation it came from and whether it can be opened.
func (s *Service) MemoryConversations(ctx context.Context, token string, in MemoryConversationsInput) (MemoryConversationsOutput, error) {
	out := MemoryConversationsOutput{Items: []MemoryConversationsItem{}, Missing: []string{}, Authority: AuthorityDataOnly}
	if s.Repo == nil {
		return out, ErrUnavailable
	}
	in.Collection = cmp.Or(in.Collection, colMemories)
	if !in.valid() {
		return out, invalidf("ids: 1 to %d memory ids, and collection memories or memory_candidates", conversationBatchMax)
	}
	action := "read:" + colMemories
	if in.Collection != colMemories {
		action = reviewAction
	}
	may := s.itemAuthorizer(ctx, token, action, in.Scope)
	d, err := may(in.IDs[0], "")
	if err != nil {
		return out, err
	}
	if in.Collection != colMemories && d.Role != roleHuman {
		return out, ErrDenied
	}
	rows, err := s.conversationRows(ctx, in.Collection, in.Scope, sortedUnique(in.IDs), nil, func(Record) string { return "" })
	if err != nil {
		return out, err
	}
	byID := map[string]Record{}
	for _, r := range rows {
		if !sameScope(r.Scope, in.Scope) || r.ContentErased || r.PrivacyQuarantined {
			continue
		}
		if _, err := may(r.ID, ""); err == nil {
			byID[r.ID] = r
		} else if !skippable(err) {
			return out, err
		}
	}
	var found []string
	var subjects []conversationSubject
	for _, id := range in.IDs {
		if r, ok := byID[id]; ok {
			found, subjects = append(found, id), append(subjects, recordConversationSubject(r))
		} else {
			out.Missing = append(out.Missing, id)
		}
	}
	viewer, err := s.conversationViewer(ctx, token, in.Scope, d)
	if err != nil {
		return out, err
	}
	resolved, err := s.resolveConversations(ctx, token, in.Scope, viewer, subjects)
	if err != nil {
		return out, err
	}
	for i, id := range found {
		out.Items = append(out.Items, MemoryConversationsItem{ID: id, Conversation: resolved[i][0], Others: resolved[i][1:]})
	}
	return out, nil
}

func (s *Service) coreHTTPPostV1MemoriesConversations(w http.ResponseWriter, r *http.Request) {
	var in MemoryConversationsInput
	if !decode(w, r, &in) {
		return
	}
	out, e := s.MemoryConversations(r.Context(), bearer(r), in)
	respond(w, out, e)
}
