package core

import (
	"errors"
	"fmt"
)

const maxErrorRecoveryRounds = 2

// ErrorBoundaryElement isolates panics and Fail(err) across Phase 1 through Phase 4a.
type ErrorBoundaryElement struct {
	build       func(cx *Cx) Element
	fallback    func(err error, retry func()) Element
	resetKey    any
	hasResetKey bool
	onError     func(error)
	key         string
	globalKey   GlobalKey
	id          string
}

func (*ErrorBoundaryElement) isElement() {}

func (e *ErrorBoundaryElement) isNilElem() bool { return e == nil }

// ErrorBoundary declares a lazy fault-isolation boundary around build(cx).
// Event callbacks, lifecycle hooks, and lifecyclePhaseError panics are never caught.
func ErrorBoundary(
	build func(cx *Cx) Element,
	fallback func(err error, retry func()) Element,
) *ErrorBoundaryElement {
	return &ErrorBoundaryElement{
		build:    build,
		fallback: fallback,
	}
}

// ResetKey attaches a key compared via 5-tier safe equality; changing it exits error state.
func (e *ErrorBoundaryElement) ResetKey(key any) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.resetKey = key
	e.hasResetKey = true
	return e
}

// OnError registers a post-commit error observer invoked once per failure in drainPostCommit.
func (e *ErrorBoundaryElement) OnError(fn func(error)) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.onError = fn
	return e
}

// Key sets the explicit reconciliation key of this error boundary.
func (e *ErrorBoundaryElement) Key(key string) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.key = key
	return e
}

// GlobalKey sets the cross-parent migration key of this error boundary.
func (e *ErrorBoundaryElement) GlobalKey(key GlobalKey) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.globalKey = key
	return e
}

// ID sets the external node ID of this error boundary.
func (e *ErrorBoundaryElement) ID(id string) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.id = id
	return e
}

type failElement struct {
	err error
}

func (*failElement) isElement() {}

func (f *failElement) isNilElem() bool { return f == nil }

// Fail triggers the nearest enclosing ErrorBoundary with err, or fails fast when none exists.
// Fail(nil) returns emptySlotSingleton.
func Fail(err error) Element {
	if err == nil {
		return emptySlotSingleton
	}
	return &failElement{err: err}
}

type errorBoundaryCold struct {
	build          func(cx *Cx) Element
	fallback       func(err error, retry func()) Element
	onError        func(error)
	resetKey       any
	hasResetKey    bool
	failed         bool
	err            error
	errReported    bool
	recoveryRounds uint8
	retryFn        func()
}

type boundaryDoubleError struct {
	original error
	fallback error
}

func (e boundaryDoubleError) Error() string {
	return fmt.Sprintf("core: error boundary fallback failed (%v) while handling: %v", e.fallback, e.original)
}

func (e boundaryDoubleError) Unwrap() []error {
	return []error{e.original, e.fallback}
}

type phaseErrorPanic struct {
	nodeID NodeID
	err    error
}

type uncatchableChecker interface {
	isLifecyclePhaseError() bool
}

func isUncatchablePanic(v any) bool {
	if v == nil {
		return false
	}
	if u, ok := v.(uncatchableChecker); ok {
		return u.isLifecyclePhaseError()
	}
	var lpe lifecyclePhaseError
	if err, ok := v.(error); ok && errors.As(err, &lpe) {
		return true
	}
	return false
}

func recoveredToError(r any) error {
	if err, ok := r.(error); ok {
		return err
	}
	return fmt.Errorf("core: panic: %v", r)
}

var (
	_ Element      = (*ErrorBoundaryElement)(nil)
	_ nilCheckable = (*ErrorBoundaryElement)(nil)
	_ Element      = (*failElement)(nil)
	_ nilCheckable = (*failElement)(nil)
)
