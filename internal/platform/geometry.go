package platform

// WindowState is the presentation state of a window. The values match
// ui.WindowState.
type WindowState uint8

const (
	WindowStateNormal WindowState = iota
	WindowStateMaximized
	WindowStateFullScreen
	WindowStateMinimized
)

// GeometryWindow is optionally implemented by a Window that reports and
// updates logical content size, presentation state and opaque placement.
type GeometryWindow interface {
	// SetSize requests a new logical content size while Normal, keeping
	// the top-left corner fixed.
	SetSize(width, height float32)
	// NormalSize returns the logical content size to restore when returning
	// to WindowStateNormal.
	NormalSize() (width, height float32)
	// State returns the platform's last reported presentation state.
	State() WindowState
	// SetMaximized asks the window system to maximize or restore the window.
	SetMaximized(maximized bool)
	// SetFullScreen asks the window system to enter or leave full screen.
	SetFullScreen(fullScreen bool)
	// Placement returns an opaque backend-tagged placement string for
	// restoring the window position and display, or "" when unavailable.
	Placement() string
}

// SizeLimitsWindow is optionally implemented by native OS Window backends (M1.7+)
// that allow updating content min/max size constraints after window creation.
//
// Native backend transaction contract (applies ONLY to M1.7+ native OS adapters
// that own a platform restore transaction; headless windows do NOT implement this
// interface and core's windowMeta NEVER caches a normal size):
//  1. Normalize limits via NormalizeSizeLimits.
//  2. Update OS window size constraints.
//  3. If State() == WindowStateNormal, clamp the current content size immediately;
//     otherwise clamp the platform's own saved restore normal size.
//  4. Emit Handler.Resized only when actual content dimensions changed.
//
// Mobile, Web, and Headless backends omit this interface.
type SizeLimitsWindow interface {
	SetSizeLimits(minW, minH, maxW, maxH float32)
}

// FrameInsets describes the native window border and title bar extents around
// the content area in the same coordinate units as DisplayInfo.WorkArea.
type FrameInsets struct {
	Left, Top, Right, Bottom float32
}

// ColorGamut identifies the widest color gamut a display can represent.
type ColorGamut uint8

const (
	ColorGamutSRGB ColorGamut = iota
	ColorGamutDisplayP3
	ColorGamutRec2020
)

// String returns the stable display color-gamut name.
func (g ColorGamut) String() string {
	switch g {
	case ColorGamutSRGB:
		return "srgb"
	case ColorGamutDisplayP3:
		return "display-p3"
	case ColorGamutRec2020:
		return "rec2020"
	default:
		return "unknown"
	}
}

// DisplayInfo describes one connected physical or virtual display, shared by
// placement restoration (ADR-066) and display topology reporting (ADR-086).
type DisplayInfo struct {
	// ID is a platform-stable identifier for this display during the session
	// (macOS CGDirectDisplayID or display UUID, Windows monitor/device ID,
	// X11 RandR output name, Wayland wl_output name).
	ID string
	// Name is a human-readable display name (localized monitor name or
	// connector/model).
	Name string
	// Primary marks the primary display, used as fallback target for size
	// clamping when the saved display is no longer connected (false on Wayland
	// when the compositor does not designate a primary output).
	Primary bool
	// Bounds is the full display rectangle in logical pixels with a top-left
	// origin. When HasBounds is true, X and Y are coordinates in the virtual
	// desktop space; when HasBounds is false (for example Wayland), X and Y
	// are 0 and W/H give the logical size.
	Bounds    Rect
	HasBounds bool
	// WorkArea is the usable rectangle excluding persistent system UI (menu bar,
	// Dock, taskbar, desktop panels) in logical pixels. When HasWorkArea is
	// false, WorkArea equals Bounds and does not provide usable coordinates.
	WorkArea    Rect
	HasWorkArea bool
	// Scale is the display's logical-to-physical pixel ratio (> 0 when known;
	// e.g. 2.0 on Retina).
	Scale float32
	// RefreshRateHz is the display's nominal refresh rate in Hz (0 when unknown).
	RefreshRateHz float32
	// HDR reports whether the display currently supports extended dynamic range
	// output.
	HDR bool
	// ColorGamut is the widest color gamut reported by the display.
	ColorGamut ColorGamut
	// HDRHeadroom is the current maximum EDR color component relative to SDR
	// white. It is finite and at least 1 after normalization.
	HDRHeadroom float32
	// SDRWhiteNits is the reported SDR white luminance, or 0 when unknown.
	SDRWhiteNits float32
}

// DisplayManager is optionally implemented by Platform backends that enumerate
// connected displays and report topology or work-area changes. Backends
// implementing WatchDisplays must invoke changed on the UI thread; passing nil
// stops watching and is idempotent.
type DisplayManager interface {
	Displays() []DisplayInfo
	WatchDisplays(changed func())
}

// WindowDisplay is optionally implemented by Window backends that report the
// canonical ID of the display currently hosting the window, or "" when unknown.
type WindowDisplay interface {
	DisplayID() string
}

// DisplayHandler is optionally implemented by Handler values to receive display
// ownership changes on the UI thread. An empty displayID means unknown.
type DisplayHandler interface {
	DisplayChanged(displayID string)
}

// NormalizeDisplayInfo sanitizes one display descriptor for public topology
// reporting. Empty IDs are rejected because "" is reserved for unknown ownership.
func NormalizeDisplayInfo(d DisplayInfo) (DisplayInfo, bool) {
	if d.ID == "" {
		return DisplayInfo{}, false
	}
	if d.HasBounds && rectFinite(d.Bounds) && !d.Bounds.Empty() {
		d.Bounds = Rect{
			X: d.Bounds.X,
			Y: d.Bounds.Y,
			W: nonNegFinite32(d.Bounds.W),
			H: nonNegFinite32(d.Bounds.H),
		}
	} else {
		d.HasBounds = false
		d.Bounds = Rect{
			W: nonNegFinite32(d.Bounds.W),
			H: nonNegFinite32(d.Bounds.H),
		}
	}
	if d.HasBounds && d.HasWorkArea && rectFinite(d.WorkArea) && !d.WorkArea.Empty() {
		d.WorkArea = Rect{
			X: d.WorkArea.X,
			Y: d.WorkArea.Y,
			W: nonNegFinite32(d.WorkArea.W),
			H: nonNegFinite32(d.WorkArea.H),
		}
	} else {
		d.HasWorkArea = false
		d.WorkArea = d.Bounds
	}
	if !isFinite32(d.Scale) || d.Scale <= 0 {
		d.Scale = 1
	}
	if !isFinite32(d.RefreshRateHz) || d.RefreshRateHz < 0 {
		d.RefreshRateHz = 0
	}
	if d.ColorGamut > ColorGamutRec2020 {
		d.ColorGamut = ColorGamutSRGB
	}
	if !isFinite32(d.HDRHeadroom) || d.HDRHeadroom < 1 {
		d.HDRHeadroom = 1
	}
	if !isFinite32(d.SDRWhiteNits) || d.SDRWhiteNits < 0 {
		d.SDRWhiteNits = 0
	}
	return d, true
}

// NormalizeDisplays sanitizes a display snapshot for public topology reporting,
// dropping empty and duplicate canonical IDs and keeping at most one Primary.
func NormalizeDisplays(raw []DisplayInfo) []DisplayInfo {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]DisplayInfo, 0, len(raw))
	hasPrimary := false
	for _, item := range raw {
		norm, ok := NormalizeDisplayInfo(item)
		if !ok {
			continue
		}
		if _, dup := seen[norm.ID]; dup {
			continue
		}
		seen[norm.ID] = struct{}{}
		if norm.Primary {
			if hasPrimary {
				norm.Primary = false
			} else {
				hasPrimary = true
			}
		}
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SavedPlacement is the platform-neutral restoration input to ClampPlacement.
type SavedPlacement struct {
	// ContentWidth and ContentHeight are the saved normal content dimensions.
	ContentWidth, ContentHeight float32
	// MinWidth, MinHeight, MaxWidth and MaxHeight are content size limits
	// (0 means no limit on that axis).
	MinWidth, MinHeight float32
	MaxWidth, MaxHeight float32
	// HasPosition reports whether X and Y carry a saved outer top-left position.
	HasPosition bool
	X, Y        float32
	// DisplayID and DisplayBounds identify the display the window was saved on.
	DisplayID     string
	DisplayBounds Rect
	// Frame holds the native frame extents around the content area.
	Frame FrameInsets
}

// ClampedPlacement is the validated restoration geometry returned by
// ClampPlacement.
type ClampedPlacement struct {
	// ContentWidth and ContentHeight are the clamped normal content dimensions.
	ContentWidth, ContentHeight float32
	// HasPosition is true when the saved display was matched and X, Y are
	// valid outer top-left coordinates kept completely inside the work area.
	// When false, the platform should leave placement to the window system.
	HasPosition bool
	X, Y        float32
	// DisplayIndex is the matched index in displays, or -1 when unmatched.
	DisplayIndex int
}

// NormalizeSizeLimits sanitizes content size limits: non-finite or negative
// values become 0 (unset), and when both min and max are positive with
// max < min, max is raised to min.
func NormalizeSizeLimits(minW, minH, maxW, maxH float32) (minOutW, minOutH, maxOutW, maxOutH float32) {
	minOutW = nonNegFinite32(minW)
	minOutH = nonNegFinite32(minH)
	maxOutW = nonNegFinite32(maxW)
	maxOutH = nonNegFinite32(maxH)
	if maxOutW > 0 && maxOutW < minOutW {
		maxOutW = minOutW
	}
	if maxOutH > 0 && maxOutH < minOutH {
		maxOutH = minOutH
	}
	return minOutW, minOutH, maxOutW, maxOutH
}

// ClampContentSize clamps a logical content size against normalized min and
// max limits (0 means unset on that side).
func ClampContentSize(w, h, minW, minH, maxW, maxH float32) (float32, float32) {
	minW, minH, maxW, maxH = NormalizeSizeLimits(minW, minH, maxW, maxH)
	w = nonNegFinite32(w)
	h = nonNegFinite32(h)
	if minW > 0 && w < minW {
		w = minW
	}
	if maxW > 0 && w > maxW {
		w = maxW
	}
	if minH > 0 && h < minH {
		h = minH
	}
	if maxH > 0 && h > maxH {
		h = maxH
	}
	return w, h
}

// ClampPlacement validates a saved window size and position against the
// currently connected displays (ADR-066 §4.7):
//
//  1. Content size is clamped to [Min, Max], then to the target display work
//     area minus Frame.
//  2. The original display is matched by DisplayID first, then (when HasBounds
//     is true) by DisplayBounds. When found, the saved position is translated
//     so the outer frame lies completely inside that display's work area. When
//     not found, position is discarded (HasPosition is false) while size
//     clamping falls back to the primary (or first valid) display's work area.
//  3. When displays have no entry with HasWorkArea and a non-empty finite
//     WorkArea (Wayland, Web, mobile), only the [Min, Max] size clamp applies
//     and HasPosition is false.
func ClampPlacement(saved SavedPlacement, displays []DisplayInfo) ClampedPlacement {
	cw, ch := ClampContentSize(
		saved.ContentWidth, saved.ContentHeight,
		saved.MinWidth, saved.MinHeight,
		saved.MaxWidth, saved.MaxHeight,
	)

	matchIdx := matchDisplay(saved.DisplayID, saved.DisplayBounds, displays)

	var work Rect
	hasWork := false
	if matchIdx >= 0 {
		work = displays[matchIdx].WorkArea
		hasWork = true
	} else if fbIdx := fallbackDisplay(displays); fbIdx >= 0 {
		work = displays[fbIdx].WorkArea
		hasWork = true
	}

	fw := float64(nonNegFinite32(saved.Frame.Left)) + float64(nonNegFinite32(saved.Frame.Right))
	fh := float64(nonNegFinite32(saved.Frame.Top)) + float64(nonNegFinite32(saved.Frame.Bottom))

	cw64, ch64 := float64(cw), float64(ch)
	var availW, availH float64
	if hasWork {
		availW = max(0.0, float64(work.W)-fw)
		availH = max(0.0, float64(work.H)-fh)
		cw64 = min(cw64, availW)
		ch64 = min(ch64, availH)
	}

	res := ClampedPlacement{
		ContentWidth:  float32(cw64),
		ContentHeight: float32(ch64),
		DisplayIndex:  matchIdx,
	}
	if matchIdx >= 0 && saved.HasPosition && isFinite32(saved.X) && isFinite32(saved.Y) &&
		(!hasWork || (availW > 0 && availH > 0)) {
		outerW, outerH := cw64+fw, ch64+fh
		x, y := float64(saved.X), float64(saved.Y)
		wx, wy, ww, wh := float64(work.X), float64(work.Y), float64(work.W), float64(work.H)
		if x+outerW > wx+ww {
			x = wx + ww - outerW
		}
		if x < wx {
			x = wx
		}
		if y+outerH > wy+wh {
			y = wy + wh - outerH
		}
		if y < wy {
			y = wy
		}
		res.HasPosition = true
		res.X = float32(x)
		res.Y = float32(y)
	}
	return res
}

// ClampMinToWorkArea constrains non-zero minimum sizes so they do not exceed
// work minus frame insets (at least 1 px on each axis when clamped).
func ClampMinToWorkArea(minW, minH float32, work Rect, hasWork bool, insets FrameInsets) (float32, float32) {
	minW, minH = nonNegFinite32(minW), nonNegFinite32(minH)
	if !hasWork || !rectFinite(work) || work.Empty() {
		return minW, minH
	}
	availW := max(float32(1), work.W-nonNegFinite32(insets.Left)-nonNegFinite32(insets.Right))
	availH := max(float32(1), work.H-nonNegFinite32(insets.Top)-nonNegFinite32(insets.Bottom))
	return min(minW, availW), min(minH, availH)
}

// PickDisplayForRect selects the display covering outer's center or largest
// overlap using half-open [X, X+W) x [Y, Y+H) bounds and a deterministic
// tie-break (center containment, overlap area, Primary, canonical ID, index).
// When no display intersects outer, it returns the primary or first display
// if fallbackPrimary is true, or -1 otherwise.
func PickDisplayForRect(outer Rect, displays []DisplayInfo, fallbackPrimary bool) int {
	if len(displays) == 0 {
		return -1
	}
	if rectFinite(outer) && !outer.Empty() {
		if idx := pickIntersectingDisplay(outer, displays); idx >= 0 {
			return idx
		}
	}
	if !fallbackPrimary {
		return -1
	}
	for i, d := range displays {
		if d.Primary {
			return i
		}
	}
	return 0
}

type displayCandidate struct {
	idx            int
	containsCenter bool
	area           float64
	primary        bool
	id             string
}

func pickIntersectingDisplay(outer Rect, displays []DisplayInfo) int {
	cx := float64(outer.X) + float64(outer.W)/2
	cy := float64(outer.Y) + float64(outer.H)/2
	best := displayCandidate{idx: -1}
	for i, d := range displays {
		cand, ok := evalDisplayCandidate(outer, cx, cy, i, d)
		if !ok {
			continue
		}
		if best.idx < 0 || betterDisplayCandidate(cand, best) {
			best = cand
		}
	}
	return best.idx
}

func evalDisplayCandidate(outer Rect, cx, cy float64, idx int, d DisplayInfo) (displayCandidate, bool) {
	b := d.Bounds
	if !d.HasBounds || !rectFinite(b) || b.Empty() {
		return displayCandidate{}, false
	}
	bx, by, bw, bh := float64(b.X), float64(b.Y), float64(b.W), float64(b.H)
	contains := cx >= bx && cx < bx+bw && cy >= by && cy < by+bh
	x0 := max(float64(outer.X), bx)
	y0 := max(float64(outer.Y), by)
	x1 := min(float64(outer.X)+float64(outer.W), bx+bw)
	y1 := min(float64(outer.Y)+float64(outer.H), by+bh)
	var area float64
	if x1 > x0 && y1 > y0 {
		area = (x1 - x0) * (y1 - y0)
	}
	if !contains && area <= 0 {
		return displayCandidate{}, false
	}
	return displayCandidate{
		idx:            idx,
		containsCenter: contains,
		area:           area,
		primary:        d.Primary,
		id:             d.ID,
	}, true
}

func betterDisplayCandidate(a, b displayCandidate) bool {
	if a.containsCenter != b.containsCenter {
		return a.containsCenter
	}
	if a.area != b.area {
		return a.area > b.area
	}
	if a.primary != b.primary {
		return a.primary
	}
	if a.id != b.id {
		if a.id == "" || b.id == "" {
			return a.id != ""
		}
		return a.id < b.id
	}
	return a.idx < b.idx
}

func matchDisplay(id string, bounds Rect, displays []DisplayInfo) int {
	if id != "" {
		for i, d := range displays {
			if d.ID == id && !d.Bounds.Empty() && usableWorkArea(d) {
				return i
			}
		}
	}
	if rectFinite(bounds) && !bounds.Empty() {
		for i, d := range displays {
			if d.HasBounds && !d.Bounds.Empty() && usableWorkArea(d) && rectApproxEqual(d.Bounds, bounds) {
				return i
			}
		}
	}
	return -1
}

func fallbackDisplay(displays []DisplayInfo) int {
	first := -1
	for i, d := range displays {
		if !usableWorkArea(d) {
			continue
		}
		if d.Primary {
			return i
		}
		if first < 0 {
			first = i
		}
	}
	return first
}

func usableWorkArea(d DisplayInfo) bool {
	return d.HasWorkArea && rectFinite(d.WorkArea) && !d.WorkArea.Empty()
}

func nonNegFinite32(v float32) float32 {
	if !isFinite32(v) || v < 0 {
		return 0
	}
	return v
}

func rectApproxEqual(a, b Rect) bool {
	if !rectFinite(a) || !rectFinite(b) {
		return false
	}
	const eps = 0.5
	return abs32(a.X-b.X) <= eps &&
		abs32(a.Y-b.Y) <= eps &&
		abs32(a.W-b.W) <= eps &&
		abs32(a.H-b.H) <= eps
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
