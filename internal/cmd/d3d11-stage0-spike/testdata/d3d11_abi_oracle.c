/*
 * MSVC C11 ABI oracle for CCD, DXGI, D3D10Blob, D3D11..D3D11.4, and D3DCompiler.
 * Do NOT define INITGUID before <windows.h>; link dxguid.lib uuid.lib on x64.
 * Cross-compile with /std:c11 /c for amd64_arm64 to run all static assertions.
 */
#define CINTERFACE
#define COBJMACROS

#include <assert.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <windows.h>
#include <d3d11_4.h>
#include <dxgi1_6.h>
#include <d3dcompiler.h>

_Static_assert(sizeof(void*) == 8, "64-bit target required");

#define SLOT(Iface, Method) (offsetof(Iface##Vtbl, Method) / sizeof(void*))

/* Compile-time interface vtable slot checks. */
_Static_assert(SLOT(IUnknown, QueryInterface) == 0, "IUnknown.QueryInterface");
_Static_assert(SLOT(IUnknown, Release) == 2, "IUnknown.Release");

_Static_assert(SLOT(IDXGIObject, GetParent) == 6, "IDXGIObject.GetParent");
_Static_assert(SLOT(IDXGIFactory, MakeWindowAssociation) == 8, "IDXGIFactory.MakeWindowAssociation");
_Static_assert(SLOT(IDXGIFactory1, EnumAdapters1) == 12, "IDXGIFactory1.EnumAdapters1");
_Static_assert(SLOT(IDXGIFactory2, CreateSwapChainForHwnd) == 15, "IDXGIFactory2.CreateSwapChainForHwnd");
_Static_assert(SLOT(IDXGIFactory2, CreateSwapChainForComposition) == 24, "IDXGIFactory2.CreateSwapChainForComposition");
_Static_assert(SLOT(IDXGIFactory4, EnumWarpAdapter) == 27, "IDXGIFactory4.EnumWarpAdapter");
_Static_assert(SLOT(IDXGIFactory6, EnumAdapterByGpuPreference) == 29, "IDXGIFactory6.EnumAdapterByGpuPreference");
_Static_assert(SLOT(IDXGIAdapter1, GetDesc1) == 10, "IDXGIAdapter1.GetDesc1");
_Static_assert(SLOT(IDXGIDevice, GetAdapter) == 7, "IDXGIDevice.GetAdapter");
_Static_assert(SLOT(IDXGISwapChain, GetBuffer) == 9, "IDXGISwapChain.GetBuffer");
_Static_assert(SLOT(IDXGISwapChain, ResizeBuffers) == 13, "IDXGISwapChain.ResizeBuffers");
_Static_assert(SLOT(IDXGISwapChain, GetFrameStatistics) == 16, "IDXGISwapChain.GetFrameStatistics");
_Static_assert(SLOT(IDXGISwapChain, GetLastPresentCount) == 17, "IDXGISwapChain.GetLastPresentCount");
_Static_assert(SLOT(IDXGISwapChain1, Present1) == 22, "IDXGISwapChain1.Present1");
_Static_assert(SLOT(IDXGISwapChain2, SetMaximumFrameLatency) == 31, "IDXGISwapChain2.SetMaximumFrameLatency");
_Static_assert(SLOT(IDXGISwapChain2, GetFrameLatencyWaitableObject) == 33, "IDXGISwapChain2.GetFrameLatencyWaitableObject");

_Static_assert(SLOT(IDXGIAdapter1, EnumOutputs) == 7, "IDXGIAdapter1.EnumOutputs");
_Static_assert(SLOT(IDXGIOutput6, GetDesc1) == 27, "IDXGIOutput6.GetDesc1");
_Static_assert(SLOT(IDXGISwapChain3, CheckColorSpaceSupport) == 37, "IDXGISwapChain3.CheckColorSpaceSupport");
_Static_assert(SLOT(IDXGISwapChain3, SetColorSpace1) == 38, "IDXGISwapChain3.SetColorSpace1");

_Static_assert(SLOT(ID3D10Blob, GetBufferPointer) == 3, "ID3D10Blob.GetBufferPointer");
_Static_assert(SLOT(ID3D10Blob, GetBufferSize) == 4, "ID3D10Blob.GetBufferSize");

_Static_assert(SLOT(ID3D11Device, CreateBuffer) == 3, "ID3D11Device.CreateBuffer");
_Static_assert(SLOT(ID3D11Device, CreateTexture2D) == 5, "ID3D11Device.CreateTexture2D");
_Static_assert(SLOT(ID3D11Device, CreateShaderResourceView) == 7, "ID3D11Device.CreateShaderResourceView");
_Static_assert(SLOT(ID3D11Device, CreateRenderTargetView) == 9, "ID3D11Device.CreateRenderTargetView");
_Static_assert(SLOT(ID3D11Device, CreateInputLayout) == 11, "ID3D11Device.CreateInputLayout");
_Static_assert(SLOT(ID3D11Device, CreateVertexShader) == 12, "ID3D11Device.CreateVertexShader");
_Static_assert(SLOT(ID3D11Device, CreatePixelShader) == 15, "ID3D11Device.CreatePixelShader");
_Static_assert(SLOT(ID3D11Device, CreateBlendState) == 20, "ID3D11Device.CreateBlendState");
_Static_assert(SLOT(ID3D11Device, CreateDepthStencilState) == 21, "ID3D11Device.CreateDepthStencilState");
_Static_assert(SLOT(ID3D11Device, CreateRasterizerState) == 22, "ID3D11Device.CreateRasterizerState");
_Static_assert(SLOT(ID3D11Device, CreateSamplerState) == 23, "ID3D11Device.CreateSamplerState");
_Static_assert(SLOT(ID3D11Device, CheckFormatSupport) == 29, "ID3D11Device.CheckFormatSupport");
_Static_assert(SLOT(ID3D11Device, CheckFeatureSupport) == 33, "ID3D11Device.CheckFeatureSupport");
_Static_assert(SLOT(ID3D11Device, GetFeatureLevel) == 37, "ID3D11Device.GetFeatureLevel");
_Static_assert(SLOT(ID3D11Device, GetDeviceRemovedReason) == 39, "ID3D11Device.GetDeviceRemovedReason");
_Static_assert(SLOT(ID3D11Device, GetImmediateContext) == 40, "ID3D11Device.GetImmediateContext");
_Static_assert(SLOT(ID3D11Device4, RegisterDeviceRemovedEvent) == 65, "ID3D11Device4.RegisterDeviceRemovedEvent");
_Static_assert(SLOT(ID3D11Device4, UnregisterDeviceRemoved) == 66, "ID3D11Device4.UnregisterDeviceRemoved");
_Static_assert(SLOT(ID3D11Device5, CreateFence) == 68, "ID3D11Device5.CreateFence");

_Static_assert(SLOT(ID3D11DeviceContext, VSSetConstantBuffers) == 7, "ID3D11DeviceContext.VSSetConstantBuffers");
_Static_assert(SLOT(ID3D11DeviceContext, PSSetShaderResources) == 8, "ID3D11DeviceContext.PSSetShaderResources");
_Static_assert(SLOT(ID3D11DeviceContext, PSSetShader) == 9, "ID3D11DeviceContext.PSSetShader");
_Static_assert(SLOT(ID3D11DeviceContext, PSSetSamplers) == 10, "ID3D11DeviceContext.PSSetSamplers");
_Static_assert(SLOT(ID3D11DeviceContext, VSSetShader) == 11, "ID3D11DeviceContext.VSSetShader");
_Static_assert(SLOT(ID3D11DeviceContext, Map) == 14, "ID3D11DeviceContext.Map");
_Static_assert(SLOT(ID3D11DeviceContext, Unmap) == 15, "ID3D11DeviceContext.Unmap");
_Static_assert(SLOT(ID3D11DeviceContext, IASetInputLayout) == 17, "ID3D11DeviceContext.IASetInputLayout");
_Static_assert(SLOT(ID3D11DeviceContext, IASetVertexBuffers) == 18, "ID3D11DeviceContext.IASetVertexBuffers");
_Static_assert(SLOT(ID3D11DeviceContext, DrawInstanced) == 21, "ID3D11DeviceContext.DrawInstanced");
_Static_assert(SLOT(ID3D11DeviceContext, IASetPrimitiveTopology) == 24, "ID3D11DeviceContext.IASetPrimitiveTopology");
_Static_assert(SLOT(ID3D11DeviceContext, OMSetRenderTargets) == 33, "ID3D11DeviceContext.OMSetRenderTargets");
_Static_assert(SLOT(ID3D11DeviceContext, OMSetBlendState) == 35, "ID3D11DeviceContext.OMSetBlendState");
_Static_assert(SLOT(ID3D11DeviceContext, OMSetDepthStencilState) == 36, "ID3D11DeviceContext.OMSetDepthStencilState");
_Static_assert(SLOT(ID3D11DeviceContext, RSSetState) == 43, "ID3D11DeviceContext.RSSetState");
_Static_assert(SLOT(ID3D11DeviceContext, RSSetViewports) == 44, "ID3D11DeviceContext.RSSetViewports");
_Static_assert(SLOT(ID3D11DeviceContext, RSSetScissorRects) == 45, "ID3D11DeviceContext.RSSetScissorRects");
_Static_assert(SLOT(ID3D11DeviceContext, CopySubresourceRegion) == 46, "ID3D11DeviceContext.CopySubresourceRegion");
_Static_assert(SLOT(ID3D11DeviceContext, CopyResource) == 47, "ID3D11DeviceContext.CopyResource");
_Static_assert(SLOT(ID3D11DeviceContext, UpdateSubresource) == 48, "ID3D11DeviceContext.UpdateSubresource");
_Static_assert(SLOT(ID3D11DeviceContext, ClearRenderTargetView) == 50, "ID3D11DeviceContext.ClearRenderTargetView");
_Static_assert(SLOT(ID3D11DeviceContext, Flush) == 111, "ID3D11DeviceContext.Flush");
_Static_assert(SLOT(ID3D11DeviceContext1, VSSetConstantBuffers1) == 119, "ID3D11DeviceContext1.VSSetConstantBuffers1");
_Static_assert(SLOT(ID3D11DeviceContext4, Signal) == 147, "ID3D11DeviceContext4.Signal");
_Static_assert(SLOT(ID3D11DeviceContext4, Wait) == 148, "ID3D11DeviceContext4.Wait");

_Static_assert(SLOT(ID3D11Fence, GetCompletedValue) == 8, "ID3D11Fence.GetCompletedValue");
_Static_assert(SLOT(ID3D11Fence, SetEventOnCompletion) == 9, "ID3D11Fence.SetEventOnCompletion");

/* Compile-time struct layout assertions for all used fields. */
#define CHECK_FIELD(S, F, Off) _Static_assert(offsetof(S, F) == (Off), #S "." #F)

_Static_assert(sizeof(LUID) == 8, "LUID size");
CHECK_FIELD(LUID, LowPart, 0);
CHECK_FIELD(LUID, HighPart, 4);

_Static_assert(sizeof(DXGI_ADAPTER_DESC1) == 312, "DXGI_ADAPTER_DESC1 size");
CHECK_FIELD(DXGI_ADAPTER_DESC1, Description, 0);
CHECK_FIELD(DXGI_ADAPTER_DESC1, VendorId, 256);
CHECK_FIELD(DXGI_ADAPTER_DESC1, DeviceId, 260);
CHECK_FIELD(DXGI_ADAPTER_DESC1, SubSysId, 264);
CHECK_FIELD(DXGI_ADAPTER_DESC1, Revision, 268);
CHECK_FIELD(DXGI_ADAPTER_DESC1, DedicatedVideoMemory, 272);
CHECK_FIELD(DXGI_ADAPTER_DESC1, DedicatedSystemMemory, 280);
CHECK_FIELD(DXGI_ADAPTER_DESC1, SharedSystemMemory, 288);
CHECK_FIELD(DXGI_ADAPTER_DESC1, AdapterLuid, 296);
CHECK_FIELD(DXGI_ADAPTER_DESC1, Flags, 304);

_Static_assert(sizeof(D3D11_FEATURE_DATA_D3D11_OPTIONS) == 56, "D3D11_FEATURE_DATA_D3D11_OPTIONS size");
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, OutputMergerLogicOp, 0);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, UAVOnlyRenderingForcedSampleCount, 4);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, DiscardAPIsSeenByDriver, 8);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, FlagsForUpdateAndCopySeenByDriver, 12);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, ClearView, 16);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, CopyWithOverlap, 20);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, ConstantBufferPartialUpdate, 24);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, ConstantBufferOffsetting, 28);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, MapNoOverwriteOnDynamicConstantBuffer, 32);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, MapNoOverwriteOnDynamicBufferSRV, 36);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, MultisampleRTVWithForcedSampleCountOne, 40);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, SAD4ShaderInstructions, 44);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, ExtendedDoublesShaderInstructions, 48);
CHECK_FIELD(D3D11_FEATURE_DATA_D3D11_OPTIONS, ExtendedResourceSharing, 52);

_Static_assert(sizeof(DXGI_SAMPLE_DESC) == 8, "DXGI_SAMPLE_DESC size");
CHECK_FIELD(DXGI_SAMPLE_DESC, Count, 0);
CHECK_FIELD(DXGI_SAMPLE_DESC, Quality, 4);

_Static_assert(sizeof(D3D11_BUFFER_DESC) == 24, "D3D11_BUFFER_DESC size");
CHECK_FIELD(D3D11_BUFFER_DESC, ByteWidth, 0);
CHECK_FIELD(D3D11_BUFFER_DESC, Usage, 4);
CHECK_FIELD(D3D11_BUFFER_DESC, BindFlags, 8);
CHECK_FIELD(D3D11_BUFFER_DESC, CPUAccessFlags, 12);
CHECK_FIELD(D3D11_BUFFER_DESC, MiscFlags, 16);
CHECK_FIELD(D3D11_BUFFER_DESC, StructureByteStride, 20);

_Static_assert(sizeof(D3D11_TEXTURE2D_DESC) == 44, "D3D11_TEXTURE2D_DESC size");
CHECK_FIELD(D3D11_TEXTURE2D_DESC, Width, 0);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, Height, 4);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, MipLevels, 8);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, ArraySize, 12);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, Format, 16);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, SampleDesc, 20);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, Usage, 28);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, BindFlags, 32);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, CPUAccessFlags, 36);
CHECK_FIELD(D3D11_TEXTURE2D_DESC, MiscFlags, 40);

_Static_assert(sizeof(D3D11_SUBRESOURCE_DATA) == 16, "D3D11_SUBRESOURCE_DATA size");
CHECK_FIELD(D3D11_SUBRESOURCE_DATA, pSysMem, 0);
CHECK_FIELD(D3D11_SUBRESOURCE_DATA, SysMemPitch, 8);
CHECK_FIELD(D3D11_SUBRESOURCE_DATA, SysMemSlicePitch, 12);

_Static_assert(sizeof(D3D11_MAPPED_SUBRESOURCE) == 16, "D3D11_MAPPED_SUBRESOURCE size");
CHECK_FIELD(D3D11_MAPPED_SUBRESOURCE, pData, 0);
CHECK_FIELD(D3D11_MAPPED_SUBRESOURCE, RowPitch, 8);
CHECK_FIELD(D3D11_MAPPED_SUBRESOURCE, DepthPitch, 12);

_Static_assert(sizeof(D3D11_BOX) == 24, "D3D11_BOX size");
CHECK_FIELD(D3D11_BOX, left, 0);
CHECK_FIELD(D3D11_BOX, top, 4);
CHECK_FIELD(D3D11_BOX, front, 8);
CHECK_FIELD(D3D11_BOX, right, 12);
CHECK_FIELD(D3D11_BOX, bottom, 16);
CHECK_FIELD(D3D11_BOX, back, 20);

_Static_assert(sizeof(D3D11_VIEWPORT) == 24, "D3D11_VIEWPORT size");
CHECK_FIELD(D3D11_VIEWPORT, TopLeftX, 0);
CHECK_FIELD(D3D11_VIEWPORT, TopLeftY, 4);
CHECK_FIELD(D3D11_VIEWPORT, Width, 8);
CHECK_FIELD(D3D11_VIEWPORT, Height, 12);
CHECK_FIELD(D3D11_VIEWPORT, MinDepth, 16);
CHECK_FIELD(D3D11_VIEWPORT, MaxDepth, 20);

_Static_assert(sizeof(D3D11_RECT) == 16, "D3D11_RECT size");
CHECK_FIELD(D3D11_RECT, left, 0);
CHECK_FIELD(D3D11_RECT, top, 4);
CHECK_FIELD(D3D11_RECT, right, 8);
CHECK_FIELD(D3D11_RECT, bottom, 12);

_Static_assert(sizeof(D3D11_INPUT_ELEMENT_DESC) == 32, "D3D11_INPUT_ELEMENT_DESC size");
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, SemanticName, 0);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, SemanticIndex, 8);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, Format, 12);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, InputSlot, 16);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, AlignedByteOffset, 20);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, InputSlotClass, 24);
CHECK_FIELD(D3D11_INPUT_ELEMENT_DESC, InstanceDataStepRate, 28);

_Static_assert(sizeof(D3D11_RENDER_TARGET_BLEND_DESC) == 32, "D3D11_RENDER_TARGET_BLEND_DESC size");
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, BlendEnable, 0);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, SrcBlend, 4);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, DestBlend, 8);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, BlendOp, 12);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, SrcBlendAlpha, 16);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, DestBlendAlpha, 20);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, BlendOpAlpha, 24);
CHECK_FIELD(D3D11_RENDER_TARGET_BLEND_DESC, RenderTargetWriteMask, 28);

_Static_assert(sizeof(D3D11_BLEND_DESC) == 264, "D3D11_BLEND_DESC size");
CHECK_FIELD(D3D11_BLEND_DESC, AlphaToCoverageEnable, 0);
CHECK_FIELD(D3D11_BLEND_DESC, IndependentBlendEnable, 4);
CHECK_FIELD(D3D11_BLEND_DESC, RenderTarget, 8);

_Static_assert(sizeof(D3D11_RASTERIZER_DESC) == 40, "D3D11_RASTERIZER_DESC size");
CHECK_FIELD(D3D11_RASTERIZER_DESC, FillMode, 0);
CHECK_FIELD(D3D11_RASTERIZER_DESC, CullMode, 4);
CHECK_FIELD(D3D11_RASTERIZER_DESC, FrontCounterClockwise, 8);
CHECK_FIELD(D3D11_RASTERIZER_DESC, DepthBias, 12);
CHECK_FIELD(D3D11_RASTERIZER_DESC, DepthBiasClamp, 16);
CHECK_FIELD(D3D11_RASTERIZER_DESC, SlopeScaledDepthBias, 20);
CHECK_FIELD(D3D11_RASTERIZER_DESC, DepthClipEnable, 24);
CHECK_FIELD(D3D11_RASTERIZER_DESC, ScissorEnable, 28);
CHECK_FIELD(D3D11_RASTERIZER_DESC, MultisampleEnable, 32);
CHECK_FIELD(D3D11_RASTERIZER_DESC, AntialiasedLineEnable, 36);

_Static_assert(sizeof(D3D11_DEPTH_STENCILOP_DESC) == 16, "D3D11_DEPTH_STENCILOP_DESC size");
CHECK_FIELD(D3D11_DEPTH_STENCILOP_DESC, StencilFailOp, 0);
CHECK_FIELD(D3D11_DEPTH_STENCILOP_DESC, StencilDepthFailOp, 4);
CHECK_FIELD(D3D11_DEPTH_STENCILOP_DESC, StencilPassOp, 8);
CHECK_FIELD(D3D11_DEPTH_STENCILOP_DESC, StencilFunc, 12);

_Static_assert(sizeof(D3D11_DEPTH_STENCIL_DESC) == 52, "D3D11_DEPTH_STENCIL_DESC size");
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, DepthEnable, 0);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, DepthWriteMask, 4);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, DepthFunc, 8);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, StencilEnable, 12);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, StencilReadMask, 16);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, StencilWriteMask, 17);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, FrontFace, 20);
CHECK_FIELD(D3D11_DEPTH_STENCIL_DESC, BackFace, 36);

_Static_assert(sizeof(D3D11_SAMPLER_DESC) == 52, "D3D11_SAMPLER_DESC size");
CHECK_FIELD(D3D11_SAMPLER_DESC, Filter, 0);
CHECK_FIELD(D3D11_SAMPLER_DESC, AddressU, 4);
CHECK_FIELD(D3D11_SAMPLER_DESC, AddressV, 8);
CHECK_FIELD(D3D11_SAMPLER_DESC, AddressW, 12);
CHECK_FIELD(D3D11_SAMPLER_DESC, MipLODBias, 16);
CHECK_FIELD(D3D11_SAMPLER_DESC, MaxAnisotropy, 20);
CHECK_FIELD(D3D11_SAMPLER_DESC, ComparisonFunc, 24);
CHECK_FIELD(D3D11_SAMPLER_DESC, BorderColor, 28);
CHECK_FIELD(D3D11_SAMPLER_DESC, MinLOD, 44);
CHECK_FIELD(D3D11_SAMPLER_DESC, MaxLOD, 48);

_Static_assert(sizeof(D3D11_SHADER_RESOURCE_VIEW_DESC) == 24, "D3D11_SHADER_RESOURCE_VIEW_DESC size");
CHECK_FIELD(D3D11_SHADER_RESOURCE_VIEW_DESC, Format, 0);
CHECK_FIELD(D3D11_SHADER_RESOURCE_VIEW_DESC, ViewDimension, 4);
CHECK_FIELD(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D, 8);
CHECK_FIELD(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D.MostDetailedMip, 8);
CHECK_FIELD(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D.MipLevels, 12);

_Static_assert(sizeof(D3D11_RENDER_TARGET_VIEW_DESC) == 20, "D3D11_RENDER_TARGET_VIEW_DESC size");
CHECK_FIELD(D3D11_RENDER_TARGET_VIEW_DESC, Format, 0);
CHECK_FIELD(D3D11_RENDER_TARGET_VIEW_DESC, ViewDimension, 4);
CHECK_FIELD(D3D11_RENDER_TARGET_VIEW_DESC, Texture2D, 8);
CHECK_FIELD(D3D11_RENDER_TARGET_VIEW_DESC, Texture2D.MipSlice, 8);

_Static_assert(sizeof(DXGI_SWAP_CHAIN_DESC1) == 48, "DXGI_SWAP_CHAIN_DESC1 size");
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Width, 0);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Height, 4);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Format, 8);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Stereo, 12);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, SampleDesc, 16);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, BufferUsage, 24);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, BufferCount, 28);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Scaling, 32);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, SwapEffect, 36);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, AlphaMode, 40);
CHECK_FIELD(DXGI_SWAP_CHAIN_DESC1, Flags, 44);

_Static_assert(sizeof(DXGI_PRESENT_PARAMETERS) == 32, "DXGI_PRESENT_PARAMETERS size");
CHECK_FIELD(DXGI_PRESENT_PARAMETERS, DirtyRectsCount, 0);
CHECK_FIELD(DXGI_PRESENT_PARAMETERS, pDirtyRects, 8);
CHECK_FIELD(DXGI_PRESENT_PARAMETERS, pScrollRect, 16);
CHECK_FIELD(DXGI_PRESENT_PARAMETERS, pScrollOffset, 24);

_Static_assert(sizeof(DXGI_FRAME_STATISTICS) == 32, "DXGI_FRAME_STATISTICS size");
CHECK_FIELD(DXGI_FRAME_STATISTICS, PresentCount, 0);
CHECK_FIELD(DXGI_FRAME_STATISTICS, PresentRefreshCount, 4);
CHECK_FIELD(DXGI_FRAME_STATISTICS, SyncRefreshCount, 8);
CHECK_FIELD(DXGI_FRAME_STATISTICS, SyncQPCTime, 16);
CHECK_FIELD(DXGI_FRAME_STATISTICS, SyncGPUTime, 24);

_Static_assert(sizeof(DXGI_OUTPUT_DESC1) == 152, "DXGI_OUTPUT_DESC1 size");
CHECK_FIELD(DXGI_OUTPUT_DESC1, Monitor, 88);
CHECK_FIELD(DXGI_OUTPUT_DESC1, BitsPerColor, 96);
CHECK_FIELD(DXGI_OUTPUT_DESC1, ColorSpace, 100);
CHECK_FIELD(DXGI_OUTPUT_DESC1, MinLuminance, 136);
CHECK_FIELD(DXGI_OUTPUT_DESC1, MaxLuminance, 140);
CHECK_FIELD(DXGI_OUTPUT_DESC1, MaxFullFrameLuminance, 144);

_Static_assert(sizeof(DISPLAYCONFIG_DEVICE_INFO_HEADER) == 20, "DISPLAYCONFIG_DEVICE_INFO_HEADER size");
CHECK_FIELD(DISPLAYCONFIG_DEVICE_INFO_HEADER, type, 0);
CHECK_FIELD(DISPLAYCONFIG_DEVICE_INFO_HEADER, size, 4);
CHECK_FIELD(DISPLAYCONFIG_DEVICE_INFO_HEADER, adapterId, 8);
CHECK_FIELD(DISPLAYCONFIG_DEVICE_INFO_HEADER, id, 16);

_Static_assert(sizeof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2) == 36, "DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2 size");
CHECK_FIELD(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, header, 0);
CHECK_FIELD(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, value, 20);
CHECK_FIELD(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, colorEncoding, 24);
CHECK_FIELD(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, bitsPerColorChannel, 28);
CHECK_FIELD(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, activeColorMode, 32);

_Static_assert(sizeof(DISPLAYCONFIG_SDR_WHITE_LEVEL) == 24, "DISPLAYCONFIG_SDR_WHITE_LEVEL size");
CHECK_FIELD(DISPLAYCONFIG_SDR_WHITE_LEVEL, header, 0);
CHECK_FIELD(DISPLAYCONFIG_SDR_WHITE_LEVEL, SDRWhiteLevel, 20);

/* Critical SDK constants. */
_Static_assert(D3D11_FORMAT_SUPPORT_DISPLAY == 0x80000, "D3D11_FORMAT_SUPPORT_DISPLAY");
_Static_assert(DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709 == 0, "DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709");
_Static_assert(DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709 == 1, "DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709");
_Static_assert(DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020 == 12, "DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020");
_Static_assert(DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT == 1, "DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT");
_Static_assert(DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2 == 15, "DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2");
_Static_assert(DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR == 0, "DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR");
_Static_assert(DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG == 1, "DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG");
_Static_assert(DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR == 2, "DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR");
_Static_assert(DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL == 11, "DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL");
_Static_assert(D3D11_CREATE_DEVICE_BGRA_SUPPORT == 0x20, "D3D11_CREATE_DEVICE_BGRA_SUPPORT");
_Static_assert(D3D11_FEATURE_D3D11_OPTIONS == 5, "D3D11_FEATURE_D3D11_OPTIONS");
_Static_assert(D3D11_SDK_VERSION == 7, "D3D11_SDK_VERSION");
_Static_assert(D3DCOMPILE_OPTIMIZATION_LEVEL3 == 0x8000, "D3DCOMPILE_OPTIMIZATION_LEVEL3");
_Static_assert((D3DCOMPILER_STRIP_DEBUG_INFO | D3DCOMPILER_STRIP_REFLECTION_DATA | D3DCOMPILER_STRIP_PRIVATE_DATA) == 0xB, "D3DCOMPILER_STRIP_FLAGS_MASK");
_Static_assert(DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT == 0x40, "DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT");
_Static_assert(DXGI_MWA_NO_ALT_ENTER == 0x2, "DXGI_MWA_NO_ALT_ENTER");
_Static_assert(DXGI_PRESENT_TEST == 0x1, "DXGI_PRESENT_TEST");
_Static_assert(DXGI_STATUS_OCCLUDED == 0x087A0001, "DXGI_STATUS_OCCLUDED");
_Static_assert((uint32_t)DXGI_ERROR_FRAME_STATISTICS_DISJOINT == 0x887A000Bu, "DXGI_ERROR_FRAME_STATISTICS_DISJOINT");

/* Compile-time function pointer signature checks for whitelisted COM methods and DLL exports. */
#define CHECK_VTBL_SIG(Iface, Method, ExpectedFnType) \
	_Static_assert(_Generic(((Iface##Vtbl*)0)->Method, ExpectedFnType: 1, default: 0), #Iface "." #Method " signature mismatch")

#define CHECK_EXPORT_SIG(Fn, ExpectedFnType) \
	_Static_assert(_Generic(&Fn, ExpectedFnType: 1, default: 0), #Fn " export signature mismatch")

CHECK_EXPORT_SIG(D3D11CreateDevice, HRESULT (WINAPI *)(IDXGIAdapter*, D3D_DRIVER_TYPE, HMODULE, UINT, const D3D_FEATURE_LEVEL*, UINT, UINT, ID3D11Device**, D3D_FEATURE_LEVEL*, ID3D11DeviceContext**));
CHECK_EXPORT_SIG(CreateDXGIFactory1, HRESULT (WINAPI *)(REFIID, void**));
CHECK_EXPORT_SIG(CreateDXGIFactory2, HRESULT (WINAPI *)(UINT, REFIID, void**));
CHECK_EXPORT_SIG(D3DCompile, HRESULT (WINAPI *)(LPCVOID, SIZE_T, LPCSTR, const D3D_SHADER_MACRO*, ID3DInclude*, LPCSTR, LPCSTR, UINT, UINT, ID3DBlob**, ID3DBlob**));
CHECK_EXPORT_SIG(D3DStripShader, HRESULT (WINAPI *)(LPCVOID, SIZE_T, UINT, ID3DBlob**));

CHECK_VTBL_SIG(IUnknown, QueryInterface, HRESULT (STDMETHODCALLTYPE *)(IUnknown*, REFIID, void**));
CHECK_VTBL_SIG(IUnknown, Release, ULONG (STDMETHODCALLTYPE *)(IUnknown*));

CHECK_VTBL_SIG(IDXGIObject, GetParent, HRESULT (STDMETHODCALLTYPE *)(IDXGIObject*, REFIID, void**));
CHECK_VTBL_SIG(IDXGIFactory, MakeWindowAssociation, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory*, HWND, UINT));
CHECK_VTBL_SIG(IDXGIFactory1, EnumAdapters1, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory1*, UINT, IDXGIAdapter1**));
CHECK_VTBL_SIG(IDXGIFactory2, CreateSwapChainForHwnd, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory2*, IUnknown*, HWND, const DXGI_SWAP_CHAIN_DESC1*, const DXGI_SWAP_CHAIN_FULLSCREEN_DESC*, IDXGIOutput*, IDXGISwapChain1**));
CHECK_VTBL_SIG(IDXGIFactory2, CreateSwapChainForComposition, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory2*, IUnknown*, const DXGI_SWAP_CHAIN_DESC1*, IDXGIOutput*, IDXGISwapChain1**));
CHECK_VTBL_SIG(IDXGIFactory4, EnumWarpAdapter, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory4*, REFIID, void**));
CHECK_VTBL_SIG(IDXGIFactory6, EnumAdapterByGpuPreference, HRESULT (STDMETHODCALLTYPE *)(IDXGIFactory6*, UINT, DXGI_GPU_PREFERENCE, REFIID, void**));
CHECK_VTBL_SIG(IDXGIAdapter1, GetDesc1, HRESULT (STDMETHODCALLTYPE *)(IDXGIAdapter1*, DXGI_ADAPTER_DESC1*));
CHECK_VTBL_SIG(IDXGIDevice, GetAdapter, HRESULT (STDMETHODCALLTYPE *)(IDXGIDevice*, IDXGIAdapter**));
CHECK_VTBL_SIG(IDXGISwapChain, GetBuffer, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain*, UINT, REFIID, void**));
CHECK_VTBL_SIG(IDXGISwapChain, ResizeBuffers, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain*, UINT, UINT, UINT, DXGI_FORMAT, UINT));
CHECK_VTBL_SIG(IDXGISwapChain, GetFrameStatistics, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain*, DXGI_FRAME_STATISTICS*));
CHECK_VTBL_SIG(IDXGISwapChain, GetLastPresentCount, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain*, UINT*));
CHECK_VTBL_SIG(IDXGISwapChain1, Present1, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain1*, UINT, UINT, const DXGI_PRESENT_PARAMETERS*));
CHECK_VTBL_SIG(IDXGISwapChain2, SetMaximumFrameLatency, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain2*, UINT));
CHECK_VTBL_SIG(IDXGISwapChain2, GetFrameLatencyWaitableObject, HANDLE (STDMETHODCALLTYPE *)(IDXGISwapChain2*));

CHECK_VTBL_SIG(IDXGIAdapter1, EnumOutputs, HRESULT (STDMETHODCALLTYPE *)(IDXGIAdapter1*, UINT, IDXGIOutput**));
CHECK_VTBL_SIG(IDXGIOutput6, GetDesc1, HRESULT (STDMETHODCALLTYPE *)(IDXGIOutput6*, DXGI_OUTPUT_DESC1*));
CHECK_VTBL_SIG(IDXGISwapChain3, CheckColorSpaceSupport, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain3*, DXGI_COLOR_SPACE_TYPE, UINT*));
CHECK_VTBL_SIG(IDXGISwapChain3, SetColorSpace1, HRESULT (STDMETHODCALLTYPE *)(IDXGISwapChain3*, DXGI_COLOR_SPACE_TYPE));

CHECK_VTBL_SIG(ID3D10Blob, GetBufferPointer, LPVOID (STDMETHODCALLTYPE *)(ID3D10Blob*));
CHECK_VTBL_SIG(ID3D10Blob, GetBufferSize, SIZE_T (STDMETHODCALLTYPE *)(ID3D10Blob*));

CHECK_VTBL_SIG(ID3D11Device, CreateBuffer, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_BUFFER_DESC*, const D3D11_SUBRESOURCE_DATA*, ID3D11Buffer**));
CHECK_VTBL_SIG(ID3D11Device, CreateTexture2D, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_TEXTURE2D_DESC*, const D3D11_SUBRESOURCE_DATA*, ID3D11Texture2D**));
CHECK_VTBL_SIG(ID3D11Device, CreateShaderResourceView, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, ID3D11Resource*, const D3D11_SHADER_RESOURCE_VIEW_DESC*, ID3D11ShaderResourceView**));
CHECK_VTBL_SIG(ID3D11Device, CreateRenderTargetView, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, ID3D11Resource*, const D3D11_RENDER_TARGET_VIEW_DESC*, ID3D11RenderTargetView**));
CHECK_VTBL_SIG(ID3D11Device, CreateInputLayout, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_INPUT_ELEMENT_DESC*, UINT, const void*, SIZE_T, ID3D11InputLayout**));
CHECK_VTBL_SIG(ID3D11Device, CreateVertexShader, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const void*, SIZE_T, ID3D11ClassLinkage*, ID3D11VertexShader**));
CHECK_VTBL_SIG(ID3D11Device, CreatePixelShader, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const void*, SIZE_T, ID3D11ClassLinkage*, ID3D11PixelShader**));
CHECK_VTBL_SIG(ID3D11Device, CreateBlendState, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_BLEND_DESC*, ID3D11BlendState**));
CHECK_VTBL_SIG(ID3D11Device, CreateDepthStencilState, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_DEPTH_STENCIL_DESC*, ID3D11DepthStencilState**));
CHECK_VTBL_SIG(ID3D11Device, CreateRasterizerState, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_RASTERIZER_DESC*, ID3D11RasterizerState**));
CHECK_VTBL_SIG(ID3D11Device, CreateSamplerState, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, const D3D11_SAMPLER_DESC*, ID3D11SamplerState**));
CHECK_VTBL_SIG(ID3D11Device, CheckFormatSupport, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, DXGI_FORMAT, UINT*));
CHECK_VTBL_SIG(ID3D11Device, CheckFeatureSupport, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*, D3D11_FEATURE, void*, UINT));
CHECK_VTBL_SIG(ID3D11Device, GetFeatureLevel, D3D_FEATURE_LEVEL (STDMETHODCALLTYPE *)(ID3D11Device*));
CHECK_VTBL_SIG(ID3D11Device, GetDeviceRemovedReason, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device*));
CHECK_VTBL_SIG(ID3D11Device, GetImmediateContext, void (STDMETHODCALLTYPE *)(ID3D11Device*, ID3D11DeviceContext**));
CHECK_VTBL_SIG(ID3D11Device4, RegisterDeviceRemovedEvent, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device4*, HANDLE, DWORD*));
CHECK_VTBL_SIG(ID3D11Device4, UnregisterDeviceRemoved, void (STDMETHODCALLTYPE *)(ID3D11Device4*, DWORD));
CHECK_VTBL_SIG(ID3D11Device5, CreateFence, HRESULT (STDMETHODCALLTYPE *)(ID3D11Device5*, UINT64, D3D11_FENCE_FLAG, REFIID, void**));

CHECK_VTBL_SIG(ID3D11DeviceContext, VSSetConstantBuffers, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, UINT, ID3D11Buffer *const *));
CHECK_VTBL_SIG(ID3D11DeviceContext, PSSetShaderResources, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, UINT, ID3D11ShaderResourceView *const *));
CHECK_VTBL_SIG(ID3D11DeviceContext, PSSetShader, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11PixelShader*, ID3D11ClassInstance *const *, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, PSSetSamplers, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, UINT, ID3D11SamplerState *const *));
CHECK_VTBL_SIG(ID3D11DeviceContext, VSSetShader, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11VertexShader*, ID3D11ClassInstance *const *, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, Map, HRESULT (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11Resource*, UINT, D3D11_MAP, UINT, D3D11_MAPPED_SUBRESOURCE*));
CHECK_VTBL_SIG(ID3D11DeviceContext, Unmap, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11Resource*, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, IASetInputLayout, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11InputLayout*));
CHECK_VTBL_SIG(ID3D11DeviceContext, IASetVertexBuffers, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, UINT, ID3D11Buffer *const *, const UINT*, const UINT*));
CHECK_VTBL_SIG(ID3D11DeviceContext, DrawInstanced, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, UINT, UINT, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, IASetPrimitiveTopology, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, D3D11_PRIMITIVE_TOPOLOGY));
CHECK_VTBL_SIG(ID3D11DeviceContext, OMSetRenderTargets, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, ID3D11RenderTargetView *const *, ID3D11DepthStencilView*));
CHECK_VTBL_SIG(ID3D11DeviceContext, OMSetBlendState, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11BlendState*, const FLOAT*, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, OMSetDepthStencilState, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11DepthStencilState*, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, RSSetState, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11RasterizerState*));
CHECK_VTBL_SIG(ID3D11DeviceContext, RSSetViewports, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, const D3D11_VIEWPORT*));
CHECK_VTBL_SIG(ID3D11DeviceContext, RSSetScissorRects, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, UINT, const D3D11_RECT*));
CHECK_VTBL_SIG(ID3D11DeviceContext, CopySubresourceRegion, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11Resource*, UINT, UINT, UINT, UINT, ID3D11Resource*, UINT, const D3D11_BOX*));
CHECK_VTBL_SIG(ID3D11DeviceContext, CopyResource, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11Resource*, ID3D11Resource*));
CHECK_VTBL_SIG(ID3D11DeviceContext, UpdateSubresource, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11Resource*, UINT, const D3D11_BOX*, const void*, UINT, UINT));
CHECK_VTBL_SIG(ID3D11DeviceContext, ClearRenderTargetView, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*, ID3D11RenderTargetView*, const FLOAT*));
CHECK_VTBL_SIG(ID3D11DeviceContext, Flush, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext*));
CHECK_VTBL_SIG(ID3D11DeviceContext1, VSSetConstantBuffers1, void (STDMETHODCALLTYPE *)(ID3D11DeviceContext1*, UINT, UINT, ID3D11Buffer *const *, const UINT*, const UINT*));
CHECK_VTBL_SIG(ID3D11DeviceContext4, Signal, HRESULT (STDMETHODCALLTYPE *)(ID3D11DeviceContext4*, ID3D11Fence*, UINT64));
CHECK_VTBL_SIG(ID3D11DeviceContext4, Wait, HRESULT (STDMETHODCALLTYPE *)(ID3D11DeviceContext4*, ID3D11Fence*, UINT64));

CHECK_VTBL_SIG(ID3D11Fence, GetCompletedValue, UINT64 (STDMETHODCALLTYPE *)(ID3D11Fence*));
CHECK_VTBL_SIG(ID3D11Fence, SetEventOnCompletion, HRESULT (STDMETHODCALLTYPE *)(ID3D11Fence*, UINT64, HANDLE));

static void print_guid(const char* name, const GUID* g, int trailing_comma) {
	printf("    \"%s\": \"%08lx-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x\"%s\n",
		name,
		(unsigned long)g->Data1,
		(unsigned)g->Data2,
		(unsigned)g->Data3,
		(unsigned)g->Data4[0], (unsigned)g->Data4[1],
		(unsigned)g->Data4[2], (unsigned)g->Data4[3],
		(unsigned)g->Data4[4], (unsigned)g->Data4[5],
		(unsigned)g->Data4[6], (unsigned)g->Data4[7],
		trailing_comma ? "," : "");
}

int main(void) {
	printf("{\n");
	printf("  \"pointer_size\": %zu,\n", sizeof(void*));
	printf("  \"slots\": {\n");
	printf("    \"IUnknown.QueryInterface\": %zu,\n", SLOT(IUnknown, QueryInterface));
	printf("    \"IUnknown.Release\": %zu,\n", SLOT(IUnknown, Release));
	printf("    \"IDXGIObject.GetParent\": %zu,\n", SLOT(IDXGIObject, GetParent));
	printf("    \"IDXGIFactory.MakeWindowAssociation\": %zu,\n", SLOT(IDXGIFactory, MakeWindowAssociation));
	printf("    \"IDXGIFactory1.EnumAdapters1\": %zu,\n", SLOT(IDXGIFactory1, EnumAdapters1));
	printf("    \"IDXGIFactory2.CreateSwapChainForHwnd\": %zu,\n", SLOT(IDXGIFactory2, CreateSwapChainForHwnd));
	printf("    \"IDXGIFactory2.CreateSwapChainForComposition\": %zu,\n", SLOT(IDXGIFactory2, CreateSwapChainForComposition));
	printf("    \"IDXGIFactory4.EnumWarpAdapter\": %zu,\n", SLOT(IDXGIFactory4, EnumWarpAdapter));
	printf("    \"IDXGIFactory6.EnumAdapterByGpuPreference\": %zu,\n", SLOT(IDXGIFactory6, EnumAdapterByGpuPreference));
	printf("    \"IDXGIAdapter1.GetDesc1\": %zu,\n", SLOT(IDXGIAdapter1, GetDesc1));
	printf("    \"IDXGIDevice.GetAdapter\": %zu,\n", SLOT(IDXGIDevice, GetAdapter));
	printf("    \"IDXGISwapChain.GetBuffer\": %zu,\n", SLOT(IDXGISwapChain, GetBuffer));
	printf("    \"IDXGISwapChain.ResizeBuffers\": %zu,\n", SLOT(IDXGISwapChain, ResizeBuffers));
	printf("    \"IDXGISwapChain.GetFrameStatistics\": %zu,\n", SLOT(IDXGISwapChain, GetFrameStatistics));
	printf("    \"IDXGISwapChain.GetLastPresentCount\": %zu,\n", SLOT(IDXGISwapChain, GetLastPresentCount));
	printf("    \"IDXGISwapChain1.Present1\": %zu,\n", SLOT(IDXGISwapChain1, Present1));
	printf("    \"IDXGISwapChain2.SetMaximumFrameLatency\": %zu,\n", SLOT(IDXGISwapChain2, SetMaximumFrameLatency));
	printf("    \"IDXGISwapChain2.GetFrameLatencyWaitableObject\": %zu,\n", SLOT(IDXGISwapChain2, GetFrameLatencyWaitableObject));
	printf("    \"IDXGIAdapter1.EnumOutputs\": %zu,\n", SLOT(IDXGIAdapter1, EnumOutputs));
	printf("    \"IDXGIOutput6.GetDesc1\": %zu,\n", SLOT(IDXGIOutput6, GetDesc1));
	printf("    \"IDXGISwapChain3.CheckColorSpaceSupport\": %zu,\n", SLOT(IDXGISwapChain3, CheckColorSpaceSupport));
	printf("    \"IDXGISwapChain3.SetColorSpace1\": %zu,\n", SLOT(IDXGISwapChain3, SetColorSpace1));
	printf("    \"ID3D10Blob.GetBufferPointer\": %zu,\n", SLOT(ID3D10Blob, GetBufferPointer));
	printf("    \"ID3D10Blob.GetBufferSize\": %zu,\n", SLOT(ID3D10Blob, GetBufferSize));
	printf("    \"ID3D11Device.CreateBuffer\": %zu,\n", SLOT(ID3D11Device, CreateBuffer));
	printf("    \"ID3D11Device.CreateTexture2D\": %zu,\n", SLOT(ID3D11Device, CreateTexture2D));
	printf("    \"ID3D11Device.CreateShaderResourceView\": %zu,\n", SLOT(ID3D11Device, CreateShaderResourceView));
	printf("    \"ID3D11Device.CreateRenderTargetView\": %zu,\n", SLOT(ID3D11Device, CreateRenderTargetView));
	printf("    \"ID3D11Device.CreateInputLayout\": %zu,\n", SLOT(ID3D11Device, CreateInputLayout));
	printf("    \"ID3D11Device.CreateVertexShader\": %zu,\n", SLOT(ID3D11Device, CreateVertexShader));
	printf("    \"ID3D11Device.CreatePixelShader\": %zu,\n", SLOT(ID3D11Device, CreatePixelShader));
	printf("    \"ID3D11Device.CreateBlendState\": %zu,\n", SLOT(ID3D11Device, CreateBlendState));
	printf("    \"ID3D11Device.CreateDepthStencilState\": %zu,\n", SLOT(ID3D11Device, CreateDepthStencilState));
	printf("    \"ID3D11Device.CreateRasterizerState\": %zu,\n", SLOT(ID3D11Device, CreateRasterizerState));
	printf("    \"ID3D11Device.CreateSamplerState\": %zu,\n", SLOT(ID3D11Device, CreateSamplerState));
	printf("    \"ID3D11Device.CheckFormatSupport\": %zu,\n", SLOT(ID3D11Device, CheckFormatSupport));
	printf("    \"ID3D11Device.CheckFeatureSupport\": %zu,\n", SLOT(ID3D11Device, CheckFeatureSupport));
	printf("    \"ID3D11Device.GetFeatureLevel\": %zu,\n", SLOT(ID3D11Device, GetFeatureLevel));
	printf("    \"ID3D11Device.GetDeviceRemovedReason\": %zu,\n", SLOT(ID3D11Device, GetDeviceRemovedReason));
	printf("    \"ID3D11Device.GetImmediateContext\": %zu,\n", SLOT(ID3D11Device, GetImmediateContext));
	printf("    \"ID3D11Device4.RegisterDeviceRemovedEvent\": %zu,\n", SLOT(ID3D11Device4, RegisterDeviceRemovedEvent));
	printf("    \"ID3D11Device4.UnregisterDeviceRemoved\": %zu,\n", SLOT(ID3D11Device4, UnregisterDeviceRemoved));
	printf("    \"ID3D11Device5.CreateFence\": %zu,\n", SLOT(ID3D11Device5, CreateFence));
	printf("    \"ID3D11DeviceContext.VSSetConstantBuffers\": %zu,\n", SLOT(ID3D11DeviceContext, VSSetConstantBuffers));
	printf("    \"ID3D11DeviceContext.PSSetShaderResources\": %zu,\n", SLOT(ID3D11DeviceContext, PSSetShaderResources));
	printf("    \"ID3D11DeviceContext.PSSetShader\": %zu,\n", SLOT(ID3D11DeviceContext, PSSetShader));
	printf("    \"ID3D11DeviceContext.PSSetSamplers\": %zu,\n", SLOT(ID3D11DeviceContext, PSSetSamplers));
	printf("    \"ID3D11DeviceContext.VSSetShader\": %zu,\n", SLOT(ID3D11DeviceContext, VSSetShader));
	printf("    \"ID3D11DeviceContext.Map\": %zu,\n", SLOT(ID3D11DeviceContext, Map));
	printf("    \"ID3D11DeviceContext.Unmap\": %zu,\n", SLOT(ID3D11DeviceContext, Unmap));
	printf("    \"ID3D11DeviceContext.IASetInputLayout\": %zu,\n", SLOT(ID3D11DeviceContext, IASetInputLayout));
	printf("    \"ID3D11DeviceContext.IASetVertexBuffers\": %zu,\n", SLOT(ID3D11DeviceContext, IASetVertexBuffers));
	printf("    \"ID3D11DeviceContext.DrawInstanced\": %zu,\n", SLOT(ID3D11DeviceContext, DrawInstanced));
	printf("    \"ID3D11DeviceContext.IASetPrimitiveTopology\": %zu,\n", SLOT(ID3D11DeviceContext, IASetPrimitiveTopology));
	printf("    \"ID3D11DeviceContext.OMSetRenderTargets\": %zu,\n", SLOT(ID3D11DeviceContext, OMSetRenderTargets));
	printf("    \"ID3D11DeviceContext.OMSetBlendState\": %zu,\n", SLOT(ID3D11DeviceContext, OMSetBlendState));
	printf("    \"ID3D11DeviceContext.OMSetDepthStencilState\": %zu,\n", SLOT(ID3D11DeviceContext, OMSetDepthStencilState));
	printf("    \"ID3D11DeviceContext.RSSetState\": %zu,\n", SLOT(ID3D11DeviceContext, RSSetState));
	printf("    \"ID3D11DeviceContext.RSSetViewports\": %zu,\n", SLOT(ID3D11DeviceContext, RSSetViewports));
	printf("    \"ID3D11DeviceContext.RSSetScissorRects\": %zu,\n", SLOT(ID3D11DeviceContext, RSSetScissorRects));
	printf("    \"ID3D11DeviceContext.CopySubresourceRegion\": %zu,\n", SLOT(ID3D11DeviceContext, CopySubresourceRegion));
	printf("    \"ID3D11DeviceContext.CopyResource\": %zu,\n", SLOT(ID3D11DeviceContext, CopyResource));
	printf("    \"ID3D11DeviceContext.UpdateSubresource\": %zu,\n", SLOT(ID3D11DeviceContext, UpdateSubresource));
	printf("    \"ID3D11DeviceContext.ClearRenderTargetView\": %zu,\n", SLOT(ID3D11DeviceContext, ClearRenderTargetView));
	printf("    \"ID3D11DeviceContext.Flush\": %zu,\n", SLOT(ID3D11DeviceContext, Flush));
	printf("    \"ID3D11DeviceContext1.VSSetConstantBuffers1\": %zu,\n", SLOT(ID3D11DeviceContext1, VSSetConstantBuffers1));
	printf("    \"ID3D11DeviceContext4.Signal\": %zu,\n", SLOT(ID3D11DeviceContext4, Signal));
	printf("    \"ID3D11DeviceContext4.Wait\": %zu,\n", SLOT(ID3D11DeviceContext4, Wait));
	printf("    \"ID3D11Fence.GetCompletedValue\": %zu,\n", SLOT(ID3D11Fence, GetCompletedValue));
	printf("    \"ID3D11Fence.SetEventOnCompletion\": %zu\n", SLOT(ID3D11Fence, SetEventOnCompletion));
	printf("  },\n");

	printf("  \"structs\": {\n");
	printf("    \"LUID\": {\"size\": %zu, \"offsets\": {\"LowPart\": %zu, \"HighPart\": %zu}},\n",
		sizeof(LUID), offsetof(LUID, LowPart), offsetof(LUID, HighPart));
	printf("    \"DXGI_ADAPTER_DESC1\": {\"size\": %zu, \"offsets\": {\"Description\": %zu, \"VendorId\": %zu, \"DeviceId\": %zu, \"SubSysId\": %zu, \"Revision\": %zu, \"DedicatedVideoMemory\": %zu, \"DedicatedSystemMemory\": %zu, \"SharedSystemMemory\": %zu, \"AdapterLuid\": %zu, \"Flags\": %zu}},\n",
		sizeof(DXGI_ADAPTER_DESC1),
		offsetof(DXGI_ADAPTER_DESC1, Description), offsetof(DXGI_ADAPTER_DESC1, VendorId),
		offsetof(DXGI_ADAPTER_DESC1, DeviceId), offsetof(DXGI_ADAPTER_DESC1, SubSysId),
		offsetof(DXGI_ADAPTER_DESC1, Revision), offsetof(DXGI_ADAPTER_DESC1, DedicatedVideoMemory),
		offsetof(DXGI_ADAPTER_DESC1, DedicatedSystemMemory), offsetof(DXGI_ADAPTER_DESC1, SharedSystemMemory),
		offsetof(DXGI_ADAPTER_DESC1, AdapterLuid), offsetof(DXGI_ADAPTER_DESC1, Flags));
	printf("    \"D3D11_FEATURE_DATA_D3D11_OPTIONS\": {\"size\": %zu, \"offsets\": {\"OutputMergerLogicOp\": %zu, \"UAVOnlyRenderingForcedSampleCount\": %zu, \"DiscardAPIsSeenByDriver\": %zu, \"FlagsForUpdateAndCopySeenByDriver\": %zu, \"ClearView\": %zu, \"CopyWithOverlap\": %zu, \"ConstantBufferPartialUpdate\": %zu, \"ConstantBufferOffsetting\": %zu, \"MapNoOverwriteOnDynamicConstantBuffer\": %zu, \"MapNoOverwriteOnDynamicBufferSRV\": %zu, \"MultisampleRTVWithForcedSampleCountOne\": %zu, \"SAD4ShaderInstructions\": %zu, \"ExtendedDoublesShaderInstructions\": %zu, \"ExtendedResourceSharing\": %zu}},\n",
		sizeof(D3D11_FEATURE_DATA_D3D11_OPTIONS),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, OutputMergerLogicOp),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, UAVOnlyRenderingForcedSampleCount),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, DiscardAPIsSeenByDriver),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, FlagsForUpdateAndCopySeenByDriver),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, ClearView),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, CopyWithOverlap),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, ConstantBufferPartialUpdate),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, ConstantBufferOffsetting),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, MapNoOverwriteOnDynamicConstantBuffer),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, MapNoOverwriteOnDynamicBufferSRV),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, MultisampleRTVWithForcedSampleCountOne),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, SAD4ShaderInstructions),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, ExtendedDoublesShaderInstructions),
		offsetof(D3D11_FEATURE_DATA_D3D11_OPTIONS, ExtendedResourceSharing));
	printf("    \"DXGI_SAMPLE_DESC\": {\"size\": %zu, \"offsets\": {\"Count\": %zu, \"Quality\": %zu}},\n",
		sizeof(DXGI_SAMPLE_DESC), offsetof(DXGI_SAMPLE_DESC, Count), offsetof(DXGI_SAMPLE_DESC, Quality));
	printf("    \"D3D11_BUFFER_DESC\": {\"size\": %zu, \"offsets\": {\"ByteWidth\": %zu, \"Usage\": %zu, \"BindFlags\": %zu, \"CPUAccessFlags\": %zu, \"MiscFlags\": %zu, \"StructureByteStride\": %zu}},\n",
		sizeof(D3D11_BUFFER_DESC), offsetof(D3D11_BUFFER_DESC, ByteWidth), offsetof(D3D11_BUFFER_DESC, Usage),
		offsetof(D3D11_BUFFER_DESC, BindFlags), offsetof(D3D11_BUFFER_DESC, CPUAccessFlags),
		offsetof(D3D11_BUFFER_DESC, MiscFlags), offsetof(D3D11_BUFFER_DESC, StructureByteStride));
	printf("    \"D3D11_TEXTURE2D_DESC\": {\"size\": %zu, \"offsets\": {\"Width\": %zu, \"Height\": %zu, \"MipLevels\": %zu, \"ArraySize\": %zu, \"Format\": %zu, \"SampleDesc\": %zu, \"Usage\": %zu, \"BindFlags\": %zu, \"CPUAccessFlags\": %zu, \"MiscFlags\": %zu}},\n",
		sizeof(D3D11_TEXTURE2D_DESC), offsetof(D3D11_TEXTURE2D_DESC, Width), offsetof(D3D11_TEXTURE2D_DESC, Height),
		offsetof(D3D11_TEXTURE2D_DESC, MipLevels), offsetof(D3D11_TEXTURE2D_DESC, ArraySize),
		offsetof(D3D11_TEXTURE2D_DESC, Format), offsetof(D3D11_TEXTURE2D_DESC, SampleDesc),
		offsetof(D3D11_TEXTURE2D_DESC, Usage), offsetof(D3D11_TEXTURE2D_DESC, BindFlags),
		offsetof(D3D11_TEXTURE2D_DESC, CPUAccessFlags), offsetof(D3D11_TEXTURE2D_DESC, MiscFlags));
	printf("    \"D3D11_SUBRESOURCE_DATA\": {\"size\": %zu, \"offsets\": {\"pSysMem\": %zu, \"SysMemPitch\": %zu, \"SysMemSlicePitch\": %zu}},\n",
		sizeof(D3D11_SUBRESOURCE_DATA), offsetof(D3D11_SUBRESOURCE_DATA, pSysMem),
		offsetof(D3D11_SUBRESOURCE_DATA, SysMemPitch), offsetof(D3D11_SUBRESOURCE_DATA, SysMemSlicePitch));
	printf("    \"D3D11_MAPPED_SUBRESOURCE\": {\"size\": %zu, \"offsets\": {\"pData\": %zu, \"RowPitch\": %zu, \"DepthPitch\": %zu}},\n",
		sizeof(D3D11_MAPPED_SUBRESOURCE), offsetof(D3D11_MAPPED_SUBRESOURCE, pData),
		offsetof(D3D11_MAPPED_SUBRESOURCE, RowPitch), offsetof(D3D11_MAPPED_SUBRESOURCE, DepthPitch));
	printf("    \"D3D11_BOX\": {\"size\": %zu, \"offsets\": {\"left\": %zu, \"top\": %zu, \"front\": %zu, \"right\": %zu, \"bottom\": %zu, \"back\": %zu}},\n",
		sizeof(D3D11_BOX), offsetof(D3D11_BOX, left), offsetof(D3D11_BOX, top), offsetof(D3D11_BOX, front),
		offsetof(D3D11_BOX, right), offsetof(D3D11_BOX, bottom), offsetof(D3D11_BOX, back));
	printf("    \"D3D11_VIEWPORT\": {\"size\": %zu, \"offsets\": {\"TopLeftX\": %zu, \"TopLeftY\": %zu, \"Width\": %zu, \"Height\": %zu, \"MinDepth\": %zu, \"MaxDepth\": %zu}},\n",
		sizeof(D3D11_VIEWPORT), offsetof(D3D11_VIEWPORT, TopLeftX), offsetof(D3D11_VIEWPORT, TopLeftY),
		offsetof(D3D11_VIEWPORT, Width), offsetof(D3D11_VIEWPORT, Height),
		offsetof(D3D11_VIEWPORT, MinDepth), offsetof(D3D11_VIEWPORT, MaxDepth));
	printf("    \"D3D11_RECT\": {\"size\": %zu, \"offsets\": {\"left\": %zu, \"top\": %zu, \"right\": %zu, \"bottom\": %zu}},\n",
		sizeof(D3D11_RECT), offsetof(D3D11_RECT, left), offsetof(D3D11_RECT, top),
		offsetof(D3D11_RECT, right), offsetof(D3D11_RECT, bottom));
	printf("    \"D3D11_INPUT_ELEMENT_DESC\": {\"size\": %zu, \"offsets\": {\"SemanticName\": %zu, \"SemanticIndex\": %zu, \"Format\": %zu, \"InputSlot\": %zu, \"AlignedByteOffset\": %zu, \"InputSlotClass\": %zu, \"InstanceDataStepRate\": %zu}},\n",
		sizeof(D3D11_INPUT_ELEMENT_DESC), offsetof(D3D11_INPUT_ELEMENT_DESC, SemanticName),
		offsetof(D3D11_INPUT_ELEMENT_DESC, SemanticIndex), offsetof(D3D11_INPUT_ELEMENT_DESC, Format),
		offsetof(D3D11_INPUT_ELEMENT_DESC, InputSlot), offsetof(D3D11_INPUT_ELEMENT_DESC, AlignedByteOffset),
		offsetof(D3D11_INPUT_ELEMENT_DESC, InputSlotClass), offsetof(D3D11_INPUT_ELEMENT_DESC, InstanceDataStepRate));
	printf("    \"D3D11_RENDER_TARGET_BLEND_DESC\": {\"size\": %zu, \"offsets\": {\"BlendEnable\": %zu, \"SrcBlend\": %zu, \"DestBlend\": %zu, \"BlendOp\": %zu, \"SrcBlendAlpha\": %zu, \"DestBlendAlpha\": %zu, \"BlendOpAlpha\": %zu, \"RenderTargetWriteMask\": %zu}},\n",
		sizeof(D3D11_RENDER_TARGET_BLEND_DESC), offsetof(D3D11_RENDER_TARGET_BLEND_DESC, BlendEnable),
		offsetof(D3D11_RENDER_TARGET_BLEND_DESC, SrcBlend), offsetof(D3D11_RENDER_TARGET_BLEND_DESC, DestBlend),
		offsetof(D3D11_RENDER_TARGET_BLEND_DESC, BlendOp), offsetof(D3D11_RENDER_TARGET_BLEND_DESC, SrcBlendAlpha),
		offsetof(D3D11_RENDER_TARGET_BLEND_DESC, DestBlendAlpha), offsetof(D3D11_RENDER_TARGET_BLEND_DESC, BlendOpAlpha),
		offsetof(D3D11_RENDER_TARGET_BLEND_DESC, RenderTargetWriteMask));
	printf("    \"D3D11_BLEND_DESC\": {\"size\": %zu, \"offsets\": {\"AlphaToCoverageEnable\": %zu, \"IndependentBlendEnable\": %zu, \"RenderTarget\": %zu}},\n",
		sizeof(D3D11_BLEND_DESC), offsetof(D3D11_BLEND_DESC, AlphaToCoverageEnable),
		offsetof(D3D11_BLEND_DESC, IndependentBlendEnable), offsetof(D3D11_BLEND_DESC, RenderTarget));
	printf("    \"D3D11_RASTERIZER_DESC\": {\"size\": %zu, \"offsets\": {\"FillMode\": %zu, \"CullMode\": %zu, \"FrontCounterClockwise\": %zu, \"DepthBias\": %zu, \"DepthBiasClamp\": %zu, \"SlopeScaledDepthBias\": %zu, \"DepthClipEnable\": %zu, \"ScissorEnable\": %zu, \"MultisampleEnable\": %zu, \"AntialiasedLineEnable\": %zu}},\n",
		sizeof(D3D11_RASTERIZER_DESC), offsetof(D3D11_RASTERIZER_DESC, FillMode),
		offsetof(D3D11_RASTERIZER_DESC, CullMode), offsetof(D3D11_RASTERIZER_DESC, FrontCounterClockwise),
		offsetof(D3D11_RASTERIZER_DESC, DepthBias), offsetof(D3D11_RASTERIZER_DESC, DepthBiasClamp),
		offsetof(D3D11_RASTERIZER_DESC, SlopeScaledDepthBias), offsetof(D3D11_RASTERIZER_DESC, DepthClipEnable),
		offsetof(D3D11_RASTERIZER_DESC, ScissorEnable), offsetof(D3D11_RASTERIZER_DESC, MultisampleEnable),
		offsetof(D3D11_RASTERIZER_DESC, AntialiasedLineEnable));
	printf("    \"D3D11_DEPTH_STENCILOP_DESC\": {\"size\": %zu, \"offsets\": {\"StencilFailOp\": %zu, \"StencilDepthFailOp\": %zu, \"StencilPassOp\": %zu, \"StencilFunc\": %zu}},\n",
		sizeof(D3D11_DEPTH_STENCILOP_DESC), offsetof(D3D11_DEPTH_STENCILOP_DESC, StencilFailOp),
		offsetof(D3D11_DEPTH_STENCILOP_DESC, StencilDepthFailOp), offsetof(D3D11_DEPTH_STENCILOP_DESC, StencilPassOp),
		offsetof(D3D11_DEPTH_STENCILOP_DESC, StencilFunc));
	printf("    \"D3D11_DEPTH_STENCIL_DESC\": {\"size\": %zu, \"offsets\": {\"DepthEnable\": %zu, \"DepthWriteMask\": %zu, \"DepthFunc\": %zu, \"StencilEnable\": %zu, \"StencilReadMask\": %zu, \"StencilWriteMask\": %zu, \"FrontFace\": %zu, \"BackFace\": %zu}},\n",
		sizeof(D3D11_DEPTH_STENCIL_DESC), offsetof(D3D11_DEPTH_STENCIL_DESC, DepthEnable),
		offsetof(D3D11_DEPTH_STENCIL_DESC, DepthWriteMask), offsetof(D3D11_DEPTH_STENCIL_DESC, DepthFunc),
		offsetof(D3D11_DEPTH_STENCIL_DESC, StencilEnable), offsetof(D3D11_DEPTH_STENCIL_DESC, StencilReadMask),
		offsetof(D3D11_DEPTH_STENCIL_DESC, StencilWriteMask), offsetof(D3D11_DEPTH_STENCIL_DESC, FrontFace),
		offsetof(D3D11_DEPTH_STENCIL_DESC, BackFace));
	printf("    \"D3D11_SAMPLER_DESC\": {\"size\": %zu, \"offsets\": {\"Filter\": %zu, \"AddressU\": %zu, \"AddressV\": %zu, \"AddressW\": %zu, \"MipLODBias\": %zu, \"MaxAnisotropy\": %zu, \"ComparisonFunc\": %zu, \"BorderColor\": %zu, \"MinLOD\": %zu, \"MaxLOD\": %zu}},\n",
		sizeof(D3D11_SAMPLER_DESC), offsetof(D3D11_SAMPLER_DESC, Filter), offsetof(D3D11_SAMPLER_DESC, AddressU),
		offsetof(D3D11_SAMPLER_DESC, AddressV), offsetof(D3D11_SAMPLER_DESC, AddressW),
		offsetof(D3D11_SAMPLER_DESC, MipLODBias), offsetof(D3D11_SAMPLER_DESC, MaxAnisotropy),
		offsetof(D3D11_SAMPLER_DESC, ComparisonFunc), offsetof(D3D11_SAMPLER_DESC, BorderColor),
		offsetof(D3D11_SAMPLER_DESC, MinLOD), offsetof(D3D11_SAMPLER_DESC, MaxLOD));
	printf("    \"D3D11_SHADER_RESOURCE_VIEW_DESC\": {\"size\": %zu, \"offsets\": {\"Format\": %zu, \"ViewDimension\": %zu, \"Texture2D\": %zu, \"Texture2D.MostDetailedMip\": %zu, \"Texture2D.MipLevels\": %zu}},\n",
		sizeof(D3D11_SHADER_RESOURCE_VIEW_DESC), offsetof(D3D11_SHADER_RESOURCE_VIEW_DESC, Format),
		offsetof(D3D11_SHADER_RESOURCE_VIEW_DESC, ViewDimension), offsetof(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D),
		offsetof(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D.MostDetailedMip),
		offsetof(D3D11_SHADER_RESOURCE_VIEW_DESC, Texture2D.MipLevels));
	printf("    \"D3D11_RENDER_TARGET_VIEW_DESC\": {\"size\": %zu, \"offsets\": {\"Format\": %zu, \"ViewDimension\": %zu, \"Texture2D\": %zu, \"Texture2D.MipSlice\": %zu}},\n",
		sizeof(D3D11_RENDER_TARGET_VIEW_DESC), offsetof(D3D11_RENDER_TARGET_VIEW_DESC, Format),
		offsetof(D3D11_RENDER_TARGET_VIEW_DESC, ViewDimension), offsetof(D3D11_RENDER_TARGET_VIEW_DESC, Texture2D),
		offsetof(D3D11_RENDER_TARGET_VIEW_DESC, Texture2D.MipSlice));
	printf("    \"DXGI_SWAP_CHAIN_DESC1\": {\"size\": %zu, \"offsets\": {\"Width\": %zu, \"Height\": %zu, \"Format\": %zu, \"Stereo\": %zu, \"SampleDesc\": %zu, \"BufferUsage\": %zu, \"BufferCount\": %zu, \"Scaling\": %zu, \"SwapEffect\": %zu, \"AlphaMode\": %zu, \"Flags\": %zu}},\n",
		sizeof(DXGI_SWAP_CHAIN_DESC1),
		offsetof(DXGI_SWAP_CHAIN_DESC1, Width), offsetof(DXGI_SWAP_CHAIN_DESC1, Height),
		offsetof(DXGI_SWAP_CHAIN_DESC1, Format), offsetof(DXGI_SWAP_CHAIN_DESC1, Stereo),
		offsetof(DXGI_SWAP_CHAIN_DESC1, SampleDesc), offsetof(DXGI_SWAP_CHAIN_DESC1, BufferUsage),
		offsetof(DXGI_SWAP_CHAIN_DESC1, BufferCount), offsetof(DXGI_SWAP_CHAIN_DESC1, Scaling),
		offsetof(DXGI_SWAP_CHAIN_DESC1, SwapEffect), offsetof(DXGI_SWAP_CHAIN_DESC1, AlphaMode),
		offsetof(DXGI_SWAP_CHAIN_DESC1, Flags));
	printf("    \"DXGI_PRESENT_PARAMETERS\": {\"size\": %zu, \"offsets\": {\"DirtyRectsCount\": %zu, \"pDirtyRects\": %zu, \"pScrollRect\": %zu, \"pScrollOffset\": %zu}},\n",
		sizeof(DXGI_PRESENT_PARAMETERS),
		offsetof(DXGI_PRESENT_PARAMETERS, DirtyRectsCount),
		offsetof(DXGI_PRESENT_PARAMETERS, pDirtyRects),
		offsetof(DXGI_PRESENT_PARAMETERS, pScrollRect),
		offsetof(DXGI_PRESENT_PARAMETERS, pScrollOffset));
	printf("    \"DXGI_OUTPUT_DESC1\": {\"size\": %zu, \"offsets\": {\"Monitor\": %zu, \"BitsPerColor\": %zu, \"ColorSpace\": %zu, \"MinLuminance\": %zu, \"MaxLuminance\": %zu, \"MaxFullFrameLuminance\": %zu}},\n",
		sizeof(DXGI_OUTPUT_DESC1),
		offsetof(DXGI_OUTPUT_DESC1, Monitor),
		offsetof(DXGI_OUTPUT_DESC1, BitsPerColor),
		offsetof(DXGI_OUTPUT_DESC1, ColorSpace),
		offsetof(DXGI_OUTPUT_DESC1, MinLuminance),
		offsetof(DXGI_OUTPUT_DESC1, MaxLuminance),
		offsetof(DXGI_OUTPUT_DESC1, MaxFullFrameLuminance));
	printf("    \"DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2\": {\"size\": %zu, \"offsets\": {\"value\": %zu, \"colorEncoding\": %zu, \"bitsPerColorChannel\": %zu, \"activeColorMode\": %zu}},\n",
		sizeof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2),
		offsetof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, value),
		offsetof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, colorEncoding),
		offsetof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, bitsPerColorChannel),
		offsetof(DISPLAYCONFIG_GET_ADVANCED_COLOR_INFO_2, activeColorMode));
	printf("    \"DISPLAYCONFIG_SDR_WHITE_LEVEL\": {\"size\": %zu, \"offsets\": {\"SDRWhiteLevel\": %zu}},\n",
		sizeof(DISPLAYCONFIG_SDR_WHITE_LEVEL),
		offsetof(DISPLAYCONFIG_SDR_WHITE_LEVEL, SDRWhiteLevel));
	printf("    \"DXGI_FRAME_STATISTICS\": {\"size\": %zu, \"offsets\": {\"PresentCount\": %zu, \"PresentRefreshCount\": %zu, \"SyncRefreshCount\": %zu, \"SyncQPCTime\": %zu, \"SyncGPUTime\": %zu}}\n",
		sizeof(DXGI_FRAME_STATISTICS),
		offsetof(DXGI_FRAME_STATISTICS, PresentCount),
		offsetof(DXGI_FRAME_STATISTICS, PresentRefreshCount),
		offsetof(DXGI_FRAME_STATISTICS, SyncRefreshCount),
		offsetof(DXGI_FRAME_STATISTICS, SyncQPCTime),
		offsetof(DXGI_FRAME_STATISTICS, SyncGPUTime));
	printf("  },\n");

	printf("  \"iids\": {\n");
	print_guid("IUnknown", &IID_IUnknown, 1);
	print_guid("IDXGIFactory1", &IID_IDXGIFactory1, 1);
	print_guid("IDXGIOutput", &IID_IDXGIOutput, 1);
	print_guid("IDXGIOutput6", &IID_IDXGIOutput6, 1);
	print_guid("IDXGISwapChain3", &IID_IDXGISwapChain3, 1);
	print_guid("IDXGIFactory2", &IID_IDXGIFactory2, 1);
	print_guid("IDXGIFactory4", &IID_IDXGIFactory4, 1);
	print_guid("IDXGIFactory6", &IID_IDXGIFactory6, 1);
	print_guid("IDXGIAdapter1", &IID_IDXGIAdapter1, 1);
	print_guid("IDXGIDevice", &IID_IDXGIDevice, 1);
	print_guid("IDXGISwapChain1", &IID_IDXGISwapChain1, 1);
	print_guid("IDXGISwapChain2", &IID_IDXGISwapChain2, 1);
	print_guid("ID3D11Device4", &IID_ID3D11Device4, 1);
	print_guid("ID3D11Device5", &IID_ID3D11Device5, 1);
	print_guid("ID3D11DeviceContext4", &IID_ID3D11DeviceContext4, 1);
	print_guid("ID3D11Texture2D", &IID_ID3D11Texture2D, 1);
	print_guid("ID3D11Fence", &IID_ID3D11Fence, 0);
	printf("  },\n");

	printf("  \"constants\": {\n");
	printf("    \"D3D11_FORMAT_SUPPORT_DISPLAY\": %u,\n", (unsigned)D3D11_FORMAT_SUPPORT_DISPLAY);
	printf("    \"DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709\": %u,\n", (unsigned)DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709);
	printf("    \"DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709\": %u,\n", (unsigned)DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709);
	printf("    \"DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020\": %u,\n", (unsigned)DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020);
	printf("    \"DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT\": %u,\n", (unsigned)DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT);
	printf("    \"DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2\": %u,\n", (unsigned)DISPLAYCONFIG_DEVICE_INFO_GET_ADVANCED_COLOR_INFO_2);
	printf("    \"DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR\": %u,\n", (unsigned)DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR);
	printf("    \"DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG\": %u,\n", (unsigned)DISPLAYCONFIG_ADVANCED_COLOR_MODE_WCG);
	printf("    \"DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR\": %u,\n", (unsigned)DISPLAYCONFIG_ADVANCED_COLOR_MODE_HDR);
	printf("    \"DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL\": %u,\n", (unsigned)DISPLAYCONFIG_DEVICE_INFO_GET_SDR_WHITE_LEVEL);
	printf("    \"D3D11_CREATE_DEVICE_BGRA_SUPPORT\": %u,\n", (unsigned)D3D11_CREATE_DEVICE_BGRA_SUPPORT);
	printf("    \"D3D11_FEATURE_D3D11_OPTIONS\": %u,\n", (unsigned)D3D11_FEATURE_D3D11_OPTIONS);
	printf("    \"D3D11_SDK_VERSION\": %u,\n", (unsigned)D3D11_SDK_VERSION);
	printf("    \"D3DCOMPILE_OPTIMIZATION_LEVEL3\": %u,\n", (unsigned)D3DCOMPILE_OPTIMIZATION_LEVEL3);
	printf("    \"D3DCOMPILER_STRIP_FLAGS_MASK\": %u,\n", (unsigned)(D3DCOMPILER_STRIP_DEBUG_INFO | D3DCOMPILER_STRIP_REFLECTION_DATA | D3DCOMPILER_STRIP_PRIVATE_DATA));
	printf("    \"DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT\": %u,\n", (unsigned)DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT);
	printf("    \"DXGI_MWA_NO_ALT_ENTER\": %u,\n", (unsigned)DXGI_MWA_NO_ALT_ENTER);
	printf("    \"DXGI_PRESENT_TEST\": %u,\n", (unsigned)DXGI_PRESENT_TEST);
	printf("    \"DXGI_STATUS_OCCLUDED\": %u,\n", (unsigned)DXGI_STATUS_OCCLUDED);
	printf("    \"DXGI_ERROR_FRAME_STATISTICS_DISJOINT\": %u\n", (unsigned)DXGI_ERROR_FRAME_STATISTICS_DISJOINT);
	printf("  }\n");
	printf("}\n");
	return 0;
}
