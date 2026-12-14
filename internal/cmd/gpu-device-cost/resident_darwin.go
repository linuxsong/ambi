//go:build darwin && !ios && arm64

package main

import (
	"fmt"
	"os"
	"unsafe"

	"github.com/ebitengine/purego"
)

// procTaskInfo mirrors struct proc_taskinfo in sys/proc_info.h.
type procTaskInfo struct {
	virtualSize, residentSize                          uint64
	totalUser, totalSystem, threadsUser, threadsSystem uint64
	policy, faults, pageins, cowFaults                 int32
	messagesSent, messagesReceived                     int32
	syscallsMach, syscallsUnix, contextSwitches        int32
	threadCount, runningCount, priority                int32
}

func residentCounter() (read func() (int64, error), close func(), err error) {
	const procPIDTaskInfo = 4
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, nil, err
	}
	sym, err := purego.Dlsym(lib, "proc_pidinfo")
	if err != nil {
		_ = purego.Dlclose(lib)
		return nil, nil, err
	}
	var procPIDInfo func(pid, flavor int32, arg uint64, info *procTaskInfo, size int32) int32
	purego.RegisterFunc(&procPIDInfo, sym)
	pid := int32(os.Getpid())
	return func() (int64, error) {
		var info procTaskInfo
		size := int32(unsafe.Sizeof(info))
		if got := procPIDInfo(pid, procPIDTaskInfo, 0, &info, size); got != size {
			return 0, fmt.Errorf("proc_pidinfo returned %d bytes, want %d", got, size)
		}
		return int64(info.residentSize), nil
	}, func() { _ = purego.Dlclose(lib) }, nil
}
