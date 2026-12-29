package widgets

import (
	"fmt"
	"math"
	"time"

	"github.com/linuxsong/ambi/core"
)

const (
	progressSweepPeriod = 1500 * time.Millisecond
	spinnerPeriod       = 800 * time.Millisecond
	spinnerDots         = 8
)

var (
	progressRootStyle = core.NewStyle().Height(6).MinWidth(40).Radius(3).OverflowHidden().Build()
	fillParentCanvas  = core.NewStyle().WidthPercent(100).HeightPercent(100).Build()
)

func clamp01(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func isPositiveFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) && v > 0
}

func cyclePhase(now time.Time, period time.Duration) float32 {
	p := period.Nanoseconds()
	ns := ((now.UnixNano() % p) + p) % p
	return float32(float64(ns) / float64(p))
}

func easeInOutQuad(t float32) float32 {
	if t < 0.5 {
		return 2 * t * t
	}
	u := -2*t + 2
	return 1 - u*u/2
}

// ProgressBarElement configures a determinate or indeterminate linear progress bar.
type ProgressBarElement struct {
	common        commonConfig
	value         float32
	indeterminate bool
	color         core.Color
	hasColor      bool
	label         string
	hasLabel      bool
}

type progressBarProps struct {
	common        commonConfig
	value         float32
	indeterminate bool
	color         core.Color
	hasColor      bool
	label         string
	hasLabel      bool
}

// ProgressBar returns a determinate linear progress bar builder for value in [0, 1].
func ProgressBar(value float32) *ProgressBarElement {
	return &ProgressBarElement{value: value}
}

// Indeterminate switches the progress bar to continuous FrameClock-driven sweep mode.
func (e *ProgressBarElement) Indeterminate() *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.indeterminate = true
	return e
}

// Color sets an explicit indicator fill color (including core.Transparent).
func (e *ProgressBarElement) Color(c core.Color) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.color = c
	e.hasColor = true
	return e
}

// Label sets the explicit accessible label for the progress bar.
func (e *ProgressBarElement) Label(label string) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the progress bar root.
func (e *ProgressBarElement) Style(styles ...core.Style) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the progress bar root.
func (e *ProgressBarElement) Paint(b core.PaintBindings) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the progress bar root node.
func (e *ProgressBarElement) Ref(r *core.Ref) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the progress bar root as privacy-sensitive.
func (e *ProgressBarElement) Private() *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the progress bar root.
func (e *ProgressBarElement) ID(id string) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the progress bar shell.
func (e *ProgressBarElement) ScopeID(scope string) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the progress bar shell.
func (e *ProgressBarElement) Key(key string) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the progress bar shell.
func (e *ProgressBarElement) GlobalKey(key core.GlobalKey) *ProgressBarElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func paintProgressBar(p *core.Painter, indeterminate bool, frac float32, fill core.Color) {
	sz := p.Size()
	if sz.Width <= 0 || sz.Height <= 0 {
		return
	}
	r := sz.Height / 2
	p.FillRoundedRect(0, 0, sz.Width, sz.Height, r, core.ColorBorder)
	rtl := p.LayoutDirection() == core.LayoutDirectionRightToLeft

	if !indeterminate {
		if frac <= 0 {
			return
		}
		w := sz.Width * frac
		x := float32(0)
		if rtl {
			x = sz.Width - w
		}
		p.FillRoundedRect(x, 0, w, sz.Height, r, fill)
		return
	}

	const segW float32 = 0.3
	ph := cyclePhase(core.AnimationTime(p), progressSweepPeriod)
	pos := easeInOutQuad(ph)*(1+segW) - segW
	lo := max(float32(0), pos)
	hi := min(float32(1), pos+segW)
	if rtl {
		lo, hi = 1-hi, 1-lo
	}
	if hi > lo {
		p.FillRoundedRect(lo*sz.Width, 0, (hi-lo)*sz.Width, sz.Height, r, fill)
	}
}

// Element freezes the ProgressBar builder into an immutable core.Element.
func (e *ProgressBarElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := progressBarProps{
		common:        e.common.freeze(),
		value:         e.value,
		indeterminate: e.indeterminate,
		color:         e.color,
		hasColor:      e.hasColor,
		label:         e.label,
		hasLabel:      e.hasLabel,
	}
	el := core.Func(func(*core.Cx) core.Element {
		frac := clamp01(p.value)
		fill := core.ColorAccent
		if p.hasColor {
			fill = p.color
		}
		indet := p.indeterminate
		canvas := core.Canvas(func(pt *core.Painter) {
			paintProgressBar(pt, indet, frac, fill)
		}).Style(fillParentCanvas)

		root := applyRootVisual(core.Div(canvas), progressRootStyle, p.common)
		sem := core.NewSemantics().Role(core.RoleProgressBar)
		if !indet {
			pct := int(math.Round(float64(frac * 100)))
			sem.Range(0, 1).Value(fmt.Sprintf("%g", frac)).ValueText(fmt.Sprintf("%d%%", pct))
		}
		if p.hasLabel {
			sem.Label(p.label)
		}
		return core.WithSemantics(sem.Build(), root)
	})
	return applyShellIdentity(el, p.common.ident)
}

// SpinnerElement configures a circular FrameClock-driven indeterminate spinner.
type SpinnerElement struct {
	common   commonConfig
	size     float32
	hasSize  bool
	color    core.Color
	hasColor bool
	label    string
	hasLabel bool
}

type spinnerProps struct {
	common   commonConfig
	size     float32
	hasSize  bool
	color    core.Color
	hasColor bool
	label    string
	hasLabel bool
}

// Spinner returns a circular indeterminate activity indicator builder.
func Spinner() *SpinnerElement {
	return &SpinnerElement{}
}

// Size sets an explicit diameter in logical pixels. Non-positive or non-finite
// values fall back to the active ControlSize metric.
func (e *SpinnerElement) Size(size float32) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.size = size
	e.hasSize = true
	return e
}

// Color sets an explicit indicator color (including core.Transparent).
func (e *SpinnerElement) Color(c core.Color) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.color = c
	e.hasColor = true
	return e
}

// Label sets the explicit accessible label for the spinner.
func (e *SpinnerElement) Label(label string) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Style appends custom styles onto the spinner root.
func (e *SpinnerElement) Style(styles ...core.Style) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the spinner root.
func (e *SpinnerElement) Paint(b core.PaintBindings) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the spinner root node.
func (e *SpinnerElement) Ref(r *core.Ref) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the spinner root as privacy-sensitive.
func (e *SpinnerElement) Private() *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the spinner root.
func (e *SpinnerElement) ID(id string) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the spinner shell.
func (e *SpinnerElement) ScopeID(scope string) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the spinner shell.
func (e *SpinnerElement) Key(key string) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the spinner shell.
func (e *SpinnerElement) GlobalKey(key core.GlobalKey) *SpinnerElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

func paintSpinner(p *core.Painter, color core.Color) {
	sz := p.Size()
	d := min(sz.Width, sz.Height)
	if d <= 0 {
		return
	}
	ph := cyclePhase(core.AnimationTime(p), spinnerPeriod)
	head := int(ph*spinnerDots) % spinnerDots
	dotR := max(float32(1), d/10)
	orbitR := (d - dotR*2) / 2
	cx, cy := sz.Width/2, sz.Height/2
	for i := range spinnerDots {
		angle := 2 * math.Pi * float64(i) / spinnerDots
		x := cx + orbitR*float32(math.Sin(angle))
		y := cy - orbitR*float32(math.Cos(angle))
		age := (head - i + spinnerDots) % spinnerDots
		alphaScale := 1 - 0.8*float32(age)/spinnerDots
		p.FillCircle(x, y, dotR, color.ScaleAlpha(alphaScale))
	}
}

// Element freezes the Spinner builder into an immutable core.Element.
func (e *SpinnerElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := spinnerProps{
		common:   e.common.freeze(),
		size:     e.size,
		hasSize:  e.hasSize,
		color:    e.color,
		hasColor: e.hasColor,
		label:    e.label,
		hasLabel: e.hasLabel,
	}
	el := core.Func(func(cx *core.Cx) core.Element {
		m := resolveControlMetrics(cx.Theme(), cx.ControlSize())
		sz := m.spinnerSize
		if p.hasSize && isPositiveFinite(p.size) {
			sz = p.size
		}
		color := core.ColorAccent
		if p.hasColor {
			color = p.color
		}
		canvas := core.Canvas(func(pt *core.Painter) {
			paintSpinner(pt, color)
		}).Style(fillParentCanvas)
		defStyle := core.NewStyle().Width(sz).Height(sz).Shrink(0).Build()
		root := applyRootVisual(core.Div(canvas), defStyle, p.common)
		sem := core.NewSemantics().Role(core.RoleProgressBar)
		if p.hasLabel {
			sem.Label(p.label)
		}
		return core.WithSemantics(sem.Build(), root)
	})
	return applyShellIdentity(el, p.common.ident)
}

func spinnerInheritTextColor(size float32) core.Element {
	st := core.NewStyle().Width(size).Height(size).Shrink(0).Build()
	return core.Canvas(func(pt *core.Painter) {
		paintSpinner(pt, pt.TextColor().Color())
	}).Style(st)
}
