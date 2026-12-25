package crewrun

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // a schedule names its time zone; the server image and Windows have no zone database
)

// What a schedule and a step setting must look like to ever work, for the server to check on save. An answer
// names the rule and never the value: something pasted into the wrong box may be a secret.

const cronRule = "use five fields of numbers (minute hour day month weekday) such as 0 9 * * 1-5"

// CronProblem says why a schedule can never start anything, or "".
func CronProblem(spec string) string {
	f := strings.Fields(spec)
	if len(f) != 5 {
		return cronRule
	}
	c, err := ParseCron(spec)
	if err == nil && c.comes() {
		return ""
	}
	if err == nil {
		return "names a day that never comes; " + cronRule
	}
	for i, name := range []string{"minute (0-59)", "hour (0-23)", "day (1-31)", "month (1-12)", "weekday (0-7)"} {
		one := []string{"*", "*", "*", "*", "*"}
		one[i] = f[i]
		if _, err := ParseCron(strings.Join(one, " ")); err != nil {
			return "the " + name + " cannot be read; " + cronRule
		}
	}
	return cronRule
}

// comes reports whether the schedule ever fires: "0 0 30 2 *" never does, "0 0 29 2 *" in leap years.
func (c *Cron) comes() bool {
	for y := range 9 {
		if _, ok := c.Next(time.Date(2000+y, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
			return true
		}
	}
	return false
}

// ZoneProblem says why the time zone of a schedule is none, or "". Without one the runner's clock counts.
func ZoneProblem(name string) string {
	if _, err := time.LoadLocation(name); err != nil || name == "Local" { // Local is a different clock on each computer
		return "must be a time zone name such as Asia/Seoul"
	}
	return ""
}

const aiSteps = "ai ai_once expert"

// settingRules are the settings with a closed form, by the step types that read them. The runner fails a step
// that breaks one, or (timeout) takes its default without a word.
var settingRules = []struct {
	steps, key string
	ok         func(string) bool
	rule       string
}{
	{aiSteps + " team code http n8n", "timeout", func(v string) bool { _, err := time.ParseDuration(v); return err == nil }, "must be a time such as 30s, 10m or 2h"},
	{aiSteps, "effort", oneOf("low", "medium", "high", "max"), "must be low, medium, high or max"},
	{aiSteps, "access", oneOf("read", "write", "full"), "must be read, write or full"},
	{"code", "lang", oneOf("sh", "go"), "must be sh or go"},
	{"wait", "duration", func(v string) bool { d, err := time.ParseDuration(v); return err == nil && d <= 720*time.Hour }, "must be a time such as 30m or 2h, at most 720h"},
	{"http", "url", webAddress, "must be an address that starts with http:// or https://"},
	{"n8n", "url", func(v string) bool { return webAddress(strings.TrimSpace(v)) }, "must be an address that starts with http:// or https://"},
	{"http", "method", func(v string) bool {
		_, err := http.NewRequest(strings.ToUpper(strings.TrimSpace(v)), "http://localhost", nil)
		return err == nil
	}, "must be a method such as GET or POST"},
	{"notify", "channel", oneOf("telegram", "slack", "email"), "must be telegram, slack or email"},
	{"condition", "expr", func(v string) bool { _, err := ParseExpr(v); return err == nil }, `must be a condition such as in.status == "ok"`},
	{"github", "args", func(v string) bool {
		var args []string
		return !strings.HasPrefix(strings.TrimSpace(v), "[") || json.Unmarshal([]byte(v), &args) == nil
	}, "must be a JSON list of texts, or plain words"},
}

func oneOf(values ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(values, v) }
}

func webAddress(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// SettingProblem says why a step's setting can never work, whatever comes into the step, or "". An empty
// setting is an unfinished step, and what a {{…}} brings is known only when the step runs: both pass.
func SettingProblem(stepType, key, value string) string {
	if strings.TrimSpace(value) == "" || strings.Contains(value, "{{") && !sharedSkip[key] {
		return ""
	}
	for _, r := range settingRules {
		if r.key == key && slices.Contains(strings.Fields(r.steps), stepType) && !r.ok(value) {
			return r.rule
		}
	}
	return ""
}
