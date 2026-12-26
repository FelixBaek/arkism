package memory

// What dreaming did, and undoing it: a person lists the runs (each change with
// the status before and after, reason and confidence, and what was skipped) and
// undoes one change or a whole run. Undo puts each row's status back, only while
// no one has changed the row since (a deleted row counts as changed); an approval the dream made is
// withdrawn (the memory moves to rejected) and a pair it merged is dismissed, so
// the next dream leaves both alone. Every row undo touches is tagged so the
// dream never redoes it.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type DreamRunItem struct {
	ID  string   `json:"id"`
	Run DreamRun `json:"run"`
}

type DreamRunPage struct {
	Mode  string         `json:"mode"` // auto | manual (MEMORY_DREAM)
	Items []DreamRunItem `json:"items"`
}

// DreamUndoInput undoes one change (its index in the run's changes) or, without Change, the whole run.
type DreamUndoInput struct {
	Scope  Scope `json:"scope"`
	Change *int  `json:"change,omitempty"`
}

// DreamUndoResult names the changes undone now and those a later write blocks.
type DreamUndoResult struct {
	Undone    []int        `json:"undone"`
	Conflicts []int        `json:"conflicts"`
	Run       DreamRunItem `json:"run"`
}

// ListDreamRuns returns the newest dream runs of a scope (human principals only).
func (s *Service) ListDreamRuns(ctx context.Context, token string, scope Scope, limit int) (DreamRunPage, error) {
	if limit < 1 || limit > dreamRunsMax {
		return DreamRunPage{}, ErrInvalid
	}
	if _, err := s.opsAuthorize(ctx, token, "read:"+colMaintenance, scope, "", roleHuman); err != nil {
		return DreamRunPage{}, err
	}
	rows, err := s.Repo.ListRecordsByStatus(ctx, scope, colJobs, dreamRunStatus, dreamScanMax)
	if err != nil {
		return DreamRunPage{}, err
	}
	// Undo changes UpdatedAt; "newest run" refers to creation, not the last undo.
	slices.SortFunc(rows, func(a, b Record) int {
		if order := b.CreatedAt.Compare(a.CreatedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	rows = rows[:min(limit, len(rows))]
	out := DreamRunPage{Mode: "manual", Items: []DreamRunItem{}}
	if dreamConfig().auto {
		out.Mode = "auto"
	}
	for _, r := range rows {
		if r.DreamRun != nil {
			out.Items = append(out.Items, DreamRunItem{ID: r.ID, Run: *r.DreamRun})
		}
	}
	return out, nil
}

// UndoDream undoes one change or a whole run, newest change first.
func (s *Service) UndoDream(ctx context.Context, token, runID string, in DreamUndoInput) (DreamUndoResult, error) {
	out := DreamUndoResult{Undone: []int{}, Conflicts: []int{}}
	d, err := s.opsAuthorize(ctx, token, "write:"+colMaintenance, in.Scope, runID, roleHuman)
	if err != nil {
		return out, err
	}
	if _, err = s.opsAuthorize(ctx, token, "transition:"+colMemories, in.Scope, "", roleHuman); err != nil {
		return out, err
	}
	run, err := s.Repo.Get(ctx, colJobs, in.Scope, runID)
	if err != nil {
		return out, err
	}
	if run.Status != dreamRunStatus || run.DreamRun == nil {
		return out, ErrNotFound
	}
	if instantUndoClosed(run.DreamRun, time.Now().UTC()) {
		return out, ErrUndoWindowClosed // past the window the memory is edited or forgotten instead
	}
	todo := []int{}
	for i := len(run.DreamRun.Changes) - 1; i >= 0; i-- {
		if in.Change == nil || *in.Change == i {
			todo = append(todo, i)
		}
	}
	if in.Change != nil && len(todo) == 0 {
		return out, ErrInvalid
	}
	for _, i := range todo {
		err = s.Repo.Transaction(s.digestCtx(ctx), func(ctx context.Context, tx Tx) error {
			return undoDreamChange(ctx, tx, in.Scope, runID, i, d.PrincipalID)
		})
		switch {
		case errors.Is(err, errDreamUndone):
		case errors.Is(err, ErrConflict):
			out.Conflicts = append(out.Conflicts, i)
		case err != nil:
			return out, err
		default:
			out.Undone = append(out.Undone, i)
		}
	}
	if run, err = s.Repo.Get(ctx, colJobs, in.Scope, runID); err != nil {
		return out, err
	}
	out.Run = DreamRunItem{ID: run.ID, Run: *run.DreamRun}
	return out, nil
}

var errDreamUndone = errors.New("dream change already undone")

// undoDreamChange restores every row of change i and marks it undone, in one transaction.
func undoDreamChange(ctx context.Context, tx Tx, scope Scope, runID string, i int, principal string) error {
	run, err := tx.Get(ctx, colJobs, scope, runID)
	if err != nil {
		return err
	}
	if run.DreamRun == nil || i >= len(run.DreamRun.Changes) {
		return ErrConflict
	}
	c := &run.DreamRun.Changes[i]
	if c.UndoneAt != nil {
		return errDreamUndone
	}
	now := time.Now().UTC()
	replaced, err := undoSupersessions(ctx, tx, scope, c.Rows, principal, now)
	if err != nil {
		return err
	}
	for j := len(c.Rows) - 1; j >= 0; j-- {
		if c.Rows[j].Collection == dreamRelationRows {
			if err = undoDreamRelation(ctx, tx, scope, runID, c.Rows[j], principal); err != nil {
				return err
			}
			continue
		}
		left, err := undoDreamRow(ctx, tx, scope, c.Rows[j], replaced, principal, now)
		if err != nil {
			return err
		}
		followUndoneRow(run.DreamRun.Changes[:i], c.Rows[j], left)
	}
	c.UndoneAt, c.UndoneBy = &now, principal
	prev := run.Revision
	run.Revision, run.UpdatedAt = prev+1, now
	if err = tx.Replace(ctx, colJobs, run, prev); err != nil {
		return err
	}
	code := c.Op
	if run.DreamRun.Trigger == instantTrigger {
		code = instantTrigger
	}
	if err = recordDecision(ctx, tx, scope, principal, "dreaming_undone", runID, code, ""); err != nil {
		return err
	}
	return audit(ctx, tx, scope, principal, "dream:undo", runID+"#"+strconv.Itoa(i))
}

// followUndoneRow points the change of the same run that wrote row just before at the revision this
// undo left, so that change can be undone in its turn. A row someone else wrote in between is not one.
func followUndoneRow(older []DreamChange, row dreamRow, revision int64) {
	if row.BeforeRevision < 1 {
		return
	}
	for i := len(older) - 1; i >= 0; i-- {
		for j, prior := range older[i].Rows {
			if prior.Collection == row.Collection && prior.ID == row.ID {
				if older[i].UndoneAt == nil && prior.AfterRevision == row.BeforeRevision {
					older[i].Rows[j].AfterRevision = revision
				}
				return
			}
		}
	}
}

// undoSupersessions withdraws the "supersedes" links between the memories of one change and names
// the ones each memory replaced there.
func undoSupersessions(ctx context.Context, tx Tx, scope Scope, rows []dreamRow, principal string, now time.Time) (map[string][]string, error) {
	replaced := map[string][]string{}
	for _, row := range rows {
		if row.Collection != colMemories || row.BeforeStatus == "" {
			continue
		}
		old, err := tx.Get(ctx, colMemories, scope, row.ID)
		if errors.Is(err, ErrNotFound) {
			continue // undoDreamRow reports it
		}
		if err != nil {
			return nil, err
		}
		if old.Status != "superseded" || old.SupersededBy == nil {
			continue
		}
		next := old.SupersededBy.ID
		replaced[next] = append(replaced[next], old.ID)
		if err = withdrawSupersession(ctx, tx, scope, old.ID, next, principal, now); err != nil {
			return nil, err
		}
	}
	return replaced, nil
}

func withdrawSupersession(ctx context.Context, tx Tx, scope Scope, old, next, principal string, now time.Time) error {
	for after := ""; ; {
		refs, err := tx.MemoryErasureBatch(ctx, scope, old, false, after, memoryRelationErasureKind)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			after = ref.ID
			rel, err := tx.Get(ctx, "memory_relations", scope, ref.ID)
			if err != nil {
				return err
			}
			if rel.Kind != GraphSupersedes || rel.Status != statusActive || !namesMemory(rel.Relations, next) {
				continue
			}
			prev := rel.Revision
			rel.Status, rel.Revision, rel.UpdatedAt = "rejected", prev+1, now
			if err = tx.Replace(ctx, "memory_relations", rel, prev); err != nil {
				return err
			}
			if err = audit(ctx, tx, scope, principal, "dream:undo:memory_relations", rel.ID); err != nil {
				return err
			}
		}
		if len(refs) < sourceMemoryErasureBatch {
			return nil
		}
	}
}

// undoDreamRow puts one row back, only at the revision the dream left it, and returns its new revision.
func undoDreamRow(ctx context.Context, tx Tx, scope Scope, row dreamRow, replaced map[string][]string, principal string, now time.Time) (int64, error) {
	cur, err := tx.Get(ctx, row.Collection, scope, row.ID)
	if errors.Is(err, ErrNotFound) {
		return 0, ErrConflict // deleted since: nothing to put back, the rest of the run still undoes
	}
	if err != nil {
		return 0, err
	}
	if cur.Revision != row.AfterRevision || cur.ContentErased || cur.PrivacyQuarantined {
		return 0, ErrConflict
	}
	next := undoneRow(cur, row, principal, now)
	if !slices.Contains(next.Tags, dreamUndoneTag) {
		next.Tags = append(slices.Clone(next.Tags), dreamUndoneTag)
	}
	if row.Collection == colMemories {
		undoSupersessionLinks(&next, cur, replaced[row.ID])
	}
	next.Revision, next.UpdatedAt = cur.Revision+1, now
	if err = tx.Replace(ctx, row.Collection, next, cur.Revision); err != nil {
		return 0, err
	}
	if row.BeforeConflict != "" {
		if err = rebindConflictMember(ctx, tx, scope, row.BeforeConflict, next); err != nil {
			return 0, err
		}
	}
	if err = undoneRowEffects(ctx, tx, scope, row, cur, next, principal); err != nil {
		return 0, err
	}
	return next.Revision, audit(ctx, tx, scope, principal, "dream:undo:"+row.Collection, row.ID)
}

// undoneRowEffects does what follows from the row's restored status.
func undoneRowEffects(ctx context.Context, tx Tx, scope Scope, row dreamRow, cur, next Record, principal string) error {
	switch {
	case row.Collection == colMemories && row.BeforeStatus == "":
		return requeueUndoneApproval(ctx, tx, scope, row.ID, next.UpdatedAt)
	case row.Collection == colMemories && cur.Status != statusActive && live(next):
		return reinstateRule(ctx, tx, next, Decision{PrincipalID: principal, Role: roleHuman})
	case row.Collection == colSkillVersions && next.Status == statusActive:
		return enqueue(ctx, tx, colSkillVersions, next) // the skill search finds it again
	}
	return nil
}

// undoSupersessionLinks drops the links an undone supersede left on either memory.
func undoSupersessionLinks(next *Record, cur Record, replaced []string) {
	if cur.Status == "superseded" && next.Status != cur.Status {
		next.SupersededBy = nil
	}
	if len(replaced) > 0 {
		next.Supersedes = slices.DeleteFunc(slices.Clone(next.Supersedes), func(r Ref) bool { return slices.Contains(replaced, r.ID) })
	}
}

// undoneCandidateID is the candidate that waits for a person after the approval of candidate id was
// undone. Being derived, it is found again when the claim is said once more (captureStanding).
func undoneCandidateID(id string) string { return ContentHash("undone approval\n" + id)[:32] }

// requeueUndoneApproval puts the claim back in front of a person once the dream's approval is
// withdrawn. It waits as a new candidate: the withdrawn memory keeps the old candidate's id, so a
// second approval of that one could not store a memory.
func requeueUndoneApproval(ctx context.Context, tx Tx, scope Scope, id string, now time.Time) error {
	c, err := tx.Get(ctx, "memory_candidates", scope, id)
	if errors.Is(err, ErrNotFound) || err == nil && (c.Status != "approved" || c.ContentErased || c.PrivacyQuarantined) {
		return nil
	}
	if err != nil {
		return err
	}
	c.ID, c.Status, c.Review, c.ConflictID, c.Revision, c.UpdatedAt = undoneCandidateID(id), "candidate", nil, "", 1, now
	c.Tags = append(slices.Clone(c.Tags), dreamUndoneTag) // the next dream leaves it to the person
	if err = insertSourceRecord(ctx, tx, "memory_candidates", c); err != nil {
		return err
	}
	if c.Embedding == nil {
		return enqueue(ctx, tx, "memory_candidates", c)
	}
	return nil
}

// undoneRow is a row as it was before the dream changed it.
func undoneRow(cur Record, row dreamRow, principal string, now time.Time) Record {
	next := cur
	switch {
	case row.Collection == colMaintenance && cur.Maintenance != nil:
		p := *cur.Maintenance // the merged pair stays two: the person's dismiss
		p.Decision, p.DecidedBy, p.DecidedAt = "dismiss", principal, &now
		next.Maintenance, next.Status = &p, maintenanceDecisions["dismiss"]
	case row.Header:
		next.ActiveVersion = row.BeforeActive // a promotion is taken back: the skill uses its earlier version
	case row.BeforeStatus == "":
		next.Status = "rejected" // an approval (or a skill version) the dream made is withdrawn
	default:
		// The dream changed only the status (and the conflict it resolved or one it cleared again);
		// a candidate also got the dream's review, which goes with it.
		next.Status, next.ConflictID = row.BeforeStatus, row.BeforeConflict
		if row.Collection == colMemories && cur.Status == "expired" {
			next.ExpiresAt = nil // the date has passed: kept, the memory would stay out of use
		}
		if row.Collection == "memory_candidates" {
			next.Review = nil
		}
		if row.BeforeKind != "" {
			next.Kind = row.BeforeKind
			if row.BeforeRule == "" { // the rule it took over goes back with the memory it replaced
				next.Tags = slices.DeleteFunc(slices.Clone(next.Tags), func(t string) bool { return strings.HasPrefix(t, ruleTagPrefix) })
			}
		}
		if row.Collection == "memory_relations" && cur.Conflict != nil {
			open := ConflictDetails{Hold: cur.Conflict.Hold} // the conflict is open again
			next.Conflict = &open
		}
	}
	return next
}

// rebindConflictMember points the reopened conflict at the member's new revision, so it can be resolved again.
func rebindConflictMember(ctx context.Context, tx Tx, scope Scope, relID string, member Record) error {
	rel, err := tx.Get(ctx, "memory_relations", scope, relID)
	if err != nil {
		return err
	}
	for i, ref := range rel.Relations {
		if ref.ID == member.ID {
			rel.Relations[i].Revision = member.Revision
		}
	}
	prev := rel.Revision
	rel.Revision, rel.UpdatedAt = prev+1, member.UpdatedAt
	return tx.Replace(ctx, "memory_relations", rel, prev)
}

func registerDreamRunsCoreHTTP(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/dream_runs", func(w http.ResponseWriter, r *http.Request) {
		limit := 20
		if raw := r.URL.Query().Get("limit"); raw != "" {
			var err error
			if limit, err = strconv.Atoi(raw); err != nil {
				respond(w, nil, ErrInvalid)
				return
			}
		}
		v, e := s.ListDreamRuns(r.Context(), bearer(r), scopeQuery(r), limit)
		respond(w, v, e)
	})
	mux.HandleFunc("POST /v1/dream_runs/{id}/undo", func(w http.ResponseWriter, r *http.Request) {
		var in DreamUndoInput
		if !decode(w, r, &in) {
			return
		}
		v, e := s.UndoDream(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, v, e)
	})
}
