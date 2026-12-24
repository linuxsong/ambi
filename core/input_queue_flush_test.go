package core

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func newQueueFlushTestHeadless(t *testing.T, root Element, w, h float32, wakeCount *int) *headlessCore {
	t.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	if wakeCount != nil {
		hc.win.onNeedsFrame = func() { *wakeCount++ }
	}
	t.Cleanup(hc.Close)
	return hc
}

func mouseEv(phase PointerPhase, btn PointerButton, x, y float32) PointerEvent {
	return PointerEvent{
		Phase:     phase,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    btn,
		Position:  Point{X: x, Y: y},
	}
}

func assertPendingOverflowSingle(t *testing.T, errs []error) {
	t.Helper()
	found := 0
	for _, err := range errs {
		if errors.Is(err, errPendingInputQueueOverflow) {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("expected 1 errPendingInputQueueOverflow, got %d in %v", found, errs)
	}
}

func TestPendingInputQueueReenterAndBudget(t *testing.T) {
	t.Run("protected_phases_queue_fifo", func(t *testing.T) {
		var hc *headlessCore
		queuedBuild := false
		queuedLayout := false
		queuedPaint := false
		queuedMount := false
		queuedPost := false
		queuedExtPost := false
		trigger := NewState(false)
		bg := NewState(RGB(0x112233))
		var seenMoves []Point
		inProtected := false
		ref := NewRef()

		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				if !queuedMount {
					queuedMount = true
					inProtected = true
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 4, 4))
					inProtected = false
					if len(seenMoves) != 0 {
						t.Fatal("OnMount reentrant input delivered synchronously")
					}
				}
			}}
		})

		root := Func(func(cx *Cx) Element {
			on := trigger.Get(cx)
			if on && !queuedBuild {
				queuedBuild = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 1, 1))
				inProtected = false
			}
			var extra Element
			if on {
				extra = comp
			}
			label := "leaf"
			if on {
				label = "leaf-on"
			}
			return Column(
				Div().Ref(ref).Style(NewStyle().Width(120).Height(80).Build()).Paint(PaintBindings{
					Background: bg,
				}).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerMove {
						if inProtected || hc.win.app.effectivePhase() != phaseIdle || hc.win.pipeline.producingFrame {
							t.Fatalf("reentrant Move delivered in protected state: protected=%v phase=%v producing=%v", inProtected, hc.win.app.effectivePhase(), hc.win.pipeline.producingFrame)
						}
						seenMoves = append(seenMoves, ev.Position)
					}
					return true
				}),
				Text(label),
				extra,
			)
		})

		wakes := 0
		hc = newQueueFlushTestHeadless(t, root, 200, 120, &wakes)
		hc.win.pipeline.tree.leafMeasureHook = func(_ NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if trigger.Peek() && !queuedLayout {
				queuedLayout = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 2, 2))
				inProtected = false
			}
			return layout.Size[float32]{}, false
		}
		hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, _ *RenderNode) {
			if trigger.Peek() && !queuedPaint {
				queuedPaint = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 3, 3))
				inProtected = false
			}
		}
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
			if !queuedPost {
				queuedPost = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 5, 5))
				inProtected = false
			}
		})

		trigger.Set(true)
		bg.Set(RGB(0x445566))
		hc.Frame()

		// Also queue during prepareDiscreteInput -> drainAppWork -> extPost.
		trigger.Set(false)
		hc.win.app.postMu.Lock()
		hc.win.app.extPostQueue = append(hc.win.app.extPostQueue, func() {
			if !queuedExtPost {
				queuedExtPost = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 6, 6))
				inProtected = false
			}
		})
		hc.win.app.postMu.Unlock()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 20, 20))

		want := []Point{{1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5}, {6, 6}}
		if !slices.Equal(seenMoves, want) {
			t.Fatalf("seenMoves = %v, want %v", seenMoves, want)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("turn_budget_64_vs_65_and_stage3_wake", func(t *testing.T) {
		var hc *headlessCore
		dirtyFlag := NewState(0)
		var seenX []float32
		seedDone := false
		wakes := 0
		root := Func(func(cx *Cx) Element {
			_ = dirtyFlag.Get(cx)
			return Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					seenX = append(seenX, ev.Position.X)
					if ev.Position.X == 65 {
						dirtyFlag.Set(1)
					}
					if !seedDone {
						seedDone = true
						for i := 1; i <= 65; i++ {
							hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(i), 10))
						}
					}
				}
				return true
			})
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, &wakes)
		// Seed 65 queued moves during callback; trigger (0) runs synchronously and turn 1 drains 64 queued (1..64).
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 0, 10))
		if len(seenX) != 65 || seenX[0] != 0 || seenX[64] != 64 {
			t.Fatalf("turn 1 drained len=%d head=%v tail=%v, want len=65 [0..64]", len(seenX), seenX[0], seenX[len(seenX)-1])
		}
		// External X queued while turn 1 leftover remains must stay strictly behind #65.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 99, 10))
		wakes = 0
		// Stage 3 runs with needFrame==false, drains #65 (marks dirtyFlag) and #99, then wakes.
		hc.Frame()
		wantTail := []float32{65, 99}
		if len(seenX) != 67 || !slices.Equal(seenX[65:], wantTail) {
			t.Fatalf("after Frame seenX len=%d tail=%v, want len=67 tail=%v", len(seenX), seenX[65:], wantTail)
		}
		if wakes == 0 {
			t.Fatal("expected Stage 3 wakeIfNeedsNextFrame after #65 dirtied state")
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("post_events_256_truncation_idle_and_replay", func(t *testing.T) {
		var hc *headlessCore
		order := make([]string, 0, 8)
		state := NewState(0)
		spawnOnMount := false
		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				if !spawnOnMount {
					return
				}
				spawnOnMount = false
				for i := range maxPostCommitEventsPerBatch + 1 {
					idx := i
					hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
						switch idx {
						case 0:
							order = append(order, "post0")
							hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 40, 40))
						case maxPostCommitEventsPerBatch:
							order = append(order, "post256")
						}
					})
				}
			}}
		})
		root := Func(func(cx *Cx) Element {
			v := state.Get(cx)
			var extra Element
			if v == 1 || v == 3 {
				extra = comp
			}
			return Column(
				Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase != PointerMove && ev.Phase != PointerDown {
						return true
					}
					switch ev.Position.X {
					case 10:
						order = append(order, "A")
					case 20:
						order = append(order, "B")
					case 30:
						order = append(order, "C")
					case 40:
						order = append(order, "D")
					}
					return true
				}),
				extra,
			)
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
		// Path 1: idle sendPointer (head == 0 -> slices.Insert).
		spawnOnMount = true
		state.Set(1)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if len(order) != 1 || order[0] != "post0" {
			t.Fatalf("after idle truncation order=%v, want [post0]", order)
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 30))
		hc.Frame() // drains post256, then replays A, D, B, C? Wait: post0 ran before A pushed front.
		// Verify exact order: A was pushed to front ahead of D queued by post0, then B, then C.
		wantIdle := []string{"post0", "post256", "A", "D", "B", "C"}
		if !slices.Equal(order, wantIdle) {
			t.Fatalf("idle truncation order = %v, want %v", order, wantIdle)
		}

		// Path 2: replay truncation (head > 0 -> head-- in-place).
		order = order[:0]
		spawnOnMount = false
		state.Set(2)
		hc.Frame() // unmount comp so v==3 mounts it cleanly inside replay flush
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
			// While draining postEvents, queue 2 inputs so head advances to 1 before Down flushes.
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
			spawnOnMount = true
			state.Set(3)
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 30))
		})
		hc.Frame()
		hc.Frame()
		wantReplay := []string{"B", "post0", "post256", "A", "C", "D"}
		if !slices.Equal(order, wantReplay) {
			t.Fatalf("replay truncation order = %v, want %v", order, wantReplay)
		}
		assertOracleClean(t, hc)
	})

	t.Run("run_sync_frame_and_release_pointer_and_reopen_in_post", func(t *testing.T) {
		var hc *headlessCore
		count := NewState(0)
		selSeen := false
		var replayed []Point
		wakes := 0
		ref := NewRef()
		reopen := false
		sel := NewSelector(func(rc ReadContext) int { return count.Get(rc) * 10 })
		root := Func(func(cx *Cx) Element {
			_ = count.Get(cx)
			return Div().Ref(ref).Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					replayed = append(replayed, ev.Position)
					if ev.Position.X == 50 {
						count.Set(2)
						selSeen = sel.Is(cx, 20)
					}
				}
				if ev.Phase == PointerDown {
					h := cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) {
						if reopen {
							reopen = false
							hc.win.show()
							hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 70, 70))
						}
					})
					if ev.Position.X == 15 {
						cx.ReleasePointer(h)
					}
				}
				return true
			})
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, &wakes)

		// Queue inside runSyncFrame body via postEvents then let runSyncFrame drain after Batch exits.
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 50, 50))
			hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 60, 60))
		})
		wakes = 0
		hc.win.pipeline.runSyncFrame(root, 200, 120, 1)
		if !selSeen || len(replayed) != 1 || replayed[0] != (Point{50, 50}) {
			t.Fatalf("runSyncFrame replay: selSeen=%v replayed=%v", selSeen, replayed)
		}
		if wakes == 0 {
			t.Fatal("expected wake after runSyncFrame replay triggered skipPaint flush")
		}
		hc.Frame()

		// releasePointer safe exit flushes pending inputs.
		replayed = nil
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 15, 15))
		if len(replayed) != 0 {
			t.Fatalf("unexpected moves on releasePointer test: %v", replayed)
		}

		// hide() postEvents callback legally re-shows and queues input -> flushPostAndPendingAtSafeExit drains it.
		reopen = true
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		hc.win.hide()
		if len(replayed) != 1 || replayed[0] != (Point{70, 70}) {
			t.Fatalf("reopen during hide postEvents replayed=%v, want [{70 70}]", replayed)
		}

		// setActive(false) postEvents callback legally re-activates and queues input.
		replayed = nil
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
			hc.win.setActive(true)
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 80, 40))
		})
		hc.win.setActive(false)
		if len(replayed) != 1 || replayed[0] != (Point{80, 40}) {
			t.Fatalf("reactivate during setActive(false) replayed=%v, want [{80 40}]", replayed)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("replay_close_and_verify_gates_and_hidden_retained_idle", func(t *testing.T) {
		var hc *headlessCore
		wakes := 0
		root := Div().Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove && ev.Position.X == 11 {
				hc.Close()
			}
			return true
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, &wakes)

		// VerifyIncremental rejects pending queue work, non-idle flush, and draining flag.
		hc.win.input.queue.events = append(hc.win.input.queue.events, mouseEv(PointerMove, PointerButtonNone, 1, 1))
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental with pending queue = %v", err)
		}
		hc.win.input.clearPendingInputsSlice()
		hc.win.input.flush.phase = flushRunning
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental with flushRunning = %v", err)
		}
		hc.win.input.flush.phase = flushIdle
		hc.win.input.queue.draining = true
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental with draining = %v", err)
		}
		hc.win.input.queue.draining = false

		// Hidden window with retained buttons but empty queue runs idle without waking.
		hc.win.hidden = true
		hc.win.input.pointers = append(hc.win.input.pointers, pointerSession{id: MousePointerID, typ: PointerMouse, primary: true, retainedButtons: PointerButtonsSecondary})
		wakes = 0
		hc.win.pipeline.runFrame()
		if wakes != 0 {
			t.Fatalf("hidden retained-only window woke %d times during idle runFrame", wakes)
		}
		hc.win.input.clearRetainedAndPendingOnShow()
		hc.win.hidden = false

		// Replay callback calling Close must discard remaining inputs without waking closed window.
		hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 11, 11))
		hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 12, 12))
		// drainPendingInputsAtSafeExit yields and wakes when postEvents remain.
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {})
		wakes = 0
		hc.win.drainPendingInputsAtSafeExit()
		if wakes == 0 || !hc.win.input.hasPendingInputs() {
			t.Fatalf("expected drainPendingInputsAtSafeExit to yield on postEvents: wakes=%d pending=%v", wakes, hc.win.input.hasPendingInputs())
		}
		hc.win.pipeline.lifecycle.postEvents = nil
		wakes = 0
		hc.win.drainPendingInputsAtSafeExit()
		if !hc.closed || len(hc.win.input.queue.events) != 0 || wakes != 0 {
			t.Fatalf("close during replay: closed=%v len=%d wakes=%d", hc.closed, len(hc.win.input.queue.events), wakes)
		}
		// Closed window wake helpers are strict no-ops.
		hc.win.wakeIfPendingDeferredWork()
		hc.win.wakeIfNeedsNextFrame()
	})
}

func TestPendingInputQueueOverflowAndPanicWake(t *testing.T) {
	t.Run("overflow_build_phase_and_recovery", func(t *testing.T) {
		var hc *headlessCore
		trigger := NewState(false)
		overflowCount := 1025
		moves := 0
		root := Func(func(cx *Cx) Element {
			if trigger.Get(cx) {
				for i := range overflowCount {
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(i%100), 10))
				}
			}
			return Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					moves++
				}
				return true
			})
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)

		// Exactly 1024 does not overflow.
		overflowCount = maxPendingInputsCap
		trigger.Set(true)
		hc.Frame()
		if len(hc.Errors()) != 0 {
			t.Fatalf("1024 inputs unexpectedly overflowed: %v", hc.Errors())
		}
		// Drain remaining 960 inputs across frames.
		for hc.win.input.hasPendingWork() {
			hc.Frame()
		}

		// 1500 inputs overflows once and records 1 diagnostic outside nodeErrors.
		overflowCount = 1500
		trigger.Set(false)
		hc.Frame()
		trigger.Set(true)
		hc.Frame()
		assertPendingOverflowSingle(t, hc.Errors())
		if len(hc.win.pipeline.tree.nodeErrors) != 0 {
			t.Fatalf("overflow leaked into nodeErrors: %v", hc.win.pipeline.tree.nodeErrors)
		}
		// New stream works cleanly after recovery.
		moves = 0
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 5, 5))
		if moves != 1 {
			t.Fatalf("post-overflow moves=%d, want 1", moves)
		}
		assertOracleClean(t, hc)
	})

	t.Run("overflow_during_active_drag_capture", func(t *testing.T) {
		var hc *headlessCore
		ref := NewRef()
		lost := 0
		dragCanceled := false
		root := Div().Ref(ref).Style(NewStyle().Width(120).Height(80).Build()).
			OnDrag(func(_ *Cx, ev DragEvent) {
				if ev.Phase == DragCancel {
					dragCanceled = true
				}
			}).
			OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { lost++ })
				}
				if ev.Phase == PointerMove && ev.Position.X == 50 {
					for i := range maxPendingInputsCap + 1 {
						hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(i%50), 10))
					}
					if !hc.win.input.activeAborted {
						t.Fatal("expected activeAborted set on overflow during dispatchDepth>0")
					}
				}
				return true
			})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 50, 10))
		if lost != 1 {
			t.Fatalf("expected capture lost on overflow, got %d (dragCanceled=%v)", lost, dragCanceled)
		}
		assertPendingOverflowSingle(t, hc.Errors())
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("overflow_during_flush_mount_and_push_front_full", func(t *testing.T) {
		var hc *headlessCore
		state := NewState(false)
		downSeen := 0
		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				for i := range maxPendingInputsCap + 1 {
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(i%50), 10))
				}
			}}
		})
		root := Func(func(cx *Cx) Element {
			var extra Element
			if state.Get(cx) {
				extra = comp
			}
			return Column(
				Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						downSeen++
					}
					return true
				}),
				extra,
			)
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
		state.Set(true)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if downSeen != 0 {
			t.Fatalf("flush mount overflow must abort triggering Down, got %d", downSeen)
		}
		assertPendingOverflowSingle(t, hc.Errors())

		// pushFrontPendingInput on full 1024 queue triggers overflow.
		hc.win.input.queue.diagnostics = nil
		for i := range maxPendingInputsCap {
			hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, float32(i%50), 10))
		}
		hc.win.input.pushFrontPendingInput(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !hc.win.input.queue.overflow {
			t.Fatal("pushFrontPendingInput on full queue must trigger overflow")
		}
		hc.win.drainPendingInputsAtSafeExit()
		assertPendingOverflowSingle(t, hc.Errors())
	})

	t.Run("overflow_then_close_preserves_diagnostic", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(80).Build()), 100, 100, nil)
		for i := range maxPendingInputsCap + 1 {
			hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, float32(i%50), 10))
		}
		hc.Close()
		assertPendingOverflowSingle(t, hc.Errors())
	})

	t.Run("invalid_inputs_1025_no_pseudo_overflow", func(t *testing.T) {
		var hc *headlessCore
		trigger := NewState(false)
		root := Func(func(cx *Cx) Element {
			if trigger.Get(cx) {
				for range maxPendingInputsCap + 1 {
					hc.win.sendPointer(PointerEvent{Phase: PointerEnter, Type: PointerMouse, PointerID: MousePointerID})
					hc.win.sendPointer(PointerEvent{Phase: PointerPhase(99), Type: PointerMouse, PointerID: MousePointerID})
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerType(99), PointerID: 1})
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: 99})
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 0})
					hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButton(99)})
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(math.NaN()), 10))
				}
			}
			return Div().Style(NewStyle().Width(80).Height(80).Build())
		})
		hc = newQueueFlushTestHeadless(t, root, 100, 100, nil)
		trigger.Set(true)
		hc.Frame()
		if len(hc.Errors()) != 0 || hc.win.input.hasPendingWork() {
			t.Fatalf("invalid inputs caused pseudo-overflow: errs=%v pending=%v", hc.Errors(), hc.win.input.hasPendingWork())
		}
		assertOracleClean(t, hc)
	})

	t.Run("panic_unwind_wakes_without_replaying", func(t *testing.T) {
		recoverPanic := func(fn func()) (panicked bool) {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			fn()
			return false
		}

		// 1. Idle sendPointer(A) queues B then panics (no postEvents) -> wake and do not replay B.
		var hc *headlessCore
		wakes := 0
		replayed := 0
		shouldPanic := true
		root := Div().Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove && ev.Position.X == 10 && shouldPanic {
				shouldPanic = false
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
				panic("boom-idle")
			}
			if ev.Phase == PointerMove && ev.Position.X == 20 {
				replayed++
			}
			return true
		})
		hc = newQueueFlushTestHeadless(t, root, 120, 100, &wakes)
		if !recoverPanic(func() { hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 10, 10)) }) {
			t.Fatal("expected idle panic")
		}
		if replayed != 0 || wakes == 0 || !hc.win.input.hasPendingInputs() {
			t.Fatalf("idle panic: replayed=%d wakes=%d pending=%v", replayed, wakes, hc.win.input.hasPendingInputs())
		}
		hc.Frame()
		if replayed != 1 {
			t.Fatalf("expected Frame to drain B once, got %d", replayed)
		}

		// 2. drainPendingInputsAtSafeExit replay panic wakes without running subsequent queued items.
		hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 30, 30))
		hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 40, 40))
		wakes = 0
		seen30 := 0
		seen40 := 0
		hc2 := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Position.X == 30 {
				seen30++
				panic("boom-replay")
			}
			if ev.Position.X == 40 {
				seen40++
			}
			return true
		}), 120, 100, &wakes)
		hc2.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 30, 30))
		hc2.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 40, 40))
		if !recoverPanic(hc2.win.drainPendingInputsAtSafeExit) {
			t.Fatal("expected replay panic")
		}
		if seen30 != 1 || seen40 != 0 || wakes == 0 || !hc2.win.input.hasPendingInputs() {
			t.Fatalf("replay panic: seen30=%d seen40=%d wakes=%d pending=%v", seen30, seen40, wakes, hc2.win.input.hasPendingInputs())
		}
		hc2.Frame()
		if seen40 != 1 {
			t.Fatalf("expected Frame to drain item 40, got %d", seen40)
		}

		// 3. drainPostEvents tail panic with lingering postEvents and pendingInputs wakes.
		wakes = 0
		hc.win.input.clearPendingInputsSlice()
		hc.win.pipeline.lifecycle.postEvents = []func(){
			func() { panic("boom-post") },
			func() {},
		}
		hc.win.input.enqueuePendingInput(mouseEv(PointerMove, PointerButtonNone, 50, 50))
		if !recoverPanic(hc.win.pipeline.runFrame) {
			t.Fatal("expected runFrame Stage 1 postEvents panic")
		}
		if wakes == 0 || !hc.win.pipeline.lifecycle.hasPostEvents() || !hc.win.input.hasPendingInputs() {
			t.Fatalf("runFrame postEvents panic: wakes=%d hasPost=%v hasPending=%v", wakes, hc.win.pipeline.lifecycle.hasPostEvents(), hc.win.input.hasPendingInputs())
		}
		hc.Frame()

		// 4. prepareDiscreteInput flush panic clears flush state and wakes.
		st := NewState(false)
		wakes = 0
		var hc3 *headlessCore
		boomComp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) { panic("boom-flush") }}
		})
		root3 := Func(func(cx *Cx) Element {
			if st.Get(cx) {
				return boomComp
			}
			return Div().Style(NewStyle().Width(80).Height(80).Build())
		})
		hc3 = newQueueFlushTestHeadless(t, root3, 100, 100, &wakes)
		st.Set(true)
		if !recoverPanic(func() { hc3.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10)) }) {
			t.Fatal("expected flush panic")
		}
		if hc3.win.input.flush.phase != flushIdle || wakes == 0 {
			t.Fatalf("flush panic: phase=%v wakes=%d", hc3.win.input.flush.phase, wakes)
		}
	})
}

func TestDiscreteInputFlushAndOracleSkipPaint(t *testing.T) {
	t.Run("idle_state_set_skip_paint_wakes_and_repaints", func(t *testing.T) {
		flag := NewState(false)
		wakes := 0
		root := Func(func(cx *Cx) Element {
			if flag.Get(cx) {
				return Div().ID("after").Style(NewStyle().Width(100).Height(80).Build())
			}
			return Div().ID("before").Style(NewStyle().Width(100).Height(80).Build())
		})
		hc := newQueueFlushTestHeadless(t, root, 200, 120, &wakes)
		c0 := hc.Counters()
		flag.Set(true)
		wakes = 0
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		c1 := hc.Counters()
		if c1.Renders != c0.Renders+1 || c1.Paints != c0.Paints {
			t.Fatalf("skipPaint counters: %+v -> %+v, want Renders+1 Paints+0", c0, c1)
		}
		if !hc.win.pipeline.render.visualStale || wakes == 0 {
			t.Fatalf("expected visualStale=true and wake>0, got stale=%v wakes=%d", hc.win.pipeline.render.visualStale, wakes)
		}
		hc.Frame()
		c2 := hc.Counters()
		if c2.Renders != c1.Renders || c2.Paints != c1.Paints+1 {
			t.Fatalf("repaint counters: %+v -> %+v, want Renders+0 Paints+1", c1, c2)
		}
		assertOracleClean(t, hc)
	})

	t.Run("double_click_toggle_and_commit_dirty_followup", func(t *testing.T) {
		step := NewState(0)
		var hits []int
		root := Func(func(cx *Cx) Element {
			v := step.Get(cx)
			return Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					hits = append(hits, v)
					step.Set(v + 1)
				}
				return true
			})
		})
		hc := newQueueFlushTestHeadless(t, root, 200, 120, nil)
		c0 := hc.Counters()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 10, 10))
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 10, 10))
		if !slices.Equal(hits, []int{0, 1}) {
			t.Fatalf("hits=%v, want [0 1]", hits)
		}
		c1 := hc.Counters()
		if c1.Renders != c0.Renders+2 || c1.Paints != c0.Paints {
			t.Fatalf("double click counters: %+v -> %+v, want Renders+2 Paints+0", c0, c1)
		}
		// Commit-time OnMount marking state dirty triggers flush on next Down.
		hc.Frame()
		c2 := hc.Counters()
		step.Set(9)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if hits[len(hits)-1] != 9 || hc.Counters().Renders != c2.Renders+1 {
			t.Fatalf("commit-dirty followup hits=%v counters=%+v", hits, hc.Counters())
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("paint_only_and_false_dirty_zero_flush", func(t *testing.T) {
		raw := NewState(0)
		parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
		bg := NewState(RGB(0x111111))
		op := NewState(float32(1))
		wakes := 0
		root := Func(func(cx *Cx) Element {
			_ = parity.Get(cx)
			return Div().Style(
				NewStyle().Width(120).Height(80).
					Hover(NewStyle().Background(RGB(0x222222)).Build()).
					Active(NewStyle().Background(RGB(0x333333)).Build()).
					Build(),
			).Paint(PaintBindings{
				Background: bg,
				Opacity:    op,
			})
		})
		hc := newQueueFlushTestHeadless(t, root, 200, 120, &wakes)
		// Hover + paint bindings + equal State.Set + unchanged check-only Computed (rootSub).
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
		bg.Set(RGB(0x444444))
		op.Set(0.5)
		raw.Set(0)
		raw.Set(2) // parity stays 0 -> rootSub check-only clean
		c0 := hc.Counters()
		wakes = 0
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 20, 20))
		if hc.Counters() != c0 || wakes != 0 {
			t.Fatalf("paint/false-dirty flushed: %+v -> %+v wakes=%d", c0, hc.Counters(), wakes)
		}

		// Subtree non-ErrorBoundary unchanged check-only Computed clears subDirtyReconcile.
		subRaw := NewState(0)
		subParity := NewComputed(func(rc ReadContext) int { return subRaw.Get(rc) % 2 })
		subTree := Div(Func(func(cx *Cx) Element {
			_ = subParity.Get(cx)
			return Div().Style(NewStyle().Width(80).Height(40).Build())
		})).Style(NewStyle().Width(120).Height(80).Build())
		hcSub := newQueueFlushTestHeadless(t, subTree, 200, 120, &wakes)
		subRaw.Set(2)
		cSub0 := hcSub.Counters()
		wakes = 0
		hcSub.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		if hcSub.Counters() != cSub0 || wakes != 0 {
			t.Fatalf("subtree false-dirty flushed: %+v -> %+v wakes=%d", cSub0, hcSub.Counters(), wakes)
		}
		if hcSub.win.pipeline.tree.rootNode().dirty&subDirtyReconcile != 0 {
			t.Fatal("expected subDirtyReconcile cleared after false-dirty check")
		}
		hcSub.Frame()
		assertOracleClean(t, hcSub)
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("true_change_computed_check_only_root_and_subtree", func(t *testing.T) {
		// Root computedCheck (tree.rootSub) returning true.
		rRaw := NewState(0)
		rParity := NewComputed(func(rc ReadContext) int { return rRaw.Get(rc) % 2 })
		hcRoot := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(80).Build()), 120, 120, nil)
		rootSub := hcRoot.win.pipeline.tree.rootSub
		recRoot := rootSub.beginRecord()
		recRoot.record(&rParity.core)
		_ = rParity.Get(&computedContext{app: hcRoot.app})
		rootSub.commitRecord()
		c0 := hcRoot.Counters()
		rRaw.Set(1)
		if rootSub.state != computedCheck {
			t.Fatalf("expected rootSub.state=computedCheck, got %v", rootSub.state)
		}
		hcRoot.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if hcRoot.Counters().Renders != c0.Renders+1 || hcRoot.Counters().Paints != c0.Paints {
			t.Fatalf("root check-only true did not skipPaint flush: %+v -> %+v", c0, hcRoot.Counters())
		}
		hcRoot.Frame()
		assertOracleClean(t, hcRoot)

		// Verify invalidateSubtreeSubscriber increments fullDirtySeq when ancestor == root.
		seqBefore := hcRoot.win.pipeline.tree.fullDirtySeq
		rootNode := hcRoot.win.pipeline.tree.rootNode()
		hcRoot.win.pipeline.tree.invalidateSubtreeSubscriber(rootNode, rootNode, rootSub)
		if hcRoot.win.pipeline.tree.fullDirtySeq != seqBefore+1 || rootSub.state != computedDirty {
			t.Fatalf("invalidateSubtreeSubscriber root: seq=%d->%d state=%v", seqBefore, hcRoot.win.pipeline.tree.fullDirtySeq, rootSub.state)
		}
		hcRoot.Frame()
		assertOracleClean(t, hcRoot)

		// Subtree computedCheck returning true.
		sRaw := NewState(0)
		sParity := NewComputed(func(rc ReadContext) int { return sRaw.Get(rc) % 2 })
		hcSub := newQueueFlushTestHeadless(t, Div(Func(func(cx *Cx) Element {
			if sParity.Get(cx) == 1 {
				return Div().ID("s-odd").Style(NewStyle().Width(60).Height(60).Build())
			}
			return Div().ID("s-even").Style(NewStyle().Width(60).Height(60).Build())
		})).Style(NewStyle().Width(100).Height(100).Build()), 120, 120, nil)
		cs0 := hcSub.Counters()
		sRaw.Set(1)
		hcSub.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if hcSub.Counters().Renders != cs0.Renders+1 || hcSub.Counters().Paints != cs0.Paints {
			t.Fatalf("subtree check-only true did not skipPaint flush: %+v -> %+v", cs0, hcSub.Counters())
		}
		hcSub.Frame()
		assertOracleClean(t, hcSub)
	})

	t.Run("error_boundary_check_only_single_eval_and_three_recoveries", func(t *testing.T) {
		// Case 1: !failed boundary panics only on 2nd evaluation -> enters Fallback cleanly (Oracle off to count exact main evals).
		src1 := NewState(0)
		evals1 := 0
		comp1 := NewComputed(func(rc ReadContext) int {
			_ = src1.Get(rc)
			evals1++
			if evals1 == 2 {
				panic("eb-second-eval")
			}
			return evals1
		})
		fbEntered := false
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(ErrorBoundary(
				func(cx *Cx) Element {
					_ = comp1.Get(cx)
					return Div().Style(NewStyle().Width(80).Height(40).Build())
				},
				func(error, func()) Element {
					fbEntered = true
					return Text("fallback-1")
				},
			)).Style(NewStyle().Width(100).Height(100).Build()),
			Width:                120,
			Height:               100,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc1.Close)
		src1.Set(1)
		hc1.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !fbEntered || evals1 != 2 {
			t.Fatalf("eb case 1: fb=%v evals=%d, want true/2", fbEntered, evals1)
		}
		hc1.Frame()
		assertOracleClean(t, hc1)

		// Case 2: failed==true boundary double-error evaluates computed exactly +1.
		src2 := NewState(1)
		evals2 := 0
		comp2 := NewComputed(func(rc ReadContext) int {
			v := src2.Get(rc)
			evals2++
			if v == 2 {
				panic("eb-double-boom")
			}
			return v
		})
		var gotOuter error
		hc2 := newQueueFlushTestHeadless(t, ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("orig")) },
					func(error, func()) Element { return Text("inner-fb") },
				)
			},
			func(err error, _ func()) Element {
				gotOuter = err
				return Text("outer-fb")
			},
		), 120, 100, nil)
		innerEB := findFirstKind(hc2.win.pipeline.tree.rootNode().children[0], kindErrorBoundary)
		rec := innerEB.cold.buildSub.beginRecord()
		rec.record(&comp2.core)
		_ = comp2.Get(&computedContext{app: hc2.app})
		innerEB.cold.buildSub.commitRecord()
		evalsBefore := evals2
		src2.Set(2)
		innerEB.dirty &^= dirtyReconcile
		hc2.win.pipeline.tree.rootNode().dirty |= subDirtyReconcile
		hc2.win.input.markCommittedLogicalState(hc2.win.pipeline.tree.fullDirtySeq)
		hc2.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		var dbe boundaryDoubleError
		if !errors.As(gotOuter, &dbe) || evals2 != evalsBefore+1 {
			t.Fatalf("eb case 2: err=%v evals=%d->%d", gotOuter, evalsBefore, evals2)
		}
		hc2.Frame()
		assertOracleClean(t, hc2)

		// Case 3: 3 consecutive discrete flushes recovering layout errors do not trip maxErrorRecoveryRounds=2.
		recoverStep := NewState(0)
		hc3 := newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			v := recoverStep.Get(cx)
			return Div().Style(NewStyle().Width(80).Height(40).Build()).ID(string(rune('a' + v)))
		}), 120, 100, nil)
		for i := 1; i <= 3; i++ {
			recoverStep.Set(i)
			hc3.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		}
		hc3.Frame()
		assertOracleClean(t, hc3)
	})

	t.Run("empty_root_discrete_flush_and_oracle_visual_stale_guard", func(t *testing.T) {
		show := NewState(true)
		hc := newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			if show.Get(cx) {
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}
			return nil
		}), 120, 100, nil)
		hc.win.pipeline.tree.nodeErrors = append(hc.win.pipeline.tree.nodeErrors, errors.New("stale-err"))
		show.Set(false)
		hc.win.pipeline.viewWidth = 140
		c0 := hc.Counters()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		c1 := hc.Counters()
		if c1.Renders != c0.Renders+1 || c1.Paints != c0.Paints || !hc.win.pipeline.render.visualStale {
			t.Fatalf("empty root skipPaint: %+v -> %+v stale=%v", c0, c1, hc.win.pipeline.render.visualStale)
		}
		if len(hc.win.pipeline.tree.nodeErrors) != 0 {
			t.Fatalf("expected nodeErrors cleared on empty root skipPaint: %v", hc.win.pipeline.tree.nodeErrors)
		}
		// Second discrete input does not re-flush because lastWidth/Height/Scale synced.
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 10, 10))
		if hc.Counters().Renders != c1.Renders {
			t.Fatalf("empty root second input re-flushed: %d -> %d", c1.Renders, hc.Counters().Renders)
		}
		hc.Frame()
		if hc.Counters().Paints != c1.Paints+1 {
			t.Fatalf("expected Frame to clearEmptyFrame after skipPaint: %+v -> %+v", c1, hc.Counters())
		}
		assertOracleClean(t, hc)

		// True nil rootEl (rootNode()==nil) hits skipPaint empty-root branch in both main and Oracle.
		hcNil := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(60).Build()), 120, 100, nil)
		hcNil.win.pipeline.tree.nodeErrors = append(hcNil.win.pipeline.tree.nodeErrors, errors.New("stale-nil-err"))
		hcNil.win.pipeline.rootEl = nil
		hcNil.win.pipeline.tree.rootSub.state = computedDirty
		hcNil.win.pipeline.viewWidth = 140
		cn0 := hcNil.Counters()
		hcNil.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		cn1 := hcNil.Counters()
		if cn1.Renders != cn0.Renders+1 || cn1.Paints != cn0.Paints || !hcNil.win.pipeline.render.visualStale {
			t.Fatalf("true nil root skipPaint: %+v -> %+v stale=%v", cn0, cn1, hcNil.win.pipeline.render.visualStale)
		}
		if len(hcNil.win.pipeline.tree.nodeErrors) != 0 {
			t.Fatalf("expected nodeErrors cleared on true nil root skipPaint: %v", hcNil.win.pipeline.tree.nodeErrors)
		}
		hcNil.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 10, 10))
		if hcNil.Counters().Renders != cn1.Renders {
			t.Fatalf("true nil root second input re-flushed: %d -> %d", cn1.Renders, hcNil.Counters().Renders)
		}
		hcNil.Frame()
		if hcNil.Counters().Paints != cn1.Paints+1 {
			t.Fatalf("expected Frame to clearEmptyFrame after true nil root skipPaint: %+v -> %+v", cn1, hcNil.Counters())
		}
		assertOracleClean(t, hcNil)

		// compareTreesAndScenesWithMode(..., true) rejects !visualStale drift.
		mt := newTreeStore(NewApp())
		rt := newTreeStore(NewApp())
		mp := newFramePipeline(mt, nil)
		rp := newFramePipeline(rt, nil)
		mt.ids.dirty = false
		rt.ids.dirty = false
		mp.render.visualStale = false
		if err := compareTreesAndScenesWithMode(mp, rp, nil, true); err == nil || !strings.Contains(err.Error(), "visualStale") {
			t.Fatalf("expected visualStale mismatch error, got %v", err)
		}
		if resolveCheckOnlyDirtySubtree(mt, nil) {
			t.Fatal("resolveCheckOnlyDirtySubtree(nil) must return false")
		}
	})

	t.Run("flush_exit_boundaries_and_sync_post_hook", func(t *testing.T) {
		// Pre-flush drainAppWork calling Close/hide aborts cleanly.
		hcPre := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(80).Build()), 100, 100, nil)
		hcPre.win.app.postMu.Lock()
		hcPre.win.app.extPostQueue = append(hcPre.win.app.extPostQueue, hcPre.win.hide)
		hcPre.win.app.postMu.Unlock()
		hcPre.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !hcPre.win.hidden || hcPre.win.input.hasRetainedButtons() {
			t.Fatalf("pre-flush hide: hidden=%v retained=%v", hcPre.win.hidden, hcPre.win.input.hasRetainedButtons())
		}

		// Sync postHook Effect calling hide() during Batch exit sees flushDraining (no retained buttons).
		var hcHook *headlessCore
		trigger := NewState(false)
		shouldHideInEffect := false
		effectComp := Mount(func(ic *InitContext) *mountHookComp {
			Effect(ic, func(cx *Cx) func() {
				if trigger.Get(cx) && shouldHideInEffect {
					hcHook.win.hide()
				}
				return nil
			})
			return &mountHookComp{}
		})
		hcHook = newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			_ = trigger.Get(cx)
			return Column(
				Div().Style(NewStyle().Width(80).Height(80).Build()),
				effectComp,
			)
		}), 100, 100, nil)
		hcHook.win.app.postHook = func() { hcHook.win.app.drainPost() }
		hcHook.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		shouldHideInEffect = true
		trigger.Set(true)
		hcHook.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !hcHook.win.hidden || hcHook.win.input.hasRetainedButtons() {
			t.Fatalf("sync postHook Effect hide must not retain buttons: hidden=%v retained=%v", hcHook.win.hidden, hcHook.win.input.hasRetainedButtons())
		}

		// Post-flush extPost calling hide() sees flushDraining (no retained buttons).
		var hcExt *headlessCore
		extState := NewState(false)
		var extComp = Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				hcExt.win.app.postMu.Lock()
				hcExt.win.app.extPostQueue = append(hcExt.win.app.extPostQueue, hcExt.win.hide)
				hcExt.win.app.postMu.Unlock()
			}}
		})
		hcExt = newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			if extState.Get(cx) {
				return extComp
			}
			return Div().Style(NewStyle().Width(80).Height(80).Build())
		}), 100, 100, nil)
		hcExt.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		extState.Set(true)
		hcExt.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !hcExt.win.hidden || hcExt.win.input.hasRetainedButtons() {
			t.Fatalf("post-flush extPost hide must not retain buttons: hidden=%v retained=%v", hcExt.win.hidden, hcExt.win.input.hasRetainedButtons())
		}

		// Flush OnMount calling hide()->show() aborts outer discrete event.
		var hcHS *headlessCore
		hsState := NewState(false)
		downDelivered := 0
		hsComp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				hcHS.win.hide()
				hcHS.win.show()
			}}
		})
		hcHS = newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			var extra Element
			if hsState.Get(cx) {
				extra = hsComp
			}
			return Column(
				Div().Style(NewStyle().Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						downDelivered++
					}
					return true
				}),
				extra,
			)
		}), 100, 100, nil)
		hsState.Set(true)
		hcHS.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if downDelivered != 0 {
			t.Fatalf("expected outer Down aborted after flush hide->show, got %d", downDelivered)
		}
		hcHS.Frame()
		assertOracleClean(t, hcHS)
	})

	t.Run("right_click_popup_swallows_ghost_up", func(t *testing.T) {
		open := NewState(false)
		popupClicks := 0
		ghostUps := 0
		root := Func(func(cx *Cx) Element {
			var popup Element
			if open.Get(cx) {
				popup = Div().ID("popup").Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerUp && ev.Button == PointerButtonSecondary {
							ghostUps++
						}
						return false
					}).
					OnClick(func(*Cx) { popupClicks++ })
			}
			return Div(
				Div().ID("bg").Style(NewStyle().Width(100).Height(100).Build()).
					OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
						open.Set(true)
						return true
					}),
				popup,
			).Style(NewStyle().Width(100).Height(100).Build())
		})
		hc := newQueueFlushTestHeadless(t, root, 100, 100, nil)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonSecondary, 20, 20))
		if ghostUps != 0 {
			t.Fatalf("expected ghost Secondary Up swallowed, got %d", ghostUps)
		}
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 20, 20))
		if popupClicks != 1 {
			t.Fatalf("expected primary click to hit popup once, got %d", popupClicks)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})
}

func TestFlushAbortRetainedButtonsAndOrphanUp(t *testing.T) {
	t.Run("mouse_hide_retains_secondary_and_clears_flags", func(t *testing.T) {
		var hc *headlessCore
		state := NewState(false)
		ref := NewRef()
		wakes := 0
		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				hc.win.hide()
			}}
		})
		root := Func(func(cx *Cx) Element {
			var extra Element
			if state.Get(cx) {
				extra = comp
			}
			return Column(
				Div().Ref(ref).Style(NewStyle().Width(100).Height(80).
					Hover(NewStyle().Background(RGB(0x112233)).Build()).
					Active(NewStyle().Background(RGB(0x445566)).Build()).Build()).
					OnDrag(func(*Cx, DragEvent) {}),
				extra,
			)
		})
		hc = newQueueFlushTestHeadless(t, root, 120, 100, &wakes)
		// Press secondary and move to establish hover + dragActive, then primary Down triggers flushRunning -> hide().
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 50, 20))
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 50, 20))
		node := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
		state.Set(true)
		wakes = 0
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 50, 20))
		if node.flags&(flagHasActive|flagHasHover) != 0 || wakes == 0 {
			t.Fatalf("expected active/hover cleared and wake>0, flags=0x%x wakes=%d", node.flags, wakes)
		}
		if len(hc.win.input.pointers) != 1 || hc.win.input.pointers[0].retainedButtons != PointerButtonsSecondary {
			t.Fatalf("unexpected retained pointers: %+v", hc.win.input.pointers)
		}
		// Hidden non-release events and unknown pointer IDs are ignored.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 60, 20))
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 60, 20))
		hc.win.sendPointer(mouseEv(PointerLeave, PointerButtonNone, 60, 20))
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 99, Button: PointerButtonNone, Position: Point{10, 10}})
		// Single-button Cancel clears matching bit; ButtonNone Cancel clears all.
		hc.win.sendPointer(mouseEv(PointerCancel, PointerButtonPrimary, 50, 20))
		if !hc.win.input.hasRetainedButtons() {
			t.Fatal("non-matching Cancel must not clear retained Secondary")
		}
		hc.win.sendPointer(mouseEv(PointerCancel, PointerButtonNone, 50, 20))
		if hc.win.input.hasRetainedButtons() {
			t.Fatal("ButtonNone Cancel must clear retained buttons")
		}
		hc.win.show()
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("touch_dual_finger_button_none_direct_and_queued", func(t *testing.T) {
		for _, queued := range []bool{false, true} {
			name := "direct"
			if queued {
				name = "queued"
			}
			t.Run(name, func(t *testing.T) {
				var hc *headlessCore
				state := NewState(false)
				comp := Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(*Cx) {
						hc.win.hide()
					}}
				})
				root := Func(func(cx *Cx) Element {
					var extra Element
					if state.Get(cx) {
						extra = comp
					}
					return Column(Div().Style(NewStyle().Width(100).Height(80).Build()), extra)
				})
				hc = newQueueFlushTestHeadless(t, root, 120, 100, nil)
				hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Button: PointerButtonNone, Position: Point{10, 10}})
				hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 2, Button: PointerButtonNone, Position: Point{20, 20}})
				state.Set(true)
				hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Button: PointerButtonNone, Position: Point{10, 10}})
				if !hc.win.input.primaryTouchActive {
					t.Fatal("expected primaryTouchActive==true while Touch(2) is retained")
				}
				up2 := PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 2, Button: PointerButtonNone, Position: Point{20, 20}}
				if queued {
					hc.win.pipeline.producingFrame = true
					hc.win.sendPointer(up2)
					hc.win.pipeline.producingFrame = false
					hc.win.drainPendingInputsAtSafeExit()
				} else {
					hc.win.sendPointer(up2)
				}
				if len(hc.win.input.pointers) != 0 || hc.win.input.primaryTouchActive {
					t.Fatalf("expected retained touch cleared, pointers=%+v primaryTouchActive=%v", hc.win.input.pointers, hc.win.input.primaryTouchActive)
				}
				hc.win.show()
				hc.Frame()
				assertOracleClean(t, hc)
			})
		}
	})

	t.Run("hide_queued_up_then_show_and_orphan_secondary_up", func(t *testing.T) {
		var hc *headlessCore
		state := NewState(false)
		var ups []PointerButton
		var menuCalls int
		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				hc.win.hide()
			}}
		})
		root := Func(func(cx *Cx) Element {
			var extra Element
			if state.Get(cx) {
				extra = comp
			}
			return Column(
				Div().Style(NewStyle().Width(120).Height(80).Build()).
					OnContextMenu(func(*Cx, ContextMenuEvent) bool {
						menuCalls++
						return true
					}).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerUp {
							ups = append(ups, ev.Button)
						}
						return true
					}),
				extra,
			)
		})
		hc = newQueueFlushTestHeadless(t, root, 160, 120, nil)
		// Establish Secondary + Primary, abort flush on hide() to retain Secondary.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 20, 20))
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 20, 20))
		state.Set(true)
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 20, 20))
		// Queue a release while hidden, then show() discards retained + queue.
		hc.win.pipeline.producingFrame = true
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonSecondary, 90, 90))
		hc.win.pipeline.producingFrame = false
		hc.win.show()
		if hc.win.input.hasRetainedButtons() || hc.win.input.hasPendingWork() {
			t.Fatal("show() must clear retained buttons and queued inputs")
		}
		// New Primary Down creates a new session, then late stale Secondary Up arrives.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 30, 30))
		lastPosBefore := hc.win.input.pointers[0].lastPos
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonSecondary, 99, 99))
		if len(ups) != 0 || menuCalls != 0 {
			t.Fatalf("orphan Secondary Up leaked: ups=%v menu=%d", ups, menuCalls)
		}
		if hc.win.input.pointers[0].lastPos != lastPosBefore {
			t.Fatalf("orphan Secondary Up polluted lastPos: %+v -> %+v", lastPosBefore, hc.win.input.pointers[0].lastPos)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 30, 30))
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("non_flush_running_hide_deactivate_close_do_not_retain", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 120, 100, nil)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		hc.win.input.flush.phase = flushDraining
		hc.win.hide()
		if hc.win.input.hasRetainedButtons() || !hc.win.input.flush.aborted {
			t.Fatalf("flushDraining hide: retained=%v aborted=%v", hc.win.input.hasRetainedButtons(), hc.win.input.flush.aborted)
		}
		hc.win.input.flush = discreteFlushState{}
		hc.win.show()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		hc.win.setActive(false)
		if hc.win.input.hasRetainedButtons() {
			t.Fatal("setActive(false) must not retain buttons")
		}
		hc.win.setActive(true)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		hc.Close()
		if hc.win.input.hasRetainedButtons() {
			t.Fatal("Close must not retain buttons")
		}
	})
}
