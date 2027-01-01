//go:build js && wasm

package browser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"syscall/js"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var _ webgpu.ExternalBitmapUploader = (*Device)(nil)

// DecodeExternalBitmap admits and decodes an encoded image in the Worker. The
// caller owns the returned bitmap and must release it directly or through
// gpu.Context.PreuploadExternalImage.
func (d *Device) DecodeExternalBitmap(ctx context.Context, data []byte, opts ExternalDecodeOptions) (webgpu.ExternalBitmapInfo, error) {
	plan, err := prepareExternalDecode(data, opts)
	if err != nil {
		return webgpu.ExternalBitmapInfo{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return webgpu.ExternalBitmapInfo{}, err
		}
	}
	reqID, ch, err := d.registerAsyncIfOpen()
	if err != nil {
		return webgpu.ExternalBitmapInfo{}, err
	}
	ops := externalPatchOpsJS(plan.patchOps)
	jsOpts := js.Global().Get("Object").New()
	jsOpts.Set("preserveOrientation", plan.preserveOrientation)
	dataPtr := uintptr(unsafe.Pointer(unsafe.SliceData(data)))
	d.decodeCalls.Add(1)
	d.exec.Call("decodeExternalBitmap", reqID, dataPtr, len(data), ops, plan.mime, jsOpts)
	runtime.KeepAlive(data)
	runtime.KeepAlive(plan)

	var doneCh <-chan struct{}
	if ctx != nil {
		doneCh = ctx.Done()
	}
	select {
	case res := <-ch:
		return d.finishExternalDecode(reqID, plan, res)
	case <-doneCh:
		d.removeAsync(reqID)
		d.callSafe("cancelDecodeBitmap", reqID)
		select {
		case res := <-ch:
			if res.ok {
				d.releaseDecodedResult(res.payload)
			}
		default:
		}
		return webgpu.ExternalBitmapInfo{}, ctx.Err()
	}
}

// DecodeCallCount reports decode requests that reached the JS executor.
// Admission rejections and pre-canceled calls are not counted.
func (d *Device) DecodeCallCount() uint64 {
	if d == nil {
		return 0
	}
	return d.decodeCalls.Load()
}

// LiveExternalBitmaps reports native ImageBitmap objects owned by the executor.
func (d *Device) LiveExternalBitmaps() int {
	if d == nil || d.closeState.Load() != closeOpen {
		return 0
	}
	return d.exec.Call("liveExternalBitmaps").Int()
}

func externalPatchOpsJS(ops []PatchOp) js.Value {
	array := js.Global().Get("Array").New(len(ops))
	for i, op := range ops {
		item := js.Global().Get("Object").New()
		item.Set("start", float64(op.Start))
		item.Set("end", float64(op.End))
		if len(op.Replacement) > 0 {
			item.Set("replacementPtr", uintptr(unsafe.Pointer(unsafe.SliceData(op.Replacement))))
			item.Set("replacementLen", len(op.Replacement))
		}
		array.SetIndex(i, item)
	}
	return array
}

func (d *Device) finishExternalDecode(reqID uint64, plan externalDecodePlan, res asyncResult) (webgpu.ExternalBitmapInfo, error) {
	if d == nil {
		return webgpu.ExternalBitmapInfo{}, ErrDeviceClosed
	}
	if !res.ok && res.err != nil {
		// A Go-side fault (recordFault) or Close resolved the request before JS
		// did: cancel it so a late-arriving bitmap is closed instead of leaked.
		d.callSafe("cancelDecodeBitmap", reqID)
		return webgpu.ExternalBitmapInfo{}, res.err
	}
	info, err := parseExternalDecodeResult(plan, res)
	// The result may have sat in the channel while Close or recordFault ran;
	// device health takes priority over stale decode or format errors, and we
	// must never hand out a handle the executor already closed.
	if !d.openAndOK() {
		d.ReleaseExternalBitmap(info.Bitmap)
		return webgpu.ExternalBitmapInfo{}, d.closedOrFaultErr()
	}
	if err != nil {
		d.ReleaseExternalBitmap(info.Bitmap)
		return webgpu.ExternalBitmapInfo{}, err
	}
	return info, nil
}

func parseExternalDecodeResult(plan externalDecodePlan, res asyncResult) (webgpu.ExternalBitmapInfo, error) {
	if !res.ok {
		return webgpu.ExternalBitmapInfo{}, parseExternalDecodeError(res.payload)
	}
	if res.payload.Type() != js.TypeObject || res.payload.IsNull() {
		return webgpu.ExternalBitmapInfo{}, errors.New("gpu/browser: malformed external bitmap result")
	}
	bitmapVal, ok := jsSafeUintProp(res.payload, "bitmap", maxJSSafeInt)
	if !ok {
		return webgpu.ExternalBitmapInfo{}, errors.New("gpu/browser: malformed external bitmap result")
	}
	bitmap := webgpu.ExternalBitmap(bitmapVal)
	if bitmap == 0 {
		return webgpu.ExternalBitmapInfo{}, errors.New("gpu/browser: decoder returned a zero bitmap handle")
	}
	w, wOK := jsSafeUintProp(res.payload, "width", math.MaxUint32)
	h, hOK := jsSafeUintProp(res.payload, "height", math.MaxUint32)
	if !wOK || !hOK {
		return webgpu.ExternalBitmapInfo{Bitmap: bitmap}, errors.New("gpu/browser: malformed external bitmap dimensions")
	}
	info := webgpu.ExternalBitmapInfo{
		Bitmap: bitmap,
		Width:  uint32(w),
		Height: uint32(h),
	}
	if err := plan.validateDecodedDimensions(int(info.Width), int(info.Height)); err != nil {
		return info, err
	}
	return info, nil
}

func parseExternalDecodeError(payload js.Value) error {
	if payload.Type() == js.TypeObject && !payload.IsNull() {
		message := jsStringProp(payload, "message")
		if message == "" {
			message = "gpu/browser: external image decode failed"
		}
		if jsBoolProp(payload, "fallback") {
			return fmt.Errorf("%w: %s", ErrFallbackCPU, message)
		}
		return errors.New(message)
	}
	return errors.New(payload.String())
}

func jsSafeUintProp(v js.Value, key string, limit uint64) (uint64, bool) {
	p := v.Get(key)
	if p.Type() != js.TypeNumber {
		return 0, false
	}
	n := p.Float()
	if !(n >= 0 && n <= float64(limit)) || math.Trunc(n) != n {
		return 0, false
	}
	return uint64(n), true
}

func (d *Device) releaseDecodedResult(payload js.Value) {
	if payload.Type() != js.TypeObject || payload.IsNull() {
		return
	}
	bitmapVal, ok := jsSafeUintProp(payload, "bitmap", maxJSSafeInt)
	if !ok || bitmapVal == 0 {
		return
	}
	d.ReleaseExternalBitmap(webgpu.ExternalBitmap(bitmapVal))
}

// UploadExternalBitmap flushes resource creation commands and performs a
// synchronous backend upload. Upload failures are local and do not fault d.
func (d *Device) UploadExternalBitmap(src webgpu.ExternalBitmapCopy, dst webgpu.Texture, dstOrigin webgpu.Origin3D, size webgpu.Extent3D) error {
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if src.Origin.Z != 0 {
		return errors.New("gpu/browser: external bitmap source Z origin must be zero")
	}
	if d.enc.hasPending() {
		if err := d.flush(); err != nil {
			return err
		}
		if !d.openAndOK() {
			return d.closedOrFaultErr()
		}
	}
	message := d.exec.Call(
		"uploadExternalBitmap",
		float64(src.Bitmap), float64(dst),
		float64(src.Origin.X), float64(src.Origin.Y), src.FlipY,
		float64(src.ColorSpace), src.Premultiply,
		float64(dstOrigin.X), float64(dstOrigin.Y), float64(dstOrigin.Z),
		float64(size.Width), float64(size.Height), float64(size.DepthOrArrayLayers),
	).String()
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if message != "" {
		return errors.New(message)
	}
	return nil
}

// ReleaseExternalBitmap closes a decoded bitmap. It is safe to repeat a
// release, and a closed executor has already released all native bitmaps.
func (d *Device) ReleaseExternalBitmap(bitmap webgpu.ExternalBitmap) {
	if d == nil || bitmap == 0 || d.closeState.Load() != closeOpen {
		return
	}
	d.callSafe("releaseExternalBitmap", float64(bitmap))
}
