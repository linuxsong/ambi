//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"structs"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Production system DLL tables: strictly d3d11.dll, dxgi.dll, and kernel32.dll
// (zero d3dcompiler_47.dll, zero dcomp.dll, zero wgpu_native.dll, zero user32.dll).
var (
	d3d11DLL    = windows.NewLazySystemDLL("d3d11.dll")
	dxgiDLL     = windows.NewLazySystemDLL("dxgi.dll")
	kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")

	procD3D11CreateDevice       = d3d11DLL.NewProc("D3D11CreateDevice")
	procCreateDXGIFactory2      = dxgiDLL.NewProc("CreateDXGIFactory2")
	procQueryPerformanceCounter = kernel32DLL.NewProc("QueryPerformanceCounter")
)

var (
	iidIDXGIFactory2        = windows.GUID{Data1: 0x50c83a1c, Data2: 0xe072, Data3: 0x4c48, Data4: [8]byte{0x87, 0xb0, 0x36, 0x30, 0xfa, 0x36, 0xa6, 0xd0}}
	iidIDXGIFactory4        = windows.GUID{Data1: 0x1bc6ea02, Data2: 0xef36, Data3: 0x464f, Data4: [8]byte{0xbf, 0x0c, 0x21, 0xca, 0x39, 0xe5, 0x16, 0x8a}}
	iidIDXGIFactory6        = windows.GUID{Data1: 0xc1b6694f, Data2: 0xff09, Data3: 0x44a9, Data4: [8]byte{0xb0, 0x3c, 0x77, 0x90, 0x0a, 0x0a, 0x1d, 0x17}}
	iidIDXGIAdapter1        = windows.GUID{Data1: 0x29038f61, Data2: 0x3839, Data3: 0x4626, Data4: [8]byte{0x91, 0xfd, 0x08, 0x68, 0x79, 0x01, 0x1a, 0x05}}
	iidIDXGIDevice          = windows.GUID{Data1: 0x54ec77fa, Data2: 0x1377, Data3: 0x44e6, Data4: [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	iidIDXGISwapChain2      = windows.GUID{Data1: 0xa8be2ac4, Data2: 0x199f, Data3: 0x4946, Data4: [8]byte{0xb3, 0x31, 0x79, 0x59, 0x9f, 0xb9, 0x8d, 0xe7}}
	iidIDXGISwapChain3      = windows.GUID{Data1: 0x94d99bdb, Data2: 0xf1f8, Data3: 0x4ab0, Data4: [8]byte{0xb2, 0x36, 0x7d, 0xa0, 0x17, 0x0e, 0xda, 0xb1}}
	iidID3D11Device4        = windows.GUID{Data1: 0x8992ab71, Data2: 0x02e6, Data3: 0x4b8d, Data4: [8]byte{0xba, 0x48, 0xb0, 0x56, 0xdc, 0xda, 0x42, 0xc4}}
	iidID3D11Device5        = windows.GUID{Data1: 0x8ffde202, Data2: 0xa0e7, Data3: 0x45df, Data4: [8]byte{0x9e, 0x01, 0xe8, 0x37, 0x80, 0x1b, 0x5e, 0xa0}}
	iidID3D11DeviceContext4 = windows.GUID{Data1: 0x917600da, Data2: 0xf58c, Data3: 0x4c33, Data4: [8]byte{0x98, 0xd8, 0x3e, 0x15, 0xb3, 0x90, 0xfa, 0x24}}
	iidID3D11Texture2D      = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	iidID3D11Fence          = windows.GUID{Data1: 0xaffde9d1, Data2: 0x1df7, Data3: 0x4bb7, Data4: [8]byte{0x8a, 0x34, 0x0f, 0x46, 0x25, 0x1d, 0xab, 0x80}}
)

// Active COM vtable slots (checked against
// testdata/abi_oracle_snapshot.json in TestWindowsActiveCOMSlotsMatchOracle).
const (
	slotIUnknownQueryInterface uintptr = 0
	slotIUnknownRelease        uintptr = 2

	slotIDXGIObjectGetParent                uintptr = 6
	slotIDXGIFactoryMakeWindowAssociation   uintptr = 8
	slotIDXGIFactory1EnumAdapters1          uintptr = 12
	slotIDXGIFactory2CreateSwapChainForHwnd uintptr = 15
	slotIDXGIFactory4EnumWarpAdapter        uintptr = 27
	slotIDXGIFactory6EnumAdapterByGpuPref   uintptr = 29
	slotIDXGIAdapter1GetDesc1               uintptr = 10
	slotIDXGIDeviceGetAdapter               uintptr = 7
	slotIDXGISwapChainGetBuffer             uintptr = 9
	slotIDXGISwapChainResizeBuffers         uintptr = 13
	slotIDXGISwapChainGetFrameStatistics    uintptr = 16
	slotIDXGISwapChainGetLastPresentCount   uintptr = 17
	slotIDXGISwapChain1Present1             uintptr = 22
	slotIDXGISwapChain2SetMaxFrameLatency   uintptr = 31
	slotIDXGISwapChain2GetWaitableObject    uintptr = 33

	slotIDXGISwapChain3CheckColorSpaceSupport uintptr = 37
	slotIDXGISwapChain3SetColorSpace1         uintptr = 38

	slotID3D11DeviceCreateBuffer                uintptr = 3
	slotID3D11DeviceCreateTexture2D             uintptr = 5
	slotID3D11DeviceCreateSRV                   uintptr = 7
	slotID3D11DeviceCreateRTV                   uintptr = 9
	slotID3D11DeviceCreateInputLayout           uintptr = 11
	slotID3D11DeviceCreateVertexShader          uintptr = 12
	slotID3D11DeviceCreatePixelShader           uintptr = 15
	slotID3D11DeviceCreateBlendState            uintptr = 20
	slotID3D11DeviceCreateDepthStencilState     uintptr = 21
	slotID3D11DeviceCreateRasterizerState       uintptr = 22
	slotID3D11DeviceCreateSamplerState          uintptr = 23
	slotID3D11DeviceCheckFormatSupport          uintptr = 29
	slotID3D11DeviceCheckFeatureSupport         uintptr = 33
	slotID3D11DeviceGetFeatureLevel             uintptr = 37
	slotID3D11DeviceGetDeviceRemovedReason      uintptr = 39
	slotID3D11Device4RegisterDeviceRemovedEvent uintptr = 65
	slotID3D11Device4UnregisterDeviceRemoved    uintptr = 66
	slotID3D11Device5CreateFence                uintptr = 68

	slotID3D11CtxVSSetConstantBuffers   uintptr = 7
	slotID3D11CtxPSSetShaderResources   uintptr = 8
	slotID3D11CtxPSSetShader            uintptr = 9
	slotID3D11CtxPSSetSamplers          uintptr = 10
	slotID3D11CtxVSSetShader            uintptr = 11
	slotID3D11CtxMap                    uintptr = 14
	slotID3D11CtxUnmap                  uintptr = 15
	slotID3D11CtxIASetInputLayout       uintptr = 17
	slotID3D11CtxIASetVertexBuffers     uintptr = 18
	slotID3D11CtxDrawInstanced          uintptr = 21
	slotID3D11CtxIASetPrimitiveTopo     uintptr = 24
	slotID3D11CtxOMSetRenderTargets     uintptr = 33
	slotID3D11CtxOMSetBlendState        uintptr = 35
	slotID3D11CtxOMSetDepthStencil      uintptr = 36
	slotID3D11CtxRSSetState             uintptr = 43
	slotID3D11CtxRSSetViewports         uintptr = 44
	slotID3D11CtxRSSetScissorRects      uintptr = 45
	slotID3D11CtxCopySubresourceRegion  uintptr = 46
	slotID3D11CtxUpdateSubresource      uintptr = 48
	slotID3D11CtxClearRenderTargetView  uintptr = 50
	slotID3D11CtxFlush                  uintptr = 111
	slotID3D11Ctx1VSSetConstantBuffers1 uintptr = 119
	slotID3D11Ctx4Signal                uintptr = 147

	slotID3D11FenceGetCompletedValue    uintptr = 8
	slotID3D11FenceSetEventOnCompletion uintptr = 9
)

var (
	activeCOMIIDTable = map[string]windows.GUID{
		"IDXGIFactory2":        iidIDXGIFactory2,
		"IDXGIFactory4":        iidIDXGIFactory4,
		"IDXGIFactory6":        iidIDXGIFactory6,
		"IDXGIAdapter1":        iidIDXGIAdapter1,
		"IDXGIDevice":          iidIDXGIDevice,
		"IDXGISwapChain2":      iidIDXGISwapChain2,
		"IDXGISwapChain3":      iidIDXGISwapChain3,
		"ID3D11Device4":        iidID3D11Device4,
		"ID3D11Device5":        iidID3D11Device5,
		"ID3D11DeviceContext4": iidID3D11DeviceContext4,
		"ID3D11Texture2D":      iidID3D11Texture2D,
		"ID3D11Fence":          iidID3D11Fence,
	}

	activeCOMSlotTable = map[string]int{
		"IUnknown.QueryInterface":                       int(slotIUnknownQueryInterface),
		"IUnknown.Release":                              int(slotIUnknownRelease),
		"IDXGIObject.GetParent":                         int(slotIDXGIObjectGetParent),
		"IDXGIFactory.MakeWindowAssociation":            int(slotIDXGIFactoryMakeWindowAssociation),
		"IDXGIFactory1.EnumAdapters1":                   int(slotIDXGIFactory1EnumAdapters1),
		"IDXGIFactory2.CreateSwapChainForHwnd":          int(slotIDXGIFactory2CreateSwapChainForHwnd),
		"IDXGIFactory4.EnumWarpAdapter":                 int(slotIDXGIFactory4EnumWarpAdapter),
		"IDXGIFactory6.EnumAdapterByGpuPreference":      int(slotIDXGIFactory6EnumAdapterByGpuPref),
		"IDXGIAdapter1.GetDesc1":                        int(slotIDXGIAdapter1GetDesc1),
		"IDXGIDevice.GetAdapter":                        int(slotIDXGIDeviceGetAdapter),
		"IDXGISwapChain.GetBuffer":                      int(slotIDXGISwapChainGetBuffer),
		"IDXGISwapChain.ResizeBuffers":                  int(slotIDXGISwapChainResizeBuffers),
		"IDXGISwapChain.GetFrameStatistics":             int(slotIDXGISwapChainGetFrameStatistics),
		"IDXGISwapChain.GetLastPresentCount":            int(slotIDXGISwapChainGetLastPresentCount),
		"IDXGISwapChain1.Present1":                      int(slotIDXGISwapChain1Present1),
		"IDXGISwapChain2.SetMaximumFrameLatency":        int(slotIDXGISwapChain2SetMaxFrameLatency),
		"IDXGISwapChain2.GetFrameLatencyWaitableObject": int(slotIDXGISwapChain2GetWaitableObject),
		"IDXGISwapChain3.CheckColorSpaceSupport":        int(slotIDXGISwapChain3CheckColorSpaceSupport),
		"IDXGISwapChain3.SetColorSpace1":                int(slotIDXGISwapChain3SetColorSpace1),
		"ID3D11Device.CreateBuffer":                     int(slotID3D11DeviceCreateBuffer),
		"ID3D11Device.CreateTexture2D":                  int(slotID3D11DeviceCreateTexture2D),
		"ID3D11Device.CreateShaderResourceView":         int(slotID3D11DeviceCreateSRV),
		"ID3D11Device.CreateRenderTargetView":           int(slotID3D11DeviceCreateRTV),
		"ID3D11Device.CreateInputLayout":                int(slotID3D11DeviceCreateInputLayout),
		"ID3D11Device.CreateVertexShader":               int(slotID3D11DeviceCreateVertexShader),
		"ID3D11Device.CreatePixelShader":                int(slotID3D11DeviceCreatePixelShader),
		"ID3D11Device.CreateBlendState":                 int(slotID3D11DeviceCreateBlendState),
		"ID3D11Device.CreateDepthStencilState":          int(slotID3D11DeviceCreateDepthStencilState),
		"ID3D11Device.CreateRasterizerState":            int(slotID3D11DeviceCreateRasterizerState),
		"ID3D11Device.CreateSamplerState":               int(slotID3D11DeviceCreateSamplerState),
		"ID3D11Device.CheckFormatSupport":               int(slotID3D11DeviceCheckFormatSupport),
		"ID3D11Device.CheckFeatureSupport":              int(slotID3D11DeviceCheckFeatureSupport),
		"ID3D11Device.GetFeatureLevel":                  int(slotID3D11DeviceGetFeatureLevel),
		"ID3D11Device.GetDeviceRemovedReason":           int(slotID3D11DeviceGetDeviceRemovedReason),
		"ID3D11Device4.RegisterDeviceRemovedEvent":      int(slotID3D11Device4RegisterDeviceRemovedEvent),
		"ID3D11Device4.UnregisterDeviceRemoved":         int(slotID3D11Device4UnregisterDeviceRemoved),
		"ID3D11Device5.CreateFence":                     int(slotID3D11Device5CreateFence),
		"ID3D11DeviceContext.VSSetConstantBuffers":      int(slotID3D11CtxVSSetConstantBuffers),
		"ID3D11DeviceContext.PSSetShaderResources":      int(slotID3D11CtxPSSetShaderResources),
		"ID3D11DeviceContext.PSSetShader":               int(slotID3D11CtxPSSetShader),
		"ID3D11DeviceContext.PSSetSamplers":             int(slotID3D11CtxPSSetSamplers),
		"ID3D11DeviceContext.VSSetShader":               int(slotID3D11CtxVSSetShader),
		"ID3D11DeviceContext.Map":                       int(slotID3D11CtxMap),
		"ID3D11DeviceContext.Unmap":                     int(slotID3D11CtxUnmap),
		"ID3D11DeviceContext.IASetInputLayout":          int(slotID3D11CtxIASetInputLayout),
		"ID3D11DeviceContext.IASetVertexBuffers":        int(slotID3D11CtxIASetVertexBuffers),
		"ID3D11DeviceContext.DrawInstanced":             int(slotID3D11CtxDrawInstanced),
		"ID3D11DeviceContext.IASetPrimitiveTopology":    int(slotID3D11CtxIASetPrimitiveTopo),
		"ID3D11DeviceContext.OMSetRenderTargets":        int(slotID3D11CtxOMSetRenderTargets),
		"ID3D11DeviceContext.OMSetBlendState":           int(slotID3D11CtxOMSetBlendState),
		"ID3D11DeviceContext.OMSetDepthStencilState":    int(slotID3D11CtxOMSetDepthStencil),
		"ID3D11DeviceContext.RSSetState":                int(slotID3D11CtxRSSetState),
		"ID3D11DeviceContext.RSSetViewports":            int(slotID3D11CtxRSSetViewports),
		"ID3D11DeviceContext.RSSetScissorRects":         int(slotID3D11CtxRSSetScissorRects),
		"ID3D11DeviceContext.CopySubresourceRegion":     int(slotID3D11CtxCopySubresourceRegion),
		"ID3D11DeviceContext.UpdateSubresource":         int(slotID3D11CtxUpdateSubresource),
		"ID3D11DeviceContext.ClearRenderTargetView":     int(slotID3D11CtxClearRenderTargetView),
		"ID3D11DeviceContext.Flush":                     int(slotID3D11CtxFlush),
		"ID3D11DeviceContext1.VSSetConstantBuffers1":    int(slotID3D11Ctx1VSSetConstantBuffers1),
		"ID3D11DeviceContext4.Signal":                   int(slotID3D11Ctx4Signal),
		"ID3D11Fence.GetCompletedValue":                 int(slotID3D11FenceGetCompletedValue),
		"ID3D11Fence.SetEventOnCompletion":              int(slotID3D11FenceSetEventOnCompletion),
	}
)

// Windows SDK 64-bit host-layout structs verified against abi_oracle_snapshot.json.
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

// zeroPresentParams lives in static storage so Present1 never passes a Go stack
// address across synchronous WndProc callbacks that may trigger copystack.
var zeroPresentParams dxgiPresentParameters

// Compile-time struct size and field offset checks matching MSVC Oracle.
const (
	_ = uint(0 - (unsafe.Sizeof(winLUID{}) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(winLUID{}.HighPart) ^ 4))
	_ = uint(0 - (unsafe.Sizeof(dxgiAdapterDesc1{}) ^ 312))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.VendorID) ^ 256))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.DeviceID) ^ 260))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.AdapterLuid) ^ 296))
	_ = uint(0 - (unsafe.Offsetof(dxgiAdapterDesc1{}.Flags) ^ 304))
	_ = uint(0 - (unsafe.Sizeof(d3d11FeatureDataOptions{}) ^ 56))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.CopyWithOverlap) ^ 20))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferPartialUpdate) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferOffsetting) ^ 28))
	_ = uint(0 - (unsafe.Sizeof(dxgiSampleDesc{}) ^ 8))
	_ = uint(0 - (unsafe.Sizeof(d3d11BufferDesc{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Texture2DDesc{}) ^ 44))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.BindFlags) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(d3d11Texture2DDesc{}.CPUAccessFlags) ^ 36))
	_ = uint(0 - (unsafe.Sizeof(d3d11SubresourceData{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11MappedSubresource{}) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(d3d11MappedSubresource{}.RowPitch) ^ 8))
	_ = uint(0 - (unsafe.Sizeof(d3d11Box{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Viewport{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11Rect{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11InputElementDesc{}) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(d3d11InputElementDesc{}.InputSlotClass) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetBlendDesc{}) ^ 32))
	_ = uint(0 - (unsafe.Sizeof(d3d11BlendDesc{}) ^ 264))
	_ = uint(0 - (unsafe.Sizeof(d3d11RasterizerDesc{}) ^ 40))
	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilOpDesc{}) ^ 16))
	_ = uint(0 - (unsafe.Sizeof(d3d11DepthStencilDesc{}) ^ 52))
	_ = uint(0 - (unsafe.Sizeof(d3d11SamplerDesc{}) ^ 52))
	_ = uint(0 - (unsafe.Sizeof(d3d11ShaderResourceViewDesc{}) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(d3d11RenderTargetViewDesc{}) ^ 20))
	_ = uint(0 - (unsafe.Sizeof(dxgiSwapChainDesc1{}) ^ 48))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.SampleDesc) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferUsage) ^ 24))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferCount) ^ 28))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Scaling) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.SwapEffect) ^ 36))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.AlphaMode) ^ 40))
	_ = uint(0 - (unsafe.Offsetof(dxgiSwapChainDesc1{}.Flags) ^ 44))
	_ = uint(0 - (unsafe.Sizeof(dxgiPresentParameters{}) ^ 32))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PDirtyRects) ^ 8))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PScrollRect) ^ 16))
	_ = uint(0 - (unsafe.Offsetof(dxgiPresentParameters{}.PScrollOffset) ^ 24))
	_ = uint(0 - (unsafe.Sizeof(dxgiFrameStatistics{}) ^ 32))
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

// Strongly typed zero-alloc COM wrappers calling syscall.SyscallN directly
// (D4562: no comCall0..8, no float32/float64 scalar arguments or returns).
func comQueryInterface(obj uintptr, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(obj, slotIUnknownQueryInterface), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _, _ = syscall.SyscallN(comVtableFn(obj, slotIUnknownRelease), obj)
}

func factory1EnumAdapters1(factory uintptr, idx uint32, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(factory, slotIDXGIFactory1EnumAdapters1), factory, uintptr(idx), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func factory4EnumWarpAdapter(factory4 uintptr, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(factory4, slotIDXGIFactory4EnumWarpAdapter), factory4, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func factory6EnumAdapterByGpuPreference(factory6 uintptr, idx, pref uint32, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(factory6, slotIDXGIFactory6EnumAdapterByGpuPref), factory6, uintptr(idx), uintptr(pref), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func adapter1GetDesc1(adapter1 uintptr, desc *dxgiAdapterDesc1) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(adapter1, slotIDXGIAdapter1GetDesc1), adapter1, uintptr(unsafe.Pointer(desc)))
	return uint32(r)
}

func dxgiDeviceGetAdapter(dxgiDev uintptr, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dxgiDev, slotIDXGIDeviceGetAdapter), dxgiDev, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func dxgiObjectGetParent(obj uintptr, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(obj, slotIDXGIObjectGetParent), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func dxgiFactoryMakeWindowAssociation(factory, hwnd uintptr, flags uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(factory, slotIDXGIFactoryMakeWindowAssociation), factory, hwnd, uintptr(flags))
	return uint32(r)
}

// dxgiFactory2CreateSwapChainForHwnd invokes the 7-argument COM method.
// Callers must pass heap-allocated desc and out pointers because synchronous
// WndProc callbacks may trigger GC and Go stack copying while DXGI executes.
func dxgiFactory2CreateSwapChainForHwnd(factory, device, hwnd uintptr, desc *dxgiSwapChainDesc1, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(
		comVtableFn(factory, slotIDXGIFactory2CreateSwapChainForHwnd),
		factory,
		device,
		hwnd,
		uintptr(unsafe.Pointer(desc)),
		0,
		0,
		uintptr(unsafe.Pointer(out)),
	)
	return uint32(r)
}

func swapChainGetBuffer(sc uintptr, index uint32, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc, slotIDXGISwapChainGetBuffer), sc, uintptr(index), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func swapChainGetFrameStatistics(sc uintptr, stats *dxgiFrameStatistics) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc, slotIDXGISwapChainGetFrameStatistics), sc, uintptr(unsafe.Pointer(stats)))
	return uint32(r)
}

func swapChainGetLastPresentCount(sc uintptr, count *uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc, slotIDXGISwapChainGetLastPresentCount), sc, uintptr(unsafe.Pointer(count)))
	return uint32(r)
}

func queryQPC(out *int64) bool {
	if procQueryPerformanceCounter.Find() != nil {
		return false
	}
	r, _, _ := syscall.SyscallN(procQueryPerformanceCounter.Addr(), uintptr(unsafe.Pointer(out)))
	return r != 0
}

func swapChainResizeBuffers(sc uintptr, bufferCount, width, height, format, flags uint32) uint32 {
	r, _, _ := syscall.SyscallN(
		comVtableFn(sc, slotIDXGISwapChainResizeBuffers),
		sc,
		uintptr(bufferCount),
		uintptr(width),
		uintptr(height),
		uintptr(format),
		uintptr(flags),
	)
	return uint32(r)
}

func swapChain1Present1(sc1 uintptr, syncInterval, presentFlags uint32, params *dxgiPresentParameters) uint32 {
	r, _, _ := syscall.SyscallN(
		comVtableFn(sc1, slotIDXGISwapChain1Present1),
		sc1,
		uintptr(syncInterval),
		uintptr(presentFlags),
		uintptr(unsafe.Pointer(params)),
	)
	return uint32(r)
}

func swapChain2SetMaximumFrameLatency(sc2 uintptr, maxLatency uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc2, slotIDXGISwapChain2SetMaxFrameLatency), sc2, uintptr(maxLatency))
	return uint32(r)
}

// swapChain2GetFrameLatencyWaitableObject returns 0 on failure; callers must check for 0
// before passing the handle to WaitForMultipleObjects or CloseHandle.
func swapChain2GetFrameLatencyWaitableObject(sc2 uintptr) uintptr {
	r, _, _ := syscall.SyscallN(comVtableFn(sc2, slotIDXGISwapChain2GetWaitableObject), sc2)
	return r
}

func swapChain3CheckColorSpaceSupport(sc3 uintptr, cs uint32, flags *uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc3, slotIDXGISwapChain3CheckColorSpaceSupport), sc3, uintptr(cs), uintptr(unsafe.Pointer(flags)))
	return uint32(r)
}

func swapChain3SetColorSpace1(sc3 uintptr, cs uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(sc3, slotIDXGISwapChain3SetColorSpace1), sc3, uintptr(cs))
	return uint32(r)
}

func devCreateBuffer(dev uintptr, desc *d3d11BufferDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateBuffer), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateTexture2D(dev uintptr, desc *d3d11Texture2DDesc, initData *d3d11SubresourceData, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateTexture2D), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(initData)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateSRV(dev, res uintptr, desc *d3d11ShaderResourceViewDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateSRV), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateRTV(dev, res uintptr, desc *d3d11RenderTargetViewDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateRTV), dev, res, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateInputLayout(dev uintptr, elems *d3d11InputElementDesc, num uint32, bytecode unsafe.Pointer, size uintptr, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateInputLayout), dev, uintptr(unsafe.Pointer(elems)), uintptr(num), uintptr(bytecode), size, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateVertexShader(dev uintptr, bytecode unsafe.Pointer, size, linkage uintptr, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateVertexShader), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreatePixelShader(dev uintptr, bytecode unsafe.Pointer, size, linkage uintptr, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreatePixelShader), dev, uintptr(bytecode), size, linkage, uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateBlendState(dev uintptr, desc *d3d11BlendDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateBlendState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateDepthStencilState(dev uintptr, desc *d3d11DepthStencilDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateDepthStencilState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateRasterizerState(dev uintptr, desc *d3d11RasterizerDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateRasterizerState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCreateSamplerState(dev uintptr, desc *d3d11SamplerDesc, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCreateSamplerState), dev, uintptr(unsafe.Pointer(desc)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func devCheckFormatSupport(dev uintptr, format uint32, support *uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCheckFormatSupport), dev, uintptr(format), uintptr(unsafe.Pointer(support)))
	return uint32(r)
}

func devCheckFeatureSupport(dev uintptr, feature uint32, data unsafe.Pointer, size uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceCheckFeatureSupport), dev, uintptr(feature), uintptr(data), uintptr(size))
	return uint32(r)
}

func devGetFeatureLevel(dev uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceGetFeatureLevel), dev)
	return uint32(r)
}

func devGetDeviceRemovedReason(dev uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev, slotID3D11DeviceGetDeviceRemovedReason), dev)
	return uint32(r)
}

func dev4RegisterDeviceRemovedEvent(dev4 uintptr, ev windows.Handle, cookie *uint32) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev4, slotID3D11Device4RegisterDeviceRemovedEvent), dev4, uintptr(ev), uintptr(unsafe.Pointer(cookie)))
	return uint32(r)
}

func dev4UnregisterDeviceRemoved(dev4 uintptr, cookie uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(dev4, slotID3D11Device4UnregisterDeviceRemoved), dev4, uintptr(cookie))
}

func dev5CreateFence(dev5 uintptr, initial uint64, flags uint32, iid *windows.GUID, out *uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(dev5, slotID3D11Device5CreateFence), dev5, uintptr(initial), uintptr(flags), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	return uint32(r)
}

func ctxVSSetConstantBuffers(ctx uintptr, start, num uint32, bufs *uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxVSSetConstantBuffers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)))
}

func ctx1VSSetConstantBuffers1(ctx1 uintptr, start, num uint32, bufs *uintptr, firstConst, numConst *uint32) {
	_, _, _ = syscall.SyscallN(
		comVtableFn(ctx1, slotID3D11Ctx1VSSetConstantBuffers1),
		ctx1, uintptr(start), uintptr(num),
		uintptr(unsafe.Pointer(bufs)), uintptr(unsafe.Pointer(firstConst)), uintptr(unsafe.Pointer(numConst)),
	)
}

func ctxPSSetShaderResources(ctx uintptr, start, num uint32, srvs *uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetShaderResources), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(srvs)))
}

func ctxPSSetShader(ctx, ps uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetShader), ctx, ps, 0, 0)
}

func ctxPSSetSamplers(ctx uintptr, start, num uint32, samps *uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxPSSetSamplers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(samps)))
}

func ctxVSSetShader(ctx, vs uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxVSSetShader), ctx, vs, 0, 0)
}

func ctxMap(ctx, res uintptr, subres, mapType, mapFlags uint32, mapped *d3d11MappedSubresource) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxMap), ctx, res, uintptr(subres), uintptr(mapType), uintptr(mapFlags), uintptr(unsafe.Pointer(mapped)))
	return uint32(r)
}

func ctxUnmap(ctx, res uintptr, subres uint32) { //nolint:unparam // preserves D3D11 COM subresource parameter signature
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxUnmap), ctx, res, uintptr(subres))
}

func ctxIASetInputLayout(ctx, il uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetInputLayout), ctx, il)
}

func ctxIASetVertexBuffers(ctx uintptr, start, num uint32, bufs *uintptr, strides, offsets *uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetVertexBuffers), ctx, uintptr(start), uintptr(num), uintptr(unsafe.Pointer(bufs)), uintptr(unsafe.Pointer(strides)), uintptr(unsafe.Pointer(offsets)))
}

func ctxDrawInstanced(ctx uintptr, vcount, icount, startV, startI uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxDrawInstanced), ctx, uintptr(vcount), uintptr(icount), uintptr(startV), uintptr(startI))
}

func ctxIASetPrimitiveTopology(ctx uintptr, topo uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxIASetPrimitiveTopo), ctx, uintptr(topo))
}

func ctxOMSetRenderTargets(ctx uintptr, num uint32, rtvs *uintptr, dsv uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetRenderTargets), ctx, uintptr(num), uintptr(unsafe.Pointer(rtvs)), dsv)
}

func ctxOMSetBlendState(ctx, bs uintptr, factor *[4]float32, sampleMask uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetBlendState), ctx, bs, uintptr(unsafe.Pointer(factor)), uintptr(sampleMask))
}

func ctxOMSetDepthStencilState(ctx, dss uintptr, stencilRef uint32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxOMSetDepthStencil), ctx, dss, uintptr(stencilRef))
}

func ctxRSSetState(ctx, rs uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetState), ctx, rs)
}

func ctxRSSetViewports(ctx uintptr, num uint32, vp *d3d11Viewport) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetViewports), ctx, uintptr(num), uintptr(unsafe.Pointer(vp)))
}

func ctxRSSetScissorRects(ctx uintptr, num uint32, rect *d3d11Rect) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxRSSetScissorRects), ctx, uintptr(num), uintptr(unsafe.Pointer(rect)))
}

func ctxCopySubresourceRegion(ctx, dst uintptr, dstSub, dstX, dstY, dstZ uint32, src uintptr, srcSub uint32, box *d3d11Box) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxCopySubresourceRegion), ctx, dst, uintptr(dstSub), uintptr(dstX), uintptr(dstY), uintptr(dstZ), src, uintptr(srcSub), uintptr(unsafe.Pointer(box)))
}

func ctxUpdateSubresource(ctx, dst uintptr, dstSub uint32, box *d3d11Box, src unsafe.Pointer, srcRowPitch, srcDepthPitch uint32) { //nolint:unparam // preserves D3D11 COM subresource parameter signature
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxUpdateSubresource), ctx, dst, uintptr(dstSub), uintptr(unsafe.Pointer(box)), uintptr(src), uintptr(srcRowPitch), uintptr(srcDepthPitch))
}

func ctxClearRenderTargetView(ctx, rtv uintptr, color *[4]float32) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxClearRenderTargetView), ctx, rtv, uintptr(unsafe.Pointer(color)))
}

func ctxFlush(ctx uintptr) {
	_, _, _ = syscall.SyscallN(comVtableFn(ctx, slotID3D11CtxFlush), ctx)
}

func ctx4Signal(ctx4, fence uintptr, val uint64) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(ctx4, slotID3D11Ctx4Signal), ctx4, fence, uintptr(val))
	return uint32(r)
}

func fenceGetCompletedValue(fence uintptr) uint64 {
	r, _, _ := syscall.SyscallN(comVtableFn(fence, slotID3D11FenceGetCompletedValue), fence)
	return uint64(r)
}

func fenceSetEventOnCompletion(fence uintptr, val uint64, ev uintptr) uint32 {
	r, _, _ := syscall.SyscallN(comVtableFn(fence, slotID3D11FenceSetEventOnCompletion), fence, uintptr(val), ev)
	return uint32(r)
}
