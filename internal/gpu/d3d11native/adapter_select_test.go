package d3d11native

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestAdapterFilterClassificationAndPriority(t *testing.T) {
	if typ, sw := classifyD3D11Adapter(warpVendorID, warpDeviceID, 0, 0, "Microsoft Basic Render Driver"); typ != webgpu.AdapterTypeSoftware || !sw {
		t.Fatalf("WARP VID:DID classified as (%v, sw=%v)", typ, sw)
	}
	if typ, sw := classifyD3D11Adapter(0x10DE, 0x1234, dxgiAdapterFlagSoftware, 8<<30, "NVIDIA Software"); typ != webgpu.AdapterTypeSoftware || !sw {
		t.Fatalf("SW flag adapter classified as (%v, sw=%v)", typ, sw)
	}
	if typ, sw := classifyD3D11Adapter(0x8086, 0x9A49, 0, 0, "Intel Iris Xe"); typ != webgpu.AdapterTypeIntegrated || sw {
		t.Fatalf("zero VRAM adapter classified as (%v, sw=%v)", typ, sw)
	}
	if typ, sw := classifyD3D11Adapter(0x10DE, 0x2684, 0, 16<<30, "NVIDIA GeForce RTX 4090"); typ != webgpu.AdapterTypeDiscrete || sw {
		t.Fatalf("NVIDIA VRAM adapter classified as (%v, sw=%v)", typ, sw)
	}
	if typ, sw := classifyD3D11Adapter(0x9999, 0x0001, 0, 1<<30, "Custom GPU"); typ != webgpu.AdapterTypeOther || sw {
		t.Fatalf("unknown vendor VRAM adapter classified as (%v, sw=%v)", typ, sw)
	}

	cands := []d3d11AdapterCandidate{
		{compatible: true, info: webgpu.AdapterInfo{Name: "WARP", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeSoftware, Software: true, VendorID: warpVendorID, DeviceID: warpDeviceID}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "RTX", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeDiscrete, VendorID: 0x10DE, DeviceID: 0x2684}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "Iris", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeIntegrated, VendorID: 0x8086, DeviceID: 0x9A49}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "Custom", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeOther, VendorID: 0x9999, DeviceID: 0x0001}},
	}

	planned, diags := planD3D11Candidates(cands, parseAdapterFilter("auto"), OpenOptions{})
	if len(diags) != len(cands) {
		t.Fatalf("diags len = %d, want %d", len(diags), len(cands))
	}
	wantOrder := []int{2, 1, 3, 0} // Integrated > Discrete > Other > Software
	if len(planned) != len(wantOrder) {
		t.Fatalf("planned=%v, want %v", planned, wantOrder)
	}
	for i, w := range wantOrder {
		if planned[i] != w {
			t.Fatalf("planned[%d]=%d, want %d (%v)", i, planned[i], w, planned)
		}
	}

	// Explicit ExcludeSoftware must reject WARP even when no hardware exists.
	swOnly := cands[:1]
	if p, _ := planD3D11Candidates(swOnly, parseAdapterFilter("auto"), OpenOptions{ExcludeSoftware: true}); len(p) != 0 {
		t.Fatalf("ExcludeSoftware must reject WARP-only list, got %v", p)
	}
	// Explicit vendor:device mismatch must reject instead of falling back to WARP.
	if p, _ := planD3D11Candidates(swOnly, parseAdapterFilter("0x10de:0x9999"), OpenOptions{}); len(p) != 0 {
		t.Fatalf("explicit vendor:device mismatch must return empty plan, got %v", p)
	}
	// Explicit device ID match selects target.
	if p, _ := planD3D11Candidates(cands, parseAdapterFilter("0x2684"), OpenOptions{}); len(p) != 1 || p[0] != 1 {
		t.Fatalf("0x2684 plan = %v, want [1]", p)
	}
	// Explicit substring match selects target.
	if p, _ := planD3D11Candidates(cands, parseAdapterFilter("iris"), OpenOptions{}); len(p) != 1 || p[0] != 2 {
		t.Fatalf("substring iris plan = %v, want [2]", p)
	}
	// Explicit software filter selects WARP.
	if p, _ := planD3D11Candidates(cands, parseAdapterFilter("software"), OpenOptions{}); len(p) != 1 || p[0] != 0 {
		t.Fatalf("software plan = %v, want [0]", p)
	}
	// Explicit hardware filter excludes WARP.
	if p, _ := planD3D11Candidates(cands, parseAdapterFilter("hardware"), OpenOptions{}); len(p) != 3 {
		t.Fatalf("hardware plan len = %d, want 3", len(p))
	}
	// ForceSoftware selects WARP only.
	if p, _ := planD3D11Candidates(cands, parseAdapterFilter("auto"), OpenOptions{ForceSoftware: true}); len(p) != 1 || p[0] != 0 {
		t.Fatalf("ForceSoftware plan = %v, want [0]", p)
	}
}

func TestAdapterVirtualClassificationAndPriority(t *testing.T) {
	virtualCases := []struct {
		name     string
		vendorID uint32
		deviceID uint32
		vram     uint64
		desc     string
	}{
		{"vmware_vid_zero_vram", 0x15AD, 0x0405, 0, "Unknown Display"},
		{"virtualbox_vid_with_vram", 0x80EE, 0xBEEF, 128 << 20, "Graphics Adapter"},
		{"virtio_vid_zero_vram", 0x1AF4, 0x1050, 0, "Red Hat GPU"},
		{"qemu_vid_with_vram", 0x1234, 0x1111, 64 << 20, "Standard VGA"},
		{"parallels_vid_zero_vram", 0x1AB8, 0x4005, 0, "Display Adapter"},
		{"name_hyperv_zero_vram", 0x1414, 0x5353, 0, "Microsoft Hyper-V Video"},
		{"name_remote_display_vram", 0x9999, 0x0002, 256 << 20, "Microsoft Remote Display Adapter"},
		{"name_basic_display_zero_vram", 0x1414, 0x008D, 0, "Microsoft Basic Display Adapter"},
		{"name_basic_render_non_warp", 0x9999, 0x0003, 0, "Custom Basic Render Device"},
	}
	for _, tc := range virtualCases {
		t.Run(tc.name, func(t *testing.T) {
			typ, sw := classifyD3D11Adapter(tc.vendorID, tc.deviceID, 0, tc.vram, tc.desc)
			info := webgpu.AdapterInfo{Type: typ, Software: sw, Virtual: typ == webgpu.AdapterTypeVirtual}
			if info.Type != webgpu.AdapterTypeVirtual || info.Software || !info.Virtual {
				t.Fatalf("got type=%v sw=%v virtual=%v, want Virtual/false/true", info.Type, info.Software, info.Virtual)
			}
		})
	}

	// Five-tier priority: Integrated > Discrete > Other > Virtual > Software.
	cands := []d3d11AdapterCandidate{
		{compatible: true, info: webgpu.AdapterInfo{Name: "WARP", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeSoftware, Software: true}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "VMware", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeVirtual, Virtual: true}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "Other", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeOther}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "Discrete", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeDiscrete}},
		{compatible: true, info: webgpu.AdapterInfo{Name: "Integrated", Backend: webgpu.BackendD3D11, Type: webgpu.AdapterTypeIntegrated}},
	}
	// Note: 5 candidates exceed maxAdapterAttempts (4); budget keeps first 3 + first software.
	if adapterPriorityRank(webgpu.AdapterTypeIntegrated) >= adapterPriorityRank(webgpu.AdapterTypeDiscrete) ||
		adapterPriorityRank(webgpu.AdapterTypeDiscrete) >= adapterPriorityRank(webgpu.AdapterTypeOther) ||
		adapterPriorityRank(webgpu.AdapterTypeOther) >= adapterPriorityRank(webgpu.AdapterTypeVirtual) ||
		adapterPriorityRank(webgpu.AdapterTypeVirtual) >= adapterPriorityRank(webgpu.AdapterTypeSoftware) {
		t.Fatal("adapterPriorityRank does not satisfy Integrated > Discrete > Other > Virtual > Software")
	}
	planned, _ := planD3D11Candidates(cands, parseAdapterFilter("auto"), OpenOptions{})
	wantOrder := []int{4, 3, 2, 0}
	if len(planned) != len(wantOrder) {
		t.Fatalf("planned=%v, want %v", planned, wantOrder)
	}
	for i, w := range wantOrder {
		if planned[i] != w {
			t.Fatalf("planned[%d]=%d, want %d (%v)", i, planned[i], w, planned)
		}
	}
	// Without software fallback, all four non-software ranks appear in exact order.
	nonSW := cands[1:]
	planned4, _ := planD3D11Candidates(nonSW, parseAdapterFilter("auto"), OpenOptions{})
	want4 := []int{3, 2, 1, 0} // Integrated > Discrete > Other > Virtual
	if len(planned4) != len(want4) {
		t.Fatalf("planned4=%v, want %v", planned4, want4)
	}
	for i, w := range want4 {
		if planned4[i] != w {
			t.Fatalf("planned4[%d]=%d, want %d (%v)", i, planned4[i], w, planned4)
		}
	}
}

func TestOpenReportDiagnosticFormat(t *testing.T) {
	rep := &OpenReport{
		FormatVersion:   DiagnosticReportVersion,
		Backend:         webgpu.BackendD3D11,
		AdapterFilter:   "auto",
		MaxInFlight:     1,
		AdapterEnumPath: "factory6_gpu_preference",
		AdapterLUID:     "00000000:00012345",
		UsedWARP:        true,
		FeatureLevel:    0xB100,
		Selected: &webgpu.AdapterInfo{
			Name:                  "Microsoft Basic Render Driver",
			Type:                  webgpu.AdapterTypeSoftware,
			Software:              true,
			VendorID:              warpVendorID,
			DeviceID:              warpDeviceID,
			MaxTextureDimension2D: d3d11MaxTextureDim2D,
		},
		Candidates: []CandidateDiagnostic{
			{Info: webgpu.AdapterInfo{Name: "WARP", Type: webgpu.AdapterTypeSoftware}, Status: "selected"},
		},
	}
	text := rep.FormatDiagnosticReport("offscreen", []string{"AMBI_GPU_INFO=1", "UNRELATED=x"})
	for _, want := range []string{"gpu_backend: D3D11", "adapter_enum_path: factory6_gpu_preference", "luid=00000000:00012345", "AMBI_GPU_INFO=1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("diagnostic report missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "UNRELATED=x") {
		t.Fatalf("diagnostic report leaked unrelated env var:\n%s", text)
	}
	t.Setenv(AdapterEnv, "")
	if !AutoAdapterPolicy() {
		t.Fatal("AutoAdapterPolicy() = false with empty env")
	}
	t.Setenv(AdapterEnv, "software")
	if AutoAdapterPolicy() {
		t.Fatal("AutoAdapterPolicy() = true with software env")
	}
}
