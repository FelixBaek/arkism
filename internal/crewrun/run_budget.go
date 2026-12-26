package crewrun

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/FelixBaek/arkism/internal/prices"
)

// Money of a run. Every AI call says what it worked for (origin), and a step asks a person before it goes over a limit
// of an expert it works for (askBudget). All figures are estimates at list price; a model without a price costs nothing.

type originTriggerKey struct{}

// originContext remembers what set off the outermost run (a person, a schedule, Discord), so the calls of the runs and
// meetings it starts count for that and not for "call".
func (e *Engine) originContext(ctx context.Context, run Run) context.Context {
	if _, ok := ctx.Value(originTriggerKey{}).(string); ok {
		return ctx
	}
	trigger := run.State.Trigger
	if root := run.State.RootID; root != "" && root != run.ID {
		if r, err := e.Store.GetRun(ctx, root); err == nil {
			trigger = r.State.Trigger
		}
	}
	return context.WithValue(ctx, originTriggerKey{}, trigger)
}

func originTrigger(ctx context.Context, own string) string {
	if t, ok := ctx.Value(originTriggerKey{}).(string); ok {
		return t
	}
	return own
}

// origin is what the AI calls of a step work for. kind agent is a call to an expert by its name.
func (x *runExec) origin(ctx context.Context, n Node) map[string]string {
	o := map[string]string{"kind": "workflow", "workflow_id": x.run.State.CrewID, "run_id": x.run.ID, "node_id": n.ID,
		"trigger": originTrigger(ctx, x.run.State.Trigger)}
	called := x.calledExpert()
	if id := strings.TrimSpace(n.Config["expert"]); n.Type == "expert" && id != called {
		return originFor(o, id)
	}
	if called != "" {
		o["kind"], o["agent_id"] = "agent", called
	}
	return o
}

// originFor is origin for a call that a step hands to a saved expert.
func originFor(origin map[string]string, expert string) map[string]string {
	if expert == "" || origin == nil {
		return origin
	}
	o := maps.Clone(origin)
	o["kind"], o["agent_id"] = "workflow", expert
	return o
}

// calledExpert is the expert this run answers for: the one called by @name, or the one that works by this workflow.
func (x *runExec) calledExpert() string {
	if x.run.State.SourceType == "agent" {
		return x.run.State.CrewID
	}
	items := x.run.State.Definitions
	if x.run.State.InvocationMode != "flow" {
		x.e.mu.Lock()
		defer x.e.mu.Unlock()
		items = x.e.crew
	}
	for id, it := range items {
		if it.Crew.Type == "agent" && it.Crew.Workflow != "" && crewKey(it.Crew.Workflow) == crewKey(x.item.Crew.Handle) {
			return id
		}
	}
	return ""
}

// pay adds the cost of a finished loop item to what the run spent.
func (x *runExec) pay(cost float64) {
	x.mu.Lock()
	x.spent += cost
	x.mu.Unlock()
}

// askBudget is the question a person answers before a step or a loop's next item may go over a money limit of its
// expert, of a worker or of the expert the run answers for; nil when it may start. s is the call, whose instructions
// and task are the least it costs. One yes covers the rest of the run, as in a meeting.
func (x *runExec) askBudget(ctx context.Context, n Node, s aiSpec) *Waiting {
	x.mu.Lock()
	agreed, spent := x.budgetOK, x.spent
	x.mu.Unlock()
	if agreed {
		return nil
	}
	least, _ := prices.Cost(s.Model, prices.EstimateTokens(s.Instructions+"\n"+s.Task), 0)
	var month map[string]float64
	for _, id := range x.payers(n) {
		it, _ := x.e.roleItem(ctx, id)
		b, name := it.Crew.Budget, cmp.Or(it.Crew.Name, id)
		if b == nil {
			continue
		}
		if b.MonthlyUSD > 0 && month == nil {
			month = x.monthSpend(ctx)
		}
		if b.MonthlyUSD > 0 && month[id] >= b.MonthlyUSD {
			return &Waiting{Kind: "budget", Question: fmt.Sprintf("%s의 월 예산 $%.2f에 닿았어요 (추정). 이번 실행을 계속할까요?", name, b.MonthlyUSD)}
		}
		if b.AskOverUSD > 0 && spent+least >= b.AskOverUSD {
			return &Waiting{Kind: "budget", Question: fmt.Sprintf("이 실행이 %s의 확인 기준 $%.2f를 넘어요 (추정). 계속할까요?", name, b.AskOverUSD)}
		}
	}
	return nil
}

// payers are the experts whose limits a step keeps.
func (x *runExec) payers(n Node) []string {
	var ids []string
	if n.Type == "expert" {
		ids = append(ids, strings.TrimSpace(n.Config["expert"]))
	}
	if n.Config["collab"] == "on" {
		var workers []collabWorker
		_ = json.Unmarshal([]byte(n.Config["workers"]), &workers)
		for _, w := range workers {
			ids = append(ids, w.Expert)
		}
	}
	return append(ids, x.calledExpert())
}

// monthSpend is each expert's estimated spend of the last 30 days. When it cannot be read the monthly limits do not
// stop the run, as in a meeting.
func (x *runExec) monthSpend(ctx context.Context) map[string]float64 {
	if x.e.Meetings == nil {
		return map[string]float64{}
	}
	spend, err := x.e.Meetings.AgentSpend(ctx)
	if err != nil {
		x.e.log().Warn("agent spend", "run_id", x.run.ID, "error", err.Error())
	}
	if spend == nil {
		spend = map[string]float64{}
	}
	return spend
}

// loadBudget sets what the run spent and what a person allowed before this drive. A stored step keeps its last tokens
// and its model, so a step that ran again counts as often as it ran.
func (x *runExec) loadBudget() {
	for id, st := range x.run.State.Nodes {
		if st.Tokens == 0 {
			continue
		}
		out := decodeStored(st.Output)
		model := ""
		items, loop := out.([]any)
		if !loop {
			items = []any{out}
		}
		for _, item := range items {
			m, _ := item.(map[string]any)
			said, _ := m["model"].(string)
			model = cmp.Or(model, said)
		}
		written := min(st.Tokens, prices.EstimateTokens(summaryOf(out)))
		cost, _ := prices.Cost(cmp.Or(model, x.nodes[id].Config["model"], x.item.Crew.Model, x.e.DefaultModel), st.Tokens-written, written)
		x.spent += cost * float64(max(1, st.Runs))
	}
	for id, d := range x.run.State.Decisions {
		if t := x.nodes[id].Type; d.Approve && t != "approval" && t != "notify" { // those two ask about their own work
			x.budgetOK = true
		}
	}
}

// cost is the call's price: what the runner says, else its tokens at list price.
func (a aiAnswer) cost() float64 {
	if a.Usage == nil {
		return 0
	}
	if a.Usage.CostUSD != nil {
		return *a.Usage.CostUSD
	}
	cost, _ := prices.Cost(a.Model, a.Usage.InputTokens, a.Usage.OutputTokens)
	return cost
}
