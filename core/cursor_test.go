package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type fakeCursorPlat struct {
	width, height, scale float32
	title                string
	cursors              []platform.Cursor
	onSetCursor          func(platform.Cursor)
}

func newFakeCursorPlat() *fakeCursorPlat {
	return &fakeCursorPlat{width: 200, height: 120, scale: 1}
}

func (f *fakeCursorPlat) Target() platform.SurfaceTarget         { return platform.SurfaceTarget{} }
func (f *fakeCursorPlat) Size() (width, height, scale float32)   { return f.width, f.height, f.scale }
func (f *fakeCursorPlat) SetTitle(title string)                  { f.title = title }
func (f *fakeCursorPlat) RequestFrame()                          {}
func (f *fakeCursorPlat) SetTextInput(*platform.TextInput)       {}
func (f *fakeCursorPlat) SetKeyCapture(bool)                     {}
func (f *fakeCursorPlat) PublishesAccessibility() bool           { return false }
func (f *fakeCursorPlat) SetAccessibility(*platform.AXNode)      {}
func (f *fakeCursorPlat) SyncHosts([]platform.HostSpec)          {}
func (f *fakeCursorPlat) HostCommand(string, any) error          { return nil }
func (f *fakeCursorPlat) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }
func (f *fakeCursorPlat) Activate()                              {}
func (f *fakeCursorPlat) Hide()                                  {}
func (f *fakeCursorPlat) Minimize()                              {}
func (f *fakeCursorPlat) ToggleMaximize()                        {}
func (f *fakeCursorPlat) Close()                                 {}
func (f *fakeCursorPlat) SetCursor(c platform.Cursor) {
	f.cursors = append(f.cursors, c)
	if f.onSetCursor != nil {
		f.onSetCursor(c)
	}
}

func TestCursorLeaveUpMoveOutsideAndFullCancelIdentity(t *testing.T) {
	// Verify all 7 cursor enum values and out-of-range fallback.
	for i := CursorDefault; i <= CursorGrabbing; i++ {
		if got := toPlatformCursor(i); got != platform.Cursor(i) {
			t.Fatalf("toPlatformCursor(%d) = %d, want %d", i, got, i)
		}
	}
	if got := toPlatformCursor(Cursor(99)); got != platform.CursorDefault {
		t.Fatalf("toPlatformCursor(99) = %v, want CursorDefault", got)
	}
	if pointInViewport(nil, Point{X: 1, Y: 1}) {
		t.Fatal("pointInViewport(nil) must be false")
	}

	var capHandle CaptureHandle
	captureNext := false
	hc := newPointerTestHeadless(t, Div().
		Style(NewStyle().Width(100).Height(80).Cursor(CursorPointer).Build()).
		OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown && captureNext {
				capHandle = cx.CapturePointer(ev.Target, ev.PointerID, nil)
				return true
			}
			return false
		}), 120, 100)
	defer hc.Close()

	fp := newFakeCursorPlat()
	hc.win.plat = fp
	w := hc.win

	// 1. Captured Leave (written BEFORE capture early-return) -> ReleasePointer leaves 0 ghost cursor.
	captureNext = true
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	captureNext = false
	if !capHandle.Valid() || w.cursor.committed != CursorPointer {
		t.Fatalf("captured down: cap=%v cursor=%v", capHandle.Valid(), w.cursor.committed)
	}
	w.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
	if w.input.cursorVisual.state != cursorPosOutside {
		t.Fatalf("Leave while captured must set cursorPosOutside, got %v", w.input.cursorVisual.state)
	}
	// Still captured -> L2 keeps CursorPointer.
	if w.cursor.committed != CursorPointer {
		t.Fatalf("while captured after Leave, cursor = %v, want CursorPointer", w.cursor.committed)
	}
	w.releasePointer(capHandle)
	if w.cursor.committed != CursorDefault {
		t.Fatalf("ReleasePointer after captured Leave must settle to CursorDefault, got %v", w.cursor.committed)
	}
	// Clean up held primary button.
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})

	// 2. Captured Leave -> Up(lastInsidePos) must NOT flip back to cursorPosInside.
	captureNext = true
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	captureNext = false
	w.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if w.input.cursorVisual.state != cursorPosOutside || w.cursor.committed != CursorDefault {
		t.Fatalf("Leave->Up(lastInsidePos): state=%v cursor=%v, want Outside/Default", w.input.cursorVisual.state, w.cursor.committed)
	}

	// 3. Captured Leave -> Move(outside) -> Up(outside) remains cursorPosOutside; also uncaptured Up(outside) sets outside.
	captureNext = true
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	captureNext = false
	w.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: -5, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: -5, Y: 20}})
	if w.input.cursorVisual.state != cursorPosOutside || w.cursor.committed != CursorDefault {
		t.Fatalf("Leave->Move(outside)->Up(outside): state=%v cursor=%v", w.input.cursorVisual.state, w.cursor.committed)
	}
	// Uncaptured Down inside then Up outside viewport sets cursorPosOutside.
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("Down inside cursor=%v, want Pointer", w.cursor.committed)
	}
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 500, Y: 20}})
	if w.input.cursorVisual.state != cursorPosOutside || w.cursor.committed != CursorDefault {
		t.Fatalf("Up outside viewport: state=%v cursor=%v", w.input.cursorVisual.state, w.cursor.committed)
	}
	// Down outside viewport when outside stays outside; Move inside -> Move outside transitions inside -> outside.
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("Move inside cursor=%v, want Pointer", w.cursor.committed)
	}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 200, Y: 20}})
	if w.input.cursorVisual.state != cursorPosOutside || w.cursor.committed != CursorDefault {
		t.Fatalf("Move outside cursor=%v state=%v", w.cursor.committed, w.input.cursorVisual.state)
	}
	// Down inside, then Up inside sets cursorPosInside.
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if w.input.cursorVisual.state != cursorPosInside || w.cursor.committed != CursorPointer {
		t.Fatalf("Up inside: state=%v cursor=%v", w.input.cursorVisual.state, w.cursor.committed)
	}

	// 4. Mouse inside + unrelated Pen FullCancel preserves Mouse cursor; same-pointer FullCancel resets to cursorPosUnknown.
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 9, Button: PointerButtonNone})
	if w.input.cursorVisual.state != cursorPosInside || w.cursor.committed != CursorPointer {
		t.Fatalf("unrelated Pen FullCancel erased mouse cursorVisual: state=%v cursor=%v", w.input.cursorVisual.state, w.cursor.committed)
	}
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone})
	if w.input.cursorVisual.state != cursorPosUnknown || w.cursor.committed != CursorDefault {
		t.Fatalf("same-pointer FullCancel did not reset cursorVisual: state=%v cursor=%v", w.input.cursorVisual.state, w.cursor.committed)
	}

	// 5. PointerTouch never pollutes cursorVisual (including live-session PointerLeave).
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 3, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerTouch, PointerID: 3, Position: Point{X: 25, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerTouch, PointerID: 3})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerTouch, PointerID: 3, Button: PointerButtonPrimary, Position: Point{X: 25, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 4, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerTouch, PointerID: 4, Button: PointerButtonNone})
	if w.input.cursorVisual.state != cursorPosUnknown || w.cursor.committed != CursorDefault {
		t.Fatalf("PointerTouch polluted cursorVisual: %+v cursor=%v", w.input.cursorVisual, w.cursor.committed)
	}

	// 6. Honest reactivation policy: hide()/setActive(false) reset immediately to CursorDefault;
	//    show()/setActive(true) keep CursorDefault until next real pointer event.
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("pre-hide cursor=%v, want Pointer", w.cursor.committed)
	}
	fp.cursors = nil
	w.hide()
	if w.cursor.committed != CursorDefault || len(fp.cursors) != 1 || fp.cursors[0] != platform.CursorDefault {
		t.Fatalf("hide() must flush CursorDefault immediately: committed=%v calls=%+v", w.cursor.committed, fp.cursors)
	}
	fp.cursors = nil
	w.show()
	if w.cursor.committed != CursorDefault || len(fp.cursors) != 0 {
		t.Fatalf("show() must stay CursorDefault with 0 calls until next pointer event: committed=%v calls=%+v", w.cursor.committed, fp.cursors)
	}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("Move after show() cursor=%v, want Pointer", w.cursor.committed)
	}
	fp.cursors = nil
	w.setActive(false)
	if w.cursor.committed != CursorDefault || len(fp.cursors) != 1 || fp.cursors[0] != platform.CursorDefault {
		t.Fatalf("setActive(false) must flush CursorDefault immediately: committed=%v calls=%+v", w.cursor.committed, fp.cursors)
	}
	fp.cursors = nil
	w.setActive(true)
	if w.cursor.committed != CursorDefault || len(fp.cursors) != 0 {
		t.Fatalf("setActive(true) must stay CursorDefault with 0 calls until next pointer event: committed=%v calls=%+v", w.cursor.committed, fp.cursors)
	}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
	if w.cursor.committed != CursorPointer {
		t.Fatalf("Move after setActive(true) cursor=%v, want Pointer", w.cursor.committed)
	}
}

func TestCursorOwnershipIdentityAndMultiButtonCapture(t *testing.T) {
	t.Run("multi_button_capture_unconditional_dirty", func(t *testing.T) {
		var capHandle CaptureHandle
		hc := newPointerTestHeadless(t, Row(
			Div().ID("a").
				Style(NewStyle().Width(60).Height(60).
					Cursor(CursorGrab).
					Active(NewStyle().Cursor(CursorGrabbing).Build()).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown && ev.Button == PointerButtonPrimary {
						capHandle = cx.CapturePointer(ev.Target, ev.PointerID, nil)
						return true
					}
					return false
				}),
			Div().ID("b").Style(NewStyle().Width(60).Height(60).Cursor(CursorText).Build()),
		), 140, 80)
		defer hc.Close()

		fp := newFakeCursorPlat()
		hc.win.plat = fp
		w := hc.win

		// Secondary press on A sets flagHasActive == true via press slot.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		// Primary down on A acquires capture while flagHasActive is ALREADY true (syncInteractionFlags sees no bit flip).
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if !capHandle.Valid() {
			t.Fatal("expected capture on A")
		}
		// Move over B: L2 capture keeps A's CursorGrabbing.
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 80, Y: 20}})
		if w.cursor.committed != CursorGrabbing {
			t.Fatalf("while captured over B, cursor=%v, want Grabbing", w.cursor.committed)
		}
		// Release capture while secondary press STILL holds flagHasActive == true on A:
		// unconditional markCursorDirty switches to B's CursorText immediately!
		w.releasePointer(capHandle)
		if w.cursor.committed != CursorText {
			t.Fatalf("after capture release over B, cursor=%v, want CursorText", w.cursor.committed)
		}
	})

	t.Run("l1_drag_and_l2_capture_identity_preference_and_fallback", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Row(
			Div().ID("penBox").
				Style(NewStyle().Width(60).Height(60).
					Cursor(CursorResizeEW).
					Dragging(NewStyle().Cursor(CursorResizeEW).Build()).Build()).
				OnDrag(func(*Cx, DragEvent) {}),
			Div().ID("mouseBox").
				Style(NewStyle().Width(60).Height(60).
					Cursor(CursorResizeNS).
					Dragging(NewStyle().Cursor(CursorResizeNS).Build()).Build()).
				OnDrag(func(*Cx, DragEvent) {}),
		), 140, 80)
		defer hc.Close()
		w := hc.win
		w.plat = newFakeCursorPlat()

		// Pen starts L1 drag on penBox first (index 0 in r.pointers).
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 5, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerPen, PointerID: 5, Position: Point{X: 30, Y: 20}})
		if w.cursor.committed != CursorResizeEW {
			t.Fatalf("pen drag cursor=%v, want ResizeEW", w.cursor.committed)
		}

		// Mouse starts L1 drag on mouseBox second (cursorVisual now belongs to Mouse).
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 80, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 90, Y: 20}})
		if w.cursor.committed != CursorResizeNS {
			t.Fatalf("mouse drag (matching cursorVisual) cursor=%v, want ResizeNS", w.cursor.committed)
		}

		// End mouse drag via single-button primary cancel -> smoothly falls back to pen L1 drag (ResizeEW).
		w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary})
		if w.cursor.committed != CursorResizeEW {
			t.Fatalf("fallback to pen drag cursor=%v, want ResizeEW", w.cursor.committed)
		}

		// FullCancel pen drag -> settles to mouse L3 position (mouseBox -> ResizeNS).
		w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 5, Button: PointerButtonNone})
		if w.cursor.committed != CursorResizeNS {
			t.Fatalf("after pen FullCancel, cursor=%v, want ResizeNS", w.cursor.committed)
		}

		// Also cover L2 capture identity preference and fallback (Pen capture + Mouse capture).
		var capA, capB CaptureHandle
		hc2 := newPointerTestHeadless(t, Row(
			Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorGrab).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						capA = cx.CapturePointer(ev.Target, ev.PointerID, nil)
						return true
					}
					return false
				}),
			Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorPointer).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						capB = cx.CapturePointer(ev.Target, ev.PointerID, nil)
						return true
					}
					return false
				}),
		), 140, 80)
		defer hc2.Close()
		w2 := hc2.win
		w2.plat = newFakeCursorPlat()

		// Pen captures left box (Grab), Mouse captures right box (Pointer, cursorVisual=Mouse).
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerPen, PointerID: 11, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w2.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 80, Y: 20}})
		if !capA.Valid() || !capB.Valid() || w2.cursor.committed != CursorPointer {
			t.Fatalf("L2 matchVisual: capA=%v capB=%v cursor=%v", capA.Valid(), capB.Valid(), w2.cursor.committed)
		}
		// Single-button cancel on mouse capture -> fallback to non-matching pen capture (Grab).
		w2.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary})
		if w2.cursor.committed != CursorGrab {
			t.Fatalf("L2 fallback to pen capture cursor=%v, want CursorGrab", w2.cursor.committed)
		}
		// FullCancel on pen capture -> settles cleanly.
		w2.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerPen, PointerID: 11, Button: PointerButtonNone})
		if w2.cursor.committed != CursorPointer {
			t.Fatalf("after pen capture FullCancel cursor=%v, want CursorPointer", w2.cursor.committed)
		}
	})

	t.Run("consumed_outside_up_and_retire_session_capture", func(t *testing.T) {
		showBox := NewState(true)
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			var box Element
			if showBox.Get(cx) {
				box = Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorGrab).Build()).
					OnPointer(func(cx *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							_ = cx.CapturePointer(ev.Target, ev.PointerID, nil)
							return true
						}
						return false
					})
			}
			return Div(box).Style(NewStyle().Width(120).Height(100).Cursor(CursorDefault).Build())
		}), 120, 100)
		defer hc.Close()
		w := hc.win
		w.plat = newFakeCursorPlat()

		// Acquire capture then unmount box -> retireSessionCapture clears capture and marks cursor dirty.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if w.cursor.committed != CursorGrab {
			t.Fatalf("captured cursor=%v, want CursorGrab", w.cursor.committed)
		}
		showBox.Set(false)
		hc.Frame()
		if w.cursor.committed != CursorDefault {
			t.Fatalf("after retireSessionCapture unmount cursor=%v, want CursorDefault", w.cursor.committed)
		}
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})

		// handleConsumedOutsideUp clearing capture: simulate consumedOutsideButtons on active capture session.
		showBox.Set(true)
		hc.Frame()
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if w.cursor.committed != CursorGrab {
			t.Fatalf("re-captured cursor=%v, want CursorGrab", w.cursor.committed)
		}
		idx := w.input.findSessionIdx(MousePointerID, PointerMouse)
		w.input.pointers[idx].secondary.consumedOutsideButtons |= PointerButtonsPrimary
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 110, Y: 90}})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("after handleConsumedOutsideUp cursor=%v, want CursorDefault", w.cursor.committed)
		}
	})
}

func TestCursorStaticPointerLiveHoverOverlayAndComputedCheck(t *testing.T) {
	t.Run("static_pointer_live_hover_and_static_style_rs_non_nil", func(t *testing.T) {
		swap := NewState(false)
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			if !swap.Get(cx) {
				// Static node with NO cursor (tests static style hasCursor==false).
				return Div().Style(NewStyle().Width(120).Height(80).Build())
			}
			// Dynamic hover-only cursor node moves under stationary pointer without any new pointer event.
			return Row(
				Div().Style(NewStyle().Width(60).Height(80).
					Hover(NewStyle().Cursor(CursorPointer).Build()).Build()),
				// Static style WITH cursor (isResolved == false, rs != nil).
				Div().Style(NewStyle().Width(60).Height(80).Cursor(CursorResizeEW).Build()),
			)
		}), 120, 80)
		defer hc.Close()
		w := hc.win
		w.plat = newFakeCursorPlat()

		// Park stationary pointer at (20, 20).
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("initial cursor=%v, want Default", w.cursor.committed)
		}

		// Layout moves hover-cursor node under stationary pointer; frame commit resolves live hover L3!
		swap.Set(true)
		hc.Frame()
		if w.cursor.committed != CursorPointer {
			t.Fatalf("stationary pointer live hover cursor=%v, want CursorPointer", w.cursor.committed)
		}

		// Move onto static style cursor node (tests hasStaticStyleOnly with sCursor != 0).
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 80, Y: 20}})
		if w.cursor.committed != CursorResizeEW {
			t.Fatalf("static style cursor=%v, want CursorResizeEW", w.cursor.committed)
		}
	})

	t.Run("overlay_hover_no_false_defer_and_modal_disabled_isolation", func(t *testing.T) {
		isModal := NewState(true)
		var editState TextFieldState
		var ovHostRef Ref
		ovPos := Point{X: 20, Y: 20}
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div().Style(NewStyle().Width(120).Height(100).Cursor(CursorGrab).Build()),
				Overlay(OverlaySpec{
					Modal:    isModal.Get(cx),
					Position: &ovPos,
					Content: func(*Cx) Element {
						return Column(
							Div().Style(NewStyle().Width(80).Height(30).
								Hover(NewStyle().Cursor(CursorPointer).Build()).Build()),
							EditableText(EditableTextSpec{
								State: &editState,
							}).Style(NewStyle().Width(80).Height(30).Build()),
						).Style(NewStyle().Width(80).Height(60).Build())
					},
				}),
			).Ref(&ovHostRef).
				Disabled(true).
				Style(NewStyle().Width(120).Height(100).
					Hover(NewStyle().Cursor(CursorResizeNS).Build()).Build())
		}), 120, 100)
		defer hc.Close()
		w := hc.win
		fp := newFakeCursorPlat()
		w.plat = fp

		// 1. Modal Overlay under Disabled(true) ancestor must NOT inherit ancestor disabled:
		//    hovering inside modal sets ovDirtyStyle + subDirtyOverlay on root, and MUST flush immediately!
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 60, Y: 35}})
		if w.cursor.committed != CursorPointer {
			t.Fatalf("hover inside modal under disabled ancestor cursor=%v, want CursorPointer", w.cursor.committed)
		}
		if w.cursor.dirty {
			t.Fatal("overlay hover must not false-defer cursor dirty flag")
		}
		// EditableText inside modal under disabled ancestor defaults to CursorText (Q1=A).
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 60, Y: 65}})
		if w.cursor.committed != CursorText {
			t.Fatalf("EditableText inside modal under disabled ancestor cursor=%v, want CursorText", w.cursor.committed)
		}

		// 2. Active overlay structural/layout dirty DOES defer cursor until frame commits.
		ovNode := w.pipeline.tree.arena.resolve(w.pipeline.tree.overlays[0])
		ov := ovNode.overlayCold()
		root := w.pipeline.tree.rootNode()
		hadSubDirtyOverlay := root.dirty&subDirtyOverlay != 0
		ov.ovDirty |= ovDirtyLayout
		root.dirty |= subDirtyOverlay
		if !w.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("expected ovDirtyLayout to defer cursor resolution")
		}
		ov.ovDirty &^= ovDirtyLayout
		ovNode.addInhDirtyMask(inhTheme)
		if !w.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("expected ovNode inhDirtyMask to defer cursor resolution")
		}
		ovNode.setInhDirtyMask(0)
		// Preserve any subDirtyOverlay bubbled by step 1's pointer hover so the
		// next Frame()'s clearOverlaySubDirty(root) walks down to descendants.
		if !hadSubDirtyOverlay {
			root.dirty &^= subDirtyOverlay
		}

		// 3. Non-modal overlay under Disabled(true) ancestor DOES inherit disabled -> blocks EditableText CursorText.
		isModal.Set(false)
		hc.Frame()
		if w.cursor.committed != CursorDefault {
			t.Fatalf("EditableText inside non-modal under disabled ancestor cursor=%v, want CursorDefault", w.cursor.committed)
		}
		// Also test nodeBlockedByOverlay: re-open modal, inspect cursor on blocked main-layer node directly.
		isModal.Set(true)
		hc.Frame()
		mainChild := w.pipeline.tree.rootNode().children[0]
		if got, ready := resolveCursorFromNode(w.pipeline.tree, mainChild, false); !ready || got != CursorDefault {
			t.Fatalf("nodeBlockedByOverlay cursor = (%v, %v), want (Default, true)", got, ready)
		}
	})

	t.Run("computedCheck_to_computedClean_early_exit_flushes_cursor", func(t *testing.T) {
		raw := NewState(0)
		// Parity stays 0 when raw changes from 0 -> 2, causing rootSub.state == computedCheck -> computedClean early exit!
		parity := NewComputed(func(rc ReadContext) int {
			return raw.Get(rc) % 2
		})
		hc := newPointerTestHeadless(t, Column(Each([]int{0}, func(int) string { return "k" }, func(cx *Cx, _, _ int) Element {
			_ = parity.Get(cx)
			return Div().Style(NewStyle().Width(120).Height(80).Cursor(CursorPointer).Build())
		})), 120, 80)
		defer hc.Close()

		w := hc.win
		fp := newFakeCursorPlat()
		w.plat = fp

		// Transition rootSub to computedCheck without changing parity value.
		raw.Set(2)
		if w.pipeline.tree.rootSub.state != computedCheck {
			t.Fatalf("rootSub.state = %v, want computedCheck", w.pipeline.tree.rootSub.state)
		}
		rendersBefore := hc.Counters().Renders

		// Move pointer while rootSub is computedCheck: !ready MUST retain w.cursor.dirty == true!
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		if !w.cursor.dirty {
			t.Fatal("expected w.cursor.dirty retained when !ready under computedCheck")
		}
		if w.cursor.committed != CursorDefault {
			t.Fatalf("cursor flushed prematurely under computedCheck: %v", w.cursor.committed)
		}

		// Frame() sees parity unchanged -> skips executeFramePipeline (computedCheck -> computedClean early exit),
		// and defer exit MUST immediately flush cursor to CursorPointer and clear dirty!
		hc.Frame()
		if hc.Counters().Renders != rendersBefore {
			t.Fatalf("expected computedCheck early exit with 0 renders, got %d -> %d", rendersBefore, hc.Counters().Renders)
		}
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("after computedCheck early exit: dirty=%v committed=%v, want false/CursorPointer", w.cursor.dirty, w.cursor.committed)
		}
	})

	t.Run("pending_scroll_and_dirty_summary_defer_cursor", func(t *testing.T) {
		var sc ScrollController
		hc := newPointerTestHeadless(t, ScrollView(ScrollViewSpec{
			Controller: &sc,
			Child:      Div().Style(NewStyle().Width(120).Height(300).Cursor(CursorPointer).Build()),
		}).Style(NewStyle().Width(120).Height(80).Build()), 120, 80)
		defer hc.Close()
		w := hc.win
		w.plat = newFakeCursorPlat()

		sc.ScrollTo(w.pipeline.tree.baseCx(), Point{Y: 40}, ScrollOptions{})
		if !w.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("expected pending scroll work to defer cursor resolution")
		}
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		if !w.cursor.dirty {
			t.Fatal("expected dirty cursor retained while scroll work pending")
		}
		hc.Frame()
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("after scroll frame: dirty=%v committed=%v, want false/CursorPointer", w.cursor.dirty, w.cursor.committed)
		}
	})
}

func TestCursorFoldEquivalentDifferentialAndStackCap(t *testing.T) {
	t.Run("differential_equivalence_and_edge_cases", func(t *testing.T) {
		// Cover single spec + 3-spec styleChain (s0, s1, *more), all 5 state slots,
		// inherited ctxHidden, collapsed parent (styleHidBuf != flagCollapsed),
		// ownHidden fallback with .Hover(Hidden(true)), transparent host,
		// disabled with/without cursor, and EditableText default CursorText.
		s0 := NewStyle().Width(100).Height(60).Cursor(CursorDefault).
			Hover(NewStyle().Cursor(CursorPointer).Build()).Build()
		s1 := NewStyle().
			Focus(NewStyle().Cursor(CursorText).Build()).
			Active(NewStyle().Cursor(CursorGrab).Build()).Build()
		s2 := NewStyle().
			Disabled(NewStyle().Cursor(CursorResizeEW).Build()).
			Dragging(NewStyle().Cursor(CursorGrabbing).Build()).Build()
		sHoverHide := NewStyle().Width(80).Height(40).
			Hover(NewStyle().Hidden(true).Cursor(CursorPointer).Build()).Build()
		sBaseHide := NewStyle().Width(80).Height(40).Hidden(true).
			Hover(NewStyle().Cursor(CursorPointer).Build()).Build()

		var chainRef, singleRef, hoverHideRef, baseHideRef, editRef, editDisRef, collapsedChildRef, transRef Ref
		var editState1, editState2 TextFieldState

		hc := newPointerTestHeadless(t, Column(
			Div().Ref(&chainRef).Style(s0, s1, s2),
			Div().Ref(&singleRef).Style(NewStyle().Width(80).Height(40).
				Hover(NewStyle().Cursor(CursorPointer).Build()).
				Focus(NewStyle().Cursor(CursorText).Build()).
				Active(NewStyle().Cursor(CursorGrab).Build()).
				Disabled(NewStyle().Cursor(CursorResizeNS).Build()).
				Dragging(NewStyle().Cursor(CursorGrabbing).Build()).Build()),
			Div().Ref(&hoverHideRef).Style(sHoverHide),
			Div().Ref(&baseHideRef).Style(sBaseHide),
			EditableText(EditableTextSpec{State: &editState1}).Style(NewStyle().Width(80).Height(20).Build()).Ref(&editRef),
			EditableText(EditableTextSpec{State: &editState2}).Style(NewStyle().Width(80).Height(20).Build()).Ref(&editDisRef).Disabled(true),
			// Collapsed parent (flagCollapsed) with visible child: parentCtxHid must stay false!
			Div(
				Div().Ref(&collapsedChildRef).Style(NewStyle().Width(40).Height(20).
					Hover(NewStyle().Cursor(CursorPointer).Build()).Build()),
			).Style(NewStyle().Width(40).Height(20).Build()),
			// Transparent host wrapping a cursor node.
			Func(func(*Cx) Element {
				return Div().Ref(&transRef).Style(NewStyle().Width(40).Height(20).Cursor(CursorGrab).Build())
			}),
		), 200, 400)
		defer hc.Close()

		tree := hc.win.pipeline.tree
		// Differential check across all combinations of flags on both chainRef and singleRef.
		combos := []struct {
			flags       nodeFlags
			effDisabled bool
			ctxHidden   bool
			assumeHover bool
		}{
			{0, false, false, false},
			{0, false, false, true},
			{flagHasFocus, false, false, false},
			{flagHasHover | flagHasFocus, false, false, false},
			{flagHasHover | flagHasActive, false, false, false},
			{flagHasHover | flagHasActive, true, false, false},
			{flagHasActive | flagHasDragging, false, false, false},
			{flagHasHover | flagHasDragging, false, true, false},
			{flagHasFocus | flagHasDragging, true, true, true},
		}
		for _, target := range []*RenderNode{
			tree.arena.resolve(chainRef.NodeID()),
			tree.arena.resolve(singleRef.NodeID()),
			tree.arena.resolve(hoverHideRef.NodeID()),
			tree.arena.resolve(baseHideRef.NodeID()),
		} {
			origFlags := target.flags
			for _, cb := range combos {
				target.flags = (origFlags &^ (flagHasHover | flagHasFocus | flagHasActive | flagHasDragging | flagDisabled)) | cb.flags
				desired := computeCursorDesiredFlags(target, cb.effDisabled, cb.ctxHidden, 0, cb.assumeHover)
				var ref resolvedStyle
				foldNodeCoreAndStates(target, desired, &ref)
				if desired&transientPointerStateFlags != 0 && ref.set[0]&sDisplay != 0 && ref.hidden {
					base := desired &^ transientPointerStateFlags
					var baseRef resolvedStyle
					foldNodeCoreAndStates(target, base, &baseRef)
					if baseRef.set[0]&sDisplay != 0 && baseRef.hidden {
						ref = baseRef
					}
				}
				wantHasC := ref.set[0]&sCursor != 0
				wantC := CursorDefault
				if wantHasC {
					wantC = ref.cursor
				}
				wantOwnHid := ref.set[0]&sDisplay != 0 && ref.hidden

				gotC, gotHasC, gotOwnHid := foldNodeCursorOnly(target, cb.effDisabled, cb.ctxHidden, 0, cb.assumeHover)
				if gotC != wantC || gotHasC != wantHasC || gotOwnHid != wantOwnHid {
					t.Fatalf("differential mismatch on node %d combo %+v: got=(%v,%v,%v) want=(%v,%v,%v)",
						target.id, cb, gotC, gotHasC, gotOwnHid, wantC, wantHasC, wantOwnHid)
				}
			}
			target.flags = origFlags
		}

		// Verify EditableText enabled -> CursorText, disabled without cursor -> CursorDefault.
		if c, ok := resolveCursorFromNode(tree, tree.arena.resolve(editRef.NodeID()), false); !ok || c != CursorText {
			t.Fatalf("enabled EditableText cursor=(%v,%v), want (Text,true)", c, ok)
		}
		if c, ok := resolveCursorFromNode(tree, tree.arena.resolve(editDisRef.NodeID()), false); !ok || c != CursorDefault {
			t.Fatalf("disabled EditableText cursor=(%v,%v), want (Default,true)", c, ok)
		}
		// Disabled node WITH explicit disabled cursor returns that cursor.
		singleNode := tree.arena.resolve(singleRef.NodeID())
		singleNode.flags |= flagOwnDisabled
		if c, ok := resolveCursorFromNode(tree, singleNode, false); !ok || c != CursorResizeNS {
			t.Fatalf("disabled node with explicit disabled cursor=(%v,%v), want (ResizeNS,true)", c, ok)
		}
		singleNode.flags &^= flagOwnDisabled

		// Verify cached dynamic style reuse branch (canReuseDynCursorStyle == true) with and without sCursor.
		chainNode := tree.arena.resolve(chainRef.NodeID())
		if c, ok := resolveCursorFromNode(tree, chainNode, false); !ok || c != CursorDefault {
			t.Fatalf("cached dyn style with cursor=(%v,%v), want (Default,true)", c, ok)
		}
		hoverHideNode := tree.arena.resolve(hoverHideRef.NodeID())
		if c, ok := resolveCursorFromNode(tree, hoverHideNode, false); !ok || c != CursorDefault {
			t.Fatalf("cached dyn style without cursor=(%v,%v), want (Default,true)", c, ok)
		}

		// Verify transparent host and nil target and dead/collapsed nodes.
		if c, ok := resolveCursorFromNode(tree, tree.arena.resolve(transRef.NodeID()), false); !ok || c != CursorGrab {
			t.Fatalf("transparent host child cursor=(%v,%v), want (Grab,true)", c, ok)
		}
		if c, ok := resolveCursorFromNode(tree, nil, false); !ok || c != CursorDefault {
			t.Fatalf("nil target cursor=(%v,%v), want (Default,true)", c, ok)
		}
		colChild := tree.arena.resolve(collapsedChildRef.NodeID())
		colChild.parentPtr.flags |= flagCollapsed
		if c, ok := resolveCursorFromNode(tree, colChild, true); !ok || c != CursorPointer {
			t.Fatalf("child under collapsed parent should resolve own cursor without parentCtxHid stripping hover: (%v,%v)", c, ok)
		}
		colChild.flags |= flagCollapsed
		if c, ok := resolveCursorFromNode(tree, colChild, true); !ok || c != CursorDefault {
			t.Fatalf("collapsed target must return CursorDefault, got (%v,%v)", c, ok)
		}
		colChild.flags &^= flagCollapsed
		colChild.parentPtr.flags &^= flagCollapsed

		// Verify zero heap allocations for path depth <= 64.
		allocs := testing.AllocsPerRun(50, func() {
			_, _ = resolveCursorFromNode(tree, chainNode, true)
		})
		if allocs != 0 {
			t.Fatalf("resolveCursorFromNode allocs = %v, want 0", allocs)
		}
	})

	t.Run("stack_cap_boundaries_depth_64_and_65_and_windows_8_and_9", func(t *testing.T) {
		buildNested := func(depth int) (Element, *Ref) {
			var leafRef Ref
			el := Element(Div().Ref(&leafRef).Style(NewStyle().Width(20).Height(20).Cursor(CursorGrab).Build()))
			// depth includes root + chain; build depth-1 wrappers so path len == depth.
			for range depth - 1 {
				el = Div(el).Style(NewStyle().Width(20).Height(20).Build())
			}
			return el, &leafRef
		}

		for _, depth := range []int{cursorPathStackCap, cursorPathStackCap + 1} {
			el, leafRef := buildNested(depth)
			hc := newPointerTestHeadless(t, el, 40, 40)
			tree := hc.win.pipeline.tree
			leaf := tree.arena.resolve(leafRef.NodeID())
			if c, ok := resolveCursorFromNode(tree, leaf, true); !ok || c != CursorGrab {
				t.Fatalf("depth=%d cursor=(%v,%v), want (Grab,true)", depth, c, ok)
			}
			hc.Close()
		}

		// D3612 slow-path boundary: App with 8 windows (stack) and 9 windows (heap fallback).
		for _, winCount := range []int{cursorWinStackCap, cursorWinStackCap + 1} {
			app := NewApp()
			hcs := make([]*headlessCore, winCount)
			plats := make([]*fakeCursorPlat, winCount)
			for i := range winCount {
				hcs[i] = newHeadlessCore(corebridge.HeadlessConfig{
					App:    app,
					Width:  80,
					Height: 60,
					Root:   Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorPointer).Build()),
				})
				plats[i] = newFakeCursorPlat()
				hcs[i].win.plat = plats[i]
			}
			app.Batch(func() {
				for _, hc := range hcs {
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
				}
			})
			for i, hc := range hcs {
				hc.Settle()
				if hc.win.cursor.committed != CursorPointer {
					t.Fatalf("winCount=%d win[%d] cursor=%v, want CursorPointer", winCount, i, hc.win.cursor.committed)
				}
			}
			for _, hc := range hcs {
				hc.Close()
			}
			app.closeApp()
		}
	})
}

func TestCursorFSMReentryCrossWindowAndAllSafeExits(t *testing.T) {
	t.Run("double_8_pass_defer_convergence_and_epoch_close_guards", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Row(
			Div().Style(NewStyle().Width(60).Height(80).Cursor(CursorPointer).Build()),
			Div().Style(NewStyle().Width(60).Height(80).Cursor(CursorGrab).Build()),
		), 120, 100)
		defer hc.Close()
		w := hc.win
		fp := newFakeCursorPlat()
		w.plat = fp

		// 1. Two consecutive 8-pass exhaustions via cursorFlushDeferred + postExternalForWindow.
		reDirtyCount := 0
		fp.onSetCursor = func(platform.Cursor) {
			if reDirtyCount < 17 {
				reDirtyCount++
				// Alternate pointer position between left (Pointer) and right (Grab)
				// so every pass resolves a distinct cursor and triggers SetCursor.
				if reDirtyCount%2 == 1 {
					w.input.cursorVisual.pos = Point{X: 80, Y: 10}
				} else {
					w.input.cursorVisual.pos = Point{X: 10, Y: 10}
				}
				w.markCursorDirty()
			}
		}
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if w.cursor.phase != cursorFlushDeferred {
			t.Fatalf("after 1st 8-pass exhaustion phase=%v, want cursorFlushDeferred", w.cursor.phase)
		}
		if !w.hasPendingWindowSideEffects() {
			t.Fatal("expected hasPendingWindowSideEffects() == true during cursorFlushDeferred")
		}
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental during cursorFlushDeferred = %v, want pending work", err)
		}
		// Drain external post #1 -> runs 2nd 8-pass exhaustion -> re-defers!
		hc.app.drainExternalPosts()
		if w.cursor.phase != cursorFlushDeferred {
			t.Fatalf("after 2nd 8-pass exhaustion phase=%v, want cursorFlushDeferred", w.cursor.phase)
		}
		// Drain external post #2 -> converges cleanly to Idle (last pos is (80, 10) -> CursorGrab)!
		hc.app.drainExternalPosts()
		if w.cursor.phase != cursorFlushIdle || w.cursor.dirty || w.cursor.committed != CursorGrab {
			t.Fatalf("after convergence: phase=%v dirty=%v committed=%v", w.cursor.phase, w.cursor.dirty, w.cursor.committed)
		}
		// Return pointer to (10, 10) -> CursorPointer for subsequent checks.
		fp.onSetCursor = nil
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if w.cursor.committed != CursorPointer {
			t.Fatalf("reset to Pointer failed: %v", w.cursor.committed)
		}

		// 2. Same cursor produces 0 redundant platform calls.
		fp.onSetCursor = nil
		fp.cursors = nil
		w.markCursorDirty()
		hc.app.flushDirtyCursors()
		if len(fp.cursors) != 0 {
			t.Fatalf("same-value flush must emit 0 SetCursor calls, got %+v", fp.cursors)
		}

		// 3. SetCursor panic resets phase to Idle, restores dirty=true, wakes host safely
		//    (even when onNeedsFrame itself panics), and preserves the original panic.
		wakes := 0
		w.setOnNeedsFrame(func() {
			wakes++
			panic("wake-secondary-boom")
		})
		fp.onSetCursor = func(platform.Cursor) {
			panic("setcursor-primary-boom")
		}
		w.cursor.committed = CursorDefault
		w.markCursorDirty()
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			hc.app.flushDirtyCursors()
		}()
		if gotPanic != "setcursor-primary-boom" {
			t.Fatalf("original SetCursor panic overwritten: got %v", gotPanic)
		}
		if w.cursor.phase != cursorFlushIdle || !w.cursor.dirty || wakes == 0 {
			t.Fatalf("after SetCursor panic: phase=%v dirty=%v wakes=%d", w.cursor.phase, w.cursor.dirty, wakes)
		}
		// Recover and flush cleanly next time.
		fp.onSetCursor = nil
		w.setOnNeedsFrame(func() { wakes++ })
		hc.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("recovery flush failed: dirty=%v committed=%v", w.cursor.dirty, w.cursor.committed)
		}

		// 4. deferCursorFlush when postExternalForWindow returns false reverts phase to Idle + wakes host.
		wakes = 0
		w.async.closedAtomic.Store(true)
		w.markCursorDirty()
		w.deferCursorFlush(w.cursor.epoch)
		w.async.closedAtomic.Store(false)
		if w.cursor.phase != cursorFlushIdle || wakes == 0 {
			t.Fatalf("deferCursorFlush !ok fallback: phase=%v wakes=%d", w.cursor.phase, wakes)
		}
		w.cursor.dirty = false

		// 5. Deferred callback executed after window close sees stale epoch and no-ops safely.
		hcClose := newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorPointer).Build()), 80, 60)
		wClose := hcClose.win
		wClose.markCursorDirty()
		wClose.deferCursorFlush(wClose.cursor.epoch)
		// Keep callback queued by manually grabbing before close or closing another window on shared app:
		hcClose.Close()

		// 6. SetCursor reentrantly closing window: epoch mismatch blocks committed overwrite & 2nd outbound call.
		hcReClose := newPointerTestHeadless(t, Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorPointer).Build()), 80, 60)
		fpRe := newFakeCursorPlat()
		hcReClose.win.plat = fpRe
		fpRe.onSetCursor = func(platform.Cursor) {
			hcReClose.Close()
		}
		hcReClose.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if !hcReClose.isClosed() || hcReClose.win.cursor.hasCommitted || hcReClose.win.cursor.committed != CursorDefault || len(fpRe.cursors) != 1 {
			t.Fatalf("reentrant Close in SetCursor: closed=%v hasCommitted=%v committed=%v calls=%d",
				hcReClose.isClosed(), hcReClose.win.cursor.hasCommitted, hcReClose.win.cursor.committed, len(fpRe.cursors))
		}
	})

	t.Run("multi_window_back_dirty_pingpong_and_panic_wake", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Cursor(CursorPointer).Build()),
		})
		defer hc1.Close()
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Div().Style(NewStyle().Width(100).Height(80).Cursor(CursorGrab).Build()),
		})
		defer hc2.Close()

		fp1, fp2 := newFakeCursorPlat(), newFakeCursorPlat()
		hc1.win.plat, hc2.win.plat = fp1, fp2
		hc1.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		hc2.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})

		// 1. W2 SetCursor reentrantly dirties earlier W1 -> outer multi-pass loop converges immediately!
		hc1.win.cursor.committed = CursorDefault
		hc2.win.cursor.committed = CursorDefault
		fp2.onSetCursor = func(platform.Cursor) {
			fp2.onSetCursor = nil
			hc1.win.markCursorDirty()
		}
		hc2.win.markCursorDirty()
		app.flushDirtyCursors()
		if hc1.win.cursor.committed != CursorPointer || hc2.win.cursor.committed != CursorGrab {
			t.Fatalf("back-dirty convergence: w1=%v w2=%v", hc1.win.cursor.committed, hc2.win.cursor.committed)
		}

		// 2. Two-window ping-pong exhausting all 8 outer passes triggers outer exhausted -> deferCursorFlush.
		pingPongs := 0
		fp1.onSetCursor = func(platform.Cursor) {
			if pingPongs < 20 {
				pingPongs++
				hc2.win.cursor.committed = CursorDefault
				hc2.win.markCursorDirty()
			}
		}
		fp2.onSetCursor = func(platform.Cursor) {
			if pingPongs < 20 {
				pingPongs++
				hc1.win.cursor.committed = CursorDefault
				hc1.win.markCursorDirty()
			}
		}
		hc1.win.cursor.committed = CursorDefault
		hc1.win.markCursorDirty()
		app.flushDirtyCursors()
		// After outer 8-pass exhaustion, at least one window is deferred; draining external posts converges both.
		app.drainExternalPosts()
		app.drainExternalPosts()
		if hc1.win.cursor.dirty || hc2.win.cursor.dirty || hc1.win.cursor.committed != CursorPointer || hc2.win.cursor.committed != CursorGrab {
			t.Fatalf("ping-pong convergence failed: w1=(%v,%v) w2=(%v,%v)",
				hc1.win.cursor.dirty, hc1.win.cursor.committed, hc2.win.cursor.dirty, hc2.win.cursor.committed)
		}

		// 3. W1 SetCursor dirties W2 then panics -> W2 wakes safely and original panic preserved.
		fp1.onSetCursor = nil
		fp2.onSetCursor = nil
		w2Wakes := 0
		hc2.win.setOnNeedsFrame(func() { w2Wakes++ })
		fp1.onSetCursor = func(platform.Cursor) {
			hc2.win.cursor.committed = CursorDefault
			hc2.win.markCursorDirty()
			panic("w1-cursor-boom")
		}
		hc1.win.cursor.committed = CursorDefault
		hc1.win.markCursorDirty()
		var pv any
		func() {
			defer func() { pv = recover() }()
			app.flushDirtyCursors()
		}()
		fp1.onSetCursor = nil
		if pv != "w1-cursor-boom" || w2Wakes == 0 {
			t.Fatalf("W1 panic wake W2: pv=%v w2Wakes=%d", pv, w2Wakes)
		}
		app.flushDirtyCursors()

		// 4. Stale deferred callback on shared App when window closes before drainExternalPosts.
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorText).Build()),
		})
		hc3.win.markCursorDirty()
		hc3.win.deferCursorFlush(hc3.win.cursor.epoch)
		// Bump epoch directly so callback executes on live window with stale epoch.
		hc3.win.cursor.epoch++
		app.drainExternalPosts()
		hc3.Close()
	})

	t.Run("cross_window_reentry_resize_zero_outbound_during_dispatch", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var hcA, hcB *headlessCore
		fpB := newFakeCursorPlat()
		bSetCursorDuringA := 0
		closeAFirst := false
		bUseGrab := NewState(false)

		hcB = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Func(func(cx *Cx) Element {
				c := CursorDefault
				if bUseGrab.Get(cx) {
					c = CursorGrab
				}
				return Div().Style(NewStyle().Width(200).Height(80).Cursor(c).Build())
			}),
		})
		defer hcB.Close()
		hcB.win.plat = fpB
		hcB.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		if hcB.win.cursor.committed != CursorDefault {
			t.Fatalf("B initial cursor=%v, want Default", hcB.win.cursor.committed)
		}

		makeA := func() *headlessCore {
			return newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Width: 100, Height: 80,
				Root: Div().Style(NewStyle().Width(100).Height(80).Cursor(CursorPointer).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerDown {
							before := len(fpB.cursors)
							if closeAFirst {
								hcA.Close()
							}
							bUseGrab.Set(true)
							hcB.Resize(200, 80, 1)
							bSetCursorDuringA = len(fpB.cursors) - before
							return true
						}
						return false
					}),
			})
		}

		// Variant 1: A stays open while calling B.Resize inside dispatchPointerSync.
		hcA = makeA()
		hcA.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if bSetCursorDuringA != 0 {
			t.Fatalf("B emitted %d SetCursor calls while A was in dispatchPointerSync, want 0", bSetCursorDuringA)
		}
		if hcB.win.cursor.committed != CursorGrab {
			t.Fatalf("B cursor after A finishInputDispatch = %v, want CursorGrab", hcB.win.cursor.committed)
		}
		hcA.Close()

		// Variant 2: A closes ITSELF inside dispatchPointerSync then calls B.Resize!
		// App.inputDispatchDepth keeps B from flushing until A's finishInputDispatch returns.
		bUseGrab.Set(false)
		hcB.Resize(100, 80, 1)
		if hcB.win.cursor.committed != CursorDefault {
			t.Fatalf("B reset cursor=%v, want Default", hcB.win.cursor.committed)
		}
		closeAFirst = true
		bSetCursorDuringA = -1
		hcA = makeA()
		hcA.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if bSetCursorDuringA != 0 {
			t.Fatalf("B emitted %d SetCursor calls while closed A was still unwinding dispatchPointerSync, want 0", bSetCursorDuringA)
		}
		if hcB.win.cursor.committed != CursorGrab {
			t.Fatalf("B cursor after closed A finishInputDispatch = %v, want CursorGrab", hcB.win.cursor.committed)
		}
	})

	t.Run("all_five_input_dispatches_and_safe_exits", func(t *testing.T) {
		// 1. All 5 dispatch*Sync paths (Pointer, Key, Text, Wheel, Semantic) normal & panic.
		var editState TextFieldState
		panicInKey, panicInText, panicInWheel, panicInSem := false, false, false, false
		var hc *headlessCore
		hc = newPointerTestHeadless(t, Column(
			EditableText(EditableTextSpec{
				State: &editState,
				OnChange: func(_ *Cx, _ string) {
					if panicInText {
						hc.win.hide()
						panic("text-boom")
					}
					hc.win.hide()
				},
			}).Style(NewStyle().Width(100).Height(30).Build()).ID("ed").
				OnKeyDown(func(_ *Cx, _ KeyEvent) bool {
					if panicInKey {
						hc.win.hide()
						panic("key-boom")
					}
					hc.win.hide()
					return true
				}),
			Div().ID("wheelBox").Style(NewStyle().Width(100).Height(30).Cursor(CursorPointer).Build()).
				OnWheel(func(_ *Cx, _ WheelEvent) bool {
					if panicInWheel {
						hc.win.hide()
						panic("wheel-boom")
					}
					hc.win.hide()
					return true
				}),
			Div().ID("semBox").Style(NewStyle().Width(100).Height(30).Cursor(CursorGrab).Build()).
				OnClick(func(*Cx) {
					if panicInSem {
						hc.win.hide()
						panic("sem-boom")
					}
					hc.win.hide()
				}),
		), 120, 120)
		defer hc.Close()
		w := hc.win
		fp := newFakeCursorPlat()
		w.plat = fp

		// Helper to park mouse on wheelBox using its real inspected center so cursor is CursorPointer.
		wheelInfo, err := hc.Inspect("wheelBox")
		if err != nil {
			t.Fatalf("inspect wheelBox: %v", err)
		}
		wheelPt := Point{
			X: wheelInfo.Bounds.X + wheelInfo.Bounds.Width/2,
			Y: wheelInfo.Bounds.Y + wheelInfo.Bounds.Height/2,
		}
		parkOnWheel := func() {
			w.show()
			hc.Settle()
			w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: wheelPt})
			if w.cursor.committed != CursorPointer {
				t.Fatalf("parkOnWheel cursor=%v, want Pointer (pt=%+v bounds=%+v dirty=%v uncomm=%v)",
					w.cursor.committed, wheelPt, wheelInfo.Bounds, w.cursor.dirty, w.pipeline.hasUncommittedStructureOrThemeForCursor())
			}
		}

		// Focus editable field and settle focus-ring summary/style dirty frame.
		edID, _ := w.pipeline.tree.lookupByID("ed")
		hc.Focus(uint64(edID))
		hc.Settle()

		// Key normal + panic.
		parkOnWheel()
		w.sendKey(KeyEvent{Key: "a"})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("Key normal hide cursor=%v, want Default", w.cursor.committed)
		}
		parkOnWheel()
		fp.cursors = nil
		panicInKey = true
		func() { defer func() { _ = recover() }(); w.sendKey(KeyEvent{Key: "a"}) }()
		panicInKey = false
		if len(fp.cursors) != 0 {
			t.Fatalf("Key panic must emit 0 SetCursor during unwind, got %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()
		if w.cursor.committed != CursorDefault {
			t.Fatalf("after Key panic settle cursor=%v, want Default", w.cursor.committed)
		}

		// Text normal + panic.
		parkOnWheel()
		w.sendText("x")
		if w.cursor.committed != CursorDefault {
			t.Fatalf("Text normal hide cursor=%v, want Default", w.cursor.committed)
		}
		parkOnWheel()
		fp.cursors = nil
		panicInText = true
		func() { defer func() { _ = recover() }(); w.sendText("y") }()
		panicInText = false
		if len(fp.cursors) != 0 {
			t.Fatalf("Text panic must emit 0 SetCursor during unwind, got %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// Wheel normal + panic.
		parkOnWheel()
		w.sendWheel(WheelEvent{Position: wheelPt, Delta: Point{Y: 10}})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("Wheel normal hide cursor=%v, want Default", w.cursor.committed)
		}
		parkOnWheel()
		fp.cursors = nil
		panicInWheel = true
		func() {
			defer func() { _ = recover() }()
			w.sendWheel(WheelEvent{Position: wheelPt, Delta: Point{Y: 10}})
		}()
		panicInWheel = false
		if len(fp.cursors) != 0 {
			t.Fatalf("Wheel panic must emit 0 SetCursor during unwind, got %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// Semantic normal + panic.
		parkOnWheel()
		_, _ = w.dispatchSemanticSync(semanticInput{id: "semBox", op: semActActivate})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("Semantic normal hide cursor=%v, want Default", w.cursor.committed)
		}
		parkOnWheel()
		fp.cursors = nil
		panicInSem = true
		func() {
			defer func() { _ = recover() }()
			_, _ = w.dispatchSemanticSync(semanticInput{id: "semBox", op: semActActivate})
		}()
		panicInSem = false
		if len(fp.cursors) != 0 {
			t.Fatalf("Semantic panic must emit 0 SetCursor during unwind, got %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// 2. withPhase / Batch (no post work + post work + panic unwind).
		parkOnWheel()
		hc.app.withPhase(phaseDraining, func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
		})
		if w.cursor.committed != CursorPointer {
			t.Fatalf("withPhase normal exit did not flush cursor: %v", w.cursor.committed)
		}
		fp.cursors = nil
		func() {
			defer func() { _ = recover() }()
			hc.app.withPhase(phaseDraining, func() {
				w.cursor.committed = CursorDefault
				w.markCursorDirty()
				panic("withphase-boom")
			})
		}()
		if len(fp.cursors) != 0 {
			t.Fatalf("withPhase panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// Batch -> hide -> panic (with post work in Batch).
		sig := NewState(0)
		effRan := 0
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			App: hc.app, Width: 80, Height: 60,
			Root: Mount(func(ic *InitContext) *mountHookComp {
				Effect(ic, func(cx *Cx) func() {
					_ = sig.Get(cx)
					effRan++
					return nil
				})
				return &mountHookComp{}
			}),
		})
		defer hcB.Close()
		parkOnWheel()
		fp.cursors = nil
		func() {
			defer func() { _ = recover() }()
			hc.app.Batch(func() {
				sig.Set(1)
				w.hide()
				panic("batch-hide-boom")
			})
		}()
		if len(fp.cursors) != 0 {
			t.Fatalf("Batch->hide->panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.drainPost()
		if w.cursor.committed != CursorDefault || effRan == 0 {
			t.Fatalf("after Batch panic drainPost: cursor=%v effRan=%d", w.cursor.committed, effRan)
		}

		// 3. Window.Run normal & panic unwind.
		parkOnWheel()
		w.Run(func(*Cx) {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
		})
		if w.cursor.committed != CursorPointer {
			t.Fatalf("Window.Run normal exit cursor=%v, want Pointer", w.cursor.committed)
		}
		fp.cursors = nil
		func() {
			defer func() { _ = recover() }()
			w.Run(func(*Cx) {
				w.cursor.committed = CursorDefault
				w.markCursorDirty()
				panic("run-boom")
			})
		}()
		if len(fp.cursors) != 0 {
			t.Fatalf("Window.Run panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// 4. OnError normal & panic unwind.
		parkOnWheel()
		panicInOnErr := false
		hc.app.OnError(func(error) {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
			if panicInOnErr {
				panic("onerror-boom")
			}
		})
		w.reportWindowError(errors.New("diag-1"))
		if w.cursor.committed != CursorPointer {
			t.Fatalf("OnError normal exit cursor=%v, want Pointer", w.cursor.committed)
		}
		fp.cursors = nil
		panicInOnErr = true
		func() {
			defer func() { _ = recover() }()
			w.reportWindowError(errors.New("diag-2"))
		}()
		panicInOnErr = false
		hc.app.OnError(func(error) {})
		if len(fp.cursors) != 0 {
			t.Fatalf("OnError panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// 5. postHook (schedulePost normal, nil postHook, runaway cleanup, invokePostHook panic, drainPost panic).
		parkOnWheel()
		hc.app.postHook = func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
			hc.app.drainPost()
		}
		hc.app.post(func() {})
		if w.cursor.committed != CursorPointer {
			t.Fatalf("schedulePost normal exit cursor=%v, want Pointer", w.cursor.committed)
		}
		// Runaway schedulePost trampoline cleanup + flushDirtyCursors.
		w.cursor.committed = CursorDefault
		hc.app.postHook = func() {
			w.markCursorDirty()
			hc.app.drainPost()
			hc.app.postQueue = append(hc.app.postQueue, func() {})
		}
		hc.app.post(func() {})
		hc.app.postHook = nil
		if w.cursor.committed != CursorPointer {
			t.Fatalf("schedulePost runaway exit cursor=%v, want Pointer", w.cursor.committed)
		}
		// invokePostHook panic unwind.
		fp.cursors = nil
		hc.app.postHook = func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
			panic("posthook-boom")
		}
		func() { defer func() { _ = recover() }(); hc.app.post(func() {}) }()
		hc.app.postHook = nil
		if len(fp.cursors) != 0 {
			t.Fatalf("invokePostHook panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.drainPost()
		// drainPost panic unwind.
		fp.cursors = nil
		hc.app.post(func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
			panic("drainpost-boom")
		})
		func() { defer func() { _ = recover() }(); hc.app.drainPost() }()
		if len(fp.cursors) != 0 {
			t.Fatalf("drainPost panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()

		// 6. drainExternalPosts normal & panic.
		parkOnWheel()
		hc.app.postExternal(func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
		})
		hc.app.drainExternalPosts()
		if w.cursor.committed != CursorPointer {
			t.Fatalf("drainExternalPosts normal cursor=%v, want Pointer", w.cursor.committed)
		}
		fp.cursors = nil
		hc.app.postExternal(func() {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
			panic("extpost-boom")
		})
		func() { defer func() { _ = recover() }(); hc.app.drainExternalPosts() }()
		if len(fp.cursors) != 0 {
			t.Fatalf("drainExternalPosts panic emitted SetCursor: %+v", fp.cursors)
		}
		hc.app.flushDirtyCursors()
	})

	t.Run("timers_advance_input_queue_prepare_syncframe_and_finalizeClose_exits", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		// 1. drainDueTimers normal & panic + Advance normal & panic + checkFrameStartAllowed frameTurnDepth guard.
		hcT := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80, ManualClock: true,
			Root: Div().Style(NewStyle().Width(100).Height(80).Cursor(CursorPointer).Build()),
		})
		defer hcT.Close()
		fpT := newFakeCursorPlat()
		hcT.win.plat = fpT
		hcT.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})

		// Direct drainDueTimers normal exit.
		hcT.win.cursor.committed = CursorDefault
		hcT.win.pipeline.tree.baseCx().After(time.Millisecond, func(*Cx) {
			hcT.win.markCursorDirty()
		})
		budgets := defaultTurnTimerBudgets()
		hcT.win.drainDueTimers(hcT.win.pipeline.now.Add(2*time.Millisecond), &budgets)
		if hcT.win.cursor.committed != CursorPointer {
			t.Fatalf("drainDueTimers normal exit cursor=%v, want Pointer", hcT.win.cursor.committed)
		}

		// Direct drainDueTimers panic unwind.
		fpT.cursors = nil
		hcT.win.pipeline.tree.baseCx().After(time.Millisecond, func(*Cx) {
			hcT.win.cursor.committed = CursorDefault
			hcT.win.markCursorDirty()
			panic("timer-boom")
		})
		func() {
			defer func() { _ = recover() }()
			hcT.win.drainDueTimers(hcT.win.pipeline.now.Add(2*time.Millisecond), &budgets)
		}()
		if len(fpT.cursors) != 0 {
			t.Fatalf("drainDueTimers panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// Advance normal (verifying frameTurnDepth blocks SetCursor during timer exit and blocks reentrant Frame).
		fpT.cursors = nil
		reentrantBlocked := false
		hcT.win.pipeline.tree.baseCx().After(5*time.Millisecond, func(*Cx) {
			hcT.win.cursor.committed = CursorDefault
			hcT.win.markCursorDirty()
		})
		hcT.win.pipeline.tree.baseCx().After(10*time.Millisecond, func(*Cx) {
			if len(fpT.cursors) != 0 {
				t.Errorf("SetCursor flushed mid-Advance between timers: %+v", fpT.cursors)
			}
			// Verify checkFrameStartAllowed catches frameTurnDepth when timers.draining is not active.
			func() {
				defer func() {
					if r := recover(); r != nil {
						reentrantBlocked = true
					}
				}()
				hcT.Frame()
			}()
		})
		hcT.Advance(15 * time.Millisecond)
		if !reentrantBlocked || hcT.win.cursor.committed != CursorPointer || len(fpT.cursors) != 1 {
			t.Fatalf("Advance normal: blocked=%v cursor=%v calls=%d", reentrantBlocked, hcT.win.cursor.committed, len(fpT.cursors))
		}
		// Explicitly test checkFrameStartAllowed with frameTurnDepth > 0 while phaseIdle & !timers.draining.
		app.frameTurnDepth++
		var frameTurnPanic any
		func() {
			defer func() { frameTurnPanic = recover() }()
			checkFrameStartAllowed(app, hcT.win.pipeline, "runFrame")
		}()
		app.frameTurnDepth--
		if lpe, ok := frameTurnPanic.(lifecyclePhaseError); !ok || lpe.phase != "frameTurn" {
			t.Fatalf("checkFrameStartAllowed under frameTurnDepth = %#v, want frameTurn error", frameTurnPanic)
		}

		// Advance panic unwind.
		fpT.cursors = nil
		hcT.win.pipeline.tree.baseCx().After(5*time.Millisecond, func(*Cx) {
			hcT.win.cursor.committed = CursorDefault
			hcT.win.markCursorDirty()
			panic("advance-boom")
		})
		func() { defer func() { _ = recover() }(); hcT.Advance(10 * time.Millisecond) }()
		if len(fpT.cursors) != 0 {
			t.Fatalf("Advance panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// 2. drainPendingInputsAtSafeExit: overflow, closed normal, closed panic, live panic.
		// 2a. Overflow retireAll.
		hcT.win.input.queue.overflow = true
		hcT.win.drainPendingInputsAtSafeExit()
		if hcT.win.cursor.committed != CursorDefault {
			t.Fatalf("drainPendingInputs overflow cursor=%v, want Default", hcT.win.cursor.committed)
		}
		hcT.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})

		// 2b. Live panic inside drainPendingInputsAtSafeExit.
		var hcQ *headlessCore
		qPanic := false
		qClose := false
		hcQ = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorGrab).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerMove {
						if qClose {
							hcT.win.cursor.committed = CursorDefault
							hcT.win.markCursorDirty()
							hcQ.Close()
						}
						if qPanic {
							hcT.win.cursor.committed = CursorDefault
							hcT.win.markCursorDirty()
							panic("queue-boom")
						}
					}
					return true
				}),
		})
		// Live panic.
		qPanic = true
		fpT.cursors = nil
		hcQ.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}}})
		func() { defer func() { _ = recover() }(); hcQ.win.drainPendingInputsAtSafeExit() }()
		qPanic = false
		if len(fpT.cursors) != 0 {
			t.Fatalf("drainPendingInputs live panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// Closed + panic inside drainPendingInputsAtSafeExit.
		qClose, qPanic = true, true
		fpT.cursors = nil
		hcQ.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}}})
		func() { defer func() { _ = recover() }(); hcQ.win.drainPendingInputsAtSafeExit() }()
		qClose, qPanic = false, false
		if len(fpT.cursors) != 0 {
			t.Fatalf("drainPendingInputs closed panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// Closed + normal inside drainPendingInputsAtSafeExit -> flushes sibling hcT cursor!
		var hcQ2 *headlessCore
		hcQ2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()).
				OnPointer(func(_ *Cx, _ PointerEvent) bool {
					hcT.win.cursor.committed = CursorDefault
					hcT.win.markCursorDirty()
					hcQ2.Close()
					return true
				}),
		})
		hcQ2.win.input.enqueuePendingInput(pendingInput{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}}})
		hcQ2.win.drainPendingInputsAtSafeExit()
		if hcT.win.cursor.committed != CursorPointer {
			t.Fatalf("drainPendingInputs closed normal must flush sibling cursor, got %v", hcT.win.cursor.committed)
		}

		// 3. prepareDiscreteInput abort (retireForFlushAbort) & panic.
		sigPrep := NewState(0)
		panicInPrep := false
		var hcP *headlessCore
		hcP = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				v := sigPrep.Get(cx)
				if v == 1 {
					return Mount(func(*InitContext) *mountHookComp {
						return &mountHookComp{onMount: func(*Cx) {
							hcP.win.hide()
						}}
					})
				}
				if v == 2 && panicInPrep {
					hcT.win.cursor.committed = CursorDefault
					hcT.win.markCursorDirty()
					panic("prep-boom")
				}
				return Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorGrab).Build())
			}),
		})
		defer hcP.Close()
		hcP.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		sigPrep.Set(1)
		hcP.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		if hcP.win.cursor.committed != CursorDefault {
			t.Fatalf("prepareDiscreteInput retireForFlushAbort cursor=%v, want Default", hcP.win.cursor.committed)
		}
		// prepareDiscreteInput panic unwind (via postExternal inside drainAppWork).
		hcP.win.show()
		sigPrep.Set(0)
		hcP.Frame()
		fpT.cursors = nil
		app.postExternal(func() {
			hcT.win.cursor.committed = CursorDefault
			hcT.win.markCursorDirty()
			panic("prep-drain-boom")
		})
		func() {
			defer func() { _ = recover() }()
			hcP.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		}()
		if len(fpT.cursors) != 0 {
			t.Fatalf("prepareDiscreteInput panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// 4. runSyncFrame normal & panic unwind.
		hcS := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorText).Build()),
		})
		defer hcS.Close()
		hcS.win.plat = newFakeCursorPlat()
		hcS.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		hcS.win.pipeline.tree.rootSub.state = computedDirty
		hcS.win.pipeline.runSyncFrame(Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorGrab).Build()), 80, 60, 1)
		if hcS.win.cursor.committed != CursorGrab {
			t.Fatalf("runSyncFrame normal cursor=%v, want Grab", hcS.win.cursor.committed)
		}
		fpT.cursors = nil
		hcS.win.pipeline.tree.rootSub.state = computedDirty
		func() {
			defer func() { _ = recover() }()
			hcS.win.pipeline.runSyncFrame(Func(func(*Cx) Element {
				hcT.win.cursor.committed = CursorDefault
				hcT.win.markCursorDirty()
				panic("syncframe-boom")
			}), 80, 60, 1)
		}()
		if len(fpT.cursors) != 0 {
			t.Fatalf("runSyncFrame panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// 5. finalizeClose normal & panic unwind (W1 OnUnmount dirties W2 cursor).
		hcF1 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					hcT.win.cursor.committed = CursorDefault
					hcT.win.markCursorDirty()
				}}
			}),
		})
		hcF1.Close()
		if hcT.win.cursor.committed != CursorPointer {
			t.Fatalf("finalizeClose normal must flush sibling W2 cursor, got %v", hcT.win.cursor.committed)
		}
		hcF2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					hcT.win.cursor.committed = CursorDefault
					hcT.win.markCursorDirty()
					panic("unmount-boom")
				}}
			}),
		})
		fpT.cursors = nil
		func() { defer func() { _ = recover() }(); hcF2.Close() }()
		if len(fpT.cursors) != 0 {
			t.Fatalf("finalizeClose panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// 6. Bare window closeApp() / finishCloseApp() silently resets cursor.
		bareApp := NewApp()
		bareWin := &Window{app: bareApp, active: true}
		bareWin.cursor.committed = CursorPointer
		bareWin.cursor.hasCommitted = true
		bareWin.cursor.dirty = true
		bareApp.windows = append(bareApp.windows, bareWin)
		bareApp.closeApp()
		if bareWin.cursor.dirty || bareWin.cursor.hasCommitted || bareWin.cursor.committed != CursorDefault {
			t.Fatalf("bare window closeApp did not reset cursor: %+v", bareWin.cursor)
		}

		// Verify runFrameWithTimerBudget panic unwind wakes siblings safely.
		panicInFrame := false
		hcFP := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(*Cx) Element {
				if panicInFrame {
					hcT.win.cursor.committed = CursorDefault
					hcT.win.markCursorDirty()
					panic("runframe-boom")
				}
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcFP.Close()
		fpT.cursors = nil
		panicInFrame = true
		hcFP.win.pipeline.tree.rootSub.state = computedDirty
		func() { defer func() { _ = recover() }(); hcFP.Frame() }()
		panicInFrame = false
		if len(fpT.cursors) != 0 {
			t.Fatalf("runFrame panic emitted SetCursor: %+v", fpT.cursors)
		}
		app.flushDirtyCursors()

		// Verify nil-receiver / NaN helper safety and remaining edge branches.
		var nilWin *Window
		nilWin.markCursorDirty()
		nilWin.markCursorDirtyAfterFrameCommit()
		nilWin.finishInputDispatch(true)
		nilWin.deferCursorFlush(0)
		if nilWin.hasPendingWindowSideEffects() || nilWin.isEngineBusyForSideEffects() || nilWin.canFlushCursorNow() || nilWin.isWindowOwnBusyForSideEffects() {
			t.Fatal("nil Window side-effect helpers must return false")
		}
		if (&Window{}).isWindowOwnBusyForSideEffects() {
			t.Fatal("window with nil pipeline must not report busy")
		}
		if (*App)(nil).isEngineBusyForSideEffects() {
			t.Fatal("nil App must not report busy")
		}
		(*App)(nil).wakeWindowsWithPendingSideEffectsSafe()
		if (*framePipeline)(nil).liveApp() != nil {
			t.Fatal("nil framePipeline.liveApp must return nil")
		}
		if (*framePipeline)(nil).hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("nil framePipeline must return false")
		}
		hcT.win.timers.draining = true
		if !hcT.win.isEngineBusyForSideEffects() {
			t.Fatal("window with timers.draining must report busy")
		}
		hcT.win.timers.draining = false
		if c, ok := resolveWindowCursor(nil); !ok || c != CursorDefault {
			t.Fatalf("resolveWindowCursor(nil) = (%v, %v), want (Default, true)", c, ok)
		}
		if pointInViewport(hcT.win, Point{X: float32(math.NaN()), Y: 0}) {
			t.Fatal("NaN pointInViewport must be false")
		}

		// Direct canFlushCursorNow guards: busy engine, non-idle phase, deferred phase.
		hcT.win.cursor.phase = cursorFlushDeferred
		if hcT.win.canFlushCursorNow() {
			t.Fatal("canFlushCursorNow must be false during cursorFlushDeferred")
		}
		hcT.win.cursor.phase = cursorFlushIdle
		app.batchDepth++
		if hcT.win.canFlushCursorNow() {
			t.Fatal("canFlushCursorNow must be false during batch")
		}
		app.batchDepth--
		app.phase = phaseBuild
		if hcT.win.canFlushCursorNow() {
			t.Fatal("canFlushCursorNow must be false during phaseBuild")
		}
		app.phase = phaseIdle

		// Nested inputDispatchDepth early return in finishInputDispatch.
		hcT.win.input.enterInputDispatch(MousePointerID, PointerMouse, PointerMove, PointerButtonNone)
		hcT.win.input.enterInputDispatch(MousePointerID, PointerMouse, PointerMove, PointerButtonNone)
		hcT.win.finishInputDispatch(true)
		if hcT.win.input.dispatchDepth != 1 {
			t.Fatalf("nested dispatchDepth = %d, want 1", hcT.win.input.dispatchDepth)
		}
		hcT.win.finishInputDispatch(true)

		// Empty-root window + miss hitTest + root dirtyLayout + inactive/dead overlay in hasActiveOverlayCursorDirty.
		hcEmpty := newHeadlessCore(corebridge.HeadlessConfig{App: app, Width: 80, Height: 60, Root: nil})
		if hcEmpty.win.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("nil-root pipeline should not report uncommitted structure")
		}
		hcEmpty.Close()

		// Hit miss inside viewport (box is 40x40 inside 120x80 viewport) + root dirtyLayout + overlay host break + inactive/dead overlay.
		ovPos := Point{X: 0, Y: 0}
		var plainOvChildRef Ref
		hcEdge := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 120, Height: 80,
			Root: Div(
				Div().Style(NewStyle().Width(40).Height(40).Cursor(CursorPointer).Build()),
				Overlay(OverlaySpec{
					Modal:    false,
					Position: &ovPos,
					Content: func(*Cx) Element {
						return Div().Ref(&plainOvChildRef).Style(NewStyle().Width(30).Height(30).Build())
					},
				}),
			).Style(NewStyle().Width(40).Height(40).Cursor(CursorGrab).Build()),
		})
		defer hcEdge.Close()
		hcEdge.win.plat = newFakeCursorPlat()
		// Move into empty viewport margin (100, 60): hitTestTree returns nil -> CursorDefault.
		hcEdge.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 100, Y: 60}})
		if hcEdge.win.cursor.committed != CursorDefault {
			t.Fatalf("empty viewport miss cursor=%v, want Default", hcEdge.win.cursor.committed)
		}
		// Hover plain overlay child (no cursor) must stop at overlay host and NOT inherit parent CursorGrab!
		plainNode := hcEdge.win.pipeline.tree.arena.resolve(plainOvChildRef.NodeID())
		if c, ok := resolveCursorFromNode(hcEdge.win.pipeline.tree, plainNode, true); !ok || c != CursorDefault {
			t.Fatalf("overlay host must stop cursor inheritance, got (%v, %v)", c, ok)
		}
		// Inactive & dead overlay entries skipped by hasActiveOverlayCursorDirty; root dirtyLayout defers.
		ovNode := hcEdge.win.pipeline.tree.arena.resolve(hcEdge.win.pipeline.tree.overlays[0])
		edgeRoot := hcEdge.win.pipeline.tree.rootNode()
		hadEdgeSubDirtyOverlay := edgeRoot.dirty&subDirtyOverlay != 0
		ovNode.overlayCold().state = overlayInactive
		edgeRoot.dirty |= subDirtyOverlay
		if hcEdge.win.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("inactive overlay must not report cursor dirty")
		}
		ovNode.flags |= flagDead
		if hcEdge.win.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("dead overlay must not report cursor dirty")
		}
		ovNode.flags &^= flagDead
		ovNode.overlayCold().state = overlayActive
		if !hadEdgeSubDirtyOverlay {
			edgeRoot.dirty &^= subDirtyOverlay
		}
		hcEdge.win.pipeline.tree.rootNode().dirty |= dirtyLayout
		if !hcEdge.win.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("root dirtyLayout must defer cursor resolution")
		}
		hcEdge.win.pipeline.tree.rootNode().dirty &^= dirtyLayout

		// StyleChain length 0 (cold != nil, s0 == nil), 1 (s1 == nil), 2 (more == nil) and cold == nil.
		nNoCold := &RenderNode{}
		_, _, _ = foldNodeCursorOnly(nNoCold, false, false, 0, true)
		nEmptyChain := &RenderNode{cold: &nodeCold{}}
		_, _, _ = foldNodeCursorOnly(nEmptyChain, false, false, 0, true)
		sOne := NewStyle().Hover(NewStyle().Cursor(CursorPointer).Build()).Build()
		sTwo := NewStyle().Active(NewStyle().Cursor(CursorGrab).Build()).Build()
		nChain1 := &RenderNode{cold: &nodeCold{}}
		nChain1.cold.styleChain.appendStyle(sOne)
		_, _, _ = foldNodeCursorOnly(nChain1, false, false, 0, true)
		nChain2 := &RenderNode{cold: &nodeCold{}}
		nChain2.cold.styleChain.appendStyle(sOne)
		nChain2.cold.styleChain.appendStyle(sTwo)
		_, _, _ = foldNodeCursorOnly(nChain2, false, false, 0, true)

		// Exact 8-pass flush finishing clean on pass 8 (loop ends with !w.cursor.dirty).
		hc8 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 120, Height: 60,
			Root: Row(
				Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorPointer).Build()),
				Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorGrab).Build()),
			),
		})
		defer hc8.Close()
		fp8 := newFakeCursorPlat()
		hc8.win.plat = fp8
		pass8Count := 0
		fp8.onSetCursor = func(platform.Cursor) {
			pass8Count++
			if pass8Count < maxCursorFlushPasses {
				if pass8Count%2 == 1 {
					hc8.win.input.cursorVisual.pos = Point{X: 80, Y: 10}
				} else {
					hc8.win.input.cursorVisual.pos = Point{X: 10, Y: 10}
				}
				hc8.win.markCursorDirty()
			}
		}
		hc8.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if pass8Count != maxCursorFlushPasses || hc8.win.cursor.phase != cursorFlushIdle || hc8.win.cursor.dirty {
			t.Fatalf("exact 8-pass exit: count=%d phase=%v dirty=%v", pass8Count, hc8.win.cursor.phase, hc8.win.cursor.dirty)
		}

		// Batch -> Selector panic unwind triggers finishPostWork(false).
		boomSel := NewState(false)
		pSel := NewSelector(func(rc ReadContext) int {
			if boomSel.Get(rc) {
				panic("selector-flush-boom")
			}
			return 0
		})
		hcSel2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Func(func(cx *Cx) Element {
				_ = pSel.Is(cx, 1)
				return Div().Style(NewStyle().Width(80).Height(60).Build())
			}),
		})
		defer hcSel2.Close()
		func() {
			defer func() { _ = recover() }()
			app.Batch(func() {
				boomSel.Set(true)
			})
		}()

		// schedulePost mid-loop postHook drains postQueue, clears postHook to nil, and enqueues another microtask.
		app.postHook = func() {
			app.drainPost()
			app.postHook = nil
			app.postQueue = append(app.postQueue, func() {})
		}
		app.post(func() {})
		app.drainPost()

		// Input router syncInteractionFlags remaining call sites:
		// 1) uncaptured button press Down -> Up (handleUp press.active),
		// 2) duplicate Down on active press (clearPressSlot),
		// 3) capturePointer on Move overriding existing press (oldTarget.Valid()),
		// 4) prepareDiscreteInput retireForFlushAbort with active press (flags loop).
		capOnMove := false
		sigAbort := NewState(0)
		var hcAct *headlessCore
		hcAct = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 60,
			Root: Func(func(cx *Cx) Element {
				var extra Element
				if sigAbort.Get(cx) == 1 {
					extra = Mount(func(*InitContext) *mountHookComp {
						return &mountHookComp{onMount: func(*Cx) { hcAct.win.hide() }}
					})
				}
				return Column(
					Div().Style(NewStyle().Width(100).Height(60).
						Active(NewStyle().Cursor(CursorGrab).Build()).Build()).
						OnClick(func(*Cx) {}).
						OnPointer(func(cx *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerMove && capOnMove {
								_ = cx.CapturePointer(ev.Target, ev.PointerID, nil)
								return true
							}
							return false
						}),
					extra,
				)
			}),
		})
		defer hcAct.Close()
		wAct := hcAct.win
		// Uncaptured Down -> Up (hits handleUp press.active syncInteractionFlags).
		wAct.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		wAct.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		// Down -> duplicate Down (hits clearPressSlot) -> Move capture (hits capturePointer oldTarget.Valid()) -> Up.
		wAct.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		wAct.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		capOnMove = true
		wAct.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 12, Y: 10}})
		capOnMove = false
		wAct.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 12, Y: 10}})
		// Active press + retireForFlushAbort (hits input_queue.go flags loop syncInteractionFlags).
		wAct.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcAct.Frame()
		sigAbort.Set(1)
		wAct.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	})
}

func TestCursorUnwindSafeDedupeSideEffectsMatrixAndAdvanceSingleWake(t *testing.T) {
	t.Run("panic_onNeedsFrame_preserves_orig_panic_dedupes_self_and_wakes_siblings", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var hcSelf, hcSib1, hcSib2 *headlessCore
		selfWakes, sib1Wakes, sib2Wakes := 0, 0, 0

		hcSib1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorPointer).Build()),
		})
		defer hcSib1.Close()
		hcSib1.win.setOnNeedsFrame(func() {
			sib1Wakes++
			panic("sib1-wake-boom")
		})

		hcSib2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorGrab).Build()),
		})
		defer hcSib2.Close()
		hcSib2.win.setOnNeedsFrame(func() {
			sib2Wakes++
		})

		panicOnPtr := false
		hcSelf = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Cursor(CursorText).Build()).
				OnPointer(func(*Cx, PointerEvent) bool {
					if panicOnPtr {
						hcSelf.win.markCursorDirty()
						p1 := WindowInsets{SafeArea: EdgeInsets{Top: 1}}
						p2 := WindowInsets{SafeArea: EdgeInsets{Top: 2}}
						hcSib1.win.pendingInsets = &p1
						hcSib2.win.pendingInsets = &p2
						panic("orig-input-boom")
					}
					return true
				}),
		})
		defer hcSelf.Close()
		panicSelfWake := false
		hcSelf.win.setOnNeedsFrame(func() {
			if panicSelfWake {
				selfWakes++
				panic("self-wake-boom")
			}
		})

		// 1. includeFrameWork == false via finishInputDispatch panic unwind.
		selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
		panicSelfWake = true
		panicOnPtr = true
		var pvInput any
		func() {
			defer func() { pvInput = recover() }()
			hcSelf.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		}()
		panicOnPtr = false
		panicSelfWake = false
		if pvInput != "orig-input-boom" {
			t.Fatalf("finishInputDispatch panic overwritten: got %#v, want orig-input-boom", pvInput)
		}
		if selfWakes != 1 || sib1Wakes != 1 || sib2Wakes != 1 {
			t.Fatalf("finishInputDispatch unwind wakes: self=%d sib1=%d sib2=%d, want 1/1/1", selfWakes, sib1Wakes, sib2Wakes)
		}

		// 2. includeFrameWork == true via drainPendingInputsAtSafeExit panic unwind.
		hcSib1.win.pendingInsets = nil
		hcSib2.win.pendingInsets = nil
		hcSelf.win.input.enqueuePendingInput(pendingInput{
			kind:    inputKindPointer,
			pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}},
		})
		selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
		panicSelfWake = true
		panicOnPtr = true
		var pvQueue any
		func() {
			defer func() { pvQueue = recover() }()
			hcSelf.win.drainPendingInputsAtSafeExit()
		}()
		panicOnPtr = false
		panicSelfWake = false
		if pvQueue != "orig-input-boom" {
			t.Fatalf("drainPendingInputsAtSafeExit panic overwritten: got %#v, want orig-input-boom", pvQueue)
		}
		// Inner finishInputDispatch + outer drainPendingInputsAtSafeExit each run wakeOnUnwindSafe
		// once with self-deduplication (1 wake per layer, equal for self and each sibling).
		if selfWakes != 2 || sib1Wakes != 2 || sib2Wakes != 2 {
			t.Fatalf("drainPendingInputsAtSafeExit unwind wakes: self=%d sib1=%d sib2=%d, want 2/2/2", selfWakes, sib1Wakes, sib2Wakes)
		}

		// Direct single-layer wakeOnUnwindSafe dedupe check for both includeFrameWork modes.
		for _, includeFrameWork := range []bool{false, true} {
			selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
			hcSelf.win.cursor.dirty = true
			pA := WindowInsets{SafeArea: EdgeInsets{Top: 1}}
			pB := WindowInsets{SafeArea: EdgeInsets{Top: 2}}
			hcSib1.win.pendingInsets = &pA
			hcSib2.win.pendingInsets = &pB
			panicSelfWake = true
			wakeOnUnwindSafe(hcSelf.win, app, includeFrameWork)
			panicSelfWake = false
			if selfWakes != 1 || sib1Wakes != 1 || sib2Wakes != 1 {
				t.Fatalf("wakeOnUnwindSafe(includeFrameWork=%v): self=%d sib1=%d sib2=%d, want 1/1/1",
					includeFrameWork, selfWakes, sib1Wakes, sib2Wakes)
			}
		}

		// 3. includeFrameWork == false via Window.Run panic unwind.
		selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
		hcSelf.win.cursor.dirty = true
		p1 := WindowInsets{SafeArea: EdgeInsets{Top: 3}}
		p2 := WindowInsets{SafeArea: EdgeInsets{Top: 4}}
		hcSib1.win.pendingInsets = &p1
		hcSib2.win.pendingInsets = &p2
		panicSelfWake = true
		var pvRun any
		func() {
			defer func() { pvRun = recover() }()
			hcSelf.win.Run(func(*Cx) { panic("orig-run-boom") })
		}()
		panicSelfWake = false
		if pvRun != "orig-run-boom" {
			t.Fatalf("Window.Run panic overwritten: got %#v, want orig-run-boom", pvRun)
		}
		if selfWakes != 1 || sib1Wakes != 1 || sib2Wakes != 1 {
			t.Fatalf("Window.Run unwind wakes: self=%d sib1=%d sib2=%d, want 1/1/1", selfWakes, sib1Wakes, sib2Wakes)
		}

		// 4. includeFrameWork == true via prepareDiscreteInput panic unwind.
		selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
		hcSelf.win.cursor.dirty = false
		hcSib1.win.pendingInsets = nil
		hcSib2.win.pendingInsets = nil
		app.postExternal(func() {
			hcSelf.win.markCursorDirty()
			p3 := WindowInsets{SafeArea: EdgeInsets{Top: 5}}
			p4 := WindowInsets{SafeArea: EdgeInsets{Top: 6}}
			hcSib1.win.pendingInsets = &p3
			hcSib2.win.pendingInsets = &p4
			panic("orig-prep-boom")
		})
		panicSelfWake = true
		var pvPrep any
		func() {
			defer func() { pvPrep = recover() }()
			hcSelf.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		}()
		panicSelfWake = false
		if pvPrep != "orig-prep-boom" {
			t.Fatalf("prepareDiscreteInput panic overwritten: got %#v, want orig-prep-boom", pvPrep)
		}
		// Inner drainExternalPosts + outer prepareDiscreteInput each wake once with self-dedup.
		if selfWakes != 2 || sib1Wakes != 2 || sib2Wakes != 2 {
			t.Fatalf("prepareDiscreteInput unwind wakes: self=%d sib1=%d sib2=%d, want 2/2/2", selfWakes, sib1Wakes, sib2Wakes)
		}

		// 5. includeFrameWork == false via runFrameWithTimerBudget panic unwind.
		selfWakes, sib1Wakes, sib2Wakes = 0, 0, 0
		hcSib1.win.pendingInsets = nil
		hcSib2.win.pendingInsets = nil
		hcSelf.win.pipeline.rootEl = Func(func(*Cx) Element {
			hcSelf.win.markCursorDirty()
			p5 := WindowInsets{SafeArea: EdgeInsets{Top: 7}}
			p6 := WindowInsets{SafeArea: EdgeInsets{Top: 8}}
			hcSib1.win.pendingInsets = &p5
			hcSib2.win.pendingInsets = &p6
			panic("orig-frame-boom")
		})
		hcSelf.win.pipeline.tree.rootSub.state = computedDirty
		panicSelfWake = true
		var pvFrame any
		func() {
			defer func() { pvFrame = recover() }()
			hcSelf.Frame()
		}()
		panicSelfWake = false
		if pvFrame != "orig-frame-boom" {
			t.Fatalf("runFrameWithTimerBudget panic overwritten: got %#v, want orig-frame-boom", pvFrame)
		}
		// Inner endBatch(false) wakes siblings (pendingInsets) while frameTurnDepth==1 withholds self cursor.dirty;
		// outer runFrameWithTimerBudget decrements frameTurnDepth to 0 and wakes self (once) + siblings (second).
		if selfWakes != 1 || sib1Wakes != 2 || sib2Wakes != 2 {
			t.Fatalf("runFrameWithTimerBudget unwind wakes: self=%d sib1=%d sib2=%d, want 1/2/2", selfWakes, sib1Wakes, sib2Wakes)
		}
	})

	t.Run("hasPendingWindowSideEffects_and_checkFrameStartAllowedCore_matrix", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 80, Height: 60,
			Root: Div().Style(NewStyle().Width(80).Height(60).Build()),
		})
		defer hc.Close()
		w := hc.win
		p := w.pipeline

		// Clean state.
		w.cursor.dirty = false
		w.cursor.phase = cursorFlushIdle
		w.pendingInsets = nil
		app.frameTurnDepth = 0
		if w.hasPendingWindowSideEffects() {
			t.Fatal("clean window must report hasPendingWindowSideEffects == false")
		}

		// frameTurnDepth == 0 vs > 0 matrix across dirty / cursorFlushDeferred / pendingInsets.
		in := WindowInsets{SafeArea: EdgeInsets{Top: 8}}
		matrix := []struct {
			name    string
			depth   int
			dirty   bool
			phase   cursorFlushPhase
			pending *WindowInsets
			want    bool
		}{
			{"depth0_dirty", 0, true, cursorFlushIdle, nil, true},
			{"depth0_deferred", 0, false, cursorFlushDeferred, nil, true},
			{"depth0_pendingInsets", 0, false, cursorFlushIdle, &in, true},
			{"depth1_dirty_only", 1, true, cursorFlushIdle, nil, false},
			{"depth1_deferred", 1, false, cursorFlushDeferred, nil, true},
			{"depth1_pendingInsets", 1, false, cursorFlushIdle, &in, true},
		}
		for _, tc := range matrix {
			app.frameTurnDepth = tc.depth
			w.cursor.dirty = tc.dirty
			w.cursor.phase = tc.phase
			w.pendingInsets = tc.pending
			if got := w.hasPendingWindowSideEffects(); got != tc.want {
				t.Fatalf("%s: hasPendingWindowSideEffects() = %v, want %v", tc.name, got, tc.want)
			}
		}
		app.frameTurnDepth = 0
		w.cursor.dirty = false
		w.cursor.phase = cursorFlushIdle
		w.pendingInsets = nil

		// checkFrameStartAllowedCore vs checkFrameStartAllowed positive matrix.
		app.frameTurnDepth = 1
		checkFrameStartAllowedCore(app, p, "runFrame") // MUST succeed during internal Advance turn!
		var pvOuter any
		func() {
			defer func() { pvOuter = recover() }()
			checkFrameStartAllowed(app, p, "runFrame")
		}()
		app.frameTurnDepth = 0
		if lpe, ok := pvOuter.(lifecyclePhaseError); !ok || lpe.phase != "frameTurn" {
			t.Fatalf("checkFrameStartAllowed(frameTurnDepth=1) = %#v, want frameTurn", pvOuter)
		}

		// Core guards still reject producingFrame, non-idle phase, timers.draining, and Window.Run.
		coreGuards := []struct {
			name  string
			setup func()
			clear func()
			phase string
		}{
			{"producingFrame", func() { p.producingFrame = true }, func() { p.producingFrame = false }, "producingFrame"},
			{"phaseDraining", func() { app.phase = phaseDraining }, func() { app.phase = phaseIdle }, phaseDraining.String()},
			{"timersDraining", func() { w.timers.draining = true }, func() { w.timers.draining = false }, phaseDraining.String()},
			{"windowRun", func() { w.async.runDepth = 1 }, func() { w.async.runDepth = 0 }, "Window.Run"},
		}
		for _, g := range coreGuards {
			g.setup()
			var pv any
			func() {
				defer func() { pv = recover() }()
				checkFrameStartAllowedCore(app, p, "runFrame")
			}()
			g.clear()
			if lpe, ok := pv.(lifecyclePhaseError); !ok || lpe.phase != g.phase {
				t.Fatalf("checkFrameStartAllowedCore(%s) = %#v, want phase %q", g.name, pv, g.phase)
			}
		}
	})

	t.Run("advance_eight_pass_exhaustion_single_wake_and_no_swallow_on_normal_exit", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 120, Height: 60, ManualClock: true,
			Root: Row(
				Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorPointer).Build()),
				Div().Style(NewStyle().Width(60).Height(60).Cursor(CursorGrab).Build()),
			),
		})
		defer hc.Close()
		w := hc.win
		fp := newFakeCursorPlat()
		w.plat = fp
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})

		wakes := 0
		w.setOnNeedsFrame(func() { wakes++ })

		reDirty := 0
		fp.onSetCursor = func(platform.Cursor) {
			if reDirty < maxCursorFlushPasses {
				reDirty++
				if reDirty%2 == 1 {
					w.input.cursorVisual.pos = Point{X: 80, Y: 10}
				} else {
					w.input.cursorVisual.pos = Point{X: 10, Y: 10}
				}
				w.markCursorDirty()
			}
		}

		w.pipeline.tree.baseCx().After(5*time.Millisecond, func(*Cx) {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
		})
		wakes = 0
		hc.Advance(10 * time.Millisecond)
		if w.cursor.phase != cursorFlushDeferred {
			t.Fatalf("Advance 8-pass exhaustion phase = %v, want cursorFlushDeferred", w.cursor.phase)
		}
		if wakes != 1 {
			t.Fatalf("Advance 8-pass exhaustion wakes = %d, want exactly 1 (no redundant wake)", wakes)
		}
		hc.Settle()
		if w.cursor.phase != cursorFlushIdle || w.cursor.dirty {
			t.Fatalf("after Settle post-Advance: phase=%v dirty=%v, want idle/false", w.cursor.phase, w.cursor.dirty)
		}

		// Normal Advance exit does NOT swallow panic thrown by onNeedsFrame inside flushDirtyCursors -> deferCursorFlush.
		reDirty = 0
		w.setOnNeedsFrame(func() { panic("advance-normal-wake-boom") })
		w.pipeline.tree.baseCx().After(5*time.Millisecond, func(*Cx) {
			w.cursor.committed = CursorDefault
			w.markCursorDirty()
		})
		var normalWakePV any
		func() {
			defer func() { normalWakePV = recover() }()
			hc.Advance(10 * time.Millisecond)
		}()
		if normalWakePV != "advance-normal-wake-boom" {
			t.Fatalf("Advance normal exit swallowed onNeedsFrame panic: got %#v, want advance-normal-wake-boom", normalWakePV)
		}
		w.setOnNeedsFrame(nil)
		hc.Settle()
	})
}

func TestCursorTextLinkHoverActiveDirtyAndCursorSync(t *testing.T) {
	t.Run("end_to_end_hover_press_release_leave", func(t *testing.T) {
		clicked := 0
		var textRef Ref
		hc := newPointerTestHeadless(t, Rich(
			Span("open link").Link(func(*Cx) { clicked++ }),
		).Ref(&textRef), 200, 80)
		defer hc.Close()

		w := hc.win
		w.plat = newFakeCursorPlat()
		parentText := w.pipeline.tree.arena.resolve(textRef.NodeID())
		if parentText == nil || len(parentText.children) != 1 || parentText.children[0].kind != kindTextLink {
			t.Fatalf("expected single kindTextLink child under Rich text, got %+v", parentText)
		}
		linkNode := parentText.children[0]
		if linkNode.cold == nil || linkNode.cold.textLink == nil || len(linkNode.cold.textLink.hits) == 0 {
			t.Fatal("expected hit rect on kindTextLink")
		}
		hit := linkNode.cold.textLink.hits[0]
		center := Point{X: hit.X + hit.Width/2, Y: hit.Y + hit.Height/2}

		// 1. Hover into kindTextLink: setHoverFlag marks parent kindText dirtyPaint AND resolves implicit CursorPointer.
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: center})
		if linkNode.flags&flagHasHover == 0 || parentText.dirty&dirtyPaint == 0 || w.cursor.committed != CursorPointer {
			t.Fatalf("link hover: hover=%v dirtyPaint=%v cursor=%v",
				linkNode.flags&flagHasHover != 0, parentText.dirty&dirtyPaint != 0, w.cursor.committed)
		}
		hc.Frame()

		// 2. Press on kindTextLink: syncInteractionFlags marks dirtyPaint AND keeps CursorPointer synced.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: center})
		if linkNode.flags&flagHasActive == 0 || parentText.dirty&dirtyPaint == 0 || w.cursor.committed != CursorPointer {
			t.Fatalf("link active: active=%v dirtyPaint=%v cursor=%v",
				linkNode.flags&flagHasActive != 0, parentText.dirty&dirtyPaint != 0, w.cursor.committed)
		}
		hc.Frame()

		// 3. Release on kindTextLink: syncInteractionFlags clears active, marks dirtyPaint, fires click, keeps CursorPointer.
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: center})
		if linkNode.flags&flagHasActive != 0 || parentText.dirty&dirtyPaint == 0 || clicked != 1 || w.cursor.committed != CursorPointer {
			t.Fatalf("link release: active=%v dirtyPaint=%v clicked=%d cursor=%v",
				linkNode.flags&flagHasActive != 0, parentText.dirty&dirtyPaint != 0, clicked, w.cursor.committed)
		}
		hc.Frame()

		// 4. Move outside link: clearHoverFlag clears hover, marks dirtyPaint, and restores Default cursor.
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 190, Y: 70}})
		if linkNode.flags&flagHasHover != 0 || parentText.dirty&dirtyPaint == 0 || w.cursor.committed != CursorDefault {
			t.Fatalf("link leave: hover=%v dirtyPaint=%v cursor=%v",
				linkNode.flags&flagHasHover != 0, parentText.dirty&dirtyPaint != 0, w.cursor.committed)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after link cursor cycle: %v", err)
		}
	})

	t.Run("disabled_self_and_ancestor_fallback_and_explicit_override", func(t *testing.T) {
		ancestorDisabled := NewState(true)
		var textRef Ref
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Rich(Span("open link").Link(func(*Cx) {})).Ref(&textRef),
			).Disabled(ancestorDisabled.Get(cx)).
				Style(NewStyle().Width(200).Height(80).Build())
		}), 200, 80)
		defer hc.Close()

		w := hc.win
		w.plat = newFakeCursorPlat()
		parentText := w.pipeline.tree.arena.resolve(textRef.NodeID())
		if parentText == nil || len(parentText.children) != 1 || parentText.children[0].kind != kindTextLink {
			t.Fatalf("expected single kindTextLink child, got %+v", parentText)
		}
		linkNode := parentText.children[0]
		if linkNode.declaredStyle != (Style{}) {
			t.Fatalf("kindTextLink must rely on implicitCursorForNode rather than static declaredStyle: got %+v", linkNode.declaredStyle)
		}
		hit := linkNode.cold.textLink.hits[0]
		center := Point{X: hit.X + hit.Width/2, Y: hit.Y + hit.Height/2}

		// 1. Ancestor Disabled(true): hovering kindTextLink falls back to CursorDefault (never CursorPointer).
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: center})
		if w.cursor.committed != CursorDefault {
			t.Fatalf("ancestor-disabled link hover cursor = %v, want CursorDefault", w.cursor.committed)
		}

		// 2. Toggle ancestor enabled while pointer stays stationary over link: cursor updates to CursorPointer.
		ancestorDisabled.Set(false)
		hc.Frame()
		if w.cursor.committed != CursorPointer {
			t.Fatalf("re-enabled link stationary cursor = %v, want CursorPointer", w.cursor.committed)
		}

		// 3. Self Disabled(true) on kindTextLink: falls back to CursorDefault, then restores CursorPointer when cleared.
		linkNode.flags |= flagOwnDisabled
		w.markCursorDirty()
		w.app.flushDirtyCursors()
		if w.cursor.committed != CursorDefault {
			t.Fatalf("self-disabled link cursor = %v, want CursorDefault", w.cursor.committed)
		}
		linkNode.flags &^= flagOwnDisabled
		w.markCursorDirty()
		w.app.flushDirtyCursors()
		if w.cursor.committed != CursorPointer {
			t.Fatalf("self-enabled link cursor = %v, want CursorPointer", w.cursor.committed)
		}

		// 4. Explicit style override on kindTextLink takes precedence over implicit CursorPointer (enabled & disabled).
		linkNode.declaredStyle = NewStyle().Cursor(CursorGrab).Build()
		w.markCursorDirty()
		w.app.flushDirtyCursors()
		if w.cursor.committed != CursorGrab {
			t.Fatalf("explicit cursor override on enabled link = %v, want CursorGrab", w.cursor.committed)
		}
		linkNode.declaredStyle = NewStyle().Disabled(NewStyle().Cursor(CursorResizeNS).Build()).Build()
		linkNode.flags |= flagOwnDisabled
		w.markCursorDirty()
		w.app.flushDirtyCursors()
		if w.cursor.committed != CursorResizeNS {
			t.Fatalf("explicit disabled cursor override on link = %v, want CursorResizeNS", w.cursor.committed)
		}

		// Restore clean state and verify incremental oracle.
		linkNode.flags &^= flagOwnDisabled
		linkNode.declaredStyle = Style{}
		w.markCursorDirty()
		w.app.flushDirtyCursors()
		if w.cursor.committed != CursorPointer {
			t.Fatalf("restored link cursor = %v, want CursorPointer", w.cursor.committed)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after disabled/override checks: %v", err)
		}
	})

	t.Run("isolated_router_conflict_sites_mark_cursor_dirty", func(t *testing.T) {
		var textRef Ref
		hc := newPointerTestHeadless(t, Rich(
			Span("open link").Link(func(*Cx) {}),
		).Ref(&textRef), 200, 80)
		defer hc.Close()

		w := hc.win
		w.plat = newFakeCursorPlat()
		parentText := w.pipeline.tree.arena.resolve(textRef.NodeID())
		linkNode := parentText.children[0]
		hit := linkNode.cold.textLink.hits[0]
		center := Point{X: hit.X + hit.Width/2, Y: hit.Y + hit.Height/2}

		// 1. Isolated setHoverFlag(linkID): directly sets w.cursor.dirty and parent dirtyPaint, then flushes cleanly.
		parentText.dirty = 0
		w.cursor.dirty = false
		w.cursor.committed = CursorDefault
		w.input.cursorVisual = cursorVisualState{state: cursorPosInside, pos: center}
		w.input.setHoverFlag(linkNode.id)
		if !w.cursor.dirty || parentText.dirty&dirtyPaint == 0 || linkNode.flags&flagHasHover == 0 {
			t.Fatalf("isolated setHoverFlag(link): dirty=%v dirtyPaint=%v hover=%v",
				w.cursor.dirty, parentText.dirty&dirtyPaint != 0, linkNode.flags&flagHasHover != 0)
		}
		w.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("post setHoverFlag flush: dirty=%v committed=%v, want false/CursorPointer", w.cursor.dirty, w.cursor.committed)
		}

		// 2. Isolated clearHoverFlag(linkID): directly sets w.cursor.dirty and parent dirtyPaint, then flushes cleanly.
		parentText.dirty = 0
		w.cursor.dirty = false
		w.input.cursorVisual = cursorVisualState{state: cursorPosOutside}
		if !w.input.clearHoverFlag(linkNode.id) {
			t.Fatal("isolated clearHoverFlag(link) must return true")
		}
		if !w.cursor.dirty || parentText.dirty&dirtyPaint == 0 || linkNode.flags&flagHasHover != 0 {
			t.Fatalf("isolated clearHoverFlag(link): dirty=%v dirtyPaint=%v hover=%v",
				w.cursor.dirty, parentText.dirty&dirtyPaint != 0, linkNode.flags&flagHasHover != 0)
		}
		w.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorDefault {
			t.Fatalf("post clearHoverFlag flush: dirty=%v committed=%v, want false/CursorDefault", w.cursor.dirty, w.cursor.committed)
		}

		// 3. Isolated syncInteractionFlags(linkID) — activate then deactivate:
		//    both transitions independently mark w.cursor.dirty and parent dirtyPaint with zero cursor lag.
		w.input.pointers = append(w.input.pointers, pointerSession{
			id:  MousePointerID,
			typ: PointerMouse,
			presses: [5]buttonPress{
				0: {active: true, targetID: linkNode.id},
			},
		})
		s := &w.input.pointers[len(w.input.pointers)-1]
		parentText.dirty = 0
		w.cursor.dirty = false
		w.cursor.committed = CursorDefault
		w.input.cursorVisual = cursorVisualState{state: cursorPosInside, pos: center}
		if !w.input.syncInteractionFlags(linkNode.id) {
			t.Fatal("isolated syncInteractionFlags(link activate) must return true")
		}
		if !w.cursor.dirty || parentText.dirty&dirtyPaint == 0 || linkNode.flags&flagHasActive == 0 {
			t.Fatalf("isolated syncInteractionFlags(link activate): dirty=%v dirtyPaint=%v active=%v",
				w.cursor.dirty, parentText.dirty&dirtyPaint != 0, linkNode.flags&flagHasActive != 0)
		}
		w.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("post syncInteractionFlags(activate) flush: dirty=%v committed=%v", w.cursor.dirty, w.cursor.committed)
		}

		// Deactivate transition.
		s.presses[0] = buttonPress{}
		parentText.dirty = 0
		w.cursor.dirty = false
		w.cursor.committed = CursorDefault
		if !w.input.syncInteractionFlags(linkNode.id) {
			t.Fatal("isolated syncInteractionFlags(link deactivate) must return true")
		}
		if !w.cursor.dirty || parentText.dirty&dirtyPaint == 0 || linkNode.flags&flagHasActive != 0 {
			t.Fatalf("isolated syncInteractionFlags(link deactivate): dirty=%v dirtyPaint=%v active=%v",
				w.cursor.dirty, parentText.dirty&dirtyPaint != 0, linkNode.flags&flagHasActive != 0)
		}
		w.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("post syncInteractionFlags(deactivate) flush: dirty=%v committed=%v", w.cursor.dirty, w.cursor.committed)
		}

		// Disabled link activate via syncInteractionFlags: still marks cursor dirty, skips dirtyPaint, returns false.
		linkNode.flags |= flagOwnDisabled | flagDisabled
		s.presses[0] = buttonPress{active: true, targetID: linkNode.id}
		parentText.dirty = 0
		w.cursor.dirty = false
		if w.input.syncInteractionFlags(linkNode.id) {
			t.Fatal("isolated syncInteractionFlags(disabled link activate) must return false")
		}
		if !w.cursor.dirty || parentText.dirty&dirtyPaint != 0 {
			t.Fatalf("isolated syncInteractionFlags(disabled link activate): dirty=%v dirtyPaint=%v",
				w.cursor.dirty, parentText.dirty&dirtyPaint != 0)
		}
		w.app.flushDirtyCursors()
		if w.cursor.dirty || w.cursor.committed != CursorDefault {
			t.Fatalf("post disabled syncInteractionFlags flush: dirty=%v committed=%v, want false/CursorDefault",
				w.cursor.dirty, w.cursor.committed)
		}
		s.presses[0] = buttonPress{}
		linkNode.flags &^= flagOwnDisabled | flagDisabled
		w.input.syncInteractionFlags(linkNode.id)
		w.app.flushDirtyCursors()
	})
}

func TestCursorInteractionScopeInheritanceAndOverlayBoundary(t *testing.T) {
	scopeRef := NewRef()
	childRef := NewRef()
	hideOnFocusRef := NewRef()
	ovChildRef := NewRef()
	hoverScopeRef := NewRef()
	hoverChildRef := NewRef()

	childStyle := NewStyle().Width(60).Height(20).
		Focus(NewStyle().Cursor(CursorPointer).Build()).
		Active(NewStyle().Cursor(CursorGrabbing).Build()).
		Dragging(NewStyle().Cursor(CursorGrab).Build()).
		Build()
	hideOnFocusStyle := NewStyle().Width(60).Height(20).Cursor(CursorText).
		Focus(NewStyle().Hidden(true).Build()).
		Build()
	hoverChildStyle := NewStyle().Width(60).Height(20).
		Hover(NewStyle().Cursor(CursorResizeNS).Build()).
		Build()

	hc := newPointerTestHeadless(t, Column(
		Div().Ref(scopeRef).Focusable(true).InteractionScope(true).Style(NewStyle().Width(100).Height(60).Build()).Children(
			Div().Ref(childRef).InheritInteractionState(true).Style(childStyle),
			Func(func(*Cx) Element {
				return Div().Ref(hideOnFocusRef).InheritInteractionState(true).Style(hideOnFocusStyle)
			}),
			Overlay(OverlaySpec{
				Position: &Point{X: 110, Y: 0},
				Content: func(*Cx) Element {
					return Div().Ref(ovChildRef).InheritInteractionState(true).Style(childStyle)
				},
			}),
		),
		Div().Ref(hoverScopeRef).InteractionScope(true).Style(NewStyle().Width(100).Height(30).Build()).Child(
			Div().Ref(hoverChildRef).InheritInteractionState(true).Style(hoverChildStyle),
		),
	), 200, 120)
	defer hc.Close()

	tree := hc.win.pipeline.tree
	scopeNode := tree.arena.resolve(scopeRef.NodeID())
	childNode := tree.arena.resolve(childRef.NodeID())
	hideNode := tree.arena.resolve(hideOnFocusRef.NodeID())
	ovChildNode := tree.arena.resolve(ovChildRef.NodeID())
	hoverChildNode := tree.arena.resolve(hoverChildRef.NodeID())

	// Baseline unfocused state.
	if c, ok := resolveCursorFromNode(tree, childNode, false); !ok || c != CursorDefault {
		t.Fatalf("unfocused child cursor=(%v,%v), want (Default,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, hideNode, false); !ok || c != CursorText {
		t.Fatalf("unfocused hideOnFocus cursor=(%v,%v), want (Text,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, ovChildNode, false); !ok || c != CursorDefault {
		t.Fatalf("unfocused overlay child cursor=(%v,%v), want (Default,true)", c, ok)
	}

	// Focus InteractionScope host synchronously (via pointer press before Frame) so scopeNode has flagHasFocus
	// while descendants have not yet re-resolved dynStyle: exercises uncached foldNodeCursorOnly path.
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 80, Y: 5}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 80, Y: 5}})
	if scopeNode.flags&flagHasFocus == 0 {
		t.Fatal("expected pointer click to focus InteractionScope host synchronously")
	}
	if c, ok := resolveCursorFromNode(tree, childNode, false); !ok || c != CursorPointer {
		t.Fatalf("pre-Frame focused InteractionScope child cursor=(%v,%v), want (Pointer,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, hideNode, false); !ok || c != CursorDefault {
		t.Fatalf("pre-Frame focused InteractionScope Focus(Hidden(true)) child cursor=(%v,%v), want (Default,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, ovChildNode, false); !ok || c != CursorDefault {
		t.Fatalf("overlay boundary leaked InteractionScope focus cursor: got (%v,%v), want (Default,true)", c, ok)
	}

	hc.Frame()
	if c, ok := resolveCursorFromNode(tree, childNode, false); !ok || c != CursorPointer {
		t.Fatalf("post-Frame focused InteractionScope child cursor=(%v,%v), want (Pointer,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, hideNode, false); !ok || c != CursorDefault {
		t.Fatalf("post-Frame focused InteractionScope Focus(Hidden(true)) child cursor=(%v,%v), want (Default,true)", c, ok)
	}
	if c, ok := resolveCursorFromNode(tree, ovChildNode, false); !ok || c != CursorDefault {
		t.Fatalf("post-Frame overlay boundary leaked InteractionScope focus cursor: got (%v,%v), want (Default,true)", c, ok)
	}

	// Active & Dragging states on InteractionScope host propagate into InheritInteractionState child.
	scopeNode.flags |= flagHasActive
	if c, ok := resolveCursorFromNode(tree, childNode, false); !ok || c != CursorGrabbing {
		t.Fatalf("active InteractionScope child cursor=(%v,%v), want (Grabbing,true)", c, ok)
	}
	scopeNode.flags &^= flagHasActive
	scopeNode.flags |= flagHasDragging
	if c, ok := resolveCursorFromNode(tree, childNode, false); !ok || c != CursorGrab {
		t.Fatalf("dragging InteractionScope child cursor=(%v,%v), want (Grab,true)", c, ok)
	}
	scopeNode.flags &^= flagHasDragging

	// Live hover chain propagates assumeHover through InteractionScope even before flagHasHover commits.
	if c, ok := resolveCursorFromNode(tree, hoverChildNode, true); !ok || c != CursorResizeNS {
		t.Fatalf("liveHoverChain InteractionScope child cursor=(%v,%v), want (ResizeNS,true)", c, ok)
	}

	// Zero heap allocation guard for InteractionScope path.
	allocs := testing.AllocsPerRun(50, func() {
		_, _ = resolveCursorFromNode(tree, childNode, true)
	})
	if allocs != 0 {
		t.Fatalf("resolveCursorFromNode with InteractionScope allocs=%v, want 0", allocs)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}

	// D3612 slow-path boundary (depth = cursorPathStackCap + 1): heap fallback for inhInteract.
	deepScopeRef := NewRef()
	deepLeafRef := NewRef()
	var deepEl Element = Div().Ref(deepLeafRef).InheritInteractionState(true).Style(childStyle)
	for range cursorPathStackCap {
		deepEl = Div().Style(NewStyle().Width(40).Height(40).Build()).Child(deepEl)
	}
	deepRoot := Div().Ref(deepScopeRef).Focusable(true).InteractionScope(true).Style(NewStyle().Width(40).Height(40).Build()).Child(deepEl)
	hcDeep := newPointerTestHeadless(t, deepRoot, 60, 60)
	defer hcDeep.Close()
	hcDeep.win.requestFocusRef(deepScopeRef)
	hcDeep.Frame()
	deepLeaf := hcDeep.win.pipeline.tree.arena.resolve(deepLeafRef.NodeID())
	if c, ok := resolveCursorFromNode(hcDeep.win.pipeline.tree, deepLeaf, false); !ok || c != CursorPointer {
		t.Fatalf("deep (cap+1) InteractionScope cursor=(%v,%v), want (Pointer,true)", c, ok)
	}

	t.Run("root_interaction_scope_flushes_cursor_synchronously", func(t *testing.T) {
		hoverStyle := NewStyle().Width(60).Height(20).
			Hover(NewStyle().Cursor(CursorPointer).Build()).
			Build()
		hcRoot := newPointerTestHeadless(t,
			Div().InteractionScope(true).Style(NewStyle().Width(80).Height(40).Build()).Child(
				Div().InheritInteractionState(true).Style(hoverStyle),
			),
			120, 80,
		)
		defer hcRoot.Close()

		w := hcRoot.win
		root := w.pipeline.tree.rootNode()
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
		if root.inhDirtyMask()&inhInteraction == 0 {
			t.Fatalf("expected root inhInteraction dirty after hover, got %#x", root.inhDirtyMask())
		}
		if w.cursor.dirty || w.cursor.committed != CursorPointer {
			t.Fatalf("root InteractionScope PointerMove in: dirty=%v committed=%v, want false/CursorPointer", w.cursor.dirty, w.cursor.committed)
		}

		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 100, Y: 60}})
		if w.cursor.dirty || w.cursor.committed != CursorDefault {
			t.Fatalf("root InteractionScope PointerMove out: dirty=%v committed=%v, want false/CursorDefault", w.cursor.dirty, w.cursor.committed)
		}

		root.addInhDirtyMask(inhTheme)
		if !w.pipeline.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("expected non-inhInteraction dirty bit on root to defer cursor flush")
		}
		hcRoot.Frame()
		if err := hcRoot.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}
