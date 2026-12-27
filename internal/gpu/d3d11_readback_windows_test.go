//go:build windows && (amd64 || arm64)

package gpu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openCountingD3D11Context(t *testing.T, maxInFlight int) (*Context, *d3d11native.Device, *countingTrackedDevice) {
	t.Helper()
	dev, rep, err := d3d11native.OpenWithOptions(d3d11native.OpenOptions{
		MaxInFlight:             maxInFlight,
		SuppressDiagnosticPrint: true,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
			t.Fatalf("D3D11 required but OpenWithOptions(K=%d) failed: %v", maxInFlight, err)
		}
		t.Skipf("D3D11 unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("d3d11native.OpenWithOptions(MaxInFlight=%d): %v", maxInFlight, err)
	}
	if rep == nil || dev.MaxInFlight() != maxInFlight {
		dev.Close()
		t.Fatalf("unexpected D3D11 report/MaxInFlight: rep=%+v got=%d want=%d", rep, dev.MaxInFlight(), maxInFlight)
	}
	wrapped := newCountingTrackedDevice(dev)
	c, err := newContext(wrapped, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("newContext(d3d11): %v", err)
	}
	t.Cleanup(func() {
		if devErr := c.DeviceError(); devErr != nil {
			t.Errorf("d3d11 device error: %v", devErr)
		}
		c.Close()
		snap := wrapped.balance.snapshot()
		if snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 || snap.liveEncoders != 0 || snap.liveCmdBuffers != 0 {
			t.Errorf("d3d11 leaked resources after Context.Close: %+v", snap)
		}
	})
	return c, dev, wrapped
}

func readD3D11TextureSync(t *testing.T, c *Context, tex webgpu.Texture, width, height int) *image.RGBA {
	t.Helper()
	stride := readbackStride(width)
	bufSize := uint64(stride * height)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "d3d11 winTex verify staging",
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

func TestD3D11ReadbackDeterministicStressMultiSlot(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		for _, tc := range []struct {
			name   string
			format webgpu.TextureFormat
		}{
			{"RGBA8Unorm", webgpu.TextureFormatRGBA8Unorm},
			{"BGRA8Unorm", webgpu.TextureFormatBGRA8Unorm},
		} {
			t.Run(fmt.Sprintf("K=%d_%s", k, tc.name), func(t *testing.T) {
				c, dev, wrapped := openCountingD3D11Context(t, k)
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

func TestD3D11ReadbackSharedContextInterleavedAndWakeupDrain(t *testing.T) {
	const width, height = 128, 96
	c, dev, wrapped := openCountingD3D11Context(t, 3)

	winTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "d3d11 shared regular target",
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
		t.Fatal("expected AsyncPolling() and non-nil Wakeup channels on native D3D11")
	}

	refCtx, _, _ := openCountingD3D11Context(t, 1)
	type shotRecord struct {
		res    ReadbackResult
		digest [32]byte
	}
	var got []shotRecord
	var expectedSeqs []uint64

	for frame := 1; frame <= 18; frame++ {
		sc := buildTransparentStressScene(frame, width, height)
		submitD3D11ContinuousFrame(t, c, winView, width, height, sc, nil)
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
			gotWin := readD3D11TextureSync(t, c, winTex, width, height)
			wantWin, refErr := refCtx.RenderImage(sc, nil)
			if refErr != nil {
				t.Fatalf("ref RenderImage(frame=%d): %v", frame, refErr)
			}
			if !bytes.Equal(gotWin.Pix, wantWin.Pix) {
				t.Fatalf("regular target winTex frame %d differs from reference", frame)
			}
		}
	}

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for q.Pending() > 0 {
		if c.PollReadbacks() > 0 {
			continue
		}
		select {
		case <-c.ReadbackWakeup():
		case <-deadline.C:
			t.Fatalf("timed out waiting for D3D11 Wakeup with %d pending readbacks", q.Pending())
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
		t.Fatalf("readback resources leaked on D3D11: after=%+v base=%+v", afterClose, baseSnap)
	}
}

func TestD3D11ReadbackDeviceLossAndCloseDrainZeroLeak(t *testing.T) {
	t.Run("device_loss_delivers_all_pending_and_zero_leaks", func(t *testing.T) {
		dev, _, err := d3d11native.OpenWithOptions(d3d11native.OpenOptions{
			MaxInFlight:             3,
			SuppressDiagnosticPrint: true,
		})
		if err != nil {
			if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
				t.Skipf("D3D11 unavailable: %v", err)
			}
			t.Fatalf("OpenWithOptions: %v", err)
		}
		wrapped := newCountingTrackedDevice(dev)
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
		dev.LoseDevice()
		q.Drain()

		if len(results) != 3 {
			t.Fatalf("delivered %d results after LoseDevice, want 3", len(results))
		}
		if results[0].Sequence != 1 || results[1].Sequence != 2 || results[2].Sequence != 3 {
			t.Fatalf("out-of-order sequences after LoseDevice: %+v", results)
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
			t.Fatalf("leaked D3D11 resources after LoseDevice + Close: %+v", snap)
		}
	})

	t.Run("close_with_in_flight_delivers_deterministic_terminal_and_zero_leaks", func(t *testing.T) {
		c, _, wrapped := openCountingD3D11Context(t, 3)
		baseSnap := wrapped.balance.snapshot()
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4, MaxPooledTargets: 2})
		if err != nil {
			t.Fatalf("NewReadbackQueue: %v", err)
		}
		var warmImg *image.RGBA
		if _, err := q.Enqueue(buildTransparentStressScene(1, 48, 48), nil, 1, func(r ReadbackResult) {
			warmImg = r.Image
		}); err != nil {
			t.Fatal(err)
		}
		q.Drain()
		if warmImg == nil || q.PooledTargets() != 1 {
			t.Fatalf("warmup: img=%v pooled=%d", warmImg != nil, q.PooledTargets())
		}
		warmDigest := sha256.Sum256(warmImg.Pix)

		var closedResults []ReadbackResult
		for i := 2; i <= 4; i++ {
			if _, err := q.Enqueue(buildTransparentStressScene(i, 48, 48), nil, uint64(i), func(r ReadbackResult) {
				closedResults = append(closedResults, r)
			}); err != nil {
				t.Fatalf("Enqueue %d: %v", i, err)
			}
		}
		q.Close()
		q.Close()
		if len(closedResults) != 3 {
			t.Fatalf("delivered %d on Close, want 3", len(closedResults))
		}
		for i, r := range closedResults {
			if r.Sequence != uint64(i+2) || r.Outcome != ReadbackFailed || !errors.Is(r.Err, ErrClosed) {
				t.Fatalf("closedResults[%d] = %+v, want seq %d ErrClosed", i, r, i+2)
			}
		}
		if sha256.Sum256(warmImg.Pix) != warmDigest {
			t.Fatal("previously delivered image mutated after queue reuse and Close")
		}
		afterClose := wrapped.balance.snapshot()
		if afterClose.readbackLiveBuffers != baseSnap.readbackLiveBuffers ||
			afterClose.readbackLiveTextures != baseSnap.readbackLiveTextures ||
			afterClose.readbackLiveViews != baseSnap.readbackLiveViews {
			t.Fatalf("readback resources leaked after q.Close: after=%+v base=%+v", afterClose, baseSnap)
		}
	})
}
