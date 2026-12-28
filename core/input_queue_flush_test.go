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
		hc.win.setOnNeedsFrame(func() { *wakeCount++ })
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

func mouseMoveMod(x, y float32, mod Modifiers) PointerEvent {
	ev := mouseEv(PointerMove, PointerButtonNone, x, y)
	ev.Modifiers = mod
	return ev
}

func alternatingMod(i int) Modifiers {
	if i%2 == 1 {
		return ModifierShift
	}
	return ModifierNone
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
				hc.win.sendPointer(mouseMoveMod(1, 1, ModifierShift))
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
				hc.win.sendPointer(mouseMoveMod(3, 3, ModifierShift))
				inProtected = false
			}
		}
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
			if !queuedPost {
				queuedPost = true
				inProtected = true
				hc.win.sendPointer(mouseMoveMod(5, 5, ModifierShift))
				inProtected = false
			}
		})

		trigger.Set(true)
		bg.Set(RGB(0x445566))
		hc.Frame()

		// Also queue during prepareDiscreteInput -> drainAppWork -> extPost.
		trigger.Set(false)
		hc.win.app.postExternal(func() {
			if !queuedExtPost {
				queuedExtPost = true
				inProtected = true
				hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 6, 6))
				inProtected = false
			}
		})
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
							hc.win.sendPointer(mouseMoveMod(float32(i), 10, alternatingMod(i)))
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
				for i := range 257 {
					idx := i
					hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
						switch idx {
						case 0:
							order = append(order, "post0")
							hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 40, 40))
						case 256:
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
		hc.win.sendPointer(mouseMoveMod(20, 20, ModifierShift))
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
			hc.win.sendPointer(mouseMoveMod(30, 30, ModifierShift))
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

		// releasePointer safe exit (idle dispatchDepth==0) flushes inputs queued inside onLost.
		var hcRel *headlessCore
		var savedHandle CaptureHandle
		var relReplayed []Point
		relRef := NewRef()
		relRoot := Div().Ref(relRef).Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				savedHandle = cx.CapturePointer(relRef.NodeID(), ev.PointerID, func(*Cx) {
					if len(relReplayed) != 0 {
						t.Fatalf("onLost reentrant Move delivered synchronously: %v", relReplayed)
					}
					hcRel.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 75, 45))
				})
			}
			if ev.Phase == PointerMove {
				relReplayed = append(relReplayed, ev.Position)
			}
			return true
		})
		hcRel = newQueueFlushTestHeadless(t, relRoot, 200, 120, nil)
		hcRel.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 15, 15))
		if !savedHandle.Valid() {
			t.Fatal("expected valid capture handle for releasePointer safe-exit test")
		}
		hcRel.win.releasePointer(savedHandle)
		if !slices.Equal(relReplayed, []Point{{75, 45}}) || hcRel.win.input.hasPendingWork() {
			t.Fatalf("releasePointer safe exit: replayed=%v pending=%v", relReplayed, hcRel.win.input.hasPendingWork())
		}
		hcRel.Frame()
		assertOracleClean(t, hcRel)

		// hide() postEvents callback legally re-shows and queues input -> flushPostAndPendingAtSafeExit drains it.
		replayed = nil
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
		hc.win.input.queue.events = append(hc.win.input.queue.events, pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 1, 1)})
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
		hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 11)})
		hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseMoveMod(12, 12, ModifierShift)})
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
		newOverflowWindow := func(count int, moves *int) *headlessCore {
			var hc *headlessCore
			trigger := NewState(false)
			root := Func(func(cx *Cx) Element {
				if trigger.Get(cx) {
					for i := range count {
						hc.win.sendPointer(mouseMoveMod(float32(i%100), 10, alternatingMod(i)))
					}
				}
				return Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerMove {
						*moves++
					}
					return true
				})
			})
			hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
			trigger.Set(true)
			hc.Frame()
			return hc
		}

		// 1024 exact boundary: first frame drains 64, leaves 960, full drain yields exactly 1024 with 0 errors.
		moves1024 := 0
		hc1024 := newOverflowWindow(1024, &moves1024)
		if len(hc1024.Errors()) != 0 {
			t.Fatalf("1024 inputs unexpectedly overflowed: %v", hc1024.Errors())
		}
		rem1024 := len(hc1024.win.input.queue.events) - hc1024.win.input.queue.head
		if moves1024 != 64 || rem1024 != 960 {
			t.Fatalf("1024 first frame: moves=%d rem=%d, want 64/960", moves1024, rem1024)
		}
		for hc1024.win.input.hasPendingWork() {
			hc1024.Frame()
		}
		if moves1024 != 1024 || len(hc1024.Errors()) != 0 {
			t.Fatalf("1024 total drained: moves=%d errs=%v, want 1024/empty", moves1024, hc1024.Errors())
		}
		assertOracleClean(t, hc1024)

		// 1025 exact overflow boundary records a single diagnostic.
		moves1025 := 0
		hc1025 := newOverflowWindow(1025, &moves1025)
		assertPendingOverflowSingle(t, hc1025.Errors())
		if len(hc1025.win.pipeline.tree.nodeErrors) != 0 {
			t.Fatalf("1025 overflow leaked into nodeErrors: %v", hc1025.win.pipeline.tree.nodeErrors)
		}
		assertOracleClean(t, hc1025)

		// 1500 overflow records a single diagnostic and new stream recovers cleanly.
		moves1500 := 0
		hc1500 := newOverflowWindow(1500, &moves1500)
		assertPendingOverflowSingle(t, hc1500.Errors())
		if len(hc1500.win.pipeline.tree.nodeErrors) != 0 {
			t.Fatalf("1500 overflow leaked into nodeErrors: %v", hc1500.win.pipeline.tree.nodeErrors)
		}
		moves1500 = 0
		hc1500.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 5, 5))
		if moves1500 != 1 {
			t.Fatalf("post-overflow moves=%d, want 1", moves1500)
		}
		assertOracleClean(t, hc1500)
	})

	t.Run("overflow_during_active_drag_capture", func(t *testing.T) {
		// Active capture overflow sets activeAborted and fires onLost.
		var hcCap *headlessCore
		ref := NewRef()
		lost := 0
		capRoot := Div().Ref(ref).Style(NewStyle().Width(120).Height(80).Build()).
			OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { lost++ })
				}
				if ev.Phase == PointerMove && ev.Position.X == 50 {
					for i := range 1025 {
						hcCap.win.sendPointer(mouseMoveMod(float32(i%50), 10, alternatingMod(i)))
					}
					if !hcCap.win.input.activeAborted {
						t.Fatal("expected activeAborted set on overflow during active capture")
					}
				}
				return true
			})
		hcCap = newQueueFlushTestHeadless(t, capRoot, 200, 120, nil)
		hcCap.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		hcCap.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 50, 10))
		if lost != 1 {
			t.Fatalf("expected capture lost on overflow, got %d", lost)
		}
		assertPendingOverflowSingle(t, hcCap.Errors())
		hcCap.Frame()
		assertOracleClean(t, hcCap)

		// Active drag overflow (no capture) verifies DragStart, activeAborted inside DragMove, and DragCancel.
		var hcDrag *headlessCore
		dragStarted := false
		dragCanceled := false
		sawAborted := false
		dragRoot := Div().Style(NewStyle().Width(120).Height(80).Build()).
			OnDrag(func(_ *Cx, ev DragEvent) {
				switch ev.Phase {
				case DragStart:
					dragStarted = true
				case DragMove:
					if ev.Position.X == 30 {
						for i := range 1025 {
							hcDrag.win.sendPointer(mouseMoveMod(float32(i%50), 10, alternatingMod(i)))
						}
						sawAborted = hcDrag.win.input.activeAborted
					}
				case DragCancel:
					dragCanceled = true
				}
			})
		hcDrag = newQueueFlushTestHeadless(t, dragRoot, 200, 120, nil)
		hcDrag.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		hcDrag.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 10))
		if !dragStarted {
			t.Fatal("expected dragStarted before overflow move")
		}
		hcDrag.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 10))
		if !sawAborted || !dragCanceled {
			t.Fatalf("active drag overflow: sawAborted=%v dragCanceled=%v, want true/true", sawAborted, dragCanceled)
		}
		assertPendingOverflowSingle(t, hcDrag.Errors())
		hcDrag.Frame()
		assertOracleClean(t, hcDrag)
	})

	t.Run("overflow_during_flush_mount_and_push_front_full", func(t *testing.T) {
		var hc *headlessCore
		state := NewState(false)
		downSeen := 0
		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				for i := range maxPendingInputsCap + 1 {
					hc.win.sendPointer(mouseMoveMod(float32(i%50), 10, alternatingMod(i)))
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
			hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseMoveMod(float32(i%50), 10, alternatingMod(i))})
		}
		hc.win.input.pushFrontPendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonPrimary, 10, 10)})
		if !hc.win.input.queue.overflow {
			t.Fatal("pushFrontPendingInput on full queue must trigger overflow")
		}
		hc.win.drainPendingInputsAtSafeExit()
		assertPendingOverflowSingle(t, hc.Errors())
	})

	t.Run("overflow_then_close_preserves_diagnostic", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(80).Build()), 100, 100, nil)
		for i := range maxPendingInputsCap + 1 {
			hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseMoveMod(float32(i%50), 10, alternatingMod(i))})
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
				wakes = 0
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
		hc2.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 30)})
		hc2.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseMoveMod(40, 40, ModifierShift)})
		wakes = 0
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

		// 3a. runFrame Stage 1 postEvents panic with lingering postEvents and pendingInputs wakes.
		hc.win.input.clearPendingInputsSlice()
		hc.win.pipeline.lifecycle.postEvents = []func(){
			func() { panic("boom-post") },
			func() {},
		}
		hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 50, 50)})
		wakes = 0
		if !recoverPanic(hc.win.pipeline.runFrame) {
			t.Fatal("expected runFrame Stage 1 postEvents panic")
		}
		if wakes == 0 || !hc.win.pipeline.lifecycle.hasPostEvents() || !hc.win.input.hasPendingInputs() {
			t.Fatalf("runFrame postEvents panic: wakes=%d hasPost=%v hasPending=%v", wakes, hc.win.pipeline.lifecycle.hasPostEvents(), hc.win.input.hasPendingInputs())
		}
		hc.Frame()

		// 3b. Tail postEvent panic isolated via flushPostEventsIfSafe wakes with only pendingInputs remaining.
		hc.win.input.clearPendingInputsSlice()
		hc.win.pipeline.lifecycle.postEvents = []func(){
			func() { panic("boom-post-tail") },
		}
		hc.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 55, 55)})
		wakes = 0
		if !recoverPanic(hc.win.flushPostEventsIfSafe) {
			t.Fatal("expected tail postEvent panic")
		}
		if hc.win.pipeline.lifecycle.hasPostEvents() || !hc.win.input.hasPendingInputs() || wakes == 0 {
			t.Fatalf("tail postEvent panic: hasPost=%v hasPending=%v wakes=%d", hc.win.pipeline.lifecycle.hasPostEvents(), hc.win.input.hasPendingInputs(), wakes)
		}
		hc.Frame()

		// 4. prepareDiscreteInput flush panic clears flush state and wakes.
		st := NewState(false)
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
		wakes = 0
		if !recoverPanic(func() { hc3.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10)) }) {
			t.Fatal("expected flush panic")
		}
		if hc3.win.input.flush.phase != flushIdle || wakes == 0 {
			t.Fatalf("flush panic: phase=%v wakes=%d", hc3.win.input.flush.phase, wakes)
		}

		// 5. runSyncFrame panic wakes when pending inputs remain.
		syncPanic := NewState(false)
		syncRoot := Func(func(cx *Cx) Element {
			if syncPanic.Get(cx) {
				panic("boom-sync-frame")
			}
			return Div().Style(NewStyle().Width(80).Height(80).Build())
		})
		hcSync := newQueueFlushTestHeadless(t, syncRoot, 120, 100, &wakes)
		syncPanic.Set(true)
		hcSync.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 12, 12)})
		wakes = 0
		if !recoverPanic(func() { hcSync.win.pipeline.runSyncFrame(syncRoot, 120, 100, 1) }) {
			t.Fatal("expected runSyncFrame panic")
		}
		if wakes == 0 || !hcSync.win.input.hasPendingInputs() {
			t.Fatalf("runSyncFrame panic: wakes=%d pending=%v", wakes, hcSync.win.input.hasPendingInputs())
		}

		// 6. Stage 3 replay extPost Close() exits runFrame cleanly without waking closed window.
		var hcStage3 *headlessCore
		hcStage3 = newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove && ev.Position.X == 14 {
				hcStage3.win.app.postExternal(hcStage3.Close)
			}
			return true
		}), 120, 100, &wakes)
		hcStage3.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 14, 14)})
		wakes = 0
		hcStage3.win.pipeline.runFrame()
		if !hcStage3.isClosed() || wakes != 0 {
			t.Fatalf("stage3 extPost close: closed=%v wakes=%d, want true/0", hcStage3.isClosed(), wakes)
		}

		// 7. End-to-end Leave(NaN) falls back to lastPos and Cancel(NaN) falls back to (0,0).
		var gotLeave, gotCancel Point
		sawLeave, sawCancel := false, false
		hcFallback := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			switch ev.Phase {
			case PointerLeave:
				sawLeave = true
				gotLeave = ev.Position
			case PointerCancel:
				sawCancel = true
				gotCancel = ev.Position
			}
			return true
		}), 120, 100, nil)
		nan := float32(math.NaN())
		hcFallback.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 33, 44))
		hcFallback.win.sendPointer(mouseEv(PointerLeave, PointerButtonNone, nan, nan))
		hcFallback.win.sendPointer(mouseEv(PointerCancel, PointerButtonNone, nan, nan))
		hcFallback.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 9, Button: PointerButtonNone, Position: Point{X: nan, Y: nan}})
		if !sawLeave || gotLeave != (Point{33, 44}) || !sawCancel || gotCancel != (Point{0, 0}) {
			t.Fatalf("NaN fallback: leave=(%v,%+v) cancel=(%v,%+v), want (true,{33 44}) (true,{0 0})", sawLeave, gotLeave, sawCancel, gotCancel)
		}
		hcFallback.Frame()
		assertOracleClean(t, hcFallback)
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
		if !hc.win.pipeline.render.visualStale || wakes != 1 {
			t.Fatalf("expected visualStale=true and exactly 1 wake, got stale=%v wakes=%d", hc.win.pipeline.render.visualStale, wakes)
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
		stage := NewState(0)
		var stageHits []int
		dirtyOnMount := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				stage.Set(2)
			}}
		})
		hcCommit := newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			s := stage.Get(cx)
			var extra Element
			if s == 1 {
				extra = dirtyOnMount
			}
			return Column(
				Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						stageHits = append(stageHits, s)
					}
					return true
				}),
				extra,
			)
		}), 200, 120, nil)
		stage.Set(1)
		hcCommit.Frame()
		if hcCommit.win.input.lastFlushedFullDirtySeq == hcCommit.win.pipeline.tree.fullDirtySeq {
			t.Fatal("expected commit-time OnMount dirtied fullDirtySeq after Frame")
		}
		rBefore := hcCommit.Counters().Renders
		hcCommit.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if hcCommit.Counters().Renders != rBefore+1 || !slices.Equal(stageHits, []int{2}) {
			t.Fatalf("commit-dirty followup: renders=%d->%d stageHits=%v, want +1/[2]", rBefore, hcCommit.Counters().Renders, stageHits)
		}
		hcCommit.Frame()
		assertOracleClean(t, hcCommit)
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

		// Case 3: 3 consecutive discrete flushes recovering ErrorBoundary layout errors stay within maxErrorRecoveryRounds=2.
		recoverStep := NewState(0)
		recoveries := 0
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				v := recoverStep.Get(cx)
				return ErrorBoundary(
					func(*Cx) Element {
						if v > 0 {
							return Text("boom")
						}
						return Div().Style(NewStyle().Width(80).Height(40).Build())
					},
					func(error, func()) Element {
						return Div().Style(NewStyle().Width(80).Height(40).Build())
					},
				).ResetKey(v).OnError(func(error) { recoveries++ })
			}),
			Width:                120,
			Height:               100,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc3.Close)
		hc3.win.pipeline.tree.leafMeasureHook = func(NodeID, layout.Size[float32], layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			panic("layout-boom")
		}
		c3 := hc3.Counters()
		for i := 1; i <= 3; i++ {
			recoverStep.Set(i)
			hc3.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
			if hc3.win.pipeline.frameRecoveryRounds != 1 {
				t.Fatalf("recovery round %d: frameRecoveryRounds=%d, want 1", i, hc3.win.pipeline.frameRecoveryRounds)
			}
		}
		c3After := hc3.Counters()
		if recoveries != 3 || c3After.Renders != c3.Renders+3 || c3After.Paints != c3.Paints {
			t.Fatalf("3 recoveries: count=%d counters %+v -> %+v", recoveries, c3, c3After)
		}
		hc3.Frame()
		if hc3.win.pipeline.frameRecoveryRounds != 0 || hc3.Counters().Paints != c3.Paints+1 || recoveries != 3 {
			t.Fatalf("post-Frame recovery: rounds=%d paints=%d->%d count=%d", hc3.win.pipeline.frameRecoveryRounds, c3.Paints, hc3.Counters().Paints, recoveries)
		}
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
		// White-box nil-tree subscriber guard and compareNodeHotWithMode dirty mask behavior.
		(&nodeSubscriber{}).onInvalidate(nil, true)
		mn := &RenderNode{kind: kindDiv, dirty: dirtyPaint | subDirtyPaint}
		rn := &RenderNode{kind: kindDiv}
		if err := compareNodeHotWithMode("root", mn, rn, 0, 0, true); err != nil {
			t.Fatalf("skipPaint must ignore dirtyPaint/subDirtyPaint, got %v", err)
		}
		mn.dirty = dirtyLayout
		if err := compareNodeHotWithMode("root", mn, rn, 0, 0, true); err == nil {
			t.Fatal("skipPaint must still detect dirtyLayout mismatch")
		}
	})

	t.Run("flush_exit_boundaries_and_sync_post_hook", func(t *testing.T) {
		// Pre-flush drainAppWork calling Close/hide aborts cleanly.
		hcPre := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(80).Height(80).Build()), 100, 100, nil)
		hcPre.win.app.postExternal(hcPre.win.hide)
		hcPre.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if !hcPre.win.hidden || hcPre.win.input.hasRetainedButtons() {
			t.Fatalf("pre-flush hide: hidden=%v retained=%v", hcPre.win.hidden, hcPre.win.input.hasRetainedButtons())
		}

		// Sync postHook Effect calling hide() during Batch exit sees flushDraining (no retained buttons).
		var hcHook *headlessCore
		mountEff := NewState(false)
		effectRan := false
		observedInPostHook := false
		observedPhase := flushIdle
		effectComp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(cx *Cx) {
				Effect(cx, func(*Cx) func() {
					effectRan = true
					observedInPostHook = hcHook.win.app.inPostHook
					observedPhase = hcHook.win.input.flush.phase
					hcHook.win.hide()
					return nil
				})
			}}
		})
		hcHook = newQueueFlushTestHeadless(t, Func(func(cx *Cx) Element {
			var extra Element
			if mountEff.Get(cx) {
				extra = effectComp
			}
			return Column(
				Div().Style(NewStyle().Width(80).Height(80).Build()),
				extra,
			)
		}), 100, 100, nil)
		hcHook.win.sendPointer(mouseEv(PointerDown, PointerButtonSecondary, 10, 10))
		mountEff.Set(true)
		hcHook.win.app.postHook = func() { hcHook.win.app.drainPost() }
		rHook0 := hcHook.Counters().Renders
		hcHook.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		if hcHook.Counters().Renders != rHook0+1 || !effectRan || !observedInPostHook || observedPhase != flushDraining || !hcHook.win.hidden || hcHook.win.input.hasRetainedButtons() {
			t.Fatalf("sync postHook Effect hide: renders=%d->%d ran=%v inPostHook=%v phase=%v hidden=%v retained=%v",
				rHook0, hcHook.Counters().Renders, effectRan, observedInPostHook, observedPhase, hcHook.win.hidden, hcHook.win.input.hasRetainedButtons())
		}

		// Post-flush extPost calling hide() sees flushDraining (no retained buttons).
		var hcExt *headlessCore
		extState := NewState(false)
		var extComp = Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				hcExt.win.app.postExternal(hcExt.win.hide)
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

func TestPendingInputQueuePointerMoveCoalescingAndTurnaround(t *testing.T) {
	t.Run("2000_same_stream_moves_single_slot_and_full_1024_coalesces_before_overflow", func(t *testing.T) {
		var hc *headlessCore
		trigger := NewState(false)
		var seen []Point
		root := Func(func(cx *Cx) Element {
			if trigger.Get(cx) {
				for i := range 2000 {
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, float32(i%100), 10))
				}
			}
			return Div().Style(NewStyle().Width(120).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					seen = append(seen, ev.Position)
				}
				return true
			})
		})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
		trigger.Set(true)
		hc.Frame()
		if len(hc.Errors()) != 0 {
			t.Fatalf("2000 coalesced moves unexpectedly errored: %v", hc.Errors())
		}
		if !slices.Equal(seen, []Point{{X: 99, Y: 10}}) {
			t.Fatalf("seen = %v, want [{99 10}]", seen)
		}

		// Fill queue to exact 1024 entries ending in a PointerMove, then coalesce one more
		// same-stream Move without overflowing; an incompatible Move triggers real overflow.
		r := &hc.win.input
		for i := range maxPendingInputsCap {
			r.enqueuePendingInput(pendingInput{
				kind:    inputKindPointer,
				pointer: mouseMoveMod(float32(i%50), 10, alternatingMod(i)),
			})
		}
		if r.queue.overflow || len(r.queue.events)-r.queue.head != maxPendingInputsCap {
			t.Fatalf("pre-coalesce state: overflow=%v len=%d", r.queue.overflow, len(r.queue.events)-r.queue.head)
		}
		tailMod := alternatingMod(maxPendingInputsCap - 1)
		r.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: mouseMoveMod(77, 12, tailMod),
		})
		if r.queue.overflow || len(r.queue.events)-r.queue.head != maxPendingInputsCap {
			t.Fatalf("coalesce at 1024 cap failed: overflow=%v len=%d", r.queue.overflow, len(r.queue.events)-r.queue.head)
		}
		if got := r.queue.events[len(r.queue.events)-1].pointer.Position; got != (Point{X: 77, Y: 12}) {
			t.Fatalf("coalesced tail pos = %+v, want {77 12}", got)
		}
		// Non-coalesceable Move at full 1024 overflows.
		otherMod := ModifierControl
		r.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: mouseMoveMod(88, 12, otherMod),
		})
		if !r.queue.overflow {
			t.Fatal("expected overflow on non-coalesceable 1025th input")
		}
		hc.win.drainPendingInputsAtSafeExit()
		assertPendingOverflowSingle(t, hc.Errors())
	})

	t.Run("active_down_anchor_and_nested_restore_down_anchor", func(t *testing.T) {
		var hc *headlessCore
		var dragPhases []DragPhase
		var seenMoves []Point
		root := Div().Style(NewStyle().Width(120).Height(80).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					// Reentrant Out -> In turnaround while activeDownAnchor is set must NOT coalesce.
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 30, 10))
					hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 11, 10))
				}
				if ev.Phase == PointerMove {
					seenMoves = append(seenMoves, ev.Position)
				}
				return false
			}).
			OnDrag(func(_ *Cx, ev DragEvent) {
				dragPhases = append(dragPhases, ev.Phase)
			})
		hc = newQueueFlushTestHeadless(t, root, 200, 120, nil)
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		wantMoves := []Point{{X: 30, Y: 10}, {X: 11, Y: 10}}
		if !slices.Equal(seenMoves, wantMoves) {
			t.Fatalf("activeDownAnchor turnaround moves = %v, want %v", seenMoves, wantMoves)
		}
		if len(dragPhases) == 0 || dragPhases[0] != DragStart {
			t.Fatalf("expected DragStart preserved across Out->In turnaround, got %v", dragPhases)
		}
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 11, 10))

		// Verify nested Down restores outer activeDownAnchor cleanly.
		r := &hc.win.input
		outer := downAnchor{valid: true, pointerID: MousePointerID, typ: PointerMouse, button: PointerButtonPrimary, pos: Point{X: 5, Y: 5}}
		r.activeDownAnchor = outer
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 40, 40))
		if r.activeDownAnchor != outer {
			t.Fatalf("nested dispatchPointerSync failed to restore outer downAnchor: got %+v, want %+v", r.activeDownAnchor, outer)
		}
		r.restoreDownAnchor(downAnchor{})
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 40, 40))
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("drag_pending_child_consumed_turnaround_preserves_second_out", func(t *testing.T) {
		var dragPhases []DragPhase
		root := Div().Style(NewStyle().Width(120).Height(80).Build()).
			OnDrag(func(_ *Cx, ev DragEvent) {
				dragPhases = append(dragPhases, ev.Phase)
			}).
			Children(
				// Child 40x40 consumes PointerMove (preventing dragStart while inside child)
				// without consuming PointerDown (so parent establishes dragPending).
				Div().Style(NewStyle().Width(40).Height(40).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						return ev.Phase == PointerMove
					}),
			)
		hc := newQueueFlushTestHeadless(t, root, 200, 120, nil)
		// Establish dragPending via idle primary Down at (10,10) inside child.
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 10, 10))
		r := &hc.win.input
		// Enqueue busy burst: (30,10) [Out, inside child] -> (11,10) [In] -> (50,10) [Out, outside child] -> (11,10) [In].
		// Because dragPending is a conditional drag-start anchor, the earlier (30,10) must NOT allow
		// coalescing away (50,10) when (11,10) follows.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 50, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 3 || r.queue.events[1].pointer.Position != (Point{X: 50, Y: 10}) {
			t.Fatalf("second Out (50,10) must not be coalesced under dragPending: len=%d events=%+v", len(r.queue.events), r.queue.events)
		}
		hc.win.drainPendingInputsAtSafeExit()
		if len(dragPhases) == 0 || dragPhases[0] != DragStart {
			t.Fatalf("expected DragStart from preserved (50,10) after child consumed (30,10), got %v", dragPhases)
		}
		// Once dragActive, subsequent Out->In turnarounds coalesce freely.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 60, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 1 {
			t.Fatalf("dragActive should allow Out->In coalescing: len=%d, want 1", len(r.queue.events))
		}
		r.clearPendingInputsSlice()
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 11, 10))

		// Queued unpaired Primary Down and activeDownAnchor(Primary) also refuse second Out->In coalescing.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonPrimary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 50, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 4 || r.queue.events[2].pointer.Position != (Point{X: 50, Y: 10}) {
			t.Fatalf("queued primary PointerDown must preserve second Out (50,10): len=%d", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		r.activeDownAnchor = downAnchor{valid: true, pointerID: MousePointerID, typ: PointerMouse, button: PointerButtonPrimary, pos: Point{X: 10, Y: 10}}
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 50, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 3 || r.queue.events[1].pointer.Position != (Point{X: 50, Y: 10}) {
			t.Fatalf("activeDownAnchor(Primary) must preserve second Out (50,10): len=%d", len(r.queue.events))
		}
		r.activeDownAnchor = downAnchor{}
		r.clearPendingInputsSlice()
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("secondary_press_dual_slots_independent_and_closed_slot", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(120).Height(80).Build()), 200, 120, nil)
		r := &hc.win.input
		sessIdx := r.ensureSessionIdx(MousePointerID, PointerMouse)
		sess := &r.pointers[sessIdx]
		// Slot 0 (Primary) anchor at (10,10), Slot 1 (Secondary) anchor at (60,60).
		sess.secondary.setPending(PointerButtonPrimary, 1, Point{X: 10, Y: 10})
		sess.secondary.setPending(PointerButtonSecondary, 1, Point{X: 60, Y: 60})

		// Out->In for Slot 0 only (55,60 is within threshold of (60,60)? distSq=25>=16, wait use (61,60) for in-slot-1):
		// Move1=(30,10) is Out for Slot0(10,10) & Out for Slot1(60,60).
		// Move2=(11,10) is In for Slot0(10,10) -> must NOT coalesce because Slot 0 is open.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 2 {
			t.Fatalf("slot 0 pending Out->In must not coalesce: len=%d", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		// Close Slot 0 via queued Primary Up; Slot 0 Out->In now coalesces, while Slot 1 Out->In still protected.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerUp, PointerButtonPrimary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 2 {
			t.Fatalf("closed slot 0 should allow coalesce: len=%d, want 2", len(r.queue.events))
		}
		// Now Out->In for open Slot 1 (anchor (60,60)): tail (11,10) is Out for Slot1, next (61,60) is In for Slot1 -> refused!
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 61, 60)})
		if len(r.queue.events) != 3 {
			t.Fatalf("open slot 1 Out->In must not coalesce: len=%d, want 3", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		// Unconditional cancel anchors (secondary.pending, queued non-primary Down, and non-primary activeDownAnchor)
		// still allow subsequent Out->In coalescing when an earlier out-of-threshold move witness is queued.
		sess.secondary.clearAllPending()
		sess.secondary.setPending(PointerButtonSecondary, 1, Point{X: 10, Y: 10})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 35, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 12, 10)})
		if len(r.queue.events) != 2 {
			t.Fatalf("secondary.pending prior witness should allow second Out->In coalesce: len=%d, want 2", len(r.queue.events))
		}
		r.clearPendingInputsSlice()
		sess.secondary.clearAllPending()

		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonSecondary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 35, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 12, 10)})
		if len(r.queue.events) != 3 {
			t.Fatalf("queued non-primary Down prior witness should allow second Out->In coalesce: len=%d, want 3", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		r.activeDownAnchor = downAnchor{valid: true, pointerID: MousePointerID, typ: PointerMouse, button: PointerButtonSecondary, pos: Point{X: 10, Y: 10}}
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 35, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 12, 10)})
		if len(r.queue.events) != 2 {
			t.Fatalf("non-primary activeDownAnchor prior witness should allow second Out->In coalesce: len=%d, want 2", len(r.queue.events))
		}
		r.activeDownAnchor = downAnchor{}
		r.clearPendingInputsSlice()
	})

	t.Run("pointer_leave_never_closes_anchor_and_cancel_semantics", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(120).Height(80).Build()), 200, 120, nil)
		r := &hc.win.input

		// Queued Down + PointerLeave + Move(Out) + Move(In): Leave goes to default and must NOT close Down.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonPrimary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerLeave, PointerButtonNone, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 4 {
			t.Fatalf("PointerLeave must not close Down anchor: len=%d, want 4", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		// Single-button Cancel closes only that button; full Cancel (ButtonNone) closes all prior anchors.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonPrimary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerCancel, PointerButtonPrimary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 3 {
			t.Fatalf("single-button Cancel should close matching Down anchor: len=%d, want 3", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonSecondary, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerCancel, PointerButtonNone, 10, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 3 {
			t.Fatalf("full Cancel should close all prior anchors: len=%d, want 3", len(r.queue.events))
		}
		r.clearPendingInputsSlice()
	})

	t.Run("discrete_key_mismatch_refuses_and_analog_overwrites_latest", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(120).Height(80).Build()), 200, 120, nil)
		r := &hc.win.input

		pen1 := PointerEvent{
			Phase: PointerMove, Type: PointerPen, PointerID: 7,
			Position: Point{X: 10, Y: 10}, Pressure: 0.25, TiltX: 1, TiltY: 2, Twist: 3, ContactSize: Size{Width: 4, Height: 5},
		}
		pen2 := PointerEvent{
			Phase: PointerMove, Type: PointerPen, PointerID: 7,
			Position: Point{X: 20, Y: 25}, Pressure: 0.9, TiltX: 11, TiltY: 12, Twist: 13, ContactSize: Size{Width: 14, Height: 15},
		}
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: pen1})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: pen2})
		if len(r.queue.events) != 1 || r.queue.events[0].pointer != pen2 {
			t.Fatalf("same discrete key must overwrite analog fields: len=%d got=%+v", len(r.queue.events), r.queue.events[0].pointer)
		}

		// Modifiers mismatch refuses coalesce.
		penMod := pen2
		penMod.Modifiers = ModifierAlt
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: penMod})
		// Eraser mismatch refuses coalesce.
		penEraser := penMod
		penEraser.Eraser = true
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: penEraser})
		// PointerID mismatch refuses coalesce.
		penOtherID := penEraser
		penOtherID.PointerID = 8
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: penOtherID})
		// Type mismatch refuses coalesce.
		touchEv := PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 8, Position: Point{X: 20, Y: 25}}
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: touchEv})
		if len(r.queue.events) != 5 {
			t.Fatalf("discrete key mismatches must not coalesce: len=%d, want 5", len(r.queue.events))
		}
		r.clearPendingInputsSlice()
	})

	t.Run("over_16_unpaired_downs_no_truncation_and_interleaved_key_order", func(t *testing.T) {
		hc := newQueueFlushTestHeadless(t, Div().Style(NewStyle().Width(120).Height(80).Build()), 200, 120, nil)
		r := &hc.win.input

		// Queue 24 unpaired Downs (>16) where earliest Down at (10,10) is the only anchor seeing Out->In.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonPrimary, 10, 10)})
		for i := range 23 {
			r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerDown, PointerButtonSecondary, 100+float32(i), 100)})
		}
		// Interleave a non-pointer Key and a different pointer stream before the trailing Moves;
		// reverse scan must skip unrelated entries and still protect the earliest mouse Down.
		r.enqueuePendingInput(pendingInput{kind: inputKindKey, key: KeyEvent{Key: KeyEnter}})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 9, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}}})
		// Move(30,10) is Out for earliest (10,10); Move(11,10) is In for earliest (10,10) and Out for all Secondary Downs.
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 30, 10)})
		r.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 11, 10)})
		if len(r.queue.events) != 28 {
			t.Fatalf("earliest of 24 unpaired Downs must still protect Out->In: len=%d, want 28", len(r.queue.events))
		}
		r.clearPendingInputsSlice()

		// Interleaved Key preserves strict FIFO ordering and prevents cross-Key coalescing.
		var seq []string
		hcOrder := newQueueFlushTestHeadless(t, OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			if ev.Key == KeyEnter {
				seq = append(seq, "K")
			}
			return true
		}, Div().Style(NewStyle().Width(120).Height(80).Build()).
			Focusable(true).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					switch ev.Position.X {
					case 10:
						seq = append(seq, "M1")
					case 20:
						seq = append(seq, "M2")
					}
				}
				return true
			})), 200, 120, nil)
		hcOrder.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 5, 5))
		hcOrder.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 5, 5))
		hcOrder.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 10, 10)})
		hcOrder.win.input.enqueuePendingInput(pendingInput{kind: inputKindKey, key: KeyEvent{Key: KeyEnter}})
		hcOrder.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: mouseEv(PointerMove, PointerButtonNone, 20, 10)})
		if len(hcOrder.win.input.queue.events) != 3 {
			t.Fatalf("interleaved Key must block cross-event coalescing: len=%d, want 3", len(hcOrder.win.input.queue.events))
		}
		hcOrder.win.drainPendingInputsAtSafeExit()
		wantSeq := []string{"M1", "K", "M2"}
		if !slices.Equal(seq, wantSeq) {
			t.Fatalf("interleaved sequence = %v, want %v", seq, wantSeq)
		}
	})
}
