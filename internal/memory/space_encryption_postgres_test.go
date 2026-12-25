package memory

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
			if fts != "" && fts != "'null':1" || tokens != "" {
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
	if _, err := blind.Get(testCtx, colMemories, scopeA, mem.ID); !errors.Is(err, ErrUnavailable) {
		t.Fatal("a store without keys read the memory", err)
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

// Row security hides the keys from the role the server runs as. A rotation on that role must not look
// done: the owner drops the old key next, and the content of every encrypted space goes with it.
func TestPostgresSpaceKeysRewrapWithTheShippedRoles(t *testing.T) {
	admin, owner, app := shippedRolesPostgres(t)
	admin.SetSpaceKeys(testSpaceKeys(t, 1))
	if err := admin.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		return tx.(*Postgres).EnableSpaceEncryption(ctx, scopeA)
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*Postgres{owner, app} {
		p.SetSpaceKeys(testSpaceKeys(t, 3, bytes.Repeat([]byte{1}, 32)))
	}
	report, err := app.RewrapSpaceKeys(testCtx)
	var problem *StoreProblem
	if !errors.Is(err, ErrDenied) || !errors.As(err, &problem) || !strings.Contains(problem.Problem, "arkism_init") {
		t.Fatal("the server's role rotated nothing and did not say so", report, err)
	}
	if report, err = owner.RewrapSpaceKeys(testCtx); err != nil || report.Rewrapped != 1 || report.Failed != 0 {
		t.Fatal("the schema owner's rotation", report, err)
	}
}

// storedMarkerRows counts rows of a scope whose stored document still holds marker in plaintext.
func storedMarkerRows(t *testing.T, p *Postgres, s Scope, marker string) int {
	t.Helper()
	var n int
	if err := p.q().QueryRow(testCtx, `SELECT count(*) FROM memory_records WHERE workspace_id=$1 AND project_id=$2 AND (doc::text ILIKE '%'||$3||'%' OR convert_from(payload,'UTF8') ILIKE '%'||$3||'%')`,
		s.WorkspaceID, s.ProjectID, marker).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPostgresKeylessStoreRefusesEncryptedSpaceWrites(t *testing.T) {
	_, p := encryptedPostgresFixture(t)
	blind := &Postgres{pool: p.pool, spaceGuard: &spaceWriteGuard{}}
	row := func(id string, s Scope) Record {
		return Record{ID: id, Scope: s, Kind: "fact", Status: statusActive, Text: "keyless " + sealMarker}
	}
	err := blind.Insert(testCtx, colMemories, row("keyless-direct", scopeA))
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errSpaceKEKMissing) || !strings.Contains(err.Error(), "MEMORY_KEK") {
		t.Fatal("a store without a KEK wrote into an encrypted space", err)
	}
	err = blind.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		return tx.Insert(ctx, "sources", row("keyless-source", scopeA))
	})
	if !errors.Is(err, errSpaceKEKMissing) {
		t.Fatal("a keyless transaction wrote a source into an encrypted space", err)
	}
	if n := storedMarkerRows(t, p, scopeA, sealMarker); n != 0 {
		t.Fatal("plaintext rows in the encrypted space", n)
	}
	if !blind.spaceGuard.readable.Load() {
		t.Fatal("the namespace_keys probe was not cached")
	}
	// A plain space is written as before, in plaintext, by the same keyless store.
	if err = blind.Insert(testCtx, colMemories, row("keyless-plain", scopeB)); err != nil {
		t.Fatal("a plain space refused a keyless write", err)
	}
	if n := storedMarkerRows(t, p, scopeB, sealMarker); n != 1 {
		t.Fatal("the plain space row is not stored as written", n)
	}
	if on, err := p.SpaceEncrypted(testCtx, scopeB); err != nil || on {
		t.Fatal("the plain space gained a key", on, err)
	}
}

// Turning encryption on while a write is open makes one of the two give way: the
// serializable transactions conflict, so the row is either refused or the space stays plain.
func TestPostgresEncryptionTurnedOnMidWriteLeavesNoPlaintext(t *testing.T) {
	p := isolatedPostgres(t)
	p.SetSpaceKeys(testSpaceKeys(t, 1))
	f := newFixture(t)
	f.svc.Repo = p
	blind := &Postgres{pool: p.pool, spaceGuard: &spaceWriteGuard{}}
	inserted, release := make(chan struct{}), make(chan struct{})
	var first sync.Once
	written := make(chan error, 1)
	go func() {
		written <- blind.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
			err := tx.Insert(ctx, colMemories, Record{ID: "mid-write", Scope: scopeA, Kind: "fact", Status: statusActive, Text: "mid write " + sealMarker})
			first.Do(func() { close(inserted); <-release })
			return err
		})
	}()
	<-inserted
	enableCtx, cancel := context.WithTimeout(testCtx, 30*time.Second)
	on := spaceEncryptionOn
	_, enableErr := f.svc.PutSpaceConfig(enableCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false)
	cancel()
	close(release)
	writeErr := <-written
	encrypted, err := p.SpaceEncrypted(testCtx, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case encrypted && storedMarkerRows(t, p, scopeA, sealMarker) != 0:
		t.Fatal("a plaintext row committed into a space that turned encrypted", writeErr)
	case encrypted && !errors.Is(writeErr, errSpaceKEKMissing):
		t.Fatal("the keyless write was not refused after the space turned encrypted", writeErr)
	case !encrypted && (enableErr == nil || writeErr != nil):
		t.Fatal("neither side gave way", enableErr, writeErr)
	}
}
