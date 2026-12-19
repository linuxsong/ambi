package ui

import "reflect"

// metricKind identifies work at its existing call site. The default build's
// hooks are inline no-ops; ambi_metrics supplies the optional recorder.
type metricKind uint8

const (
	metricBuilt metricKind = iota
	metricReused
	metricPlaced
	metricPlaceSkipped
	metricRechecked
	metricSummarized
	metricPainted
	metricSemanticNodes
	metricSemanticsBuilds
	metricComputes
	metricBuildPasses
	metricRestarts
	metricCommitStates
	metricCommitViews
	metricCommitComponentViews
	metricCommitComponents
	metricCommitKeyed
	metricLayoutSlots
	metricMemoSkips
	metricMemoRebuilds
	metricObservedSkips
	metricObservedRebuilds
	metricObservedMutableKeyed
	metricPaintBindings
	metricRestyled
)

// framePhase names a part of produceFrame. UI phases add up to FrameTime;
// acquire and render are measured separately. Overlays (layers, web dialogs,
// toasts) lay out their own trees within phaseBuild.
type framePhase uint8

const (
	phaseBuild     framePhase = iota // views, nodes, overlays
	phaseLayout                      // Compute, place, list measurement
	phaseSummarize                   // summaries, their index, motion, host specs
	phasePaint                       // display list; all of a repaint or color frame
	phaseSemantics                   // semantic tree
	phaseAcquire                     // all CurrentTexture calls, including retries
	phaseRender                      // remaining GPU and host work
	phaseCommit                      // publishing the frame
	phaseOther                       // the rest: verification, failures, waits
	phaseCount
)

// profileEnv names the directory that receives profiling runs. Only
// ambi_metrics builds record them (profile_on.go).
const profileEnv = "AMBI_PROFILE"

// repaintFallback is a stable, exclusive reason for a full frame. It describes
// the first safety gate that rejects repainting, not the input event's name.
type repaintFallback uint8

const (
	fallbackNone repaintFallback = iota
	fallbackInvalidation
	fallbackEnvironment
	fallbackPendingRequest
	fallbackListViewport
	fallbackFocusMoved // a menu closed during the build moved focus
	fallbackImage
	fallbackCanvas
	fallbackWebView
	fallbackMotion
	fallbackUnsupported
	fallbackTextColor
	fallbackStyle
	fallbackCapacity
)

// renderCause is why a view's Render or a component's Build ran. A view
// records the cause of its last invalidation before it renders (the
// framework's invalidation after an event handler follows the handler's
// Notify); ambi_metrics builds report it in views.csv.
type renderCause uint8

const (
	causeOther             renderCause = iota // not attributed
	causeNew                                  // the first Render of a view
	causeEvent                                // an event handler; the ID is the element's
	causeAction                               // an action handler; the ID is the action's name
	causeAgent                                // an Agent action; the ID is the element's
	causeNotify                               // Cx.Notify
	causeNotifyView                           // Cx.NotifyView; the ID is the notifying view's type
	causeHandle                               // Handle.Update or Handle.Go
	causeTask                                 // the update of a Cx.Task
	causeAnimation                            // a frame callback, a settled Animated, finished scroll motion
	causeWindowSize                           // Render read Cx.WindowSize and the size changed
	causeWindowState                          // Render read Cx.WindowState and the state changed
	causeWindowActive                         // Render read Cx.WindowActive and the active state changed
	causeScale                                // Render read Cx.MeasureText and the scale changed
	causeDirection                            // the inherited layout direction it read changed
	causeTheme                                // the inherited theme it read changed
	causeTitleBar                             // Render read Cx.TitleBarArea and the area changed
	causeMenuBar                              // the output placed a MenuBar and the menus changed
	causeApp                                  // the application: theme, an App callback
	causeWindow                               // the window: a close request
	causeNilOutput                            // the last Render returned nil, so each visit renders
	causeRetry                                // the last Render panicked
	causeOwner                                // a component's view rendered again
	causeScope                                // a component's scope changed
	causeUncached                             // a component that is not a pointer: built at each visit
	causeValueSet                             // an observable write; the ID identifies the source within this process
	causeDerived                              // a derived result changed
	causeSystemPreferences                    // Render or Paint read a system preference source and it changed
	causeWindowDisplay                        // Render or Paint read Window.DisplaySource or Cx.Display and it changed
	causeCount
)

var causeNames = [causeCount]string{
	"other", "new", "event", "action", "agent", "notify", "notify-view", "handle", "task", "animation",
	"window-size", "window-state", "window-active", "scale", "direction", "theme", "title-bar", "menu-bar", "app", "window", "nil-output", "retry",
	"owner", "scope", "uncached", "value-set", "derived", "system-preferences", "window-display",
}

func (c renderCause) String() string { return causeNames[c] }

// invalidateBy invalidates v, recording why (ambi_metrics builds; in
// others it is invalidate).
func (w *windowRuntime) invalidateBy(v View, c renderCause, id string) {
	w.metricCause(c, id)
	w.invalidate(v)
	w.metricCause(causeOther, "")
}

// dirtyViewBy is dirtyView recording why.
func (w *windowRuntime) dirtyViewBy(e *viewEntry, c renderCause) {
	w.metricCause(c, "")
	w.dirtyView(e)
	w.metricCause(causeOther, "")
}

// typeName is t's name, "" for nil.
func typeName(t reflect.Type) string {
	if t == nil {
		return ""
	}
	return t.String()
}
