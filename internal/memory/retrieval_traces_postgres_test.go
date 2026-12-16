package memory

import (
	"testing"
	"time"
)

// Writing and reading traces through the table, its keyset and its retention.
func TestPostgresRetrievalTracesWriteReadAndExpire(t *testing.T) {
	p := isolatedPostgres(t)
	f := newFixture(t)
	f.svc.Repo = p
	mem := f.activeMemory("deploys go out on tuesdays after the review", "deploy")
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "deploy", Limit: 5})
	if err != nil || len(out.Items) == 0 {
		t.Fatal(out, err)
	}
	retrievalTraceWrites.Wait()
	got, err := p.ListRetrievalTraces(testCtx, scopeA, RetrievalTraceRecall, nil, 10)
	if err != nil || len(got) != 1 || got[0].Query != "deploy" || got[0].Actor != "human-1" || len(got[0].Results) == 0 || got[0].Results[0].ID != mem.ID {
		t.Fatalf("recall trace = %+v %v", got, err)
	}
	old := time.Now().UTC().AddDate(0, 0, -40).Truncate(time.Microsecond)
	for i, kind := range []string{RetrievalTraceSkillRoute, RetrievalTraceRecall} {
		tr := RetrievalTrace{ID: ID(), Scope: scopeA, Kind: kind, Query: "old", Results: []RetrievalTraceResult{{ID: "s", Score: 0.5}}, EstimatedTokens: 7, LatencyMS: 3, Actor: "a", CreatedAt: old.Add(time.Duration(i) * time.Second)}
		if err := p.InsertRetrievalTrace(testCtx, tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.InsertRetrievalTrace(testCtx, RetrievalTrace{ID: ID(), Scope: scopeA, Kind: "other", CreatedAt: old}); err == nil {
		t.Fatal("the table took an unknown kind")
	}
	first, err := p.ListRetrievalTraces(testCtx, scopeA, "", nil, 2)
	if err != nil || len(first) != 2 || first[0].ID != got[0].ID || first[1].Kind != RetrievalTraceRecall || first[1].EstimatedTokens != 7 || !first[1].CreatedAt.Equal(old.Add(time.Second)) {
		t.Fatalf("first page = %+v %v", first, err)
	}
	rest, err := p.ListRetrievalTraces(testCtx, scopeA, "", &retrievalTraceCursor{CreatedAt: first[1].CreatedAt, ID: first[1].ID}, 2)
	if err != nil || len(rest) != 1 || rest[0].Kind != RetrievalTraceSkillRoute || rest[0].Results[0].Score != 0.5 {
		t.Fatalf("next page = %+v %v", rest, err)
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -30)
	if n, err := p.ExpireRetrievalTraces(testCtx, cutoff, false); err != nil || n != 2 {
		t.Fatal("preview", n, err)
	}
	if n, err := p.ExpireRetrievalTraces(testCtx, cutoff, true); err != nil || n != 2 {
		t.Fatal("execute", n, err)
	}
	if left, err := p.ListRetrievalTraces(testCtx, scopeA, "", nil, 10); err != nil || len(left) != 1 || left[0].ID != got[0].ID {
		t.Fatalf("after retention = %+v %v", left, err)
	}
	if _, err := p.ExpireRetrievalTraces(ContextWithPostgresToken(testCtx, "token"), cutoff, true); err == nil {
		t.Fatal("a token-bound store expired traces")
	}
}
