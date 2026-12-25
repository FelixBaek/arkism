package crewrun

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// check is a code step beside others that answers {"ok": false} until its nth run; each run takes pause seconds.
func check(t *testing.T, id string, nth int, pause string) Node {
	t.Helper()
	log := filepath.Join(t.TempDir(), "runs")
	return node(id, "code", "access", "read", "lang", "sh", "code",
		fmt.Sprintf(`echo x >> %s; sleep %s; if [ "$(wc -l < %s)" -ge %d ]; then echo '{"ok":true}'; else echo '{"ok":false}'; fi`, log, pause, log, nth))
}

// A check that fails beside a step that asks for money: the question stays, and the way back is taken after the answer.
func TestBackEdgeBesideAMoneyQuestion(t *testing.T) {
	for _, flow := range []bool{false, true} {
		for _, pause := range []string{"0.2", "0"} { // the check ends after the question, or about when it is asked
			for _, yes := range []bool{true, false} {
				t.Run(fmt.Sprint("flow ", flow, " pause ", pause, " yes ", yes), func(t *testing.T) {
					ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
					g := &Graph{Nodes: []Node{node("start", "start"), node("draft", "ai", "access", "read"), node("ask", "expert", "expert", "ex", "access", "read"), check(t, "check", 2, pause), node("end", "end")},
						Edges: []Edge{edge("start", "draft"), edge("draft", "ask"), edge("draft", "check"), edge("ask", "end"), edge("check", "end", "pass"), back("check", "draft", "fail", 3)}}
					w := wf("w", g)
					e, fs := budgetEngine(t, ex, w)
					fs.meetings.spend["ex"] = 5.2
					log := fakeAI(t, e)
					var r Run
					if flow {
						e.Store = fs
						r = driven(t, e, called(t, fs, w, g).ID)
					} else {
						r = runOnce(t, e, "w", "질문")
					}
					if q := r.State.Waiting; r.State.Status != "waiting" || q == nil || q.NodeID != "ask" || q.Kind != "budget" || r.State.Nodes["check"].Port != "fail" || r.State.Nodes["draft"].Output == "" {
						t.Fatal("the question or a result is gone", r.State.Status, r.State.Summary, q, statuses(r))
					}
					fs.decide(t, r.ID, "ask", yes)
					r = driven(t, e, r.ID)
					calls := len(specs(t, log))
					if !yes {
						if r.State.Status != "stopped" || calls != 1 || r.State.Nodes["draft"].Output == "" {
							t.Fatal("a no went on", r.State.Status, r.State.Summary, calls, statuses(r))
						}
						return
					}
					if n := r.State.Nodes; r.State.Status != "succeeded" || calls != 3 || n["draft"].Runs != 2 || n["ask"].Runs != 1 || n["check"].Runs != 2 || r.State.Loops["check>draft:fail"] != 1 {
						t.Fatal("not redone once", r.State.Status, r.State.Summary, calls, statuses(r), r.State.Loops)
					}
				})
			}
		}
	}
}

// A step that is still at work when a check beside it fails is not reset under way: it ends, and runs again on the new
// draft.
func TestBackEdgeWaitsForTheWholeTurn(t *testing.T) {
	draft := node("draft", "code", "lang", "sh", "code", `d=$(sed 's/.*"dir":"\([^"]*\)".*/\1/'); echo x >> "$d/n"; echo "\"초안 $(wc -l < "$d/n" | tr -d ' ')\""`)
	slow := node("slow", "code", "access", "read", "lang", "sh", "code", `sleep 0.3; cat`)
	g := &Graph{Nodes: []Node{node("start", "start"), draft, slow, check(t, "check", 2, "0"), node("end", "end", "summary", "{{nodes.slow}}")},
		Edges: []Edge{edge("start", "draft"), edge("draft", "slow"), edge("draft", "check"), edge("slow", "end"), edge("check", "end", "pass"), back("check", "draft", "fail", 3)}}
	r := runOnce(t, testEngine(t, newFakeStore(wf("w", g))), "w", map[string]any{"dir": t.TempDir()})
	if n := r.State.Nodes; r.State.Status != "succeeded" || n["draft"].Runs != 2 || n["slow"].Runs != 2 || r.State.Summary != "초안 2" {
		t.Fatal("a step kept its result for the old draft", r.State.Status, r.State.Summary, statuses(r), n["slow"].Runs)
	}
}

// An engine that stops before the turn is over leaves the way back to the next one; so does a failed run that is
// started again with its finished steps.
func TestBackEdgeIsFollowedAfterARestart(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("draft", "code", "lang", "sh", "code", `echo '"초안"'`), node("slow", "code", "access", "read", "lang", "sh", "code", `cat`), check(t, "check", 1, "0"), node("end", "end")},
		Edges: []Edge{edge("start", "draft"), edge("draft", "slow"), edge("draft", "check"), edge("slow", "end"), edge("check", "end", "pass"), back("check", "draft", "fail", 3)}}
	fs := newFakeStore(wf("w", g))
	e := testEngine(t, fs)
	_ = e.LoadCrew(context.Background())
	r, _ := fs.CreateRun(context.Background(), RunState{CrewID: "w", CrewRevision: 1, Trigger: "manual", Status: "running", Input: `{}`,
		Nodes: map[string]*NodeState{"start": {Status: "done", Output: `{}`, Runs: 1}, "draft": {Status: "done", Output: `"옛 초안"`, Runs: 1}, "slow": {Status: "running", Runs: 1},
			"check": {Status: "done", Port: "fail", Output: `{"ok":false}`, Runs: 1}, "end": {Status: "pending"}}})
	r = driven(t, e, r.ID)
	if n := r.State.Nodes; r.State.Status != "succeeded" || n["draft"].Runs != 2 || n["check"].Runs != 2 || n["check"].Port != "pass" || r.State.Loops["check>draft:fail"] != 1 {
		t.Fatal("the failed check was passed over", r.State.Status, statuses(r), r.State.Loops)
	}
}

// Two checks of one turn fail: each way back is taken. The one to an earlier step is not lost because the other one
// sends its check back too, and an edge to a step that does not lead back is taken once.
func TestEveryBackEdgeOfATurnIsFollowed(t *testing.T) {
	code := func(id string) Node { return node(id, "code", "lang", "sh", "code", `sleep 0.01; echo '"ok"'`) }
	g := &Graph{Nodes: []Node{node("start", "start"), code("plan"), code("draft"), check(t, "style", 2, "0"), check(t, "facts", 2, "0.1"), node("end", "end")},
		Edges: []Edge{edge("start", "plan"), edge("plan", "draft"), edge("draft", "style"), edge("draft", "facts"), edge("style", "end", "pass"), edge("facts", "end", "pass"),
			back("style", "draft", "fail", 3), back("facts", "plan", "fail", 3)}}
	r := runOnce(t, testEngine(t, newFakeStore(wf("w", g))), "w", nil)
	if n := r.State.Nodes; r.State.Status != "succeeded" || n["plan"].Runs != 2 || n["draft"].Runs != 2 || n["style"].Runs != 2 || n["facts"].Runs != 2 || len(r.State.Loops) != 2 {
		t.Fatal("two checks", r.State.Status, statuses(r), r.State.Loops, n["plan"].Runs, n["draft"].Runs)
	}
	g = &Graph{Nodes: []Node{node("start", "start"), code("other"), check(t, "check", 2, "0"), node("end", "end")},
		Edges: []Edge{edge("start", "other"), edge("start", "check"), edge("other", "end"), back("check", "other", "fail", 3)}}
	r = runOnce(t, testEngine(t, newFakeStore(wf("w", g))), "w", nil)
	if n := r.State.Nodes; r.State.Status != "succeeded" || n["other"].Runs != 2 || n["check"].Runs != 1 || r.State.Loops["check>other:fail"] != 1 {
		t.Fatal("an edge to another branch", r.State.Status, r.State.Summary, statuses(r), r.State.Loops, n["other"].Runs)
	}
}

// An approval that a back edge leads to asks again: the earlier yes does not count for the new round.
func TestBackEdgeOntoAnApprovalAsksAgain(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("ok", "approval"), check(t, "check", 2, "0"), node("end", "end")},
		Edges: []Edge{edge("start", "ok"), edge("ok", "check", "approve"), edge("check", "end", "pass"), back("check", "ok", "fail", 3)}}
	fs := newFakeStore(wf("w", g))
	e := testEngine(t, fs)
	r := decideAndDrive(t, e, fs, runOnce(t, e, "w", nil), true)
	if r.State.Status != "waiting" || r.State.Waiting.NodeID != "ok" || len(r.State.Decisions) != 0 || r.State.Nodes["check"].Runs != 1 {
		t.Fatal("not asked again", r.State.Status, statuses(r), r.State.Decisions)
	}
	if r = decideAndDrive(t, e, fs, r, true); r.State.Status != "succeeded" || r.State.Nodes["check"].Runs != 2 {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r))
	}
}

// The step a loop repeats has no start of its own, so a back edge drawn from it to the loop stays without effect.
func TestLoopBodyFollowsNoBackEdge(t *testing.T) {
	g := &Graph{Nodes: []Node{node("start", "start"), node("each", "loop", "path", "items"), node("body", "code", "lang", "sh", "code", `cat`), node("end", "end")},
		Edges: []Edge{edge("start", "each"), edge("each", "body"), edge("body", "end"), back("body", "each", "", 2)}}
	r := runOnce(t, testEngine(t, newFakeStore(wf("w", g))), "w", map[string]any{"items": []any{"a", "b"}})
	if r.State.Status != "succeeded" || r.State.Nodes["each"].Runs != 1 || len(r.State.Loops) != 0 {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r), r.State.Loops)
	}
}
