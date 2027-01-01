//go:build js && wasm

package browser

import (
	"context"
	"errors"
	"image"
	"syscall/js"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func newExternalImageMockDevice(t *testing.T) (*Device, js.Value) {
	t.Helper()
	exec := js.Global().Call("eval", `(() => {
	  const stats = {
	    decodeCalls: 0, cancelCalls: 0, flushCalls: 0, uploadCalls: [],
	    releaseCalls: [], lateCloses: 0, live: 0, disposed: 0,
	    uploadError: "", pending: new Map(), released: new Set(), nextID: 1,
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
	    stats.live++;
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
	    if (pending) pending.canceled = true;
	  };
	  exec.flush = () => { stats.flushCalls++; if (exec.onFlush) exec.onFlush(); return ""; };
	  exec.uploadExternalBitmap = (...args) => { stats.uploadCalls.push(args); if (exec.onUpload) return exec.onUpload(...args); return stats.uploadError; };
	  exec.releaseExternalBitmap = (bitmap) => {
	    stats.releaseCalls.push(bitmap);
	    if (!stats.released.has(bitmap)) { stats.released.add(bitmap); stats.live = Math.max(0, stats.live - 1); }
	  };
	  exec.dispose = () => {
	    stats.disposed = true;
	    for (const pending of stats.pending.values()) pending.canceled = true;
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
	errCh := startExternalDecode(t, d, exec, browserPNG(t, 5, 3), ExternalDecodeOptions{}, 1)
	fault := errors.New("injected go-side fault")
	d.recordFault(webgpu.StageDevice, false, fault)
	if err := <-errCh; !errors.Is(err, fault) {
		t.Fatalf("decode err = %v, want injected fault", err)
	}
	stats := exec.Get("stats")
	if stats.Get("cancelCalls").Int() != 1 {
		t.Fatalf("cancelCalls = %d, want 1: a Go fault must cancel the pending JS decode", stats.Get("cancelCalls").Int())
	}
	exec.Call("resolve", 1, 5, 3)
	if stats.Get("lateCloses").Int() != 1 || stats.Get("live").Int() != 0 {
		t.Fatalf("late bitmap closes=%d live=%d, want 1 and 0", stats.Get("lateCloses").Int(), stats.Get("live").Int())
	}
}

func TestFinishExternalDecodeBufferedResultAfterStop(t *testing.T) {
	for _, test := range []struct {
		name string
		stop func(*Device)
		want error
	}{
		{name: "fault", stop: func(d *Device) { d.recordFault(webgpu.StageDevice, false, errors.New("injected")) }},
		{name: "close", stop: (*Device).Close, want: ErrDeviceClosed},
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
			exec.Call("decodeExternalBitmap", reqID, 0, 0, js.Global().Get("Array").New(0), plan.mime, js.Global().Get("Object").New())
			exec.Call("resolve", reqID, 5, 3)
			var res asyncResult
			select {
			case res = <-ch:
			case <-time.After(2 * time.Second):
				t.Fatal("decode result was not buffered")
			}
			test.stop(d)
			info, err := d.finishExternalDecode(reqID, plan, res)
			if err == nil || info.Bitmap != 0 {
				t.Fatalf("finish after stop = (%+v, %v), want error and no handle", info, err)
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("err = %v, want %v", err, test.want)
			}
			if live := exec.Get("stats").Get("live").Int(); live != 0 {
				t.Fatalf("live bitmaps = %d, want 0", live)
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
		name    string
		expr    string
		wantRel int
	}{
		{name: "non_numeric_bitmap", expr: `({ bitmap: "bad", width: 5, height: 3 })`, wantRel: 0},
		{name: "negative_bitmap", expr: `({ bitmap: -1, width: 5, height: 3 })`, wantRel: 0},
		{name: "nan_bitmap", expr: `({ bitmap: NaN, width: 5, height: 3 })`, wantRel: 0},
		{name: "non_numeric_width", expr: `({ bitmap: 7, width: "5", height: 3 })`, wantRel: 1},
		{name: "negative_width", expr: `({ bitmap: 7, width: -5, height: 3 })`, wantRel: 1},
		{name: "non_numeric_height", expr: `({ bitmap: 7, width: 5, height: null })`, wantRel: 1},
		{name: "inf_height", expr: `({ bitmap: 7, width: 5, height: Infinity })`, wantRel: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, exec := newExternalImageMockDevice(t)
			payload := js.Global().Call("eval", tc.expr)
			info, err := d.finishExternalDecode(1, plan, asyncResult{ok: true, payload: payload})
			if err == nil || info.Bitmap != 0 {
				t.Fatalf("finishExternalDecode(%s) = (%+v, %v), want error", tc.name, info, err)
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
