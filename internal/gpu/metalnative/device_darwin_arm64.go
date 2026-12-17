//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var _ webgpu.RenderDevice = (*Device)(nil)

type resourceKind uint8

const (
	resBuffer resourceKind = iota + 1
	resTexture
	resTextureView
	resSampler
	resShaderModule
	resBindGroupLayout
	resPipelineLayout
	resBindGroup
	resRenderPipeline
	resCommandEncoder
	resCommandBuffer
	resRenderPassEncoder
)

func (k resourceKind) String() string {
	switch k {
	case resBuffer:
		return "Buffer"
	case resTexture:
		return "Texture"
	case resTextureView:
		return "TextureView"
	case resSampler:
		return "Sampler"
	case resShaderModule:
		return "ShaderModule"
	case resBindGroupLayout:
		return "BindGroupLayout"
	case resPipelineLayout:
		return "PipelineLayout"
	case resBindGroup:
		return "BindGroup"
	case resRenderPipeline:
		return "RenderPipeline"
	case resCommandEncoder:
		return "CommandEncoder"
	case resCommandBuffer:
		return "CommandBuffer"
	case resRenderPassEncoder:
		return "RenderPassEncoder"
	default:
		return "Resource"
	}
}

type managedRes interface {
	header() *resHeader
	destroyMetal(d *Device)
}

type resHeader struct {
	id            uint64
	kind          resourceKind
	refCount      int32
	released      bool
	deferred      bool
	lastSubmitSeq uint64
	lastEncID     uint64
	label         string
}

func (h *resHeader) header() *resHeader { return h }

type bufferRes struct {
	resHeader
	mtlBuf         uintptr
	contents       unsafe.Pointer
	size           uint64
	backingSize    uint64
	usage          webgpu.BufferUsage
	mappedCount    uint32
	releaseOnUnmap bool
}

func (b *bufferRes) destroyMetal(d *Device) {
	if b.mtlBuf != 0 {
		d.rt.release(b.mtlBuf)
		b.mtlBuf = 0
		b.contents = nil
	}
}

type textureRes struct {
	resHeader
	mtlTex uintptr
	width  uint32
	height uint32
	format webgpu.TextureFormat
	bpp    uint64
	usage  webgpu.TextureUsage
}

func (t *textureRes) destroyMetal(d *Device) {
	if t.mtlTex != 0 {
		d.rt.release(t.mtlTex)
		t.mtlTex = 0
	}
}

type textureViewRes struct {
	resHeader
	tex *textureRes
}

func (v *textureViewRes) destroyMetal(d *Device) {
	if v.tex != nil {
		d.decRefLocked(v.tex)
		v.tex = nil
	}
}

type samplerRes struct {
	resHeader
	mtlSamp uintptr
	nearest bool
}

func (s *samplerRes) destroyMetal(d *Device) {
	if s.mtlSamp != 0 {
		d.rt.release(s.mtlSamp)
		s.mtlSamp = 0
	}
}

type shaderModuleRes struct {
	resHeader
	mtlLib uintptr
	spec   shaderModuleSpec
}

func (m *shaderModuleRes) destroyMetal(d *Device) {
	if m.mtlLib != 0 {
		d.rt.release(m.mtlLib)
		m.mtlLib = 0
	}
}

type bindGroupLayoutRes struct {
	resHeader
	entries []webgpu.BindGroupLayoutEntry
}

func (l *bindGroupLayoutRes) destroyMetal(*Device) {}

type pipelineLayoutRes struct {
	resHeader
	groups []*bindGroupLayoutRes
}

func (pl *pipelineLayoutRes) destroyMetal(d *Device) {
	for _, g := range pl.groups {
		if g != nil {
			d.decRefLocked(g)
		}
	}
	pl.groups = nil
}

type boundEntry struct {
	binding    uint32
	visibility webgpu.ShaderStage
	buf        *bufferRes
	offset     uint64
	size       uint64
	texView    *textureViewRes
	sampler    *samplerRes
}

type bindGroupRes struct {
	resHeader
	layout  *bindGroupLayoutRes
	entries []boundEntry
}

func (bg *bindGroupRes) destroyMetal(d *Device) {
	for i := range bg.entries {
		e := &bg.entries[i]
		if e.buf != nil {
			d.decRefLocked(e.buf)
		}
		if e.texView != nil {
			d.decRefLocked(e.texView)
		}
		if e.sampler != nil {
			d.decRefLocked(e.sampler)
		}
	}
	bg.entries = nil
	if bg.layout != nil {
		d.decRefLocked(bg.layout)
		bg.layout = nil
	}
}

type pipelineRes struct {
	resHeader
	mtlPipe           uintptr
	layout            *pipelineLayoutRes
	inferredGroups    [][]webgpu.BindGroupLayoutEntry
	shader            *shaderModuleRes
	arrayStride       uint64
	needsVertexBuffer bool
	vertexBufferIndex uint32
	colorFormat       webgpu.TextureFormat
}

func (p *pipelineRes) destroyMetal(d *Device) {
	if p.mtlPipe != 0 {
		d.rt.release(p.mtlPipe)
		p.mtlPipe = 0
	}
	if p.layout != nil {
		d.decRefLocked(p.layout)
		p.layout = nil
	}
	if p.shader != nil {
		d.decRefLocked(p.shader)
		p.shader = nil
	}
}

type encoderRes struct {
	resHeader
	mtlCmdBuf  uintptr
	finished   bool
	activePass *renderPassRes
	inlineRefs [32]managedRes
	refs       []managedRes
}

func (e *encoderRes) trackRef(d *Device, r managedRes) {
	if r == nil {
		return
	}
	h := r.header()
	if h.lastEncID == e.id {
		return
	}
	h.lastEncID = e.id
	d.incRefLocked(r)
	e.refs = append(e.refs, r)
}

func (e *encoderRes) closeActivePassLocked(d *Device) {
	if e.activePass == nil {
		return
	}
	rp := e.activePass
	e.activePass = nil
	if rp.mtlEnc != 0 {
		d.rt.msgVoid(rp.mtlEnc, d.rt.selEndEncoding)
		d.rt.release(rp.mtlEnc)
		rp.mtlEnc = 0
	}
	delete(d.handles, rp.id)
	rp.released = true
	if rp.targetView != nil {
		d.decRefLocked(rp.targetView)
		rp.targetView = nil
	}
	if rp.enc != nil {
		d.decRefLocked(rp.enc)
		rp.enc = nil
	}
}

func (e *encoderRes) releaseAllRefsLocked(d *Device) {
	for _, r := range e.refs {
		if r != nil {
			d.decRefLocked(r)
		}
	}
	e.refs = e.inlineRefs[:0]
}

func (e *encoderRes) destroyMetal(d *Device) {
	e.closeActivePassLocked(d)
	if e.mtlCmdBuf != 0 {
		d.rt.release(e.mtlCmdBuf)
		e.mtlCmdBuf = 0
	}
	e.releaseAllRefsLocked(d)
}

type cmdBufRes struct {
	resHeader
	mtlCmdBuf uintptr
	submitted bool
	refs      []managedRes
}

func (c *cmdBufRes) destroyMetal(d *Device) {
	if c.mtlCmdBuf != 0 {
		d.rt.release(c.mtlCmdBuf)
		c.mtlCmdBuf = 0
	}
	for _, r := range c.refs {
		if r != nil {
			d.decRefLocked(r)
		}
	}
	c.refs = nil
}

type renderPassRes struct {
	resHeader
	enc               *encoderRes
	mtlEnc            uintptr
	targetView        *textureViewRes
	rtWidth, rtHeight uint32
	rtFormat          webgpu.TextureFormat

	boundPipe     *pipelineRes
	boundGroups   [2]*bindGroupRes
	boundVBuf     *bufferRes
	vbufOffset    uint64
	vbufBoundSize uint64

	appliedPipe    *pipelineRes
	appliedGroups  [2]*bindGroupRes
	appliedVBuf    *bufferRes
	appliedVBufOff uint64
}

func (rp *renderPassRes) destroyMetal(d *Device) {
	if rp.mtlEnc != 0 {
		d.rt.msgVoid(rp.mtlEnc, d.rt.selEndEncoding)
		d.rt.release(rp.mtlEnc)
		rp.mtlEnc = 0
	}
	if rp.targetView != nil {
		d.decRefLocked(rp.targetView)
		rp.targetView = nil
	}
	if rp.enc != nil {
		if rp.enc.activePass == rp {
			rp.enc.activePass = nil
		}
		d.decRefLocked(rp.enc)
		rp.enc = nil
	}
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
	handles    map[uint64]managedRes

	nextSeq      uint64
	completedSeq uint64
	pending      uintptr
	pendingSeq   uint64
	pendingCmd   *cmdBufRes
	pendingRefs  []managedRes

	deferred []managedRes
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
		handles:    make(map[uint64]managedRes, 64),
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
	if d == nil {
		return false
	}
	return d.lost.Load()
}

// DestroyForTest marks the device lost for integration tests.
func (d *Device) DestroyForTest() error {
	if d == nil {
		return nil
	}
	d.recordFault(webgpu.StageDeviceLost, errors.New("gpu: Metal device destroyed for test"))
	return nil
}

// LoseDevice marks the device lost.
func (d *Device) LoseDevice() {
	if d == nil {
		return
	}
	d.recordFault(webgpu.StageDeviceLost, errors.New("gpu: Metal device lost"))
}

func (d *Device) recordFault(stage webgpu.Stage, err error) {
	if err == nil {
		return
	}
	d.faultMu.Lock()
	if stage == webgpu.StageDeviceLost {
		d.lost.Store(true)
		if d.fault == nil {
			d.fault = webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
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

func (d *Device) allocIDLocked() uint64 {
	id := d.nextHandle
	d.nextHandle++
	return id
}

func (d *Device) registerLocked(kind resourceKind, label string, r managedRes) uint64 {
	id := d.allocIDLocked()
	h := r.header()
	h.id = id
	h.kind = kind
	h.refCount = 1
	h.label = label
	d.handles[id] = r
	return id
}

func (d *Device) lookupLocked(id uint64, kind resourceKind) (managedRes, bool) {
	if id == 0 {
		return nil, false
	}
	r, ok := d.handles[id]
	if !ok || r.header().kind != kind || r.header().released {
		return nil, false
	}
	return r, true
}

func (d *Device) incRefLocked(r managedRes) {
	if r == nil {
		return
	}
	r.header().refCount++
}

func (d *Device) decRefLocked(r managedRes) {
	if r == nil {
		return
	}
	h := r.header()
	if h.refCount <= 0 {
		return
	}
	h.refCount--
	if h.refCount > 0 {
		return
	}
	d.finalizeZeroRefLocked(r)
}

func (d *Device) finalizeZeroRefLocked(r managedRes) {
	h := r.header()
	if b, ok := r.(*bufferRes); ok && b.mappedCount > 0 {
		b.releaseOnUnmap = true
		return
	}
	if h.lastSubmitSeq > d.completedSeq && !d.closed {
		if !h.deferred {
			h.deferred = true
			d.deferred = append(d.deferred, r)
		}
		return
	}
	h.deferred = false
	r.destroyMetal(d)
}

func (d *Device) releaseHandleLocked(id uint64, kind resourceKind) {
	if d.closed && !d.closing {
		return
	}
	if id == 0 {
		return
	}
	r, ok := d.handles[id]
	if !ok || r.header().kind != kind {
		d.failValidation("release invalid or duplicate %s handle %d", kind, id)
		return
	}
	delete(d.handles, id)
	h := r.header()
	h.released = true
	d.decRefLocked(r)
}

func (d *Device) drainPendingLocked() {
	if d.pending == 0 {
		return
	}
	cb := d.pending
	seq := d.pendingSeq
	cmd := d.pendingCmd
	refs := d.pendingRefs

	d.pending = 0
	d.pendingSeq = 0
	d.pendingCmd = nil
	d.pendingRefs = nil

	d.rt.msgVoid(cb, d.rt.selWaitUntilCompleted)

	status := d.rt.msgU64(cb, d.rt.selStatus)
	var testCode int64
	if d.testCmdErrCode != 0 {
		testCode = d.testCmdErrCode
		d.testCmdErrCode = 0
		status = mtlCommandBufferStatusError
	}
	if status != mtlCommandBufferStatusCompleted {
		var errCode int64 = testCode
		var errDesc string
		if testCode != 0 {
			errDesc = "simulated command buffer error"
		}
		d.rt.withAutoreleasePool(func() {
			nsErr := d.rt.msgID(cb, d.rt.selError)
			if nsErr != 0 && testCode == 0 {
				errCode = d.rt.msgI64(nsErr, d.rt.selCode)
				errDesc = d.rt.nsErrorString(nsErr)
			}
		})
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

	for _, r := range refs {
		if r != nil {
			d.decRefLocked(r)
		}
	}
	if cmd != nil {
		d.decRefLocked(cmd)
	}
	d.flushDeferredLocked(false)
}

func (d *Device) flushDeferredLocked(force bool) {
	for {
		progressed := false
		kept := d.deferred[:0]
		for _, r := range d.deferred {
			if r == nil {
				continue
			}
			h := r.header()
			if h.refCount > 0 {
				h.deferred = false
				continue
			}
			if b, ok := r.(*bufferRes); ok && b.mappedCount > 0 {
				kept = append(kept, r)
				continue
			}
			if force || h.lastSubmitSeq <= d.completedSeq {
				h.deferred = false
				r.destroyMetal(d)
				progressed = true
			} else {
				kept = append(kept, r)
			}
		}
		d.deferred = kept
		if !progressed {
			break
		}
	}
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
	d.closing = true
	d.closed = true
	d.drainPendingLocked()
	if d.reading == nil {
		d.finishCloseLocked()
	}
}

func (d *Device) finishCloseLocked() {
	// Release any leaked handles in dependency-safe order so no Metal objects outlive Close.
	order := []resourceKind{
		resRenderPassEncoder,
		resCommandEncoder,
		resCommandBuffer,
		resRenderPipeline,
		resBindGroup,
		resPipelineLayout,
		resBindGroupLayout,
		resTextureView,
		resSampler,
		resShaderModule,
		resTexture,
		resBuffer,
	}
	for _, kind := range order {
		for id, r := range d.handles {
			if r.header().kind == kind {
				d.leakedOnClose++
				delete(d.handles, id)
				r.header().released = true
				r.header().refCount = 0
				r.destroyMetal(d)
			}
		}
	}
	// Force-destroy any deferred resources whose internal holders were also dropped.
	d.flushDeferredLocked(true)
	for _, r := range d.deferred {
		if r != nil {
			r.header().deferred = false
			r.destroyMetal(d)
		}
	}
	d.deferred = nil

	if d.queue != 0 {
		d.rt.release(d.queue)
		d.queue = 0
	}
	if d.device != 0 {
		d.rt.release(d.device)
		d.device = 0
	}
	d.closing = false
}
