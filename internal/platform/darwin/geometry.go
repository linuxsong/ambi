package darwin

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// macMaxContentExtent matches AppKit's FLT_MAX default bound on NSWindow
// contentMaxSize so constraining one axis never locks the unconstrained axis.
const macMaxContentExtent = float64(math.MaxFloat32)

type darwinGeometryPhase uint8

const (
	phaseIdle darwinGeometryPhase = iota
	phaseEnteringFullScreen
	phaseFullScreen
	phaseExitingFullScreen
	phaseRestoringAfterExit
)

// darwinFirstShowScope tracks an in-flight first-show Activate sequence so
// Hide or reentrant teardown can invalidate it independently of the
// persistent full-screen geometry phase.
type darwinFirstShowScope struct {
	seq    uint64
	active uint64
}

func (s *darwinFirstShowScope) begin() uint64 {
	s.seq++
	s.active = s.seq
	return s.active
}

func (s *darwinFirstShowScope) end(token uint64) {
	if token != 0 && s.active == token {
		s.active = 0
	}
}

func (s *darwinFirstShowScope) cancel() {
	s.active = 0
}

func (s *darwinFirstShowScope) isActive() bool {
	return s.active != 0
}

func (s *darwinFirstShowScope) matches(token uint64) bool {
	return token != 0 && s.active == token
}

type pendingWindowAction uint8

const (
	pendingNone pendingWindowAction = iota
	pendingMaximize
	pendingUnmaximize
	pendingEnterFullScreen
	pendingExitFullScreen
	pendingHide
)

type optionalRect struct {
	rect  nsRect
	valid bool
}

type directionalZoomMode uint8

const (
	zoomModeNone directionalZoomMode = iota
	zoomModeNative
	zoomModeDirectFrame
	zoomModeInPlace
)

func (p darwinGeometryPhase) isFullScreenTransition() bool {
	return p == phaseEnteringFullScreen || p == phaseExitingFullScreen || p == phaseRestoringAfterExit
}

func isFinitePos32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v > 0
}

// macNormalizeInitialWindowGeometry normalizes size limits and clamps the
// initial logical content size.
func macNormalizeInitialWindowGeometry(opts platform.WindowOptions) (w, h, minW, minH, maxW, maxH float32) {
	minW, minH, maxW, maxH = platform.NormalizeSizeLimits(opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight)
	w, h = opts.Width, opts.Height
	if !isFinitePos32(w) {
		w = 800
	}
	if !isFinitePos32(h) {
		h = 600
	}
	w, h = platform.ClampContentSize(w, h, minW, minH, maxW, maxH)
	return w, h, minW, minH, maxW, maxH
}

// macNormalizeInitialState filters an initial WindowState to the states AppKit
// can enter for the window's kind and resizability.
func macNormalizeInitialState(opts platform.WindowOptions) platform.WindowState {
	if opts.Kind == platform.WindowKindDialog || opts.Kind == platform.WindowKindUtility || !opts.Resizable {
		return platform.WindowStateNormal
	}
	switch opts.State {
	case platform.WindowStateMaximized, platform.WindowStateFullScreen:
		return opts.State
	default:
		return platform.WindowStateNormal
	}
}

// macContentMaxSize returns the coupled NSWindow contentMaxSize values and
// whether any axis has an active maximum constraint.
func macContentMaxSize(maxW, maxH float64) (w, h float64, constrained bool) {
	if maxW <= 0 && maxH <= 0 {
		return macMaxContentExtent, macMaxContentExtent, false
	}
	w, h = macMaxContentExtent, macMaxContentExtent
	if maxW > 0 {
		w = maxW
	}
	if maxH > 0 {
		h = maxH
	}
	return w, h, true
}

// macFrameKeepingTopLeft computes an AppKit window frame (bottom-left screen
// origin, Y upward) for targetFrameSize while preserving the visual top-left
// corner of currentFrame.
func macFrameKeepingTopLeft(currentFrame nsRect, targetFrameSize nsSize) nsRect {
	topY := currentFrame.Origin.Y + currentFrame.Size.H
	return nsRect{
		Origin: nsPoint{
			X: currentFrame.Origin.X,
			Y: topY - targetFrameSize.H,
		},
		Size: targetFrameSize,
	}
}

// macClampedZoomFrame computes the target frame for standard maximize sizing,
// keeping the visual top-left corner fixed when smaller than visibleFrame and
// clamping inside visibleFrame bounds.
func macClampedZoomFrame(curFrame, visibleFrame nsRect, targetSize nsSize) nsRect {
	w := min(targetSize.W, visibleFrame.Size.W)
	h := min(targetSize.H, visibleFrame.Size.H)
	r := macFrameKeepingTopLeft(curFrame, nsSize{W: w, H: h})
	r.Origin.X = max(visibleFrame.Origin.X, min(r.Origin.X, visibleFrame.Origin.X+visibleFrame.Size.W-r.Size.W))
	r.Origin.Y = max(visibleFrame.Origin.Y, min(r.Origin.Y, visibleFrame.Origin.Y+visibleFrame.Size.H-r.Size.H))
	return r
}

// macCenterFrameOverParent centers a child outer frame over parentFrame in
// AppKit screen coordinates (bottom-left origin, Y upward) and clamps the
// result within workArea when workArea is non-empty.
func macCenterFrameOverParent(parentFrame nsRect, childSize nsSize, workArea nsRect) nsRect {
	x := math.Round(parentFrame.Origin.X + (parentFrame.Size.W-childSize.W)/2)
	y := math.Round(parentFrame.Origin.Y + (parentFrame.Size.H-childSize.H)/2)
	if workArea.Size.W > 0 && workArea.Size.H > 0 {
		if childSize.W <= workArea.Size.W {
			x = max(workArea.Origin.X, min(x, workArea.Origin.X+workArea.Size.W-childSize.W))
		} else {
			x = workArea.Origin.X
		}
		if childSize.H <= workArea.Size.H {
			y = max(workArea.Origin.Y, min(y, workArea.Origin.Y+workArea.Size.H-childSize.H))
		} else {
			y = workArea.Origin.Y
		}
	}
	return nsRect{
		Origin: nsPoint{X: x, Y: y},
		Size:   childSize,
	}
}

func macSizesApproxEqual(a, b nsSize) bool {
	return math.Abs(a.W-b.W) <= 1 && math.Abs(a.H-b.H) <= 1
}

func macRectsApproxEqual(a, b nsRect) bool {
	return math.Abs(a.Origin.X-b.Origin.X) <= 1 &&
		math.Abs(a.Origin.Y-b.Origin.Y) <= 1 &&
		macSizesApproxEqual(a.Size, b.Size)
}

func macLiveResizeChangedSize(start, current nsSize) bool {
	return math.Abs(start.W-current.W) > 0.5 || math.Abs(start.H-current.H) > 0.5
}

// macPlanDirectionalMaximize decides how a directional maximize/restore entry
// should transition the window without blindly toggling NSWindow.zoom:.
func macPlanDirectionalMaximize(wantMax, nativeZoomed, hidden bool, curFrame, stdFrame nsRect, restoreFrame optionalRect) (mode directionalZoomMode, targetFrame nsRect, nextRestore optionalRect) {
	if wantMax {
		if restoreFrame.valid {
			return zoomModeNone, nsRect{}, restoreFrame
		}
		next := optionalRect{rect: curFrame, valid: true}
		sameStdSize := macSizesApproxEqual(stdFrame.Size, curFrame.Size)
		if !hidden && !nativeZoomed && !sameStdSize {
			return zoomModeNative, stdFrame, next
		}
		if sameStdSize && macRectsApproxEqual(curFrame, stdFrame) {
			return zoomModeInPlace, curFrame, next
		}
		return zoomModeDirectFrame, stdFrame, next
	}
	if !restoreFrame.valid {
		return zoomModeNone, nsRect{}, optionalRect{}
	}
	target := restoreFrame.rect
	if !hidden && nativeZoomed && !macSizesApproxEqual(target.Size, curFrame.Size) {
		return zoomModeNative, target, optionalRect{}
	}
	if macRectsApproxEqual(curFrame, target) {
		return zoomModeInPlace, target, optionalRect{}
	}
	return zoomModeDirectFrame, target, optionalRect{}
}

// macCheckNativeZoomDirection validates AppKit's proposed windowShouldZoom:toFrame:
// rectangle against the directional target while a programmatic zoom is in flight.
func macCheckNativeZoomDirection(wantMax bool, curFrame, proposedFrame, expectedTarget nsRect) bool {
	if wantMax {
		return macSizesApproxEqual(proposedFrame.Size, expectedTarget.Size) &&
			!macSizesApproxEqual(proposedFrame.Size, curFrame.Size)
	}
	return macRectsApproxEqual(proposedFrame, expectedTarget)
}

// macStateFromPhase resolves mutually exclusive WindowState in precedence order:
// Minimized > FullScreen > Maximized > Normal (ADR-066 §4.4, D2565).
// Native NSWindow.isZoomed is never used as the source of truth.
func macStateFromPhase(miniaturized bool, phase darwinGeometryPhase, hasRestore bool) platform.WindowState {
	switch {
	case miniaturized:
		return platform.WindowStateMinimized
	case phase == phaseFullScreen || phase == phaseExitingFullScreen || phase == phaseRestoringAfterExit:
		return platform.WindowStateFullScreen
	case hasRestore:
		return platform.WindowStateMaximized
	default:
		return platform.WindowStateNormal
	}
}

// macShouldExitAfterDidEnter checks the live pendingAction after entering full
// screen to decide whether an exit must follow immediately, consuming one-shot
// pendingExitFullScreen while preserving Hide or post-exit Maximize/Unmaximize.
func macShouldExitAfterDidEnter(pending pendingWindowAction) (exitNow bool, nextPending pendingWindowAction) {
	switch pending {
	case pendingHide:
		return true, pendingHide
	case pendingExitFullScreen:
		return true, pendingNone
	case pendingMaximize, pendingUnmaximize:
		return true, pending
	default:
		return false, pendingNone
	}
}

func appKitRectToTopLeft(r nsRect, primaryHeight float64) platform.Rect {
	return platform.Rect{
		X: float32(r.Origin.X),
		Y: float32(primaryHeight - (r.Origin.Y + r.Size.H)),
		W: float32(r.Size.W),
		H: float32(r.Size.H),
	}
}

func topLeftRectToAppKit(r platform.Rect, primaryHeight float64) nsRect {
	return nsRect{
		Origin: nsPoint{
			X: float64(r.X),
			Y: primaryHeight - (float64(r.Y) + float64(r.H)),
		},
		Size: nsSize{
			W: float64(r.W),
			H: float64(r.H),
		},
	}
}

func appKitPointToTopLeft(pt nsPoint, primaryHeight float64) (float32, float32) {
	return float32(pt.X), float32(primaryHeight - pt.Y)
}

const macPlacementTag = "darwin:v1"

type macSavedPlacement struct {
	X, Y, W, H    float32
	DisplayID     string
	DisplayBounds platform.Rect
}

func isFiniteFloat32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func formatMacFloat32(v float32) string {
	return strconv.FormatFloat(float64(v), 'g', -1, 32)
}

func parseMacFloat32(s string) (float32, bool) {
	f, err := strconv.ParseFloat(s, 32)
	if err != nil {
		return 0, false
	}
	v := float32(f)
	if !isFiniteFloat32(v) {
		return 0, false
	}
	return v, true
}

func macSavedPlacementValid(p macSavedPlacement) bool {
	return isFiniteFloat32(p.X) && isFiniteFloat32(p.Y) &&
		isFinitePos32(p.W) && isFinitePos32(p.H) &&
		isFiniteFloat32(p.DisplayBounds.X) && isFiniteFloat32(p.DisplayBounds.Y) &&
		isFinitePos32(p.DisplayBounds.W) && isFinitePos32(p.DisplayBounds.H)
}

func encodeMacPlacement(p macSavedPlacement) string {
	if !macSavedPlacementValid(p) {
		return ""
	}
	var b strings.Builder
	b.Grow(96 + len(p.DisplayID)*4/3)
	b.WriteString(macPlacementTag)
	b.WriteString(" x=")
	b.WriteString(formatMacFloat32(p.X))
	b.WriteString(" y=")
	b.WriteString(formatMacFloat32(p.Y))
	b.WriteString(" w=")
	b.WriteString(formatMacFloat32(p.W))
	b.WriteString(" h=")
	b.WriteString(formatMacFloat32(p.H))
	if p.DisplayID != "" {
		b.WriteString(" did=")
		b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(p.DisplayID)))
	}
	b.WriteString(" dx=")
	b.WriteString(formatMacFloat32(p.DisplayBounds.X))
	b.WriteString(" dy=")
	b.WriteString(formatMacFloat32(p.DisplayBounds.Y))
	b.WriteString(" dw=")
	b.WriteString(formatMacFloat32(p.DisplayBounds.W))
	b.WriteString(" dh=")
	b.WriteString(formatMacFloat32(p.DisplayBounds.H))
	return b.String()
}

func decodeMacPlacement(s string) (macSavedPlacement, bool) {
	fields := strings.Fields(s)
	if len(fields) < 9 || fields[0] != macPlacementTag {
		return macSavedPlacement{}, false
	}
	var out macSavedPlacement
	var seen uint8
	const (
		bitX = 1 << iota
		bitY
		bitW
		bitH
		bitDX
		bitDY
		bitDW
		bitDH
	)
	for _, tok := range fields[1:] {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" || v == "" {
			return macSavedPlacement{}, false
		}
		switch k {
		case "x":
			f, ok := parseMacFloat32(v)
			if !ok {
				return macSavedPlacement{}, false
			}
			out.X = f
			seen |= bitX
		case "y":
			f, ok := parseMacFloat32(v)
			if !ok {
				return macSavedPlacement{}, false
			}
			out.Y = f
			seen |= bitY
		case "w":
			f, ok := parseMacFloat32(v)
			if !ok || f <= 0 {
				return macSavedPlacement{}, false
			}
			out.W = f
			seen |= bitW
		case "h":
			f, ok := parseMacFloat32(v)
			if !ok || f <= 0 {
				return macSavedPlacement{}, false
			}
			out.H = f
			seen |= bitH
		case "did":
			raw, err := base64.RawURLEncoding.DecodeString(v)
			if err != nil {
				return macSavedPlacement{}, false
			}
			out.DisplayID = string(raw)
		case "dx":
			f, ok := parseMacFloat32(v)
			if !ok {
				return macSavedPlacement{}, false
			}
			out.DisplayBounds.X = f
			seen |= bitDX
		case "dy":
			f, ok := parseMacFloat32(v)
			if !ok {
				return macSavedPlacement{}, false
			}
			out.DisplayBounds.Y = f
			seen |= bitDY
		case "dw":
			f, ok := parseMacFloat32(v)
			if !ok || f <= 0 {
				return macSavedPlacement{}, false
			}
			out.DisplayBounds.W = f
			seen |= bitDW
		case "dh":
			f, ok := parseMacFloat32(v)
			if !ok || f <= 0 {
				return macSavedPlacement{}, false
			}
			out.DisplayBounds.H = f
			seen |= bitDH
		}
	}
	if seen != (bitX | bitY | bitW | bitH | bitDX | bitDY | bitDW | bitDH) {
		return macSavedPlacement{}, false
	}
	return out, true
}

func macFrameInsets(outer, content nsRect) platform.FrameInsets {
	clampInset := func(v float64) float32 {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0
		}
		return float32(v)
	}
	return platform.FrameInsets{
		Left:   clampInset(content.Origin.X - outer.Origin.X),
		Bottom: clampInset(content.Origin.Y - outer.Origin.Y),
		Right:  clampInset((outer.Origin.X + outer.Size.W) - (content.Origin.X + content.Size.W)),
		Top:    clampInset((outer.Origin.Y + outer.Size.H) - (content.Origin.Y + content.Size.H)),
	}
}

func macResolveRestorePlacement(
	savedStr string,
	cw, ch, minW, minH, maxW, maxH float32,
	insets platform.FrameInsets,
	displays []platform.DisplayInfo,
) platform.ClampedPlacement {
	req := platform.SavedPlacement{
		ContentWidth:  cw,
		ContentHeight: ch,
		MinWidth:      minW,
		MinHeight:     minH,
		MaxWidth:      maxW,
		MaxHeight:     maxH,
		Frame:         insets,
	}
	if saved, ok := decodeMacPlacement(savedStr); ok {
		req.HasPosition = true
		req.X = saved.X
		req.Y = saved.Y
		req.DisplayID = saved.DisplayID
		req.DisplayBounds = saved.DisplayBounds
	}
	clamped := platform.ClampPlacement(req, displays)
	if clamped.ContentWidth < 1 || clamped.ContentHeight < 1 {
		clamped.HasPosition = false
	}
	return clamped
}

func macPickScreenIndex(outer platform.Rect, displays []platform.DisplayInfo, fallbackPrimary bool) int {
	return platform.PickDisplayForRect(outer, displays, fallbackPrimary)
}

func macResolveRefreshPlacementValue(
	outer platform.Rect,
	fromLiveNormal bool,
	prev macSavedPlacement,
	hasPrev bool,
	preferredIdx int,
	displays []platform.DisplayInfo,
) (macSavedPlacement, bool) {
	if !fromLiveNormal && hasPrev && macSavedPlacementValid(prev) {
		return prev, true
	}
	if len(displays) == 0 {
		return macSavedPlacement{}, false
	}
	idx := preferredIdx
	if idx < 0 || idx >= len(displays) {
		idx = macPickScreenIndex(outer, displays, fromLiveNormal)
	}
	if idx < 0 || idx >= len(displays) {
		return macSavedPlacement{}, false
	}
	next := macSavedPlacement{
		X: outer.X, Y: outer.Y, W: outer.W, H: outer.H,
		DisplayID: displays[idx].ID, DisplayBounds: displays[idx].Bounds,
	}
	if !macSavedPlacementValid(next) {
		return macSavedPlacement{}, false
	}
	return next, true
}

func macResolveRefreshPlacement(
	outer platform.Rect,
	fromLiveNormal bool,
	prevSaved string,
	preferredIdx int,
	displays []platform.DisplayInfo,
) string {
	prev, hasPrev := decodeMacPlacement(prevSaved)
	next, ok := macResolveRefreshPlacementValue(outer, fromLiveNormal, prev, hasPrev, preferredIdx, displays)
	if !ok {
		return ""
	}
	return encodeMacPlacement(next)
}

func resolveMacDisplayColorCapabilities(canP3 bool, potentialHeadroom, currentHeadroom float64) (gamut platform.ColorGamut, hdr bool, headroom float32) {
	potentialHeadroom = sanitizeMacDisplayHeadroom(potentialHeadroom)
	currentHeadroom = sanitizeMacDisplayHeadroom(currentHeadroom)
	gamut = platform.ColorGamutSRGB
	if canP3 {
		gamut = platform.ColorGamutDisplayP3
	}
	hdr = potentialHeadroom > 1 || currentHeadroom > 1
	return gamut, hdr, float32(currentHeadroom)
}

func sanitizeMacDisplayHeadroom(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 1 || value > math.MaxFloat32 {
		return 1
	}
	return value
}
