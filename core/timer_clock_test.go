package core

import (
	"errors"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newClockTestHeadless(t *testing.T, cfg corebridge.HeadlessConfig) *headlessCore {
	t.Helper()
	if !cfg.VerifyIncrementalSet {
		cfg.VerifyIncremental = true
		cfg.VerifyIncrementalSet = true
	}
	if cfg.Width == 0 {
		cfg.Width = 200
	}
	if cfg.Height == 0 {
		cfg.Height = 120
	}
	if cfg.Scale == 0 {
		cfg.Scale = 1
	}
	hc := newHeadlessCore(cfg)
	t.Cleanup(hc.Close)
	return hc
}

func assertClockOracleClean(t *testing.T, hc *headlessCore) {
	t.Helper()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func mustPanicLifecyclePhase(t *testing.T, label string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("%s: expected lifecyclePhaseError panic, got none", label)
		}
		if _, ok := r.(lifecyclePhaseError); !ok {
			t.Fatalf("%s: expected lifecyclePhaseError, got %T (%v)", label, r, r)
		}
	}()
	fn()
}

type testClockColorSource struct {
	moving *atomic.Bool
	base   Color
	alt    Color
	stepMs int64
}

func (s *testClockColorSource) isNilSource() bool { return s == nil }

func (s *testClockColorSource) readSource(fc FrameClock) Color {
	if s.moving != nil && s.moving.Load() {
		fc.stillMoving()
	}
	step := s.stepMs
	if step <= 0 {
		step = 16
	}
	if (fc.frameTime().UnixMilli()/step)%2 == 0 {
		return s.base
	}
	return s.alt
}

type hookTimerComp struct {
	build   func(cx *Cx) Element
	onMount func(cx *Cx)
}

func (c *hookTimerComp) Build(cx *Cx) Element {
	if c.build != nil {
		return c.build(cx)
	}
	return Div().Style(NewStyle().Width(20).Height(20).Build())
}

func (c *hookTimerComp) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}

type dummyNonSlotScope struct{}

func (dummyNonSlotScope) registerScopeResource(scopedLifecycle) {}

func TestThemeZeroDurationAndTimingSemantics(t *testing.T) {
	t.Parallel()

	// 1. ADR-035 §7: <= 0 theme durations normalize to 0; nil falls back to LightTheme defaults.
	app := NewApp()
	if th := app.Theme(); th.DurationFast != 120*time.Millisecond || th.DurationMedium != 200*time.Millisecond || th.DurationSlow != 300*time.Millisecond {
		t.Fatalf("default LightTheme durations = %v/%v/%v", th.DurationFast, th.DurationMedium, th.DurationSlow)
	}
	zeroTh := *LightTheme()
	zeroTh.DurationFast = 0
	zeroTh.DurationMedium = -50 * time.Millisecond
	zeroTh.DurationSlow = -time.Second
	app.SetTheme(&zeroTh)
	got := app.Theme()
	if got.DurationFast != 0 || got.DurationMedium != 0 || got.DurationSlow != 0 {
		t.Fatalf("zero/negative theme durations = %v/%v/%v, want 0/0/0", got.DurationFast, got.DurationMedium, got.DurationSlow)
	}

	customTh := *DarkTheme()
	customTh.DurationFast = 40 * time.Millisecond
	customTh.DurationMedium = 0
	customTh.DurationSlow = 500 * time.Millisecond
	app.SetTheme(&customTh)
	got = app.Theme()
	if got.DurationFast != 40*time.Millisecond || got.DurationMedium != 0 || got.DurationSlow != 500*time.Millisecond {
		t.Fatalf("mixed theme durations = %v/%v/%v", got.DurationFast, got.DurationMedium, got.DurationSlow)
	}

	app.SetTheme(nil)
	got = app.Theme()
	if got.DurationFast != 120*time.Millisecond || got.DurationMedium != 200*time.Millisecond || got.DurationSlow != 300*time.Millisecond {
		t.Fatalf("nil SetTheme fallback durations = %v/%v/%v", got.DurationFast, got.DurationMedium, got.DurationSlow)
	}

	// 2. Opaque 24 B Timing chaining preserves explicit 0 ms sentinel in EnterTiming/ExitTiming.
	zeroT := Timing{}
	instantT := Timing{}.Duration(0)
	negT := Timing{}.Duration(-10 * time.Millisecond)
	if instantT != negT || instantT == zeroT {
		t.Fatalf("Timing instant sentinel mismatch: zero=%+v instant=%+v neg=%+v", zeroT, instantT, negT)
	}
	if instantT.duration != timingInstant {
		t.Fatalf("instantT.duration = %v, want %v", instantT.duration, timingInstant)
	}
	if d := (Timing{}).Delay(-time.Second); d.delay != 0 || d != zeroT {
		t.Fatalf("negative delay not clamped to 0: %+v", d)
	}
	posT := Timing{}.Duration(180 * time.Millisecond).Delay(25 * time.Millisecond).Ease(Spring)
	if posT.duration != 180*time.Millisecond || posT.delay != 25*time.Millisecond || posT.easing != Spring {
		t.Fatalf("chained Timing mismatch: %+v", posT)
	}

	s1 := NewStyle().EnterTiming(instantT).ExitTiming(posT).Build()
	s2 := NewStyle().EnterTiming(negT).ExitTiming(Timing{}.Duration(180 * time.Millisecond).Delay(25 * time.Millisecond).Ease(Spring)).Build()
	if s1.spec.core.motion != s2.spec.core.motion {
		t.Fatal("equivalent Timing motion styles must deduplicate via unique.Handle")
	}
	mv := s1.spec.core.motion.Value()
	if mv.enter.duration != timingInstant || mv.exit != posT {
		t.Fatalf("motionStyle enter/exit = %+v / %+v", mv.enter, mv.exit)
	}
}

func TestCxAfterAndTimerHandleGuards(t *testing.T) {
	// 1. Nil Cx and zero TimerHandle.
	var nilCx *Cx
	if h := nilCx.After(10*time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("nil Cx.After = %+v, want zero", h)
	}
	var zeroH TimerHandle
	zeroH.Stop()

	// 2. cx.win == nil records errNoWindowForTimer on app and returns zero handle.
	bareApp := NewApp()
	bareCx := newCx(bareApp)
	if h := bareCx.After(10*time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("windowless Cx.After = %+v, want zero", h)
	}
	if len(bareApp.errLedger.entries) != 1 || !errors.Is(bareApp.errLedger.entries[0], errNoWindowForTimer) {
		t.Fatalf("bareApp errors = %v, want errNoWindowForTimer", bareApp.errLedger.entries)
	}

	// 3. Forbidden phases and producingFrame panic for both Cx.After and TimerHandle.Stop.
	hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root:        Div().Style(NewStyle().Width(80).Height(40).Build()),
	})
	baseCx := hc.win.pipeline.tree.baseCx()
	liveHandle := baseCx.After(time.Second, func(*Cx) {})
	if liveHandle == (TimerHandle{}) {
		t.Fatal("expected non-zero TimerHandle")
	}

	forbiddenPhases := []framePhase{
		phaseBuild,
		phaseComputed,
		phaseStyle,
		phasePaint,
		phaseMeasure,
		phaseVerifyReadOnly,
	}
	for _, ph := range forbiddenPhases {
		hc.app.withPhase(ph, func() {
			mustPanicLifecyclePhase(t, "Cx.After/"+ph.String(), func() {
				baseCx.After(time.Millisecond, func(*Cx) {})
			})
			mustPanicLifecyclePhase(t, "TimerHandle.Stop/"+ph.String(), func() {
				liveHandle.Stop()
			})
		})
	}
	hc.win.pipeline.producingFrame = true
	mustPanicLifecyclePhase(t, "Cx.After/producingFrame", func() {
		baseCx.After(time.Millisecond, func(*Cx) {})
	})
	mustPanicLifecyclePhase(t, "TimerHandle.Stop/producingFrame", func() {
		liveHandle.Stop()
	})
	hc.win.pipeline.producingFrame = false

	// 4. Stop idempotency and heap removal (non-head siftDown/siftUp + head removal).
	var fired []string
	h1 := baseCx.After(100*time.Millisecond, func(*Cx) { fired = append(fired, "100") })
	h2 := baseCx.After(50*time.Millisecond, func(*Cx) { fired = append(fired, "50") })
	h3 := baseCx.After(200*time.Millisecond, func(*Cx) { fired = append(fired, "200") })
	h4 := baseCx.After(150*time.Millisecond, func(*Cx) { fired = append(fired, "150") })
	h5 := baseCx.After(75*time.Millisecond, func(*Cx) { fired = append(fired, "75") })
	h6 := baseCx.After(25*time.Millisecond, func(*Cx) { fired = append(fired, "25") })
	h7 := baseCx.After(125*time.Millisecond, func(*Cx) { fired = append(fired, "125") })
	liveHandle.Stop()
	liveHandle.Stop() // idempotent
	h2.Stop()         // non-head removal triggering sift
	h4.Stop()         // another non-head removal
	h6.Stop()         // head removal
	hc.Advance(250 * time.Millisecond)
	if !slices.Equal(fired, []string{"75", "100", "125", "200"}) {
		t.Fatalf("heap Stop fired = %v, want [75 100 125 200]", fired)
	}
	_ = h1
	_ = h3
	_ = h5
	_ = h7

	// 5. fn == nil and negative duration clamping.
	if h := baseCx.After(10*time.Millisecond, nil); h != (TimerHandle{}) {
		t.Fatalf("nil fn Cx.After = %+v, want zero", h)
	}
	negFired := false
	baseCx.After(-50*time.Millisecond, func(*Cx) { negFired = true })
	hc.Advance(0)
	if !negFired {
		t.Fatal("negative duration timer must clamp to 0 and fire on Advance(0)")
	}

	// 6. Offline Cx (both direct and real PointerCancel), dead/foreign componentSlot, non-slot Scope never downgrade to window-scoped.
	offlineFired := false
	offlineCx := *baseCx
	offlineCx.offline = &offlineNodeCtx{targetID: 1}
	if h := offlineCx.After(time.Millisecond, func(*Cx) { offlineFired = true }); h != (TimerHandle{}) {
		t.Fatalf("offline Cx.After = %+v, want zero", h)
	}

	// Real offline PointerCancel path during node unmount.
	showTarget := NewState(true)
	cancelAfterHandle := TimerHandle{id: 999}
	hcOff := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			if !showTarget.Get(cx) {
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}
			return Div().Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(pcx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					cancelAfterHandle = pcx.After(time.Millisecond, func(*Cx) { offlineFired = true })
				}
				return true
			})
		}),
	})
	hcOff.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	showTarget.Set(false)
	hcOff.Frame()
	if cancelAfterHandle != (TimerHandle{}) {
		t.Fatalf("PointerCancel offline Cx.After = %+v, want zero", cancelAfterHandle)
	}
	hcOff.Advance(10 * time.Millisecond)
	if offlineFired {
		t.Fatal("offline Cx.After must never downgrade to window timer")
	}

	// Dead componentSlot, foreign-tree slot, and non-slot Scope.
	var capturedSlot Scope
	showComp := NewState(true)
	hcSlot := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			if !showComp.Get(cx) {
				return Div()
			}
			return Mount(func(*InitContext) *hookTimerComp {
				return &hookTimerComp{
					onMount: func(mcx *Cx) { capturedSlot = mcx.scope },
				}
			})
		}),
	})
	// Foreign slot used on hc (different treeStore).
	foreignCx := baseCx.withScope(capturedSlot)
	if h := foreignCx.After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("foreign-tree slot Cx.After = %+v, want zero", h)
	}
	// Non-*componentSlot Scope.
	nonSlotCx := baseCx.withScope(dummyNonSlotScope{})
	if h := nonSlotCx.After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("non-componentSlot Scope Cx.After = %+v, want zero", h)
	}
	// Unmounted componentSlot on its own window.
	showComp.Set(false)
	hcSlot.Frame()
	deadSlotCx := hcSlot.win.pipeline.tree.baseCx().withScope(capturedSlot)
	if h := deadSlotCx.After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("unmounted slot Cx.After = %+v, want zero", h)
	}

	// Closed window & closed app guards.
	hBeforeClose := hcSlot.win.pipeline.tree.baseCx().After(time.Second, func(*Cx) {})
	hcSlot.Close()
	if h := hcSlot.win.pipeline.tree.baseCx().After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("closed window Cx.After = %+v, want zero", h)
	}
	hBeforeClose.Stop() // safe no-op after close

	sharedApp := NewApp()
	hcShared := newHeadlessCore(corebridge.HeadlessConfig{App: sharedApp, ManualClock: true, Root: Div()})
	defer hcShared.Close()
	sharedApp.closeApp()
	if h := hcShared.win.pipeline.tree.baseCx().After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
		t.Fatalf("closed app Cx.After = %+v, want zero", h)
	}
}

func TestDrainDueTimersReentryAndCloseSafety(t *testing.T) {
	// 1. Reentry from timer callback AND from OnError dispatched while drainDueTimers exits withPhase.
	t.Run("reentry_in_callback_and_onError", func(t *testing.T) {
		app := NewApp()
		var hc *headlessCore
		onErrorChecked := false
		app.OnError(func(err error) {
			onErrorChecked = true
			if !hc.win.timers.draining {
				t.Error("expected timers.draining == true during OnError dispatched from drainDueTimers")
			}
			mustPanicLifecyclePhase(t, "OnError/Frame", func() { hc.Frame() })
			mustPanicLifecyclePhase(t, "OnError/Run", func() { hc.Run(nil) })
			mustPanicLifecyclePhase(t, "OnError/Resize", func() { hc.Resize(300, 200, 1) })
			mustPanicLifecyclePhase(t, "OnError/Settle", func() { hc.Settle() })
			mustPanicLifecyclePhase(t, "OnError/Advance", func() { hc.Advance(time.Millisecond) })
		})
		hc = newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(80).Height(40).Build()),
		})
		callbackChecked := false
		hc.win.pipeline.tree.baseCx().After(10*time.Millisecond, func(*Cx) {
			callbackChecked = true
			if hc.win.input.isEngineIdleForInput() {
				t.Error("isEngineIdleForInput must be false during drainDueTimers")
			}
			// Sync input during timer callback queues rather than executing synchronously.
			hc.win.sendKey(KeyEvent{Key: "a"})
			if !hc.win.input.hasPendingInputs() {
				t.Error("expected key sent during drainDueTimers to queue")
			}
			mustPanicLifecyclePhase(t, "cb/Frame", func() { hc.Frame() })
			mustPanicLifecyclePhase(t, "cb/Run", func() { hc.Run(nil) })
			mustPanicLifecyclePhase(t, "cb/Resize", func() { hc.Resize(300, 200, 1) })
			mustPanicLifecyclePhase(t, "cb/Settle", func() { hc.Settle() })
			mustPanicLifecyclePhase(t, "cb/Advance", func() { hc.Advance(time.Millisecond) })
			// Report a window error so withPhase exit dispatches OnError while timers.draining is still true.
			hc.win.reportWindowError(errors.New("timer-triggered-diag"))
		})
		hc.Advance(10 * time.Millisecond)
		if !callbackChecked || !onErrorChecked {
			t.Fatalf("callbackChecked=%v onErrorChecked=%v, want true/true", callbackChecked, onErrorChecked)
		}
		if hc.win.timers.draining {
			t.Fatal("timers.draining leaked after Advance")
		}
		assertClockOracleClean(t, hc)
	})

	// 2. Callback closing window or app exits drainDueTimers safely without running subsequent due timers.
	t.Run("close_window_and_close_app_inside_callback", func(t *testing.T) {
		hcWin := newHeadlessCore(corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div(),
		})
		secondRan := false
		baseCx := hcWin.win.pipeline.tree.baseCx()
		baseCx.After(10*time.Millisecond, func(*Cx) { hcWin.Close() })
		baseCx.After(10*time.Millisecond, func(*Cx) { secondRan = true })
		hcWin.Advance(10 * time.Millisecond)
		if secondRan {
			t.Fatal("second timer ran after first timer closed window")
		}

		sharedApp := NewApp()
		hcApp := newHeadlessCore(corebridge.HeadlessConfig{
			App:         sharedApp,
			ManualClock: true,
			Root:        Div(),
		})
		defer hcApp.Close()
		secondAppRan := false
		appCx := hcApp.win.pipeline.tree.baseCx()
		appCx.After(10*time.Millisecond, func(*Cx) { sharedApp.closeApp() })
		appCx.After(10*time.Millisecond, func(*Cx) { secondAppRan = true })
		hcApp.Advance(10 * time.Millisecond)
		if secondAppRan {
			t.Fatal("second timer ran after first timer closed app")
		}
	})

	// 3. Component-scoped and window-scoped cbCx context (Theme, Environment, LayoutDirection, scope, readTarget, now).
	t.Run("callback_cx_inherits_theme_env_dir_scope_and_now", func(t *testing.T) {
		envKey := NewEnvironmentKey("default")
		customTh := DarkTheme()
		customTh.DurationFast = 77 * time.Millisecond
		var compGotTheme *Theme
		var compGotEnv string
		var compGotDir LayoutDirection
		var compGotNow time.Time
		var compReadTargetNil bool
		var compScopeOK bool
		var chainedFired bool

		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: WithTheme(customTh, WithEnvironment(envKey, "scoped-val",
				Div(Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							mcx.After(15*time.Millisecond, func(cbCx *Cx) {
								compGotTheme = cbCx.Theme()
								compGotEnv = ReadEnvironment(cbCx, envKey)
								compGotDir = cbCx.LayoutDirection()
								compGotNow = cbCx.frameTime()
								compReadTargetNil = cbCx.readTarget == nil
								_, compScopeOK = cbCx.scope.(*componentSlot)
								cbCx.After(5*time.Millisecond, func(*Cx) { chainedFired = true })
							})
						},
					}
				})).Style(NewStyle().LayoutDirection(LayoutDirectionRightToLeft).Build()),
			)),
		})
		var winGotScope Scope = dummyNonSlotScope{}
		var winGotNow time.Time
		hc.win.pipeline.tree.baseCx().After(12*time.Millisecond, func(cbCx *Cx) {
			winGotScope = cbCx.scope
			winGotNow = cbCx.frameTime()
		})

		hc.Advance(25 * time.Millisecond)
		epoch := time.Unix(0, 0).UTC()
		if compGotTheme == nil || compGotTheme.DurationFast != 77*time.Millisecond {
			t.Fatalf("compGotTheme = %+v, want DurationFast 77ms", compGotTheme)
		}
		if compGotEnv != "scoped-val" {
			t.Fatalf("compGotEnv = %q, want scoped-val", compGotEnv)
		}
		if compGotDir != LayoutDirectionRightToLeft {
			t.Fatalf("compGotDir = %v, want RTL", compGotDir)
		}
		if !compGotNow.Equal(epoch.Add(15 * time.Millisecond)) {
			t.Fatalf("compGotNow = %v, want +15ms", compGotNow)
		}
		if !compReadTargetNil || !compScopeOK || !chainedFired {
			t.Fatalf("comp cbCx flags: readTargetNil=%v scopeOK=%v chained=%v", compReadTargetNil, compScopeOK, chainedFired)
		}
		if winGotScope != nil || !winGotNow.Equal(epoch.Add(12*time.Millisecond)) {
			t.Fatalf("window cbCx: scope=%v now=%v", winGotScope, winGotNow)
		}
		assertClockOracleClean(t, hc)
	})
}

func TestAdvanceCausalityLifecycleGlobalKeyAndGC(t *testing.T) {
	// 1. Causal chain + cross-timestamp mount/unmount + GlobalKey migration + Settle d==0 + Effect buildEffectCx.now.
	t.Run("causality_mount_unmount_globalKey_settle_effect", func(t *testing.T) {
		var log []string
		showB := NewState(false)
		migrateC := NewState(false)
		effTrigger := NewState(0)
		gkC := NewGlobalKey()
		envKey := NewEnvironmentKey("none")
		var effNow time.Time
		var mountZeroFired bool

		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				var kids []Element
				kids = append(kids, Mount(func(ic *InitContext) *hookTimerComp {
					Effect(ic, func(ecx *Cx) func() {
						v := effTrigger.Get(ecx)
						if v == 1 {
							effNow = ecx.frameTime()
							ecx.After(5*time.Millisecond, func(*Cx) { log = append(log, "effect-timer") })
						}
						return nil
					})
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							// d==0 timer scheduled in OnMount should be drained by Settle().
							mcx.After(0, func(*Cx) { mountZeroFired = true })
							// t=10ms mounts B; t=20ms unmounts B and migrates C.
							mcx.After(10*time.Millisecond, func(cbCx *Cx) {
								log = append(log, "t10-mountB")
								showB.Set(true)
								cbCx.After(10*time.Millisecond, func(*Cx) {
									log = append(log, "t20-unmountB-migrateC")
									showB.Set(false)
									migrateC.Set(true)
									effTrigger.Set(1)
								})
							})
						},
					}
				}))
				if showB.Get(cx) {
					kids = append(kids, Mount(func(*InitContext) *hookTimerComp {
						return &hookTimerComp{
							onMount: func(mcx *Cx) {
								mcx.After(0, func(*Cx) { log = append(log, "B-mount-d0") })
								mcx.After(15*time.Millisecond, func(*Cx) { log = append(log, "B-should-cancel") })
							},
						}
					}).Key("B"))
				}
				compC := Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							mcx.After(30*time.Millisecond, func(cbCx *Cx) {
								log = append(log, "C-t30:"+ReadEnvironment(cbCx, envKey))
							})
						},
					}
				}).GlobalKey(gkC)
				if migrateC.Get(cx) {
					kids = append(kids, WithEnvironment(envKey, "dst", Div(compC).Key("dst")))
				} else {
					kids = append(kids, WithEnvironment(envKey, "src", Div(compC).Key("src")))
				}
				return Column(kids...)
			}),
		})

		// Settle must drain the d==0 timer registered in initial OnMount.
		hc.Settle()
		if !mountZeroFired {
			t.Fatal("Settle() did not drain OnMount d==0 timer")
		}

		hc.Advance(40 * time.Millisecond)
		want := []string{
			"t10-mountB",
			"B-mount-d0",
			"t20-unmountB-migrateC",
			"effect-timer",
			"C-t30:dst",
		}
		if !slices.Equal(log, want) {
			t.Fatalf("causal log = %v, want %v", log, want)
		}
		wantEffNow := time.Unix(0, 0).UTC().Add(20 * time.Millisecond)
		if !effNow.Equal(wantEffNow) {
			t.Fatalf("Effect buildEffectCx.now = %v, want %v", effNow, wantEffNow)
		}
		assertClockOracleClean(t, hc)
	})

	// 2. runtime.AddCleanup proves closure payloads are released after fire, Stop, and component unmount.
	t.Run("closures_reclaimed_by_gc", func(t *testing.T) {
		showComp := NewState(true)
		var cleanedFired, cleanedStopped, cleanedUnmounted atomic.Bool
		var stopH TimerHandle

		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				if !showComp.Get(cx) {
					return Div()
				}
				return Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							payload := new([4096]byte)
							runtime.AddCleanup(payload, func(flag *atomic.Bool) { flag.Store(true) }, &cleanedUnmounted)
							mcx.After(time.Hour, func(*Cx) { _ = payload[0] })
						},
					}
				}).Key("owned")
			}),
		})

		func() {
			baseCx := hc.win.pipeline.tree.baseCx()
			pFired := new([4096]byte)
			runtime.AddCleanup(pFired, func(flag *atomic.Bool) { flag.Store(true) }, &cleanedFired)
			baseCx.After(5*time.Millisecond, func(*Cx) { _ = pFired[0] })

			pStopped := new([4096]byte)
			runtime.AddCleanup(pStopped, func(flag *atomic.Bool) { flag.Store(true) }, &cleanedStopped)
			stopH = baseCx.After(time.Hour, func(*Cx) { _ = pStopped[0] })
		}()

		hc.Advance(5 * time.Millisecond)
		stopH.Stop()
		showComp.Set(false)
		hc.Frame()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cleanedFired.Load() && cleanedStopped.Load() && cleanedUnmounted.Load() {
				break
			}
			runtime.GC()
			runtime.Gosched()
		}
		if !cleanedFired.Load() || !cleanedStopped.Load() || !cleanedUnmounted.Load() {
			t.Fatalf("GC cleanup incomplete: fired=%v stopped=%v unmounted=%v",
				cleanedFired.Load(), cleanedStopped.Load(), cleanedUnmounted.Load())
		}
	})
}

func TestTimerHitLimitThreeEntriesAndSettleAbort(t *testing.T) {
	// 1. Entry 1: Frame / Settle hits maxTimersPerTurn (256), discards <= limitNow (including OnMount d==0), preserves future.
	t.Run("frame_settle_hit_limit_256", func(t *testing.T) {
		mountChild := NewState(false)
		futureFired := false
		onMountZeroFired := false
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				if !mountChild.Get(cx) {
					return Div()
				}
				return Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							mcx.After(0, func(*Cx) { onMountZeroFired = true })
						},
					}
				})
			}),
		})
		baseCx := hc.win.pipeline.tree.baseCx()
		baseCx.After(500*time.Millisecond, func(*Cx) { futureFired = true })
		count := 0
		var storm func(*Cx)
		storm = func(cx *Cx) {
			count++
			if count == 1 {
				mountChild.Set(true)
			}
			cx.After(0, storm)
		}
		baseCx.After(0, storm)

		hc.Settle()
		if count != maxTimersPerTurn {
			t.Fatalf("Frame/Settle timer count = %d, want %d", count, maxTimersPerTurn)
		}
		if onMountZeroFired {
			t.Fatal("OnMount d==0 timer spawned during hitLimit frame must be discarded")
		}
		if !slices.ContainsFunc(hc.Errors(), func(err error) bool { return errors.Is(err, errTimerLimitExceeded) }) {
			t.Fatalf("expected errTimerLimitExceeded, got %v", hc.Errors())
		}
		assertClockOracleClean(t, hc)

		// Future 500ms timer must survive hitLimit.
		hc.Advance(500 * time.Millisecond)
		if !futureFired {
			t.Fatal("future timer was erroneously discarded by hitLimit")
		}
		assertClockOracleClean(t, hc)
	})

	// 2. Entry 2a: Advance hits maxTimersPerAdvance (1024), stops clock at stepAt, settles dirty UI, preserves future.
	t.Run("advance_hit_limit_1024_and_settle_after_limit", func(t *testing.T) {
		label := NewState("init")
		futureFired := false
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				return Text(label.Get(cx)).Style(NewStyle().Width(80).Height(20).Build())
			}),
		})
		baseCx := hc.win.pipeline.tree.baseCx()
		baseCx.After(50*time.Millisecond, func(*Cx) { futureFired = true })
		count := 0
		var storm func(*Cx)
		storm = func(cx *Cx) {
			count++
			if count == 1 {
				label.Set("dirty-at-20")
			}
			cx.After(0, storm)
		}
		baseCx.After(20*time.Millisecond, storm)

		hc.Advance(100 * time.Millisecond)
		if count != maxTimersPerAdvance {
			t.Fatalf("Advance timer count = %d, want %d", count, maxTimersPerAdvance)
		}
		wantStop := time.Unix(0, 0).UTC().Add(20 * time.Millisecond)
		if !hc.win.pipeline.now.Equal(wantStop) {
			t.Fatalf("clock advanced past hitLimit: got=%v want=%v", hc.win.pipeline.now, wantStop)
		}
		if futureFired {
			t.Fatal("future timer fired despite clock stop at 20ms")
		}
		if !slices.ContainsFunc(hc.Errors(), func(err error) bool { return errors.Is(err, errTimerLimitExceeded) }) {
			t.Fatalf("expected errTimerLimitExceeded, got %v", hc.Errors())
		}
		assertClockOracleClean(t, hc)

		// Advancing 30ms more reaches 50ms and runs the preserved future timer.
		hc.Advance(30 * time.Millisecond)
		if !futureFired {
			t.Fatal("preserved 50ms timer did not fire after follow-up Advance")
		}
		assertClockOracleClean(t, hc)
	})

	// 3. Entry 2b: Remaining budget exhausted inside settleAtCurrentNow (OnMount cascading d==0 timers).
	t.Run("advance_hit_limit_inside_settleAtCurrentNow", func(t *testing.T) {
		gen := NewState(0)
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				g := gen.Get(cx)
				if g == 0 {
					return Div()
				}
				return Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(mcx *Cx) {
							// Spawn many d==0 timers on mount to exhaust remaining inside settleAtCurrentNow.
							for range 400 {
								mcx.After(0, func(*Cx) {})
							}
							mcx.After(0, func(*Cx) { gen.Set(g + 1) })
						},
					}
				}).Key(strconv.Itoa(g))
			}),
		})
		hc.win.pipeline.tree.baseCx().After(15*time.Millisecond, func(*Cx) {
			gen.Set(1)
		})
		hc.Advance(100 * time.Millisecond)
		wantStop := time.Unix(0, 0).UTC().Add(15 * time.Millisecond)
		if !hc.win.pipeline.now.Equal(wantStop) {
			t.Fatalf("clock advanced past settle hitLimit: got=%v want=%v", hc.win.pipeline.now, wantStop)
		}
		if !slices.ContainsFunc(hc.Errors(), func(err error) bool { return errors.Is(err, errTimerLimitExceeded) }) {
			t.Fatalf("expected errTimerLimitExceeded, got %v", hc.Errors())
		}
		assertClockOracleClean(t, hc)
	})

	// 4. Entry 2c: Advance stops advancing clock when settleAtCurrentNow aborts at 64 frames.
	t.Run("advance_aborts_on_64_frame_settle_loop", func(t *testing.T) {
		tick := NewState(0)
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				v := tick.Get(cx)
				if v == 0 {
					return Div()
				}
				return Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(*Cx) { tick.Set(v + 1) },
					}
				}).Key(strconv.Itoa(v))
			}),
		})
		futureFired := false
		hc.win.pipeline.tree.baseCx().After(20*time.Millisecond, func(*Cx) { tick.Set(1) })
		hc.win.pipeline.tree.baseCx().After(50*time.Millisecond, func(*Cx) { futureFired = true })
		hc.Advance(100 * time.Millisecond)
		wantStop := time.Unix(0, 0).UTC().Add(20 * time.Millisecond)
		if !hc.win.pipeline.now.Equal(wantStop) {
			t.Fatalf("clock advanced past 64-frame abort: got=%v want=%v", hc.win.pipeline.now, wantStop)
		}
		if futureFired {
			t.Fatal("future timer ran after 64-frame abort")
		}
		if len(hc.Errors()) == 0 {
			t.Fatal("expected Settle exceeded maximum error")
		}
	})

	// 5. Entry 2d: settleAfterTimerLimit itself bounds runaway 64-frame UI loop.
	t.Run("settleAfterTimerLimit_bounds_64_frame_loop", func(t *testing.T) {
		tick := NewState(0)
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				v := tick.Get(cx)
				if v == 0 {
					return Div()
				}
				return Mount(func(*InitContext) *hookTimerComp {
					return &hookTimerComp{
						onMount: func(*Cx) { tick.Set(v + 1) },
					}
				}).Key(strconv.Itoa(v))
			}),
		})
		var storm func(*Cx)
		storm = func(cx *Cx) {
			if tick.Peek() == 0 {
				tick.Set(1)
			}
			cx.After(0, storm)
		}
		hc.win.pipeline.tree.baseCx().After(10*time.Millisecond, storm)
		hc.Advance(50 * time.Millisecond)
		if len(hc.Errors()) < 2 {
			t.Fatalf("expected both timer limit and settle max errors, got %v", hc.Errors())
		}
	})

	// 6. Entry 3: Realtime wall timer callback hits maxTimersPerTurn (256), discards <= limitNow, preserves future without re-arming storm.
	t.Run("wall_timer_callback_hit_limit_256", func(t *testing.T) {
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: false,
			Root:        Div(),
		})
		woke := make(chan struct{}, 8)
		hc.win.setOnNeedsFrame(func() {
			select {
			case woke <- struct{}{}:
			default:
			}
		})
		baseCx := hc.win.pipeline.tree.baseCx()
		baseCx.After(10*time.Second, func(*Cx) {})
		count := 0
		var storm func(*Cx)
		storm = func(cx *Cx) {
			count++
			cx.After(0, storm)
		}
		baseCx.After(5*time.Millisecond, storm)

		select {
		case <-woke:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for wall timer wakeup")
		}
		// Drain external post directly (exercises runWallTimerCallback directly).
		hc.win.drainAppWork()
		if count != maxTimersPerTurn {
			t.Fatalf("wall cb timer count = %d, want %d", count, maxTimersPerTurn)
		}
		if !slices.ContainsFunc(hc.Errors(), func(err error) bool { return errors.Is(err, errTimerLimitExceeded) }) {
			t.Fatalf("expected errTimerLimitExceeded from wall cb, got %v", hc.Errors())
		}
		if len(hc.win.timers.entries) != 1 {
			t.Fatalf("remaining timers = %d, want 1 preserved future timer", len(hc.win.timers.entries))
		}
	})
}

func TestAdvanceEdgeCases(t *testing.T) {
	// 1. Non-manual clock Advance is no-op BEFORE negative duration check.
	rtHC := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: false,
		Root:        Div(),
	})
	rtHC.Advance(-time.Second)
	rtHC.Advance(time.Second)
	if len(rtHC.Errors()) != 0 {
		t.Fatalf("non-manual Advance produced errors: %v", rtHC.Errors())
	}

	// 2. Manual clock negative Advance reports ErrInvalidInput without advancing clock or invoking OnError.
	var onErrCount int
	app := NewApp()
	app.OnError(func(error) { onErrCount++ })
	moving := &atomic.Bool{}
	moving.Store(true)
	src := &testClockColorSource{moving: moving, base: RGB(0x112233), alt: RGB(0x445566)}
	hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
		App:         app,
		ManualClock: true,
		Root: Div().Style(NewStyle().Width(80).Height(40).Build()).Paint(PaintBindings{
			Background: src,
		}),
	})
	nowBefore := hc.win.pipeline.now
	hc.Advance(-time.Millisecond)
	if !hc.win.pipeline.now.Equal(nowBefore) {
		t.Fatalf("negative Advance mutated clock: %v -> %v", nowBefore, hc.win.pipeline.now)
	}
	if onErrCount != 0 {
		t.Fatalf("ErrInvalidInput leaked to OnError: %d", onErrCount)
	}
	if errs := hc.Errors(); len(errs) != 1 || !errors.Is(errs[0], ErrInvalidInput) {
		t.Fatalf("negative Advance errors = %v, want ErrInvalidInput", errs)
	}

	// 3. Advance(0) while actively animating is a pure no-op (0 Renders / 0 Layouts / 0 Paints).
	if !hc.Animating() {
		t.Fatal("expected Animating() == true")
	}
	countersBefore := hc.Counters()
	hc.Advance(0)
	if hc.Counters() != countersBefore {
		t.Fatalf("Advance(0) while animating mutated counters: %+v -> %+v", countersBefore, hc.Counters())
	}

	// 4. Advance / Settle inside Batch panic with lifecyclePhaseError.
	app.Batch(func() {
		mustPanicLifecyclePhase(t, "Advance/Batch", func() { hc.Advance(time.Millisecond) })
		mustPanicLifecyclePhase(t, "Settle/Batch", func() { hc.Settle() })
	})

	// 5. Closed window Advance and Animating are safe no-op / false.
	hc.Close()
	hc.Advance(16 * time.Millisecond)
	if hc.Animating() {
		t.Fatal("closed window Animating() must be false")
	}
}

func TestWallTimerConcurrencyAndMultiWindow(t *testing.T) {
	// 1. -race stress: concurrent onWallTimerFired vs UI-thread App.closeApp (0 deadlock, 0 race).
	t.Run("race_wall_timer_vs_closeApp", func(t *testing.T) {
		for range 25 {
			app := NewApp()
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App:                  app,
				ManualClock:          false,
				Root:                 Div(),
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			var wakeCount atomic.Int64
			hc.win.setOnNeedsFrame(func() { wakeCount.Add(1) })
			baseCx := hc.win.pipeline.tree.baseCx()
			for i := range 6 {
				baseCx.After(time.Duration(i)*time.Millisecond, func(*Cx) {})
			}
			// Concurrently swap onNeedsFrame on UI thread while wall timers fire, then closeApp.
			hc.win.setOnNeedsFrame(func() { wakeCount.Add(2) })
			time.Sleep(time.Millisecond)
			app.closeApp()
			hc.Close()
		}
	})

	// 2. Realtime idle window wakes via setOnNeedsFrame and delivers timer on Frame().
	t.Run("realtime_idle_wake_and_stop_rearm", func(t *testing.T) {
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: false,
			Root:        Div(),
		})
		woke := make(chan struct{}, 8)
		hc.win.setOnNeedsFrame(func() {
			select {
			case woke <- struct{}{}:
			default:
			}
		})
		baseCx := hc.win.pipeline.tree.baseCx()
		fired := false
		// Schedule earlier head (5ms), cancel it, verify next head (15ms) re-arms and fires.
		hCanceled := baseCx.After(5*time.Millisecond, func(*Cx) { t.Error("canceled timer fired") })
		hTarget := baseCx.After(15*time.Millisecond, func(*Cx) { fired = true })
		hCanceled.Stop()
		_ = hTarget

		deadline := time.After(2 * time.Second)
		for !fired {
			select {
			case <-woke:
				hc.Frame()
			case <-deadline:
				t.Fatal("timed out waiting for realtime timer delivery")
			}
		}
		// Canceling the only remaining timer stops the wall driver cleanly.
		hOnly := baseCx.After(time.Hour, func(*Cx) {})
		hOnly.Stop()
		hc.win.timers.mu.Lock()
		stillArmed := hc.win.timers.wallTimer != nil
		hc.win.timers.mu.Unlock()
		if stillArmed {
			t.Fatal("wallTimer remained armed after emptying heap")
		}
		assertClockOracleClean(t, hc)
	})

	// 3. EnableManualClock stops wall driver without marking timers.closed, preventing spurious wall firing.
	t.Run("enable_manual_clock_disarms_wall_driver", func(t *testing.T) {
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: false,
			Root:        Div(),
		})
		var wakes atomic.Int64
		hc.win.setOnNeedsFrame(func() { wakes.Add(1) })
		fired := false
		hc.win.pipeline.tree.baseCx().After(40*time.Millisecond, func(*Cx) { fired = true })
		hc.EnableManualClock()
		hc.win.timers.mu.Lock()
		isClosed := hc.win.timers.closed
		wallNil := hc.win.timers.wallTimer == nil
		hc.win.timers.mu.Unlock()
		if isClosed || !wallNil {
			t.Fatalf("after EnableManualClock: closed=%v wallNil=%v, want false/true", isClosed, wallNil)
		}
		rem := hc.win.timers.entries[0].at.Sub(hc.win.pipeline.now)
		if rem <= time.Millisecond {
			t.Fatalf("expected remaining manual-clock delay > 1ms, got %v", rem)
		}
		time.Sleep(rem + 15*time.Millisecond)
		hc.Frame()
		if fired {
			t.Fatal("realtime wall timer spuriously fired after EnableManualClock")
		}
		hc.Advance(rem - time.Millisecond)
		if fired {
			t.Fatal("timer fired before its exact deadline in manual clock mode")
		}
		hc.Advance(time.Millisecond)
		if !fired {
			t.Fatal("timer did not fire at its exact deadline in manual clock mode")
		}
		assertClockOracleClean(t, hc)
	})

	// 4. Multi-window cross-consumption wakes W1 when W2.Frame() drains shared extPostQueue.
	t.Run("multi_window_cross_consume_wakes_w1", func(t *testing.T) {
		app := NewApp()
		w1Label := NewState("before")
		hc1 := newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: false,
			Root: Func(func(cx *Cx) Element {
				return Text(w1Label.Get(cx)).Style(NewStyle().Width(80).Height(20).Build()).ID("lbl")
			}),
		})
		hc2 := newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: false,
			Root:        Div(),
		})

		var w1Wakes atomic.Int64
		initialWake := make(chan struct{}, 4)
		hc1.win.setOnNeedsFrame(func() {
			w1Wakes.Add(1)
			select {
			case initialWake <- struct{}{}:
			default:
			}
		})
		hc1.win.pipeline.tree.baseCx().After(10*time.Millisecond, func(*Cx) {
			w1Label.Set("after")
		})
		select {
		case <-initialWake:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for W1 wall timer enqueue")
		}
		// Reset W1's wake counter and let W2 drain the shared App.extPostQueue.
		w1Wakes.Store(0)
		hc2.Frame()
		if w1Label.Peek() != "after" {
			t.Fatalf("W1 timer did not run during W2.Frame(): label=%q", w1Label.Peek())
		}
		if w1Wakes.Load() == 0 {
			t.Fatal("W1 must receive onNeedsFrame wakeup after W2 consumes W1's wall timer callback")
		}
		hc1.Frame()
		info, err := hc1.Inspect("lbl")
		if err != nil || info.Text == nil || info.Text.Content != "after" {
			t.Fatalf("W1 inspected text = %+v, err=%v", info.Text, err)
		}
		assertClockOracleClean(t, hc1)
		assertClockOracleClean(t, hc2)
	})
}

func TestFrameClockScopesVisibilityAndOracle(t *testing.T) {
	// 1. All 6 Phase 1/3c scopes (rootSub via Each, Component, Func, ErrorBoundary body, ErrorBoundary fallback, Overlay)
	//    + WithTheme/WithEnvironment/Each shallow copy never drops stillMoving().
	t.Run("all_reconcile_scopes_and_shallow_copy", func(t *testing.T) {
		// 1a. rootSub via root WithTheme(WithEnvironment(Div(Each(...)))) + hidden root suppresses Animating().
		items := []string{"r0"}
		rootMoving := &atomic.Bool{}
		rootMoving.Store(true)
		envKey := NewEnvironmentKey("env")
		var rootSawTimes []int64
		hcRoot := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: WithTheme(DarkTheme(), WithEnvironment(envKey, "v",
				Div(
					Each(items, func(s string) string { return s }, func(cx *Cx, _ int, _ string) Element {
						if rootMoving.Load() {
							cx.stillMoving()
						}
						ms := cx.frameTime().UnixMilli()
						if !IsVerifyReadOnly(cx) {
							rootSawTimes = append(rootSawTimes, ms)
						}
						return Text(strconv.FormatInt(ms, 10)).Style(NewStyle().Width(60).Height(20).Build())
					}),
				).Style(NewStyle().Width(100).Height(40).Build()),
			)),
		})
		if !hcRoot.Animating() {
			t.Fatal("rootSub (Each + WithTheme + WithEnvironment) must report Animating() == true")
		}
		// ManualClock must not blindly wake onNeedsFrame after frame commit.
		manualWakes := 0
		hcRoot.win.setOnNeedsFrame(func() { manualWakes++ })
		hcRoot.Advance(16 * time.Millisecond)
		if manualWakes != 0 {
			t.Fatalf("ManualClock woke onNeedsFrame %d times, want 0", manualWakes)
		}
		if len(rootSawTimes) < 2 || rootSawTimes[len(rootSawTimes)-1] != 16 {
			t.Fatalf("rootSub frameTimes = %v, want last 16", rootSawTimes)
		}
		assertClockOracleClean(t, hcRoot)

		// Stop moving -> Animating() flips false.
		rootMoving.Store(false)
		hcRoot.Advance(16 * time.Millisecond)
		if hcRoot.Animating() {
			t.Fatal("expected Animating() == false after root stops calling stillMoving()")
		}
		assertClockOracleClean(t, hcRoot)

		// Hidden root with rootReconcile == true: root.flags&flagHidden != 0 suppresses Animating() (0 frames on Advance).
		hcHiddenRoot := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Div(
				Each(items, func(s string) string { return s }, func(cx *Cx, _ int, _ string) Element {
					cx.stillMoving()
					return Text(strconv.FormatInt(cx.frameTime().UnixMilli(), 10)).Style(NewStyle().Width(60).Height(20).Build())
				}),
			).Style(NewStyle().Width(100).Height(40).Hidden(true).Build()),
		})
		if !hcHiddenRoot.win.pipeline.tree.anim.rootReconcile {
			t.Fatal("expected rootReconcile == true on hidden root")
		}
		if hcHiddenRoot.Animating() {
			t.Fatal("hidden root must report Animating() == false")
		}
		cHiddenRoot := hcHiddenRoot.Counters()
		hcHiddenRoot.Advance(32 * time.Millisecond)
		if hcHiddenRoot.Counters() != cHiddenRoot {
			t.Fatalf("hidden root ran frame during Advance: %+v -> %+v", cHiddenRoot, hcHiddenRoot.Counters())
		}
		assertClockOracleClean(t, hcHiddenRoot)

		// 1b. Component, Func, ErrorBoundary body, ErrorBoundary fallback, Overlay content.
		mode := NewState("comp")
		moving := &atomic.Bool{}
		moving.Store(true)
		ovOpen := NewState(true)
		var lastSample int64

		sampleText := func(cx *Cx) Element {
			if moving.Load() {
				cx.stillMoving()
			}
			ms := cx.frameTime().UnixMilli()
			if !IsVerifyReadOnly(cx) {
				lastSample = ms
			}
			return Text(strconv.FormatInt(ms, 10)).Style(NewStyle().Width(60).Height(20).Build())
		}

		hcScopes := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				switch mode.Get(cx) {
				case "comp":
					return Mount(func(*InitContext) *hookTimerComp {
						return &hookTimerComp{build: sampleText}
					}).Key("c")
				case "func":
					return Func(sampleText)
				case "eb_body":
					return ErrorBoundary(sampleText, func(error, func()) Element { return Div() }).Key("eb")
				case "eb_fallback":
					return ErrorBoundary(func(*Cx) Element { panic("boom") }, func(error, func()) Element {
						// Fallback records fbCx.readTarget on elements evaluated inside replaceSingleChild (Each).
						return Div(Each(items, func(s string) string { return s }, func(ecx *Cx, _ int, _ string) Element {
							return sampleText(ecx)
						})).Style(NewStyle().Width(80).Height(30).Build())
					}).Key("eb-fb")
				case "overlay":
					if !ovOpen.Get(cx) {
						return Div().Style(NewStyle().Width(80).Height(40).Build())
					}
					pos := Point{X: 10, Y: 10}
					return Div(
						Overlay(OverlaySpec{
							Position: &pos,
							Content: func(ocx *Cx) Element {
								return sampleText(ocx)
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Build())
				default:
					return nil
				}
			}),
		})

		for i, name := range []string{"comp", "func", "eb_body", "eb_fallback", "overlay"} {
			mode.Set(name)
			hcScopes.Frame()
			if !hcScopes.Animating() {
				t.Fatalf("scope %q must report Animating() == true", name)
			}
			hcScopes.Advance(16 * time.Millisecond)
			wantMs := int64((i + 1) * 16)
			if lastSample != wantMs {
				t.Fatalf("scope %q lastSample = %d, want %d", name, lastSample, wantMs)
			}
			assertClockOracleClean(t, hcScopes)
		}

		// Deactivate overlay via hidden host clears anim tracking.
		ovHidden := NewState(false)
		hcOv := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				st := NewStyle().Width(80).Height(40)
				if ovHidden.Get(cx) {
					st.Hidden(true)
				}
				pos := Point{X: 10, Y: 10}
				return Div(
					Overlay(OverlaySpec{
						Position: &pos,
						Content: func(ocx *Cx) Element {
							return sampleText(ocx)
						},
					}),
				).Style(st.Build())
			}),
		})
		if !hcOv.Animating() {
			t.Fatal("visible overlay consumer must report Animating() == true")
		}
		ovHidden.Set(true)
		hcOv.Frame()
		if hcOv.Animating() {
			t.Fatal("deactivated hidden overlay must clear anim and report Animating() == false")
		}
		cOv := hcOv.Counters()
		hcOv.Advance(32 * time.Millisecond)
		if hcOv.Counters() != cOv {
			t.Fatalf("deactivated overlay ran frame during Advance: %+v -> %+v", cOv, hcOv.Counters())
		}
		assertClockOracleClean(t, hcOv)
		ovHidden.Set(false)
		hcOv.Frame()
		if !hcOv.Animating() {
			t.Fatal("reactivated overlay must report Animating() == true")
		}
		assertClockOracleClean(t, hcOv)

		// Real empty tree (root == nil) resets anim via clearEmptyFrame (paint_phase.go:289).
		hcScopes.win.pipeline.rootEl = nil
		hcScopes.win.pipeline.tree.rootSub.state = computedDirty
		hcScopes.Frame()
		if hcScopes.win.pipeline.tree.rootNode() != nil || hcScopes.Animating() {
			t.Fatalf("empty tree must reset anim: root=%v animating=%v", hcScopes.win.pipeline.tree.rootNode(), hcScopes.Animating())
		}
		assertClockOracleClean(t, hcScopes)
	})

	// 2. Hidden child zero-frame power saving, sibling update at same/new timestamp, window hide/Advance/show/Frame,
	//    syncNodeStyle both branches (static single style & multi-style chain removing PaintBindings), and skipPaint empty frame.
	t.Run("visibility_hide_show_sibling_and_syncNodeStyle_cleanup", func(t *testing.T) {
		moving := &atomic.Bool{}
		moving.Store(true)
		src := &testClockColorSource{moving: moving, base: RGB(0x102030), alt: RGB(0x605040)}
		childHidden := NewState(false)
		siblingText := NewState("s0")
		styleMode := NewState("paint") // "paint" | "static" | "chain_no_paint"
		sBase := NewStyle().Width(60).Height(30).Build()
		sExtra := NewStyle().Background(RGB(0x223344)).Build()

		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				var animEl Element
				switch styleMode.Get(cx) {
				case "paint":
					st := NewStyle().Width(60).Height(30)
					if childHidden.Get(cx) {
						st.Hidden(true)
					}
					animEl = Div().ID("anim").Style(st.Build()).Paint(PaintBindings{Background: src})
				case "static":
					animEl = Div().ID("anim").Style(sBase)
				case "chain_no_paint":
					animEl = Div().ID("anim").Style(sBase, sExtra)
				}
				return Column(
					animEl,
					Text(siblingText.Get(cx)).ID("sib").Style(NewStyle().Width(80).Height(20).Build()),
				)
			}),
		})
		if !hc.Animating() {
			t.Fatal("expected Animating() == true")
		}

		// Sibling update at the SAME timestamp must not fail Oracle.
		siblingText.Set("s1")
		hc.Frame()
		assertClockOracleClean(t, hc)

		// Hide child -> Animating() == false, Advance produces 0 frames, sibling update at new timestamp stays Oracle-clean.
		childHidden.Set(true)
		hc.Frame()
		if hc.Animating() {
			t.Fatal("hidden child must report Animating() == false")
		}
		cBefore := hc.Counters()
		hc.Advance(16 * time.Millisecond)
		if hc.Counters() != cBefore {
			t.Fatalf("hidden child ran frame during Advance: %+v -> %+v", cBefore, hc.Counters())
		}
		assertClockOracleClean(t, hc)
		siblingText.Set("s2")
		hc.Frame()
		assertClockOracleClean(t, hc)

		// Unhide child -> catches up to current timestamp cleanly.
		childHidden.Set(false)
		hc.Frame()
		if !hc.Animating() {
			t.Fatal("unhidden child must report Animating() == true")
		}
		assertClockOracleClean(t, hc)

		// Window hide -> Advance(16ms) -> VerifyIncremental (oracleNow!) -> show (wakes!) -> Frame (catches up!).
		hc.win.hide()
		if hc.Animating() {
			t.Fatal("hidden window must report Animating() == false")
		}
		cHide := hc.Counters()
		hc.Advance(16 * time.Millisecond)
		if hc.Counters() != cHide {
			t.Fatalf("hidden window ran frame during Advance: %+v -> %+v", cHide, hc.Counters())
		}
		assertClockOracleClean(t, hc) // Idle oracle uses oracleNow() == lastFrameNow!

		showWakes := 0
		hc.win.setOnNeedsFrame(func() { showWakes++ })
		hc.win.show()
		if !hc.Animating() {
			t.Fatal("shown window must report Animating() == true")
		}
		if showWakes != 1 {
			t.Fatalf("show() wake count = %d, want 1", showWakes)
		}
		hc.Frame()
		if hc.Counters().Paints != cHide.Paints+1 {
			t.Fatalf("Frame after show() did not catch up: paints %d -> %d", cHide.Paints, hc.Counters().Paints)
		}
		assertClockOracleClean(t, hc)

		// PaintBindings source stopping stillMoving() flips setPaintMoving(id, false) and Animating() == false.
		moving.Store(false)
		hc.Advance(16 * time.Millisecond)
		if hc.Animating() {
			t.Fatal("expected Animating() == false once PaintBindings stops calling stillMoving()")
		}
		assertClockOracleClean(t, hc)
		moving.Store(true)
		siblingText.Set("s3")
		hc.win.pipeline.tree.markDirty(hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.ids.idByPath["/anim"]), dirtyStyle)
		hc.Frame()
		if !hc.Animating() {
			t.Fatal("expected Animating() == true after PaintBindings resumes stillMoving()")
		}

		// syncNodeStyle branch 1 (L1354): revert to single static style clears paintIDs.
		styleMode.Set("static")
		hc.Frame()
		if hc.Animating() {
			t.Fatal("reverting PaintBindings to static single style must clear Animating()")
		}
		assertClockOracleClean(t, hc)

		// Restore paint, then syncNodeStyle branch 2 (L1376): multi-style chain without PaintBindings clears paintIDs.
		styleMode.Set("paint")
		hc.Frame()
		if !hc.Animating() {
			t.Fatal("restoring PaintBindings must report Animating() == true")
		}
		styleMode.Set("chain_no_paint")
		hc.Frame()
		if hc.Animating() {
			t.Fatal("removing PaintBindings on multi-style chain must clear Animating()")
		}
		assertClockOracleClean(t, hc)

		// Real skipPaint empty frame path (root == nil, overlay_phase.go:261) resets anim.
		hcEmpty := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{Background: src}),
		})
		if !hcEmpty.Animating() {
			t.Fatal("expected Animating() == true before skipPaint empty frame")
		}
		hcEmpty.win.pipeline.rootEl = nil
		hcEmpty.win.pipeline.tree.rootSub.state = computedDirty
		hcEmpty.app.Batch(func() {
			hcEmpty.win.pipeline.executeFramePipeline(hcEmpty.app, true)
		})
		if hcEmpty.win.pipeline.tree.rootNode() != nil || hcEmpty.Animating() {
			t.Fatalf("skipPaint empty frame must reset anim: root=%v animating=%v", hcEmpty.win.pipeline.tree.rootNode(), hcEmpty.Animating())
		}
	})

	// 3. runSyncFrameBody realtime p.now refresh + realtime !manualClock animation continuation + wakeIfNeedsNextFrame.
	t.Run("runSyncFrameBody_and_realtime_clock_continuation", func(t *testing.T) {
		app := NewApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		var times []time.Time
		rootEl := Func(func(cx *Cx) Element {
			cx.stillMoving()
			times = append(times, cx.frameTime())
			return Div().Style(NewStyle().Width(40).Height(20).Build())
		})
		pipe.runSyncFrame(rootEl, 100, 80, 1)
		time.Sleep(2 * time.Millisecond)
		pipe.runSyncFrame(rootEl, 100, 80, 1)
		if len(times) != 2 || times[0].IsZero() || !times[1].After(times[0]) {
			t.Fatalf("runSyncFrameBody realtime p.now did not advance: %v", times)
		}

		// Realtime headless window wakes host after each frame and continues advancing on Frame().
		moving := &atomic.Bool{}
		moving.Store(true)
		var rtTimes []time.Time
		hcRT := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: false,
			Root: Func(func(cx *Cx) Element {
				if moving.Load() {
					cx.stillMoving()
				}
				if !IsVerifyReadOnly(cx) {
					rtTimes = append(rtTimes, cx.frameTime())
				}
				return Div().Style(NewStyle().Width(40).Height(20).Build())
			}),
		})
		var wakes atomic.Int64
		hcRT.win.setOnNeedsFrame(func() { wakes.Add(1) })
		time.Sleep(2 * time.Millisecond)
		hcRT.Frame()
		if !hcRT.Animating() || wakes.Load() == 0 {
			t.Fatalf("realtime animating window: animating=%v wakes=%d", hcRT.Animating(), wakes.Load())
		}
		if len(rtTimes) < 2 || !rtTimes[len(rtTimes)-1].After(rtTimes[0]) {
			t.Fatalf("realtime headless clock did not advance: %v", rtTimes)
		}
		moving.Store(false)
		wakes.Store(0)
		time.Sleep(2 * time.Millisecond)
		hcRT.Frame()
		if hcRT.Animating() || wakes.Load() != 0 {
			t.Fatalf("stopped realtime animation: animating=%v wakes=%d", hcRT.Animating(), wakes.Load())
		}
		assertClockOracleClean(t, hcRT)
	})
}

func TestTimerAndAnimNilDefensivePaths(t *testing.T) {
	t.Parallel()
	// Exercise nil/closed defensive helpers cleanly without relying on dead code.
	var nilWin *Window
	nilWin.setOnNeedsFrame(nil)
	nilWin.wakeOnNeedsFrame()
	if nilWin.currentNow().IsZero() {
		t.Fatal("nil Window.currentNow() must return current time")
	}
	if nilWin.animating() || nilWin.hasDueTimersNow() {
		t.Fatal("nil Window animating/hasDueTimersNow must be false")
	}
	if nilWin.drainDueTimers(time.Now(), nil) != 0 {
		t.Fatal("nil Window drainDueTimers must be 0")
	}
	var nilPipe *framePipeline
	if !nilPipe.oracleNow().IsZero() || nilPipe.needsAnimationFrame() {
		t.Fatal("nil framePipeline oracleNow/needsAnimationFrame mismatch")
	}
	(&verifyReadContext{}).stillMoving()

	// Verify runFrameWithTimerBudget panic unwind triggers wakeIfPendingDeferredWork with pending due timer.
	hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root:        Div(),
	})
	wakes := 0
	hc.win.setOnNeedsFrame(func() { wakes++ })
	hc.win.pipeline.tree.baseCx().After(0, func(*Cx) { panic("timer-panic") })
	hc.win.pipeline.tree.baseCx().After(0, func(*Cx) {})
	var rec any
	func() {
		defer func() { rec = recover() }()
		hc.Frame()
	}()
	if rec == nil || wakes == 0 {
		t.Fatalf("timer panic unwind: rec=%v wakes=%d, want panic + wakeup", rec, wakes)
	}
	// Remaining due timer still drains on next Frame().
	hc.Frame()
	if hc.win.hasDueTimersNow() {
		t.Fatal("remaining due timer was not drained on follow-up Frame")
	}
	assertClockOracleClean(t, hc)
}

func TestWallTimerCallbackEpochAndPanicSafety(t *testing.T) {
	hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: false,
		Root:        Div(),
	})
	// Stale epoch is ignored cleanly.
	ran := false
	hc.win.pipeline.tree.baseCx().After(time.Hour, func(*Cx) { ran = true })
	hc.win.runWallTimerCallback(0)
	if ran {
		t.Fatal("stale epoch callback must not run")
	}

	// Panic inside wall timer callback still executes syncWallTimer and wakeIfNeedsNextFrame via LIFO defers.
	var wakes atomic.Int64
	hc.win.setOnNeedsFrame(func() { wakes.Add(1) })
	hc.win.pipeline.tree.baseCx().After(0, func(*Cx) { panic("wall-cb-panic") })
	hc.win.pipeline.tree.baseCx().After(0, func(*Cx) {})
	// Capture current epoch after scheduling d==0 head.
	hc.win.timers.mu.Lock()
	epoch := hc.win.timers.wallEpoch
	hc.win.timers.mu.Unlock()
	var rec any
	func() {
		defer func() { rec = recover() }()
		hc.win.runWallTimerCallback(epoch)
	}()
	if rec == nil || wakes.Load() == 0 {
		t.Fatalf("wall cb panic: rec=%v wakes=%d", rec, wakes.Load())
	}
	if hc.win.timers.draining || !hc.win.timers.drainNow.IsZero() {
		t.Fatalf("after panic unwind: draining=%v drainNow=%v, want false/zero", hc.win.timers.draining, hc.win.timers.drainNow)
	}
	// Verify realtime drainDueTimers anchors Cx.After(d > 0) to limitNow.Add(d) despite callback sleep.
	hc.Frame()
	var anchoredLimitNow, scheduledAt time.Time
	hc.win.pipeline.tree.baseCx().After(0, func(cbCx *Cx) {
		anchoredLimitNow = hc.win.timers.drainNow
		time.Sleep(15 * time.Millisecond)
		cbCx.After(50*time.Millisecond, func(*Cx) {})
		scheduledAt = hc.win.timers.entries[0].at
	})
	hc.Frame()
	if !scheduledAt.Equal(anchoredLimitNow.Add(50 * time.Millisecond)) {
		t.Fatalf("realtime drainDueTimers After(50ms) at=%v, want limitNow+50ms=%v", scheduledAt, anchoredLimitNow.Add(50*time.Millisecond))
	}
	if !hc.win.timers.drainNow.IsZero() {
		t.Fatalf("drainNow not cleared after normal drain: %v", hc.win.timers.drainNow)
	}

	// Clean up remaining timer, then verify runWallTimerCallback on empty heap and under manualClock are no-ops.
	hc.win.timers.discardDue(time.Now().Add(time.Hour))
	hc.win.timers.mu.Lock()
	curEpoch := hc.win.timers.wallEpoch
	hc.win.timers.mu.Unlock()
	hc.win.runWallTimerCallback(curEpoch)
	hc.EnableManualClock()
	hc.win.runWallTimerCallback(curEpoch)

	// Verify stale-epoch onWallTimerFired from a worker goroutine is ignored cleanly.
	var wg sync.WaitGroup
	wg.Go(func() {
		hc.win.timers.onWallTimerFired(hc.win, epoch+999)
	})
	wg.Wait()
}

func TestR1HitLimitOnErrorAndNoFrameEffectCleanup(t *testing.T) {
	// 1. OnError scheduling After(0, retry) + After(50ms, future) under hitLimit across all 4 entries.
	entries := []struct {
		name   string
		manual bool
		drive  func(t *testing.T, hc *headlessCore, woke <-chan struct{})
	}{
		{
			name:   "realtime_frame",
			manual: false,
			drive:  func(_ *testing.T, hc *headlessCore, _ <-chan struct{}) { hc.Frame() },
		},
		{
			name:   "realtime_settle",
			manual: false,
			drive:  func(_ *testing.T, hc *headlessCore, _ <-chan struct{}) { hc.Settle() },
		},
		{
			name:   "manual_advance",
			manual: true,
			drive:  func(_ *testing.T, hc *headlessCore, _ <-chan struct{}) { hc.Advance(0) },
		},
		{
			name:   "realtime_wall_cb",
			manual: false,
			drive: func(t *testing.T, hc *headlessCore, woke <-chan struct{}) {
				t.Helper()
				select {
				case <-woke:
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for wall timer wakeup")
				}
				hc.win.drainAppWork()
			},
		},
	}
	for _, tc := range entries {
		t.Run("onError_after0_discarded_"+tc.name, func(t *testing.T) {
			app := NewApp()
			var hc *headlessCore
			retryFired := false
			futureFired := false
			onErrCalled := false
			app.OnError(func(err error) {
				if !errors.Is(err, errTimerLimitExceeded) {
					return
				}
				onErrCalled = true
				baseCx := hc.win.pipeline.tree.baseCx()
				baseCx.After(0, func(*Cx) { retryFired = true })
				baseCx.After(50*time.Millisecond, func(*Cx) { futureFired = true })
			})
			hc = newClockTestHeadless(t, corebridge.HeadlessConfig{
				App:         app,
				ManualClock: tc.manual,
				Root:        Div(),
			})
			woke := make(chan struct{}, 8)
			hc.win.setOnNeedsFrame(func() {
				select {
				case woke <- struct{}{}:
				default:
				}
			})
			var storm func(*Cx)
			storm = func(cx *Cx) {
				cx.After(0, storm)
			}
			delay := time.Duration(0)
			if tc.name == "realtime_wall_cb" {
				delay = 5 * time.Millisecond
			}
			hc.win.pipeline.tree.baseCx().After(delay, storm)

			tc.drive(t, hc, woke)
			if !onErrCalled {
				t.Fatal("expected OnError to receive errTimerLimitExceeded")
			}
			if retryFired {
				t.Fatal("OnError After(0) retry must be discarded by drainDueTimers defer")
			}
			if len(hc.win.timers.entries) != 1 {
				t.Fatalf("remaining entries = %d, want 1 preserved future timer", len(hc.win.timers.entries))
			}
			futureAt := hc.win.timers.entries[0].at
			if !tc.manual {
				hc.win.timers.mu.Lock()
				wallAt := hc.win.timers.wallAt
				wallArmed := hc.win.timers.wallTimer != nil
				hc.win.timers.mu.Unlock()
				if !wallArmed || !wallAt.Equal(futureAt) {
					t.Fatalf("wall timer after hitLimit: armed=%v wallAt=%v, want futureAt=%v", wallArmed, wallAt, futureAt)
				}
				time.Sleep(60 * time.Millisecond)
				hc.Frame()
			} else {
				hc.Advance(50 * time.Millisecond)
			}
			if retryFired {
				t.Fatal("discarded OnError After(0) retry fired later")
			}
			if !futureFired {
				t.Fatal("preserved OnError After(50ms) future timer did not fire")
			}
			assertClockOracleClean(t, hc)
		})
	}

	// 2. Background Effect (no UI dirty work -> no-frame early exit) under hitLimit vs non-hitLimit.
	t.Run("background_effect_no_frame_early_exit", func(t *testing.T) {
		effTick := NewState(0)
		effRetryFired := false
		effFutureFired := false
		effNormalFired := false
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Mount(func(ic *InitContext) *hookTimerComp {
				Effect(ic, func(ecx *Cx) func() {
					switch effTick.Get(ecx) {
					case 1:
						ecx.After(0, func(*Cx) { effRetryFired = true })
						ecx.After(50*time.Millisecond, func(*Cx) { effFutureFired = true })
					case 2:
						ecx.After(0, func(*Cx) { effNormalFired = true })
					}
					return nil
				})
				return &hookTimerComp{}
			}),
		})

		// 2a. hitLimit path: storm triggers effTick=1 without dirtying UI; no-frame early exit discards After(0) and keeps 50ms.
		wakes := 0
		hc.win.setOnNeedsFrame(func() { wakes++ })
		first := true
		var storm func(*Cx)
		storm = func(cx *Cx) {
			if first {
				first = false
				effTick.Set(1)
			}
			cx.After(0, storm)
		}
		hc.win.pipeline.tree.baseCx().After(0, storm)
		hc.Frame()
		if wakes != 0 {
			t.Fatalf("hitLimit no-frame early exit spuriously woke host %d times", wakes)
		}
		if len(hc.win.timers.entries) != 1 {
			t.Fatalf("expected only 50ms future timer after hitLimit effect cleanup, got %d", len(hc.win.timers.entries))
		}
		hc.Advance(50 * time.Millisecond)
		if effRetryFired || !effFutureFired {
			t.Fatalf("hitLimit effect timers: retry=%v future=%v, want false/true", effRetryFired, effFutureFired)
		}

		// 2b. Non-hitLimit path: single timer triggers effTick=2 without dirtying UI; no-frame early exit wakes host.
		wakes = 0
		hc.win.pipeline.tree.baseCx().After(0, func(*Cx) { effTick.Set(2) })
		hc.Frame()
		if wakes == 0 {
			t.Fatal("non-hitLimit no-frame early exit with pending Effect After(0) must call wakeIfNeedsNextFrame")
		}
		hc.Frame()
		if !effNormalFired {
			t.Fatal("Effect After(0) timer did not run on follow-up Frame")
		}
		assertClockOracleClean(t, hc)
	})
}

func TestR1AdvanceSettlesInitialPendingWorkBeforeStepping(t *testing.T) {
	// Counterexample A: pending unmount at t=0 cancels component's 20ms timer before clock steps.
	showB := NewState(true)
	bTimerFired := false
	hcA := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			if !showB.Get(cx) {
				return Div()
			}
			return Mount(func(*InitContext) *hookTimerComp {
				return &hookTimerComp{
					onMount: func(mcx *Cx) {
						mcx.After(20*time.Millisecond, func(*Cx) { bTimerFired = true })
					},
				}
			}).Key("B")
		}),
	})
	showB.Set(false) // intentionally do not call Frame() before Advance
	hcA.Advance(50 * time.Millisecond)
	if bTimerFired {
		t.Fatal("unmounted component B's 20ms timer must be canceled at t=0 before stepping clock")
	}
	assertClockOracleClean(t, hcA)

	// Counterexample B: pending mount at t=0 mounts C at t=0 so its OnMount 10ms timer fires at t=10ms.
	showC := NewState(false)
	var cFiredAt time.Time
	hcB := newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: true,
		Root: Func(func(cx *Cx) Element {
			if !showC.Get(cx) {
				return Div()
			}
			return Mount(func(*InitContext) *hookTimerComp {
				return &hookTimerComp{
					onMount: func(mcx *Cx) {
						mcx.After(10*time.Millisecond, func(cbCx *Cx) { cFiredAt = cbCx.frameTime() })
					},
				}
			}).Key("C")
		}),
	})
	showC.Set(true) // intentionally do not call Frame() before Advance
	hcB.Advance(50 * time.Millisecond)
	wantAt := time.Unix(0, 0).UTC().Add(10 * time.Millisecond)
	if !cFiredAt.Equal(wantAt) {
		t.Fatalf("mounted component C's OnMount 10ms timer fired at %v, want %v", cFiredAt, wantAt)
	}
	assertClockOracleClean(t, hcB)
}

func TestR1RealtimeSettleHitLimitPreservesFutureTimerAcrossSlowFrame(t *testing.T) {
	dirty := NewState(0)
	futureFired := false
	var hc *headlessCore
	hc = newClockTestHeadless(t, corebridge.HeadlessConfig{
		ManualClock: false,
		Root: Func(func(cx *Cx) Element {
			v := dirty.Get(cx)
			if v > 0 && !IsVerifyReadOnly(cx) {
				// Simulate OS wall-timer scheduling jitter so real wall time passes futureAt
				// before settleAfterTimerLimit runs, without the wall goroutine pre-draining future.
				hc.win.timers.stopWallDriver()
				time.Sleep(15 * time.Millisecond)
			}
			return Text(strconv.Itoa(v)).Style(NewStyle().Width(60).Height(20).Build())
		}),
	})
	var futureAt time.Time
	first := true
	var storm func(*Cx)
	storm = func(cx *Cx) {
		if first {
			first = false
			dirty.Set(1)
			cx.After(5*time.Millisecond, func(*Cx) { futureFired = true })
			for _, e := range hc.win.timers.entries {
				if e.at.After(hc.win.timers.drainNow) {
					futureAt = e.at
				}
			}
		}
		cx.After(0, storm)
	}
	hc.win.pipeline.tree.baseCx().After(0, storm)

	hc.Settle()
	if futureFired {
		t.Fatal("future timer should not have run during suppressed settleAfterTimerLimit")
	}
	if len(hc.win.timers.entries) != 1 || !hc.win.timers.entries[0].at.Equal(futureAt) {
		t.Fatalf("future timer across slow hitLimit frame lost: entries=%d want futureAt=%v", len(hc.win.timers.entries), futureAt)
	}
	if !time.Now().After(futureAt) {
		t.Fatalf("expected wall clock (%v) to have passed futureAt (%v) during slow frame", time.Now(), futureAt)
	}
	// Because real time already passed futureAt during the slow frame, the next Frame runs the preserved timer.
	hc.Frame()
	if !futureFired {
		t.Fatal("preserved future timer did not fire after Settle")
	}
	assertClockOracleClean(t, hc)
}

func TestR1MultiWindowDrainingTimersBlocksSiblingReentry(t *testing.T) {
	// 1. W1 drainDueTimers -> OnError window blocks W2 frame start, sync input (queues instead of flushing), and VerifyIncremental.
	t.Run("onError_window_blocks_sibling_frame_input_and_verify", func(t *testing.T) {
		app := NewApp()
		s := NewState(0)
		var hc1, hc2 *headlessCore
		var ptrCount, keyCount int
		checked := false
		app.OnError(func(error) {
			checked = true
			if !app.hasAnyWindowDrainingTimers() {
				t.Error("expected app.hasAnyWindowDrainingTimers() == true")
			}
			if hc2.win.input.isEngineIdleForInput() {
				t.Error("W2 isEngineIdleForInput() must be false while W1.timers.draining is true")
			}
			if err := hc2.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
				t.Errorf("W2.VerifyIncremental() during W1 OnError = %v, want errVerifyIncrementalPendingWork", err)
			}
			rendersBefore := hc2.Counters().Renders
			hc2.win.sendPointer(PointerEvent{
				Phase:     PointerDown,
				Type:      PointerMouse,
				PointerID: MousePointerID,
				Button:    PointerButtonPrimary,
				Position:  Point{X: 10, Y: 10},
			})
			hc2.win.sendKey(KeyEvent{Key: "k"})
			if !hc2.win.input.hasPendingInputs() {
				t.Error("W2 PointerDown/KeyDown during W1 OnError must queue as pending inputs")
			}
			if hc2.Counters().Renders != rendersBefore {
				t.Errorf("W2 synchronously ran executeFramePipeline during W1 OnError: renders %d -> %d", rendersBefore, hc2.Counters().Renders)
			}
			mustPanicLifecyclePhase(t, "W2/Frame", func() { hc2.Frame() })
			mustPanicLifecyclePhase(t, "W2/Run", func() { hc2.Run(func(any) {}) })
			mustPanicLifecyclePhase(t, "W2/Resize", func() { hc2.Resize(320, 240, 1) })
			mustPanicLifecyclePhase(t, "W2/Settle", func() { hc2.Settle() })
			mustPanicLifecyclePhase(t, "W2/Advance", func() { hc2.Advance(time.Millisecond) })
		})
		hc1 = newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(80).Height(40).Build()),
		})
		hc2 = newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				return Div(Text(strconv.Itoa(s.Get(cx)))).
					Style(NewStyle().Width(80).Height(40).Build()).
					Focusable(true).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							ptrCount++
						}
						return true
					}).
					OnKeyDown(func(_ *Cx, _ KeyEvent) bool {
						keyCount++
						return true
					})
			}),
		})
		hc1.win.pipeline.tree.baseCx().After(10*time.Millisecond, func(*Cx) {
			s.Set(1)
			hc1.win.reportWindowError(errors.New("w1-timer-diag"))
		})
		hc1.Advance(10 * time.Millisecond)
		if !checked {
			t.Fatal("OnError did not run for W1 timer diagnostic")
		}
		if ptrCount != 0 || keyCount != 0 {
			t.Fatalf("W2 dispatched queued inputs prematurely: ptr=%d key=%d", ptrCount, keyCount)
		}
		hc2.Settle()
		if ptrCount != 1 || keyCount != 1 {
			t.Fatalf("W2 did not drain queued inputs after Settle: ptr=%d key=%d", ptrCount, keyCount)
		}
		assertClockOracleClean(t, hc1)
		assertClockOracleClean(t, hc2)
	})

	// 2. W1 drainDueTimers -> postHook window (with app.phase == phaseIdle & W1.timers.draining == true) blocks W2.
	t.Run("postHook_window_blocks_sibling_frame_input_and_verify", func(t *testing.T) {
		app := NewApp()
		s := NewState(0)
		effSig := NewState(0)
		var hc1, hc2 *headlessCore
		var ptrCount, keyCount int
		postHookChecked := false
		app.OnError(func(error) {
			// Mutate state watched by W1's Effect during withPhase-exit OnError dispatch
			// (app.phase == phaseIdle, W1.timers.draining == true) so schedulePostIfReady invokes postHook.
			s.Set(1)
			effSig.Set(1)
		})
		app.postHook = func() {
			if !hc1.win.timers.draining {
				return
			}
			postHookChecked = true
			if app.effectivePhase() != phaseIdle {
				t.Errorf("expected phaseIdle during postHook from drainDueTimers exit, got %v", app.effectivePhase())
			}
			if hc2.win.input.isEngineIdleForInput() {
				t.Error("W2 isEngineIdleForInput() must be false during W1 postHook while W1.timers.draining is true")
			}
			if err := hc2.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
				t.Errorf("W2.VerifyIncremental() during W1 postHook = %v, want errVerifyIncrementalPendingWork", err)
			}
			rendersBefore := hc2.Counters().Renders
			hc2.win.sendPointer(PointerEvent{
				Phase:     PointerDown,
				Type:      PointerMouse,
				PointerID: MousePointerID,
				Button:    PointerButtonPrimary,
				Position:  Point{X: 10, Y: 10},
			})
			hc2.win.sendKey(KeyEvent{Key: "p"})
			if !hc2.win.input.hasPendingInputs() {
				t.Error("W2 inputs during W1 postHook must queue")
			}
			if hc2.Counters().Renders != rendersBefore {
				t.Errorf("W2 synchronously ran executeFramePipeline during W1 postHook: renders %d -> %d", rendersBefore, hc2.Counters().Renders)
			}
			mustPanicLifecyclePhase(t, "postHook/W2/Frame", func() { hc2.Frame() })
			mustPanicLifecyclePhase(t, "postHook/W2/Run", func() { hc2.Run(func(any) {}) })
			mustPanicLifecyclePhase(t, "postHook/W2/Resize", func() { hc2.Resize(320, 240, 1) })
			mustPanicLifecyclePhase(t, "postHook/W2/Settle", func() { hc2.Settle() })
			mustPanicLifecyclePhase(t, "postHook/W2/Advance", func() { hc2.Advance(time.Millisecond) })
		}
		hc1 = newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Mount(func(ic *InitContext) *hookTimerComp {
				Effect(ic, func(ecx *Cx) func() {
					_ = effSig.Get(ecx)
					return nil
				})
				return &hookTimerComp{}
			}),
		})
		hc2 = newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				return Div(Text(strconv.Itoa(s.Get(cx)))).
					Style(NewStyle().Width(80).Height(40).Build()).
					Focusable(true).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							ptrCount++
						}
						return true
					}).
					OnKeyDown(func(_ *Cx, _ KeyEvent) bool {
						keyCount++
						return true
					})
			}),
		})
		hc1.win.pipeline.tree.baseCx().After(10*time.Millisecond, func(*Cx) {
			hc1.win.reportWindowError(errors.New("w1-posthook-diag"))
		})
		hc1.Advance(10 * time.Millisecond)
		if !postHookChecked {
			t.Fatal("postHook did not fire during W1 drainDueTimers exit")
		}
		hc2.Settle()
		if ptrCount != 1 || keyCount != 1 {
			t.Fatalf("W2 did not drain queued inputs after postHook Settle: ptr=%d key=%d", ptrCount, keyCount)
		}
		assertClockOracleClean(t, hc1)
		assertClockOracleClean(t, hc2)
	})

	// 3. Sibling producingFrame (with app.phase == phaseIdle & inOnError/inPostHook false) blocks W2 across all gates.
	t.Run("sibling_producingFrame_and_draining_direct_gates", func(t *testing.T) {
		app := NewApp()
		s := NewState(0)
		hc1 := newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(80).Height(40).Build()),
		})
		var ptrCount int
		hc2 := newClockTestHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				return Div(Text(strconv.Itoa(s.Get(cx)))).
					Style(NewStyle().Width(80).Height(40).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							ptrCount++
						}
						return true
					})
			}),
		})
		s.Set(1)

		// 3a. W1.producingFrame == true (phaseIdle, no inOnError/inPostHook).
		hc1.win.pipeline.producingFrame = true
		if hc2.win.input.isEngineIdleForInput() {
			t.Fatal("W2 isEngineIdleForInput() must be false while W1.producingFrame is true")
		}
		if !hc2.isInNonSettleableContext() {
			t.Fatal("W2 isInNonSettleableContext() must be true while W1.producingFrame is true")
		}
		if err := hc2.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("W2.VerifyIncremental() while W1.producingFrame = %v, want errVerifyIncrementalPendingWork", err)
		}
		mustPanicLifecyclePhase(t, "W1.producingFrame/W2.Frame", func() { hc2.Frame() })
		rendersBefore := hc2.Counters().Renders
		hc2.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		if !hc2.win.input.hasPendingInputs() || hc2.Counters().Renders != rendersBefore {
			t.Fatalf("W2 input during W1.producingFrame must queue without rendering: pending=%v renders=%d->%d",
				hc2.win.input.hasPendingInputs(), rendersBefore, hc2.Counters().Renders)
		}
		postRan := false
		hc2.win.pipeline.enqueuePostEvent(func() { postRan = true })
		hc2.win.flushPostEventsIfSafe()
		if postRan || !hc2.win.pipeline.lifecycle.hasPostEvents() {
			t.Fatal("W2.flushPostEventsIfSafe() must skip while W1.producingFrame is true")
		}
		hc1.win.pipeline.producingFrame = false

		// 3b. W1.timers.draining == true directly without inOnError/inPostHook hits hasAnyWindowEngineBusy() in isInNonSettleableContext.
		hc1.win.timers.draining = true
		if !hc2.isInNonSettleableContext() {
			t.Fatal("W2 isInNonSettleableContext() must be true while W1.timers.draining is true")
		}
		if err := hc2.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("W2.VerifyIncremental() while W1.timers.draining = %v, want errVerifyIncrementalPendingWork", err)
		}
		hc1.win.timers.draining = false

		hc2.Settle()
		if ptrCount != 1 || !postRan {
			t.Fatalf("W2 Settle after releasing W1 busy state: ptr=%d postRan=%v, want 1/true", ptrCount, postRan)
		}
		assertClockOracleClean(t, hc1)
		assertClockOracleClean(t, hc2)
	})
}

// #24: TestTimerMetaIsolation512SaturationAndDrainingPhase verifies:
//   - 550 internalTimerAnimSettle saturation: Turn 1 runs 512 (reports errTimerLimitExceeded,
//     38 deferred into pendingAnimSettles), settleAfterTimerLimit 0-frame spin, Turn 2 runs
//     38 under phaseDraining + draining==true sharing remaining 474 budget;
//   - all 3 off-heap pendingAnimSettles lifecycle exits: cancelInternalTimer (silent skip, no fn(nil)),
//     cancelInternalByOwner (collects fn(nil) and skips), and closeAll (collects all fn(nil) & resets head=0);
//   - Advance(100ms) executes remaining 38 at t0 before future t0+50ms timers;
//   - dedicatedWakesRun runs at most once per turn without consuming internal budget;
//   - fn(nil) strict isolation (internalTimerMotion cancels silently without fn(nil));
//   - wakeOtherWindowsWithPendingSideEffectsSafe, input_queue deferred checks, suppressTimers,
//     and mid-drain panic cursor compaction.
func TestTimerMetaIsolation512SaturationAndDrainingPhase(t *testing.T) {
	t.Parallel()

	t.Run("550_saturation_512_then_38_chronological_advance_and_draining_phase", func(t *testing.T) {
		t.Parallel()
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(60).Height(30).Build()),
		})
		defer hc.Close()
		w := hc.win
		t0 := hc.pipeline().now

		const total = 550
		var ranAtT0, ranInTurn2 int
		var sawDraining, sawPhaseDraining bool
		var futureOrder []string

		for i := range total {
			key := uint64(1000 + i)
			w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, key, t0, 0, 0, func(win *Window) {
				if win == nil {
					return
				}
				if win.timers.draining {
					sawDraining = true
				}
				if win.app.phase == phaseDraining {
					sawPhaseDraining = true
				}
				if ranAtT0 < maxInternalTimersPerTurn {
					ranAtT0++
				} else {
					ranInTurn2++
					futureOrder = append(futureOrder, "deferred")
				}
			})
		}
		// Schedule a future timer at t0+50ms: must run strictly AFTER the remaining 38 deferred settles!
		w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, 99999, t0.Add(50*time.Millisecond), 0, 0, func(win *Window) {
			if win != nil {
				futureOrder = append(futureOrder, "future50ms")
			}
		})

		// Turn 1 via single manual drain with Turn budget (512): executes 512, defers 38 into pendingAnimSettles.
		budgets := defaultTurnTimerBudgets()
		hitMask, _ := hc.pipeline().runFrameWithTimerBudget(&budgets, false)
		if hitMask&timerLimitInternal == 0 {
			t.Fatalf("Turn 1 hitMask = %#x, want timerLimitInternal", hitMask)
		}
		if ranAtT0 != maxInternalTimersPerTurn {
			t.Fatalf("Turn 1 ran %d settles, want %d", ranAtT0, maxInternalTimersPerTurn)
		}
		pendingCount := len(w.timers.pendingAnimSettles) - w.timers.pendingSettlesHead
		if pendingCount != total-maxInternalTimersPerTurn {
			t.Fatalf("deferred pendingAnimSettles = %d, want %d", pendingCount, total-maxInternalTimersPerTurn)
		}
		if !w.hasPendingDeferredTimerWork() || !w.hasDueOrPendingTimerWork() {
			t.Fatal("expected hasPendingDeferredTimerWork() && hasDueOrPendingTimerWork() == true")
		}
		// ErrTimerLimitExceeded reported once.
		foundLimitErr := false
		for _, err := range hc.Errors() {
			if errors.Is(err, errTimerLimitExceeded) {
				foundLimitErr = true
			}
		}
		if !foundLimitErr {
			t.Fatalf("expected errTimerLimitExceeded in Errors(), got %v", hc.Errors())
		}

		// Dedicated motion wake runs once per turn without consuming internal budget.
		motionRan := 0
		w.timers.pendingMotionWake = func(*Window) { motionRan++ }

		// Advance(100ms): Turn 2 drains remaining 38 deferred settles FIRST (at t0 under phaseDraining),
		// sharing the remaining 474 budget, then runs future50ms at t0+50ms!
		hc.Advance(100 * time.Millisecond)
		if motionRan != 1 {
			t.Fatalf("pendingMotionWake ran %d times, want 1", motionRan)
		}
		if ranInTurn2 != total-maxInternalTimersPerTurn {
			t.Fatalf("Turn 2 ran %d deferred settles, want %d", ranInTurn2, total-maxInternalTimersPerTurn)
		}
		if !sawDraining || !sawPhaseDraining {
			t.Fatalf("expected draining==true (%v) and phaseDraining (%v) during deferred drain", sawDraining, sawPhaseDraining)
		}
		if len(futureOrder) != 39 || futureOrder[38] != "future50ms" {
			t.Fatalf("chronological order violated: len=%d last=%q", len(futureOrder), futureOrder[len(futureOrder)-1])
		}
		assertClockOracleClean(t, hc)
	})

	t.Run("off_heap_pendingAnimSettles_three_exits_and_fn_nil_isolation", func(t *testing.T) {
		t.Parallel()
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(60).Height(30).Build()),
		})
		defer hc.Close()
		w := hc.win
		t0 := hc.pipeline().now

		// Schedule 520 anim settles (owners 10, 20, 30) plus 1 internalTimerMotion that must NOT get fn(nil).
		motionNilCalls := 0
		w.timers.scheduleInternalTimerWithMeta(w, internalTimerMotion, 7777, t0.Add(time.Second), 0, 0, func(win *Window) {
			if win == nil {
				motionNilCalls++
			}
		})
		var cancelByKeyNil, cancelByOwnerNil, closeAllNil int
		const total = 520
		for i := range total {
			key := uint64(2000 + i)
			var owner NodeID = 30
			if i == total-1 {
				owner = 10 // will be cancelled via cancelInternalTimer (must NOT call fn(nil))
			} else if i >= total-4 {
				owner = 20 // will be cancelled via cancelInternalByOwner (MUST call fn(nil))
			}
			localOwner := owner
			w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, key, t0, owner, 0, func(win *Window) {
				if win != nil {
					return
				}
				switch localOwner {
				case 10:
					cancelByKeyNil++
				case 20:
					cancelByOwnerNil++
				case 30:
					closeAllNil++
				}
			})
		}
		budgets := defaultTurnTimerBudgets()
		_, _ = hc.pipeline().runFrameWithTimerBudget(&budgets, false)
		// 8 entries overflowed into pendingAnimSettles: 1 for owner=10, 3 for owner=20, 4 for owner=30.
		if rem := len(w.timers.pendingAnimSettles) - w.timers.pendingSettlesHead; rem != 8 {
			t.Fatalf("expected 8 off-heap pendingAnimSettles, got %d", rem)
		}

		// Exit 1: cancelInternalTimer on off-heap settle (key=2000+519, owner=10) returns true, NO fn(nil).
		if !w.timers.cancelInternalTimer(internalTimerAnimSettle, 2000+total-1) {
			t.Fatal("cancelInternalTimer must hit off-heap pendingAnimSettles")
		}
		if cancelByKeyNil != 0 {
			t.Fatalf("cancelInternalTimer must NOT invoke fn(nil), got %d", cancelByKeyNil)
		}

		// Exit 2: cancelInternalByOwner(20) cancels all 3 off-heap settles AND invokes fn(nil) 3 times.
		w.timers.cancelInternalByOwner(20)
		if cancelByOwnerNil != 3 {
			t.Fatalf("cancelInternalByOwner off-heap fn(nil) count = %d, want 3", cancelByOwnerNil)
		}

		// Cancel internalTimerMotion silently -> 0 fn(nil).
		w.timers.cancelInternalTimer(internalTimerMotion, 7777)
		if motionNilCalls != 0 {
			t.Fatalf("internalTimerMotion received fn(nil) %d times, want 0", motionNilCalls)
		}

		// Exit 3: closeAll cancels remaining 4 off-heap settles, invokes fn(nil) 4 times, resets head=0.
		w.timers.closeAll()
		if closeAllNil != 4 {
			t.Fatalf("closeAll off-heap fn(nil) count = %d, want 4", closeAllNil)
		}
		if len(w.timers.pendingAnimSettles) != 0 || w.timers.pendingSettlesHead != 0 || w.timers.pendingMotionWake != nil {
			t.Fatalf("closeAll left dirty deferred queue: len=%d head=%d", len(w.timers.pendingAnimSettles), w.timers.pendingSettlesHead)
		}
	})

	t.Run("mid_drain_panic_cursor_compaction_and_suppressTimers", func(t *testing.T) {
		t.Parallel()
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div().Style(NewStyle().Width(60).Height(30).Build()),
		})
		defer hc.Close()
		w := hc.win
		t0 := hc.pipeline().now

		ranAfterPanic := 0
		w.timers.pendingAnimSettles = append(w.timers.pendingAnimSettles,
			internalTimerEntry{kind: internalTimerAnimSettle, key: 1, fn: func(*Window) { panic("boom in deferred settle") }},
			internalTimerEntry{kind: internalTimerAnimSettle, key: 2, fn: func(*Window) { ranAfterPanic++ }},
		)
		// suppressTimers=true skips deferred timer drain in runFrameWithTimerBudget.
		bSup := defaultTurnTimerBudgets()
		_, _ = hc.pipeline().runFrameWithTimerBudget(&bSup, true)
		if ranAfterPanic != 0 || len(w.timers.pendingAnimSettles) != 2 {
			t.Fatal("suppressTimers=true must not drain pendingAnimSettles")
		}

		// Draining entry 0 panics; cursor must advance past entry 0 so entry 1 drains cleanly next turn.
		b1 := defaultTurnTimerBudgets()
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			w.drainPendingDeferredTimerWork(t0, &b1)
		}()
		if !panicked {
			t.Fatal("expected panic from entry 0")
		}
		b2 := defaultTurnTimerBudgets()
		w.drainPendingDeferredTimerWork(t0, &b2)
		if ranAfterPanic != 1 {
			t.Fatalf("entry 1 after panic ran %d times, want 1", ranAfterPanic)
		}
		if len(w.timers.pendingAnimSettles) != 0 || w.timers.pendingSettlesHead != 0 {
			t.Fatalf("expected compacted empty queue after drain: len=%d head=%d", len(w.timers.pendingAnimSettles), w.timers.pendingSettlesHead)
		}
	})
}

func TestHiddenWallClockPendingAnimSettlesRearmsWallTimer(t *testing.T) {
	t.Parallel()

	for _, withFutureUserTimer := range []bool{false, true} {
		name := "empty_heap"
		if withFutureUserTimer {
			name = "far_future_user_timer"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
				ManualClock:          false,
				Root:                 Div().Style(NewStyle().Width(60).Height(30).Build()),
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			w := hc.win
			w.hide()
			paintsBefore := hc.Counters().Paints

			if withFutureUserTimer {
				w.pipeline.tree.baseCx().After(10*time.Second, func(*Cx) {})
			}

			const total = 550
			var ran atomic.Int32
			dueAt := time.Now()
			for i := range total {
				key := uint64(2000 + i)
				w.timers.scheduleInternalTimerWithMeta(w, internalTimerAnimSettle, key, dueAt, 0, 0, func(win *Window) {
					if win != nil {
						ran.Add(1)
					}
				})
			}

			// Drain ONLY posted wall-timer callbacks via extWakeCh (never pump frames).
			deadline := time.After(3 * time.Second)
			for ran.Load() < total {
				hc.win.drainAppWork()
				if ran.Load() >= total {
					break
				}
				select {
				case <-hc.app.extWakeCh:
				case <-deadline:
					t.Fatalf("%s: timed out draining hidden pendingAnimSettles: ran=%d/%d pending=%d",
						name, ran.Load(), total, len(w.timers.pendingAnimSettles)-w.timers.pendingSettlesHead)
				}
			}
			if hc.Counters().Paints != paintsBefore {
				t.Fatalf("%s: hidden window unexpectedly painted: %d -> %d", name, paintsBefore, hc.Counters().Paints)
			}
			if withFutureUserTimer && len(w.timers.entries) != 1 {
				t.Fatalf("%s: far-future user timer count = %d, want 1", name, len(w.timers.entries))
			}
		})
	}
}

func TestPendingAnimSettlesBudgetExhaustionRecoversEdgeScrollAndScrollbar(t *testing.T) {
	t.Parallel()
	longText := "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n"

	setup := func(t *testing.T) (*headlessCore, *ScrollController, *ScrollController, *ScrollController) {
		t.Helper()
		ctrl1 := NewScrollController()
		ctrl2 := NewScrollController()
		edCtrl := NewScrollController()
		st := NewTextFieldState(longText)
		hc := newClockTestHeadless(t, corebridge.HeadlessConfig{
			ManualClock: true,
			Width:       260,
			Height:      260,
			Root: Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl1,
					Child:      Div().Style(NewStyle().Width(80).Height(300).Build()),
				}).Style(NewStyle().Width(80).Height(60).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl2,
					Child:      Div().Style(NewStyle().Width(80).Height(300).Build()),
				}).Style(NewStyle().Width(80).Height(60).Build()),
				EditableText(EditableTextSpec{
					State:            st,
					LineLimits:       MultiLine(3, 4),
					ScrollController: edCtrl,
				}).ID("ed_budget").Style(NewStyle().Width(160).Height(70).Padding(4).Build()),
			),
		})
		hc.app.setScrollbarAutoHide(true)
		hc.Frame()
		// Advance 200ms and flash ctrl2 so ctrl1's idle deadline is 200ms earlier than ctrl2's.
		hc.Advance(200 * time.Millisecond)
		hc.Run(func(any) { ctrl2.FlashScrollbars(hc.win.pipeline.tree.baseCx()) })
		hc.Frame()
		// Advance to 16ms before ctrl1's scrollbar idle deadline so BOTH internalTimerScrollbar
		// and internalTimerEdgeScroll become due at the exact same timestamp.
		hc.Advance(scrollbarIdleDelay - 200*time.Millisecond - editableEdgeScrollInterval)

		// Start active editable drag past bottom edge so internalTimerEdgeScroll is armed at dueAt.
		edID, _ := hc.win.pipeline.tree.lookupByID("ed_budget")
		edNode := hc.win.pipeline.tree.arena.resolve(edID)
		eb := edNode.bounds
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: eb.X + 12, Y: eb.Y + 12},
		})
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerMove,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: eb.X + 12, Y: eb.Y + eb.Height + 30},
		})
		if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("precondition failed: expected internalTimerEdgeScroll armed")
		}
		hc.Settle()
		return hc, ctrl1, ctrl2, edCtrl
	}

	t.Run("runFrameWithTimerBudget_recovers_both", func(t *testing.T) {
		t.Parallel()
		hc, ctrl1, ctrl2, edCtrl := setup(t)
		defer hc.Close()
		w := hc.win
		var errCount int
		hc.app.OnError(func(err error) {
			if errors.Is(err, errTimerLimitExceeded) {
				errCount++
			}
		})

		dueAt := hc.pipeline().now.Add(editableEdgeScrollInterval)
		for i := range maxInternalTimersPerTurn + 8 {
			w.timers.pendingAnimSettles = append(w.timers.pendingAnimSettles, internalTimerEntry{
				kind: internalTimerAnimSettle,
				key:  uint64(5000 + i),
				at:   dueAt,
				fn:   func(*Window) {},
			})
		}
		hc.pipeline().now = dueAt
		budgets := defaultTurnTimerBudgets()
		hitMask, _ := hc.pipeline().runFrameWithTimerBudget(&budgets, false)
		if hitMask&timerLimitInternal == 0 || errCount == 0 {
			t.Fatalf("expected timerLimitInternal from pendingAnimSettles exhaustion, hitMask=%v errCount=%d", hitMask, errCount)
		}
		n1 := hc.liveTree().arena.resolve(ctrl1.NodeID())
		if n1.dirty&dirtyPaint == 0 {
			t.Fatal("expected ctrl1 marked dirtyPaint by Window.discardDueByMask -> recoverScrollbarIdleTimer")
		}
		nextScrollAt, okScroll := w.timers.hasScrollbarIdleTimerAt()
		if !okScroll || !nextScrollAt.After(dueAt) {
			t.Fatalf("expected ctrl2 future scrollbar deadline preserved: ok=%v nextAt=%v dueAt=%v", okScroll, nextScrollAt, dueAt)
		}
		if !w.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected internalTimerEdgeScroll re-armed by Window.discardDueByMask")
		}
		// Drain remaining 8 pending settles + advance 32ms: edge scroll must still tick and scroll!
		hc.Advance(32 * time.Millisecond)
		if edCtrl.Info().Offset.Y <= 0 {
			t.Fatalf("recovered edge scroll failed to scroll after pendingAnimSettles exhaustion: %+v", edCtrl.Info())
		}
		if sc1 := n1.scrollCold(); sc1 == nil || sc1.scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut {
			t.Fatalf("recovered ctrl1 failed to transition to FadeOut: %+v", sc1)
		}
		if sc2 := hc.liveTree().arena.resolve(ctrl2.NodeID()).scrollCold(); sc2 == nil || sc2.scrollbar[scrollbarVertical].phase != scrollbarPhaseVisible {
			t.Fatalf("expected ctrl2 still visible before its +200ms deadline, got %+v", sc2)
		}
	})

	t.Run("advance_settleAfterTimerLimit_recovers_both", func(t *testing.T) {
		t.Parallel()
		hc, ctrl1, ctrl2, edCtrl := setup(t)
		defer hc.Close()
		w := hc.win
		dueDelta := editableEdgeScrollInterval
		dueAt := hc.pipeline().now.Add(dueDelta)
		for i := range maxInternalTimersPerTurn + 8 {
			w.timers.pendingAnimSettles = append(w.timers.pendingAnimSettles, internalTimerEntry{
				kind: internalTimerAnimSettle,
				key:  uint64(6000 + i),
				at:   dueAt,
				fn:   func(*Window) {},
			})
		}
		// Advance hits pendingAnimSettles budget limit, triggers lifecycle.go discardDueByMask AND
		// headless.go settleAfterTimerLimit (both discardDueByMask call sites) without stalling!
		hc.Advance(dueDelta)
		n1 := hc.liveTree().arena.resolve(ctrl1.NodeID())
		if sc1 := n1.scrollCold(); sc1 == nil || sc1.scrollbar[scrollbarVertical].phase != scrollbarPhaseFadeOut {
			t.Fatalf("expected ctrl1 recovered and settled into FadeOut via settleAfterTimerLimit, got %+v", sc1)
		}
		nextScrollAt, okScroll := w.timers.hasScrollbarIdleTimerAt()
		if !okScroll || !nextScrollAt.After(dueAt) {
			t.Fatalf("expected ctrl2 future scrollbar deadline preserved after settleAfterTimerLimit: ok=%v nextAt=%v", okScroll, nextScrollAt)
		}
		if !w.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
			t.Fatal("expected internalTimerEdgeScroll preserved across settleAfterTimerLimit")
		}
		hc.Advance(32 * time.Millisecond)
		if edCtrl.Info().Offset.Y <= 0 {
			t.Fatalf("edge scroll stalled after settleAfterTimerLimit: %+v", edCtrl.Info())
		}
		hc.Advance(LightTheme().DurationSlow + 250*time.Millisecond)
		if sc2 := hc.liveTree().arena.resolve(ctrl2.NodeID()).scrollCold(); sc2 == nil || sc2.scrollbar[scrollbarVertical].phase == scrollbarPhaseVisible {
			t.Fatalf("ctrl2 scrollbar stalled instead of auto-hiding: %+v", sc2)
		}
	})
}
