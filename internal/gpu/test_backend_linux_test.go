//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openNativeTestDevice(tb testing.TB) webgpu.RenderDevice {
	tb.Helper()
	return openVulkanTestDeviceWith(
		tb,
		vulkannative.Available,
		func() (webgpu.RenderDevice, error) { return vulkannative.Open() },
		func(err error) bool {
			return errors.Is(err, vulkannative.ErrUnsupported) || isVulkanUnavailableError(err)
		},
	)
}
