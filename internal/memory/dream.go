package memory

// Dreaming: while a scope is idle, the worker applies the consolidation the AI
// already judged, without a person approving each item. It decides open
// maintenance proposals (a duplicate or a newer memory supersedes the other),
// settles classified review candidates (approve, reject a duplicate or a discard,
// approve a newer version and supersede what it replaces), retires memories
// whose expiry passed and archives old ones nobody uses (dream_archive.go). Nothing is deleted: every change is a status change that
// keeps the old row as history.
//
// Every change is logged on the run with the rows it touched (their earlier
// state, the revision it left them at), its reason and its confidence, so a
// person can undo one change or the whole run (dream_undo.go). The reviewer's verdict
// settles a candidate whatever its risk (dream_decide.go); what only a person can decide,
// and a change that would retire a memory the user stated, is skipped and logged instead.
//
// It is on by default (MEMORY_DREAM=auto); MEMORY_DREAM=manual returns to
// approving every item by hand. The time-limited AI review grant
// (MEMORY_REVIEW_POLICIES) does not gate it: that grant is for a reviewer
// calling the review API, and the dream runs inside the worker under this switch.
//
// Scheduling: every capture or proposal in a scope moves the scope's one dream
// job to idle-after-now (the user is still working), but never later than
// every-after-the-first-unprocessed-write (the schedule fallback for a scope that
// is never quiet). A run that hits its limits continues after the next idle
// window; one that skipped items looks again after every.

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"time"
)

const (
	dreamJobKind   = "dream"
	dreamRunStatus = "dream_run" // run reports live in jobs under this status, which the worker never claims
	dreamUndoneTag = "dream-undone"
	dreamRunsMax   = 50
	dreamScanMax   = 1000
)

// dreamGrants are the worker actions a dream needs (guide/server.md, MEMORY_DREAM).
var dreamGrants = []string{"transition:memory_candidates", "transition:memories", "read:maintenance_proposals", "write:maintenance_proposals"}

// DreamJob is the state of a scope's dream scheduler job.
type DreamJob struct {
	FirstActivity *time.Time `json:"first_activity,omitempty" bson:"first_activity,omitempty"`
	LastActivity  *time.Time `json:"last_activity,omitempty" bson:"last_activity,omitempty"`
	LastRun       *time.Time `json:"last_run,omitempty" bson:"last_run,omitempty"`
	Outcome       string     `json:"outcome,omitempty" bson:"outcome,omitempty"`
	// Skipped remembers what earlier runs left for a person, by target and revision, so a run does not
	// log it again until the item itself changes.
	Skipped map[string]int64 `json:"-" bson:"skipped,omitempty"`
	// Since is the start of the last run that finished every stage: the generative stages look at
	// memories changed after it.
	Since *time.Time `json:"-" bson:"since,omitempty"`
}

// DreamRun is one run's report: what it changed, what it skipped and why.
type DreamRun struct {
	Trigger    string        `json:"trigger" bson:"trigger"` // idle | schedule | manual (memoryd -consolidate)
	StartedAt  time.Time     `json:"started_at" bson:"started_at"`
	FinishedAt *time.Time    `json:"finished_at,omitempty" bson:"finished_at,omitempty"`
	Outcome    string        `json:"outcome" bson:"outcome"` // running | ok | item_limit | time_limit | denied:<action>
	Changes    []DreamChange `json:"changes" bson:"changes"`
	Skipped    []DreamSkip   `json:"skipped" bson:"skipped"`
	// SkippedMore counts new skips past the logged ones (MEMORY_DREAM_ITEMS of them).
	SkippedMore int `json:"skipped_more,omitempty" bson:"skipped_more,omitempty"`
	// Model is the dream model ("" when none is configured: the generative stages did not run);
	// ModelCalls counts the calls this run made (at most MEMORY_DREAM_MODEL_CALLS).
	Model      string `json:"model,omitempty" bson:"model,omitempty"`
	ModelCalls int    `json:"model_calls" bson:"model_calls"`
	seen       map[string]int64
	since      *time.Time // the previous run: generative stages look at memories changed after it
	id         string     // the stored report's id, set when the run starts
}

// DreamChange is one automatic change. Rows hold what undo needs; the rest is the readable summary.
type DreamChange struct {
	Op         string     `json:"op" bson:"op"` // approve | edit_approve | reject | supersede | expire | archive | resolve | merge | insight | relate | promote_skill | demote_skill
	Target     string     `json:"target" bson:"target"`
	Reason     string     `json:"reason" bson:"reason"`
	Confidence float64    `json:"confidence" bson:"confidence"`
	Before     string     `json:"before" bson:"before"` // status before ("" when the change created the row)
	After      string     `json:"after" bson:"after"`   // status after
	UndoneAt   *time.Time `json:"undone_at,omitempty" bson:"undone_at,omitempty"`
	UndoneBy   string     `json:"undone_by,omitempty" bson:"undone_by,omitempty"`
	Rows       []dreamRow `json:"-" bson:"rows"`
}

// dreamRow is one row a change wrote: its status before ("" when the change created it) and the revision
// the change left, read in the changing transaction. No text: reports live in jobs, which erasure skips.
type dreamRow struct {
	Collection    string `bson:"collection"`
	ID            string `bson:"id"`
	BeforeStatus  string `bson:"before_status,omitempty"`
	AfterRevision int64  `bson:"after_revision"`
	// BeforeRevision ties a row to an earlier change of the same run, so undoing both works.
	BeforeRevision int64 `bson:"before_revision,omitempty"`
	// BeforeKind and BeforeRule are a memory's kind and rule: one that replaces a rule takes them over (keepRule).
	BeforeKind string `bson:"before_kind,omitempty"`
	BeforeRule string `bson:"before_rule,omitempty"`
	// BeforeConflict is the open conflict a resolved member was held in; undo holds it there again.
	BeforeConflict string `bson:"before_conflict,omitempty"`
	// BeforeActive is a skill header's active version before a promotion (Header marks such a row).
	Header       bool   `bson:"header,omitempty"`
	BeforeActive string `bson:"before_active,omitempty"`
}

// DreamSkip is an item the run left for a person, with why.
type DreamSkip struct {
	Target     string  `json:"target" bson:"target"`
	Reason     string  `json:"reason" bson:"reason"`
	Confidence float64 `json:"confidence,omitempty" bson:"confidence,omitempty"`
}

type dreamSettings struct {
	auto                   bool
	idle, every, timeLimit time.Duration
	items, modelCalls      int
	minConfidence          float64
	// triples and tripleMin bound the triple stage (dream_triples.go).
	triples   int
	tripleMin float64
}

type dreamRunKey struct{}

// dreamRunning reports whether ctx belongs to a dream run (set only by runDream, never by a request).
func dreamRunning(ctx context.Context) bool {
	id, _ := ctx.Value(dreamRunKey{}).(string)
	return id != ""
}

// dreamConfig reads MEMORY_DREAM (auto by default, manual turns it off), MEMORY_DREAM_IDLE (30m),
// MEMORY_DREAM_EVERY (24h), MEMORY_DREAM_ITEMS (50 changes and 50 skips per run), MEMORY_DREAM_TIME
// (60s, at most 80s so a run ends inside one worker iteration), MEMORY_DREAM_MIN_CONFIDENCE (0.7) and
// MEMORY_DREAM_MODEL_CALLS (12 model calls per run, 0 turns the generative stages off). Invalid values
// keep the default.
func dreamConfig() dreamSettings {
	set := dreamSettings{
		auto:          settingAuto("MEMORY_DREAM", "manual"),
		idle:          SettingIn("MEMORY_DREAM_IDLE", time.Minute, 24*time.Hour, 30*time.Minute, time.ParseDuration),
		every:         SettingIn("MEMORY_DREAM_EVERY", time.Hour, 30*24*time.Hour, 24*time.Hour, time.ParseDuration),
		timeLimit:     SettingIn("MEMORY_DREAM_TIME", time.Second, 80*time.Second, time.Minute, time.ParseDuration),
		items:         SettingIn("MEMORY_DREAM_ITEMS", 1, 500, 50, strconv.Atoi),
		modelCalls:    SettingIn("MEMORY_DREAM_MODEL_CALLS", 0, 100, 12, strconv.Atoi),
		minConfidence: SettingIn("MEMORY_DREAM_MIN_CONFIDENCE", 0.5, 1, 0.7, ParseFraction),
	}
	dreamTripleConfig(&set)
	return set
}

// dreamReview: an automated review from inside a dream run, by the worker (a service principal). The
// time-limited review grant (memoryReviewerAllowed) is not asked: MEMORY_DREAM governs the dream.
func dreamReview(ctx context.Context, review *CandidateReviewInput, d Decision) bool {
	return review.Automated && d.Role == roleService && dreamRunning(ctx) && dreamConfig().auto
}

// reviewerMayDecide: an explicit review by a person, or an automated one from the worker's dream run.
func reviewerMayDecide(ctx context.Context, review *CandidateReviewInput, d Decision) bool {
	return dreamReview(ctx, review, d) || reconcileReview(review, d) || !review.Automated && d.Role == roleHuman
}

func dreamJobID(scope Scope) string { return "dream-" + ContentHash(structuredText(scope)) }

// noteDreamActivity moves the scope's dream past the next idle window. Best effort: the write that
// called it never fails on it. Activity while a run holds the lease is picked up when the run ends.
func (s *Service) noteDreamActivity(ctx context.Context, scope Scope) {
	set := dreamConfig()
	if !set.auto || s.Repo == nil || ctx.Err() != nil || dreamRunning(ctx) {
		return
	}
	queue := func() error {
		return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return queueDream(ctx, tx, scope, set, time.Now().UTC())
		})
	}
	err := queue()
	if errors.Is(err, ErrConflict) {
		err = queue() // two first writes raced to insert the job
	}
	if err != nil {
		slog.Debug("dream not queued", "error", err)
	}
}

func queueDream(ctx context.Context, tx Tx, scope Scope, set dreamSettings, now time.Time) error {
	id := dreamJobID(scope)
	job, err := tx.Get(ctx, colJobs, scope, id)
	if errors.Is(err, ErrNotFound) {
		job = Record{ID: id, Scope: scope, Kind: dreamJobKind, Status: JobStatusDone, CreatedAt: now, Dream: &DreamJob{}}
	} else if err != nil {
		return err
	}
	if job.Kind != dreamJobKind || job.Dream == nil || job.Status == JobStatusRunning {
		return nil
	}
	state := *job.Dream
	if job.Status != JobStatusPending || state.FirstActivity == nil {
		state.FirstActivity = &now
		job.Status, job.Attempts = JobStatusPending, 0
	}
	state.LastActivity = &now
	at := now.Add(set.idle)
	if late := state.FirstActivity.Add(set.every); late.Before(at) {
		at = late // never quiet: the schedule runs it anyway
	}
	job.RunAt, job.Dream, job.UpdatedAt = &at, &state, now
	if job.Revision == 0 {
		job.Revision = 1
		return tx.Insert(ctx, colJobs, job)
	}
	prev := job.Revision
	job.Revision++
	return tx.Replace(ctx, colJobs, job, prev)
}

// runDream runs one dream while it holds the scope's dream lock (dream_lock.go); errDreamBusy when
// another runner holds it, and then nothing is written.
func (s *Service) runDream(ctx context.Context, workerToken string, job Record) error {
	return s.withDreamLock(ctx, job.Scope, func() error { return s.runDreamLocked(ctx, workerToken, job) })
}

// runDreamLocked runs one dream with the worker's credentials and stores the job: pending again after
// the next idle window when a stage hit its limit or new work arrived, after every when it left new
// items for a person, else done.
func (s *Service) runDreamLocked(ctx context.Context, workerToken string, job Record) error {
	set := dreamConfig()
	state := DreamJob{}
	if job.Dream != nil {
		state = *job.Dream
	}
	started := time.Now().UTC()
	run := &DreamRun{Outcome: "manual", StartedAt: started, seen: state.Skipped, since: state.Since}
	if set.auto {
		run.Trigger = "idle"
		if state.LastActivity != nil && state.LastActivity.Add(set.idle).After(started) {
			run.Trigger = "schedule"
		}
		var err error
		if run, err = s.dream(ctx, workerToken, job.Scope, set, run); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	state.LastRun, state.Outcome, state.FirstActivity, state.Skipped = &now, run.Outcome, nil, run.seen
	if run.Outcome == "ok" {
		state.Since = &started // the generative stages saw everything changed before this run began
	}
	next, due := now.Add(set.every), set.auto && len(run.Skipped) > 0
	if set.auto && (run.Outcome == "item_limit" || run.Outcome == "time_limit" || run.Outcome == "model_limit" || s.newCandidateSince(ctx, job.Scope, started)) {
		next, due = now.Add(set.idle), true
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colJobs, job.Scope, job.ID)
		if err != nil {
			return err
		}
		if cur.Revision != job.Revision || cur.LeaseToken != job.LeaseToken {
			return ErrConflict // the lease was lost (cancelled or reclaimed)
		}
		cur.Status, cur.RunAt, cur.LeaseToken, cur.LeaseUntil, cur.UpdatedAt = JobStatusPending, &next, "", time.Time{}, now
		if due {
			state.FirstActivity = &now
		} else {
			cur.Status, cur.RunAt = JobStatusDone, nil
		}
		cur.Attempts, cur.Dream = 0, &state
		prev := cur.Revision
		cur.Revision++
		return tx.Replace(ctx, colJobs, cur, prev)
	})
}

// newCandidateSince includes open maintenance proposals: both kinds of writes
// notify the dream scheduler, including while its current job is running.
func (s *Service) newCandidateSince(ctx context.Context, scope Scope, at time.Time) bool {
	for _, kind := range [][2]string{{"memory_candidates", "candidate"}, {colMaintenance, maintenanceOpen}} {
		rows, err := s.Repo.ListRecordsByStatus(ctx, scope, kind[0], kind[1], 1)
		if err == nil && len(rows) == 1 && rows[0].UpdatedAt.After(at) {
			return true
		}
	}
	return false
}

// dreamer is one run in progress.
type dreamer struct {
	s          *Service
	token      string
	scope      Scope
	set        dreamSettings
	principal  string
	runID      string
	run        *DreamRun
	known      map[string]int64 // skips earlier runs logged
	deadline   time.Time
	stageFrom  int        // changes before the current stage
	stageEnd   time.Time  // the current stage's share of the time limit
	limit      string     // the first limit a stage hit
	since      *time.Time // the previous run, nil before the first
	demotedNow []string   // skills this run took a version back from
	// role and reconcile are set only by a write-time reconcile (capture_reconcile.go): the caller's
	// role decides and the review is the caller's own; a dream run is the worker's (service).
	role      string
	reconcile bool
	// ordered: the user ordered the one claim this run settles to be remembered (activateInstantly).
	ordered bool
}

// dream checks the worker's grants, stores the run report and applies what it may. Each stage (pair
// proposals, open contradictions, review entries, merging paraphrases, insights, skill promotion,
// relation triples, expiry, archiving) gets its own item limit and an even share of the time left, so a full first stage never
// starves the others. The generative stages share the run's model calls (dream_model.go).
func (s *Service) dream(ctx context.Context, token string, scope Scope, set dreamSettings, run *DreamRun) (*DreamRun, error) {
	run.Outcome, run.Changes, run.Skipped = "running", []DreamChange{}, []DreamSkip{}
	d := &dreamer{s: s, token: token, scope: scope, set: set, run: run, known: run.seen, since: run.since, runID: "dream-run-" + ID(), deadline: run.StartedAt.Add(set.timeLimit)}
	run.seen, run.id = map[string]int64{}, d.runID
	for _, action := range dreamGrants {
		who, err := s.authorize(ctx, token, action, scope, "", "")
		if errors.Is(err, ErrDenied) || err == nil && who.Role != roleService {
			slog.Warn("dream: the worker token lacks a grant; see guide/server.md", "action", action)
			run.Outcome = "denied:" + action
			return run, d.save(ctx, true)
		}
		if err != nil {
			return nil, err
		}
		d.principal = who.PrincipalID
	}
	if err := d.save(ctx, true); err != nil {
		return nil, err
	}
	// A worker without db:read sees no rows at all and would report an empty ok run.
	if _, err := s.Repo.Get(ctx, colJobs, scope, d.runID); errors.Is(err, ErrNotFound) {
		slog.Warn("dream: the worker cannot read the rows it writes; grant its principal db:read (guide/server.md)", "scope", scope.ProjectID)
		return nil, errors.Join(ErrDenied, errors.New("dream worker lacks db:read"))
	} else if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, dreamRunKey{}, d.runID)
	if d.modelReady() {
		run.Model = s.DreamModel.Model
	}
	steps := []func(context.Context) error{d.maintenance, d.contradictions, d.candidates, d.consolidate, d.insights, d.triples, d.skills, d.expire, d.archive}
	for i, step := range steps {
		now := time.Now()
		d.stageFrom, d.stageEnd = len(run.Changes), now.Add(d.deadline.Sub(now)/time.Duration(len(steps)-i))
		if err := step(ctx); err != nil {
			return nil, err
		}
	}
	run.Outcome = "ok"
	if d.limit != "" {
		run.Outcome = d.limit
	}
	now := time.Now().UTC()
	run.FinishedAt = &now
	return run, d.save(ctx, false)
}

// stop says whether the current stage reached its item limit or its time; skips never count.
func (d *dreamer) stop() bool {
	limit := ""
	switch {
	case len(d.run.Changes)-d.stageFrom >= d.set.items:
		limit = "item_limit"
	case time.Now().After(d.stageEnd):
		limit = "time_limit"
	default:
		return false
	}
	d.hit(limit)
	return true
}

// hit remembers the first limit the run reached: its outcome.
func (d *dreamer) hit(limit string) {
	if d.limit == "" {
		d.limit = limit
	}
}

// save writes the run report; it is written after every change so a crash leaves what was applied logged.
// The first save also drops the scope's oldest reports past dreamRunsMax.
func (d *dreamer) save(ctx context.Context, first bool) error {
	var old []Record
	if first {
		runs, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, colJobs, dreamRunStatus, dreamScanMax)
		if err != nil {
			return err
		}
		// An instant activation's run stays while it can still be undone (capture_instant.go).
		now := time.Now().UTC()
		runs = slices.DeleteFunc(runs, func(r Record) bool { return instantKept(r, now) })
		slices.SortFunc(runs, func(a, b Record) int { return b.CreatedAt.Compare(a.CreatedAt) })
		if len(runs) >= dreamRunsMax {
			old = runs[dreamRunsMax-1:]
		}
	}
	return d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		now := time.Now().UTC()
		if first {
			for _, r := range old {
				if err := tx.Delete(ctx, colJobs, d.scope, r.ID, r.Revision); err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			return tx.Insert(ctx, colJobs, Record{ID: d.runID, Scope: d.scope, Kind: dreamJobKind, Status: dreamRunStatus, Revision: 1, CreatedAt: d.run.StartedAt, UpdatedAt: now, CreatedBy: d.principal, CreatedByType: roleService, DreamRun: d.run})
		}
		cur, err := tx.Get(ctx, colJobs, d.scope, d.runID)
		if err != nil {
			return err
		}
		prev := cur.Revision
		cur.DreamRun, cur.UpdatedAt, cur.Revision = d.run, now, prev+1
		return tx.Replace(ctx, colJobs, cur, prev)
	})
}

// skipped: an earlier run already left this item, at this revision, for a person. It stays remembered.
func (d *dreamer) skipped(target string, revision int64) bool {
	if rev, ok := d.known[target]; ok && rev == revision {
		d.run.seen[target] = revision
		return true
	}
	return false
}

// remember marks target as handled at revision without reporting it, so a later run passes it by
// (skipped) until it changes: a run cut short does not ask the model about it again.
func (d *dreamer) remember(target string, revision int64) {
	if len(d.run.seen) < 2*dreamScanMax {
		d.run.seen[target] = revision
	}
}

// skip leaves an item for a person: logged (up to the item limit, then counted) and remembered.
func (d *dreamer) skip(target string, revision int64, reason string, confidence float64) {
	d.skipAs(target, target, revision, reason, confidence)
}

// skipAs is skip with the item remembered under key, which may differ from the reported target.
func (d *dreamer) skipAs(key, target string, revision int64, reason string, confidence float64) {
	d.remember(key, revision)
	d.reportSkip(target, reason, confidence)
}

func (d *dreamer) reportSkip(target, reason string, confidence float64) {
	if len(d.run.Skipped) >= d.set.items {
		d.run.SkippedMore++
		return
	}
	d.run.Skipped = append(d.run.Skipped, DreamSkip{Target: target, Reason: reason, Confidence: confidence})
}

// snapshot reads the rows a change is about to write: their status for undo ("" for a row the change
// creates) and the records themselves for the run's checks, which are not stored.
func (d *dreamer) snapshot(ctx context.Context, refs ...Ref) ([]dreamRow, []*Record, error) {
	rows, recs := make([]dreamRow, len(refs)), make([]*Record, len(refs))
	for i, ref := range refs {
		rows[i] = dreamRow{Collection: ref.Collection, ID: ref.ID}
		r, err := d.s.Repo.Get(ctx, ref.Collection, d.scope, ref.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		rows[i].BeforeStatus, rows[i].BeforeRevision, recs[i] = r.Status, r.Revision, &r
		if ref.Collection == colMemories {
			rows[i].BeforeKind, rows[i].BeforeRule = r.Kind, ruleOf(r)
		}
	}
	return rows, recs, nil
}

// afterRevisions reads the revisions a change left, inside the changing transaction, so a later edit
// is never taken for the dream's own.
func afterRevisions(ctx context.Context, tx Tx, scope Scope, rows []dreamRow) error {
	for i := range rows {
		if rows[i].Collection == dreamRelationRows {
			continue // a graph relation has no revision; undo matches it by its run
		}
		r, err := tx.Get(ctx, rows[i].Collection, scope, rows[i].ID)
		if err != nil {
			return err
		}
		rows[i].AfterRevision = r.Revision
	}
	return nil
}

// logInTx appends c to the stored report inside the transaction that applies it, so no change is ever
// applied without the log entry undo reads. The rows get their after revisions there. Once the
// transaction commits, the caller adds c to d.run with logged.
func (d *dreamer) logInTx(ctx context.Context, tx Tx, c *DreamChange, rows []dreamRow) error {
	if err := afterRevisions(ctx, tx, d.scope, rows); err != nil {
		return err
	}
	if c.Before == "" {
		c.Before = rows[0].BeforeStatus
	}
	c.Rows = rows
	cur, err := tx.Get(ctx, colJobs, d.scope, d.runID)
	if err != nil {
		return err
	}
	run := *d.run
	run.Changes = append(slices.Clone(d.run.Changes), *c)
	prev := cur.Revision
	cur.DreamRun, cur.UpdatedAt, cur.Revision = &run, time.Now().UTC(), prev+1
	return tx.Replace(ctx, colJobs, cur, prev)
}

// logged adds a committed change to the run in memory, as logInTx stored it.
func (d *dreamer) logged(c DreamChange) { d.run.Changes = append(d.run.Changes, c) }

// changed reports an error that means the item moved under the run: skip it, never retry the run.
func changed(err error) bool {
	return errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, errMemoryChanged) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrDenied)
}

// userStated: the evidence is the user's own message. The dream never retires one for a memory that is
// only an inference. (Approved-by-a-person is not enough: until now every memory was.)
func userStated(r Record) bool {
	return r.MemoryContext != nil && r.MemoryContext.EvidenceKind == "user_statement"
}

// mayRetire: automation may retire old for next. What a person wrote or stated, or a standing rule,
// gives way only to the user's own words. An agent can call a claim the user's words without showing
// it (basis explicit_user), so on an agent's credential that is not enough against what the person
// wrote themselves, a shown statement or a rule.
func mayRetire(next, old Record) bool {
	switch {
	case !humanPinned(old) || userStated(next):
		return true
	case !statedByUser(next):
		return false
	}
	return next.CreatedByType == roleHuman || old.CreatedByType != roleHuman && !userStated(old) && ruleOf(old) == ""
}

// retireRefused is why next may not retire old, for the report ("" when it may).
func retireRefused(next, old Record) string {
	switch {
	case mayRetire(next, old):
		return ""
	case userStated(old):
		return "would_retire_user_statement"
	}
	return "needs_person"
}

// maintenanceConfidence is how sure a nightly pair proposal is, by its reason code.
var maintenanceConfidence = map[string]float64{"same_meaning": 0.9, "newer_replaces_older": 0.8, "more_specific": 0.75}

// maintenance accepts open pair proposals: the kept memory supersedes the retired one, as a person's accept does.
func (d *dreamer) maintenance(ctx context.Context) error {
	rows, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, colMaintenance, maintenanceOpen, maintenanceListLimit)
	if err == nil {
		rows, err = d.closeOutdated(ctx, rows)
	}
	if err != nil {
		return err
	}
	for _, r := range rows {
		target := colMaintenance + "/" + r.ID
		if slices.Contains(r.Tags, dreamUndoneTag) || d.skipped(target, r.Revision) {
			continue
		}
		if d.stop() {
			return nil
		}
		if agreementOnly(*r.Maintenance) {
			d.skip(target, r.Revision, "needs_person:"+r.Maintenance.Type, 0)
			continue
		}
		if err := d.acceptPair(ctx, r, *r.Maintenance); err != nil {
			return err
		}
	}
	return nil
}

// closeOutdated ends the open proposals whose memories changed since, and returns the others. Nobody can answer
// one any more: a decision on it is refused and the app does not show it, yet it would stay open for good.
func (d *dreamer) closeOutdated(ctx context.Context, rows []Record) ([]Record, error) {
	open := []Record{}
	for _, r := range rows {
		if r.Maintenance == nil {
			continue
		}
		stands := false
		err := d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			err := checkProposalMemories(ctx, tx, MaintenanceInput{Scope: d.scope, Proposal: *r.Maintenance})
			if stands = !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound); stands {
				return err
			}
			_, err = closeMaintenanceTx(ctx, tx, d.scope, r, maintenanceStale, "", d.principal, roleService)
			return err
		})
		if err != nil && !changed(err) { // decided meanwhile
			return nil, err
		}
		if stands {
			open = append(open, r)
		}
	}
	return open, nil
}

func (d *dreamer) acceptPair(ctx context.Context, r Record, p MaintenanceProposal) error {
	target, confidence := colMaintenance+"/"+r.ID, maintenanceConfidence[p.Reason]
	if confidence < d.set.minConfidence {
		d.skip(target, r.Revision, "low_confidence", confidence)
		return nil
	}
	rows, recs, err := d.snapshot(ctx, p.Retire, p.Keep, Ref{Collection: colMaintenance, ID: r.ID})
	if err != nil {
		return err
	}
	if recs[0] == nil || recs[1] == nil {
		d.skip(target, r.Revision, "memory_missing", confidence)
		return nil
	}
	if reason := retireRefused(*recs[1], *recs[0]); reason != "" {
		d.skip(target, r.Revision, reason, confidence) // the proposal stays open for a person
		return nil
	}
	mark := supersedeInput(d.scope, r, "accept")
	c := DreamChange{Op: "supersede", Target: colMemories + "/" + p.Retire.ID, Reason: p.Type + ":" + p.Reason + " kept " + p.Keep.ID, Confidence: confidence, After: "superseded"}
	err = d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if _, err := decideInTx(ctx, tx, d.scope, r, &mark, nil, nil, "accepted", "accept", d.principal, roleService); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &c, rows)
	})
	if changed(err) {
		d.skip(target, r.Revision, "changed", confidence)
		return nil
	} else if err != nil {
		return err
	}
	d.logged(c)
	return nil
}

// candidateJudgement is what the dream does with one classified candidate.
type candidateJudgement struct {
	action     string // approve | edit_approve | reject | supersede | skip (contradiction until decided)
	content    string
	reason     string // a code and ids only: reports keep no memory text
	confidence float64
	op         string                   // the logged op when it differs from action (merge, insight)
	replaces   []string                 // memories the approved one supersedes
	conflict   *CandidateReviewConflict // the open conflict the review settles, for a held correction
	open       bool                     // a skip not to remember: it ends with a conflict of another memory, not with a change of the candidate
}

var riskConfidence = map[string]float64{"low": 0.9, "medium": 0.7, "high": 0.3}

// autoPromoteConfidence is MEMORY_AUTO_PROMOTE_CONFIDENCE (0.85, from 0.5 to 1): the confidence at
// which a candidate no reviewer has judged yet is activated without waiting.
func autoPromoteConfidence() float64 {
	return SettingIn("MEMORY_AUTO_PROMOTE_CONFIDENCE", 0.5, 1, 0.85, ParseFraction)
}

// unreviewedAction decides a candidate no reviewer has looked at yet. Only what the person said
// outright, or what the classifier is sure of, is activated now; the rest waits for the automated
// reviewer, not for a person. Below the dream's own floor the caller reports low_confidence.
func unreviewedAction(c Record, confidence, minConfidence float64) (string, string) {
	if statedByUser(c) || confidence >= autoPromoteConfidence() || confidence < minConfidence {
		return "approve", "auto_promoted " + c.Classification.Risk + " risk" + heuristicNote(c)
	}
	return "skip", "awaiting_review"
}

// statedByUser reports a claim taken from the person's own explicit words (basis explicit_user).
func statedByUser(r Record) bool { return slices.Contains(r.Tags, "basis:explicit_user") }

// classifiedConfidence is the confidence a candidate's risk call gives. A failed meaning check lowers it;
// a heuristic call on a claim the person did not state stays below the auto-promote confidence.
func classifiedConfidence(c Record) float64 {
	confidence := riskConfidence[c.Classification.Risk]
	for _, check := range c.Classification.Semantic {
		if !check.OK {
			confidence -= 0.2
			break
		}
	}
	if heuristicJudged(c) && !statedByUser(c) {
		confidence = min(confidence, autoPromoteConfidence()-0.01)
	}
	return confidence
}

// judgeCandidate turns the classifier's stored advice into an action. A verdict decides whatever the risk;
// the confidence of the risk call counts only while there is none.
func judgeCandidate(c Record, minConfidence float64) candidateJudgement {
	if j, ok := settledByRule(c); ok {
		return j
	}
	cl := c.Classification
	if cl == nil {
		return candidateJudgement{action: "skip", reason: "not_classified"}
	}
	j := candidateJudgement{confidence: classifiedConfidence(c)}
	verdict := ""
	if cl.Verdict != nil {
		verdict = cl.Verdict.Action
	}
	verdict = ownWords(c, verdict)
	if verdict == "fix" { // also the wording of a newer version or of the current side of a contradiction
		j.content = cl.Verdict.Text
	}
	switch {
	case verdict == "discard":
		j.action, j.reason = "reject", "not_worth_keeping"
	case cl.Relation == "contradiction":
		j.action, j.reason = "contradiction", "contradicts "+cl.DupHint // dream_contradiction.go decides which is current
	case cl.Relation == "duplicate" || verdict == "merge":
		j.action, j.reason = "reject", "duplicate of "+cmp.Or(cl.DupHint, "a memory")
	case cl.Relation == "newer_version":
		j.action, j.reason, j.replaces = "supersede", "newer version of "+cl.DupHint, []string{cl.DupHint}
	case verdict == "fix" && j.content != "":
		j.action, j.reason = "edit_approve", "reworded"
	case verdict == "keep":
		j.action, j.reason = "approve", "classified "+cl.Risk+" risk"
	case verdict == "":
		j.action, j.reason = unreviewedAction(c, j.confidence, minConfidence)
	default:
		j.action, j.reason = "skip", "no_verdict"
	}
	if verdict == "" && j.action != "skip" && j.action != "contradiction" && cl.Relation != "duplicate" && j.confidence < minConfidence {
		j.action, j.reason = "skip", "low_confidence"
	}
	return leftForPerson(c, unsaved(c, verdict, j))
}

// leftForPerson takes back a judgement that is not automation's to make.
func leftForPerson(c Record, j candidateJudgement) candidateJudgement {
	switch j.action {
	case "skip":
		return j
	case "reject":
		if ruleOf(c) == "" || !orderedByUser(c) { // a rule the user ordered is not dropped behind their back
			return j
		}
	default:
		// What reads like an order to an AI waits for a person, whoever is said to have stated it: the capture sets the basis, not proof.
		// What an order to remember is held for was left to them before (settledByRule).
		if !readsLikeInstruction(c) {
			return j
		}
	}
	j.action, j.reason = "skip", "needs_person"
	return j
}

// candidates settles classified review candidates through the review path a person uses.
func (d *dreamer) candidates(ctx context.Context) error {
	rows, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, "memory_candidates", "candidate", dreamScanMax)
	if err != nil {
		return err
	}
	for _, c := range rows {
		target := "memory_candidates/" + c.ID
		// Lessons learned from runs wait as candidates for skill promotion (dream_skill.go); held ones for their conflict.
		if slices.Contains(c.Tags, dreamUndoneTag) || awaitsPromotion(c) || c.ConflictID != "" {
			continue
		}
		// An unclassified candidate gets the server's heuristic risk call (dream_heuristic.go).
		c = classifyByRule(c)
		key := candidateSkipKey(c)
		if d.skipped(key, c.Revision) {
			continue
		}
		if d.stop() {
			return nil
		}
		j, err := d.judge(ctx, c)
		if err != nil {
			return err
		}
		if j.action == "skip" && j.open {
			d.reportSkip(target, j.reason, j.confidence)
			continue
		}
		if j.action == "skip" {
			d.skipAs(key, target, c.Revision, j.reason, j.confidence)
			continue
		}
		if err := d.settle(ctx, c, j); err != nil {
			return err
		}
	}
	return nil
}

var dreamAfter = map[string]string{"approve": "active", "edit_approve": "active", "supersede": "active", "reject": "rejected"}

// settle applies one judgement through the review path a person uses. An approval that replaces
// memories supersedes each of them, and the change is logged, in the review's own transaction. When the
// supersession is refused, a newer version is approved on its own; a merge or an insight, which only
// exists to replace, is not approved at all. An inferred claim that may not replace what stands is rejected.
func (d *dreamer) settle(ctx context.Context, c Record, j candidateJudgement) error {
	target := "memory_candidates/" + c.ID
	refs := []Ref{{Collection: "memory_candidates", ID: c.ID}}
	if j.action != "reject" {
		refs = []Ref{{Collection: colMemories, ID: c.ID}} // the approved memory takes the candidate's id
	}
	for _, id := range j.replaces {
		refs = append(refs, Ref{Collection: colMemories, ID: id})
	}
	rows, recs, err := d.snapshot(ctx, refs...)
	if err != nil {
		return err
	}
	if reason := retireRefusal(c, j, recs[1:]); reason != "" {
		if other, ok := settledRefusal(c, j, recs[1:], reason); ok {
			return d.settle(ctx, c, other)
		}
		if j.op == "" && slices.ContainsFunc(recs[1:], conflicted) {
			d.reportSkip(target, reason, j.confidence)
			return nil
		}
		d.skipAs(candidateSkipKey(c), target, c.Revision, reason, j.confidence)
		return nil
	}
	err = d.review(ctx, c, j, recs[1:], rows)
	if errors.Is(err, errReplaceRefused) && j.op == "" {
		d.skip(colMemories+"/"+recs[1].ID, recs[1].Revision, "supersede_refused", j.confidence) // the approval stands alone
		err = d.review(ctx, c, j, nil, rows[:1])
	}
	switch {
	case errors.Is(err, errReplaceRefused):
		d.skipAs(candidateSkipKey(c), target, c.Revision, j.op+"_refused", j.confidence)
		return nil
	case changed(err) || errors.Is(err, ErrSecretDetected):
		d.skipAs(candidateSkipKey(c), target, c.Revision, "review_refused", j.confidence)
		return nil
	}
	return err
}

// errReplaceRefused: a memory an approval would supersede moved; the whole review is rolled back.
var errReplaceRefused = errors.New("dream: replaced memory changed")

// review decides c and, in the same transaction, supersedes olds with the approved memory and logs the change.
func (d *dreamer) review(ctx context.Context, c Record, j candidateJudgement, olds []*Record, rows []dreamRow) error {
	in := CandidateReviewInput{Automated: d.role != roleHuman, reconcile: d.reconcile, ordered: d.ordered, counted: dreamDecision(d.reconcile, c, j.action), Conflict: j.conflict, Scope: d.scope, ExpectedRevision: c.Revision, Action: j.action, Content: j.content, OperationID: d.runID + "." + strconv.Itoa(len(d.run.Changes)+len(d.run.Skipped)+d.run.SkippedMore)}
	switch j.action {
	case "reject":
		in.Reason = "dream: " + j.reason
	case "supersede":
		in.Action = "approve"
		if j.content != "" {
			in.Action = "edit_approve"
		}
	}
	change := DreamChange{Op: cmp.Or(j.op, j.action), Target: "memory_candidates/" + c.ID, Reason: j.reason, Confidence: j.confidence, Before: c.Status, After: dreamAfter[j.action]}
	in.inTx = func(ctx context.Context, tx Tx, settled Record) error {
		if err := d.supersedeWith(ctx, tx, settled.ID, olds, j.reason); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &change, rows)
	}
	if _, err := d.s.ReviewCandidate(ctx, d.token, c.ID, in); err != nil {
		return err
	}
	d.logged(change)
	return nil
}

// retireRefusal: why the memories an approval would replace must stay ("" when none). The dream
// never retires what a person wrote or stated, or a standing rule, unless the replacing claim is the
// user's own statement (mayRetire): a classifier's newer_version or a contradiction settled by time
// leaves it standing (settledRefusal), and a merge or an insight (text the dream's
// model wrote) never replaces it at all (consolidate leaves such memories out of its groups). A
// write-time reconcile (op supersede) is left to its own refusal, which knows whether a person asked.
func retireRefusal(c Record, j candidateJudgement, olds []*Record) string {
	modelText := j.op == "merge" || j.op == "insight"
	for _, old := range olds {
		if old == nil || old.Status != statusActive || old.ConflictID != "" {
			return "replaced_memory_gone"
		}
		reason := retireRefused(c, *old)
		if reason == "would_retire_user_statement" || reason != "" && j.op == "" {
			return reason
		}
		if humanPinned(*old) && modelText {
			return "needs_person"
		}
	}
	return ""
}

// proposeRetire leaves the retirement of olds to a person, as propose_invalidation does. Best effort:
// the candidate waits in review anyway.
func (d *dreamer) proposeRetire(ctx context.Context, olds []*Record, reason string) {
	for _, old := range olds {
		if old == nil {
			continue
		}
		ref := Ref{Collection: colMemories, ID: old.ID, Revision: old.Revision}
		_, _ = d.s.ProposeMaintenance(ctx, d.token, MaintenanceInput{Scope: d.scope, Proposal: MaintenanceProposal{Type: invalidationType, Memory: &ref, Reason: reason}})
	}
}

// supersedeWith supersedes every old memory with the memory next, inside the review's transaction. The new
// memory keeps the reach the old ones share.
func (d *dreamer) supersedeWith(ctx context.Context, tx Tx, next string, olds []*Record, reason string) error {
	shared := !slices.ContainsFunc(olds, func(old *Record) bool { return !sameReach(*old, *olds[0]) })
	for _, old := range olds {
		cur, err := tx.Get(ctx, colMemories, d.scope, next)
		if err != nil {
			return err
		}
		if shared && cur.Reach == "" && old.Reach != "" {
			keepReach(*old, &cur)
			if err = tx.Replace(ctx, colMemories, cur, cur.Revision); err != nil {
				return err
			}
		}
		mark := ConflictInput{Scope: d.scope, Memories: []Ref{{Collection: colMemories, ID: old.ID, Revision: old.Revision}, {Collection: colMemories, ID: cur.ID, Revision: cur.Revision}},
			Action: "mark", Hold: "both", Reason: "dream: " + reason}
		if err = supersedeInTx(ctx, tx, mark, d.principal, cmp.Or(d.role, roleService)); changed(err) {
			return errors.Join(errReplaceRefused, err)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// expire retires active memories whose expiry passed: recall already leaves them out, the status says so.
// shortcut: reads the newest dreamScanMax active memories; add an expires_at query if a scope outgrows it.
func (d *dreamer) expire(ctx context.Context) error {
	rows, err := d.s.Repo.ListRecordsByStatus(ctx, d.scope, colMemories, statusActive, dreamScanMax)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, r := range rows {
		if r.ExpiresAt == nil || r.ExpiresAt.After(now) || r.ConflictID != "" || slices.Contains(r.Tags, dreamUndoneTag) {
			continue
		}
		if d.stop() {
			return nil
		}
		if err := d.expireOne(ctx, r, now); err != nil {
			return err
		}
	}
	return nil
}

// expireOne moves one expired memory to expired and logs it; a memory changed meanwhile is skipped.
func (d *dreamer) expireOne(ctx context.Context, r Record, now time.Time) error {
	c := DreamChange{Op: "expire", Target: colMemories + "/" + r.ID, Reason: "expired " + r.ExpiresAt.Format(time.RFC3339), Confidence: 1, After: "expired"}
	err := d.s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colMemories, d.scope, r.ID)
		if err != nil {
			return err
		}
		if cur.Revision != r.Revision || cur.Status != statusActive {
			return ErrConflict
		}
		cur.Status, cur.Revision, cur.UpdatedAt = "expired", r.Revision+1, now
		if err = tx.Replace(ctx, colMemories, cur, r.Revision); err != nil {
			return err
		}
		if err = recordDecision(ctx, tx, d.scope, d.principal, "memory_expired", r.ID, countedAutomatic, ""); err != nil {
			return err
		}
		if err = audit(ctx, tx, d.scope, d.principal, "dream:expire:memories", r.ID); err != nil {
			return err
		}
		return d.logInTx(ctx, tx, &c, []dreamRow{{Collection: colMemories, ID: r.ID, BeforeStatus: r.Status, BeforeRevision: r.Revision}})
	})
	if changed(err) {
		d.skip(colMemories+"/"+r.ID, r.Revision, "changed", 1)
		return nil
	} else if err != nil {
		return err
	}
	d.logged(c)
	return nil
}
