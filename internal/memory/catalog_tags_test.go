package memory

import (
	"errors"
	"testing"
)

func TestMemoryCatalogExactTags(t *testing.T) {
	f := newFixture(t)
	for i, tags := range [][]string{{"lab", "Shift A", "repo:west"}, {"Shift A", "lab", "repo:west"}, {"lab", "shift a"}, {"Shift A"}, {"Shift A", "lab", "repo:east"}} {
		r := f.activeMemory("roster")
		r.Tags = tags
		if e := f.repo.Replace(testCtx, colMemories, r, r.Revision); e != nil {
			t.Fatal(e)
		}
		if i == 4 {
			f.svc.Auth = &memoryListAuth{Authorizer: f.auth, deny: map[string]bool{r.ID: true}}
		}
	}
	in := CatalogQueryInput{Scope: scopeA, Query: "ROSTER", TagsAll: []string{"lab", "Shift A"}, Repository: "west", Limit: 1}
	first, e := f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || first.Total != 2 || len(first.Items) != 1 || first.Facets.Repositories["west"] != 2 || len(first.Facets.Repositories) != 1 || first.NextCursor == "" {
		t.Fatal(first, e)
	}
	in.Cursor = first.NextCursor
	in.TagsAll = []string{"Shift A", "lab"}
	next, e := f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || next.Total != 2 || len(next.Items) != 1 || next.Items[0].ID == first.Items[0].ID || next.NextCursor != "" {
		t.Fatal(next, e)
	}
	in.TagsAll = []string{"shift a", "missing"}
	if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, false); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	in.Cursor = ""
	empty, e := f.svc.QueryMemoryCatalog(testCtx, f.human, in, false)
	if e != nil || empty.Total != 0 || len(empty.Facets.Kinds) != 0 {
		t.Fatal(empty, e)
	}
	for _, bad := range [][]string{{}, {"capture"}, {"session:hidden"}, {"repeated", "repeated"}} {
		in.TagsAll = bad
		if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, false); !errors.Is(e, ErrInvalid) {
			t.Fatal(bad, e)
		}
	}
	in.TagsAll = []string{"lab"}
	if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, true); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	in.State = "idle"
	if _, e = f.svc.QueryMemoryCatalog(testCtx, f.human, in, false); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
}
