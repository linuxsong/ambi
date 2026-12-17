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

var resourceKindNames = [...]string{
	resBuffer:            "Buffer",
	resTexture:           "Texture",
	resTextureView:       "TextureView",
	resSampler:           "Sampler",
	resShaderModule:      "ShaderModule",
	resBindGroupLayout:   "BindGroupLayout",
	resPipelineLayout:    "PipelineLayout",
	resBindGroup:         "BindGroup",
	resRenderPipeline:    "RenderPipeline",
	resCommandEncoder:    "CommandEncoder",
	resCommandBuffer:     "CommandBuffer",
	resRenderPassEncoder: "RenderPassEncoder",
}

func (k resourceKind) String() string {
	if int(k) < len(resourceKindNames) && resourceKindNames[k] != "" {
		return resourceKindNames[k]
	}
	return "Resource"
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
	d.rt.release(b.mtlBuf)
	b.mtlBuf, b.contents = 0, nil
}

type textureRes struct {
	resHeader
	mtlTex        uintptr
	width, height uint32
	format        webgpu.TextureFormat
	bpp           uint64
	usage         webgpu.TextureUsage
}

func (t *textureRes) destroyMetal(d *Device) {
	d.rt.release(t.mtlTex)
	t.mtlTex = 0
}

type textureViewRes struct {
	resHeader
	tex *textureRes
}

func (v *textureViewRes) destroyMetal(d *Device) {
	decRefPtr(d, v.tex)
	v.tex = nil
}

type samplerRes struct {
	resHeader
	mtlSamp uintptr
	nearest bool
}

func (s *samplerRes) destroyMetal(d *Device) {
	d.rt.release(s.mtlSamp)
	s.mtlSamp = 0
}

type shaderModuleRes struct {
	resHeader
	mtlLib uintptr
	spec   shaderModuleSpec
}

func (m *shaderModuleRes) destroyMetal(d *Device) {
	d.rt.release(m.mtlLib)
	m.mtlLib = 0
}

type bindGroupLayoutRes struct {
	resHeader
	entries []webgpu.BindGroupLayoutEntry
}

func (*bindGroupLayoutRes) destroyMetal(*Device) {}

type pipelineLayoutRes struct {
	resHeader
	groups []*bindGroupLayoutRes
}

func (pl *pipelineLayoutRes) destroyMetal(d *Device) {
	for _, g := range pl.groups {
		decRefPtr(d, g)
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
		decRefPtr(d, e.buf)
		decRefPtr(d, e.texView)
		decRefPtr(d, e.sampler)
	}
	bg.entries = nil
	decRefPtr(d, bg.layout)
	bg.layout = nil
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
	d.rt.release(p.mtlPipe)
	p.mtlPipe = 0
	decRefPtr(d, p.layout)
	decRefPtr(d, p.shader)
	p.layout, p.shader = nil, nil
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
	if r == nil || r.header().lastEncID == e.id {
		return
	}
	r.header().lastEncID = e.id
	d.incRefLocked(r)
	e.refs = append(e.refs, r)
}

func (e *encoderRes) closeActivePassLocked(d *Device) {
	rp := e.activePass
	if rp == nil {
		return
	}
	e.activePass = nil
	delete(d.handles, rp.id)
	rp.released = true
	rp.destroyMetal(d)
}

func (e *encoderRes) releaseAllRefsLocked(d *Device) {
	d.decRefsLocked(e.refs)
	e.refs = e.inlineRefs[:0]
}

func (e *encoderRes) destroyMetal(d *Device) {
	e.closeActivePassLocked(d)
	d.rt.release(e.mtlCmdBuf)
	e.mtlCmdBuf = 0
	e.releaseAllRefsLocked(d)
}

type cmdBufRes struct {
	resHeader
	mtlCmdBuf uintptr
	submitted bool
	refs      []managedRes
}

func (c *cmdBufRes) destroyMetal(d *Device) {
	d.rt.release(c.mtlCmdBuf)
	c.mtlCmdBuf = 0
	d.decRefsLocked(c.refs)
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
	decRefPtr(d, rp.targetView)
	rp.targetView = nil
	if rp.enc != nil {
		if rp.enc.activePass == rp {
			rp.enc.activePass = nil
		}
		decRefPtr(d, rp.enc)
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

func (d *Device) registerLocked(kind resourceKind, label string, r managedRes) uint64 {
	id := d.nextHandle
	d.nextHandle++
	h := r.header()
	h.id, h.kind, h.refCount, h.label = id, kind, 1, label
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

func lookupRes[T managedRes](d *Device, id uint64, kind resourceKind, op string) (T, bool) {
	var zero T
	r, ok := d.lookupLocked(id, kind)
	if !ok {
		d.failValidation("%s invalid %s handle %d", op, kind, id)
		return zero, false
	}
	return r.(T), true
}

func (d *Device) incRefLocked(r managedRes) {
	if r != nil {
		r.header().refCount++
	}
}

func decRefPtr[T interface {
	comparable
	managedRes
}](d *Device, r T) {
	var zero T
	if r != zero {
		d.decRefLocked(r)
	}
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
	if h.refCount == 0 {
		d.finalizeZeroRefLocked(r)
	}
}

func (d *Device) decRefsLocked(refs []managedRes) {
	for _, r := range refs {
		d.decRefLocked(r)
	}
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

func (d *Device) releaseHandle(id uint64, kind resourceKind) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if (d.closed && !d.closing) || id == 0 {
		return
	}
	r, ok := d.handles[id]
	if !ok || r.header().kind != kind {
		d.failValidation("release invalid or duplicate %s handle %d", kind, id)
		return
	}
	delete(d.handles, id)
	r.header().released = true
	d.decRefLocked(r)
}

func (d *Device) drainPendingLocked() {
	if d.pending == 0 {
		return
	}
	cb, seq, cmd, refs := d.pending, d.pendingSeq, d.pendingCmd, d.pendingRefs
	d.pending, d.pendingSeq, d.pendingCmd, d.pendingRefs = 0, 0, nil, nil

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
	d.decRefsLocked(refs)
	decRefPtr(d, cmd)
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
	d.closing, d.closed = true, true
	d.drainPendingLocked()
	if d.reading == nil {
		d.finishCloseLocked()
	}
}

func (d *Device) finishCloseLocked() {
	order := [...]resourceKind{
		resRenderPassEncoder, resCommandEncoder, resCommandBuffer,
		resRenderPipeline, resBindGroup, resPipelineLayout, resBindGroupLayout,
		resTextureView, resSampler, resShaderModule, resTexture, resBuffer,
	}
	for _, kind := range order {
		for id, r := range d.handles {
			if r.header().kind == kind {
				d.leakedOnClose++
				delete(d.handles, id)
				h := r.header()
				h.released, h.refCount = true, 0
				r.destroyMetal(d)
			}
		}
	}
	d.flushDeferredLocked(true)
	for _, r := range d.deferred {
		if r != nil {
			r.header().deferred = false
			r.destroyMetal(d)
		}
	}
	d.deferred = nil
	d.rt.release(d.queue)
	d.rt.release(d.device)
	d.queue, d.device, d.closing = 0, 0, false
}
