package memory

// Contradictions: the dream decides which of two contradicting memories is current, by the source's
// authority first (what the user stated beats what was inferred or observed for them) and then by
// time (the one that took effect, was observed or was written later, at least a minute apart). A
// correction the user stated names the memory it corrects, so it is the later one by itself. The
// other is superseded, or rejected when one side is still a review entry. When neither rule separates
// them, an inferred review entry is rejected and two statements of the user stay for a person. So does
// an open conflict whose memory automation may not retire (mayRetire).

import (
	"context"
	"errors"
	"slices"
	"time"
)

const contradictionMinGap = time.Minute

// dreamWhen is when a memory became true: when it takes effect, else when it was observed, else written.
func dreamWhen(r Record) time.Time {
	switch {
	case r.EffectiveAt != nil:
		return *r.EffectiveAt
	case r.MemoryContext != nil && r.MemoryContext.ObservedAt != nil:
		return *r.MemoryContext.ObservedAt
	}
	return r.CreatedAt
}

// currentOf picks the current one of two contradicting memories: its index, the rule and how sure the
// rule is; -1 when neither rule separates them or one side only takes effect in the future.
func currentOf(a, b Record) (int, string, float64) {
	if ua, ub := usersOwn(a), usersOwn(b); ua != ub {
		return map[bool]int{true: 0, false: 1}[ua], "user_stated", 0.9
	}
	ta, tb := dreamWhen(a), dreamWhen(b)
	switch now := time.Now(); {
	case ta.After(now) || tb.After(now): // a memory that takes effect later is not the current one yet
		return -1, "", 0
	case ta.Sub(tb) >= contradictionMinGap:
		return 0, "newer", 0.8
	case tb.Sub(ta) >= contradictionMinGap:
		return 1, "newer", 0.8
	}
	return -1, "", 0
}

// judgeContradiction decides a review entry the classifier found contradicting a memory: a current
// entry is approved and supersedes the memory, an outdated one is rejected.
func (d *dreamer) judgeContradiction(ctx context.Context, c Record, j candidateJudgement) (candidateJudgement, error) {
	old, err := d.s.Repo.Get(ctx, colMemories, d.scope, c.Classification.DupHint)
	switch {
	case err != nil && !errors.Is(err, ErrNotFound):
		return j, err
	case err == nil && inConflict(old):
		return candidateJudgement{action: "skip", reason: "contradicted_memory_in_conflict", open: true}, nil
	case err != nil || old.Status != statusActive: // nothing stands against it any more
		return judgeCandidate(alone(c), d.set.minConfidence), nil
	}
	w, rule, confidence := currentOf(c, old)
	switch {
	case w < 0 && !usersOwn(c):
		return candidateJudgement{action: "reject", reason: "contradiction:inferred kept " + old.ID, confidence: j.confidence}, nil
	case w < 0:
		return candidateJudgement{action: "skip", reason: "contradiction_undecidable"}, nil
	case confidence < d.set.minConfidence:
		return candidateJudgement{action: "skip", reason: "low_confidence", confidence: confidence}, nil
	case w == 0 && c.Classification.Verdict == nil && j.confidence < d.set.minConfidence: // current, but too risky to activate before anybody looked
		return candidateJudgement{action: "skip", reason: "low_confidence", confidence: j.confidence}, nil
	case w == 0:
		return candidateJudgement{action: "supersede", reason: "contradiction:" + rule + " replaces " + old.ID, confidence: confidence, content: j.content, replaces: []string{old.ID}}, nil
	}
	return candidateJudgement{action: "reject", reason: "contradiction:" + rule + " kept " + old.ID, confidence: confidence}, nil
}

// contradictions resolves open conflicts between two memories (or a memory and a held review entry).
func (d *dreamer) contradictions(ctx context.Context) error {
	rels, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, "memory_relations", "active", dreamScanMax)
	if err != nil {
		return err
	}
	for _, rel := range rels {
		target := "memory_relations/" + rel.ID
		if rel.Kind != "conflicts_with" || rel.Conflict == nil || len(rel.Relations) != 2 || rel.ContentErased || slices.Contains(rel.Tags, dreamUndoneTag) || d.skipped(target, rel.Revision) {
			continue
		}
		if d.stop() {
			return nil
		}
		if err = d.resolveConflict(ctx, rel); err != nil {
			return err
		}
	}
	return nil
}

// currentMember is currentOf for the members of an open conflict. A correction in the user's own words
// is the current one however soon it came.
func currentMember(rel Record, recs []*Record) (int, string, float64) {
	for i, r := range recs[:2] {
		if rel.Relations[i].Collection == "memory_candidates" && slices.Contains(r.Tags, pendingCaptureCorrectionTag) && usersOwn(*r) && !dreamWhen(*r).After(time.Now()) {
			return i, "user_corrected", 0.9
		}
	}
	return currentOf(*recs[0], *recs[1])
}

func (d *dreamer) resolveConflict(ctx context.Context, rel Record) error {
	target := "memory_relations/" + rel.ID
	rows, recs, err := d.snapshot(ctx, rel.Relations[0], rel.Relations[1], Ref{Collection: "memory_relations", ID: rel.ID})
	if err != nil {
		return err
	}
	if recs[0] == nil || recs[1] == nil {
		d.skip(target, rel.Revision, "member_missing", 0)
		return nil
	}
	w, rule, confidence := currentMember(rel, recs)
	if w < 0 || confidence < d.set.minConfidence {
		d.skip(target, rel.Revision, "contradiction_undecidable", confidence)
		return nil
	}
	if rel.Relations[1-w].Collection == colMemories {
		if !mayRetire(*recs[w], *recs[1-w]) {
			d.skip(target, rel.Revision, "needs_person", confidence) // the open conflict waits for a person
			return nil
		}
		if rel.Relations[w].Collection == "memory_candidates" {
			return d.applyCorrection(ctx, rel, *recs[w], *recs[1-w], rule, confidence)
		}
	}
	resolution := []string{"keep_first", "keep_second"}[w]
	if rel.Relations[0].Collection == colMemories && rel.Relations[1].Collection == colMemories {
		resolution = []string{"first_supersedes_second", "second_supersedes_first"}[w]
	}
	rows[0].BeforeConflict, rows[1].BeforeConflict = rel.ID, rel.ID
	in := ConflictInput{Scope: d.scope, Memories: rel.Relations, Action: "resolve", Reason: "dream: " + rule, ConflictID: rel.ID, ExpectedRevision: rel.Revision, Resolution: resolution}
	loser := rel.Relations[1-w]
	c := DreamChange{Op: "resolve", Target: loser.Collection + "/" + loser.ID, Reason: "contradiction:" + rule + " kept " + rel.Relations[w].ID, Confidence: confidence, Before: rows[1-w].BeforeStatus, After: map[bool]string{true: "superseded", false: "rejected"}[resolutionWinner[resolution] >= 0]}
	err = d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if _, err := applyConflictAs(ctx, tx, in, d.principal, roleService, resolutionWinner[resolution]); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &c, rows)
	})
	if changed(err) {
		d.skip(target, rel.Revision, "changed", confidence)
		return nil
	} else if err != nil {
		return err
	}
	d.logged(c)
	return nil
}

// applyCorrection approves a held review entry in place of the memory it contradicts, in one review as
// a person's replace_old: the memory is never retired while the entry still waits. An entry the dream
// would not activate by itself leaves the conflict open and the memory in use.
func (d *dreamer) applyCorrection(ctx context.Context, rel, c, old Record, rule string, confidence float64) error {
	target := "memory_relations/" + rel.ID
	own := judgeCandidate(classifyByRule(c), d.set.minConfidence)
	if own.action == "skip" || own.action == "reject" || own.confidence < d.set.minConfidence {
		d.skip(target, rel.Revision, own.reason, own.confidence)
		return nil
	}
	rows, _, err := d.snapshot(ctx, Ref{Collection: colMemories, ID: c.ID}, Ref{Collection: colMemories, ID: old.ID})
	if err != nil {
		return err
	}
	rows[1].BeforeStatus = statusActive // undo puts the entry back outside the conflict, so nothing holds the memory
	j := candidateJudgement{action: "supersede", reason: "contradiction:" + rule + " replaces " + old.ID, confidence: confidence,
		conflict: &CandidateReviewConflict{ID: rel.ID, ExpectedRevision: rel.Revision, Memory: Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}, Resolution: "replace_old", Reason: "dream: " + rule}}
	if own.action == "edit_approve" {
		j.action, j.content = own.action, own.content
	}
	err = d.review(ctx, c, j, nil, rows)
	if changed(err) || errors.Is(err, ErrSecretDetected) {
		d.skip(target, rel.Revision, "changed", confidence)
		return nil
	}
	return err
}
