//go:build !wasm && !android && !ios

package gpu

import (
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openCountingWGPURenderContext(t *testing.T) (*Context, *countingRenderDevice) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	dev := openWGPU(t)
	wrapped := &countingRenderDevice{RenderDevice: dev}
	c, err := newContext(wrapped, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if devErr := c.DeviceError(); devErr != nil {
			t.Errorf("wgpu device error: %v", devErr)
		}
		c.Close()
		snap := wrapped.balance.snapshot()
		if snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 || snap.liveEncoders != 0 || snap.liveCmdBuffers != 0 {
			t.Errorf("wgpu leaked resources after Context.Close: %+v", snap)
		}
	})
	return c, wrapped
}

func TestReadbackDeterministicStressWGPU(t *testing.T) {
	requireWGPUBackend(t)
	for _, tc := range []struct {
		name   string
		format webgpu.TextureFormat
	}{
		{"RGBA8Unorm", webgpu.TextureFormatRGBA8Unorm},
		{"BGRA8Unorm", webgpu.TextureFormatBGRA8Unorm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, wrapped := openCountingWGPURenderContext(t)
			runReadbackDeterministicStress(t, readbackStressConfig{
				ctx:            c,
				counter:        &wrapped.balance,
				format:         tc.format,
				capacity:       4,
				maxPooled:      2,
				totalTicks:     56,
				compareSyncRef: true,
			})
		})
	}
}
