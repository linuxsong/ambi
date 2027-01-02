package core

import (
	"slices"
	"sync/atomic"
	"time"
	"weak"

	"github.com/linuxsong/ambi/internal/platform"
)

type animatedValue interface {
	float32 | Point | Size | Color | Rect
}

type settleState uint8

const (
	settleNone settleState = iota
	settlePending
	settleReady
	settleRun
)

var fallbackSettleKeySeq atomic.Uint64

// Animated holds a UI-thread-exclusive animated value that interpolates smoothly
// across frames and implements Source[T] (never ReadSource[T]).
// The zero value is stationary at T's zero value.
type Animated[T animatedValue] struct {
	src            sourceCore
	ch             animChannel
	targetRaw      T
	fromRaw        T
	keysRaw        []T
	totalDur       time.Duration
	loopDelay      time.Duration
	startEpoch     uint64
	axis           motionEpochAxis
	loop           bool
	loopThemeTime  bool
	suppressedLoop bool

	settle      settleState
	settleWin   weak.Pointer[Window]
	settleOwner NodeID
	settleKey   uint64
	settleGen   uint64
	settleAt    time.Time
	settleFn    func(*Cx)
	settleMeta  uint8
}

func (a *Animated[T]) isNilSource() bool { return a == nil }

func (a *Animated[T]) readSource(fc FrameClock) T { return a.Value(fc) }

func isColorAnimated[T animatedValue]() bool {
	var zero T
	_, ok := any(zero).(Color)
	return ok
}

func isValidAnimatedValue[T animatedValue](v T) bool {
	switch x := any(v).(type) {
	case float32:
		return isFinite(x)
	case Point:
		return isFinite(x.X) && isFinite(x.Y)
	case Size:
		return isFinite(x.Width) && isFinite(x.Height)
	case Color:
		if x.token == colorTokenLiteral {
			return isFinite(x.r) && isFinite(x.g) && isFinite(x.b) && isFinite(x.a)
		}
		return x.alphaMode == alphaKeep || isFinite(x.a)
	case Rect:
		return isFinite(x.X) && isFinite(x.Y) && isFinite(x.Width) && isFinite(x.Height)
	default:
		return false
	}
}

func animatedToVec4[T animatedValue](v T, th *Theme) (vec4, uint8) {
	switch x := any(v).(type) {
	case float32:
		return vec4{x}, 1
	case Point:
		return vec4{x.X, x.Y}, 2
	case Size:
		return vec4{x.Width, x.Height}, 2
	case Color:
		rc := x.Resolve(th)
		return vec4{rc.R, rc.G, rc.B, rc.A}, 4
	case Rect:
		return vec4{x.X, x.Y, x.Width, x.Height}, 4
	default:
		return vec4{}, 0
	}
}

func animatedFromVec4[T animatedValue](v vec4) T {
	var out T
	switch p := any(&out).(type) {
	case *float32:
		*p = v[0]
	case *Point:
		*p = Point{X: v[0], Y: v[1]}
	case *Size:
		*p = Size{Width: v[0], Height: v[1]}
	case *Color:
		*p = ResolvedColor{
			R: clamp01Finite(v[0]),
			G: clamp01Finite(v[1]),
			B: clamp01Finite(v[2]),
			A: clamp01Finite(v[3]),
		}.Color()
	case *Rect:
		*p = Rect{X: v[0], Y: v[1], Width: v[2], Height: v[3]}
	}
	return out
}

func clockTheme(at FrameClock) *Theme {
	switch c := at.(type) {
	case *Cx:
		if c != nil {
			if c.theme != nil {
				return c.theme
			}
			if c.app != nil {
				return c.app.Theme()
			}
		}
	case *Painter:
		if c != nil && c.theme != nil {
			return c.theme
		}
	case *paintReadCtx:
		if c != nil {
			if c.theme != nil {
				return c.theme
			}
			if c.app != nil {
				return c.app.Theme()
			}
		}
	case *verifyReadContext:
		if c != nil && c.app != nil {
			return c.app.Theme()
		}
	}
	return LightTheme()
}

func (a *Animated[T]) evalKeyframesAt(now time.Time, th *Theme) (val T, vel vec4, phase animPhase, wakeAt time.Time) {
	segs := len(a.keysRaw) - 1
	if segs <= 0 || a.totalDur <= 0 {
		return a.targetRaw, vec4{}, animSettled, time.Time{}
	}
	if now.Before(a.ch.start) {
		return a.keysRaw[0], vec4{}, animDelayed, a.ch.start
	}
	var elapsed time.Duration
	if a.loop {
		elapsed = now.Sub(a.ch.start) % a.totalDur
	} else {
		if a.ch.phase == animSettled || !now.Before(a.ch.end) {
			return a.targetRaw, vec4{}, animSettled, time.Time{}
		}
		elapsed = now.Sub(a.ch.start)
	}
	pos := (float64(elapsed) / float64(a.totalDur)) * float64(segs)
	seg := int(pos)
	if seg >= segs {
		seg = segs - 1
	}
	if seg < 0 {
		seg = 0
	}
	u := clamp01Float64(pos - float64(seg))
	k := a.ch.ease.eval64(u)
	dk := a.ch.ease.evalDeriv(u)
	vA, dims := animatedToVec4(a.keysRaw[seg], th)
	vB, _ := animatedToVec4(a.keysRaw[seg+1], th)
	segDurSec := a.totalDur.Seconds() / float64(segs)
	var out vec4
	for d := range dims {
		f0 := float64(vA[d])
		diff := float64(vB[d]) - f0
		out[d] = clampFloat32Finite(f0 + diff*k)
		if segDurSec > 0 {
			vel[d] = clampFloat32Finite(diff * dk / segDurSec)
		}
	}
	return animatedFromVec4[T](out), vel, animMoving, time.Time{}
}

func (a *Animated[T]) evalAt(now time.Time, mode platform.MotionMode, epoch motionEpochState, th *Theme) (val T, vel vec4, phase animPhase, wakeAt time.Time) {
	if epoch.versionFor(a.axis) != a.startEpoch || !motionModeAllowsAxis(mode, a.axis) {
		return a.targetRaw, vec4{}, animSettled, time.Time{}
	}
	if a.loop || len(a.keysRaw) >= 2 {
		return a.evalKeyframesAt(now, th)
	}
	if a.ch.phase == animSettled {
		return a.targetRaw, vec4{}, animSettled, time.Time{}
	}
	ch := a.ch
	if isColorAnimated[T]() {
		ch.from, _ = animatedToVec4(a.fromRaw, th)
		ch.to, _ = animatedToVec4(a.targetRaw, th)
	}
	v, vel, phase := ch.sample(now)
	switch phase {
	case animSettled:
		return a.targetRaw, vec4{}, animSettled, time.Time{}
	case animDelayed:
		return a.fromRaw, vec4{}, animDelayed, a.ch.start
	default:
		return animatedFromVec4[T](v), vel, animMoving, time.Time{}
	}
}

func recordClockPhase(at FrameClock, phase animPhase, wakeAt time.Time) {
	switch phase {
	case animMoving:
		at.stillMoving()
	case animDelayed:
		at.wakeAt(wakeAt)
	default:
	}
}

// Value returns the animated value at clock at and tracks dependencies and frame continuation.
func (a *Animated[T]) Value(at FrameClock) T {
	if a == nil {
		var zero T
		return zero
	}
	readSourceDep(at, &a.src, "Animated.Value")
	_, _, _, isNil, expired := inspectReadContext(at)
	if isNil || expired {
		return a.targetRaw
	}
	val, _, phase, wakeAt := a.evalAt(at.frameTime(), at.motionMode(), at.motionEpoch(), clockTheme(at))
	if isColorAnimated[T]() && phase == animMoving {
		if cx, ok := at.(*Cx); ok {
			if cx.readTarget != nil && !cx.app.isVerifyReadOnly() {
				cx.readTarget.readScope = true
			}
			if cx.themeDep != nil {
				cx.recordRead(cx.themeDep)
			}
		}
	}
	recordClockPhase(at, phase, wakeAt)
	return val
}

// Animating reports whether the logical animation is still in flight (including delay wait).
func (a *Animated[T]) Animating(at FrameClock) bool {
	if a == nil {
		return false
	}
	readSourceDep(at, &a.src, "Animated.Animating")
	_, _, _, isNil, expired := inspectReadContext(at)
	if isNil || expired {
		return false
	}
	_, _, phase, wakeAt := a.evalAt(at.frameTime(), at.motionMode(), at.motionEpoch(), clockTheme(at))
	recordClockPhase(at, phase, wakeAt)
	return phase != animSettled
}

// Target returns the most recent animation target (last keyframe or first loop value).
func (a *Animated[T]) Target() T {
	if a == nil {
		var zero T
		return zero
	}
	return a.targetRaw
}

func (a *Animated[T]) clearSettleTimerRefs() {
	a.settleWin = weak.Pointer[Window]{}
	a.settleOwner = 0
	a.settleKey = 0
	a.settleGen = 0
	a.settleAt = time.Time{}
	a.settleFn = nil
	a.settleMeta = 0
}

func (a *Animated[T]) liveSettleWindow() (*Window, bool) {
	w := a.settleWin.Value()
	if w == nil || w.closed || w.pipeline == nil || (w.app != nil && !w.app.isAlive()) {
		return nil, false
	}
	if a.settleOwner != 0 && !w.isInternalTimerOwnerLive(a.settleOwner) {
		return nil, false
	}
	return w, true
}

func (a *Animated[T]) cancelPendingSettle() {
	if w := a.settleWin.Value(); w != nil && a.settleGen != 0 {
		w.timers.cancelInternalTimer(internalTimerAnimSettle, a.settleKey)
	}
	a.clearSettleTimerRefs()
	a.settle = settleNone
}

func (a *Animated[T]) nextSettleKey(app *App) uint64 {
	if app != nil {
		app.motion.nextSettleKey++
		return app.motion.nextSettleKey
	}
	return fallbackSettleKeySeq.Add(1)
}

func (a *Animated[T]) armSettlePending(cx *Cx, endAt time.Time, immediate, isColorNonLoop bool) {
	if cx == nil || cx.win == nil || cx.offline != nil || cx.win.closed || cx.win.pipeline == nil || (cx.win.app != nil && !cx.win.app.isAlive()) {
		a.settle = settleNone
		return
	}
	ownerNodeID, ok := resolveTimerOwner(cx, cx.win)
	if !ok {
		a.settle = settleNone
		return
	}
	var meta uint8
	if isColorNonLoop {
		meta = internalTimerMetaColorNonLoop
	}
	a.settleWin = weak.Make(cx.win)
	a.settleOwner = ownerNodeID
	a.settleKey = a.nextSettleKey(cx.win.app)
	a.settleGen = 0
	a.settleFn = nil
	a.settleMeta = meta
	if immediate {
		a.settleAt = cx.win.currentNow()
		a.settle = settleReady
		return
	}
	a.settleAt = endAt
	a.settle = settlePending
}

func (a *Animated[T]) fireSettled(w *Window) {
	if w == nil {
		// Passive cancellation via unmount or window close: release refs safely.
		if a.settle == settlePending || a.settle == settleReady {
			a.clearSettleTimerRefs()
			a.settle = settleNone
		}
		return
	}
	if (a.settle != settlePending && a.settle != settleReady) || a.settleWin.Value() != w {
		return
	}
	fn := a.settleFn
	ownerID := a.settleOwner
	liveWin, ok := a.liveSettleWindow()
	a.clearSettleTimerRefs()
	if !ok || liveWin != w || fn == nil || w.pipeline.tree == nil {
		a.settle = settleNone
		return
	}
	cbCx, ok := w.buildTimerCallbackCx(timerEntry{
		at:          w.currentNow(),
		ownerNodeID: ownerID,
	})
	if !ok {
		a.settle = settleNone
		return
	}
	a.settle = settleRun
	defer w.markAnimSettleOwnerDirtyAndWake(ownerID)
	fn(cbCx)
}

func (w *Window) markAnimSettleOwnerDirtyAndWake(ownerNodeID NodeID) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	t := w.pipeline.tree
	if ownerNodeID == 0 {
		if t.rootSub != nil {
			t.rootSub.state = computedDirty
		}
		t.fullDirtySeq++
		w.wakeIfNeedsNextFrame()
		return
	}
	if n := t.arena.resolve(ownerNodeID); n != nil && n.flags&flagDead == 0 {
		if n.cold != nil && n.cold.buildSub != nil {
			n.cold.buildSub.state = computedDirty
		}
		t.markDirty(n, dirtyReconcile)
	}
	w.wakeIfNeedsNextFrame()
}

func resolveDeclarativeApp(cx *Cx, owner *App) (*App, *Window) {
	var app *App
	var win *Window
	if cx != nil {
		app = cx.app
		win = cx.win
		if app == nil && win != nil {
			app = win.app
		}
	}
	if app == nil {
		app = owner
	}
	if app == nil {
		if act, ok := currentActiveUIApp(currentGoroutineID()); ok {
			app = act
		}
	}
	return app, win
}

func (a *Animated[T]) checkDeclarativeWrite(cx *Cx, op string) (app *App, win *Window, th *Theme, now time.Time, skip bool) {
	app, win = resolveDeclarativeApp(cx, a.src.ownerApp)
	if cx != nil && cx.liveness != nil && cx.isExpired() {
		cxApp := cx.effectiveApp()
		checkTransientCtxAppSafe(cxApp, op)
		checkNotDisposing(a.src.ownerApp, op)
		checkOwnerMatch(a.src.ownerApp, cxApp, op)
		return app, win, nil, time.Time{}, true
	}
	if app != nil {
		app.checkUIThread(op)
		checkOwnerMatch(a.src.ownerApp, app, op)
		eff := app.effectivePhase()
		if isExclusivePhase(eff) {
			panic(lifecyclePhaseError{op: op, phase: eff.String()})
		}
		isVerify := app.isVerifyReadOnly() || (cx != nil && cx.tree != nil && cx.tree.arena.isVerifyArena)
		if isVerify {
			return app, win, nil, time.Time{}, true
		}
		if eff != phaseIdle && eff != phaseBuild && eff != phaseDraining {
			panic(lifecyclePhaseError{op: op, phase: eff.String()})
		}
		a.src.depBind(app, op)
	} else if cx != nil && cx.tree != nil && cx.tree.arena.isVerifyArena {
		return nil, win, nil, time.Time{}, true
	}
	if cx != nil && cx.theme != nil {
		th = cx.theme
	} else if app != nil {
		th = app.Theme()
	} else {
		th = LightTheme()
	}
	if cx != nil && !cx.now.IsZero() {
		now = cx.now
	} else if win != nil {
		now = win.currentNow()
	} else {
		now = time.Now()
	}
	return app, win, th, now, false
}

func (a *Animated[T]) notifyDeclarativeChanged(app *App) {
	if app != nil && app.effectivePhase() == phaseBuild {
		app.motion.declarativeNotifyDepth++
		defer func() { app.motion.declarativeNotifyDepth-- }()
	}
	a.src.notifyChanged()
}

// Set immediately sets the animated value to v, clearing any in-flight animation,
// loop, or pending completion callback.
func (a *Animated[T]) Set(v T) {
	if a == nil {
		return
	}
	app := a.src.ownerApp
	if app == nil {
		if act, ok := currentActiveUIApp(currentGoroutineID()); ok {
			app = act
		}
	}
	checkWriteAllowed(app, "Animated.Set")
	if !isValidAnimatedValue(v) {
		return
	}
	a.cancelPendingSettle()
	a.ch = animChannel{}
	a.targetRaw = v
	a.fromRaw = v
	a.keysRaw = nil
	a.totalDur = 0
	a.loopDelay = 0
	a.loop = false
	a.loopThemeTime = false
	a.suppressedLoop = false
	a.startEpoch = effectiveMotionEpoch(app).versionFor(a.axis)
	a.src.notifyChanged()
}

func (a *Animated[T]) recordAnimatedTx(app *App, prevOwnerApp *App) {
	tx := activeTxForApp(app)
	if tx == nil {
		return
	}
	tx.recordDeclarativeWriteCaller()
	if tx.hasAnimatedKey(a) {
		return
	}
	prevVer := a.src.version
	prevCh := a.ch
	prevTarget := a.targetRaw
	prevFrom := a.fromRaw
	var prevKeys []T
	if len(a.keysRaw) > 0 {
		prevKeys = slices.Clone(a.keysRaw)
	}
	prevTotalDur := a.totalDur
	prevLoopDelay := a.loopDelay
	prevStartEpoch := a.startEpoch
	prevAxis := a.axis
	prevLoop := a.loop
	prevLoopThemeTime := a.loopThemeTime
	prevSuppressedLoop := a.suppressedLoop
	prevSettle := a.settle
	prevSettleWin := a.settleWin
	prevSettleOwner := a.settleOwner
	prevSettleKey := a.settleKey
	prevSettleGen := a.settleGen
	prevSettleAt := a.settleAt
	prevSettleFn := a.settleFn
	prevSettleMeta := a.settleMeta
	var prevTimerAt time.Time
	hasPrevTimer := false
	if prevSettleGen != 0 {
		if w := prevSettleWin.Value(); w != nil {
			prevTimerAt, hasPrevTimer = w.timers.peekInternalTimerAt(internalTimerAnimSettle, prevSettleKey)
		}
	}
	tx.addAnimatedEntry(
		a,
		func() {
			sameActiveTimer := prevSettleGen != 0 &&
				a.settleGen == prevSettleGen &&
				a.settleKey == prevSettleKey &&
				a.settleWin == prevSettleWin
			if !sameActiveTimer && a.settleGen != 0 {
				if curW := a.settleWin.Value(); curW != nil {
					curW.timers.cancelInternalTimer(internalTimerAnimSettle, a.settleKey)
				}
			}
			a.src.ownerApp = prevOwnerApp
			a.src.version = prevVer
			a.ch = prevCh
			a.targetRaw = prevTarget
			a.fromRaw = prevFrom
			a.keysRaw = prevKeys
			a.totalDur = prevTotalDur
			a.loopDelay = prevLoopDelay
			a.startEpoch = prevStartEpoch
			a.axis = prevAxis
			a.loop = prevLoop
			a.loopThemeTime = prevLoopThemeTime
			a.suppressedLoop = prevSuppressedLoop
			a.settle = prevSettle
			a.settleWin = prevSettleWin
			a.settleOwner = prevSettleOwner
			a.settleKey = prevSettleKey
			a.settleGen = prevSettleGen
			a.settleAt = prevSettleAt
			a.settleFn = prevSettleFn
			a.settleMeta = prevSettleMeta
			if !sameActiveTimer && prevSettleGen != 0 {
				if w, ok := a.liveSettleWindow(); ok {
					fireAt := prevSettleAt
					if hasPrevTimer {
						fireAt = prevTimerAt
					}
					a.settleGen = w.timers.scheduleInternalTimerWithMeta(
						w,
						internalTimerAnimSettle,
						a.settleKey,
						fireAt,
						a.settleOwner,
						a.settleMeta,
						a.fireSettled,
					)
				} else {
					a.settleGen = 0
				}
			}
		},
		func(pass *notifyPass) {
			a.src.notifyRollback(pass)
		},
	)
}

func allValidAnimatedValues[T animatedValue](values []T) bool {
	for _, v := range values {
		if !isValidAnimatedValue(v) {
			return false
		}
	}
	return true
}

// AnimateTo animates a toward target with timing t.
// Calling AnimateTo declaratively with the same non-loop target is a no-op.
func (a *Animated[T]) AnimateTo(cx *Cx, target T, t Timing) *Animated[T] {
	if a == nil {
		return nil
	}
	prevOwnerApp := a.src.ownerApp
	app, win, th, now, skip := a.checkDeclarativeWrite(cx, "Animated.AnimateTo")
	if skip {
		return a
	}
	if !isValidAnimatedValue(target) {
		if prevOwnerApp != a.src.ownerApp {
			a.recordAnimatedTx(app, prevOwnerApp)
		}
		return a
	}
	isColor := isColorAnimated[T]()
	axis := motionAxisMovement
	if isColor {
		axis = motionAxisAllMotion
	}
	mode := effectiveMotionMode(app, win)
	epoch := effectiveMotionEpoch(app)
	curEpoch := epoch.versionFor(axis)

	// Sole same-target fast path: preserve zero-value Animated[Color] hit and
	// never resurrect a channel settled across a motion-epoch bump.
	keyframesInFlight := len(a.keysRaw) >= 2 && a.ch.phase != animSettled && now.Before(a.ch.end) && a.startEpoch == curEpoch && motionModeAllowsAxis(mode, axis)
	if !a.loop && !a.suppressedLoop && !keyframesInFlight && a.targetRaw == target {
		if a.axis != axis || a.startEpoch != curEpoch || len(a.keysRaw) > 0 || prevOwnerApp != a.src.ownerApp {
			a.recordAnimatedTx(app, prevOwnerApp)
		}
		a.axis = axis
		if a.startEpoch != curEpoch || len(a.keysRaw) > 0 {
			if a.startEpoch != curEpoch && a.settle == settlePending {
				a.settle = settleReady
				a.settleAt = now
			}
			a.ch = animChannel{}
			a.keysRaw = nil
			a.totalDur = 0
			a.startEpoch = curEpoch
		}
		return a
	}

	curVal, curVel, _, _ := a.evalAt(now, mode, epoch, th)
	curVec, dims := animatedToVec4(curVal, th)
	toVec, _ := animatedToVec4(target, th)

	a.recordAnimatedTx(app, prevOwnerApp)
	a.cancelPendingSettle()
	a.loop = false
	a.loopThemeTime = false
	a.suppressedLoop = false
	a.keysRaw = nil
	a.totalDur = 0
	a.loopDelay = 0
	a.fromRaw = curVal
	a.targetRaw = target
	a.axis = axis
	a.startEpoch = curEpoch

	dur, delay, ease := t.resolve(th)
	if dur <= 0 || !motionModeAllowsAxis(mode, axis) {
		a.ch = animChannel{from: toVec, to: toVec, dims: dims}
		a.armSettlePending(cx, now, true, isColor)
		a.notifyDeclarativeChanged(app)
		return a
	}
	started := a.ch.startTo(curVec, toVec, curVel, dims, now, dur, delay, ease)
	if !started {
		a.armSettlePending(cx, now, true, isColor)
	} else {
		a.armSettlePending(cx, a.ch.end, false, isColor)
	}
	a.notifyDeclarativeChanged(app)
	return a
}

// Keyframes steps through values over t's total duration, dividing time equally
// across segments. Spring easings fall back to EaseInOut.
func (a *Animated[T]) Keyframes(cx *Cx, t Timing, values ...T) *Animated[T] {
	if a == nil || len(values) == 0 {
		return a
	}
	prevOwnerApp := a.src.ownerApp
	app, win, th, now, skip := a.checkDeclarativeWrite(cx, "Animated.Keyframes")
	if skip {
		return a
	}
	if !allValidAnimatedValues(values) {
		if prevOwnerApp != a.src.ownerApp {
			a.recordAnimatedTx(app, prevOwnerApp)
		}
		return a
	}
	isColor := isColorAnimated[T]()
	axis := motionAxisMovement
	if isColor {
		axis = motionAxisAllMotion
	}
	mode := effectiveMotionMode(app, win)
	curEpoch := effectiveMotionEpoch(app).versionFor(axis)
	lastVal := values[len(values)-1]

	a.recordAnimatedTx(app, prevOwnerApp)
	a.cancelPendingSettle()
	a.loop = false
	a.loopThemeTime = false
	a.suppressedLoop = false
	a.loopDelay = 0
	a.targetRaw = lastVal
	a.axis = axis
	a.startEpoch = curEpoch

	dur, delay, ease := t.resolve(th)
	if len(values) == 1 || dur <= 0 || !motionModeAllowsAxis(mode, axis) {
		toVec, dims := animatedToVec4(lastVal, th)
		a.keysRaw = nil
		a.totalDur = 0
		a.fromRaw = lastVal
		a.ch = animChannel{from: toVec, to: toVec, dims: dims}
		a.armSettlePending(cx, now, true, isColor)
		a.notifyDeclarativeChanged(app)
		return a
	}
	normEase := normalizeKeyframesEase(ease)
	a.keysRaw = slices.Clone(values)
	a.fromRaw = values[0]
	a.totalDur = dur
	startAt := now.Add(delay)
	endAt := startAt.Add(dur)
	initPhase := animMoving
	if delay > 0 {
		initPhase = animDelayed
	}
	a.ch = animChannel{
		start: startAt,
		end:   endAt,
		dur:   dur,
		ease:  normEase,
		phase: initPhase,
	}
	a.armSettlePending(cx, endAt, false, isColor)
	a.notifyDeclarativeChanged(app)
	return a
}

// Loop repeats through values indefinitely. Delay applies only to the first cycle.
// Under MotionWithoutMovement or MotionInstant, Loop rests at values[0] without settling.
func (a *Animated[T]) Loop(cx *Cx, t Timing, values ...T) *Animated[T] {
	if a == nil || len(values) == 0 {
		return a
	}
	prevOwnerApp := a.src.ownerApp
	app, win, th, now, skip := a.checkDeclarativeWrite(cx, "Animated.Loop")
	if skip {
		return a
	}
	if !allValidAnimatedValues(values) {
		if prevOwnerApp != a.src.ownerApp {
			a.recordAnimatedTx(app, prevOwnerApp)
		}
		return a
	}
	mode := effectiveMotionMode(app, win)
	curEpoch := effectiveMotionEpoch(app).versionFor(motionAxisMovement)
	themeTime := t.duration == 0
	ease := normalizeKeyframesEase(t.easing)
	delay := max(0, t.delay)

	// Step 1: restricted motion mode takes highest precedence.
	if !motionModeAllowsAxis(mode, motionAxisMovement) {
		if a.matchesStationaryLoop(curEpoch, values[0], true) {
			if prevOwnerApp != a.src.ownerApp {
				a.recordAnimatedTx(app, prevOwnerApp)
			}
			return a
		}
		a.recordAnimatedTx(app, prevOwnerApp)
		a.cancelPendingSettle()
		a.targetRaw = values[0]
		a.fromRaw = values[0]
		a.keysRaw = nil
		a.totalDur = 0
		a.loopDelay = 0
		a.ch = animChannel{}
		a.loop = false
		a.loopThemeTime = false
		a.suppressedLoop = true
		a.axis = motionAxisMovement
		a.startEpoch = curEpoch
		a.notifyDeclarativeChanged(app)
		return a
	}

	// Step 2: resolve implicit theme duration while preserving running cycle period.
	sameBase := a.matchesRunningLoop(curEpoch, ease, delay, values)
	var dur time.Duration
	if sameBase && a.loopThemeTime && themeTime {
		dur = a.totalDur
	} else {
		dur, _, _ = t.resolve(th)
	}

	// Step 3: universal sameLoop idempotency guard.
	if sameBase && a.totalDur == dur && a.loopThemeTime == themeTime {
		if prevOwnerApp != a.src.ownerApp {
			a.recordAnimatedTx(app, prevOwnerApp)
		}
		return a
	}

	// Step 4: degenerate single-value or non-positive duration stops at values[0].
	if len(values) == 1 || dur <= 0 {
		if a.matchesStationaryLoop(curEpoch, values[0], false) {
			if prevOwnerApp != a.src.ownerApp {
				a.recordAnimatedTx(app, prevOwnerApp)
			}
			return a
		}
		a.recordAnimatedTx(app, prevOwnerApp)
		a.cancelPendingSettle()
		a.loop = false
		a.loopThemeTime = false
		a.suppressedLoop = false
		a.keysRaw = nil
		a.totalDur = 0
		a.loopDelay = 0
		a.ch = animChannel{}
		a.targetRaw = values[0]
		a.fromRaw = values[0]
		a.axis = motionAxisMovement
		a.startEpoch = curEpoch
		a.notifyDeclarativeChanged(app)
		return a
	}
	a.recordAnimatedTx(app, prevOwnerApp)
	a.cancelPendingSettle()

	// Step 5: start loop explicitly recording ch.ease, start, and targetRaw.
	a.keysRaw = slices.Clone(values)
	a.targetRaw = values[0]
	a.fromRaw = values[0]
	a.ch = animChannel{ease: ease, start: now.Add(delay)}
	a.loop = true
	a.suppressedLoop = false
	a.loopThemeTime = themeTime
	a.axis = motionAxisMovement
	a.startEpoch = curEpoch
	a.totalDur = dur
	a.loopDelay = delay
	a.notifyDeclarativeChanged(app)
	return a
}

func (a *Animated[T]) matchesRunningLoop(curEpoch uint64, ease Easing, delay time.Duration, values []T) bool {
	return a.loop && !a.suppressedLoop && a.axis == motionAxisMovement &&
		a.startEpoch == curEpoch && a.ch.ease == ease && a.loopDelay == delay &&
		slices.Equal(a.keysRaw, values)
}

func (a *Animated[T]) matchesStationaryLoop(curEpoch uint64, first T, suppressed bool) bool {
	return !a.loop && a.suppressedLoop == suppressed && a.axis == motionAxisMovement &&
		a.startEpoch == curEpoch && a.targetRaw == first && len(a.keysRaw) == 0 &&
		a.ch.phase == animSettled && a.settle == settleNone
}

// OnSettled registers or replaces the completion callback for the most recent
// AnimateTo or Keyframes animation.
func (a *Animated[T]) OnSettled(fn func(*Cx)) {
	if a == nil {
		return
	}
	app := a.src.ownerApp
	if app == nil {
		if sw := a.settleWin.Value(); sw != nil {
			app = sw.app
		}
	}
	if app == nil {
		if act, ok := currentActiveUIApp(currentGoroutineID()); ok {
			app = act
		}
	}
	if app != nil {
		app.checkUIThread("Animated.OnSettled")
		if app.isVerifyReadOnly() {
			return
		}
		eff := app.effectivePhase()
		if eff != phaseIdle && eff != phaseBuild && eff != phaseDraining {
			panic(lifecyclePhaseError{op: "Animated.OnSettled", phase: eff.String()})
		}
	} else if isActiveUIAppVerifyReadOnly() {
		return
	}
	if a.settle == settleNone || a.settle == settleRun {
		return
	}
	w, ok := a.liveSettleWindow()
	if !ok {
		a.recordAnimatedTx(app, a.src.ownerApp)
		a.clearSettleTimerRefs()
		a.settle = settleNone
		return
	}
	if fn == nil {
		if a.settleGen != 0 || a.settleFn != nil {
			a.recordAnimatedTx(app, a.src.ownerApp)
		}
		if a.settleGen != 0 {
			w.timers.cancelInternalTimer(internalTimerAnimSettle, a.settleKey)
			a.settleGen = 0
		}
		a.settleFn = nil
		return
	}
	a.recordAnimatedTx(app, a.src.ownerApp)
	if a.settleGen != 0 {
		a.settleFn = fn
		return
	}
	now := w.currentNow()
	fireAt := a.settleAt
	mode := effectiveMotionMode(w.app, w)
	epoch := effectiveMotionEpoch(w.app)
	if a.settle == settleReady || !now.Before(fireAt) || epoch.versionFor(a.axis) != a.startEpoch || !motionModeAllowsAxis(mode, a.axis) {
		fireAt = now
	}
	a.settleFn = fn
	a.settleGen = w.timers.scheduleInternalTimerWithMeta(
		w,
		internalTimerAnimSettle,
		a.settleKey,
		fireAt,
		a.settleOwner,
		a.settleMeta,
		a.fireSettled,
	)
}
