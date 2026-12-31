//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openNativeTestDevice(tb testing.TB) webgpu.RenderDevice {
	tb.Helper()
	dev, err := vulkannative.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		skipOrRequireGPU(tb, fmt.Errorf("no Vulkan adapter: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	return dev
}
