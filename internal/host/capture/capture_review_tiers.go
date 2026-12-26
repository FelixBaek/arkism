package capture

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/langnote"
)

// The AI review runs in cost tiers (ARKISM_REVIEW_TIERS, default rules,llm: the review as it always ran):
//  1. rules: reviewRule's deterministic calls; an item they decide never reaches a model.
//  2. clef (opt-in, rules,clef,llm): the server's decision engine answers fixed-choice questions
//     (POST /v1/memory_candidates/prescore). A call is taken only when every answer is at least
//     ARKISM_REVIEW_CLEF_MIN probable, the verdict needs no rewording or merge (keep or discard), and it is not
//     "low" for an item the user did not state. Its reasons are a fixed template, since the engine writes no text.
//  3. llm: everything else, a batch of reviewBatch per call, on the review model (review_provider.go).
// A server without the engine skips tier 2 with one metric line. Each run counts its items per tier.

// reviewClefMinDefault is the probability every Clef answer needs before its call is taken. No calibration run was
// possible without Cloudflare credentials, so it is conservative: a wrong confident call only reorders the review
// list (a person still decides every item), but most calls should stay with the model until measured.
const reviewClefMinDefault = 0.9

var reviewTierNames = []string{"rules", "clef", "llm"}

// reviewTierSet is ARKISM_REVIEW_TIERS read: rules always run.
type reviewTierSet struct {
	clef, llm bool
	raw       string
	floor     float64 // ARKISM_REVIEW_CLEF_MIN
}

// reviewTierConfig reads ARKISM_REVIEW_TIERS and ARKISM_REVIEW_CLEF_MIN; an unknown tier name keeps the default.
func reviewTierConfig() reviewTierSet {
	raw := cmp.Or(strings.ToLower(strings.ReplaceAll(os.Getenv("ARKISM_REVIEW_TIERS"), " ", "")), "rules,llm")
	set := reviewTierSet{raw: raw, floor: reviewClefMin()}
	for _, part := range strings.Split(raw, ",") {
		if !slices.Contains(reviewTierNames, part) {
			metric(kv("event", "ai_review_tiers_invalid"), kv("tiers", head(raw, 80)))
			return reviewTierSet{llm: true, raw: "rules,llm", floor: set.floor}
		}
		set.clef = set.clef || part == "clef"
		set.llm = set.llm || part == "llm"
	}
	return set
}

// reviewClefMin is ARKISM_REVIEW_CLEF_MIN between 0.5 and 1, else the default.
func reviewClefMin() float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(host.Env("ARKISM_REVIEW_CLEF_MIN", "")), 64)
	if err != nil || v < 0.5 || v > 1 {
		return reviewClefMinDefault
	}
	return v
}

// reviewTally is one run's items per tier: Waiting were left for a person because the model tier is off.
type reviewTally struct {
	Rules, Clef, LLM, Waiting      int
	ClefCalls, LLMCalls, LLMFailed int
	ClefSkipped                    string // why tier 2 did not run, "" when it ran or is off
}

// reviewRun is one review run past the rules.
type reviewRun struct {
	tiers  reviewTierSet
	dryRun bool
	stdout io.Writer
	tally  reviewTally
	// listed are the candidates the server still holds, by triesKey (countTries).
	listed map[string]bool
	queue  []reviewInput // waiting for the model, so Clef's leftovers fill whole batches
}

// review sends the candidates the rules left through the engine and the model, a batch of reviewBatch at a time.
// Without the engine every batch goes to the model as it is, as the review always ran.
func (r *reviewRun) review(todo []map[string]any) error {
	for i := 0; i < len(todo); i += reviewBatch {
		inputs, err := r.reviewChunkInputs(todo[i:min(i+reviewBatch, len(todo))])
		if err != nil {
			return err
		}
		if r.tiers.clef {
			if inputs, err = r.reviewClef(inputs); err != nil {
				return err
			}
		}
		r.queue = append(r.queue, inputs...)
		last := i+reviewBatch >= len(todo)
		for len(r.queue) > 0 && (len(r.queue) >= reviewBatch || !r.tiers.clef || last) {
			n := min(reviewBatch, len(r.queue))
			batch := r.queue[:n]
			r.queue = r.queue[n:]
			if err := r.reviewLLM(batch); err != nil {
				return err
			}
		}
	}
	return nil
}

// reviewPrescore asks the server's decision engine (a test seam).
var reviewPrescore = func(payload map[string]any) (map[string]any, error) {
	return revPost("/v1/memory_candidates/prescore", payload, 30*time.Second)
}

// reviewClef classifies the items the engine is sure about and returns the rest for the model.
func (r *reviewRun) reviewClef(items []reviewInput) ([]reviewInput, error) {
	var asked, rest []reviewInput
	for _, in := range items {
		if in.old == nil { // a conflict always goes to the model
			asked = append(asked, in)
		} else {
			rest = append(rest, in)
		}
	}
	if r.tally.ClefSkipped != "" || len(asked) == 0 {
		return items, nil
	}
	payload := prescorePayload(asked)
	if privatePayload(payload) {
		return items, nil
	}
	res, err := reviewPrescore(payload)
	if reason := clefUnavailable(res, err); reason != "" {
		r.tally.ClefSkipped = reason
		metric(kv("event", "ai_review_clef_skipped"), kv("reason", reason)) // the one line; the model reviews as before
		return items, nil
	}
	r.tally.ClefCalls++
	answers := map[string]map[string]any{}
	for _, a := range dicts(listOf(res["items"])) {
		answers[str(a["id"])] = a
	}
	var accepted []map[string]any
	for _, in := range asked {
		if req, ok := clefAccept(in, answers[str(in.c["id"])], r.tiers.floor); ok {
			accepted = append(accepted, req)
		} else {
			rest = append(rest, in)
		}
	}
	r.tally.Clef += len(accepted)
	return rest, classifyBatch(accepted, "clef", r.dryRun, r.stdout)
}

// clefUnavailable is why the engine cannot answer this run ("" when it can): an older server (404), a server
// without the engine, or any failure. The model reviews instead.
func clefUnavailable(res map[string]any, err error) string {
	switch {
	case err != nil && host.HTTPCode(err) != 0:
		return fmt.Sprintf("http_%d", host.HTTPCode(err))
	case err != nil:
		return head(errorCode(err), 60)
	case res["available"] != true:
		return "not_configured"
	}
	return ""
}

// prescorePayload is the items as the model would see them: redacted text cut to the prompt's lengths.
func prescorePayload(items []reviewInput) map[string]any {
	list := make([]any, 0, len(items))
	for _, in := range items {
		related := []any{}
		for i, m := range in.related {
			if i == 3 {
				break
			}
			related = append(related, map[string]any{"id": str(m["id"]), "text": head(redactPrivateValue(str(or(m["text"], ""))), 300)})
		}
		tags, _ := in.c["tags"].([]any)
		list = append(list, map[string]any{"id": str(in.c["id"]), "kind": redactPrivateValue(str(in.c["kind"])), "basis": redactPrivateValue(basisTag(in.c)),
			"instruction_like": containsAny(tags, "review:instruction_like"), "text": head(redactPrivateValue(str(or(in.c["text"], ""))), 1500), "related": related})
	}
	return map[string]any{"scope": plainJSON(capScope()), "items": list}
}

// clefPick is one answer's choice and probability (0 when absent or malformed).
func clefPick(v any) (string, float64) {
	m, _ := v.(map[string]any)
	choice, _ := m["choice"].(string)
	p, _ := toFloat(m["probability"])
	return choice, p
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case interface{ Float64() (float64, error) }:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// clefAccept is the risk call for an item the engine is sure about, and whether it is taken: every answer at least
// floor, keep or discard (a fix or merge needs the model's wording), never low for what the user did not state, and a
// relation only with the related memory it names (a duplicate is a merge).
func clefAccept(in reviewInput, a map[string]any, floor float64) (map[string]any, bool) {
	if skipped, _ := a["skipped"].(string); a == nil || skipped != "" {
		return nil, false
	}
	risk, pr := clefPick(a["risk"])
	verdict, pv := clefPick(a["verdict"])
	if pr < floor || pv < floor || verdict != "keep" && verdict != "discard" || !slices.Contains([]string{"high", "medium", "low"}, risk) {
		return nil, false
	}
	basis := basisTag(in.c)
	if risk == "low" && basis != "explicit_user" { // the engine's low is never taken for an inference
		return nil, false
	}
	relation, dup, ok := clefRelation(in, a, floor)
	if !ok || relation == "contradiction" && risk != "high" {
		return nil, false
	}
	text := str(in.c["text"])
	d := map[string]any{"id": in.c["id"], "risk": risk, "risk_reasons": []any{clefReason(text, "risk", risk, pr)}, "dup_hint": dup,
		"relation": relation, "verdict": verdict, "verdict_text": "", "verdict_reason": clefReason(text, "verdict", verdict, pv)}
	k := riskFields(d, basis, "", text)
	r, _ := k.Get("risk")
	reasons, _ := k.Get("risk_reasons")
	list, _ := reasons.([]any)
	return withJudgement(classifyRequest(in.c, r.(string), list, dup), d), true
}

// clefRelation is the relation and memory the engine named: none without related memories or when it says none.
func clefRelation(in reviewInput, a map[string]any, floor float64) (relation, dup string, ok bool) {
	if len(in.related) == 0 {
		return "", "", true
	}
	rel, p := clefPick(a["relation"])
	if p < floor {
		return "", "", false
	}
	switch rel {
	case "none":
		return "", "", true
	case "contradiction", "newer_version":
		id, pd := clefPick(a["dup_hint"])
		for i, m := range in.related {
			if i < 3 && pd >= floor && id != "" && str(m["id"]) == id {
				return rel, id, true
			}
		}
	}
	return "", "", false
}

var clefWords = map[string]map[string]string{
	"ko": {"risk": "빠른 분류(clef): 위험 %s, 확신 %.2f", "verdict": "빠른 분류(clef): %s, 확신 %.2f",
		"high": "높음", "medium": "보통", "low": "낮음", "keep": "그대로 보관", "discard": "버림"},
	"en": {"risk": "quick check (clef): %s risk, confidence %.2f", "verdict": "quick check (clef): %s, confidence %.2f",
		"high": "high", "medium": "medium", "low": "low", "keep": "keep as is", "discard": "discard"},
}

// clefReason is the fixed reason a Clef call carries, in the memory language (Korean or English).
func clefReason(text, field, choice string, p float64) string {
	lang := "en"
	if langnote.Pick(memoryLanguage(), "", text) == "ko" {
		lang = "ko"
	}
	w := clefWords[lang]
	return fmt.Sprintf(w[field], w[choice], p)
}

// report counts the run's items per tier and the model calls the engine saved, as a metric line, and on stdout when
// the engine tier is on (the default run prints what it always printed).
func (r *reviewRun) report() {
	t := r.tally
	if t.Rules+t.Clef+t.LLM+t.Waiting == 0 && t.ClefSkipped == "" {
		return
	}
	eligible := t.Clef + t.LLM + t.Waiting
	saved := ceilDiv(eligible, reviewBatch) - ceilDiv(eligible-t.Clef, reviewBatch)
	row := host.Obj{{Key: "event", Value: "ai_review_tiers"}, {Key: "tiers", Value: r.tiers.raw}, {Key: "rules", Value: t.Rules}, {Key: "clef", Value: t.Clef},
		{Key: "llm", Value: t.LLM}, {Key: "waiting", Value: t.Waiting}, {Key: "clef_calls", Value: t.ClefCalls}, {Key: "llm_calls", Value: t.LLMCalls},
		{Key: "llm_failed", Value: t.LLMFailed}, {Key: "llm_calls_saved", Value: saved}, {Key: "clef_skipped", Value: t.ClefSkipped}}
	metric(row...)
	if r.tiers.clef && r.stdout != nil {
		fmt.Fprintln(r.stdout, host.MustDumps(row, host.DumpOpts{NoASCII: true}))
	}
}

func ceilDiv(n, d int) int {
	if n <= 0 {
		return 0
	}
	return (n + d - 1) / d
}
