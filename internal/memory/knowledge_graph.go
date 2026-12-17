package memory

import (
	"context"
	"errors"
	"regexp"
	"time"
)

// Graph relations are explicit human assertions supported by approved memory,
// not inferred facts. Opaque node IDs avoid copying names into a second store.
type GraphEntity struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type KnowledgeRelationInput struct {
	Scope    Scope       `json:"scope"`
	Source   GraphEntity `json:"source"`
	Target   GraphEntity `json:"target"`
	Relation string      `json:"relation"`
	Evidence Ref         `json:"evidence"`
}
type KnowledgeRelation struct {
	KnowledgeRelationInput
	AssertedBy string `json:"asserted_by"`
	// Provenance is "auto" for a relation the dream applied from an approved memory
	// (dream_triples.go); empty for a person's assertion.
	Provenance string `json:"provenance,omitempty"`
	// Weight is an auto relation's extraction confidence, in (0, 1]; a person's assertion weighs 1
	// and leaves it out.
	Weight float64 `json:"weight,omitempty"`
	// ValidFrom and ValidUntil bound when the relation holds; unset is always. Expansion and the
	// recall entity lane follow only relations valid now.
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	// dreamRun is the dream run that applied an auto relation, so its undo removes the row.
	dreamRun string
}
type KnowledgeGraphInput struct {
	Scope    Scope       `json:"scope"`
	Start    GraphEntity `json:"start"`
	MaxDepth int         `json:"max_depth"`
	Limit    int         `json:"limit"`
}
type KnowledgeGraphResult struct {
	Items     []KnowledgeRelation `json:"items"`
	Authority string              `json:"authority"`
	Truncated bool                `json:"truncated"`
}
type knowledgeGraphStore interface {
	PutKnowledgeRelation(context.Context, KnowledgeRelation) error
	KnowledgeRelations(context.Context, Scope, GraphEntity, int) ([]KnowledgeRelation, error)
}

var graphLabel = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var graphID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func validGraphEntity(e GraphEntity) bool {
	return graphLabel.MatchString(e.Kind) && graphID.MatchString(e.ID) && !containsSecret(e.ID)
}
func validKnowledgeEvidence(r Record, ref Ref, scope Scope) bool {
	return r.Scope == scope && r.ID == ref.ID && r.Revision == ref.Revision && live(r) && !r.ContentErased && r.ApprovedBy != "" && len(r.Sources) > 0
}
// knowledgeRelationInputError is nil for a well-formed relation, else ErrInvalid naming the field.
func knowledgeRelationInputError(in KnowledgeRelationInput) error {
	switch {
	case !validScope(in.Scope):
		return invalidf("scope: workspace_id, project_id and user_id are required and must be valid labels")
	case !validGraphEntity(in.Source), !validGraphEntity(in.Target):
		return invalidf("source, target: kind must match %s and id %s", graphLabel, graphID)
	case in.Source == in.Target:
		return invalidf("target: must differ from source")
	case !graphLabel.MatchString(in.Relation):
		return invalidf("relation: must match %s", graphLabel)
	case in.Evidence.Collection != colMemories || !validRunLabel(in.Evidence.ID, 256) || in.Evidence.Revision < 1:
		return invalidf("evidence: collection memories, id and revision (the memory's current revision, 1 or more) are required")
	}
	return nil
}

func (s *Service) PutKnowledgeRelation(ctx context.Context, token string, in KnowledgeRelationInput) (KnowledgeRelation, error) {
	out := KnowledgeRelation{}
	if err := knowledgeRelationInputError(in); err != nil {
		return out, err
	}
	actor, err := s.authorize(ctx, token, "write:memory_relations", in.Scope, "", structuredText(in))
	if err != nil {
		return out, err
	}
	if actor.Role != roleHuman || !actor.ContentSafe {
		return out, ErrDenied
	}
	ctx = context.WithValue(ctx, requestActorKey{}, actor)
	evidence, err := s.Get(ctx, token, colMemories, in.Scope, in.Evidence.ID)
	if err != nil {
		return out, err
	}
	if !validKnowledgeEvidence(evidence, in.Evidence, in.Scope) {
		return out, ErrConflict
	}
	out = KnowledgeRelation{KnowledgeRelationInput: in, AssertedBy: actor.PrincipalID}
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		store, ok := tx.(knowledgeGraphStore)
		if !ok {
			return ErrUnavailable
		}
		checked := searchReadTx{Tx: tx}
		current, e := checked.Get(ctx, colMemories, in.Scope, in.Evidence.ID)
		if e != nil {
			return e
		}
		if !validKnowledgeEvidence(current, in.Evidence, in.Scope) || searchHitHash(HitFromRecord(colMemories, current)) != searchHitHash(HitFromRecord(colMemories, evidence)) {
			return ErrConflict
		}
		if e = checkSources(ctx, checked, current); e != nil {
			return e
		}
		if e = store.PutKnowledgeRelation(ctx, out); e != nil {
			return e
		}
		return audit(ctx, tx, in.Scope, actor.PrincipalID, "create:knowledge_relation", ContentHash(structuredText(in)))
	})
	if err != nil {
		return KnowledgeRelation{}, err
	}
	return out, nil
}

// Expansion is directed, breadth-first and bounded to three hops (two by default) and fifty
// returned edges. It follows only relations valid now. The store reads the candidate subgraph in
// one pass (a recursive query on Postgres, knowledge_graph_walk.go) under a hard scan bound that is
// independent of the authorized result count; the walk below then rechecks each edge's evidence,
// so a denied node cannot become a bridge into otherwise accessible parts of the graph.
func (s *Service) ExpandKnowledgeGraph(ctx context.Context, token string, in KnowledgeGraphInput) (KnowledgeGraphResult, error) {
	out := KnowledgeGraphResult{Items: []KnowledgeRelation{}, Authority: AuthorityDataOnly}
	if !validKnowledgeGraphInput(in) {
		return out, ErrInvalid
	}
	if in.MaxDepth == 0 {
		in.MaxDepth = knowledgeGraphDefaultDepth
	}
	if in.Limit == 0 {
		in.Limit = 20
	}
	actor, err := s.authorize(ctx, token, "read:memory_relations", in.Scope, "", structuredText(in))
	if err != nil {
		return out, err
	}
	ctx = context.WithValue(ctx, requestActorKey{}, actor)
	store, ok := s.Repo.(knowledgeGraphStore)
	if !ok {
		return out, ErrUnavailable
	}
	edges, truncated, err := knowledgeSubgraph(ctx, store, in, time.Now())
	if err != nil {
		return KnowledgeGraphResult{}, err
	}
	out.Truncated = truncated
	if err = s.walkKnowledgeSubgraph(ctx, token, in, edges, &out); err != nil {
		return KnowledgeGraphResult{}, err
	}
	return s.fenceKnowledgeGraph(ctx, token, actor, in, out)
}

// walkKnowledgeSubgraph visits the subgraph breadth-first from in.Start, keeping each edge whose
// evidence the caller can read; a node is expanded only once it was reached over such an edge.
func (s *Service) walkKnowledgeSubgraph(ctx context.Context, token string, in KnowledgeGraphInput, edges []KnowledgeRelation, out *KnowledgeGraphResult) error {
	next := knowledgeAdjacency(edges)
	return walkFrontier(in.Start, in.MaxDepth, func(node GraphEntity) ([]GraphEntity, bool, error) {
		return s.keepKnowledgeEdges(ctx, token, in, next[node], node, out)
	})
}

// keepKnowledgeEdges adds a node's edges whose evidence the caller can read; done once the limit is reached.
func (s *Service) keepKnowledgeEdges(ctx context.Context, token string, in KnowledgeGraphInput, edges []KnowledgeRelation, node GraphEntity, out *KnowledgeGraphResult) ([]GraphEntity, bool, error) {
	targets := []GraphEntity{}
	for _, edge := range edges {
		if !knowledgeEdgeCandidate(edge, in.Scope, node) {
			continue
		}
		ok, err := s.readableKnowledgeEvidence(ctx, token, in.Scope, edge)
		if err != nil {
			return nil, true, err
		}
		if !ok {
			continue
		}
		if len(out.Items) == in.Limit {
			out.Truncated = true
			return nil, true, nil
		}
		out.Items = append(out.Items, edge)
		targets = append(targets, edge.Target)
	}
	return targets, false, nil
}

// fenceKnowledgeGraph rechecks every returned edge's evidence and fences those exact snapshots in
// one transaction with the read audit. Authorizers may use the same one-connection database pool,
// so the authorization runs before the transaction opens.
func (s *Service) fenceKnowledgeGraph(ctx context.Context, token string, actor Decision, in KnowledgeGraphInput, out KnowledgeGraphResult) (KnowledgeGraphResult, error) {
	snapshots := map[Ref]string{}
	for _, edge := range out.Items {
		r, e := s.Repo.Get(ctx, colMemories, in.Scope, edge.Evidence.ID)
		if e != nil {
			return KnowledgeGraphResult{}, e
		}
		if !validKnowledgeEvidence(r, edge.Evidence, in.Scope) {
			return KnowledgeGraphResult{}, ErrConflict
		}
		if _, e = s.authorize(ctx, token, "read:memories", in.Scope, r.ID, structuredText(r)); e != nil {
			return KnowledgeGraphResult{}, e
		}
		snapshots[edge.Evidence] = searchHitHash(HitFromRecord(colMemories, r))
	}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		checked := searchReadTx{Tx: tx}
		for _, edge := range out.Items {
			r, e := checked.Get(ctx, colMemories, in.Scope, edge.Evidence.ID)
			if e != nil {
				return e
			}
			if !validKnowledgeEvidence(r, edge.Evidence, in.Scope) || searchHitHash(HitFromRecord(colMemories, r)) != snapshots[edge.Evidence] {
				return ErrConflict
			}
			if e = checkSources(ctx, checked, r); e != nil {
				return e
			}
		}
		return audit(ctx, tx, in.Scope, actor.PrincipalID, "read:knowledge_graph", ContentHash(structuredText(in)))
	})
	if err != nil {
		return KnowledgeGraphResult{}, err
	}
	return out, nil
}
func validKnowledgeGraphInput(in KnowledgeGraphInput) bool {
	return validScope(in.Scope) && validGraphEntity(in.Start) && in.MaxDepth >= 0 && in.MaxDepth <= knowledgeGraphMaxDepth && in.Limit >= 0 && in.Limit <= 50
}
func knowledgeEdgeCandidate(edge KnowledgeRelation, scope Scope, node GraphEntity) bool {
	return edge.Scope == scope && edge.Source == node && validGraphEntity(edge.Target) && edge.Evidence.Collection == colMemories
}

// readableKnowledgeEvidence skips evidence the caller cannot read instead of failing the expansion.
func (s *Service) readableKnowledgeEvidence(ctx context.Context, token string, scope Scope, edge KnowledgeRelation) (bool, error) {
	r, e := s.Get(ctx, token, colMemories, scope, edge.Evidence.ID)
	if e != nil {
		if errors.Is(e, ErrDenied) || errors.Is(e, ErrNotFound) || errors.Is(e, ErrConflict) {
			return false, nil
		}
		return false, e
	}
	return validKnowledgeEvidence(r, edge.Evidence, scope), nil
}
