//go:build !windows && !wasm && !android && !ios

package wgpunative

import "github.com/ebitengine/purego"

// openLibrary opens the shared library at the absolute path.
func openLibrary(path string) (uintptr, error) {
	return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
}

// librarySymbol returns the address of an exported function.
func librarySymbol(handle uintptr, name string) (uintptr, error) {
	return purego.Dlsym(handle, name)
}

func closeLibrary(handle uintptr) { purego.Dlclose(handle) }
