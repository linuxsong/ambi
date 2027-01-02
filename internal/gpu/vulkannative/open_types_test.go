package vulkannative

import (
	"bytes"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestNormalizeOpenOptions(t *testing.T) {
	cases := []struct {
		name       string
		env        string
		opts       OpenOptions
		wantFilter string
		wantFlight int
	}{
		{
			name:       "defaults",
			wantFilter: "auto",
			wantFlight: 1,
		},
		{
			name:       "env_override",
			env:        "  lavapipe  ",
			wantFilter: "lavapipe",
			wantFlight: 1,
		},
		{
			name:       "env_auto_case_insensitive",
			env:        "AUTO",
			wantFilter: "auto",
			wantFlight: 1,
		},
		{
			name:       "explicit_override_beats_env",
			env:        "software",
			opts:       OpenOptions{AdapterOverride: "hardware", MaxInFlight: 3},
			wantFilter: "hardware",
			wantFlight: 3,
		},
		{
			name:       "max_in_flight_clamps_high",
			opts:       OpenOptions{MaxInFlight: 99},
			wantFilter: "auto",
			wantFlight: 4,
		},
		{
			name:       "max_in_flight_clamps_low",
			opts:       OpenOptions{MaxInFlight: -2},
			wantFilter: "auto",
			wantFlight: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(AdapterEnv, tc.env)
			gotFilter, gotFlight := normalizeOpenOptions(tc.opts)
			if gotFilter != tc.wantFilter || gotFlight != tc.wantFlight {
				t.Fatalf("normalizeOpenOptions(%+v) = (%q, %d), want (%q, %d)",
					tc.opts, gotFilter, gotFlight, tc.wantFilter, tc.wantFlight)
			}
		})
	}
}

func TestFormatDiagnosticReportAndEmit(t *testing.T) {
	var nilRep *OpenReport
	nilText := nilRep.FormatDiagnosticReport("", []string{"MALFORMED", "AMBI_GPU_INFO=1", "HOME=/tmp"})
	if !strings.Contains(nilText, "ambi GPU info (version 1)") || !strings.Contains(nilText, "AMBI_GPU_INFO=1") || strings.Contains(nilText, "HOME=") {
		t.Fatalf("unexpected nil report output:\n%s", nilText)
	}

	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendVulkan,
		AdapterFilter: "auto",
		MaxInFlight:   2,
		Selected: &webgpu.AdapterInfo{
			Name:                  "llvmpipe",
			Driver:                "llvmpipe",
			Description:           "Mesa",
			Backend:               webgpu.BackendVulkan,
			Type:                  webgpu.AdapterTypeSoftware,
			Software:              true,
			VendorID:              0x10005,
			DeviceID:              0x0000,
			MaxTextureDimension2D: 16384,
		},
		DeviceUUID:               "0102030405060708090a0b0c0d0e0f10",
		MaxMemoryAllocationCount: 4096,
		NonCoherentAtomSize:      64,
		MaxMemoryAllocationSize:  2147483648,
		ChannelBFeatures: &ChannelBFeatures{
			SamplerYCbCrConversion: true,
			HasDRMFormatModifier:   true,
			Formats:                []FormatFeatureDiagnostic{{Format: 16}},
		},
		XlibWSIEnabled:             false,
		WaylandWSIEnabled:          true,
		SwapchainEnabled:           true,
		SwapchainColorspaceEnabled: true,
		Candidates: []CandidateDiagnostic{
			{Info: webgpu.AdapterInfo{Name: "old-gpu", Type: webgpu.AdapterTypeDiscrete}, Status: "rejected", Reason: "apiVersion < 1.2"},
			{Info: webgpu.AdapterInfo{Name: "llvmpipe", Type: webgpu.AdapterTypeSoftware, Software: true}, Status: "selected"},
		},
		ErrorStage: webgpu.StageAdapter,
		Error:      "sample error",
	}

	env := []string{
		"PATH=/usr/bin",
		"VK_DRIVER_FILES=/usr/share/vulkan/icd.d/lvp_icd.json",
		"MESA_VK_WSI_PRESENT_MODE=fifo",
		"AMBI_GPU_INFO=1",
		"DISPLAY=:0",
		"WAYLAND_DISPLAY=wayland-0",
		"XDG_SESSION_TYPE=wayland",
		"XDG_CURRENT_DESKTOP=sway",
	}
	got := rep.FormatDiagnosticReport("wayland", env)
	for _, want := range []string{
		"window_backend: wayland",
		"gpu_backend: Vulkan",
		"adapter_filter: auto",
		"max_in_flight: 2",
		"selected_adapter: llvmpipe",
		"device_uuid: 0102030405060708090a0b0c0d0e0f10",
		"memory_limits: max_alloc_count=4096 non_coherent_atom_size=64 max_alloc_size=2147483648",
		"channel_b_features: ycbcr=true",
		"formats=1",
		"wsi: xlib=false wayland=true swapchain=true colorspace=true",
		"error: stage=adapter sample error",
		"status=rejected reason=\"apiVersion < 1.2\"",
		"VK_DRIVER_FILES=",
		"MESA_VK_WSI_PRESENT_MODE=fifo",
		"AMBI_GPU_INFO=1",
		"WAYLAND_DISPLAY=wayland-0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "PATH=/usr/bin") {
		t.Errorf("report leaked unrelated env PATH:\n%s", got)
	}

	var buf bytes.Buffer
	t.Setenv(InfoEnv, "0")
	emitDiagnosticReportTo(&buf, rep, false)
	if buf.Len() != 0 {
		t.Fatalf("emit wrote output with %s=0: %s", InfoEnv, buf.String())
	}

	t.Setenv(InfoEnv, "1")
	emitDiagnosticReportTo(&buf, rep, true)
	if buf.Len() != 0 {
		t.Fatalf("emit wrote output when suppressed: %s", buf.String())
	}

	emitDiagnosticReportTo(&buf, rep, false)
	if !strings.Contains(buf.String(), "window_backend: offscreen") {
		t.Fatalf("emit did not write expected report: %s", buf.String())
	}
}
