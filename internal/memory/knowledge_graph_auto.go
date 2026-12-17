package memory

import (
	"context"
	"strings"
)

// Auto relations: graph relations the dream applied from an approved memory (dream_triples.go),
// told apart from a person's assertions by their provenance. One never replaces a person's
// assertion, a person's assertion replaces one, and the dream run's undo removes it.

const relationProvenanceAuto = "auto"

// autoRelationStore writes and removes auto relations; a store without it gets no dream triples.
type autoRelationStore interface {
	// PutAutoKnowledgeRelation stores the relation unless the same one is stored already (false).
	PutAutoKnowledgeRelation(context.Context, KnowledgeRelation) (bool, error)
	// DeleteAutoKnowledgeRelation removes the auto relation key (relationRowID) run applied;
	// ErrConflict when it is gone or a person asserted it since.
	DeleteAutoKnowledgeRelation(ctx context.Context, scope Scope, key, run string) error
}

func validAutoRelation(in KnowledgeRelation) bool {
	return in.Provenance == relationProvenanceAuto && in.dreamRun != "" && in.Weight > 0 && in.Weight <= 1 &&
		validGraphEntity(in.Source) && validGraphEntity(in.Target) && in.Source != in.Target && graphLabel.MatchString(in.Relation) && in.Evidence.Collection == colMemories
}

// relationRowID names a relation in a dream report: its ends and relation, opaque ids only (no
// kind, id or label may hold a slash). parseRelationRowID reads it back.
func relationRowID(in KnowledgeRelation) string {
	return strings.Join([]string{in.Source.Kind, in.Source.ID, in.Relation, in.Target.Kind, in.Target.ID}, "/")
}

func parseRelationRowID(key string) (KnowledgeRelation, bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 5 {
		return KnowledgeRelation{}, false
	}
	var out KnowledgeRelation
	out.Source, out.Relation, out.Target = GraphEntity{Kind: parts[0], ID: parts[1]}, parts[2], GraphEntity{Kind: parts[3], ID: parts[4]}
	ok := validGraphEntity(out.Source) && validGraphEntity(out.Target) && graphLabel.MatchString(out.Relation)
	return out, ok
}
