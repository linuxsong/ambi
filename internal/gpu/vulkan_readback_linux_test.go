//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func openCountingVulkanContext(tb testing.TB, maxInFlight int) (*Context, *vulkannative.Device, *countingTrackedDevice) {
	tb.Helper()
	dev, rep, err := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
		MaxInFlight:             maxInFlight,
		SuppressDiagnosticPrint: true,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			tb.Fatalf("AMBI_REQUIRE_VULKAN=1, but vulkannative.OpenWithOptions failed: %v", err)
		}
		tb.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("vulkannative.OpenWithOptions(MaxInFlight=%d): %v", maxInFlight, err)
	}
	if rep == nil || dev.MaxInFlight() != maxInFlight {
		dev.Close()
		tb.Fatalf("unexpected report/MaxInFlight: rep=%+v maxInFlight=%d", rep, dev.MaxInFlight())
	}
	wrapped := newCountingTrackedDevice(dev)
	c, err := newContext(wrapped, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("newContext(vulkan): %v", err)
	}
	tb.Cleanup(func() {
		if devErr := c.DeviceError(); devErr != nil {
			tb.Errorf("vulkan device error: %v", devErr)
		}
		c.Close()
		snap := wrapped.balance.snapshot()
		if snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 || snap.liveEncoders != 0 || snap.liveCmdBuffers != 0 {
			tb.Errorf("vulkan leaked resources after Context.Close: %+v", snap)
		}
		if os.Getenv("AMBI_VK_VALIDATION") == "1" {
			enabled, syncValEnabled, errs, warns, detail := dev.ValidationSummary()
			if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
				tb.Errorf("vulkan validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s",
					enabled, syncValEnabled, errs, warns, detail)
			}
		}
	})
	return c, dev, wrapped
}

func submitVulkanContinuousFrame(t *testing.T, c *Context, view webgpu.TextureView, width, height int, sc *scene.Scene) {
	t.Helper()
	if err := c.prepare(sc, nil, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

func readVulkanTextureSync(t *testing.T, c *Context, tex webgpu.Texture, width, height int) *image.RGBA {
	t.Helper()
	stride := readbackStride(width)
	bufSize := uint64(stride * height)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "winTex verify staging",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bufSize,
	})
	if buf == 0 {
		t.Fatalf("CreateBuffer failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseBuffer(buf)

	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{
			Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(height)},
			Buffer: buf,
		},
		webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1})
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit winTex copy: %v", err)
	}

	var img *image.RGBA
	var mapErr error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		if err != nil {
			mapErr = err
			return
		}
		img, mapErr = copyReadbackRGBA(data, width, height, stride, webgpu.TextureFormatRGBA8Unorm)
	})
	if mapErr != nil {
		t.Fatalf("winTex MapRead: %v", mapErr)
	}
	return img
}

func TestVulkanReadbackDeterministicStressMultiSlot(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		for _, tc := range []struct {
			name   string
			format webgpu.TextureFormat
		}{
			{"RGBA8Unorm", webgpu.TextureFormatRGBA8Unorm},
			{"BGRA8Unorm", webgpu.TextureFormatBGRA8Unorm},
		} {
			t.Run(fmt.Sprintf("K=%d_%s", k, tc.name), func(t *testing.T) {
				c, dev, wrapped := openCountingVulkanContext(t, k)
				if c.slotCount != k {
					t.Fatalf("slotCount = %d, want %d", c.slotCount, k)
				}
				runReadbackDeterministicStress(t, readbackStressConfig{
					ctx:            c,
					counter:        &wrapped.balance,
					format:         tc.format,
					capacity:       4,
					maxPooled:      2,
					totalTicks:     56,
					compareSyncRef: true,
				})
				if dev.CompletedSeq() != dev.LastSubmittedSeq() {
					t.Fatalf("K=%d completed=%d != submitted=%d after stress drain", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
				}
			})
		}
	}
}

func TestVulkanReadbackSharedContextInterleavedAndWakeupDrain(t *testing.T) {
	const width, height = 128, 96
	c, dev, wrapped := openCountingVulkanContext(t, 3)

	winTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "shared regular target",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: width, Height: height, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if winTex == 0 {
		t.Fatalf("CreateTexture failed: %v", c.DeviceError())
	}
	winView := c.draw.CreateTextureView(winTex)
	if winView == 0 {
		c.draw.ReleaseTexture(winTex)
		t.Fatalf("CreateTextureView failed: %v", c.DeviceError())
	}
	defer func() {
		c.draw.WaitIdle()
		c.draw.ReleaseTextureView(winView)
		c.draw.ReleaseTexture(winTex)
	}()

	baseSnap := wrapped.balance.snapshot()
	q, err := c.NewReadbackQueue(ReadbackOptions{
		Capacity:         4,
		MaxPooledTargets: 2,
		Format:           webgpu.TextureFormatRGBA8Unorm,
	})
	if err != nil {
		t.Fatalf("NewReadbackQueue: %v", err)
	}
	if q.DeviceEpoch() != dev.Epoch() {
		t.Fatalf("DeviceEpoch = %d, want %d", q.DeviceEpoch(), dev.Epoch())
	}
	if !q.AsyncPolling() || q.Wakeup() == nil || c.ReadbackWakeup() == nil {
		t.Fatal("expected AsyncPolling() and non-nil Wakeup channels on native Vulkan")
	}

	refCtx, _, _ := openCountingVulkanContext(t, 1)

	type shotRecord struct {
		res    ReadbackResult
		digest [32]byte
	}
	var got []shotRecord
	var expectedSeqs []uint64

	for frame := 1; frame <= 18; frame++ {
		sc := buildTransparentStressScene(frame, width, height)
		submitVulkanContinuousFrame(t, c, winView, width, height, sc)
		if frame%2 == 0 {
			seq, enqErr := q.Enqueue(sc, nil, uint64(frame), func(res ReadbackResult) {
				var digest [32]byte
				if res.Image != nil {
					digest = sha256.Sum256(res.Image.Pix)
				}
				got = append(got, shotRecord{res: res, digest: digest})
			})
			if enqErr != nil {
				t.Fatalf("frame %d Enqueue: %v", frame, enqErr)
			}
			expectedSeqs = append(expectedSeqs, seq)
		}
		if frame%3 == 0 {
			c.PollReadbacks()
		}
		if frame%6 == 0 {
			gotWin := readVulkanTextureSync(t, c, winTex, width, height)
			wantWin, refErr := refCtx.RenderImage(sc, nil)
			if refErr != nil {
				t.Fatalf("ref RenderImage(frame=%d): %v", frame, refErr)
			}
			if !bytes.Equal(gotWin.Pix, wantWin.Pix) {
				t.Fatalf("regular target winTex frame %d differs from independent reference", frame)
			}
		}
	}

	// Drain remaining readbacks via Context.ReadbackWakeup + PollReadbacks without new frames.
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for q.Pending() > 0 {
		if c.PollReadbacks() > 0 {
			continue
		}
		select {
		case <-c.ReadbackWakeup():
		case <-deadline.C:
			t.Fatalf("timed out waiting for Vulkan Wakeup with %d pending readbacks", q.Pending())
		}
	}

	if len(got) != len(expectedSeqs) {
		t.Fatalf("delivered %d shots, want %d", len(got), len(expectedSeqs))
	}
	for i, wantSeq := range expectedSeqs {
		r := got[i]
		if r.res.Sequence != wantSeq || r.res.Outcome != ReadbackCompleted || r.res.Err != nil || r.res.Image == nil {
			t.Fatalf("shot[%d] = %+v, want completed seq %d", i, r.res, wantSeq)
		}
		if sha256.Sum256(r.res.Image.Pix) != r.digest {
			t.Fatalf("shot[%d] (seq=%d) mutated after reuse", i, wantSeq)
		}
	}

	q.Close()
	afterClose := wrapped.balance.snapshot()
	if afterClose.readbackLiveBuffers != baseSnap.readbackLiveBuffers ||
		afterClose.readbackLiveTextures != baseSnap.readbackLiveTextures ||
		afterClose.readbackLiveViews != baseSnap.readbackLiveViews {
		t.Fatalf("readback resources leaked on Vulkan: after=%+v base=%+v", afterClose, baseSnap)
	}
}

type lossInjectingVulkanDevice struct {
	*countingTrackedDevice
	lost atomic.Bool
}

func (d *lossInjectingVulkanDevice) DeviceLost() bool {
	return d.lost.Load() || d.countingTrackedDevice.DeviceLost()
}

func (d *lossInjectingVulkanDevice) Fault() error {
	if d.lost.Load() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("injected vulkan device loss"))
	}
	return d.countingTrackedDevice.Fault()
}

func TestVulkanReadbackDeviceLossDrainZeroLeak(t *testing.T) {
	dev, _, err := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
		MaxInFlight:             3,
		SuppressDiagnosticPrint: true,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("AMBI_REQUIRE_VULKAN=1, but vulkannative.OpenWithOptions failed: %v", err)
		}
		t.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	wrapped := &lossInjectingVulkanDevice{countingTrackedDevice: newCountingTrackedDevice(dev)}
	c, err := newContext(wrapped, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("newContext: %v", err)
	}
	q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 3})
	if err != nil {
		c.Close()
		t.Fatalf("NewReadbackQueue: %v", err)
	}

	var results []ReadbackResult
	for i := range 3 {
		if _, err := q.Enqueue(buildTransparentStressScene(i+1, 64, 64), nil, uint64(i+1), func(r ReadbackResult) {
			results = append(results, r)
		}); err != nil {
			t.Fatalf("Enqueue %d: %v", i+1, err)
		}
	}
	q.Cancel(2)
	wrapped.lost.Store(true)

	q.Drain()
	if len(results) != 3 {
		t.Fatalf("delivered %d results after device loss, want 3", len(results))
	}
	if results[0].Sequence != 1 || results[1].Sequence != 2 || results[2].Sequence != 3 {
		t.Fatalf("out-of-order sequences after device loss: %+v", results)
	}
	if results[1].Outcome != ReadbackCanceled || !errors.Is(results[1].Err, ErrReadbackCanceled) {
		t.Fatalf("seq 2 outcome = %+v, want ReadbackCanceled", results[1])
	}
	for _, idx := range []int{0, 2} {
		if st, ok := webgpu.StageOf(results[idx].Err); results[idx].Outcome != ReadbackFailed || !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("results[%d] = %+v (stage=%v,%v), want StageDeviceLost", idx, results[idx], st, ok)
		}
	}

	q.Close()
	c.Close()
	if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 || snap.liveEncoders != 0 || snap.liveCmdBuffers != 0 {
		t.Fatalf("leaked Vulkan resources after device loss + Close: %+v", snap)
	}
	if os.Getenv("AMBI_VK_VALIDATION") == "1" {
		enabled, syncValEnabled, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
			t.Fatalf("validation errors after simulated loss drain: enabled=%v syncVal=%v errs=%d warns=%d detail=%s",
				enabled, syncValEnabled, errs, warns, detail)
		}
	}
}

func BenchmarkVulkanReadbackSustained(b *testing.B) {
	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			c, _, _ := openCountingVulkanContext(b, k)
			q, err := c.NewReadbackQueue(ReadbackOptions{
				Capacity:         k,
				MaxPooledTargets: k,
				Format:           webgpu.TextureFormatRGBA8Unorm,
			})
			if err != nil {
				b.Fatalf("NewReadbackQueue: %v", err)
			}
			defer q.Close()
			sc := buildTransparentStressScene(1, 128, 96)
			b.ResetTimer()
			for i := range b.N {
				for q.Pending() >= q.Capacity() {
					if c.PollReadbacks() == 0 {
						<-c.ReadbackWakeup()
					}
				}
				if _, err := q.Enqueue(sc, nil, uint64(i+1), func(ReadbackResult) {}); err != nil {
					b.Fatalf("Enqueue: %v", err)
				}
				c.PollReadbacks()
			}
			q.Drain()
		})
	}
}
