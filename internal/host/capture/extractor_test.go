package capture

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestExtractorCLIByModel(t *testing.T) {
	const agyModel = "antigravity-gemini-3.8-flash-low"
	for model, want := range map[string]string{"haiku": "claude", "claude-sonnet-4-5": "claude", "codex": "codex", "gpt-5.6-luna": "codex", "gemini": "gemini", "gemini-3-flash": "gemini", "grok-4": "claude",
		agyModel: "agy", "antigravity-claude-sonnet-5-5": "agy"} {
		if got := extractorCLI(model); got != want {
			t.Errorf("extractorCLI(%q) = %q, want %q", model, got, want)
		}
	}
	if host.CLIRoleModel("gpt-5.6-luna", "haiku") != "gpt-5.6-luna" || host.CLIRoleModel("gemini-3-flash", "haiku") != "gemini-3-flash" || host.CLIRoleModel("opus 5.5", "haiku") != "claude-opus-5-5" {
		t.Fatal("a picked Codex or Gemini model must reach its CLI as named")
	}
	if host.CLIRoleModel(agyModel, "haiku") != agyModel || claudeName(agyModel) != agyModel || LLMBudgetReason(agyModel) != "" {
		t.Fatal("an Antigravity model keeps its name and does not wait for Claude's limits")
	}
	if claudeName("codex") != "codex" || claudeName("haiku") != "claude-haiku" {
		t.Fatal("generator name")
	}
}

func TestStrictSchemaRequiresEveryProperty(t *testing.T) {
	raw, err := strictSchema(`{"type":"object","properties":{"b":{"type":"array","uniqueItems":true,"items":{"type":"object","properties":{"y":{},"x":{}},"required":["x"]}},"a":{}},"required":["a"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); !strings.Contains(got, `"required":["a","b"]`) || !strings.Contains(got, `"required":["x","y"]`) || strings.Contains(got, "uniqueItems") {
		t.Fatal(got)
	}
}

func TestAnswerObjectInFence(t *testing.T) {
	out, err := answerObject("```json\n{\"claims\": []}\n```")
	if err != nil || out["claims"] == nil {
		t.Fatal(out, err)
	}
	if _, err := answerObject("no json here"); errorCode(err) != "extractor_no_json" {
		t.Fatal(err)
	}
}

// fakeCLI puts an executable script named name on a fresh PATH.
func fakeCLI(t *testing.T, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCodexJSONReadsTheAnswerFile(t *testing.T) {
	dir := fakeCLI(t, "codex", `while [ $# -gt 0 ]; do [ "$1" = "-o" ] && out="$2"; shift; done; cat >/dev/null; printf '{"claims":[{"text":"x"}]}' > "$out"`+"\n")
	t.Setenv("ARKISM_CODEX_BIN", filepath.Join(dir, "codex"))
	capState = t.TempDir()
	out, err := codexJSON(context.Background(), "system", "user", "codex", `{"type":"object","properties":{"claims":{"type":"array"}}}`)
	if err != nil || len(out["claims"].([]any)) != 1 {
		t.Fatal(out, err)
	}
}

func TestGeminiJSONParsesTheResponse(t *testing.T) {
	dir := fakeCLI(t, "gemini", "cat >/dev/null; printf '%s' '{\"response\":\"```json\\n{\\\"claims\\\":[]}\\n```\"}'\n")
	t.Setenv("ARKISM_GEMINI_BIN", filepath.Join(dir, "gemini"))
	capState = t.TempDir()
	out, err := geminiJSON(context.Background(), "system", "user", "gemini", `{}`)
	if err != nil || out["claims"] == nil {
		t.Fatal(out, err)
	}
}

func TestRunExtractorCodes(t *testing.T) {
	capState = t.TempDir()
	if _, err := runExtractor(context.Background(), "", []string{filepath.Join(t.TempDir(), "nothing")}, ""); errorCode(err) != "extractor_missing" {
		t.Fatal(err)
	}
	dir := fakeCLI(t, "fail", "exit 3\n")
	if _, err := runExtractor(context.Background(), "", []string{filepath.Join(dir, "fail")}, ""); errorCode(err) != "extractor_exit_3" {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	slow := fakeCLI(t, "slow", "sleep 2\n")
	if _, err := runExtractor(ctx, "", []string{filepath.Join(slow, "slow")}, ""); err != errTimeoutExpired {
		t.Fatal(err)
	}
}

// A model picked under an API key with no key stored stops before the CLI starts, and the picked model's default
// is not tried on the subscription instead.
func TestPickedAPIKeyMissingNeverFallsBack(t *testing.T) {
	capState = t.TempDir()
	old, oldLLM := host.KeysFile, llm
	host.KeysFile = filepath.Join(t.TempDir(), "none.json")
	modelVia["claude-sonnet-5-5"], fallbackModel["claude-sonnet-5-5"] = host.BillingAPI, "haiku"
	calls := []string{}
	llm = func(system, user, model string, timeout time.Duration, schema, key string) (any, error) {
		calls = append(calls, model)
		_, err := runExtractor(context.Background(), model, []string{"true"}, "")
		return nil, err
	}
	t.Cleanup(func() {
		host.KeysFile, llm = old, oldLLM
		delete(modelVia, "claude-sonnet-5-5")
		delete(fallbackModel, "claude-sonnet-5-5")
	})
	if _, err := privateModel("system", "user", "claude-sonnet-5-5", time.Second, `{}`, ""); errorCode(err) != "extractor_no_key" || len(calls) != 1 {
		t.Fatal(err, calls)
	}
}

// Any failure of a model picked under an API key (here a provider error) is returned; the default is not run on the subscription.
func TestPickedAPIModelFailureNeverFallsBack(t *testing.T) {
	modelVia["claude-sonnet-5-5"], fallbackModel["claude-sonnet-5-5"] = host.BillingAPI, "haiku"
	calls, oldLLM := []string{}, llm
	llm = func(system, user, model string, timeout time.Duration, schema, key string) (any, error) {
		calls = append(calls, model)
		return nil, runtimeErr("extractor_exit_1")
	}
	t.Cleanup(func() {
		llm = oldLLM
		delete(modelVia, "claude-sonnet-5-5")
		delete(fallbackModel, "claude-sonnet-5-5")
	})
	if _, err := privateModel("system", "user", "claude-sonnet-5-5", time.Second, `{}`, ""); err == nil || len(calls) != 1 {
		t.Fatal(err, calls)
	}
	modelVia["claude-sonnet-5-5"] = host.BillingSubscription
	calls = nil
	if _, _ = privateModel("system", "user", "claude-sonnet-5-5", time.Second, `{}`, ""); len(calls) != 2 || calls[1] != "haiku" {
		t.Fatal("a subscription pick still falls back to its default", calls)
	}
}

func TestExtractorDefaultPicksTheSignedInCLI(t *testing.T) {
	home := t.TempDir()
	oldHome, oldClaude, oldModel := host.Home, host.ClaudeBin, capModel
	t.Cleanup(func() { host.Home, host.ClaudeBin, capModel = oldHome, oldClaude, oldModel })
	host.Home = home
	host.ClaudeBin = filepath.Join(home, "no-claude")
	for _, k := range []string{"OPENAI_API_KEY", "GEMINI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(k, "")
	}
	codex := fakeCLI(t, "codex", "exit 0\n")
	t.Setenv("ARKISM_CODEX_BIN", filepath.Join(codex, "codex"))
	t.Setenv("ARKISM_GEMINI_BIN", filepath.Join(home, "no-gemini"))
	t.Setenv("ARKISM_AGY_BIN", filepath.Join(home, "no-agy"))
	if got := extractorDefault(); got != "haiku" { // codex installed but not signed in: nothing is ready
		t.Fatalf("no login: %q", got)
	}
	if extractorState("codex") != "login_needed" || extractorState("claude") != "missing" {
		t.Fatal(extractorState("codex"), extractorState("claude"))
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := extractorDefault(); got != "codex" {
		t.Fatalf("codex signed in: %q", got)
	}
	capModel = "codex"
	agy := fakeCLI(t, "agy", `[ "$1" = login ] && [ -e "$0.out" ] && exit 1; exit 0`+"\n")
	t.Setenv("ARKISM_AGY_BIN", filepath.Join(agy, "agy"))
	oldState := host.AgentsState
	t.Cleanup(func() { host.AgentsState = oldState })
	host.AgentsState = filepath.Join(home, "state")
	runs := func(pick, via string) string { // the program that extracts, as the app's start card names it
		t.Helper()
		st := ExtractorStatus(func(string, time.Duration) (map[string]any, error) {
			return map[string]any{"providers": map[string]any{"roles": map[string]any{"extract": map[string]any{"model": pick, "via": via}}}}, nil
		})
		out := ""
		for _, k := range []string{"model", "cli", "state"} {
			v, _ := st.Get(k)
			out += str(v) + " "
		}
		return strings.TrimSpace(out)
	}
	const agyModel = "antigravity-gemini-x"
	if got := runs("", ""); got != "codex codex ready" {
		t.Fatal("nothing picked", got)
	}
	if got := runs(agyModel, "subscription"); got != agyModel+" agy ready" {
		t.Fatal("the pick", got)
	}
	host.NoteAgyRefused(true)
	if got := runs(agyModel, "subscription"); got != "codex codex ready" {
		t.Fatal("refused in this place", got)
	}
	host.NoteAgyRefused(false)
	if err := os.WriteFile(filepath.Join(agy, "agy.out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	host.ForgetAgySignIn()
	if got := runs(agyModel, "subscription"); got != "codex codex ready" {
		t.Fatal("signed out: the default answers for it", got)
	}
	if err := os.Remove(filepath.Join(home, ".codex", "auth.json")); err != nil {
		t.Fatal(err)
	}
	if got := runs(agyModel, "subscription"); got != agyModel+" agy login_needed" {
		t.Fatal("neither can: the pick says what to sign in to", got)
	}
	if got := runs("gpt-x", "api"); got != "gpt-x codex ready" {
		t.Fatal("a key needs no login", got)
	}
}

// Antigravity's sign-in file stays behind after a sign-out: only the program's own answer counts.
func TestExtractorStateAsksAntigravity(t *testing.T) {
	home := t.TempDir()
	oldHome, oldState := host.Home, host.AgentsState
	t.Cleanup(func() { host.Home, host.AgentsState = oldHome, oldState })
	host.Home, host.AgentsState = home, filepath.Join(home, "state")
	t.Setenv("ARKISM_AGY_BIN", filepath.Join(home, "no-agy"))
	if got := extractorState("agy"); got != "missing" {
		t.Fatal(got)
	}
	dir := fakeCLI(t, "agy", `[ "$1" = login ] && [ ! -e "$0.in" ] && exit 1; exit 0`+"\n")
	t.Setenv("ARKISM_AGY_BIN", filepath.Join(dir, "agy"))
	token := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
	if err := os.MkdirAll(filepath.Dir(token), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("left over"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := extractorState("agy"); got != "login_needed" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, "agy.in"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	host.ForgetAgySignIn()
	if got := extractorState("agy"); got != "ready" {
		t.Fatal(got)
	}
	// Signed in or not, it never runs by itself: only a person gives it their conversations.
	oldClaude := host.ClaudeBin
	t.Cleanup(func() { host.ClaudeBin = oldClaude })
	host.ClaudeBin = filepath.Join(home, "no-claude")
	for _, k := range []string{"OPENAI_API_KEY", "GEMINI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("ARKISM_CODEX_BIN", filepath.Join(home, "no-codex"))
	gemini := filepath.Join(fakeCLI(t, "gemini", "exit 0\n"), "gemini")
	t.Setenv("ARKISM_GEMINI_BIN", gemini)
	if got := extractorDefault(); got != "haiku" {
		t.Fatal(got)
	}
	t.Setenv("GEMINI_API_KEY", "synthetic")
	if got := extractorDefault(); got != "gemini" {
		t.Fatal(got)
	}
}
