//go:build js && wasm

package browser

import (
	"context"
	"errors"
	"image"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func newExternalImageMockDevice(t *testing.T) (*Device, js.Value) {
	t.Helper()
	exec := js.Global().Call("eval", `(() => {
	  const stats = {
	    decodeCalls: 0, cancelCalls: 0, closeExternalBitmapsCalls: 0, flushCalls: 0,
	    uploadCalls: [], releaseCalls: [], cancelSnapshots: [], lateCloses: 0, live: 0, disposed: 0,
	    uploadError: "", pending: new Map(), bitmaps: new Map(), released: new Set(), nextID: 1,
	  };
	  const exec = { stats, callbacks: null };
	  exec.decodeExternalBitmap = (reqID, dataPtr, dataLen, ops, mime, options) => {
	    stats.decodeCalls++;
	    stats.pending.set(reqID, { canceled: false, dataPtr, dataLen, ops, mime, options });
	  };
	  exec.resolve = (reqID, width, height) => {
	    const pending = stats.pending.get(reqID);
	    if (!pending) return;
	    stats.pending.delete(reqID);
	    if (pending.canceled || stats.disposed) { stats.lateCloses++; return; }
	    const bitmap = stats.nextID++;
	    stats.bitmaps.set(bitmap, { width, height });
	    stats.live = stats.bitmaps.size;
	    exec.callbacks.onAsyncResult(reqID, true, { bitmap, width, height });
	  };
	  exec.fail = (reqID, fallback) => {
	    const pending = stats.pending.get(reqID);
	    if (!pending) return;
	    stats.pending.delete(reqID);
	    exec.callbacks.onAsyncResult(reqID, false, { fallback, message: "decode failed" });
	  };
	  exec.cancelDecodeBitmap = (reqID) => {
	    stats.cancelCalls++;
	    const pending = stats.pending.get(reqID);
	    stats.cancelSnapshots.push({
	      reqID,
	      closeCalls: stats.closeExternalBitmapsCalls,
	      live: stats.live,
	      pendingCanceled: Boolean(pending && pending.canceled),
	    });
	    if (pending) pending.canceled = true;
	  };
	  exec.closeExternalBitmaps = () => {
	    stats.closeExternalBitmapsCalls++;
	    for (const pending of stats.pending.values()) pending.canceled = true;
	    stats.bitmaps.clear();
	    stats.live = 0;
	  };
	  exec.flush = () => { stats.flushCalls++; if (exec.onFlush) exec.onFlush(); return ""; };
	  exec.uploadExternalBitmap = (...args) => { stats.uploadCalls.push(args); if (exec.onUpload) return exec.onUpload(...args); return stats.uploadError; };
	  exec.releaseExternalBitmap = (bitmap) => {
	    stats.releaseCalls.push(bitmap);
	    if (!stats.released.has(bitmap)) {
	      stats.released.add(bitmap);
	      stats.bitmaps.delete(bitmap);
	      stats.live = stats.bitmaps.size;
	    }
	  };
	  exec.dispose = () => {
	    stats.disposed = true;
	    for (const pending of stats.pending.values()) pending.canceled = true;
	    stats.bitmaps.clear();
	    stats.live = 0;
	  };
	  return exec;
	})()`)
	d := &Device{
		exec: exec, enc: newCmdEncoder(), wakeup: make(chan struct{}, 1),
		pendingMaps:  make(map[uint64]func([]byte, error)),
		pendingAsync: make(map[uint64]chan asyncResult), nextReqID: 1,
	}
	d.installCallbacks()
	exec.Set("callbacks", d.callbackObject())
	t.Cleanup(d.Close)
	return d, exec
}

func waitExternalDecodeStart(t *testing.T, exec js.Value, want int) {
	t.Helper()
	for range 20 {
		if exec.Get("stats").Get("decodeCalls").Int() >= want {
			return
		}
		waitMicrotasks(2 * time.Millisecond)
	}
	t.Fatal("DecodeExternalBitmap did not reach JS")
}

func TestDecodeExternalBitmapJSSuccessAndAdmission(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	if d.LiveJSFuncs() != 4 {
		t.Fatalf("LiveJSFuncs = %d, want 4", d.LiveJSFuncs())
	}
	if _, err := d.DecodeExternalBitmap(context.Background(), nil, ExternalDecodeOptions{}); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("empty input err = %v", err)
	}
	if got := exec.Get("stats").Get("decodeCalls").Int(); got != 0 {
		t.Fatalf("rejected input decodeCalls = %d, want 0", got)
	}
	type result struct {
		info webgpu.ExternalBitmapInfo
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		info, err := d.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{})
		resultCh <- result{info: info, err: err}
	}()
	waitExternalDecodeStart(t, exec, 1)
	exec.Call("resolve", 1, 5, 3)
	res := <-resultCh
	if res.err != nil || res.info.Bitmap != 1 || res.info.Width != 5 || res.info.Height != 3 {
		t.Fatalf("decode result = (%+v, %v)", res.info, res.err)
	}
	d.ReleaseExternalBitmap(res.info.Bitmap)
	d.ReleaseExternalBitmap(res.info.Bitmap)
	d.ReleaseExternalBitmap(0)
	stats := exec.Get("stats")
	if stats.Get("releaseCalls").Length() != 2 || stats.Get("live").Int() != 0 {
		t.Fatalf("release calls=%d live=%d, want 2 and 0", stats.Get("releaseCalls").Length(), stats.Get("live").Int())
	}
	d.Close()
	if d.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs after Close = %d, want 0", d.LiveJSFuncs())
	}
}

func TestDecodeExternalBitmapJSDimensionMismatchAndFallback(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	type result struct {
		info webgpu.ExternalBitmapInfo
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		info, err := d.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{})
		resultCh <- result{info: info, err: err}
	}()
	waitExternalDecodeStart(t, exec, 1)
	exec.Call("resolve", 1, 3, 5)
	res := <-resultCh
	if !errors.Is(res.err, image.ErrFormat) || res.info.Bitmap != 0 {
		t.Fatalf("dimension mismatch result = (%+v, %v)", res.info, res.err)
	}
	stats := exec.Get("stats")
	if stats.Get("live").Int() != 0 || stats.Get("releaseCalls").Length() != 1 {
		t.Fatalf("mismatch leaked bitmap: live=%d releases=%d", stats.Get("live").Int(), stats.Get("releaseCalls").Length())
	}

	go func() {
		_, err := d.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{})
		resultCh <- result{err: err}
	}()
	waitExternalDecodeStart(t, exec, 2)
	exec.Call("fail", 2, true)
	if res := <-resultCh; !errors.Is(res.err, ErrFallbackCPU) {
		t.Fatalf("executor fallback err = %v", res.err)
	}
}

func TestDecodeExternalBitmapJSCancelAndCloseDrain(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := d.DecodeExternalBitmap(ctx, browserPNG(t, 5, 3), ExternalDecodeOptions{})
		errCh <- err
	}()
	waitExternalDecodeStart(t, exec, 1)
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
	stats := exec.Get("stats")
	if stats.Get("cancelCalls").Int() != 1 {
		t.Fatalf("cancelCalls = %d, want 1", stats.Get("cancelCalls").Int())
	}
	exec.Call("resolve", 1, 5, 3)
	if stats.Get("lateCloses").Int() != 1 || stats.Get("live").Int() != 0 {
		t.Fatalf("late cancel closes=%d live=%d", stats.Get("lateCloses").Int(), stats.Get("live").Int())
	}

	go func() {
		_, err := d.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{})
		errCh <- err
	}()
	waitExternalDecodeStart(t, exec, 2)
	d.Close()
	if err := <-errCh; !errors.Is(err, ErrDeviceClosed) {
		t.Fatalf("close err = %v", err)
	}
	exec.Call("resolve", 2, 5, 3)
	if d.LiveJSFuncs() != 0 || stats.Get("live").Int() != 0 {
		t.Fatalf("close liveJS=%d liveBitmaps=%d", d.LiveJSFuncs(), stats.Get("live").Int())
	}
}

func TestUploadExternalBitmapJSFlushAndFaultIsolation(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	stats := exec.Get("stats")
	stats.Set("uploadError", "local upload failure")
	src := webgpu.ExternalBitmapCopy{Bitmap: 9, Origin: webgpu.Origin3D{X: 1, Y: 2}, ColorSpace: webgpu.SurfaceColorSpaceDisplayP3, Premultiply: true}
	err := d.UploadExternalBitmap(src, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	if err == nil || err.Error() != "local upload failure" || d.Fault() != nil {
		t.Fatalf("upload err=%v fault=%v", err, d.Fault())
	}
	if stats.Get("flushCalls").Int() != 1 || stats.Get("uploadCalls").Length() != 1 {
		t.Fatalf("flush=%d uploads=%d", stats.Get("flushCalls").Int(), stats.Get("uploadCalls").Length())
	}
	stats.Set("uploadError", "")
	if err := d.UploadExternalBitmap(src, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}); err != nil {
		t.Fatal(err)
	}
	if stats.Get("flushCalls").Int() != 1 || d.Fault() != nil {
		t.Fatalf("second upload flushed or faulted: flush=%d fault=%v", stats.Get("flushCalls").Int(), d.Fault())
	}
}

func startExternalDecode(t *testing.T, d *Device, exec js.Value, data []byte, opts ExternalDecodeOptions, want int) chan error {
	t.Helper()
	errCh := make(chan error, 1)
	go func() {
		_, err := d.DecodeExternalBitmap(context.Background(), data, opts)
		errCh <- err
	}()
	waitExternalDecodeStart(t, exec, want)
	return errCh
}

func TestDecodeExternalBitmapJSGoFaultCancelsPendingDecode(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	// First publish a live bitmap so recordFault must clear both published
	// bitmaps and pending decodes synchronously before waking waiters.
	publishedCh := make(chan webgpu.ExternalBitmapInfo, 1)
	go func() {
		info, err := d.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{})
		if err != nil {
			t.Errorf("initial decode failed: %v", err)
		}
		publishedCh <- info
	}()
	waitExternalDecodeStart(t, exec, 1)
	exec.Call("resolve", 1, 5, 3)
	published := <-publishedCh
	stats := exec.Get("stats")
	if published.Bitmap == 0 || stats.Get("live").Int() != 1 {
		t.Fatalf("published=%+v live=%d, want non-zero bitmap and live=1", published, stats.Get("live").Int())
	}

	errCh := startExternalDecode(t, d, exec, browserPNG(t, 5, 3), ExternalDecodeOptions{}, 2)
	fault := errors.New("injected go-side fault")
	d.recordFault(webgpu.StageDevice, false, fault)
	err := <-errCh
	if !errors.Is(err, fault) {
		t.Fatalf("decode err = %v, want injected fault", err)
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice {
		t.Fatalf("decode err stage = (%v, %v), want StageDevice", stage, ok)
	}
	if stats.Get("closeExternalBitmapsCalls").Int() != 1 {
		t.Fatalf("closeExternalBitmapsCalls = %d, want 1", stats.Get("closeExternalBitmapsCalls").Int())
	}
	if stats.Get("cancelCalls").Int() != 1 || stats.Get("cancelSnapshots").Length() != 1 {
		t.Fatalf("cancelCalls = %d snapshots = %d, want 1", stats.Get("cancelCalls").Int(), stats.Get("cancelSnapshots").Length())
	}
	snap := stats.Get("cancelSnapshots").Index(0)
	if snap.Get("closeCalls").Int() != 1 || snap.Get("live").Int() != 0 || !snap.Get("pendingCanceled").Bool() {
		t.Fatalf("waiter woke before closeExternalBitmaps cleared state: closeCalls=%d live=%d pendingCanceled=%v",
			snap.Get("closeCalls").Int(), snap.Get("live").Int(), snap.Get("pendingCanceled").Bool())
	}
	exec.Call("resolve", 2, 5, 3)
	if stats.Get("lateCloses").Int() != 1 || stats.Get("live").Int() != 0 {
		t.Fatalf("late bitmap closes=%d live=%d, want 1 and 0", stats.Get("lateCloses").Int(), stats.Get("live").Int())
	}

	// Simulate an orphan JS callback resolving after recordFault cleared
	// pendingAsync (bypassing closeExternalBitmaps cancellation):
	// handleJSAsyncResult must reclaim the bitmap via releaseDecodedResult.
	js.Global().Call("eval", `(e) => {
	  e.stats.bitmaps.set(99, { width: 5, height: 3 });
	  e.stats.live = e.stats.bitmaps.size;
	  e.callbacks.onAsyncResult(2, true, { bitmap: 99, width: 5, height: 3 });
	}`).Invoke(exec)
	if stats.Get("live").Int() != 0 {
		t.Fatalf("orphan callback leaked bitmap: live=%d, want 0", stats.Get("live").Int())
	}
	relLen := stats.Get("releaseCalls").Length()
	if relLen != 1 || stats.Get("releaseCalls").Index(0).Int() != 99 {
		t.Fatalf("orphan callback releaseCalls len=%d, want [99]", relLen)
	}

	// Older test mocks without closeExternalBitmaps must be skipped cleanly.
	d.callSafe("nonExistentMethod")
}

func TestExternalDecodeNilDeviceSafe(t *testing.T) {
	var nilDev *Device
	plan, err := prepareExternalDecode(browserPNG(t, 5, 3), ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := nilDev.DecodeExternalBitmap(context.Background(), browserPNG(t, 5, 3), ExternalDecodeOptions{}); !errors.Is(err, ErrDeviceClosed) || info.Bitmap != 0 {
		t.Fatalf("nil DecodeExternalBitmap = (%+v, %v), want ErrDeviceClosed", info, err)
	}
	if info, err := nilDev.finishExternalDecode(1, plan, asyncResult{ok: true}); !errors.Is(err, ErrDeviceClosed) || info.Bitmap != 0 {
		t.Fatalf("nil finishExternalDecode = (%+v, %v), want ErrDeviceClosed", info, err)
	}
	nilDev.callSafe("closeExternalBitmaps")
}

func TestFinishExternalDecodeBufferedResultAfterStop(t *testing.T) {
	injectedFault := errors.New("injected")
	lostFault := errors.New("device lost during decode")
	for _, test := range []struct {
		name         string
		makeRes      func(d *Device, exec js.Value, reqID uint64, plan externalDecodePlan) asyncResult
		stop         func(*Device)
		wantErr      error
		wantStage    webgpu.Stage
		wantNotErr   error
		wantNotSub   string
		wantReleases int
	}{
		{
			name: "valid_after_fault",
			makeRes: func(d *Device, exec js.Value, reqID uint64, plan externalDecodePlan) asyncResult {
				exec.Call("decodeExternalBitmap", reqID, 0, 0, js.Global().Get("Array").New(0), plan.mime, js.Global().Get("Object").New())
				exec.Call("resolve", reqID, 5, 3)
				return asyncResult{}
			},
			stop:      func(d *Device) { d.recordFault(webgpu.StageDevice, false, injectedFault) },
			wantErr:   injectedFault,
			wantStage: webgpu.StageDevice,
		},
		{
			name: "valid_after_close",
			makeRes: func(d *Device, exec js.Value, reqID uint64, plan externalDecodePlan) asyncResult {
				exec.Call("decodeExternalBitmap", reqID, 0, 0, js.Global().Get("Array").New(0), plan.mime, js.Global().Get("Object").New())
				exec.Call("resolve", reqID, 5, 3)
				return asyncResult{}
			},
			stop:    (*Device).Close,
			wantErr: ErrDeviceClosed,
		},
		{
			name: "fallback_after_close",
			makeRes: func(_ *Device, _ js.Value, _ uint64, _ externalDecodePlan) asyncResult {
				return asyncResult{ok: false, payload: js.Global().Call("eval", `({ fallback: true, message: "unsupported" })`)}
			},
			stop:       (*Device).Close,
			wantErr:    ErrDeviceClosed,
			wantNotErr: ErrFallbackCPU,
		},
		{
			name: "fallback_after_device_lost",
			makeRes: func(_ *Device, _ js.Value, _ uint64, _ externalDecodePlan) asyncResult {
				return asyncResult{ok: false, payload: js.Global().Call("eval", `({ fallback: true, message: "unsupported" })`)}
			},
			stop:       func(d *Device) { d.recordFault(webgpu.StageDeviceLost, true, lostFault) },
			wantErr:    lostFault,
			wantStage:  webgpu.StageDeviceLost,
			wantNotErr: ErrFallbackCPU,
		},
		{
			name: "malformed_after_device_lost",
			makeRes: func(_ *Device, _ js.Value, _ uint64, _ externalDecodePlan) asyncResult {
				return asyncResult{ok: true, payload: js.Global().Call("eval", `({ bitmap: 7, width: "bad", height: 3 })`)}
			},
			stop:         func(d *Device) { d.recordFault(webgpu.StageDeviceLost, true, lostFault) },
			wantErr:      lostFault,
			wantStage:    webgpu.StageDeviceLost,
			wantNotSub:   "malformed",
			wantReleases: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, exec := newExternalImageMockDevice(t)
			plan, err := prepareExternalDecode(browserPNG(t, 5, 3), ExternalDecodeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			reqID, ch, err := d.registerAsyncIfOpen()
			if err != nil {
				t.Fatal(err)
			}
			res := test.makeRes(d, exec, reqID, plan)
			if res.payload.IsUndefined() {
				select {
				case res = <-ch:
				case <-time.After(2 * time.Second):
					t.Fatal("decode result was not buffered")
				}
			}
			test.stop(d)
			info, err := d.finishExternalDecode(reqID, plan, res)
			if err == nil || info.Bitmap != 0 {
				t.Fatalf("finish after stop = (%+v, %v), want error and no handle", info, err)
			}
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if test.wantStage != 0 {
				if stage, ok := webgpu.StageOf(err); !ok || stage != test.wantStage {
					t.Fatalf("stage = (%v, %v), want %v", stage, ok, test.wantStage)
				}
			}
			if test.wantNotErr != nil && errors.Is(err, test.wantNotErr) {
				t.Fatalf("err = %v must not match %v", err, test.wantNotErr)
			}
			if test.wantNotSub != "" && strings.Contains(err.Error(), test.wantNotSub) {
				t.Fatalf("err = %q must not contain %q", err.Error(), test.wantNotSub)
			}
			if live := exec.Get("stats").Get("live").Int(); live != 0 {
				t.Fatalf("live bitmaps = %d, want 0", live)
			}
			if test.wantReleases > 0 {
				rels := exec.Get("stats").Get("releaseCalls")
				if rels.Length() != test.wantReleases || rels.Index(0).Int() != 7 {
					t.Fatalf("releaseCalls len=%d, want %d releasing bitmap 7", rels.Length(), test.wantReleases)
				}
			}
		})
	}
}

func TestDecodeExternalBitmapJSOrientationContract(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	rotated := browserJPEGWithEXIF(t, 6)
	errCh := startExternalDecode(t, d, exec, rotated, ExternalDecodeOptions{}, 1)
	preserve := exec.Get("stats").Get("pending").Call("get", 1).Get("options").Get("preserveOrientation").Bool()
	if !preserve {
		t.Fatal("rotating JPEG must set preserveOrientation")
	}
	exec.Call("resolve", 1, 4, 2) // Unrotated size for a 90-degree EXIF orientation.
	if err := <-errCh; !errors.Is(err, ErrFallbackCPU) || !errors.Is(err, image.ErrFormat) {
		t.Fatalf("unrotated bitmap err = %v, want fallback wrapping ErrFormat", err)
	}
	if exec.Get("stats").Get("live").Int() != 0 {
		t.Fatal("rejected unrotated bitmap leaked")
	}

	errCh = startExternalDecode(t, d, exec, rotated, ExternalDecodeOptions{IgnoreOrientation: true}, 2)
	if exec.Get("stats").Get("pending").Call("get", 2).Get("options").Get("preserveOrientation").Bool() {
		t.Fatal("IgnoreOrientation must not set preserveOrientation")
	}
	exec.Call("resolve", 2, 4, 2)
	if err := <-errCh; err != nil {
		t.Fatalf("neutralized decode: %v", err)
	}
}

func TestUploadExternalBitmapJSFaultDuringFlushSkipsUpload(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	js.Global().Call("eval", `(e) => { e.onFlush = () => e.callbacks.onDeviceEvent(1, "fault during flush"); }`).Invoke(exec)
	src := webgpu.ExternalBitmapCopy{Bitmap: 9, Premultiply: true}
	err := d.UploadExternalBitmap(src, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	if err == nil || d.Fault() == nil {
		t.Fatalf("upload err=%v fault=%v, want fault surfaced", err, d.Fault())
	}
	if got := exec.Get("stats").Get("uploadCalls").Length(); got != 0 {
		t.Fatalf("upload reached JS after the device faulted: %d calls", got)
	}
}

func TestUploadExternalBitmapJSSyncDeviceEventFault(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	js.Global().Call("eval", `(e) => { e.onUpload = () => { e.callbacks.onDeviceEvent(1, "uncaptured fault during upload"); return ""; }; }`).Invoke(exec)
	src := webgpu.ExternalBitmapCopy{Bitmap: 9, Premultiply: true}
	err := d.UploadExternalBitmap(src, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	if err == nil || d.Fault() == nil || !errors.Is(err, d.Fault()) {
		t.Fatalf("upload err=%v fault=%v, want non-nil fault matching d.Fault()", err, d.Fault())
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDevice {
		t.Fatalf("upload err=%v stage=(%v, %v), want StageDevice", err, stage, ok)
	}
}

func TestUploadExternalBitmapJSSyncContextLostPreservesStage(t *testing.T) {
	d, exec := newExternalImageMockDevice(t)
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	js.Global().Call("eval", `(e) => { e.onUpload = () => { e.callbacks.onDeviceEvent(2, "WebGL2 context lost"); return "WebGL2 context lost"; }; }`).Invoke(exec)
	src := webgpu.ExternalBitmapCopy{Bitmap: 9, Premultiply: true}
	err := d.UploadExternalBitmap(src, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	if err == nil || d.Fault() == nil || !errors.Is(err, d.Fault()) {
		t.Fatalf("upload err=%v fault=%v, want fault matching d.Fault()", err, d.Fault())
	}
	if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageDeviceLost {
		t.Fatalf("upload err=%v stage=(%v, %v), want StageDeviceLost", err, stage, ok)
	}
}

func TestFinishExternalDecodeMalformedPayloadNoPanic(t *testing.T) {
	plan, err := prepareExternalDecode(browserPNG(t, 5, 3), ExternalDecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		expr       string
		wantRel    int
		wantSubstr string
	}{
		{name: "null_payload", expr: `null`, wantRel: 0, wantSubstr: "malformed external bitmap"},
		{name: "missing_bitmap", expr: `({ width: 5, height: 3 })`, wantRel: 0, wantSubstr: "malformed external bitmap"},
		{name: "zero_bitmap", expr: `({ bitmap: 0, width: 5, height: 3 })`, wantRel: 0, wantSubstr: "zero bitmap handle"},
		{name: "non_numeric_bitmap", expr: `({ bitmap: "bad", width: 5, height: 3 })`, wantRel: 0, wantSubstr: "malformed external bitmap"},
		{name: "negative_bitmap", expr: `({ bitmap: -1, width: 5, height: 3 })`, wantRel: 0, wantSubstr: "malformed external bitmap"},
		{name: "nan_bitmap", expr: `({ bitmap: NaN, width: 5, height: 3 })`, wantRel: 0, wantSubstr: "malformed external bitmap"},
		{name: "missing_width", expr: `({ bitmap: 7, height: 3 })`, wantRel: 1, wantSubstr: "malformed external bitmap"},
		{name: "non_numeric_width", expr: `({ bitmap: 7, width: "5", height: 3 })`, wantRel: 1, wantSubstr: "malformed external bitmap"},
		{name: "negative_width", expr: `({ bitmap: 7, width: -5, height: 3 })`, wantRel: 1, wantSubstr: "malformed external bitmap"},
		{name: "non_numeric_height", expr: `({ bitmap: 7, width: 5, height: null })`, wantRel: 1, wantSubstr: "malformed external bitmap"},
		{name: "inf_height", expr: `({ bitmap: 7, width: 5, height: Infinity })`, wantRel: 1, wantSubstr: "malformed external bitmap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, exec := newExternalImageMockDevice(t)
			payload := js.Global().Call("eval", tc.expr)
			info, err := d.finishExternalDecode(1, plan, asyncResult{ok: true, payload: payload})
			if err == nil || info.Bitmap != 0 {
				t.Fatalf("finishExternalDecode(%s) = (%+v, %v), want error", tc.name, info, err)
			}
			if errors.Is(err, image.ErrFormat) {
				t.Fatalf("finishExternalDecode(%s) err = %v must not match image.ErrFormat", tc.name, err)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("finishExternalDecode(%s) err = %q, want substring %q", tc.name, err.Error(), tc.wantSubstr)
			}
			if got := exec.Get("stats").Get("releaseCalls").Length(); got != tc.wantRel {
				t.Fatalf("releaseCalls = %d, want %d", got, tc.wantRel)
			}
		})
	}
	d, exec := newExternalImageMockDevice(t)
	d.releaseDecodedResult(js.Global().Call("eval", `({ bitmap: "bad" })`))
	d.releaseDecodedResult(js.Global().Call("eval", `({ bitmap: -3 })`))
	d.releaseDecodedResult(js.Global().Call("eval", `({ bitmap: NaN })`))
	if got := exec.Get("stats").Get("releaseCalls").Length(); got != 0 {
		t.Fatalf("releaseDecodedResult on malformed payloads called release %d times, want 0", got)
	}
}
