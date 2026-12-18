package memory

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// DefaultVectorIndexMinScope is the number of records a scope's collection must hold before the
// memories vector lane asks the HNSW index instead of comparing every vector in the scope.
// Measured on 112,000 memories (Postgres 17, pgvector 0.8.1, 1,024-dimension vectors): the exact
// lane read 10,000 memories in 0.5 s and 100,000 in 4.5-5.7 s, the index 6-11 ms once cached.
// The index spans every scope, so a small scope beside large ones would make the iterative
// index scan step over many other scopes' vectors before it found enough of its own (5.5 s
// for 500 memories beside 112,000); below this size the exact scan is both cheap and complete.
// shortcut: one size for every table; a deployment with millions of memories in other scopes
// may want a larger value, which the fallback to the exact scan keeps correct either way.
const DefaultVectorIndexMinScope = 5000

// vectorIndexEFSearchMax is pgvector's upper bound for hnsw.ef_search.
const vectorIndexEFSearchMax = 1000

// pgVectorLaneRows reads the vector lane's candidates: the nearest rows under the full tenant,
// RLS, lifecycle and criteria predicate, then the distance cut (pgVectorCut) over them. A large
// memories scope asks the memory_records_memory_graph_vector HNSW index (migration 0004); any
// other collection, a small scope, or an index answer with fewer rows than asked for reads the
// scope exactly. Both paths keep every filter in the same statement, so the index can only
// narrow which visible rows come back, never add a row the exact scan could not return.
func (p *Postgres) pgVectorLaneRows(ctx context.Context, collection string, scope Scope, criteria SearchCriteria, now time.Time, vector, space string, limit int) ([]Record, error) {
	where, params, vectorParam := pgVectorLaneWhere(criteria, collection, now, vector, space)
	candidates := max(limit*3, limit)
	cut := pgVectorCut(p.vectorMaxDistance, collection == colSkillVersions, criteria.listing)
	if collection == colMemories {
		rows, complete, err := p.pgVectorIndexRows(ctx, scope, where, params, vectorParam, candidates, cut)
		if err != nil || complete {
			return rows, err
		}
	}
	rows, _, err := p.pgVectorRows(ctx, p.q(), collection, scope, pgVectorExactSQL(where, vectorParam, len(params)+6, cut), params, candidates)
	return rows, err
}

// pgVectorLaneWhere is the vector lane's predicate after the tenant fence ($1-$5), its
// parameters from $6, and the vector's parameter number.
func pgVectorLaneWhere(criteria SearchCriteria, collection string, now time.Time, vector, space string) (string, []any, int) {
	// The embedding_space and embedding_dimension columns are written with the vector itself
	// (encodeRecord), so they say the same as doc.embedding without reading doc for every row.
	where, params := pgSearchWhere(criteria, collection, now, "embedding IS NOT NULL AND embedding_space=$%d AND embedding_dimension=1024 AND embedding <=> $%d::vector < 2", []any{space, vector})
	_, stateArgs := pgSearchState(criteria, now, 6)
	return where, params, 6 + len(stateArgs) + 1 // space is the first lane argument, the vector the second
}

// pgVectorIndexRows asks the HNSW index when the scope is large enough. complete is false when
// the exact scan must answer instead: a small scope, or an index scan that stopped (at
// hnsw.max_scan_tuples) before it found as many visible candidates as asked for.
func (p *Postgres) pgVectorIndexRows(ctx context.Context, scope Scope, where string, params []any, vectorParam, candidates int, cut string) (rows []Record, complete bool, err error) {
	minScope := p.vectorIndexMinScope
	if minScope == 0 {
		minScope = DefaultVectorIndexMinScope
	}
	if minScope < 0 {
		return nil, false, nil
	}
	var size int
	if err = p.q().QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5 LIMIT $6) s`,
		colMemories, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, minScope).Scan(&size); err != nil {
		return nil, false, pgErr(err)
	}
	if size < minScope {
		return nil, false, nil
	}
	// The index orders by the halfvec copy (about 1e-3 off) and HNSW is approximate: twice the
	// candidates come back from it and the exact vector distance ranks them. ef_search 200 gave the
	// same top 10 as the exact scan for 22 of 22 real-embedding queries at 10,000 and 100,000
	// memories (100 gave 106 and 109 of 110 rows).
	scan := 2 * candidates
	ef := min(max(scan, 200), vectorIndexEFSearchMax)
	sql := pgVectorIndexSQL(where, vectorParam, len(params)+6, cut)
	err = p.withVectorIndexScan(ctx, ef, func(q pgQuery) error {
		var found int
		rows, found, err = p.pgVectorRows(ctx, q, colMemories, scope, sql, append(append([]any{}, params...), scan), candidates)
		complete = found >= candidates
		return err
	})
	return rows, complete, err
}

// withVectorIndexScan runs fn with the settings an index-ordered vector lane needs, limited to
// fn's statements. The jsonb lifecycle filters make the planner expect one row, so it would sort
// a full scope scan; sorting off leaves the ordered index scan. The iterative scan keeps reading
// the index until enough rows pass every filter, in strict distance order so a farther row cannot
// take a nearer one's place. Inside a caller's transaction a savepoint keeps the settings from
// outliving fn.
func (p *Postgres) withVectorIndexScan(ctx context.Context, ef int, fn func(pgQuery) error) error {
	// The vector input function loads pgvector first, so the hnsw settings are its real ones and not
	// placeholders: on PostgreSQL 16 a placeholder set in the savepoint kept its value after the
	// rollback to it once the library defined the setting.
	settings := fmt.Sprintf(`SELECT '[0]'::vector; SET LOCAL hnsw.iterative_scan = strict_order; SET LOCAL hnsw.ef_search = %d; SET LOCAL enable_sort = off`, ef)
	if p.tx != nil {
		q := p.q()
		if _, err := q.Exec(ctx, `SAVEPOINT arkism_vector_lane; `+settings); err != nil {
			return pgErr(err)
		}
		err := fn(q)
		if _, e := q.Exec(ctx, `ROLLBACK TO SAVEPOINT arkism_vector_lane; RELEASE SAVEPOINT arkism_vector_lane`); e != nil && err == nil {
			err = pgErr(e)
		}
		return err
	}
	return p.transactionWithIsolation(ctx, pgx.ReadCommitted, func(ctx context.Context, tx Tx) error {
		q := tx.(*Postgres).q()
		if _, err := q.Exec(ctx, settings); err != nil {
			return pgErr(err)
		}
		return fn(q)
	})
}

// pgVectorScope is the tenant fence and lane predicate both paths read under.
func pgVectorScope(where string) string {
	return `FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5 AND (` + where + `)`
}

// pgVectorExactSQL compares every visible vector in the scope once and keeps the nearest.
// Parameters: scope ($1-$5), the lane's ($6...), then the candidate count at limitParam.
func pgVectorExactSQL(where string, vectorParam, limitParam int, cut string) string {
	distance := fmt.Sprintf("embedding <=> $%d::vector", vectorParam)
	return pgVectorSelect(`SELECT payload, id, `+distance+` AS d `+pgVectorScope(where), cut, limitParam)
}

// pgVectorIndexSQL asks the halfvec HNSW index for the number of rows at scanParam in
// approximate order, then ranks them by the exact distance; the candidate count follows it.
func pgVectorIndexSQL(where string, vectorParam, scanParam int, cut string) string {
	distance := fmt.Sprintf("embedding <=> $%d::vector", vectorParam)
	approximate := fmt.Sprintf("embedding::halfvec(1024) <=> $%d::halfvec(1024)", vectorParam)
	index := fmt.Sprintf(`SELECT payload, id, embedding %s ORDER BY %s LIMIT $%d`, pgVectorScope(where), approximate, scanParam)
	return pgVectorSelect(`SELECT payload, id, `+distance+` AS d FROM (`+index+`) a`, cut, scanParam+1)
}

// pgVectorSelect keeps the nearest candidates and returns each in distance order with its
// payload when it passes the cut, NULL otherwise, so the caller learns how many candidates
// there were as well as which pass.
func pgVectorSelect(candidates, cut string, limitParam int) string {
	return fmt.Sprintf(`WITH c AS MATERIALIZED (%s ORDER BY d, id LIMIT $%d)
SELECT CASE WHEN %s THEN payload END FROM c ORDER BY d, id`, candidates, limitParam, cut)
}

// pgVectorRows runs a pgVectorSelect statement; found counts the candidates before the cut.
func (p *Postgres) pgVectorRows(ctx context.Context, q pgQuery, collection string, scope Scope, sql string, args []any, candidates int) (out []Record, found int, err error) {
	if err := checkScope(scope); err != nil || collection == "" || candidates <= 0 {
		return nil, 0, ErrInvalid
	}
	params := append([]any{collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID}, args...)
	params = append(params, candidates)
	rows, err := q.Query(ctx, sql, params...)
	if err != nil {
		return nil, 0, pgErr(err)
	}
	defer rows.Close()
	out = []Record{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, 0, ErrUnavailable
		}
		found++
		if payload == nil {
			continue
		}
		rec, err := p.decode(ctx, payload)
		if err != nil {
			return nil, 0, ErrUnavailable
		}
		if rec.ID == "" || !sameScope(rec.Scope, scope) {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, pgErr(err)
	}
	return out, found, nil
}
