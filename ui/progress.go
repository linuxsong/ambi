package ui

import (
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

// RoleProgressBar is the semantic role of ProgressBar and Spinner. A
// determinate bar reports its fraction (0 to 1) as the value.
const RoleProgressBar Role = "progressbar"

// ProgressElement shows how far an operation has come. Create it with
// ProgressBar().
type ProgressElement struct {
	base
	value         float32
	indeterminate bool
}

func (*ProgressElement) isElement() {}

// ProgressBar returns a horizontal bar filled to value, a fraction from 0
// to 1 (clamped). In a column it stretches to the column's width; in a
// row give it Grow or Width. Its default minimum width is 40. Set Width
// to override it or MinWidth(0) to let the parent size it below that minimum.
func ProgressBar(value float32) *ProgressElement { return &ProgressElement{value: value} }

// Indeterminate shows activity of unknown length instead of the value: a
// segment sweeping across the track. It requests frames only while it is
// visible.
func (p *ProgressElement) Indeterminate() *ProgressElement { p.indeterminate = true; return p }

// ID names the element so tests and Agents can find it.
func (p *ProgressElement) ID(id string) *ProgressElement { p.id = id; return p }

// Label sets the semantic label (what is in progress).
func (p *ProgressElement) Label(label string) *ProgressElement {
	p.label, p.hasLabel = label, true
	return p
}

// indicatorClock returns the time an animated indicator shows and whether
// it animates. Headless windows without a manual clock have no frame
// driver: their indicators stand still (screenshots are deterministic).
func (b *builder) indicatorClock() (time.Duration, bool) {
	a := b.w.app
	if a.plat == nil && a.clock == nil {
		return 0, false
	}
	return time.Duration(b.now.UnixNano()), true
}

// phase returns the position in [0, 1) within a cycle of length period.
func phase(t, period time.Duration) float32 {
	return float32(t%period) / float32(period)
}

const progressSweep = 1500 * time.Millisecond

// indicator is an animated activity indicator. Its moving parts are drawn
// by paint from the frame clock, not built as child elements, so frames
// that only advance indicators repaint the presented frame without
// building or laying out the window again (D200).
type indicator struct {
	spinner bool
	color   Color
	size    float32 // spinner diameter
}

func (p *ProgressElement) lowerFrame(b *builder, scope string) (*DivElement, bool) {
	th := b.th
	d := &DivElement{base: p.base}
	d.role = RoleProgressBar
	def := &Style{}
	def.Row().Height(6).MinWidth(40).Radius(pillRadius).Background(th.Border).OverflowHidden()
	d.defaults = def
	if p.indeterminate {
		_, animates := b.indicatorClock()
		d.ind = &indicator{color: th.Accent}
		return d, animates
	}
	part := func(grow float32) *DivElement { return Div().Grow(grow).Basis(0) }
	v := p.value
	if v != v { // NaN
		v = 0
	}
	v = max(0, min(1, v))
	d.ownAttrs().value = formatValue(v)
	d.children = []Element{part(v).Radius(pillRadius).Background(th.Accent), part(1 - v)}
	return d, false
}

// easeInOut is a smooth (sine) curve on [0, 1].
func easeInOut(t float32) float32 { return float32(0.5 - 0.5*math.Cos(math.Pi*float64(t))) }

// SpinnerElement is a small circular activity indicator. Create it with
// Spinner().
type SpinnerElement struct {
	base
}

func (*SpinnerElement) isElement() {}

// Spinner returns an activity indicator for work of unknown length. Its
// diameter is its Size (default 16) and its color the TextColor (default
// the theme accent). It requests frames only while it is visible.
func Spinner() *SpinnerElement { return &SpinnerElement{} }

// ID names the element so tests and Agents can find it.
func (s *SpinnerElement) ID(id string) *SpinnerElement { s.id = id; return s }

// Label sets the semantic label (what is in progress).
func (s *SpinnerElement) Label(label string) *SpinnerElement {
	s.label, s.hasLabel = label, true
	return s
}

const (
	spinnerDots   = 8
	spinnerPeriod = 800 * time.Millisecond
)

func (s *SpinnerElement) lowerFrame(b *builder, scope string) (*DivElement, bool) {
	size := float32(16)
	if s.style.set[0]&sWidth != 0 && s.style.width.kind == lenPx {
		size = s.style.width.v
	}
	c := b.th.Accent
	if s.style.set[0]&sTextColor != 0 {
		c = s.style.textColor
	}
	_, animates := b.indicatorClock()
	d := &DivElement{base: s.base}
	d.role = RoleProgressBar
	def := &Style{}
	def.Size(size).Shrink(0)
	d.defaults = def
	d.ind = &indicator{spinner: true, color: c, size: size}
	return d, animates
}

// indicatorPart is one painted part of an indicator at some clock: a
// rounded box and its color, before the opacity of the element.
type indicatorPart struct {
	box    Rect
	color  Color
	radius float32
}

// indicatorParts appends the parts of indicator n at the frame clock.
func (b *builder) indicatorParts(n *node, out []indicatorPart) []indicatorPart {
	ind := n.ind
	t, animates := b.indicatorClock()
	// snap rounds a logical coordinate to a physical pixel, as layout
	// rounds element edges.
	snap := func(v float32) float32 { return float32(math.Round(float64(v*b.scale))) / b.scale }
	if !ind.spinner {
		// A segment 30% wide sweeps from beyond the start edge to beyond
		// the end edge of the track.
		const w = 0.3
		ph := phase(t, progressSweep)
		if !animates {
			ph = 0.5 // still: the segment in the middle
		}
		x := easeInOut(ph)*(1+w) - w
		lo, hi := max(0, x), min(1, x+w)
		if n.ts.layoutDirection == LayoutDirectionRightToLeft {
			lo, hi = 1-hi, 1-lo
		}
		cb := n.contentBox()
		x0, x1 := snap(cb.X+lo*cb.Width), snap(cb.X+hi*cb.Width)
		if x1 <= x0 {
			return out
		}
		return append(out, indicatorPart{Rect{x0, cb.Y, x1 - x0, cb.Height}, ind.color, pillRadius})
	}
	// Dots on a circle: the brightest moves clockwise, the others fade
	// out behind it.
	// State styles and paint bindings resolve after lowering. Only a local
	// declaration overrides the spinner's default accent.
	color := ind.color
	if b.f != nil {
		if c, set := b.f.declaredTextColor(n); set {
			color = c
		}
	}
	head := int(phase(t, spinnerPeriod) * spinnerDots)
	size := ind.size
	dot := max(2, size/5)
	r := (size - dot) / 2
	dot, r = n.zoom*dot, n.zoom*r // under ContentTransforms
	o := n.paddingBox()
	for i := 0; i < spinnerDots; i++ {
		a := 2 * math.Pi * float64(i) / spinnerDots
		x := o.X + r + r*float32(math.Sin(a))
		y := o.Y + r - r*float32(math.Cos(a))
		age := (head - i + spinnerDots) % spinnerDots
		dc := color
		dc.A *= 1 - 0.8*float32(age)/spinnerDots
		x0, y0 := snap(x), snap(y)
		out = append(out, indicatorPart{Rect{x0, y0, snap(x+dot) - x0, snap(y+dot) - y0}, dc, dot / 2})
	}
	return out
}

// paintIndicator draws the moving parts of an indicator at the frame
// clock, inside n's clip, and records them on the frame (see
// indicatorsChanged).
func (b *builder) paintIndicator(sc *scene.Scene, n *node, opacity float32) {
	f := b.f
	from := len(f.indParts)
	f.indParts = b.indicatorParts(n, f.indParts)
	f.indNodes = append(f.indNodes, n)
	for _, p := range f.indParts[from:] {
		sc.AddQuad(scene.Quad{Bounds: b.phys(p.box), Fill: toSceneColor(p.color, opacity), Radii: scene.ScaleRadii(scene.UniformRadii(p.radius), b.scale*n.zoom)})
	}
}

// indicatorsChanged reports whether the indicators painted in f would look
// different at the current frame clock. A spinner changes ten times a
// second; the frames in between need not be painted or presented (D202).
func (w *windowRuntime) indicatorsChanged(f *frame) bool {
	b := &builder{w: w, f: f, scale: f.scale, now: w.now()}
	var parts []indicatorPart
	for _, n := range f.indNodes {
		parts = b.indicatorParts(n, parts)
	}
	return !slices.Equal(parts, f.indParts)
}
