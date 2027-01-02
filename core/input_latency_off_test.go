//go:build !ambi_metrics

package core

import (
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func enableTestInputLatencyMetrics(*Window) {}

func TestInputLatencyDisabledInDefaultBuild(t *testing.T) {
	if frameMetricsEnabled {
		t.Fatal("frameMetricsEnabled must be false in default build")
	}
	if got := unsafe.Sizeof(pendingInputMetric{}); got != 0 {
		t.Fatalf("sizeof(pendingInputMetric) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(savedInputState{}); got != 0 {
		t.Fatalf("sizeof(savedInputState) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(preflushSuspendToken{}); got != 0 {
		t.Fatalf("sizeof(preflushSuspendToken) = %d, want 0", got)
	}
	var w Window
	h := &realWindowHandler{win: &w}
	h.NoteInputTime(time.Now())
	if !realHostInputTime(&w).IsZero() {
		t.Fatal("realHostInputTime must be zero in default build")
	}
	saved := w.metricPointerInputBegin(platform.PointerEvent{Phase: platform.PointerDown, Time: time.Now()})
	w.metricInputEnd(saved, true)
}
