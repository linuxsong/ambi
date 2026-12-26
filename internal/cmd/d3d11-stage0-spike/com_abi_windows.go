//go:build windows && (amd64 || arm64)

package main

import (
	"maps"
	"structs"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows system DLL lazy tables (strictly limited to the 4 D3D11/DXGI/DComp/Compiler DLLs).
var (
	d3d11DLL       = windows.NewLazySystemDLL("d3d11.dll")
	dxgiDLL        = windows.NewLazySystemDLL("dxgi.dll")
	dcompDLL       = windows.NewLazySystemDLL("dcomp.dll")
	d3dcompilerDLL = windows.NewLazySystemDLL("d3dcompiler_47.dll")

	procD3D11CreateDevice       = d3d11DLL.NewProc("D3D11CreateDevice")
	procCreateDXGIFactory2      = dxgiDLL.NewProc("CreateDXGIFactory2")
	procDCompositionCreateDev   = dcompDLL.NewProc("DCompositionCreateDevice")
	procDCompositionCreateDev2  = dcompDLL.NewProc("DCompositionCreateDevice2")
	procD3DCompile              = d3dcompilerDLL.NewProc("D3DCompile")
	procD3DStripShader          = d3dcompilerDLL.NewProc("D3DStripShader")
)

var (
	iidIDXGIFactory2              = windows.GUID{Data1: 0x50c83a1c, Data2: 0xe072, Data3: 0x4c48, Data4: [8]byte{0x87, 0xb0, 0x36, 0x30, 0xfa, 0x36, 0xa6, 0xd0}}
	iidIDXGIFactory4              = windows.GUID{Data1: 0x1bc6ea02, Data2: 0xef36, Data3: 0x464f, Data4: [8]byte{0xbf, 0x0c, 0x21, 0xca, 0x39, 0xe5, 0x16, 0x8a}}
	iidIDXGIFactory6              = windows.GUID{Data1: 0xc1b6694f, Data2: 0xff09, Data3: 0x44a9, Data4: [8]byte{0xb0, 0x3c, 0x77, 0x90, 0x0a, 0x0a, 0x1d, 0x17}}
	iidIDXGIAdapter1              = windows.GUID{Data1: 0x29038f61, Data2: 0x3839, Data3: 0x4626, Data4: [8]byte{0x91, 0xfd, 0x08, 0x68, 0x79, 0x01, 0x1a, 0x05}}
	iidIDXGIDevice                = windows.GUID{Data1: 0x54ec77fa, Data2: 0x1377, Data3: 0x44e6, Data4: [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	iidID3D11Device4              = windows.GUID{Data1: 0x8992ab71, Data2: 0x02e6, Data3: 0x4b8d, Data4: [8]byte{0xba, 0x48, 0xb0, 0x56, 0xdc, 0xda, 0x42, 0xc4}}
	iidID3D11Device5              = windows.GUID{Data1: 0x8ffde202, Data2: 0xa0e7, Data3: 0x45df, Data4: [8]byte{0x9e, 0x01, 0xe8, 0x37, 0x80, 0x1b, 0x5e, 0xa0}}
	iidID3D11DeviceContext4       = windows.GUID{Data1: 0x917600da, Data2: 0xf58c, Data3: 0x4c33, Data4: [8]byte{0x98, 0xd8, 0x3e, 0x15, 0xb3, 0x90, 0xfa, 0x24}}
	iidID3D11Fence                = windows.GUID{Data1: 0xaffde9d1, Data2: 0x1df7, Data3: 0x4bb7, Data4: [8]byte{0x8a, 0x34, 0x0f, 0x46, 0x25, 0x1d, 0xab, 0x80}}
	iidIDCompositionDevice        = windows.GUID{Data1: 0xc37ea93a, Data2: 0xe7aa, Data3: 0x450d, Data4: [8]byte{0xb1, 0x6f, 0x97, 0x46, 0xcb, 0x04, 0x07, 0xf3}}
	iidIDCompositionDesktopDevice = windows.GUID{Data1: 0x5f4633fe, Data2: 0x1e08, Data3: 0x4cb8, Data4: [8]byte{0x8c, 0x75, 0xce, 0x24, 0x33, 0x3f, 0x56, 0x02}}
)

// 20 Windows SDK 64-bit host-layout structs matching d3d11_abi_oracle.c.
type winLUID struct {
	_        structs.HostLayout
	LowPart  uint32
	HighPart int32
}

type dxgiAdapterDesc1 struct {
	_                     structs.HostLayout
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuid           winLUID
	Flags                 uint32
	_pad                  uint32
}

type d3d11FeatureDataOptions struct {
	_                                      structs.HostLayout
	OutputMergerLogicOp                    int32
	UAVOnlyRenderingForcedSampleCount      int32
	DiscardAPIsSeenByDriver                int32
	FlagsForUpdateAndCopySeenByDriver      int32
	ClearView                              int32
	CopyWithOverlap                        int32
	ConstantBufferPartialUpdate            int32
	ConstantBufferOffsetting               int32
	MapNoOverwriteOnDynamicConstantBuffer  int32
	MapNoOverwriteOnDynamicBufferSRV       int32
	MultisampleRTVWithForcedSampleCountOne int32
	SAD4ShaderInstructions                 int32
	ExtendedDoublesShaderInstructions      int32
	ExtendedResourceSharing                int32
}

type dxgiSampleDesc struct {
	_       structs.HostLayout
	Count   uint32
	Quality uint32
}

type d3d11BufferDesc struct {
	_                   structs.HostLayout
	ByteWidth           uint32
	Usage               uint32
	BindFlags           uint32
	CPUAccessFlags      uint32
	MiscFlags           uint32
	StructureByteStride uint32
}

type d3d11Texture2DDesc struct {
	_              structs.HostLayout
	Width          uint32
	Height         uint32
	MipLevels      uint32
	ArraySize      uint32
	Format         uint32
	SampleDesc     dxgiSampleDesc
	Usage          uint32
	BindFlags      uint32
	CPUAccessFlags uint32
	MiscFlags      uint32
}

type d3d11SubresourceData struct {
	_                structs.HostLayout
	PSysMem          unsafe.Pointer
	SysMemPitch      uint32
	SysMemSlicePitch uint32
}

type d3d11MappedSubresource struct {
	_          structs.HostLayout
	PData      uintptr
	RowPitch   uint32
	DepthPitch uint32
}

type d3d11Box struct {
	_      structs.HostLayout
	Left   uint32
	Top    uint32
	Front  uint32
	Right  uint32
	Bottom uint32
	Back   uint32
}

type d3d11Viewport struct {
	_        structs.HostLayout
	TopLeftX float32
	TopLeftY float32
	Width    float32
	Height   float32
	MinDepth float32
	MaxDepth float32
}

type d3d11Rect struct {
	_      structs.HostLayout
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type d3d11InputElementDesc struct {
	_                    structs.HostLayout
	SemanticName         *byte
	SemanticIndex        uint32
	Format               uint32
	InputSlot            uint32
	AlignedByteOffset    uint32
	InputSlotClass       uint32
	InstanceDataStepRate uint32
}

type d3d11RenderTargetBlendDesc struct {
	_                     structs.HostLayout
	BlendEnable           int32
	SrcBlend              uint32
	DestBlend             uint32
	BlendOp               uint32
	SrcBlendAlpha         uint32
	DestBlendAlpha        uint32
	BlendOpAlpha          uint32
	RenderTargetWriteMask uint8
	_pad                  [3]byte
}

type d3d11BlendDesc struct {
	_                      structs.HostLayout
	AlphaToCoverageEnable  int32
	IndependentBlendEnable int32
	RenderTarget           [8]d3d11RenderTargetBlendDesc
}

type d3d11RasterizerDesc struct {
	_                     structs.HostLayout
	FillMode              uint32
	CullMode              uint32
	FrontCounterClockwise int32
	DepthBias             int32
	DepthBiasClamp        float32
	SlopeScaledDepthBias  float32
	DepthClipEnable       int32
	ScissorEnable         int32
	MultisampleEnable     int32
	AntialiasedLineEnable int32
}

type d3d11DepthStencilOpDesc struct {
	_                  structs.HostLayout
	StencilFailOp      uint32
	StencilDepthFailOp uint32
	StencilPassOp      uint32
	StencilFunc        uint32
}

type d3d11DepthStencilDesc struct {
	_                structs.HostLayout
	DepthEnable      int32
	DepthWriteMask   uint32
	DepthFunc        uint32
	StencilEnable    int32
	StencilReadMask  uint8
	StencilWriteMask uint8
	_pad             [2]byte
	FrontFace        d3d11DepthStencilOpDesc
	BackFace         d3d11DepthStencilOpDesc
}

type d3d11SamplerDesc struct {
	_              structs.HostLayout
	Filter         uint32
	AddressU       uint32
	AddressV       uint32
	AddressW       uint32
	MipLODBias     float32
	MaxAnisotropy  uint32
	ComparisonFunc uint32
	BorderColor    [4]float32
	MinLOD         float32
	MaxLOD         float32
}

type d3d11ShaderResourceViewDesc struct {
	_               structs.HostLayout
	Format          uint32
	ViewDimension   uint32
	MostDetailedMip uint32
	MipLevels       uint32
	_pad            [2]uint32
}

type d3d11RenderTargetViewDesc struct {
	_             structs.HostLayout
	Format        uint32
	ViewDimension uint32
	MipSlice      uint32
	_pad          [2]uint32
}

// Compile-time struct size and critical field offset checks matching abi_spec.go.
const (
	_ = uint(0 - (unsafe.Sizeof(winLUID{}) ^ 8))
	_ = uint(0 - (unsafe.Sizeof(dxgiAdapterDesc1{}) ^ 312))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.VendorID) ^ 256))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.DeviceID) ^ 260))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.AdapterLuid) ^ 296))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.Flags) ^ 304))
	_ = uint(0 - (unsafe.Sizeof(d3d11FeatureDataOptions{}) ^ 56))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferPartialUpdate) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferOffsetting) ^ 28))
	_ = uint(0 - (unsafe.Sizeof(dxgiSampleDesc{}) ^ 8))
	_ = uint(0 - (unsafe.Sizeof(d3d11BufferDesc{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Texture2DDesc{}) ^ 44))
	_ = uint(0 - (unsafe.Sizeof(d3d11SubresourceData{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11MappedSubresource{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11Box{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Viewport{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Rect{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11InputElementDesc{}) ^ 32))
	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetBlendDesc{}) ^ 32))
	_ = uint(0 - (unsafe.Sizeof(d3d11BlendDesc{}) ^ 264))
	_ = uint(0 - (unsafe.Sizeof(d3d11RasterizerDesc{}) ^ 40))
	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilOpDesc{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilDesc{}) ^ 52))
	_ = uint(0 - (unsafe.Sizeof(d3d11SamplerDesc{}) ^ 52))
	_ = uint(0 - (unsafe.Sizeof(d3d11ShaderResourceViewDesc{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetViewDesc{}) ^ 20))
)

// foreignPtr converts a foreign (non-Go) address returned by Windows/D3D11 to an unsafe.Pointer.
func foreignPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func comVtableFn(obj, slot uintptr) uintptr {
	vtable := *(*uintptr)(foreignPtr(obj))
	return *(*uintptr)(unsafe.Add(foreignPtr(vtable), slot*unsafe.Sizeof(uintptr(0))))
}

// probeRuntime holds per-run slot invocation counts on the single locked OS thread.
type probeRuntime struct {
	slotHits map[string]int
}

func newProbeRuntime() *probeRuntime {
	return &probeRuntime{slotHits: make(map[string]int, 64)}
}

func (p *probeRuntime) hit(key string) {
	p.slotHits[key]++
}

func (p *probeRuntime) snapshotSlotHits() map[string]int {
	return maps.Clone(p.slotHits)
}

func (p *probeRuntime) comQueryInterface(obj uintptr, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("IUnknown.QueryInterface")
	r, _, _ := syscall.SyscallN(comVtableFn(obj, 0), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	p.hit("IUnknown.Release")
	_, _, _ = syscall.SyscallN(comVtableFn(obj, 2), obj)
}

func (p *probeRuntime) factory1EnumAdapters1(factory uintptr, idx uint32, out *uintptr) uint32 {
	p.hit("IDXGIFactory1.EnumAdapters1")
	r, _, _ := syscall.SyscallN(comVtableFn(factory, 12), factory, uintptr(idx), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) factory4EnumWarpAdapter(factory4 uintptr, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("IDXGIFactory4.EnumWarpAdapter")
	r, _, _ := syscall.SyscallN(comVtableFn(factory4, 27), factory4, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) factory6EnumAdapterByGpuPreference(factory6 uintptr, idx, pref uint32, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("IDXGIFactory6.EnumAdapterByGpuPreference")
	r, _, _ := syscall.SyscallN(comVtableFn(factory6, 29), factory6, uintptr(idx), uintptr(pref), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) adapter1GetDesc1(adapter1 uintptr, desc *dxgiAdapterDesc1) uint32 {
	p.hit("IDXGIAdapter1.GetDesc1")
	r, _, _ := syscall.SyscallN(comVtableFn(adapter1, 10), adapter1, uintptr(unsafe.Pointer(desc)))
	return uint32(r)
}

func (p *probeRuntime) dxgiDeviceGetAdapter(dxgiDev uintptr, out *uintptr) uint32 {
	p.hit("IDXGIDevice.GetAdapter")
	r, _, _ := syscall.SyscallN(comVtableFn(dxgiDev, 7), dxgiDev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) blobGetBufferPointer(blob uintptr) uintptr {
	p.hit("ID3D10Blob.GetBufferPointer")
	r, _, _ := syscall.SyscallN(comVtableFn(blob, 3), blob)
	return r
}

func (p *probeRuntime) blobGetBufferSize(blob uintptr) uintptr {
	p.hit("ID3D10Blob.GetBufferSize")
	r, _, _ := syscall.SyscallN(comVtableFn(blob, 4), blob)
	return r
}

func (p *probeRuntime) devCreateBuffer(dev uintptr, desc *d3d11BufferDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateBuffer")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 3), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateTexture2D(dev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateTexture2D")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 5), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateSRV(dev, res uintptr, desc *d3d11ShaderResourceViewDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateShaderResourceView")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 7), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateRTV(dev, res uintptr, desc *d3d11RenderTargetViewDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateRenderTargetView")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 9), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateInputLayout(dev uintptr, elems *d3d11InputElementDesc, num uint32, bytecode unsafe.Pointer, size uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateInputLayout")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 11), dev, uintptr(unsafe.Pointer(elems)), uintptr(num), uintptr(bytecode), size, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateVertexShader(dev uintptr, bytecode unsafe.Pointer, size uintptr, linkage uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateVertexShader")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 12), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreatePixelShader(dev uintptr, bytecode unsafe.Pointer, size uintptr, linkage uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreatePixelShader")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 15), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateBlendState(dev uintptr, desc *d3d11BlendDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateBlendState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 20), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateDepthStencilState(dev uintptr, desc *d3d11DepthStencilDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateDepthStencilState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 21), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateRasterizerState(dev uintptr, desc *d3d11RasterizerDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateRasterizerState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 22), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateSamplerState(dev uintptr, desc *d3d11SamplerDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateSamplerState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 23), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCheckFormatSupport(dev uintptr, format uint32, support *uint32) uint32 {
	p.hit("ID3D11Device.CheckFormatSupport")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 29), dev, uintptr(format), uintptr(unsafe.Pointer(support)))
	return uint32(r)
}

func (p *probeRuntime) devCheckFeatureSupport(dev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32 {
	p.hit("ID3D11Device.CheckFeatureSupport")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 33), dev, uintptr(feature), uintptr(data), uintptr(size))
	return uint32(r)
}

func (p *probeRuntime) devGetFeatureLevel(dev uintptr) uint32 {
	p.hit("ID3D11Device.GetFeatureLevel")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 37), dev)
	return uint32(r)
}

func (p *probeRuntime) devGetDeviceRemovedReason(dev uintptr) uint32 {
	p.hit("ID3D11Device.GetDeviceRemovedReason")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 39), dev)
	return uint32(r)
}

func (p *probeRuntime) devGetImmediateContext(dev uintptr, out *uintptr) {
	p.hit("ID3D11Device.GetImmediateContext")
	_, _, _ = syscall.SyscallN(comVtableFn(dev, 40), dev, uintptr(unsafe.Pointer(out)))
}

func (p *probeRuntime) dev4RegisterDeviceRemovedEvent(dev4, ev uintptr, cookie *uint32) uint32 {
	p.hit("ID3D11Device4.RegisterDeviceRemovedEvent")
	r, _, _ := syscall.SyscallN(comVtableFn(dev4, 65), dev4, ev, uintptr(unsafe.Pointer(cookie)))
	return uint32(r)
}

func (p *probeRuntime) dev4UnregisterDeviceRemoved(dev4 uintptr, cookie uint32) {
	p.hit("ID3D11Device4.UnregisterDeviceRemoved")
	_, _, _ = syscall.SyscallN(comVtableFn(dev4, 66), dev4, uintptr(cookie))
}

func (p *probeRuntime) dev5CreateFence(dev5 uintptr, initial uint64, flags uint32, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("ID3D11Device5.CreateFence")
	r, _, _ := syscall.SyscallN(comVtableFn(dev5, 68), dev5, uintptr(initial), uintptr(flags), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) ctxVSSetConstantBuffers(ctx uintptr, start, num uint32, bufs *uintptr) {
	p.hit("ID3D11DeviceContext.VSSetConstantBuffers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 7), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)))
}

func (p *probeRuntime) ctxPSSetShaderResources(ctx uintptr, start, num uint32, srvs *uintptr) {
	p.hit("ID3D11DeviceContext.PSSetShaderResources")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 8), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(srvs)))
}

func (p *probeRuntime) ctxPSSetShader(ctx, ps uintptr) {
	p.hit("ID3D11DeviceContext.PSSetShader")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 9), ctx, ps, 0, 0)
}

func (p *probeRuntime) ctxPSSetSamplers(ctx uintptr, start, num uint32, samps *uintptr) {
	p.hit("ID3D11DeviceContext.PSSetSamplers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 10), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(samps)))
}

func (p *probeRuntime) ctxVSSetShader(ctx, vs uintptr) {
	p.hit("ID3D11DeviceContext.VSSetShader")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 11), ctx, vs, 0, 0)
}

func (p *probeRuntime) ctxMap(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
	p.hit("ID3D11DeviceContext.Map")
	r, _, _ := syscall.SyscallN(comVtableFn(ctx, 14), ctx, res, uintptr(subres), uintptr(mapType), uintptr(mapFlags), uintptr(unsafe.Pointer(mapped)))
	return uint32(r)
}

func (p *probeRuntime) ctxUnmap(ctx, res uintptr, subres uint32) {
	p.hit("ID3D11DeviceContext.Unmap")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 15), ctx, res, uintptr(subres))
}

func (p *probeRuntime) ctxIASetInputLayout(ctx, il uintptr) {
	p.hit("ID3D11DeviceContext.IASetInputLayout")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 17), ctx, il)
}

func (p *probeRuntime) ctxIASetVertexBuffers(ctx uintptr, start, num uint32, bufs *uintptr, strides, offsets *uint32) {
	p.hit("ID3D11DeviceContext.IASetVertexBuffers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 18), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)), uintptr(unsafe.Pointer(strides)), uintptr(unsafe.Pointer(offsets)))
}

func (p *probeRuntime) ctxDrawInstanced(ctx uintptr, vcount, icount, startV, startI uint32) {
	p.hit("ID3D11DeviceContext.DrawInstanced")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 21), ctx, uintptr(vcount), uintptr(icount), uintptr(startV), uintptr(startI))
}

func (p *probeRuntime) ctxIASetPrimitiveTopology(ctx uintptr, topo uint32) {
	p.hit("ID3D11DeviceContext.IASetPrimitiveTopology")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 24), ctx, uintptr(topo))
}

func (p *probeRuntime) ctxOMSetRenderTargets(ctx uintptr, num uint32, rtvs *uintptr, dsv uintptr) {
	p.hit("ID3D11DeviceContext.OMSetRenderTargets")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 33), ctx, uintptr(num), uintptr(unsafe.Pointer(rtvs)), dsv)
}

func (p *probeRuntime) ctxOMSetBlendState(ctx, bs uintptr, factor *[4]float32, sampleMask uint32) {
	p.hit("ID3D11DeviceContext.OMSetBlendState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 35), ctx, bs, uintptr(unsafe.Pointer(factor)), uintptr(sampleMask))
}

func (p *probeRuntime) ctxOMSetDepthStencilState(ctx, dss uintptr, stencilRef uint32) {
	p.hit("ID3D11DeviceContext.OMSetDepthStencilState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 36), ctx, dss, uintptr(stencilRef))
}

func (p *probeRuntime) ctxRSSetState(ctx, rs uintptr) {
	p.hit("ID3D11DeviceContext.RSSetState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 43), ctx, rs)
}

func (p *probeRuntime) ctxRSSetViewports(ctx uintptr, num uint32, vp *d3d11Viewport) {
	p.hit("ID3D11DeviceContext.RSSetViewports")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 44), ctx, uintptr(num), uintptr(unsafe.Pointer(vp)))
}

func (p *probeRuntime) ctxRSSetScissorRects(ctx uintptr, num uint32, rect *d3d11Rect) {
	p.hit("ID3D11DeviceContext.RSSetScissorRects")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 45), ctx, uintptr(num), uintptr(unsafe.Pointer(rect)))
}

func (p *probeRuntime) ctxCopySubresourceRegion(ctx, dst uintptr, dstSub, dstX, dstY, dstZ uint32, src uintptr, srcSub uint32, box *d3d11Box) {
	p.hit("ID3D11DeviceContext.CopySubresourceRegion")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 46), ctx, dst, uintptr(dstSub), uintptr(dstX), uintptr(dstY), uintptr(dstZ), src, uintptr(srcSub), uintptr(unsafe.Pointer(box)))
}

func (p *probeRuntime) ctxCopyResource(ctx, dst, src uintptr) {
	p.hit("ID3D11DeviceContext.CopyResource")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 47), ctx, dst, src)
}

func (p *probeRuntime) ctxUpdateSubresource(ctx, dst uintptr, dstSub uint32, box *d3d11Box, src unsafe.Pointer, srcRowPitch, srcDepthPitch uint32) {
	p.hit("ID3D11DeviceContext.UpdateSubresource")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 48), ctx, dst, uintptr(dstSub), uintptr(unsafe.Pointer(box)), uintptr(src), uintptr(srcRowPitch), uintptr(srcDepthPitch))
}

func (p *probeRuntime) ctxClearRenderTargetView(ctx, rtv uintptr, color *[4]float32) {
	p.hit("ID3D11DeviceContext.ClearRenderTargetView")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 50), ctx, rtv, uintptr(unsafe.Pointer(color)))
}

func (p *probeRuntime) ctxFlush(ctx uintptr) {
	p.hit("ID3D11DeviceContext.Flush")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, 111), ctx)
}

func (p *probeRuntime) ctx4Signal(ctx4, fence uintptr, val uint64) uint32 {
	p.hit("ID3D11DeviceContext4.Signal")
	r, _, _ := syscall.SyscallN(comVtableFn(ctx4, 147), ctx4, fence, uintptr(val))
	return uint32(r)
}

func (p *probeRuntime) fenceGetCompletedValue(fence uintptr) uint64 {
	p.hit("ID3D11Fence.GetCompletedValue")
	r, _, _ := syscall.SyscallN(comVtableFn(fence, 8), fence)
	return uint64(r)
}

func (p *probeRuntime) fenceSetEventOnCompletion(fence uintptr, val uint64, ev uintptr) uint32 {
	p.hit("ID3D11Fence.SetEventOnCompletion")
	r, _, _ := syscall.SyscallN(comVtableFn(fence, 9), fence, uintptr(val), ev)
	return uint32(r)
}

func (p *probeRuntime) dcompV1Commit(dev uintptr) uint32 {
	p.hit("IDCompositionDevice.Commit")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 3), dev)
	return uint32(r)
}

func (p *probeRuntime) dcompV1CreateVisual(dev uintptr, out *uintptr) uint32 {
	p.hit("IDCompositionDevice.CreateVisual")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 7), dev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) dcompV2DesktopCommit(dev uintptr) uint32 {
	p.hit("IDCompositionDesktopDevice.Commit")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 3), dev)
	return uint32(r)
}

func (p *probeRuntime) dcompV2DesktopCreateVisual(dev uintptr, out *uintptr) uint32 {
	p.hit("IDCompositionDesktopDevice.CreateVisual")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, 6), dev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}
