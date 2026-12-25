package crewrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCronProblemNamesTheField(t *testing.T) {
	for spec, want := range map[string]string{
		"0 9 * * 1-5": "", "*/5 * * * *": "", "0 0 29 2 *": "", "0 0 31 1,3 *": "", "0 0 30 2 1": "",
		"a b c d e": "minute", "0 9 * * MON": "weekday", "99 99 * * *": "minute", "0 24 * * *": "hour",
		"0 0 32 * *": "the day", "0 0 1 13 *": "month", "0 0 30 2 *": "never comes", "0 0 31 4,6 *": "never comes",
		"every morning": "five fields", "": "five fields",
	} {
		got := CronProblem(spec)
		if (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", spec, got, want)
		}
		if spec == "0 9 * * MON" && strings.Contains(got, "MON") {
			t.Errorf("the answer repeats what was typed: %q", got)
		}
	}
}

// The server refuses on save what the runner could never run, and nothing else: each setting goes through both.
func TestSettingProblemAgreesWithTheRunner(t *testing.T) {
	e := testEngine(t, newFakeStore())
	// Nothing answers here: a good setting still fails, but not as a bad one.
	e.GH = filepath.Join(t.TempDir(), "no-gh")
	if err := os.WriteFile(e.NotifyFile, []byte(`{"slack":{"default":{"webhook_url":"http://127.0.0.1:1"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	x := &runExec{e: e}
	for _, c := range []struct {
		step, key, value string
		bad              bool
		more             map[string]string
	}{
		{"code", "lang", "sh", false, map[string]string{"code": "echo 1"}},
		{"code", "lang", "python", true, map[string]string{"code": "print(1)"}},
		{"wait", "duration", "30m", false, nil},
		{"wait", "duration", "3일", true, nil},
		{"wait", "duration", "721h", true, nil},
		{"http", "url", "http://127.0.0.1:1/x", false, nil},
		{"http", "url", "ftp://127.0.0.1/x", true, nil},
		{"http", "url", "example.com/x", true, nil},
		{"http", "method", "보내기", true, map[string]string{"url": "http://127.0.0.1:1"}},
		{"http", "method", "delete", false, map[string]string{"url": "http://127.0.0.1:1"}},
		{"n8n", "url", " http://127.0.0.1:1/hook ", false, nil},
		{"n8n", "url", "n8n.example.com", true, nil},
		{"condition", "expr", "in.failed == 0", false, nil},
		{"condition", "expr", "{{in.failed}} == 0", true, nil},
		{"github", "args", `["pr","list"]`, false, nil},
		{"github", "args", `["pr",`, true, nil},
		{"notify", "channel", "slack", false, nil},
		{"notify", "channel", "discord", true, nil},
	} {
		rule := SettingProblem(c.step, c.key, c.value)
		if (rule != "") != c.bad {
			t.Errorf("%s.%s %q: %q", c.step, c.key, c.value, rule)
		}
		if strings.Contains(rule, c.value) && c.value != "sh" {
			t.Errorf("%s.%s: the answer repeats what was typed: %q", c.step, c.key, rule)
		}
		cfg := map[string]string{c.key: c.value}
		for k, v := range c.more {
			cfg[k] = v
		}
		_, err := e.executeNode(context.Background(), x, Node{ID: "n", Type: c.step, Config: cfg}, map[string]any{"failed": 1.0})
		refused := err != nil && (strings.HasPrefix(err.Error(), "bad_config") || strings.HasPrefix(err.Error(), "bad_expr"))
		if refused != c.bad {
			t.Errorf("%s.%s %q: the runner says %v", c.step, c.key, c.value, err)
		}
	}
	for _, c := range [][3]string{
		{"wait", "duration", ""}, {"wait", "duration", "{{in.pause}}"}, {"http", "url", "{{in.url}}"}, {"http", "url", "{{trigger.base}}/x"},
		{"ai", "timeout", "20m"}, {"merge", "timeout", "whenever"}, {"code", "effort", "x"}, {"ai", "goal", "ftp://x"},
	} {
		if rule := SettingProblem(c[0], c[1], c[2]); rule != "" {
			t.Errorf("%v refused: %s", c, rule)
		}
	}
	for _, c := range [][3]string{{"ai", "timeout", "20분"}, {"expert", "effort", "extreme"}, {"ai_once", "access", "readonly"}, {"team", "timeout", "{{in.t}}"}} {
		if SettingProblem(c[0], c[1], c[2]) == "" {
			t.Errorf("%v passed", c)
		}
	}
}
