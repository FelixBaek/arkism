package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// keywordLaneMemory is an approved active memory whose text holds the given words.
func keywordLaneMemory(id string, scope Scope, words string, age time.Duration) Record {
	at := time.Now().UTC().Truncate(time.Millisecond).Add(-age)
	return Record{ID: id, Scope: scope, Kind: "fact", Status: statusActive, Revision: 1, ApprovedBy: "r", Text: id + " notes " + words, CreatedAt: at, UpdatedAt: at}
}

// keywordLaneQuery is the keyword lane's query in these tests: four concepts, so a row needs two.
const keywordLaneQuery = "alpha bravo charlie delta"

// keywordLaneIDs runs the keyword lane's candidate read alone.
func keywordLaneIDs(t *testing.T, p *Postgres, ctx context.Context, scope Scope, limit int) []string {
	t.Helper()
	rows, err := p.pgLaneRows(ctx, colMemories, scope, SearchCriteria{}, time.Now().UTC(), searchQueryTerms(keywordLaneQuery), "fts", "", "", limit)
	if err != nil {
		t.Fatal(err)
	}
	return recordIDs(rows)
}

// keywordLaneReference is the lane as one statement that filters every row of the scope before it
// ranks them, the form the lane had before it matched first: the rows and order it must keep.
func keywordLaneReference(t *testing.T, p *Postgres, ctx context.Context, scope Scope, limit int) []string {
	t.Helper()
	now := time.Now().UTC()
	concepts := searchQueryConcepts(searchQueryTerms(keywordLaneQuery))
	q := strings.Join(concepts, " | ")
	where, params := pgSearchWhere(SearchCriteria{}, colMemories, now, pgSearchMatch, []any{q, q, q, concepts, concepts, concepts})
	_, state := pgSearchState(SearchCriteria{}, now, 6)
	term := 6 + len(state)
	order := strings.NewReplacer(" AS rank_terms", " DESC", " AS rank_cover", " DESC").Replace(pgSearchRanks(term, term+3)) + ",updated_at DESC,id ASC"
	rows, err := p.selectRecords(ctx, colMemories, scope, where, params, order, max(limit*3, limit))
	if err != nil {
		t.Fatal(err)
	}
	return recordIDs(rows)
}

// The keyword lane matches and ranks before it applies the lifecycle filters, and still returns
// exactly the rows the filter-first statement returns, in its order, under forced RLS and
// user-scope isolation: another person's better match, and Alice's own best matches that are
// unapproved, expired, archived or quarantined, never come back; Bob gets nothing from her scope.
func TestPostgresKeywordLaneMatchesFilterFirstWithinUserScope(t *testing.T) {
	e := newUserScopeEnv(t)
	words := []string{"alpha bravo", "alpha bravo charlie", "bravo delta", "charlie delta alpha", "alpha"}
	for i := 0; i < 60; i++ {
		for _, s := range []Scope{e.aliceS, e.bobS} {
			r := keywordLaneMemory(fmt.Sprintf("%s-%03d", strings.TrimPrefix(s.UserID, "team:"), i), s, words[i%len(words)], time.Duration(i)*time.Minute)
			if err := e.admin.Insert(testCtx, colMemories, r); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Every planted row holds all four terms, so each outranks every visible memory.
	all := "alpha bravo charlie delta"
	planted := []Record{keywordLaneMemory("bob-best", e.bobS, all, 0), keywordLaneMemory("alice-unapproved", e.aliceS, all, 0), keywordLaneMemory("alice-expired", e.aliceS, all, 0), keywordLaneMemory("alice-archived", e.aliceS, all, 0), keywordLaneMemory("alice-quarantined", e.aliceS, all, 0)}
	planted[1].ApprovedBy = ""
	past := time.Now().UTC().Add(-time.Hour)
	planted[2].ExpiresAt = &past
	planted[3].Status = "archived"
	planted[4].PrivacyQuarantined = true
	for _, r := range planted {
		if err := e.admin.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	alice := ContextWithPostgresToken(testCtx, e.alice)
	for _, limit := range []int{2, 10} {
		got, want := keywordLaneIDs(t, e.app, alice, e.aliceS, limit), keywordLaneReference(t, e.app, alice, e.aliceS, limit)
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Fatalf("limit %d: keyword lane %v, filter-first %v", limit, got, want)
		}
		for _, id := range got {
			if !strings.HasPrefix(id, "alice-0") {
				t.Fatalf("keyword lane returned %s to alice", id)
			}
		}
	}
	if got := keywordLaneIDs(t, e.app, ContextWithPostgresToken(testCtx, e.bob), e.aliceS, 10); len(got) != 0 {
		t.Fatalf("bob's keyword lane over alice's scope returned %v", got)
	}
}

// When the filters drop more than the ranked window (here the 150 best matches are archived),
// the lane reads every match, so a visible lower-ranked memory is never lost; rows the backfill
// has not tokenized yet still match through the legacy expression.
func TestPostgresKeywordLaneReadsPastAFilteredWindow(t *testing.T) {
	p := isolatedPostgres(t)
	for i := 0; i < 150; i++ {
		r := keywordLaneMemory(fmt.Sprintf("archived-%03d", i), scopeA, "alpha bravo charlie delta", time.Duration(i)*time.Second)
		r.Status = "archived"
		if err := p.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		if err := p.Insert(testCtx, colMemories, keywordLaneMemory(fmt.Sprintf("visible-%d", i), scopeA, "alpha bravo", time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.pool.Exec(testCtx, `UPDATE memory_records SET search_tokens=NULL WHERE collection='memories' AND id IN ('visible-1','visible-4')`); err != nil {
		t.Fatal(err)
	}
	want := []string{"visible-0", "visible-1", "visible-2", "visible-3", "visible-4", "visible-5"}
	for _, limit := range []int{1, 10} {
		got, ref := keywordLaneIDs(t, p, testCtx, scopeA, limit), keywordLaneReference(t, p, testCtx, scopeA, limit)
		if !slices.Equal(got, ref) || !slices.Equal(got, want[:min(len(want), limit*3)]) {
			t.Fatalf("limit %d: keyword lane %v, filter-first %v", limit, got, ref)
		}
	}
	err := p.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		if got := keywordLaneIDs(t, tx.(*Postgres), ctx, scopeA, 10); !slices.Equal(got, want) {
			t.Fatalf("in a transaction: %v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
