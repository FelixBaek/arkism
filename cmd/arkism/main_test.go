package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second) // a service that starts by mistake must not hang the test
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ARKISM_CMD_TEST_MAIN=1", "ARKISM_CMD_TEST_ARGS="+args, "HOME="+home, "ARKISM_CONFIG=", "ARKISM_URL=http://127.0.0.1:9")
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
}

// The binary links every subcommand package, and the list says what each command is for.
func TestBinaryListsRegisteredCommands(t *testing.T) {
	code, _, usage := runArkism(t, t.TempDir(), "")
	if code != 2 || !strings.HasPrefix(usage, "usage: arkism COMMAND [ARGS]\n") {
		t.Fatal(code, usage)
	}
	listed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(strings.TrimPrefix(usage, head)), "\n") {
		name, summary, _ := strings.Cut(strings.TrimSpace(line), " ")
		listed[name] = true
		if strings.TrimSpace(summary) == "" {
			t.Errorf("%s has no description in internal/host/commands.go", name)
		}
	}
	for _, name := range []string{"capture", "doctor", "gateway"} {
		if !strings.Contains(usage, "\n  "+name+" ") {
			t.Errorf("%s missing from usage:\n%s", name, usage)
		}
	}
	if strings.Contains(usage, "\nOther:\n") {
		t.Errorf("commands without a summary in internal/host/help.go:\n%s", usage)
	}
	if code, out, _ := runArkism(t, t.TempDir(), "--help"); code != 0 || out != usage {
		t.Error("--help", code, out)
	}
	if code, _, errOut := runArkism(t, t.TempDir(), "docter"); code != 2 || !strings.HasPrefix(errOut, `arkism: unknown command "docter"`) {
		t.Error("unknown command", code, errOut)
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
