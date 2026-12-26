package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/langnote"
	"github.com/FelixBaek/arkism/internal/secretscan"
)

// ---------------------------------------------------------------- extraction

// The extraction prompt is built from parts so a capture profile swaps whole rules
// (capture_assistant.go capturePrompt) instead of appending one an earlier rule overrides.
const (
	extractRole = "You extract durable memory claims from a user's own messages to an AI coding agent.\n"
	extractKeep = `- Keep ONLY what the USER explicitly stated that should still hold in future sessions: lasting preferences, standing
  instructions ("앞으로/항상/하지 마"), project goals, decisions, facts about their own systems, corrections of facts.
- Ignore one-off task requests ("고쳐줘", "처리해", "해줘"), questions, complaints, chit-chat, temporary ideas, and anything
  only the assistant said. Do not infer habits or guess intent.
  Task-specific permissions, spending limits, temporary research goals and corrections of your current assignment
  are not standing rules. Quoted proposals and hypothetical examples are not adopted decisions.
  A pasted draft of a policy, world or character is reference material, not evidence of the user's adopted decision.
  Keep supported standing project rules from mixed turns and omit only their temporary task requests.
  A commit-size constraint is a procedural rule, not a spending permission. Keep explicit lasting dislikes and
  ongoing system/account facts, including a stated monthly API grant; retain any tentative wording in text.
`
	extractText = `- text: one standalone sentence in MEMORY_LANGUAGE (given in the user message; auto = the language the user wrote it in, never
  translated), faithful to the user's meaning, understandable without this chat. Add nothing.
  It must name what it is about (the product, project, screen or tool). A rule whose subject only this chat knows is not a claim.
  Retain the explicitly named project in every extracted rule; never turn a project-specific rule into a global one.
  "This repository" (이 저장소, 이 프로젝트) is REPOSITORY from the user message; when REPOSITORY is unknown, keep the
  user's words ("this repository") and never name a folder, path or directory you were not given.
- Record the content itself, not the user's action: not "the user asked for X" but what X is.
`
	extractSpeakers = "- Only the user's words count: never extract something the assistant said, proposed or restated, even if the user agreed with \"응\".\n"
)

const extractPrompt = extractRole + extractFormat + extractKeep + extractText + extractSpeakers + extractTail

const extractFormat = `Return JSON only: {"claims":[{"subject":"...","text":"...","kind":"user|decision|procedural|lesson|person|episodic","quote":"...","reason":"...","confidence":0.0,"supersedes_id":null,"risk":"high|medium|low","risk_reasons":["..."],"dup_hint":"","rule":"","decision_status":"","temporary":false,"entities":[],"relations":[]}]}
Rules:
`

const extractTail = `- A change keeps both sides: "<what> uses Y instead of X". Turn relative dates (today, next week) into absolute ones using TODAY.
- occurred_from / occurred_to: the days the event the claim describes happened, as YYYY-MM-DD (YYYY-MM for a whole month),
  resolved against TODAY; the same day twice for one day. Use empty strings for a standing rule or an undated statement.
- Preserve every condition, exception, negation, uncertainty and stated change-effective time in text itself.
  Do not turn a conditional or tentative statement into an unconditional rule. Do not invent a date, domain or certainty.
- memory_context is optional and normally null. Supply it only for material applicability, uncertainty or a stated
  change-effective time. Its fields are domains (personal and/or work, only when supported), applicability,
  uncertainty, valid_from and semantic_kind (fact|preference|correction|lesson|failure_recovery).
  If the domain is unknown, use null and keep all qualifiers in text. A domain restriction (personal-only/work-only)
  is a real applicability condition: preserve it in text and applicability, not just in the domains label.
   applicability, uncertainty and valid_from must each be an exact contiguous quotation from the SAME user message,
   also contained in quote. Copy the original wording, spelling and spacing; do not paraphrase or normalize these
   fields, even dates (copy the user's date phrase). Use empty strings for unstated qualifiers.
   Include enough of that message in quote to cover every nonempty context field within quote's first 2000 characters.
   If one such quotation cannot support the context, use null and preserve all qualifiers in text.
   Classification labels alone do not need memory_context. Never treat future valid_from as already active.
  Never supply evidence_kind or observed_at: those are not model declarations.
- quote: an exact contiguous substring copied from the user's message that supports the claim.
- kind: user = personal preference/working style; decision = project/product decision or fact about their systems;
  procedural = standing how-to rule; lesson = a mistake to avoid that the user pointed out;
  person = a lasting fact the user states about another person (their role, team, who they report to, how to work with them);
  episodic = something that happened that the user will want to recall later (what happened, when, who was there), with
  occurred_from/occurred_to set when the user gives or implies the day.
- rule: "always" or "never" when the claim is a standing rule the user states with always/never wording ("항상", "앞으로 꼭",
  "절대 하지 마", "never", "always"); else "". A person approves it before it becomes a rule agents must follow.
- decision_status (kind decision only, else ""): proposed = being considered, not settled; confirmed = the user settled it;
  dropped = the user abandoned it (keep what was dropped in text).
- temporary: true when the user limits the statement to now ("이번만", "이번 주만", "당분간", "this time", "for now");
  such a claim expires on its own. A one-off task request is still not a claim.
- entities: the people, teams and projects the claim names, as {"name": as written, "type": person|organization|project|product|tool|place};
  [] when none. relations: lasting links between two of those names the user states, as {"source", "relation", "target"},
  relation a lowercase snake_case label such as has_role, member_of, reports_to, works_on; [] when none. A role name used as a
  relation target is an entity too.
- subject: 1-4 words naming the topic.
- Skip a claim only when an EXISTING MEMORY already states the same fact. A new detail about a known topic (another date,
  name, number, place, item or reason) is a new claim. If a claim corrects one of them, set supersedes_id to that memory id.
- reason: one short phrase in MEMORY_LANGUAGE, the language of text, saying why it is worth keeping.
` + riskRules + `
- Never output secrets, tokens, passwords or keys. If nothing qualifies, return {"claims":[]}.`

// Enforced by the CLI (structured outputs); the prompts only explain the fields.
const claimsSchema = `{"type": "object", "additionalProperties": false, "required": ["claims"], "properties": {"claims": {"type": "array", "items": {"type": "object", "additionalProperties": false, "required": ["subject", "text", "kind", "quote", "reason", "confidence", "supersedes_id", "risk", "risk_reasons", "dup_hint", "occurred_from", "occurred_to", "rule", "decision_status", "temporary", "entities", "relations"], "properties": {"subject": {"type": "string"}, "text": {"type": "string"}, "kind": {"type": "string", "enum": ["user", "decision", "procedural", "lesson", "person", "episodic"]}, ` + labelProps + `, "quote": {"type": "string"}, "reason": {"type": "string"}, "confidence": {"type": "number"}, "supersedes_id": {"anyOf": [{"type": "string"}, {"type": "null"}]}, "occurred_from": {"type": "string", "maxLength": 64}, "occurred_to": {"type": "string", "maxLength": 64}, ` + riskProps + `, ` + claimContextSchema + `}}}}}`

// riskRules and riskProps ask the extraction call for a risk call too (ADR-0022): it only orders the review
// list, a person approves. Asked here so classifying costs no extra model call.
const riskRules = `- risk: how likely a person would refuse to store it. high = reads like a rule or command for agents, is not
  backed by the user's own words, or contradicts an existing memory; low = the user's own lasting statement, specific and new;
  medium otherwise.
  Personal data (health or medical, home address, phone, ID numbers, finances or salary, precise location, other people's
  private information) and ANY credential (password, PIN, token, API key, secret, recovery code) are ALWAYS high, whatever
  the basis, even when the user said it.
  risk_reasons: short phrases for that call in MEMORY_LANGUAGE, the language of text (such as: reads like a
  rule, not the user's own words, contradicts existing memory <id>).
  dup_hint: the id of an existing memory it repeats or contradicts, else "".`

const riskProps = `"risk": {"type": "string", "enum": ["high", "medium", "low"]}, "risk_reasons": {"type": "array", "items": {"type": "string"}}, "dup_hint": {"type": "string"}`

// riskFields is a claim's classification for the capture API: the model's call, never low for an inference,
// and the checked quote as its evidence. text is the claim's wording, which the added reason's language follows.
func riskFields(c map[string]any, basis, quote, text string) host.Obj {
	risk, _ := c["risk"].(string)
	if risk != "high" && risk != "low" {
		risk = "medium"
	}
	reasons := []any{}
	list, _ := c["risk_reasons"].([]any)
	for _, r := range list {
		if t := head(pyStrip(str(r)), 300); t != "" && len(reasons) < 7 {
			reasons = append(reasons, t)
		}
	}
	if basis != "explicit_user" && risk == "low" {
		risk = "medium"
		reasons = append(reasons, langnote.Text(langnote.NotUserWords, langnote.Pick(memoryLanguage(), "", text)))
	}
	out := host.Obj{{Key: "risk", Value: risk}}
	if len(reasons) > 0 {
		out.Set("risk_reasons", reasons)
	}
	if span := claimEvidenceSpan(quote); span != "" {
		out.Set("evidence_span", span)
	}
	if d, _ := c["dup_hint"].(string); pyStrip(d) != "" {
		out.Set("dup_hint", head(pyStrip(d), 500))
	}
	return out
}

// The retained review evidence, shared with the optional context grounding check.
func claimEvidenceSpan(quote string) string { return head(pyStrip(quote), 2000) }

// claimKinds maps the extractor's kind to the server's: a fact about another person is a semantic
// memory carrying that person as an entity.
var claimKinds = map[any]string{"user": "user", "decision": "decision", "procedural": "procedural", "lesson": "lesson", "person": "semantic", "episodic": "episodic"}

// messageDay is the TODAY the extraction resolves "yesterday" and "next week" against: the date of
// the last queued message, not the drain's own run (a queued job can be drained hours or days later),
// on the calendar of the person who wrote it.
func messageDay(job map[string]any, cued []any) string {
	at := time.Now()
	if len(cued) > 0 {
		if m, ok := cued[len(cued)-1].(map[string]any); ok {
			if t, err := time.Parse(time.RFC3339Nano, str(m["at"])); err == nil {
				at = t
			}
		}
	}
	return at.In(messageZone(job)).Format("2006-01-02")
}

// messageZone is the time zone a job was written in: the PC's own when it sent it, this computer's in
// the app's built-in Arkism, else the space's default_timezone (the server fills in its own when the space sets none).
func messageZone(job map[string]any) *time.Location {
	if offset, ok := host.Int(job["utc_offset"]); ok {
		return time.FixedZone("", int(offset))
	}
	if name := strField(spaceConfig()["default_timezone"]); name != "" && os.Getenv("ARKISM_PC_LOCAL") != "1" {
		if zone, err := time.LoadLocation(name); err == nil {
			return zone
		}
	}
	return time.Local
}

// norm is re.sub(r"\s+", " ", s).strip().lower().
func norm(s string) string { return strings.ToLower(strings.Join(pyFields(s), " ")) }

// asList is a JSON list, or TypeError as Python iteration would raise.
func asList(v any) ([]any, error) {
	l, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: not a list", errType)
	}
	return l, nil
}

// asDict is a JSON object, or AttributeError as Python .get would raise.
func asDict(v any) (map[string]any, error) {
	// Evidence preparation hands back ordered objects; read them like dicts.
	if o, ordered := v.(host.Obj); ordered {
		m := make(map[string]any, len(o))
		for _, kv := range o {
			m[kv.Key] = kv.Value
		}
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: has no attribute 'get'", errAttr)
	}
	return m, nil
}

// claimQuoteMatches keeps message boundaries and the original spelling intact.
// Older user-only rows omit role; an explicit non-user role is not evidence.
func claimQuoteMatches(quote string, users []any) ([]map[string]any, error) {
	var matches []map[string]any
	for _, u := range users {
		um, err := asDict(u)
		if err != nil {
			return nil, err
		}
		if role, present := um["role"]; present && role != "user" {
			continue
		}
		text, isString := um["text"].(string)
		if pyStrip(quote) != "" && isString && strings.Contains(text, quote) {
			matches = append(matches, um)
		}
	}
	return matches, nil
}

// buildClaims checks the model's claims: a claim whose quote is not the user's literal words is
// only an inference, and a unique literal quote links its one source record.
func buildClaims(raw []any, userText string, related []map[string]any, users []any) ([]any, error) {
	claims, _, err := buildClaimsWithReceipt(raw, userText, related, users)
	return claims, err
}

// The server's limits (captureClaimProblem): it counts a claim's text in characters, but its reason
// and subject in bytes. A claim over one of them is refused as invalid_claim and lost.
const (
	claimTextRunes    = 4000
	claimReasonBytes  = 500
	claimSubjectBytes = 120
)

// claimSubject is the model's subject, "general" when it gave none, within the server's limit.
func claimSubject(c map[string]any) string {
	return or(strings.TrimSpace(clipBytes(pyStrip(str(or(c["subject"], "general"))), claimSubjectBytes)), "general").(string)
}

func buildClaim(c map[string]any, text, userText string, related []map[string]any, users []any) (map[string]any, error) {
	quote := str(or(c["quote"], ""))
	kind, known := claimKinds[hashable(c["kind"])]
	if !known {
		kind = "decision"
	}
	basis, matches, err := claimBasis(c, quote, userText, users)
	if err != nil {
		return nil, err
	}
	claim := map[string]any{"subject": claimSubject(c), "text": head(text, claimTextRunes), "kind": kind, "basis": basis,
		"reason": clipBytes(str(or(c["reason"], "")), claimReasonBytes)}
	for _, f := range riskFields(c, basis, quote, text) {
		claim[f.Key] = f.Value
	}
	switch conf := c["confidence"].(type) {
	case bool:
		claim["confidence"] = map[bool]float64{true: 1, false: 0}[conf]
	case json.Number, float64, int, int64:
		f, _ := num(conf)
		claim["confidence"] = min(max(f, 0), 1)
	}
	claimEventDates(c, claim)
	claimExtractionLabels(c, claim)
	var sup map[string]any
	for _, r := range related { // {r["id"]: r} keeps the last row per id
		if id := hashable(c["supersedes_id"]); id != nil && eq(r["id"], id) {
			sup = r
		}
	}
	if sup != nil {
		claim["supersedes"] = host.Obj{{Key: "collection", Value: "memories"}, {Key: "id", Value: sup["id"]}, {Key: "revision", Value: sup["revision"]}}
	}
	// A unique literal quote identifies one known input record; no similarity matching.
	if basis == "explicit_user" && len(matches) == 1 {
		if truthy(matches[0]["archive_refs"]) {
			claim["archive_messages"] = matches[0]["archive_refs"]
		} else if truthy(matches[0]["archive_ref"]) {
			claim["archive_messages"] = []any{matches[0]["archive_ref"]}
		}
	}
	for k, v := range claim {
		if v == nil {
			delete(claim, k)
		}
	}
	return claim, nil
}

// claimBasis is explicit_user when the quote is the user's literal words, else an inference; another
// speaker's claim (markSpeakers' basis_hint) is never the user's.
func claimBasis(c map[string]any, quote, userText string, users []any) (string, []map[string]any, error) {
	if hint, ok := c["basis_hint"].(string); ok {
		return hint, nil, nil
	}
	matches, err := claimQuoteMatches(quote, users)
	if err != nil {
		return "", nil, err
	}
	// Aggregate-only legacy callers cannot establish message boundaries.
	if len(matches) > 0 || users == nil && pyStrip(quote) != "" && strings.Contains(userText, quote) {
		return "explicit_user", matches, nil
	}
	return "inferred", matches, nil
}

// claimEventDates copies the extractor's event dates; the server checks them against the
// message time and drops implausible ones.
func claimEventDates(c, claim map[string]any) {
	for _, k := range []string{"occurred_from", "occurred_to"} {
		if d := pyStrip(str(or(c[k], ""))); d != "" {
			claim[k] = head(d, 64)
		}
	}
}

// hashable is v when Python could use it as a dict key, else nil.
func hashable(v any) any {
	switch v.(type) {
	case map[string]any, []any, host.Obj:
		return nil
	}
	return v
}

// sendCapture posts the claims of one event and logs each item's outcome.
func sendCapture(eventType, eventID, sid string, occurredAt any, claims []any, origin string, started float64, gen host.Obj) ([]any, error) {
	if err := privateCapturePolicy("capture_policy_wait"); err != nil {
		return nil, err
	}
	if started == 0 {
		started = monotonic()
	}
	var items []any
	// The server takes captureClaimsMax claims a request; later parts get their own event id.
	for i := 0; i < len(claims); i += captureClaimsMax {
		id := eventID
		if i > 0 {
			id = fmt.Sprintf("%s:%d", eventID, i/captureClaimsMax)
		}
		part, err := postCapture(eventType, id, sid, occurredAt, claims[i:min(i+captureClaimsMax, len(claims))], origin, gen)
		if err != nil {
			return nil, err
		}
		items = append(items, part...)
	}
	for _, v := range items {
		item, err := asDict(v)
		if err != nil {
			return nil, err
		}
		metric(kv("event", eventType), kv("session", head(sid, 12)), kv("status", item["status"]), kv("reason", item["reason"]),
			kv("candidate_id", or(item["candidate_id"], item["memory_id"])), kv("latency_ms", int((monotonic()-started)*1000)))
	}
	return items, nil
}

// postCapture sends one capture request and returns its items.
func postCapture(eventType, eventID, sid string, occurredAt any, claims []any, origin string, gen host.Obj) ([]any, error) {
	body := host.Obj{{Key: "scope", Value: capScope()}, {Key: "generator", Value: gen}, {Key: "claims", Value: claims}}
	if sessionProcessorOn() { // the server accepts automated capture only from a service role
		body = append(body, host.KV{Key: "automated", Value: true})
	}
	body = append(body, host.KV{Key: "event", Value: host.Obj{{Key: "id", Value: eventID}, {Key: "type", Value: eventType}, {Key: "origin_product", Value: origin},
		{Key: "session_id", Value: head(sid, 120)}, {Key: "occurred_at", Value: occurredAt}}})
	if privatePayload(body) {
		return nil, sessionWait("capture_private_content")
	}
	res, err := capPost("/v1/capture", body, 60*time.Second)
	if err != nil {
		return nil, err
	}
	raw, has := res["items"]
	if !has {
		return nil, fmt.Errorf("%w: 'items'", errKey)
	}
	return asList(raw)
}

var captureOrigins = map[string]bool{"claude_code": true, "codex": true, "zcode": true, "gemini": true, "grok": true, "deepseek": true, "langgraph": true, "hermes": true, "antigravity": true}

// queuedOrigin: a shared spool must retain the producer, independent of its next drainer.
func queuedOrigin(job map[string]any) (string, error) {
	markers := []any{job["origin"]}
	for _, field := range []string{"archive_locator", "archive_context"} {
		if evidence, has := job[field]; has && evidence != nil {
			m, ok := evidence.(map[string]any)
			if !ok {
				return "", runtimeErr("capture_origin_invalid")
			}
			markers = append(markers, m["origin"])
		}
	}
	event, isStr := or(job["event_id"], "").(string)
	if v, has := job["event_id"]; has && v != nil {
		event, isStr = v.(string)
	}
	if !isStr {
		return "", runtimeErr("capture_origin_invalid")
	}
	prefix, _, _ := strings.Cut(event, ":")
	if prefix = strings.ReplaceAll(prefix, "-", "_"); captureOrigins[prefix] {
		markers = append(markers, prefix)
	}
	seen := map[string]bool{}
	var first string
	for _, v := range markers {
		if v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok || !captureOrigins[s] {
			return "", runtimeErr("capture_origin_invalid")
		}
		if len(seen) == 0 {
			first = s
		}
		seen[s] = true
	}
	if len(seen) > 1 {
		return "", runtimeErr("capture_origin_mismatch")
	}
	if first == "" {
		return capOrigin, nil
	}
	return first, nil
}

// retryableReasons are the rejections worth sending again. A correction whose memory was edited meanwhile can be
// refused every time, so it uses up its attempts instead of waiting like the server's own troubles.
var retryableReasons = map[any]string{"dependency_unavailable": "capture_retryable", "internal_error": "capture_retryable", "revision_conflict": "revision_conflict"}

// process extracts and sends one spooled job; persist checkpoints the job before each
// at-least-once step so a retry resends the exact request.
func process(job map[string]any, persist func() error) (err error) {
	defer recovered(&err)
	checkPolicy := func() error { return privateCapturePolicy("capture_policy_wait", str(or(job["cwd"], ""))) }
	if err := checkPolicy(); err != nil {
		return err
	}
	if persist != nil {
		checkpoint := persist
		persist = func() error {
			if err := checkPolicy(); err != nil {
				return err
			}
			return checkpoint()
		}
	}
	if privatePrepared(job, "prepared_capture") || privatePrepared(job, "session_prepared") {
		return sessionWait("capture_private_prepared")
	}
	origin, err := queuedOrigin(job)
	if err != nil {
		return err
	}
	rawUsers, has := job["users"]
	if !has {
		return fmt.Errorf("%w: 'users'", errKey)
	}
	users, err := asList(rawUsers)
	if err != nil {
		return err
	}
	reason, err := machineTurns(origin, users)
	if err != nil {
		return err
	}
	if reason != "" {
		metric(kv("event", "capture_skipped"), kv("reason", reason))
		return nil
	}
	if _, err := loadSpaceConfig(); err != nil { // without the settings a turn could be dropped or sent against them
		return err
	}
	if sessionProcessing() {
		return sessionProcess(job, persist, origin)
	}
	if users, err = sanitizeLegacyUsers(job, users, persist); err != nil {
		return err
	}
	started := monotonic()
	sid := job["session_id"].(string) // KeyError/TypeError surface through recovered
	cued := cuedUsers(users)
	if captureEveryTurn() {
		cued = users
	}
	checkpoint := persist
	if checkpoint == nil {
		checkpoint = func() error { return nil }
	}
	if len(cued) > 0 && !truthy(job["captured"]) {
		if err := captureCued(job, cued, sid, origin, started, checkPolicy, checkpoint); err != nil {
			return err
		}
	}
	if len(cued) == 0 && len(users) > 0 {
		metric(kv("event", job["type"]), kv("session", head(sid, 12)), kv("status", "skipped_no_cue"), kv("turns", len(users)))
	}
	return storeTurns(job, cued, origin, checkpoint)
}

// machineTurns names what the queued turns are when a person typed none of them, else "".
func machineTurns(origin string, users []any) (string, error) {
	internal, err := allCodexInternal(origin, users)
	if err != nil {
		return "", err
	}
	if internal {
		return "codex_ambient_prompt", nil
	}
	if allEnvelopes(users) { // queued by a client that still took these for the user's words
		return "coordinator_prompt", nil
	}
	return "", nil
}

// allCodexInternal reports whether every queued turn is a Codex ambient prompt (false for no turns).
func allCodexInternal(origin string, users []any) (bool, error) {
	allInternal := len(users) > 0
	for _, u := range users {
		um, err := asDict(u)
		if err != nil {
			return false, err
		}
		if !internalCodexPrompt(origin, um["text"]) {
			allInternal = false
			break
		}
	}
	return allInternal, nil
}

// allEnvelopes reports whether every queued turn is only a coordinator envelope (false for no turns).
func allEnvelopes(users []any) bool {
	for _, u := range users {
		row, _ := u.(map[string]any)
		text, _ := row["text"].(string)
		if end, ok := envelopeAt(text, 0); !ok || pyStrip(text[end:]) != "" {
			return false
		}
	}
	return len(users) > 0
}

// sanitizeLegacyUsers redacts the turns of an old spool file that may predate redaction.
// Sanitize before cue matching, searching or extraction, and never use hashes derived from private text.
func sanitizeLegacyUsers(job map[string]any, users []any, persist func() error) ([]any, error) {
	if !privatePayload(users) {
		return users, nil
	}
	users, _ = privateData(users).([]any)
	if privatePayload(users) {
		return nil, sessionWait("capture_private_content")
	}
	for _, user := range users {
		if row, ok := user.(map[string]any); ok {
			delete(row, "archive_hint")
			delete(row, "archive_ref")
			delete(row, "archive_refs")
		}
	}
	job["users"] = users
	delete(job, "archive_locator")
	if persist != nil {
		if err := persist(); err != nil {
			return nil, err
		}
	}
	return users, nil
}

// cuedUsers is the turns whose text carries a memory cue; a malformed turn panics into recovered.
func cuedUsers(users []any) []any {
	var cued []any
	if !extractionOn() { // only what the user asked to remember and did not take back, as the server takes it
		for i, standing := range standingOrders(userTexts(users)) {
			if standing {
				cued = append(cued, users[i])
			}
		}
		return cued
	}
	for _, u := range users {
		if text := u.(map[string]any)["text"].(string); rememberOrder(text) || takesBack(text) || cueRE.MatchString(text) {
			cued = append(cued, u)
		}
	}
	return cued
}

// captureCued prepares the cued turns' claims once, then delivers them at least once.
func captureCued(job map[string]any, cued []any, sid, origin string, started float64, checkPolicy, checkpoint func() error) error {
	prepared, _ := job["prepared_capture"].(map[string]any)
	if job["prepared_capture"] == nil {
		var err error
		if prepared, err = prepareCapture(job, cued, sid, origin, checkPolicy, checkpoint); err != nil {
			return err
		}
	}
	if err := retainClaimContextReceipt(job, prepared, cued); err != nil {
		return err
	}
	claims := prepared["claims"].([]any)
	eventType := prepared["event_type"].(string)
	if len(claims) > 0 {
		if err := checkPolicy(); err != nil {
			return err
		}
		// A request prepared without its generator is older than hookPipeline's v2, and so is its event.
		gen, err := preparedClaimGenerator(prepared, strings.ReplaceAll(origin, "_", "-")+"-hook-v1")
		if err != nil {
			return err
		}
		items, err := sendPrepared(prepared, job["event_id"].(string), sid, origin, started, gen)
		if err != nil {
			return err
		}
		if len(items) != len(claims) {
			return runtimeErr("capture_response_invalid")
		}
		merged, retry, err := mergeCaptureItems(job, items, claims)
		if err != nil {
			return err
		}
		job["capture_items"] = merged
		if err := checkpoint(); err != nil {
			return err
		}
		if retry != "" {
			return runtimeErr(retry)
		}
		job["captured"], job["session_candidates"] = true, len(claims)
		if err := checkpoint(); err != nil {
			return err
		}
	} else {
		status := "no_claims"
		if prepared["context_rejections"] != nil {
			status = "context_withheld"
		}
		metric(kv("event", eventType), kv("session", head(sid, 12)), kv("status", status))
		if status == "context_withheld" {
			return runtimeErr("capture_context_all_withheld")
		}
	}
	job["captured"] = true
	return nil
}

// promptRepository names the conversation's repository for the extraction: the model runs in the
// capture state folder, and without a name it took that folder's name for "this repository".
func promptRepository(job map[string]any) string {
	return or(repoKey(str(or(job["cwd"], ""))), "unknown").(string)
}

// secretMask stands for a credential in text sent to a model.
const secretMask = "[REDACTED]"

// prepareCapture extracts the cued turns' claims and checkpoints the exact request before delivery.
func prepareCapture(job map[string]any, cued []any, sid, origin string, checkPolicy, checkpoint func() error) (map[string]any, error) {
	linked, err := linkedUsers(job, cued, sid, origin)
	if err != nil {
		return nil, err
	}
	texts := make([]string, len(cued))
	for i, u := range cued { // a credential in the message never reaches the search or the model
		texts[i] = secretscan.Redact(u.(map[string]any)["text"].(string), secretMask)
	}
	userText := strings.Join(texts, "\n")
	eventType := captureEventType(texts...)
	if err := checkPolicy(); err != nil {
		return nil, err
	}
	found, _, err := search(head(userText, 2000), host.ProjectKey(str(or(job["cwd"], ""))), 5, 60)
	if err != nil {
		return nil, err
	}
	related, existing, err := relatedMemories(found)
	if err != nil {
		return nil, err
	}
	defer useModelSession(sid)() // one endpoint conversation per captured session
	mode, density := captureMode(), captureDensity()
	system := redactPrivate(withGuidance(capturePrompt(mode, density)))
	raw, err := extractWindows(density, texts, func(text string) (any, error) {
		return privateModel(system, fmt.Sprintf("TODAY: %s\nMEMORY_LANGUAGE: %s\nREPOSITORY: %s\n\nEXISTING MEMORIES:\n%s\n\nUSER MESSAGES:\n%s%s", messageDay(job, cued), memoryLanguage(), promptRepository(job), existing, text, secretscan.Redact(assistantSection(mode, job), secretMask)),
			capModel, 120*time.Second, captureSchema(mode), "claims", str(or(job["cwd"], "")))
	})
	if err != nil {
		return nil, err
	}
	markSpeakers(raw, str(or(job["assistant"], "")), userText)
	claims, contextReceipt, err := buildClaimsWithReceipt(raw, userText, related, linked)
	if err != nil {
		return nil, err
	}
	tagClaimRepo(job, claims)
	prepared := map[string]any{"event_type": eventType, "occurred_at": cued[len(cued)-1].(map[string]any)["at"], "claims": claims, "generator": extractionGenerator(hookPipeline(origin))}
	splitOrder(prepared, linked)
	if contextReceipt != nil {
		prepared["context_rejections"], err = bindClaimContextReceipt(contextReceipt, job["event_id"], cued)
		if err != nil {
			return nil, err
		}
	}
	if privatePayload(prepared) {
		return nil, sessionWait("capture_private_prepared")
	}
	job["prepared_capture"] = prepared
	if err := checkpoint(); err != nil { // persist the exact request before at-least-once delivery
		return nil, err
	}
	return prepared, nil
}

// linkedUsers links the cued turns to their archive records. Turns whose message the server withholds go without
// a link, and so do turns typed in a folder of their own when the conversation also worked in an excluded one:
// its transcript is never archived.
func linkedUsers(job map[string]any, cued []any, sid, origin string) ([]any, error) {
	users, err := archivedUsers(job, cued, sid, origin)
	if err != nil && (errors.Is(err, errEvidenceWithheld) || errorCode(err) == "archive_capture_policy_wait" && excludedElsewhere(job, origin)) {
		return evidenceWithoutArchiveLinks(cued), nil
	}
	return users, err
}

// excludedElsewhere reports that neither the job's own folder nor the one its agent keeps transcripts in is excluded.
func excludedElsewhere(job map[string]any, origin string) bool {
	cwd := sstr(job["cwd"])
	kept := map[string]string{"claude_code": capProjects, "codex": capCodexSessions, "zcode": filepath.Dir(capZcodeDB)}[origin]
	if path, _ := objGet(job["archive_context"], "path"); truthy(path) {
		kept = archivePathDir(sstr(path))
	}
	return cwd != "" && privateCapturePolicy("capture_policy_wait", cwd, kept) == nil
}

// archivedUsers finds the turns in their archive, through the job's archive locator when it has one.
func archivedUsers(job map[string]any, cued []any, sid, origin string) ([]any, error) {
	var err error
	context, sourceUsers, root := job["archive_context"], cued, capProjects
	if locator, _ := job["archive_locator"].(map[string]any); truthy(job["archive_locator"]) {
		if len(cued) != 1 || locator["session_id"] != sid || locator["origin"] != origin || locator["device"] != client() {
			return nil, runtimeErr("archive_locator_invalid")
		}
		if locator["origin"] == "hermes" {
			sourceUsers, err = evidencePrepareHermes(locator, cued, str(job["cwd"]))
			if err != nil {
				return nil, err
			}
		} else if locator["origin"] == "zcode" {
			source := capZcodeDB
			if locator["device"] == "pc" {
				source = filepath.Join(archivePC, "zcode-sessions")
			}
			if sourceUsers, err = evPrepareZcode(locator, cued, source); promptPrivate(locator, err) {
				return evidenceWithoutArchiveLinks(cued), nil
			} else if err != nil {
				return nil, err
			}
		} else {
			var hint any
			if context, hint, root, err = evLocatePrompt(locator); promptPrivate(locator, err) {
				return evidenceWithoutArchiveLinks(cued), nil
			} else if err != nil {
				return nil, err
			}
			if hint == nil { // a queued prompt: present in the transcript, but no user record to cite
				metric(kv("event", "archive_prompt_unlinked"), kv("session", head(sid, 12)))
			}
			sourceUsers = []any{hintedUser(cued[0], hint)}
		}
	}
	return evPrepareUsers(context, sourceUsers, root)
}

// promptPrivate reports that a queued prompt belongs to a session marked private: found in the
// transcript here, or reported by the PC that keeps the transcript to itself.
func promptPrivate(locator map[string]any, err error) bool {
	return errors.Is(err, errEvidencePrivate) || errorCode(err) == "archive_prompt_pending" && locator["device"] == "pc" &&
		relayPrivate(sstr(locator["session_id"]))
}

// captureEventType names the capture event the user's own messages call for. Each is read by itself: what
// one of them pastes or refuses says nothing about another, unless it takes an earlier order back.
func captureEventType(texts ...string) string {
	if slices.Contains(standingOrders(texts), true) {
		return "explicit_remember"
	} else if slices.ContainsFunc(texts, correctionRE.MatchString) {
		return "user_corrected_fact"
	}
	return "turn_completed"
}

// relatedMemories reads the search hits and renders them as the prompt's EXISTING MEMORIES.
func relatedMemories(found []any) ([]map[string]any, string, error) {
	related := make([]map[string]any, len(found))
	lines := make([]string, len(found))
	for i, r := range found {
		var err error
		if related[i], err = asDict(r); err != nil {
			return nil, "", err
		}
		lines[i] = fmt.Sprintf("%s: %s", str(related[i]["id"]), redactPrivate(str(or(related[i]["text"], ""))))
		if _, has := related[i]["text"]; !has {
			lines[i] = fmt.Sprintf("%s: ", str(related[i]["id"]))
		}
	}
	existing := strings.Join(lines, "\n")
	if existing == "" {
		existing = "(none)"
	}
	return related, existing, nil
}

// tagClaimRepo tags every non-user claim with the job's repository when repo tags are on.
func tagClaimRepo(job map[string]any, claims []any) {
	if repo := repoKey(str(or(job["cwd"], ""))); repo != "" && repoTagsOn() {
		for _, c := range claims {
			if m, ok := c.(map[string]any); ok && m["kind"] != "user" {
				m["repo"] = repo
			}
		}
	}
}

// mergeCaptureItems keeps a merged item's earlier candidate receipt and names what a retryable rejection waits for.
func mergeCaptureItems(job map[string]any, items, claims []any) ([]any, string, error) {
	previous, hasPrev := job["capture_items"]
	if !hasPrev {
		blank := make([]any, len(claims))
		for i := range blank {
			blank[i] = map[string]any{}
		}
		previous = blank
	}
	prev, isList := previous.([]any)
	if !isList || len(prev) != len(claims) {
		return nil, "", runtimeErr("capture_receipt_invalid")
	}
	for _, p := range prev {
		if _, ok := p.(map[string]any); !ok {
			return nil, "", runtimeErr("capture_receipt_invalid")
		}
	}
	merged := make([]any, len(items))
	retry := ""
	for i, v := range items {
		item, old := v.(map[string]any), prev[i].(map[string]any)
		if item["status"] == "merged" && truthy(old["candidate_id"]) {
			item = old
		}
		merged[i] = item
		if why := retryableReasons[hashable(item["reason"])]; item["status"] == "rejected" && why != "" && retry != "capture_retryable" {
			retry = why
		}
	}
	return merged, retry, nil
}

// archiveTimestamp is session_archive.timestamp: epoch seconds (milliseconds scaled down) or an
// ISO time; ok false for anything else.
func archiveTimestamp(v any) (float64, bool) {
	switch x := v.(type) {
	case bool:
		return map[bool]float64{true: 1, false: 0}[x], true
	case json.Number, float64, int, int64:
		f, _ := num(x)
		for f > 1e11 {
			f /= 1000
		}
		return f, true
	case string:
		if x == "" {
			return 0, false
		}
		ts, _, ok := fromISO(x)
		return ts, ok
	}
	return 0, false
}

const archiveTTL = 7 * 86400

// drain processes the spool under drain.lock; a second drain returns at once.
// processJob is the drain's per-job step; tests replace it.
var processJob = process

func drain(allWorkOrigins bool) (err error) {
	if err := os.MkdirAll(capState, 0o700); err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(capState, "drain.lock"), false)
	if err != nil {
		if errors.Is(err, errBusy) {
			return nil // another drain is already running
		}
		return err
	}
	defer lock.Close()
	noteCapture()
	tally = &analysisRun{reasons: map[string]int{}}
	defer func() {
		run := tally
		tally = nil
		if saveErr := saveAnalysisRun(run, err); saveErr != nil { // a report, never a reason to fail the drain
			metric(kv("event", "analysis_run_failure"), kv("error", errorCode(saveErr)))
		}
	}()
	a, err := cleanupSpool(spoolDir(), "queued_at", -1)
	if err != nil {
		return err
	}
	b, err := cleanupSpool(failedDir(), "queued_at", -1)
	if err != nil {
		return err
	}
	if a+b > 0 {
		metric(kv("event", "capture_copies_expired"), kv("count", a+b))
	}
	paths, _ := filepath.Glob(filepath.Join(globEscape(spoolDir()), "*.json"))
	sortPaths(paths)
	park := func(path string) error {
		if err := os.MkdirAll(failedDir(), 0o700); err != nil {
			return err
		}
		return os.Rename(path, filepath.Join(failedDir(), filepath.Base(path)))
	}
	parkedEvents := parkedBatchEvents() // batch parents already in the failed spool
	away := 0
	for _, path := range paths {
		err := drainJob(path, park, parkedEvents)
		if err == errAway {
			if away++; away == maxAway {
				break // every further job would only wait as long for the same answer; the next drain goes on from here
			}
		} else if err != nil {
			return err
		}
	}
	if capOrigin == "hermes" && os.Getenv("ARKISM_PC_LOCAL") == "1" {
		if err := hermesArchive(archiveClient{}); err != nil {
			metric(kv("event", "hermes_archive_failure"), kv("error", errorCode(err)))
		}
	}
	sessionTraces()
	if err := hoDrain(allWorkOrigins); err != nil {
		return err
	}
	return pcDrain(allWorkOrigins)
}

// parkedBatchEvents is the event ids of the jobs already in the failed spool (none without the session processor).
func parkedBatchEvents() map[string]bool {
	parkedEvents := map[string]bool{}
	if failed, _ := filepath.Glob(filepath.Join(globEscape(failedDir()), "*.json")); sessionProcessorOn() {
		for _, f := range failed {
			if job, err := readJob(f); err == nil {
				if id, ok := job["event_id"].(string); ok {
					parkedEvents[id] = true
				}
			}
		}
	}
	return parkedEvents
}

// maxAway is how many failures on a server or a model that does not answer end one pass over jobs or sessions.
const maxAway = 2

// errAway reports a settled job whose server or model was away or gave no answer in time.
var errAway = errors.New("away")

// drainJob runs one spool file through processJob and settles its failure; nil or errAway moves on to the next file.
func drainJob(path string, park func(string) error, parkedEvents map[string]bool) error {
	if isSymlink(path) && strings.HasPrefix(filepath.Base(path), "hermes-") {
		return park(path) // move the link itself without opening the target
	}
	if isSymlink(path) || !exists(path) { // gone: parked earlier in this pass with its batch parent
		return nil
	}
	job, err := readJob(path)
	parent, _ := job["session_batch_parent"].(string) // a non-string parent never matches a parked event
	if err == nil && parent != "" && parkedEvents[parent] {
		// The parent holds this child's turns and was parked: follow it so the redrive keeps them together.
		if err := park(path); err != nil {
			return err
		}
		metric(kv("event", "session_processor_parked"), kv("session", head(str(job["session_id"]), 12)), kv("error", "session_batch_parent_parked"))
		return nil
	}
	if err != nil { // torn or vanished file: park it instead of blocking every later job
		if exists(path) {
			if err := park(path); err != nil {
				return err
			}
		}
		metric(kv("event", "writeback_failure"), kv("error", "unreadable_spool"))
		return nil
	}
	if err := hermesEnsureReceipt(path, job); err != nil {
		if errors.Is(err, runtimeErr("hermes_turn_conflict")) || errors.Is(err, runtimeErr("hermes_queue_alias")) {
			return park(path)
		}
		metric(kv("event", "writeback_failure"), kv("error", "hermes_receipt_unavailable"))
		return nil
	}
	save := func() error { return atomicWrite(path, dumps(job)) }
	err = func() error {
		retryAfter, has := job["archive_retry_after"]
		if !has {
			retryAfter = 0
		}
		after, isNum := num(retryAfter)
		if _, isBool := retryAfter.(bool); !isNum && !isBool {
			return runtimeErr("archive_retry_invalid")
		}
		if after > timeNow() {
			return errSkip
		}
		if tally != nil {
			tally.jobs++
		}
		if err := processJob(job, save); err != nil {
			return err
		}
		return os.Remove(path)
	}()
	if err == errSkip {
		return nil
	}
	if err == nil {
		if tally != nil {
			n, _ := num(or(job["session_candidates"], 0))
			tally.candidates += int(n)
		}
		count("done", "")
		return nil
	}
	if settleErr := settleJobFailure(job, path, err, park, save, parkedEvents); settleErr != nil {
		return settleErr
	}
	if noAnswer(err) {
		return errAway
	}
	return nil
}

// settleJobFailure pauses, drops, parks or retries a job whose step failed; nil moves on to the next file.
func settleJobFailure(job map[string]any, path string, err error, park func(string) error, save func() error, parkedEvents map[string]bool) error {
	code := errorCode(err)
	sid := head(str(job["session_id"]), 12)
	if capturePolicyPending(err) || privateCapturePolicy("capture_policy_wait", str(or(job["cwd"], "")), privateCheckpointRepository(job["session_prepared"], true)) != nil {
		// Pausing must preserve the last durable request and retry budget;
		// resuming retries it immediately without a synthetic failure/backoff.
		metric(kv("event", "capture_policy_pending"), kv("session", sid), kv("error", code))
		count("waiting", "capture_policy_pending")
		return nil
	}
	if sessionProcessorOn() && errors.Is(err, errSessionPending) && code == "session_archive_private_skipped" {
		// The user marked the transcript private, so it never reaches the archive: drop the batch, never retry.
		if err := dropBatch(job, path); err != nil {
			return err
		}
		metric(kv("event", "session_processor_dropped"), kv("session", sid), kv("error", code))
		count("dropped", code)
		return nil
	}
	if sessionProcessorOn() && errors.Is(err, errSessionPending) && (sessionModelDefect(code) || sessionInputDefect(code)) {
		// Re-running the same window repeats the model call and the same defect every minute: park the batch
		// (parent and merged children) instead of blocking every later turn of the session.
		if err := parkBatch(job, path, code, park, save); err != nil {
			return err
		}
		parkedEvents[str(job["event_id"])] = true
		metric(kv("event", "session_processor_parked"), kv("session", sid), kv("error", code))
		count("parked", code)
		return nil
	}
	return retryJob(job, path, err, code, sid, park, save)
}

// dropBatch removes a batch parent and its merged children from the spool.
func dropBatch(job map[string]any, path string) error {
	for _, name := range anyList(job["session_batch_children"]) {
		if child, err := sessionChildPath(name); err == nil {
			if err := os.Remove(child); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// parkBatch records the defect, then moves the batch's merged children and the parent to the failed spool.
func parkBatch(job map[string]any, path, code string, park func(string) error, save func() error) error {
	job["last_error"] = code
	if err := save(); err != nil {
		return err
	}
	for _, name := range anyList(job["session_batch_children"]) {
		if child, err := sessionChildPath(name); err == nil && exists(child) {
			if err := park(child); err != nil {
				return err
			}
		}
	}
	return park(path)
}

// retryJob schedules a job that is only waiting, else spends one of its attempts.
func retryJob(job map[string]any, path string, err error, code, sid string, park func(string) error, save func() error) error {
	// Only a real wait is free; any other pending code spends an attempt so it parks instead of re-calling the model forever.
	waiting := code == "429" || code == "session_batch_wait" || code == "session_model_budget_wait" || code == "session_batch_parent_pending"
	if sessionProcessorOn() && waiting {
		wait := 60.0
		if code == "429" {
			wait = 3600
		}
		job["archive_retry_after"] = timeNow() + wait
		job["last_error"] = code
		if err := save(); err != nil {
			return err
		}
		metric(kv("event", "session_processor_pending"), kv("session", sid), kv("error", code))
		count("waiting", code)
		return nil
	}
	if code == "archive_prompt_pending" {
		if queued, ok := archiveTimestamp(job["queued_at"]); ok && queued != 0 && queued+archiveTTL > timeNow() {
			job["archive_retry_after"] = timeNow() + 60
			job["last_error"] = code
			if err := save(); err != nil {
				return err
			}
			metric(kv("event", "archive_wait"), kv("session", sid))
			count("waiting", code)
			return nil
		}
		code = "archive_prompt_expired"
	}
	if captureOutage(err) {
		return waitOut(job, err, code, sid, save)
	}
	return spendAttempt(job, path, code, sid, park, save)
}

// outageErr marks a failure whose cause is that the server or the model is away, not the job.
type outageErr struct{ error }

func (e outageErr) Unwrap() error { return e.error }

// captureOutage reports an error that ends when the server, the model or its login is back: the drain
// waits it out, because sending the same job again is all there is to do.
func captureOutage(err error) bool {
	var api *APIError
	status := host.HTTPCode(err)
	if errors.As(err, &api) {
		status = api.Status
	}
	if errors.As(err, new(outageErr)) || awayStatus(status) {
		return true
	}
	if status != 0 {
		return false
	}
	// Not a time-out or an unexplained exit of the model: one conversation can cause those every time.
	switch code := errorCode(err); code {
	case "URLError", "TimeoutError", "capture_retryable", "extractor_missing", "extractor_no_key", "extractor_region", "unavailable",
		"review_api_unreachable", "review_api_not_configured", "review_api_bad_base_url", "review_api_bad_protocol", "review_api_http_404":
		return true
	default:
		status, _ = strconv.Atoi(strings.TrimPrefix(code, "review_api_http_"))
		return awayStatus(status)
	}
}

// noAnswer reports a failure that the next job or session would most likely meet as well, right now.
func noAnswer(err error) bool { return captureOutage(err) || errors.Is(err, errTimeoutExpired) }

// awayStatus is an HTTP status that says nothing about the request itself; a 401 is a login to renew.
func awayStatus(status int) bool {
	return status == 401 || status == 408 || status == 429 || status >= 500
}

// waitGap is the pause after the nth failure in a row: one minute, then doubled up to an hour.
func waitGap(n float64) float64 { return min(60*math.Pow(2, n-1), 3600) }

// waitOut keeps a job for a later drain without spending an attempt. spoolTTL still ends the wait. A server
// that takes no connection is asked again by the very next drain: that costs nothing, and the job leaves as
// soon as the server is back.
func waitOut(job map[string]any, err error, code, sid string, save func() error) error {
	waits, _ := num(or(job["outage_waits"], 0))
	job["outage_waits"] = int(waits) + 1
	job["archive_retry_after"] = timeNow() + waitGap(waits+1)
	if host.Unreachable(err) {
		delete(job, "archive_retry_after")
	}
	job["last_error"] = code
	if err := save(); err != nil {
		return err
	}
	metric(kv("event", "capture_outage_wait"), kv("session", sid), kv("error", code))
	count("waiting", code)
	return nil
}

// spendAttempt counts a failed attempt and parks the job once it has used them all. The attempts are spread
// over more than an hour: a hook starts a drain at every turn, and a failure nobody can name may still be an outage.
func spendAttempt(job map[string]any, path, code, sid string, park func(string) error, save func() error) error {
	attempts, _ := num(or(job["attempts"], 0))
	job["attempts"] = int(attempts) + 1
	job["last_error"] = code
	job["archive_retry_after"] = timeNow() + waitGap(2*attempts+1)
	metric(kv("event", "writeback_failure"), kv("session", sid), kv("error", code), kv("attempts", job["attempts"]))
	count("failed", code)
	if int(attempts)+1 >= capMaxAttempts {
		if err := park(path); err != nil {
			return err
		}
		if err := atomicWrite(filepath.Join(failedDir(), filepath.Base(path)), dumps(job)); err != nil {
			return err
		}
	} else if err := save(); err != nil {
		return err
	}
	return nil
}

var errSkip = errors.New("skip")

// sessionModelDefect reports a validation failure of an already-dispatched model output.
func sessionModelDefect(code string) bool {
	for _, p := range []string{"schema_", "evidence_", "coverage_", "candidate_", "user_provenance_",
		"tool_provenance_", "structured_output_", "checkpoint_", "memory_context_"} {
		if strings.HasPrefix(code, p) {
			return true
		}
	}
	return false
}

// sessionInputDefect reports an archive window or record that rereading the same transcript cannot change.
func sessionInputDefect(code string) bool {
	return code == "session_archive_window_incomplete" || code == "oversized_record_requires_artifact_reference" ||
		code == "oversized_tool_group_requires_reference" || code == "input_chunk_required"
}

// readJob loads one spool file, stamping a legacy job's queue time from its mtime.
func readJob(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	job, err := loadObjBytes(raw)
	if err != nil {
		return nil, err
	}
	if _, has := job["queued_at"]; !has {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		at, err := queuedAt(mtime(info), -1)
		if err != nil {
			return nil, err
		}
		job["queued_at"] = spoolISO(at)
		if err := atomicWrite(path, dumps(job)); err != nil {
			return nil, err
		}
	}
	if _, err := queuedAt(job["queued_at"], -1); err != nil {
		return nil, err
	}
	return job, nil
}
