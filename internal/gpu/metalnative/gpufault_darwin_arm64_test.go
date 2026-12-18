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

func TestMetalFaultMultiSlotOpenAndReadback(t *testing.T) {
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	// One-shot device fault with MaxInFlight=3 must cleanly abort open without leaking,
	// and subsequent MaxInFlight=4 open + ReadbackQueue Drain must succeed cleanly.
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

	rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 4, Backpressure: BackpressureReject})
	defer rq.Close()

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(tex)
	defer dev.ReleaseTextureView(view)
	defer dev.ReleaseTexture(tex)

	var delivered int
	for frame := uint64(1); frame <= 4; frame++ {
		tk, err := rq.Begin(frame, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, func(res ReadbackResult) {
			delivered++
			if res.Err != nil {
				t.Errorf("frame %d readback failed: %v", res.FrameID, res.Err)
			}
		})
		if err != nil {
			t.Fatalf("Begin frame %d: %v", frame, err)
		}
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: 0.25 * float64(frame), Alpha: 1},
			},
		})
		dev.EndRenderPass(rp)
		dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: tk.Buffer(), Layout: webgpu.TextureDataLayout{BytesPerRow: tk.BytesPerRow(), RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)
		rq.Commit(tk, dev.LastSubmittedSeq())
	}
	rq.Drain()
	if delivered != 4 {
		t.Fatalf("delivered = %d, want 4", delivered)
	}
}
