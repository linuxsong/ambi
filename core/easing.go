package core

import (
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
