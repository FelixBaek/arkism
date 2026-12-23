package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// skillToolBundle ships tools/echo.wasm as its base64 text companion and one data file.
func skillToolBundle() *SkillBundle {
	return bundleForTest(
		SkillBundleFile{Path: "tools/data.txt", Content: "bundle file\n"},
		SkillBundleFile{Path: "tools/echo.wasm.b64", Content: skillToolDataURI + base64.StdEncoding.EncodeToString(echoModule()) + "\n"})
}

type canarySkill struct {
	f        *fixture
	skillID  string
	base     ImportSkillResult
	proposed ImportSkillResult
	approved Record
}

// canarySkillFixture is an active imported baseline and an approved (not active) candidate,
// both carrying the echo tool.
func canarySkillFixture(t *testing.T, postgres ...bool) canarySkill {
	t.Helper()
	return canarySkillFixtureWith(t, "# Baseline", postgres...)
}

// canarySkillFixtureWith is canarySkillFixture with the baseline's body.
func canarySkillFixtureWith(t *testing.T, baselineContent string, postgres ...bool) canarySkill {
	t.Helper()
	f := newFixture(t)
	if len(postgres) > 0 && postgres[0] {
		f.svc.Repo = isolatedPostgres(t)
	}
	in := proposalFixture(t, f)
	in.Skill.Bundle = skillToolBundle()
	baseline := in.Skill
	baseline.ComparisonPlan = nil
	baseline.Content = baselineContent
	base, err := f.svc.ImportSkill(testCtx, f.human, baseline)
	if err != nil {
		t.Fatal("import baseline", err)
	}
	in.Skill.ComparisonPlan.BaselineVersion = base.Record.ID
	proposed, err := f.svc.ProposeSkill(testCtx, f.agent, in)
	if err != nil {
		t.Fatal("propose candidate", err)
	}
	c := canarySkill{f: f, skillID: in.Skill.SkillID, base: base, proposed: proposed}
	return c
}

func (c *canarySkill) approve(t *testing.T) {
	t.Helper()
	f, pass := c.f, true
	target := Ref{Collection: colSkillVersions, ID: c.proposed.Record.ID, Revision: c.proposed.Record.Revision}
	ev := f.create(f.human2, "evaluations", CreateInput{Scope: scopeA, Text: "Independent comparison", Sources: refs(f.source()), Target: &target, Evaluation: &Evaluation{EvalType: "user_rating", Passed: &pass, ComparisonReport: &SkillComparisonReport{PlanSHA256: c.proposed.ComparisonPlanSHA256, BaselineScore: .5, CandidateScore: .8, CandidateCost: 1, CandidateDurationMS: 500, RegressionPassed: true, SafetyPassed: true, CompanionCoverage: "materialized", BundleSHA256: map[string]string{"baseline": c.base.Record.SkillBundleSHA256, "candidate": c.proposed.Record.SkillBundleSHA256}}}})
	approved, err := f.svc.Transition(testCtx, f.human, colSkillVersions, target.ID, ChangeInput{Scope: scopeA, ExpectedRevision: target.Revision, Status: "approved", ValidationID: ev.ID})
	if err != nil {
		t.Fatal("approve candidate", err)
	}
	c.approved = approved
}

func (c canarySkill) execute(versionID, name, input string) (SkillToolResult, error) {
	return c.f.svc.ExecuteSkillTool(testCtx, c.f.agent, c.skillID, name, SkillToolInput{Scope: scopeA, VersionID: versionID, Input: json.RawMessage(input)})
}

func TestExecuteSkillToolRunsOnlyApprovedVersions(t *testing.T) {
	c := canarySkillFixture(t)
	out, err := c.execute(c.base.Record.ID, "echo", `{"n":1}`)
	if err != nil || out.Status != "success" || string(out.Output) != `{"n":1}` || out.VersionID != c.base.Record.ID || out.Version != c.base.Version || out.ModuleSHA256 != ContentHash(string(echoModule())) {
		t.Fatalf("active version: %+v %v", out, err)
	}
	if _, err = c.execute(c.proposed.Record.ID, "echo", `{}`); !errors.Is(err, ErrDenied) {
		t.Fatal("candidate version ran", err)
	}
	c.approve(t)
	if out, err = c.execute(c.approved.ID, "echo", `{"approved":true}`); err != nil || out.Status != "success" {
		t.Fatal("approved version", out, err)
	}
	for _, name := range []string{"../echo", "tools/echo", "Echo", "", "echo.wasm", "a b", "..", "echo\x00"} {
		if _, err = c.execute(c.base.Record.ID, name, `{}`); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tool name %q: %v", name, err)
		}
	}
	// The 404 says where and how the module must be stored, not only that it is missing.
	if _, err = c.execute(c.base.Record.ID, "missing", `{}`); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "tools/missing.wasm.b64") || !strings.Contains(err.Error(), skillToolDataURI) {
		t.Fatal("missing tool", err)
	}
	if _, err = c.execute(c.base.Record.ID, "echo", `not json`); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "input:") {
		t.Fatal("invalid input", err)
	}
	if _, err = c.execute(c.base.Record.ID, "echo", `"`+strings.Repeat("a", 70<<10)+`"`); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatal("input over the limit", err)
	}
	if _, err = c.execute("skill-unknown", "echo", `{}`); !errors.Is(err, ErrNotFound) {
		t.Fatal("unknown version", err)
	}
	if _, err = c.f.svc.ExecuteSkillTool(testCtx, c.f.agent, c.skillID, "echo", SkillToolInput{Scope: scopeB, VersionID: c.base.Record.ID, Input: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("other scope ran")
	}
}

func TestSkillToolModuleChecksPinnedBinary(t *testing.T) {
	module := echoModule()
	item := ResolvedSkill{SkillID: "agent/tool", Bundle: &SkillBundle{Files: []SkillBundleFile{
		{Path: "tools/echo.wasm", SHA256: ContentHash(string(module)), Size: int64(len(module)), Omitted: "binary"},
		{Path: "tools/echo.wasm.b64", Content: base64.StdEncoding.EncodeToString(module)},
	}}}
	if got, err := skillToolModule(item, "echo"); err != nil || string(got) != string(module) {
		t.Fatal("pinned binary", err)
	}
	item.Bundle.Files[0].SHA256 = ContentHash("other")
	if _, err := skillToolModule(item, "echo"); !errors.Is(err, ErrConflict) {
		t.Fatal("binary hash mismatch", err)
	}
	item.Bundle.Files = item.Bundle.Files[1:]
	item.Bundle.Files[0].Content = base64.StdEncoding.EncodeToString([]byte("not a module"))
	if _, err := skillToolModule(item, "echo"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), skillToolDataURI) {
		t.Fatal("not a module", err)
	}
	// A bare base64 file the secret check withheld is named as withheld, with the format that is kept.
	item.Bundle.Files[0] = SkillBundleFile{Path: "tools/echo.wasm.b64", Omitted: "secret"}
	if _, err := skillToolModule(item, "echo"); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "withheld") || !strings.Contains(err.Error(), skillToolDataURI) {
		t.Fatal("withheld module", err)
	}
}

func TestSkillCanaryBucketIsStableAndSpread(t *testing.T) {
	counts := make([]int, 100)
	for i := 0; i < 20000; i++ {
		session := ContentHash(fmt.Sprint("session-", i))
		bucket := skillCanaryBucket(session, "agent/example")
		if bucket != skillCanaryBucket(session, "agent/example") {
			t.Fatal("bucket changed for the same session")
		}
		counts[bucket]++
	}
	for bucket, n := range counts {
		if n < 120 || n > 280 { // 200 expected per bucket
			t.Fatalf("bucket %d holds %d of 20000", bucket, n)
		}
	}
	for _, weight := range []int{0, 10, 50, 90, 100} {
		canary := 0
		for i := 0; i < 10000; i++ {
			if skillCanaryArm(ContentHash(fmt.Sprint("s", i)), "agent/example", weight) == skillCanaryArmCanary {
				canary++
			}
		}
		if share := float64(canary) / 100; math.Abs(share-float64(weight)) > 2 {
			t.Fatalf("weight %d served the canary to %.1f%%", weight, share)
		}
	}
	// Another skill splits the same session independently.
	differs := 0
	for i := 0; i < 1000; i++ {
		s := ContentHash(fmt.Sprint("s", i))
		if skillCanaryBucket(s, "agent/a") != skillCanaryBucket(s, "agent/b") {
			differs++
		}
	}
	if differs < 900 {
		t.Fatal("skills share their split", differs)
	}
}

func TestDecideSkillCanary(t *testing.T) {
	arm := func(runs, failed, tokens int) SkillCanaryArmStats {
		return canaryArmStats("v", 1, "", [2]int{runs, failed}).withTokens(tokens)
	}
	for _, tc := range []struct {
		name           string
		stable, canary SkillCanaryArmStats
		want           string
	}{
		{"too few stable", arm(29, 0, 100), arm(40, 0, 100), skillCanaryInsufficient},
		{"too few canary", arm(40, 0, 100), arm(29, 0, 100), skillCanaryInsufficient},
		{"better", arm(40, 8, 100), arm(40, 2, 100), skillCanaryPromote},
		{"within margin", arm(40, 2, 100), arm(40, 4, 100), skillCanaryPromote},
		{"worse beyond margin", arm(40, 2, 100), arm(40, 10, 100), skillCanaryRollback},
		{"tokens within margin", arm(40, 0, 100), arm(40, 0, 125), skillCanaryPromote},
		{"tokens beyond margin", arm(40, 0, 100), arm(40, 0, 126), skillCanaryRollback},
	} {
		if got := decideSkillCanary(tc.stable, tc.canary, 30, 0.05, 0.25); got != tc.want {
			t.Fatalf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if _, _, _, ok := canaryEvaluateSettings(SkillCanaryEvaluateInput{MinSamples: -1}); ok {
		t.Fatal("negative sample minimum")
	}
	negative := -0.1
	if _, _, _, ok := canaryEvaluateSettings(SkillCanaryEvaluateInput{Margin: &negative}); ok {
		t.Fatal("negative margin")
	}
	if n, m, tm, ok := canaryEvaluateSettings(SkillCanaryEvaluateInput{}); !ok || n != 30 || m != 0.05 || tm != 0.25 {
		t.Fatal("defaults", n, m, tm)
	}
}

func (a SkillCanaryArmStats) withTokens(n int) SkillCanaryArmStats {
	a.InjectedTokens = n
	return a
}

// canaryOutcomeRepo reports fixed run counts per version, as Postgres would from usage events.
type canaryOutcomeRepo struct {
	Repository
	mu       sync.Mutex // the HTTP tests read counts from server goroutines
	outcomes map[string][2]int
}

func (r *canaryOutcomeRepo) set(outcomes map[string][2]int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.outcomes = outcomes
}

func (r *canaryOutcomeRepo) SkillRunOutcomes(_ context.Context, _ Scope, since map[string]time.Time) (map[string][2]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string][2]int{}
	for v := range since {
		out[v] = r.outcomes[v]
	}
	return out, nil
}

func (c canarySkill) startCanary(t *testing.T, event string, weight int) Record {
	t.Helper()
	trial, err := c.f.svc.StartSkillCanary(testCtx, c.f.human, c.skillID, SkillCanaryStartInput{Scope: scopeA, EventID: event, CandidateID: c.approved.ID, Runtime: "codex", TrafficWeight: weight})
	if err != nil || trial.SkillTrial == nil || trial.SkillTrial.Mode != skillTrialModeCanary || trial.SkillTrial.TrafficWeight != weight {
		t.Fatal("start canary", err)
	}
	return trial
}

func (c canarySkill) resolveAs(t *testing.T, session, runtime string) ResolvedSkill {
	t.Helper()
	got, err := c.f.svc.ResolveSkills(testCtx, c.f.agent, SkillResolveInput{Scope: scopeA, Refs: []string{c.skillID + "@latest-approved"}, CanarySession: session, Runtime: runtime})
	if err != nil || len(got.Items) != 1 || got.Items[0].Error != "" {
		t.Fatal("resolve", err, got)
	}
	return got.Items[0]
}

func TestSkillCanaryServesSessionArms(t *testing.T) {
	c := canarySkillFixture(t)
	c.approve(t)
	plain := SkillResolveInput{Scope: scopeA, Refs: []string{c.skillID + "@latest-approved"}}
	before, err := c.f.svc.ResolveSkills(testCtx, c.f.agent, plain)
	if err != nil {
		t.Fatal(err)
	}
	if item := c.resolveAs(t, ContentHash("no canary yet"), "codex"); item.Canary != nil || item.VersionID != c.base.Record.ID {
		t.Fatal("assignment without a canary", item.Canary)
	}
	trial := c.startCanary(t, "canary-one", 50)
	if _, err = c.f.svc.StartSkillCanary(testCtx, c.f.human, c.skillID, SkillCanaryStartInput{Scope: scopeA, EventID: "canary-two", CandidateID: c.approved.ID, Runtime: "codex", TrafficWeight: 10}); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "already has a live canary (trial "+trial.ID+")") {
		t.Fatal("second live canary", err)
	}
	if _, err = c.f.svc.StartSkillCanary(testCtx, c.f.agent, c.skillID, SkillCanaryStartInput{Scope: scopeA, EventID: "agent", CandidateID: c.approved.ID, Runtime: "codex", TrafficWeight: 10}); !errors.Is(err, ErrDenied) {
		t.Fatal("agent started a canary", err)
	}
	// Loads that do not ask for an arm are unchanged, byte for byte.
	after, err := c.f.svc.ResolveSkills(testCtx, c.f.agent, plain)
	if err != nil || structuredText(after) != structuredText(before) {
		t.Fatal("plain resolve changed while a canary runs", err)
	}
	c.checkArms(t, trial.ID)
	// A canary is bound to its runtime.
	if item := c.resolveAs(t, ContentHash("session-0"), "gemini"); item.Canary != nil || item.VersionID != c.base.Record.ID {
		t.Fatal("canary served to another runtime")
	}
	for _, bad := range []SkillResolveInput{
		{Scope: scopeA, Refs: plain.Refs, CanarySession: "short", Runtime: "codex"},
		{Scope: scopeA, Refs: plain.Refs, CanarySession: ContentHash("x")},
		{Scope: scopeA, Refs: plain.Refs, CanarySession: ContentHash("x"), Runtime: "codex", TrialID: trial.ID},
	} {
		if _, err = c.f.svc.ResolveSkills(testCtx, c.f.agent, bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid canary resolve", bad, err)
		}
	}
	// The canary arm's tool runs under the trial; the stable arm's under its own version.
	if out, e := c.f.svc.ExecuteSkillTool(testCtx, c.f.agent, c.skillID, "echo", SkillToolInput{Scope: scopeA, VersionID: c.approved.ID, TrialID: trial.ID, Runtime: "codex", Input: json.RawMessage(`{}`)}); e != nil || out.Status != "success" || out.TrialID != trial.ID {
		t.Fatal("canary tool", out, e)
	}
}

// checkArms resolves 40 sessions: each gets the arm its hash picks, again on every load.
func (c canarySkill) checkArms(t *testing.T, trialID string) {
	t.Helper()
	arms := map[string]int{}
	for i := 0; i < 40; i++ {
		session := ContentHash(fmt.Sprint("session-", i))
		item := c.resolveAs(t, session, "codex")
		want := skillCanaryArm(session, c.skillID, 50)
		if item.Canary == nil || item.Canary.Arm != want || item.Canary.TrialID != trialID || item.Canary.TrafficWeight != 50 {
			t.Fatalf("assignment %+v, want arm %s", item.Canary, want)
		}
		if again := c.resolveAs(t, session, "codex"); structuredText(again) != structuredText(item) {
			t.Fatal("the same session changed arm")
		}
		version, wantTrial := c.base.Record.ID, ""
		if want == skillCanaryArmCanary {
			version, wantTrial = c.approved.ID, trialID
		}
		if item.VersionID != version || item.TrialID != wantTrial || item.Ref != c.skillID+"@latest-approved" {
			t.Fatalf("%s arm served %s (trial %q)", want, item.VersionID, item.TrialID)
		}
		arms[want]++
	}
	if arms[skillCanaryArmCanary] == 0 || arms[skillCanaryArmStable] == 0 {
		t.Fatal("one arm never served", arms)
	}
}

func TestEvaluateSkillCanary(t *testing.T) {
	c := canarySkillFixture(t)
	c.approve(t)
	counts := &canaryOutcomeRepo{Repository: c.f.svc.Repo, outcomes: map[string][2]int{}}
	c.f.svc.Repo = counts
	evaluate := func(in SkillCanaryEvaluateInput) (SkillCanaryEvaluation, error) {
		in.Scope = scopeA
		return c.f.svc.EvaluateSkillCanary(testCtx, c.f.human, c.skillID, in)
	}
	if _, err := evaluate(SkillCanaryEvaluateInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatal("evaluation without a canary", err)
	}
	trial := c.startCanary(t, "first", 30)

	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {12, 0}})
	out, err := evaluate(SkillCanaryEvaluateInput{})
	if err != nil || out.Decision != skillCanaryInsufficient || out.Applied || out.Canary.Runs != 12 || out.Stable.Runs != 40 || out.Stable.SuccessRate != 0.95 || out.TrialID != trial.ID {
		t.Fatal("insufficient samples", out, err)
	}
	if out.Stable.InjectedTokens != estimateTokens("# Baseline") || out.Canary.InjectedTokens == 0 {
		t.Fatal("injected tokens", out.Stable, out.Canary)
	}
	counts.set(map[string][2]int{c.base.Record.ID: {40, 2}, c.approved.ID: {40, 20}})
	if out, err = evaluate(SkillCanaryEvaluateInput{DryRun: true}); err != nil || out.Decision != skillCanaryRollback || out.Applied {
		t.Fatal("dry run", out, err)
	}
	if out, err = evaluate(SkillCanaryEvaluateInput{MinSamples: 50}); err != nil || out.Decision != skillCanaryInsufficient {
		t.Fatal("configured minimum", out, err)
	}
	if _, err = c.f.svc.EvaluateSkillCanary(testCtx, c.f.agent, c.skillID, SkillCanaryEvaluateInput{Scope: scopeA}); !errors.Is(err, ErrDenied) {
		t.Fatal("agent evaluated", err)
	}
	if out, err = evaluate(SkillCanaryEvaluateInput{}); err != nil || out.Decision != skillCanaryRollback || !out.Applied {
		t.Fatal("rollback", out, err)
	}
	if stopped, e := c.f.svc.Repo.Get(testCtx, colSkillTrials, scopeA, trial.ID); e != nil || stopped.Status != "stopped" {
		t.Fatal("rolled back canary still running", e)
	}
	if item := c.resolveAs(t, ContentHash("any"), "codex"); item.Canary != nil || item.VersionID != c.base.Record.ID {
		t.Fatal("stopped canary still served")
	}
	c.checkPromotion(t, counts, evaluate)
}

// A new canary may start once the last one stopped; this one is good enough to promote.
func (c canarySkill) checkPromotion(t *testing.T, counts *canaryOutcomeRepo, evaluate func(SkillCanaryEvaluateInput) (SkillCanaryEvaluation, error)) {
	t.Helper()
	second := c.startCanary(t, "second", 30)
	counts.set(map[string][2]int{c.base.Record.ID: {40, 3}, c.approved.ID: {40, 4}})
	// The fixture's candidate body is longer than its one-line baseline, so allow its tokens.
	tokenMargin := 10.0
	out, err := evaluate(SkillCanaryEvaluateInput{TokenMargin: &tokenMargin})
	if err != nil || out.Decision != skillCanaryPromote || !out.Applied || out.Skill == nil || out.TrialID != second.ID {
		t.Fatal("promote", out, err)
	}
	parent, err := c.f.svc.Repo.Get(testCtx, colSkills, scopeA, c.skillID)
	if err != nil || parent.ActiveVersion != c.approved.ID {
		t.Fatal("promotion did not activate the canary", err)
	}
	view, err := c.f.svc.InspectSkillTrial(testCtx, c.f.human, second.ID, SkillTrialReadInput{Scope: scopeA, SkillID: c.skillID})
	if err != nil || view.ResolvedVersionID != c.approved.ID {
		t.Fatal("promoted trial", view, err)
	}
	if item := c.resolveAs(t, ContentHash("any"), "codex"); item.Canary != nil || item.VersionID != c.approved.ID {
		t.Fatal("promoted canary still split traffic")
	}
	if _, err = evaluate(SkillCanaryEvaluateInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatal("evaluated a finished canary", err)
	}
}

// The real router binary loads the canary arm, keeps it for the session, runs its tool in the
// hub's sandbox and records the run as a use of that version.
func TestRouterCanaryLoadAndSkillTool(t *testing.T) { checkRouterCanary(t, false) }

// On Postgres the run is recorded as a usage and counted for the canary arm.
func TestPostgresRouterCanaryLoadAndSkillTool(t *testing.T) { checkRouterCanary(t, true) }

func checkRouterCanary(t *testing.T, postgres bool) {
	c := canarySkillFixture(t, postgres)
	c.approve(t)
	trial := c.startCanary(t, "router", 100)
	server := httptest.NewServer(Handler(c.f.svc))
	defer server.Close()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(c.f.agent), 0o600); err != nil {
		t.Fatal(err)
	}
	responses := arkismMCP(t, arkismEnv(dir, server.URL, tokenFile, "ARKISM_RUNTIME=codex", "ARKISM_SKILL_CACHE="+dir, "ARKISM_SESSION_ID=canary-session"),
		mcpCall{"load_skill", map[string]any{"skill_id": c.skillID}},
		mcpCall{"execute_skill_tool", map[string]any{"skill_id": c.skillID, "tool_name": "echo", "input_json": `{"x":1}`}},
		mcpCall{"load_skill", map[string]any{"skill_id": c.skillID}},
		mcpCall{"execute_skill_tool", map[string]any{"skill_id": c.skillID, "tool_name": "../echo", "input_json": `{}`}})
	var loaded struct {
		Ref     string                `json:"ref"`
		Version int                   `json:"version"`
		TrialID string                `json:"trial_id"`
		Canary  SkillCanaryAssignment `json:"canary"`
	}
	mcpResult(t, responses[0], &loaded)
	if loaded.Version != c.proposed.Version || loaded.TrialID != trial.ID || loaded.Canary.Arm != skillCanaryArmCanary || loaded.Canary.TrialID != trial.ID {
		t.Fatalf("canary load: %+v", loaded)
	}
	var ran struct {
		Status       string          `json:"status"`
		Output       json.RawMessage `json:"output"`
		VersionID    string          `json:"version_id"`
		TrialID      string          `json:"trial_id"`
		UsageRunID   string          `json:"usage_run_id"`
		UsageError   string          `json:"usage_error"`
		Ref          string          `json:"ref"`
		ModuleSHA256 string          `json:"module_sha256"`
	}
	mcpResult(t, responses[1], &ran)
	if ran.Status != "success" || string(ran.Output) != `{"x":1}` || ran.VersionID != c.approved.ID || ran.TrialID != trial.ID || ran.Ref != loaded.Ref {
		t.Fatalf("tool run: %+v", ran)
	}
	// Only Postgres keeps execution traces; the in-memory repository refuses them (503).
	if postgres && (ran.UsageRunID == "" || ran.UsageError != "") || !postgres && !strings.Contains(ran.UsageError, "http_503") {
		t.Fatalf("tool run usage: %+v", ran)
	}
	if postgres {
		out, err := c.f.svc.EvaluateSkillCanary(testCtx, c.f.human, c.skillID, SkillCanaryEvaluateInput{Scope: scopeA, MinSamples: 1, DryRun: true})
		if err != nil || out.Canary.Runs != 1 || out.Canary.Failed != 0 || out.Stable.Runs != 0 || out.Decision != skillCanaryInsufficient {
			t.Fatalf("recorded tool run not counted: %+v %v", out, err)
		}
	}
	var again struct {
		Version int    `json:"version"`
		Ref     string `json:"ref"`
	}
	mcpResult(t, responses[2], &again)
	if again.Version != c.proposed.Version {
		t.Fatalf("the session left its canary arm: %+v", again)
	}
	if !strings.Contains(string(responses[3]["result"])+string(responses[3]["error"]), "tool_name") {
		t.Fatalf("traversal tool name: %s %s", responses[3]["result"], responses[3]["error"])
	}
}

// `arkism skills canary` starts a canary and evaluates it through the HTTP API.
func TestSkillCanaryCLI(t *testing.T) {
	c := canarySkillFixture(t)
	c.approve(t)
	counts := &canaryOutcomeRepo{Repository: c.f.svc.Repo, outcomes: map[string][2]int{}}
	c.f.svc.Repo = counts
	server := httptest.NewServer(Handler(c.f.svc))
	defer server.Close()
	scope, _ := json.Marshal(scopeA)
	env := arkismEnv(t.TempDir(), server.URL, "", "ARKISM_API_TOKEN="+c.f.human, "ARKISM_SKILL_SCOPE="+string(scope), "ARKISM_SKILL_CACHE="+t.TempDir())
	if out, err := arkismExec(t, env, "", "skills", "canary", "start", c.skillID, "--candidate", c.approved.ID, "--runtime", "codex", "--weight", "101"); err == nil {
		t.Fatalf("weight 101 accepted: %s", out)
	}
	if out, err := arkismExec(t, env, "", "skills", "canary", "start", c.skillID, "--candidate", c.base.Record.ID, "--runtime", "codex", "--weight", "20"); err == nil || !strings.Contains(string(out), "is not the skill's active version") {
		t.Fatalf("a refusal must say why: %s", out)
	}
	var trial Record
	if err := json.Unmarshal(arkismRun(t, env, "", "skills", "canary", "start", c.skillID, "--candidate", c.approved.ID, "--runtime", "codex", "--weight", "20"), &trial); err != nil || trial.SkillTrial == nil || trial.SkillTrial.Mode != skillTrialModeCanary || trial.SkillTrial.TrafficWeight != 20 {
		t.Fatalf("start: %+v %v", trial.SkillTrial, err)
	}
	counts.set(map[string][2]int{c.base.Record.ID: {5, 0}, c.approved.ID: {5, 0}})
	var out SkillCanaryEvaluation
	if err := json.Unmarshal(arkismRun(t, env, "", "skills", "canary", "evaluate", c.skillID, "--min-samples", "5", "--token-margin", "10", "--dry-run"), &out); err != nil || out.Decision != skillCanaryPromote || out.Applied || out.TrialID != trial.ID || out.MinSamples != 5 {
		t.Fatalf("evaluate: %+v %v", out, err)
	}
	if parent, err := c.f.svc.Repo.Get(testCtx, colSkills, scopeA, c.skillID); err != nil || parent.ActiveVersion != c.base.Record.ID {
		t.Fatal("dry run changed the skill", err)
	}
}

// A canary of a version no person approved yet is a 409 that says why.
func TestSkillCanaryStartNamesAnIneligibleCandidate(t *testing.T) {
	c := canarySkillFixture(t)
	_, err := c.f.svc.StartSkillCanary(testCtx, c.f.human, c.skillID, SkillCanaryStartInput{Scope: scopeA, EventID: "early", CandidateID: c.proposed.Record.ID, Runtime: "codex", TrafficWeight: 10})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "is not an approved version") {
		t.Fatal("unapproved candidate", err)
	}
}

// A changed skill that a sync brought in has no comparison plan. A person's approval is enough for
// its canary, which compares the runs itself and may make the version active; an explicit trial and a
// program's promotion policy still need the plan.
func TestSkillCanaryOfAnImportedVersion(t *testing.T) {
	c, counts := scheduledCanary(t)
	f := c.f
	imported, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: c.skillID, Path: "/skills/example/SKILL.md", Content: "# Changed on disk", Analysis: c.base.Record.Analysis})
	if err != nil || imported.Record.Status != "candidate" || imported.Record.ComparisonPlan != nil {
		t.Fatal("import", imported.Record.Status, err)
	}
	target := Ref{Collection: colSkillVersions, ID: imported.Record.ID, Revision: imported.Record.Revision}
	pass := true
	ev := f.create(f.human2, "evaluations", CreateInput{Scope: scopeA, Text: "Automated check", Sources: refs(f.source()), Target: &target, Evaluation: &Evaluation{EvalType: "user_rating", Passed: &pass}})
	approved, err := f.svc.Transition(testCtx, f.human, colSkillVersions, target.ID, ChangeInput{Scope: scopeA, ExpectedRevision: target.Revision, Status: "approved", ValidationID: ev.ID})
	if err != nil {
		t.Fatal("approve", err)
	}
	explicit := SkillTrialInput{Scope: scopeA, EventID: "explicit", SkillID: c.skillID, Runtime: "codex", EndsAt: time.Now().Add(time.Hour), Candidate: Ref{Collection: colSkillVersions, ID: approved.ID, Revision: approved.Revision}}
	if _, err = f.svc.StartSkillTrial(testCtx, f.human, explicit); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "has no comparison plan") {
		t.Fatal("explicit trial without a plan", err)
	}
	c.approved = approved
	trial := c.startCanary(t, "imported", 50)
	c.checkArms(t, trial.ID)
	if promotableSkillTrial(trial, approved, SkillAutomationPolicy{Runtimes: []string{"codex"}}) {
		t.Fatal("a version without a comparison plan must not be promoted by a program")
	}
	// The scheduled evaluation decides the canary a person started, plan or not.
	counts.set(map[string][2]int{c.base.Record.ID: {40, 3}, approved.ID: {40, 2}})
	if done := c.runCanaryJob(t, trial.ID); done.Status != JobStatusDone {
		t.Fatal("canary not decided", done.Status)
	}
	if parent := f.get(f.human, colSkills, scopeA, c.skillID); parent.ActiveVersion != approved.ID {
		t.Fatal("canary not promoted", parent.ActiveVersion)
	}
	c.checkAutoAudit(t, trial.ID, skillCanaryPromote, "skill_canary_promoted", "40 runs 2 failed rate 0.950")
}
