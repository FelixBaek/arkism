package memory

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

// pgStripSavedFrom makes a row look as if it was written before saved-from labels: no saved_from in
// doc or payload, and set rewrites the named doc fields the same way in both.
func pgStripSavedFrom(t *testing.T, p *Postgres, col, id string, set map[string]string) {
	t.Helper()
	patch := "'{}'::jsonb"
	args := []any{col, id}
	for k, v := range set {
		args = append(args, k, v)
		patch = "jsonb_set(" + patch + ",ARRAY[$" + strconv.Itoa(len(args)-1) + "::text],to_jsonb($" + strconv.Itoa(len(args)) + "::text))"
	}
	_, err := p.pool.Exec(testCtx, `UPDATE arkism.memory_records SET doc=(doc - 'saved_from') || `+patch+`,
 payload=convert_to(((convert_from(payload,'UTF8')::jsonb - 'saved_from') || `+patch+`)::text,'UTF8') WHERE collection=$1 AND id=$2`, args...)
	if err != nil {
		t.Fatal(err)
	}
}

func pgRecord(t *testing.T, p *Postgres, col, id string) Record {
	t.Helper()
	for _, r := range pgCollection(t, p, col) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("%s/%s missing", col, id)
	return Record{}
}

// Labels are stored in Postgres, carried through approval, and the saved_from filter narrows recall
// and the memory list in SQL without reaching another scope.
func TestPostgresSavedFromStoredAndFiltered(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	codex := f.captureAndReview(f.human, savedFromCapture(scopeA, "pg-sf-codex", "codex", "memory-mcp-v1", "pc", "Run the dashboard tests with pnpm."))[0]
	claude := f.captureAndReview(f.human, savedFromCapture(scopeA, "pg-sf-claude", "claude-code", "claude-code-hook-v1", "", "Run the dashboard lint with bun."))[0]
	other := f.captureAndReview(f.human, savedFromCapture(scopeB, "pg-sf-other", "claude_code", "claude-code-hook-v1", "", "Run the dashboard build with bun in project b."))[0]
	if codex.MemoryID == "" || claude.MemoryID == "" || other.MemoryID == "" {
		t.Fatal(codex, claude, other)
	}
	m := pgRecord(t, p, colMemories, codex.MemoryID)
	if !slices.Equal(m.SavedFrom, []SavedFrom{{Agent: "codex", Channel: savedFromMCP, Host: "pc"}}) {
		t.Fatalf("stored %+v", m.SavedFrom)
	}
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "dashboard", Limit: 10, MaxChars: 4000,
		SearchCriteria: SearchCriteria{Filters: &SearchFilters{SavedFrom: []string{"claude_code"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].ID != claude.MemoryID || !slices.Equal(out.Items[0].SavedFrom, []SavedFrom{{Agent: "claude_code", Channel: savedFromHook}}) {
		t.Fatalf("filtered search %+v", out.Items)
	}
	where, args := pgCriteria(SearchCriteria{Filters: &SearchFilters{SavedFrom: []string{"codex"}}}, 6)
	var n int
	if err = p.pool.QueryRow(testCtx, `SELECT count(*) FROM arkism.memory_records WHERE collection='memories' AND `+where+` AND $1::text<>'' AND $2::text<>'' AND $3::text<>'' AND $4::text<>'' AND $5::text<>''`,
		append([]any{"a", "b", "c", "d", "e"}, args...)...).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sql filter: %d %v", n, err)
	}
	page, err := f.svc.ListMemories(testCtx, f.human, MemoryListInput{Scope: scopeA, SavedFrom: "Claude-Code"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != claude.MemoryID {
		t.Fatalf("filtered list %+v %v", page.Items, err)
	}
	if page, err = f.svc.ListMemories(testCtx, f.human, MemoryListInput{Scope: scopeA, SavedFrom: "hermes"}); err != nil || len(page.Items) != 0 {
		t.Fatalf("unmatched list %+v %v", page.Items, err)
	}
}

// The Init backfill labels earlier rows from what they hold, names an API key's app from the key,
// leaves an unknowable row empty, and reads each row once.
func TestPostgresSavedFromBackfill(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	hook := f.captureAndReview(f.human, savedFromCapture(scopeA, "bf-hook", "claude_code", "claude-code-hook-v1", "pc", "Keep migrations forward only."))[0]
	hook2 := f.captureAndReview(f.human, savedFromCapture(scopeA, "bf-hook-2", "claude_code", "claude-code-hook-v2", "pc", "Squash fixup commits."))[0]
	mcp := f.captureAndReview(f.human, savedFromCapture(scopeA, "bf-mcp", "antigravity", "memory-mcp-v1", "", "Name branches after the task."))[0]
	key := f.capture(f.agent, savedFromCapture(scopeA, "bf-key", "codex", "memory-mcp-v1", "", "Ship on Thursdays."))[0]
	unknown := f.captureAndReview(f.human, savedFromCapture(scopeA, "bf-unknown", "codex", "capture-v1", "", "Prefer short commit titles."))[0]
	keyID := "0123456789abcdef0123456789abcdef"
	if _, err := p.pool.Exec(testCtx, `INSERT INTO arkism.api_keys(id,name,hint,workspace_id,project_id,access,created_by,expires_at)
 VALUES($1,'Pickle','ark_abcdef',$2,$3,'write','management:owner',now()+interval '1 hour')`, keyID, scopeA.WorkspaceID, scopeA.ProjectID); err != nil {
		t.Fatal(err)
	}
	pgStripSavedFrom(t, p, colMemories, hook.MemoryID, nil)
	pgStripSavedFrom(t, p, colMemories, hook2.MemoryID, map[string]string{"source_event_id": "gone"}) // the pipeline names the agent
	pgStripSavedFrom(t, p, colMemories, mcp.MemoryID, nil)
	pgStripSavedFrom(t, p, "memory_candidates", key.CandidateID, map[string]string{"created_by": "app:" + keyID})
	pgStripSavedFrom(t, p, colMemories, unknown.MemoryID, map[string]string{"source_event_id": "gone"})
	// Rows already labelled (the candidates behind the memories) are left alone.
	before := pgRecord(t, p, "memory_candidates", pgRecord(t, p, colMemories, hook.MemoryID).Proposal.ID)

	filled, more, err := p.BackfillSavedFrom(testCtx, time.Minute)
	if err != nil || more || filled != 5 {
		t.Fatalf("backfill %d %v %v", filled, more, err)
	}
	for id, want := range map[string][]SavedFrom{
		hook.MemoryID:    {{Agent: "claude_code", Channel: savedFromHook}},
		hook2.MemoryID:   {{Agent: "claude_code", Channel: savedFromHook}},
		mcp.MemoryID:     {{Agent: "gemini", Channel: savedFromMCP}},
		unknown.MemoryID: nil,
	} {
		r := pgRecord(t, p, colMemories, id)
		if !slices.Equal(r.SavedFrom, want) {
			t.Fatalf("%s: %+v", id, r.SavedFrom)
		}
	}
	c := pgRecord(t, p, "memory_candidates", key.CandidateID)
	if !slices.Equal(c.SavedFrom, []SavedFrom{{Channel: savedFromAPIKey, App: "Pickle"}}) {
		t.Fatalf("key candidate %+v", c.SavedFrom)
	}
	if after := pgRecord(t, p, "memory_candidates", before.ID); structuredText(after) != structuredText(before) {
		t.Fatal("a labelled row was rewritten")
	}
	var docOK bool
	if err = p.pool.QueryRow(testCtx, `SELECT doc->'saved_from'='[]'::jsonb AND NOT (convert_from(payload,'UTF8')::jsonb ? 'saved_from') FROM arkism.memory_records WHERE collection='memories' AND id=$1`, unknown.MemoryID).Scan(&docOK); err != nil || !docOK {
		t.Fatalf("unknown row not marked read in doc only (its record stays as it was): %v", err)
	}
	if filled, more, err = p.BackfillSavedFrom(testCtx, time.Minute); err != nil || more || filled != 0 {
		t.Fatalf("second backfill %d %v %v", filled, more, err)
	}
}
