package memory

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func pgDecision(t *testing.T, p *Postgres, scope Scope, kind, code string, at time.Time) {
	t.Helper()
	if err := p.Insert(context.Background(), "audit_events", Record{ID: ID(), Scope: scope, Kind: decisionKindPrefix + kind, Status: "active", Revision: 1,
		CreatedAt: at, UpdatedAt: at, Audit: &AuditMetadata{Decision: "allow", ReasonCode: code, Reason: "words that expire"}}); err != nil {
		t.Fatal(err)
	}
}

// The counts are the point of #466: retention deletes the rows and their words, never the counts.
func TestPostgresDecisionCountsSurviveAuditRetention(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	scope := Scope{WorkspaceID: "w", ProjectID: "p"}
	old, now := time.Now().UTC().AddDate(0, 0, -40), time.Now().UTC()
	pgDecision(t, p, scope, "merge_dismiss", "same_meaning", old)
	pgDecision(t, p, scope, "merge_dismiss", "same_meaning", old)
	pgDecision(t, p, scope, "skill_trashed", "", now)
	if err := p.Insert(ctx, "audit_events", Record{ID: ID(), Scope: scope, Kind: "allow:read", Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if n, err := p.ExpireAuditEvents(ctx, now.AddDate(0, 0, -30), true); err != nil || n != 2 {
		t.Fatal("retention", n, err)
	}
	for _, r := range pgCollection(t, p, "audit_events") {
		if r.Kind == decisionKindPrefix+"merge_dismiss" {
			t.Fatal("retention kept an old decision row")
		}
	}
	counts, err := p.DecisionDailyCounts(ctx, scope, now.AddDate(0, 0, -60))
	if err != nil {
		t.Fatal(err)
	}
	want := []DecisionCount{
		{Day: time.Date(old.Year(), old.Month(), old.Day(), 0, 0, 0, 0, time.UTC), Kind: decisionKindPrefix + "merge_dismiss", ReasonCode: "same_meaning", Count: 2},
		{Day: time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), Kind: decisionKindPrefix + "skill_trashed", Count: 1},
	}
	if len(counts) != len(want) {
		t.Fatalf("counts = %+v", counts)
	}
	for i := range want {
		if !counts[i].Day.Equal(want[i].Day) || counts[i].Kind != want[i].Kind || counts[i].ReasonCode != want[i].ReasonCode || counts[i].Count != want[i].Count {
			t.Fatalf("count %d = %+v, want %+v", i, counts[i], want[i])
		}
	}
	// The summary a person reads goes through the service on the same counts.
	f := newFixture(t)
	f.svc.Repo = p
	sum, err := f.svc.DecisionSummary(ctx, f.human, scope, "day", 60)
	if err != nil || len(sum.Rows) != 2 || sum.Rows[0].Kind != "merge_dismiss" || sum.Rows[0].Count != 2 {
		t.Fatalf("summary = %+v %v", sum, err)
	}
}

// Decision counts are read under the caller's scopes, written only by the trigger, even for the app role.
func TestPostgresDecisionCountsFollowRLS(t *testing.T) {
	admin := isolatedPostgres(t)
	ctx := context.Background()
	mine, other := Scope{WorkspaceID: "org-a", ProjectID: "project-a"}, Scope{WorkspaceID: "org-b", ProjectID: "project-b"}
	token := testPrincipalToken("decision-reader")
	if err := admin.ProvisionPrincipal(ctx, PrincipalGrant{PrincipalID: "human-a", Role: roleHuman, Token: token, OrganizationID: mine.WorkspaceID, ProjectID: mine.ProjectID, Actions: []string{"db:read", "db:write"}}); err != nil {
		t.Fatal(err)
	}
	app := restrictedPostgres(t, admin)
	role := ""
	if err := app.pool.QueryRow(ctx, "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(ctx, "GRANT SELECT ON decision_daily_counts TO "+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	pgDecision(t, admin, other, "wiki_reject", "", time.Now().UTC())
	bound := ContextWithPostgresToken(ctx, token)
	// The app role writes its own decision row; the trigger counts it although the role cannot write counts.
	if err := app.Transaction(bound, func(ctx context.Context, tx Tx) error {
		return recordDecision(ctx, tx, mine, "human-a", "wiki_approve", "page-1", "", "")
	}); err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().AddDate(0, 0, -1)
	if got, err := app.DecisionDailyCounts(bound, mine, from); err != nil || len(got) != 1 || got[0].Kind != decisionKindPrefix+"wiki_approve" {
		t.Fatalf("own scope: %+v %v", got, err)
	}
	if got, err := app.DecisionDailyCounts(bound, other, from); err != nil || len(got) != 0 {
		t.Fatalf("another scope's counts leaked: %+v %v", got, err)
	}
	if _, err := app.pool.Exec(bound, "INSERT INTO decision_daily_counts VALUES('org-a','project-a',current_date,'decision:x','',5)"); err == nil {
		t.Fatal("the app role wrote a count directly")
	}
}

// Migration 0005 lands on a database at release 4 and counts from then on.
func TestSchemaMigrationDecisionDailyCountsFromRelease4(t *testing.T) {
	p := isolatedPostgresSchema(t, false)
	ctx := context.Background()
	historicalSchema(t, p, 4)
	var exists bool
	if err := p.pool.QueryRow(ctx, "SELECT to_regclass('arkism.decision_daily_counts') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatal("release 4 already had the table", exists, err)
	}
	if err := p.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if schemaCount(t, p) != len(schemaMigrations()) {
		t.Fatal("migrations from 5 on not recorded")
	}
	scope := Scope{WorkspaceID: "w", ProjectID: "p"}
	pgDecision(t, p, scope, "candidate_expired", "automatic", time.Now().UTC())
	got, err := p.DecisionDailyCounts(ctx, scope, time.Now().UTC().AddDate(0, 0, -1))
	if err != nil || len(got) != 1 || got[0].ReasonCode != "automatic" || got[0].Count != 1 {
		t.Fatalf("counts after migration: %+v %v", got, err)
	}
	if err := p.Insert(ctx, "audit_events", Record{ID: ID(), Scope: scope, Kind: "allow:read", Status: "active", Revision: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if again, _ := p.DecisionDailyCounts(ctx, scope, time.Now().UTC().AddDate(0, 0, -1)); len(again) != 1 || again[0].Count != 1 {
		t.Fatal("a non-decision audit row was counted", again)
	}
}

// The summary says from which day the counts are complete: the day the counting migration was applied, or the
// space's first count when that is later. What was counted first does not matter.
func TestPostgresDecisionsDetailedSince(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	scope := Scope{WorkspaceID: "w", ProjectID: "p"}
	now := time.Now().UTC()
	want := func(name string, days int) {
		t.Helper()
		since, err := p.DecisionsDetailedSince(ctx, scope)
		if day := now.AddDate(0, 0, -days).Format(time.DateOnly); err != nil || since.Format(time.DateOnly) != day {
			t.Fatalf("%s: %s %v, want %s", name, since.Format(time.DateOnly), err, day)
		}
	}
	want("new install, nothing counted", 0)
	pgDecision(t, p, scope, "candidate_approve", "", now)
	want("new install, one plain approval", 0)
	schemaExec(t, p, "UPDATE arkism.schema_migrations SET applied_at=applied_at-interval '5 days' WHERE name=$1", decisionCountingMigration)
	want("a space that began today on a server updated 5 days ago", 0)
	pgDecision(t, p, scope, "candidate_approve", "", now.AddDate(0, 0, -3))
	want("a space that began 3 days ago", 3)
	pgDecision(t, p, Scope{WorkspaceID: "w", ProjectID: "other"}, "memory_deleted", "", now.AddDate(0, 0, -20))
	want("another space's count", 3)
	pgDecision(t, p, scope, "candidate_expired", "automatic", now.AddDate(0, 0, -30)) // an older server's
	want("a space older than the update", 5)
}

// A server that already counted in the old way: its counts stay, and the new way starts today.
func TestSchemaMigrationDecisionCountingOnAnUpdatedServer(t *testing.T) {
	p := isolatedPostgresSchema(t, false)
	ctx := context.Background()
	before := slices.IndexFunc(schemaMigrations(), func(m schemaMigration) bool { return m.name == decisionCountingMigration })
	historicalSchema(t, p, before)
	scope := Scope{WorkspaceID: "w", ProjectID: "p"}
	old, now := time.Now().UTC().AddDate(0, 0, -30), time.Now().UTC()
	pgDecision(t, p, scope, "memory_edited", "text", old)
	if err := p.Init(ctx); err != nil {
		t.Fatal(err)
	}
	since, err := p.DecisionsDetailedSince(ctx, scope)
	if err != nil || since.Format(time.DateOnly) != now.Format(time.DateOnly) {
		t.Fatal("detailed since", since, err)
	}
	got, err := p.DecisionDailyCounts(ctx, scope, old)
	if err != nil || len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("the old counts changed: %+v %v", got, err)
	}
	if err = p.Init(ctx); err != nil { // a restart applies nothing again
		t.Fatal(err)
	}
	if again, err := p.DecisionsDetailedSince(ctx, scope); err != nil || !again.Equal(since) {
		t.Fatal("the day moved", again, err)
	}
}

// One audit row can stand for many decisions; a number that is none counts as one.
func TestPostgresDecisionRowCarriesItsNumber(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	scope := Scope{WorkspaceID: "w", ProjectID: "p"}
	total := func() int64 {
		t.Helper()
		counts, err := p.DecisionDailyCounts(ctx, scope, time.Now().UTC().AddDate(0, 0, -1))
		if err != nil || len(counts) > 1 {
			t.Fatalf("%+v %v", counts, err)
		}
		if len(counts) == 0 {
			return 0
		}
		return counts[0].Count
	}
	sum := int64(0)
	for _, n := range []int64{1, 0, 7, 200000} {
		if err := p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return recordDecisions(ctx, tx, scope, "human-1", "memory_deleted", "p", "cleared", "", n)
		}); err != nil {
			t.Fatal(err)
		}
		if sum += n; total() != sum {
			t.Fatalf("after %d: %d, want %d", n, total(), sum)
		}
	}
	for _, bad := range []string{`-3`, `0`, `"many"`, `1.5`, `99999999999999999999`, `null`} {
		schemaExec(t, p, `INSERT INTO arkism.memory_records(collection,id,workspace_id,project_id,revision,status,kind,updated_at,payload,doc)
 SELECT collection,gen_random_uuid()::text,workspace_id,project_id,revision,status,kind,updated_at,payload,jsonb_set(doc,'{audit,count}',$1::jsonb)
 FROM arkism.memory_records WHERE collection='audit_events' AND doc->'audit'->>'count'='7'`, bad)
		if sum++; total() != sum {
			t.Fatalf("a row with count %s: %d, want %d", bad, total(), sum)
		}
	}
}

// The migration only replaces a function: it takes no lock on a table and moves no stored row, however large it is.
func TestSchemaMigrationDecisionCountingTouchesNoTable(t *testing.T) {
	p := isolatedPostgres(t)
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, schemaDecisionCountingSQL); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_locks l JOIN pg_class c ON c.oid=l.relation
WHERE l.pid=pg_backend_pid() AND c.relnamespace='arkism'::regnamespace`)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(locked) != 0 {
		t.Fatal("the migration touched", locked, err)
	}
}
