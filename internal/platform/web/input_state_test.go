package web

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebPointerMouseChordedLeaveCancelAndClicks(t *testing.T) {
	var s webPointerState
	at := time.Unix(10, 0)
	dbl := 400 * time.Millisecond

	// Idle leave is ignored idempotently.
	if b := s.step(ControlMessage{PointerPhase: platform.PointerLeave, PointerType: platform.PointerMouse}, at, dbl); b.n != 0 {
		t.Fatalf("idle leave emitted %d events", b.n)
	}

	// Move entering with held button must NOT synthesize Down; Buttons cleared to 0.
	b := s.step(ControlMessage{
		PointerPhase: platform.PointerMove,
		PointerType:  platform.PointerMouse,
		Buttons:      platform.PointerButtonsPrimary,
		X:            10, Y: 20,
	}, at, dbl)
	if b.n != 1 || b.events[0].Phase != platform.PointerMove || b.events[0].Buttons != 0 || b.events[0].PointerID != 0 || !b.events[0].Primary {
		t.Fatalf("unexpected drag-in move: %+v", b.slice())
	}

	// Double-click guard: tsMs == 0 must NOT trigger click count 2.
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 10, Y: 20, TimestampMs: 0,
	}, at, dbl)
	if b.n != 1 || b.events[0].Clicks != 1 {
		t.Fatalf("ts=0 down = %+v, want clicks=1", b.slice())
	}
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerUp, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: 0,
		X: 10, Y: 20, TimestampMs: 10,
	}, at, dbl)
	// First valid timestamp click is 1, second within interval is 2.
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 10, Y: 20, TimestampMs: 1000,
	}, at, dbl)
	if b.events[0].Clicks != 1 {
		t.Fatalf("first valid ts click = %d, want 1", b.events[0].Clicks)
	}
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerUp, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: 0,
		X: 10, Y: 20, TimestampMs: 1050,
	}, at, dbl)
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 11, Y: 21, TimestampMs: 1200,
	}, at, dbl)
	if b.events[0].Clicks != 2 {
		t.Fatalf("double click = %d, want 2", b.events[0].Clicks)
	}

	// Chorded Move: Primary -> Secondary emits Down(Secondary) BEFORE Up(Primary).
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerMove, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonSecondary, Buttons: platform.PointerButtonsSecondary,
		X: 12, Y: 22, TimestampMs: 1250,
	}, at, dbl)
	if b.n != 2 ||
		b.events[0].Phase != platform.PointerDown || b.events[0].Button != platform.PointerButtonSecondary ||
		b.events[1].Phase != platform.PointerUp || b.events[1].Button != platform.PointerButtonPrimary ||
		b.events[1].Clicks != 2 || b.events[1].Buttons != platform.PointerButtonsSecondary {
		t.Fatalf("unexpected chorded transition: %+v", b.slice())
	}

	// Leave while button held cancels first, then leaves, and resets clicks.
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerLeave, PointerType: platform.PointerMouse,
		X: 12, Y: 22, TimestampMs: 1300,
	}, at, dbl)
	if b.n != 2 || b.events[0].Phase != platform.PointerCancel || b.events[1].Phase != platform.PointerLeave {
		t.Fatalf("leave while held = %+v, want [Cancel, Leave]", b.slice())
	}

	// Non-standard Up releasing multiple residual buttons.
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 12, Y: 22, TimestampMs: 1400,
	}, at, dbl)
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonMiddle, Buttons: platform.PointerButtonsPrimary | platform.PointerButtonsMiddle,
		X: 12, Y: 22, TimestampMs: 1410,
	}, at, dbl)
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerUp, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonMiddle, Buttons: 0,
		X: 12, Y: 22, TimestampMs: 1420,
	}, at, dbl)
	if b.n != 2 || b.events[0].Button != platform.PointerButtonMiddle || b.events[1].Button != platform.PointerButtonPrimary || b.events[1].Buttons != 0 {
		t.Fatalf("residual multi-release = %+v", b.slice())
	}
	if s.mouseButtons != 0 {
		t.Fatalf("mouseButtons = %d, want 0", s.mouseButtons)
	}

	// Steady held move and PointerCancel on mouse.
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 1, Y: 2, TimestampMs: 2000,
	}, at, dbl)
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerMove, PointerType: platform.PointerMouse,
		Buttons: platform.PointerButtonsPrimary, X: 5, Y: 6, TimestampMs: 2010,
	}, at, dbl)
	if b.n != 1 || b.events[0].Phase != platform.PointerMove || b.events[0].Buttons != platform.PointerButtonsPrimary {
		t.Fatalf("held mouse move = %+v", b.slice())
	}
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerCancel, PointerType: platform.PointerMouse,
		X: 5, Y: 6, TimestampMs: 2020,
	}, at, dbl)
	if b.n != 1 || b.events[0].Phase != platform.PointerCancel || s.mouseButtons != 0 {
		t.Fatalf("mouse cancel = %+v", b.slice())
	}
	// Click beyond a shorter double-click interval resets count to 1.
	b = s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary,
		X: 1, Y: 2, TimestampMs: 2500,
	}, at, 200*time.Millisecond)
	if b.n != 1 || b.events[0].Clicks != 1 {
		t.Fatalf("post-interval click = %+v, want clicks=1", b.slice())
	}
	_ = s.step(ControlMessage{
		PointerPhase: platform.PointerUp, PointerType: platform.PointerMouse,
		Button: platform.PointerButtonPrimary, Buttons: 0,
		X: 1, Y: 2, TimestampMs: 2510,
	}, at, 200*time.Millisecond)
	// Duplicate Up when idle ignored; Leave when inside with no buttons emits Leave.
	if b = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerMouse}, at, dbl); b.n != 0 {
		t.Fatalf("idle mouse up emitted %+v", b.slice())
	}
	if b = s.step(ControlMessage{PointerPhase: platform.PointerLeave, PointerType: platform.PointerMouse}, at, dbl); b.n != 1 || b.events[0].Phase != platform.PointerLeave {
		t.Fatalf("clean mouse leave = %+v", b.slice())
	}
}

func TestWebPointerTouchPenMaxCapAndCollision(t *testing.T) {
	var s webPointerState
	at := time.Unix(20, 0)
	dbl := 400 * time.Millisecond

	// Unknown touch move/leave ignored.
	if b := s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerTouch, PointerID: 99}, at, dbl); b.n != 0 {
		t.Fatalf("orphan touch move emitted %+v", b.slice())
	}
	if b := s.step(ControlMessage{PointerPhase: platform.PointerLeave, PointerType: platform.PointerTouch, PointerID: 99}, at, dbl); b.n != 0 {
		t.Fatalf("orphan touch leave emitted %+v", b.slice())
	}

	// Touch Down with buttons=0 treated as Primary; Move with buttons=0 preserves contact.
	b := s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 1, X: 5, Y: 6, TimestampMs: 100}, at, dbl)
	if b.n != 1 || !b.events[0].Primary || b.events[0].Buttons != platform.PointerButtonsPrimary {
		t.Fatalf("touch down = %+v", b.slice())
	}
	b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerTouch, PointerID: 1, X: 7, Y: 8, Buttons: 0}, at, dbl)
	if b.n != 1 || b.events[0].Buttons != platform.PointerButtonsPrimary {
		t.Fatalf("touch move buttons=0 dropped contact: %+v", b.slice())
	}
	// Second touch is non-primary and resets touch clicks.
	b = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 2, X: 20, Y: 20, TimestampMs: 150}, at, dbl)
	if b.n != 1 || b.events[0].Primary {
		t.Fatalf("second touch must not be primary: %+v", b.slice())
	}
	// Cross-type collision on osID=1: Pen Down retires Touch(1) first.
	retire := s.retireConflictingPointer(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 1, X: 1, Y: 2}, at)
	if retire.n != 2 || retire.events[0].Phase != platform.PointerCancel || retire.events[1].Phase != platform.PointerLeave || retire.events[0].Type != platform.PointerTouch {
		t.Fatalf("cross-type retire = %+v", retire.slice())
	}

	// Pen hover forces pressure=0 and establishes Primary; contact keeps Primary & pressure.
	b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 1, Pressure: 0.9, Eraser: true, X: 1, Y: 2}, at, dbl)
	if b.n != 1 || !b.events[0].Primary || b.events[0].Pressure != 0 || !b.events[0].Eraser {
		t.Fatalf("pen hover = %+v", b.slice())
	}
	b = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 1, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Pressure: 0.6, Eraser: true, X: 1, Y: 2, TimestampMs: 200}, at, dbl)
	if b.n != 1 || !b.events[0].Primary || b.events[0].Pressure != 0.6 {
		t.Fatalf("pen down reusing hover = %+v", b.slice())
	}
	// Pen Up keeps hover slot (no Leave emitted) and zeroes pressure.
	b = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerPen, PointerID: 1, Button: platform.PointerButtonPrimary, Buttons: 0, Pressure: 0.4, X: 1, Y: 2}, at, dbl)
	if b.n != 1 || b.events[0].Phase != platform.PointerUp || b.events[0].Pressure != 0 {
		t.Fatalf("pen up = %+v", b.slice())
	}
	// Same-type active collision on Down: start contact on pen 1 then collide.
	_ = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 1, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 1, Y: 2, TimestampMs: 250}, at, dbl)
	retire = s.retireConflictingPointer(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 1}, at)
	if retire.n != 2 || retire.events[0].Phase != platform.PointerCancel || retire.events[1].Phase != platform.PointerLeave {
		t.Fatalf("same-type active pen retire = %+v", retire.slice())
	}
	// Pen hover move with buttons!=0 is ignored (no synthesized Down).
	if b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 77, Buttons: platform.PointerButtonsPrimary}, at, dbl); b.n != 0 {
		t.Fatalf("pen drag-in move emitted %+v", b.slice())
	}

	// Pen chorded transition (Primary -> Secondary) and Leave retirement.
	_ = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 10, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Pressure: 0.5, X: 1, Y: 2, TimestampMs: 300}, at, dbl)
	b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 10, Button: platform.PointerButtonSecondary, Buttons: platform.PointerButtonsSecondary, Pressure: 0.7, X: 2, Y: 3, TimestampMs: 310}, at, dbl)
	if b.n != 2 || b.events[0].Phase != platform.PointerDown || b.events[1].Phase != platform.PointerUp {
		t.Fatalf("pen chorded transition = %+v", b.slice())
	}
	b = s.step(ControlMessage{PointerPhase: platform.PointerLeave, PointerType: platform.PointerPen, PointerID: 10, X: 2, Y: 3}, at, dbl)
	if b.n != 2 || b.events[0].Phase != platform.PointerCancel || b.events[1].Phase != platform.PointerLeave {
		t.Fatalf("pen active leave = %+v", b.slice())
	}
	// Non-primary pen down resets penClicks.
	_ = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 20, X: 1, Y: 1}, at, dbl)
	b = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 21, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 2, Y: 2, TimestampMs: 400}, at, dbl)
	if b.n != 1 || b.events[0].Primary {
		t.Fatalf("second pen must not be primary: %+v", b.slice())
	}
	_ = s.step(ControlMessage{PointerPhase: platform.PointerCancel, PointerType: platform.PointerPen, PointerID: 20}, at, dbl)
	_ = s.step(ControlMessage{PointerPhase: platform.PointerCancel, PointerType: platform.PointerPen, PointerID: 21}, at, dbl)

	// Touch up emits [Up, Leave].
	b = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerTouch, PointerID: 2, X: 20, Y: 20}, at, dbl)
	if b.n != 2 || b.events[0].Phase != platform.PointerUp || b.events[1].Phase != platform.PointerLeave {
		t.Fatalf("touch up = %+v", b.slice())
	}

	// Touch primary remains false for new fingers while any touch contact is still active.
	s.reset()
	t1 := s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 1, X: 1, Y: 1, TimestampMs: 10}, at, dbl)
	t2 := s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 2, X: 2, Y: 2, TimestampMs: 20}, at, dbl)
	if !t1.events[0].Primary || t2.events[0].Primary {
		t.Fatalf("touch1/touch2 primary = %t/%t, want true/false", t1.events[0].Primary, t2.events[0].Primary)
	}
	_ = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerTouch, PointerID: 1, X: 1, Y: 1}, at, dbl)
	t3 := s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 3, X: 3, Y: 3, TimestampMs: 30}, at, dbl)
	if t3.n != 1 || t3.events[0].Primary {
		t.Fatalf("touch3 while touch2 active must not be primary: %+v", t3.slice())
	}
	_ = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerTouch, PointerID: 2, X: 2, Y: 2}, at, dbl)
	_ = s.step(ControlMessage{PointerPhase: platform.PointerUp, PointerType: platform.PointerTouch, PointerID: 3, X: 3, Y: 3}, at, dbl)
	t4 := s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 4, X: 4, Y: 4, TimestampMs: 40}, at, dbl)
	if t4.n != 1 || !t4.events[0].Primary {
		t.Fatalf("touch4 after all touches left must be primary: %+v", t4.slice())
	}

	// Pen eraser contact flow (Down -> Move -> Up) and ignored eraser drag-in.
	s.reset()
	if e := s.step(ControlMessage{
		PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 88,
		Buttons: platform.PointerButtonsPrimary, Eraser: true,
	}, at, dbl); e.n != 0 {
		t.Fatalf("eraser drag-in move must be ignored: %+v", e.slice())
	}
	eDown := s.step(ControlMessage{
		PointerPhase: platform.PointerDown, PointerType: platform.PointerPen, PointerID: 50,
		Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Eraser: true, Pressure: 0.5, TimestampMs: 50,
	}, at, dbl)
	eMove := s.step(ControlMessage{
		PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 50,
		Buttons: platform.PointerButtonsPrimary, Eraser: true, Pressure: 0.6, TimestampMs: 60,
	}, at, dbl)
	eUp := s.step(ControlMessage{
		PointerPhase: platform.PointerUp, PointerType: platform.PointerPen, PointerID: 50,
		Button: platform.PointerButtonPrimary, Buttons: 0, Eraser: true, Pressure: 0, TimestampMs: 70,
	}, at, dbl)
	if eDown.n != 1 || !eDown.events[0].Eraser || eDown.events[0].Button != platform.PointerButtonPrimary ||
		eMove.n != 1 || !eMove.events[0].Eraser || eMove.events[0].Buttons != platform.PointerButtonsPrimary ||
		eUp.n != 1 || !eUp.events[0].Eraser || eUp.events[0].Buttons != 0 {
		t.Fatalf("eraser sequence invalid: down=%+v move=%+v up=%+v", eDown.slice(), eMove.slice(), eUp.slice())
	}

	// D3612 maxActivePointers=64 boundary: 64 accepted, 65th rejected, recycle frees slot.
	s.reset()
	for i := range maxActivePointers {
		b = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: int32(100 + i), X: float32(i)}, at, dbl)
		if b.n != 1 {
			t.Fatalf("slot %d rejected unexpectedly", i)
		}
	}
	if b = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerTouch, PointerID: 999}, at, dbl); b.n != 0 {
		t.Fatalf("65th pointer accepted unexpectedly: %+v", b.slice())
	}
	// Pen hover slot also rejects when full.
	if b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 1000}, at, dbl); b.n != 0 {
		t.Fatalf("pen hover accepted when full: %+v", b.slice())
	}
	// cancelAll produces mouse Cancel (if held) + [Cancel, Leave] for contacts + [Leave] for hover pen.
	_ = s.step(ControlMessage{PointerPhase: platform.PointerDown, PointerType: platform.PointerMouse, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, X: 3, Y: 4}, at, dbl)
	_ = s.step(ControlMessage{PointerPhase: platform.PointerCancel, PointerType: platform.PointerTouch, PointerID: 100}, at, dbl)
	// Recycle freed slot for a hovering pen.
	b = s.step(ControlMessage{PointerPhase: platform.PointerMove, PointerType: platform.PointerPen, PointerID: 2000, X: 9, Y: 9}, at, dbl)
	if b.n != 1 {
		t.Fatalf("recycled slot failed for hover pen")
	}
	canceled := s.cancelAll(at)
	// 1 mouse Cancel + 63 touch contacts * 2 + 1 hover pen * 1 = 128 events.
	if len(canceled) != 1+63*2+1 {
		t.Fatalf("cancelAll emitted %d events, want %d", len(canceled), 1+63*2+1)
	}
	if canceled[0].Type != platform.PointerMouse || canceled[0].Phase != platform.PointerCancel {
		t.Fatalf("first cancelAll event = %+v, want mouse Cancel", canceled[0])
	}
	if canceled[len(canceled)-1].Type != platform.PointerPen || canceled[len(canceled)-1].Phase != platform.PointerLeave {
		t.Fatalf("last cancelAll event = %+v, want hover pen Leave", canceled[len(canceled)-1])
	}
}

func TestWebPinchStateLifecycle(t *testing.T) {
	var s webPinchState
	at := time.Unix(30, 0)

	// Orphan update/end dropped.
	if _, ok := s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollUpdate, Magnify: 0.2}, at); ok {
		t.Fatal("orphan pinch update must be ignored")
	}
	if _, ok := s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollEnd}, at); ok {
		t.Fatal("orphan pinch end must be ignored")
	}
	if _, ok := s.cancel(at); ok {
		t.Fatal("cancel on inactive pinch must return false")
	}

	// Phaseless pinch passes through without activating gesture state.
	ev, ok := s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollNoPhase, Precise: true, Magnify: 0.15, X: 4, Y: 5}, at)
	if !ok || !ev.Pinch || !ev.Precise || ev.Phase != platform.ScrollNoPhase || ev.Magnify != 0.15 || s.active {
		t.Fatalf("phaseless pinch = (%+v, %t) active=%t", ev, ok, s.active)
	}

	// Begin -> Update -> interrupted by ordinary wheel -> ScrollEnd emitted first.
	_, ok = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin, Precise: true, X: 10, Y: 20, Mods: platform.ModAlt}, at)
	if !ok || !s.active {
		t.Fatal("ScrollBegin did not activate pinch state")
	}
	_, ok = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollUpdate, Precise: true, Magnify: 0.1, X: 12, Y: 22, Mods: platform.ModAlt}, at)
	if !ok {
		t.Fatal("ScrollUpdate rejected while active")
	}
	wheel := ControlMessage{Pinch: false, ScrollPhase: platform.ScrollNoPhase, DX: 1, DY: 2}
	endEv, needEnd := s.retireIfNeeded(wheel, at)
	if !needEnd || endEv.Phase != platform.ScrollEnd || !endEv.Pinch || !endEv.Precise || endEv.X != 12 || endEv.Y != 22 || endEv.Mods != platform.ModAlt {
		t.Fatalf("retireIfNeeded = (%+v, %t)", endEv, needEnd)
	}
	if s.active {
		t.Fatal("pinch remained active after retireIfNeeded")
	}

	// Begin -> cancel() emits ScrollEnd.
	_, _ = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin, Precise: true, X: 30, Y: 40}, at)
	endEv, ok = s.cancel(at)
	if !ok || endEv.Phase != platform.ScrollEnd || endEv.X != 30 || endEv.Y != 40 {
		t.Fatalf("cancel = (%+v, %t)", endEv, ok)
	}

	// Begin -> normal End closes cleanly.
	_, _ = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin, Precise: true, X: 1, Y: 1}, at)
	endEv, ok = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollEnd, Precise: true, X: 2, Y: 3}, at)
	if !ok || endEv.Phase != platform.ScrollEnd || s.active {
		t.Fatalf("normal end = (%+v, %t) active=%t", endEv, ok, s.active)
	}

	// Re-entrant ScrollBegin retires previous active pinch, and reset clears without event.
	_, _ = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin, Precise: true, X: 7, Y: 8}, at)
	endEv, needEnd = s.retireIfNeeded(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin}, at)
	if !needEnd || endEv.Phase != platform.ScrollEnd || endEv.X != 7 || endEv.Y != 8 {
		t.Fatalf("reentrant Begin retire = (%+v, %t)", endEv, needEnd)
	}
	_, _ = s.step(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollBegin, Precise: true, X: 7, Y: 8}, at)
	if _, needEnd = s.retireIfNeeded(ControlMessage{Pinch: true, ScrollPhase: platform.ScrollUpdate}, at); needEnd {
		t.Fatal("ScrollUpdate must not trigger retireIfNeeded")
	}
	s.reset()
	if s.active {
		t.Fatal("reset did not clear pinch state")
	}
}
