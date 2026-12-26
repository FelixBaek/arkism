package memory

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// settingLog collects the log of a test that forgets which settings were named before it.
func settingLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs, before := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	warnedSettings.Clear()
	t.Cleanup(func() { slog.SetDefault(before); warnedSettings.Clear() })
	return logs
}

func TestSettingOutsideItsRangeIsNamedOnce(t *testing.T) {
	logs := settingLog(t)
	for value, want := range map[string]time.Duration{"": 30 * time.Minute, "1m": time.Minute, " 24h ": 24 * time.Hour} {
		t.Setenv("MEMORY_DREAM_IDLE", value)
		if got := dreamConfig().idle; got != want || logs.Len() != 0 {
			t.Fatal(value, got, logs)
		}
	}
	for _, value := range []string{"59s", "25h", "5"} {
		t.Setenv("MEMORY_DREAM_IDLE", value)
		if got := dreamConfig().idle; got != 30*time.Minute || strings.Count(logs.String(), "MEMORY_DREAM_IDLE must be from 1m0s to 24h0m0s") != 1 {
			t.Fatal(value, got, logs)
		}
	}
	t.Setenv("MEMORY_DREAM_MIN_CONFIDENCE", "NaN")
	if got := dreamConfig().minConfidence; got != 0.7 || !strings.Contains(logs.String(), "MEMORY_DREAM_MIN_CONFIDENCE must be from 0.5 to 1") {
		t.Fatal(got, logs)
	}
}

// Memories and skills change on their own only when nobody asked for the opposite.
func TestAWordThatIsNotAutoLeavesTheChangeToAPerson(t *testing.T) {
	logs := settingLog(t)
	for value, auto := range map[string]bool{"": true, "auto": true, "ON": true, "1": true, "true": true, "manual": false, " Manual ": false} {
		t.Setenv("MEMORY_DREAM", value)
		if dreamConfig().auto != auto || logs.Len() != 0 {
			t.Fatalf("%q: %v", value, logs)
		}
	}
	for _, value := range []string{"off", "0", "false", "manaul"} {
		t.Setenv("MEMORY_DREAM", value)
		if dreamConfig().auto {
			t.Fatalf("%q left memories to change on their own", value)
		}
	}
	if strings.Count(logs.String(), "MEMORY_DREAM must be auto or manual; it counts as manual") != 1 {
		t.Fatal(logs)
	}
}

func TestLaneWeightsThatAreLeftOutAreNamed(t *testing.T) {
	logs := settingLog(t)
	t.Setenv("ARKISM_RECALL_LANE_WEIGHTS", "graph=2, ")
	if got := serverLaneWeights(); got["graph"] != 2 || logs.Len() != 0 {
		t.Fatal(got, logs)
	}
	t.Setenv("ARKISM_RECALL_LANE_WEIGHTS", "graph=2,temporal=90")
	if got := serverLaneWeights(); len(got) != 1 || !strings.Contains(logs.String(), "ARKISM_RECALL_LANE_WEIGHTS must be") || strings.Contains(logs.String(), "90") {
		t.Fatal(got, logs)
	}
}

func TestUnknownMCPToolIsNamed(t *testing.T) {
	logs := settingLog(t)
	if _, err := ParseMCPTools("recall,ext_house_lookup"); err != nil || logs.Len() != 0 {
		t.Fatal(err, logs)
	}
	if got, err := ParseMCPTools("recal"); err != nil || len(got) != 1 || !strings.Contains(logs.String(), "recal") {
		t.Fatal(got, err, logs)
	}
}

func TestSampleRatioZeroStartsNoTrace(t *testing.T) {
	stop, err := StartTracing("http://127.0.0.1:1/v1/traces", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, sp := startSpan(testCtx, "x"); sp.sc.Sampled {
		t.Fatal("a ratio of 0 kept a trace")
	}
}
