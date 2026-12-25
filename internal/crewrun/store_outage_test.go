package crewrun

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A short server failure while a model works does not end the call that is already paid for.
func TestFlowRidesOutAShortStoreFailure(t *testing.T) {
	e, fs, run := newFlowFixture(t)
	started, exited := blockingFlow(e)
	done := driveFlow(e, context.Background(), run.ID)
	awaitFlow(t, started)
	set := func(err error) { fs.leaseMu.Lock(); fs.readErr, fs.renewErr = err, err; fs.leaseMu.Unlock() }
	set(&APIError{503, "unavailable"})
	select {
	case <-exited:
		t.Fatal("a 503 cancelled the running step")
	case <-time.After(100 * time.Millisecond):
	}
	set(nil)
	fs.requestCancel(run.ID)
	awaitFlow(t, exited) // the monitor still works
	_ = awaitDrive(t, done)
}

func TestFlowStopsBeforeItsLeaseEnds(t *testing.T) {
	away := &APIError{503, "unavailable"}
	if f := (&flowExecution{until: time.Now().Add(time.Minute)}); !f.rideOut(away) || f.rideOut(&APIError{403, "forbidden"}) || f.rideOut(nil) {
		t.Fatal("only a transient failure is ridden out")
	}
	if (&flowExecution{until: time.Now().Add(flowRequestTimeout)}).rideOut(away) {
		t.Fatal("kept working while another engine may take the run")
	}
}

// awayMeetings fails some writes with 503; lost ones are stored first, as when only the answer is lost.
type awayMeetings struct {
	*fakeMeetings
	calls int
	fail  func(call int) (refuse, lose bool)
}

func (f *awayMeetings) UpdateMeeting(ctx context.Context, r MeetingRecord, lease string) (MeetingRecord, error) {
	f.calls++
	refuse, lose := f.fail(f.calls)
	if refuse {
		return MeetingRecord{}, &APIError{503, "unavailable"}
	}
	out, err := f.fakeMeetings.UpdateMeeting(ctx, r, lease)
	if lose && err == nil {
		return MeetingRecord{}, &APIError{502, "bad_gateway"}
	}
	return out, err
}

func TestMeetingWaitsForTheServer(t *testing.T) {
	swapWait := meetingSaveWait
	meetingSaveWait = time.Millisecond
	t.Cleanup(func() { meetingSaveWait = swapWait })
	run := func(fail func(int) (bool, bool)) (Meeting, int) {
		rig := newMeetingRig(t, baseItems(teamItem("round_robin", &TeamEnding{MaxRounds: 1}, threeMembers()...))...)
		paid := 0
		answer := rig.ai.answer
		rig.ai.answer = func(s aiSpec) (string, error) {
			paid++
			if answer == nil {
				return defaultAnswer(s)
			}
			return answer(s)
		}
		rig.add("m", Meeting{MaxRounds: 1})
		rig.e.Meetings = &awayMeetings{fakeMeetings: rig.store, fail: fail}
		_ = rig.e.DriveMeeting(context.Background(), "m")
		return rig.store.recs["m"].Meeting, paid
	}
	want, paid := run(func(int) (bool, bool) { return false, false })
	if !terminalMeeting(want.Status) || want.Status == "failed" {
		t.Fatal(want.Status, want.EndedReason)
	}
	for name, fail := range map[string]func(int) (bool, bool){
		"refused":     func(n int) (bool, bool) { return n%2 == 0, false },
		"answer lost": func(n int) (bool, bool) { return false, true },
	} {
		got, again := run(fail)
		if got.Status != want.Status || len(got.Turns) != len(want.Turns) || again != paid {
			t.Fatalf("%s: %s with %d turns and %d paid calls; want %s, %d, %d", name, got.Status, len(got.Turns), again, want.Status, len(want.Turns), paid)
		}
	}
	// Still away when the drive gives up: the meeting stays running for a later poll.
	if got, _ := run(func(n int) (bool, bool) { return n > 2, false }); terminalMeeting(got.Status) {
		t.Fatal("ended while the server was away:", got.Status)
	}
}

// onceStore answers like the server: one run per key, and failures as told.
type onceStore struct {
	*fakeStore
	keys       map[string]string
	refuse     int
	loseAnswer bool
}

func (s *onceStore) CreateRunOnce(ctx context.Context, key string, st RunState) (Run, error) {
	if s.refuse > 0 {
		s.refuse--
		return Run{}, &APIError{503, "unavailable"}
	}
	id, ok := s.keys[key]
	if !ok {
		r, err := s.CreateRun(ctx, st)
		if err != nil {
			return Run{}, err
		}
		id = r.ID
		s.keys[key] = id
	}
	if s.loseAnswer {
		s.loseAnswer = false
		return Run{}, &APIError{502, "bad_gateway"}
	}
	return s.GetRun(ctx, id)
}

func scheduled(t *testing.T, s *onceStore, cron string, loc *time.Location) *Engine {
	t.Helper()
	it := wf("brief", &Graph{Nodes: []Node{node("s", "schedule")}})
	it.Crew.Trigger = &Trigger{Kind: "schedule", Cron: cron}
	s.crew = []CrewItem{it}
	e := testEngine(t, s.fakeStore)
	e.Store, e.Loc = s, loc
	if err := e.LoadCrew(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e
}

func newOnceStore() *onceStore {
	return &onceStore{fakeStore: newFakeStore(), keys: map[string]string{}}
}

func TestScheduleSurvivesAFailedStartAndARestart(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 10, 2, 9, 0, 1, 0, time.UTC)
	s := newOnceStore()
	s.refuse = 5 // away for more than a minute
	e := scheduled(t, s, "0 9 * * *", time.UTC)
	for i := range 8 {
		e.FireSchedules(ctx, at.Add(time.Duration(i)*15*time.Second))
	}
	e.Wait()
	if len(s.runs) != 1 || !strings.Contains(s.runs["run-1"].State.Input, "09:00:00") {
		t.Fatal("scheduled start lost or repeated:", s.runs)
	}
	// Restarted inside the minute, after a start whose answer was lost.
	s = newOnceStore()
	s.loseAnswer = true
	scheduled(t, s, "0 9 * * *", time.UTC).FireSchedules(ctx, at)
	e = scheduled(t, s, "0 9 * * *", time.UTC)
	e.FireSchedules(ctx, at.Add(20*time.Second))
	e.Wait()
	if len(s.runs) != 1 {
		t.Fatal("runs for one minute:", len(s.runs))
	}
	// Away for too long: the start is given up, not run hours late.
	s = newOnceStore()
	s.refuse = 1
	e = scheduled(t, s, "0 9 * * *", time.UTC)
	e.FireSchedules(ctx, at)
	e.FireSchedules(ctx, at.Add(scheduleGrace+time.Minute))
	if len(s.runs) != 0 {
		t.Fatal("started late")
	}
}

func TestScheduleFollowsSummerTime(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	for _, c := range []struct {
		cron string
		day  time.Time
		want string
	}{
		{"30 1 * * *", time.Date(2026, 11, 1, 0, 0, 0, 0, loc), "01:30-0400"},
		{"30 2 * * *", time.Date(2026, 3, 8, 0, 0, 0, 0, loc), "03:00-0400"},
		{"30 2 * * *", time.Date(2026, 3, 9, 0, 0, 0, 0, loc), "02:30-0400"},
		{"0 3 * * *", time.Date(2026, 3, 8, 0, 0, 0, 0, loc), "03:00-0400"},
		{"30 */1 * * *", time.Date(2026, 11, 1, 0, 0, 0, 0, loc), "00:30-0400 01:30-0400 01:30-0500 02:30-0500"},
	} {
		cron, err := ParseCron(c.cron)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for m := range 300 {
			at := c.day.Add(time.Duration(m) * time.Minute)
			if at.Hour() < 4 && at.Hour()*60+at.Minute() < 200 && cron.fires(at) {
				got = append(got, at.Format("15:04-0700"))
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s on %s fired at %v, want %s", c.cron, c.day.Format("01-02"), got, c.want)
		}
	}
}

func TestMailHeaders(t *testing.T) {
	encoded := mailSubject("아침 보고\rBcc: x@example.com\r\n끝")
	plain, err := new(mime.WordDecoder).DecodeHeader(encoded)
	if err != nil || plain != "아침 보고 Bcc: x@example.com 끝" {
		t.Fatal(plain, err)
	}
	m, err := mail.ReadMessage(strings.NewReader("Subject: " + encoded + "\r\nMessage-ID: " + mailID("Bot <bot@example.com>") + "\r\n\r\nx"))
	if err != nil || m.Header.Get("Bcc") != "" || strings.IndexFunc(encoded, func(r rune) bool { return r > 126 || r == '\r' }) >= 0 {
		t.Fatal(encoded, err)
	}
	if id := m.Header.Get("Message-ID"); !strings.HasSuffix(id, "@example.com>") {
		t.Fatal(id)
	}
	if first, second := mailID("x"), mailID("x"); first == second {
		t.Fatal("two mails share the id", first)
	}
}

func TestTransientStoreErrors(t *testing.T) {
	unreachable := (&Client{BaseURL: "http://127.0.0.1:1", TokenFile: mustToken(t)}).do(context.Background(), "GET", "/", nil, nil)
	if !transient(unreachable) || !transient(&APIError{502, ""}) || !transient(context.DeadlineExceeded) {
		t.Fatal("not transient:", unreachable)
	}
	if transient(nil) || transient(&APIError{409, "revision_conflict"}) || transient(errors.New("team is gone")) || transient(context.Canceled) {
		t.Fatal("a lasting error counted as transient")
	}
}

func TestCodeStepFindsTheWindowsSystem(t *testing.T) {
	env := strings.Join(windowsCodeEnv(), "\n")
	if runtime.GOOS != "windows" {
		if env != "" {
			t.Fatal(env)
		}
		return
	}
	for _, key := range []string{"SystemRoot=", "TEMP=", "LOCALAPPDATA="} {
		if !strings.Contains(env, key) {
			t.Fatal("missing", key)
		}
	}
}

func mustToken(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("local-test-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestClientNamesAScheduledRun(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"id":"r1"}`))
	}))
	defer srv.Close()
	run, err := (&Client{BaseURL: srv.URL, TokenFile: mustToken(t)}).CreateRunOnce(context.Background(), "schedule:x:1", RunState{CrewID: "x"})
	if err != nil || run.ID != "r1" || body["request_id"] != "schedule:x:1" {
		t.Fatal(run, err, body)
	}
}
