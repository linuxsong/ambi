package core

import (
	"errors"
	"fmt"
)

const maxErrorRecoveryRounds = 2

// ErrorBoundaryElement catches panics and Fail(err) across Phase 1 (Reconcile),
// Phase 2 (Style/PaintBindings), Phase 3a (Leaf.Measure), and Phase 4a (Paint).
// Both build and fallback are evaluated lazily so panics inside build(cx) are
// caught rather than escaping during Go argument evaluation.
type ErrorBoundaryElement struct {
	build       func(cx *Cx) Element
	fallback    func(err error, retry func()) Element
	onError     func(error)
	resetKey    any
	hasResetKey bool
	key         string
	hasKey      bool
	globalKey   GlobalKey
	id          string
}

func (*ErrorBoundaryElement) isElement() {}

func (e *ErrorBoundaryElement) isNilElem() bool { return e == nil }

// ErrorBoundary declares a fail-closed error boundary wrapping build with fallback.
func ErrorBoundary(
	build func(cx *Cx) Element,
	fallback func(err error, retry func()) Element,
) *ErrorBoundaryElement {
	return &ErrorBoundaryElement{
		build:    build,
		fallback: fallback,
	}
}

// ResetKey attaches a key compared via valuesEqual (NaN-safe, uncomparable-safe).
// When the key changes during reconciliation, a failed boundary exits error state.
func (e *ErrorBoundaryElement) ResetKey(key any) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.resetKey = key
	e.hasResetKey = true
	return e
}

// OnError registers a callback invoked once in phaseDraining when the boundary enters error state.
func (e *ErrorBoundaryElement) OnError(fn func(error)) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.onError = fn
	return e
}

// Key sets the explicit reconciliation key (allowing '/') on this error boundary.
func (e *ErrorBoundaryElement) Key(key string) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.key = key
	e.hasKey = true
	return e
}

// GlobalKey sets the cross-parent migration key on this error boundary.
func (e *ErrorBoundaryElement) GlobalKey(key GlobalKey) *ErrorBoundaryElement {
	if e == nil {
		return nil
	}
	e.globalKey = key
	return e
}

// ID sets the explicit external node ID on this error boundary.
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

// Fail returns an element that signals err to the nearest enclosing ErrorBoundary
// during reconciliation. Fail(nil) is a no-op returning emptySlotSingleton.
func Fail(err error) Element {
	if err == nil {
		return emptySlotSingleton
	}
	return &failElement{err: err}
}

type faultModalState struct {
	scrim                 bool
	focusOnOpen           bool
	restoreFocus          bool
	private               bool
	dismissOnOutsideClick bool
	dismissOnEscape       bool
	triggerRef            *Ref
	triggerNode           NodeID
	onDismiss             func(*Cx)
	dismissPhase          faultDismissPhase
}

func normalizeFaultModalState(fm *faultModalState) {
	if fm == nil {
		return
	}
	if fm.triggerRef != nil && fm.triggerNode != 0 {
		fm.triggerNode = 0
	}
	if fm.onDismiss == nil {
		fm.dismissOnOutsideClick = false
		fm.dismissOnEscape = false
	}
}

type errorBoundaryCold struct {
	failed               bool
	err                  error
	resetKey             any
	hasResetKey          bool
	build                func(cx *Cx) Element
	fallback             func(err error, retry func()) Element
	onError              func(error)
	retryFn              func()
	faultModal           *faultModalState
	fallbackLayoutPaused bool
	lbLimitEpoch         uint64
}

type boundaryDoubleError struct {
	original error
	fallback error
}

func (e boundaryDoubleError) Error() string {
	return fmt.Sprintf("core: error boundary fallback failed (%v) while handling (%v)", e.fallback, e.original)
}

func (e boundaryDoubleError) Unwrap() []error {
	return []error{e.original, e.fallback}
}

func wrapBoundaryDoubleError(original, fallback error) error {
	return boundaryDoubleError{original: original, fallback: fallback}
}

type phaseErrorPanic struct {
	nodeID NodeID
	err    error
}

type pendingBoundaryError struct {
	fn  func(error)
	err error
}

func isUncatchablePanic(v any) bool {
	if _, ok := v.(oracleMismatchError); ok {
		return true
	}
	if _, ok := v.(oracleCanvasRecordingDisabledError); ok {
		return true
	}
	if lpe, ok := v.(interface{ isLifecyclePhaseError() bool }); ok && lpe.isLifecyclePhaseError() {
		return true
	}
	if ucp, ok := v.(interface{ isUncatchableCorePanic() bool }); ok && ucp.isUncatchableCorePanic() {
		return true
	}
	if err, ok := v.(error); ok {
		if _, ok := errors.AsType[oracleMismatchError](err); ok {
			return true
		}
		if _, ok := errors.AsType[oracleCanvasRecordingDisabledError](err); ok {
			return true
		}
		if _, ok := errors.AsType[lifecyclePhaseError](err); ok {
			return true
		}
		var ucp interface{ isUncatchableCorePanic() bool }
		return errors.As(err, &ucp) && ucp.isUncatchableCorePanic()
	}
	return false
}

func callRecover(fn func()) (panicVal any) {
	if fn == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	fn()
	return nil
}

func mergePanic(cur, next any) any {
	if next == nil {
		return cur
	}
	if cur == nil {
		return next
	}
	if !isUncatchablePanic(cur) && isUncatchablePanic(next) {
		return next
	}
	return cur
}

func recoveredToError(r any) error {
	switch v := r.(type) {
	case phaseErrorPanic:
		return v.err
	case error:
		return v
	default:
		return fmt.Errorf("core: panic: %v", v)
	}
}

func visualParent(n *RenderNode) *RenderNode {
	if n == nil {
		return nil
	}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.isOverlayHost() {
			return nil
		}
		if !p.isTransparentHost() {
			return p
		}
	}
	return nil
}

func (p *framePipeline) findEnclosingBoundary(start, stopAt *RenderNode, err error) (*RenderNode, error) {
	for cur := start; cur != nil; cur = cur.parentPtr {
		if b := cur.boundaryCold(); b != nil {
			if b.failed {
				err = wrapBoundaryDoubleError(b.err, err)
				if cur == stopAt {
					return nil, err
				}
				continue
			}
			if cur == stopAt {
				return nil, err
			}
			return cur, err
		}
		if cur == stopAt {
			return nil, err
		}
	}
	return nil, err
}

func (p *framePipeline) collectFailedAncestors(start, stopAt *RenderNode, err error) error {
	for cur := start; cur != nil; cur = cur.parentPtr {
		if b := cur.boundaryCold(); b != nil && b.failed {
			err = wrapBoundaryDoubleError(b.err, err)
		}
		if cur == stopAt {
			return err
		}
	}
	return err
}

var (
	_ Element      = (*ErrorBoundaryElement)(nil)
	_ nilCheckable = (*ErrorBoundaryElement)(nil)
	_ Element      = (*failElement)(nil)
	_ nilCheckable = (*failElement)(nil)
)
