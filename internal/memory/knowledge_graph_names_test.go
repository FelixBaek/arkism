package memory

import (
	"errors"
	"strings"
	"testing"
)

// namedGraph is a graph of named entities where 한강동물병원 (alias 한강병원) works with 서울, and 부산 has no relation.
func namedGraph(t *testing.T) (*fixture, *kgTestRepo, Record) {
	t.Helper()
	f, repo := kgFixture(t)
	r := graphMemory(t, f, repo, "basis")
	repo.nameEntities(map[string]string{"ent-clinic": "한강동물병원", "ent-city": "서울", "ent-far": "부산", "ent-draft": "초안 이름"}, map[string][]string{r.ID: {"ent-clinic", "ent-city", "ent-far"}})
	for id, change := range map[string]func(*NamedEntity){
		"ent-clinic": func(e *NamedEntity) { e.Aliases = []string{"한강병원"} },
		"ent-draft":  func(e *NamedEntity) { e.Proposed = true },
	} {
		e := repo.ents[id]
		change(&e)
		repo.ents[id] = e
	}
	for id, e := range repo.ents {
		e.Keys = entityKeys(e)
		repo.ents[id] = e
	}
	return f, repo, r
}

func TestKnowledgeRelationTakesNames(t *testing.T) {
	f, repo, r := namedGraph(t)
	got, err := f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(r, "한강병원", "works_with", "서울"))
	if err != nil || got.Source.ID != "ent-clinic" || got.Target.ID != "ent-city" {
		t.Fatal(got, err)
	}
	// The id says the same thing, so it is the same relation; the name itself is not stored.
	if _, err = f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(r, "ent-clinic", "works_with", "ent-city")); err != nil || len(repo.edges) != 1 || repo.edges[0].Source.ID != "ent-clinic" {
		t.Fatal(repo.edges, err)
	}
	for field, in := range map[string]KnowledgeRelationInput{
		"source.id":   entityClaim(r, "없는 이름", "works_with", "서울"),
		"target.id":   entityClaim(r, "서울", "works_with", "Seoull"),
		"target":      entityClaim(r, "한강동물병원", "works_with", "한강병원"),
		"source.kind": {Scope: scopeA, Source: GraphEntity{"Task", "a"}, Target: GraphEntity{"task", "b"}, Relation: "uses", Evidence: Ref{Collection: colMemories, ID: r.ID, Revision: 1}},
	} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, in); !errors.Is(err, ErrInvalid) || !strings.HasPrefix(err.Error(), "invalid_request: "+field+": ") {
			t.Errorf("%s: %v", field, err)
		}
	}
	// Any other kind is a person's own thing with an id of its own; the answer says where names work.
	korean := graphClaim(r, "이전 작업", "b")
	if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, korean); !errors.Is(err, ErrInvalid) || !strings.HasPrefix(err.Error(), "invalid_request: source.id: ") || !strings.Contains(err.Error(), "named_entity") {
		t.Error(err)
	}
	if len(repo.edges) != 1 {
		t.Fatal("a refused relation was stored", repo.edges)
	}
}

func TestExpandKnowledgeGraphFindsTheStart(t *testing.T) {
	f, repo, r := namedGraph(t)
	if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, entityClaim(r, "ent-clinic", "works_with", "ent-city")); err != nil {
		t.Fatal(err)
	}
	expand := func(token, kind, id string) (KnowledgeGraphResult, error) {
		return f.svc.ExpandKnowledgeGraph(testCtx, token, KnowledgeGraphInput{Scope: scopeA, Start: GraphEntity{kind, id}})
	}
	for _, id := range []string{"ent-clinic", "한강동물병원", " 한강병원 ", "서울"} {
		if out, err := expand(f.agent, namedEntityKind, id); err != nil || len(out.Items) != 1 || out.Items[0].Source.ID != "ent-clinic" {
			t.Errorf("%q: %+v %v", id, out, err)
		}
	}
	if out, err := expand(f.agent, namedEntityKind, "부산"); err != nil || len(out.Items) != 0 {
		t.Error("an entity without relations is no mistake", out, err)
	}
	// A memory id, an unknown name and a name still waiting for a person get one and the same answer.
	answers := map[string]bool{}
	for _, id := range []string{r.ID, "없는 이름", "ent-draft", "초안 이름"} {
		_, err := expand(f.agent, namedEntityKind, id)
		if !errors.Is(err, ErrInvalid) || !strings.HasPrefix(err.Error(), "invalid_request: start.id: ") {
			t.Fatalf("%q: %v", id, err)
		}
		answers[err.Error()] = true
	}
	if len(answers) != 1 {
		t.Error("the answer tells a waiting name from an unknown one", answers)
	}
	same := repo.ents["ent-city"]
	same.ID, same.Type = "ent-city-2", "place"
	repo.ents[same.ID] = same
	if _, err := expand(f.agent, namedEntityKind, "서울"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "ent-city or ent-city-2") {
		t.Error("two entities of one name", err)
	}
	// A caller that may not read names can still use an id, as before, but not a name.
	f.auth.actors[f.agent].verbs["!read:entities"] = true
	if out, err := expand(f.agent, namedEntityKind, "ent-city"); err != nil || len(out.Items) != 1 {
		t.Error("id without the right to read names", out, err)
	}
	if _, err := expand(f.agent, namedEntityKind, "서울"); !errors.Is(err, ErrDenied) {
		t.Error("name without the right to read names", err)
	}
}

// joinsStoredNames checks that relations recorded when a name was stored as the id, and relations
// recorded since, are one graph whichever way the start is given. repo holds the entities ent-pg
// (Postgres, alias PG), ent-kafka (Kafka), ent-cache (Memcached) and ent-redis (Redis Cloud).
func joinsStoredNames(t *testing.T, f *fixture, repo knowledgeGraphStore, r Record) {
	t.Helper()
	for _, old := range []KnowledgeRelationInput{entityClaim(r, "Memcached", "works_with", "Postgres"), entityClaim(r, "Postgres", "feeds", "Kafka"), entityClaim(r, "Zookeeper", "guards", "Kafka")} {
		if err := repo.PutKnowledgeRelation(testCtx, KnowledgeRelation{KnowledgeRelationInput: old, AssertedBy: "human-1"}); err != nil {
			t.Fatal(err)
		}
	}
	// The second one says an old relation again.
	for _, in := range []KnowledgeRelationInput{entityClaim(r, "Postgres", "replaces", "Redis Cloud"), entityClaim(r, "Postgres", "feeds", "Kafka")} {
		if _, err := f.svc.PutKnowledgeRelation(testCtx, f.human, in); err != nil {
			t.Fatal(err)
		}
	}
	expand := func(id string) string {
		out, err := f.svc.ExpandKnowledgeGraph(testCtx, f.agent, KnowledgeGraphInput{Scope: scopeA, Start: GraphEntity{namedEntityKind, id}})
		if err != nil || out.Truncated {
			t.Fatal(id, out, err)
		}
		edges := []string{}
		for _, e := range out.Items {
			edges = append(edges, e.Source.ID+" "+e.Relation+" "+e.Target.ID)
		}
		return strings.Join(edges, ", ")
	}
	const own = "ent-pg feeds ent-kafka, ent-pg replaces ent-redis"
	const postgres = own + ", ent-cache works_with ent-pg, Zookeeper guards ent-kafka"
	for start, want := range map[string]string{
		"Postgres": postgres, "postgres": postgres, "PG": postgres, "ent-pg": postgres,
		"Memcached": "ent-cache works_with ent-pg, " + own, "ent-cache": "ent-cache works_with ent-pg, " + own,
		"Zookeeper": "Zookeeper guards ent-kafka, ent-pg feeds ent-kafka", // no entity has this name: the relation stays readable by it
	} {
		if got := expand(start); got != want {
			t.Errorf("%s: %s, want %s", start, got, want)
		}
	}
	// A caller that may not read names gets the relations as they are stored.
	f.auth.actors[f.agent].verbs["!read:entities"] = true
	if got := expand("Postgres"); got != "Postgres feeds Kafka, Memcached works_with Postgres, Zookeeper guards Kafka" {
		t.Error("without the right to read names", got)
	}
}

var storedNameEntities = map[string]string{"ent-pg": "Postgres", "ent-kafka": "Kafka", "ent-cache": "Memcached", "ent-redis": "Redis Cloud"}

func TestExpandKnowledgeGraphJoinsStoredNames(t *testing.T) {
	f, repo := kgFixture(t)
	repo.nameEntities(storedNameEntities, nil)
	for id, e := range repo.ents {
		if id == "ent-pg" {
			e.Aliases = []string{"PG"}
		}
		e.Keys = entityKeys(e)
		repo.ents[id] = e
	}
	joinsStoredNames(t, f, repo, graphMemory(t, f, repo, "basis"))
}
