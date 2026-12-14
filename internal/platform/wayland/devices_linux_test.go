//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTouchPrimaryMapsToPointer(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := &inputSeat{input: &input{p: p}, mods: platform.ModShift}
	s.touchEvent(0, []uintptr{43, 100, 5, 7, 12 * 256, 10 * 256})
	s.touchEvent(0, []uintptr{44, 101, 5, 8, 14 * 256, 12 * 256})
	s.touchEvent(2, []uintptr{102, 8, 21 * 256, 20 * 256})
	s.touchEvent(2, []uintptr{103, 7, 30 * 256, 20 * 256})
	s.touchEvent(1, []uintptr{45, 104, 7})
	s.touchEvent(2, []uintptr{105, 8, 40 * 256, 20 * 256})
	s.touchEvent(1, []uintptr{46, 106, 8})

	want := []struct {
		phase   platform.PointerPhase
		button  platform.PointerButton
		buttons platform.PointerButtons
	}{
		{platform.PointerDown, platform.PointerButtonPrimary, platform.PointerButtonsPrimary},
		{platform.PointerMove, platform.PointerButtonNone, platform.PointerButtonsPrimary},
		{platform.PointerUp, platform.PointerButtonPrimary, 0},
		{platform.PointerLeave, platform.PointerButtonNone, 0},
	}
	if len(h.pointers) != len(want) {
		t.Fatalf("pointer sequence: %+v", h.pointers)
	}
	for i, e := range h.pointers {
		if e.Phase != want[i].phase || e.Type != platform.PointerTouch || !e.Primary || e.PointerID <= 0 ||
			e.Button != want[i].button || e.Buttons != want[i].buttons || e.Mods != platform.ModShift {
			t.Fatalf("pointer[%d] = %+v, want %+v", i, e, want[i])
		}
	}
	if h.pointers[0].X != 12 || h.pointers[1].X != 30 || s.serial.value != 43 {
		t.Fatalf("positions %+v, serial %v", h.pointers, s.serial)
	}
	s.touchEvent(0, []uintptr{47, 200, 5, 9, 12 * 256, 10 * 256})
	s.touchEvent(4, nil)
	if got := h.pointers[len(h.pointers)-2]; got.Phase != platform.PointerCancel || got.Button != platform.PointerButtonNone || got.Buttons != 0 || got.X != 12 || got.Y != 10 {
		t.Fatalf("cancelled release = %+v", got)
	}
	if s.directGrab != nil || len(s.contacts) != 0 || h.pointers[len(h.pointers)-1].Phase != platform.PointerLeave {
		t.Fatal("cancel retained a contact")
	}
}

func TestTouchClicksStayOnOneSurface(t *testing.T) {
	h := &inputRecorder{}
	a, b := &window{surface: 5, handler: h}, &window{surface: 6, handler: h}
	p := &Platform{windows: map[uintptr]*window{5: a, 6: b}}
	s := &inputSeat{input: &input{p: p}}
	for i, tc := range []struct {
		surface uintptr
		clicks  int
	}{{5, 1}, {5, 2}, {6, 1}, {6, 2}, {5, 1}} {
		ms := uintptr(100 + 30*i)
		h.pointers = nil
		s.touchEvent(0, []uintptr{ms, ms, tc.surface, 7, 12 * 256, 10 * 256})
		s.touchEvent(1, []uintptr{ms + 1, ms + 1, 7})
		if len(h.pointers) != 3 || h.pointers[0].Phase != platform.PointerDown ||
			h.pointers[0].Clicks != tc.clicks || h.pointers[1].Clicks != tc.clicks {
			t.Fatalf("tap %d on surface %d: %+v, want %d clicks", i, tc.surface, h.pointers, tc.clicks)
		}
	}
	s.directWindowClosed(a)
	if s.touchPoint.lastWindow != nil {
		t.Fatal("click history retained a closed window")
	}
}

func TestTabletTipMapsOnFrame(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := &inputSeat{input: &input{p: p}}
	tool := new(tabletTool)
	s.tabletToolEvent(tool, 6, []uintptr{20, 7, 5})
	s.tabletToolEvent(tool, 8, []uintptr{21})
	s.tabletToolEvent(tool, 10, []uintptr{12 * 256, 15 * 256})
	if len(h.pointers) != 0 {
		t.Fatal("tablet events before frame")
	}
	s.tabletToolEvent(tool, 18, []uintptr{100})
	s.tabletToolEvent(tool, 9, nil)
	s.tabletToolEvent(tool, 18, []uintptr{101})
	if len(h.pointers) != 3 || h.pointers[1].Phase != platform.PointerDown || h.pointers[1].Type != platform.PointerPen ||
		h.pointers[1].X != 12 || h.pointers[2].Phase != platform.PointerUp || s.serial.value != 21 {
		t.Fatalf("tablet events = %+v", h.pointers)
	}
}

func TestPinchTranslatesCumulativeScaleAndPairsPhases(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := &inputSeat{input: &input{p: p}, xPos: 17, yPos: 34, mods: platform.ModAlt}
	s.pinchEvent(1, []uintptr{0, 0, 0, 512})
	s.pinchEvent(0, []uintptr{10, 0, 5, 2})
	s.pinchEvent(1, []uintptr{1, 200, 200, 512})
	s.pinchEvent(1, []uintptr{2, 0, 0, 384})
	s.pinchEvent(2, []uintptr{11, 0, 1})
	s.pinchEvent(2, []uintptr{12, 0, 0})
	want := []platform.ScrollPhase{platform.ScrollBegin, platform.ScrollUpdate, platform.ScrollUpdate, platform.ScrollEnd}
	scale := []float32{0, 1, -.25, 0}
	if len(h.scrolls) != len(want) {
		t.Fatalf("pinch sequence = %+v", h.scrolls)
	}
	for i, e := range h.scrolls {
		if e.Phase != want[i] || e.Magnify != scale[i] || !e.Precise || !e.Pinch ||
			e.DX != 0 || e.DY != 0 || e.X != 17 || e.Y != 34 || e.Mods != platform.ModAlt {
			t.Fatalf("pinch[%d] = %+v", i, e)
		}
	}
}

func TestMouseSideButtonPreventsTouchGrabAndReleasesCleanly(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := &inputSeat{input: &input{p: p}, pointed: w, xPos: 24, yPos: 18}

	// 1. BackDown -> TouchDown -> BackUp -> TouchUp: Back press keeps directGrab blocked and BackUp delivers.
	s.pointerEvent(3, []uintptr{10, 10, 0x113, 1}) // BTN_SIDE Down
	if s.pressedButtons != platform.PointerButtonsBack || !s.mouseDown {
		t.Fatalf("BackDown state: pressed=%v mouseDown=%v", s.pressedButtons, s.mouseDown)
	}
	s.touchEvent(0, []uintptr{11, 11, 5, 7, 12 * 256, 10 * 256})
	if s.directGrab != nil || s.touchPoint.window != nil {
		t.Fatalf("TouchDown established directGrab or retained window while Back button held: grab=%+v win=%v", s.directGrab, s.touchPoint.window)
	}
	s.pointerEvent(3, []uintptr{12, 12, 0x113, 0}) // BTN_SIDE Up
	s.touchEvent(2, []uintptr{13, 7, 20 * 256, 20 * 256})
	s.touchEvent(1, []uintptr{14, 14, 7})
	if s.pressedButtons != 0 || s.mouseDown {
		t.Fatalf("BackUp left stale pressed state: pressed=%v mouseDown=%v", s.pressedButtons, s.mouseDown)
	}
	if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerDown || h.pointers[0].Button != platform.PointerButtonBack ||
		h.pointers[1].Phase != platform.PointerUp || h.pointers[1].Button != platform.PointerButtonBack || h.pointers[1].Buttons != 0 {
		t.Fatalf("BackDown/TouchDown/BackUp/TouchUp sequence = %+v", h.pointers)
	}

	// 2. Even if a directGrab is present concurrently, releasing a previously delivered mouse button still clears pressedButtons and delivers Up.
	h.pointers = nil
	s.pointerEvent(3, []uintptr{20, 20, 0x113, 1})
	s.directGrab = &s.touchPoint
	s.pointerEvent(3, []uintptr{21, 21, 0x113, 0})
	s.directGrab = nil
	if s.pressedButtons != 0 || s.mouseDown || len(h.pointers) != 2 || h.pointers[1].Phase != platform.PointerUp || h.pointers[1].Button != platform.PointerButtonBack {
		t.Fatalf("concurrent directGrab swallowed held BackUp: pressed=%v mouseDown=%v ptrs=%+v", s.pressedButtons, s.mouseDown, h.pointers)
	}
}
