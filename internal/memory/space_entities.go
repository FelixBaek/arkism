package memory

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Named entities in a space bundle (section "entities"). A line carries what a
// person can see and edit on an entity: its name, type and aliases. Mention
// edges are not carried: the imported memories state their entity names and
// link again when they are approved. An entity is exported only when a person
// confirmed it (model proposals and tombstones stay home) and only when it has
// no mention or at least one mention by a memory the bundle may carry, so a
// name known only from private or erased memories does not leave.

// SpaceBundleEntity is one named entity of a space bundle.
type SpaceBundleEntity struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Aliases []string `json:"aliases,omitempty"`
}

func (s *Service) emitSpaceEntities(ctx context.Context, scope Scope, now time.Time, emit func(spaceBundleLine) error, report *SpaceReport) error {
	store, err := s.entityStore()
	if err != nil {
		report.skip(spaceSectionEntities, "not_supported", 1)
		return nil
	}
	g, err := loadEntityGraph(ctx, store, scope)
	if err != nil {
		return err
	}
	if g.truncated {
		report.skip(spaceSectionEntities, "too_many", 1)
	}
	carry := entityCarry{s: s, ctx: ctx, scope: scope, now: now, mentioned: map[string][]string{}, carried: map[string]bool{}}
	for _, m := range g.mentions {
		if m.Relation == relMentions {
			carry.mentioned[m.EntityID] = append(carry.mentioned[m.EntityID], m.MemoryID)
		}
	}
	for _, e := range sortedEntities(g) {
		skip, err := carry.skip(e)
		if err != nil {
			return err
		}
		if skip != "" {
			report.skip(spaceSectionEntities, skip, 1)
			continue
		}
		if err = emit(spaceBundleLine{Section: spaceSectionEntities, Entity: &SpaceBundleEntity{Name: e.Name, Type: e.Type, Aliases: slices.Clone(e.Aliases)}}); err != nil {
			return err
		}
	}
	return nil
}

func sortedEntities(g *entityGraph) []*NamedEntity {
	ents := make([]*NamedEntity, 0, len(g.entities))
	for _, e := range g.entities {
		ents = append(ents, e)
	}
	slices.SortFunc(ents, func(a, b *NamedEntity) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Type, b.Type), cmp.Compare(a.ID, b.ID))
	})
	return ents
}

// entityCarry decides whether an entity may leave in a bundle.
type entityCarry struct {
	s         *Service
	ctx       context.Context
	scope     Scope
	now       time.Time
	mentioned map[string][]string // entity id -> ids of the memories that mention it
	carried   map[string]bool     // memory id -> the bundle may carry it
}

// skip is the report reason for leaving e out, or "" when it is exported.
func (c *entityCarry) skip(e *NamedEntity) (string, error) {
	if e.Deleted || e.Proposed {
		return "inactive", nil
	}
	if !safeTransfer(structuredText(append([]string{e.Name}, e.Aliases...))) {
		return "privacy_excluded", nil
	}
	if len(c.mentioned[e.ID]) == 0 {
		return "", nil
	}
	for _, id := range c.mentioned[e.ID] {
		if ok, err := c.memoryCarried(id); err != nil || ok {
			return "", err
		}
	}
	return "privacy_excluded", nil
}

func (c *entityCarry) memoryCarried(id string) (bool, error) {
	if ok, seen := c.carried[id]; seen {
		return ok, nil
	}
	r, err := c.s.Repo.Get(c.ctx, colMemories, c.scope, id)
	if errors.Is(err, ErrNotFound) {
		c.carried[id] = false
		return false, nil
	}
	if err != nil {
		return false, err
	}
	c.carried[id] = spaceRecordSkip(colMemories, r, c.now) == ""
	return c.carried[id], nil
}

// importSpaceEntity stores one bundle entity as a person's entity of the space: an
// entity the space already resolves the name to gets the missing aliases (and a
// specific type in place of concept); otherwise a new confirmed entity is made. A
// name a person deleted here stays deleted. Labels come back from the space's
// label settings, so label lines are skipped.
func (s *Service) importSpaceEntity(ctx context.Context, token string, scope Scope, in SpaceBundleEntity, report *SpaceReport) {
	name := normalizeEntityName(in.Name)
	aliases := importedAliases(name, in.Aliases)
	if skip := importedEntitySkip(name, in.Type, aliases); skip != "" {
		report.skip(spaceSectionEntities, skip, 1)
		return
	}
	if cfg, err := s.spaceSettings(ctx, scope); err == nil && !cfg.entityTypeAllowed(in.Type) {
		in.Type = entityTypeConcept
	}
	created := false
	err := s.editEntities(ctx, token, scope, "", "import:entities", func(store namedEntityStore, g *entityGraph, actor string, now time.Time) error {
		e, deleted := g.resolve(name, in.Type)
		if deleted {
			return errSpaceEntityDeleted
		}
		if e == nil {
			created = true
			return putImportedEntity(ctx, store, g, scope, NamedEntity{ID: ID(), Name: name, Type: in.Type, Aliases: aliases, EditedBy: actor, CreatedAt: now, UpdatedAt: now})
		}
		return mergeImportedEntity(ctx, store, g, scope, *e, in.Type, aliases, actor, now)
	})
	switch {
	case errors.Is(err, errSpaceEntityDeleted):
		report.skip(spaceSectionEntities, "deleted_here", 1)
	case err != nil:
		report.skip(spaceSectionEntities, captureErrorCode(err), 1)
	case created:
		report.Imported++
	default:
		report.Merged++
	}
}

// importedAliases: the bundle aliases, normalized, valid, without the name and without repeats.
func importedAliases(name string, in []string) []string {
	aliases := []string{}
	for _, a := range in {
		a = normalizeEntityName(a)
		if validEntityName(a) && !strings.EqualFold(a, name) && !slices.ContainsFunc(aliases, func(x string) bool { return strings.EqualFold(x, a) }) {
			aliases = append(aliases, a)
		}
	}
	return aliases
}

func importedEntitySkip(name, typ string, aliases []string) string {
	switch {
	case typ == entityTypeLabel:
		return "label"
	case !validEntityName(name) || !entityTypePattern.MatchString(typ) || len(aliases) > entityMaxAliases || !safeTransfer(structuredText(append([]string{name}, aliases...))):
		return "invalid"
	}
	return ""
}

func putImportedEntity(ctx context.Context, store namedEntityStore, g *entityGraph, scope Scope, next NamedEntity) error {
	next.Keys = entityKeys(next)
	if keyTaken(g, next) {
		return ErrConflict
	}
	return store.PutNamedEntity(ctx, scope, next)
}

// mergeImportedEntity adds the missing aliases to the entity the name resolves to, and a
// specific type in place of concept.
func mergeImportedEntity(ctx context.Context, store namedEntityStore, g *entityGraph, scope Scope, e NamedEntity, typ string, aliases []string, actor string, now time.Time) error {
	next := patchedEntity(e, EntityPatchInput{AddAliases: aliases})
	if next.Type == entityTypeConcept && typ != entityTypeConcept {
		next.Type = typ
	}
	if len(next.Aliases) > entityMaxAliases || keyTaken(g, next) {
		return ErrConflict
	}
	if next.Type == e.Type && slices.Equal(next.Aliases, e.Aliases) {
		return nil
	}
	next.EditedBy, next.UpdatedAt = actor, now
	return store.PutNamedEntity(ctx, scope, next)
}

var errSpaceEntityDeleted = errors.New("entity deleted in this space")
