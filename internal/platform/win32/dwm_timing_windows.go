//go:build windows

package win32

import (
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// procQueryPerformanceCounter is declared locally so Stage 3B stays strictly
// scoped to dwm_timing*.go without editing api_windows.go.
var (
	procQueryPerformanceCounter = kernel32.NewProc("QueryPerformanceCounter")

	qpfOnce  sync.Once
	qpfValue uint64
	qpfOK    bool

	qpcFindOnce sync.Once
	qpcFindErr  error

	dwmFindOnce sync.Once
	dwmFindErr  error
)

// QueryQPCFrequency returns the cached QueryPerformanceFrequency value in ticks
// per second.
func QueryQPCFrequency() (uint64, bool) {
	qpfOnce.Do(func() {
		if procQueryPerformanceFrequency.Find() != nil {
			return
		}
		var freq int64
		r, _, _ := syscall.SyscallN(procQueryPerformanceFrequency.Addr(), uintptr(unsafe.Pointer(&freq)))
		if r != 0 && freq > 0 {
			qpfValue = uint64(freq)
			qpfOK = true
		}
	})
	return qpfValue, qpfOK
}

// QueryQPC samples Windows QueryPerformanceCounter and rejects non-positive
// readings.
func QueryQPC() (int64, bool) {
	qpcFindOnce.Do(func() {
		qpcFindErr = procQueryPerformanceCounter.Find()
	})
	if qpcFindErr != nil {
		return 0, false
	}
	var count int64
	r, _, _ := syscall.SyscallN(procQueryPerformanceCounter.Addr(), uintptr(unsafe.Pointer(&count)))
	if r == 0 || count <= 0 {
		return 0, false
	}
	return count, true
}

// QueryDWMTiming queries DwmGetCompositionTimingInfo and parses both the
// refresh interval and qpcVBlank timestamp into a read-only DWMTiming snapshot.
func QueryDWMTiming() (DWMTiming, bool) {
	dwmFindOnce.Do(func() {
		dwmFindErr = procDwmGetCompositionTimingInfo.Find()
	})
	if dwmFindErr != nil {
		return DWMTiming{}, false
	}
	var q dwmTimingQuery
	initDWMTimingBuffer(&q.buf)
	r, _, _ := syscall.SyscallN(procDwmGetCompositionTimingInfo.Addr(), 0, uintptr(unsafe.Pointer(&q.buf[0])))
	if int32(r) < 0 {
		return DWMTiming{}, false
	}
	freq, _ := QueryQPCFrequency()
	return parseDWMTimingSnapshot(&q.buf, freq)
}

// NewSystemQPCClock returns a QPCClock backed by time.Now, QueryQPC, and
// QueryQPCFrequency.
func NewSystemQPCClock() *QPCClock {
	return NewQPCClock(time.Now, QueryQPC, QueryQPCFrequency)
}
