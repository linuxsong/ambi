//go:build windows && amd64

package text

import (
	"math"
	"runtime"
	"unsafe"
)

func dwCreateGlyphRunAnalysis(
	factory2 uintptr,
	glyphRun *dwGlyphRun,
	transform *dwMatrix,
	renderingMode, measuringMode, gridFitMode, antialiasMode uint32,
	originX, originY float32,
) (uintptr, int32) {
	var analysis uintptr
	// On Win64 AMD64, baselineOriginX and baselineOriginY occupy stack argument
	// slots beyond the four register slots, passed as IEEE-754 float32 bits.
	// Keep unsafe.Pointer conversions directly in the comCall argument list.
	hr := comCall(
		factory2,
		dwSlotFactory2CreateGlyphRunAnalysis,
		uintptr(unsafe.Pointer(glyphRun)),
		uintptr(unsafe.Pointer(transform)),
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
