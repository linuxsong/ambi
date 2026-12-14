//go:build windows && amd64

package win32

import (
	"math"
)

func dmZoomToRect(vp comObject, left, top, right, bottom float32, animate bool) uint32 {
	var anim uintptr
	if animate {
		anim = 1
	}
	return vp.call(
		dmViewportZoomToRect,
		uintptr(math.Float32bits(left)),
		uintptr(math.Float32bits(top)),
		uintptr(math.Float32bits(right)),
		uintptr(math.Float32bits(bottom)),
		anim,
	)
}
