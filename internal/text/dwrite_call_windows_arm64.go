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
	fn               uintptr     // 0
	this             uintptr     // 8
	glyphRun         *dwGlyphRun // 16
	transform        *dwMatrix   // 24
	renderingMode    uintptr     // 32
	measuringMode    uintptr     // 40
	gridFitMode      uintptr     // 48
	antialiasMode    uintptr     // 56
	baselineOriginX  float32     // 64
	baselineOriginY  float32     // 68
	glyphRunAnalysis *uintptr    // 72
}

// Compile-time assertions locking field offsets to dwrite_call_windows_arm64.s.
var (
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.fn)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.this)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.glyphRun)-16]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.transform)-24]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.renderingMode)-32]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.measuringMode)-40]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.gridFitMode)-48]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.antialiasMode)-56]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.baselineOriginX)-64]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.baselineOriginY)-68]
	_ = [1]struct{}{}[unsafe.Offsetof(dwCreateAnalysisArgs{}.glyphRunAnalysis)-72]
	_ = [1]struct{}{}[unsafe.Sizeof(dwCreateAnalysisArgs{})-80]
)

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
	args := dwCreateAnalysisArgs{
		fn:               fn,
		this:             factory2,
		glyphRun:         glyphRun,
		transform:        transform,
		renderingMode:    uintptr(renderingMode),
		measuringMode:    uintptr(measuringMode),
		gridFitMode:      uintptr(gridFitMode),
		antialiasMode:    uintptr(antialiasMode),
		baselineOriginX:  originX,
		baselineOriginY:  originY,
		glyphRunAnalysis: &analysis,
	}
	tramp := dwCreateAnalysisAddr()
	hr, _, _ := syscall.SyscallN(tramp, uintptr(unsafe.Pointer(&args)))
	runtime.KeepAlive(&args)
	runtime.KeepAlive(glyphRun)
	runtime.KeepAlive(transform)
	runtime.KeepAlive(&analysis)
	return analysis, int32(hr)
}
