//go:build !ambi_gpufault

package webgpu

import "testing"

func TestFaultInjectionDisabledByDefault(t *testing.T) {
	if FaultInjectionEnabled {
		t.Fatal("FaultInjectionEnabled must be false in default builds")
	}
	t.Setenv("AMBI_GPU_FAULT", "lost:4")
	for _, s := range []FaultStage{FaultInstance, FaultAdapter, FaultDevice, FaultSurface, FaultPresent, FaultLost} {
		if ConsumeFault(s) {
			t.Fatalf("stage %s triggered in default build", s)
		}
	}
}
