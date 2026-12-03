//go:build !windows

package capture

import (
	"os/exec"
	"time"
)

func contractBash(_ time.Time) (string, error) {
	return exec.LookPath("bash")
}

func startContractProcess(cmd *exec.Cmd) (func(), error) {
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { killGroup(cmd) }, nil
}
