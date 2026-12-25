package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// A person wrote a skill from approved memories. It is imported like any text of theirs: the first
// version of a skill is active, new content waits as a candidate. Both records name those
// memories, so permanently deleting one of them also reaches the copied text.
const memorySkillKind = "memory_skill_draft"
const memorySkillSourceKind = "memory_skill_source"

const maxSkillMemories = 16

// derivedSkillKind: the version or source text was made from other records, which its relations name.
func derivedSkillKind(kind string) bool {
	return slices.Contains([]string{proposedSkillKind, proposedSkillSourceKind, memorySkillKind, memorySkillSourceKind}, kind)
}

// personSkillKind: a person imported the version, so it needs no evaluation while it is their first one.
func personSkillKind(kind string) bool {
	return kind == importedSkillBaselineKind || kind == memorySkillKind
}

func checkSkillMemories(in ImportSkillInput, proposed bool) error {
	if in.Memories == nil {
		return nil
	}
	if proposed {
		return invalidf("memories: a proposal names lessons, not memories")
	}
	if len(in.Memories) < 1 || len(in.Memories) > maxSkillMemories {
		return invalidf("memories: name 1 to %d memories", maxSkillMemories)
	}
	if in.repairBase != "" {
		return invalidf("memories: a bundle repair cannot name memories")
	}
	for i, ref := range in.Memories {
		if ref.Collection != colMemories || !validRunLabel(ref.ID, 256) || ref.Revision < 1 {
			return invalidf("memories: each entry needs collection %q, an id and a revision", colMemories)
		}
		if slices.ContainsFunc(in.Memories[:i], func(r Ref) bool { return r.ID == ref.ID }) {
			return invalidf("memories: each memory may be named once")
		}
	}
	return nil
}

func sortedSkillMemories(refs []Ref) []Ref {
	refs = slices.Clone(refs)
	slices.SortFunc(refs, func(a, b Ref) int { return strings.Compare(a.ID, b.ID) })
	return refs
}

// skillMemoryEvidence reads the named memories: each must be active, unchanged and in the skill's own space.
func skillMemoryEvidence(ctx context.Context, tx Tx, scope Scope, memories []Ref) (skillLessonEvidence, error) {
	out := skillLessonEvidence{Sensitivity: "internal"}
	for _, ref := range memories {
		row, err := tx.Get(ctx, colMemories, scope, ref.ID)
		if err != nil {
			return out, err
		}
		if row.Revision != ref.Revision {
			return out, revisionConflict(ref.Revision, row.Revision)
		}
		if row.Scope != scope || !live(row) || row.ContentErased || row.ConflictID != "" {
			return out, reasonError{ErrConflict, "memory_not_active"}
		}
		if err = checkSources(ctx, tx, row); err != nil {
			return out, err
		}
		row.Relations = nil // only the memory's own text is copied
		mergeLessonEvidence(&out, ref, row)
	}
	// Reserve one source for the SKILL.md itself.
	if len(out.Sources) > 63 {
		return out, invalidf("memories: together they cite more than 63 sources")
	}
	return out, nil
}

// authorizeSkillMemories asks for read access to every memory before reading it, then to its sources.
func (s *Service) authorizeSkillMemories(ctx context.Context, token string, in ImportSkillInput, decision Decision) (skillLessonEvidence, error) {
	read := func(col, id string) error {
		d, e := s.authorize(ctx, token, "read:"+col, in.Scope, id, "")
		if e == nil && (d.PrincipalID != decision.PrincipalID || d.Role != decision.Role) {
			return ErrDenied
		}
		return e
	}
	for _, ref := range in.Memories {
		if e := read(colMemories, ref.ID); e != nil {
			return skillLessonEvidence{}, e
		}
	}
	evidence, err := skillMemoryEvidence(ctx, s.Repo, in.Scope, in.Memories)
	if err != nil {
		return evidence, err
	}
	for _, ref := range evidence.Sources {
		if err = read("sources", ref.SourceID); err != nil {
			return evidence, err
		}
	}
	return evidence, nil
}

func applyMemoryEvidence(source, version *Record, evidence skillLessonEvidence) {
	sensitivity := evidence.Sensitivity
	if sensitivityRank(source.Sensitivity) > sensitivityRank(sensitivity) {
		sensitivity = source.Sensitivity
	}
	source.Kind, version.Kind = memorySkillSourceKind, memorySkillKind
	source.Sensitivity, version.Sensitivity = sensitivity, sensitivity
	source.Relations, version.Relations = evidence.Relations, evidence.Relations
	source.Sources = append(source.Sources, evidence.Sources...)
	version.Sources = source.Sources
}

// checkMemoryEvidence repeats the check inside the write, so a memory cannot be deleted in between.
func checkMemoryEvidence(ctx context.Context, tx Tx, in ImportSkillInput, evidence skillLessonEvidence) error {
	if len(in.Memories) == 0 {
		return nil
	}
	for _, ref := range in.Memories {
		if e := tx.FenceRelationMember(ctx, in.Scope, ref.Collection, ref.ID); e != nil {
			return e
		}
	}
	current, e := skillMemoryEvidence(ctx, tx, in.Scope, in.Memories)
	if e != nil {
		return e
	}
	if structuredText(current) != structuredText(evidence) {
		return ErrConflict
	}
	return nil
}

// checkAppliedSkillMemories: a person approved the text of an applied version, so a later edit of a
// memory does not stop the skill. A memory that is gone or quarantined does.
func checkAppliedSkillMemories(ctx context.Context, tx Tx, r Record) error {
	fenced, searching := tx.(searchReadTx)
	if searching {
		tx = fenced.Tx // its fence accepts only live rows, but an expired memory does not stop the skill
	}
	for _, ref := range r.Relations {
		if searching && ref.Collection == colMemories {
			if e := tx.FenceRelationMember(ctx, r.Scope, ref.Collection, ref.ID); e != nil {
				return e
			}
		}
		v, e := tx.Get(ctx, ref.Collection, r.Scope, ref.ID)
		if e != nil && !errors.Is(e, ErrNotFound) {
			return e
		}
		if e != nil || ref.Collection != colMemories || v.Revision < ref.Revision || v.PrivacyQuarantined || v.ContentErased {
			return ErrConflict
		}
	}
	return nil
}

// staleSkillVersion: a changed memory outdates every lesson draft that names it, but a version made
// from memories only while it is not the active one.
func staleSkillVersion(r Record, memoryID string) bool {
	return (r.Kind == proposedSkillKind || r.Kind == memorySkillKind && r.Status != statusActive) && namesMemory(r.Relations, memoryID)
}
