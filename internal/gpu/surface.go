package gpu

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type testDeviceDestroyer interface {
	DestroyForTest() error
}

type testDeviceLoser interface {
	LoseDevice()
}

// ErrSkipped reports that Render did not present a frame: the window is
// occluded, acquisition timed out, the surface needed recovery, or it has no
// area. Nothing failed; the caller keeps the previously presented frame and
// renders again on a later frame.
var ErrSkipped = errors.New("gpu: frame skipped")

// ErrOccluded is the ErrSkipped reported while the window is not visible
// (occluded, minimized, or the screen is locked).
var ErrOccluded = fmt.Errorf("%w: window occluded", ErrSkipped)

// ErrRevoked reports that Render stopped before acquiring or presenting a
// frame because presentation permission was revoked or a newer size
// superseded the frame.
var ErrRevoked = fmt.Errorf("%w: presentation revoked", ErrSkipped)

// ErrUnsupportedSurfaceColor reports that the requested (format, colorSpace)
// combination is not supported by the surface capabilities or violates color
// encoding constraints (such as pairing an 8-bit format with linear HDR).
var ErrUnsupportedSurfaceColor = errors.New("gpu: unsupported surface color space or format combination")

// Surface presents scenes to one native window. Its Context must outlive it;
// closing the Context closes the Surface. Rendering access is confined to the
// owning Context's single serial thread, while UI Abandon() may race with
// close/recreate and synchronizes through mu.
type Surface struct {
	c              *Context
	abandonedQuota *AbandonedQuota // fixed at NewSurface; avoids reading s.c across Context.Close
	target         platform.SurfaceTarget
	nextPresent    platform.PresentationFrame
	surfacePresentation
	nextValid     func() bool
	format        webgpu.TextureFormat
	colorSpace    webgpu.SurfaceColorSpace
	alphaMode     webgpu.AlphaMode
	width, height int
	configured    bool
	recovery      surfaceRecovery
	// mu protects ownership, handle publication/extraction, and one-shot quota
	// accounting; native device calls always execute outside mu.
	mu        sync.Mutex
	handle    webgpu.Surface
	ownership uint8
}

const (
	surfaceLive uint8 = iota
	surfaceClosed
	surfaceAbandoned
	surfaceAbandonedCounted
)

// NewSurface creates a surface for a native window. Call Configure with the
// drawable size in physical pixels before the first Render.
func (c *Context) NewSurface(t platform.SurfaceTarget) (*Surface, error) {
	if c.closed {
		return nil, ErrClosed
	}
	if c.AbandonedExhausted() {
		return nil, webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", c.AbandonedSurfaces(), MaxProcessAbandonedSurfaces))
	}
	if c.surface == nil {
		return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("gpu: device does not support surfaces"))
	}
	if webgpu.ConsumeFault(webgpu.FaultSurface) {
		return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("gpu: surface creation failed (injected fault)"))
	}
	h, err := c.surface.CreateSurface(t)
	if err != nil {
		return nil, c.stageSurfaceErr(err)
	}
	s := &Surface{c: c, abandonedQuota: c.abandoned, target: t, handle: h}
	if err := s.chooseFormat(); err != nil {
		if h != 0 {
			c.surface.ReleaseSurface(h)
		}
		return nil, c.stageSurfaceErr(err)
	}
	c.surfaces[s] = struct{}{}
	return s, nil
}

// chooseFormat negotiates a new surface, or verifies the exact configuration
// of a replacement handle against the pipelines already prepared for it.
func (s *Surface) chooseFormat() error {
	h := s.nativeHandle()
	if h == 0 {
		return s.c.faultOr("gpu: zero surface handle")
	}
	caps := s.c.surface.SurfaceCapabilities(h)
	if caps.Formats == nil {
		return s.c.faultOr("gpu: surface capabilities unavailable")
	}
	if s.format != 0 {
		if !slices.Contains(caps.Formats, s.format) {
			return fmt.Errorf("gpu: replacement surface no longer supports format %v (formats %v)", s.format, caps.Formats)
		}
		// Auto aliases the first native mode, which need not be exposed by the binding.
		if s.alphaMode != webgpu.AlphaModeAuto && !slices.Contains(caps.AlphaModes, s.alphaMode) {
			return fmt.Errorf("gpu: replacement surface no longer supports alpha mode %v", s.alphaMode)
		}
		if !supportsSurfaceColorSpace(caps, s.colorSpace) {
			return fmt.Errorf("gpu: replacement surface no longer supports color space %v", s.colorSpace)
		}
		return nil
	}
	for _, want := range []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm} {
		if slices.Contains(caps.Formats, want) {
			s.format = want
			break
		}
	}
	if s.format == 0 {
		return fmt.Errorf("gpu: surface offers no BGRA8Unorm/RGBA8Unorm format (formats %v)", caps.Formats)
	}
	s.alphaMode = webgpu.AlphaModeAuto
	if slices.Contains(caps.AlphaModes, webgpu.AlphaModeOpaque) {
		s.alphaMode = webgpu.AlphaModeOpaque
	}
	return nil
}

// Format returns the surface texture format (BGRA8Unorm, RGBA8Unorm, or
// RGBA16Float).
func (s *Surface) Format() webgpu.TextureFormat { return s.format }

// ColorSpace returns the active or pending surface presentation color space.
func (s *Surface) ColorSpace() webgpu.SurfaceColorSpace { return s.colorSpace }

func supportsSurfaceColorSpace(caps webgpu.SurfaceCapabilities, cs webgpu.SurfaceColorSpace) bool {
	if len(caps.ColorSpaces) == 0 {
		return cs == webgpu.SurfaceColorSpaceSRGB
	}
	return slices.Contains(caps.ColorSpaces, cs)
}

func isValidSurfaceColorPair(format webgpu.TextureFormat, cs webgpu.SurfaceColorSpace) bool {
	switch format {
	case webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm:
		return cs == webgpu.SurfaceColorSpaceSRGB || cs == webgpu.SurfaceColorSpaceDisplayP3
	case webgpu.TextureFormatRGBA16Float:
		return cs == webgpu.SurfaceColorSpaceExtendedLinearSRGB
	default:
		return false
	}
}

func (s *Surface) applySurfaceConfig(h webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
	c := s.c
	if cc, ok := c.surface.(webgpu.SurfaceColorConfigurator); ok {
		return cc.ConfigureSurfaceColor(h, cfg)
	}
	c.surface.ConfigureSurface(h, cfg)
	return c.fault()
}

// ConfigureColor switches the surface format and presentation color space
// without poisoning the shared device on unsupported or rejected transitions.
// When the surface is not yet configured, it records the target pair and defers
// backend application until Configure(width, height).
func (s *Surface) ConfigureColor(format webgpu.TextureFormat, colorSpace webgpu.SurfaceColorSpace) error {
	h, err := s.liveHandle()
	if err != nil {
		return err
	}
	c := s.c
	if c.AbandonedExhausted() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", c.AbandonedSurfaces(), MaxProcessAbandonedSurfaces))
	}
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if c.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost before surface color configure"))
	}
	if s.format == format && s.colorSpace == colorSpace {
		return nil
	}
	if h == 0 {
		return c.stageSurfaceErr(c.faultOr("gpu: zero surface handle"))
	}
	// Defense 1: pure capability and combination pre-check with zero side effects.
	caps := c.surface.SurfaceCapabilities(h)
	if caps.Formats == nil {
		return c.stageSurfaceErr(c.faultOr("gpu: surface capabilities unavailable"))
	}
	if !isValidSurfaceColorPair(format, colorSpace) ||
		!slices.Contains(caps.Formats, format) ||
		!supportsSurfaceColorSpace(caps, colorSpace) {
		return webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("%w: format=%v colorSpace=%v", ErrUnsupportedSurfaceColor, format, colorSpace))
	}
	if format != s.format {
		if _, err := c.pipelines(format); err != nil {
			return c.stageSurfaceErr(err)
		}
	}
	if !s.configured {
		s.format = format
		s.colorSpace = colorSpace
		return nil
	}
	// Defense 2 & 3: commit or roll back while keeping recovery metadata clean.
	oldFormat, oldColorSpace := s.format, s.colorSpace
	cfg := webgpu.SurfaceConfiguration{
		Format:     format,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      uint32(s.width),
		Height:     uint32(s.height),
		AlphaMode:  s.alphaMode,
		ColorSpace: colorSpace,
	}
	cfgErr := s.applySurfaceConfig(h, cfg)
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if c.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost during surface color configure"))
	}
	if cfgErr == nil {
		s.format = format
		s.colorSpace = colorSpace
		s.recovery.reconfigurePending = false
		return nil
	}
	// Keep the prior safe configuration active. If the backend reported that
	// restore also failed, keep configured=true alongside reconfigurePending=true
	// so Render does not short-circuit at !s.configured before reconfiguring.
	s.format = oldFormat
	s.colorSpace = oldColorSpace
	if errors.Is(cfgErr, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(cfgErr, webgpu.ErrSurfaceConfigRejected) {
		s.configured = true
		s.recovery.reconfigurePending = true
	}
	return webgpu.WrapStage(webgpu.StageSurface, cfgErr)
}

func (s *Surface) snapshot() (webgpu.Surface, uint8) {
	if s == nil {
		return 0, surfaceClosed
	}
	s.mu.Lock()
	h, st := s.handle, s.ownership
	s.mu.Unlock()
	return h, st
}

func (s *Surface) abandonedErr(msg string) error {
	err := s.c.faultOr(msg)
	if s.c != nil && s.c.AbandonedExhausted() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, err)
	}
	return s.c.stageSurfaceErr(err)
}

func (s *Surface) statusErr(st uint8) error {
	if st == surfaceClosed {
		return ErrClosed
	}
	if st >= surfaceAbandoned {
		return s.abandonedErr(abandonedMsg)
	}
	return nil
}

func (s *Surface) liveHandle() (webgpu.Surface, error) {
	h, st := s.snapshot()
	return h, s.statusErr(st)
}

func (s *Surface) nativeHandle() webgpu.Surface {
	h, _ := s.snapshot()
	return h
}

// Abandoned reports whether the surface has been marked abandoned and can no
// longer be configured, rendered to, or safely released.
func (s *Surface) Abandoned() bool {
	_, st := s.snapshot()
	return st >= surfaceAbandoned
}

func (s *Surface) markAbandoned(reason string) {
	if s == nil {
		return
	}
	var quota *AbandonedQuota
	s.mu.Lock()
	if s.ownership == surfaceLive || s.ownership == surfaceAbandoned {
		if s.handle != 0 {
			s.ownership = surfaceAbandonedCounted
			quota = s.abandonedQuota
		} else {
			s.ownership = surfaceAbandoned
		}
	}
	s.mu.Unlock()
	if quota != nil {
		count := quota.Add(1)
		slog.Warn("gpu: surface abandoned", "reason", reason, "abandonedCount", count,
			"limit", MaxAbandonedSurfaces, "processLimit", MaxProcessAbandonedSurfaces)
	}
}

// Configure sets the drawable size in physical pixels. Call it on every
// resize or scale change; an unchanged size is a no-op. A zero size
// unconfigures the surface and Render then returns ErrSkipped.
func (s *Surface) Configure(width, height int) error {
	nextValid := s.nextValid
	s.nextValid = nil
	if _, err := s.liveHandle(); err != nil {
		return err
	}
	if width <= 0 || height <= 0 {
		if nextValid != nil && !nextValid() {
			return ErrRevoked
		}
		if s.configured {
			if h, err := s.liveHandle(); err == nil && h != 0 {
				s.c.surface.UnconfigureSurface(h)
			}
			s.configured = false
		}
		s.width, s.height = 0, 0
		s.recovery = surfaceRecovery{}
		return nil
	}
	if width > maxImageSize || height > maxImageSize {
		return webgpu.WrapStage(webgpu.StageSurface, fmt.Errorf("gpu: surface size %dx%d exceeds %d", width, height, maxImageSize))
	}
	if s.configured && width == s.width && height == s.height {
		return nil
	}
	// Create pipelines now so that no fallible setup happens while a
	// surface texture is held.
	if _, err := s.c.pipelines(s.format); err != nil {
		return s.c.stageSurfaceErr(err)
	}
	if err := s.configure(width, height, nextValid); err != nil {
		return err
	}
	s.recovery = surfaceRecovery{}
	return nil
}

func (s *Surface) configure(width, height int, valid func() bool) error {
	c := s.c
	if c.AbandonedExhausted() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", c.AbandonedSurfaces(), MaxProcessAbandonedSurfaces))
	}
	// wgpu-native aborts the process when it fails to configure a surface,
	// for example for a lost device.
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if c.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost before surface configure"))
	}
	if valid != nil && !valid() {
		return ErrRevoked
	}
	h, err := s.liveHandle()
	if err != nil {
		return err
	}
	if h == 0 {
		return c.stageSurfaceErr(c.faultOr("gpu: zero surface handle"))
	}
	if webgpu.ConsumeFault(webgpu.FaultSurface) {
		return webgpu.WrapStage(webgpu.StageSurface, errors.New("gpu: surface configure failed (injected fault)"))
	}
	cfg := webgpu.SurfaceConfiguration{
		Format: s.format, Usage: webgpu.TextureUsageRenderAttachment, Width: uint32(width), Height: uint32(height), AlphaMode: s.alphaMode, ColorSpace: s.colorSpace,
	}
	cfgErr := s.applySurfaceConfig(h, cfg)
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if c.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost during surface configure"))
	}
	if cfgErr != nil {
		if s.configured && (errors.Is(cfgErr, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(cfgErr, webgpu.ErrSurfaceConfigRejected)) {
			s.recovery.reconfigurePending = true
		}
		return webgpu.WrapStage(webgpu.StageSurface, cfgErr)
	}
	s.width, s.height = width, height
	s.configured = true
	s.recovery.reconfigurePending = false
	return nil
}

// recreate replaces a lost native surface with a new one for the same target.
func (s *Surface) recreate(valid func() bool) error {
	c := s.c
	if _, err := s.liveHandle(); err != nil {
		return err
	}
	if c.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost before surface recreate"))
	}
	s.mu.Lock()
	old, st := s.handle, s.ownership
	if st == surfaceLive {
		s.handle = 0
	}
	s.mu.Unlock()
	if err := s.statusErr(st); err != nil {
		return err
	}
	if old != 0 {
		if s.configured {
			c.surface.UnconfigureSurface(old)
			s.configured = false
		}
		c.surface.ReleaseSurface(old)
	}
	// The UI may abandon the native target while ReleaseSurface blocks.
	// A temporary presentation revocation still needs a replacement handle.
	if _, err := s.liveHandle(); err != nil {
		return err
	}
	h, err := c.surface.CreateSurface(s.target)
	if err != nil {
		return c.stageSurfaceErr(err)
	}
	s.mu.Lock()
	st = s.ownership
	if st == surfaceLive || (st >= surfaceAbandoned && h != 0 && s.handle == 0) {
		s.handle = h
	}
	s.mu.Unlock()
	if st == surfaceClosed {
		if h != 0 {
			c.surface.ReleaseSurface(h)
		}
		return ErrClosed
	}
	if st >= surfaceAbandoned {
		s.markAbandoned("abandoned during surface recreate")
		return s.abandonedErr(abandonedMsg)
	}
	if err := s.chooseFormat(); err != nil {
		// A later resize must not configure the incompatible handle either.
		s.Close()
		return c.stageSurfaceErr(err)
	}
	return s.configure(s.width, s.height, valid)
}

// SetNextPresentation installs a one-shot presentation hook for the next
// render call, overriding SurfaceTarget.Presentation for that frame. It is
// cleared when the render call begins, whether or not presentation runs.
func (s *Surface) SetNextPresentation(frame platform.PresentationFrame) {
	s.nextPresent = frame
}

// SetNextValidator installs a one-shot validity predicate for the next
// render call. Surface checks it before any deferred reconfigure, before each
// CurrentTexture acquisition (including retries), again before encoding, and
// again before BeforePresent / Present. Returning false before a deferred
// reconfigure leaves reconfigurePending set and returns ErrRevoked; returning
// false before Present aborts safely without presenting and returns ErrRevoked.
func (s *Surface) SetNextValidator(valid func() bool) {
	s.nextValid = valid
}

// Render draws sc and presents it. It returns ErrSkipped when no frame was
// presented but the surface is healthy, and another error when rendering or
// surface recovery failed. raster may be nil when sc has no glyphs.
func (s *Surface) Render(sc *scene.Scene, raster scene.GlyphRasterizer) error {
	return s.render(sc, raster, nil)
}

func (s *Surface) render(sc *scene.Scene, raster scene.GlyphRasterizer, timing *RenderTiming) error {
	nextPresent := s.nextPresent
	s.nextPresent = nil
	nextValid := s.nextValid
	s.nextValid = nil
	presGuard := s.takePresentationGuard()
	defer presGuard.cancelUnpresented()
	if _, err := s.liveHandle(); err != nil {
		return err
	}
	c := s.c
	if c.AbandonedExhausted() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", c.AbandonedSurfaces(), MaxProcessAbandonedSurfaces))
	}
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if !s.configured {
		return ErrSkipped
	}
	if webgpu.ConsumeFault(webgpu.FaultLost) {
		switch d := c.draw.(type) {
		case testDeviceDestroyer:
			if err := d.DestroyForTest(); err != nil {
				return webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: injected device loss failed: %w", err))
			}
		case testDeviceLoser:
			d.LoseDevice()
		default:
			return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost (injected fault)"))
		}
		if err := c.fault(); err != nil {
			return webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		// Ensure DestroyForTest surfaces immediately on backends that report
		// loss on the next device call (such as queue write or encoder).
		if c.draw.DeviceLost() {
			return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost (injected fault)"))
		}
		if err := c.prepare(sc, raster, s.width, s.height, s.format, s.colorSpace); err != nil {
			return webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		if err := c.fault(); err != nil {
			return webgpu.ForceStage(webgpu.StageDeviceLost, err)
		}
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost (injected fault)"))
	}
	if s.recovery.reconfigurePending {
		if err := s.configure(s.width, s.height, nextValid); err != nil {
			return err
		}
	}
	var prepareErr error
	traceRenderPhase(timing, "prepare", func() { prepareErr = c.prepare(sc, raster, s.width, s.height, s.format, s.colorSpace) })
	if prepareErr != nil {
		return c.stageSurfaceErr(prepareErr)
	}
	submitted := false
	defer func() {
		if !submitted {
			c.flushWrites()
		}
	}()
	// Outdated/lost surfaces are recovered and retried once within this call.
	for attempt := 0; ; attempt++ {
		if nextValid != nil && !nextValid() {
			return ErrRevoked
		}
		// Re-check device fault/loss immediately before CurrentTexture:
		// wgpu-native v29.0.1.1 routes DeviceLost in wgpuSurfaceGetCurrentTexture
		// through handle_error_fatal (aborting the process), so refuse to
		// enter native acquisition once device failure/loss is observed.
		if err := c.fault(); err != nil {
			return c.stageSurfaceErr(err)
		}
		if c.draw.DeviceLost() {
			return webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost before surface acquisition"))
		}
		presGuard.prepareAcquire()
		texture, status := s.currentTexture(timing)
		action, err := s.recovery.onAcquire(status)
		if action != actionPresent {
			presGuard.cancelIfPrepared()
			if texture != 0 {
				c.draw.ReleaseTexture(texture)
				texture = 0
			}
		}
		if err != nil {
			return c.stageSurfaceErr(err)
		}
		switch action {
		case actionPresent:
			if texture == 0 {
				return c.stageSurfaceErr(fmt.Errorf("gpu: surface status %d without texture", status))
			}
			return s.presentFrameChecked(texture, status, sc, timing, nextPresent, nextValid, &submitted)
		case actionSkip:
			if status == webgpu.SurfaceStatusOccluded {
				return ErrOccluded
			}
			return ErrSkipped
		case actionReconfigure:
			err = s.configure(s.width, s.height, nextValid)
		case actionRecreate:
			if nextValid != nil && !nextValid() {
				return ErrRevoked
			}
			err = s.recreate(nextValid)
		}
		if err != nil {
			return err
		}
		if attempt > 0 {
			return ErrSkipped
		}
	}
}

// abandonedMsg describes an abandoned Surface.
const abandonedMsg = "gpu: surface abandoned after a failed present"

// present renders into an acquired texture and presents it, in the order
// fixed by the regression spec: check fault, create view, render, check
// fault, present, release, check fault. The texture is released, or
// abandoned with the surface when releasing it would abort the process.
func (s *Surface) present(texture webgpu.Texture, sc *scene.Scene, timing *RenderTiming) error {
	return s.presentFrame(texture, sc, timing, nil)
}

func (s *Surface) presentFrame(texture webgpu.Texture, sc *scene.Scene, timing *RenderTiming, nextPresent platform.PresentationFrame) error {
	var submitted bool
	return s.presentFrameChecked(texture, webgpu.SurfaceStatusOptimal, sc, timing, nextPresent, nil, &submitted)
}

func (s *Surface) presentFrameChecked(texture webgpu.Texture, acquireStatus webgpu.SurfaceStatus, sc *scene.Scene, timing *RenderTiming, nextPresent platform.PresentationFrame, nextValid func() bool, submitted *bool) (retErr error) {
	c := s.c
	var view webgpu.TextureView
	release := func() {
		if view != 0 {
			c.draw.ReleaseTextureView(view)
			view = 0
		}
		if texture != 0 {
			c.draw.ReleaseTexture(texture)
			texture = 0
		}
	}
	defer func() {
		// Releasing a texture that was not presented discards it, which
		// wgpu-native turns into a process abort on a lost device.
		if texture != 0 && c.draw.DeviceLost() {
			s.markAbandoned("device lost with acquired texture")
			texture = 0
			if retErr == nil || errors.Is(retErr, ErrSkipped) {
				retErr = webgpu.ForceStage(webgpu.StageDeviceLost, c.faultOr("gpu: device lost with acquired texture"))
			} else {
				retErr = webgpu.ForceStage(webgpu.StageDeviceLost, retErr)
			}
		}
		release()
	}()
	if nextValid != nil && !nextValid() {
		return ErrRevoked
	}
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	view = c.draw.CreateTextureView(texture)
	if view == 0 {
		return c.stageSurfaceErr(c.faultOr("gpu: surface texture view creation failed"))
	}
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		return c.stageSurfaceErr(c.faultOr("gpu: command encoder creation failed"))
	}
	var err error
	traceRenderPhase(timing, "encode", func() { err = c.encode(enc, view, s.format, s.width, s.height, sc) })
	if err == nil {
		s.c.enterWatch(CallSubmit)
		traceRenderPhase(timing, "submit", func() { err = c.submit(enc) })
		s.c.leaveWatch()
	}
	c.draw.ReleaseCommandEncoder(enc)
	if err != nil {
		return c.stageSurfaceErr(err)
	}
	if submitted != nil {
		*submitted = true
	}
	if err := c.fault(); err != nil {
		return c.stageSurfaceErr(err)
	}
	if nextValid != nil && !nextValid() {
		return ErrRevoked
	}
	listener := nextPresent
	if listener == nil {
		listener = s.target.Presentation
	}
	if listener != nil {
		listener.BeforePresent()
	}
	if webgpu.ConsumeFault(webgpu.FaultPresent) {
		return webgpu.WrapStage(webgpu.StageSurface, errors.New("gpu: surface present failed (injected fault)"))
	}
	status := s.presentSurface(timing)
	switch status {
	case webgpu.SurfaceStatusOptimal, webgpu.SurfaceStatusSuboptimal:
		s.markPresentationPresented()
		release()
		if err := c.fault(); err != nil {
			return c.stageSurfaceErr(err)
		}
		_ = s.recovery.onPresent(acquireStatus, status)
		return nil
	case webgpu.SurfaceStatusOccluded, webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOutdated:
		if err := c.fault(); err != nil {
			return c.stageSurfaceErr(err)
		}
		if err := s.recovery.onPresent(acquireStatus, status); err != nil {
			return c.stageSurfaceErr(err)
		}
		if status == webgpu.SurfaceStatusOccluded {
			return ErrOccluded
		}
		return ErrSkipped
	default:
		// Lost, Error, or unknown status: wgpu-native fails a present only when
		// the texture can no longer be discarded safely either.
		s.markAbandoned(fmt.Sprintf("present failed (status %d)", status))
		texture = 0
		return s.abandonedErr(fmt.Sprintf("gpu: surface present failed (status %d)", status))
	}
}

// Abandon marks the surface abandoned without touching c.surfaces or releasing
// native handles, allowing bounded UI timeouts to claim atomic ownership safely.
func (s *Surface) Abandon() {
	s.markAbandoned("external abandon")
}

// Close releases the surface. It is idempotent and must run on the
// Context's owning render thread.
func (s *Surface) Close() {
	if s == nil {
		return
	}
	if c := s.c; c != nil {
		delete(c.surfaces, s)
	}
	s.mu.Lock()
	if s.ownership != surfaceLive {
		s.mu.Unlock()
		return
	}
	s.ownership = surfaceClosed
	h := s.handle
	s.handle = 0
	s.mu.Unlock()
	c := s.c
	if s.configured {
		if h != 0 {
			c.surface.UnconfigureSurface(h)
		}
		s.configured = false
	}
	if h != 0 {
		c.surface.ReleaseSurface(h)
	}
}

// surfaceAction is the decision for one wgpuSurfaceGetCurrentTexture status.
type surfaceAction uint8

const (
	actionPresent     surfaceAction = iota // render and present
	actionSkip                             // present nothing; retry on a later frame
	actionReconfigure                      // reconfigure, then acquire again
	actionRecreate                         // recreate the surface, then acquire again
)

// maxSurfaceFailures is the number of consecutive outdated/lost acquisitions
// or outdated presents that are recovered before Render reports an error.
const maxSurfaceFailures = 3

// surfaceRecovery is the two-phase surface status state machine across
// CurrentTexture (onAcquire) and Present (onPresent):
//
//   - failures resets only when a frame actually presents (Optimal or
//     Suboptimal) or when Configure changes size / unconfigures (<= 0).
//   - suboptimalSeen resets on double-Optimal (acquire == Optimal &&
//     present == Optimal), hard recovery (Outdated/Lost), or Configure reset.
//   - reconfigurePending defers Suboptimal/Outdated reconfiguration to the
//     start of the next Render call (before prepare), allowing a resize
//     Configure to absorb it without redundant rebuilds.
type surfaceRecovery struct {
	failures           int
	suboptimalSeen     bool
	reconfigurePending bool
}

func (r *surfaceRecovery) onAcquire(status webgpu.SurfaceStatus) (surfaceAction, error) {
	switch status {
	case webgpu.SurfaceStatusOptimal:
		return actionPresent, nil
	case webgpu.SurfaceStatusSuboptimal:
		if !r.suboptimalSeen {
			r.suboptimalSeen = true
			r.reconfigurePending = true
		}
		return actionPresent, nil
	case webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOccluded:
		return actionSkip, nil
	case webgpu.SurfaceStatusOutdated, webgpu.SurfaceStatusLost:
		r.suboptimalSeen = false
		r.reconfigurePending = false
		r.failures++
		if r.failures > maxSurfaceFailures {
			return actionSkip, fmt.Errorf("gpu: surface still unusable after %d recoveries (status %d)", r.failures-1, status)
		}
		if status == webgpu.SurfaceStatusOutdated {
			return actionReconfigure, nil
		}
		return actionRecreate, nil
	}
	return actionSkip, fmt.Errorf("gpu: surface acquisition failed (status %d)", status)
}

func (r *surfaceRecovery) onPresent(acquireStatus, presentStatus webgpu.SurfaceStatus) error {
	switch presentStatus {
	case webgpu.SurfaceStatusOptimal:
		r.failures = 0
		if acquireStatus == webgpu.SurfaceStatusOptimal {
			r.suboptimalSeen = false
		}
		return nil
	case webgpu.SurfaceStatusSuboptimal:
		r.failures = 0
		if acquireStatus != webgpu.SurfaceStatusSuboptimal && !r.suboptimalSeen {
			r.suboptimalSeen = true
			r.reconfigurePending = true
		}
		return nil
	case webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOccluded:
		return nil
	case webgpu.SurfaceStatusOutdated:
		r.suboptimalSeen = false
		r.failures++
		if r.failures > maxSurfaceFailures {
			r.reconfigurePending = false
			return fmt.Errorf("gpu: surface still unusable after %d recoveries (status %d)", r.failures-1, presentStatus)
		}
		r.reconfigurePending = true
		return nil
	default:
		return fmt.Errorf("gpu: surface present failed (status %d)", presentStatus)
	}
}
