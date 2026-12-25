package memory

import (
	"errors"
	"testing"
	"time"
)

func TestMemoryExpirySetAndClear(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("expiryneedle keep", "expiryneedle")
	at := time.Now().Add(7 * 24 * time.Hour)
	in := MemoryExpiryInput{Scope: scopeA, ExpectedRevision: m.Revision, ExpiresAt: &at}
	if _, e := f.svc.SetMemoryExpiry(testCtx, f.agent, m.ID, in); !errors.Is(e, ErrDenied) {
		t.Fatal("agent set expiry", e)
	}
	past := time.Now().Add(-time.Minute)
	if _, e := f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: m.Revision, ExpiresAt: &past}); !errors.Is(e, ErrInvalid) {
		t.Fatal("past expiry accepted", e)
	}
	set, e := f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, in)
	if e != nil || set.ExpiresAt == nil || !set.ExpiresAt.Equal(at.UTC().Truncate(time.Millisecond)) || set.Revision != m.Revision+1 {
		t.Fatal("set expiry", set.ExpiresAt, e)
	}
	if _, e = f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, in); !errors.Is(e, ErrConflict) {
		t.Fatal("stale revision accepted", e)
	}
	stored := f.get(f.human, colMemories, scopeA, m.ID)
	if stored.ExpiresAt == nil || !live(stored) {
		t.Fatal("future expiry not persisted or hid the memory early")
	}
	cleared, e := f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: set.Revision})
	if e != nil || cleared.ExpiresAt != nil || cleared.Revision != set.Revision+1 {
		t.Fatal("clear expiry", e)
	}
	if f.get(f.human, colMemories, scopeA, m.ID).ExpiresAt != nil {
		t.Fatal("clear not persisted")
	}
}

func TestExpiredMemoryIsNotSearchedOrListed(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	keep := f.activeMemory("expiryneedle keep", "expiryneedle")
	gone := f.activeMemory("expiryneedle gone", "expiryneedle")
	search := SearchInput{Scope: scopeA, Query: "expiryneedle", BudgetTokens: 2000, TokenEncoding: "cl100k_base"}
	if got := f.search(f.human, search); len(got.Items) != 2 {
		t.Fatal("setup search", got.Items)
	}
	soon := time.Now().Add(150 * time.Millisecond)
	if _, e := f.svc.SetMemoryExpiry(testCtx, f.human, gone.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: gone.Revision, ExpiresAt: &soon}); e != nil {
		t.Fatal(e)
	}
	if got := f.search(f.human, search); len(got.Items) != 2 {
		t.Fatal("memory hidden before its expiry", got.Items)
	}
	time.Sleep(250 * time.Millisecond)
	got := f.search(f.human, search)
	if len(got.Items) != 1 || got.Items[0].ID != keep.ID {
		t.Fatal("expired memory still searched", got.Items)
	}
	page, e := f.svc.ListMemories(testCtx, f.human, MemoryListInput{Scope: scopeA})
	if e != nil || len(page.Items) != 1 || page.Items[0].ID != keep.ID {
		t.Fatal("expired memory still listed as active", page.Items, e)
	}
}

// An expired memory is out of use, not lost: it is listed with the archived ones from the moment its
// date passes, and a person brings it back with a restore or a later end date.
func TestExpiredMemoryIsListedAndComesBack(t *testing.T) {
	f := newFixture(t)
	f.svc.Embedder = nil
	past := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
	later := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Millisecond)
	kept := f.activeMemory("backneedle kept", "backneedle")
	lapsed := dreamPatch(t, f, colMemories, f.activeMemory("backneedle lapsed", "backneedle").ID, func(r *Record) { r.ExpiresAt = &past })
	marked := dreamPatch(t, f, colMemories, f.activeMemory("backneedle marked", "backneedle").ID, func(r *Record) { r.ExpiresAt, r.Status = &past, "expired" })
	replaced := dreamPatch(t, f, colMemories, f.activeMemory("backneedle replaced", "backneedle").ID, func(r *Record) { r.ExpiresAt, r.Status = &past, "superseded" })
	archived := func() map[string]bool {
		t.Helper()
		page, e := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: memoryArchived}, false)
		if e != nil {
			t.Fatal(e)
		}
		ids := map[string]bool{}
		for _, r := range page.Items {
			ids[r.ID] = true
		}
		return ids
	}
	if ids := archived(); len(ids) != 2 || !ids[lapsed.ID] || !ids[marked.ID] {
		t.Fatal("expired memories are in no list", ids)
	}
	if _, e := f.svc.SetMemoryExpiry(testCtx, f.human, marked.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: marked.Revision, ExpiresAt: &past}); !errors.Is(e, ErrInvalid) {
		t.Fatal("past date accepted for an expired memory", e)
	}
	if _, e := f.svc.SetMemoryExpiry(testCtx, f.human, replaced.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: replaced.Revision, ExpiresAt: &later}); !errors.Is(e, ErrConflict) {
		t.Fatal("a new date revived a replaced memory", e)
	}
	back, e := f.svc.SetMemoryExpiry(testCtx, f.human, marked.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: marked.Revision, ExpiresAt: &later})
	if e != nil || !live(back) || back.ExpiresAt == nil || !back.ExpiresAt.Equal(later) {
		t.Fatal("a later date did not bring the memory back", back.Status, back.ExpiresAt, e)
	}
	if _, e = f.svc.RestoreMemory(testCtx, f.agent, lapsed.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: lapsed.Revision}); !errors.Is(e, ErrDenied) {
		t.Fatal("agent restored", e)
	}
	restored, e := f.svc.RestoreMemory(testCtx, f.human, lapsed.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: lapsed.Revision})
	if e != nil || !live(restored) || restored.ExpiresAt != nil {
		t.Fatal("restore left the passed date", restored.Status, restored.ExpiresAt, e)
	}
	if ids := archived(); len(ids) != 0 {
		t.Fatal("a restored memory is still listed as archived", ids)
	}
	found := f.search(f.human, SearchInput{Scope: scopeA, Query: "backneedle", BudgetTokens: 2000, TokenEncoding: "cl100k_base"})
	ids := map[string]bool{}
	for _, item := range found.Items {
		ids[item.ID] = true
	}
	if len(ids) != 3 || !ids[kept.ID] || !ids[lapsed.ID] || !ids[marked.ID] {
		t.Fatal("a restored memory is not recalled", ids)
	}
}
