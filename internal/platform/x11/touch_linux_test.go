//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"math"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type touchCallbackHandler struct {
	*recorder
	onPointer      func(platform.PointerEvent)
	onScroll       func(platform.ScrollEvent)
	onExternalDrag func(platform.ExternalDragEvent) platform.DragOperation
}

func (h *touchCallbackHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	if h.onExternalDrag != nil {
		return h.onExternalDrag(e)
	}
	return platform.DragNone
}

func (h *touchCallbackHandler) Pointer(e platform.PointerEvent) {
	h.recorder.Pointer(e)
	if h.onPointer != nil {
		h.onPointer(e)
	}
}

func (h *touchCallbackHandler) Scroll(e platform.ScrollEvent) {
	h.recorder.Scroll(e)
	if h.onScroll != nil {
		h.onScroll(e)
	}
}

func newTouchTestFixture(scale float32) (*plat, *window, *recorder) {
	var r recorder
	w := &window{id: 100, h: &r}
	p := &plat{
		scale:   scale,
		pipeR:   -1,
		pipeW:   -1,
		windows: map[uint64]*window{100: w},
		order:   []*window{w},
		x: &xlibAPI{
			defaultScreen:    func(uintptr) int32 { return 0 },
			withdrawWindow:   func(uintptr, uint64, int32) int32 { return 1 },
			unmapWindow:      func(uintptr, uint64) int32 { return 1 },
			destroyWindow:    func(uintptr, uint64) int32 { return 1 },
			flush:            func(uintptr) int32 { return 1 },
			freeCursor:       func(uintptr, uint64) int32 { return 1 },
			defineCursor:     func(uintptr, uint64, uint64) int32 { return 1 },
			createFontCursor: func(uintptr, uint32) uint64 { return 1 },
			closeDisplay:     func(uintptr) int32 { return 0 },
			sendEvent:        func(uintptr, uint64, int32, int64, *xEvent) int32 { return 1 },
		},
		xi: &xInput{
			opcode:       131,
			minor:        4,
			pressureAtom: 401,
			devices: map[int32]*xiDevice{
				10: {touchMode: xiTouchDirect, pressure: xiPressureAxis{number: 3, min: 0, max: 100, valid: true}},
				11: {touchMode: xiTouchDirect},
				12: {touchMode: xiTouchDependent},
				13: {touchMode: xiTouchNone, axes: []xiAxis{{number: 4, direction: xiVerticalAxis, increment: 1, value: 3, valid: true}}},
			},
		},
	}
	w.p = p
	p.xi.touch.markSelected(w.id)
	return p, w, &r
}

func makeTouchEvent(evType, source int32, touchID uint32, win uint64, ts uint64, x, y float64, flags int32) xiDeviceEvent {
	var e xiDeviceEvent
	e.EventType = evType
	e.Time = ts
	e.Device = 2
	e.Source = source
	e.Detail = int32(touchID)
	e.Event = win
	e.X = x
	e.Y = y
	e.Flags = flags
	return e
}

func makeOwnershipEvent(source int32, touchID uint32, win uint64, ts uint64) xiTouchOwnershipEvent {
	var e xiTouchOwnershipEvent
	e.EventType = xiTouchOwnership
	e.Time = ts
	e.Device = 2
	e.Source = source
	e.TouchID = touchID
	e.Event = win
	return e
}

func TestTouchOwnershipLifecycleMatrix(t *testing.T) {
	t.Run("immediate ownership commits up and leave", func(t *testing.T) {
		p, w, r := newTouchTestFixture(2)
		xi := p.xi
		pMask := byte(1 << 3)
		pVal := 75.0
		begin := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 40, 80, 0)
		begin.Valuators = xiValuatorState{xiButtonState{1, &pMask}, &pVal}
		begin.Mods.Effective = stateShift
		xi.dispatchTouch(w, &begin)

		own := makeOwnershipEvent(10, 1, w.id, 101)
		xi.dispatchTouchOwnership(w, &own)

		pVal = 25.0
		upd := makeTouchEvent(xiTouchUpdate, 10, 1, w.id, 110, 60, 100, 0)
		upd.Valuators = xiValuatorState{xiButtonState{1, &pMask}, &pVal}
		xi.dispatchTouch(w, &upd)

		end := makeTouchEvent(xiTouchEnd, 10, 1, w.id, 120, 64, 104, 0)
		xi.dispatchTouch(w, &end)

		if len(r.pointers) != 4 {
			t.Fatalf("events len = %d, want 4: %+v", len(r.pointers), r.pointers)
		}
		if r.pointers[0].Phase != platform.PointerDown || r.pointers[0].Type != platform.PointerTouch ||
			!r.pointers[0].Primary || r.pointers[0].Button != platform.PointerButtonPrimary ||
			r.pointers[0].Buttons != platform.PointerButtonsPrimary || r.pointers[0].Pressure != 0.75 ||
			r.pointers[0].X != 20 || r.pointers[0].Y != 40 || r.pointers[0].Mods != platform.ModShift {
			t.Fatalf("unexpected down: %+v", r.pointers[0])
		}
		if r.pointers[1].Phase != platform.PointerMove || r.pointers[1].Pressure != 0.25 ||
			r.pointers[1].X != 30 || r.pointers[1].Y != 50 {
			t.Fatalf("unexpected move: %+v", r.pointers[1])
		}
		if r.pointers[2].Phase != platform.PointerUp || r.pointers[2].Button != platform.PointerButtonPrimary ||
			r.pointers[2].Buttons != 0 || r.pointers[2].Clicks != 1 || r.pointers[2].Pressure != 0 ||
			r.pointers[2].X != 32 || r.pointers[2].Y != 52 {
			t.Fatalf("unexpected up: %+v", r.pointers[2])
		}
		if r.pointers[3].Phase != platform.PointerLeave || r.pointers[3].PointerID != r.pointers[0].PointerID ||
			r.pointers[3].Buttons != 0 || r.pointers[3].Pressure != 0 {
			t.Fatalf("unexpected leave: %+v", r.pointers[3])
		}
		if len(xi.touch.contacts) != 0 || len(xi.touch.primaryBatches) != 0 {
			t.Fatalf("touch state leaked: contacts=%d primaryBatches=%d", len(xi.touch.contacts), len(xi.touch.primaryBatches))
		}
	})

	t.Run("delayed ownership after move commits", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		begin := makeTouchEvent(xiTouchBegin, 11, 2, w.id, 100, 10, 20, 0)
		p.xi.dispatchTouch(w, &begin)
		upd := makeTouchEvent(xiTouchUpdate, 11, 2, w.id, 110, 15, 25, 0)
		p.xi.dispatchTouch(w, &upd)
		own := makeOwnershipEvent(11, 2, w.id, 115)
		p.xi.dispatchTouchOwnership(w, &own)
		end := makeTouchEvent(xiTouchEnd, 11, 2, w.id, 120, 16, 26, 0)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 4 || r.pointers[0].Pressure != defaultContactPressure ||
			r.pointers[2].Phase != platform.PointerUp || r.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("unexpected delayed ownership sequence: %+v", r.pointers)
		}
	})

	t.Run("pending end before ownership suppresses duplicates and unchanged move", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		begin := makeTouchEvent(xiTouchBegin, 11, 3, w.id, 100, 10, 20, 0)
		p.xi.dispatchTouch(w, &begin)

		// Pending end with identical coordinates emits no redundant move.
		pendSame := makeTouchEvent(xiTouchUpdate, 11, 3, w.id, 110, 10, 20, xiTouchPendingEnd)
		p.xi.dispatchTouch(w, &pendSame)
		// Subsequent updates after pendingEnd are ignored.
		afterPend := makeTouchEvent(xiTouchUpdate, 11, 3, w.id, 115, 30, 40, 0)
		p.xi.dispatchTouch(w, &afterPend)

		own := makeOwnershipEvent(11, 3, w.id, 118)
		p.xi.dispatchTouchOwnership(w, &own)
		end := makeTouchEvent(xiTouchEnd, 11, 3, w.id, 120, 10, 20, 0)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 3 || r.pointers[1].Phase != platform.PointerUp || r.pointers[2].Phase != platform.PointerLeave {
			t.Fatalf("pendingEnd unchanged sequence = %+v", r.pointers)
		}

		// Pending end with changed position emits one final move, then still ignores later updates.
		r.pointers = nil
		p.xi.dispatchTouch(w, &begin)
		pendMoved := makeTouchEvent(xiTouchUpdate, 11, 3, w.id, 210, 18, 22, xiTouchPendingEnd)
		p.xi.dispatchTouch(w, &pendMoved)
		p.xi.dispatchTouch(w, &afterPend)
		p.xi.dispatchTouchOwnership(w, &own)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 4 || r.pointers[1].Phase != platform.PointerMove || r.pointers[1].X != 18 ||
			r.pointers[2].Phase != platform.PointerUp || r.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("pendingEnd moved sequence = %+v", r.pointers)
		}
	})

	t.Run("end without ownership cancels and resets click counter", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		begin := makeTouchEvent(xiTouchBegin, 11, 4, w.id, 100, 10, 20, 0)
		p.xi.dispatchTouch(w, &begin)
		upd := makeTouchEvent(xiTouchUpdate, 11, 4, w.id, 110, 11, 21, 0)
		p.xi.dispatchTouch(w, &upd)
		end := makeTouchEvent(xiTouchEnd, 11, 4, w.id, 120, 11, 21, 0)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 4 || r.pointers[2].Phase != platform.PointerCancel ||
			r.pointers[2].Button != platform.PointerButtonNone || r.pointers[2].Clicks != 0 ||
			r.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("unowned end sequence = %+v", r.pointers)
		}
		if p.xi.touch.click.window != nil || p.xi.touch.click.counter.valid {
			t.Fatal("cancel must reset touch click counter")
		}
		// Next tap starts at Clicks=1 instead of counting as a double-click.
		begin2 := makeTouchEvent(xiTouchBegin, 11, 5, w.id, 150, 10, 20, 0)
		p.xi.dispatchTouch(w, &begin2)
		if r.pointers[len(r.pointers)-1].Clicks != 1 {
			t.Fatalf("expected Clicks=1 after cancel, got %+v", r.pointers[len(r.pointers)-1])
		}
	})

	t.Run("pending end without ownership cancels", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		begin := makeTouchEvent(xiTouchBegin, 11, 6, w.id, 100, 10, 20, 0)
		p.xi.dispatchTouch(w, &begin)
		pend := makeTouchEvent(xiTouchUpdate, 11, 6, w.id, 110, 14, 24, xiTouchPendingEnd)
		p.xi.dispatchTouch(w, &pend)
		end := makeTouchEvent(xiTouchEnd, 11, 6, w.id, 120, 14, 24, 0)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 4 || r.pointers[2].Phase != platform.PointerCancel || r.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("unowned pendingEnd sequence = %+v", r.pointers)
		}
	})
}

func TestTouchMultiDevicePrimaryPressureAndClicks(t *testing.T) {
	t.Run("two screens same master and touchID stay isolated", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		b1 := makeTouchEvent(xiTouchBegin, 10, 7, w.id, 100, 10, 10, 0)
		b2 := makeTouchEvent(xiTouchBegin, 11, 7, w.id, 105, 50, 50, 0)
		p.xi.dispatchTouch(w, &b1)
		p.xi.dispatchTouch(w, &b2)
		if len(p.xi.touch.contacts) != 2 || r.pointers[0].PointerID == r.pointers[1].PointerID {
			t.Fatalf("contacts collided: %+v / %+v", p.xi.touch.contacts, r.pointers)
		}
		if !r.pointers[0].Primary || r.pointers[1].Primary {
			t.Fatalf("primary flags = (%v, %v), want (true, false)", r.pointers[0].Primary, r.pointers[1].Primary)
		}

		// Lift first finger while second remains active; a third finger stays non-primary.
		own1 := makeOwnershipEvent(10, 7, w.id, 106)
		p.xi.dispatchTouchOwnership(w, &own1)
		e1 := makeTouchEvent(xiTouchEnd, 10, 7, w.id, 110, 10, 10, 0)
		p.xi.dispatchTouch(w, &e1)
		b3 := makeTouchEvent(xiTouchBegin, 10, 8, w.id, 120, 20, 20, 0)
		p.xi.dispatchTouch(w, &b3)
		if r.pointers[len(r.pointers)-1].Primary {
			t.Fatalf("third finger while batch active must be non-primary: %+v", r.pointers)
		}

		// Lift remaining two fingers; batch clears and next finger becomes primary again.
		own2 := makeOwnershipEvent(11, 7, w.id, 121)
		own3 := makeOwnershipEvent(10, 8, w.id, 122)
		p.xi.dispatchTouchOwnership(w, &own2)
		p.xi.dispatchTouchOwnership(w, &own3)
		e2 := makeTouchEvent(xiTouchEnd, 11, 7, w.id, 125, 50, 50, 0)
		e3 := makeTouchEvent(xiTouchEnd, 10, 8, w.id, 126, 20, 20, 0)
		p.xi.dispatchTouch(w, &e2)
		p.xi.dispatchTouch(w, &e3)
		if len(p.xi.touch.primaryBatches) != 0 {
			t.Fatalf("primaryBatches leaked: %+v", p.xi.touch.primaryBatches)
		}
		b4 := makeTouchEvent(xiTouchBegin, 10, 9, w.id, 2000, 10, 10, 0)
		p.xi.dispatchTouch(w, &b4)
		if !r.pointers[len(r.pointers)-1].Primary {
			t.Fatal("next batch after all fingers lift must be primary")
		}
	})

	t.Run("double click and secondary finger click reset", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		tap := func(id uint32, ts uint64) {
			b := makeTouchEvent(xiTouchBegin, 11, id, w.id, ts, 20, 20, 0)
			o := makeOwnershipEvent(11, id, w.id, ts+1)
			e := makeTouchEvent(xiTouchEnd, 11, id, w.id, ts+5, 20, 20, 0)
			p.xi.dispatchTouch(w, &b)
			p.xi.dispatchTouchOwnership(w, &o)
			p.xi.dispatchTouch(w, &e)
		}
		tap(1, 100)
		tap(2, 250)
		if r.pointers[0].Clicks != 1 || r.pointers[3].Clicks != 2 || r.pointers[4].Clicks != 2 {
			t.Fatalf("double-click sequence = %+v", r.pointers)
		}
		// Secondary finger forces Clicks=1 and resets click tracking.
		bPrimary := makeTouchEvent(xiTouchBegin, 11, 3, w.id, 300, 20, 20, 0)
		bSecond := makeTouchEvent(xiTouchBegin, 11, 4, w.id, 305, 40, 40, 0)
		p.xi.dispatchTouch(w, &bPrimary)
		p.xi.dispatchTouch(w, &bSecond)
		if r.pointers[len(r.pointers)-1].Clicks != 1 || p.xi.touch.click.window != nil {
			t.Fatalf("secondary finger must emit Clicks=1 and reset click tracking: %+v", r.pointers[len(r.pointers)-1])
		}
	})

	t.Run("pressure, overflow, bad scale, and malformed update guards", func(t *testing.T) {
		p, w, r := newTouchTestFixture(0)
		p.scale = float32(math.NaN())
		p.xi.devices[20] = &xiDevice{
			touchMode: xiTouchDirect,
			pressure:  xiPressureAxis{number: 3, min: 0, max: 100, valid: true},
		}
		// Verify parseDeviceClasses rejects overflowing pressure span (Max-Min == +Inf).
		infVal := xiValuatorInfo{Number: 3, Label: p.xi.pressureAtom, Min: -math.MaxFloat64, Max: math.MaxFloat64,
			Type: xiValuatorClass}
		touchCls := xiTouchClassInfo{Mode: xiDirectTouch,
			Type: xiTouchClass}
		var parsed xiDevice
		p.xi.parseDeviceClasses(&parsed, []*xiClass{nil, (*xiClass)(unsafe.Pointer(&touchCls)), (*xiClass)(unsafe.Pointer(&infVal))})
		if parsed.touchMode != xiTouchDirect || parsed.pressure.valid {
			t.Fatalf("unexpected parsed device classes: %+v", parsed)
		}

		// Overflow float32 coordinates on TouchBegin are dropped.
		huge := makeTouchEvent(xiTouchBegin, 20, 1, w.id, 100, 1e300, 10, 0)
		p.xi.dispatchTouch(w, &huge)
		nanBegin := makeTouchEvent(xiTouchBegin, 20, 1, w.id, 100, math.NaN(), 10, 0)
		p.xi.dispatchTouch(w, &nanBegin)
		if len(r.pointers) != 0 {
			t.Fatalf("invalid begin coordinates must be dropped: %+v", r.pointers)
		}

		// Dependent touchpad events are rejected on TouchBegin.
		dep := makeTouchEvent(xiTouchBegin, 12, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &dep)
		if len(r.pointers) != 0 {
			t.Fatalf("dependent touch must be rejected: %+v", r.pointers)
		}

		// Clamping pressure below min and above max, plus NaN pressure.
		mask := byte(1 << 3)
		pVal := -10.0
		b := makeTouchEvent(xiTouchBegin, 20, 2, w.id, 100, 10, 20, 0)
		b.Valuators = xiValuatorState{xiButtonState{1, &mask}, &pVal}
		p.xi.dispatchTouch(w, &b)
		if len(r.pointers) != 1 || r.pointers[0].Pressure != 0 || r.pointers[0].X != 10 {
			t.Fatalf("below-min pressure / NaN scale failed: %+v", r.pointers)
		}
		pVal = 200.0
		u := makeTouchEvent(xiTouchUpdate, 20, 2, w.id, 110, 10, 20, 0)
		u.Valuators = xiValuatorState{xiButtonState{1, &mask}, &pVal}
		p.xi.dispatchTouch(w, &u)
		if r.pointers[len(r.pointers)-1].Pressure != 1 {
			t.Fatalf("above-max pressure must clamp to 1: %+v", r.pointers[len(r.pointers)-1])
		}
		// Non-pendingEnd update with invalid position and NaN pressure is ignored.
		before := len(r.pointers)
		pVal = math.NaN()
		badUpd := makeTouchEvent(xiTouchUpdate, 20, 2, w.id, 120, math.NaN(), math.Inf(1), 0)
		badUpd.Valuators = xiValuatorState{xiButtonState{1, &mask}, &pVal}
		p.xi.dispatchTouch(w, &badUpd)
		if len(r.pointers) != before {
			t.Fatalf("malformed non-pendingEnd update must not re-emit move: %+v", r.pointers[before:])
		}
		// End with NaN position retains last valid coordinate.
		o := makeOwnershipEvent(20, 2, w.id, 125)
		p.xi.dispatchTouchOwnership(w, &o)
		e := makeTouchEvent(xiTouchEnd, 20, 2, w.id, 130, math.NaN(), math.NaN(), 0)
		p.xi.dispatchTouch(w, &e)
		if r.pointers[len(r.pointers)-2].X != 10 || r.pointers[len(r.pointers)-2].Y != 20 {
			t.Fatalf("end with NaN coords should preserve last valid point: %+v", r.pointers)
		}
	})

	t.Run("allocPointerID wraps around MaxInt and skips active ids", func(t *testing.T) {
		var s xiTouchState
		s.contacts = []xiTouchContact{{pointerID: 1}}
		s.nextPointerID = math.MaxInt
		if got := s.allocPointerID(); got != 2 {
			t.Fatalf("allocPointerID wrap = %d, want 2", got)
		}
	})
}

func TestTouchEmulationSuppressionNoScrollCollateral(t *testing.T) {
	p, w, r := newTouchTestFixture(1)
	xi := p.xi

	// Direct touch emulated move, press, and release are suppressed when window selected touch.
	emMove := makeTouchEvent(xiMotion, 10, 0, w.id, 100, 30, 40, xiPointerEmulated)
	emPress := makeTouchEvent(xiButtonPress, 10, 1, w.id, 101, 30, 40, xiPointerEmulated)
	emRelease := makeTouchEvent(xiButtonRelease, 10, 1, w.id, 102, 30, 40, xiPointerEmulated)
	xi.pointer(w, &emMove)
	xi.pointer(w, &emPress)
	xi.pointer(w, &emRelease)
	if len(r.pointers) != 0 {
		t.Fatalf("direct touch emulated mouse events must be suppressed: %+v", r.pointers)
	}

	// Physical mouse (Flags == 0) from same device still passes through.
	phys := makeTouchEvent(xiButtonPress, 10, 1, w.id, 110, 30, 40, 0)
	xi.pointer(w, &phys)
	if len(r.pointers) != 1 || r.pointers[0].Type != platform.PointerMouse {
		t.Fatalf("physical mouse press dropped: %+v", r.pointers)
	}

	// Ordinary mouse / scroll source (xiTouchNone) with XIPointerEmulated passes both valuator scroll and pure move.
	mask := byte(1 << 4)
	val := 4.0
	wheelMove := makeTouchEvent(xiMotion, 13, 0, w.id, 120, 20, 25, xiPointerEmulated)
	wheelMove.Valuators = xiValuatorState{xiButtonState{1, &mask}, &val}
	xi.pointer(w, &wheelMove)
	pureEmMove := makeTouchEvent(xiMotion, 13, 0, w.id, 121, 22, 25, xiPointerEmulated)
	xi.pointer(w, &pureEmMove)
	wheelBtn := makeTouchEvent(xiButtonPress, 13, 5, w.id, 122, 22, 25, 0)
	xi.pointer(w, &wheelBtn)
	if len(r.scrolls) != 2 || len(r.pointers) != 2 {
		t.Fatalf("xiTouchNone emulated move or wheel broken: scrolls=%+v pointers=%+v", r.scrolls, r.pointers)
	}

	// Dependent touchpad emulated click passes through.
	depClick := makeTouchEvent(xiButtonPress, 12, 1, w.id, 130, 10, 10, xiPointerEmulated)
	xi.pointer(w, &depClick)
	if len(r.pointers) != 3 {
		t.Fatalf("dependent touchpad emulated click must pass through: %+v", r.pointers)
	}

	// Hot-unplugged / unknown source (d == nil) with an active touch still suppresses emulated mouse.
	emBegin := makeTouchEvent(xiTouchBegin, 99, 1, w.id, 135, 10, 10, 0)
	xi.dispatchTouch(w, &emBegin)
	emUnknown := makeTouchEvent(xiButtonPress, 99, 1, w.id, 136, 10, 10, xiPointerEmulated)
	xi.pointer(w, &emUnknown)
	if len(r.pointers) != 4 {
		t.Fatalf("active unknown touch source must suppress emulated mouse: %+v", r.pointers)
	}
	xi.cancelWindowTouches(w)
	beforeFallback := len(r.pointers)

	// Unselected window keeps emulated direct-touch mouse fallback.
	xi.touch.clearSelected(w.id)
	xi.pointer(w, &emPress)
	if len(r.pointers) != beforeFallback+1 {
		t.Fatalf("unselected window must keep emulated fallback: %+v", r.pointers)
	}
}

func TestTouchReentrancyAndLifecycle(t *testing.T) {
	t.Run("SetModalBlocked cancels active touches and survives reentrant Close", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		w.h = &touchCallbackHandler{
			recorder: r,
			onPointer: func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel && !w.closed {
					w.Close()
				}
			},
		}
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		w.SetModalBlocked(true)
		if !w.closed || len(p.xi.touch.contacts) != 0 || p.xi.touch.isSelected(w.id) {
			t.Fatalf("SetModalBlocked reentrant close state invalid: closed=%v contacts=%d selected=%v",
				w.closed, len(p.xi.touch.contacts), p.xi.touch.isSelected(w.id))
		}
		if len(r.pointers) != 2 || r.pointers[1].Phase != platform.PointerCancel {
			t.Fatalf("expected down then cancel without leave after Close, got %+v", r.pointers)
		}
	})

	t.Run("Hide ABA Activate skips withdrawWindow and duplicate VisibilityChanged", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		withdrawCalls := 0
		p.x.withdrawWindow = func(uintptr, uint64, int32) int32 { withdrawCalls++; return 1 }
		w.h = &touchCallbackHandler{
			recorder: r,
			onPointer: func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel {
					// Simulate Hide -> Activate -> Hide ABA before outer Hide resumes.
					w.hidden = false
					w.mapping.generation++
					w.hidden = true
					w.mapping.generation++
				}
			},
		}
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		w.Hide()
		if withdrawCalls != 0 || len(r.visibility) != 0 {
			t.Fatalf("Hide ABA must abort withdraw and visibility callback: withdraw=%d visibility=%+v", withdrawCalls, r.visibility)
		}
	})

	t.Run("HidePanel reentrant ShowAtTray then HidePanel ABA skips duplicate withdraw", func(t *testing.T) {
		p, _, _ := newTouchTestFixture(1)
		withdrawCalls := 0
		p.x.withdrawWindow = func(uintptr, uint64, int32) int32 { withdrawCalls++; return 1 }
		p.x.setWMNormalHints = func(uintptr, uint64, *xSizeHints) {}
		p.x.changeProperty = func(uintptr, uint64, uint64, uint64, int32, int32, *byte, int32) int32 { return 1 }
		p.x.moveResizeWindow = func(uintptr, uint64, int32, int32, uint32, uint32) int32 { return 1 }
		p.x.mapWindow = func(uintptr, uint64) int32 { return 1 }
		p.x.raiseWindow = func(uintptr, uint64) int32 { return 1 }
		p.x.moveWindow = func(uintptr, uint64, int32, int32) int32 { return 1 }
		p.x.sync = func(uintptr, int32) int32 { return 1 }
		p.x.setInputFocus = func(uintptr, uint64, int32, uint64) int32 { return 1 }
		p.x.getGeometry = func(uintptr, uint64, *uint64, *int32, *int32, *uint32, *uint32, *uint32, *uint32) int32 {
			return 0
		}
		p.x.getWindowProperty = func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32 {
			return 1
		}
		var r recorder
		tp := &trayPanel{
			window:      &window{id: 201, p: p},
			panelWidth:  200,
			panelHeight: 150,
		}
		tp.h = &touchCallbackHandler{
			recorder: &r,
			onPointer: func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel {
					tp.ShowAtTray(&platform.TrayAnchor{HasPoint: true, X: 100, Y: 100})
					tp.HidePanel()
				}
			},
		}
		p.windows[tp.id] = tp.window
		b := makeTouchEvent(xiTouchBegin, 10, 1, tp.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(tp.window, &b)
		genBefore := tp.mapping.generation
		tp.HidePanel()
		if withdrawCalls != 1 || len(r.visibility) != 2 || !r.visibility[0] || r.visibility[1] || tp.mapping.generation <= genBefore {
			t.Fatalf("HidePanel ABA failed: withdraw=%d visibility=%+v gen=%d->%d", withdrawCalls, r.visibility, genBefore, tp.mapping.generation)
		}
	})

	t.Run("UnmapNotify cleans local state before cancel and stops on Close", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		w.decoration = &windowDecoration{moveResize: true, resizeEdge: 1}
		w.h = &touchCallbackHandler{
			recorder: r,
			onPointer: func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel && !w.closed {
					if w.decoration.moveResize {
						t.Error("moveResize must be cleared before endWindowGestures")
					}
					w.Close()
				}
			},
		}
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		var ev xEvent
		eventAs[xAnyEvent](&ev).Type = evUnmapNotify
		w.handle(&ev)
		if !w.closed || len(p.xi.touch.contacts) != 0 {
			t.Fatalf("UnmapNotify close state invalid: closed=%v contacts=%d", w.closed, len(p.xi.touch.contacts))
		}
	})

	t.Run("hidden window ignores ownership and cancels on update or end", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		w.hidden = true
		own := makeOwnershipEvent(10, 1, w.id, 101)
		p.xi.dispatchTouchOwnership(w, &own)
		if p.xi.touch.contacts[0].owned {
			t.Fatal("hidden window must ignore XI_TouchOwnership")
		}
		end := makeTouchEvent(xiTouchEnd, 10, 1, w.id, 102, 10, 10, 0)
		p.xi.dispatchTouch(w, &end)
		if len(r.pointers) != 3 || r.pointers[1].Phase != platform.PointerCancel || r.pointers[2].Phase != platform.PointerLeave {
			t.Fatalf("hidden XI_TouchEnd must cancel, got %+v", r.pointers)
		}

		// Update on hidden window cancels remaining contact.
		r.pointers = nil
		w.hidden = false
		p.xi.dispatchTouch(w, &b)
		w.hidden = true
		upd := makeTouchEvent(xiTouchUpdate, 10, 1, w.id, 110, 15, 15, 0)
		p.xi.dispatchTouch(w, &upd)
		if len(p.xi.touch.contacts) != 0 || len(r.pointers) != 3 || r.pointers[1].Phase != platform.PointerCancel {
			t.Fatalf("hidden XI_TouchUpdate must cancel, got %+v", r.pointers)
		}
	})

	t.Run("cross-window touch reuse and ownership mismatch", func(t *testing.T) {
		p, w1, r1 := newTouchTestFixture(1)
		var r2 recorder
		w2 := &window{id: 102, p: p, h: &r2}
		p.windows[w2.id] = w2
		p.xi.touch.markSelected(w2.id)

		b1 := makeTouchEvent(xiTouchBegin, 10, 9, w1.id, 100, 12, 34, 0)
		p.xi.dispatchTouch(w1, &b1)
		// Ownership targeting w2 must not mark w1's contact owned.
		ownWrong := makeOwnershipEvent(10, 9, w2.id, 101)
		p.xi.dispatchTouchOwnership(w2, &ownWrong)
		if p.xi.touch.contacts[0].owned {
			t.Fatal("cross-window ownership must be ignored")
		}
		// Reusing (source=10, touchID=9) on w2 cancels w1 using w1's coordinates.
		b2 := makeTouchEvent(xiTouchBegin, 10, 9, w2.id, 105, 56, 78, 0)
		p.xi.dispatchTouch(w2, &b2)
		if len(r1.pointers) != 3 || r1.pointers[1].Phase != platform.PointerCancel ||
			r1.pointers[1].X != 12 || r1.pointers[1].Y != 34 {
			t.Fatalf("old window did not receive cancel with old coords: %+v", r1.pointers)
		}
		if len(r2.pointers) != 1 || r2.pointers[0].Phase != platform.PointerDown || !r2.pointers[0].Primary {
			t.Fatalf("new window did not receive primary down: %+v", r2.pointers)
		}
	})

	t.Run("hierarchy change cancels multi-window touches and survives closing first window", func(t *testing.T) {
		p, w1, r1 := newTouchTestFixture(1)
		var r2 recorder
		w2 := &window{id: 102, p: p, h: &r2}
		p.windows[w2.id] = w2
		p.order = append(p.order, w2)
		w1.h = &touchCallbackHandler{
			recorder: r1,
			onPointer: func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel && !w1.closed {
					w1.Close()
				}
			},
		}
		p.x.getEventData = func(uintptr, *xiCookie) int32 { return 1 }
		p.x.freeEventData = func(uintptr, *xiCookie) {}
		dep := xiTouchClassInfo{Mode: xiDependentTouch,
			Type: xiTouchClass}
		depClasses := []*xiClass{(*xiClass)(unsafe.Pointer(&dep))}
		dir := xiTouchClassInfo{Mode: xiDirectTouch,
			Type: xiTouchClass}
		dirClasses := []*xiClass{(*xiClass)(unsafe.Pointer(&dir))}
		list := []xiDeviceInfo{
			{ID: 10, Use: xiSlavePointer, Enabled: 1, ClassCount: 1, Classes: &depClasses[0]}, // degraded to dependent
			{ID: 14, Use: xiSlavePointer, Enabled: 1, ClassCount: 1, Classes: &dirClasses[0]}, // survives refresh
		}
		p.xi.devices[14] = &xiDevice{touchMode: xiTouchDirect}
		p.xi.api = &xiAPI{
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = int32(len(list))
				return &list[0]
			},
			freeDeviceInfo: func(*xiDeviceInfo) {},
		}
		b1 := makeTouchEvent(xiTouchBegin, 10, 1, w1.id, 100, 10, 10, 0)
		b2 := makeTouchEvent(xiTouchBegin, 11, 2, w2.id, 101, 20, 20, 0)
		bSurvive := makeTouchEvent(xiTouchBegin, 14, 3, w2.id, 102, 30, 30, 0)
		p.xi.dispatchTouch(w1, &b1)
		p.xi.dispatchTouch(w2, &b2)
		p.xi.dispatchTouch(w2, &bSurvive)

		var rawEv xEvent
		cookie := eventAs[xiCookie](&rawEv)
		cookie.Type = evGeneric
		cookie.Extension = p.xi.opcode
		cookie.EventType = xiHierarchyChanged
		p.dispatchXInput(&rawEv)

		if !w1.closed || len(p.xi.touch.contacts) != 1 || p.xi.touch.contacts[0].source != 14 || !p.xi.touch.primaryBatches[w2] {
			t.Fatalf("hierarchy cancel failed: closed=%v contacts=%+v batches=%+v", w1.closed, p.xi.touch.contacts, p.xi.touch.primaryBatches)
		}
		if len(r2.pointers) != 4 || r2.pointers[2].Phase != platform.PointerCancel || r2.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("closing window A must not block cancelling window B: %+v", r2.pointers)
		}
	})

	t.Run("drainContacts inline cap, heap fallback, and maxActiveTouchContacts", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		for i := range inlineTouchCancelCap {
			ev := makeTouchEvent(xiTouchBegin, 10, uint32(i+1), w.id, uint64(100+i), float64(i), float64(i), 0)
			p.xi.dispatchTouch(w, &ev)
		}
		p.xi.cancelWindowTouches(w)
		if len(p.xi.touch.contacts) != 0 || len(r.pointers) != inlineTouchCancelCap*3 {
			t.Fatalf("cap=%d cancel got contacts=%d events=%d", inlineTouchCancelCap, len(p.xi.touch.contacts), len(r.pointers))
		}

		// cap+2 (10) hits both heap allocation and subsequent heap append slow paths in drainContacts.
		r.pointers = nil
		for i := range inlineTouchCancelCap + 2 {
			ev := makeTouchEvent(xiTouchBegin, 10, uint32(i+10), w.id, uint64(200+i), float64(i), float64(i), 0)
			p.xi.dispatchTouch(w, &ev)
		}
		p.xi.cancelWindowTouches(w)
		if len(p.xi.touch.contacts) != 0 || len(r.pointers) != (inlineTouchCancelCap+2)*3 {
			t.Fatalf("cap+2 cancel got contacts=%d events=%d", len(p.xi.touch.contacts), len(r.pointers))
		}

		// Extra contacts beyond maxActiveTouchContacts are dropped.
		r.pointers = nil
		for i := range maxActiveTouchContacts + 4 {
			ev := makeTouchEvent(xiTouchBegin, 10, uint32(i+100), w.id, uint64(300+i), float64(i), float64(i), 0)
			p.xi.dispatchTouch(w, &ev)
		}
		if len(p.xi.touch.contacts) != maxActiveTouchContacts || len(r.pointers) != maxActiveTouchContacts {
			t.Fatalf("maxActiveTouchContacts got contacts=%d events=%d", len(p.xi.touch.contacts), len(r.pointers))
		}

		// Shutdown clears touch state.
		xi := p.xi
		xi.touch.markSelected(w.id)
		p.shutdown()
		if p.xi != nil || len(xi.touch.contacts) != 0 || len(xi.touch.selected) != 0 || len(xi.touch.primaryBatches) != 0 {
			t.Fatalf("shutdown must clear touch state: xi=%v contacts=%d selected=%d batches=%d",
				p.xi, len(xi.touch.contacts), len(xi.touch.selected), len(xi.touch.primaryBatches))
		}
	})
}

func TestTouchDispatchGenericCookiesAndXIDReuse(t *testing.T) {
	p, w, r := newTouchTestFixture(1)
	p.x.getEventData = func(uintptr, *xiCookie) int32 { return 1 }
	p.x.freeEventData = func(uintptr, *xiCookie) {}

	begin := makeTouchEvent(xiTouchBegin, 10, 42, w.id, 100, 15, 25, 0)
	own := makeOwnershipEvent(10, 42, w.id, 101)
	end := makeTouchEvent(xiTouchEnd, 10, 42, w.id, 105, 16, 26, 0)

	var rawEv xEvent
	cookie := eventAs[xiCookie](&rawEv)
	cookie.Type = evGeneric
	cookie.Extension = p.xi.opcode

	cookie.EventType = xiTouchBegin
	cookie.Data = nil
	p.dispatchXInput(&rawEv)
	cookie.EventType = xiTouchOwnership
	cookie.Data = nil
	p.dispatchXInput(&rawEv)

	cookie.EventType = xiTouchBegin
	cookie.Data = unsafe.Pointer(&begin)
	p.dispatchXInput(&rawEv)
	cookie.EventType = xiTouchOwnership
	cookie.Data = unsafe.Pointer(&own)
	p.dispatchXInput(&rawEv)
	cookie.EventType = xiTouchEnd
	cookie.Data = unsafe.Pointer(&end)
	p.dispatchXInput(&rawEv)
	if len(r.pointers) != 3 || r.pointers[1].Phase != platform.PointerUp {
		t.Fatalf("generic cookie touch dispatch = %+v", r.pointers)
	}

	// Closing a window silently clears active contacts and removes its XID from selected.
	p.xi.dispatchTouch(w, &begin)
	beforeClose := len(r.pointers)
	w.Close()
	if len(r.pointers) != beforeClose || len(p.xi.touch.contacts) != 0 || p.xi.touch.isSelected(w.id) {
		t.Fatalf("Close must silently clear touch state and selected XID: pointers=%d contacts=%d selected=%v",
			len(r.pointers)-beforeClose, len(p.xi.touch.contacts), p.xi.touch.isSelected(w.id))
	}
}

func TestTouchCancelWindowClearsClickCounter(t *testing.T) {
	for _, tc := range []struct {
		name      string
		isPanel   bool
		isClose   bool
		trigger   func(w *window, tp *trayPanel)
		restoreFn func(w *window, tp *trayPanel)
	}{
		{
			name:    "Close",
			isClose: true,
			trigger: func(w *window, _ *trayPanel) { w.Close() },
		},
		{
			name:      "Hide",
			trigger:   func(w *window, _ *trayPanel) { w.Hide() },
			restoreFn: func(w *window, _ *trayPanel) { w.hidden = false },
		},
		{
			name:      "SetModalBlocked",
			trigger:   func(w *window, _ *trayPanel) { w.SetModalBlocked(true) },
			restoreFn: func(w *window, _ *trayPanel) { w.SetModalBlocked(false) },
		},
		{
			name:      "HidePanel",
			isPanel:   true,
			trigger:   func(_ *window, tp *trayPanel) { tp.HidePanel() },
			restoreFn: func(_ *window, tp *trayPanel) { tp.hidden = false },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, w, r := newTouchTestFixture(1)
			var tp *trayPanel
			if tc.isPanel {
				tp = &trayPanel{window: w}
				w.panel = tp
			}
			// Complete an owned tap so xi.touch.click stays armed with no active contacts.
			begin := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 20, 20, 0)
			own := makeOwnershipEvent(10, 1, w.id, 101)
			end := makeTouchEvent(xiTouchEnd, 10, 1, w.id, 110, 20, 20, 0)
			p.xi.dispatchTouch(w, &begin)
			p.xi.dispatchTouchOwnership(w, &own)
			p.xi.dispatchTouch(w, &end)
			if len(p.xi.touch.contacts) != 0 || p.xi.touch.click.window != w || !p.xi.touch.click.counter.valid {
				t.Fatalf("precondition failed: contacts=%d clickWindow=%v valid=%v",
					len(p.xi.touch.contacts), p.xi.touch.click.window, p.xi.touch.click.counter.valid)
			}

			tc.trigger(w, tp)
			if p.xi.touch.click.window != nil || p.xi.touch.click.counter.valid {
				t.Fatalf("%s must clear touch click counter: window=%v valid=%v",
					tc.name, p.xi.touch.click.window, p.xi.touch.click.counter.valid)
			}
			if tc.isClose {
				return
			}
			tc.restoreFn(w, tp)
			begin2 := makeTouchEvent(xiTouchBegin, 10, 2, w.id, 150, 20, 20, 0)
			p.xi.dispatchTouch(w, &begin2)
			if got := r.pointers[len(r.pointers)-1].Clicks; got != 1 {
				t.Fatalf("expected Clicks=1 after %s, got %d", tc.name, got)
			}
		})
	}
}

func TestTouchHideLeaveExternalDragReentrancy(t *testing.T) {
	t.Run("reentrant Activate skips endWindowGestures", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		withdrawCalls := 0
		p.x.withdrawWindow = func(uintptr, uint64, int32) int32 { withdrawCalls++; return 1 }
		p.x.setWMNormalHints = func(uintptr, uint64, *xSizeHints) {}
		w.resizable = true
		w.mapping.wmManaged = true
		w.xdnd.active = true
		w.h = &touchCallbackHandler{
			recorder: r,
			onExternalDrag: func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave {
					w.Activate()
				}
				return platform.DragNone
			},
		}
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		w.Hide()
		if w.hidden || withdrawCalls != 0 || len(p.xi.touch.contacts) != 1 || len(r.visibility) != 1 || !r.visibility[0] {
			t.Fatalf("reentrant Activate from leaveExternalDrag failed: hidden=%v withdraw=%d contacts=%d visibility=%+v",
				w.hidden, withdrawCalls, len(p.xi.touch.contacts), r.visibility)
		}
	})

	t.Run("ABA Activate then Hide exits by generation mismatch", func(t *testing.T) {
		p, w, r := newTouchTestFixture(1)
		withdrawCalls := 0
		p.x.withdrawWindow = func(uintptr, uint64, int32) int32 { withdrawCalls++; return 1 }
		p.x.setWMNormalHints = func(uintptr, uint64, *xSizeHints) {}
		w.resizable = true
		w.mapping.wmManaged = true
		w.xdnd.active = true
		w.h = &touchCallbackHandler{
			recorder: r,
			onExternalDrag: func(e platform.ExternalDragEvent) platform.DragOperation {
				if e.Kind == platform.ExternalDragLeave {
					w.Activate()
					w.Hide()
				}
				return platform.DragNone
			},
		}
		b := makeTouchEvent(xiTouchBegin, 10, 1, w.id, 100, 10, 10, 0)
		p.xi.dispatchTouch(w, &b)
		w.Hide()
		if !w.hidden || withdrawCalls != 1 || len(p.xi.touch.contacts) != 0 || len(r.visibility) != 2 || !r.visibility[0] || r.visibility[1] {
			t.Fatalf("ABA from leaveExternalDrag failed: hidden=%v withdraw=%d contacts=%d visibility=%+v",
				w.hidden, withdrawCalls, len(p.xi.touch.contacts), r.visibility)
		}
	})
}
