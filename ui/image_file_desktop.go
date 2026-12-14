//go:build !js || !wasm

package ui

import (
	"fmt"
	"io/fs"
	"os"
)

func imageFileUnsupported() bool { return false }

func statAndOpenImageFile(path string) (*os.File, error) {
	// Reject special files before Open. Nonblocking open on Unix
	// protects against a regular path being replaced by a pipe.
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("ui: image file %q: %w", path, fs.ErrInvalid)
	}
	return openImageFile(path)
}
