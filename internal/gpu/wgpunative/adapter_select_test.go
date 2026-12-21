//go:build !wasm && !android && !ios

package wgpunative

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestClassifyAdapterVirtualVsSoftware(t *testing.T) {
	// D3D12 CPU adapter is always WARP (software).
	typ, sw, virt := classifyAdapter(backendD3D12, adapterTypeCPU, "Microsoft Basic Render Driver", "", 0, false)
	if typ != webgpu.AdapterTypeSoftware || !sw || virt {
		t.Fatalf("D3D12 CPU = (%v, sw=%v, virt=%v), want software", typ, sw, virt)
	}
	// Vulkan CPU adapter with VK_DRIVER_ID_MESA_LLVMPIPE (13) is software.
	typ, sw, virt = classifyAdapter(backendVulkan, adapterTypeCPU, "llvmpipe (LLVM 19)", "llvmpipe", vkDriverIDMesaLLVMpipe, true)
	if typ != webgpu.AdapterTypeSoftware || !sw || virt {
		t.Fatalf("Vulkan llvmpipe by driverID = (%v, sw=%v, virt=%v), want software", typ, sw, virt)
	}
	// Vulkan CPU adapter with non-llvmpipe driverID is virtual GPU (not software).
	typ, sw, virt = classifyAdapter(backendVulkan, adapterTypeCPU, "Virtio-GPU Venus", "venus", 25, true)
	if typ != webgpu.AdapterTypeVirtual || sw || !virt {
		t.Fatalf("Vulkan venus by driverID = (%v, sw=%v, virt=%v), want virtual", typ, sw, virt)
	}
	// Fallback when Vulkan driver enumeration failed: name/driver containing llvmpipe is software, otherwise virtual.
	typ, sw, virt = classifyAdapter(backendVulkan, adapterTypeCPU, "llvmpipe", "Mesa", 0, false)
	if typ != webgpu.AdapterTypeSoftware || !sw || virt {
		t.Fatalf("Vulkan fallback llvmpipe = (%v, sw=%v, virt=%v), want software", typ, sw, virt)
	}
	typ, sw, virt = classifyAdapter(backendVulkan, adapterTypeCPU, "Virtio-GPU Venus", "venus", 0, false)
	if typ != webgpu.AdapterTypeVirtual || sw || !virt {
		t.Fatalf("Vulkan fallback venus = (%v, sw=%v, virt=%v), want virtual", typ, sw, virt)
	}
	// Hardware types.
	typ, sw, virt = classifyAdapter(backendMetal, adapterTypeIntegratedGPU, "Apple M5", "", 0, false)
	if typ != webgpu.AdapterTypeIntegrated || sw || virt {
		t.Fatalf("integrated = (%v, sw=%v, virt=%v)", typ, sw, virt)
	}
	typ, sw, virt = classifyAdapter(backendVulkan, adapterTypeDiscreteGPU, "RTX 4090", "NVIDIA", 4, true)
	if typ != webgpu.AdapterTypeDiscrete || sw || virt {
		t.Fatalf("discrete = (%v, sw=%v, virt=%v)", typ, sw, virt)
	}
}

func TestPlanAdapterCandidatesRankingBudgetAndFilters(t *testing.T) {
	makeCand := func(i int, name string, typ webgpu.AdapterType, devID uint32, surfaceOK bool) adapterCandidate {
		return adapterCandidate{
			index:     i,
			surfaceOK: surfaceOK,
			info: webgpu.AdapterInfo{
				Name:     name,
				Backend:  webgpu.BackendVulkan,
				Type:     typ,
				Software: typ == webgpu.AdapterTypeSoftware,
				Virtual:  typ == webgpu.AdapterTypeVirtual,
				DeviceID: devID,
			},
		}
	}

	// Ranking order: integrated > discrete > other > virtual > software.
	cands := []adapterCandidate{
		makeCand(0, "llvmpipe", webgpu.AdapterTypeSoftware, 0x0001, true),
		makeCand(1, "Venus", webgpu.AdapterTypeVirtual, 0x0002, true),
		makeCand(2, "RTX 3070", webgpu.AdapterTypeDiscrete, 0x2484, true),
		makeCand(3, "Intel Xe", webgpu.AdapterTypeIntegrated, 0x9a49, true),
	}
	planned, _ := planAdapterCandidates(cands, parseAdapterFilter("auto"), OpenOptions{})
	wantOrder := []int{3, 2, 1, 0}
	if len(planned) != len(wantOrder) {
		t.Fatalf("planned = %v, want %v", planned, wantOrder)
	}
	for i := range wantOrder {
		if planned[i] != wantOrder[i] {
			t.Fatalf("planned = %v, want %v", planned, wantOrder)
		}
	}

	// Budget cap=4 and cap+1=5: auto mode with 4 non-software + 1 software keeps
	// 3 non-software and reserves the 4th slot for software.
	five := []adapterCandidate{
		makeCand(0, "Discrete-1", webgpu.AdapterTypeDiscrete, 0x1001, true),
		makeCand(1, "Integrated-1", webgpu.AdapterTypeIntegrated, 0x1002, true),
		makeCand(2, "Other-1", webgpu.AdapterTypeOther, 0x1003, true),
		makeCand(3, "Virtual-1", webgpu.AdapterTypeVirtual, 0x1004, true),
		makeCand(4, "llvmpipe", webgpu.AdapterTypeSoftware, 0x1005, true),
	}
	planned, diags := planAdapterCandidates(five, parseAdapterFilter("auto"), OpenOptions{})
	wantBudget := []int{1, 0, 2, 4} // Integrated, Discrete, Other, then reserved Software
	if len(planned) != maxAdapterAttempts {
		t.Fatalf("len(planned) = %d, want %d", len(planned), maxAdapterAttempts)
	}
	for i := range wantBudget {
		if planned[i] != wantBudget[i] {
			t.Fatalf("budget planned = %v, want %v", planned, wantBudget)
		}
	}
	if diags[3].Status != "skipped" || !strings.Contains(diags[3].Reason, "budget") {
		t.Fatalf("overflow candidate diag = %+v, want budget skipped", diags[3])
	}

	// Explicit AMBI_GPU_ADAPTER=hardware excludes software even when ForceSoftware is requested.
	planned, diags = planAdapterCandidates(cands, parseAdapterFilter("hardware"), OpenOptions{ForceSoftware: true})
	for _, idx := range planned {
		if cands[idx].info.Software {
			t.Fatalf("software candidate %d leaked under hardware filter", idx)
		}
	}
	if !strings.Contains(diags[0].Reason, "AMBI_GPU_ADAPTER=hardware") {
		t.Fatalf("software skip reason = %q, want AMBI_GPU_ADAPTER=hardware", diags[0].Reason)
	}

	// Explicit AMBI_GPU_ADAPTER=software keeps only software.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("software"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 0 {
		t.Fatalf("software filter planned = %v, want [0]", planned)
	}

	// Hex deviceID selector.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("0x2484"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 2 {
		t.Fatalf("deviceID filter planned = %v, want [2]", planned)
	}
	// Missing deviceID yields empty plan.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("0xffff"), OpenOptions{})
	if len(planned) != 0 {
		t.Fatalf("unmatched deviceID planned = %v, want []", planned)
	}

	// Name substring selector (case-insensitive).
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("intel"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 3 {
		t.Fatalf("substring filter planned = %v, want [3]", planned)
	}

	// Auto mode with ExcludeSoftware (recovery hardware-first phase) skips software.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("auto"), OpenOptions{ExcludeSoftware: true})
	if len(planned) != 3 {
		t.Fatalf("ExcludeSoftware planned = %v, want 3 non-software", planned)
	}
	// Auto mode with ForceSoftware (recovery final fallback) keeps only software.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("auto"), OpenOptions{ForceSoftware: true})
	if len(planned) != 1 || planned[0] != 0 {
		t.Fatalf("ForceSoftware planned = %v, want [0]", planned)
	}

	// Budget cap+1=5 with no software adapter: keeps top 4 and skips 5th.
	fiveHW := []adapterCandidate{
		makeCand(0, "HW-0", webgpu.AdapterTypeDiscrete, 0x2000, true),
		makeCand(1, "HW-1", webgpu.AdapterTypeDiscrete, 0x2001, true),
		makeCand(2, "HW-2", webgpu.AdapterTypeDiscrete, 0x2002, true),
		makeCand(3, "HW-3", webgpu.AdapterTypeDiscrete, 0x2003, true),
		makeCand(4, "HW-4", webgpu.AdapterTypeDiscrete, 0x2004, true),
	}
	planned, diags = planAdapterCandidates(fiveHW, parseAdapterFilter("auto"), OpenOptions{})
	if len(planned) != maxAdapterAttempts || diags[4].Status != "skipped" {
		t.Fatalf("5 hardware candidates: planned=%v diag[4]=%+v", planned, diags[4])
	}

	// Incompatible surface candidate is rejected before ranking.
	incompat := []adapterCandidate{
		makeCand(0, "BadSurface", webgpu.AdapterTypeIntegrated, 0x3000, false),
		makeCand(1, "GoodSurface", webgpu.AdapterTypeDiscrete, 0x3001, true),
	}
	planned, diags = planAdapterCandidates(incompat, parseAdapterFilter("auto"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 1 || diags[0].Status != "rejected" {
		t.Fatalf("incompat surface: planned=%v diag[0]=%+v", planned, diags[0])
	}

	// FormatCandidateSummary formats hardware, virtual, and software labels cleanly.
	summary := FormatCandidateSummary([]CandidateDiagnostic{
		{Info: webgpu.AdapterInfo{Name: "RTX 3070", Backend: webgpu.BackendVulkan}, Status: "failed", Reason: "request device: oom"},
		{Info: webgpu.AdapterInfo{Name: "llvmpipe", Backend: webgpu.BackendVulkan, Software: true}, Status: "skipped", Reason: "skipped by AMBI_GPU_ADAPTER=hardware"},
		{Info: webgpu.AdapterInfo{Name: "Venus", Backend: webgpu.BackendVulkan, Virtual: true}, Status: "rejected", Reason: "no FIFO"},
	})
	for _, want := range []string{
		"RTX 3070 (Vulkan): request device: oom",
		"llvmpipe (Vulkan, software): skipped by AMBI_GPU_ADAPTER=hardware",
		"Venus (Vulkan, virtual): no FIFO",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary missing %q: %s", want, summary)
		}
	}
	if got := FormatCandidateSummary(nil); got != "no adapters enumerated" {
		t.Errorf("empty summary = %q", got)
	}

	// AutoAdapterPolicy reflects AMBI_GPU_ADAPTER.
	t.Setenv(AdapterEnv, "")
	if !AutoAdapterPolicy() {
		t.Error("empty AMBI_GPU_ADAPTER should be auto")
	}
	t.Setenv(AdapterEnv, "auto")
	if !AutoAdapterPolicy() {
		t.Error("AMBI_GPU_ADAPTER=auto should be auto")
	}
	t.Setenv(AdapterEnv, "hardware")
	if AutoAdapterPolicy() {
		t.Error("AMBI_GPU_ADAPTER=hardware must not be auto")
	}
}

func TestOpenAdapterProbeStages(t *testing.T) {
	// Adapter 1 cannot query capabilities, 2 has no usable format, and 3
	// reaches device creation. Its failure must take precedence over 1 and 2.
	const (
		adapter = webgpu.StageAdapter
		surface = webgpu.StageSurface
		device  = webgpu.StageDevice
	)
	for _, tc := range []struct {
		name, filter string
		want         webgpu.Stage
		stages       []webgpu.Stage
	}{
		{"no adapters", "auto", adapter, nil},
		{"no policy match", "0x4", adapter, []webgpu.Stage{adapter, adapter, adapter}},
		{"all incompatible", "auto", surface, []webgpu.Stage{surface, surface}},
		{"only match incompatible", "0x2", surface, []webgpu.Stage{adapter, surface, adapter}},
		{"partly compatible", "auto", device, []webgpu.Stage{surface, surface, device}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			formats := [2]uint32{formatR8Unorm, formatBGRA8Unorm}
			lib := &Library{fn: procs{
				createInstance:        func(unsafe.Pointer) uintptr { return 1 },
				instanceCreateSurface: func(uintptr, *surfaceDescriptor) uintptr { return 1 },
				instanceRelease:       func(uintptr) {},
				surfaceRelease:        func(uintptr) {},
				adapterRelease:        func(uintptr) {},
				instanceEnumerateAdapters: func(_ uintptr, _ *instanceEnumerateAdapterOptions, out *uintptr) uintptr {
					if out != nil {
						copy(unsafe.Slice(out, len(tc.stages)), []uintptr{1, 2, 3})
					}
					return uintptr(len(tc.stages))
				},
				adapterGetInfo: func(h uintptr, info *adapterInfo) uint32 {
					info.deviceID = uint32(h)
					return statusSuccess
				},
				adapterInfoFreeMembers: func(adapterInfo) {},
				surfaceGetCapabilities: func(_ uintptr, h uintptr, caps *surfaceCapabilities) uint32 {
					if h == 1 {
						return 0
					}
					idx := 0
					if h == 3 {
						idx = 1
					}
					caps.formats, caps.formatCount = uintptr(unsafe.Pointer(&formats[idx])), 1
					return statusSuccess
				},
				surfaceCapsFreeMembers: func(surfaceCapabilities) {},
				adapterRequestDevice: func(_ uintptr, _ *deviceDescriptor, cb callbackInfo) uint64 {
					completeDevice(cb.userdata1, 0, 0, nativeStringView{})
					return 0
				},
			}}
			target := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1}
			_, report, err := OpenWithOptions(lib, &target, OpenOptions{AdapterOverride: tc.filter})
			runtime.KeepAlive(&formats)
			if stage, ok := webgpu.StageOf(err); !ok || stage != tc.want || report.ErrorStage != tc.want ||
				errors.Is(err, webgpu.ErrNoAdapter) != (tc.want == adapter) || len(report.Candidates) != len(tc.stages) {
				t.Fatalf("OpenWithOptions: err=%v report=%+v, want %v", err, report, tc.want)
			}
			for i, d := range report.Candidates {
				if d.Stage != tc.stages[i] || d.Reason == "" || !strings.Contains(err.Error(), d.Reason) {
					t.Errorf("candidate %d: %+v, want stage %v and reason in %v", i, d, tc.stages[i], err)
				}
			}
		})
	}
}

func TestDiagnosticReportFormatting(t *testing.T) {
	sel := webgpu.AdapterInfo{
		Name:                  "Apple M5",
		Driver:                "Metal",
		Description:           "Apple GPU",
		Backend:               webgpu.BackendMetal,
		Type:                  webgpu.AdapterTypeIntegrated,
		VendorID:              0x106b,
		DeviceID:              0x0001,
		MaxTextureDimension2D: 16384,
		WGPUVersion:           "v29.0.1.1",
	}
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		WGPUVersion:   "v29.0.1.1",
		LibraryPath:   "/opt/libwgpu_native.dylib",
		Backend:       webgpu.BackendMetal,
		AdapterFilter: "auto",
		Selected:      &sel,
		SurfaceFormat: webgpu.TextureFormatBGRA8Unorm,
		PresentMode:   "FIFO",
		Candidates: []CandidateDiagnostic{
			{Info: sel, Status: "selected"},
		},
	}
	out := rep.FormatDiagnosticReport("darwin", []string{
		"AMBI_GPU_INFO=1",
		"SECRET_TOKEN=should-not-appear",
		"DISPLAY=:0",
		"VK_ICD_FILENAMES=/usr/share/vulkan/icd.d/lvp.json",
	})
	for _, want := range []string{
		"ambi GPU info (version 1)",
		"window_backend: darwin",
		"wgpu_native: v29.0.1.1",
		"max_texture_dimension_2d: 16384",
		"format=BGRA8Unorm present_mode=FIFO",
		"AMBI_GPU_INFO=1",
		"DISPLAY=:0",
		"VK_ICD_FILENAMES=/usr/share/vulkan/icd.d/lvp.json",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET_TOKEN") {
		t.Fatalf("report leaked unrelated environment variable:\n%s", out)
	}
}

func TestWGPULogParsingAndCallback(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want uint32
		ok   bool
	}{
		{"", logLevelOff, false},
		{"off", logLevelOff, false},
		{"error", logLevelError, true},
		{"WARN", logLevelWarn, true},
		{"info", logLevelInfo, true},
		{"debug", logLevelDebug, true},
		{"trace", logLevelTrace, true},
		{"bogus", logLevelOff, false},
	} {
		got, ok := parseWGPULogLevel(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseWGPULogLevel(%q) = (%d, %v), want (%d, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	initCallbacks()
	var buf bytes.Buffer
	wgpuLog.writeMu.Lock()
	prev := wgpuLog.writer
	wgpuLog.writer = &buf
	wgpuLog.writeMu.Unlock()
	t.Cleanup(func() {
		wgpuLog.writeMu.Lock()
		wgpuLog.writer = prev
		wgpuLog.writeMu.Unlock()
	})

	text := []byte("hello from wgpu")
	msg := stringView{data: unsafe.SliceData(text), length: uintptr(len(text))}
	defer runtime.KeepAlive(text)
	var logFn func(level uint32, msg stringView, userdata uintptr)
	purego.RegisterFunc(&logFn, callbacks.log)
	logFn(logLevelWarn, msg, 0)
	if got := buf.String(); got != "[wgpu warn] hello from wgpu\n" {
		t.Fatalf("log output = %q, want %q", got, "[wgpu warn] hello from wgpu\n")
	}
	for _, lv := range []uint32{logLevelError, logLevelWarn, logLevelInfo, logLevelDebug, logLevelTrace, 99} {
		if wgpuLogLevelName(lv) == "" {
			t.Errorf("empty level name for %d", lv)
		}
	}

	// configureWGPULog does not register by default, registers once when enabled,
	// and updates level on subsequent calls without re-registering callback.
	wgpuLog.configMu.Lock()
	prevReg, prevLevel := wgpuLog.registered, wgpuLog.currentLevel
	wgpuLog.registered, wgpuLog.currentLevel = false, logLevelOff
	wgpuLog.configMu.Unlock()
	t.Cleanup(func() {
		wgpuLog.configMu.Lock()
		wgpuLog.registered, wgpuLog.currentLevel = prevReg, prevLevel
		wgpuLog.configMu.Unlock()
	})
	var cbCalls int
	var levels []uint32
	fakeLib := &Library{
		fn: procs{
			setLogCB: func(uintptr, uintptr) {
				cbCalls++
				// Re-enter onWGPULog synchronously while configMu is held to verify no deadlock.
				onWGPULog(logLevelInfo, nativeStringView{})
			},
			setLogLevel: func(lv uint32) { levels = append(levels, lv) },
		},
	}
	t.Setenv(LogEnv, "")
	configureWGPULog(fakeLib)
	if cbCalls != 0 || len(levels) != 0 {
		t.Fatalf("default AMBI_GPU_LOG registered callback: cbCalls=%d levels=%v", cbCalls, levels)
	}
	t.Setenv(LogEnv, "info")
	configureWGPULog(fakeLib)
	t.Setenv(LogEnv, "debug")
	configureWGPULog(fakeLib)
	if cbCalls != 1 || len(levels) != 2 || levels[0] != logLevelInfo || levels[1] != logLevelDebug {
		t.Fatalf("configureWGPULog: cbCalls=%d levels=%v, want 1 [info debug]", cbCalls, levels)
	}

	// Concurrent configureWGPULog + onWGPULog must register once without races or deadlock.
	wgpuLog.configMu.Lock()
	wgpuLog.registered, wgpuLog.currentLevel = false, logLevelOff
	wgpuLog.configMu.Unlock()
	var concMu sync.Mutex
	concCB := 0
	concLib := &Library{
		fn: procs{
			setLogCB: func(uintptr, uintptr) {
				concMu.Lock()
				concCB++
				concMu.Unlock()
				onWGPULog(logLevelWarn, nativeStringView{})
			},
			setLogLevel: func(uint32) {
				onWGPULog(logLevelDebug, nativeStringView{})
			},
		},
	}
	t.Setenv(LogEnv, "warn")
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			configureWGPULog(concLib)
			onWGPULog(logLevelInfo, nativeStringView{})
		}()
	}
	wg.Wait()
	if concCB != 1 {
		t.Fatalf("concurrent configureWGPULog registered callback %d times, want 1", concCB)
	}
}

func TestVendorDeviceIDFilterAndLateDeviceRelease(t *testing.T) {
	cands := []adapterCandidate{
		{index: 0, surfaceOK: true, info: webgpu.AdapterInfo{Name: "Intel GPU", VendorID: 0x8086, DeviceID: 0x9a49, Type: webgpu.AdapterTypeIntegrated}},
		{index: 1, surfaceOK: true, info: webgpu.AdapterInfo{Name: "NVIDIA GPU", VendorID: 0x10de, DeviceID: 0x9a49, Type: webgpu.AdapterTypeDiscrete}},
		{index: 2, surfaceOK: true, info: webgpu.AdapterInfo{Name: "AMD GPU", VendorID: 0x1002, DeviceID: 0x73bf, Type: webgpu.AdapterTypeDiscrete}},
	}
	// 0x<vendor>:0x<device> disambiguates adapters that share the same deviceID.
	planned, _ := planAdapterCandidates(cands, parseAdapterFilter("0x10de:0x9a49"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 1 {
		t.Fatalf("0x10de:0x9a49 planned = %v, want [1]", planned)
	}
	// 0x<vendor>:<device> without second 0x prefix also works.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("0x8086:9a49"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 0 {
		t.Fatalf("0x8086:9a49 planned = %v, want [0]", planned)
	}
	// Plain 0x<deviceID> still matches by DeviceID alone.
	planned, _ = planAdapterCandidates(cands, parseAdapterFilter("0x73bf"), OpenOptions{})
	if len(planned) != 1 || planned[0] != 2 {
		t.Fatalf("0x73bf planned = %v, want [2]", planned)
	}

	// Late requestDevice completion after token deletion releases the handle.
	var released []uintptr
	prevRel := lateDeviceRelease.Load()
	setLateDeviceRelease(func(h uintptr) { released = append(released, h) })
	t.Cleanup(func() {
		if prevRel != nil {
			lateDeviceRelease.Store(prevRel)
		} else {
			lateDeviceRelease.Store(nil)
		}
	})
	completeDevice(newToken(), requestStatusSuccess, 0xdeadbeef, nativeStringView{})
	if len(released) != 1 || released[0] != 0xdeadbeef {
		t.Fatalf("late device release = %v, want [0xdeadbeef]", released)
	}
}

func TestLoadErrorCarriesLibraryStage(t *testing.T) {
	if _, err := libraryFileName(); err != nil {
		t.Skip(err)
	}
	t.Setenv(LibraryEnv, "/nonexistent/wgpu/lib")
	_, err := Load()
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrLibraryNotFound) {
		t.Fatalf("Load = %v, want a missing explicit path", err)
	}
	stage, ok := webgpu.StageOf(err)
	if !ok || stage != webgpu.StageLibrary {
		t.Fatalf("StageOf(Load err) = (%v, %v), want (library, true)", stage, ok)
	}
}

func TestAdapterEnumerateBufferHeadroomAndZeroHandleGuard(t *testing.T) {
	if got := adapterEnumAllocCount(0); got != 0 {
		t.Fatalf("adapterEnumAllocCount(0) = %d, want 0", got)
	}
	if got := adapterEnumAllocCount(2); got != 16 {
		t.Fatalf("adapterEnumAllocCount(2) = %d, want 16 (min alloc)", got)
	}
	if got := adapterEnumAllocCount(10); got != 18 {
		t.Fatalf("adapterEnumAllocCount(10) = %d, want 18 (count+8)", got)
	}

	t.Run("hotplug_growth_within_headroom", func(t *testing.T) {
		calls := 0
		handles := enumerateAdapterHandles(func(out *uintptr) uintptr {
			calls++
			if out == nil {
				return 2
			}
			// Second call discovers 5 adapters (> initial count 2, <= alloc 16).
			buf := unsafe.Slice(out, 16)
			for i := range 5 {
				buf[i] = uintptr(0x100 + i)
			}
			return 5
		})
		if calls != 2 {
			t.Fatalf("enum calls = %d, want 2", calls)
		}
		if len(handles) != 5 {
			t.Fatalf("len(handles) = %d, want 5", len(handles))
		}
		var released []uintptr
		releaseUnselectedAdapters(handles, handles[1], func(h uintptr) {
			released = append(released, h)
		})
		if len(released) != 4 {
			t.Fatalf("released %d adapters %v, want 4", len(released), released)
		}
		for _, h := range released {
			if h == 0 || h == handles[1] {
				t.Fatalf("unexpected released handle %#x", h)
			}
		}
	})

	t.Run("shrink_between_calls", func(t *testing.T) {
		handles := enumerateAdapterHandles(func(out *uintptr) uintptr {
			if out == nil {
				return 4
			}
			buf := unsafe.Slice(out, 16)
			buf[0] = 0x201
			return 1
		})
		if len(handles) != 1 || handles[0] != 0x201 {
			t.Fatalf("handles = %v, want [0x201]", handles)
		}
	})

	t.Run("overflow_beyond_alloc_clamps_without_panic", func(t *testing.T) {
		handles := enumerateAdapterHandles(func(out *uintptr) uintptr {
			if out == nil {
				return 2
			}
			buf := unsafe.Slice(out, 16)
			for i := range buf {
				buf[i] = uintptr(0x300 + i)
			}
			return 25 // exceeds allocCount=16
		})
		if len(handles) != 16 {
			t.Fatalf("clamped len(handles) = %d, want 16", len(handles))
		}
	})

	t.Run("zero_count_skips_second_call", func(t *testing.T) {
		calls := 0
		handles := enumerateAdapterHandles(func(out *uintptr) uintptr {
			calls++
			if out != nil {
				t.Fatal("unexpected second call when first count is 0")
			}
			return 0
		})
		if calls != 1 || len(handles) != 0 {
			t.Fatalf("calls=%d handles=%v, want 1 / empty", calls, handles)
		}
	})

	t.Run("zero_slots_never_released", func(t *testing.T) {
		var released []uintptr
		releaseUnselectedAdapters([]uintptr{0, 0x401, 0, 0x402, 0}, 0x401, func(h uintptr) {
			released = append(released, h)
		})
		if len(released) != 1 || released[0] != 0x402 {
			t.Fatalf("released = %v, want [0x402] (zero slots must never be passed to release)", released)
		}
	})
}
