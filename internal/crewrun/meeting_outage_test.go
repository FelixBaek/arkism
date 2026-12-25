package crewrun

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// flakyMeetings makes meetings with their own ids, and fails reads, writes or both as told.
type flakyMeetings struct {
	*fakeMeetings
	made, reads atomic.Int32
	away        atomic.Bool
	failRead    func(n int32) bool
	update      func(r MeetingRecord, lease string) (MeetingRecord, error)
}

func (f *flakyMeetings) CreateMeeting(ctx context.Context, team, title, topic string) (MeetingRecord, error) {
	rec, _ := creatingMeetings{f.fakeMeetings}.CreateMeeting(ctx, team, title, topic)
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.recs, rec.ID)
	rec.ID = fmt.Sprintf("m%d", f.made.Add(1))
	f.recs[rec.ID] = rec
	return rec, nil
}

func (f *flakyMeetings) GetMeeting(ctx context.Context, id string) (MeetingRecord, error) {
	if err := ctx.Err(); err != nil {
		return MeetingRecord{}, err
	}
	if n := f.reads.Add(1); f.away.Load() || f.failRead != nil && f.failRead(n) {
		return MeetingRecord{}, &APIError{503, "unavailable"}
	}
	return f.fakeMeetings.GetMeeting(ctx, id)
}

func (f *flakyMeetings) UpdateMeeting(ctx context.Context, r MeetingRecord, lease string) (MeetingRecord, error) {
	if f.away.Load() {
		return MeetingRecord{}, &APIError{503, "unavailable"}
	}
	if f.update != nil {
		return f.update(r, lease)
	}
	out, err := f.fakeMeetings.UpdateMeeting(ctx, r, lease)
	if err == nil && !terminalMeeting(out.Meeting.Status) { // the server leases it for two minutes
		until := time.Now().Add(2 * time.Minute)
		f.mu.Lock()
		out.Meeting.LeaseUntil = &until
		f.recs[r.ID] = cloneRec(out)
		f.mu.Unlock()
	}
	return out, err
}

func (f *flakyMeetings) note(id string) {
	f.person(id, func(m *Meeting) { m.NotesPending = append(m.NotesPending, MeetingNote{By: "felix", Text: "note"}) })
}

func newFlakyRig(t *testing.T) (meetingRig, *flakyMeetings) {
	t.Helper()
	save, poll, closing := meetingSaveWait, teamPoll, meetingCloseWait
	meetingSaveWait, teamPoll, meetingCloseWait = time.Millisecond, time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { meetingSaveWait, teamPoll, meetingCloseWait = save, poll, closing })
	rig := newMeetingRig(t, baseItems(teamItem("round_robin", &TeamEnding{MaxRounds: 1}, threeMembers()...))...)
	f := &flakyMeetings{fakeMeetings: rig.store}
	rig.e.Meetings = f
	return rig, f
}

func (r meetingRig) paid() int {
	r.ai.mu.Lock()
	defer r.ai.mu.Unlock()
	return len(r.ai.specs)
}

// One failed read anywhere in a team step neither fails the step nor buys a second meeting.
func TestTeamStepKeepsItsMeetingThroughAnOutage(t *testing.T) {
	step := map[string]string{"team": "team", "topic": "x", "timeout": "10s"}
	rig, f := newFlakyRig(t)
	if _, err := rig.e.runTeam(context.Background(), step, nil); err != nil {
		t.Fatal(err)
	}
	want, reads := rig.paid(), f.reads.Load()
	for at := int32(1); at <= reads; at++ {
		for _, retries := range []string{"0", "1"} {
			rig, f := newFlakyRig(t)
			f.failRead = func(n int32) bool { return n == at }
			step["retries"] = retries
			out, err := rig.e.runTeam(context.Background(), step, nil)
			if err != nil || asMeetingID(out) != "m1" || f.made.Load() != 1 || rig.paid() != want || f.recs["m1"].Meeting.Status != "concluded" {
				t.Fatalf("read %d of %d failed, retries %s: %v %v, %d meetings, %d paid calls, want %d", at, reads, retries, out, err, f.made.Load(), rig.paid(), want)
			}
		}
	}
}

func asMeetingID(out any) any { m, _ := out.(map[string]any); return m["meeting_id"] }

// A drive that cannot read the record leaves the meeting running for the next one.
func TestDriveLeavesTheMeetingOpenWhenTheServerIsAway(t *testing.T) {
	rig, f := newFlakyRig(t)
	rig.add("m", Meeting{MaxRounds: 1})
	f.failRead = func(n int32) bool { return n == 3 }
	if err := rig.e.DriveMeeting(context.Background(), "m"); !transient(err) || f.recs["m"].Meeting.Status != "running" {
		t.Fatal(err, f.recs["m"].Meeting.Status)
	}
}

// A step that times out or is cancelled ends its meeting, at once or when the server is back.
func TestEndedTeamStepClosesItsMeeting(t *testing.T) {
	for _, c := range []struct {
		name          string
		cancel, away  bool
		want, timeout string
	}{
		{"timeout", false, false, "team_timeout", "300ms"},
		{"cancelled", true, false, "context canceled", "60s"},
		{"timeout while away", false, true, "team_timeout", "300ms"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rig, f := newFlakyRig(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			answer, turns := rig.ai.answer, atomic.Int32{}
			rig.ai.answer = func(s aiSpec) (string, error) {
				if turns.Add(1) == 2 {
					f.away.Store(c.away)
					if c.cancel {
						cancel()
					} else if !c.away {
						time.Sleep(400 * time.Millisecond)
					}
				}
				return answer(s)
			}
			_, err := rig.e.runTeam(ctx, map[string]string{"team": "team", "topic": "x", "retries": "2", "timeout": c.timeout}, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) || f.made.Load() != 1 {
				t.Fatal(err, f.made.Load())
			}
			paid := rig.paid()
			if c.away == terminalMeeting(f.recs["m1"].Meeting.Status) {
				t.Fatal("after the step:", f.recs["m1"].Meeting.Status)
			}
			f.away.Store(false)
			rig.e.Now = func() time.Time { return time.Now().Add(time.Hour) }
			if err := rig.e.PollMeetings(context.Background()); err != nil {
				t.Fatal(err)
			}
			rig.e.Wait()
			if m := f.recs["m1"].Meeting; m.Status != "failed" || rig.paid() != paid {
				t.Fatalf("%s, %d paid calls after the step's %d", m.Status, rig.paid(), paid)
			}
		})
	}
}

// A paid turn is stored once, and a person's note survives, whatever happens around its write.
func TestMeetingStoresAPaidTurnOnce(t *testing.T) {
	isTurn := func(r MeetingRecord) bool { return len(r.Meeting.Turns) == 2 && r.Meeting.Turns[1].Kind == "turn" }
	for name, arm := range map[string]func(f *flakyMeetings){
		"answer lost, then a note": func(f *flakyMeetings) {
			done := false
			f.update = func(r MeetingRecord, lease string) (MeetingRecord, error) {
				out, err := f.fakeMeetings.UpdateMeeting(context.Background(), r, lease)
				if err == nil && !done && isTurn(r) {
					done = true
					f.note(r.ID)
					return MeetingRecord{}, &APIError{502, "bad_gateway"}
				}
				return out, err
			}
		},
		"conflict, then a failed read": func(f *flakyMeetings) {
			done, fail := false, false
			f.failRead = func(int32) bool { was := fail; fail = false; return was }
			f.update = func(r MeetingRecord, lease string) (MeetingRecord, error) {
				if !done && isTurn(r) {
					done, fail = true, true
					f.note(r.ID)
				}
				return f.fakeMeetings.UpdateMeeting(context.Background(), r, lease)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			rig, f := newFlakyRig(t)
			rig.add("m", Meeting{MaxRounds: 2})
			arm(f)
			if err := rig.e.DriveMeeting(context.Background(), "m"); err != nil {
				t.Fatal(err)
			}
			m := f.recs["m"].Meeting
			var spoken []string
			notes := 0
			for _, turn := range m.Turns {
				if turn.Kind == "human" {
					notes++
				} else if turn.Kind == "turn" {
					spoken = append(spoken, fmt.Sprint(turn.Round, turn.AgentID))
				}
			}
			unique := slices.Compact(slices.Sorted(slices.Values(spoken)))
			// brief, turns and conclusion are one paid call each
			if m.Status != "concluded" || notes != 1 || len(unique) != len(spoken) || rig.paid() != len(spoken)+2 {
				t.Fatalf("%s, notes %d, turns %v, paid %d", m.Status, notes, spoken, rig.paid())
			}
		})
	}
}

// Notes that became turns in a stored write do not come back when its answer is lost.
func TestMergeSkipsLandedTurnsAndTheirNotes(t *testing.T) {
	note, late := MeetingNote{By: "felix", Text: "first"}, MeetingNote{By: "felix", Text: "late"}
	human := MeetingTurn{Seq: 1, Round: 1, Kind: "human", Speaker: "felix", Text: "first", OK: true}
	base := MeetingRecord{ID: "m", Revision: 3, Meeting: Meeting{Status: "running", NotesPending: []MeetingNote{note}}}
	fresh := MeetingRecord{ID: "m", Revision: 5, Meeting: Meeting{Status: "running", Turns: []MeetingTurn{human}, NotesPending: []MeetingNote{note, late}}}
	for _, unsure := range []bool{true, false} {
		x := &meetingExec{base: base, m: Meeting{Status: "running", Turns: []MeetingTurn{human}, NotesPending: []MeetingNote{}}, unsure: unsure}
		x.merge(fresh)
		turns, notes := 1, 2 // the same words noted again are a new note
		if !unsure {
			turns, notes = 2, 1
		}
		if len(x.m.Turns) != turns || len(x.m.NotesPending) != notes {
			t.Fatal(unsure, x.m.Turns, x.m.NotesPending)
		}
	}
}

func TestLinkedMeetingWatchToleratesAFailedRead(t *testing.T) {
	rig, f := newFlakyRig(t)
	rig.add("m", Meeting{MaxRounds: 1, Status: "running"})
	f.failRead = func(n int32) bool { return n <= 3 }
	rig.e.flowPollInterval = time.Millisecond
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); rig.e.watchFlowMeeting(ctx, "m", stop, cancel) }()
	for end := time.Now().Add(5 * time.Second); f.reads.Load() < 5 && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil || f.reads.Load() < 5 {
		t.Fatal("stopped by a failed read:", context.Cause(ctx), f.reads.Load())
	}
	f.person("m", func(m *Meeting) { m.Status = "stopping" })
	<-done
	if context.Cause(ctx) != errFlowMeetingStop {
		t.Fatal(context.Cause(ctx))
	}
	close(stop)
}

func TestStepDrivesOnlyAMeetingNoOtherEngineHolds(t *testing.T) {
	e, now := &Engine{}, time.Now()
	ours, theirs, past := now.Add(time.Minute), now.Add(2*time.Minute), now.Add(-time.Minute)
	e.holdMeeting("m")
	e.changeStepMeeting("m", func(s *stepMeeting) { s.lease = &ours })
	for want, leases := range map[bool][]*time.Time{true: {nil, &past, &ours}, false: {&theirs}} {
		for _, lease := range leases {
			if e.mayDrive("m", Meeting{Status: "running", LeaseUntil: lease}) != want {
				t.Fatal(lease, want)
			}
		}
	}
}
