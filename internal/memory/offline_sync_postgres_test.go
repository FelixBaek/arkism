package memory

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func pgPullAll(t *testing.T, f *fixture, cursor string, limit int) ([]Record, []SyncTombstone, string) {
	t.Helper()
	var memories []Record
	var tombstones []SyncTombstone
	for range 50 {
		out, err := f.svc.PullSync(testCtx, f.agent, SyncPullInput{Scope: scopeA, Cursor: cursor, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		memories, tombstones, cursor = append(memories, out.Memories...), append(tombstones, out.Tombstones...), out.NextCursor
		if !out.More {
			return memories, tombstones, cursor
		}
	}
	t.Fatal("pull never finished")
	return nil, nil, ""
}

// eventuallySync retries a pull check: the horizon is the oldest running write transaction of the
// whole Postgres server, and other test packages share it, so a pull may wait for theirs to end.
func eventuallySync(t *testing.T, ok func() bool) bool {
	t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

// Real numbering trigger, keyset paging, delete tombstones and the ledger.
func TestPostgresSyncPullPagingAndTombstones(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	var ids []string
	for _, text := range []string{"alpha sync memory", "beta sync memory", "gamma sync memory"} {
		ids = append(ids, f.activeMemory(text).ID)
	}
	slices.Sort(ids)
	var got []string
	var tombstones []SyncTombstone
	cursor := ""
	if !eventuallySync(t, func() bool {
		var memories []Record
		memories, tombstones, cursor = pgPullAll(t, f, "", 1)
		got = got[:0]
		for _, m := range memories {
			got = append(got, m.ID)
		}
		slices.Sort(got)
		return slices.Equal(got, ids)
	}) || len(tombstones) != 0 {
		t.Fatalf("pulled %v tombstones %v, want %v", got, tombstones, ids)
	}
	if again, gone, next := pgPullAll(t, f, cursor, 10); len(again) != 0 || len(gone) != 0 || next == "" {
		t.Fatalf("unchanged pull = %v %v %q", again, gone, next)
	}
	// A hard delete (privacy erasure, space erase) leaves only the identity.
	if _, err := p.q().Exec(testCtx, `DELETE FROM memory_records WHERE collection='memories' AND id=$1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	var memories []Record
	if !eventuallySync(t, func() bool { memories, tombstones, _ = pgPullAll(t, f, cursor, 10); return len(tombstones) > 0 }) ||
		len(memories) != 0 || len(tombstones) != 1 || tombstones[0] != (SyncTombstone{Collection: colMemories, ID: ids[1]}) {
		t.Fatalf("after delete = %v %v", memories, tombstones)
	}
}

// A transaction that took its id first but commits later holds the horizon, so
// a cursor never moves past a change that could still appear below it.
func TestPostgresSyncHorizonWaitsForOlderTransactions(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	_, _, cursor := pgPullAll(t, f, "", 10)
	open, err := p.pool.Begin(testCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Rollback(context.Background()) }()
	if _, err = open.Exec(testCtx, `SELECT pg_current_xact_id()`); err != nil {
		t.Fatal(err)
	}
	later := f.activeMemory("committed after an older open transaction")
	memories, _, held := pgPullAll(t, f, cursor, 10)
	if len(memories) != 0 {
		t.Fatalf("pulled past an open older transaction: %v", memories)
	}
	cursor = held
	if err = open.Commit(testCtx); err != nil {
		t.Fatal(err)
	}
	if !eventuallySync(t, func() bool { memories, _, _ = pgPullAll(t, f, cursor, 10); return len(memories) > 0 }) || len(memories) != 1 || memories[0].ID != later.ID {
		t.Fatalf("after commit = %v", memories)
	}
}

// Rows written before the migration are numbered by the start-up backfill.
func TestPostgresSyncBackfillNumbersOldRows(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	m := f.activeMemory("written before migration 0017")
	tx, err := p.pool.Begin(testCtx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`ALTER TABLE memory_records DISABLE TRIGGER memory_records_sync_mark`,
		`UPDATE memory_records SET change_seq=NULL, change_xid=NULL WHERE collection IN ('memories','skills')`,
		`ALTER TABLE memory_records ENABLE TRIGGER memory_records_sync_mark`} {
		if _, err = tx.Exec(testCtx, sql); err != nil {
			_ = tx.Rollback(testCtx)
			t.Fatal(err)
		}
	}
	if err = tx.Commit(testCtx); err != nil {
		t.Fatal(err)
	}
	if memories, _, _ := pgPullAll(t, f, "", 10); len(memories) != 0 {
		t.Fatal("unnumbered rows pulled", memories)
	}
	filled, pending, err := p.BackfillSyncChanges(testCtx, 30*time.Second)
	if err != nil || pending || filled == 0 {
		t.Fatalf("backfill = %d %v %v", filled, pending, err)
	}
	var memories []Record
	if !eventuallySync(t, func() bool { memories, _, _ = pgPullAll(t, f, "", 10); return len(memories) > 0 }) || len(memories) != 1 || memories[0].ID != m.ID {
		t.Fatalf("after backfill = %v", memories)
	}
}

// Push applies through the service, marks the writing node and keeps the ledger.
func TestPostgresSyncPushLedgerAndOriginNode(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	pkg := workCheckpointPackage()
	if _, err := workCheckpointSave(f, f.agent, "task.pg-sync", "evt-1", 0, pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := workCheckpointSave(f, f.human, "task.pg-sync", "evt-2", 1, pkg); err != nil {
		t.Fatal(err)
	}
	pkg.Goal = "offline goal"
	raw, _ := json.Marshal(WorkCheckpointSaveInput{Scope: scopeA, ID: "task.pg-sync", EventID: "evt-offline", ExpectedRevision: 1, Package: pkg})
	in := SyncPushInput{Scope: scopeA, OriginNode: "laptop-pg", Mutations: []SyncMutation{{MutationID: "pg-m1", Kind: SyncKindSaveWork, Payload: raw}}}
	out, err := f.svc.PushSync(testCtx, f.agent, in)
	if err != nil || out.Results[0].Status != SyncConflictRecorded {
		t.Fatalf("push = %+v %v", out, err)
	}
	again, err := f.svc.PushSync(testCtx, f.agent, in)
	if err != nil || again.Results[0].Status != SyncDuplicate || again.Results[0].OriginalStatus != SyncConflictRecorded {
		t.Fatalf("again = %+v %v", again, err)
	}
	var status, node string
	if err := p.q().QueryRow(testCtx, `SELECT status,origin_node FROM sync_mutations WHERE mutation_id='pg-m1'`).Scan(&status, &node); err != nil || status != SyncConflictRecorded || node != "laptop-pg" {
		t.Fatalf("ledger = %s %s %v", status, node, err)
	}
	// A memory written inside a pushed transaction names that node.
	ctx := withSyncOriginNode(testCtx, "laptop-pg")
	m := f.activeMemory("plain online memory")
	if err := p.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colMemories, scopeA, m.ID)
		if err != nil {
			return err
		}
		cur.Revision++
		return tx.Replace(ctx, colMemories, cur, cur.Revision-1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.q().QueryRow(testCtx, `SELECT origin_node FROM memory_records WHERE collection='memories' AND id=$1`, m.ID).Scan(&node); err != nil || node != "laptop-pg" {
		t.Fatalf("origin_node = %q %v", node, err)
	}
}

// A restricted role reads changes and writes the ledger only where its token holds the space.
func TestPostgresSyncRowLevelSecurity(t *testing.T) {
	admin := isolatedPostgres(t)
	token := testPrincipalToken("sync-rls-token")
	if err := admin.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: "sync-agent", Role: roleAgent, Token: token,
		OrganizationID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID, Actions: []string{"db:read", "db:write"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(testCtx, `INSERT INTO sync_tombstones (workspace_id,project_id,collection,record_id) VALUES ($1,$2,'memories','gone-a'),($3,$4,'memories','gone-b')`,
		scopeA.WorkspaceID, scopeA.ProjectID, scopeB.WorkspaceID, scopeB.ProjectID); err != nil {
		t.Fatal(err)
	}
	app := restrictedPostgres(t, admin)
	var role string
	if err := app.pool.QueryRow(testCtx, "SELECT current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.q().Exec(testCtx, "GRANT SELECT,INSERT,UPDATE,DELETE ON sync_tombstones,sync_mutations TO "+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	ctx := boundContext(token)
	var own []SyncChange
	var err error
	if !eventuallySync(t, func() bool {
		own, _, err = app.SyncChanges(ctx, scopeA, SyncCursor{}, 10)
		return err != nil || len(own) > 0
	}) ||
		err != nil || len(own) != 1 || own[0].ID != "gone-a" || !own[0].Deleted {
		t.Fatalf("own = %+v %v", own, err)
	}
	if foreign, _, err := app.SyncChanges(ctx, scopeB, SyncCursor{}, 10); err != nil || len(foreign) != 0 {
		t.Fatalf("foreign = %+v %v", foreign, err)
	}
	entry := SyncLedgerEntry{MutationID: "rls-1", Principal: "sync-agent", OriginNode: "n", Kind: SyncKindRemember, PayloadHash: "h", Status: SyncApplied}
	if err := app.RecordSyncMutation(ctx, scopeA, entry); err != nil {
		t.Fatal(err)
	}
	if err := app.RecordSyncMutation(ctx, scopeA, entry); err != nil {
		t.Fatal("a second record must keep the first silently:", err)
	}
	if err := app.RecordSyncMutation(ctx, scopeB, entry); err == nil {
		t.Fatal("a token without the space wrote the ledger")
	}
	if got, ok, err := app.SyncMutation(ctx, scopeA, "sync-agent", "rls-1"); err != nil || !ok || got.Status != SyncApplied {
		t.Fatalf("ledger read = %+v %v %v", got, ok, err)
	}
}

// An encrypted space is never cached offline: the pull answers no records and cacheable false.
func TestPostgresSyncWithholdsAnEncryptedSpace(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	if _, err := p.q().Exec(testCtx, `INSERT INTO namespace_keys (key_id,workspace_id,project_id,wrapped_dek,kek_id) VALUES ($1,$2,$3,'wrapped',$4)`,
		strings.Repeat("ab", 16), scopeA.WorkspaceID, scopeA.ProjectID, strings.Repeat("cd", 8)); err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.PullSync(testCtx, f.agent, SyncPullInput{Scope: scopeA})
	if err != nil || out.Cacheable || len(out.Memories) != 0 || len(out.Skills) != 0 || out.NextCursor == "" {
		t.Fatalf("encrypted pull = %+v %v", out, err)
	}
	if out, err = f.svc.PullSync(testCtx, f.agent, SyncPullInput{Scope: scopeB}); err != nil || !out.Cacheable {
		t.Fatalf("plain space = %+v %v", out, err)
	}
}
