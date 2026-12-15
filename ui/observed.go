package ui

// Observed may be embedded in a view whose mutable state is observable, or in
// a component whose Build depends only on its own fields, observable sources
// and runtime environment.
//
// In a view, its event handlers and Handle.Update or Handle.Go callbacks can
// write a Value without re-rendering the view. If they change a plain field
// that Render uses, they must call Cx.Notify. Other invalidations, such as a
// change to a Value read by Render, still re-render the view.
//
// In a component, embedding Observed enables prop-based Build
// skipping across parent re-renders when all fields are comparable pure values,
// observable source pointers (*Value, *Derived, *KeySelector) or nil functions,
// and no non-observable KeyedState or external environment dependency changed.
type Observed struct{}

func (Observed) observedView() {}

type observedMarker interface {
	observedView()
}

func isObserved(v View) bool {
	_, ok := v.(observedMarker)
	return ok
}

// afterHandler applies the implicit notification for an application callback.
// Built-in changes that require a new frame request it at the mutation.
func (w *windowRuntime) afterHandler(v View, cause renderCause, id string) {
	if isObserved(v) {
		if w.verifyNotify && w.interPass == nil {
			// Skip during inter-pass callbacks: the next pass already runs in this
			// frame, and markDirty would taint interPass.needsFrame if the build fails.
			w.markDirty()
		}
		return
	}
	w.invalidateBy(v, cause, id)
}
