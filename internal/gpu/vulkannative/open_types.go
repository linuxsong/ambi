package vulkannative

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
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
// unsupported OS or architecture.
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
	CompatibleSurface       *platform.SurfaceTarget
}

// CandidateDiagnostic describes one enumerated Vulkan device and its selection outcome.
type CandidateDiagnostic struct {
	Info   webgpu.AdapterInfo
	Status string
	Reason string
	Stage  webgpu.Stage
}

// FormatFeatureDiagnostic records Channel B format probe results for one Vulkan format.
type FormatFeatureDiagnostic struct {
	Format              uint32
	LinearFeatures      uint32
	OptimalFeatures     uint32
	BufferFeatures      uint32
	ImageSupported      bool
	DRMModifierLinked   bool
	DRMModifierCount    uint32
	DRMModifierFeatures uint32
	DRMModifierSampled  bool
}

// ChannelBFeatures records optional external memory, semaphore, YCbCr, and format probe facts.
type ChannelBFeatures struct {
	SamplerYCbCrConversion  bool
	HasExternalMemoryFD     bool
	HasExternalMemoryDMABuf bool
	HasDRMFormatModifier    bool
	HasExternalSemaphoreFD  bool
	HasQueueFamilyForeign   bool
	Formats                 []FormatFeatureDiagnostic
}

// OpenReport captures a read-only diagnostic snapshot of one Open attempt.
type OpenReport struct {
	FormatVersion              int
	Backend                    webgpu.Backend
	AdapterFilter              string
	MaxInFlight                int
	Selected                   *webgpu.AdapterInfo
	DeviceUUID                 string
	MaxMemoryAllocationCount   uint32
	NonCoherentAtomSize        uint64
	MaxMemoryAllocationSize    uint64
	ChannelBFeatures           *ChannelBFeatures
	XlibWSIEnabled             bool
	WaylandWSIEnabled          bool
	SwapchainEnabled           bool
	SwapchainColorspaceEnabled bool
	Candidates                 []CandidateDiagnostic
	ErrorStage                 webgpu.Stage
	Error                      string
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
	if s := r.Selected; s != nil {
		fmt.Fprintf(b, "  selected_adapter: %s\n", s.Name)
		fmt.Fprintf(b, "    type: %s (software=%v, virtual=%v)\n", s.Type, s.Software, s.Virtual)
		fmt.Fprintf(b, "    driver: %q description: %q\n", s.Driver, s.Description)
		fmt.Fprintf(b, "    vendor_id: 0x%04x device_id: 0x%04x\n", s.VendorID, s.DeviceID)
		fmt.Fprintf(b, "    max_texture_dimension_2d: %d\n", s.MaxTextureDimension2D)
	}
	if r.DeviceUUID != "" {
		fmt.Fprintf(b, "  device_uuid: %s\n", r.DeviceUUID)
	}
	if r.MaxMemoryAllocationCount > 0 || r.NonCoherentAtomSize > 0 || r.MaxMemoryAllocationSize > 0 {
		fmt.Fprintf(b, "  memory_limits: max_alloc_count=%d non_coherent_atom_size=%d max_alloc_size=%d\n",
			r.MaxMemoryAllocationCount, r.NonCoherentAtomSize, r.MaxMemoryAllocationSize)
	}
	if cb := r.ChannelBFeatures; cb != nil {
		fmt.Fprintf(b, "  channel_b_features: ycbcr=%v ext_mem_fd=%v dmabuf=%v drm_modifier=%v ext_sem_fd=%v foreign_queue=%v formats=%d\n",
			cb.SamplerYCbCrConversion, cb.HasExternalMemoryFD, cb.HasExternalMemoryDMABuf,
			cb.HasDRMFormatModifier, cb.HasExternalSemaphoreFD, cb.HasQueueFamilyForeign, len(cb.Formats))
	}
	if r.XlibWSIEnabled || r.WaylandWSIEnabled || r.SwapchainEnabled || r.SwapchainColorspaceEnabled {
		fmt.Fprintf(b, "  wsi: xlib=%v wayland=%v swapchain=%v colorspace=%v\n",
			r.XlibWSIEnabled, r.WaylandWSIEnabled, r.SwapchainEnabled, r.SwapchainColorspaceEnabled)
	}
	if r.Error != "" {
		fmt.Fprintf(b, "  error: stage=%s %s\n", r.ErrorStage, r.Error)
	}
	fmt.Fprintf(b, "  candidates (%d):\n", len(r.Candidates))
	for i := range r.Candidates {
		c := &r.Candidates[i]
		fmt.Fprintf(b, "    [%d] %s type=%s vendor=0x%04x device=0x%04x driver=%q status=%s",
			i, c.Info.Name, c.Info.Type, c.Info.VendorID, c.Info.DeviceID, c.Info.Driver, c.Status)
		if c.Reason != "" {
			fmt.Fprintf(b, " reason=%q", c.Reason)
		}
		b.WriteByte('\n')
	}
}

func emitDiagnosticReportTo(w io.Writer, rep *OpenReport, suppress bool) {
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
		if isDiagnosticEnvKey(k) {
			out = append(out, kv)
		}
	}
	slices.Sort(out)
	return out
}

func isDiagnosticEnvKey(key string) bool {
	if strings.HasPrefix(key, "AMBI_") || strings.HasPrefix(key, "MESA_VK_") {
		return true
	}
	switch key {
	case "VK_ICD_FILENAMES", "VK_DRIVER_FILES", "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "DISPLAY", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP":
		return true
	}
	return false
}
