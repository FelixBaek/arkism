package memory

// Dream triples: the dream reads (entity, relation, entity) triples from approved memories that
// name at least two entities and writes the confident ones into the knowledge graph as auto
// relations (knowledge_graph_auto.go), each citing the memory it was read from. A triple below
// MEMORY_DREAM_TRIPLE_CONFIDENCE stays a proposal: the run report lists it as skipped
// (triple_needs_review) for a person, who can assert it. Triples come from the rules in
// dream_triples_rules.go, from the dream model when one is configured, and from person-approved
// causal links between memories that each name one entity. A run applies at most
// MEMORY_DREAM_TRIPLES of them; each is logged with its row, so undo removes it. An auto relation
// never replaces a person's assertion, and a memory is read again only once it changes.

import (
	"context"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	dreamTripleOp      = "relate"
	dreamRelationRows  = "relations" // dreamRow.Collection of a relation a run applied
	dreamTripleBatch   = 20          // memories one run reads
	dreamTriplesMax    = 200
	dreamTripleCausal  = 0.6 // a causal link says the memories are related, not how their entities are
	dreamTripleDefault = 20
)

// tripleRelations are the relations a triple may state (rules and model alike).
var tripleRelations = []string{"uses", "depends_on", "replaced_by", "caused_by", "part_of", "owned_by", "works_on", "located_in"}

// dreamTriple is one triple read from a memory: entity ids, the relation and how sure the reader is.
type dreamTriple struct {
	memory           Record
	source, target   string
	relation, origin string
	confidence       float64
}

// tripleNote is a memory the stage reads and the confirmed entities it mentions.
type tripleNote struct {
	memory   Record
	entities []*NamedEntity
}

// dreamTripleConfig reads MEMORY_DREAM_TRIPLES (0-200 applied per run, default 20; 0 turns the
// stage off) and MEMORY_DREAM_TRIPLE_CONFIDENCE (0.5-1, default 0.8) into set.
func dreamTripleConfig(set *dreamSettings) {
	set.triples, set.tripleMin = dreamTripleDefault, 0.8
	if n, err := strconv.Atoi(os.Getenv("MEMORY_DREAM_TRIPLES")); err == nil && n >= 0 && n <= dreamTriplesMax {
		set.triples = n
	}
	if f, err := strconv.ParseFloat(os.Getenv("MEMORY_DREAM_TRIPLE_CONFIDENCE"), 64); err == nil && f >= 0.5 && f <= 1 {
		set.tripleMin = f
	}
}

// triples is the dream stage.
func (d *dreamer) triples(ctx context.Context) error {
	if _, ok := d.s.Repo.(autoRelationStore); !ok || d.set.triples == 0 {
		return nil
	}
	names, err := d.s.entityStore()
	if err != nil || d.stop() || !d.allowed(ctx, "triples", "write:memory_relations") {
		return nil
	}
	notes, err := d.tripleNotes(ctx, names)
	if err != nil || len(notes) == 0 {
		return err
	}
	found, err := d.findTriples(ctx, notes)
	if err != nil {
		return err
	}
	applied := 0
	for _, n := range notes {
		if done, err := d.applyTriples(ctx, found[n.memory.ID], &applied); done || err != nil {
			return err
		}
		d.remember("triples/"+n.memory.ID, n.memory.Revision)
	}
	return nil
}

// applyTriples applies one memory's triples; done ends the stage (cap reached or out of time).
func (d *dreamer) applyTriples(ctx context.Context, triples []dreamTriple, applied *int) (bool, error) {
	for _, t := range triples {
		if *applied >= d.set.triples {
			d.hit("item_limit") // the rest waits for the next run
			return true, nil
		}
		if d.stop() {
			return true, nil
		}
		ok, err := d.applyTriple(ctx, t)
		if err != nil {
			return true, err
		}
		if ok {
			*applied++
		}
	}
	return false, nil
}

// tripleNotes lists the newest approved memories changed since the last run that name at least
// two confirmed entities, at most dreamTripleBatch.
func (d *dreamer) tripleNotes(ctx context.Context, names namedEntityStore) ([]tripleNote, error) {
	pool, err := d.dreamPool(ctx)
	if err != nil {
		return nil, err
	}
	g, err := loadEntityGraph(ctx, names, d.scope)
	if err != nil || g.truncated {
		return nil, err
	}
	named := map[string][]*NamedEntity{}
	for _, m := range g.mentions {
		if e := g.entities[m.EntityID]; m.Relation == relMentions && e != nil && !e.Deleted && !e.Proposed && !slices.Contains(named[m.MemoryID], e) {
			named[m.MemoryID] = append(named[m.MemoryID], e)
		}
	}
	out := []tripleNote{}
	for _, r := range pool {
		if len(out) == dreamTripleBatch {
			break
		}
		if len(named[r.ID]) >= 2 && r.ApprovedBy != "" && len(r.Sources) > 0 && d.touched(r) && !d.skipped("triples/"+r.ID, r.Revision) {
			out = append(out, tripleNote{memory: r, entities: named[r.ID]})
		}
	}
	return out, nil
}

// findTriples reads the notes' triples by rule, model and causal link, once each per memory,
// keeping the surest reading of a triple.
func (d *dreamer) findTriples(ctx context.Context, notes []tripleNote) (map[string][]dreamTriple, error) {
	all := []dreamTriple{}
	for _, n := range notes {
		all = append(all, ruleTriples(n)...)
	}
	all = append(all, d.modelTriples(ctx, notes)...)
	causal, err := d.causalTriples(ctx, notes)
	if err != nil {
		return nil, err
	}
	all = append(all, causal...)
	out, at := map[string][]dreamTriple{}, map[string]int{}
	for _, t := range all {
		key := t.memory.ID + "/" + t.source + "/" + t.relation + "/" + t.target
		if i, ok := at[key]; ok {
			if t.confidence > out[t.memory.ID][i].confidence {
				out[t.memory.ID][i] = t
			}
			continue
		}
		at[key] = len(out[t.memory.ID])
		out[t.memory.ID] = append(out[t.memory.ID], t)
	}
	return out, nil
}

// causalTriples: a person-approved causal link between two memories of the batch that each name
// exactly one entity, different ones, gives (effect entity, caused_by, cause entity) on the effect
// memory, at dreamTripleCausal: a proposal unless the threshold was lowered to it.
func (d *dreamer) causalTriples(ctx context.Context, notes []tripleNote) ([]dreamTriple, error) {
	rows, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, colMemoryRelations, statusActive, causalScanMax)
	if err != nil {
		return nil, err
	}
	only := map[string]tripleNote{}
	for _, n := range notes {
		only[n.memory.ID] = n
	}
	out := []dreamTriple{}
	for _, r := range rows {
		if !isCausal(r) {
			continue
		}
		cause, okC := only[r.Relations[0].ID]
		effect, okE := only[r.Relations[1].ID]
		if okC && okE && len(cause.entities) == 1 && len(effect.entities) == 1 && cause.entities[0].ID != effect.entities[0].ID {
			out = append(out, dreamTriple{memory: effect.memory, source: effect.entities[0].ID, relation: "caused_by", target: cause.entities[0].ID, origin: "causal", confidence: dreamTripleCausal})
		}
	}
	return out, nil
}

// applyTriple writes one confident triple, or leaves an unsure one for a person; true when it
// wrote a new relation. The memory is checked again in the writing transaction.
func (d *dreamer) applyTriple(ctx context.Context, t dreamTriple) (bool, error) {
	now := time.Now().UTC()
	rel := KnowledgeRelation{KnowledgeRelationInput: KnowledgeRelationInput{Scope: d.scope, Source: GraphEntity{Kind: namedEntityKind, ID: t.source}, Target: GraphEntity{Kind: namedEntityKind, ID: t.target},
		Relation: t.relation, Evidence: Ref{Collection: colMemories, ID: t.memory.ID, Revision: t.memory.Revision}}, AssertedBy: d.principal, Provenance: relationProvenanceAuto,
		Weight: math.Round(t.confidence*100) / 100, ValidFrom: &now, dreamRun: d.runID}
	key := relationRowID(rel)
	if !validAutoRelation(rel) {
		return false, nil
	}
	if t.confidence < d.set.tripleMin {
		d.skip("triple/"+key, t.memory.Revision, "triple_needs_review", t.confidence)
		return false, nil
	}
	c := DreamChange{Op: dreamTripleOp, Target: key, Reason: "triple_" + t.origin, Confidence: t.confidence, After: statusActive}
	rows := []dreamRow{{Collection: dreamRelationRows, ID: key}}
	inserted := false
	err := d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		store, ok := tx.(autoRelationStore)
		if !ok {
			return ErrUnavailable
		}
		checked := searchReadTx{Tx: tx}
		cur, e := checked.Get(ctx, colMemories, d.scope, t.memory.ID)
		if e != nil {
			return e
		}
		if !validKnowledgeEvidence(cur, rel.Evidence, d.scope) {
			return ErrConflict
		}
		if e = checkSources(ctx, checked, cur); e != nil {
			return e
		}
		if inserted, e = store.PutAutoKnowledgeRelation(ctx, rel); e != nil || !inserted {
			return e
		}
		return d.logInTx(ctx, tx, &c, rows)
	})
	if changed(err) {
		d.skip("triple/"+key, t.memory.Revision, "memory_changed", t.confidence)
		return false, nil
	}
	if err != nil || !inserted {
		return false, err
	}
	d.logged(c)
	return true, nil
}

// undoDreamRelation removes the auto relation a run applied, while it is still that run's.
func undoDreamRelation(ctx context.Context, tx Tx, scope Scope, runID string, row dreamRow, principal string) error {
	store, ok := tx.(autoRelationStore)
	if !ok {
		return ErrConflict
	}
	if err := store.DeleteAutoKnowledgeRelation(ctx, scope, row.ID, runID); err != nil {
		return err
	}
	return audit(ctx, tx, scope, principal, "dream:undo:relation", row.ID)
}

// entityNamed finds the note's entity a name stands for: its name or an alias, case aside.
func (n tripleNote) entityNamed(name string) *NamedEntity {
	name = strings.ToLower(normalizeEntityName(name))
	for _, e := range n.entities {
		if strings.ToLower(e.Name) == name || slices.ContainsFunc(e.Aliases, func(a string) bool { return strings.ToLower(a) == name }) {
			return e
		}
	}
	return nil
}
