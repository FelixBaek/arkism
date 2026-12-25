package memory

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Graph relations are explicit human assertions supported by approved memory,
// not inferred facts. Opaque node IDs avoid copying names into a second store: a request may name a
// named_entity by its name, which is looked up and never stored here. A relation stored before that
// lookup existed may still hold the name itself as the id; joinedGraph reads it.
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
	// KnowledgeRelations is the relations that have the entity at either end, those it is the source of first.
	KnowledgeRelations(context.Context, Scope, GraphEntity, int) ([]KnowledgeRelation, error)
}

// otherEnd is the entity a relation leads to from node, which is one of its ends.
func (r KnowledgeRelation) otherEnd(node GraphEntity) GraphEntity {
	if r.Source == node {
		return r.Target
	}
	return r.Source
}

// graphKindStore tells whether any relation of a scope has an end of this kind.
type graphKindStore interface {
	HasGraphKind(ctx context.Context, scope Scope, kind string) (bool, error)
}

// graphNameStore lists the named_entity ends of a scope's relations that are no named entity's id.
type graphNameStore interface {
	StoredGraphNames(ctx context.Context, scope Scope) ([]string, error)
}

var graphLabel = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var graphID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func validGraphEntity(e GraphEntity) bool {
	return graphLabel.MatchString(e.Kind) && graphID.MatchString(e.ID) && !containsSecret(e.ID)
}

// graphEntityRules are the rules for an end of a relation as a request gives it; a named entity
// may also be given by its name (namedNode).
func graphEntityRules(field string, e GraphEntity) []fieldRule {
	named := e.Kind == namedEntityKind && validEntityName(e.ID) && !strings.ContainsFunc(e.ID, unicode.IsControl)
	return []fieldRule{
		{graphLabel.MatchString(e.Kind), field + ".kind", "1 to 64 of a-z, 0-9 and _, starting with a letter; named_entity for a name that memories mention"},
		{graphID.MatchString(e.ID) || named, field + ".id", "1 to 128 of A-Z, a-z, 0-9, _ and -; only kind named_entity also takes a name, in any language"},
		noSecretRule(field+".id", e.ID),
	}
}

func validKnowledgeEvidence(r Record, ref Ref, scope Scope) bool {
	return r.Scope == scope && r.ID == ref.ID && r.Revision == ref.Revision && live(r) && !r.ContentErased && r.ApprovedBy != "" && len(r.Sources) > 0
}

// knowledgeRelationInputError is nil for a well-formed relation, else ErrInvalid naming the field.
func knowledgeRelationInputError(in KnowledgeRelationInput) error {
	return checkFields(slices.Concat([]fieldRule{scopeRule(in.Scope)}, graphEntityRules("source", in.Source), graphEntityRules("target", in.Target), []fieldRule{
		differentEndsRule(in),
		{graphLabel.MatchString(in.Relation), "relation", "1 to 64 of a-z, 0-9 and _, starting with a letter"},
		{in.Evidence.Collection == colMemories && validRunLabel(in.Evidence.ID, 256) && in.Evidence.Revision >= 1, "evidence", "collection memories, id and revision (the memory's current revision, 1 or more) are required"},
	})...)
}

func differentEndsRule(in KnowledgeRelationInput) fieldRule {
	return fieldRule{in.Source != in.Target, "target", "must differ from source"}
}

// namedNode is the named entity an end of a relation means: by its id, or by its exact name or
// alias. Any other kind is returned as given.
func (s *Service) namedNode(ctx context.Context, token string, scope Scope, field string, e GraphEntity) (GraphEntity, error) {
	if e.Kind != namedEntityKind {
		return e, nil
	}
	v, err := s.entityReader(ctx, token, scope, "")
	if (errors.Is(err, ErrDenied) || errors.Is(err, ErrUnavailable)) && graphID.MatchString(e.ID) {
		return e, nil // a caller that may not read the names can still use an id
	}
	if err != nil || v.entity(e.ID) != nil {
		return e, err
	}
	ids := v.idsNamed(e.ID)
	switch len(ids) {
	case 0:
		return e, invalidf("%s.id: no named entity has this id, name or alias; GET /v1/entities (browse_memory entities) lists them", field)
	case 1:
		e.ID = ids[0]
		return e, nil
	}
	return e, invalidf("%s.id: more than one named entity has this name; send the id: %s", field, orList(ids))
}

// idsNamed are the ids of the entities the caller may see that have this exact name or alias.
func (v *entityView) idsNamed(name string) []string {
	ids := []string{}
	for _, c := range v.g.byKey[entityKey(name)] {
		if v.entity(c.ID) != nil && !slices.Contains(ids, c.ID) {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// joinedGraph reads relations with every end stored as a name moved to the one entity of that name, so
// relations recorded by name and by id meet in one node.
type joinedGraph struct {
	knowledgeGraphStore
	ids map[string]string // stored name to entity id
}

// joinedGraph finds the names stored in the scope's relations. One that no entity, or more than one,
// has stays a node of its own; so do all of them for a caller that may not read names.
func (s *Service) joinedGraph(ctx context.Context, token string, scope Scope) (joinedGraph, error) {
	relations, ok := s.Repo.(knowledgeGraphStore)
	if !ok {
		return joinedGraph{}, ErrUnavailable
	}
	graph := joinedGraph{relations, map[string]string{}}
	store, ok := s.Repo.(graphNameStore)
	if !ok {
		return graph, nil
	}
	names, err := store.StoredGraphNames(ctx, scope)
	if err != nil || len(names) == 0 {
		return graph, err
	}
	v, err := s.entityReader(ctx, token, scope, "")
	if errors.Is(err, ErrDenied) {
		return graph, nil
	}
	if err != nil {
		return graph, err
	}
	for _, name := range names {
		if ids := v.idsNamed(name); len(ids) == 1 {
			graph.ids[name] = ids[0]
		}
	}
	return graph, nil
}

func (g joinedGraph) node(e GraphEntity) GraphEntity {
	if id := g.ids[e.ID]; id != "" && e.Kind == namedEntityKind {
		e.ID = id
	}
	return e
}

// KnowledgeRelations is the node's relations and those of every name stored for it, each once.
func (g joinedGraph) KnowledgeRelations(ctx context.Context, scope Scope, node GraphEntity, limit int) ([]KnowledgeRelation, error) {
	nodes := []GraphEntity{node}
	for _, name := range slices.Sorted(maps.Keys(g.ids)) {
		if stored := (GraphEntity{namedEntityKind, name}); g.node(stored) == node {
			nodes = append(nodes, stored)
		}
	}
	out, seen := []KnowledgeRelation{}, map[KnowledgeRelationInput]bool{}
	for _, n := range nodes {
		edges, err := g.knowledgeGraphStore.KnowledgeRelations(ctx, scope, n, limit)
		if err != nil {
			return nil, err
		}
		for _, edge := range edges {
			edge.Source, edge.Target = g.node(edge.Source), g.node(edge.Target)
			if len(out) < limit && !seen[edge.KnowledgeRelationInput] {
				seen[edge.KnowledgeRelationInput] = true
				out = append(out, edge)
			}
		}
	}
	return out, nil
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
	if in.Source, err = s.namedNode(ctx, token, in.Scope, "source", in.Source); err != nil {
		return out, err
	}
	if in.Target, err = s.namedNode(ctx, token, in.Scope, "target", in.Target); err != nil {
		return out, err
	}
	if err = checkFields(differentEndsRule(in)); err != nil {
		return out, err
	}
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

// Expansion follows relations from either end (what an entity uses, and what uses it), breadth-first
// and bounded to three hops (two by default) and fifty returned edges; each edge keeps its source and
// target. It follows only relations valid now. The store reads the candidate subgraph in
// one pass (a recursive query on Postgres, knowledge_graph_walk.go) under a hard scan bound that is
// independent of the authorized result count; the walk below then rechecks each edge's evidence,
// so a denied node cannot become a bridge into otherwise accessible parts of the graph.
func (s *Service) ExpandKnowledgeGraph(ctx context.Context, token string, in KnowledgeGraphInput) (KnowledgeGraphResult, error) {
	in.MaxDepth, in.Limit = cmp.Or(in.MaxDepth, knowledgeGraphDefaultDepth), cmp.Or(in.Limit, 20)
	if err := knowledgeGraphInputError(in); err != nil {
		return KnowledgeGraphResult{}, err
	}
	actor, err := s.authorize(ctx, token, "read:memory_relations", in.Scope, "", structuredText(in))
	if err != nil {
		return KnowledgeGraphResult{}, err
	}
	ctx = context.WithValue(ctx, requestActorKey{}, actor)
	graph, err := s.joinedGraph(ctx, token, in.Scope)
	if err != nil {
		return KnowledgeGraphResult{}, err
	}
	in.Start = graph.node(in.Start)
	out, err := s.readKnowledgeGraph(ctx, token, graph, in)
	if err == nil && len(out.Items) == 0 {
		// Nothing is related to it: the caller may have given a name, or something that is no entity.
		given := in.Start
		if in.Start, err = s.knownGraphStart(ctx, token, in); err == nil && in.Start != given {
			out, err = s.readKnowledgeGraph(ctx, token, graph, in)
		}
	}
	if err != nil {
		return KnowledgeGraphResult{}, err
	}
	return s.fenceKnowledgeGraph(ctx, token, actor, in, out)
}

// knownGraphStart is the start the caller means, or ErrInvalid saying what to send instead. An
// entity or kind that has relations, none of which this caller may see here, is a known start.
func (s *Service) knownGraphStart(ctx context.Context, token string, in KnowledgeGraphInput) (GraphEntity, error) {
	if in.Start.Kind == namedEntityKind {
		return s.namedNode(ctx, token, in.Scope, "start", in.Start)
	}
	store, ok := s.Repo.(graphKindStore)
	if !ok {
		return in.Start, nil
	}
	known, err := store.HasGraphKind(ctx, in.Scope, in.Start.Kind)
	if err == nil && !known {
		err = invalidf("start.kind: no relation here uses this kind; use named_entity with an id or name from GET /v1/entities (browse_memory entities)")
	}
	return in.Start, err
}

// readKnowledgeGraph reads the relations around in.Start that the caller may see.
func (s *Service) readKnowledgeGraph(ctx context.Context, token string, graph joinedGraph, in KnowledgeGraphInput) (KnowledgeGraphResult, error) {
	out := KnowledgeGraphResult{Items: []KnowledgeRelation{}, Authority: AuthorityDataOnly}
	store := graph.knowledgeGraphStore
	if len(graph.ids) > 0 {
		store = graph // read node by node: the store's own walk knows no names
	}
	edges, truncated, err := knowledgeSubgraph(ctx, store, in, time.Now())
	if err != nil {
		return out, err
	}
	out.Truncated = truncated
	err = s.walkKnowledgeSubgraph(ctx, token, in, edges, &out)
	return out, err
}

// walkKnowledgeSubgraph visits the subgraph breadth-first from in.Start, keeping each edge whose
// evidence the caller can read; a node is expanded only once it was reached over such an edge.
func (s *Service) walkKnowledgeSubgraph(ctx context.Context, token string, in KnowledgeGraphInput, edges []KnowledgeRelation, out *KnowledgeGraphResult) error {
	next, seen := knowledgeAdjacency(edges), map[KnowledgeRelationInput]bool{}
	return walkFrontier(in.Start, in.MaxDepth, func(node GraphEntity) ([]GraphEntity, bool, error) {
		return s.keepKnowledgeEdges(ctx, token, in, next[node], node, seen, out)
	})
}

// keepKnowledgeEdges adds a node's edges whose evidence the caller can read; done once the limit is
// reached. seen holds the edges already looked at from their other end.
func (s *Service) keepKnowledgeEdges(ctx context.Context, token string, in KnowledgeGraphInput, edges []KnowledgeRelation, node GraphEntity, seen map[KnowledgeRelationInput]bool, out *KnowledgeGraphResult) ([]GraphEntity, bool, error) {
	reached := []GraphEntity{}
	for _, edge := range edges {
		if seen[edge.KnowledgeRelationInput] || !knowledgeEdgeCandidate(edge, in.Scope, node) {
			continue
		}
		seen[edge.KnowledgeRelationInput] = true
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
		reached = append(reached, edge.otherEnd(node))
	}
	return reached, false, nil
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

func knowledgeGraphInputError(in KnowledgeGraphInput) error {
	return checkFields(slices.Concat([]fieldRule{scopeRule(in.Scope)}, graphEntityRules("start", in.Start), []fieldRule{
		rangeRule("max_depth", in.MaxDepth, 1, knowledgeGraphMaxDepth), rangeRule("limit", in.Limit, 1, 50),
	})...)
}
func knowledgeEdgeCandidate(edge KnowledgeRelation, scope Scope, node GraphEntity) bool {
	return edge.Scope == scope && (edge.Source == node || edge.Target == node) && validGraphEntity(edge.otherEnd(node)) && edge.Evidence.Collection == colMemories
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
