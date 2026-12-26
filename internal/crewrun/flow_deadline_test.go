package crewrun

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFlowDeadlineInterruptsNestedActiveWorkBeforeFailure(t *testing.T) {
	child := wf("child", &Graph{Nodes: []Node{node("read", "http", "access", "read", "url", "https://local.test")}})
	e, fs, root := childFixture(t, node("call", "subflow", "workflow", "child"), child)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.Now, e.flowPollInterval = func() time.Time { return time.Unix(0, clock.Load()) }, 5*time.Millisecond
	deadline := e.now().Add(time.Minute)
	root.State.Deadline = &deadline
	fs.runs[root.ID] = clone(root)
	started, exited := blockingFlow(e)
	done := driveFlow(e, context.Background(), root.ID)
	awaitFlow(t, started)
	clock.Store(deadline.Add(time.Second).UnixNano())
	if err := awaitDrive(t, done); err != nil {
		t.Fatal(err)
	}
	awaitFlow(t, exited)
	parent, ref := childRun(t, fs, root.ID)
	got, _ := fs.GetRun(context.Background(), ref.ID)
	if parent.State.Status != "failed" || !strings.HasPrefix(parent.State.Summary, "time_limit:") || !terminal(got.State.Status) {
		t.Fatal("deadline completed while child remained active", parent.State, got.State)
	}
}

// The clock of a run stands still while a person is asked, however long the answer takes; afterwards the run has the time
// left that it had. A wait step that the workflow asks for keeps counting.
func TestAnswerTimeDoesNotCount(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	gate, money, timed := node("ask", "approval"), node("ask", "expert", "expert", "ex", "access", "read"), node("ask", "wait", "duration", "45m")
	for name, c := range map[string]struct {
		ask   Node
		after time.Duration // the work after the answer
		ends  string
	}{
		"approval": {gate, 0, "succeeded"}, "money": {money, 0, "succeeded"},
		"approval, then too much work": {gate, 31 * time.Minute, "failed"}, "wait step": {timed, 0, "failed"},
	} {
		for _, flow := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " flow ", flow), func(t *testing.T) {
				w := wf("w", chain(c.ask, node("later", "code", "lang", "sh", "code", "echo 1", "access", "read"), node("last", "code", "lang", "sh", "code", "echo 1", "access", "read")))
				w.Crew.Limits = &Limits{MaxMinutes: 30}
				e, fs := budgetEngine(t, ex, w)
				fs.meetings.spend["ex"] = 5.2
				fakeAI(t, e)
				var clock atomic.Int64
				clock.Store(time.Now().UnixNano())
				pass := func(d time.Duration) { clock.Add(int64(d)) }
				e.Now = func() time.Time { return time.Unix(0, clock.Load()) }
				fs.now = e.Now
				if flow {
					e.Store = fs
				}
				var r Run
				if flow {
					r = called(t, fs, w, w.Crew.Graph)
					deadline := e.now().Add(30 * time.Minute)
					r.State.Deadline = &deadline
					fs.runs[r.ID] = clone(r)
					r = driven(t, e, r.ID)
				} else {
					r = runOnce(t, e, "w", "질문")
				}
				if r.State.Status != "waiting" {
					t.Fatal(r.State.Status, r.State.Summary)
				}
				pass(45 * time.Minute)
				for range 2 { // the poller looks in while nobody has answered
					if err := e.PollWaiting(context.Background()); err != nil {
						t.Fatal(err)
					}
					e.Wait()
				}
				if c.ask.Type != "wait" {
					if r, _ = fs.GetRun(context.Background(), r.ID); r.State.Status != "waiting" {
						t.Fatal("ended while a person was asked", r.State.Status, r.State.Summary)
					}
					fs.decide(t, r.ID, "ask", true)
				}
				pass(c.after)
				r = driven(t, e, r.ID)
				if r.State.Status != c.ends || (c.ends == "failed") != strings.HasPrefix(r.State.Summary, "time_limit:") {
					t.Fatal(r.State.Status, r.State.Summary, statuses(r))
				}
			})
		}
	}
}

// An answer may come while a step beside the question is still at work: the run then goes on with the later deadline.
func TestAnswerTimeWithAStepAtWork(t *testing.T) {
	ex := CrewItem{ID: "ex", Revision: 1, Crew: Crew{Type: "agent", Name: "작가", Budget: &AgentBudget{MonthlyUSD: 5}}}
	g := &Graph{Nodes: []Node{node("start", "start"), node("ask", "expert", "expert", "ex", "access", "read"), node("slow", "code", "access", "read", "lang", "sh", "code", "sleep 0.5"), node("end", "end")},
		Edges: []Edge{edge("start", "ask"), edge("start", "slow"), edge("ask", "end"), edge("slow", "end")}}
	w := wf("w", g)
	w.Crew.Limits = &Limits{MaxMinutes: 30}
	e, fs := budgetEngine(t, ex, w)
	fs.meetings.spend["ex"] = 5.2
	fakeAI(t, e)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.Now = func() time.Time { return time.Unix(0, clock.Load()) }
	fs.now = e.Now
	r, err := e.StartRun(context.Background(), "w", "manual", "질문")
	if err != nil {
		t.Fatal(err)
	}
	done := driveFlow(e, context.Background(), r.ID)
	for range 100 {
		if r, _ = fs.GetRun(context.Background(), r.ID); r.State.Status == "waiting" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	clock.Add(int64(45 * time.Minute))
	fs.decide(t, r.ID, "ask", true)
	if err := awaitDrive(t, done); err != nil {
		t.Fatal(err)
	}
	if r = driven(t, e, r.ID); r.State.Status != "succeeded" {
		t.Fatal(r.State.Status, r.State.Summary, statuses(r))
	}
}

// The runs above one that asks a person stand still with it, whoever is asked: a called workflow or a meeting.
func TestAnswerTimeOfACalledWorkflow(t *testing.T) {
	timed := wf("child", chain(node("ask", "wait", "duration", "45m")))
	for name, c := range map[string]struct {
		call  Node
		child CrewItem
		ends  string
	}{
		"workflow": {node("call", "subflow", "workflow", "child"), waitingChild(), "succeeded"},
		"wait":     {node("call", "subflow", "workflow", "child"), timed, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			e, fs, root := childFixture(t, c.call, c.child)
			now := time.Now()
			e.Now = func() time.Time { return now }
			fs.now = e.Now
			deadline := now.Add(30 * time.Minute)
			root.State.Deadline = &deadline
			fs.runs[root.ID] = clone(root)
			if err := e.Drive(context.Background(), root.ID); err != nil {
				t.Fatal(err)
			}
			now = now.Add(45 * time.Minute)
			poll := func() {
				for range 3 {
					if err := e.PollWaiting(context.Background()); err != nil {
						t.Fatal(err)
					}
					e.Wait() // a child owned by another poll completes before the parent's next observation
				}
			}
			poll()
			parent, ref := childRun(t, fs, root.ID)
			if c.ends == "succeeded" {
				if parent.State.Status != "waiting" {
					t.Fatal("ended while a person was asked", parent.State.Status, parent.State.Summary)
				}
				fs.decide(t, ref.ID, "ask", true)
				poll()
				parent, _ = childRun(t, fs, root.ID)
			}
			got, _ := fs.GetRun(context.Background(), ref.ID)
			if parent.State.Status != c.ends || !terminal(got.State.Status) || (c.ends == "failed") != strings.HasPrefix(parent.State.Summary, "time_limit:") {
				t.Fatal(parent.State.Status, parent.State.Summary, got.State.Status, got.State.Summary)
			}
		})
	}
}

// A runner that stopped, or that lost the receipt of an answer, leaves a call without an answer. The step makes it
// again, but not without end.
func TestFlowReadModelRecoveryKeepsAttemptAndAsksAgain(t *testing.T) {
	for lost, want := range map[int]string{1: "succeeded", callRepeats: "succeeded", callRepeats + 1: "failed"} {
		e, fs, root := childFixture(t, node("call", "ai", "access", "read", "model", "test-model"), waitingChild())
		log := fakeAI(t, e)
		fs.settleErr = &APIError{503, "unavailable"}
		for range lost {
			if err := e.Drive(context.Background(), root.ID); err == nil {
				t.Fatal("lost receipt unexpectedly completed")
			}
		}
		fs.settleErr = nil
		if err := e.Drive(context.Background(), root.ID); err != nil {
			t.Fatal(err)
		}
		got, _ := fs.GetRun(context.Background(), root.ID)
		if calls := len(specs(t, log)); calls != min(lost, callRepeats)+1 || got.State.Nodes["call"].Runs != 1 || got.State.Status != want || (want == "failed") != strings.Contains(got.State.Summary, "attempt_replay_blocked: 이 단계를 하는 동안 실행기가 멈춰") {
			t.Fatal(lost, "lost answers led to", calls, "calls", got.State, fs.requests)
		}
	}
}
