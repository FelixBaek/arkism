package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// tierCandidates are five waiting candidates past the rules plus one the rules decide (a phone number).
const tierCandidates = `[
 {"id": "rule", "revision": 1, "kind": "user", "text": "내 전화번호는 010-1234-5678 이다", "tags": ["basis:explicit_user"]},
 {"id": "a", "revision": 1, "kind": "user", "text": "I prefer tea over coffee", "tags": ["basis:explicit_user"]},
 {"id": "b", "revision": 1, "kind": "decision", "text": "The user seems to like short answers", "tags": ["basis:inferred"]},
 {"id": "c", "revision": 1, "kind": "user", "text": "I usually work late", "tags": ["basis:explicit_user"]},
 {"id": "d", "revision": 1, "kind": "user", "text": "I write in in English mostly", "tags": ["basis:explicit_user"]},
 {"id": "e", "revision": 1, "kind": "decision", "text": "Deploys go through staging first", "tags": ["basis:explicit_user"]}]`

func pick(choice string, p float64) map[string]any {
	return map[string]any{"choice": choice, "probability": p}
}

// tierAnswers is the engine's answer per candidate: a (stated low, sure) and e (newer version of q, sure) are
// taken; b (inferred low), c (unsure) and d (needs rewording) go to the model.
var tierAnswers = map[string]map[string]any{
	"a": {"risk": pick("low", 0.97), "verdict": pick("keep", 0.95), "relation": pick("none", 0.96)},
	"b": {"risk": pick("low", 0.99), "verdict": pick("keep", 0.99), "relation": pick("none", 0.99)},
	"c": {"risk": pick("medium", 0.6), "verdict": pick("keep", 0.99), "relation": pick("none", 0.99)},
	"d": {"risk": pick("medium", 0.99), "verdict": pick("fix", 0.99), "relation": pick("none", 0.99)},
	"e": {"risk": pick("medium", 0.93), "verdict": pick("keep", 0.91), "relation": pick("newer_version", 0.95), "dup_hint": pick("q", 0.95)},
}

type tierFixture struct {
	classified *[]any
	prompts    []string
	prescored  []map[string]any
	metrics    []host.Obj
	out        bytes.Buffer
}

func newTierFixture(t *testing.T, candidates string, prescore func(map[string]any) (map[string]any, error)) *tierFixture {
	t.Helper()
	capFake(t)
	f := &tierFixture{classified: reviewServer(t, candidates, `[]`)}
	metric = func(fields ...host.KV) { f.metrics = append(f.metrics, host.Obj(fields)) }
	keep := reviewPrescore
	t.Cleanup(func() { reviewPrescore = keep })
	reviewPrescore = func(payload map[string]any) (map[string]any, error) {
		f.prescored = append(f.prescored, payload)
		return prescore(payload)
	}
	llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) {
		f.prompts = append(f.prompts, user)
		var out []any
		for _, line := range strings.Split(user, "\n") {
			if id, ok := strings.CutPrefix(line, "ITEM "); ok {
				out = append(out, map[string]any{"id": strings.Fields(id)[0], "risk": "medium", "risk_reasons": []any{"model"}, "dup_hint": ""})
			}
		}
		return out, nil
	}
	return f
}

// answering is an engine that answers from tierAnswers.
func answering(payload map[string]any) (map[string]any, error) {
	var items []any
	for _, it := range payload["items"].([]any) {
		id := it.(map[string]any)["id"].(string)
		a := map[string]any{"id": id}
		for k, v := range tierAnswers[id] {
			a[k] = v
		}
		items = append(items, a)
	}
	return map[string]any{"available": true, "engine": "clef-flash", "items": items}, nil
}

func (f *tierFixture) byPath() map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, c := range *f.classified {
		m := c.(map[string]any)
		out[m["path"].(string)] = m
	}
	return out
}

func (f *tierFixture) metricNamed(event string) []host.Obj {
	var out []host.Obj
	for _, row := range f.metrics {
		if v, _ := row.Get("event"); v == event {
			out = append(out, row)
		}
	}
	return out
}

// modelSaw checks which candidates the one model call saw.
func (f *tierFixture) modelSaw(t *testing.T, in, out []string) {
	t.Helper()
	for _, id := range in {
		if !strings.Contains(f.prompts[0], "ITEM "+id+" ") {
			t.Fatal("missing from the model", id, f.prompts[0])
		}
	}
	for _, id := range out {
		if strings.Contains(f.prompts[0], "ITEM "+id+" ") {
			t.Fatal("reached the model", id)
		}
	}
}

// tallied checks the run's one ai_review_tiers metric line.
func (f *tierFixture) tallied(t *testing.T, want map[string]any) {
	t.Helper()
	tiers := f.metricNamed("ai_review_tiers")
	if len(tiers) != 1 {
		t.Fatal(f.metrics)
	}
	for k, v := range want {
		if x, _ := tiers[0].Get(k); x != v {
			t.Fatal(k, x, tiers[0])
		}
	}
}

func TestReviewTiersRouteRulesThenSureClefThenTheModel(t *testing.T) {
	f := newTierFixture(t, tierCandidates, answering)
	t.Setenv("ARKISM_REVIEW_TIERS", "rules,clef,llm")
	if err := aiReview(false, &f.out); err != nil {
		t.Fatal(err)
	}
	// rule never reaches the engine or the model; b, c, d reach the model in one call.
	if len(f.prescored) != 1 || strings.Contains(host.MustDumps(f.prescored[0], host.DumpOpts{}), "010-1234") {
		t.Fatal(f.prescored)
	}
	if len(f.prompts) != 1 {
		t.Fatal(f.prompts)
	}
	f.modelSaw(t, []string{"b", "c", "d"}, []string{"rule", "a", "e"})
	got := f.byPath()
	if len(got) != 6 {
		t.Fatal(got)
	}
	a, e := got["/v1/memory_candidates/a/classify"], got["/v1/memory_candidates/e/classify"]
	if a["risk"] != "low" || !strings.Contains(host.MustDumps(a["reasons"], host.DumpOpts{}), "clef") {
		t.Fatal(a)
	}
	if e["risk"] != "medium" || e["dup"] != "q" || !strings.Contains(host.MustDumps(e["reasons"], host.DumpOpts{}), "clef") {
		t.Fatal(e)
	}
	if got["/v1/memory_candidates/b/classify"]["reasons"] == nil || strings.Contains(host.MustDumps(got["/v1/memory_candidates/b/classify"]["reasons"], host.DumpOpts{}), "clef") {
		t.Fatal("b is the model's call", got["/v1/memory_candidates/b/classify"])
	}
	f.tallied(t, map[string]any{"rules": 1, "clef": 2, "llm": 3, "waiting": 0, "llm_calls": 1, "clef_calls": 1, "clef_skipped": ""})
	if !strings.Contains(f.out.String(), `"event": "ai_review_tiers"`) && !strings.Contains(f.out.String(), `"event":"ai_review_tiers"`) {
		t.Fatal("the run prints its tiers", f.out.String())
	}
}

func TestReviewTiersDefaultLeavesTheReviewAsItWas(t *testing.T) {
	f := newTierFixture(t, tierCandidates, func(map[string]any) (map[string]any, error) {
		t.Fatal("the engine is opt-in")
		return nil, nil
	})
	if err := aiReview(false, &f.out); err != nil {
		t.Fatal(err)
	}
	if len(f.prompts) != 1 || len(f.byPath()) != 6 || f.out.Len() != 0 {
		t.Fatal(f.prompts, f.byPath(), f.out.String())
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if !strings.Contains(f.prompts[0], "ITEM "+id+" ") {
			t.Fatal("missing from the model", id)
		}
	}
	if tiers := f.metricNamed("ai_review_tiers"); len(tiers) != 1 {
		t.Fatal(f.metrics)
	} else if c, _ := tiers[0].Get("clef"); c != 0 {
		t.Fatal(tiers[0])
	}
	// A typo keeps the default rather than leaving items unreviewed.
	t.Setenv("ARKISM_REVIEW_TIERS", "rules,lm")
	if set := reviewTierConfig(); set.clef || !set.llm {
		t.Fatal(set)
	}
}

func TestReviewTiersGoStraightToTheModelWithoutTheEngine(t *testing.T) {
	var many []string
	for i := range 25 {
		many = append(many, fmt.Sprintf(`{"id": "n%d", "revision": 1, "kind": "user", "text": "I like item %d", "tags": ["basis:explicit_user"]}`, i, i))
	}
	for name, engine := range map[string]func(map[string]any) (map[string]any, error){
		"older server": func(map[string]any) (map[string]any, error) { return nil, &host.HTTPError{Code: 404} },
		"no engine": func(map[string]any) (map[string]any, error) {
			return map[string]any{"available": false, "items": []any{}}, nil
		},
		"unreachable": func(map[string]any) (map[string]any, error) { return nil, errors.New("connection refused") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTierFixture(t, "["+strings.Join(many, ",")+"]", engine)
			t.Setenv("ARKISM_REVIEW_TIERS", "rules,clef,llm")
			if err := aiReview(false, nil); err != nil {
				t.Fatal(err)
			}
			if len(f.prescored) != 1 || len(f.prompts) != 2 || len(f.byPath()) != 25 {
				t.Fatal(len(f.prescored), len(f.prompts), len(f.byPath()))
			}
			if skipped := f.metricNamed("ai_review_clef_skipped"); len(skipped) != 1 {
				t.Fatal("one line per run", f.metrics)
			}
		})
	}
}

func TestClefAcceptNeverTakesLowForWhatTheUserDidNotSay(t *testing.T) {
	related := []map[string]any{{"id": "q", "text": "old"}}
	stated := map[string]any{"id": "x", "revision": 1, "text": "I like tea", "tags": []any{"basis:explicit_user"}}
	inferred := map[string]any{"id": "x", "revision": 1, "text": "likes tea", "tags": []any{"basis:inferred"}}
	untagged := map[string]any{"id": "x", "revision": 1, "text": "likes tea"}
	cases := []struct {
		name string
		c    map[string]any
		rel  []map[string]any
		a    map[string]any
		want bool
	}{
		{"stated low", stated, nil, map[string]any{"risk": pick("low", 1), "verdict": pick("keep", 1)}, true},
		{"inferred low", inferred, nil, map[string]any{"risk": pick("low", 1), "verdict": pick("keep", 1)}, false},
		{"untagged low", untagged, nil, map[string]any{"risk": pick("low", 1), "verdict": pick("keep", 1)}, false},
		{"inferred high", inferred, nil, map[string]any{"risk": pick("high", 0.95), "verdict": pick("discard", 0.95)}, true},
		{"below threshold", stated, nil, map[string]any{"risk": pick("medium", 0.89), "verdict": pick("keep", 1)}, false},
		{"merge", stated, related, map[string]any{"risk": pick("medium", 1), "verdict": pick("merge", 1), "relation": pick("duplicate", 1), "dup_hint": pick("q", 1)}, false},
		{"duplicate keep", stated, related, map[string]any{"risk": pick("medium", 1), "verdict": pick("keep", 1), "relation": pick("duplicate", 1), "dup_hint": pick("q", 1)}, false},
		{"contradiction not high", stated, related, map[string]any{"risk": pick("medium", 1), "verdict": pick("keep", 1), "relation": pick("contradiction", 1), "dup_hint": pick("q", 1)}, false},
		{"contradiction high", stated, related, map[string]any{"risk": pick("high", 1), "verdict": pick("keep", 1), "relation": pick("contradiction", 1), "dup_hint": pick("q", 1)}, true},
		{"unknown memory", stated, related, map[string]any{"risk": pick("high", 1), "verdict": pick("keep", 1), "relation": pick("newer_version", 1), "dup_hint": pick("zz", 1)}, false},
		{"relation missing", stated, related, map[string]any{"risk": pick("medium", 1), "verdict": pick("keep", 1)}, false},
		{"skipped", stated, nil, map[string]any{"skipped": "transfer_denied", "risk": pick("medium", 1), "verdict": pick("keep", 1)}, false},
		{"bogus risk", stated, nil, map[string]any{"risk": pick("none", 1), "verdict": pick("keep", 1)}, false},
	}
	for _, tc := range cases {
		req, ok := clefAccept(reviewInput{c: tc.c, related: tc.rel}, tc.a, reviewClefMinDefault)
		if ok != tc.want {
			t.Fatal(tc.name, req)
		}
		if ok && field(req["body"], "risk") == "low" && basisTag(tc.c) != "explicit_user" {
			t.Fatal(tc.name, "low taken for an inference")
		}
	}
	// a conflict always goes to the model, even when the engine is sure
	run := &reviewRun{tiers: reviewTierSet{clef: true, llm: true, floor: 0.9}}
	keep := reviewPrescore
	t.Cleanup(func() { reviewPrescore = keep })
	reviewPrescore = func(map[string]any) (map[string]any, error) { t.Fatal("a conflict was asked"); return nil, nil }
	rest, err := run.reviewClef([]reviewInput{{c: stated, old: map[string]any{"id": "o1"}}})
	if err != nil || len(rest) != 1 {
		t.Fatal(rest, err)
	}
}

func TestReviewClefMinComesFromTheEnvironment(t *testing.T) {
	for raw, want := range map[string]float64{"": 0.9, "0.95": 0.95, "0.4": 0.9, "2": 0.9, "x": 0.9, "1": 1} {
		t.Setenv("ARKISM_REVIEW_CLEF_MIN", raw)
		if got := reviewClefMin(); got != want {
			t.Fatal(raw, got)
		}
	}
}

// llmReal is the model call as shipped, before any test replaces it.
var llmReal = llm

const testReviewKey = "sk-test-review-KEY-0123456789abcdef"

// fakeChat serves chat completions: answer is the message content, or status when not 200.
func fakeChat(t *testing.T, status int, answer string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+testReviewKey {
			t.Errorf("path %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		if status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error": {"message": "bad key ` + testReviewKey + `"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": answer}}}})
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func apiReviewEnv(t *testing.T, base string) {
	t.Setenv("ARKISM_REVIEW_PROVIDER", "openai-compatible")
	t.Setenv("ARKISM_REVIEW_BASE_URL", base+"/v1")
	t.Setenv("ARKISM_REVIEW_API_KEY", testReviewKey)
	t.Setenv("ARKISM_REVIEW_MODEL", "qwen3.8-flash")
	t.Setenv("ARKISM_REVIEW_FALLBACK_MODEL", "haiku")
}

// runAPIReview reviews tierCandidates with the endpoint as the model; the CLI fallback is faked and recorded.
func runAPIReview(t *testing.T) (*tierFixture, *[]string, error) {
	f := newTierFixture(t, tierCandidates, answering)
	var fallback []string
	cli := llm
	call := func(system, user, model string, timeout time.Duration, schema, key string) (any, error) {
		if strings.HasPrefix(model, reviewAPIPrefix) {
			return llmReal(system, user, model, timeout, schema, key)
		}
		fallback = append(fallback, model)
		return cli(system, user, model, timeout, schema, key)
	}
	llm = call
	err := aiReview(false, &f.out)
	return f, &fallback, err
}

func TestReviewProviderOpenAICompatibleAnswers(t *testing.T) {
	answer := `{"decisions": [{"id": "a", "risk": "low", "risk_reasons": ["user's words"], "dup_hint": "", "relation": "", "verdict": "keep", "verdict_text": "", "verdict_reason": "fine", "semantic": []},
	{"id": "b", "risk": "high", "risk_reasons": ["guess"], "dup_hint": "", "relation": "", "verdict": "discard", "verdict_text": "", "verdict_reason": "guess", "semantic": []}]}`
	srv, sent := fakeChat(t, 200, "```json\n"+answer+"\n```")
	apiReviewEnv(t, srv.URL)
	f, fallback, err := runAPIReview(t)
	if err != nil || len(*fallback) != 0 || len(*sent) != 1 {
		t.Fatal(err, *fallback, len(*sent))
	}
	body := (*sent)[0]
	if body["model"] != "qwen3.8-flash" || host.MustDumps(body["response_format"], host.DumpOpts{}) != `{"type": "json_object"}` {
		t.Fatal(body)
	}
	if sys := host.MustDumps(body["messages"], host.DumpOpts{}); !strings.Contains(sys, "verdict_reason") || !strings.Contains(sys, "ITEM a ") {
		t.Fatal("the schema and the items travel in the prompt", sys)
	}
	got := f.byPath()
	if got["/v1/memory_candidates/a/classify"]["risk"] != "low" || got["/v1/memory_candidates/b/classify"]["risk"] != "high" {
		t.Fatal(got)
	}
}

func TestReviewProviderFallsBackOnABadAnswerWithoutLeakingTheKey(t *testing.T) {
	for name, srv := range map[string]func(t *testing.T) *httptest.Server{
		"not json": func(t *testing.T) *httptest.Server { s, _ := fakeChat(t, 200, "I cannot help with that"); return s },
		"bad enum": func(t *testing.T) *httptest.Server {
			s, _ := fakeChat(t, 200, `{"decisions": [{"id": "a", "risk": "maybe"}]}`)
			return s
		},
		"refused":   func(t *testing.T) *httptest.Server { s, _ := fakeChat(t, 401, ""); return s },
		"no answer": func(t *testing.T) *httptest.Server { s, _ := fakeChat(t, 500, ""); return s },
	} {
		t.Run(name, func(t *testing.T) {
			apiReviewEnv(t, srv(t).URL)
			f, fallback, err := runAPIReview(t)
			if err != nil || len(*fallback) != 1 || (*fallback)[0] != "haiku" || len(f.byPath()) != 6 {
				t.Fatal(err, *fallback, f.byPath())
			}
			logs := host.MustDumps(f.metrics, host.DumpOpts{}) + f.out.String() + host.MustDumps(*f.classified, host.DumpOpts{})
			if strings.Contains(logs, testReviewKey) || strings.Contains(logs, "KEY-0123") {
				t.Fatal("the key reached a log")
			}
		})
	}
	// Called directly, the endpoint's failures are fixed codes: never the key, the address or the reply.
	srv, _ := fakeChat(t, 401, "")
	apiReviewEnv(t, srv.URL)
	_, err := apiJSON(t.Context(), "s", "u", reviewAPIPrefix+"qwen3.8-flash", reviewSchema)
	if err == nil || strings.Contains(err.Error(), testReviewKey) || strings.Contains(err.Error(), srv.URL) || !strings.Contains(err.Error(), "review_api_http_401") {
		t.Fatal(err)
	}
	// The key never travels in the clear to another machine.
	t.Setenv("ARKISM_REVIEW_BASE_URL", "http://203.0.113.9/v1")
	if _, err := apiJSON(t.Context(), "s", "u", reviewAPIPrefix+"x", reviewSchema); err == nil || !strings.Contains(err.Error(), "bad_base_url") {
		t.Fatal(err)
	}
}

func TestReviewProviderReadsTheKeyFromTheStore(t *testing.T) {
	t.Setenv("ARKISM_REVIEW_API_KEY", "")
	t.Setenv("ARKISM_REVIEW_API_KEY_FILE", "")
	dir := t.TempDir()
	keep := host.KeysFile
	t.Cleanup(func() { host.KeysFile = keep })
	host.KeysFile = dir + "/keys.json"
	if err := os.WriteFile(host.KeysFile, []byte(`{"keys": [{"provider": "custom", "base_url": "https://llm.example/v1/", "key": "stored-key"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if k := reviewAPIKey("https://llm.example/v1"); k != "stored-key" {
		t.Fatal(k)
	}
	if k := reviewAPIKey("https://other.example/v1"); k != "" {
		t.Fatal(k)
	}
}
