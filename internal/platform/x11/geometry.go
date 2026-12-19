package x11

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	x11PlacementTag    = "x11:v1"
	x11MaxFrameExtent  = 512
	x11MinValidScale32 = 0.25
	x11MaxValidScale32 = 16
	x11NorthWestGrav   = 1
)

type x11Display struct {
	name    string
	primary bool
	bounds  x11Rect
	work    x11Rect
}

type x11SavedPlacement struct {
	x, y    int32
	w, h    uint32
	frame   platform.FrameInsets
	output  string
	monitor x11Rect
	scale   float32
}

type x11RestorePlan struct {
	clampedW, clampedH float32
	physW, physH       uint32
	hasPosition        bool
	outerX, outerY     int32
	targetWork         x11Rect
	frame              platform.FrameInsets
}

func encodeX11Placement(p x11SavedPlacement) string {
	if p.w == 0 || p.h == 0 || p.monitor.width <= 0 || p.monitor.height <= 0 ||
		!isFiniteFloat32(p.scale) || p.scale < x11MinValidScale32 || p.scale > x11MaxValidScale32 {
		return ""
	}
	clampExt := func(v float32) int64 {
		if !isFiniteFloat32(v) || v < 0 {
			return 0
		}
		if v > x11MaxFrameExtent {
			return x11MaxFrameExtent
		}
		return int64(math.Round(float64(v)))
	}
	var b strings.Builder
	b.Grow(112 + len(p.output)*4/3)
	b.WriteString(x11PlacementTag)
	b.WriteString(" x=")
	b.WriteString(strconv.FormatInt(int64(p.x), 10))
	b.WriteString(" y=")
	b.WriteString(strconv.FormatInt(int64(p.y), 10))
	b.WriteString(" w=")
	b.WriteString(strconv.FormatUint(uint64(p.w), 10))
	b.WriteString(" h=")
	b.WriteString(strconv.FormatUint(uint64(p.h), 10))
	b.WriteString(" fl=")
	b.WriteString(strconv.FormatInt(clampExt(p.frame.Left), 10))
	b.WriteString(" fr=")
	b.WriteString(strconv.FormatInt(clampExt(p.frame.Right), 10))
	b.WriteString(" ft=")
	b.WriteString(strconv.FormatInt(clampExt(p.frame.Top), 10))
	b.WriteString(" fb=")
	b.WriteString(strconv.FormatInt(clampExt(p.frame.Bottom), 10))
	if p.output != "" {
		b.WriteString(" out=")
		b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(p.output)))
	}
	b.WriteString(" mx=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.x), 10))
	b.WriteString(" my=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.y), 10))
	b.WriteString(" mw=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.width), 10))
	b.WriteString(" mh=")
	b.WriteString(strconv.FormatInt(int64(p.monitor.height), 10))
	b.WriteString(" s=")
	b.WriteString(strconv.FormatFloat(float64(p.scale), 'g', -1, 32))
	return b.String()
}

func decodeX11Placement(s string) (x11SavedPlacement, bool) {
	fields := strings.Fields(s)
	if len(fields) < 14 || fields[0] != x11PlacementTag {
		return x11SavedPlacement{}, false
	}
	var out x11SavedPlacement
	var seen uint16
	const (
		bitX = 1 << iota
		bitY
		bitW
		bitH
		bitFL
		bitFR
		bitFT
		bitFB
		bitMX
		bitMY
		bitMW
		bitMH
		bitScale
	)
	parseI32 := func(v string) (int32, bool) {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(n), true
	}
	parseExtent := func(v string) (float32, bool) {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n < 0 || n > x11MaxFrameExtent {
			return 0, false
		}
		return float32(n), true
	}
	for _, tok := range fields[1:] {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k == "" || v == "" {
			return x11SavedPlacement{}, false
		}
		switch k {
		case "x":
			n, ok := parseI32(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.x = n
			seen |= bitX
		case "y":
			n, ok := parseI32(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.y = n
			seen |= bitY
		case "w":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil || n == 0 {
				return x11SavedPlacement{}, false
			}
			out.w = uint32(n)
			seen |= bitW
		case "h":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil || n == 0 {
				return x11SavedPlacement{}, false
			}
			out.h = uint32(n)
			seen |= bitH
		case "fl":
			f, ok := parseExtent(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.frame.Left = f
			seen |= bitFL
		case "fr":
			f, ok := parseExtent(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.frame.Right = f
			seen |= bitFR
		case "ft":
			f, ok := parseExtent(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.frame.Top = f
			seen |= bitFT
		case "fb":
			f, ok := parseExtent(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.frame.Bottom = f
			seen |= bitFB
		case "out":
			raw, err := base64.RawURLEncoding.DecodeString(v)
			if err != nil {
				return x11SavedPlacement{}, false
			}
			out.output = string(raw)
		case "mx":
			n, ok := parseI32(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.monitor.x = n
			seen |= bitMX
		case "my":
			n, ok := parseI32(v)
			if !ok {
				return x11SavedPlacement{}, false
			}
			out.monitor.y = n
			seen |= bitMY
		case "mw":
			n, ok := parseI32(v)
			if !ok || n <= 0 {
				return x11SavedPlacement{}, false
			}
			out.monitor.width = n
			seen |= bitMW
		case "mh":
			n, ok := parseI32(v)
			if !ok || n <= 0 {
				return x11SavedPlacement{}, false
			}
			out.monitor.height = n
			seen |= bitMH
		case "s":
			f, err := strconv.ParseFloat(v, 32)
			if err != nil {
				return x11SavedPlacement{}, false
			}
			s32 := float32(f)
			if !isFiniteFloat32(s32) || s32 < x11MinValidScale32 || s32 > x11MaxValidScale32 {
				return x11SavedPlacement{}, false
			}
			out.scale = s32
			seen |= bitScale
		}
	}
	wantBits := uint16(bitX | bitY | bitW | bitH | bitFL | bitFR | bitFT | bitFB | bitMX | bitMY | bitMW | bitMH | bitScale)
	if seen != wantBits ||
		int64(out.monitor.x)+int64(out.monitor.width) > math.MaxInt32 ||
		int64(out.monitor.y)+int64(out.monitor.height) > math.MaxInt32 {
		return x11SavedPlacement{}, false
	}
	return out, true
}

func isFiniteFloat32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func isFinitePos32(v float32) bool { return isFiniteFloat32(v) && v > 0 }

func parseX11NetWorkArea(vals []uint64, desktopIdx uint64) *x11Rect {
	count := uint64(len(vals) / 4)
	if count == 0 {
		return nil
	}
	base := 0
	if desktopIdx < count {
		base = int(desktopIdx) * 4
	}
	w, h := int32(vals[base+2]), int32(vals[base+3])
	if w <= 0 || h <= 0 {
		return nil
	}
	return &x11Rect{
		x:      int32(vals[base]),
		y:      int32(vals[base+1]),
		width:  w,
		height: h,
	}
}

func x11ClampHintsToWorkArea(minW, minH, maxW, maxH int32, work x11Rect, frame platform.FrameInsets, fixed bool) (int32, int32, int32, int32) {
	if work.empty() {
		return minW, minH, maxW, maxH
	}
	w, h := platform.ClampMinToWorkArea(float32(minW), float32(minH),
		platform.Rect{X: float32(work.x), Y: float32(work.y), W: float32(work.width), H: float32(work.height)},
		true, frame)
	outMinW, outMinH := int32(w), int32(h)
	if fixed {
		return outMinW, outMinH, min(maxW, outMinW), min(maxH, outMinH)
	}
	return outMinW, outMinH, maxW, maxH
}

func x11BuildDisplays(crtcs []crtcRate, netWorkArea *x11Rect) []x11Display {
	if netWorkArea == nil || netWorkArea.empty() {
		return nil
	}
	var out []x11Display
	hasPrimary := false
	for _, c := range crtcs {
		if c.width == 0 || c.height == 0 {
			continue
		}
		mon := x11Rect{x: c.x, y: c.y, width: int32(c.width), height: int32(c.height)}
		work, ok := mon.intersect(*netWorkArea)
		if !ok || work.empty() {
			continue
		}
		if c.primary {
			hasPrimary = true
		}
		out = append(out, x11Display{
			name:    c.outputName,
			primary: c.primary,
			bounds:  mon,
			work:    work,
		})
	}
	if len(out) > 0 {
		if !hasPrimary {
			out[0].primary = true
		}
		return out
	}
	if len(crtcs) == 0 {
		return []x11Display{{
			primary: true,
			work:    *netWorkArea,
		}}
	}
	return nil
}

func x11DisplayInfoList(displays []x11Display, scale float32) []platform.DisplayInfo {
	out := make([]platform.DisplayInfo, len(displays))
	for i, d := range displays {
		bounds := platform.Rect{
			X: float32(d.bounds.x),
			Y: float32(d.bounds.y),
			W: float32(d.bounds.width),
			H: float32(d.bounds.height),
		}
		work := platform.Rect{
			X: float32(d.work.x),
			Y: float32(d.work.y),
			W: float32(d.work.width),
			H: float32(d.work.height),
		}
		out[i] = platform.DisplayInfo{
			ID:          d.name,
			Name:        d.name,
			Primary:     d.primary,
			Bounds:      bounds,
			HasBounds:   !d.bounds.empty(),
			WorkArea:    work,
			HasWorkArea: !work.Empty(),
			Scale:       scale,
		}
	}
	return out
}

type x11OutputRef struct {
	id      uint64
	name    string
	primary bool
}

type x11Monitor struct {
	id      string
	name    string
	primary bool
	bounds  x11Rect
	hz      float32
}

// x11CanonicalCRTCOutput selects a deterministic representative output for a
// CRTC with potentially mirrored/cloned outputs: primary first, then sorted
// non-empty output name, then xrr:out:<xid>, and finally xrr:crtc:<xid>.
func x11CanonicalCRTCOutput(outputs []x11OutputRef, fallbackCRTC uint64) (primary bool, id, name string, outputID uint64) {
	if len(outputs) == 0 {
		if fallbackCRTC == 0 {
			return false, "", "", 0
		}
		return false, "xrr:crtc:" + strconv.FormatUint(fallbackCRTC, 10), "", 0
	}
	best := outputs[0]
	for _, o := range outputs[1:] {
		if x11BetterOutputRef(o, best) {
			best = o
		}
	}
	if best.name != "" {
		return best.primary, best.name, best.name, best.id
	}
	if best.id != 0 {
		return best.primary, "xrr:out:" + strconv.FormatUint(best.id, 10), "", best.id
	}
	if fallbackCRTC != 0 {
		return best.primary, "xrr:crtc:" + strconv.FormatUint(fallbackCRTC, 10), "", 0
	}
	return best.primary, "", "", 0
}

func x11BetterOutputRef(a, b x11OutputRef) bool {
	if a.primary != b.primary {
		return a.primary
	}
	if (a.name != "") != (b.name != "") {
		return a.name != ""
	}
	if a.name != b.name {
		return a.name < b.name
	}
	if (a.id != 0) != (b.id != 0) {
		return a.id != 0
	}
	return a.id < b.id
}

func x11RandR15VersionSupported(major, minor int32) bool {
	return major > 1 || (major == 1 && minor >= 5)
}

func x11MatchUniqueCRTCForBounds(crtcs []crtcRate, bounds x11Rect) uint64 {
	var matched uint64
	count := 0
	for _, c := range crtcs {
		if c.width == 0 || c.height == 0 || c.crtcID == 0 {
			continue
		}
		if c.x == bounds.x && c.y == bounds.y && int32(c.width) == bounds.width && int32(c.height) == bounds.height {
			matched = c.crtcID
			count++
		}
	}
	if count == 1 {
		return matched
	}
	return 0
}

func x11ResolveRandR15MonitorID(atomName string, outputs []x11OutputRef, crtcs []crtcRate, bounds x11Rect) (id, name string) {
	if atomName != "" {
		return atomName, atomName
	}
	var valid []x11OutputRef
	for _, o := range outputs {
		if o.id == 0 {
			continue
		}
		valid = append(valid, o)
	}
	matchedCRTC := x11MatchUniqueCRTCForBounds(crtcs, bounds)
	if len(valid) == 0 && matchedCRTC == 0 {
		return "", ""
	}
	_, resolvedID, resolvedName, _ := x11CanonicalCRTCOutput(valid, matchedCRTC)
	if resolvedID == "" {
		return "", ""
	}
	if resolvedName == "" {
		resolvedName = resolvedID
	}
	return resolvedID, resolvedName
}

func x11MonitorsFromCRTCs(crtcs []crtcRate) []x11Monitor {
	if len(crtcs) == 0 {
		return nil
	}
	out := make([]x11Monitor, 0, len(crtcs))
	for _, c := range crtcs {
		if c.width == 0 || c.height == 0 {
			continue
		}
		id := c.outputName
		if id == "" && c.outputID != 0 {
			id = "xrr:out:" + strconv.FormatUint(c.outputID, 10)
		}
		if id == "" && c.crtcID != 0 {
			id = "xrr:crtc:" + strconv.FormatUint(c.crtcID, 10)
		}
		if id == "" {
			continue
		}
		name := c.outputName
		if name == "" {
			name = id
		}
		var hz float32
		if c.hz >= minRefreshRate && c.hz <= maxRefreshRate {
			hz = float32(c.hz)
		}
		out = append(out, x11Monitor{
			id:      id,
			name:    name,
			primary: c.primary,
			bounds:  x11Rect{x: c.x, y: c.y, width: int32(c.width), height: int32(c.height)},
			hz:      hz,
		})
	}
	return out
}

// x11LogicalDisplays projects RandR monitors and optional _NET_WORKAREA into
// public logical DisplayInfo entries scaled strictly by display scale (never
// TextScale). Missing _NET_WORKAREA (for example no WM or Xvfb) preserves
// active monitors with HasWorkArea=false and WorkArea==Bounds.
func x11LogicalDisplays(monitors []x11Monitor, netWorkArea *x11Rect, scale float32) []platform.DisplayInfo {
	if scale <= 0 || math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) {
		scale = 1
	}
	if len(monitors) == 0 {
		if netWorkArea == nil || netWorkArea.empty() {
			return nil
		}
		bounds := platform.Rect{
			W: float32(netWorkArea.width) / scale,
			H: float32(netWorkArea.height) / scale,
		}
		return platform.NormalizeDisplays([]platform.DisplayInfo{{
			ID:          "x11:root",
			Name:        "x11:root",
			Primary:     true,
			Bounds:      bounds,
			HasBounds:   false,
			WorkArea:    bounds,
			HasWorkArea: false,
			Scale:       scale,
			HDR:         false,
		}})
	}
	raw := make([]platform.DisplayInfo, 0, len(monitors))
	for _, m := range monitors {
		bounds := platform.Rect{
			X: float32(m.bounds.x) / scale,
			Y: float32(m.bounds.y) / scale,
			W: float32(m.bounds.width) / scale,
			H: float32(m.bounds.height) / scale,
		}
		work := bounds
		hasWork := false
		if netWorkArea != nil && !netWorkArea.empty() {
			if w, ok := m.bounds.intersect(*netWorkArea); ok && !w.empty() {
				work = platform.Rect{
					X: float32(w.x) / scale,
					Y: float32(w.y) / scale,
					W: float32(w.width) / scale,
					H: float32(w.height) / scale,
				}
				hasWork = true
			}
		}
		name := m.name
		if name == "" {
			name = m.id
		}
		raw = append(raw, platform.DisplayInfo{
			ID:            m.id,
			Name:          name,
			Primary:       m.primary,
			Bounds:        bounds,
			HasBounds:     !m.bounds.empty(),
			WorkArea:      work,
			HasWorkArea:   hasWork,
			Scale:         scale,
			RefreshRateHz: m.hz,
			HDR:           false,
		})
	}
	return platform.NormalizeDisplays(raw)
}

func x11KeepOrClearHiddenDisplay(currentID string, displays []platform.DisplayInfo) string {
	if currentID == "" {
		return ""
	}
	for _, d := range displays {
		if d.ID == currentID {
			return currentID
		}
	}
	return ""
}

func x11MatchDisplayIndex(saved x11SavedPlacement, displays []x11Display) int {
	if saved.output != "" {
		for i, d := range displays {
			if d.name == saved.output && !d.work.empty() {
				return i
			}
		}
	}
	if !saved.monitor.empty() {
		for i, d := range displays {
			if !d.work.empty() && !d.bounds.empty() && d.bounds == saved.monitor {
				return i
			}
		}
	}
	return -1
}

func x11PickBestDisplayIndex(outer x11Rect, displays []x11Display) int {
	return platform.PickDisplayForRect(
		platform.Rect{X: float32(outer.x), Y: float32(outer.y), W: float32(outer.width), H: float32(outer.height)},
		x11DisplayInfoList(displays, 1), true,
	)
}

func x11ResolveRestorePlacement(
	savedStr string,
	lw, lh, minW, minH, maxW, maxH float32,
	csd bool,
	currentScale float32,
	displays []x11Display,
	liveFrame *platform.FrameInsets,
) x11RestorePlan {
	scale := currentScale
	if !isFiniteFloat32(scale) || scale <= 0 {
		scale = 1
	}
	normMinW, normMinH, normMaxW, normMaxH := platform.NormalizeSizeLimits(minW, minH, maxW, maxH)
	normW, normH := platform.ClampContentSize(lw, lh, normMinW, normMinH, normMaxW, normMaxH)

	saved, hasSaved := decodeX11Placement(savedStr)
	var frame platform.FrameInsets
	if !csd {
		if liveFrame != nil {
			frame = *liveFrame
		} else if hasSaved {
			frame = saved.frame
		}
	}

	req := platform.SavedPlacement{
		ContentWidth:  float32(physical(normW, scale)),
		ContentHeight: float32(physical(normH, scale)),
		Frame:         frame,
	}
	if normMinW > 0 {
		req.MinWidth = float32(physical(normMinW, scale))
	}
	if normMinH > 0 {
		req.MinHeight = float32(physical(normMinH, scale))
	}
	if normMaxW > 0 {
		req.MaxWidth = float32(physical(normMaxW, scale))
	}
	if normMaxH > 0 {
		req.MaxHeight = float32(physical(normMaxH, scale))
	}
	if hasSaved {
		if matchIdx := x11MatchDisplayIndex(saved, displays); matchIdx >= 0 {
			dst := displays[matchIdx]
			if !dst.bounds.empty() {
				ratio := float64(scale) / float64(saved.scale)
				relX := float64(int64(saved.x) - int64(saved.monitor.x))
				relY := float64(int64(saved.y) - int64(saved.monitor.y))
				px := float64(dst.bounds.x) + math.Round(relX*ratio)
				py := float64(dst.bounds.y) + math.Round(relY*ratio)
				if px >= -1e9 && px <= 1e9 && py >= -1e9 && py <= 1e9 {
					req.HasPosition = true
					req.X, req.Y = float32(px), float32(py)
					req.DisplayID = saved.output
					req.DisplayBounds = platform.Rect{
						X: float32(saved.monitor.x),
						Y: float32(saved.monitor.y),
						W: float32(saved.monitor.width),
						H: float32(saved.monitor.height),
					}
				}
			}
		}
	}

	clamped := platform.ClampPlacement(req, x11DisplayInfoList(displays, scale))
	rawCW, rawCH := math.Round(float64(clamped.ContentWidth)), math.Round(float64(clamped.ContentHeight))
	physCW := max(uint32(1), min(uint32(32767), uint32(max(1.0, rawCW))))
	physCH := max(uint32(1), min(uint32(32767), uint32(max(1.0, rawCH))))
	outW, outH := normW, normH
	if physCW < physical(normW, scale) {
		outW = float32(physCW) / scale
	}
	if physCH < physical(normH, scale) {
		outH = float32(physCH) / scale
	}
	var targetWork x11Rect
	if clamped.DisplayIndex >= 0 && clamped.DisplayIndex < len(displays) {
		targetWork = displays[clamped.DisplayIndex].work
	} else if idx := x11PickBestDisplayIndex(x11Rect{}, displays); idx >= 0 && idx < len(displays) {
		targetWork = displays[idx].work
	}
	plan := x11RestorePlan{
		clampedW: outW, clampedH: outH, physW: physCW, physH: physCH,
		targetWork: targetWork, frame: frame,
	}
	if clamped.HasPosition && rawCW >= 1 && rawCH >= 1 {
		if ox, oy := math.Round(float64(clamped.X)), math.Round(float64(clamped.Y)); ox >= -32768 && ox <= 32767 && oy >= -32768 && oy <= 32767 {
			plan.hasPosition, plan.outerX, plan.outerY = true, int32(ox), int32(oy)
		}
	}
	return plan
}

// x11CenterFrameOverParent centers a child outer frame over parentOuter in X11
// root coordinates and clamps the result within workArea when workArea is
// non-empty.
func x11CenterFrameOverParent(parentOuter, workArea x11Rect, outerW, outerH uint32) x11Point {
	cw := int32(outerW)
	ch := int32(outerH)
	x := int32(math.Round(float64(parentOuter.x) + float64(parentOuter.width-cw)/2.0))
	y := int32(math.Round(float64(parentOuter.y) + float64(parentOuter.height-ch)/2.0))
	if workArea.width > 0 && workArea.height > 0 {
		if cw <= workArea.width {
			x = max(workArea.x, min(x, workArea.x+workArea.width-cw))
		} else {
			x = workArea.x
		}
		if ch <= workArea.height {
			y = max(workArea.y, min(y, workArea.y+workArea.height-ch))
		} else {
			y = workArea.y
		}
	}
	return x11Point{x: x, y: y}
}
