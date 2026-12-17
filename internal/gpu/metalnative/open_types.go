package metalnative

import (
	"errors"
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

	// DiagnosticReportVersion versions the text schema printed for AMBI_GPU_INFO=1.
	DiagnosticReportVersion = 1
)

// ErrUnsupported is returned when opening the native Metal backend on an
// unsupported OS or architecture.
var ErrUnsupported = errors.New("gpu: native metal backend requires darwin/arm64")

// OpenOptions controls adapter filtering during OpenWithOptions.
type OpenOptions struct {
	ExcludeSoftware bool
	ForceSoftware   bool
	AdapterOverride string
}

// CandidateDiagnostic describes one enumerated Metal device and why it was
// chosen, skipped, rejected, or failed.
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
	Selected      *webgpu.AdapterInfo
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

// FormatCandidateSummary formats all enumerated candidates and their outcomes for error messages.
func FormatCandidateSummary(diags []CandidateDiagnostic) string {
	if len(diags) == 0 {
		return "no adapters enumerated"
	}
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		label := d.Info.Name
		if label == "" {
			label = "unknown adapter"
		}
		if d.Info.Backend != webgpu.BackendUndefined {
			label = fmt.Sprintf("%s (%s)", label, d.Info.Backend.String())
		}
		reason := d.Reason
		if reason == "" {
			reason = d.Status
		}
		parts = append(parts, fmt.Sprintf("%s: %s", label, reason))
	}
	return strings.Join(parts, "; ")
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
	var envLines []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, "AMBI_") {
			envLines = append(envLines, kv)
		}
	}
	slices.Sort(envLines)
	fmt.Fprintf(&b, "  environment (%d):\n", len(envLines))
	for _, line := range envLines {
		fmt.Fprintf(&b, "    %s\n", line)
	}
	return b.String()
}

func emitDiagnosticReport(rep *OpenReport) {
	if os.Getenv(InfoEnv) != "1" || rep == nil {
		return
	}
	_, _ = fmt.Fprint(os.Stderr, rep.FormatDiagnosticReport("offscreen", os.Environ()))
}
