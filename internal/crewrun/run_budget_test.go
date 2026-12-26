package crewrun

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/prices"
)

// chain is start → the steps in a row → end.
func chain(steps ...Node) *Graph {
	g := &Graph{Nodes: append(append([]Node{node("start", "start")}, steps...), node("end", "end"))}
	for i := 1; i < len(g.Nodes); i++ {
		g.Edges = append(g.Edges, edge(g.Nodes[i-1].ID, g.Nodes[i].ID))
	}
	return g
}

func budgetEngine(t *testing.T, items ...CrewItem) (*Engine, *childStoreFake) {
	t.Helper()
	fs := &childStoreFake{fakeStore: newFakeStore(items...), meetingStatus: "pending",
		meetings: &fakeMeetings{recs: map[string]MeetingRecord{}, lease: map[string]string{}, spend: map[string]float64{}}}
	return budgetRestart(t, fs), fs
}

// budgetRestart is a new engine on the same records.
func budgetRestart(t *testing.T, fs *childStoreFake) *Engine {
	t.Helper()
	e := testEngine(t, fs.fakeStore)
	e.Meetings = fs.meetings
	if err := e.LoadCrew(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

// called stores a run started by @name: its graph and every definition pinned, as the server makes it.
func called(t *testing.T, fs *childStoreFake, it CrewItem, g *Graph) Run {
	t.Helper()
	def := it.Crew
	def.Type, def.Graph = "workflow", g
	st := RunState{InvocationMode: "flow", SourceType: it.Crew.Type, CrewID: it.ID, CrewRevision: it.Revision, Definition: &def,
		Definitions: map[string]CrewItem{}, Trigger: "discord", Status: "running", Input: `"질문"`, Nodes: map[string]*NodeState{}}
	for _, item := range fs.crew {
		st.Definitions[item.ID] = item
	}
	for _, n := range g.Nodes {
		st.Nodes[n.ID] = &NodeState{Status: "pending"}
	}
	r, err := fs.CreateRun(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	r.State.RootID = r.ID
	fs.runs[r.ID] = clone(r)
	return r
}

func driven(t *testing.T, e *Engine, id string) Run {
	t.Helper()
	if err := e.Drive(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	got, err := e.Store.GetRun(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Every AI call of a run says what it works for and what set it off, so usage, an expert's limits and the daily
// Discord budget count it.
func TestAICallsSayWhatTheyWorkFor(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Model: "glm-5"}}
	byFlow := CrewItem{ID: "ex2", Revision: 1, Crew: Crew{Type: "agent", Name: "편집자", Workflow: "inner"}}
	w := wf("w", chain(node("a", "ai"), node("b", "expert", "expert", "ex"),
		node("team", "ai", "collab", "on", "workers", `[{"name":"조사원"},{"name":"작성자","expert":"ex"}]`), node("sub", "subflow", "workflow", "other")))
	e, fs := budgetEngine(t, ex, byFlow, w, wf("other", chain(node("one", "ai_once"))), wf("inner", chain(node("one", "ai_once", "access", "read"), node("two", "expert", "expert", "ex"))))
	log := fakeAI(t, e)
	got := map[string]int{}
	add := func(all []aiSpec) {
		for _, s := range all {
			got[fmt.Sprint(s.Origin)]++
		}
	}
	r, err := e.StartRun(context.Background(), "w", "discord", "질문")
	if err != nil {
		t.Fatal(err)
	}
	if r = driven(t, e, r.ID); r.State.Status != "succeeded" {
		t.Fatal(r.State.Summary)
	}
	e.Store = fs
	runs := []string{r.ID}
	for _, r := range []Run{called(t, fs, ex, chain(node("work", "expert", "expert", "ex"))), called(t, fs, byFlow, chain(node("work", "subflow", "workflow", "inner")))} {
		if r = driven(t, e, r.ID); r.State.Status != "succeeded" {
			t.Fatal(r.State.Summary)
		}
		runs = append(runs, r.ID)
	}
	add(specs(t, log))
	want := map[string]int{
		"map[kind:workflow node_id:a run_id:" + runs[0] + " trigger:discord workflow_id:w]":                          1,
		"map[agent_id:ex kind:workflow node_id:b run_id:" + runs[0] + " trigger:discord workflow_id:w]":              1,
		"map[kind:workflow node_id:team run_id:" + runs[0] + " trigger:discord workflow_id:w]":                       4, // plan, two workers, the sum
		"map[agent_id:ex kind:workflow node_id:team run_id:" + runs[0] + " trigger:discord workflow_id:w]":           1,
		"map[kind:workflow node_id:one run_id:run-2 trigger:discord workflow_id:other]":                              1,
		"map[agent_id:ex kind:agent node_id:work run_id:" + runs[1] + " trigger:discord workflow_id:ex]":             1,
		"map[agent_id:ex2 kind:agent node_id:one run_id:" + runs[2] + "-work:1 trigger:discord workflow_id:inner]":   1,
		"map[agent_id:ex kind:workflow node_id:two run_id:" + runs[2] + "-work:1 trigger:discord workflow_id:inner]": 1,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("origins %v\nwant %v", got, want)
	}
}

// A meeting that a run holds counts for what set the run off.
func TestMeetingOfARunCountsForItsTrigger(t *testing.T) {
	items := baseItems(teamItem("round_robin", &TeamEnding{MaxRounds: 1}, threeMembers()...))
	e, fs := budgetEngine(t, items...)
	turns := &fakeTurns{answer: defaultAnswer}
	e.Store, e.MeetingAI = fs, turns.call
	if r := driven(t, e, called(t, fs, items[0], chain(node("work", "team", "team", "team"))).ID); r.State.Status != "succeeded" {
		t.Fatal(r.State.Summary)
	}
	for _, s := range turns.specs {
		if s.Origin["kind"] != "meeting" || s.Origin["trigger"] != "discord" {
			t.Fatal(s.Origin)
		}
	}
}

// An expert's money limit stops the run before the step that would pass it and asks. A yes covers the rest of the run,
// also after a restart; a no ends it.
func TestExpertLimitAsksOnceARun(t *testing.T) {
	expert := func(id string, kv ...string) Node { return node(id, "expert", append(kv, "expert", "ex")...) }
	long := strings.Repeat("가나다라 ", 100) // about 400 tokens
	for name, c := range map[string]struct {
		budget   AgentBudget
		month    float64
		steps    []Node
		waits    string // the step that asks, "" for none
		before   int    // AI calls made by then
		calls    int
		question string
	}{
		"month":                {AgentBudget{MonthlyUSD: 5}, 5.2, []Node{expert("a"), expert("b")}, "a", 0, 2, "작가의 월 예산 $5.00에 닿았어요"},
		"month, still room":    {AgentBudget{MonthlyUSD: 5}, 4.9, []Node{expert("a"), expert("b")}, "", 2, 2, ""},
		"one run":              {AgentBudget{AskOverUSD: .0005}, 0, []Node{node("a", "ai"), expert("b"), expert("c")}, "b", 1, 3, "작가의 확인 기준 $0.00를 넘어요"},
		"one call":             {AgentBudget{AskOverUSD: .001}, 0, []Node{expert("a", "model", "opus 5.5", "goal", long)}, "a", 0, 1, "확인 기준"},
		"one run, still room":  {AgentBudget{AskOverUSD: 1}, 0, []Node{node("a", "ai"), expert("b", "goal", long)}, "", 2, 2, ""},
		"worker of a team":     {AgentBudget{MonthlyUSD: 5}, 5.2, []Node{node("a", "ai", "collab", "on", "workers", `[{"expert":"ex"}]`)}, "a", 0, 5, "월 예산"},
		"another expert's own": {AgentBudget{}, 9, []Node{expert("a")}, "", 1, 1, ""},
	} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprint(name, " ", yes), func(t *testing.T) {
				ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Model: "glm-5", Budget: &c.budget}}
				e, fs := budgetEngine(t, ex, wf("w", chain(c.steps...)))
				fs.meetings.spend["ex"] = c.month
				log := fakeAI(t, e)
				r := runOnce(t, e, "w", "질문")
				if n := len(specs(t, log)); n != c.before {
					t.Fatal("calls before the question", n, statuses(r))
				}
				if c.waits != "" {
					w := r.State.Waiting
					if r.State.Status != "waiting" || w == nil || w.Kind != "budget" || w.NodeID != c.waits || !strings.Contains(w.Question, c.question) {
						t.Fatal("no question", r.State.Status, w)
					}
					fs.decide(t, r.ID, c.waits, yes)
					runner := e.Runner
					e = budgetRestart(t, fs)
					e.Runner = runner
					r = driven(t, e, r.ID)
				}
				if n := len(specs(t, log)); c.waits != "" && !yes {
					if r.State.Status != "stopped" || n != c.before || r.State.Summary != "예산을 넘어 사람이 멈췄어요" {
						t.Fatal("a no went on", r.State.Status, r.State.Summary, n)
					}
				} else if r.State.Status != "succeeded" || n != c.calls {
					t.Fatal("not finished", r.State.Status, r.State.Summary, n)
				}
				for id, st := range r.State.Nodes {
					if st.Runs > 1 {
						t.Fatal("a step counted twice", id, st.Runs)
					}
				}
			})
		}
	}
}

// The spend of a run survives a wait: the steps stored as done count for the limit of one run, a loop with all its
// items at the price of the model that did them.
func TestRunSpendSurvivesAWait(t *testing.T) {
	one, _ := prices.Cost("opus 5.5", 100, 20)
	ok, b := node("ok", "approval"), node("b", "expert", "expert", "ex")
	for _, c := range []struct {
		g     *Graph
		limit float64
		calls int
	}{
		{chain(node("a", "ai", "model", "opus 5.5"), ok, b), .5 * one, 1},
		{chain(node("each", "loop", "path", "items"), node("a", "ai", "model", "opus 5.5"), ok, b), 2.5 * one, 3},
	} {
		w := wf("w", c.g)
		w.Crew.Model = "glm-5"
		ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Model: "glm-5", Budget: &AgentBudget{AskOverUSD: c.limit}}}
		e, fs := budgetEngine(t, ex, w)
		log := fakeAI(t, e)
		r := runOnce(t, e, "w", map[string]any{"items": []any{"하나", "둘", "셋"}})
		runner := e.Runner
		e = budgetRestart(t, fs)
		e.Runner = runner
		if r = decideAndDrive(t, e, fs.fakeStore, r, true); r.State.Status != "waiting" || r.State.Waiting.Kind != "budget" || len(specs(t, log)) != c.calls {
			t.Fatal(c.calls, r.State.Status, r.State.Waiting, statuses(r), len(specs(t, log)))
		}
	}
}

// Two steps of one turn may both need the answer: one asks, the other starts after it.
func TestParallelExpertsAskOnce(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	g := &Graph{Nodes: []Node{node("start", "start"), node("a", "expert", "expert", "ex", "access", "read"), node("b", "expert", "expert", "ex", "access", "read"), node("end", "end")},
		Edges: []Edge{edge("start", "a"), edge("start", "b"), edge("a", "end"), edge("b", "end")}}
	e, fs := budgetEngine(t, ex, wf("w", g))
	fs.meetings.spend["ex"] = 5.2
	log := fakeAI(t, e)
	r := runOnce(t, e, "w", "질문")
	if r.State.Status != "waiting" || len(specs(t, log)) != 0 {
		t.Fatal(r.State.Status, statuses(r))
	}
	fs.decide(t, r.ID, r.State.Waiting.NodeID, true)
	if r = driven(t, e, r.ID); r.State.Status != "succeeded" || len(specs(t, log)) != 2 || r.State.Nodes["a"].Runs != 1 || r.State.Nodes["b"].Runs != 1 {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r))
	}
}

// A yes holds for the rest of the run, also when it is stored again before the approved step starts (a branch beside it is
// skipped, a check sends the step back) and the run then stops for something else.
func TestMoneyYesIsKept(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	first, later := node("first", "expert", "expert", "ex", "access", "read"), node("later", "expert", "expert", "ex")
	for name, c := range map[string]struct {
		g     *Graph
		calls int
	}{
		"skipped branch": {&Graph{Nodes: []Node{node("start", "start"), first, check(t, "check", 1, "0"), node("repair", "ai"), node("gate", "approval"), later, node("end", "end")},
			Edges: []Edge{edge("start", "first"), edge("start", "check"), edge("check", "repair", "fail"), edge("check", "end", "pass"), edge("first", "gate"), edge("gate", "later", "approve"), edge("later", "end")}}, 2},
		"sent back": {&Graph{Nodes: []Node{node("start", "start"), first, check(t, "check", 2, "0"), node("gate", "approval"), later, node("end", "end")},
			Edges: []Edge{edge("start", "first"), edge("first", "check"), back("check", "first", "fail", 3), edge("check", "gate", "pass"), edge("gate", "later", "approve"), edge("later", "end")}}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			e, fs := budgetEngine(t, ex, wf("w", c.g))
			fs.meetings.spend["ex"] = 5.2
			log := fakeAI(t, e)
			r := runOnce(t, e, "w", "질문")
			fs.decide(t, r.ID, "first", true)
			if r = driven(t, e, r.ID); r.State.Status != "waiting" || r.State.Waiting.NodeID != "gate" || !r.State.Decisions["first"].Approve {
				t.Fatal(r.State.Status, r.State.Summary, statuses(r), r.State.Decisions)
			}
			fs.decide(t, r.ID, "gate", true)
			again := budgetRestart(t, fs)
			again.Runner = e.Runner
			if r = driven(t, again, r.ID); r.State.Status != "succeeded" || len(specs(t, log)) != c.calls {
				t.Fatal("asked again", r.State.Status, r.State.Summary, statuses(r), r.State.Waiting)
			}
		})
	}
}

// A step with several calls goes on with them while the run waits for the answer about another step of the turn: none is
// paid for twice.
func TestStepGoesOnBesideAMoneyQuestion(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	g := &Graph{Nodes: []Node{node("start", "start"), node("ask", "expert", "expert", "ex", "access", "read"),
		node("helped", "ai", "access", "read", "collab", "on", "workers", `[{"name":"조사원"},{"name":"작성자"}]`), node("end", "end")},
		Edges: []Edge{edge("start", "ask"), edge("start", "helped"), edge("ask", "end"), edge("helped", "end")}}
	e, fs := budgetEngine(t, ex)
	e.Store, fs.meetings.spend["ex"] = fs, 5.2
	log := fakeAI(t, e)
	r := driven(t, e, called(t, fs, wf("w", g), g).ID)
	if n := r.State.Nodes; r.State.Status != "waiting" || n["ask"].Status != "waiting" || n["helped"].Status != "done" || n["helped"].Runs != 1 || len(specs(t, log)) != 5 {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r), len(specs(t, log)))
	}
	fs.decide(t, r.ID, "ask", true)
	if r = driven(t, e, r.ID); r.State.Status != "succeeded" || r.State.Nodes["helped"].Runs != 1 || len(specs(t, log)) != 6 {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r), len(specs(t, log)))
	}
}

// A run called by @name asks too, for the expert that was called, also when that expert works by a workflow: the call
// waits with its child.
func TestCalledExpertLimit(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Workflow: "inner", Budget: &AgentBudget{MonthlyUSD: 5}}}
	inner := wf("inner", chain(node("one", "ai", "access", "read"), node("two", "ai", "access", "read")))
	e, fs := budgetEngine(t, ex, inner)
	fs.meetings.spend["ex"] = 5.2
	log := fakeAI(t, e)
	e.Store = fs
	direct := driven(t, e, called(t, fs, ex, chain(node("work", "expert", "expert", "ex"))).ID)
	if w := direct.State.Waiting; direct.State.Status != "waiting" || w.Kind != "budget" {
		t.Fatal(direct.State.Status, w)
	}
	fs.decide(t, direct.ID, "work", true)
	if direct = driven(t, e, direct.ID); direct.State.Status != "succeeded" || len(fs.requests) != 1 || fs.requests[0].Attempt != 1 {
		t.Fatal(direct.State.Status, direct.State.Summary, fs.requests)
	}
	parent := driven(t, e, called(t, fs, ex, chain(node("work", "subflow", "workflow", "inner"))).ID)
	w := parent.State.Waiting
	if parent.State.Status != "waiting" || w.Kind != "child" || w.DecisionKind != "budget" || !strings.Contains(w.Question, "작가의 월 예산") {
		t.Fatal(parent.State.Status, w)
	}
	fs.decide(t, w.ChildRunID, "one", true)
	if parent = driven(t, e, parent.ID); parent.State.Status != "succeeded" || len(specs(t, log)) != 3 {
		t.Fatal(parent.State.Status, parent.State.Summary, len(specs(t, log)))
	}
}

// A workflow that a $ step calls cannot wait for an answer. So the step asks for the experts in it before it starts, and
// a yes of the run holds in there too, however deep.
func TestYesCoversCalledWorkflows(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	write := func(id string) Node { return node(id, "expert", "expert", "ex") }
	helped := node("two", "ai", "collab", "on", "workers", `[{"name":"작성자","expert":"ex"}]`)
	call := func(name string) Node { return node("sub", "subflow", "workflow", name) }
	for name, c := range map[string]struct {
		steps []Node
		asks  string
		calls int
	}{
		"asked before the call":  {[]Node{write("first"), call("inner")}, "first", 3},
		"asked for the call":     {[]Node{call("inner")}, "sub", 2},
		"asked two levels above": {[]Node{call("middle")}, "sub", 2},
		"asked for a helper":     {[]Node{call("helpers")}, "sub", 5},
	} {
		for _, yes := range []bool{true, false} {
			t.Run(fmt.Sprint(name, " ", yes), func(t *testing.T) {
				e, fs := budgetEngine(t, ex, wf("inner", chain(write("one"), write("two"))), wf("middle", chain(call("inner"))), wf("helpers", chain(helped)), wf("outer", chain(c.steps...)))
				fs.meetings.spend["ex"] = 5.2
				log := fakeAI(t, e)
				r := runOnce(t, e, "outer", "질문")
				if w := r.State.Waiting; r.State.Status != "waiting" || w.Kind != "budget" || w.NodeID != c.asks || !strings.Contains(w.Question, "작가의 월 예산") || len(fs.runs) != 1 || len(specs(t, log)) != 0 {
					t.Fatal(r.State.Status, r.State.Summary, w, len(fs.runs), len(specs(t, log)))
				}
				fs.decide(t, r.ID, c.asks, yes)
				want, calls := "stopped", 0
				if yes {
					want, calls = "succeeded", c.calls
				}
				if r = driven(t, e, r.ID); r.State.Status != want || len(specs(t, log)) != calls {
					t.Fatal(r.State.Status, r.State.Summary, len(specs(t, log)))
				}
			})
		}
	}
}

// The limit for one run counts in a called workflow for itself. When that one passes it on the way, nobody can be asked
// and a second start would do its finished steps again, so the run ends and says what to do.
func TestCalledWorkflowOverItsOwnLimit(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{AskOverUSD: 0.000001}}}
	e, _ := budgetEngine(t, ex, wf("inner", chain(node("one", "expert", "expert", "ex"))), wf("outer", chain(node("sub", "subflow", "workflow", "inner"))))
	log := fakeAI(t, e)
	r := runOnce(t, e, "outer", "질문")
	if msg := r.State.Nodes["sub"].Error; r.State.Status != "failed" || !strings.HasPrefix(msg, "subflow_waiting: ") || !strings.Contains(msg, "작가의 확인 기준") || !strings.Contains(msg, "한도를 올리") || len(specs(t, log)) != 0 {
		t.Fatal(r.State.Status, msg)
	}
}

// In an @ run a yes holds for the whole call: for the workflows that the run calls, also when they go on by themselves,
// and for what comes after a workflow that asked.
func TestYesHoldsForTheWholeCall(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	write := func(id string) Node { return node(id, "expert", "expert", "ex", "access", "read") }
	start := func(t *testing.T, inner *Graph, steps ...Node) (*Engine, *childStoreFake, string, Run) {
		w := wf("w", chain(steps...))
		e, fs := budgetEngine(t, ex, wf("inner", inner), w)
		e.Store, fs.meetings.spend["ex"] = fs, 5.2
		log := fakeAI(t, e)
		return e, fs, log, driven(t, e, called(t, fs, w, w.Crew.Graph).ID)
	}
	t.Run("down", func(t *testing.T) {
		e, fs, log, r := start(t, chain(node("gate", "approval"), write("one")), write("first"), node("sub", "subflow", "workflow", "inner"))
		fs.decide(t, r.ID, "first", true)
		r = driven(t, e, r.ID)
		w := r.State.Waiting
		if r.State.Status != "waiting" || w.DecisionKind != "approval" {
			t.Fatal(r.State.Status, r.State.Summary, w)
		}
		fs.decide(t, w.ChildRunID, "gate", true)
		if child := driven(t, e, w.ChildRunID); child.State.Status != "succeeded" { // the poller drives it, not its caller
			t.Fatal(child.State.Status, child.State.Waiting)
		}
		if r = driven(t, e, r.ID); r.State.Status != "succeeded" || len(specs(t, log)) != 2 {
			t.Fatal(r.State.Status, r.State.Summary, len(specs(t, log)))
		}
	})
	t.Run("up", func(t *testing.T) {
		e, fs, log, r := start(t, chain(write("one")), node("sub", "subflow", "workflow", "inner"), node("gate", "approval"), write("last"))
		w := r.State.Waiting
		if r.State.Status != "waiting" || w.DecisionKind != "budget" {
			t.Fatal(r.State.Status, r.State.Summary, w)
		}
		fs.decide(t, w.ChildRunID, "one", true)
		if r = driven(t, e, r.ID); r.State.Status != "waiting" || r.State.Waiting.NodeID != "gate" {
			t.Fatal(r.State.Status, r.State.Summary, r.State.Waiting)
		}
		fs.decide(t, r.ID, "gate", true)
		if r = driven(t, e, r.ID); r.State.Status != "succeeded" || len(specs(t, log)) != 2 {
			t.Fatal(r.State.Status, r.State.Summary, r.State.Waiting, len(specs(t, log)))
		}
	})
}

// A loop keeps its expert's limits as the same steps in a row do: each item's cost counts before the next one starts.
// After a yes only the items that are left run; after a no the finished ones stay.
func TestLoopKeepsTheMoneyLimit(t *testing.T) {
	one, _ := prices.Cost("opus 5.5", 100, 20) // what the fake runner says a call used
	items := []any{"하나", "둘", "셋", "넷", "다섯"}
	for name, c := range map[string]struct {
		budget AgentBudget
		month  float64
		conc   string
		before int // items done when the run asks
	}{
		"one run":          {AgentBudget{AskOverUSD: 2.5 * one}, 0, "1", 3},
		"two at once":      {AgentBudget{AskOverUSD: 1.5 * one}, 0, "2", 3}, // one less when the first two end together
		"month, first one": {AgentBudget{MonthlyUSD: 5}, 5.2, "1", 0},
	} {
		for _, flow := range []bool{false, true} {
			for _, yes := range []bool{true, false} {
				t.Run(fmt.Sprint(name, " flow ", flow, " yes ", yes), func(t *testing.T) {
					ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Model: "opus 5.5", Budget: &c.budget}}
					g := chain(node("each", "loop", "path", "items", "concurrency", c.conc), node("body", "expert", "expert", "ex", "goal", "{{input}}", "access", "read"))
					w := wf("w", g)
					e, fs := budgetEngine(t, ex, w)
					fs.meetings.spend["ex"] = c.month
					log := fakeAI(t, e)
					var r Run
					if flow {
						e.Store = fs
						r = called(t, fs, w, g)
						r.State.Input = encodeStored(map[string]any{"items": items})
						fs.runs[r.ID] = clone(r)
						r = driven(t, e, r.ID)
					} else {
						r = runOnce(t, e, "w", map[string]any{"items": items})
					}
					if q := r.State.Waiting; r.State.Status != "waiting" || q.Kind != "budget" || q.NodeID != "each" {
						t.Fatal("no question", r.State.Status, r.State.Summary, len(specs(t, log)))
					}
					before := len(specs(t, log))
					if before != c.before && (c.conc == "1" || before != c.before-1) {
						t.Fatal("calls before the question", before)
					}
					fs.decide(t, r.ID, "each", yes)
					runner, store := e.Runner, e.Store
					e = budgetRestart(t, fs)
					e.Runner, e.Store = runner, store
					r = driven(t, e, r.ID)
					var tasks []string
					for _, s := range specs(t, log) {
						tasks = append(tasks, s.Task)
					}
					slices.Sort(tasks)
					var got []map[string]any
					_ = json.Unmarshal([]byte(r.State.Nodes["each"].Output), &got)
					want := len(items)
					if !yes {
						want = before
						if r.State.Status != "stopped" || r.State.Summary != "예산을 넘어 사람이 멈췄어요" {
							t.Fatal("a no went on", r.State.Status, r.State.Summary)
						}
					} else if r.State.Status != "succeeded" {
						t.Fatal("not finished", r.State.Status, r.State.Summary)
					}
					if len(tasks) != want || len(slices.Compact(tasks)) != want || want > 0 && len(got) != len(items) || r.State.Nodes["each"].Tokens != int64(120*want) || r.State.Nodes["each"].Runs > 1 {
						t.Fatal("items", tasks, len(got), r.State.Nodes["each"])
					}
					for i, item := range got {
						if out, _ := item["output"].(string); i < want != strings.HasSuffix(out, "|"+items[i].(string)) {
							t.Fatal("result of an item", i, out)
						}
					}
				})
			}
		}
	}
}

// When the finished items cannot be kept as a list to go on from, the loop does not ask for something it could only do
// by paying them again: it stops, says why and leaves what it has.
func TestLoopOverItsLimitWithLongResults(t *testing.T) {
	one, _ := prices.Cost("opus 5.5", 100, 20)
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Model: "opus 5.5", Budget: &AgentBudget{AskOverUSD: 44.5 * one}}}
	e, _ := budgetEngine(t, ex, wf("w", chain(node("each", "loop", "path", "items"), node("body", "expert", "expert", "ex"))))
	log := fakeAI(t, e)
	items := make([]any, 48)
	for i := range items {
		items[i] = fmt.Sprintf("%02d %s", i, strings.Repeat("가", 400))
	}
	r := runOnce(t, e, "w", map[string]any{"items": items})
	st, n := r.State.Nodes["each"], len(specs(t, log))
	if r.State.Status != "failed" || n <= 40 || n >= 48 || !strings.Contains(st.Error, fmt.Sprintf("48개 중 %d개까지", n)) || !strings.Contains(st.Output, "00 가가") {
		t.Fatal(r.State.Status, r.State.Waiting, n, st.Error, len(st.Output))
	}
}

// A loop that fails at one item keeps what the others made.
func TestFailedLoopKeepsItsItems(t *testing.T) {
	e, _ := budgetEngine(t, wf("w", chain(node("each", "loop", "path", "items"), node("body", "ai", "goal", "{{input}}"))))
	fakeAI(t, e)
	r := runOnce(t, e, "w", map[string]any{"items": []any{"하나", "FAIL", "셋"}})
	var got []map[string]any
	_ = json.Unmarshal([]byte(r.State.Nodes["each"].Output), &got)
	if r.State.Status != "failed" || !strings.HasPrefix(r.State.Nodes["each"].Error, "loop_item: item 1") || len(got) != 3 || got[0] == nil || got[1] != nil || got[2] == nil {
		t.Fatal(r.State.Status, r.State.Nodes["each"])
	}
}

// A test run calls no model, and an empty list has nothing to pay: neither asks about money.
func TestLoopWithoutCallsAsksNothing(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	for trigger, items := range map[string][]any{"test": {"하나", "둘"}, "manual": {}} {
		e, fs := budgetEngine(t, ex, wf("w", chain(node("each", "loop", "path", "items"), node("body", "expert", "expert", "ex"), node("after", "code", "lang", "sh", "code", "cat"))))
		fs.meetings.spend["ex"] = 5.2
		log := fakeAI(t, e)
		r, err := e.StartRun(context.Background(), "w", trigger, map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		if r = driven(t, e, r.ID); r.State.Status != "succeeded" || len(specs(t, log)) != 0 {
			t.Fatal(trigger, r.State.Status, r.State.Waiting, r.State.Summary, len(specs(t, log)))
		}
	}
}
