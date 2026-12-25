package crewrun

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A run whose last finished step has lines but none that fits did not do what was drawn: it ends as stopped and names
// the step. What is no more than "nothing to do" still succeeds.
func TestRunThatEndsHalfway(t *testing.T) {
	code := func(script string) Node { return node("check", "code", "lang", "sh", "code", script) }
	post, end := node("post", "wait", "duration", "0s"), node("end", "end")
	g := func(first Node, port string, rest ...Node) *Graph {
		out := &Graph{Nodes: append([]Node{node("start", "start"), first}, rest...), Edges: []Edge{edge("start", first.ID), edge(first.ID, rest[0].ID, port)}}
		for i := 1; i < len(rest); i++ {
			out.Edges = append(out.Edges, edge(rest[i-1].ID, rest[i].ID))
		}
		return out
	}
	aside := g(code(`echo '{"ok":false}'`), "pass", post)
	aside.Nodes, aside.Edges = append(aside.Nodes, node("other", "wait", "duration", "0s")), append(aside.Edges, edge("start", "other"))
	for _, c := range []struct {
		name  string
		graph *Graph
		want  string // the status, or the reason a stopped run gives
		post  string
	}{
		{"exit 0 without ok passes", g(code("echo done"), "pass", post, end), "succeeded", "done"},
		{"nothing printed passes", g(code("true"), "pass", post, end), "succeeded", "done"},
		{"a failed check without a line", g(code(`echo '{"ok":false}'`), "pass", post, end), "'check' 단계가 실패로 끝났는데 '실패 시' 선이 없어서 여기서 멈췄어요", "skipped"},
		{"a failed check without an end step", g(code(`echo '{"ok":false}'`), "pass", post), "'check' 단계가 실패로 끝났는데 '실패 시' 선이 없어서 여기서 멈췄어요", "skipped"},
		{"ok that is not true or false", g(code(`echo '{"ok":"no"}'`), "pass", post, end), "'check' 단계 뒤의 선(pass)을 고를 수 없어서 여기서 멈췄어요", "skipped"},
		{"a step that chooses no line", g(node("check", "wait", "duration", "0s"), "approve", post, end), "'check' 단계 뒤의 선(approve)을 고를 수 없어서 여기서 멈췄어요", "skipped"},
		{"a refusal without a line", g(node("ok", "approval"), "approve", post, end), "'ok' 단계를 거절해서 여기서 멈췄어요: ok", "skipped"},
		{"one answer of a condition", g(node("check", "condition", "expr", "in.n == 1"), "yes", post, end), "succeeded", "skipped"},
		{"a good check with a line for bad ones", g(code(`echo '{"ok":true}'`), "fail", post, end), "succeeded", "skipped"},
		{"exit 0 with a line for bad ones", g(code("echo done"), "fail", post, end), "succeeded", "skipped"},
		{"another branch came to its last step", aside, "succeeded", "skipped"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := newFakeStore(wf("a", c.graph))
			e := testEngine(t, fs)
			r := runOnce(t, e, "a", map[string]any{"n": 2})
			if r.State.Status == "waiting" {
				r = decideAndDrive(t, e, fs, r, false)
			}
			got := r.State.Status
			if got == "stopped" {
				got = r.State.Summary
			}
			if got != c.want || r.State.Nodes["post"].Status != c.post {
				t.Fatalf("run %s %q, post %s; want %q", r.State.Status, r.State.Summary, r.State.Nodes["post"].Status, c.want)
			}
		})
	}
}

// One step run on its own ends well whatever line it ends on.
func TestOneStepRunNeedsNoLine(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("check", "code", "lang", "sh", "code", `echo '{"ok":false}'`), node("end", "end")},
		Edges: []Edge{edge("start", "check"), edge("check", "end", "pass")}}
	fs := newFakeStore(wf("a", g))
	e := testEngine(t, fs)
	if err := e.LoadCrew(context.Background()); err != nil {
		t.Fatal(err)
	}
	r, _ := fs.CreateRun(context.Background(), RunState{CrewID: "a", CrewRevision: 1, Trigger: "manual", Status: "running", Only: "check",
		Nodes: map[string]*NodeState{"start": {Status: "pending"}, "check": {Status: "pending"}, "end": {Status: "pending"}}})
	if err := e.Drive(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ = fs.GetRun(context.Background(), r.ID); r.State.Status != "succeeded" || r.State.Nodes["check"].Port != "fail" {
		t.Fatal(r.State.Status, r.State.Summary)
	}
}

// A research report with all it needs has nothing left to do when the only line behind it is the one for missing evidence.
func TestCompleteResearchNeedsNoLine(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("answer", "ai", "access", "read", "goal", "조사", "validator", "research-report-v1", "research_need_port", "deep"),
		node("plan", "wait", "duration", "0s"), node("end", "end")}, Edges: []Edge{edge("start", "answer"), edge("answer", "plan", "deep"), edge("plan", "end")}}
	for plan, gaps := range map[string][]string{"skipped": {}, "done": {"공개 근거가 없다"}} {
		reply, _ := json.Marshal(map[string]any{"ok": true, "output": reportJSON(gaps, nil, true)})
		t.Setenv("CREWRUN_RESEARCH_REPLY", string(reply))
		e := testEngine(t, newFakeStore(wf("a", g)))
		e.Runner = []string{os.Args[0], "-test.run=^TestResearchRunnerProcess$", "--"}
		r := runOnce(t, e, "a", nil)
		if r.State.Status != "succeeded" || r.State.Nodes["plan"].Status != plan || !strings.Contains(r.State.Summary, "Evidence-based answer") {
			t.Errorf("gaps %q: run %s %q, plan %s; want %s", gaps, r.State.Status, r.State.Summary, r.State.Nodes["plan"].Status, plan)
		}
	}
}

// A refusal does not take away the result a run has already: the quick report, when its deeper search is refused.
func TestRefusalKeepsTheResultOfTheRun(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("ok", "approval"), node("deep", "wait", "duration", "0s")}, Edges: []Edge{edge("start", "ok"), edge("ok", "deep", "approve")}}
	fs := newFakeStore(wf("a", g))
	e := testEngine(t, fs)
	if err := e.LoadCrew(context.Background()); err != nil {
		t.Fatal(err)
	}
	r, _ := fs.CreateRun(context.Background(), RunState{CrewID: "a", CrewRevision: 1, Trigger: "manual", Status: "running", Summary: "빠른 보고서",
		Nodes: map[string]*NodeState{"start": {Status: "pending"}, "ok": {Status: "pending"}, "deep": {Status: "pending"}}})
	if err := e.Drive(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	r, _ = fs.GetRun(context.Background(), r.ID)
	if r = decideAndDrive(t, e, fs, r, false); r.State.Status != "succeeded" || r.State.Summary != "빠른 보고서" || r.State.Nodes["deep"].Status != "skipped" {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r))
	}
}

// With one named line there is nothing to choose, so an AI step goes on; next to a plain line the name stays unused.
func TestAIStepWithOneNamedLineGoesOn(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("ask", "ai_once", "prompt", "hi"), node("named", "wait", "duration", "0s"), node("plain", "wait", "duration", "0s"), node("end", "end")},
		Edges: []Edge{edge("start", "ask"), edge("ask", "named", "통과"), edge("named", "end")}}
	e := testEngine(t, newFakeStore(wf("a", g)))
	fakeAI(t, e)
	if r := runOnce(t, e, "a", nil); r.State.Nodes["named"].Status != "done" || r.State.Nodes["end"].Status != "done" {
		t.Fatal("the only line was not followed", r.State.Status, statuses(r))
	}
	g.Edges = append(g.Edges, edge("ask", "plain"), edge("plain", "end"))
	if r := runOnce(t, e, "a", nil); r.State.Nodes["named"].Status != "skipped" || r.State.Nodes["plain"].Status != "done" {
		t.Fatal("the named line was followed beside a plain one", statuses(r))
	}
}

// The first line taken for an answer without a readable choice is a guess, and the step says so.
func TestUnreadChoiceIsShown(t *testing.T) {
	for prompt, want := range map[string]NodeState{
		"하위 작업으로 나눠": {Port: "a", Error: "고른 갈래를 읽지 못해 첫 갈래(a)로 갔어요"}, // the fake answers without a ROUTE line
		"검토해 줘":      {Port: "b"},
	} {
		g := &Graph{Nodes: []Node{node("start", "start"), node("ask", "ai_once", "prompt", prompt), node("yes", "end"), node("no", "end")},
			Edges: []Edge{edge("start", "ask"), edge("ask", "yes", "a"), edge("ask", "no", "b")}}
		for _, collab := range []string{"", "on"} {
			if collab == "on" { // the fake sums up a team's work with "ROUTE: done"
				g.Nodes[1] = node("ask", "ai", "goal", prompt, "collab", collab, "workers", `[{"name":"조사원"}]`)
				want = NodeState{Port: "a", Error: "고른 갈래를 읽지 못해 첫 갈래(a)로 갔어요"}
			}
			e := testEngine(t, newFakeStore(wf("a", g)))
			fakeAI(t, e)
			r := runOnce(t, e, "a", nil)
			if st := r.State.Nodes["ask"]; r.State.Status != "succeeded" || st.Status != "done" || st.Port != want.Port || st.Error != want.Error {
				t.Errorf("%s %q: run %s, step %s/%s %q", prompt, collab, r.State.Status, st.Status, st.Port, st.Error)
			}
		}
	}
}

// A test run asks no AI and runs no code that may write, so it takes the line such a step takes by default.
func TestTestRunFollowsTheFirstLine(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("ask", "ai_once", "prompt", "hi"), node("w", "code", "lang", "sh", "code", "exit 9"), node("other", "wait", "duration", "0s"), node("end", "end")},
		Edges: []Edge{edge("start", "ask"), edge("ask", "w", "a"), edge("ask", "other", "b"), edge("w", "end", "pass")}}
	fs := newFakeStore(wf("a", g))
	e := testEngine(t, fs)
	_ = e.LoadCrew(context.Background())
	r, err := e.StartRun(context.Background(), "a", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Drive(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ = fs.GetRun(context.Background(), r.ID); r.State.Status != "succeeded" || r.State.Nodes["end"].Status != "done" || r.State.Nodes["other"].Status != "skipped" {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r))
	}
}

// A person refused inside a workflow that another one called: the caller must not go on as if it was approved.
func TestRefusalInACalledWorkflowStopsTheCaller(t *testing.T) {
	e, fs, root := childFixture(t, node("call", "subflow", "workflow", "child"), waitingChild())
	if err := e.Drive(context.Background(), root.ID); err != nil {
		t.Fatal(err)
	}
	_, ref := childRun(t, fs, root.ID)
	fs.decide(t, ref.ID, "ask", false)
	if err := e.Drive(context.Background(), root.ID); err != nil {
		t.Fatal(err)
	}
	child, _ := fs.GetRun(context.Background(), ref.ID)
	parent, _ := fs.GetRun(context.Background(), root.ID)
	if child.State.Status != "stopped" || parent.State.Status != "failed" || !strings.Contains(parent.State.Summary, child.State.Summary) {
		t.Fatalf("child %s %q, caller %s %q", child.State.Status, child.State.Summary, parent.State.Status, parent.State.Summary)
	}
}
