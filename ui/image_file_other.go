//go:build !unix && !(js && wasm)

package ui

import "os"

func openImageFile(path string) (*os.File, error) {
	return os.Open(path)
}
