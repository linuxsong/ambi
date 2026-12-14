//go:build ambi_gpufault

package webgpu

import (
	"os"
	"strconv"
	"strings"
	"sync"
)

// FaultInjectionEnabled reports whether build-tag GPU fault injection is compiled in.
const FaultInjectionEnabled = true

// FaultStage identifies an injectable fault point configured via AMBI_GPU_FAULT.
type FaultStage string

const (
	FaultInstance FaultStage = "instance"
	FaultAdapter  FaultStage = "adapter"
	FaultDevice   FaultStage = "device"
	FaultSurface  FaultStage = "surface"
	FaultPresent  FaultStage = "present"
	FaultLost     FaultStage = "lost"
)

// FaultEnv names the environment variable configuring build-tag fault injection.
const FaultEnv = "AMBI_GPU_FAULT"

var faultState struct {
	mu        sync.Mutex
	inited    bool
	raw       string
	stage     FaultStage
	remaining int // < 0 means unlimited; 0 means exhausted/inactive
}

func parseFaultSpec(spec string) (FaultStage, int) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", 0
	}
	name, countStr, hasCount := strings.Cut(spec, ":")
	stage := FaultStage(strings.ToLower(strings.TrimSpace(name)))
	switch stage {
	case FaultInstance, FaultAdapter, FaultDevice, FaultSurface, FaultPresent, FaultLost:
	default:
		return "", 0
	}
	if !hasCount {
		return stage, -1
	}
	countStr = strings.TrimSpace(countStr)
	if countStr == "" {
		return "", 0
	}
	n, err := strconv.Atoi(countStr)
	if err != nil || n <= 0 {
		return "", 0
	}
	return stage, n
}

func ensureFaultInitLocked() {
	if faultState.inited {
		return
	}
	raw := os.Getenv(FaultEnv)
	faultState.inited = true
	faultState.raw = raw
	faultState.stage, faultState.remaining = parseFaultSpec(raw)
}

// ResetFaultFromEnv reloads AMBI_GPU_FAULT for deterministic test cases.
func ResetFaultFromEnv() {
	faultState.mu.Lock()
	raw := os.Getenv(FaultEnv)
	faultState.inited = true
	faultState.raw = raw
	faultState.stage, faultState.remaining = parseFaultSpec(raw)
	faultState.mu.Unlock()
}

// SetFaultForTest configures an in-process fault injection rule directly.
func SetFaultForTest(spec string) {
	faultState.mu.Lock()
	faultState.inited = true
	faultState.raw = spec
	faultState.stage, faultState.remaining = parseFaultSpec(spec)
	faultState.mu.Unlock()
}

// ConsumeFault returns true when the configured AMBI_GPU_FAULT rule triggers
// for stage, decrementing any bounded count.
func ConsumeFault(stage FaultStage) bool {
	faultState.mu.Lock()
	defer faultState.mu.Unlock()
	ensureFaultInitLocked()
	if faultState.stage != stage || faultState.remaining == 0 {
		return false
	}
	if faultState.remaining > 0 {
		faultState.remaining--
	}
	return true
}

// FaultEnvValue returns the active AMBI_GPU_FAULT specification.
func FaultEnvValue() string {
	faultState.mu.Lock()
	defer faultState.mu.Unlock()
	ensureFaultInitLocked()
	return faultState.raw
}
