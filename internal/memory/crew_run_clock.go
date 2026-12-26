package memory

import "time"

// asksPerson tells whether a run, or the workflow or meeting it waits for, has a question that nobody has answered.
func asksPerson(run *CrewRun) bool {
	w := run.Waiting
	if run.Status != "waiting" || w == nil {
		return false
	}
	if w.Kind == "child" {
		return w.DecisionKind != ""
	}
	_, answered := run.Decisions[w.NodeID]
	return !answered && (w.Kind == "approval" || w.Kind == "budget")
}

// timeUp tells whether a run has used up its limits.max_minutes. While a person is asked its clock stands still.
func timeUp(run *CrewRun) bool {
	return run.Deadline != nil && !run.Deadline.After(time.Now()) && !asksPerson(run)
}

// keepClock notes when a run began to ask a person and, with the answer, moves its deadline on by the time that took.
// A question from before servers noted that counts from the last change of the stored run.
func keepClock(run *CrewRun, stored Record) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	var asked *time.Time
	if asksPerson(stored.CrewRun) {
		if asked = stored.CrewRun.Waiting.AskedAt; asked == nil {
			asked = &stored.UpdatedAt
		}
	}
	if !asksPerson(run) {
		if asked != nil && run.Deadline != nil {
			later := run.Deadline.Add(max(0, now.Sub(*asked)))
			run.Deadline = &later
		}
		asked = nil
	} else if asked == nil {
		asked = &now
	}
	if run.Waiting != nil && run.Waiting.AskedAt != asked {
		w := *run.Waiting // the stored run may share it
		w.AskedAt = asked
		run.Waiting = &w
	}
}
