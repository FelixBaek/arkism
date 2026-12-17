package memory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const syncBackfillBatch = 500

var _ SyncStore = (*Postgres)(nil)

// SyncChanges reads changed records and tombstones of one exact scope under
// row-level security (db:read). Only transactions older than the oldest one
// still running are read, so the returned horizon never passes a change that
// could still commit below it.
func (p *Postgres) SyncChanges(ctx context.Context, scope Scope, after SyncCursor, limit int) ([]SyncChange, SyncCursor, error) {
	if !validScope(scope) || limit < 1 || limit > syncPullMaxLimit {
		return nil, SyncCursor{}, ErrInvalid
	}
	var xminText string
	if err := p.q().QueryRow(ctx, `SELECT pg_snapshot_xmin(pg_current_snapshot())::text`).Scan(&xminText); err != nil {
		return nil, SyncCursor{}, pgErr(err)
	}
	xmin, err := strconv.ParseUint(xminText, 10, 64)
	if err != nil {
		return nil, SyncCursor{}, ErrUnavailable
	}
	horizon := SyncCursor{XID: xmin}
	rows, err := p.q().Query(ctx, `SELECT kind,collection,id,xid,seq,payload FROM (
 (SELECT 'r' AS kind,collection,id,change_xid AS xid,change_seq AS seq,payload FROM memory_records
  WHERE workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4 AND collection IN ('memories','skills')
   AND change_seq IS NOT NULL AND (change_xid,change_seq)>($5::text::xid8,$6::text::bigint) AND change_xid<$7::text::xid8
  ORDER BY change_xid,change_seq LIMIT $8)
 UNION ALL
 (SELECT 't',collection,record_id,change_xid,change_seq,NULL::bytea FROM sync_tombstones
  WHERE workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4
   AND (change_xid,change_seq)>($5::text::xid8,$6::text::bigint) AND change_xid<$7::text::xid8
  ORDER BY change_xid,change_seq LIMIT $8)) c ORDER BY xid,seq LIMIT $8`,
		scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID,
		strconv.FormatUint(after.XID, 10), strconv.FormatUint(after.Seq, 10), xminText, limit+1)
	if err != nil {
		return nil, SyncCursor{}, pgErr(err)
	}
	defer rows.Close()
	out := []SyncChange{}
	for rows.Next() {
		c, err := scanSyncChange(rows)
		if err != nil {
			return nil, SyncCursor{}, err
		}
		out = append(out, c)
	}
	return out, horizon, pgErr(rows.Err())
}

func scanSyncChange(rows pgx.Rows) (SyncChange, error) {
	var kind, xid string
	var seq int64
	var payload []byte
	var c SyncChange
	if err := rows.Scan(&kind, &c.Collection, &c.ID, &xid, &seq, &payload); err != nil {
		return c, ErrUnavailable
	}
	x, err := strconv.ParseUint(xid, 10, 64)
	if err != nil || seq < 0 {
		return c, ErrUnavailable
	}
	c.Cursor, c.Deleted = SyncCursor{XID: x, Seq: uint64(seq)}, kind == "t"
	if !c.Deleted {
		if c.Record, err = pgDecode(payload); err != nil {
			return c, err
		}
	}
	return c, nil
}

// SyncMutation reads one recorded push mutation (db:read).
func (p *Postgres) SyncMutation(ctx context.Context, scope Scope, principal, mutationID string) (SyncLedgerEntry, bool, error) {
	e := SyncLedgerEntry{MutationID: mutationID, Principal: principal}
	var result, conflict []byte
	err := p.q().QueryRow(ctx, `SELECT origin_node,kind,payload_hash,status,result,conflict FROM sync_mutations
WHERE workspace_id=$1 AND project_id=$2 AND principal=$3 AND mutation_id=$4`,
		scope.WorkspaceID, scope.ProjectID, principal, mutationID).Scan(&e.OriginNode, &e.Kind, &e.PayloadHash, &e.Status, &result, &conflict)
	if errors.Is(err, pgx.ErrNoRows) {
		return SyncLedgerEntry{}, false, nil
	}
	if err != nil {
		return SyncLedgerEntry{}, false, pgErr(err)
	}
	e.Result, e.Conflict = result, conflict
	return e, true, nil
}

// RecordSyncMutation records a mutation once; a concurrent first record wins (db:write).
func (p *Postgres) RecordSyncMutation(ctx context.Context, scope Scope, e SyncLedgerEntry) error {
	result := e.Result
	if len(result) == 0 {
		result = json.RawMessage("{}")
	}
	var conflict any
	if len(e.Conflict) > 0 {
		conflict = string(e.Conflict)
	}
	_, err := p.q().Exec(ctx, `INSERT INTO sync_mutations (workspace_id,project_id,principal,mutation_id,origin_node,kind,payload_hash,status,result,conflict)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb) ON CONFLICT DO NOTHING`,
		scope.WorkspaceID, scope.ProjectID, e.Principal, e.MutationID, e.OriginNode, e.Kind, e.PayloadHash, e.Status, string(result), conflict)
	return pgErr(err)
}

// BackfillSyncChanges numbers memories and skills written before migration
// 0016, in batches, until none is left or the budget is spent. The numbering
// trigger does the work; it reports whether rows are still pending.
func (p *Postgres) BackfillSyncChanges(ctx context.Context, budget time.Duration) (int, bool, error) {
	deadline, filled := time.Now().Add(budget), 0
	for time.Now().Before(deadline) && ctx.Err() == nil {
		tag, err := p.q().Exec(ctx, `UPDATE memory_records SET change_seq=change_seq WHERE (collection,id) IN (
 SELECT collection,id FROM memory_records WHERE change_seq IS NULL AND collection IN ('memories','skills') LIMIT $1)`, syncBackfillBatch)
		if err != nil {
			return filled, true, pgErr(err)
		}
		filled += int(tag.RowsAffected())
		if tag.RowsAffected() == 0 {
			return filled, false, nil
		}
	}
	return filled, true, nil
}

// SyncSourceRecord is one current record the in-memory sync store observes.
type SyncSourceRecord struct {
	Collection string
	Record     Record
}

// MemorySync is the in-memory sync store: it numbers every change it observes
// in Source (new, changed or gone records of a scope) the first time a pull
// looks, and keeps the push ledger in a map. The in-memory test repository uses it.
type MemorySync struct {
	// Source lists the current memories and skills of one exact scope.
	Source func(Scope) []SyncSourceRecord

	mu     sync.Mutex
	seq    uint64
	seen   map[string]memorySyncEntry
	ledger map[string]SyncLedgerEntry
}

type memorySyncEntry struct {
	scope   Scope
	change  SyncChange
	version string
}

func memorySyncVersion(r Record) string {
	return strconv.FormatInt(r.Revision, 10) + "|" + r.Status + "|" + r.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + r.ActiveVersion
}

// observe numbers the scope's new, changed and deleted records.
func (m *MemorySync) observe(scope Scope) {
	if m.seen == nil {
		m.seen = map[string]memorySyncEntry{}
	}
	present := map[string]bool{}
	for _, src := range m.Source(scope) {
		key := src.Collection + "\x00" + src.Record.ID
		present[key] = true
		version := memorySyncVersion(src.Record)
		if old, ok := m.seen[key]; ok && old.scope == scope && old.version == version && !old.change.Deleted {
			continue
		}
		m.seq++
		m.seen[key] = memorySyncEntry{scope: scope, version: version,
			change: SyncChange{Collection: src.Collection, ID: src.Record.ID, Cursor: SyncCursor{XID: m.seq, Seq: m.seq}, Record: src.Record}}
	}
	for key, e := range m.seen {
		if e.scope == scope && !present[key] && !e.change.Deleted {
			m.seq++
			e.change = SyncChange{Collection: e.change.Collection, ID: e.change.ID, Cursor: SyncCursor{XID: m.seq, Seq: m.seq}, Deleted: true}
			m.seen[key] = e
		}
	}
}

func (m *MemorySync) SyncChanges(_ context.Context, scope Scope, after SyncCursor, limit int) ([]SyncChange, SyncCursor, error) {
	if !validScope(scope) || limit < 1 || limit > syncPullMaxLimit || m.Source == nil {
		return nil, SyncCursor{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.observe(scope)
	out := []SyncChange{}
	for _, e := range m.seen {
		if e.scope == scope && after.less(e.change.Cursor) {
			out = append(out, e.change)
		}
	}
	slices.SortFunc(out, func(a, b SyncChange) int {
		if a.Cursor.less(b.Cursor) {
			return -1
		}
		return 1
	})
	if len(out) > limit+1 {
		out = out[:limit+1]
	}
	return out, SyncCursor{XID: m.seq + 1}, nil
}

func memorySyncLedgerKey(scope Scope, principal, id string) string {
	return scope.WorkspaceID + "\x00" + scope.ProjectID + "\x00" + principal + "\x00" + id
}

func (m *MemorySync) SyncMutation(_ context.Context, scope Scope, principal, mutationID string) (SyncLedgerEntry, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.ledger[memorySyncLedgerKey(scope, principal, mutationID)]
	return e, ok, nil
}

func (m *MemorySync) RecordSyncMutation(_ context.Context, scope Scope, e SyncLedgerEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ledger == nil {
		m.ledger = map[string]SyncLedgerEntry{}
	}
	key := memorySyncLedgerKey(scope, e.Principal, e.MutationID)
	if _, ok := m.ledger[key]; !ok {
		m.ledger[key] = e
	}
	return nil
}

// SyncLedger lists the recorded mutations of a scope (tests and diagnostics).
func (m *MemorySync) SyncLedger(scope Scope) []SyncLedgerEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SyncLedgerEntry{}
	for _, e := range m.ledger {
		if _, ok := m.ledger[memorySyncLedgerKey(scope, e.Principal, e.MutationID)]; ok {
			out = append(out, e)
		}
	}
	return out
}
