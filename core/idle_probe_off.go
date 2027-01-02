//go:build !ambi_metrics

package core

const idleProbeEnabled = false

const (
	idleExtPointer uint64 = 1 << iota
	idleExtKey
	idleExtScroll
	idleExtFocus
	idleExtVisibility
	idleExtResizeMove
	idleExtContentLost
	idleExtAccessibility
	idleExtDrag
	idleExtAppLifecycle
	idleExtSystemPref
)

type wallInFlightState struct{}

func idleProbeRegisterApp(*App)             {}
func idleProbeUnregisterApp(*App)           {}
func idleProbeRecordPlatformFrameCallback() {}
func idleProbeRecordFrameRequest()          {}
func idleProbeRecordPostWakeup()            {}
func idleProbeRecordProduceFrame()          {}
func idleProbeRecordWSIPresent()            {}
func idleProbeRecordExternal(uint64)        {}
func idleProbeRecordError(error)            {}
func idleProbeMarkFirstPresent() bool       { return false }
func idleProbeDispatchFirstPresent(*App)    {}
func idleProbeNotePresent(*App)             {}

func (*timerQueue) claimWallCallbackLocked() {}

func (*timerQueue) dispatchClaimedWallCallback(app *App, w *Window, epoch uint64) {
	app.postExternalForWindow(w, func() {
		w.runWallTimerCallback(epoch)
	}, nil)
}
