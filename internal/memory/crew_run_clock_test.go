package memory

import (
	"errors"
	"testing"
	"time"
)

// letTimePass makes a stored run look as if its question had been asked 45 minutes ago, with half an hour to go then.
func letTimePass(t *testing.T, f *fixture, id string) Record {
	t.Helper()
	r, e := f.svc.Repo.Get(testCtx, colCrewRuns, scopeA, id)
	if e != nil {
		t.Fatal(e)
	}
	run, w := *r.CrewRun, *r.CrewRun.Waiting
	asked, deadline := time.Now().Add(-45*time.Minute), time.Now().Add(-15*time.Minute)
	if w.AskedAt != nil {
		w.AskedAt = &asked
	}
	run.Waiting, run.Deadline = &w, &deadline
	r.CrewRun = &run
	if e = f.svc.Repo.Replace(testCtx, colCrewRuns, r, r.Revision); e != nil {
		t.Fatal(e)
	}
	return r
}

func minutesLeft(r Record) int {
	return int(time.Until(*r.CrewRun.Deadline).Round(time.Minute) / time.Minute)
}

// The clock of a run stands still while a person is asked; a wait step that the workflow asks for keeps counting.
func TestAnswerTimeMovesTheDeadline(t *testing.T) {
	f, w := crewRunFixture(t)
	for id, c := range map[string]struct {
		kind string
		left int
	}{"a": {"budget", 30}, "ok": {"approval", 30}, "end": {"wait", -15}} {
		run := newCrewRun(w.ID)
		r, err := f.svc.CreateCrewRun(testCtx, tokEngine, CrewRunInput{Scope: scopeA, Run: run})
		if err != nil {
			t.Fatal(err)
		}
		save := func(change func(*CrewRun)) {
			t.Helper()
			run := *r.CrewRun
			run.Waiting = nil
			if w := r.CrewRun.Waiting; w != nil { // the engine knows nothing of asked_at
				run.Waiting = &CrewRunWaiting{NodeID: w.NodeID, Kind: w.Kind, ResumeAt: w.ResumeAt}
			}
			change(&run)
			if r, err = f.svc.UpdateCrewRun(testCtx, tokEngine, r.ID, CrewRunUpdate{Scope: scopeA, ExpectedRevision: r.Revision, Run: run}); err != nil {
				t.Fatal(c.kind, err)
			}
		}
		save(func(run *CrewRun) {
			at := time.Now().Add(30 * time.Minute)
			run.Nodes[id] = CrewRunNode{Status: "waiting"}
			run.Deadline, run.Status, run.Waiting = &at, "waiting", &CrewRunWaiting{NodeID: id, Kind: c.kind, ResumeAt: &at}
		})
		r = letTimePass(t, f, r.ID)
		save(func(run *CrewRun) { run.Nodes["start"] = CrewRunNode{Status: "done"} }) // a step beside the question
		if asked := r.CrewRun.Waiting.AskedAt; (asked != nil) != (c.kind != "wait") || asked != nil && time.Since(*asked) < 44*time.Minute || minutesLeft(r) != -15 {
			t.Fatal(c.kind, asked, minutesLeft(r))
		}
		if c.kind != "wait" {
			if r, err = f.svc.DecideCrewRun(testCtx, f.human, r.ID, CrewRunDecisionInput{Scope: scopeA, ExpectedRevision: r.Revision, NodeID: id, Approve: true}); err != nil {
				t.Fatal(err)
			}
			if r.CrewRun.Waiting.AskedAt != nil || minutesLeft(r) != c.left {
				t.Fatal(c.kind, r.CrewRun.Waiting, minutesLeft(r))
			}
		}
		save(func(run *CrewRun) {
			run.Nodes[id] = CrewRunNode{Status: "pending"}
			run.Status, run.Waiting = "running", nil
		})
		if minutesLeft(r) != c.left {
			t.Fatal(c.kind, minutesLeft(r))
		}
	}
}

// A question that was open when the server learned to note its time counts from the last change of the run.
func TestAnswerTimeOfAnOlderQuestion(t *testing.T) {
	f, w := crewRunFixture(t)
	r, err := f.svc.CreateCrewRun(testCtx, tokEngine, CrewRunInput{Scope: scopeA, Run: newCrewRun(w.ID)})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(-15 * time.Minute)
	run := *r.CrewRun
	run.Nodes["ok"] = CrewRunNode{Status: "waiting"}
	run.Deadline, run.Status, run.Waiting = &deadline, "waiting", &CrewRunWaiting{NodeID: "ok", Kind: "approval"}
	r.CrewRun, r.UpdatedAt = &run, time.Now().Add(-45*time.Minute)
	if err = f.svc.Repo.Replace(testCtx, colCrewRuns, r, r.Revision); err != nil {
		t.Fatal(err)
	}
	if r, err = f.svc.DecideCrewRun(testCtx, f.human, r.ID, CrewRunDecisionInput{Scope: scopeA, ExpectedRevision: r.Revision, NodeID: "ok", Approve: true}); err != nil || minutesLeft(r) != 30 {
		t.Fatal(err, minutesLeft(r))
	}
}

// The question of a called workflow stops the clock of every run above it, whether the person answers it at the top or
// at the workflow that asks.
func TestAnswerTimeOfACalledFlow(t *testing.T) {
	for _, atTop := range []bool{true, false} {
		f, h, run, leaf, engine := nestedFlowFixture(t)
		if e := engine.Drive(testCtx, run.ID); e != nil {
			t.Fatal(e)
		}
		var asks Record
		for _, r := range f.repo.rows(colCrewRuns) {
			if r = letTimePass(t, f, r.ID); r.ID == run.ID && atTop || r.CrewRun.CrewID == leaf.ID && !atTop {
				asks = r
			}
		}
		h.call("POST", "/v1/crew/runs/"+asks.ID+"/decision", f.human, CrewRunDecisionInput{Scope: scopeA, ExpectedRevision: asks.Revision, NodeID: asks.CrewRun.Waiting.NodeID, Approve: true}, 200, nil)
		if e := engine.Drive(testCtx, run.ID); e != nil {
			t.Fatal(e)
		}
		for _, r := range f.repo.rows(colCrewRuns) {
			if r.CrewRun.Status != "succeeded" || minutesLeft(r) != 30 {
				t.Fatal(atTop, r.CrewRun.CrewID, r.CrewRun.Status, r.CrewRun.Summary, minutesLeft(r))
			}
		}
	}
}

// Sending something waits for a yes as well.
func TestAnswerTimeOfAnEffect(t *testing.T) {
	f, run, in := effectFixture(t)
	ref := prepareEffect(t, f, run, in)
	letTimePass(t, f, run.ID)
	run = approveEffect(t, f, run, in)
	if first, e := f.svc.ClaimFlowEffect(testCtx, tokEngine, run.ID, ref.ID, effectClaimInput(in, ref)); e != nil || !first.DispatchAllowed || minutesLeft(run) != 30 {
		t.Fatal(first, e, minutesLeft(run))
	}
}

// A step beside the question goes on with its model calls after the time the run had, as long as nobody has answered.
func TestAnswerTimeBesideAStepAtWork(t *testing.T) {
	for _, kind := range []string{"budget", "capacity"} {
		f, run, in := flowAttemptFixture(t)
		st := *run.CrewRun
		st.Nodes["end"] = CrewRunNode{Status: "waiting", Runs: 1}
		st.Status, st.Waiting = "waiting", &CrewRunWaiting{NodeID: "end", Kind: kind}
		if _, e := f.svc.UpdateCrewRun(testCtx, tokEngine, run.ID, CrewRunUpdate{Scope: scopeA, ExpectedRevision: run.Revision, LeaseToken: in.LeaseToken, Run: st}); e != nil {
			t.Fatal(kind, e)
		}
		letTimePass(t, f, run.ID)
		a, e := f.svc.ReserveFlowAttempt(testCtx, tokEngine, run.ID, in)
		if asks := kind == "budget"; asks != a.DispatchAllowed || asks != (e == nil) || !asks && !errors.Is(e, errFlowTimeLimit) {
			t.Fatal(kind, a, e)
		}
	}
}
