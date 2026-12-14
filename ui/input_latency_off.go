//go:build !ambi_metrics

package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// Input latency is measured only in ambi_metrics builds (D1166).
type inputSample struct{}
type inputSampleState struct{}

func (*windowRuntime) metricSuspendInput() inputSampleState { return inputSampleState{} }
func (*windowRuntime) metricResumeInput(inputSampleState)   {}
func (*windowRuntime) metricKeyReclassify(platform.KeyEvent) {
}

func (*windowRuntime) metricInvalidated()                                {}
func (*windowRuntime) metricDerivedRequested()                           {}
func (*windowRuntime) metricDerivedSettled()                             {}
func (*windowRuntime) metricInputBegin(bool, time.Time) inputSample      { return inputSample{} }
func (*windowRuntime) metricInputBeginAction() inputSample               { return inputSample{} }
func (*windowRuntime) metricKeyInputBegin(platform.KeyEvent) inputSample { return inputSample{} }
func (*windowRuntime) metricTextInputBegin() inputSample                 { return inputSample{} }
func (*windowRuntime) metricInputEnd(inputSample)                        {}
func pointerInputDiscrete(platform.PointerEvent) bool                    { return false }
