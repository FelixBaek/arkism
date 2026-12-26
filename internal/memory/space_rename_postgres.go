package memory

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Pages of a rename: rows and stored bytes read, rewritten and written at a time.
const (
	spaceRenamePage      = 500
	spaceRenamePageBytes = 8 << 20
)

// spaceGrantErr names the refusals of the grant functions (migration 0026).
func spaceGrantErr(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		switch e.Code {
		case "AKS01":
			return ErrDenied
		case "AKS02":
			return ErrHandleTaken
		}
	}
	return pgErr(err)
}

// SpaceNameFree says whether the administrator of source may copy that space to the project name of target.
func (p *Postgres) SpaceNameFree(ctx context.Context, source, target Scope) (bool, error) {
	return p.spaceNameFree(ctx, source, target, false)
}

func (p *Postgres) spaceNameFree(ctx context.Context, source, target Scope, moving bool) (bool, error) {
	if source.WorkspaceID != target.WorkspaceID {
		return false, ErrDenied
	}
	var free bool
	err := p.q().QueryRow(ctx, `SELECT arkism.space_name_free($1,$2,$3,$4)`, source.WorkspaceID, source.ProjectID, target.ProjectID, moving).Scan(&free)
	if err != nil || !free || !spaceAliasPattern.MatchString(target.ProjectID) {
		return free, spaceGrantErr(err)
	}
	// "@x" must not lead to one space and "x" to another; a space may take its own alias as its id
	owners, err := p.SpaceAliasOwners(ctx, target.WorkspaceID, target.ProjectID)
	return !slices.ContainsFunc(owners, func(r Record) bool { return !moving || spaceScope(r.Scope) != spaceScope(source) }), err
}

// OpenSpace gives a free project name the grants a copy of source starts with: the administrator's own and those of the server's workers.
func (p *Postgres) OpenSpace(ctx context.Context, source, target Scope) error {
	return p.openSpace(ctx, source, target, false)
}

func (p *Postgres) openSpace(ctx context.Context, source, target Scope, moving bool) error {
	if source.WorkspaceID != target.WorkspaceID {
		return ErrDenied
	}
	_, err := p.q().Exec(ctx, `SELECT arkism.open_space($1,$2,$3,$4)`, source.WorkspaceID, source.ProjectID, target.ProjectID, moving)
	return spaceGrantErr(err)
}

// spaceRenameLock holds back every write to the tables a rename moves until it commits. A writer then finds no grant for
// the old name, or, with a snapshot from before, fails and starts again: nothing lands under a name nobody may read.
const spaceRenameLock = `LOCK TABLE arkism.memory_records, arkism.entities, arkism.relations, arkism.execution_traces, arkism.source_events,
 arkism.code_repos, arkism.code_symbols, arkism.code_edges, arkism.retrieval_traces, arkism.task_leases, arkism.namespace_keys,
 arkism.sync_tombstones, arkism.sync_mutations IN SHARE ROW EXCLUSIVE MODE`

// spaceRenameWait is how long a person's rename waits for the writers before it. Every later write waits behind it, so it
// gives up soon and says that the server is busy.
const spaceRenameWait = `SET LOCAL lock_timeout='3s'; `

// renameSpace moves one project to a new project id of the same workspace in
// one serializable transaction: memory records (scope columns, payload and doc,
// remapped ids), the graph, traces and source events, code index, grants and
// decision counts. The new name must be free and no job of the source may hold
// a lease. A running server keeps its writes waiting meanwhile, so a person's
// rename is refused when it would take long. A preview locks and writes
// nothing: it counts the same rows.
func (p *Postgres) renameSpace(ctx context.Context, mv spaceMove, execute bool) (SpaceRenameReport, error) {
	mv.from, mv.to = spaceScope(mv.from), spaceScope(mv.to)
	if !validScope(mv.from) || !validScope(mv.to) || mv.from.WorkspaceID != mv.to.WorkspaceID || mv.from == mv.to {
		return SpaceRenameReport{}, ErrInvalid
	}
	if !execute {
		_, report, err := p.planSpaceRename(ctx, mv)
		return report, err
	}
	lock := spaceRenameLock
	if mv.actor != "" {
		lock = spaceRenameWait + lock
		// A space that is too large is refused before any write has to wait.
		report, err := p.spaceInventory(ctx, mv.from)
		if err == nil {
			err = p.checkOnlineRename(ctx, mv.from, report)
		}
		if err != nil {
			return SpaceRenameReport{}, err
		}
	}
	var report SpaceRenameReport
	err := p.runTransaction(ctx, pgx.Serializable, nil, lock, func(ctx context.Context, tx Tx) error {
		pg, ok := tx.(*Postgres)
		if !ok {
			return ErrUnavailable
		}
		m, planned, err := pg.planSpaceRename(ctx, mv)
		if err != nil {
			return err
		}
		report = planned
		if err = pg.moveSpace(ctx, m, slices.Sorted(maps.Keys(report.Records))); err == nil && m.kept {
			err = pg.keepFormerName(ctx, mv.from, mv.to)
		}
		if err != nil || mv.actor == "" {
			return err
		}
		return audit(ctx, pg, mv.to, mv.actor, "rename:space", mv.from.ProjectID)
	})
	if err != nil {
		return SpaceRenameReport{}, err
	}
	report.Executed = true
	return report, nil
}

// planSpaceRename checks that the space can move and works out what moves: the report's counts and the ids that change.
func (p *Postgres) planSpaceRename(ctx context.Context, mv spaceMove) (*spaceRenamer, SpaceRenameReport, error) {
	report, err := p.spaceInventory(ctx, mv.from)
	if err != nil {
		return nil, SpaceRenameReport{}, err
	}
	report.From, report.To = mv.from, mv.to
	if mv.actor != "" {
		err = p.checkOnlineRename(ctx, mv.from, report)
	}
	if err == nil {
		err = p.checkSpaceRename(ctx, mv)
	}
	if err != nil {
		return nil, SpaceRenameReport{}, err
	}
	collections := renameOrder(slices.Collect(maps.Keys(report.Records)))
	subs, err := p.SpaceSubScopes(ctx, mv.from, collections, spaceSubScopeMax+1)
	if err == nil && len(subs) > spaceSubScopeMax {
		err = ErrUnavailable
	}
	if err != nil {
		return nil, SpaceRenameReport{}, err
	}
	m := newSpaceRenamer(mv, subs)
	for _, col := range collections {
		if err = p.eachSpacePage(ctx, mv.from, col, renamePayloads[col], func(page []spaceRow) error { return m.planPage(col, page) }); err != nil {
			return nil, SpaceRenameReport{}, err
		}
	}
	report.SubScopes, report.IDsRemapped = len(subs), len(m.ids)
	return m, report, nil
}

// spaceInventory counts what is kept under a project name; a name with nothing at all is no space.
func (p *Postgres) spaceInventory(ctx context.Context, space Scope) (SpaceRenameReport, error) {
	report := SpaceRenameReport{Records: map[string]int64{}, Tables: map[string]int64{}}
	rows, err := p.q().Query(ctx, `SELECT part, name, n FROM arkism.space_inventory($1,$2)`, space.WorkspaceID, space.ProjectID)
	if err != nil {
		return report, spaceGrantErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var part, name string
		var n int64
		if err = rows.Scan(&part, &name, &n); err != nil {
			return report, ErrUnavailable
		}
		if part == "record" {
			report.Records[name] = n
		} else {
			report.Tables[name] = n
		}
	}
	if err = rows.Err(); err == nil && len(report.Records)+len(report.Tables) == 0 {
		return report, ErrNotFound
	}
	return report, spaceGrantErr(err)
}

// checkOnlineRename refuses a space whose move would hold back a running server's writes for long. A row of another
// table counts like a record; what such a row holds does not move with it, so only the records are weighed.
func (p *Postgres) checkOnlineRename(ctx context.Context, space Scope, report SpaceRenameReport) error {
	records := report.Records
	// A memory's own weight has its rows of the graph in it, for itself and its source.
	n, size := records[colMemories]*(spaceRenameMemoryRecords-3), int64(0)
	for _, counts := range []map[string]int64{records, report.Tables} {
		for _, count := range counts {
			n += count
		}
	}
	if n > spaceRenameOnlineRecords {
		return errSpaceTooLarge
	}
	err := p.q().QueryRow(ctx, `SELECT COALESCE(sum(octet_length(payload)),0) FROM memory_records WHERE collection=ANY($1) AND workspace_id=$2 AND project_id=$3`,
		slices.Collect(maps.Keys(records)), space.WorkspaceID, space.ProjectID).Scan(&size)
	if err != nil {
		return pgErr(err)
	}
	if size > spaceRenameOnlineBytes {
		return errSpaceTooLarge
	}
	return nil
}

// checkSpaceRename refuses a name in use and a source with a running job. An import, an export or a copy that reads or
// fills the space runs in the server without a lease, so it does not outlive a server that was stopped for the command.
func (p *Postgres) checkSpaceRename(ctx context.Context, mv spaceMove) error {
	from := mv.from
	free, err := p.spaceNameFree(ctx, from, mv.to, true)
	if err != nil {
		return err
	}
	if !free {
		return ErrHandleTaken
	}
	var busy bool
	err = p.q().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND status=$4 AND lease_until > now())`,
		colJobs, from.WorkspaceID, from.ProjectID, JobStatusRunning).Scan(&busy)
	if err != nil {
		return pgErr(err)
	}
	if !busy && mv.actor != "" {
		if busy, err = p.spaceCopying(ctx, from); err != nil {
			return err
		}
	}
	if busy {
		return ErrConflict
	}
	return nil
}

// spaceCopying says whether an export or an import of the space, or a copy from or to it, runs in the server. The row of
// a copy lies in its source, which the person who asks may not see, so the database looks (migration 0026).
func (p *Postgres) spaceCopying(ctx context.Context, space Scope) (bool, error) {
	var busy bool
	err := p.q().QueryRow(ctx, `SELECT arkism.space_copying($1,$2,$3)`, space.WorkspaceID, space.ProjectID, time.Now().Add(-spaceJobTimeout-time.Minute)).Scan(&busy)
	return busy, spaceGrantErr(err)
}

// spaceRow is one stored record of the space being renamed.
type spaceRow struct {
	scope   Scope
	id      string
	payload []byte
}

// eachSpacePage visits a collection of the space in index order, page after page. A visit may move its rows out of the space.
func (p *Postgres) eachSpacePage(ctx context.Context, space Scope, col string, payload bool, visit func([]spaceRow) error) error {
	after := spaceRow{}
	for {
		rows, err := p.q().Query(ctx, `SELECT user_id, agent_id, id, payload FROM (
 SELECT user_id, agent_id, id, payload, sum(octet_length(payload)) OVER (ORDER BY user_id, agent_id, id ROWS UNBOUNDED PRECEDING)-octet_length(payload) AS before
 FROM (SELECT user_id, agent_id, id, CASE WHEN $4 THEN payload ELSE ''::bytea END AS payload FROM memory_records
  WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND (user_id,agent_id,id) > ($5,$6,$7) ORDER BY user_id, agent_id, id LIMIT $8) r) s
WHERE before < $9 ORDER BY user_id, agent_id, id`, col, space.WorkspaceID, space.ProjectID, payload, after.scope.UserID, after.scope.AgentID, after.id, spaceRenamePage, spaceRenamePageBytes)
		if err != nil {
			return pgErr(err)
		}
		page := []spaceRow{}
		for rows.Next() {
			r := spaceRow{scope: space}
			if err = rows.Scan(&r.scope.UserID, &r.scope.AgentID, &r.id, &r.payload); err != nil {
				rows.Close()
				return ErrUnavailable
			}
			page = append(page, r)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return pgErr(err)
		}
		if len(page) == 0 {
			return nil
		}
		if err = visit(page); err != nil {
			return err
		}
		after = page[len(page)-1]
	}
}

// moveSpace gives the new name the old one's grants, moves every row, and closes the old name, which refuses a rename that left one behind.
func (p *Postgres) moveSpace(ctx context.Context, m *spaceRenamer, collections []string) error {
	if err := p.openSpace(ctx, m.from, m.to, true); err != nil {
		return err
	}
	if err := p.moveSpaceTables(ctx, m); err != nil {
		return err
	}
	for _, col := range collections {
		if err := p.eachSpacePage(ctx, m.from, col, true, func(page []spaceRow) error { return p.moveSpaceRecords(ctx, m, col, page) }); err != nil {
			return err
		}
	}
	_, err := p.q().Exec(ctx, `SELECT arkism.close_space($1,$2,$3)`, m.from.WorkspaceID, m.from.ProjectID, m.to.ProjectID)
	return spaceGrantErr(err)
}

// keepFormerName adds the old name to those the space had (formerNames), also a second time: the ids follow every rename.
// A record of an earlier rename has moved along.
func (p *Postgres) keepFormerName(ctx context.Context, from, to Scope) error {
	now, id := time.Now().UTC(), scopedSingletonID(formerNames, to)
	r, err := p.Get(ctx, colJobs, to, id)
	if errors.Is(err, ErrNotFound) {
		return p.Insert(ctx, colJobs, Record{ID: id, Scope: to, Kind: "space_former_names", Status: JobStatusDone, Revision: 1, Tags: []string{from.ProjectID}, CreatedAt: now, UpdatedAt: now})
	}
	if err != nil {
		return err
	}
	r.Tags, r.Revision, r.UpdatedAt = append(r.Tags, from.ProjectID), r.Revision+1, now
	return p.Replace(ctx, colJobs, r, r.Revision-1)
}

// moveSpaceTables moves the rows outside memory_records. Parent and child of
// each foreign key move in one statement, so the keys hold at its end.
func (p *Postgres) moveSpaceTables(ctx context.Context, m *spaceRenamer) error {
	// The ids go as two lists: one jsonb holds at most 256 MB, which a very large space exceeds.
	olds, news := make([]string, 0, len(m.ids)), make([]string, 0, len(m.ids))
	for was, is := range m.ids {
		olds, news = append(olds, was), append(news, is)
	}
	if _, err := p.q().Exec(ctx, `WITH m AS MATERIALIZED (SELECT x.was, x.is_now FROM unnest($4::text[],$5::text[]) AS x(was,is_now)),
 e AS (UPDATE entities e SET project_id=$3, external_id=COALESCE(m.is_now, o.external_id)
  FROM entities o LEFT JOIN m ON m.was=o.external_id WHERE o.organization_id=$1 AND o.project_id=$2 AND e.ctid=o.ctid)
UPDATE relations r SET project_id=$3, source_id=COALESCE(s.is_now, o.source_id), target_id=COALESCE(t.is_now, o.target_id),
 metadata=CASE WHEN v.is_now IS NULL THEN o.metadata ELSE jsonb_set(o.metadata, '{evidence,id}', to_jsonb(v.is_now)) END
FROM relations o LEFT JOIN m s ON s.was=o.source_id LEFT JOIN m t ON t.was=o.target_id LEFT JOIN m v ON v.was=o.metadata->'evidence'->>'id'
WHERE o.organization_id=$1 AND o.project_id=$2 AND r.ctid=o.ctid`, m.from.WorkspaceID, m.from.ProjectID, m.to.ProjectID, olds, news); err != nil {
		return pgErr(err)
	}
	for _, sql := range []string{
		`WITH t AS (UPDATE execution_traces SET project_id=$3 WHERE organization_id=$1 AND project_id=$2)
UPDATE source_events SET project_id=$3 WHERE organization_id=$1 AND project_id=$2`,
		`WITH r AS (UPDATE code_repos SET project_id=$3 WHERE organization_id=$1 AND project_id=$2), s AS (UPDATE code_symbols SET project_id=$3 WHERE organization_id=$1 AND project_id=$2)
UPDATE code_edges SET project_id=$3 WHERE organization_id=$1 AND project_id=$2`,
		`UPDATE retrieval_traces SET project_id=$3 WHERE workspace_id=$1 AND project_id=$2`,
		`UPDATE task_leases SET project_id=$3 WHERE workspace_id=$1 AND project_id=$2`,
		`UPDATE namespace_keys SET project_id=$3 WHERE workspace_id=$1 AND project_id=$2`,
		`UPDATE sync_tombstones SET project_id=$3 WHERE workspace_id=$1 AND project_id=$2`,
		`UPDATE sync_mutations SET project_id=$3 WHERE workspace_id=$1 AND project_id=$2`,
	} {
		if _, err := p.q().Exec(ctx, sql, m.from.WorkspaceID, m.from.ProjectID, m.to.ProjectID); err != nil {
			return pgErr(err)
		}
	}
	return nil
}

// moveSpaceRecords rewrites one page of records under the new name.
func (p *Postgres) moveSpaceRecords(ctx context.Context, m *spaceRenamer, col string, page []spaceRow) error {
	olds, news, payloads, docs := make([]string, len(page)), make([]string, len(page)), make([][]byte, len(page)), make([]string, len(page))
	for i, r := range page {
		b, err := m.move(col, r.payload)
		if err != nil {
			return err
		}
		rec, err := pgDecode(b)
		if err != nil || rec.ID != m.id(r.id) || spaceScope(rec.Scope) != m.to {
			return ErrUnavailable // a document whose own scope or id did not follow: stop before half a space moves
		}
		if b, err = p.resealRenamed(ctx, r.id, rec, b); err != nil {
			return err
		}
		olds[i], news[i], payloads[i], docs[i] = r.id, rec.ID, b, string(storageDoc(b))
	}
	tag, err := p.q().Exec(ctx, `UPDATE memory_records r SET id=x.new, project_id=$2, payload=x.payload, doc=x.doc::jsonb
FROM unnest($3::text[],$4::text[],$5::bytea[],$6::text[]) AS x(old,new,payload,doc) WHERE r.collection=$1 AND r.id=x.old`, col, m.to.ProjectID, olds, news, payloads, docs)
	if err != nil {
		return pgErr(err)
	}
	if tag.RowsAffected() != int64(len(page)) {
		return ErrConflict
	}
	return nil
}

// resealRenamed re-seals an encrypted-space record whose id the rename changed: its sealed body
// is bound to the record id (space_seal.go). Other records keep their bytes.
func (p *Postgres) resealRenamed(ctx context.Context, oldID string, rec Record, b []byte) ([]byte, error) {
	if rec.SpaceSealed == nil || rec.ID == oldID {
		return b, nil
	}
	sealed, err := p.resealMoved(ctx, oldID, rec)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(b, &fields); err != nil {
		return nil, ErrUnavailable
	}
	if fields["space_sealed"], err = storeMarshal(*sealed); err != nil {
		return nil, ErrUnavailable
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}
