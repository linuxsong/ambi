//go:build darwin && arm64 && !ios

package gpu

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openNativeTestDevice(tb testing.TB) webgpu.RenderDevice {
	tb.Helper()
	dev, err := metalnative.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, metalnative.ErrUnsupported) {
		skipOrRequireGPU(tb, fmt.Errorf("no Metal adapter: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	return dev
}
