package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMessageDayIsTheWritersCalendarDay(t *testing.T) {
	capFake(t)
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	time.Local = time.FixedZone("PC", -5*3600)
	zone := "Asia/Seoul"
	loadSpaceConfig = func() (map[string]any, error) { return map[string]any{"default_timezone": zone}, nil }
	morning := []any{map[string]any{"at": "2026-12-01T10:00:00Z"}, map[string]any{"at": "2026-12-22T23:30:00.123Z"}} // 08:30 the next day in Seoul
	day := func(job map[string]any, want string) {
		t.Helper()
		if got := messageDay(job, morning); got != want {
			t.Fatal(got, want)
		}
	}
	day(map[string]any{}, "2026-12-23")
	day(map[string]any{"utc_offset": json.Number("0")}, "2026-12-22") // the PC's own zone wins
	time.Local = time.FixedZone("PC", 9*3600)
	zone = "UTC"
	day(map[string]any{}, "2026-12-22")
	zone = ""
	day(map[string]any{}, "2026-12-23") // no setting to read: this computer's zone
	zone = "Asia/Seoul"
	time.Local = time.FixedZone("PC", -5*3600)
	t.Setenv("ARKISM_PC_LOCAL", "1")
	day(map[string]any{}, "2026-12-22")
	if got := messageDay(map[string]any{}, []any{map[string]any{"at": "not a time"}}); got != time.Now().Format("2006-01-02") {
		t.Fatal(got)
	}
}

// A prompt the PC kept while the server was away is dated when it was typed, in the PC's zone.
func TestPromptDeliveredLateKeepsTheDayItWasTyped(t *testing.T) {
	dir := capFake(t)
	winFixture(t)
	local, now := time.Local, timeNow
	t.Cleanup(func() { time.Local, timeNow = local, now })
	time.Local = time.FixedZone("PC", 9*3600)
	typed := time.Now().UTC().Truncate(24 * time.Hour).Add(-24*time.Hour - 30*time.Minute) // 08:30 the next day on the PC
	timeNow = func() float64 { return float64(typed.Unix()) }
	path, err := winQueuePrompt("codex", []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"내일 배포해"}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	event, _ := loadObjBytes(raw)
	timeNow = now
	time.Local = time.UTC // the server
	t.Setenv("ARKISM_CLIENT", "pc")
	if _, err := promptCapture(event); err != nil {
		t.Fatal(err)
	}
	job := spoolJobs(t, filepath.Join(dir, "spool"))[0]
	if got, want := messageDay(job, job["users"].([]any)), typed.In(time.FixedZone("PC", 9*3600)).Format("2006-01-02"); got != want {
		t.Fatal(got, want, job)
	}
}
