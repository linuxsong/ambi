//go:build windows && arm64

package win32

import (
	"math"
	"syscall"
	"unsafe"
)

// dmZoomToRectAddr returns the native code address of dmZoomToRectCall,
// which rearranges arguments into AAPCS64 float and integer registers on g0.
func dmZoomToRectAddr() uintptr

func dmZoomToRect(vp comObject, left, top, right, bottom float32, animate bool) uint32 {
	vtable := *(*uintptr)(addrPointer(uintptr(vp)))
	fn := *(*uintptr)(addrPointer(vtable + uintptr(dmViewportZoomToRect)*unsafe.Sizeof(uintptr(0))))
	var anim uintptr
	if animate {
		anim = 1
	}
	r, _, _ := syscall.SyscallN(
		dmZoomToRectAddr(),
		fn,
		uintptr(vp),
		uintptr(math.Float32bits(left)),
		uintptr(math.Float32bits(top)),
		uintptr(math.Float32bits(right)),
		uintptr(math.Float32bits(bottom)),
		anim,
	)
	return uint32(r)
}
