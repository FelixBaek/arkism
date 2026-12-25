package crewrun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// scheduleWindow is how old a missed time may be and still run once the runner is back.
const scheduleWindow = 24 * time.Hour

// firing is what this process knows of one schedule workflow's due times.
type firing struct {
	settled time.Time // times up to here ran or are skipped
	warned  time.Time // the time whose failure is in the log already
}

// scheduleInput is what a schedule run starts with.
type scheduleInput struct {
	At     time.Time `json:"scheduled_at"`
	Runner string    `json:"runner,omitempty"` // the runner process that started it (Engine.process); no step sees it
}

func scheduleOf(r Run) (in scheduleInput) {
	_ = json.Unmarshal([]byte(r.State.Input), &in)
	return in
}

// process names this runner process. Its schedule runs carry the name: a start is the same request again only when this
// process repeats it, another runner's is refused, and a run it started but does not drive is found (leftUndriven).
func (e *Engine) process() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.name == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		e.name = hex.EncodeToString(b)
	}
	return e.name
}

// FireSchedules starts the schedule workflows that are due, each due time once. A time missed while the
// runner was off (or Arkism did not answer) runs late; only the latest one of the last day does, so coming
// back never starts a burst of old runs. It returns the runs it started.
func (e *Engine) FireSchedules(ctx context.Context, now time.Time) []string {
	minute := now.Truncate(time.Minute)
	if e.fired == nil {
		e.fired, e.plans = map[string]*firing{}, map[Trigger]plan{}
	}
	var started []string
	for _, it := range e.scheduled() {
		f := e.fired[it.ID]
		if f == nil {
			f = &firing{}
			e.fired[it.ID] = f
		}
		due, id, err := e.fire(ctx, it, f, minute)
		if id != "" {
			started = append(started, id)
			e.Go(ctx, id)
		}
		if err != nil && !f.warned.Equal(due) {
			f.warned = due
			e.log().Warn("crew schedule start", "workflow_id", it.ID, "scheduled_at", due.Format(time.RFC3339), "error", err.Error())
		}
		if err == nil || !mayPass(err) { // otherwise the next tick asks again
			f.settled = minute
		}
	}
	return started
}

// scheduled are the enabled schedule workflows.
func (e *Engine) scheduled() []CrewItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []CrewItem
	for _, it := range e.crew {
		if it.startsBy("schedule") {
			out = append(out, it)
		}
	}
	return out
}

// startsBy tells whether the item is a workflow that is on and starts by this kind of trigger.
func (it CrewItem) startsBy(kind string) bool {
	return it.Crew.Enabled && it.hasTrigger(kind)
}

func (it CrewItem) hasTrigger(kind string) bool {
	t := it.Crew.Trigger
	return it.Crew.Type == "workflow" && t != nil && t.Kind == kind
}

// fire starts the run of the workflow's latest due time that has none yet. The run ID is empty when there
// is no such time or another runner has started it.
func (e *Engine) fire(ctx context.Context, it CrewItem, f *firing, minute time.Time) (time.Time, string, error) {
	due, ok := e.dueTime(it, f.settled, minute)
	if !ok {
		return due, "", nil
	}
	// One switched off or changed since the definitions were read must not start as it was.
	it, ok, err := e.current(ctx, it.ID)
	if err != nil || !ok || !it.startsBy("schedule") {
		return due, "", err
	}
	if due, ok = e.dueTime(it, f.settled, minute); !ok {
		return due, "", nil
	}
	if f.settled.IsZero() {
		if ran, err := e.alreadyRan(ctx, it.ID, due); ran || err != nil {
			return due, "", err
		}
	}
	run, err := e.startRun(ctx, "schedule "+it.ID+" "+due.UTC().Format(time.RFC3339), it.ID, "schedule", scheduleInput{due, e.process()})
	if apiCode(err) == "revision_conflict" {
		return due, "", nil // another runner's, or this one's from before the workflow was changed (see StartRequested)
	}
	return due, run.ID, err
}

// dueTime is the latest time of the schedule after settled, up to the given minute.
func (e *Engine) dueTime(it CrewItem, settled, minute time.Time) (time.Time, bool) {
	p := e.plan(it)
	if p.cron == nil {
		return time.Time{}, false
	}
	if oldest := minute.Add(-scheduleWindow); settled.Before(oldest) {
		settled = oldest
	}
	due, ok := p.cron.Last(settled, minute.In(p.zone))
	// A late run is for the schedule as it was then: one set, changed or turned on since waits for its next time.
	return due, ok && (due.Equal(minute) || !due.Before(it.UpdatedAt.Truncate(time.Minute)))
}

// plan is a schedule that was read: its times and the clock they are on.
type plan struct {
	cron *Cron
	zone *time.Location
}

// plan is the schedule of a workflow, empty for one that cannot be read (logged once).
func (e *Engine) plan(it CrewItem) plan {
	t := *it.Crew.Trigger
	p, ok := e.plans[t]
	if !ok {
		var err error
		if p.cron, err = ParseCron(t.Cron); err == nil {
			p.zone, err = e.zone(t.Zone)
		}
		if err != nil {
			p = plan{}
			e.log().Warn("crew schedule", "workflow_id", it.ID, "error", err.Error())
		}
		e.plans[t] = p
	}
	return p
}

// zone is the clock a schedule runs on: the one it was set on or, for one saved without a zone, the runner's.
func (e *Engine) zone(name string) (*time.Location, error) {
	switch {
	case name != "":
		return time.LoadLocation(name)
	case e.Loc != nil:
		return e.Loc, nil
	}
	return time.Local, nil
}

// alreadyRan looks for the due time in the stored runs. The first look at a workflow after a start needs
// it: a run an earlier version made has no request ID that would stop a second one.
func (e *Engine) alreadyRan(ctx context.Context, crewID string, due time.Time) (bool, error) {
	runs, err := e.Store.CrewRuns(ctx, crewID, 200)
	if err != nil {
		return false, err
	}
	runs = slices.DeleteFunc(runs, func(r Run) bool { return r.State.Trigger != "schedule" })
	if len(runs) == 0 {
		return false, nil
	}
	last, err := e.Store.GetRun(ctx, slices.MaxFunc(runs, func(a, b Run) int { return a.CreatedAt.Compare(b.CreatedAt) }).ID)
	return err == nil && !scheduleOf(last).At.Before(due), err
}

// leftUndriven tells whether it is a schedule run this process started and nothing has touched: the answer to its
// start was lost, or an update was being installed.
func (e *Engine) leftUndriven(ctx context.Context, r Run) bool {
	if r.State.Trigger != "schedule" || !untouched(r) {
		return false
	}
	r, err := e.Store.GetRun(ctx, r.ID) // the list leaves the input out
	return err == nil && scheduleOf(r).Runner == e.process()
}

// mayPass tells an error a later call may not meet (no connection, a server that restarts, a token being
// renewed) from a refusal that stays.
func mayPass(err error) bool {
	var a *APIError
	return !errors.As(err, &a) || a.Status >= 500 ||
		slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests}, a.Status)
}
