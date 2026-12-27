package d3d11native

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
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

// ErrUnsupported is returned when opening the native D3D11 backend on an
// unsupported OS or architecture.
var ErrUnsupported = errors.New("gpu: native d3d11 backend requires windows/amd64 or windows/arm64")

const (
	defaultMaxInFlight = 1
	maxInFlightLimit   = 4
)

// OpenOptions controls adapter filtering and command queue depth during OpenWithOptions.
type OpenOptions struct {
	ExcludeSoftware         bool
	ForceSoftware           bool
	AdapterOverride         string
	MaxInFlight             int // Normalized into [1, 4]; values <= 1 default to 1.
	SuppressDiagnosticPrint bool
}

// CandidateDiagnostic describes one enumerated DXGI adapter and its selection outcome.
type CandidateDiagnostic struct {
	Info   webgpu.AdapterInfo
	Status string
	Reason string
	Stage  webgpu.Stage
}

// FormatSupportDiagnostic captures CheckFormatSupport results for one DXGI format.
type FormatSupportDiagnostic struct {
	Format   uint32
	Support  uint32
	HRESULT  uint32
	Required uint32
	OK       bool
}

// OpenReport captures a read-only diagnostic snapshot of one Open attempt.
type OpenReport struct {
	FormatVersion            int
	Backend                  webgpu.Backend
	AdapterFilter            string
	MaxInFlight              int
	AdapterEnumPath          string
	AdapterLUID              string
	UsedWARP                 bool
	FeatureLevel             uint32
	ConstantBufferOffsetting bool
	ConstantBufferPartial    bool
	Selected                 *webgpu.AdapterInfo
	FormatProbes             []FormatSupportDiagnostic
	Candidates               []CandidateDiagnostic
	ErrorStage               webgpu.Stage
	Error                    string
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

// FormatDiagnosticReport formats a versioned diagnostic report for AMBI_GPU_INFO=1.
func (r *OpenReport) FormatDiagnosticReport(windowBackend string, environ []string) string {
	var b strings.Builder
	ver := DiagnosticReportVersion
	if r != nil && r.FormatVersion > 0 {
		ver = r.FormatVersion
	}
	fmt.Fprintf(&b, "ambi GPU info (version %d)\n", ver)
	if windowBackend != "" {
		fmt.Fprintf(&b, "  window_backend: %s\n", windowBackend)
	}
	if r != nil {
		writeReportBody(&b, r)
	}
	envLines := collectDiagnosticEnv(environ)
	fmt.Fprintf(&b, "  environment (%d):\n", len(envLines))
	for _, line := range envLines {
		fmt.Fprintf(&b, "    %s\n", line)
	}
	return b.String()
}

func writeReportBody(b *strings.Builder, r *OpenReport) {
	if r.Backend != webgpu.BackendUndefined {
		fmt.Fprintf(b, "  gpu_backend: %s\n", r.Backend)
	}
	if r.AdapterFilter != "" {
		fmt.Fprintf(b, "  adapter_filter: %s\n", r.AdapterFilter)
	}
	if r.MaxInFlight > 0 {
		fmt.Fprintf(b, "  max_in_flight: %d\n", r.MaxInFlight)
	}
	if r.AdapterEnumPath != "" {
		fmt.Fprintf(b, "  adapter_enum_path: %s (warp=%v)\n", r.AdapterEnumPath, r.UsedWARP)
	}
	if r.FeatureLevel != 0 {
		fmt.Fprintf(b, "  feature_level: 0x%x cb_offsetting=%v cb_partial=%v\n",
			r.FeatureLevel, r.ConstantBufferOffsetting, r.ConstantBufferPartial)
	}
	if s := r.Selected; s != nil {
		fmt.Fprintf(b, "  selected_adapter: %s\n", s.Name)
		fmt.Fprintf(b, "    type: %s (software=%v, virtual=%v)\n", s.Type, s.Software, s.Virtual)
		fmt.Fprintf(b, "    driver: %q description: %q\n", s.Driver, s.Description)
		fmt.Fprintf(b, "    vendor_id: 0x%04x device_id: 0x%04x luid=%s\n", s.VendorID, s.DeviceID, r.AdapterLUID)
		fmt.Fprintf(b, "    max_texture_dimension_2d: %d\n", s.MaxTextureDimension2D)
	}
	if r.Error != "" {
		fmt.Fprintf(b, "  error: stage=%s %s\n", r.ErrorStage, r.Error)
	}
	fmt.Fprintf(b, "  candidates (%d):\n", len(r.Candidates))
	for i := range r.Candidates {
		c := &r.Candidates[i]
		fmt.Fprintf(b, "    [%d] %s type=%s vendor=0x%04x device=0x%04x status=%s",
			i, c.Info.Name, c.Info.Type, c.Info.VendorID, c.Info.DeviceID, c.Status)
		if c.Reason != "" {
			fmt.Fprintf(b, " reason=%q", c.Reason)
		}
		b.WriteByte('\n')
	}
}

func emitDiagnosticReportTo(w io.Writer, rep *OpenReport, suppress bool) { //nolint:unused // used by device_windows.go
	if w != nil && !suppress && os.Getenv(InfoEnv) == "1" && rep != nil {
		_, _ = fmt.Fprint(w, rep.FormatDiagnosticReport("offscreen", os.Environ()))
	}
}

func collectDiagnosticEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "AMBI_") {
			out = append(out, kv)
		}
	}
	slices.Sort(out)
	return out
}
