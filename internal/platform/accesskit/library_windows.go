package accesskit

import (
	"syscall"
	"unsafe"
)

func openLibrary(path string) (uintptr, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// Search the DLL's own directory and System32 for dependencies.
	const searchDLLLoadDir, searchSystem32 = 0x00000100, 0x00000800
	loadLibraryEx := syscall.NewLazyDLL("kernel32.dll").NewProc("LoadLibraryExW")
	handle, _, err := loadLibraryEx.Call(uintptr(unsafe.Pointer(name)), 0, searchDLLLoadDir|searchSystem32)
	if handle == 0 {
		return 0, err
	}
	return handle, nil
}

func librarySymbol(handle uintptr, name string) (uintptr, error) {
	return syscall.GetProcAddress(syscall.Handle(handle), name)
}

func closeLibrary(handle uintptr) { syscall.FreeLibrary(syscall.Handle(handle)) }
