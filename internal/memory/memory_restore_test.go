package memory

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRestoreMemoryBringsBackADeletedMemory(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("restorable note")
	gone, err := f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"})
	if err != nil || gone.Removal == nil {
		t.Fatal(gone, err)
	}
	page, err := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: "removed"}, false)
	if err != nil || page.Total != 1 || page.Items[0].ID != m.ID {
		t.Fatal("removed list", page.Total, err)
	}
	in := MemoryRestoreInput{Scope: scopeA, ExpectedRevision: gone.Revision}
	if _, err = f.svc.RestoreMemory(testCtx, f.agent, m.ID, in); !errors.Is(err, ErrDenied) {
		t.Fatal("agent restored", err)
	}
	if _, err = f.svc.RestoreMemory(testCtx, f.human, m.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: m.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision", err)
	}
	back, err := f.svc.RestoreMemory(testCtx, f.human, m.ID, in)
	if err != nil || !live(back) || back.Removal != nil || back.ApprovedBy != m.ApprovedBy || back.Revision != gone.Revision+1 {
		t.Fatal("restore", back, err)
	}
	if _, err = f.svc.RestoreMemory(testCtx, f.human, m.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: back.Revision}); !errors.Is(err, ErrInvalid) {
		t.Fatal("restored an active memory", err)
	}
	audited := false
	for _, row := range f.repo.rows("audit_events") {
		if row.Kind == "transition:memories:restored" && row.Target != nil && row.Target.ID == m.ID {
			audited = true
		}
	}
	if !audited {
		t.Fatal("restore not audited")
	}
	if _, err = f.svc.RestoreMemory(testCtx, f.human, "missing", MemoryRestoreInput{Scope: scopeA, ExpectedRevision: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing memory", err)
	}
}

// 지운 기억 and 보관된 기억 show what left last on top, however old the memory is.
func TestRemovedMemoriesListLastDeletedFirst(t *testing.T) {
	f := newFixture(t)
	saved := []Record{}
	for _, text := range []string{"first saved", "second saved", "third saved"} {
		saved = append(saved, f.activeMemory(text))
		time.Sleep(2 * time.Millisecond)
	}
	want := []string{}
	for _, m := range []Record{saved[2], saved[0], saved[1]} { // deleted in this order
		if _, err := f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
		want = append([]string{m.ID}, want...)
	}
	page, err := f.svc.QueryMemoryCatalog(testCtx, f.human, CatalogQueryInput{Scope: scopeA, State: "removed"}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, m := range page.Items {
		got = append(got, m.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
