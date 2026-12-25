package memory

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"
)

// The entity_graph recall lane (include_graph): one step goes from a memory to the named entities
// it mentions (approved mentions only), over one knowledge graph relation valid now, in either
// direction, to another entity, and on to the memories that mention that entity. A relation whose
// evidence memory is no longer active is not followed. Neighbours come strongest relation first
// (an auto relation weighs its confidence, a person's assertion 1), then by id. Postgres reads the
// step in one query (postgres_recall_entity_graph.go); other stores are read here, the same way.

// entityGraphNeighborStore reads one entity-graph step in one query.
type entityGraphNeighborStore interface {
	EntityGraphNeighbors(ctx context.Context, scope Scope, seeds []string, limit int) ([]string, error)
}

func (s *Service) entityGraphNeighbors(ctx context.Context, scope Scope, seeds []string, limit int) ([]string, error) {
	if store, ok := s.Repo.(entityGraphNeighborStore); ok {
		return store.EntityGraphNeighbors(ctx, scope, seeds, limit)
	}
	return s.entityGraphNeighborsWalk(ctx, scope, seeds, limit, s.recallNow())
}

// relationWeight is a relation's lane weight: an auto relation's confidence, else 1.
func relationWeight(e KnowledgeRelation) float64 {
	if e.Weight > 0 {
		return e.Weight
	}
	return 1
}

// entityGraphNeighborsWalk is the step over the store's mention and relation reads. A store
// without named entities or relations has no entity graph: the lane stays empty.
func (s *Service) entityGraphNeighborsWalk(ctx context.Context, scope Scope, seeds []string, limit int, now time.Time) ([]string, error) {
	kg, ok := s.Repo.(knowledgeGraphStore)
	names, err := s.entityStore()
	if !ok || err != nil {
		return []string{}, nil
	}
	mentions, err := names.EntityMentions(ctx, scope, mentionScanLimit)
	if err != nil {
		return nil, err
	}
	named, seedEntities := map[string][]string{}, map[string]bool{}
	for _, m := range mentions {
		if m.Relation == relMentions {
			named[m.EntityID] = append(named[m.EntityID], m.MemoryID)
			seedEntities[m.EntityID] = seedEntities[m.EntityID] || slices.Contains(seeds, m.MemoryID)
		}
	}
	related, err := s.relatedEntities(ctx, kg, scope, slices.Sorted(maps.Keys(named)), seedEntities, now)
	if err != nil {
		return nil, err
	}
	best := map[string]float64{}
	for entity, w := range related {
		for _, id := range named[entity] {
			if !slices.Contains(seeds, id) {
				best[id] = max(best[id], w)
			}
		}
	}
	out := slices.SortedFunc(maps.Keys(best), func(a, b string) int { return cmp.Or(cmp.Compare(best[b], best[a]), cmp.Compare(a, b)) })
	return out[:min(len(out), limit)], nil
}

// relatedEntities maps each entity one valid relation away from a seed entity (and not one
// itself) to its strongest such relation's weight, at most graphFanOut of them.
func (s *Service) relatedEntities(ctx context.Context, kg knowledgeGraphStore, scope Scope, entities []string, seed map[string]bool, now time.Time) (map[string]float64, error) {
	out := map[string]float64{}
	note := func(id string, w float64) {
		if !seed[id] {
			out[id] = max(out[id], w)
		}
	}
	for _, id := range entities {
		node := GraphEntity{Kind: namedEntityKind, ID: id}
		edges, err := kg.KnowledgeRelations(ctx, scope, node, knowledgeScanMax)
		if err != nil {
			return nil, err
		}
		for _, e := range edges {
			other := e.otherEnd(node)
			if other.Kind != namedEntityKind || !seed[id] && !seed[other.ID] || !relationValidAt(e, now) || !s.relationEvidenceActive(ctx, scope, e) {
				continue
			}
			note(other.ID, relationWeight(e))
			note(id, relationWeight(e))
		}
	}
	if len(out) > graphFanOut {
		keep := slices.SortedFunc(maps.Keys(out), func(a, b string) int { return cmp.Or(cmp.Compare(out[b], out[a]), cmp.Compare(a, b)) })
		for _, id := range keep[graphFanOut:] {
			delete(out, id)
		}
	}
	return out, nil
}

// relationEvidenceActive: the relation's evidence memory is still active.
func (s *Service) relationEvidenceActive(ctx context.Context, scope Scope, e KnowledgeRelation) bool {
	r, err := s.Repo.Get(ctx, colMemories, scope, e.Evidence.ID)
	return err == nil && r.Status == statusActive && !r.ContentErased && !r.PrivacyQuarantined
}
