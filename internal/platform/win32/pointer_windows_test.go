package win32

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PointerButtonMapping(t *testing.T) {
	cases := []struct {
		msg    uint32
		wParam uintptr
		want   platform.PointerButton
		ok     bool
	}{
		{wmLButtonDown, 0, platform.PointerButtonPrimary, true},
		{wmLButtonUp, 0, platform.PointerButtonPrimary, true},
		{wmRButtonDown, 0, platform.PointerButtonSecondary, true},
		{wmRButtonUp, 0, platform.PointerButtonSecondary, true},
		{wmMButtonDown, 0, platform.PointerButtonMiddle, true},
		{wmMButtonUp, 0, platform.PointerButtonMiddle, true},
		{wmXButtonDown, uintptr(xbutton1) << 16, platform.PointerButtonBack, true},
		{wmXButtonUp, uintptr(xbutton1) << 16, platform.PointerButtonBack, true},
		{wmXButtonDown, uintptr(xbutton2) << 16, platform.PointerButtonForward, true},
		{wmXButtonUp, uintptr(xbutton2) << 16, platform.PointerButtonForward, true},
		{wmNCXButtonDown, uintptr(xbutton1) << 16, platform.PointerButtonNone, false},
		{wmXButtonDown, 0, platform.PointerButtonNone, false},
		{wmXButtonDown, uintptr(3) << 16, platform.PointerButtonNone, false},
		{wmMouseMove, 0, platform.PointerButtonNone, false},
	}
	for _, tc := range cases {
		got, ok := win32PointerButton(tc.msg, tc.wParam)
		if ok != tc.ok || got != tc.want {
			t.Errorf("win32PointerButton(%#x, %#x) = (%v, %v), want (%v, %v)",
				tc.msg, tc.wParam, got, ok, tc.want, tc.ok)
		}
	}
}

type win32PointerSpyHandler struct {
	win32LifecycleSpyHandler
	onPointer func(platform.PointerEvent)
}

func (h *win32PointerSpyHandler) Pointer(e platform.PointerEvent) {
	h.pointers = append(h.pointers, e)
	if h.onPointer != nil {
		h.onPointer(e)
	}
}

func seedActiveTouch(w *window, osID uint32) {
	ti := pointerTouchInfo{
		pointerInfo: pointerInfo{
			pointerType:     ptTouch,
			pointerID:       osID,
			pointerFlags:    pointerFlagInContact,
			ptPixelLocation: point{x: 10, y: 20},
		},
	}
	w.pointers.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
}

func seedHoveringPen(w *window, osID uint32) {
	pen := pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:  ptPen,
			pointerID:    osID,
			pointerFlags: pointerFlagInRange,
		},
	}
	_ = w.pointers.stepPen(&pen, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 10, y: 20}, scale: 1})
}

func TestWin32PointerLifecycleCancelAndReentrancy(t *testing.T) {
	_ = withStubDestroyWindow(t)

	// Reentrant Close from the first PointerCancel during Close emits [Cancel, Leave] for both touches without double-closing.
	p1 := &plat{windows: make(map[uintptr]*window)}
	h1 := &win32PointerSpyHandler{}
	var w1 *window
	h1.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			if !w1.closed {
				t.Error("w1.closed must be true before PointerCancel runs on Close")
			}
			w1.Close()
		}
	}
	w1 = &window{p: p1, h: h1, hidden: true}
	seedActiveTouch(w1, 1)
	seedActiveTouch(w1, 2)
	w1.Close()
	w1.Close()
	if h1.closedCount != 1 || len(h1.pointers) != 4 || len(w1.pointers.entries) != 0 {
		t.Fatalf("close cancel: closed=%d events=%d active=%d, want 1/4/0", h1.closedCount, len(h1.pointers), len(w1.pointers.entries))
	}

	// Reentrant Close from SetModalBlocked(true) stops dispatching after Closed and never double-cancels.
	p2 := &plat{windows: make(map[uintptr]*window)}
	h2 := &win32PointerSpyHandler{}
	var w2 *window
	h2.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			w2.Close()
		}
	}
	w2 = &window{p: p2, h: h2, hidden: true}
	seedActiveTouch(w2, 3)
	seedActiveTouch(w2, 4)
	w2.SetModalBlocked(true)
	if h2.closedCount != 1 || len(h2.pointers) != 1 || len(w2.pointers.entries) != 0 {
		t.Fatalf("modal block reentrant close: closed=%d events=%d active=%d, want 1/1/0", h2.closedCount, len(h2.pointers), len(w2.pointers.entries))
	}

	// WM_POINTERCAPTURECHANGED emits [Cancel, Leave] for active touch and passes unknown IDs through.
	p3 := &plat{windows: make(map[uintptr]*window)}
	h3 := &win32PointerSpyHandler{}
	w3 := &window{p: p3, h: h3, hidden: true}
	seedActiveTouch(w3, 5)
	if _, ok := w3.handlePointerMessage(wmPointerCaptureChanged, 99, 0); ok {
		t.Fatal("unknown osID should pass through to DefWindowProc")
	}
	if res, ok := w3.handlePointerMessage(wmPointerCaptureChanged, 5, 0); !ok || res != 0 {
		t.Fatalf("tracked osID capture change = (%d, %v), want (0, true)", res, ok)
	}
	if len(h3.pointers) != 2 || h3.pointers[0].Phase != platform.PointerCancel ||
		h3.pointers[1].Phase != platform.PointerLeave || w3.pointers.hasActive(5) {
		t.Fatalf("unexpected capture change result: %+v active=%v", h3.pointers, w3.pointers.hasActive(5))
	}
}

func TestWin32PointerTerminalDeliveryAndNCCaptureHandoff(t *testing.T) {
	// touchUp emitting [Up, Leave] still delivers trailing Leave if Up calls Hide() or SetModalBlocked(true).
	for _, tc := range []struct {
		name   string
		mutate func(*window)
	}{
		{name: "hide", mutate: func(w *window) { w.hidden = true }},
		{name: "modal", mutate: func(w *window) { w.modalBlocked = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{windows: make(map[uintptr]*window)}
			h := &win32PointerSpyHandler{}
			w := &window{p: p, h: h}
			h.onPointer = func(e platform.PointerEvent) {
				if e.Phase == platform.PointerUp {
					tc.mutate(w)
				}
			}
			seedActiveTouch(w, 1)
			ti := pointerTouchInfo{pointerInfo: pointerInfo{pointerType: ptTouch, pointerID: 1}}
			batch := w.pointers.handleTouch(&ti, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 10, y: 20}, scale: 1})
			w.dispatchPointerBatch(&batch)
			if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerUp || h.pointers[1].Phase != platform.PointerLeave {
				t.Fatalf("trailing leave dropped on %s: %+v", tc.name, h.pointers)
			}
		})
	}

	// Hovering pen handed off during ncCapture emits [Leave] only and returns (0, false) to DefWindowProc.
	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32PointerSpyHandler{}
	w := &window{p: p, h: h}
	w.buttons = platform.PointerButtonsPrimary
	w.ncCapture = true
	seedHoveringPen(w, 7)
	if res, ok := w.handoffNCPointer(7, time.Time{}); ok || res != 0 {
		t.Fatalf("handoffNCPointer = (%d, %v), want (0, false)", res, ok)
	}
	if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerLeave || w.pointers.hasActive(7) || !w.ncCapture {
		t.Fatalf("unexpected handoff state: events=%+v active=%v ncCapture=%v", h.pointers, w.pointers.hasActive(7), w.ncCapture)
	}

	// Hide, HidePanel, WM_CANCELMODE, and WA_INACTIVE cancel active pointers cleanly.
	hHide := &win32PointerSpyHandler{}
	wHide := &window{p: p, h: hHide, ready: true}
	seedActiveTouch(wHide, 10)
	wHide.Hide()
	if len(hHide.pointers) != 2 || hHide.pointers[0].Phase != platform.PointerCancel || hHide.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("Hide cancel events = %+v", hHide.pointers)
	}

	hPanel := &win32PointerSpyHandler{}
	tp := &trayPanel{window: &window{p: p, h: hPanel, ready: true}}
	seedActiveTouch(tp.window, 11)
	tp.HidePanel()
	if len(hPanel.pointers) != 2 || hPanel.pointers[0].Phase != platform.PointerCancel || hPanel.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("HidePanel cancel events = %+v", hPanel.pointers)
	}

	hDeact := &win32PointerSpyHandler{}
	wDeact := &window{p: p, h: hDeact, ready: true}
	seedActiveTouch(wDeact, 12)
	if !wDeact.handleActivate(waInactive, 0) {
		t.Fatal("handleActivate unexpectedly closed window")
	}
	if len(hDeact.pointers) != 2 || hDeact.pointers[0].Phase != platform.PointerCancel || hDeact.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("WA_INACTIVE cancel events = %+v", hDeact.pointers)
	}

	// Chorded pen step dispatch aborts step 2 when step 1 hides the window.
	hStep := &win32PointerSpyHandler{}
	wStep := &window{p: p, h: hStep, ready: true}
	hStep.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerDown {
			wStep.hidden = true
		}
	}
	pen := pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:      ptPen,
			pointerID:        20,
			pointerFlags:     pointerFlagInRange | pointerFlagInContact | pointerFlagFirstButton | pointerFlagSecondButton,
			buttonChangeType: pointerChangeFirstButtonDown,
		},
		penFlags: penFlagBarrel,
	}
	wStep.dispatchPenSteps(20, &pen, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if len(hStep.pointers) != 1 || hStep.pointers[0].Phase != platform.PointerDown || hStep.pointers[0].Button != platform.PointerButtonPrimary {
		t.Fatalf("dispatchPenSteps should abort step 2 after Hide: %+v", hStep.pointers)
	}
}
