package crewrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/flowresult"
)

// Engine runs graphs. Progress lives in the runs API after every node change,
// so a restart resumes waiting runs and settles interrupted ones.
//
// Scheduling rule: a pending node is decided once every source of its
// incoming edges is finished (done, skipped or failed). An edge is followed
// when its source is done and the edge has no port, or its port equals the
// branch the source took ("yes"/"no" for condition, "approve"/"reject" for
// approval). A decided node runs if at least one incoming edge is followed,
// otherwise it is skipped; nodes without incoming edges are roots and get the
// trigger input. A node with one followed edge gets that source's output (after
// an approval: what was approved, see handed); with several (and always for
// merge) it gets an object keyed by source node id.
// Nodes whose config "access" is "read" run together with other ready read
// nodes; every other node runs alone.
//
// Back edges (max > 0) are left out of that rule: when a node ends on a back
// edge's port, the edge's target and every node after it go back to pending,
// at most max times per edge (see followBacks).
type Engine struct {
	Store Store
	Now   func() time.Time
	Loc   *time.Location
	Log   *slog.Logger
	// DefaultModel runs AI nodes when neither the node nor the workflow names a model.
	DefaultModel string
	// Runner is the AI node command prefix; the engine appends
	// "run-node --json" and writes the node spec as JSON on stdin.
	Runner      []string
	Sandbox     []string
	GH          string
	KeysFile    string
	NotifyFile  string
	NotifyScope string // "<workspace>/<project>": the runner's own destinations in NotifyFile
	HooksFile   string
	PublicURL   string
	TelegramAPI string
	HTTP        *http.Client
	CodeTimeout time.Duration
	// Admit, when set, holds the desktop's update gate open while a run is driven; an error leaves the run for the next poll.
	Admit func() (func(), error)

	// Traces records each finished run as an execution trace with its own producer credential and
	// hands the receipt to Sinks (see receipts.go); either unset leaves runs untraced.
	Traces *Client
	Sinks  []ReceiptSink

	// Meetings drives team meetings when set (FromEnv sets the Arkism client).
	Meetings MeetingStore
	// MeetingAI replaces the run-node call of a meeting turn (tests).
	MeetingAI func(context.Context, aiSpec) (aiAnswer, error)

	lease  string // this process's meeting lease token
	name   string // this process in the schedule runs it starts (see process)
	mu     sync.Mutex
	crew   map[string]CrewItem
	active map[string]bool
	// stepMeetings: meetings a workflow step holds, or left open when it ended.
	stepMeetings map[string]stepMeeting
	fired        map[string]*firing // schedules, by workflow ID; only FireSchedules touches it and plans
	plans        map[Trigger]plan
	wg           sync.WaitGroup
	// Tests may shorten these intervals; production uses 3 s polls and 20 s renewals.
	flowPollInterval  time.Duration
	flowRenewInterval time.Duration
}

var errStopped = errors.New("run stopped elsewhere")

const maxStored = 20000

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func (e *Engine) httpClient() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

// httpClientFor is httpClient with its overall timeout raised to at least d, so a
// node's own timeout (http `timeout`) is not cut short by the
// daemon client's 60 s.
func (e *Engine) httpClientFor(d time.Duration) *http.Client {
	c := e.httpClient()
	if c.Timeout == 0 || c.Timeout >= d {
		return c
	}
	cp := *c
	cp.Timeout = d
	return &cp
}

// LoadCrew refreshes the crew items from Arkism.
func (e *Engine) LoadCrew(ctx context.Context) error {
	items, err := e.Store.ListCrew(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]CrewItem, len(items))
	for _, it := range items {
		m[it.ID] = it
	}
	e.mu.Lock()
	e.crew = m
	e.mu.Unlock()
	return nil
}

func (e *Engine) item(id string) (CrewItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	it, ok := e.crew[id]
	return it, ok
}

// current is the item as Arkism has it now; the definitions in memory are up to a minute old.
func (e *Engine) current(ctx context.Context, id string) (CrewItem, bool, error) {
	if err := e.LoadCrew(ctx); err != nil {
		return CrewItem{}, false, err
	}
	it, ok := e.item(id)
	return it, ok, nil
}

func crewKey(h string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(h), "$"), " ", ""))
}

// workflow is the live workflow called handle.
func (e *Engine) workflow(handle string) (CrewItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, it := range e.crew {
		if it.Crew.Type == "workflow" && crewKey(it.Crew.Handle) == crewKey(handle) {
			return it, true
		}
	}
	return CrewItem{}, false
}

// graphFor is the graph a workflow runs.
func graphFor(it CrewItem) (*Graph, error) {
	if it.Crew.Type != "workflow" {
		return nil, fmt.Errorf("%s is not runnable", it.Crew.Type)
	}
	if it.Crew.Graph == nil || len(it.Crew.Graph.Nodes) == 0 {
		return nil, fmt.Errorf("workflow %s has no graph", it.ID)
	}
	return it.Crew.Graph, nil
}

// StartRun creates a run of a workflow; Drive executes it.
func (e *Engine) StartRun(ctx context.Context, crewID, trigger string, input any) (Run, error) {
	return e.startRun(ctx, "", crewID, trigger, input)
}

func (e *Engine) startRun(ctx context.Context, requestID, crewID, trigger string, input any) (Run, error) {
	it, ok := e.item(crewID)
	if !ok {
		return Run{}, fmt.Errorf("no live crew item %s", crewID)
	}
	g, err := graphFor(it)
	if err != nil {
		return Run{}, err
	}
	nodes := make(map[string]*NodeState, len(g.Nodes))
	for _, n := range g.Nodes {
		nodes[n.ID] = &NodeState{Status: "pending"}
	}
	if input == nil {
		input = map[string]any{}
	}
	return e.Store.CreateRun(ctx, RunState{CrewID: it.ID, CrewRevision: it.Revision, Trigger: trigger, Status: "running",
		Input: encodeStored(input), Nodes: nodes, RequestID: requestID})
}

func (e *Engine) claim(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil {
		e.active = map[string]bool{}
	}
	if e.active[id] {
		return false
	}
	e.active[id] = true
	return true
}

func (e *Engine) release(id string) {
	e.mu.Lock()
	delete(e.active, id)
	e.mu.Unlock()
}

// Go drives a run in the background; Wait waits for all of them.
func (e *Engine) Go(ctx context.Context, id string) {
	release := func() {}
	if e.Admit != nil {
		r, err := e.Admit()
		if err != nil {
			return
		}
		release = r
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer release()
		if err := e.Drive(ctx, id); err != nil && ctx.Err() == nil {
			e.log().Warn("crew run", "run_id", id, "error", err.Error())
		}
	}()
}

func (e *Engine) Wait() { e.wg.Wait() }

// Drive advances one run until it finishes, waits or the context ends.
func (e *Engine) Drive(ctx context.Context, id string) (err error) {
	if !e.claim(id) {
		return nil
	}
	defer e.release(id)
	run, err := e.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if terminal(run.State.Status) {
		return nil
	}
	ctx = e.originContext(ctx, run)
	var flow *flowExecution
	if run.State.InvocationMode == "flow" {
		run, flow, err = e.beginFlow(ctx, run)
		if err != nil {
			if apiCode(err) == "revision_conflict" { // another engine owns the lease
				return nil
			}
			return err
		}
		defer flow.close()
		ctx = flow.ctx
		if terminal(run.State.Status) {
			return nil
		}
	}
	x := &runExec{e: e, run: run, flow: flow}
	if flow != nil {
		defer func() { err = flow.finish(x, err) }()
	}
	return x.advance(ctx)
}

func (x *runExec) advance(ctx context.Context) error {
	e, flow := x.e, x.flow
	if flow != nil && x.run.State.Definition == nil {
		return x.finish(ctx, "failed", "flow_definition_missing: the pinned definition is unavailable", "")
	}
	it, err := x.definition(ctx)
	if errors.Is(err, errNoDefinition) {
		return x.finish(ctx, "failed", err.Error(), "")
	}
	if err != nil {
		return err
	}
	g, err := graphFor(it)
	if err != nil {
		return x.finish(ctx, "failed", "no_graph: "+err.Error(), "")
	}
	x.item = it
	x.index(g)
	x.keepStored()
	x.loadBudget(ctx)
	// The deadline counts from the first drive; it is stored with the next save.
	if l := it.Crew.Limits; l != nil && l.MaxMinutes > 0 && x.run.State.Deadline == nil {
		t := e.now().UTC().Add(time.Duration(l.MaxMinutes) * time.Minute).Truncate(time.Millisecond)
		x.run.State.Deadline = &t
	}
	if flow != nil && e.flowExpired(x.run.State) {
		flow.cancel(errFlowDeadline)
		return errFlowDeadline
	}
	if err := x.settleInterrupted(ctx); err != nil {
		return err
	}
	if err := x.loop(ctx); !errors.Is(err, errStopped) {
		return err
	}
	return nil
}

var errNoDefinition = errors.New("시작할 때의 워크플로우를 찾지 못해 멈췄어요. 그사이 지웠거나 여러 번 고쳤어요. 다시 실행해 주세요")

// definition is the workflow the run started with: pinned in the run (@name), the live one, or the one a later save
// replaced.
func (x *runExec) definition(ctx context.Context) (CrewItem, error) {
	st := x.run.State
	if st.InvocationMode == "flow" && st.Definition != nil {
		return CrewItem{ID: st.CrewID, Revision: st.CrewRevision, Crew: *st.Definition}, nil
	}
	if it, ok := x.e.item(st.CrewID); ok && it.Revision == st.CrewRevision {
		return it, nil
	}
	if s, ok := x.e.Store.(VersionStore); ok {
		kept, err := s.CrewVersions(ctx, st.CrewID)
		var refused *APIError
		if err != nil && !(errors.As(err, &refused) && refused.Status == http.StatusNotFound) {
			return CrewItem{}, err
		}
		for _, it := range kept {
			if it.Revision == st.CrewRevision {
				return it, nil
			}
		}
	}
	return CrewItem{}, errNoDefinition
}

func terminal(s string) bool { return s == "succeeded" || s == "failed" || s == "stopped" }

// runExec is one run being driven.
type runExec struct {
	e     *Engine
	flow  *flowExecution
	mu    sync.Mutex
	run   Run
	item  CrewItem
	nodes map[string]Node
	order []string
	in    map[string][]Edge // forward edges only
	out   map[string][]Edge // forward edges only
	back  map[string][]Edge // back edges (max > 0) by source
	// traced: this run's end was already handed to recordFinished
	traced bool
	// spent is the run's estimated cost so far; budgetOK: a person let it go over a money limit (run_budget.go)
	spent    float64
	budgetOK bool
	asked    sync.Map // the model calls of this drive (reserveCall)
	// stored is each node as the server has it: what a refused save may keep (dropOutputs)
	stored map[string]NodeState
	// events: 진행 알림 moments waiting for the next stored save (progress.go)
	events  []progressEvent
	sending chan struct{} // the last batch of notices still being sent
}

func (x *runExec) index(g *Graph) {
	x.nodes, x.in, x.out, x.back = map[string]Node{}, map[string][]Edge{}, map[string][]Edge{}, map[string][]Edge{}
	deg := map[string]int{}
	for _, n := range g.Nodes {
		x.nodes[n.ID] = n
		deg[n.ID] = 0
		if x.run.State.Nodes == nil {
			x.run.State.Nodes = map[string]*NodeState{}
		}
		if x.run.State.Nodes[n.ID] == nil {
			x.run.State.Nodes[n.ID] = &NodeState{Status: "pending"}
		}
	}
	for _, ed := range g.Edges {
		if ed.Max > 0 {
			x.back[ed.From] = append(x.back[ed.From], ed)
			continue
		}
		x.in[ed.To] = append(x.in[ed.To], ed)
		x.out[ed.From] = append(x.out[ed.From], ed)
		deg[ed.To]++
	}
	// Kahn's order, ties in graph order, so runs are deterministic.
	for len(x.order) < len(g.Nodes) {
		progressed := false
		for _, n := range g.Nodes {
			if deg[n.ID] == 0 && !slices.Contains(x.order, n.ID) {
				x.order = append(x.order, n.ID)
				for _, ed := range x.out[n.ID] {
					deg[ed.To]--
				}
				progressed = true
			}
		}
		if !progressed { // cycle: the server refuses these; stop rather than spin
			break
		}
	}
}

func (x *runExec) state(id string) *NodeState { return x.run.State.Nodes[id] }

// settleInterrupted handles nodes left "running" by a stopped engine: read
// nodes run again, anything else fails the run instead of repeating a side effect.
func (x *runExec) settleInterrupted(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	const reason = "interrupted: 이 단계를 하는 동안 실행기가 멈췄어요. 이미 바꾼 것이 있을 수 있어 다시 하지 않았어요. 확인한 뒤 다시 실행해 주세요"
	changed, cut := false, []string{}
	for id, st := range x.run.State.Nodes {
		if st.Status != "running" {
			continue
		}
		changed = true
		n := x.nodes[id]
		if x.recoverableNode(n) {
			st.Status, st.StartedAt = "pending", nil
			if (x.stepBackend(n) != "" || x.flow != nil && flowSameAttempt(n)) && st.Runs > 0 {
				st.Runs-- // the resumed start asks the runner about the same task (same key) instead of starting another
			}
			continue
		}
		st.Status, st.Error = "failed", reason
		x.stamp(st)
		cut = append(cut, x.title(id))
	}
	if len(cut) > 0 {
		slices.Sort(cut)
		x.closeRun("failed", strings.Join(cut, ", ")+" "+reason)
	}
	if !changed {
		return nil
	}
	return x.saveLocked(ctx, "")
}

func (x *runExec) recoverableNode(n Node) bool {
	return n.Config["access"] == "read" || x.flow != nil && (flowChildNode(n) || slices.Contains([]string{"start", "end", "condition", "merge", "wait", "ai_once", "loop", "expert", "notify"}, n.Type))
}

func (x *runExec) stamp(st *NodeState) {
	t := x.e.now().UTC().Truncate(time.Millisecond)
	if st.Status == "running" {
		st.StartedAt = &t
	} else {
		st.FinishedAt = &t
	}
}

// closeRun ends the run and skips whatever never ran.
func (x *runExec) closeRun(status, summary string) {
	summary = cutText(summary, flowresult.SummaryLimit)
	if !terminal(x.run.State.Status) {
		switch status {
		case "failed":
			x.progress("fail", "실패: "+cmp.Or(summary, "이유를 알 수 없어요"))
		case "succeeded":
			x.progress("end", "끝: "+cmp.Or(summary, x.run.State.Summary, "마쳤어요"))
		case "stopped":
			x.progress("end", "멈춤: "+cmp.Or(summary, "중간에 멈췄어요"))
		}
	}
	x.run.State.Status, x.run.State.Waiting = status, nil
	if summary != "" {
		x.run.State.Summary = summary
	}
	for _, st := range x.run.State.Nodes {
		if st.Status == "pending" || st.Status == "waiting" {
			st.Status = "skipped"
		}
	}
}

func (x *runExec) finish(ctx context.Context, status, errMsg, summary string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if errMsg != "" && summary == "" {
		summary = errMsg
	}
	x.closeRun(status, summary)
	return x.saveLocked(ctx, "")
}

// keepStored remembers the nodes as the server has them now.
func (x *runExec) keepStored() {
	x.stored = make(map[string]NodeState, len(x.run.State.Nodes))
	for id, st := range x.run.State.Nodes {
		x.stored[id] = *st
	}
}

// saveLocked persists the run. On a revision conflict it re-reads: a run
// finished elsewhere (a person stopped it) ends the drive; otherwise the
// engine's progress wins on the fresh revision. A refused output (looks like
// a credential, does not fit) is withheld and the node fails; the results the
// server took before stay.
func (x *runExec) saveLocked(ctx context.Context, node string) error {
	wait, refused := time.Second, 0
	for attempt := 0; attempt < 8; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := x.e.Store.UpdateRun(ctx, x.run)
		if err == nil {
			x.run.Revision, x.run.State.Decisions, x.run.State.Deadline = r.Revision, r.State.Decisions, r.State.Deadline
			x.run.State.CancelRequested = r.State.CancelRequested
			x.keepStored()
			if terminal(x.run.State.Status) && !x.traced {
				x.traced = true
				x.e.recordFinished(ctx, x.run, x.nodes)
			}
			x.flushProgress()
			return nil
		}
		switch apiCode(err) {
		case "revision_conflict":
			fresh, gerr := x.e.Store.GetRun(ctx, x.run.ID)
			if gerr != nil {
				if wait, gerr = awaitStore(ctx, wait, gerr); gerr != nil {
					return gerr
				}
				continue // the write is refused again, and the run read again
			}
			if terminal(fresh.State.Status) {
				return errStopped
			}
			if x.flow != nil && fresh.State.CancelRequested && x.run.State.Status != "stopped" {
				x.flow.cancel(errFlowCancelled)
				return errFlowCancelled
			}
			x.run.Revision, x.run.State.Decisions = fresh.Revision, fresh.State.Decisions
			x.run.State.CancelRequested = fresh.State.CancelRequested
			if fresh.State.Deadline != nil { // moved on by an answer that came while other steps were at work
				x.run.State.Deadline = fresh.State.Deadline
			}
		case "secret_detected":
			// The credential may sit in the output or error of any node the
			// server has not taken yet, or in the summary copied from one.
			x.dropOutputs(node, true, refused > 0, "secret_detected: the output looked like a credential and was not stored",
				"secret_detected: an output looked like a credential and was not stored")
			refused++
		case "invalid_request":
			// The server refused the progress. End the run rather than leave it
			// "running" with nothing driving it, and keep what people paid for:
			// every result when the state was at fault, else (outputs too large
			// for the run, say) those the server took before.
			if refused == 0 {
				x.closeRefused("store_refused: the run's progress could not be stored; the results so far are kept")
			} else {
				x.dropOutputs(node, false, refused > 1, "store_refused: the result could not be stored",
					"store_refused: the run's progress could not be stored, so outputs were dropped")
			}
			refused++
		default:
			// shortcut: about 4 minutes in all; a longer outage needs an engine restart.
			if wait, err = awaitStore(ctx, wait, err); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("save run %s: gave up", x.run.ID)
}

// awaitStore pauses before the next try of a save and returns the pause after it, so a short server outage does not
// leave the run "running" with nothing driving it. A refusal that stays is returned at once.
func awaitStore(ctx context.Context, wait time.Duration, err error) (time.Duration, error) {
	var refused *APIError
	if errors.As(err, &refused) && !transient(err) {
		return 0, err
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(wait):
	}
	return min(2*wait, time.Minute), nil
}

// dropOutputs clears the outputs the server has not taken yet, or all of them
// (and errors too, when they may hold what was refused), fails the node being
// saved and ends the run.
func (x *runExec) dropOutputs(node string, errorsToo, all bool, nodeErr, summary string) {
	for id, st := range x.run.State.Nodes {
		// A decided approval's output is the person's {approved, note}, never a
		// credential; the server refuses a done approval without it.
		if n, ok := x.nodes[id]; ok && n.Type == "approval" && st.Status == "done" {
			continue
		}
		if was := x.stored[id]; !all && st.Output == was.Output && st.Error == was.Error {
			continue
		}
		st.Output = ""
		if errorsToo {
			st.Error = ""
		}
	}
	if st := x.state(node); st != nil {
		st.Status, st.Error = "failed", nodeErr
	}
	x.closeRefused(summary)
}

// closeRefused fails a run whose progress was refused, also one that was about to end another way.
func (x *runExec) closeRefused(summary string) {
	x.run.State.Status, x.run.State.Summary = "running", ""
	x.events = nil // queued notices may quote the refused text
	x.closeRun("failed", summary)
}

func (x *runExec) decided(id string) (ready, followed bool, sources []string) {
	ready = true
	for _, ed := range x.in[id] {
		src := x.state(ed.From)
		switch src.Status {
		case "done":
			if ed.Port == "" || ed.Port == src.Port {
				followed = true
				sources = append(sources, ed.From)
			}
		case "skipped", "failed":
		default:
			ready = false
		}
	}
	if len(x.in[id]) == 0 {
		followed = true
	}
	return ready, followed, sources
}

// inputFor builds a node's input from the outputs it follows.
// next splits the pending nodes into ready ones and ones to skip. A one-node run (only) readies that node and
// skips every other one.
func (x *runExec) next(only string) (ready, skip []string) {
	for _, id := range x.order {
		if x.state(id).Status != "pending" {
			continue
		}
		if only != "" {
			if id == only {
				ready = append(ready, id)
			} else {
				skip = append(skip, id)
			}
			continue
		}
		ok, followed, _ := x.decided(id)
		switch {
		case ok && followed:
			ready = append(ready, id)
		case ok:
			skip = append(skip, id)
		}
	}
	return ready, skip
}

func (x *runExec) inputFor(id string) any {
	if x.run.State.Only == id {
		return x.given()
	}
	_, _, sources := x.decided(id)
	if len(x.in[id]) == 0 {
		return x.given()
	}
	if len(sources) == 1 && x.nodes[id].Type != "merge" {
		return x.handed(sources[0])
	}
	m := map[string]any{}
	for _, s := range sources {
		m[s] = x.handed(s)
		if a, ok := m[s].(approvedInput); ok && x.beside(s, sources) {
			m[s] = a.said // the approved value is in this join already
		}
	}
	return m
}

// given is what the run started with, as its steps see it.
func (x *runExec) given() any {
	v := decodeStored(x.run.State.Input)
	if m, ok := v.(map[string]any); ok && x.run.State.Trigger == "schedule" {
		delete(m, "runner") // scheduleInput.Runner
	}
	return v
}

// handed is what a finished node gives the nodes after it: its output, but an approval gives what the person
// approved. That is the approval's own input, unchanged since: a source that runs again makes it ask again
// (followBacks). A condition and a wait pass it on.
func (x *runExec) handed(id string) any {
	st := x.state(id)
	out := decodeStored(st.Output)
	switch x.nodes[id].Type {
	case "approval":
		said, _ := out.(map[string]any)
		v := approvedValue(x.inputFor(id))
		if text := textOf(v); st.Port == "approve" && text != "" && text != "{}" { // else there was nothing to approve
			return approvedInput{v, said}
		}
	case "condition", "wait":
		if in, ok := x.inputFor(id).(approvedInput); ok {
			return in
		}
	}
	return out
}

// beside tells whether every source the node followed is one of these.
func (x *runExec) beside(id string, sources []string) bool {
	_, _, from := x.decided(id)
	return len(from) > 0 && !slices.ContainsFunc(from, func(s string) bool { return !slices.Contains(sources, s) })
}

// approvedInput is an approved value with the person's {approved, note}. As text it is the value; by path both can
// be read; as JSON (a script's stdin, a stored output) it is one object, with a value that is no object as "output".
// A field that the value has itself stays the value's.
type approvedInput struct {
	value any
	said  map[string]any
}

func (a approvedInput) at(key string) any {
	object, ok := a.value.(map[string]any)
	if _, own := object[key]; !own {
		if v, said := a.said[key]; said {
			return v
		}
	}
	if !ok && key == "output" {
		return a.value
	}
	return walkPath(a.value, []string{key})
}

func (a approvedInput) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	maps.Copy(m, a.said)
	if v, ok := a.value.(map[string]any); ok {
		maps.Copy(m, v)
	} else {
		m["output"] = a.value
	}
	return json.Marshal(m)
}

// approvedValue is the value itself, without the person's words when it carries them.
func approvedValue(v any) any {
	if a, ok := v.(approvedInput); ok {
		return a.value
	}
	return v
}

// startLocked marks a batch running and returns each node's input.
func (x *runExec) startLocked(batch []string) map[string]any {
	inputs := map[string]any{}
	for _, id := range batch {
		inputs[id] = x.inputFor(id)
		s := x.state(id)
		s.Status, s.Error = "running", ""
		if b := x.stepBackend(x.nodes[id]); b != "" {
			s.Backend = map[string]any{"backend": b, "state": "starting"} // the host runner's trace replaces it at the end
		}
		s.Runs++
		x.stamp(s)
	}
	return inputs
}

func (x *runExec) loop(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		x.mu.Lock()
		st := x.run.State
		if terminal(st.Status) {
			x.mu.Unlock()
			return nil
		}
		if st.Status == "waiting" {
			resumed, err := x.resumeLocked(ctx)
			x.mu.Unlock()
			if err != nil || !resumed {
				return err
			}
			continue
		}
		ready, settled := x.settleTurn()
		if settled {
			// Saved before a step starts again: the server drops an approval's old answer when it sees it pending.
			err := x.saveLocked(ctx, "")
			x.mu.Unlock()
			if err != nil {
				return err
			}
			continue
		}
		if len(ready) == 0 {
			err := x.completeState(ctx, x.lastSummary())
			if err == nil {
				err = x.saveLocked(ctx, "")
			}
			x.mu.Unlock()
			return err
		}
		batch := ready[:1]
		if x.concurrent(ready[0]) {
			batch = nil
			for _, id := range ready {
				if x.concurrent(id) {
					batch = append(batch, id)
				}
			}
		}
		if msg := x.overLimit(len(batch)); msg != "" {
			x.closeRun("failed", msg)
			err := x.saveLocked(ctx, "")
			x.mu.Unlock()
			return err
		}
		if !slices.ContainsFunc(x.order, func(id string) bool { s := x.state(id); return s.Status == "done" || s.Runs > 0 }) {
			x.progress("start", "시작했어요")
		}
		inputs := x.startLocked(batch)
		err := x.saveLocked(ctx, "")
		x.mu.Unlock()
		if err != nil {
			return err
		}
		var wg sync.WaitGroup
		errs := make([]error, len(batch))
		for i, id := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = x.runNode(ctx, id, inputs[id])
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			return err
		}
	}
}

// settleTurn takes the open back edges, else it skips the steps that cannot run any more; settled is true for both. When
// neither is left, ready are the steps that can start.
func (x *runExec) settleTurn() (ready []string, settled bool) {
	if edges := x.openBacks(); len(edges) > 0 {
		x.followBacks(edges)
		return nil, true
	}
	ready, skip := x.next(x.run.State.Only)
	for _, id := range skip {
		x.state(id).Status = "skipped"
	}
	return ready, len(skip) > 0
}

// concurrent: read nodes may share a turn, except kinds that wait, repeat
// another node or end the run.
func (x *runExec) concurrent(id string) bool {
	n := x.nodes[id]
	if x.flow != nil && flowChildNode(n) {
		return false
	}
	switch n.Type {
	case "approval", "wait", "loop", "end":
		return false
	}
	return n.Config["access"] == "read"
}

// overLimit names the limit that starting n more nodes would break, or "".
func (x *runExec) overLimit(n int) string {
	if d := x.run.State.Deadline; d != nil && x.e.now().After(*d) {
		return "time_limit: 정해 둔 실행 시간이 지났어요"
	}
	l := x.item.Crew.Limits
	if l == nil || l.MaxSteps == 0 {
		return ""
	}
	total := n
	for _, st := range x.run.State.Nodes {
		total += st.Runs
	}
	if total > l.MaxSteps {
		return fmt.Sprintf("step_limit: 단계 한도 %d번을 넘었어요", l.MaxSteps)
	}
	return ""
}

func (x *runExec) title(id string) string { return cmp.Or(x.nodes[id].Title, id) }

// backEdge is the back edge for the port a node ended on (no port: an edge without one).
func (x *runExec) backEdge(id string) (Edge, bool) {
	i := slices.IndexFunc(x.back[id], func(ed Edge) bool { return ed.Port == x.state(id).Port })
	if i < 0 || x.run.State.Only != "" {
		return Edge{}, false
	}
	return x.back[id][i], true
}

// openBacks are the back edges that finished steps have still to take. They are taken between turns, when no step is at
// work or asks a person: a step that is reset under way would keep its result for the old round, and a run cannot wait
// on a step that was reset. An edge over its own step leaves that step pending, so while the step is done the edge is
// open, also after a restart; for an edge to another branch the stamps tell. The body of a loop never started itself.
func (x *runExec) openBacks() []Edge {
	var open []Edge
	for _, id := range x.order {
		st := x.state(id)
		ed, ok := x.backEdge(id)
		if !ok || st.Status != "done" || st.Runs == 0 {
			continue
		}
		to := x.state(ed.To)
		if x.behind(ed.To)[id] || to.StartedAt != nil && st.FinishedAt != nil && to.StartedAt.Before(*st.FinishedAt) {
			open = append(open, ed)
		}
	}
	return open
}

// behind is a node with every node after it (forward edges only).
func (x *runExec) behind(id string) map[string]bool {
	todo, seen := []string{id}, map[string]bool{}
	for len(todo) > 0 {
		id, todo = todo[0], todo[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, next := range x.out[id] {
			todo = append(todo, next.To)
		}
	}
	return seen
}

// followBack takes the back edge of a node that ran alone.
func (x *runExec) followBack(id string) {
	if ed, ok := x.backEdge(id); ok {
		x.followBacks([]Edge{ed})
	}
}

// followBacks counts the edges; under their max each target and every node after it go back to pending, other finished
// nodes stay. At a max the run fails.
func (x *runExec) followBacks(edges []Edge) {
	for _, ed := range edges {
		key := ed.From + ">" + ed.To + ":" + ed.Port
		if x.run.State.Loops[key] >= ed.Max {
			x.closeRun("failed", fmt.Sprintf("loop_limit: %s → %s 최대 %d번", x.title(ed.From), x.title(ed.To), ed.Max))
			return
		}
		if x.run.State.Loops == nil {
			x.run.State.Loops = map[string]int{}
		}
		x.run.State.Loops[key]++
	}
	for _, ed := range edges {
		for n := range x.behind(ed.To) {
			st := x.state(n)
			st.Status, st.Port, st.Output, st.Error, st.StartedAt, st.FinishedAt, st.Tokens = "pending", "", "", "", nil, nil, 0
			if t := x.nodes[n].Type; t == "approval" || t == "notify" { // asks again; the server drops the answer too
				delete(x.run.State.Decisions, n)
			}
		}
	}
}

// lastSummary is used when a graph has no end node: the last finished output.
func (x *runExec) lastSummary() string {
	if x.run.State.Summary != "" {
		return ""
	}
	for i := len(x.order) - 1; i >= 0; i-- {
		if st := x.state(x.order[i]); st.Status == "done" && st.Output != "" {
			return summaryOf(x.handed(x.order[i]))
		}
	}
	return ""
}

// deadEnd says why a run ended before its last step: a finished step has lines, but none for how it ended. "" when an
// end step was reached (in a graph without one: any step with no line after it), or when there was only nothing to do.
func (x *runExec) deadEnd() string {
	if x.run.State.Only != "" {
		return ""
	}
	ends := false
	for _, n := range x.nodes {
		ends = ends || n.Type == "end"
	}
	why := ""
	for _, id := range x.order {
		if x.state(id).Status != "done" {
			continue
		}
		if ends && x.nodes[id].Type == "end" || !ends && len(x.out[id]) == 0 {
			return ""
		}
		why = cmp.Or(why, x.noLine(id))
	}
	return why
}

// noLine says why no line was followed after a finished step. "" when one was, and when the missing line says that
// nothing is left to do: the other answer of a condition, an approval or a check that ended well, a research report with
// all it needs, a refusal in a run that has its result already (the quick report before a deeper search).
func (x *runExec) noLine(id string) string {
	n, port, lines := x.nodes[id], x.state(id).Port, x.out[id]
	if len(lines) == 0 || n.Type == "loop" || slices.ContainsFunc(lines, func(e Edge) bool { return e.Port == "" || e.Port == port }) {
		return ""
	}
	switch {
	case n.Type == "approval" && port == "reject" && x.run.State.Summary == "":
		why := fmt.Sprintf("'%s' 단계를 거절해서 여기서 멈췄어요", x.title(id))
		if note := strings.TrimSpace(x.run.State.Decisions[id].Note); note != "" {
			why += ": " + note
		}
		return why
	case n.Type == "code" && port == "fail":
		return fmt.Sprintf("'%s' 단계가 실패로 끝났는데 '실패 시' 선이 없어서 여기서 멈췄어요", x.title(id))
	case port == "" && n.Config["validator"] != "research-report-v1" && (n.Type != "code" || slices.Contains(x.ports(id), "pass")):
		return fmt.Sprintf("'%s' 단계 뒤의 선(%s)을 고를 수 없어서 여기서 멈췄어요", x.title(id), strings.Join(x.ports(id), ", "))
	}
	return ""
}

// result is what an executor hands back.
type result struct {
	out     any
	port    string
	note    string // what a person should know about a step that went well; shown where a failed one says why
	wait    *Waiting
	end     bool
	summary string
	also    map[string]any // other nodes finished by this one (loop body)
	tokens  int64          // AI tokens the node used
	cost    float64        // their estimated price; 0 for a loop, whose items are paid one by one (pay)
	trace   map[string]any // agent-runner trace of a step on a connection
}

type nodeError struct{ code, msg string }

func (n *nodeError) Error() string { return n.code + ": " + n.msg }

func failf(code, format string, a ...any) error { return &nodeError{code, fmt.Sprintf(format, a...)} }

func (x *runExec) runNode(ctx context.Context, id string, input any) error {
	n := x.nodes[id]
	ctx = x.callContext(ctx, id)
	res, err := x.e.execute(ctx, x, n, input)
	if x.expireFlow() {
		return errFlowDeadline
	}
	if errors.Is(err, errFlowChildUnavailable) || errors.Is(err, errFlowAttemptUnavailable) || errors.Is(err, errFlowEffectUnavailable) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err() // leave it running; the next start settles it
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	st := x.state(id)
	// A sibling read node may have ended the run meanwhile; this node's own
	// outcome is still recorded, but it changes the run no further.
	open := !terminal(x.run.State.Status)
	if res.trace != nil {
		st.Backend = res.trace
	}
	x.spent += res.cost
	if n.Type == "loop" && res.out != nil { // also the items finished before a failure or a question
		st.Output, st.Tokens = encodeStored(res.out), res.tokens
	}
	switch {
	case err != nil:
		st.Status, st.Error = "failed", clip(errText(err), 500)
		x.stamp(st)
		if open {
			x.closeRun("failed", strings.TrimSpace(n.Title+" "+st.Error))
		}
	case res.wait != nil && open:
		x.waitLocked(id, res.wait)
	case res.wait != nil:
		st.Status = "skipped"
	default:
		st.Status, st.Port, st.Output, st.Error, st.Tokens = "done", res.port, encodeStored(res.out), clip(res.note, 500), res.tokens
		x.stamp(st)
		for other, out := range res.also {
			o := x.state(other)
			o.Status, o.Output, o.StartedAt = "done", encodeStored(out), st.StartedAt
			x.stamp(o)
		}
		if open && stepNode(n.Type) {
			x.progress("step", strings.TrimSpace("단계 끝: "+x.title(id)+" "+res.note))
		}
		if res.end && open {
			if err := x.completeState(ctx, res.summary); err != nil {
				return err
			}
		}
	}
	return x.saveLocked(ctx, id)
}

// waitLocked parks the run on a step. When another step of this turn is asking already, this one starts again after
// the answer.
func (x *runExec) waitLocked(id string, w *Waiting) {
	st := x.state(id)
	if x.run.State.Status == "waiting" {
		st.Status, st.StartedAt, st.Runs = "pending", nil, max(0, st.Runs-1)
		return
	}
	st.Status, w.NodeID = "waiting", id
	x.run.State.Status, x.run.State.Waiting = "waiting", w
	if w.Kind == "approval" || w.Kind == "budget" {
		x.progress("approval", "확인이 필요해요: "+cmp.Or(w.Question, x.title(id)))
	}
}

func errText(err error) string {
	var ne *nodeError
	if errors.As(err, &ne) {
		return ne.Error()
	}
	return "error: " + err.Error()
}

// resumeLocked continues a waiting run when its condition is met.
func (x *runExec) resumeLocked(ctx context.Context) (bool, error) {
	w := x.run.State.Waiting
	if w == nil {
		x.run.State.Status = "running"
		return true, x.saveLocked(ctx, "")
	}
	st := x.state(w.NodeID)
	if st == nil {
		x.closeRun("failed", "waiting on an unknown node")
		return false, x.saveLocked(ctx, "")
	}
	now := x.e.now()
	switch w.Kind {
	case "child":
		return x.resumeChildLocked(ctx, w.NodeID)
	case "capacity":
		return x.resumeCapacityLocked(ctx, w)
	case "approval":
		if w.EffectID != "" {
			return x.resumeEffectLocked(ctx, w)
		}
		d, ok := x.run.State.Decisions[w.NodeID]
		if !ok {
			return false, nil
		}
		port := "reject"
		if d.Approve {
			port = "approve"
		}
		st.Status, st.Port, st.Output = "done", port, encodeStored(map[string]any{"approved": d.Approve, "note": d.Note})
	case "budget":
		// A person let the step go over budget (it runs now) or stopped the run.
		d, ok := x.run.State.Decisions[w.NodeID]
		if !ok {
			return false, nil
		}
		x.run.State.Waiting = nil
		if !d.Approve {
			st.Status, st.Error = "skipped", "budget: 예산을 넘어 멈췄어요"
			x.closeRun("stopped", "예산을 넘어 사람이 멈췄어요")
			return false, x.saveLocked(ctx, w.NodeID)
		}
		// The step starts again under the same number. Only that start is stored: an older server drops the decision
		// of a step stored as pending.
		x.budgetOK = true
		st.Status, st.StartedAt, st.Runs, x.run.State.Status = "pending", nil, max(0, st.Runs-1), "running"
		return true, nil
	case "wait":
		if w.ResumeAt != nil && now.Before(*w.ResumeAt) {
			return false, nil
		}
		st.Status, st.Output = "done", encodeStored(x.inputFor(w.NodeID))
	case "callback":
		if w.ResumeAt == nil || now.Before(*w.ResumeAt) {
			return false, nil
		}
		st.Status, st.Error = "failed", "callback_timeout: no result arrived in time"
		x.stamp(st)
		x.closeRun("failed", st.Error)
		return false, x.saveLocked(ctx, w.NodeID)
	}
	x.stamp(st)
	x.run.State.Status, x.run.State.Waiting = "running", nil
	x.followBack(w.NodeID)
	x.researchDeclined(w.NodeID)
	return !terminal(x.run.State.Status), x.saveLocked(ctx, w.NodeID)
}

// readyToResume tells the poller whether a waiting run can move.
func readyToResume(r Run, now time.Time) bool {
	w := r.State.Waiting
	if r.State.Status != "waiting" || w == nil {
		return false
	}
	switch w.Kind {
	case "child":
		return r.State.InvocationMode == "flow"
	case "approval", "budget":
		_, ok := r.State.Decisions[w.NodeID]
		return ok
	default:
		return w.ResumeAt != nil && !now.Before(*w.ResumeAt)
	}
}

// encodeStored turns a value into the stored output text (≤ 20000 chars). Of a longer value the longest texts are cut
// (cutTexts). What is long for another reason becomes {"truncated": true, "text": as many first chars as fit}: a list
// that lost items without a word would look whole to a loop.
func encodeStored(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(fmt.Sprint(v))
	}
	s := string(b)
	if utf8.RuneCountInString(s) <= maxStored {
		return s
	}
	if cut := cutTexts(b); cut != "" {
		return cut
	}
	// Re-encoding escapes quotes, backslashes and <>& again, so shrink the
	// kept text until the result fits.
	for n := 19000; ; {
		t, _ := json.Marshal(map[string]any{"truncated": true, "text": clip(s, n)})
		if size := utf8.RuneCount(t); size <= maxStored {
			return string(t)
		} else {
			n = n*maxStored/size - 100
		}
	}
}

// minCutText: a shorter text is a name, a link or an id, which is wrong, not short, when it is cut.
const minCutText = 500

// cutTexts cuts the longest texts of a JSON value to one length until it fits. The value keeps its shape, so a later
// step still finds the fields it names, and an object says "truncated": true. "" when that is not enough.
func cutTexts(raw []byte) string {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	_ = d.Decode(&v)
	if m, ok := v.(map[string]any); ok {
		m["truncated"] = true
	}
	fit := ""
	sort.Search(maxStored-minCutText+1, func(less int) bool {
		b, _ := json.Marshal(cutLonger(v, maxStored-less))
		if utf8.RuneCount(b) > maxStored {
			return false
		}
		fit = string(b)
		return true
	})
	return fit
}

// cutText is s within n characters; a longer one ends with the mark that it was cut.
func cutText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return clip(s, n-utf8.RuneCountInString(flowresult.CutMark)) + flowresult.CutMark
}

// cutLonger is v with every text longer than n cut to n characters.
func cutLonger(v any, n int) any {
	switch v := v.(type) {
	case string:
		return cutText(v, n)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = cutLonger(v[i], n)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k := range v {
			out[k] = cutLonger(v[k], n)
		}
		return out
	}
	return v
}

func decodeStored(s string) any {
	if s == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	return v
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// summaryOf is a value as summary text: an AI node's answer, else textOf.
func summaryOf(v any) string {
	v = approvedValue(v)
	if m, ok := v.(map[string]any); ok {
		if s, ok := m["output"].(string); ok {
			return s
		}
	}
	return textOf(v)
}

// textOf is a value as text: a string as is, anything else as JSON.
func textOf(v any) string {
	v = approvedValue(v)
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}
