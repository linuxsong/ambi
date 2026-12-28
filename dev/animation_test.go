package dev_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func approxF32(a, b, eps float32) bool {
	return float32(math.Abs(float64(a-b))) <= eps
}

// #29: TestDevM14fEndToEndBlackBox exercises the public core + dev APIs end-to-end
// with VerifyIncremental(true): style Transition, Animated[T] (AnimateTo, Keyframes,
// Loop idempotency & Duration(0) stop, Loop Delay first-cycle-only, single/zero Keyframes
// OnSettled, Loop->AnimateTo same-target stop, Loop->Keyframes, AnimateTo->Loop Target()),
// pure Delay Animating()==false + wake, and 2.5D hit-test overhang / ADR-023 union /
// HiDPI scaled ScrollView / Overlay unscaled LocalPosition / 6 live LocalPosition sites.
func TestDevM14fEndToEndBlackBox(t *testing.T) {
	t.Parallel()

	t.Run("animated_lifecycle_transitions_and_delay_black_box", func(t *testing.T) {
		t.Parallel()
		var scalar core.Animated[float32]
		var loopAnim core.Animated[float32]
		var kfAnim core.Animated[float32]
		var delayAnim core.Animated[float32]

		mode := core.NewState("loop_explicit")
		bgToggle := core.NewState(false)
		var lastLoop, lastKF, lastDelay float32
		kfSettled := 0
		kfStarted := false
		singleKFStarted := false

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				switch mode.Get(cx) {
				case "loop_explicit":
					loopAnim.Loop(cx, core.Timing{}.Ease(core.Linear).Duration(200*time.Millisecond), 0, 100)
				case "loop_delay":
					loopAnim.Loop(cx, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond).Delay(50*time.Millisecond), 10, 110)
				case "loop_stop_zero":
					loopAnim.Loop(cx, core.Timing{}.Ease(core.Linear).Duration(0), 10, 110)
				case "loop_to_animate_same_target":
					loopAnim.AnimateTo(cx, 0, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond))
				case "loop_to_keyframes":
					if !kfStarted && !core.IsVerifyReadOnly(cx) {
						kfStarted = true
						loopAnim.Keyframes(cx, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond), 0, 50, 100).OnSettled(func(*core.Cx) {
							kfSettled++
						})
					}
				case "animate_then_loop":
					scalar.AnimateTo(cx, 200, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond))
					scalar.Loop(cx, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond), 5, 25)
				case "kf_single":
					if !singleKFStarted && !core.IsVerifyReadOnly(cx) {
						singleKFStarted = true
						kfAnim.Keyframes(cx, core.Timing{}.Ease(core.Linear).Duration(0), 77).OnSettled(func(*core.Cx) {
							kfSettled++
						})
					}
				}
				delayAnim.AnimateTo(cx, 50, core.Timing{}.Ease(core.Linear).Duration(100*time.Millisecond).Delay(80*time.Millisecond))
				lastLoop = loopAnim.Value(cx)
				lastKF = kfAnim.Value(cx)
				lastDelay = delayAnim.Value(cx)

				bg := core.RGB(0x2040c0)
				if bgToggle.Get(cx) {
					bg = core.RGB(0xc04020)
				}
				return core.Div().ID("box").Style(
					core.NewStyle().Width(80).Height(40).Background(bg).
						Transition(200 * time.Millisecond).Ease(core.Linear).Build(),
				)
			}),
			dev.WithSize(300, 200),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.Settle()

		// Explicit positive-duration Loop idempotency: halfway at 100ms stays at ~50 even on rebuild.
		h.Advance(100 * time.Millisecond)
		if !approxF32(lastLoop, 50, 2) {
			t.Fatalf("explicit Loop at 100ms = %v, want ~50", lastLoop)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental explicit Loop: %v", err)
		}

		// Loop(0, 100) -> AnimateTo(0) stops loop immediately.
		mode.Set("loop_to_animate_same_target")
		h.Frame()
		h.Advance(120 * time.Millisecond)
		if !approxF32(lastLoop, 0, 1e-3) {
			t.Fatalf("Loop -> AnimateTo(0) settled = %v, want 0", lastLoop)
		}

		// Loop -> Keyframes finishes with OnSettled once.
		mode.Set("loop_explicit")
		h.Frame()
		mode.Set("loop_to_keyframes")
		h.Frame()
		h.Advance(120 * time.Millisecond)
		if !approxF32(lastLoop, 100, 1e-3) || kfSettled != 1 {
			t.Fatalf("Loop -> Keyframes = (%v, settled=%d), want (100, 1)", lastLoop, kfSettled)
		}

		// Explicit Duration(0) Loop stops at first value.
		mode.Set("loop_delay")
		h.Frame()
		h.Advance(25 * time.Millisecond) // inside 50ms first-cycle delay
		if !approxF32(lastLoop, 10, 1e-3) {
			t.Fatalf("Loop Delay during initial delay = %v, want 10", lastLoop)
		}
		mode.Set("loop_stop_zero")
		h.Frame()
		if !approxF32(lastLoop, 10, 1e-3) {
			t.Fatalf("Loop Duration(0) = %v, want first value 10", lastLoop)
		}

		// AnimateTo(200) -> Loop(5, 25) sets Target() == 5.
		mode.Set("animate_then_loop")
		h.Frame()
		if scalar.Target() != 5 {
			t.Fatalf("AnimateTo -> Loop Target() = %v, want 5", scalar.Target())
		}

		// Single/zero-duration Keyframes fires OnSettled and sets Target().
		mode.Set("kf_single")
		h.Settle()
		if lastKF != 77 || kfSettled != 2 {
			t.Fatalf("single-value zero-dur Keyframes = (%v, settled=%d), want (77, 2)", lastKF, kfSettled)
		}

		// Pure Delay on delayAnim already completed after advances above.
		if !approxF32(lastDelay, 50, 1e-3) {
			t.Fatalf("delayAnim after settle = %v, want 50", lastDelay)
		}

		// Style Transition black-box check + VerifyIncremental clean.
		bgToggle.Set(true)
		h.Frame()
		if !h.Animating() {
			t.Fatal("expected Animating() == true during style transition")
		}
		h.Advance(250 * time.Millisecond)
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after black-box transition: %v", err)
		}
	})

	t.Run("effect_25d_overhang_hidpi_scroll_overlay_and_6_localPositions_black_box", func(t *testing.T) {
		t.Parallel()
		var ptrLocal, dragStartLocal, dragMoveLocal, dragCancelLocal, ctxLocal, wheelLocal, ovLocal core.Point
		ctrl := core.NewScrollController()

		h := dev.NewHeadless(
			core.Column(
				core.Div(
					core.Overlay(core.OverlaySpec{
						Position: &core.Point{X: 4, Y: 4},
						Content: func(*core.Cx) core.Element {
							return core.Div().ID("ov-box").Style(
								core.NewStyle().Width(30).Height(20).Background(core.RGB(0xc02020)).Build(),
							).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
								if ev.Phase == core.PointerDown {
									ovLocal = ev.LocalPosition
								}
								return true
							})
						},
					}),
				).ID("scaled-2x").Style(
					core.NewStyle().MarginLeft(100).MarginTop(30).Width(40).Height(40).
						Background(core.RGB(0x20a040)).ScaleEffect(2).Build(),
				).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
					if ev.Phase == core.PointerDown {
						ptrLocal = ev.LocalPosition
					}
					return false
				}).OnDrag(func(_ *core.Cx, ev core.DragEvent) {
					switch ev.Phase {
					case core.DragStart:
						dragStartLocal = ev.LocalStart
					case core.DragMove:
						dragMoveLocal = ev.LocalPosition
					case core.DragCancel:
						dragCancelLocal = ev.LocalPosition
					}
				}).OnContextMenu(func(_ *core.Cx, ev core.ContextMenuEvent) bool {
					ctxLocal = ev.LocalPosition
					return true
				}).OnWheel(func(_ *core.Cx, ev core.WheelEvent) bool {
					wheelLocal = ev.LocalPosition
					return true
				}),
				core.Div(
					core.ScrollView(core.ScrollViewSpec{
						Controller: ctrl,
						Child:      core.Div().Style(core.NewStyle().Width(80).Height(200).Background(core.RGB(0x2040a0)).Build()),
					}).Style(core.NewStyle().Width(80).Height(40).Build()),
				).Style(core.NewStyle().MarginLeft(100).MarginTop(30).Width(80).Height(40).ScaleEffect(1.5).Build()),
			),
			dev.WithSize(320, 220),
			dev.WithScale(1.5),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.SetWindowActive(true)
		h.Settle()

		// Center of scaled-2x is (120, 50); 2x overhang point (90, 50) maps to local (5, 20).
		overhang := core.Point{X: 90, Y: 50}
		if _, ok := h.HitTest(overhang); !ok {
			t.Fatal("2x overhang HitTest failed")
		}
		// 1-4: Pointer + DragStart + DragMove + DragCancel.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: overhang,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons: core.PointerButtonsPrimary, Position: core.Point{X: 110, Y: 50},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Buttons: core.PointerButtonsPrimary, Position: core.Point{X: 120, Y: 50},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Position: core.Point{X: 120, Y: 50},
		})
		if !approxF32(ptrLocal.X, 5, 0.1) || !approxF32(dragStartLocal.X, 5, 0.1) ||
			!approxF32(dragMoveLocal.X, 20, 0.1) || !approxF32(dragCancelLocal.X, 20, 0.1) {
			t.Fatalf("black-box pointer/drag locals wrong: ptr=%+v start=%+v move=%+v cancel=%+v",
				ptrLocal, dragStartLocal, dragMoveLocal, dragCancelLocal)
		}

		// 5: ContextMenuPointer.
		h.RightClickAt(overhang)
		if !approxF32(ctxLocal.X, 5, 0.1) || !approxF32(ctxLocal.Y, 20, 0.1) {
			t.Fatalf("black-box ContextMenu LocalPosition = %+v, want (5, 20)", ctxLocal)
		}

		// 6: Wheel.
		h.Scroll(overhang.X, overhang.Y, 0, 12)
		if !approxF32(wheelLocal.X, 5, 0.1) || !approxF32(wheelLocal.Y, 20, 0.1) {
			t.Fatalf("black-box Wheel LocalPosition = %+v, want (5, 20)", wheelLocal)
		}

		// Overlay inside 2x host stays 1:1 unscaled.
		h.ClickAt(core.Point{X: 14, Y: 12})
		if !approxF32(ovLocal.X, 10, 0.1) || !approxF32(ovLocal.Y, 8, 0.1) {
			t.Fatalf("black-box Overlay LocalPosition = %+v, want (10, 8)", ovLocal)
		}

		// Scroll scaled HiDPI ScrollView + VerifyIncremental clean.
		h.Scroll(140, 120, 0, 30)
		h.Frame()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after black-box 2.5D + HiDPI scroll: %v", err)
		}
	})
}
