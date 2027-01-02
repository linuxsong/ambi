//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	acquireFenceWaitTimeoutNS uint64 = 5_000_000_000
	acquireNextImageTimeoutNS uint64 = 1_000_000_000
	vkExtentSpecialValue      uint32 = 0xffffffff

	supportedSurfaceUsage = webgpu.TextureUsageRenderAttachment |
		webgpu.TextureUsageCopySource |
		webgpu.TextureUsageTextureBinding
)

type surfaceState uint8

const (
	surfaceUnconfigured surfaceState = iota
	surfaceReady
	surfaceNeedRecreate
	surfaceMinimized
	surfaceLost
)

type acquireDisposition uint8

const (
	acquireLive acquireDisposition = iota + 1
	acquireSubmitted
)

type acquireSlot struct {
	sem        uint64
	fence      uint64
	waitSeq    uint64
	fenceArmed bool
}

type swapchainBundle struct {
	vkSwapchain    uint64
	width, height  uint32
	format         webgpu.TextureFormat
	vkFormat       uint32
	bpp            uint64
	colorSpace     webgpu.SurfaceColorSpace
	vkColorSpace   uint32
	usage          webgpu.TextureUsage
	vkImages       []uint64
	views          map[*imageViewRes]struct{}
	renderFinished []uint64
	acquireSlots   []acquireSlot
}

type acquiredFrame struct {
	tex         *imageRes
	bundle      *swapchainBundle
	imageIndex  uint32
	slotIndex   int
	disposition acquireDisposition
}

type surfaceConfigSnapshot struct {
	width      uint32
	height     uint32
	format     webgpu.TextureFormat
	colorSpace webgpu.SurfaceColorSpace
	usage      webgpu.TextureUsage
	alpha      webgpu.AlphaMode
}

type surfaceRes struct {
	vkSurface     uint64
	kind          platform.SurfaceKind
	configured    bool
	configGen     uint64
	cfgWidth      uint32
	cfgHeight     uint32
	cfgFormat     webgpu.TextureFormat
	cfgColorSpace webgpu.SurfaceColorSpace
	cfgUsage      webgpu.TextureUsage
	cfgAlpha      webgpu.AlphaMode
	state         surfaceState
	activeBundle  *swapchainBundle
	acquired      *acquiredFrame
}

func (s *surfaceRes) configSnapshot() surfaceConfigSnapshot {
	return surfaceConfigSnapshot{
		width:      s.cfgWidth,
		height:     s.cfgHeight,
		format:     s.cfgFormat,
		colorSpace: s.cfgColorSpace,
		usage:      s.cfgUsage,
		alpha:      s.cfgAlpha,
	}
}

func (s *surfaceRes) applyConfigSnapshot(cfg surfaceConfigSnapshot) {
	s.configured = true
	s.cfgWidth = cfg.width
	s.cfgHeight = cfg.height
	s.cfgFormat = cfg.format
	s.cfgColorSpace = cfg.colorSpace
	s.cfgUsage = cfg.usage
	s.cfgAlpha = cfg.alpha
	s.configGen++
}

func (s *surfaceRes) detachAcquiredLocked() {
	if s.acquired == nil {
		return
	}
	if s.acquired.tex != nil {
		s.acquired.tex.detachSwapchain()
	}
	s.acquired = nil
}

func (s *surfaceRes) clearActiveBundleLocked() {
	s.activeBundle = nil
	if s.state == surfaceReady {
		s.state = surfaceNeedRecreate
	}
}

func (s *surfaceRes) orphanGoStateLocked() {
	s.detachAcquiredLocked()
	if s.activeBundle != nil {
		for tv := range s.activeBundle.views {
			tv.vkView = 0
			tv.swapchainBundle = nil
		}
		clear(s.activeBundle.views)
		s.clearActiveBundleLocked()
	}
}

func validateSurfaceTarget(target platform.SurfaceTarget) error {
	switch target.Kind {
	case platform.SurfaceXlib:
		if target.XDisplay == 0 || target.XWindow == 0 {
			return errors.New("vulkannative: Xlib surface target requires non-zero XDisplay and XWindow")
		}
		return nil
	case platform.SurfaceWayland:
		if target.WaylandDisplay == 0 || target.WaylandSurface == 0 {
			return errors.New("vulkannative: Wayland surface target requires non-zero WaylandDisplay and WaylandSurface")
		}
		return nil
	default:
		return fmt.Errorf("vulkannative: unsupported surface kind %d (want Xlib or Wayland)", target.Kind)
	}
}

func createXlibSurfaceWithScratch(instAPI vkInstanceAPI, instance uintptr, target platform.SurfaceTarget, s *vkABIScratch) (uint64, error) {
	s.reset()
	defer s.reset()
	info, infoAddr, err := allocStruct[vkXlibSurfaceCreateInfoKHR](s)
	if err != nil {
		return 0, err
	}
	*info = vkXlibSurfaceCreateInfoKHR{
		sType:  vkStructureTypeXlibSurfaceCreateInfoKHR,
		dpy:    target.XDisplay,
		window: target.XWindow,
	}
	out, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	if res := instAPI.createXlibSurfaceKHR(instance, infoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateXlibSurfaceKHR: VkResult %d", res)
	}
	if *out == 0 {
		return 0, errors.New("vulkannative: vkCreateXlibSurfaceKHR returned null surface")
	}
	return *out, nil
}

func createWaylandSurfaceWithScratch(instAPI vkInstanceAPI, instance uintptr, target platform.SurfaceTarget, s *vkABIScratch) (uint64, error) {
	s.reset()
	defer s.reset()
	info, infoAddr, err := allocStruct[vkWaylandSurfaceCreateInfoKHR](s)
	if err != nil {
		return 0, err
	}
	*info = vkWaylandSurfaceCreateInfoKHR{
		sType:   vkStructureTypeWaylandSurfaceCreateInfoKHR,
		display: target.WaylandDisplay,
		surface: target.WaylandSurface,
	}
	out, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	if res := instAPI.createWaylandSurfaceKHR(instance, infoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateWaylandSurfaceKHR: VkResult %d", res)
	}
	if *out == 0 {
		return 0, errors.New("vulkannative: vkCreateWaylandSurfaceKHR returned null surface")
	}
	return *out, nil
}

func createSurfaceWithScratch(instAPI vkInstanceAPI, instance uintptr, target platform.SurfaceTarget, s *vkABIScratch) (uint64, error) {
	if err := validateSurfaceTarget(target); err != nil {
		return 0, err
	}
	switch target.Kind {
	case platform.SurfaceXlib:
		return createXlibSurfaceWithScratch(instAPI, instance, target, s)
	case platform.SurfaceWayland:
		return createWaylandSurfaceWithScratch(instAPI, instance, target, s)
	default:
		return 0, fmt.Errorf("vulkannative: unsupported surface kind %d (want Xlib or Wayland)", target.Kind)
	}
}

func swapchainSteadyLayout(u webgpu.TextureUsage) uint32 {
	if u == webgpu.TextureUsageRenderAttachment {
		return vkImageLayoutPresentSrcKHR
	}
	return steadyLayoutForUsage(u)
}

func swapchainWaitDstStage(u webgpu.TextureUsage) uint32 {
	stage := vkPipelineStageColorAttachOut
	if u&webgpu.TextureUsageCopySource != 0 {
		stage |= vkPipelineStageTransferBit
	}
	if u&webgpu.TextureUsageTextureBinding != 0 {
		stage |= vkPipelineStageFragmentShaderBit
	}
	return stage
}

// CreateSurface creates a VkSurfaceKHR for an Xlib or Wayland window after
// verifying queue family presentation support.
func (d *Device) CreateSurface(target platform.SurfaceTarget) (webgpu.Surface, error) {
	if d == nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: nil device"))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() {
		return 0, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	if err := validateSurfaceTarget(target); err != nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	if !d.wsiCaps.hasSwapchain || d.instFn == nil || d.instance == 0 {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: VK_KHR_swapchain or instance WSI is unavailable"))
	}
	switch target.Kind {
	case platform.SurfaceXlib:
		if !d.wsiCaps.hasXlibWSI {
			return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: VK_KHR_xlib_surface is unavailable"))
		}
	case platform.SurfaceWayland:
		if !d.wsiCaps.hasWaylandWSI {
			return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: VK_KHR_wayland_surface is unavailable"))
		}
	default:
		return 0, webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("vulkannative: unsupported surface kind %d", target.Kind))
	}
	if target.Kind == platform.SurfaceWayland && !d.queryWaylandPresentationSupportLocked(d.limits.graphicsQueueFamily, target.WaylandDisplay) {
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: graphics queue family does not support Wayland presentation"))
	}
	vkSurf, err := createSurfaceWithScratch(d.instFn, d.instance, target, d.scratch)
	if err != nil {
		return 0, webgpu.WrapStage(webgpu.StageSurface, err)
	}
	supported, suppErr := d.querySurfaceSupportLocked(vkSurf, d.limits.graphicsQueueFamily)
	if suppErr != nil || !supported {
		d.instFn.destroySurfaceKHR(d.instance, vkSurf)
		if suppErr != nil {
			return 0, webgpu.WrapStage(webgpu.StageSurface, suppErr)
		}
		return 0, webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: graphics queue family does not support presentation to surface"))
	}
	id := d.registerLocked(&surfaceRes{vkSurface: vkSurf, kind: target.Kind, state: surfaceUnconfigured})
	return webgpu.Surface(id), nil
}

func (d *Device) queryWaylandPresentationSupportLocked(queueFamily uint32, display uintptr) bool {
	return d.instFn.getPhysicalDeviceWaylandPresentationSupportKHR(d.physDevice, queueFamily, display) == vkTrue
}

func (d *Device) unusableSurfaceErr() error {
	if err := d.Fault(); err != nil {
		return err
	}
	return errors.New("vulkannative: device closed")
}

func (d *Device) querySurfaceSupportLocked(vkSurf uint64, queueFamily uint32) (bool, error) {
	defer d.scratch.reset()
	out, outAddr, err := allocStruct[uint32](d.scratch)
	if err != nil {
		return false, err
	}
	if res := d.instFn.getPhysicalDeviceSurfaceSupportKHR(d.physDevice, queueFamily, vkSurf, outAddr); res != vkSuccess {
		return false, fmt.Errorf("vulkannative: vkGetPhysicalDeviceSurfaceSupportKHR: VkResult %d", res)
	}
	return *out == vkTrue, nil
}

type surfaceCapsQuery struct {
	caps         vkSurfaceCapabilitiesKHR
	formats      []vkSurfaceFormatKHR
	presentModes []uint32
}

func enumerateSurfaceWithRetry[T any](s *vkABIScratch, opName string, query func(countAddr, itemsAddr uintptr) int32) ([]T, int32, error) {
	countPtr, countAddr, err := allocStruct[uint32](s)
	if err != nil {
		return nil, vkErrorOutOfHostMemory, err
	}
	for range maxIncompleteRetries {
		*countPtr = 0
		if res := query(countAddr, 0); res != vkSuccess {
			return nil, res, fmt.Errorf("vulkannative: %s(count): VkResult %d", opName, res)
		}
		count := int(*countPtr)
		if count == 0 {
			return nil, vkSuccess, nil
		}
		items, itemsAddr, err := allocSlice[T](s, count)
		if err != nil {
			return nil, vkErrorOutOfHostMemory, err
		}
		res := query(countAddr, itemsAddr)
		if res == vkSuccess {
			n := min(int(*countPtr), len(items))
			return slices.Clone(items[:n]), vkSuccess, nil
		}
		if res != vkIncomplete {
			return nil, res, fmt.Errorf("vulkannative: %s: VkResult %d", opName, res)
		}
	}
	return nil, vkErrorUnknown, fmt.Errorf("vulkannative: %s exceeded %d VK_INCOMPLETE retries", opName, maxIncompleteRetries)
}

func (d *Device) querySurfaceCapsLocked(s *surfaceRes) (surfaceCapsQuery, int32, error) {
	defer d.scratch.reset()
	capsPtr, capsAddr, err := allocStruct[vkSurfaceCapabilitiesKHR](d.scratch)
	if err != nil {
		return surfaceCapsQuery{}, vkErrorOutOfHostMemory, err
	}
	if res := d.instFn.getPhysicalDeviceSurfaceCapabilitiesKHR(d.physDevice, s.vkSurface, capsAddr); res != vkSuccess {
		return surfaceCapsQuery{}, res, fmt.Errorf("vulkannative: vkGetPhysicalDeviceSurfaceCapabilitiesKHR: VkResult %d", res)
	}
	caps := *capsPtr
	formats, res, err := enumerateSurfaceWithRetry[vkSurfaceFormatKHR](d.scratch, "vkGetPhysicalDeviceSurfaceFormatsKHR", func(countAddr, itemsAddr uintptr) int32 {
		return d.instFn.getPhysicalDeviceSurfaceFormatsKHR(d.physDevice, s.vkSurface, countAddr, itemsAddr)
	})
	if err != nil {
		return surfaceCapsQuery{}, res, err
	}
	modes, res, err := enumerateSurfaceWithRetry[uint32](d.scratch, "vkGetPhysicalDeviceSurfacePresentModesKHR", func(countAddr, itemsAddr uintptr) int32 {
		return d.instFn.getPhysicalDeviceSurfacePresentModesKHR(d.physDevice, s.vkSurface, countAddr, itemsAddr)
	})
	if err != nil {
		return surfaceCapsQuery{}, res, err
	}
	return surfaceCapsQuery{caps: caps, formats: formats, presentModes: modes}, vkSuccess, nil
}

func (d *Device) handleSurfaceQueryResultLocked(s *surfaceRes, op string, res int32) {
	if res == vkErrorSurfaceLostKHR {
		s.state = surfaceLost
		return
	}
	d.recordVKResult(op, res)
}

func (d *Device) allowDisplayP3(s *surfaceRes) bool {
	return s != nil && s.kind == platform.SurfaceWayland && d.wsiCaps.hasSwapchainColorspace
}

func (d *Device) allowExtendedLinearSRGBLocked(s *surfaceRes) bool {
	return d.allowDisplayP3(s) &&
		d.supportsRGBA16Float &&
		d.renderPasses[renderPassKey{
			format:      vkFormatR16G16B16A16Sfloat,
			finalLayout: vkImageLayoutPresentSrcKHR,
		}] != 0
}

func toVKSurfaceFormat(format webgpu.TextureFormat) (vkFmt uint32, bpp uint64, ok bool) {
	switch format {
	case webgpu.TextureFormatBGRA8Unorm:
		return vkFormatB8G8R8A8Unorm, 4, true
	case webgpu.TextureFormatRGBA8Unorm:
		return vkFormatR8G8B8A8Unorm, 4, true
	case webgpu.TextureFormatRGBA16Float:
		return vkFormatR16G16B16A16Sfloat, 8, true
	default:
		return 0, 0, false
	}
}

func toVKSurfaceColorSpace(cs webgpu.SurfaceColorSpace, allowP3, allowHDR bool) (uint32, bool) {
	switch cs {
	case webgpu.SurfaceColorSpaceSRGB:
		return vkColorSpaceSRGBNonlinearKHR, true
	case webgpu.SurfaceColorSpaceDisplayP3:
		if !allowP3 {
			return 0, false
		}
		return vkColorSpaceDisplayP3NonlinearEXT, true
	case webgpu.SurfaceColorSpaceExtendedLinearSRGB:
		if !allowHDR {
			return 0, false
		}
		return vkColorSpaceExtendedSRGBLinearEXT, true
	default:
		return 0, false
	}
}

func surfaceFormatSupportsPair(raw []vkSurfaceFormatKHR, format webgpu.TextureFormat, vkCS uint32) bool {
	wantFmt, _, ok := toVKSurfaceFormat(format)
	if !ok {
		return false
	}
	for _, sf := range raw {
		if sf.colorSpace != vkCS {
			continue
		}
		if sf.format == wantFmt {
			return true
		}
		if sf.format == vkFormatUndefined && vkCS == vkColorSpaceSRGBNonlinearKHR && format == webgpu.TextureFormatBGRA8Unorm {
			return true
		}
	}
	return false
}

func filterSurfaceFormatsAndColorSpaces(raw []vkSurfaceFormatKHR, allowP3, allowHDR bool) ([]webgpu.TextureFormat, []webgpu.SurfaceColorSpace) {
	var srgbFormats, p3Formats []webgpu.TextureFormat
	hasHDR16F := false
	appendUnique := func(dst []webgpu.TextureFormat, f webgpu.TextureFormat) []webgpu.TextureFormat {
		if !slices.Contains(dst, f) {
			dst = append(dst, f)
		}
		return dst
	}
	for _, sf := range raw {
		switch sf.colorSpace {
		case vkColorSpaceSRGBNonlinearKHR:
			switch sf.format {
			case vkFormatUndefined, vkFormatB8G8R8A8Unorm:
				srgbFormats = appendUnique(srgbFormats, webgpu.TextureFormatBGRA8Unorm)
			case vkFormatR8G8B8A8Unorm:
				srgbFormats = appendUnique(srgbFormats, webgpu.TextureFormatRGBA8Unorm)
			}
		case vkColorSpaceDisplayP3NonlinearEXT:
			if !allowP3 {
				continue
			}
			switch sf.format {
			case vkFormatB8G8R8A8Unorm:
				p3Formats = appendUnique(p3Formats, webgpu.TextureFormatBGRA8Unorm)
			case vkFormatR8G8B8A8Unorm:
				p3Formats = appendUnique(p3Formats, webgpu.TextureFormatRGBA8Unorm)
			}
		case vkColorSpaceExtendedSRGBLinearEXT:
			if allowHDR && sf.format == vkFormatR16G16B16A16Sfloat {
				hasHDR16F = true
			}
		}
	}
	if len(srgbFormats) == 0 {
		return nil, nil
	}
	var formats []webgpu.TextureFormat
	for _, f := range srgbFormats {
		if slices.Contains(p3Formats, f) {
			formats = append(formats, f)
		}
	}
	colorSpaces := []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}
	if len(formats) > 0 {
		colorSpaces = append(colorSpaces, webgpu.SurfaceColorSpaceDisplayP3)
	} else {
		formats = srgbFormats
	}
	if hasHDR16F {
		formats = append(formats, webgpu.TextureFormatRGBA16Float)
		colorSpaces = append(colorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	}
	return formats, colorSpaces
}

func surfaceAlphaModes(mask uint32) []webgpu.AlphaMode {
	hasOpaque := mask&vkCompositeAlphaOpaqueBitKHR != 0
	hasInherit := mask&vkCompositeAlphaInheritBitKHR != 0
	if !hasOpaque && !hasInherit {
		return nil
	}
	var modes []webgpu.AlphaMode
	if hasOpaque || hasInherit {
		modes = append(modes, webgpu.AlphaModeAuto)
	}
	if hasOpaque {
		modes = append(modes, webgpu.AlphaModeOpaque)
	}
	return modes
}

func selectCompositeAlpha(mode webgpu.AlphaMode, mask uint32) (uint32, bool) {
	hasOpaque := mask&vkCompositeAlphaOpaqueBitKHR != 0
	hasInherit := mask&vkCompositeAlphaInheritBitKHR != 0
	switch mode {
	case webgpu.AlphaModeOpaque:
		if hasOpaque {
			return vkCompositeAlphaOpaqueBitKHR, true
		}
		return 0, false
	case webgpu.AlphaModeAuto:
		if hasOpaque {
			return vkCompositeAlphaOpaqueBitKHR, true
		}
		if hasInherit {
			return vkCompositeAlphaInheritBitKHR, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func resolveSurfaceExtent(caps vkSurfaceCapabilitiesKHR, reqW, reqH uint32) (w, h uint32, state surfaceState) {
	if caps.maxImageExtent.width == 0 || caps.maxImageExtent.height == 0 {
		return 0, 0, surfaceMinimized
	}
	if caps.currentExtent.width != vkExtentSpecialValue && caps.currentExtent.height != vkExtentSpecialValue {
		if caps.currentExtent.width == 0 || caps.currentExtent.height == 0 {
			return 0, 0, surfaceMinimized
		}
		w, h = caps.currentExtent.width, caps.currentExtent.height
	} else {
		w = min(max(reqW, caps.minImageExtent.width), caps.maxImageExtent.width)
		h = min(max(reqH, caps.minImageExtent.height), caps.maxImageExtent.height)
	}
	if w < reqW || h < reqH {
		return w, h, surfaceNeedRecreate
	}
	return w, h, surfaceReady
}

// SurfaceCapabilities queries supported presentation formats, color spaces,
// FIFO presentation support, color-attachment usage, and composite alpha modes.
func (d *Device) SurfaceCapabilities(surface webgpu.Surface) webgpu.SurfaceCapabilities {
	if d == nil {
		return webgpu.SurfaceCapabilities{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() || !d.wsiCaps.hasSwapchain {
		return webgpu.SurfaceCapabilities{}
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "SurfaceCapabilities")
	if !ok || s.state == surfaceLost {
		return webgpu.SurfaceCapabilities{}
	}
	q, res, err := d.querySurfaceCapsLocked(s)
	if err != nil {
		d.handleSurfaceQueryResultLocked(s, "querySurfaceCaps", res)
		return webgpu.SurfaceCapabilities{}
	}
	if q.caps.supportedUsageFlags&vkImageUsageColorAttachmentBit == 0 {
		return webgpu.SurfaceCapabilities{}
	}
	if !slices.Contains(q.presentModes, vkPresentModeFIFOKHR) {
		return webgpu.SurfaceCapabilities{}
	}
	formats, colorSpaces := filterSurfaceFormatsAndColorSpaces(q.formats, d.allowDisplayP3(s), d.allowExtendedLinearSRGBLocked(s))
	alphaModes := surfaceAlphaModes(q.caps.supportedCompositeAlpha)
	if len(formats) == 0 || len(colorSpaces) == 0 || len(alphaModes) == 0 {
		return webgpu.SurfaceCapabilities{}
	}
	return webgpu.SurfaceCapabilities{
		Formats:     formats,
		AlphaModes:  alphaModes,
		ColorSpaces: colorSpaces,
	}
}

func (d *Device) validateSurfaceHardConfigLocked(cfg webgpu.SurfaceConfiguration) bool {
	if !d.wsiCaps.hasSwapchain {
		d.failValidation("ConfigureSurface called without VK_KHR_swapchain")
		return false
	}
	if cfg.Width == 0 || cfg.Height == 0 {
		d.failValidation("ConfigureSurface zero extent %dx%d", cfg.Width, cfg.Height)
		return false
	}
	if cfg.Usage == 0 || cfg.Usage&^supportedSurfaceUsage != 0 || cfg.Usage&webgpu.TextureUsageRenderAttachment == 0 {
		d.failValidation("ConfigureSurface invalid usage %#x", uint64(cfg.Usage))
		return false
	}
	if cfg.AlphaMode != webgpu.AlphaModeOpaque && cfg.AlphaMode != webgpu.AlphaModeAuto {
		d.failValidation("ConfigureSurface unsupported alpha mode %d", cfg.AlphaMode)
		return false
	}
	return true
}

func (d *Device) resolveSurfaceColorPairLocked(s *surfaceRes, cfg webgpu.SurfaceConfiguration) (vkFmt, vkCS uint32, bpp uint64, err error) {
	if !webgpu.IsValidSurfaceColorPair(cfg.Format, cfg.ColorSpace) {
		return 0, 0, 0, fmt.Errorf("%w: vulkannative: invalid surface format/color space pair %v/%v",
			webgpu.ErrSurfaceConfigRejected, cfg.Format, cfg.ColorSpace)
	}
	vkFmt, bpp, fmtOK := toVKSurfaceFormat(cfg.Format)
	vkCS, csOK := toVKSurfaceColorSpace(cfg.ColorSpace, d.allowDisplayP3(s), d.allowExtendedLinearSRGBLocked(s))
	if !fmtOK || !csOK {
		return 0, 0, 0, fmt.Errorf("%w: vulkannative: unsupported surface format/color space %v/%v",
			webgpu.ErrSurfaceConfigRejected, cfg.Format, cfg.ColorSpace)
	}
	return vkFmt, vkCS, bpp, nil
}

func validateSurfaceNonColorCaps(
	q surfaceCapsQuery,
	usage webgpu.TextureUsage,
	alpha webgpu.AlphaMode,
) (compAlpha uint32, reason string, ok bool) {
	if !slices.Contains(q.presentModes, vkPresentModeFIFOKHR) {
		return 0, "surface lacks VK_PRESENT_MODE_FIFO_KHR", false
	}
	vkUsage := toVKImageUsage(usage)
	if (vkUsage & q.caps.supportedUsageFlags) != vkUsage {
		return 0, fmt.Sprintf("usage %#x exceeds supportedUsageFlags %#x", vkUsage, q.caps.supportedUsageFlags), false
	}
	compAlpha, alphaOK := selectCompositeAlpha(alpha, q.caps.supportedCompositeAlpha)
	if !alphaOK {
		return 0, fmt.Sprintf("alpha mode %d unsupported (mask %#x)", alpha, q.caps.supportedCompositeAlpha), false
	}
	return compAlpha, "", true
}

func validateSurfaceCapsCompatibility(
	q surfaceCapsQuery,
	format webgpu.TextureFormat,
	vkCS uint32,
	usage webgpu.TextureUsage,
	alpha webgpu.AlphaMode,
) (compAlpha uint32, reason string, ok bool) {
	if !surfaceFormatSupportsPair(q.formats, format, vkCS) {
		return 0, fmt.Sprintf("format %d color space %d unsupported by surface", format, vkCS), false
	}
	return validateSurfaceNonColorCaps(q, usage, alpha)
}

func (s *surfaceRes) sameConfigShape(cfg webgpu.SurfaceConfiguration) bool {
	return s.configured &&
		cfg.Format == s.cfgFormat &&
		cfg.ColorSpace == s.cfgColorSpace &&
		cfg.Usage == s.cfgUsage &&
		cfg.AlphaMode == s.cfgAlpha
}

func (d *Device) retireAndMarkSurfaceLostLocked(s *surfaceRes) error {
	// Retires any active swapchain bundle before marking only this surface lost
	// without faulting the shared device (used on capability loss or VK_ERROR_SURFACE_LOST_KHR).
	d.retireActiveBundleLocked(s)
	if d.unusableLocked() {
		return webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	s.state = surfaceLost
	return nil
}

// ConfigureSurface delegates to ConfigureSurfaceColor, discarding recoverable
// color-space rejection errors for callers using the base SurfaceDevice API.
func (d *Device) ConfigureSurface(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) {
	_ = d.ConfigureSurfaceColor(surface, cfg)
}

// ConfigureSurfaceColor validates cfg and rebuilds the swapchain by retiring
// any existing bundle before creating a fresh swapchain with oldSwapchain = 0.
// Recoverable color/format rejections preserve the prior valid configuration
// and never poison the shared Device.
func (d *Device) ConfigureSurfaceColor(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
	if d == nil {
		return webgpu.WrapStage(webgpu.StageSurface, errors.New("vulkannative: nil device"))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s, err := d.configureSurfaceColorLocked(surface, cfg)
	if d.DeviceLost() {
		if s != nil {
			d.retireActiveBundleLocked(s)
			if s.state != surfaceLost {
				s.state = surfaceNeedRecreate
			}
		}
		return webgpu.ForceStage(webgpu.StageDeviceLost, d.unusableSurfaceErr())
	}
	return err
}

func (d *Device) configureSurfaceColorLocked(surface webgpu.Surface, cfg webgpu.SurfaceConfiguration) (*surfaceRes, error) {
	if d.unusableLocked() {
		return nil, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "ConfigureSurface")
	if !ok {
		return nil, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	if s.state == surfaceLost {
		return s, nil
	}
	if !d.validateSurfaceHardConfigLocked(cfg) {
		return s, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	vkFmt, vkCS, bpp, rejErr := d.resolveSurfaceColorPairLocked(s, cfg)
	if rejErr != nil {
		return s, rejErr
	}
	hadPrev := s.configured
	prevCfg := s.configSnapshot()
	switching := hadPrev && (cfg.Format != s.cfgFormat || cfg.ColorSpace != s.cfgColorSpace)

	q, res, err := d.querySurfaceCapsLocked(s)
	if err != nil {
		if res == vkErrorSurfaceLostKHR {
			if retireErr := d.retireAndMarkSurfaceLostLocked(s); retireErr != nil {
				return s, retireErr
			}
			if switching {
				return s, fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRecoveryFailed, err)
			}
			return s, nil
		}
		d.recordVKResult("ConfigureSurface(caps)", res)
		return s, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	sameShape := s.sameConfigShape(cfg)
	if !surfaceFormatSupportsPair(q.formats, cfg.Format, vkCS) {
		if sameShape {
			return s, d.retireAndMarkSurfaceLostLocked(s)
		}
		return s, fmt.Errorf("%w: vulkannative: surface does not support format %v with color space %v",
			webgpu.ErrSurfaceConfigRejected, cfg.Format, cfg.ColorSpace)
	}
	compAlpha, reason, compatOK := validateSurfaceNonColorCaps(q, cfg.Usage, cfg.AlphaMode)
	if !compatOK {
		if sameShape {
			return s, d.retireAndMarkSurfaceLostLocked(s)
		}
		d.failValidation("ConfigureSurface %s", reason)
		return s, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}

	d.retireActiveBundleLocked(s)
	if d.unusableLocked() {
		return s, webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
	s.applyConfigSnapshot(surfaceConfigSnapshot{
		width:      cfg.Width,
		height:     cfg.Height,
		format:     cfg.Format,
		colorSpace: cfg.ColorSpace,
		usage:      cfg.Usage,
		alpha:      cfg.AlphaMode,
	})

	actualW, actualH, extentState := resolveSurfaceExtent(q.caps, cfg.Width, cfg.Height)
	if extentState != surfaceReady {
		s.state = extentState
		return s, nil
	}
	return s, d.installConfiguredBundleLocked(s, q.caps, actualW, actualH, vkFmt, vkCS, bpp, cfg, compAlpha, hadPrev, switching, prevCfg)
}

func (d *Device) installConfiguredBundleLocked(
	s *surfaceRes,
	caps vkSurfaceCapabilitiesKHR,
	width, height, vkFmt, vkCS uint32,
	bpp uint64,
	cfg webgpu.SurfaceConfiguration,
	compAlpha uint32,
	hadPrev, switching bool,
	prevCfg surfaceConfigSnapshot,
) error {
	bundle, res, err := d.createSwapchainBundleLocked(s, caps, width, height, vkFmt, vkCS, bpp, cfg.Format, cfg.ColorSpace, cfg.Usage, compAlpha)
	if err == nil {
		s.activeBundle = bundle
		s.state = surfaceReady
		return nil
	}
	if res == vkErrorDeviceLost || d.DeviceLost() {
		if !d.DeviceLost() {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkCreateSwapchainKHR: VkResult %d", res))
		}
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return webgpu.ForceStage(webgpu.StageDeviceLost, d.unusableSurfaceErr())
	}
	if switching {
		return d.rollbackSurfaceConfigLocked(s, prevCfg, res, err)
	}
	switch res {
	case vkErrorSurfaceLostKHR:
		s.state = surfaceLost
		return nil
	case vkErrorOutOfDateKHR:
		s.state = surfaceNeedRecreate
		return nil
	default:
		if !hadPrev && cfg.ColorSpace != webgpu.SurfaceColorSpaceSRGB {
			s.configured = false
			s.state = surfaceUnconfigured
			return fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRejected, err)
		}
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		d.recordVKResult("vkCreateSwapchainKHR", res)
		return webgpu.WrapStage(webgpu.StageSurface, d.unusableSurfaceErr())
	}
}

func (d *Device) rollbackSurfaceConfigLocked(
	s *surfaceRes,
	prevCfg surfaceConfigSnapshot,
	failRes int32,
	failErr error,
) error {
	s.applyConfigSnapshot(prevCfg)
	if failRes == vkErrorSurfaceLostKHR {
		s.state = surfaceLost
		return fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRecoveryFailed, failErr)
	}
	q, qRes, qErr := d.querySurfaceCapsLocked(s)
	if qErr != nil {
		if qRes == vkErrorDeviceLost || d.DeviceLost() {
			if !d.DeviceLost() {
				d.recordDeviceLost(fmt.Errorf("vulkannative: ConfigureSurface(restore caps): VkResult %d", qRes))
			}
			return webgpu.ForceStage(webgpu.StageDeviceLost, d.unusableSurfaceErr())
		}
		if qRes == vkErrorSurfaceLostKHR {
			s.state = surfaceLost
		} else {
			s.state = surfaceNeedRecreate
		}
		return fmt.Errorf("%w: %w (restore caps: %w)", webgpu.ErrSurfaceConfigRecoveryFailed, failErr, qErr)
	}

	prevVKFmt, prevBPP, fmtOK := toVKSurfaceFormat(prevCfg.format)
	prevVKCS, csOK := toVKSurfaceColorSpace(prevCfg.colorSpace, d.allowDisplayP3(s), d.allowExtendedLinearSRGBLocked(s))
	compAlpha, reason, compatOK := validateSurfaceCapsCompatibility(q, prevCfg.format, prevVKCS, prevCfg.usage, prevCfg.alpha)
	prevW, prevH, extentState := resolveSurfaceExtent(q.caps, prevCfg.width, prevCfg.height)
	if !fmtOK || !csOK || !compatOK || extentState != surfaceReady {
		if extentState == surfaceMinimized {
			s.state = surfaceMinimized
		} else {
			s.state = surfaceNeedRecreate
		}
		if reason == "" {
			reason = "prior extent or color space unavailable"
		}
		return fmt.Errorf("%w: %w (restore: %s)", webgpu.ErrSurfaceConfigRecoveryFailed, failErr, reason)
	}

	bundle, restoreRes, restoreErr := d.createSwapchainBundleLocked(
		s, q.caps, prevW, prevH, prevVKFmt, prevVKCS, prevBPP, prevCfg.format, prevCfg.colorSpace, prevCfg.usage, compAlpha,
	)
	if restoreErr == nil {
		s.activeBundle = bundle
		s.state = surfaceReady
		return fmt.Errorf("%w: %w", webgpu.ErrSurfaceConfigRejected, failErr)
	}
	if restoreRes == vkErrorDeviceLost || d.DeviceLost() {
		if !d.DeviceLost() {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkCreateSwapchainKHR(restore): VkResult %d", restoreRes))
		}
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return webgpu.ForceStage(webgpu.StageDeviceLost, d.unusableSurfaceErr())
	}
	if restoreRes == vkErrorSurfaceLostKHR {
		s.state = surfaceLost
	} else {
		s.state = surfaceNeedRecreate
	}
	return fmt.Errorf("%w: %w (restore: %w)", webgpu.ErrSurfaceConfigRecoveryFailed, failErr, restoreErr)
}

func (d *Device) buildAndInstallBundleLocked(
	s *surfaceRes,
	caps vkSurfaceCapabilitiesKHR,
	width, height, vkFmt, vkCS uint32,
	bpp uint64,
	webFmt webgpu.TextureFormat,
	webCS webgpu.SurfaceColorSpace,
	usage webgpu.TextureUsage,
	compAlpha uint32,
) webgpu.SurfaceStatus {
	bundle, res, err := d.createSwapchainBundleLocked(s, caps, width, height, vkFmt, vkCS, bpp, webFmt, webCS, usage, compAlpha)
	if err == nil {
		s.activeBundle = bundle
		s.state = surfaceReady
		return webgpu.SurfaceStatusOptimal
	}
	switch res {
	case vkErrorSurfaceLostKHR:
		s.state = surfaceLost
		return webgpu.SurfaceStatusLost
	case vkErrorOutOfDateKHR:
		s.state = surfaceNeedRecreate
		return webgpu.SurfaceStatusOutdated
	default:
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		d.recordVKResult("vkCreateSwapchainKHR", res)
		return webgpu.SurfaceStatusError
	}
}

func (d *Device) createSwapchainBundleLocked(
	s *surfaceRes,
	caps vkSurfaceCapabilitiesKHR,
	width, height, vkFmt, vkCS uint32,
	bpp uint64,
	webFmt webgpu.TextureFormat,
	webCS webgpu.SurfaceColorSpace,
	usage webgpu.TextureUsage,
	compAlpha uint32,
) (*swapchainBundle, int32, error) {
	minCount := max(caps.minImageCount+1, 2)
	if caps.maxImageCount > 0 && minCount > caps.maxImageCount {
		minCount = caps.maxImageCount
	}
	preTransform := caps.currentTransform
	if preTransform == 0 {
		preTransform = vkSurfaceTransformIdentityBitKHR
	}
	swapchain, res, err := d.vkCreateSwapchainLocked(s.vkSurface, minCount, vkFmt, vkCS, width, height, toVKImageUsage(usage), preTransform, compAlpha)
	if err != nil {
		return nil, res, err
	}
	vkImages, res, err := d.vkGetSwapchainImagesLocked(swapchain)
	if err != nil || len(vkImages) == 0 {
		d.devFn.destroySwapchainKHR(d.device, swapchain)
		if err != nil {
			return nil, res, err
		}
		return nil, vkErrorUnknown, errors.New("vulkannative: vkGetSwapchainImagesKHR returned 0 images")
	}

	bundle := &swapchainBundle{
		vkSwapchain:    swapchain,
		width:          width,
		height:         height,
		format:         webFmt,
		vkFormat:       vkFmt,
		bpp:            bpp,
		colorSpace:     webCS,
		vkColorSpace:   vkCS,
		usage:          usage,
		vkImages:       vkImages,
		views:          make(map[*imageViewRes]struct{}, len(vkImages)),
		renderFinished: make([]uint64, len(vkImages)),
		acquireSlots:   make([]acquireSlot, max(len(vkImages)+1, d.submitRing.inFlight.cap+1)),
	}
	if res, err := d.initBundleSyncObjectsLocked(bundle); err != nil {
		d.destroyBundleSyncObjectsLocked(bundle)
		d.devFn.destroySwapchainKHR(d.device, bundle.vkSwapchain)
		bundle.vkSwapchain = 0
		return nil, res, err
	}
	return bundle, vkSuccess, nil
}

func (d *Device) initBundleSyncObjectsLocked(bundle *swapchainBundle) (int32, error) {
	for i := range bundle.renderFinished {
		sem, res, err := d.vkCreateBinarySemaphoreLocked()
		if err != nil {
			return res, err
		}
		bundle.renderFinished[i] = sem
	}
	for i := range bundle.acquireSlots {
		sem, res, err := d.vkCreateBinarySemaphoreLocked()
		if err != nil {
			return res, err
		}
		fence, res, err := d.vkCreateFenceLocked()
		if err != nil {
			d.devFn.destroySemaphore(d.device, sem)
			return res, err
		}
		bundle.acquireSlots[i] = acquireSlot{sem: sem, fence: fence}
	}
	return vkSuccess, nil
}

func (d *Device) destroyBundleSyncObjectsLocked(bundle *swapchainBundle) {
	if !d.hasNativeDeviceLocked() {
		return
	}
	for i, sem := range bundle.renderFinished {
		if sem != 0 {
			d.devFn.destroySemaphore(d.device, sem)
			bundle.renderFinished[i] = 0
		}
	}
	for i := range bundle.acquireSlots {
		if bundle.acquireSlots[i].sem != 0 {
			d.devFn.destroySemaphore(d.device, bundle.acquireSlots[i].sem)
			bundle.acquireSlots[i].sem = 0
		}
		if bundle.acquireSlots[i].fence != 0 {
			d.devFn.destroyFence(d.device, bundle.acquireSlots[i].fence)
			bundle.acquireSlots[i].fence = 0
		}
	}
}

// retireActiveBundleLocked executes the 6-step WSI teardown sequence while
// respecting nativeDeviceLost and wsiOrphaned/completerOrphaned isolation.
func (d *Device) retireActiveBundleLocked(s *surfaceRes) {
	bundle := s.activeBundle
	if bundle == nil {
		return
	}
	if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned {
		s.orphanGoStateLocked()
		return
	}

	// Step 1: Drain the graphics queue unless hardware device loss was latched.
	if !d.nativeDeviceLost.Load() && d.queue != 0 {
		res := d.devFn.queueWaitIdle(d.queue)
		if res == vkErrorDeviceLost {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkQueueWaitIdle: VkResult %d", res))
		} else if res != vkSuccess {
			d.submitRing.wsiOrphaned = true
			d.submitRing.unresolvedInFlight = true
			d.recordFault(fmt.Errorf("vulkannative: vkQueueWaitIdle: VkResult %d", res))
			s.orphanGoStateLocked()
			return
		}
	}

	// Step 2: Converge timeline completion, slot retirement, and Wakeup() via the shared idle path.
	if !d.nativeDeviceLost.Load() {
		d.completeIdleWaitLocked(d.timeline.lastSubmitSeq.Load())
	}

	// Step 3: Wait bounded time on every armed acquire fence before destroying sync objects.
	if !d.nativeDeviceLost.Load() {
		for i := range bundle.acquireSlots {
			slot := &bundle.acquireSlots[i]
			if !slot.fenceArmed {
				continue
			}
			res := d.vkWaitForOneFenceLocked(slot.fence, acquireFenceWaitTimeoutNS)
			if res == vkErrorDeviceLost {
				d.recordDeviceLost(fmt.Errorf("vulkannative: vkWaitForFences(retire): VkResult %d", res))
				break
			}
			if res != vkSuccess {
				d.submitRing.wsiOrphaned = true
				d.submitRing.unresolvedInFlight = true
				d.recordFault(fmt.Errorf("vulkannative: vkWaitForFences(retire): VkResult %d", res))
				s.orphanGoStateLocked()
				return
			}
			slot.fenceArmed = false
			slot.waitSeq = 0
		}
	}

	// Step 4: Detach acquired image, then destroy framebuffers and image views referencing this bundle.
	s.detachAcquiredLocked()
	for tv := range bundle.views {
		if tv.vkView != 0 {
			d.destroyFramebuffersForViewLocked(tv.vkView)
			if d.hasNativeDeviceLocked() {
				d.devFn.destroyImageView(d.device, tv.vkView)
			}
			tv.vkView = 0
		}
		tv.swapchainBundle = nil
	}
	clear(bundle.views)

	// Step 5: Destroy the swapchain.
	if bundle.vkSwapchain != 0 && d.hasNativeDeviceLocked() {
		d.devFn.destroySwapchainKHR(d.device, bundle.vkSwapchain)
		bundle.vkSwapchain = 0
	}

	// Step 6: Destroy binary semaphores and acquire fences.
	d.destroyBundleSyncObjectsLocked(bundle)
	s.clearActiveBundleLocked()
}

// UnconfigureSurface retires the active swapchain even on faulted/lost devices
// unless the device is already closed or orphaned.
func (d *Device) UnconfigureSurface(surface webgpu.Surface) {
	if d == nil || surface == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
		return
	}
	s, ok := d.handles[uint64(surface)].(*surfaceRes)
	if !ok {
		return
	}
	d.retireActiveBundleLocked(s)
	s.configured = false
	s.configGen++
	if s.state != surfaceLost {
		s.state = surfaceUnconfigured
	}
}

// ReleaseSurface retires the swapchain and destroys VkSurfaceKHR even on
// faulted/lost devices unless the device is already closed or orphaned.
func (d *Device) ReleaseSurface(surface webgpu.Surface) {
	if d == nil || surface == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
		return
	}
	v, ok := d.handles[uint64(surface)]
	if !ok {
		return
	}
	s, ok := v.(*surfaceRes)
	if !ok {
		d.failValidation("ReleaseSurface handle %d has wrong type", surface)
		return
	}
	delete(d.handles, uint64(surface))
	d.destroySurfaceLocked(s)
}

func (d *Device) destroySurfaceLocked(s *surfaceRes) {
	d.retireActiveBundleLocked(s)
	if !d.submitRing.wsiOrphaned && !d.submitRing.completerOrphaned &&
		d.instFn != nil && d.instance != 0 && s.vkSurface != 0 {
		d.instFn.destroySurfaceKHR(d.instance, s.vkSurface)
	}
	s.vkSurface = 0
	s.configured = false
	s.state = surfaceLost
}

func (d *Device) releaseTextureHandle(h webgpu.Texture) {
	if d == nil || h == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() == uint32(deviceClosed) {
		return
	}
	v, ok := d.handles[uint64(h)]
	if !ok {
		d.failValidation("release invalid or duplicate handle %d", h)
		return
	}
	tex, ok := v.(*imageRes)
	if !ok {
		d.failValidation("release handle %d with wrong type", h)
		return
	}
	// Capture Path A/B abandonment before releasing the one-shot texture handle.
	if tex.isSwapchain && !tex.detached {
		if s := tex.surface; s != nil && s.acquired != nil && s.acquired.tex == tex {
			s.acquired = nil
			if s.state == surfaceReady {
				s.state = surfaceNeedRecreate
			}
		}
		tex.detachSwapchain()
	}
	delete(d.handles, uint64(h))
	d.releaseHandleValueLocked(tex)
}

func (d *Device) tryRecoverSurfaceLocked(s *surfaceRes) (webgpu.SurfaceStatus, bool) {
	if !s.configured {
		return webgpu.SurfaceStatusError, false
	}
	q, res, err := d.querySurfaceCapsLocked(s)
	if err != nil {
		d.handleSurfaceQueryResultLocked(s, "CurrentTexture(caps)", res)
		if res == vkErrorSurfaceLostKHR {
			return webgpu.SurfaceStatusLost, false
		}
		return webgpu.SurfaceStatusError, false
	}
	actualW, actualH, extentState := resolveSurfaceExtent(q.caps, s.cfgWidth, s.cfgHeight)
	if extentState == surfaceMinimized {
		s.state = surfaceMinimized
		return webgpu.SurfaceStatusOccluded, false
	}
	if extentState == surfaceNeedRecreate {
		s.state = surfaceNeedRecreate
		return webgpu.SurfaceStatusTimeout, false
	}
	vkFmt, bpp, ok := toVKSurfaceFormat(s.cfgFormat)
	vkCS, csOK := toVKSurfaceColorSpace(s.cfgColorSpace, d.allowDisplayP3(s), d.allowExtendedLinearSRGBLocked(s))
	if !ok || !csOK {
		d.retireActiveBundleLocked(s)
		if d.unusableLocked() {
			return webgpu.SurfaceStatusError, false
		}
		s.state = surfaceLost
		return webgpu.SurfaceStatusLost, false
	}
	compAlpha, _, compatOK := validateSurfaceCapsCompatibility(q, s.cfgFormat, vkCS, s.cfgUsage, s.cfgAlpha)
	if !compatOK {
		// Recovery capability loss marks only this surface lost without faulting the device.
		d.retireActiveBundleLocked(s)
		if d.unusableLocked() {
			return webgpu.SurfaceStatusError, false
		}
		s.state = surfaceLost
		return webgpu.SurfaceStatusLost, false
	}
	d.retireActiveBundleLocked(s)
	if d.unusableLocked() {
		return webgpu.SurfaceStatusError, false
	}
	status := d.buildAndInstallBundleLocked(s, q.caps, actualW, actualH, vkFmt, vkCS, bpp, s.cfgFormat, s.cfgColorSpace, s.cfgUsage, compAlpha)
	if status != webgpu.SurfaceStatusOptimal {
		return status, false
	}
	return webgpu.SurfaceStatusOptimal, true
}

func findReusableSlot(slots []acquireSlot, completed uint64) (slotIdx int, minWaitIdx int) {
	minWaitIdx = -1
	var minWaitSeq uint64
	for i := range slots {
		sl := &slots[i]
		if !sl.fenceArmed && sl.waitSeq == 0 {
			return i, -1
		}
		if sl.waitSeq > 0 && sl.waitSeq <= completed {
			return i, -1
		}
		if sl.waitSeq > 0 && (minWaitIdx < 0 || sl.waitSeq < minWaitSeq) {
			minWaitIdx = i
			minWaitSeq = sl.waitSeq
		}
	}
	return -1, minWaitIdx
}

func (d *Device) selectAcquireSlotLocked(s *surfaceRes, bundle *swapchainBundle, surfID, gen uint64) (int, webgpu.SurfaceStatus, bool) {
	slotIdx, minWaitIdx := findReusableSlot(bundle.acquireSlots, d.CompletedSeq())
	if slotIdx >= 0 {
		return slotIdx, webgpu.SurfaceStatusOptimal, true
	}
	if minWaitIdx < 0 {
		// Every slot is fenceArmed && waitSeq == 0 (unconsumed Path A / failed Submit).
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return -1, webgpu.SurfaceStatusOutdated, false
	}
	waitTarget := bundle.acquireSlots[minWaitIdx].waitSeq
	d.mu.Unlock()
	d.waitForSeq(waitTarget)
	d.mu.Lock()
	d.reapCompletedLocked()
	if d.unusableLocked() {
		return -1, webgpu.SurfaceStatusError, false
	}
	s2, ok := d.handles[surfID].(*surfaceRes)
	if !ok || s2 != s || s.state != surfaceReady || s.activeBundle != bundle || s.configGen != gen || s.acquired != nil {
		return -1, webgpu.SurfaceStatusError, false
	}
	slot := &bundle.acquireSlots[minWaitIdx]
	if slot.waitSeq == 0 || slot.waitSeq > d.CompletedSeq() {
		return -1, webgpu.SurfaceStatusError, false
	}
	return minWaitIdx, webgpu.SurfaceStatusOptimal, true
}

func (d *Device) acquireOnSlotLocked(s *surfaceRes, bundle *swapchainBundle, slotIdx int) (webgpu.Texture, webgpu.SurfaceStatus) {
	slot := &bundle.acquireSlots[slotIdx]
	if slot.fenceArmed {
		res := d.vkWaitForOneFenceLocked(slot.fence, acquireFenceWaitTimeoutNS)
		if res == vkErrorDeviceLost {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkWaitForFences(acquire): VkResult %d", res))
			return 0, webgpu.SurfaceStatusError
		}
		if res != vkSuccess {
			d.submitRing.wsiOrphaned = true
			d.submitRing.unresolvedInFlight = true
			d.recordFault(fmt.Errorf("vulkannative: vkWaitForFences(acquire): VkResult %d", res))
			return 0, webgpu.SurfaceStatusError
		}
		res = d.vkResetOneFenceLocked(slot.fence)
		if res == vkErrorDeviceLost {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkResetFences(acquire): VkResult %d", res))
			return 0, webgpu.SurfaceStatusError
		}
		if res != vkSuccess {
			if s.state != surfaceLost {
				s.state = surfaceNeedRecreate
			}
			d.recordFault(fmt.Errorf("vulkannative: vkResetFences(acquire): VkResult %d", res))
			return 0, webgpu.SurfaceStatusError
		}
	}
	slot.fenceArmed = false
	slot.waitSeq = 0

	imgIdx, acqRes := d.vkAcquireNextImageLocked(bundle.vkSwapchain, acquireNextImageTimeoutNS, slot.sem, slot.fence)
	switch acqRes {
	case vkSuccess, vkSuboptimalKHR:
		slot.fenceArmed = true
		if int(imgIdx) >= len(bundle.vkImages) {
			if s.state != surfaceLost {
				s.state = surfaceNeedRecreate
			}
			d.failValidation("vkAcquireNextImageKHR returned out-of-range index %d (len %d)", imgIdx, len(bundle.vkImages))
			return 0, webgpu.SurfaceStatusError
		}
		tex := d.createAcquiredTextureLocked(s, bundle, imgIdx, slotIdx)
		status := webgpu.SurfaceStatusOptimal
		if acqRes == vkSuboptimalKHR {
			status = webgpu.SurfaceStatusSuboptimal
		}
		return tex, status
	case vkTimeout, vkNotReady:
		return 0, webgpu.SurfaceStatusTimeout
	case vkErrorOutOfDateKHR:
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return 0, webgpu.SurfaceStatusOutdated
	case vkErrorSurfaceLostKHR:
		s.state = surfaceLost
		return 0, webgpu.SurfaceStatusLost
	default:
		d.recordVKResult("vkAcquireNextImageKHR", acqRes)
		return 0, webgpu.SurfaceStatusError
	}
}

func (d *Device) createAcquiredTextureLocked(s *surfaceRes, bundle *swapchainBundle, imgIdx uint32, slotIdx int) webgpu.Texture {
	tex := &imageRes{
		vkImg:           bundle.vkImages[imgIdx],
		width:           bundle.width,
		height:          bundle.height,
		format:          bundle.format,
		vkFormat:        bundle.vkFormat,
		bpp:             bundle.bpp,
		usage:           bundle.usage,
		steadyLayout:    swapchainSteadyLayout(bundle.usage),
		execLayout:      vkImageLayoutUndefined,
		isSwapchain:     true,
		surface:         s,
		swapchainBundle: bundle,
		refs:            1,
	}
	texID := d.registerLocked(tex)
	s.acquired = &acquiredFrame{
		tex:         tex,
		bundle:      bundle,
		imageIndex:  imgIdx,
		slotIndex:   slotIdx,
		disposition: acquireLive,
	}
	return webgpu.Texture(texID)
}

// CurrentTexture acquires the next swapchain image and returns a one-shot
// Texture handle whose lifetime is independent of underlying VkImage ownership.
func (d *Device) CurrentTexture(surface webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	if d == nil {
		return 0, webgpu.SurfaceStatusError
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	if d.unusableLocked() || !d.wsiCaps.hasSwapchain {
		return 0, webgpu.SurfaceStatusError
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "CurrentTexture")
	if !ok {
		return 0, webgpu.SurfaceStatusError
	}
	if s.acquired != nil {
		return 0, webgpu.SurfaceStatusError
	}
	switch s.state {
	case surfaceUnconfigured:
		return 0, webgpu.SurfaceStatusError
	case surfaceLost:
		return 0, webgpu.SurfaceStatusLost
	case surfaceMinimized, surfaceNeedRecreate:
		status, ok := d.tryRecoverSurfaceLocked(s)
		if !ok {
			return 0, status
		}
	case surfaceReady:
	}
	bundle := s.activeBundle
	if bundle == nil {
		return 0, webgpu.SurfaceStatusError
	}
	slotIdx, status, ok := d.selectAcquireSlotLocked(s, bundle, uint64(surface), s.configGen)
	if !ok {
		return 0, status
	}
	return d.acquireOnSlotLocked(s, bundle, slotIdx)
}

// Present queues the previously submitted swapchain image for presentation and
// detaches its one-shot Texture while leaving the handle registered for ReleaseTexture.
func (d *Device) Present(surface webgpu.Surface) webgpu.SurfaceStatus {
	if d == nil {
		return webgpu.SurfaceStatusError
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unusableLocked() || !d.wsiCaps.hasSwapchain {
		return webgpu.SurfaceStatusError
	}
	s, ok := lookup[*surfaceRes](d, uint64(surface), "Present")
	if !ok {
		return webgpu.SurfaceStatusError
	}
	af := s.acquired
	if af == nil || af.disposition != acquireSubmitted || af.bundle != s.activeBundle {
		s.detachAcquiredLocked()
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return webgpu.SurfaceStatusError
	}
	bundle := af.bundle
	res := d.vkQueuePresentLocked(bundle.renderFinished[af.imageIndex], bundle.vkSwapchain, af.imageIndex)
	if af.tex != nil {
		af.tex.detachSwapchain()
	}
	s.acquired = nil

	switch res {
	case vkSuccess:
		return webgpu.SurfaceStatusOptimal
	case vkSuboptimalKHR:
		return webgpu.SurfaceStatusSuboptimal
	case vkErrorOutOfDateKHR:
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		return webgpu.SurfaceStatusOutdated
	case vkErrorSurfaceLostKHR:
		s.state = surfaceLost
		return webgpu.SurfaceStatusLost
	default:
		if s.state != surfaceLost {
			s.state = surfaceNeedRecreate
		}
		d.recordVKResult("vkQueuePresentKHR", res)
		return webgpu.SurfaceStatusError
	}
}

func (d *Device) collectSubmitSwapchainTargetLocked(cmd *cmdBufRes) (*submitWSITarget, bool) {
	var target *submitWSITarget
	inspectTex := func(tex *imageRes) bool {
		if !d.validateLiveTextureLocked("Submit", tex) {
			return false
		}
		if !tex.isSwapchain {
			return true
		}
		s := tex.surface
		if s == nil || s.activeBundle == nil || tex.swapchainBundle != s.activeBundle {
			d.failValidation("Submit references stale swapchain texture")
			return false
		}
		af := s.acquired
		if af == nil || af.tex != tex || af.disposition != acquireLive {
			d.failValidation("Submit references swapchain texture not in live acquired state")
			return false
		}
		if target != nil {
			if target.surface != s {
				d.failValidation("Submit references more than one surface")
				return false
			}
			return true
		}
		target = &submitWSITarget{
			surface:      s,
			bundle:       s.activeBundle,
			tex:          tex,
			imageIndex:   af.imageIndex,
			slotIndex:    af.slotIndex,
			waitDstStage: swapchainWaitDstStage(tex.usage),
		}
		return true
	}
	inspectView := func(tv *imageViewRes) bool {
		if !d.validateLiveTextureViewLocked("Submit", tv) {
			return false
		}
		return inspectTex(tv.tex)
	}
	for _, r := range cmd.refs {
		switch res := r.(type) {
		case *imageRes:
			if !inspectTex(res) {
				return nil, false
			}
		case *imageViewRes:
			if !inspectView(res) {
				return nil, false
			}
		case *bindGroupRes:
			for i := range res.entries {
				if res.entries[i].kind == bindingTexture && !inspectView(res.entries[i].view) {
					return nil, false
				}
			}
		}
	}
	return target, true
}

func (d *Device) recordSwapchainPresentTransitionLocked(cmd *cmdBufRes, target *submitWSITarget) (uintptr, bool) {
	cb, res, err := d.acquireCommandBufferLocked()
	if err != nil {
		d.recordVKResult("vkAllocateCommandBuffers(present)", res)
		return 0, false
	}
	if res := d.vkBeginOneTimeCBLocked(cb); res != vkSuccess {
		d.freeOrQuarantineCBLocked(cb)
		d.recordVKResult("vkBeginCommandBuffer(present)", res)
		return 0, false
	}
	oldLayout := vkImageLayoutUndefined
	srcStage := target.waitDstStage
	var srcAccess uint32
	if slices.Contains(cmd.rtTouched, target.tex) || cmd.swapchainNeedsPreInit == target.tex {
		oldLayout = target.tex.steadyLayout
		srcStage, srcAccess = usageSrcSync(target.tex.usage)
	}
	if !d.cmdImageBarrierLocked(cb, target.tex.vkImg, oldLayout, vkImageLayoutPresentSrcKHR, srcStage, srcAccess, vkPipelineStageBottomOfPipeBit, 0) {
		d.freeOrQuarantineCBLocked(cb)
		return 0, false
	}
	if res := d.devFn.endCommandBuffer(cb); res != vkSuccess {
		d.freeOrQuarantineCBLocked(cb)
		d.recordVKResult("vkEndCommandBuffer(present)", res)
		return 0, false
	}
	return cb, true
}

func (d *Device) vkCreateSwapchainLocked(
	surface uint64,
	minImageCount, format, colorSpace, width, height, usage, preTransform, compAlpha uint32,
) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkSwapchainCreateInfoKHR](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkSwapchainCreateInfoKHR{
		sType:            vkStructureTypeSwapchainCreateInfoKHR,
		surface:          surface,
		minImageCount:    minImageCount,
		imageFormat:      format,
		imageColorSpace:  colorSpace,
		imageExtent:      vkExtent2D{width: width, height: height},
		imageArrayLayers: 1,
		imageUsage:       usage,
		imageSharingMode: vkSharingModeExclusive,
		preTransform:     preTransform,
		compositeAlpha:   compAlpha,
		presentMode:      vkPresentModeFIFOKHR,
		clipped:          vkTrue,
		oldSwapchain:     0,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createSwapchainKHR(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateSwapchainKHR: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkGetSwapchainImagesLocked(swapchain uint64) ([]uint64, int32, error) {
	defer d.scratch.reset()
	return enumerateSurfaceWithRetry[uint64](d.scratch, "vkGetSwapchainImagesKHR", func(countAddr, itemsAddr uintptr) int32 {
		return d.devFn.getSwapchainImagesKHR(d.device, swapchain, countAddr, itemsAddr)
	})
}

func (d *Device) vkCreateBinarySemaphoreLocked() (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkSemaphoreCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkSemaphoreCreateInfo{sType: vkStructureTypeSemaphoreCreateInfo}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createSemaphore(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateSemaphore(binary): VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkCreateFenceLocked() (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkFenceCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkFenceCreateInfo{sType: vkStructureTypeFenceCreateInfo}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createFence(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateFence: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkWaitForOneFenceLocked(fence, timeoutNS uint64) int32 {
	defer d.scratch.reset()
	fPtr, fAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*fPtr = fence
	return d.devFn.waitForFences(d.device, 1, fAddr, vkTrue, timeoutNS)
}

func (d *Device) vkResetOneFenceLocked(fence uint64) int32 {
	defer d.scratch.reset()
	fPtr, fAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*fPtr = fence
	return d.devFn.resetFences(d.device, 1, fAddr)
}

func (d *Device) vkAcquireNextImageLocked(swapchain, timeoutNS, sem, fence uint64) (uint32, int32) {
	defer d.scratch.reset()
	idxPtr, idxAddr, err := allocStruct[uint32](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	res := d.devFn.acquireNextImageKHR(d.device, swapchain, timeoutNS, sem, fence, idxAddr)
	return *idxPtr, res
}

func (d *Device) vkQueuePresentLocked(waitSem, swapchain uint64, imageIndex uint32) int32 {
	defer d.scratch.reset()
	semPtr, semAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*semPtr = waitSem
	scPtr, scAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*scPtr = swapchain
	idxPtr, idxAddr, err := allocStruct[uint32](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*idxPtr = imageIndex
	info, infoAddr, err := allocStruct[vkPresentInfoKHR](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*info = vkPresentInfoKHR{
		sType:              vkStructureTypePresentInfoKHR,
		waitSemaphoreCount: 1,
		pWaitSemaphores:    semAddr,
		swapchainCount:     1,
		pSwapchains:        scAddr,
		pImageIndices:      idxAddr,
	}
	return d.devFn.queuePresentKHR(d.queue, infoAddr)
}

func (d *Device) vkQueueSubmitTimelineWSILocked(
	cbs []uintptr,
	timelineSem, signalVal, acquireSem uint64,
	waitDstStage uint32,
	renderDoneSem uint64,
) int32 {
	defer d.scratch.reset()
	cCBs, cbsAddr, err := allocSlice[uintptr](d.scratch, len(cbs))
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	copy(cCBs, cbs)
	waitSems, waitSemsAddr, err := allocSlice[uint64](d.scratch, 1)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	waitSems[0] = acquireSem
	waitStages, waitStagesAddr, err := allocSlice[uint32](d.scratch, 1)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	waitStages[0] = waitDstStage
	waitVals, waitValsAddr, err := allocSlice[uint64](d.scratch, 1)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	waitVals[0] = 0
	sigSems, sigSemsAddr, err := allocSlice[uint64](d.scratch, 2)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	sigSems[0] = timelineSem
	sigSems[1] = renderDoneSem
	sigVals, sigValsAddr, err := allocSlice[uint64](d.scratch, 2)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	sigVals[0] = signalVal
	sigVals[1] = 0
	tlInfo, tlInfoAddr, err := allocStruct[vkTimelineSemaphoreSubmitInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*tlInfo = vkTimelineSemaphoreSubmitInfo{
		sType:                     vkStructureTypeTimelineSemaphoreSubmitInfo,
		waitSemaphoreValueCount:   1,
		pWaitSemaphoreValues:      waitValsAddr,
		signalSemaphoreValueCount: 2,
		pSignalSemaphoreValues:    sigValsAddr,
	}
	si, siAddr, err := allocStruct[vkSubmitInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*si = vkSubmitInfo{
		sType:                vkStructureTypeSubmitInfo,
		pNext:                tlInfoAddr,
		waitSemaphoreCount:   1,
		pWaitSemaphores:      waitSemsAddr,
		pWaitDstStageMask:    waitStagesAddr,
		commandBufferCount:   uint32(len(cbs)),
		pCommandBuffers:      cbsAddr,
		signalSemaphoreCount: 2,
		pSignalSemaphores:    sigSemsAddr,
	}
	return d.devFn.queueSubmit(d.queue, 1, siAddr, 0)
}
