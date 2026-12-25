package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

// A server starts with settings it cannot use and names each in its log, without the value.
func TestDaemonNamesSettingsThatHaveNoEffect(t *testing.T) {
	addr, dials := fakeDatabase(t)
	const wrong = "n0t-a-word"
	d := newDaemon(map[string]string{
		"MEMORY_DATABASE_URL": "postgres://arkism@" + addr.String() + "/arkism_none?sslmode=disable&connect_timeout=2",
		"MEMORY_DREAM":        wrong, "MEMORY_ACTIVATION": wrong, "ARKISM_WIKI": wrong, "ARKISM_SKILL_JUDGE": wrong,
		"MEMORY_DREAM_IDLE": wrong, "MEMORY_AUTO_DERIVE_THRESHOLD": "0", "MEMORY_SKILL_CANARY_EVAL_EVERY": wrong, "ARKISM_RECALL_LANE_WEIGHTS": "graph=" + wrong,
		"MEMORY_DREEM": wrong, "MEMORY_WIKI": wrong, "ARKISM_NOTHING_LIKE_IT": wrong,
		"MEMORY_AUTO_DERIVE": "OFF", "ARKISM_PROMETHEUS": "false", "ARKISM_RANK_SIGNAL": "1", "MEMORY_RECONCILE": "sync", "MEMORY_DREAM_EVERY": "2h", "MEMORY_KEX": "",
		"ARKISM_DOMAIN": wrong, "MEMORY_PRESSURE_WATCH": wrong,
	})
	_ = d.cmd.Run()
	log := d.stderr.String()
	if dials.Load() == 0 {
		t.Fatal("a wrong setting stopped the server before it opened its database:", log)
	}
	for _, want := range []string{
		`"MEMORY_DREAM must be auto or manual; it counts as manual"`,
		`"MEMORY_ACTIVATION must be dream or instant; it counts as dream"`,
		`"ARKISM_WIKI must be off or on; it counts as off"`,
		`"ARKISM_SKILL_JUDGE must be clef, jev or fixed; it counts as clef"`,
		`"MEMORY_DREAM_IDLE must be from 1m0s to 24h0m0s; the default is used"`,
		`"MEMORY_AUTO_DERIVE_THRESHOLD must be from 1 to 1000; the default is used"`,
		`"MEMORY_SKILL_CANARY_EVAL_EVERY must be from 1m0s to 720h0m0s; the default is used"`,
		`"ARKISM_RECALL_LANE_WEIGHTS must be `,
		`"MEMORY_DREEM is not a setting and has no effect; did you mean MEMORY_DREAM?"`,
		`"MEMORY_WIKI is not a setting and has no effect; did you mean ARKISM_WIKI?"`,
		`"ARKISM_NOTHING_LIKE_IT is not a setting and has no effect"`,
	} {
		if strings.Count(log, want) != 1 {
			t.Error("the log does not say once:", want)
		}
	}
	if n := strings.Count(log, `"level":"WARN"`); n != 11 || strings.Contains(log, wrong) {
		t.Errorf("%d warnings for 11 wrong settings, or a value in the log: %s", n, log)
	}
}

func TestSettingsThatNeedAServerModelAreNamed(t *testing.T) {
	warnings := func(svc *memory.Service) string {
		var logs bytes.Buffer
		before := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(before)
		if err := configureDaemonProviders(svc, daemonOptions{}); err != nil {
			t.Fatal(err)
		}
		return logs.String()
	}
	t.Setenv("ARKISM_WIKI", "on")
	t.Setenv("MEMORY_EXTRACT_BATCH", "0")
	t.Setenv("MEMORY_DREAM_MODEL", "small")
	if got := warnings(&memory.Service{}); !strings.Contains(got, "ARKISM_WIKI has no effect without a server model") || !strings.Contains(got, "MEMORY_DREAM_MODEL has no effect") || strings.Count(got, "WARN") != 2 {
		t.Fatal("settings without a server model:", got)
	}
	t.Setenv("SKILL_LLM_ENDPOINT_URL", "https://model.example/v1/chat/completions")
	t.Setenv("SKILL_LLM_MODEL", "large")
	t.Setenv("SKILL_LLM_API_KEY", "key")
	svc := &memory.Service{}
	if got := warnings(svc); svc.Wiki == nil || got != "" {
		t.Fatal("settings with a server model:", got)
	}
}

func TestSwitchTakesTheUsualWords(t *testing.T) {
	const name = "MEMORY_PRIVACY_NO_AGENT_RUNTIME"
	for value, want := range map[string]bool{"off": false, "False": false, " 0 ": false, "no": false, "on": true, "TRUE": true, "1": true} {
		t.Setenv(name, value)
		if envSwitch(name, true) != want || envSwitch(name, false) != want {
			t.Error(value, "is not", want)
		}
	}
	for _, value := range []string{"", "flase"} {
		t.Setenv(name, value)
		if !envSwitch(name, true) || envSwitch(name, false) {
			t.Errorf("%q changed the setting", value)
		}
	}
}

// What the server reads and what warnSettings knows must stay the same: a setting left out would be called unknown.
func TestSettingListsMatchTheSources(t *testing.T) {
	compared := regexp.MustCompile(`os\.Getenv\("([A-Z0-9_]+)"\) [!=]= ("?)([a-zA-Z0-9]+)`)
	quoted := regexp.MustCompile(`"((?:MEMORY|ARKISM)_[A-Z0-9_]*[A-Z0-9])"`)
	deployed := regexp.MustCompile(`\b(?:MEMORY|ARKISM)_[A-Z0-9_]*[A-Z0-9]\b`)
	elsewhere := []string{"MEMORY_EMBEDDER", "MEMORY_LOCAL_STANDALONE"} // refused at the start when they are wrong
	prefixes := []string{"ARKISM_RERANK", "ARKISM_RERANK_FALLBACK"}     // of _URL, _MODEL and so on
	known := strings.Fields(knownSettings)
	if !slices.IsSorted(known) {
		t.Error("settings.txt is not sorted")
	}
	need := func(file, name string) {
		if !slices.Contains(known, name) && !slices.Contains(prefixes, name) {
			t.Errorf("%s uses %s: add it to cmd/memoryd/settings.txt", file, name)
		}
	}
	for _, pattern := range []string{"*.go", "../memory-principal/*.go", "../../internal/memory/*.go", "../../deploy/docker/*"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatal(pattern, err)
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil || strings.HasSuffix(file, "_test.go") {
				continue
			}
			if filepath.Ext(file) != ".go" {
				for _, name := range deployed.FindAllString(string(raw), -1) {
					need(file, name)
				}
				continue
			}
			for _, m := range quoted.FindAllStringSubmatch(string(raw), -1) {
				need(file, m[1])
			}
			for _, m := range compared.FindAllStringSubmatch(string(raw), -1) {
				if words := settingWords[m[1]]; !slices.Contains(elsewhere, m[1]) && (words == nil || m[2] != "" && !slices.Contains(words, m[3])) {
					t.Errorf("%s compares %s with %s: add it to settingWords", file, m[1], m[3])
				}
			}
		}
	}
}
