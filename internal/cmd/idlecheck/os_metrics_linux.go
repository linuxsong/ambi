//go:build linux && !android

package main

import (
	"errors"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type osSampler struct {
	uiTID     uint64
	renderTID uint64
	pathBuf   [64]byte
	readBuf   [8192]byte
}

func (s *osSampler) warm() {
	var ru unix.Rusage
	_ = unix.Getrusage(unix.RUSAGE_SELF, &ru)
}

func (s *osSampler) bindThreads(uiTID, renderTID uint64) {
	s.uiTID = uiTID
	s.renderTID = renderTID
}

func (*osSampler) close() {}

func (s *osSampler) sample() osSample {
	proc := s.sampleProcess()
	uiThread := s.sampleThread(s.uiTID)
	renderThread := s.sampleThread(s.renderTID)
	return osSample{
		available:    proc.available || uiThread.available || renderThread.available,
		platform:     "linux",
		process:      proc,
		uiThread:     uiThread,
		renderThread: renderThread,
	}
}

func (*osSampler) sampleProcess() osProcessSample {
	out := osProcessSample{source: "getrusage"}
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err != nil {
		out.err = err.Error()
		return out
	}
	out.available = true
	out.cpuAvailable = true
	out.userCPU = time.Duration(ru.Utime.Sec)*time.Second + time.Duration(ru.Utime.Usec)*time.Microsecond
	out.sysCPU = time.Duration(ru.Stime.Sec)*time.Second + time.Duration(ru.Stime.Usec)*time.Microsecond
	out.cswAvailable = true
	if ru.Nvcsw > 0 {
		out.voluntaryCsw = uint64(ru.Nvcsw)
	}
	if ru.Nivcsw > 0 {
		out.involuntaryCsw = uint64(ru.Nivcsw)
	}
	return out
}

func (s *osSampler) sampleThread(tid uint64) osThreadSample {
	if tid == 0 {
		return osThreadSample{}
	}
	out := osThreadSample{
		tid:    tid,
		source: "/proc/self/task/status+clock_gettime",
	}
	s.sampleThreadContextSwitches(tid, &out)
	if clk, ok := makeLinuxThreadCPUClock(tid); ok {
		var ts unix.Timespec
		if err := unix.ClockGettime(clk, &ts); err == nil {
			out.available = true
			out.cpuAvailable = true
			out.totalCPU = time.Duration(ts.Sec)*time.Second + time.Duration(ts.Nsec)
		}
	}
	if out.cswAvailable && !out.cpuAvailable {
		out.source = "/proc/self/task/status"
	} else if !out.cswAvailable && out.cpuAvailable {
		out.source = "clock_gettime"
	}
	return out
}

func (s *osSampler) sampleThreadContextSwitches(tid uint64, out *osThreadSample) {
	path := formatProcTaskStatusPath(s.pathBuf[:0], tid)
	dirfd := unix.AT_FDCWD
	fd, _, errno := unix.Syscall6(
		unix.SYS_OPENAT,
		uintptr(dirfd),
		uintptr(unsafe.Pointer(&path[0])),
		unix.O_RDONLY|unix.O_CLOEXEC,
		0, 0, 0,
	)
	runtime.KeepAlive(s)
	if errno != 0 {
		out.err = errno.Error()
		return
	}
	n, err := readAllIntoBuffer(int(fd), s.readBuf[:])
	_ = unix.Close(int(fd))
	if err != nil {
		out.err = err.Error()
		return
	}
	vol, invol, ok := parseLinuxProcTaskStatus(s.readBuf[:n])
	if !ok {
		out.err = "missing ctxt_switches fields in /proc task status"
		return
	}
	out.available = true
	out.cswAvailable = true
	out.voluntaryCsw = vol
	out.involuntaryCsw = invol
}

func readAllIntoBuffer(fd int, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := unix.Read(fd, buf[total:])
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			break
		}
		total += n
	}
	return total, nil
}
