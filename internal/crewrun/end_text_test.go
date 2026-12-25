package crewrun

import "testing"

// The end step's text goes with the report, not instead of it: a text in plain words stands before the last result.
func TestEndTextKeepsTheReport(t *testing.T) {
	report := map[string]any{"output": "보고서 본문", "model": "m"}
	for _, c := range []struct {
		name, text string
		input      any
		want       string
	}{
		{"no text", "", report, "보고서 본문"},
		{"plain words", "요약 + 링크 한 줄", report, "요약 + 링크 한 줄\n\n보고서 본문"},
		{"plain words after a script", "배포 끝났어요", "로그 한 줄", "배포 끝났어요\n\n로그 한 줄"},
		{"plain words after an approval", "올렸어요", approvedInput{report, map[string]any{"approved": true}}, "올렸어요\n\n보고서 본문"},
		{"plain words after a meeting", "회의 끝", map[string]any{"summary": "결론", "decisions": []any{"가"}}, "회의 끝\n\n결론"},
		{"plain words after two steps", "둘 다 끝", map[string]any{"b": "둘", "a": map[string]any{"output": "하나"}, "n": map[string]any{"sent": true, "to": "x"}}, "둘 다 끝\n\n하나\n\n둘"},
		{"plain words after a loop", "다 끝", []any{map[string]any{"output": "하나"}, map[string]any{"output": "둘"}}, "다 끝\n\n하나\n\n둘"},
		{"plain words after a step with nothing to read", "보냈어요", map[string]any{"sent": true, "to": "default"}, "보냈어요"},
		{"plain words after nothing", "끝", nil, "끝"},
		{"a fixed value", `{"status": "ok"}`, report, `{"status": "ok"}`},
		{"a value in the text", "결과: {{in.output}}", report, "결과: 보고서 본문"},
		{"a shared value in the text", "{{trigger.request}} 끝", report, "{{in.model}} 끝"}, // text from outside is not filled in again
	} {
		t.Run(c.name, func(t *testing.T) {
			e := testEngine(t, newFakeStore())
			for _, key := range []string{"message", "summary"} { // the editor saves message, older graphs have summary
				x := &runExec{e: e, run: Run{State: RunState{Input: `{"request":"{{in.model}}"}`}}, nodes: map[string]Node{"a": {}, "b": {}, "n": {}}}
				res, err := e.execute(t.Context(), x, node("end", "end", key, c.text), c.input)
				if err != nil || res.summary != c.want || !res.end {
					t.Errorf("%s: %q, %v; want %q", key, res.summary, err, c.want)
				}
			}
		})
	}
}

// A condition can only compare a whole text, so a workflow that calls another one gets that one's text as it was typed.
func TestCalledWorkflowAnswersInItsOwnWords(t *testing.T) {
	child := &Graph{Nodes: []Node{node("start", "start"), node("check", "code", "lang", "sh", "code", "echo '3 tests'"), node("end", "end", "message", "통과")},
		Edges: []Edge{edge("start", "check"), edge("check", "end")}}
	parent := &Graph{Nodes: []Node{node("start", "start"), node("call", "subflow", "workflow", "child"), node("ok", "condition", "expr", `in == "통과"`), node("yes", "end", "message", "배포")},
		Edges: []Edge{edge("start", "call"), edge("call", "ok"), edge("ok", "yes", "yes")}}
	e := testEngine(t, newFakeStore(wf("child", child), wf("parent", parent)))
	if r := runOnce(t, e, "parent", nil); r.State.Status != "succeeded" || r.State.Nodes["ok"].Port != "yes" || r.State.Summary != "배포\n\n통과" {
		t.Error("called", r.State.Status, r.State.Nodes["ok"].Port, r.State.Summary)
	}
	r, err := e.StartRun(t.Context(), "child", "call", nil) // how a conversation starts it
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Drive(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ = e.Store.GetRun(t.Context(), r.ID); r.State.Summary != "통과\n\n3 tests" {
		t.Error("called from a conversation", r.State.Summary)
	}

	flow, fs, root := childFixture(t, node("call", "subflow", "workflow", "child"), wf("child", child))
	if err := flow.Drive(t.Context(), root.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := childRun(t, fs, root.ID); r.State.Nodes["call"].Output != `"통과"` {
		t.Error("called in an @ run", r.State.Status, r.State.Nodes["call"].Output)
	}
}
