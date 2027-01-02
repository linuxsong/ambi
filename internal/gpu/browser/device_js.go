//go:build js && wasm

package browser

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall/js"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	executorFactoryName = "__ambiCreateGPUExecutor"
	maxInFlightFrames   = 2

	deviceEventUncaptured = 1
	deviceEventLost       = 2
)

const (
	healthOK uint32 = iota
	healthFaulted
	healthLost
)

const (
	closeOpen uint32 = iota
	closeClosing
	closeClosed
)

// ErrDeviceClosed is delivered to pending MapRead callbacks and WaitIdle/scope
// calls when the browser Device closes before completion.
var ErrDeviceClosed = errors.New("gpu/browser: device closed")

var nextDeviceEpoch atomic.Uint64

type mapCompletion struct {
	done func([]byte, error)
	data []byte
	err  error
}

type asyncResult struct {
	ok      bool
	payload js.Value
	err     error
}

// Device implements webgpu.Device and the optional SubmissionTracker,
// DeviceEpochProvider, CallbackPumper, and SyncMapReadSupport interfaces on top
// of a single-use Worker JS WebGPU executor.
type Device struct {
	exec                js.Value
	adapter             webgpu.AdapterInfo
	epoch               uint64
	supportsRGBA16Float bool

	enc        cmdEncoder
	syncArgBuf [64]byte
	syncOutBuf [128]byte

	health     atomic.Uint32
	closeState atomic.Uint32

	submittedSeq uint64
	completedSeq atomic.Uint64
	flushCount   atomic.Uint64
	decodeCalls  atomic.Uint64
	liveFuncCnt  atomic.Int32
	wakeup       chan struct{}

	mu            sync.Mutex
	fault         error
	nextReqID     uint64
	pendingMaps   map[uint64]func([]byte, error)
	completedMaps []mapCompletion
	pendingAsync  map[uint64]chan asyncResult
	liveFuncs     []js.Func
}

var (
	_ webgpu.Device                   = (*Device)(nil)
	_ webgpu.SubmissionTracker        = (*Device)(nil)
	_ webgpu.DeviceEpochProvider      = (*Device)(nil)
	_ webgpu.CallbackPumper           = (*Device)(nil)
	_ webgpu.SyncMapReadSupport       = (*Device)(nil)
	_ webgpu.SurfaceColorConfigurator = (*Device)(nil)
)

// Open acquires a fresh single-use executor from globalThis.__ambiCreateGPUExecutor
// and initializes a browser WebGPU device. Cancellation or failure cancels the
// in-flight open, disposes the executor, and releases all JS callbacks before
// returning.
func Open(ctx context.Context) (*Device, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	factory := js.Global().Get(executorFactoryName)
	if factory.Type() != js.TypeFunction {
		return nil, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %s is not registered", webgpu.ErrNoAdapter, executorFactoryName))
	}
	exec := factory.Invoke()
	if exec.Type() != js.TypeObject || exec.IsNull() {
		return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("gpu/browser: executor factory returned non-object"))
	}

	d := &Device{
		exec:         exec,
		epoch:        nextDeviceEpoch.Add(1),
		enc:          newCmdEncoder(),
		wakeup:       make(chan struct{}, 1),
		pendingMaps:  make(map[uint64]func([]byte, error)),
		pendingAsync: make(map[uint64]chan asyncResult),
		nextReqID:    1,
	}
	d.installCallbacks()

	reqID, ch := d.registerOpenAsync()
	opened := false
	defer func() {
		if !opened {
			d.abortOpen(reqID)
		}
	}()
	exec.Call("open", reqID, d.callbackObject())

	var doneCh <-chan struct{}
	if ctx != nil {
		doneCh = ctx.Done()
	}
	select {
	case res := <-ch:
		if !res.ok {
			if res.err != nil {
				return nil, res.err
			}
			return nil, parseOpenError(res.payload)
		}
		d.adapter = parseAdapterInfo(res.payload)
		d.supportsRGBA16Float = parseRGBA16FloatSupport(res.payload)
		opened = true
		return d, nil
	case <-doneCh:
		d.removeAsync(reqID)
		return nil, ctx.Err()
	}
}

func (d *Device) installCallbacks() {
	onSubmitDone := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) >= 1 {
			seq := uint64(args[0].Float())
			d.advanceCompletedSeq(seq)
		}
		return nil
	})
	onMapDone := js.FuncOf(func(_ js.Value, args []js.Value) any {
		d.handleJSMapDone(args)
		return nil
	})
	onDeviceEvent := js.FuncOf(func(_ js.Value, args []js.Value) any {
		d.handleJSDeviceEvent(args)
		return nil
	})
	onAsyncResult := js.FuncOf(func(_ js.Value, args []js.Value) any {
		d.handleJSAsyncResult(args)
		return nil
	})
	d.liveFuncs = []js.Func{onSubmitDone, onMapDone, onDeviceEvent, onAsyncResult}
	d.liveFuncCnt.Store(int32(len(d.liveFuncs)))
}

func (d *Device) callbackObject() js.Value {
	obj := js.Global().Get("Object").New()
	obj.Set("onSubmitDone", d.liveFuncs[0])
	obj.Set("onMapDone", d.liveFuncs[1])
	obj.Set("onDeviceEvent", d.liveFuncs[2])
	obj.Set("onAsyncResult", d.liveFuncs[3])
	return obj
}

func (d *Device) releaseJSFuncs() {
	d.mu.Lock()
	funcs := d.liveFuncs
	d.liveFuncs = nil
	d.mu.Unlock()
	for _, fn := range funcs {
		fn.Release()
	}
	d.liveFuncCnt.Store(0)
}

func (d *Device) abortOpen(reqID uint64) {
	if !d.closeState.CompareAndSwap(closeOpen, closeClosing) {
		return
	}
	defer func() {
		d.releaseJSFuncs()
		d.closeState.Store(closeClosed)
		d.signalWakeup()
	}()
	d.callSafe("cancelOpen", reqID)
	d.callSafe("dispose")
}

func (d *Device) callSafe(method string, args ...any) {
	if d == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	if d.exec.Type() == js.TypeObject && !d.exec.IsNull() && d.exec.Get(method).Type() == js.TypeFunction {
		d.exec.Call(method, args...)
	}
}

func parseOpenError(payload js.Value) error {
	if payload.Type() != js.TypeObject || payload.IsNull() {
		return webgpu.WrapStage(webgpu.StageDevice, errors.New(payload.String()))
	}
	stageStr := jsStringProp(payload, "stage")
	noAdapter := jsBoolProp(payload, "noAdapter")
	msg := jsStringProp(payload, "message")
	if noAdapter {
		if msg == "" {
			return webgpu.WrapStage(webgpu.StageAdapter, webgpu.ErrNoAdapter)
		}
		return webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, msg))
	}
	if msg == "" {
		msg = "gpu/browser: open failed"
	}
	if stageStr == "adapter" {
		return webgpu.WrapStage(webgpu.StageAdapter, errors.New(msg))
	}
	return webgpu.WrapStage(webgpu.StageDevice, errors.New(msg))
}

func parseAdapterInfo(payload js.Value) webgpu.AdapterInfo {
	if payload.Type() != js.TypeObject || payload.IsNull() {
		return webgpu.AdapterInfo{}
	}
	info := webgpu.AdapterInfo{
		Name:                  jsStringProp(payload, "name"),
		Driver:                jsStringProp(payload, "driver"),
		Description:           jsStringProp(payload, "description"),
		VendorID:              uint32(jsNumberProp(payload, "vendorID")),
		DeviceID:              uint32(jsNumberProp(payload, "deviceID")),
		MaxTextureDimension2D: uint32(jsNumberProp(payload, "maxTextureDimension2D")),
		Type:                  webgpu.AdapterType(uint8(jsNumberProp(payload, "adapterType"))),
		Software:              jsBoolProp(payload, "software"),
	}
	if info.MaxTextureDimension2D == 0 {
		info.MaxTextureDimension2D = 8192
	}
	return info
}

func parseRGBA16FloatSupport(payload js.Value) bool {
	if payload.Type() == js.TypeObject && !payload.IsNull() {
		supported := payload.Get("rgba16FloatSupported")
		if supported.Type() == js.TypeBoolean {
			return supported.Bool()
		}
	}
	return true
}

func jsStringProp(v js.Value, key string) string {
	p := v.Get(key)
	if p.Type() == js.TypeString {
		return p.String()
	}
	return ""
}

func jsNumberProp(v js.Value, key string) float64 {
	p := v.Get(key)
	if p.Type() == js.TypeNumber {
		return p.Float()
	}
	return 0
}

func jsBoolProp(v js.Value, key string) bool {
	p := v.Get(key)
	if p.Type() == js.TypeBoolean {
		return p.Bool()
	}
	return false
}

func (d *Device) advanceCompletedSeq(seq uint64) {
	changed := false
	for {
		cur := d.completedSeq.Load()
		if seq <= cur {
			break
		}
		if d.completedSeq.CompareAndSwap(cur, seq) {
			changed = true
			break
		}
	}
	if changed {
		d.signalWakeup()
	}
}

func (d *Device) handleJSMapDone(args []js.Value) {
	if len(args) < 3 {
		return
	}
	reqID := uint64(args[0].Float())
	var data []byte
	var mapErr error
	if args[2].Type() == js.TypeString && args[2].String() != "" {
		mapErr = errors.New(args[2].String())
	} else if !args[1].IsNull() && !args[1].IsUndefined() {
		n := args[1].Get("byteLength").Int()
		if n > 0 {
			data = make([]byte, n)
			js.CopyBytesToGo(data, args[1])
		} else {
			data = []byte{}
		}
	}

	d.mu.Lock()
	done, ok := d.pendingMaps[reqID]
	if ok {
		delete(d.pendingMaps, reqID)
		d.completedMaps = append(d.completedMaps, mapCompletion{done: done, data: data, err: mapErr})
	}
	d.mu.Unlock()
	if ok {
		d.signalWakeup()
	}
}

func (d *Device) handleJSDeviceEvent(args []js.Value) {
	if len(args) < 2 {
		return
	}
	kind := args[0].Int()
	msg := args[1].String()
	if msg == "" {
		msg = "gpu/browser: device error"
	}
	switch kind {
	case deviceEventUncaptured:
		d.recordFault(webgpu.StageDevice, false, errors.New(msg))
	case deviceEventLost:
		d.recordFault(webgpu.StageDeviceLost, true, errors.New(msg))
	}
}

func (d *Device) handleJSAsyncResult(args []js.Value) {
	if len(args) < 3 {
		return
	}
	reqID := uint64(args[0].Float())
	ok := args[1].Bool()
	payload := args[2]
	var reclaim bool
	d.mu.Lock()
	ch, exists := d.pendingAsync[reqID]
	if exists {
		delete(d.pendingAsync, reqID)
		select {
		case ch <- asyncResult{ok: ok, payload: payload}:
		default:
			// A buffered result already owns this request; do not close it.
		}
	} else if ok {
		reclaim = true
	}
	d.mu.Unlock()
	if reclaim {
		d.releaseDecodedResult(payload)
	}
}

func (d *Device) registerOpenAsync() (uint64, chan asyncResult) {
	ch := make(chan asyncResult, 1)
	d.mu.Lock()
	reqID := d.nextReqID
	d.nextReqID++
	d.pendingAsync[reqID] = ch
	d.mu.Unlock()
	return reqID, ch
}

func (d *Device) registerAsyncIfOpen() (uint64, chan asyncResult, error) {
	if d == nil {
		return 0, nil, ErrDeviceClosed
	}
	ch := make(chan asyncResult, 1)
	d.mu.Lock()
	if !d.openAndOK() {
		err := d.closedOrFaultErrLocked()
		d.mu.Unlock()
		return 0, nil, err
	}
	reqID := d.nextReqID
	d.nextReqID++
	d.pendingAsync[reqID] = ch
	d.mu.Unlock()
	return reqID, ch, nil
}

func (d *Device) removeAsync(reqID uint64) {
	d.mu.Lock()
	delete(d.pendingAsync, reqID)
	d.mu.Unlock()
}

func (d *Device) signalWakeup() {
	select {
	case d.wakeup <- struct{}{}:
	default:
	}
}

func (d *Device) openAndOK() bool {
	return d != nil && d.closeState.Load() == closeOpen && d.health.Load() == healthOK
}

func (d *Device) closedOrFaultErrLocked() error {
	if d == nil || d.closeState.Load() != closeOpen {
		return ErrDeviceClosed
	}
	if d.fault != nil {
		return d.fault
	}
	return ErrDeviceClosed
}

func (d *Device) closedOrFaultErr() error {
	if d == nil {
		return ErrDeviceClosed
	}
	d.mu.Lock()
	err := d.closedOrFaultErrLocked()
	d.mu.Unlock()
	return err
}

func (d *Device) recordFault(stage webgpu.Stage, lost bool, err error) {
	if d == nil || err == nil {
		return
	}
	var wrapped error
	if lost {
		wrapped = webgpu.ForceStage(webgpu.StageDeviceLost, err)
	} else {
		wrapped = webgpu.WrapStage(stage, err)
	}
	var waiters []chan asyncResult
	d.mu.Lock()
	if d.fault == nil {
		d.fault = wrapped
	}
	faultErr := d.fault
	targetHealth := healthFaulted
	if lost {
		targetHealth = healthLost
	}
	for {
		cur := d.health.Load()
		if cur >= targetHealth || d.health.CompareAndSwap(cur, targetHealth) {
			break
		}
	}
	if len(d.pendingMaps) > 0 {
		for reqID, done := range d.pendingMaps {
			delete(d.pendingMaps, reqID)
			d.completedMaps = append(d.completedMaps, mapCompletion{done: done, err: faultErr})
		}
	}
	if len(d.pendingAsync) > 0 {
		waiters = make([]chan asyncResult, 0, len(d.pendingAsync))
		for reqID, ch := range d.pendingAsync {
			delete(d.pendingAsync, reqID)
			waiters = append(waiters, ch)
		}
	}
	d.mu.Unlock()
	d.callSafe("closeExternalBitmaps")
	for _, ch := range waiters {
		select {
		case ch <- asyncResult{ok: false, err: faultErr}:
		default:
		}
	}
	d.signalWakeup()
}

// AdapterInfo returns adapter metadata captured during Open.
func (d *Device) AdapterInfo() webgpu.AdapterInfo {
	if d == nil {
		return webgpu.AdapterInfo{}
	}
	return d.adapter
}

// Fault returns the first recorded uncaptured error, surface configuration
// error, or device loss.
func (d *Device) Fault() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	err := d.fault
	d.mu.Unlock()
	return err
}

// DeviceLost reports whether the GPU device has been lost.
func (d *Device) DeviceLost() bool {
	return d != nil && d.health.Load() == healthLost
}

// MaxInFlight returns the browser backend's pipelined submission depth (2).
func (d *Device) MaxInFlight() int { return maxInFlightFrames }

// LastSubmittedSeq returns the last submission sequence accepted by the JS executor.
func (d *Device) LastSubmittedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.submittedSeq
}

// CompletedSeq returns the highest sequence confirmed completed by the GPU.
func (d *Device) CompletedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.completedSeq.Load()
}

// Wakeup returns the single-consumer buffered(1) wakeup channel.
func (d *Device) Wakeup() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.wakeup
}

// Epoch returns the monotonically increasing device generation ID.
func (d *Device) Epoch() uint64 {
	if d == nil {
		return 0
	}
	return d.epoch
}

// SupportsSyncMapRead reports false because browser GPUBuffer.mapAsync is asynchronous.
func (d *Device) SupportsSyncMapRead() bool { return false }

// FlushCount returns the total number of executor.flush calls issued by d.
func (d *Device) FlushCount() uint64 {
	if d == nil {
		return 0
	}
	return d.flushCount.Load()
}

// LiveJSFuncs returns the number of active resident js.Func callbacks held by d.
func (d *Device) LiveJSFuncs() int {
	if d == nil {
		return 0
	}
	return int(d.liveFuncCnt.Load())
}

// PushErrorScope forwards device.pushErrorScope(filter) on the browser executor.
func (d *Device) PushErrorScope(filter string) error {
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if d.enc.hasPending() {
		if err := d.flush(); err != nil {
			return err
		}
		if !d.openAndOK() {
			return d.closedOrFaultErr()
		}
	}
	if errMsg := d.exec.Call("pushErrorScope", filter).String(); errMsg != "" {
		return errors.New(errMsg)
	}
	return nil
}

// PopErrorScope forwards device.popErrorScope() and waits for completion.
func (d *Device) PopErrorScope(ctx context.Context) error {
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if d.enc.hasPending() {
		if err := d.flush(); err != nil {
			return err
		}
		if !d.openAndOK() {
			return d.closedOrFaultErr()
		}
	}
	reqID, ch, err := d.registerAsyncIfOpen()
	if err != nil {
		return err
	}
	d.exec.Call("popErrorScope", reqID)
	var doneCh <-chan struct{}
	if ctx != nil {
		doneCh = ctx.Done()
	}
	select {
	case res := <-ch:
		if !res.ok {
			if res.err != nil {
				return res.err
			}
			msg := res.payload.String()
			if msg == "" {
				msg = "gpu/browser: error scope reported error"
			}
			return errors.New(msg)
		}
		return nil
	case <-doneCh:
		d.removeAsync(reqID)
		return ctx.Err()
	}
}

func (d *Device) flush() error {
	defer d.enc.reset()
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if !d.enc.hasPending() {
		return nil
	}
	var cmdPtr, stagingPtr uintptr
	cmdBuf := d.enc.cmdBuf
	stagingBuf := d.enc.stagingBuf
	cmdLen := len(cmdBuf)
	stagingLen := len(stagingBuf)
	if cmdLen > 0 {
		cmdPtr = uintptr(unsafe.Pointer(unsafe.SliceData(cmdBuf)))
	}
	if stagingLen > 0 {
		stagingPtr = uintptr(unsafe.Pointer(unsafe.SliceData(stagingBuf)))
	}
	d.flushCount.Add(1)
	errMsg := d.exec.Call("flush", cmdPtr, cmdLen, stagingPtr, stagingLen).String()
	runtime.KeepAlive(cmdBuf)
	runtime.KeepAlive(stagingBuf)
	if errMsg != "" {
		err := errors.New(errMsg)
		d.recordFault(webgpu.StageDevice, false, err)
		return d.Fault()
	}
	return nil
}

func (d *Device) writeDirect(kind uint32, handle uint64, offsetOrMip uint64, data []byte, metaPtr uintptr, metaLen int) error {
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if len(data) == 0 {
		return nil
	}
	dataPtr := uintptr(unsafe.Pointer(unsafe.SliceData(data)))
	errMsg := d.exec.Call("writeDirect", kind, float64(handle), float64(offsetOrMip), dataPtr, len(data), metaPtr, metaLen).String()
	runtime.KeepAlive(data)
	if errMsg != "" {
		err := errors.New(errMsg)
		d.recordFault(webgpu.StageDevice, false, err)
		return d.Fault()
	}
	return nil
}

func (d *Device) syncCall(op uint32, arg []byte, out []byte) (int, error) {
	if d == nil || d.closeState.Load() != closeOpen {
		return 0, ErrDeviceClosed
	}
	var argPtr, outPtr uintptr
	if len(arg) > 0 {
		argPtr = uintptr(unsafe.Pointer(unsafe.SliceData(arg)))
	}
	if len(out) > 0 {
		outPtr = uintptr(unsafe.Pointer(unsafe.SliceData(out)))
	}
	code := int32(d.exec.Call("syncCall", op, argPtr, len(arg), outPtr, len(out)).Int())
	runtime.KeepAlive(arg)
	runtime.KeepAlive(out)
	return decodeSyncErrResult(code, out)
}

// WaitIdle flushes pending commands and waits for submitted GPU work to complete.
func (d *Device) WaitIdle() {
	if !d.openAndOK() {
		return
	}
	if err := d.flush(); err != nil {
		return
	}
	reqID, ch, err := d.registerAsyncIfOpen()
	if err != nil {
		return
	}
	d.exec.Call("waitIdle", reqID)
	res := <-ch
	if !res.ok && d.openAndOK() {
		if res.err != nil {
			d.recordFault(webgpu.StageDevice, false, res.err)
			return
		}
		msg := res.payload.String()
		if msg == "" {
			msg = "gpu/browser: waitIdle failed"
		}
		d.recordFault(webgpu.StageDevice, false, errors.New(msg))
	}
}

// PollCallbacks flushes pending commands at entry and exit (when callbacks were
// delivered) and delivers queued MapRead completions one by one without holding
// d.mu. If a callback panics, remaining completions stay queued.
func (d *Device) PollCallbacks() int {
	if d == nil || d.closeState.Load() == closeClosed {
		return 0
	}
	if d.openAndOK() && d.enc.hasPending() {
		_ = d.flush()
	}
	delivered := 0
	for {
		item, ok := d.popCompletedMap()
		if !ok {
			break
		}
		delivered++
		if item.done != nil {
			item.done(item.data, item.err)
		}
	}
	if delivered > 0 && d.openAndOK() && d.enc.hasPending() {
		_ = d.flush()
	}
	return delivered
}

func (d *Device) popCompletedMap() (mapCompletion, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.completedMaps) == 0 {
		return mapCompletion{}, false
	}
	item := d.completedMaps[0]
	d.completedMaps[0] = mapCompletion{}
	d.completedMaps = d.completedMaps[1:]
	if len(d.completedMaps) == 0 {
		d.completedMaps = nil
	}
	return item, true
}

// Close idempotently disposes the executor, delivers ErrDeviceClosed to every
// remaining pending MapRead callback (protected individually against panics),
// releases all 4 resident js.Func callbacks, and rethrows the first panic.
func (d *Device) Close() {
	if d == nil {
		return
	}
	if !d.closeState.CompareAndSwap(closeOpen, closeClosing) {
		return
	}
	var firstPanic any
	hasPanic := false
	defer func() {
		d.releaseJSFuncs()
		d.closeState.Store(closeClosed)
		d.signalWakeup()
		if hasPanic {
			panic(firstPanic)
		}
	}()

	d.invokeDisposeSafe(&firstPanic, &hasPanic)
	deliveries, waiters := d.drainStateForClose()
	d.enc.releaseBuffers()
	for _, ch := range waiters {
		select {
		case ch <- asyncResult{ok: false, err: ErrDeviceClosed}:
		default:
		}
	}
	for _, item := range deliveries {
		deliverMapSafe(item, &firstPanic, &hasPanic)
	}
}

func (d *Device) invokeDisposeSafe(firstPanic *any, hasPanic *bool) {
	defer func() {
		if r := recover(); r != nil && !*hasPanic {
			*firstPanic = r
			*hasPanic = true
		}
	}()
	if d.exec.Type() == js.TypeObject && !d.exec.IsNull() {
		d.exec.Call("dispose")
	}
}

func (d *Device) drainStateForClose() ([]mapCompletion, []chan asyncResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	total := len(d.completedMaps) + len(d.pendingMaps)
	var deliveries []mapCompletion
	if total > 0 {
		deliveries = make([]mapCompletion, 0, total)
		deliveries = append(deliveries, d.completedMaps...)
		for reqID, done := range d.pendingMaps {
			delete(d.pendingMaps, reqID)
			deliveries = append(deliveries, mapCompletion{done: done, err: ErrDeviceClosed})
		}
		d.completedMaps = nil
	}
	var waiters []chan asyncResult
	if len(d.pendingAsync) > 0 {
		waiters = make([]chan asyncResult, 0, len(d.pendingAsync))
		for reqID, ch := range d.pendingAsync {
			delete(d.pendingAsync, reqID)
			waiters = append(waiters, ch)
		}
	}
	return deliveries, waiters
}

func deliverMapSafe(item mapCompletion, firstPanic *any, hasPanic *bool) {
	if item.done == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil && !*hasPanic {
			*firstPanic = r
			*hasPanic = true
		}
	}()
	item.done(item.data, item.err)
}

func (d *Device) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateBuffer(h, desc)
	return webgpu.Buffer(h)
}

func (d *Device) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	if !d.openAndOK() {
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateTexture(h, desc)
	return webgpu.Texture(h)
}

func (d *Device) CreateTextureView(tex webgpu.Texture) webgpu.TextureView {
	if !d.openAndOK() || tex == 0 {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateTextureView(h, tex)
	return webgpu.TextureView(h)
}

func (d *Device) CreateSampler(desc webgpu.SamplerDescriptor) webgpu.Sampler {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateSampler(h, desc)
	return webgpu.Sampler(h)
}

func (d *Device) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateShaderModule(h, desc)
	return webgpu.ShaderModule(h)
}

func (d *Device) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	if err := d.enc.encodeCreateBindGroupLayout(h, desc); err != nil {
		d.recordFault(webgpu.StageDevice, false, err)
		return 0
	}
	return webgpu.BindGroupLayout(h)
}

func (d *Device) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	if err := d.enc.encodeCreatePipelineLayout(h, desc); err != nil {
		d.recordFault(webgpu.StageDevice, false, err)
		return 0
	}
	return webgpu.PipelineLayout(h)
}

func (d *Device) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	if err := d.enc.encodeCreateBindGroup(h, desc); err != nil {
		d.recordFault(webgpu.StageDevice, false, err)
		return 0
	}
	return webgpu.BindGroup(h)
}

func (d *Device) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	if !d.openAndOK() {
		return 0
	}
	if desc.Format == webgpu.TextureFormatRGBA16Float && !d.supportsRGBA16Float {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeCreateRenderPipeline(h, desc)
	return webgpu.RenderPipeline(h)
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	if !d.openAndOK() {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeHandleOp(opCreateCommandEncoder, h)
	return webgpu.CommandEncoder(h)
}

func (d *Device) releaseHandle(op uint8, handle uint64) {
	if !d.openAndOK() || handle == 0 {
		return
	}
	d.enc.encodeHandleOp(op, handle)
}

func (d *Device) ReleaseBuffer(h webgpu.Buffer)   { d.releaseHandle(opReleaseBuffer, uint64(h)) }
func (d *Device) ReleaseTexture(h webgpu.Texture) { d.releaseHandle(opReleaseTexture, uint64(h)) }
func (d *Device) ReleaseTextureView(h webgpu.TextureView) {
	d.releaseHandle(opReleaseTextureView, uint64(h))
}
func (d *Device) ReleaseSampler(h webgpu.Sampler) { d.releaseHandle(opReleaseSampler, uint64(h)) }
func (d *Device) ReleaseShaderModule(h webgpu.ShaderModule) {
	d.releaseHandle(opReleaseShaderModule, uint64(h))
}
func (d *Device) ReleaseBindGroupLayout(h webgpu.BindGroupLayout) {
	d.releaseHandle(opReleaseBindGroupLayout, uint64(h))
}
func (d *Device) ReleasePipelineLayout(h webgpu.PipelineLayout) {
	d.releaseHandle(opReleasePipelineLayout, uint64(h))
}
func (d *Device) ReleaseBindGroup(h webgpu.BindGroup) { d.releaseHandle(opReleaseBindGroup, uint64(h)) }
func (d *Device) ReleaseRenderPipeline(h webgpu.RenderPipeline) {
	d.releaseHandle(opReleaseRenderPipeline, uint64(h))
}
func (d *Device) ReleaseCommandEncoder(h webgpu.CommandEncoder) {
	d.releaseHandle(opReleaseCommandEncoder, uint64(h))
}
func (d *Device) ReleaseCommandBuffer(h webgpu.CommandBuffer) {
	d.releaseHandle(opReleaseCommandBuffer, uint64(h))
}

func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	if !d.openAndOK() || buffer == 0 || len(data) == 0 {
		return
	}
	if offset > maxJSSafeInt {
		d.recordFault(webgpu.StageDevice, false, errInvalidOffset)
		return
	}
	off, length, staged, err := d.enc.stageBytes(data, d.flush, func(raw []byte) error {
		return d.writeDirect(writeDirectBuffer, uint64(buffer), offset, raw, 0, 0)
	})
	if err != nil {
		if d.Fault() == nil {
			d.recordFault(webgpu.StageDevice, false, err)
		}
		return
	}
	if staged {
		d.enc.encodeWriteBuffer(buffer, offset, off, length)
	}
}

func (d *Device) WriteTexture(dst webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	if !d.openAndOK() || dst.Texture == 0 || len(data) == 0 {
		return
	}
	if layout.Offset > maxJSSafeInt {
		d.recordFault(webgpu.StageDevice, false, errInvalidOffset)
		return
	}
	off, length, staged, err := d.enc.stageBytes(data, d.flush, func(raw []byte) error {
		var meta [writeTextureMetaSize]byte
		encodeWriteTextureMeta(&meta, dst.Origin, layout, size)
		metaPtr := uintptr(unsafe.Pointer(&meta[0]))
		err := d.writeDirect(writeDirectTexture, uint64(dst.Texture), 0, raw, metaPtr, len(meta))
		runtime.KeepAlive(&meta)
		return err
	})
	if err != nil {
		if d.Fault() == nil {
			d.recordFault(webgpu.StageDevice, false, err)
		}
		return
	}
	if staged {
		d.enc.encodeWriteTexture(dst, layout, size, off, length)
	}
}

func (d *Device) Submit(cmd webgpu.CommandBuffer) {
	if !d.openAndOK() {
		return
	}
	if cmd == 0 {
		d.enc.encodeFlushWrites()
		_ = d.flush()
		return
	}
	nextSeq := d.submittedSeq + 1
	d.enc.encodeSubmit(cmd, nextSeq)
	if err := d.flush(); err != nil {
		return
	}
	d.submittedSeq = nextSeq
}

func (d *Device) CopyTextureToTexture(enc webgpu.CommandEncoder, src, dst webgpu.TextureCopy, size webgpu.Extent3D) {
	if !d.openAndOK() || enc == 0 || src.Texture == 0 || dst.Texture == 0 {
		return
	}
	d.enc.encodeCopyTextureToTexture(enc, src, dst, size)
}

func (d *Device) CopyTextureToBuffer(enc webgpu.CommandEncoder, src webgpu.TextureCopy, dst webgpu.BufferCopy, size webgpu.Extent3D) {
	if !d.openAndOK() || enc == 0 || src.Texture == 0 || dst.Buffer == 0 {
		return
	}
	d.enc.encodeCopyTextureToBuffer(enc, src, dst, size)
}

func (d *Device) BeginRenderPass(enc webgpu.CommandEncoder, desc webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	if !d.openAndOK() || enc == 0 || desc.ColorAttachment.View == 0 {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeBeginRenderPass(h, enc, desc)
	return webgpu.RenderPassEncoder(h)
}

func (d *Device) Finish(enc webgpu.CommandEncoder) webgpu.CommandBuffer {
	if !d.openAndOK() || enc == 0 {
		return 0
	}
	h := d.enc.allocHandle()
	d.enc.encodeFinish(h, enc)
	return webgpu.CommandBuffer(h)
}

func (d *Device) SetPipeline(pass webgpu.RenderPassEncoder, pipe webgpu.RenderPipeline) {
	if !d.openAndOK() || pass == 0 || pipe == 0 {
		return
	}
	d.enc.encodeSetPipeline(pass, pipe)
}

func (d *Device) SetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	if !d.openAndOK() || pass == 0 || group == 0 {
		return
	}
	d.enc.encodeSetBindGroup(pass, index, group)
}

func (d *Device) SetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buf webgpu.Buffer, offset, size uint64) {
	if !d.openAndOK() || pass == 0 || buf == 0 {
		return
	}
	d.enc.encodeSetVertexBuffer(pass, slot, buf, offset, size)
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	if !d.openAndOK() || pass == 0 {
		return
	}
	d.enc.encodeSetScissorRect(pass, x, y, width, height)
}

func (d *Device) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	if !d.openAndOK() || pass == 0 {
		return
	}
	d.enc.encodeDraw(pass, vertexCount, instanceCount, firstVertex, firstInstance)
}

func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	if !d.openAndOK() || pass == 0 {
		return
	}
	d.enc.encodeHandleOp(opEndRenderPass, uint64(pass))
}

// MapRead initiates an asynchronous GPUBuffer.mapAsync read. Completions are
// queued and delivered once on the owning thread during PollCallbacks or Close.
func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if done == nil {
		return
	}
	if !d.openAndOK() {
		done(nil, d.closedOrFaultErr())
		return
	}
	if buffer == 0 {
		done(nil, errors.New("gpu/browser: zero buffer handle"))
		return
	}
	if offset > maxJSSafeInt {
		done(nil, errInvalidOffset)
		return
	}
	sizeParam, err := mapReadSizeParam(size)
	if err != nil {
		done(nil, err)
		return
	}
	if err := d.flush(); err != nil {
		done(nil, err)
		return
	}
	d.mu.Lock()
	if !d.openAndOK() {
		retErr := d.closedOrFaultErrLocked()
		d.mu.Unlock()
		done(nil, retErr)
		return
	}
	reqID := d.nextReqID
	d.nextReqID++
	d.pendingMaps[reqID] = done
	d.mu.Unlock()

	d.exec.Call("mapRead", reqID, float64(buffer), float64(offset), sizeParam)
}

func (d *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if !d.openAndOK() {
		return 0, webgpu.WrapStage(webgpu.StageSurface, d.closedOrFaultErr())
	}
	if target.Kind != platform.SurfaceCanvas {
		return 0, webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("gpu/browser: unsupported surface kind %d", target.Kind))
	}
	if err := validateCanvasID(target.CanvasID); err != nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	h := d.enc.allocHandle()
	n := encodeSyncTwoU64((*[16]byte)(d.syncArgBuf[:16]), h, target.CanvasID)
	if _, err := d.syncCall(syncOpCreateSurface, d.syncArgBuf[:n], d.syncOutBuf[:]); err != nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	return webgpu.Surface(h), nil
}

func (d *Device) SurfaceCapabilities(s webgpu.Surface) webgpu.SurfaceCapabilities {
	if !d.openAndOK() || s == 0 {
		return webgpu.SurfaceCapabilities{}
	}
	n := encodeSyncHandle((*[8]byte)(d.syncArgBuf[:8]), uint64(s))
	outLen, err := d.syncCall(syncOpSurfaceCapabilities, d.syncArgBuf[:n], d.syncOutBuf[:])
	if err != nil {
		return webgpu.SurfaceCapabilities{}
	}
	caps, err := decodeSurfaceCapabilities(d.syncOutBuf[:outLen])
	if err != nil {
		return webgpu.SurfaceCapabilities{}
	}
	return caps
}

// ConfigureSurface applies cfg without poisoning the shared Device on
// recoverable color-space rejection. Callers that need the rejection error
// should use ConfigureSurfaceColor.
func (d *Device) ConfigureSurface(s webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	_ = d.ConfigureSurfaceColor(s, cfg)
}

func (d *Device) ConfigureSurfaceColor(s webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
	if !d.openAndOK() {
		return d.closedOrFaultErr()
	}
	if s == 0 {
		return errors.New("gpu/browser: zero surface handle")
	}
	if !webgpu.IsValidSurfaceColorPair(cfg.Format, cfg.ColorSpace) {
		return fmt.Errorf("%w: invalid format=%v colorSpace=%v", webgpu.ErrSurfaceConfigRejected, cfg.Format, cfg.ColorSpace)
	}
	n := encodeSyncConfigureSurface((*[syncSurfaceConfigSize]byte)(d.syncArgBuf[:syncSurfaceConfigSize]), s, cfg)
	outLen, err := d.syncCall(syncOpConfigureSurface, d.syncArgBuf[:n], d.syncOutBuf[:])
	if err != nil {
		d.recordFault(webgpu.StageSurface, false, err)
		return d.Fault()
	}
	if outLen == 0 {
		return nil
	}
	cfgErr := decodeSyncConfigureResult(d.syncOutBuf[:outLen])
	if errors.Is(cfgErr, webgpu.ErrSurfaceConfigRejected) {
		// Per-surface color rejection or rollback must not poison the shared Device.
		return cfgErr
	}
	if cfgErr != nil {
		d.recordFault(webgpu.StageSurface, false, cfgErr)
		return d.Fault()
	}
	return nil
}

func (d *Device) UnconfigureSurface(s webgpu.Surface) {
	if d == nil || d.closeState.Load() != closeOpen || s == 0 {
		return
	}
	n := encodeSyncHandle((*[8]byte)(d.syncArgBuf[:8]), uint64(s))
	_, _ = d.syncCall(syncOpUnconfigureSurface, d.syncArgBuf[:n], d.syncOutBuf[:])
}

func (d *Device) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if !d.openAndOK() || s == 0 {
		return 0, webgpu.SurfaceStatusError
	}
	texHandle := d.enc.allocHandle()
	n := encodeSyncTwoU64((*[16]byte)(d.syncArgBuf[:16]), uint64(s), texHandle)
	outLen, err := d.syncCall(syncOpCurrentTexture, d.syncArgBuf[:n], d.syncOutBuf[:])
	if err != nil {
		return 0, webgpu.SurfaceStatusError
	}
	status, err := decodeSyncStatus(d.syncOutBuf[:outLen])
	if err != nil {
		return 0, webgpu.SurfaceStatusError
	}
	return webgpu.Texture(texHandle), status
}

func (d *Device) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	if !d.openAndOK() || s == 0 {
		return webgpu.SurfaceStatusError
	}
	n := encodeSyncHandle((*[8]byte)(d.syncArgBuf[:8]), uint64(s))
	outLen, err := d.syncCall(syncOpPresent, d.syncArgBuf[:n], d.syncOutBuf[:])
	if err != nil {
		return webgpu.SurfaceStatusError
	}
	status, err := decodeSyncStatus(d.syncOutBuf[:outLen])
	if err != nil {
		return webgpu.SurfaceStatusError
	}
	return status
}

func (d *Device) ReleaseSurface(s webgpu.Surface) {
	if d == nil || d.closeState.Load() != closeOpen || s == 0 {
		return
	}
	n := encodeSyncHandle((*[8]byte)(d.syncArgBuf[:8]), uint64(s))
	_, _ = d.syncCall(syncOpReleaseSurface, d.syncArgBuf[:n], d.syncOutBuf[:])
}
