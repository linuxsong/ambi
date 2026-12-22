package win32

import (
	"testing"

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

func TestWin32PointerLifecycleCancelAndReentrancy(t *testing.T) {
	_ = withStubDestroyWindow(t)

	// Reentrant Close from the first PointerCancel during Close must not double-cancel or double-close.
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
	if h1.closedCount != 1 || len(h1.pointers) != 2 || len(w1.pointers.entries) != 0 {
		t.Fatalf("close cancel: closed=%d events=%d active=%d, want 1/2/0", h1.closedCount, len(h1.pointers), len(w1.pointers.entries))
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

	// WM_POINTERCAPTURECHANGED cancels only an active tracked touch/pen and passes unknown IDs through.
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
	if len(h3.pointers) != 1 || h3.pointers[0].Phase != platform.PointerCancel || w3.pointers.hasActive(5) {
		t.Fatalf("unexpected capture change result: %+v active=%v", h3.pointers, w3.pointers.hasActive(5))
	}
}
