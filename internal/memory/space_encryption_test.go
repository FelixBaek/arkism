package memory

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// EnableSpaceEncryption on the fake transaction mirrors the store: a space holding rows of a
// sealed collection is refused.
func (x fakeTx) EnableSpaceEncryption(_ context.Context, s Scope) error {
	for _, col := range spaceEncryptedCollections {
		for _, r := range x.store[col] {
			if r.Scope.WorkspaceID == s.WorkspaceID && r.Scope.ProjectID == s.ProjectID {
				return errSpaceNotEmpty
			}
		}
	}
	return nil
}

const sealMarker = "zebra-ledger-7731"

func testSpaceKeys(t *testing.T, fill byte, previous ...[]byte) *SpaceKeys {
	t.Helper()
	k, err := NewSpaceKeys(bytes.Repeat([]byte{fill}, 32), previous...)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSpaceKeyWrapUnwrapAndRotation(t *testing.T) {
	old := testSpaceKeys(t, 1)
	keyID, wrapped, err := old.newSpaceKey()
	if err != nil || len(keyID) != 32 || wrapped == "" {
		t.Fatal(keyID, wrapped, err)
	}
	dek := old.cached(keyID)
	fresh := testSpaceKeys(t, 1)
	if got, err := fresh.unwrap(keyID, old.CurrentKEKID(), wrapped); err != nil || !bytes.Equal(got, dek) {
		t.Fatal("unwrap", err)
	}
	other := testSpaceKeys(t, 2)
	if _, err := other.unwrap(keyID, old.CurrentKEKID(), wrapped); !errors.Is(err, errSpaceKey) {
		t.Fatal("a KEK this process does not hold opened the key", err)
	}
	if _, err := other.unwrap(keyID, other.CurrentKEKID(), wrapped); !errors.Is(err, errSpaceKey) {
		t.Fatal("the wrong KEK opened the key", err)
	}
	if _, err := fresh.unwrap(strings.Repeat("0", 32), old.CurrentKEKID(), wrapped); !errors.Is(err, errSpaceKey) {
		t.Fatal("a wrapped key moved to another key id opened", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(wrapped)
	raw[len(raw)-1] ^= 1
	if _, err := fresh.unwrap(keyID, old.CurrentKEKID(), base64.StdEncoding.EncodeToString(raw)); !errors.Is(err, errSpaceKey) {
		t.Fatal("a tampered wrapped key opened", err)
	}
	// Rotation: the new KEK keeps the old one as previous and re-wraps to itself.
	rotated := testSpaceKeys(t, 3, bytes.Repeat([]byte{1}, 32))
	again, done, err := rotated.rewrap(keyID, old.CurrentKEKID(), wrapped)
	if err != nil || done || again == wrapped {
		t.Fatal("rewrap", done, err)
	}
	if got, err := testSpaceKeys(t, 3).unwrap(keyID, rotated.CurrentKEKID(), again); err != nil || !bytes.Equal(got, dek) {
		t.Fatal("rewrapped key", err)
	}
	if _, done, err := rotated.rewrap(keyID, rotated.CurrentKEKID(), again); !done || err != nil {
		t.Fatal("a current row was re-wrapped", done, err)
	}
	if _, _, err := testSpaceKeys(t, 3).rewrap(keyID, old.CurrentKEKID(), wrapped); !errors.Is(err, errSpaceKey) {
		t.Fatal("rewrap without the old KEK", err)
	}
}

func TestSpaceKEKParsingAndDerivation(t *testing.T) {
	archive := bytes.Repeat([]byte{9}, 32)
	a, err := DeriveSpaceKEK(archive)
	b, _ := DeriveSpaceKEK(archive)
	if err != nil || len(a) != 32 || !bytes.Equal(a, b) || bytes.Equal(a, archive) {
		t.Fatal("derived KEK", err)
	}
	if _, err := DeriveSpaceKEK(archive[:16]); err == nil {
		t.Fatal("short archive key derived a KEK")
	}
	raw := bytes.Repeat([]byte{7}, 32)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawURLEncoding} {
		if got, err := ParseSpaceKEK(enc.EncodeToString(raw)); err != nil || !bytes.Equal(got, raw) {
			t.Fatal("parse", err)
		}
	}
	if _, err := ParseSpaceKEK(base64.StdEncoding.EncodeToString(raw[:31])); err == nil {
		t.Fatal("short KEK accepted")
	}
	if _, err := NewSpaceKeys(raw[:31]); err == nil {
		t.Fatal("short current KEK accepted")
	}
}

// sealedFixtureRecord is a memory with every sealed field set, plus a handoff checkpoint.
func sealedFixtureRecord() Record {
	return Record{ID: "mem-sealed", Scope: scopeA, Kind: "decision", Status: statusActive, Revision: 1,
		Text: "text " + sealMarker, Summary: "summary " + sealMarker, Keywords: []string{"Kw-" + sealMarker},
		Reflection:      &Reflection{Lesson: "lesson " + sealMarker, FailureReason: "why " + sealMarker, VerificationMethod: "how " + sealMarker, Verified: true},
		MemoryContext:   &MemoryContext{Domains: []string{"work"}, Applicability: "when " + sealMarker, Uncertainty: "maybe " + sealMarker, ValidFrom: "2026-01-02", EvidenceKind: "user_statement", SemanticKind: "fact"},
		Entities:        []EntityInput{{Name: "Ent " + sealMarker}},
		EntityRelations: []EntityRelationInput{{Source: "a " + sealMarker, Relation: "uses", Target: "b"}},
		WorkCheckpoint: &WorkCheckpoint{Package: &WorkCheckpointPackage{Title: "Handoff: " + sealMarker, Goal: "summary " + sealMarker, Repository: "repo",
			Decisions: []string{"decide " + sealMarker}, NextSteps: []string{"next " + sealMarker}, Completed: []string{"done " + sealMarker}, Constraints: []string{"limit " + sealMarker},
			Handoff: &WorkCheckpointHandoff{State: HandoffStateOpen, OpenIssues: []string{"issue " + sealMarker}, ActiveFiles: []string{"a.go"}}}}}
}

func TestSealedRecordRoundTripAndStoresNoPlaintext(t *testing.T) {
	plain := sealedFixtureRecord()
	before := fmt.Sprintf("%+v %+v %+v %+v", plain, *plain.Reflection, *plain.MemoryContext, *plain.WorkCheckpoint.Package.Handoff)
	dek := bytes.Repeat([]byte{5}, 32)
	keyID := strings.Repeat("a", 32)
	sealed, err := sealRecord(plain, keyID, dek)
	if err != nil {
		t.Fatal(err)
	}
	if after := fmt.Sprintf("%+v %+v %+v %+v", plain, *plain.Reflection, *plain.MemoryContext, *plain.WorkCheckpoint.Package.Handoff); after != before {
		t.Fatal("sealing changed the caller's record")
	}
	doc, _, err := encodeRecord(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(doc)), strings.ToLower(sealMarker)) {
		t.Fatalf("stored doc holds plaintext: %s", doc)
	}
	if tokens, _ := pgSearchTokens(colMemories, sealed).(string); strings.Contains(tokens, "zebra") || strings.TrimSpace(searchTokensRecordText(sealed)) != "2026-01-02" {
		t.Fatalf("search tokens hold plaintext: %q", tokens)
	}
	if !sealed.Reflection.Verified || sealed.MemoryContext.ValidFrom != "2026-01-02" || sealed.WorkCheckpoint.Package.Repository != "repo" {
		t.Fatal("sealing dropped a field it does not seal")
	}
	stored, err := pgDecode(doc)
	if err != nil || stored.SpaceSealed == nil || stored.Text != "" {
		t.Fatal("decoded sealed row", err)
	}
	if err = openRecord(&stored, dek); err != nil {
		t.Fatal(err)
	}
	plain.KeywordsLower = []string{strings.ToLower(plain.Keywords[0])}
	if got, want := fmt.Sprintf("%+v %+v %+v %+v", stored.Text, stored.Summary, stored.KeywordsLower, stored.Entities), fmt.Sprintf("%+v %+v %+v %+v", plain.Text, plain.Summary, plain.KeywordsLower, plain.Entities); got != want {
		t.Fatalf("round trip = %s, want %s", got, want)
	}
	if *stored.Reflection != *plain.Reflection || stored.MemoryContext.Applicability != plain.MemoryContext.Applicability || stored.MemoryContext.Uncertainty != plain.MemoryContext.Uncertainty {
		t.Fatal("nested fields did not round trip")
	}
	pkg := stored.WorkCheckpoint.Package
	if pkg.Title != plain.WorkCheckpoint.Package.Title || !slices.Equal(pkg.Decisions, plain.WorkCheckpoint.Package.Decisions) || !slices.Equal(pkg.Handoff.OpenIssues, plain.WorkCheckpoint.Package.Handoff.OpenIssues) || stored.SpaceSealed != nil {
		t.Fatal("checkpoint did not round trip", pkg)
	}
}

func TestSealedRecordRefusesTamperMovesAndWrongKeys(t *testing.T) {
	dek := bytes.Repeat([]byte{5}, 32)
	sealed, err := sealRecord(sealedFixtureRecord(), strings.Repeat("a", 32), dek)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(sealed.SpaceSealed.Box)
	raw[len(raw)/2] ^= 1
	tampered := sealed
	tampered.SpaceSealed = &SpaceSealed{KeyID: sealed.SpaceSealed.KeyID, Box: base64.StdEncoding.EncodeToString(raw)}
	moved := sealed
	moved.ID = "another-memory"
	otherKey := sealed
	otherKey.SpaceSealed = &SpaceSealed{KeyID: strings.Repeat("b", 32), Box: sealed.SpaceSealed.Box}
	for name, c := range map[string]struct {
		r   Record
		dek []byte
	}{"tampered": {tampered, dek}, "moved": {moved, dek}, "key id": {otherKey, dek}, "wrong key": {sealed, bytes.Repeat([]byte{6}, 32)}} {
		r := c.r
		err := openRecord(&r, c.dek)
		if !errors.Is(err, errSpaceCiphertext) || strings.Contains(err.Error(), sealMarker) || r.Text != "" {
			t.Fatalf("%s: %v %q", name, err, r.Text)
		}
	}
	// A row sealed earlier and written again with nothing new keeps its box.
	again, err := sealRecord(sealed, sealed.SpaceSealed.KeyID, dek)
	if err != nil || again.SpaceSealed.Box != sealed.SpaceSealed.Box {
		t.Fatal("reseal of a sealed row", err)
	}
}

// A handoff packet's summary, decisions and open issues are sealed with the checkpoint.
func TestHandoffSummaryIsSealed(t *testing.T) {
	pkg, err := handoffPackage(HandoffCreateInput{Scope: scopeA, Summary: "migrate billing " + sealMarker, Decisions: []string{"keep v1 " + sealMarker}, OpenIssues: []string{"cutover " + sealMarker}}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: "handoff-0000000000001-0123456789abcdef", Scope: scopeA, Kind: "work_checkpoint", WorkCheckpoint: &WorkCheckpoint{Package: &pkg}}
	sealed, err := sealRecord(r, strings.Repeat("c", 32), bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	doc, _, _ := encodeRecord(sealed)
	if strings.Contains(string(doc), sealMarker) || !strings.Contains(string(doc), `"state":"open"`) {
		t.Fatalf("handoff doc = %s", doc)
	}
}

func TestSpaceEncryptionSettingIsHumanOnlyOneWayAndForEmptySpaces(t *testing.T) {
	f := newFixture(t)
	on, off, bad := spaceEncryptionOn, "", "maybe"
	if _, err := f.svc.PutSpaceConfig(testCtx, f.agent, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); !errors.Is(err, ErrDenied) {
		t.Fatal("an agent turned encryption on", err)
	}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &bad}, false); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad value", err)
	}
	f.source() // scope A now holds a source
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "empty space") {
		t.Fatal("a space with data was encrypted", err)
	}
	if v, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeB, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); err != nil || v.Config.Encryption != spaceEncryptionOn {
		t.Fatal("turning on for an empty space", v, err)
	}
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeB, SpaceConfigInput{ExpectedRevision: -1, Encryption: &off}, false); !errors.Is(err, ErrInvalid) {
		t.Fatal("encryption turned off", err)
	}
	name := "renamed"
	if v, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeB, SpaceConfigInput{ExpectedRevision: -1, DisplayName: &name}, true); err != nil || v.Config.Encryption != spaceEncryptionOn {
		t.Fatal("a full replace dropped encryption", v, err)
	}
	imported := defaultSpaceConfig()
	imported.Encryption = spaceEncryptionOn
	if got := f.svc.importSpaceConfig(testCtx, Decision{PrincipalID: "human-1", Role: roleHuman}, scopeC(), imported); got != "applied" {
		t.Fatal("import", got)
	}
	if v, _ := f.svc.GetSpaceConfig(testCtx, f.human, scopeC()); v.Config.Encryption != "" {
		t.Fatal("an imported bundle turned encryption on")
	}
}

func scopeC() Scope { return Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: "encrypted-import"} }

func TestEncryptedSpaceSearchesWithoutKeywordLanes(t *testing.T) {
	for _, c := range []struct {
		modes []string
		rel   bool
		want  []string
	}{{nil, false, []string{"vector"}}, {nil, true, []string{"vector", "relation"}}, {[]string{"exact", "fts", "vector"}, false, []string{"vector"}}, {[]string{"fts"}, false, []string{"vector"}}} {
		in := SearchInput{Modes: c.modes}
		if c.rel {
			in.RelatedTo = &Ref{Collection: colMemories, ID: "m"}
		}
		in.space = &SpaceConfig{Encryption: spaceEncryptionOn}
		in.applyRecallDefaults()
		encryptedSearchModes(&in)
		if !slices.Equal(in.Modes, c.want) {
			t.Fatalf("%v -> %v, want %v", c.modes, in.Modes, c.want)
		}
	}
}

func TestEncryptedSpaceTracesWithholdTheQueryAndLogNoText(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)
	f, repo := tracingFixture(t)
	on := spaceEncryptionOn
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExpectedRevision: -1, Encryption: &on}, false); err != nil {
		t.Fatal(err)
	}
	f.activeMemory("the vault code is "+sealMarker, "vault")
	if _, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "vault " + sealMarker, Limit: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeB, Query: "plain query", Limit: 5}); err != nil {
		t.Fatal(err)
	}
	traces := repo.written()
	if len(traces) != 2 {
		t.Fatalf("traces = %+v", traces)
	}
	for _, tr := range traces {
		encrypted := tr.Scope.ProjectID == scopeA.ProjectID
		if encrypted && (tr.Query != "" || !tr.QueryWithheld) || !encrypted && tr.Query != "plain query" {
			t.Fatalf("trace = %+v", tr)
		}
	}
	if strings.Contains(logs.String(), sealMarker) {
		t.Fatalf("logs hold plaintext: %s", logs.String())
	}
}
