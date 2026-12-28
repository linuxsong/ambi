package core

import (
	"math"
	"time"
	"unique"
)

const (
	// springDamping is the damping ratio of Spring (~3% overshoot).
	springDamping = 0.75
	maxBounce     = 0.9
)

// Easing selects how an animated value travels to a new target.
// Easings are comparable; the zero value is EaseOut.
type Easing struct {
	spec unique.Handle[easingSpec] // zero: EaseOut
}

type easingSpec struct {
	kind easingKind
	p    [4]float32 // cubic-bezier x1, y1, x2, y2 or spring damping ratio in p[0]
}

type easingKind uint8

const (
	easeKindOut easingKind = iota
	easeKindIn
	easeKindInOut
	easeKindLinear
	easeKindBezier
	easeKindSpring
)

// easePreset is stored in resolvedStyle.ease; easeCustom stores the handle in motionStyle.
type easePreset uint8

const (
	easeOutPreset easePreset = iota
	easeInPreset
	easeInOutPreset
	linearPreset
	springPreset
	easeCustom
)

var easingPresets = [...]Easing{
	easeOutPreset:   {},
	easeInPreset:    makeEasing(easingSpec{kind: easeKindIn}),
	easeInOutPreset: makeEasing(easingSpec{kind: easeKindInOut}),
	linearPreset:    makeEasing(easingSpec{kind: easeKindLinear}),
	springPreset:    makeEasing(easingSpec{kind: easeKindSpring, p: [4]float32{springDamping}}),
}

// Predefined easing curves.
var (
	// EaseOut starts fast and slows down at the end (the default).
	EaseOut = easingPresets[easeOutPreset]
	// EaseIn starts slowly and speeds up.
	EaseIn = easingPresets[easeInPreset]
	// EaseInOut starts and ends gently.
	EaseInOut = easingPresets[easeInOutPreset]
	// Linear moves at constant speed.
	Linear = easingPresets[linearPreset]
	// Spring follows a slightly underdamped spring (equivalent to SpringBounce(0.25)).
	Spring = easingPresets[springPreset]
)

func makeEasing(s easingSpec) Easing { return Easing{spec: unique.Make(s)} }

// CubicBezier returns CSS cubic-bezier(x1, y1, x2, y2).
// x1 and x2 are clamped to [0, 1]; y1 and y2 may overshoot.
// Non-finite arguments fall back to EaseOut.
func CubicBezier(x1, y1, x2, y2 float32) Easing {
	for _, v := range [...]float32{x1, y1, x2, y2} {
		if !isFinite(v) {
			return easingPresets[easeOutPreset]
		}
	}
	return makeEasing(easingSpec{
		kind: easeKindBezier,
		p: [4]float32{
			clamp01Finite(x1),
			normFiniteZero(y1),
			clamp01Finite(x2),
			normFiniteZero(y2),
		},
	})
}

// SpringBounce returns a spring whose overshoot scales with bounce in [0, 0.9]
// (damping ratio = 1 - bounce). Non-finite values are treated as 0.
func SpringBounce(bounce float32) Easing {
	b := normFiniteZero(bounce)
	if b < 0 {
		b = 0
	} else if b > maxBounce {
		b = maxBounce
	}
	return makeEasing(easingSpec{kind: easeKindSpring, p: [4]float32{1 - b}})
}

func (e Easing) preset() easePreset {
	for i, p := range easingPresets {
		if e == p {
			return easePreset(i)
		}
	}
	return easeCustom
}

func (e Easing) resolve() easingSpec {
	if e.spec == (unique.Handle[easingSpec]{}) {
		return easingSpec{kind: easeKindOut}
	}
	return e.spec.Value()
}

// eval evaluates the easing curve at normalized progress t in [0, 1].
// Non-positive or NaN inputs return 0; inputs >= 1 return 1.
func (e Easing) eval(t float32) float32 {
	tf := float64(t)
	if math.IsNaN(tf) || tf <= 0 {
		return 0
	}
	if tf >= 1 {
		return 1
	}
	spec := e.resolve()
	switch spec.kind {
	case easeKindLinear:
		return t
	case easeKindIn:
		return float32(tf * tf * tf)
	case easeKindInOut:
		if tf < 0.5 {
			return float32(4 * tf * tf * tf)
		}
		u := -2*tf + 2
		return float32(1 - u*u*u/2)
	case easeKindBezier:
		return float32(evalCubicBezier(spec.p, tf))
	case easeKindSpring:
		return float32(evalSpringNormalized(spec.p[0], tf))
	case easeKindOut:
		u := 1 - tf
		return float32(1 - u*u*u)
	default:
		u := 1 - tf
		return float32(1 - u*u*u)
	}
}

func evalCubicBezier(p [4]float32, x float64) float64 {
	x1, y1, x2, y2 := float64(p[0]), float64(p[1]), float64(p[2]), float64(p[3])
	cx := 3 * x1
	bx := 3*(x2-x1) - cx
	ax := 1 - cx - bx
	cy := 3 * y1
	by := 3*(y2-y1) - cy
	ay := 1 - cy - by
	const eps = 1e-7
	u, found := x, false
	for range 8 {
		d := ((ax*u+bx)*u+cx)*u - x
		if math.Abs(d) < eps {
			found = true
			break
		}
		dx := (3*ax*u+2*bx)*u + cx
		if math.Abs(dx) < 1e-6 {
			break
		}
		u -= d / dx
	}
	if !found || u < 0 || u > 1 {
		u = bisectCubicBezierU(ax, bx, cx, x, eps)
	}
	return ((ay*u+by)*u + cy) * u
}

func bisectCubicBezierU(ax, bx, cx, x, eps float64) float64 {
	lo, hi := 0.0, 1.0
	u := x
	for range 64 {
		d := ((ax*u+bx)*u+cx)*u - x
		if math.Abs(d) < eps {
			break
		}
		if d > 0 {
			hi = u
		} else {
			lo = u
		}
		u = (lo + hi) / 2
	}
	return u
}

func evalSpringNormalized(damping float32, t float64) float64 {
	zeta := float64(damping)
	if !isFinite(damping) || zeta <= 0 {
		zeta = springDamping
	} else if zeta > 1 {
		zeta = 1
	}
	w0 := 2 * math.Pi
	if 1-zeta < 1e-3 {
		return 1 - (1+w0*t)*math.Exp(-w0*t)
	}
	a := zeta * w0
	wd := w0 * math.Sqrt(1-zeta*zeta)
	d := math.Exp(-a * t)
	return 1 - d*(math.Cos(wd*t)+(a/wd)*math.Sin(wd*t))
}

const timingInstant time.Duration = -1

// Timing is the complete timing configuration for an enter/exit or value animation.
// Timing is an opaque, comparable 24-byte value type whose zero value resolves to
// Theme.DurationMedium, zero delay, and EaseOut.
// Call Duration(0) to request an explicit 0 ms (instant) duration.
type Timing struct {
	easing   Easing
	duration time.Duration // 0: Theme.DurationMedium; timingInstant (-1): explicit 0 ms; > 0: explicit duration
	delay    time.Duration // >= 0
}

// Duration returns a copy of t with its animation duration or spring response period set to d.
// Non-positive values select an explicit 0 ms (instant) duration, distinct from the zero value Timing{}.
func (t Timing) Duration(d time.Duration) Timing {
	if d <= 0 {
		t.duration = timingInstant
		return t
	}
	t.duration = d
	return t
}

// Delay returns a copy of t with its start delay set to d.
// Negative values are clamped to 0.
func (t Timing) Delay(d time.Duration) Timing {
	t.delay = max(0, d)
	return t
}

// Ease returns a copy of t with its easing curve set to e.
func (t Timing) Ease(e Easing) Timing {
	t.easing = e
	return t
}

// Motion describes the starting pose for Enter or ending pose for Exit animations.
type Motion struct {
	Opacity float32
	X, Y    float32
	// Scale is relative size; 0, 1, negative, NaN, and infinite values do not scale.
	Scale float32
}

func sanitizeMotion(m Motion) Motion {
	m.Opacity = clamp01Finite(m.Opacity)
	m.X = normFiniteZero(m.X)
	m.Y = normFiniteZero(m.Y)
	if !isFinite(m.Scale) || m.Scale <= 0 {
		m.Scale = 0
	}
	return m
}

// Fade enters or exits by fading only.
var Fade = Motion{}
