//go:build darwin && !ios

package main

import (
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	darwinRusageInfoV4       = 4
	darwinProcPIDThreadID64  = 15
	darwinTaskEventsInfo     = 2
	darwinTaskEventsCount    = 8
	darwinTaskPowerInfo      = 21
	darwinTaskPowerInfoCount = 12
)

// darwinRusageInfoV4Struct mirrors struct rusage_info_v4 in <sys/resource.h>
// (296 bytes on 64-bit Darwin).
type darwinRusageInfoV4Struct struct {
	_              [16]byte // ri_uuid
	_              uint64   // ri_user_time
	_              uint64   // ri_system_time
	pkgIdleWkups   uint64   // ri_pkg_idle_wkups
	interruptWkups uint64   // ri_interrupt_wkups
	_              [26]uint64
	cycles         uint64 // ri_cycles
	_              [4]uint64
}

// darwinTaskEventsInfoStruct mirrors struct task_events_info in <mach/task_info.h>
// (32 bytes).
type darwinTaskEventsInfoStruct struct {
	_   [7]int32 // faults..syscalls_unix
	csw int32    // csw
}

// darwinTaskPowerInfoStruct mirrors struct task_power_info in <mach/task_info.h>
// (48 bytes).
type darwinTaskPowerInfoStruct struct {
	_                   uint64 // total_user
	_                   uint64 // total_system
	interruptWakeups    uint64 // task_interrupt_wakeups
	platformIdleWakeups uint64 // task_platform_idle_wakeups
	timerWakeupsBin1    uint64 // task_timer_wakeups_bin_1
	timerWakeupsBin2    uint64 // task_timer_wakeups_bin_2
}

// darwinProcThreadInfo mirrors struct proc_threadinfo / thread_extended_info
// (112 bytes). pth_user_time and pth_system_time are reported in nanoseconds.
type darwinProcThreadInfo struct {
	userTime   uint64   // pth_user_time
	systemTime uint64   // pth_system_time
	_          [8]int32 // pth_cpu_usage..pth_maxpriority
	_          [64]byte // pth_name
}

type osSampler struct {
	warmed   bool
	lib      uintptr
	pid      int32
	taskSelf uint32

	uiTID     uint64
	renderTID uint64

	symProcPIDRusage uintptr
	symProcPIDInfo   uintptr
	symTaskInfo      uintptr

	// Preallocated scratch structs keep SyscallN calls zero-allocation.
	args          [6]uintptr
	ruScratch     unix.Rusage
	riScratch     darwinRusageInfoV4Struct
	evScratch     darwinTaskEventsInfoStruct
	pwScratch     darwinTaskPowerInfoStruct
	threadScratch darwinProcThreadInfo
	countScratch  uint32
}

func (s *osSampler) call3(sym, a0, a1, a2 uintptr) uintptr {
	s.args[0], s.args[1], s.args[2] = a0, a1, a2
	r1, _, _ := purego.SyscallN(sym, s.args[:3]...)
	runtime.KeepAlive(s)
	return r1
}

func (s *osSampler) call4(sym, a0, a1, a2, a3 uintptr) uintptr {
	s.args[0], s.args[1], s.args[2], s.args[3] = a0, a1, a2, a3
	r1, _, _ := purego.SyscallN(sym, s.args[:4]...)
	runtime.KeepAlive(s)
	return r1
}

func (s *osSampler) call5(sym, a0, a1, a2, a3, a4 uintptr) uintptr {
	s.args[0], s.args[1], s.args[2], s.args[3], s.args[4] = a0, a1, a2, a3, a4
	r1, _, _ := purego.SyscallN(sym, s.args[:5]...)
	runtime.KeepAlive(s)
	return r1
}

func (s *osSampler) warm() {
	if s.warmed {
		return
	}
	s.warmed = true
	s.pid = int32(os.Getpid())

	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	s.lib = lib
	if sym, err := purego.Dlsym(lib, "proc_pid_rusage"); err == nil {
		s.symProcPIDRusage = sym
	}
	if sym, err := purego.Dlsym(lib, "proc_pidinfo"); err == nil {
		s.symProcPIDInfo = sym
	}
	if sym, err := purego.Dlsym(lib, "task_info"); err == nil {
		s.symTaskInfo = sym
	}
	if sym, err := purego.Dlsym(lib, "task_self_trap"); err == nil {
		r1, _, _ := purego.SyscallN(sym)
		s.taskSelf = uint32(r1)
	}
	// Warm the syscalls once before measurement starts.
	_ = s.sample()
}

func (s *osSampler) bindThreads(uiTID, renderTID uint64) {
	s.uiTID = uiTID
	s.renderTID = renderTID
}

func (s *osSampler) close() {
	if s.lib != 0 {
		_ = purego.Dlclose(s.lib)
		s.lib = 0
	}
}

func (s *osSampler) sample() osSample {
	if !s.warmed {
		s.warm()
	}
	proc := s.sampleProcess()
	uiThread := s.sampleThread(s.uiTID)
	renderThread := s.sampleThread(s.renderTID)
	return osSample{
		available:    proc.available || uiThread.available || renderThread.available,
		platform:     "darwin",
		process:      proc,
		uiThread:     uiThread,
		renderThread: renderThread,
	}
}

func (s *osSampler) sampleProcess() osProcessSample {
	out := osProcessSample{source: "proc_pid_rusage+task_info+getrusage"}
	s.ruScratch = unix.Rusage{}
	if err := unix.Getrusage(unix.RUSAGE_SELF, &s.ruScratch); err == nil {
		out.available = true
		out.cpuAvailable = true
		out.userCPU = time.Duration(s.ruScratch.Utime.Sec)*time.Second + time.Duration(s.ruScratch.Utime.Usec)*time.Microsecond
		out.sysCPU = time.Duration(s.ruScratch.Stime.Sec)*time.Second + time.Duration(s.ruScratch.Stime.Usec)*time.Microsecond
		out.cswAvailable = true
		if s.ruScratch.Nvcsw > 0 {
			out.voluntaryCsw = uint64(s.ruScratch.Nvcsw)
		}
		if s.ruScratch.Nivcsw > 0 {
			out.involuntaryCsw = uint64(s.ruScratch.Nivcsw)
		}
	}

	if s.symProcPIDRusage != 0 {
		s.riScratch = darwinRusageInfoV4Struct{}
		rc := s.call3(
			s.symProcPIDRusage,
			uintptr(s.pid),
			uintptr(darwinRusageInfoV4),
			uintptr(unsafe.Pointer(&s.riScratch)),
		)
		if int32(rc) == 0 {
			out.available = true
			out.wakeupsAvail = true
			out.pkgIdleWakeups = s.riScratch.pkgIdleWkups
			out.interruptWkups = s.riScratch.interruptWkups
			if s.riScratch.cycles > 0 {
				out.cyclesAvailable = true
				out.cycles = s.riScratch.cycles
			}
		}
	}

	if s.symTaskInfo != 0 && s.taskSelf != 0 {
		s.evScratch = darwinTaskEventsInfoStruct{}
		s.countScratch = darwinTaskEventsCount
		kr := s.call4(
			s.symTaskInfo,
			uintptr(s.taskSelf),
			uintptr(darwinTaskEventsInfo),
			uintptr(unsafe.Pointer(&s.evScratch)),
			uintptr(unsafe.Pointer(&s.countScratch)),
		)
		if int32(kr) == 0 {
			out.available = true
			out.cswAvailable = true
			out.hasTotalCsw32 = true
			out.totalCsw32 = uint32(s.evScratch.csw)
		}
		s.pwScratch = darwinTaskPowerInfoStruct{}
		s.countScratch = darwinTaskPowerInfoCount
		kr = s.call4(
			s.symTaskInfo,
			uintptr(s.taskSelf),
			uintptr(darwinTaskPowerInfo),
			uintptr(unsafe.Pointer(&s.pwScratch)),
			uintptr(unsafe.Pointer(&s.countScratch)),
		)
		if int32(kr) == 0 {
			out.available = true
			if !out.wakeupsAvail {
				out.wakeupsAvail = true
				out.pkgIdleWakeups = s.pwScratch.platformIdleWakeups
				out.interruptWkups = s.pwScratch.interruptWakeups
			}
			out.timerWkupsBin1 = s.pwScratch.timerWakeupsBin1
			out.timerWkupsBin2 = s.pwScratch.timerWakeupsBin2
		}
	}
	return out
}

func (s *osSampler) sampleThread(tid uint64) osThreadSample {
	if tid == 0 {
		return osThreadSample{}
	}
	out := osThreadSample{
		tid:    tid,
		source: "proc_pidinfo(PROC_PIDTHREADID64INFO)",
	}
	if s.symProcPIDInfo == 0 {
		out.err = "proc_pidinfo unavailable"
		return out
	}
	s.threadScratch = darwinProcThreadInfo{}
	size := int32(unsafe.Sizeof(s.threadScratch))
	got := s.call5(
		s.symProcPIDInfo,
		uintptr(s.pid),
		uintptr(darwinProcPIDThreadID64),
		uintptr(tid),
		uintptr(unsafe.Pointer(&s.threadScratch)),
		uintptr(size),
	)
	if int32(got) != size {
		out.err = fmt.Sprintf("proc_pidinfo returned %d bytes, want %d", int32(got), size)
		return out
	}
	out.available = true
	out.cpuAvailable = true
	out.userCPU = time.Duration(s.threadScratch.userTime)
	out.sysCPU = time.Duration(s.threadScratch.systemTime)
	return out
}
