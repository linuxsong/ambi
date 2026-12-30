//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

var (
	_ webgpu.Device              = (*Device)(nil)
	_ webgpu.RenderDevice        = (*Device)(nil)
	_ webgpu.SurfaceDevice       = (*Device)(nil)
	_ webgpu.SubmissionTracker   = (*Device)(nil)
	_ webgpu.DeviceEpochProvider = (*Device)(nil)
)

type deferredObj struct {
	seq uint64
	obj uintptr
}

type bufferRes struct {
	mtlBuf        uintptr
	contents      unsafe.Pointer
	size          uint64
	usage         webgpu.BufferUsage
	lastSubmitSeq uint64
	mappedCount   uint32
	released      bool
}

type textureRes struct {
	mtlTex        uintptr
	drawable      uintptr     // retained CAMetalDrawable for acquired surface textures
	surface       *surfaceRes // owning surface while drawable != 0
	width, height uint32
	format        webgpu.TextureFormat
	bpp           uint64
	usage         webgpu.TextureUsage
	lastSubmitSeq uint64
}

type textureViewRes struct {
	tex    *textureRes
	mtlTex uintptr // retained reference to tex.mtlTex
}

type samplerRes struct {
	mtlSamp       uintptr
	lastSubmitSeq uint64
}

type shaderModuleRes struct {
	mtlLib uintptr
	spec   shaderModuleSpec
}

type bindGroupLayoutRes struct {
	entries []webgpu.BindGroupLayoutEntry
}

type pipelineLayoutRes struct {
	groups []*bindGroupLayoutRes
}

const maxBindGroupEntries = 4

var _ [maxBindGroupEntries]webgpu.BindGroupEntry = webgpu.BindGroupDescriptor{}.Entries

type boundEntry struct {
	binding    uint32
	kind       bindingKind
	visibility webgpu.ShaderStage
	mtlObj     uintptr // retained MTLBuffer / MTLTexture / MTLSamplerState
	offset     uint64
	size       uint64
	seqPtr     *uint64 // points to underlying buffer/texture/sampler lastSubmitSeq
}

type boundGroupSnapshot struct {
	group   *bindGroupRes
	layout  *bindGroupLayoutRes
	entries [maxBindGroupEntries]boundEntry
	count   uint8
}

func (s *boundGroupSnapshot) releaseWith(rt *mtlRuntime, c *objcCaller) {
	for i := 0; i < int(s.count); i++ {
		rt.releaseWith(c, s.entries[i].mtlObj)
	}
	*s = boundGroupSnapshot{}
}

type bindGroupRes struct {
	layout        *bindGroupLayoutRes
	entries       []boundEntry
	lastSubmitSeq uint64
}

type pipelineRes struct {
	mtlPipe           uintptr
	layout            *pipelineLayoutRes
	bindings          []metalBindingTarget
	arrayStride       uint64
	needsVertexBuffer bool
	vertexBufferIndex uint32
	maxVertexEnd      uint32
	colorFormat       webgpu.TextureFormat
	lastSubmitSeq     uint64
}

const (
	inlineTouchedCap      = 64
	maxPooledEncodingObjs = 8
)

type encoderRes struct {
	mtlCmdBuf     uintptr
	finished      bool
	activePass    *renderPassRes
	inlineTouched [inlineTouchedCap]*uint64
	touched       []*uint64
	touchedSet    map[*uint64]struct{}
}

func (e *encoderRes) touch(seqPtr *uint64) {
	if seqPtr == nil {
		return
	}
	if e.touchedSet != nil {
		if _, ok := e.touchedSet[seqPtr]; ok {
			return
		}
		e.touchedSet[seqPtr] = struct{}{}
		e.touched = append(e.touched, seqPtr)
		return
	}
	if slices.Contains(e.touched, seqPtr) {
		return
	}
	if len(e.touched) == len(e.inlineTouched) {
		e.touchedSet = make(map[*uint64]struct{}, len(e.touched)+16)
		for _, p := range e.touched {
			e.touchedSet[p] = struct{}{}
		}
		e.touchedSet[seqPtr] = struct{}{}
	}
	e.touched = append(e.touched, seqPtr)
}

func (e *encoderRes) closeActivePassLocked(d *Device) {
	rp := e.activePass
	if rp == nil {
		return
	}
	e.activePass = nil
	delete(d.handles, rp.id)
	c := &d.ffi.caller
	if rp.mtlEnc != 0 {
		d.rt.msgVoidWith(c, rp.mtlEnc, d.rt.selEndEncoding)
		d.rt.releaseWith(c, rp.mtlEnc)
		rp.mtlEnc = 0
	}
	rp.releaseBoundRefsLocked(d.rt, c)
	d.recycleRenderPassLocked(rp)
}

type cmdBufRes struct {
	mtlCmdBuf     uintptr
	submitted     bool
	inlineTouched [inlineTouchedCap]*uint64
	touched       []*uint64
	lastSubmitSeq uint64
}

type passDescCache struct {
	rpd           uintptr // retained MTLRenderPassDescriptor
	colorAtt0     uintptr // borrowed colorAttachments[0] owned by rpd
	clearColor    webgpu.Color
	hasClearColor bool
}

type encodingPool struct {
	encoders []*encoderRes
	passes   []*renderPassRes
	cmdBufs  []*cmdBufRes
	passDesc passDescCache
}

type appliedBufferSlot struct {
	obj uintptr
	off uint64
}

type encoderSlotState struct {
	vsBuf      [32]appliedBufferSlot
	fsBuf      [32]appliedBufferSlot
	vsTex      [32]uintptr
	fsTex      [32]uintptr
	vsSamp     [16]uintptr
	fsSamp     [16]uintptr
	scissor    mtlScissorRect
	hasScissor bool
}

type renderPassRes struct {
	id                uint64
	enc               *encoderRes
	mtlEnc            uintptr
	rtWidth, rtHeight uint32
	rtFormat          webgpu.TextureFormat

	boundPipe     *pipelineRes
	boundPipeObj  uintptr // retained MTLRenderPipelineState
	boundGroups   [2]boundGroupSnapshot
	boundVBuf     *bufferRes
	boundVBufObj  uintptr // retained MTLBuffer
	vbufOffset    uint64
	vbufBoundSize uint64

	appliedPipe       *pipelineRes
	appliedGroups     [2]*bindGroupRes
	appliedSlots      encoderSlotState
	pendingScissor    mtlScissorRect
	hasPendingScissor bool
	vbufDirty         bool
}

func (rp *renderPassRes) setPipelineLocked(rt *mtlRuntime, c *objcCaller, p *pipelineRes) {
	nextObj := rt.retainWith(c, p.mtlPipe)
	rt.releaseWith(c, rp.boundPipeObj)
	rp.boundPipe = p
	rp.boundPipeObj = nextObj
}

func (rp *renderPassRes) setVertexBufferLocked(rt *mtlRuntime, c *objcCaller, buf *bufferRes, offset, boundSize uint64) {
	nextObj := rt.retainWith(c, buf.mtlBuf)
	rt.releaseWith(c, rp.boundVBufObj)
	rp.boundVBuf = buf
	rp.boundVBufObj = nextObj
	rp.vbufOffset = offset
	rp.vbufBoundSize = boundSize
}

func (rp *renderPassRes) setBindGroupLocked(rt *mtlRuntime, c *objcCaller, index uint32, bg *bindGroupRes) {
	next := boundGroupSnapshot{
		group:  bg,
		layout: bg.layout,
		count:  uint8(len(bg.entries)),
	}
	for i := range bg.entries {
		next.entries[i] = bg.entries[i]
		rt.retainWith(c, next.entries[i].mtlObj)
	}
	rp.boundGroups[index].releaseWith(rt, c)
	rp.boundGroups[index] = next
	rp.appliedGroups[index] = nil
}

func (rp *renderPassRes) releaseBoundRefsLocked(rt *mtlRuntime, c *objcCaller) {
	rt.releaseWith(c, rp.boundPipeObj)
	rt.releaseWith(c, rp.boundVBufObj)
	for i := range rp.boundGroups {
		rp.boundGroups[i].releaseWith(rt, c)
	}
	rp.boundPipe, rp.boundPipeObj = nil, 0
	rp.boundVBuf, rp.boundVBufObj = nil, 0
	rp.vbufOffset, rp.vbufBoundSize = 0, 0
	rp.appliedPipe = nil
	rp.appliedGroups = [2]*bindGroupRes{}
	rp.appliedSlots = encoderSlotState{}
	rp.pendingScissor = mtlScissorRect{}
	rp.hasPendingScissor = false
	rp.vbufDirty = false
}

type mappedReadNode struct {
	buf  *bufferRes
	prev *mappedReadNode
}

type completionFault struct {
	stage   webgpu.Stage
	errCode int64
	errDesc string
}

type inFlightSlot struct {
	seq            uint64
	cb             uintptr // retained MTLCommandBuffer
	done           bool
	faultRecording bool
	faultReported  bool
	status         uint64
	errCode        int64
	errDesc        string
	hasTestErr     bool
	dropped        bool
}

type inFlightRing struct {
	mu              sync.Mutex
	cond            *sync.Cond
	slots           [maxInFlightLimit]inFlightSlot
	head            int
	count           int
	cap             int
	completedSeq    uint64
	completedAtomic atomic.Uint64
	deferred        []deferredObj
	closed          bool
	wakeCh          chan struct{}
}

func (r *inFlightRing) init(maxInFlight int) {
	r.cap = normalizeMaxInFlight(maxInFlight)
	r.cond = sync.NewCond(&r.mu)
	r.wakeCh = make(chan struct{}, 1)
}

func (r *inFlightRing) headDroppedLocked() bool {
	return r.count > 0 && r.slots[r.head].dropped
}

func (r *inFlightRing) pushLocked(slot inFlightSlot) {
	idx := (r.head + r.count) % r.cap
	r.slots[idx] = slot
	r.count++
}

func (r *inFlightRing) findLocked(seq uint64) *inFlightSlot {
	for i := 0; i < r.count; i++ {
		idx := (r.head + i) % r.cap
		if r.slots[idx].seq == seq {
			return &r.slots[idx]
		}
	}
	return nil
}

func (r *inFlightRing) popHeadSlotLocked(toRelease []uintptr) []uintptr {
	s := &r.slots[r.head]
	if s.cb != 0 {
		toRelease = append(toRelease, s.cb)
	}
	if s.seq > r.completedSeq {
		r.completedSeq = s.seq
		r.completedAtomic.Store(s.seq)
	}
	r.slots[r.head] = inFlightSlot{}
	r.head = (r.head + 1) % r.cap
	r.count--
	return toRelease
}

func (r *inFlightRing) flushDeferredLocked(toRelease []uintptr) []uintptr {
	kept := r.deferred[:0]
	for _, item := range r.deferred {
		if item.seq <= r.completedSeq {
			toRelease = append(toRelease, item.obj)
		} else {
			kept = append(kept, item)
		}
	}
	r.deferred = kept
	return toRelease
}

func (r *inFlightRing) flushAllDeferredLocked(toRelease []uintptr) []uintptr {
	for _, item := range r.deferred {
		toRelease = append(toRelease, item.obj)
	}
	r.deferred = nil
	return toRelease
}

type deviceCloseState uint32

const (
	deviceOpen                 deviceCloseState = iota
	deviceClosingDraining                       // Close() in progress: draining in-flight GPU work & completion handlers
	deviceClosingAwaitingReads                  // GPU & handlers drained; waiting for active MapRead callbacks to finish
	deviceClosed                                // finishCloseLocked() completed; all native handles released
)

type deviceHealthState uint32

const (
	deviceHealthy deviceHealthState = iota
	deviceFaulted
	deviceLost
)

var deviceRegistry = struct {
	mu      sync.RWMutex
	nextID  atomic.Uint64
	devices map[uint64]*Device
}{
	devices: make(map[uint64]*Device),
}

// Device implements webgpu.Device (RenderDevice and SurfaceDevice) over Apple
// Metal using a bounded in-flight command submission ring without CGO.
type Device struct {
	mu     sync.Mutex
	rt     *mtlRuntime
	id     uint64
	epoch  uint64
	device uintptr
	queue  uintptr
	info   webgpu.AdapterInfo
	report *OpenReport
	maxBuf uint64

	faultMu     sync.RWMutex
	fault       error
	healthState atomic.Uint32 // deviceHealthState

	closeState atomic.Uint32 // deviceCloseState

	nextHandle uint64
	handles    map[uint64]any

	nextSeq             uint64
	lastSubSeq          atomic.Uint64
	inFlight            inFlightRing
	present             presentTracker
	reading             *mappedReadNode
	activeHandlers      sync.WaitGroup
	closeOnce           sync.Once
	closeCh             chan struct{}
	unregisterFFIWakeup func()

	leakedOnClose          int
	testCmdErrCode         int64
	testDropNextCompletion bool

	// Reusable encoding objects and cached render pass descriptor guarded by d.mu.
	pool encodingPool

	// Reusable FFI call argument buffer and C-heap ABI scratch guarded by d.mu.
	ffi struct {
		caller  objcCaller
		scratch abiScratchBlock
	}
}

func newMetalDevice(rt *mtlRuntime, mtlDev, queue uintptr, scratch abiScratchBlock, info webgpu.AdapterInfo, maxBuf uint64, maxInFlight int, rep *OpenReport) *Device {
	id := deviceRegistry.nextID.Add(1)
	d := &Device{
		rt:         rt,
		id:         id,
		epoch:      id,
		device:     mtlDev,
		queue:      queue,
		info:       info,
		report:     rep,
		maxBuf:     maxBuf,
		nextHandle: 1,
		handles:    make(map[uint64]any, 64),
		nextSeq:    1,
		closeCh:    make(chan struct{}),
	}
	d.ffi.scratch = scratch
	d.inFlight.init(maxInFlight)
	d.present.init(maxInFlight)
	d.unregisterFFIWakeup = platform.RegisterFFITripWakeup(d.wakeOnFFITrip)
	deviceRegistry.mu.Lock()
	deviceRegistry.devices[id] = d
	deviceRegistry.mu.Unlock()
	return d
}

// wakeOnFFITrip broadcasts pure-Go condition variables on FFI fatal trip so
// waiters exit promptly without making any FFI call.
func (d *Device) wakeOnFFITrip() {
	if d == nil {
		return
	}
	d.inFlight.mu.Lock()
	if d.inFlight.cond != nil {
		d.inFlight.cond.Broadcast()
	}
	d.inFlight.mu.Unlock()
	d.present.mu.Lock()
	if d.present.cond != nil {
		d.present.cond.Broadcast()
	}
	d.present.mu.Unlock()
	d.signalWakeup()
}

// MaxInFlight returns the configured in-flight command buffer limit.
func (d *Device) MaxInFlight() int {
	if d == nil {
		return 0
	}
	return d.inFlight.cap
}

// Epoch returns the monotonically increasing instance epoch for this device.
func (d *Device) Epoch() uint64 {
	if d == nil {
		return 0
	}
	return d.epoch
}

// CompletedSeq returns the contiguous completed command buffer sequence prefix
// without locking.
func (d *Device) CompletedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.inFlight.completedAtomic.Load()
}

// Closed reports whether Close has been initiated on d (or d is nil) without locking.
func (d *Device) Closed() bool {
	if d == nil {
		return true
	}
	return d.closeStateValue() != deviceOpen
}

func (d *Device) closeStateValue() deviceCloseState {
	if d == nil {
		return deviceClosed
	}
	return deviceCloseState(d.closeState.Load())
}

func (d *Device) isFaulted() bool {
	return d != nil && d.healthState.Load() != uint32(deviceHealthy)
}

func (d *Device) isLost() bool {
	return d != nil && d.healthState.Load() == uint32(deviceLost)
}

// LastSubmittedSeq returns the sequence number of the most recent non-zero submission.
func (d *Device) LastSubmittedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.lastSubSeq.Load()
}

// Wakeup returns a non-blocking notification channel signaled on GPU completions,
// device faults, or device close. It enforces a single-consumer contract: a single
// owner must drain this channel and fan out notifications if multiple waiters exist.
func (d *Device) Wakeup() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.inFlight.wakeCh
}

func (d *Device) signalWakeup() {
	if d == nil {
		return
	}
	select {
	case d.inFlight.wakeCh <- struct{}{}:
	default:
	}
}

// OpenReport returns the diagnostic snapshot captured when d was opened.
func (d *Device) OpenReport() *OpenReport {
	if d == nil {
		return nil
	}
	return d.report
}

func (d *Device) AdapterInfo() webgpu.AdapterInfo {
	if d == nil {
		return webgpu.AdapterInfo{}
	}
	return d.info
}

func (d *Device) Fault() error {
	if d == nil {
		return nil
	}
	d.faultMu.RLock()
	err := d.fault
	d.faultMu.RUnlock()
	return err
}

func (d *Device) DeviceLost() bool {
	return d.isLost()
}

// DestroyForTest marks the device lost for integration tests.
func (d *Device) DestroyForTest() error {
	if d != nil {
		d.recordFault(webgpu.StageDeviceLost, errors.New("gpu: Metal device destroyed for test"))
	}
	return nil
}

// LoseDevice marks the device lost.
func (d *Device) LoseDevice() {
	if d != nil {
		d.recordFault(webgpu.StageDeviceLost, errors.New("gpu: Metal device lost"))
	}
}

func (d *Device) recordFault(stage webgpu.Stage, err error) {
	if err == nil {
		return
	}
	d.faultMu.Lock()
	if stage == webgpu.StageDeviceLost {
		if d.fault == nil {
			d.fault = webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		// Single atomic write avoids any Fault/DeviceLost visibility tear window.
		d.healthState.Store(uint32(deviceLost))
	} else if d.fault == nil {
		d.fault = webgpu.WrapStage(stage, err)
		d.healthState.Store(uint32(deviceFaulted))
	}
	d.faultMu.Unlock()

	d.inFlight.mu.Lock()
	d.inFlight.cond.Broadcast()
	d.inFlight.mu.Unlock()
	d.present.mu.Lock()
	d.present.cond.Broadcast()
	d.present.mu.Unlock()
	d.signalWakeup()
}

func (d *Device) failValidation(format string, args ...any) {
	d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: "+format, args...))
}

func (d *Device) unusableLocked() bool {
	return d.closeStateValue() != deviceOpen || d.isFaulted()
}

func (d *Device) registerLocked(v any) uint64 {
	id := d.nextHandle
	d.nextHandle++
	d.handles[id] = v
	return id
}

func lookup[T any](d *Device, id uint64, op string) (T, bool) {
	var zero T
	if id == 0 {
		d.failValidation("%s invalid handle 0", op)
		return zero, false
	}
	v, ok := d.handles[id]
	if !ok {
		d.failValidation("%s invalid or released handle %d", op, id)
		return zero, false
	}
	res, ok := v.(T)
	if !ok {
		d.failValidation("%s handle %d has mismatched type", op, id)
		return zero, false
	}
	return res, true
}

func (d *Device) deferOrTakeReleaseLocked(obj uintptr, seq uint64) uintptr {
	if obj == 0 {
		return 0
	}
	d.inFlight.mu.Lock()
	if seq > d.inFlight.completedSeq && !d.inFlight.closed {
		d.inFlight.deferred = append(d.inFlight.deferred, deferredObj{seq: seq, obj: obj})
		d.inFlight.mu.Unlock()
		return 0
	}
	d.inFlight.mu.Unlock()
	return obj
}

func (d *Device) deferReleaseLocked(obj uintptr, seq uint64) {
	if imm := d.deferOrTakeReleaseLocked(obj, seq); imm != 0 {
		d.rt.releaseWith(&d.ffi.caller, imm)
	}
}

func (d *Device) flushDeferred(force bool) {
	var stackRel [16]uintptr
	toRelease := stackRel[:0]
	d.inFlight.mu.Lock()
	if force {
		toRelease = d.inFlight.flushAllDeferredLocked(toRelease)
	} else {
		toRelease = d.inFlight.flushDeferredLocked(toRelease)
	}
	d.inFlight.mu.Unlock()
	if !platform.ActiveFFITripped() {
		d.rt.releaseBatch(toRelease)
	}
}

func (d *Device) releaseResourceLocked(v any) {
	switch r := v.(type) {
	case *bufferRes:
		r.released = true
		if r.mappedCount == 0 {
			d.deferReleaseLocked(r.mtlBuf, r.lastSubmitSeq)
			r.mtlBuf, r.contents = 0, nil
		}
	case *textureRes:
		if r.surface != nil && r.surface.currentTex == r {
			r.surface.currentTex = nil
		}
		d.deferReleaseLocked(r.mtlTex, r.lastSubmitSeq)
		d.deferReleaseLocked(r.drawable, r.lastSubmitSeq)
		r.mtlTex, r.drawable, r.surface = 0, 0, nil
	case *surfaceRes:
		r.detachCurrentDrawableLocked(d).releaseWith(d.rt, &d.ffi.caller)
		d.rt.releaseWith(&d.ffi.caller, r.layer)
		r.layer = 0
	case *textureViewRes:
		var seq uint64
		if r.tex != nil {
			seq = r.tex.lastSubmitSeq
		}
		d.deferReleaseLocked(r.mtlTex, seq)
		r.mtlTex = 0
	case *samplerRes:
		d.deferReleaseLocked(r.mtlSamp, r.lastSubmitSeq)
		r.mtlSamp = 0
	case *shaderModuleRes:
		d.rt.release(r.mtlLib)
		r.mtlLib = 0
	case *bindGroupRes:
		for i := range r.entries {
			seq := r.lastSubmitSeq
			if r.entries[i].seqPtr != nil && *r.entries[i].seqPtr > seq {
				seq = *r.entries[i].seqPtr
			}
			d.deferReleaseLocked(r.entries[i].mtlObj, seq)
		}
		r.entries = nil
	case *pipelineRes:
		d.deferReleaseLocked(r.mtlPipe, r.lastSubmitSeq)
		r.mtlPipe = 0
	case *encoderRes:
		r.closeActivePassLocked(d)
		d.rt.releaseWith(&d.ffi.caller, r.mtlCmdBuf)
		d.recycleEncoderLocked(r)
	case *cmdBufRes:
		d.deferReleaseLocked(r.mtlCmdBuf, r.lastSubmitSeq)
		d.recycleCmdBufLocked(r)
	case *renderPassRes:
		if r.enc != nil {
			r.enc.closeActivePassLocked(d)
		}
	}
}

func releaseTyped[T any](d *Device, id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeStateValue() == deviceClosed || id == 0 {
		return
	}
	v, ok := d.handles[id]
	if !ok {
		d.failValidation("release invalid or duplicate handle %d", id)
		return
	}
	if _, ok := v.(T); !ok {
		d.failValidation("release handle %d with wrong type", id)
		return
	}
	delete(d.handles, id)
	d.releaseResourceLocked(v)
}

var testCompletionGate atomic.Pointer[func(devID, epoch, seq uint64, abort <-chan struct{})]

func retainActiveDevice(devID uint64) *Device {
	deviceRegistry.mu.RLock()
	d := deviceRegistry.devices[devID]
	if d != nil {
		d.activeHandlers.Add(1)
	}
	deviceRegistry.mu.RUnlock()
	return d
}

func unregisterDevice(devID uint64) {
	deviceRegistry.mu.Lock()
	delete(deviceRegistry.devices, devID)
	deviceRegistry.mu.Unlock()
}

func onCmdBufCompleted(block *completionBlockLiteral, mtlCmdBuf uintptr) {
	var d *Device
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
		if d != nil {
			d.activeHandlers.Done()
		}
	}()
	if block == nil {
		return
	}
	devID, epoch, seq := block.devID, block.epoch, block.seq

	d = retainActiveDevice(devID)
	if d == nil {
		return
	}
	if platform.ActiveFFITripped() {
		d.wakeOnFFITrip()
		return
	}

	if gatePtr := testCompletionGate.Load(); gatePtr != nil && *gatePtr != nil {
		(*gatePtr)(devID, epoch, seq, d.closeCh)
		if platform.ActiveFFITripped() {
			d.wakeOnFFITrip()
			return
		}
	}

	var status uint64
	var errCode int64
	var errDesc string
	if mtlCmdBuf != 0 {
		status = d.rt.msgU64(mtlCmdBuf, d.rt.selStatus)
		if platform.ActiveFFITripped() {
			d.wakeOnFFITrip()
			return
		}
		if status != mtlCommandBufferStatusCompleted {
			errCode, errDesc = d.rt.extractCmdBufferError(mtlCmdBuf)
			if platform.ActiveFFITripped() {
				d.wakeOnFFITrip()
				return
			}
		}
	}
	d.handleCompletion(epoch, seq, status, errCode, errDesc)
}

func isDeviceLostCmdError(errCode int64) bool {
	return errCode == int64(mtlCommandBufferErrorAccessRevoked) ||
		errCode == int64(mtlCommandBufferErrorDeviceRemoved)
}

func slotCompletionFault(s *inFlightSlot) (completionFault, bool) {
	if s.hasTestErr {
		stage := webgpu.StageDevice
		if isDeviceLostCmdError(s.errCode) {
			stage = webgpu.StageDeviceLost
		}
		return completionFault{
			stage:   stage,
			errCode: s.errCode,
			errDesc: "simulated command buffer error",
		}, true
	}
	if s.status == mtlCommandBufferStatusCompleted {
		return completionFault{}, false
	}
	stage := webgpu.StageDevice
	if isDeviceLostCmdError(s.errCode) {
		stage = webgpu.StageDeviceLost
	}
	desc := s.errDesc
	if desc == "" {
		desc = fmt.Sprintf("command buffer finished with status %d", s.status)
	}
	return completionFault{stage: stage, errCode: s.errCode, errDesc: desc}, true
}

func (d *Device) recordCompletionFault(f completionFault) {
	d.recordFault(f.stage, fmt.Errorf("metal: GPU submission failed (code=%d): %s", f.errCode, f.errDesc))
}

func (d *Device) handleCompletion(epoch, seq, status uint64, errCode int64, errDesc string) {
	d.inFlight.mu.Lock()
	if d.inFlight.closed || epoch != d.epoch {
		d.inFlight.mu.Unlock()
		return
	}
	slot := d.inFlight.findLocked(seq)
	if slot == nil || slot.done {
		d.inFlight.mu.Unlock()
		return
	}
	slot.done = true
	slot.status = status
	if !slot.hasTestErr {
		slot.errCode = errCode
		slot.errDesc = errDesc
	}
	cf, failed := slotCompletionFault(slot)
	promoteLost := failed && cf.stage == webgpu.StageDeviceLost
	if promoteLost {
		// Prevent concurrent threads from popping this slot until Device.fault
		// and Device.healthState are latched outside inFlight.mu.
		slot.faultRecording = true
	}
	d.inFlight.mu.Unlock()

	if promoteLost {
		d.recordCompletionFault(cf)

		d.inFlight.mu.Lock()
		if !d.inFlight.closed {
			if s := d.inFlight.findLocked(seq); s != nil {
				s.faultRecording = false
				s.faultReported = true
			}
		}
		d.inFlight.mu.Unlock()
	}

	d.drainCompletedSlots()
}

func (d *Device) drainCompletedSlots() {
	var stackRel [16]uintptr
	toRelease := stackRel[:0]
	var advanced bool

	for {
		d.inFlight.mu.Lock()
		if d.inFlight.closed {
			d.inFlight.mu.Unlock()
			break
		}
		var fault completionFault
		var hasFault, popped bool
		toRelease, fault, hasFault, popped = d.popReadySlotsLocked(toRelease)
		if popped {
			advanced = true
			toRelease = d.inFlight.flushDeferredLocked(toRelease)
		}
		if !hasFault {
			if advanced {
				d.inFlight.cond.Broadcast()
			}
			d.inFlight.mu.Unlock()
			break
		}
		d.inFlight.mu.Unlock()

		d.recordCompletionFault(fault)

		d.inFlight.mu.Lock()
		var consumed bool
		toRelease, consumed = d.consumeFaultedHeadLocked(toRelease)
		if consumed {
			advanced = true
			toRelease = d.inFlight.flushDeferredLocked(toRelease)
		}
		d.inFlight.mu.Unlock()
	}

	if !platform.ActiveFFITripped() {
		d.rt.releaseBatch(toRelease)
	}
	if advanced {
		d.signalWakeup()
	}
}

func (d *Device) popReadySlotsLocked(toRelease []uintptr) (out []uintptr, fault completionFault, hasFault, popped bool) {
	r := &d.inFlight
	for r.count > 0 {
		s := &r.slots[r.head]
		if !s.done || s.faultRecording {
			return toRelease, completionFault{}, false, popped
		}
		if !s.faultReported {
			if cf, failed := slotCompletionFault(s); failed {
				s.faultRecording = true
				return toRelease, cf, true, popped
			}
		}
		toRelease = r.popHeadSlotLocked(toRelease)
		popped = true
	}
	return toRelease, completionFault{}, false, popped
}

func (d *Device) consumeFaultedHeadLocked(toRelease []uintptr) ([]uintptr, bool) {
	r := &d.inFlight
	if r.count == 0 {
		return toRelease, false
	}
	s := &r.slots[r.head]
	if !s.done || !s.faultRecording {
		return toRelease, false
	}
	return r.popHeadSlotLocked(toRelease), true
}

func (d *Device) waitForRingSlot() bool {
	d.inFlight.mu.Lock()
	defer d.inFlight.mu.Unlock()
	for d.inFlight.count >= d.inFlight.cap {
		if d.inFlight.closed || d.isFaulted() || platform.ActiveFFITripped() {
			return false
		}
		d.inFlight.cond.Wait()
	}
	return !d.inFlight.closed && !d.isFaulted() && !platform.ActiveFFITripped()
}

func (d *Device) waitForSeq(seq uint64) bool {
	d.inFlight.mu.Lock()
	defer d.inFlight.mu.Unlock()
	for d.inFlight.completedSeq < seq {
		if d.inFlight.closed || d.isFaulted() || platform.ActiveFFITripped() {
			return false
		}
		d.inFlight.cond.Wait()
	}
	return !d.inFlight.closed && !d.isFaulted() && !platform.ActiveFFITripped()
}

func (d *Device) drainInFlight(closing bool) {
	var stackRel [16]uintptr
	toRelease := stackRel[:0]

	d.inFlight.mu.Lock()
	for d.inFlight.count > 0 && !d.isLost() && !d.inFlight.closed && !d.inFlight.headDroppedLocked() && !platform.ActiveFFITripped() {
		d.inFlight.cond.Wait()
	}
	if closing {
		d.inFlight.closed = true
		for d.inFlight.count > 0 {
			s := &d.inFlight.slots[d.inFlight.head]
			if s.cb != 0 {
				toRelease = append(toRelease, s.cb)
			}
			d.inFlight.slots[d.inFlight.head] = inFlightSlot{}
			d.inFlight.head = (d.inFlight.head + 1) % d.inFlight.cap
			d.inFlight.count--
		}
		toRelease = d.inFlight.flushAllDeferredLocked(toRelease)
	} else {
		// On WaitIdle abort (device lost or dropped head completion), preserve
		// incomplete in-flight slots so earlier healthy GPU submissions can still
		// retire normally and flush their deferred releases.
		toRelease = d.inFlight.flushDeferredLocked(toRelease)
	}
	d.inFlight.cond.Broadcast()
	d.inFlight.mu.Unlock()

	if !platform.ActiveFFITripped() {
		d.rt.releaseBatch(toRelease)
	}
	d.signalWakeup()
}

func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	closed := d.closeStateValue() == deviceClosed
	d.mu.Unlock()
	if closed {
		return
	}
	d.drainInFlight(false)
	d.drainPresent(false)
}

func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closeStateValue() != deviceOpen {
		d.mu.Unlock()
		return
	}
	d.closeState.Store(uint32(deviceClosingDraining))
	d.mu.Unlock()

	d.closeOnce.Do(func() { close(d.closeCh) })
	d.signalWakeup()
	d.drainInFlight(true)
	d.drainPresent(true)
	unregisterDevice(d.id)
	d.activeHandlers.Wait()
	if d.unregisterFFIWakeup != nil {
		d.unregisterFFIWakeup()
	}

	d.mu.Lock()
	d.closeState.Store(uint32(deviceClosingAwaitingReads))
	if d.reading == nil {
		d.finishCloseLocked()
	}
	d.mu.Unlock()
}

func (d *Device) finishCloseLocked() {
	// End any open render passes before releasing encoders and other leaked handles.
	for id, v := range d.handles {
		if rp, ok := v.(*renderPassRes); ok {
			d.leakedOnClose++
			delete(d.handles, id)
			if rp.enc != nil {
				rp.enc.closeActivePassLocked(d)
			}
		}
	}
	for id, v := range d.handles {
		d.leakedOnClose++
		delete(d.handles, id)
		d.releaseResourceLocked(v)
	}
	d.flushDeferred(true)
	d.rt.releaseWith(&d.ffi.caller, d.pool.passDesc.rpd)
	d.pool = encodingPool{}
	d.rt.releaseWith(&d.ffi.caller, d.queue)
	d.rt.releaseWith(&d.ffi.caller, d.device)
	d.queue, d.device = 0, 0
	d.rt.freeABIScratch(&d.ffi.scratch)
	d.closeState.Store(uint32(deviceClosed))
}

func (d *Device) acquireEncoderLocked(cb uintptr) *encoderRes {
	var enc *encoderRes
	if n := len(d.pool.encoders); n > 0 {
		enc = d.pool.encoders[n-1]
		d.pool.encoders[n-1] = nil
		d.pool.encoders = d.pool.encoders[:n-1]
	} else {
		enc = new(encoderRes)
	}
	enc.mtlCmdBuf = cb
	enc.touched = enc.inlineTouched[:0]
	return enc
}

func (d *Device) recycleEncoderLocked(enc *encoderRes) {
	clear(enc.touched)
	clear(enc.inlineTouched[:])
	*enc = encoderRes{}
	if d.closeStateValue() != deviceOpen || len(d.pool.encoders) >= maxPooledEncodingObjs {
		return
	}
	d.pool.encoders = append(d.pool.encoders, enc)
}

func (d *Device) acquireRenderPassLocked(enc *encoderRes, mtlEnc uintptr, tv *textureViewRes) *renderPassRes {
	var rp *renderPassRes
	if n := len(d.pool.passes); n > 0 {
		rp = d.pool.passes[n-1]
		d.pool.passes[n-1] = nil
		d.pool.passes = d.pool.passes[:n-1]
	} else {
		rp = new(renderPassRes)
	}
	rp.enc = enc
	rp.mtlEnc = mtlEnc
	rp.rtWidth = tv.tex.width
	rp.rtHeight = tv.tex.height
	rp.rtFormat = tv.tex.format
	return rp
}

func (d *Device) recycleRenderPassLocked(rp *renderPassRes) {
	*rp = renderPassRes{}
	if d.closeStateValue() != deviceOpen || len(d.pool.passes) >= maxPooledEncodingObjs {
		return
	}
	d.pool.passes = append(d.pool.passes, rp)
}

func (d *Device) acquireCmdBufLocked(cb uintptr, enc *encoderRes) *cmdBufRes {
	var cmd *cmdBufRes
	if n := len(d.pool.cmdBufs); n > 0 {
		cmd = d.pool.cmdBufs[n-1]
		d.pool.cmdBufs[n-1] = nil
		d.pool.cmdBufs = d.pool.cmdBufs[:n-1]
	} else {
		cmd = new(cmdBufRes)
	}
	cmd.mtlCmdBuf = cb
	if len(enc.touched) > 0 {
		if len(enc.touched) <= len(cmd.inlineTouched) {
			cmd.touched = append(cmd.inlineTouched[:0], enc.touched...)
			clear(enc.touched)
		} else {
			cmd.touched = enc.touched
			clear(enc.inlineTouched[:])
		}
	}
	enc.touched = enc.inlineTouched[:0]
	enc.touchedSet = nil
	return cmd
}

func (d *Device) recycleCmdBufLocked(cmd *cmdBufRes) {
	clear(cmd.touched)
	clear(cmd.inlineTouched[:])
	*cmd = cmdBufRes{}
	if d.closeStateValue() != deviceOpen || len(d.pool.cmdBufs) >= maxPooledEncodingObjs {
		return
	}
	d.pool.cmdBufs = append(d.pool.cmdBufs, cmd)
}
