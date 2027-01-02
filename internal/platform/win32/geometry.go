package win32

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	wsOverlappedWindow    = 0x00cf0000
	wsThickFrame          = 0x00040000
	wsMaximizeBox         = 0x00010000
	wsMinimizeBox         = 0x00020000
	wsMaximize            = 0x01000000
	wsExToolWindow        = 0x00000080
	swHide                = 0
	swShowNormal          = 1
	swShowMaximized       = 3
	swShowNoActivate      = 4
	swShow                = 5
	swMinimize            = 6
	swShowMinNoActive     = 7
	swRestore             = 9
	wpfRestoreToMaximized = 0x0002
)

// minMaxInfo is MINMAXINFO.
type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrackSize, maxTrackSize point
}

// win32GeometryPhase tracks the mutually exclusive initialization and full-screen phase.
type win32GeometryPhase uint8

const (
	win32PhaseIdle win32GeometryPhase = iota
	win32PhaseInitializing
	win32PhaseInitializingPendingMaximized
	win32PhaseInitializingPendingFullScreen
	win32PhasePendingMaximized
	win32PhasePendingFullScreen
	win32PhaseEnteringFullScreen
	win32PhaseFullScreen
	win32PhaseExitingFullScreen
	win32PhaseExitingReenterFullScreen
	win32PhasePendingReenterFullScreen
)

func (p win32GeometryPhase) isInitializing() bool {
	return p == win32PhaseInitializing ||
		p == win32PhaseInitializingPendingMaximized ||
		p == win32PhaseInitializingPendingFullScreen
}
func (p win32GeometryPhase) isFullScreen() bool { return p == win32PhaseFullScreen }
func (p win32GeometryPhase) fullScreenStyleActive() bool {
	return p == win32PhaseEnteringFullScreen || p == win32PhaseFullScreen
}
func (p win32GeometryPhase) exitingFullScreen() bool {
	return p == win32PhaseExitingFullScreen || p == win32PhaseExitingReenterFullScreen
}
func (p win32GeometryPhase) suppressingCallbacks() bool {
	return p.isInitializing() || p == win32PhaseEnteringFullScreen || p.exitingFullScreen()
}
func (p win32GeometryPhase) isPending() bool {
	return p == win32PhasePendingMaximized || p == win32PhasePendingFullScreen || p == win32PhasePendingReenterFullScreen
}

func win32BeginFirstShowPhase(prev win32GeometryPhase) win32GeometryPhase {
	switch prev {
	case win32PhaseFullScreen:
		return win32PhaseFullScreen
	case win32PhasePendingMaximized:
		return win32PhaseInitializingPendingMaximized
	case win32PhasePendingFullScreen:
		return win32PhaseInitializingPendingFullScreen
	default:
		return win32PhaseInitializing
	}
}

func win32RestoreFirstShowPhase(cur, prev win32GeometryPhase) win32GeometryPhase {
	switch cur {
	case win32PhaseInitializingPendingMaximized:
		return win32PhasePendingMaximized
	case win32PhaseInitializingPendingFullScreen:
		return win32PhasePendingFullScreen
	case win32PhaseInitializing:
		if prev == win32PhasePendingMaximized || prev == win32PhasePendingFullScreen {
			return win32PhaseIdle
		}
		return prev
	default:
		return cur
	}
}

func win32CancelPendingOnUnmaximize(phase win32GeometryPhase) win32GeometryPhase {
	switch phase {
	case win32PhasePendingReenterFullScreen, win32PhasePendingMaximized:
		return win32PhaseIdle
	case win32PhaseInitializingPendingMaximized:
		return win32PhaseInitializing
	default:
		return phase
	}
}

func win32CancelPendingOnMaximize(phase win32GeometryPhase) win32GeometryPhase {
	switch phase {
	case win32PhasePendingReenterFullScreen, win32PhasePendingMaximized, win32PhasePendingFullScreen:
		return win32PhaseIdle
	case win32PhaseInitializingPendingMaximized, win32PhaseInitializingPendingFullScreen:
		return win32PhaseInitializing
	default:
		return phase
	}
}

func win32CancelPendingOnExitFullScreen(phase win32GeometryPhase) (next win32GeometryPhase, handled bool) {
	switch phase {
	case win32PhaseExitingReenterFullScreen:
		return win32PhaseExitingFullScreen, true
	case win32PhasePendingReenterFullScreen, win32PhasePendingFullScreen:
		return win32PhaseIdle, true
	case win32PhaseInitializingPendingFullScreen:
		return win32PhaseInitializing, true
	default:
		return phase, false
	}
}

func win32InitialPendingPhase(st platform.WindowState) win32GeometryPhase {
	if st == platform.WindowStateMaximized {
		return win32PhasePendingMaximized
	}
	if st == platform.WindowStateFullScreen {
		return win32PhasePendingFullScreen
	}
	return win32PhaseIdle
}

type win32SavedRestore struct {
	style     uintptr
	placement windowPlacement
}

func (r win32SavedRestore) hasPlacement() bool {
	return r.placement.length == uint32(unsafe.Sizeof(windowPlacement{}))
}

func (r win32SavedRestore) wasMaximized() bool { return r.style&wsMaximize != 0 }

// windowPlacement is WINDOWPLACEMENT.
type windowPlacement struct {
	length         uint32
	flags          uint32
	showCmd        uint32
	minPosition    point
	maxPosition    point
	normalPosition rect
}

func isFinitePos32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v > 0
}

// win32NormalizeInitialWindowGeometry normalizes size limits and clamps the
// initial logical content size.
func win32NormalizeInitialWindowGeometry(opts platform.WindowOptions) (w, h, minW, minH, maxW, maxH float32) {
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

// win32NormalizeInitialState filters an initial WindowState for a Win32 window.
func win32NormalizeInitialState(opts platform.WindowOptions) platform.WindowState {
	if opts.Kind == platform.WindowKindDialog || opts.Kind == platform.WindowKindUtility {
		return platform.WindowStateNormal
	}
	switch opts.State {
	case platform.WindowStateMaximized:
		if !opts.Resizable {
			return platform.WindowStateNormal
		}
		return platform.WindowStateMaximized
	case platform.WindowStateFullScreen:
		return platform.WindowStateFullScreen
	default:
		return platform.WindowStateNormal
	}
}

// win32StateFromFlags resolves mutually exclusive WindowState in precedence order:
// Minimized > FullScreen > Maximized > Normal (ADR-066 §4.4).
func win32StateFromFlags(minimized, fullScreen, zoomed bool) platform.WindowState {
	switch {
	case minimized:
		return platform.WindowStateMinimized
	case fullScreen:
		return platform.WindowStateFullScreen
	case zoomed:
		return platform.WindowStateMaximized
	default:
		return platform.WindowStateNormal
	}
}

// win32NonActivatingShowCmd selects the ShowWindow command for revealing a
// hidden window without activating it: iconic windows stay minimized instead
// of being restored by SW_SHOWNOACTIVATE.
func win32NonActivatingShowCmd(iconic bool) uintptr {
	if iconic {
		return swShowMinNoActive
	}
	return swShowNoActivate
}

// win32FullScreenStyle strips standard overlapped frame borders and any active
// WS_MAXIMIZE bit for borderless full-screen mode.
func win32FullScreenStyle(savedStyle uintptr) uintptr {
	return savedStyle &^ (wsOverlappedWindow | wsMaximize)
}

// win32ExitFullScreenPlacement prepares the WINDOWPLACEMENT used when leaving
// borderless full-screen mode into either Maximized or Normal.
func win32ExitFullScreenPlacement(saved windowPlacement, restoreMaximized bool) windowPlacement {
	wp := saved
	wp.length = uint32(unsafe.Sizeof(wp))
	if restoreMaximized {
		wp.showCmd = swShowMaximized
	} else {
		wp.flags &^= wpfRestoreToMaximized
		wp.showCmd = swShowNoActivate
	}
	return wp
}

// win32ApplyMinMaxTrackBounds writes minTrackSize and maxTrackSize into mmi.
// While fullScreen is true, maxTrackSize is left untouched so MaxWidth and
// MaxHeight do not block borderless full-screen sizing across the monitor.
// Single-axis limits only write that axis, preserving the system default on the
// unconstrained axis.
func win32ApplyTrackBound(dst *point, limW, limH, scale float32, refW int32, outerFn func(physW, physH int32) rect) {
	if limW <= 0 && limH <= 0 {
		return
	}
	pw := physical(limW, scale)
	if limW == 0 {
		pw = refW
	}
	r := outerFn(pw, physical(limH, scale))
	if limW > 0 {
		dst.x = r.width()
	}
	if limH > 0 {
		dst.y = r.height()
	}
}

func win32ApplyMinMaxTrackBounds(
	mmi *minMaxInfo,
	fullScreen bool,
	minW, minH, maxW, maxH float32,
	scale float32,
	refWidth int32,
	workArea rect,
	outerFn func(physW, physH int32) rect,
) {
	if mmi == nil || outerFn == nil {
		return
	}
	refW := max(1, refWidth)
	win32ApplyTrackBound(&mmi.minTrackSize, minW, minH, scale, refW, outerFn)
	if workArea.width() > 0 && minW > 0 {
		mmi.minTrackSize.x = min(mmi.minTrackSize.x, workArea.width())
	}
	if workArea.height() > 0 && minH > 0 {
		mmi.minTrackSize.y = min(mmi.minTrackSize.y, workArea.height())
	}
	if !fullScreen {
		win32ApplyTrackBound(&mmi.maxTrackSize, maxW, maxH, scale, refW, outerFn)
	}
}

const (
	win32PlacementTag   = "win32:v1"
	monitorInfoFPrimary = 1
	win32MinValidDPI    = 48
	win32MaxValidDPI    = 960
)

type win32Display struct {
	hmon    uintptr
	device  string
	primary bool
	bounds  rect
	work    rect
	dpi     uint32
}

type win32SavedPlacement struct {
	normal  rect
	device  string
	monitor rect
	dpi     uint32
}

type win32RestorePlan struct {
	clampedW, clampedH float32
	hasPosition        bool
	outerRect          rect
	targetDPI          uint32
	targetBounds       rect
	targetWork         rect
}

func encodeWin32Placement(p win32SavedPlacement) string {
	if p.normal.width() <= 0 || p.normal.height() <= 0 ||
		p.monitor.width() <= 0 || p.monitor.height() <= 0 ||
		p.dpi < win32MinValidDPI || p.dpi > win32MaxValidDPI {
		return ""
	}
	var b strings.Builder
	b.Grow(96 + len(p.device)*4/3)
	b.WriteString(win32PlacementTag)
	b.WriteString(" l=")
	b.WriteString(strconv.FormatInt(int64(p.normal.left), 10))
	b.WriteString(" t=")
	b.WriteString(strconv.FormatInt(int64(p.normal.top), 10))
	b.WriteString(" r=")
	b.WriteString(strconv.FormatInt(int64(p.normal.right), 10))
	b.WriteString(" b=")
	b.WriteString(strconv.FormatInt(int64(p.normal.bottom), 10))
	if p.device != "" {
		b.WriteString(" dev=")
		b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(p.device)))
	}
	b.WriteString(" mx=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.left), 10))
	b.WriteString(" my=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.top), 10))
	b.WriteString(" mw=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.width()), 10))
	b.WriteString(" mh=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.height()), 10))
	b.WriteString(" dpi=")
	b.WriteString(strconv.FormatUint(uint64(p.dpi), 10))
	return b.String()
}

func decodeWin32Placement(s string) (win32SavedPlacement, bool) {
	fields := strings.Fields(s)
	if len(fields) < 10 || fields[0] != win32PlacementTag {
		return win32SavedPlacement{}, false
	}
	var out win32SavedPlacement
	var mw, mh int32
	var mx, my int32
	var seen uint16
	const (
		bitL = 1 << iota
		bitT
		bitR
		bitB
		bitMX
		bitMY
		bitMW
		bitMH
		bitDPI
	)
	parseI32 := func(v string) (int32, bool) {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(n), true
	}
	for _, tok := range fields[1:] {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" || v == "" {
			return win32SavedPlacement{}, false
		}
		switch k {
		case "l":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			out.normal.left = n
			seen |= bitL
		case "t":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			out.normal.top = n
			seen |= bitT
		case "r":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			out.normal.right = n
			seen |= bitR
		case "b":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			out.normal.bottom = n
			seen |= bitB
		case "dev":
			raw, err := base64.RawURLEncoding.DecodeString(v)
			if err != nil {
				return win32SavedPlacement{}, false
			}
			out.device = string(raw)
		case "mx":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			mx = n
			seen |= bitMX
		case "my":
			n, ok := parseI32(v)
			if !ok {
				return win32SavedPlacement{}, false
			}
			my = n
			seen |= bitMY
		case "mw":
			n, ok := parseI32(v)
			if !ok || n <= 0 {
				return win32SavedPlacement{}, false
			}
			mw = n
			seen |= bitMW
		case "mh":
			n, ok := parseI32(v)
			if !ok || n <= 0 {
				return win32SavedPlacement{}, false
			}
			mh = n
			seen |= bitMH
		case "dpi":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil || n < win32MinValidDPI || n > win32MaxValidDPI {
				return win32SavedPlacement{}, false
			}
			out.dpi = uint32(n)
			seen |= bitDPI
		}
	}
	if seen != (bitL | bitT | bitR | bitB | bitMX | bitMY | bitMW | bitMH | bitDPI) {
		return win32SavedPlacement{}, false
	}
	w64 := int64(out.normal.right) - int64(out.normal.left)
	h64 := int64(out.normal.bottom) - int64(out.normal.top)
	if w64 <= 0 || h64 <= 0 || w64 > math.MaxInt32 || h64 > math.MaxInt32 {
		return win32SavedPlacement{}, false
	}
	if int64(mx)+int64(mw) > math.MaxInt32 || int64(my)+int64(mh) > math.MaxInt32 {
		return win32SavedPlacement{}, false
	}
	out.monitor = rect{left: mx, top: my, right: mx + mw, bottom: my + mh}
	return out, true
}

func win32ShiftRect(r, monBounds, monWork rect, sign int64) rect {
	dx := sign * (int64(monWork.left) - int64(monBounds.left))
	dy := sign * (int64(monWork.top) - int64(monBounds.top))
	c := func(v, d int64) int32 { return int32(max(int64(math.MinInt32), min(int64(math.MaxInt32), v+d))) }
	return rect{c(int64(r.left), dx), c(int64(r.top), dy), c(int64(r.right), dx), c(int64(r.bottom), dy)}
}

func win32ScreenToWorkspace(screenOuter, monBounds, monWork rect) rect {
	return win32ShiftRect(screenOuter, monBounds, monWork, -1)
}

func win32WorkspaceToScreen(wsOuter, monBounds, monWork rect) rect {
	return win32ShiftRect(wsOuter, monBounds, monWork, 1)
}

func win32DisplayInfoList(displays []win32Display) []platform.DisplayInfo {
	out := make([]platform.DisplayInfo, len(displays))
	for i, d := range displays {
		bounds := platform.Rect{
			X: float32(d.bounds.left),
			Y: float32(d.bounds.top),
			W: float32(d.bounds.width()),
			H: float32(d.bounds.height()),
		}
		work := platform.Rect{
			X: float32(d.work.left),
			Y: float32(d.work.top),
			W: float32(d.work.width()),
			H: float32(d.work.height()),
		}
		out[i] = platform.DisplayInfo{
			ID:          d.device,
			Name:        d.device,
			Primary:     d.primary,
			Bounds:      bounds,
			HasBounds:   d.bounds.width() > 0 && d.bounds.height() > 0,
			WorkArea:    work,
			HasWorkArea: d.work.width() > 0 && d.work.height() > 0,
			Scale:       scaleForDPI(d.dpi),
		}
	}
	return out
}

// win32DisplayMeta holds optional display metadata merged into public topology
// snapshots without altering physical placement clamping inputs.
type win32DisplayMeta struct {
	friendlyName  string
	refreshRateHz float32
	hdr           bool
	colorGamut    platform.ColorGamut
	sdrWhiteNits  float32
	hdrHeadroom   float32
}

func win32DisplaysUniformDPI(displays []win32Display) (uint32, bool) {
	if len(displays) == 0 {
		return 0, false
	}
	common := displays[0].dpi
	if common == 0 {
		common = 96
	}
	for _, d := range displays[1:] {
		dpi := d.dpi
		if dpi == 0 {
			dpi = 96
		}
		if dpi != common {
			return 0, false
		}
	}
	return common, true
}

// win32LogicalDisplays projects physical Win32 monitor descriptors into public
// logical DisplayInfo values. Uniform-DPI setups preserve global coordinates;
// mixed-DPI setups omit global origins and work areas so independent per-screen
// scaling never fabricates overlapping virtual desktop coordinates.
func win32LogicalDisplays(displays []win32Display, meta map[string]win32DisplayMeta) []platform.DisplayInfo {
	if len(displays) == 0 {
		return nil
	}
	_, uniform := win32DisplaysUniformDPI(displays)
	raw := make([]platform.DisplayInfo, 0, len(displays))
	for _, d := range displays {
		scale := scaleForDPI(d.dpi)
		if scale <= 0 {
			scale = 1
		}
		m := meta[d.device]
		name := m.friendlyName
		if name == "" {
			name = d.device
		}
		bw := float32(d.bounds.width()) / scale
		bh := float32(d.bounds.height()) / scale
		var bounds, work platform.Rect
		var hasBounds, hasWork bool
		if uniform {
			bounds = platform.Rect{
				X: float32(d.bounds.left) / scale,
				Y: float32(d.bounds.top) / scale,
				W: bw,
				H: bh,
			}
			work = platform.Rect{
				X: float32(d.work.left) / scale,
				Y: float32(d.work.top) / scale,
				W: float32(d.work.width()) / scale,
				H: float32(d.work.height()) / scale,
			}
			hasBounds = d.bounds.width() > 0 && d.bounds.height() > 0
			hasWork = d.work.width() > 0 && d.work.height() > 0
		} else {
			bounds = platform.Rect{W: bw, H: bh}
			work = bounds
		}
		raw = append(raw, platform.DisplayInfo{
			ID:            d.device,
			Name:          name,
			Primary:       d.primary,
			Bounds:        bounds,
			HasBounds:     hasBounds,
			WorkArea:      work,
			HasWorkArea:   hasWork,
			Scale:         scale,
			RefreshRateHz: m.refreshRateHz,
			HDR:           m.hdr,
			ColorGamut:    m.colorGamut,
			SDRWhiteNits:  m.sdrWhiteNits,
			HDRHeadroom:   m.hdrHeadroom,
		})
	}
	return platform.NormalizeDisplays(raw)
}

func win32KeepOrClearHiddenDisplay(currentID string, displays []win32Display) string {
	if currentID == "" {
		return ""
	}
	for _, d := range displays {
		if d.device == currentID {
			return currentID
		}
	}
	return ""
}

func win32MatchDisplayIndex(saved win32SavedPlacement, displays []win32Display) (matchIdx, targetIdx int) {
	matchIdx = -1
	if saved.device != "" {
		for i, d := range displays {
			if d.device == saved.device && d.work.width() > 0 && d.work.height() > 0 {
				matchIdx = i
				break
			}
		}
	}
	if matchIdx < 0 && saved.monitor.width() > 0 && saved.monitor.height() > 0 {
		for i, d := range displays {
			if d.work.width() > 0 && d.work.height() > 0 && d.bounds == saved.monitor {
				matchIdx = i
				break
			}
		}
	}
	if matchIdx >= 0 {
		return matchIdx, matchIdx
	}
	first := -1
	for i, d := range displays {
		if d.work.width() <= 0 || d.work.height() <= 0 {
			continue
		}
		if d.primary {
			return -1, i
		}
		if first < 0 {
			first = i
		}
	}
	return -1, first
}

func win32BestDisplayIndexForWorkspaceRect(wsRect rect, displays []win32Display) int {
	if len(displays) == 0 {
		return -1
	}
	bestArea := int64(0)
	bestIdx := -1
	primaryIdx := 0
	for i, d := range displays {
		if d.primary {
			primaryIdx = i
		}
		sr := win32WorkspaceToScreen(wsRect, d.bounds, d.work)
		x0 := max(sr.left, d.bounds.left)
		y0 := max(sr.top, d.bounds.top)
		x1 := min(sr.right, d.bounds.right)
		y1 := min(sr.bottom, d.bounds.bottom)
		if x1 > x0 && y1 > y0 {
			if area := int64(x1-x0) * int64(y1-y0); area > bestArea {
				bestArea = area
				bestIdx = i
			}
		}
	}
	if bestIdx >= 0 {
		return bestIdx
	}
	return primaryIdx
}

func win32ResolveRestorePlacement(
	savedStr string,
	lw, lh, minW, minH, maxW, maxH float32,
	displays []win32Display,
	fallbackDPI uint32,
	outerAtDPI func(physW, physH int32, dpi uint32) rect,
) win32RestorePlan {
	if fallbackDPI == 0 {
		fallbackDPI = 96
	}
	normMinW, normMinH, normMaxW, normMaxH := platform.NormalizeSizeLimits(minW, minH, maxW, maxH)
	normW, normH := platform.ClampContentSize(lw, lh, normMinW, normMinH, normMaxW, normMaxH)

	saved, hasSaved := decodeWin32Placement(savedStr)
	matchIdx := -1
	targetIdx := -1
	if hasSaved {
		matchIdx, targetIdx = win32MatchDisplayIndex(saved, displays)
	} else {
		_, targetIdx = win32MatchDisplayIndex(win32SavedPlacement{}, displays)
	}

	targetDPI := fallbackDPI
	var targetBounds, targetWork rect
	if targetIdx >= 0 && targetIdx < len(displays) {
		if displays[targetIdx].dpi > 0 {
			targetDPI = displays[targetIdx].dpi
		}
		targetBounds = displays[targetIdx].bounds
		targetWork = displays[targetIdx].work
	}
	targetScale := scaleForDPI(targetDPI)

	sampleInsets := func(pw, ph int32) platform.FrameInsets {
		if outerAtDPI == nil {
			return platform.FrameInsets{}
		}
		sample := outerAtDPI(pw, ph, targetDPI)
		return platform.FrameInsets{
			Left:   float32(max(0, -sample.left)),
			Top:    float32(max(0, -sample.top)),
			Right:  float32(max(0, sample.right-pw)),
			Bottom: float32(max(0, sample.bottom-ph)),
		}
	}
	refW := max(int32(100), physical(normW, targetScale))
	refH := max(int32(100), physical(normH, targetScale))
	insets := sampleInsets(refW, refH)

	req := platform.SavedPlacement{
		ContentWidth:  float32(physical(normW, targetScale)),
		ContentHeight: float32(physical(normH, targetScale)),
		Frame:         insets,
	}
	if normMinW > 0 {
		req.MinWidth = float32(physical(normMinW, targetScale))
	}
	if normMinH > 0 {
		req.MinHeight = float32(physical(normMinH, targetScale))
	}
	if normMaxW > 0 {
		req.MaxWidth = float32(physical(normMaxW, targetScale))
	}
	if normMaxH > 0 {
		req.MaxHeight = float32(physical(normMaxH, targetScale))
	}
	if hasSaved && matchIdx >= 0 {
		dst := displays[matchIdx]
		ratio := float64(targetDPI) / float64(saved.dpi)
		req.HasPosition = true
		req.X = float32(math.Max(-1e9, math.Min(1e9, float64(dst.work.left)+math.Round((float64(saved.normal.left)-float64(saved.monitor.left))*ratio))))
		req.Y = float32(math.Max(-1e9, math.Min(1e9, float64(dst.work.top)+math.Round((float64(saved.normal.top)-float64(saved.monitor.top))*ratio))))
		req.DisplayID = saved.device
		req.DisplayBounds = platform.Rect{
			X: float32(saved.monitor.left),
			Y: float32(saved.monitor.top),
			W: float32(saved.monitor.width()),
			H: float32(saved.monitor.height()),
		}
	}

	clamped := platform.ClampPlacement(req, win32DisplayInfoList(displays))
	if outerAtDPI != nil && clamped.ContentWidth >= 1 && clamped.ContentHeight >= 1 {
		cw2 := max(int32(1), int32(math.Round(float64(clamped.ContentWidth))))
		ch2 := max(int32(1), int32(math.Round(float64(clamped.ContentHeight))))
		if cw2 != refW || ch2 != refH {
			if insets2 := sampleInsets(cw2, ch2); insets2 != insets {
				insets = insets2
				req.Frame = insets2
				clamped = platform.ClampPlacement(req, win32DisplayInfoList(displays))
			}
		}
	}
	physCW := int32(math.Round(float64(clamped.ContentWidth)))
	physCH := int32(math.Round(float64(clamped.ContentHeight)))
	outW, outH := normW, normH
	if physCW < physical(normW, targetScale) {
		outW = float32(physCW) / targetScale
	}
	if physCH < physical(normH, targetScale) {
		outH = float32(physCH) / targetScale
	}

	plan := win32RestorePlan{
		clampedW:     outW,
		clampedH:     outH,
		targetDPI:    targetDPI,
		targetBounds: targetBounds,
		targetWork:   targetWork,
	}
	if clamped.HasPosition && physCW >= 1 && physCH >= 1 && clamped.DisplayIndex >= 0 && clamped.DisplayIndex < len(displays) {
		dst := displays[clamped.DisplayIndex]
		var outerW, outerH int32
		if outerAtDPI != nil {
			actual := outerAtDPI(physCW, physCH, targetDPI)
			outerW, outerH = actual.width(), actual.height()
		} else {
			outerW = physCW + int32(math.Round(float64(insets.Left+insets.Right)))
			outerH = physCH + int32(math.Round(float64(insets.Top+insets.Bottom)))
		}
		ox := int32(math.Round(float64(clamped.X)))
		oy := int32(math.Round(float64(clamped.Y)))
		ox, oy = win32ClampOriginToWorkArea(ox, oy, outerW, outerH, dst.work)
		plan.hasPosition = true
		plan.outerRect = rect{left: ox, top: oy, right: ox + outerW, bottom: oy + outerH}
		plan.targetBounds = dst.bounds
		plan.targetWork = dst.work
	}
	return plan
}

func win32ClampOriginToWorkArea(ox, oy, outerW, outerH int32, work rect) (int32, int32) {
	if int64(work.right)-int64(work.left) <= 0 || int64(work.bottom)-int64(work.top) <= 0 {
		return ox, oy
	}
	return int32(max(int64(work.left), min(int64(ox), int64(work.right)-int64(outerW)))),
		int32(max(int64(work.top), min(int64(oy), int64(work.bottom)-int64(outerH))))
}

func win32FitMeasuredToWorkArea(normW, normH float32, outerW, outerH int32, work rect, scale float32) (clampedW, clampedH float32, shrunk, fitsWork bool) {
	ww, wh := int64(work.right)-int64(work.left), int64(work.bottom)-int64(work.top)
	if ww <= 0 || wh <= 0 {
		return normW, normH, false, true
	}
	if scale <= 0 {
		scale = 1
	}
	physW, physH := physical(normW, scale), physical(normH, scale)
	extraW, extraH := max(int64(0), int64(outerW)-int64(physW)), max(int64(0), int64(outerH)-int64(physH))
	if ww <= extraW || wh <= extraH {
		return 0, 0, true, false
	}
	outW, outH := normW, normH
	if maxCW := ww - extraW; int64(outerW) > ww && maxCW < int64(physW) {
		outW, shrunk = float32(maxCW)/scale, true
	}
	if maxCH := wh - extraH; int64(outerH) > wh && maxCH < int64(physH) {
		outH, shrunk = float32(maxCH)/scale, true
	}
	return outW, outH, shrunk, true
}

func win32ResolveRefreshDisplay(normalRect rect, isNormal bool, prevSaved, curDev string, curBounds rect, displays []win32Display) (win32Display, bool) {
	if !isNormal && prevSaved != "" {
		if prev, ok := decodeWin32Placement(prevSaved); ok && prev.normal == normalRect {
			return win32Display{device: prev.device, bounds: prev.monitor, dpi: prev.dpi}, true
		}
	}
	if len(displays) == 0 {
		return win32Display{}, false
	}
	if idx, _ := win32MatchDisplayIndex(win32SavedPlacement{device: curDev, monitor: curBounds}, displays); idx >= 0 {
		return displays[idx], true
	}
	if idx := win32BestDisplayIndexForWorkspaceRect(normalRect, displays); idx >= 0 && idx < len(displays) {
		return displays[idx], true
	}
	return win32Display{}, false
}
