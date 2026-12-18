//go:build ambi_metrics

package platform

import "sync/atomic"

var externalEventObserver atomic.Pointer[func(ExternalEventKind)]

// RegisterExternalEventObserver installs fn to observe OS-delivered external
// notifications that wake a platform backend, even when the backend filters
// out a no-op change before invoking a ui callback. Passing nil clears it.
func RegisterExternalEventObserver(fn func(ExternalEventKind)) {
	if fn == nil {
		externalEventObserver.Store(nil)
		return
	}
	externalEventObserver.Store(&fn)
}

// NoteExternalEvent notifies the registered observer, if any, without
// allocating. Safe to call from any thread.
func NoteExternalEvent(kind ExternalEventKind) {
	if fn := externalEventObserver.Load(); fn != nil {
		(*fn)(kind)
	}
}
