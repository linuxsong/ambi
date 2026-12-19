//go:build windows && arm64

package text

import (
	"runtime"
	"syscall"
	"unsafe"
)

// dwCreateAnalysisArgs packs the target method pointer and all 10 arguments of
// IDWriteFactory2::CreateGlyphRunAnalysis for the ARM64 trampoline. Field
// offsets must stay in sync with dwrite_call_windows_arm64.s.
type dwCreateAnalysisArgs struct {
	fn               uintptr // 0
	this             uintptr // 8
	glyphRun         uintptr // 16
	transform        uintptr // 24
	renderingMode    uintptr // 32
	measuringMode    uintptr // 40
	gridFitMode      uintptr // 48
	antialiasMode    uintptr // 56
	baselineOriginX  float32 // 64
	baselineOriginY  float32 // 68
	glyphRunAnalysis uintptr // 72
}

// dwCreateAnalysisAddr returns the native address of dwCreateAnalysisCall,
// which loads X0..X7 and S0/S1 on g0 before invoking the COM method.
func dwCreateAnalysisAddr() uintptr

func dwCreateGlyphRunAnalysis(
	factory2 uintptr,
	glyphRun *dwGlyphRun,
	transform *dwMatrix,
	renderingMode, measuringMode, gridFitMode, antialiasMode uint32,
	originX, originY float32,
) (uintptr, int32) {
	vtable := *(*uintptr)(nativePtr(factory2))
	fn := *(*uintptr)(nativePtr(vtable + uintptr(dwSlotFactory2CreateGlyphRunAnalysis)*unsafe.Sizeof(uintptr(0))))
	var analysis uintptr
	var tx uintptr
	if transform != nil {
		tx = uintptr(unsafe.Pointer(transform))
	}
	args := dwCreateAnalysisArgs{
		fn:               fn,
		this:             factory2,
		glyphRun:         uintptr(unsafe.Pointer(glyphRun)),
		transform:        tx,
		renderingMode:    uintptr(renderingMode),
		measuringMode:    uintptr(measuringMode),
		gridFitMode:      uintptr(gridFitMode),
		antialiasMode:    uintptr(antialiasMode),
		baselineOriginX:  originX,
		baselineOriginY:  originY,
		glyphRunAnalysis: uintptr(unsafe.Pointer(&analysis)),
	}
	hr, _, _ := syscall.SyscallN(dwCreateAnalysisAddr(), uintptr(unsafe.Pointer(&args)))
	runtime.KeepAlive(&args)
	runtime.KeepAlive(glyphRun)
	runtime.KeepAlive(transform)
	runtime.KeepAlive(&analysis)
	return analysis, int32(hr)
}
