package memory

import (
	"errors"
	"fmt"
	"testing"
)

func TestCrewVersionsKeepEarlierDefinitions(t *testing.T) {
	f := newFixture(t)
	w := f.crew(crewWorkflow("리서치", "리서치"))
	c := *w.Crew
	c.Model = "opus 5.5"
	if _, err := f.svc.UpdateCrew(testCtx, f.human, w.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: 1, Crew: &c}); err != nil {
		t.Fatal(err)
	}
	page, err := f.svc.CrewVersions(testCtx, f.agent, scopeA, w.ID)
	if err != nil || len(page.Items) != 2 || page.Items[0].Revision != 2 || page.Items[0].Crew.Model != "opus 5.5" ||
		page.Items[1].Revision != 1 || page.Items[1].Crew.Model != "deepseek-v4-flash" {
		t.Fatal("versions", page.Items, err)
	}
	if _, err := f.svc.UpdateCrew(testCtx, f.human, w.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: 2, Archive: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CrewVersions(testCtx, f.human, scopeA, w.ID); err == nil {
		t.Fatal("an archived item still shows versions")
	}
}

func TestCrewVersionsKeepOnlyTheWindow(t *testing.T) {
	f := newFixture(t)
	w := f.crew(crewWorkflow("리서치", "리서치"))
	for rev := int64(1); rev <= 25; rev++ {
		c := *w.Crew
		c.Role = fmt.Sprintf("판 %d", rev+1)
		up, err := f.svc.UpdateCrew(testCtx, f.human, w.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: rev, Crew: &c})
		if err != nil {
			t.Fatal(rev, err)
		}
		w = up
	}
	page, err := f.svc.CrewVersions(testCtx, f.human, scopeA, w.ID)
	if err != nil || len(page.Items) != crewVersionsMax || page.Items[0].Revision != 26 || page.Items[crewVersionsMax-1].Revision != 7 {
		t.Fatal("window", len(page.Items), err)
	}
	if _, err := f.svc.Repo.Get(testCtx, colCrewVersions, scopeA, crewVersionID(w.ID, 6)); !errors.Is(err, ErrNotFound) {
		t.Fatal("v6 should be pruned", err)
	}
	if _, err := f.svc.Repo.Get(testCtx, colCrewVersions, scopeA, crewVersionID(w.ID, 7)); err != nil {
		t.Fatal("v7 should stay", err)
	}
}

// A run started before a save follows the replaced definition, so its approval steps are the ones that count.
func TestCrewRunKeepsTheApprovalsItStartedWith(t *testing.T) {
	f, auto := crewRunFixture(t)
	r, err := f.svc.CreateCrewRun(testCtx, tokEngine, CrewRunInput{Scope: scopeA, Run: newCrewRun(auto.ID)})
	if err != nil {
		t.Fatal(err)
	}
	c := *auto.Crew
	c.Graph = &CrewGraph{Nodes: []CrewNode{{ID: "start", Type: "start"}, {ID: "a", Type: "approval"}, {ID: "end", Type: "end"}},
		Edges: []CrewEdge{{From: "start", To: "a"}, {From: "a", To: "end", Port: "approve"}}}
	if _, err := f.svc.UpdateCrew(testCtx, f.human, auto.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: 1, Crew: &c}); err != nil {
		t.Fatal(err)
	}
	run := *r.CrewRun
	run.Nodes = map[string]CrewRunNode{"start": {Status: "done"}, "a": {Status: "pending"}, "ok": {Status: "done", Port: "approve", Output: `{"approved":true,"note":""}`}, "end": {Status: "pending"}}
	if _, err := f.svc.UpdateCrewRun(testCtx, tokEngine, r.ID, CrewRunUpdate{Scope: scopeA, ExpectedRevision: 1, Run: run}); !errors.Is(err, ErrInvalid) {
		t.Fatal("an approval the save removed was passed without a decision", err)
	}
	run.Nodes["a"], run.Nodes["ok"] = CrewRunNode{Status: "done", Output: `"초안"`}, CrewRunNode{Status: "pending"}
	if _, err := f.svc.UpdateCrewRun(testCtx, tokEngine, r.ID, CrewRunUpdate{Scope: scopeA, ExpectedRevision: 1, Run: run}); err != nil {
		t.Fatal("a finished step was taken for the approval a later save made of it", err)
	}
}

// The runner and the server together: a workflow is saved while its run waits, and the run ends as it was started.
func TestCrewRunGoesOnAfterItsWorkflowIsSaved(t *testing.T) {
	f, h, _ := flowHTTPFixture(t)
	engine, _ := commonFlowEngine(t, h)
	w := crewWorkflow("확인하고 보내기", "확인하고보내기")
	w.Graph = &CrewGraph{Nodes: []CrewNode{{ID: "start", Type: "start"}, {ID: "ok", Type: "approval"}, {ID: "end", Type: "end", Config: map[string]string{"message": "처음: {{in.note}}"}}},
		Edges: []CrewEdge{{From: "start", To: "ok"}, {From: "ok", To: "end", Port: "approve"}}}
	item := f.crew(w)
	if err := engine.LoadCrew(testCtx); err != nil {
		t.Fatal(err)
	}
	run, err := engine.StartRun(testCtx, item.ID, "call", map[string]any{"request": "보내 줘"})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Drive(testCtx, run.ID); err != nil {
		t.Fatal(err)
	}
	c := *item.Crew
	c.Graph = &CrewGraph{Nodes: []CrewNode{{ID: "start", Type: "start"}, {ID: "end", Type: "end", Config: map[string]string{"message": "나중"}}}, Edges: []CrewEdge{{From: "start", To: "end"}}}
	if _, err := f.svc.UpdateCrew(testCtx, f.human, item.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: 1, Crew: &c}); err != nil {
		t.Fatal(err)
	}
	waiting, err := f.svc.GetCrewRun(testCtx, f.human, scopeA, run.ID)
	if err != nil || waiting.CrewRun.Status != "waiting" {
		t.Fatal(waiting.CrewRun, err)
	}
	if _, err := f.svc.DecideCrewRun(testCtx, f.human, run.ID, CrewRunDecisionInput{Scope: scopeA, ExpectedRevision: waiting.Revision, NodeID: "ok", Approve: true, Note: "좋아요"}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(engine.LoadCrew(testCtx), engine.Drive(testCtx, run.ID)); err != nil {
		t.Fatal(err)
	}
	if done, err := f.svc.GetCrewRun(testCtx, f.human, scopeA, run.ID); err != nil || done.CrewRun.Status != "succeeded" || done.CrewRun.Summary != "처음: 좋아요" {
		t.Fatal(done.CrewRun, err)
	}
}
