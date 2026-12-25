package crewrun

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

// scheduleWF is a schedule workflow that ends at once, last saved at updated.
func scheduleWF(cron string, updated time.Time) CrewItem {
	it := wf("w", &Graph{Nodes: []Node{node("s", "schedule")}})
	it.Crew.Trigger = &Trigger{Kind: "schedule", Cron: cron}
	it.UpdatedAt = updated
	return it
}

// restart is a new runner process on the same stored data.
func restart(t *testing.T, s Store) *Engine {
	t.Helper()
	e := testEngine(t, nil)
	e.Store = s
	if err := e.LoadCrew(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

// scheduledTimes are the due times of the stored schedule runs, in order; every run must have ended well.
func scheduledTimes(t *testing.T, fs *fakeStore, engines ...*Engine) []string {
	t.Helper()
	for _, e := range engines {
		e.Wait()
	}
	out := []string{}
	for _, r := range fs.runs {
		if r.State.Trigger != "schedule" || r.State.Status != "succeeded" {
			t.Fatalf("schedule run = %+v", r.State)
		}
		out = append(out, scheduleOf(r).At.UTC().Format("01-02T15:04"))
	}
	slices.Sort(out)
	return out
}

func TestScheduleRunsOncePerDueTimeAcrossRestarts(t *testing.T) {
	ctx, day := context.Background(), time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	at := func(h, m, s int) time.Time {
		return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
	}
	fs := newFakeStore(scheduleWF("* * * * *", day.Add(-time.Hour)))
	// a run the version before this one started: it has no request ID
	if _, err := fs.CreateRun(ctx, RunState{CrewID: "w", CrewRevision: 1, Trigger: "schedule", Status: "succeeded",
		Input: `{"scheduled_at":"` + at(10, 4, 0).Format(time.RFC3339) + `"}`}); err != nil {
		t.Fatal(err)
	}
	var engines []*Engine
	for _, s := range []time.Time{at(10, 4, 50), at(10, 5, 5), at(10, 5, 20), at(10, 5, 40), at(10, 6, 1)} {
		e := restart(t, fs)
		engines = append(engines, e)
		e.FireSchedules(ctx, s)
		e.FireSchedules(ctx, s.Add(5*time.Second))
	}
	if got := scheduledTimes(t, fs, engines...); !slices.Equal(got, []string{"10-02T10:04", "10-02T10:05", "10-02T10:06"}) {
		t.Fatalf("runs = %v", got)
	}
}

// A run started by hand after the last scheduled one does not hide it from a runner that has just started.
func TestScheduleFindsItsLastRunBehindAManualOne(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	fs := newFakeStore(scheduleWF("0 9 * * *", at.Add(-time.Hour)))
	for i, st := range []RunState{{Trigger: "schedule", Input: `{"scheduled_at":"2026-10-02T09:00:00Z"}`}, {Trigger: "manual"}} {
		st.CrewID, st.CrewRevision, st.Status = "w", 1, "succeeded"
		r, err := fs.CreateRun(ctx, st)
		if err != nil {
			t.Fatal(err)
		}
		r.CreatedAt = at.Add(time.Duration(i) * time.Second)
		fs.runs[r.ID] = r
	}
	if got := restart(t, fs).FireSchedules(ctx, at.Add(20*time.Second)); len(got) != 0 {
		t.Fatalf("the time that had its run ran again: %v", got)
	}
}

// The time a person sets is on their clock, wherever the runner is; one saved before zones is on the runner's.
func TestScheduleRunsOnTheClockItWasSetOn(t *testing.T) {
	ctx, day := context.Background(), time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	for trigger, want := range map[string][]string{
		`{"kind":"schedule","cron":"26 20 * * *","zone":"Asia/Seoul"}`: {"10-02T11:26"},
		`{"kind":"schedule","cron":"26 20 * * 5","zone":"Asia/Seoul"}`: {"10-02T11:26"},
		`{"kind":"schedule","cron":"26 5 * * 6","zone":"Asia/Seoul"}`:  {"10-02T20:26"}, // Saturday there, Friday here
		`{"kind":"schedule","cron":"26 20 * * *"}`:                     {"10-02T20:26"},
		`{"kind":"schedule","cron":"26 20 * * *","zone":"Nowhere/X"}`:  {},
	} {
		t.Run(trigger, func(t *testing.T) {
			it := scheduleWF("", day.Add(-time.Hour))
			if err := json.Unmarshal([]byte(trigger), it.Crew.Trigger); err != nil {
				t.Fatal(err)
			}
			fs := newFakeStore(it)
			e := restart(t, fs)
			e.Loc = time.UTC
			for m := range 24 * 60 {
				e.FireSchedules(ctx, day.Add(time.Duration(m)*time.Minute+5*time.Second))
			}
			if got := scheduledTimes(t, fs, e); !slices.Equal(got, want) {
				t.Fatalf("runs = %v, want %v", got, want)
			}
		})
	}
}

func TestMissedScheduleRunsLateOnceAndNeverInABurst(t *testing.T) {
	ctx, day := context.Background(), time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		cron    string
		updated time.Time
		back    time.Time // the runner is on again
		want    []string
	}{
		"a minute late":              {"47 10 * * *", day.Add(-time.Hour), day.Add(10*time.Hour + 48*time.Minute + 22*time.Second), []string{"10-02T10:47"}},
		"hours off, every 5 minutes": {"*/5 * * * *", day.Add(-time.Hour), day.Add(10*time.Hour + 48*time.Minute), []string{"10-02T10:45"}},
		"a week off, daily":          {"0 9 * * *", day.AddDate(0, 0, -7), day.Add(8 * time.Hour), []string{"10-01T09:00"}},
		"older than a day":           {"0 9 30 * *", day.AddDate(0, 0, -7), day.Add(10 * time.Hour), []string{}},
		"set after its time":         {"0 9 * * *", day.Add(9*time.Hour + 30*time.Minute), day.Add(10 * time.Hour), []string{}},
		"set in its minute":          {"0 9 * * *", day.Add(9*time.Hour + 40*time.Second), day.Add(9*time.Hour + 50*time.Second), []string{"10-02T09:00"}},
	} {
		t.Run(name, func(t *testing.T) {
			fs := newFakeStore(scheduleWF(c.cron, c.updated))
			first := restart(t, fs)
			first.FireSchedules(ctx, c.back)
			first.FireSchedules(ctx, c.back.Add(15*time.Second))
			again := restart(t, fs)
			again.FireSchedules(ctx, c.back.Add(30*time.Second))
			if got := scheduledTimes(t, fs, first, again); !slices.Equal(got, c.want) {
				t.Fatalf("runs = %v, want %v", got, c.want)
			}
		})
	}
}

// flakyStore answers some calls with an error; lost stores the run all the same.
type flakyStore struct {
	*fakeStore
	createErr, listErr error
	lost               bool
	creates            int
	versions           []CrewItem // what later saves replaced
}

func (s *flakyStore) CrewVersions(context.Context, string) ([]CrewItem, error) {
	return s.versions, nil
}

func (s *flakyStore) CrewRuns(ctx context.Context, id string, limit int) ([]Run, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.fakeStore.CrewRuns(ctx, id, limit)
}

func (s *flakyStore) CreateRun(ctx context.Context, st RunState) (Run, error) {
	s.creates++
	if s.createErr != nil {
		if s.lost {
			_, _ = s.fakeStore.CreateRun(ctx, st)
		}
		return Run{}, s.createErr
	}
	return s.fakeStore.CreateRun(ctx, st)
}

func TestFailedScheduleStartIsAskedAgain(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	later := at.Add(3 * time.Minute)
	for name, c := range map[string]struct {
		store *flakyStore
		want  []string
	}{
		"no connection":     {&flakyStore{createErr: errors.New("connection refused")}, []string{"10-02T09:00"}},
		"answer lost":       {&flakyStore{createErr: errors.New("timeout"), lost: true}, []string{"10-02T09:00"}},
		"server restarting": {&flakyStore{createErr: &APIError{503, "unavailable"}}, []string{"10-02T09:00"}},
		"history unread":    {&flakyStore{listErr: errors.New("timeout")}, []string{"10-02T09:00"}},
		"refused":           {&flakyStore{createErr: &APIError{400, "invalid_request"}}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			c.store.fakeStore = newFakeStore(scheduleWF("0 9 * * *", at.Add(-time.Hour)))
			e := restart(t, c.store)
			e.FireSchedules(ctx, at)
			c.store.createErr, c.store.listErr = nil, nil
			e.FireSchedules(ctx, later)
			e.FireSchedules(ctx, later.Add(15*time.Second))
			if err := e.PollWaiting(ctx); err != nil {
				t.Fatal(err)
			}
			if got := scheduledTimes(t, c.store.fakeStore, e); !slices.Equal(got, c.want) {
				t.Fatalf("runs = %v, want %v", got, c.want)
			}
		})
	}
}

// A second runner on the same Arkism leaves a run to the one that started it.
func TestScheduleLeavesAnotherRunnersRunAlone(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	fs := newFakeStore(scheduleWF("* * * * *", at.Add(-time.Hour)))
	one, two := restart(t, fs), restart(t, fs)
	one.FireSchedules(ctx, at.Add(-time.Minute))
	two.FireSchedules(ctx, at.Add(-time.Minute))
	one.Wait()
	one.Admit = func() (func(), error) { return nil, errors.New("busy") } // it has started the run, but not driven it yet
	started := one.FireSchedules(ctx, at)
	if len(started) != 1 {
		t.Fatalf("the first runner started %v", started)
	}
	if got := two.FireSchedules(ctx, at); len(got) != 0 {
		t.Fatalf("the second runner took %v", got)
	}
	two.Wait()
	if r, _ := fs.GetRun(ctx, started[0]); r.State.Status != "running" {
		t.Fatalf("another runner's run was driven: %s", r.State.Status)
	}
}

// Two runners that both met an outage at the due time ask again; only the one that started the run drives it.
func TestScheduleAfterAnOutageIsDrivenByOneRunner(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	fs := &flakyStore{fakeStore: newFakeStore(scheduleWF("* * * * *", at.Add(-time.Hour)))}
	one, two := restart(t, fs), restart(t, fs)
	for _, e := range []*Engine{one, two} {
		e.FireSchedules(ctx, at.Add(-time.Minute))
		e.Wait()
	}
	fs.createErr = errors.New("connection refused")
	one.FireSchedules(ctx, at)
	two.FireSchedules(ctx, at)
	fs.createErr = nil
	one.Admit = func() (func(), error) { return nil, errors.New("busy") } // it has started the run, but not driven it yet
	started := one.FireSchedules(ctx, at.Add(15*time.Second))
	if len(started) != 1 {
		t.Fatalf("the first runner started %v", started)
	}
	if got := two.FireSchedules(ctx, at.Add(20*time.Second)); len(got) != 0 {
		t.Fatalf("the second runner took %v", got)
	}
	if err := two.PollWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	two.Wait()
	if r, _ := fs.GetRun(ctx, started[0]); r.State.Status != "running" {
		t.Fatalf("another runner's run was driven: %s", r.State.Status)
	}
	one.Admit = nil
	if err := one.PollWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	if got := scheduledTimes(t, fs.fakeStore, one, two); !slices.Equal(got, []string{"10-02T08:59", "10-02T09:00"}) {
		t.Fatalf("runs = %v", got)
	}
}

// The server stored the run, but its answer was lost. By the time it answers again the schedule's next time has come or
// the workflow was changed; the run is driven all the same.
func TestScheduleRunWithALostAnswerIsDriven(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	for name, c := range map[string]struct {
		change func(*CrewItem)
		again  time.Duration // after the due time
		want   []string
	}{
		"next time came":   {func(*CrewItem) {}, time.Minute, []string{"10-02T08:59", "10-02T09:00", "10-02T09:01"}},
		"workflow changed": {func(it *CrewItem) { it.Revision, it.UpdatedAt = 2, at.Add(20*time.Second) }, 30 * time.Second, []string{"10-02T08:59", "10-02T09:00"}},
	} {
		t.Run(name, func(t *testing.T) {
			it := scheduleWF("* * * * *", at.Add(-time.Hour))
			fs := &flakyStore{fakeStore: newFakeStore(it), versions: []CrewItem{it}}
			e := restart(t, fs)
			e.FireSchedules(ctx, at.Add(-time.Minute))
			fs.createErr, fs.lost = errors.New("timeout"), true
			e.FireSchedules(ctx, at)
			fs.createErr = nil
			c.change(&fs.crew[0])
			e.FireSchedules(ctx, at.Add(c.again))
			if err := e.PollWaiting(ctx); err != nil {
				t.Fatal(err)
			}
			if got := scheduledTimes(t, fs.fakeStore, e); !slices.Equal(got, c.want) {
				t.Fatalf("runs = %v, want %v", got, c.want)
			}
		})
	}
}

// The runner's mark in the stored input is not for the steps: they get the due time, as ever.
func TestScheduleStepsGetTheDueTimeOnly(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	it := scheduleWF("0 9 * * *", at.Add(-time.Hour))
	it.Crew.Graph = &Graph{Nodes: []Node{node("s", "schedule"), node("end", "end", "summary", "{{trigger}} {{in}}")}, Edges: []Edge{edge("s", "end")}}
	fs := newFakeStore(it)
	e := restart(t, fs)
	started := e.FireSchedules(ctx, at)
	e.Wait()
	const due = `{"scheduled_at":"2026-10-02T09:00:00Z"}`
	r, err := fs.GetRun(ctx, started[0])
	if err != nil || r.State.Summary != due+" "+due || r.State.Nodes["s"].Output != due {
		t.Fatalf("the steps got %q, %q, %v", r.State.Summary, r.State.Nodes["s"].Output, err)
	}
	if scheduleOf(r).Runner != e.process() {
		t.Fatalf("the run does not say who started it: %s", r.State.Input)
	}
}

// The definitions in memory are up to a minute old when a schedule comes due.
func TestDueScheduleRunsAsItIsNow(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 5, 0, time.UTC)
	for name, c := range map[string]struct {
		change func(*CrewItem)
		want   []string
	}{
		"switched off":  {func(it *CrewItem) { it.Crew.Enabled = false }, []string{}},
		"other trigger": {func(it *CrewItem) { it.Crew.Trigger = &Trigger{Kind: "webhook"} }, []string{}},
		"moved":         {func(it *CrewItem) { it.Crew.Trigger = &Trigger{Kind: "schedule", Cron: "0 10 * * *"} }, []string{}},
		"other steps":   {func(it *CrewItem) { it.Crew.Graph = &Graph{Nodes: []Node{node("new", "schedule")}} }, []string{"10-02T09:00"}},
	} {
		t.Run(name, func(t *testing.T) {
			fs := newFakeStore(scheduleWF("0 9 * * *", at.Add(-time.Hour)))
			e := restart(t, fs)
			c.change(&fs.crew[0])
			fs.crew[0].Revision, fs.crew[0].UpdatedAt = 2, at.Add(-20*time.Second)
			e.FireSchedules(ctx, at)
			if got := scheduledTimes(t, fs, e); !slices.Equal(got, c.want) {
				t.Fatalf("runs = %v, want %v", got, c.want)
			}
			for _, r := range fs.runs {
				if r.State.CrewRevision != 2 || r.State.Nodes["new"] == nil {
					t.Fatalf("the run has the old steps: %+v", r.State)
				}
			}
		})
	}
}
