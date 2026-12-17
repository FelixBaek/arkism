package memory

import (
	"fmt"
	"testing"
	"time"
)

func expandCount(t *testing.T, f *fixture, start string, depth int) KnowledgeGraphResult {
	t.Helper()
	out, err := f.svc.ExpandKnowledgeGraph(testCtx, f.agent, KnowledgeGraphInput{Scope: scopeA, Start: GraphEntity{"task", start}, MaxDepth: depth, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestKnowledgeGraphWalkHopsDefaultTwoMaxThree(t *testing.T) {
	f := newFixture(t)
	repo := &graphTestRepo{Repository: f.repo}
	f.svc.Repo = repo
	r := graphMemory(t, f, repo, "chain")
	for _, pair := range [][2]string{{"a", "b"}, {"b", "c"}, {"c", "d"}, {"d", "e"}} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, graphClaim(r, pair[0], pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	if got := expandCount(t, f, "a", 0); len(got.Items) != 2 || got.Truncated {
		t.Fatal("default depth is two hops", got)
	}
	if got := expandCount(t, f, "a", 3); len(got.Items) != 3 || got.Items[2].Target.ID != "d" {
		t.Fatal("three hops", got)
	}
	if _, err := f.svc.ExpandKnowledgeGraph(testCtx, f.agent, KnowledgeGraphInput{Scope: scopeA, Start: GraphEntity{"task", "a"}, MaxDepth: 4}); err == nil {
		t.Fatal("four hops accepted")
	}
}

func TestKnowledgeGraphWalkCyclesEndAndEachEdgeOnce(t *testing.T) {
	f := newFixture(t)
	repo := &graphTestRepo{Repository: f.repo}
	f.svc.Repo = repo
	r := graphMemory(t, f, repo, "loop")
	// a <-> b and a diamond a->c->d, a->b->d: every edge once, no endless walk.
	for _, pair := range [][2]string{{"a", "b"}, {"b", "a"}, {"a", "c"}, {"c", "d"}, {"b", "d"}, {"d", "a"}} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, graphClaim(r, pair[0], pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	got := expandCount(t, f, "a", 3)
	seen := map[string]bool{}
	for _, e := range got.Items {
		key := e.Source.ID + e.Target.ID
		if seen[key] {
			t.Fatal("edge returned twice", key)
		}
		seen[key] = true
	}
	if len(got.Items) != 6 {
		t.Fatal("cycle edges", got.Items)
	}
}

func TestKnowledgeGraphWalkFollowsOnlyValidRelations(t *testing.T) {
	f := newFixture(t)
	repo := &graphTestRepo{Repository: f.repo}
	f.svc.Repo = repo
	r := graphMemory(t, f, repo, "valid")
	for _, pair := range [][2]string{{"a", "b"}, {"b", "c"}, {"c", "d"}} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, graphClaim(r, pair[0], pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		from, until *time.Time
		want        int
	}{
		"ended":       {until: &past, want: 1},
		"not started": {from: &future, want: 1},
		"still valid": {from: &past, until: &future, want: 3},
	} {
		repo.edges[1].ValidFrom, repo.edges[1].ValidUntil = tc.from, tc.until
		// An invalid middle edge is no bridge: c -> d is not reached either.
		if got := expandCount(t, f, "a", 3); len(got.Items) != tc.want {
			t.Fatal(name, got.Items)
		}
	}
}

func TestKnowledgeGraphWalkScanBound(t *testing.T) {
	f := newFixture(t)
	repo := &graphTestRepo{Repository: f.repo}
	r := graphMemory(t, f, f.repo, "bound")
	for i := 0; i < 150; i++ {
		repo.edges = append(repo.edges, KnowledgeRelation{KnowledgeRelationInput: graphClaim(r, "a", fmt.Sprintf("n%d", i)), AssertedBy: "human"})
		repo.edges = append(repo.edges, KnowledgeRelation{KnowledgeRelationInput: graphClaim(r, fmt.Sprintf("n%d", i), "z"), AssertedBy: "human"})
	}
	edges, truncated, err := walkKnowledgeRelations(testCtx, repo, scopeA, GraphEntity{"task", "a"}, 3, time.Now())
	if err != nil || !truncated || len(edges) != knowledgeScanMax {
		t.Fatal("scan bound", len(edges), truncated, err)
	}
	edges, truncated, err = walkKnowledgeRelations(testCtx, repo, scopeA, GraphEntity{"task", "a"}, 1, time.Now())
	if err != nil || truncated || len(edges) != 150 {
		t.Fatal("one hop", len(edges), truncated, err)
	}
}
