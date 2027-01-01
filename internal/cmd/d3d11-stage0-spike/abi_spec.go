package main

import (
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
)

const abiOracleSnapshotPath = "testdata/abi_oracle_snapshot.json"

//go:embed testdata/abi_oracle_snapshot.json
var embeddedABIOracleFS embed.FS

type abiRequirement uint8

const (
	slotAlways abiRequirement = iota + 1
	slotPathConditional
	slotDeferred
)

func (r abiRequirement) String() string {
	switch r {
	case slotAlways:
		return "always"
	case slotPathConditional:
		return "path_conditional"
	case slotDeferred:
		return "deferred"
	default:
		return "unknown"
	}
}

type comInterfaceSpec struct {
	name        string
	parent      string
	ownMethods  int
	totalSlots  int
	iid         string
	isDComp     bool
	headerGroup string
}

type comMethodSpec struct {
	iface            string
	method           string
	slot             int
	allowed          bool
	requirement      abiRequirement
	oracleVerified   bool
	mayInvokeWndProc bool
	hasScalarFloat   bool
	hasByValStruct   bool
	signature        string
}

func (m comMethodSpec) key() string {
	return m.iface + "." + m.method
}

type structFieldExpect struct {
	Name   string `json:"name"`
	Offset int    `json:"offset"`
}

type structLayoutExpect struct {
	Name   string              `json:"name"`
	Size   int                 `json:"size"`
	Fields []structFieldExpect `json:"fields"`
}

type abiOracleSnapshot struct {
	SchemaVersion int                       `json:"schema_version"`
	OracleStatus  string                    `json:"oracle_status"`
	MSVCVersion   string                    `json:"msvc_version,omitempty"`
	SDKVersion    string                    `json:"sdk_version,omitempty"`
	PointerSize   int                       `json:"pointer_size"`
	Slots         map[string]int            `json:"slots"`
	Structs       map[string]structSnapshot `json:"structs"`
	IIDs          map[string]string         `json:"iids"`
	Constants     map[string]uint64         `json:"constants"`
}

type structSnapshot struct {
	Size    int            `json:"size"`
	Offsets map[string]int `json:"offsets"`
}

// comInterfaces locks the complete inheritance chain used by ADR-133 Stage 0
// and future stages.
var comInterfaces = []comInterfaceSpec{
	{name: "IUnknown", parent: "", ownMethods: 3, totalSlots: 3, iid: "00000000-0000-0000-c000-000000000046", headerGroup: "d3d11"},

	{name: "IDXGIObject", parent: "IUnknown", ownMethods: 4, totalSlots: 7, headerGroup: "d3d11"},
	{name: "IDXGIFactory", parent: "IDXGIObject", ownMethods: 5, totalSlots: 12, headerGroup: "d3d11"},
	{name: "IDXGIFactory1", parent: "IDXGIFactory", ownMethods: 2, totalSlots: 14, headerGroup: "d3d11"},
	{name: "IDXGIFactory2", parent: "IDXGIFactory1", ownMethods: 11, totalSlots: 25, iid: "50c83a1c-e072-4c48-87b0-3630fa36a6d0", headerGroup: "d3d11"},
	{name: "IDXGIFactory3", parent: "IDXGIFactory2", ownMethods: 1, totalSlots: 26, headerGroup: "d3d11"},
	{name: "IDXGIFactory4", parent: "IDXGIFactory3", ownMethods: 2, totalSlots: 28, iid: "1bc6ea02-ef36-464f-bf0c-21ca39e5168a", headerGroup: "d3d11"},
	{name: "IDXGIFactory5", parent: "IDXGIFactory4", ownMethods: 1, totalSlots: 29, headerGroup: "d3d11"},
	{name: "IDXGIFactory6", parent: "IDXGIFactory5", ownMethods: 1, totalSlots: 30, iid: "c1b6694f-ff09-44a9-b03c-77900a0a1d17", headerGroup: "d3d11"},

	{name: "IDXGIAdapter", parent: "IDXGIObject", ownMethods: 3, totalSlots: 10, headerGroup: "d3d11"},
	{name: "IDXGIAdapter1", parent: "IDXGIAdapter", ownMethods: 1, totalSlots: 11, iid: "29038f61-3839-4626-91fd-086879011a05", headerGroup: "d3d11"},
	{name: "IDXGIDevice", parent: "IDXGIObject", ownMethods: 5, totalSlots: 12, iid: "54ec77fa-1377-44e6-8c32-88fd5f44c84c", headerGroup: "d3d11"},

	{name: "IDXGIDeviceSubObject", parent: "IDXGIObject", ownMethods: 1, totalSlots: 8, headerGroup: "d3d11"},
	{name: "IDXGISwapChain", parent: "IDXGIDeviceSubObject", ownMethods: 10, totalSlots: 18, headerGroup: "d3d11"},
	{name: "IDXGISwapChain1", parent: "IDXGISwapChain", ownMethods: 11, totalSlots: 29, iid: "790a45f7-0d42-4876-983a-0a55cfe6f4aa", headerGroup: "d3d11"},
	{name: "IDXGISwapChain2", parent: "IDXGISwapChain1", ownMethods: 7, totalSlots: 36, iid: "a8be2ac4-199f-4946-b331-79599fb98de7", headerGroup: "d3d11"},

	{name: "ID3D10Blob", parent: "IUnknown", ownMethods: 2, totalSlots: 5, headerGroup: "d3d11"},

	{name: "ID3D11Device", parent: "IUnknown", ownMethods: 40, totalSlots: 43, headerGroup: "d3d11"},
	{name: "ID3D11Device1", parent: "ID3D11Device", ownMethods: 7, totalSlots: 50, headerGroup: "d3d11"},
	{name: "ID3D11Device2", parent: "ID3D11Device1", ownMethods: 4, totalSlots: 54, headerGroup: "d3d11"},
	{name: "ID3D11Device3", parent: "ID3D11Device2", ownMethods: 11, totalSlots: 65, headerGroup: "d3d11"},
	{name: "ID3D11Device4", parent: "ID3D11Device3", ownMethods: 2, totalSlots: 67, iid: "8992ab71-02e6-4b8d-ba48-b056dcda42c4", headerGroup: "d3d11"},
	{name: "ID3D11Device5", parent: "ID3D11Device4", ownMethods: 2, totalSlots: 69, iid: "8ffde202-a0e7-45df-9e01-e837801b5ea0", headerGroup: "d3d11"},

	{name: "ID3D11DeviceChild", parent: "IUnknown", ownMethods: 4, totalSlots: 7, headerGroup: "d3d11"},
	{name: "ID3D11Resource", parent: "ID3D11DeviceChild", ownMethods: 3, totalSlots: 10, headerGroup: "d3d11"},
	{name: "ID3D11Texture2D", parent: "ID3D11Resource", ownMethods: 1, totalSlots: 11, iid: "6f15aaf2-d208-4e89-9ab4-489535d34f9c", headerGroup: "d3d11"},
	{name: "ID3D11DeviceContext", parent: "ID3D11DeviceChild", ownMethods: 108, totalSlots: 115, headerGroup: "d3d11"},
	{name: "ID3D11DeviceContext1", parent: "ID3D11DeviceContext", ownMethods: 19, totalSlots: 134, headerGroup: "d3d11"},
	{name: "ID3D11DeviceContext2", parent: "ID3D11DeviceContext1", ownMethods: 10, totalSlots: 144, headerGroup: "d3d11"},
	{name: "ID3D11DeviceContext3", parent: "ID3D11DeviceContext2", ownMethods: 3, totalSlots: 147, headerGroup: "d3d11"},
	{name: "ID3D11DeviceContext4", parent: "ID3D11DeviceContext3", ownMethods: 2, totalSlots: 149, iid: "917600da-f58c-4c33-98d8-3e15b390fa24", headerGroup: "d3d11"},

	{name: "ID3D11Fence", parent: "ID3D11DeviceChild", ownMethods: 3, totalSlots: 10, iid: "affde9d1-1df7-4bb7-8a34-0f46251dab80", headerGroup: "d3d11"},

	{name: "IDCompositionDevice", parent: "IUnknown", ownMethods: 24, totalSlots: 27, iid: "c37ea93a-e7aa-450d-b16f-9746cb0407f3", isDComp: true, headerGroup: "dcomp"},
	{name: "IDCompositionDevice2", parent: "IUnknown", ownMethods: 21, totalSlots: 24, iid: "75f6468d-1b8e-447c-9bc6-75fea80b5b25", isDComp: true, headerGroup: "dcomp"},
	{name: "IDCompositionDesktopDevice", parent: "IDCompositionDevice2", ownMethods: 3, totalSlots: 27, iid: "5f4633fe-1e08-4cb8-8c75-ce24333f5602", isDComp: true, headerGroup: "dcomp"},
	{name: "IDCompositionTarget", parent: "IUnknown", ownMethods: 1, totalSlots: 4, iid: "eacdd04c-117e-4e17-88f4-d1b12b0e3d89", isDComp: true, headerGroup: "dcomp"},
	{name: "IDCompositionVisual", parent: "IUnknown", ownMethods: 17, totalSlots: 20, iid: "4d93059d-097b-4651-9a60-f0f25116e2f3", isDComp: true, headerGroup: "dcomp"},
}

// comABIWhitelist encodes the three-state contract for every method used or
// explicitly deferred/prohibited across ADR-133.
var comABIWhitelist = []comMethodSpec{
	// IUnknown.
	{iface: "IUnknown", method: "QueryInterface", slot: 0, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, REFIID, void**)"},
	{iface: "IUnknown", method: "Release", slot: 2, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "ULONG(this)"},

	// DXGI factory / adapter / device / swapchain.
	{iface: "IDXGIObject", method: "GetParent", slot: 6, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, REFIID, void**)"},
	{iface: "IDXGIFactory", method: "MakeWindowAssociation", slot: 8, allowed: true, requirement: slotDeferred, oracleVerified: true, mayInvokeWndProc: true, signature: "HRESULT(this, HWND, UINT)"},
	{iface: "IDXGIFactory1", method: "EnumAdapters1", slot: 12, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this, UINT, IDXGIAdapter1**)"},
	{iface: "IDXGIFactory2", method: "CreateSwapChainForHwnd", slot: 15, allowed: true, requirement: slotDeferred, oracleVerified: true, mayInvokeWndProc: true, signature: "HRESULT(this, IUnknown*, HWND, const DXGI_SWAP_CHAIN_DESC1*, const DXGI_SWAP_CHAIN_FULLSCREEN_DESC*, IDXGIOutput*, IDXGISwapChain1**)"},
	{iface: "IDXGIFactory2", method: "CreateSwapChainForComposition", slot: 24, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, IUnknown*, const DXGI_SWAP_CHAIN_DESC1*, IDXGIOutput*, IDXGISwapChain1**)"},
	{iface: "IDXGIFactory4", method: "EnumWarpAdapter", slot: 27, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this, REFIID, void**)"},
	{iface: "IDXGIFactory6", method: "EnumAdapterByGpuPreference", slot: 29, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this, UINT, DXGI_GPU_PREFERENCE, REFIID, void**)"},
	{iface: "IDXGIAdapter1", method: "GetDesc1", slot: 10, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, DXGI_ADAPTER_DESC1*)"},
	{iface: "IDXGIDevice", method: "GetAdapter", slot: 7, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, IDXGIAdapter**)"},
	{iface: "IDXGISwapChain", method: "GetBuffer", slot: 9, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, UINT, REFIID, void**)"},
	{iface: "IDXGISwapChain", method: "ResizeBuffers", slot: 13, allowed: true, requirement: slotDeferred, oracleVerified: true, mayInvokeWndProc: true, signature: "HRESULT(this, UINT, UINT, UINT, DXGI_FORMAT, UINT)"},
	{iface: "IDXGISwapChain", method: "GetFrameStatistics", slot: 16, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, DXGI_FRAME_STATISTICS*)"},
	{iface: "IDXGISwapChain", method: "GetLastPresentCount", slot: 17, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, UINT*)"},
	{iface: "IDXGISwapChain1", method: "Present1", slot: 22, allowed: true, requirement: slotDeferred, oracleVerified: true, mayInvokeWndProc: true, signature: "HRESULT(this, UINT, UINT, const DXGI_PRESENT_PARAMETERS*)"},
	{iface: "IDXGISwapChain2", method: "SetMaximumFrameLatency", slot: 31, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, UINT)"},
	{iface: "IDXGISwapChain2", method: "GetFrameLatencyWaitableObject", slot: 33, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HANDLE(this)"},

	// ID3D10Blob.
	{iface: "ID3D10Blob", method: "GetBufferPointer", slot: 3, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "LPVOID(this)"},
	{iface: "ID3D10Blob", method: "GetBufferSize", slot: 4, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "SIZE_T(this)"},

	// ID3D11Device .. ID3D11Device5.
	{iface: "ID3D11Device", method: "CreateBuffer", slot: 3, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_BUFFER_DESC*, const D3D11_SUBRESOURCE_DATA*, ID3D11Buffer**)"},
	{iface: "ID3D11Device", method: "CreateTexture2D", slot: 5, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_TEXTURE2D_DESC*, const D3D11_SUBRESOURCE_DATA*, ID3D11Texture2D**)"},
	{iface: "ID3D11Device", method: "CreateShaderResourceView", slot: 7, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, ID3D11Resource*, const D3D11_SHADER_RESOURCE_VIEW_DESC*, ID3D11ShaderResourceView**)"},
	{iface: "ID3D11Device", method: "CreateRenderTargetView", slot: 9, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, ID3D11Resource*, const D3D11_RENDER_TARGET_VIEW_DESC*, ID3D11RenderTargetView**)"},
	{iface: "ID3D11Device", method: "CreateInputLayout", slot: 11, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_INPUT_ELEMENT_DESC*, UINT, const void*, SIZE_T, ID3D11InputLayout**)"},
	{iface: "ID3D11Device", method: "CreateVertexShader", slot: 12, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const void*, SIZE_T, ID3D11ClassLinkage*, ID3D11VertexShader**)"},
	{iface: "ID3D11Device", method: "CreatePixelShader", slot: 15, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const void*, SIZE_T, ID3D11ClassLinkage*, ID3D11PixelShader**)"},
	{iface: "ID3D11Device", method: "CreateBlendState", slot: 20, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_BLEND_DESC*, ID3D11BlendState**)"},
	{iface: "ID3D11Device", method: "CreateDepthStencilState", slot: 21, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_DEPTH_STENCIL_DESC*, ID3D11DepthStencilState**)"},
	{iface: "ID3D11Device", method: "CreateRasterizerState", slot: 22, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_RASTERIZER_DESC*, ID3D11RasterizerState**)"},
	{iface: "ID3D11Device", method: "CreateSamplerState", slot: 23, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, const D3D11_SAMPLER_DESC*, ID3D11SamplerState**)"},
	{iface: "ID3D11Device", method: "CheckFormatSupport", slot: 29, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, DXGI_FORMAT, UINT*)"},
	{iface: "ID3D11Device", method: "CheckFeatureSupport", slot: 33, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, D3D11_FEATURE, void*, UINT)"},
	{iface: "ID3D11Device", method: "GetFeatureLevel", slot: 37, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "D3D_FEATURE_LEVEL(this)"},
	{iface: "ID3D11Device", method: "GetDeviceRemovedReason", slot: 39, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this)"},
	{iface: "ID3D11Device", method: "GetImmediateContext", slot: 40, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11DeviceContext**)"},
	{iface: "ID3D11Device4", method: "RegisterDeviceRemovedEvent", slot: 65, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, HANDLE, DWORD*)"},
	{iface: "ID3D11Device4", method: "UnregisterDeviceRemoved", slot: 66, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, DWORD)"},
	{iface: "ID3D11Device5", method: "CreateFence", slot: 68, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, UINT64, D3D11_FENCE_FLAG, REFIID, void**)"},

	// ID3D11DeviceContext .. ID3D11DeviceContext4.
	{iface: "ID3D11DeviceContext", method: "VSSetConstantBuffers", slot: 7, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, UINT, ID3D11Buffer* const*)"},
	{iface: "ID3D11DeviceContext", method: "PSSetShaderResources", slot: 8, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, UINT, ID3D11ShaderResourceView* const*)"},
	{iface: "ID3D11DeviceContext", method: "PSSetShader", slot: 9, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11PixelShader*, ID3D11ClassInstance* const*, UINT)"},
	{iface: "ID3D11DeviceContext", method: "PSSetSamplers", slot: 10, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, UINT, ID3D11SamplerState* const*)"},
	{iface: "ID3D11DeviceContext", method: "VSSetShader", slot: 11, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11VertexShader*, ID3D11ClassInstance* const*, UINT)"},
	{iface: "ID3D11DeviceContext", method: "Map", slot: 14, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, ID3D11Resource*, UINT, D3D11_MAP, UINT, D3D11_MAPPED_SUBRESOURCE*)"},
	{iface: "ID3D11DeviceContext", method: "Unmap", slot: 15, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11Resource*, UINT)"},
	{iface: "ID3D11DeviceContext", method: "IASetInputLayout", slot: 17, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11InputLayout*)"},
	{iface: "ID3D11DeviceContext", method: "IASetVertexBuffers", slot: 18, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, UINT, ID3D11Buffer* const*, const UINT*, const UINT*)"},
	{iface: "ID3D11DeviceContext", method: "DrawInstanced", slot: 21, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, UINT, UINT, UINT)"},
	{iface: "ID3D11DeviceContext", method: "IASetPrimitiveTopology", slot: 24, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, D3D11_PRIMITIVE_TOPOLOGY)"},
	{iface: "ID3D11DeviceContext", method: "OMSetRenderTargets", slot: 33, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, ID3D11RenderTargetView* const*, ID3D11DepthStencilView*)"},
	{iface: "ID3D11DeviceContext", method: "OMSetBlendState", slot: 35, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11BlendState*, const FLOAT[4], UINT)"},
	{iface: "ID3D11DeviceContext", method: "OMSetDepthStencilState", slot: 36, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11DepthStencilState*, UINT)"},
	{iface: "ID3D11DeviceContext", method: "RSSetState", slot: 43, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11RasterizerState*)"},
	{iface: "ID3D11DeviceContext", method: "RSSetViewports", slot: 44, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, const D3D11_VIEWPORT*)"},
	{iface: "ID3D11DeviceContext", method: "RSSetScissorRects", slot: 45, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, UINT, const D3D11_RECT*)"},
	{iface: "ID3D11DeviceContext", method: "CopySubresourceRegion", slot: 46, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11Resource*, UINT, UINT, UINT, UINT, ID3D11Resource*, UINT, const D3D11_BOX*)"},
	{iface: "ID3D11DeviceContext", method: "CopyResource", slot: 47, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11Resource*, ID3D11Resource*)"},
	{iface: "ID3D11DeviceContext", method: "UpdateSubresource", slot: 48, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11Resource*, UINT, const D3D11_BOX*, const void*, UINT, UINT)"},
	{iface: "ID3D11DeviceContext", method: "ClearRenderTargetView", slot: 50, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this, ID3D11RenderTargetView*, const FLOAT[4])"},
	{iface: "ID3D11DeviceContext", method: "Flush", slot: 111, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "void(this)"},
	{iface: "ID3D11DeviceContext1", method: "VSSetConstantBuffers1", slot: 119, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "void(this, UINT, UINT, ID3D11Buffer* const*, const UINT*, const UINT*)"},
	{iface: "ID3D11DeviceContext4", method: "Signal", slot: 147, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, ID3D11Fence*, UINT64)"},
	{iface: "ID3D11DeviceContext4", method: "Wait", slot: 148, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, ID3D11Fence*, UINT64)"},

	// ID3D11Fence.
	{iface: "ID3D11Fence", method: "GetCompletedValue", slot: 8, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "UINT64(this)"},
	{iface: "ID3D11Fence", method: "SetEventOnCompletion", slot: 9, allowed: true, requirement: slotAlways, oracleVerified: true, signature: "HRESULT(this, UINT64, HANDLE)"},

	// DirectComposition (v1 and v2/DesktopDevice paths; scalar float methods explicitly forbidden).
	{iface: "IDCompositionDevice", method: "Commit", slot: 3, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this)"},
	{iface: "IDCompositionDevice", method: "CreateTargetForHwnd", slot: 6, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, HWND, BOOL, IDCompositionTarget**)"},
	{iface: "IDCompositionDevice", method: "CreateVisual", slot: 7, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this, IDCompositionVisual**)"},
	{iface: "IDCompositionDesktopDevice", method: "Commit", slot: 3, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this)"},
	{iface: "IDCompositionDesktopDevice", method: "CreateVisual", slot: 6, allowed: true, requirement: slotPathConditional, oracleVerified: true, signature: "HRESULT(this, IDCompositionVisual2**)"},
	{iface: "IDCompositionDesktopDevice", method: "CreateTargetForHwnd", slot: 24, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, HWND, BOOL, IDCompositionTarget**)"},
	{iface: "IDCompositionTarget", method: "SetRoot", slot: 3, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, IDCompositionVisual*)"},
	{iface: "IDCompositionVisual", method: "SetContent", slot: 15, allowed: true, requirement: slotDeferred, oracleVerified: true, signature: "HRESULT(this, IUnknown*)"},
	{iface: "IDCompositionVisual", method: "SetOffsetX", slot: 3, allowed: false, requirement: slotDeferred, oracleVerified: false, hasScalarFloat: true, signature: "HRESULT(this, float) [FORBIDDEN: scalar float]"},
	{iface: "IDCompositionVisual", method: "SetOffsetY", slot: 5, allowed: false, requirement: slotDeferred, oracleVerified: false, hasScalarFloat: true, signature: "HRESULT(this, float) [FORBIDDEN: scalar float]"},
}

// expectedStructs covers all 23 64-bit Windows SDK structs checked across Go,
// C11 Oracle, and the embedded oracle snapshot.
var expectedStructs = []structLayoutExpect{
	{Name: "LUID", Size: 8, Fields: []structFieldExpect{{"LowPart", 0}, {"HighPart", 4}}},
	{Name: "DXGI_ADAPTER_DESC1", Size: 312, Fields: []structFieldExpect{
		{"Description", 0}, {"VendorId", 256}, {"DeviceId", 260}, {"SubSysId", 264}, {"Revision", 268},
		{"DedicatedVideoMemory", 272}, {"DedicatedSystemMemory", 280}, {"SharedSystemMemory", 288},
		{"AdapterLuid", 296}, {"Flags", 304},
	}},
	{Name: "D3D11_FEATURE_DATA_D3D11_OPTIONS", Size: 56, Fields: []structFieldExpect{
		{"OutputMergerLogicOp", 0}, {"UAVOnlyRenderingForcedSampleCount", 4}, {"DiscardAPIsSeenByDriver", 8},
		{"FlagsForUpdateAndCopySeenByDriver", 12}, {"ClearView", 16}, {"CopyWithOverlap", 20},
		{"ConstantBufferPartialUpdate", 24}, {"ConstantBufferOffsetting", 28},
		{"MapNoOverwriteOnDynamicConstantBuffer", 32}, {"MapNoOverwriteOnDynamicBufferSRV", 36},
		{"MultisampleRTVWithForcedSampleCountOne", 40}, {"SAD4ShaderInstructions", 44},
		{"ExtendedDoublesShaderInstructions", 48}, {"ExtendedResourceSharing", 52},
	}},
	{Name: "DXGI_SAMPLE_DESC", Size: 8, Fields: []structFieldExpect{{"Count", 0}, {"Quality", 4}}},
	{Name: "D3D11_BUFFER_DESC", Size: 24, Fields: []structFieldExpect{{"ByteWidth", 0}, {"Usage", 4}, {"BindFlags", 8}, {"CPUAccessFlags", 12}, {"MiscFlags", 16}, {"StructureByteStride", 20}}},
	{Name: "D3D11_TEXTURE2D_DESC", Size: 44, Fields: []structFieldExpect{{"Width", 0}, {"Height", 4}, {"MipLevels", 8}, {"ArraySize", 12}, {"Format", 16}, {"SampleDesc", 20}, {"Usage", 28}, {"BindFlags", 32}, {"CPUAccessFlags", 36}, {"MiscFlags", 40}}},
	{Name: "D3D11_SUBRESOURCE_DATA", Size: 16, Fields: []structFieldExpect{{"pSysMem", 0}, {"SysMemPitch", 8}, {"SysMemSlicePitch", 12}}},
	{Name: "D3D11_MAPPED_SUBRESOURCE", Size: 16, Fields: []structFieldExpect{{"pData", 0}, {"RowPitch", 8}, {"DepthPitch", 12}}},
	{Name: "D3D11_BOX", Size: 24, Fields: []structFieldExpect{{"left", 0}, {"top", 4}, {"front", 8}, {"right", 12}, {"bottom", 16}, {"back", 20}}},
	{Name: "D3D11_VIEWPORT", Size: 24, Fields: []structFieldExpect{{"TopLeftX", 0}, {"TopLeftY", 4}, {"Width", 8}, {"Height", 12}, {"MinDepth", 16}, {"MaxDepth", 20}}},
	{Name: "D3D11_RECT", Size: 16, Fields: []structFieldExpect{{"left", 0}, {"top", 4}, {"right", 8}, {"bottom", 12}}},
	{Name: "D3D11_INPUT_ELEMENT_DESC", Size: 32, Fields: []structFieldExpect{{"SemanticName", 0}, {"SemanticIndex", 8}, {"Format", 12}, {"InputSlot", 16}, {"AlignedByteOffset", 20}, {"InputSlotClass", 24}, {"InstanceDataStepRate", 28}}},
	{Name: "D3D11_RENDER_TARGET_BLEND_DESC", Size: 32, Fields: []structFieldExpect{{"BlendEnable", 0}, {"SrcBlend", 4}, {"DestBlend", 8}, {"BlendOp", 12}, {"SrcBlendAlpha", 16}, {"DestBlendAlpha", 20}, {"BlendOpAlpha", 24}, {"RenderTargetWriteMask", 28}}},
	{Name: "D3D11_BLEND_DESC", Size: 264, Fields: []structFieldExpect{{"AlphaToCoverageEnable", 0}, {"IndependentBlendEnable", 4}, {"RenderTarget", 8}}},
	{Name: "D3D11_RASTERIZER_DESC", Size: 40, Fields: []structFieldExpect{
		{"FillMode", 0}, {"CullMode", 4}, {"FrontCounterClockwise", 8}, {"DepthBias", 12},
		{"DepthBiasClamp", 16}, {"SlopeScaledDepthBias", 20}, {"DepthClipEnable", 24},
		{"ScissorEnable", 28}, {"MultisampleEnable", 32}, {"AntialiasedLineEnable", 36},
	}},
	{Name: "D3D11_DEPTH_STENCILOP_DESC", Size: 16, Fields: []structFieldExpect{{"StencilFailOp", 0}, {"StencilDepthFailOp", 4}, {"StencilPassOp", 8}, {"StencilFunc", 12}}},
	{Name: "D3D11_DEPTH_STENCIL_DESC", Size: 52, Fields: []structFieldExpect{
		{"DepthEnable", 0}, {"DepthWriteMask", 4}, {"DepthFunc", 8}, {"StencilEnable", 12},
		{"StencilReadMask", 16}, {"StencilWriteMask", 17}, {"FrontFace", 20}, {"BackFace", 36},
	}},
	{Name: "D3D11_SAMPLER_DESC", Size: 52, Fields: []structFieldExpect{
		{"Filter", 0}, {"AddressU", 4}, {"AddressV", 8}, {"AddressW", 12}, {"MipLODBias", 16},
		{"MaxAnisotropy", 20}, {"ComparisonFunc", 24}, {"BorderColor", 28}, {"MinLOD", 44}, {"MaxLOD", 48},
	}},
	{Name: "D3D11_SHADER_RESOURCE_VIEW_DESC", Size: 24, Fields: []structFieldExpect{
		{"Format", 0}, {"ViewDimension", 4}, {"Texture2D", 8},
		{"Texture2D.MostDetailedMip", 8}, {"Texture2D.MipLevels", 12},
	}},
	{Name: "D3D11_RENDER_TARGET_VIEW_DESC", Size: 20, Fields: []structFieldExpect{
		{"Format", 0}, {"ViewDimension", 4}, {"Texture2D", 8}, {"Texture2D.MipSlice", 8},
	}},
	{Name: "DXGI_SWAP_CHAIN_DESC1", Size: 48, Fields: []structFieldExpect{
		{"Width", 0}, {"Height", 4}, {"Format", 8}, {"Stereo", 12}, {"SampleDesc", 16},
		{"BufferUsage", 24}, {"BufferCount", 28}, {"Scaling", 32}, {"SwapEffect", 36},
		{"AlphaMode", 40}, {"Flags", 44},
	}},
	{Name: "DXGI_PRESENT_PARAMETERS", Size: 32, Fields: []structFieldExpect{
		{"DirtyRectsCount", 0}, {"pDirtyRects", 8}, {"pScrollRect", 16}, {"pScrollOffset", 24},
	}},
	{Name: "DXGI_FRAME_STATISTICS", Size: 32, Fields: []structFieldExpect{
		{"PresentCount", 0}, {"PresentRefreshCount", 4}, {"SyncRefreshCount", 8},
		{"SyncQPCTime", 16}, {"SyncGPUTime", 24},
	}},
}

var expectedConstants = map[string]uint64{
	"D3D11_CREATE_DEVICE_BGRA_SUPPORT":                   0x20,
	"D3D11_FEATURE_D3D11_OPTIONS":                        5,
	"D3D11_SDK_VERSION":                                  7,
	"D3DCOMPILE_OPTIMIZATION_LEVEL3":                     0x8000,
	"D3DCOMPILER_STRIP_FLAGS_MASK":                       0xB,
	"DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT": 0x40,
	"DXGI_MWA_NO_ALT_ENTER":                              0x2,
	"DXGI_PRESENT_TEST":                                  0x1,
	"DXGI_STATUS_OCCLUDED":                               0x087A0001,
	"DXGI_ERROR_FRAME_STATISTICS_DISJOINT":               0x887A000B,
}

// These are SDK expectations for ADR-137, separate from the Stage 0 spike's
// own COM calls and struct table. Only the MSVC oracle emits measured values.
var displayColorSlots = map[string]int{
	"IDXGIAdapter1.EnumOutputs":              7,
	"IDXGIOutput6.GetDesc1":                  27,
	"IDXGISwapChain3.CheckColorSpaceSupport": 37,
	"IDXGISwapChain3.SetColorSpace1":         38,
}

var displayColorIIDs = map[string]string{
	"IDXGIFactory1":   "770aae78-f26f-4dba-a829-253c83d1b387",
	"IDXGIOutput":     "ae02eedb-c735-4690-8d52-5a8dc20213aa",
	"IDXGIOutput6":    "068346e8-aaec-4b84-add7-137f513f77a1",
	"IDXGISwapChain3": "94d99bdb-f1f8-4ab0-b236-7da0170edab1",
}

var displayColorStructs = map[string]structSnapshot{
	"DXGI_OUTPUT_DESC1": {Size: 152, Offsets: map[string]int{
		"Monitor": 88, "BitsPerColor": 96, "ColorSpace": 100,
		"MinLuminance": 136, "MaxLuminance": 140, "MaxFullFrameLuminance": 144,
	}},
	"DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2": {Size: 36, Offsets: map[string]int{
		"value": 20, "colorEncoding": 24, "bitsPerColorChannel": 28, "activeColorMode": 32,
	}},
	"DISPLAYCONFIG_SDR_WHITE_LEVEL": {Size: 24, Offsets: map[string]int{"SDRWhiteLevel": 20}},
}

var displayColorConstants = map[string]uint64{
	"D3D11_FORMAT_SUPPORT_DISPLAY":                        0x80000,
	"DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709":             0,
	"DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709":             1,
	"DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020":          12,
	"DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT":    1,
	"DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2": 15,
	"DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR":               0,
	"DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG":               1,
	"DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR":               2,
	"DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL":       11,
}

func hasOracleEntry[T any](snapshot, spec map[string]T) bool {
	for name := range spec {
		if _, ok := snapshot[name]; ok {
			return true
		}
	}
	return false
}

func validateDisplayColorABI(snap *abiOracleSnapshot) error {
	// The pre-4C snapshot still covers the whole Stage 0 spike. Accept it
	// only as a unit. The Windows consumers always require all active keys.
	hasCOM := hasOracleEntry(snap.Slots, displayColorSlots) || hasOracleEntry(snap.IIDs, displayColorIIDs)
	hasLayout := hasOracleEntry(snap.Structs, displayColorStructs) || hasOracleEntry(snap.Constants, displayColorConstants)
	if !hasCOM && !hasLayout {
		return nil
	}
	for name, want := range displayColorSlots {
		if got, ok := snap.Slots[name]; !ok || got != want {
			return fmt.Errorf("oracle slot %s missing or incorrect, want %d", name, want)
		}
	}
	for name, want := range displayColorIIDs {
		if got := snap.IIDs[name]; got != want {
			return fmt.Errorf("oracle IID %s = %q, want %q", name, got, want)
		}
	}
	for name, want := range displayColorStructs {
		got := snap.Structs[name]
		if got.Size != want.Size || !maps.Equal(got.Offsets, want.Offsets) {
			return fmt.Errorf("oracle struct %s = %v, want %v", name, got, want)
		}
	}
	for name, want := range displayColorConstants {
		if got, ok := snap.Constants[name]; !ok || got != want {
			return fmt.Errorf("oracle constant %s missing or incorrect, want %#x", name, want)
		}
	}
	return nil
}

func loadEmbeddedABIOracleSnapshot() (*abiOracleSnapshot, error) {
	raw, err := fs.ReadFile(embeddedABIOracleFS, abiOracleSnapshotPath)
	if err != nil {
		return nil, fmt.Errorf("read embedded %s: %w", abiOracleSnapshotPath, err)
	}
	var snap abiOracleSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, fmt.Errorf("decode embedded %s: %w", abiOracleSnapshotPath, err)
	}
	return &snap, nil
}

func validateABIOracleSnapshot(snap *abiOracleSnapshot, allowPending bool) error {
	if snap.SchemaVersion != 1 {
		return fmt.Errorf("oracle schema_version %d != 1", snap.SchemaVersion)
	}
	if snap.PointerSize != 8 {
		return fmt.Errorf("oracle pointer_size %d != 8", snap.PointerSize)
	}
	switch snap.OracleStatus {
	case "msvc_verified":
		if snap.MSVCVersion == "" {
			return errors.New("oracle snapshot msvc_version must be non-empty when oracle_status is msvc_verified")
		}
		if snap.SDKVersion == "" {
			return errors.New("oracle snapshot sdk_version must be non-empty when oracle_status is msvc_verified")
		}
	case "pending_msvc_ci":
		if !allowPending {
			return fmt.Errorf("oracle_status is %q; require \"msvc_verified\" (set AMBI_ALLOW_PENDING_ABI_ORACLE=1 only for pre-CI local checks)", snap.OracleStatus)
		}
	default:
		return fmt.Errorf("invalid oracle_status %q", snap.OracleStatus)
	}
	for _, m := range comABIWhitelist {
		if !m.allowed || !m.oracleVerified {
			continue
		}
		got, ok := snap.Slots[m.key()]
		if !ok {
			return fmt.Errorf("oracle snapshot missing slot %s", m.key())
		}
		if got != m.slot {
			return fmt.Errorf("oracle slot %s = %d, want %d", m.key(), got, m.slot)
		}
	}
	for _, st := range expectedStructs {
		got, ok := snap.Structs[st.Name]
		if !ok {
			return fmt.Errorf("oracle snapshot missing struct %s", st.Name)
		}
		if got.Size != st.Size {
			return fmt.Errorf("oracle struct %s size = %d, want %d", st.Name, got.Size, st.Size)
		}
		for _, f := range st.Fields {
			off, ok := got.Offsets[f.Name]
			if !ok {
				return fmt.Errorf("oracle struct %s missing field %s", st.Name, f.Name)
			}
			if off != f.Offset {
				return fmt.Errorf("oracle struct %s.%s offset = %d, want %d", st.Name, f.Name, off, f.Offset)
			}
		}
	}
	for _, iface := range comInterfaces {
		if iface.iid == "" {
			continue
		}
		got, ok := snap.IIDs[iface.name]
		if !ok {
			return fmt.Errorf("oracle snapshot missing IID for %s", iface.name)
		}
		if got != iface.iid {
			return fmt.Errorf("oracle IID %s = %q, want %q", iface.name, got, iface.iid)
		}
	}
	for name, want := range expectedConstants {
		got, ok := snap.Constants[name]
		if !ok {
			return fmt.Errorf("oracle snapshot missing constant %s", name)
		}
		if got != want {
			return fmt.Errorf("oracle constant %s = %#x, want %#x", name, got, want)
		}
	}
	return validateDisplayColorABI(snap)
}

func validateRequiredSlotHits(report *SpikeReport, requireDComp bool) error {
	if report == nil {
		return errors.New("nil SpikeReport")
	}
	for _, m := range comABIWhitelist {
		if !m.allowed || m.requirement != slotAlways {
			continue
		}
		if report.SlotHits[m.key()] <= 0 {
			return fmt.Errorf("always-required slot %s was not hit", m.key())
		}
	}
	switch report.AdapterEnumPath {
	case "factory6_gpu_preference":
		if report.SlotHits["IDXGIFactory6.EnumAdapterByGpuPreference"] <= 0 {
			return fmt.Errorf("adapter path %q did not hit EnumAdapterByGpuPreference", report.AdapterEnumPath)
		}
	case "factory1_enum_adapters1":
		if report.SlotHits["IDXGIFactory1.EnumAdapters1"] <= 0 {
			return fmt.Errorf("adapter path %q did not hit EnumAdapters1", report.AdapterEnumPath)
		}
	case "factory4_warp_adapter":
		if report.SlotHits["IDXGIFactory4.EnumWarpAdapter"] <= 0 {
			return fmt.Errorf("adapter path %q did not hit EnumWarpAdapter", report.AdapterEnumPath)
		}
	case "null_adapter_warp":
		// D3D11CreateDevice(NULL, D3D_DRIVER_TYPE_WARP) fallback.
	default:
		return fmt.Errorf("unknown AdapterEnumPath %q", report.AdapterEnumPath)
	}
	switch report.DCompPath {
	case "v1":
		for _, k := range []string{"IDCompositionDevice.CreateVisual", "IDCompositionDevice.Commit"} {
			if report.SlotHits[k] <= 0 {
				return fmt.Errorf("dcomp path v1 did not hit %s", k)
			}
		}
	case "v2_desktop_device":
		for _, k := range []string{"IDCompositionDesktopDevice.CreateVisual", "IDCompositionDesktopDevice.Commit"} {
			if report.SlotHits[k] <= 0 {
				return fmt.Errorf("dcomp path v2_desktop_device did not hit %s", k)
			}
		}
	case "unavailable_headless":
		if requireDComp {
			return errors.New("dcomp path unavailable_headless forbidden when requireDComp is true")
		}
	default:
		return fmt.Errorf("unknown DCompPath %q", report.DCompPath)
	}
	return nil
}

func sortedAlwaysRequiredSlotKeys() []string {
	out := make([]string, 0, len(comABIWhitelist))
	for _, m := range comABIWhitelist {
		if m.allowed && m.requirement == slotAlways {
			out = append(out, m.key())
		}
	}
	slices.SortFunc(out, cmp.Compare)
	return out
}
