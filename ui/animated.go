package ui

import (
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// FrameClock is a ReadContext that also provides frame time and animation
// frame scheduling (Animated.Value, PaintStyle, TextFunc): the *Cx of Render,
// a component's Build or an event handler, or the *Painter of a Canvas.
// Derive and DeriveFunc receive a ReadContext that does not implement
// FrameClock, so reading an Animated value inside Derive fails at compile time.
type FrameClock interface {
	ReadContext
	frameTime() time.Time
	// stillMoving is called when the value read still moves.
	stillMoving()
}

func (*Cx) readContextMarker() {}

func (cx *Cx) frameTime() time.Time {
	checkDerivedFrameTime(cx.w.app.values)
	return cx.w.presentationNow()
}

func checkDerivedFrameTime(domain *valueDomain) {
	if computingDerived(domain) {
		panic("frame time read during Derived computation")
	}
}

// animatedView keeps implicit requests distinct from explicit RAFs. Its
// component is the cache boundary that sampled the value, if any.
type animatedView struct {
	View
	component Element
}

func (cx *Cx) stillMoving() {
	w := cx.w
	if !w.building || w.rechecking {
		return
	}
	v := animatedView{cx.view, cx.valueComponent}
	if n := len(w.animViews); n > 0 && w.animViews[n-1] == v {
		return // several values read by the same callback
	}
	w.verifyMutation()
	w.animViews = append(w.animViews, v)
}

// filterAnimatedViews runs after publication, when even a first Render
// has a built root. Keep hidden readers stale for the next real build,
// without requesting a frame. Explicit RAFs are independent of visibility.
func (w *windowRuntime) filterAnimatedViews() {
	keep := w.animViews[:0]
	for _, request := range w.animViews {
		if v, ok := request.(animatedView); ok {
			e := w.views[v.View]
			if e == nil {
				continue
			}
			build := e.build
			if v.component != nil {
				r, mounted := e.comps[v.component]
				if !mounted {
					continue
				}
				if r.build != nil {
					build = r.build
				}
			}
			if build != nil && (build.input.flags&viewFlagHidden != 0 || build.root != nil && build.root.hidden) {
				if v.component != nil {
					w.dirtyComponentSource(v.View, v.component, "", causeAnimation)
				} else {
					w.dirtyViewBy(e, causeAnimation)
				}
				continue
			}
		}
		keep = append(keep, request)
	}
	clear(w.animViews[len(keep):])
	w.animViews = keep
}

func (*Painter) readContextMarker() {}

// frameTime is the frame's clock; a Painter kept after its paint call
// reads the zero time.
func (p *Painter) frameTime() time.Time {
	if !p.live() {
		return time.Time{}
	}
	checkDerivedFrameTime(p.b.w.app.values)
	return p.b.now
}

// stillMoving makes the frame animate by repainting, as indicators do.
func (p *Painter) stillMoving() {
	if p.live() {
		p.moving = true
	}
}

// Animated is a value that animates toward targets set with AnimateTo, or
// through Keyframes and Loop, read each frame with Value. Keep it in the
// view struct or a KeyedState and use it on the UI thread only, as other
// view state. The zero value rests at T's zero value.
//
// Reading the value in Render while it moves renders the view again at
// the next frame, as RequestAnimationFrame does; reading it in a Canvas
// paint function only repaints the next frame, which is much cheaper.
// Views and canvases that are not shown do not read it, so animations
// only cost frames while visible.
//
//	type gauge struct{ level ui.Animated[float32] }
//
//	func (g *gauge) Render(cx *ui.Cx) ui.Element {
//		g.level.AnimateTo(cx, load(), ui.Timing{Easing: ui.Spring})
//		return ui.Canvas(func(p *ui.Painter) {
//			p.FillRect(0, 0, 200*g.level.Value(p), 8, ui.RGB(0x3b82f6))
//		}).Width(200).Height(8)
//	}
type Animated[T float32 | Point | Size | Color | Rect] struct {
	// ch animates toward a target; for keyframes it holds the first and
	// target values, the start after the delay, the end (unless looping)
	// and the curve of each segment.
	ch                  channel
	keys                []vec4 // keyframe values, or nil
	tm                  timing // the keyframes' timing, to keep a loop running when asked again
	loop, loopThemeTime bool
	// motionVersion is the restriction in effect when this animation
	// started. A later restriction ends it even if no frame read it yet.
	motionVersion uint64
	// armed reports that the latest animation, started in view of w, can
	// still get a completion callback: fn, run by the timer cancel stops.
	armed    bool
	w        *windowRuntime
	view     View
	fn       func(cx *Cx)
	cancel   func()
	settleAt time.Time
	// Pending Delay wake timer (same mechanism as OnSettled): arms a single
	// one-shot wake at ch.start instead of driving display-link frames while delayed.
	wakePending bool
	wakeAt      time.Time
	wakeTimerAt time.Time
	wakeApp     *App
	wakeWindow  *windowRuntime
	wakeCancel  func()
	source      valueSource
}

func (*Animated[T]) observableStateType() {}

func wakeWindowFromClock(at FrameClock) *windowRuntime {
	switch cx := at.(type) {
	case *Cx:
		if cx != nil && cx.w != nil && cx.valuePhase != valueUntracked {
			return cx.w
		}
	case *Painter:
		if cx != nil && cx.live() {
			return cx.b.w
		}
	case *paintClock:
		if cx != nil && cx.b != nil && cx.track && cx.slot != nil {
			return cx.b.w
		}
	}
	return nil
}

func (a *Animated[T]) trackRead(at FrameClock) {
	switch cx := at.(type) {
	case *Cx:
		if cx != nil && cx.w != nil && cx.valuePhase != valueUntracked {
			a.source.track(cx.w, valueReaderKey{cx.view, cx.valueComponent, cx.valuePhase})
		}
	case *Painter:
		if cx != nil && cx.live() {
			a.source.track(cx.b.w, valueReaderKey{target: cx.n.slot, phase: valuePaint})
		}
	case *paintClock:
		if cx != nil && cx.b != nil && cx.track && cx.slot != nil {
			a.source.track(cx.b.w, valueReaderKey{target: cx.slot, phase: valuePaint})
		}
	}
}

func (a *Animated[T]) notifyChange(cx *Cx) {
	if !a.source.hasReaders() {
		return
	}
	if cx != nil && cx.w != nil {
		if cx.w.building || cx.w.verifying() || cx.w.rechecking {
			return
		}
	} else if dom := a.source.app.Load(); dom != nil && (dom.phase == valueAppFrame || dom.phase == valueAppCheck) {
		return
	}
	a.source.notifyChanged(causeAnimation)
}

// Value returns the value at the frame time of at. Read in Render, a
// component's Build or a List row while it moves, it renders the view
// again at the next frame; read in a Canvas paint function or paint-phase
// binding (BackgroundFrom, OpacityFrom, ScaleEffectFrom, RotationEffectFrom,
// PaintStyle), it repaints the next frame. While waiting for a Timing.Delay
// it holds the start value and schedules a single wake timer instead of
// requesting frames every display refresh.
func (a *Animated[T]) Value(at FrameClock) T {
	now := at.frameTime()
	a.trackRead(at)
	v, moving, wakeAt, pending := a.sampleState(now)
	if moving {
		at.stillMoving()
	} else if pending {
		a.scheduleWake(at, wakeAt)
	}
	return fromVec[T](v)
}

func (a *Animated[T]) readSource(at FrameClock) T { return a.Value(at) }

var (
	_ Source[float32] = (*Animated[float32])(nil)
	_ Source[Point]   = (*Animated[Point])(nil)
	_ Source[Size]    = (*Animated[Size])(nil)
	_ Source[Color]   = (*Animated[Color])(nil)
	_ Source[Rect]    = (*Animated[Rect])(nil)
)

// Animating reports whether the value moves at the frame time of at,
// including while it waits for a Delay. While moving it requests frames as
// Value does; while waiting for a Delay it arms a single wake timer without
// driving display-link frames.
func (a *Animated[T]) Animating(at FrameClock) bool {
	now := at.frameTime()
	a.trackRead(at)
	_, moving, wakeAt, pending := a.sampleState(now)
	if moving {
		at.stillMoving()
	} else if pending {
		a.scheduleWake(at, wakeAt)
	}
	return moving || pending
}

// Target returns the value the animation ends at: the latest AnimateTo
// target or Set value, the last Keyframes value or the first Loop value.
func (a *Animated[T]) Target() T { return fromVec[T](a.ch.to) }

// AnimateTo animates from the current value to target with t, starting at the
// animation clock plus t.Delay while scheduling Delay wakes and OnSettled on
// the monotonic wall clock; a spring keeps the current velocity. Asking for
// the current target again does nothing, so it can be called from Render
// every time; it stops a Loop. With reduced motion the value jumps to
// target, except Color on macOS and iOS. Values with NaN or infinite
// components are ignored.
func (a *Animated[T]) AnimateTo(cx *Cx, target T, t Timing) *Animated[T] {
	to := toVec(target)
	if !a.loop && to == a.ch.to || !finiteVec(to) {
		return a
	}
	anchor := cx.w.presentationNow()
	wallNow := cx.w.frameWallNow()
	from, vel := a.current(anchor)
	tm := t.resolve(cx.Theme())
	if a.instant(cx.w.app.animationMode(), false) {
		tm = timing{}
	}
	a.ch.retarget(from, vel, to, anchor, tm, relativeEps(from, to))
	if a.ch.end.After(anchor) {
		a.settleAt = wallNow.Add(a.ch.end.Sub(anchor))
	} else {
		a.settleAt = wallNow
	}
	a.keys, a.loop = nil, false
	a.started(cx)
	a.notifyChange(cx)
	return a
}

// Keyframes moves through values from the first to the last, in equal
// segments over t.Duration, applying t.Easing to each segment (a spring
// eases in and out). It starts again every time it is called: call it
// from event handlers, not Render. With one value the value jumps there
// and the animation completes. With reduced motion it jumps to the last
// value, except Color on macOS and iOS. A shake:
//
//	offset.Keyframes(cx, ui.Timing{Duration: 400 * time.Millisecond}, 0, -8, 8, -6, 6, 0)
func (a *Animated[T]) Keyframes(cx *Cx, t Timing, values ...T) *Animated[T] {
	return a.keyframes(cx, t, false, values)
}

// Loop moves through values as Keyframes does, then again from the first,
// without end; write the first value last too for a smooth wrap. t.Delay
// applies to the first pass only. Asking again for the same loop does
// nothing. Stop it with Set or AnimateTo. With reduced motion the value
// stays at the first one. A loop keeps rendering frames while it is read:
// read it in a Canvas, which only repaints.
func (a *Animated[T]) Loop(cx *Cx, t Timing, values ...T) *Animated[T] {
	return a.keyframes(cx, t, true, values)
}

func (a *Animated[T]) keyframes(cx *Cx, t Timing, loop bool, values []T) *Animated[T] {
	if len(values) == 0 {
		return a
	}
	tm := t.resolve(cx.Theme())
	anchor := cx.w.presentationNow()
	wallNow := cx.w.frameWallNow()
	themeTime := t.Duration <= 0
	if loop && a.sameLoop(values, tm, themeTime) {
		return a
	}
	keys := make([]vec4, len(values))
	for i, v := range values {
		if keys[i] = toVec(v); !finiteVec(keys[i]) {
			return a
		}
	}
	var seg time.Duration
	if len(keys) > 1 {
		seg = tm.dur / time.Duration(len(keys)-1)
	}
	if len(keys) == 1 || seg <= 0 || a.instant(cx.w.app.animationMode(), loop) {
		v := keys[len(keys)-1]
		if loop {
			v = keys[0]
		}
		sameSnap := !a.loop && a.keys == nil && a.ch.init && a.ch.from == v && a.ch.to == v
		a.ch.snap(v, anchor)
		a.keys, a.loop = nil, false
		if loop {
			a.settleAt = time.Time{}
			a.stopped()
			a.w = nil
		} else {
			a.settleAt = wallNow
			a.started(cx)
		}
		if !sameSnap {
			a.notifyChange(cx)
		}
		return a
	}
	cv := tm.curve
	cv.dur = seg
	if cv.ease.resolve().kind == easeKindSpring {
		cv.ease = EaseInOut
	}
	start := anchor.Add(tm.delay)
	a.ch = channel{from: keys[0], to: keys[len(keys)-1], start: start, end: start.Add(seg * time.Duration(len(keys)-1)), cv: cv, init: true}
	a.keys, a.tm, a.loop, a.loopThemeTime = keys, tm, loop, themeTime
	if loop {
		a.ch.to = keys[0]
		a.settleAt = time.Time{}
		a.stopped()
		a.w = cx.w
		a.motionVersion = a.restrictionVersion()
	} else {
		a.settleAt = wallNow.Add(a.ch.end.Sub(anchor))
		a.started(cx)
	}
	a.notifyChange(cx)
	return a
}

// sameLoop reports that the loop asked for already runs.
func (a *Animated[T]) sameLoop(values []T, tm timing, themeTime bool) bool {
	if themeTime && a.loopThemeTime {
		tm.dur = a.tm.dur // Keep the resolved timing of the already running loop.
	}
	if !a.loop || a.motionSuppressed() || a.tm != tm || len(a.keys) != len(values) {
		return false
	}
	for i, v := range values {
		if toVec(v) != a.keys[i] {
			return false
		}
	}
	return true
}

// Set jumps to v, stopping any animation without its completion callback.
// Values with NaN or infinite components are ignored.
func (a *Animated[T]) Set(v T) {
	to := toVec(v)
	if !finiteVec(to) {
		return
	}
	unchanged := !a.loop && a.keys == nil && !a.armed && a.ch.init && a.ch.from == to && a.ch.to == to
	a.ch = channel{from: to, to: to, init: true}
	a.keys, a.loop = nil, false
	a.settleAt = time.Time{}
	a.stopped()
	a.w = nil
	if !unchanged {
		a.notifyChange(nil)
	}
}

// OnSettled runs fn once when the animation that AnimateTo or Keyframes
// last started ends, on the UI thread with a Cx for the view that started
// it, then renders that view again, as Handle.Update does. A timer runs it
// at the end time, whether or not the value is shown (with a manual clock,
// Headless.Advance does). If that animation has already ended, as it does
// when reduced motion makes it instant, fn runs soon after; never within
// the call.
// It does not run when another AnimateTo, Keyframes, Loop or Set takes
// over first, nor after the window closes. Calling OnSettled again before
// fn runs replaces fn, and after fn ran does nothing, so writing
// AnimateTo(…).OnSettled(…) in Render runs it once. Without such an
// animation (none started, or a Loop or Set since) it does nothing.
func (a *Animated[T]) OnSettled(fn func(cx *Cx)) {
	if !a.armed || fn == nil || a.w == nil || a.w.closed || a.w.app == nil || a.w.app.afterTimersClosed() {
		return
	}
	a.fn = fn
	if a.cancel == nil {
		app := a.w.app
		settleAt := a.settleAt
		if settleAt.IsZero() {
			settleAt = a.ch.end
		}
		delay := max(0, settleAt.Sub(app.now()))
		if a.motionSuppressed() {
			delay = 0
		}
		a.cancel = app.after(delay, a.settled)
		if slices.Index(app.motionSettlers, motionSettler(a)) < 0 {
			app.motionSettlers = append(app.motionSettlers, a)
		}
	}
}

// started records that cx started a new animation, which takes over the
// completion callback of the previous one.
func (a *Animated[T]) started(cx *Cx) {
	a.stopped()
	a.armed, a.w, a.view = true, cx.w, cx.view
	a.motionVersion = a.restrictionVersion()
}

// stopped drops the completion callback and any pending Delay wake timer.
func (a *Animated[T]) stopped() {
	a.dropSettlement()
	a.cancelWake()
}

type animatedDelayWake interface {
	reconcileWake(app *App) (keep bool, fire func())
}

func (a *Animated[T]) scheduleWake(at FrameClock, wakeAt time.Time) {
	w := wakeWindowFromClock(at)
	if w == nil || w.closed || w.verifying() || w.rechecking {
		return
	}
	app := w.app
	if a.wakeApp != nil && a.wakeApp != app {
		a.cancelWake()
	}
	wallWake := w.presentationToWall(wakeAt, at.frameTime(), w.frameWallNow())
	a.wakePending = true
	a.wakeAt = wallWake
	a.wakeApp = app
	a.trackWake(app)
	if !w.delayWakePaused() {
		if a.wakeCancel == nil || a.wakeWindow.delayWakePaused() || !a.wakeTimerAt.Equal(wallWake) {
			a.armWakeTimer(w, wallWake)
		}
		return
	}
	if other := a.source.firstActiveWindow(); other != nil {
		if a.wakeCancel == nil || a.wakeWindow.delayWakePaused() || !a.wakeTimerAt.Equal(wallWake) {
			a.armWakeTimer(other, wallWake)
		}
		return
	}
	a.stopWakeTimer()
}

func (a *Animated[T]) armWakeTimer(w *windowRuntime, wakeAt time.Time) {
	if a.wakeCancel != nil && a.wakeWindow == w && a.wakeTimerAt.Equal(wakeAt) {
		return
	}
	a.stopWakeTimer()
	delay := max(0, wakeAt.Sub(w.app.now()))
	a.wakeWindow = w
	a.wakeTimerAt = wakeAt
	a.wakeCancel = w.app.after(delay, a.wake)
}

func (a *Animated[T]) stopWakeTimer() {
	if a.wakeCancel != nil {
		a.wakeCancel()
		a.wakeCancel = nil
	}
	a.wakeWindow = nil
	a.wakeTimerAt = time.Time{}
}

func (a *Animated[T]) cancelWake() {
	a.stopWakeTimer()
	if a.wakeApp != nil {
		a.untrackWake(a.wakeApp)
	}
	a.wakePending, a.wakeAt, a.wakeApp = false, time.Time{}, nil
}

func (a *Animated[T]) trackWake(app *App) {
	if slices.Index(app.animatedWakes, animatedDelayWake(a)) < 0 {
		app.animatedWakes = append(app.animatedWakes, a)
	}
}

func (a *Animated[T]) untrackWake(app *App) {
	if app == nil {
		return
	}
	if i := slices.Index(app.animatedWakes, animatedDelayWake(a)); i >= 0 {
		app.animatedWakes = slices.Delete(app.animatedWakes, i, i+1)
	}
}

func (a *Animated[T]) fireWake() {
	a.source.notifyChanged(causeAnimation)
}

func (a *Animated[T]) wake() {
	app := a.wakeApp
	a.wakeCancel = nil
	a.wakeTimerAt = time.Time{}
	if app == nil {
		a.wakePending, a.wakeAt, a.wakeWindow = false, time.Time{}, nil
		return
	}
	keep, fire := a.reconcileWake(app)
	if !keep {
		a.untrackWake(app)
	}
	if fire != nil {
		fire()
	}
}

// reconcileWake aligns a's Delay wake timer with its live subscribers and
// window visibility/occlusion/freeze state. A predicted frame past the delay
// cannot consume the shared wake: other readers may still be waiting. Use the
// app clock, or settle immediately when motion is suppressed. Return fire so
// the caller can notify safely after updating app.animatedWakes.
func (a *Animated[T]) reconcileWake(app *App) (keep bool, fire func()) {
	if !a.wakePending || !a.source.hasLiveReaders() {
		a.stopWakeTimer()
		a.wakePending, a.wakeAt, a.wakeApp = false, time.Time{}, nil
		return false, nil
	}
	owner := a.wakeWindow
	if owner == nil || owner.delayWakePaused() || !a.source.hasReadersIn(owner) {
		owner = a.source.firstActiveWindow()
	}
	if a.motionSuppressed() || owner != nil && !app.now().Before(a.wakeAt) {
		a.stopWakeTimer()
		a.wakePending, a.wakeAt, a.wakeApp = false, time.Time{}, nil
		return false, a.fireWake
	}
	if owner == nil {
		a.stopWakeTimer()
		return true, nil
	}
	if a.wakeCancel == nil || a.wakeWindow != owner || !a.wakeTimerAt.Equal(a.wakeAt) {
		a.armWakeTimer(owner, a.wakeAt)
	}
	return true, nil
}

func (a *App) reconcileAnimatedWakes() {
	if a == nil || len(a.animatedWakes) == 0 {
		return
	}
	var toFire []func()
	dst := a.animatedWakes[:0]
	for _, wake := range a.animatedWakes {
		keep, fire := wake.reconcileWake(a)
		if keep {
			dst = append(dst, wake)
		}
		if fire != nil {
			toFire = append(toFire, fire)
		}
	}
	clear(a.animatedWakes[len(dst):])
	a.animatedWakes = dst
	for _, fire := range toFire {
		fire()
	}
}

func (a *Animated[T]) settled() {
	fn, w, view, wasArmed := a.fn, a.w, a.view, a.armed
	a.untrackSettlement()
	a.armed, a.fn, a.cancel = false, nil, nil
	if fn == nil || w.closed {
		return
	}
	if !a.loop && wasArmed && a.ch.init {
		if pnow := w.presentationNow(); pnow.Before(a.ch.end) {
			a.ch.snap(a.ch.to, pnow)
			a.keys = nil
		}
	}
	fn(&Cx{w: w, view: view})
	w.afterHandler(view, causeAnimation, "")
}

// motionSettler tracks pending timed callbacks, including hidden values
// that won't be read again before the callback runs.
type motionSettler interface {
	settlementWindow() *windowRuntime
	finishSuppressedMotion()
	dropSettlement()
}

func (a *Animated[T]) settlementWindow() *windowRuntime { return a.w }

// cancelWindowMotionSettlers drops pending completions for one window.
// Detach the list while stopping timers: dropSettlement also untracks itself.
func (a *App) cancelWindowMotionSettlers(w *windowRuntime) {
	all := a.motionSettlers
	a.motionSettlers = nil
	keep := all[:0]
	for _, s := range all {
		if s.settlementWindow() == w {
			s.dropSettlement()
		} else {
			keep = append(keep, s)
		}
	}
	clear(all[len(keep):])
	a.motionSettlers = keep
}

func (a *Animated[T]) finishSuppressedMotion() {
	if a.cancel == nil || !a.motionSuppressed() {
		return
	}
	a.cancel()
	a.cancel = a.w.app.after(0, a.settled)
}

// Dropping a window's callback leaves the Delay wake for other readers.
func (a *Animated[T]) dropSettlement() {
	if a.cancel != nil {
		a.cancel()
		a.untrackSettlement()
	}
	a.armed, a.fn, a.cancel = false, nil, nil
}

func (a *Animated[T]) untrackSettlement() {
	app := a.w.app
	if i := slices.Index(app.motionSettlers, motionSettler(a)); i >= 0 {
		app.motionSettlers = slices.Delete(app.motionSettlers, i, i+1)
	}
}

func (a *Animated[T]) instant(mode platform.MotionMode, loop bool) bool {
	return mode == platform.MotionInstant || mode == platform.MotionWithoutMovement && (loop || !isAnimatedColor[T]())
}

func isAnimatedColor[T float32 | Point | Size | Color | Rect]() bool {
	var value T
	_, ok := any(value).(Color)
	return ok
}

func (a *Animated[T]) restrictionVersion() uint64 {
	if !a.loop && isAnimatedColor[T]() {
		return a.w.app.allMotionVersion
	}
	return a.w.app.movementVersion
}

func (a *Animated[T]) motionSuppressed() bool {
	return a.w != nil && a.motionVersion != a.restrictionVersion()
}

// sampleState returns the value at now, whether it is actively moving, and
// when it will start moving if currently waiting for a Delay.
func (a *Animated[T]) sampleState(now time.Time) (v vec4, moving bool, wakeAt time.Time, pending bool) {
	if a.motionSuppressed() {
		return a.ch.to, false, time.Time{}, false
	}
	if a.keys == nil {
		v, _, st := a.ch.value(now)
		if st == channelDelayed {
			return v, false, a.ch.start, true
		}
		return v, st == channelMoving, time.Time{}, false
	}
	return a.keyframeState(now)
}

// current returns the value and velocity a new animation starts from.
func (a *Animated[T]) current(now time.Time) (v, vel vec4) {
	if a.motionSuppressed() {
		return a.ch.to, vec4{}
	}
	if a.keys == nil {
		v, vel, _ = a.ch.value(now)
		return v, vel
	}
	v, _, _, _ = a.keyframeState(now)
	return v, vec4{}
}

// keyframeState returns the keyframes' value at now, whether they are actively
// moving, and their wake time if waiting for a Delay.
func (a *Animated[T]) keyframeState(now time.Time) (v vec4, moving bool, wakeAt time.Time, pending bool) {
	c := &a.ch
	if !a.loop && !now.Before(c.end) {
		return c.to, false, time.Time{}, false
	}
	if now.Before(c.start) {
		return a.keys[0], false, c.start, true
	}
	t := now.Sub(c.start)
	last := len(a.keys) - 1
	seg := c.cv.dur
	if a.loop {
		t %= seg * time.Duration(last)
	}
	i := min(int(t/seg), last-1)
	p := c.cv.ease.resolve().at(float64(t-time.Duration(i)*seg) / float64(seg))
	return interpolate(a.keys[i], a.keys[i+1], p), true, time.Time{}, false
}

// relativeEps is the settling threshold of a move from a to b: a fraction
// of its largest component change, so values of every scale settle alike.
func relativeEps(a, b vec4) float64 {
	var d float64
	for i := range a {
		d = max(d, math.Abs(float64(b[i])-float64(a[i])))
	}
	return max(1e-6, 1e-4*d)
}

func finiteVec(v vec4) bool {
	for _, c := range v {
		if math.IsNaN(float64(c)) || math.IsInf(float64(c), 0) {
			return false
		}
	}
	return true
}

func toVec[T float32 | Point | Size | Color | Rect](v T) vec4 {
	switch v := any(&v).(type) {
	case *float32:
		return vec4{*v}
	case *Point:
		return vec4{v.X, v.Y}
	case *Size:
		return vec4{v.Width, v.Height}
	case *Color:
		return colorVec(*v)
	case *Rect:
		return vec4{v.X, v.Y, v.Width, v.Height}
	}
	return vec4{}
}

// fromVec converts back; colors are clamped, as element color transitions
// are.
func fromVec[T float32 | Point | Size | Color | Rect](v vec4) T {
	var out T
	switch p := any(&out).(type) {
	case *float32:
		*p = v[0]
	case *Point:
		*p = Point{v[0], v[1]}
	case *Size:
		*p = Size{v[0], v[1]}
	case *Color:
		*p = vecColor(v)
	case *Rect:
		*p = Rect{v[0], v[1], v[2], v[3]}
	}
	return out
}
