//go:build windows && arm64

package win32

import (
	"runtime"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform/win32/internal/uiaabitest"
)

func uiaCallElemFromPointVtbl(froot uintptr, x, y float64, out *uintptr) uint32 {
	before := makeARM64Sentinels()
	var after uiaabitest.SentinelState
	var pinner runtime.Pinner
	pinner.Pin(out)
	defer pinner.Unpin()
	return uiaabitest.CallWithSentinels(
		uiaVtblMethod(froot, uiaProviderElemFromPt),
		froot, uintptr(unsafe.Pointer(out)), 0, 0, 0, x, y, &before, &after,
	)
}
