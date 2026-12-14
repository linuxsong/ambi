package wgpunative

import "golang.org/x/sys/windows"

// openLibrary loads the DLL at the absolute path. Its dependencies are looked
// up in the DLL's own directory and the system directories only, never in the
// current directory or PATH.
func openLibrary(path string) (uintptr, error) {
	h, err := windows.LoadLibraryEx(path, 0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
	return uintptr(h), err
}

// librarySymbol returns the address of an exported function.
func librarySymbol(handle uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(handle), name)
}

func closeLibrary(handle uintptr) { windows.FreeLibrary(windows.Handle(handle)) }
