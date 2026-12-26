package memory

// Write-time reconcile: with MEMORY_RECONCILE=sync, or reconcile "sync" on one capture request, a
// captured claim is compared with the closest active memories of its scope right away instead of
// waiting for the scope's dream (dream.go). The decision is one of
//
//	ADD        the claim is new: it stays a review candidate, decided as before (merge gate, dream, person)
//	NOOP       it repeats an active memory: the candidate is rejected as a duplicate and that memory's id returned
//	UPDATE     it is a newer version of active memories: it is approved and supersedes them
//	INVALIDATE it makes active memories wrong: it is approved and supersedes them
//
// Without the dream model only an exact or near-exact duplicate is decided (NOOP), for what the user
// ordered to be remembered only the very same statement (sameStatement); everything else is
// ADD, and nothing is ever invalidated. A change is applied through the dream's own review path
// (dreamer.settle): the same supersession, audit, history links and a stored dream run with trigger
// "sync" that a person can undo like any dream run. Anything the reconcile cannot or may not decide
// (time out, search or model failure, low confidence, a memory a person wrote or stated, a standing
// rule, a caller without the grants, MEMORY_DREAM=manual) falls back to ADD, so the async dream and
// the review queue handle it as before. It never fails the capture.

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	reconcileAsync = "async"
	reconcileSync  = "sync"

	reconcileAdd        = "ADD"
	reconcileUpdate     = "UPDATE"
	reconcileInvalidate = "INVALIDATE"
	reconcileNoop       = "NOOP"

	// reconcileK is how many similar active memories a decision looks at.
	reconcileK = 5
	// defaultReconcileTimeout bounds the search and the model call of one claim (MEMORY_RECONCILE_TIMEOUT).
	defaultReconcileTimeout = 5 * time.Second
	// defaultReconcileSimilarity is the cosine similarity a memory needs to be compared at all
	// (MEMORY_RECONCILE_SIMILARITY); a memory found only by words needs reconcileWordOverlap of the claim's words.
	defaultReconcileSimilarity = 0.75
	// defaultModelReconcileSimilarity is that limit for OllamaDefaultModel. Measured on 22 mixed Korean/English
	// claims that repeat or change one of 84 memories, stored with and without a summary and a context: 0.50 keeps
	// the right memory for all 22 with two others per claim, 0.55 for 20, 0.65 for 16.
	defaultModelReconcileSimilarity = 0.50
	reconcileWordOverlap            = 0.3
	// reconcileNearDuplicate is the share of distinct words two texts must have in common to count as
	// the same statement without a model.
	reconcileNearDuplicate = 0.9
)

var reconcileActions = []string{reconcileAdd, reconcileUpdate, reconcileInvalidate, reconcileNoop}

// ReconcileResult is the write-time decision on one captured claim. Reason is a code, never memory text.
type ReconcileResult struct {
	Action    string   `json:"action"` // ADD | UPDATE | INVALIDATE | NOOP
	TargetIDs []string `json:"target_ids"`
	Reason    string   `json:"reason"`
}

func reconcileAdded(reason string) ReconcileResult {
	return ReconcileResult{Action: reconcileAdd, TargetIDs: []string{}, Reason: reason}
}

// validReconcileMode accepts the request option: empty (the server default), async or sync.
func validReconcileMode(mode string) bool {
	return mode == "" || mode == reconcileAsync || mode == reconcileSync
}

// reconcileMode is the request's option, else MEMORY_RECONCILE, else async.
func reconcileMode(requested string) string {
	if requested != "" {
		return requested
	}
	if os.Getenv("MEMORY_RECONCILE") == reconcileSync {
		return reconcileSync
	}
	return reconcileAsync
}

func reconcileTimeout() time.Duration {
	return SettingIn("MEMORY_RECONCILE_TIMEOUT", 100*time.Millisecond, time.Minute, defaultReconcileTimeout, time.ParseDuration)
}

func reconcileSimilarity(space string) float64 {
	fallback := defaultReconcileSimilarity
	if defaultModelSpace(space) {
		fallback = defaultModelReconcileSimilarity
	}
	return SettingIn("MEMORY_RECONCILE_SIMILARITY", 0.5, 1, fallback, ParseFraction)
}

// captureSettle finishes a captured candidate: the write-time reconcile when asked for, then the merge
// gate and the review queue as before.
func (s *Service) captureSettle(ctx context.Context, token string, in CaptureInput, scope Scope, cand Record, item CaptureItem) CaptureItem {
	ordered := userOrder(in, claimBasis(cand))
	// An order is compared with the saved memories now, or the hook's own copy of the same order would
	// stay beside it. What the person typed themselves (personGenerators) no model judges away.
	implied := ordered && in.Reconcile == "" && reconcileMode("") != reconcileSync &&
		orderRefusal(cand) == "" && !slices.Contains(personGenerators, in.Generator.Model)
	if implied || reconcileMode(in.Reconcile) == reconcileSync {
		res := s.reconcileCandidate(ctx, token, scope, cand, in.gateUntil, implied, ordered && orderRefusal(cand) == "")
		item.Reconcile = &res
		switch res.Action {
		case reconcileNoop:
			item.Status, item.Reason, item.MemoryID = "merged", "duplicate_memory", res.TargetIDs[0]
			if res.Reason == reconcileRuleAdopted {
				item.Status, item.Reason = "accepted", "instant_activation"
			}
			return item
		case reconcileUpdate, reconcileInvalidate:
			item.Status, item.Reason, item.MemoryID = "accepted", "reconciled", cand.ID // the approved memory keeps the candidate's id
			return item
		}
		ordered = ordered && res.Reason != reconcileRuleWaits
	}
	held := ""
	if ordered {
		var ok bool
		if ok, held = s.activateInstantly(ctx, token, scope, cand, true); ok {
			item.Status, item.Reason, item.MemoryID = "accepted", "instant_activation", cand.ID
			return item
		}
	}
	if s.captureMergeGate(ctx, token, in, scope, cand) {
		item.Status, item.Reason = "candidate", "merge_proposed"
		return item
	}
	if in.activation == activationInstant && heldReason(held) == "review_required" { // what orderHeld found waits here too
		if ok, _ := s.activateInstantly(ctx, token, scope, cand, false); ok {
			item.Status, item.Reason, item.MemoryID = "accepted", "instant_activation", cand.ID
			return item
		}
	}
	// Authorship describes evidence, not consent to store the extracted wording.
	item.Status, item.Reason = "candidate", heldReason(held) // the agent can tell the user why an order waits
	return item
}

// claimBasis is the basis a captured candidate carries as a tag, "" when none.
func claimBasis(r Record) string {
	for _, t := range r.Tags {
		if b, ok := strings.CutPrefix(t, "basis:"); ok {
			return b
		}
	}
	return ""
}

// reconciler is one claim's write-time decision in progress: a one-item dream run under the caller.
type reconciler struct {
	d     *dreamer
	actor Decision
	cand  Record
	// implied: nobody asked for the comparison (an order to remember), so on a person's credential too
	// it retires nothing a person wrote.
	implied bool
	// ordered: the user ordered the claim to be remembered (userOrder) and nothing holds it (orderRefusal).
	ordered bool
}

// reconcileRunID is the run of a claim's write-time reconcile: one per claim, found again by the id of the
// memory it became (UndoActivation).
func reconcileRunID(candidateID string) string { return "dream-run-sync-" + candidateID }

// reconcileCandidate decides cand against its scope's active memories and applies the decision. The
// decision ends at MEMORY_RECONCILE_TIMEOUT, and never after until (the capture request's gate budget),
// so a request with many claims stays bounded too.
func (s *Service) reconcileCandidate(ctx context.Context, token string, scope Scope, cand Record, until time.Time, implied, ordered bool) ReconcileResult {
	actor, ok := ctx.Value(requestActorKey{}).(Decision)
	if !ok || s.Repo == nil || cand.Status != "candidate" || cand.Kind == "lesson" || cand.ConflictID != "" || orderHeld(cand) != "" {
		return reconcileAdded("not_eligible") // what a person has to look at is not approved as a new version either
	}
	now := time.Now().UTC()
	deadline := now.Add(reconcileTimeout())
	if !until.IsZero() && until.Before(deadline) {
		deadline = until
	}
	if !deadline.After(now) {
		return reconcileAdded("timeout")
	}
	run := &DreamRun{Trigger: reconcileSync, StartedAt: now, Outcome: "running", Changes: []DreamChange{}, Skipped: []DreamSkip{}, seen: map[string]int64{}}
	set := dreamConfig()
	set.items = 1
	d := &dreamer{s: s, token: token, scope: scope, set: set, run: run, known: map[string]int64{}, runID: reconcileRunID(cand.ID),
		deadline: deadline, principal: actor.PrincipalID, role: actor.Role, reconcile: true}
	r := &reconciler{d: d, actor: actor, cand: cand, implied: implied, ordered: ordered}
	decideCtx, cancel := context.WithDeadline(ctx, d.deadline)
	res, confidence := r.decide(decideCtx)
	cancel()
	if res.Action == reconcileAdd {
		return res
	}
	return r.apply(ctx, res, confidence)
}

// decide finds the closest active memories and picks an action: deterministic duplicates first,
// then the model when one is configured.
func (r *reconciler) decide(ctx context.Context) (ReconcileResult, float64) {
	similar, vec, space, _, err := r.d.s.similarMemories(ctx, r.d.token, r.actor, r.d.scope, r.cand, reconcileK)
	if err != nil {
		return reconcileAdded(timeoutOr(ctx, "search_unavailable")), 0
	}
	similar = slices.DeleteFunc(similar, func(m Record) bool { return m.ID == r.cand.ID || m.Status != statusActive || m.ConflictID != "" })
	same := duplicateOf
	if orderedByUser(r.cand) {
		same = sameStatement
	}
	if id, confidence := same(r.cand, similar); id != "" {
		return ReconcileResult{Action: reconcileNoop, TargetIDs: []string{id}, Reason: "duplicate"}, confidence
	}
	if r.d.modelReady() && slices.ContainsFunc(similar, func(m Record) bool { return comparableVector(m, vec, space) }) {
		if vec, err = r.claimVector(ctx); err != nil {
			return reconcileAdded(timeoutOr(ctx, "search_unavailable")), 0
		}
	}
	near := reconcileNeighbours(r.cand, similar, vec, space, reconcileSimilarity(space))
	if len(near) == 0 {
		return reconcileAdded("no_similar_memory"), 0
	}
	if !r.d.modelReady() {
		return reconcileAdded("no_duplicate"), 0
	}
	return r.ask(ctx, near)
}

// claimVector embeds the claim as a document, as the memories it is compared with were. The search vector is a
// question: a claim that repeats or changes a memory in other words stayed below the limit against it.
func (r *reconciler) claimVector(ctx context.Context) ([]float64, error) {
	batch, callErr, err := r.d.s.meteredEmbed(ctx, r.d.scope, "embedding_document", []string{mergeQueryText(r.cand)}, embedInputDocument)
	if err = errors.Join(callErr, err); err != nil {
		return nil, err
	}
	return batch.Items[0].Vector, nil
}

// timeoutOr is "timeout" when ctx ran out, else reason.
func timeoutOr(ctx context.Context, reason string) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	return reason
}

// comparableVector reports whether vec, of the embedding space, can be compared with the memory's stored vector.
func comparableVector(m Record, vec []float64, space string) bool {
	return m.Embedding != nil && m.Embedding.Space == space && len(vec) > 0
}

// reconcileNeighbours keeps the similar memories close enough to compare: by stored vector when the
// memory and the query share an embedding space, else by the share of the claim's words it repeats.
func reconcileNeighbours(cand Record, similar []Record, vec []float64, space string, threshold float64) []Record {
	words := reconcileWords(cand.Text)
	out := []Record{}
	for _, m := range similar {
		if comparableVector(m, vec, space) {
			if cosine(vec, m.Embedding.Vector) >= threshold {
				out = append(out, m)
			}
			continue
		}
		if overlap(words, reconcileWords(m.Text)) >= reconcileWordOverlap {
			out = append(out, m)
		}
	}
	return out
}

// duplicateOf is the memory cand repeats word for word (confidence 1) or nearly (0.9), "" when none.
func duplicateOf(cand Record, similar []Record) (string, float64) {
	words := reconcileWords(cand.Text)
	best, score := "", 0.0
	for _, m := range similar {
		other := reconcileWords(m.Text)
		if j := jaccard(words, other); j > score && j >= reconcileNearDuplicate {
			best, score = m.ID, j
		}
	}
	if best == "" {
		return "", 0
	}
	if score == 1 {
		return best, 1
	}
	return best, 0.9
}

// sameStatement is the memory that says exactly what cand says: the same words in the same order with the
// same numbers, whatever the case, the spaces and the punctuation around a word. An order may differ from a
// saved memory in one word or number only to correct it, so nearly the same is not a duplicate of it.
func sameStatement(cand Record, near []Record) (string, float64) {
	text := statementOf(cand.Text)
	for _, m := range near {
		if text != "" && statementOf(m.Text) == text {
			return m.ID, 1
		}
	}
	return "", 0
}

func statementOf(text string) string {
	words := strings.Fields(strings.ToLower(text))
	for i, w := range words {
		words[i] = strings.TrimRight(strings.TrimLeft(w, `"'“‘(`), `"'”’).,!?;:…。`)
	}
	return strings.Join(strings.Fields(strings.Join(words, " ")), " ")
}

// reconcileWords are the lower-cased letter and digit runs of text, as a set.
func reconcileWords(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		out[w] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	common := 0
	for w := range a {
		if b[w] {
			common++
		}
	}
	return float64(common) / float64(len(a)+len(b)-common)
}

// overlap is the share of a's words b also has.
func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 {
		return 0
	}
	common := 0
	for w := range a {
		if b[w] {
			common++
		}
	}
	return float64(common) / float64(len(a))
}

// reconcileVerdict is the model's strict answer.
type reconcileVerdict struct {
	Action     string   `json:"action"`
	TargetIDs  []string `json:"target_ids"`
	Confidence float64  `json:"confidence"`
}

const reconcileSystem = `You keep a person's long-term memory consistent. You get one NEW statement and numbered EXISTING memories (id, tab, kind, tab, text).
Decide one action:
- NOOP: NEW says nothing an EXISTING memory does not already say. target_ids: that one memory.
- UPDATE: NEW is a newer or more exact version of EXISTING memories about the same thing. target_ids: those memories.
- INVALIDATE: NEW shows EXISTING memories are wrong or no longer true. target_ids: those memories.
- ADD: NEW is a different fact. target_ids: [].
Use only ids from the list. confidence is how sure you are, 0 to 1. Answer with JSON only:
{"action":"ADD|UPDATE|INVALIDATE|NOOP","target_ids":["id"],"confidence":0.0}`

// ask asks the dream model for the action; only memories whose text may leave the server are offered.
func (r *reconciler) ask(ctx context.Context, near []Record) (ReconcileResult, float64) {
	now := time.Now()
	offered := map[string]bool{}
	var b strings.Builder
	b.WriteString("NEW\t" + r.cand.Kind + "\t" + r.cand.Text + "\nEXISTING\n")
	for _, m := range near {
		if dreamable(m, now) {
			offered[m.ID] = true
			b.WriteString(m.ID + "\t" + m.Kind + "\t" + m.Text + "\n")
		}
	}
	if len(offered) == 0 || hasPrivateMarker(r.cand.Text) || r.cand.Sensitivity == "restricted" {
		return reconcileAdded("model_not_allowed"), 0
	}
	r.d.run.Model = r.d.s.DreamModel.Model
	var v reconcileVerdict
	if ok, _ := r.d.ask(ctx, "reconcile", reconcileSystem, b.String(), &v); !ok {
		return reconcileAdded(timeoutOr(ctx, "model_unavailable")), 0
	}
	if !validReconcileVerdict(v, offered) {
		return reconcileAdded("model_invalid"), 0
	}
	res := ReconcileResult{Action: v.Action, TargetIDs: slices.Clone(v.TargetIDs), Reason: "model"}
	if res.Action == reconcileAdd {
		res.TargetIDs = []string{}
	}
	return res, v.Confidence
}

// validReconcileVerdict: a known action, ids only from the offered list and each once, as many as the action takes.
func validReconcileVerdict(v reconcileVerdict, offered map[string]bool) bool {
	n := len(v.TargetIDs)
	if !slices.Contains(reconcileActions, v.Action) || v.Confidence < 0 || v.Confidence > 1 || n > reconcileK {
		return false
	}
	seen := map[string]bool{}
	for _, id := range v.TargetIDs {
		if !offered[id] || seen[id] {
			return false
		}
		seen[id] = true
	}
	switch v.Action {
	case reconcileAdd:
		return n == 0
	case reconcileNoop:
		return n == 1
	}
	return n >= 1
}

// apply carries out a NOOP, UPDATE or INVALIDATE through the dream's review path and logs it as a
// dream run with trigger sync. Anything refused falls back to ADD.
func (r *reconciler) apply(ctx context.Context, res ReconcileResult, confidence float64) ReconcileResult {
	if reason := r.refusal(ctx, res, confidence); reason != "" {
		if res.Action != reconcileNoop && reason != "low_confidence" {
			r.propose(ctx, res)
		}
		return reconcileAdded(reason)
	}
	if !r.permitted(ctx) {
		return reconcileAdded("not_permitted")
	}
	if ctx, res = r.settleRule(ctx, res); res.Action == reconcileAdd {
		return res
	}
	if err := r.d.save(ctx, true); err != nil {
		return reconcileAdded("not_applied")
	}
	j := candidateJudgement{action: "reject", reason: "reconcile duplicate of " + res.TargetIDs[0], confidence: confidence}
	if res.Action != reconcileNoop {
		j = candidateJudgement{action: "supersede", op: "supersede", reason: "reconcile " + strings.ToLower(res.Action) + " of " + strings.Join(res.TargetIDs, ","), confidence: confidence, replaces: res.TargetIDs}
	}
	err := r.d.settle(ctx, r.cand, j)
	finished := time.Now().UTC()
	r.d.run.Outcome, r.d.run.FinishedAt = "ok", &finished
	// Best effort: the change and its log entry already committed together (logInTx).
	_ = r.d.save(ctx, false)
	if err != nil || len(r.d.run.Changes) != 1 {
		reason := "not_applied"
		if len(r.d.run.Skipped) > 0 {
			reason = r.d.run.Skipped[len(r.d.run.Skipped)-1].Reason
		}
		return reconcileAdded(reason)
	}
	return res
}

// refusal is why a decision may not be applied now ("" when it may). Retiring a memory needs the
// confidence the dream asks of an unreviewed candidate (autoPromoteConfidence); dropping a duplicate
// needs the dream's floor. A caller that is not a person never retires what a person wrote or stated,
// or a standing rule.
func (r *reconciler) refusal(ctx context.Context, res ReconcileResult, confidence float64) string {
	floor := autoPromoteConfidence()
	if res.Action == reconcileNoop || statedByUser(r.cand) {
		floor = r.d.set.minConfidence
	}
	if confidence < floor {
		return "low_confidence"
	}
	if res.Action == reconcileNoop || r.actor.Role == roleHuman && !r.implied {
		return ""
	}
	for _, id := range res.TargetIDs {
		old, err := r.d.s.Repo.Get(ctx, colMemories, r.d.scope, id)
		if err != nil {
			return "target_unavailable"
		}
		if humanPinned(old) && !userStated(r.cand) {
			return "needs_person"
		}
	}
	return ""
}

// humanPinned: a person wrote or stated the memory, or it is a standing rule.
func humanPinned(r Record) bool {
	return r.CreatedByType == roleHuman || userStated(r) || statedByUser(r) || ruleOf(r) != ""
}

// permitted: the caller may make the change itself, as the dream worker may: the review and
// transition grants in this scope, a person or an automated principal, and MEMORY_DREAM not manual.
func (r *reconciler) permitted(ctx context.Context) bool {
	if !r.d.set.auto || r.actor.Role != roleHuman && r.actor.Role != roleAgent && r.actor.Role != roleService {
		return false
	}
	for _, action := range []string{"transition:memory_candidates", "transition:" + colMemories} {
		who, err := r.d.s.authorize(ctx, r.d.token, action, r.d.scope, "", "")
		if err != nil || who.PrincipalID != r.actor.PrincipalID || !who.ContentSafe {
			return false
		}
	}
	return true
}

// propose leaves the decision for a person when the reconcile may not retire a memory: an invalidation
// proposal per target, as propose_invalidation makes. Best effort; the candidate waits in review anyway.
func (r *reconciler) propose(ctx context.Context, res ReconcileResult) {
	reason := "outdated"
	if res.Action == reconcileInvalidate {
		reason = "incorrect"
	}
	var olds []*Record
	for _, id := range res.TargetIDs {
		if old, err := r.d.s.Repo.Get(ctx, colMemories, r.d.scope, id); err == nil {
			olds = append(olds, &old)
		}
	}
	r.d.proposeRetire(ctx, olds, reason)
}

// reconcileReview: the automated review a write-time reconcile makes of the caller's own new candidate
// (dreamer.reconcile), by an agent or service principal, while MEMORY_DREAM is auto.
func reconcileReview(review *CandidateReviewInput, d Decision) bool {
	return review.Automated && review.reconcile && (d.Role == roleAgent || d.Role == roleService) && dreamConfig().auto
}
