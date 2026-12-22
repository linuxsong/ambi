//go:build windows

package win32

import (
	"sync"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	pointerAPIsOnce  sync.Once
	pointerAPIsAvail bool
)

// probePointerAPIs dynamically probes optional WM_POINTER entry points once so
// older Windows builds fall back cleanly to legacy mouse messages without
// panicking. EnableMouseInPointer is intentionally never called.
func probePointerAPIs() bool {
	pointerAPIsOnce.Do(func() {
		pointerAPIsAvail = procGetPointerType.Find() == nil &&
			procGetPointerInfo.Find() == nil &&
			procGetPointerTouchInfo.Find() == nil &&
			procGetPointerPenInfo.Find() == nil &&
			procGetMessageExtraInfo.Find() == nil
	})
	return pointerAPIsAvail
}

// suppressMouseMessage drops residual OS-synthesized client WM_MOUSE* events
// originated by touch or pen input while WM_POINTER handling is active.
// Non-client mouse messages are never suppressed because WM_NCPOINTER* is left
// to DefWindowProc so overlay caption buttons and window dragging continue to
// work under touch and pen input.
func (w *window) suppressMouseMessage(m uint32) (uintptr, bool) {
	if !probePointerAPIs() {
		return 0, false
	}
	var ret uintptr
	switch m {
	case wmMouseMove, wmLButtonDown, wmLButtonUp, wmRButtonDown, wmRButtonUp, wmMButtonDown, wmMButtonUp:
		ret = 0
	case wmXButtonDown, wmXButtonUp:
		ret = 1
	default:
		return 0, false
	}
	if !isSynthesizedMouseExtraInfo(call(procGetMessageExtraInfo)) {
		return 0, false
	}
	return ret, true
}

// handlePointerMessage handles WM_POINTER* exclusively for PT_TOUCH and PT_PEN.
// PT_MOUSE stays on WM_MOUSE* and PT_TOUCHPAD stays on DirectManipulation via
// DefWindowProc. Handled messages return 0 without forwarding to DefWindowProc
// to suppress automatic mouse synthesis.
func (w *window) handlePointerMessage(m uint32, wParam, _ uintptr) (uintptr, bool) {
	osID := pointerIDFromWParam(wParam)
	if m == wmPointerCaptureChanged {
		return w.handlePointerCaptureChanged(osID)
	}
	if !probePointerAPIs() {
		return 0, false
	}
	var pt uint32
	if call(procGetPointerType, uintptr(osID), uintptr(unsafe.Pointer(&pt))) == 0 {
		if m == wmPointerLeave {
			return w.handlePointerCaptureChanged(osID)
		}
		return 0, false
	}
	if !shouldHandlePointerType(pt) {
		return 0, false
	}
	if w.modalBlocked {
		w.cancelPointerByOSID(osID, postedTime())
		return 0, true
	}
	if m == wmPointerDown && !w.preparePointerDown() {
		return 0, true
	}
	at := postedTime()
	if pt == ptTouch {
		return w.handleTouchPointer(m, osID, at)
	}
	return w.handlePenPointer(m, osID, at)
}

func (w *window) handlePointerCaptureChanged(osID uint32) (uintptr, bool) {
	if !w.pointers.hasActive(osID) {
		return 0, false
	}
	w.cancelPointerByOSID(osID, time.Time{})
	return 0, true
}

func (w *window) preparePointerDown() bool {
	w.altTap = false
	if w.webFocused != nil {
		w.webFocused.returnWebFocus(0)
	}
	w.commitComposition()
	return !w.closed && !w.hidden && !w.modalBlocked
}

func (w *window) handleTouchPointer(m uint32, osID uint32, at time.Time) (uintptr, bool) {
	var info pointerTouchInfo
	if call(procGetPointerTouchInfo, uintptr(osID), uintptr(unsafe.Pointer(&info))) == 0 {
		return w.handlePointerInfoFailure(osID, at)
	}
	in := w.pointerInput(m, info.pointerInfo.ptPixelLocation, at)
	batch := w.pointers.handleTouch(&info, in)
	w.dispatchPointerBatch(&batch)
	return 0, true
}

func (w *window) handlePenPointer(m uint32, osID uint32, at time.Time) (uintptr, bool) {
	var info pointerPenInfo
	if call(procGetPointerPenInfo, uintptr(osID), uintptr(unsafe.Pointer(&info))) == 0 {
		return w.handlePointerInfoFailure(osID, at)
	}
	in := w.pointerInput(m, info.pointerInfo.ptPixelLocation, at)
	batch := w.pointers.handlePen(&info, in)
	w.dispatchPointerBatch(&batch)
	return 0, true
}

func (w *window) handlePointerInfoFailure(osID uint32, at time.Time) (uintptr, bool) {
	if w.pointers.hasActive(osID) {
		w.cancelPointerByOSID(osID, at)
		return 0, true
	}
	return 0, false
}

func (w *window) pointerInput(m uint32, screenPt point, at time.Time) win32PointerInput {
	return win32PointerInput{
		msg:           m,
		clientPt:      w.clientPoint(screenPt),
		scale:         w.scale(),
		mods:          w.mods(),
		doubleClickMS: uint32(call(procGetDoubleClickTime)),
		slopX:         systemMetric(smCXDoubleClk, w.dpi),
		slopY:         systemMetric(smCYDoubleClk, w.dpi),
		at:            at,
	}
}

func (w *window) cancelPointerByOSID(osID uint32, at time.Time) {
	ev, ok := w.pointers.cancelByOSID(osID, w.mods(), at)
	if !ok {
		return
	}
	w.p.enterUI()
	w.h.Pointer(ev)
	w.p.leaveUI()
}

func (w *window) dispatchPointerBatch(batch *win32PointerBatch) {
	for i := range batch.n {
		if w.closed {
			return
		}
		w.p.enterUI()
		w.h.Pointer(batch.events[i])
		w.p.leaveUI()
	}
}

// cancelAllPointers retires every active touch and pen session before invoking
// any callback. When called from retire (closing == true), all drained events
// are still delivered before Handler.Closed runs; otherwise dispatch stops if
// a callback closes the window reentrantly.
func (w *window) cancelAllPointers(closing bool) {
	if len(w.pointers.entries) == 0 {
		return
	}
	var buf [8]platform.PointerEvent
	events := w.pointers.drainAll(buf[:0], w.mods(), time.Time{})
	for i := range events {
		if !closing && w.closed {
			return
		}
		w.p.enterUI()
		w.h.Pointer(events[i])
		w.p.leaveUI()
	}
}
