//go:build windows && (amd64 || arm64)

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	d3d11UsageDefault          uint32 = 0
	d3d11UsageStaging          uint32 = 3
	d3d11BindVertexBuf         uint32 = 0x1
	d3d11BindConstantBuf       uint32 = 0x4
	d3d11BindShaderRes         uint32 = 0x8
	d3d11BindRenderTarget      uint32 = 0x20
	d3d11CPUAccessRead         uint32 = 0x20000
	d3d11MapRead               uint32 = 1
	d3d11InputPerInstance      uint32 = 1
	d3d11TopoTriangleList      uint32 = 4
	d3dCompileOptLevel3        uint32 = 0x8000
	d3dStripFlagsMask          uint32 = 0xB // DEBUG | REFLECTION | PRIVATE
	d3d11FilterLinear          uint32 = 0x15
	d3d11TexAddressClamp       uint32 = 3
	d3d11ComparisonNever       uint32 = 1
	d3d11ComparisonAlways      uint32 = 8
	d3d11FillSolid             uint32 = 3
	d3d11CullNone              uint32 = 1
	d3d11BlendOne              uint32 = 2
	d3d11BlendSrcAlpha         uint32 = 5
	d3d11BlendInvSrcAlpha      uint32 = 6
	d3d11BlendOpAdd            uint32 = 1
	d3d11StencilOpKeep         uint32 = 1
	d3d11SRVDimTexture2D       uint32 = 4
	d3d11RTVDimTexture2D       uint32 = 4
	dxgiErrorNotFound          uint32 = 0x887A0002
	eventModifyStateAndSync    uint32 = windows.EVENT_MODIFY_STATE | windows.SYNCHRONIZE
)

var (
	semanticTexCoord = [...]byte{'T', 'E', 'X', 'C', 'O', 'O', 'R', 'D', 0}
	entryMainC       = [...]byte{'m', 'a', 'i', 'n', 0}
	targetVSSM50     = [...]byte{'v', 's', '_', '5', '_', '0', 0}
	targetPSSM50     = [...]byte{'p', 's', '_', '5', '_', '0', 0}
	clearColorZero   = [4]float32{0, 0, 0, 0}
	blendFactorZero  = [4]float32{0, 0, 0, 0}
	nullTwoSRVs      = [2]uintptr{0, 0}
)

type winSpikeAPI struct {
	rt *probeRuntime
}

type winDevice struct {
	rt  *probeRuntime
	dev uintptr
	ctx uintptr
}

type winContext struct {
	rt  *probeRuntime
	ctx uintptr
}

func runPlatformSpike(requireDComp bool) (*SpikeReport, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	manifest, sources, err := loadEmbeddedHLSLManifest()
	if err != nil {
		return nil, err
	}
	api := &winSpikeAPI{rt: newProbeRuntime()}
	return runD3D11Stage0Spike(api, manifest.Modules, sources, requireDComp)
}

func hrErr(op string, hr uint32) error {
	return fmt.Errorf("%s failed: %w (%#x)", op, syscall.Errno(hr), hr)
}

func checkHRAndPtr(op string, hr uint32, obj uintptr) error {
	if int32(hr) < 0 {
		return hrErr(op, hr)
	}
	if obj == 0 {
		return fmt.Errorf("%s returned non-negative HRESULT (%#x) with NULL handle", op, hr)
	}
	return nil
}

func (a *winSpikeAPI) createDXGIFactory2() (uintptr, error) {
	if err := procCreateDXGIFactory2.Find(); err != nil {
		return 0, err
	}
	var factory uintptr
	r, _, _ := procCreateDXGIFactory2.Call(0, uintptr(unsafe.Pointer(&iidIDXGIFactory2)), uintptr(unsafe.Pointer(&factory)))
	if int32(r) < 0 {
		return 0, hrErr("CreateDXGIFactory2", uint32(r))
	}
	if factory == 0 {
		return 0, errors.New("CreateDXGIFactory2 returned S_OK with NULL factory")
	}
	return factory, nil
}

func (a *winSpikeAPI) enumAdapters(factory uintptr) (string, []adapterCandidate, error) {
	var factory6 uintptr
	if hr := a.rt.comQueryInterface(factory, &iidIDXGIFactory6, &factory6); int32(hr) >= 0 && factory6 != 0 {
		defer a.rt.comRelease(factory6)
		cands, err := a.enumWithFactory6(factory6)
		if err != nil {
			return "", nil, err
		}
		return "factory6_gpu_preference", cands, nil
	}
	cands, err := a.enumWithFactory1(factory)
	if err != nil {
		return "", nil, err
	}
	return "factory1_enum_adapters1", cands, nil
}

func (a *winSpikeAPI) enumWithFactory6(factory6 uintptr) ([]adapterCandidate, error) {
	var out []adapterCandidate
	for idx := uint32(0); ; idx++ {
		var adapter1 uintptr
		hr := a.rt.factory6EnumAdapterByGpuPreference(factory6, idx, dxgiGPUPreferenceMinPwr, &iidIDXGIAdapter1, &adapter1)
		if hr == dxgiErrorNotFound {
			break
		}
		if err := checkHRAndPtr("EnumAdapterByGpuPreference", hr, adapter1); err != nil {
			for _, c := range out {
				a.rt.comRelease(c.handle)
			}
			return nil, err
		}
		cand, err := a.readAdapterDesc(adapter1)
		if err != nil {
			a.rt.comRelease(adapter1)
			for _, c := range out {
				a.rt.comRelease(c.handle)
			}
			return nil, err
		}
		out = append(out, cand)
	}
	return out, nil
}

func (a *winSpikeAPI) enumWithFactory1(factory uintptr) ([]adapterCandidate, error) {
	var out []adapterCandidate
	for idx := uint32(0); ; idx++ {
		var adapter1 uintptr
		hr := a.rt.factory1EnumAdapters1(factory, idx, &adapter1)
		if hr == dxgiErrorNotFound {
			break
		}
		if err := checkHRAndPtr("EnumAdapters1", hr, adapter1); err != nil {
			for _, c := range out {
				a.rt.comRelease(c.handle)
			}
			return nil, err
		}
		cand, err := a.readAdapterDesc(adapter1)
		if err != nil {
			a.rt.comRelease(adapter1)
			for _, c := range out {
				a.rt.comRelease(c.handle)
			}
			return nil, err
		}
		out = append(out, cand)
	}
	return out, nil
}

func (a *winSpikeAPI) readAdapterDesc(adapter1 uintptr) (adapterCandidate, error) {
	var desc dxgiAdapterDesc1
	if hr := a.rt.adapter1GetDesc1(adapter1, &desc); int32(hr) < 0 {
		return adapterCandidate{}, hrErr("GetDesc1", hr)
	}
	return adapterCandidate{
		handle:      adapter1,
		description: windows.UTF16ToString(desc.Description[:]),
		vendorID:    desc.VendorID,
		deviceID:    desc.DeviceID,
		luidLow:     desc.AdapterLuid.LowPart,
		luidHigh:    desc.AdapterLuid.HighPart,
		flags:       desc.Flags,
	}, nil
}

func (a *winSpikeAPI) enumWarpAdapter(factory uintptr) (adapterCandidate, error) {
	var factory4 uintptr
	if hr := a.rt.comQueryInterface(factory, &iidIDXGIFactory4, &factory4); int32(hr) < 0 || factory4 == 0 {
		return adapterCandidate{}, hrErr("QI(IDXGIFactory4)", hr)
	}
	defer a.rt.comRelease(factory4)
	var adapter1 uintptr
	if err := checkHRAndPtr("EnumWarpAdapter", a.rt.factory4EnumWarpAdapter(factory4, &iidIDXGIAdapter1, &adapter1), adapter1); err != nil {
		return adapterCandidate{}, err
	}
	cand, err := a.readAdapterDesc(adapter1)
	if err != nil {
		a.rt.comRelease(adapter1)
		return adapterCandidate{}, err
	}
	return cand, nil
}

func (a *winSpikeAPI) releaseAdapter(adapter uintptr) { a.rt.comRelease(adapter) }
func (a *winSpikeAPI) releaseFactory(factory uintptr) { a.rt.comRelease(factory) }
func (a *winSpikeAPI) releaseCOM(obj uintptr)         { a.rt.comRelease(obj) }

func (a *winSpikeAPI) createDevice(adapter uintptr, driverType, flags uint32) (d3d11DeviceHandle, error) {
	if err := procD3D11CreateDevice.Find(); err != nil {
		return nil, err
	}
	levels := [2]uint32{0xB100, d3dFeatureLevel110}
	var dev, ctx uintptr
	var gotLevel uint32
	r, _, _ := procD3D11CreateDevice.Call(
		adapter,
		uintptr(driverType),
		0,
		uintptr(flags),
		uintptr(unsafe.Pointer(&levels[0])),
		uintptr(len(levels)),
		uintptr(d3d11SDKVersion),
		uintptr(unsafe.Pointer(&dev)),
		uintptr(unsafe.Pointer(&gotLevel)),
		uintptr(unsafe.Pointer(&ctx)),
	)
	if int32(r) < 0 {
		return nil, hrErr("D3D11CreateDevice", uint32(r))
	}
	if dev == 0 || ctx == 0 {
		a.rt.comRelease(ctx)
		a.rt.comRelease(dev)
		return nil, errors.New("D3D11CreateDevice returned non-negative HRESULT with NULL device or context")
	}
	return &winDevice{rt: a.rt, dev: dev, ctx: ctx}, nil
}

func (a *winSpikeAPI) createContext(dev d3d11DeviceHandle) (d3d11ContextHandle, error) {
	ctx, err := dev.getImmediateContext()
	if err != nil {
		return nil, err
	}
	return &winContext{rt: a.rt, ctx: ctx}, nil
}

func (a *winSpikeAPI) createEvent() (uintptr, error) {
	h, err := windows.CreateEventEx(nil, nil, 0, eventModifyStateAndSync)
	if err != nil {
		return 0, err
	}
	return uintptr(h), nil
}

func (a *winSpikeAPI) closeHandle(h uintptr) {
	if h != 0 {
		_ = windows.CloseHandle(windows.Handle(h))
	}
}

func (a *winSpikeAPI) fenceSetEvent(fence uintptr, val uint64, ev uintptr) error {
	if hr := a.rt.fenceSetEventOnCompletion(fence, val, ev); int32(hr) < 0 {
		return hrErr("SetEventOnCompletion", hr)
	}
	return nil
}

func (a *winSpikeAPI) waitForEvent(ev uintptr, timeoutMS uint32) (uint32, error) {
	return windows.WaitForSingleObject(windows.Handle(ev), timeoutMS)
}

func (a *winSpikeAPI) fenceCompletedValue(fence uintptr) uint64 {
	return a.rt.fenceGetCompletedValue(fence)
}

func (a *winSpikeAPI) dcompCreateV1() (uintptr, uint32) {
	if err := procDCompositionCreateDev.Find(); err != nil {
		return 0, hrNoInterface
	}
	var dev uintptr
	r, _, _ := procDCompositionCreateDev.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDevice)), uintptr(unsafe.Pointer(&dev)))
	return dev, uint32(r)
}

func (a *winSpikeAPI) dcompCreateV2Desktop() (uintptr, uint32) {
	if err := procDCompositionCreateDev2.Find(); err != nil {
		return 0, hrNoInterface
	}
	var dev uintptr
	r, _, _ := procDCompositionCreateDev2.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDesktopDevice)), uintptr(unsafe.Pointer(&dev)))
	return dev, uint32(r)
}

func (a *winSpikeAPI) dcompTestV1(dev uintptr) error {
	var visual uintptr
	if hr := a.rt.dcompV1CreateVisual(dev, &visual); int32(hr) < 0 {
		return hrErr("IDCompositionDevice.CreateVisual", hr)
	}
	if visual == 0 {
		return errors.New("IDCompositionDevice.CreateVisual returned non-negative HRESULT with NULL visual")
	}
	defer a.rt.comRelease(visual)
	if hr := a.rt.dcompV1Commit(dev); int32(hr) < 0 {
		return hrErr("IDCompositionDevice.Commit", hr)
	}
	return nil
}

func (a *winSpikeAPI) dcompTestV2Desktop(dev uintptr) error {
	var visual uintptr
	if hr := a.rt.dcompV2DesktopCreateVisual(dev, &visual); int32(hr) < 0 {
		return hrErr("IDCompositionDesktopDevice.CreateVisual", hr)
	}
	if visual == 0 {
		return errors.New("IDCompositionDesktopDevice.CreateVisual returned non-negative HRESULT with NULL visual")
	}
	defer a.rt.comRelease(visual)
	if hr := a.rt.dcompV2DesktopCommit(dev); int32(hr) < 0 {
		return hrErr("IDCompositionDesktopDevice.Commit", hr)
	}
	return nil
}

func (a *winSpikeAPI) currentSessionID() (uint32, error) {
	var sid uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sid); err != nil {
		return 0, err
	}
	return sid, nil
}

func (a *winSpikeAPI) compilerInfo() (d3d11CompilerInfo, error) {
	if err := d3dcompilerDLL.Load(); err != nil {
		return d3d11CompilerInfo{}, err
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetModuleFileName(windows.Handle(d3dcompilerDLL.Handle()), &buf[0], uint32(len(buf)))
		if err != nil {
			return d3d11CompilerInfo{}, err
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, len(buf)*2)
	}
	modPath := windows.UTF16ToString(buf)
	ver, err := readFileVersionString(modPath)
	if err != nil {
		return d3d11CompilerInfo{}, err
	}
	absPath, err := filepath.Abs(modPath)
	if err != nil {
		return d3d11CompilerInfo{}, err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(absPath)), filepath.Base(absPath))
	if err != nil {
		return d3d11CompilerInfo{}, err
	}
	sum := sha256.Sum256(raw)
	return d3d11CompilerInfo{
		path:    modPath,
		version: ver,
		sha256:  hex.EncodeToString(sum[:]),
	}, nil
}

func readFileVersionString(path string) (string, error) {
	var handle windows.Handle
	sz, err := windows.GetFileVersionInfoSize(path, &handle)
	if err != nil || sz == 0 {
		return "", fmt.Errorf("GetFileVersionInfoSize(%s): %w", path, err)
	}
	data := make([]byte, sz)
	if err := windows.GetFileVersionInfo(path, uint32(handle), sz, unsafe.Pointer(&data[0])); err != nil {
		return "", fmt.Errorf("GetFileVersionInfo(%s): %w", path, err)
	}
	var infoPtr *windows.VS_FIXEDFILEINFO
	var infoLen uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&data[0]), `\`, unsafe.Pointer(&infoPtr), &infoLen); err != nil {
		return "", fmt.Errorf("VerQueryValue(%s): %w", path, err)
	}
	if infoPtr == nil || infoLen < uint32(unsafe.Sizeof(windows.VS_FIXEDFILEINFO{})) {
		return "", fmt.Errorf("VerQueryValue(%s): invalid VS_FIXEDFILEINFO length %d", path, infoLen)
	}
	ms := infoPtr.FileVersionMS
	ls := infoPtr.FileVersionLS
	return fmt.Sprintf("%d.%d.%d.%d", ms>>16, ms&0xFFFF, ls>>16, ls&0xFFFF), nil
}

func (a *winSpikeAPI) compileAndStripDXBC(stage, entry, hlsl string) ([]byte, error) {
	if err := procD3DCompile.Find(); err != nil {
		return nil, err
	}
	if err := procD3DStripShader.Find(); err != nil {
		return nil, err
	}
	src := []byte(hlsl)
	if len(src) == 0 {
		return nil, fmt.Errorf("empty HLSL source for %s:%s", stage, entry)
	}
	target := &targetVSSM50[0]
	if stage == stageFragment {
		target = &targetPSSM50[0]
	}
	var codeBlob, errBlob uintptr
	r, _, _ := procD3DCompile.Call(
		uintptr(unsafe.Pointer(&src[0])),
		uintptr(len(src)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&entryMainC[0])),
		uintptr(unsafe.Pointer(target)),
		uintptr(d3dCompileOptLevel3),
		0,
		uintptr(unsafe.Pointer(&codeBlob)),
		uintptr(unsafe.Pointer(&errBlob)),
	)
	if errBlob != 0 {
		defer a.rt.comRelease(errBlob)
	}
	if int32(r) < 0 {
		msg := ""
		if errBlob != 0 {
			ptr := a.rt.blobGetBufferPointer(errBlob)
			sz := a.rt.blobGetBufferSize(errBlob)
			if ptr != 0 && sz > 0 {
				msg = string(unsafe.Slice((*byte)(foreignPtr(ptr)), int(sz)))
			}
		}
		return nil, fmt.Errorf("D3DCompile(%s:%s): %w (%#x): %s", stage, entry, syscall.Errno(uint32(r)), uint32(r), msg)
	}
	if codeBlob == 0 {
		return nil, errors.New("D3DCompile returned non-negative HRESULT with NULL blob")
	}
	defer a.rt.comRelease(codeBlob)

	codePtr := a.rt.blobGetBufferPointer(codeBlob)
	codeLen := a.rt.blobGetBufferSize(codeBlob)
	if codePtr == 0 || codeLen == 0 {
		return nil, errors.New("D3DCompile returned empty code blob")
	}
	var strippedBlob uintptr
	sr, _, _ := procD3DStripShader.Call(codePtr, codeLen, uintptr(d3dStripFlagsMask), uintptr(unsafe.Pointer(&strippedBlob)))
	if int32(sr) < 0 {
		return nil, hrErr("D3DStripShader("+stage+":"+entry+")", uint32(sr))
	}
	if strippedBlob == 0 {
		return nil, errors.New("D3DStripShader returned non-negative HRESULT with NULL blob")
	}
	defer a.rt.comRelease(strippedBlob)

	stripPtr := a.rt.blobGetBufferPointer(strippedBlob)
	stripLen := a.rt.blobGetBufferSize(strippedBlob)
	if stripPtr == 0 || stripLen == 0 {
		return nil, errors.New("D3DStripShader returned empty stripped blob")
	}
	out := make([]byte, int(stripLen))
	copy(out, unsafe.Slice((*byte)(foreignPtr(stripPtr)), int(stripLen)))
	return out, nil
}

func (a *winSpikeAPI) snapshotSlotHits() map[string]int {
	return a.rt.snapshotSlotHits()
}

func (d *winDevice) getImmediateContext() (uintptr, error) {
	var ctx uintptr
	d.rt.devGetImmediateContext(d.dev, &ctx)
	if ctx == 0 {
		return 0, errors.New("GetImmediateContext returned NULL")
	}
	return ctx, nil
}

func (d *winDevice) getFeatureLevel() uint32 {
	return d.rt.devGetFeatureLevel(d.dev)
}

func (d *winDevice) getDeviceRemovedReason() uint32 {
	return d.rt.devGetDeviceRemovedReason(d.dev)
}

func (d *winDevice) queryInterfaceDevice4() (uintptr, error) {
	var out uintptr
	if err := checkHRAndPtr("QI(ID3D11Device4)", d.rt.comQueryInterface(d.dev, &iidID3D11Device4, &out), out); err != nil {
		return 0, err
	}
	return out, nil
}

func (d *winDevice) queryInterfaceDevice5() (uintptr, error) {
	var out uintptr
	if err := checkHRAndPtr("QI(ID3D11Device5)", d.rt.comQueryInterface(d.dev, &iidID3D11Device5, &out), out); err != nil {
		return 0, err
	}
	return out, nil
}

func (d *winDevice) queryAdapterDesc1() (adapterCandidate, error) {
	var dxgiDev uintptr
	if err := checkHRAndPtr("QI(IDXGIDevice)", d.rt.comQueryInterface(d.dev, &iidIDXGIDevice, &dxgiDev), dxgiDev); err != nil {
		return adapterCandidate{}, err
	}
	defer d.rt.comRelease(dxgiDev)

	var adapter uintptr
	if err := checkHRAndPtr("IDXGIDevice.GetAdapter", d.rt.dxgiDeviceGetAdapter(dxgiDev, &adapter), adapter); err != nil {
		return adapterCandidate{}, err
	}
	defer d.rt.comRelease(adapter)

	var adapter1 uintptr
	if err := checkHRAndPtr("QI(IDXGIAdapter1)", d.rt.comQueryInterface(adapter, &iidIDXGIAdapter1, &adapter1), adapter1); err != nil {
		return adapterCandidate{}, err
	}
	defer d.rt.comRelease(adapter1)

	var desc dxgiAdapterDesc1
	if hr := d.rt.adapter1GetDesc1(adapter1, &desc); int32(hr) < 0 {
		return adapterCandidate{}, hrErr("IDXGIAdapter1.GetDesc1", hr)
	}
	return adapterCandidate{
		description: windows.UTF16ToString(desc.Description[:]),
		vendorID:    desc.VendorID,
		deviceID:    desc.DeviceID,
		luidLow:     desc.AdapterLuid.LowPart,
		luidHigh:    desc.AdapterLuid.HighPart,
		flags:       desc.Flags,
	}, nil
}

func (d *winDevice) checkOptions() (d3d11OptionsResult, error) {
	var data d3d11FeatureDataOptions
	hr := d.rt.devCheckFeatureSupport(d.dev, d3d11FeatureOptions, unsafe.Pointer(&data), uint32(unsafe.Sizeof(data)))
	if int32(hr) < 0 {
		return d3d11OptionsResult{}, hrErr("CheckFeatureSupport(D3D11_OPTIONS)", hr)
	}
	return d3d11OptionsResult{
		constantBufferPartialUpdate: data.ConstantBufferPartialUpdate != 0,
		constantBufferOffsetting:    data.ConstantBufferOffsetting != 0,
	}, nil
}

func (d *winDevice) checkFormatSupport(format uint32) (uint32, uint32) {
	var support uint32
	hr := d.rt.devCheckFormatSupport(d.dev, format, &support)
	return support, hr
}

func (d *winDevice) createFence(initial uint64) (uintptr, error) {
	var dev5 uintptr
	if err := checkHRAndPtr("QI(ID3D11Device5)", d.rt.comQueryInterface(d.dev, &iidID3D11Device5, &dev5), dev5); err != nil {
		return 0, err
	}
	defer d.rt.comRelease(dev5)

	var fence uintptr
	if err := checkHRAndPtr("CreateFence", d.rt.dev5CreateFence(dev5, initial, 0, &iidID3D11Fence, &fence), fence); err != nil {
		return 0, err
	}
	return fence, nil
}

func (d *winDevice) registerDeviceRemovedEvent(dev4, ev uintptr) (uint32, error) {
	var cookie uint32
	if hr := d.rt.dev4RegisterDeviceRemovedEvent(dev4, ev, &cookie); int32(hr) < 0 {
		return 0, hrErr("RegisterDeviceRemovedEvent", hr)
	}
	return cookie, nil
}

func (d *winDevice) unregisterDeviceRemoved(dev4 uintptr, cookie uint32) {
	d.rt.dev4UnregisterDeviceRemoved(dev4, cookie)
}

func (d *winDevice) drawPipeline(spec pipelineDrawSpec, vsDXBC, psDXBC []byte) (d3d11DrawResult, error) {
	res, err := d.drawPipelineInner(spec, vsDXBC, psDXBC)
	return res, err
}

func (d *winDevice) drawPipelineInner(spec pipelineDrawSpec, vsDXBC, psDXBC []byte) (d3d11DrawResult, error) {
	var vs, ps, il uintptr
	if hr := d.rt.devCreateVertexShader(d.dev, unsafe.Pointer(&vsDXBC[0]), uintptr(len(vsDXBC)), 0, &vs); int32(hr) < 0 {
		return d3d11DrawResult{}, hrErr("CreateVertexShader", hr)
	}
	defer d.rt.comRelease(vs)
	if hr := d.rt.devCreatePixelShader(d.dev, unsafe.Pointer(&psDXBC[0]), uintptr(len(psDXBC)), 0, &ps); int32(hr) < 0 {
		return d3d11DrawResult{}, hrErr("CreatePixelShader", hr)
	}
	defer d.rt.comRelease(ps)

	elems := make([]d3d11InputElementDesc, spec.attrCount)
	for i := range elems {
		elems[i] = d3d11InputElementDesc{
			SemanticName:         &semanticTexCoord[0],
			SemanticIndex:        uint32(i),
			Format:               dxgiFormatR32G32B32A32Float,
			InputSlot:            0,
			AlignedByteOffset:    uint32(i * 16),
			InputSlotClass:       d3d11InputPerInstance,
			InstanceDataStepRate: 1,
		}
	}
	if hr := d.rt.devCreateInputLayout(d.dev, &elems[0], uint32(len(elems)), unsafe.Pointer(&vsDXBC[0]), uintptr(len(vsDXBC)), &il); int32(hr) < 0 {
		return d3d11DrawResult{}, hrErr("CreateInputLayout", hr)
	}
	defer d.rt.comRelease(il)

	states, err := d.createPipelineStates(spec.premul)
	if err != nil {
		return d3d11DrawResult{}, err
	}
	defer states.release(d.rt)

	vb, cb, err := d.createAndUploadBuffers(spec.instanceData)
	if err != nil {
		return d3d11DrawResult{}, err
	}
	// Register defers in creation order so LIFO releases cb before vb.
	defer d.rt.comRelease(vb)
	defer d.rt.comRelease(cb)

	rtTex, rtv, staging, err := d.createTargets(spec.rtFormat)
	if err != nil {
		return d3d11DrawResult{}, err
	}
	// Register defers in creation order so LIFO releases staging, then rtv, then rtTex.
	defer d.rt.comRelease(rtTex)
	defer d.rt.comRelease(rtv)
	defer d.rt.comRelease(staging)

	maskTex, maskSRV, err := d.createFilledTexSRV(1, 1, dxgiFormatR32G32B32A32Float, make([]byte, 16), 16)
	if err != nil {
		return d3d11DrawResult{}, err
	}
	// Register defers in creation order so LIFO releases maskSRV before maskTex.
	defer d.rt.comRelease(maskTex)
	defer d.rt.comRelease(maskSRV)

	var t0Tex, t0SRV uintptr
	if spec.t0Format != 0 {
		bpp := 4
		if spec.t0Format == dxgiFormatR8Unorm {
			bpp = 1
		}
		pixels := make([]byte, 4*4*bpp)
		for i := range pixels {
			pixels[i] = 0xFF
		}
		t0Tex, t0SRV, err = d.createFilledTexSRV(4, 4, spec.t0Format, pixels, uint32(4*bpp))
		if err != nil {
			return d3d11DrawResult{}, err
		}
		// Register defers in creation order so LIFO releases t0SRV before t0Tex.
		defer d.rt.comRelease(t0Tex)
		defer d.rt.comRelease(t0SRV)
	}

	vp := d3d11Viewport{TopLeftX: 0, TopLeftY: 0, Width: drawCanvasSize, Height: drawCanvasSize, MinDepth: 0, MaxDepth: 1}
	scissor := d3d11Rect{Left: 0, Top: 0, Right: drawCanvasSize, Bottom: drawCanvasSize}
	stride := uint32(spec.stride)
	offset := uint32(0)

	d.rt.ctxClearRenderTargetView(d.ctx, rtv, &clearColorZero)
	d.rt.ctxOMSetRenderTargets(d.ctx, 1, &rtv, 0)
	d.rt.ctxRSSetViewports(d.ctx, 1, &vp)
	d.rt.ctxRSSetScissorRects(d.ctx, 1, &scissor)
	d.rt.ctxIASetPrimitiveTopology(d.ctx, d3d11TopoTriangleList)
	d.rt.ctxIASetInputLayout(d.ctx, il)
	d.rt.ctxIASetVertexBuffers(d.ctx, 0, 1, &vb, &stride, &offset)
	d.rt.ctxVSSetShader(d.ctx, vs)
	d.rt.ctxVSSetConstantBuffers(d.ctx, 0, 1, &cb)
	d.rt.ctxPSSetShader(d.ctx, ps)
	srvs := [2]uintptr{t0SRV, maskSRV}
	d.rt.ctxPSSetShaderResources(d.ctx, 0, 2, &srvs[0])
	if spec.useSampler {
		d.rt.ctxPSSetSamplers(d.ctx, 1, 1, &states.samp)
	}
	d.rt.ctxOMSetBlendState(d.ctx, states.blend, &blendFactorZero, 0xFFFFFFFF)
	d.rt.ctxOMSetDepthStencilState(d.ctx, states.depth, 0)
	d.rt.ctxRSSetState(d.ctx, states.rast)
	d.rt.ctxDrawInstanced(d.ctx, 6, 1, 0, 0)

	// Unbind RTV and SRVs before copying.
	d.rt.ctxOMSetRenderTargets(d.ctx, 0, nil, 0)
	d.rt.ctxPSSetShaderResources(d.ctx, 0, 2, &nullTwoSRVs[0])
	if spec.useSubregion {
		box := d3d11Box{Left: 0, Top: 0, Front: 0, Right: drawCanvasSize, Bottom: drawCanvasSize, Back: 1}
		d.rt.ctxCopySubresourceRegion(d.ctx, staging, 0, 0, 0, 0, rtTex, 0, &box)
	} else {
		d.rt.ctxCopyResource(d.ctx, staging, rtTex)
	}
	d.rt.ctxFlush(d.ctx)

	var mapped d3d11MappedSubresource
	if hr := d.rt.ctxMap(d.ctx, staging, 0, d3d11MapRead, 0, &mapped); int32(hr) < 0 {
		return d3d11DrawResult{}, hrErr("Map(staging)", hr)
	}
	defer d.rt.ctxUnmap(d.ctx, staging, 0)
	if mapped.PData == 0 || mapped.RowPitch == 0 {
		return d3d11DrawResult{}, fmt.Errorf("Map(staging) returned invalid pData=%#x rowPitch=%d", mapped.PData, mapped.RowPitch)
	}

	total := drawCanvasSize * int(mapped.RowPitch)
	pixels := make([]byte, total)
	copy(pixels, unsafe.Slice((*byte)(foreignPtr(mapped.PData)), total))
	return d3d11DrawResult{pixels: pixels, rowPitch: mapped.RowPitch}, nil
}

type pipelineStates struct {
	blend uintptr
	rast  uintptr
	depth uintptr
	samp  uintptr
}

func (s pipelineStates) release(rt *probeRuntime) {
	rt.comRelease(s.samp)
	rt.comRelease(s.depth)
	rt.comRelease(s.rast)
	rt.comRelease(s.blend)
}

func (d *winDevice) createPipelineStates(premul bool) (pipelineStates, error) {
	var s pipelineStates
	srcBlend := d3d11BlendSrcAlpha
	if premul {
		srcBlend = d3d11BlendOne
	}
	var bd d3d11BlendDesc
	bd.RenderTarget[0] = d3d11RenderTargetBlendDesc{
		BlendEnable:           1,
		SrcBlend:              srcBlend,
		DestBlend:             d3d11BlendInvSrcAlpha,
		BlendOp:               d3d11BlendOpAdd,
		SrcBlendAlpha:         d3d11BlendOne,
		DestBlendAlpha:        d3d11BlendInvSrcAlpha,
		BlendOpAlpha:          d3d11BlendOpAdd,
		RenderTargetWriteMask: 0x0F,
	}
	if hr := d.rt.devCreateBlendState(d.dev, &bd, &s.blend); int32(hr) < 0 {
		return pipelineStates{}, hrErr("CreateBlendState", hr)
	}
	rd := d3d11RasterizerDesc{
		FillMode:        d3d11FillSolid,
		CullMode:        d3d11CullNone,
		DepthClipEnable: 1,
		ScissorEnable:   1,
	}
	if hr := d.rt.devCreateRasterizerState(d.dev, &rd, &s.rast); int32(hr) < 0 {
		s.release(d.rt)
		return pipelineStates{}, hrErr("CreateRasterizerState", hr)
	}
	op := d3d11DepthStencilOpDesc{
		StencilFailOp:      d3d11StencilOpKeep,
		StencilDepthFailOp: d3d11StencilOpKeep,
		StencilPassOp:      d3d11StencilOpKeep,
		StencilFunc:        d3d11ComparisonAlways,
	}
	dd := d3d11DepthStencilDesc{
		DepthEnable:      0,
		DepthFunc:        d3d11ComparisonAlways,
		StencilReadMask:  0xFF,
		StencilWriteMask: 0xFF,
		FrontFace:        op,
		BackFace:         op,
	}
	if hr := d.rt.devCreateDepthStencilState(d.dev, &dd, &s.depth); int32(hr) < 0 {
		s.release(d.rt)
		return pipelineStates{}, hrErr("CreateDepthStencilState", hr)
	}
	sd := d3d11SamplerDesc{
		Filter:         d3d11FilterLinear,
		AddressU:       d3d11TexAddressClamp,
		AddressV:       d3d11TexAddressClamp,
		AddressW:       d3d11TexAddressClamp,
		MaxAnisotropy:  1,
		ComparisonFunc: d3d11ComparisonNever,
		MaxLOD:         math.MaxFloat32,
	}
	if hr := d.rt.devCreateSamplerState(d.dev, &sd, &s.samp); int32(hr) < 0 {
		s.release(d.rt)
		return pipelineStates{}, hrErr("CreateSamplerState", hr)
	}
	return s, nil
}

func (d *winDevice) createAndUploadBuffers(instanceData []byte) (vb, cb uintptr, err error) {
	vbDesc := d3d11BufferDesc{
		ByteWidth: uint32(len(instanceData)),
		Usage:     d3d11UsageDefault,
		BindFlags: d3d11BindVertexBuf,
	}
	if hr := d.rt.devCreateBuffer(d.dev, &vbDesc, nil, &vb); int32(hr) < 0 {
		return 0, 0, hrErr("CreateBuffer(VB)", hr)
	}
	d.rt.ctxUpdateSubresource(d.ctx, vb, 0, nil, unsafe.Pointer(&instanceData[0]), uint32(len(instanceData)), 0)

	vpData := floatsToBytes(drawCanvasSize, drawCanvasSize, 0, 0)
	cbDesc := d3d11BufferDesc{
		ByteWidth: uint32(len(vpData)),
		Usage:     d3d11UsageDefault,
		BindFlags: d3d11BindConstantBuf,
	}
	if hr := d.rt.devCreateBuffer(d.dev, &cbDesc, nil, &cb); int32(hr) < 0 {
		d.rt.comRelease(vb)
		return 0, 0, hrErr("CreateBuffer(CB)", hr)
	}
	d.rt.ctxUpdateSubresource(d.ctx, cb, 0, nil, unsafe.Pointer(&vpData[0]), uint32(len(vpData)), 0)
	return vb, cb, nil
}

func (d *winDevice) createTargets(rtFormat uint32) (rtTex, rtv, staging uintptr, err error) {
	rtDesc := d3d11Texture2DDesc{
		Width:      drawCanvasSize,
		Height:     drawCanvasSize,
		MipLevels:  1,
		ArraySize:  1,
		Format:     rtFormat,
		SampleDesc: dxgiSampleDesc{Count: 1},
		Usage:      d3d11UsageDefault,
		BindFlags:  d3d11BindRenderTarget,
	}
	if hr := d.rt.devCreateTexture2D(d.dev, &rtDesc, nil, &rtTex); int32(hr) < 0 {
		return 0, 0, 0, hrErr("CreateTexture2D(RT)", hr)
	}
	rtvDesc := d3d11RenderTargetViewDesc{Format: rtFormat, ViewDimension: d3d11RTVDimTexture2D}
	if hr := d.rt.devCreateRTV(d.dev, rtTex, &rtvDesc, &rtv); int32(hr) < 0 {
		d.rt.comRelease(rtTex)
		return 0, 0, 0, hrErr("CreateRenderTargetView", hr)
	}
	stDesc := d3d11Texture2DDesc{
		Width:          drawCanvasSize,
		Height:         drawCanvasSize,
		MipLevels:      1,
		ArraySize:      1,
		Format:         rtFormat,
		SampleDesc:     dxgiSampleDesc{Count: 1},
		Usage:          d3d11UsageStaging,
		CPUAccessFlags: d3d11CPUAccessRead,
	}
	if hr := d.rt.devCreateTexture2D(d.dev, &stDesc, nil, &staging); int32(hr) < 0 {
		d.rt.comRelease(rtv)
		d.rt.comRelease(rtTex)
		return 0, 0, 0, hrErr("CreateTexture2D(staging)", hr)
	}
	return rtTex, rtv, staging, nil
}

func (d *winDevice) createFilledTexSRV(w, h, format uint32, pixels []byte, rowPitch uint32) (tex, srv uintptr, err error) {
	desc := d3d11Texture2DDesc{
		Width:      w,
		Height:     h,
		MipLevels:  1,
		ArraySize:  1,
		Format:     format,
		SampleDesc: dxgiSampleDesc{Count: 1},
		Usage:      d3d11UsageDefault,
		BindFlags:  d3d11BindShaderRes,
	}
	if hr := d.rt.devCreateTexture2D(d.dev, &desc, nil, &tex); int32(hr) < 0 {
		return 0, 0, hrErr("CreateTexture2D(SRV)", hr)
	}
	d.rt.ctxUpdateSubresource(d.ctx, tex, 0, nil, unsafe.Pointer(&pixels[0]), rowPitch, 0)
	srvDesc := d3d11ShaderResourceViewDesc{Format: format, ViewDimension: d3d11SRVDimTexture2D, MipLevels: 1}
	if hr := d.rt.devCreateSRV(d.dev, tex, &srvDesc, &srv); int32(hr) < 0 {
		d.rt.comRelease(tex)
		return 0, 0, hrErr("CreateShaderResourceView", hr)
	}
	return tex, srv, nil
}

func (d *winDevice) release() {
	d.rt.comRelease(d.ctx)
	d.ctx = 0
	d.rt.comRelease(d.dev)
	d.dev = 0
}

func (c *winContext) queryInterfaceContext4() (uintptr, error) {
	var out uintptr
	if err := checkHRAndPtr("QI(ID3D11DeviceContext4)", c.rt.comQueryInterface(c.ctx, &iidID3D11DeviceContext4, &out), out); err != nil {
		return 0, err
	}
	return out, nil
}

func (c *winContext) signal(ctx4, fence uintptr, val uint64) error {
	if hr := c.rt.ctx4Signal(ctx4, fence, val); int32(hr) < 0 {
		return hrErr("ID3D11DeviceContext4.Signal", hr)
	}
	return nil
}

func (c *winContext) flush() {
	c.rt.ctxFlush(c.ctx)
}

func (c *winContext) release() {
	c.rt.comRelease(c.ctx)
	c.ctx = 0
}
