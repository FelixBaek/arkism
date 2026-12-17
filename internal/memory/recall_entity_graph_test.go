package memory

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
)

type hitSummary struct {
	ID    string
	Score float64
	Lanes []string
}

func recallSummary(t *testing.T, f *fixture, in SearchInput) ([]hitSummary, ContextBundle) {
	t.Helper()
	out, err := f.svc.Search(testCtx, f.human, in)
	if err != nil {
		t.Fatal(err)
	}
	got := []hitSummary{}
	for _, h := range out.Items {
		// Recency moves scores by the clock's nanoseconds between two calls; compare to 1e-6.
		got = append(got, hitSummary{h.ID, math.Round(h.Score*1e6) / 1e6, h.Lanes})
	}
	return got, out
}

// entityGraphSeed: the query finds "seed", which names Arkism; Arkism uses Postgres, which only
// "linked" names. "unrelated" names an entity nothing relates to.
func entityGraphSeed(t *testing.T) (*fixture, *kgTestRepo, Record, Record) {
	t.Helper()
	f, repo := kgFixture(t)
	seed := f.activeMemory("quartz migration notes for the storage layer")
	linked := f.activeMemory("vacuum settings were tuned last week")
	unrelated := f.activeMemory("lunch is at noon on fridays")
	repo.nameEntities(map[string]string{"ent-arkism": "Arkism", "ent-postgres": "Postgres", "ent-lunch": "Lunch"},
		map[string][]string{seed.ID: {"ent-arkism"}, linked.ID: {"ent-postgres"}, unrelated.ID: {"ent-lunch"}})
	return f, repo, seed, linked
}

func TestRecallIncludeGraphAddsEntityRelationLane(t *testing.T) {
	f, _, seed, linked := entityGraphSeed(t)
	query := SearchInput{Scope: scopeA, Query: "quartz migration", Limit: 5, Explain: true}
	before, _ := recallSummary(t, f, query)
	if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(seed, "ent-arkism", "uses", "ent-postgres")); err != nil {
		t.Fatal(err)
	}
	// Without include_graph recall is exactly what it was before the relation existed.
	after, _ := recallSummary(t, f, query)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("default recall changed:\n%v\n%v", before, after)
	}
	for _, h := range after {
		if slices.Contains(h.Lanes, "entity_graph") {
			t.Fatal("entity lane without include_graph", h)
		}
	}
	query.IncludeGraph = true
	got, out := recallSummary(t, f, query)
	at := slices.IndexFunc(got, func(h hitSummary) bool { return h.ID == linked.ID })
	if at < 0 || !slices.Contains(got[at].Lanes, "entity_graph") {
		t.Fatalf("linked memory not reached over the relation: %v", got)
	}
	if got[0].ID != seed.ID || got[at].Score >= got[0].Score {
		t.Fatalf("a neighbour outranked the direct hit: %v", got)
	}
	if out.Explain == nil || !slices.Contains(out.Explain.Lanes, "entity_graph") || out.Items[at].Explain.LaneRanks["entity_graph"] != 1 || out.Items[at].Explain.GraphHops != 1 {
		t.Fatalf("explain: %+v %+v", out.Explain, out.Items[at].Explain)
	}
}

func TestEntityGraphNeighborsFollowValidRelationsBothWays(t *testing.T) {
	f, repo, seed, linked := entityGraphSeed(t)
	if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(seed, "ent-postgres", "used_by", "ent-arkism")); err != nil {
		t.Fatal(err)
	}
	ids, err := f.svc.entityGraphNeighbors(testCtx, scopeA, []string{seed.ID}, 5)
	if err != nil || !slices.Equal(ids, []string{linked.ID}) {
		t.Fatal("incoming relation", ids, err)
	}
	past := time.Now().Add(-time.Minute)
	repo.edges[0].ValidUntil = &past
	if ids, err = f.svc.entityGraphNeighbors(testCtx, scopeA, []string{seed.ID}, 5); err != nil || len(ids) != 0 {
		t.Fatal("ended relation followed", ids, err)
	}
	repo.edges[0].ValidUntil = nil
	// A relation whose evidence memory left active is not followed.
	dreamPatch(t, f, colMemories, seed.ID, func(r *Record) { r.Status = "superseded" })
	if ids, err = f.svc.entityGraphNeighbors(testCtx, scopeA, []string{linked.ID}, 5); err != nil || len(ids) != 0 {
		t.Fatal("stale evidence followed", ids, err)
	}
}
