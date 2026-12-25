package vulkannative

import (
	"errors"
	"os"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	// AdapterEnv selects adapter filtering policy: auto, hardware, software,
	// a hex deviceID, a vendor:device pair, or a case-insensitive name substring.
	AdapterEnv = "AMBI_GPU_ADAPTER"

	// InfoEnv prints a versioned GPU diagnostic report to stderr when set to "1".
	InfoEnv = "AMBI_GPU_INFO"

	// DiagnosticReportVersion versions the text schema printed for AMBI_GPU_INFO=1.
	DiagnosticReportVersion = 1
)

// ErrUnsupported is returned when opening the native Vulkan backend on an
// unsupported target or before device creation lands in Stage 1A.
var ErrUnsupported = errors.New("gpu: native vulkan backend requires linux/amd64 or linux/arm64")

const (
	defaultMaxInFlight = 1
	maxInFlightLimit   = 4
)

// OpenOptions controls adapter filtering and command queue depth during OpenWithOptions.
type OpenOptions struct {
	ExcludeSoftware         bool
	ForceSoftware           bool
	AdapterOverride         string
	MaxInFlight             int
	SuppressDiagnosticPrint bool
}

// CandidateDiagnostic describes one enumerated Vulkan device and its selection outcome.
type CandidateDiagnostic struct {
	Info   webgpu.AdapterInfo
	Status string
	Reason string
	Stage  webgpu.Stage
}

// OpenReport captures a read-only diagnostic snapshot of one Open attempt.
type OpenReport struct {
	FormatVersion int
	Backend       webgpu.Backend
	AdapterFilter string
	MaxInFlight   int
	Selected      *webgpu.AdapterInfo
	Candidates    []CandidateDiagnostic
	ErrorStage    webgpu.Stage
	Error         string
}

func adapterFilterRaw(opts OpenOptions) string {
	raw := opts.AdapterOverride
	if raw == "" {
		raw = os.Getenv(AdapterEnv)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return "auto"
	}
	return trimmed
}

func normalizeOpenOptions(opts OpenOptions) (adapterFilter string, maxInFlight int) {
	adapterFilter = adapterFilterRaw(opts)
	maxInFlight = opts.MaxInFlight
	if maxInFlight <= defaultMaxInFlight {
		maxInFlight = defaultMaxInFlight
	} else if maxInFlight > maxInFlightLimit {
		maxInFlight = maxInFlightLimit
	}
	return adapterFilter, maxInFlight
}
