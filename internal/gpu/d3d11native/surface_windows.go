//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	dxgiStatusOccluded               uint32 = 0x087A0001
	dxgiErrorFrameStatisticsDisjoint uint32 = 0x887A000B
	dxgiUsageShaderInput             uint32 = 0x10
	dxgiUsageRenderTargetOutput      uint32 = 0x20
	dxgiScalingNone                  uint32 = 1
	dxgiSwapEffectFlipDiscard        uint32 = 4
	dxgiAlphaModeIgnore              uint32 = 3
	dxgiSwapChainFlagWaitableObject  uint32 = 0x40
	dxgiMWANoAltEnter                uint32 = 0x2
	dxgiPresentTest                  uint32 = 0x1
	dxgiSwapChainBufferCount         uint32 = 3
	dxgiMaxFrameLatency              uint32 = 1

	dxgiColorSpaceRGBFullG22NoneP709          uint32 = 0
	dxgiColorSpaceRGBFullG10NoneP709          uint32 = 1
	dxgiSwapChainColorSpaceSupportFlagPresent uint32 = 1

	allowedSurfaceUsage = webgpu.TextureUsageCopySource |
		webgpu.TextureUsageCopyDestination |
		webgpu.TextureUsageTextureBinding |
		webgpu.TextureUsageRenderAttachment
)

type surfaceRes struct {
	hwnd             uintptr
	scRGBUnsupported bool
	configured       bool
	lost             bool
	outdated         bool
	released         bool
	configGen        uint64
	dxgiInFlight     bool
	retiringBundles  int
	bundle           *swapchainBundle
	currentTex       *textureRes
	binder           *PresentationBinder
	acquiredSubmitID uint64
	tracker          presentTracker
}

type swapchainBundle struct {
	swapChain1         uintptr
	swapChain2         uintptr
	swapChain3         uintptr
	colorSpace         webgpu.SurfaceColorSpace
	waitableObj        windows.Handle
	refs               uint32
	retiring           bool
	waitableTokenHeld  bool
	occluded           bool
	width              uint32
	height             uint32
	format             webgpu.TextureFormat
	dxgiFormat         uint32
	usage              webgpu.TextureUsage
	views              map[*textureViewRes]struct{}
	lastSubmitSeq      uint64
	statsScratch       dxgiFrameStatistics
	lastPresentScratch uint32
	qpcScratch         int64
}

type bundleReleasePayload struct {
	waitableObj windows.Handle
	swapChain3  uintptr
	swapChain2  uintptr
	swapChain1  uintptr
}

func (b *swapchainBundle) takeReleasePayload() bundleReleasePayload {
	p := bundleReleasePayload{
		waitableObj: b.waitableObj,
		swapChain3:  b.swapChain3,
		swapChain2:  b.swapChain2,
		swapChain1:  b.swapChain1,
	}
	b.waitableObj = 0
	b.swapChain3 = 0
	b.swapChain2 = 0
	b.swapChain1 = 0
	return p
}

func texUnavailable(tex *textureRes) bool {
	return tex == nil || tex.detached || tex.d3dTex == 0 || (tex.swapchain != nil && tex.swapchain.retiring)
}

func viewUnavailable(v *textureViewRes) bool {
	return v == nil || v.detached || (v.swapchain != nil && v.swapchain.retiring) || texUnavailable(v.tex)
}

func querySameOriginDXGIFactory2(d3dDev uintptr) (uintptr, error) {
	var dxgiDev uintptr
	if hr := comQueryInterface(d3dDev, &iidIDXGIDevice, &dxgiDev); int32(hr) < 0 || dxgiDev == 0 {
		return 0, hrErr("QI(IDXGIDevice)", hr)
	}
	defer comRelease(dxgiDev)
	var ad uintptr
	if hr := dxgiDeviceGetAdapter(dxgiDev, &ad); int32(hr) < 0 || ad == 0 {
		return 0, hrErr("IDXGIDevice.GetAdapter", hr)
	}
	defer comRelease(ad)
	var factory2 uintptr
	if hr := dxgiObjectGetParent(ad, &iidIDXGIFactory2, &factory2); int32(hr) < 0 || factory2 == 0 {
		return 0, hrErr("IDXGIAdapter.GetParent(IDXGIFactory2)", hr)
	}
	return factory2, nil
}

func (d *Device) lookupSurfaceLocked(h webgpu.Surface) (*surfaceRes, bool) {
	v, ok := d.handles[uint64(h)].(*surfaceRes)
	return v, ok
}

func (d *Device) markTexImmediateWriteLocked(tex *textureRes) {
	d.markImmediateWriteLocked(&tex.lastSubmitSeq)
	if tex.swapchain != nil {
		markSeqMax(&tex.swapchain.lastSubmitSeq, tex.lastSubmitSeq)
	}
}

func (d *Device) closeWinHandle(h windows.Handle) {
	if h == 0 {
		return
	}
	if d.hooks != nil && d.hooks.closeHandle != nil {
		_ = d.hooks.closeHandle(h)
		return
	}
	_ = windows.CloseHandle(h)
}

func (d *Device) releaseBundlePayload(p bundleReleasePayload) {
	d.closeWinHandle(p.waitableObj)
	d.releaseCOMObj(p.swapChain3)
	d.releaseCOMObj(p.swapChain2)
	d.releaseCOMObj(p.swapChain1)
}

func (d *Device) releaseBackbufsFlushAndBundlesLocked(backbufCOMs []uintptr, bundles []bundleReleasePayload) {
	if len(backbufCOMs) == 0 && len(bundles) == 0 {
		return
	}
	d.mu.Unlock()
	d.releaseCOMSlice(backbufCOMs)
	d.mu.Lock()
	if d.d3dCtx != 0 {
		ctxFlush(d.d3dCtx)
	}
	d.mu.Unlock()
	for i := range bundles {
		d.releaseBundlePayload(bundles[i])
	}
	d.mu.Lock()
}

func (d *Device) unbindOMAndSRVLocked() {
	if d.d3dCtx != 0 {
		ctxOMSetRenderTargets(d.d3dCtx, 0, nil, 0)
		ctxPSSetShaderResources(d.d3dCtx, 0, 2, &nullTwoSRVs[0])
	}
}

func (d *Device) callCreateSwapChainForHwnd(factory, dev, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32 {
	if d.hooks != nil && d.hooks.createSwapChainHwnd != nil {
		return d.hooks.createSwapChainHwnd(factory, dev, hwnd, desc, out)
	}
	return dxgiFactory2CreateSwapChainForHwnd(factory, dev, hwnd, desc, out)
}

func (d *Device) callMakeWindowAssociation(factory, hwnd uintptr, flags uint32) uint32 {
	if d.hooks != nil && d.hooks.makeWindowAssociation != nil {
		return d.hooks.makeWindowAssociation(factory, hwnd, flags)
	}
	return dxgiFactoryMakeWindowAssociation(factory, hwnd, flags)
}

func (d *Device) callQISwapChain2(sc1 uintptr, out *uintptr) uint32 {
	if d.hooks != nil && d.hooks.qiSwapChain2 != nil {
		return d.hooks.qiSwapChain2(sc1, &iidIDXGISwapChain2, out)
	}
	return comQueryInterface(sc1, &iidIDXGISwapChain2, out)
}

// setSwapchainColorUnlocked runs after creating or resizing the buffers. The
// caller owns the returned interface even when checking or setting the color
// space fails, so rollback can reuse it and retirement releases it exactly once.
// The failing operation and HRESULT let callers prioritize device loss over rollback.
func (d *Device) setSwapchainColorUnlocked(sc1, sc3 uintptr, cs webgpu.SurfaceColorSpace) (uintptr, string, uint32, error) {
	if sc3 == 0 {
		qi := comQueryInterface
		if d.hooks != nil && d.hooks.qiSwapChain3 != nil {
			qi = d.hooks.qiSwapChain3
		}
		out := new(uintptr)
		hr := qi(sc1, &iidIDXGISwapChain3, out)
		if int32(hr) < 0 || *out == 0 {
			// Older DXGI versions present 8-bit buffers in sRGB by default.
			if cs == webgpu.SurfaceColorSpaceSRGB && !isDeviceLostHRESULT(hr) {
				return 0, "", 0, nil
			}
			return 0, "QI(IDXGISwapChain3)", hr, hrErr("QI(IDXGISwapChain3)", hr)
		}
		sc3 = *out
	}
	target := dxgiColorSpaceRGBFullG22NoneP709
	if cs == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		target = dxgiColorSpaceRGBFullG10NoneP709
	}
	check, set := swapChain3CheckColorSpaceSupport, swapChain3SetColorSpace1
	if d.hooks != nil && d.hooks.checkColorSpaceSupport != nil {
		check = d.hooks.checkColorSpaceSupport
	}
	if d.hooks != nil && d.hooks.setColorSpace1 != nil {
		set = d.hooks.setColorSpace1
	}
	flags := new(uint32)
	if hr := check(sc3, target, flags); int32(hr) < 0 {
		const op = "IDXGISwapChain3.CheckColorSpaceSupport"
		return sc3, op, hr, hrErr(op, hr)
	}
	if *flags&dxgiSwapChainColorSpaceSupportFlagPresent == 0 {
		return sc3, "", 0, fmt.Errorf("d3d11native: cannot present color space %v", cs)
	}
	if hr := set(sc3, target); int32(hr) < 0 {
		const op = "IDXGISwapChain3.SetColorSpace1"
		return sc3, op, hr, hrErr(op, hr)
	}
	return sc3, "", 0, nil
}

func (d *Device) callSetMaxFrameLatency(sc2 uintptr, maxLatency uint32) uint32 {
	if d.hooks != nil && d.hooks.setMaxFrameLatency != nil {
		return d.hooks.setMaxFrameLatency(sc2, maxLatency)
	}
	return swapChain2SetMaximumFrameLatency(sc2, maxLatency)
}

func (d *Device) callGetWaitableObject(sc2 uintptr) uintptr {
	if d.hooks != nil && d.hooks.getWaitableObj != nil {
		return d.hooks.getWaitableObj(sc2)
	}
	return swapChain2GetFrameLatencyWaitableObject(sc2)
}

func (d *Device) callResizeBuffers(sc uintptr, bufferCount, width, height, format, flags uint32) uint32 {
	if d.hooks != nil && d.hooks.resizeBuffers != nil {
		return d.hooks.resizeBuffers(sc, bufferCount, width, height, format, flags)
	}
	return swapChainResizeBuffers(sc, bufferCount, width, height, format, flags)
}

func (d *Device) callPresent1(sc1 uintptr, syncInterval, presentFlags uint32) uint32 {
	if d.hooks != nil && d.hooks.present1 != nil {
		return d.hooks.present1(sc1, syncInterval, presentFlags, &zeroPresentParams)
	}
	return swapChain1Present1(sc1, syncInterval, presentFlags, &zeroPresentParams)
}

func (d *Device) callGetBuffer(sc uintptr, out *uintptr) uint32 {
	if d.hooks != nil && d.hooks.getBuffer != nil {
		return d.hooks.getBuffer(sc, 0, &iidID3D11Texture2D, out)
	}
	return swapChainGetBuffer(sc, 0, &iidID3D11Texture2D, out)
}

func (d *Device) callGetFrameStatistics(sc uintptr, out *dxgiFrameStatistics) uint32 {
	if d.hooks != nil && d.hooks.getFrameStatistics != nil {
		return d.hooks.getFrameStatistics(sc, out)
	}
	return swapChainGetFrameStatistics(sc, out)
}

func (d *Device) callGetLastPresentCount(sc uintptr, out *uint32) uint32 {
	if d.hooks != nil && d.hooks.getLastPresentCount != nil {
		return d.hooks.getLastPresentCount(sc, out)
	}
	return swapChainGetLastPresentCount(sc, out)
}

func (d *Device) callQueryQPC(out *int64) bool {
	if d.hooks != nil && d.hooks.queryQPC != nil {
		return d.hooks.queryQPC(out)
	}
	return queryQPC(out)
}

func (s *surfaceRes) clearAcquiredSubmitLocked() {
	id := s.acquiredSubmitID
	s.acquiredSubmitID = 0
	if id != 0 && s.binder != nil {
		s.binder.clearAcquired(id)
	}
}

func (s *surfaceRes) takePresentedSubmitIDLocked() uint64 {
	id := s.acquiredSubmitID
	s.acquiredSubmitID = 0
	if id == 0 || s.binder == nil {
		return 0
	}
	return s.binder.takeAcquired(id)
}

func (s *surfaceRes) canPollFeedbackLocked() bool {
	return !s.released && !s.lost && s.configured && s.bundle != nil && !s.dxgiInFlight && !s.bundle.retiring
}

func (d *Device) surfaceGenerationLiveLocked(op string, s *surfaceRes, b *swapchainBundle, myGen uint64) bool {
	return d.canOperateLocked(op) &&
		!s.released && !s.lost && s.bundle == b && s.configGen == myGen && !b.retiring
}

func (d *Device) pollFrameStatsUnlocked(b *swapchainBundle) (hr uint32, stats dxgiFrameStatistics, qpcNow int64) {
	b.statsScratch = dxgiFrameStatistics{}
	b.qpcScratch = 0
	hr = d.callGetFrameStatistics(b.swapChain1, &b.statsScratch)
	if !d.callQueryQPC(&b.qpcScratch) {
		b.qpcScratch = 0
	}
	return hr, b.statsScratch, b.qpcScratch
}

func (d *Device) pollLastPresentCountUnlocked(b *swapchainBundle) (hr, count uint32, qpcNow int64) {
	b.lastPresentScratch = 0
	b.qpcScratch = 0
	hr = d.callGetLastPresentCount(b.swapChain1, &b.lastPresentScratch)
	if !d.callQueryQPC(&b.qpcScratch) {
		b.qpcScratch = 0
	}
	return hr, b.lastPresentScratch, b.qpcScratch
}

func (d *Device) applyFrameStatsLocked(
	op string, s *surfaceRes, b *swapchainBundle, myGen uint64,
	hr uint32, stats dxgiFrameStatistics, qpcNow int64,
	out []RawPresentFeedback,
) int {
	if isDeviceLostHRESULT(hr) {
		d.recordHRFault("IDXGISwapChain.GetFrameStatistics", hr)
		if s.bundle == b && s.configGen == myGen {
			s.tracker.reset()
		}
		return 0
	}
	if !d.surfaceGenerationLiveLocked(op, s, b, myGen) {
		return 0
	}
	if hr == 0 {
		return s.tracker.settleOK(stats.PresentCount, stats.SyncRefreshCount, stats.SyncQPCTime, qpcNow, out)
	}
	// DXGI_ERROR_FRAME_STATISTICS_DISJOINT and other non-device-lost errors
	// (such as UNSUPPORTED/NOT_CURRENTLY_AVAILABLE/E_FAIL on RDP or WARP)
	// must not poison Device.fault; honestly drain pending entries as Disjoint.
	return s.tracker.drainDisjoint(qpcNow, out)
}

// detachCurrentTexLocked invalidates the surface's active backbuffer texture
// and all views registered on its bundle, moving COM pointers into deferred release.
func (d *Device) detachCurrentTexLocked(s *surfaceRes) {
	s.clearAcquiredSubmitLocked()
	tex := s.currentTex
	if tex == nil {
		return
	}
	b := tex.swapchain
	tex.detached = true
	tex.ownerSurface = nil
	s.currentTex = nil
	if tex.handleID != 0 {
		if cur, ok := d.handles[uint64(tex.handleID)]; ok && cur == tex {
			delete(d.handles, uint64(tex.handleID))
			if tex.refs > 0 {
				tex.refs--
			}
		}
		tex.handleID = 0
	}
	if tex.d3dTex != 0 {
		d.deferReleaseBundleCOMLocked(tex.d3dTex, tex.lastSubmitSeq, b)
		tex.d3dTex = 0
	}
	if b != nil {
		for v := range b.views {
			v.detached = true
			vSeq := max(v.lastSubmitSeq, tex.lastSubmitSeq)
			if v.srv != 0 {
				d.deferReleaseBundleCOMLocked(v.srv, vSeq, b)
				v.srv = 0
			}
			if v.rtv != 0 {
				d.deferReleaseBundleCOMLocked(v.rtv, vSeq, b)
				v.rtv = 0
			}
			v.swapchain = nil
		}
		clear(b.views)
	}
	// Publish a fence for standalone WriteTexture uploads targeting this backbuffer
	// so deferred COM cleanup advances without requiring a subsequent Submit.
	if b != nil && d.immediatePending && tex.lastSubmitSeq > d.waiter.lastSubmittedSeq.Load() &&
		d.closeState.Load() == uint32(deviceOpen) && !d.DeviceLost() && !d.waiter.waiterFaulted.Load() {
		_, _, _ = d.signalFenceAsyncLocked()
	}
}

func (d *Device) extractSurfaceForCloseLocked(s *surfaceRes, backbufCOMs *[]uintptr, bundles *[]bundleReleasePayload) {
	s.released = true
	s.configured = false
	s.configGen++
	s.clearAcquiredSubmitLocked()
	s.tracker.reset()
	if tex := s.currentTex; tex != nil {
		s.currentTex = nil
		tex.detached = true
		tex.ownerSurface = nil
		if tex.handleID != 0 {
			if cur, ok := d.handles[uint64(tex.handleID)]; ok && cur == tex {
				delete(d.handles, uint64(tex.handleID))
				if tex.refs > 0 {
					tex.refs--
				}
			}
			tex.handleID = 0
		}
		if tex.d3dTex != 0 {
			*backbufCOMs = append(*backbufCOMs, tex.d3dTex)
			tex.d3dTex = 0
		}
	}
	b := s.bundle
	if b == nil {
		return
	}
	s.bundle = nil
	b.retiring = true
	for v := range b.views {
		v.detached = true
		if v.srv != 0 {
			*backbufCOMs = append(*backbufCOMs, v.srv)
			v.srv = 0
		}
		if v.rtv != 0 {
			*backbufCOMs = append(*backbufCOMs, v.rtv)
			v.rtv = 0
		}
		v.swapchain = nil
	}
	clear(b.views)
	if b.refs > 0 {
		b.refs--
	}
	if b.refs == 0 {
		*bundles = append(*bundles, b.takeReleasePayload())
	}
}

// detachForRetireLocked closes admission on s.bundle, detaches ownership from s,
// and accounts the bundle in s.retiringBundles until the last ref releases it.
func (d *Device) detachForRetireLocked(s *surfaceRes) {
	b := s.bundle
	s.configured = false
	s.configGen++
	s.tracker.reset()
	d.detachCurrentTexLocked(s)
	if b == nil {
		return
	}
	b.retiring = true
	s.bundle = nil
	s.retiringBundles++
	if b.refs > 0 {
		b.refs--
	}
}

// drainBundleLocked closes new submissions against b, optionally signals pending
// immediate writes while deviceOpen (even on healthFaulted devices when the
// waiter is healthy), and waits outside d.mu before releasing b's buffers.
func (d *Device) drainBundleLocked(s *surfaceRes, b *swapchainBundle) {
	b.retiring = true
	d.detachCurrentTexLocked(s)
	drainSeq := b.lastSubmitSeq
	if d.closeState.Load() == uint32(deviceOpen) &&
		!d.DeviceLost() && !d.waiter.waiterFaulted.Load() && d.immediatePending {
		if seq, committed, _ := d.signalFenceAsyncLocked(); committed && seq > drainSeq {
			drainSeq = seq
		}
	}
	// Clamp to the actually published sequence so a failed Signal on a faulted
	// device never stalls waitForDrain on an unpublished target.
	drainSeq = min(drainSeq, d.waiter.lastSubmittedSeq.Load())
	if !d.DeviceLost() && !d.waiter.waiterFaulted.Load() && drainSeq > d.CompletedSeq() {
		d.mu.Unlock()
		d.waitForDrain(drainSeq)
		d.mu.Lock()
	}
}

// dropBundleRefLocked decrements the caller's borrow on b. When b reaches zero
// refs, it drains via waitForDrain (even under deviceClosingDraining so Close's
// broadcastWaiters cannot prematurely release in-flight backbuffers), extracts
// b-owned backbuffers/views, releases them outside d.mu, flushes, releases the
// swapchain outside d.mu, and decrements s.retiringBundles. Returns with d.mu held.
func (d *Device) dropBundleRefLocked(s *surfaceRes, b *swapchainBundle) {
	if b == nil {
		return
	}
	if b.refs > 0 {
		b.refs--
	}
	if b.refs != 0 {
		return
	}
	d.drainBundleLocked(s, b)
	d.unbindOMAndSRVLocked()
	d.reapCompletedLocked()
	var backbufCOMs []uintptr
	d.extractDeferredSwapchainCOMsLocked(b, &backbufCOMs)
	payload := b.takeReleasePayload()
	d.releaseBackbufsFlushAndBundlesLocked(backbufCOMs, []bundleReleasePayload{payload})
	if s.retiringBundles > 0 {
		s.retiringBundles--
	}
}

func validateSurfaceConfig(cfg webgpu.SurfaceConfiguration) (dxgiFmt uint32, err error) {
	if cfg.Width == 0 || cfg.Height == 0 || cfg.Width > d3d11MaxTextureDim2D || cfg.Height > d3d11MaxTextureDim2D {
		return 0, fmt.Errorf("d3d11native: invalid surface size %dx%d", cfg.Width, cfg.Height)
	}
	switch cfg.Format {
	case webgpu.TextureFormatBGRA8Unorm:
		dxgiFmt = dxgiFormatB8G8R8A8Unorm
	case webgpu.TextureFormatRGBA8Unorm:
		dxgiFmt = dxgiFormatR8G8B8A8Unorm
	case webgpu.TextureFormatRGBA16Float:
		dxgiFmt = dxgiFormatR16G16B16A16Float
	default:
		return 0, fmt.Errorf("d3d11native: unsupported surface format %d", cfg.Format)
	}
	if cfg.AlphaMode != webgpu.AlphaModeAuto && cfg.AlphaMode != webgpu.AlphaModeOpaque {
		return 0, fmt.Errorf("d3d11native: unsupported surface alpha mode %d", cfg.AlphaMode)
	}
	if cfg.Usage&webgpu.TextureUsageRenderAttachment == 0 || (cfg.Usage&^allowedSurfaceUsage) != 0 {
		return 0, fmt.Errorf("d3d11native: invalid surface usage %#x", cfg.Usage)
	}
	return dxgiFmt, nil
}

func swapchainUsage(usage webgpu.TextureUsage) uint32 {
	if usage&webgpu.TextureUsageTextureBinding != 0 {
		return dxgiUsageRenderTargetOutput | dxgiUsageShaderInput
	}
	return dxgiUsageRenderTargetOutput
}

// CreateSurface registers a Win32 HWND target for lazy swapchain creation on ConfigureSurface.
func (d *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if d == nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("d3d11native: nil device"))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("CreateSurface") {
		err := d.Fault()
		if err == nil {
			err = errors.New("d3d11native: CreateSurface on closed device")
		}
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	if target.Kind != platform.SurfaceWin32 || target.Win32Window == 0 {
		return 0, webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("d3d11native: invalid Win32 surface target (kind=%v hwnd=%#x)", target.Kind, target.Win32Window))
	}
	binder, _ := target.Binder.(*PresentationBinder)
	s := &surfaceRes{hwnd: target.Win32Window, binder: binder}
	return webgpu.Surface(d.insertHandleLocked(s)), nil
}

// SurfaceCapabilities returns supported surface formats and alpha modes, or a nil Formats
// slice when the device cannot operate or the surface has reached terminal lost state.
func (d *Device) SurfaceCapabilities(h webgpu.Surface) webgpu.SurfaceCapabilities {
	if d == nil {
		return webgpu.SurfaceCapabilities{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("SurfaceCapabilities") {
		return webgpu.SurfaceCapabilities{}
	}
	s, ok := d.lookupSurfaceLocked(h)
	if !ok || s.released || s.lost {
		return webgpu.SurfaceCapabilities{}
	}
	caps := webgpu.SurfaceCapabilities{
		Formats:     []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm},
		AlphaModes:  []webgpu.AlphaMode{webgpu.AlphaModeOpaque},
		ColorSpaces: []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB},
	}
	// DXGI uses linear FP16 for both wide gamut and HDR. There is no
	// corresponding 8-bit Display P3 color space.
	if d.supportsScRGBLocked(s) {
		caps.Formats = append(caps.Formats, webgpu.TextureFormatRGBA16Float)
		caps.ColorSpaces = append(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	}
	return caps
}

func (d *Device) supportsScRGBLocked(s *surfaceRes) bool {
	return d.supportsRGBA16FloatDisplay && !s.scRGBUnsupported
}

var _ webgpu.SurfaceColorConfigurator = (*Device)(nil)

// ConfigureSurface forwards cfg to ConfigureSurfaceColor, discarding any error.
func (d *Device) ConfigureSurface(h webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	_ = d.ConfigureSurfaceColor(h, cfg)
}

// ConfigureSurfaceColor validates the pair before detaching any live buffers.
// A rejected transition preserves the old configuration unless recovery fails.
func (d *Device) ConfigureSurfaceColor(h webgpu.Surface, cfg webgpu.SurfaceConfiguration) (retErr error) {
	if d == nil {
		return errors.New("d3d11native: nil device")
	}
	d.mu.Lock()
	if !d.canOperateLocked("ConfigureSurface") {
		d.mu.Unlock()
		if err := d.Fault(); err != nil {
			return err
		}
		return errors.New("d3d11native: ConfigureSurface on closed device")
	}
	d.surfaceOpsWG.Add(1)
	defer d.surfaceOpsWG.Done()
	defer d.mu.Unlock()
	defer func() {
		if retErr != nil && d.DeviceLost() {
			retErr = d.Fault()
		}
	}()

	s, ok := d.lookupSurfaceLocked(h)
	if !ok || s.released {
		d.recordFault(fmt.Errorf("d3d11native: ConfigureSurface invalid surface %d", h))
		return d.Fault()
	}
	if s.lost {
		// Let the next acquisition report Lost so gpu.Surface can replace
		// the HWND surface instead of retrying a deferred resize forever.
		return nil
	}
	dxgiFmt, err := validateSurfaceConfig(cfg)
	if err != nil {
		d.recordFault(err)
		return d.Fault()
	}
	if !webgpu.IsValidSurfaceColorPair(cfg.Format, cfg.ColorSpace) ||
		cfg.ColorSpace == webgpu.SurfaceColorSpaceDisplayP3 ||
		(cfg.Format == webgpu.TextureFormatRGBA16Float && !d.supportsScRGBLocked(s)) {
		return webgpu.ErrSurfaceConfigRejected
	}
	if s.dxgiInFlight || s.retiringBundles > 0 {
		s.outdated = true
		s.configGen++
		return webgpu.ErrSurfaceConfigRejected
	}
	b := s.bundle
	if b == nil {
		scRGB := cfg.Format == webgpu.TextureFormatRGBA16Float
		err := d.createSwapchainLocked(s, cfg, dxgiFmt, scRGB)
		if scRGB && err != nil && !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			d.latchScRGBUnsupportedLocked(s, cfg.Format)
		}
		return err
	}
	switching := cfg.Format != b.format || cfg.ColorSpace != b.colorSpace
	if cfg.Usage == b.usage {
		return d.resizeSurfaceLocked(s, cfg, dxgiFmt, switching)
	}

	// Buffer usage is immutable. DXGI permits only one flip chain per HWND,
	// so a combined usage/color change must restore by creating a new chain.
	old := webgpu.SurfaceConfiguration{
		Width: b.width, Height: b.height, Format: b.format, ColorSpace: b.colorSpace, Usage: b.usage,
	}
	oldGen := s.configGen
	b.refs++
	d.detachForRetireLocked(s)
	d.dropBundleRefLocked(s, b)
	if !d.canConfigureLocked(s, nil, oldGen+1) {
		s.outdated = true
		return d.abortedConfigureErrLocked(s, b)
	}
	err = d.createSwapchainLocked(s, cfg, dxgiFmt, switching)
	if err == nil || !switching {
		return err
	}
	if d.DeviceLost() {
		return d.Fault()
	}
	if !d.canConfigureLocked(s, nil, oldGen+1) {
		return d.abortedConfigureErrLocked(s, b)
	}
	if restoreErr := d.createSwapchainLocked(s, old, b.dxgiFormat, true); restoreErr != nil {
		if d.DeviceLost() {
			return d.Fault()
		}
		d.latchScRGBUnsupportedLocked(s, cfg.Format)
		return fmt.Errorf("%w: %w (restore: %w)", webgpu.ErrSurfaceConfigRecoveryFailed, err, restoreErr)
	}
	d.latchScRGBUnsupportedLocked(s, cfg.Format)
	return err
}

func (d *Device) latchScRGBUnsupportedLocked(s *surfaceRes, format webgpu.TextureFormat) {
	if format == webgpu.TextureFormatRGBA16Float && !d.DeviceLost() && d.Fault() == nil {
		s.scRGBUnsupported = true
	}
}

func (d *Device) abortedConfigureErrLocked(s *surfaceRes, b *swapchainBundle) error {
	if d.DeviceLost() || d.Fault() != nil {
		return d.Fault()
	}
	if !d.canOperateLocked("ConfigureSurface") {
		return errors.New("d3d11native: ConfigureSurface on closed device")
	}
	if b != nil && s.bundle == b && !s.released && !s.lost {
		b.retiring = false
	}
	return webgpu.ErrSurfaceConfigRecoveryFailed
}

func (d *Device) canConfigureLocked(s *surfaceRes, b *swapchainBundle, gen uint64) bool {
	return d.canOperateLocked("ConfigureSurface") && !s.released && !s.lost &&
		s.bundle == b && s.configGen == gen && s.retiringBundles == 0
}

func (d *Device) resizeSurfaceLocked(s *surfaceRes, cfg webgpu.SurfaceConfiguration, dxgiFmt uint32, switching bool) error {
	b := s.bundle
	myGen := s.configGen
	s.dxgiInFlight = true
	s.tracker.reset()
	b.refs++
	d.drainBundleLocked(s, b)
	defer func() {
		s.dxgiInFlight = false
		d.dropBundleRefLocked(s, b)
	}()
	if !d.canConfigureLocked(s, b, myGen) {
		return d.abortedConfigureErrLocked(s, b)
	}
	// Strictly: unbind RTV/SRV -> release all b-owned backbuffers/views outside
	// d.mu -> relock flush & recheck invariants -> unlock ResizeBuffers.
	d.unbindOMAndSRVLocked()
	d.reapCompletedLocked()
	var backbufCOMs []uintptr
	d.extractDeferredSwapchainCOMsLocked(b, &backbufCOMs)
	d.mu.Unlock()
	d.releaseCOMSlice(backbufCOMs)
	d.mu.Lock()
	if d.d3dCtx != 0 {
		ctxFlush(d.d3dCtx)
	}
	if !d.canConfigureLocked(s, b, myGen) {
		return d.abortedConfigureErrLocked(s, b)
	}
	sc1, sc3 := b.swapChain1, b.swapChain3
	d.mu.Unlock()

	hr := d.callResizeBuffers(sc1, dxgiSwapChainBufferCount, cfg.Width, cfg.Height, dxgiFmt, dxgiSwapChainFlagWaitableObject)
	failOp, failHR := "", uint32(0)
	var err error
	if int32(hr) < 0 {
		failOp, failHR = "IDXGISwapChain.ResizeBuffers", hr
		err = hrErr(failOp, failHR)
	} else if switching {
		sc3, failOp, failHR, err = d.setSwapchainColorUnlocked(sc1, sc3, cfg.ColorSpace)
	}
	if switching && err != nil && !isDeviceLostHRESULT(failHR) && !d.DeviceLost() {
		sc3, failOp, failHR, err = d.restoreSwapchainUnlocked(b, sc3, err)
	}

	d.mu.Lock()
	b.swapChain3 = sc3
	if isDeviceLostHRESULT(failHR) {
		d.recordHRFault(failOp, failHR)
		if s.bundle == b {
			d.detachForRetireLocked(s)
		}
		return d.Fault()
	}
	if d.DeviceLost() {
		if s.bundle == b {
			d.detachForRetireLocked(s)
		}
		return d.Fault()
	}
	if s.bundle != b {
		// UnconfigureSurface or ReleaseSurface ran from a synchronous callback.
		return webgpu.ErrSurfaceConfigRecoveryFailed
	}
	if err != nil {
		switch {
		case switching:
			d.latchScRGBUnsupportedLocked(s, cfg.Format)
			if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
				b.retiring = false
				return err
			}
		default:
			s.lost = true
		}
		d.detachForRetireLocked(s)
		return err
	}
	b.width = cfg.Width
	b.height = cfg.Height
	b.format = cfg.Format
	b.colorSpace = cfg.ColorSpace
	b.dxgiFormat = dxgiFmt
	b.retiring = false
	if d.canConfigureLocked(s, b, myGen) {
		s.configGen++
		s.tracker.reset()
		s.clearAcquiredSubmitLocked()
		s.configured = true
		s.outdated = false
	}
	return nil
}

// The resize borrow keeps the old bundle alive and its configuration immutable
// through both calls. Restore the buffer format before restoring the color space.
func (d *Device) restoreSwapchainUnlocked(b *swapchainBundle, sc3 uintptr, cause error) (uintptr, string, uint32, error) {
	hr := d.callResizeBuffers(b.swapChain1, dxgiSwapChainBufferCount, b.width, b.height, b.dxgiFormat, dxgiSwapChainFlagWaitableObject)
	var err error
	var failOp string
	var failHR uint32
	if int32(hr) < 0 {
		failOp, failHR = "IDXGISwapChain.ResizeBuffers", hr
		err = hrErr(failOp, failHR)
	} else {
		sc3, failOp, failHR, err = d.setSwapchainColorUnlocked(b.swapChain1, sc3, b.colorSpace)
	}
	if err != nil {
		return sc3, failOp, failHR, fmt.Errorf("%w: %w (restore: %w)", webgpu.ErrSurfaceConfigRecoveryFailed, cause, err)
	}
	return sc3, "", 0, fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRejected, cause)
}

func (d *Device) createSwapchainLocked(s *surfaceRes, cfg webgpu.SurfaceConfiguration, dxgiFmt uint32, recoverable bool) error {
	s.dxgiInFlight = true
	myGen := s.configGen
	factory, dev, hwnd := d.dxgiFactory2, d.d3dDev, s.hwnd
	d.mu.Unlock()

	b := &swapchainBundle{
		refs: 1, width: cfg.Width, height: cfg.Height, format: cfg.Format,
		colorSpace: cfg.ColorSpace, dxgiFormat: dxgiFmt, usage: cfg.Usage,
	}
	op, hr := d.initSwapchainUnlocked(b, factory, dev, hwnd)
	var err error
	if op != "" {
		err = hrErr(op, hr)
	} else {
		b.swapChain3, op, hr, err = d.setSwapchainColorUnlocked(b.swapChain1, 0, cfg.ColorSpace)
	}

	d.mu.Lock()
	if err == nil && d.canConfigureLocked(s, nil, myGen) {
		b.views = make(map[*textureViewRes]struct{}, 4)
		s.bundle = b
		s.configured = true
		s.outdated = false
		s.dxgiInFlight = false
		return nil
	}
	switch {
	case isDeviceLostHRESULT(hr):
		d.recordHRFault(op, hr)
		err = d.Fault()
	case d.DeviceLost():
		err = d.Fault()
	case err == nil:
		err = webgpu.ErrSurfaceConfigRecoveryFailed
	case recoverable:
		err = fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRejected, err)
	case !s.released:
		s.lost = true
	}
	d.mu.Unlock()
	d.releaseBundlePayload(b.takeReleasePayload())
	d.mu.Lock()
	s.dxgiInFlight = false
	if err != nil && d.DeviceLost() {
		err = d.Fault()
	}
	return err
}

func (d *Device) initSwapchainUnlocked(b *swapchainBundle, factory, dev, hwnd uintptr) (string, uint32) {
	// Keep the descriptor and COM out-pointers on the heap across WndProc reentry.
	desc := &dxgiSwapChainDesc1{
		Width:       b.width,
		Height:      b.height,
		Format:      b.dxgiFormat,
		SampleDesc:  dxgiSampleDesc{Count: 1},
		BufferUsage: swapchainUsage(b.usage),
		BufferCount: dxgiSwapChainBufferCount,
		Scaling:     dxgiScalingNone,
		SwapEffect:  dxgiSwapEffectFlipDiscard,
		AlphaMode:   dxgiAlphaModeIgnore,
		Flags:       dxgiSwapChainFlagWaitableObject,
	}
	if hr := d.callCreateSwapChainForHwnd(factory, dev, hwnd, desc, &b.swapChain1); int32(hr) < 0 || b.swapChain1 == 0 {
		return "CreateSwapChainForHwnd", hr
	}
	if hr := d.callMakeWindowAssociation(factory, hwnd, dxgiMWANoAltEnter); int32(hr) < 0 {
		return "MakeWindowAssociation", hr
	}
	if hr := d.callQISwapChain2(b.swapChain1, &b.swapChain2); int32(hr) < 0 || b.swapChain2 == 0 {
		return "QI(IDXGISwapChain2)", hr
	}
	if hr := d.callSetMaxFrameLatency(b.swapChain2, dxgiMaxFrameLatency); int32(hr) < 0 {
		return "SetMaximumFrameLatency", hr
	}
	b.waitableObj = windows.Handle(d.callGetWaitableObject(b.swapChain2))
	if b.waitableObj == 0 {
		return "GetFrameLatencyWaitableObject", 0
	}
	return "", 0
}

// UnconfigureSurface detaches and retires the surface swapchain. When invoked
// reentrantly inside a DXGI call on the same surface, it returns immediately
// without blocking and leaves draining/release to the unwinding outer call.
func (d *Device) UnconfigureSurface(h webgpu.Surface) {
	d.teardownSurface(h, false)
}

// ReleaseSurface removes the surface handle and retires its swapchain.
func (d *Device) ReleaseSurface(h webgpu.Surface) {
	d.teardownSurface(h, true)
}

func (d *Device) teardownSurface(h webgpu.Surface, release bool) {
	if d == nil || h == 0 {
		return
	}
	d.mu.Lock()
	if d.closeState.Load() != uint32(deviceOpen) {
		d.mu.Unlock()
		return
	}
	d.surfaceOpsWG.Add(1)
	defer d.surfaceOpsWG.Done()

	s, ok := d.lookupSurfaceLocked(h)
	if !ok {
		d.mu.Unlock()
		return
	}
	if release {
		s.released = true
		delete(d.handles, uint64(h))
	}
	if s.dxgiInFlight {
		d.detachForRetireLocked(s)
		d.mu.Unlock()
		return
	}
	b := s.bundle
	if b != nil {
		b.refs++
		d.detachForRetireLocked(s)
		d.dropBundleRefLocked(s, b)
		d.mu.Unlock()
		return
	}
	s.configured = false
	s.configGen++
	d.detachCurrentTexLocked(s)
	d.mu.Unlock()
}

func (d *Device) statusWhenInoperableLocked() webgpu.SurfaceStatus {
	if d.DeviceLost() {
		return webgpu.SurfaceStatusLost
	}
	return webgpu.SurfaceStatusError
}

func (d *Device) finishCurrentTextureLocked(s *surfaceRes, b *swapchainBundle, releaseBackbuf uintptr, status webgpu.SurfaceStatus) (webgpu.Texture, webgpu.SurfaceStatus) {
	if releaseBackbuf != 0 {
		d.mu.Unlock()
		d.releaseCOMObj(releaseBackbuf)
		d.mu.Lock()
	}
	s.dxgiInFlight = false
	d.dropBundleRefLocked(s, b)
	return 0, status
}

// CurrentTexture waits on [stopEvent, removedEvent, waitableObj] (unless the
// waitable semaphore token is already held), polls pending presentation feedback
// before acquiring, probes occlusion via DXGI_PRESENT_TEST when needed, and
// returns a single-use handle to backbuffer 0. Any settled RawPresentFeedback
// samples are emitted after releasing d.mu and surfaceOpsWG.
func (d *Device) CurrentTexture(h webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	var settled [presentTrackerCap]RawPresentFeedback
	tex, st, binder, myGen, n := d.currentTextureInner(h, settled[:])
	if n == 0 || binder == nil || binder.onRaw == nil {
		return tex, st
	}
	binder.emit(settled[:n])
	if st != webgpu.SurfaceStatusOptimal {
		return tex, st
	}
	return d.revalidateAcquiredTextureAfterCallback(h, tex, myGen)
}

func (d *Device) revalidateAcquiredTextureAfterCallback(h webgpu.Surface, tex webgpu.Texture, myGen uint64) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.mu.Lock()
	if !d.canOperateLocked("CurrentTexture") {
		st := d.statusWhenInoperableLocked()
		d.mu.Unlock()
		return 0, st
	}
	s, ok := d.lookupSurfaceLocked(h)
	if !ok || s.released {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError
	}
	if s.lost {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusLost
	}
	genStale := !s.configured || s.bundle == nil || s.configGen != myGen || s.outdated || s.bundle.retiring
	texStale := s.currentTex == nil || s.currentTex.handleID != tex || s.currentTex.detached
	if genStale || texStale {
		if s.currentTex != nil && s.currentTex.handleID == tex {
			d.detachCurrentTexLocked(s)
		}
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusOutdated
	}
	d.mu.Unlock()
	return tex, webgpu.SurfaceStatusOptimal
}

func (d *Device) currentTextureInner(h webgpu.Surface, out []RawPresentFeedback) (webgpu.Texture, webgpu.SurfaceStatus, *PresentationBinder, uint64, int) {
	if d == nil {
		return 0, webgpu.SurfaceStatusError, nil, 0, 0
	}
	d.mu.Lock()
	if !d.canOperateLocked("CurrentTexture") {
		st := d.statusWhenInoperableLocked()
		d.mu.Unlock()
		return 0, st, nil, 0, 0
	}
	d.surfaceOpsWG.Add(1)
	defer d.surfaceOpsWG.Done()

	s, ok := d.lookupSurfaceLocked(h)
	if !ok || s.released {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError, nil, 0, 0
	}
	if s.lost {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusLost, nil, 0, 0
	}
	if s.outdated {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusOutdated, nil, 0, 0
	}
	if !s.configured || s.bundle == nil || s.currentTex != nil || s.dxgiInFlight || s.bundle.retiring {
		d.mu.Unlock()
		return 0, webgpu.SurfaceStatusError, nil, 0, 0
	}

	b := s.bundle
	myGen := s.configGen
	binder := s.binder
	settledN := 0
	s.dxgiInFlight = true
	b.refs++

	var completedCOMs []uintptr
	d.extractCompletedSwapchainCOMsLocked(b, &completedCOMs)
	if len(completedCOMs) > 0 {
		d.mu.Unlock()
		d.releaseCOMSlice(completedCOMs)
		d.mu.Lock()
		if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
			tex, ret := d.finishCurrentTextureLocked(s, b, 0, st)
			d.mu.Unlock()
			return tex, ret, binder, myGen, settledN
		}
	}

	if !b.waitableTokenHeld {
		if st := d.waitForSurfaceTokenLocked(s, b, myGen); st != webgpu.SurfaceStatusOptimal {
			tex, ret := d.finishCurrentTextureLocked(s, b, 0, st)
			d.mu.Unlock()
			return tex, ret, binder, myGen, settledN
		}
	}
	if binder != nil && s.tracker.count > 0 {
		d.mu.Unlock()
		statHR, stats, qpcNow := d.pollFrameStatsUnlocked(b)
		d.mu.Lock()
		settledN = d.applyFrameStatsLocked("CurrentTexture", s, b, myGen, statHR, stats, qpcNow, out)
		if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
			tex, ret := d.finishCurrentTextureLocked(s, b, 0, st)
			d.mu.Unlock()
			return tex, ret, binder, myGen, settledN
		}
	}
	if b.occluded {
		if st := d.probeSurfaceOcclusionLocked(s, b, myGen); st != webgpu.SurfaceStatusOptimal {
			tex, ret := d.finishCurrentTextureLocked(s, b, 0, st)
			d.mu.Unlock()
			return tex, ret, binder, myGen, settledN
		}
	}

	sc1 := b.swapChain1
	d.mu.Unlock()
	backbufOut := new(uintptr)
	hr := d.callGetBuffer(sc1, backbufOut)
	backbuf := *backbufOut
	d.mu.Lock()

	if int32(hr) < 0 || backbuf == 0 {
		st := webgpu.SurfaceStatusOutdated
		if isDeviceLostHRESULT(hr) {
			d.recordHRFault("IDXGISwapChain.GetBuffer", hr)
			st = webgpu.SurfaceStatusLost
		} else if s.bundle == b && !s.released {
			s.outdated = true
		}
		tex, ret := d.finishCurrentTextureLocked(s, b, backbuf, st)
		d.mu.Unlock()
		return tex, ret, binder, myGen, settledN
	}
	if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
		tex, ret := d.finishCurrentTextureLocked(s, b, backbuf, st)
		d.mu.Unlock()
		return tex, ret, binder, myGen, settledN
	}

	tex := &textureRes{
		usage:        b.usage,
		format:       b.format,
		dxgiFormat:   b.dxgiFormat,
		width:        b.width,
		height:       b.height,
		d3dTex:       backbuf,
		ownerSurface: s,
		swapchain:    b,
		refs:         1,
	}
	id := webgpu.Texture(d.insertHandleLocked(tex))
	tex.handleID = id
	s.currentTex = tex
	if binder != nil {
		s.acquiredSubmitID = binder.takePendingAndMarkAcquired()
	}
	s.dxgiInFlight = false
	d.dropBundleRefLocked(s, b)
	d.mu.Unlock()
	return id, webgpu.SurfaceStatusOptimal, binder, myGen, settledN
}

func (d *Device) waitForSurfaceTokenLocked(s *surfaceRes, b *swapchainBundle, myGen uint64) webgpu.SurfaceStatus {
	handles := [3]windows.Handle{d.waiter.stopEvent, d.waiter.removedEvent, b.waitableObj}
	d.mu.Unlock()
	res, err := d.waitMultipleEvents(handles[:], windows.INFINITE)
	d.mu.Lock()

	if err != nil || res == waitFailed {
		d.recordFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(surface) failed (res=%#x err=%w)", res, err))
		return webgpu.SurfaceStatusError
	}
	switch res {
	case waitObject0:
		return d.statusWhenInoperableLocked()
	case waitObject0 + 1:
		reason := d.queryRemovedReason()
		d.recordDeviceLost(fmt.Errorf("d3d11native: device removed during surface wait (removedReason=%#x)", reason), reason)
		return webgpu.SurfaceStatusLost
	case waitObject0 + 2:
		if s.bundle == b {
			b.waitableTokenHeld = true
		}
		if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
			return st
		}
		return webgpu.SurfaceStatusOptimal
	default:
		d.recordFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(surface) unexpected result %#x", res))
		return webgpu.SurfaceStatusError
	}
}

func (d *Device) probeSurfaceOcclusionLocked(s *surfaceRes, b *swapchainBundle, myGen uint64) webgpu.SurfaceStatus {
	sc1 := b.swapChain1
	d.mu.Unlock()
	hr := d.callPresent1(sc1, 0, dxgiPresentTest)
	d.mu.Lock()

	if isDeviceLostHRESULT(hr) {
		d.recordHRFault("IDXGISwapChain1.Present1(TEST)", hr)
		return webgpu.SurfaceStatusLost
	}
	if hr == dxgiStatusOccluded {
		if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
			return st
		}
		return webgpu.SurfaceStatusOccluded
	}
	if hr == 0 {
		if s.bundle == b {
			b.occluded = false
		}
		if st, ok := d.checkPostWaitSurfaceStateLocked(s, b, myGen); !ok {
			return st
		}
		return webgpu.SurfaceStatusOptimal
	}
	if s.bundle == b && !s.released {
		s.outdated = true
	}
	return webgpu.SurfaceStatusOutdated
}

func (d *Device) checkPostWaitSurfaceStateLocked(s *surfaceRes, b *swapchainBundle, myGen uint64) (webgpu.SurfaceStatus, bool) {
	if !d.canOperateLocked("CurrentTexture") {
		return d.statusWhenInoperableLocked(), false
	}
	if s.released {
		return webgpu.SurfaceStatusError, false
	}
	if s.lost {
		return webgpu.SurfaceStatusLost, false
	}
	if s.bundle != b || s.configGen != myGen || s.outdated || b.retiring {
		return webgpu.SurfaceStatusOutdated, false
	}
	return webgpu.SurfaceStatusOptimal, true
}

// Present detaches the acquired backbuffer and calls IDXGISwapChain1.Present1.
// DXGI_STATUS_OCCLUDED returns SurfaceStatusOccluded while preserving the
// waitable semaphore token; non-device-lost errors on a healthy device mark
// the surface outdated without poisoning the shared Device. When a
// PresentationBinder is attached, Present settles prior pending frames before
// enqueueing the newly presented submission ID and emits settled samples after
// releasing d.mu and surfaceOpsWG.
func (d *Device) Present(h webgpu.Surface) webgpu.SurfaceStatus {
	var settled [presentTrackerCap + 1]RawPresentFeedback
	st, binder, n := d.presentInner(h, settled[:])
	binder.emit(settled[:n])
	return st
}

func (d *Device) presentInner(h webgpu.Surface, out []RawPresentFeedback) (webgpu.SurfaceStatus, *PresentationBinder, int) {
	if d == nil {
		return webgpu.SurfaceStatusError, nil, 0
	}
	d.mu.Lock()
	if !d.canOperateLocked("Present") {
		st := d.statusWhenInoperableLocked()
		d.mu.Unlock()
		return st, nil, 0
	}
	d.surfaceOpsWG.Add(1)
	defer d.surfaceOpsWG.Done()

	s, ok := d.lookupSurfaceLocked(h)
	if !ok || s.released {
		d.mu.Unlock()
		return webgpu.SurfaceStatusError, nil, 0
	}
	if s.lost {
		d.mu.Unlock()
		return webgpu.SurfaceStatusLost, nil, 0
	}
	if !s.configured || s.bundle == nil || s.currentTex == nil || s.dxgiInFlight || s.bundle.retiring {
		d.mu.Unlock()
		return webgpu.SurfaceStatusError, nil, 0
	}

	b := s.bundle
	myGen := s.configGen
	binder := s.binder
	submitID := s.takePresentedSubmitIDLocked()
	needFeedback := binder != nil && (submitID != 0 || s.tracker.count > 0)
	d.detachCurrentTexLocked(s)
	var completedCOMs []uintptr
	d.extractCompletedSwapchainCOMsLocked(b, &completedCOMs)
	s.dxgiInFlight = true
	b.refs++
	sc1 := b.swapChain1
	d.mu.Unlock()

	d.releaseCOMSlice(completedCOMs)
	hr := d.callPresent1(sc1, 1, 0)

	d.mu.Lock()
	var st webgpu.SurfaceStatus
	settledN := 0
	switch {
	case isDeviceLostHRESULT(hr):
		d.recordHRFault("IDXGISwapChain1.Present1", hr)
		if s.bundle == b && s.configGen == myGen {
			s.tracker.reset()
		}
		st = webgpu.SurfaceStatusLost
	case hr == 0:
		if s.bundle == b && !s.released {
			b.waitableTokenHeld = false
			b.occluded = false
		}
		st = webgpu.SurfaceStatusOptimal
		if needFeedback {
			st, settledN = d.collectPostPresentFeedbackLocked(s, b, myGen, submitID, out)
		}
	case hr == dxgiStatusOccluded:
		if s.bundle == b && !s.released {
			b.occluded = true
			b.waitableTokenHeld = true
		}
		st = webgpu.SurfaceStatusOccluded
	default:
		if s.bundle == b && !s.released {
			s.outdated = true
			b.waitableTokenHeld = true
		}
		st = webgpu.SurfaceStatusOutdated
	}
	s.dxgiInFlight = false
	d.dropBundleRefLocked(s, b)
	d.mu.Unlock()
	return st, binder, settledN
}

// collectPostPresentFeedbackLocked settles older pending frames before
// enqueueing submitID so an initial DXGI_ERROR_FRAME_STATISTICS_DISJOINT never
// discards the newly presented frame. Caller holds d.mu with s.dxgiInFlight
// true and b.refs borrowed.
func (d *Device) collectPostPresentFeedbackLocked(
	s *surfaceRes, b *swapchainBundle, myGen, submitID uint64,
	out []RawPresentFeedback,
) (webgpu.SurfaceStatus, int) {
	settledN := 0
	if d.surfaceGenerationLiveLocked("Present", s, b, myGen) && s.tracker.count > 0 {
		d.mu.Unlock()
		statHR, stats, qpcNow := d.pollFrameStatsUnlocked(b)
		d.mu.Lock()
		settledN = d.applyFrameStatsLocked("Present", s, b, myGen, statHR, stats, qpcNow, out)
		if isDeviceLostHRESULT(statHR) {
			return webgpu.SurfaceStatusLost, settledN
		}
	}
	if submitID == 0 || !d.surfaceGenerationLiveLocked("Present", s, b, myGen) {
		return webgpu.SurfaceStatusOptimal, settledN
	}
	d.mu.Unlock()
	lpHR, lastCount, lpQPC := d.pollLastPresentCountUnlocked(b)
	d.mu.Lock()
	if isDeviceLostHRESULT(lpHR) {
		d.recordHRFault("IDXGISwapChain.GetLastPresentCount", lpHR)
		if s.bundle == b && s.configGen == myGen {
			s.tracker.reset()
		}
		return webgpu.SurfaceStatusLost, settledN
	}
	if !d.surfaceGenerationLiveLocked("Present", s, b, myGen) {
		return webgpu.SurfaceStatusOptimal, settledN
	}
	if int32(lpHR) < 0 {
		if settledN < len(out) {
			out[settledN] = RawPresentFeedback{
				SubmitID: submitID,
				QPCNow:   lpQPC,
				Disjoint: true,
			}
			settledN++
		}
		return webgpu.SurfaceStatusOptimal, settledN
	}
	if ev, hasEv := s.tracker.enqueue(submitID, lastCount, lpQPC); hasEv && settledN < len(out) {
		out[settledN] = ev
		settledN++
	}
	return webgpu.SurfaceStatusOptimal, settledN
}

// PollPresentFeedback drains any pending DXGI presentation feedback for h
// without acquiring a backbuffer or presenting a new frame. Callers may invoke
// it when rendering goes idle so the trailing frame reports feedback without
// background timers or goroutines.
func (d *Device) PollPresentFeedback(h webgpu.Surface) {
	var settled [presentTrackerCap]RawPresentFeedback
	binder, n := d.pollPresentFeedbackInner(h, settled[:])
	binder.emit(settled[:n])
}

func (d *Device) pollPresentFeedbackInner(h webgpu.Surface, out []RawPresentFeedback) (*PresentationBinder, int) {
	if d == nil || h == 0 {
		return nil, 0
	}
	d.mu.Lock()
	if !d.canOperateLocked("PollPresentFeedback") {
		d.mu.Unlock()
		return nil, 0
	}
	d.surfaceOpsWG.Add(1)
	defer d.surfaceOpsWG.Done()

	s, ok := d.lookupSurfaceLocked(h)
	if !ok || !s.canPollFeedbackLocked() || s.binder == nil || s.tracker.count == 0 {
		d.mu.Unlock()
		return nil, 0
	}
	b := s.bundle
	myGen := s.configGen
	binder := s.binder
	s.dxgiInFlight = true
	b.refs++
	d.mu.Unlock()

	hr, stats, qpcNow := d.pollFrameStatsUnlocked(b)

	d.mu.Lock()
	s.dxgiInFlight = false
	n := d.applyFrameStatsLocked("PollPresentFeedback", s, b, myGen, hr, stats, qpcNow, out)
	d.dropBundleRefLocked(s, b)
	d.mu.Unlock()
	return binder, n
}
