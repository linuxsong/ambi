package core

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestCustomStateUpdateWithPhaseAndCrossAppGuard(t *testing.T) {
	intEq := func(a, b int) bool { return a == b }

	// 1. fn == nil panics even on nil receiver; nil receiver with non-nil fn is a safe no-op.
	var nilState *CustomState[int]
	assertPanics(t, "nil CustomState.UpdateWith nil fn", func() {
		nilState.UpdateWith(nil, nil)
	})
	nilState.UpdateWith(nil, func(cur int) int { return cur + 1 })

	// 2. cx == nil on unbound CustomState updates directly like Update; equal value skips notify.
	unbound := NewCustomState(10, intEq)
	unbound.UpdateWith(nil, func(cur int) int { return cur })
	if unbound.src.version != 0 || unbound.Peek() != 10 {
		t.Fatalf("equal UpdateWith mutated version/value: ver=%d val=%d", unbound.src.version, unbound.Peek())
	}
	unbound.UpdateWith(nil, func(cur int) int { return cur + 5 })
	if unbound.src.version != 1 || unbound.Peek() != 15 || unbound.src.ownerApp != nil {
		t.Fatalf("unbound nil-cx UpdateWith mismatch: ver=%d val=%d owner=%v", unbound.src.version, unbound.Peek(), unbound.src.ownerApp)
	}

	// 3. Windowless newCx(app) (as passed to Effect callbacks) safely binds ownerApp and notifies.
	app1 := NewApp()
	app2 := NewApp()
	trigger := NewState(0)
	effectRan := 0

	// Directly verify windowless newCx(app1) and real Effect callback execution.
	winlessState := NewCustomState(0, intEq)
	winlessState.UpdateWith(newCx(app1), func(cur int) int { return cur + 3 })
	if winlessState.src.ownerApp != app1 || winlessState.Peek() != 3 {
		t.Fatalf("windowless newCx(app) UpdateWith failed: owner=%v val=%d", winlessState.src.ownerApp, winlessState.Peek())
	}

	// Real Effect callback running on drainPendingEffects receives windowless newCx(app).
	effectTarget := NewCustomState(0, intEq)
	hcEff := newHeadlessCore(corebridge.HeadlessConfig{
		App: app1,
		Root: Mount(func(ic *InitContext) effectUpdateWithComp {
			Effect(ic, func(cx *Cx) func() {
				_ = trigger.Get(cx)
				effectRan++
				effectTarget.UpdateWith(cx, func(cur int) int { return cur + 1 })
				return nil
			})
			return effectUpdateWithComp{target: effectTarget}
		}),
	})
	defer hcEff.Close()
	hcEff.Settle()
	if effectRan != 1 || effectTarget.Peek() != 1 || effectTarget.src.ownerApp != app1 {
		t.Fatalf("Effect UpdateWith mismatch: ran=%d val=%d owner=%v", effectRan, effectTarget.Peek(), effectTarget.src.ownerApp)
	}
	trigger.Set(1)
	hcEff.Settle()
	if effectRan != 2 || effectTarget.Peek() != 2 {
		t.Fatalf("Effect re-run UpdateWith mismatch: ran=%d val=%d", effectRan, effectTarget.Peek())
	}

	// 4. cx.app == nil && cx.win != nil falls back to cx.win.app and cx.win.pipeline.
	winFallbackState := NewCustomState(0, intEq)
	fallbackCx := &Cx{win: hcEff.win}
	winFallbackState.UpdateWith(fallbackCx, func(cur int) int { return cur + 7 })
	if winFallbackState.src.ownerApp != app1 || winFallbackState.Peek() != 7 {
		t.Fatalf("cx.win.app fallback failed: owner=%v val=%d", winFallbackState.src.ownerApp, winFallbackState.Peek())
	}
	// When cx.win.pipeline.producingFrame is true, fallbackCx must panic without mutating.
	hcEff.win.pipeline.producingFrame = true
	assertPanics(t, "UpdateWith during producingFrame via cx.win", func() {
		winFallbackState.UpdateWith(fallbackCx, func(cur int) int { return 99 })
	})
	hcEff.win.pipeline.producingFrame = false
	if winFallbackState.Peek() != 7 {
		t.Fatalf("producingFrame guard leaked mutation: val=%d", winFallbackState.Peek())
	}

	// 5. Same-App another window producingFrame blocks UpdateWith and does NOT bind ownerApp.
	hcOtherWin := newHeadlessCore(corebridge.HeadlessConfig{App: app1, Root: Div()})
	defer hcOtherWin.Close()
	crossWinState := NewCustomState(4, intEq)
	hcEff.win.pipeline.producingFrame = true
	assertPanics(t, "same-app sibling window producingFrame blocks UpdateWith", func() {
		crossWinState.UpdateWith(&Cx{app: app1, win: hcOtherWin.win}, func(cur int) int { return 8 })
	})
	hcEff.win.pipeline.producingFrame = false
	if crossWinState.src.ownerApp != nil || crossWinState.Peek() != 4 {
		t.Fatalf("blocked producingFrame UpdateWith mutated state/owner: owner=%v val=%d", crossWinState.src.ownerApp, crossWinState.Peek())
	}

	// 6. VerifyReadOnly blocks UpdateWith and MUST NOT bind ownerApp on an unbound CustomState.
	roState := NewCustomState(1, intEq)
	app1.withVerifyReadOnly(nil, func() {
		assertPanics(t, "UpdateWith during VerifyReadOnly", func() {
			roState.UpdateWith(newCx(app1), func(cur int) int { return 2 })
		})
	})
	if roState.src.ownerApp != nil || roState.Peek() != 1 {
		t.Fatalf("VerifyReadOnly UpdateWith bound ownerApp=%v or changed val=%d", roState.src.ownerApp, roState.Peek())
	}

	// 7. Build / Computed / Disposing phases block UpdateWith without binding ownerApp.
	for _, ph := range []framePhase{phaseBuild, phaseComputed, phaseDisposing} {
		phState := NewCustomState(1, intEq)
		app1.withPhase(ph, func() {
			assertPanics(t, "UpdateWith during "+ph.String(), func() {
				phState.UpdateWith(newCx(app1), func(cur int) int { return 2 })
			})
		})
		if phState.src.ownerApp != nil || phState.Peek() != 1 {
			t.Fatalf("phase %s UpdateWith bound ownerApp=%v or mutated val=%d", ph, phState.src.ownerApp, phState.Peek())
		}
	}

	// 8. Cross-App guard rejects UpdateWith when CustomState belongs to app1 and cx belongs to app2.
	assertPanics(t, "cross-app UpdateWith", func() {
		winlessState.UpdateWith(newCx(app2), func(cur int) int { return 999 })
	})
	if winlessState.Peek() != 3 {
		t.Fatalf("cross-app UpdateWith mutated value: %d", winlessState.Peek())
	}

	// 9. Equal-value update on bound state triggers 0 subscriber notifications.
	subCount := 0
	sub := &testSub{fn: func(bool) { subCount++ }}
	winlessState.src.depSubscribe(sub)
	winlessState.UpdateWith(newCx(app1), func(cur int) int { return cur })
	if subCount != 0 {
		t.Fatalf("equal UpdateWith notified %d times, want 0", subCount)
	}
	winlessState.UpdateWith(newCx(app1), func(cur int) int { return cur + 1 })
	if subCount != 1 || winlessState.Peek() != 4 {
		t.Fatalf("non-equal UpdateWith subCount=%d val=%d, want 1 and 4", subCount, winlessState.Peek())
	}
}

type effectUpdateWithComp struct {
	target *CustomState[int]
}

func (c effectUpdateWithComp) Build(cx *Cx) Element {
	_ = c.target.Get(cx)
	return Div()
}

func TestInternalTimerUnifiedHeadQuotaIsolationAndRearm(t *testing.T) {
	t.Run("pure internal Advance, Settle, and realtime wall firing plus Close cleanup", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div(),
		})
		defer hc.Close()
		w := hc.win
		base := w.currentNow()

		var order []internalTimerKind
		kinds := []internalTimerKind{
			internalTimerScrollbar,
			internalTimerMotion,
			internalTimerEdgeScroll,
			internalTimerCaretBlink,
			internalTimerTextSelect,
		}
		// Schedule 0ms internal timer (settled via Settle) and 10..50ms timers (driven via Advance).
		zeroFired := false
		w.timers.scheduleInternalTimer(w, internalTimerMotion, 999, base, 0, func(*Window) {
			zeroFired = true
		})
		if !w.hasDueTimersNow() {
			t.Fatal("hasDueTimersNow must see 0ms internal timer when user heap is empty")
		}
		hc.Settle()
		if !zeroFired {
			t.Fatal("Settle failed to drain 0ms internal timer")
		}

		for i, k := range kinds {
			kind := k
			delay := time.Duration(len(kinds)-i) * 10 * time.Millisecond
			w.timers.scheduleInternalTimer(w, kind, uint64(i+1), base.Add(delay), 0, func(*Window) {
				order = append(order, kind)
			})
		}
		hc.Advance(50 * time.Millisecond)
		wantOrder := []internalTimerKind{
			internalTimerTextSelect,
			internalTimerCaretBlink,
			internalTimerEdgeScroll,
			internalTimerMotion,
			internalTimerScrollbar,
		}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("internal timer fire order = %v, want %v", order, wantOrder)
		}

		// Realtime wall-clock firing for pure internal timer + Close cleanup.
		hcWall := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
		wallFired := false
		hcWall.win.timers.scheduleInternalTimer(hcWall.win, internalTimerCaretBlink, 1, time.Now().Add(15*time.Millisecond), 0, func(*Window) {
			wallFired = true
		})
		hcWall.win.timers.mu.Lock()
		armed := hcWall.win.timers.wallTimer != nil
		hcWall.win.timers.mu.Unlock()
		if !armed {
			t.Fatal("scheduleInternalTimer must arm wallTimer when user heap is empty")
		}
		deadline := time.Now().Add(2 * time.Second)
		for !wallFired && time.Now().Before(deadline) {
			hcWall.SettleSync()
			if !wallFired {
				time.Sleep(5 * time.Millisecond)
			}
		}
		if !wallFired {
			hcWall.Close()
			t.Fatal("realtime wall timer failed to fire pure internal timer")
		}
		// Schedule another future internal timer and verify Close clears both heaps.
		hcWall.win.timers.scheduleInternalTimer(hcWall.win, internalTimerScrollbar, 2, time.Now().Add(time.Hour), 0, func(*Window) {})
		hcWall.win.timers.schedule(hcWall.win, time.Now().Add(time.Hour), 0, func(*Cx) {})
		hcWall.Close()
		if len(hcWall.win.timers.entries) != 0 || len(hcWall.win.timers.internalEntries) != 0 {
			t.Fatalf("Close did not clear both heaps: user=%d internal=%d",
				len(hcWall.win.timers.entries), len(hcWall.win.timers.internalEntries))
		}
	})

	t.Run("257 user plus 1 internal with After(0) inside internal callback reports error only once", func(t *testing.T) {
		app := NewApp()
		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root:        Div(),
		})
		defer hc.Close()
		w := hc.win
		base := w.currentNow()

		userRan := 0
		internalRan := 0
		futureUserRan := false

		// 257 user timers at t=0, 1 internal timer at t=1ms that schedules After(0), 1 future user timer at t=50ms.
		for range maxTimersPerTurn + 1 {
			w.timers.schedule(w, base, 0, func(*Cx) { userRan++ })
		}
		w.timers.scheduleInternalTimer(w, internalTimerMotion, 1, base.Add(time.Millisecond), 0, func(win *Window) {
			internalRan++
			// Schedules a 0ms user timer at limitNow while user side is already hitLimit.
			win.pipeline.tree.baseCx().After(0, func(*Cx) { userRan++ })
		})
		w.timers.schedule(w, base.Add(50*time.Millisecond), 0, func(*Cx) { futureUserRan = true })

		// Jump manual clock to t=1ms and run one Frame turn (single-turn budgets: user=256, internal=512).
		hc.win.pipeline.now = base.Add(time.Millisecond)
		hc.Frame()
		hc.SettleSync()

		if userRan != maxTimersPerTurn {
			t.Fatalf("userRan = %d, want %d", userRan, maxTimersPerTurn)
		}
		if internalRan != 1 {
			t.Fatalf("internalRan = %d, want 1 (must not be blocked by user quota exhaustion)", internalRan)
		}
		limitErrs := 0
		for _, err := range errs {
			if errors.Is(err, errTimerLimitExceeded) {
				limitErrs++
			}
		}
		if limitErrs != 1 {
			t.Fatalf("errTimerLimitExceeded count = %d, want 1 (internal After(0) must not double-report)", limitErrs)
		}
		if len(w.timers.entries) != 1 || futureUserRan {
			t.Fatalf("expected exactly 1 preserved future user timer, got len=%d ran=%v", len(w.timers.entries), futureUserRan)
		}
		hc.Advance(50 * time.Millisecond)
		if !futureUserRan {
			t.Fatal("preserved future user timer failed to fire on subsequent Advance")
		}
	})

	t.Run("513 internal plus same-timestamp 1 user preserves user and cleans OnError 0ms internal without spin", func(t *testing.T) {
		app := NewApp()
		limitErrs := 0
		onErrorRescheduled := false

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root:        Div(),
		})
		defer hc.Close()
		w := hc.win
		base := w.currentNow()

		internalRan := 0
		userRan := 0
		futureInternalRan := false

		app.OnError(func(err error) {
			if errors.Is(err, errTimerLimitExceeded) {
				limitErrs++
				if !onErrorRescheduled {
					onErrorRescheduled = true
					// Schedule a 0ms internal timer from OnError; defer/settleAfterTimerLimit must discard it cleanly.
					w.timers.scheduleInternalTimer(w, internalTimerEdgeScroll, 99999, w.currentNow(), 0, func(*Window) {
						internalRan++
					})
				}
			}
		})

		for i := range maxInternalTimersPerTurn + 1 {
			w.timers.scheduleInternalTimer(w, internalTimerScrollbar, uint64(i+1), base, 0, func(*Window) {
				internalRan++
			})
		}
		// Same-timestamp user timer must NOT be killed when internal heap hits its 512 cap.
		w.timers.schedule(w, base, 0, func(*Cx) { userRan++ })
		// Future internal timer at +50ms must survive internal limit discard.
		w.timers.scheduleInternalTimer(w, internalTimerCaretBlink, 77777, base.Add(50*time.Millisecond), 0, func(*Window) {
			futureInternalRan = true
		})

		hc.Settle()

		if internalRan != maxInternalTimersPerTurn {
			t.Fatalf("internalRan = %d, want %d", internalRan, maxInternalTimersPerTurn)
		}
		if userRan != 1 {
			t.Fatalf("same-timestamp userRan = %d, want 1 (internal cap must not kill user timer)", userRan)
		}
		if limitErrs != 1 {
			t.Fatalf("limitErrs = %d, want 1 (OnError 0ms internal timer must be cleaned with zero spin)", limitErrs)
		}
		if len(w.timers.internalEntries) != 1 || futureInternalRan {
			t.Fatalf("expected 1 preserved future internal timer, got len=%d ran=%v", len(w.timers.internalEntries), futureInternalRan)
		}
		hc.Advance(50 * time.Millisecond)
		if !futureInternalRan {
			t.Fatal("preserved future internal timer failed to fire on subsequent Advance")
		}
	})

	t.Run("single Advance shares 2048 internal budget across frames and preserves future internal timer", func(t *testing.T) {
		app := NewApp()
		limitErrs := 0
		app.OnError(func(err error) {
			if errors.Is(err, errTimerLimitExceeded) {
				limitErrs++
			}
		})
		tick := NewState(0)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				_ = tick.Get(cx)
				return Div()
			}),
		})
		defer hc.Close()
		w := hc.win
		base := w.currentNow()

		internalRan := 0
		futureInternalRan := false

		// Every 50 internal fires, dirty UI state so settleAtCurrentNow runs a frame and shares the same *timerBudgets.
		var chain func(win *Window)
		chain = func(win *Window) {
			internalRan++
			if internalRan%50 == 0 {
				tick.Set(internalRan)
			}
			win.timers.scheduleInternalTimer(win, internalTimerMotion, 1, win.currentNow(), 0, chain)
		}
		w.timers.scheduleInternalTimer(w, internalTimerMotion, 1, base.Add(time.Millisecond), 0, chain)
		w.timers.scheduleInternalTimer(w, internalTimerCaretBlink, 2, base.Add(100*time.Millisecond), 0, func(*Window) {
			futureInternalRan = true
		})

		hc.Advance(50 * time.Millisecond)
		if internalRan != maxInternalTimersPerAdvance {
			t.Fatalf("Advance shared internalRan = %d, want %d", internalRan, maxInternalTimersPerAdvance)
		}
		if limitErrs != 1 {
			t.Fatalf("Advance limitErrs = %d, want 1", limitErrs)
		}
		if len(w.timers.internalEntries) != 1 || futureInternalRan {
			t.Fatalf("expected 1 preserved future internal timer after Advance cap, got len=%d ran=%v",
				len(w.timers.internalEntries), futureInternalRan)
		}
		hc.Advance(100 * time.Millisecond)
		if !futureInternalRan {
			t.Fatal("future internal timer failed to fire after Advance budget reset")
		}
	})

	t.Run("in-place rearm siftUp/siftDown, cancel-rebuild gen monotonic, and unified wall head", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			ManualClock: true,
			Root:        Div(),
		})
		defer hc.Close()
		w := hc.win
		base := w.currentNow()

		var fired []uint64
		g1 := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 1, base.Add(20*time.Millisecond), 0, func(*Window) { fired = append(fired, 1) })
		g2 := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 2, base.Add(30*time.Millisecond), 0, func(*Window) { fired = append(fired, 2) })
		g3 := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 3, base.Add(40*time.Millisecond), 0, func(*Window) { fired = append(fired, 3) })
		if !(g1 < g2 && g2 < g3) {
			t.Fatalf("expected monotonic gen: g1=%d g2=%d g3=%d", g1, g2, g3)
		}
		if w.timers.internalEntries[0].key != 1 {
			t.Fatalf("initial heap head key = %d, want 1", w.timers.internalEntries[0].key)
		}

		// Delay heap-top non-leaf key 1 (20ms -> 50ms) first so siftDownInternal(0) returns true and skips siftUpInternal.
		g1Late := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 1, base.Add(50*time.Millisecond), 0, func(*Window) { fired = append(fired, 10) })
		if g1Late <= g3 {
			t.Fatalf("delay rearm did not bump gen: old=%d new=%d", g3, g1Late)
		}
		if w.timers.internalEntries[0].key != 2 {
			t.Fatalf("heap head after delaying key 1 = %d, want 2 (30ms)", w.timers.internalEntries[0].key)
		}
		// Advance leaf key 3 earlier (40ms -> 10ms) to exercise siftUpInternal.
		g3Early := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 3, base.Add(10*time.Millisecond), 0, func(*Window) { fired = append(fired, 30) })
		if g3Early <= g1Late {
			t.Fatalf("advance rearm did not bump gen: prev=%d new=%d", g1Late, g3Early)
		}
		if w.timers.internalEntries[0].key != 3 {
			t.Fatalf("heap head after advancing key 3 = %d, want 3 (10ms)", w.timers.internalEntries[0].key)
		}
		// Cancel key 2 and recreate it at 25ms; gen must still strictly increase.
		if !w.timers.cancelInternalTimer(internalTimerScrollbar, 2) {
			t.Fatal("cancelInternalTimer returned false for live entry")
		}
		if w.timers.cancelInternalTimer(internalTimerScrollbar, 2) {
			t.Fatal("cancelInternalTimer returned true for already-canceled entry")
		}
		g2Rebuilt := w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 2, base.Add(25*time.Millisecond), 0, func(*Window) { fired = append(fired, 20) })
		if g2Rebuilt <= g3Early {
			t.Fatalf("cancel+rebuild gen not monotonic: prev=%d rebuilt=%d", g3Early, g2Rebuilt)
		}

		hc.Advance(60 * time.Millisecond)
		want := []uint64{30, 20, 10}
		if !slices.Equal(fired, want) {
			t.Fatalf("rearmed/rebuilt fire order = %v, want %v", fired, want)
		}

		// Verify unified wall head tracks min(userTop, internalTop) across both heaps.
		hcWall := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
		defer hcWall.Close()
		ww := hcWall.win
		tUser := time.Now().Add(20 * time.Second)
		tIntEarly := time.Now().Add(10 * time.Second)
		tIntLate := time.Now().Add(30 * time.Second)

		uid := ww.timers.schedule(ww, tUser, 0, func(*Cx) {})
		ww.timers.scheduleInternalTimer(ww, internalTimerTextSelect, 1, tIntEarly, 0, func(*Window) {})
		ww.timers.mu.Lock()
		gotWall1 := ww.timers.wallAt
		ww.timers.mu.Unlock()
		if !gotWall1.Equal(tIntEarly) {
			t.Fatalf("wallAt = %v, want earlier internal %v", gotWall1, tIntEarly)
		}
		// Move internal timer later than user timer -> wall head shifts back to user timer.
		ww.timers.scheduleInternalTimer(ww, internalTimerTextSelect, 1, tIntLate, 0, func(*Window) {})
		ww.timers.mu.Lock()
		gotWall2 := ww.timers.wallAt
		ww.timers.mu.Unlock()
		if !gotWall2.Equal(tUser) {
			t.Fatalf("wallAt = %v, want earlier user %v", gotWall2, tUser)
		}
		// Cancel user timer -> wall head shifts to remaining internal timer (not stopped!).
		ww.timers.cancelByID(uid)
		ww.timers.mu.Lock()
		gotWall3 := ww.timers.wallAt
		ww.timers.mu.Unlock()
		if !gotWall3.Equal(tIntLate) {
			t.Fatalf("wallAt after user cancel = %v, want remaining internal %v", gotWall3, tIntLate)
		}
	})

	t.Run("markNodeDead cancels internal timers, live check after pop skips dead owner, and dual cancelByOwner isolated", func(t *testing.T) {
		show := NewState(true)
		refA, refB := NewRef(), NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			ManualClock: true,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				return Column(
					Div().ID("owner-a").Ref(refA),
					Div().ID("owner-b").Ref(refB),
				)
			}),
		})
		defer hc.Close()
		w := hc.win
		tree := w.pipeline.tree
		base := w.currentNow()
		idA := tree.refs[refA]
		idB := tree.refs[refB]

		// 1. Dual cancel*ByOwner isolation + multi-owner compaction, no-match early return, and Floyd heapify.
		userAFired := false
		w.timers.schedule(w, base.Add(10*time.Millisecond), idA, func(*Cx) { userAFired = true })
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 1, base.Add(10*time.Millisecond), idA, func(*Window) {})
		w.timers.cancelByOwner(idA)
		if len(w.timers.entries) != 0 || len(w.timers.internalEntries) != 1 {
			t.Fatalf("cancelByOwner touched internalEntries: user=%d internal=%d", len(w.timers.entries), len(w.timers.internalEntries))
		}
		w.timers.schedule(w, base.Add(10*time.Millisecond), idA, func(*Cx) { userAFired = true })
		// Populate multi-owner internal heap: idA owns head (10ms) and middle (25ms),
		// while idB/0 own 40ms, 20ms, 30ms so compaction shifts elements and rebuilds min-heap.
		var keptOrder []int
		idACanceledFired := false
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 1, base.Add(10*time.Millisecond), idA, func(*Window) { idACanceledFired = true })
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 2, base.Add(40*time.Millisecond), idB, func(*Window) { keptOrder = append(keptOrder, 40) })
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 3, base.Add(25*time.Millisecond), idA, func(*Window) { idACanceledFired = true })
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 4, base.Add(20*time.Millisecond), 0, func(*Window) { keptOrder = append(keptOrder, 20) })
		w.timers.scheduleInternalTimer(w, internalTimerScrollbar, 5, base.Add(30*time.Millisecond), idB, func(*Window) { keptOrder = append(keptOrder, 30) })

		// Unrelated owner hits kept == len(q.internalEntries) early return without altering entries.
		w.timers.cancelInternalByOwner(NodeID(999999))
		if len(w.timers.internalEntries) != 5 {
			t.Fatalf("no-match cancelInternalByOwner altered heap len=%d, want 5", len(w.timers.internalEntries))
		}

		// Canceling idA removes only idA's 2 entries, compacts remaining 3 entries, Floyd-heapifies,
		// and does not touch the user timer heap.
		w.timers.cancelInternalByOwner(idA)
		if len(w.timers.entries) != 1 || len(w.timers.internalEntries) != 3 {
			t.Fatalf("cancelInternalByOwner mismatch: user=%d internal=%d, want 1 and 3", len(w.timers.entries), len(w.timers.internalEntries))
		}
		if w.timers.internalEntries[0].key != 4 {
			t.Fatalf("post-heapify head key = %d, want 4 (20ms)", w.timers.internalEntries[0].key)
		}
		w.timers.cancelByOwner(idA)
		_ = userAFired

		hc.Advance(45 * time.Millisecond)
		if idACanceledFired {
			t.Fatal("canceled idA internal timer fired after cancelInternalByOwner")
		}
		if !slices.Equal(keptOrder, []int{20, 30, 40}) {
			t.Fatalf("remaining multi-owner internal timers fired in order %v, want [20 30 40]", keptOrder)
		}
		base = w.currentNow()

		// 2. Pop-then-recheck liveness: first same-timestamp internal callback marks owner-b dead before second runs.
		deadSkipped := true
		w.timers.scheduleInternalTimer(w, internalTimerMotion, 1, base.Add(5*time.Millisecond), 0, func(win *Window) {
			if nb := win.pipeline.tree.arena.resolve(idB); nb != nil {
				nb.flags |= flagDead
			}
		})
		w.timers.scheduleInternalTimer(w, internalTimerMotion, 2, base.Add(5*time.Millisecond), idB, func(*Window) {
			deadSkipped = false
		})
		hc.Advance(5 * time.Millisecond)
		if !deadSkipped {
			t.Fatal("internal timer callback ran for owner marked dead during same drain turn")
		}
		// Restore flagDead before real unmount test.
		if nb := tree.arena.resolve(idB); nb != nil {
			nb.flags &^= flagDead
		}
		base = w.currentNow()

		// 3. markNodeDead automatically cancels internal timers owned by unmounted nodes while preserving owner=0 timers.
		unmountFired := false
		windowOwnedFired := false
		w.timers.scheduleInternalTimer(w, internalTimerCaretBlink, 42, base.Add(20*time.Millisecond), idA, func(*Window) {
			unmountFired = true
		})
		w.timers.scheduleInternalTimer(w, internalTimerCaretBlink, 43, base.Add(20*time.Millisecond), 0, func(*Window) {
			windowOwnedFired = true
		})
		show.Set(false)
		hc.Frame()
		if len(w.timers.internalEntries) != 1 || w.timers.internalEntries[0].key != 43 {
			t.Fatalf("markNodeDead internalEntries = %+v, want only owner=0 key 43", w.timers.internalEntries)
		}
		hc.Advance(25 * time.Millisecond)
		if unmountFired || !windowOwnedFired {
			t.Fatalf("after markNodeDead: unmountFired=%v windowOwnedFired=%v, want false/true", unmountFired, windowOwnedFired)
		}
	})
}
