package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// With ARKISM_CMD_TEST_MAIN=1 the test binary runs main() as the arkism binary.
func TestMain(m *testing.M) {
	if os.Getenv("ARKISM_CMD_TEST_MAIN") == "1" {
		os.Args = append([]string{"arkism"}, strings.Fields(os.Getenv("ARKISM_CMD_TEST_ARGS"))...)
		main()
	}
	os.Exit(m.Run())
}

func runArkism(t *testing.T, args string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ARKISM_CMD_TEST_MAIN=1", "ARKISM_CMD_TEST_ARGS="+args)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// The binary links every subcommand package: the usage list names each command and says what it does.
func TestBinaryListsRegisteredCommands(t *testing.T) {
	stdout, usage, code := runArkism(t, "")
	if code != 2 || stdout != "" {
		t.Fatal("usage exit", code, stdout)
	}
	head := "usage: arkism COMMAND [ARGS]\ncommands:\n"
	if !strings.HasPrefix(usage, head) {
		t.Fatal(usage)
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
		if !listed[name] {
			t.Errorf("%s missing from usage:\n%s", name, usage)
		}
	}
	for _, flag := range []string{"--help", "-h", "help"} {
		if out, errs, code := runArkism(t, flag); code != 0 || out != usage || errs != "" {
			t.Errorf("%s: exit %d\n%s%s", flag, code, out, errs)
		}
	}
}

func TestUnknownCommandIsNamed(t *testing.T) {
	if out, errs, code := runArkism(t, "docter"); code != 2 || out != "" || !strings.Contains(errs, `unknown command "docter"`) || strings.Contains(errs, "commands:") {
		t.Fatal(code, out, errs)
	}
}
