//go:build windows && amd64

package win32

import "github.com/linuxsong/ambi/internal/platform/win32/internal/uiaabitest"

func uiaCallElemFromPointVtbl(froot uintptr, x, y float64, out *uintptr) uint32 {
	return uiaabitest.CallElemFromPtPoisoned(uiaVtblMethod(froot, uiaProviderElemFromPt), froot, x, y, out)
}
