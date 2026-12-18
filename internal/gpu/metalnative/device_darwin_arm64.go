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
)

var _ webgpu.RenderDevice = (*Device)(nil)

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

func (s *boundGroupSnapshot) release(rt *mtlRuntime) {
	for i := 0; i < int(s.count); i++ {
		rt.release(s.entries[i].mtlObj)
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
	colorFormat       webgpu.TextureFormat
	lastSubmitSeq     uint64
}

type encoderRes struct {
	mtlCmdBuf     uintptr
	finished      bool
	activePass    *renderPassRes
	inlineTouched [64]*uint64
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
	if rp.mtlEnc != 0 {
		d.rt.msgVoid(rp.mtlEnc, d.rt.selEndEncoding)
		d.rt.release(rp.mtlEnc)
		rp.mtlEnc = 0
	}
	rp.releaseBoundRefsLocked(d.rt)
}

type cmdBufRes struct {
	mtlCmdBuf     uintptr
	submitted     bool
	touched       []*uint64
	lastSubmitSeq uint64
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

	appliedPipe    *pipelineRes
	appliedGroups  [2]*bindGroupRes
	appliedVBuf    *bufferRes
	appliedVBufOff uint64
}

func (rp *renderPassRes) setPipelineLocked(rt *mtlRuntime, p *pipelineRes) {
	nextObj := rt.retain(p.mtlPipe)
	rt.release(rp.boundPipeObj)
	rp.boundPipe = p
	rp.boundPipeObj = nextObj
}

func (rp *renderPassRes) setVertexBufferLocked(rt *mtlRuntime, buf *bufferRes, offset, boundSize uint64) {
	nextObj := rt.retain(buf.mtlBuf)
	rt.release(rp.boundVBufObj)
	rp.boundVBuf = buf
	rp.boundVBufObj = nextObj
	rp.vbufOffset = offset
	rp.vbufBoundSize = boundSize
}

func (rp *renderPassRes) setBindGroupLocked(rt *mtlRuntime, index uint32, bg *bindGroupRes) {
	next := boundGroupSnapshot{
		group:  bg,
		layout: bg.layout,
		count:  uint8(len(bg.entries)),
	}
	for i := range bg.entries {
		next.entries[i] = bg.entries[i]
		rt.retain(next.entries[i].mtlObj)
	}
	rp.boundGroups[index].release(rt)
	rp.boundGroups[index] = next
	rp.appliedGroups[index] = nil
}

func (rp *renderPassRes) releaseBoundRefsLocked(rt *mtlRuntime) {
	rt.release(rp.boundPipeObj)
	rt.release(rp.boundVBufObj)
	for i := range rp.boundGroups {
		rp.boundGroups[i].release(rt)
	}
	rp.boundPipe, rp.boundPipeObj = nil, 0
	rp.boundVBuf, rp.boundVBufObj = nil, 0
	rp.vbufOffset, rp.vbufBoundSize = 0, 0
	rp.appliedPipe, rp.appliedVBuf, rp.appliedVBufOff = nil, nil, 0
	rp.appliedGroups = [2]*bindGroupRes{}
}

type mappedReadNode struct {
	buf  *bufferRes
	prev *mappedReadNode
}

// Device implements webgpu.RenderDevice over Apple Metal using a single in-flight
// offscreen command submission slot without CGO.
type Device struct {
	mu     sync.Mutex
	rt     *mtlRuntime
	device uintptr
	queue  uintptr
	info   webgpu.AdapterInfo
	report *OpenReport
	maxBuf uint64

	faultMu sync.RWMutex
	fault   error
	lost    atomic.Bool

	closing bool
	closed  bool

	nextHandle uint64
	handles    map[uint64]any

	nextSeq      uint64
	completedSeq uint64
	pending      uintptr // retained MTLCommandBuffer currently in flight
	pendingSeq   uint64

	deferred []deferredObj
	reading  *mappedReadNode

	leakedOnClose  int
	testCmdErrCode int64
}

func newMetalDevice(rt *mtlRuntime, mtlDev, queue uintptr, info webgpu.AdapterInfo, maxBuf uint64, rep *OpenReport) *Device {
	return &Device{
		rt:         rt,
		device:     mtlDev,
		queue:      queue,
		info:       info,
		report:     rep,
		maxBuf:     maxBuf,
		nextHandle: 1,
		handles:    make(map[uint64]any, 64),
		nextSeq:    1,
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
	return d != nil && d.lost.Load()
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
		d.lost.Store(true)
	} else if d.fault == nil {
		d.fault = webgpu.WrapStage(stage, err)
	}
	d.faultMu.Unlock()
}

func (d *Device) failValidation(format string, args ...any) {
	d.recordFault(webgpu.StageDevice, fmt.Errorf("metal: "+format, args...))
}

func (d *Device) unusableLocked() bool {
	return d.closed || d.closing || d.lost.Load() || d.Fault() != nil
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

func (d *Device) deferReleaseLocked(obj uintptr, seq uint64) {
	if obj == 0 {
		return
	}
	if seq > d.completedSeq && !d.closed {
		d.deferred = append(d.deferred, deferredObj{seq: seq, obj: obj})
		return
	}
	d.rt.release(obj)
}

func (d *Device) flushDeferredLocked(force bool) {
	kept := d.deferred[:0]
	for _, item := range d.deferred {
		if force || item.seq <= d.completedSeq {
			d.rt.release(item.obj)
		} else {
			kept = append(kept, item)
		}
	}
	d.deferred = kept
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
		d.deferReleaseLocked(r.mtlTex, r.lastSubmitSeq)
		r.mtlTex = 0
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
		d.rt.release(r.mtlCmdBuf)
		r.mtlCmdBuf = 0
	case *cmdBufRes:
		d.deferReleaseLocked(r.mtlCmdBuf, r.lastSubmitSeq)
		r.mtlCmdBuf = 0
	case *renderPassRes:
		if r.enc != nil {
			r.enc.closeActivePassLocked(d)
		}
	}
}

func releaseTyped[T any](d *Device, id uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if (d.closed && !d.closing) || id == 0 {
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

func (d *Device) drainPendingLocked() {
	if d.pending == 0 {
		return
	}
	cb, seq := d.pending, d.pendingSeq
	d.pending, d.pendingSeq = 0, 0

	d.rt.msgVoid(cb, d.rt.selWaitUntilCompleted)

	status := d.rt.msgU64(cb, d.rt.selStatus)
	var testCode int64
	if d.testCmdErrCode != 0 {
		testCode, d.testCmdErrCode, status = d.testCmdErrCode, 0, mtlCommandBufferStatusError
	}
	if status != mtlCommandBufferStatusCompleted {
		errCode := testCode
		var errDesc string
		if testCode != 0 {
			errDesc = "simulated command buffer error"
		} else {
			d.rt.withAutoreleasePool(func() {
				if nsErr := d.rt.msgID(cb, d.rt.selError); nsErr != 0 {
					errCode = d.rt.msgI64(nsErr, d.rt.selCode)
					errDesc = d.rt.nsErrorString(nsErr)
				}
			})
		}
		if errDesc == "" {
			errDesc = fmt.Sprintf("command buffer finished with status %d", status)
		}
		stage := webgpu.StageDevice
		if errCode == int64(mtlCommandBufferErrorDeviceRemoved) {
			stage = webgpu.StageDeviceLost
		}
		d.recordFault(stage, fmt.Errorf("metal: GPU submission failed (code=%d): %s", errCode, errDesc))
	}

	if seq > d.completedSeq {
		d.completedSeq = seq
	}
	d.rt.release(cb)
	d.flushDeferredLocked(false)
}

func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed && !d.closing {
		return
	}
	d.drainPendingLocked()
	d.flushDeferredLocked(false)
}

func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.closing {
		return
	}
	d.closing, d.closed = true, true
	d.drainPendingLocked()
	if d.reading == nil {
		d.finishCloseLocked()
	}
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
	d.flushDeferredLocked(true)
	d.deferred = nil
	d.rt.release(d.queue)
	d.rt.release(d.device)
	d.queue, d.device, d.closing = 0, 0, false
}
