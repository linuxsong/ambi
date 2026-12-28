package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func hasDedicatedDelayTimer(w *Window) bool {
	if w == nil {
		return false
	}
	for _, e := range w.timers.internalEntries {
		if e.meta&internalTimerMetaAnimDelayWake != 0 {
			return true
		}
	}
	return false
}

func hasInternalSettleTimer(w *Window) bool {
	if w == nil {
		return false
	}
	for _, e := range w.timers.internalEntries {
		if e.kind == internalTimerAnimSettle {
			return true
		}
	}
	return false
}

// #22: TestDelaySyncAll5HooksDE1BAndWindowHideShow verifies all 5 delayWake slots
// arm the dedicated AnimDelayWake timer with Animating()==false, Window.hide() clears
// heap delay wake + pendingMotionWake (both normal & flushRunning) while preserving OnSettled,
// setMotionMode while hidden does not re-arm, Window.show() flushes expired pure-Delay + wakes,
// and (*Window)(nil).syncDelayWakeTimer() is safe.
func TestDelaySyncAll5HooksDE1BAndWindowHideShow(t *testing.T) {
	t.Parallel()

	// Nil-receiver guard on syncDelayWakeTimer.
	var nilWin *Window
	nilWin.syncDelayWakeTimer()

	t.Run("all_5_delay_slots_arm_dedicated_timer_animating_false_and_wake_on_due", func(t *testing.T) {
		t.Parallel()
		var recAnim Animated[float32]
		var paintAnim Animated[Color]
		var cvsAnim Animated[float32]
		transTrigger := NewState(false)
		scaleTrigger := NewState(false)
		settledCount := 0
		recVal := float32(-1)
		cvsVal := float32(-1)
		paintRef := NewRef()
		transRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			recAnim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(60*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) {
				settledCount++
			})
			paintAnim.AnimateTo(cx, testRGB(0.9, 0.1, 0.1), Timing{}.Duration(100*time.Millisecond).Delay(70*time.Millisecond).Ease(Linear))
			cvsAnim.AnimateTo(cx, 50, Timing{}.Duration(100*time.Millisecond).Delay(80*time.Millisecond).Ease(Linear))
			recVal = recAnim.Value(cx)

			bg := testRGB(0.1, 0.2, 0.9)
			if transTrigger.Get(cx) {
				bg = testRGB(0.9, 0.2, 0.1)
			}
			sc := float32(1)
			if scaleTrigger.Get(cx) {
				sc = 1.5
			}
			return Column(
				Div().Ref(paintRef).Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
					Background: &paintAnim,
				}),
				Canvas(func(p *Painter) {
					cvsVal = cvsAnim.Value(p)
					p.FillRect(0, 0, 20, 20, testRGB(0.3, 0.4, 0.5))
				}).Style(NewStyle().Width(20).Height(20).Build()),
				Div().Ref(transRef).Style(
					NewStyle().Width(40).Height(20).
						Background(bg).
						ScaleEffect(sc).
						Transition(50*time.Millisecond).Delay(90*time.Millisecond).Ease(Linear).
						Build(),
				),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// During pure-Delay window (t=0): Animating() == false, dedicated delay timer armed!
		if hc.Animating() {
			t.Fatal("pure Delay must report Animating() == false")
		}
		if !hasDedicatedDelayTimer(hc.win) {
			t.Fatal("expected dedicated AnimDelayWake timer armed for reconcile/paint/canvas slots")
		}
		if recVal != 0 || cvsVal != 0 {
			t.Fatalf("during delay expected initial values (0, 0), got (%v, %v)", recVal, cvsVal)
		}

		// Trigger transition + scaleCooldown delay slots.
		transTrigger.Set(true)
		scaleTrigger.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Animating() {
			t.Fatal("all 5 slots still in delay must report Animating() == false")
		}
		if !hasDedicatedDelayTimer(hc.win) {
			t.Fatal("expected dedicated AnimDelayWake timer armed for all 5 slots")
		}

		// Advance past reconcile delay (60ms) into active interpolation (t=110ms): recVal ~ 50.
		hc.Advance(110 * time.Millisecond)
		assertVerifyClean(t, hc)
		if !hc.Animating() {
			t.Fatal("expected Animating() == true once delay expired and interpolation started")
		}
		if recVal <= 20 || recVal >= 80 {
			t.Fatalf("recVal at t=110ms = %v, want mid-interpolation", recVal)
		}
		if cvsVal <= 5 || cvsVal >= 45 {
			t.Fatalf("cvsVal at t=110ms = %v, want mid-interpolation", cvsVal)
		}

		// Advance to settle transitions (t=260ms): scale cooldown (160ms) is still in delaySlotScaleCooldown!
		hc.Advance(150 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hc.Animating() {
			t.Fatal("during scale cooldown only (no moving channels), Animating() must be false")
		}
		if !hasDedicatedDelayTimer(hc.win) {
			t.Fatal("expected dedicated delay timer armed for delaySlotScaleCooldown")
		}
		if settledCount != 1 {
			t.Fatalf("OnSettled count = %d, want 1", settledCount)
		}

		// Advance past scale cooldown (160ms) -> all delay wakes cleared.
		hc.Advance(200 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hasDedicatedDelayTimer(hc.win) {
			t.Fatal("expected dedicated delay timer cleared after all slots expired")
		}
	})

	t.Run("window_hide_normal_and_flushRunning_clear_delay_preserve_settle_and_show_flushes", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		settled := 0
		gotVal := float32(-1)
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) {
				settled++
			})
			gotVal = anim.Value(cx)
			return Div().Style(NewStyle().Width(40).Height(20).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		if !hasDedicatedDelayTimer(hc.win) || !hasInternalSettleTimer(hc.win) {
			t.Fatal("expected both AnimDelayWake and internalTimerAnimSettle armed before hide")
		}

		// Seed a pendingMotionWake and verify normal Window.hide() clears both heap delay wake and pendingMotionWake,
		// while preserving OnSettled timer!
		hc.win.timers.pendingMotionWake = onAnimDelayWakeFired
		hc.win.hide()
		if hasDedicatedDelayTimer(hc.win) {
			t.Fatal("Window.hide() must cancel heap AnimDelayWake timer")
		}
		if hc.win.timers.pendingMotionWake != nil {
			t.Fatal("Window.hide() must clear pendingMotionWake")
		}
		if !hasInternalSettleTimer(hc.win) {
			t.Fatal("Window.hide() must preserve internalTimerAnimSettle")
		}

		// Calling setMotionMode while hidden MUST NOT re-arm AnimDelayWake.
		app := hc.App().(*App)
		app.setMotionMode(platform.MotionWithoutMovement)
		app.setMotionMode(platform.MotionFull)
		if hasDedicatedDelayTimer(hc.win) {
			t.Fatal("setMotionMode while hidden must NOT re-arm AnimDelayWake")
		}

		// Test flushRunning early-return branch in Window.hide() as well.
		hc.win.show()
		hc.Frame()
		var anim2 Animated[float32]
		hc2 := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			anim2.AnimateTo(cx, 80, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear))
			gotVal = anim2.Value(cx)
			return Div().Style(NewStyle().Width(40).Height(20).Build())
		}), true)
		hc2.Settle()
		if !hasDedicatedDelayTimer(hc2.win) {
			t.Fatal("expected delay timer armed on hc2")
		}
		hc2.win.timers.pendingMotionWake = onAnimDelayWakeFired
		hc2.win.input.flush.phase = flushRunning
		hc2.win.hide()
		hc2.win.input.flush.phase = flushIdle
		if hasDedicatedDelayTimer(hc2.win) || hc2.win.timers.pendingMotionWake != nil {
			t.Fatal("Window.hide() during flushRunning must unconditionally cancel AnimDelayWake & pendingMotionWake")
		}

		// Advance clock past pure-Delay expiration while hidden, then call Window.show():
		// show() must flush expired delay wakes, sync delay timer, and wake next frame.
		hc2.pipeline().now = hc2.pipeline().now.Add(80 * time.Millisecond)
		hc2.win.show()
		hc2.Frame()
		assertVerifyClean(t, hc2)
		if gotVal <= 0 || gotVal >= 80 {
			t.Fatalf("after show() past delay expiry, gotVal = %v, want mid-interpolation in (0, 80)", gotVal)
		}
	})
}

func TestDelayWakeDueOnNodeUnhideAndFrameStartFlushesBeforePhase1(t *testing.T) {
	t.Parallel()

	t.Run("node_unhide_across_delay_and_hidden_timer_wake_suppressed", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		hideWrap := NewState(false)
		paintRef := NewRef()
		gotCanvasVal := float32(-1)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			wrapStyle := NewStyle().Width(80).Height(40)
			if hideWrap.Get(cx) {
				wrapStyle.Hidden(true)
			}
			return Div(
				Div().Ref(paintRef).Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
					Opacity: &anim,
				}),
				Canvas(func(p *Painter) {
					v := anim.Value(p)
					gotCanvasVal = v
					p.FillRect(0, 0, 10+v*10, 10, testRGB(0.2, 0.5, 0.8))
				}).Style(NewStyle().Width(40).Height(20).Build()),
			).Style(wrapStyle.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start delayed animation while visible so paint/canvas delayWakes are registered.
		hc.win.Run(func(cx *Cx) {
			anim.AnimateTo(cx, 1.0, Timing{}.Duration(100*time.Millisecond).Delay(60*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		assertVerifyClean(t, hc)

		// Hide ancestor before delay expires, then advance past delay:
		// timer callback onAnimDelayWakeFired(includeHidden=false) must NOT wake hidden nodes.
		hideWrap.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(110 * time.Millisecond)
		onAnimDelayWakeFired(hc.win)
		if hc.Animating() {
			t.Fatal("hidden nodes must not wake animating state via onAnimDelayWakeFired")
		}
		// Window.hide()/show() also calls flushDueDelayWakes(now, false) without waking hidden nodes.
		hc.win.hide()
		hc.win.show()
		if hc.Animating() {
			t.Fatal("Window.show() must not wake hidden nodes via flushDueDelayWakes(now, false)")
		}

		// Unhide ancestor and render Frame(): prepareAnimationConsumersForFrame must flush due
		// delayWakes (including hidden nodes) before Phase 1 so paint & canvas sample mid-flight cleanly.
		hideWrap.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after node unhide across delay failed: %v", err)
		}
		gotPaintVal := resolveNodeByRef(hc, paintRef).opacity
		if !approxFloat32(gotPaintVal, 0.5, 0.05) || !approxFloat32(gotCanvasVal, 0.5, 0.05) {
			t.Fatalf("post-unhide values = (paint=%v, canvas=%v), want ~0.5", gotPaintVal, gotCanvasVal)
		}
	})

	t.Run("hidden_node_sibling_dirty_frame_and_root_delay_wake_match_oracle", func(t *testing.T) {
		t.Parallel()
		var rootAnim Animated[float32]
		var childAnim Animated[float32]
		hideChild := NewState(false)
		sibTick := NewState(0)
		var gotRoot, gotChild float32

		// Use root-level Each so rootAnim.Value(cx) records directly on t.rootSub -> anim.rootDelayWake.
		hc := newAnimManualHeadless(t, Column(
			Each([]int{1}, func(int) string { return "r" }, func(cx *Cx, _ int, _ int) Element {
				gotRoot = rootAnim.Value(cx)
				return Div().Style(NewStyle().Width(20 + gotRoot*0.1).Height(10).Build())
			}),
			Func(func(cx *Cx) Element {
				return Div(Text("sib")).Style(NewStyle().Width(40 + float32(sibTick.Get(cx))).Height(20).Build())
			}),
			Func(func(cx *Cx) Element {
				childStyle := NewStyle().Width(40).Height(20)
				if hideChild.Get(cx) {
					childStyle.Hidden(true)
				}
				return Div(
					Func(func(ccx *Cx) Element {
						gotChild = childAnim.Value(ccx)
						return Div().Style(NewStyle().Width(20 + gotChild*0.1).Height(10).Build())
					}),
				).Style(childStyle.Build())
			}),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			rootAnim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear))
			childAnim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		assertVerifyClean(t, hc)

		// Hide child subtree before delay expires, then advance clock directly past delay
		// without running timers and trigger a sibling-dirty Frame().
		hideChild.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)

		hc.pipeline().now = hc.pipeline().now.Add(100 * time.Millisecond)
		sibTick.Set(5)
		hc.Frame()
		assertVerifyClean(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on hidden-node sibling-dirty frame failed: %v", err)
		}
		if !approxFloat32(gotRoot, 50, 5) || !approxFloat32(gotChild, 50, 5) {
			t.Fatalf("expected root and hidden child delay wakes flushed before Phase 1: root=%v child=%v, want ~50", gotRoot, gotChild)
		}
	})

	t.Run("visible_due_delay_wake_direct_frame_including_canvas_slot", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		var gotCanvas float32

		hc := newAnimManualHeadless(t, Func(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				gotCanvas = anim.Value(p)
				p.FillRect(0, 0, 10+gotCanvas*0.2, 10, testRGB(0.8, 0.3, 0.2))
			}).Style(NewStyle().Width(60).Height(30).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(40*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		assertVerifyClean(t, hc)

		// Simulate wall-clock VSync race: clock crosses delayWakeAt BEFORE delay timer fires,
		// and Frame() runs directly. Must flush canvas delay slot instead of panicking in verifyCanvasRecording.
		hc.pipeline().now = hc.pipeline().now.Add(90 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on direct VSync-race Canvas Frame failed: %v", err)
		}
		if !approxFloat32(gotCanvas, 50, 5) {
			t.Fatalf("Canvas direct Frame past delay = %v, want ~50", gotCanvas)
		}
	})
}

// #23: TestDelayExpiredBeforeSyncNeverDropped verifies earliestVisibleDelayWake retains
// already-due deadlines (at <= now) so very short delays are never dropped and drain cleanly
// under both manual clock Settle() and wall-clock mode without deadlock or infinite loops.
func TestDelayExpiredBeforeSyncNeverDropped(t *testing.T) {
	t.Parallel()

	t.Run("manual_clock_expired_before_sync_drains_cleanly_on_settle", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		var got float32
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(5*time.Millisecond).Ease(Linear))
			got = anim.Value(cx)
			return Div().Style(NewStyle().Width(40).Height(20).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Move pipeline clock beyond the 5ms delay WITHOUT advancing timers, then resync:
		// earliestVisibleDelayWake must still return the expired deadline (at <= now).
		pipe := hc.pipeline()
		pipe.now = pipe.now.Add(20 * time.Millisecond)
		earliest := pipe.tree.earliestVisibleDelayWake()
		if earliest.IsZero() || earliest.After(pipe.now) {
			t.Fatalf("earliestVisibleDelayWake() = %v, want non-zero <= now (%v)", earliest, pipe.now)
		}
		hc.win.syncDelayWakeTimer()
		if !hasDedicatedDelayTimer(hc.win) {
			t.Fatal("syncDelayWakeTimer must still arm dedicated timer for already-due deadline")
		}

		// Settle() drains the due delay wake at current now and enters interpolation (no deadlock / loop).
		hc.Settle()
		assertVerifyClean(t, hc)
		if !hc.Animating() {
			t.Fatal("expected Animating() == true after due delay wake drained")
		}
		if got <= 0 || got >= 100 {
			t.Fatalf("got = %v, want mid-interpolation in (0, 100)", got)
		}
	})

	t.Run("wall_clock_headless_non_manual_clock_runs_motion_instant_cleanly", func(t *testing.T) {
		t.Parallel()
		var anim Animated[float32]
		var got float32
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                120,
			Height:               80,
			ManualClock:          false,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				anim.AnimateTo(cx, 42, Timing{}.Duration(50*time.Millisecond).Delay(1*time.Nanosecond).Ease(Linear))
				got = anim.Value(cx)
				return Div().Style(NewStyle().Width(40).Height(20).Build())
			}),
		})
		defer hc.Close()
		hc.Settle()
		assertVerifyClean(t, hc)
		if got != 42 {
			t.Fatalf("non-manual-clock Headless must use MotionInstant and snap to 42, got %v", got)
		}
	})
}
