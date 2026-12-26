package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Erasure of derived text. Digests, observations and mental-model summaries copy
// text from the memories they were written from, so:
//   - deleting a memory clears, in the same transaction, the text of every digest
//     and observation (any status) that lists it, marking it stale and erased, and
//     the mental-model revisions that cite it or such an observation, and deletes
//     the directive an approval made from it;
//   - erasing a source deletes the digests and observations that carry it
//     (sourceErasureCollections), since they keep their members' sources, and
//     clears the mental-model revisions citing each memory or observation it deletes
//     and the directive made from each memory.
//
// Every scan here walks all pages: a cap would leave erased text behind without a word.
var digestErasureStatuses = []string{digestActive, digestCandidate, digestSuperseded, digestRejected, digestStale}

func eraseMemoryFromDerived(ctx context.Context, tx Tx, scope Scope, memory Record, actor string) error {
	lister := listerOf(ctx, tx)
	if lister == nil {
		return ErrUnavailable
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := eraseMemoryFromDirectives(ctx, tx, lister, memory, actor, now); err != nil {
		return err
	}
	memories, err := eraseDreamDerived(ctx, tx, lister, scope, memory.ID, actor, now)
	if err != nil {
		return err
	}
	cited := slices.Clone(memories)
	for _, id := range memories {
		if err = eraseMemoryFromDigests(ctx, tx, lister, scope, id, actor, now); err != nil {
			return err
		}
		erased, err := eraseMemoryFromObservations(ctx, tx, lister, scope, id, actor, now)
		if err != nil {
			return err
		}
		cited = append(cited, erased...)
	}
	return eraseFromMentalModels(ctx, tx, lister, scope, cited, actor, now)
}

func eraseMemoryFromDigests(ctx context.Context, tx Tx, lister statusLister, scope Scope, memoryID, actor string, now time.Time) error {
	for _, col := range []string{colTopicDigests, colUserDigests} {
		for _, status := range digestErasureStatuses {
			err := walkStaleDependents(ctx, lister, scope, col, status, memoryID, func(row Record) error {
				return eraseMemoryFromDigest(ctx, tx, col, row, scope, memoryID, actor, now)
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// eraseMemoryFromDigest clears one listed digest row when it names memoryID.
func eraseMemoryFromDigest(ctx context.Context, tx Tx, col string, row Record, scope Scope, memoryID, actor string, now time.Time) error {
	if row.Digest == nil || !slices.ContainsFunc(row.Digest.Members, func(r Ref) bool { return r.ID == memoryID }) {
		return nil
	}
	cur, err := tx.Get(ctx, col, scope, row.ID)
	if err != nil {
		return err
	}
	if cur.Digest == nil || cur.ContentErased && cur.Text == "" && cur.Digest.Title == "" {
		return nil
	}
	d := *cur.Digest
	d.Title = ""
	prev := cur.Revision
	cur.Digest, cur.Text, cur.Summary, cur.Keywords, cur.KeywordsLower = &d, "", "", nil, nil
	cur.Status, cur.ContentErased, cur.Revision, cur.UpdatedAt = digestStale, true, cur.Revision+1, now
	if err := tx.Replace(ctx, col, cur, prev); err != nil {
		return err
	}
	return audit(ctx, tx, scope, actor, "erase:"+col, cur.ID)
}

// eraseMemoryFromObservations returns the ids of the observations it erased.
func eraseMemoryFromObservations(ctx context.Context, tx Tx, lister statusLister, scope Scope, memoryID, actor string, now time.Time) ([]string, error) {
	erased := []string{}
	for _, status := range obsStatuses {
		err := walkStaleDependents(ctx, lister, scope, colObservations, status, memoryID, func(row Record) error {
			if row.Observation == nil || !namesMemory(row.Observation.SourceMemories, memoryID) {
				return nil
			}
			cur, err := tx.Get(ctx, colObservations, scope, row.ID)
			if err != nil {
				return err
			}
			erased = append(erased, cur.ID)
			return eraseObservationText(ctx, tx, scope, cur, actor, now)
		})
		if err != nil {
			return nil, err
		}
	}
	return erased, nil
}

// eraseObservationText blanks one observation's text; one already erased is left alone.
func eraseObservationText(ctx context.Context, tx Tx, scope Scope, cur Record, actor string, now time.Time) error {
	if cur.Observation == nil || cur.ContentErased && cur.Text == "" {
		return nil
	}
	o := *cur.Observation
	o.History, _ = scrubRevisions(o.History, nil)
	o.DurabilityReason = ""
	prev := cur.Revision
	cur.Observation, cur.Text, cur.Summary, cur.Keywords, cur.KeywordsLower, cur.Embedding = &o, "", "", nil, nil, nil
	if cur.Status != obsDeleted { // a deleted one stays deleted, so no refresh revives it
		cur.Status = obsStale
	}
	cur.ContentErased, cur.Revision, cur.UpdatedAt = true, cur.Revision+1, now
	if err := tx.Replace(ctx, colObservations, cur, prev); err != nil {
		return err
	}
	return audit(ctx, tx, scope, actor, "erase:"+colObservations, cur.ID)
}

// scrubRevisions blanks the text of revisions citing any of ids (every revision when ids is nil).
func scrubRevisions(history []DerivedRevision, ids []string) ([]DerivedRevision, bool) {
	out, changed := slices.Clone(history), false
	for i, rev := range out {
		if rev.Text != "" && (ids == nil || slices.ContainsFunc(rev.Citations, func(r Ref) bool { return slices.Contains(ids, r.ID) })) {
			out[i].Text, out[i].DurabilityReason, changed = "", "", true
		}
	}
	return out, changed
}

var mentalModelStatuses = []string{statusActive, obsProposed}

func eraseFromMentalModels(ctx context.Context, tx Tx, lister statusLister, scope Scope, ids []string, actor string, now time.Time) error {
	for _, status := range mentalModelStatuses {
		err := walkStatusRows(ctx, lister, scope, colMentalModels, status, func(row Record) error {
			return eraseFromMentalModel(ctx, tx, scope, row.ID, ids, actor, now)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func eraseFromMentalModel(ctx context.Context, tx Tx, scope Scope, id string, ids []string, actor string, now time.Time) error {
	cur, err := tx.Get(ctx, colMentalModels, scope, id)
	if err != nil || cur.MentalModel == nil {
		return err
	}
	m := *cur.MentalModel
	changed := false
	m.History, changed = scrubRevisions(m.History, ids)
	if !dropCitedRevisions(&m, ids) && !changed {
		return nil
	}
	prev := cur.Revision
	cur.MentalModel, cur.Revision, cur.UpdatedAt = &m, cur.Revision+1, now
	if err := tx.Replace(ctx, colMentalModels, cur, prev); err != nil {
		return err
	}
	return audit(ctx, tx, scope, actor, "erase:"+colMentalModels, cur.ID)
}

// dropCitedRevisions clears the active and draft revisions citing any of ids and reports whether one was cleared.
func dropCitedRevisions(m *MentalModelData, ids []string) bool {
	changed := false
	for _, rev := range []**DerivedRevision{&m.Active, &m.Draft} {
		if *rev != nil {
			if _, cited := scrubRevisions([]DerivedRevision{**rev}, ids); cited {
				*rev, changed = nil, true
			}
		}
	}
	return changed
}

// eraseCopiesOfErasedRow scrubs mental-model text citing a memory or an
// observation an erasure job deleted, and the rule a deleted memory became:
// neither keeps sources of its own, so the job's source match never reaches them.
func eraseCopiesOfErasedRow(ctx context.Context, tx Tx, scope Scope, col string, r Record, actor string) error {
	if col != colMemories && col != colObservations {
		return nil
	}
	lister := listerOf(ctx, tx)
	if lister == nil {
		return ErrUnavailable
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if col == colMemories {
		if err := eraseMemoryFromDirectives(ctx, tx, lister, r, actor, now); err != nil {
			return err
		}
	}
	return eraseFromMentalModels(ctx, tx, lister, scope, []string{r.ID}, actor, now)
}

// eraseMemoryFromDirectives erases the rule an approved memory became. A rule a person
// rewrote afterwards is their own text: it stays and only loses its link to the memory.
func eraseMemoryFromDirectives(ctx context.Context, tx Tx, lister statusLister, memory Record, actor string, now time.Time) error {
	scope := projectScope(memory.Scope)
	for _, status := range []string{statusActive, "inactive", obsProposed} {
		err := walkStatusRows(ctx, lister, scope, colDirectives, status, func(row Record) error {
			if row.Directive == nil || row.Proposal == nil || row.Proposal.Collection != colMemories || row.Proposal.ID != memory.ID {
				return nil
			}
			if err := tx.Delete(ctx, colDirectives, scope, row.ID, row.Revision); err != nil {
				return err
			}
			if row.Directive.Independent && row.Text != strings.TrimSpace(memory.Text) {
				// Provenance is immutable to Replace, so an erasure writes the row again without it.
				d := *row.Directive
				d.Independent, d.SourceScope, d.SourceRule = false, nil, ""
				row.Directive, row.Proposal, row.Revision, row.UpdatedAt = &d, nil, row.Revision+1, now
				if err := tx.Insert(ctx, colDirectives, row); err != nil {
					return err
				}
			}
			return audit(ctx, tx, scope, actor, "erase:"+colDirectives, row.ID)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// dreamDerivedStatuses: every status a memory a dream merged or derived, or its review entry, can hold.
var dreamDerivedStatuses = []struct{ col, status string }{
	{colMemories, statusActive}, {colMemories, "superseded"}, {colMemories, "expired"}, {colMemories, "rejected"}, {colMemories, memoryArchived}, {colMemories, "approved"},
	{"memory_candidates", "candidate"}, {"memory_candidates", "approved"}, {"memory_candidates", "rejected"}, {"memory_candidates", "expired"},
}

// eraseOrphanDirectives finds the rules whose memory was deleted before a deletion erased them too,
// and deletes them when execute is set. A rule a person saved again is left to them.
func eraseOrphanDirectives(ctx context.Context, tx Tx, scope Scope, actor string, execute bool) (int, error) {
	lister, found := listerOf(ctx, tx), 0
	if lister == nil {
		return 0, ErrUnavailable
	}
	for _, status := range []string{statusActive, "inactive"} {
		err := walkStatusRows(ctx, lister, scope, colDirectives, status, func(row Record) error {
			d := row.Directive
			if d == nil || d.Independent || d.SourceScope == nil || row.Proposal == nil || row.Proposal.Collection != colMemories {
				return nil
			}
			if _, err := tx.Get(ctx, colMemories, *d.SourceScope, row.Proposal.ID); !errors.Is(err, ErrNotFound) {
				return err
			}
			found++
			if !execute {
				return nil
			}
			if err := tx.Delete(ctx, colDirectives, scope, row.ID, row.Revision); err != nil {
				return err
			}
			return audit(ctx, tx, scope, actor, "erase:"+colDirectives, row.ID)
		})
		if err != nil {
			return 0, err
		}
	}
	return found, nil
}

// eraseDreamDerived blanks every memory and review entry a dream merged or derived from the erased
// memory, and in turn what it derived from those, so the erased text survives in none of them.
// Each blanked row gets an erasure job of its own, a child of the erased memory's, so what names it
// (skills, evaluations, relations, usage receipts) goes as it does for a deleted memory.
// It returns the ids of the memory and of every row derived from it.
func eraseDreamDerived(ctx context.Context, tx Tx, lister statusLister, scope Scope, memoryID, actor string, now time.Time) ([]string, error) {
	ids, root := []string{memoryID}, deletionJobID(colMemories, scope, memoryID)
	queued := map[string]int64{}
	for i := 0; i < len(ids); i++ {
		derived, err := dreamDerivedOf(ctx, lister, scope, ids[i])
		if err != nil {
			return nil, err
		}
		for _, ref := range derived {
			erased, err := eraseDerivedText(ctx, tx, lister, scope, ref, root, actor, now)
			if err != nil {
				return nil, err
			}
			if erased {
				queued[ref.Collection]++
			}
			if !slices.Contains(ids, ref.ID) {
				ids = append(ids, ref.ID)
			}
		}
	}
	if len(queued) == 0 {
		return ids, nil
	}
	job, err := tx.Get(ctx, colJobs, scope, root)
	if err != nil {
		return nil, err
	}
	progress := *job.SourceMemoryErasure
	progress.QueuedMemoryJobs += queued[colMemories]
	progress.QueuedCandidateJobs += queued["memory_candidates"]
	job.SourceMemoryErasure, job.Revision = &progress, job.Revision+1
	return ids, tx.Replace(ctx, colJobs, job, job.Revision-1)
}

// dreamDerivedOf lists the rows that name id as one they were derived from.
func dreamDerivedOf(ctx context.Context, lister statusLister, scope Scope, id string) ([]Ref, error) {
	out := []Ref{}
	for _, cs := range dreamDerivedStatuses {
		err := walkStaleDependents(ctx, lister, scope, cs.col, cs.status, id, func(row Record) error {
			if slices.Contains(row.DreamDerivedFrom, id) {
				out = append(out, Ref{Collection: cs.col, ID: row.ID})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// eraseDerivedText blanks one derived row and takes it out of use; one already erased is left alone.
func eraseDerivedText(ctx context.Context, tx Tx, lister statusLister, scope Scope, ref Ref, parentJob, actor string, now time.Time) (bool, error) {
	cur, err := tx.Get(ctx, ref.Collection, scope, ref.ID)
	if err != nil || cur.ContentErased && cur.Text == "" {
		return false, err
	}
	if ref.Collection == colMemories {
		if err = eraseMemoryFromDirectives(ctx, tx, lister, cur, actor, now); err != nil {
			return false, err
		}
	}
	prev, text := cur.Revision, cur.Text
	cur.Text, cur.Summary, cur.Keywords, cur.KeywordsLower, cur.Embedding, cur.Entities, cur.EntityRelations = "", "", nil, nil, nil, nil, nil
	cur.Status, cur.ContentErased, cur.Revision, cur.UpdatedAt = "rejected", true, prev+1, now
	if err = tx.Replace(ctx, ref.Collection, cur, prev); err != nil {
		return false, err
	}
	if err = enqueueMemoryErasure(ctx, tx, ref.Collection, scope, cur.ID, cur.Revision, actor, nil, parentJob, text); err != nil {
		return false, err
	}
	return true, audit(ctx, tx, scope, actor, "erase:dream_derived:"+ref.Collection, cur.ID)
}
