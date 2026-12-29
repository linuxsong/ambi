package dev

import (
	"testing"

	"github.com/linuxsong/ambi/core"
)

func TestHeadlessActionsAndPerformActionInternal(t *testing.T) {
	t.Parallel()

	// Explicit white-box verification of the 4-branch mapper default path
	// (AgentCapSensitive and out-of-range values both fold into core.Sensitive).
	if got := mapBridgeCapabilityToCore(uint8(core.Sensitive)); got != core.Sensitive {
		t.Fatalf("mapBridgeCapabilityToCore(Sensitive) = %v, want core.Sensitive", got)
	}
	if got := mapBridgeCapabilityToCore(uint8(core.Capability(99))); got != core.Sensitive {
		t.Fatalf("mapBridgeCapabilityToCore(99) = %v, want core.Sensitive", got)
	}
}
