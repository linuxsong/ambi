package core

import (
	"math"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// newAnimManualHeadless constructs a 320x200 manual-clock test core.
// allowVerify=true inherits AMBI_VERIFY_INCREMENTAL (3-pass stratification);
// pass withVerifyIncremental(true) in opts for tests that directly assert
// in-frame oracle diagnostics, or allowVerify=false to disable oracle checks.
func newAnimManualHeadless(t *testing.T, root Element, allowVerify bool, opts ...testCoreOption) *headlessCore {
	t.Helper()
	allOpts := make([]testCoreOption, 0, len(opts)+2)
	allOpts = append(allOpts, withSize(320, 200))
	if !allowVerify {
		allOpts = append(allOpts, withVerifyIncremental(false))
	}
	allOpts = append(allOpts, opts...)
	return newTestCore(t, root, allOpts...)
}

func TestBuildCrossSiblingReadAfterWriteAndFinishCommitDeps(t *testing.T) {
	t.Parallel()

	t.Run("write_before_read_zero_extra_frames", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		builds := 0
		var seen float32
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if !IsVerifyReadOnly(cx) {
				builds++
			}
			anim.AnimateTo(cx, 10, Timing{}.Duration(0))
			seen = anim.Value(cx)
			return Div()
		}), true)
		hc.Settle()
		if builds != 1 || hc.Counters().Renders != 1 || seen != 10 {
			t.Fatalf("write-before-read: builds=%d renders=%d seen=%v, want 1 / 1 / 10", builds, hc.Counters().Renders, seen)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("same_component_read_then_write_converges_next_frame", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		trigger := NewState(false)
		var lastSeen float32
		builds := 0
		hc := newAnimManualHeadless(t, Div(Func(func(cx *Cx) Element {
			builds++
			lastSeen = anim.Value(cx)
			if trigger.Get(cx) {
				anim.AnimateTo(cx, 42, Timing{}.Duration(0))
			}
			return Div()
		})), false)
		hc.Settle()
		if lastSeen != 0 || builds != 1 {
			t.Fatalf("initial: builds=%d seen=%v", builds, lastSeen)
		}
		trigger.Set(true)
		hc.Settle()
		if lastSeen != 42 || builds != 3 {
			t.Fatalf("same-component read-after-write: builds=%d seen=%v, want 3 / 42", builds, lastSeen)
		}
	})

	t.Run("nested_and_cross_sibling_read_after_write_and_computed_check_clean", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		trigger := NewState(false)
		sibAReads := 0
		var sibASeen float32
		parentSeen := float32(-1)
		// Computed always returns 0 (parity of int(v)%1) to exercise Check->Clean.
		constComp := NewComputed(func(rc ReadContext) int {
			_ = anim.Target()
			return 0
		})
		// Computed depending on anim via State mirror or direct Animated dependency via Check->Clean:
		// Use a real Computed reading State triggered by sibling write, plus direct Animated cross-sibling.
		_ = constComp
		parityBuilds := 0
		parityState := NewState(0)
		parityComp := NewComputed(func(rc ReadContext) int { return parityState.Get(rc) % 2 })
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			parentSeen = anim.Value(cx)
			return Column(
				Func(func(cx *Cx) Element {
					sibAReads++
					sibASeen = anim.Value(cx)
					return Div()
				}),
				Func(func(cx *Cx) Element {
					parityBuilds++
					_ = parityComp.Get(cx)
					return Div()
				}),
				Func(func(cx *Cx) Element {
					if trigger.Get(cx) {
						anim.AnimateTo(cx, 77, Timing{}.Duration(0))
					}
					return Div()
				}),
			)
		}), false)
		hc.Settle()
		if sibASeen != 0 || parentSeen != 0 {
			t.Fatalf("initial: parent=%v sibA=%v", parentSeen, sibASeen)
		}
		parityBefore := parityBuilds
		parityState.Set(2) // same parity => Check -> Clean (no rebuild)
		hc.Settle()
		if parityBuilds != parityBefore {
			t.Fatalf("Computed Check->Clean unexpectedly rebuilt: %d -> %d", parityBefore, parityBuilds)
		}
		trigger.Set(true)
		hc.Settle()
		if sibASeen != 77 || parentSeen != 77 || sibAReads < 2 {
			t.Fatalf("cross-sibling/nested convergence failed: parent=%v sibA=%v sibAReads=%d", parentSeen, sibASeen, sibAReads)
		}
	})

	t.Run("commit_record_and_merge_on_panic_hit_dep_is_stale_and_abort_dual_branch", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		tree := newTreeStore(app)
		src := NewState(1)
		comp := NewComputed(func(rc ReadContext) int { return src.Get(rc) * 10 })
		cx := tree.baseCx()
		// Prime Computed cleanly (version=1).
		if got := comp.Get(cx); got != 10 {
			t.Fatalf("comp = %d, want 10", got)
		}

		// 1. commitRecord hits depIsStale() when cold/hot Computed is invalidated mid-record.
		sub1 := &nodeSubscriber{tree: tree, nodeID: 0, kind: subReconcile, isRoot: true}
		rec1 := sub1.beginRecord()
		cx1 := *cx
		cx1.readTarget = rec1
		_ = comp.Get(&cx1)
		src.Set(2) // comp becomes stale (depIsStale() == true) while version stays 1
		sub1.commitRecord()
		if sub1.state != computedCheck {
			t.Fatalf("commitRecord with stale Computed: state=%v, want computedCheck", sub1.state)
		}
		sub1.clearDeps()

		// 2. commitRecordMergeOnPanic hits depIsStale() on newly recorded dep.
		if got := comp.Get(cx); got != 20 {
			t.Fatalf("comp = %d, want 20", got)
		}
		sub2 := &nodeSubscriber{tree: tree, nodeID: 0, kind: subReconcile, isRoot: true}
		rec2 := sub2.beginRecord()
		cx2 := *cx
		cx2.readTarget = rec2
		_ = comp.Get(&cx2)
		src.Set(3) // comp becomes stale mid-record before catchable panic
		sub2.commitRecordMergeOnPanic()
		if sub2.state != computedCheck {
			t.Fatalf("commitRecordMergeOnPanic with stale Computed: state=%v, want computedCheck", sub2.state)
		}
		sub2.clearDeps()

		// 3. abortRecord covers both recording==false and recording==true branches.
		sub3 := &nodeSubscriber{tree: tree, kind: subReconcile}
		sub3.abortRecord() // recording == false no-op
		rec3 := sub3.beginRecord()
		rec3.recordWakeAt(time.Unix(100, 0))
		sub3.abortRecord() // recording == true clears delayWakeAt
		if sub3.recording || !sub3.nextReads.delayWakeAt.IsZero() {
			t.Fatalf("abortRecord failed to clear state: recording=%v wakeAt=%v", sub3.recording, sub3.nextReads.delayWakeAt)
		}
	})
}

func TestAnimatedZeroValueGuardsAndOnSettledPhase(t *testing.T) {
	t.Parallel()

	t.Run("zero_value_early_exit_color_and_set", func(t *testing.T) {
		t.Parallel()
		var af Animated[float32]
		var ac Animated[Color]
		settledF, settledC := 0, 0
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			// Zero-value same-target early exit for float32 and Color.
			af.AnimateTo(cx, 0, Timing{}.Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settledF++ })
			ac.AnimateTo(cx, Color{}, Timing{}.Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settledC++ })
			return Div()
		}), true)
		hc.Settle()
		hc.Advance(300 * time.Millisecond)
		if settledF != 0 || settledC != 0 {
			t.Fatalf("zero-value same-target early exit must not arm OnSettled: f=%d c=%d", settledF, settledC)
		}

		// Set then same-target AnimateTo also early-exits cleanly.
		af.Set(5)
		hc.win.Run(func(cx *Cx) {
			af.AnimateTo(cx, 5, Timing{}.Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settledF++ })
		})
		hc.Advance(300 * time.Millisecond)
		if settledF != 0 || af.Target() != 5 {
			t.Fatalf("Set + same-target AnimateTo: settled=%d target=%v", settledF, af.Target())
		}
	})

	t.Run("first_write_target_and_set_restarts_loop", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		restarted := 0
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			restarted++
			a.Loop(cx, Timing{}.Ease(Linear).Duration(100*time.Millisecond), 0, 10)
			_ = a.Value(cx)
			return Div()
		}), false)
		hc.Settle()
		if !a.loop || a.Target() != 0 {
			t.Fatalf("expected active loop at target 0, got loop=%v target=%v", a.loop, a.Target())
		}
		before := restarted
		a.Set(3) // Clears full state and notifies subscribers -> restarts Loop on next Build.
		hc.Settle()
		if restarted <= before || !a.loop {
			t.Fatalf("Set did not notify/restart Loop: renders %d->%d loop=%v", before, restarted, a.loop)
		}
	})

	t.Run("delayed_spring_zero_v0_and_non_finite_ignored", func(t *testing.T) {
		t.Parallel()
		var af Animated[float32]
		var ap Animated[Point]
		var as Animated[Size]
		var ac Animated[Color]
		var ar Animated[Rect]
		nan := float32(math.NaN())
		inf := float32(math.Inf(1))

		hc := newAnimManualHeadless(t, Div(), false)
		hc.Settle()
		hc.win.Run(func(cx *Cx) {
			af.AnimateTo(cx, 100, Timing{}.Duration(200*time.Millisecond).Ease(Linear))
		})
		hc.Advance(50 * time.Millisecond)
		hc.win.Run(func(cx *Cx) {
			// Retarget with positive delay and critical spring -> v0 must be 0 (no forward overshoot past start).
			af.AnimateTo(cx, 0, Timing{}.Duration(200*time.Millisecond).Delay(50*time.Millisecond).Ease(SpringBounce(0)))
			if af.ch.v0 != (vec4{}) {
				t.Fatalf("delayed spring v0 = %+v, want zero", af.ch.v0)
			}
			// Non-finite values ignored across all 5 generic types.
			af.AnimateTo(cx, nan, Timing{}.Duration(100*time.Millisecond))
			af.AnimateTo(cx, inf, Timing{}.Duration(100*time.Millisecond))
			ap.AnimateTo(cx, Point{X: nan, Y: 1}, Timing{}.Duration(100*time.Millisecond))
			as.AnimateTo(cx, Size{Width: 1, Height: inf}, Timing{}.Duration(100*time.Millisecond))
			ac.AnimateTo(cx, Color{r: nan, a: 1}, Timing{}.Duration(100*time.Millisecond))
			ar.AnimateTo(cx, Rect{X: 1, Y: 2, Width: nan, Height: 4}, Timing{}.Duration(100*time.Millisecond))
			af.Keyframes(cx, Timing{}.Duration(100*time.Millisecond), 0, nan)
			af.Loop(cx, Timing{}.Duration(100*time.Millisecond), 0, inf)
		})
		if af.Target() != 0 || ap.Target() != (Point{}) || as.Target() != (Size{}) || ac.Target() != (Color{}) || ar.Target() != (Rect{}) {
			t.Fatal("non-finite values must be ignored across all 5 generic Animated types")
		}
	})

	t.Run("verify_readonly_noop_illegal_phase_and_cross_app_panic", func(t *testing.T) {
		t.Parallel()
		app1 := NewApp()
		app2 := NewApp()
		var a Animated[float32]
		cx1 := newCx(app1)
		cx2 := newCx(app2)

		a.AnimateTo(cx1, 5, Timing{}.Duration(0))
		// VerifyReadOnly is strict no-op for AnimateTo/Keyframes/Loop/OnSettled.
		app1.withVerifyReadOnly(nil, func() {
			a.AnimateTo(cx1, 99, Timing{}.Duration(100*time.Millisecond))
			a.Keyframes(cx1, Timing{}.Duration(100*time.Millisecond), 1, 2)
			a.Loop(cx1, Timing{}.Duration(100*time.Millisecond), 1, 2)
			a.OnSettled(func(*Cx) {})
		})
		if a.Target() != 5 {
			t.Fatalf("VerifyReadOnly mutated target: got %v, want 5", a.Target())
		}

		// Set panics in phaseBuild and phaseVerifyReadOnly.
		app1.withPhase(phaseBuild, func() {
			assertLifecycleOpPhase(t, "Animated.Set", phaseBuild.String(), func() { a.Set(1) })
		})
		app1.withVerifyReadOnly(nil, func() {
			assertLifecycleOpPhase(t, "Animated.Set", phaseVerifyReadOnly.String(), func() { a.Set(1) })
		})

		// Forbidden phases panic for declarative writes & OnSettled.
		for _, ph := range []framePhase{phaseComputed, phaseStyle, phasePaint, phaseMeasure} {
			app1.withPhase(ph, func() {
				assertLifecycleOpPhase(t, "Animated.AnimateTo", ph.String(), func() {
					a.AnimateTo(cx1, 10, Timing{}.Duration(100*time.Millisecond))
				})
				assertLifecycleOpPhase(t, "Animated.OnSettled", ph.String(), func() {
					a.OnSettled(func(*Cx) {})
				})
			})
		}

		// Cross-App access panics.
		assertLifecycleOpPhase(t, "Animated.AnimateTo", "cross-app access", func() {
			a.AnimateTo(cx2, 20, Timing{}.Duration(100*time.Millisecond))
		})
	})
}

func TestAnimatedColorSemanticDualState(t *testing.T) {
	t.Parallel()

	var ac Animated[Color]
	var got Color
	var mode string
	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		switch mode {
		case "anim":
			ac.AnimateTo(cx, ColorDanger, Timing{}.Duration(200*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear))
		case "kf":
			ac.Keyframes(cx, Timing{}.Duration(200*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear), ColorAccent, ColorDanger)
		case "loop":
			ac.Loop(cx, Timing{}.Duration(200*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear), ColorAccent, ColorDanger)
		}
		got = ac.Value(cx)
		return Div()
	}), false)

	// 1. Set(ColorAccent) preserves semantic token across theme switch.
	ac.Set(ColorAccent)
	hc.Settle()
	if got != ColorAccent || !got.IsSemantic() {
		t.Fatalf("Set semantic color lost token: %+v", got)
	}
	hc.app.SetTheme(DarkTheme())
	if got.Resolve(hc.app.Theme()) != DarkTheme().Accent.Resolve(DarkTheme()) {
		t.Fatal("semantic token did not follow DarkTheme")
	}
	hc.app.SetTheme(LightTheme())

	// 2. AnimateTo: Delay preserves semantic start -> mid is smooth literal -> settled returns semantic target.
	mode = "anim"
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Settle()
	if got != ColorAccent {
		t.Fatalf("AnimateTo delay start = %+v, want semantic ColorAccent", got)
	}
	hc.Advance(150 * time.Millisecond) // t0+150ms = midpoint of [50ms, 250ms]
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Frame()
	if got.IsSemantic() {
		t.Fatalf("AnimateTo mid-flight must be interpolated literal color, got semantic %+v", got)
	}
	hc.Advance(150 * time.Millisecond) // t0+300ms settled
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Frame()
	if got != ColorDanger {
		t.Fatalf("AnimateTo settled = %+v, want semantic ColorDanger", got)
	}

	// 3. Keyframes: Delay preserves keys[0], mid literal, settled returns last semantic color.
	mode = ""
	hc.win.Run(func(cx *Cx) {
		ac.Keyframes(cx, Timing{}.Duration(200*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear), ColorAccent, ColorDanger)
	})
	hc.Settle()
	if got != ColorAccent {
		t.Fatalf("Keyframes delay start = %+v, want ColorAccent", got)
	}
	hc.Advance(150 * time.Millisecond)
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Frame()
	if got.IsSemantic() {
		t.Fatalf("Keyframes mid-flight must be literal, got %+v", got)
	}
	hc.Advance(150 * time.Millisecond)
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Frame()
	if got != ColorDanger {
		t.Fatalf("Keyframes settled = %+v, want ColorDanger", got)
	}

	// 4. Loop: Delay preserves keys[0], mid literal, restricted mode rests at semantic keys[0].
	mode = "loop"
	hc.win.pipeline.tree.rootSub.state = computedDirty
	hc.Settle()
	if got != ColorAccent {
		t.Fatalf("Loop delay start = %+v, want ColorAccent", got)
	}
	hc.app.setMotionMode(platform.MotionWithoutMovement)
	hc.Settle()
	if got != ColorAccent || !got.IsSemantic() {
		t.Fatalf("Loop restricted mode = %+v, want semantic ColorAccent", got)
	}
}

func TestAnimatedADR033MatrixAndAsyncSettleAdvance(t *testing.T) {
	t.Parallel()

	t.Run("color_non_loop_exception_and_epoch_advance_with_oracle", func(t *testing.T) {
		t.Parallel()
		var af Animated[float32]
		var ac Animated[Color]
		var acLoop Animated[Color]
		settledF, settledC, settledCLoop := 0, 0, 0
		var valF float32
		var valC Color
		var animF, animC bool

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			valF = af.Value(cx)
			animF = af.Animating(cx)
			valC = ac.Value(cx)
			animC = ac.Animating(cx)
			_ = acLoop.Value(cx)
			return Div()
		}), true)
		hc.Settle()

		// Start in MotionFull: float32 AnimateTo, Color AnimateTo, Color Loop.
		hc.win.Run(func(cx *Cx) {
			af.AnimateTo(cx, 100, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settledF++ })
			ac.AnimateTo(cx, White, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settledC++ })
			acLoop.Loop(cx, Timing{}.Ease(Linear).Duration(200*time.Millisecond), Black, White).OnSettled(func(*Cx) { settledCLoop++ })
		})
		hc.Advance(50 * time.Millisecond)
		if !animF || !animC || valF <= 0 || valF >= 100 {
			t.Fatalf("MotionFull mid-flight invalid: valF=%v animF=%v animC=%v", valF, animF, animC)
		}

		// Switch to MotionWithoutMovement:
		// - float32 snaps immediately and its OnSettled advances asynchronously;
		// - Color Loop stops at first value (no OnSettled);
		// - Color AnimateTo keeps smoothly interpolating and its OnSettled is NOT advanced!
		hc.app.setMotionMode(platform.MotionWithoutMovement)
		// Same-mode set is no-op.
		movVerBefore := hc.app.motion.movementVersion
		hc.app.setMotionMode(platform.MotionWithoutMovement)
		if hc.app.motion.movementVersion != movVerBefore {
			t.Fatal("same-mode setMotionMode must be a no-op")
		}
		hc.Settle()
		if valF != 100 || animF || settledF != 1 {
			t.Fatalf("WithoutMovement float32: valF=%v animF=%v settledF=%d, want 100/false/1", valF, animF, settledF)
		}
		if !animC || settledC != 0 || valC == White {
			t.Fatalf("WithoutMovement Color AnimateTo must keep interpolating: valC=%+v animC=%v settledC=%d", valC, animC, settledC)
		}
		if acLoop.Value(hc.win.pipeline.tree.baseCx()) != Black || settledCLoop != 0 {
			t.Fatalf("WithoutMovement Color Loop must rest at first value without settling")
		}

		// Switch to MotionInstant: now Color AnimateTo snaps and its OnSettled fires once asynchronously.
		hc.app.setMotionMode(platform.MotionInstant)
		hc.Settle()
		if valC != White || animC || settledC != 1 {
			t.Fatalf("MotionInstant Color AnimateTo: valC=%+v animC=%v settledC=%d, want White/false/1", valC, animC, settledC)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed after MotionInstant: %v", err)
		}
	})

	t.Run("cross_epoch_same_target_never_resurrects_and_loop_restarts_on_return", func(t *testing.T) {
		t.Parallel()
		var af Animated[float32]
		var lp Animated[float32]
		settled := 0
		var gotF float32
		var animF bool
		redeclareLoop := false
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if redeclareLoop {
				lp.Loop(cx, Timing{}.Ease(Linear).Duration(200*time.Millisecond), 0, 10)
			}
			gotF = af.Value(cx)
			animF = af.Animating(cx)
			return Div()
		}), true)
		hc.Settle()

		// Full (in-flight) -> WithoutMovement -> Full -> same-target AnimateTo:
		// must clear ch/keysRaw, keep Animating()==false, not jump backward or double-settle!
		hc.win.Run(func(cx *Cx) {
			af.AnimateTo(cx, 50, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
			lp.Loop(cx, Timing{}.Ease(Linear).Duration(200*time.Millisecond), 0, 10)
		})
		hc.Advance(50 * time.Millisecond)
		hc.app.setMotionMode(platform.MotionWithoutMovement)
		hc.Settle()
		if settled != 1 || gotF != 50 {
			t.Fatalf("after WithoutMovement: gotF=%v settled=%d", gotF, settled)
		}
		// Return to MotionFull: suppressed/old animations must NOT replay on their own.
		hc.app.setMotionMode(platform.MotionFull)
		hc.Advance(20 * time.Millisecond)
		if gotF != 50 || animF || lp.Animating(hc.win.pipeline.tree.baseCx()) {
			t.Fatalf("returning to MotionFull must not replay settled/suppressed animations: gotF=%v animF=%v", gotF, animF)
		}
		// Same-target AnimateTo across epoch must clear stale channel and never resurrect.
		hc.win.Run(func(cx *Cx) {
			af.AnimateTo(cx, 50, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
		})
		hc.Advance(50 * time.Millisecond)
		if gotF != 50 || animF || settled != 1 || af.ch.phase != animSettled {
			t.Fatalf("cross-epoch same-target AnimateTo resurrected old anim: gotF=%v animF=%v settled=%d phase=%v",
				gotF, animF, settled, af.ch.phase)
		}

		// Redeclaring Loop with identical params after returning to MotionFull restarts cleanly!
		redeclareLoop = true
		hc.win.pipeline.tree.rootSub.state = computedDirty
		hc.Settle()
		hc.Advance(100 * time.Millisecond)
		if !lp.loop || lp.suppressedLoop {
			t.Fatalf("redeclared Loop after returning to MotionFull did not restart: loop=%v suppressed=%v", lp.loop, lp.suppressedLoop)
		}
	})

	t.Run("non_manual_clock_headless_and_nil_clock_guards", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		// Nil clock guards.
		if a.Value(nil) != 0 || a.Animating(nil) {
			t.Fatal("nil FrameClock must return stationary zero")
		}
		var nilCx *Cx
		if a.Value(nilCx) != 0 || a.Animating(nilCx) {
			t.Fatal("typed-nil *Cx must return stationary zero")
		}
		// Headless without ManualClock resolves to MotionInstant without mutating app.motion.mode.
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:        Div(),
			Width:       200,
			Height:      100,
			ManualClock: false,
		})
		defer hc.Close()
		hc.Settle()
		if hc.app.motion.mode != platform.MotionFull {
			t.Fatalf("app.motion.mode mutated: %v", hc.app.motion.mode)
		}
		settled := 0
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 88, Timing{}.Ease(Linear).Duration(500*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
		})
		hc.Settle()
		if a.Value(hc.win.pipeline.tree.baseCx()) != 88 || settled != 1 {
			t.Fatalf("headless without ManualClock must snap instantly and settle once: val=%v settled=%d",
				a.Value(hc.win.pipeline.tree.baseCx()), settled)
		}
	})
}

func TestAnimatedOnSettled4StateMachineAndResolveOwner(t *testing.T) {
	t.Parallel()

	t.Run("offline_and_windowless_cx_safe", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		app := NewApp()
		windowlessCx := newCx(app)
		called := 0
		a.AnimateTo(windowlessCx, 10, Timing{}.Ease(Linear).Duration(100*time.Millisecond)).OnSettled(func(*Cx) { called++ })
		if a.settle != settleNone || called != 0 {
			t.Fatalf("windowless Cx must not arm settle: state=%v called=%d", a.settle, called)
		}
		offlineCx := &Cx{app: app, offline: &offlineNodeCtx{}}
		a.AnimateTo(offlineCx, 20, Timing{}.Ease(Linear).Duration(100*time.Millisecond)).OnSettled(func(*Cx) { called++ })
		if a.settle != settleNone || called != 0 {
			t.Fatalf("offline Cx must not arm settle: state=%v called=%d", a.settle, called)
		}
	})

	t.Run("four_state_transitions_late_attach_replace_and_zero_dur_keyframes", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		hc := newAnimManualHeadless(t, Div(), false)
		hc.Settle()

		calls1, calls2 := 0, 0
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 10, Timing{}.Ease(Linear).Duration(100*time.Millisecond))
			a.OnSettled(func(*Cx) { calls1++ })
			// Replacing callback before settle does not stack.
			a.OnSettled(func(*Cx) { calls2++ })
		})
		hc.Advance(100 * time.Millisecond)
		if calls1 != 0 || calls2 != 1 {
			t.Fatalf("replace before settle: calls1=%d calls2=%d, want 0/1", calls1, calls2)
		}
		// Calling OnSettled again after settleRun is a no-op.
		hc.win.Run(func(*Cx) {
			a.OnSettled(func(*Cx) { calls2++ })
		})
		hc.Advance(50 * time.Millisecond)
		if calls2 != 1 {
			t.Fatalf("OnSettled after settleRun must be no-op, got %d", calls2)
		}

		// Late attach after animation already ended fires once asynchronously at 0ms.
		lateCalls := 0
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 20, Timing{}.Ease(Linear).Duration(50*time.Millisecond))
		})
		hc.Advance(100 * time.Millisecond)
		hc.win.Run(func(*Cx) {
			a.OnSettled(func(*Cx) { lateCalls++ })
		})
		if lateCalls != 0 {
			t.Fatal("late-attached OnSettled must run asynchronously, not synchronously")
		}
		hc.Settle()
		if lateCalls != 1 {
			t.Fatalf("late-attached OnSettled calls=%d, want 1", lateCalls)
		}

		// Single-value and zero-duration Keyframes trigger OnSettled once.
		kfSingle, kfZero := 0, 0
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Ease(Linear).Duration(100*time.Millisecond), 30).OnSettled(func(*Cx) { kfSingle++ })
		})
		hc.Settle()
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Duration(0), 30, 40).OnSettled(func(*Cx) { kfZero++ })
		})
		hc.Settle()
		if kfSingle != 1 || kfZero != 1 {
			t.Fatalf("degenerate Keyframes OnSettled: single=%d zero=%d, want 1/1", kfSingle, kfZero)
		}
	})

	t.Run("bidirectional_cancel_on_unmount_and_close_and_root_dirty", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		show := NewState(true)
		settled := 0
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div()
			}
			return Mount(func(*InitContext) *animTestComp {
				return &animTestComp{
					build: func(ccx *Cx) Element {
						a.AnimateTo(ccx, 50, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
						return Div()
					},
				}
			})
		}), false)
		hc.Settle()
		// Unmount owning component -> cancelInternalByOwner invokes fn(nil) clearing settle state cleanly.
		show.Set(false)
		hc.Settle()
		if a.settle != settleNone || a.settleWin.Value() != nil {
			t.Fatalf("unmount bidirectional cancel failed: state=%v win=%v", a.settle, a.settleWin.Value())
		}
		hc.Advance(300 * time.Millisecond)
		if settled != 0 {
			t.Fatalf("unmounted owner OnSettled must not fire, got %d", settled)
		}

		// Re-arming on root owner (ownerID == 0) marks rootSub dirty and fires cleanly.
		rootRenders := 0
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App:         hc.app,
			Root:        Func(func(cx *Cx) Element { rootRenders++; return Div() }),
			Width:       200,
			Height:      100,
			ManualClock: true,
		})
		defer hc2.Close()
		hc2.Settle()
		beforeRoot := rootRenders
		hc2.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 99, Timing{}.Ease(Linear).Duration(50*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
		})
		hc2.Advance(50 * time.Millisecond)
		if settled != 1 || rootRenders <= beforeRoot {
			t.Fatalf("ownerID==0 settle must dirty rootSub: settled=%d renders=%d->%d", settled, beforeRoot, rootRenders)
		}

		// Window close triggers closeAll bidirectional cancel fn(nil) cleanly.
		var aClose Animated[float32]
		hcClose := newHeadlessCore(corebridge.HeadlessConfig{Root: Div(), ManualClock: true})
		hcClose.Settle()
		hcClose.win.Run(func(cx *Cx) {
			aClose.AnimateTo(cx, 12, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).OnSettled(func(*Cx) { settled++ })
		})
		hcClose.Close()
		if aClose.settle != settleNone || aClose.settleWin.Value() != nil {
			t.Fatalf("closeAll bidirectional cancel failed: state=%v win=%v", aClose.settle, aClose.settleWin.Value())
		}

		// Never calling OnSettled must NOT pin a closed *Window; calling OnSettled afterward self-clears.
		var aNever Animated[float32]
		var neverWinWeak weak.Pointer[Window]
		func() {
			hcTmp := newHeadlessCore(corebridge.HeadlessConfig{Root: Div(), ManualClock: true})
			hcTmp.Settle()
			neverWinWeak = weak.Make(hcTmp.win)
			hcTmp.win.Run(func(cx *Cx) {
				aNever.AnimateTo(cx, 50, Timing{}.Ease(Linear).Duration(200*time.Millisecond))
			})
			hcTmp.Close()
		}()
		for range 20 {
			runtime.GC()
			if neverWinWeak.Value() == nil {
				break
			}
		}
		if neverWinWeak.Value() != nil {
			t.Fatal("Animated without OnSettled must not strongly pin closed *Window")
		}
		aNever.OnSettled(func(*Cx) { settled++ })
		if aNever.settle != settleNone || aNever.settleOwner != 0 || aNever.settleKey != 0 || aNever.settleWin.Value() != nil {
			t.Fatalf("OnSettled on GC'd/closed window must self-clear: state=%v owner=%d key=%d win=%v",
				aNever.settle, aNever.settleOwner, aNever.settleKey, aNever.settleWin.Value())
		}

		// OnSettled(fn) -> OnSettled(nil) allows re-attaching while window is live, and does not pin after close.
		var aNilReattach Animated[float32]
		reattachCalls := 0
		hc2.win.Run(func(cx *Cx) {
			aNilReattach.AnimateTo(cx, 10, Timing{}.Ease(Linear).Duration(60*time.Millisecond)).
				OnSettled(func(*Cx) { settled++ })
			aNilReattach.OnSettled(nil)
			aNilReattach.OnSettled(func(*Cx) { reattachCalls++ })
		})
		hc2.Advance(60 * time.Millisecond)
		if reattachCalls != 1 {
			t.Fatalf("OnSettled(nil) then re-attach on live window calls = %d, want 1", reattachCalls)
		}

		// Interrupting a scheduled OnSettled animation with Set() cancels the live internal timer via weak pointer.
		var aCancelLive Animated[float32]
		cancelLiveCalls := 0
		hc2.win.Run(func(cx *Cx) {
			aCancelLive.AnimateTo(cx, 88, Timing{}.Ease(Linear).Duration(100*time.Millisecond)).
				OnSettled(func(*Cx) { cancelLiveCalls++ })
			aCancelLive.Set(0)
		})
		hc2.Advance(150 * time.Millisecond)
		if cancelLiveCalls != 0 || aCancelLive.settle != settleNone || aCancelLive.settleGen != 0 {
			t.Fatalf("Set() must cancel scheduled OnSettled timer: calls=%d state=%v gen=%d",
				cancelLiveCalls, aCancelLive.settle, aCancelLive.settleGen)
		}

		var aNilClose Animated[float32]
		var nilCloseWinWeak weak.Pointer[Window]
		func() {
			hcTmp := newHeadlessCore(corebridge.HeadlessConfig{Root: Div(), ManualClock: true})
			hcTmp.Settle()
			nilCloseWinWeak = weak.Make(hcTmp.win)
			hcTmp.win.Run(func(cx *Cx) {
				aNilClose.AnimateTo(cx, 77, Timing{}.Ease(Linear).Duration(200*time.Millisecond)).
					OnSettled(func(*Cx) { settled++ })
				aNilClose.OnSettled(nil)
			})
			hcTmp.Close()
		}()
		for range 20 {
			runtime.GC()
			if nilCloseWinWeak.Value() == nil {
				break
			}
		}
		if nilCloseWinWeak.Value() != nil {
			t.Fatal("Animated after OnSettled(nil) must not strongly pin closed *Window")
		}
		aNilClose.OnSettled(func(*Cx) { settled++ })
		if aNilClose.settle != settleNone || aNilClose.settleOwner != 0 || aNilClose.settleKey != 0 {
			t.Fatalf("OnSettled after nil+close must self-clear: state=%v owner=%d key=%d",
				aNilClose.settle, aNilClose.settleOwner, aNilClose.settleKey)
		}

		// Unmounted owner without prior OnSettled self-clears via liveSettleWindow owner liveness check.
		var aDeadOwner Animated[float32]
		showOwner := NewState(true)
		hcOwner := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if !showOwner.Get(cx) {
				return Div()
			}
			return Mount(func(*InitContext) *animTestComp {
				return &animTestComp{
					build: func(ccx *Cx) Element {
						aDeadOwner.AnimateTo(ccx, 42, Timing{}.Ease(Linear).Duration(200*time.Millisecond))
						return Div()
					},
				}
			})
		}), false)
		hcOwner.Settle()
		showOwner.Set(false)
		hcOwner.Settle()
		hcOwner.win.Run(func(*Cx) {
			aDeadOwner.OnSettled(func(*Cx) { settled++ })
		})
		if aDeadOwner.settle != settleNone || aDeadOwner.settleOwner != 0 || aDeadOwner.settleKey != 0 {
			t.Fatalf("OnSettled on unmounted owner must self-clear: state=%v owner=%d key=%d",
				aDeadOwner.settle, aDeadOwner.settleOwner, aDeadOwner.settleKey)
		}
	})
}

type animTestComp struct {
	build func(*Cx) Element
}

func (c *animTestComp) Build(cx *Cx) Element {
	if c.build != nil {
		return c.build(cx)
	}
	return nil
}

func TestAnimatedKeyframesLoopBoundariesAndZeroDurDelay(t *testing.T) {
	t.Parallel()

	t.Run("implicit_loop_preserves_period_and_explicit_same_loop_idempotent", func(t *testing.T) {
		t.Parallel()
		var aImplicit, aExplicit Animated[float32]
		var explicitVal float32
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			aImplicit.Loop(cx, Timing{}.Ease(Linear), 0, 100)
			aExplicit.Loop(cx, Timing{}.Duration(200*time.Millisecond).Ease(Linear), 0, 1)
			explicitVal = aExplicit.Value(cx)
			return Div()
		}), false)
		hc.Settle()
		if aImplicit.totalDur != 200*time.Millisecond {
			t.Fatalf("initial implicit loop dur = %v, want 200ms", aImplicit.totalDur)
		}
		// Change Theme.DurationMedium to 500ms: running implicit Loop keeps original 200ms period.
		th := LightTheme()
		th.DurationMedium = 500 * time.Millisecond
		hc.app.SetTheme(th)
		hc.Advance(100 * time.Millisecond)
		if aImplicit.totalDur != 200*time.Millisecond {
			t.Fatalf("running implicit loop must preserve initial 200ms period, got %v", aImplicit.totalDur)
		}
		// Explicit Loop(cx, Timing{}.Ease(Linear).Duration(200ms), 0, 1) redeclared at t0+100ms hits sameLoop and stays at midpoint ~0.5!
		if math.Abs(float64(explicitVal-0.5)) > 1e-4 {
			t.Fatalf("explicit sameLoop at t0+100ms = %v, want 0.5 (must not reset to 0)", explicitVal)
		}

		// Explicit .Duration(0) interrupts running implicit Loop and rests at first value without OnSettled.
		settled := 0
		hc.win.Run(func(cx *Cx) {
			aImplicit.Loop(cx, Timing{}.Duration(0), 0, 100).OnSettled(func(*Cx) { settled++ })
		})
		hc.Settle()
		if aImplicit.loop || aImplicit.Target() != 0 || settled != 0 {
			t.Fatalf("explicit Duration(0) Loop: loop=%v target=%v settled=%d", aImplicit.loop, aImplicit.Target(), settled)
		}

		// Fresh Loop under Theme.DurationMedium == 0 rests at first value without OnSettled.
		thZero := LightTheme()
		thZero.DurationMedium = 0
		hc.app.SetTheme(thZero)
		var aFresh Animated[float32]
		hc.win.Run(func(cx *Cx) {
			aFresh.Loop(cx, Timing{}, 7, 9).OnSettled(func(*Cx) { settled++ })
		})
		hc.Settle()
		if aFresh.loop || aFresh.Target() != 7 || settled != 0 {
			t.Fatalf("zero-theme fresh Loop: loop=%v target=%v settled=%d", aFresh.loop, aFresh.Target(), settled)
		}
	})

	t.Run("loop_delay_first_cycle_only_and_atomic_transitions", func(t *testing.T) {
		t.Parallel()
		var a Animated[float32]
		settled := 0
		hc := newAnimManualHeadless(t, Div(), false)
		hc.Settle()
		t0 := hc.win.currentNow()

		// Loop Delay applies ONLY to the first cycle.
		hc.win.Run(func(cx *Cx) {
			a.Loop(cx, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear), 0, 10)
		})
		cx := hc.win.pipeline.tree.baseCx()
		cx.now = t0.Add(25 * time.Millisecond)
		if v := a.Value(cx); v != 0 || !a.Animating(cx) {
			t.Fatalf("Loop first-cycle delay: val=%v animating=%v", v, a.Animating(cx))
		}
		cx.now = t0.Add(150 * time.Millisecond) // exact end of cycle 1 => start of cycle 2 (NO delay!)
		if v := a.Value(cx); v != 0 {
			t.Fatalf("Loop cycle 2 start = %v, want 0", v)
		}
		cx.now = t0.Add(200 * time.Millisecond) // midpoint of cycle 2 => 5 (not delayed!)
		if v := a.Value(cx); math.Abs(float64(v-5)) > 1e-4 {
			t.Fatalf("Loop cycle 2 midpoint = %v, want 5 (delay must not repeat)", v)
		}

		// Loop(0, 1) -> AnimateTo(0): must NOT same-target early-exit; stops loop immediately!
		hc.win.Run(func(cx *Cx) {
			a.Loop(cx, Timing{}.Duration(100*time.Millisecond).Ease(Linear), 0, 1)
		})
		hc.Advance(50 * time.Millisecond)
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 0, Timing{}.Duration(100*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) { settled++ })
		})
		if a.loop {
			t.Fatal("Loop(0,1) -> AnimateTo(0) must clear loop immediately")
		}
		hc.Advance(120 * time.Millisecond)
		if settled != 1 {
			t.Fatalf("AnimateTo stopping loop must settle once, got %d", settled)
		}

		// Running same-start-and-end Keyframes(0, 1, 0) interrupted at midpoint by AnimateTo(0, 0ms)
		// must NOT hit the same-target fast path: clears keyframes, settles immediately, and fires OnSettled once.
		kfSettled := 0
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Duration(100*time.Millisecond).Ease(Linear), 0, 1, 0)
		})
		hc.Advance(50 * time.Millisecond)
		cx.now = hc.win.currentNow()
		if v := a.Value(cx); math.Abs(float64(v-1)) > 1e-3 {
			t.Fatalf("Keyframes(0,1,0) midpoint = %v, want 1", v)
		}
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 0, Timing{}.Duration(0)).OnSettled(func(*Cx) { kfSettled++ })
		})
		if a.keysRaw != nil {
			t.Fatalf("AnimateTo(0) interrupting Keyframes(0,1,0) must clear keysRaw immediately, got %v", a.keysRaw)
		}
		cx.now = hc.win.currentNow()
		if a.Animating(cx) || a.Value(cx) != 0 {
			t.Fatalf("post-interrupt Keyframes state: animating=%v val=%v, want (false, 0)", a.Animating(cx), a.Value(cx))
		}
		hc.Frame()
		if kfSettled != 1 {
			t.Fatalf("AnimateTo(0, 0ms) interrupting Keyframes(0,1,0) must settle once at current time, got %d", kfSettled)
		}

		// Naturally completed Keyframes(0, 1, 0) still takes same-target fast path on repeat AnimateTo(0).
		completedSettled := 0
		repeatSettled := 0
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Duration(100*time.Millisecond).Ease(Linear), 0, 1, 0).OnSettled(func(*Cx) { completedSettled++ })
		})
		hc.Advance(100 * time.Millisecond)
		if completedSettled != 1 {
			t.Fatalf("initial Keyframes(0,1,0) must settle once at 100ms, got %d", completedSettled)
		}
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 0, Timing{}.Duration(100*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) { repeatSettled++ })
		})
		if a.keysRaw != nil {
			t.Fatalf("completed Keyframes same-target fast path must clear keysRaw, got %v", a.keysRaw)
		}
		cx.now = hc.win.currentNow()
		if a.Animating(cx) {
			t.Fatal("completed Keyframes repeat AnimateTo(0) must stay non-animating on fast path")
		}
		hc.Advance(120 * time.Millisecond)
		if repeatSettled != 0 {
			t.Fatalf("completed Keyframes repeat AnimateTo(0) fast path must not re-fire OnSettled, got %d", repeatSettled)
		}

		// Loop(0, 1) -> positive-duration Keyframes(0, 1): clears loop and settles once.
		hc.win.Run(func(cx *Cx) {
			a.Loop(cx, Timing{}.Duration(100*time.Millisecond).Ease(Linear), 0, 1)
			a.Keyframes(cx, Timing{}.Duration(100*time.Millisecond).Ease(Spring), 0, 1).OnSettled(func(*Cx) { settled++ })
		})
		if a.loop || a.ch.ease != EaseInOut || a.Target() != 1 {
			t.Fatalf("Keyframes after Loop: loop=%v ease=%v target=%v", a.loop, a.ch.ease, a.Target())
		}
		hc.Advance(100 * time.Millisecond)
		if settled != 2 {
			t.Fatalf("Keyframes after Loop must settle once, got %d", settled)
		}

		// AnimateTo(2) -> first Loop(0, 1) updates Target() == 0!
		hc.win.Run(func(cx *Cx) {
			a.AnimateTo(cx, 2, Timing{}.Duration(0))
			a.Loop(cx, Timing{}.Duration(100*time.Millisecond).Ease(Linear), 0, 1)
		})
		if a.Target() != 0 {
			t.Fatalf("AnimateTo(2) -> Loop(0,1): Target()=%v, want 0", a.Target())
		}

		// Keyframes with tiny totalDur=2ns and 5 segments: zero divide-by-zero panic.
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Duration(2*time.Nanosecond).Ease(Linear), 0, 1, 2, 3, 4, 5)
		})
		cx.now = hc.win.currentNow().Add(time.Nanosecond)
		if v := a.Value(cx); !isFinite(v) {
			t.Fatalf("2ns Keyframes produced non-finite value %v", v)
		}
		// Empty values no-op.
		beforeTarget := a.Target()
		hc.win.Run(func(cx *Cx) {
			a.Keyframes(cx, Timing{}.Duration(100*time.Millisecond))
			a.Loop(cx, Timing{}.Duration(100*time.Millisecond))
		})
		if a.Target() != beforeTarget {
			t.Fatal("empty Keyframes/Loop must be no-op")
		}
	})
}

func TestAnimatedColorKeyframesInThemeScopePaintBindings(t *testing.T) {
	t.Parallel()
	dark := *DarkTheme()
	dark.Accent = testRGB(0.1, 0.9, 0.2)
	dark.Danger = testRGB(0.9, 0.1, 0.2)

	var colAnim Animated[Color]
	boxRef := NewRef()
	hc := newAnimManualHeadless(t,
		WithTheme(&dark, Div().Ref(boxRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
			Background: &colAnim,
		})),
		true,
	)
	hc.Settle()
	assertVerifyClean(t, hc)

	hc.win.Run(func(cx *Cx) {
		colAnim.Keyframes(cx, Timing{}.Duration(200*time.Millisecond).Ease(Linear), ColorAccent, ColorDanger)
	})
	hc.Frame()
	hc.Advance(100 * time.Millisecond)
	assertVerifyClean(t, hc)

	box := resolveNodeByRef(hc, boxRef)
	got := box.cold.dynStyle.resolved.bg
	// Midpoint between dark.Accent (0.1,0.9,0.2) and dark.Danger (0.9,0.1,0.2) is (0.5,0.5,0.2), NOT LightTheme Accent/Danger!
	if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.G, 0.5, 0.06) || !approxFloat32(got.B, 0.2, 0.06) {
		t.Fatalf("WithTheme PaintBindings Color Keyframes midpoint = %+v, want ~(0.5, 0.5, 0.2)", got)
	}
}

func TestAnimatedColorAnimateToThemeSwitchDuringDelayAndMotion(t *testing.T) {
	t.Parallel()
	themeA := *LightTheme()
	themeA.Surface = testRGB(0.1, 0.1, 0.9)
	themeA.Accent = testRGB(0.1, 0.9, 0.1)
	themeB := *DarkTheme()
	themeB.Surface = testRGB(0.9, 0.1, 0.1)
	themeB.Accent = testRGB(0.9, 0.9, 0.1)
	themeC := *DarkTheme()
	themeC.Surface = testRGB(0.2, 0.2, 0.2)
	themeC.Accent = testRGB(0.2, 0.8, 0.8)

	for _, ease := range []Easing{Linear, SpringBounce(0.2)} {
		name := "linear"
		if ease.isSpring() {
			name = "spring"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var anim Animated[Color]
			anim.Set(ColorSurface)
			boxRef := NewRef()
			hc := newAnimManualHeadless(t, Div().Ref(boxRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
				Background: &anim,
			}), true)
			hc.app.SetTheme(&themeA)
			hc.Settle()
			assertVerifyClean(t, hc)

			hc.win.Run(func(cx *Cx) {
				anim.AnimateTo(cx, ColorAccent, Timing{}.Duration(200*time.Millisecond).Delay(100*time.Millisecond).Ease(ease))
			})
			hc.Frame()
			assertVerifyClean(t, hc)

			hc.Advance(50 * time.Millisecond)
			hc.app.SetTheme(&themeB)
			hc.Frame()
			assertVerifyClean(t, hc)
			box := resolveNodeByRef(hc, boxRef)
			gotDelay := box.cold.dynStyle.resolved.bg
			wantBStart := ColorSurface.Resolve(&themeB)
			if !approxFloat32(gotDelay.R, wantBStart.R, 0.02) || !approxFloat32(gotDelay.G, wantBStart.G, 0.02) || !approxFloat32(gotDelay.B, wantBStart.B, 0.02) {
				t.Fatalf("delay phase bg = %+v, want themeB.Surface %+v", gotDelay, wantBStart)
			}

			hc.Advance(50 * time.Millisecond)
			assertVerifyClean(t, hc)
			gotEdge := box.cold.dynStyle.resolved.bg
			if !approxFloat32(gotEdge.R, wantBStart.R, 0.02) || !approxFloat32(gotEdge.G, wantBStart.G, 0.02) || !approxFloat32(gotEdge.B, wantBStart.B, 0.02) {
				t.Fatalf("first moving frame past delay jumped to %+v, want themeB.Surface %+v", gotEdge, wantBStart)
			}

			if !ease.isSpring() {
				hc.Advance(100 * time.Millisecond)
				assertVerifyClean(t, hc)
				gotMidB := box.cold.dynStyle.resolved.bg
				if !approxFloat32(gotMidB.R, 0.9, 0.05) || !approxFloat32(gotMidB.G, 0.5, 0.05) || !approxFloat32(gotMidB.B, 0.1, 0.05) {
					t.Fatalf("midpoint bg under themeB = %+v, want ~(0.9, 0.5, 0.1)", gotMidB)
				}

				hc.app.SetTheme(&themeC)
				hc.Frame()
				assertVerifyClean(t, hc)
				gotMidC := box.cold.dynStyle.resolved.bg
				if !approxFloat32(gotMidC.R, 0.2, 0.05) || !approxFloat32(gotMidC.G, 0.5, 0.05) || !approxFloat32(gotMidC.B, 0.5, 0.05) {
					t.Fatalf("midpoint bg after motion-phase switch to themeC = %+v, want ~(0.2, 0.5, 0.5)", gotMidC)
				}
			}
		})
	}
}

func TestAnimatedSameTargetFastPathAcrossMotionEpochSettlesImmediately(t *testing.T) {
	t.Parallel()
	var anim Animated[float32]
	hc := newAnimManualHeadless(t, Div().Style(NewStyle().Width(40).Height(40).Build()), true)
	hc.Settle()

	hc.win.Run(func(cx *Cx) {
		anim.AnimateTo(cx, 100, Timing{}.Duration(200*time.Millisecond).Ease(Linear))
	})
	hc.Frame()
	hc.Advance(40 * time.Millisecond)

	hc.app.setMotionMode(platform.MotionWithoutMovement)
	hc.app.setMotionMode(platform.MotionFull)

	settled := 0
	hc.win.Run(func(cx *Cx) {
		anim.AnimateTo(cx, 100, Timing{}.Duration(200*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) {
			settled++
		})
	})
	hc.Advance(0)
	if settled != 1 {
		t.Fatalf("same-target AnimateTo.OnSettled after epoch bump must fire immediately, got settled=%d", settled)
	}
}

func TestAnimatedExtremeCubicBezierOvershootStaysFinite(t *testing.T) {
	t.Parallel()
	hc := newAnimManualHeadless(t, Div().Style(NewStyle().Width(40).Height(40).Build()), true)
	hc.Settle()

	for _, ease := range []Easing{
		CubicBezier(0.25, 1e38, 0.75, 1e38),
		CubicBezier(0.25, -1e38, 0.75, -1e38),
	} {
		var animTo Animated[float32]
		var animKeys Animated[float32]
		hc.win.Run(func(cx *Cx) {
			animTo.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Ease(ease))
			animKeys.Keyframes(cx, Timing{}.Duration(100*time.Millisecond).Ease(ease), 0, 100)
		})
		now := hc.win.currentNow().Add(50 * time.Millisecond)
		epoch := effectiveMotionEpoch(hc.app)
		valTo, velTo, phaseTo, _ := animTo.evalAt(now, platform.MotionFull, epoch, LightTheme())
		if phaseTo != animMoving || !isFinite(valTo) || !isFinite(velTo[0]) {
			t.Fatalf("AnimateTo extreme CubicBezier produced non-finite output: phase=%v val=%v vel=%v", phaseTo, valTo, velTo[0])
		}
		valKeys, velKeys, phaseKeys, _ := animKeys.evalAt(now, platform.MotionFull, epoch, LightTheme())
		if phaseKeys != animMoving || !isFinite(valKeys) || !isFinite(velKeys[0]) {
			t.Fatalf("Keyframes extreme CubicBezier produced non-finite output: phase=%v val=%v vel=%v", phaseKeys, valKeys, velKeys[0])
		}
	}
}

func TestAnimatedColorMovingValueSubscribesThemeDep(t *testing.T) {
	t.Parallel()
	themeA := *LightTheme()
	themeA.Surface = testRGB(0.1, 0.1, 0.9)
	themeA.Accent = testRGB(0.1, 0.9, 0.1)
	themeB := *DarkTheme()
	themeB.Surface = testRGB(0.9, 0.1, 0.1)
	themeB.Accent = testRGB(0.9, 0.9, 0.1)

	t.Run("app_set_theme_same_timestamp", func(t *testing.T) {
		t.Parallel()
		var colAnim Animated[Color]
		colAnim.Set(ColorSurface)
		boxRef := NewRef()
		runs := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Div(
				Func(func(cx *Cx) Element {
					runs++
					// Deliberately read ONLY colAnim.Value(cx) without calling cx.Theme().
					c := colAnim.Value(cx)
					return Div().Ref(boxRef).Style(
						NewStyle().Width(50).Height(30).Background(c).Build(),
					)
				}),
			),
		})
		defer hc.Close()
		hc.app.SetTheme(&themeA)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			colAnim.AnimateTo(cx, ColorAccent, Timing{}.Duration(200*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		rsBefore, _ := box.effectiveResolvedStyle()
		if rsBefore == nil || !approxFloat32(rsBefore.bg.R, 0.1, 0.06) {
			t.Fatalf("expected themeA mid-flight bg.R ~ 0.1, got %+v", rsBefore)
		}
		runsBefore := runs

		// Switch App theme at the exact same timestamp (t0+100ms) while anim is animMoving.
		hc.app.SetTheme(&themeB)
		hc.Frame()
		assertVerifyClean(t, hc)
		if runs <= runsBefore {
			t.Fatalf("Func reading Animated[Color].Value(cx) mid-motion did not re-run on SetTheme: runs %d -> %d", runsBefore, runs)
		}
		rsAfter, _ := box.effectiveResolvedStyle()
		if rsAfter == nil || !approxFloat32(rsAfter.bg.R, 0.9, 0.06) {
			t.Fatalf("expected themeB mid-flight bg.R ~ 0.9 at same timestamp, got %+v", rsAfter)
		}
	})

	t.Run("ancestor_with_theme_same_timestamp", func(t *testing.T) {
		t.Parallel()
		var colAnim Animated[Color]
		colAnim.Set(ColorSurface)
		useB := NewState(false)
		boxRef := NewRef()
		runs := 0

		child := Func(func(cx *Cx) Element {
			runs++
			// Deliberately read ONLY colAnim.Value(cx) without calling cx.Theme().
			c := colAnim.Value(cx)
			return Div().Ref(boxRef).Style(
				NewStyle().Width(50).Height(30).Background(c).Build(),
			)
		})
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			th := &themeA
			if useB.Get(cx) {
				th = &themeB
			}
			return WithTheme(th, child)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			colAnim.AnimateTo(cx, ColorAccent, Timing{}.Duration(200*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		rsBefore, _ := box.effectiveResolvedStyle()
		if rsBefore == nil || !approxFloat32(rsBefore.bg.R, 0.1, 0.06) {
			t.Fatalf("expected themeA mid-flight bg.R ~ 0.1, got %+v", rsBefore)
		}
		runsBefore := runs

		// Switch ancestor WithTheme at the exact same timestamp (t0+100ms).
		useB.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		if runs <= runsBefore {
			t.Fatalf("Func reading Animated[Color].Value(cx) mid-motion did not re-run on ancestor WithTheme: runs %d -> %d", runsBefore, runs)
		}
		rsAfter, _ := box.effectiveResolvedStyle()
		if rsAfter == nil || !approxFloat32(rsAfter.bg.R, 0.9, 0.06) {
			t.Fatalf("expected themeB mid-flight bg.R ~ 0.9 after WithTheme switch, got %+v", rsAfter)
		}
	})
}

func TestDeclarativeBuildNotifyDoesNotDeferOtherWindowTree(t *testing.T) {
	t.Parallel()
	for _, rootSub := range []bool{false, true} {
		name := "component_subscriber"
		if rootSub {
			name = "root_subscriber"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			defer app.closeApp()

			var sharedAnim Animated[float32]
			sharedAnim.Set(20)
			trigger := NewState(false)
			w2BoxRef := NewRef()
			var w2Val float32

			hc1 := newHeadlessCore(corebridge.HeadlessConfig{
				App:                  app,
				Width:                160,
				Height:               100,
				ManualClock:          true,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
				Root: Func(func(cx *Cx) Element {
					if trigger.Get(cx) {
						sharedAnim.AnimateTo(cx, 100, Timing{}.Duration(0))
					}
					return Div().Style(NewStyle().Width(40).Height(40).Build())
				}),
			})
			defer hc1.Close()

			w2Body := Func(func(cx *Cx) Element {
				w2Val = sharedAnim.Value(cx)
				return Div().Ref(w2BoxRef).Style(NewStyle().Width(w2Val).Height(20).Build())
			})
			var w2Root Element = Div(w2Body)
			if rootSub {
				w2Root = w2Body
			}
			hc2 := newHeadlessCore(corebridge.HeadlessConfig{
				App:                  app,
				Width:                160,
				Height:               100,
				ManualClock:          true,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
				Root:                 w2Root,
			})
			defer hc2.Close()

			hc1.Settle()
			hc2.Settle()
			assertVerifyClean(t, hc1)
			assertVerifyClean(t, hc2)
			if !approxFloat32(w2Val, 20, 0.5) {
				t.Fatalf("precondition failed: w2Val=%v want 20", w2Val)
			}

			w2Wakes := 0
			hc2.win.setOnNeedsFrame(func() { w2Wakes++ })
			w2Tree := hc2.liveTree()
			prevFullDirtySeq := w2Tree.fullDirtySeq

			// W1 declaratively animates sharedAnim to 100 during W1's phaseBuild.
			trigger.Set(true)
			hc1.Frame()
			assertVerifyClean(t, hc1)

			// W2 MUST be marked dirty immediately (NOT deferred to postFrame*), and woken up!
			if w2Tree.postFrameRootDirty || len(w2Tree.postFrameReconcileDirty) != 0 {
				t.Fatalf("W1 build improperly deferred W2 invalidation to postFrame*: rootDirty=%v reconcileLen=%d",
					w2Tree.postFrameRootDirty, len(w2Tree.postFrameReconcileDirty))
			}
			if rootSub {
				if w2Tree.fullDirtySeq <= prevFullDirtySeq {
					t.Fatalf("expected W2 root fullDirtySeq bumped immediately: %d -> %d", prevFullDirtySeq, w2Tree.fullDirtySeq)
				}
			} else if !hc2.pipeline().hasFrameWork() {
				t.Fatal("expected W2 component subscriber marked dirty immediately")
			}
			if w2Wakes == 0 {
				t.Fatal("expected W2 woken via onNeedsFrame after W1 build wrote sharedAnim")
			}

			hc2.Frame()
			assertVerifyClean(t, hc2)
			w2Box := resolveNodeByRef(hc2, w2BoxRef)
			if !approxFloat32(w2Val, 100, 0.5) || !approxFloat32(w2Box.bounds.Width, 100, 0.5) {
				t.Fatalf("expected W2 to render updated value 100, got val=%v width=%v", w2Val, w2Box.bounds.Width)
			}
		})
	}
}
