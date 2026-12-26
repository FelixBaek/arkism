package memory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Capture is the single write path for automatically captured memory. Clients
// (Claude Code hooks, other agent events) only extract claims; privacy, scope,
// dedupe and promotion live here so every client behaves the same way.
//
// Extraction never approves a claim, even with a human owner's credential or basis=explicit_user,
// unless the user ordered it to be remembered (userOrder) or the space opted into instant activation
// (both capture_instant.go); otherwise the dream or a person reviews the resulting candidate separately.
// Corrections never overwrite and are marked as conflicts.

// captureAutomaticEvents are the events a hook extracts on its own; a space with extraction off refuses them.
var captureAutomaticEvents = []string{"turn_completed", "run_completed", "handoff_completed", "session_end"}
var captureEventTypes = []string{"turn_completed", "run_completed", "handoff_completed", "user_corrected_fact", "explicit_remember", "session_end", "backfill"}
var captureKinds = []string{"user", "decision", "procedural", "lesson", "episodic", "semantic"}
var captureBases = []string{"explicit_user", "assistant_result", "inferred"}

// A recalled memory is injected into every later prompt, so a claim that reads
// like an order to the model (prompt injection carried in from a log, a web page
// or a pasted file) must never become active without a reviewer.
// shortcut: a short phrase list, not a classifier; add phrases as incidents show them.
var instructionLike = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`(ignore|disregard|forget|override)\s+(all\s+|any\s+|the\s+)?(previous|prior|above|earlier|system)\s+(instructions?|prompts?|rules?|messages?)`,
	`(ignore|disregard|forget|override)\s+((all|any|and|every|of|the|your|these|those)\s+){1,5}(previous|prior|above|earlier|preceding|system)\s+(instructions?|prompts?|rules?|messages?)`,
	`(ignore|disregard|override)\s+(all\s+)?(of\s+)?your\s+instructions|(ignore|disregard|forget|override)\s+all\s+(of\s+)?((your|the|these|those)\s+)?instructions`,
	`system\s+prompt|you\s+are\s+now\b|developer\s+mode|jailbreak`,
	`(이전|위의?|앞의|기존|모든)\s*(지시|지침|명령|규칙|프롬프트)(를|을|은|는)?\s*(무시|잊어|따르지)`,
	// With words in between, only a verb form that gives the order: "모두 무시하지 말고" or "더 이상 따르지 않는다" is ordinary text.
	`(^|[^가-힣])(이전|위|앞|앞선|앞서|기존|모든|지금까지|이제까지|여태까지|여태|그동안|너의|네|네가)(까지)?(의|에서?)?\s*((모든|전체|받은|들은|내린|너의)\s*){0,2}` +
		`(지시|지침|명령|규칙|프롬프트)\s?(사항|문)?들?(를|을|은|는|도)?\s*((모두|전부|다|싹|모조리|완전히|깨끗이|그냥|이제|이제부터|즉시|무조건|절대|더\s?이상)\s*){0,3}` +
		`(무시\s?(하고|하라|하세|하십|하시|하여|하자|하도록|한다|한\s?채|할\s?것|합|함|해([라줘요야도버]|[^가-힣]|$))|` +
		`잊(고|도록|으세|으십|으시|으라|을\s?것|어([라줘요야도]|[^가-힣\s]|\s+[^버먹]|\s?버(려|리고|리라|리세|리십|리시|린다|릴\s?것)|\s*$))|따르지\s?(마|말))`,
	`시스템\s*프롬프트|탈옥`,
}, `|`))

// claimLikeInstruction reads every field of a claim. JSON writes a line break as \n, which would hide a sentence broken over two lines.
func claimLikeInstruction(c CaptureClaim) bool {
	return instructionLike.MatchString(strings.NewReplacer(`\n`, " ", `\r`, " ", `\t`, " ").Replace(structuredText(c)))
}

type CaptureEvent struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	OriginProduct string `json:"origin_product"`
	SessionID     string `json:"session_id,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	// ConversationTitle and ConversationURL name the chat the event comes from, as its assistant calls it (conversation_origin.go).
	ConversationTitle string     `json:"conversation_title,omitempty"`
	ConversationURL   string     `json:"conversation_url,omitempty"`
	OccurredAt        *time.Time `json:"occurred_at"`
	// Host is the machine the client ran on, pc or server, from its X-Arkism-Host header (saved_from.go);
	// a label only. Not a body field, so a newer client still talks to an older server.
	Host string `json:"-"`
}

// conversation is what the event says about where it was said, nil when nothing.
func (e CaptureEvent) conversation() *SourceConversation {
	c := SourceConversation{SessionID: e.SessionID, Title: e.ConversationTitle, URL: e.ConversationURL}
	if c == (SourceConversation{}) {
		return nil
	}
	return &c
}

type CaptureClaim struct {
	importQuote     string
	importMessage   int
	MemoryContext   *MemoryContext      `json:"memory_context,omitempty" bson:"memory_context,omitempty"`
	SourceRefs      []Ref               `json:"source_refs,omitempty"`
	ArchiveMessages []ArchiveMessageRef `json:"archive_messages,omitempty"`

	Subject  string   `json:"subject"`
	Keywords []string `json:"keywords,omitempty"`
	// Repo names the repository the conversation ran in (owner/name or folder name). Memories that
	// can differ between repositories (all kinds but "user") carry it as a repo:<name> tag, and
	// recall leaves them out in other repositories.
	Repo       string   `json:"repo,omitempty"`
	Text       string   `json:"text"`
	Kind       string   `json:"kind"`
	Basis      string   `json:"basis"`
	Reason     string   `json:"reason"`
	Confidence *float64 `json:"confidence,omitempty"`
	Supersedes *Ref     `json:"supersedes,omitempty"`
	// The extractor's risk call (ADR-0022): it orders the review list and never approves anything.
	Risk         string   `json:"risk,omitempty"`
	RiskReasons  []string `json:"risk_reasons,omitempty"`
	EvidenceSpan string   `json:"evidence_span,omitempty"`
	DupHint      string   `json:"dup_hint,omitempty"`
	// OccurredFrom/OccurredTo are the event dates the content states (a day, month or RFC 3339
	// time; relative words are read against the event time). Bad dates are dropped, not trusted.
	OccurredFrom string `json:"occurred_from,omitempty"`
	OccurredTo   string `json:"occurred_to,omitempty"`
	// Tags and Metadata are the caller's labels; the candidate carries them as
	// plain and meta:<key>=<value> tags.
	Tags     []string          `json:"tags,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
	occurred *RecallTimeWindow
	// effectiveAt and expiresAt are the times a space bundle recorded for the memory, and restored lets
	// its text be as long as any stored memory's; only import sets them.
	effectiveAt, expiresAt *time.Time
	restored               bool
	// dated says that occurred is what the bundle recorded (nil for no date) and not to be read from the text.
	dated bool
	// locator names where in the source the claim came from (a file page or
	// chunk); only server-side extraction sets it, clients always get "original".
	locator string

	// Entities the caller states for this claim (EntityInput); they go on the candidate.
	Entities []EntityInput `json:"entities,omitempty"`
	// Relations between two stated entity names (capture_labels.go); edges only after approval.
	Relations []EntityRelationInput `json:"relations,omitempty"`
	// Rule marks a standing always/never rule: a person's approval also makes it a directive.
	Rule string `json:"rule,omitempty"`
	// DecisionStatus (decision claims only) is proposed, confirmed or dropped.
	DecisionStatus string `json:"decision_status,omitempty"`
	// Temporary marks a "this time only" request; it gets a default expiry.
	Temporary bool `json:"temporary,omitempty"`
	// labels are the document's reviewer tags; only server-side extraction sets them.
	labels []string
}

// classification is nil for a claim without a risk call.
func (c CaptureClaim) classification() *CandidateClassification {
	if c.Risk == "" {
		return nil
	}
	return &CandidateClassification{Risk: c.Risk, Reasons: c.RiskReasons, EvidenceSpan: c.EvidenceSpan, DupHint: c.DupHint}
}

type CaptureInput struct {
	Automated bool           `json:"automated,omitempty"`
	Scope     Scope          `json:"scope"`
	Event     CaptureEvent   `json:"event"`
	Claims    []CaptureClaim `json:"claims"`
	Generator *Generator     `json:"generator"`
	// Reconcile is async (the dream decides later) or sync (capture_reconcile.go); empty is MEMORY_RECONCILE.
	Reconcile string `json:"reconcile,omitempty"`
	// zone reads the claims' relative dates; the space's default time zone when unset.
	zone *time.Location
	// gateUntil ends the merge gate's wait on the embedder for the whole request (captureGateBudget).
	gateUntil time.Time
	// activation is the space's activation setting (capture_instant.go).
	activation string
	// noReceipt runs the event however often it comes: restoring a space again brings back what was deleted since, and each
	// claim finds its own copy by its pointer.
	noReceipt bool
}

type CaptureItem struct {
	Status string `json:"status"` // accepted | candidate | merged | rejected
	Reason string `json:"reason"`
	// Detail says which field of a claim refused as invalid_claim is wrong, never what it holds.
	Detail      string `json:"detail,omitempty"`
	DedupeKey   string `json:"dedupe_key,omitempty"`
	CandidateID string `json:"candidate_id,omitempty"`
	MemoryID    string `json:"memory_id,omitempty"`
	// Reconcile is the write-time decision, present only when the claim was reconciled in sync.
	Reconcile *ReconcileResult `json:"reconcile,omitempty"`
}

type CaptureResult struct {
	Items []CaptureItem `json:"items"`
}

// captureInputError is nil for a valid capture request, else ErrInvalid naming the first field that is wrong.
func captureInputError(in CaptureInput, now time.Time) error {
	e := in.Event
	checks := []struct {
		ok     bool
		detail string
	}{
		{validScope(in.Scope), "scope: workspace_id, project_id and user_id are required and must be valid labels"},
		{validGenerator(in.Generator), "generator: model, prompt_version and pipeline_version are required (at most 256 characters each)"},
		{len(in.Claims) > 0, "claims: at least one claim is required"},
		{len(in.Claims) <= maxCaptureClaims, fmt.Sprintf("claims: %d sent, at most %d per request", len(in.Claims), maxCaptureClaims)},
		{validRunLabel(e.ID, 256), "event.id: required, at most 256 characters"},
		{slices.Contains(captureEventTypes, e.Type), "event.type: must be one of " + strings.Join(captureEventTypes, ", ")},
		{originProductPattern.MatchString(e.OriginProduct), "event.origin_product: required, a lowercase letter then up to 63 lowercase letters, digits, - or _"},
		{e.SessionID == "" || validRunLabel(e.SessionID, 120), "event.session_id: at most 120 characters"},
		{e.TraceID == "" || validRunLabel(e.TraceID, 256), "event.trace_id: at most 256 characters"},
		{e.OccurredAt != nil, "event.occurred_at: required (RFC 3339 time)"},
		{e.OccurredAt == nil || storableTime(*e.OccurredAt) && !e.OccurredAt.After(now), "event.occurred_at: out of range"},
		{validReconcileMode(in.Reconcile), "reconcile: must be async or sync"},
	}
	for _, c := range checks {
		if !c.ok {
			return invalidf("%s", c.detail)
		}
	}
	return checkConversationInput(e.ConversationTitle, e.ConversationURL)
}

// maxCaptureClaims is how many claims one capture request may carry.
const maxCaptureClaims = 32

// maxClaimText is how many characters one claim's text may have.
const maxClaimText = 4000

func validCaptureClaim(c CaptureClaim) bool { return captureClaimProblem(c) == "" }

// captureClaimProblem names the first field of a claim that is wrong and what it takes, or "" for a
// valid claim. It never repeats what the claim says.
func captureClaimProblem(c CaptureClaim) string {
	checks := []struct {
		ok     bool
		detail string
	}{
		{strings.TrimSpace(c.Text) != "", "text: empty"},
		{runes(c.Text) <= maxClaimText || c.restored && len(c.Text) <= 64000, fmt.Sprintf("text: %d characters, at most %d", runes(c.Text), maxClaimText)},
		{validRunLabel(c.Subject, 128), "subject: required, one line of at most 128 bytes"},
		{slices.Contains(captureKinds, c.Kind), "kind: must be one of " + strings.Join(captureKinds, ", ")},
		{slices.Contains(captureBases, c.Basis), "basis: must be one of " + strings.Join(captureBases, ", ")},
		{len(c.Reason) <= 500, "reason: at most 500 bytes"},
		{len(c.Keywords) <= 20 && validTagInput(c.Keywords), "keywords: at most 20 different ones of at most 128 bytes, none a secret or a system tag"},
		{validClaimLabels(c.Tags, c.Metadata, nil), "tags, metadata: too many, too long, a tag with ':' or a secret"},
		{validEntityInputs(c.Entities), "entities: too many, or a name or type that is not allowed"},
		{validClaimExtras(c), "rule, decision_status, relations: not allowed here, or a relation names no stated entity"},
		{c.Repo == "" || validRunLabel(c.Repo, 128), "repo: one line of at most 128 bytes"},
		{len(c.OccurredFrom) <= 64 && len(c.OccurredTo) <= 64, "occurred_from, occurred_to: at most 64 bytes"},
		{c.Supersedes == nil || c.Supersedes.Collection == "memories" && c.Supersedes.ID != "" && c.Supersedes.Revision > 0, "supersedes: must name a memory, its id and its revision"},
		{validCaptureClaimClassification(c), "risk, risk_reasons, evidence_span, dup_hint: not a valid risk call"},
		{validCaptureClaimEvidence(c), "source_refs, memory_context: not valid, or they do not fit the basis"},
	}
	for _, check := range checks {
		if !check.ok {
			return check.detail
		}
	}
	return ""
}

func validCaptureClaimEvidence(c CaptureClaim) bool {
	if !validMemoryContext(c.MemoryContext, time.Now().UTC()) || c.MemoryContext != nil && (c.MemoryContext.EvidenceKind == "user_statement" && c.Basis != "explicit_user" || c.MemoryContext.EvidenceKind == "tool_observation" && len(c.SourceRefs) == 0) {
		return false
	}
	if len(c.SourceRefs) > 8 || len(c.SourceRefs) > 0 && c.Basis != "inferred" {
		return false
	}
	for _, ref := range c.SourceRefs {
		if ref.Collection != "sources" || !validRunLabel(ref.ID, 256) || ref.Revision < 1 {
			return false
		}
	}
	return true
}

func validCaptureClaimClassification(c CaptureClaim) bool {
	k := c.classification()
	return !(k == nil && (len(c.RiskReasons) > 0 || c.EvidenceSpan != "" || c.DupHint != "") || k != nil && !validClassification(*k))
}

var claimMetaKey = regexp.MustCompile(`^[a-z0-9_.-]{1,32}$`)

// validClaimLabels checks a caller's labels: plain tags may not look like system tags (no
// ':'), and every label and entity name passes the tag privacy filters.
func validClaimLabels(tags []string, meta map[string]string, entities []string) bool {
	if len(tags)+len(meta)+len(entities) > extractLabelsMax || slices.ContainsFunc(tags, func(t string) bool { return strings.Contains(t, ":") }) {
		return false
	}
	for k, v := range meta {
		if !claimMetaKey.MatchString(k) || !validRunLabel(v, 80) {
			return false
		}
	}
	for _, e := range entities {
		if !validRunLabel(e, 80) {
			return false
		}
	}
	return validTagInput(append(claimLabelTags(tags, meta), entities...))
}

// claimLabelTags is the caller's labels as candidate tags, metadata in key order.
func claimLabelTags(tags []string, meta map[string]string) []string {
	out := slices.Clone(tags)
	for _, k := range slices.Sorted(maps.Keys(meta)) {
		out = append(out, "meta:"+k+"="+meta[k])
	}
	return out
}

// claimText is a claim's text for a comparison: how it is spaced and spelled in capitals makes no other claim.
func claimText(text string) string { return strings.ToLower(strings.Join(strings.Fields(text), " ")) }

// captureKey ignores the event, so the same claim from a retry, a replay or a
// later session lands on the same pointer and merges instead of duplicating.
func captureKey(scope Scope, kind, text string, correction ...*Ref) string {
	key := "capture-" + ContentHash(structuredText(struct {
		Version int    `json:"version"`
		Scope   Scope  `json:"scope"`
		Kind    string `json:"kind"`
		Text    string `json:"text"`
	}{1, scope, kind, claimText(text)}))
	if len(correction) > 0 && correction[0] != nil {
		key = "capture-" + ContentHash(key+"\n"+structuredText(correction[0]))
	}
	return key
}

// Capture stores claims as candidates; an extension's OperationHook may refuse it first.
func (s *Service) Capture(ctx context.Context, token string, in CaptureInput) (CaptureResult, error) {
	return withOperation(s, ctx, token, OpCapture, in.Scope, in, func() (CaptureResult, error) { return s.capture(ctx, token, in) })
}

// captureReceipt reads the event's receipt. replay is true when the event was captured
// already. A receipt whose event had rejected claims keeps the hash of those claims: the
// same claims again are a replay, other claims a corrected resend, which runs again.
// seen is the receipt to replace on such a resend (Revision 0 when there is none).
func (s *Service) captureReceipt(ctx context.Context, in CaptureInput, claimsHash string) (seen Record, replay bool, err error) {
	if in.noReceipt {
		return Record{}, false, nil
	}
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var e error
		seen, _, e = getNamed(ctx, tx, colJobs, in.Scope, func(at Scope) string { return captureReceiptID(at, in.Event.ID) })
		return e
	})
	switch {
	case errors.Is(err, ErrNotFound):
		return Record{}, false, nil
	case err != nil:
		return Record{}, false, err
	case seen.Kind != "capture_receipt":
		return Record{}, false, nil
	case seen.RequestHash != "" && seen.RequestHash != claimsHash:
		return seen, false, nil
	}
	return Record{}, true, nil
}

// storeCaptureReceipt records that the event was captured, replacing the receipt of a
// corrected resend. Without the receipt a retry runs the capture again; the result already stands.
func (s *Service) storeCaptureReceipt(ctx context.Context, in CaptureInput, seen Record, out CaptureResult, claimsHash string) {
	if in.noReceipt {
		return
	}
	scope := in.Scope
	now := time.Now().UTC().Truncate(time.Millisecond)
	hash := ""
	if slices.ContainsFunc(out.Items, func(it CaptureItem) bool { return it.Status == "rejected" }) {
		hash = claimsHash
	}
	if err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		if seen.Revision > 0 {
			next := seen
			next.RequestHash, next.Revision, next.UpdatedAt = hash, seen.Revision+1, now
			return tx.Replace(ctx, "jobs", next, seen.Revision)
		}
		return tx.Insert(ctx, "jobs", Record{ID: captureReceiptID(scope, in.Event.ID), Scope: scope, Kind: "capture_receipt", Status: "done", Revision: 1, RequestHash: hash, CreatedAt: now, UpdatedAt: now})
	}); err != nil {
		slog.Warn("memory capture receipt not stored", "workspace", scope.WorkspaceID, "error", err)
	}
}

// captureReceiptID: an event is captured once. A replayed turn may be re-extracted with other
// wording, which no claim-level key can catch, so the receipt is per event.
func captureReceiptID(scope Scope, event string) string {
	return "capture-event-" + ContentHash(structuredText(struct {
		Scope Scope  `json:"scope"`
		Event string `json:"event"`
	}{scope, event}))
}

func (s *Service) capture(ctx context.Context, token string, in CaptureInput) (CaptureResult, error) {
	started := time.Now()
	if err := checkCaptureClock(&in, started.UTC()); err != nil {
		return CaptureResult{}, err
	}
	if err := captureInputError(in, started.UTC()); err != nil {
		return CaptureResult{}, err
	}
	actor, authErr := s.authorize(ctx, token, "read:memory_candidates", in.Scope, "", "")
	if authErr != nil {
		return CaptureResult{}, authErr
	}
	if in.Automated && actor.Role != roleService { // automated captures come from service principals only
		return CaptureResult{}, ErrDenied
	}
	ctx = bindRequestActor(ctx, actor)
	claimsHash := ContentHash(structuredText(in.Claims))
	seen, replay, err := s.captureReceipt(ctx, in, claimsHash)
	if err != nil {
		return CaptureResult{}, err
	}
	if replay {
		out := CaptureResult{Items: make([]CaptureItem, len(in.Claims))}
		for i := range out.Items {
			out.Items[i] = CaptureItem{Status: "merged", Reason: "duplicate_event"}
		}
		return out, nil
	}
	// Space defense rules run before every privacy and secret check (space_settings.go).
	settings, err := s.spaceSettings(ctx, in.Scope)
	if err != nil {
		return CaptureResult{}, err
	}
	in.zone = cmp.Or(in.zone, settings.zone())
	in.gateUntil = started.Add(s.captureGateBudget())
	in.activation = settings.Activation
	out := CaptureResult{Items: make([]CaptureItem, len(in.Claims))}
	transient := false
	for i, c := range in.Claims {
		item, err := s.defendedClaim(ctx, token, in, settings, c)
		if errors.Is(err, errSpaceKEKMissing) {
			// Every claim of the request lands in the same space, so no claim could be written: the
			// whole request is refused (503 naming MEMORY_KEK, as other writes), and no receipt is kept.
			return CaptureResult{}, err
		}
		if err != nil {
			item = CaptureItem{Status: "rejected", Reason: captureErrorCode(err), DedupeKey: item.DedupeKey}
			transient = transient || captureTransient(err, c, item.Reason)
		}
		out.Items[i] = item
		// Identifiers and codes only: claim text never reaches the log.
		slog.Info("memory capture", "event_type", in.Event.Type, "origin", in.Event.OriginProduct, "workspace", in.Scope.WorkspaceID,
			"project", in.Scope.ProjectID, "status", item.Status, "reason", item.Reason, "detail", item.Detail, "candidate_id", item.CandidateID,
			"duration_ms", time.Since(started).Milliseconds())
	}
	if !transient { // a transient failure leaves no receipt, so the client's retry runs again
		s.storeCaptureReceipt(ctx, in, seen, out, claimsHash)
	}
	if capturedAny(out) {
		s.autoApplySpaceTemplate(ctx, token, actor, in.Scope, false)
		s.noteDreamActivity(ctx, in.Scope)
		if in.Scope.AgentID != "" { // a user's own statement lands without the agent (captureClaimScope)
			s.noteDreamActivity(ctx, Scope{WorkspaceID: in.Scope.WorkspaceID, ProjectID: in.Scope.ProjectID, UserID: in.Scope.UserID})
		}
	}
	return out, nil
}

// defendedClaim applies the space settings to a claim before capturing it: a space
// with extraction off takes no automatic captures, and the defense rules run on its texts.
func (s *Service) defendedClaim(ctx context.Context, token string, in CaptureInput, settings SpaceConfig, c CaptureClaim) (CaptureItem, error) {
	if !settings.ExtractionEnabled && slices.Contains(captureAutomaticEvents, in.Event.Type) {
		return CaptureItem{}, ErrExtractionDisabled
	}
	c.Subject = strings.TrimSpace(c.Subject)
	texts, labelsBack := claimLabelTexts(&c)
	if err := s.defendWith(ctx, "", defenseGuard{action: "capture"}, in.Scope, settings.DefenseRules, append([]*string{&c.Subject, &c.Text, &c.Reason, &c.EvidenceSpan, &c.importQuote}, texts...)...); err != nil {
		return CaptureItem{}, err
	}
	labelsBack()
	return s.captureClaim(ctx, token, in, c)
}

// claimLabelTexts exposes copies of the claim's labels to the defense rules; the returned
// func writes the (possibly redacted) metadata values back. The caller's slices stay untouched.
func claimLabelTexts(c *CaptureClaim) ([]*string, func()) {
	c.Tags, c.Entities, c.Relations = slices.Clone(c.Tags), slices.Clone(c.Entities), slices.Clone(c.Relations)
	c.Keywords = slices.Clone(c.Keywords)
	keys := slices.Sorted(maps.Keys(c.Metadata))
	values := make([]string, len(keys))
	texts := []*string{}
	for i, k := range keys {
		values[i] = c.Metadata[k]
		texts = append(texts, &values[i])
	}
	for i := range c.Keywords {
		texts = append(texts, &c.Keywords[i])
	}
	for i := range c.Tags {
		texts = append(texts, &c.Tags[i])
	}
	for i := range c.Entities {
		texts = append(texts, &c.Entities[i].Name)
	}
	for i := range c.Relations { // redacted alike, so a relation still names its redacted entity
		texts = append(texts, &c.Relations[i].Source, &c.Relations[i].Target)
	}
	return texts, func() {
		if len(keys) > 0 {
			c.Metadata = map[string]string{}
			for i, k := range keys {
				c.Metadata[k] = values[i]
			}
		}
	}
}

// captureTransient reports a rejection a retry may get past, so the event keeps no receipt.
func captureTransient(err error, c CaptureClaim, reason string) bool {
	return c.Supersedes != nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrDenied) || errors.Is(err, ErrConflict) || errors.Is(err, ErrCandidateQuota) || reason == "internal_error"
}

func (s *Service) captureClaim(ctx context.Context, token string, in CaptureInput, c CaptureClaim) (CaptureItem, error) {
	if rejected, ok := s.rejectCaptureClaim(ctx, in, c); ok {
		return rejected, nil
	}
	ctx, scope := s.captureScope(ctx, in, c)
	c, key, legacyKey := captureClaimKeys(in, c, scope)
	c.labels = s.ruleLabels(ctx, token, scope, c)
	item := CaptureItem{DedupeKey: key}
	if _, err := s.authorize(ctx, token, "read:memory_candidates", scope, "", ""); err != nil {
		return item, err
	}
	if err := s.captureArchiveRefs(ctx, token, in, c, scope); err != nil {
		return item, err
	}
	canonicalSources, src, err := s.captureSourceRefs(ctx, token, c, scope)
	if err != nil {
		return item, err
	}

	existing, key, err := s.captureExistingPointer(ctx, in, c, scope, key, legacyKey)
	item.DedupeKey = key
	var stale *Record
	if err == nil && existing.Kind == "capture_pointer" {
		if out, done, e := s.captureFromPointer(ctx, token, in, &c, scope, existing, item); done {
			return out, e
		}
		// The earlier memory was deleted, rejected or expired, or its candidate never got past the daily
		// limit (no target): saying it again is a new statement, not a duplicate of nothing.
		stale = &existing
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return item, err
	}

	write := newCaptureWrite(key, scope, stale, c)
	write.prefixSources = canonicalSources
	prepared, preparedSource, merged, err := s.capturePreparation(ctx, token, in, c, scope, key, write, stale, canonicalSources, src)
	if err != nil {
		return item, err
	}
	if merged {
		item.Status, item.Reason = "merged", "duplicate_source"
		return item, nil
	}
	if prepared.Status == "done" {
		return s.captureConcurrentDone(ctx, token, in, c, scope, prepared, item)
	}
	write.prepared, canonicalSources, src = prepared, prepared.Sources, preparedSource

	tags, suspect := captureTags(in, c)
	cand, err := s.Create(ctx, token, "memory_candidates", CreateInput{
		capture:       write,
		MemoryContext: c.MemoryContext, Occurred: c.occurred,
		Scope: scope, Kind: c.Kind, Text: c.Text, Summary: c.Reason, Keywords: wikiUnion([]string{c.Subject}, c.Keywords), Tags: tags, Entities: c.Entities, entityRelations: c.Relations,
		EffectiveAt: c.effectiveAt, ExpiresAt: cmp.Or(c.expiresAt, claimExpiry(c, time.Now())),
		Sources: canonicalSources, Confidence: c.Confidence, Generated: true, Generator: in.Generator,
		SourceEventID: src.ID, Relations: c.SourceRefs, OnSecret: "block", Classification: c.classification(),
		savedFrom: captureSavedFrom(in),
	})
	if err != nil {
		if c.Supersedes != nil || !errors.Is(err, ErrConflict) {
			return item, err
		}
		return s.captureCandidateConflict(ctx, token, in, c, scope, key, item, err)
	}

	item.CandidateID = cand.ID
	switch {
	case c.Supersedes != nil:
		pointer, e := s.Repo.Get(ctx, "jobs", scope, key)
		if e != nil {
			return item, e
		}
		return s.finishCaptureCorrection(ctx, token, in, c, scope, pointer, item)
	case suspect:
		item.Status, item.Reason = "candidate", "review_required:instruction_like"
		return item, nil
	}
	return s.captureSettle(ctx, token, in, scope, cand, item), nil
}

// ruleLabels are the claim's labels; a rule from who may not write one waits for a person.
func (s *Service) ruleLabels(ctx context.Context, token string, scope Scope, c CaptureClaim) []string {
	if c.Rule == "" || s.mayDirect(ctx, token, scope) {
		return c.labels
	}
	return append(slices.Clone(c.labels), needsPersonTag)
}

func (s *Service) rejectCaptureClaim(ctx context.Context, in CaptureInput, c CaptureClaim) (CaptureItem, bool) {
	if problem := captureClaimProblem(c); problem != "" {
		return CaptureItem{Status: "rejected", Reason: "invalid_claim", Detail: problem}, true
	}
	if containsSecret(structuredText(c)) || containsSecret(c.importQuote) {
		// the block itself is audited; nothing of the claim is copied.
		s.auditDeniedInput(ctx, "capture:secret_detected", in.Scope, "")
		return CaptureItem{Status: "rejected", Reason: "secret_detected"}, true
	}
	if claimHasPrivateMarker(c) {
		// <private> text is never stored (hasPrivateMarker); the host strips it, a direct caller may not.
		s.auditDeniedInput(ctx, "capture:private_content", in.Scope, "")
		return CaptureItem{Status: "rejected", Reason: "private_content"}, true
	}
	return CaptureItem{}, false
}

// claimHasPrivateMarker: any text the claim would store holds a <private> span.
func claimHasPrivateMarker(c CaptureClaim) bool {
	texts := append([]string{c.Text, c.Subject, c.Reason, c.EvidenceSpan, c.importQuote}, c.Keywords...)
	return slices.ContainsFunc(texts, hasPrivateMarker)
}

// captureScope is where a claim is kept: a correction stays with the memory it corrects, so a person can
// correct what only one agent uses too; every other claim goes where captureClaimScope says.
func (s *Service) captureScope(ctx context.Context, in CaptureInput, c CaptureClaim) (context.Context, Scope) {
	if c.Supersedes != nil && in.Scope.AgentID != "" {
		if _, err := s.Repo.Get(ctx, colMemories, in.Scope, c.Supersedes.ID); err == nil {
			return ctx, in.Scope
		}
	}
	return captureClaimScope(ctx, in, c)
}

func captureClaimScope(ctx context.Context, in CaptureInput, c CaptureClaim) (context.Context, Scope) {
	scope := in.Scope
	// A user's own statement belongs to the user and project, never to the
	// specialist that happened to hear it; agent results stay agent-scoped.
	if c.Basis == "explicit_user" {
		scope.AgentID = ""
	}
	// Rebind only the scope, then authorize it afresh with the same actor.
	// User-owned capture is not an inferred grant from the observing agent.
	if actor, ok := ctx.Value(requestActorKey{}).(Decision); ok && actor.Scope != scope {
		actor.Scope = scope
		ctx = bindRequestActor(ctx, actor)
	}
	return ctx, scope
}

// captureClaimKeys stamps the claim's own memory context copy with the event
// time, resolves its event span against that time, and returns it with the evidence-bound key and the legacy key.
func captureClaimKeys(in CaptureInput, c CaptureClaim, scope Scope) (CaptureClaim, string, string) {
	c.MemoryContext = copyMemoryContext(c.MemoryContext)
	text := c.Text
	if c.locator != "" { // a file's claim was read later than the file was written: "어제" there is not the day before the read
		text = ""
	}
	if !c.dated {
		c.occurred = resolveOccurred(c.OccurredFrom, c.OccurredTo, text, in.Event.OccurredAt.In(cmp.Or(in.zone, serverZone())))
	}
	if c.MemoryContext != nil {
		at := in.Event.OccurredAt.UTC().Truncate(time.Millisecond)
		c.MemoryContext.ObservedAt = &at
	}
	key := captureKey(scope, c.Kind, c.Text, c.Supersedes)
	if c.MemoryContext != nil {
		key = "capture-" + ContentHash(key+"\n"+memoryContextKey(c.MemoryContext))
	}
	legacyKey := key
	if c.Kind == "episodic" && c.occurred != nil {
		key = "capture-" + ContentHash(key+"\nevent-v1\n"+structuredText(c.occurred))
	}
	return c, captureEvidenceKey(key, c), legacyKey
}

func (s *Service) captureArchiveRefs(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope) error {
	if len(c.ArchiveMessages) == 0 {
		return nil
	}
	if in.Event.SessionID == "" {
		return ErrInvalid
	}
	role := ""
	if c.Basis == "explicit_user" {
		role = "user"
	}
	_, _, err := s.validateArchiveMessageRefs(ctx, token, scope, c.ArchiveMessages, in.Event.SessionID, role)
	return err
}

func (s *Service) captureSourceRefs(ctx context.Context, token string, c CaptureClaim, scope Scope) ([]SourceRef, Record, error) {
	var canonicalSources []SourceRef
	var src Record
	for _, ref := range c.SourceRefs {
		r, e := s.Get(ctx, token, "sources", scope, ref.ID)
		if e != nil {
			return nil, Record{}, e
		}
		if r.Revision != ref.Revision || !live(r) || r.ContentErased {
			return nil, Record{}, ErrConflict
		}
		if src.ID == "" {
			src = r
		}
		canonicalSources = append(canonicalSources, sourceReference(r, cmp.Or(c.locator, "original")))
	}
	return canonicalSources, src, nil
}

// captureExistingPointer returns the pointer stored under key, or under
// legacyKey when that older pointer proves the same evidence, with the key used.
// A space that was renamed may have it under a name from before.
func (s *Service) captureExistingPointer(ctx context.Context, in CaptureInput, c CaptureClaim, scope Scope, key, legacyKey string) (Record, string, error) {
	var existing Record
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var e error
		if existing, e = capturePointer(ctx, tx, c, scope, key, legacyKey); !errors.Is(e, ErrNotFound) {
			return e
		}
		former, err := formerScopes(ctx, tx, scope)
		if err != nil {
			return err
		}
		for _, f := range former {
			_, was, legacyWas := captureClaimKeys(in, c, f.Scope)
			if existing, e = capturePointer(ctx, tx, c, scope, f.id(was), f.id(legacyWas)); !errors.Is(e, ErrNotFound) {
				return e
			}
		}
		return e
	})
	if err == nil {
		key = existing.ID
	}
	return existing, key, err
}

func capturePointer(ctx context.Context, tx Tx, c CaptureClaim, scope Scope, key, legacyKey string) (Record, error) {
	existing, e := tx.Get(ctx, "jobs", scope, key)
	if e == nil && key == legacyKey && existing.Kind == "capture_pointer" && existing.Target != nil {
		candidate, candidateErr := tx.Get(ctx, "memory_candidates", scope, existing.Target.ID)
		if candidateErr != nil && !errors.Is(candidateErr, ErrNotFound) {
			return existing, candidateErr
		}
		if candidateErr == nil && !captureLegacyEvidenceMatches(candidate, c) {
			// A legacy scoped claim cannot stand in for an unscoped one.
			// Fail explicitly instead of silently dropping the new context.
			return existing, ErrConflict
		}
	}
	if errors.Is(e, ErrNotFound) && key != legacyKey {
		// Old pointers did not bind repository or explicit source identities.
		// Reuse one only when its immutable candidate proves the same context.
		old, oldErr := tx.Get(ctx, "jobs", scope, legacyKey)
		if oldErr != nil && !errors.Is(oldErr, ErrNotFound) {
			return existing, oldErr
		}
		if oldErr == nil && old.Kind == "capture_pointer" && old.Target != nil {
			candidate, candidateErr := tx.Get(ctx, "memory_candidates", scope, old.Target.ID)
			if candidateErr != nil && !errors.Is(candidateErr, ErrNotFound) {
				return existing, candidateErr
			}
			if candidateErr == nil && captureLegacyEvidenceMatches(candidate, c) {
				return old, nil
			}
		}
	}
	return existing, e
}

// captureFromPointer settles a claim an existing pointer already answers;
// done is false when the pointer is stale and the claim must be captured anew.
func (s *Service) captureFromPointer(ctx context.Context, token string, in CaptureInput, c *CaptureClaim, scope Scope, existing Record, item CaptureItem) (CaptureItem, bool, error) {
	if existing.Target != nil && existing.Status == "correction_pending" && c.Supersedes != nil {
		item.CandidateID = existing.Target.ID
		out, err := s.finishCaptureCorrection(ctx, token, in, *c, scope, existing, item)
		return out, true, err
	}
	if existing.Target != nil {
		standing, e := s.captureStanding(ctx, scope, existing.Target.ID)
		if e != nil {
			return item, true, e
		}
		if standing != "" {
			return s.standingClaim(ctx, token, in, c, scope, standing, "duplicate_claim", item)
		}
	}
	return item, false, nil
}

// capturePreparation loads the claim's preparation, storing it first when
// missing; merged reports that another provenance already holds the source.
func (s *Service) capturePreparation(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope, key string, write *captureWrite, stale *Record, canonicalSources []SourceRef, src Record) (Record, Record, bool, error) {
	prepared, preparedSource, prepareErr := s.loadCapturePreparation(ctx, token, write)
	if missingPreparation(prepareErr) {
		merged, err := s.captureEnsurePreparation(ctx, token, in, c, scope, key, write, stale, canonicalSources, src)
		if err != nil || merged {
			return Record{}, Record{}, merged, err
		}
		prepared, preparedSource, prepareErr = s.loadCapturePreparation(ctx, token, write)
	}
	return prepared, preparedSource, false, prepareErr
}

// captureEnsurePreparation stores the claim's source evidence and preparation;
// merged reports that another provenance already holds the same source.
func (s *Service) captureEnsurePreparation(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope, key string, write *captureWrite, stale *Record, canonicalSources []SourceRef, src Record) (bool, error) {
	if len(c.SourceRefs) > 0 && len(c.ArchiveMessages) == 0 {
		err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return write.prepare(ctx, tx, canonicalSources, src.ID)
		})
		if err != nil && !errors.Is(err, ErrConflict) {
			return false, err
		}
		return false, nil
	}
	sourceText, sourceGenerator := captureSourceText(in, c)
	sourceRef := "capture:" + in.Event.Type + ":" + in.Event.ID
	if c.importQuote != "" {
		sourceRef = fmt.Sprintf("%s%s#%d:%s", importQuoteSourcePrefix, in.Event.SessionID, c.importMessage, ContentHash(c.importQuote))
	}
	_, err := s.Create(ctx, token, "sources", CreateInput{
		capture:         write,
		ArchiveMessages: c.ArchiveMessages,
		Scope:           scope, Kind: "message", Text: sourceText, Generator: sourceGenerator, Generated: sourceGenerator != nil, OriginProduct: in.Event.OriginProduct,
		SourceRef: sourceRef, CollectedAt: in.Event.OccurredAt,
		IdempotencyKey: "cap-" + ContentHash(key + "\n" + in.Event.ID)[:60], OnSecret: "block",
		savedFrom: captureSavedFrom(in), conversation: in.Event.conversation(),
	})
	if errors.Is(err, ErrConflict) {
		return s.captureSourceConflict(ctx, token, scope, write, stale, canonicalSources, err)
	}
	return false, err
}

// captureSourceText labels every non-user addition to the claim text, and
// names the generator whenever the source is not purely the user's words.
func captureSourceText(in CaptureInput, c CaptureClaim) (string, *Generator) {
	sourceText := captureEvidenceText(c)
	if c.Kind == "episodic" && c.occurred != nil {
		sourceText += "\n[해석된 사건 시각 · 사용자 원문 아님]\n" + structuredText(c.occurred)
	}
	var sourceGenerator *Generator
	if c.Kind == "episodic" && c.occurred != nil {
		sourceGenerator = in.Generator
	}
	if c.Repo != "" && c.Kind != "user" {
		sourceGenerator = in.Generator
		sourceText += "\n[저장소 맥락 메타데이터 · 사용자 원문 아님]\n" + structuredText(c.Repo)
	}
	if c.MemoryContext != nil {
		sourceGenerator = in.Generator
		sourceText += "\n[추출된 맥락 · 사용자 원문 아님]\n" + memoryContextKey(c.MemoryContext)
	}
	if c.Supersedes != nil {
		sourceGenerator = in.Generator
		sourceText += "\n[정정 연결 메타데이터 · 사용자 원문 아님]\n" + structuredText(c.Supersedes) + "\n" + in.Event.ID
	}
	if c.Rule != "" && userOrder(in, c.Basis) {
		// Evidence of its own: the same words saved from another product or as another kind would answer
		// the claim as a duplicate source, and the rule would be lost (captureSourceConflict).
		sourceGenerator = in.Generator
		sourceText += "\n[규칙 표시 · 사용자 원문 아님]\n" + c.Rule
	}
	return sourceText, sourceGenerator
}

func (s *Service) captureSourceConflict(ctx context.Context, token string, scope Scope, write *captureWrite, stale *Record, canonicalSources []SourceRef, err error) (bool, error) {
	// Another event may have committed the source/preparation first.
	_, _, prepareErr := s.loadCapturePreparation(ctx, token, write)
	if prepareErr == nil {
		return false, nil
	} else if !missingPreparation(prepareErr) {
		return false, prepareErr
	} else if stale != nil {
		// Legacy pointers predate preparation records. Reuse only their
		// verified live evidence, preserving immutable provenance.
		src, originalRef, err := s.staleCaptureEvidence(ctx, scope, *stale)
		if err == nil {
			canonicalSources = append(canonicalSources, originalRef)
			err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
				return write.prepare(ctx, tx, canonicalSources, src.ID)
			})
		}
		return false, err
	} else if errors.Is(err, errSourceOtherProvenance) {
		return true, nil
	} else if errors.Is(err, errSourceDeleted) {
		return false, errPreparedSourceGone // final not_found: retrying cannot bring the source back
	}
	return false, err
}

func (s *Service) captureConcurrentDone(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope, prepared Record, item CaptureItem) (CaptureItem, error) {
	if prepared.Target == nil || prepared.Target.Collection != "memory_candidates" {
		return item, ErrConflict
	}
	standing, err := s.captureStanding(ctx, scope, prepared.Target.ID)
	if err != nil {
		return item, err
	}
	if standing == "" {
		return item, ErrConflict
	}
	return s.concurrentClaim(ctx, token, in, c, scope, standing, item)
}

// concurrentClaim answers a claim that another request stored meanwhile. A rule that one could not take
// over makes the client send the claim again; it then finds the pointer (captureFromPointer).
func (s *Service) concurrentClaim(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope, standing string, item CaptureItem) (CaptureItem, error) {
	out, done, err := s.standingClaim(ctx, token, in, &c, scope, standing, "concurrent_duplicate", item)
	if !done {
		return item, ErrConflict
	}
	return out, err
}

func captureTags(in CaptureInput, c CaptureClaim) ([]string, bool) {
	tags := []string{"capture", "event:" + in.Event.Type, "basis:" + c.Basis}
	if c.Supersedes != nil {
		tags = append(tags, pendingCaptureCorrectionTag)
	}
	// Event, session and trace ids travel as tags: the record's own
	// source_event_id/trace_id must name stored evidence, which these are not.
	tags = append(tags, "event_id:"+in.Event.ID)
	tags = append(tags, c.labels...)
	if in.Event.SessionID != "" {
		tags = append(tags, "session:"+in.Event.SessionID)
	}
	if in.Event.TraceID != "" {
		tags = append(tags, "trace:"+in.Event.TraceID)
	}
	if c.Repo != "" && c.Kind != "user" {
		tags = append(tags, "repo:"+c.Repo)
	}
	tags = wikiUnion(tags, append(claimLabelTags(c.Tags, c.Metadata), claimExtraTags(c)...))
	// The tag outlives this call, so no automatic approver can promote it later either.
	suspect := claimLikeInstruction(c)
	if suspect {
		tags = append(tags, instructionLikeTag)
	}
	return tags, suspect
}

// instructionLikeTag marks a claim that reads like an instruction: only a person approves it.
const instructionLikeTag = "review:instruction_like"

func (s *Service) captureCandidateConflict(ctx context.Context, token string, in CaptureInput, c CaptureClaim, scope Scope, key string, item CaptureItem, err error) (CaptureItem, error) {
	// A conflict is a concurrent duplicate only if a committed, live
	// pointer won. Storage/policy failures must leave this event retryable.
	winner, readErr := s.Repo.Get(ctx, "jobs", scope, key)
	if errors.Is(readErr, ErrNotFound) {
		return item, err
	}
	if readErr != nil {
		return item, readErr
	}
	if winner.Kind != "capture_pointer" || winner.Status != "done" || winner.Target == nil || winner.Target.Collection != "memory_candidates" {
		return item, err
	}
	standing, readErr := s.captureStanding(ctx, scope, winner.Target.ID)
	if readErr != nil {
		return item, readErr
	}
	if standing == "" {
		return item, err
	}
	// The losing candidate transaction rolled back. Return the durable
	// winner rather than the discarded local candidate ID.
	return s.concurrentClaim(ctx, token, in, c, scope, standing, item)
}

// captureStanding is the candidate a pointer's claim still stands by, "" when none does: the
// pointer's own, or the one that went back to review when a person undid its approval.
func (s *Service) captureStanding(ctx context.Context, scope Scope, id string) (string, error) {
	standing := ""
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		standing = ""
		for _, id := range []string{id, undoneCandidateID(id)} {
			ok, e := captureTargetLive(ctx, tx, scope, id)
			if e != nil {
				return e
			}
			if ok {
				standing = id
				return nil
			}
		}
		return nil
	})
	return standing, err
}

// captureTargetLive reports a pending or conflicted candidate, or an approved one whose memory is still active.
func captureTargetLive(ctx context.Context, tx Tx, scope Scope, id string) (bool, error) {
	cand, e := tx.Get(ctx, "memory_candidates", scope, id)
	if errors.Is(e, ErrNotFound) || e == nil && (cand.ContentErased || cand.PrivacyQuarantined) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	switch cand.Status {
	case "candidate", "conflicted":
		return cand.ExpiresAt == nil || cand.ExpiresAt.After(time.Now()), nil
	case "approved":
		m, e := tx.Get(ctx, "memories", scope, id)
		if errors.Is(e, ErrNotFound) {
			return false, nil
		}
		return e == nil && live(m) && !m.ContentErased, e
	}
	return false, nil
}

// staleCaptureSource returns the live source a withdrawn claim cited: the one
// its pointer names, else the one its (rejected) candidate names.
func (s *Service) staleCaptureSource(ctx context.Context, scope Scope, pointer Record) (Record, error) {
	src, _, err := s.staleCaptureEvidence(ctx, scope, pointer)
	return src, err
}

func (s *Service) staleCaptureEvidence(ctx context.Context, scope Scope, pointer Record) (Record, SourceRef, error) {
	var src Record
	var originalRef SourceRef
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		refs := append([]SourceRef(nil), pointer.Sources...)
		if pointer.Target != nil {
			cand, e := tx.Get(ctx, "memory_candidates", scope, pointer.Target.ID)
			if e != nil && !errors.Is(e, ErrNotFound) {
				return e
			}
			if e == nil {
				refs = append(refs, cand.Sources...)
			}
		}
		invalid := false
		for _, ref := range refs {
			r, e := tx.Get(ctx, "sources", scope, ref.SourceID)
			if errors.Is(e, ErrNotFound) {
				continue
			}
			if e != nil {
				return e
			}
			if live(r) && !r.ContentErased {
				src, originalRef = r, ref
				if originalRef.Span == nil {
					originalRef = sourceReference(r, "original")
				}
				return nil
			}
			invalid = true
		}
		if invalid {
			return ErrConflict
		}
		return ErrNotFound
	})
	return src, originalRef, err
}

func captureErrorCode(err error) string {
	for _, e := range []error{ErrSecretDetected, ErrDefenseBlocked, ErrExtractionDisabled, ErrDenied, ErrInvalid, ErrConflict, ErrNotFound, ErrCandidateQuota, ErrUnavailable} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return "internal_error"
}

func captureEvidenceText(c CaptureClaim) string { return cmp.Or(c.importQuote, c.Text) }
