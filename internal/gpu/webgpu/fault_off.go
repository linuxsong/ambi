//go:build !ambi_gpufault

package webgpu

// FaultInjectionEnabled reports whether build-tag GPU fault injection is compiled in.
const FaultInjectionEnabled = false

// FaultStage identifies an injectable fault point (only active with -tags ambi_gpufault).
type FaultStage string

const (
	FaultInstance FaultStage = "instance"
	FaultAdapter  FaultStage = "adapter"
	FaultDevice   FaultStage = "device"
	FaultSurface  FaultStage = "surface"
	FaultPresent  FaultStage = "present"
	FaultLost     FaultStage = "lost"
)

// ConsumeFault is a compile-time no-op in default release builds.
func ConsumeFault(FaultStage) bool { return false }

// FaultEnvValue returns empty in default release builds.
func FaultEnvValue() string { return "" }
