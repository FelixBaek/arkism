package eval

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestRecallAtKCountsExpectedIDsInTheFirstK(t *testing.T) {
	ranked := []string{"a", "x", "b", "a", "c"}
	cases := []struct {
		expected []string
		k        int
		want     float64
	}{
		{[]string{"a", "b"}, 1, 0.5},
		{[]string{"a", "b"}, 3, 1},
		{[]string{"a", "c"}, 4, 0.5}, // the repeated "a" counts once
		{[]string{"a", "c"}, 0, 1},   // k 0: the whole list
		{[]string{"z"}, 5, 0},
		{nil, 5, 0},
	}
	for _, c := range cases {
		if got := RecallAtK(ranked, c.expected, c.k); !near(got, c.want) {
			t.Errorf("RecallAtK(%v, k=%d) = %v, want %v", c.expected, c.k, got, c.want)
		}
	}
	if got := RecallAtK(nil, []string{"a"}, 5); got != 0 {
		t.Errorf("empty ranking: %v", got)
	}
}

func TestReciprocalRankUsesTheFirstExpectedIDWithinK(t *testing.T) {
	ranked := []string{"x", "y", "b", "a"}
	if got := ReciprocalRank(ranked, []string{"a", "b"}, 5); !near(got, 1.0/3) {
		t.Fatal(got)
	}
	if got := ReciprocalRank(ranked, []string{"a"}, 3); got != 0 {
		t.Fatal("outside k", got)
	}
	if got := ReciprocalRank(ranked, []string{"x"}, 1); got != 1 {
		t.Fatal(got)
	}
}

// The nearest-rank rule matches evaluation/skill-route-v1/route_eval.py percentile().
func TestPercentileMatchesTheRouteEvalRule(t *testing.T) {
	values := []float64{10, 1, 9, 2, 8, 3, 7, 4, 6, 5}
	for p, want := range map[float64]float64{0: 1, 50: 5, 95: 10, 100: 10} {
		if got, ok := Percentile(values, p); !ok || got != want {
			t.Errorf("p%v = %v %v, want %v", p, got, ok, want)
		}
	}
	// Python round(0.5 * 3) = round(1.5) = 2 (half to even).
	if got, _ := Percentile([]float64{1, 2, 3, 4}, 50); got != 3 {
		t.Errorf("half to even: %v", got)
	}
	if _, ok := Percentile(nil, 50); ok {
		t.Error("no values")
	}
	if m, ok := Mean([]float64{1, 2, 6}); !ok || m != 3 {
		t.Error(m, ok)
	}
}

func writeFile(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadQueriesReadsJSONAndYAMLListsOrWrappers(t *testing.T) {
	files := map[string]string{
		"list.json":    `[{"query":"q one","kind":"recall","expected_ids":["m1"]}]`,
		"wrap.json":    `{"queries":[{"query":"q one","kind":"recall","expected_ids":["m1"]}]}`,
		"list.yaml":    "- query: q one\n  kind: recall\n  expected_ids: [m1]\n",
		"wrap.yml":     "queries:\n  - query: q one\n    kind: recall\n    expected_ids: [m1]\n",
		"skill.yaml":   "- {id: s, query: q, kind: skill_route, k: 2, expected_skill_ids: [cat/x]}\n",
		"comment.yaml": "# comment\nqueries:\n  - {query: q one, kind: recall, expected_ids: [m1]}\n",
	}
	for name, text := range files {
		qs, err := LoadQueries(writeFile(t, name, text))
		if err != nil || len(qs) != 1 {
			t.Fatalf("%s: %v %v", name, qs, err)
		}
		if name != "skill.yaml" && (qs[0].ID != "q-0001" || qs[0].K != defaultK || qs[0].Expected()[0] != "m1") {
			t.Errorf("%s defaults: %+v", name, qs[0])
		}
	}
	qs, _ := LoadQueries(writeFile(t, "skill.yaml", files["skill.yaml"]))
	if qs[0].K != 2 || qs[0].Expected()[0] != "cat/x" {
		t.Errorf("skill query: %+v", qs[0])
	}
}

func TestLoadQueriesRefusesQueriesItCannotScore(t *testing.T) {
	bad := map[string]string{
		"unknown.json":   `[{"query":"q","kind":"recall","expected_ids":["m"],"expectd":1}]`,
		"unknown.yaml":   "- {query: q, kind: recall, expected_ids: [m], expected: [m]}\n",
		"kind.json":      `[{"query":"q","kind":"answer","expected_ids":["m"]}]`,
		"empty.json":     `[]`,
		"noquery.json":   `[{"query":" ","kind":"recall","expected_ids":["m"]}]`,
		"wronglist.json": `[{"query":"q","kind":"skill_route","expected_ids":["m"]}]`,
		"k.json":         `[{"query":"q","kind":"recall","k":51,"expected_ids":["m"]}]`,
		"dup.json":       `[{"id":"a","query":"q","kind":"recall","expected_ids":["m"]},{"id":"a","query":"r","kind":"recall","expected_ids":["m"]}]`,
		"queries.txt":    `[]`,
	}
	for name, text := range bad {
		if _, err := LoadQueries(writeFile(t, name, text)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheRepositoryExampleParses(t *testing.T) {
	qs, err := LoadQueries(filepath.Join("..", "..", "..", "evaluation", "eval-runner", "queries.example.yaml"))
	if err != nil || len(qs) != 3 {
		t.Fatal(qs, err)
	}
}

// fakeServer answers the four API calls the runner makes, with fixed synthetic data.
type fakeServer struct {
	searches, routes, versionReads int
	traces                         []map[string]any
}

func (f *fakeServer) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("POST /v1/search", func(w http.ResponseWriter, r *http.Request) {
		f.searches++
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.traces = append(f.traces, map[string]any{"kind": "recall", "query": in["query"], "estimated_tokens": 40, "latency_ms": 12,
			"created_at": time.Date(2030, 1, 1, 0, 0, f.searches, 0, time.UTC).Format(time.RFC3339Nano)})
		items := []any{map[string]any{"id": "m-other", "text": "an unrelated rule"}, map[string]any{"id": "m-test", "text": "run make test-unit"}}
		reply(w, map[string]any{"items": items})
	})
	mux.HandleFunc("POST /v1/skills/route", func(w http.ResponseWriter, r *http.Request) {
		f.routes++
		reply(w, map[string]any{"selected_id": "v-changelog", "provider": "rules", "judgments": []any{
			map[string]any{"id": "v-other", "suitability": 1}, map[string]any{"id": "v-changelog", "suitability": 4}}})
	})
	mux.HandleFunc("GET /v1/skill_versions/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.versionReads++
		if r.URL.Query().Get("workspace_id") == "" {
			t.Error("skill version read without scope")
		}
		reply(w, map[string]any{"skill_id": map[string]string{"v-changelog": "fixture/changelog-entry", "v-other": "fixture/other"}[r.PathValue("id")]})
	})
	mux.HandleFunc("GET /v1/retrieval-traces", func(w http.ResponseWriter, r *http.Request) {
		// Newest first, plus one trace from before the run that must not be matched.
		items := []any{}
		for i := len(f.traces) - 1; i >= 0; i-- {
			items = append(items, f.traces[i])
		}
		items = append(items, map[string]any{"kind": "recall", "query": "old", "estimated_tokens": 999, "latency_ms": 999, "created_at": "2020-01-01T00:00:00Z"})
		reply(w, map[string]any{"items": items})
	})
	return mux
}

func useServer(t *testing.T, h http.Handler) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oldURL, oldToken := host.BaseURL, host.TokenFile
	host.BaseURL, host.TokenFile = srv.URL, writeFile(t, "token", "test-token\n")
	t.Cleanup(func() { host.BaseURL, host.TokenFile = oldURL, oldToken })
}

// stepClock advances 10 ms per reading, so every timed call takes exactly 10 ms.
func stepClock() func() time.Time {
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time { at = at.Add(10 * time.Millisecond); return at }
}

func TestRunComparesTheThreeConditionsAgainstAFakeServer(t *testing.T) {
	fake := &fakeServer{}
	useServer(t, fake.handler(t))
	queries := writeFile(t, "q.json", `[
 {"id":"r1","query":"which test command?","kind":"recall","k":5,"expected_ids":["m-test"]},
 {"id":"r2","query":"which branch?","kind":"recall","k":1,"expected_ids":["m-test"]},
 {"id":"s1","query":"write a changelog","kind":"skill_route","k":3,"expected_skill_ids":["fixture/changelog-entry"]}]`)
	static := writeFile(t, "AGENTS.md", strings.Repeat("Run make test-unit before pushing. ", 20))
	out := filepath.Join(t.TempDir(), "report.json")
	opts := options{queries: queries, static: static, staticIDs: "m-test", jsonOut: out, serverTraces: true, timeout: 5 * time.Second}
	d := deps{backend: newServerBackend(opts.timeout), traces: serverTraces(opts.timeout), now: stepClock(), sleep: func(time.Duration) {}}
	var stdout, stderr bytes.Buffer
	if code := run(opts, d, &stdout, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	var rep Report
	raw, _ := os.ReadFile(out)
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	checkReport(t, rep, host.EstimateTokens(strings.Repeat("Run make test-unit before pushing. ", 20)))
	if fake.searches != 2 || fake.routes != 1 || fake.versionReads != 2 {
		t.Errorf("calls: %+v", fake)
	}
	for _, want := range []string{"condition", "none", "static", "arkism", "task success: not measured"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, stdout.String())
		}
	}
}

func checkReport(t *testing.T, rep Report, staticTokens int) {
	t.Helper()
	if rep.Schema != ReportSchema || rep.TaskSuccess != TaskSuccessNote || len(rep.Conditions) != 3 {
		t.Fatalf("report: %+v", rep)
	}
	none, static, ark := rep.Conditions[0].Summary, rep.Conditions[1].Summary, rep.Conditions[2]
	if none.RecallAtK != 0 || *none.MRR != 0 || none.MeanInjectedTokens != 0 || none.LatencyMSP50 != nil {
		t.Errorf("none is not a zero baseline: %+v", none)
	}
	// static covers m-test (r1, r2) but not the skill: 2/3, unranked, no call.
	if !near(static.RecallAtK, 2.0/3) || static.MRR != nil || static.MeanInjectedTokens != float64(staticTokens) || static.LatencyMSP95 != nil {
		t.Errorf("static: %+v", static)
	}
	// r1 finds m-test at rank 2 (recall 1, RR 0.5); r2 has k 1 (0, 0); s1 ranks the changelog skill first (1, 1).
	s := ark.Summary
	if !near(s.RecallAtK, 2.0/3) || !near(*s.MRR, 0.5) || *s.LatencyMSP50 != 10 || *s.LatencyMSP95 != 10 || s.Errors != 0 {
		t.Errorf("arkism: %+v", s)
	}
	if r := ark.ByKind[KindSkillRoute]; r.RecallAtK != 1 || *r.MRR != 1 || r.MeanInjectedTokens <= 0 {
		t.Errorf("skill route: %+v", r)
	}
	if tr := ark.ServerTraces; tr == nil || tr.Matched != 2 || *tr.LatencyMSP50 != 12 || *tr.MeanEstimatedToken != 40 {
		t.Errorf("server traces: %+v", tr)
	}
}

func TestAFailedCallCountsAsNothingFoundAndFailsTheRun(t *testing.T) {
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusInternalServerError) }))
	queries := writeFile(t, "q.yaml", "- {query: q, kind: recall, expected_ids: [m]}\n")
	opts := options{queries: queries, conditions: "arkism", timeout: time.Second}
	d := deps{backend: newServerBackend(opts.timeout), now: stepClock(), sleep: func(time.Duration) {}}
	var stdout, stderr bytes.Buffer
	if code := run(opts, d, &stdout, &stderr); code != 1 {
		t.Fatal(code, stdout.String())
	}
	if !strings.Contains(stderr.String(), "arkism q-0001") || !strings.Contains(stdout.String(), "arkism") {
		t.Error(stdout.String(), stderr.String())
	}
}

func TestFlagsAndConditionsAreChecked(t *testing.T) {
	var stderr bytes.Buffer
	if code := evalMain(nil, nil, &bytes.Buffer{}, &stderr); code != 2 || !strings.Contains(stderr.String(), "usage: arkism eval") {
		t.Error(code, stderr.String())
	}
	queries := writeFile(t, "q.json", `[{"query":"q","kind":"recall","expected_ids":["m"]}]`)
	for _, conds := range []string{"static", "none,other"} {
		stderr.Reset()
		if code := run(options{queries: queries, conditions: conds}, deps{now: stepClock()}, &bytes.Buffer{}, &stderr); code != 2 {
			t.Errorf("%s: %d %s", conds, code, stderr.String())
		}
	}
	var stdout bytes.Buffer
	if code := run(options{queries: queries, conditions: "none"}, deps{now: stepClock()}, &stdout, &stderr); code != 0 ||
		!strings.Contains(stdout.String(), "zero baseline") {
		t.Error(code, stdout.String())
	}
}
