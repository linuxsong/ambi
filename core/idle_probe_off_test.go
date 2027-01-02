//go:build !ambi_metrics

package core

import (
	"testing"
	"unsafe"
)

func TestIdleProbeOffInDefaultBuild(t *testing.T) {
	if idleProbeEnabled {
		t.Fatal("idleProbeEnabled must be false in default build")
	}
	if got := unsafe.Sizeof(wallInFlightState{}); got != 0 {
		t.Fatalf("sizeof(wallInFlightState) = %d, want 0", got)
	}
	if got := unsafe.Sizeof(timerQueue{}); got != 224 {
		t.Fatalf("sizeof(timerQueue) = %d, want 224", got)
	}
}
