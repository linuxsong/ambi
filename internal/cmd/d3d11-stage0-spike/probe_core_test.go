package main

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

type fakeSpikeAPI struct {
	hits                 map[string]int
	liveCOM              int
	liveHandles          int
	enumPath             string
	cands                []adapterCandidate
	warpCand             adapterCandidate
	warpFail             bool
	nullWarpFail         bool
	devFailOnHandle      map[uintptr]bool
	queryAdapterDescFail bool
	dcompV1HR            uint32
	dcompV1Handle        uintptr
	dcompV1TestErr       error
	dcompV2HR            uint32
	dcompV2Handle        uintptr
	dcompV2TestErr       error
	sessionID            uint32
	dxbcMismatch         bool
	drawOverride         func(spec pipelineDrawSpec) (d3d11DrawResult, error)
	createdHandle        uintptr
	opts                 d3d11OptionsResult
}

func newFakeSpikeAPI() *fakeSpikeAPI {
	return &fakeSpikeAPI{
		hits:            make(map[string]int),
		enumPath:        "factory6_gpu_preference",
		cands:           []adapterCandidate{{handle: 10, description: "Fake GPU", vendorID: 0x10DE, deviceID: 0x1234, luidLow: 1, luidHigh: 2}},
		dcompV1Handle:   500,
		dcompV1HR:       hrOK,
		dcompV2Handle:   600,
		dcompV2HR:       hrOK,
		sessionID:       1,
		devFailOnHandle: map[uintptr]bool{},
		opts:            d3d11OptionsResult{constantBufferOffsetting: true, constantBufferPartialUpdate: true},
	}
}

func (f *fakeSpikeAPI) hit(k string) { f.hits[k]++ }

func (f *fakeSpikeAPI) createDXGIFactory2() (uintptr, error) {
	f.liveCOM++
	return 1, nil
}

func (f *fakeSpikeAPI) enumAdapters(_ uintptr) (string, []adapterCandidate, error) {
	if f.enumPath == "factory6_gpu_preference" {
		f.hit("IDXGIFactory6.EnumAdapterByGpuPreference")
	} else {
		f.hit("IDXGIFactory1.EnumAdapters1")
	}
	f.liveCOM += len(f.cands)
	return f.enumPath, append([]adapterCandidate(nil), f.cands...), nil
}

func (f *fakeSpikeAPI) enumWarpAdapter(_ uintptr) (adapterCandidate, error) {
	if f.warpFail {
		return adapterCandidate{}, errors.New("no warp adapter")
	}
	f.hit("IDXGIFactory4.EnumWarpAdapter")
	f.liveCOM++
	return f.warpCand, nil
}

func (f *fakeSpikeAPI) releaseAdapter(a uintptr) {
	if a != 0 {
		f.liveCOM--
		f.hit("IUnknown.Release")
	}
}

func (f *fakeSpikeAPI) releaseFactory(fac uintptr) {
	if fac != 0 {
		f.liveCOM--
		f.hit("IUnknown.Release")
	}
}

func (f *fakeSpikeAPI) releaseCOM(obj uintptr) {
	if obj != 0 {
		f.liveCOM--
		f.hit("IUnknown.Release")
	}
}

func (f *fakeSpikeAPI) createDevice(adapter uintptr, driverType, flags uint32) (d3d11DeviceHandle, error) {
	if flags&d3d11CreateDeviceBGRA == 0 {
		return nil, errors.New("missing D3D11_CREATE_DEVICE_BGRA_SUPPORT")
	}
	if adapter == 0 && driverType == d3dDriverTypeWARP && f.nullWarpFail {
		return nil, errors.New("null warp failed")
	}
	if adapter != 0 && f.devFailOnHandle[adapter] {
		return nil, errors.New("adapter failed")
	}
	f.createdHandle = adapter
	f.liveCOM++
	return &fakeDevice{api: f, handle: adapter}, nil
}

func (f *fakeSpikeAPI) createContext(_ d3d11DeviceHandle) (d3d11ContextHandle, error) {
	f.hit("ID3D11Device.GetImmediateContext")
	f.liveCOM++
	return &fakeContext{api: f}, nil
}

func (f *fakeSpikeAPI) createEvent() (uintptr, error) {
	f.liveHandles++
	return uintptr(100 + f.liveHandles), nil
}

func (f *fakeSpikeAPI) closeHandle(h uintptr) {
	if h != 0 {
		f.liveHandles--
	}
}

func (f *fakeSpikeAPI) fenceSetEvent(_ uintptr, _ uint64, _ uintptr) error {
	f.hit("ID3D11Fence.SetEventOnCompletion")
	return nil
}

func (f *fakeSpikeAPI) waitForEvent(_ uintptr, _ uint32) (uint32, error) {
	return waitObject0, nil
}

func (f *fakeSpikeAPI) fenceCompletedValue(_ uintptr) uint64 {
	f.hit("ID3D11Fence.GetCompletedValue")
	return fenceTargetValue
}

func (f *fakeSpikeAPI) dcompCreateV1() (uintptr, uint32) {
	if int32(f.dcompV1HR) >= 0 && f.dcompV1Handle != 0 {
		f.liveCOM++
		return f.dcompV1Handle, f.dcompV1HR
	}
	return 0, f.dcompV1HR
}

func (f *fakeSpikeAPI) dcompCreateV2Desktop() (uintptr, uint32) {
	if int32(f.dcompV2HR) >= 0 && f.dcompV2Handle != 0 {
		f.liveCOM++
		return f.dcompV2Handle, f.dcompV2HR
	}
	return 0, f.dcompV2HR
}

func (f *fakeSpikeAPI) dcompTestV1(_ uintptr) error {
	f.hit("IDCompositionDevice.CreateVisual")
	if f.dcompV1TestErr != nil {
		return f.dcompV1TestErr
	}
	f.hit("IDCompositionDevice.Commit")
	return nil
}

func (f *fakeSpikeAPI) dcompTestV2Desktop(_ uintptr) error {
	f.hit("IDCompositionDesktopDevice.CreateVisual")
	if f.dcompV2TestErr != nil {
		return f.dcompV2TestErr
	}
	f.hit("IDCompositionDesktopDevice.Commit")
	return nil
}

func (f *fakeSpikeAPI) currentSessionID() (uint32, error) {
	return f.sessionID, nil
}

func (f *fakeSpikeAPI) compilerInfo() (d3d11CompilerInfo, error) {
	return d3d11CompilerInfo{path: `C:\Windows\System32\d3dcompiler_47.dll`, version: "10.0.26100.1", sha256: "abc"}, nil
}

func (f *fakeSpikeAPI) compileAndStripDXBC(stage, entry, _ string) ([]byte, error) {
	f.hit("ID3D10Blob.GetBufferPointer")
	f.hit("ID3D10Blob.GetBufferSize")
	f.hits["compile:"+stage+":"+entry]++
	if f.dxbcMismatch && f.hits["compile:"+stage+":"+entry] == 2 {
		return []byte{9, 9, 9, 9}, nil
	}
	return []byte{1, 2, 3, 4}, nil
}

func (f *fakeSpikeAPI) snapshotSlotHits() map[string]int {
	return maps.Clone(f.hits)
}

type fakeDevice struct {
	api    *fakeSpikeAPI
	handle uintptr
}

func (d *fakeDevice) getImmediateContext() (uintptr, error) { return 1, nil }
func (d *fakeDevice) getFeatureLevel() uint32 {
	d.api.hit("ID3D11Device.GetFeatureLevel")
	return d3dFeatureLevel110
}
func (d *fakeDevice) getDeviceRemovedReason() uint32 {
	d.api.hit("ID3D11Device.GetDeviceRemovedReason")
	return hrOK
}
func (d *fakeDevice) queryInterfaceDevice4() (uintptr, error) {
	d.api.hit("IUnknown.QueryInterface")
	d.api.liveCOM++
	return 20, nil
}
func (d *fakeDevice) queryInterfaceDevice5() (uintptr, error) {
	d.api.hit("IUnknown.QueryInterface")
	d.api.liveCOM++
	return 21, nil
}
func (d *fakeDevice) queryAdapterDesc1() (adapterCandidate, error) {
	if d.api.queryAdapterDescFail {
		return adapterCandidate{}, errors.New("desc1 failed")
	}
	d.api.hit("IDXGIDevice.GetAdapter")
	d.api.hit("IDXGIAdapter1.GetDesc1")
	return adapterCandidate{description: "Fake GPU", vendorID: 0x10DE, deviceID: 0x1234, luidLow: 1, luidHigh: 2}, nil
}
func (d *fakeDevice) checkOptions() (d3d11OptionsResult, error) {
	d.api.hit("ID3D11Device.CheckFeatureSupport")
	return d.api.opts, nil
}
func (d *fakeDevice) checkFormatSupport(_ uint32) (uint32, uint32) {
	d.api.hit("ID3D11Device.CheckFormatSupport")
	return d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupShaderSample | d3d11FmtSupShaderLoad, hrOK
}
func (d *fakeDevice) createFence(_ uint64) (uintptr, error) {
	d.api.hit("ID3D11Device5.CreateFence")
	d.api.liveCOM++
	return 30, nil
}
func (d *fakeDevice) registerDeviceRemovedEvent(_, _ uintptr) (uint32, error) {
	d.api.hit("ID3D11Device4.RegisterDeviceRemovedEvent")
	return 77, nil
}
func (d *fakeDevice) unregisterDeviceRemoved(_ uintptr, _ uint32) {
	d.api.hit("ID3D11Device4.UnregisterDeviceRemoved")
}
func (d *fakeDevice) drawPipeline(spec pipelineDrawSpec, _, _ []byte) (d3d11DrawResult, error) {
	for _, k := range []string{
		"ID3D11Device.CreateBuffer",
		"ID3D11Device.CreateTexture2D",
		"ID3D11Device.CreateShaderResourceView",
		"ID3D11Device.CreateRenderTargetView",
		"ID3D11Device.CreateInputLayout",
		"ID3D11Device.CreateVertexShader",
		"ID3D11Device.CreatePixelShader",
		"ID3D11Device.CreateBlendState",
		"ID3D11Device.CreateDepthStencilState",
		"ID3D11Device.CreateRasterizerState",
		"ID3D11Device.CreateSamplerState",
		"ID3D11DeviceContext.VSSetConstantBuffers",
		"ID3D11DeviceContext.PSSetShaderResources",
		"ID3D11DeviceContext.PSSetShader",
		"ID3D11DeviceContext.PSSetSamplers",
		"ID3D11DeviceContext.VSSetShader",
		"ID3D11DeviceContext.Map",
		"ID3D11DeviceContext.Unmap",
		"ID3D11DeviceContext.IASetInputLayout",
		"ID3D11DeviceContext.IASetVertexBuffers",
		"ID3D11DeviceContext.DrawInstanced",
		"ID3D11DeviceContext.IASetPrimitiveTopology",
		"ID3D11DeviceContext.OMSetRenderTargets",
		"ID3D11DeviceContext.OMSetBlendState",
		"ID3D11DeviceContext.OMSetDepthStencilState",
		"ID3D11DeviceContext.RSSetState",
		"ID3D11DeviceContext.RSSetViewports",
		"ID3D11DeviceContext.RSSetScissorRects",
		"ID3D11DeviceContext.UpdateSubresource",
		"ID3D11DeviceContext.ClearRenderTargetView",
	} {
		d.api.hit(k)
	}
	if spec.useSubregion {
		d.api.hit("ID3D11DeviceContext.CopySubresourceRegion")
	} else {
		d.api.hit("ID3D11DeviceContext.CopyResource")
	}
	if d.api.drawOverride != nil {
		return d.api.drawOverride(spec)
	}
	bpp := 4
	if spec.rtFormat == dxgiFormatR8Unorm {
		bpp = 1
	}
	rowPitch := drawCanvasSize*bpp + 64
	pixels := make([]byte, drawCanvasSize*rowPitch)
	pixels[2*rowPitch+4*bpp] = 0xFF
	return d3d11DrawResult{pixels: pixels, rowPitch: uint32(rowPitch)}, nil
}
func (d *fakeDevice) release() {
	d.api.liveCOM--
	d.api.hit("IUnknown.Release")
}

type fakeContext struct{ api *fakeSpikeAPI }

func (c *fakeContext) queryInterfaceContext4() (uintptr, error) {
	c.api.hit("IUnknown.QueryInterface")
	c.api.liveCOM++
	return 40, nil
}
func (c *fakeContext) signal(_, _ uintptr, _ uint64) error {
	c.api.hit("ID3D11DeviceContext4.Signal")
	return nil
}
func (c *fakeContext) flush() {
	c.api.hit("ID3D11DeviceContext.Flush")
}
func (c *fakeContext) release() {
	c.api.liveCOM--
	c.api.hit("IUnknown.Release")
}

func testHLSLFixtures(t *testing.T) ([]hlslModuleSpec, map[string]string) {
	t.Helper()
	m, sources, err := loadEmbeddedHLSLManifest()
	if err != nil {
		t.Fatalf("loadEmbeddedHLSLManifest: %v", err)
	}
	return m.Modules, sources
}

func TestRunD3D11Stage0SpikePathsAndCleanup(t *testing.T) {
	mods, srcs := testHLSLFixtures(t)

	cases := []struct {
		name         string
		requireDComp bool
		setup        func(api *fakeSpikeAPI)
		wantErr      string
		wantDComp    string
		wantEnumPath string
		wantWARP     bool
		wantHandle   uintptr
	}{
		{
			name:         "happy_v1_factory6",
			requireDComp: true,
			setup:        func(_ *fakeSpikeAPI) {},
			wantDComp:    "v1",
			wantEnumPath: "factory6_gpu_preference",
		},
		{
			name:         "adapter_factory1_enum_adapters1",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.enumPath = "factory1_enum_adapters1"
			},
			wantDComp:    "v1",
			wantEnumPath: "factory1_enum_adapters1",
		},
		{
			name:         "adapter_hw_fail_sw_candidate_succeeds",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.cands = []adapterCandidate{
					{handle: 10, description: "HW", vendorID: 0x10DE, deviceID: 0x1234},
					{handle: 11, description: "SW", vendorID: 0x1414, deviceID: 0x008C, flags: dxgiAdapterFlagSoftware},
				}
				api.devFailOnHandle[10] = true
			},
			wantDComp:    "v1",
			wantEnumPath: "factory6_gpu_preference",
			wantWARP:     true,
			wantHandle:   11,
		},
		{
			name:         "adapter_fallback_to_factory4_warp",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.devFailOnHandle[10] = true
				api.warpCand = adapterCandidate{handle: 12, description: "WARP", vendorID: 0x1414, deviceID: 0x008C, flags: dxgiAdapterFlagSoftware}
			},
			wantDComp:    "v1",
			wantEnumPath: "factory4_warp_adapter",
			wantWARP:     true,
			wantHandle:   12,
		},
		{
			name:         "adapter_fallback_to_null_warp",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.devFailOnHandle[10] = true
				api.warpFail = true
			},
			wantDComp:    "v1",
			wantEnumPath: "null_adapter_warp",
			wantWARP:     true,
		},
		{
			name:         "query_adapter_desc_fail_releases_device",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.queryAdapterDescFail = true
			},
			wantErr: "queryAdapterDesc1",
		},
		{
			name:         "dcomp_v1_null_hr_ok_hard_fail",
			requireDComp: false,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrOK
				api.dcompV1Handle = 0
			},
			wantErr: "dcomp v1 returned non-negative HRESULT",
		},
		{
			name:         "dcomp_v1_post_create_hard_fail_headless",
			requireDComp: false,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1TestErr = errors.New("CreateVisual failed")
			},
			wantErr: "dcomp v1 post-creation failure",
		},
		{
			name:         "dcomp_v1_invalidarg_fallback_v2",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrInvalidArg
			},
			wantDComp:    "v2_desktop_device",
			wantEnumPath: "factory6_gpu_preference",
		},
		{
			name:         "dcomp_v2_null_hr_ok_hard_fail",
			requireDComp: false,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrInvalidArg
				api.dcompV2HR = hrOK
				api.dcompV2Handle = 0
			},
			wantErr: "dcomp v2 returned non-negative HRESULT",
		},
		{
			name:         "dcomp_v2_post_create_hard_fail_headless",
			requireDComp: false,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrInvalidArg
				api.dcompV2TestErr = errors.New("Commit failed")
			},
			wantErr: "dcomp v2 post-creation failure",
		},
		{
			name:         "dcomp_unavailable_headless",
			requireDComp: false,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrInvalidArg
				api.dcompV2HR = hrNoInterface
			},
			wantDComp:    "unavailable_headless",
			wantEnumPath: "factory6_gpu_preference",
		},
		{
			name:         "dcomp_required_hard_fail",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.dcompV1HR = hrNoInterface
			},
			wantErr: "dcomp creation failed with requireDComp=true",
		},
		{
			name:         "dxbc_nondeterministic_reject",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.dxbcMismatch = true
			},
			wantErr: "DXBC non-deterministic between runs",
		},
		{
			name:         "pipeline_blank_top_reject",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.drawOverride = func(_ pipelineDrawSpec) (d3d11DrawResult, error) {
					return d3d11DrawResult{pixels: make([]byte, drawCanvasSize*drawCanvasSize*4), rowPitch: drawCanvasSize * 4}, nil
				}
			},
			wantErr: "produced blank top half",
		},
		{
			name:         "pipeline_yflip_reject",
			requireDComp: true,
			setup: func(api *fakeSpikeAPI) {
				api.drawOverride = func(_ pipelineDrawSpec) (d3d11DrawResult, error) {
					rowPitch := drawCanvasSize * 4
					pixels := make([]byte, drawCanvasSize*rowPitch)
					pixels[2*rowPitch+4] = 0xFF
					pixels[24*rowPitch+4] = 0xFF
					return d3d11DrawResult{pixels: pixels, rowPitch: uint32(rowPitch)}, nil
				}
			},
			wantErr: "unexpected pixels in bottom half",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeSpikeAPI()
			tc.setup(api)
			report, err := runD3D11Stage0Spike(api, mods, srcs, tc.requireDComp)
			if api.liveCOM != 0 {
				t.Fatalf("leaked %d COM objects", api.liveCOM)
			}
			if api.liveHandles != 0 {
				t.Fatalf("leaked %d OS handles", api.liveHandles)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got err=%v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if report.DCompPath != tc.wantDComp {
				t.Fatalf("DCompPath=%q, want %q", report.DCompPath, tc.wantDComp)
			}
			if report.AdapterEnumPath != tc.wantEnumPath {
				t.Fatalf("AdapterEnumPath=%q, want %q", report.AdapterEnumPath, tc.wantEnumPath)
			}
			if tc.wantWARP && !report.UsedWARP {
				t.Fatal("expected UsedWARP=true")
			}
			if tc.wantHandle != 0 && api.createdHandle != tc.wantHandle {
				t.Fatalf("createdHandle=%d, want %d", api.createdHandle, tc.wantHandle)
			}
			if err := validateRequiredSlotHits(report, tc.requireDComp); err != nil {
				t.Fatalf("validateRequiredSlotHits: %v", err)
			}
			report.SlotHits["IUnknown.QueryInterface"] = -999
			if api.hits["IUnknown.QueryInterface"] <= 0 {
				t.Fatal("mutating report.SlotHits affected internal probeRuntime map")
			}
		})
	}
}

func TestValidateRequiredSlotHitsMissingConditionalSlots(t *testing.T) {
	baseHits := make(map[string]int)
	for _, k := range sortedAlwaysRequiredSlotKeys() {
		baseHits[k] = 1
	}

	r1 := &SpikeReport{AdapterEnumPath: "factory1_enum_adapters1", DCompPath: "unavailable_headless", SlotHits: maps.Clone(baseHits)}
	if err := validateRequiredSlotHits(r1, false); err == nil || !strings.Contains(err.Error(), "EnumAdapters1") {
		t.Fatalf("expected missing EnumAdapters1 error, got %v", err)
	}

	r4 := &SpikeReport{AdapterEnumPath: "factory4_warp_adapter", DCompPath: "unavailable_headless", SlotHits: maps.Clone(baseHits)}
	if err := validateRequiredSlotHits(r4, false); err == nil || !strings.Contains(err.Error(), "EnumWarpAdapter") {
		t.Fatalf("expected missing EnumWarpAdapter error, got %v", err)
	}
}

func TestCountTopAndBottomNonZeroRowPitchGuard(t *testing.T) {
	_, _, err := countTopAndBottomNonZero(make([]byte, 32*32*4), 16, 32, 32, 4)
	if err == nil || !strings.Contains(err.Error(), "rowPitch 16 < width*bpp 128") {
		t.Fatalf("expected rowPitch error, got %v", err)
	}
}
