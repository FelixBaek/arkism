package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func pgTaskEdge(src, dst string) KnowledgeRelation {
	return KnowledgeRelation{KnowledgeRelationInput: KnowledgeRelationInput{Scope: scopeA, Source: GraphEntity{"task", src}, Target: GraphEntity{"task", dst}, Relation: "depends_on",
		Evidence: Ref{Collection: colMemories, ID: "evidence", Revision: 1}}, AssertedBy: "human-1"}
}

func pgPutEdges(t *testing.T, p *Postgres, pairs ...[2]string) {
	t.Helper()
	for _, pair := range pairs {
		if err := p.PutKnowledgeRelation(testCtx, pgTaskEdge(pair[0], pair[1])); err != nil {
			t.Fatal(pair, err)
		}
	}
}

func pgSubgraph(t *testing.T, p *Postgres, start string, depth int) ([]string, bool) {
	t.Helper()
	edges, truncated, err := p.KnowledgeSubgraph(testCtx, scopeA, GraphEntity{"task", start}, depth)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range edges {
		out = append(out, e.Source.ID+">"+e.Target.ID)
	}
	return out, truncated
}

func TestPostgresKnowledgeSubgraphHopsCyclesValidity(t *testing.T) {
	p := isolatedPostgres(t)
	pgPutEdges(t, p, [2]string{"a", "b"}, [2]string{"b", "c"}, [2]string{"c", "d"}, [2]string{"d", "e"}, [2]string{"c", "a"}, [2]string{"b", "a"})
	if got, cut := pgSubgraph(t, p, "a", 2); cut || !slices.Equal(got, []string{"a>b", "b>a", "c>a", "b>c", "c>d"}) {
		t.Fatal("two hops", got, cut)
	}
	// Each relation comes once, those that close a circle too.
	if got, _ := pgSubgraph(t, p, "a", 3); !slices.Equal(got, []string{"a>b", "b>a", "c>a", "b>c", "c>d", "d>e"}) {
		t.Fatal("three hops", got)
	}
	if _, _, err := p.KnowledgeSubgraph(testCtx, scopeA, GraphEntity{"task", "a"}, 4); !errors.Is(err, ErrInvalid) {
		t.Fatal("four hops", err)
	}
	// An ended relation is not followed, so it is no bridge either; one not yet valid neither. The same from its far end.
	pgPutEdges(t, p, [2]string{"x", "y"}, [2]string{"y", "z"})
	for _, window := range []string{`valid_until=now()-interval '1 minute'`, `valid_from=now()+interval '1 hour'`} {
		if _, err := p.q().Exec(testCtx, `UPDATE relations SET `+window+` WHERE source_id='y' AND target_id='z'`); err != nil {
			t.Fatal(err)
		}
		if got, _ := pgSubgraph(t, p, "x", 3); !slices.Equal(got, []string{"x>y"}) {
			t.Fatal(window, got)
		}
		if got, _ := pgSubgraph(t, p, "z", 3); len(got) != 0 {
			t.Fatal(window, got)
		}
		if _, err := p.q().Exec(testCtx, `UPDATE relations SET valid_from=NULL,valid_until=NULL WHERE source_id='y' AND target_id='z'`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.q().Exec(testCtx, `UPDATE relations SET valid_until=now()+interval '1 day' WHERE source_id='y' AND target_id='z'`); err != nil {
		t.Fatal(err)
	}
	for start, want := range map[string][]string{"x": {"x>y", "y>z"}, "z": {"y>z", "x>y"}} {
		if got, _ := pgSubgraph(t, p, start, 3); !slices.Equal(got, want) {
			t.Fatal("a relation still valid is followed", start, got)
		}
	}
}

func TestPostgresKnowledgeSubgraphBounds(t *testing.T) {
	p := isolatedPostgres(t)
	pairs := [][2]string{}
	for i := 0; i < 150; i++ {
		pairs = append(pairs, [2]string{"a", fmt.Sprintf("n%03d", i)}, [2]string{fmt.Sprintf("n%03d", i), "z"})
	}
	pgPutEdges(t, p, pairs...)
	if got, cut := pgSubgraph(t, p, "a", 1); cut || len(got) != 150 {
		t.Fatal("one hop", len(got), cut)
	}
	got, cut := pgSubgraph(t, p, "a", 3)
	if !cut || len(got) != knowledgeScanMax || got[0] != "a>n000" {
		t.Fatal("edge bound", len(got), cut)
	}
	// A dense graph stops at the path bound instead of enumerating every path.
	dense := [][2]string{}
	for i := 0; i < 40; i++ {
		for j := 0; j < 40; j++ {
			if i != j {
				dense = append(dense, [2]string{fmt.Sprintf("d%02d", i), fmt.Sprintf("d%02d", j)})
			}
		}
	}
	pgPutEdges(t, p, dense...)
	start := time.Now()
	if _, cut = pgSubgraph(t, p, "d00", 3); !cut || time.Since(start) > 10*time.Second {
		t.Fatal("dense walk not bounded", cut, time.Since(start))
	}
}

func TestPostgresAutoRelationsNeverReplaceHumanAndUndoOwnRun(t *testing.T) {
	p := isolatedPostgres(t)
	auto := pgTaskEdge("x", "y")
	now := time.Now().UTC()
	auto.Provenance, auto.Weight, auto.ValidFrom, auto.dreamRun, auto.AssertedBy = relationProvenanceAuto, 0.85, &now, "run-1", "dream-worker"
	if ok, err := p.PutAutoKnowledgeRelation(testCtx, auto); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := p.PutAutoKnowledgeRelation(testCtx, auto); err != nil || ok {
		t.Fatal("auto written twice", ok, err)
	}
	edges, err := p.KnowledgeRelations(testCtx, scopeA, GraphEntity{"task", "x"}, 5)
	if err != nil || len(edges) != 1 || edges[0].Provenance != relationProvenanceAuto || edges[0].Weight != 0.85 || edges[0].ValidFrom == nil {
		t.Fatalf("auto row %+v %v", edges, err)
	}
	key := relationRowID(auto)
	if err = p.DeleteAutoKnowledgeRelation(testCtx, scopeA, key, "run-2"); !errors.Is(err, ErrConflict) {
		t.Fatal("another run's undo", err)
	}
	// A person's assertion replaces the auto row; then no undo and no auto write touches it.
	if err = p.PutKnowledgeRelation(testCtx, pgTaskEdge("x", "y")); err != nil {
		t.Fatal(err)
	}
	if err = p.DeleteAutoKnowledgeRelation(testCtx, scopeA, key, "run-1"); !errors.Is(err, ErrConflict) {
		t.Fatal("undo removed a human assertion", err)
	}
	auto.dreamRun = "run-3"
	if ok, err := p.PutAutoKnowledgeRelation(testCtx, auto); err != nil || ok {
		t.Fatal("auto replaced a human assertion", ok, err)
	}
	var provenance string
	var weight float64
	if err = p.q().QueryRow(testCtx, `SELECT provenance,weight FROM relations WHERE source_id='x' AND target_id='y'`).Scan(&provenance, &weight); err != nil || provenance != "human" || weight != 1 {
		t.Fatal(provenance, weight, err)
	}
	// Undo of an auto row also drops the graph nodes nothing else uses.
	other := pgTaskEdge("p", "q")
	other.Provenance, other.Weight, other.dreamRun = relationProvenanceAuto, 0.9, "run-4"
	if ok, err := p.PutAutoKnowledgeRelation(testCtx, other); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = p.DeleteAutoKnowledgeRelation(testCtx, scopeA, relationRowID(other), "run-4"); err != nil {
		t.Fatal(err)
	}
	var nodes int
	if err = p.q().QueryRow(testCtx, `SELECT count(*) FROM entities WHERE kind='asserted_task' AND external_id IN ('p','q')`).Scan(&nodes); err != nil || nodes != 0 {
		t.Fatal("orphan nodes", nodes, err)
	}
}

func TestPostgresEntityGraphNeighbors(t *testing.T) {
	p := isolatedPostgres(t)
	if err := p.initTraceSchema(testCtx); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.svc.Repo = p
	seed, linked, far := graphMemory(t, f, p, "seed"), graphMemory(t, f, p, "linked"), graphMemory(t, f, p, "far")
	now := time.Now().UTC()
	for _, id := range []string{"ent-a", "ent-b", "ent-c"} {
		if err := p.PutNamedEntity(testCtx, scopeA, NamedEntity{ID: id, Name: id, Type: entityTypeConcept, Aliases: []string{}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	mention := func(memory, entity string) EntityMention {
		return EntityMention{MemoryKind: "memory", MemoryID: memory, EntityID: entity, Relation: relMentions, Origin: originRule, EventAt: now}
	}
	if err := p.ReplaceEntityMentions(testCtx, scopeA, nil, []EntityMention{mention(seed.ID, "ent-a"), mention(linked.ID, "ent-b"), mention(far.ID, "ent-c")}); err != nil {
		t.Fatal(err)
	}
	// b -> a points at the seed's entity: the step follows it backwards. b -> c is a second step.
	for _, in := range []KnowledgeRelationInput{entityClaim(seed, "ent-b", "uses", "ent-a"), entityClaim(seed, "ent-b", "uses", "ent-c")} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, in); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := p.EntityGraphNeighbors(testCtx, scopeA, []string{seed.ID}, 5)
	if err != nil || !slices.Equal(ids, []string{linked.ID}) {
		t.Fatal("one step", ids, err)
	}
	if _, err = p.q().Exec(testCtx, `UPDATE relations SET valid_until=now()-interval '1 second' WHERE target_id='ent-a'`); err != nil {
		t.Fatal(err)
	}
	if ids, err = p.EntityGraphNeighbors(testCtx, scopeA, []string{seed.ID}, 5); err != nil || len(ids) != 0 {
		t.Fatal("ended relation followed", ids, err)
	}
}

func TestSchemaMigrationRelationValidityKeepsExistingRelations(t *testing.T) {
	p := isolatedPostgresSchema(t, false)
	ctx := context.Background()
	historicalSchema(t, p, 14)
	for _, node := range []string{"old-a", "old-b"} {
		if err := p.insertGraphEntity(ctx, scopeA, "asserted_task", node); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(pgTaskEdge("old-a", "old-b"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.q().Exec(ctx, `INSERT INTO relations(organization_id,project_id,user_id,agent_id,source_kind,source_id,target_kind,target_id,relation_kind,metadata)
 VALUES($1,$2,$3,$4,'asserted_task','old-a','asserted_task','old-b','asserted_depends_on',$5::jsonb)`, scopeA.WorkspaceID, scopeA.ProjectID, scopeA.UserID, scopeA.AgentID, data); err != nil {
		t.Fatal(err)
	}
	if err := p.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if schemaCount(t, p) != len(schemaMigrations()) {
		t.Fatal("0015 not recorded")
	}
	var weight float64
	var provenance string
	var from, until *time.Time
	if err := p.q().QueryRow(ctx, `SELECT weight,provenance,valid_from,valid_until FROM relations WHERE source_id='old-a'`).Scan(&weight, &provenance, &from, &until); err != nil || weight != 1 || provenance != "" || from != nil || until != nil {
		t.Fatal("existing relation changed", weight, provenance, from, until, err)
	}
	if got, _, err := p.KnowledgeSubgraph(ctx, scopeA, GraphEntity{"task", "old-a"}, 1); err != nil || len(got) != 1 || got[0].Provenance != "" || got[0].Weight != 0 {
		t.Fatal("existing relation not followed as before", got, err)
	}
}
