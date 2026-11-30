//go:build !windows

package host

import "os/exec"

func QuietChild(*exec.Cmd) {}
