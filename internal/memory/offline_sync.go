package memory

// Offline sync: a client (the MCP router, `arkism sync`) caches the active
// memories and approved skills of one scope and queues the writes it made
// while the server was unreachable.
//
// GET /v1/sync/pull pages what changed since the client's cursor: the current
// memories and skills visible to the caller, plus tombstones for records that
// left the active set or were deleted. The cursor is opaque to the client; it
// is "<transaction>.<sequence>" because a change number alone can be skipped
// when a transaction that took a lower number commits after a reader already
// moved past it (migration 0017).
//
// POST /v1/sync/push applies queued mutations one by one through the same
// service calls their online tools use, so policy, secret rejection, quotas
// and the human approval of candidates all apply unchanged. Each mutation id
// is recorded once per principal: a resend answers "duplicate". A work
// checkpoint saved against a revision that moved meanwhile is written last-
// writer-wins in server-received order; the replaced server version is kept as
// a conflict copy and the ledger row records the conflict.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	syncPullDefaultLimit = 100
	syncPullMaxLimit     = 500
	syncPushMaxMutations = 50
	syncPushBodyLimit    = 8 << 20
	syncLabelMax         = 128

	SyncApplied          = "applied"
	SyncDuplicate        = "duplicate"
	SyncConflictRecorded = "conflict_recorded"
	SyncRejected         = "rejected"

	SyncKindRemember          = "remember"
	SyncKindSaveWork          = "save_work"
	SyncKindRecordMemoryUsage = "record_memory_usage"
	SyncKindRecordSkillUsage  = "record_skill_usage"
)

// SyncCursor orders changes by writing transaction, then change number.
type SyncCursor struct{ XID, Seq uint64 }

func (c SyncCursor) String() string {
	return strconv.FormatUint(c.XID, 10) + "." + strconv.FormatUint(c.Seq, 10)
}

func (c SyncCursor) less(o SyncCursor) bool {
	return c.XID < o.XID || c.XID == o.XID && c.Seq < o.Seq
}

// ParseSyncCursor reads a cursor; "" and "0" start from the beginning.
func ParseSyncCursor(s string) (SyncCursor, error) {
	if s == "" || s == "0" {
		return SyncCursor{}, nil
	}
	x, q, ok := strings.Cut(s, ".")
	xid, err1 := strconv.ParseUint(x, 10, 64)
	seq, err2 := strconv.ParseUint(q, 10, 63) // change_seq is a bigint
	if !ok || err1 != nil || err2 != nil || len(s) > 41 {
		return SyncCursor{}, ErrInvalid
	}
	return SyncCursor{XID: xid, Seq: seq}, nil
}

// SyncChange is one changed record (Deleted: only its identity is left).
type SyncChange struct {
	Collection string
	ID         string
	Cursor     SyncCursor
	Deleted    bool
	Record     Record
}

// SyncLedgerEntry is one recorded push mutation of a principal.
type SyncLedgerEntry struct {
	MutationID  string
	Principal   string
	OriginNode  string
	Kind        string
	PayloadHash string
	Status      string
	Result      json.RawMessage
	Conflict    json.RawMessage
}

// SyncStore is the optional repository extension behind the sync endpoints.
// SyncChanges returns up to limit+1 changes of the exact scope after the
// cursor, in cursor order, and the horizon: every change below it is final, so
// a complete page may move the cursor there.
type SyncStore interface {
	SyncChanges(ctx context.Context, scope Scope, after SyncCursor, limit int) ([]SyncChange, SyncCursor, error)
	SyncMutation(ctx context.Context, scope Scope, principal, mutationID string) (SyncLedgerEntry, bool, error)
	RecordSyncMutation(ctx context.Context, scope Scope, entry SyncLedgerEntry) error
}

type SyncPullInput struct {
	Scope  Scope  `json:"scope"`
	Cursor string `json:"cursor"`
	Limit  int    `json:"limit"`
}

type SyncTombstone struct {
	Collection string `json:"collection"`
	ID         string `json:"id"`
}

// SyncPullOutput: memories are records as GET /v1/memories/{id} returns them,
// skills are resolved latest-approved versions as /v1/skills/resolve returns
// them. Cacheable false means this space must not be kept on a client: drop
// what is cached and keep nothing from this answer.
type SyncPullOutput struct {
	Memories   []Record        `json:"memories"`
	Skills     []ResolvedSkill `json:"skills"`
	Tombstones []SyncTombstone `json:"tombstones"`
	NextCursor string          `json:"next_cursor"`
	More       bool            `json:"more"`
	Cacheable  bool            `json:"cacheable"`
	Authority  string          `json:"authority"`
}

type SyncMutation struct {
	MutationID   string          `json:"mutation_id"`
	Kind         string          `json:"kind"`
	BaseRevision *int64          `json:"base_revision,omitempty"`
	Payload      json.RawMessage `json:"payload"`
}

type SyncPushInput struct {
	Scope      Scope          `json:"scope"`
	OriginNode string         `json:"origin_node"`
	Mutations  []SyncMutation `json:"mutations"`
}

// SyncMutationResult: retryable rejections were not recorded and may be sent again.
type SyncMutationResult struct {
	MutationID     string          `json:"mutation_id"`
	Status         string          `json:"status"`
	OriginalStatus string          `json:"original_status,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Retryable      bool            `json:"retryable,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	Conflict       json.RawMessage `json:"conflict,omitempty"`
}

type SyncPushOutput struct {
	Results   []SyncMutationResult `json:"results"`
	Authority string               `json:"authority"`
}

type syncOriginKey struct{}

// withSyncOriginNode marks the writes of one pushed mutation with its client node.
func withSyncOriginNode(ctx context.Context, node string) context.Context {
	return context.WithValue(ctx, syncOriginKey{}, node)
}

// syncOriginNode is the pushing client's node for this context, or "".
func syncOriginNode(ctx context.Context) string {
	node, _ := ctx.Value(syncOriginKey{}).(string)
	return node
}

func validSyncLabel(s string) bool {
	return validRunLabel(s, syncLabelMax) && !containsSecret(s)
}

// PullSync pages the changes of one exact scope after the cursor.
func (s *Service) PullSync(ctx context.Context, token string, in SyncPullInput) (SyncPullOutput, error) {
	out := SyncPullOutput{Memories: []Record{}, Skills: []ResolvedSkill{}, Tombstones: []SyncTombstone{}, Authority: AuthorityDataOnly}
	after, err := ParseSyncCursor(in.Cursor)
	if in.Limit == 0 {
		in.Limit = syncPullDefaultLimit
	}
	if err != nil || !validScope(in.Scope) || in.Limit < 1 || in.Limit > syncPullMaxLimit {
		return out, ErrInvalid
	}
	if _, err := s.authorize(ctx, token, "read:"+colMemories, in.Scope, "", ""); err != nil {
		return out, err
	}
	store, ok := s.Repo.(SyncStore)
	if !ok {
		return out, ErrUnavailable
	}
	changes, horizon, err := store.SyncChanges(ctx, in.Scope, after, in.Limit)
	if err != nil {
		return out, err
	}
	next := laterCursor(after, horizon)
	if len(changes) > in.Limit {
		changes, out.More = changes[:in.Limit], true
		next = changes[len(changes)-1].Cursor
	}
	out.NextCursor = next.String()
	if out.Cacheable, err = s.syncCacheable(ctx, in.Scope); err != nil || !out.Cacheable {
		return out, err
	}
	return out, s.syncPage(ctx, token, in.Scope, changes, &out)
}

func laterCursor(a, b SyncCursor) SyncCursor {
	if a.less(b) {
		return b
	}
	return a
}

// syncCacheable asks the optional space hook whether this space may be cached on a client.
// spaceEncryption is the store that knows which spaces seal their bodies (space_keys.go).
type spaceEncryption interface {
	SpaceEncrypted(context.Context, Scope) (bool, error)
}

// syncCacheable says whether an offline client may keep the space's plaintext: never for an
// encrypted space, whose bodies stay sealed at rest on the server.
func (s *Service) syncCacheable(ctx context.Context, scope Scope) (bool, error) {
	if s.SyncCacheable != nil {
		return s.SyncCacheable(ctx, scope)
	}
	keys, ok := s.Repo.(spaceEncryption)
	if !ok {
		return true, nil
	}
	encrypted, err := keys.SpaceEncrypted(ctx, scope)
	return !encrypted, err
}

// syncPage turns changes into current items and tombstones for the caller.
func (s *Service) syncPage(ctx context.Context, token string, scope Scope, changes []SyncChange, out *SyncPullOutput) error {
	read := s.itemAuthorizer(ctx, token, "read:"+colMemories, scope)
	for _, c := range changes {
		var keep bool
		var err error
		switch {
		case c.Deleted:
		case c.Collection == colMemories:
			keep, err = syncMemory(c.Record, read, out)
		case c.Collection == colSkills:
			keep, err = s.syncSkill(ctx, token, scope, c.Record, out)
		}
		if err != nil {
			return err
		}
		if !keep {
			out.Tombstones = append(out.Tombstones, SyncTombstone{Collection: c.Collection, ID: c.ID})
		}
	}
	return nil
}

// syncMemory adds an active memory the caller may read. Its effective and
// expiry times travel with it: the client checks them when it answers.
func syncMemory(r Record, read func(id, content string) (Decision, error), out *SyncPullOutput) (bool, error) {
	if r.Status != statusActive || r.ContentErased || r.PrivacyQuarantined || r.Revision < 1 {
		return false, nil
	}
	if _, err := read(r.ID, structuredText(r)); errors.Is(err, ErrDenied) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	normalizeMemoryProvenance(&r)
	r.ContentHash = ContentHash(recordContent(r))
	r.Embedding = nil
	out.Memories = append(out.Memories, r)
	return true, nil
}

// syncSkill adds the latest approved version of an active skill as resolve returns it.
func (s *Service) syncSkill(ctx context.Context, token string, scope Scope, r Record, out *SyncPullOutput) (bool, error) {
	if r.Status != statusActive || r.ActiveVersion == "" {
		return false, nil
	}
	res, err := s.ResolveSkills(ctx, token, SkillResolveInput{Scope: scope, Refs: []string{r.ID + "@" + skillRefLatest}})
	switch {
	case errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	case len(res.Items) != 1 || res.Items[0].Error != "":
		return false, nil
	}
	out.Skills = append(out.Skills, res.Items[0])
	return true, nil
}

// PushSync applies queued mutations in order and answers one result per mutation.
func (s *Service) PushSync(ctx context.Context, token string, in SyncPushInput) (SyncPushOutput, error) {
	out := SyncPushOutput{Results: []SyncMutationResult{}, Authority: AuthorityDataOnly}
	if !validScope(in.Scope) || !validSyncLabel(in.OriginNode) || len(in.Mutations) == 0 || len(in.Mutations) > syncPushMaxMutations {
		return out, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "read:memory_candidates", in.Scope, "", "")
	if err != nil {
		return out, err
	}
	store, ok := s.Repo.(SyncStore)
	if !ok {
		return out, ErrUnavailable
	}
	ctx = withSyncOriginNode(ctx, in.OriginNode)
	for _, m := range in.Mutations {
		res, err := s.pushOne(ctx, token, store, in, d.PrincipalID, m)
		if err != nil {
			return out, err
		}
		out.Results = append(out.Results, res)
	}
	return out, nil
}

// pushOne answers a recorded mutation from the ledger and applies a new one.
func (s *Service) pushOne(ctx context.Context, token string, store SyncStore, in SyncPushInput, principal string, m SyncMutation) (SyncMutationResult, error) {
	res := SyncMutationResult{MutationID: m.MutationID}
	if !validSyncLabel(m.MutationID) || len(m.Payload) == 0 || !syncKinds[m.Kind] {
		res.Status, res.Reason = SyncRejected, "invalid_request"
		return res, nil
	}
	hash := ContentHash(m.Kind + "\n" + string(m.Payload))
	prior, found, err := store.SyncMutation(ctx, in.Scope, principal, m.MutationID)
	if err != nil {
		return res, err
	}
	if found {
		return syncReplay(res, prior, hash), nil
	}
	res = s.applyMutation(ctx, token, in.Scope, m)
	if res.Retryable {
		return res, nil
	}
	entry := SyncLedgerEntry{MutationID: m.MutationID, Principal: principal, OriginNode: in.OriginNode, Kind: m.Kind,
		PayloadHash: hash, Status: res.Status, Result: res.Result, Conflict: res.Conflict}
	return res, store.RecordSyncMutation(ctx, in.Scope, entry)
}

// syncReplay answers a mutation id already recorded for this principal.
func syncReplay(res SyncMutationResult, prior SyncLedgerEntry, hash string) SyncMutationResult {
	if prior.PayloadHash != hash {
		res.Status, res.Reason = SyncRejected, "mutation_id_reused"
		return res
	}
	res.Status, res.OriginalStatus, res.Result, res.Conflict = SyncDuplicate, prior.Status, prior.Result, prior.Conflict
	return res
}

var syncKinds = map[string]bool{SyncKindRemember: true, SyncKindSaveWork: true, SyncKindRecordMemoryUsage: true, SyncKindRecordSkillUsage: true}

// applyMutation runs one mutation through its online service call.
func (s *Service) applyMutation(ctx context.Context, token string, scope Scope, m SyncMutation) SyncMutationResult {
	res := SyncMutationResult{MutationID: m.MutationID}
	var value any
	var conflict any
	var err error
	switch m.Kind {
	case SyncKindRemember:
		value, err = s.syncRemember(ctx, token, scope, m.Payload)
	case SyncKindSaveWork:
		value, conflict, err = s.syncSaveWork(ctx, token, scope, m)
	case SyncKindRecordMemoryUsage:
		value, err = s.syncMemoryUsage(ctx, token, scope, m.Payload)
	case SyncKindRecordSkillUsage:
		value, err = s.syncSkillUsage(ctx, token, scope, m.Payload)
	}
	var refused syncRefusal
	switch {
	case errors.As(err, &refused):
		res.Status, res.Reason, res.Result = SyncRejected, string(refused), syncJSON(value)
		return res
	case err != nil:
		res.Status = SyncRejected
		res.Reason, _ = errorResponse(err)
		res.Retryable = errors.Is(err, ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
		return res
	}
	res.Status, res.Result = SyncApplied, syncJSON(value)
	if conflict != nil {
		res.Status, res.Conflict = SyncConflictRecorded, syncJSON(conflict)
	}
	return res
}

// syncRefusal is a service answer that refused the write without failing the
// call, such as a captured claim rejected for a secret; its result is kept.
type syncRefusal string

func (r syncRefusal) Error() string { return string(r) }

func syncJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

// decodeSyncPayload decodes one mutation payload as strictly as its own endpoint does.
func decodeSyncPayload(raw json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return ErrInvalid
	}
	if d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}

// sameSyncSpace: a mutation acts in the pushed space (its user or agent may differ).
func sameSyncSpace(a, b Scope) bool {
	return a.WorkspaceID == b.WorkspaceID && a.ProjectID == b.ProjectID
}

func (s *Service) syncRemember(ctx context.Context, token string, scope Scope, raw json.RawMessage) (any, error) {
	var in CaptureInput
	if err := decodeSyncPayload(raw, &in); err != nil {
		return nil, err
	}
	if !sameSyncSpace(in.Scope, scope) {
		return nil, ErrInvalid
	}
	out, err := s.Capture(ctx, token, in)
	if err != nil {
		return nil, err
	}
	for _, item := range out.Items {
		if item.Status == "rejected" {
			if item.Reason == ErrUnavailable.Error() { // capture kept no receipt either: the client sends it again
				return nil, ErrUnavailable
			}
			return out, syncRefusal(item.Reason)
		}
	}
	return out, nil
}

func (s *Service) syncSkillUsage(ctx context.Context, token string, scope Scope, raw json.RawMessage) (any, error) {
	var in TraceIngestInput
	if err := decodeSyncPayload(raw, &in); err != nil {
		return nil, err
	}
	if !sameSyncSpace(in.Scope, scope) {
		return nil, ErrInvalid
	}
	return s.IngestCompletedTrace(ctx, token, in)
}

// syncMemoryUsagePayload is what record_memory_usage queues offline.
type syncMemoryUsagePayload struct {
	Scope    Scope  `json:"scope"`
	MemoryID string `json:"memory_id"`
	EventID  string `json:"event_id"`
}

type syncMemoryUsageResult struct {
	Receipts       []SessionArchiveUsedOutput `json:"receipts"`
	LinkedSessions int                        `json:"linked_sessions"`
}

const syncArchivePages = 50

// syncMemoryUsage records the use of a memory on the session archives its
// session tags name, as record_memory_usage does online.
func (s *Service) syncMemoryUsage(ctx context.Context, token string, scope Scope, raw json.RawMessage) (any, error) {
	var in syncMemoryUsagePayload
	if err := decodeSyncPayload(raw, &in); err != nil {
		return nil, err
	}
	if in.Scope != scope || in.MemoryID == "" || in.EventID == "" || len(in.EventID) > 128 {
		return nil, ErrInvalid
	}
	mem, err := s.Get(ctx, token, colMemories, scope, in.MemoryID)
	if err != nil {
		return nil, err
	}
	sessions := map[string]bool{}
	for _, tag := range mem.Tags {
		if id, ok := strings.CutPrefix(tag, "session:"); ok {
			sessions[id] = true
		}
	}
	out := syncMemoryUsageResult{Receipts: []SessionArchiveUsedOutput{}, LinkedSessions: len(sessions)}
	if len(sessions) == 0 {
		return out, nil
	}
	return out, s.syncArchiveReceipts(ctx, token, in, sessions, &out)
}

func (s *Service) syncArchiveReceipts(ctx context.Context, token string, in syncMemoryUsagePayload, sessions map[string]bool, out *syncMemoryUsageResult) error {
	after := ""
	for range syncArchivePages {
		page, err := s.ListSessionArchives(ctx, token, SessionArchiveListInput{Scope: in.Scope, After: after, Limit: 100})
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			if !sessions[item.SessionID] {
				continue
			}
			r, err := s.SessionArchiveUsed(ctx, token, SessionArchiveUsedInput{Scope: in.Scope, ID: item.ID, MemoryID: in.MemoryID, EventID: in.EventID})
			if err != nil {
				return err
			}
			out.Receipts = append(out.Receipts, r)
		}
		if page.Next == "" || page.Next == after {
			return nil
		}
		after = page.Next
	}
	return nil
}

// syncWorkConflict is the ledger's record of a last-write-wins save over a moved checkpoint.
type syncWorkConflict struct {
	ID               string `json:"id"`
	BaseRevision     int64  `json:"base_revision"`
	ServerRevision   int64  `json:"server_revision"`
	ServerMissing    bool   `json:"server_missing,omitempty"`
	ServerCopyID     string `json:"server_copy_id,omitempty"`
	ServerCopyReason string `json:"server_copy_error,omitempty"`
}

// syncSaveWork saves a checkpoint. When the base revision moved meanwhile the
// push still wins (it arrived last), after the server's version is kept as a
// conflict copy through the same save path.
func (s *Service) syncSaveWork(ctx context.Context, token string, scope Scope, m SyncMutation) (any, any, error) {
	var in WorkCheckpointSaveInput
	if err := decodeSyncPayload(m.Payload, &in); err != nil {
		return nil, nil, err
	}
	if in.Scope != scope || m.BaseRevision != nil && *m.BaseRevision != in.ExpectedRevision {
		return nil, nil, ErrInvalid
	}
	out, err := s.SaveWorkCheckpoint(ctx, token, in)
	if !errors.Is(err, ErrConflict) {
		return out, nil, err
	}
	current, err := s.GetWorkCheckpoint(ctx, token, WorkCheckpointGetInput{Scope: scope, ID: in.ID})
	conflict := syncWorkConflict{ID: in.ID, BaseRevision: in.ExpectedRevision}
	switch {
	case errors.Is(err, ErrNotFound):
		conflict.ServerMissing, in.ExpectedRevision = true, 0
	case err != nil:
		return nil, nil, err
	case current.Revision == in.ExpectedRevision:
		return nil, nil, ErrConflict // the same event id was used for another payload
	default:
		conflict.ServerRevision, in.ExpectedRevision = current.Revision, current.Revision
		s.keepWorkConflictCopy(ctx, token, scope, m.MutationID, current, &conflict)
	}
	out, err = s.SaveWorkCheckpoint(ctx, token, in)
	if err != nil {
		return nil, nil, err
	}
	return out, conflict, nil
}

// keepWorkConflictCopy saves the replaced server version under a derived id.
func (s *Service) keepWorkConflictCopy(ctx context.Context, token string, scope Scope, mutationID string, current WorkCheckpointView, c *syncWorkConflict) {
	base := current.ID
	if len(base) > 100 {
		base = base[:100]
	}
	id := base + ".conflict-" + ContentHash(mutationID)[:12]
	pkg := current.Package
	pkg.Handoff = nil // the copy is plain history, never a second claimable handoff
	_, err := s.SaveWorkCheckpoint(ctx, token, WorkCheckpointSaveInput{Scope: scope, ID: id, EventID: "sync-conflict-" + ContentHash(mutationID)[:24], Package: pkg})
	if err != nil {
		c.ServerCopyReason, _ = errorResponse(err)
		return
	}
	c.ServerCopyID = id
}

func syncRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/sync/pull", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		in := SyncPullInput{Scope: scopeQuery(r), Cursor: q.Get("cursor")}
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				respond(w, nil, ErrInvalid)
				return
			}
			in.Limit = n
		}
		out, e := s.PullSync(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/sync/push", func(w http.ResponseWriter, r *http.Request) {
		var in SyncPushInput
		if !decodeLimit(w, r, &in, syncPushBodyLimit) {
			return
		}
		out, e := s.PushSync(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
}
