package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With ARKISM_CMD_TEST_MAIN=1 the test binary runs main() as the arkism binary.
func TestMain(m *testing.M) {
	if os.Getenv("ARKISM_CMD_TEST_MAIN") == "1" {
		os.Args = append([]string{"arkism"}, strings.Fields(os.Getenv("ARKISM_CMD_TEST_ARGS"))...)
		main()
	}
	os.Exit(m.Run())
}

func runArkism(t *testing.T, home, args string) (code int, stdout, stderr string) {
	t.Helper()
	return runArkismInput(t, home, args, "")
}

func runArkismInput(t *testing.T, home, args, stdin string) (code int, stdout, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second) // a service that starts by mistake must not hang the test
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ARKISM_CMD_TEST_MAIN=1", "ARKISM_CMD_TEST_ARGS="+args, "HOME="+home, "ARKISM_CONFIG=", "ARKISM_URL=http://127.0.0.1:9")
	var out, errOut strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errOut
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

// The binary links every subcommand package, and the list says what each command is for.
func TestBinaryListsRegisteredCommands(t *testing.T) {
	code, stdout, usage := runArkism(t, t.TempDir(), "")
	if code != 2 || stdout != "" || !strings.HasPrefix(usage, "usage: arkism COMMAND [ARGS]\n") {
		t.Fatal(code, stdout, usage)
	}
	listed := map[string]bool{}
	for line := range strings.Lines(usage) {
		if entry, ok := strings.CutPrefix(line, "  "); ok {
			name, summary, _ := strings.Cut(strings.TrimSpace(entry), " ")
			listed[name] = true
			if strings.TrimSpace(summary) == "" {
				t.Errorf("%s has no summary in internal/host/help.go", name)
			}
		}
	}
	for _, name := range []string{"capture", "doctor", "gateway"} {
		if !listed[name] {
			t.Errorf("%s missing from usage:\n%s", name, usage)
		}
	}
	if strings.Contains(usage, "\nOther:\n") {
		t.Errorf("commands without a summary in internal/host/help.go:\n%s", usage)
	}
	for _, flag := range []string{"--help", "-h", "help"} {
		if code, out, errOut := runArkism(t, t.TempDir(), flag); code != 0 || out != usage || errOut != "" {
			t.Errorf("%s: exit %d\n%s%s", flag, code, out, errOut)
		}
	}
}

// A mistyped command is named, and not buried under the whole list.
func TestUnknownCommandIsNamed(t *testing.T) {
	code, out, errOut := runArkism(t, t.TempDir(), "docter")
	if code != 2 || out != "" || !strings.HasPrefix(errOut, `arkism: unknown command "docter"`) || !strings.Contains(errOut, "arkism --help") || strings.Count(errOut, "\n") != 2 {
		t.Fatal(code, out, errOut)
	}
}

// Help asked of a subcommand only prints too: drain, sync and others ignored the flag and ran, some with model calls.
func TestSubcommandHelpDoesNotRunIt(t *testing.T) {
	for _, args := range []string{"capture drain --help", "capture review -h", "capture reflect --dry-run --help", "capture reflect --help --dry-run",
		"capture drain --help --verbose", "capture drain help", "agents sync --help now", "agents sync --help", "agents inventory --help",
		"maintain run --help", "digests run --help", "merge-proposals run --help", "skill-checks scan --help", "reviews sync --help", "discord run --help",
		"gateway start --help", "help capture drain"} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			name, _, _ := strings.Cut(strings.TrimPrefix(args, "help "), " ")
			code, out, errOut := runArkism(t, home, args)
			if code != 0 || errOut != "" || !strings.HasPrefix(out, "arkism "+name+": ") {
				t.Errorf("code %d\nstdout %s\nstderr %s", code, out, errOut)
			}
			if left, _ := os.ReadDir(home); len(left) > 0 {
				t.Errorf("help ran the command: it wrote %v", left)
			}
		})
	}
	// A parser that explains its own flags still does.
	if _, out, errOut := runArkism(t, t.TempDir(), "codegraph index --help"); !strings.Contains(out+errOut, "-mirror") {
		t.Error("codegraph index", out, errOut)
	}
	// Behind "--" the word is an argument, so the command runs (and refuses it).
	if code, _, errOut := runArkism(t, t.TempDir(), "session-archive collect -- --help"); code != 2 || !strings.Contains(errOut, "unrecognized arguments") {
		t.Error("an argument named --help", code, errOut)
	}
	if code, _, errOut := runArkism(t, t.TempDir(), "capture drian"); code != 2 || !strings.HasPrefix(errOut, `arkism capture: unknown command "drian"`) {
		t.Error("unknown capture command", code, errOut)
	}
}

// Asking for help only prints: gateway used to start and write its token, others failed on the flag.
func TestEveryCommandExplainsItself(t *testing.T) {
	_, list, _ := runArkism(t, t.TempDir(), "help")
	for _, line := range strings.Split(list, "\n") {
		name, _, ok := strings.Cut(strings.TrimPrefix(line, "  "), " ")
		if !strings.HasPrefix(line, "  ") || !ok {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			code, out, errOut := runArkism(t, home, name+" --help")
			if code != 0 || errOut != "" || !strings.HasPrefix(out, "arkism "+name+": ") || strings.Count(out, "\n") < 3 || strings.Contains(out, "unknown command") {
				t.Errorf("code %d\nstdout %s\nstderr %s", code, out, errOut)
			}
			if left, _ := os.ReadDir(home); len(left) > 0 {
				t.Errorf("help wrote %v", left)
			}
		})
	}
}

// The example units in deploy/systemd/user only run commands this program has, and both server guides name every one.
// A unit that ends after its work has a timer; one that keeps running starts with the user's session.
func TestExampleUnitsRunRealCommands(t *testing.T) {
	const dir = "../../deploy/systemd/user/"
	units, _ := filepath.Glob(dir + "*.service")
	if len(units) == 0 {
		t.Fatal("no example units")
	}
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	guides := []string{read("../../guide/server.md"), read("../../guide/server.ko.md")}
	for _, unit := range units {
		text, name := read(unit), strings.TrimSuffix(filepath.Base(unit), ".service")
		if strings.Contains(text, "Type=oneshot") {
			read(strings.TrimSuffix(unit, ".service") + ".timer")
		} else if !strings.Contains(text, "Restart=always") || !strings.Contains(text, "WantedBy=default.target") {
			t.Errorf("%s has no timer and does not keep running", unit)
		}
		for i, guide := range guides {
			if !strings.Contains(guide, "`"+name) {
				t.Errorf("guide %d does not name %s", i, name)
			}
		}
		ran := 0
		for line := range strings.Lines(text) {
			cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
			if !ok {
				continue
			}
			ran++
			args, ok := strings.CutPrefix(strings.TrimPrefix(cmd, "-"), "/srv/arkism/bin/arkism ")
			if !ok {
				t.Errorf("%s runs %q", unit, cmd)
				continue
			}
			words := strings.Fields(args)
			code, help, _ := runArkism(t, t.TempDir(), words[0]+" --help")
			if code != 0 {
				t.Errorf("%s: arkism %s --help exits %d", unit, words[0], code)
			}
			if len(words) > 2 { // a command of a command: the usage of the first two words names it
				_, out, errOut := runArkism(t, t.TempDir(), words[0]+" "+words[1]+" --help")
				help += out + errOut
			}
			for _, word := range words[1:] {
				if !strings.Contains(help, word) {
					t.Errorf("%s: arkism %s has no %s:\n%s", unit, words[0], word, help)
				}
			}
			if !strings.Contains(guides[0], "`arkism "+args+"`") {
				t.Errorf("guide/server.md does not name arkism %s", args)
			}
		}
		if ran == 0 {
			t.Errorf("%s runs nothing", unit)
		}
	}
}

// The hook that agents run reads the setting: without it, every agent but Claude Code saves a prompt as it is typed.
func TestHookSavesPromptsAsSet(t *testing.T) {
	for _, tc := range []struct {
		origin, setting string
		want            int
	}{{"codex", "", 1}, {"codex", "0", 0}, {"claude_code", "", 0}, {"claude_code", "1", 1}} {
		state := t.TempDir()
		if err := os.Mkdir(filepath.Join(state, "drain.lock"), 0o700); err != nil { // the hook starts no extraction in the background
			t.Fatal(err)
		}
		t.Setenv("ARKISM_ORIGIN", tc.origin)
		t.Setenv("ARKISM_CAPTURE_ON_PROMPT", tc.setting)
		t.Setenv("ARKISM_CAPTURE_STATE", state)
		code, _, errOut := runArkismInput(t, t.TempDir(), "capture hook", `{"hook_event_name": "UserPromptSubmit", "session_id": "s1", "cwd": "/", "prompt": "Use tabs in this project."}`)
		saved, _ := filepath.Glob(filepath.Join(state, "spool", "*.json"))
		if code != 0 || len(saved) != tc.want {
			t.Errorf("%s with %q: code %d, saved %v, want %d\n%s", tc.origin, tc.setting, code, saved, tc.want, errOut)
		}
	}
}
