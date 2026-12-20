package ui

import (
	"math"
	"time"
	"unique"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// Easing selects how an animated value travels to a new target (see
// Style.Ease and Timing). Easings are comparable: CubicBezier and
// SpringBounce curves with the same arguments are equal, though a preset
// need not equal a custom curve of the same shape. The zero value is
// EaseOut.
type Easing struct {
	spec unique.Handle[easingSpec] // zero: EaseOut
}

// easingSpec is the shape of an Easing.
type easingSpec struct {
	kind easingKind
	// p are the parameters: x1, y1, x2, y2 of a CubicBezier, the damping
	// ratio of a spring.
	p [4]float32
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

// easePreset is Style.ease: the index of a preset in easingPresets, or
// easeCustom for a curve kept in Style.motion.
type easePreset uint8

const (
	easeOutPreset easePreset = iota
	easeInPreset
	easeInOutPreset
	linearPreset
	springPreset
	easeCustom
)

// easingPresets are the preset curves by easePreset, independent of the
// exported variables, which a program could reassign.
var easingPresets = [...]Easing{
	easeOutPreset:   {},
	easeInPreset:    makeEasing(easingSpec{kind: easeKindIn}),
	easeInOutPreset: makeEasing(easingSpec{kind: easeKindInOut}),
	linearPreset:    makeEasing(easingSpec{kind: easeKindLinear}),
	springPreset:    makeEasing(easingSpec{kind: easeKindSpring, p: [4]float32{springDamping}}),
}

// Easing curves.
var (
	// EaseOut starts fast and slows down at the end (the default): quick
	// feedback for hover, press, enter and exit.
	EaseOut = easingPresets[easeOutPreset]
	// EaseIn starts slowly and speeds up, the reverse of EaseOut: for
	// elements leaving the screen.
	EaseIn = easingPresets[easeInPreset]
	// EaseInOut starts and ends gently: for elements travelling across
	// the screen.
	EaseInOut = easingPresets[easeInOutPreset]
	// Linear moves at constant speed.
	Linear = easingPresets[linearPreset]
	// Spring follows a slightly underdamped spring whose response (period)
	// is the Transition duration: it overshoots a little, settles by
	// itself, and keeps its momentum when the target changes mid-flight.
	// It is SpringBounce(0.25).
	Spring = easingPresets[springPreset]
)

func makeEasing(s easingSpec) Easing { return Easing{unique.Make(s)} }

// CubicBezier returns the curve of CSS cubic-bezier(x1, y1, x2, y2): a
// Bézier curve from (0, 0) to (1, 1) with control points (x1, y1) and
// (x2, y2), giving the progress (y) at each fraction of the duration (x).
// x1 and x2 are clamped to [0, 1]; y1 and y2 may lie outside [0, 1], for
// a curve that overshoots. If any argument is NaN or infinite it returns
// EaseOut.
func CubicBezier(x1, y1, x2, y2 float32) Easing {
	for _, v := range [...]float32{x1, y1, x2, y2} {
		if !finite(v) {
			return easingPresets[easeOutPreset]
		}
	}
	return makeEasing(easingSpec{kind: easeKindBezier, p: [4]float32{clamp01(x1), y1, clamp01(x2), y2}})
}

// SpringBounce returns a spring, like Spring, that overshoots by bounce:
// 0 settles without overshooting (critically damped), and larger values,
// up to 0.9, bounce more (the damping ratio is 1 - bounce). The duration
// (Transition or Timing.Duration) is its response, the period it would
// have without damping. Values outside [0, 0.9] are clamped, and NaN and
// infinite values are taken as 0.
func SpringBounce(bounce float32) Easing {
	b := clampf(finiteOr(bounce, 0), 0, 0.9)
	return makeEasing(easingSpec{kind: easeKindSpring, p: [4]float32{1 - b}})
}

// resolve returns e's shape.
func (e Easing) resolve() easingSpec {
	if e.spec == (unique.Handle[easingSpec]{}) {
		return easingSpec{}
	}
	return e.spec.Value()
}

// preset returns the Style.ease value of e.
func (e Easing) preset() easePreset {
	for i, p := range easingPresets {
		if e == p {
			return easePreset(i)
		}
	}
	return easeCustom
}

// Timing is the complete timing of an animation (Style.EnterTiming,
// Style.ExitTiming, Animated). The zero value Timing{} uses
// Theme.DurationMedium (200 ms) with EaseOut and does not wait—unlike
// [Style.Transition](0), which explicitly disables transitions with zero
// timers (see [Style.Transition] and docs/GUIDE.md).
type Timing struct {
	// Duration is the length of the animation, or the response of a
	// spring; 0 and negative values use Theme.DurationMedium.
	Duration time.Duration
	// Delay postpones the start, as Style.Delay does; negative values are
	// taken as 0.
	Delay  time.Duration
	Easing Easing
}

// resolve returns the timing t describes.
func (t Timing) resolve(th *Theme) timing {
	d := t.Duration
	if d <= 0 {
		d = th.durationMedium()
	}
	return timing{curve: curve{ease: t.Easing, dur: d}, delay: max(0, t.Delay)}
}

// Motion is the look an element enters from or exits to (Style.Enter,
// Style.Exit): its opacity, an offset from its layout position in logical
// pixels, and a scale about its EffectOrigin. The zero value, Fade, is
// fully transparent in place; Motion{Y: 8} also slides 8px;
// Motion{Opacity: 1, X: -24} only slides; Motion{Scale: 0.95} also grows
// from 95%. The opacity applies to the element and its descendants as one
// composited group.
type Motion struct {
	Opacity float32
	X, Y    float32
	// Scale is the size relative to the normal one: 0 and 1 do not scale,
	// and neither do negative, NaN and infinite values.
	Scale float32
}

// motionScale returns the scale of m, 1 when it does not scale.
func motionScale(m Motion) float32 {
	k := float64(m.Scale)
	if !(k > 0) || math.IsInf(k, 0) {
		return 1
	}
	return m.Scale
}

// Fade enters or exits by fading only.
var Fade = Motion{}

// popupEnter is how built-in menus and option lists enter, growing from
// their top edge (D1125).
var popupEnter = Motion{Y: -4, Scale: 0.97}

const (
	// springDamping is the damping ratio of Spring: about 3% overshoot.
	springDamping = 0.75
	// Settling thresholds per kind of value.
	colorEps    = 1.0 / 512
	layoutEps   = 0.05 // logical px
	progressEps = 1.0 / 512
	// effectEps is a quarter pixel at 1000 px from the effect origin.
	effectEps = 1.0 / 4096
)

// curve is the shape and length of an animation.
type curve struct {
	ease Easing
	dur  time.Duration // 0: instant
}

// timing is the resolved timing of an animation: its curve, after delay.
type timing struct {
	curve
	delay time.Duration
}

// timingOf returns the timing of a node's color and opacity transitions.
func (b *builder) timingOf(s *Style) timing {
	if b.motionMode == platform.MotionInstant {
		return timing{}
	}
	return styleTiming(s, b.th, Easing{})
}

func styleTiming(s *Style, th *Theme, ease Easing) timing {
	var d time.Duration
	if s.set[0]&sTransition != 0 {
		d = seconds(s.transition)
	} else {
		d = th.durationMedium()
	}
	if s.set[0]&sEase != 0 {
		ease = s.easing()
	}
	t := timing{curve: curve{ease: ease, dur: max(0, d)}}
	if s.set[0]&sDelay != 0 {
		t.delay = seconds(s.delay)
	}
	return t
}

// enterTiming returns the timing of a node's Enter.
func (b *builder) enterTiming(s *Style) timing {
	if s.set[0]&sEnterTiming == 0 || b.motionMode == platform.MotionInstant {
		return b.timingOf(s)
	}
	return s.motionValues().enter.resolve(b.th)
}

// exitTiming keeps the declared timing so the mode on the frame that
// removes the element determines whether its Exit plays.
func exitTiming(s *Style, th *Theme) timing {
	if s.set[0]&sExitTiming == 0 {
		return styleTiming(s, th, Easing{})
	}
	return s.motionValues().exit.resolve(th)
}

// visibleMotion keeps only the fade in the mode that suppresses movement.
func (b *builder) visibleMotion(m Motion) Motion {
	if b.motionMode == platform.MotionWithoutMovement {
		if m.Opacity == 1 && (m.X != 0 || m.Y != 0 || motionScale(m) != 1) {
			m.Opacity = 0
		}
		m.X, m.Y, m.Scale = 0, 0, 0
	}
	return m
}

// seconds converts a Style duration to whole microseconds: ms/1000 in
// float32 is not exact.
func seconds(v float32) time.Duration {
	return time.Duration(math.Round(float64(v)*1e6)) * time.Microsecond
}

// at returns the progress of a timed curve (not a spring) at the fraction
// t of its duration.
func (e easingSpec) at(t float64) float64 {
	switch e.kind {
	case easeKindLinear:
		return t
	case easeKindIn:
		return t * t * t
	case easeKindInOut:
		if t < 0.5 {
			return 4 * t * t * t
		}
		u := -2*t + 2
		return 1 - u*u*u/2
	case easeKindBezier:
		return bezierAt(e.p, t)
	}
	u := 1 - t
	return 1 - u*u*u
}

// bezierAt returns the y of the CubicBezier with control points p where
// its x is x, in [0, 1]: Newton's method on x(u), falling back to
// bisection, which always converges because x1 and x2 in [0, 1] make x
// increase with u.
func bezierAt(p [4]float32, x float64) float64 {
	if x <= 0 || x >= 1 {
		return x
	}
	x1, y1, x2, y2 := float64(p[0]), float64(p[1]), float64(p[2]), float64(p[3])
	// Polynomial coefficients: x(u) = ((ax*u + bx)*u + cx)*u.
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
		lo, hi := 0.0, 1.0
		u = x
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
	}
	return ((ay*u+by)*u + cy) * u
}

type vec4 [4]float32

// motionFloat bounds overshoot and spring velocity before a sample can
// become the starting point for a later retarget.
func motionFloat(x float64) float32 {
	return float32(min(max(x, -math.MaxFloat32), math.MaxFloat32))
}

func interpolate(from, to vec4, progress float64) (v vec4) {
	for i := range v {
		start := float64(from[i])
		v[i] = motionFloat(start + (float64(to[i])-start)*progress)
	}
	return v
}

// channel animates up to four values toward a target that may change at
// any time: a new target starts from the currently displayed value (and,
// for springs, its velocity). The value is a pure function of the clock,
// so frames are deterministic under a manual clock.
type channel struct {
	from, to, vel vec4 // vel: velocity at start (springs), per second
	start, end    time.Time
	cv            curve
	init          bool
}

// snap jumps to v without animating.
func (c *channel) snap(v vec4, now time.Time) {
	*c = channel{from: v, to: v, start: now, end: now, init: true}
}

type channelState uint8

const (
	channelIdle channelState = iota
	channelMoving
	channelDelayed
)

// value returns the value, velocity and sampling state at now.
// Before the start (while waiting for Delay) it holds c.from and reports
// channelDelayed when the channel has a transition starting at c.start.
func (c *channel) value(now time.Time) (v, vel vec4, state channelState) {
	if !now.Before(c.end) {
		return c.to, vec4{}, channelIdle
	}
	if now.Before(c.start) {
		if c.init && (c.start.Before(c.end) || c.from != c.to) {
			return c.from, vec4{}, channelDelayed
		}
		return c.from, vec4{}, channelIdle
	}
	t := now.Sub(c.start).Seconds()
	e := c.cv.ease.resolve()
	if e.kind != easeKindSpring {
		return interpolate(c.from, c.to, e.at(t/c.cv.dur.Seconds())), vec4{}, channelMoving
	}
	sp := newSpring(e, c.cv.dur)
	if sp.critical {
		w := sp.w0
		d := math.Exp(-w * t)
		for i := range v {
			x0, v0 := float64(c.from[i])-float64(c.to[i]), float64(c.vel[i])
			b := v0 + w*x0
			v[i] = motionFloat(float64(c.to[i]) + (x0+b*t)*d)
			vel[i] = motionFloat((v0 - w*b*t) * d)
		}
		return v, vel, channelMoving
	}
	a, wd, w0 := sp.a, sp.wd, sp.w0
	d := math.Exp(-a * t)
	cos, sin := math.Cos(wd*t), math.Sin(wd*t)
	for i := range v {
		x0, v0 := float64(c.from[i])-float64(c.to[i]), float64(c.vel[i])
		b := (v0 + a*x0) / wd
		v[i] = motionFloat(float64(c.to[i]) + d*(x0*cos+b*sin))
		vel[i] = motionFloat(d * (v0*cos - (a*v0+w0*w0*x0)/wd*sin))
	}
	return v, vel, channelMoving
}

func earlierTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() || a.Before(b) {
		return a
	}
	return b
}

// retarget starts moving from (from, vel) to to after tm's delay; a
// delayed spring starts at rest.
func (c *channel) retarget(from, vel, to vec4, now time.Time, tm timing, eps float64) {
	*c = channel{from: from, to: to, vel: vel, start: now, end: now, cv: tm.curve, init: true}
	if tm.dur <= 0 {
		c.from = to
		return
	}
	if tm.delay > 0 {
		c.start = now.Add(tm.delay)
		c.vel = vec4{}
	}
	if e := tm.ease.resolve(); e.kind == easeKindSpring {
		c.end = c.start.Add(springSettle(c.from, c.vel, to, newSpring(e, tm.dur), eps))
	} else {
		c.end = c.start.Add(tm.dur)
	}
}

// shift moves the animation by d (x and y), as when its coordinate space
// moves.
func (c *channel) shift(d Point) {
	c.from[0], c.from[1] = c.from[0]+d.X, c.from[1]+d.Y
	c.to[0], c.to[1] = c.to[0]+d.X, c.to[1]+d.Y
}

// update moves the target to target and returns the value and sampling state
// at now. The first value is shown without animating.
func (c *channel) update(target vec4, now time.Time, tm timing, eps float64) (vec4, channelState) {
	if !c.init || tm.dur <= 0 {
		c.snap(target, now)
		return target, channelIdle
	}
	if target != c.to {
		cur, vel, state := c.value(now)
		if state != channelMoving && nearVec(cur, target, eps) {
			c.snap(target, now) // sub-threshold change (rounding)
		} else {
			c.retarget(cur, vel, target, now, tm, eps)
		}
	}
	v, _, state := c.value(now)
	return v, state
}

func nearVec(a, b vec4, eps float64) bool {
	for i := range a {
		if math.Abs(float64(a[i])-float64(b[i])) > eps {
			return false
		}
	}
	return true
}

// spring holds the constants of a spring curve's closed form.
type spring struct {
	a, wd, w0 float64 // decay rate, damped and natural angular frequencies
	critical  bool    // critically damped: x = (x0 + (v0 + w0*x0)t)e^(-w0*t)
}

// newSpring returns the spring of e with the given response.
func newSpring(e easingSpec, response time.Duration) spring {
	zeta := float64(e.p[0])
	w0 := 2 * math.Pi / response.Seconds()
	if 1-zeta < 1e-3 {
		return spring{a: w0, w0: w0, critical: true}
	}
	return spring{a: zeta * w0, wd: w0 * math.Sqrt(1-zeta*zeta), w0: w0}
}

// springSettle returns when the spring's offset stays below eps and its
// velocity below eps per period, from the decay envelope of the closed
// form, so the end time is known when the motion starts.
func springSettle(from, vel, to vec4, sp spring, eps float64) time.Duration {
	a, wd, w0 := sp.a, sp.wd, sp.w0
	var t float64
	for i := range from {
		x0, v0 := float64(from[i])-float64(to[i]), float64(vel[i])
		if sp.critical {
			t = max(t, criticalSettle(max(math.Abs(x0), math.Abs(v0)/w0), math.Abs(v0+w0*x0), w0, eps))
			continue
		}
		amp := math.Hypot(x0, (v0+a*x0)/wd)
		vamp := math.Hypot(v0, (a*v0+w0*w0*x0)/wd) / w0
		if r := max(amp, vamp) / eps; r > 1 {
			t = max(t, math.Log(r)/a)
		}
	}
	return time.Duration(t * float64(time.Second))
}

// criticalSettle returns a time after which (c + d*t)e^(-w*t), which
// bounds a critically damped spring's offset and velocity per period,
// stays below eps. Past t = 1/w the bound only decreases, and the fixed
// point iteration t = ln((c + d*t)/eps)/w converges there from below.
func criticalSettle(c, d, w, eps float64) float64 {
	if d == 0 && c <= eps {
		return 0
	}
	t := 1 / w
	for range 64 {
		n := math.Log((c+d*t)/eps) / w
		if n-t < 1e-9 {
			break
		}
		t = n
	}
	return t
}

func colorVec(c Color) vec4 { return vec4{c.R, c.G, c.B, c.A} }

func vecColor(v vec4) Color {
	return Color{clamp01(v[0]), clamp01(v[1]), clamp01(v[2]), clamp01(v[3])}
}

func clamp01(v float32) float32 { return clampf(v, 0, 1) }

// transitions is the animation state of one element.
type transitions struct {
	bg, border, text, opacity channel
	effect                    channel // ScaleEffect, RotationEffect
	layout                    channel // content-space rect: x, y, w, h
	enter                     channel // progress from 0 (Style.enter) to 1
	space                     string  // the layout channel's (layoutTarget)
}

// motionFx is how a motion element is painted differently from its layout
// while it moves. It lives in the frame's motion table, never on the node:
// hit testing and semantics never see it, and a node stays shareable.
type motionFx struct {
	alpha  float32 // group opacity (enter)
	scale  float32 // about the effect origin (enter); 0 for none
	flip   bool    // layout offset is set (AnimateLayout)
	layout Point   // painted minus laid-out position, window space
	shift  Point   // enter offset, relative to the parent's painting
	sized  bool
	size   Size // painted box size (AnimateLayout on Divs and images)
	lift   bool // painted above everything (AnimateLayoutAs to a new parent)
}

// moves reports whether the motion paints the subtree away from its layout
// position.
func (fx *motionFx) moves() bool {
	return fx.flip || fx.sized || fx.shift != Point{} || fx.scale != 0
}

// motionElement reports whether motionPass animates n: an element with an
// ID and AnimateLayout or Enter.
func (n *node) motionElement() bool {
	return n.id != "" && n.style.set[0]&(sLayoutAnim|sEnter) != 0
}

// motionOf returns n's painting in f while it moves.
func (f *frame) motionOf(n *node) (motionFx, bool) {
	if len(f.motion) == 0 || n.style.set[0]&(sLayoutAnim|sEnter|sExit) == 0 {
		return motionFx{}, false
	}
	fx, ok := f.motion[n]
	return fx, ok
}

// animateWithTargetBg transitions s's colors, opacity and effects along st's
// channels using targetBg/targetBgSet for the background channel (allowing resolved
// Elevation or default backgrounds to animate without mutating caller sBg bits),
// and returns the opacity to paint (-1: the style's), whether any value is
// actively moving, whether ScaleEffect/RotationEffect specifically is actively
// moving, and the earliest wake time if any channel is waiting for a
// Style.Delay (zero when moving or idle). The style keeps target values except
// colors and effects, which only painting reads, so semantics see the final
// state at once.
func (b *builder) animateWithTargetBg(s *Style, st *elemState, targetBg Color, targetBgSet bool) (opacity float32, moving, effectMoving bool, wakeAt time.Time) {
	if st == nil || s.set[0]&sTransition == 0 || s.transition <= 0 {
		return -1, false, false, time.Time{}
	}
	fresh := st.anim == nil
	if fresh {
		st.anim = &transitions{}
	}
	return b.animateStyleWithTransitions(s, st.anim, fresh, targetBg, targetBgSet)
}

func (b *builder) animateStyleWithTransitions(s *Style, a *transitions, fresh bool, targetBg Color, targetBgSet bool) (opacity float32, moving, effectMoving bool, wakeAt time.Time) {
	tm, now := b.timingOf(s), b.now
	bg := targetBg
	if !targetBgSet {
		bg = Transparent
	}
	v, s1 := a.bg.update(colorVec(bg), now, tm, colorEps)
	if s1 == channelDelayed {
		wakeAt = earlierTime(wakeAt, a.bg.start)
	}
	if bg = vecColor(v); s1 != channelIdle || s.set[0]&sBg != 0 {
		s.Background(bg)
	}
	var s2, s3 channelState
	if s.set[0]&sBorderC != 0 {
		v, s2 = a.border.update(colorVec(s.borderC), now, tm, colorEps)
		if s2 == channelDelayed {
			wakeAt = earlierTime(wakeAt, a.border.start)
		}
		s.borderC = vecColor(v)
	}
	if s.set[0]&sTextColor != 0 {
		v, s3 = a.text.update(colorVec(s.textColor), now, tm, colorEps)
		if s3 == channelDelayed {
			wakeAt = earlierTime(wakeAt, a.text.start)
		}
		s.textColor = vecColor(v)
	}
	target := float32(1)
	if s.set[0]&sOpacity != 0 {
		target = s.opacity
	}
	v, s4 := a.opacity.update(vec4{target}, now, tm, colorEps)
	if s4 == channelDelayed {
		wakeAt = earlierTime(wakeAt, a.opacity.start)
	}
	opacity = -1
	if s4 != channelIdle {
		opacity = clamp01(v[0])
	}
	var s5 channelState
	if a.effect.init || s.set[0]&(sScaleEffect|sRotationEffect) != 0 {
		if b.motionMode == platform.MotionWithoutMovement {
			tm = timing{}
		}
		s5 = animateEffect(s, &a.effect, fresh, now, tm)
		if s5 == channelDelayed {
			wakeAt = earlierTime(wakeAt, a.effect.start)
		}
	}
	moving = s1 == channelMoving || s2 == channelMoving || s3 == channelMoving || s4 == channelMoving || s5 == channelMoving
	if moving {
		wakeAt = time.Time{}
	}
	return opacity, moving, s5 == channelMoving, wakeAt
}

// resetStyleTransitions clears style transition channels for a hidden node
// (display: none semantics, matching sampleMotion's layout/enter reset), so
// hidden subtrees neither run transitions nor flash stale values when shown.
func (b *builder) resetStyleTransitions(st *elemState) {
	if st == nil || (b.stagedAnim(st) == nil && st.anim == nil) {
		return
	}
	a := b.motionAnimFor(st)
	if a.bg.init || a.border.init || a.text.init || a.opacity.init || a.effect.init {
		a.bg.init, a.border.init, a.text.init, a.opacity.init, a.effect.init = false, false, false, false, false
		// Require commit before reusing caches whose style transitions reset in motionStage.
		if b.motionStage != nil {
			b.markStagedMotionPass()
		}
	}
}

func (b *builder) markStagedMotionPass() {
	for _, c := range b.viewBuilds {
		if c.stagedMotionPass < b.w.passSeq {
			c.stagedMotionPass = b.w.passSeq
		}
	}
}

// stageStyleTransition runs animateStyleWithTransitions against a candidate transition
// entry stored in b.motionStage (falling back to st.anim without a stage) while
// preserving fresh == (st.anim == nil) when no channel existed yet.
func (b *builder) stageStyleTransition(s *Style, st *elemState, targetBg Color, targetBgSet bool) (opacity float32, moving, effectMoving bool, wakeAt time.Time) {
	if st == nil || s.set[0]&sTransition == 0 || s.transition <= 0 {
		return -1, false, false, time.Time{}
	}
	if b.motionStage == nil {
		return b.animateWithTargetBg(s, st, targetBg, targetBgSet)
	}
	a, fresh := b.motionAnimForWithFresh(st)
	opacity, moving, effectMoving, wakeAt = b.animateStyleWithTransitions(s, a, fresh, targetBg, targetBgSet)
	// Require commit before reusing caches that hold uncommitted motionStage
	// channel changes, so an intra-frame passRelayout rebuilds instead of dropping them.
	if styleChannelsChanged(st.anim, a) {
		b.markStagedMotionPass()
	}
	return opacity, moving, effectMoving, wakeAt
}

func styleChannelsChanged(a, b *transitions) bool {
	if a == nil || b == nil {
		return a != b
	}
	return channelSemanticallyChanged(a.bg, b.bg) ||
		channelSemanticallyChanged(a.border, b.border) ||
		channelSemanticallyChanged(a.text, b.text) ||
		channelSemanticallyChanged(a.opacity, b.opacity) ||
		channelSemanticallyChanged(a.effect, b.effect)
}

func channelSemanticallyChanged(a, b channel) bool {
	return a.init != b.init || a.to != b.to || a.from != b.from
}

// animateEffect moves s's ScaleEffect and RotationEffect along c, writing
// the values to paint into s while they move or wait for a Delay. fresh
// reports that the element had no transitions so far: its first effect is not
// animated in.
func animateEffect(s *Style, c *channel, fresh bool, now time.Time, tm timing) channelState {
	if !c.init && !fresh {
		c.snap(vec4{1}, now) // shown untransformed so far
	}
	scale, rotation := s.effectTransform()
	v, st := c.update(vec4{scale, rotation}, now, tm, effectEps)
	if st != channelIdle {
		// Rebuilt from all of the target's values, so that the handle
		// differs from the target's only while the effect moves or waits.
		m := s.motionValues()
		m.effect.scale, m.effect.rotation = max(v[0], 0), v[1]
		s.setMotion(m)
		s.set[0] |= sScaleEffect | sRotationEffect
	}
	return st
}

// trackMotion reads the state of a node whose layout, appearance or
// removal animates: the build holds it for motionPass, which finds the node
// by its summary, also when a later frame keeps the build.
func (b *builder) trackMotion(n *node) {
	if n.id != "" && n.style.set[0]&(sLayoutAnim|sEnter|sExit) != 0 {
		b.state(n.id)
	}
}

// onScreen reports whether any part of a node, at its laid-out or painted
// place in f, is visible.
func (f *frame) onScreen(n *node) bool {
	if n.isHidden() {
		return false
	}
	r := n.bounds
	if n.style.set[1]&(sShadow|sElevation) != 0 {
		r = inkRect(n.ownInkWithTextScale(f.scale, f.textScale))
		s := &n.style
		if target, ok := f.colorTargets[n]; ok {
			s = &target // use the same surface as paintElevatedNode
		}
		sh := resolveElevation(s, f.effectiveTheme(n, nil), f.dynamicElevationBackground(n)).shadow
		e := noInk
		coverBoxShadowInk(&e, n.bounds, n.zoom, f.scale, sh)
		if !e.empty() {
			r = r.union(inkRect(e))
		}
	}
	for p := n; p != nil; p = f.spaceParent(p) {
		if p != n {
			r = r.translate(p.scrollShift())
			if p.style.overflowX != overflowVisible || p.style.overflowY != overflowVisible {
				r = r.Intersect(p.paddingBox())
				if r.Empty() {
					return false
				}
			}
		}
		if p.hasDynamicEffect() {
			return true // resolved only during paint
		}
		if k, rot := p.style.effectTransform(); k != 1 || rot != 0 {
			e := p.effectInk(hitExtent{r.X, r.Y, r.X + r.Width, r.Y + r.Height})
			r = r.union(inkRect(e))
		}
		if fx, ok := f.motionOf(p); ok {
			if fx.lift {
				return true
			}
			bounds := p.bounds
			if fx.sized {
				bounds.Width, bounds.Height = fx.size.Width, fx.size.Height
				if p == n {
					r = r.union(bounds)
				}
			}
			painted := r
			if fx.scale != 0 {
				painted = painted.scaledAbout(fx.scale, effectPoint(bounds, &p.style))
			}
			r = r.union(painted.translate(fx.layout.add(fx.shift)))
		}
	}
	return !r.Intersect(Rect{0, 0, f.width, f.height}).Empty()
}

func inkRect(e hitExtent) Rect {
	return Rect{e.x0, e.y0, e.x1 - e.x0, e.y1 - e.y0}
}

// effectPoint returns the EffectOrigin of s in r.
func effectPoint(r Rect, s *Style) Point {
	ox, oy := s.effectOrigin()
	return Point{r.X + ox*r.Width, r.Y + oy*r.Height}
}

// scaledAbout returns r scaled by k about o.
func (r Rect) scaledAbout(k float32, o Point) Rect {
	return Rect{o.X + (r.X-o.X)*k, o.Y + (r.Y-o.Y)*k, r.Width * k, r.Height * k}
}

func (r Rect) union(o Rect) Rect {
	x0, y0 := min(r.X, o.X), min(r.Y, o.Y)
	x1, y1 := max(r.X+r.Width, o.X+o.Width), max(r.Y+r.Height, o.Y+o.Height)
	return Rect{x0, y0, x1 - x0, y1 - y0}
}

// motionAnchor returns the element whose children n's appearance and
// removal are judged against: the nearest ancestor with an ID, or nil for
// the window (toasts, anchored layers and unnamed ancestry).
func (f *frame) motionAnchor(n *node) *node {
	if n.layer != nil {
		return nil
	}
	for p := f.parent(n); p != nil && p.up != nil; p = f.parent(p) {
		if p.layer != nil && p.layer.scrim {
			return nil // the dialog card opens independently of its scrim
		}
		if p.id != "" {
			return p
		}
		if p.layer != nil {
			return nil
		}
	}
	return nil
}

// contentOrigin is where an anchor's children are laid out from (nil: the
// window), scale being the device scale.
func contentOrigin(a *node, scale float32) Point {
	if a == nil {
		return Point{}
	}
	o, _ := a.childOrigin(scale)
	return o
}

// layoutTarget is the rect AnimateLayout follows: the laid-out bounds in
// the coordinates of the scrolled content, so scrolling never animates.
// Inside a ContentTransform they are relative to its content, in its
// units, so zooming and panning do not animate either. It also returns
// the scroll offset added to those coordinates and the coordinate space:
// "" for the window, else the transformed ancestor's ID (anonymousSpace
// if it has none).
func (f *frame) layoutTarget(n *node) (vec4, Point, string) {
	var sc, o, d Point
	var t *node
	k, space := float32(1), ""
	layered := false
	for c, p := n, f.parent(n); p != nil; c, p = p, f.parent(p) {
		layered = layered || c.windowSpace()
		if p.transform.Scale != 0 {
			o, k = p.childOrigin(f.scale) // p cannot scroll
			t = p
			if space = p.id; space == "" {
				space = anonymousSpace
			}
			break
		}
		sc.X, sc.Y = sc.X+p.scroll.X, sc.Y+p.scroll.Y
		d = d.add(p.scrollShift())
	}
	// d maps n's space to t's content (ADR-096), summed on this walk as
	// shiftBelow would unless the walk passed a layer root (D3592).
	if layered {
		d = f.shiftBelow(n, t)
	}
	b := n.bounds.translate(d)
	x, y := (b.X-o.X)/k+sc.X, (b.Y-o.Y)/k+sc.Y
	if n.kind != kindDiv && n.kind != kindImage && n.kind != kindWebView {
		return vec4{x, y}, sc, space // only boxes, images and webviews are painted resized
	}
	return vec4{x, y, n.bounds.Width / k, n.bounds.Height / k}, sc, space
}

// anonymousSpace is the layoutTarget space of a ContentTransform without
// an ID (a sentinel no real ID is expected to be).
const anonymousSpace = "\x00"

// sharedLayout is the layout animation of an AnimateLayoutAs key, which
// outlives the element IDs that carry it.
type sharedLayout struct {
	ch     channel
	id     string // the element with the key in the last frame
	scroll Point  // its layoutTarget scroll offset then
	space  string // and its layoutTarget space
	lifted bool   // gliding to a new parent: painted above everything
}

// releasedDrag is where a drag preview was let go: the source's ID and the
// preview's offset from the source (see dndState).
type releasedDrag struct {
	id    string
	delta Point
}

type stagedAnim struct {
	st   *elemState
	anim transitions
}

type motionStage struct {
	anims          []stagedAnim
	animIdx        map[*elemState]int
	shared         map[string]*sharedLayout
	keepShared     map[string]bool
	pruneShared    bool
	consumeRelease bool
}

func (s *motionStage) reset(pruneShared, consumeRelease bool) {
	if s == nil {
		return
	}
	if len(s.anims) > 0 {
		clear(s.anims)
		s.anims = s.anims[:0]
		clear(s.animIdx)
	}
	if len(s.shared) > 0 {
		clear(s.shared)
	}
	s.keepShared = nil
	s.pruneShared = pruneShared
	s.consumeRelease = consumeRelease
}

func (s *motionStage) apply(w *windowRuntime) {
	if s == nil {
		return
	}
	for i := range s.anims {
		it := &s.anims[i]
		if it.st.anim == nil {
			it.st.anim = new(transitions)
		}
		*it.st.anim = it.anim
	}
	for k, sh := range s.shared {
		if w.shared == nil {
			w.shared = make(map[string]*sharedLayout, len(s.shared))
		}
		w.shared[k] = sh
	}
	if s.pruneShared {
		for k := range w.shared {
			if !s.keepShared[k] {
				delete(w.shared, k)
			}
		}
	}
	if s.consumeRelease {
		w.released = nil
	}
}

func (b *builder) stagedAnim(st *elemState) *transitions {
	if st == nil || b.motionStage == nil || len(b.motionStage.anims) == 0 {
		return nil
	}
	if idx, ok := b.motionStage.animIdx[st]; ok {
		return &b.motionStage.anims[idx].anim
	}
	return nil
}

func (b *builder) motionAnimForWithFresh(st *elemState) (*transitions, bool) {
	if s := b.motionStage; s != nil {
		if idx, ok := s.animIdx[st]; ok {
			return &s.anims[idx].anim, false
		}
		idx := len(s.anims)
		s.anims = append(s.anims, stagedAnim{st: st})
		if st.anim != nil {
			s.anims[idx].anim = *st.anim
		}
		if s.animIdx == nil {
			s.animIdx = make(map[*elemState]int)
		}
		s.animIdx[st] = idx
		return &s.anims[idx].anim, st.anim == nil
	}
	fresh := st.anim == nil
	if fresh {
		st.anim = &transitions{}
	}
	return st.anim, fresh
}

func (b *builder) motionAnimFor(st *elemState) *transitions {
	a, _ := b.motionAnimForWithFresh(st)
	return a
}

// sharedLayout returns the animation of n's AnimateLayoutAs key and the ID
// that had the key in the last frame ("" if none), or nil if another
// element of this frame already has the key.
func (b *builder) sharedLayout(n *node, scroll Point, space string) (*sharedLayout, string) {
	w, k := b.w, n.style.layoutKeyValue()
	if b.keys[k] {
		return nil, ""
	}
	if b.keys == nil {
		b.keys = map[string]bool{}
	}
	b.keys[k] = true
	var sh *sharedLayout
	if s := b.motionStage; s != nil {
		sh = s.shared[k]
		if sh == nil {
			sh = &sharedLayout{}
			if orig := w.shared[k]; orig != nil {
				*sh = *orig
			}
			if s.shared == nil {
				s.shared = make(map[string]*sharedLayout)
			}
			s.shared[k] = sh
		}
	} else {
		sh = w.shared[k]
		if sh == nil {
			if w.shared == nil {
				w.shared = map[string]*sharedLayout{}
			}
			sh = &sharedLayout{}
			w.shared[k] = sh
		}
	}
	prev := sh.id
	if sh.space != space {
		sh.ch.init = false // into or out of a ContentTransform: no glide
	} else if prev != n.id && sh.ch.init {
		// Into the new parent's content coordinates.
		sh.ch.shift(Point{scroll.X - sh.scroll.X, scroll.Y - sh.scroll.Y})
	}
	sh.id, sh.scroll, sh.space = n.id, scroll, space
	return sh, prev
}

// motionPass runs after the summaries: it moves AnimateLayout elements
// toward their new place, starts and advances enter animations, turns
// removed Exit elements into ghosts, and marks the frame animating only for
// what is visible. It finds the motion elements by their summaries, those of
// kept subtrees included, and records how they are painted in the frame's
// motion table: no node changes. A visible color or opacity transition
// marks the frame animating.
func (b *builder) motionPass() {
	w := b.w
	prev := w.presented
	f := b.f
	still := prev == nil || prev.width != f.width || prev.height != f.height || prev.scale != f.scale
	b.sampleMotion(prev, still)
	colors := false
	for _, n := range b.moving {
		if f.onScreen(n) {
			colors = true
			break
		}
	}
	for _, pc := range b.pendingColors {
		if f.onScreen(pc.n) {
			b.noteDelayWake(pc.wakeAt)
		}
	}
	if s := b.motionStage; s != nil {
		s.keepShared = b.keys
	} else {
		for k := range w.shared {
			if !b.keys[k] {
				delete(w.shared, k)
			}
		}
		w.released = nil
	}
	b.updateGhosts(prev, still)
	f.animating = f.animating || colors || f.motionAnimating
}

// motionRepaintable reports whether the frame's motion elements, if any, can
// advance by repainting it (see repaintFrame): no color or opacity
// transition runs, as one out of view could be moved into it, and no WebView
// host follows the painted boxes. Exit ghosts are scene copies and need
// neither.
func (f *frame) motionRepaintable() bool {
	return len(f.motion) == 0 || len(f.colorTargets) == 0 && len(f.hosts) == 0
}

// repaintSafe reports whether repaintFrame can repaint f without dropping
// build-phase style transitions or non-repaintable motion/delay state.
func (f *frame) repaintSafe() bool {
	return f != nil && !f.hasBuildStyleAnim && f.motionRepaintable() && (f.delayWakeAt.IsZero() || f.delayRepaintable)
}

// sampleMotion collects the frame's motion elements in tree order and
// samples their animations at the frame clock into the motion table. prev
// is the presented frame; still reports a resized window, which jumps.
func (b *builder) sampleMotion(prev *frame, still bool) {
	w := b.w
	f := b.f
	prevTh := b.th
	rootTh := f.effectiveRootTheme(prevTh)
	b.th = rootTh
	defer func() { b.th = prevTh }()
	b.sampleGhostReturns(prev)
	b.motion = appendMotion(b.motion[:0], f.root)
	for _, n := range b.motion {
		if len(f.themeScopes) > 0 {
			b.th = f.effectiveTheme(n, rootTh)
		}
		st := w.states[n.id]
		a := b.stagedAnim(st)
		staged := a != nil
		if !staged {
			a = st.anim
		}
		if n.isHidden() {
			// Shown again later: no stale glide, and the enter replays.
			// Preserve first-time transitions creation when a == nil so subsequent
			// ScaleEffect/RotationEffect frames keep fresh == (st.anim == nil) semantics.
			if a == nil || a.layout.init || a.enter.init {
				if !staged {
					a = b.motionAnimFor(st)
				}
				a.layout.init, a.enter.init = false, false
			}
			continue
		}
		fx := motionFx{alpha: 1}
		moving, hasFx, reparented := false, false, false
		var nodeWake time.Time
		if n.style.set[0]&sLayoutAnim != 0 {
			target, scroll, space := f.layoutTarget(n)
			var lt timing
			if b.motionMode == platform.MotionFull {
				lt = styleTiming(&n.style, b.th, b.th.EasingStandard)
			}
			prevID := n.id
			hasLayoutKey := n.style.set[0]&sLayoutKey != 0
			var sh *sharedLayout
			if hasLayoutKey {
				sh, prevID = b.sharedLayout(n, scroll, space)
			}
			var v vec4
			var ls channelState
			var wakeStart time.Time
			if sh != nil {
				ch := &sh.ch
				reparented = prevID != "" && prevID != n.id
				if a == nil || a.space != space {
					if !staged {
						a = b.motionAnimFor(st)
						staged = true
					}
					a.space = space
				}
				if still {
					ch.init = false // a resized window jumps
				}
				if r := w.released; r != nil && r.id == prevID && ch.init && lt.dur > 0 {
					// Glide from where the drag preview was let go, at once:
					// a delay would leave it hanging in the air.
					cur, _, _ := ch.value(b.now)
					cur[0], cur[1] = cur[0]+r.delta.X, cur[1]+r.delta.Y
					ch.snap(cur, b.now)
					lt.delay = 0
				}
				v, ls = ch.update(target, b.now, lt, layoutEps)
				sh.lifted = ls != channelIdle && (sh.lifted || reparented)
				wakeStart = ch.start
			} else {
				hasRelease := w.released != nil && w.released.id == prevID && lt.dur > 0
				if a != nil && a.space == space && !still && a.layout.init && lt.dur > 0 && !hasRelease && target == a.layout.to {
					v, _, ls = a.layout.value(b.now)
					wakeStart = a.layout.start
				} else {
					if !staged {
						a = b.motionAnimFor(st)
						staged = true
					}
					ch := &a.layout
					if !hasLayoutKey && a.space != space {
						ch.init = false // into or out of a ContentTransform: no glide
					}
					a.space = space
					if still {
						ch.init = false // a resized window jumps
					}
					if hasRelease && ch.init {
						// Glide from where the drag preview was let go, at once:
						// a delay would leave it hanging in the air.
						cur, _, _ := ch.value(b.now)
						cur[0], cur[1] = cur[0]+w.released.delta.X, cur[1]+w.released.delta.Y
						ch.snap(cur, b.now)
						lt.delay = 0
					}
					v, ls = ch.update(target, b.now, lt, layoutEps)
					wakeStart = ch.start
				}
			}
			if ls != channelIdle {
				// The target is in layout units; the effects in window space.
				k := n.zoom
				fx.flip, fx.layout = true, Point{k * (v[0] - target[0]), k * (v[1] - target[1])}
				if n.kind == kindDiv || n.kind == kindImage || n.kind == kindWebView {
					fx.sized, fx.size = true, Size{k * max(0, v[2]), k * max(0, v[3])}
				}
				fx.lift = sh != nil && sh.lifted
				hasFx = true
				if ls == channelMoving {
					moving = true
				} else {
					nodeWake = earlierTime(nodeWake, wakeStart)
				}
			}
		}
		if n.style.set[0]&sEnter != 0 {
			if a == nil || b.motionMode == platform.MotionInstant || f.returningFromExit(n.id) || !a.enter.init {
				if !staged {
					a = b.motionAnimFor(st)
				}
				if b.motionMode == platform.MotionInstant || f.returningFromExit(n.id) {
					a.enter.snap(vec4{1}, b.now)
				} else if !a.enter.init {
					if et := b.enterTiming(&n.style); et.dur > 0 && !still && !reparented && b.appeared(n, prev) {
						a.enter.retarget(vec4{}, vec4{}, vec4{1}, b.now, et, progressEps)
					} else {
						a.enter.snap(vec4{1}, b.now)
					}
				}
			}
			v, _, es := a.enter.value(b.now)
			if es != channelIdle {
				p, from := v[0], b.visibleMotion(n.style.enterMotion())
				fx.alpha = clamp01(from.Opacity + (1-from.Opacity)*p)
				fx.shift = Point{n.zoom * from.X * (1 - p), n.zoom * from.Y * (1 - p)}
				if k := motionScale(from); k != 1 {
					fx.scale = k + (1-k)*p
				}
				hasFx = true
				if es == channelMoving {
					moving = true
				} else {
					nodeWake = earlierTime(nodeWake, a.enter.start)
				}
			}
		}
		if hasFx {
			if moving {
				nodeWake = time.Time{}
			}
			b.setMotion(n, fx, prev, moving, nodeWake)
		}
	}
	if f.exiting != nil {
		for id, r := range f.exiting.returning {
			n := f.byID.get(id)
			fx, _ := f.motionOf(n)
			v, _, rs := r.progress.value(b.now)
			var wRet time.Time
			if rs == channelDelayed {
				wRet = r.progress.start
			}
			p, from := v[0], b.visibleMotion(r.from)
			fx.alpha = clamp01(from.Opacity + (1-from.Opacity)*p)
			fx.shift = Point{from.X * (1 - p), from.Y * (1 - p)}
			if k := motionScale(from); k != 1 {
				fx.scale = k + (1-k)*p
			}
			b.setMotion(n, fx, prev, rs == channelMoving, wRet)
		}
	}
}

func (b *builder) setMotion(n *node, fx motionFx, prev *frame, moving bool, wakeAt time.Time) {
	f := b.f
	if f.motion == nil {
		// Sized like the previous frame's: motion mostly goes on.
		hint := 0
		if prev != nil {
			hint = len(prev.motion)
		}
		f.motion = make(map[*node]motionFx, hint)
	}
	f.motion[n] = fx
	if moving {
		if !f.motionAnimating && f.onScreen(n) {
			f.motionAnimating = true
		}
	} else if !wakeAt.IsZero() && f.onScreen(n) {
		b.noteDelayWake(wakeAt)
	}
}

// appeared reports whether n, absent or hidden in the previous frame, was
// inserted into an element that was already shown, as opposed to arriving
// with a whole new subtree (only the outermost entering element animates)
// or scrolling into a virtualized list.
func (b *builder) appeared(n *node, prev *frame) bool {
	if pn := prev.byID.get(n.id); pn != nil && !pn.isHidden() {
		return false
	}
	if a := b.f.motionAnchor(n); a != nil {
		if pa := prev.byID.get(a.id); pa == nil || pa.isHidden() {
			return false
		}
	}
	for p := b.f.parent(n); p != nil; p = b.f.parent(p) {
		if p.list == nil {
			continue
		}
		pl := prev.byID.get(p.id)
		if pl == nil {
			return false
		}
		// A row built because the list scrolled was not visible before
		// (offsets in the list's layout units).
		k := p.zoom
		y := (n.bounds.Y+b.f.shiftBelow(n, p).Y-p.paddingBox().Y)/k + p.scroll.Y
		if y+n.bounds.Height/k <= pl.scroll.Y || y >= pl.scroll.Y+pl.viewport(prev.scale).Height {
			return false
		}
	}
	return true
}

// exitRec is the painted range of an element with Exit in a frame's scene,
// from which a ghost is drawn if the next frame lacks the element.
type exitRec struct {
	id         string
	key        string    // AnimateLayoutAs key: no ghost if it moved
	anchor     string    // full ID of the motion anchor ("" = window)
	origin     Point     // anchor's painted content origin, scene px
	rect       Rect      // painted bounds, scene space, logical
	ink        Rect      // painted ink, including shadows outside rect
	layout     Rect      // source's layout bounds in the anchor's content space, for the returning element
	anchorAt   Point     // anchor's layout content origin when recording
	from, to   scene.Pos // command range
	motion     Motion
	appearance Motion // enter appearance already baked into the recorded scene range
	effect     Point  // EffectOrigin, fractions of rect
	tm         timing
	popup      bool     // painted after the surviving owner layer or main content
	owners     []string // popup's owner layers, from innermost to outermost
}

// pivot returns the point the ghost of r scales about, logical, before
// it moves.
func (r *exitRec) pivot() Point {
	return Point{r.rect.X + r.effect.X*r.rect.Width, r.rect.Y + r.effect.Y*r.rect.Height}
}

// ghostScale returns the scale of a ghost at progress p.
func ghostScale(m Motion, p float32) float32 {
	return 1 + (motionScale(m)-1)*p
}

// exitGhost paints a removed element's last frame while it animates out.
// It is paint only: no node, so no hit testing, focus or semantics.
type exitGhost struct {
	*exitRec
	src       *scene.Scene // the scene the element was last painted in
	ch        channel      // progress 0 to 1
	p         float32
	displayed Motion // exit motion used at p, including the frame's reduction mode
	anchorAt  Point  // anchor's layout content origin at this sample
}

// exitFrame owns a frame's ghost samples and the resumed enter channels.
// Keeping them with the presented frame makes failed attempts inert.
type exitFrame struct {
	ghosts    []*exitGhost
	returning map[string]ghostReturn
}

type ghostReturn struct {
	from     Motion // window-space offsets and the combined ghost appearance
	progress channel
}

func (f *frame) exitGhosts() []*exitGhost {
	if f.exiting == nil {
		return nil
	}
	return f.exiting.ghosts
}

func (f *frame) returningFromExit(id string) bool {
	if f.exiting == nil {
		return false
	}
	_, ok := f.exiting.returning[id]
	return ok
}

func (b *builder) sampleGhostReturns(prev *frame) {
	if prev == nil || prev.exiting == nil || b.motionMode == platform.MotionInstant {
		return
	}
	keep := func(id string, r ghostReturn) {
		if b.f.exiting == nil {
			b.f.exiting = &exitFrame{returning: make(map[string]ghostReturn)}
		}
		b.f.exiting.returning[id] = r
	}
	visible := func(id string) *node {
		n := b.f.byID.get(id)
		if n != nil && !n.isHidden() && n.style.set[0]&(sEnter|sExit) != 0 {
			return n
		}
		return nil
	}
	for id, r := range prev.exiting.returning {
		if visible(id) != nil && b.now.Before(r.progress.end) {
			keep(id, r)
		}
	}
	prevTh := b.th
	rootTh := b.f.effectiveRootTheme(prevTh)
	defer func() { b.th = prevTh }()
	for _, g := range prev.exiting.ghosts {
		n := visible(g.id)
		if n == nil {
			continue
		}
		if len(b.f.themeScopes) > 0 {
			b.th = b.f.effectiveTheme(n, rootTh)
		} else {
			b.th = rootTh
		}
		tm := timing{curve: curve{ease: b.th.EasingEnter, dur: g.tm.dur}}
		if n.style.set[0]&sEnter != 0 {
			tm = b.enterTiming(&n.style)
		}
		if tm.dur <= 0 {
			continue
		}
		m := g.displayed
		k := ghostScale(m, g.p)
		scale := motionScale(g.appearance) * k
		// Translate from the old layout box and pivot to the new ones.
		// A keyed row, for example, can return at a different index.
		x, y := n.style.effectOrigin()
		at := n.bounds.translate(b.f.shiftBelow(n, b.f.motionAnchor(n)))
		offX := g.layout.X + g.anchorAt.X - g.exitRec.anchorAt.X - at.X
		offY := g.layout.Y + g.anchorAt.Y - g.exitRec.anchorAt.Y - at.Y
		offX += (g.effect.X*g.layout.Width - x*n.bounds.Width) * (1 - scale)
		offY += (g.effect.Y*g.layout.Height - y*n.bounds.Height) * (1 - scale)
		r := ghostReturn{from: Motion{
			Opacity: g.appearance.Opacity * clamp01(1+(m.Opacity-1)*g.p),
			X:       offX + m.X*g.p + g.appearance.X*k,
			Y:       offY + m.Y*g.p + g.appearance.Y*k,
			Scale:   scale,
		}}
		r.progress.retarget(vec4{}, vec4{}, vec4{1}, b.now, tm, progressEps)
		keep(g.id, r)
	}
}

// updateGhosts starts ghosts for Exit elements that disappeared since the
// previous frame, drops finished ones and indexes the rest by anchor for
// painting.
func (b *builder) updateGhosts(prev *frame, still bool) {
	if prev == nil || b.motionMode == platform.MotionInstant {
		return
	}
	for _, g := range prev.exitGhosts() {
		if ov, ok := b.f.exitMotionOverride(g.anchor); ok && ov.suppress {
			continue
		}
		if n := b.f.byID.get(g.id); n == nil || (n.isHidden() && !n.collapsed) {
			b.sampleGhost(*g)
		}
	}
	if !still {
		for _, r := range prev.exits {
			if n := b.f.byID.get(r.id); n != nil && (!n.isHidden() || n.collapsed) || r.key != "" && b.keys[r.key] {
				continue
			}
			rec, ok := resolveExitOverride(b.f, r)
			if !ok || rec.tm.dur <= 0 || !b.removedInPlace(rec, prev) {
				continue
			}
			g := exitGhost{exitRec: rec, src: prev.scene}
			g.ch.retarget(vec4{}, vec4{}, vec4{1}, b.now, rec.tm, progressEps)
			b.sampleGhost(g)
		}
	}
}

func resolveExitOverride(f *frame, r *exitRec) (*exitRec, bool) {
	ov, ok := f.exitMotionOverride(r.anchor)
	if !ok {
		return r, true
	}
	if ov.suppress {
		return nil, false
	}
	cp := *r
	zoom := float32(1)
	if a := f.byID.get(r.anchor); a != nil && a.zoom > 0 {
		zoom = a.zoom
	}
	cp.motion = ov.motion
	cp.motion.X, cp.motion.Y = zoom*cp.motion.X, zoom*cp.motion.Y
	cp.tm = ov.tm
	return &cp, true
}

func (b *builder) sampleGhost(g exitGhost) {
	var a *node
	if g.anchor != "" {
		if a = b.f.byID.get(g.anchor); a == nil || a.isHidden() {
			return
		}
	}
	v, _, gs := g.ch.value(b.now)
	if gs == channelIdle {
		return
	}
	m := b.visibleMotion(g.motion)
	o := contentOrigin(a, b.scale)
	g.p, g.displayed, g.anchorAt = v[0], m, o
	if b.f.exiting == nil {
		b.f.exiting = &exitFrame{}
	}
	b.f.exiting.ghosts = append(b.f.exiting.ghosts, &g)
	if b.ghosts == nil {
		b.ghosts = map[string][]*exitGhost{}
	}
	b.ghosts[g.anchor] = append(b.ghosts[g.anchor], &g)
	r := g.ink.scaledAbout(ghostScale(m, g.p), g.pivot())
	r.X += o.X - g.origin.X/b.scale + m.X*g.p
	r.Y += o.Y - g.origin.Y/b.scale + m.Y*g.p
	clip := Rect{0, 0, b.f.width, b.f.height}
	if a != nil {
		// r is in a's content space.
		wa := b.f.window(a)
		r, clip = wa.rect(r.translate(a.scrollShift())), wa.clip
	}
	if gs == channelMoving {
		if !b.f.motionAnimating && !r.Intersect(clip).Empty() {
			b.f.motionAnimating = true
		}
	} else if !r.Intersect(clip).Empty() {
		b.noteDelayWake(g.ch.start)
	}
}

// removedInPlace reports whether the element of r was removed from an
// anchor that is still shown, rather than with its container or by
// scrolling out of a virtualized list.
func (b *builder) removedInPlace(r *exitRec, prev *frame) bool {
	if r.anchor == "" {
		return true
	}
	a := b.f.byID.get(r.anchor)
	if a == nil || a.isHidden() {
		return false
	}
	if a.list == nil {
		return true
	}
	pa := prev.byID.get(r.anchor)
	if pa == nil {
		return false
	}
	// A row that left the built range by scrolling would not be visible
	// (offsets in the list's layout units; r.rect is in window space).
	k := pa.zoom
	y := (r.rect.Y-prev.window(pa).shift.Y-pa.paddingBox().Y)/k + pa.scroll.Y
	return y+r.rect.Height/k > a.scroll.Y && y < a.scroll.Y+a.viewport(b.scale).Height
}

// paintGhosts draws the ordinary exit ghosts anchored to n after its children.
func (b *builder) paintGhosts(sc *scene.Scene, n *node) {
	key := n.id
	if n.up == nil {
		key = ""
	} else if key == "" {
		return
	}
	var a *node
	if key != "" {
		a = n
	}
	b.paintExitGhosts(sc, b.ghosts[key], contentOrigin(a, b.scale), false)
}

func (b *builder) paintExitGhosts(sc *scene.Scene, ghosts []*exitGhost, o Point, popup bool) {
	if len(ghosts) == 0 {
		return
	}
	outerMaskDepth, outerLayerDepth := sc.ActiveMaskDepth(), sc.ActiveLayerDepth()
	// Ghosts are recorded in scene space: they follow where the anchor's
	// content is painted now, at the size they were painted.
	xf := sc.Transform()
	sc.SetTransform(scene.Identity)
	defer sc.SetTransform(xf)
	for _, g := range ghosts {
		if g.popup != popup {
			continue
		}
		m := g.displayed
		alpha := g.src.EnclosingLayerOpacity(g.from, outerLayerDepth) * clamp01(1+(m.Opacity-1)*g.p)
		if alpha <= 0 {
			continue
		}
		at := xf.Apply(scene.Point{X: (o.X + m.X*g.p) * b.scale, Y: (o.Y + m.Y*g.p) * b.scale})
		dx, dy := at.X-g.origin.X, at.Y-g.origin.Y
		k := ghostScale(m, g.p)
		if alpha >= 1 && k == 1 {
			sc.CopyInOuterClip(g.src, g.from, g.to, dx, dy, 1, outerMaskDepth)
			continue
		}
		// Faded and scaled as one image, like an entering element.
		p := g.pivot()
		sc.PushLayer(scene.Layer{Opacity: alpha, Scale: k, Origin: scene.Point{X: p.X*b.scale + dx, Y: p.Y*b.scale + dy}})
		sc.CopyInOuterClip(g.src, g.from, g.to, dx, dy, 1, outerMaskDepth)
		sc.PopLayer()
	}
}

// fxSaved is the painting state beginFx changes, for endFx to restore.
type fxSaved struct {
	xf     scene.Transform
	flip   Point
	bounds Rect
}

// beginFx applies a node's animated offset and size for painting it and
// its subtree; endFx restores the state it returns. A returned closure
// would cost an allocation per moving element and frame.
func (b *builder) beginFx(sc *scene.Scene, n *node, fx motionFx) fxSaved {
	saved := fxSaved{sc.Transform(), b.flip, n.bounds}
	d := fx.shift
	if fx.flip {
		// The offset is absolute: an ancestor's layout glide is already
		// applied to this subtree.
		d.X += fx.layout.X - b.flip.X
		d.Y += fx.layout.Y - b.flip.Y
		b.flip = fx.layout
	}
	sc.SetTransform(saved.xf.Translate(d.X*b.scale, d.Y*b.scale))
	if fx.sized {
		n.bounds.Width, n.bounds.Height = fx.size.Width, fx.size.Height
	}
	return saved
}

// endFx restores what beginFx changed.
func (b *builder) endFx(sc *scene.Scene, n *node, saved fxSaved) {
	sc.SetTransform(saved.xf)
	b.flip, n.bounds = saved.flip, saved.bounds
}

// painted returns where the scene transform xf paints r, both logical.
func (b *builder) painted(xf scene.Transform, r Rect) Rect {
	k := xf.Scale
	return Rect{r.X*k + xf.X/b.scale, r.Y*k + xf.Y/b.scale, r.Width * k, r.Height * k}
}

// recordExit starts the record of an Exit element's painted range; call
// endExit with it when its subtree is painted.
func (b *builder) recordExit(sc *scene.Scene, n *node, fx motionFx, moving bool) *exitRec {
	b.exitDepth++
	a := b.f.motionAnchor(n)
	o := contentOrigin(a, b.scale)
	xf := sc.Transform()
	m := n.style.exitMotion()
	m.X, m.Y = n.zoom*m.X, n.zoom*m.Y // window space
	ex, ey := n.style.effectOrigin()
	// xf includes the shifts of the plain scroll containers between a and
	// n: o, in a's content space, is painted without them.
	d := b.f.shiftBelow(n, a)
	origin := xf.Apply(scene.Point{X: (o.X - d.X) * b.scale, Y: (o.Y - d.Y) * b.scale})
	r := &exitRec{id: n.id, origin: Point{origin.X, origin.Y}, layout: n.bounds.translate(d), anchorAt: o, from: sc.Pos(),
		motion: m, effect: Point{ex, ey}, tm: exitTiming(&n.style, b.th)}
	if a == nil {
		root := b.f.layerRoot(n)
		if root == nil {
			if p := b.f.parent(n); p != nil && p.layer != nil && p.layer.sheetEdge != 0 {
				root = p
			}
		}
		if root != nil && (root.layer.popup || root.layer.sheetEdge != 0) {
			r.popup = true
			for p := b.f.parent(root); p != nil; p = b.f.parent(p) {
				if p.layer != nil {
					if id := p.layerID(); id != "" {
						r.owners = append(r.owners, id)
					}
				}
			}
		}
	}
	r.appearance.Opacity = 1
	if moving {
		r.appearance = Motion{Opacity: fx.alpha, X: fx.shift.X, Y: fx.shift.Y, Scale: fx.scale}
	}
	if a != nil {
		r.anchor = a.id
	}
	if n.style.set[0]&sLayoutKey != 0 {
		r.key = n.style.layoutKeyValue()
	}
	return r
}

// endExit completes r, started by recordExit, and adds it to the frame.
func (b *builder) endExit(sc *scene.Scene, n *node, r *exitRec) {
	b.exitDepth--
	r.to = sc.Pos()
	r.rect = b.painted(sc.Transform(), n.bounds)
	r.ink = r.rect
	if n.ink.bounded() {
		r.ink = r.ink.union(b.painted(sc.Transform(), inkRect(n.ink)))
	}
	b.f.exits = append(b.f.exits, r)
}

func (a *App) now() time.Time {
	if a.clock != nil {
		return *a.clock
	}
	return time.Now()
}

// Now returns the frame clock (use it for custom animations). While a frame
// is built it is the time the frame is expected on screen, the same for the
// whole frame; elsewhere it is the monotonic wall clock. It does not go backwards.
func (cx *Cx) Now() time.Time {
	checkDerivedFrameTime(cx.w.app.values)
	return cx.w.now()
}

// RequestAnimationFrame re-renders the current view at the next display
// refresh; call it from Render while a custom animation is running.
func (cx *Cx) RequestAnimationFrame() {
	if cx.w.rechecking {
		return
	}
	cx.w.verifyMutation()
	cx.w.animViews = append(cx.w.animViews, cx.view)
}

const occludedAnimThrottle = 250 * time.Millisecond

func (w *windowRuntime) animThrottled() bool {
	return w.platHidden || w.occluded()
}

func (w *windowRuntime) stopOccludedAnimTimer() {
	if w.animThrottleTimer != nil {
		w.animThrottleTimer()
		w.animThrottleTimer, w.animThrottleAt = nil, time.Time{}
	}
}

func (w *windowRuntime) armOccludedAnimTimer() {
	if w == nil || w.closed || w.frozenTrayPanel() || !w.animating || w.plat == nil {
		w.stopOccludedAnimTimer()
		w.animThrottledPending = false
		return
	}
	w.animThrottledPending = true
	now := w.app.now()
	if w.animThrottleTimer != nil && !w.animThrottleAt.IsZero() && w.animThrottleAt.After(now) {
		return
	}
	next := now.Add(occludedAnimThrottle)
	if !w.lastAnimThrottleAt.IsZero() {
		if earliest := w.lastAnimThrottleAt.Add(occludedAnimThrottle); earliest.After(next) {
			next = earliest
		}
	}
	w.stopOccludedAnimTimer()
	w.animThrottleAt = next
	w.animThrottleTimer = w.app.after(max(0, next.Sub(now)), w.occludedAnimTick)
}

func (w *windowRuntime) occludedAnimTick() {
	w.animThrottleTimer, w.animThrottleAt = nil, time.Time{}
	w.animThrottledPending = false
	if w == nil || w.closed || w.frozenTrayPanel() || !w.animating || w.plat == nil {
		return
	}
	w.lastAnimThrottleAt = w.app.now()
	w.stepAnimation()
}

func (w *windowRuntime) resumeThrottledAnimation() {
	if w == nil || (w.animThrottleTimer == nil && !w.animThrottledPending) {
		return
	}
	if w.closed || w.frozenTrayPanel() || w.animThrottled() {
		return
	}
	w.stopOccludedAnimTimer()
	w.animThrottledPending = false
	w.lastAnimThrottleAt = time.Time{}
	if w.animating && w.plat != nil {
		w.stepAnimation()
	}
}

type headlessAnimDriver interface {
	headlessDrivenAnimations() bool
}

// afterCommit schedules the next frame of running animations.
func (w *windowRuntime) scheduleAnimation(f *frame) {
	w.filterAnimatedViews()
	w.animating = f.animating || len(w.animViews) > 0 || w.autoScrolling() || w.scrollAdvancing
	if !w.animating || w.plat == nil || w.frozenTrayPanel() {
		w.stopOccludedAnimTimer()
		w.animThrottledPending = false
		return // headless: Headless.Advance drives animation frames
	}
	if d, ok := w.plat.(headlessAnimDriver); ok && d.headlessDrivenAnimations() {
		return // headless simulator: Headless.Advance drives animation frames
	}
	if w.animThrottled() {
		w.armOccludedAnimTimer()
		return
	}
	w.stopOccludedAnimTimer()
	w.animThrottledPending = false
	w.lastAnimThrottleAt = time.Time{}
	w.stepAnimation()
}

func (w *windowRuntime) stepAnimation() {
	views := w.animViews
	w.animViews = nil
	pending := w.needsFrame
	// Color-only transitions share the last layout, just like indicators.
	if (!pending || w.paintOnly || w.repaint) && len(views) == 0 && w.canPaintFrame() &&
		len(w.presented.colorTargets) != 0 {
		w.markPaintState("")
		w.animOnly = !pending
		return
	}
	// An input color change may already be pending when an indicator ticks.
	if w.paintOnly && len(views) == 0 && !w.autoScrolling() && !w.scrollAdvancing {
		return
	}
	// Only indicators and motion move and nothing else asked for a frame:
	// repaint the presented frame instead of building a new one (D200,
	// D1065). A drag that ended or goes on would move motion elements.
	p := w.presented
	repaint := (!pending || w.repaint) && len(views) == 0 && len(w.paintIDs) == 0 && !w.autoScrolling() && !w.scrollAdvancing &&
		p != nil && (p.repaintable || w.scrollbarVisualPending && p.repaintSafe()) &&
		(!p.motionAnimating || w.released == nil && (w.interact.dnd == nil || !w.interact.dnd.active))
	for _, v := range views {
		if read, ok := v.(animatedView); ok {
			v = read.View
			if read.component != nil {
				w.dirtyComponentSource(v, read.component, "", causeAnimation)
			}
		}
		w.invalidateBy(v, causeAnimation, "")
	}
	w.markDirty()
	w.animOnly = !pending
	w.repaint = repaint
}

type pendingColorNode struct {
	n      *node
	wakeAt time.Time
}

func (b *builder) noteDelayWake(wakeAt time.Time) {
	if wakeAt.IsZero() {
		return
	}
	b.f.noteDelayWake(b.w.presentationToWall(wakeAt, b.now, b.w.frameWallNow()))
}

func (f *frame) noteDelayWake(at time.Time) {
	if !at.IsZero() && (f.delayWakeAt.IsZero() || at.Before(f.delayWakeAt)) {
		f.delayWakeAt = at
	}
}

func (w *windowRuntime) delayWakePaused() bool {
	return w == nil || w.closed || w.platHidden || w.occluded() || w.frozenTrayPanel()
}

func (w *windowRuntime) stopDelayWakeTimer() {
	if w.delayWakeTimer != nil {
		w.delayWakeTimer()
		w.delayWakeTimer, w.delayWakeAt = nil, time.Time{}
	}
}

func (w *windowRuntime) armDelayWakeTimer() {
	f := w.presented
	if w.delayWakePaused() || f == nil || f.delayWakeAt.IsZero() {
		w.stopDelayWakeTimer()
		return
	}
	next := f.delayWakeAt
	if w.delayWakeTimer != nil && next.Equal(w.delayWakeAt) {
		return
	}
	w.stopDelayWakeTimer()
	w.delayWakeAt = next
	w.delayWakeTimer = w.app.after(max(0, next.Sub(w.app.now())), w.delayWakeDeadline)
}

func (w *windowRuntime) delayWakeDeadline() {
	w.delayWakeTimer, w.delayWakeAt = nil, time.Time{}
	if w.delayWakePaused() {
		return
	}
	f := w.presented
	if f == nil || f.delayWakeAt.IsZero() {
		return
	}
	if w.app.now().Before(f.delayWakeAt) {
		w.armDelayWakeTimer()
		return
	}
	w.requestDelayWakeFrame()
}

func (w *windowRuntime) requestDelayWakeFrame() {
	if w.rechecking {
		return
	}
	w.verifyMutation()
	if w.closed || w.presented == nil {
		return
	}
	w.delayWakePending = true
	p := w.presented
	pending := w.needsFrame
	animOnly := !pending || w.animOnly
	if (!pending || w.paintOnly || w.repaint) && len(w.animViews) == 0 && w.canPaintFrame() &&
		len(p.colorTargets) != 0 {
		w.markPaintState("")
		w.animOnly = animOnly
		return
	}
	if pending && w.paintOnly && len(w.animViews) == 0 && !w.autoScrolling() && !w.scrollAdvancing &&
		w.canPaintFrame() && p.delayRepaintable && len(p.motion) == 0 && len(p.exitGhosts()) == 0 {
		return
	}
	repaint := (!pending || w.repaint) && len(w.animViews) == 0 && len(w.paintIDs) == 0 && !w.autoScrolling() && !w.scrollAdvancing &&
		p.delayRepaintable &&
		(len(p.motion) == 0 || w.released == nil && (w.interact.dnd == nil || !w.interact.dnd.active))
	if !pending {
		w.markDirty()
	} else {
		w.paintOnly, w.paintIDs = false, nil
	}
	w.animOnly = animOnly
	w.repaint = repaint
}

func (w *windowRuntime) resumeDelayWake() {
	if w.delayWakePaused() {
		w.stopDelayWakeTimer()
		return
	}
	if f := w.presented; f != nil && !f.delayWakeAt.IsZero() {
		if !w.app.now().Before(f.delayWakeAt) {
			w.requestDelayWakeFrame()
			return
		}
		w.armDelayWakeTimer()
	}
}
