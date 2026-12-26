package crew

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/FelixBaek/arkism/internal/crewrun"
)

const toolCallCap = crewrun.ToolCallLimit

// cliEventError is the failure the event stream shows and the exit code does not. A CLI that failed keeps its own
// reason: a crash or a time-out cuts the stream, and "the count is unknown" would hide that. A line of an unknown kind
// only makes the count incomplete: the answer of a CLI that finished is used.
func cliEventError(counted bool, calls toolUsage, failed bool, code int) string {
	switch {
	case !counted:
		return ""
	case calls.Exceeded:
		return "tool_call_limit_exceeded"
	case code != 0:
		return ""
	case failed && calls.problem != "":
		return "cli_run_failed: " + calls.problem
	case failed:
		return "cli_run_failed"
	case !calls.finished:
		return "tool_call_count_unknown"
	}
	return ""
}

// Counts are CLI-reported invocations, not model turns or hidden provider work.
// The owner allows post-run enforcement when a CLI cannot cap individual calls.
// Raw events and tool arguments never become run metadata.
type toolUsage struct {
	Protocol      string `json:"protocol"`
	Limit         int    `json:"limit"`
	ObservedCalls int    `json:"observed_calls"`
	Complete      bool   `json:"complete"`
	Exceeded      bool   `json:"exceeded"`
	Enforcement   string `json:"enforcement"`
	finished      bool   // the CLI's closing event was read, so it is the whole answer
	problem       string // the last line the CLI itself gave as the reason it failed
	connected     bool   // a tool that the owner connected (MCP) was called; it may send or store something
}

func supportsToolEvents(cli string) bool {
	return in([]string{"codex", "claude", "glm", "custom"}, cli)
}

func toolEventCommand(argv []string, cli string) ([]string, bool) {
	args := append([]string(nil), argv...)
	switch cli {
	case "codex":
		// Keep the stdin prompt sentinel last.
		return append(append(args[:len(args)-1:len(args)-1], "--json"), args[len(args)-1]), true
	case "claude", "glm", "custom":
		return append(args, "--output-format", "stream-json", "--verbose"), true
	default:
		return args, false
	}
}

type toolEventReader struct {
	usage     toolUsage
	seen      map[string]bool
	connected map[string]bool // calls of connected tools, but for those that the CLI refused
	invalid   bool
	answer    string
	failure   bool
}

func readToolEvents(raw, cli string) (string, toolUsage, bool) {
	r := toolEventReader{usage: toolUsage{Protocol: "crew-tool-calls-v1", Limit: toolCallCap, Enforcement: "post_run"}, seen: map[string]bool{}, connected: map[string]bool{}}
	for line := range strings.Lines(raw) { // of any length: a line can hold the files a tool read
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil {
			r.invalid = true
			continue
		}
		if cli == "codex" {
			r.codex(event)
		} else {
			r.claude(event)
		}
	}
	r.usage.Complete = r.usage.finished && !r.invalid
	r.usage.Exceeded = r.usage.ObservedCalls > r.usage.Limit
	r.usage.connected = len(r.connected) > 0
	return r.answer, r.usage, r.failure
}

func (r *toolEventReader) call(id string) {
	if id == "" {
		r.invalid = true
		return
	}
	if !r.seen[id] {
		r.seen[id] = true
		r.usage.ObservedCalls++
	}
}

func (r *toolEventReader) claude(event map[string]any) {
	switch event["type"] {
	case "assistant":
		contents, ok := obj(event["message"])["content"].([]any)
		if !ok {
			r.invalid = true
		}
		for _, content := range contents {
			block := obj(content)
			switch block["type"] {
			case "tool_use", "server_tool_use":
				id := sOr(block["id"])
				if id == "" {
					r.invalid = true
					continue
				}
				r.call(sOr(event["parent_tool_use_id"]) + "/" + id)
				if strings.HasPrefix(sOr(block["name"]), "mcp__") {
					r.connected[id] = true
				}
			case "text", "thinking", "redacted_thinking":
				if block["type"] == "text" {
					r.answer += sOr(block["text"])
				}
			default:
				r.invalid = true
			}
		}
	case "result":
		r.usage.finished = true
		r.answer = sOr(event["result"])
		for _, refused := range list(event["permission_denials"]) {
			delete(r.connected, sOr(obj(refused)["tool_use_id"]))
		}
		if r.failure = event["is_error"] == true || event["subtype"] != "success"; r.failure {
			r.usage.problem = lastLine(cmp.Or(r.answer, strings.Join(stringList(event["errors"]), "\n"), namedFailure(sOr(event["subtype"]))))
		}
	case "system", "user", "rate_limit_event":
		// Usage/permission diagnostics do not contain assistant invocations.
	default:
		// A new event format needs review before claiming a complete count.
		r.invalid = true
	}
}

// namedFailure is a result subtype that says why the run ended (error_max_turns); the general ones say nothing.
func namedFailure(subtype string) string {
	if in([]string{"success", "error_during_execution"}, subtype) {
		return ""
	}
	return subtype
}

func lastLine(text string) string {
	lines := pySplitlines(strings.TrimSpace(text))
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

type toolChainBudget struct {
	observed int
	complete bool
	seen     bool
}

// A fallback belongs to the same step, so it does not get a fresh tool budget.
// This is post-run accounting; a dispatched CLI may already have crossed it.
func (b *toolChainBudget) consume(res map[string]any) {
	u, ok := res["tool_usage"].(toolUsage)
	if !ok {
		return
	}
	b.observed += u.ObservedCalls
	b.complete = (!b.seen || b.complete) && u.Complete
	b.seen = true
	u.ObservedCalls, u.Complete = b.observed, b.complete
	u.Exceeded = b.observed > u.Limit
	res["tool_usage"] = u
	if u.Exceeded {
		res["ok"], res["error"] = false, "tool_call_limit_exceeded"
	}
}

func (r *toolEventReader) codex(event map[string]any) {
	switch event["type"] {
	case "item.started", "item.updated", "item.completed":
		item := obj(event["item"])
		switch item["type"] {
		case "command_execution", "file_change", "mcp_tool_call", "web_search":
			r.call(sOr(item["id"]))
			if item["type"] == "mcp_tool_call" {
				r.connected[sOr(item["id"])] = true
			}
		case "agent_message":
			if event["type"] == "item.completed" {
				r.answer = sOr(item["text"])
			}
		case "reasoning", "todo_list", "error":
		default:
			r.invalid = true
		}
	case "turn.completed", "turn.failed":
		r.usage.finished = true
		if r.failure = event["type"] == "turn.failed"; r.failure {
			r.usage.problem = lastLine(sOr(obj(event["error"])["message"]))
		}
	case "thread.started", "turn.started", "error":
	default:
		r.invalid = true
	}
}

func toolBudgetStop(res map[string]any) string {
	for _, field := range []string{"error", "stopped"} {
		switch res[field] {
		case "tool_call_limit_exceeded", "tool_call_limit_reached", "tool_call_count_unknown":
			return sOr(res[field])
		}
	}
	return ""
}

func (b *toolChainBudget) exhausted(res map[string]any) bool {
	if !b.seen || b.observed < toolCallCap {
		return false
	}
	res["ok"], res["error"], res["stopped"] = false, "tool_call_limit_reached", "tool_call_limit_reached"
	return true
}

// runnerTerminal says why a failed attempt must not be followed by another one: the calls are used up or cannot be
// counted, or the step may already have changed something. A step that only reads goes on to its next model after any
// other failure, also with half an answer or a cut event stream, unless it had called a tool that the owner connected;
// the calls it was seen to make count (toolChainBudget).
func runnerTerminal(spec, res map[string]any, free bool) string {
	if res["ok"] == true {
		return ""
	}
	if stop := toolBudgetStop(res); stop != "" {
		return stop
	}
	if !free && mayHaveChanged(spec, res) {
		return "effect_unknown"
	}
	return ""
}
