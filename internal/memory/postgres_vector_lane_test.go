package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const vectorLaneSpace = "fake:embed:v1:1024d"

// vectorLaneMemory is an approved active memory at angle a from the query direction.
func vectorLaneMemory(id string, scope Scope, a float64) Record {
	now := time.Now().UTC().Truncate(time.Millisecond)
	r := Record{ID: id, Scope: scope, Kind: "fact", Status: statusActive, Revision: 1, ApprovedBy: "r", Text: "fact " + id, CreatedAt: now, UpdatedAt: now}
	r.Embedding = &Embedding{Space: vectorLaneSpace, Dimension: VectorDimension, Vector: graphVector(a), ContentHash: ContentHash(recordContent(r))}
	return r
}

// vectorLaneIDs runs the vector lane alone with the index from minScope on (negative: exact only).
func vectorLaneIDs(t *testing.T, p *Postgres, ctx context.Context, scope Scope, minScope int) []string {
	t.Helper()
	view := *p
	view.vectorIndexMinScope = minScope
	lanes, err := view.Search(ctx, scope, "vector lane", graphVector(0), vectorLaneSpace, 10, "vector")
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(lanes[2]))
	for _, h := range lanes[2] {
		out = append(out, h.ID)
	}
	return out
}

// A large scope's vector lane reads the HNSW index and still returns what the exact scan returns,
// under forced RLS and user-scope isolation: another person's identical vector, a nearer memory that
// is not approved and one that has expired never come back, and that person sees none of it.
func TestPostgresVectorLaneIndexMatchesExactWithinUserScope(t *testing.T) {
	e := newUserScopeEnv(t)
	for i := 0; i < 200; i++ {
		for _, s := range []Scope{e.aliceS, e.bobS} {
			if err := e.admin.Insert(testCtx, colMemories, vectorLaneMemory(fmt.Sprintf("%s-%03d", s.UserID, i), s, 0.3+float64(i)/400)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Bob's perfect match and two of Alice's own that the filters must drop, all nearer than her best.
	planted := []Record{vectorLaneMemory("bob-perfect", e.bobS, 0), vectorLaneMemory("alice-unapproved", e.aliceS, 0.01), vectorLaneMemory("alice-expired", e.aliceS, 0.02)}
	planted[1].ApprovedBy = ""
	past := time.Now().UTC().Add(-time.Hour)
	planted[2].ExpiresAt = &past
	for _, r := range planted {
		if err := e.admin.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.admin.pool.Exec(testCtx, "ANALYZE memory_records"); err != nil {
		t.Fatal(err)
	}
	e.app.SetVectorMaxDistance(DefaultVectorMaxDistance)
	alice := ContextWithPostgresToken(testCtx, e.alice)
	exact := vectorLaneIDs(t, e.app, alice, e.aliceS, -1)
	indexed := vectorLaneIDs(t, e.app, alice, e.aliceS, 64)
	if len(exact) == 0 || !slices.Equal(indexed, exact) {
		t.Fatalf("index lane %v, exact lane %v", indexed, exact)
	}
	for _, id := range indexed {
		if !strings.HasPrefix(id, "team:alice-") {
			t.Fatalf("vector lane returned %s to alice", id)
		}
	}
	if exact[0] != "team:alice-000" {
		t.Fatalf("nearest visible memory %v", exact)
	}
	if got := vectorLaneIDs(t, e.app, ContextWithPostgresToken(testCtx, e.bob), e.aliceS, 64); len(got) != 0 {
		t.Fatalf("bob's vector lane over alice's scope returned %v", got)
	}
	if plan := vectorLanePlan(t, e.app, alice, e.aliceS); !strings.Contains(plan, "memory_records_memory_graph_vector") {
		t.Fatalf("large scope did not use the vector index:\n%s", plan)
	}
}

// vectorLanePlan explains the index statement the lane runs, under its settings and the caller's RLS.
func vectorLanePlan(t *testing.T, p *Postgres, ctx context.Context, scope Scope) string {
	t.Helper()
	criteria, err := normalizeSearchCriteria(SearchCriteria{})
	if err != nil {
		t.Fatal(err)
	}
	where, params, vectorParam := pgVectorLaneWhere(criteria, colMemories, time.Now().UTC(), vectorSQL(graphVector(0)), vectorLaneSpace)
	sql := pgVectorIndexSQL(where, vectorParam, len(params)+6, pgVectorCut(DefaultVectorMaxDistance, false, false))
	args := append([]any{colMemories, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID}, params...)
	args = append(args, 60, 30)
	plan := ""
	err = p.withVectorIndexScan(ctx, 100, func(q pgQuery) error {
		rows, e := q.Query(ctx, "EXPLAIN "+sql, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if e = rows.Scan(&line); e != nil {
				return e
			}
			plan += line + "\n"
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// When the index cannot fill the candidate window (most of a large scope is filtered out) the
// lane reads the scope exactly, so a narrow filter never loses a visible match. Inside a caller's
// transaction the index settings end with the lane.
func TestPostgresVectorLaneFallsBackAndScopesSettings(t *testing.T) {
	p := isolatedPostgres(t)
	for i := 0; i < 120; i++ {
		r := vectorLaneMemory(fmt.Sprintf("m-%03d", i), scopeA, float64(i)/200)
		if i%20 != 0 {
			r.Status = "archived"
		}
		if err := p.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.pool.Exec(testCtx, "ANALYZE memory_records"); err != nil {
		t.Fatal(err)
	}
	want := []string{"m-000", "m-020", "m-040", "m-060", "m-080", "m-100"}
	if got := vectorLaneIDs(t, p, testCtx, scopeA, 64); !slices.Equal(got, want) {
		t.Fatalf("filtered large scope: %v", got)
	}
	err := p.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		// The caller's own values (pgvector 1.0 turns iterative scans on by default, so "off" is no baseline).
		if _, err := tx.(*Postgres).q().Exec(ctx, "SELECT '[0]'::vector; SET LOCAL hnsw.iterative_scan = relaxed_order; SET LOCAL hnsw.ef_search = 41"); err != nil {
			return err
		}
		if got := vectorLaneIDs(t, tx.(*Postgres), ctx, scopeA, 64); !slices.Equal(got, want) {
			t.Fatalf("in a transaction: %v", got)
		}
		var sort, iterative, ef string
		if err := tx.(*Postgres).q().QueryRow(ctx, "SELECT current_setting('enable_sort'), current_setting('hnsw.iterative_scan'), current_setting('hnsw.ef_search')").Scan(&sort, &iterative, &ef); err != nil {
			return err
		}
		if sort != "on" || iterative != "relaxed_order" || ef != "41" {
			t.Fatalf("index settings outlived the lane: enable_sort=%s iterative_scan=%s ef_search=%s", sort, iterative, ef)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
