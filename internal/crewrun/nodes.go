package crewrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/FelixBaek/arkism/internal/flowresult"
	"github.com/FelixBaek/arkism/internal/host/crew/keystore"
	"github.com/FelixBaek/arkism/internal/procgroup"
	"github.com/FelixBaek/arkism/internal/receiptchain"
	"io"
	"maps"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Node config keys (all values are strings). Templates may use {{input}} (the
// node input: a string as is, anything else as JSON) and {{in.a.b}} (one value
// of the input by path).
//
//	start, schedule, webhook  pass the trigger input through.
//	ai         An agent CLI working with its tools: model (default the workflow's, then the engine's), fallback_model
//	           (default the workflow's; does the step when the model fails), effort
//	           (default medium), persona (persona record id), instructions, goal (template, default "{{input}}"),
//	           fence, done, cwd (template), timeout (default 20m), retries (0-3), access (read: look only;
//	           write, the default: edit files inside cwd, which it then needs; full: the CLI's no-limits mode).
//	           A step that may write is not started again, by retries or on the fallback model, once its tool has
//	           started: it fails with effect_unknown. So does a read step that was seen to call a tool which its
//	           owner connected to the CLI (MCP).
//	           Runs RUNNER run-node --json with {model, effort, instructions, task, cwd, access, timeout_s, once, skills} on stdin and reads {ok, output,
//	           model, effort, cli, duration_ms, error}; ok=false fails the node. Output {output, model, effort,
//	           cli, duration_ms}. With two or more port names on its outgoing edges (back edges too) the
//	           task asks for a last "ROUTE: <port>" line, which picks the port and leaves the output.
//	           collab=on: workers (JSON [{name, model, instructions}]), max_workers (1-16, default 5),
//	           concurrency (1-16, default 3): a one-shot plan splits the goal, workers run it, and a last
//	           call sums up (and routes); output {output, workers: [{worker, task, ok, output}]}.
//	ai_once    One question, one answer: model, effort, prompt (template), persona, instructions,
//	           timeout (default 5m); routes like ai. Always runs with access read.
//	subflow    workflow (handle), task (template, default "{{input}}"). Runs that workflow here with input
//	           {"request": task}, at most three levels deep; output is its summary. A wait inside fails it, so the
//	           step asks before it starts when an expert in there has reached a money limit.
//	code       lang (sh|go), code. A temp dir, 30 s, only PATH and HOME in the environment (go also
//	           GOTOOLCHAIN=local), input JSON on stdin, stdout as output (JSON if it parses, else text).
//	           sh runs "sh main.sh"; go runs "go run main.go" (a full package main). ARKISM_CREW_SANDBOX
//	           (e.g. "bwrap --ro-bind / / --dev /dev --bind {dir} {dir} --unshare-net") is put in front.
//	           An output object with a bool "ok" takes port "pass" or "fail"; without an "ok" it takes a "pass" line.
//	http       method (default GET, POST when body is set), url, headers ("Name: value" lines), body
//	           (templates; in a JSON body write a text as "{{in.output}}": it arrives as it is, because its
//	           quotes, line breaks and backslashes are escaped here), key (id or name in provider-keys.json,
//	           sent as Authorization: Bearer), timeout.
//	           Response ≤ 1 MB; JSON if it parses, else text; status ≥ 400 fails.
//	github     args (JSON list or space-separated, each a template), repo_dir. Runs gh with no shell, 2 min.
//	approval   question (template). Waits until a person decides (POST /v1/crew/runs/{id}/decision);
//	           port "approve" or "reject"; output {approved, note}. After an approval the next step gets what
//	           the approval itself got ({{in}}), with {{in.approved}} and {{in.note}} unless that has fields of
//	           these names; after a refusal only those two. An AI step that gets it without a placeholder of its
//	           author's (taskText) also gets the note.
//	condition  expr (see EvalCondition). Port "yes" or "no"; output is the input.
//	merge      output is an object keyed by source node id.
//	loop       path (to a list in the input; empty means the input itself), concurrency (1-16, default 1).
//	           Runs the one node directly after it once per item (ai, ai_once, code, http, github, notify or
//	           only); that node and the loop both output the list of results. Only the
//	           immediate next node repeats. An expert's money limit is checked before each item: the run then
//	           waits with the results so far, and goes on with the other items after a yes.
//	wait       duration (Go duration, ≤ 30 days). The run waits (kind wait) and resumes after resume_at,
//	           also across engine restarts; output is the input.
//	notify     channel (telegram|slack|email), to (destination name in notify.json, default "default"),
//	           message (template, default the input as text).
//	end        summary or message (template, default the input as text). A text without a placeholder is put before
//	           the text of the input, but not JSON and not in a run called by a subflow step. Finishes the run as
//	           succeeded.
//
// Every node may set access=read to run alongside other ready read nodes.
//
// A run ends as succeeded at an end step or when nothing is left to run. It ends as stopped, with the reason, when a
// refused approval, a failed check ({"ok": false}) or a step that chooses no port has no line to go on (deadEnd).
//
// Shared state: any template (not code, expr or control keys) may also read {{trigger}} / {{trigger.a.b}} (the run's
// input) and {{nodes.<id>}} / {{nodes.<id>.a.b}} (a finished node's output), not
// only what the incoming edges hand over. A node not done yet reads as empty. In an AI or expert step only goal,
// prompt and cwd are templates: text from outside never picks a model, a skill or the instructions.
func (e *Engine) execute(ctx context.Context, x *runExec, n Node, input any) (res result, err error) {
	defer func() {
		if err == nil && x.item.Crew.Research != nil {
			err = researchOutputSize(res.out)
		}
	}()
	if err := x.researchApproval(n); err != nil {
		return result{}, err
	}
	if out, ok := x.fake(n, input); ok {
		res := result{out: out}
		switch n.Type {
		case "ai", "ai_once", "expert":
			res.port = x.firstLine(n.ID)
		case "code":
			res.port = x.codePort(n.ID, out)
		}
		return res, nil
	}
	if x.flow != nil && flowChildNode(n) {
		return x.runFlowChild(ctx, n, input)
	}
	return e.executeNode(ctx, x, n, input)
}

func (e *Engine) executeNode(ctx context.Context, x *runExec, n Node, input any) (result, error) {
	c := x.shared(n.Config)
	switch n.Type {
	case "start", "schedule", "webhook":
		return result{out: input}, nil
	case "ai", "ai_once":
		return e.runAI(ctx, x, n, input)
	case "subflow":
		n.Config = c
		if wait := x.askBudget(ctx, n, aiSpec{}); wait != nil {
			return result{wait: wait}, nil
		}
		out, err := e.runSubflow(x.passMoneyYes(ctx), c, input)
		return result{out: out}, err
	case "expert":
		return e.runExpert(ctx, x, n, input)
	case "team":
		out, err := e.runTeam(ctx, c, input)
		return result{out: out}, err
	case "n8n":
		out, err := e.runN8N(ctx, c, input)
		return result{out: out}, err
	case "code":
		out, err := e.runCode(ctx, c, input)
		return result{out: out, port: x.codePort(n.ID, out)}, err
	case "http":
		out, err := e.runHTTP(ctx, x, c, input)
		return result{out: out}, err
	case "github":
		out, err := e.runGitHub(ctx, c, input)
		return result{out: out}, err
	case "approval":
		q := cmp.Or(c["question"], n.Title, "계속할까요?")
		return result{wait: &Waiting{Kind: "approval", Question: clip(render(q, input), 2000)}}, nil
	case "condition":
		return runCondition(c, input)
	case "merge":
		return result{out: input}, nil
	case "loop":
		return e.runLoop(ctx, x, n, input)
	case "wait":
		return e.runWait(c, input)
	case "notify":
		if x.flow != nil {
			return x.runFlowNotify(ctx, n, input)
		}
		out, err := e.notify(ctx, c, input)
		return result{out: out}, err
	case "end":
		return x.end(ctx, n, input), nil
	}
	return result{}, failf("unknown_node", "node type %q", n.Type)
}

// codePort routes a code step's {ok: bool} output to pass or fail. A script that says no ok and did not fail takes its
// pass line.
func (x *runExec) codePort(id string, out any) string {
	m, _ := out.(map[string]any)
	switch ok, said := m["ok"]; {
	case ok == true:
		return "pass"
	case ok == false:
		return "fail"
	case !said && slices.Contains(x.ports(id), "pass"):
		return "pass"
	}
	return ""
}

func runCondition(c map[string]string, input any) (result, error) {
	ok, err := EvalCondition(c["expr"], input)
	if err != nil {
		return result{}, failf("bad_expr", "%v", err)
	}
	port := "no"
	if ok {
		port = "yes"
	}
	return result{out: input, port: port}, nil
}

func (e *Engine) runWait(c map[string]string, input any) (result, error) {
	d, err := time.ParseDuration(c["duration"])
	if err != nil || d > 30*24*time.Hour {
		return result{}, failf("bad_config", "duration must be a Go duration up to 720h")
	}
	if d <= 0 {
		return result{out: input}, nil
	}
	at := e.now().UTC().Add(d).Truncate(time.Millisecond)
	return result{wait: &Waiting{Kind: "wait", ResumeAt: &at}}, nil
}

// fake: a test run (시험 실행) does not run steps that reach outside: AI,
// code that may write, HTTP, GitHub, notify and subflows hand back a
// stand-in output and a wait does not wait. Branches, loops, merges,
// approvals and shared state run as usual.
func (x *runExec) fake(n Node, input any) (any, bool) {
	if x == nil || x.run.State.Trigger != "test" {
		return nil, false
	}
	switch n.Type {
	case "code":
		if n.Config["access"] == "read" {
			return nil, false
		}
	case "ai", "ai_once", "expert", "team", "n8n", "http", "github", "notify", "subflow":
	case "wait":
		return input, true
	default:
		return nil, false
	}
	return map[string]any{"test": true, "step": cmp.Or(n.Title, n.ID), "type": n.Type, "input": input}, true
}

var sharedRe = regexp.MustCompile(`\{\{\s*((?:nodes|trigger)(?:\.[^}\s]+)?)\s*\}\}`)

// sharedSkip are the config keys shared state never fills: the condition reads only
// its input, and code or control keys must not take text from outside (a trigger
// body pasted into a sh script runs as code; code reads its input on stdin).
// An HTTP body is filled where its quotes are known (fillBody).
var sharedSkip = map[string]bool{"expr": true, "code": true, "lang": true, "access": true, "key": true, "timeout": true, "body": true}

// shared fills {{trigger…}} and {{nodes.<id>…}} in every config value but sharedSkip.
func (x *runExec) shared(c map[string]string) map[string]string {
	if x == nil {
		return c
	}
	var out map[string]string
	for k, v := range c {
		if sharedSkip[k] || !sharedRe.MatchString(v) {
			continue
		}
		if out == nil {
			out = maps.Clone(c)
		}
		out[k] = sharedRe.ReplaceAllStringFunc(v, func(m string) string {
			return x.sharedText(sharedRe.FindStringSubmatch(m)[1])
		})
	}
	if out == nil {
		return c
	}
	return out
}

// sharedText is one shared value as text: trigger… is the run's input, nodes.<id>… a finished node's output.
func (x *runExec) sharedText(name string) string {
	path := splitPath(name)
	x.mu.Lock()
	defer x.mu.Unlock()
	if path[0] == "trigger" {
		return textOf(walkPath(x.given(), path[1:]))
	}
	if len(path) < 2 {
		return ""
	}
	st := x.state(path[1])
	if st == nil || st.Status != "done" {
		return ""
	}
	return textOf(walkPath(decodeStored(st.Output), path[2:]))
}

// fill is shared and render in one pass over a template, so a value from outside that looks like a placeholder
// itself stays text.
func (x *runExec) fill(tpl string, input any) string {
	return fillRe.ReplaceAllStringFunc(tpl, func(m string) string {
		if sharedRe.MatchString(m) {
			return x.sharedText(sharedRe.FindStringSubmatch(m)[1])
		}
		return render(m, input)
	})
}

// fillBody is fill for an HTTP body. In a body that is JSON, a value between quotes is escaped, so that it arrives as it
// is; every other value goes in unchanged.
func (x *runExec) fillBody(tpl string, input any) string {
	var body, empty strings.Builder // empty: the template without the values
	quoted, end := false, 0
	for _, at := range fillRe.FindAllStringIndex(tpl, -1) {
		text, value, none := tpl[end:at[0]], x.fill(tpl[at[0]:at[1]], input), "0"
		for i := 0; i < len(text); i++ {
			if quoted && text[i] == '\\' {
				i++
			} else if text[i] == '"' {
				quoted = !quoted
			}
		}
		if quoted {
			value, none = quotable(value), ""
		}
		body.WriteString(text + value)
		empty.WriteString(text + none)
		end = at[1]
	}
	if !json.Valid([]byte(empty.String() + tpl[end:])) {
		return x.fill(tpl, input)
	}
	return body.String() + tpl[end:]
}

// quotable is a text as it stands between quotes in JSON.
func quotable(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

var tmplRe = regexp.MustCompile(`\{\{\s*(input|in(?:\.[^}\s]+)?)\s*\}\}`)
var fillRe = regexp.MustCompile(sharedRe.String() + "|" + tmplRe.String())

func render(tpl string, input any) string {
	return tmplRe.ReplaceAllStringFunc(tpl, func(m string) string {
		name := tmplRe.FindStringSubmatch(m)[1]
		if name == "input" || name == "in" {
			return textOf(input)
		}
		return textOf(lookupPath(input, splitPath(name)))
	})
}

// taskText fills a step's goal: written in plain words with no {{input}}, the previous step's result is added after it,
// so nobody has to place variables by hand. What a person wrote when approving that result follows it.
func (x *runExec) taskText(tpl string, input any) string {
	prev, note := textOf(input), ""
	if a, ok := input.(approvedInput); ok && textOf(a.said["note"]) != "" {
		note = "\n\nNote from the person who approved it:\n" + textOf(a.said["note"])
	}
	if own := strings.TrimSpace(tpl); own == "" || own == "{{input}}" { // the editor's default
		return prev + note
	}
	task := x.fill(tpl, input)
	if prev = strings.TrimSpace(prev); prev != "" && !tmplRe.MatchString(tpl) {
		task += "\n\nInput from the previous step:\n" + prev + note
	}
	return task
}

// end finishes the run. The step's output is the run's whole result, because its summary may be cut; an @ run reads its
// result from the step's input.
func (x *runExec) end(ctx context.Context, n Node, input any) result {
	depth, _ := ctx.Value(depthKey{}).(int)
	called := depth > 0 || x.run.State.ParentID != "" // by a subflow step: $name, @name
	out, text := input, x.endText(n, input, called)
	if x.flow == nil && text != summaryOf(input) {
		out = text
	}
	return result{out: out, end: true, summary: text}
}

// endText is what the run says at its end: the last result, or the step's text with its values filled in. A text in
// plain words stands before the last result, so that a report is never lost to the words around it. It stays alone when
// a program reads it: a JSON value, and the answer to a workflow that called this one, whose condition can only compare
// the whole text.
func (x *runExec) endText(n Node, input any, called bool) string {
	tpl := cmp.Or(n.Config["summary"], n.Config["message"]) // the editor saves "message"
	switch {
	case strings.TrimSpace(tpl) == "":
		return summaryOf(input)
	case fillRe.MatchString(tpl):
		return x.fill(tpl, input)
	case json.Valid([]byte(tpl)), called:
		return tpl
	}
	return joinText(tpl, x.readable(input))
}

// readable is what a person can read in a step's result: a text, an AI step's output or a meeting's summary, also of
// a loop's rounds and of several steps by their ids. "" for other data, such as a notice's {"sent": true}.
func (x *runExec) readable(v any) string {
	var parts []string
	switch v := approvedValue(v).(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			parts = append(parts, x.readable(item))
		}
	case map[string]any:
		for _, k := range []string{"output", "summary"} {
			if s, ok := v[k].(string); ok {
				return s
			}
		}
		for _, id := range slices.Sorted(maps.Keys(v)) {
			if _, step := x.nodes[id]; !step {
				return ""
			}
			parts = append(parts, x.readable(v[id]))
		}
	}
	return joinText(parts...)
}

func durationOr(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

func parseOutput(b []byte) any {
	t := bytes.TrimSpace(b)
	var v any
	if len(t) > 0 && json.Unmarshal(t, &v) == nil {
		return v
	}
	return string(t)
}

// capped keeps the first n bytes and drops the rest.
type capped struct {
	buf bytes.Buffer
	n   int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.n - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

type cmdSpec struct {
	args    []string
	dir     string
	env     []string
	stdin   []byte
	timeout time.Duration
}

// runCmd runs a command without a shell, in its own process group so a
// timeout kills its children too. stdout ≤ 1 MB; stderr only feeds a short
// error message.
func runCmd(ctx context.Context, s cmdSpec) ([]byte, error) {
	if len(s.args) == 0 {
		return nil, failf("bad_config", "no command")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.args[0], s.args[1:]...)
	cmd.Dir, cmd.Env = s.dir, s.env
	procgroup.Set(cmd)
	if s.stdin != nil {
		cmd.Stdin = bytes.NewReader(s.stdin)
	}
	out, errb := &capped{n: 1 << 20}, &capped{n: 4096}
	cmd.Stdout, cmd.Stderr = out, errb
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return out.buf.Bytes(), failf("timeout", "stopped after %s", s.timeout)
	case context.Canceled:
		return out.buf.Bytes(), context.Canceled
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.buf.Bytes(), failf("exit", "exit %d: %s", ee.ExitCode(), clip(strings.TrimSpace(errb.buf.String()), 200))
		}
		return out.buf.Bytes(), failf("exec", "%s could not start", filepath.Base(s.args[0]))
	}
	return out.buf.Bytes(), nil
}

// aiSpec is what RUNNER run-node reads on stdin.
type aiSpec struct {
	ReceiptChain *receiptchain.TransportRequest `json:"receipt_chain,omitempty"`
	Model        string                         `json:"model"`
	Effort       string                         `json:"effort"`
	Instructions string                         `json:"instructions"`
	Task         string                         `json:"task"`
	CWD          string                         `json:"cwd,omitempty"`
	Access       string                         `json:"access,omitempty"`
	TimeoutS     int                            `json:"timeout_s"`
	Once         bool                           `json:"once"`
	Research     bool                           `json:"research,omitempty"` // compact fallback only; saved multi-model research keeps its own calls
	Skills       []string                       `json:"skills,omitempty"`   // hub skill ids the runner puts into the instructions
	// Origin says what the call works for, so usage and money limits count it: kind, workflow_id, run_id, node_id,
	// agent_id and trigger for a run's step; kind, meeting_id, team_id, agent_id and trigger for a meeting's turn.
	Origin map[string]string `json:"origin,omitempty"`
	// Backend sends the step to that agent-runner connection instead of a local CLI; Run then names the step
	// (kind, id, key, workflow_id, step_id, expert_id). key stays the same when an interrupted step is resumed.
	Backend     string                       `json:"backend,omitempty"`
	Run         map[string]string            `json:"run,omitempty"`
	Observation *ObservationTransportRequest `json:"observation,omitempty"`
}

// aiUsage is run-node's estimated token use of one call.
type aiUsage struct {
	InputTokens  int64    `json:"input_tokens"`
	OutputTokens int64    `json:"output_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	Estimated    bool     `json:"estimated"`
}

// tokens is the call's input + output tokens, 0 when the runner did not say.
func (a aiAnswer) tokens() int64 {
	if a.Usage == nil {
		return 0
	}
	return a.Usage.InputTokens + a.Usage.OutputTokens
}

type aiAnswer struct {
	OK        bool             `json:"ok"`
	Output    string           `json:"output"`
	Model     string           `json:"model"`
	Effort    string           `json:"effort"`
	CLI       string           `json:"cli"`
	Ms        int64            `json:"duration_ms"`
	Error     string           `json:"error"`
	Usage     *aiUsage         `json:"usage,omitempty"`
	Rules     string           `json:"rules,omitempty"` // short sha256 of the shared record rules the runner added
	Routed    *aiRouteBoundary `json:"routed,omitempty"`
	Stopped   string           `json:"stopped,omitempty"`
	ToolUsage *aiToolUsage     `json:"tool_usage,omitempty"`
	// Backend is the agent-runner trace when the step ran on a connection, failed or not.
	Backend            map[string]any `json:"backend,omitempty"`
	observationID      string
	observationCallKey string
	observationUsage   *UsageObservation
}

type aiRouteBoundary struct {
	Stopped string `json:"stopped"`
}

// The runner owns side-effect and shared-budget boundaries. Retrying a failed
// node or switching its model must not bypass its terminal decision.
func terminalAIAnswer(answer aiAnswer) bool {
	if answer.Error == "tool_call_limit_exceeded" || answer.Error == "tool_call_limit_reached" || answer.Error == "tool_call_count_unknown" {
		return true
	}
	if terminalAIStop(answer.Stopped) {
		return true
	}
	if answer.Routed == nil {
		return false
	}
	return terminalAIStop(answer.Routed.Stopped)
}

func terminalAIStop(stop string) bool {
	switch stop {
	case "effect_unknown", "response_started", "budget_spent", "tool_call_limit_exceeded", "tool_call_limit_reached", "tool_call_count_unknown":
		return true
	}
	return false
}

var traceLabel = regexp.MustCompile(`^[A-Za-z0-9._:@/ -]{1,128}$`)

// runTrace keeps what the run record may hold of a host runner's trace: the server's trace fields, names and ids only.
// A value that is not a short label is dropped rather than failing the run's save.
func runTrace(t map[string]any) map[string]any {
	if t == nil {
		return nil
	}
	out := map[string]any{"fallback": false}
	for _, k := range []string{"backend", "task_id", "state", "requested_model", "model", "usage"} {
		if v, ok := t[k].(string); ok && traceLabel.MatchString(v) {
			out[k] = v
		}
	}
	for _, k := range []string{"not_applied", "context"} {
		l, _ := t[k].([]any)
		var keep []string
		for _, v := range l {
			if s, ok := v.(string); ok && traceLabel.MatchString(s) && len(keep) < 16 {
				keep = append(keep, s)
			}
		}
		if keep != nil {
			out[k] = keep
		}
	}
	if out["backend"] == nil {
		return nil
	}
	return out
}

// callAI runs one AI step, again up to retries times when it fails. The
// runner stops its CLI (and the CLI's children) a little before we would
// stop the runner, so nothing keeps working after the node failed.
func (e *Engine) callAI(ctx context.Context, s aiSpec, limit time.Duration, retries int) (aiAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ctx, tools := withAIToolBudget(ctx)
	s.TimeoutS = max(1, int((limit-5*time.Second)/time.Second))
	var err error
	var last aiAnswer
	for try := 0; try <= retries && ctx.Err() == nil; try++ {
		if tools.observed >= ToolCallLimit {
			return tools.exhausted(s.Model)
		}
		var res aiAnswer
		attemptCtx := observationAnswerParent(ctx, last, false)
		res, err = e.budgetedAIContext(attemptCtx, s, try, func(callCtx context.Context) (aiAnswer, error) {
			left := limit
			if deadline, ok := callCtx.Deadline(); ok {
				left = min(left, time.Until(deadline))
			}
			// CLI timeouts are whole seconds; keep the first attempt's existing
			// allocation while the parent context enforces the exact deadline.
			s.TimeoutS = max(1, int((left-5*time.Second+time.Second-1)/time.Second))
			return e.callAIOnce(callCtx, s, left)
		})
		err = tools.consume(&res, err)
		last = res
		if err == nil || res.Backend != nil || flowCallControl(err) || terminalAIAnswer(res) {
			return res, err // an external task or denied dispatch is never retried
		}
	}
	if ctx.Err() != nil {
		return tools.answerOnly(last), ctx.Err()
	}
	return tools.answerOnly(last), err
}

func (e *Engine) callAIOnce(ctx context.Context, s aiSpec, limit time.Duration) (aiAnswer, error) {
	s.Observation = nil
	if request, ok := ctx.Value(observationRequestKey{}).(ObservationTransportRequest); ok && AttemptObserverEnabled(ctx) {
		s.Observation = &request
	}
	chainCall := beginReceiptChainAI(ctx, &s)
	in, _ := json.Marshal(s)
	chainCall.input(in)
	args := append(append([]string{}, e.Runner...), "run-node", "--json")
	out, err := runCmd(ctx, cmdSpec{args: args, env: os.Environ(), stdin: in, timeout: limit})
	chainCall.finish(out, err)
	var res aiAnswer
	if json.Unmarshal(bytes.TrimSpace(out), &res) != nil {
		if err == nil {
			err = failf("ai_output", "실행기가 JSON으로 답하지 않았어요")
		}
		var ne *nodeError
		if !s.Once && s.Access != "read" && errors.As(err, &ne) && ne.code != "exec" {
			return aiAnswer{Stopped: "effect_unknown"}, effectUnknown(errText(err))
		}
		return res, err
	}
	res.Backend = runTrace(res.Backend)
	if AttemptObserverEnabled(ctx) {
		var fields map[string]json.RawMessage
		if json.Unmarshal(bytes.TrimSpace(out), &fields) == nil && fields["usage_observation"] != nil {
			if usage, decodeErr := DecodeUsageObservation(fields["usage_observation"]); decodeErr == nil {
				res.observationUsage = &usage
			} else {
				MarkAttemptObservationIncomplete(ctx, "usage_invalid")
			}
		}
	}
	if !res.OK {
		if res.Stopped == "effect_unknown" || res.Routed != nil && res.Routed.Stopped == "effect_unknown" {
			return res, effectUnknown(res.Error)
		}
		return res, failf("ai_failed", "%s", clip(res.Error, 300))
	}
	return res, nil
}

// effectUnknown is the end of a step whose tool had started and gave no answer: nobody can tell what it changed, and
// it may even be at work still.
func effectUnknown(reason string) error {
	return failf("effect_unknown", "이 단계가 답 없이 끝났어요. 이미 바꾼 것이 있을 수 있어 다시 하지 않았어요. 확인한 뒤 다시 실행해 주세요 (%s)", clip(reason, 300))
}

func intIn(s string, lo, hi, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return max(lo, min(n, hi))
}

func joinText(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "\n\n")
}

// instructions: the persona's text, the node's own, its fence and done rule.
func (e *Engine) instructions(ctx context.Context, c map[string]string) (string, error) {
	persona := ""
	if id := strings.TrimSpace(c["persona"]); id != "" {
		it, ok := e.roleItem(ctx, id)
		if !ok || it.Crew.Type != "persona" {
			return "", failf("bad_config", "페르소나 %s를 찾지 못했어요", id)
		}
		persona = it.Crew.Instructions
	}
	fence, done := "", ""
	if f := strings.TrimSpace(c["fence"]); f != "" {
		fence = "울타리: " + f
	}
	if d := strings.TrimSpace(c["done"]); d != "" {
		done = "완료 기준: " + d
	}
	return joinText(persona, c["instructions"], fence, done), nil
}

// ports are the distinct port names on a node's outgoing edges, back edges too.
func (x *runExec) ports(id string) []string {
	var out []string
	for _, ed := range append(append([]Edge{}, x.out[id]...), x.back[id]...) {
		if ed.Port != "" && !slices.Contains(out, ed.Port) {
			out = append(out, ed.Port)
		}
	}
	return out
}

// firstLine is the port an AI step takes when it has no choice to make or its choice cannot be read: that of its first
// line. One named line beside a plain one is no choice, and only the plain one is followed.
func (x *runExec) firstLine(id string) string {
	lines := x.out[id]
	if len(lines) == 0 || len(x.ports(id)) < 2 && slices.ContainsFunc(lines, func(e Edge) bool { return e.Port == "" }) {
		return ""
	}
	return lines[0].Port
}

// routeAsk is what an AI step's task ends with when it must pick a port.
func routeAsk(ports []string) string {
	if len(ports) < 2 {
		return ""
	}
	return "\n\n마지막 줄에 `ROUTE: <이름>` 으로 다음 중 하나를 골라 적어: " + strings.Join(ports, ", ")
}

// routePick takes the answer's last "ROUTE:" line out and returns the rest
// and the port it names; a missing or unknown name takes def, and the note says so.
func routePick(answer string, ports []string, def string) (text, port, note string) {
	if len(ports) < 2 {
		return answer, def, ""
	}
	note = fmt.Sprintf("고른 갈래를 읽지 못해 첫 갈래(%s)로 갔어요", cmp.Or(def, "항상"))
	lines := strings.Split(answer, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		name, ok := strings.CutPrefix(strings.Trim(strings.TrimSpace(lines[i]), "*_`"), "ROUTE:")
		if !ok {
			continue
		}
		rest := strings.TrimSpace(strings.Join(append(lines[:i:i], lines[i+1:]...), "\n"))
		if name = strings.Trim(strings.TrimSpace(name), "*_`'\"<>"); slices.Contains(ports, name) {
			return rest, name, ""
		}
		return rest, def, note
	}
	return answer, def, note
}

func (e *Engine) runAI(ctx context.Context, x *runExec, n Node, input any) (result, error) {
	c := x.aiConfig(ctx, n.Config)
	instr, err := e.instructions(ctx, c)
	if err != nil {
		return result{}, err
	}
	s := aiSpec{Model: cmp.Or(c["model"], x.item.Crew.Model, e.DefaultModel), Effort: cmp.Or(c["effort"], "medium"), Instructions: instr,
		CWD: expandHome(x.fill(c["cwd"], input)), Access: c["access"], Once: n.Type == "ai_once", Research: c["validator"] == "research-v1", Skills: skillList(c["skills"])}
	if err := checkFlowAI(ctx, s, c["backend"]); err != nil {
		return result{}, err
	}
	limit := durationOr(c["timeout"], 20*time.Minute)
	s.Task = x.taskText(c["goal"], input)
	if s.Once {
		limit, s.Task = durationOr(c["timeout"], 5*time.Minute), x.taskText(c["prompt"], input)
	}
	retries := intIn(c["retries"], 0, 3, 0)
	ports, def := x.ports(n.ID), x.firstLine(n.ID)
	if b := backendName(c["backend"]); b != "" {
		if c["collab"] == "on" || retries > 0 {
			// one step is one external task: workers or retries would start more of them under one key
			return result{}, failf("bad_config", "외부 연결(%s)로 도는 단계는 함께 일하기·다시 시도를 쓸 수 없어요", b)
		}
		s.Backend, s.Model = b, cmp.Or(c["model"], x.item.Crew.Model) // the default is a model of the local tools: a connection runs its own
		item, _ := ctx.Value(loopItemKey{}).(string)
		s.Run = map[string]string{"kind": "workflow", "id": x.run.ID, "key": fmt.Sprintf("%s/%s/%d%s", x.run.ID, n.ID, x.state(n.ID).Runs, item),
			"workflow_id": x.item.ID, "step_id": n.ID, "expert_id": c["expert"]}
	}
	s.Origin = x.origin(ctx, n)
	if wait := x.askBudget(ctx, n, s); wait != nil {
		return result{wait: wait}, nil
	}
	fallback := cmp.Or(c["fallback_model"], x.item.Crew.FallbackModel)
	if !s.Once && c["collab"] == "on" {
		return e.runCollab(ctx, c, s, fallback, limit, retries, ports, def)
	}
	s.Task += routeAsk(ports)
	res, err := e.callWithFallback(ctx, s, fallback, limit, retries)
	if err != nil {
		return result{trace: res.Backend}, err
	}
	text, port, note := routePick(res.Output, ports, def)
	if c["validator"] == "research-v1" {
		if _, err := flowresult.ValidateResearch(text); err != nil {
			return result{}, failf("research_validation", "조사 결과의 본문과 실제 출처가 필요해요. 검색 도구 연결과 결과를 확인해 주세요")
		}
	}
	out := map[string]any{"output": text, "model": res.Model, "effort": res.Effort, "cli": res.CLI, "duration_ms": res.Ms}
	if c["validator"] == "research-report-v1" {
		var verdict researchVerdict
		port, verdict, err = researchRoute(text, c, ports)
		if err != nil {
			return result{}, err
		}
		out["research_verdict"], note = verdict, ""
	}
	if res.Rules != "" {
		out["rules"] = res.Rules
	}
	if c["validator"] == "research-v1" || c["validator"] == "research-report-v1" {
		if err := researchOutputSize(out); err != nil {
			return result{}, err
		}
	}
	return result{out: out, port: port, note: note, tokens: res.tokens(), cost: res.cost(), trace: res.Backend}, nil
}

type collabWorker struct {
	skills       []string
	Expert       string `json:"expert,omitempty"` // a saved expert: its model and instructions are the defaults
	Name         string `json:"name"`
	Model        string `json:"model"`
	Instructions string `json:"instructions"`
}

type collabResult struct {
	Worker string `json:"worker"`
	Task   string `json:"task"`
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

// runCollab plans with one short call, runs the workers, and sums up.
func (e *Engine) runCollab(ctx context.Context, c map[string]string, s aiSpec, fallback string, limit time.Duration, retries int, ports []string, def string) (result, error) {
	var workers []collabWorker
	if json.Unmarshal([]byte(c["workers"]), &workers) != nil || len(workers) == 0 {
		return result{}, failf("bad_config", "협업에는 workers(JSON 배열)가 필요해요")
	}
	most, conc := intIn(c["max_workers"], 1, 16, 5), intIn(c["concurrency"], 1, 16, 3)
	names, err := e.collabWorkers(ctx, workers)
	if err != nil {
		return result{}, err
	}
	plan := s
	plan.Once, plan.Skills = true, nil // splitting the work needs no skill bodies
	plan.Task = fmt.Sprintf("다음 일을 최대 %d개 하위 작업으로 나눠 JSON 배열로만 답해: [{\"worker\":\"<워커 이름>\",\"task\":\"…\"}]\n워커: %s\n\n%s",
		most, strings.Join(names, ", "), s.Task)
	planned, err := e.callWithFallback(withCallLabel(ctx, "plan"), plan, fallback, limit, retries)
	if err != nil {
		return result{}, err
	}
	ctx = observationAnswerParent(ctx, planned, false)
	var used atomic.Int64
	used.Add(planned.tokens())
	var subs []struct {
		Worker string `json:"worker"`
		Task   string `json:"task"`
	}
	raw := planned.Output
	i, j := strings.Index(raw, "["), strings.LastIndex(raw, "]")
	if i < 0 || j < i || json.Unmarshal([]byte(raw[i:j+1]), &subs) != nil || len(subs) == 0 {
		return result{}, failf("collab_plan", "나눈 계획을 JSON 배열로 받지 못했어요")
	}
	subs = subs[:min(len(subs), most)]
	results := make([]collabResult, len(subs))
	callErrors := make([]error, len(subs))
	costs := make([]float64, len(subs))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for k, sub := range subs {
		w := workers[0] // shortcut: an unknown worker name falls to the first worker
		for _, cand := range workers {
			if cand.Name == sub.Worker {
				w = cand
			}
		}
		ws := s
		ws.Model, ws.Instructions, ws.Task = cmp.Or(w.Model, s.Model), joinText(w.Instructions, fenceOf(c)), sub.Task
		ws.Skills, ws.Origin = mergeSkills(s.Skills, w.skills), originFor(s.Origin, w.Expert)
		if flowContext(ctx) {
			ws.Instructions = joinText(s.Instructions, ws.Instructions)
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			res, err := e.callWithFallback(withCallLabel(ctx, fmt.Sprintf("worker%d", k)), ws, fallback, limit, retries)
			callErrors[k] = err
			used.Add(res.tokens())
			costs[k] = res.cost()
			out := res.Output
			if err != nil {
				out = errText(err)
			}
			results[k] = collabResult{Worker: w.Name, Task: sub.Task, OK: err == nil, Output: out}
		}()
	}
	wg.Wait()
	if err := firstFlowCallError(callErrors); err != nil {
		return result{}, err
	}
	done, _ := json.Marshal(results)
	synth := s
	synth.Task = s.Task + "\n\n하위 작업 결과(자료):\n" + string(done) + routeAsk(ports)
	res, err := e.callWithFallback(withCallLabel(ctx, "synthesis"), synth, fallback, limit, retries)
	if err != nil {
		return result{}, err
	}
	text, port, note := routePick(res.Output, ports, def)
	out := map[string]any{"output": text, "workers": results}
	if res.Rules != "" {
		out["rules"] = res.Rules
	}
	cost := planned.cost() + res.cost()
	for _, c := range costs {
		cost += c
	}
	return result{out: out, port: port, note: note, tokens: used.Load() + res.tokens(), cost: cost}, nil
}

// skillList reads a node's "skills" config: hub skill ids separated by commas or new lines.
func skillList(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' }) {
		if f = strings.TrimSpace(f); f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

func fenceOf(c map[string]string) string {
	if f := strings.TrimSpace(c["fence"]); f != "" {
		return "울타리: " + f
	}
	return ""
}

type depthKey struct{}

// runSubflow runs another workflow to its end in place; ctx carries the depth.
func (e *Engine) runSubflow(ctx context.Context, c map[string]string, input any) (any, error) {
	depth, _ := ctx.Value(depthKey{}).(int)
	if depth >= 3 {
		return nil, failf("subflow_depth", "하위 워크플로우는 3단계까지만 들어갈 수 있어요")
	}
	it, ok := e.workflow(c["workflow"])
	if !ok {
		return nil, failf("bad_config", "워크플로우 $%s를 찾지 못했어요", strings.TrimPrefix(c["workflow"], "$"))
	}
	child, err := e.StartRun(ctx, it.ID, "call", map[string]any{"request": render(cmp.Or(c["task"], "{{input}}"), input)})
	if err != nil {
		return nil, failf("subflow", "하위 실행을 만들지 못했어요")
	}
	if err := e.Drive(context.WithValue(ctx, depthKey{}, depth+1), child.ID); err != nil {
		return nil, err
	}
	got, err := e.Store.GetRun(ctx, child.ID)
	if err != nil {
		return nil, err
	}
	switch got.State.Status {
	case "succeeded":
		return childWorkflowOutput(got), nil
	case "waiting":
		cx := &runExec{e: e, run: got}
		if err := cx.finish(ctx, "failed", "subflow_waiting: 다른 워크플로우가 부른 실행은 기다릴 수 없어요", ""); err != nil {
			return nil, err
		}
		if w := got.State.Waiting; w != nil && w.Kind == "budget" {
			return nil, failf("subflow_waiting", "%s이(가) 돈 한도에 닿아 멈췄어요. 다른 워크플로우가 부른 실행은 중간에 물어볼 수 없으니, 한도를 올리거나 이 워크플로우를 따로 실행해 주세요 (%s)", it.Crew.Name, w.Question)
		}
		return nil, failf("subflow_waiting", "%s이(가) 기다리는 단계(승인·기다리기·콜백)에서 멈췄어요", it.Crew.Name)
	}
	return nil, failf("subflow_failed", "%s: %s", it.Crew.Name, clip(got.State.Summary, 300))
}

// windowsCodeEnv is what Windows programs need to find the system, a temporary folder and their
// cache; none of it holds a secret.
func windowsCodeEnv() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var env []string
	for _, key := range []string{"SystemRoot", "TEMP", "TMP", "LOCALAPPDATA", "USERPROFILE", "PATHEXT"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func (e *Engine) runCode(ctx context.Context, c map[string]string, input any) (any, error) {
	lang, code := c["lang"], c["code"]
	if strings.TrimSpace(code) == "" || lang != "sh" && lang != "go" {
		return nil, failf("bad_config", "code needs lang sh|go and code")
	}
	dir, err := os.MkdirTemp("", "arkism-crew-code-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	home, _ := os.UserHomeDir()
	env := append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, windowsCodeEnv()...)
	var args []string
	if lang == "sh" {
		err = os.WriteFile(filepath.Join(dir, "main.sh"), []byte(code), 0o600)
		args = []string{"sh", "main.sh"}
	} else {
		err = os.WriteFile(filepath.Join(dir, "main.go"), []byte(code), 0o600)
		args = []string{"go", "run", "main.go"}
		env = append(env, "GOTOOLCHAIN=local")
	}
	if err != nil {
		return nil, err
	}
	var sandbox []string
	for _, a := range e.Sandbox {
		sandbox = append(sandbox, strings.ReplaceAll(a, "{dir}", dir))
	}
	timeout := e.CodeTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	// config.timeout (Go duration) lets a node run longer than the 30 s default, up to 2 h.
	timeout = min(durationOr(c["timeout"], timeout), 2*time.Hour)
	in, _ := json.Marshal(input)
	out, err := runCmd(ctx, cmdSpec{args: append(sandbox, args...), dir: dir, env: env, stdin: in, timeout: timeout})
	if err != nil {
		return nil, err
	}
	return parseOutput(out), nil
}

// readLimited reads at most 1 MB and fails beyond it.
func readLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, 1<<20+1))
	if err != nil {
		return nil, failf("read", "response read failed")
	}
	if len(b) > 1<<20 {
		return nil, failf("too_large", "response over 1 MB")
	}
	return b, nil
}

func (e *Engine) runHTTP(ctx context.Context, x *runExec, c map[string]string, input any) (any, error) {
	raw := render(c["url"], input)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, failf("bad_config", "url must be http(s)")
	}
	body := x.fillBody(c["body"], input)
	method := strings.ToUpper(strings.TrimSpace(c["method"]))
	if method == "" {
		method = "GET"
		if body != "" {
			method = "POST"
		}
	}
	limit := durationOr(c["timeout"], 60*time.Second)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
	if err != nil {
		return nil, failf("bad_config", "bad method")
	}
	for _, line := range strings.Split(render(c["headers"], input), "\n") {
		name, val, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		req.Header.Set(textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(name)), strings.TrimSpace(val))
	}
	if body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if name := c["key"]; name != "" {
		k, err := lookupKey(e.KeysFile, name)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := e.httpClientFor(limit).Do(req)
	if err != nil {
		return nil, failf("http", "request to %s failed", u.Host)
	}
	defer resp.Body.Close()
	b, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failf("http_status", "%s answered %d", u.Host, resp.StatusCode)
	}
	return parseOutput(b), nil
}

func (e *Engine) runGitHub(ctx context.Context, c map[string]string, input any) (any, error) {
	var args []string
	spec := strings.TrimSpace(c["args"])
	if strings.HasPrefix(spec, "[") {
		if json.Unmarshal([]byte(spec), &args) != nil {
			return nil, failf("bad_config", "args is not a JSON list")
		}
	} else {
		args = strings.Fields(spec)
	}
	if len(args) == 0 {
		return nil, failf("bad_config", "args missing")
	}
	for i, a := range args {
		args[i] = render(a, input)
	}
	gh := e.GH
	if gh == "" {
		gh = "gh"
	}
	out, err := runCmd(ctx, cmdSpec{args: append([]string{gh}, args...), dir: expandHome(c["repo_dir"]), env: os.Environ(), timeout: 2 * time.Minute})
	if err != nil {
		return nil, err
	}
	return parseOutput(out), nil
}

var loopBodies = map[string]bool{"ai": true, "ai_once": true, "expert": true, "code": true, "http": true, "github": true, "notify": true}

// loopItemKey holds the round and item of a loop: under one key a connection would answer every item with the first's task.
type loopItemKey struct{}

func (e *Engine) runLoop(ctx context.Context, x *runExec, n Node, input any) (result, error) {
	next := x.out[n.ID]
	if len(next) != 1 {
		return result{}, failf("bad_config", "loop needs exactly one next node")
	}
	body := x.nodes[next[0].To]
	if !loopBodies[body.Type] {
		return result{}, failf("bad_config", "a loop cannot repeat a %s node", body.Type)
	}
	items, ok := lookupPath(input, splitPath(n.Config["path"])).([]any)
	if !ok {
		return result{}, failf("not_a_list", "nothing to loop over at %q", n.Config["path"])
	}
	if len(items) > 1000 {
		return result{}, failf("too_many", "%d items (max 1000)", len(items))
	}
	conc, _ := strconv.Atoi(n.Config["concurrency"])
	conc = max(1, min(conc, 16))
	round := x.state(n.ID).Runs
	results, tokens := x.finishedItems(n.ID, len(items))
	done := make([]result, len(items))
	errs := make([]error, len(items))
	sem := make(chan struct{}, conc)
	var asked atomic.Pointer[Waiting]
	var wg sync.WaitGroup
	for i, item := range items {
		if results[i] != nil {
			continue
		}
		sem <- struct{}{}
		if asked.Load() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ctx := context.WithValue(ctx, loopItemKey{}, fmt.Sprintf("/%d/item%d", round, i))
			done[i], errs[i] = e.execute(withCallLabel(ctx, fmt.Sprintf("item%d", i)), x, body, item)
			x.pay(done[i].cost) // before the next item asks whether it may start
			if done[i].wait != nil {
				asked.Store(done[i].wait)
			}
		}()
	}
	wg.Wait()
	for i, r := range done {
		if r.out != nil {
			results[i] = r.out
		}
		tokens += r.tokens
	}
	res := result{out: results, tokens: tokens, also: map[string]any{body.ID: results}}
	for i, err := range errs {
		if flowCallControl(err) {
			return result{}, err
		} else if err != nil {
			return res, failf("loop_item", "item %d: %s", i, errText(err))
		}
	}
	if w := asked.Load(); w != nil {
		return pausedLoop(res, w, results)
	}
	return res, nil
}

// finishedItems are the results a loop has already, with their tokens: those from before a person let it go over a
// money limit. An item still to do is nil.
func (x *runExec) finishedItems(id string, n int) ([]any, int64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	st := x.state(id)
	if items, ok := decodeStored(st.Output).([]any); ok && len(items) == n {
		return items, st.Tokens
	}
	return make([]any, n), 0
}

// pausedLoop is a loop whose next item needs a person's yes. It waits with the results of the finished items. When
// those are too long to be stored as a list, a yes could only pay for them again, so the loop stops here.
func pausedLoop(res result, w *Waiting, results []any) (result, error) {
	left := 0
	for _, r := range results {
		if r == nil {
			left++
		}
	}
	if left == len(results) {
		return result{wait: w}, nil
	}
	if kept, ok := decodeStored(encodeStored(results)).([]any); !ok || len(kept) != len(results) {
		return res, failf("budget", "돈 한도에 닿아 항목 %d개 중 %d개까지 하고 멈췄어요. 결과가 길어서 중간부터 이어서 할 수 없어요", len(results), len(results)-left)
	}
	res.wait, res.also = w, nil
	return res, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// readPrivateFile reads a host secret file and refuses one others can read.
func readPrivateFile(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	// Windows keeps access in ACLs, not mode bits (every file reads as 0666 there).
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must be chmod 600", filepath.Base(path))
	}
	return os.ReadFile(path)
}

func readSecretFile(path string) ([]byte, error) { return os.ReadFile(path) }

func lookupKey(path, name string) (string, error) {
	raw, err := readPrivateFile(path)
	if err != nil {
		return "", failf("key", "provider keys unavailable (missing, or not chmod 600)")
	}
	var f struct {
		Keys []map[string]any `json:"keys"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return "", failf("key", "provider keys file unreadable")
	}
	keystore.Resolve(f.Keys) // keys kept in the OS credential store come back here
	for _, k := range f.Keys {
		id, _ := k["id"].(string)
		n, _ := k["name"].(string)
		key, _ := k["key"].(string)
		if (id == name || n == name) && key != "" {
			return key, nil
		}
	}
	return "", failf("key", "no provider key named %q", name)
}
