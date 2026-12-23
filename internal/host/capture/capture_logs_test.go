package capture

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestLogsCaptureQueuesAnsweredGeminiMessagesOnce(t *testing.T) {
	dir := t.TempDir()
	oldState, oldOrigin := capState, capOrigin
	t.Cleanup(func() { capState, capOrigin = oldState, oldOrigin })
	capState, capOrigin = filepath.Join(dir, "state"), "gemini"
	t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "capture.json"))
	now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	chats := filepath.Join(dir, "tmp", "proj", "chats")
	os.MkdirAll(chats, 0o755)
	work := filepath.Join(dir, "work")
	os.MkdirAll(work, 0o755)
	file := filepath.Join(chats, "session-a.jsonl")
	write := func(lines ...string) {
		os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		os.Chtimes(file, now, now)
	}
	meta := `{"sessionId":"g1","projectHash":"h","directories":["` + strings.ReplaceAll(work, `\`, `\\`) + `"]}`
	write(meta,
		`{"id":"u0","type":"user","timestamp":"2026-10-13T06:00:00Z","content":[{"text":"old talk"}]}`,
		`{"id":"a0","type":"gemini","timestamp":"2026-10-13T06:00:05Z","content":"ok"}`,
		`{"id":"u1","type":"user","timestamp":"2026-10-13T11:59:00Z","content":[{"text":"앞으로 커밋 메시지는 한국어로 써줘"}]}`,
		`{"id":"a1","type":"gemini","timestamp":"2026-10-13T11:59:05Z","content":"알겠어요"}`,
		`{"id":"u2","type":"user","timestamp":"2026-10-13T11:59:30Z","content":"still typing"}`)
	spool := func() []string { s, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json")); return s }
	if n, err := logsCapture(filepath.Join(dir, "tmp"), now); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	jobs := spool()
	raw, _ := os.ReadFile(jobs[0])
	if len(jobs) != 1 || !strings.Contains(string(raw), "커밋 메시지") || strings.Contains(string(raw), "old talk") || !strings.Contains(string(raw), `"origin": "gemini"`) {
		t.Fatal(jobs, string(raw))
	}
	if n, _ := logsCapture(filepath.Join(dir, "tmp"), now); n != 0 {
		t.Fatal("queued twice", n)
	}
	write(meta, `{"id":"u2","type":"user","timestamp":"2026-10-13T11:59:30Z","content":"still typing"}`,
		`{"id":"a2","type":"gemini","timestamp":"2026-10-13T11:59:40Z","content":"done"}`)
	if n, _ := logsCapture(filepath.Join(dir, "tmp"), now); n != 1 {
		t.Fatal("answered later", n)
	}
	os.WriteFile(filepath.Join(work, captureIgnoreFile), nil, 0o644)
	write(meta, `{"id":"u3","type":"user","timestamp":"2026-10-13T11:59:50Z","content":"secret"}`, `{"id":"a3","type":"gemini","timestamp":"2026-10-13T11:59:55Z","content":"x"}`)
	if n, _ := logsCapture(filepath.Join(dir, "tmp"), now); n != 0 {
		t.Fatal("excluded folder captured", n)
	}
}

func TestLogsCaptureLeavesOutWhatWasTypedWhilePaused(t *testing.T) {
	for _, stay := range []struct {
		name string
		out  func(t *testing.T, dir, work string, at time.Time, on bool) // Arkism stays out (on), or comes back
	}{
		{"paused", func(t *testing.T, dir, _ string, at time.Time, on bool) {
			writeAt(t, filepath.Join(dir, "capture.json"), map[bool]string{true: `{"paused":true}`, false: `{"paused":false}`}[on], at)
		}},
		{"excluded", func(t *testing.T, dir, work string, at time.Time, on bool) {
			writeAt(t, filepath.Join(dir, "capture.json"), map[bool]string{true: `{"exclude":["` + filepath.ToSlash(work) + `"]}`, false: `{}`}[on], at)
		}},
		{"agent off", func(t *testing.T, dir, _ string, at time.Time, on bool) {
			writeAt(t, filepath.Join(dir, "agents.json"), map[bool]string{true: `{"removed":["gemini"]}`, false: `{}`}[on], at)
		}},
	} {
		t.Run(stay.name, func(t *testing.T) {
			capFake(t)
			dir := t.TempDir()
			agents := host.AgentsState
			t.Cleanup(func() { host.AgentsState = agents })
			host.AgentsState, capAgentOff, capOrigin = dir, host.AgentOff, "gemini"
			t.Setenv("ARKISM_CAPTURE_SETTINGS", filepath.Join(dir, "capture.json"))
			start := time.Now().Add(-time.Hour).Truncate(time.Second)
			minute := func(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }
			work, file := filepath.Join(dir, "work"), filepath.Join(dir, "tmp", "p", "chats", "session-a.jsonl")
			os.MkdirAll(work, 0o755)
			os.MkdirAll(filepath.Dir(file), 0o755)
			log := `{"sessionId":"g1","directories":["` + filepath.ToSlash(work) + `"]}` + "\n"
			say := func(n int, text string, answered bool) {
				at := minute(n).Format(time.RFC3339Nano)
				log += `{"id":"` + text + `","type":"user","timestamp":"` + at + `","content":"` + text + `"}` + "\n"
				if answered {
					log += `{"id":"a-` + text + `","type":"gemini","timestamp":"` + at + `","content":"ok"}` + "\n"
				}
				os.WriteFile(file, []byte(log), 0o644)
			}
			run := func(n int, want ...string) {
				t.Helper()
				if _, err := logsCapture(filepath.Join(dir, "tmp"), minute(n)); err != nil {
					t.Fatal(err)
				}
				got := []string{}
				jobs, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
				for _, job := range jobs {
					raw, _ := os.ReadFile(job)
					m, _ := loadObjBytes(raw)
					for _, u := range m["users"].([]any) {
						got = append(got, str(u.(map[string]any)["text"]))
					}
					os.Remove(job)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("minute %d: queued %q, want %q", n, got, want)
				}
			}
			say(1, "처음", true)
			run(2, "처음")
			say(3, "멈추기 직전", true)
			stay.out(t, dir, work, minute(4), true)
			say(5, "멈춘 직후", true)
			run(6, "멈추기 직전")
			say(7, "멈춘 동안", true)
			run(8)
			say(9, "다시 켜기 직전", true)
			stay.out(t, dir, work, minute(10), false)
			say(11, "다시 켠 뒤", true)
			run(12, "다시 켠 뒤")
			run(13)
			// Typed during the pause, answered after it.
			stay.out(t, dir, work, minute(14), true)
			say(15, "멈춘 동안 묻고", false)
			run(16)
			stay.out(t, dir, work, minute(17), false)
			say(18, "나중에 답함", true)
			run(19, "나중에 답함")
		})
	}
}

func writeAt(t *testing.T, path, text string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// The Stop hook of a server-side agent reads the transcript from where it last stopped: what was typed
// while Arkism stayed out must not be waiting there when it is back.
func TestStopHookLeavesOutWhatWasTypedWhilePaused(t *testing.T) {
	dir := capFake(t)
	t.Setenv("ARKISM_CAPTURE_CHILD", "")
	t.Setenv("ARKISM_SESSION_PROCESSOR", "1")
	agents, projects := host.AgentsState, capProjects
	t.Cleanup(func() { host.AgentsState, capProjects = agents, projects })
	host.AgentsState, capAgentOff, capOrigin, capOnPrompt, capProjects = dir, host.AgentOff, "claude_code", false, filepath.Join(dir, "projects")
	settings, work := filepath.Join(dir, "capture.json"), filepath.Join(dir, "work")
	transcript := filepath.Join(capProjects, "p", relaySID+".jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	os.MkdirAll(work, 0o755)
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	next := func() time.Time {
		at = at.Add(time.Minute)
		timeNow = func() float64 { return float64(at.Unix()) }
		return at
	}
	hook := func(name string) {
		t.Helper()
		var out strings.Builder
		event := dumps(host.Obj{{Key: "hook_event_name", Value: name}, {Key: "session_id", Value: relaySID}, {Key: "transcript_path", Value: transcript}, {Key: "cwd", Value: work}, {Key: "prompt", Value: "x"}})
		if code := hookMain(strings.NewReader(event), &out); code != 0 {
			t.Fatal(code)
		}
	}
	say := func(text string) {
		f, _ := os.OpenFile(transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		defer f.Close()
		for _, m := range []host.Obj{{{Key: "role", Value: "user"}, {Key: "content", Value: text}},
			{{Key: "role", Value: "assistant"}, {Key: "content", Value: []any{host.Obj{{Key: "type", Value: "text"}, {Key: "text", Value: "답: " + text}}}}}} {
			role, _ := m.Get("role")
			f.WriteString(dumps(host.Obj{{Key: "type", Value: role}, {Key: "sessionId", Value: relaySID}, {Key: "userType", Value: "external"}, {Key: "promptSource", Value: "typed"},
				{Key: "timestamp", Value: next().UTC().Format(time.RFC3339Nano)}, {Key: "message", Value: m}}) + "\n")
		}
	}
	queued := func(want string) {
		t.Helper()
		jobs := spoolJobs(t, spoolDir())
		text := dumps(jobs)
		for _, job := range jobs {
			if start, has := job["source_start"]; has {
				raw, _ := os.ReadFile(transcript)
				from, _ := host.Int(start)
				to, _ := host.Int(job["source_end"])
				text += string(raw[from:to]) // the window the session processor reads
			}
		}
		if strings.Contains(text, "비밀") || !strings.Contains(text, want) || want == "" && len(jobs) > 0 {
			t.Fatalf("queued %s, want %q", text, want)
		}
		os.RemoveAll(spoolDir())
	}
	turn := func(text string) { hook("UserPromptSubmit"); say(text); hook("Stop") }
	for name, stay := range map[string]struct{ file, out, back string }{
		"paused": {settings, `{"paused":true}`, `{"paused":false}`}, "excluded": {settings, `{"exclude":["` + filepath.ToSlash(work) + `"]}`, `{}`},
		"agent off": {filepath.Join(dir, "agents.json"), `{"removed":["claude_code"]}`, `{}`}} {
		turn(name + " 전")
		queued(name + " 전")
		writeAt(t, stay.file, stay.out, next())
		turn("비밀 하나")
		queued("")
		writeAt(t, stay.file, stay.back, next())
		turn(name + " 뒤")
		queued(name + " 뒤")
		// Back while the turn typed in the pause still runs.
		writeAt(t, stay.file, stay.out, next())
		hook("UserPromptSubmit")
		say("비밀 둘")
		writeAt(t, stay.file, stay.back, next())
		hook("Stop")
		queued("")
	}
	// A folder's opt-out file leaves no change time: the open turn stays out whole.
	ignore := filepath.Join(work, captureIgnoreFile)
	writeAt(t, ignore, "", next())
	hook("UserPromptSubmit")
	say("비밀 넷")
	os.Remove(ignore)
	hook("Stop")
	queued("")
	turn("다시")
	queued("다시")
}
