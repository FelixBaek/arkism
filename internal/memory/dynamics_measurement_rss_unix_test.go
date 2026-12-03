//go:build !windows

package memory

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const dynamicsRSSMethod = "VmRSS from /proc"

func dynamicsProcRSS(t *testing.T, pid int, postgres bool) *int64 {
	t.Helper()
	if postgres {
		comm, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "postgres" {
			return nil
		}
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "VmRSS:" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			if err == nil {
				return dynamicsKnown(kb * 1024)
			}
		}
	}
	return nil
}
