package memory

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// Reading the candidate subgraph of an expansion. Postgres walks it in one recursive query
// (postgres_knowledge_graph.go); any other store is walked here over KnowledgeRelations, with the
// same rules: only relations valid now, a path never revisits a node, at most knowledgeScanMax
// edges inspected.
const (
	knowledgeGraphDefaultDepth = 2
	knowledgeGraphMaxDepth     = 3
	knowledgeScanMax           = 200  // edges one expansion may inspect, whatever it returns
	knowledgeWalkRowsMax       = 1000 // paths the recursive query may enumerate before it stops
)

// knowledgeGraphWalker reads every relation valid now within maxDepth steps of start, each once,
// nearest first, at most knowledgeScanMax of them; truncated says the bound cut the walk.
type knowledgeGraphWalker interface {
	KnowledgeSubgraph(ctx context.Context, scope Scope, start GraphEntity, maxDepth int) (edges []KnowledgeRelation, truncated bool, err error)
}

// relationValidAt: the relation's validity window holds at now (an unset end never ends).
func relationValidAt(edge KnowledgeRelation, now time.Time) bool {
	return (edge.ValidFrom == nil || !edge.ValidFrom.After(now)) && (edge.ValidUntil == nil || edge.ValidUntil.After(now))
}

// knowledgeSubgraph reads the expansion's candidate edges from the store.
func knowledgeSubgraph(ctx context.Context, store knowledgeGraphStore, in KnowledgeGraphInput, now time.Time) ([]KnowledgeRelation, bool, error) {
	if walker, ok := store.(knowledgeGraphWalker); ok {
		return walker.KnowledgeSubgraph(ctx, in.Scope, in.Start, in.MaxDepth)
	}
	return walkKnowledgeRelations(ctx, store, in.Scope, in.Start, in.MaxDepth, now)
}

// walkKnowledgeRelations is the store-independent walk: breadth-first over every node reached by
// any valid edge, each node expanded once (which also ends every cycle), counting every edge read
// toward knowledgeScanMax.
func walkKnowledgeRelations(ctx context.Context, store knowledgeGraphStore, scope Scope, start GraphEntity, maxDepth int, now time.Time) ([]KnowledgeRelation, bool, error) {
	scan := &relationScan{ctx: ctx, store: store, scope: scope, now: now, out: []KnowledgeRelation{}}
	if err := walkFrontier(start, maxDepth, scan.expand); err != nil {
		return nil, false, err
	}
	return scan.out, scan.truncated, nil
}

// relationScan reads one node's edges at a time, counting every edge read toward knowledgeScanMax.
type relationScan struct {
	ctx       context.Context
	store     knowledgeGraphStore
	scope     Scope
	now       time.Time
	out       []KnowledgeRelation
	inspected int
	truncated bool
}

func (r *relationScan) expand(node GraphEntity) ([]GraphEntity, bool, error) {
	remaining := knowledgeScanMax - r.inspected
	if remaining <= 0 {
		r.truncated = true
		return nil, true, nil
	}
	edges, err := r.store.KnowledgeRelations(r.ctx, r.scope, node, remaining+1)
	if err != nil {
		return nil, true, err
	}
	r.truncated = len(edges) > remaining
	edges = edges[:min(len(edges), remaining)]
	r.inspected += len(edges)
	targets := []GraphEntity{}
	for _, edge := range edges {
		if relationValidAt(edge, r.now) {
			r.out = append(r.out, edge)
			targets = append(targets, edge.Target)
		}
	}
	return targets, r.truncated, nil
}

// walkFrontier walks breadth-first from start for maxDepth steps. expand returns the nodes an
// expanded node reaches and whether the walk ends there; each node is expanded at most once, which
// also ends every cycle.
func walkFrontier(start GraphEntity, maxDepth int, expand func(GraphEntity) ([]GraphEntity, bool, error)) error {
	frontier, seen := []GraphEntity{start}, map[GraphEntity]bool{start: true}
	for depth := 0; depth < maxDepth && len(frontier) > 0; depth++ {
		next := []GraphEntity{}
		for _, node := range frontier {
			targets, done, err := expand(node)
			if err != nil || done {
				return err
			}
			for _, t := range targets {
				if !seen[t] {
					seen[t] = true
					next = append(next, t)
				}
			}
		}
		frontier = next
	}
	return nil
}

// knowledgeAdjacency groups edges by source, each list in the stored order (relation, target).
func knowledgeAdjacency(edges []KnowledgeRelation) map[GraphEntity][]KnowledgeRelation {
	out := map[GraphEntity][]KnowledgeRelation{}
	for _, edge := range edges {
		out[edge.Source] = append(out[edge.Source], edge)
	}
	for _, list := range out {
		slices.SortStableFunc(list, func(a, b KnowledgeRelation) int {
			return cmp.Or(cmp.Compare(a.Relation, b.Relation), cmp.Compare(a.Target.Kind, b.Target.Kind), cmp.Compare(a.Target.ID, b.Target.ID))
		})
	}
	return out
}
