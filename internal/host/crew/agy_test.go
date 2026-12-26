package crew

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

// agyRefusal is how the real program ends where Google does not offer Gemini, word for word.
const agyRefusal = `{"status":"ERROR","response":"","error":"FAILED_PRECONDITION (code 400): User location is not supported for the API use."}`

// fakeAgy is a signed-in agy that notes what each run was given (agy.argv, agy.in) and ends with the result and exit code
// in agy.result. With a file agy.out beside it, it is signed out. Shell words only: these tests have an empty PATH.
func fakeAgy(t *testing.T) (exe string, answers func(result, exit string)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script CLI")
	}
	exe = filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
case $1 in --version) echo 1.6.4; exit 0 ;; login) [ ! -e "$0.out" ]; exit $? ;; conversations|models|usage) exit 0 ;; esac
IFS= read -r in; printf '%s\n' "$*" >> "$0.argv"; printf '%s\n' "$in" > "$0.in"
IFS= read -r result < "$0.result"; read -r code < "$0.exit"
printf '{"event":"result","result":%s}\n' "$result"; exit "$code"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKISM_AGY_BIN", exe)
	patch(t, &host.AgentsState, t.TempDir())
	return exe, func(result, exit string) {
		t.Helper()
		for name, text := range map[string]string{".result": result, ".exit": exit} {
			if err := os.WriteFile(exe+name, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// One question without tools (연결 시험, AI 도움) runs on Antigravity, its words on stdin.
func TestAntigravityAnswersOneQuestion(t *testing.T) {
	exe, answers := fakeAgy(t)
	answers(`{"status":"SUCCESS","structured_output":{"answer":" OK "}}`, "0")
	ask := map[string]any{"model": "antigravity-gemini-x", "task": "private words", "instructions": "my rule", "cwd": t.TempDir(), "once": true, "timeout_s": 30}
	res, err := runNode(ask)
	if err != nil || res["ok"] != true || res["output"] != "OK" || res["cli"] != "agy" {
		t.Fatal(res, err)
	}
	argv, _ := os.ReadFile(exe + ".argv")
	in, _ := os.ReadFile(exe + ".in")
	if strings.Contains(string(argv), "private") || strings.Contains(string(argv), "my rule") || !strings.Contains(string(in), "private words") {
		t.Fatalf("argv %s\nstdin %s", argv, in)
	}
	for name, c := range map[string]struct{ result, exit, said string }{
		"empty":      {`{"status":"SUCCESS","structured_output":{"answer":""}}`, "0", "empty"},
		"time limit": {`{"status":"SUCCESS","response":"","finished_reason":"print_timeout"}`, "0", "timeout"},
		"no shape":   {`{"status":"SUCCESS","response":""}`, "0", "empty"},
		"used up":    {`{"status":"ERROR","response":"","error":"Individual quota reached. Resets in 3h20m."}`, "3", "Antigravity가 답하지 않았어요. 사용 한도와 인터넷 연결을 확인해 주세요."},
	} {
		answers(c.result, c.exit)
		if res, err := runNode(ask); err != nil || res["ok"] != false || res["error"] != c.said {
			t.Fatal(name, res, err)
		}
	}
	// Signed out it is not started, and the person is told how to sign in.
	os.Remove(exe + ".argv")
	os.WriteFile(exe+".out", nil, 0o600)
	host.ForgetAgySignIn()
	if res, err := runNode(ask); err != nil || !strings.Contains(sOr(res["error"]), "agy login") || exists(exe+".argv") {
		t.Fatal("signed out", res, err)
	}
	t.Setenv("ARKISM_AGY_BIN", exe+"-gone")
	if res, err := runNode(ask); err != nil || res["error"] != "cli_not_found" {
		t.Fatal("not installed", res, err)
	}
}

// Where Google does not offer Gemini, everything that names one of its models says so.
func TestAntigravityRefusedByPlace(t *testing.T) {
	exe, answers := fakeAgy(t)
	runs := func() int { raw, _ := os.ReadFile(exe + ".argv"); return strings.Count(string(raw), "\n") }
	blocked := func() any {
		v, _ := cliLogin(row(t, "antigravity-x"), host.Home, true).Get("blocked")
		return v
	}
	step := map[string]any{"model": "antigravity-x", "task": "do it", "cwd": t.TempDir(), "access": "write"}
	if res, err := runNode(step); err != nil || res["error"] != "tool_call_count_unsupported" || blocked() != nil {
		t.Fatal("nothing refused it yet", res, err)
	}

	answers(agyRefusal, "3")
	if _, err := testModel("antigravity-x", nil, "google"); err == nil || err.Error() != host.GeminiRefused || runs() != 1 {
		t.Fatal("the connection test", err, runs())
	}
	if blocked() != "region" {
		t.Fatal("the account row", blocked())
	}
	ask := map[string]any{"model": "antigravity-x", "task": "a question", "cwd": t.TempDir(), "once": true}
	if res, err := runNode(ask); err != nil || res["error"] != host.GeminiRefused || runs() != 1 {
		t.Fatal("asked again the same day", res, err, runs())
	}
	res, err := runNode(step)
	if err != nil || res["error"] != host.GeminiRefused || runs() != 1 {
		t.Fatal("a step", res, err)
	}
	if mayHaveChanged(step, res) {
		t.Fatal("it never started: the step's next model may take over")
	}

	// A person who tests the connection again asks Google again.
	answers(`{"status":"SUCCESS","structured_output":{"answer":"OK"}}`, "0")
	if note, err := testModel("antigravity-x", nil, "google"); err != nil || !strings.HasPrefix(note, "응답 ") || runs() != 2 || blocked() != nil {
		t.Fatal(note, err, runs(), blocked())
	}
}

// Both programs' models are listed where both are there; a signed-out agy is not started for its list.
func TestGoogleModelsOfBothPrograms(t *testing.T) {
	exe, _ := fakeAgy(t)
	os.WriteFile(exe, []byte("#!/bin/sh\ncase $1 in --version) echo 1.6.4 ;; login) [ ! -e \"$0.out\" ]; exit $? ;; models) echo >> \"$0.listed\"; printf 'gemini-x\\tGemini X\\n' ;; esac\n"), 0o755)
	gemini := filepath.Join(t.TempDir(), "gemini")
	t.Setenv("ARKISM_GEMINI_BIN", gemini)
	os.WriteFile(exe+".out", nil, 0o600)
	eq(t, modelsFor("google"), defaultModels["google"])
	if exists(exe + ".listed") {
		t.Fatal("started without a sign-in")
	}
	os.Remove(exe + ".out")
	host.ForgetAgySignIn()
	eq(t, modelsFor("google"), []string{"antigravity-gemini-x"})
	os.WriteFile(gemini, []byte("#!/bin/sh\n"), 0o755)
	eq(t, modelsFor("google"), append([]string{"antigravity-gemini-x"}, defaultModels["google"]...))
	raw, _ := os.ReadFile(exe + ".listed")
	if len(raw) != 1 {
		t.Fatal("the list is kept for a day", len(raw))
	}
}
