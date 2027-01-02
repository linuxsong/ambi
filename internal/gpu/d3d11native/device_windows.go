//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"golang.org/x/sys/windows"
)

const (
	hrInvalidArg           uint32 = 0x80070057
	hrOutOfMemory          uint32 = 0x8007000E
	dxgiErrorNotFound      uint32 = 0x887A0002
	dxgiErrorDeviceRemoved uint32 = 0x887A0005
	dxgiErrorDeviceHung    uint32 = 0x887A0006
	dxgiErrorDeviceReset   uint32 = 0x887A0007
	dxgiErrorDriverIntern  uint32 = 0x887A0020

	dxgiGPUPreferenceMinPwr uint32 = 1
	d3dFeatureLevel110      uint32 = 0xB000
	d3dFeatureLevel111      uint32 = 0xB100
	d3dDriverTypeUnknown    uint32 = 0
	d3dDriverTypeWARP       uint32 = 5
	d3d11CreateDeviceBGRA   uint32 = 0x20
	d3d11SDKVersion         uint32 = 7
	d3d11FeatureOptions     uint32 = 5

	d3d11FmtSupTexture2D    uint32 = 0x20
	d3d11FmtSupShaderLoad   uint32 = 0x100
	d3d11FmtSupShaderSample uint32 = 0x200
	d3d11FmtSupRenderTarget uint32 = 0x4000
	d3d11FmtSupBlendable    uint32 = 0x8000
	d3d11FmtSupDisplay      uint32 = 0x00080000

	eventModifyStateAndSync uint32 = windows.EVENT_MODIFY_STATE | windows.SYNCHRONIZE
	waitObject0             uint32 = 0
)

type deviceCloseState uint32

const (
	deviceOpen deviceCloseState = iota
	deviceClosingDraining
	deviceClosingAwaitingReads
	deviceClosed
)

type deviceHealthState uint32

const (
	healthHealthy deviceHealthState = iota
	healthFaulted
	healthLost
)

type mappedReadNode struct {
	next *mappedReadNode
	buf  *bufferRes
}

// testRuntimeHooks lets in-package fault-injection tests exercise cold error
// branches (D3612) while keeping the nil-pointer production hot path allocation-free.
type testRuntimeHooks struct {
	queryFactory6         func(factory uintptr) (uintptr, uint32)
	queryDevice5          func(dev uintptr, iid *windows.GUID, out *uintptr) uint32
	registerDeviceRemoved func(dev4 uintptr, ev windows.Handle, cookie *uint32) uint32
	checkFeatureSupport   func(dev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32
	checkFormatSupport    func(dev uintptr, format uint32, support *uint32) uint32
	createBlendState      func(dev uintptr, desc *d3d11BlendDesc, out *uintptr) uint32
	createBuffer          func(dev uintptr, desc *d3d11BufferDesc, initData *d3d11SubresourceData, out *uintptr) uint32
	createTexture2D       func(dev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32
	mapResource           func(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32
	unmapResource         func(ctx, res uintptr, subres uint32)
	fenceSignal           func(ctx4, fence uintptr, val uint64) uint32
	fenceSetEvent         func(fence uintptr, val uint64, ev uintptr) uint32
	fenceCompleted        func(fence uintptr) uint64
	setEvent              func(ev windows.Handle) error
	waitForMultiple       func(handles []windows.Handle, timeoutMS uint32) (uint32, error)
	getRemovedReason      func(dev uintptr) uint32
	queryFactory2         func(d3dDev uintptr) (uintptr, error)
	createSwapChainHwnd   func(factory, device, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32
	makeWindowAssociation func(factory, hwnd uintptr, flags uint32) uint32
	qiSwapChain2          func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32
	setMaxFrameLatency    func(sc2 uintptr, maxLatency uint32) uint32
	getWaitableObj        func(sc2 uintptr) uintptr
	resizeBuffers         func(sc uintptr, bufferCount, width, height, format, flags uint32) uint32
	present1              func(sc1 uintptr, syncInterval, presentFlags uint32, params *dxgiPresentParameters) uint32
	getBuffer             func(sc uintptr, index uint32, iid *windows.GUID, out *uintptr) uint32
	getLastPresentCount   func(sc uintptr, out *uint32) uint32
	getFrameStatistics    func(sc uintptr, out *dxgiFrameStatistics) uint32
	queryQPC              func(out *int64) bool
	releaseCOM            func(ptr uintptr)
	closeHandle           func(h windows.Handle) error

	qiSwapChain3           func(sc1 uintptr, iid *windows.GUID, out *uintptr) uint32
	checkColorSpaceSupport func(sc3 uintptr, cs uint32, flags *uint32) uint32
	setColorSpace1         func(sc3 uintptr, cs uint32) uint32
}

// Device implements webgpu.Device (RenderDevice + SurfaceDevice),
// webgpu.SubmissionTracker, and webgpu.DeviceEpochProvider over Direct3D 11.4
// with a bounded in-flight ring, a single background 4-event fence waiter
// goroutine, and CreateSwapChainForHwnd Flip+Waitable window surfaces.
type Device struct {
	// Immutable device metadata and capability bits.
	epoch        uint64
	adapterInfo  webgpu.AdapterInfo
	report       *OpenReport
	cbOffsetting bool

	supportsRGBA16Float        bool
	supportsRGBA16FloatDisplay bool

	// Lifecycle & health atomics (lock order: mu -> waiter.waitMu -> faultMu).
	closeState    atomic.Uint32
	healthState   atomic.Uint32
	removedReason atomic.Uint32

	faultMu sync.Mutex
	fault   error

	mu sync.Mutex

	// Owned COM handles (released in finishCloseLocked after stopping waiter).
	d3dDev            uintptr
	d3dDev4           uintptr
	d3dCtx            uintptr
	d3dCtx4           uintptr
	dxgiFactory2      uintptr
	fence             uintptr
	removedCookie     uint32
	removedRegistered bool
	rasterizerState   uintptr
	depthStencilState uintptr
	linearSampler     uintptr
	nearestSampler    uintptr
	blendStates       map[blendKey]uintptr

	// Asynchronous fence waiter, multi-slot submission ring, and deferred COM queue.
	waiter           fenceWaiter
	surfaceOpsWG     sync.WaitGroup
	inFlight         inFlightRing
	immediatePending bool

	// Handle table (sole owner of API-level ref counts).
	nextHandle uint64
	handles    map[uint64]any

	// Active MapRead intrusive linked list and unpack scratch buffer.
	reading              *mappedReadNode
	readbackScratch      []byte
	readbackScratchInUse bool

	// Pooled pure-Go command recording structs.
	encoderPool []*encoderRes
	passPool    []*renderPassRes
	cmdBufPool  []*cmdBufRes

	hooks *testRuntimeHooks
}

// Available reports whether d3d11.dll and dxgi.dll can be loaded on this Windows system.
func Available() bool {
	return procD3D11CreateDevice.Find() == nil && procCreateDXGIFactory2.Find() == nil
}

// Open opens a Direct3D 11 RenderDevice using default options (MaxInFlight=1).
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions enumerates DXGI adapters, applies filtering and WARP fallback,
// validates D3D11.4/11.5 (Win10 1703 floor) and required format BLENDABLE support,
// and initializes an asynchronous Direct3D 11 RenderDevice.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	return openWithOptionsHooks(opts, nil)
}

func openWithOptionsHooks(opts OpenOptions, hooks *testRuntimeHooks) (*Device, *OpenReport, error) {
	filterRaw, maxInFlight := normalizeOpenOptions(opts)
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendD3D11,
		AdapterFilter: filterRaw,
		MaxInFlight:   maxInFlight,
	}
	fail := func(stage webgpu.Stage, err error) (*Device, *OpenReport, error) {
		wrapped := webgpu.WrapStage(stage, err)
		rep.ErrorStage = stage
		rep.Error = wrapped.Error()
		emitDiagnosticReportTo(os.Stderr, rep, opts.SuppressDiagnosticPrint)
		return nil, rep, wrapped
	}

	if err := procCreateDXGIFactory2.Find(); err != nil {
		return fail(webgpu.StageLibrary, err)
	}
	if err := procD3D11CreateDevice.Find(); err != nil {
		return fail(webgpu.StageLibrary, err)
	}

	var factory uintptr
	r, _, _ := procCreateDXGIFactory2.Call(0, uintptr(unsafe.Pointer(&iidIDXGIFactory2)), uintptr(unsafe.Pointer(&factory)))
	if int32(r) < 0 || factory == 0 {
		return fail(webgpu.StageAdapter, hrErr("CreateDXGIFactory2", uint32(r)))
	}
	defer comRelease(factory)

	enumPath, cands, err := enumerateDXGICandidates(factory, hooks)
	if err != nil {
		return fail(webgpu.StageAdapter, err)
	}
	defer func() {
		for i := range cands {
			comRelease(cands[i].handle)
		}
	}()
	rep.AdapterEnumPath = enumPath

	filter := parseAdapterFilter(filterRaw)
	planned, diags := planD3D11Candidates(cands, filter, opts)
	rep.Candidates = diags
	if len(planned) == 0 {
		return fail(webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, FormatCandidateSummary(diags)))
	}

	var lastStage = webgpu.StageDevice
	var lastErr error
	for _, idx := range planned {
		dev, stage, openErr := tryOpenCandidate(&cands[idx], rep, maxInFlight, hooks)
		if openErr == nil {
			diags[idx].Status = "selected"
			markUntriedCandidates(diags)
			emitDiagnosticReportTo(os.Stderr, rep, opts.SuppressDiagnosticPrint)
			return dev, rep, nil
		}
		diags[idx].Status = "failed"
		diags[idx].Reason = openErr.Error()
		diags[idx].Stage = stage
		lastStage, lastErr = stage, openErr
	}
	markUntriedCandidates(diags)
	return fail(lastStage, fmt.Errorf("%w: %w (%s)", webgpu.ErrNoAdapter, lastErr, FormatCandidateSummary(diags)))
}

func enumerateDXGICandidates(factory uintptr, hooks *testRuntimeHooks) (string, []d3d11AdapterCandidate, error) {
	enumPath := "factory1_enum_adapters1"
	var factory6 uintptr
	var hr6 uint32
	if hooks != nil && hooks.queryFactory6 != nil {
		factory6, hr6 = hooks.queryFactory6(factory)
	} else {
		hr6 = comQueryInterface(factory, &iidIDXGIFactory6, &factory6)
	}

	var cands []d3d11AdapterCandidate
	var err error
	if int32(hr6) >= 0 && factory6 != 0 {
		defer comRelease(factory6)
		enumPath = "factory6_gpu_preference"
		cands, err = enumAdaptersWithFactory6(factory6)
	} else {
		cands, err = enumAdaptersWithFactory1(factory)
	}
	if err != nil {
		return "", nil, err
	}

	// Unconditionally include WARP in the candidate list before running the unified filter.
	hasSoftware := false
	for i := range cands {
		if cands[i].info.Software {
			hasSoftware = true
			break
		}
	}
	if !hasSoftware {
		warpCand, ok := enumerateWARPCandidate(factory)
		if ok {
			cands = append(cands, warpCand)
		} else {
			cands = append(cands, d3d11AdapterCandidate{
				driverType: d3dDriverTypeWARP,
				compatible: true,
				info: webgpu.AdapterInfo{
					Name:                  "Microsoft Basic Render Driver",
					Driver:                "d3d11",
					Description:           "WARP software adapter fallback",
					Backend:               webgpu.BackendD3D11,
					Type:                  webgpu.AdapterTypeSoftware,
					Software:              true,
					VendorID:              warpVendorID,
					DeviceID:              warpDeviceID,
					MaxTextureDimension2D: d3d11MaxTextureDim2D,
				},
			})
		}
	}
	return enumPath, cands, nil
}

func enumAdaptersWithFactory6(factory6 uintptr) ([]d3d11AdapterCandidate, error) {
	var out []d3d11AdapterCandidate
	for idx := uint32(0); ; idx++ {
		var ad uintptr
		hr := factory6EnumAdapterByGpuPreference(factory6, idx, dxgiGPUPreferenceMinPwr, &iidIDXGIAdapter1, &ad)
		if hr == dxgiErrorNotFound {
			return out, nil
		}
		if int32(hr) < 0 || ad == 0 {
			for i := range out {
				comRelease(out[i].handle)
			}
			return nil, hrErr("EnumAdapterByGpuPreference", hr)
		}
		cand, err := readDXGIAdapterCandidate(ad)
		if err != nil {
			comRelease(ad)
			for i := range out {
				comRelease(out[i].handle)
			}
			return nil, err
		}
		out = append(out, cand)
	}
}

func enumAdaptersWithFactory1(factory uintptr) ([]d3d11AdapterCandidate, error) {
	var out []d3d11AdapterCandidate
	for idx := uint32(0); ; idx++ {
		var ad uintptr
		hr := factory1EnumAdapters1(factory, idx, &ad)
		if hr == dxgiErrorNotFound {
			return out, nil
		}
		if int32(hr) < 0 || ad == 0 {
			for i := range out {
				comRelease(out[i].handle)
			}
			return nil, hrErr("EnumAdapters1", hr)
		}
		cand, err := readDXGIAdapterCandidate(ad)
		if err != nil {
			comRelease(ad)
			for i := range out {
				comRelease(out[i].handle)
			}
			return nil, err
		}
		out = append(out, cand)
	}
}

func enumerateWARPCandidate(factory uintptr) (d3d11AdapterCandidate, bool) {
	var factory4 uintptr
	if hr := comQueryInterface(factory, &iidIDXGIFactory4, &factory4); int32(hr) < 0 || factory4 == 0 {
		return d3d11AdapterCandidate{}, false
	}
	defer comRelease(factory4)
	var warp uintptr
	if hr := factory4EnumWarpAdapter(factory4, &iidIDXGIAdapter1, &warp); int32(hr) < 0 || warp == 0 {
		return d3d11AdapterCandidate{}, false
	}
	cand, err := readDXGIAdapterCandidate(warp)
	if err != nil {
		comRelease(warp)
		return d3d11AdapterCandidate{}, false
	}
	return cand, true
}

func readDXGIAdapterCandidate(ad uintptr) (d3d11AdapterCandidate, error) {
	var desc dxgiAdapterDesc1
	if hr := adapter1GetDesc1(ad, &desc); int32(hr) < 0 {
		return d3d11AdapterCandidate{}, hrErr("IDXGIAdapter1.GetDesc1", hr)
	}
	name := windows.UTF16ToString(desc.Description[:])
	at, isSW := classifyD3D11Adapter(desc.VendorID, desc.DeviceID, desc.Flags, uint64(desc.DedicatedVideoMemory), name)
	return d3d11AdapterCandidate{
		handle:     ad,
		driverType: d3dDriverTypeUnknown,
		luidLow:    desc.AdapterLuid.LowPart,
		luidHigh:   desc.AdapterLuid.HighPart,
		flags:      desc.Flags,
		compatible: true,
		info: webgpu.AdapterInfo{
			Name:                  name,
			Driver:                "d3d11",
			Description:           name,
			Backend:               webgpu.BackendD3D11,
			Type:                  at,
			Software:              isSW,
			Virtual:               at == webgpu.AdapterTypeVirtual,
			VendorID:              desc.VendorID,
			DeviceID:              desc.DeviceID,
			MaxTextureDimension2D: d3d11MaxTextureDim2D,
		},
	}, nil
}

func tryOpenCandidate(cand *d3d11AdapterCandidate, rep *OpenReport, maxInFlight int, hooks *testRuntimeHooks) (*Device, webgpu.Stage, error) {
	driverType := d3dDriverTypeUnknown
	if cand.handle == 0 {
		driverType = cand.driverType
	}
	levels := [2]uint32{d3dFeatureLevel111, d3dFeatureLevel110}
	var (
		d3dDev, d3dCtx                                uintptr
		dev4, dev5, ctx4, dxgiFactory2, fence         uintptr
		rast, dss, linSamp, nearSamp                  uintptr
		fenceEvent, submitEvent, stopEvent, removedEv windows.Handle
		removedCookie                                 uint32
		removedRegistered                             bool
		gotLevel                                      uint32
	)
	r, _, _ := procD3D11CreateDevice.Call(
		cand.handle,
		uintptr(driverType),
		0,
		uintptr(d3d11CreateDeviceBGRA),
		uintptr(unsafe.Pointer(&levels[0])),
		uintptr(len(levels)),
		uintptr(d3d11SDKVersion),
		uintptr(unsafe.Pointer(&d3dDev)),
		uintptr(unsafe.Pointer(&gotLevel)),
		uintptr(unsafe.Pointer(&d3dCtx)),
	)
	if int32(r) < 0 || d3dDev == 0 || d3dCtx == 0 {
		comRelease(d3dCtx)
		comRelease(d3dDev)
		return nil, webgpu.StageDevice, hrErr("D3D11CreateDevice", uint32(r))
	}
	ok := false
	// Single reverse-order rollback defer: UnregisterDeviceRemoved -> release all COM -> CloseHandle 4 Events.
	defer func() {
		if ok {
			return
		}
		if removedRegistered {
			dev4UnregisterDeviceRemoved(dev4, removedCookie)
		}
		comRelease(nearSamp)
		comRelease(linSamp)
		comRelease(dss)
		comRelease(rast)
		comRelease(fence)
		comRelease(dxgiFactory2)
		comRelease(ctx4)
		comRelease(dev5)
		comRelease(dev4)
		comRelease(d3dCtx)
		comRelease(d3dDev)
		for _, ev := range [4]windows.Handle{fenceEvent, submitEvent, stopEvent, removedEv} {
			if ev != 0 {
				_ = windows.CloseHandle(ev)
			}
		}
	}()

	fl := devGetFeatureLevel(d3dDev)
	if fl < d3dFeatureLevel110 {
		return nil, webgpu.StageDevice, fmt.Errorf("d3d11native: feature level %#x < 11_0", fl)
	}
	if reason := devGetDeviceRemovedReason(d3dDev); reason != 0 {
		return nil, webgpu.StageDevice, hrErr("GetDeviceRemovedReason", reason)
	}

	var optsData d3d11FeatureDataOptions
	var hrOpts uint32
	if hooks != nil && hooks.checkFeatureSupport != nil {
		hrOpts = hooks.checkFeatureSupport(d3dDev, d3d11FeatureOptions, unsafe.Pointer(&optsData), uint32(unsafe.Sizeof(optsData)))
	} else {
		hrOpts = devCheckFeatureSupport(d3dDev, d3d11FeatureOptions, unsafe.Pointer(&optsData), uint32(unsafe.Sizeof(optsData)))
	}
	if int32(hrOpts) < 0 {
		return nil, webgpu.StageDevice, hrErr("CheckFeatureSupport(D3D11_OPTIONS)", hrOpts)
	}

	// Enforce Win10 1703 floor via QI(ID3D11Device4) + QI(ID3D11Device5).
	// Retain dev4 on Device for UnregisterDeviceRemoved; release temporary dev5 immediately after CreateFence.
	if hr := comQueryInterface(d3dDev, &iidID3D11Device4, &dev4); int32(hr) < 0 || dev4 == 0 {
		return nil, webgpu.StageDevice, hrErr("QI(ID3D11Device4)", hr)
	}
	var hr5 uint32
	if hooks != nil && hooks.queryDevice5 != nil {
		hr5 = hooks.queryDevice5(d3dDev, &iidID3D11Device5, &dev5)
	} else {
		hr5 = comQueryInterface(d3dDev, &iidID3D11Device5, &dev5)
	}
	if int32(hr5) < 0 || dev5 == 0 {
		return nil, webgpu.StageDevice, hrErr("QI(ID3D11Device5)", hr5)
	}
	if hr := comQueryInterface(d3dCtx, &iidID3D11DeviceContext4, &ctx4); int32(hr) < 0 || ctx4 == 0 {
		return nil, webgpu.StageDevice, hrErr("QI(ID3D11DeviceContext4)", hr)
	}
	if hr := dev5CreateFence(dev5, 0, 0, &iidID3D11Fence, &fence); int32(hr) < 0 || fence == 0 {
		return nil, webgpu.StageDevice, hrErr("CreateFence", hr)
	}
	comRelease(dev5)
	dev5 = 0

	var facErr error
	if hooks != nil && hooks.queryFactory2 != nil {
		dxgiFactory2, facErr = hooks.queryFactory2(d3dDev)
	} else {
		dxgiFactory2, facErr = querySameOriginDXGIFactory2(d3dDev)
	}
	if facErr != nil {
		return nil, webgpu.StageDevice, facErr
	}

	probes, err := probeRequiredFormats(d3dDev, hooks)
	rep.FormatProbes = probes
	if err != nil {
		return nil, webgpu.StageDevice, err
	}

	// Query real adapter metadata when D3D11CreateDevice used synthetic pAdapter=0, WARP.
	info := cand.info
	luidLow, luidHigh := cand.luidLow, cand.luidHigh
	if cand.handle == 0 {
		if realInfo, lo, hi, qerr := queryDeviceAdapterInfo(d3dDev); qerr == nil {
			info, luidLow, luidHigh = realInfo, lo, hi
		}
	}

	// Auto-reset events for fenceEvent and submitEvent; manual-reset for stopEvent and removedEvent.
	fenceEvent, err = windows.CreateEventEx(nil, nil, 0, eventModifyStateAndSync)
	if err != nil {
		return nil, webgpu.StageDevice, fmt.Errorf("CreateEventEx(fence): %w", err)
	}
	submitEvent, err = windows.CreateEventEx(nil, nil, 0, eventModifyStateAndSync)
	if err != nil {
		return nil, webgpu.StageDevice, fmt.Errorf("CreateEventEx(submit): %w", err)
	}
	stopEvent, err = windows.CreateEventEx(nil, nil, windows.CREATE_EVENT_MANUAL_RESET, eventModifyStateAndSync)
	if err != nil {
		return nil, webgpu.StageDevice, fmt.Errorf("CreateEventEx(stop): %w", err)
	}
	removedEv, err = windows.CreateEventEx(nil, nil, windows.CREATE_EVENT_MANUAL_RESET, eventModifyStateAndSync)
	if err != nil {
		return nil, webgpu.StageDevice, fmt.Errorf("CreateEventEx(removed): %w", err)
	}

	var hrReg uint32
	if hooks != nil && hooks.registerDeviceRemoved != nil {
		hrReg = hooks.registerDeviceRemoved(dev4, removedEv, &removedCookie)
	} else {
		hrReg = dev4RegisterDeviceRemovedEvent(dev4, removedEv, &removedCookie)
	}
	if int32(hrReg) < 0 {
		return nil, webgpu.StageDevice, hrErr("RegisterDeviceRemovedEvent", hrReg)
	}
	removedRegistered = true

	rast, dss, linSamp, nearSamp, err = createDefaultRenderStates(d3dDev)
	if err != nil {
		return nil, webgpu.StageDevice, err
	}

	infoCopy := info
	rep.Selected = &infoCopy
	rep.AdapterLUID = fmt.Sprintf("%08x:%08x", uint32(luidHigh), luidLow)
	rep.UsedWARP = info.Software
	rep.FeatureLevel = fl
	rep.ConstantBufferOffsetting = optsData.ConstantBufferOffsetting != 0
	rep.ConstantBufferPartial = optsData.ConstantBufferPartialUpdate != 0

	f16 := formatProbe(probes, dxgiFormatR16G16B16A16Float)
	dev := &Device{
		epoch:        nextDeviceEpoch.Add(1),
		adapterInfo:  info,
		report:       rep,
		cbOffsetting: optsData.ConstantBufferOffsetting != 0,

		supportsRGBA16Float:        f16.OK,
		supportsRGBA16FloatDisplay: f16.OK && f16.Support&d3d11FmtSupDisplay != 0,

		d3dDev:            d3dDev,
		d3dDev4:           dev4,
		d3dCtx:            d3dCtx,
		d3dCtx4:           ctx4,
		dxgiFactory2:      dxgiFactory2,
		fence:             fence,
		removedCookie:     removedCookie,
		removedRegistered: removedRegistered,
		rasterizerState:   rast,
		depthStencilState: dss,
		linearSampler:     linSamp,
		nearestSampler:    nearSamp,
		blendStates:       make(map[blendKey]uintptr, 4),
		inFlight:          inFlightRing{cap: maxInFlight},
		handles:           make(map[uint64]any, 64),
		hooks:             hooks,
	}
	dev.waiter.fenceEvent = fenceEvent
	dev.waiter.submitEvent = submitEvent
	dev.waiter.stopEvent = stopEvent
	dev.waiter.removedEvent = removedEv
	dev.waiter.wakeupCh = make(chan struct{}, 1)
	dev.waiter.waitCond = sync.NewCond(&dev.waiter.waitMu)
	dev.waiter.waiterWG.Add(1)
	go dev.runFenceWaiter()
	ok = true
	return dev, webgpu.StageUnknown, nil
}

func probeRequiredFormats(d3dDev uintptr, hooks *testRuntimeHooks) ([]FormatSupportDiagnostic, error) {
	blendTarget := d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupBlendable | d3d11FmtSupShaderSample | d3d11FmtSupShaderLoad
	r8Target := d3d11FmtSupTexture2D | d3d11FmtSupRenderTarget | d3d11FmtSupBlendable | d3d11FmtSupShaderLoad
	maskTarget := d3d11FmtSupTexture2D | d3d11FmtSupShaderLoad
	specs := []struct {
		format   uint32
		req      uint32
		name     string
		optional bool
	}{
		{dxgiFormatB8G8R8A8Unorm, blendTarget, "BGRA8_UNORM", false},
		{dxgiFormatR8G8B8A8Unorm, blendTarget, "RGBA8_UNORM", false},
		{dxgiFormatR8Unorm, r8Target, "R8_UNORM", false},
		{dxgiFormatR32G32B32A32Float, maskTarget, "RGBA32_FLOAT", false},
		{dxgiFormatR16G16B16A16Float, blendTarget, "RGBA16_FLOAT", true},
	}
	out := make([]FormatSupportDiagnostic, 0, len(specs))
	for _, sp := range specs {
		var sup uint32
		var hr uint32
		if hooks != nil && hooks.checkFormatSupport != nil {
			hr = hooks.checkFormatSupport(d3dDev, sp.format, &sup)
		} else {
			hr = devCheckFormatSupport(d3dDev, sp.format, &sup)
		}
		ok := int32(hr) >= 0 && (sup&sp.req) == sp.req
		out = append(out, FormatSupportDiagnostic{
			Format: sp.format, Support: sup, HRESULT: hr, Required: sp.req, OK: ok,
		})
		if sp.optional && isDeviceLostHRESULT(hr) {
			return out, hrErr("CheckFormatSupport("+sp.name+")", hr)
		}
		if !ok && !sp.optional {
			return out, fmt.Errorf("d3d11native: format %s missing required support (hr=%#x sup=%#x req=%#x)", sp.name, hr, sup, sp.req)
		}
	}
	return out, nil
}

func formatProbe(probes []FormatSupportDiagnostic, format uint32) FormatSupportDiagnostic {
	for _, probe := range probes {
		if probe.Format == format {
			return probe
		}
	}
	return FormatSupportDiagnostic{}
}

func queryDeviceAdapterInfo(d3dDev uintptr) (webgpu.AdapterInfo, uint32, int32, error) {
	var dxgiDev uintptr
	if hr := comQueryInterface(d3dDev, &iidIDXGIDevice, &dxgiDev); int32(hr) < 0 || dxgiDev == 0 {
		return webgpu.AdapterInfo{}, 0, 0, hrErr("QI(IDXGIDevice)", hr)
	}
	defer comRelease(dxgiDev)
	var ad uintptr
	if hr := dxgiDeviceGetAdapter(dxgiDev, &ad); int32(hr) < 0 || ad == 0 {
		return webgpu.AdapterInfo{}, 0, 0, hrErr("IDXGIDevice.GetAdapter", hr)
	}
	defer comRelease(ad)
	var ad1 uintptr
	if hr := comQueryInterface(ad, &iidIDXGIAdapter1, &ad1); int32(hr) < 0 || ad1 == 0 {
		return webgpu.AdapterInfo{}, 0, 0, hrErr("QI(IDXGIAdapter1)", hr)
	}
	defer comRelease(ad1)
	cand, err := readDXGIAdapterCandidate(ad1)
	if err != nil {
		return webgpu.AdapterInfo{}, 0, 0, err
	}
	return cand.info, cand.luidLow, cand.luidHigh, nil
}

func createDefaultRenderStates(d3dDev uintptr) (rast, dss, linSamp, nearSamp uintptr, err error) {
	rd := d3d11RasterizerDesc{
		FillMode:        d3d11FillSolid,
		CullMode:        d3d11CullNone,
		DepthClipEnable: 1,
		ScissorEnable:   1,
	}
	if hr := devCreateRasterizerState(d3dDev, &rd, &rast); int32(hr) < 0 || rast == 0 {
		return 0, 0, 0, 0, hrErr("CreateRasterizerState", hr)
	}
	op := d3d11DepthStencilOpDesc{
		StencilFailOp: d3d11StencilOpKeep, StencilDepthFailOp: d3d11StencilOpKeep,
		StencilPassOp: d3d11StencilOpKeep, StencilFunc: d3d11ComparisonAlways,
	}
	dd := d3d11DepthStencilDesc{
		DepthEnable: 0, DepthFunc: d3d11ComparisonAlways,
		StencilReadMask: 0xFF, StencilWriteMask: 0xFF,
		FrontFace: op, BackFace: op,
	}
	if hr := devCreateDepthStencilState(d3dDev, &dd, &dss); int32(hr) < 0 || dss == 0 {
		comRelease(rast)
		return 0, 0, 0, 0, hrErr("CreateDepthStencilState", hr)
	}
	makeSamp := func(filter uint32) (uintptr, error) {
		sd := d3d11SamplerDesc{
			Filter: filter, AddressU: d3d11TexAddressClamp, AddressV: d3d11TexAddressClamp,
			AddressW: d3d11TexAddressClamp, MaxAnisotropy: 1, ComparisonFunc: d3d11ComparisonNever,
			MaxLOD: math.MaxFloat32,
		}
		var s uintptr
		if hr := devCreateSamplerState(d3dDev, &sd, &s); int32(hr) < 0 || s == 0 {
			return 0, hrErr("CreateSamplerState", hr)
		}
		return s, nil
	}
	linSamp, err = makeSamp(d3d11FilterLinear)
	if err != nil {
		comRelease(dss)
		comRelease(rast)
		return 0, 0, 0, 0, err
	}
	nearSamp, err = makeSamp(d3d11FilterNearest)
	if err != nil {
		comRelease(linSamp)
		comRelease(dss)
		comRelease(rast)
		return 0, 0, 0, 0, err
	}
	return rast, dss, linSamp, nearSamp, nil
}

func hrErr(op string, hr uint32) error {
	return fmt.Errorf("d3d11native: %s failed: %w (%#x)", op, syscall.Errno(hr), hr)
}

func isDeviceLostHRESULT(hr uint32) bool {
	switch hr {
	case dxgiErrorDeviceRemoved, dxgiErrorDeviceReset, dxgiErrorDeviceHung, dxgiErrorDriverIntern:
		return true
	default:
		return false
	}
}

func (d *Device) AdapterInfo() webgpu.AdapterInfo { return d.adapterInfo }

func (d *Device) canOperateLocked(_ string) bool {
	if d == nil || d.closeState.Load() != uint32(deviceOpen) {
		return false
	}
	health := deviceHealthState(d.healthState.Load())
	return health == healthHealthy && !d.waiter.waiterFaulted.Load()
}

func (d *Device) insertHandleLocked(obj any) uint64 {
	d.nextHandle++
	h := d.nextHandle
	d.handles[h] = obj
	return h
}

func (d *Device) lookupBufferLocked(h webgpu.Buffer) (*bufferRes, bool) {
	v, ok := d.handles[uint64(h)].(*bufferRes)
	return v, ok
}

func (d *Device) lookupTextureLocked(h webgpu.Texture) (*textureRes, bool) {
	v, ok := d.handles[uint64(h)].(*textureRes)
	return v, ok
}

func (d *Device) lookupTextureViewLocked(h webgpu.TextureView) (*textureViewRes, bool) {
	v, ok := d.handles[uint64(h)].(*textureViewRes)
	return v, ok
}

func (d *Device) lookupSamplerLocked(h webgpu.Sampler) (*samplerRes, bool) {
	v, ok := d.handles[uint64(h)].(*samplerRes)
	return v, ok
}

func (d *Device) lookupShaderModuleLocked(h webgpu.ShaderModule) (*shaderModuleRes, bool) {
	v, ok := d.handles[uint64(h)].(*shaderModuleRes)
	return v, ok
}

func (d *Device) lookupBGLLocked(h webgpu.BindGroupLayout) (*bglRes, bool) {
	v, ok := d.handles[uint64(h)].(*bglRes)
	return v, ok
}

func (d *Device) lookupPipelineLayoutLocked(h webgpu.PipelineLayout) (*pipelineLayoutRes, bool) {
	v, ok := d.handles[uint64(h)].(*pipelineLayoutRes)
	return v, ok
}

func (d *Device) lookupBindGroupLocked(h webgpu.BindGroup) (*bindGroupRes, bool) {
	v, ok := d.handles[uint64(h)].(*bindGroupRes)
	return v, ok
}

func (d *Device) lookupPipelineLocked(h webgpu.RenderPipeline) (*renderPipelineRes, bool) {
	v, ok := d.handles[uint64(h)].(*renderPipelineRes)
	return v, ok
}

func (d *Device) lookupEncoderLocked(h webgpu.CommandEncoder) (*encoderRes, bool) {
	v, ok := d.handles[uint64(h)].(*encoderRes)
	return v, ok
}

func (d *Device) lookupPassLocked(h webgpu.RenderPassEncoder) (*renderPassRes, bool) {
	v, ok := d.handles[uint64(h)].(*renderPassRes)
	return v, ok
}

func (d *Device) lookupCmdBufLocked(h webgpu.CommandBuffer) (*cmdBufRes, bool) {
	v, ok := d.handles[uint64(h)].(*cmdBufRes)
	return v, ok
}

func (d *Device) releaseHandle(h uint64) {
	if h == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reapCompletedLocked()
	obj, ok := d.handles[h]
	if !ok {
		return
	}
	delete(d.handles, h)
	d.releaseRefLocked(obj)
}

func (d *Device) releaseRefLocked(obj any) {
	switch r := obj.(type) {
	case *bufferRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			d.releaseBufferCOMLocked(r)
		}
	case *textureRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			d.releaseTextureCOMLocked(r)
		}
	case *textureViewRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			if r.swapchain != nil {
				delete(r.swapchain.views, r)
				d.deferReleaseBundleCOMLocked(r.srv, r.lastSubmitSeq, r.swapchain)
				d.deferReleaseBundleCOMLocked(r.rtv, r.lastSubmitSeq, r.swapchain)
				r.swapchain = nil
			} else {
				d.deferReleaseCOMLocked(r.srv, r.lastSubmitSeq)
				d.deferReleaseCOMLocked(r.rtv, r.lastSubmitSeq)
			}
			r.srv, r.rtv = 0, 0
			d.releaseRefLocked(r.tex)
			r.tex = nil
		}
	case *samplerRes:
		if r != nil && r.refs > 0 {
			r.refs--
		}
	case *shaderModuleRes:
		if r != nil && r.refs > 0 {
			r.refs--
		}
	case *bglRes:
		if r != nil && r.refs > 0 {
			r.refs--
		}
	case *pipelineLayoutRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			for i := range r.count {
				d.releaseRefLocked(r.groups[i])
				r.groups[i] = nil
			}
		}
	case *bindGroupRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			for i := range r.entryCount {
				e := &r.entries[i]
				d.releaseRefLocked(e.buf)
				d.releaseRefLocked(e.view)
				d.releaseRefLocked(e.sampler)
				*e = resolvedBindEntry{}
			}
			d.releaseRefLocked(r.layout)
			r.layout = nil
		}
	case *renderPipelineRes:
		if r == nil || r.refs == 0 {
			return
		}
		r.refs--
		if r.refs == 0 {
			d.releasePipelineCOMLocked(r)
			d.releaseRefLocked(r.layout)
			r.layout = nil
		}
	case *encoderRes:
		d.releaseEncoderContentsLocked(r)
		d.encoderPool = append(d.encoderPool, r)
	case *renderPassRes:
		if r.enc != nil {
			r.enc.activePass = nil
			r.enc = nil
		}
		d.releasePassContentsLocked(r)
		d.passPool = append(d.passPool, r)
	case *cmdBufRes:
		d.releaseCmdBufContentsLocked(r)
		r.submitted = false
		d.cmdBufPool = append(d.cmdBufPool, r)
	}
}

func (d *Device) markImmediateWriteLocked(lastSubmitSeq *uint64) {
	d.immediatePending = true
	markSeqMax(lastSubmitSeq, d.waiter.lastSubmittedSeq.Load()+1)
}

func (d *Device) WriteBuffer(handle webgpu.Buffer, offset uint64, data []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("WriteBuffer") {
		return
	}
	buf, ok := d.lookupBufferLocked(handle)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: WriteBuffer invalid buffer %d", handle))
		return
	}
	if buf.role == roleReadbackTicket {
		d.recordFault(errors.New("d3d11native: WriteBuffer rejects ReadbackTicket buffer"))
		return
	}
	if buf.usage&webgpu.BufferUsageCopyDestination == 0 {
		d.recordFault(fmt.Errorf("d3d11native: WriteBuffer buffer %d lacks CopyDestination", handle))
		return
	}
	if buf.mappedCount > 0 {
		d.recordFault(fmt.Errorf("d3d11native: WriteBuffer buffer %d is currently mapped", handle))
		return
	}
	if offset%4 != 0 || len(data)%4 != 0 {
		d.recordFault(fmt.Errorf("d3d11native: WriteBuffer requires 4-byte alignment (off=%d len=%d)", offset, len(data)))
		return
	}
	if offset > buf.size || uint64(len(data)) > buf.size-offset {
		d.recordFault(fmt.Errorf("d3d11native: WriteBuffer range [%d+%d] exceeds %d", offset, len(data), buf.size))
		return
	}
	if len(data) == 0 {
		return
	}
	if buf.role == roleUniformDynamic {
		// CPU-side shadow update only; GPU chunk upload occurs later during flushUniformChunkLocked.
		markUniformDirtyLocked(buf, offset, data)
		d.immediatePending = true
		return
	}
	box := d3d11Box{Left: uint32(offset), Right: uint32(offset + uint64(len(data))), Bottom: 1, Back: 1}
	ctxUpdateSubresource(d.d3dCtx, buf.d3dBuf, 0, &box, unsafe.Pointer(&data[0]), uint32(len(data)), 0)
	d.markImmediateWriteLocked(&buf.lastSubmitSeq)
}

func isEmptyExtent(size webgpu.Extent3D) bool {
	return size.Width == 0 || size.Height == 0 || size.DepthOrArrayLayers == 0
}

func (d *Device) WriteTexture(dst webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.canOperateLocked("WriteTexture") {
		return
	}
	tex, ok := d.lookupTextureLocked(dst.Texture)
	if !ok {
		d.recordFault(fmt.Errorf("d3d11native: WriteTexture invalid texture %d", dst.Texture))
		return
	}
	if texUnavailable(tex) {
		d.recordFault(fmt.Errorf("d3d11native: WriteTexture texture %d unavailable", dst.Texture))
		return
	}
	_, bpp, _ := dxgiFormatFor(tex.format)
	if err := validateWriteTextureArgs(tex, dst.Origin, data, layout, size, bpp); err != nil {
		d.recordFault(err)
		return
	}
	if isEmptyExtent(size) {
		return
	}
	rowBytes := uint64(size.Width) * uint64(bpp)
	bytesPerRow := uint64(layout.BytesPerRow)
	if bytesPerRow == 0 {
		bytesPerRow = rowBytes
	}
	off := layout.Offset
	// Branch 1: single row or tightly packed (no row padding).
	if size.Height == 1 || bytesPerRow == rowBytes {
		box := d3d11Box{
			Left: dst.Origin.X, Top: dst.Origin.Y,
			Right: dst.Origin.X + size.Width, Bottom: dst.Origin.Y + size.Height, Back: 1,
		}
		ctxUpdateSubresource(d.d3dCtx, tex.d3dTex, 0, &box, unsafe.Pointer(&data[off]), uint32(rowBytes), 0)
		d.markTexImmediateWriteLocked(tex)
		return
	}
	// Branch 2: multiple rows with full trailing padding on the final row.
	fullBytes := uint64(size.Height) * bytesPerRow
	if fullBytes/bytesPerRow == uint64(size.Height) && fullBytes <= uint64(len(data))-off {
		box := d3d11Box{
			Left: dst.Origin.X, Top: dst.Origin.Y,
			Right: dst.Origin.X + size.Width, Bottom: dst.Origin.Y + size.Height, Back: 1,
		}
		ctxUpdateSubresource(d.d3dCtx, tex.d3dTex, 0, &box, unsafe.Pointer(&data[off]), uint32(bytesPerRow), 0)
		d.markTexImmediateWriteLocked(tex)
		return
	}
	// Branch 3: multiple rows with truncated final row (no trailing padding).
	// Split into two zero-alloc UpdateSubresource calls so D3D11 never reads past len(data).
	bodyBox := d3d11Box{
		Left: dst.Origin.X, Top: dst.Origin.Y,
		Right: dst.Origin.X + size.Width, Bottom: dst.Origin.Y + size.Height - 1, Back: 1,
	}
	ctxUpdateSubresource(d.d3dCtx, tex.d3dTex, 0, &bodyBox, unsafe.Pointer(&data[off]), uint32(bytesPerRow), 0)
	lastOff := off + uint64(size.Height-1)*bytesPerRow
	lastBox := d3d11Box{
		Left: dst.Origin.X, Top: dst.Origin.Y + size.Height - 1,
		Right: dst.Origin.X + size.Width, Bottom: dst.Origin.Y + size.Height, Back: 1,
	}
	ctxUpdateSubresource(d.d3dCtx, tex.d3dTex, 0, &lastBox, unsafe.Pointer(&data[lastOff]), uint32(rowBytes), 0)
	d.markTexImmediateWriteLocked(tex)
}

func validateWriteTextureArgs(tex *textureRes, origin webgpu.Origin3D, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D, bpp uint32) error {
	if tex.usage&webgpu.TextureUsageCopyDestination == 0 {
		return errors.New("d3d11native: WriteTexture destination lacks CopyDestination")
	}
	if origin.Z != 0 || size.DepthOrArrayLayers > 1 {
		return fmt.Errorf("d3d11native: WriteTexture unsupported depth/array origin.Z=%d depth=%d", origin.Z, size.DepthOrArrayLayers)
	}
	if origin.X > tex.width || size.Width > tex.width-origin.X ||
		origin.Y > tex.height || size.Height > tex.height-origin.Y {
		return fmt.Errorf("d3d11native: WriteTexture region (%d,%d)+(%dx%d) exceeds %dx%d",
			origin.X, origin.Y, size.Width, size.Height, tex.width, tex.height)
	}
	if layout.RowsPerImage != 0 && layout.RowsPerImage < size.Height {
		return fmt.Errorf("d3d11native: WriteTexture RowsPerImage=%d < Height=%d", layout.RowsPerImage, size.Height)
	}
	if layout.Offset > uint64(len(data)) {
		return fmt.Errorf("d3d11native: WriteTexture offset=%d > len=%d", layout.Offset, len(data))
	}
	if isEmptyExtent(size) {
		return nil
	}
	rowBytes := uint64(size.Width) * uint64(bpp)
	bytesPerRow := uint64(layout.BytesPerRow)
	if bytesPerRow == 0 {
		if size.Height > 1 {
			return fmt.Errorf("d3d11native: WriteTexture BytesPerRow=0 with Height=%d > 1", size.Height)
		}
		bytesPerRow = rowBytes
	}
	if bytesPerRow < rowBytes {
		return fmt.Errorf("d3d11native: WriteTexture BytesPerRow=%d < rowBytes=%d", bytesPerRow, rowBytes)
	}
	avail := uint64(len(data)) - layout.Offset
	prevRows := uint64(size.Height - 1)
	if prevRows > 0 && bytesPerRow > math.MaxUint64/prevRows {
		return errors.New("d3d11native: WriteTexture stride overflow")
	}
	prevBytes := prevRows * bytesPerRow
	if prevBytes > math.MaxUint64-rowBytes || prevBytes+rowBytes > avail {
		return fmt.Errorf("d3d11native: WriteTexture data too small (avail=%d < need=%d)", avail, prevBytes+rowBytes)
	}
	return nil
}

func markUniformDirtyLocked(buf *bufferRes, offset uint64, data []byte) {
	copy(buf.shadow[offset:], data)
	end := offset + uint64(len(data))
	for i := range buf.cbChunkCount {
		chunkStart := uint64(i) * uniformChunkBytes
		chunkEnd := chunkStart + uint64(buf.cbChunkWidths[i])
		if offset < chunkEnd && end > chunkStart {
			buf.cbDirtyMask |= uint8(1) << i
		}
	}
	for k, e := range buf.fallbackCBs {
		fbStart := uint64(k.offset)
		fbEnd := fbStart + uint64(k.byteWidth)
		if offset < fbEnd && end > fbStart {
			e.dirty = true
		}
	}
}

func (d *Device) uploadDynamicCBLocked(cb uintptr, src []byte) bool {
	var mapped d3d11MappedSubresource
	var hr uint32
	if d.hooks != nil && d.hooks.mapResource != nil {
		hr = d.hooks.mapResource(d.d3dCtx, cb, 0, d3d11MapWriteDiscard, 0, &mapped)
	} else {
		hr = ctxMap(d.d3dCtx, cb, 0, d3d11MapWriteDiscard, 0, &mapped)
	}
	if int32(hr) < 0 {
		d.recordHRFault("Map(WRITE_DISCARD)", hr)
		return false
	}
	if mapped.PData == 0 {
		d.unmapStagingLocked(cb)
		d.recordFault(errors.New("d3d11native: Map(WRITE_DISCARD) returned NULL pData"))
		return false
	}
	copy(unsafe.Slice((*byte)(foreignPtr(mapped.PData)), len(src)), src)
	d.unmapStagingLocked(cb)
	d.immediatePending = true
	return true
}

func (d *Device) flushUniformChunkLocked(buf *bufferRes, chunkIdx int) (uintptr, uint32, bool) {
	cb := buf.cbChunks[chunkIdx]
	chunkW := buf.cbChunkWidths[chunkIdx]
	bit := uint8(1) << chunkIdx
	if buf.cbDirtyMask&bit != 0 {
		start := uint64(chunkIdx) * uniformChunkBytes
		if !d.uploadDynamicCBLocked(cb, buf.shadow[start:start+uint64(chunkW)]) {
			return 0, 0, false
		}
		buf.cbDirtyMask &^= bit
	}
	return cb, chunkW, true
}

func (d *Device) resolveUniformBindingTargetLocked(e *resolvedBindEntry) (cb uintptr, firstConst, numConst, cbWidth uint32, ok bool) {
	buf := e.buf
	if !d.cbOffsetting || e.crossesChunk {
		key := fallbackCBKey{offset: uint32(e.offset), byteWidth: uint32(e.alignedBound)}
		if buf.fallbackCBs == nil {
			buf.fallbackCBs = make(map[fallbackCBKey]*fallbackCBEntry, 4)
		}
		entry, exists := buf.fallbackCBs[key]
		if !exists {
			cd := d3d11BufferDesc{
				ByteWidth:      key.byteWidth,
				Usage:          d3d11UsageDynamic,
				BindFlags:      d3d11BindConstantBuf,
				CPUAccessFlags: d3d11CPUAccessWrite,
			}
			var h uintptr
			var hr uint32
			if d.hooks != nil && d.hooks.createBuffer != nil {
				hr = d.hooks.createBuffer(d.d3dDev, &cd, nil, &h)
			} else {
				hr = devCreateBuffer(d.d3dDev, &cd, nil, &h)
			}
			if int32(hr) < 0 || h == 0 {
				d.recordHRFault("CreateBuffer(uniform fallback)", hr)
				return 0, 0, 0, 0, false
			}
			entry = &fallbackCBEntry{d3dBuf: h, dirty: true}
			buf.fallbackCBs[key] = entry
		}
		if entry.dirty {
			start := uint64(key.offset)
			if !d.uploadDynamicCBLocked(entry.d3dBuf, buf.shadow[start:start+uint64(key.byteWidth)]) {
				return 0, 0, 0, 0, false
			}
			entry.dirty = false
		}
		return entry.d3dBuf, 0, key.byteWidth / 16, key.byteWidth, true
	}

	chunkIdx := int(e.offset / uniformChunkBytes)
	localOff := e.offset % uniformChunkBytes
	cb, cbWidth, ok = d.flushUniformChunkLocked(buf, chunkIdx)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return cb, uint32(localOff / 16), uint32(e.alignedBound / 16), cbWidth, true
}

// Close synchronously drains in-flight work, waits for active surface DXGI and
// wait operations to return, and releases all GPU and swapchain resources.
// Aligning with the ADR-040 dedicated render-thread model, callers must never
// invoke Close from any synchronous WndProc callback stack frame (same-thread
// or cross-thread).
func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closeState.Load() != uint32(deviceOpen) {
		d.mu.Unlock()
		return
	}
	d.closeState.Store(uint32(deviceClosingDraining))
	var drainTarget uint64
	shouldDrain := !d.DeviceLost() && !d.waiter.waiterFaulted.Load()
	if shouldDrain {
		if d.immediatePending {
			_, _, _ = d.signalFenceAsyncLocked()
			shouldDrain = !d.DeviceLost() && !d.waiter.waiterFaulted.Load()
		}
		drainTarget = d.waiter.lastSubmittedSeq.Load()
	}
	d.mu.Unlock()

	// Wake external callers blocked in waitForSeq immediately so they fail as closed.
	d.broadcastWaiters()
	d.signalWakeup()

	if shouldDrain && drainTarget > d.CompletedSeq() {
		d.waitForDrain(drainTarget)
	}

	// Stop the fence waiter without holding d.mu so no lock-order inversion can occur.
	d.signalStopOnce()
	d.broadcastWaiters()
	d.signalWakeup()
	d.waiter.waiterWG.Wait()
	d.surfaceOpsWG.Wait()

	// Release all swapchain backbuffers/views outside d.mu, flush, then release swapchains.
	d.mu.Lock()
	d.unbindOMAndSRVLocked()
	d.reapCompletedLocked()
	var backbufCOMs []uintptr
	var bundles []bundleReleasePayload
	for h, obj := range d.handles {
		s, ok := obj.(*surfaceRes)
		if !ok {
			continue
		}
		delete(d.handles, h)
		d.extractSurfaceForCloseLocked(s, &backbufCOMs, &bundles)
	}
	d.extractDeferredSwapchainCOMsLocked(nil, &backbufCOMs)
	d.releaseBackbufsFlushAndBundlesLocked(backbufCOMs, bundles)
	defer d.mu.Unlock()
	for h, obj := range d.handles {
		delete(d.handles, h)
		d.releaseRefLocked(obj)
	}
	d.inFlight.clearSlots()
	if d.reading != nil {
		d.closeState.Store(uint32(deviceClosingAwaitingReads))
		return
	}
	d.finishCloseLocked()
}

func (d *Device) finishCloseLocked() {
	if d.closeState.Load() == uint32(deviceClosed) {
		return
	}
	for h, obj := range d.handles {
		delete(d.handles, h)
		d.releaseRefLocked(obj)
	}
	d.inFlight.clearSlots()
	d.drainAllDeferredCOMLocked()

	// Unregister device-removed notification before releasing ID3D11Device4 and closing events.
	if d.removedRegistered {
		dev4UnregisterDeviceRemoved(d.d3dDev4, d.removedCookie)
		d.removedRegistered = false
	}

	for k, bs := range d.blendStates {
		comRelease(bs)
		delete(d.blendStates, k)
	}
	comRelease(d.nearestSampler)
	comRelease(d.linearSampler)
	comRelease(d.depthStencilState)
	comRelease(d.rasterizerState)
	d.nearestSampler, d.linearSampler, d.depthStencilState, d.rasterizerState = 0, 0, 0, 0

	comRelease(d.fence)
	comRelease(d.dxgiFactory2)
	comRelease(d.d3dCtx4)
	comRelease(d.d3dCtx)
	comRelease(d.d3dDev4)
	comRelease(d.d3dDev)
	d.fence, d.dxgiFactory2, d.d3dCtx4, d.d3dCtx, d.d3dDev4, d.d3dDev = 0, 0, 0, 0, 0, 0

	// Close the 4 Win32 events only after every COM interface that could signal them is released.
	for _, ev := range []*windows.Handle{&d.waiter.fenceEvent, &d.waiter.submitEvent, &d.waiter.stopEvent, &d.waiter.removedEvent} {
		if *ev != 0 {
			_ = windows.CloseHandle(*ev)
			*ev = 0
		}
	}

	d.readbackScratch = nil
	d.encoderPool = nil
	d.passPool = nil
	d.cmdBufPool = nil
	// Intentionally preserve wakeupCh, waitCond, and hooks for race-free concurrent callers.
	d.closeState.Store(uint32(deviceClosed))
}

func (d *Device) validateMapReadLocked(handle webgpu.Buffer, offset, size uint64) (*bufferRes, error) {
	if !d.canOperateLocked("MapRead") {
		err := d.Fault()
		if err == nil {
			err = errors.New("d3d11native: MapRead on closed device")
		}
		return nil, err
	}
	buf, ok := d.lookupBufferLocked(handle)
	if !ok || buf.role != roleReadbackTicket {
		err := fmt.Errorf("d3d11native: MapRead invalid or non-readback buffer %d", handle)
		d.recordFault(err)
		return nil, err
	}
	if buf.mappedCount > 0 {
		err := fmt.Errorf("d3d11native: MapRead re-entrant map on buffer %d", handle)
		d.recordFault(err)
		return nil, err
	}
	if offset > buf.size || size > buf.size-offset {
		err := fmt.Errorf("d3d11native: MapRead range [%d+%d] exceeds %d", offset, size, buf.size)
		d.recordFault(err)
		return nil, err
	}
	return buf, nil
}

func (d *Device) MapRead(handle webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if done == nil {
		return
	}
	d.mu.Lock()
	d.reapCompletedLocked()
	buf, err := d.validateMapReadLocked(handle, offset, size)
	if err != nil {
		d.mu.Unlock()
		done(nil, err)
		return
	}
	for buf.lastSubmitSeq > d.CompletedSeq() {
		target := buf.lastSubmitSeq
		d.mu.Unlock()
		d.waitForSeq(target)
		d.mu.Lock()
		d.reapCompletedLocked()
		buf, err = d.validateMapReadLocked(handle, offset, size)
		if err != nil {
			d.mu.Unlock()
			done(nil, err)
			return
		}
	}

	node := &mappedReadNode{next: d.reading, buf: buf}
	d.reading = node
	buf.addRef()
	buf.mappedCount++

	finishNode := func() {
		d.mu.Lock()
		d.unlinkMappedReadLocked(node)
		buf.mappedCount--
		d.releaseRefLocked(buf)
		if d.closeState.Load() == uint32(deviceClosingAwaitingReads) && d.reading == nil {
			d.finishCloseLocked()
		}
		d.mu.Unlock()
	}

	if size == 0 || (len(buf.readbackOps) == 0 && len(buf.cpuBacking) == 0) {
		d.mu.Unlock()
		defer finishNode()
		var out []byte
		if size > 0 {
			out = make([]byte, size)
		}
		done(out, nil)
		return
	}
	d.mapReadStagingLocked(buf, offset, size, done, finishNode)
}

func (d *Device) mapStagingReadLocked(tex uintptr, minRowBytes, height uint32) (d3d11MappedSubresource, bool) {
	var mapped d3d11MappedSubresource
	var hr uint32
	if d.hooks != nil && d.hooks.mapResource != nil {
		hr = d.hooks.mapResource(d.d3dCtx, tex, 0, d3d11MapRead, 0, &mapped)
	} else {
		hr = ctxMap(d.d3dCtx, tex, 0, d3d11MapRead, 0, &mapped)
	}
	if int32(hr) < 0 {
		d.recordHRFault("Map(staging READ)", hr)
		return d3d11MappedSubresource{}, false
	}
	if mapped.PData == 0 {
		d.unmapStagingLocked(tex)
		d.recordFault(errors.New("d3d11native: Map(staging READ) returned NULL pData"))
		return d3d11MappedSubresource{}, false
	}
	if mapped.RowPitch < minRowBytes || (height > 0 && uint64(mapped.RowPitch) > uint64(math.MaxInt)/uint64(height)) {
		d.unmapStagingLocked(tex)
		d.recordFault(fmt.Errorf("d3d11native: Map(staging READ) invalid RowPitch %d for rowBytes=%d height=%d",
			mapped.RowPitch, minRowBytes, height))
		return d3d11MappedSubresource{}, false
	}
	return mapped, true
}

func (d *Device) collapseReadbackOpsLocked(dst *bufferRes) error {
	if dst.cpuBacking == nil {
		dst.cpuBacking = make([]byte, dst.size)
	}
	for i := range dst.readbackOps {
		op := &dst.readbackOps[i]
		mapped, ok := d.mapStagingReadLocked(op.stagingTex, op.meta.rowBytes, op.meta.height)
		if !ok {
			return d.Fault()
		}
		srcBytes := unsafe.Slice((*byte)(foreignPtr(mapped.PData)), int(uint64(mapped.RowPitch)*uint64(op.meta.height)))
		overlayStagingToBuffer(dst.cpuBacking, srcBytes, mapped.RowPitch, op.meta, 0)
		d.unmapStagingLocked(op.stagingTex)
	}
	for i := range dst.readbackOps {
		d.deferReleaseCOMLocked(dst.readbackOps[i].stagingTex, dst.readbackOps[i].submitSeq)
		dst.readbackOps[i] = readbackOp{}
	}
	dst.readbackOps = dst.readbackOps[:0]
	return nil
}

func (d *Device) mapReadStagingLocked(buf *bufferRes, offset, size uint64, done func([]byte, error), finishNode func()) {
	// DE-1: direct borrow only for a single uncollapsed op with zero unzeroed trailing row padding.
	if len(buf.cpuBacking) == 0 && len(buf.readbackOps) == 1 {
		op := &buf.readbackOps[0]
		stagingTex := op.stagingTex
		meta := op.meta
		mapped, ok := d.mapStagingReadLocked(stagingTex, meta.rowBytes, meta.height)
		if !ok {
			err := d.Fault()
			d.mu.Unlock()
			finishNode()
			done(nil, err)
			return
		}
		pitch := uint64(mapped.RowPitch)
		height := uint64(meta.height)
		rangeOK := offset <= math.MaxUint64-size && offset+size <= pitch*height
		directOK := rangeOK && meta.dstOffset == 0 &&
			((meta.height == 1 && offset+size <= uint64(meta.rowBytes)) ||
				(mapped.RowPitch == meta.dstBytesPerRow && meta.dstBytesPerRow == meta.rowBytes))
		if directOK {
			base := unsafe.Slice((*byte)(foreignPtr(mapped.PData)), int(offset+size))
			slice := base[offset : offset+size]
			d.mu.Unlock()
			defer func() {
				d.mu.Lock()
				d.unmapStagingLocked(stagingTex)
				d.mu.Unlock()
				finishNode()
			}()
			done(slice, nil)
			return
		}
		dst, usingScratch := d.acquireReadbackDstLocked(size)
		clear(dst)
		srcBytes := unsafe.Slice((*byte)(foreignPtr(mapped.PData)), int(pitch*height))
		overlayStagingToBuffer(dst, srcBytes, mapped.RowPitch, meta, offset)
		d.unmapStagingLocked(stagingTex)
		d.mu.Unlock()
		defer d.releaseReadbackDstAndFinish(dst, usingScratch, finishNode)
		done(dst, nil)
		return
	}

	dst, usingScratch := d.acquireReadbackDstLocked(size)
	if len(buf.cpuBacking) > 0 {
		copy(dst, buf.cpuBacking[offset:offset+size])
	} else {
		clear(dst)
	}
	for i := range buf.readbackOps {
		op := &buf.readbackOps[i]
		mapped, ok := d.mapStagingReadLocked(op.stagingTex, op.meta.rowBytes, op.meta.height)
		if !ok {
			err := d.Fault()
			if usingScratch {
				d.readbackScratchInUse = false
			}
			d.mu.Unlock()
			finishNode()
			done(nil, err)
			return
		}
		srcBytes := unsafe.Slice((*byte)(foreignPtr(mapped.PData)), int(uint64(mapped.RowPitch)*uint64(op.meta.height)))
		overlayStagingToBuffer(dst, srcBytes, mapped.RowPitch, op.meta, offset)
		d.unmapStagingLocked(op.stagingTex)
	}
	d.mu.Unlock()
	defer d.releaseReadbackDstAndFinish(dst, usingScratch, finishNode)
	done(dst, nil)
}

func (d *Device) acquireReadbackDstLocked(size uint64) (dst []byte, usingScratch bool) {
	if !d.readbackScratchInUse {
		d.readbackScratchInUse = true
		if uint64(cap(d.readbackScratch)) < size {
			d.readbackScratch = make([]byte, size)
		} else {
			d.readbackScratch = d.readbackScratch[:size]
		}
		return d.readbackScratch, true
	}
	return make([]byte, size), false
}

func (d *Device) releaseReadbackDstAndFinish(_ []byte, usingScratch bool, finishNode func()) {
	if usingScratch {
		d.mu.Lock()
		d.readbackScratchInUse = false
		d.mu.Unlock()
	}
	finishNode()
}

func (d *Device) unmapStagingLocked(tex uintptr) {
	if d.hooks != nil && d.hooks.unmapResource != nil {
		d.hooks.unmapResource(d.d3dCtx, tex, 0)
		return
	}
	ctxUnmap(d.d3dCtx, tex, 0)
}

func overlayStagingToBuffer(dst, src []byte, stagingRowPitch uint32, meta stagingMeta, offset uint64) {
	dstBPR := uint64(meta.dstBytesPerRow)
	rowLen := uint64(meta.rowBytes)
	end := offset + uint64(len(dst))
	for y := range uint64(meta.height) {
		rowStart := meta.dstOffset + y*dstBPR
		rowEnd := rowStart + rowLen
		lo := max(rowStart, offset)
		hi := min(rowEnd, end)
		if lo >= hi {
			continue
		}
		srcBase := y*uint64(stagingRowPitch) + (lo - rowStart)
		n := hi - lo
		copy(dst[lo-offset:lo-offset+n], src[srcBase:srcBase+n])
	}
}

func (d *Device) unlinkMappedReadLocked(target *mappedReadNode) {
	prev := &d.reading
	for cur := *prev; cur != nil; cur = cur.next {
		if cur == target {
			*prev = cur.next
			cur.next = nil
			return
		}
		prev = &cur.next
	}
}

// Keep runtime.LockOSThread referenced only where callers enforce single-thread affinity.
var _ = runtime.LockOSThread
