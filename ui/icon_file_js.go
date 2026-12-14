//go:build js && wasm

package ui

import (
	"context"
	"fmt"
)

func svgFileUnsupported() bool { return true }

func readSVGFileBytes(_ context.Context, path string) ([]byte, error) {
	return nil, fmt.Errorf("ui: IconFromSVGFile(%q): %w", path, ErrUnsupported)
}
