//go:build js && wasm

package ui

import (
	"fmt"
	"os"
)

func imageFileUnsupported() bool { return true }

func openImageFile(path string) (*os.File, error) {
	return nil, fmt.Errorf("ui: ImageFile(%q): %w", path, ErrUnsupported)
}

func statAndOpenImageFile(path string) (*os.File, error) {
	return nil, fmt.Errorf("ui: ImageFile(%q): %w", path, ErrUnsupported)
}
