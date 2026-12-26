package memory

// Instant activation: a space with activation "instant" (or a server with MEMORY_ACTIVATION=instant
// as the default) makes a captured claim active at capture, without waiting for the scope's dream,
// when the server's fixed rules call it low risk and the user stated it: basis explicit_user, nothing
// private, restricted, personal or secret (heuristicSensitive), no private marker, not a standing rule,
// not instruction-like, not a lesson or a progress log, and no extractor risk call above low. Everything
// else follows the normal dream path, unchanged.
//
// What the user told an agent to remember (userOrder) is activated the same way in every space, whatever
// its setting: the order is the user's own decision to keep it, so only what orderRefusal names waits.
//
// The activation goes through the dream's own review path as a one-item dream run with trigger
// "instant" (like a write-time reconcile, capture_reconcile.go): the same approval checks (secrets,
// defense rules, transition grants), audit, and a logged change with reason "instant (undo window)".
// A caller that holds the transition grants makes the change itself; a write-only caller (an API key
// or an OAuth write grant) has the service principal make it (instantDreamer). A person undoes it like
// any dream change, through POST /v1/dream_runs/{id}/undo or POST /v1/memories/{id}/undo-activation,
// for MEMORY_INSTANT_UNDO_WINDOW (24h by default) after the capture; undo withdraws the memory and puts the claim back in review.
// After the window the memory stays correctable through the normal edit and forget paths.
//
// It never fails the capture: anything refused leaves the claim a review candidate.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/secretscan"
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
	return SettingIn("MEMORY_INSTANT_UNDO_WINDOW", time.Minute, 30*24*time.Hour, defaultInstantUndoWindow, time.ParseDuration)
}

// instantRunID is the run of a memory's instant activation: one per memory, found again by its id.
func instantRunID(memoryID string) string { return instantRunPrefix + memoryID }

// instantUndoClosed reports an instant run whose undo window has passed.
func instantUndoClosed(run *DreamRun, now time.Time) bool {
	return run != nil && run.Trigger == instantTrigger && now.Sub(run.StartedAt) > instantUndoWindow()
}

// instantKept reports the run of an activation at capture still inside its undo window: the run list
// never drops it.
func instantKept(r Record, now time.Time) bool {
	return r.DreamRun != nil && (r.DreamRun.Trigger == instantTrigger || reconcileActivated(r)) && now.Sub(r.DreamRun.StartedAt) <= instantUndoWindow()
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
	case readsLikeInstruction(cand) || needsPerson(cand) || slices.Contains(cand.Tags, dreamUndoneTag):
		return "needs_review"
	case cand.Classification != nil && (cand.Classification.Risk != "low" || cand.Classification.Relation != ""):
		return "not_low_risk"
	case heuristicClassification(cand).Risk != "low":
		return "not_low_risk"
	}
	return ""
}

// userOrder: the user told the agent to remember this (event explicit_remember, basis explicit_user).
// The agent vouches for it, as it does for the basis; a hook has matched the user's own message.
func userOrder(in CaptureInput, basis string) bool {
	return !in.Automated && in.Event.Type == "explicit_remember" && basis == "explicit_user" && !looseHook(in.Generator)
}

// looseHook: the claim comes from a hook that gave a whole batch the event explicit_remember when one of
// its messages only held the word ("이제 기억해?", "I remember that"), or from a client library of 0.2.1 or
// older (sdk-v1), which gave it to every remember(). Its event orders nothing. The hooks that recognise an
// order and send it apart name the pipeline <agent>-hook-v2; newer clients are sdk-v2.
func looseHook(g *Generator) bool {
	return g != nil && (strings.HasSuffix(g.PipelineVersion, "-hook-v1") || g.PipelineVersion == "sdk-v1")
}

// orderedByUser is userOrder for a stored candidate.
func orderedByUser(r Record) bool {
	return slices.Contains(r.Tags, "event:explicit_remember") && claimBasis(r) == "explicit_user" && !looseHook(r.Generator)
}

// orderRefusal is why a claim the user ordered to be remembered still waits for review ("" when it
// does not). Personal data, a lesson or a standing rule is kept: the user asked for it. A credential,
// a text that reads like an order to the AI (it may come from a page the agent read), a permission
// for this one time, and a claim a person took back or the classifier found at odds with another are not.
func orderRefusal(cand Record) string {
	switch {
	case cand.Status != "candidate" || cand.ConflictID != "":
		return "not_candidate"
	case orderHeld(cand) != "":
		return orderHeld(cand)
	case needsPerson(cand) || slices.Contains(cand.Tags, dreamUndoneTag), openQuestion(cand), ruleOf(cand) != "" && !statedByUser(cand):
		return "needs_review"
	}
	return ""
}

// The refusals of an order that its answer names, as review_required:<reason>.
const (
	orderHeldCredential  = "credential"
	orderHeldOneTime     = "one_time_permission"
	orderHeldInstruction = "instruction_like"
)

// orderHeld is which of the three contents a person has to look at cand holds, "" when none. The text
// decides, not the kind or the tags the caller chose; the dream asks the same (judgeCandidate).
func orderHeld(cand Record) string {
	switch {
	case cand.Sensitivity == "restricted" || hasPrivateMarker(cand.Text) || containsSecret(cand.Text) || holdsCredential(cand):
		return orderHeldCredential
	case secretscan.OneTimePermission(cand.Text):
		return orderHeldOneTime
	case readsLikeInstruction(cand):
		return orderHeldInstruction
	}
	return ""
}

// heldReason is the answer's reason for a claim that waits: plain, or with what orderHeld found.
func heldReason(refusal string) string {
	if slices.Contains([]string{orderHeldCredential, orderHeldOneTime, orderHeldInstruction}, refusal) {
		return "review_required:" + refusal
	}
	return "review_required"
}

// shownTexts are the texts a memory made of cand would keep or show: its words, summary, keywords and the
// caller's labels, not system tags.
func shownTexts(cand Record) []string {
	texts := append([]string{cand.Text, cand.Summary}, cand.Keywords...)
	for _, t := range cand.Tags {
		if label, ok := strings.CutPrefix(t, "meta:"); ok || !strings.Contains(t, ":") {
			texts = append(texts, label)
		}
	}
	return texts
}

// holdsCredential: a password, PIN or key seems to stand in any text the memory would keep or show, or
// the extractor called the claim high risk and named one.
func holdsCredential(cand Record) bool {
	texts := shownTexts(cand)
	if c := cand.Classification; c != nil {
		if c.Risk == "high" && slices.ContainsFunc(c.Reasons, secretscan.NamesCredential) {
			return true
		}
		texts = append(append(texts, c.EvidenceSpan), c.Reasons...)
	}
	return slices.ContainsFunc(texts, secretscan.GivesCredential)
}

// readsLikeInstruction: tagged so at capture, or by its text now: a candidate stored by an older server
// was checked with a shorter list.
func readsLikeInstruction(r Record) bool {
	return slices.Contains(r.Tags, "review:instruction_like") || instructionLike.MatchString(r.Text) || instructionLike.MatchString(r.Summary)
}

// needsPersonTag marks a candidate that only a person may approve: a rule from a caller that may not
// write rules (mayDirect), or words the user ordered to be remembered and was told to look at (orderStanding).
// openQuestionTag marks an order for words that already wait on an open question (carryHolds).
const (
	needsPersonTag  = "review:needs_person"
	openQuestionTag = "review:open_question"
)

// needsPerson also knows a rule an app or connector sent before the tag existed.
func needsPerson(r Record) bool {
	return slices.Contains(r.Tags, needsPersonTag) || slices.Contains(r.Tags, openQuestionTag) || ruleOf(r) != "" && (&PublicMode{}).PublicPrincipal(r.CreatedBy)
}

// openQuestion: the claim, or an earlier one of the same words, is in a conflict, or the classifier found it at odds with another.
func openQuestion(r Record) bool {
	return slices.Contains(r.Tags, openQuestionTag) || r.ConflictID != "" || r.Status == "conflicted" || r.Classification != nil && r.Classification.Relation != ""
}

// mayDirect: the caller may put a standing rule in force for the project: not an app or a connector, and
// it holds the grant to write one. Everybody else's rule waits for a person.
func (s *Service) mayDirect(ctx context.Context, token string, scope Scope) bool {
	d, err := s.authorize(ctx, token, "write:"+colDirectives, scope, "", "")
	return err == nil && !(&PublicMode{}).PublicPrincipal(d.PrincipalID)
}

// asOrdered are the tags of a claim noticed earlier once the user orders the same words: it is the
// user's own statement now, which no later AI update replaces without asking (humanPinned).
func asOrdered(tags []string) []string {
	out := slices.DeleteFunc(slices.Clone(tags), func(t string) bool { return strings.HasPrefix(t, "basis:") || strings.HasPrefix(t, "event:") })
	return append(out, "event:explicit_remember", "basis:explicit_user")
}

// activateInstantly approves cand now as a one-item dream run with trigger instant, under the
// caller or the service (instantDreamer), and reports whether it did and, when not, why.
// ordered: the user ordered it, so orderRefusal applies instead of instantRefusal and the approval
// records it as the user's statement (asOrdered).
func (s *Service) activateInstantly(ctx context.Context, token string, scope Scope, cand Record, ordered bool) (bool, string) {
	refusal := instantRefusal
	if ordered {
		refusal = orderRefusal
	}
	actor, ok := ctx.Value(requestActorKey{}).(Decision)
	if !ok || s.Repo == nil {
		return false, "not_eligible"
	}
	if reason := refusal(cand); reason != "" {
		return false, reason
	}
	ctx, d, ok := s.instantDreamer(ctx, token, scope, actor, cand)
	if !ok {
		return false, "not_permitted"
	}
	d.ordered = ordered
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

// newInstantDreamer is the one-item run that settles cand, acting as who with token.
func (s *Service) newInstantDreamer(token string, scope Scope, who Decision, cand Record) *dreamer {
	now := time.Now().UTC()
	set := dreamConfig()
	set.items = 1
	return &dreamer{s: s, token: token, scope: scope, set: set, known: map[string]int64{}, runID: instantRunID(cand.ID),
		run:      &DreamRun{Trigger: instantTrigger, StartedAt: now, Outcome: "running", Changes: []DreamChange{}, Skipped: []DreamSkip{}, seen: map[string]int64{}},
		deadline: now.Add(reconcileTimeout()), principal: who.PrincipalID, role: who.Role, reconcile: true}
}

// instantDreamer picks who makes the activation. A caller that holds the transition grants makes it
// itself, as before. A caller that may only write candidates in this space (an API key or an OAuth
// write grant) has it made by the service principal (ActivationToken), because the space's owner chose
// instant activation and instantRefusal already called the claim low risk and the user's own, or
// because the user ordered this one claim to be remembered and orderRefusal let it pass. That
// service authority covers only this one claim: the caller gains no grant and still cannot approve or
// transition anything else. The returned context acts as the service, detached from the caller's
// request identity and bound to the service's database session.
func (s *Service) instantDreamer(ctx context.Context, token string, scope Scope, actor Decision, cand Record) (context.Context, *dreamer, bool) {
	d := s.newInstantDreamer(token, scope, actor, cand)
	// Only a person's own approval or the service's adopts a standing rule (ruleDirective).
	if (ruleOf(cand) == "" || actor.Role == roleHuman) && (&reconciler{d: d, actor: actor, cand: cand}).permitted(ctx) {
		return ctx, d, true
	}
	if cand.CreatedBy != actor.PrincipalID {
		return ctx, nil, false
	}
	return s.serviceDreamer(ctx, token, scope, actor, cand)
}

// serviceDreamer is the run of the service principal (ActivationToken) for a claim of actor, who may
// write candidates here.
func (s *Service) serviceDreamer(ctx context.Context, token string, scope Scope, actor Decision, cand Record) (context.Context, *dreamer, bool) {
	if s.ActivationToken == "" || s.ActivationToken == token {
		return ctx, nil, false
	}
	if who, err := s.authorize(ctx, token, "write:memory_candidates", scope, "", ""); err != nil || who.PrincipalID != actor.PrincipalID {
		return ctx, nil, false
	}
	svcCtx := context.WithValue(reflectionContext(ctx, s.ActivationToken), requestActorKey{}, nil)
	who, err := s.authorize(svcCtx, s.ActivationToken, "transition:memory_candidates", scope, "", "")
	if err != nil || who.Role != roleService {
		return ctx, nil, false
	}
	svcCtx = context.WithValue(bindRequestActor(svcCtx, who), dreamRunKey{}, instantRunID(cand.ID))
	d := s.newInstantDreamer(s.ActivationToken, scope, who, cand)
	if !(&reconciler{d: d, actor: who, cand: cand}).permitted(svcCtx) {
		return ctx, nil, false
	}
	return svcCtx, d, true
}

// UndoActivationInput names the scope of the memory whose instant activation is undone.
type UndoActivationInput struct {
	Scope Scope `json:"scope"`
}

// UndoActivation undoes a memory's activation at capture inside its undo window: the memory is
// withdrawn and the claim waits in review again. When the write-time reconcile activated it in place of
// older memories, those are active again. A memory that was not activated at capture is not found.
func (s *Service) UndoActivation(ctx context.Context, token, id string, in UndoActivationInput) (DreamUndoResult, error) {
	if id == "" || len(id) > 256 {
		return DreamUndoResult{Undone: []int{}, Conflicts: []int{}}, ErrInvalid
	}
	out, err := s.UndoDream(ctx, token, instantRunID(id), DreamUndoInput{Scope: in.Scope})
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUndoWindowClosed) {
		return out, err
	}
	// UndoDream has authorized the caller.
	if later, e := s.laterInstantRun(ctx, in.Scope, id); e != nil || later != "" {
		if e != nil {
			return out, e
		}
		return s.UndoDream(ctx, token, later, DreamUndoInput{Scope: in.Scope})
	}
	if errors.Is(err, ErrUndoWindowClosed) {
		return out, err
	}
	run, e := s.Repo.Get(ctx, colJobs, in.Scope, reconcileRunID(id))
	if e != nil || !reconcileActivated(run) {
		return out, err
	}
	if time.Since(run.DreamRun.StartedAt) > instantUndoWindow() {
		return out, ErrUndoWindowClosed
	}
	return s.UndoDream(ctx, token, run.ID, DreamUndoInput{Scope: in.Scope})
}

// laterInstantRun is the newest run that put a rule on the memory after its activation (openInstantRun) and
// can still be undone, "" when there is none.
func (s *Service) laterInstantRun(ctx context.Context, scope Scope, id string) (string, error) {
	rows, err := s.Repo.ListRecordsByStatus(ctx, scope, colJobs, dreamRunStatus, dreamScanMax)
	if err != nil {
		return "", err
	}
	var newest Record
	for _, r := range rows {
		if strings.HasPrefix(r.ID, instantRunID(id)+"-") && instantKept(r, time.Now().UTC()) && r.CreatedAt.After(newest.CreatedAt) {
			newest = r
		}
	}
	return newest.ID, nil
}

// reconcileActivated reports the run of a write-time reconcile that made its claim a memory.
func reconcileActivated(r Record) bool {
	return r.DreamRun != nil && r.DreamRun.Trigger == reconcileSync && len(r.DreamRun.Changes) > 0 && r.DreamRun.Changes[0].Op != "reject"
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
