// These tests take one step at a time and are the slowest under the race detector; the plain test run covers them.
//go:build !race

package memory

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/codegraph"
)

// TestPostgresCodeGraphArkism uploads this repository's own graph into a fresh
// database and asks questions right away (before autovacuum has statistics).
func TestPostgresCodeGraphArkism(t *testing.T) {
	if testing.Short() || os.Getenv("POSTGRES_TEST_DSN") == "" {
		t.Skip("needs POSTGRES_TEST_DSN and the full repository")
	}
	env, admin, _ := postgresCodeGraphEnv(t)
	// Each test owns its database. Keep this first-read benchmark independent
	// of whether autoanalyze happens to run while the batches are uploading.
	if _, err := admin.q().Exec(context.Background(), "ALTER TABLE code_edges SET (autovacuum_enabled=false); ALTER TABLE code_symbols SET (autovacuum_enabled=false)"); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	res, err := codegraph.Index(context.Background(), codegraph.Options{Root: "../.."})
	if err != nil {
		t.Fatal(err)
	}
	indexed := time.Since(started)
	started = time.Now()
	upload(t, env, scopeA, "arkism", res, 0)
	uploaded := time.Since(started)
	ctx := env.ctx(env.agent)
	started = time.Now()
	out, err := env.svc.CodeImpact(ctx, env.agent, CodeGraphQuery{Scope: scopeA, Symbol: "memory.Postgres.Get", Depth: 3, Limit: 200, MaxTokens: codeTokenMax})
	asked := time.Since(started)
	if err != nil || len(out.Items) == 0 {
		t.Fatalf("impact %+v %v", out, err)
	}
	started = time.Now()
	callers, err := env.svc.CodeCallers(ctx, env.agent, CodeGraphQuery{Scope: scopeA, Symbol: "memory.Service.authorize"})
	again := time.Since(started)
	if err != nil || len(callers.Items) == 0 {
		t.Fatalf("callers %+v %v", callers, err)
	}
	t.Logf("arkism: %d files %d symbols %d edges; index %v, upload %v, first impact %v (%d items, %s), callers %v", len(res.Files), res.Stats.Symbols, res.Stats.Edges, indexed, uploaded, asked, len(out.Items), out.Reason, again)
	if asked > 5*time.Second {
		t.Fatalf("impact took %v", asked)
	}
}

func TestCatalogSessionsAllRowsGlobalOrderAndStableCursor(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	fee := 0.1
	for i := 0; i < 20005; i++ {
		r := Record{ID: fmt.Sprintf("usage-%05d", i), Scope: scopeA, Status: statusActive, Revision: 1, UsageSession: &UsageSession{Agent: "codex", SessionID: fmt.Sprint(i), Title: fmt.Sprintf("Session %d", i), StartedAt: now, EndedAt: now, Messages: i, Days: map[string]map[string]UsageTokens{"2026-01-01": {"a": {Input: int64(i), CostUSD: &fee}, "b": {Input: int64(i), CostUSD: &fee}}}}}
		if e := f.repo.Insert(testCtx, colUsageSessions, r); e != nil {
			t.Fatal(e)
		}
	}
	first, e := f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "tokens", "", 50)
	if e != nil || first["total"] != 20005 || first["items"].([]map[string]any)[0]["id"] != "usage-20004" {
		t.Fatal(first, e)
	}
	// the sums cover every session, not the 50 on the page
	if sums := first["sums"].(*UsageSessionSums); sums.Messages != 200090010 || sums.Tokens != 400180020 || sums.Today != 20005 {
		t.Fatalf("sums %+v", *sums)
	}
	cursor := first["next_cursor"].(string)
	second, e := f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "tokens", cursor, 50)
	if e != nil || len(second["items"].([]map[string]any)) != 50 {
		t.Fatal(e)
	}
	if _, e = f.svc.UsageSessionListPage(testCtx, f.human, scopeA, "all", "", "", "messages", cursor, 50); !errors.Is(e, ErrInvalid) {
		t.Fatal("session sort binding", e)
	}
}

// A search names every record of the space that the person may read, in whatever store it is, and no other. It is the
// same when the server has no time at all and hands over after every record.
func TestPostgresPersonalDataSearchReadsEveryStoreAndLevel(t *testing.T) {
	e := newInstalledScopeEnv(t)
	aliceAgent := e.aliceS
	aliceAgent.AgentID = "codex"
	elsewhere := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: "another"}
	for _, scope := range []Scope{e.project, e.aliceS, aliceAgent, e.bobS, elsewhere} {
		e.say(t, scope)
	}
	own := Scope{WorkspaceID: e.project.WorkspaceID, ProjectID: e.project.ProjectID, UserID: "team:owner"}
	for _, c := range []struct {
		name, token string
		scope       Scope
		covers      string
		want        map[string]int
	}{
		{"administrator", e.owner, own, spaceCoversEveryone, oneInEveryStore("", "team:alice", "team:alice codex", "team:bob")},
		{"member", e.alice, e.aliceS, spaceCoversOwn, oneInEveryStore("", "team:alice", "team:alice codex")},
		{"another member", e.bob, e.bobS, spaceCoversOwn, oneInEveryStore("", "team:bob")},
	} {
		got := e.personalData(t, c.token, c.scope, " hollis MARROW ")
		if !maps.Equal(got.where(), c.want) || got.Covers != c.covers || len(got.Denied) != 0 || got.Unreadable != 0 || got.Erasing != 0 {
			t.Fatalf("%s finds %v covers %s, denied %v, %d unreadable, %d erasing", c.name, got.where(), got.Covers, got.Denied, got.Unreadable, got.Erasing)
		}
		hurried, answers := PrivacySearchOutput{}, 0
		for cursor := ""; answers == 0 || cursor != ""; answers++ {
			page, err := e.svc.searchPersonalData(ContextWithPostgresToken(testCtx, c.token), c.token, PrivacySearchInput{Scope: c.scope, Query: personalName, Cursor: cursor}, time.Time{})
			if err != nil || len(page.Items) > 1 || (page.Next == "") != (page.Store == "") {
				t.Fatalf("answer %d: %d items, %v", answers, len(page.Items), err)
			}
			hurried.add(page)
			cursor = page.Next
		}
		if !maps.Equal(hurried.where(), c.want) || answers < len(c.want) {
			t.Fatalf("%s without time finds %v in %d answers", c.name, hurried.where(), answers)
		}
	}
	if got := e.personalData(t, e.owner, own, "nowhere to be found"); len(got.Items) != 0 {
		t.Fatalf("found %v", got.where())
	}
}

// oneInEveryStore expects one find of each store on each of the levels.
func oneInEveryStore(levels ...string) map[string]int {
	out := map[string]int{}
	for _, col := range privacyStores {
		for _, level := range levels {
			out[strings.Trim(col+" "+level, " ")] = 1
		}
	}
	return out
}
