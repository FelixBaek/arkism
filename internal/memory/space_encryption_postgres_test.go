package memory

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// encryptedPostgresFixture turns encryption on for scope A on a fresh database.
func encryptedPostgresFixture(t *testing.T) (*fixture, *Postgres) {
	t.Helper()
	p := isolatedPostgres(t)
	p.SetSpaceKeys(testSpaceKeys(t, 1))
	f := newFixture(t)
	f.svc.Repo = p
	on := spaceEncryptionOn
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); err != nil {
		t.Fatal(err)
	}
	return f, p
}

// requireNoStoredPlaintext reads every stored column of the space that could carry text.
func requireNoStoredPlaintext(t *testing.T, p *Postgres, marker string) {
	t.Helper()
	rows, err := p.q().Query(testCtx, `SELECT collection, id, doc::text, convert_from(payload,'UTF8'), COALESCE(search_tokens::text,''), (`+pgTextSearchExpression+`)::text, (`+pgContextSearchExpression+`)::text
FROM memory_records WHERE workspace_id=$1 AND project_id=$2`, scopeA.WorkspaceID, scopeA.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sealed := 0
	for rows.Next() {
		var col, id, doc, payload, tokens, fts, context string
		if err = rows.Scan(&col, &id, &doc, &payload, &tokens, &fts, &context); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"doc": doc, "payload": payload, "search_tokens": tokens, "fts": fts, "context": context} {
			if strings.Contains(strings.ToLower(v), strings.ToLower(marker)) {
				t.Fatalf("%s/%s %s holds plaintext: %s", col, id, name, v)
			}
		}
		if slices.Contains(spaceEncryptedCollections, col) && strings.Contains(doc, `"space_sealed"`) {
			sealed++
			if fts != "" || tokens != "" {
				t.Fatalf("%s/%s keeps keyword tokens: %q %q", col, id, fts, tokens)
			}
		}
	}
	if sealed == 0 {
		t.Fatal("no sealed row stored")
	}
}

func TestPostgresEncryptedSpaceSealsAtRestAndSearchesByVector(t *testing.T) {
	f, p := encryptedPostgresFixture(t)
	var keys int
	if err := p.q().QueryRow(testCtx, `SELECT count(*) FROM namespace_keys WHERE workspace_id=$1 AND project_id=$2 AND kek_id=$3`, scopeA.WorkspaceID, scopeA.ProjectID, p.spaceKeys.CurrentKEKID()).Scan(&keys); err != nil || keys != 1 {
		t.Fatal("namespace key", keys, err)
	}
	mem := f.activeMemory("the vault code is "+sealMarker, "vault")
	f.drainWorker()
	requireNoStoredPlaintext(t, p, sealMarker)
	if got := f.get(f.human, colMemories, scopeA, mem.ID); !strings.Contains(got.Text, sealMarker) || !slices.Contains(got.Keywords, "vault") {
		t.Fatalf("authorized read = %+v", got)
	}
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "vault code", Limit: 5})
	if err != nil || !slices.ContainsFunc(out.Items, func(h Hit) bool { return h.ID == mem.ID }) {
		t.Fatalf("vector search = %+v %v", out.Items, err)
	}
	retrievalTraceWrites.Wait()
	traces, err := p.ListRetrievalTraces(testCtx, scopeA, RetrievalTraceRecall, nil, 10)
	if err != nil || len(traces) != 1 || traces[0].Query != "" || !traces[0].QueryWithheld {
		t.Fatalf("trace = %+v %v", traces, err)
	}
	// Another process without the KEK neither reads nor writes the space.
	stranger := &Postgres{pool: p.pool, spaceKeys: testSpaceKeys(t, 2)}
	if _, err := stranger.Get(testCtx, colMemories, scopeA, mem.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatal("a wrong KEK read the memory", err)
	}
	blind := &Postgres{pool: p.pool}
	if err := blind.Insert(testCtx, colMemories, Record{ID: "plain-write", Scope: scopeA, Kind: "fact", Status: "active", Text: "x"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("a store without keys wrote into an encrypted space", err)
	}
}

func TestPostgresEncryptionRefusesUsedSpacesAndMissingKeys(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	on := spaceEncryptionOn
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); !errors.Is(err, ErrUnavailable) {
		t.Fatal("encryption turned on without a KEK", err)
	}
	p.SetSpaceKeys(testSpaceKeys(t, 1))
	f.activeMemory("a plaintext memory", "plain")
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); !errors.Is(err, ErrConflict) {
		t.Fatal("a used space was encrypted", err)
	}
	if on, err := p.SpaceEncrypted(testCtx, scopeA); err != nil || on {
		t.Fatal("a refused space has a key", on, err)
	}
}

func TestPostgresEncryptedHandoffSummary(t *testing.T) {
	f, p := encryptedPostgresFixture(t)
	in := handoffInput("evt-sealed-handoff")
	in.Summary, in.Decisions = "cut over billing "+sealMarker, []string{"keep the old api " + sealMarker}
	out, err := f.svc.CreateHandoff(testCtx, f.agent, in)
	if err != nil {
		t.Fatal(err)
	}
	requireNoStoredPlaintext(t, p, sealMarker)
	r, err := p.Get(testCtx, colWorkCheckpoints, scopeA, out.HandoffID)
	if err != nil || r.WorkCheckpoint.Package.Goal != in.Summary || !slices.Equal(r.WorkCheckpoint.Package.Decisions, in.Decisions) {
		t.Fatalf("handoff read = %+v %v", r.WorkCheckpoint, err)
	}
}

func TestPostgresSpaceKeysRewrapAndEraseWithSpace(t *testing.T) {
	f, p := encryptedPostgresFixture(t)
	mem := f.activeMemory("rotate me "+sealMarker, "rotate")
	rotated := &Postgres{pool: p.pool, spaceKeys: testSpaceKeys(t, 3, bytes.Repeat([]byte{1}, 32))}
	report, err := rotated.RewrapSpaceKeys(testCtx)
	if err != nil || report.Rewrapped != 1 || report.Failed != 0 || report.KEKID != rotated.spaceKeys.CurrentKEKID() {
		t.Fatal("rewrap", report, err)
	}
	if again, err := rotated.RewrapSpaceKeys(testCtx); err != nil || again.Current != 1 || again.Rewrapped != 0 {
		t.Fatal("second rewrap", again, err)
	}
	onlyNew := &Postgres{pool: p.pool, spaceKeys: testSpaceKeys(t, 3)}
	if got, err := onlyNew.Get(testCtx, colMemories, scopeA, mem.ID); err != nil || !strings.Contains(got.Text, sealMarker) {
		t.Fatal("read after rewrap", err)
	}
	err = p.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		_, err := tx.(*Postgres).EraseSpace(ctx, scopeA, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if on, err := p.SpaceEncrypted(testCtx, scopeA); err != nil || on {
		t.Fatal("erase kept the space key", on, err)
	}
}
