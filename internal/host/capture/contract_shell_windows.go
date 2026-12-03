package capture

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func startContractProcess(cmd *exec.Cmd) (func(), error) {
	// A background child can inherit stdout even after the shell exits.
	// Bound the pipe drain, then close the job to terminate outstanding children.
	cmd.WaitDelay = 250 * time.Millisecond
	return host.StartProcessTree(cmd)
}

func contractBash(deadline time.Time) (string, error) {
	// An explicitly pinned shell may need time to cold-start its WSL distribution.
	if pinned := os.Getenv("ARKISM_CONTRACT_BASH"); pinned != "" {
		if !filepath.IsAbs(pinned) {
			return "", errors.New("ARKISM_CONTRACT_BASH must be an absolute executable path")
		}
		return exec.LookPath(pinned)
	}
	return selectWindowsBash(deadline, wslBashReady)
}

func selectWindowsBash(deadline time.Time, ready func(string, time.Duration) bool) (string, error) {
	first, err := exec.LookPath("bash")
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		return "", err // In particular, never accept a shell relative to the current directory.
	}
	if first != "" && !windowsBashLauncher(first) {
		return first, nil
	}
	native := nativeBash()
	if first == "" {
		if native != "" {
			return native, nil
		}
		return "", err
	}
	if native == "" {
		return first, nil
	}
	// Probe only the Windows launcher, never the user's check. Leave the
	// rest of this single batch's deadline for the selected shell.
	probe := min(time.Second, time.Until(deadline)/4)
	if probe > 0 && ready(first, probe) {
		return first, nil
	}
	return native, nil
}

func windowsBashLauncher(path string) bool {
	equal := func(root string, names ...string) bool {
		return filepath.IsAbs(root) && strings.EqualFold(filepath.Clean(path), filepath.Join(root, filepath.Join(names...)))
	}
	windows := os.Getenv("SystemRoot")
	return equal(windows, "System32", "bash.exe") || equal(windows, "Sysnative", "bash.exe") ||
		equal(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "bash.exe")
}

func nativeBash() string {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	// Portable Git exposes cmd/git.exe or bin/git.exe without exposing bash.
	if git, err := exec.LookPath("git.exe"); err == nil && filepath.IsAbs(git) {
		dir := filepath.Dir(git)
		if strings.EqualFold(filepath.Base(dir), "cmd") || strings.EqualFold(filepath.Base(dir), "bin") {
			dirs = append(dirs, filepath.Join(filepath.Dir(dir), "bin"))
		}
	}
	for _, root := range []string{os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
		if filepath.IsAbs(root) {
			dirs = append(dirs, filepath.Join(root, "Git", "bin"))
		}
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, "bash.exe")
		if !windowsBashLauncher(path) {
			if bin, err := exec.LookPath(path); err == nil {
				return bin
			}
		}
	}
	return ""
}

func wslBashReady(shell string, timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	const marker = "ARKISM_CHECK_SHELL_READY"
	cmd := exec.CommandContext(ctx, shell, "-c", "printf %s "+marker)
	cmd.WaitDelay = 100 * time.Millisecond
	// Do not load an arbitrary non-interactive shell startup file for a probe.
	cmd.Env = append(os.Environ(), "BASH_ENV=", "ENV=")
	host.QuietChild(cmd)
	out, err := cmd.Output()
	return err == nil && strings.HasSuffix(string(out), marker)
}
