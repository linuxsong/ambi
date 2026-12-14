//go:build amd64

package main

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processMemoryCounters mirrors PROCESS_MEMORY_COUNTERS in psapi.h.
type processMemoryCounters struct {
	size, pageFaults                         uint32
	peakWorkingSetSize, workingSetSize       uintptr
	quotaPeakPagedPool, quotaPagedPool       uintptr
	quotaPeakNonPagedPool, quotaNonPagedPool uintptr
	pagefileUsage, peakPagefileUsage         uintptr
}

func residentCounter() (read func() (int64, error), close func(), err error) {
	getProcessMemoryInfo := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	if err := getProcessMemoryInfo.Find(); err != nil {
		return nil, nil, err
	}
	return func() (int64, error) {
		mem := processMemoryCounters{size: uint32(unsafe.Sizeof(processMemoryCounters{}))}
		ok, _, err := getProcessMemoryInfo.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&mem)), uintptr(mem.size))
		if ok == 0 {
			return 0, fmt.Errorf("GetProcessMemoryInfo: %w", err)
		}
		return int64(mem.workingSetSize), nil
	}, func() {}, nil
}
