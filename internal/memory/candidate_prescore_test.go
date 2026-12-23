package memory

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeClef answers like Cloudflare's Clef-flash: every choice question gets pick with probability p, the rest
// sharing what is left. bodies records each request.
func fakeClef(t *testing.T, pick func(question string, choices []string) string, p float64, bodies *[]string) (*JevJudge, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Model     string                    `json:"model"`
			Questions map[string]map[string]any `json:"questions"`
		}
		raw := new(strings.Builder)
		dec := json.NewDecoder(r.Body)
		var body json.RawMessage
		if err := dec.Decode(&body); err != nil || json.Unmarshal(body, &in) != nil {
			t.Error("bad request", err)
		}
		raw.Write(body)
		if bodies != nil {
			*bodies = append(*bodies, raw.String())
		}
		answers := map[string]any{}
		for name, q := range in.Questions {
			criteria, _ := q["criteria"].(map[string]any)
			var choices []string
			for k := range criteria {
				choices = append(choices, k)
			}
			chosen := pick(name, choices)
			probs := map[string]float64{}
			for _, c := range choices {
				probs[c] = (1 - p) / float64(len(choices)-1)
			}
			probs[chosen] = p
			answers[name] = map[string]any{"type": "choice", "choice": chosen, "confidence": p, "probabilities": probs}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"model": "clef-flash", "answers": answers, "usage": map[string]any{"input_tokens": 12}}})
	}))
	t.Cleanup(srv.Close)
	j := NewClefJudge("acct", "cf-token")
	j.Endpoint = srv.URL
	return j, &calls
}

func prescoreFixture(t *testing.T, external bool) (*fixture, string) {
	f := newFixture(t)
	f.auth.actors["tok-classifier"] = actor("arkism-memory-reviewer", roleClassifier, external, "classify")
	return f, "tok-classifier"
}

func answerFor(question string, choices []string) string {
	switch {
	case strings.HasSuffix(question, "_risk"):
		return "medium"
	case strings.HasSuffix(question, "_verdict"):
		return "keep"
	case strings.HasSuffix(question, "_relation"):
		return "newer_version"
	}
	return "r1"
}

func TestPrescoreCandidatesAnswersEachItemWithoutSendingIDs(t *testing.T) {
	f, cls := prescoreFixture(t, true)
	var bodies []string
	f.svc.ReviewPrescorer, _ = fakeClef(t, answerFor, 0.95, &bodies)
	in := CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{
		{ID: "cand-alpha-7", Kind: "user", Basis: "explicit_user", Text: "I prefer tea over coffee"},
		{ID: "cand-beta-9", Kind: "decision", Basis: "inferred", Text: "Deploys now go through the staging gate",
			Related: []PrescoreRelated{{ID: "mem-old-1", Text: "Deploys go straight to production"}, {ID: "mem-old-2", Text: "Staging gate added in May", Conflict: true}}},
	}}
	out, err := f.svc.PrescoreCandidates(testCtx, cls, in)
	if err != nil || !out.Available || out.Engine != "clef-flash" || len(out.Items) != 2 {
		t.Fatal(out, err)
	}
	a, b := out.Items[0], out.Items[1]
	if a.ID != "cand-alpha-7" || a.Skipped != "" || a.Risk.Choice != "medium" || a.Risk.Probability != 0.95 || a.Verdict.Choice != "keep" || a.Relation != nil || a.DupHint != nil {
		t.Fatalf("%+v", a)
	}
	if b.Relation == nil || b.Relation.Choice != "newer_version" || b.DupHint == nil || b.DupHint.Choice != "mem-old-2" {
		t.Fatalf("%+v", b)
	}
	if len(bodies) != 1 {
		t.Fatal("one engine call for two items", len(bodies))
	}
	if !strings.Contains(bodies[0], "kind lesson is written as a rule on purpose") {
		t.Fatal("the engine is not told that a lesson is a rule")
	}
	for _, id := range []string{"cand-alpha-7", "cand-beta-9", "mem-old-1", "mem-old-2"} {
		if strings.Contains(bodies[0], id) {
			t.Fatal("an id reached the engine", id)
		}
	}
}

func TestPrescoreCandidatesWithoutEngineIsUnavailable(t *testing.T) {
	f, cls := prescoreFixture(t, true)
	out, err := f.svc.PrescoreCandidates(testCtx, cls, CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1", Text: "x"}}})
	if err != nil || out.Available || len(out.Items) != 0 {
		t.Fatal(out, err)
	}
}

func TestPrescoreCandidatesRefusesWithoutGrantAndBadInput(t *testing.T) {
	f, _ := prescoreFixture(t, true)
	f.svc.ReviewPrescorer, _ = fakeClef(t, answerFor, 0.95, nil)
	one := CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1", Text: "x"}}}
	if _, err := f.svc.PrescoreCandidates(testCtx, f.work, one); !errors.Is(err, ErrDenied) {
		t.Fatal("no classify grant", err)
	}
	many := CandidatePrescoreInput{Scope: scopeA}
	for range prescoreItemsMax + 1 {
		many.Items = append(many.Items, CandidatePrescoreItem{ID: "c", Text: "x"})
	}
	for _, bad := range []CandidatePrescoreInput{many, {Scope: scopeA}, {Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1"}}}} {
		if _, err := f.svc.PrescoreCandidates(testCtx, "tok-classifier", bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("bad input", err)
		}
	}
}

func TestPrescoreCandidatesNeverSendsWhatMayNotLeave(t *testing.T) {
	f, cls := prescoreFixture(t, false) // no external transfer for this principal
	var calls *atomic.Int32
	f.svc.ReviewPrescorer, calls = fakeClef(t, answerFor, 0.95, nil)
	out, err := f.svc.PrescoreCandidates(testCtx, cls, CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1", Text: "I like tea"}}})
	if err != nil || !out.Available || out.Items[0].Skipped != "transfer_denied" || out.Items[0].Risk != nil || calls.Load() != 0 {
		t.Fatal(out, err, calls.Load())
	}
	f2, cls2 := prescoreFixture(t, true)
	f2.svc.ReviewPrescorer, calls = fakeClef(t, answerFor, 0.95, nil)
	secret := "my api key is sk-ant-api03-" + strings.Repeat("A", 90)
	out, err = f2.svc.PrescoreCandidates(testCtx, cls2, CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1", Text: secret}, {ID: "c2", Text: "I like tea"}}})
	if err != nil || out.Items[0].Skipped != "transfer_denied" || out.Items[1].Skipped != "" || calls.Load() != 1 {
		t.Fatal(out, err)
	}
}

func TestPrescoreCandidatesDropsMalformedAnswers(t *testing.T) {
	f, cls := prescoreFixture(t, true)
	// A choice outside the criteria makes the distribution invalid for that question.
	f.svc.ReviewPrescorer, _ = fakeClef(t, func(q string, c []string) string {
		if strings.HasSuffix(q, "_verdict") {
			return "rewrite"
		}
		return answerFor(q, c)
	}, 0.9, nil)
	out, err := f.svc.PrescoreCandidates(testCtx, cls, CandidatePrescoreInput{Scope: scopeA, Items: []CandidatePrescoreItem{{ID: "c1", Text: "I like tea"}}})
	if err != nil || out.Items[0].Skipped != "engine_failed" || out.Items[0].Risk != nil {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestPrescoreCandidatesSplitsCallsAndFilesThem(t *testing.T) {
	f, cls := prescoreFixture(t, true)
	var calls *atomic.Int32
	f.svc.ReviewPrescorer, calls = fakeClef(t, answerFor, 0.99, nil)
	in := CandidatePrescoreInput{Scope: scopeA}
	for i := range prescorePerCall + 1 {
		in.Items = append(in.Items, CandidatePrescoreItem{ID: "c" + string(rune('a'+i)), Text: "I like tea"})
	}
	out, err := f.svc.PrescoreCandidates(testCtx, cls, in)
	if err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	for _, it := range out.Items {
		if it.Skipped != "" || it.Risk == nil {
			t.Fatalf("%+v", it)
		}
	}
	filed := 0
	f.repo.mu.Lock()
	defer f.repo.mu.Unlock()
	for _, r := range f.repo.store[colProviderUsage] {
		if r.Cost != nil && r.Cost.Operation == prescoreOperation && r.Cost.Provider == "cloudflare" && r.Cost.Model == "clef-flash" {
			filed++
		}
	}
	if filed != 2 {
		t.Fatal("each engine call is filed", filed)
	}
}

// contractReviewPrescore exercises the prescore route over HTTP for the published response contract.
func contractReviewPrescore(c *contractHTTP) {
	a := c.f.auth.actors[c.f.human]
	a.verbs["classify"] = true
	c.f.auth.actors[c.f.human] = a
	c.f.svc.ReviewPrescorer, _ = fakeClef(c.t, answerFor, 0.95, nil)
	c.call("POST /v1/memory_candidates/prescore", "", CandidatePrescoreInput{Scope: c.scope, Items: []CandidatePrescoreItem{
		{ID: "contract-cand", Kind: "user", Basis: "explicit_user", Text: "Fixture prefers tea"},
		{ID: "contract-cand-2", Kind: "decision", Basis: "inferred", Text: "Fixture deploys through staging",
			Related: []PrescoreRelated{{ID: "contract-mem-1", Text: "Fixture deploys directly"}, {ID: "contract-mem-2", Text: "Fixture staging gate"}}},
	}}, nil)
}
