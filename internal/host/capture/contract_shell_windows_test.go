package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContractWindowsShellSelection(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"ARKISM_CONTRACT_BASH", "ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		t.Setenv(key, "")
	}
	t.Setenv("SystemRoot", filepath.Join(root, "Windows"))
	t.Setenv("ProgramFiles", filepath.Join(root, "Programs"))
	makeShell := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture for lookup only"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	wsl := makeShell(filepath.Join(os.Getenv("SystemRoot"), "System32", "bash.exe"))
	native := makeShell(filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"))
	custom := makeShell(filepath.Join(root, "custom", "bash.exe"))
	deadline := time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name, path, want string
		ready, probe     bool
	}{
		{"native preferred by PATH", filepath.Dir(custom), custom, false, false},
		{"working WSL first", filepath.Dir(wsl), wsl, true, true},
		{"broken WSL uses installed Git", filepath.Dir(wsl), native, false, true},
		{"later custom PATH before standard Git", filepath.Dir(wsl) + ";" + filepath.Dir(custom), custom, false, true},
		{"Git outside PATH", filepath.Join(root, "empty"), native, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			calls := 0
			got, err := selectWindowsBash(deadline, func(shell string, timeout time.Duration) bool {
				calls++
				if shell != wsl || timeout <= 0 || timeout > time.Second {
					t.Fatal(shell, timeout)
				}
				return tc.ready
			})
			if err != nil || !strings.EqualFold(got, tc.want) || (calls == 1) != tc.probe || calls > 1 {
				t.Fatal(got, calls, err)
			}
		})
	}
	t.Setenv("ARKISM_CONTRACT_BASH", wsl)
	if got, err := contractBash(deadline); err != nil || got != wsl {
		t.Fatal(got, err)
	}
	t.Setenv("ARKISM_CONTRACT_BASH", "relative/bash.exe")
	if _, err := contractBash(deadline); err == nil {
		t.Fatal("accepted relative pin")
	}
}

func TestContractWindowsFailedCheckIsNotReplayed(t *testing.T) {
	e := newContractEnv(t)
	ok, n, out, err := contractRunChecks([]string{"printf x >> count; printf fail-marker; exit 17", "printf second >> count"}, e.repo, 10*time.Second)
	if err != nil || ok || n != 1 || !strings.Contains(out, "exit 17") || !strings.Contains(out, "fail-marker") {
		t.Fatal(ok, n, out, err)
	}
	b, err := os.ReadFile(filepath.Join(e.repo, "count"))
	if err != nil || string(b) != "x" {
		t.Fatal(string(b), err)
	}
}

func TestContractWindowsTimeoutTerminatesBackgroundCheck(t *testing.T) {
	e := newContractEnv(t)
	start := time.Now()
	ok, n, _, err := contractRunChecks([]string{"(sleep 3; printf orphan > late) & wait"}, e.repo, time.Second)
	if err != nil || ok || n != 1 || time.Since(start) > 2500*time.Millisecond {
		t.Fatal(ok, n, time.Since(start), err)
	}
	time.Sleep(3200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(e.repo, "late")); !os.IsNotExist(err) {
		t.Fatalf("a timed-out child completed: %v", err)
	}
}
