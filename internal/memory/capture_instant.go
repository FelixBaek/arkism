package memory

// Instant activation: a space with activation "instant" (or a server with MEMORY_ACTIVATION=instant
// as the default) makes a captured claim active at capture, without waiting for the scope's dream,
// when the server's fixed rules call it low risk and the user stated it: basis explicit_user, nothing
// private, restricted, personal or secret (heuristicSensitive), no private marker, not a standing rule,
// not instruction-like, not a lesson or a progress log, and no extractor risk call above low. Everything
// else follows the normal dream path, unchanged.
//
// The activation goes through the dream's own review path as a one-item dream run with trigger
// "instant" (like a write-time reconcile, capture_reconcile.go): the same approval checks (secrets,
// defense rules, the caller's transition grants), audit, and a logged change with reason
// "instant (undo window)". A person undoes it like any dream change, through POST
// /v1/dream_runs/{id}/undo or POST /v1/memories/{id}/undo-activation, for MEMORY_INSTANT_UNDO_WINDOW
// (24h by default) after the capture; undo withdraws the memory and puts the claim back in review.
// After the window the memory stays correctable through the normal edit and forget paths.
//
// It never fails the capture: anything refused leaves the claim a review candidate.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"time"
)

const (
	activationDream   = "dream"
	activationInstant = "instant"
	// instantTrigger is the dream run trigger of an instant activation.
	instantTrigger = "instant"
	// instantReason is the logged reason of the change.
	instantReason = "instant (undo window)"
	// defaultInstantUndoWindow is how long an instant activation stays undoable (MEMORY_INSTANT_UNDO_WINDOW).
	defaultInstantUndoWindow = 24 * time.Hour
	instantRunPrefix         = "dream-run-instant-"
)

// activationModes are the values of the space setting activation ("" inherits).
var activationModes = []string{"", activationDream, activationInstant}

// ErrUndoWindowClosed: an instant activation is past its undo window; edit or forget the memory instead.
var ErrUndoWindowClosed = errors.New("undo_window_closed")

// serverActivation is MEMORY_ACTIVATION: instant, or dream (the default).
func serverActivation() string {
	if os.Getenv("MEMORY_ACTIVATION") == activationInstant {
		return activationInstant
	}
	return activationDream
}

// instantUndoWindow is MEMORY_INSTANT_UNDO_WINDOW, from one minute to 30 days (24h by default).
func instantUndoWindow() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("MEMORY_INSTANT_UNDO_WINDOW")); err == nil && d >= time.Minute && d <= 30*24*time.Hour {
		return d
	}
	return defaultInstantUndoWindow
}

// instantRunID is the run of a memory's instant activation: one per memory, found again by its id.
func instantRunID(memoryID string) string { return instantRunPrefix + memoryID }

// instantUndoClosed reports an instant run whose undo window has passed.
func instantUndoClosed(run *DreamRun, now time.Time) bool {
	return run != nil && run.Trigger == instantTrigger && now.Sub(run.StartedAt) > instantUndoWindow()
}

// instantKept reports an instant run still inside its undo window: the run list never drops it.
func instantKept(r Record, now time.Time) bool {
	return r.DreamRun != nil && r.DreamRun.Trigger == instantTrigger && !instantUndoClosed(r.DreamRun, now)
}

// instantRefusal is why cand may not activate at capture ("" when it may). The deterministic risk
// call (heuristicClassification) must be low, which also means the user stated it and nothing in it
// is sensitive.
func instantRefusal(cand Record) string {
	switch {
	case cand.Status != "candidate" || cand.ConflictID != "":
		return "not_candidate"
	case !statedByUser(cand):
		return "not_user_stated"
	case heuristicSensitive(cand):
		return "sensitive"
	case cand.Kind == "lesson" || cand.Kind == "episodic":
		return "kind"
	case ruleOf(cand) != "":
		return "standing_rule"
	case slices.Contains(cand.Tags, "review:instruction_like") || slices.Contains(cand.Tags, dreamUndoneTag):
		return "needs_review"
	case cand.Classification != nil && (cand.Classification.Risk != "low" || cand.Classification.Relation != ""):
		return "not_low_risk"
	case heuristicClassification(cand).Risk != "low":
		return "not_low_risk"
	}
	return ""
}

// activateInstantly approves cand now as a one-item dream run with trigger instant, under the
// caller, and reports whether it did and, when not, why.
func (s *Service) activateInstantly(ctx context.Context, token string, scope Scope, cand Record) (bool, string) {
	actor, ok := ctx.Value(requestActorKey{}).(Decision)
	if !ok || s.Repo == nil {
		return false, "not_eligible"
	}
	if reason := instantRefusal(cand); reason != "" {
		return false, reason
	}
	now := time.Now().UTC()
	set := dreamConfig()
	set.items = 1
	d := &dreamer{s: s, token: token, scope: scope, set: set, known: map[string]int64{}, runID: instantRunID(cand.ID),
		run:      &DreamRun{Trigger: instantTrigger, StartedAt: now, Outcome: "running", Changes: []DreamChange{}, Skipped: []DreamSkip{}, seen: map[string]int64{}},
		deadline: now.Add(reconcileTimeout()), principal: actor.PrincipalID, role: actor.Role, reconcile: true}
	if !(&reconciler{d: d, actor: actor, cand: cand}).permitted(ctx) {
		return false, "not_permitted"
	}
	if err := d.save(ctx, true); err != nil {
		return false, "not_applied"
	}
	err := d.settle(ctx, cand, candidateJudgement{action: "approve", reason: instantReason, confidence: riskConfidence["low"]})
	finished := time.Now().UTC()
	d.run.Outcome, d.run.FinishedAt = "ok", &finished
	_ = d.save(ctx, false) // best effort: the change and its log entry committed together (logInTx)
	if err != nil || len(d.run.Changes) != 1 {
		reason := "not_applied"
		if len(d.run.Skipped) > 0 {
			reason = d.run.Skipped[len(d.run.Skipped)-1].Reason
		}
		return false, reason
	}
	return true, ""
}

// UndoActivationInput names the scope of the memory whose instant activation is undone.
type UndoActivationInput struct {
	Scope Scope `json:"scope"`
}

// UndoActivation undoes a memory's instant activation inside its undo window: the memory is
// withdrawn and the claim waits in review again. A memory that was not activated instantly is not found.
func (s *Service) UndoActivation(ctx context.Context, token, id string, in UndoActivationInput) (DreamUndoResult, error) {
	if id == "" || len(id) > 256 {
		return DreamUndoResult{Undone: []int{}, Conflicts: []int{}}, ErrInvalid
	}
	return s.UndoDream(ctx, token, instantRunID(id), DreamUndoInput{Scope: in.Scope})
}

func registerUndoActivationHTTP(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/memories/{id}/undo-activation", func(w http.ResponseWriter, r *http.Request) {
		var in UndoActivationInput
		if !decode(w, r, &in) {
			return
		}
		v, e := s.UndoActivation(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, v, e)
	})
}
