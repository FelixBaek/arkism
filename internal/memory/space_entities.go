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
	mentioned := map[string][]string{}
	for _, m := range g.mentions {
		if m.Relation == relMentions {
			mentioned[m.EntityID] = append(mentioned[m.EntityID], m.MemoryID)
		}
	}
	carried := map[string]bool{}
	memoryCarried := func(id string) (bool, error) {
		if ok, seen := carried[id]; seen {
			return ok, nil
		}
		r, err := s.Repo.Get(ctx, colMemories, scope, id)
		if errors.Is(err, ErrNotFound) {
			carried[id] = false
			return false, nil
		}
		if err != nil {
			return false, err
		}
		carried[id] = spaceRecordSkip(colMemories, r, now) == ""
		return carried[id], nil
	}
	ents := make([]*NamedEntity, 0, len(g.entities))
	for _, e := range g.entities {
		ents = append(ents, e)
	}
	slices.SortFunc(ents, func(a, b *NamedEntity) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Type, b.Type), cmp.Compare(a.ID, b.ID))
	})
	for _, e := range ents {
		if e.Deleted || e.Proposed {
			report.skip(spaceSectionEntities, "inactive", 1)
			continue
		}
		if !safeTransfer(structuredText(append([]string{e.Name}, e.Aliases...))) {
			report.skip(spaceSectionEntities, "privacy_excluded", 1)
			continue
		}
		ok := len(mentioned[e.ID]) == 0
		for _, id := range mentioned[e.ID] {
			if ok, err = memoryCarried(id); err != nil {
				return err
			} else if ok {
				break
			}
		}
		if !ok {
			report.skip(spaceSectionEntities, "privacy_excluded", 1)
			continue
		}
		if err = emit(spaceBundleLine{Section: spaceSectionEntities, Entity: &SpaceBundleEntity{Name: e.Name, Type: e.Type, Aliases: slices.Clone(e.Aliases)}}); err != nil {
			return err
		}
	}
	return nil
}

// importSpaceEntity stores one bundle entity as a person's entity of the space: an
// entity the space already resolves the name to gets the missing aliases (and a
// specific type in place of concept); otherwise a new confirmed entity is made. A
// name a person deleted here stays deleted. Labels come back from the space's
// label settings, so label lines are skipped.
func (s *Service) importSpaceEntity(ctx context.Context, token string, scope Scope, in SpaceBundleEntity, report *SpaceReport) {
	name := normalizeEntityName(in.Name)
	aliases := []string{}
	for _, a := range in.Aliases {
		if a = normalizeEntityName(a); validEntityName(a) && !strings.EqualFold(a, name) && !slices.ContainsFunc(aliases, func(x string) bool { return strings.EqualFold(x, a) }) {
			aliases = append(aliases, a)
		}
	}
	switch {
	case in.Type == entityTypeLabel:
		report.skip(spaceSectionEntities, "label", 1)
		return
	case !validEntityName(name) || !entityTypePattern.MatchString(in.Type) || len(aliases) > entityMaxAliases || !safeTransfer(structuredText(append([]string{name}, aliases...))):
		report.skip(spaceSectionEntities, "invalid", 1)
		return
	}
	if cfg, err := s.spaceSettings(ctx, scope); err == nil && !cfg.entityTypeAllowed(in.Type) {
		in.Type = entityTypeConcept
	}
	created, merged := false, false
	err := s.editEntities(ctx, token, scope, "", "import:entities", func(store namedEntityStore, g *entityGraph, actor string, now time.Time) error {
		e, deleted := g.resolve(name, in.Type)
		if deleted {
			return errSpaceEntityDeleted
		}
		if e == nil {
			next := NamedEntity{ID: ID(), Name: name, Type: in.Type, Aliases: aliases, EditedBy: actor, CreatedAt: now, UpdatedAt: now}
			next.Keys = entityKeys(next)
			if keyTaken(g, next) {
				return ErrConflict
			}
			created = true
			return store.PutNamedEntity(ctx, scope, next)
		}
		next := patchedEntity(*e, EntityPatchInput{AddAliases: aliases})
		if next.Type == entityTypeConcept && in.Type != entityTypeConcept {
			next.Type = in.Type
		}
		if len(next.Aliases) > entityMaxAliases || keyTaken(g, next) {
			return ErrConflict
		}
		merged = true
		if next.Type == e.Type && slices.Equal(next.Aliases, e.Aliases) {
			return nil
		}
		next.EditedBy, next.UpdatedAt = actor, now
		return store.PutNamedEntity(ctx, scope, next)
	})
	switch {
	case errors.Is(err, errSpaceEntityDeleted):
		report.skip(spaceSectionEntities, "deleted_here", 1)
	case err != nil:
		report.skip(spaceSectionEntities, captureErrorCode(err), 1)
	case created:
		report.Imported++
	case merged:
		report.Merged++
	}
}

var errSpaceEntityDeleted = errors.New("entity deleted in this space")
