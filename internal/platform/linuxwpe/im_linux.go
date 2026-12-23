//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// imContext wraps our pure-Go WebKitInputMethodContext subclass bound to one
// WebKitWebView so Wayland text-input-v3 and X11 XIM compositions/commits flow
// through ui's single text-input pipeline into page editable elements.
type imContext struct {
	rt   *Runtime
	host *webViewHost
	obj  uintptr

	// Preedit state exposed to WebKit's get_preedit vfunc.
	inPreedit        bool
	currentPreedit   string
	currentCursorPos uint32
	underlineStart   uint32
	underlineEnd     uint32

	// Editable state reported to ui via WebViewEventTextInput.
	focused   bool
	caret     platform.Rect
	hasCaret  bool
	lastSent  platform.WebViewTextInput
	sentState bool
}

var (
	imMu        sync.Mutex
	imByObj     = make(map[uintptr]*imContext)
	imClassBase uintptr
	imClassSize uint32
	imVTable    struct {
		once           sync.Once
		classInit      uintptr
		setEnable      uintptr
		getPreedit     uintptr
		filterKey      uintptr
		notifyFocusIn  uintptr
		notifyFocusOut uintptr
		notifyCursor   uintptr
		notifySurr     uintptr
		reset          uintptr
	}
)

func withLiveIM(ctx uintptr, fn func(*imContext)) {
	imMu.Lock()
	st := imByObj[ctx]
	imMu.Unlock()
	if !st.liveNative() {
		return
	}
	h := st.host
	h.beginNative()
	defer h.endNative()
	fn(st)
}

func rollbackPreedit(rt *Runtime, textPtr, listPtr, ulPtr, outTextPtr, outUnderlinesPtr, outCursorPtr uintptr) {
	if textPtr != 0 && rt.gFree != nil {
		rt.gFree(textPtr)
	}
	if listPtr != 0 && rt.gListFree != nil {
		rt.gListFree(listPtr)
	}
	if ulPtr != 0 && rt.webkitIMUnderlineFree != nil {
		rt.webkitIMUnderlineFree(ulPtr)
	}
	clearPreeditOutputs(outTextPtr, outUnderlinesPtr, outCursorPtr)
}

func fillPreeditOutputs(st *imContext, outTextPtr, outUnderlinesPtr, outCursorPtr uintptr) {
	rt := st.rt
	var textPtr, listPtr, ulPtr uintptr
	if outTextPtr != 0 && rt.gStrdup != nil {
		textPtr = rt.gStrdup(st.currentPreedit)
		if !st.liveNative() {
			rollbackPreedit(rt, textPtr, 0, 0, outTextPtr, outUnderlinesPtr, outCursorPtr)
			return
		}
	}
	if outUnderlinesPtr != 0 && st.underlineEnd > st.underlineStart &&
		rt.webkitIMUnderlineNew != nil && rt.gListAppend != nil {
		ulPtr = rt.webkitIMUnderlineNew(st.underlineStart, st.underlineEnd)
		if !st.liveNative() {
			rollbackPreedit(rt, textPtr, 0, ulPtr, outTextPtr, outUnderlinesPtr, outCursorPtr)
			return
		}
		if ulPtr != 0 {
			listPtr = rt.gListAppend(0, ulPtr)
			if !st.liveNative() || listPtr == 0 {
				rollbackPreedit(rt, textPtr, listPtr, ulPtr, outTextPtr, outUnderlinesPtr, outCursorPtr)
				return
			}
		}
	}
	if !st.liveNative() {
		rollbackPreedit(rt, textPtr, listPtr, ulPtr, outTextPtr, outUnderlinesPtr, outCursorPtr)
		return
	}
	if outTextPtr != 0 {
		*(*uintptr)(cPtr(outTextPtr)) = textPtr
	}
	if outUnderlinesPtr != 0 {
		*(*uintptr)(cPtr(outUnderlinesPtr)) = listPtr
	}
	if outCursorPtr != 0 {
		*(*uint32)(cPtr(outCursorPtr)) = st.currentCursorPos
	}
}

func initIMVTable() {
	imVTable.once.Do(func() {
		imVTable.setEnable = purego.NewCallback(func(ctx uintptr, enabled int32) uintptr {
			return guardedWPE(func() uintptr { return 0 })
		})
		imVTable.getPreedit = purego.NewCallback(func(ctx, outTextPtr, outUnderlinesPtr, outCursorPtr uintptr) uintptr {
			guardedGetPreedit(outTextPtr, outUnderlinesPtr, outCursorPtr, func() {
				withLiveIM(ctx, func(st *imContext) {
					fillPreeditOutputs(st, outTextPtr, outUnderlinesPtr, outCursorPtr)
				})
			})
			return 0
		})
		imVTable.filterKey = purego.NewCallback(func(ctx, keyEv uintptr) uintptr {
			return guardedWPE(func() uintptr {
				// System IMEs (Wayland text-input-v3 / X11 XIM) already filter keys
				// before ui forwards non-IME keys to WPE.
				return 0
			})
		})
		imVTable.notifyFocusIn = purego.NewCallback(func(ctx uintptr) uintptr {
			return guardedWPE(func() uintptr {
				withLiveIM(ctx, (*imContext).onFocusIn)
				return 0
			})
		})
		imVTable.notifyFocusOut = purego.NewCallback(func(ctx uintptr) uintptr {
			return guardedWPE(func() uintptr {
				withLiveIM(ctx, (*imContext).onFocusOut)
				return 0
			})
		})
		imVTable.notifyCursor = purego.NewCallback(func(ctx uintptr, x, y, w, h int32) uintptr {
			return guardedWPE(func() uintptr {
				withLiveIM(ctx, func(st *imContext) {
					st.onCursorArea(x, y, w, h)
				})
				return 0
			})
		})
		imVTable.notifySurr = purego.NewCallback(func(ctx, textPtr uintptr, length, cursorIdx, selIdx uint32) uintptr {
			return guardedWPE(func() uintptr { return 0 })
		})
		imVTable.reset = purego.NewCallback(func(ctx uintptr) uintptr {
			return guardedWPE(func() uintptr {
				withLiveIM(ctx, (*imContext).onReset)
				return 0
			})
		})
		imVTable.classInit = purego.NewCallback(func(klass, _ uintptr) uintptr {
			return guardedWPE(func() uintptr {
				if klass == 0 {
					return 0
				}
				imMu.Lock()
				base := imClassBase
				classSize := imClassSize
				imMu.Unlock()
				ptrSize := unsafe.Sizeof(uintptr(0))
				if base == 0 || base%ptrSize != 0 || uintptr(classSize) < base+13*ptrSize {
					return 0
				}
				// Offsets after GObjectClass in struct _WebKitInputMethodContextClass:
				//  0: preedit_started, 1: preedit_changed, 2: preedit_finished,
				//  3: committed, 4: delete_surrounding,
				//  5: set_enable_preedit, 6: get_preedit, 7: filter_key_event,
				//  8: notify_focus_in, 9: notify_focus_out, 10: notify_cursor_area,
				// 11: notify_surrounding, 12: reset.
				setSlot := func(slot uintptr, fn uintptr) {
					*(*uintptr)(cPtr(klass + base + slot*ptrSize)) = fn
				}
				setSlot(5, imVTable.setEnable)
				setSlot(6, imVTable.getPreedit)
				setSlot(7, imVTable.filterKey)
				setSlot(8, imVTable.notifyFocusIn)
				setSlot(9, imVTable.notifyFocusOut)
				setSlot(10, imVTable.notifyCursor)
				setSlot(11, imVTable.notifySurr)
				setSlot(12, imVTable.reset)
				return 0
			})
		})
	})
}

func (r *Runtime) newIMContext(host *webViewHost) *imContext {
	if r == nil || r.gObjectNewWithProps == nil || r.gTypeQuery == nil ||
		r.gTypeParent == nil || r.gTypeRegisterSimple == nil || r.webkitIMContextGetType == nil {
		return nil
	}
	r.imOnce.Do(func() {
		parentType := r.webkitIMContextGetType()
		if parentType == 0 || r.gTypeParent(parentType) != gTypeObject {
			return
		}
		var gobjQ, q GTypeQuery
		r.gTypeQuery(gTypeObject, &gobjQ)
		r.gTypeQuery(parentType, &q)
		ptrSize := unsafe.Sizeof(uintptr(0))
		base := uintptr(gobjQ.ClassSize)
		if gobjQ.Type == 0 || q.Type == 0 || base == 0 || base%ptrSize != 0 ||
			q.InstanceSize == 0 || uintptr(q.ClassSize) < base+13*ptrSize {
			return
		}
		initIMVTable()
		imMu.Lock()
		imClassBase = base
		imClassSize = q.ClassSize
		imMu.Unlock()
		r.imGType = r.gTypeRegisterSimple(
			parentType,
			"AmbiWPEIMContext",
			q.ClassSize,
			imVTable.classInit,
			q.InstanceSize,
			0,
			0,
		)
	})
	if r.imGType == 0 {
		return nil
	}
	obj := r.gObjectNewWithProps(r.imGType, 0, nil, nil)
	if obj == 0 {
		return nil
	}
	st := &imContext{rt: r, host: host, obj: obj}
	imMu.Lock()
	imByObj[obj] = st
	imMu.Unlock()
	return st
}

func (st *imContext) liveNative() bool {
	return st != nil && st.obj != 0 && st.rt != nil && st.host != nil && !st.host.destroyed
}

func (st *imContext) detach() {
	if st == nil {
		return
	}
	st.host = nil
	if st.obj != 0 {
		imMu.Lock()
		delete(imByObj, st.obj)
		imMu.Unlock()
	}
}

func (st *imContext) unref() {
	if st == nil || st.obj == 0 {
		return
	}
	obj := st.obj
	st.obj = 0
	if st.rt != nil && st.rt.gObjectUnref != nil {
		st.rt.gObjectUnref(obj)
	}
}

func (st *imContext) close() {
	if st == nil || st.obj == 0 {
		return
	}
	st.detach()
	st.unref()
}

func (st *imContext) onFocusIn() {
	st.focused = true
	st.emitTextInput()
}

func (st *imContext) onFocusOut() {
	st.focused = false
	st.inPreedit = false
	st.currentPreedit = ""
	st.currentCursorPos = 0
	st.underlineStart = 0
	st.underlineEnd = 0
	st.hasCaret = false
	st.caret = platform.Rect{}
	st.emitTextInput()
}

func (st *imContext) onCursorArea(x, y, w, h int32) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	st.caret = platform.Rect{
		X: float32(x),
		Y: float32(y),
		W: float32(w),
		H: float32(h),
	}
	st.hasCaret = true
	if st.focused {
		st.emitTextInput()
	}
}

func (st *imContext) onReset() {
	st.inPreedit = false
	st.currentPreedit = ""
	st.currentCursorPos = 0
	st.underlineStart = 0
	st.underlineEnd = 0
	if st.focused {
		st.emitTextInput()
	}
}

func (st *imContext) emitTextInput() {
	if !st.liveNative() {
		return
	}
	h := st.host
	h.beginNative()
	defer h.endNative()

	var ti platform.WebViewTextInput
	if st.focused {
		var purpose uint32
		if st.rt.webkitIMContextGetInputPurpose != nil {
			purpose = st.rt.webkitIMContextGetInputPurpose(st.obj)
			if !st.liveNative() {
				return
			}
		}
		ti = platform.WebViewTextInput{
			Active:    true,
			Caret:     st.caret,
			Multiline: purpose == webkitInputPurposeFreeForm,
			Secure:    purpose == webkitInputPurposePassword,
		}
	}
	if st.sentState && ti == st.lastSent {
		return
	}
	st.lastSent = ti
	st.sentState = true
	h.postEvent(platform.WebViewEvent{
		Kind:      platform.WebViewEventTextInput,
		TextInput: ti,
	})
}

func (st *imContext) emitNoArg(sigName string) {
	if !st.liveNative() ||
		st.rt.gSignalLookup == nil || st.rt.gValueInit == nil ||
		st.rt.gValueSetObject == nil || st.rt.gSignalEmitv == nil || st.rt.gValueUnset == nil {
		return
	}
	h := st.host
	h.beginNative()
	defer h.endNative()

	sigID := st.rt.gSignalLookup(sigName, st.rt.imGType)
	if sigID == 0 || !st.liveNative() {
		return
	}
	var params [1]GValue
	st.rt.gValueInit(&params[0], st.rt.imGType)
	st.rt.gValueSetObject(&params[0], st.obj)
	st.rt.gSignalEmitv(&params[0], sigID, 0, nil)
	st.rt.gValueUnset(&params[0])
}

func (st *imContext) emitCommit(text string) {
	if text == "" || !st.liveNative() ||
		st.rt.gSignalLookup == nil || st.rt.gValueInit == nil ||
		st.rt.gValueSetObject == nil || st.rt.gValueSetString == nil ||
		st.rt.gSignalEmitv == nil || st.rt.gValueUnset == nil {
		return
	}
	h := st.host
	h.beginNative()
	defer h.endNative()

	sigID := st.rt.gSignalLookup("committed", st.rt.imGType)
	if sigID == 0 || !st.liveNative() {
		return
	}
	var params [2]GValue
	st.rt.gValueInit(&params[0], st.rt.imGType)
	st.rt.gValueSetObject(&params[0], st.obj)
	st.rt.gValueInit(&params[1], gTypeString)
	st.rt.gValueSetString(&params[1], text)
	st.rt.gSignalEmitv(&params[0], sigID, 0, nil)
	st.rt.gValueUnset(&params[0])
	st.rt.gValueUnset(&params[1])
}

// handleIME applies an IME preedit or commit event from ui into WebKit.
func (st *imContext) handleIME(ev platform.HostIMEEvent) bool {
	if !st.liveNative() {
		return false
	}
	h := st.host
	h.beginNative()
	defer h.endNative()

	switch ev.Kind {
	case platform.HostIMEPreedit:
		if ev.Text == "" {
			if !st.inPreedit {
				return true
			}
			st.inPreedit = false
			st.currentPreedit = ""
			st.currentCursorPos = 0
			st.underlineStart = 0
			st.underlineEnd = 0
			st.emitNoArg("preedit-finished")
			return true
		}
		if !st.inPreedit {
			st.inPreedit = true
			st.emitNoArg("preedit-started")
			if !st.liveNative() {
				return true
			}
		}
		st.currentPreedit = ev.Text
		st.currentCursorPos = UTF8ByteToRuneOffset(ev.Text, ev.Caret)
		st.underlineStart = 0
		st.underlineEnd = uint32(utf8.RuneCountInString(ev.Text))
		st.emitNoArg("preedit-changed")
		return true

	case platform.HostIMECommit:
		if st.inPreedit {
			st.inPreedit = false
			st.currentPreedit = ""
			st.currentCursorPos = 0
			st.underlineStart = 0
			st.underlineEnd = 0
			st.emitNoArg("preedit-finished")
			if !st.liveNative() {
				return true
			}
		}
		if ev.Text != "" {
			st.emitCommit(ev.Text)
		}
		return true
	}
	return false
}
