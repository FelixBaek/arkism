package host

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// QuietChild starts a non-interactive native helper without a console window.
func QuietChild(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}
