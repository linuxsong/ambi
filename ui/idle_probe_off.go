//go:build !ambi_metrics

package ui

const idleProbeEnabled = false

// External-event kinds; the hooks that use them compile away in default builds.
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

func idleProbeRecordPlatformFrameCallback()      {}
func idleProbeRecordFrameRequest()               {}
func idleProbeRecordTimerWakeup()                {}
func idleProbeRecordPostWakeup()                 {}
func idleProbeRecordProduceFrame()               {}
func idleProbeRecordWSIPresent()                 {}
func idleProbeRecordExternal(uint64)             {}
func idleProbeRecordError(error)                 {}
func idleProbeNotePresentReceipt(*windowRuntime) {}
func currentOSThreadID() uint64                  { return 0 }
func idleProbeSetRenderThreadID(uint64)          {}
func idleProbeClearRenderThreadID(uint64)        {}
