//go:build windows || (linux && !android)

package text

import "unsafe"

// nativePtr converts a C/COM-allocated address received as uintptr to unsafe.Pointer.
func nativePtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}
