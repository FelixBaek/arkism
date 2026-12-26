package crew

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func budgetEvent(v any) string {
	b, _ := json.Marshal(v)
	return string(b) + "\n"
}

// Legacy runner tests supply the answer text. Model the structured wire format
// only when production asks for it; malformed/event tests use fakeEventSpawn.
func fakeCLIOutput(argv []string, answer string, code int) string {
	if index(argv, "stream-json") >= 0 {
		subtype := "success"
		if code != 0 {
			subtype = "error_during_execution"
		}
		return budgetEvent(map[string]any{"type": "result", "subtype": subtype, "is_error": code != 0, "result": answer})
	}
	if index(argv, "--json") >= 0 && index(argv, "exec") >= 0 {
		terminal := "turn.completed"
		if code != 0 {
			terminal = "turn.failed"
		}
		return budgetEvent(map[string]any{"type": "item.completed", "item": map[string]any{"type": "agent_message", "id": "answer", "text": answer}}) + budgetEvent(map[string]any{"type": terminal})
	}
	return answer
}

func fakeEventSpawn(t *testing.T, stream string) *[]spawnCall {
	calls := &[]spawnCall{}
	patch(t, &spawnCLI, func(argv []string, stdin, cwd string, env map[string]string, _ time.Duration, _ string) (string, string, int, error) {
		*calls = append(*calls, spawnCall{argv, stdin, cwd, env})
		return stream, "", 0, nil
	})
	return calls
}

func claudeBudgetFixture(n int) string {
	var stream strings.Builder
	for i := 0; i < n; i++ {
		stream.WriteString(budgetEvent(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": fmt.Sprintf("call-%d", i), "name": "Read", "input": map[string]any{"file_path": "private-canary"}},
		}}}))
	}
	stream.WriteString(budgetEvent(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "final answer"}))
	return stream.String()
}

func TestToolBudgetCountsCallsRatherThanTurns(t *testing.T) {
	for _, n := range []int{0, 50, 51} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			calls := fakeEventSpawn(t, claudeBudgetFixture(n))
			res, err := spawnNode(nil, row(t, "opus"), "opus", "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
			if err != nil || res["ok"] != (n <= 50) || res["output"] != "final answer" {
				t.Fatalf("tool call bound missing: %+v, %v", res, err)
			}
			if n > 50 && res["error"] != "tool_call_limit_exceeded" {
				t.Fatalf("expected terminal budget error: %+v", res)
			}
			if len(*calls) != 1 || index((*calls)[0].argv, "stream-json") < 0 {
				t.Fatal("runner did not request observable tool events")
			}
			usage, ok := res["tool_usage"].(toolUsage)
			if !ok || !usage.Complete || usage.ObservedCalls != n || strings.Contains(dumpLine(ordered(res, resultOrder...)), "private-canary") {
				t.Fatal("missing usage or leaked tool arguments")
			}
		})
	}
}

func TestToolBudgetStopsReadOnlyRoutingFallback(t *testing.T) {
	fakeEventSpawn(t, claudeBudgetFixture(51))
	attempts := 0
	run := func(spec map[string]any) (map[string]any, error) {
		attempts++
		return spawnNode(spec, row(t, "opus"), "opus", "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
	}
	res, i, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": "read"}, nil, []string{"a/opus", "b/opus"}, true, run, func(map[string]any) {})
	if err != nil || res["ok"] != false || i != 0 || attempts != 1 || stopped != "tool_call_limit_exceeded" {
		t.Fatalf("exhausted budget replayed: attempts=%d i=%d stop=%s err=%v", attempts, i, stopped, err)
	}
}

func TestToolBudgetKnownNoDispatchDoesNotPoisonFallback(t *testing.T) {
	attempts := 0
	patch(t, &spawnCLI, func([]string, string, string, map[string]string, time.Duration, string) (string, string, int, error) {
		attempts++
		if attempts == 1 {
			return "", "", 0, errSpawn
		}
		return claudeBudgetFixture(1), "", 0, nil
	})
	run := func(spec map[string]any) (map[string]any, error) {
		return spawnNode(spec, row(t, "opus"), "opus", "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
	}
	res, i, stopped, err := tryRoutes(map[string]any{"access": "read"}, nil, []string{"a/opus", "b/opus"}, true, run, func(map[string]any) {})
	usage := res["tool_usage"].(toolUsage)
	if err != nil || res["ok"] != true || !usage.Complete || usage.ObservedCalls != 1 || stopped != "" || i != 1 || attempts != 2 {
		t.Fatalf("known zero poisoned fallback: complete=%v calls=%d stop=%s attempts=%d", usage.Complete, usage.ObservedCalls, stopped, attempts)
	}
}

func TestToolBudgetStreamCompletenessAndDeduplication(t *testing.T) {
	call := budgetEvent(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "a"}, map[string]any{"type": "tool_use", "id": "b"},
	}}})
	terminal := claudeBudgetFixture(0)
	for _, tc := range []struct {
		name, raw string
		calls     int
		complete  bool
	}{
		{"duplicate messages", call + call + terminal, 2, true},
		{"truncated", call, 2, false},
		{"malformed", call + "not-json\n" + terminal, 2, false},
		{"new format", call + "{\"type\":\"new-tool-format\"}\n" + terminal, 2, false},
		{"plain result", "final answer", 0, false},
		{"empty", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, u, _ := readToolEvents(tc.raw, "claude")
			if u.ObservedCalls != tc.calls || u.Complete != tc.complete {
				t.Fatalf("wrong accounting: %+v", u)
			}
		})
	}
}

func TestToolBudgetCodexCountsInvocationsOnce(t *testing.T) {
	var raw strings.Builder
	for i, kind := range []string{"command_execution", "file_change", "mcp_tool_call", "web_search"} {
		for _, stage := range []string{"item.started", "item.updated", "item.completed"} {
			raw.WriteString(budgetEvent(map[string]any{"type": stage, "item": map[string]any{"id": fmt.Sprint(i), "type": kind}}))
		}
	}
	raw.WriteString(fakeCLIOutput([]string{"exec", "--json"}, "final", 0))
	answer, u, failed := readToolEvents(raw.String(), "codex")
	if answer != "final" || !u.Complete || u.ObservedCalls != 4 || failed {
		t.Fatalf("wrong Codex accounting: %+v failed=%v", u, failed)
	}
}

func TestToolBudgetAccumulatesAcrossRoutingAttempts(t *testing.T) {
	attempts := 0
	run := func(map[string]any) (map[string]any, error) {
		attempts++
		return map[string]any{"ok": attempts == 2, "duration_ms": 1, "error": "cli_run_failed",
			"tool_usage": toolUsage{Protocol: "crew-tool-calls-v1", Limit: 50, ObservedCalls: 30, Complete: true, Enforcement: "post_run"}}, nil
	}
	res, i, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": "read"}, nil, []string{"a/opus", "b/opus", "c/opus"}, true, run, func(map[string]any) {})
	usage := res["tool_usage"].(toolUsage)
	if err != nil || res["ok"] != false || attempts != 2 || i != 1 || stopped != "tool_call_limit_exceeded" || usage.ObservedCalls != 60 {
		t.Fatal("fallback reset tool budget", attempts, i, stopped, usage, err)
	}
}

func TestToolBudgetAtLimitRefusesAnotherRoute(t *testing.T) {
	attempts := 0
	run := func(map[string]any) (map[string]any, error) {
		attempts++
		return map[string]any{"ok": false, "duration_ms": 1, "error": "cli_run_failed",
			"tool_usage": toolUsage{Protocol: "crew-tool-calls-v1", Limit: 50, ObservedCalls: 50, Complete: true, Enforcement: "post_run"}}, nil
	}
	res, i, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": "read"}, nil, []string{"a/opus", "b/opus"}, true, run, func(map[string]any) {})
	if err != nil || attempts != 1 || i != 0 || stopped != "tool_call_limit_reached" || res["ok"] != false {
		t.Fatal("started after exhaustion", attempts, i, stopped, err)
	}
}

// failedCLIs are the ways a model's CLI ends when the model cannot do the step: what a fallback model is for.
func failedCLIs() []failedCLI {
	say := func(text string) string {
		return budgetEvent(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}})
	}
	end := func(text string) string {
		return budgetEvent(map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": text})
	}
	tools := strings.TrimSuffix(claudeBudgetFixture(10), claudeBudgetFixture(0))
	return []failedCLI{
		{"usage limit", say("You've hit your limit · resets 3pm") + end("You've hit your limit · resets 3pm"), "", 1, nil, "exit_1: You've hit your limit · resets 3pm"},
		{"overload", say("먼저 파일을 볼게요") + tools + end("API Error: 529 Overloaded"), "a warning", 1, nil, "exit_1: API Error: 529 Overloaded"},
		{"error with exit 0", end("API Error: 529 Overloaded"), "", 0, nil, "cli_run_failed: API Error: 529 Overloaded"},
		{"half an answer", say("partial answer") + budgetEvent(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "result": ""}), "", 0, nil, "cli_run_failed"},
		{"turn limit", tools + budgetEvent(map[string]any{"type": "result", "subtype": "error_max_turns", "is_error": true}), "", 1, nil, "exit_1: error_max_turns"},
		{"crash", say("먼저 파일을 볼게요") + tools, "fatal: out of memory", 137, nil, "exit_137: fatal: out of memory"},
		{"time-out", say("먼저 파일을 볼게요") + tools, "", 0, errTimeout, "timeout"},
	}
}

type failedCLI struct {
	name, stream, stderr string
	code                 int
	err                  error
	want                 string
}

// A step that only reads goes to the fallback model after any failure, with the calls it already made counted. A step
// that may write is not repeated. Either way the CLI's own reason stays the error.
func TestFallbackModelRunsAfterAFailedCLI(t *testing.T) {
	for _, c := range failedCLIs() {
		for access, runs := range map[string]int{"read": 2, "write": 1} {
			t.Run(c.name+"/"+access, func(t *testing.T) {
				var ran []any
				var first map[string]any
				patch(t, &spawnCLI, func([]string, string, string, map[string]string, time.Duration, string) (string, string, int, error) {
					if len(ran) > 1 {
						return claudeBudgetFixture(1), "", 0, nil
					}
					return c.stream, c.stderr, c.code, c.err
				})
				run := func(spec map[string]any) (map[string]any, error) {
					ran = append(ran, spec["model"])
					res, err := spawnNode(spec, row(t, "opus"), "opus", "low", "synthetic", "", "", access, t.TempDir(), nil, nil, time.Second, time.Now().Add(-time.Second))
					if first == nil {
						first = withKey(res, "copy", true)
					}
					return res, err
				}
				res, _, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": access}, nil, []string{"a/opus", "b/sonnet"}, true, run, func(map[string]any) {})
				if err != nil || first["error"] != c.want || len(ran) != runs {
					t.Fatalf("models %v, error %q, want %q, %v", ran, first["error"], c.want, err)
				}
				if access == "read" && (res["ok"] != true || stopped != "" || res["output"] != "final answer") {
					t.Fatalf("read step: %+v, stopped %q", res, stopped)
				}
				if access == "write" && (res["ok"] != false || stopped != "effect_unknown") {
					t.Fatalf("write step: %+v, stopped %q", res, stopped)
				}
			})
		}
	}
}

// The owner's own connected tools stay usable in a step that only reads, and one of them may send or store something. A
// step that called one is not repeated after a failure; a call that the CLI refused does not count.
func TestConnectedToolIsNotUsedTwice(t *testing.T) {
	claude := func(name string) string {
		return budgetEvent(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "c1", "name": name}}}})
	}
	end := func(denied ...any) string {
		return budgetEvent(map[string]any{"type": "result", "subtype": "error_max_turns", "is_error": true, "permission_denials": denied})
	}
	codex := func(kind string) string {
		return budgetEvent(map[string]any{"type": "item.started", "item": map[string]any{"type": kind, "id": "i1"}})
	}
	for _, c := range []struct {
		name, model, stream string
		err                 error
		runs                int
	}{
		{"connected", "opus", claude("mcp__mail__send") + end(), nil, 1},
		{"connected, crash", "opus", claude("Read") + claude("mcp__mail__send"), nil, 1},
		{"connected, time-out", "opus", claude("mcp__mail__send"), errTimeout, 1},
		{"refused", "opus", claude("mcp__mail__send") + end(map[string]any{"tool_name": "mcp__mail__send", "tool_use_id": "c1"}), nil, 2},
		{"built in", "opus", claude("Read") + claude("WebSearch") + end(), nil, 2},
		{"codex", "gpt-6.1-sol", codex("mcp_tool_call"), nil, 1},
		{"codex, built in", "gpt-6.1-sol", codex("command_execution"), nil, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			runs := 0
			patch(t, &spawnCLI, func([]string, string, string, map[string]string, time.Duration, string) (string, string, int, error) {
				runs++
				return c.stream, "", 1, c.err
			})
			run := func(spec map[string]any) (map[string]any, error) {
				return spawnNode(spec, row(t, c.model), c.model, "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
			}
			res, _, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": "read"}, nil, []string{"a/one", "b/two"}, true, run, func(map[string]any) {})
			want := map[int]string{1: "effect_unknown"}[c.runs]
			if err != nil || res["ok"] != false || runs != c.runs || stopped != want || sOr(res["stopped"]) != want {
				t.Fatalf("%d runs, stopped %q, %+v, %v", runs, stopped, res, err)
			}
		})
	}
}

// Calls made before a cut stream are counted, so a fallback never gets a fresh budget from a crash.
func TestToolBudgetCountsCallsBeforeACrash(t *testing.T) {
	runs := 0
	patch(t, &spawnCLI, func([]string, string, string, map[string]string, time.Duration, string) (string, string, int, error) {
		runs++
		return strings.TrimSuffix(claudeBudgetFixture(30), claudeBudgetFixture(0)), "", 1, nil
	})
	run := func(spec map[string]any) (map[string]any, error) {
		return spawnNode(spec, row(t, "opus"), "opus", "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
	}
	res, i, stopped, err := tryRoutes(map[string]any{"task": "synthetic", "access": "read"}, nil, []string{"a/opus", "b/opus", "c/opus"}, true, run, func(map[string]any) {})
	if usage := res["tool_usage"].(toolUsage); err != nil || runs != 2 || i != 1 || stopped != "tool_call_limit_exceeded" || usage.ObservedCalls != 60 || usage.Complete {
		t.Fatal("cut stream reset the tool budget", runs, i, stopped, usage, err)
	}
}

// A CLI update can add a kind of line. The finished answer is used and the count is marked incomplete; the calls that
// were seen still count.
func TestUnknownCLIEventsKeepTheAnswer(t *testing.T) {
	big := budgetEvent(map[string]any{"type": "user", "message": map[string]any{"content": strings.Repeat("x", 9<<20)}})
	for _, c := range []struct {
		name, model, line string
		calls             int
		complete          bool
	}{
		{"event", "opus", `{"type":"tool_use_summary"}`, 1, false},
		{"content", "opus", `{"type":"assistant","message":{"content":[{"type":"new_block"}]}}`, 1, false},
		{"call without an id", "opus", `{"type":"assistant","message":{"content":[{"type":"tool_use"}]}}`, 1, false},
		{"not an event", "opus", "(node:7) Warning: something is deprecated", 1, false},
		{"very long line", "opus", big, 1, true},
		{"over the limit", "opus", `{"type":"tool_use_summary"}`, 51, false},
		{"codex event", "gpt-6.1-sol", `{"type":"turn.summary"}`, 1, false},
		{"codex item", "gpt-6.1-sol", `{"type":"item.completed","item":{"type":"new_item","id":"n"}}`, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cli := row(t, c.model)
			stream := claudeBudgetFixture(c.calls)
			if cli.Name == "codex" {
				stream = budgetEvent(map[string]any{"type": "item.completed", "item": map[string]any{"type": "command_execution", "id": "1"}}) + fakeCLIOutput([]string{"exec", "--json"}, "final answer", 0)
			}
			fakeEventSpawn(t, strings.TrimSpace(c.line)+"\n"+stream)
			res, err := spawnNode(nil, cli, c.model, "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
			usage, _ := res["tool_usage"].(toolUsage)
			if err != nil || res["ok"] != (c.calls <= 50) || res["output"] != "final answer" || usage.ObservedCalls != c.calls || usage.Complete != c.complete {
				t.Fatalf("answer %v, error %v, usage %+v, %v", res["output"], res["error"], usage, err)
			}
		})
	}
}

func TestToolBudgetMalformedSuccessIsTerminal(t *testing.T) {
	fakeEventSpawn(t, "a successful-looking plain answer")
	res, err := spawnNode(nil, row(t, "opus"), "opus", "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
	if err != nil || res["ok"] != false || res["error"] != "tool_call_count_unknown" || res["output"] != "" {
		t.Fatal("unknown count passed as zero", res, err)
	}
}

func TestToolBudgetUnsupportedCLINeverDispatches(t *testing.T) {
	for _, model := range []string{"grok-5", "gemini-3.8-flash"} {
		t.Run(model, func(t *testing.T) {
			calls := fakeEventSpawn(t, "raw private output must never be read")
			res, err := spawnNode(nil, row(t, model), model, "low", "synthetic", "", "", "write", t.TempDir(), nil, nil, time.Second, time.Now())
			usage, ok := res["tool_usage"].(toolUsage)
			if err != nil || len(*calls) != 0 || res["ok"] != false || res["error"] != "tool_call_count_unsupported" || res["output"] != "" || !ok || !usage.Complete || usage.ObservedCalls != 0 || usage.Enforcement != "not_dispatched" {
				t.Fatalf("unsupported CLI was not refused before execution: calls=%d result=%+v err=%v", len(*calls), res, err)
			}
			if mayHaveChanged(map[string]any{"access": "write"}, res) {
				t.Fatal("known predispatch refusal claimed possible effects")
			}
		})
	}
}

func TestToolBudgetUnsupportedLocalCanaryNeverStarts(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	script := filepath.Join(dir, "gemini-canary")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+marker+"'\nexit 97\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_GEMINI_BIN", script)
	res, err := spawnNode(nil, row(t, "gemini-3"), "gemini-3", "low", "synthetic", "", "", "read", dir, nil, nil, time.Second, time.Now())
	if err != nil || res["error"] != "tool_call_count_unsupported" {
		t.Fatal(res, err)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("actual unsupported local executable started", err)
	}
}

func TestToolBudgetUnsupportedCLIAllowsKnownZeroFallback(t *testing.T) {
	calls := fakeEventSpawn(t, claudeBudgetFixture(1))
	run := func(spec map[string]any) (map[string]any, error) {
		model := sOr(spec["model"])
		return spawnNode(spec, row(t, model), model, "low", "synthetic", "", "", "write", t.TempDir(), nil, nil, time.Second, time.Now())
	}
	res, i, stop, err := tryRoutes(map[string]any{"access": "write"}, nil, []string{"xai/grok-5", "anthropic/opus"}, true, run, func(map[string]any) {})
	usage, ok := res["tool_usage"].(toolUsage)
	if err != nil || res["ok"] != true || i != 1 || stop != "" || len(*calls) != 1 || !ok || !usage.Complete || usage.ObservedCalls != 1 {
		t.Fatal("known-zero refusal poisoned fallback", res, i, stop, err, len(*calls))
	}
}

// Wire diagnostics and repeated tool events are not answer output tokens.
func TestToolBudgetObservationEstimatesExtractedAnswer(t *testing.T) {
	for _, model := range []string{"opus", "gpt-6.1-sol"} {
		t.Run(model, func(t *testing.T) {
			cli := row(t, model)
			answer := "final answer"
			stream := claudeBudgetFixture(20)
			if cli.Name == "codex" {
				stream = budgetEvent(map[string]any{"type": "item.completed", "item": map[string]any{"type": "command_execution", "id": "tool-1", "aggregated_output": strings.Repeat("diagnostic", 1000)}}) + fakeCLIOutput([]string{"exec", "--json"}, answer, 0)
			}
			patch(t, &spawnCLI, func(_ []string, _, _ string, _ map[string]string, _ time.Duration, outFile string) (string, string, int, error) {
				if cli.Name == "codex" {
					if err := os.WriteFile(outFile, []byte(answer), 0600); err != nil {
						t.Fatal(err)
					}
					return strings.ReplaceAll(stream, answer, strings.Repeat("wire draft ", 100)), "", 0, nil
				}
				return stream, "", 0, nil
			})
			spec, _, _ := hostObservationSpec(t)
			call, owned := startHostObservation(spec)
			active := withKey(spec, hostObservationActiveKey, call)
			res, err := spawnNode(active, cli, model, "low", "synthetic", "", "", "read", t.TempDir(), nil, nil, time.Second, time.Now())
			finishHostObservation(call, owned, spec, res, err)
			expected := usageOf(map[string]any{"task": "synthetic"}, map[string]any{"output": answer, "model": model})
			if err != nil || res["ok"] != true || res["output"] != answer || !reflect.DeepEqual(call.estimated, expected) {
				t.Fatalf("wire events inflated answer estimate: got=%v want=%v err=%v", call.estimated, expected, err)
			}
		})
	}
}
