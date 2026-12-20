//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultMaximumDrawableCount   uint64 = 3
	nsWindowOcclusionStateVisible uint64 = 1 << 1
)

type surfaceRes struct {
	layer      uintptr // retained CAMetalLayer
	configured bool
	width      uint32
	height     uint32
	format     webgpu.TextureFormat
	usage      webgpu.TextureUsage
	alphaMode  webgpu.AlphaMode
	currentTex *textureRes // borrowed while currentTex.drawable != 0 && currentTex.surface == s
}

// detachCurrentDrawableLocked transfers ownership of s.currentTex.drawable
// into inFlight.deferred when its draw submission is still in flight, or
// returns the retained handle so the caller can release it outside d.mu.
func (s *surfaceRes) detachCurrentDrawableLocked(d *Device) uintptr {
	tex := s.currentTex
	if tex == nil {
		return 0
	}
	s.currentTex = nil
	drawable := tex.drawable
	seq := tex.lastSubmitSeq
	tex.drawable = 0
	tex.surface = nil
	if drawable == 0 {
		return 0
	}
	return d.deferOrTakeReleaseLocked(drawable, seq)
}

type pendingPresent struct {
	seq      uint64
	cb       uintptr // retained MTLCommandBuffer
	drawable uintptr // retained CAMetalDrawable (0 on presentsWithTransaction path)
}

// presentTracker tracks standalone presentation command buffers outside
// inFlightRing so presenting never consumes a draw ring slot.
type presentTracker struct {
	mu      sync.Mutex
	cond    *sync.Cond
	nextSeq uint64
	pending []pendingPresent
	closed  bool
}

func (p *presentTracker) init(capHint int) {
	p.cond = sync.NewCond(&p.mu)
	p.nextSeq = 1
	p.pending = make([]pendingPresent, 0, normalizeMaxInFlight(capHint))
}

func (p *presentTracker) removeLocked(seq uint64) (pendingPresent, bool) {
	for i := range p.pending {
		if p.pending[i].seq != seq {
			continue
		}
		item := p.pending[i]
		last := len(p.pending) - 1
		p.pending[i] = p.pending[last]
		p.pending[last] = pendingPresent{}
		p.pending = p.pending[:last]
		return item, true
	}
	return pendingPresent{}, false
}

func (d *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if d == nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("metal: nil device"))
	}
	d.mu.Lock()
	unusable := d.unusableLocked()
	d.mu.Unlock()
	if unusable {
		return 0, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	if target.Kind != platform.SurfaceMetalLayer || target.MetalLayer == 0 {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("metal: surface target is not a CAMetalLayer"))
	}
	if !d.rt.msgBoolPtr(target.MetalLayer, d.rt.selIsKindOfClass, d.rt.clsCAMetalLayer) {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("metal: surface target object is not a CAMetalLayer"))
	}

	layer := d.rt.retain(target.MetalLayer)
	d.mu.Lock()
	if d.unusableLocked() {
		d.mu.Unlock()
		d.rt.release(layer)
		return 0, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	id := d.registerLocked(&surfaceRes{layer: layer})
	d.mu.Unlock()
	return webgpu.Surface(id), nil
}

func (d *Device) unusableSurfaceErr() error {
	if err := d.Fault(); err != nil {
		return err
	}
	return errors.New("metal: device closed")
}

func (d *Device) SurfaceCapabilities(surface webgpu.Surface) webgpu.SurfaceCapabilities {
	if d == nil {
		return webgpu.SurfaceCapabilities{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return webgpu.SurfaceCapabilities{}
	}
	if _, ok := lookup[*surfaceRes](d, uint64(surface), "SurfaceCapabilities"); !ok {
		return webgpu.SurfaceCapabilities{}
	}
	return webgpu.SurfaceCapabilities{
		Formats:    []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm},
		AlphaModes: []webgpu.AlphaMode{webgpu.AlphaModeAuto, webgpu.AlphaModeOpaque},
	}
}

func toMetalSurfaceFormat(f webgpu.TextureFormat) (uint64, bool) {
	switch f {
	case webgpu.TextureFormatBGRA8Unorm:
		return mtlPixelFormatBGRA8Unorm, true
	case webgpu.TextureFormatRGBA8Unorm:
		return mtlPixelFormatRGBA8Unorm, true
	default:
		return mtlPixelFormatInvalid, false
	}
}

func (d *Device) ConfigureSurface(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.unusableLocked() {
		d.mu.Unlock()
		return
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "ConfigureSurface")
	if !ok {
		d.mu.Unlock()
		return
	}
	mtlFmt, valid := d.validateSurfaceConfigLocked(cfg)
	if !valid {
		d.mu.Unlock()
		return
	}
	drawToRelease := s.detachCurrentDrawableLocked(d)
	s.format = cfg.Format
	s.usage = cfg.Usage
	s.width = cfg.Width
	s.height = cfg.Height
	s.alphaMode = cfg.AlphaMode
	s.configured = true
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	mtlDev := d.rt.retainWith(&d.ffi.caller, d.device)
	d.mu.Unlock()

	d.rt.release(drawToRelease)
	d.applyLayerConfig(layer, mtlDev, mtlFmt, cfg)
	d.rt.release(mtlDev)
	d.rt.release(layer)
}

func (d *Device) validateSurfaceConfigLocked(cfg webgpu.SurfaceConfiguration) (uint64, bool) {
	mtlFmt, ok := toMetalSurfaceFormat(cfg.Format)
	if !ok {
		d.failValidation("ConfigureSurface unsupported format %d", cfg.Format)
		return 0, false
	}
	if cfg.Width == 0 || cfg.Height == 0 {
		d.failValidation("ConfigureSurface invalid size %dx%d", cfg.Width, cfg.Height)
		return 0, false
	}
	if maxDim := d.info.MaxTextureDimension2D; maxDim > 0 && (cfg.Width > maxDim || cfg.Height > maxDim) {
		d.failValidation("ConfigureSurface size %dx%d exceeds max %d", cfg.Width, cfg.Height, maxDim)
		return 0, false
	}
	if cfg.AlphaMode != webgpu.AlphaModeAuto && cfg.AlphaMode != webgpu.AlphaModeOpaque {
		d.failValidation("ConfigureSurface unsupported alpha mode %d", cfg.AlphaMode)
		return 0, false
	}
	return mtlFmt, true
}

// applyLayerConfig updates only the seven swapchain-owned CAMetalLayer
// properties inside a CATransaction with implicit actions disabled.
// Platform-owned properties (zPosition, cornerRadius, masksToBounds, frame,
// contentsGravity, presentsWithTransaction, delegate, contentsScale) are never
// written, and AlphaModeAuto leaves opaque untouched.
func (d *Device) applyLayerConfig(layer, mtlDev uintptr, mtlFmt uint64, cfg webgpu.SurfaceConfiguration) {
	rt := d.rt
	framebufferOnly := (cfg.Usage & ^webgpu.TextureUsageRenderAttachment) == 0
	size := cgSize{Width: float64(cfg.Width), Height: float64(cfg.Height)}

	rt.withAutoreleasePool(func() {
		hadOuterTx := rt.msgID(rt.clsCATransaction, rt.selCurrentState) != 0
		rt.msgVoid(rt.clsCATransaction, rt.selBegin)
		rt.msgVoidBool(rt.clsCATransaction, rt.selSetDisableActions, true)

		rt.msgVoidPtr(layer, rt.selSetDevice, mtlDev)
		rt.msgVoidU64(layer, rt.selSetPixelFormat, mtlFmt)
		rt.msgVoidCGSize(layer, rt.selSetDrawableSize, size)
		rt.msgVoidU64(layer, rt.selSetMaximumDrawableCount, defaultMaximumDrawableCount)
		rt.msgVoidBool(layer, rt.selSetDisplaySyncEnabled, true)
		rt.msgVoidBool(layer, rt.selSetFramebufferOnly, framebufferOnly)
		if cfg.AlphaMode == webgpu.AlphaModeOpaque {
			rt.msgVoidBool(layer, rt.selSetOpaque, true)
		}

		rt.msgVoid(rt.clsCATransaction, rt.selCommit)
		if !hadOuterTx && !rt.isMainThread() {
			rt.msgVoid(rt.clsCATransaction, rt.selFlush)
		}
	})
}

func (d *Device) UnconfigureSurface(surface webgpu.Surface) {
	if d == nil || surface == 0 {
		return
	}
	d.mu.Lock()
	if d.closeStateValue() == deviceClosed {
		d.mu.Unlock()
		return
	}
	v, ok := d.handles[uint64(surface)]
	s, tok := v.(*surfaceRes)
	if !ok || !tok {
		if !d.unusableLocked() {
			d.failValidation("UnconfigureSurface invalid handle %d", surface)
		}
		d.mu.Unlock()
		return
	}
	drawToRelease := s.detachCurrentDrawableLocked(d)
	s.configured = false
	s.width, s.height = 0, 0
	d.mu.Unlock()

	d.rt.release(drawToRelease)
}

func (d *Device) isLayerOccluded(layer uintptr) bool {
	rt := d.rt
	delegate := rt.msgID(layer, rt.selDelegate)
	if delegate == 0 || !rt.msgBoolPtr(delegate, rt.selRespondsToSelector, rt.selWindow) {
		return false
	}
	win := rt.msgID(delegate, rt.selWindow)
	if win == 0 || !rt.msgBoolPtr(win, rt.selRespondsToSelector, rt.selOcclusionState) {
		return false
	}
	return rt.msgU64(win, rt.selOcclusionState)&nsWindowOcclusionStateVisible == 0
}

func (d *Device) acquireLayerDrawable(layer uintptr, cfgW, cfgH uint32) (drawable, mtlTex uintptr, status webgpu.SurfaceStatus) {
	rt := d.rt
	rt.withAutoreleasePool(func() {
		if d.isLayerOccluded(layer) {
			status = webgpu.SurfaceStatusOccluded
			return
		}
		// Dispatch via objc_msgSend so layer subclasses (for example
		// presentation-feedback layers) observe nextDrawable normally.
		drw := rt.msgID(layer, rt.selNextDrawable)
		if drw == 0 {
			status = webgpu.SurfaceStatusTimeout
			return
		}
		tex := rt.msgID(drw, rt.selTexture)
		if tex == 0 {
			status = webgpu.SurfaceStatusError
			return
		}
		tw := rt.msgU64(tex, rt.selWidth)
		th := rt.msgU64(tex, rt.selHeight)
		if tw != uint64(cfgW) || th != uint64(cfgH) {
			// Discard mismatched drawable by letting the autorelease pool pop.
			status = webgpu.SurfaceStatusOutdated
			return
		}
		drawable = rt.retain(drw)
		mtlTex = rt.retain(tex)
		status = webgpu.SurfaceStatusOptimal
	})
	return drawable, mtlTex, status
}

func (d *Device) CurrentTexture(surface webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if d == nil {
		return 0, webgpu.SurfaceStatusError
	}
	d.mu.Lock()
	v, ok := d.handles[uint64(surface)]
	s, tok := v.(*surfaceRes)
	if d.unusableLocked() {
		var drawToRelease uintptr
		if ok && tok {
			drawToRelease = s.detachCurrentDrawableLocked(d)
		}
		d.mu.Unlock()
		d.rt.release(drawToRelease)
		return 0, webgpu.SurfaceStatusError
	}
	if !ok || !tok {
		d.failValidation("CurrentTexture invalid handle %d", surface)
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	if !s.configured || s.width == 0 || s.height == 0 {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	drawToRelease := s.detachCurrentDrawableLocked(d)
	cfgW, cfgH, cfgFmt, cfgUsage := s.width, s.height, s.format, s.usage
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	d.mu.Unlock()

	d.rt.release(drawToRelease)
	drawable, mtlTex, status := d.acquireLayerDrawable(layer, cfgW, cfgH)
	d.rt.release(layer)
	if status != webgpu.SurfaceStatusOptimal {
		return 0, status
	}

	d.mu.Lock()
	if d.unusableLocked() {
		d.mu.Unlock()
		d.rt.release(mtlTex)
		d.rt.release(drawable)
		return 0, webgpu.SurfaceStatusError
	}
	s2, ok := d.handles[uint64(surface)].(*surfaceRes)
	if !ok || s2 != s || !s.configured || s.width != cfgW || s.height != cfgH {
		d.mu.Unlock()
		d.rt.release(mtlTex)
		d.rt.release(drawable)
		return 0, webgpu.SurfaceStatusOutdated
	}
	staleDraw := s.detachCurrentDrawableLocked(d)
	tex := &textureRes{
		mtlTex:   mtlTex,
		drawable: drawable,
		surface:  s,
		width:    cfgW,
		height:   cfgH,
		format:   cfgFmt,
		bpp:      4,
		usage:    cfgUsage,
	}
	s.currentTex = tex
	id := d.registerLocked(tex)
	d.mu.Unlock()

	d.rt.release(staleDraw)
	return webgpu.Texture(id), webgpu.SurfaceStatusOptimal
}

func (d *Device) Present(surface webgpu.Surface) webgpu.SurfaceStatus {
	if d == nil {
		return webgpu.SurfaceStatusError
	}
	d.mu.Lock()
	v, ok := d.handles[uint64(surface)]
	s, tok := v.(*surfaceRes)
	if d.unusableLocked() {
		var drawToRelease uintptr
		if ok && tok {
			drawToRelease = s.detachCurrentDrawableLocked(d)
		}
		d.mu.Unlock()
		d.rt.release(drawToRelease)
		return webgpu.SurfaceStatusError
	}
	if !ok || !tok || s.currentTex == nil || s.currentTex.drawable == 0 {
		if !ok || !tok {
			d.failValidation("Present invalid handle %d", surface)
		}
		d.mu.Unlock()
		return webgpu.SurfaceStatusError
	}
	tex := s.currentTex
	s.currentTex = nil
	drawable := tex.drawable
	lastDrawSeq := tex.lastSubmitSeq
	tex.drawable = 0
	tex.surface = nil
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	d.mu.Unlock()

	presentsWithTx := d.rt.msgBool(layer, d.rt.selPresentsWithTransaction)
	d.rt.release(layer)

	cbWait, ok := d.submitPresentCmdBuf(drawable, lastDrawSeq, presentsWithTx)
	if !ok {
		return webgpu.SurfaceStatusError
	}
	if !presentsWithTx {
		return webgpu.SurfaceStatusOptimal
	}
	return d.waitAndPresentDrawable(cbWait, drawable)
}

func (d *Device) submitPresentCmdBuf(drawable uintptr, lastDrawSeq uint64, presentsWithTx bool) (cbWait uintptr, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		d.deferReleaseLocked(drawable, lastDrawSeq)
		return 0, false
	}

	c := &d.ffi.caller
	pool := d.rt.pushAutoreleasePool()
	presentCB := d.rt.msgIDWith(c, d.queue, d.rt.selCommandBuffer)
	if presentCB != 0 {
		d.rt.retainWith(c, presentCB)
	}
	d.rt.popAutoreleasePoolWith(c, pool)
	if presentCB == 0 {
		d.deferReleaseLocked(drawable, lastDrawSeq)
		d.recordFault(webgpu.StageDevice, errors.New("metal: present commandBuffer returned nil"))
		return 0, false
	}

	d.present.mu.Lock()
	if d.present.closed || d.isFaulted() {
		d.present.mu.Unlock()
		d.rt.releaseWith(c, presentCB)
		d.deferReleaseLocked(drawable, lastDrawSeq)
		return 0, false
	}
	pSeq := d.present.nextSeq
	d.present.nextSeq++
	if !d.rt.attachPresentHandlerWith(c, presentCB, &d.ffi.scratch, d.id, d.epoch, pSeq) {
		d.present.mu.Unlock()
		d.rt.releaseWith(c, presentCB)
		d.deferReleaseLocked(drawable, lastDrawSeq)
		d.recordFault(webgpu.StageDevice, errors.New("metal: present commandBuffer failed to attach completion handler"))
		return 0, false
	}
	trackedDrawable := drawable
	if presentsWithTx {
		trackedDrawable = 0
		cbWait = d.rt.retainWith(c, presentCB)
	}
	d.present.pending = append(d.present.pending, pendingPresent{
		seq:      pSeq,
		cb:       presentCB,
		drawable: trackedDrawable,
	})
	d.present.mu.Unlock()

	if !presentsWithTx {
		d.rt.msgVoidPtrWith(c, presentCB, d.rt.selPresentDrawable, drawable)
	}
	// Hold d.mu through commit (with present.mu already released) so Close
	// cannot tear down the queue mid-commit and synchronous callbacks cannot deadlock.
	d.rt.msgVoidWith(c, presentCB, d.rt.selCommit)
	return cbWait, true
}

func (d *Device) waitAndPresentDrawable(cbWait, drawable uintptr) webgpu.SurfaceStatus {
	d.rt.msgVoid(cbWait, d.rt.selWaitUntilScheduled)
	status := d.rt.msgU64(cbWait, d.rt.selStatus)
	d.rt.release(cbWait)
	if d.isLost() || status == mtlCommandBufferStatusError {
		d.rt.release(drawable)
		return webgpu.SurfaceStatusError
	}
	d.rt.msgVoid(drawable, d.rt.selPresent)
	d.rt.release(drawable)
	return webgpu.SurfaceStatusOptimal
}

func (d *Device) ReleaseSurface(surface webgpu.Surface) {
	if d == nil || surface == 0 {
		return
	}
	d.mu.Lock()
	if d.closeStateValue() == deviceClosed {
		d.mu.Unlock()
		return
	}
	v, ok := d.handles[uint64(surface)]
	s, tok := v.(*surfaceRes)
	if !ok || !tok {
		if !d.unusableLocked() {
			d.failValidation("ReleaseSurface invalid handle %d", surface)
		}
		d.mu.Unlock()
		return
	}
	delete(d.handles, uint64(surface))
	drawToRelease := s.detachCurrentDrawableLocked(d)
	layer := s.layer
	s.layer = 0
	d.mu.Unlock()

	d.rt.release(drawToRelease)
	d.rt.release(layer)
}

func onPresentCmdBufCompleted(block *completionBlockLiteral, mtlCmdBuf uintptr) {
	if block == nil {
		return
	}
	devID, epoch, seq := block.devID, block.epoch, block.seq
	d := retainActiveDevice(devID)
	if d == nil {
		return
	}
	defer d.activeHandlers.Done()

	var status uint64
	var errCode int64
	var errDesc string
	if mtlCmdBuf != 0 {
		status = d.rt.msgU64(mtlCmdBuf, d.rt.selStatus)
		if status != mtlCommandBufferStatusCompleted {
			errCode, errDesc = d.rt.extractCmdBufferError(mtlCmdBuf)
		}
	}
	d.handlePresentCompletion(epoch, seq, status, errCode, errDesc)
}

func (d *Device) handlePresentCompletion(epoch, seq, status uint64, errCode int64, errDesc string) {
	d.present.mu.Lock()
	if d.present.closed || epoch != d.epoch {
		d.present.mu.Unlock()
		return
	}
	item, found := d.present.removeLocked(seq)
	if found && len(d.present.pending) == 0 {
		d.present.cond.Broadcast()
	}
	d.present.mu.Unlock()

	if !found {
		return
	}
	if status != mtlCommandBufferStatusCompleted {
		stage := webgpu.StageDevice
		if isDeviceLostCmdError(errCode) {
			stage = webgpu.StageDeviceLost
		}
		desc := errDesc
		if desc == "" {
			desc = fmt.Sprintf("present command buffer finished with status %d", status)
		}
		d.recordCompletionFault(completionFault{stage: stage, errCode: errCode, errDesc: desc})
	}
	d.rt.release(item.drawable)
	d.rt.release(item.cb)
}

func (d *Device) drainPresent(closing bool) {
	var stackRel [8]uintptr
	toRelease := stackRel[:0]

	d.present.mu.Lock()
	for len(d.present.pending) > 0 && !d.isLost() && !d.present.closed {
		d.present.cond.Wait()
	}
	if closing {
		d.present.closed = true
		for i := range d.present.pending {
			item := d.present.pending[i]
			if item.drawable != 0 {
				toRelease = append(toRelease, item.drawable)
			}
			if item.cb != 0 {
				toRelease = append(toRelease, item.cb)
			}
		}
		clear(d.present.pending)
		d.present.pending = d.present.pending[:0]
	}
	d.present.cond.Broadcast()
	d.present.mu.Unlock()

	d.rt.releaseBatch(toRelease)
}
