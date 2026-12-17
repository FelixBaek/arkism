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
	out := []KnowledgeRelation{}
	frontier, seen, inspected := []GraphEntity{start}, map[GraphEntity]bool{start: true}, 0
	for depth := 0; depth < maxDepth && len(frontier) > 0; depth++ {
		next := []GraphEntity{}
		for _, node := range frontier {
			remaining := knowledgeScanMax - inspected
			if remaining <= 0 {
				return out, true, nil
			}
			edges, err := store.KnowledgeRelations(ctx, scope, node, remaining+1)
			if err != nil {
				return nil, false, err
			}
			truncated := len(edges) > remaining
			edges = edges[:min(len(edges), remaining)]
			inspected += len(edges)
			for _, edge := range edges {
				if !relationValidAt(edge, now) {
					continue
				}
				out = append(out, edge)
				if !seen[edge.Target] {
					seen[edge.Target] = true
					next = append(next, edge.Target)
				}
			}
			if truncated {
				return out, true, nil
			}
		}
		frontier = next
	}
	return out, false, nil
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
