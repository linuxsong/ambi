//go:build ambi_metrics

package idleprobe

import "sync"

// Controller is implemented by core in -tags ambi_metrics builds to query live
// real-window state and inject redraw controls on the UI thread.
type Controller interface {
	QueryAppState() (AppState, error)
	TriggerRedraw() error
}

var (
	controllerMu sync.RWMutex
	controller   Controller
)

// RegisterController installs the core idle probe controller.
func RegisterController(ctrl Controller) {
	controllerMu.Lock()
	controller = ctrl
	controllerMu.Unlock()
}

func currentController() Controller {
	controllerMu.RLock()
	ctrl := controller
	controllerMu.RUnlock()
	return ctrl
}

// Available reports whether a core idle probe controller is registered.
func Available() bool {
	return currentController() != nil
}

// QueryAppState reads the active real-window App's settle and visibility state
// on its UI thread. Because this posts to the UI thread, callers must invoke it
// strictly outside the idle measurement window.
func QueryAppState() (AppState, error) {
	ctrl := currentController()
	if ctrl == nil {
		return AppState{}, ErrUnavailable
	}
	return ctrl.QueryAppState()
}

// TriggerRedraw invalidates every open real window for the redraw negative control.
func TriggerRedraw() error {
	ctrl := currentController()
	if ctrl == nil {
		return ErrUnavailable
	}
	return ctrl.TriggerRedraw()
}
