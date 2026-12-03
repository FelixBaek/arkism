package memory

import (
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const dynamicsRSSMethod = "working-set bytes from K32GetProcessMemoryInfo"

var processMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func dynamicsProcRSS(t *testing.T, pid int, postgres bool) *int64 {
	t.Helper()
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(handle)
	if postgres {
		name := make([]uint16, 32768)
		size := uint32(len(name))
		if windows.QueryFullProcessImageName(handle, 0, &name[0], &size) != nil ||
			!strings.EqualFold(filepath.Base(windows.UTF16ToString(name[:size])), "postgres.exe") {
			return nil
		}
	}
	// PROCESS_MEMORY_COUNTERS uses native SIZE_T fields after its two DWORDs.
	var counters struct {
		Size, PageFaultCount                               uint32
		PeakWorkingSetSize, WorkingSetSize                 uintptr
		QuotaPeakPagedPoolUsage, QuotaPagedPoolUsage       uintptr
		QuotaPeakNonPagedPoolUsage, QuotaNonPagedPoolUsage uintptr
		PagefileUsage, PeakPagefileUsage                   uintptr
	}
	counters.Size = uint32(unsafe.Sizeof(counters))
	ok, _, _ := processMemoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size))
	if ok == 0 {
		return nil
	}
	return dynamicsKnown(int64(counters.WorkingSetSize))
}
