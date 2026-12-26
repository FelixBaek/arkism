package crew

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// agyUsage is what the real program prints; a limit that has not been touched has no time.
const agyUsage = "Gemini Models\tWeekly Limit Remaining\t100%\t2027-01-01T20:10:07Z\nGemini Models\tFive Hour Limit Remaining\t42.9%\t2026-12-26T05:10:07+01:00\n" +
	"Claude and GPT models\tWeekly Limit Remaining\t0%\t\nClaude and GPT models\tFive Hour Limit Remaining\t100%\n"

func TestAgyLimitReadsOneLine(t *testing.T) {
	for line, want := range map[string]map[string]any{
		"Gemini Models\tWeekly Limit Remaining\t100%\t2027-01-01T20:10:07Z":          {"window": "week-Gemini", "model": "antigravity-gemini", "left_pct": 100, "resets_at": "2027-01-01T20:10:07Z"},
		"Gemini Models\tFive Hour Limit Remaining\t42.9%\t2026-12-26T05:10:07+01:00": {"window": "5h-Gemini", "model": "antigravity-gemini", "left_pct": 42, "resets_at": "2026-12-26T04:10:07Z"},
		"Claude and GPT models\tWeekly Limit Remaining\t0%\t":                        {"window": "week-Claude, GPT", "model": "antigravity-claude", "left_pct": 0},
		"Claude and GPT models\tDaily Limit Remaining\t0.4%\tsoon":                   {"window": "day-Claude, GPT", "model": "antigravity-claude", "left_pct": 1}, // a rest is not nothing
		strings.Repeat("Long name ", 6) + "models\tWeekly Limit Remaining\t7%":       {"window": "week-Long", "model": "antigravity-long", "left_pct": 7},
		"Gemini Models\tWeekly Limit Remaining\t12 requests\t":                       nil, // a count says nothing about the share that is left
		"Gemini Models\tWeekly Limit Remaining\t120%\t":                              nil,
		"Gemini Models\tWeekly Limit Remaining\tNaN%\t":                              nil,
		"Gemini Models\tCredits\t50%\t":                                              nil,
		"\tWeekly Limit Remaining\t50%\t":                                            nil,
		"Usage is not available":                                                     nil,
	} {
		got, ok := agyLimit(strings.Split(line, "\t"))
		if ok != (want != nil) || ok && !equal(t, got, want) {
			t.Errorf("%q: %v %v", line, got, ok)
		}
	}
}

func equal(t *testing.T, a, b map[string]any) bool {
	t.Helper()
	return host.MustDumps(plain(t, a), host.DumpOpts{SortKeys: true}) == host.MustDumps(plain(t, b), host.DumpOpts{SortKeys: true})
}

// The account row carries what `agy usage` says. The program is started for it every ten minutes at most, by the
// refresh button at once, and not at all signed out or where Google refuses it.
func TestAntigravityAccountRowShowsWhatIsLeft(t *testing.T) {
	exe, _ := fakeAgy(t)
	script, _ := os.ReadFile(exe)
	os.WriteFile(exe, []byte(strings.Replace(string(script), "case $1 in", "case $1 in usage) echo x >> \"$0.asked\"; while IFS= read -r l; do printf '%s\\n' \"$l\"; done < \"$0.usage\" || exit 1; exit 0 ;;", 1)), 0o755)
	os.WriteFile(exe+".usage", []byte(agyUsage), 0o600)
	asked := func() int { raw, _ := os.ReadFile(exe + ".asked"); return strings.Count(string(raw), "x") }
	row := func() host.Obj {
		t.Helper()
		accounts, err := providerAccounts("google", host.Home, false)
		if err != nil || len(accounts) != 1 {
			t.Fatal(accounts, err)
		}
		return accounts[0].(host.Obj)
	}
	field := func(o host.Obj, key string) any { v, _ := o.Get(key); return v }
	first := row()
	quotas, _ := field(first, "quotas").([]any)
	if field(first, "usage_status") != "ok" || len(quotas) != 4 || quotas[0].(map[string]any)["window"] != "week-Gemini" || quotas[3].(map[string]any)["window"] != "5h-Claude, GPT" {
		t.Fatal(first)
	}
	if row(); asked() != 1 {
		t.Fatal("asked again within ten minutes", asked())
	}
	os.WriteFile(exe+".usage", []byte(strings.Replace(agyUsage, "42.9%", "3%", 1)), 0o600)
	if err := refreshModels(); err != nil || asked() != 2 {
		t.Fatal("the refresh button did not ask", asked(), err)
	}
	// Read back from the kept answer it is still a whole number.
	if sent := host.MustDumps(row(), host.DumpOpts{}); asked() != 2 || !strings.Contains(sent, `"left_pct": 3,`) {
		t.Fatal(sent, asked())
	}
	// No answer: the row says so and keeps the sign-in.
	os.Remove(exe + ".usage")
	os.Remove(stateFile(agyUsageFile))
	if r := row(); field(r, "usage_status") != "unavailable" || field(r, "status") != "connected" || len(field(r, "quotas").([]any)) != 0 {
		t.Fatal(r)
	}
	os.Remove(stateFile(agyUsageFile))
	before := asked()
	host.NoteAgyRefused(true)
	if r := row(); field(r, "blocked") != "region" || field(r, "quotas") != nil || asked() != before {
		t.Fatal("asked where Google refuses it", r)
	}
	host.NoteAgyRefused(false)
	os.WriteFile(exe+".out", nil, 0o600)
	host.ForgetAgySignIn()
	if r := row(); field(r, "status") != "missing" || field(r, "quotas") != nil || asked() != before {
		t.Fatal("asked signed out", r)
	}
	os.Remove(exe + ".out") // the person signs in and presses the button
	if err := refreshModels(); err != nil || field(row(), "status") != "connected" {
		t.Fatal("the button did not see the sign-in", err)
	}
}

func TestKeptQuotaAsksOnlyWhenOld(t *testing.T) {
	path, now, asked := filepath.Join(t.TempDir(), "q", "usage.json"), time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), 0
	at := func(when time.Time) cliQuota {
		return keptQuota(path, time.Minute, when, func() cliQuota {
			asked++
			return cliQuota{Status: "ok", Quotas: []map[string]any{{"window": "5h"}}, CheckedAt: when.Format(time.RFC3339)}
		})
	}
	at(now)
	if q := at(now.Add(59 * time.Second)); asked != 1 || q.Quotas[0]["window"] != "5h" {
		t.Fatal(asked, q)
	}
	at(now.Add(time.Minute))
	os.WriteFile(path, []byte("broken"), 0o600)
	at(now.Add(61 * time.Second))
	if asked != 3 {
		t.Fatal(asked)
	}
}
