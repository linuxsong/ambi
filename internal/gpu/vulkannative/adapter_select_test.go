package vulkannative

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestParseAdapterFilterAndAutoPolicy(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantKind   adapterFilterKind
		wantVendor uint32
		wantDevice uint32
		wantSubstr string
		wantAuto   bool
	}{
		{name: "empty", raw: "", wantKind: filterAuto, wantAuto: true},
		{name: "auto_mixed_case", raw: "  AuTo ", wantKind: filterAuto, wantAuto: true},
		{name: "hardware", raw: "HARDWARE", wantKind: filterHardware},
		{name: "software", raw: "software", wantKind: filterSoftware},
		{name: "device_id_prefixed", raw: "0x2484", wantKind: filterDeviceID, wantDevice: 0x2484},
		{name: "bare_hex_is_substring", raw: "2484", wantKind: filterNameSubstr, wantSubstr: "2484"},
		{name: "empty_hex_prefix_is_substring", raw: "0x", wantKind: filterNameSubstr, wantSubstr: "0x"},
		{name: "invalid_hex_is_substring", raw: "0xzzzz", wantKind: filterNameSubstr, wantSubstr: "0xzzzz"},
		{name: "vendor_device_both_prefixed", raw: "0x10de:0x2484", wantKind: filterVendorDeviceID, wantVendor: 0x10de, wantDevice: 0x2484},
		{name: "vendor_device_right_unprefixed", raw: "0x1002:744c", wantKind: filterVendorDeviceID, wantVendor: 0x1002, wantDevice: 0x744c},
		{name: "vendor_unprefixed_is_substring", raw: "10de:0x2484", wantKind: filterNameSubstr, wantSubstr: "10de:0x2484"},
		{name: "name_substring", raw: "Lavapipe", wantKind: filterNameSubstr, wantSubstr: "lavapipe"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAdapterFilter(tc.raw)
			if got.kind != tc.wantKind || got.vendorID != tc.wantVendor || got.deviceID != tc.wantDevice || got.substr != tc.wantSubstr {
				t.Fatalf("parseAdapterFilter(%q) = %+v, want kind=%v vendor=%#x device=%#x substr=%q",
					tc.raw, got, tc.wantKind, tc.wantVendor, tc.wantDevice, tc.wantSubstr)
			}
			t.Setenv(AdapterEnv, tc.raw)
			if auto := AutoAdapterPolicy(); auto != tc.wantAuto {
				t.Fatalf("AutoAdapterPolicy(%q) = %v, want %v", tc.raw, auto, tc.wantAuto)
			}
		})
	}
}

func TestClassifyVulkanAdapter(t *testing.T) {
	cases := []struct {
		name           string
		deviceType     uint32
		devName        string
		driverName     string
		driverID       uint32
		hasDriverProps bool
		wantType       webgpu.AdapterType
		wantSoft       bool
		wantVirt       bool
	}{
		{
			name:       "discrete",
			deviceType: vkPhysicalDeviceTypeDiscreteGPU,
			devName:    "RX 7900",
			wantType:   webgpu.AdapterTypeDiscrete,
		},
		{
			name:       "integrated",
			deviceType: vkPhysicalDeviceTypeIntegratedGPU,
			devName:    "Radeon Graphics",
			wantType:   webgpu.AdapterTypeIntegrated,
		},
		{
			name:       "virtual_gpu_maps_to_virtual",
			deviceType: vkPhysicalDeviceTypeVirtualGPU,
			devName:    "VirtIO-GPU Venus",
			wantType:   webgpu.AdapterTypeVirtual,
			wantVirt:   true,
		},
		{
			name:           "cpu_llvmpipe_driver_id",
			deviceType:     vkPhysicalDeviceTypeCPU,
			driverID:       vkDriverIDMesaLLVMpipe,
			hasDriverProps: true,
			wantType:       webgpu.AdapterTypeSoftware,
			wantSoft:       true,
		},
		{
			name:           "cpu_other_driver_id_is_virtual",
			deviceType:     vkPhysicalDeviceTypeCPU,
			devName:        "llvmpipe",
			driverID:       99,
			hasDriverProps: true,
			wantType:       webgpu.AdapterTypeVirtual,
			wantVirt:       true,
		},
		{
			name:       "cpu_no_driver_props_software_name",
			deviceType: vkPhysicalDeviceTypeCPU,
			devName:    "SwiftShader Device",
			wantType:   webgpu.AdapterTypeSoftware,
			wantSoft:   true,
		},
		{
			name:       "cpu_no_driver_props_lavapipe_driver",
			deviceType: vkPhysicalDeviceTypeCPU,
			driverName: "Mesa Lavapipe",
			wantType:   webgpu.AdapterTypeSoftware,
			wantSoft:   true,
		},
		{
			name:       "cpu_no_driver_props_generic_is_virtual",
			deviceType: vkPhysicalDeviceTypeCPU,
			devName:    "Custom Virtual Rasterizer",
			wantType:   webgpu.AdapterTypeVirtual,
			wantVirt:   true,
		},
		{
			name:       "other_type",
			deviceType: vkPhysicalDeviceTypeOther,
			devName:    "Unknown",
			wantType:   webgpu.AdapterTypeOther,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType, gotSoft, gotVirt := classifyVulkanAdapter(tc.deviceType, tc.devName, tc.driverName, tc.driverID, tc.hasDriverProps)
			if gotType != tc.wantType || gotSoft != tc.wantSoft || gotVirt != tc.wantVirt {
				t.Fatalf("classifyVulkanAdapter = (%v, soft=%v, virt=%v), want (%v, soft=%v, virt=%v)",
					gotType, gotSoft, gotVirt, tc.wantType, tc.wantSoft, tc.wantVirt)
			}
		})
	}
}

func TestPlanVulkanCandidatesPriorityBudgetAndFiltering(t *testing.T) {
	makeCand := func(name string, adType webgpu.AdapterType, vendor, device uint32, compat bool) vulkanAdapterCandidate {
		return vulkanAdapterCandidate{
			info: webgpu.AdapterInfo{
				Name:     name,
				Backend:  webgpu.BackendVulkan,
				Type:     adType,
				Software: adType == webgpu.AdapterTypeSoftware,
				Virtual:  adType == webgpu.AdapterTypeVirtual,
				VendorID: vendor,
				DeviceID: device,
			},
			compatible: compat,
		}
	}

	t.Run("priority_order_and_rejected_kept", func(t *testing.T) {
		cands := []vulkanAdapterCandidate{
			makeCand("sw", webgpu.AdapterTypeSoftware, 1, 1, true),
			makeCand("old-1.1", webgpu.AdapterTypeDiscrete, 2, 2, false),
			makeCand("virt", webgpu.AdapterTypeVirtual, 3, 3, true),
			makeCand("other", webgpu.AdapterTypeOther, 4, 4, true),
			makeCand("dgpu", webgpu.AdapterTypeDiscrete, 5, 5, true),
			makeCand("igpu", webgpu.AdapterTypeIntegrated, 6, 6, true),
		}
		planned, diags := planVulkanCandidates(cands, parseAdapterFilter("auto"), OpenOptions{})
		if !slices.Equal(planned, []int{5, 4, 3, 0}) {
			t.Fatalf("planned = %v, want [5 4 3 0]", planned)
		}
		if diags[1].Status != "rejected" || diags[1].Stage != webgpu.StageAdapter {
			t.Fatalf("rejected diag = %+v", diags[1])
		}
		if diags[2].Status != "skipped" || !strings.Contains(diags[2].Reason, "attempt budget") {
			t.Fatalf("budget-exhausted virtual diag = %+v", diags[2])
		}
		diags[5].Status = "selected"
		markUntriedCandidates(diags)
		if diags[4].Status != "not_tried" || diags[0].Status != "not_tried" {
			t.Fatalf("expected untried entries marked not_tried, got %+v", diags)
		}
	})

	t.Run("auto_reserves_last_slot_for_software", func(t *testing.T) {
		cands := []vulkanAdapterCandidate{
			makeCand("igpu-0", webgpu.AdapterTypeIntegrated, 1, 1, true),
			makeCand("dgpu-1", webgpu.AdapterTypeDiscrete, 1, 2, true),
			makeCand("dgpu-2", webgpu.AdapterTypeDiscrete, 1, 3, true),
			makeCand("dgpu-3", webgpu.AdapterTypeDiscrete, 1, 4, true),
			makeCand("virt-4", webgpu.AdapterTypeVirtual, 1, 5, true),
			makeCand("sw-5", webgpu.AdapterTypeSoftware, 1, 6, true),
		}
		planned, diags := planVulkanCandidates(cands, parseAdapterFilter("auto"), OpenOptions{})
		if !slices.Equal(planned, []int{0, 1, 2, 5}) {
			t.Fatalf("planned = %v, want [0 1 2 5]", planned)
		}
		if diags[3].Status != "skipped" || diags[4].Status != "skipped" {
			t.Fatalf("expected overflow hardware candidates marked skipped: %+v", diags)
		}
	})

	t.Run("filters_hardware_software_ids_substr_and_options", func(t *testing.T) {
		cands := []vulkanAdapterCandidate{
			makeCand("Intel UHD", webgpu.AdapterTypeIntegrated, 0x8086, 0x1234, true),
			makeCand("NVIDIA RTX", webgpu.AdapterTypeDiscrete, 0x10de, 0x2484, true),
			makeCand("llvmpipe", webgpu.AdapterTypeSoftware, 0x10005, 0x0000, true),
		}
		cases := []struct {
			name   string
			filter string
			opts   OpenOptions
			want   []int
		}{
			{name: "hardware", filter: "hardware", want: []int{0, 1}},
			{name: "software", filter: "software", want: []int{2}},
			{name: "device_id", filter: "0x2484", want: []int{1}},
			{name: "vendor_device", filter: "0x10de:2484", want: []int{1}},
			{name: "substr", filter: "intel", want: []int{0}},
			{name: "auto_exclude_sw", filter: "auto", opts: OpenOptions{ExcludeSoftware: true}, want: []int{0, 1}},
			{name: "auto_force_sw", filter: "auto", opts: OpenOptions{ForceSoftware: true}, want: []int{2}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, _ := planVulkanCandidates(cands, parseAdapterFilter(tc.filter), tc.opts)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("filter=%q opts=%+v got=%v want=%v", tc.filter, tc.opts, got, tc.want)
				}
			})
		}
	})

	t.Run("non_auto_budget_truncates_without_software_slot", func(t *testing.T) {
		cands := []vulkanAdapterCandidate{
			makeCand("d0", webgpu.AdapterTypeDiscrete, 1, 1, true),
			makeCand("d1", webgpu.AdapterTypeDiscrete, 1, 2, true),
			makeCand("d2", webgpu.AdapterTypeDiscrete, 1, 3, true),
			makeCand("d3", webgpu.AdapterTypeDiscrete, 1, 4, true),
			makeCand("d4", webgpu.AdapterTypeDiscrete, 1, 5, true),
			makeCand("sw", webgpu.AdapterTypeSoftware, 1, 6, true),
		}
		planned, diags := planVulkanCandidates(cands, parseAdapterFilter("auto"), OpenOptions{ExcludeSoftware: true})
		if !slices.Equal(planned, []int{0, 1, 2, 3}) {
			t.Fatalf("planned = %v, want [0 1 2 3]", planned)
		}
		if diags[4].Status != "skipped" || !strings.Contains(diags[4].Reason, "attempt budget") {
			t.Fatalf("expected 5th discrete candidate skipped by budget, got %+v", diags[4])
		}
		if diags[5].Status != "skipped" {
			t.Fatalf("expected software candidate skipped by ExcludeSoftware, got %+v", diags[5])
		}
		if summary := FormatCandidateSummary(nil); summary != "no adapters enumerated" {
			t.Fatalf("FormatCandidateSummary(nil) = %q", summary)
		}
		summaryDiags := []CandidateDiagnostic{
			{Info: webgpu.AdapterInfo{Name: "", Backend: webgpu.BackendVulkan, Software: true}, Status: "skipped"},
			{Info: webgpu.AdapterInfo{Name: "virt", Virtual: true}, Reason: "bad"},
		}
		gotSummary := FormatCandidateSummary(summaryDiags)
		if !strings.Contains(gotSummary, "unknown adapter (Vulkan, software): skipped") ||
			!strings.Contains(gotSummary, "virt (virtual): bad") {
			t.Fatalf("unexpected summary: %q", gotSummary)
		}
	})

	t.Run("auto_software_already_in_budget", func(t *testing.T) {
		cands := []vulkanAdapterCandidate{
			makeCand("igpu-0", webgpu.AdapterTypeIntegrated, 1, 1, true),
			makeCand("sw-1", webgpu.AdapterTypeSoftware, 1, 2, true),
			makeCand("sw-2", webgpu.AdapterTypeSoftware, 1, 3, true),
			makeCand("sw-3", webgpu.AdapterTypeSoftware, 1, 4, true),
			makeCand("sw-4", webgpu.AdapterTypeSoftware, 1, 5, true),
		}
		planned, _ := planVulkanCandidates(cands, parseAdapterFilter("auto"), OpenOptions{})
		if !slices.Equal(planned, []int{0, 1, 2, 3}) {
			t.Fatalf("planned = %v, want [0 1 2 3]", planned)
		}
		if got := formatAdapterShortLabel(webgpu.AdapterInfo{Name: "plain"}); got != "plain" {
			t.Fatalf("formatAdapterShortLabel(plain) = %q", got)
		}
	})

	t.Run("adapter_priority_default_rank", func(t *testing.T) {
		if r := adapterPriorityRank(webgpu.AdapterType(99)); r != 2 {
			t.Fatalf("default rank = %d, want 2", r)
		}
	})
}
