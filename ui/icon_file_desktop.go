//go:build !js || !wasm

package ui

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/linuxsong/ambi/internal/svg"
)

func svgFileUnsupported() bool { return false }

func readSVGFileBytes(ctx context.Context, path string) ([]byte, error) {
	f, err := statAndOpenImageFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("ui: SVG file %q: %w", path, fs.ErrInvalid)
	}
	if info.Size() > int64(svg.DefaultMaxBytes) {
		return nil, fmt.Errorf("ui: SVG file %q (%d bytes): %w", path, info.Size(), svg.ErrTooLarge)
	}
	return readBoundedSVG(ctx, f)
}
