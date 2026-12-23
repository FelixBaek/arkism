package capture

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// drainHours runs n drains an hour apart, past every pause between tries.
func drainHours(t *testing.T, n int) {
	t.Helper()
	for range n {
		now := timeNow() + 3600
		timeNow = func() float64 { return now }
		if err := drain(false); err != nil {
			t.Fatal(err)
		}
	}
}

// failingJob spools one job whose every try fails with err, until the returned func is called.
func failingJob(t *testing.T, err error) (path string, recover func()) {
	t.Helper()
	capFake(t)
	t.Setenv("ARKISM_SESSION_PROCESSOR", "")
	keep := processJob
	t.Cleanup(func() { processJob = keep })
	processJob = func(map[string]any, func() error) error { return err }
	path = put(t, filepath.Join(spoolDir(), "job.json"), dumps(map[string]any{"queued_at": archiveISO(timeNow()), "session_id": "s", "users": []any{}}))
	return path, func() { processJob = func(map[string]any, func() error) error { return nil } }
}

// The server, the model or its login being away is no failure of the conversation: the job is sent when it is back.
func TestDrainWaitsOutAnOutage(t *testing.T) {
	for want, err := range map[string]error{
		"URLError": &url.Error{Op: "Post", URL: "http://127.0.0.1", Err: errors.New("connection refused")}, "TimeoutError": errTimeout, "TimeoutExpired": errTimeoutExpired,
		"401": &host.HTTPError{Code: 401}, "429": &host.HTTPError{Code: 429}, "503": &host.HTTPError{Code: 503}, "unavailable": &APIError{Code: "unavailable"},
		"extractor_missing": runtimeErr("extractor_missing"), "extractor_no_key": runtimeErr("extractor_no_key"), "extractor_exit_1": runtimeErr("extractor_exit_1"),
		"review_api_unreachable": errReviewAPI("unreachable"), "review_api_not_configured": errReviewAPI("not_configured"), "review_api_http_401": errReviewAPI("http_401"),
		"review_api_http_429": errReviewAPI("http_429"), "review_api_http_503": errReviewAPI("http_503"), "capture_retryable": runtimeErr("capture_retryable"),
		"archive_evidence_unavailable": outageErr{runtimeErr("archive_evidence_unavailable")},
	} {
		t.Run(want, func(t *testing.T) {
			path, restore := failingJob(t, err)
			drainHours(t, 3*capMaxAttempts)
			job, readErr := readJob(path)
			if readErr != nil || job["attempts"] != nil || job["last_error"] != want {
				t.Fatal("an outage spent the job's attempts", readErr, job)
			}
			restore()
			drainHours(t, 1)
			if exists(path) || len(spoolJobs(t, failedDir())) != 0 {
				t.Fatal("the job was not sent after the outage")
			}
		})
	}
}

func TestOutageWaitGrowsToAnHour(t *testing.T) {
	path, _ := failingJob(t, errTimeout)
	for i, want := range []float64{60, 120, 240, 480, 960, 1920, 3600, 3600} {
		if err := drain(false); err != nil {
			t.Fatal(err)
		}
		job, _ := readJob(path)
		until, _ := num(job["archive_retry_after"])
		if got := until - timeNow(); got > want || got < want-5 {
			t.Fatal(i, got, want)
		}
		timeNow = func() float64 { return until + 1 }
	}
}

// A failure of the job itself still parks it, but not within the seconds a few turns take.
func TestFailedAttemptsAreSpacedOut(t *testing.T) {
	path, _ := failingJob(t, errReviewAPI("no_json"))
	for range 2 * capMaxAttempts {
		if err := drain(false); err != nil {
			t.Fatal(err)
		}
	}
	if job, err := readJob(path); err != nil || !eq(job["attempts"], 1) {
		t.Fatal("drains in a row spent more than one attempt", err, job)
	}
	drainHours(t, capMaxAttempts-1)
	if jobs := spoolJobs(t, failedDir()); exists(path) || len(jobs) != 1 || !eq(jobs[0]["attempts"], capMaxAttempts) {
		t.Fatal(jobs)
	}
}

func TestClaudeErrorResultIsAnOutage(t *testing.T) {
	bin := host.ClaudeBin
	t.Cleanup(func() { host.ClaudeBin = bin })
	capFake(t)
	for body, outage := range map[string]bool{
		`printf '{"type":"result","subtype":"success","is_error":true,"result":"usage limit reached"}'`:         true,
		`printf '{"type":"result","subtype":"error_max_structured_output_retries","is_error":true}'; exit 1`:    false,
		`printf '{"type":"result","subtype":"success","is_error":false,"result":"text instead of the object"}'`: false,
		`printf '{"type":"result","subtype":"success","is_error":true,"result":"Please run /login"}'; exit 1`:   true,
	} {
		host.ClaudeBin = filepath.Join(fakeCLI(t, "claude", "cat >/dev/null; "+body+"\n"), "claude")
		if _, err := claudeJSON(context.Background(), "s", "u", "haiku", `{}`); err == nil || captureOutage(err) != outage {
			t.Fatal(body, err)
		}
	}
}

// Turns no memory cue marks are read or left out by the space's settings, so they wait while the settings
// cannot be read, and are read at the default density when the server names none.
func TestDrainWaitsForTheSpaceSettings(t *testing.T) {
	capFake(t)
	t.Setenv("ARKISM_SESSION_PROCESSOR", "")
	loadSpaceConfig = func() (map[string]any, error) { return nil, &host.HTTPError{Code: 503} }
	path := put(t, filepath.Join(spoolDir(), "job.json"), dumps(map[string]any{"queued_at": archiveISO(timeNow()), "session_id": "s", "event_id": "claude-code:s:turn_completed:1",
		"type": "turn_completed", "users": []any{map[string]any{"at": "2026-07-21T00:00:00Z", "text": "나는 부산에 살아"}}}))
	read := 0
	search = func(string, string, int, float64) ([]any, bool, error) { return nil, false, nil }
	llm = func(string, string, string, time.Duration, string, string) (any, error) { read++; return []any{}, nil }
	drainHours(t, 1)
	if job, err := readJob(path); err != nil || read != 0 || job["attempts"] != nil {
		t.Fatal("the turn was dropped or read without the settings", err, read, job)
	}
	loadSpaceConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	drainHours(t, 1)
	if exists(path) || read != 1 {
		t.Fatal("the waiting turn was not read", read)
	}
}

// With automatic extraction off only a turn that asks to be remembered reaches the model, and what was said is
// not read once extraction is back on.
func TestExtractionOffSendsNoConversationToTheModel(t *testing.T) {
	for _, processor := range []string{"", "1"} {
		t.Run("processor="+processor, func(t *testing.T) {
			capFake(t)
			t.Setenv("ARKISM_SESSION_PROCESSOR", processor)
			loadSpaceConfig = func() (map[string]any, error) {
				return map[string]any{"extraction_enabled": false, "capture_density": densityConversation, "capture_mode": assistantResultsMode}, nil
			}
			job := func(name string, texts ...string) string {
				users := []any{}
				for _, text := range texts {
					users = append(users, map[string]any{"at": "2026-07-21T00:00:00Z", "text": text})
				}
				return put(t, filepath.Join(spoolDir(), name+".json"), dumps(map[string]any{"queued_at": archiveISO(timeNow()), "session_id": name, "event_id": "claude-code:" + name + ":turn_completed:1",
					"type": "turn_completed", "assistant": "비밀 답", "users": users}))
			}
			automatic, asked := job("a", "앞으로 비밀 계획은 항상 영어로 써"), job("b", "비밀 이야기는 아니야", "회의는 월요일이라고 기억해 줘")
			search = func(string, string, int, float64) ([]any, bool, error) { return nil, false, nil }
			var prompts, posts []string
			llm = func(_, user, _ string, _ time.Duration, _, _ string) (any, error) {
				prompts = append(prompts, user)
				return []any{map[string]any{"subject": "회의", "text": "회의는 월요일이다.", "kind": "decision", "quote": "회의는 월요일"}}, nil
			}
			capPost = func(path string, body any, _ time.Duration) (map[string]any, error) {
				posts = append(posts, path+" "+str(field(field(body, "event"), "type")))
				return map[string]any{"items": []any{map[string]any{"status": "candidate"}}}, nil
			}
			if err := drain(false); err != nil {
				t.Fatal(err)
			}
			if exists(automatic) || exists(asked) || len(spoolJobs(t, failedDir())) != 0 {
				t.Fatal("a job was kept for later")
			}
			if len(prompts) != 1 || !strings.Contains(prompts[0], "월요일") || strings.Contains(prompts[0], "비밀") {
				t.Fatal(prompts)
			}
			if len(posts) != 1 || posts[0] != "/v1/capture explicit_remember" {
				t.Fatal(posts)
			}
		})
	}
}

func TestReadSpaceConfigTellsAnOutageFromNoSettings(t *testing.T) {
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"config": {"capture_density": "dense"}}`))
	}))
	defer srv.Close()
	base, token := host.BaseURL, host.TokenFile
	t.Cleanup(func() { host.BaseURL, host.TokenFile = base, token })
	host.BaseURL, host.TokenFile = srv.URL, put(t, filepath.Join(t.TempDir(), "token"), "t")
	if config, err := readSpaceConfig(); err != nil || config["capture_density"] != "dense" {
		t.Fatal(config, err)
	}
	status = 404 // an older server
	if config, err := readSpaceConfig(); err != nil || len(config) != 0 {
		t.Fatal(config, err)
	}
	for _, status = range []int{401, 429, 503} {
		if _, err := readSpaceConfig(); err == nil {
			t.Fatal(status)
		}
	}
	srv.Close()
	if _, err := readSpaceConfig(); err == nil {
		t.Fatal("an unreachable server read as no settings")
	}
}
