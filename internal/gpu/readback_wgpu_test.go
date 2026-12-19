//go:build !wasm && !android && !ios

package gpu

import (
	"errors"
	"fmt"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
)

func openCountingWGPURenderContext(t *testing.T) (*Context, *countingRenderDevice) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable (run scripts/fetch-wgpu.sh): %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
	dev, err := wgpunative.Open(lib, nil)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrRequireGPU(t, fmt.Errorf("no GPU adapter: %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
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
