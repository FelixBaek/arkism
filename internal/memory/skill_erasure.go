package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Erasing one memory or source takes the skill versions that name it, and the other versions of
// those skills that still carry its text. The rest of a skill is the person's own text and stays.

// skillVersionFile is the id of the source holding an imported or analyzed version's own SKILL.md.
func skillVersionFile(versionID string) string { return "source-" + versionID }

func walkSkillVersions(ctx context.Context, tx Tx, scope Scope, skillID string, visit func(Record) error) error {
	for after := ""; ; {
		rows, e := tx.SkillVersionsAfter(ctx, scope, skillID, after, 100)
		if e != nil {
			return e
		}
		for _, r := range rows {
			after = r.ID
			if e = visit(r); e != nil {
				return e
			}
		}
		if len(rows) < 100 {
			return nil
		}
	}
}

// eraseSkillVersion deletes one version. Its skill keeps the others but never switches to one of
// them by itself; a skill left with no version goes too. It reports whether the skill was deleted.
func eraseSkillVersion(ctx context.Context, tx Tx, scope Scope, version Record) (bool, error) {
	if e := tx.Delete(ctx, colSkillVersions, scope, version.ID, version.Revision); e != nil {
		return false, e
	}
	parent, e := tx.Get(ctx, colSkills, scope, version.SkillID)
	if errors.Is(e, ErrNotFound) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	left, e := tx.SkillVersionsAfter(ctx, scope, parent.ID, "", 1)
	if e != nil {
		return false, e
	}
	if len(left) == 0 {
		return true, tx.Delete(ctx, colSkills, scope, parent.ID, parent.Revision)
	}
	active := parent.ActiveVersion == version.ID
	if !active && !slices.Contains(parent.VersionHistory, version.ID) {
		return false, nil
	}
	prev := parent.Revision
	parent.VersionHistory = slices.DeleteFunc(slices.Clone(parent.VersionHistory), func(id string) bool { return id == version.ID })
	if active {
		parent.ActiveVersion = ""
	}
	parent.Revision, parent.UpdatedAt = prev+1, time.Now().UTC()
	if e = tx.Replace(ctx, colSkills, parent, prev); e != nil || !active {
		return false, e
	}
	return false, rebaseSkillDrafts(ctx, tx, scope, parent.ID, version.ID)
}

// rebaseSkillDrafts: a draft written against the erased active version now follows no version,
// like the skill itself, so a person can still approve and apply it.
func rebaseSkillDrafts(ctx context.Context, tx Tx, scope Scope, skillID, erasedID string) error {
	return walkSkillVersions(ctx, tx, scope, skillID, func(v Record) error {
		if v.BaseVersion != erasedID || v.Status != "candidate" && v.Status != "approved" {
			return nil
		}
		prev := v.Revision
		v.BaseVersion, v.Revision, v.UpdatedAt = "", prev+1, time.Now().UTC()
		return tx.Replace(ctx, colSkillVersions, v, prev)
	})
}

// keepSkillWithoutSource points a skill that cites an erased source at its remaining versions.
// It reports false when no version is left, so the skill itself must go.
func keepSkillWithoutSource(ctx context.Context, tx Tx, skill Record, sourceID string) (bool, error) {
	var keep []SourceRef
	cited, found := map[string]bool{}, false
	e := walkSkillVersions(ctx, tx, skill.Scope, skill.ID, func(v Record) error {
		for _, s := range v.Sources {
			cited[s.SourceID] = true
		}
		if !found || v.ID == skill.ActiveVersion {
			keep = v.Sources
		}
		found = true
		return nil
	})
	if e != nil || !found {
		return false, e
	}
	left := slices.DeleteFunc(slices.Clone(skill.Sources), func(s SourceRef) bool { return s.SourceID == sourceID || !cited[s.SourceID] })
	if len(left) == 0 {
		left = slices.Clone(keep)
	}
	// A deletion request withheld the skill because of what it cited; only what it cites now counts.
	skill.PrivacyQuarantined = false
	for _, s := range left {
		src, e := tx.Get(ctx, "sources", skill.Scope, s.SourceID)
		if e != nil && !errors.Is(e, ErrNotFound) {
			return false, e
		}
		skill.PrivacyQuarantined = skill.PrivacyQuarantined || src.PrivacyQuarantined
	}
	// Provenance is immutable to Replace, so an erasure writes the row again.
	if e = tx.Delete(ctx, colSkills, skill.Scope, skill.ID, skill.Revision); e != nil {
		return false, e
	}
	skill.Sources, skill.Revision, skill.UpdatedAt = left, skill.Revision+1, time.Now().UTC()
	return true, tx.Insert(ctx, colSkills, skill)
}

// skillTextKey keeps only letters and digits, so new line breaks, bullets or case do not hide a copy.
func skillTextKey(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
}

func skillCarriesText(version, file Record, key string) bool {
	texts := []string{version.Text, version.Summary, file.Text}
	if file.SkillBundle != nil {
		for _, f := range file.SkillBundle.Files {
			texts = append(texts, f.Content)
		}
	}
	return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(skillTextKey(t), key) })
}

// eraseSkillTextCopies erases the versions that carry the erased text without naming the job's
// target, in the skills where another version (or the skill itself) does name it.
func eraseSkillTextCopies(ctx context.Context, tx Tx, job *Record, text string) error {
	key := skillTextKey(text)
	if key == "" {
		return nil
	}
	named, skills, e := skillsNamingTarget(ctx, tx, job)
	if e != nil {
		return e
	}
	for _, skillID := range skills {
		e := walkSkillVersions(ctx, tx, job.Scope, skillID, func(v Record) error {
			if named[v.ID] {
				return nil // the job itself erases it
			}
			return eraseSkillTextCopy(ctx, tx, job, v.ID, key)
		})
		if e != nil {
			return e
		}
	}
	return nil
}

// skillsNamingTarget returns the versions that name the job's target, and the skills where a version
// or the skill itself does.
func skillsNamingTarget(ctx context.Context, tx Tx, job *Record) (map[string]bool, []string, error) {
	named, skills := map[string]bool{}, []string{}
	for _, col := range []string{colSkillVersions, colSkills} {
		refs, e := tx.DeletionReferences(ctx, col, job.Scope, *job.Target, deletionPreviewLimit+1)
		if e != nil {
			return nil, nil, e
		}
		if len(refs) > deletionPreviewLimit {
			return nil, nil, ErrUnavailable
		}
		for _, ref := range refs {
			skillID := ref.ID
			if col == colSkillVersions {
				v, e := tx.Get(ctx, col, job.Scope, ref.ID)
				if e != nil {
					return nil, nil, e
				}
				named[ref.ID], skillID = true, v.SkillID
			}
			if !slices.Contains(skills, skillID) {
				skills = append(skills, skillID)
			}
		}
	}
	return named, skills, nil
}

func eraseSkillTextCopy(ctx context.Context, tx Tx, job *Record, versionID, key string) error {
	v, e := tx.Get(ctx, colSkillVersions, job.Scope, versionID) // an earlier copy may have changed it
	if e != nil {
		return e
	}
	file, e := tx.Get(ctx, "sources", job.Scope, skillVersionFile(v.ID))
	if e != nil && !errors.Is(e, ErrNotFound) {
		return e
	}
	if !skillCarriesText(v, file, key) {
		return nil
	}
	if v.PrivacyQuarantined || file.PrivacyQuarantined {
		return nil // a deletion request already holds it and erases it itself
	}
	progress := job.SourceMemoryErasure
	if progress.DeletedRecords == nil {
		progress.DeletedRecords = map[string]int64{}
	}
	if e = invalidateNativeDynamicsDependencyTx(ctx, tx, job.Scope, recordRef(colSkillVersions, v), "dependency_erased"); e != nil {
		return e
	}
	gone, e := eraseSkillVersion(ctx, tx, job.Scope, v)
	if e != nil {
		return e
	}
	progress.DeletedRecords[colSkillVersions]++
	if gone {
		progress.DeletedRecords[colSkills]++
	}
	if file.ID != "" {
		if e = invalidateNativeDynamicsDependencyTx(ctx, tx, job.Scope, recordRef("sources", file), "dependency_erased"); e != nil {
			return e
		}
		if e = enqueueDerivedSourceErasure(ctx, tx, *job, file, progress); e != nil {
			return e
		}
		if e = tx.Delete(ctx, "sources", job.Scope, file.ID, file.Revision); e != nil {
			return e
		}
		progress.DeletedRecords["sources"]++
	}
	return audit(ctx, tx, job.Scope, job.CreatedBy, "erase:"+colSkillVersions, v.ID)
}
