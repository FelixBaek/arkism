package memory

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func waitWorkflow(cron, pause string) Crew {
	return Crew{Type: "workflow", Name: "쉬었다 보고", Handle: "쉬었다보고", Trigger: &CrewTrigger{Kind: "schedule", Cron: cron}, Enabled: true,
		Graph: &CrewGraph{Nodes: []CrewNode{{ID: "start", Type: "start"}, {ID: "rest", Type: "wait", Config: map[string]string{"duration": pause}}, {ID: "end", Type: "end"}},
			Edges: []CrewEdge{{From: "start", To: "rest"}, {From: "rest", To: "end"}}}}
}

// zoned is a workflow that runs at 09:00 on the clock of a time zone.
func zoned(zone string) Crew {
	c := waitWorkflow("0 9 * * *", "30m")
	c.Trigger.Zone = zone
	return c
}

func TestSettingsThatCanNeverWorkAreRefusedByName(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		crew  Crew
		field string
	}{
		"letters":         {waitWorkflow("a b c d e", "30m"), "trigger.cron: the minute"},
		"day name":        {waitWorkflow("0 9 * * MON", "30m"), "trigger.cron: the weekday"},
		"out of range":    {waitWorkflow("99 99 * * *", "30m"), "trigger.cron: the minute"},
		"words":           {waitWorkflow("every morning", "30m"), "trigger.cron: use five fields"},
		"length of a nap": {waitWorkflow("0 9 * * *", "3일"), "graph.nodes[rest].config.duration: "},
		"unknown place":   {zoned("Nowhere/X"), "trigger.zone: must be a time zone name"},
		"own clock":       {zoned("Local"), "trigger.zone: must be a time zone name"},
	} {
		_, err := f.svc.CreateCrew(testCtx, f.human, CrewInput{Scope: scopeA, Crew: c.crew})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: %v, want %q", name, err, c.field)
		}
		w := httptest.NewRecorder()
		respond(w, nil, err)
		if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"invalid_request"`) || !strings.Contains(w.Body.String(), `"detail":"`+c.field) {
			t.Errorf("%s: answer %d %s", name, w.Code, w.Body)
		}
	}
	draft := waitWorkflow("0 9 * * *", "")
	if _, err := f.svc.CreateCrew(testCtx, f.human, CrewInput{Scope: scopeA, Crew: draft}); err != nil {
		t.Fatal("an unfinished step could not be saved", err)
	}
}

// A workflow stored before the check, with settings it would refuse, stays readable and editable.
func TestStoredBadSettingsStayEditable(t *testing.T) {
	f := newFixture(t)
	r := f.crew(waitWorkflow("0 9 * * *", "30m"))
	f.editRecord(colCrew, r.ID, func(r *Record) {
		r.Crew.Trigger.Cron, r.Crew.Graph.Nodes[1].Config["duration"] = "0 9 * * MON", "3일"
	})
	save := func(change func(c *Crew)) error {
		cur, err := f.repo.Get(testCtx, colCrew, scopeA, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		c := *cur.Crew
		c.Trigger = &CrewTrigger{Kind: c.Trigger.Kind, Cron: c.Trigger.Cron}
		nodes := append([]CrewNode{}, c.Graph.Nodes...)
		nodes[1].Config = map[string]string{"duration": nodes[1].Config["duration"]}
		c.Graph = &CrewGraph{Nodes: nodes, Edges: c.Graph.Edges}
		change(&c)
		_, err = f.svc.UpdateCrew(testCtx, f.human, r.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: cur.Revision, Crew: &c})
		return err
	}
	if page, err := f.svc.ListCrew(testCtx, f.human, scopeA); err != nil || len(page.Items) != 1 {
		t.Fatal("stored workflow not listed", len(page.Items), err)
	}
	if err := save(func(c *Crew) { c.Role = "새 설명" }); err != nil {
		t.Fatal("another field", err)
	}
	if err := save(func(c *Crew) { c.Trigger.Cron = "0 9 * * TUE" }); err == nil || !strings.Contains(err.Error(), "trigger.cron: ") {
		t.Fatal("one bad schedule for another", err)
	}
	if err := save(func(c *Crew) { c.Graph.Nodes[1].Config["duration"] = "4일" }); err == nil || !strings.Contains(err.Error(), "graph.nodes[rest].config.duration: ") {
		t.Fatal("one bad time for another", err)
	}
	if err := save(func(c *Crew) { c.Enabled = false }); err != nil {
		t.Fatal("turn off", err)
	}
	if err := save(func(c *Crew) { c.Enabled = true }); err == nil || !strings.Contains(err.Error(), "trigger.cron: ") {
		t.Fatal("a schedule that never comes was turned on", err)
	}
	if err := save(func(c *Crew) { c.Enabled, c.Trigger.Cron = true, "0 9 * * 1" }); err != nil {
		t.Fatal("repaired schedule", err)
	}
}

// The time zone of a schedule is stored and given back; a webhook has none.
func TestScheduleKeepsItsTimeZone(t *testing.T) {
	f := newFixture(t)
	r := f.crew(zoned("Asia/Seoul"))
	if r.Crew.Trigger.Zone != "Asia/Seoul" {
		t.Fatalf("trigger = %+v", r.Crew.Trigger)
	}
	hook := zoned("Asia/Seoul")
	hook.Handle, hook.Trigger.Kind, hook.Trigger.Cron = "웹훅", "webhook", ""
	if _, err := f.svc.CreateCrew(testCtx, f.human, CrewInput{Scope: scopeA, Crew: hook}); !errors.Is(err, ErrInvalid) {
		t.Fatal("a webhook with a time zone", err)
	}
}

// An app from before time zones sends a schedule without one, whatever the person changed in it.
func TestScheduleKeepsItsTimeZoneWhenAnOlderAppSaves(t *testing.T) {
	f := newFixture(t)
	r := f.crew(zoned(""))
	save := func(c Crew) *Crew {
		t.Helper()
		up, err := f.svc.UpdateCrew(testCtx, f.human, r.ID, CrewUpdate{Scope: scopeA, ExpectedRevision: r.Revision, Crew: &c})
		if err != nil {
			t.Fatal(err)
		}
		r = up
		return up.Crew
	}
	if c := save(zoned("Asia/Seoul")); c.Trigger.Zone != "Asia/Seoul" {
		t.Fatalf("set = %+v", c.Trigger)
	}
	renamed := zoned("")
	renamed.Role = "새 설명"
	if c := save(renamed); c.Role != "새 설명" || c.Trigger.Zone != "Asia/Seoul" {
		t.Fatalf("another field = %+v", c.Trigger)
	}
	if renamed.Trigger.Zone != "" {
		t.Fatal("the caller's definition was changed")
	}
	later := renamed
	later.Trigger = &CrewTrigger{Kind: "schedule", Cron: "0 21 * * *"}
	if c := save(later); c.Trigger.Cron != "0 21 * * *" || c.Trigger.Zone != "Asia/Seoul" {
		t.Fatalf("another time = %+v", c.Trigger)
	}
	// The version from before the zone, put back as it was, runs on the clock it ran on.
	if c := save(zoned("")); c.Trigger.Zone != "" {
		t.Fatalf("an earlier version = %+v", c.Trigger)
	}
	if c := save(zoned("Europe/Berlin")); c.Trigger.Zone != "Europe/Berlin" {
		t.Fatalf("another zone = %+v", c.Trigger)
	}
	hook := zoned("")
	hook.Trigger = &CrewTrigger{Kind: "webhook"}
	if c := save(hook); c.Trigger.Zone != "" {
		t.Fatalf("no schedule any more = %+v", c.Trigger)
	}
}
