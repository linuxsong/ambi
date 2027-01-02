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

	// Reentrant Close from SetModalBlocked(true) completes paired terminal events before Closed,
	// delivers zero pointer events after Closed, and never double-cancels.
	p2 := &plat{windows: make(map[uintptr]*window)}
	h2 := &win32PointerSpyHandler{}
	var w2 *window
	h2.onPointer = func(e platform.PointerEvent) {
		if h2.closedCount != 0 {
			t.Errorf("pointer event %v delivered after Closed", e.Phase)
		}
		if e.Phase == platform.PointerCancel && !w2.closed {
			w2.Close()
		}
	}
	w2 = &window{p: p2, h: h2, hidden: true}
	seedActiveTouch(w2, 3)
	seedActiveTouch(w2, 4)
	w2.SetModalBlocked(true)
	if h2.closedCount != 1 || len(h2.pointers) != 4 || len(w2.pointers.entries) != 0 ||
		h2.pointers[0].Phase != platform.PointerCancel || h2.pointers[1].Phase != platform.PointerLeave ||
		h2.pointers[2].Phase != platform.PointerCancel || h2.pointers[3].Phase != platform.PointerLeave {
		t.Fatalf("modal block reentrant close: closed=%d events=%+v active=%d, want 1 / [Cancel Leave Cancel Leave] / 0",
			h2.closedCount, h2.pointers, len(w2.pointers.entries))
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

	const waActive uintptr = 1

	hDeact := &win32PointerSpyHandler{}
	hostDeact := &webHost{webAltTap: true}
	wDeact := &window{
		p:            p,
		h:            hDeact,
		hwnd:         0x1234,
		ready:        true,
		focused:      true,
		webHosts:     map[string]*webHost{"a": hostDeact},
		webFocused:   hostDeact,
		webMenuFocus: menuWebFocusBorrowed,
		webMenuReq:   webMenuRequest{seq: 1, host: hostDeact},
		webKeys:      map[uint32]webKey{1: {name: "a"}},
		webTabUp:     true,
	}
	seedActiveTouch(wDeact, 12)
	if !wDeact.handleActivate(waInactive, 0) {
		t.Fatal("handleActivate unexpectedly returned false")
	}
	if len(hDeact.pointers) != 2 || hDeact.pointers[0].Phase != platform.PointerCancel || hDeact.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("WA_INACTIVE cancel events = %+v", hDeact.pointers)
	}
	if wDeact.focused || len(hDeact.focus) != 1 || hDeact.focus[0] ||
		wDeact.webMenuFocus != menuWebFocusIdle || wDeact.webMenuReq.seq != 0 ||
		hostDeact.webAltTap || wDeact.webKeys != nil || wDeact.webTabUp {
		t.Fatalf("WA_INACTIVE did not finish webActivation(false): focused=%v focus=%v menuFocus=%v seq=%d altTap=%v keys=%v tabUp=%v",
			wDeact.focused, hDeact.focus, wDeact.webMenuFocus, wDeact.webMenuReq.seq, hostDeact.webAltTap, wDeact.webKeys, wDeact.webTabUp)
	}

	// Reentrant WA_ACTIVE during cancel must suppress the stale outer webActivation(false).
	pReAct := &plat{windows: make(map[uintptr]*window)}
	hReAct := &win32PointerSpyHandler{}
	hostReAct := &webHost{webAltTap: true}
	wReAct := &window{
		p:            pReAct,
		h:            hReAct,
		hwnd:         0x1234,
		ready:        true,
		focused:      true,
		webHosts:     map[string]*webHost{"a": hostReAct},
		webFocused:   hostReAct,
		webMenuFocus: menuWebFocusBorrowed,
		webMenuReq:   webMenuRequest{seq: 1, host: hostReAct},
		webKeys:      map[uint32]webKey{1: {name: "a"}},
		webTabUp:     true,
	}
	hReAct.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			if !wReAct.handleActivate(waActive, 0) {
				t.Error("reentrant WA_ACTIVE handleActivate returned false")
			}
		}
	}
	seedActiveTouch(wReAct, 13)
	if wReAct.handleActivate(waInactive, 0) {
		t.Fatal("stale WA_INACTIVE handleActivate should return false after reentrant WA_ACTIVE")
	}
	if len(hReAct.pointers) != 2 || hReAct.pointers[0].Phase != platform.PointerCancel || hReAct.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("reentrant WA_ACTIVE cancel events = %+v", hReAct.pointers)
	}
	if len(pReAct.queue) != 1 || !wReAct.focused || len(hReAct.focus) != 0 ||
		wReAct.webMenuFocus != menuWebFocusBorrowed || wReAct.webMenuReq.seq != 1 ||
		!hostReAct.webAltTap || len(wReAct.webKeys) != 1 || !wReAct.webTabUp {
		t.Fatalf("stale webActivation(false) cleared reactivated state: queue=%d focused=%v focus=%v menuFocus=%v seq=%d altTap=%v keys=%v tabUp=%v",
			len(pReAct.queue), wReAct.focused, hReAct.focus, wReAct.webMenuFocus, wReAct.webMenuReq.seq, hostReAct.webAltTap, wReAct.webKeys, wReAct.webTabUp)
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

	// dispatchPenSteps stops before step 2 via penStepIndex when step 1 mutates entry state without blocking the window.
	hMutate := &win32PointerSpyHandler{}
	wMutate := &window{p: p, h: hMutate, ready: true}
	hMutate.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerDown && len(wMutate.pointers.entries) > 0 {
			wMutate.pointers.entries[0].buttons = platform.PointerButtonsSecondary
		}
	}
	penMutate := pen
	penMutate.pointerInfo.pointerID = 21
	wMutate.dispatchPenSteps(21, &penMutate, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if len(hMutate.pointers) != 1 || wMutate.pointerInputBlocked() {
		t.Fatalf("dispatchPenSteps should abort via penStepIndex when unblocked state changes: %+v", hMutate.pointers)
	}

	// WM_CANCELMODE without closing clears altTap and delivers [Cancel, Leave].
	hCancelOpen := &win32PointerSpyHandler{}
	wCancelOpen := &window{p: p, h: hCancelOpen, ready: true, altTap: true}
	seedActiveTouch(wCancelOpen, 30)
	resOpen := wCancelOpen.handle(wmCancelMode, 0, 0)
	if resOpen != 0 || wCancelOpen.altTap || wCancelOpen.closed || len(hCancelOpen.pointers) != 2 ||
		hCancelOpen.pointers[0].Phase != platform.PointerCancel || hCancelOpen.pointers[1].Phase != platform.PointerLeave ||
		len(wCancelOpen.pointers.entries) != 0 {
		t.Fatalf("wmCancelMode open result: res=%d altTap=%v closed=%v events=%+v active=%d",
			resOpen, wCancelOpen.altTap, wCancelOpen.closed, hCancelOpen.pointers, len(wCancelOpen.pointers.entries))
	}

	// WM_CANCELMODE whose cancel callback closes the window finishes paired [Cancel, Leave]
	// before Closed, delivers zero events after Closed, and returns 0.
	_ = withStubDestroyWindow(t)
	hCancelClose := &win32PointerSpyHandler{}
	var wCancelClose *window
	hCancelClose.onPointer = func(e platform.PointerEvent) {
		if hCancelClose.closedCount != 0 {
			t.Errorf("pointer event %v delivered after Closed", e.Phase)
		}
		if e.Phase == platform.PointerCancel && !wCancelClose.closed {
			wCancelClose.Close()
		}
	}
	wCancelClose = &window{p: p, h: hCancelClose, ready: true, altTap: true}
	seedActiveTouch(wCancelClose, 31)
	resClose := wCancelClose.handle(wmCancelMode, 0, 0)
	if resClose != 0 || wCancelClose.altTap || !wCancelClose.closed || hCancelClose.closedCount != 1 ||
		len(hCancelClose.pointers) != 2 || hCancelClose.pointers[0].Phase != platform.PointerCancel ||
		hCancelClose.pointers[1].Phase != platform.PointerLeave || len(wCancelClose.pointers.entries) != 0 {
		t.Fatalf("wmCancelMode close result: res=%d altTap=%v closed=%v closedCount=%d events=%+v active=%d",
			resClose, wCancelClose.altTap, wCancelClose.closed, hCancelClose.closedCount, hCancelClose.pointers, len(wCancelClose.pointers.entries))
	}

	// handoffNCPointer returns (0, true) when Leave callback closes the window or clears ncCapture.
	for _, tc := range []struct {
		name   string
		mutate func(*window)
	}{
		{name: "close", mutate: func(w *window) { w.Close() }},
		{name: "clearNCCapture", mutate: func(w *window) { w.ncCapture = false }},
	} {
		t.Run("handoff_"+tc.name, func(t *testing.T) {
			hp := &win32PointerSpyHandler{}
			hw := &window{p: p, h: hp, ready: true}
			hw.buttons = platform.PointerButtonsPrimary
			hw.ncCapture = true
			hp.onPointer = func(e platform.PointerEvent) {
				if e.Phase == platform.PointerLeave {
					tc.mutate(hw)
				}
			}
			seedHoveringPen(hw, 31)
			if r, ok := hw.handoffNCPointer(31, time.Time{}); !ok || r != 0 {
				t.Fatalf("handoffNCPointer(%s) = (%d, %v), want (0, true)", tc.name, r, ok)
			}
		})
	}

	// prepareSystemMenu cancels active pointers and aborts when the callback hides or blocks the window.
	for _, tc := range []struct {
		name   string
		mutate func(*window)
		want   bool
	}{
		{name: "staysOpen", mutate: func(*window) {}, want: true},
		{name: "hides", mutate: func(w *window) { w.hidden = true }, want: false},
		{name: "blocks", mutate: func(w *window) { w.modalBlocked = true }, want: false},
	} {
		t.Run("prepareSystemMenu_"+tc.name, func(t *testing.T) {
			mp := &win32PointerSpyHandler{}
			mw := &window{p: p, h: mp, ready: true}
			mp.onPointer = func(e platform.PointerEvent) {
				if e.Phase == platform.PointerCancel {
					tc.mutate(mw)
				}
			}
			seedActiveTouch(mw, 32)
			canShow := func() bool { return !mw.closed && !mw.hidden && !mw.modalBlocked }
			if got := mw.prepareSystemMenu(canShow); got != tc.want {
				t.Fatalf("prepareSystemMenu(%s) = %v, want %v", tc.name, got, tc.want)
			}
			if len(mp.pointers) != 2 || mp.pointers[0].Phase != platform.PointerCancel || mp.pointers[1].Phase != platform.PointerLeave {
				t.Fatalf("prepareSystemMenu(%s) events = %+v", tc.name, mp.pointers)
			}
		})
	}
}

func TestWin32GetPointerTypeFailureCancelsTrackedOnly(t *testing.T) {
	if !probePointerAPIs() {
		t.Skip("WM_POINTER APIs unavailable")
	}
	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32PointerSpyHandler{}
	w := &window{p: p, h: h, ready: true}
	const bogusOSID uint32 = 0xffff
	if res, ok := w.handlePointerMessage(wmPointerUpdate, uintptr(bogusOSID), 0); ok || res != 0 {
		t.Fatalf("inactive bogus osID = (%d, %v), want (0, false)", res, ok)
	}
	seedActiveTouch(w, bogusOSID)
	if res, ok := w.handlePointerMessage(wmPointerUpdate, uintptr(bogusOSID), 0); !ok || res != 0 {
		t.Fatalf("active bogus osID = (%d, %v), want (0, true)", res, ok)
	}
	if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerCancel ||
		h.pointers[1].Phase != platform.PointerLeave || w.pointers.hasActive(bogusOSID) {
		t.Fatalf("unexpected GetPointerType failure events: %+v active=%v", h.pointers, w.pointers.hasActive(bogusOSID))
	}
}

func TestWin32PointerBatchReentrantCloseAndModalBlock(t *testing.T) {
	_ = withStubDestroyWindow(t)

	// (a) touchUp first event (PointerUp) reentrantly calls Close(): retire() drains the
	// half-retired entry so PointerLeave arrives before Handler.Closed without duplicating Leave.
	p1 := &plat{windows: make(map[uintptr]*window)}
	h1 := &win32PointerSpyHandler{}
	var w1 *window
	h1.onPointer = func(e platform.PointerEvent) {
		if h1.closedCount != 0 {
			t.Errorf("pointer event %v delivered after Closed", e.Phase)
		}
		if e.Phase == platform.PointerUp && !w1.closed {
			w1.Close()
		}
	}
	w1 = &window{p: p1, h: h1}
	seedActiveTouch(w1, 1)
	ti1 := pointerTouchInfo{pointerInfo: pointerInfo{pointerType: ptTouch, pointerID: 1}}
	bUp := w1.pointers.handleTouch(&ti1, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 12, y: 24}, scale: 1})
	w1.dispatchPointerBatch(&bUp)
	if h1.closedCount != 1 || len(h1.pointers) != 2 || len(w1.pointers.entries) != 0 ||
		h1.pointers[0].Phase != platform.PointerUp || h1.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("touchUp reentrant Close = (closed=%d events=%+v active=%d), want 1/[Up Leave]/0",
			h1.closedCount, h1.pointers, len(w1.pointers.entries))
	}

	// (b) cancelByOSID/retireAt first event (PointerCancel) reentrantly calls Close():
	// PointerLeave arrives before Handler.Closed without duplicating Leave.
	p2 := &plat{windows: make(map[uintptr]*window)}
	h2 := &win32PointerSpyHandler{}
	var w2 *window
	h2.onPointer = func(e platform.PointerEvent) {
		if h2.closedCount != 0 {
			t.Errorf("pointer event %v delivered after Closed", e.Phase)
		}
		if e.Phase == platform.PointerCancel && !w2.closed {
			w2.Close()
		}
	}
	w2 = &window{p: p2, h: h2}
	seedActiveTouch(w2, 2)
	bCancel := w2.pointers.cancelByOSID(2, 0, time.Time{})
	w2.dispatchPointerBatch(&bCancel)
	if h2.closedCount != 1 || len(h2.pointers) != 2 || len(w2.pointers.entries) != 0 ||
		h2.pointers[0].Phase != platform.PointerCancel || h2.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("cancelByOSID reentrant Close = (closed=%d events=%+v active=%d), want 1/[Cancel Leave]/0",
			h2.closedCount, h2.pointers, len(w2.pointers.entries))
	}

	// (c) touchUp first event reentrantly calls SetModalBlocked(true): SetModalBlocked drains
	// the half-retired Leave once, and dispatchPointerBatch skips the duplicate batch Leave.
	p3 := &plat{windows: make(map[uintptr]*window)}
	h3 := &win32PointerSpyHandler{}
	var w3 *window
	h3.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerUp {
			w3.SetModalBlocked(true)
		}
	}
	w3 = &window{p: p3, h: h3}
	seedActiveTouch(w3, 3)
	ti3 := pointerTouchInfo{pointerInfo: pointerInfo{pointerType: ptTouch, pointerID: 3}}
	bModal := w3.pointers.handleTouch(&ti3, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 15, y: 30}, scale: 1})
	w3.dispatchPointerBatch(&bModal)
	if len(h3.pointers) != 2 || len(w3.pointers.entries) != 0 ||
		h3.pointers[0].Phase != platform.PointerUp || h3.pointers[1].Phase != platform.PointerLeave {
		t.Fatalf("touchUp reentrant SetModalBlocked = (events=%+v active=%d), want [Up Leave]/0",
			h3.pointers, len(w3.pointers.entries))
	}

	// (d) First event panic in a pendingLeaveID batch still consumes pendingLeaveID,
	// delivers terminal PointerLeave, removes the entry, and rethrows the first panic.
	p4 := &plat{windows: make(map[uintptr]*window)}
	h4 := &win32PointerSpyHandler{}
	h4.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerUp {
			panic("batch_first_up_boom")
		}
	}
	w4 := &window{p: p4, h: h4}
	seedActiveTouch(w4, 4)
	ti4 := pointerTouchInfo{pointerInfo: pointerInfo{pointerType: ptTouch, pointerID: 4}}
	bPanic := w4.pointers.handleTouch(&ti4, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 18, y: 36}, scale: 1})
	var pvBatch any
	func() {
		defer func() { pvBatch = recover() }()
		w4.dispatchPointerBatch(&bPanic)
	}()
	if pvBatch != "batch_first_up_boom" {
		t.Fatalf("dispatchPointerBatch panic = %v, want batch_first_up_boom", pvBatch)
	}
	if len(w4.pointers.entries) != 0 || len(h4.pointers) != 2 ||
		h4.pointers[0].Phase != platform.PointerUp || h4.pointers[1].Phase != platform.PointerLeave || p4.uiBusy != 0 {
		t.Fatalf("first-event panic left dirty batch state: entries=%d events=%+v uiBusy=%d",
			len(w4.pointers.entries), h4.pointers, p4.uiBusy)
	}

	// (e) Nested same-osID pen down and hover during a half-retired pen's PointerUp
	// first retire the leaving pen with [Leave] and start a fresh pen session with a new PointerID.
	p5 := &plat{windows: make(map[uintptr]*window)}
	h5 := &win32PointerSpyHandler{}
	w5 := &window{p: p5, h: h5}
	penDown := pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:      ptPen,
			pointerID:        50,
			pointerFlags:     pointerFlagInRange | pointerFlagInContact | pointerFlagFirstButton,
			buttonChangeType: pointerChangeFirstButtonDown,
		},
	}
	penUpOut := pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:      ptPen,
			pointerID:        50,
			pointerFlags:     0,
			buttonChangeType: pointerChangeFirstButtonUp,
		},
	}
	penHover := pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:  ptPen,
			pointerID:    50,
			pointerFlags: pointerFlagInRange,
		},
	}
	w5.dispatchPenSteps(50, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 10}, scale: 1})
	oldPenID := h5.pointers[0].PointerID
	nestedRan := false
	h5.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerUp && !nestedRan {
			nestedRan = true
			// Reentrant hover on same osID while old pen is half-retired (leaving == true)
			// must retire old pen via preparePenTransition before opening a new hover session.
			if !w5.preparePenTransition(wmPointerUpdate, 50, penHover.pointerInfo.pointerFlags, 0, time.Time{}) {
				t.Error("preparePenTransition(hover) failed unexpectedly")
				return
			}
			w5.dispatchPenSteps(50, &penHover, win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 20, y: 20}, scale: 1})
		}
	}
	w5.dispatchPenSteps(50, &penUpOut, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 12, y: 12}, scale: 1})
	if !nestedRan || len(h5.pointers) != 4 ||
		h5.pointers[1].Phase != platform.PointerUp || h5.pointers[1].PointerID != oldPenID ||
		h5.pointers[2].Phase != platform.PointerLeave || h5.pointers[2].PointerID != oldPenID ||
		h5.pointers[3].Phase != platform.PointerMove || h5.pointers[3].PointerID == oldPenID {
		t.Fatalf("nested same-osID hover on leaving pen = %+v (oldID=%d), want [Down Up Leave(old) Move(new)]",
			h5.pointers, oldPenID)
	}

	// (f) Nested same-osID wmPointerDown during a half-retired pen's PointerUp retires
	// the leaving pen with [Leave] first, starts a fresh pen Down with a new PointerID,
	// and never emits a duplicate Leave when the outer batch resumes.
	p6 := &plat{windows: make(map[uintptr]*window)}
	h6 := &win32PointerSpyHandler{}
	w6 := &window{p: p6, h: h6}
	w6.dispatchPenSteps(50, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 10}, scale: 1})
	oldDownID := h6.pointers[0].PointerID
	nestedDownRan := false
	h6.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerUp && !nestedDownRan {
			nestedDownRan = true
			if !w6.preparePenTransition(wmPointerDown, 50, penDown.pointerInfo.pointerFlags, 0, time.Time{}) {
				t.Error("preparePenTransition(wmPointerDown) failed unexpectedly")
				return
			}
			w6.dispatchPenSteps(50, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 22, y: 22}, scale: 1})
		}
	}
	w6.dispatchPenSteps(50, &penUpOut, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 12, y: 12}, scale: 1})
	if !nestedDownRan || len(h6.pointers) != 4 ||
		h6.pointers[1].Phase != platform.PointerUp || h6.pointers[1].PointerID != oldDownID ||
		h6.pointers[2].Phase != platform.PointerLeave || h6.pointers[2].PointerID != oldDownID ||
		h6.pointers[3].Phase != platform.PointerDown || h6.pointers[3].PointerID == oldDownID {
		t.Fatalf("nested same-osID down on leaving pen = %+v (oldID=%d), want [Down Up Leave(old) Down(new)]",
			h6.pointers, oldDownID)
	}
}
