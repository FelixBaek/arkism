package memory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// syncRepo is the fake repository with the in-memory sync store observing it.
type syncRepo struct {
	*fakeRepo
	*MemorySync
}

func newSyncFixture(t *testing.T) (*fixture, *MemorySync) {
	f := newFixture(t)
	store := &MemorySync{Source: func(scope Scope) []SyncSourceRecord {
		f.repo.mu.Lock()
		defer f.repo.mu.Unlock()
		out := []SyncSourceRecord{}
		for _, col := range []string{colMemories, colSkills} {
			for _, r := range f.repo.store[col] {
				if r.Scope == scope {
					out = append(out, SyncSourceRecord{Collection: col, Record: r})
				}
			}
		}
		return out
	}}
	f.svc.Repo = syncRepo{f.repo, store}
	return f, store
}

func pullAll(t *testing.T, f *fixture, token, cursor string, limit int) ([]SyncPullOutput, string) {
	t.Helper()
	var pages []SyncPullOutput
	for range 20 {
		out, err := f.svc.PullSync(testCtx, token, SyncPullInput{Scope: scopeA, Cursor: cursor, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, out)
		cursor = out.NextCursor
		if !out.More {
			return pages, cursor
		}
	}
	t.Fatal("pull never finished")
	return nil, ""
}

func memoryIDs(pages []SyncPullOutput) []string {
	ids := []string{}
	for _, p := range pages {
		for _, m := range p.Memories {
			ids = append(ids, m.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestSyncPullPagesActiveMemoriesAndTombstones(t *testing.T) {
	f, _ := newSyncFixture(t)
	a, b, c := f.activeMemory("alpha deploy rule"), f.activeMemory("beta deploy rule"), f.activeMemory("gamma deploy rule")
	pages, cursor := pullAll(t, f, f.agent, "", 2)
	if len(pages) != 2 || !pages[0].More || len(pages[0].Memories) != 2 || len(pages[1].Memories) != 1 {
		t.Fatalf("pages = %+v", pages)
	}
	want := []string{a.ID, b.ID, c.ID}
	slices.Sort(want)
	if got := memoryIDs(pages); !slices.Equal(got, want) || !pages[1].Cacheable || pages[0].Authority != AuthorityDataOnly {
		t.Fatalf("memories = %v, want %v", got, want)
	}
	for _, m := range pages[0].Memories {
		if m.Embedding != nil || m.ContentHash == "" || m.Text == "" {
			t.Fatalf("memory item = %+v", m)
		}
	}
	// Nothing changed: the cursor answers an empty page and stays usable.
	if again, next := pullAll(t, f, f.agent, cursor, 2); len(memoryIDs(again)) != 0 || len(again[0].Tombstones) != 0 || next == "" {
		t.Fatalf("unchanged pull = %+v", again)
	}
	// A deleted memory comes back as a tombstone, an untouched one does not come back at all.
	if err := f.svc.Delete(testCtx, f.human, colMemories, b.ID, ChangeInput{Scope: scopeA, ExpectedRevision: b.Revision}); err != nil {
		t.Fatal(err)
	}
	after, _ := pullAll(t, f, f.agent, cursor, 2)
	var tombstones []SyncTombstone
	for _, p := range after {
		tombstones = append(tombstones, p.Tombstones...)
	}
	if len(memoryIDs(after)) != 0 || len(tombstones) != 1 || tombstones[0] != (SyncTombstone{Collection: colMemories, ID: b.ID}) {
		t.Fatalf("after delete = %+v", after)
	}
}

func TestSyncPullSkipsNonActiveAndRefusesBadInput(t *testing.T) {
	f, _ := newSyncFixture(t)
	_ = f.activeMemory("kept memory")
	src := f.source()
	_ = f.create(f.human, "memory_candidates", candidateInput(CreateInput{Scope: scopeA, Text: "pending candidate", Sources: refs(src)}))
	pages, _ := pullAll(t, f, f.agent, "", 50)
	if len(memoryIDs(pages)) != 1 {
		t.Fatalf("candidates must never sync: %+v", pages)
	}
	for _, in := range []SyncPullInput{{Scope: scopeA, Cursor: "x.1"}, {Scope: scopeA, Limit: syncPullMaxLimit + 1}, {Scope: Scope{}}, {Scope: scopeA, Cursor: "1.2.3"}} {
		if _, err := f.svc.PullSync(testCtx, f.agent, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	plain := newFixture(t) // a repository without the sync store
	if _, err := plain.svc.PullSync(testCtx, plain.agent, SyncPullInput{Scope: scopeA}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestSyncPullWithholdsANonCacheableSpace(t *testing.T) {
	f, _ := newSyncFixture(t)
	_ = f.activeMemory("encrypted space body")
	f.svc.SyncCacheable = func(context.Context, Scope) (bool, error) { return false, nil }
	out, err := f.svc.PullSync(testCtx, f.agent, SyncPullInput{Scope: scopeA})
	if err != nil || out.Cacheable || len(out.Memories) != 0 || len(out.Tombstones) != 0 || out.NextCursor == "" {
		t.Fatalf("out = %+v %v", out, err)
	}
}

func TestSyncPullCarriesTheApprovedSkillAsResolved(t *testing.T) {
	f, _ := newSyncFixture(t)
	_, publish := capabilitySkill(t, f, "sync-skill")
	version := publish("---\nname: sync-skill\n---\nbody v2")
	pages, cursor := pullAll(t, f, f.human, "", 50)
	var skills []ResolvedSkill
	for _, p := range pages {
		skills = append(skills, p.Skills...)
	}
	if len(skills) != 1 || skills[0].SkillID != "sync-skill" || skills[0].VersionID != version.Record.ID || skills[0].Instructions == "" || skills[0].ContentHash == "" {
		t.Fatalf("skills = %+v", skills)
	}
	// Deprecating the skill turns it into a tombstone on the next pull.
	parent := f.get(f.human, colSkills, scopeA, "sync-skill")
	if _, err := f.svc.SetSkillAvailability(testCtx, f.human, "sync-skill", SkillAvailabilityInput{Scope: scopeA, ExpectedRevision: parent.Revision, Status: skillStatusDeprecated}); err != nil {
		t.Fatal(err)
	}
	after, _ := pullAll(t, f, f.human, cursor, 50)
	if len(after[0].Skills) != 0 || len(after[0].Tombstones) != 1 || after[0].Tombstones[0].ID != "sync-skill" {
		t.Fatalf("after retire = %+v", after)
	}
}

func pushOne(t *testing.T, f *fixture, token string, m SyncMutation) SyncMutationResult {
	t.Helper()
	out, err := f.svc.PushSync(testCtx, token, SyncPushInput{Scope: scopeA, OriginNode: "laptop-1", Mutations: []SyncMutation{m}})
	if err != nil || len(out.Results) != 1 {
		t.Fatalf("push = %+v %v", out, err)
	}
	return out.Results[0]
}

func rawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSyncPushRememberIsIdempotentPerMutationID(t *testing.T) {
	f, store := newSyncFixture(t)
	m := SyncMutation{MutationID: "m-1", Kind: SyncKindRemember, Payload: rawJSON(t, captureInput(scopeA, "offline-evt-1", explicit("릴리스 노트는 한국어로 쓴다")))}
	first := pushOne(t, f, f.agent, m)
	if first.Status != SyncApplied || len(first.Result) == 0 {
		t.Fatalf("first = %+v", first)
	}
	again := pushOne(t, f, f.agent, m)
	if again.Status != SyncDuplicate || again.OriginalStatus != SyncApplied || string(again.Result) != string(first.Result) {
		t.Fatalf("again = %+v", again)
	}
	// The same id with another payload is refused; another principal has its own ledger.
	other := m
	other.Payload = rawJSON(t, captureInput(scopeA, "offline-evt-2", explicit("다른 내용")))
	if r := pushOne(t, f, f.agent, other); r.Status != SyncRejected || r.Reason != "mutation_id_reused" {
		t.Fatalf("reused = %+v", r)
	}
	if r := pushOne(t, f, f.human, m); r.Status == SyncDuplicate {
		t.Fatalf("another principal saw this ledger: %+v", r)
	}
	if n := len(store.SyncLedger(scopeA)); n != 2 {
		t.Fatalf("ledger rows = %d", n)
	}
	// Capture kept the candidate pending: a push never approves anything.
	if n := len(activeMemories(f, scopeA)); n != 0 {
		t.Fatalf("active memories after push = %d", n)
	}
}

// A client that gave up waiting queues the request it had already sent. The server may have done it all the same: the
// push of the same event makes no second candidate and no second revision.
func TestSyncPushOfARequestTheServerAlreadyDidChangesNothing(t *testing.T) {
	f, _ := newSyncFixture(t)
	in := captureInput(scopeA, "gave-up", explicit("릴리스 노트는 한국어로 쓴다"))
	f.capture(f.agent, in)
	if r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-gave-up", Kind: SyncKindRemember, Payload: rawJSON(t, in)}); r.Status != SyncApplied {
		t.Fatalf("%+v", r)
	}
	if n := len(f.repo.rows("memory_candidates")); n != 1 {
		t.Fatalf("%d candidates, want 1", n)
	}
	work := WorkCheckpointSaveInput{Scope: scopeA, ID: "gave-up", EventID: "evt-gave-up", Package: workCheckpointPackage()}
	saved, err := f.svc.SaveWorkCheckpoint(testCtx, f.agent, work)
	if err != nil {
		t.Fatal(err)
	}
	if r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-work", Kind: SyncKindSaveWork, Payload: rawJSON(t, work)}); r.Status != SyncApplied {
		t.Fatalf("%+v", r)
	}
	if now, err := f.svc.GetWorkCheckpoint(testCtx, f.agent, WorkCheckpointGetInput{Scope: scopeA, ID: work.ID}); err != nil || now.Revision != saved.Revision {
		t.Fatalf("revision %d after the push, want %d (%v)", now.Revision, saved.Revision, err)
	}
}

// What the server could not store for lack of a dependency is sent again, not refused for good.
func TestSyncPushOfARememberTheServerCouldNotStoreIsRetryable(t *testing.T) {
	f, store := newSyncFixture(t)
	failing := &captureFailureRepo{Repository: f.repo, pointerError: ErrUnavailable}
	f.svc.Repo = struct {
		*captureFailureRepo
		*MemorySync
	}{failing, store}
	m := SyncMutation{MutationID: "m-busy", Kind: SyncKindRemember, Payload: rawJSON(t, captureInput(scopeA, "busy", explicit("바쁜 서버에도 남아야 한다")))}
	if r := pushOne(t, f, f.agent, m); r.Status != SyncRejected || !r.Retryable {
		t.Fatalf("%+v", r)
	}
	failing.pointerError = nil
	if r := pushOne(t, f, f.agent, m); r.Status != SyncApplied || len(f.repo.rows("memory_candidates")) != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestSyncPushRejectsSecretsAndBadMutations(t *testing.T) {
	f, store := newSyncFixture(t)
	secret := SyncMutation{MutationID: "m-secret", Kind: SyncKindRemember,
		Payload: rawJSON(t, captureInput(scopeA, "offline-evt-s", explicit("API key는 sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA 이다")))}
	if r := pushOne(t, f, f.agent, secret); r.Status != SyncRejected || r.Reason != "secret_detected" || r.Retryable {
		t.Fatalf("secret = %+v", r)
	}
	bad := []SyncMutation{
		{MutationID: "m-kind", Kind: "delete_memory", Payload: json.RawMessage(`{}`)},
		{MutationID: "", Kind: SyncKindRemember, Payload: json.RawMessage(`{}`)},
		{MutationID: "m-unknown-field", Kind: SyncKindRemember, Payload: json.RawMessage(`{"scope":{"workspace_id":"ws-a","project_id":"proj-a"},"approve":true}`)},
		{MutationID: "m-other-space", Kind: SyncKindRemember, Payload: rawJSON(t, captureInput(scopeB, "offline-evt-b", explicit("다른 공간")))},
	}
	for _, m := range bad {
		if r := pushOne(t, f, f.agent, m); r.Status != SyncRejected || r.Retryable {
			t.Fatalf("%s = %+v", m.MutationID, r)
		}
	}
	for _, in := range []SyncPushInput{{Scope: scopeA, OriginNode: "", Mutations: bad[:1]}, {Scope: scopeA, OriginNode: "n", Mutations: nil},
		{Scope: scopeA, OriginNode: "n", Mutations: make([]SyncMutation, syncPushMaxMutations+1)}} {
		if _, err := f.svc.PushSync(testCtx, f.agent, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", in.OriginNode, err)
		}
	}
	for _, e := range store.SyncLedger(scopeA) {
		if e.OriginNode != "laptop-1" || e.Status != SyncRejected {
			t.Fatalf("ledger = %+v", e)
		}
	}
}

func TestSyncPushSaveWorkLastWriterWinsAndKeepsTheServerCopy(t *testing.T) {
	f, store := newSyncFixture(t)
	pkg := workCheckpointPackage()
	if _, err := workCheckpointSave(f, f.agent, "task.sync", "evt-1", 0, pkg); err != nil {
		t.Fatal(err)
	}
	// Online, another agent moves the checkpoint to revision 2.
	online := pkg
	online.Goal = "온라인에서 바뀐 목표"
	if _, err := workCheckpointSave(f, f.human, "task.sync", "evt-2", 1, online); err != nil {
		t.Fatal(err)
	}
	// The offline client had read revision 1.
	offline := pkg
	offline.Goal = "오프라인에서 쓴 목표"
	base := int64(1)
	in := WorkCheckpointSaveInput{Scope: scopeA, ID: "task.sync", EventID: "evt-offline", ExpectedRevision: 1, Package: offline}
	r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-work", Kind: SyncKindSaveWork, BaseRevision: &base, Payload: rawJSON(t, in)})
	if r.Status != SyncConflictRecorded || len(r.Conflict) == 0 {
		t.Fatalf("push = %+v", r)
	}
	var conflict syncWorkConflict
	if err := json.Unmarshal(r.Conflict, &conflict); err != nil || conflict.BaseRevision != 1 || conflict.ServerRevision != 2 || conflict.ServerCopyID == "" {
		t.Fatalf("conflict = %+v %v", conflict, err)
	}
	current, err := f.svc.GetWorkCheckpoint(testCtx, f.human, WorkCheckpointGetInput{Scope: scopeA, ID: "task.sync"})
	if err != nil || current.Package.Goal != offline.Goal || current.Revision != 3 {
		t.Fatalf("current = %+v %v", current, err)
	}
	copied, err := f.svc.GetWorkCheckpoint(testCtx, f.human, WorkCheckpointGetInput{Scope: scopeA, ID: conflict.ServerCopyID})
	if err != nil || copied.Package.Goal != online.Goal {
		t.Fatalf("server copy = %+v %v", copied, err)
	}
	ledger := store.SyncLedger(scopeA)
	if len(ledger) != 1 || ledger[0].Status != SyncConflictRecorded || ledger[0].Kind != SyncKindSaveWork {
		t.Fatalf("ledger = %+v", ledger)
	}
	// A resend answers the recorded conflict without saving again.
	if again := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-work", Kind: SyncKindSaveWork, BaseRevision: &base, Payload: rawJSON(t, in)}); again.Status != SyncDuplicate || again.OriginalStatus != SyncConflictRecorded {
		t.Fatalf("again = %+v", again)
	}
	// A base revision that disagrees with the payload is refused.
	wrong := int64(7)
	if r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-work-2", Kind: SyncKindSaveWork, BaseRevision: &wrong, Payload: rawJSON(t, in)}); r.Status != SyncRejected {
		t.Fatalf("wrong base = %+v", r)
	}
}

func TestSyncPushSaveWorkWithoutConflictIsApplied(t *testing.T) {
	f, _ := newSyncFixture(t)
	in := WorkCheckpointSaveInput{Scope: scopeA, ID: "task.fresh", EventID: "evt-fresh", Package: workCheckpointPackage()}
	if r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-fresh", Kind: SyncKindSaveWork, Payload: rawJSON(t, in)}); r.Status != SyncApplied || len(r.Conflict) != 0 {
		t.Fatalf("push = %+v", r)
	}
}

func TestSyncPushRecordMemoryUsageNeedsAReadableMemory(t *testing.T) {
	f, _ := newSyncFixture(t)
	m := f.activeMemory("memory used offline")
	ok := syncMemoryUsagePayload{Scope: scopeA, MemoryID: m.ID, EventID: "use-1"}
	r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-use", Kind: SyncKindRecordMemoryUsage, Payload: rawJSON(t, ok)})
	var result syncMemoryUsageResult
	if r.Status != SyncApplied || json.Unmarshal(r.Result, &result) != nil || result.LinkedSessions != 0 {
		t.Fatalf("use = %+v", r)
	}
	missing := syncMemoryUsagePayload{Scope: scopeA, MemoryID: "no-such-memory", EventID: "use-2"}
	if r := pushOne(t, f, f.agent, SyncMutation{MutationID: "m-use-2", Kind: SyncKindRecordMemoryUsage, Payload: rawJSON(t, missing)}); r.Status != SyncRejected || r.Reason != "not_found" {
		t.Fatalf("missing = %+v", r)
	}
}

func TestSyncCursorRoundTrip(t *testing.T) {
	for _, s := range []string{"", "0", "12.5", "18446744073709551615.9223372036854775807"} {
		c, err := ParseSyncCursor(s)
		if err != nil {
			t.Fatal(s, err)
		}
		if s != "" && s != "0" && c.String() != s {
			t.Fatal(s, c)
		}
	}
	for _, s := range []string{"-1.2", "1", "a.b", "1.2.3", "1.9223372036854775808"} {
		if _, err := ParseSyncCursor(s); err == nil {
			t.Fatal("accepted", s)
		}
	}
	if !(SyncCursor{1, 9}).less(SyncCursor{2, 0}) || (SyncCursor{2, 0}).less(SyncCursor{1, 9}) {
		t.Fatal("cursor order")
	}
}
