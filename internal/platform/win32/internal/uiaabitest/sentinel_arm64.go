//go:build windows && arm64

package uiaabitest

import (
	"runtime"
	"syscall"
	"unsafe"
)

// SentinelState captures ARM64 callee-saved GPRs (R19..R28) and SIMD registers
// (D8..D15) immediately across a COM callback invocation. R18 (Windows TEB) is
// never touched.
type SentinelState struct {
	GPR [10]uint64 // R19..R28 (0..72)
	FPR [8]uint64  // D8..D15  (80..136)
}

type arm64CallArgs struct {
	fn     uintptr        // 0
	r0     uintptr        // 8
	r1     uintptr        // 16
	r2     uintptr        // 24
	r3     uintptr        // 32
	r4     uintptr        // 40
	f0     float64        // 48
	f1     float64        // 56
	before *SentinelState // 64
	after  *SentinelState // 72
}

var (
	_ = [1]struct{}{}[unsafe.Offsetof(SentinelState{}.GPR)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(SentinelState{}.FPR)-80]
	_ = [1]struct{}{}[unsafe.Sizeof(SentinelState{})-144]

	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.fn)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.r0)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.r1)-16]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.r2)-24]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.r3)-32]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.r4)-40]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.f0)-48]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.f1)-56]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.before)-64]
	_ = [1]struct{}{}[unsafe.Offsetof(arm64CallArgs{}.after)-72]
	_ = [1]struct{}{}[unsafe.Sizeof(arm64CallArgs{})-80]
)

func callWithSentinelsAddr() uintptr

// CallWithSentinels invokes fn on g0 with R0..R4 and D0/D1 populated, loading
// before into R19..R28 and D8..D15 prior to BL and capturing them into after
// immediately on return using small-offset STP/FSTPD instructions.
func CallWithSentinels(fn, r0, r1, r2, r3, r4 uintptr, f0, f1 float64, before, after *SentinelState) uint32 {
	if before == nil || after == nil {
		panic("uiaabitest: nil sentinel state")
	}
	args := &arm64CallArgs{
		fn:     fn,
		r0:     r0,
		r1:     r1,
		r2:     r2,
		r3:     r3,
		r4:     r4,
		f0:     f0,
		f1:     f1,
		before: before,
		after:  after,
	}
	// Pin args, before, and after on the Go heap so stack growth inside the
	// reentrant Go callback can never relocate them across BL.
	var pinner runtime.Pinner
	pinner.Pin(args)
	pinner.Pin(before)
	pinner.Pin(after)
	defer pinner.Unpin()

	r, _, _ := syscall.SyscallN(callWithSentinelsAddr(), uintptr(unsafe.Pointer(args)))
	runtime.KeepAlive(args)
	return uint32(r)
}
