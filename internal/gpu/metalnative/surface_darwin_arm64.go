//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultMaximumDrawableCount   uint64 = 3
	nsWindowOcclusionStateVisible uint64 = 1 << 1
	caTransactionStateExplicit    uint32 = 1 << 1
	supportedSurfaceUsage                = webgpu.TextureUsageRenderAttachment |
		webgpu.TextureUsageCopySource |
		webgpu.TextureUsageTextureBinding
)

// surfaceTestHooks provides deterministic synchronization points for white-box tests.
type surfaceTestHooks struct {
	beforeLayerConfigSet func()
	onLayerConfigFlush   func()
	afterAcquireDrawable func()
	beforePresentFinish  func()
	beforeWaitScheduled  func()
	createColorSpace     func(name uintptr) uintptr
}

var testSurfaceHooks atomic.Pointer[surfaceTestHooks]

type surfaceReleasePair struct {
	drawable uintptr
	mtlTex   uintptr
}

func (p surfaceReleasePair) release(rt *mtlRuntime) {
	rt.release(p.mtlTex)
	rt.release(p.drawable)
}

func (p surfaceReleasePair) releaseWith(rt *mtlRuntime, c *objcCaller) {
	rt.releaseWith(c, p.mtlTex)
	rt.releaseWith(c, p.drawable)
}

type surfaceRes struct {
	layer      uintptr // retained CAMetalLayer
	configured bool
	configGen  uint64 // monotonic generation incremented on Configure/Unconfigure
	width      uint32
	height     uint32
	format     webgpu.TextureFormat
	colorSpace webgpu.SurfaceColorSpace
	usage      webgpu.TextureUsage
	alphaMode  webgpu.AlphaMode
	currentTex *textureRes // borrowed while currentTex.drawable != 0 && currentTex.surface == s
}

// detachCurrentDrawableLocked transfers ownership of both s.currentTex.drawable
// and s.currentTex.mtlTex into inFlight.deferred when its draw submission is
// still in flight, or returns the retained handles so the caller can release
// them outside d.mu. Releasing mtlTex here prevents skipped ReleaseTexture
// paths from pinning the underlying IOSurface inside CAMetalLayer's pool.
func (s *surfaceRes) detachCurrentDrawableLocked(d *Device) surfaceReleasePair {
	tex := s.currentTex
	if tex == nil {
		return surfaceReleasePair{}
	}
	s.currentTex = nil
	seq := tex.lastSubmitSeq
	out := surfaceReleasePair{
		drawable: d.deferOrTakeReleaseLocked(tex.drawable, seq),
		mtlTex:   d.deferOrTakeReleaseLocked(tex.mtlTex, seq),
	}
	tex.drawable = 0
	tex.mtlTex = 0
	tex.surface = nil
	return out
}

type pendingPresent struct {
	seq      uint64
	cb       uintptr // retained MTLCommandBuffer
	drawable uintptr // retained CAMetalDrawable (0 on presentsWithTransaction path)
}

// presentTracker tracks standalone presentation command buffers outside
// inFlightRing so presenting never consumes a draw ring slot.
type presentTracker struct {
	mu          sync.Mutex
	cond        *sync.Cond
	nextSeq     uint64
	pending     []pendingPresent
	completing  int // callbacks executing fault recording / release after claiming item
	syncPending int // presentsWithTransaction waiters running waitUntilScheduled / present
	closed      bool
}

func (p *presentTracker) init(capHint int) {
	p.cond = sync.NewCond(&p.mu)
	p.nextSeq = 1
	p.pending = make([]pendingPresent, 0, normalizeMaxInFlight(capHint))
}

func (p *presentTracker) busyLocked() bool {
	return len(p.pending) > 0 || p.completing > 0 || p.syncPending > 0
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

func (d *Device) releaseDrawableDeferred(drawable uintptr, lastDrawSeq uint64) {
	if drawable == 0 {
		return
	}
	d.mu.Lock()
	if d.closeStateValue() == deviceClosed {
		d.mu.Unlock()
		d.rt.release(drawable)
		return
	}
	imm := d.deferOrTakeReleaseLocked(drawable, lastDrawSeq)
	d.mu.Unlock()
	d.rt.release(imm)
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
	defer func() {
		if layer != 0 {
			d.rt.release(layer)
		}
	}()
	d.mu.Lock()
	if d.unusableLocked() {
		d.mu.Unlock()
		return 0, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	id := d.registerLocked(&surfaceRes{layer: layer})
	layer = 0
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
	colorSpaces := []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	formats := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm}
	if d.colorSpaceAvailable(d.rt.cgColorSpaceDisplayP3) {
		colorSpaces = append(colorSpaces, webgpu.SurfaceColorSpaceDisplayP3)
	}
	if d.colorSpaceAvailable(d.rt.cgColorSpaceExtendedLinearSRGB) {
		colorSpaces = append(colorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
		formats = append(formats, webgpu.TextureFormatRGBA16Float)
	}
	return webgpu.SurfaceCapabilities{
		Formats:     formats,
		AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeAuto, webgpu.AlphaModeOpaque},
		ColorSpaces: colorSpaces,
	}
}

var _ webgpu.SurfaceColorConfigurator = (*Device)(nil)

func (d *Device) colorSpaceAvailable(name uintptr) bool {
	return d.rt.cgColorSpaceCreateWithName != nil && d.rt.cgColorSpaceRelease != nil && name != 0
}

func (d *Device) colorSpaceName(cs webgpu.SurfaceColorSpace) (uintptr, bool) {
	switch cs {
	case webgpu.SurfaceColorSpaceSRGB:
		return d.rt.cgColorSpaceSRGB, d.rt.cgColorSpaceSRGB != 0
	case webgpu.SurfaceColorSpaceDisplayP3:
		return d.rt.cgColorSpaceDisplayP3, d.rt.cgColorSpaceDisplayP3 != 0
	case webgpu.SurfaceColorSpaceExtendedLinearSRGB:
		return d.rt.cgColorSpaceExtendedLinearSRGB, d.rt.cgColorSpaceExtendedLinearSRGB != 0
	default:
		return 0, false
	}
}

// createLayerColorSpace creates an owned (+1) CGColorSpaceRef before touching
// CAMetalLayer or surface state. Returning ErrSurfaceConfigRejected prevents
// nil overwrites and avoids poisoning the shared Device.
func (d *Device) createLayerColorSpace(cs webgpu.SurfaceColorSpace) (uintptr, error) {
	name, ok := d.colorSpaceName(cs)
	if !ok {
		return 0, fmt.Errorf("%w: metalnative: unsupported or unavailable color space %v", webgpu.ErrSurfaceConfigRejected, cs)
	}
	if d.rt.cgColorSpaceCreateWithName == nil || d.rt.cgColorSpaceRelease == nil {
		return 0, fmt.Errorf("%w: metalnative: CoreGraphics color space API unavailable", webgpu.ErrSurfaceConfigRejected)
	}
	createFn := d.rt.cgColorSpaceCreateWithName
	if h := testSurfaceHooks.Load(); h != nil && h.createColorSpace != nil {
		createFn = h.createColorSpace
	}
	csRef := createFn(name)
	if csRef == 0 {
		return 0, fmt.Errorf("%w: metalnative: CGColorSpaceCreateWithName(%v) returned nil", webgpu.ErrSurfaceConfigRejected, cs)
	}
	return csRef, nil
}

func toMetalSurfaceFormat(f webgpu.TextureFormat) (mtlFmt, bpp uint64, ok bool) {
	switch f {
	case webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm, webgpu.TextureFormatRGBA16Float:
		return toMetalPixelFormat(f)
	default:
		return mtlPixelFormatInvalid, 0, false
	}
}

func isValidMetalSurfaceColorPair(format webgpu.TextureFormat, colorSpace webgpu.SurfaceColorSpace) bool {
	switch format {
	case webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm:
		return colorSpace == webgpu.SurfaceColorSpaceSRGB || colorSpace == webgpu.SurfaceColorSpaceDisplayP3
	case webgpu.TextureFormatRGBA16Float:
		return colorSpace == webgpu.SurfaceColorSpaceExtendedLinearSRGB
	default:
		return false
	}
}

// ConfigureSurface applies cfg without poisoning the shared Device on
// recoverable color-space rejection. Callers that need the rejection error
// should use ConfigureSurfaceColor.
func (d *Device) ConfigureSurface(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	_ = d.ConfigureSurfaceColor(surface, cfg)
}

func (d *Device) ConfigureSurfaceColor(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
	if d == nil {
		return webgpu.WrapStage(webgpu.StageSurface, errors.New("metal: nil device"))
	}
	d.mu.Lock()
	if d.unusableLocked() {
		err := d.unusableSurfaceErr()
		d.mu.Unlock()
		return webgpu.WrapStage(webgpu.StageSurface, err)
	}
	d.mu.Unlock()

	if !isValidMetalSurfaceColorPair(cfg.Format, cfg.ColorSpace) {
		return fmt.Errorf("%w: metalnative: invalid surface format/color space pair %v/%v", webgpu.ErrSurfaceConfigRejected, cfg.Format, cfg.ColorSpace)
	}
	csRef, csErr := d.createLayerColorSpace(cfg.ColorSpace)
	if csErr != nil {
		// Do not poison the shared Device or overwrite an existing CAMetalLayer colorspace.
		return csErr
	}
	defer d.rt.cgColorSpaceRelease(csRef)

	d.mu.Lock()
	if d.unusableLocked() {
		err := d.unusableSurfaceErr()
		d.mu.Unlock()
		return webgpu.WrapStage(webgpu.StageSurface, err)
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "ConfigureSurface")
	if !ok {
		err := d.Fault()
		d.mu.Unlock()
		return webgpu.WrapStage(webgpu.StageSurface, err)
	}
	mtlFmt, valid := d.validateSurfaceConfigLocked(cfg)
	if !valid {
		err := d.Fault()
		d.mu.Unlock()
		return webgpu.WrapStage(webgpu.StageSurface, err)
	}
	detached := s.detachCurrentDrawableLocked(d)
	s.format = cfg.Format
	s.colorSpace = cfg.ColorSpace
	s.usage = cfg.Usage
	s.width = cfg.Width
	s.height = cfg.Height
	s.alphaMode = cfg.AlphaMode
	s.configured = true
	s.configGen++
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	mtlDev := d.rt.retainWith(&d.ffi.caller, d.device)
	d.mu.Unlock()

	defer d.rt.release(layer)
	defer d.rt.release(mtlDev)
	defer func() {
		if detached != (surfaceReleasePair{}) {
			detached.release(d.rt)
		}
	}()
	detached.release(d.rt)
	detached = surfaceReleasePair{}
	d.applyLayerConfig(layer, mtlDev, mtlFmt, csRef, cfg)
	return nil
}

func (d *Device) validateSurfaceConfigLocked(cfg webgpu.SurfaceConfiguration) (uint64, bool) {
	mtlFmt, _, ok := toMetalSurfaceFormat(cfg.Format)
	if !ok {
		d.failValidation("ConfigureSurface unsupported format %d", cfg.Format)
		return 0, false
	}
	if cfg.Usage == 0 || cfg.Usage&webgpu.TextureUsageRenderAttachment == 0 || cfg.Usage&^supportedSurfaceUsage != 0 {
		d.failValidation("ConfigureSurface unsupported usage %#x", uint64(cfg.Usage))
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

// applyLayerConfig updates only the nine swapchain-owned CAMetalLayer
// properties (including colorspace, making this the sole runtime writer) inside
// a CATransaction with implicit actions disabled.
// Platform-owned properties (zPosition, cornerRadius, masksToBounds, frame,
// contentsGravity, presentsWithTransaction, delegate, contentsScale)
// are never written, and AlphaModeAuto leaves opaque untouched.
func (d *Device) applyLayerConfig(layer, mtlDev uintptr, mtlFmt uint64, colorSpaceRef uintptr, cfg webgpu.SurfaceConfiguration) {
	rt := d.rt
	framebufferOnly := (cfg.Usage & ^webgpu.TextureUsageRenderAttachment) == 0
	size := cgSize{Width: float64(cfg.Width), Height: float64(cfg.Height)}

	rt.withAutoreleasePool(func() {
		hadOuterTx := false
		if rt.hasCurrentState {
			// currentState returns 0 (none), 1 (implicit), or 2 (explicit transaction).
			// Only an explicit outer transaction owns commit/flush; implicit state (1)
			// on an off-main thread must still be flushed so layer updates take effect.
			hadOuterTx = uint32(rt.msgU64(rt.clsCATransaction, rt.selCurrentState))&caTransactionStateExplicit != 0
		}
		rt.msgVoid(rt.clsCATransaction, rt.selBegin)
		committedNormally := false
		defer func() {
			rt.msgVoid(rt.clsCATransaction, rt.selCommit)
			if committedNormally && !hadOuterTx && !rt.isMainThread() {
				rt.msgVoid(rt.clsCATransaction, rt.selFlush)
				if h := testSurfaceHooks.Load(); h != nil && h.onLayerConfigFlush != nil {
					h.onLayerConfigFlush()
				}
			}
		}()

		rt.msgVoidBool(rt.clsCATransaction, rt.selSetDisableActions, true)
		if h := testSurfaceHooks.Load(); h != nil && h.beforeLayerConfigSet != nil {
			h.beforeLayerConfigSet()
		}

		rt.msgVoidPtr(layer, rt.selSetDevice, mtlDev)
		rt.msgVoidU64(layer, rt.selSetPixelFormat, mtlFmt)
		rt.msgVoidPtr(layer, rt.selSetColorspace, colorSpaceRef)
		rt.msgVoidBool(layer, rt.selSetWantsExtendedDynamicRangeContent, cfg.ColorSpace == webgpu.SurfaceColorSpaceExtendedLinearSRGB)
		rt.msgVoidCGSize(layer, rt.selSetDrawableSize, size)
		rt.msgVoidU64(layer, rt.selSetMaximumDrawableCount, defaultMaximumDrawableCount)
		rt.msgVoidBool(layer, rt.selSetDisplaySyncEnabled, true)
		rt.msgVoidBool(layer, rt.selSetFramebufferOnly, framebufferOnly)
		if cfg.AlphaMode == webgpu.AlphaModeOpaque {
			rt.msgVoidBool(layer, rt.selSetOpaque, true)
		}
		committedNormally = true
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
	detached := s.detachCurrentDrawableLocked(d)
	s.configured = false
	s.configGen++
	s.width, s.height = 0, 0
	d.mu.Unlock()

	detached.release(d.rt)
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

func (d *Device) acquireLayerDrawable(layer uintptr, cfgW, cfgH uint32, wantMtlFmt uint64) (drawable, mtlTex uintptr, status webgpu.SurfaceStatus) {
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
		tfmt := rt.msgU64(tex, rt.selPixelFormat)
		if tw != uint64(cfgW) || th != uint64(cfgH) || tfmt != wantMtlFmt {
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
		var detached surfaceReleasePair
		if ok && tok {
			detached = s.detachCurrentDrawableLocked(d)
		}
		d.mu.Unlock()
		detached.release(d.rt)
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
	wantMtlFmt, bpp, fmtOK := toMetalSurfaceFormat(s.format)
	if !fmtOK {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	detached := s.detachCurrentDrawableLocked(d)
	cfgW, cfgH, cfgFmt, cfgUsage, gen := s.width, s.height, s.format, s.usage, s.configGen
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	d.mu.Unlock()

	defer d.rt.release(layer)
	defer func() {
		if detached != (surfaceReleasePair{}) {
			detached.release(d.rt)
		}
	}()
	detached.release(d.rt)
	detached = surfaceReleasePair{}
	drawable, mtlTex, status := d.acquireLayerDrawable(layer, cfgW, cfgH, wantMtlFmt)
	if status != webgpu.SurfaceStatusOptimal {
		return 0, status
	}
	claimed := false
	defer func() {
		if !claimed {
			d.rt.release(mtlTex)
			d.rt.release(drawable)
		}
	}()
	if h := testSurfaceHooks.Load(); h != nil && h.afterAcquireDrawable != nil {
		h.afterAcquireDrawable()
	}

	d.mu.Lock()
	if d.unusableLocked() {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	s2, ok := d.handles[uint64(surface)].(*surfaceRes)
	if !ok || s2 != s || !s.configured {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	if s.configGen != gen {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusOutdated
	}
	stale := s.detachCurrentDrawableLocked(d)
	tex := &textureRes{
		mtlTex:   mtlTex,
		drawable: drawable,
		surface:  s,
		width:    cfgW,
		height:   cfgH,
		format:   cfgFmt,
		bpp:      bpp,
		usage:    cfgUsage,
	}
	s.currentTex = tex
	id := d.registerLocked(tex)
	claimed = true
	d.mu.Unlock()

	defer stale.release(d.rt)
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
		var detached surfaceReleasePair
		if ok && tok {
			detached = s.detachCurrentDrawableLocked(d)
		}
		d.mu.Unlock()
		detached.release(d.rt)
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
	// Detach mtlTex alongside drawable so callers that skip ReleaseTexture on
	// non-Optimal Present cannot pin the IOSurface inside CAMetalLayer's pool.
	mtlTexToRelease := d.deferOrTakeReleaseLocked(tex.mtlTex, lastDrawSeq)
	tex.drawable = 0
	tex.mtlTex = 0
	tex.surface = nil
	layer := d.rt.retainWith(&d.ffi.caller, s.layer)
	d.mu.Unlock()

	submitted := false
	defer func() {
		d.rt.release(mtlTexToRelease)
		d.rt.release(layer)
		if !submitted {
			d.releaseDrawableDeferred(drawable, lastDrawSeq)
		}
	}()

	presentsWithTx := d.rt.msgBool(layer, d.rt.selPresentsWithTransaction)
	cbWait, ok := d.submitPresentCmdBuf(drawable, lastDrawSeq, presentsWithTx)
	submitted = true
	if !ok {
		return webgpu.SurfaceStatusError
	}
	if !presentsWithTx {
		return webgpu.SurfaceStatusOptimal
	}
	return d.waitAndPresentDrawable(cbWait, drawable, lastDrawSeq)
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
		d.present.syncPending++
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

func (d *Device) waitAndPresentDrawable(cbWait, drawable uintptr, lastDrawSeq uint64) (st webgpu.SurfaceStatus) {
	st = webgpu.SurfaceStatusError
	presentDone := false
	defer func() {
		d.rt.release(cbWait)
		if presentDone {
			d.rt.release(drawable)
		} else {
			d.releaseDrawableDeferred(drawable, lastDrawSeq)
		}
		d.present.mu.Lock()
		d.present.syncPending--
		if !d.present.busyLocked() {
			d.present.cond.Broadcast()
		}
		d.present.mu.Unlock()
	}()

	d.rt.withAutoreleasePool(func() {
		if h := testSurfaceHooks.Load(); h != nil && h.beforeWaitScheduled != nil {
			h.beforeWaitScheduled()
		}
		d.rt.msgVoid(cbWait, d.rt.selWaitUntilScheduled)
		status := d.rt.msgU64(cbWait, d.rt.selStatus)
		if d.Closed() || d.isFaulted() || status == mtlCommandBufferStatusError {
			return
		}
		d.rt.msgVoid(drawable, d.rt.selPresent)
		presentDone = true
		st = webgpu.SurfaceStatusOptimal
	})
	return st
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
	detached := s.detachCurrentDrawableLocked(d)
	layer := s.layer
	s.layer = 0
	d.mu.Unlock()

	defer d.rt.release(layer)
	detached.release(d.rt)
}

func (d *Device) finishPresentCompleting() {
	d.present.mu.Lock()
	d.present.completing--
	if !d.present.busyLocked() {
		d.present.cond.Broadcast()
	}
	d.present.mu.Unlock()
}

func onPresentCmdBufCompleted(block *completionBlockLiteral, mtlCmdBuf uintptr) {
	var d *Device
	var completing bool
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
		if d != nil {
			if completing {
				d.finishPresentCompleting()
			}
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

	var status uint64
	var errCode int64
	var errDesc string
	if mtlCmdBuf != 0 {
		status = d.rt.msgU64(mtlCmdBuf, d.rt.selStatus)
		if status != mtlCommandBufferStatusCompleted {
			errCode, errDesc = d.rt.extractCmdBufferError(mtlCmdBuf)
		}
	}
	d.handlePresentCompletionCore(epoch, seq, status, errCode, errDesc, &completing)
}

func (d *Device) handlePresentCompletion(epoch, seq, status uint64, errCode int64, errDesc string) {
	d.handlePresentCompletionCore(epoch, seq, status, errCode, errDesc, nil)
}

func (d *Device) handlePresentCompletionCore(epoch, seq, status uint64, errCode int64, errDesc string, deferCompleting *bool) {
	d.present.mu.Lock()
	if d.present.closed || epoch != d.epoch {
		d.present.mu.Unlock()
		return
	}
	item, found := d.present.removeLocked(seq)
	if !found {
		d.present.mu.Unlock()
		return
	}
	// Keep presentTracker busy until fault latching and native releases finish
	// so WaitIdle cannot return before completion effects become visible.
	d.present.completing++
	if deferCompleting != nil {
		*deferCompleting = true
	}
	d.present.mu.Unlock()

	if deferCompleting == nil {
		defer d.finishPresentCompleting()
	}

	if h := testSurfaceHooks.Load(); h != nil && h.beforePresentFinish != nil {
		h.beforePresentFinish()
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
	for d.present.busyLocked() && !d.isLost() && !d.present.closed {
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
