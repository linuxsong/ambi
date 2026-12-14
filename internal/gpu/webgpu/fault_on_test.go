//go:build ambi_gpufault

package webgpu

import "testing"

func TestFaultInjectionParserAndCounter(t *testing.T) {
	if !FaultInjectionEnabled {
		t.Fatal("FaultInjectionEnabled must be true under -tags ambi_gpufault")
	}
	t.Cleanup(func() { SetFaultForTest("") })

	SetFaultForTest("lost:3")
	if FaultEnvValue() != "lost:3" {
		t.Fatalf("FaultEnvValue = %q, want lost:3", FaultEnvValue())
	}
	if ConsumeFault(FaultDevice) {
		t.Fatal("wrong stage triggered")
	}
	for i := range 3 {
		if !ConsumeFault(FaultLost) {
			t.Fatalf("call %d did not trigger", i+1)
		}
	}
	if ConsumeFault(FaultLost) {
		t.Fatal("bounded fault triggered past count")
	}

	// Unbounded stage triggers every time.
	SetFaultForTest("surface")
	for i := range 5 {
		if !ConsumeFault(FaultSurface) {
			t.Fatalf("unbounded call %d did not trigger", i+1)
		}
	}

	// Invalid specs disable injection cleanly (including empty count after colon).
	for _, bad := range []string{"", "unknown", "lost:", "lost: ", "lost:0", "lost:-1", "lost:abc"} {
		SetFaultForTest(bad)
		if ConsumeFault(FaultLost) || ConsumeFault(FaultSurface) {
			t.Fatalf("invalid spec %q unexpectedly triggered", bad)
		}
	}

	// Reload from env works.
	t.Setenv(FaultEnv, "device:1")
	ResetFaultFromEnv()
	if !ConsumeFault(FaultDevice) {
		t.Fatal("env-loaded device:1 did not trigger")
	}
	if ConsumeFault(FaultDevice) {
		t.Fatal("env-loaded device:1 triggered twice")
	}
}
