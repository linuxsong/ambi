package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
)

const (
	hrOK          uint32 = 0x00000000
	hrInvalidArg  uint32 = 0x80070057
	hrNoInterface uint32 = 0x80004002

	dxgiAdapterFlagSoftware uint32 = 0x2
	dxgiGPUPreferenceMinPwr uint32 = 1

	dxgiFormatR16G16B16A16Float uint32 = 10
	dxgiFormatR32G32B32A32Float uint32 = 2
	dxgiFormatR8G8B8A8Unorm     uint32 = 28
	dxgiFormatR8G8Unorm         uint32 = 49
	dxgiFormatR8Unorm           uint32 = 61
	dxgiFormatB8G8R8A8Unorm     uint32 = 87
	dxgiFormatNV12              uint32 = 103

	d3d11FmtSupTexture2D    uint32 = 0x20
	d3d11FmtSupShaderLoad   uint32 = 0x100
	d3d11FmtSupShaderSample uint32 = 0x200
	d3d11FmtSupRenderTarget uint32 = 0x4000

	d3dFeatureLevel110 uint32 = 0xB000
	d3dDriverTypeUnk   uint32 = 0
	d3dDriverTypeWARP  uint32 = 5

	d3d11CreateDeviceBGRA uint32 = 0x20
	d3d11SDKVersion       uint32 = 7
	d3d11FeatureOptions   uint32 = 5

	drawCanvasSize   = 32
	drawHalfSplitY   = 16
	waitTimeoutMS    = 10_000
	waitObject0      = 0
	fenceTargetValue = 1
)

type adapterCandidate struct {
	handle      uintptr
	description string
	vendorID    uint32
	deviceID    uint32
	luidLow     uint32
	luidHigh    int32
	flags       uint32
}

func (c adapterCandidate) isSoftware() bool {
	return c.flags&dxgiAdapterFlagSoftware != 0 || (c.vendorID == 0x1414 && c.deviceID == 0x008C)
}

type d3d11OptionsResult struct {
	constantBufferPartialUpdate bool
	constantBufferOffsetting    bool
}

type formatProbeReport struct {
	Name    string `json:"name"`
	Format  uint32 `json:"format"`
	Support uint32 `json:"support"`
	HRESULT uint32 `json:"hresult"`
	CoreOK  bool   `json:"core_ok,omitempty"`
}

type dxbcModuleReport struct {
	Stage   string `json:"stage"`
	Entry   string `json:"entry"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	Match2x bool   `json:"match_2x"`
}

type pipelineDrawSpec struct {
	name         string
	vsEntry      string
	psEntry      string
	rtFormat     uint32
	t0Format     uint32
	useSampler   bool
	premul       bool
	stride       int
	attrCount    int
	useSubregion bool
	instanceData []byte
}

type pipelineDrawReport struct {
	Name        string `json:"name"`
	RTFormat    uint32 `json:"rt_format"`
	TopNonZero  int    `json:"top_nonzero"`
	BotNonZero  int    `json:"bot_nonzero"`
	RowPitch    uint32 `json:"row_pitch"`
	CopyMode    string `json:"copy_mode"`
}

// SpikeReport captures the complete deterministic output of ADR-133 Stage 0.
type SpikeReport struct {
	AdapterName              string               `json:"adapter_name"`
	AdapterVendorID          uint32               `json:"adapter_vendor_id"`
	AdapterDeviceID          uint32               `json:"adapter_device_id"`
	AdapterLUID              string               `json:"adapter_luid"`
	AdapterEnumPath          string               `json:"adapter_enum_path"`
	UsedWARP                 bool                 `json:"used_warp"`
	FeatureLevel             uint32               `json:"feature_level"`
	ConstantBufferOffsetting bool                 `json:"constant_buffer_offsetting"`
	ConstantBufferPartial    bool                 `json:"constant_buffer_partial_update"`
	FormatProbes             []formatProbeReport  `json:"format_probes"`
	FenceCompletedValue      uint64               `json:"fence_completed_value"`
	DeviceRemovedEventOK     bool                 `json:"device_removed_event_ok"`
	DCompPath                string               `json:"dcomp_path"`
	DCompSessionID           uint32               `json:"dcomp_session_id,omitempty"`
	DCompV1FallbackHR        uint32               `json:"dcomp_v1_fallback_hr,omitempty"`
	DCompV2FallbackHR        uint32               `json:"dcomp_v2_fallback_hr,omitempty"`
	D3DCompilerPath          string               `json:"d3dcompiler_path"`
	D3DCompilerVersion       string               `json:"d3dcompiler_version"`
	D3DCompilerSHA256        string               `json:"d3dcompiler_sha256"`
	DXBCModules              []dxbcModuleReport   `json:"dxbc_modules"`
	PipelineDraws            []pipelineDrawReport `json:"pipeline_draws"`
	SlotHits                 map[string]int       `json:"slot_hits"`
}

type d3d11CompilerInfo struct {
	path    string
	version string
	sha256  string
}

type d3d11DrawResult struct {
	pixels   []byte
	rowPitch uint32
}

type d3d11DeviceHandle interface {
	getImmediateContext() (uintptr, error)
	getFeatureLevel() uint32
	getDeviceRemovedReason() uint32
	queryInterfaceDevice4() (uintptr, error)
	queryInterfaceDevice5() (uintptr, error)
	queryAdapterDesc1() (adapterCandidate, error)
	checkOptions() (d3d11OptionsResult, error)
	checkFormatSupport(format uint32) (uint32, uint32)
	createFence(initial uint64) (uintptr, error)
	registerDeviceRemovedEvent(dev4, event uintptr) (uint32, error)
	unregisterDeviceRemoved(dev4 uintptr, cookie uint32)
	drawPipeline(spec pipelineDrawSpec, vsDXBC, psDXBC []byte) (d3d11DrawResult, error)
	release()
}

type d3d11ContextHandle interface {
	queryInterfaceContext4() (uintptr, error)
	signal(ctx4, fence uintptr, val uint64) error
	flush()
	release()
}

type d3d11SpikeAPI interface {
	createDXGIFactory2() (factory uintptr, err error)
	enumAdapters(factory uintptr) (enumPath string, cands []adapterCandidate, err error)
	enumWarpAdapter(factory uintptr) (adapterCandidate, error)
	releaseAdapter(adapter uintptr)
	releaseFactory(factory uintptr)

	createDevice(adapter uintptr, driverType, flags uint32) (d3d11DeviceHandle, error)
	createContext(dev d3d11DeviceHandle) (d3d11ContextHandle, error)
	createEvent() (uintptr, error)
	closeHandle(h uintptr)
	fenceSetEvent(fence uintptr, val uint64, ev uintptr) error
	waitForEvent(ev uintptr, timeoutMS uint32) (uint32, error)
	fenceCompletedValue(fence uintptr) uint64
	releaseCOM(obj uintptr)

	dcompCreateV1() (uintptr, uint32)
	dcompCreateV2Desktop() (uintptr, uint32)
	dcompTestV1(dev uintptr) error
	dcompTestV2Desktop(dev uintptr) error
	currentSessionID() (uint32, error)

	compilerInfo() (d3d11CompilerInfo, error)
	compileAndStripDXBC(stage, entry, hlsl string) ([]byte, error)

	snapshotSlotHits() map[string]int
}

func formatLUID(low uint32, high int32) string {
	return fmt.Sprintf("%08x:%08x", uint32(high), low)
}

func floatsToBytes(vals ...float32) []byte {
	out := make([]byte, len(vals)*4)
	for i, v := range vals {
		bits := math.Float32bits(v)
		out[i*4] = byte(bits)
		out[i*4+1] = byte(bits >> 8)
		out[i*4+2] = byte(bits >> 16)
		out[i*4+3] = byte(bits >> 24)
	}
	return out
}

func buildStage0PipelineSpecs() []pipelineDrawSpec {
	return []pipelineDrawSpec{
		{
			name:         "quad",
			vsEntry:      "vs_quad",
			psEntry:      "fs_quad",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			stride:       96,
			attrCount:    6,
			instanceData: floatsToBytes(
				4, 2, 16, 8,
				0.2, 0.6, 0.9, 1.0,
				0, 0, 0, 0,
				0, 0, 0, 0,
				0, -1, 0, 0,
				0, 0, 0, 0,
			),
		},
		{
			name:         "shadow",
			vsEntry:      "vs_shadow",
			psEntry:      "fs_shadow",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			stride:       64,
			attrCount:    4,
			instanceData: floatsToBytes(
				6, 4, 16, 4,
				0.1, 0.2, 0.3, 1.0,
				0, 0, 0, 0,
				1.0, -1, 0, 0,
			),
		},
		{
			name:         "glyph",
			vsEntry:      "vs_glyph",
			psEntry:      "fs_glyph",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			t0Format:     dxgiFormatR8Unorm,
			stride:       48,
			attrCount:    3,
			instanceData: floatsToBytes(
				4, 2, 4, 4,
				0, 0, -1, 0,
				1, 1, 1, 1,
			),
		},
		{
			name:         "gradMask",
			vsEntry:      "vs_grad_mask",
			psEntry:      "fs_grad_mask",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			t0Format:     dxgiFormatR8Unorm,
			premul:       true,
			stride:       80,
			attrCount:    5,
			instanceData: floatsToBytes(
				4, 2, 4, 4,
				0, 0, -1, 0,
				0, 0.25, 0, 1,
				1, 0, 0, 1,
				0, 1, 0, 1,
			),
		},
		{
			name:         "image",
			vsEntry:      "vs_image",
			psEntry:      "fs_image",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			t0Format:     dxgiFormatB8G8R8A8Unorm,
			useSampler:   true,
			premul:       true,
			stride:       96,
			attrCount:    6,
			instanceData: floatsToBytes(
				4, 2, 16, 8,
				0, 0, 0, 0,
				1, -1, 0, 0,
				0, 0, 1, 1,
				0, 0, 1, 1,
				1, 0, 0, 1,
			),
		},
		{
			name:         "layer",
			vsEntry:      "vs_layer",
			psEntry:      "fs_layer",
			rtFormat:     dxgiFormatB8G8R8A8Unorm,
			t0Format:     dxgiFormatB8G8R8A8Unorm,
			useSampler:   true,
			premul:       true,
			stride:       80,
			attrCount:    5,
			instanceData: floatsToBytes(
				4, 2, 4, 4,
				0, 0, 1, 1,
				1, 0, 0, 1,
				4, 2, 1, -1,
				0, 0, 0, 0,
			),
		},
		{
			name:         "atlasCopy",
			vsEntry:      "vs_glyph",
			psEntry:      "fs_atlas",
			rtFormat:     dxgiFormatR8Unorm,
			t0Format:     dxgiFormatR8Unorm,
			useSubregion: true,
			stride:       48,
			attrCount:    3,
			instanceData: floatsToBytes(
				4, 2, 4, 4,
				0, 0, -1, 0,
				1, 1, 1, 1,
			),
		},
	}
}

func runD3D11Stage0Spike(api d3d11SpikeAPI, hlslModules []hlslModuleSpec, hlslSources map[string]string, requireDComp bool) (*SpikeReport, error) {
	report := &SpikeReport{}

	dev, err := selectAndCreateDevice(api, report)
	if err != nil {
		return nil, err
	}
	defer dev.release()

	ctx, err := api.createContext(dev)
	if err != nil {
		return nil, err
	}
	defer ctx.release()

	if err := probeDeviceCapabilitiesAndFormats(dev, report); err != nil {
		return nil, err
	}

	if err := probeFenceAndDeviceRemoved(api, dev, ctx, report); err != nil {
		return nil, err
	}

	if err := probeDirectComposition(api, requireDComp, report); err != nil {
		return nil, err
	}

	dxbcByKey, err := compileAllDXBC(api, hlslModules, hlslSources, report)
	if err != nil {
		return nil, err
	}

	if err := drawAndVerifyPipelines(dev, dxbcByKey, report); err != nil {
		return nil, err
	}

	report.SlotHits = maps.Clone(api.snapshotSlotHits())
	return report, nil
}

func selectAndCreateDevice(api d3d11SpikeAPI, report *SpikeReport) (d3d11DeviceHandle, error) {
	factory, err := api.createDXGIFactory2()
	if err != nil {
		return nil, fmt.Errorf("CreateDXGIFactory2: %w", err)
	}
	defer api.releaseFactory(factory)

	enumPath, cands, err := api.enumAdapters(factory)
	if err != nil {
		return nil, fmt.Errorf("enumerate adapters: %w", err)
	}
	defer func() {
		for _, c := range cands {
			api.releaseAdapter(c.handle)
		}
	}()
	report.AdapterEnumPath = enumPath

	dev, usedWARP := tryCreateFromCandidates(api, cands)
	if dev == nil {
		dev, err = fallbackCreateWarpDevice(api, factory, report)
		if err != nil {
			return nil, err
		}
		usedWARP = true
	}

	desc, err := dev.queryAdapterDesc1()
	if err != nil {
		dev.release()
		return nil, fmt.Errorf("queryAdapterDesc1: %w", err)
	}
	report.AdapterName = desc.description
	report.AdapterVendorID = desc.vendorID
	report.AdapterDeviceID = desc.deviceID
	report.AdapterLUID = formatLUID(desc.luidLow, desc.luidHigh)
	report.UsedWARP = usedWARP || desc.isSoftware()
	return dev, nil
}

func tryCreateFromCandidates(api d3d11SpikeAPI, cands []adapterCandidate) (d3d11DeviceHandle, bool) {
	for _, wantSoftware := range []bool{false, true} {
		for _, c := range cands {
			if c.isSoftware() != wantSoftware {
				continue
			}
			dev, err := api.createDevice(c.handle, d3dDriverTypeUnk, d3d11CreateDeviceBGRA)
			if err == nil {
				return dev, wantSoftware
			}
		}
	}
	return nil, false
}

func fallbackCreateWarpDevice(api d3d11SpikeAPI, factory uintptr, report *SpikeReport) (d3d11DeviceHandle, error) {
	warp, err := api.enumWarpAdapter(factory)
	if err == nil && warp.handle != 0 {
		defer api.releaseAdapter(warp.handle)
		dev, devErr := api.createDevice(warp.handle, d3dDriverTypeUnk, d3d11CreateDeviceBGRA)
		if devErr == nil {
			report.AdapterEnumPath = "factory4_warp_adapter"
			return dev, nil
		}
	}
	report.AdapterEnumPath = "null_adapter_warp"
	dev, devErr := api.createDevice(0, d3dDriverTypeWARP, d3d11CreateDeviceBGRA)
	if devErr != nil {
		return nil, fmt.Errorf("WARP device creation fallback failed: %w", devErr)
	}
	return dev, nil
}

func probeDeviceCapabilitiesAndFormats(dev d3d11DeviceHandle, report *SpikeReport) error {
	fl := dev.getFeatureLevel()
	if fl < d3dFeatureLevel110 {
		return fmt.Errorf("feature level %#x < 0xB000", fl)
	}
	report.FeatureLevel = fl

	if reason := dev.getDeviceRemovedReason(); reason != hrOK {
		return fmt.Errorf("GetDeviceRemovedReason returned %#x", reason)
	}

	opts, err := dev.checkOptions()
	if err != nil {
		return fmt.Errorf("CheckFeatureSupport(D3D11_OPTIONS): %w", err)
	}
	report.ConstantBufferOffsetting = opts.constantBufferOffsetting
	report.ConstantBufferPartial = opts.constantBufferPartialUpdate

	core := []struct {
		name string
		fmt  uint32
		need uint32
	}{
		{"BGRA8_UNORM", dxgiFormatB8G8R8A8Unorm, d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupShaderSample | d3d11FmtSupShaderLoad},
		{"RGBA8_UNORM", dxgiFormatR8G8B8A8Unorm, d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupShaderSample | d3d11FmtSupShaderLoad},
		{"R8_UNORM", dxgiFormatR8Unorm, d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupShaderLoad},
		{"RGBA32_FLOAT", dxgiFormatR32G32B32A32Float, d3d11FmtSupTexture2D | d3d11FmtSupShaderLoad},
	}
	for _, item := range core {
		sup, hr := dev.checkFormatSupport(item.fmt)
		ok := int32(hr) >= 0 && (sup&item.need) == item.need
		report.FormatProbes = append(report.FormatProbes, formatProbeReport{
			Name:    item.name,
			Format:  item.fmt,
			Support: sup,
			HRESULT: hr,
			CoreOK:  ok,
		})
		if !ok {
			return fmt.Errorf("core format %s unsupported: hr=%#x support=%#x need=%#x", item.name, hr, sup, item.need)
		}
	}

	channelB := []struct {
		name string
		fmt  uint32
	}{
		{"R8G8_UNORM", dxgiFormatR8G8Unorm},
		{"R16G16B16A16_FLOAT", dxgiFormatR16G16B16A16Float},
		{"NV12", dxgiFormatNV12},
	}
	for _, item := range channelB {
		sup, hr := dev.checkFormatSupport(item.fmt)
		report.FormatProbes = append(report.FormatProbes, formatProbeReport{
			Name:    item.name,
			Format:  item.fmt,
			Support: sup,
			HRESULT: hr,
		})
	}
	return nil
}

func probeFenceAndDeviceRemoved(api d3d11SpikeAPI, dev d3d11DeviceHandle, ctx d3d11ContextHandle, report *SpikeReport) error {
	dev4, err := dev.queryInterfaceDevice4()
	if err != nil {
		return fmt.Errorf("QI(ID3D11Device4): %w", err)
	}
	defer api.releaseCOM(dev4)

	dev5, err := dev.queryInterfaceDevice5()
	if err != nil {
		return fmt.Errorf("QI(ID3D11Device5): %w", err)
	}
	defer api.releaseCOM(dev5)

	ctx4, err := ctx.queryInterfaceContext4()
	if err != nil {
		return fmt.Errorf("QI(ID3D11DeviceContext4): %w", err)
	}
	defer api.releaseCOM(ctx4)

	fence, err := dev.createFence(0)
	if err != nil {
		return fmt.Errorf("CreateFence: %w", err)
	}
	defer api.releaseCOM(fence)

	ev, err := api.createEvent()
	if err != nil {
		return fmt.Errorf("CreateEventEx(fence): %w", err)
	}
	defer api.closeHandle(ev)

	if err := ctx.signal(ctx4, fence, fenceTargetValue); err != nil {
		return fmt.Errorf("ID3D11DeviceContext4.Signal: %w", err)
	}
	ctx.flush()
	if err := api.fenceSetEvent(fence, fenceTargetValue, ev); err != nil {
		return fmt.Errorf("ID3D11Fence.SetEventOnCompletion: %w", err)
	}
	waitRes, err := api.waitForEvent(ev, waitTimeoutMS)
	if err != nil || waitRes != waitObject0 {
		return fmt.Errorf("WaitForSingleObject(fence) failed: res=%#x err=%w", waitRes, err)
	}
	completed := api.fenceCompletedValue(fence)
	if completed == ^uint64(0) || completed < fenceTargetValue {
		return fmt.Errorf("invalid fence completed value %#x", completed)
	}
	report.FenceCompletedValue = completed

	removedEv, err := api.createEvent()
	if err != nil {
		return fmt.Errorf("CreateEventEx(removed): %w", err)
	}
	defer api.closeHandle(removedEv)

	cookie, err := dev.registerDeviceRemovedEvent(dev4, removedEv)
	if err != nil {
		return fmt.Errorf("RegisterDeviceRemovedEvent: %w", err)
	}
	dev.unregisterDeviceRemoved(dev4, cookie)
	report.DeviceRemovedEventOK = true
	return nil
}

// probeDirectComposition follows ADR-133:240,294 strictly: fall back to v2
// only when DCompositionCreateDevice itself returns E_INVALIDARG, and never
// mask post-creation CreateVisual/Commit failures.
func probeDirectComposition(api d3d11SpikeAPI, requireDComp bool, report *SpikeReport) error {
	v1, hr1 := api.dcompCreateV1()
	if int32(hr1) >= 0 {
		if v1 == 0 {
			return fmt.Errorf("dcomp v1 returned non-negative HRESULT (%#x) with NULL device", hr1)
		}
		defer api.releaseCOM(v1)
		if err := api.dcompTestV1(v1); err != nil {
			return fmt.Errorf("dcomp v1 post-creation failure: %w", err)
		}
		report.DCompPath = "v1"
		return nil
	}

	report.DCompV1FallbackHR = hr1
	if hr1 == hrInvalidArg {
		v2, hr2 := api.dcompCreateV2Desktop()
		if int32(hr2) >= 0 {
			if v2 == 0 {
				return fmt.Errorf("dcomp v2 returned non-negative HRESULT (%#x) with NULL device", hr2)
			}
			defer api.releaseCOM(v2)
			if err := api.dcompTestV2Desktop(v2); err != nil {
				return fmt.Errorf("dcomp v2 post-creation failure: %w", err)
			}
			report.DCompPath = "v2_desktop_device"
			return nil
		}
		report.DCompV2FallbackHR = hr2
	}

	if requireDComp {
		return fmt.Errorf("dcomp creation failed with requireDComp=true: v1_hr=%#x v2_hr=%#x", report.DCompV1FallbackHR, report.DCompV2FallbackHR)
	}
	sid, err := api.currentSessionID()
	if err != nil {
		return fmt.Errorf("ProcessIdToSessionId: %w", err)
	}
	report.DCompPath = "unavailable_headless"
	report.DCompSessionID = sid
	return nil
}

func compileAllDXBC(api d3d11SpikeAPI, hlslModules []hlslModuleSpec, hlslSources map[string]string, report *SpikeReport) (map[string][]byte, error) {
	info, err := api.compilerInfo()
	if err != nil {
		return nil, fmt.Errorf("d3dcompiler info: %w", err)
	}
	report.D3DCompilerPath = info.path
	report.D3DCompilerVersion = info.version
	report.D3DCompilerSHA256 = info.sha256

	out := make(map[string][]byte, len(hlslModules))
	for _, mod := range hlslModules {
		key := mod.Stage + ":" + mod.Entry
		src, ok := hlslSources[key]
		if !ok {
			return nil, fmt.Errorf("missing embedded HLSL source for %s", key)
		}
		b1, err := api.compileAndStripDXBC(mod.Stage, mod.Entry, src)
		if err != nil {
			return nil, fmt.Errorf("DXBC compile run 1 failed for %s: %w", key, err)
		}
		b2, err := api.compileAndStripDXBC(mod.Stage, mod.Entry, src)
		if err != nil {
			return nil, fmt.Errorf("DXBC compile run 2 failed for %s: %w", key, err)
		}
		if len(b1) == 0 {
			return nil, fmt.Errorf("DXBC output empty for %s", key)
		}
		if !bytes.Equal(b1, b2) {
			return nil, fmt.Errorf("DXBC non-deterministic between runs for %s", key)
		}
		sum := sha256.Sum256(b1)
		report.DXBCModules = append(report.DXBCModules, dxbcModuleReport{
			Stage:   mod.Stage,
			Entry:   mod.Entry,
			Bytes:   len(b1),
			SHA256:  hex.EncodeToString(sum[:]),
			Match2x: true,
		})
		out[key] = b1
	}
	return out, nil
}

func drawAndVerifyPipelines(dev d3d11DeviceHandle, dxbcByKey map[string][]byte, report *SpikeReport) error {
	for _, spec := range buildStage0PipelineSpecs() {
		vsKey := stageVertex + ":" + spec.vsEntry
		psKey := stageFragment + ":" + spec.psEntry
		vsBC, ok := dxbcByKey[vsKey]
		if !ok {
			return fmt.Errorf("missing VS DXBC %s", vsKey)
		}
		psBC, ok := dxbcByKey[psKey]
		if !ok {
			return fmt.Errorf("missing PS DXBC %s", psKey)
		}
		res, err := dev.drawPipeline(spec, vsBC, psBC)
		if err != nil {
			return fmt.Errorf("pipeline %s draw failed: %w", spec.name, err)
		}
		bpp := 4
		if spec.rtFormat == dxgiFormatR8Unorm {
			bpp = 1
		}
		topNZ, botNZ, err := countTopAndBottomNonZero(res.pixels, int(res.rowPitch), drawCanvasSize, drawCanvasSize, bpp)
		if err != nil {
			return fmt.Errorf("pipeline %s readback invalid: %w", spec.name, err)
		}
		if topNZ <= 0 {
			return fmt.Errorf("pipeline %s produced blank top half (top=%d bot=%d)", spec.name, topNZ, botNZ)
		}
		if botNZ != 0 {
			return fmt.Errorf("pipeline %s unexpected pixels in bottom half (possible Y-flip: top=%d bot=%d)", spec.name, topNZ, botNZ)
		}
		copyMode := "CopyResource"
		if spec.useSubregion {
			copyMode = "CopySubresourceRegion"
		}
		report.PipelineDraws = append(report.PipelineDraws, pipelineDrawReport{
			Name:       spec.name,
			RTFormat:   spec.rtFormat,
			TopNonZero: topNZ,
			BotNonZero: botNZ,
			RowPitch:   res.rowPitch,
			CopyMode:   copyMode,
		})
	}
	return nil
}

func countTopAndBottomNonZero(pixels []byte, rowPitch, width, height, bpp int) (topNZ, botNZ int, err error) {
	if width <= 0 || height <= 0 || bpp <= 0 {
		return 0, 0, errors.New("invalid canvas dimensions")
	}
	if rowPitch < width*bpp {
		return 0, 0, fmt.Errorf("rowPitch %d < width*bpp %d", rowPitch, width*bpp)
	}
	if len(pixels) < (height-1)*rowPitch+width*bpp {
		return 0, 0, fmt.Errorf("pixel buffer len %d too short for %dx%d pitch=%d", len(pixels), width, height, rowPitch)
	}
	split := height / 2
	for y := range height {
		rowStart := y * rowPitch
		for x := range width {
			off := rowStart + x*bpp
			nonzero := false
			for c := range bpp {
				if pixels[off+c] != 0 {
					nonzero = true
					break
				}
			}
			if !nonzero {
				continue
			}
			if y < split {
				topNZ++
			} else {
				botNZ++
			}
		}
	}
	return topNZ, botNZ, nil
}
