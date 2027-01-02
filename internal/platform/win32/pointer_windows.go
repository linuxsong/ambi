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
			procGetPointerTouchInfo.Find() == nil &&
			procGetPointerPenInfo.Find() == nil &&
			procGetMessageExtraInfo.Find() == nil
	})
	return pointerAPIsAvail
}

func (w *window) pointerInputBlocked() bool {
	return w.closed || w.hidden || w.modalBlocked
}

// suppressMouseMessage drops residual OS-synthesized client WM_MOUSE* events
// originated by touch or pen input while WM_POINTER handling is active.
// Non-client mouse messages and client move/up messages during an active
// non-client capture are preserved so overlay title bars keep native drag,
// resize, and caption buttons working under touch and pen input.
func (w *window) suppressMouseMessage(m uint32) (uintptr, bool) {
	if !probePointerAPIs() {
		return 0, false
	}
	var ret uintptr
	switch m {
	case wmMouseMove, wmLButtonUp, wmRButtonUp, wmMButtonUp:
		if w.ncCapture {
			return 0, false
		}
		ret = 0
	case wmLButtonDown, wmRButtonDown, wmMButtonDown:
		ret = 0
	case wmXButtonUp:
		if w.ncCapture {
			return 0, false
		}
		ret = 1
	case wmXButtonDown:
		ret = 1
	default:
		return 0, false
	}
	if !isSynthesizedMouseExtraInfo(call(procGetMessageExtraInfo)) {
		return 0, false
	}
	return ret, true
}

func shouldEarlyHandoffNCPointer(pt, m uint32) bool {
	if pt == ptTouch {
		return m == wmPointerUpdate || m == wmPointerUp || m == wmPointerLeave
	}
	return pt == ptPen && (m == wmPointerUp || m == wmPointerLeave)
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
		if w.pointers.hasActive(osID) {
			w.cancelPointerByOSID(osID, postedTime())
			return 0, true
		}
		return 0, false
	}
	if !shouldHandlePointerType(pt) {
		return 0, false
	}
	if w.pointerInputBlocked() {
		w.cancelPointerByOSID(osID, postedTime())
		return 0, true
	}
	if pt == ptTouch && m == wmPointerEnter {
		return 0, true
	}
	if w.ncCapture && !w.pointers.hasActiveContact(osID) && shouldEarlyHandoffNCPointer(pt, m) {
		var at time.Time
		if w.pointers.hasActive(osID) {
			at = postedTime()
		}
		return w.handoffNCPointer(osID, at)
	}
	msgTime := uint32(call(procGetMessageTime))
	at := postedTime()
	mods := w.mods()
	if pt == ptTouch {
		return w.handleTouchPointerMessage(m, osID, msgTime, mods, at)
	}
	return w.handlePenPointerMessage(m, osID, msgTime, mods, at)
}

func (w *window) handleTouchPointerMessage(m, osID, msgTime uint32, mods platform.Modifiers, at time.Time) (uintptr, bool) {
	var info pointerTouchInfo
	if call(procGetPointerTouchInfo, uintptr(osID), uintptr(unsafe.Pointer(&info))) == 0 {
		w.cancelPointerByOSIDWithMods(osID, mods, at)
		return 0, true
	}
	pi := &info.pointerInfo
	clientPt := w.clientPoint(pi.ptPixelLocation)
	dpi := w.dpi
	scale := scaleForDPI(dpi)
	if m == wmPointerDown && !w.preparePointerDownTransition(osID, platform.PointerTouch, pi.pointerFlags, mods, at) {
		return 0, true
	}
	in := win32PointerInput{msg: m, clientPt: clientPt, scale: scale, mods: mods, msgTime: msgTime, at: at}
	if m == wmPointerDown {
		fillPointerClickMetrics(&in, dpi)
	}
	batch := w.pointers.handleTouch(&info, in)
	w.dispatchPointerBatch(&batch)
	return 0, true
}

func (w *window) handlePenPointerMessage(m, osID, msgTime uint32, mods platform.Modifiers, at time.Time) (uintptr, bool) {
	var info pointerPenInfo
	if call(procGetPointerPenInfo, uintptr(osID), uintptr(unsafe.Pointer(&info))) == 0 {
		w.cancelPointerByOSIDWithMods(osID, mods, at)
		return 0, true
	}
	pi := &info.pointerInfo
	clientPt := w.clientPoint(pi.ptPixelLocation)
	dpi := w.dpi
	scale := scaleForDPI(dpi)
	if w.ncCapture && !w.pointers.hasActiveContact(osID) && m == wmPointerUpdate && penWantsContact(pi.pointerFlags, info.penFlags) {
		return w.handoffNCPointer(osID, at)
	}
	if !w.preparePenTransition(m, osID, pi.pointerFlags, mods, at) {
		return 0, true
	}
	in := win32PointerInput{msg: m, clientPt: clientPt, scale: scale, mods: mods, msgTime: msgTime, at: at}
	if m == wmPointerDown || (m == wmPointerUpdate && w.pointers.penUpdateNeedsClickMetrics(osID, pi.pointerFlags, info.penFlags)) {
		fillPointerClickMetrics(&in, dpi)
	}
	w.dispatchPenSteps(osID, &info, in)
	return 0, true
}

func (w *window) preparePointerDownTransition(osID uint32, expectedType platform.PointerType, flags uint32, mods platform.Modifiers, at time.Time) bool {
	if flags&pointerFlagCanceled != 0 {
		w.cancelPointerByOSIDWithMods(osID, mods, at)
		return false
	}
	if !w.preparePointerDown() {
		return false
	}
	w.retireConflictingPointer(osID, expectedType, mods, at)
	return !w.pointerInputBlocked() && !w.pointers.hasDownConflict(osID, expectedType)
}

func (w *window) preparePenTransition(m, osID, flags uint32, mods platform.Modifiers, at time.Time) bool {
	if m == wmPointerDown {
		return w.preparePointerDownTransition(osID, platform.PointerPen, flags, mods, at)
	}
	if (m == wmPointerEnter || m == wmPointerUpdate) && w.pointers.hasPenHoverConflict(osID) {
		w.retireConflictingPointer(osID, platform.PointerPen, mods, at)
		return !w.pointerInputBlocked() && !w.pointers.hasPenHoverConflict(osID)
	}
	return true
}

func (w *window) handoffNCPointer(osID uint32, at time.Time) (uintptr, bool) {
	if w.pointers.hasActive(osID) {
		w.cancelPointerByOSID(osID, at)
		if w.closed || !w.ncCapture {
			return 0, true
		}
	}
	return 0, false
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
	return !w.pointerInputBlocked()
}

func (w *window) retireConflictingPointer(osID uint32, expectedType platform.PointerType, mods platform.Modifiers, at time.Time) {
	batch := w.pointers.retireConflictingPointer(osID, expectedType, mods, at)
	w.dispatchPointerBatch(&batch)
}

func fillPointerClickMetrics(in *win32PointerInput, dpi uint32) {
	in.doubleClickMS = uint32(call(procGetDoubleClickTime))
	in.slopX = systemMetric(smCXDoubleClk, dpi)
	in.slopY = systemMetric(smCYDoubleClk, dpi)
}

func (w *window) cancelPointerByOSIDWithMods(osID uint32, mods platform.Modifiers, at time.Time) {
	batch := w.pointers.cancelByOSID(osID, mods, at)
	w.dispatchPointerBatch(&batch)
}

func (w *window) cancelPointerByOSID(osID uint32, at time.Time) {
	w.cancelPointerByOSIDWithMods(osID, w.mods(), at)
}

func (w *window) dispatchPenSteps(osID uint32, info *pointerPenInfo, in win32PointerInput) {
	for range 2 {
		res := w.pointers.stepPen(info, in)
		w.dispatchPointerBatch(&res.batch)
		if !res.more || w.pointerInputBlocked() {
			return
		}
		if _, ok := w.pointers.penStepIndex(osID, res.trackedID, res.expectedButtons); !ok {
			return
		}
	}
}

func (w *window) dispatchPointerEvent(ev platform.PointerEvent) {
	w.p.enterUI()
	defer w.p.leaveUI()
	w.h.Pointer(ev)
}

func (w *window) dispatchPointerBatch(batch *win32PointerBatch) {
	var firstPanic any
	for i := range batch.n {
		ev := batch.events[i]
		if w.closed {
			break
		}
		if ev.Phase == platform.PointerLeave && batch.pendingLeaveID != 0 && ev.PointerID == batch.pendingLeaveID {
			if !w.pointers.consumePendingLeave(batch.pendingLeaveID) {
				continue
			}
		}
		isTerminal := ev.Phase == platform.PointerCancel || ev.Phase == platform.PointerLeave
		if !isTerminal && (w.hidden || w.modalBlocked) {
			break
		}
		if batch.pendingLeaveID != 0 {
			firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
				w.dispatchPointerEvent(ev)
			}))
		} else {
			w.dispatchPointerEvent(ev)
		}
	}
	if firstPanic != nil {
		panic(firstPanic)
	}
}

// cancelAllPointers retires every active touch and pen session one terminal
// event at a time, mutating entry state before each callback so a reentrant or
// panicking handler never duplicates an already-delivered event and a retry
// continues cleanly from the remaining terminal events. When called from retire
// (closing == true), all pending events are still delivered before Handler.Closed
// runs; otherwise dispatch stops if a callback closes the window reentrantly.
func (w *window) cancelAllPointers(closing bool) {
	if len(w.pointers.entries) == 0 {
		return
	}
	for {
		if !closing && w.closed {
			return
		}
		ev, ok := w.pointers.popNextTerminalEvent(w.mods())
		if !ok {
			return
		}
		w.dispatchPointerEvent(ev)
	}
}

// cancelAllPointersRecover drains all pending terminal pointer events like
// cancelAllPointers, isolating per-event handler panics so teardown paths
// always finish retiring every pointer and window resource before rethrowing
// the first panic.
func (w *window) cancelAllPointersRecover(closing bool) any {
	if len(w.pointers.entries) == 0 {
		return nil
	}
	var firstPanic any
	for {
		if !closing && w.closed {
			return firstPanic
		}
		ev, ok := w.pointers.popNextTerminalEvent(w.mods())
		if !ok {
			return firstPanic
		}
		firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
			w.dispatchPointerEvent(ev)
		}))
	}
}
