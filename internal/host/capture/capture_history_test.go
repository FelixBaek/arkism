package capture

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// stopDay is a Claude Code session on a simulated clock: every step happens a minute after the one before.
type stopDay struct {
	t                                  *testing.T
	at                                 time.Time
	settings, transcript, work, secret string
}

func newStopDay(t *testing.T) *stopDay {
	dir := capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	projects := capProjects
	t.Cleanup(func() { capProjects = projects })
	loadSpaceConfig = func() (map[string]any, error) { return map[string]any{"capture_mode": assistantResultsMode}, nil } // a job carries the agent's answer
	capPost = func(string, any, time.Duration) (map[string]any, error) { return nil, errTimeout }
	capGet = func(string, time.Duration) (map[string]any, error) { return nil, errTimeout }
	capAgentOff, capOrigin, capOnPrompt, capProjects = host.AgentOff, "claude_code", false, filepath.Join(dir, "projects")
	d := &stopDay{t: t, at: time.Now().Add(-3 * time.Hour).Truncate(time.Second), settings: filepath.Join(dir, "capture.json"),
		transcript: filepath.Join(capProjects, "p", relaySID+".jsonl"), work: filepath.Join(dir, "work"), secret: filepath.Join(dir, "secret")}
	for _, folder := range []string{filepath.Dir(d.transcript), d.work, d.secret} {
		os.MkdirAll(folder, 0o755)
	}
	return d
}

func (d *stopDay) next() time.Time {
	d.at = d.at.Add(time.Minute)
	at := d.at
	timeNow = func() float64 { return float64(at.Unix()) }
	return at
}

func (d *stopDay) set(settings string) { writeAt(d.t, d.settings, settings, d.next()) }

func (d *stopDay) hook(name, cwd string) {
	d.t.Helper()
	event := dumps(host.Obj{{Key: "hook_event_name", Value: name}, {Key: "session_id", Value: relaySID}, {Key: "transcript_path", Value: d.transcript}, {Key: "cwd", Value: cwd}, {Key: "prompt", Value: "x"}})
	if code := hookMain(strings.NewReader(event), &bytes.Buffer{}); code != 0 {
		d.t.Fatal(code)
	}
}

// line writes one transcript record of the person or the agent.
func (d *stopDay) line(role, cwd string, content any) {
	f, _ := os.OpenFile(d.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	defer f.Close()
	f.WriteString(dumps(host.Obj{{Key: "type", Value: role}, {Key: "sessionId", Value: relaySID}, {Key: "userType", Value: "external"}, {Key: "cwd", Value: cwd},
		{Key: "timestamp", Value: d.at.Add(time.Second).UTC().Format(time.RFC3339Nano)}, {Key: "message", Value: host.Obj{{Key: "role", Value: role}, {Key: "content", Value: content}}}}) + "\n")
}

// say writes a prompt no hook announces, such as one queued while the agent works.
func (d *stopDay) say(cwd, text string) {
	d.next()
	d.line("user", cwd, text)
}

func (d *stopDay) prompt(cwd, text string) {
	d.next()
	d.hook("UserPromptSubmit", cwd)
	d.line("user", cwd, text)
}

func (d *stopDay) stop(cwd string) {
	d.next()
	d.hook("Stop", cwd)
}

func (d *stopDay) answer(cwd, text string) {
	d.next()
	d.line("assistant", cwd, []any{host.Obj{{Key: "type", Value: "text"}, {Key: "text", Value: text}}})
}

// queued takes the spooled jobs and checks what they hold.
func (d *stopDay) queued(want ...string) []map[string]any {
	d.t.Helper()
	jobs := spoolJobs(d.t, spoolDir())
	var got []string
	for _, job := range jobs {
		for _, u := range job["users"].([]any) {
			got = append(got, str(u.(map[string]any)["text"]))
		}
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		d.t.Fatalf("queued %q, want %q", got, want)
	}
	os.RemoveAll(spoolDir())
	return jobs
}

// What was typed while capture was allowed is kept whatever changes before the turn ends.
func TestStopHookKeepsWhatWasTypedWhileAllowed(t *testing.T) {
	exclude := func(d *stopDay) string { return `{"exclude":["` + filepath.ToSlash(d.secret) + `"]}` }
	for name, run := range map[string]func(d *stopDay){
		"paused before the turn ends": func(d *stopDay) {
			d.prompt(d.work, "허용된 말")
			d.set(`{"paused":true}`)
			d.answer(d.work, "멈춘 동안의 답")
			d.stop(d.work)
			for _, job := range d.queued("허용된 말") {
				if job["assistant"] != nil {
					d.t.Fatal("kept what was answered during the pause", job)
				}
			}
			d.set(`{}`)
			d.prompt(d.work, "다시 켠 뒤")
			d.answer(d.work, "답")
			d.stop(d.work)
			d.queued("다시 켠 뒤")
		},
		"the turn ends in an excluded folder": func(d *stopDay) {
			d.set(exclude(d))
			d.prompt(d.work, "허용된 말")
			d.answer(d.work, "답")
			d.stop(d.secret)
			if job := d.queued("허용된 말")[0]; job["cwd"] != d.work {
				d.t.Fatal("the job names the excluded folder, so it would wait there", job["cwd"])
			}
		},
		"another setting changes after the pause": func(d *stopDay) {
			d.set(`{"paused":true}`)
			d.prompt(d.work, "비밀")
			d.set(`{}`)
			d.prompt(d.work, "허용된 말")
			d.set(`{"instructions":"짧게"}`)
			d.stop(d.work)
			d.queued("허용된 말")
		},
		"an interrupted prompt in an excluded folder": func(d *stopDay) {
			d.set(exclude(d))
			d.prompt(d.secret, "비밀")
			d.prompt(d.work, "허용된 말")
			d.answer(d.work, "답")
			d.stop(d.work)
			d.queued("허용된 말")
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newStopDay(t)
			d.next()
			d.hook("SessionStart", d.work)
			run(d)
		})
	}
}

// What was typed while Arkism stayed out is never kept, also when no hook ran during the pause.
func TestStopHookDropsWhatWasTypedInAPauseWithinTheTurn(t *testing.T) {
	d := newStopDay(t)
	d.prompt(d.work, "먼저 한 말")
	d.set(`{"paused":true}`)
	d.say(d.work, "비밀")
	d.set(`{"paused":false}`)
	d.say(d.work, "나중에 한 말")
	d.answer(d.work, "답")
	d.stop(d.work)
	d.queued("먼저 한 말", "나중에 한 말")

	// The agent read from an excluded folder: what it says after that stays out until the next prompt.
	t.Setenv("ARKISM_SESSION_PROCESSOR", "1")
	d.set(`{"exclude":["` + filepath.ToSlash(d.secret) + `"]}`)
	d.prompt(d.work, "그 파일 읽어 줘")
	d.line("assistant", d.work, []any{host.Obj{{Key: "type", Value: "tool_use"}, {Key: "id", Value: "t"}, {Key: "name", Value: "Read"}, {Key: "input", Value: host.Obj{{Key: "file_path", Value: filepath.Join(d.secret, "plan.md")}}}}})
	d.line("user", d.work, []any{host.Obj{{Key: "type", Value: "tool_result"}, {Key: "tool_use_id", Value: "t"}, {Key: "content", Value: "비밀 계획"}}})
	d.answer(d.work, "비밀 계획은 이래요")
	d.stop(d.work)
	if job := d.queued("그 파일 읽어 줘")[0]; strings.Contains(dumps(job), "비밀") || job["source_end"] != nil {
		t.Fatal("the answer went along", job)
	}
}

func TestCaptureHistoryNotesOnlyWhatChanged(t *testing.T) {
	d := newStopDay(t)
	spans := func() int {
		t.Helper()
		noteCaptureSettings(d.work, d.next())
		raw, err := os.ReadFile(captureHistoryPath())
		if err != nil {
			t.Fatal(err)
		}
		return len(listOf(mustLoad(t, string(raw))["spans"]))
	}
	for i, step := range []struct {
		settings string
		want     int
	}{{"", 1}, {`{"instructions":"짧게"}`, 1}, {`{"instructions":"짧게","paused":true}`, 2}, {`{"instructions":"길게","paused":true}`, 2}, {`{"instructions":"길게"}`, 3},
		{`{"paused":false,"instructions":"길게"}`, 5}} { // the last one is written again unchanged: a pause may be hidden in between
		if step.settings != "" {
			d.set(step.settings)
		}
		if got := spans(); got != step.want {
			t.Fatal(i, got, step.want)
		}
	}
	if rules := rulesFor("claude_code", d.work, d.next()); rules.outNow() || rules.out(d.work, d.at) {
		t.Fatal("still out")
	}
	// An opt-out file counts from when it was written, and until it is found gone.
	ignore := filepath.Join(d.work, captureIgnoreFile)
	before := d.next()
	writeAt(t, ignore, "", d.next())
	during := d.next()
	rulesFor("claude_code", d.work, d.next())
	os.Remove(ignore)
	rules := rulesFor("claude_code", d.secret, d.next())
	if rules.out(d.work, before) || !rules.out(d.work, during) || rules.out(d.secret, during) || rules.out(d.work, d.next()) {
		t.Fatal(rules.settings.Spans)
	}
}

// Settings found by the first run that keeps notes tell only what holds since they were written. Older text is
// not captured, and is read only when a person asks for old conversations.
func TestTextFromBeforeTheHistoryIsNotCaptured(t *testing.T) {
	d := newStopDay(t)
	d.say(d.work, "언제 멈췄는지 모를 때 한 말")
	d.set(`{"paused":false}`)
	d.say(d.work, "그 뒤에 한 말")
	d.answer(d.work, "답")
	d.stop(d.work)
	d.queued("그 뒤에 한 말")

	capOrigin = "gemini"
	chats := filepath.Join(t.TempDir(), "p", "chats")
	os.MkdirAll(chats, 0o755)
	os.Remove(captureHistoryPath())
	log := `{"sessionId":"g1","directories":["` + filepath.ToSlash(d.work) + `"]}` + "\n"
	for _, text := range []string{"멈춘 동안", "켠 뒤"} {
		log += `{"id":"` + text + `","type":"user","timestamp":"` + d.next().Format(time.RFC3339Nano) + `","content":"` + text + `"}` + "\n" + `{"id":"a-` + text + `","type":"gemini","content":"ok"}` + "\n"
		if text == "멈춘 동안" {
			d.set(`{"paused":false}`)
		}
	}
	os.WriteFile(filepath.Join(chats, "session-a.jsonl"), []byte(log), 0o644)
	put(t, filepath.Join(sessionsDir(), "logs-gemini.json"), `{"since":1,"seen":{}}`) // as the version before left it
	if _, err := logsCapture(filepath.Dir(filepath.Dir(chats)), d.next()); err != nil {
		t.Fatal(err)
	}
	d.queued("켠 뒤")
}

// One line cut short by a crash, a record too large to look into and a file read from an excluded folder cost a
// conversation those records, not its lessons.
func TestLessonsReadPastRecordsTheyCannotCheck(t *testing.T) {
	d := newStopDay(t)
	d.next()
	noteCapture()
	d.set(`{"exclude":["` + filepath.ToSlash(d.secret) + `"]}`)
	d.say(d.work, "첫째 말")
	f, _ := os.OpenFile(d.transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"assistant","message":{"content":[{"type":"te` + "\n" + `[1]` + "\n")
	f.Close()
	d.line("user", d.work, []any{host.Obj{{Key: "type", Value: "tool_result"}, {Key: "tool_use_id", Value: "t"}, {Key: "is_error", Value: true}, {Key: "content", Value: "[" + strings.Repeat("0,", archiveMetadataRecordBytes/2) + "0]"}}})
	d.answer(d.work, "큰 기록 뒤의 답")
	d.line("assistant", d.work, []any{host.Obj{{Key: "type", Value: "tool_use"}, {Key: "id", Value: "t"}, {Key: "name", Value: "Read"}, {Key: "input", Value: host.Obj{{Key: "file_path", Value: filepath.Join(d.secret, "plan.md")}}}}})
	d.answer(d.work, "비밀 계획은 이래요")
	d.say(d.work, "둘째 말")
	d.answer(d.work, "둘째 답")
	read, err := chats()
	if err != nil || len(read) != 1 {
		t.Fatal(err, read)
	}
	d.next()
	capCodexSessions, capZcodeDB = t.TempDir(), filepath.Join(t.TempDir(), "none.sqlite")
	r, err := read[0].read(0, &recordFilter{rules: rulesFor("claude_code", "", d.at), current: true})
	if want := "사용자: 첫째 말\nAI: 큰 기록 뒤의 답\n사용자: 둘째 말\nAI: 둘째 답"; err != nil || strings.Join(r.lines, "\n") != want {
		t.Fatal(err, head(strings.Join(r.lines, "\n"), 500))
	}
}
