package memory

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
)

// kgTestRepo is an in-memory named-entity and knowledge graph store over the fixture repository,
// with the auto relation rules of the Postgres store: a person's assertion replaces an auto
// relation, an auto relation never replaces anything, and undo removes only its own run's row.
type kgTestRepo struct {
	Repository
	ents     map[string]NamedEntity
	mentions []EntityMention
	edges    []KnowledgeRelation
}
type kgTestTx struct {
	Tx
	owner *kgTestRepo
}

func newKGTestRepo(base Repository) *kgTestRepo {
	return &kgTestRepo{Repository: base, ents: map[string]NamedEntity{}}
}

func sameRelation(a, b KnowledgeRelation) bool {
	return a.Scope == b.Scope && a.Source == b.Source && a.Target == b.Target && a.Relation == b.Relation
}

func (r *kgTestRepo) LockNamedEntities(context.Context, Scope) error { return nil }
func (r *kgTestRepo) NamedEntities(_ context.Context, _ Scope, limit int) ([]NamedEntity, error) {
	out := []NamedEntity{}
	for _, id := range slices.Sorted(maps.Keys(r.ents)) {
		if len(out) < limit {
			out = append(out, r.ents[id])
		}
	}
	return out, nil
}
func (r *kgTestRepo) PutNamedEntity(_ context.Context, _ Scope, e NamedEntity) error {
	r.ents[e.ID] = e
	return nil
}
func (r *kgTestRepo) DeleteNamedEntity(_ context.Context, _ Scope, id string) error {
	delete(r.ents, id)
	return nil
}
func (r *kgTestRepo) EntityMentions(_ context.Context, _ Scope, limit int) ([]EntityMention, error) {
	return slices.Clone(r.mentions[:min(len(r.mentions), limit)]), nil
}
func (r *kgTestRepo) ReplaceEntityMentions(_ context.Context, _ Scope, remove, add []EntityMention) error {
	r.mentions = slices.DeleteFunc(r.mentions, func(m EntityMention) bool {
		return slices.ContainsFunc(remove, func(x EntityMention) bool {
			return x.MemoryID == m.MemoryID && x.EntityID == m.EntityID && x.Relation == m.Relation
		})
	})
	r.mentions = append(r.mentions, add...)
	return nil
}
func (r *kgTestRepo) PutKnowledgeRelation(_ context.Context, e KnowledgeRelation) error {
	for i, x := range r.edges {
		if sameRelation(x, e) {
			if x.Provenance != relationProvenanceAuto && x.AssertedBy != e.AssertedBy {
				return ErrConflict
			}
			r.edges[i] = e
			return nil
		}
	}
	r.edges = append(r.edges, e)
	return nil
}
func (r *kgTestRepo) PutAutoKnowledgeRelation(_ context.Context, e KnowledgeRelation) (bool, error) {
	if !validAutoRelation(e) {
		return false, ErrInvalid
	}
	if slices.ContainsFunc(r.edges, func(x KnowledgeRelation) bool { return sameRelation(x, e) }) {
		return false, nil
	}
	r.edges = append(r.edges, e)
	return true, nil
}
func (r *kgTestRepo) DeleteAutoKnowledgeRelation(_ context.Context, s Scope, key, run string) error {
	n := len(r.edges)
	r.edges = slices.DeleteFunc(r.edges, func(x KnowledgeRelation) bool {
		return x.Scope == s && relationRowID(x) == key && x.Provenance == relationProvenanceAuto && x.dreamRun == run
	})
	if len(r.edges) == n {
		return ErrConflict
	}
	return nil
}
func (r *kgTestRepo) KnowledgeRelations(_ context.Context, s Scope, n GraphEntity, limit int) ([]KnowledgeRelation, error) {
	out := []KnowledgeRelation{}
	for _, e := range r.edges {
		if e.Scope == s && e.Source == n && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}
func (r *kgTestRepo) StoredGraphNames(_ context.Context, s Scope) ([]string, error) {
	out := []string{}
	for _, e := range r.edges {
		for _, end := range []GraphEntity{e.Source, e.Target} {
			if _, known := r.ents[end.ID]; e.Scope == s && end.Kind == namedEntityKind && !known && !slices.Contains(out, end.ID) {
				out = append(out, end.ID)
			}
		}
	}
	return out, nil
}
func (r *kgTestRepo) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	ents, mentions, edges := maps.Clone(r.ents), slices.Clone(r.mentions), slices.Clone(r.edges)
	err := r.Repository.Transaction(ctx, func(ctx context.Context, tx Tx) error { return fn(ctx, kgTestTx{tx, r}) })
	if err != nil {
		r.ents, r.mentions, r.edges = ents, mentions, edges
	}
	return err
}
func (t kgTestTx) LockNamedEntities(ctx context.Context, s Scope) error {
	return t.owner.LockNamedEntities(ctx, s)
}
func (t kgTestTx) NamedEntities(ctx context.Context, s Scope, l int) ([]NamedEntity, error) {
	return t.owner.NamedEntities(ctx, s, l)
}
func (t kgTestTx) PutNamedEntity(ctx context.Context, s Scope, e NamedEntity) error {
	return t.owner.PutNamedEntity(ctx, s, e)
}
func (t kgTestTx) DeleteNamedEntity(ctx context.Context, s Scope, id string) error {
	return t.owner.DeleteNamedEntity(ctx, s, id)
}
func (t kgTestTx) EntityMentions(ctx context.Context, s Scope, l int) ([]EntityMention, error) {
	return t.owner.EntityMentions(ctx, s, l)
}
func (t kgTestTx) ReplaceEntityMentions(ctx context.Context, s Scope, rm, add []EntityMention) error {
	return t.owner.ReplaceEntityMentions(ctx, s, rm, add)
}
func (t kgTestTx) PutKnowledgeRelation(ctx context.Context, e KnowledgeRelation) error {
	return t.owner.PutKnowledgeRelation(ctx, e)
}
func (t kgTestTx) KnowledgeRelations(ctx context.Context, s Scope, n GraphEntity, l int) ([]KnowledgeRelation, error) {
	return t.owner.KnowledgeRelations(ctx, s, n, l)
}
func (t kgTestTx) PutAutoKnowledgeRelation(ctx context.Context, e KnowledgeRelation) (bool, error) {
	return t.owner.PutAutoKnowledgeRelation(ctx, e)
}
func (t kgTestTx) DeleteAutoKnowledgeRelation(ctx context.Context, s Scope, key, run string) error {
	return t.owner.DeleteAutoKnowledgeRelation(ctx, s, key, run)
}

// nameEntities replaces the repo's entities and mentions: each memory id names the entities listed.
func (r *kgTestRepo) nameEntities(names map[string]string, mentions map[string][]string) {
	r.ents, r.mentions = map[string]NamedEntity{}, nil
	now := time.Now().UTC()
	for id, name := range names {
		r.ents[id] = NamedEntity{ID: id, Name: name, Type: entityTypeConcept, Aliases: []string{}, CreatedAt: now, UpdatedAt: now}
	}
	for _, memory := range slices.Sorted(maps.Keys(mentions)) {
		for _, entity := range mentions[memory] {
			r.mentions = append(r.mentions, EntityMention{MemoryKind: "memory", MemoryID: memory, EntityID: entity, Relation: relMentions, Origin: originRule, EventAt: now})
		}
	}
}

func kgFixture(t *testing.T) (*fixture, *kgTestRepo) {
	t.Helper()
	f := newFixture(t)
	repo := newKGTestRepo(f.repo)
	f.svc.Repo = repo
	return f, repo
}

func entityClaim(r Record, src, rel, dst string) KnowledgeRelationInput {
	return KnowledgeRelationInput{Scope: r.Scope, Source: GraphEntity{namedEntityKind, src}, Target: GraphEntity{namedEntityKind, dst}, Relation: rel,
		Evidence: Ref{Collection: colMemories, ID: r.ID, Revision: r.Revision}}
}
