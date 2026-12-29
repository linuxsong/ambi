package core

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newPointerTestHeadless(t *testing.T, root Element, w, h float32) *headlessCore {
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
	t.Cleanup(hc.Close)
	return hc
}

func assertOracleClean(t *testing.T, hc *headlessCore) {
	t.Helper()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}
}

func TestOldWound1CaptureDeactivation(t *testing.T) {
	t.Run("outside_frame", func(t *testing.T) {
		var log []string
		ref := NewRef()
		moveDelivered := 0
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Active(NewStyle().Background(RGB(0x112233)).Build()).Build()).
			OnPointer(func(cx *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerDown:
					log = append(log, "down")
					h := cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) {
						log = append(log, "onLost")
					})
					if !h.Valid() {
						t.Fatal("CapturePointer returned invalid handle")
					}
				case PointerCancel:
					log = append(log, "cancel")
				case PointerMove:
					moveDelivered++
				default:
				}
				return true
			})
		hc := newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.Frame()
		node := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
		if node.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive after capture")
		}
		moveDelivered = 0
		hc.win.setActive(false)
		want := []string{"down", "cancel", "onLost"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		if node.flags&flagHasActive != 0 {
			t.Fatal("expected flagHasActive cleared after deactivate")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 30}})
		if moveDelivered != 0 {
			t.Fatalf("moveDelivered = %d after deactivate, want 0", moveDelivered)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("inside_on_mount_phase_draining", func(t *testing.T) {
		var log []string
		ref := NewRef()
		showChild := NewState(false)
		var win *Window
		child := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(*Cx) {
				win.setActive(false)
			}}
		})
		root := Func(func(cx *Cx) Element {
			var extra Element
			if showChild.Get(cx) {
				extra = child
			}
			return Column(
				Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerDown:
						cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "onLost") })
					case PointerCancel:
						log = append(log, "cancel")
					default:
					}
					return true
				}),
				extra,
			)
		})
		hc := newPointerTestHeadless(t, root, 200, 120)
		win = hc.win
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		showChild.Set(true)
		hc.Frame()
		want := []string{"cancel", "onLost"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		assertOracleClean(t, hc)
	})

	t.Run("inside_pointer_move", func(t *testing.T) {
		var log []string
		ref := NewRef()
		var win *Window
		moveAfter := 0
		deactivated := false
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			switch ev.Phase {
			case PointerDown:
				cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "onLost") })
			case PointerMove:
				if !deactivated {
					deactivated = true
					win.setActive(false)
				} else {
					moveAfter++
				}
			case PointerCancel:
				log = append(log, "cancel")
			default:
			}
			return true
		})
		hc := newPointerTestHeadless(t, root, 200, 100)
		win = hc.win
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 20}})
		want := []string{"cancel", "onLost"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		if moveAfter != 0 {
			t.Fatalf("moveAfter = %d, want 0", moveAfter)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})
}

type mountHookComp struct {
	onMount   func(*Cx)
	onUnmount func()
}

func (c *mountHookComp) Build(*Cx) Element { return nil }
func (c *mountHookComp) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}
func (c *mountHookComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

func TestOldWound3HoverReentryAndPhaseGates(t *testing.T) {
	t.Run("leave_reenters_hide_or_deactivate", func(t *testing.T) {
		for _, mode := range []string{"hide", "deactivate", "close"} {
			t.Run(mode, func(t *testing.T) {
				var log []string
				var win *Window
				var hc *headlessCore
				a := Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerLeave {
						log = append(log, "a:leave")
						switch mode {
						case "hide":
							win.hide()
						case "deactivate":
							win.setActive(false)
						case "close":
							hc.Close()
						}
					}
					return false
				})
				b := Div().Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					log = append(log, "b:"+ev.Phase.String())
					return false
				})
				root := Div(
					Div(a).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerLeave {
							log = append(log, "aParent:leave")
						}
						return false
					}),
					b,
				).Style(NewStyle().Width(200).Height(100).Build())
				hc = newPointerTestHeadless(t, root, 200, 100)
				win = hc.win
				win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
				log = nil
				win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 120, Y: 20}})
				// Neither un-entered B nor outer ancestor aParent may receive Leave.
				want := []string{"a:leave"}
				if !slices.Equal(log, want) {
					t.Fatalf("mode %s: log = %v, want %v", mode, log, want)
				}
			})
		}
	})

	t.Run("down_release_and_no_op_frame_defers_onlost", func(t *testing.T) {
		var log []string
		ref := NewRef()
		var hc *headlessCore
		var saved CaptureHandle
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown && ev.Button == PointerButtonPrimary {
				saved = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(lostCx *Cx) {
					log = append(log, "onLost")
					if h := lostCx.CapturePointer(ref.NodeID(), ev.PointerID, nil); h.Valid() {
						t.Fatal("CapturePointer inside onLost must fail")
					}
				})
				return true
			}
			if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
				log = append(log, "sec:beforeRelease")
				cx.ReleasePointer(saved)
				hc.Frame()
				log = append(log, "sec:afterFrame")
				return true
			}
			return false
		})
		hc = newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		want := []string{"sec:beforeRelease", "sec:afterFrame", "onLost"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		assertOracleClean(t, hc)
	})

	t.Run("down_unmounts_component_and_runs_unmount_while_aborting_bubble", func(t *testing.T) {
		var log []string
		show := NewState(true)
		var hc *headlessCore
		clicked := false
		child := Div().Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				log = append(log, "child:down")
				show.Set(false)
				hc.Frame()
				log = append(log, "child:afterFrame")
				if h := cx.CapturePointer(cx.tree.rootNode().id, ev.PointerID, nil); h.Valid() {
					t.Fatal("CapturePointer after real nested Frame() commit must fail")
				}
				return false
			}
			return false
		})
		root := Func(func(cx *Cx) Element {
			var comp Element
			if show.Get(cx) {
				comp = Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onUnmount: func() { log = append(log, "unmount") }}
				})
			}
			return Div(child, comp).Style(NewStyle().Width(100).Height(60).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						log = append(log, "parent:down")
					}
					return false
				}).OnClick(func(*Cx) { clicked = true })
		})
		hc = newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		want := []string{"child:down", "unmount", "child:afterFrame"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		if clicked {
			t.Fatal("click must not fire after nested Frame() aborted Down bubble")
		}
		assertOracleClean(t, hc)
	})

	t.Run("phase_gates_and_draining_reentry", func(t *testing.T) {
		var hc *headlessCore
		triggerPhaseChecks := NewState(false)
		ref := NewRef()
		runCalled := false
		paintCheckDone := false
		captureInDrainValid := true
		sendRejectedInDrain := false

		comp := Mount(func(*InitContext) *mountHookComp {
			return &mountHookComp{onMount: func(cx *Cx) {
				assertLifecyclePanic(t, "OnMount.Run", func() {
					hc.Run(func(any) { runCalled = true })
				})
				assertLifecyclePanic(t, "OnMount.Frame", hc.Frame)
				assertLifecyclePanic(t, "OnMount.Resize", func() { hc.Resize(300, 200, 1) })
				if h := cx.CapturePointer(ref.NodeID(), MousePointerID, nil); h.Valid() {
					captureInDrainValid = true
				} else {
					captureInDrainValid = false
				}
			}}
		})

		bg := NewState(RGB(0x112233))
		checkPhase := false
		reentrantMoveCalls := 0
		var reentrantMovePositions []Point
		root := Func(func(cx *Cx) Element {
			triggered := triggerPhaseChecks.Get(cx)
			checkPhase = triggered
			if triggered {
				assertLifecyclePanic(t, "Build.Run", func() { hc.Run(func(any) { runCalled = true }) })
				assertLifecyclePanic(t, "Build.Close", hc.Close)
				assertLifecyclePanic(t, "Build.hide", hc.win.hide)
				assertLifecyclePanic(t, "Build.show", hc.win.show)
				assertLifecyclePanic(t, "Build.setActive", func() { hc.win.setActive(false) })
				assertLifecyclePanic(t, "Build.CapturePointer", func() { cx.CapturePointer(ref.NodeID(), MousePointerID, nil) })
				assertLifecyclePanic(t, "Build.ReleasePointer", func() { cx.ReleasePointer(CaptureHandle{winID: 1, target: 1, gen: 1}) })
			}
			var mounted Element
			if triggered {
				mounted = comp
			}
			return Column(
				Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).Paint(PaintBindings{
					Background: FuncColorSource(func(fc FrameClock) Color {
						c := bg.Get(fc)
						if checkPhase && !paintCheckDone {
							paintCheckDone = true
							assertLifecyclePanic(t, "Paint.Frame", hc.Frame)
							assertLifecyclePanic(t, "Paint.Close", hc.Close)
						}
						return c
					}),
				}).OnPointer(func(cx *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerDown:
						var h CaptureHandle
						h = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) {
							if hc.win.input.canAcceptSyncInput() {
								t.Fatal("canAcceptSyncInput must be false during phaseDraining")
							}
							hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 30}})
							sendRejectedInDrain = reentrantMoveCalls == 0
						})
						// Reentrant Move while dispatchDepth > 0 must be rejected.
						hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 25}})
						if reentrantMoveCalls != 0 {
							t.Fatalf("reentrant Move during dispatchDepth>0 delivered %d times", reentrantMoveCalls)
						}
						cx.ReleasePointer(h)
					case PointerMove:
						reentrantMoveCalls++
						reentrantMovePositions = append(reentrantMovePositions, ev.Position)
					default:
					}
					return true
				}),
				mounted,
			)
		})
		hc = newPointerTestHeadless(t, root, 200, 120)
		// Force producingFrame==true while app.effectivePhase()==phaseIdle to hit defense-in-depth gate.
		hc.win.pipeline.producingFrame = true
		if hc.win.input.canAcceptSyncInput() {
			t.Fatal("canAcceptSyncInput must reject producingFrame==true")
		}
		hc.win.pipeline.producingFrame = false

		// ReleasePointer runs while window stays active && !hidden, exercising phaseDraining queueing cleanly.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		if !sendRejectedInDrain {
			t.Fatal("expected Move during phaseDraining queued instead of delivered synchronously")
		}
		wantMoves := []Point{{X: 30, Y: 30}}
		if reentrantMoveCalls != 1 || !slices.Equal(reentrantMovePositions, wantMoves) {
			t.Fatalf("reentrant Move replay = (%d, %v), want (1, %v)", reentrantMoveCalls, reentrantMovePositions, wantMoves)
		}
		triggerPhaseChecks.Set(true)
		bg.Set(RGB(0x223344))
		hc.Frame()
		if runCalled {
			t.Fatal("Run fn must not execute when checkFrameStartAllowed fails")
		}
		if !paintCheckDone {
			t.Fatal("Paint phase check did not execute")
		}
		if captureInDrainValid {
			t.Fatal("CapturePointer during phaseDraining must return zero handle")
		}

		// Legal Close inside phaseDraining is permitted.
		var closeHC *headlessCore
		mountCloser := NewState(false)
		closeHC = newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !mountCloser.Get(cx) {
					return Div()
				}
				return Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(*Cx) {
						closeHC.Close()
					}}
				})
			}),
			Width:  100,
			Height: 100,
		})
		mountCloser.Set(true)
		closeHC.Frame()
		if !closeHC.isClosed() {
			t.Fatal("expected Close inside phaseDraining to succeed")
		}
	})
}

type FuncColorSource func(FrameClock) Color

func (f FuncColorSource) readSource(fc FrameClock) Color { return f(fc) }
func (f FuncColorSource) isNilSource() bool              { return f == nil }

func (p PointerPhase) String() string {
	switch p {
	case PointerMove:
		return "move"
	case PointerDown:
		return "down"
	case PointerUp:
		return "up"
	case PointerEnter:
		return "enter"
	case PointerLeave:
		return "leave"
	case PointerCancel:
		return "cancel"
	default:
		return "invalid"
	}
}

func TestOldWound5ChordsCaptureCancelAndNormalize(t *testing.T) {
	t.Run("chord_keepalive_normal_up_zero_cancel_and_idempotent", func(t *testing.T) {
		var log []string
		var upDelta Point
		var h1, h2 CaptureHandle
		ref := NewRef()
		otherRef := NewRef()
		root := Div(
			Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerDown:
					if ev.Button == PointerButtonPrimary {
						h1 = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "oldLost") })
						h2 = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "newLost") })
						if stolen := cx.CapturePointer(otherRef.NodeID(), ev.PointerID, nil); stolen.Valid() {
							t.Fatal("competing capture must fail")
						}
					}
					log = append(log, "down")
				case PointerUp:
					upDelta = ev.Delta
					log = append(log, "up")
				case PointerCancel:
					log = append(log, "cancel")
				default:
				}
				return true
			}),
			Div().Ref(otherRef).Style(NewStyle().Width(50).Height(50).Build()),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		if !h1.Valid() || h1 != h2 {
			t.Fatalf("idempotent capture handles mismatch: h1=%+v h2=%+v", h1, h2)
		}
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 10, Y: 10}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 15, Y: 10}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 35, Y: 22}})
		want := []string{"down", "down", "up", "up", "newLost"}
		if !slices.Equal(log, want) {
			t.Fatalf("log = %v, want %v", log, want)
		}
		if upDelta != (Point{X: 20, Y: 12}) {
			t.Fatalf("upDelta = %+v, want {20 12}", upDelta)
		}
		assertOracleClean(t, hc)
	})

	t.Run("capture_up_panic_preserves_onlost", func(t *testing.T) {
		lost := false
		ref := NewRef()
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			switch ev.Phase {
			case PointerDown:
				cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { lost = true })
			case PointerUp:
				panic("up boom")
			default:
			}
			return true
		})
		hc := newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		func() {
			defer func() {
				if r := recover(); r != "up boom" {
					t.Fatalf("panic = %v, want up boom", r)
				}
			}()
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		}()
		if lost {
			t.Fatal("onLost must not run during panic unwind")
		}
		hc.Frame()
		if !lost {
			t.Fatal("onLost must survive panic and drain on next Frame")
		}
		assertOracleClean(t, hc)
	})

	t.Run("down_notified_preserved_and_move_upgrade_and_cancel_order", func(t *testing.T) {
		var log []string
		refA := NewRef()
		refB := NewRef()
		root := Div(
			Div().Ref(refA).Style(NewStyle().Width(100).Height(60).Active(NewStyle().Background(RGB(0x444444)).Build()).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerDown:
						log = append(log, "A:down")
						return false
					case PointerMove:
						if ev.Buttons == (PointerButtonsPrimary | PointerButtonsSecondary) {
							if h := cx.CapturePointer(refB.NodeID(), ev.PointerID, nil); h.Valid() {
								t.Fatal("multi-button Move CapturePointer must fail")
							}
							return true
						}
						if h := cx.CapturePointer(refB.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "B:onLost") }); !h.Valid() {
							t.Fatal("single-button Move CapturePointer must succeed")
						}
					case PointerCancel:
						log = append(log, "A:cancel")
					case PointerLeave:
						log = append(log, "A:leave")
					default:
					}
					return false
				}),
			Div().Ref(refB).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerCancel:
					log = append(log, "B:cancel")
				case PointerLeave:
					log = append(log, "B:leave")
				default:
				}
				return false
			}),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		// Verify multi-button Move capture fails first.
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 10, Y: 10}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 12, Y: 10}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 12, Y: 10}})
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 15, Y: 10}})
		nodeA := win.pipeline.tree.arena.resolve(refA.NodeID())
		nodeB := win.pipeline.tree.arena.resolve(refB.NodeID())
		if nodeA.flags&flagHasActive != 0 || nodeB.flags&flagHasActive == 0 {
			t.Fatalf("active flags after move capture upgrade: A=%v B=%v", nodeA.flags&flagHasActive != 0, nodeB.flags&flagHasActive != 0)
		}
		// Invalid cancel button must be safely ignored.
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButton(255)})
		// Single-button cancel of unpressed secondary button is a no-op and preserves hover/capture.
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
		if len(win.input.hoverChain) == 0 {
			t.Fatal("unrelated single-button cancel must not clear hoverChain")
		}
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone})
		want := []string{"B:cancel", "A:cancel", "B:onLost", "A:leave"}
		if !slices.Equal(log, want) {
			t.Fatalf("cancel order = %v, want %v", log, want)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("release_cross_window_and_normalize_edge_cases", func(t *testing.T) {
		var log []string
		ref := NewRef()
		var capH CaptureHandle
		var lastEv PointerEvent
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			lastEv = ev
			switch ev.Phase {
			case PointerDown:
				capH = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "onLost") })
			case PointerCancel:
				log = append(log, "cancel")
			default:
			}
			return true
		})
		hc1 := newPointerTestHeadless(t, root, 200, 100)
		hc2 := newPointerTestHeadless(t, Div(), 100, 100)
		// Unknown phase/type/IDs/non-finite Move must be ignored.
		hc1.win.sendPointer(PointerEvent{Phase: PointerEnter, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerPhase(99), Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerType(99), PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: 5, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 0, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 1, Position: Point{X: 10, Y: 10}})
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: float32(math.NaN()), Y: 10}})
		hc1.win.sendPointer(PointerEvent{
			Phase:       PointerDown,
			Type:        PointerMouse,
			PointerID:   MousePointerID,
			Button:      PointerButtonPrimary,
			Modifiers:   ModifierShift | Modifiers(0xF0),
			Position:    Point{X: 10, Y: 10},
			Pressure:    0,
			TiltX:       -120,
			TiltY:       120,
			Twist:       -30,
			ContactSize: Size{Width: -5, Height: float32(math.NaN())},
		})
		if lastEv.Modifiers != ModifierShift || lastEv.Pressure != 0.5 || lastEv.TiltX != -90 || lastEv.TiltY != 90 || lastEv.Twist != 330 || lastEv.ContactSize != (Size{}) {
			t.Fatalf("normalized event = %+v", lastEv)
		}
		// Cross-window release must be a no-op.
		hc2.win.pipeline.tree.baseCx().ReleasePointer(capH)
		if len(log) != 0 {
			t.Fatalf("cross-window ReleasePointer fired callbacks: %v", log)
		}
		// Valid release emits only onLost, zero Cancel.
		hc1.win.pipeline.tree.baseCx().ReleasePointer(capH)
		if !slices.Equal(log, []string{"onLost"}) {
			t.Fatalf("ReleasePointer log = %v, want [onLost]", log)
		}
		// Stale release is a no-op.
		hc1.win.pipeline.tree.baseCx().ReleasePointer(capH)
		if !slices.Equal(log, []string{"onLost"}) {
			t.Fatalf("stale ReleasePointer re-fired: %v", log)
		}
		assertOracleClean(t, hc1)
	})
}

func TestOldWound7TouchAndPenImplicitCapture(t *testing.T) {
	t.Run("touch_implicit_capture_no_hover_and_leave_on_up", func(t *testing.T) {
		var log []string
		refA := NewRef()
		refB := NewRef()
		root := Div(
			Div().Ref(refA).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Type == PointerTouch {
						log = append(log, "A:"+ev.Phase.String())
					}
					return true
				}),
			Div().Ref(refB).Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(80).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Type == PointerTouch {
						log = append(log, "B:"+ev.Phase.String())
					}
					return true
				}),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
		if nodeA := win.pipeline.tree.arena.resolve(refA.NodeID()); nodeA.flags&flagHasHover != 0 {
			t.Fatal("touch must never set flagHasHover")
		}
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 1, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Position: Point{X: 120, Y: 20}})
		want := []string{"A:enter", "A:down", "A:move", "A:up", "A:leave"}
		if !slices.Equal(log, want) {
			t.Fatalf("touch log = %v, want %v", log, want)
		}
		assertOracleClean(t, hc)
	})

	t.Run("touch_multi_finger_primary_and_cancel_and_enter_abort", func(t *testing.T) {
		var log []string
		var primaries []bool
		hideOnEnter := false
		frameOnEnter := false
		var hc *headlessCore
		dirtyBump := NewState(0)
		root := Func(func(cx *Cx) Element {
			_ = dirtyBump.Get(cx)
			return Div(
				Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					log = append(log, "child:"+ev.Phase.String())
					if ev.Type == PointerTouch && ev.Phase == PointerDown {
						primaries = append(primaries, ev.Primary)
					}
					if ev.Type == PointerTouch && ev.Phase == PointerEnter && frameOnEnter {
						dirtyBump.Set(1)
						hc.Frame()
					}
					return false
				}),
			).Style(NewStyle().Width(200).Height(100).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				log = append(log, "parent:"+ev.Phase.String())
				if ev.Type == PointerTouch && ev.Phase == PointerEnter && hideOnEnter {
					hc.win.hide()
				}
				return false
			})
		})
		hc = newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		// Two concurrent fingers: first is primary, second stays non-primary even after first lifts.
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 2, Position: Point{X: 30, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 3, Position: Point{X: 40, Y: 20}})
		if !slices.Equal(primaries, []bool{true, false, false}) {
			t.Fatalf("primaries = %v, want [true false false]", primaries)
		}
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerTouch, PointerID: 2, Button: PointerButtonPrimary})
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerTouch, PointerID: 3, Button: PointerButtonNone})
		if win.input.primaryTouchActive {
			t.Fatal("primaryTouchActive must reset when all touches terminate")
		}
		// Abort inside parent's OnPointerEnter via hide(): un-entered child gets no fake Leave.
		log = nil
		hideOnEnter = true
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 4, Position: Point{X: 20, Y: 20}})
		if !slices.Equal(log, []string{"parent:enter", "parent:leave"}) {
			t.Fatalf("aborted enter log = %v, want [parent:enter parent:leave]", log)
		}
		win.show()
		hideOnEnter = false
		frameOnEnter = true
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 5, Position: Point{X: 20, Y: 20}})
		if win.input.primaryTouchActive || len(win.input.pointers) != 0 {
			t.Fatalf("frame abort during touch Enter left zombie session: primary=%v len=%d", win.input.primaryTouchActive, len(win.input.pointers))
		}
		assertOracleClean(t, hc)
	})

	t.Run("pen_hover_implicit_capture_and_cancel", func(t *testing.T) {
		var log []string
		a := Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			log = append(log, "A:"+ev.Phase.String())
			return true
		})
		b := Div().Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			log = append(log, "B:"+ev.Phase.String())
			return true
		})
		root := Div(a, b).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 7, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 7, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerPen, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
		want := []string{"A:enter", "A:move", "A:down", "A:move", "A:up", "A:leave", "B:enter"}
		if !slices.Equal(log, want) {
			t.Fatalf("pen up log = %v, want %v", log, want)
		}
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 7, Button: PointerButtonPrimary})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 7, Position: Point{X: 20, Y: 20}})
		wantCancel := []string{"B:down", "B:cancel", "B:leave", "A:enter", "A:move"}
		if !slices.Equal(log, wantCancel) {
			t.Fatalf("pen cancel log = %v, want %v", log, wantCancel)
		}
		assertOracleClean(t, hc)
	})
}

func TestOldWound8WrappersEnvDoubleClickSnapshotsAndOracle(t *testing.T) {
	t.Run("rounded_clip_disabled_wrappers_rtl_env_and_effect", func(t *testing.T) {
		var order []string
		var gotDir LayoutDirection
		var gotEnv string
		envKey := NewEnvironmentKey("default")
		envVal := NewState("v1")
		effectRan := false
		var targetID NodeID
		var gotLocal Point
		var gotSize Size

		childRef := NewRef()
		inner := OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				order = append(order, "innerWrap")
				gotLocal = ev.LocalPosition
				gotSize = ev.TargetSize
				targetID = ev.Target
				gotEnv = ReadEnvironment(cx, envKey)
				Effect(cx, func(*Cx) func() {
					effectRan = true
					return nil
				})
			}
			return false
		}, Mount(func(*InitContext) *simpleDivComp {
			return &simpleDivComp{render: func() Element {
				return Div().Ref(childRef).Style(NewStyle().Width(80).Height(80).LayoutDirection(LayoutDirectionRightToLeft).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							order = append(order, "div")
						}
						return false
					})
			}}
		}))
		wrapped := OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				order = append(order, "outerWrap")
				gotDir = cx.LayoutDirection()
			}
			return false
		}, Func(func(*Cx) Element { return inner }))

		root := Func(func(cx *Cx) Element {
			return WithEnvironment(envKey, envVal.Get(cx), Div(
				Div(wrapped).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(80).OverflowHidden().Radius(20).Build()),
				Div().Style(NewStyle().Absolute().Left(110).Top(10).Width(50).Height(50).Build()).Disabled(true).OnPointer(func(*Cx, PointerEvent) bool {
					order = append(order, "disabled")
					return true
				}),
			).Style(NewStyle().Width(200).Height(120).Build()))
		})
		hc := newPointerTestHeadless(t, root, 200, 120)
		// Rounded corner miss must not hit child.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 11, Y: 11}})
		if len(order) != 0 {
			t.Fatalf("rounded corner leaked events: %v", order)
		}
		// Disabled node blocks events.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
		if slices.Contains(order, "disabled") {
			t.Fatal("disabled node must not receive pointer events")
		}
		envVal.Set("v2")
		hc.Frame()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 35}})
		hc.Frame()
		want := []string{"div", "innerWrap", "outerWrap"}
		if !slices.Equal(order, want) {
			t.Fatalf("wrapper order = %v, want %v", order, want)
		}
		if gotDir != LayoutDirectionRightToLeft {
			t.Fatalf("transparent host LayoutDirection = %v, want RTL", gotDir)
		}
		if gotEnv != "v2" {
			t.Fatalf("ReadEnvironment in event = %q, want v2", gotEnv)
		}
		if !effectRan {
			t.Fatal("Effect(cx) registered from pointer callback did not run")
		}
		if targetID == 0 || gotSize != (Size{Width: 80, Height: 80}) || gotLocal != (Point{X: 20, Y: 25}) {
			t.Fatalf("unexpected target/geom: id=%d local=%+v size=%+v", targetID, gotLocal, gotSize)
		}
		assertOracleClean(t, hc)
	})

	t.Run("double_click_synthesis_and_breakers", func(t *testing.T) {
		clicks := 0
		dbls := 0
		root := Div(
			Div(Text("OK")).Style(NewStyle().Width(100).Height(40).Build()).
				OnClick(func(*Cx) { clicks++ }).
				OnDoubleClick(func(*Cx) { dbls++ }),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		p := win.pipeline
		pt := Point{X: 20, Y: 15}
		click := func(pos Point, explicit int, typ PointerType, id PointerID) {
			win.sendPointer(PointerEvent{Phase: PointerDown, Type: typ, PointerID: id, Button: PointerButtonPrimary, Position: pos, Clicks: explicit})
			win.sendPointer(PointerEvent{Phase: PointerUp, Type: typ, PointerID: id, Button: PointerButtonPrimary, Position: pos})
		}
		click(pt, 0, PointerMouse, MousePointerID)
		p.now = p.now.Add(200 * time.Millisecond)
		click(Point{X: pt.X + 2, Y: pt.Y + 2}, 0, PointerMouse, MousePointerID)
		if clicks != 2 || dbls != 1 {
			t.Fatalf("after double-click: clicks=%d dbls=%d, want 2/1", clicks, dbls)
		}
		// Triple-click must not fire OnDoubleClick again.
		p.now = p.now.Add(100 * time.Millisecond)
		click(pt, 0, PointerMouse, MousePointerID)
		if clicks != 3 || dbls != 1 {
			t.Fatalf("after triple-click: clicks=%d dbls=%d, want 3/1", clicks, dbls)
		}
		// Explicit Clicks:2 triggers without prior lastClick.
		win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
		click(pt, 2, PointerMouse, MousePointerID)
		if dbls != 2 {
			t.Fatalf("explicit Clicks:2 dbls=%d, want 2", dbls)
		}
		// Distance > 4px, interval > 500ms, clock rollback, and LeaveWindow all break double-click.
		p.now = p.now.Add(100 * time.Millisecond)
		click(Point{X: pt.X + 10, Y: pt.Y}, 0, PointerMouse, MousePointerID)
		p.now = p.now.Add(600 * time.Millisecond)
		click(Point{X: pt.X + 10, Y: pt.Y}, 0, PointerMouse, MousePointerID)
		p.now = p.now.Add(-50 * time.Millisecond)
		click(Point{X: pt.X + 10, Y: pt.Y}, 0, PointerMouse, MousePointerID)
		win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
		click(Point{X: pt.X + 10, Y: pt.Y}, 0, PointerMouse, MousePointerID)
		if dbls != 2 {
			t.Fatalf("breakers must not trigger OnDoubleClick: dbls=%d, want 2", dbls)
		}
		assertOracleClean(t, hc)
	})

	t.Run("snapshot_freeze_on_unmount_env_theme_and_phase4a_prev_bounds", func(t *testing.T) {
		envKey := NewEnvironmentKey("old")
		envState := NewState("oldEnv")
		dark := DarkTheme()
		light := LightTheme()
		useDark := NewState(false)
		showChild := NewState(true)
		var offlineEnv string
		var offlineTheme *Theme
		var offlineBounds Rect
		var offlineOK bool

		childRef := NewRef()
		child := Div().Ref(childRef).Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerLeave || ev.Phase == PointerCancel {
				offlineEnv = ReadEnvironment(cx, envKey)
				offlineTheme = cx.Theme()
				offlineBounds, offlineOK = cx.NodeBounds(ev.Target)
			}
			return true
		})
		root := Func(func(cx *Cx) Element {
			th := light
			if useDark.Get(cx) {
				th = dark
			}
			var body Element
			if showChild.Get(cx) {
				body = child
			}
			return WithTheme(th, WithEnvironment(envKey, envState.Get(cx), Div(body).Style(NewStyle().Width(200).Height(100).Build())))
		})
		hc := newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		// Mutate ancestor env & theme in the same frame that unmounts child.
		useDark.Set(true)
		envState.Set("newEnv")
		showChild.Set(false)
		hc.Frame()
		if offlineEnv != "oldEnv" || offlineTheme == nil || offlineTheme.Background != light.Background || !offlineOK || offlineBounds != (Rect{X: 0, Y: 0, Width: 80, Height: 40}) {
			t.Fatalf("offline snapshot mismatch: env=%q bg=%+v ok=%v bounds=%+v", offlineEnv, offlineTheme, offlineOK, offlineBounds)
		}
		assertOracleClean(t, hc)

		// Resize skipping Phase 1 then Phase 4a ErrorBoundary recovery must freeze prevBounds
		// (100x50 from the 200x100 viewport), not the resized Phase 3 bounds (150x75).
		boom := NewState(false)
		var ebBounds Rect
		var ebOK bool
		ebChild := Div().Style(NewStyle().WidthPercent(50).HeightPercent(50).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerLeave {
				ebBounds, ebOK = cx.NodeBounds(ev.Target)
			}
			return true
		})
		ebRoot := ErrorBoundary(
			func(*Cx) Element {
				return Div(ebChild).Style(NewStyle().SizeFull().Build()).Paint(PaintBindings{
					Background: FuncColorSource(func(fc FrameClock) Color {
						if boom.Get(fc) {
							panic("phase4a boom")
						}
						return RGB(0x223344)
					}),
				})
			},
			func(error, func()) Element { return Div().Style(NewStyle().Width(10).Height(10).Build()) },
		)
		ebHC := newPointerTestHeadless(t, ebRoot, 200, 100)
		ebHC.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		ebHC.Frame()
		boom.Set(true)
		ebHC.Resize(300, 150, 1)
		if !ebOK || ebBounds != (Rect{X: 0, Y: 0, Width: 100, Height: 50}) {
			t.Fatalf("phase4a recovery prevBounds = (%+v, %v), want ({0 0 100 50}, true)", ebBounds, ebOK)
		}
	})

	t.Run("extra_oracle_retire_touch_and_double_click_cases", func(t *testing.T) {
		// 1. Ancestor Hidden(true) with PaintBindings + child hover/active retires cleanly with 0 dirtyStyle.
		ancHidden := NewState(false)
		childRef := NewRef()
		ancRoot := Func(func(cx *Cx) Element {
			return Div(
				Div().Ref(childRef).Style(NewStyle().Width(80).Height(40).Background(RGB(0x111111)).
					Hover(NewStyle().Background(RGB(0x222222)).Build()).
					Active(NewStyle().Background(RGB(0x333333)).Build()).Build()).
					Paint(PaintBindings{Background: FuncColorSource(func(FrameClock) Color { return RGB(0x111111) })}),
			).Style(NewStyle().Width(120).Height(80).Hidden(ancHidden.Get(cx)).Build())
		})
		hcAnc := newPointerTestHeadless(t, ancRoot, 200, 100)
		hcAnc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		hcAnc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hcAnc.Frame()
		ancHidden.Set(true)
		hcAnc.Frame()
		assertOracleClean(t, hcAnc)

		// 1b. Own Hidden(true) with .Hover(Background) strips hover before PaintBindings
		// and retires cleanly on the same frame with zero extra dirtyStyle.
		ownHidden := NewState(false)
		ownRoot := Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(80).Height(40).Background(RGB(0x111111)).
				Hidden(ownHidden.Get(cx)).
				Hover(NewStyle().Background(RGB(0x222222)).Build()).Build())
		})
		hcOwn := newPointerTestHeadless(t, ownRoot, 200, 100)
		hcOwn.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		hcOwn.Frame()
		ownHidden.Set(true)
		hcOwn.Frame()
		assertOracleClean(t, hcOwn)

		// 2. Disabled(true) and static OnPointer removal converge immediately.
		isDis := NewState(false)
		hasStaticPtr := NewState(true)
		disRoot := Func(func(cx *Cx) Element {
			d := Div().Style(NewStyle().Width(80).Height(40).Build()).Disabled(isDis.Get(cx))
			if hasStaticPtr.Get(cx) {
				d = d.OnPointer(func(*Cx, PointerEvent) bool { return false })
			}
			return d
		})
		hcDis := newPointerTestHeadless(t, disRoot, 200, 100)
		hcDis.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		hcDis.Frame()
		hasStaticPtr.Set(false)
		hcDis.Frame()
		assertOracleClean(t, hcDis)
		isDis.Set(true)
		hcDis.Frame()
		assertOracleClean(t, hcDis)

		// 3. Per-frame rebuilt closure must not spuriously retire capture/hover.
		tick := NewState(0)
		lostCount := 0
		capRef := NewRef()
		rebuiltRoot := Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().Ref(capRef).Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown {
					cx.CapturePointer(capRef.NodeID(), ev.PointerID, func(*Cx) { lostCount++ })
				}
				return true
			})
		})
		hcRebuild := newPointerTestHeadless(t, rebuiltRoot, 200, 100)
		hcRebuild.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		tick.Set(1)
		hcRebuild.Frame()
		if lostCount != 0 {
			t.Fatalf("per-frame closure rebuild fired onLost %d times, want 0", lostCount)
		}
		assertOracleClean(t, hcRebuild)

		// 4. Touch Up/Click calling Frame() to unmount itself still delivers onLost and Leave.
		var tLog []string
		showTouch := NewState(true)
		var hcTouch *headlessCore
		touchRef := NewRef()
		gk := NewGlobalKey()
		touchRoot := Func(func(cx *Cx) Element {
			if !showTouch.Get(cx) {
				return Div().Style(NewStyle().Width(100).Height(60).Build())
			}
			return OnPointer(func(cx *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerDown:
					cx.CapturePointer(ev.Target, ev.PointerID, func(off *Cx) {
						tLog = append(tLog, "onLost")
						if b, ok := off.NodeBounds(ev.Target); !ok || b.Width != 80 {
							t.Errorf("offline onLost NodeBounds = (%+v, %v), want width 80", b, ok)
						}
					})
				case PointerUp:
					tLog = append(tLog, "up")
					showTouch.Set(false)
					hcTouch.Frame()
				case PointerLeave:
					tLog = append(tLog, "leave")
				default:
				}
				return true
			}, Func(func(*Cx) Element {
				return Mount(func(*InitContext) *simpleDivComp {
					return &simpleDivComp{render: func() Element {
						return Div().Ref(touchRef).GlobalKey(gk).Style(NewStyle().Width(80).Height(40).Build())
					}}
				})
			}))
		})
		hcTouch = newPointerTestHeadless(t, touchRoot, 200, 100)
		hcTouch.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
		hcTouch.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
		wantTouch := []string{"up", "onLost", "leave"}
		if !slices.Equal(tLog, wantTouch) {
			t.Fatalf("touch self-unmount log = %v, want %v", tLog, wantTouch)
		}
		assertOracleClean(t, hcTouch)

		// 5. Same node dual-button chord keeps flagHasActive until both buttons release.
		chordRef := NewRef()
		hcChord := newPointerTestHeadless(t, Div().Ref(chordRef).Style(NewStyle().Width(80).Height(40).Active(NewStyle().Background(RGB(0x441122)).Build()).Build()), 200, 100)
		hcChord.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hcChord.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		hcChord.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		nChord := hcChord.win.pipeline.tree.arena.resolve(chordRef.NodeID())
		if nChord.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive to remain set while secondary button is still down")
		}
		hcChord.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if nChord.flags&flagHasActive != 0 {
			t.Fatal("expected flagHasActive cleared after all chord buttons released")
		}
		hcChord.Frame()
		assertOracleClean(t, hcChord)

		// 6. OnPointer(Down) calling hide() immediately still emits Cancel; Down-only node included.
		downOnlyCanceled := false
		var hcDownHide *headlessCore
		hcDownHide = newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			switch ev.Phase {
			case PointerDown:
				hcDownHide.win.hide()
			case PointerCancel:
				downOnlyCanceled = true
			default:
			}
			return true
		}), 200, 100)
		hcDownHide.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if !downOnlyCanceled {
			t.Fatal("expected Cancel when hide() runs inside Down handler")
		}
		// Closed window NodeBounds returns (Rect{}, false).
		staleCx := hcDownHide.win.pipeline.tree.baseCx()
		targetID := hcDownHide.win.pipeline.tree.rootNode().id
		hcDownHide.Close()
		if b, ok := staleCx.NodeBounds(targetID); ok || b != (Rect{}) {
			t.Fatalf("closed window NodeBounds = (%+v, %v), want ({}, false)", b, ok)
		}

		// 7. Touch Enter panic cleans zombie session and resets primaryTouchActive.
		touchEnterLeft := false
		hcTouchPanic := newPointerTestHeadless(t, Div(
			Div().Style(NewStyle().Width(80).Height(40).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerEnter {
					panic("enter boom")
				}
				return false
			}),
		).Style(NewStyle().Width(100).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerLeave {
				touchEnterLeft = true
			}
			return false
		}), 200, 100)
		func() {
			defer func() {
				if r := recover(); r != "enter boom" {
					t.Fatalf("panic = %v, want enter boom", r)
				}
			}()
			hcTouchPanic.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 9, Position: Point{X: 20, Y: 20}})
		}()
		if hcTouchPanic.win.input.primaryTouchActive || len(hcTouchPanic.win.input.pointers) != 0 {
			t.Fatal("touch Enter panic must clear zombie session and primaryTouchActive")
		}
		hcTouchPanic.Frame()
		if !touchEnterLeft {
			t.Fatal("parent entered before child panic must receive Leave")
		}

		// 8. Double-click broken by consumed Down, non-primary Down, and cross-(PointerID, Type).
		dcClicks := 0
		dcDbls := 0
		consumeDown := false
		hcDC := newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(40).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				return consumeDown && ev.Phase == PointerDown
			}).
			OnClick(func(*Cx) { dcClicks++ }).
			OnDoubleClick(func(*Cx) { dcDbls++ }), 200, 100)
		pt := Point{X: 20, Y: 20}
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		// Consumed explicit Clicks:1 breaks double click.
		consumeDown = true
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt, Clicks: 1})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		consumeDown = false
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		// Non-primary Down clears lastClick.
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		// Different device type (Pen) does not pair with Mouse.
		hcDC.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 3, Button: PointerButtonPrimary, Position: pt})
		hcDC.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerPen, PointerID: 3, Button: PointerButtonPrimary, Position: pt})
		if dcDbls != 0 || dcClicks != 4 {
			t.Fatalf("double-click breakers: clicks=%d dbls=%d, want 4/0", dcClicks, dcDbls)
		}

		// 9. Live transparent host returning nil retires cleanly with offline bounds.
		showHostChild := NewState(true)
		var hostBounds Rect
		var hostOK bool
		hostRoot := OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerLeave {
				hostBounds, hostOK = cx.NodeBounds(ev.Target)
			}
			return true
		}, Func(func(cx *Cx) Element {
			if !showHostChild.Get(cx) {
				return nil
			}
			return Div().Style(NewStyle().Width(70).Height(35).Build())
		}))
		hcHost := newPointerTestHeadless(t, hostRoot, 200, 100)
		hcHost.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 15, Y: 15}})
		showHostChild.Set(false)
		hcHost.Frame()
		if !hostOK || hostBounds != (Rect{X: 0, Y: 0, Width: 70, Height: 35}) {
			t.Fatalf("live transparent host nil retire bounds = (%+v, %v), want ({0 0 70 35}, true)", hostBounds, hostOK)
		}
		assertOracleClean(t, hcHost)
	})

	t.Run("hover_hidden_and_active_handler_removal_converge_with_oracle", func(t *testing.T) {
		woke := 0
		hoverHideStyle := NewStyle().Width(100).Height(50).Background(RGB(0x112233)).
			Hover(NewStyle().Hidden(true).Build()).Build()
		hc := newPointerTestHeadless(t, Div().Style(hoverHideStyle), 200, 100)
		hc.win.setOnNeedsFrame(func() { woke++ })
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		hc.Frame()
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("expected pending dirtyStyle after .Hover(Hidden(true)) retire, got %v", err)
		}
		if woke == 0 {
			t.Fatal("expected onNeedsFrame wakeup after .Hover(Hidden(true)) retire")
		}
		hc.Frame()
		assertOracleClean(t, hc)

		// Live visible .Active node removing OnPointer while captured marks dirtyStyle and converges next frame.
		hasHandler := NewState(true)
		ref := NewRef()
		lost := false
		woke = 0
		activeRoot := Func(func(cx *Cx) Element {
			d := Div().Ref(ref).Style(NewStyle().Width(100).Height(50).Active(NewStyle().Background(RGB(0x552211)).Build()).Build())
			if hasHandler.Get(cx) {
				d = d.OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { lost = true })
					}
					return true
				})
			}
			return d
		})
		hc2 := newPointerTestHeadless(t, activeRoot, 200, 100)
		hc2.win.setOnNeedsFrame(func() { woke++ })
		hc2.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc2.Frame()
		hasHandler.Set(false)
		hc2.Frame()
		if !lost {
			t.Fatal("expected onLost after removing OnPointer from captured node")
		}
		if woke == 0 {
			t.Fatal("expected onNeedsFrame wakeup after clearing active dynamic flag")
		}
		hc2.Frame()
		assertOracleClean(t, hc2)
	})
}

type simpleDivComp struct {
	render func() Element
}

func (s *simpleDivComp) Build(*Cx) Element { return s.render() }

func TestD3612SlowPathsAndBoundedStacks(t *testing.T) {
	t.Run("event_cx_and_env_stack_overflow", func(t *testing.T) {
		var el Element = Div().Style(NewStyle().Width(40).Height(40).Build())
		for i := range eventEnvStackCap + 2 {
			k := NewEnvironmentKey(i)
			el = WithEnvironment(k, i, el)
		}
		hc := newPointerTestHeadless(t, el, 100, 100)
		tNode := hc.win.pipeline.tree.rootNode()
		for tNode != nil && len(tNode.children) > 0 {
			tNode = tNode.children[0]
		}
		depths := make([]int, 0, eventCxStackCap+2)
		for range eventCxStackCap + 2 {
			_, d := hc.win.input.pushEventCx(hc.win.pipeline.tree, tNode, time.Unix(0, 0))
			depths = append(depths, d)
		}
		for _, d := range slices.Backward(depths) {
			hc.win.input.popEventCx(d)
		}
		if hc.win.input.eventCxDepth != 0 {
			t.Fatalf("eventCxDepth = %d, want 0", hc.win.input.eventCxDepth)
		}
	})

	t.Run("hover_chain_deep_leave_and_enter_fallback", func(t *testing.T) {
		var el Element = Div().Style(NewStyle().Width(40).Height(40).Build())
		for range nodeChainStackCap + 3 {
			el = Div(el).Style(NewStyle().Width(40).Height(40).Build())
		}
		hc := newPointerTestHeadless(t, el, 100, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if len(hc.win.input.hoverChain) <= nodeChainStackCap {
			t.Fatalf("hoverChain len = %d, want > %d", len(hc.win.input.hoverChain), nodeChainStackCap)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
		if len(hc.win.input.hoverChain) != 0 {
			t.Fatalf("hoverChain after leave len = %d, want 0", len(hc.win.input.hoverChain))
		}
	})

	t.Run("drain_post_events_budget_wakeup_panic_and_close", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div(), 100, 100)
		p := hc.win.pipeline
		wakes := 0
		hc.win.setOnNeedsFrame(func() { wakes++ })
		count := 0
		for range maxPostCommitEventsPerBatch + 1 {
			p.enqueuePostEvent(func() { count++ })
		}
		p.drainPostEvents()
		if count != maxPostCommitEventsPerBatch || wakes != 1 || !p.lifecycle.hasPostEvents() {
			t.Fatalf("budget drain: count=%d wakes=%d hasMore=%v", count, wakes, p.lifecycle.hasPostEvents())
		}
		p.drainPostEvents()
		if count != maxPostCommitEventsPerBatch+1 || wakes != 1 || p.lifecycle.hasPostEvents() {
			t.Fatalf("second drain: count=%d wakes=%d hasMore=%v", count, wakes, p.lifecycle.hasPostEvents())
		}
		// Panic inside e0 must preserve [e1, e2] FIFO order.
		var seq []string
		p.enqueuePostEvent(func() {
			seq = append(seq, "e0")
			panic("post boom")
		})
		p.enqueuePostEvent(func() { seq = append(seq, "e1") })
		p.enqueuePostEvent(func() { seq = append(seq, "e2") })
		func() {
			defer func() {
				if r := recover(); r != "post boom" {
					t.Fatalf("panic = %v, want post boom", r)
				}
			}()
			p.drainPostEvents()
		}()
		p.drainPostEvents()
		if !slices.Equal(seq, []string{"e0", "e1", "e2"}) {
			t.Fatalf("panic FIFO = %v, want [e0 e1 e2]", seq)
		}
		// Close inside callback halts remaining events.
		closedAfter := false
		p.enqueuePostEvent(func() { hc.Close() })
		p.enqueuePostEvent(func() { closedAfter = true })
		p.drainPostEvents()
		if closedAfter {
			t.Fatal("events after Close must not run")
		}
	})

	t.Run("bridge_invalid_enums_rejected", func(t *testing.T) {
		calls := 0
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(50).Height(50).Build()).OnPointer(func(*Cx, PointerEvent) bool {
			calls++
			return true
		}), 100, 100)
		hc.SendPointer(corebridge.PointerInput{Phase: 0, Type: corebridge.PointerTypeMouse, PositionX: 10, PositionY: 10})
		hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: 0, PositionX: 10, PositionY: 10})
		hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: 0xFF, PositionX: 10, PositionY: 10})
		if calls != 0 {
			t.Fatalf("invalid bridge pointer events delivered %d times, want 0", calls)
		}
		// Check mapBridgePointerType maps unknown to 0xFF, not PointerMouse(0).
		if got := mapBridgePointerType(0); got == PointerMouse {
			t.Fatal("unknown bridge pointer type must not map to PointerMouse")
		}
		if got := mapBridgePointerPhase(0); got != 0 {
			t.Fatalf("unknown bridge pointer phase = %d, want 0", got)
		}
		if got := mapBridgePointerButton(0xFF); got != PointerButton(0xFF) {
			t.Fatalf("unknown bridge pointer button = %d, want 255", got)
		}
	})
}

func TestR1RegressionsAndInvariants(t *testing.T) {
	t.Run("p0_1_captured_up_clears_other_button_active_flag", func(t *testing.T) {
		refA := NewRef()
		refB := NewRef()
		root := Div(
			Div().Ref(refA).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Active(NewStyle().Background(RGB(0x442211)).Build()).Build()),
			Div().Ref(refB).Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(60).Active(NewStyle().Background(RGB(0x112244)).Build()).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
						cx.CapturePointer(refB.NodeID(), ev.PointerID, nil)
					}
					return true
				}),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win := hc.win
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
		nA := win.pipeline.tree.arena.resolve(refA.NodeID())
		nB := win.pipeline.tree.arena.resolve(refB.NodeID())
		if nA.flags&flagHasActive != 0 {
			t.Fatal("A flagHasActive must clear when primary button releases during B secondary capture")
		}
		if nB.flags&flagHasActive == 0 {
			t.Fatal("B flagHasActive must remain set while secondary capture holds")
		}
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 120, Y: 20}})
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("p1_1_last_click_cleared_on_commit_even_without_active_targets", func(t *testing.T) {
		for _, mode := range []string{"disabled", "hidden", "dropClick"} {
			t.Run(mode, func(t *testing.T) {
				makeRoot := func(toggle *State[bool], dbls *int) Element {
					return Func(func(cx *Cx) Element {
						flag := toggle.Get(cx)
						d := Div().Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Build())
						switch mode {
						case "disabled":
							d = d.Disabled(flag).OnClick(func(*Cx) {}).OnDoubleClick(func(*Cx) { *dbls++ })
						case "hidden":
							d = d.Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Hidden(flag).Build()).OnClick(func(*Cx) {}).OnDoubleClick(func(*Cx) { *dbls++ })
						case "dropClick":
							if !flag {
								d = d.OnClick(func(*Cx) {}).OnDoubleClick(func(*Cx) { *dbls++ })
							}
						}
						return Div(d).Style(NewStyle().Width(200).Height(100).Build())
					})
				}
				// Path A: touch click leaves zero active targets.
				toggleT := NewState(false)
				dblsT := 0
				hcT := newPointerTestHeadless(t, makeRoot(toggleT, &dblsT), 200, 100)
				hcT.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
				hcT.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
				toggleT.Set(true)
				hcT.Frame()
				toggleT.Set(false)
				hcT.Frame()
				hcT.win.pipeline.now = hcT.win.pipeline.now.Add(100 * time.Millisecond)
				hcT.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
				hcT.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 1, Position: Point{X: 20, Y: 20}})
				if dblsT != 0 {
					t.Fatalf("touch mode %s: dbls = %d, want 0", mode, dblsT)
				}

				// Path B: mouse click then move to empty space leaves zero active targets.
				toggleM := NewState(false)
				dblsM := 0
				hcM := newPointerTestHeadless(t, makeRoot(toggleM, &dblsM), 200, 100)
				hcM.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				hcM.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				hcM.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 190, Y: 90}})
				toggleM.Set(true)
				hcM.Frame()
				toggleM.Set(false)
				hcM.Frame()
				hcM.win.pipeline.now = hcM.win.pipeline.now.Add(100 * time.Millisecond)
				hcM.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				hcM.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				if dblsM != 0 {
					t.Fatalf("mouse mode %s: dbls = %d, want 0", mode, dblsM)
				}
			})
		}
	})

	t.Run("double_click_explicit_without_leave_id_type_split_and_up_outside", func(t *testing.T) {
		clicks := 0
		dbls := 0
		hc := newPointerTestHeadless(t, Div(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(40).Build()).
				OnClick(func(*Cx) { clicks++ }).
				OnDoubleClick(func(*Cx) { dbls++ }),
		).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
		win := hc.win
		pt := Point{X: 20, Y: 20}
		tap := func(typ PointerType, id PointerID, explicit int, upPos Point) {
			win.sendPointer(PointerEvent{Phase: PointerDown, Type: typ, PointerID: id, Button: PointerButtonPrimary, Position: pt, Clicks: explicit})
			win.sendPointer(PointerEvent{Phase: PointerUp, Type: typ, PointerID: id, Button: PointerButtonPrimary, Position: upPos})
		}
		// Valid click followed immediately by explicit Clicks:1 (no Leave) then auto click => Clicks:2.
		tap(PointerMouse, MousePointerID, 0, pt)
		tap(PointerMouse, MousePointerID, 1, pt)
		tap(PointerMouse, MousePointerID, 0, pt)
		if dbls != 1 {
			t.Fatalf("explicit Clicks:1 without Leave dbls = %d, want 1", dbls)
		}
		// Explicit Clicks:2 without prior Leave.
		tap(PointerMouse, MousePointerID, 2, pt)
		if dbls != 2 {
			t.Fatalf("explicit Clicks:2 without Leave dbls = %d, want 2", dbls)
		}
		// Same ID, different Type: Touch(7) vs Pen(7).
		tap(PointerTouch, 7, 0, pt)
		tap(PointerPen, 7, 0, pt)
		// Same Type, different ID: Touch(7) vs Touch(8).
		tap(PointerTouch, 7, 0, pt)
		tap(PointerTouch, 8, 0, pt)
		// Up outside breaks double-click.
		tap(PointerMouse, MousePointerID, 0, pt)
		tap(PointerMouse, MousePointerID, 0, Point{X: 180, Y: 80})
		tap(PointerMouse, MousePointerID, 0, pt)
		if dbls != 2 || clicks < 9 {
			t.Fatalf("id/type/outside breakers: clicks=%d dbls=%d, want dbls=2 clicks>=9", clicks, dbls)
		}
	})

	t.Run("p1_2_capture_without_onpointer_survives_and_dropping_handler_retires", func(t *testing.T) {
		tick := NewState(0)
		refA := NewRef()
		refB := NewRef()
		lostB := 0
		root := Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div(
				Div().Ref(refA).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Build()).
					OnPointer(func(cx *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							cx.CapturePointer(refB.NodeID(), ev.PointerID, func(*Cx) { lostB++ })
						}
						return true
					}),
				Div().Ref(refB).Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(60).Active(NewStyle().Background(RGB(0x552211)).Build()).Build()),
			).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc := newPointerTestHeadless(t, root, 200, 100)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		tick.Set(1)
		hc.Frame()
		nB := hc.win.pipeline.tree.arena.resolve(refB.NodeID())
		if lostB != 0 || nB.flags&flagHasActive == 0 {
			t.Fatalf("capture on non-OnPointer node must survive unrelated frame: lostB=%d active=%v", lostB, nB.flags&flagHasActive != 0)
		}
		assertOracleClean(t, hc)

		// Capture target with OnPointer that later drops OnPointer fires frozen Cancel + onLost.
		hasPtr := NewState(true)
		refC := NewRef()
		var cLog []string
		dropRoot := Func(func(cx *Cx) Element {
			d := Div().Ref(refC).Style(NewStyle().Width(80).Height(60).Build())
			if hasPtr.Get(cx) {
				d = d.OnPointer(func(cx *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerDown:
						cx.CapturePointer(refC.NodeID(), ev.PointerID, func(*Cx) { cLog = append(cLog, "onLost") })
					case PointerCancel:
						cLog = append(cLog, "cancel")
					default:
					}
					return true
				})
			}
			return d
		})
		hcDrop := newPointerTestHeadless(t, dropRoot, 200, 100)
		hcDrop.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hasPtr.Set(false)
		hcDrop.Frame()
		if !slices.Equal(cLog, []string{"cancel", "onLost"}) {
			t.Fatalf("dropping OnPointer on captured node log = %v, want [cancel onLost]", cLog)
		}
		assertOracleClean(t, hcDrop)
	})

	t.Run("p1_3_pen_cross_device_no_double_leave_and_sanitize_and_idle_reclaim", func(t *testing.T) {
		for _, path := range []string{"cancel", "deactivate", "hideNode"} {
			t.Run(path, func(t *testing.T) {
				var leaves []PointerEvent
				hideA := NewState(false)
				root := Func(func(cx *Cx) Element {
					return Div(
						Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Hidden(hideA.Get(cx)).Build()).
							OnPointer(func(_ *Cx, ev PointerEvent) bool {
								if ev.Phase == PointerLeave {
									leaves = append(leaves, ev)
								}
								return true
							}),
						Div().Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(60).Build()),
					).Style(NewStyle().Width(200).Height(100).Build())
				})
				hc := newPointerTestHeadless(t, root, 200, 100)
				win := hc.win
				win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 7, Button: PointerButtonPrimary, Position: Point{X: 22, Y: 33}})
				// Mouse takes hover ownership with non-zero Modifiers and different Position.
				win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift | ModifierControl, Position: Point{X: 120, Y: 40}})
				if len(leaves) != 1 || leaves[0].Type != PointerPen || leaves[0].PointerID != 7 || leaves[0].Position != (Point{X: 22, Y: 33}) || leaves[0].Modifiers != 0 {
					t.Fatalf("unexpected pen leave on mouse hijack: %+v", leaves)
				}
				switch path {
				case "cancel":
					win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 7, Button: PointerButtonNone})
					if win.input.findSessionIdx(7, PointerPen) >= 0 {
						t.Fatal("expected Pen(7) session reclaimed on full Cancel")
					}
				case "deactivate":
					win.setActive(false)
				case "hideNode":
					hideA.Set(true)
					hc.Frame()
				}
				if len(leaves) != 1 {
					t.Fatalf("path %s emitted duplicate pen Leave: %+v", path, leaves)
				}
			})
		}

		// Reverse cross-device sanitize: Mouse(0) hovers A, Pen(7) with full non-zero attrs hijacks to B.
		var mouseLeaves []PointerEvent
		hcRev := newPointerTestHeadless(t, Div(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerLeave {
					mouseLeaves = append(mouseLeaves, ev)
				}
				return true
			}),
			Div().Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(60).Build()),
		).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
		hcRev.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 17, Y: 29}})
		hcRev.win.sendPointer(PointerEvent{
			Phase:       PointerMove,
			Type:        PointerPen,
			PointerID:   7,
			Eraser:      true,
			Modifiers:   ModifierShift,
			Position:    Point{X: 130, Y: 45},
			Pressure:    0.8,
			TiltX:       20,
			TiltY:       -15,
			Twist:       45,
			ContactSize: Size{Width: 10, Height: 12},
		})
		if len(mouseLeaves) != 1 {
			t.Fatalf("mouseLeaves len = %d, want 1", len(mouseLeaves))
		}
		ml := mouseLeaves[0]
		if ml.Type != PointerMouse || ml.PointerID != MousePointerID || ml.Position != (Point{X: 17, Y: 29}) ||
			ml.Eraser || ml.Modifiers != 0 || ml.Pressure != 0 || ml.TiltX != 0 || ml.TiltY != 0 || ml.Twist != 0 || ml.ContactSize != (Size{}) {
			t.Fatalf("cross-device mouse Leave leaked pen fields: %+v", ml)
		}
		// Pen LeaveWindow reclaims idle pen session.
		hcRev.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerPen, PointerID: 7})
		if hcRev.win.input.findSessionIdx(7, PointerPen) >= 0 {
			t.Fatal("expected idle Pen(7) session reclaimed on LeaveWindow")
		}
	})

	t.Run("hover_owner_reset_on_frame_revoke_and_panic", func(t *testing.T) {
		for _, mode := range []string{"frame", "panic"} {
			t.Run(mode, func(t *testing.T) {
				var hc *headlessCore
				bump := NewState(0)
				root := Func(func(cx *Cx) Element {
					_ = bump.Get(cx)
					return Div(
						Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerLeave {
								if mode != "frame" {
									panic("leave boom")
								}
								bump.Set(1)
								hc.Frame()
							}
							return false
						}),
					).Style(NewStyle().Width(200).Height(100).Build())
				})
				hc = newPointerTestHeadless(t, root, 200, 100)
				hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 7, Position: Point{X: 20, Y: 20}})
				func() {
					if mode == "panic" {
						defer func() { _ = recover() }()
					}
					hc.win.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerPen, PointerID: 7})
				}()
				if len(hc.win.input.hoverChain) != 0 || hc.win.input.hoverID != 0 || hc.win.input.hoverType != PointerMouse {
					t.Fatalf("hover invariant violated (%s): chain=%v id=%d typ=%d", mode, hc.win.input.hoverChain, hc.win.input.hoverID, hc.win.input.hoverType)
				}
			})
		}
	})

	t.Run("p1_4_pre_frame_snapshots_idempotent_zero_live_and_panic_clear", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(60).Build()), 200, 100)
		r := &hc.win.input
		// All-dead active target marks preFrameSnapshotsCaptured with zero length and is idempotent.
		r.hoverChain = []NodeID{999999}
		r.ensurePreFrameSnapshots(hc.win.pipeline.tree, time.Unix(0, 0), false)
		if !r.preFrameSnapshotsCaptured || len(r.preFrameSnapshots) != 0 {
			t.Fatalf("expected captured zero-length snapshot buffer, got captured=%v len=%d", r.preFrameSnapshotsCaptured, len(r.preFrameSnapshots))
		}
		r.ensurePreFrameSnapshots(hc.win.pipeline.tree, time.Unix(0, 0), false)
		r.clearPreFrameSnapshots()
		if r.preFrameSnapshotsCaptured || len(r.preFrameSnapshots) != 0 {
			t.Fatalf("clearPreFrameSnapshots must reset captured=false and len=0, got captured=%v len=%d", r.preFrameSnapshotsCaptured, len(r.preFrameSnapshots))
		}
		r.hoverChain = nil
		// Phase 1 panic unwind clears preFrameSnapshotsCaptured back to false.
		boom := NewState(false)
		hcPanic := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			if boom.Get(cx) {
				panic("p1 boom")
			}
			return Div().Style(NewStyle().Width(80).Height(60).Build())
		}), 200, 100)
		hcPanic.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		boom.Set(true)
		func() {
			defer func() { _ = recover() }()
			hcPanic.Frame()
		}()
		if hcPanic.win.input.preFrameSnapshotsCaptured || len(hcPanic.win.input.preFrameSnapshots) != 0 {
			t.Fatalf("Phase 1 panic defer must clear preFrameSnapshots, got captured=%v len=%d", hcPanic.win.input.preFrameSnapshotsCaptured, len(hcPanic.win.input.preFrameSnapshots))
		}
	})

	t.Run("real_pressed_single_button_cancel_and_p2_boundaries", func(t *testing.T) {
		// 1. Real chord single-button cancel: secondary preserves primary capture & hover;
		//    primary cancels capture + onLost while preserving hover.
		var log []string
		refA := NewRef()
		refB := NewRef()
		hc := newPointerTestHeadless(t, Div(
			Div().Ref(refA).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerDown:
					if ev.Button == PointerButtonPrimary {
						cx.CapturePointer(refB.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "B:onLost") })
					}
				case PointerCancel:
					log = append(log, "A:cancel:"+ev.Button.String())
				default:
				}
				return true
			}),
			Div().Ref(refB).Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					log = append(log, "B:cancel:"+ev.Button.String())
				}
				return true
			}),
		).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
		win := hc.win
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
		if len(win.input.hoverChain) == 0 || !win.input.pointers[0].capture.targetID.Valid() {
			t.Fatal("canceling secondary button must preserve primary capture and hoverChain")
		}
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary})
		if !slices.Equal(log, []string{"B:cancel:1", "A:cancel:1", "B:onLost"}) || len(win.input.hoverChain) == 0 {
			t.Fatalf("primary single-button cancel log=%v hoverLen=%d", log, len(win.input.hoverChain))
		}

		// 2. P2-1: Secondary held while Primary clicks (sets real lastClick), then Secondary cancel clears lastClick.
		dbls := 0
		var hoverPressures []float32
		hcP2 := newPointerTestHeadless(t, Div(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(60).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerEnter && ev.Buttons != 0 {
						hoverPressures = append(hoverPressures, ev.Pressure)
					}
					return false
				}).
				OnClick(func(*Cx) {}).
				OnDoubleClick(func(*Cx) { dbls++ }),
		).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
		w2 := hcP2.win
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 150, Y: 80}})
		// P2-2: moving into target during chord Down supplies Pressure == 0.5 on syncHoverChain Enter.
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if !slices.Equal(hoverPressures, []float32{0.5}) {
			t.Fatalf("hover Enter pressures with prevButtons!=0 = %v, want [0.5]", hoverPressures)
		}
		w2.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w2.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w2.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if dbls != 0 {
			t.Fatalf("secondary single-button cancel must break double-click, got dbls=%d", dbls)
		}

		// 3. P2-3: normalizeTwist(-1e-7) returns positive zero.
		gotTwist := normalizeTwist(-1e-7)
		if gotTwist != 0 || math.Signbit(float64(gotTwist)) {
			t.Fatalf("normalizeTwist(-1e-7) = %v (signbit=%v), want +0", gotTwist, math.Signbit(float64(gotTwist)))
		}
		// 4. Touch concurrent with mouse hover does not disturb hoverChain.
		w2.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		origHover := slices.Clone(w2.input.hoverChain)
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 3, Position: Point{X: 150, Y: 80}})
		w2.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 3, Position: Point{X: 150, Y: 80}})
		if !slices.Equal(w2.input.hoverChain, origHover) {
			t.Fatalf("touch disturbed mouse hoverChain: %v -> %v", origHover, w2.input.hoverChain)
		}
		// 5. Ancestor env/theme mutation + live child dropping OnPointer reads old env/theme.
		ek := NewEnvironmentKey("e0")
		es := NewState("old")
		useDark := NewState(false)
		keepPtr := NewState(true)
		var offEnv string
		var offBg Color
		hcLiveDrop := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			th := LightTheme()
			if useDark.Get(cx) {
				th = DarkTheme()
			}
			d := Div().Style(NewStyle().Width(80).Height(60).Build())
			if keepPtr.Get(cx) {
				d = d.OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerLeave {
						offEnv = ReadEnvironment(cx, ek)
						offBg = cx.Theme().Background
					}
					return true
				})
			}
			return WithTheme(th, WithEnvironment(ek, es.Get(cx), d))
		}), 200, 100)
		hcLiveDrop.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		useDark.Set(true)
		es.Set("new")
		keepPtr.Set(false)
		hcLiveDrop.Frame()
		if offEnv != "old" || offBg != LightTheme().Background {
			t.Fatalf("live OnPointer drop read wrong snapshot env=%q bg=%+v", offEnv, offBg)
		}
		// 6. Touch Up reentering hide() emits zero duplicate Cancel/Leave.
		var tuLog []string
		var hcTU *headlessCore
		hcTU = newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(60).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			tuLog = append(tuLog, ev.Phase.String())
			if ev.Phase == PointerUp {
				hcTU.win.hide()
			}
			return true
		}), 200, 100)
		hcTU.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 4, Position: Point{X: 20, Y: 20}})
		tuLog = nil
		hcTU.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 4, Position: Point{X: 20, Y: 20}})
		if !slices.Equal(tuLog, []string{"up", "leave"}) {
			t.Fatalf("touch Up reentering hide log = %v, want [up leave]", tuLog)
		}
	})
}

func (b PointerButton) String() string {
	switch b {
	case PointerButtonPrimary:
		return "1"
	case PointerButtonSecondary:
		return "2"
	default:
		return "other"
	}
}
