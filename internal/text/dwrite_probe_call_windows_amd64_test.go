//go:build windows && dwrite_probe && amd64

package text

import (
	"math"
	"runtime"
	"unsafe"
)

func probeCreateGlyphRunAnalysis(
	factory2 uintptr,
	glyphRun *dwGlyphRun,
	transform *dwMatrix,
	renderingMode, measuringMode, gridFitMode, antialiasMode uint32,
	originX, originY float32,
) (uintptr, int32) {
	var analysis uintptr
	var tx uintptr
	if transform != nil {
		tx = uintptr(unsafe.Pointer(transform))
	}
	// On Win64 AMD64, baselineOriginX and baselineOriginY are arguments 7 and 8
	// (beyond the 4 register slots), so they are passed in the stack argument
	// slots as IEEE-754 float32 bit patterns.
	hr := probeComCall(
		factory2,
		dwSlotFactory2CreateGlyphRunAnalysis,
		uintptr(unsafe.Pointer(glyphRun)),
		tx,
		uintptr(renderingMode),
		uintptr(measuringMode),
		uintptr(gridFitMode),
		uintptr(antialiasMode),
		uintptr(math.Float32bits(originX)),
		uintptr(math.Float32bits(originY)),
		uintptr(unsafe.Pointer(&analysis)),
	)
	runtime.KeepAlive(glyphRun)
	runtime.KeepAlive(transform)
	runtime.KeepAlive(&analysis)
	return analysis, int32(hr)
}
