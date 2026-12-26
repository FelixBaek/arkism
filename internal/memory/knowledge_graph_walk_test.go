package memory

import (
	"fmt"
	"strings"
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

// followsBothEnds checks that an entity's graph also has the relations that point to it: what uses
// Stripe is as near as what Orbit uses. Each relation comes once and keeps its direction.
func followsBothEnds(t *testing.T, f *fixture, repo knowledgeGraphStore, r Record) {
	t.Helper()
	node := func(id string) GraphEntity { return GraphEntity{"service", id} }
	relate := func(source, relation, target string) {
		t.Helper()
		in := KnowledgeRelationInput{Scope: scopeA, Source: node(source), Target: node(target), Relation: relation, Evidence: Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision}}
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, in); err != nil {
			t.Fatal(err)
		}
	}
	expand := func(id string, depth, limit int) (string, bool) {
		t.Helper()
		out, err := f.svc.ExpandKnowledgeGraph(testCtx, f.agent, KnowledgeGraphInput{Scope: scopeA, Start: node(id), MaxDepth: depth, Limit: limit})
		if err != nil {
			t.Fatal(id, err)
		}
		edges := []string{}
		for _, e := range out.Items {
			edges = append(edges, e.Source.ID+" "+e.Relation+" "+e.Target.ID)
		}
		return strings.Join(edges, ", "), out.Truncated
	}
	relate("Orbit", "uses", "Stripe")
	relate("Orbit", "depends_on", "PostgreSQL")
	relate("Mina", "owns", "Orbit")
	const own = "Orbit depends_on PostgreSQL, Orbit uses Stripe"
	for _, tt := range []struct {
		start        string
		depth, limit int
		want         string
		truncated    bool
	}{
		{"Stripe", 1, 50, "Orbit uses Stripe", false},
		{"Stripe", 2, 50, "Orbit uses Stripe, Orbit depends_on PostgreSQL, Mina owns Orbit", false},
		{"Orbit", 1, 50, own + ", Mina owns Orbit", false},
		{"Orbit", 3, 50, own + ", Mina owns Orbit", false},
		{"Orbit", 3, 2, own, true}, // its own relations come first
		{"Mina", 1, 50, "Mina owns Orbit", false},
	} {
		if got, truncated := expand(tt.start, tt.depth, tt.limit); got != tt.want || truncated != tt.truncated {
			t.Errorf("%s, %d steps, at most %d: %s (cut %v), want %s", tt.start, tt.depth, tt.limit, got, truncated, tt.want)
		}
	}
	// a cycle ends, and the relation that closes it comes once
	relate("Stripe", "pays", "Mina")
	if got, truncated := expand("Orbit", 3, 50); got != own+", Mina owns Orbit, Stripe pays Mina" || truncated {
		t.Errorf("cycle: %s (cut %v)", got, truncated)
	}
	// a star read from one of its points: every relation once, and nothing is reported as cut
	for i := range 120 {
		star := KnowledgeRelationInput{Scope: scopeA, Source: node(fmt.Sprintf("n%d", i)), Target: node("hub"), Relation: "uses", Evidence: Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision}}
		if err := repo.PutKnowledgeRelation(testCtx, KnowledgeRelation{KnowledgeRelationInput: star, AssertedBy: "human-1"}); err != nil {
			t.Fatal(err)
		}
	}
	edges, truncated, err := knowledgeSubgraph(testCtx, repo, KnowledgeGraphInput{Scope: scopeA, Start: node("n0"), MaxDepth: 3}, time.Now())
	if err != nil || truncated || len(edges) != 120 {
		t.Errorf("star: %d relations (cut %v) %v", len(edges), truncated, err)
	}
}

func TestKnowledgeGraphFollowsBothEnds(t *testing.T) {
	f := newFixture(t)
	repo := &graphTestRepo{Repository: f.repo}
	f.svc.Repo = repo
	followsBothEnds(t, f, repo, graphMemory(t, f, repo, "basis"))
}
