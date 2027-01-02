//go:build !ambi_metrics

package idleprobe

// Controller is implemented by core in -tags ambi_metrics builds.
type Controller interface {
	QueryAppState() (AppState, error)
	TriggerRedraw() error
}

func RegisterController(Controller)    {}
func Available() bool                  { return false }
func SetActive(bool)                   {}
func SnapshotNow() Snapshot            { return Snapshot{} }
func QueryAppState() (AppState, error) { return AppState{}, ErrUnavailable }
func TriggerRedraw() error             { return ErrUnavailable }
func RecordPlatformFrameCallback()     {}
func RecordFrameRequest()              {}
func RecordTimerWakeup()               {}
func RecordPostWakeup()                {}
func RecordProduceFrame()              {}
func RecordWSIPresent()                {}
func RecordExternal(ExternalEventMask) {}
func RecordError(error)                {}
func LastError() string                { return "" }
func NoteFirstPresent() bool           { return false }
func HasFirstPresent() bool            { return false }
func OnFirstPresent(func())            {}
func DispatchFirstPresent()            {}
func ResetFirstPresentForTest()        {}
