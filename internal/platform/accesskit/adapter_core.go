//go:build (darwin && !ios && arm64) || (windows && (amd64 || arm64)) || (linux && !android && (amd64 || arm64))

package accesskit

import "github.com/linuxsong/ambi/internal/platform"

// nativeLease holds the native adapter pointer and borrow depth shared by the
// Darwin, Windows, and Linux adapters. All methods are UI-thread only.
// pendingFree is released only once depth reaches zero so Rust never loses a
// borrowed &mut Adapter. pendingDeleteToken is deferred while depth > 0 or
// deferDeleteToken is true (Darwin retains its token until raiseEvents exits).
type nativeLease struct {
	handle             uintptr
	depth              int
	pendingFree        uintptr
	pendingDeleteToken uintptr
}

func (l *nativeLease) leaseOpen(handle uintptr) {
	l.handle = handle
}

func (l *nativeLease) leaseBusy() bool {
	return l.depth > 0
}

func (l *nativeLease) leaseEnter() {
	l.depth++
}

func (l *nativeLease) leaseLeave(deferDeleteToken bool, freeFn func(uintptr), deleteToken func(uintptr)) {
	if l.depth == 0 {
		return
	}
	l.depth--
	if l.depth != 0 {
		return
	}
	if l.pendingFree != 0 {
		handle := l.pendingFree
		l.pendingFree = 0
		if freeFn != nil {
			freeFn(handle)
		}
	}
	if !deferDeleteToken && l.pendingDeleteToken != 0 {
		token := l.pendingDeleteToken
		l.pendingDeleteToken = 0
		if deleteToken != nil {
			deleteToken(token)
		}
	}
}

// leaseClose clears handle immediately and either releases resources now or
// defers them until the outermost lease unwinds (and deferDeleteToken clears).
// Free always precedes token deletion.
func (l *nativeLease) leaseClose(token uintptr, deferDeleteToken bool, freeFn func(uintptr), deleteToken func(uintptr)) uintptr {
	if l.handle == 0 {
		return 0
	}
	handle := l.handle
	l.handle = 0
	if l.depth > 0 {
		if freeFn != nil {
			l.pendingFree = handle
		}
		if token != 0 {
			l.pendingDeleteToken = token
		}
		return handle
	}
	if freeFn != nil {
		freeFn(handle)
	}
	if token != 0 {
		if deferDeleteToken {
			l.pendingDeleteToken = token
		} else if deleteToken != nil {
			deleteToken(token)
		}
	}
	return handle
}

func (l *nativeLease) leaseTryDeleteToken(deferDeleteToken bool, deleteToken func(uintptr)) {
	if l.depth != 0 || deferDeleteToken || l.pendingDeleteToken == 0 {
		return
	}
	token := l.pendingDeleteToken
	l.pendingDeleteToken = 0
	if deleteToken != nil {
		deleteToken(token)
	}
}

func performOperation(handler platform.Handler, m *mapper, root *platform.AXNode, op operation) {
	if handler == nil || !m.liveAction(op, root, handler) {
		return
	}
	switch op.name {
	case "set_value":
		if h, ok := handler.(platform.AXValueHandler); ok {
			h.AXSetValue(op.id, op.value)
		}
	case "select_text", "replace_text":
		state, ok := handler.TextState()
		if !ok || state.MarkStart >= 0 {
			return
		}
		if op.name == "replace_text" {
			handler.ReplaceText(state.SelStart, state.SelEnd, op.value)
		} else if state.Text == op.text {
			handler.SelectText(op.anchor, op.caret)
		}
	default:
		handler.AXAction(op.id, op.name)
	}
}
