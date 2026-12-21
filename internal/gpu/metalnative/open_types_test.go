package metalnative

import (
	"errors"
	"os"
	"path/filepath"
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

func TestEmitDiagnosticReportSuppressesWhenRequested(t *testing.T) {
	t.Setenv(InfoEnv, "1")
	stderrPath := filepath.Join(t.TempDir(), "stderr.log")
	w, err := os.Create(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = w
	closed := false
	defer func() {
		os.Stderr = origStderr
		if !closed {
			_ = w.Close()
		}
	}()

	rep := &OpenReport{FormatVersion: DiagnosticReportVersion, Backend: webgpu.BackendMetal}
	emitDiagnosticReport(rep, true)
	emitDiagnosticReport(rep, false)
	closed = true
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if gotCount := strings.Count(got, "ambi GPU info (version 1)"); gotCount != 1 {
		t.Fatalf("diagnostic header count = %d, want 1 (output=%q)", gotCount, got)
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

func TestClassifyMetalAdapterAndPriorityRank(t *testing.T) {
	cases := []struct {
		name             string
		devName          string
		hasUnifiedMemory bool
		wantType         webgpu.AdapterType
		wantVirtual      bool
	}{
		{name: "AppleSiliconIntegrated", devName: "Apple M5 Pro", hasUnifiedMemory: true, wantType: webgpu.AdapterTypeIntegrated},
		{name: "DiscreteGPU", devName: "AMD Radeon Pro W6800X", hasUnifiedMemory: false, wantType: webgpu.AdapterTypeDiscrete},
		{name: "AppleParavirtualVM", devName: "Apple Paravirtual device", hasUnifiedMemory: true, wantType: webgpu.AdapterTypeVirtual, wantVirtual: true},
		{name: "GenericVirtualGPU", devName: "Metal Virtual GPU", hasUnifiedMemory: false, wantType: webgpu.AdapterTypeVirtual, wantVirtual: true},
		{name: "ParallelsVM", devName: "Parallels Display Adapter", hasUnifiedMemory: true, wantType: webgpu.AdapterTypeVirtual, wantVirtual: true},
		{name: "VMwareVM", devName: "VMware SVGA 3D", hasUnifiedMemory: false, wantType: webgpu.AdapterTypeVirtual, wantVirtual: true},
		{name: "QemuVM", devName: "QEMU VirtIO GPU", hasUnifiedMemory: false, wantType: webgpu.AdapterTypeVirtual, wantVirtual: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType, gotVirtual := classifyMetalAdapter(tc.devName, tc.hasUnifiedMemory)
			if gotType != tc.wantType || gotVirtual != tc.wantVirtual {
				t.Fatalf("classifyMetalAdapter(%q, %v) = (%v, %v), want (%v, %v)",
					tc.devName, tc.hasUnifiedMemory, gotType, gotVirtual, tc.wantType, tc.wantVirtual)
			}
		})
	}

	order := []int{
		metalCandidateRank(webgpu.AdapterTypeIntegrated, false),
		metalCandidateRank(webgpu.AdapterTypeIntegrated, true),
		metalCandidateRank(webgpu.AdapterTypeDiscrete, false),
		metalCandidateRank(webgpu.AdapterTypeDiscrete, true),
		metalCandidateRank(webgpu.AdapterTypeOther, false),
		metalCandidateRank(webgpu.AdapterTypeOther, true),
		metalCandidateRank(webgpu.AdapterTypeVirtual, false),
		metalCandidateRank(webgpu.AdapterTypeVirtual, true),
		metalCandidateRank(webgpu.AdapterTypeSoftware, false),
	}
	for i := 1; i < len(order); i++ {
		if order[i] <= order[i-1] {
			t.Fatalf("priority rank order not strictly increasing at %d: %v", i, order)
		}
	}
}

func TestPlanMetalCandidatesMultiCardAndBudget(t *testing.T) {
	makeCand := func(handle uintptr, name string, unified, headless bool) metalCandidate {
		adType, virt := classifyMetalAdapter(name, unified)
		return metalCandidate{
			handle: handle,
			info: webgpu.AdapterInfo{
				Name:    name,
				Backend: webgpu.BackendMetal,
				Type:    adType,
				Virtual: virt,
			},
			headless: headless,
		}
	}

	// 6 eligible candidates exercise priority ordering and cap (4) / cap+2 budget clipping.
	candidates := []metalCandidate{
		makeCand(1, "Apple Paravirtual device", true, false), // virtual (rank 6)
		makeCand(2, "AMD Radeon Headless", false, true),      // discrete headless (rank 3)
		makeCand(3, "AMD Radeon Display A", false, false),    // discrete display (rank 2)
		makeCand(4, "Apple M5 Pro", true, false),             // integrated display (rank 0)
		makeCand(5, "AMD Radeon Display B", false, false),    // discrete display (rank 2)
		makeCand(6, "Apple M5 Headless", true, true),         // integrated headless (rank 1)
	}

	planned, diags := planMetalCandidates(candidates, parseAdapterFilter("auto"), OpenOptions{})
	wantPlanned := []int{3, 5, 2, 4} // M5 display, M5 headless, Radeon A, Radeon B
	if len(planned) != len(wantPlanned) {
		t.Fatalf("planned = %v, want %v", planned, wantPlanned)
	}
	for i := range wantPlanned {
		if planned[i] != wantPlanned[i] {
			t.Fatalf("planned[%d] = %d, want %d (full=%v)", i, planned[i], wantPlanned[i], planned)
		}
	}

	// Remaining 2 candidates (virtual idx 0, discrete headless idx 1) must record budget exhaustion.
	for _, skippedIdx := range []int{0, 1} {
		d := diags[skippedIdx]
		if d.Status != "skipped" || !strings.Contains(d.Reason, "attempt budget (4) exhausted") || d.Stage != webgpu.StageAdapter {
			t.Fatalf("diags[%d] = %+v, want budget-exhausted skip", skippedIdx, d)
		}
	}
}

func TestSelectMetalAdapterSystemDefaultFallbackAndReleaseSymmetry(t *testing.T) {
	makeCand := func(handle uintptr, regID uint64, name string, unified, headless bool) metalCandidate {
		adType, virt := classifyMetalAdapter(name, unified)
		return metalCandidate{
			handle:     handle,
			registryID: regID,
			info: webgpu.AdapterInfo{
				Name:     name,
				Backend:  webgpu.BackendMetal,
				Type:     adType,
				Virtual:  virt,
				VendorID: 0x106b,
			},
			headless: headless,
		}
	}

	t.Run("EnumerationEmptyFallsBackToSystemDefault", func(t *testing.T) {
		var released []uintptr
		def := makeCand(100, 0xaaaa, "Apple Paravirtual device", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return nil },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue:   func(c metalCandidate) (uintptr, string, error) { return 0x9001, "", nil },
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if err != nil || stage != webgpu.StageUnknown {
			t.Fatalf("selectMetalAdapter = (%v, %v), want success", stage, err)
		}
		if sel.candidate.handle != 100 || !sel.candidate.info.Virtual || sel.candidate.info.Type != webgpu.AdapterTypeVirtual {
			t.Fatalf("selected = %+v, want virtual default device", sel.candidate)
		}
		if len(released) != 0 {
			t.Fatalf("released = %v, want empty (ownership transferred)", released)
		}
		if len(sel.diags) != 1 || sel.diags[0].Status != "selected" {
			t.Fatalf("diags = %+v, want 1 selected entry", sel.diags)
		}
	})

	t.Run("EnumerationEmptyAndNoSystemDefaultFailsStageAdapter", func(t *testing.T) {
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return nil },
			systemDefault: func() (metalCandidate, bool) { return metalCandidate{}, false },
			createQueue:   func(c metalCandidate) (uintptr, string, error) { return 0, "", errors.New("unexpected") },
		})
		if !errors.Is(err, webgpu.ErrNoAdapter) || stage != webgpu.StageAdapter || len(sel.diags) != 0 {
			t.Fatalf("got (stage=%v, err=%v, diags=%+v), want StageAdapter + ErrNoAdapter", stage, err, sel.diags)
		}
	})

	t.Run("ExplicitFilterNeverBypassedBySystemDefault", func(t *testing.T) {
		var released []uintptr
		var queueCalled bool
		def := makeCand(101, 0xbbbb, "Apple M5 Pro", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("software"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return nil },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue: func(c metalCandidate) (uintptr, string, error) {
				queueCalled = true
				return 0x9002, "", nil
			},
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if queueCalled {
			t.Fatal("createQueue must not be called when system default violates explicit filter")
		}
		if !errors.Is(err, webgpu.ErrNoAdapter) || stage != webgpu.StageAdapter {
			t.Fatalf("got (stage=%v, err=%v), want StageAdapter + ErrNoAdapter", stage, err)
		}
		if len(released) != 1 || released[0] != 101 {
			t.Fatalf("released = %v, want [101]", released)
		}
		if len(sel.diags) != 1 || sel.diags[0].Status != "skipped" {
			t.Fatalf("diags = %+v, want 1 skipped entry", sel.diags)
		}
	})

	t.Run("EnumeratedQueueFailureFallsBackToDistinctSystemDefaultAndRecordsBoth", func(t *testing.T) {
		var released []uintptr
		c0 := makeCand(200, 0x1111, "Discrete Card A", false, false)
		def := makeCand(201, 0x2222, "Apple M5 Pro", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return []metalCandidate{c0} },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue: func(c metalCandidate) (uintptr, string, error) {
				if c.handle == 200 {
					return 0, "newCommandQueue returned nil", errors.New("queue nil")
				}
				return 0x9003, "", nil
			},
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if err != nil || stage != webgpu.StageUnknown || sel.candidate.handle != 201 {
			t.Fatalf("got (sel=%+v, stage=%v, err=%v), want handle 201 selected", sel.candidate, stage, err)
		}
		if len(released) != 1 || released[0] != 200 {
			t.Fatalf("released = %v, want [200]", released)
		}
		if len(sel.diags) != 2 || sel.diags[0].Status != "failed" || sel.diags[1].Status != "selected" {
			t.Fatalf("diags = %+v, want [failed, selected]", sel.diags)
		}
	})

	t.Run("EnumeratedQueueFailureDeduplicatesIdenticalSystemDefault", func(t *testing.T) {
		var released []uintptr
		queueCalls := 0
		c0 := makeCand(300, 0x3333, "Apple M5 Pro", true, false)
		// Distinct handle representing an independent +1 ref to the same registryID.
		def := makeCand(301, 0x3333, "Apple M5 Pro", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return []metalCandidate{c0} },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue: func(c metalCandidate) (uintptr, string, error) {
				queueCalls++
				return 0, "injected device fault", errors.New("queue failed")
			},
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if err == nil || stage != webgpu.StageDevice {
			t.Fatalf("got (stage=%v, err=%v), want StageDevice failure", stage, err)
		}
		if queueCalls != 1 {
			t.Fatalf("queueCalls = %d, want 1 (duplicate system default must not retry same failed device)", queueCalls)
		}
		if len(released) != 2 {
			t.Fatalf("released = %v, want both handles [301, 300] released", released)
		}
		if len(sel.diags) != 2 || sel.diags[0].Status != "failed" || sel.diags[1].Status != "skipped" {
			t.Fatalf("diags = %+v, want [failed, skipped]", sel.diags)
		}
	})

	t.Run("FilteredEnumeratedDeviceDeduplicatesIdenticalSystemDefault", func(t *testing.T) {
		var released []uintptr
		var queueCalled bool
		c0 := makeCand(350, 0x3500, "Apple M5 Pro", true, false)
		// Independent +1 handle pointing to the same physical GPU already skipped by filter.
		def := makeCand(351, 0x3500, "Apple M5 Pro", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("software"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return []metalCandidate{c0} },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue: func(c metalCandidate) (uintptr, string, error) {
				queueCalled = true
				return 0x9004, "", nil
			},
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if queueCalled {
			t.Fatal("createQueue must not be called for filter-rejected device")
		}
		if !errors.Is(err, webgpu.ErrNoAdapter) || stage != webgpu.StageAdapter {
			t.Fatalf("got (stage=%v, err=%v), want StageAdapter + ErrNoAdapter", stage, err)
		}
		if len(sel.diags) != 1 || sel.diags[0].Status != "skipped" {
			t.Fatalf("diags = %+v, want exactly 1 skipped entry (no duplicate for identical system default)", sel.diags)
		}
		if len(released) != 2 || released[0] != 351 || released[1] != 350 {
			t.Fatalf("released = %v, want exact symmetric release of both refs [351, 350]", released)
		}
	})

	t.Run("RetryBudgetExhaustedStopsBeforeSystemDefaultAndReleasesAll", func(t *testing.T) {
		var released []uintptr
		var defCalled bool
		var attempts int
		cands := []metalCandidate{
			makeCand(401, 0x401, "GPU-1", true, false),
			makeCand(402, 0x402, "GPU-2", true, false),
			makeCand(403, 0x403, "GPU-3", false, false),
			makeCand(404, 0x404, "GPU-4", false, false),
			makeCand(405, 0x405, "GPU-5", false, true),
			makeCand(406, 0x406, "Apple Paravirtual device", true, false),
		}
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate: func() []metalCandidate { return cands },
			systemDefault: func() (metalCandidate, bool) {
				defCalled = true
				return makeCand(499, 0x499, "Default GPU", true, false), true
			},
			createQueue: func(c metalCandidate) (uintptr, string, error) {
				attempts++
				return 0, "queue failed", errors.New("queue failed")
			},
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if err == nil || stage != webgpu.StageDevice {
			t.Fatalf("got (stage=%v, err=%v), want StageDevice error", stage, err)
		}
		if attempts != maxAdapterAttempts {
			t.Fatalf("attempts = %d, want %d", attempts, maxAdapterAttempts)
		}
		if defCalled {
			t.Fatal("systemDefault must not be invoked after attempt budget is exhausted")
		}
		if len(released) != len(cands) {
			t.Fatalf("released %d handles, want all %d released", len(released), len(cands))
		}
		if len(sel.diags) != len(cands) || sel.diags[4].Status != "skipped" || sel.diags[5].Status != "skipped" {
			t.Fatalf("unexpected diags after budget exhaustion: %+v", sel.diags)
		}
	})

	t.Run("SystemDefaultFallbackFailureReleasesAllAndReportsStageDevice", func(t *testing.T) {
		var released []uintptr
		def := makeCand(500, 0x500, "Apple M5 Pro", true, false)
		sel, stage, err := selectMetalAdapter(parseAdapterFilter("auto"), OpenOptions{}, metalAdapterOps{
			enumerate:     func() []metalCandidate { return nil },
			systemDefault: func() (metalCandidate, bool) { return def, true },
			createQueue:   func(c metalCandidate) (uintptr, string, error) { return 0, "", errors.New("default queue failed") },
			releaseDevice: func(h uintptr) { released = append(released, h) },
		})
		if err == nil || stage != webgpu.StageDevice {
			t.Fatalf("got (stage=%v, err=%v), want StageDevice error", stage, err)
		}
		if len(released) != 1 || released[0] != 500 {
			t.Fatalf("released = %v, want [500]", released)
		}
		if len(sel.diags) != 1 || sel.diags[0].Status != "failed" || sel.diags[0].Reason != "default queue failed" {
			t.Fatalf("diags = %+v, want failed default entry", sel.diags)
		}
	})
}
