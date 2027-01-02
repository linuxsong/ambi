//go:build !ambi_metrics

package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type pendingInputMetric struct{}
type savedInputState struct{}
type preflushSuspendToken struct{}

func (h *realWindowHandler) NoteInputTime(time.Time) {}

func (*Window) metricInvalidated() {}
func (*Window) metricPointerInputBegin(platform.PointerEvent) savedInputState {
	return savedInputState{}
}
func (*Window) metricScrollInputBegin(platform.ScrollEvent) savedInputState { return savedInputState{} }
func (*Window) metricKeyInputBegin(platform.KeyEvent) savedInputState       { return savedInputState{} }
func (*Window) metricTextInputBegin() savedInputState                       { return savedInputState{} }
func (*Window) metricInputEnd(savedInputState, bool)                        {}
func (*Window) metricKeyReclassify(KeyEvent)                                {}
func (*Window) metricTakeCurForQueue(pendingInputKind, pendingInputMetric) pendingInputMetric {
	return pendingInputMetric{}
}
func (*Window) metricResumeQueuedInput(pendingInputKind, pendingInputMetric) savedInputState {
	return savedInputState{}
}
func (*Window) metricDiscardQueuedInput(pendingInputMetric) {}
func mergePendingInputMetric(pendingInputMetric, pendingInputMetric) pendingInputMetric {
	return pendingInputMetric{}
}
func (*Window) metricSuspendPendingInputForPreflush() preflushSuspendToken {
	return preflushSuspendToken{}
}
func (*Window) metricFinishPreflushInput(preflushSuspendToken, bool) {}

func realHostInputTime(*Window) time.Time { return time.Time{} }
