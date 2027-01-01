//go:build !wasm && !android && !ios

package wgpunative

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	// AdapterEnv selects adapter filtering policy: auto, hardware, software,
	// a hex deviceID such as 0x2484, or a case-insensitive adapter name substring.
	AdapterEnv = "AMBI_GPU_ADAPTER"

	// InfoEnv prints a versioned GPU diagnostic report to stderr when set to "1".
	InfoEnv = "AMBI_GPU_INFO"

	// maxAdapterAttempts bounds how many candidates Open tries per open call.
	maxAdapterAttempts = 4

	// vkDriverIDMesaLLVMpipe is VK_DRIVER_ID_MESA_LLVMPIPE from Vulkan headers.
	vkDriverIDMesaLLVMpipe uint32 = 13

	// DiagnosticReportVersion versions the text schema printed for AMBI_GPU_INFO=1.
	DiagnosticReportVersion = 1
)

// OpenOptions controls adapter filtering during OpenWithOptions.
type OpenOptions struct {
	// ExcludeSoftware skips software adapters when AMBI_GPU_ADAPTER is auto.
	ExcludeSoftware bool
	// ForceSoftware selects only software adapters when AMBI_GPU_ADAPTER is auto.
	ForceSoftware bool
	// AdapterOverride overrides AMBI_GPU_ADAPTER when non-empty (tests).
	AdapterOverride string
}

// WaylandDriverInfo captures Linux Vulkan driver properties verified on Wayland.
type WaylandDriverInfo struct {
	Present                 bool
	DriverID                uint32
	DriverVersion           uint32
	DriverName              string
	DriverInfo              string
	PresentMode             string
	MesaPresentModeOverride string
	MesaHeadlessSwapchain   bool
}

// CandidateDiagnostic describes one enumerated adapter and why it was chosen,
// skipped, rejected, or failed.
type CandidateDiagnostic struct {
	Info   webgpu.AdapterInfo
	Status string // "selected", "skipped", "rejected", "failed"
	Reason string
	Stage  webgpu.Stage
}

// OpenReport captures a read-only diagnostic snapshot of one Open attempt.
type OpenReport struct {
	FormatVersion int
	WGPUVersion   string
	LibraryPath   string
	Backend       webgpu.Backend
	AdapterFilter string
	Selected      *webgpu.AdapterInfo
	SurfaceFormat webgpu.TextureFormat
	PresentMode   string
	WaylandDriver *WaylandDriverInfo
	Candidates    []CandidateDiagnostic
	ErrorStage    webgpu.Stage
	Error         string
}

type adapterFilterKind uint8

const (
	filterAuto adapterFilterKind = iota
	filterHardware
	filterSoftware
	filterDeviceID
	filterVendorDeviceID
	filterNameSubstr
)

type adapterFilter struct {
	raw      string
	kind     adapterFilterKind
	vendorID uint32
	deviceID uint32
	substr   string
}

func parseHexID(s string) (uint32, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if !strings.HasPrefix(s, "0x") || len(s) <= 2 {
		return 0, false
	}
	id, err := strconv.ParseUint(s[2:], 16, 32)
	if err != nil {
		return 0, false
	}
	return uint32(id), true
}

func parseAdapterFilter(raw string) adapterFilter {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return adapterFilter{raw: "auto", kind: filterAuto}
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "auto":
		return adapterFilter{raw: "auto", kind: filterAuto}
	case "hardware":
		return adapterFilter{raw: trimmed, kind: filterHardware}
	case "software":
		return adapterFilter{raw: trimmed, kind: filterSoftware}
	}
	if left, right, ok := strings.Cut(lower, ":"); ok {
		if v, vok := parseHexID(left); vok {
			if d, dok := parseHexID(right); dok {
				return adapterFilter{raw: trimmed, kind: filterVendorDeviceID, vendorID: v, deviceID: d}
			}
			// Also allow 0x<vendor>:<device> without a second 0x prefix.
			r := strings.TrimSpace(right)
			if r != "" && !strings.HasPrefix(r, "0x") {
				if d, err := strconv.ParseUint(r, 16, 32); err == nil {
					return adapterFilter{raw: trimmed, kind: filterVendorDeviceID, vendorID: v, deviceID: uint32(d)}
				}
			}
		}
	}
	if id, ok := parseHexID(lower); ok {
		return adapterFilter{raw: trimmed, kind: filterDeviceID, deviceID: id}
	}
	return adapterFilter{raw: trimmed, kind: filterNameSubstr, substr: lower}
}

// AutoAdapterPolicy reports whether AMBI_GPU_ADAPTER is unset or "auto", so
// device-loss recovery may perform a final software fallback after exhausting
// hardware attempts.
func AutoAdapterPolicy() bool {
	return parseAdapterFilter(os.Getenv(AdapterEnv)).kind == filterAuto
}

// classifyAdapter maps native adapter type and Vulkan driver metadata to
// AdapterType, Software, and Virtual flags.
func classifyAdapter(backend, nativeType uint32, name, driver string, vkDriverID uint32, hasVKDriver bool) (webgpu.AdapterType, bool, bool) {
	switch nativeType {
	case adapterTypeDiscreteGPU:
		return webgpu.AdapterTypeDiscrete, false, false
	case adapterTypeIntegratedGPU:
		return webgpu.AdapterTypeIntegrated, false, false
	case adapterTypeCPU:
		switch backend {
		case backendD3D12:
			return webgpu.AdapterTypeSoftware, true, false
		case backendVulkan:
			if hasVKDriver {
				if vkDriverID == vkDriverIDMesaLLVMpipe {
					return webgpu.AdapterTypeSoftware, true, false
				}
				return webgpu.AdapterTypeVirtual, false, true
			}
			if looksLikeSoftwareVulkan(name, driver) {
				return webgpu.AdapterTypeSoftware, true, false
			}
			return webgpu.AdapterTypeVirtual, false, true
		default:
			return webgpu.AdapterTypeSoftware, true, false
		}
	default:
		return webgpu.AdapterTypeOther, false, false
	}
}

func looksLikeSoftwareVulkan(name, driver string) bool {
	combined := strings.ToLower(name + " " + driver)
	return strings.Contains(combined, "llvmpipe") ||
		strings.Contains(combined, "lavapipe") ||
		strings.Contains(combined, "swiftshader")
}

func adapterPriorityRank(t webgpu.AdapterType) int {
	// Low-power preference: integrated > discrete > other > virtual > software.
	switch t {
	case webgpu.AdapterTypeIntegrated:
		return 0
	case webgpu.AdapterTypeDiscrete:
		return 1
	case webgpu.AdapterTypeOther:
		return 2
	case webgpu.AdapterTypeVirtual:
		return 3
	case webgpu.AdapterTypeSoftware:
		return 4
	default:
		return 2
	}
}

type adapterCandidate struct {
	index        int
	info         webgpu.AdapterInfo
	surfaceOK    bool
	surfaceErr   string
	surfaceFmt   webgpu.TextureFormat
	surfaceAlpha webgpu.AlphaMode
}

// planAdapterCandidates filters, sorts, and budgets enumerated candidates
// according to ADR-056 §4.4. It returns the ordered indices into candidates to
// attempt (at most maxAdapterAttempts) and initial diagnostics for every
// candidate (indices matching candidates).
func planAdapterCandidates(candidates []adapterCandidate, filter adapterFilter, opts OpenOptions) ([]int, []CandidateDiagnostic) {
	diags := make([]CandidateDiagnostic, len(candidates))
	eligible := make([]int, 0, len(candidates))

	for i, c := range candidates {
		diags[i] = CandidateDiagnostic{Info: c.info}
		if reason := filterRejectReason(c.info, filter, opts); reason != "" {
			diags[i].Status = "skipped"
			diags[i].Reason = reason
			diags[i].Stage = webgpu.StageAdapter
			continue
		}
		if !c.surfaceOK {
			diags[i].Status = "rejected"
			diags[i].Reason = c.surfaceErr
			if diags[i].Reason == "" {
				diags[i].Reason = "incompatible with surface"
			}
			diags[i].Stage = webgpu.StageSurface
			continue
		}
		eligible = append(eligible, i)
	}

	slices.SortStableFunc(eligible, func(a, b int) int {
		ra := adapterPriorityRank(candidates[a].info.Type)
		rb := adapterPriorityRank(candidates[b].info.Type)
		if ra != rb {
			return ra - rb
		}
		return a - b
	})

	if len(eligible) <= maxAdapterAttempts {
		return eligible, diags
	}

	// In auto mode without explicit software exclusion/forcing, reserve the
	// last slot of the budget for the first available software candidate when
	// more than maxAdapterAttempts hardware/virtual candidates exist.
	var planned []int
	if filter.kind == filterAuto && !opts.ExcludeSoftware && !opts.ForceSoftware {
		firstSoftwarePos := -1
		for pos, idx := range eligible {
			if candidates[idx].info.Software {
				firstSoftwarePos = pos
				break
			}
		}
		if firstSoftwarePos >= maxAdapterAttempts {
			planned = make([]int, 0, maxAdapterAttempts)
			planned = append(planned, eligible[:maxAdapterAttempts-1]...)
			planned = append(planned, eligible[firstSoftwarePos])
		} else {
			planned = eligible[:maxAdapterAttempts]
		}
	} else {
		planned = eligible[:maxAdapterAttempts]
	}

	selectedSet := make(map[int]bool, len(planned))
	for _, idx := range planned {
		selectedSet[idx] = true
	}
	for _, idx := range eligible {
		if !selectedSet[idx] {
			diags[idx].Status = "skipped"
			diags[idx].Reason = fmt.Sprintf("attempt budget (%d) exhausted", maxAdapterAttempts)
			diags[idx].Stage = webgpu.StageAdapter
		}
	}
	return planned, diags
}

func filterRejectReason(info webgpu.AdapterInfo, filter adapterFilter, opts OpenOptions) string {
	switch filter.kind {
	case filterHardware:
		if info.Software {
			return "skipped by " + AdapterEnv + "=" + filter.raw
		}
	case filterSoftware:
		if !info.Software {
			return "skipped by " + AdapterEnv + "=" + filter.raw
		}
	case filterDeviceID:
		if info.DeviceID != filter.deviceID {
			return "skipped by " + AdapterEnv + "=" + filter.raw
		}
	case filterVendorDeviceID:
		if info.VendorID != filter.vendorID || info.DeviceID != filter.deviceID {
			return "skipped by " + AdapterEnv + "=" + filter.raw
		}
	case filterNameSubstr:
		if !strings.Contains(strings.ToLower(info.Name), filter.substr) {
			return "skipped by " + AdapterEnv + "=" + filter.raw
		}
	case filterAuto:
		if opts.ForceSoftware && !info.Software {
			return "skipped by software fallback mode"
		}
		if opts.ExcludeSoftware && info.Software {
			return "skipped by hardware-only recovery phase"
		}
	}
	return ""
}

// FormatCandidateSummary formats all candidates and their outcomes for error messages.
func FormatCandidateSummary(diags []CandidateDiagnostic) string {
	if len(diags) == 0 {
		return "no adapters enumerated"
	}
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		label := formatAdapterShortLabel(d.Info)
		reason := d.Reason
		if reason == "" {
			reason = d.Status
		}
		parts = append(parts, fmt.Sprintf("%s: %s", label, reason))
	}
	return strings.Join(parts, "; ")
}

func formatAdapterShortLabel(info webgpu.AdapterInfo) string {
	name := info.Name
	if name == "" {
		name = "unknown adapter"
	}
	var tags []string
	if info.Backend != webgpu.BackendUndefined {
		tags = append(tags, info.Backend.String())
	}
	if info.Software {
		tags = append(tags, "software")
	} else if info.Virtual {
		tags = append(tags, "virtual")
	}
	if len(tags) == 0 {
		return name
	}
	return fmt.Sprintf("%s (%s)", name, strings.Join(tags, ", "))
}

func formatTextureFormat(f webgpu.TextureFormat) string {
	switch f {
	case webgpu.TextureFormatBGRA8Unorm:
		return "BGRA8Unorm"
	case webgpu.TextureFormatRGBA8Unorm:
		return "RGBA8Unorm"
	case webgpu.TextureFormatR8Unorm:
		return "R8Unorm"
	case webgpu.TextureFormatRGBA16Float:
		return "RGBA16Float"
	default:
		return "undefined"
	}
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
		if r.WGPUVersion != "" {
			fmt.Fprintf(&b, "  wgpu_native: %s", r.WGPUVersion)
			if r.LibraryPath != "" {
				fmt.Fprintf(&b, " (%s)", r.LibraryPath)
			}
			b.WriteByte('\n')
		}
		if r.Backend != webgpu.BackendUndefined {
			fmt.Fprintf(&b, "  gpu_backend: %s\n", r.Backend)
		}
		if r.AdapterFilter != "" {
			fmt.Fprintf(&b, "  adapter_filter: %s\n", r.AdapterFilter)
		}
		if r.Selected != nil {
			s := r.Selected
			fmt.Fprintf(&b, "  selected_adapter: %s\n", s.Name)
			fmt.Fprintf(&b, "    type: %s (software=%v, virtual=%v)\n", s.Type, s.Software, s.Virtual)
			fmt.Fprintf(&b, "    driver: %q description: %q\n", s.Driver, s.Description)
			fmt.Fprintf(&b, "    vendor_id: 0x%04x device_id: 0x%04x\n", s.VendorID, s.DeviceID)
			fmt.Fprintf(&b, "    max_texture_dimension_2d: %d (ambi limits: atlas=4096, max_image=8192)\n", s.MaxTextureDimension2D)
		}
		if r.SurfaceFormat != webgpu.TextureFormatUndefined || r.PresentMode != "" {
			fmt.Fprintf(&b, "  surface: format=%s present_mode=%s\n", formatTextureFormat(r.SurfaceFormat), r.PresentMode)
		}
		if r.WaylandDriver != nil && r.WaylandDriver.Present {
			wd := r.WaylandDriver
			fmt.Fprintf(&b, "  wayland_driver: id=%d version=%d present_mode=%s mesa_override=%q mesa_headless=%v\n",
				wd.DriverID, wd.DriverVersion, wd.PresentMode, wd.MesaPresentModeOverride, wd.MesaHeadlessSwapchain)
		}
		if r.Error != "" {
			fmt.Fprintf(&b, "  error: stage=%s %s\n", r.ErrorStage, r.Error)
		}
		fmt.Fprintf(&b, "  candidates (%d):\n", len(r.Candidates))
		for i, c := range r.Candidates {
			fmt.Fprintf(&b, "    [%d] %s type=%s vendor=0x%04x device=0x%04x driver=%q status=%s",
				i, c.Info.Name, c.Info.Type, c.Info.VendorID, c.Info.DeviceID, c.Info.Driver, c.Status)
			if c.Reason != "" {
				fmt.Fprintf(&b, " reason=%q", c.Reason)
			}
			b.WriteByte('\n')
		}
	}
	envLines := collectDiagnosticEnv(environ)
	fmt.Fprintf(&b, "  environment (%d):\n", len(envLines))
	for _, line := range envLines {
		fmt.Fprintf(&b, "    %s\n", line)
	}
	return b.String()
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
