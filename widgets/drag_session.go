package widgets

import (
	"math"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

const (
	defaultSliderKnobSize  float32 = 16
	defaultSliderCrossSize float32 = 20
	defaultSliderMinLength float32 = 60
	defaultSliderTrackSize float32 = 4
	sliderPillRadius       float32 = 9999
)

var defaultCursorStyle = core.NewStyle().Cursor(core.CursorDefault).Build()

func buildDecorativeIcon(icon core.Element) core.Element {
	return core.IgnorePointer(core.WithSemantics(hiddenSem, core.Div(icon).ExcludeFocus(true).Style(
		core.NewStyle().Row().AlignItems(core.Center).Shrink(0).Build(),
	)))
}

// pointerDragSession tracks one active primary-pointer capture and releases its
// handle deterministically when mode changes or the dragged pair drifts.
type pointerDragSession struct {
	active      bool
	seq         uint64
	pointerID   core.PointerID
	pointerType core.PointerType
	handle      core.CaptureHandle
}

func (d *pointerDragSession) begin(
	cx *core.Cx,
	ev core.PointerEvent,
	onLost func(*core.Cx, uint64),
) bool {
	if d.active {
		return false
	}
	nextSeq := d.seq + 1
	h := cx.CapturePointer(ev.Target, ev.PointerID, func(ecx *core.Cx) {
		onLost(ecx, nextSeq)
	})
	if !h.Valid() {
		return false
	}
	d.active = true
	d.seq = nextSeq
	d.pointerID = ev.PointerID
	d.pointerType = ev.Type
	d.handle = h
	return true
}

func (d *pointerDragSession) matchesPointer(ev core.PointerEvent) bool {
	return d.active && ev.PointerID == d.pointerID && ev.Type == d.pointerType
}

func (d *pointerDragSession) matchesToken(tok uint64) bool {
	return d.active && d.seq == tok
}

func (d *pointerDragSession) finish() {
	d.active = false
	d.handle = core.CaptureHandle{}
}

func (d *pointerDragSession) release(cx *core.Cx) {
	h := d.handle
	d.finish()
	if h.Valid() {
		cx.ReleasePointer(h)
	}
}

// disambiguateKeyUnique picks a key absent from used, appending "\x00#<n>" suffixes
// until an unused candidate is found, and records it in used.
func disambiguateKeyUnique(base string, used map[string]struct{}, seen map[string]int) string {
	if _, exists := used[base]; !exists {
		used[base] = struct{}{}
		return base
	}
	n := seen[base]
	if n == 0 {
		n = 1
	}
	for {
		cand := base + "\x00#" + strconv.Itoa(n)
		n++
		if _, exists := used[cand]; !exists {
			seen[base] = n
			used[cand] = struct{}{}
			return cand
		}
	}
}

// disambiguateKeys returns an injective slice preserving the first occurrence of
// every original key before resolving duplicates against the full used set.
func disambiguateKeys(bases []string) []string {
	out := make([]string, len(bases))
	used := make(map[string]struct{}, len(bases))
	isDup := make([]bool, len(bases))
	for i, base := range bases {
		if _, exists := used[base]; exists {
			isDup[i] = true
			continue
		}
		used[base] = struct{}{}
		out[i] = base
	}
	seen := make(map[string]int)
	for i, base := range bases {
		if isDup[i] {
			out[i] = disambiguateKeyUnique(base, used, seen)
		}
	}
	return out
}

func isFiniteFloat32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func normalizeSliderBounds(lo, hi float32) (float32, float32) {
	lo = sanitizeFinite(lo)
	hi = sanitizeFinite(hi)
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

func normalizeSliderStep(step float32) float32 {
	step = sanitizeFinite(step)
	if step < 0 {
		return 0
	}
	return step
}

func clampSliderValue(v, lo, hi float32) float32 {
	v64 := float64(v)
	if math.IsNaN(v64) || math.IsInf(v64, -1) || v <= lo {
		return lo
	}
	if math.IsInf(v64, 1) || v >= hi {
		return hi
	}
	if v == 0 {
		return 0
	}
	return v
}

func clampFloat64ToRange(v float64, lo, hi float32) float32 {
	if math.IsNaN(v) || v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	if v == 0 {
		return 0
	}
	return float32(v)
}

func clampFloat64ToRangeFloor(v float64, lo, hi float32) float32 {
	if math.IsNaN(v) || v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	res := float32(v)
	if float64(res) > v {
		res = math.Nextafter32(res, lo)
	}
	if res < lo {
		return lo
	}
	if res == 0 {
		return 0
	}
	return res
}

func clampFloat64ToRangeCeil(v float64, lo, hi float32) float32 {
	if math.IsNaN(v) || v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	res := float32(v)
	if float64(res) < v {
		res = math.Nextafter32(res, hi)
	}
	if res > hi {
		return hi
	}
	if res == 0 {
		return 0
	}
	return res
}

func sliderSpan(lo, hi float32) float64 {
	return float64(hi) - float64(lo)
}

func sliderFraction(v, lo, hi float32) float32 {
	span := sliderSpan(lo, hi)
	if span <= 0 {
		return 0
	}
	return clamp01(float32(sliderSpan(lo, v) / span))
}

// gridPointLE32 returns the largest float32 grid point origin+k*step <= limit, clamped to [lo, hi].
func gridPointLE32(origin, s float64, limit, lo, hi float32) float32 {
	k := math.Floor((float64(limit) - origin) / s)
	if float32(origin+(k+1)*s) <= limit {
		k++
	} else if float32(origin+k*s) > limit {
		k--
	}
	return clampFloat64ToRange(origin+k*s, lo, hi)
}

// gridPointGE32 returns the smallest float32 grid point origin+k*step >= limit, clamped to [lo, hi].
func gridPointGE32(origin, s float64, limit, lo, hi float32) float32 {
	k := math.Ceil((float64(limit) - origin) / s)
	if float32(origin+(k-1)*s) >= limit {
		k--
	} else if float32(origin+k*s) < limit {
		k++
	}
	return clampFloat64ToRange(origin+k*s, lo, hi)
}

func stepGridAdjust(cur, lo, hi, step float32, dir int, page bool) float32 {
	o, s := float64(lo), float64(step)
	cur64 := float64(cur)
	stepsPerPage := float64(1)
	if page {
		stepsPerPage = max(1, math.Round((sliderSpan(lo, hi)/10)/s))
	}
	if dir < 0 {
		k := math.Floor((cur64 - o) / s)
		if float32(o+(k+1)*s) < cur {
			k++
		}
		if page {
			if float32(o+k*s) >= cur {
				k -= stepsPerPage
			} else {
				k -= stepsPerPage - 1
			}
			return clampFloat64ToRange(o+k*s, lo, hi)
		}
		res := clampFloat64ToRange(o+k*s, lo, hi)
		if res >= cur {
			res = clampFloat64ToRange(o+(k-1)*s, lo, hi)
		}
		return res
	}
	k := math.Ceil((cur64 - o) / s)
	if float32(o+(k-1)*s) > cur {
		k--
	}
	if page {
		if float32(o+k*s) <= cur {
			k += stepsPerPage
		} else {
			k += stepsPerPage - 1
		}
		return clampFloat64ToRange(o+k*s, lo, hi)
	}
	res := clampFloat64ToRange(o+k*s, lo, hi)
	if res <= cur {
		res = clampFloat64ToRange(o+(k+1)*s, lo, hi)
	}
	return res
}

func sliderStepAdjust(cur, lo, hi, step float32, dir int, page bool) float32 {
	if dir == 0 || hi <= lo {
		return cur
	}
	if dir < 0 && cur <= lo {
		return lo
	}
	if dir > 0 && cur >= hi {
		return hi
	}
	var res float32
	if step > 0 {
		res = stepGridAdjust(cur, lo, hi, step, dir, page)
	} else {
		delta := sliderSpan(lo, hi) / 100
		if page {
			delta = sliderSpan(lo, hi) / 10
		}
		res = clampFloat64ToRange(float64(cur)+float64(dir)*delta, lo, hi)
	}
	// Guarantee directed single-ULP progress when grid rounding stalls or reverses.
	if dir < 0 && res >= cur {
		if cur > lo {
			res = math.Nextafter32(cur, lo)
		}
	}
	if dir > 0 && res <= cur {
		if cur < hi {
			res = math.Nextafter32(cur, hi)
		}
	}
	return res
}

func snapSliderValue(v, origin, lo, hi, step float32) float32 {
	v64 := float64(v)
	if math.IsNaN(v64) {
		return lo
	}
	if math.IsInf(v64, -1) || v <= lo {
		return lo
	}
	if math.IsInf(v64, 1) || v >= hi {
		return hi
	}
	if step > 0 {
		o, s := float64(origin), float64(step)
		v64 = o + math.Round((v64-o)/s)*s
	}
	return clampFloat64ToRange(v64, lo, hi)
}

func snapRangeGridClamped(v, origin, lo, hi, boundLo, boundHi, step float32, roundUpOnLo bool) float32 {
	v64 := float64(v)
	if math.IsNaN(v64) {
		return lo
	}
	// Hard physical slider endpoints take precedence over non-divisible grid steps;
	// dynamic MinGap limits must still snap to the step grid.
	if v <= boundLo && lo <= boundLo {
		return lo
	}
	if v >= boundHi && hi >= boundHi {
		return hi
	}
	if step <= 0 || hi <= lo {
		return clampFloat64ToRange(v64, lo, hi)
	}
	o, s := float64(origin), float64(step)
	cand := o + math.Round((v64-o)/s)*s
	cand32 := float32(cand)
	if !roundUpOnLo && cand32 > hi && hi < boundHi {
		return gridPointLE32(o, s, hi, lo, hi)
	}
	if roundUpOnLo && cand32 < lo && lo > boundLo {
		return gridPointGE32(o, s, lo, lo, hi)
	}
	return clampFloat64ToRange(cand, lo, hi)
}

func sliderPointerValueWithKnob(at, span, lo, hi, knob float32) float32 {
	if span <= 0 {
		return lo
	}
	frac := (float64(at) - float64(knob)/2) / float64(span)
	if math.IsNaN(frac) {
		return lo
	}
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	return clampFloat64ToRange(float64(lo)+frac*sliderSpan(lo, hi), lo, hi)
}

func sliderAxisWithKnob(
	local core.Point,
	size core.Size,
	delta core.Point,
	vertical bool,
	dir core.LayoutDirection,
	knob float32,
) (at, span, axisDelta float32) {
	if vertical {
		return size.Height - local.Y, size.Height - knob, -delta.Y
	}
	if dir == core.LayoutDirectionRightToLeft {
		return size.Width - local.X, size.Width - knob, -delta.X
	}
	return local.X, size.Width - knob, delta.X
}

func sliderKeyValue(
	ev core.KeyEvent,
	v, lo, hi, step float32,
	vertical bool,
	dir core.LayoutDirection,
) (float32, bool) {
	if ev.Modifiers != core.ModifierNone {
		return v, false
	}
	key := ev.Key
	if !vertical {
		key = logicalHorizontalKey(dir, key)
	}
	switch key {
	case core.KeyLeft, core.KeyDown:
		return sliderStepAdjust(v, lo, hi, step, -1, false), true
	case core.KeyRight, core.KeyUp:
		return sliderStepAdjust(v, lo, hi, step, 1, false), true
	case core.KeyPageDown:
		return sliderStepAdjust(v, lo, hi, step, -1, true), true
	case core.KeyPageUp:
		return sliderStepAdjust(v, lo, hi, step, 1, true), true
	case core.KeyHome:
		return lo, true
	case core.KeyEnd:
		return hi, true
	default:
		return v, false
	}
}

func parseSemanticFloat32(raw string) (float32, bool) {
	parsed, err := strconv.ParseFloat(raw, 32)
	if err != nil {
		return 0, false
	}
	v := float32(parsed)
	if !isFiniteFloat32(v) {
		return 0, false
	}
	if v == 0 {
		return 0, true
	}
	return v, true
}

func formatFloat32(v float32) string {
	return strconv.FormatFloat(float64(sanitizeFinite(v)), 'f', -1, 32)
}

func sliderMetrics(sz core.ControlSize) (knob, cross float32) {
	switch sz {
	case core.ControlSizeCompact:
		return 14, 18
	case core.ControlSizeLarge:
		return 18, 24
	default:
		return defaultSliderKnobSize, defaultSliderCrossSize
	}
}

func buildSliderAxisStyle(vertical bool, cross float32, disabled, readOnly bool) core.Style {
	sb := core.NewStyle().AlignItems(core.Stretch).FocusRing(core.FocusRingAuto)
	if vertical {
		sb.ColumnReverse().MinWidth(cross).MinHeight(defaultSliderMinLength)
	} else {
		sb.Row().MinHeight(cross).MinWidth(defaultSliderMinLength)
	}
	if disabled || readOnly {
		sb.Cursor(core.CursorDefault)
	} else {
		sb.Cursor(core.CursorPointer)
	}
	sb.DisabledFunc(func(s *core.StyleBuilder) {
		s.Opacity(0.5).Cursor(core.CursorDefault)
	})
	return sb.Build()
}

func buildSliderTrackBoxStyle(vertical bool, cross float32) core.Style {
	sb := core.NewStyle().Grow(1).Shrink(1).AlignItems(core.Center)
	if vertical {
		return sb.ColumnReverse().MinWidth(cross).MinHeight(0).Build()
	}
	return sb.Row().MinHeight(cross).MinWidth(0).Build()
}

func buildSliderTrackPart(grow float32, color core.Color, vertical bool, rounded bool) core.Element {
	if grow < 0 || !isFiniteFloat32(grow) {
		grow = 0
	}
	sb := core.NewStyle().Grow(grow).Basis(0).Background(color)
	if vertical {
		sb.Width(defaultSliderTrackSize)
	} else {
		sb.Height(defaultSliderTrackSize)
	}
	if rounded {
		sb.Radius(sliderPillRadius)
	}
	return core.IgnorePointer(core.Div().Style(sb.Build()))
}

func buildSliderThumbStyle(knob float32, border core.Color) core.Style {
	return core.NewStyle().
		Width(knob).Height(knob).Shrink(0).
		Radius(sliderPillRadius).
		Background(core.ColorKnob).
		Border(1, border).
		Elevation(core.ElevationRaised).
		Build()
}

func tabsChevronDownCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		path := core.NewPath().
			MoveTo(w*0.24, h*0.36).
			LineTo(w*0.50, h*0.64).
			LineTo(w*0.76, h*0.36)
		stroke := core.Stroke{
			Width: max(float32(1.4), w*0.12),
			Cap:   core.CapRound,
			Join:  core.JoinRound,
		}
		p.StrokePath(path, stroke, p.TextColor().Color())
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func closeCrossCanvas(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	c := core.Canvas(func(p *core.Painter) {
		sz := p.Size()
		w, h := sz.Width, sz.Height
		stroke := core.Stroke{
			Width: max(float32(1.3), min(w, h)*0.12),
			Cap:   core.CapRound,
		}
		col := p.TextColor().Color()
		p.StrokeLine(w*0.28, h*0.28, w*0.72, h*0.72, stroke, col)
		p.StrokeLine(w*0.72, h*0.28, w*0.28, h*0.72, stroke, col)
	}).Style(st)
	return core.WithSemantics(hiddenSem, core.IgnorePointer(c))
}

func sliderOrientation(vertical bool) core.SemanticOrientation {
	if vertical {
		return core.OrientationVertical
	}
	return core.OrientationHorizontal
}

func shouldStartPrimaryDrag(ev core.PointerEvent, disabled, readOnly bool) bool {
	return !disabled && !readOnly && ev.Primary && ev.Button == core.PointerButtonPrimary
}
