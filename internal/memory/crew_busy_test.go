package memory

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// A workflow, team or agent with more rows than one read takes must not push the others out of their
// history and usage.
func TestBusyWorkflowLeavesTheOthersTheirHistoryAndUsage(t *testing.T) {
	for name, repo := range map[string]func(*testing.T, *fixture) Repository{
		"in memory": func(_ *testing.T, f *fixture) Repository { return f.repo },
		"postgres":  func(t *testing.T, _ *fixture) Repository { return isolatedPostgres(t) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.svc.Repo = repo(t, f)
			busy, quiet := f.crew(crewWorkflow("자주", "자주")), f.crew(crewWorkflow("가끔", "가끔"))
			agent := f.crew(crewAgent("리서처", "리서처"))
			seedBusySpace(t, f.svc.Repo, busy.ID, quiet.ID, agent.ID)

			for status, want := range map[string]int{"": 5, "succeeded": 2, "running": 1} {
				page, err := f.svc.ListCrewRuns(testCtx, f.human, scopeA, quiet.ID, status, 0)
				if err != nil || len(page.Items) != want {
					t.Errorf("runs %q of the quiet workflow = %d, want %d (%v)", status, len(page.Items), want, err)
				}
			}
			u, err := f.svc.CrewUsage(testCtx, f.human, scopeA, "30d", "all", "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			rows := map[string]UsageWorkflow{}
			for _, w := range u.Workflows {
				rows[w.Name] = w
			}
			if w := rows["가끔"]; w.Runs != 4 || w.CostUSD != 0.5 || w.Tokens != 30 || w.AvgMS != 2000 || w.SuccessRate == nil || *w.SuccessRate != 66.7 {
				t.Errorf("quiet workflow's usage = %+v", w)
			}
			if w := rows["자주"]; w.Runs != 1100 || w.CostUSD != 1.1 {
				t.Errorf("busy workflow's usage = %+v", w)
			}
			if u.KPI.Runs != 1104+1101 || u.KPI.Waiting != 1 || len(u.FailingNodes) != 1 || u.FailingNodes[0].NodeID != "n2" || len(u.Teams) != 2 || u.Teams[1].CostUSD != 0.25 || u.Teams[1].AvgRounds != 3 {
				t.Errorf("usage = %+v, failing %+v, teams %+v", u.KPI, u.FailingNodes, u.Teams)
			}
			if page, err := f.svc.ListCrewMeetings(testCtx, f.human, scopeA, "", "team", 0, false); err != nil || len(page.Items) != 1 || page.Counts["all"] != 1 {
				t.Errorf("meetings of the quiet team = %+v (%v)", page, err)
			}
			if st, err := f.svc.TeamStats(testCtx, f.human, scopeA, "team", 30); err != nil || st.MeetingsDone != 1 || st.CostUSD != 0.25 {
				t.Errorf("figures of the quiet team = %+v (%v)", st, err)
			}
			if len(u.Agents) != 1 || u.Agents[0].Direct != 1 {
				t.Errorf("agents = %+v", u.Agents)
			}
			if u, err = f.svc.CrewUsage(testCtx, f.human, scopeA, "today", "all", "", "", quiet.ID); err != nil || u.KPI.Runs != 0 || u.KPI.Waiting != 1 {
				t.Errorf("quiet workflow today = %+v (%v)", u.KPI, err)
			}
			calls, err := f.svc.CrewAgentCalls(testCtx, f.human, scopeA, agent.ID, 30)
			if err != nil || len(calls.Items) != 1 {
				t.Errorf("the agent's own calls = %+v (%v)", calls.Items, err)
			}
			page, err := f.svc.Discord(testCtx, f.human, scopeA)
			if err != nil || page.Stats.CallsWeek != 1 || page.Stats.OpenThreads != 1 {
				t.Errorf("Discord = %+v (%v)", page.Stats, err)
			}
		})
	}
}

// Most calls of a busy server are gateway traffic, which the usage page does not count: the store must not hand it out.
func TestUsageReadsOnlyTheCallsItCounts(t *testing.T) {
	repo := isolatedPostgres(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	want := []string{}
	if err := repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
		for _, kind := range append([]string{"none"}, routingOriginKinds...) {
			o := &RoutingOrigin{Kind: kind}
			if kind == "none" {
				o = nil
			}
			if callKind(o) != "" {
				want = append(want, kind)
			}
			r := Record{ID: kind, Scope: scopeA, Kind: colRoutingCalls, Status: statusActive, Revision: 1, CreatedAt: now, UpdatedAt: now,
				RoutingCall: &RoutingCall{Model: "a/b", Decision: "fixed", OK: true, Origin: o}}
			if err := tx.Insert(ctx, colRoutingCalls, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := []string{}
	if err := repo.EachUsageRow(testCtx, scopeA, colRoutingCalls, time.Time{}, func(r Record) { got = append(got, r.ID) }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(want) != 4 || !slices.Equal(got, want) {
		t.Fatalf("read %v, the usage page counts %v", got, want)
	}
}

// seedBusySpace stores 1,100 runs and calls of the busy workflow on top of a few older rows of the others.
func seedBusySpace(t *testing.T, repo Repository, busy, quiet, agent string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	row := func(col, id string, at time.Time) Record {
		return Record{ID: id, Scope: scopeA, Kind: col, Status: statusActive, Revision: 1, CreatedAt: at, UpdatedAt: at.Add(2 * time.Second)}
	}
	insert := func(col string, rows ...Record) {
		t.Helper()
		if err := repo.Transaction(testCtx, func(ctx context.Context, tx Tx) error {
			for _, r := range rows {
				if err := tx.Insert(ctx, col, r); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(id, crew, trigger, status string, at time.Time) Record {
		r := row(colCrewRuns, id, at)
		r.CrewRun = &CrewRun{CrewID: crew, CrewRevision: 1, Trigger: trigger, Status: status, Input: "입력", Nodes: map[string]CrewRunNode{"n1": {Status: "done", Output: "답"}}}
		switch status {
		case "failed":
			r.CrewRun.Nodes["n2"] = CrewRunNode{Status: "failed", Error: "timeout"}
		case "waiting":
			r.CrewRun.Nodes["n1"] = CrewRunNode{Status: "waiting"}
			r.CrewRun.Waiting = &CrewRunWaiting{Kind: "approval", NodeID: "n1", Question: "계속할까요?"}
		}
		return r
	}
	call := func(id string, at time.Time, o RoutingOrigin, cost float64) Record {
		r := row(colRoutingCalls, id, at)
		r.RoutingCall = &RoutingCall{Model: "a/b", Decision: "fixed", OK: true, InputTokens: 10, OutputTokens: 20, CostUSD: &cost, Origin: &o}
		return r
	}
	old := now.Add(-3 * 24 * time.Hour)
	meeting := func(id, team string, at time.Time) Record {
		r := row(colCrewMeetings, id, at)
		r.CrewMeeting = &CrewMeeting{TeamID: team, Status: "concluded", Round: 3, CostUSD: 0.25, Turns: []MeetingTurn{{Text: "안녕하세요"}}}
		return r
	}
	insert(colCrewMeetings, meeting("z-meeting", "team", old))
	insert(colCrewRuns, run("z-1", quiet, "manual", "succeeded", old), run("z-2", quiet, "manual", "succeeded", old), run("z-3", quiet, "manual", "failed", old),
		run("z-4", quiet, "discord", "running", old), run("z-5", quiet, "manual", "waiting", now.Add(-60*24*time.Hour)))
	insert(colRoutingCalls, call("z-1", old, RoutingOrigin{Kind: "workflow", WorkflowID: quiet, RunID: "z-1"}, 0.5),
		call("z-2", old, RoutingOrigin{Kind: "agent", AgentID: agent, Trigger: "discord"}, 0.1))
	runs, calls, meetings := []Record{}, []Record{}, []Record{}
	for i := range 1100 {
		id, at := fmt.Sprintf("a-%04d", i), now.Add(-time.Duration(i+1)*time.Minute)
		meetings = append(meetings, meeting(id, "busy team", at))
		runs = append(runs, run(id, busy, "schedule", "succeeded", at))
		calls = append(calls, call(id, at, RoutingOrigin{Kind: "workflow", WorkflowID: busy, AgentID: agent, RunID: id}, 0.001))
	}
	insert(colCrewMeetings, meetings...)
	insert(colCrewRuns, runs...)
	insert(colRoutingCalls, calls...)
}
