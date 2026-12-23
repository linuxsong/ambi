//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import "sync"

// nativeDispatchLease serializes deferred native teardown across all Go/C
// reentrancy boundaries sharing a single GLib GMainContext.
//
// depth tracks active native call borrows; draining marks active FIFO cleanup
// so callbacks fired during resource teardown append instead of overtaking
// earlier work. dispatchOwner guards cross-bridge poll dispatch reentrancy and
// prevents Release/ReleasePoll from dropping ownership mid-dispatch.
type nativeDispatchLease struct {
	depth         int
	draining      bool
	dispatchOwner *GLibPpollBridge
	pending       []func()
}

var (
	sharedLeaseMu sync.Mutex
	sharedLeases  = make(map[uintptr]*nativeDispatchLease)
)

func sharedDispatchLease(glibCtx uintptr) *nativeDispatchLease {
	if glibCtx == 0 {
		return nil
	}
	sharedLeaseMu.Lock()
	l := sharedLeases[glibCtx]
	if l == nil {
		l = &nativeDispatchLease{}
		sharedLeases[glibCtx] = l
	}
	sharedLeaseMu.Unlock()
	return l
}

func (l *nativeDispatchLease) busy() bool {
	return l.depth > 0 || l.draining
}

func (l *nativeDispatchLease) enter() {
	l.depth++
}

func (l *nativeDispatchLease) clearDispatchOwner(owner *GLibPpollBridge) {
	if l.dispatchOwner == owner {
		l.dispatchOwner = nil
	}
}

func (l *nativeDispatchLease) leave() {
	if l.depth > 0 {
		l.depth--
	}
	if l.depth > 0 || l.draining || len(l.pending) == 0 {
		return
	}
	l.drainPending()
}

func runProtected(hasPanic *bool, firstPanic *any, fn func()) {
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil && !*hasPanic {
			*hasPanic = true
			*firstPanic = r
		}
	}()
	fn()
}

func (l *nativeDispatchLease) drainPending() {
	l.draining = true
	var hasPanic bool
	var firstPanic any
	defer func() {
		clear(l.pending)
		l.pending = l.pending[:0]
		l.draining = false
		if hasPanic {
			panic(firstPanic)
		}
	}()
	for i := 0; i < len(l.pending); i++ {
		fn := l.pending[i]
		l.pending[i] = nil
		runProtected(&hasPanic, &firstPanic, fn)
	}
}

func (l *nativeDispatchLease) runOrDefer(fn func()) {
	if fn == nil {
		return
	}
	l.pending = append(l.pending, fn)
	if l.busy() {
		return
	}
	l.drainPending()
}
