//go:build darwin && arm64 && !ios

package metalnative_test

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// TestStandaloneRenderDeviceWithoutWGPU verifies that a caller importing only
// metalnative and webgpu can open a device, run the complete command/readback
// lifecycle, and close cleanly without any wgpu-native dependency.
func TestStandaloneRenderDeviceWithoutWGPU(t *testing.T) {
	dev, err := metalnative.Open()
	if err != nil {
		t.Fatalf("metalnative.Open failed: %v", err)
	}
	defer dev.Close()

	var rd webgpu.RenderDevice = dev
	if info := rd.AdapterInfo(); info.Backend != webgpu.BackendMetal || info.Name == "" {
		t.Fatalf("unexpected AdapterInfo: %+v", info)
	}

	const w, h = 4, 4
	tex := rd.CreateTexture(webgpu.TextureDescriptor{
		Label:  "standalone_rt",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		t.Fatalf("CreateTexture failed: %v", rd.Fault())
	}
	defer rd.ReleaseTexture(tex)

	tv := rd.CreateTextureView(tex)
	defer rd.ReleaseTextureView(tv)

	buf := rd.CreateBuffer(webgpu.BufferDescriptor{
		Label: "standalone_rb",
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  uint64(h) * 256,
	})
	defer rd.ReleaseBuffer(buf)

	enc := rd.CreateCommandEncoder()
	rp := rd.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           tv,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.25, Green: 0.5, Blue: 0.75, Alpha: 1.0},
		},
	})
	rd.EndRenderPass(rp)
	rd.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
	)
	cb := rd.Finish(enc)
	rd.ReleaseCommandEncoder(enc)
	rd.Submit(cb)
	rd.ReleaseCommandBuffer(cb)

	var mapped bool
	rd.MapRead(buf, 0, uint64(h)*256, func(data []byte, err error) {
		mapped = true
		if err != nil {
			t.Fatalf("MapRead failed: %v", err)
		}
		if len(data) != int(h*256) {
			t.Fatalf("len(data) = %d, want %d", len(data), h*256)
		}
		// Check first pixel (~64, 128, 191, 255).
		if data[0] < 63 || data[0] > 65 || data[1] < 127 || data[1] > 129 || data[2] < 190 || data[2] > 192 || data[3] != 255 {
			t.Fatalf("pixel = %v, want ~[64 128 191 255]", data[:4])
		}
	})
	if !mapped {
		t.Fatal("MapRead callback not invoked")
	}
	if rd.Fault() != nil || rd.DeviceLost() {
		t.Fatalf("unexpected fault=%v lost=%v", rd.Fault(), rd.DeviceLost())
	}
}
