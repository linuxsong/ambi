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

	procD3D11CreateDevice      = d3d11DLL.NewProc("D3D11CreateDevice")
	procCreateDXGIFactory2     = dxgiDLL.NewProc("CreateDXGIFactory2")
	procDCompositionCreateDev  = dcompDLL.NewProc("DCompositionCreateDevice")
	procDCompositionCreateDev2 = dcompDLL.NewProc("DCompositionCreateDevice2")
	procD3DCompile             = d3dcompilerDLL.NewProc("D3DCompile")
	procD3DStripShader         = d3dcompilerDLL.NewProc("D3DStripShader")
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

// Named vtable slot constants used by probeRuntime and verified against
// comABIWhitelist and abi_oracle_snapshot.json in TestWindowsABIImplMatchesOracle.
const (
	slotIUnknownQueryInterface uintptr = 0
	slotIUnknownRelease        uintptr = 2

	slotIDXGIFactory1EnumAdapters1        uintptr = 12
	slotIDXGIFactory4EnumWarpAdapter      uintptr = 27
	slotIDXGIFactory6EnumAdapterByGpuPref uintptr = 29
	slotIDXGIAdapter1GetDesc1             uintptr = 10
	slotIDXGIDeviceGetAdapter             uintptr = 7

	slotID3D10BlobGetBufferPointer uintptr = 3
	slotID3D10BlobGetBufferSize    uintptr = 4

	slotID3D11DeviceCreateBuffer             uintptr = 3
	slotID3D11DeviceCreateTexture2D          uintptr = 5
	slotID3D11DeviceCreateSRV                uintptr = 7
	slotID3D11DeviceCreateRTV                uintptr = 9
	slotID3D11DeviceCreateInputLayout        uintptr = 11
	slotID3D11DeviceCreateVertexShader       uintptr = 12
	slotID3D11DeviceCreatePixelShader        uintptr = 15
	slotID3D11DeviceCreateBlendState         uintptr = 20
	slotID3D11DeviceCreateDepthStencilState  uintptr = 21
	slotID3D11DeviceCreateRasterizerState    uintptr = 22
	slotID3D11DeviceCreateSamplerState       uintptr = 23
	slotID3D11DeviceCheckFormatSupport       uintptr = 29
	slotID3D11DeviceCheckFeatureSupport      uintptr = 33
	slotID3D11DeviceGetFeatureLevel          uintptr = 37
	slotID3D11DeviceGetDeviceRemovedReason   uintptr = 39
	slotID3D11DeviceGetImmediateContext      uintptr = 40
	slotID3D11Device4RegisterDeviceRemoved   uintptr = 65
	slotID3D11Device4UnregisterDeviceRemoved uintptr = 66
	slotID3D11Device5CreateFence             uintptr = 68

	slotID3D11CtxVSSetConstantBuffers  uintptr = 7
	slotID3D11CtxPSSetShaderResources  uintptr = 8
	slotID3D11CtxPSSetShader           uintptr = 9
	slotID3D11CtxPSSetSamplers         uintptr = 10
	slotID3D11CtxVSSetShader           uintptr = 11
	slotID3D11CtxMap                   uintptr = 14
	slotID3D11CtxUnmap                 uintptr = 15
	slotID3D11CtxIASetInputLayout      uintptr = 17
	slotID3D11CtxIASetVertexBuffers    uintptr = 18
	slotID3D11CtxDrawInstanced         uintptr = 21
	slotID3D11CtxIASetPrimitiveTopo    uintptr = 24
	slotID3D11CtxOMSetRenderTargets    uintptr = 33
	slotID3D11CtxOMSetBlendState       uintptr = 35
	slotID3D11CtxOMSetDepthStencil     uintptr = 36
	slotID3D11CtxRSSetState            uintptr = 43
	slotID3D11CtxRSSetViewports        uintptr = 44
	slotID3D11CtxRSSetScissorRects     uintptr = 45
	slotID3D11CtxCopySubresourceRegion uintptr = 46
	slotID3D11CtxCopyResource          uintptr = 47
	slotID3D11CtxUpdateSubresource     uintptr = 48
	slotID3D11CtxClearRenderTargetView uintptr = 50
	slotID3D11CtxFlush                 uintptr = 111
	slotID3D11Ctx4Signal               uintptr = 147

	slotID3D11FenceGetCompletedValue    uintptr = 8
	slotID3D11FenceSetEventOnCompletion uintptr = 9

	slotIDCompDeviceCommit        uintptr = 3
	slotIDCompDeviceCreateVisual  uintptr = 7
	slotIDCompDesktopCommit       uintptr = 3
	slotIDCompDesktopCreateVisual uintptr = 6
)

var winImplIIDTable = map[string]windows.GUID{
	"IDXGIFactory2":              iidIDXGIFactory2,
	"IDXGIFactory4":              iidIDXGIFactory4,
	"IDXGIFactory6":              iidIDXGIFactory6,
	"IDXGIAdapter1":              iidIDXGIAdapter1,
	"IDXGIDevice":                iidIDXGIDevice,
	"ID3D11Device4":              iidID3D11Device4,
	"ID3D11Device5":              iidID3D11Device5,
	"ID3D11DeviceContext4":       iidID3D11DeviceContext4,
	"ID3D11Fence":                iidID3D11Fence,
	"IDCompositionDevice":        iidIDCompositionDevice,
	"IDCompositionDesktopDevice": iidIDCompositionDesktopDevice,
}

var winImplSlotTable = map[string]int{
	"IUnknown.QueryInterface":                    int(slotIUnknownQueryInterface),
	"IUnknown.Release":                           int(slotIUnknownRelease),
	"IDXGIFactory1.EnumAdapters1":                int(slotIDXGIFactory1EnumAdapters1),
	"IDXGIFactory4.EnumWarpAdapter":              int(slotIDXGIFactory4EnumWarpAdapter),
	"IDXGIFactory6.EnumAdapterByGpuPreference":   int(slotIDXGIFactory6EnumAdapterByGpuPref),
	"IDXGIAdapter1.GetDesc1":                     int(slotIDXGIAdapter1GetDesc1),
	"IDXGIDevice.GetAdapter":                     int(slotIDXGIDeviceGetAdapter),
	"ID3D10Blob.GetBufferPointer":                int(slotID3D10BlobGetBufferPointer),
	"ID3D10Blob.GetBufferSize":                   int(slotID3D10BlobGetBufferSize),
	"ID3D11Device.CreateBuffer":                  int(slotID3D11DeviceCreateBuffer),
	"ID3D11Device.CreateTexture2D":               int(slotID3D11DeviceCreateTexture2D),
	"ID3D11Device.CreateShaderResourceView":      int(slotID3D11DeviceCreateSRV),
	"ID3D11Device.CreateRenderTargetView":        int(slotID3D11DeviceCreateRTV),
	"ID3D11Device.CreateInputLayout":             int(slotID3D11DeviceCreateInputLayout),
	"ID3D11Device.CreateVertexShader":            int(slotID3D11DeviceCreateVertexShader),
	"ID3D11Device.CreatePixelShader":             int(slotID3D11DeviceCreatePixelShader),
	"ID3D11Device.CreateBlendState":              int(slotID3D11DeviceCreateBlendState),
	"ID3D11Device.CreateDepthStencilState":       int(slotID3D11DeviceCreateDepthStencilState),
	"ID3D11Device.CreateRasterizerState":         int(slotID3D11DeviceCreateRasterizerState),
	"ID3D11Device.CreateSamplerState":            int(slotID3D11DeviceCreateSamplerState),
	"ID3D11Device.CheckFormatSupport":            int(slotID3D11DeviceCheckFormatSupport),
	"ID3D11Device.CheckFeatureSupport":           int(slotID3D11DeviceCheckFeatureSupport),
	"ID3D11Device.GetFeatureLevel":               int(slotID3D11DeviceGetFeatureLevel),
	"ID3D11Device.GetDeviceRemovedReason":        int(slotID3D11DeviceGetDeviceRemovedReason),
	"ID3D11Device.GetImmediateContext":           int(slotID3D11DeviceGetImmediateContext),
	"ID3D11Device4.RegisterDeviceRemovedEvent":   int(slotID3D11Device4RegisterDeviceRemoved),
	"ID3D11Device4.UnregisterDeviceRemoved":      int(slotID3D11Device4UnregisterDeviceRemoved),
	"ID3D11Device5.CreateFence":                  int(slotID3D11Device5CreateFence),
	"ID3D11DeviceContext.VSSetConstantBuffers":   int(slotID3D11CtxVSSetConstantBuffers),
	"ID3D11DeviceContext.PSSetShaderResources":   int(slotID3D11CtxPSSetShaderResources),
	"ID3D11DeviceContext.PSSetShader":            int(slotID3D11CtxPSSetShader),
	"ID3D11DeviceContext.PSSetSamplers":          int(slotID3D11CtxPSSetSamplers),
	"ID3D11DeviceContext.VSSetShader":            int(slotID3D11CtxVSSetShader),
	"ID3D11DeviceContext.Map":                    int(slotID3D11CtxMap),
	"ID3D11DeviceContext.Unmap":                  int(slotID3D11CtxUnmap),
	"ID3D11DeviceContext.IASetInputLayout":       int(slotID3D11CtxIASetInputLayout),
	"ID3D11DeviceContext.IASetVertexBuffers":     int(slotID3D11CtxIASetVertexBuffers),
	"ID3D11DeviceContext.DrawInstanced":          int(slotID3D11CtxDrawInstanced),
	"ID3D11DeviceContext.IASetPrimitiveTopology": int(slotID3D11CtxIASetPrimitiveTopo),
	"ID3D11DeviceContext.OMSetRenderTargets":     int(slotID3D11CtxOMSetRenderTargets),
	"ID3D11DeviceContext.OMSetBlendState":        int(slotID3D11CtxOMSetBlendState),
	"ID3D11DeviceContext.OMSetDepthStencilState": int(slotID3D11CtxOMSetDepthStencil),
	"ID3D11DeviceContext.RSSetState":             int(slotID3D11CtxRSSetState),
	"ID3D11DeviceContext.RSSetViewports":         int(slotID3D11CtxRSSetViewports),
	"ID3D11DeviceContext.RSSetScissorRects":      int(slotID3D11CtxRSSetScissorRects),
	"ID3D11DeviceContext.CopySubresourceRegion":  int(slotID3D11CtxCopySubresourceRegion),
	"ID3D11DeviceContext.CopyResource":           int(slotID3D11CtxCopyResource),
	"ID3D11DeviceContext.UpdateSubresource":      int(slotID3D11CtxUpdateSubresource),
	"ID3D11DeviceContext.ClearRenderTargetView":  int(slotID3D11CtxClearRenderTargetView),
	"ID3D11DeviceContext.Flush":                  int(slotID3D11CtxFlush),
	"ID3D11DeviceContext4.Signal":                int(slotID3D11Ctx4Signal),
	"ID3D11Fence.GetCompletedValue":              int(slotID3D11FenceGetCompletedValue),
	"ID3D11Fence.SetEventOnCompletion":           int(slotID3D11FenceSetEventOnCompletion),
	"IDCompositionDevice.Commit":                 int(slotIDCompDeviceCommit),
	"IDCompositionDevice.CreateVisual":           int(slotIDCompDeviceCreateVisual),
	"IDCompositionDesktopDevice.Commit":          int(slotIDCompDesktopCommit),
	"IDCompositionDesktopDevice.CreateVisual":    int(slotIDCompDesktopCreateVisual),
}

// 22 Windows SDK 64-bit host-layout structs matching d3d11_abi_oracle.c.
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

type dxgiSwapChainDesc1 struct {
	_           structs.HostLayout
	Width       uint32
	Height      uint32
	Format      uint32
	Stereo      int32
	SampleDesc  dxgiSampleDesc
	BufferUsage uint32
	BufferCount uint32
	Scaling     uint32
	SwapEffect  uint32
	AlphaMode   uint32
	Flags       uint32
}

type dxgiPresentParameters struct {
	_               structs.HostLayout
	DirtyRectsCount uint32
	_pad            uint32
	PDirtyRects     uintptr
	PScrollRect     uintptr
	PScrollOffset   uintptr
}

type dxgiFrameStatistics struct {
	_                   structs.HostLayout
	PresentCount        uint32
	PresentRefreshCount uint32
	SyncRefreshCount    uint32
	_pad                uint32
	SyncQPCTime         int64
	SyncGPUTime         int64
}

// Compile-time struct size and all non-padding field offset checks matching abi_spec.go.
const (
	_ = uint(0 - (unsafe.Sizeof(winLUID{}) ^ 8))
	_ = uint(0 - unsafe.Offsetof(winLUID{}.LowPart))
	_ = uint(0 - (unsafe.Offsetof(winLUID{}.HighPart) ^ 4))

	_ = uint(0 - (unsafe.Sizeof(dxgiAdapterDesc1{}) ^ 312))
	_ = uint(0 - unsafe.Offsetof(dxgiAdapterDesc1{}.Description))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.VendorID) ^ 256))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.DeviceID) ^ 260))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.SubSysID) ^ 264))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.Revision) ^ 268))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.DedicatedVideoMemory) ^ 272))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.DedicatedSystemMemory) ^ 280))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.SharedSystemMemory) ^ 288))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.AdapterLuid) ^ 296))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.Flags) ^ 304))

	_ = uint(0 - (unsafe.Sizeof(d3d11FeatureDataOptions{}) ^ 56))
	_ = uint(0 - unsafe.Offsetof(d3d11FeatureDataOptions{}.OutputMergerLogicOp))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.UAVOnlyRenderingForcedSampleCount) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.DiscardAPIsSeenByDriver) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.FlagsForUpdateAndCopySeenByDriver) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ClearView) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.CopyWithOverlap) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferPartialUpdate) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferOffsetting) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.MapNoOverwriteOnDynamicConstantBuffer) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.MapNoOverwriteOnDynamicBufferSRV) ^ 36))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.MultisampleRTVWithForcedSampleCountOne) ^ 40))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.SAD4ShaderInstructions) ^ 44))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ExtendedDoublesShaderInstructions) ^ 48))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ExtendedResourceSharing) ^ 52))

	_ = uint(0 - (unsafe.Sizeof(dxgiSampleDesc{}) ^ 8))
	_ = uint(0 - unsafe.Offsetof(dxgiSampleDesc{}.Count))
	_ = uint(0 - (unsafe.Offsetof(dxgiSampleDesc{}.Quality) ^ 4))

	_ = uint(0 - (unsafe.Sizeof(d3d11BufferDesc{}) ^ 24))
	_ = uint(0 - unsafe.Offsetof(d3d11BufferDesc{}.ByteWidth))
	_ = uint(0 - (unsafe.Offsetof(d3d11BufferDesc{}.Usage) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11BufferDesc{}.BindFlags) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11BufferDesc{}.CPUAccessFlags) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11BufferDesc{}.MiscFlags) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11BufferDesc{}.StructureByteStride) ^ 20))

	_ = uint(0 - (unsafe.Sizeof(d3d11Texture2DDesc{}) ^ 44))
	_ = uint(0 - unsafe.Offsetof(d3d11Texture2DDesc{}.Width))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.Height) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.MipLevels) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.ArraySize) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.Format) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.SampleDesc) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.Usage) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.BindFlags) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.CPUAccessFlags) ^ 36))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.MiscFlags) ^ 40))

	_ = uint(0 - (unsafe.Sizeof(d3d11SubresourceData{}) ^ 16))
	_ = uint(0 - unsafe.Offsetof(d3d11SubresourceData{}.PSysMem))
	_ = uint(0 - (unsafe.Offsetof(d3d11SubresourceData{}.SysMemPitch) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11SubresourceData{}.SysMemSlicePitch) ^ 12))

	_ = uint(0 - (unsafe.Sizeof(d3d11MappedSubresource{}) ^ 16))
	_ = uint(0 - unsafe.Offsetof(d3d11MappedSubresource{}.PData))
	_ = uint(0 - (unsafe.Offsetof(d3d11MappedSubresource{}.RowPitch) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11MappedSubresource{}.DepthPitch) ^ 12))

	_ = uint(0 - (unsafe.Sizeof(d3d11Box{}) ^ 24))
	_ = uint(0 - unsafe.Offsetof(d3d11Box{}.Left))
	_ = uint(0 - (unsafe.Offsetof(d3d11Box{}.Top) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11Box{}.Front) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11Box{}.Right) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11Box{}.Bottom) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11Box{}.Back) ^ 20))

	_ = uint(0 - (unsafe.Sizeof(d3d11Viewport{}) ^ 24))
	_ = uint(0 - unsafe.Offsetof(d3d11Viewport{}.TopLeftX))
	_ = uint(0 - (unsafe.Offsetof(d3d11Viewport{}.TopLeftY) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11Viewport{}.Width) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11Viewport{}.Height) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11Viewport{}.MinDepth) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11Viewport{}.MaxDepth) ^ 20))

	_ = uint(0 - (unsafe.Sizeof(d3d11Rect{}) ^ 16))
	_ = uint(0 - unsafe.Offsetof(d3d11Rect{}.Left))
	_ = uint(0 - (unsafe.Offsetof(d3d11Rect{}.Top) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11Rect{}.Right) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11Rect{}.Bottom) ^ 12))

	_ = uint(0 - (unsafe.Sizeof(d3d11InputElementDesc{}) ^ 32))
	_ = uint(0 - unsafe.Offsetof(d3d11InputElementDesc{}.SemanticName))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.SemanticIndex) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.Format) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.InputSlot) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.AlignedByteOffset) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.InputSlotClass) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.InstanceDataStepRate) ^ 28))

	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetBlendDesc{}) ^ 32))
	_ = uint(0 - unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendEnable))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.SrcBlend) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.DestBlend) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendOp) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.SrcBlendAlpha) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.DestBlendAlpha) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendOpAlpha) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.RenderTargetWriteMask) ^ 28))

	_ = uint(0 - (unsafe.Sizeof(d3d11BlendDesc{}) ^ 264))
	_ = uint(0 - unsafe.Offsetof(d3d11BlendDesc{}.AlphaToCoverageEnable))
	_ = uint(0 - (unsafe.Offsetof(d3d11BlendDesc{}.IndependentBlendEnable) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11BlendDesc{}.RenderTarget) ^ 8))

	_ = uint(0 - (unsafe.Sizeof(d3d11RasterizerDesc{}) ^ 40))
	_ = uint(0 - unsafe.Offsetof(d3d11RasterizerDesc{}.FillMode))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.CullMode) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.FrontCounterClockwise) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.DepthBias) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.DepthBiasClamp) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.SlopeScaledDepthBias) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.DepthClipEnable) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.ScissorEnable) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.MultisampleEnable) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(d3d11RasterizerDesc{}.AntialiasedLineEnable) ^ 36))

	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilOpDesc{}) ^ 16))
	_ = uint(0 - unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilFailOp))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilDepthFailOp) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilPassOp) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilFunc) ^ 12))

	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilDesc{}) ^ 52))
	_ = uint(0 - unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthEnable))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthWriteMask) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthFunc) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilEnable) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilReadMask) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilWriteMask) ^ 17))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.FrontFace) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11DepthStencilDesc{}.BackFace) ^ 36))

	_ = uint(0 - (unsafe.Sizeof(d3d11SamplerDesc{}) ^ 52))
	_ = uint(0 - unsafe.Offsetof(d3d11SamplerDesc{}.Filter))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.AddressU) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.AddressV) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.AddressW) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.MipLODBias) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.MaxAnisotropy) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.ComparisonFunc) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.BorderColor) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.MinLOD) ^ 44))
	_ = uint(0 - (unsafe.Offsetof(d3d11SamplerDesc{}.MaxLOD) ^ 48))

	_ = uint(0 - (unsafe.Sizeof(d3d11ShaderResourceViewDesc{}) ^ 24))
	_ = uint(0 - unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.Format))
	_ = uint(0 - (unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.ViewDimension) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.MostDetailedMip) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.MipLevels) ^ 12))

	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetViewDesc{}) ^ 20))
	_ = uint(0 - unsafe.Offsetof(d3d11RenderTargetViewDesc{}.Format))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetViewDesc{}.ViewDimension) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(d3d11RenderTargetViewDesc{}.MipSlice) ^ 8))

	_ = uint(0 - (unsafe.Sizeof(dxgiSwapChainDesc1{}) ^ 48))
	_ = uint(0 - unsafe.Offsetof(dxgiSwapChainDesc1{}.Width))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Height) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Format) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Stereo) ^ 12))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.SampleDesc) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferUsage) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferCount) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Scaling) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.SwapEffect) ^ 36))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.AlphaMode) ^ 40))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Flags) ^ 44))

	_ = uint(0 - (unsafe.Sizeof(dxgiPresentParameters{}) ^ 32))
	_ = uint(0 - unsafe.Offsetof(dxgiPresentParameters{}.DirtyRectsCount))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PDirtyRects) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PScrollRect) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PScrollOffset) ^ 24))

	_ = uint(0 - (unsafe.Sizeof(dxgiFrameStatistics{}) ^ 32))
	_ = uint(0 - unsafe.Offsetof(dxgiFrameStatistics{}.PresentCount))
	_ = uint(0 - (unsafe.Offsetof(dxgiFrameStatistics{}.PresentRefreshCount) ^ 4))
	_ = uint(0 - (unsafe.Offsetof(dxgiFrameStatistics{}.SyncRefreshCount) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(dxgiFrameStatistics{}.SyncQPCTime) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(dxgiFrameStatistics{}.SyncGPUTime) ^ 24))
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
	r, _, _ := syscall.SyscallN(comVtableFn(obj, slotIUnknownQueryInterface), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	p.hit("IUnknown.Release")
	_, _, _ = syscall.SyscallN(comVtableFn(obj, slotIUnknownRelease), obj)
}

func (p *probeRuntime) factory1EnumAdapters1(factory uintptr, idx uint32, out *uintptr) uint32 {
	p.hit("IDXGIFactory1.EnumAdapters1")
	r, _, _ := syscall.SyscallN(comVtableFn(factory, slotIDXGIFactory1EnumAdapters1), factory, uintptr(idx), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) factory4EnumWarpAdapter(factory4 uintptr, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("IDXGIFactory4.EnumWarpAdapter")
	r, _, _ := syscall.SyscallN(comVtableFn(factory4, slotIDXGIFactory4EnumWarpAdapter), factory4, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) factory6EnumAdapterByGpuPreference(factory6 uintptr, idx, pref uint32, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("IDXGIFactory6.EnumAdapterByGpuPreference")
	r, _, _ := syscall.SyscallN(comVtableFn(factory6, slotIDXGIFactory6EnumAdapterByGpuPref), factory6, uintptr(idx), uintptr(pref), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) adapter1GetDesc1(adapter1 uintptr, desc *dxgiAdapterDesc1) uint32 {
	p.hit("IDXGIAdapter1.GetDesc1")
	r, _, _ := syscall.SyscallN(comVtableFn(adapter1, slotIDXGIAdapter1GetDesc1), adapter1, uintptr(unsafe.Pointer(desc)))
	return uint32(r)
}

func (p *probeRuntime) dxgiDeviceGetAdapter(dxgiDev uintptr, out *uintptr) uint32 {
	p.hit("IDXGIDevice.GetAdapter")
	r, _, _ := syscall.SyscallN(comVtableFn(dxgiDev, slotIDXGIDeviceGetAdapter), dxgiDev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) blobGetBufferPointer(blob uintptr) uintptr {
	p.hit("ID3D10Blob.GetBufferPointer")
	r, _, _ := syscall.SyscallN(comVtableFn(blob, slotID3D10BlobGetBufferPointer), blob)
	return r
}

func (p *probeRuntime) blobGetBufferSize(blob uintptr) uintptr {
	p.hit("ID3D10Blob.GetBufferSize")
	r, _, _ := syscall.SyscallN(comVtableFn(blob, slotID3D10BlobGetBufferSize), blob)
	return r
}

func (p *probeRuntime) devCreateBuffer(dev uintptr, desc *d3d11BufferDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateBuffer")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateBuffer), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateTexture2D(dev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateTexture2D")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateTexture2D), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateSRV(dev, res uintptr, desc *d3d11ShaderResourceViewDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateShaderResourceView")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateSRV), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateRTV(dev, res uintptr, desc *d3d11RenderTargetViewDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateRenderTargetView")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateRTV), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateInputLayout(dev uintptr, elems *d3d11InputElementDesc, num uint32, bytecode unsafe.Pointer, size uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateInputLayout")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateInputLayout), dev, uintptr(unsafe.Pointer(elems)), uintptr(num), uintptr(bytecode), size, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateVertexShader(dev uintptr, bytecode unsafe.Pointer, size uintptr, linkage uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateVertexShader")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateVertexShader), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreatePixelShader(dev uintptr, bytecode unsafe.Pointer, size uintptr, linkage uintptr, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreatePixelShader")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreatePixelShader), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateBlendState(dev uintptr, desc *d3d11BlendDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateBlendState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateBlendState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateDepthStencilState(dev uintptr, desc *d3d11DepthStencilDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateDepthStencilState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateDepthStencilState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateRasterizerState(dev uintptr, desc *d3d11RasterizerDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateRasterizerState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateRasterizerState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCreateSamplerState(dev uintptr, desc *d3d11SamplerDesc, out *uintptr) uint32 {
	p.hit("ID3D11Device.CreateSamplerState")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateSamplerState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) devCheckFormatSupport(dev uintptr, format uint32, support *uint32) uint32 {
	p.hit("ID3D11Device.CheckFormatSupport")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCheckFormatSupport), dev, uintptr(format), uintptr(unsafe.Pointer(support)))
	return uint32(r)
}

func (p *probeRuntime) devCheckFeatureSupport(dev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32 {
	p.hit("ID3D11Device.CheckFeatureSupport")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCheckFeatureSupport), dev, uintptr(feature), uintptr(data), uintptr(size))
	return uint32(r)
}

func (p *probeRuntime) devGetFeatureLevel(dev uintptr) uint32 {
	p.hit("ID3D11Device.GetFeatureLevel")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceGetFeatureLevel), dev)
	return uint32(r)
}

func (p *probeRuntime) devGetDeviceRemovedReason(dev uintptr) uint32 {
	p.hit("ID3D11Device.GetDeviceRemovedReason")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceGetDeviceRemovedReason), dev)
	return uint32(r)
}

func (p *probeRuntime) devGetImmediateContext(dev uintptr, out *uintptr) {
	p.hit("ID3D11Device.GetImmediateContext")
	_, _, _ = syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceGetImmediateContext), dev, uintptr(unsafe.Pointer(out)))
}

func (p *probeRuntime) dev4RegisterDeviceRemovedEvent(dev4, ev uintptr, cookie *uint32) uint32 {
	p.hit("ID3D11Device4.RegisterDeviceRemovedEvent")
	r, _, _ := syscall.SyscallN(comVtableFn(dev4, slotID3D11Device4RegisterDeviceRemoved), dev4, ev, uintptr(unsafe.Pointer(cookie)))
	return uint32(r)
}

func (p *probeRuntime) dev4UnregisterDeviceRemoved(dev4 uintptr, cookie uint32) {
	p.hit("ID3D11Device4.UnregisterDeviceRemoved")
	_, _, _ = syscall.SyscallN(comVtableFn(dev4, slotID3D11Device4UnregisterDeviceRemoved), dev4, uintptr(cookie))
}

func (p *probeRuntime) dev5CreateFence(dev5 uintptr, initial uint64, flags uint32, iid *windows.GUID, out *uintptr) uint32 {
	p.hit("ID3D11Device5.CreateFence")
	r, _, _ := syscall.SyscallN(comVtableFn(dev5, slotID3D11Device5CreateFence), dev5, uintptr(initial), uintptr(flags), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) ctxVSSetConstantBuffers(ctx uintptr, start, num uint32, bufs *uintptr) {
	p.hit("ID3D11DeviceContext.VSSetConstantBuffers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxVSSetConstantBuffers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)))
}

func (p *probeRuntime) ctxPSSetShaderResources(ctx uintptr, start, num uint32, srvs *uintptr) {
	p.hit("ID3D11DeviceContext.PSSetShaderResources")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetShaderResources), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(srvs)))
}

func (p *probeRuntime) ctxPSSetShader(ctx, ps uintptr) {
	p.hit("ID3D11DeviceContext.PSSetShader")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetShader), ctx, ps, 0, 0)
}

func (p *probeRuntime) ctxPSSetSamplers(ctx uintptr, start, num uint32, samps *uintptr) {
	p.hit("ID3D11DeviceContext.PSSetSamplers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetSamplers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(samps)))
}

func (p *probeRuntime) ctxVSSetShader(ctx, vs uintptr) {
	p.hit("ID3D11DeviceContext.VSSetShader")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxVSSetShader), ctx, vs, 0, 0)
}

func (p *probeRuntime) ctxMap(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
	p.hit("ID3D11DeviceContext.Map")
	r, _, _ := syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxMap), ctx, res, uintptr(subres), uintptr(mapType), uintptr(mapFlags), uintptr(unsafe.Pointer(mapped)))
	return uint32(r)
}

func (p *probeRuntime) ctxUnmap(ctx, res uintptr, subres uint32) {
	p.hit("ID3D11DeviceContext.Unmap")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxUnmap), ctx, res, uintptr(subres))
}

func (p *probeRuntime) ctxIASetInputLayout(ctx, il uintptr) {
	p.hit("ID3D11DeviceContext.IASetInputLayout")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetInputLayout), ctx, il)
}

func (p *probeRuntime) ctxIASetVertexBuffers(ctx uintptr, start, num uint32, bufs *uintptr, strides, offsets *uint32) {
	p.hit("ID3D11DeviceContext.IASetVertexBuffers")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetVertexBuffers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)), uintptr(unsafe.Pointer(strides)), uintptr(unsafe.Pointer(offsets)))
}

func (p *probeRuntime) ctxDrawInstanced(ctx uintptr, vcount, icount, startV, startI uint32) {
	p.hit("ID3D11DeviceContext.DrawInstanced")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxDrawInstanced), ctx, uintptr(vcount), uintptr(icount), uintptr(startV), uintptr(startI))
}

func (p *probeRuntime) ctxIASetPrimitiveTopology(ctx uintptr, topo uint32) {
	p.hit("ID3D11DeviceContext.IASetPrimitiveTopology")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetPrimitiveTopo), ctx, uintptr(topo))
}

func (p *probeRuntime) ctxOMSetRenderTargets(ctx uintptr, num uint32, rtvs *uintptr, dsv uintptr) {
	p.hit("ID3D11DeviceContext.OMSetRenderTargets")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetRenderTargets), ctx, uintptr(num), uintptr(unsafe.Pointer(rtvs)), dsv)
}

func (p *probeRuntime) ctxOMSetBlendState(ctx, bs uintptr, factor *[4]float32, sampleMask uint32) {
	p.hit("ID3D11DeviceContext.OMSetBlendState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetBlendState), ctx, bs, uintptr(unsafe.Pointer(factor)), uintptr(sampleMask))
}

func (p *probeRuntime) ctxOMSetDepthStencilState(ctx, dss uintptr, stencilRef uint32) {
	p.hit("ID3D11DeviceContext.OMSetDepthStencilState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetDepthStencil), ctx, dss, uintptr(stencilRef))
}

func (p *probeRuntime) ctxRSSetState(ctx, rs uintptr) {
	p.hit("ID3D11DeviceContext.RSSetState")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetState), ctx, rs)
}

func (p *probeRuntime) ctxRSSetViewports(ctx uintptr, num uint32, vp *d3d11Viewport) {
	p.hit("ID3D11DeviceContext.RSSetViewports")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetViewports), ctx, uintptr(num), uintptr(unsafe.Pointer(vp)))
}

func (p *probeRuntime) ctxRSSetScissorRects(ctx uintptr, num uint32, rect *d3d11Rect) {
	p.hit("ID3D11DeviceContext.RSSetScissorRects")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetScissorRects), ctx, uintptr(num), uintptr(unsafe.Pointer(rect)))
}

func (p *probeRuntime) ctxCopySubresourceRegion(ctx, dst uintptr, dstSub, dstX, dstY, dstZ uint32, src uintptr, srcSub uint32, box *d3d11Box) {
	p.hit("ID3D11DeviceContext.CopySubresourceRegion")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxCopySubresourceRegion), ctx, dst, uintptr(dstSub), uintptr(dstX), uintptr(dstY), uintptr(dstZ), src, uintptr(srcSub), uintptr(unsafe.Pointer(box)))
}

func (p *probeRuntime) ctxCopyResource(ctx, dst, src uintptr) {
	p.hit("ID3D11DeviceContext.CopyResource")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxCopyResource), ctx, dst, src)
}

func (p *probeRuntime) ctxUpdateSubresource(ctx, dst uintptr, dstSub uint32, box *d3d11Box, src unsafe.Pointer, srcRowPitch, srcDepthPitch uint32) {
	p.hit("ID3D11DeviceContext.UpdateSubresource")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxUpdateSubresource), ctx, dst, uintptr(dstSub), uintptr(unsafe.Pointer(box)), uintptr(src), uintptr(srcRowPitch), uintptr(srcDepthPitch))
}

func (p *probeRuntime) ctxClearRenderTargetView(ctx, rtv uintptr, color *[4]float32) {
	p.hit("ID3D11DeviceContext.ClearRenderTargetView")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxClearRenderTargetView), ctx, rtv, uintptr(unsafe.Pointer(color)))
}

func (p *probeRuntime) ctxFlush(ctx uintptr) {
	p.hit("ID3D11DeviceContext.Flush")
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxFlush), ctx)
}

func (p *probeRuntime) ctx4Signal(ctx4, fence uintptr, val uint64) uint32 {
	p.hit("ID3D11DeviceContext4.Signal")
	r, _, _ := syscall.SyscallN(comVtableFn(ctx4, slotID3D11Ctx4Signal), ctx4, fence, uintptr(val))
	return uint32(r)
}

func (p *probeRuntime) fenceGetCompletedValue(fence uintptr) uint64 {
	p.hit("ID3D11Fence.GetCompletedValue")
	r, _, _ := syscall.SyscallN(comVtableFn(fence, slotID3D11FenceGetCompletedValue), fence)
	return uint64(r)
}

func (p *probeRuntime) fenceSetEventOnCompletion(fence uintptr, val uint64, ev uintptr) uint32 {
	p.hit("ID3D11Fence.SetEventOnCompletion")
	r, _, _ := syscall.SyscallN(comVtableFn(fence, slotID3D11FenceSetEventOnCompletion), fence, uintptr(val), ev)
	return uint32(r)
}

func (p *probeRuntime) dcompV1Commit(dev uintptr) uint32 {
	p.hit("IDCompositionDevice.Commit")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotIDCompDeviceCommit), dev)
	return uint32(r)
}

func (p *probeRuntime) dcompV1CreateVisual(dev uintptr, out *uintptr) uint32 {
	p.hit("IDCompositionDevice.CreateVisual")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotIDCompDeviceCreateVisual), dev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func (p *probeRuntime) dcompV2DesktopCommit(dev uintptr) uint32 {
	p.hit("IDCompositionDesktopDevice.Commit")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotIDCompDesktopCommit), dev)
	return uint32(r)
}

func (p *probeRuntime) dcompV2DesktopCreateVisual(dev uintptr, out *uintptr) uint32 {
	p.hit("IDCompositionDesktopDevice.CreateVisual")
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotIDCompDesktopCreateVisual), dev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}
