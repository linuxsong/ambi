package metalnative

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestParseAdapterFilterAndRejectReason(t *testing.T) {
	hwInfo := webgpu.AdapterInfo{
		Name:     "Apple M5 Pro",
		Backend:  webgpu.BackendMetal,
		Type:     webgpu.AdapterTypeIntegrated,
		VendorID: 0x106b,
		DeviceID: 0x0042,
	}
	swInfo := webgpu.AdapterInfo{
		Name:     "Software Rasterizer",
		Backend:  webgpu.BackendMetal,
		Type:     webgpu.AdapterTypeSoftware,
		Software: true,
		VendorID: 0x106b,
		DeviceID: 0x0001,
	}

	cases := []struct {
		name         string
		raw          string
		opts         OpenOptions
		info         webgpu.AdapterInfo
		wantRaw      string
		wantKind     adapterFilterKind
		wantRejected bool
	}{
		{name: "EmptyMeansAuto", raw: "", info: hwInfo, wantRaw: "auto", wantKind: filterAuto},
		{name: "SpacesAuto", raw: "  AUTO ", info: hwInfo, wantRaw: "auto", wantKind: filterAuto},
		{name: "AutoExcludeSoftware", raw: "auto", opts: OpenOptions{ExcludeSoftware: true}, info: swInfo, wantRaw: "auto", wantKind: filterAuto, wantRejected: true},
		{name: "AutoForceSoftware", raw: "auto", opts: OpenOptions{ForceSoftware: true}, info: hwInfo, wantRaw: "auto", wantKind: filterAuto, wantRejected: true},
		{name: "HardwareAcceptsHW", raw: "hardware", info: hwInfo, wantRaw: "hardware", wantKind: filterHardware},
		{name: "HardwareRejectsSW", raw: "hardware", info: swInfo, wantRaw: "hardware", wantKind: filterHardware, wantRejected: true},
		{name: "SoftwareRejectsHW", raw: "software", info: hwInfo, wantRaw: "software", wantKind: filterSoftware, wantRejected: true},
		{name: "SoftwareAcceptsSW", raw: "software", info: swInfo, wantRaw: "software", wantKind: filterSoftware},
		{name: "VendorDeviceMatch", raw: "0x106b:0x0042", info: hwInfo, wantRaw: "0x106b:0x0042", wantKind: filterVendorDeviceID},
		{name: "VendorDeviceMismatch", raw: "0x106b:0x9999", info: hwInfo, wantRaw: "0x106b:0x9999", wantKind: filterVendorDeviceID, wantRejected: true},
		{name: "DeviceIDMatch", raw: "0x42", info: hwInfo, wantRaw: "0x42", wantKind: filterDeviceID},
		{name: "DeviceIDMismatch", raw: "0x99", info: hwInfo, wantRaw: "0x99", wantKind: filterDeviceID, wantRejected: true},
		{name: "NameSubstringMatch", raw: "m5 pro", info: hwInfo, wantRaw: "m5 pro", wantKind: filterNameSubstr},
		{name: "NameSubstringMismatch", raw: "radeon", info: hwInfo, wantRaw: "radeon", wantKind: filterNameSubstr, wantRejected: true},
		{name: "InvalidHexFallsBackToSubstr", raw: "0xzz", info: hwInfo, wantRaw: "0xzz", wantKind: filterNameSubstr, wantRejected: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := parseAdapterFilter(tc.raw)
			if f.raw != tc.wantRaw || f.kind != tc.wantKind {
				t.Fatalf("parseAdapterFilter(%q) = {raw:%q kind:%d}, want {raw:%q kind:%d}", tc.raw, f.raw, f.kind, tc.wantRaw, tc.wantKind)
			}
			reason := filterRejectReason(tc.info, f, tc.opts)
			if (reason != "") != tc.wantRejected {
				t.Fatalf("filterRejectReason() = %q, wantRejected=%v", reason, tc.wantRejected)
			}
		})
	}
}

func TestCandidateDiagnosticsAndReportFormatting(t *testing.T) {
	if got := FormatCandidateSummary(nil); got != "no adapters enumerated" {
		t.Fatalf("FormatCandidateSummary(nil) = %q", got)
	}

	diags := []CandidateDiagnostic{
		{
			Info:   webgpu.AdapterInfo{Name: "GPU-A", Backend: webgpu.BackendMetal, Type: webgpu.AdapterTypeIntegrated},
			Status: "selected",
		},
		{
			Info:   webgpu.AdapterInfo{Name: "GPU-B", Backend: webgpu.BackendMetal, Type: webgpu.AdapterTypeDiscrete},
			Status: "skipped",
			Reason: "skipped by AMBI_GPU_ADAPTER=hardware",
		},
		{
			Info: webgpu.AdapterInfo{Name: "GPU-C", Backend: webgpu.BackendMetal, Type: webgpu.AdapterTypeDiscrete},
		},
		{
			Info:   webgpu.AdapterInfo{},
			Status: "failed",
			Reason: "newCommandQueue returned nil",
		},
	}
	markUntriedCandidates(diags)
	if diags[0].Status != "selected" || diags[1].Status != "skipped" || diags[2].Status != "not_tried" || diags[3].Status != "failed" {
		t.Fatalf("unexpected statuses after markUntriedCandidates: %+v", diags)
	}

	summary := FormatCandidateSummary(diags)
	for _, want := range []string{"GPU-A (Metal): selected", "GPU-B (Metal): skipped by AMBI_GPU_ADAPTER=hardware", "GPU-C (Metal): not_tried", "unknown adapter: newCommandQueue returned nil"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}

	sel := diags[0].Info
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendMetal,
		AdapterFilter: "auto",
		MaxInFlight:   3,
		Selected:      &sel,
		Candidates:    diags,
	}
	txt := rep.FormatDiagnosticReport("offscreen", []string{"PATH=/bin", "AMBI_Z=1", "AMBI_A=2"})
	for _, want := range []string{
		"ambi GPU info (version 1)",
		"window_backend: offscreen",
		"gpu_backend: Metal",
		"adapter_filter: auto",
		"max_in_flight: 3",
		"selected_adapter: GPU-A",
		"status=not_tried",
		"    AMBI_A=2\n    AMBI_Z=1",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("report missing %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "PATH=/bin") {
		t.Fatalf("report leaked non-AMBI env var:\n%s", txt)
	}
}

func TestNormalizeMaxInFlightBounds(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{-100, 1},
		{-1, 1},
		{0, 1},
		{1, 1},
		{2, 2},
		{3, 3},
		{4, 4},
		{5, 4},
		{1024, 4},
	}
	for _, tc := range cases {
		if got := normalizeMaxInFlight(tc.in); got != tc.want {
			t.Fatalf("normalizeMaxInFlight(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestResolveAdapterFilterAndOpenReportNormalization(t *testing.T) {
	t.Setenv(AdapterEnv, "")
	if got := resolveAdapterFilter(OpenOptions{}).raw; got != "auto" {
		t.Fatalf("resolveAdapterFilter(empty) = %q, want auto", got)
	}
	t.Setenv(AdapterEnv, "  Hardware  ")
	if got := resolveAdapterFilter(OpenOptions{}).raw; got != "Hardware" {
		t.Fatalf("resolveAdapterFilter(env) = %q, want Hardware", got)
	}
	if got := resolveAdapterFilter(OpenOptions{AdapterOverride: "   "}).raw; got != "auto" {
		t.Fatalf("resolveAdapterFilter(whitespace override) = %q, want auto", got)
	}
}
