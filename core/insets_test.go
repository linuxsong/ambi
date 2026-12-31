package core

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestWindowInsetsCombinedSemantics(t *testing.T) {
	negZero := float32(math.Copysign(0, -1))
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	dirty := EdgeInsets{Top: negZero, Right: -5, Bottom: nan, Left: inf}
	if !dirty.IsZero() {
		t.Fatalf("dirty EdgeInsets should sanitize to zero, got %+v", sanitizeEdgeInsets(dirty))
	}
	clean := sanitizeEdgeInsets(dirty)
	if math.Signbit(float64(clean.Top)) {
		t.Fatal("negative zero must normalize to +0.0")
	}
	if (EdgeInsets{Top: 1}).IsZero() {
		t.Fatal("non-zero EdgeInsets.IsZero must be false")
	}

	in := WindowInsets{
		SafeArea: EdgeInsets{Top: 44, Right: 12, Bottom: 34, Left: negInf},
		Keyboard: EdgeInsets{Top: 10, Right: 20, Bottom: 260, Left: -3},
	}
	// Combined() MUST be edge-wise Max(SafeArea, Keyboard), NEVER sum!
	got := in.Combined()
	want := EdgeInsets{Top: 44, Right: 20, Bottom: 260, Left: 0}
	if got != want {
		t.Fatalf("WindowInsets.Combined() = %+v, want %+v", got, want)
	}
}

func TestWindowInsetsSanitizeReadOnlyCxZeroRelayoutAndOracle(t *testing.T) {
	t.Run("keyboard_change_zero_relayout_for_safearea_only_node", func(t *testing.T) {
		var sawSafe EdgeInsets
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			sawSafe = cx.SafeAreaInsets()
			return Div().Style(NewStyle().Width(100).Height(80).Build())
		}), 200, 120)
		defer hc.Close()

		hc.win.applyWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 24, Bottom: 16},
		})
		hc.Frame()
		if sawSafe != (EdgeInsets{Top: 24, Bottom: 16}) {
			t.Fatalf("sawSafe = %+v, want {Top:24 Bottom:16}", sawSafe)
		}

		// Mutating Keyboard ONLY must produce 0 Renders, 0 Layouts, 0 Paints for SafeArea-only tree!
		before := hc.Counters()
		hc.win.applyWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 24, Bottom: 16},
			Keyboard: EdgeInsets{Bottom: 280},
		})
		hc.Frame()
		after := hc.Counters()
		if after.Renders != before.Renders || after.Layouts != before.Layouts || after.Paints != before.Paints {
			t.Fatalf("Keyboard-only update triggered work on SafeArea-only tree: before=%+v after=%+v", before, after)
		}
		if hc.win.Insets().Keyboard != (EdgeInsets{Bottom: 280}) {
			t.Fatalf("Window.Insets().Keyboard = %+v, want {Bottom:280}", hc.win.Insets().Keyboard)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after keyboard update: %v", err)
		}
	})

	t.Run("with_safe_area_override_dynamic_toggle_and_oracle", func(t *testing.T) {
		overrideMode := NewState(0) // 0=window, 1=explicit non-zero, 2=explicit zero, 3=empty child
		var gotSafe, gotWinSafe, gotKB EdgeInsets
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			reader := Func(func(rcx *Cx) Element {
				gotSafe = rcx.SafeAreaInsets()
				wi := rcx.WindowInsets()
				gotWinSafe = wi.SafeArea
				gotKB = wi.Keyboard
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			})
			switch overrideMode.Get(cx) {
			case 1:
				return WithSafeAreaInsets(EdgeInsets{Top: 88, Left: -4}, reader)
			case 2:
				// Explicit zero overrides non-zero window SafeArea.
				return WithSafeAreaInsets(EdgeInsets{}, reader)
			case 3:
				return Column(WithSafeAreaInsets(EdgeInsets{Top: 10}, nil), reader)
			default:
				return reader
			}
		}), 200, 120)
		defer hc.Close()

		hc.win.applyWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 20, Bottom: 10},
			Keyboard: EdgeInsets{Bottom: 200},
		})
		hc.Frame()
		if gotSafe != (EdgeInsets{Top: 20, Bottom: 10}) || gotWinSafe != gotSafe || gotKB != (EdgeInsets{Bottom: 200}) {
			t.Fatalf("mode 0: safe=%+v winSafe=%+v kb=%+v", gotSafe, gotWinSafe, gotKB)
		}

		// Dynamic insert of WithSafeAreaInsets shadows window default via defaultEnvDeps.
		overrideMode.Set(1)
		hc.Frame()
		if gotSafe != (EdgeInsets{Top: 88}) || gotWinSafe != gotSafe || gotKB != (EdgeInsets{Bottom: 200}) {
			t.Fatalf("mode 1: safe=%+v winSafe=%+v kb=%+v", gotSafe, gotWinSafe, gotKB)
		}
		// While shadowed by WithSafeAreaInsets, window SafeArea mutation must NOT re-render reader.
		before := hc.Counters()
		hc.win.applyWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 55},
			Keyboard: EdgeInsets{Bottom: 200},
		})
		hc.Frame()
		after := hc.Counters()
		if after.Renders != before.Renders {
			t.Fatalf("shadowed SafeArea node re-rendered on window SafeArea change: %d -> %d", before.Renders, after.Renders)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental mode 1: %v", err)
		}

		// Update WithSafeAreaInsets to explicit zero (exercises edgeInsetsEnvEqual).
		overrideMode.Set(2)
		hc.Frame()
		if gotSafe != (EdgeInsets{}) || gotWinSafe != (EdgeInsets{}) {
			t.Fatalf("mode 2 explicit zero override: safe=%+v winSafe=%+v", gotSafe, gotWinSafe)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental mode 2: %v", err)
		}

		// Empty child fast-path + fallback to window SafeArea.
		overrideMode.Set(3)
		hc.Frame()
		if gotSafe != (EdgeInsets{Top: 55}) {
			t.Fatalf("mode 3: safe=%+v, want {Top:55}", gotSafe)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental mode 3: %v", err)
		}
	})

	t.Run("read_only_cx_zero_side_effects_and_read_sources", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		// 1. Nil Cx and zero-value Cx return zero safely.
		var nilCx *Cx
		if nilCx.SafeAreaInsets() != (EdgeInsets{}) || nilCx.KeyboardInsets() != (EdgeInsets{}) || nilCx.WindowInsets() != (WindowInsets{}) {
			t.Fatal("nil Cx insets must be zero")
		}
		if nilCx.hasEnvScopeNoTrack(safeAreaEnvKey.id) {
			t.Fatal("nil Cx hasEnvScopeNoTrack must be false")
		}
		nilCx.recordDefaultEnvDep(safeAreaEnvKey.id)

		zeroCx := &Cx{}
		if zeroCx.SafeAreaInsets() != (EdgeInsets{}) || zeroCx.KeyboardInsets() != (EdgeInsets{}) {
			t.Fatal("zero Cx insets must be zero")
		}

		// 2. Windowless Cx with defaultEnvDeps + readTarget: reading SafeAreaInsets writes ZERO
		//    to defaultEnvDeps and ZERO to readTarget.readScope!
		rec := &readRecorder{}
		envMap := make(map[uint32]*sourceCore)
		winlessCx := &Cx{
			app:            app,
			readTarget:     rec,
			defaultEnvDeps: envMap,
		}
		if got := winlessCx.SafeAreaInsets(); got != (EdgeInsets{}) {
			t.Fatalf("winless Cx SafeAreaInsets = %+v, want zero", got)
		}
		if len(envMap) != 0 || rec.readScope || len(rec.reads) != 0 {
			t.Fatalf("winless Cx read mutated tracking: envMap=%d readScope=%v reads=%d", len(envMap), rec.readScope, len(rec.reads))
		}

		// 3. Closed-window Cx (EVEN when wrapped in explicit WithSafeAreaInsets):
		//    returns zero with ZERO readScope / recordRead / defaultEnvDeps mutations!
		hcClosed := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		hcClosed.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 30}, Keyboard: EdgeInsets{Bottom: 100}})
		hcClosed.Close()

		rec2 := &readRecorder{}
		envMap2 := make(map[uint32]*sourceCore)
		closedCx := &Cx{
			app:            app,
			win:            hcClosed.win,
			readTarget:     rec2,
			defaultEnvDeps: envMap2,
			env:            &envScope{keyID: safeAreaEnvKey.id, val: EdgeInsets{Top: 99}, dep: &sourceCore{ownerApp: app}},
		}
		if got := closedCx.SafeAreaInsets(); got != (EdgeInsets{}) {
			t.Fatalf("closed window Cx SafeAreaInsets = %+v, want zero even under explicit scope", got)
		}
		if got := closedCx.KeyboardInsets(); got != (EdgeInsets{}) {
			t.Fatalf("closed window Cx KeyboardInsets = %+v, want zero", got)
		}
		if len(envMap2) != 0 || rec2.readScope || len(rec2.reads) != 0 {
			t.Fatalf("closed window Cx mutated tracking: envMap=%d readScope=%v reads=%d", len(envMap2), rec2.readScope, len(rec2.reads))
		}

		// 4. phaseDisposing / phaseMutatingInPlace Fail-Fast on Cx.SafeAreaInsets.
		for _, ph := range []framePhase{phaseDisposing, phaseMutatingInPlace} {
			var pv any
			app.phase = ph
			func() {
				defer func() { pv = recover() }()
				_ = winlessCx.SafeAreaInsets()
			}()
			app.phase = phaseIdle
			if lpe, ok := pv.(lifecyclePhaseError); !ok || lpe.phase != ph.String() {
				t.Fatalf("phase %v expected lifecyclePhaseError, got %#v", ph, pv)
			}
		}

		// 5. ReadSource[T] in NewComputed and PaintBindings (exercises isNilSource, isStableSource, readSource, Get, Peek).
		hcLive := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		defer hcLive.Close()
		w := hcLive.win
		w.applyWindowInsets(WindowInsets{
			SafeArea: EdgeInsets{Top: 12},
			Keyboard: EdgeInsets{Bottom: 240},
		})
		safeSrc := w.SafeAreaInsetsSource()
		kbSrc := w.KeyboardInsetsSource()
		winSrc := w.WindowInsetsSource()
		if safeSrc.isNilSource() || kbSrc.isNilSource() || winSrc.isNilSource() {
			t.Fatal("insets ReadSources must report isNilSource()==false")
		}
		if ss, ok := safeSrc.(stableSourceIdentity); !ok {
			t.Fatal("SafeAreaInsetsSource must implement stableSourceIdentity")
		} else {
			ss.isStableSource()
		}
		if ws, ok := winSrc.(stableSourceIdentity); !ok {
			t.Fatal("WindowInsetsSource must implement stableSourceIdentity")
		} else {
			ws.isStableSource()
		}
		// Exercise shared readEnvironment -> recordDefaultEnvDep path.
		testEnvKey := NewEnvironmentKey(42)
		if got := ReadEnvironment(winlessCx, testEnvKey); got != 42 {
			t.Fatalf("ReadEnvironment default = %d, want 42", got)
		}
		if safeSrc.Peek() != (EdgeInsets{Top: 12}) || kbSrc.Peek() != (EdgeInsets{Bottom: 240}) ||
			winSrc.Peek() != (WindowInsets{SafeArea: EdgeInsets{Top: 12}, Keyboard: EdgeInsets{Bottom: 240}}) {
			t.Fatalf("Peek mismatch: safe=%+v kb=%+v win=%+v", safeSrc.Peek(), kbSrc.Peek(), winSrc.Peek())
		}
		compSum := NewComputed(func(rc ReadContext) float32 {
			wi := winSrc.Get(rc)
			return safeSrc.Get(rc).Top + kbSrc.Get(rc).Bottom + wi.Combined().Bottom
		})
		if got := compSum.Peek(); got != 12+240+240 {
			t.Fatalf("Computed from ReadSources = %v, want 492", got)
		}
		// PaintBindings consuming ReadSource via FrameClock (readSource).
		paintOpacity := NewComputed(func(rc ReadContext) float32 {
			if safeSrc.Get(rc).Top > 0 {
				return 0.5
			}
			return 1
		})
		hcPaint := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()).Paint(PaintBindings{
				Opacity: paintOpacity,
			}),
		})
		defer hcPaint.Close()
		// Exercise readSource(fc) directly on both wrapper types via paintReadCtx.
		prc := &paintReadCtx{app: app}
		if safeSrc.readSource(prc) != (EdgeInsets{Top: 12}) {
			t.Fatal("windowEdgeInsetsSource.readSource mismatch")
		}
		if winSrc.readSource(prc) != (WindowInsets{SafeArea: EdgeInsets{Top: 12}, Keyboard: EdgeInsets{Bottom: 240}}) {
			t.Fatal("combinedWindowInsetsSource.readSource mismatch")
		}
		// Verify nil *Window sources return safe zero values.
		var nilWin *Window
		if nilWin.Insets() != (WindowInsets{}) ||
			nilWin.SafeAreaInsetsSource().Peek() != (EdgeInsets{}) ||
			nilWin.KeyboardInsetsSource().Peek() != (EdgeInsets{}) ||
			nilWin.WindowInsetsSource().Peek() != (WindowInsets{}) ||
			nilWin.SafeAreaInsetsSource().Get(nil) != (EdgeInsets{}) ||
			nilWin.WindowInsetsSource().Get(nil) != (WindowInsets{}) {
			t.Fatal("nil Window insets / ReadSource must return zero")
		}
	})
}

func TestReadSourceClosedWindowOrderAndNoSubscribe(t *testing.T) {
	app1 := NewApp()
	defer app1.closeApp()
	app2 := NewApp()
	defer app2.closeApp()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app1, Width: 100, Height: 80,
		Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
	})
	w := hc.win
	w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 40}, Keyboard: EdgeInsets{Bottom: 120}})
	safeSrc := w.SafeAreaInsetsSource()
	kbSrc := w.KeyboardInsetsSource()
	winSrc := w.WindowInsetsSource()
	hc.Close()

	// Closed sources acquired AFTER close also do not allocate env and return zero.
	afterSafe := w.SafeAreaInsetsSource()
	afterKB := w.KeyboardInsetsSource()
	afterWin := w.WindowInsetsSource()

	// 1. Live same-App Cx reads closed source -> returns zero and registers 0 subscriptions on dead State!
	hcLive := newHeadlessCore(corebridge.HeadlessConfig{
		App: app1, Width: 100, Height: 80,
		Root: Func(func(cx *Cx) Element {
			if safeSrc.Get(cx) != (EdgeInsets{}) || kbSrc.Get(cx) != (EdgeInsets{}) || winSrc.Get(cx) != (WindowInsets{}) ||
				afterSafe.Get(cx) != (EdgeInsets{}) || afterKB.Get(cx) != (EdgeInsets{}) || afterWin.Get(cx) != (WindowInsets{}) {
				t.Error("closed window ReadSource.Get(cx) must return zero")
			}
			return Div().Style(NewStyle().Width(100).Height(80).Build())
		}),
	})
	defer hcLive.Close()
	if w.envSafeHasSubscribers() || w.envKBHasSubscribers() {
		t.Fatal("closed window ReadSource must NOT register new subscriptions")
	}
	if safeSrc.Get(nil) != (EdgeInsets{}) || winSrc.Get(nil) != (WindowInsets{}) ||
		safeSrc.Peek() != (EdgeInsets{}) || winSrc.Peek() != (WindowInsets{}) {
		t.Fatal("closed window ReadSource Get(nil)/Peek must return zero")
	}
	// VerifyReadOnly context on same App returns zero cleanly.
	vrcSame := &verifyReadContext{app: app1}
	if safeSrc.Get(vrcSame) != (EdgeInsets{}) || winSrc.Get(vrcSame) != (WindowInsets{}) {
		t.Fatal("closed window ReadSource Get(same-app vrc) must return zero")
	}

	// 2. Cross-App Cx and cross-App verifyReadContext MUST fail-fast BEFORE returning closed zero!
	otherCx := &Cx{app: app2}
	for _, fn := range []func(){
		func() { _ = safeSrc.Get(otherCx) },
		func() { _ = winSrc.Get(otherCx) },
		func() { _ = safeSrc.Get(&verifyReadContext{app: app2}) },
		func() { _ = winSrc.Get(&verifyReadContext{app: app2}) },
	} {
		var pv any
		func() { defer func() { pv = recover() }(); fn() }()
		if lpe, ok := pv.(lifecyclePhaseError); !ok || lpe.phase != "cross-app access" {
			t.Fatalf("expected cross-app access panic on closed ReadSource, got %#v", pv)
		}
	}
}

func TestApplyInsetsRaceFreeGuardsMultiWinAndDrainCloseGuard(t *testing.T) {
	t.Run("guards_phase_thread_race_and_nil_closed_noop", func(t *testing.T) {
		var nilW *Window
		nilW.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 10}})

		app := NewApp()
		defer app.closeApp()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		w := hc.win

		// VerifyReadOnly, Disposing, MutatingInPlace fail-fast.
		for _, ph := range []framePhase{phaseDisposing, phaseMutatingInPlace} {
			var pv any
			app.phase = ph
			func() {
				defer func() { pv = recover() }()
				w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 5}})
			}()
			app.phase = phaseIdle
			if lpe, ok := pv.(lifecyclePhaseError); !ok || lpe.phase != ph.String() {
				t.Fatalf("applyWindowInsets in %v got %#v", ph, pv)
			}
		}
		var pvRO any
		app.withVerifyReadOnly(nil, func() {
			defer func() { pvRO = recover() }()
			w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 5}})
		})
		if lpe, ok := pvRO.(lifecyclePhaseError); !ok || lpe.phase != phaseVerifyReadOnly.String() {
			t.Fatalf("applyWindowInsets in VerifyReadOnly got %#v", pvRO)
		}

		// Closed window applyWindowInsets is idempotent no-op.
		hc.Close()
		w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 50}})
		if w.Insets() != (WindowInsets{}) {
			t.Fatalf("closed window accepted insets: %+v", w.Insets())
		}

		// Bare app-less window commitWindowInsets + same-value no-op.
		bare := &Window{}
		bare.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 8}})
		bare.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 8}})
		if bare.Insets().SafeArea != (EdgeInsets{Top: 8}) {
			t.Fatalf("bare window insets = %+v", bare.Insets())
		}
	})

	t.Run("sibling_producing_frame_defer_panic_no_defer_drain_and_readiness_consumers", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var hc1, hc2 *headlessCore
		w2Wakes := 0
		applyToW2InFrame := false
		panicInW1 := false
		tick := NewState(0)

		hc2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		defer hc2.Close()
		hc2.win.setOnNeedsFrame(func() { w2Wakes++ })

		hc1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				if applyToW2InFrame && !IsVerifyReadOnly(cx) {
					hc2.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 33}})
					hc1.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 11}})
				}
				if panicInW1 && !IsVerifyReadOnly(cx) {
					panic("w1-frame-boom")
				}
				return Div().Style(NewStyle().Width(100).Height(80).Build())
			}),
		})
		defer hc1.Close()

		// 1. During W1 producingFrame: applying insets to sibling W2 & self W1 stages pendingInsets
		//    and wakes W2; frame panic does NOT drain pendingInsets in unwind defer!
		applyToW2InFrame = true
		panicInW1 = true
		w2Wakes = 0
		tick.Set(1)
		func() { defer func() { _ = recover() }(); hc1.Frame() }()
		applyToW2InFrame = false
		panicInW1 = false

		if hc1.win.pendingInsets == nil || hc2.win.pendingInsets == nil || w2Wakes == 0 {
			t.Fatalf("expected deferred pendingInsets on both windows & W2 wake: p1=%v p2=%v wakes=%d",
				hc1.win.pendingInsets, hc2.win.pendingInsets, w2Wakes)
		}

		// Verify ALL 4 readiness consumers see pendingInsets via hasPendingWindowSideEffects():
		if !hc2.hasPendingWorkIgnoringTimers() {
			t.Fatal("hasPendingWorkIgnoringTimers must be true when pendingInsets != nil")
		}
		if err := hc2.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental with pendingInsets = %v, want pending work", err)
		}
		w2Wakes = 0
		hc2.win.wakeIfPendingDeferredWork()
		if w2Wakes == 0 {
			t.Fatal("wakeIfPendingDeferredWork must wake on pendingInsets != nil")
		}
		w2Wakes = 0
		hc2.win.wakeIfNeedsNextFrame()
		if w2Wakes == 0 {
			t.Fatal("wakeIfNeedsNextFrame must wake on pendingInsets != nil")
		}

		// Next normal Frame on W2 drains pendingInsets at anchor ①A-1; W1 drains on next Frame.
		hc2.Frame()
		if hc2.win.pendingInsets != nil || hc2.win.Insets().SafeArea != (EdgeInsets{Top: 33}) {
			t.Fatalf("W2 after Frame: pending=%v insets=%+v", hc2.win.pendingInsets, hc2.win.Insets())
		}
		hc1.Frame()
		if hc1.win.pendingInsets != nil || hc1.win.Insets().SafeArea != (EdgeInsets{Top: 11}) {
			t.Fatalf("W1 after Frame: pending=%v insets=%+v", hc1.win.pendingInsets, hc1.win.Insets())
		}

		// Normal frame completing with pendingInsets staged mid-frame drains at anchor ②A!
		applyToW2InFrame = true
		tick.Set(2)
		hc1.Frame()
		applyToW2InFrame = false
		if hc1.win.pendingInsets != nil {
			t.Fatalf("anchor ②A did not drain pendingInsets: %+v", hc1.win.pendingInsets)
		}

		// Anchor ②B on runSyncFrame: stage pendingInsets inside Build of runSyncFrameBody,
		// drained cleanly after runSyncFrameBody returns.
		hcSync := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		defer hcSync.Close()
		hcSync.win.pipeline.tree.rootSub.state = computedDirty
		hcSync.win.pipeline.runSyncFrame(Func(func(cx *Cx) Element {
			if !IsVerifyReadOnly(cx) {
				hcSync.win.applyWindowInsets(WindowInsets{Keyboard: EdgeInsets{Bottom: 150}})
			}
			return Div().Style(NewStyle().Width(100).Height(80).Build())
		}), 100, 80, 1)
		if hcSync.win.pendingInsets != nil || hcSync.win.Insets().Keyboard != (EdgeInsets{Bottom: 150}) {
			t.Fatalf("anchor ②B runSyncFrame failed: pending=%v insets=%+v", hcSync.win.pendingInsets, hcSync.win.Insets())
		}

		// P1-4 regression: immediate applyWindowInsets(B) clears stale pendingInsets(A) left
		// by a prior frame panic so the next Frame keeps B instead of rolling back to A.
		var sawAfterB WindowInsets
		panicStageA := false
		tickB := NewState(0)
		var hcStale *headlessCore
		hcStale = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Func(func(cx *Cx) Element {
				_ = tickB.Get(cx)
				sawAfterB = cx.WindowInsets()
				if panicStageA && !IsVerifyReadOnly(cx) {
					hcStale.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 11}})
					panic("stage-a-boom")
				}
				return Div().Style(NewStyle().Width(100).Height(80).Build())
			}),
		})
		defer hcStale.Close()
		panicStageA = true
		tickB.Set(1)
		func() { defer func() { _ = recover() }(); hcStale.Frame() }()
		panicStageA = false
		if hcStale.win.pendingInsets == nil || hcStale.win.pendingInsets.SafeArea.Top != 11 {
			t.Fatalf("expected stale pendingInsets A={Top:11}, got %+v", hcStale.win.pendingInsets)
		}
		wantB := WindowInsets{SafeArea: EdgeInsets{Top: 42}, Keyboard: EdgeInsets{Bottom: 180}}
		hcStale.win.applyWindowInsets(wantB)
		if hcStale.win.pendingInsets != nil || hcStale.win.Insets() != wantB {
			t.Fatalf("immediate apply B must clear stale pending A: pending=%+v insets=%+v", hcStale.win.pendingInsets, hcStale.win.Insets())
		}
		hcStale.Frame()
		if hcStale.win.pendingInsets != nil || hcStale.win.Insets() != wantB || sawAfterB != wantB {
			t.Fatalf("next Frame after B must preserve B (never revert to A): pending=%+v insets=%+v saw=%+v",
				hcStale.win.pendingInsets, hcStale.win.Insets(), sawAfterB)
		}

		// P1-3 regression: panic inside anchor ②B runSyncFrame drainPendingInsets callback
		// must NOT bypass the unwind defer wake for self and sibling windows.
		appSyncPanic := NewApp()
		defer appSyncPanic.closeApp()
		appSyncPanic.postHook = func() { appSyncPanic.drainPost() }
		hcSyncSib := newHeadlessCore(corebridge.HeadlessConfig{
			App: appSyncPanic, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()),
		})
		defer hcSyncSib.Close()
		syncSibWakes := 0
		hcSyncSib.win.setOnNeedsFrame(func() { syncSibWakes++ })

		hcSyncBoom := newHeadlessCore(corebridge.HeadlessConfig{
			App: appSyncPanic, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		defer hcSyncBoom.Close()
		syncBoomSrc := hcSyncBoom.win.SafeAreaInsetsSource()
		panicSyncWake := false
		syncBoomWakes := 0
		hcSyncBoom.win.setOnNeedsFrame(func() {
			if panicSyncWake {
				syncBoomWakes++
				panic("sync-boom-wake-panic")
			}
		})
		hcSyncEffect := newHeadlessCore(corebridge.HeadlessConfig{
			App: appSyncPanic, Width: 80, Height: 60,
			Root: Mount(func(ic *InitContext) *mountHookComp {
				Effect(ic, func(cx *Cx) func() {
					if syncBoomSrc.Get(cx).Top == 55 {
						sibP := WindowInsets{SafeArea: EdgeInsets{Top: 7}}
						hcSyncSib.win.pendingInsets = &sibP
						hcSyncBoom.win.markCursorDirty()
						panicSyncWake = true
						panic("sync-drain-insets-boom")
					}
					return nil
				})
				return &mountHookComp{}
			}),
		})
		defer hcSyncEffect.Close()
		hcSyncBoom.win.pipeline.tree.rootSub.state = computedDirty
		syncSibWakes = 0
		var syncDrainPV any
		func() {
			defer func() { syncDrainPV = recover() }()
			hcSyncBoom.win.pipeline.runSyncFrame(Func(func(cx *Cx) Element {
				if !IsVerifyReadOnly(cx) {
					hcSyncBoom.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 55}})
					hcSyncBoom.win.markCursorDirty()
				}
				return Div().Style(NewStyle().Width(100).Height(80).Build())
			}), 100, 80, 1)
		}()
		if syncDrainPV != "sync-drain-insets-boom" {
			t.Fatalf("anchor ②B drainPendingInsets panic = %#v, want sync-drain-insets-boom", syncDrainPV)
		}
		if syncSibWakes == 0 {
			t.Fatal("anchor ②B drainPendingInsets panic bypassed defer sibling wake")
		}
		if syncBoomWakes == 0 {
			t.Fatal("anchor ②B drainPendingInsets panic bypassed defer self wake")
		}

		// Bare winless pipeline (p.win == nil) runs runFrameWithTimerBudget & runSyncFrame with 0 nil-deref.
		bareTree := newTreeStore(app)
		barePipe := newFramePipeline(bareTree, nil)
		barePipe.rootEl = Div().Style(NewStyle().Width(50).Height(50).Build())
		barePipe.viewWidth, barePipe.viewHeight, barePipe.viewScale = 50, 50, 1
		barePipe.runFrame()
		barePipe.runSyncFrame(Div().Style(NewStyle().Width(50).Height(50).Build()), 50, 50, 1)
	})

	t.Run("drain_pending_insets_close_guard_at_all_four_anchors", func(t *testing.T) {
		attachCloseOnTopEffect := func(app *App, hc *headlessCore, wantTop float32) *headlessCore {
			src := hc.win.SafeAreaInsetsSource()
			app.postHook = func() { app.drainPost() }
			return newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 80, Height: 60,
				Root: Mount(func(ic *InitContext) *mountHookComp {
					Effect(ic, func(cx *Cx) func() {
						if src.Get(cx).Top == wantTop {
							hc.Close()
						}
						return nil
					})
					return &mountHookComp{}
				}),
			})
		}

		// Anchor ①A-1: Effect via sync postHook closes window during runFrameWithTimerBudget entry drainPendingInsets.
		t.Run("anchor_1A1_close_guard", func(t *testing.T) {
			app := NewApp()
			defer app.closeApp()
			renders := 0
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 100, Height: 80, ManualClock: true,
				Root: Func(func(*Cx) Element {
					renders++
					return Div().Style(NewStyle().Width(100).Height(80).Build())
				}),
			})
			hcObs := attachCloseOnTopEffect(app, hc, 77)
			defer hcObs.Close()

			timerRan := false
			hc.win.pipeline.tree.baseCx().After(0, func(*Cx) { timerRan = true })
			resolveCalls := 0
			unreg, err := (&appBridgeHandle{app: app}).AttachAgentHook(testResolveHook{onResolve: func(w any) {
				if w == hc.win.agentWindow() {
					resolveCalls++
				}
			}})
			if err != nil {
				t.Fatalf("AttachAgentHook: %v", err)
			}
			defer unreg()

			beforeRenders := renders
			pending := WindowInsets{SafeArea: EdgeInsets{Top: 77}}
			hc.win.pendingInsets = &pending
			hc.Frame()
			if !hc.isClosed() || renders != beforeRenders || timerRan || resolveCalls != 0 {
				t.Fatalf("anchor ①A-1 close guard: closed=%v renders=%d->%d timerRan=%v resolves=%d",
					hc.isClosed(), beforeRenders, renders, timerRan, resolveCalls)
			}
		})

		// Anchor ①A-2: Timer callback stages pendingInsets, and sync postHook Effect closes window during post-timer drainPendingInsets.
		t.Run("anchor_1A2_close_guard", func(t *testing.T) {
			app := NewApp()
			defer app.closeApp()
			renders := 0
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 100, Height: 80, ManualClock: true,
				Root: Func(func(*Cx) Element {
					renders++
					return Div().Style(NewStyle().Width(100).Height(80).Build())
				}),
			})
			hcObs := attachCloseOnTopEffect(app, hc, 88)
			defer hcObs.Close()

			timerRan := false
			postRan := false
			hc.win.pipeline.enqueuePostEvent(func() { postRan = true })
			hc.win.pipeline.tree.baseCx().After(0, func(*Cx) {
				timerRan = true
				pending := WindowInsets{SafeArea: EdgeInsets{Top: 88}}
				hc.win.pendingInsets = &pending
			})
			resolveCalls := 0
			unreg, err := (&appBridgeHandle{app: app}).AttachAgentHook(testResolveHook{onResolve: func(w any) {
				if w == hc.win.agentWindow() {
					resolveCalls++
				}
			}})
			if err != nil {
				t.Fatalf("AttachAgentHook: %v", err)
			}
			defer unreg()

			beforeRenders := renders
			hc.Frame()
			if !hc.isClosed() || !timerRan || renders != beforeRenders || postRan || resolveCalls != 0 {
				t.Fatalf("anchor ①A-2 close guard: closed=%v timerRan=%v renders=%d->%d postRan=%v resolves=%d",
					hc.isClosed(), timerRan, beforeRenders, renders, postRan, resolveCalls)
			}
		})

		// Anchor ②A: Build stages pendingInsets; after executeFramePipeline finishes, anchor ②A drains it
		// and sync postHook Effect closes window -> exits runFrameWithTimerBudget cleanly without running post-frame stages.
		t.Run("anchor_2A_close_guard", func(t *testing.T) {
			app := NewApp()
			defer app.closeApp()
			var hc *headlessCore
			trigger := NewState(false)
			liveRenders := 0
			inputRan := false
			hc = newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 100, Height: 80,
				Root: Func(func(cx *Cx) Element {
					if !IsVerifyReadOnly(cx) {
						liveRenders++
					}
					if trigger.Get(cx) && !IsVerifyReadOnly(cx) {
						hc.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 66}})
						hc.win.input.enqueuePendingInput(pendingInput{
							kind:    inputKindPointer,
							pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}},
						})
					}
					return Div().Style(NewStyle().Width(100).Height(80).Build()).
						OnPointer(func(*Cx, PointerEvent) bool {
							inputRan = true
							return true
						})
				}),
			})
			hcObs := attachCloseOnTopEffect(app, hc, 66)
			defer hcObs.Close()

			resolveCalls := 0
			unreg, err := (&appBridgeHandle{app: app}).AttachAgentHook(testResolveHook{onResolve: func(w any) {
				if w == hc.win.agentWindow() {
					resolveCalls++
				}
			}})
			if err != nil {
				t.Fatalf("AttachAgentHook: %v", err)
			}
			defer unreg()

			beforeRenders := liveRenders
			trigger.Set(true)
			hc.Frame()
			if !hc.isClosed() || liveRenders != beforeRenders+1 || inputRan || resolveCalls != 0 || hc.win.pendingInsets != nil {
				t.Fatalf("anchor ②A close guard: closed=%v liveRenders=%d->%d inputRan=%v resolves=%d pending=%v",
					hc.isClosed(), beforeRenders, liveRenders, inputRan, resolveCalls, hc.win.pendingInsets)
			}
		})

		// Anchor ①B: runSyncFrameBody entry drainPendingInsets closes window -> returns immediately without rendering dead win.
		t.Run("anchor_1B_close_guard", func(t *testing.T) {
			app := NewApp()
			defer app.closeApp()
			renders := 0
			inputRan := false
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 100, Height: 80, ManualClock: true,
				Root: Func(func(*Cx) Element {
					renders++
					return Div().Style(NewStyle().Width(100).Height(80).Build()).
						OnPointer(func(*Cx, PointerEvent) bool {
							inputRan = true
							return true
						})
				}),
			})
			hcObs := attachCloseOnTopEffect(app, hc, 99)
			defer hcObs.Close()

			prevFrameNow := hc.win.pipeline.lastFrameNow
			hc.win.pipeline.now = prevFrameNow.Add(50 * time.Millisecond)
			hc.win.input.enqueuePendingInput(pendingInput{
				kind:    inputKindPointer,
				pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}},
			})
			beforeRenders := renders
			pending := WindowInsets{SafeArea: EdgeInsets{Top: 99}}
			hc.win.pendingInsets = &pending
			hc.win.pipeline.tree.rootSub.state = computedDirty
			hc.win.pipeline.runSyncFrame(hc.win.pipeline.rootEl, 100, 80, 1)
			if !hc.isClosed() || renders != beforeRenders || inputRan || !hc.win.pipeline.lastFrameNow.Equal(prevFrameNow) {
				t.Fatalf("anchor ①B close guard: closed=%v renders=%d->%d inputRan=%v lastFrameNow=%v want=%v",
					hc.isClosed(), beforeRenders, renders, inputRan, hc.win.pipeline.lastFrameNow, prevFrameNow)
			}
		})
	})
}

type testResolveHook struct {
	onResolve func(any)
}

func (testResolveHook) OnWindowAdded(any)   {}
func (testResolveHook) OnWindowRemoved(any) {}
func (testResolveHook) OnAppClosing()       {}
func (h testResolveHook) OnResolveWaiters(w any) {
	if h.onResolve != nil {
		h.onResolve(w)
	}
}

func TestCloseWindowEnvEarlyZeroReadSourceAndBareWindowSilent(t *testing.T) {
	t.Run("shared_app_close_wakes_sibling_subscribers_and_unsubscribes_zero_value", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
		})
		hcA.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 22}, Keyboard: EdgeInsets{Bottom: 180}})
		srcSafeA := hcA.win.SafeAreaInsetsSource()
		srcKBA := hcA.win.KeyboardInsetsSource()

		// Sibling B subscribes to A's SafeArea & Keyboard sources.
		var bSawSafe, bSawKB EdgeInsets
		bWakes := 0
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Func(func(cx *Cx) Element {
				bSawSafe = srcSafeA.Get(cx)
				bSawKB = srcKBA.Get(cx)
				return Div().Style(NewStyle().Width(100).Height(80).Build())
			}),
		})
		defer hcB.Close()
		hcB.win.setOnNeedsFrame(func() { bWakes++ })

		if bSawSafe != (EdgeInsets{Top: 22}) || bSawKB != (EdgeInsets{Bottom: 180}) {
			t.Fatalf("B initial from A: safe=%+v kb=%+v", bSawSafe, bSawKB)
		}

		// Close A -> early silent zero + finalizeClose notifies B after exiting finalizingWinDepth!
		bWakes = 0
		hcA.Close()
		if bWakes == 0 {
			t.Fatal("closing A must wake sibling B subscribed to A's insets")
		}
		hcB.Frame()
		if bSawSafe != (EdgeInsets{}) || bSawKB != (EdgeInsets{}) {
			t.Fatalf("B after A closed: safe=%+v kb=%+v, want zero", bSawSafe, bSawKB)
		}
		if hcA.win.envSafeHasSubscribers() || hcA.win.envKBHasSubscribers() {
			t.Fatal("closed A must have 0 residual subscribers after B re-renders")
		}

		// Late non-zero applyWindowInsets on closed A is idempotent no-op with 0 wakes!
		bWakes = 0
		hcA.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 99}, Keyboard: EdgeInsets{Bottom: 99}})
		if bWakes != 0 || hcA.win.Insets() != (WindowInsets{}) || srcSafeA.Peek() != (EdgeInsets{}) {
			t.Fatalf("late apply on closed A leaked: wakes=%d insets=%+v", bWakes, hcA.win.Insets())
		}

		// Zero-value window WITH subscriber STILL notifies on close so subscriber unsubscribes!
		hcZero := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()),
		})
		zSrc := hcZero.win.SafeAreaInsetsSource()
		zRenders := 0
		hcSub := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				_ = zSrc.Get(cx)
				zRenders++
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcSub.Close()
		if !hcZero.win.envSafeHasSubscribers() {
			t.Fatal("expected subscriber on zero-value window env")
		}
		zBefore := zRenders
		hcZero.Close()
		hcSub.Frame()
		if zRenders <= zBefore || hcZero.win.envSafeHasSubscribers() {
			t.Fatalf("zero-value close must invalidate subscriber so it unsubscribes: renders=%d->%d subs=%v",
				zBefore, zRenders, hcZero.win.envSafeHasSubscribers())
		}
	})

	t.Run("wasDrainingUnmounts_early_zero_and_onUnmount_panic_unwind_notify", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var hcInner, hcOuter *headlessCore
		var nestedInsets WindowInsets
		var nestedCxSafe EdgeInsets
		var nestedSrcSafe EdgeInsets
		nestedChecked := false
		var innerSrc ReadSource[EdgeInsets]

		// Inner window has non-zero insets and an OnUnmount that reads its own insets/Cx/ReadSource
		// synchronously while closing inside Outer's drainingUnmounts!
		hcInner = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					nestedChecked = true
					nestedInsets = hcInner.win.Insets()
					cx := &Cx{app: app, win: hcInner.win, readTarget: &readRecorder{}}
					nestedCxSafe = cx.SafeAreaInsets()
					nestedSrcSafe = innerSrc.Get(cx)
				}}
			}),
		})
		hcInner.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 40}})
		innerSrc = hcInner.win.SafeAreaInsetsSource()

		// Sibling subscribes to hcInner's SafeArea so we also test unwind notification.
		var sibVal EdgeInsets
		hcSib := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				sibVal = innerSrc.Get(cx)
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcSib.Close()

		// Outer window closes hcInner during Outer's own OnUnmount (so wasDrainingUnmounts on hcInner's pipeline?
		// Better: close hcInner from a nested unmount of hcInner's own sibling component so pipe.lifecycle.drainingUnmounts == true!).
		_ = hcOuter
		var hcNested *headlessCore
		var nSrc ReadSource[EdgeInsets]
		var nSawInsets WindowInsets
		var nSawCx, nSawSrc EdgeInsets
		nRan := false
		hcNested = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Column(
				Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onUnmount: func() {
						// Runs first in LIFO? Wait: second child unmounts first (post-order reverse).
						nRan = true
						nSawInsets = hcNested.win.Insets()
						cx := &Cx{app: app, win: hcNested.win, readTarget: &readRecorder{}}
						nSawCx = cx.SafeAreaInsets()
						nSawSrc = nSrc.Get(cx)
					}}
				}),
				Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onUnmount: func() {
						hcNested.Close()
					}}
				}),
			),
		})
		hcNested.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 48}})
		nSrc = hcNested.win.SafeAreaInsetsSource()
		var nestedSibVal EdgeInsets
		nestedSibWakes := 0
		hcNestedSib := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				nestedSibVal = nSrc.Get(cx)
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcNestedSib.Close()
		hcNestedSib.win.setOnNeedsFrame(func() { nestedSibWakes++ })
		if nestedSibVal != (EdgeInsets{Top: 48}) {
			t.Fatalf("nested sibling initial SafeArea = %+v, want {Top:48}", nestedSibVal)
		}

		// Trigger unmount of second child while pipeline is draining unmounts -> closes hcNested during drainingUnmounts!
		nestedSibWakes = 0
		hcNested.win.pipeline.tree.rootSub.state = computedDirty
		hcNested.win.pipeline.rootEl = Div().Style(NewStyle().Width(100).Height(80).Build())
		hcNested.Frame()
		if !nRan || nSawInsets != (WindowInsets{}) || nSawCx != (EdgeInsets{}) || nSawSrc != (EdgeInsets{}) {
			t.Fatalf("wasDrainingUnmounts nested read: ran=%v insets=%+v cx=%+v src=%+v", nRan, nSawInsets, nSawCx, nSawSrc)
		}
		if nestedSibWakes == 0 {
			t.Fatal("wasDrainingUnmounts deferred finalizeClose must wake live sibling subscriber")
		}
		hcNestedSib.Frame()
		if nestedSibVal != (EdgeInsets{}) || hcNested.win.envSafeHasSubscribers() {
			t.Fatalf("wasDrainingUnmounts sibling after Frame: val=%+v subs=%v", nestedSibVal, hcNested.win.envSafeHasSubscribers())
		}

		// P2-2 regression: closing a window with non-zero insets and only self-subscribers (zero live cross-window
		// subscribers after teardown) must NOT set pendingOverflowWake or disturb unrelated sibling windows.
		hcLocalOnly := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				_ = cx.SafeAreaInsets()
				_ = cx.KeyboardInsets()
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		hcLocalOnly.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 30}, Keyboard: EdgeInsets{Bottom: 200}})
		hcLocalOnly.Frame()
		unrelatedWakes := 0
		hcUnrelated := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()),
		})
		defer hcUnrelated.Close()
		hcUnrelated.win.setOnNeedsFrame(func() { unrelatedWakes++ })
		hcLocalOnly.Close()
		if unrelatedWakes != 0 || app.pendingOverflowWake {
			t.Fatalf("closing self-only insets window disturbed unrelated sibling: wakes=%d pendingOverflowWake=%v",
				unrelatedWakes, app.pendingOverflowWake)
		}

		// P1-5 regression: panic inside early closeInternal cleanup (async.cancelAllTasks)
		// must still run OnUnmount, finalizeClose (removeWindow + sibling env invalidation), and rethrow the original panic.
		earlyUnmounted := false
		hcEarlyBoom := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() { earlyUnmounted = true }}
			}),
		})
		hcEarlyBoom.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 28}, Keyboard: EdgeInsets{Bottom: 140}})
		earlySafeSrc := hcEarlyBoom.win.SafeAreaInsetsSource()
		var earlySibVal EdgeInsets
		earlySibWakes := 0
		hcEarlySib := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				earlySibVal = earlySafeSrc.Get(cx)
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcEarlySib.Close()
		hcEarlySib.win.setOnNeedsFrame(func() { earlySibWakes++ })
		hcEarlyBoom.win.async.cancel = func() { panic("early-cancel-boom") }

		earlySibWakes = 0
		var earlyPV any
		func() { defer func() { earlyPV = recover() }(); hcEarlyBoom.Close() }()
		if earlyPV != "early-cancel-boom" {
			t.Fatalf("early cancelAllTasks panic = %#v, want early-cancel-boom", earlyPV)
		}
		if !earlyUnmounted {
			t.Fatal("early cleanup panic skipped component OnUnmount")
		}
		if slices.Contains(app.windows, hcEarlyBoom.win) {
			t.Fatal("early cleanup panic left half-closed window registered in app.windows")
		}
		if earlySibWakes == 0 {
			t.Fatal("early cleanup panic skipped sibling env invalidation wake")
		}
		hcEarlySib.Frame()
		if earlySibVal != (EdgeInsets{}) || hcEarlyBoom.win.envSafeHasSubscribers() {
			t.Fatalf("sibling after early panic close: val=%+v subs=%v", earlySibVal, hcEarlyBoom.win.envSafeHasSubscribers())
		}

		// Close hcInner and verify its OnUnmount saw zero + sibling updated.
		hcInner.Close()
		if !nestedChecked || nestedInsets != (WindowInsets{}) || nestedCxSafe != (EdgeInsets{}) || nestedSrcSafe != (EdgeInsets{}) {
			t.Fatalf("inner OnUnmount early zero check: checked=%v insets=%+v cx=%+v src=%+v",
				nestedChecked, nestedInsets, nestedCxSafe, nestedSrcSafe)
		}
		hcSib.Frame()
		if sibVal != (EdgeInsets{}) {
			t.Fatalf("sibling after hcInner close = %+v, want zero", sibVal)
		}

		// OnUnmount panic unwind still notifies sibling via unwinding=true path of notifyClosedWindowEnv!
		hcBoom := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					panic("env-unmount-boom")
				}}
			}),
		})
		hcBoom.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 18}})
		boomSrc := hcBoom.win.SafeAreaInsetsSource()
		var boomSib EdgeInsets
		hcBoomSib := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				boomSib = boomSrc.Get(cx)
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcBoomSib.Close()
		var pv any
		func() { defer func() { pv = recover() }(); hcBoom.Close() }()
		if pv != "env-unmount-boom" {
			t.Fatalf("expected env-unmount-boom panic, got %v", pv)
		}
		hcBoomSib.Frame()
		if boomSib != (EdgeInsets{}) {
			t.Fatalf("sibling after panic close = %+v, want zero", boomSib)
		}
	})

	t.Run("closeApp_ownsApp_and_bare_window_silent_zero_no_spurious_wake", func(t *testing.T) {
		// 1. OwnsApp close: silent zero, 0 wake.
		hcOwn := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 100, 80)
		hcOwn.win.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 16}, Keyboard: EdgeInsets{Bottom: 100}})
		wakes := 0
		hcOwn.win.setOnNeedsFrame(func() { wakes++ })
		hcOwn.Close()
		if wakes != 0 || hcOwn.win.Insets() != (WindowInsets{}) {
			t.Fatalf("ownsApp close: wakes=%d insets=%+v", wakes, hcOwn.win.Insets())
		}

		// 2. Hand-constructed bare Window (closeSelf == nil) hits both bridge.go closeApp() and finishCloseApp().
		bareApp := NewApp()
		bareWin := &Window{app: bareApp, active: true}
		bareWin.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 20}, Keyboard: EdgeInsets{Bottom: 120}})
		p := WindowInsets{SafeArea: EdgeInsets{Top: 99}}
		bareWin.pendingInsets = &p
		bareWakes := 0
		bareWin.setOnNeedsFrame(func() { bareWakes++ })
		bareApp.windows = append(bareApp.windows, bareWin)
		bareApp.closeApp()
		if bareWakes != 0 || bareWin.pendingInsets != nil || bareWin.Insets() != (WindowInsets{}) {
			t.Fatalf("bare window closeApp: wakes=%d pending=%v insets=%+v", bareWakes, bareWin.pendingInsets, bareWin.Insets())
		}

		// Direct guard check on notifyClosedWindowEnv nil/empty no-op.
		notifyClosedWindowEnv(nil, nil, false, false, false, false, false)
	})
}
