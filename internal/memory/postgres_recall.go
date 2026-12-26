package memory

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"time"
)

// recallWindowSQL keeps rows with any event-time field in the window, a superset;
// windowHits then applies hitEventTime's precedence exactly. Stored times are
// {"$date": ...} objects (storecodec.go), so each is read through ->>'$date'.
const recallWindowSQL = `((doc->'occurred'->'from'->>'$date')::timestamptz < $%d AND (doc->'occurred'->'to'->>'$date')::timestamptz > $%d
 OR (doc->'memory_context'->'observed_at'->>'$date')::timestamptz >= $%d AND (doc->'memory_context'->'observed_at'->>'$date')::timestamptz < $%d
 OR left(doc->'memory_context'->>'valid_from',10) BETWEEN $%d AND $%d
 OR (doc->'effective_at'->>'$date')::timestamptz >= $%d AND (doc->'effective_at'->>'$date')::timestamptz < $%d
 OR (doc->'created_at'->>'$date')::timestamptz >= $%d AND (doc->'created_at'->>'$date')::timestamptz < $%d)`

func (p *Postgres) SearchMemoriesInWindow(ctx context.Context, in SearchInput, from, to time.Time) ([]Hit, error) {
	if checkScope(in.Scope) != nil || !from.Before(to) || in.Limit < 1 || in.Limit > 50 {
		return nil, ErrInvalid
	}
	criteria, err := normalizeSearchCriteria(in.SearchCriteria)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	w, loc := timeWindow{From: from, To: to}, from.Location()
	// valid_from dates get a day of slack each side: an RFC3339 value in another offset can carry the neighbouring date.
	args := []any{to, from, from, to, from.AddDate(0, 0, -1).Format(time.DateOnly), to.AddDate(0, 0, 1).Format(time.DateOnly), from, to, from, to}
	where, params := pgSearchWhere(criteria, colMemories, now, recallWindowSQL, args)
	about, others, err := p.windowIDs(ctx, in, where, params, w, loc)
	if err != nil {
		return nil, err
	}
	maxDistance := cmp.Or(p.vectorMaxDistance, DefaultVectorMaxDistance)
	check := func(r Record) []Hit {
		return slices.DeleteFunc(windowHits([]Record{r}, criteria, now, w, loc, 1), func(h Hit) bool {
			return in.windowTopicGroup(r, h, maxDistance) == windowOffTopic
		})
	}
	hits, err := p.appendWindowHits(ctx, in, []Hit{}, about, check)
	if err != nil || len(hits) == in.Limit || len(others) == 0 {
		return hits, err
	}
	near, err := p.windowNearIDs(ctx, in, others, maxDistance+datedMemoryMargin)
	if err != nil {
		return nil, err
	}
	return p.appendWindowHits(ctx, in, hits, near, check)
}

// appendWindowHits loads the records of ids in that order until there are in.Limit hits. The
// full check runs on the payloads, so a refused row makes room for the next id.
func (p *Postgres) appendWindowHits(ctx context.Context, in SearchInput, hits []Hit, ids []string, check func(Record) []Hit) ([]Hit, error) {
	for size := 2 * in.Limit; len(ids) > 0 && len(hits) < in.Limit; size *= 2 {
		batch := ids[:min(size, len(ids))]
		ids = ids[len(batch):]
		rows, _, err := p.queryRecords(ctx, colMemories, in.Scope, "SELECT payload FROM memory_records WHERE "+windowScopeSQL+" AND id=ANY($6::text[]) ORDER BY array_position($6::text[],id)", []any{batch}, len(batch))
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			hits = append(hits, check(r)...)
		}
	}
	return hits[:min(in.Limit, len(hits))], nil
}

const windowScopeSQL = "collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5"

func windowScopeArgs(scope Scope) []any {
	return []any{colMemories, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID}
}

// windowTimesSQL is the part of a record that hitEventTime reads.
const windowTimesSQL = `jsonb_strip_nulls(jsonb_build_object('occurred',doc->'occurred','memory_context',jsonb_build_object('observed_at',doc->'memory_context'->'observed_at','valid_from',doc->'memory_context'->'valid_from'),'effective_at',doc->'effective_at','created_at',doc->'created_at','updated_at',doc->'updated_at'))::text`

// windowWordsSQL adds the part a topic's words are looked for in; an encrypted space keeps it
// sealed, bound to the id.
const windowWordsSQL = `jsonb_strip_nulls(jsonb_build_object('_id',doc->'_id','text',doc->'text','summary',doc->'summary','keywords',doc->'keywords','space_sealed',doc->'space_sealed','occurred',doc->'occurred','memory_context',doc->'memory_context','effective_at',doc->'effective_at','created_at',doc->'created_at','updated_at',doc->'updated_at'))::text`

// windowIDs lists the ids whose event time is in w, newest event first, ties in query order:
// those with the words of the question's topic, all when it has none, and the others.
func (p *Postgres) windowIDs(ctx context.Context, in SearchInput, where string, params []any, w timeWindow, loc *time.Location) (about, others []string, err error) {
	// Order the whole SQL superset by event time before any cut, but read only the fields
	// needed for that: decoding every payload of a wide window took seconds.
	fields := windowTimesSQL
	if len(in.windowTopic) > 0 {
		fields = windowWordsSQL
	}
	query := "SELECT id," + fields + " FROM (SELECT id,updated_at,doc #> '{}' AS doc FROM memory_records WHERE " + windowScopeSQL + " OFFSET 0) memory_records WHERE (" + where + ") ORDER BY updated_at DESC,id ASC"
	rows, err := p.q().Query(ctx, query, append(windowScopeArgs(in.Scope), params...)...)
	if err != nil {
		return nil, nil, pgErr(err)
	}
	defer rows.Close()
	hits := []Hit{}
	for rows.Next() {
		var id, doc string
		if err := rows.Scan(&id, &doc); err != nil {
			return nil, nil, ErrUnavailable
		}
		r, err := p.decode(ctx, []byte(doc))
		if err != nil {
			return nil, nil, ErrUnavailable
		}
		h := Hit{ID: id, Text: r.Text, Summary: r.Summary, keywords: r.Keywords, Occurred: r.Occurred, MemoryContext: r.MemoryContext, CreatedAt: &r.CreatedAt, EffectiveAt: r.EffectiveAt, UpdatedAt: r.UpdatedAt}
		if hitInWindow(h, w, loc) {
			hits = append(hits, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, pgErr(err)
	}
	sort.SliceStable(hits, func(i, j int) bool { return hitEventTime(hits[i], loc).After(hitEventTime(hits[j], loc)) })
	for _, h := range hits {
		if in.holdsWindowTopic(h) {
			about = append(about, h.ID)
		} else {
			others = append(others, h.ID)
		}
	}
	return about, others, nil
}

// windowNearIDs keeps the ids whose vector is at most maxDistance from the question's, in their
// order, without loading a record. The column holds rounded numbers, hence the small allowance.
func (p *Postgres) windowNearIDs(ctx context.Context, in SearchInput, ids []string, maxDistance float64) ([]string, error) {
	if len(in.queryVector) != VectorDimension || in.querySpace == "" {
		return nil, nil
	}
	rows, err := p.q().Query(ctx, "SELECT id FROM memory_records WHERE "+windowScopeSQL+" AND id=ANY($6::text[]) AND embedding_space=$7 AND embedding_dimension=1024 AND embedding <=> $8::vector <= $9",
		append(windowScopeArgs(in.Scope), ids, in.querySpace, vectorSQL(in.queryVector), maxDistance+0.001)...)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	near := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, ErrUnavailable
		}
		near[id] = true
	}
	return slices.DeleteFunc(ids, func(id string) bool { return !near[id] }), pgErr(rows.Err())
}

// windowHits keeps the live approved memories whose event time is in w, newest event first.
func windowHits(rows []Record, criteria SearchCriteria, now time.Time, w timeWindow, loc *time.Location, limit int) []Hit {
	hits := []Hit{}
	for _, r := range rows {
		if r.ApprovedBy == "" || !criteria.matchesRecord(r) || !searchableLive(r, colMemories, "", now, nil, false) {
			continue
		}
		if h := searchHit(r, colMemories, reasonTemporal); hitInWindow(h, w, loc) {
			hits = append(hits, h)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hitEventTime(hits[i], loc).After(hitEventTime(hits[j], loc)) })
	return hits[:min(limit, len(hits))]
}

// memoryNeighborsSQL walks one relations step from the seed memories: outgoing and
// incoming memory edges of any kind, and memory -mentions-> X <-mentions- memory.
// Each branch is LATERAL-limited per seed so a hub node cannot blow up the query.
const memoryNeighborsSQL = `WITH seed AS (SELECT id, pos FROM unnest($5::text[]) WITH ORDINALITY AS s(id, pos)),
edge AS (
 SELECT n.id, s.pos FROM seed s CROSS JOIN LATERAL (SELECT r.target_id AS id FROM relations r
  WHERE r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4
  AND r.source_kind IN ('memory','lesson') AND r.source_id=s.id AND r.target_kind IN ('memory','lesson') ORDER BY r.target_id,r.target_kind,r.relation_kind LIMIT $7) n
 UNION ALL
 SELECT n.id, s.pos FROM seed s CROSS JOIN LATERAL (SELECT r.source_id AS id FROM relations r
  WHERE r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4
  AND r.target_kind IN ('memory','lesson') AND r.target_id=s.id AND r.source_kind IN ('memory','lesson') ORDER BY r.source_id,r.source_kind,r.relation_kind LIMIT $7) n
 UNION ALL
 SELECT n.id, s.pos FROM seed s CROSS JOIN LATERAL (SELECT m.target_kind, m.target_id FROM relations m
  WHERE m.organization_id=$1 AND m.project_id=$2 AND m.user_id=$3 AND m.agent_id=$4
  AND m.source_kind IN ('memory','lesson') AND m.source_id=s.id AND m.relation_kind='mentions' ORDER BY m.target_kind,m.target_id LIMIT $7) x
 CROSS JOIN LATERAL (SELECT o.source_id AS id FROM relations o
  WHERE o.organization_id=$1 AND o.project_id=$2 AND o.user_id=$3 AND o.agent_id=$4
  AND o.target_kind=x.target_kind AND o.target_id=x.target_id AND o.relation_kind='mentions' AND o.source_kind IN ('memory','lesson') ORDER BY o.source_id,o.source_kind LIMIT $7) n)
SELECT id FROM edge WHERE id <> ALL($5::text[]) GROUP BY id ORDER BY count(*) DESC, min(pos) ASC, id ASC LIMIT $6`

func (p *Postgres) MemoryNeighbors(ctx context.Context, scope Scope, seeds []string, limit int) ([]string, error) {
	if checkScope(scope) != nil || len(seeds) == 0 || len(seeds) > 50 || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, memoryNeighborsSQL, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, seeds, limit, graphFanOut)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, pgErr(err)
		}
		out = append(out, id)
	}
	return out, pgErr(rows.Err())
}
