//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winSystemProcessInformation  = 5
	winStatusInfoLengthMismatch  = 0xC0000004
	winInitialNTQueryBufferBytes = 256 << 10
	winMaxNTQueryBufferBytes     = 32 << 20
	winMaxNTQueryRetries         = 4
)

var (
	modKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procGetThreadTimes     = modKernel32.NewProc("GetThreadTimes")
	procQueryProcessCycles = modKernel32.NewProc("QueryProcessCycleTime")
	procQueryThreadCycles  = modKernel32.NewProc("QueryThreadCycleTime")
	modNtdll               = windows.NewLazySystemDLL("ntdll.dll")
	procNtQuerySystemInfo  = modNtdll.NewProc("NtQuerySystemInformation")
)

type osSampler struct {
	warmed bool
	pid    uint64

	uiTID        uint64
	uiHandle     windows.Handle
	uiErr        string
	renderTID    uint64
	renderHandle windows.Handle
	renderErr    string

	addrGetThreadTimes     uintptr
	addrQueryProcessCycles uintptr
	addrQueryThreadCycles  uintptr
	addrNtQuerySystemInfo  uintptr
	ntBuf                  []byte

	ftScratch  [4]windows.Filetime
	u64Scratch uint64
	u32Scratch uint32
}

func (s *osSampler) warm() {
	if s.warmed {
		return
	}
	s.warmed = true
	s.pid = uint64(os.Getpid())

	// Warm documented Win32 APIs before entering the idle window.
	_ = windows.GetProcessTimes(windows.CurrentProcess(), &s.ftScratch[0], &s.ftScratch[1], &s.ftScratch[2], &s.ftScratch[3])

	if procGetThreadTimes.Find() == nil {
		s.addrGetThreadTimes = procGetThreadTimes.Addr()
	}
	if procQueryProcessCycles.Find() == nil {
		s.addrQueryProcessCycles = procQueryProcessCycles.Addr()
		s.u64Scratch = 0
		_, _, _ = syscall.SyscallN(s.addrQueryProcessCycles, uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&s.u64Scratch)))
	}
	if procQueryThreadCycles.Find() == nil {
		s.addrQueryThreadCycles = procQueryThreadCycles.Addr()
	}

	// Optional undocumented diagnostic; only enabled on 64-bit targets where
	// SYSTEM_PROCESS_INFORMATION / SYSTEM_THREAD_INFORMATION offsets match.
	if unsafe.Sizeof(uintptr(0)) == 8 && procNtQuerySystemInfo.Find() == nil {
		s.addrNtQuerySystemInfo = procNtQuerySystemInfo.Addr()
		s.ntBuf = make([]byte, winInitialNTQueryBufferBytes)
		_, _ = s.queryOptionalContextSwitches()
	}
}

func (s *osSampler) bindThreads(uiTID, renderTID uint64) {
	s.closeThreadHandles()
	s.uiTID = uiTID
	s.renderTID = renderTID
	s.uiHandle, s.uiErr = openThreadForQuery(uiTID)
	s.renderHandle, s.renderErr = openThreadForQuery(renderTID)
}

func openThreadForQuery(tid uint64) (windows.Handle, string) {
	if tid == 0 {
		return 0, ""
	}
	h, err := windows.OpenThread(windows.THREAD_QUERY_LIMITED_INFORMATION, false, uint32(tid))
	if err != nil {
		return 0, err.Error()
	}
	return h, ""
}

func (s *osSampler) closeThreadHandles() {
	if s.uiHandle != 0 {
		_ = windows.CloseHandle(s.uiHandle)
		s.uiHandle = 0
	}
	if s.renderHandle != 0 {
		_ = windows.CloseHandle(s.renderHandle)
		s.renderHandle = 0
	}
}

func (s *osSampler) close() {
	s.closeThreadHandles()
}

func (s *osSampler) sample() osSample {
	if !s.warmed {
		s.warm()
	}
	cswSnap, cswOK := s.queryOptionalContextSwitches()
	proc := s.sampleProcess(cswSnap, cswOK)
	uiThread := s.sampleThread(s.uiTID, s.uiHandle, s.uiErr, cswOK && cswSnap.uiFound, cswSnap.uiCsw)
	renderThread := s.sampleThread(s.renderTID, s.renderHandle, s.renderErr, cswOK && cswSnap.renderFound, cswSnap.renderCsw)
	return osSample{
		available:    proc.available || uiThread.available || renderThread.available,
		platform:     "windows",
		process:      proc,
		uiThread:     uiThread,
		renderThread: renderThread,
	}
}

func (s *osSampler) sampleProcess(cswSnap winSystemCswSnapshot, cswOK bool) osProcessSample {
	out := osProcessSample{source: "GetProcessTimes+QueryProcessCycleTime"}
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &s.ftScratch[0], &s.ftScratch[1], &s.ftScratch[2], &s.ftScratch[3]); err == nil {
		out.available = true
		out.cpuAvailable = true
		out.userCPU = filetimeDuration(s.ftScratch[3].LowDateTime, s.ftScratch[3].HighDateTime)
		out.sysCPU = filetimeDuration(s.ftScratch[2].LowDateTime, s.ftScratch[2].HighDateTime)
	}
	if s.addrQueryProcessCycles != 0 {
		s.u64Scratch = 0
		r1, _, _ := syscall.SyscallN(s.addrQueryProcessCycles, uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&s.u64Scratch)))
		if r1 != 0 {
			out.available = true
			out.cyclesAvailable = true
			out.cycles = s.u64Scratch
		}
	}
	if cswOK {
		out.available = true
		out.cswAvailable = true
		out.hasTotalCsw64 = true
		out.totalCsw64 = cswSnap.processTotal
		out.source = "GetProcessTimes+QueryProcessCycleTime+NtQuerySystemInformation"
	}
	return out
}

func (s *osSampler) sampleThread(tid uint64, handle windows.Handle, openErr string, cswOK bool, csw uint32) osThreadSample {
	if tid == 0 {
		return osThreadSample{}
	}
	out := osThreadSample{
		tid:    tid,
		source: "GetThreadTimes+QueryThreadCycleTime",
		err:    openErr,
	}
	if handle != 0 {
		s.sampleThreadWin32(handle, &out)
	}
	if cswOK {
		out.available = true
		out.cswAvailable = true
		out.hasTotalCsw32 = true
		out.totalCsw32 = csw
		out.source = "GetThreadTimes+QueryThreadCycleTime+NtQuerySystemInformation"
	}
	return out
}

func (s *osSampler) sampleThreadWin32(handle windows.Handle, out *osThreadSample) {
	if s.addrGetThreadTimes != 0 {
		r1, _, err := syscall.SyscallN(
			s.addrGetThreadTimes,
			uintptr(handle),
			uintptr(unsafe.Pointer(&s.ftScratch[0])),
			uintptr(unsafe.Pointer(&s.ftScratch[1])),
			uintptr(unsafe.Pointer(&s.ftScratch[2])),
			uintptr(unsafe.Pointer(&s.ftScratch[3])),
		)
		if r1 != 0 {
			out.available = true
			out.cpuAvailable = true
			out.cpuSplitAvail = true
			out.userCPU = filetimeDuration(s.ftScratch[3].LowDateTime, s.ftScratch[3].HighDateTime)
			out.sysCPU = filetimeDuration(s.ftScratch[2].LowDateTime, s.ftScratch[2].HighDateTime)
		} else if out.err == "" && err != 0 {
			out.err = err.Error()
		}
	}
	if s.addrQueryThreadCycles != 0 {
		s.u64Scratch = 0
		r1, _, _ := syscall.SyscallN(s.addrQueryThreadCycles, uintptr(handle), uintptr(unsafe.Pointer(&s.u64Scratch)))
		if r1 != 0 {
			out.available = true
			out.cyclesAvailable = true
			out.cycles = s.u64Scratch
		}
	}
}

func (s *osSampler) queryOptionalContextSwitches() (winSystemCswSnapshot, bool) {
	if unsafe.Sizeof(uintptr(0)) != 8 || s.addrNtQuerySystemInfo == 0 || len(s.ntBuf) == 0 {
		return winSystemCswSnapshot{}, false
	}
	for range winMaxNTQueryRetries {
		s.u32Scratch = 0
		r1, _, _ := syscall.SyscallN(
			s.addrNtQuerySystemInfo,
			winSystemProcessInformation,
			uintptr(unsafe.Pointer(&s.ntBuf[0])),
			uintptr(len(s.ntBuf)),
			uintptr(unsafe.Pointer(&s.u32Scratch)),
		)
		status := uint32(r1)
		if status == 0 {
			size := len(s.ntBuf)
			if int(s.u32Scratch) > 0 && int(s.u32Scratch) <= size {
				size = int(s.u32Scratch)
			}
			return parseWindowsSystemProcessInfo(s.ntBuf[:size], s.pid, s.uiTID, s.renderTID)
		}
		if status != winStatusInfoLengthMismatch {
			return winSystemCswSnapshot{}, false
		}
		nextSize := max(len(s.ntBuf)*2, int(s.u32Scratch)+65536)
		if nextSize > winMaxNTQueryBufferBytes || nextSize <= len(s.ntBuf) {
			return winSystemCswSnapshot{}, false
		}
		s.ntBuf = make([]byte, nextSize)
	}
	return winSystemCswSnapshot{}, false
}
