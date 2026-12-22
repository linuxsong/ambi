package metalnative

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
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

// ErrUnsupported is returned when opening the native Metal backend on an
// unsupported OS or architecture.
var ErrUnsupported = errors.New("gpu: native metal backend requires darwin/arm64")

const (
	defaultMaxInFlight = 1
	maxInFlightLimit   = 4
	maxAdapterAttempts = 4
)

// OpenOptions controls adapter filtering and command queue depth during OpenWithOptions.
type OpenOptions struct {
	ExcludeSoftware bool
	ForceSoftware   bool
	AdapterOverride string
	// MaxInFlight bounds concurrent in-flight command buffer submissions.
	// Values <= 1 normalize to single-slot mode; values above the backend
	// limit clamp to the supported upper bound.
	MaxInFlight int
	// SuppressDiagnosticPrint disables the automatic AMBI_GPU_INFO=1 stderr
	// report inside OpenWithOptions so callers that print an enriched report
	// avoid duplicate output.
	SuppressDiagnosticPrint bool
}

func normalizeMaxInFlight(n int) int {
	if n <= defaultMaxInFlight {
		return defaultMaxInFlight
	}
	if n > maxInFlightLimit {
		return maxInFlightLimit
	}
	return n
}

// CandidateDiagnostic describes one enumerated Metal device and its selection outcome.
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

func parseHexU32(s string, requirePrefix bool) (uint32, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasPrefix(s, "0x") {
		s = s[2:]
	} else if requirePrefix {
		return 0, false
	}
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	return uint32(v), err == nil
}

func resolveAdapterFilter(opts OpenOptions) adapterFilter {
	raw := opts.AdapterOverride
	if raw == "" {
		raw = os.Getenv(AdapterEnv)
	}
	return parseAdapterFilter(raw)
}

func parseAdapterFilter(raw string) adapterFilter {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return adapterFilter{raw: "auto", kind: filterAuto}
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "hardware":
		return adapterFilter{raw: trimmed, kind: filterHardware}
	case "software":
		return adapterFilter{raw: trimmed, kind: filterSoftware}
	}
	if left, right, ok := strings.Cut(lower, ":"); ok {
		if v, vok := parseHexU32(left, true); vok {
			if d, dok := parseHexU32(right, false); dok {
				return adapterFilter{raw: trimmed, kind: filterVendorDeviceID, vendorID: v, deviceID: d}
			}
		}
	}
	if id, ok := parseHexU32(lower, true); ok {
		return adapterFilter{raw: trimmed, kind: filterDeviceID, deviceID: id}
	}
	return adapterFilter{raw: trimmed, kind: filterNameSubstr, substr: lower}
}

func filterRejectReason(info webgpu.AdapterInfo, filter adapterFilter, opts OpenOptions) string {
	mismatch := false
	switch filter.kind {
	case filterHardware:
		mismatch = info.Software
	case filterSoftware:
		mismatch = !info.Software
	case filterDeviceID:
		mismatch = info.DeviceID != filter.deviceID
	case filterVendorDeviceID:
		mismatch = info.VendorID != filter.vendorID || info.DeviceID != filter.deviceID
	case filterNameSubstr:
		mismatch = !strings.Contains(strings.ToLower(info.Name), filter.substr)
	case filterAuto:
		if opts.ForceSoftware && !info.Software {
			return "skipped by software fallback mode"
		}
		if opts.ExcludeSoftware && info.Software {
			return "skipped by hardware-only recovery phase"
		}
		return ""
	}
	if mismatch {
		return "skipped by " + AdapterEnv + "=" + filter.raw
	}
	return ""
}

// FormatCandidateSummary formats all enumerated candidates and their outcomes for error messages.
func FormatCandidateSummary(diags []CandidateDiagnostic) string {
	if len(diags) == 0 {
		return "no adapters enumerated"
	}
	parts := make([]string, len(diags))
	for i, d := range diags {
		label := d.Info.Name
		if label == "" {
			label = "unknown adapter"
		}
		if d.Info.Backend != webgpu.BackendUndefined {
			label += " (" + d.Info.Backend.String() + ")"
		}
		reason := d.Reason
		if reason == "" {
			reason = d.Status
		}
		parts[i] = label + ": " + reason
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
		if r.MaxInFlight > 0 {
			fmt.Fprintf(&b, "  max_in_flight: %d\n", r.MaxInFlight)
		}
		if s := r.Selected; s != nil {
			fmt.Fprintf(&b, "  selected_adapter: %s\n    type: %s (software=%v, virtual=%v)\n    driver: %q description: %q\n    vendor_id: 0x%04x device_id: 0x%04x\n    max_texture_dimension_2d: %d\n",
				s.Name, s.Type, s.Software, s.Virtual, s.Driver, s.Description, s.VendorID, s.DeviceID, s.MaxTextureDimension2D)
		}
		if r.Error != "" {
			fmt.Fprintf(&b, "  error: stage=%s %s\n", r.ErrorStage, r.Error)
		}
		fmt.Fprintf(&b, "  candidates (%d):\n", len(r.Candidates))
		for i, c := range r.Candidates {
			fmt.Fprintf(&b, "    [%d] %s type=%s vendor=0x%04x device=0x%04x status=%s",
				i, c.Info.Name, c.Info.Type, c.Info.VendorID, c.Info.DeviceID, c.Status)
			if c.Reason != "" {
				fmt.Fprintf(&b, " reason=%q", c.Reason)
			}
			b.WriteByte('\n')
		}
	}
	var envLines []string
	for _, kv := range environ {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "AMBI_") {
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

func emitDiagnosticReportTo(w io.Writer, rep *OpenReport, suppress bool) {
	if w != nil && !suppress && os.Getenv(InfoEnv) == "1" && rep != nil {
		_, _ = fmt.Fprint(w, rep.FormatDiagnosticReport("offscreen", os.Environ()))
	}
}

func markUntriedCandidates(diags []CandidateDiagnostic) {
	for i := range diags {
		if diags[i].Status == "" {
			diags[i].Status = "not_tried"
		}
	}
}

func isVirtualMetalAdapterName(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "paravirtual") ||
		strings.Contains(lower, "virtual") ||
		strings.Contains(lower, "parallels") ||
		strings.Contains(lower, "vmware") ||
		strings.Contains(lower, "qemu")
}

// classifyMetalAdapter derives AdapterType and Virtual classification from
// Metal device metadata without misclassifying virtual GPUs as software.
func classifyMetalAdapter(name string, hasUnifiedMemory bool) (webgpu.AdapterType, bool) {
	if isVirtualMetalAdapterName(name) {
		return webgpu.AdapterTypeVirtual, true
	}
	if hasUnifiedMemory {
		return webgpu.AdapterTypeIntegrated, false
	}
	return webgpu.AdapterTypeDiscrete, false
}

func metalCandidateRank(adType webgpu.AdapterType, headless bool) int {
	var base int
	switch adType {
	case webgpu.AdapterTypeIntegrated:
		base = 0
	case webgpu.AdapterTypeDiscrete:
		base = 1
	case webgpu.AdapterTypeOther:
		base = 2
	case webgpu.AdapterTypeVirtual:
		base = 3
	case webgpu.AdapterTypeSoftware:
		base = 4
	default:
		base = 2
	}
	rank := base * 2
	if headless {
		rank++
	}
	return rank
}

type metalCandidate struct {
	handle     uintptr
	registryID uint64 // internal deduplication only; never exposed as AdapterInfo.DeviceID
	info       webgpu.AdapterInfo
	maxBufLen  uint64
	headless   bool
}

func (c metalCandidate) sameDevice(other metalCandidate) bool {
	if c.handle != 0 && c.handle == other.handle {
		return true
	}
	return c.registryID != 0 && c.registryID == other.registryID
}

// planMetalCandidates filters, prioritizes, and bounds enumerated candidates to
// at most maxAdapterAttempts attempts. Candidates beyond the attempt budget are
// marked skipped with an explicit budget-exhausted reason.
func planMetalCandidates(candidates []metalCandidate, filter adapterFilter, opts OpenOptions) ([]int, []CandidateDiagnostic) {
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
		eligible = append(eligible, i)
	}

	slices.SortStableFunc(eligible, func(a, b int) int {
		ra := metalCandidateRank(candidates[a].info.Type, candidates[a].headless)
		rb := metalCandidateRank(candidates[b].info.Type, candidates[b].headless)
		if ra != rb {
			return ra - rb
		}
		return a - b
	})

	if len(eligible) <= maxAdapterAttempts {
		return eligible, diags
	}
	planned := eligible[:maxAdapterAttempts]
	for _, idx := range eligible[maxAdapterAttempts:] {
		diags[idx].Status = "skipped"
		diags[idx].Reason = fmt.Sprintf("attempt budget (%d) exhausted", maxAdapterAttempts)
		diags[idx].Stage = webgpu.StageAdapter
	}
	return planned, diags
}

type metalAdapterOps struct {
	enumerate     func() []metalCandidate
	systemDefault func() (metalCandidate, bool)
	createQueue   func(c metalCandidate) (uintptr, string, error)
	releaseDevice func(handle uintptr)
}

type selectedMetalAdapter struct {
	candidate metalCandidate
	queue     uintptr
	diags     []CandidateDiagnostic
}

func releaseMetalCandidates(candidates []metalCandidate, keepIdx int, release func(uintptr)) {
	if release == nil {
		return
	}
	for i, c := range candidates {
		if i != keepIdx && c.handle != 0 {
			release(c.handle)
		}
	}
}

func findSameCandidate(candidates []metalCandidate, target metalCandidate) int {
	for i, c := range candidates {
		if c.sameDevice(target) {
			return i
		}
	}
	return -1
}

// selectMetalAdapter executes candidate enumeration, filtering, priority
// ordering, bounded retry attempts, and MTLCreateSystemDefaultDevice fallback
// while ensuring every unchosen device handle is released symmetrically.
func selectMetalAdapter(filter adapterFilter, opts OpenOptions, ops metalAdapterOps) (selectedMetalAdapter, webgpu.Stage, error) {
	var candidates []metalCandidate
	if ops.enumerate != nil {
		candidates = ops.enumerate()
	}

	planned, diags := planMetalCandidates(candidates, filter, opts)
	var deepestErr error
	attempts := 0
	for _, idx := range planned {
		attempts++
		queue, reason, err := ops.createQueue(candidates[idx])
		if err == nil && queue != 0 {
			diags[idx].Status = "selected"
			markUntriedCandidates(diags)
			releaseMetalCandidates(candidates, idx, ops.releaseDevice)
			return selectedMetalAdapter{
				candidate: candidates[idx],
				queue:     queue,
				diags:     diags,
			}, webgpu.StageUnknown, nil
		}
		if reason == "" && err != nil {
			reason = err.Error()
		}
		diags[idx].Status = "failed"
		diags[idx].Reason = reason
		diags[idx].Stage = webgpu.StageDevice
		deepestErr = err
	}

	if sel, ok, err := trySystemDefaultFallback(candidates, planned, &diags, filter, opts, attempts, ops); ok {
		releaseMetalCandidates(candidates, -1, ops.releaseDevice)
		return sel, webgpu.StageUnknown, nil
	} else if err != nil {
		deepestErr = err
	}

	releaseMetalCandidates(candidates, -1, ops.releaseDevice)
	if deepestErr != nil {
		return selectedMetalAdapter{diags: diags}, webgpu.StageDevice, fmt.Errorf("%w: %s", deepestErr, FormatCandidateSummary(diags))
	}
	if len(diags) == 0 {
		return selectedMetalAdapter{diags: diags}, webgpu.StageAdapter, fmt.Errorf("%w: no Metal devices found", webgpu.ErrNoAdapter)
	}
	return selectedMetalAdapter{diags: diags}, webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, FormatCandidateSummary(diags))
}

func trySystemDefaultFallback(
	candidates []metalCandidate,
	tried []int,
	diags *[]CandidateDiagnostic,
	filter adapterFilter,
	opts OpenOptions,
	attempts int,
	ops metalAdapterOps,
) (selectedMetalAdapter, bool, error) {
	if ops.systemDefault == nil || attempts >= maxAdapterAttempts {
		return selectedMetalAdapter{}, false, nil
	}
	def, ok := ops.systemDefault()
	if !ok {
		return selectedMetalAdapter{}, false, nil
	}

	releaseDef := func() {
		if ops.releaseDevice != nil && def.handle != 0 {
			ops.releaseDevice(def.handle)
		}
	}

	if matchIdx := findSameCandidate(candidates, def); matchIdx >= 0 {
		if slices.Contains(tried, matchIdx) {
			*diags = append(*diags, CandidateDiagnostic{
				Info:   def.info,
				Status: "skipped",
				Reason: "system default matches already-failed enumerated device",
				Stage:  webgpu.StageDevice,
			})
		}
		// If the device was already skipped by the filter during enumeration,
		// avoid duplicating its diagnostic entry while still releasing def.handle.
		releaseDef()
		return selectedMetalAdapter{}, false, nil
	}

	defDiag := CandidateDiagnostic{Info: def.info}
	if reason := filterRejectReason(def.info, filter, opts); reason != "" {
		defDiag.Status = "skipped"
		defDiag.Reason = reason
		defDiag.Stage = webgpu.StageAdapter
		*diags = append(*diags, defDiag)
		releaseDef()
		return selectedMetalAdapter{}, false, nil
	}

	queue, reason, err := ops.createQueue(def)
	if err == nil && queue != 0 {
		defDiag.Status = "selected"
		*diags = append(*diags, defDiag)
		return selectedMetalAdapter{
			candidate: def,
			queue:     queue,
			diags:     *diags,
		}, true, nil
	}
	if reason == "" && err != nil {
		reason = err.Error()
	}
	defDiag.Status = "failed"
	defDiag.Reason = reason
	defDiag.Stage = webgpu.StageDevice
	*diags = append(*diags, defDiag)
	releaseDef()
	return selectedMetalAdapter{}, false, err
}
