package memory

import (
	"context"
	"slices"
	"testing"
	"time"
)

type tripleSeed struct {
	f                       *fixture
	repo                    *kgTestRepo
	worker                  string
	uses, caused, depends   Record
	usesKey, causedKey, dep string
}

// newTripleSeed: three approved memories that each name two entities. "uses" states a confident
// relation, "caused" an unsure one, "depends" one a person already asserted.
func newTripleSeed(t *testing.T) tripleSeed {
	f, repo := kgFixture(t)
	s := tripleSeed{f: f, repo: repo, worker: testPrincipalToken("tok-dreamer")}
	f.auth.actors[s.worker] = actor("dream-worker", roleService, false, allVerbs...)
	s.uses = f.activeMemory("The router uses quartzdb for every write.")
	s.caused = f.activeMemory("The cache flush caused the ingest stall yesterday.")
	s.depends = f.activeMemory("Billing depends on ledger for invoices.")
	repo.nameEntities(map[string]string{"router": "router", "quartz": "quartzdb", "flush": "cache flush", "stall": "ingest stall", "billing": "Billing", "ledger": "ledger"},
		map[string][]string{s.uses.ID: {"router", "quartz"}, s.caused.ID: {"flush", "stall"}, s.depends.ID: {"billing", "ledger"}})
	if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(s.depends, "billing", "depends_on", "ledger")); err != nil {
		t.Fatal(err)
	}
	rel := func(src, r, dst string) string {
		return relationRowID(KnowledgeRelation{KnowledgeRelationInput: KnowledgeRelationInput{Source: GraphEntity{namedEntityKind, src}, Target: GraphEntity{namedEntityKind, dst}, Relation: r}})
	}
	s.usesKey, s.causedKey, s.dep = rel("router", "uses", "quartz"), rel("stall", "caused_by", "flush"), rel("billing", "depends_on", "ledger")
	return s
}

func (s tripleSeed) dream(t *testing.T) DreamRunItem {
	t.Helper()
	if err := s.f.svc.Repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		return queueDream(ctx, tx, scopeA, dreamConfig(), time.Now().UTC())
	}); err != nil {
		t.Fatal(err)
	}
	job, err := s.f.svc.Repo.Get(testCtx, colJobs, scopeA, dreamJobID(scopeA))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.f.svc.runDream(testCtx, s.worker, job); err != nil {
		t.Fatal(err)
	}
	page, err := s.f.svc.ListDreamRuns(testCtx, s.f.human, scopeA, 1)
	if err != nil || len(page.Items) != 1 {
		t.Fatal(page, err)
	}
	return page.Items[0]
}

func (s tripleSeed) edge(key string) (KnowledgeRelation, bool) {
	at := slices.IndexFunc(s.repo.edges, func(e KnowledgeRelation) bool { return relationRowID(e) == key })
	if at < 0 {
		return KnowledgeRelation{}, false
	}
	return s.repo.edges[at], true
}

func relateChanges(run DreamRunItem) []int {
	out := []int{}
	for i, c := range run.Run.Changes {
		if c.Op == dreamTripleOp {
			out = append(out, i)
		}
	}
	return out
}

func TestDreamTriplesApplyConfidentKeepUnsureAndUndo(t *testing.T) {
	s := newTripleSeed(t)
	run := s.dream(t)
	// No dream model here: the rules alone read the triples.
	if run.Run.Model != "" {
		t.Fatal("model configured", run.Run.Model)
	}
	changes := relateChanges(run)
	if len(changes) != 1 || run.Run.Changes[changes[0]].Target != s.usesKey || run.Run.Changes[changes[0]].Confidence != 0.85 {
		t.Fatalf("applied: %+v", run.Run.Changes)
	}
	auto, ok := s.edge(s.usesKey)
	if !ok || auto.Provenance != relationProvenanceAuto || auto.Weight != 0.85 || auto.Evidence.ID != s.uses.ID || auto.ValidFrom == nil || auto.AssertedBy != "dream-worker" {
		t.Fatalf("auto relation %+v", auto)
	}
	if !slices.ContainsFunc(run.Run.Skipped, func(k DreamSkip) bool {
		return k.Target == "triple/"+s.causedKey && k.Reason == "triple_needs_review" && k.Confidence == 0.75
	}) {
		t.Fatalf("unsure triple not left for a person: %+v", run.Run.Skipped)
	}
	if _, ok = s.edge(s.causedKey); ok {
		t.Fatal("unsure triple applied")
	}
	if human, _ := s.edge(s.dep); human.Provenance != "" || human.AssertedBy != "human-1" {
		t.Fatalf("human assertion replaced: %+v", human)
	}
	// The graph expansion and the recall lane see the auto relation.
	got, err := s.f.svc.ExpandKnowledgeGraph(testCtx, s.f.agent, KnowledgeGraphInput{Scope: scopeA, Start: GraphEntity{namedEntityKind, "router"}})
	if err != nil || len(got.Items) != 1 || got.Items[0].Provenance != relationProvenanceAuto {
		t.Fatal(got, err)
	}
	// Undo removes the run's relation and nothing a person asserted.
	undone, err := s.f.svc.UndoDream(testCtx, s.f.human, run.ID, DreamUndoInput{Scope: scopeA})
	if err != nil || !slices.Contains(undone.Undone, changes[0]) {
		t.Fatal(undone, err)
	}
	if _, ok = s.edge(s.usesKey); ok {
		t.Fatal("undo left the relation")
	}
	if _, ok = s.edge(s.dep); !ok {
		t.Fatal("undo removed a human assertion")
	}
	again, err := s.f.svc.UndoDream(testCtx, s.f.human, run.ID, DreamUndoInput{Scope: scopeA, Change: &changes[0]})
	if err != nil || len(again.Undone) != 0 {
		t.Fatal("undone twice", again, err)
	}
}

func TestDreamTriplesThresholdAndCapFromEnv(t *testing.T) {
	t.Setenv("MEMORY_DREAM_TRIPLE_CONFIDENCE", "0.7")
	s := newTripleSeed(t)
	run := s.dream(t)
	if len(relateChanges(run)) != 2 {
		t.Fatalf("lowered threshold: %+v", run.Run.Changes)
	}
	if _, ok := s.edge(s.causedKey); !ok {
		t.Fatal("triple at the lowered threshold not applied")
	}
	t.Setenv("MEMORY_DREAM_TRIPLES", "0")
	off := newTripleSeed(t)
	if run = off.dream(t); len(relateChanges(run)) != 0 {
		t.Fatal("stage ran while off", run.Run.Changes)
	}
}

func TestDreamTriplesHumanAssertionReplacesAuto(t *testing.T) {
	s := newTripleSeed(t)
	s.dream(t)
	if _, err := s.f.svc.PutKnowledgeRelation(testCtx, s.f.human, entityClaim(s.uses, "router", "uses", "quartz")); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.edge(s.usesKey); e.Provenance != "" || e.Weight != 0 {
		t.Fatalf("a person's assertion did not replace the auto relation: %+v", e)
	}
	if err := s.repo.DeleteAutoKnowledgeRelation(testCtx, scopeA, s.usesKey, "any"); err == nil {
		t.Fatal("undo could remove a human assertion")
	}
}

// "A replaced B with C" says C took B's place; A is neither replaced nor the replacement.
func TestRuleTriplesReadReplacedWithOnlyBetweenNeighbours(t *testing.T) {
	ents := []*NamedEntity{{ID: "b", Name: "Borealis"}, {ID: "p", Name: "Provider"}, {ID: "r", Name: "Riverpod"}}
	got := ruleTriples(tripleNote{memory: Record{Text: "Borealis replaced Provider with Riverpod for state management."}, entities: ents})
	if len(got) != 1 || got[0].source != "p" || got[0].relation != "replaced_by" || got[0].target != "r" {
		t.Fatalf("want only Provider replaced_by Riverpod, got %+v", got)
	}
	ents = append(ents, &NamedEntity{ID: "a", Name: "Arkism"})
	got = ruleTriples(tripleNote{memory: Record{Text: "Arkism uses Provider and Riverpod."}, entities: ents})
	if len(got) != 2 || got[0].target != "p" || got[1].target != "r" || got[1].source != "a" || got[1].relation != "uses" {
		t.Fatalf("a listed name lost its relation: %+v", got)
	}
}

func TestRuleTriplesReadEnglishAndKorean(t *testing.T) {
	ents := []*NamedEntity{{ID: "a", Name: "Arkism"}, {ID: "p", Name: "Postgres"}, {ID: "m", Name: "MySQL", Aliases: []string{"마이에스큐엘"}}}
	for text, want := range map[string]string{
		"Arkism uses Postgres.":                           "a uses p",
		"MySQL was replaced by Postgres":                  "m replaced_by p",
		"Postgres replaced MySQL.":                        "m replaced_by p",
		"Arkism는 Postgres를 사용한다.":                         "a uses p",
		"마이에스큐엘을 Postgres로 교체했다":                          "m replaced_by p",
		"Arkism and Postgres":                             "",
		"Arkism replaced MySQL with Postgres for search.": "m replaced_by p",
		"Arkism swapped MySQL with Postgres":              "m replaced_by p",
		"Arkism uses MySQL and Postgres":                  "a uses m",
	} {
		got := ruleTriples(tripleNote{memory: Record{Text: text}, entities: ents})
		desc := ""
		if len(got) > 0 {
			desc = got[0].source + " " + got[0].relation + " " + got[0].target
		}
		if desc != want {
			t.Errorf("%q: %q, want %q", text, desc, want)
		}
	}
}
