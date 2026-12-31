//go:build windows && (amd64 || arm64)

package gpu

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openNativeTestDevice(tb testing.TB) webgpu.RenderDevice {
	tb.Helper()
	dev, err := d3d11native.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
		skipOrRequireGPU(tb, fmt.Errorf("no D3D11 adapter: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	return dev
}
