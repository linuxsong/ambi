package d3d11native

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	maxAdapterAttempts      = 4
	dxgiAdapterFlagSoftware = uint32(0x2)
	warpVendorID            = uint32(0x1414)
	warpDeviceID            = uint32(0x008C)
	d3d11MaxTextureDim2D    = uint32(16384)
)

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

// AutoAdapterPolicy reports whether AMBI_GPU_ADAPTER is unset or "auto".
func AutoAdapterPolicy() bool {
	return parseAdapterFilter(os.Getenv(AdapterEnv)).kind == filterAuto
}

func isSoftwareDXGIAdapter(vendorID, deviceID, flags uint32) bool {
	return flags&dxgiAdapterFlagSoftware != 0 || (vendorID == warpVendorID && deviceID == warpDeviceID)
}

func isVirtualDXGIAdapter(vendorID uint32, name string) bool {
	switch vendorID {
	case 0x15AD, // VMware
		0x80EE, // VirtualBox
		0x1AF4, // VirtIO / Red Hat
		0x1234, // QEMU
		0x1AB8: // Parallels
		return true
	}
	lower := strings.ToLower(name)
	for _, tok := range []string{
		"vmware",
		"virtualbox",
		"virtio",
		"parallels",
		"hyper-v",
		"remote display",
		"basic display",
		"basic render",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func classifyD3D11Adapter(vendorID, deviceID, flags uint32, dedicatedVideoBytes uint64, name string) (webgpu.AdapterType, bool) {
	if isSoftwareDXGIAdapter(vendorID, deviceID, flags) {
		return webgpu.AdapterTypeSoftware, true
	}
	if isVirtualDXGIAdapter(vendorID, name) {
		return webgpu.AdapterTypeVirtual, false
	}
	if dedicatedVideoBytes == 0 {
		return webgpu.AdapterTypeIntegrated, false
	}
	// Unknown non-software adapters with dedicated VRAM are treated as discrete.
	if vendorID == 0x10DE || vendorID == 0x1002 || vendorID == 0x8086 || vendorID == 0x5143 || vendorID == 0x1AE0 {
		return webgpu.AdapterTypeDiscrete, false
	}
	return webgpu.AdapterTypeOther, false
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

type d3d11AdapterCandidate struct {
	handle      uintptr //nolint:unused // used by device_windows.go
	driverType  uint32  //nolint:unused // used by device_windows.go
	luidLow     uint32  //nolint:unused // used by device_windows.go
	luidHigh    int32   //nolint:unused // used by device_windows.go
	flags       uint32  //nolint:unused // used by device_windows.go
	info        webgpu.AdapterInfo
	compatible  bool
	rejectCause string
	rejectStage webgpu.Stage
}

func planD3D11Candidates(candidates []d3d11AdapterCandidate, filter adapterFilter, opts OpenOptions) ([]int, []CandidateDiagnostic) {
	diags := make([]CandidateDiagnostic, len(candidates))
	eligible := make([]int, 0, len(candidates))

	for i := range candidates {
		c := &candidates[i]
		diags[i] = CandidateDiagnostic{Info: c.info}
		if !c.compatible {
			diags[i].Status = "rejected"
			diags[i].Reason = c.rejectCause
			if diags[i].Reason == "" {
				diags[i].Reason = "incompatible DXGI adapter"
			}
			diags[i].Stage = c.rejectStage
			if diags[i].Stage == webgpu.StageUnknown {
				diags[i].Stage = webgpu.StageAdapter
			}
			continue
		}
		if reason := filterRejectReason(c.info, filter, opts); reason != "" {
			diags[i].Status = "skipped"
			diags[i].Reason = reason
			diags[i].Stage = webgpu.StageAdapter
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

	planned := selectAttemptBudget(candidates, eligible, filter, opts)
	inPlan := make(map[int]bool, len(planned))
	for _, idx := range planned {
		inPlan[idx] = true
	}
	for _, idx := range eligible {
		if !inPlan[idx] {
			diags[idx].Status = "skipped"
			diags[idx].Reason = fmt.Sprintf("attempt budget (%d) exhausted", maxAdapterAttempts)
			diags[idx].Stage = webgpu.StageAdapter
		}
	}
	return planned, diags
}

func selectAttemptBudget(candidates []d3d11AdapterCandidate, eligible []int, filter adapterFilter, opts OpenOptions) []int {
	if filter.kind != filterAuto || opts.ExcludeSoftware || opts.ForceSoftware {
		return eligible[:maxAdapterAttempts]
	}
	firstSoftwarePos := -1
	for pos, idx := range eligible {
		if candidates[idx].info.Software {
			firstSoftwarePos = pos
			break
		}
	}
	if firstSoftwarePos < maxAdapterAttempts {
		return eligible[:maxAdapterAttempts]
	}
	planned := make([]int, 0, maxAdapterAttempts)
	planned = append(planned, eligible[:maxAdapterAttempts-1]...)
	planned = append(planned, eligible[firstSoftwarePos])
	return planned
}

func markUntriedCandidates(diags []CandidateDiagnostic) { //nolint:unused // used by device_windows.go
	for i := range diags {
		if diags[i].Status == "" {
			diags[i].Status = "not_tried"
		}
	}
}

// FormatCandidateSummary formats all enumerated candidates and their outcomes for error messages.
func FormatCandidateSummary(diags []CandidateDiagnostic) string {
	if len(diags) == 0 {
		return "no adapters enumerated"
	}
	parts := make([]string, len(diags))
	for i := range diags {
		d := &diags[i]
		label := formatAdapterShortLabel(d.Info)
		reason := d.Reason
		if reason == "" {
			reason = d.Status
		}
		parts[i] = label + ": " + reason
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
