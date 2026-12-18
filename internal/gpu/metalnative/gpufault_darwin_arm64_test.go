//go:build darwin && arm64 && !ios && ambi_gpufault

package metalnative

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestMetalFaultOpenStages(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	webgpu.SetFaultForTest("instance:1")
	dev, rep, err := OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("instance fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageLibrary {
		t.Fatalf("instance stage = (%v, %v), want StageLibrary (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("instance fault must not match ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageLibrary {
		t.Fatalf("instance fault report = %+v", rep)
	}

	webgpu.SetFaultForTest("adapter:1")
	dev, rep, err = OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("adapter fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter {
		t.Fatalf("adapter stage = (%v, %v), want StageAdapter (err=%v)", stage, ok, err)
	}
	if !errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("adapter fault must match ErrNoAdapter: %v", err)
	}

	webgpu.SetFaultForTest("device")
	dev, rep, err = OpenWithOptions(OpenOptions{})
	if dev != nil || err == nil {
		t.Fatalf("device fault: dev=%v err=%v", dev, err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice {
		t.Fatalf("device stage = (%v, %v), want StageDevice (err=%v)", stage, ok, err)
	}
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Fatalf("device fault must NOT wrap ErrNoAdapter: %v", err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageDevice || len(rep.Candidates) == 0 {
		t.Fatalf("device fault report = %+v", rep)
	}
}

func TestMetalFaultMultiSlotOpenAndSubmit(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	// One-shot device fault with MaxInFlight=3 must cleanly abort open without leaking,
	// and subsequent MaxInFlight=4 open + multi-slot Submit/MapRead/WaitIdle must succeed cleanly.
	webgpu.SetFaultForTest("device:1")
	devFail, repFail, err := OpenWithOptions(OpenOptions{MaxInFlight: 3})
	if devFail != nil || err == nil {
		t.Fatalf("expected one-shot device fault on MaxInFlight=3: dev=%v err=%v", devFail, err)
	}
	if repFail == nil || repFail.MaxInFlight != 3 || repFail.ErrorStage != webgpu.StageDevice {
		t.Fatalf("unexpected fault report: %+v", repFail)
	}

	dev, rep, err := OpenWithOptions(OpenOptions{MaxInFlight: 4})
	if err != nil || rep == nil || dev.MaxInFlight() != 4 {
		t.Fatalf("recovery open MaxInFlight=4 failed: dev=%v rep=%+v err=%v", dev, rep, err)
	}
	defer dev.Close()

	const slots = 4
	const bpr = 256
	texs := make([]webgpu.Texture, slots)
	views := make([]webgpu.TextureView, slots)
	bufs := make([]webgpu.Buffer, slots)
	for i := range slots {
		texs[i] = dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		views[i] = dev.CreateTextureView(texs[i])
		bufs[i] = dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * bpr,
		})
	}
	defer func() {
		for i := range slots {
			dev.ReleaseBuffer(bufs[i])
			dev.ReleaseTextureView(views[i])
			dev.ReleaseTexture(texs[i])
		}
	}()

	for i := range slots {
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: views[i], LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: float64(i+1) * 0.2, Alpha: 1},
			},
		})
		dev.EndRenderPass(rp)
		dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: texs[i]},
			webgpu.BufferCopy{Buffer: bufs[i], Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)
	}
	dev.WaitIdle()
	if dev.Fault() != nil || dev.CompletedSeq() != slots {
		t.Fatalf("post-recovery multi-slot fault=%v completed=%d, want nil and %d", dev.Fault(), dev.CompletedSeq(), slots)
	}

	for i := range slots {
		wantR := uint8(float64(i+1)*0.2*255.0 + 0.5)
		dev.MapRead(bufs[i], 0, 4*bpr, func(data []byte, mapErr error) {
			if mapErr != nil {
				t.Fatalf("slot %d MapRead failed: %v", i, mapErr)
			}
			if d := int(data[0]) - int(wantR); d < -1 || d > 1 || data[3] != 255 {
				t.Fatalf("slot %d pixel[0..3] = %v, want R~%d A=255", i, data[:4], wantR)
			}
		})
	}
}
