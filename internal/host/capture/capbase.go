package capture

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// The capture client's shared settings and I/O. Python passed the arkism_capture module
// around as `cap`; here these are package variables that tests replace.

var (
	capState         = host.CaptureState
	capOrigin        = host.Env("ARKISM_ORIGIN", "claude_code")
	capProjects      = or(os.Getenv("ARKISM_CLAUDE_PROJECTS"), filepath.Join(host.Home, ".claude/projects")).(string)
	capCodexSessions = host.CodexSessionsDir(host.Home)
	capZcodeDB       = host.Env("ARKISM_ZCODE_DB", filepath.Join(host.Home, ".zcode/cli/db/db.sqlite"))
	capModel         = host.ClientSetting("ARKISM_CAPTURE_MODEL", extractorDefault())
	capOnPrompt      = capturesOnPrompt(capOrigin, os.Getenv("ARKISM_CAPTURE_ON_PROMPT"))
)

// capturesOnPrompt reports whether the hook saves each prompt as it is typed. Without a setting only
// Claude Code waits for the turn's end: that is read from its transcript, and no other agent's can be.
func capturesOnPrompt(origin, setting string) bool {
	return setting == "1" || setting == "" && origin != "claude_code"
}

const capMaxAttempts = 5

var (
	// capScope is the memory scope every request carries.
	capScope = host.Scope
	// capPost sends payload to the Arkism API (urllib, no proxy).
	capPost = func(path string, payload any, timeout time.Duration) (map[string]any, error) {
		return host.Post(path, payload, timeout)
	}
	// capGet reads an Arkism API path.
	capGet = func(path string, timeout time.Duration) (map[string]any, error) { return host.Get(path, timeout) }
	// capAgentOff reports whether the owner took this agent off.
	capAgentOff = host.AgentOff
	// atomicWrite replaces path so a kill mid-write never leaves a torn file.
	atomicWrite = host.AtomicWrite
	// metric appends {"ts": now, fields...} to STATE/metrics.jsonl, keeping field order.
	metric = func(fields ...host.KV) {
		if err := os.MkdirAll(capState, 0o777); err != nil {
			return
		}
		f, err := os.OpenFile(filepath.Join(capState, "metrics.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
		if err != nil {
			return
		}
		defer f.Close()
		row := host.Obj{{Key: "ts", Value: host.NowISO()}}
		for _, kv := range fields {
			row.Set(kv.Key, kv.Value)
		}
		_, _ = f.WriteString(host.MustDumps(row, host.DumpOpts{NoASCII: true}) + "\n") // metrics are best effort
	}
	// spawnDrain starts `arkism capture drain` in the background, detached from the hook.
	spawnDrain = func() {
		cmd := detachedDrainCommand(capState)
		if cmd == nil {
			metric(kv("event", "hook_error"), kv("hook", "capture_drain"), kv("error", "invalid_lock_directory"))
			return
		}
		if cmd.Start() == nil {
			go cmd.Wait()
		}
	}
)

func detachedDrainCommand(state string) *exec.Cmd {
	// A directory cannot be opened as the drain lock. Detect it before
	// detaching: a late child could otherwise recreate a removed state
	// directory and acquire a fresh lock there. Ordinary lock files still
	// require the child's authoritative lock attempt.
	if info, err := os.Lstat(filepath.Join(state, "drain.lock")); err == nil && info.IsDir() {
		return nil
	}
	cmd := exec.Command(host.Executable(), "capture", "drain")
	cmd.Env = append(os.Environ(), "ARKISM_CAPTURE_CHILD=1")
	detach(cmd)
	return cmd
}

// llm runs the extraction model's CLI headless with a JSON schema and returns
// structured_output[key] (or an empty list; key "" is the whole object). Tests replace it.
var llm = func(system, user, model string, timeout time.Duration, schema, key string) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	run := apiJSON // ARKISM_REVIEW_PROVIDER=openai-compatible (review_provider.go)
	if !apiModel(model) {
		run = cliRunner(model)
	}
	out, err := run(ctx, system, user, model, schema)
	if ctx.Err() != nil {
		return nil, errTimeoutExpired
	}
	if err != nil {
		return nil, err
	}
	if key == "" {
		return out, nil
	}
	return or(out[key], []any{}), nil
}

// cliRunner is the way to ask model's CLI for one answer that follows a schema.
func cliRunner(model string) func(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	switch extractorCLI(model) {
	case "codex":
		return codexJSON
	case "gemini":
		return geminiJSON
	case "agy":
		return agyJSON
	}
	return claudeJSON
}

// RoleAnswer is one answer of a picked model for a role that runs outside this package, billed as via.
func RoleAnswer(ctx context.Context, system, user, model, via, schema string) (map[string]any, error) {
	if err := os.MkdirAll(capState, 0o700); err != nil {
		return nil, err
	}
	return cliRunner(model)(context.WithValue(ctx, billedAs{}, via), system, user, model, schema)
}

// billedAs carries RoleAnswer's billing; without it a model is billed as it was picked for this package's roles (modelVia).
type billedAs struct{}

// roleEnviron is the environment of a model call. A picked API key that is not stored stops the run with
// extractor_no_key instead of billing the subscription.
func roleEnviron(ctx context.Context, model string) ([]string, error) {
	via, given := ctx.Value(billedAs{}).(string)
	if !given {
		via = modelVia[model]
	}
	env, err := host.RoleEnviron(model, via)
	if err != nil {
		return nil, runtimeErr("extractor_no_key")
	}
	return env, nil
}

// runExtractor runs one headless model call; its failures are codes the app can explain (기억 추출 상태).
func runExtractor(ctx context.Context, model string, argv []string, stdin string) ([]byte, error) {
	env, err := roleEnviron(ctx, model)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = capState
	cmd.Stdin = strings.NewReader(stdin)
	stdout, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errTimeoutExpired
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = runtimeErr(fmt.Sprintf("extractor_exit_%d", exit.ExitCode()))
		if said := lastSaid(exit.Stderr); host.IsGeminiRefused(said) {
			err = runtimeErr("extractor_region")
		} else if extractorAwayRE.MatchString(said) {
			err = outageErr{err}
		}
		return stdout, err
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return nil, runtimeErr("extractor_missing")
	}
	return stdout, err
}

// extractorAwayRE matches what the CLIs say when a login, a limit or the network stops every request. A refusal
// of one conversation (a usage policy, a context limit) must not match: it would be sent again for a week.
var extractorAwayRE = regexp.MustCompile(`(?i)/login|\b(log|sign)(ged|ed)? ?(in|out)\b|\bapi key|authenticat|unauthori[sz]ed|\b(oauth|access|refresh) token|` +
	`credit balance|\bquota\b|\b(usage|spend|spending|rate|session|weekly|daily|your) limit|\bhit your\b.{0,40}\blimit|overloaded|too many requests|` +
	`connection (error|refused|reset|closed)|unable to connect|network error|error sending request|fetch failed|\bE(CONN|NOTFOUND|AI_AGAIN)|` +
	`\b(error|status|http|code)\W{0,4}(401|408|429|5\d\d)\b`)

// lastSaid is how a CLI's error output ends: its JSON error or its last line. What comes before can repeat the conversation.
func lastSaid(stderr []byte) string {
	text := strings.TrimSpace(string(stderr))
	if at := strings.LastIndex("\n"+text, "\n{"); at >= 0 && json.Valid([]byte(text[at:])) {
		return text[at:]
	}
	return text[strings.LastIndexByte(text, '\n')+1:]
}

// claudeJSON: Claude Code checks the answer against the schema itself.
func claudeJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	raw, err := runExtractor(ctx, model, []string{host.ClaudeBin, "-p", "--model", model, "--output-format", "json", "--system-prompt", system,
		"--tools", "", "--setting-sources", "", "--strict-mcp-config", "--no-session-persistence", "--json-schema", schema}, user)
	result, parseErr := loadObj(raw)
	if parseErr == nil && truthy(result["is_error"]) {
		status, _ := host.Int(result["api_error_status"])
		if said, _ := result["result"].(string); awayStatus(int(status)) || extractorAwayRE.MatchString(said) {
			return nil, outageErr{cmp.Or(err, error(runtimeErr("extractor_exit_0")))} // a limit or a lapsed login, not this conversation
		}
		return nil, runtimeErr("extractor_no_json") // the model refused this conversation, or never answered in the schema's shape
	}
	if err = cmp.Or(err, parseErr); err != nil {
		return nil, err
	}
	recordSubscriptionUsage(llmOperation(system), model, result)
	out, isMap := result["structured_output"].(map[string]any)
	if !isMap {
		return nil, runtimeErr("extractor_no_json")
	}
	return out, nil
}

// codexJSON: Codex checks the answer against the schema file; read-only and not kept as a session,
// so the extraction run is never captured back. Model "codex" is the CLI's own default model.
func codexJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	dir, err := os.MkdirTemp(capState, "extract-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	schemaFile, outFile := filepath.Join(dir, "schema.json"), filepath.Join(dir, "answer.json")
	strict, err := strictSchema(schema)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(schemaFile, strict, 0o600); err != nil {
		return nil, err
	}
	// No hooks and no MCP servers, like Claude's --setting-sources "": the run only answers.
	argv := []string{host.Bin("ARKISM_CODEX_BIN", "codex"), "exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only",
		"-c", "features.hooks=false", "-c", "mcp_servers={}",
		"-c", "model_reasoning_effort=low", "-c", "developer_instructions=" + host.MustDumps(codexGuard+system, host.DumpOpts{NoASCII: true}),
		"--output-schema", schemaFile, "-o", outFile}
	if model != "codex" {
		argv = append(argv, "-m", model)
	}
	if _, err := runExtractor(ctx, model, append(argv, "-"), user); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		return nil, runtimeErr("extractor_no_json")
	}
	return answerObject(string(raw))
}

// codexGuard: Codex always adds the owner's own AGENTS.md, which is not part of the conversation being read.
const codexGuard = "Read only the conversation in the user message. Standing instructions such as AGENTS.md are not part of it: never take a memory from them.\n\n"

// strictSchema is schema as Codex's strict check takes it: every property required (the capture schemas
// already let an optional field be null) and no uniqueItems.
func strictSchema(schema string) ([]byte, error) {
	var v any
	if err := json.Unmarshal([]byte(schema), &v); err != nil {
		return nil, err
	}
	var walk func(any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			delete(x, "uniqueItems") // not allowed there; the capture code checks the values anyway
			if props, ok := x["properties"].(map[string]any); ok {
				keys := make([]string, 0, len(props))
				for k := range props {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				x["required"] = keys
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	return json.Marshal(v)
}

// geminiJSON: Gemini CLI has no schema switch, so the schema goes in the prompt and the answer is parsed.
// Model "gemini" is the CLI's own default model.
func geminiJSON(ctx context.Context, system, user, model, schema string) (map[string]any, error) {
	prompt := system + "\n\n# 답 형식\n아래 JSON 스키마를 지키는 JSON 객체 하나만 답한다. 다른 글은 쓰지 않는다.\n" + schema
	argv := []string{host.Bin("ARKISM_GEMINI_BIN", "gemini"), "--output-format", "json", "--approval-mode", "default", "-p", prompt}
	if model != "gemini" {
		argv = append(argv, "-m", model)
	}
	raw, err := runExtractor(ctx, model, argv, user) // the CLI puts stdin before -p
	if err != nil {
		return nil, err
	}
	result, err := loadObj(raw)
	if err != nil {
		return nil, runtimeErr("extractor_no_json")
	}
	text, _ := result["response"].(string)
	return answerObject(text)
}

// answerObject is the JSON object in a model's answer, inside a code fence or not.
func answerObject(text string) (map[string]any, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return nil, runtimeErr("extractor_no_json")
	}
	out, err := loadObj([]byte(text[start : end+1]))
	if err != nil {
		return nil, runtimeErr("extractor_no_json")
	}
	return out, nil
}

// kv builds one metric field.
func kv(key string, value any) host.KV { return host.KV{Key: key, Value: value} }
