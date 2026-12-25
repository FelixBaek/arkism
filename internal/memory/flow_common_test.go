package memory

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/crewrun"
)

func commonFlowEngine(t *testing.T, h flowHTTPHarness) (*crewrun.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	token := filepath.Join(dir, "engine.token")
	if e := os.WriteFile(token, []byte(tokEngine), 0600); e != nil {
		t.Fatal(e)
	}
	log := filepath.Join(dir, "fixture-inputs.jsonl")
	client := &crewrun.Client{BaseURL: "http://memoryd.test", TokenFile: token, Scope: crewrun.Scope{WorkspaceID: scopeA.WorkspaceID, ProjectID: scopeA.ProjectID}, HTTP: &http.Client{Transport: flowHandlerTransport{h.handler}}}
	return &crewrun.Engine{Store: client, Meetings: client, Runner: fixtureCrewRunner(log), DefaultModel: "opus 5.5"}, log
}

func commonFlowStart(t *testing.T, h flowHTTPHarness, item Record, request string) Record {
	t.Helper()
	in := CrewRunInput{Scope: scopeA, RequestID: request, Run: CrewRun{CrewID: item.ID, CrewRevision: item.Revision, Trigger: "manual", Status: "running", InvocationMode: "flow", Input: "Fixture task", Nodes: map[string]CrewRunNode{}}}
	var out Record
	h.call("POST", "/v1/crew/runs", tokEngine, in, 200, &out)
	var again Record
	h.call("POST", "/v1/crew/runs", tokEngine, in, 200, &again)
	if out.ID != again.ID || out.Revision != again.Revision {
		t.Fatal("same invocation duplicated", out.ID, again.ID)
	}
	return out
}

func TestFlowCommonAgentRunsPinnedDefinitionThroughActualHandler(t *testing.T) {
	f, h, _ := flowHTTPFixture(t)
	agent := crewAgent("Fixture reviewer", "fixture-reviewer")
	agent.Instructions = "original pinned reviewer instruction"
	item := f.crew(agent)
	var capabilities FlowCapabilities
	h.call("GET", "/v1/flow/capabilities/"+item.ID+flowHTTPQuery, f.human, nil, 200, &capabilities)
	if !capabilities.Supported {
		t.Fatal(capabilities)
	}
	run := commonFlowStart(t, h, item, "common-agent")
	if run.CrewRun.SourceType != "agent" || run.CrewRun.Definition.Type != "workflow" {
		t.Fatal("agent was not normalized to common flow", run.CrewRun)
	}
	edited := cloneFlowCrew(*item.Crew)
	edited.Instructions = "replacement live instruction"
	if _, e := f.svc.UpdateCrew(testCtx, f.human, item.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: item.Revision, Crew: &edited}); e != nil {
		t.Fatal(e)
	}
	engine, log := commonFlowEngine(t, h)
	if e := engine.Drive(testCtx, run.ID); e != nil {
		t.Fatal(e)
	}
	var result FlowResultView
	h.call("GET", "/v1/crew/runs/"+run.ID+"/result"+flowHTTPQuery, f.human, nil, 200, &result)
	if result.Status != "succeeded" || result.SourceType != "agent" || !strings.Contains(result.Result, "Fixture completed answer") {
		t.Fatal(result)
	}
	sent, e := os.ReadFile(log)
	if e != nil || !strings.Contains(string(sent), agent.Instructions) || strings.Contains(string(sent), edited.Instructions) {
		t.Fatal("live role replaced pinned role", string(sent), e)
	}
	revision := result.Revision
	if e = engine.Drive(testCtx, run.ID); e != nil {
		t.Fatal(e)
	}
	h.call("GET", "/v1/crew/runs/"+run.ID+"/result"+flowHTTPQuery, f.human, nil, 200, &result)
	if result.Revision != revision {
		t.Fatal("terminal agent reran")
	}
}

func TestFlowCommonTeamWaitsForDurableMeetingConclusion(t *testing.T) {
	f, h, _ := flowHTTPFixture(t)
	a := f.crew(crewAgent("Fixture author", "fixture-author"))
	b := f.crew(crewAgent("Fixture reviewer", "fixture-reviewer"))
	team := f.crew(crewTeam("fixture-team", CrewMember{AgentID: a.ID, Order: 1, Role: "worker"}, CrewMember{AgentID: b.ID, Order: 2, Role: "reviewer"}))
	run := commonFlowStart(t, h, team, "common-team")
	engine, _ := commonFlowEngine(t, h)
	if e := engine.Drive(testCtx, run.ID); e != nil {
		t.Fatal(e)
	}
	var result FlowResultView
	h.call("GET", "/v1/crew/runs/"+run.ID+"/result"+flowHTTPQuery, f.human, nil, 200, &result)
	if result.Status != "succeeded" || result.SourceType != "team" || len(result.Children) != 1 || !strings.Contains(result.Result, "Fixture conclusion") {
		t.Fatal(result)
	}
	for _, child := range result.Children {
		var meeting Record
		h.call("GET", "/v1/crew/meetings/"+child.ID+flowHTTPQuery, f.human, nil, 200, &meeting)
		if child.Kind != "meeting" || meeting.CrewMeeting.Status != "concluded" || meeting.CrewMeeting.Conclusion == nil || meeting.CrewMeeting.ParentID != run.ID {
			t.Fatal("parent completed before required meeting", child, meeting)
		}
	}
}

func TestFlowCommonReportsUnsupportedReferencedOptions(t *testing.T) {
	f, h, _ := flowHTTPFixture(t)
	agent := crewAgent("Fixture unsupported", "fixture-unsupported")
	agent.Temperature = ptr(0.5)
	a := f.crew(agent)
	team := f.crew(crewTeam("fixture-unsupported-team", CrewMember{AgentID: a.ID, Role: "worker"}))
	for _, item := range []Record{a, team} {
		var capabilities FlowCapabilities
		h.call("GET", "/v1/flow/capabilities/"+item.ID+flowHTTPQuery, f.human, nil, 200, &capabilities)
		if capabilities.Supported || len(capabilities.Unsupported) == 0 {
			t.Fatal("unsupported member option silently ignored", item.ID, capabilities)
		}
		in := CrewRunInput{Scope: scopeA, RequestID: "unsupported-" + item.ID, Run: CrewRun{CrewID: item.ID, CrewRevision: item.Revision, Trigger: "manual", Status: "running", InvocationMode: "flow", Input: "Fixture task", Nodes: map[string]CrewRunNode{}}}
		h.call("POST", "/v1/crew/runs", tokEngine, in, 400, nil)
	}
}

// The ledger of an @ run lets a retry, a fallback model and the rest of a meeting follow a call that failed.
func TestFlowGoesOnAfterAFailedModelCallThroughActualHandler(t *testing.T) {
	for name, item := range map[string]func(f *fixture) Record{
		"fallback model": func(f *fixture) Record {
			return f.crew(oneStepWorkflow(map[string]string{"model": "model that is down", "fallback_model": "opus 5.5"}))
		},
		"retry": func(f *fixture) Record {
			return f.crew(oneStepWorkflow(map[string]string{"model": "model that is down once", "retries": "1"}))
		},
		"meeting": func(f *fixture) Record {
			down := crewAgent("Fixture down", "fixture-down")
			down.Model = "model that is down"
			a, b := f.crew(crewAgent("Fixture author", "fixture-author")), f.crew(down)
			return f.crew(crewTeam("fixture-team", CrewMember{AgentID: a.ID, Order: 1, Role: "moderator"}, CrewMember{AgentID: b.ID, Order: 2, Role: "worker"}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, h, _ := flowHTTPFixture(t)
			run := commonFlowStart(t, h, item(f), "outage")
			engine, _ := commonFlowEngine(t, h)
			if e := engine.Drive(testCtx, run.ID); e != nil {
				t.Fatal(e)
			}
			var result FlowResultView
			h.call("GET", "/v1/crew/runs/"+run.ID+"/result"+flowHTTPQuery, f.human, nil, 200, &result)
			if result.Status != "succeeded" || !strings.Contains(result.Result, "Fixture co") || result.Budget.UnknownUsage < 1 || len(result.Budget.Pending) != 0 {
				t.Fatal(result.Status, result.Result, result.Budget)
			}
		})
	}
}

func oneStepWorkflow(config map[string]string) Crew {
	config["access"], config["goal"] = "read", "{{input}}"
	w := crewWorkflow("Fixture step", "fixture-step")
	w.Model = "" // the runner's default model
	w.Graph = &CrewGraph{Nodes: []CrewNode{{ID: "start", Type: "start"}, {ID: "work", Type: "ai", Config: config}, {ID: "end", Type: "end"}},
		Edges: []CrewEdge{{From: "start", To: "work"}, {From: "work", To: "end"}}}
	return w
}

// stopDuringCall drives the run until its model hangs, then stops the runner. A killed runner tells the server nothing:
// its call stays open and its lease runs out.
func stopDuringCall(t *testing.T, f *fixture, h flowHTTPHarness, run, log string, killed bool) {
	t.Helper()
	var dead atomic.Bool
	engine, _ := commonFlowEngine(t, h)
	engine.Runner, engine.DefaultModel = fixtureCrewRunner(log), "model that hangs once"
	engine.Store.(*crewrun.Client).HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if dead.Load() {
			return nil, errors.New("the runner is gone")
		}
		return flowHandlerTransport{h.handler}.RoundTrip(r)
	})}
	ctx, stop := context.WithTimeout(testCtx, 20*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- engine.Drive(ctx, run) }()
	for sent := []byte(nil); !bytes.Contains(sent, []byte("model that hangs once")); time.Sleep(5 * time.Millisecond) {
		if sent, _ = os.ReadFile(log); ctx.Err() != nil {
			t.Fatal("the model was not asked")
		}
	}
	dead.Store(killed)
	stop()
	if e := <-done; e == nil {
		t.Fatal("the run ended although its runner stopped")
	}
	for _, col := range []string{colCrewRuns, colCrewMeetings} {
		for _, r := range f.repo.rows(col) {
			if r.LeaseToken != "" { // of a killed runner, or of a meeting: they are not given back
				r.LeaseUntil = time.Now().Add(-time.Second)
				if e := f.repo.Replace(testCtx, col, r, r.Revision); e != nil {
					t.Fatal(e)
				}
			}
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFlowGoesOnAfterItsRunnerStoppedThroughActualHandler(t *testing.T) {
	step := func(f *fixture) Record { return f.crew(oneStepWorkflow(map[string]string{})) }
	for name, c := range map[string]struct {
		item   func(f *fixture) Record
		killed bool
		model  string // the next runner's default model
	}{
		"stopped":           {step, false, "model that hangs once"},
		"killed":            {step, true, "model that hangs once"},
		"new default model": {step, false, "opus 5.5"},
		"in a called workflow": {func(f *fixture) Record {
			return f.crew(flowChildGraph("fixture-caller", step(f).Crew.Handle))
		}, true, "opus 5.5"},
		"in a meeting": {func(f *fixture) Record {
			a, b := f.crew(crewAgent("Fixture author", "fixture-author")), crewAgent("Fixture reviewer", "fixture-reviewer")
			b.Model = "model that hangs once"
			return f.crew(crewTeam("fixture-team", CrewMember{AgentID: a.ID, Order: 1, Role: "moderator"}, CrewMember{AgentID: f.crew(b).ID, Order: 2, Role: "worker"}))
		}, false, "opus 5.5"},
	} {
		t.Run(name, func(t *testing.T) {
			f, h, _ := flowHTTPFixture(t)
			run := commonFlowStart(t, h, c.item(f), "restart")
			engine, log := commonFlowEngine(t, h)
			stopDuringCall(t, f, h, run.ID, log, c.killed)
			engine.DefaultModel = c.model
			if e := engine.Drive(testCtx, run.ID); e != nil {
				t.Fatal(e)
			}
			var result FlowResultView
			h.call("GET", "/v1/crew/runs/"+run.ID+"/result"+flowHTTPQuery, f.human, nil, 200, &result)
			if result.Status != "succeeded" || !strings.Contains(result.Result, "Fixture co") || result.Budget.UnknownUsage != 1 || len(result.Budget.Pending) != 0 {
				t.Fatal(result.Status, result.Result, result.Budget)
			}
		})
	}
}
