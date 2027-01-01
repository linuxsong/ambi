//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"encoding/json"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

type oracleStructSnapshot struct {
	Size    int            `json:"size"`
	Offsets map[string]int `json:"offsets"`
}

type oracleSnapshot struct {
	OracleStatus string                          `json:"oracle_status"`
	Slots        map[string]int                  `json:"slots"`
	Structs      map[string]oracleStructSnapshot `json:"structs"`
	IIDs         map[string]string               `json:"iids"`
	Constants    map[string]uint64               `json:"constants"`
}

func activeStructLayoutTable() map[string]oracleStructSnapshot {
	return map[string]oracleStructSnapshot{
		"LUID": {
			Size: int(unsafe.Sizeof(winLUID{})),
			Offsets: map[string]int{
				"LowPart":  int(unsafe.Offsetof(winLUID{}.LowPart)),
				"HighPart": int(unsafe.Offsetof(winLUID{}.HighPart)),
			},
		},
		"DXGI_ADAPTER_DESC1": {
			Size: int(unsafe.Sizeof(dxgiAdapterDesc1{})),
			Offsets: map[string]int{
				"Description":           int(unsafe.Offsetof(dxgiAdapterDesc1{}.Description)),
				"VendorId":              int(unsafe.Offsetof(dxgiAdapterDesc1{}.VendorID)),
				"DeviceId":              int(unsafe.Offsetof(dxgiAdapterDesc1{}.DeviceID)),
				"SubSysId":              int(unsafe.Offsetof(dxgiAdapterDesc1{}.SubSysID)),
				"Revision":              int(unsafe.Offsetof(dxgiAdapterDesc1{}.Revision)),
				"DedicatedVideoMemory":  int(unsafe.Offsetof(dxgiAdapterDesc1{}.DedicatedVideoMemory)),
				"DedicatedSystemMemory": int(unsafe.Offsetof(dxgiAdapterDesc1{}.DedicatedSystemMemory)),
				"SharedSystemMemory":    int(unsafe.Offsetof(dxgiAdapterDesc1{}.SharedSystemMemory)),
				"AdapterLuid":           int(unsafe.Offsetof(dxgiAdapterDesc1{}.AdapterLuid)),
				"Flags":                 int(unsafe.Offsetof(dxgiAdapterDesc1{}.Flags)),
			},
		},
		"D3D11_FEATURE_DATA_D3D11_OPTIONS": {
			Size: int(unsafe.Sizeof(d3d11FeatureDataOptions{})),
			Offsets: map[string]int{
				"OutputMergerLogicOp":                    int(unsafe.Offsetof(d3d11FeatureDataOptions{}.OutputMergerLogicOp)),
				"UAVOnlyRenderingForcedSampleCount":      int(unsafe.Offsetof(d3d11FeatureDataOptions{}.UAVOnlyRenderingForcedSampleCount)),
				"DiscardAPIsSeenByDriver":                int(unsafe.Offsetof(d3d11FeatureDataOptions{}.DiscardAPIsSeenByDriver)),
				"FlagsForUpdateAndCopySeenByDriver":      int(unsafe.Offsetof(d3d11FeatureDataOptions{}.FlagsForUpdateAndCopySeenByDriver)),
				"ClearView":                              int(unsafe.Offsetof(d3d11FeatureDataOptions{}.ClearView)),
				"CopyWithOverlap":                        int(unsafe.Offsetof(d3d11FeatureDataOptions{}.CopyWithOverlap)),
				"ConstantBufferPartialUpdate":            int(unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferPartialUpdate)),
				"ConstantBufferOffsetting":               int(unsafe.Offsetof(d3d11FeatureDataOptions{}.ConstantBufferOffsetting)),
				"MapNoOverwriteOnDynamicConstantBuffer":  int(unsafe.Offsetof(d3d11FeatureDataOptions{}.MapNoOverwriteOnDynamicConstantBuffer)),
				"MapNoOverwriteOnDynamicBufferSRV":       int(unsafe.Offsetof(d3d11FeatureDataOptions{}.MapNoOverwriteOnDynamicBufferSRV)),
				"MultisampleRTVWithForcedSampleCountOne": int(unsafe.Offsetof(d3d11FeatureDataOptions{}.MultisampleRTVWithForcedSampleCountOne)),
				"SAD4ShaderInstructions":                 int(unsafe.Offsetof(d3d11FeatureDataOptions{}.SAD4ShaderInstructions)),
				"ExtendedDoublesShaderInstructions":      int(unsafe.Offsetof(d3d11FeatureDataOptions{}.ExtendedDoublesShaderInstructions)),
				"ExtendedResourceSharing":                int(unsafe.Offsetof(d3d11FeatureDataOptions{}.ExtendedResourceSharing)),
			},
		},
		"DXGI_SAMPLE_DESC": {
			Size: int(unsafe.Sizeof(dxgiSampleDesc{})),
			Offsets: map[string]int{
				"Count":   int(unsafe.Offsetof(dxgiSampleDesc{}.Count)),
				"Quality": int(unsafe.Offsetof(dxgiSampleDesc{}.Quality)),
			},
		},
		"D3D11_BUFFER_DESC": {
			Size: int(unsafe.Sizeof(d3d11BufferDesc{})),
			Offsets: map[string]int{
				"ByteWidth":           int(unsafe.Offsetof(d3d11BufferDesc{}.ByteWidth)),
				"Usage":               int(unsafe.Offsetof(d3d11BufferDesc{}.Usage)),
				"BindFlags":           int(unsafe.Offsetof(d3d11BufferDesc{}.BindFlags)),
				"CPUAccessFlags":      int(unsafe.Offsetof(d3d11BufferDesc{}.CPUAccessFlags)),
				"MiscFlags":           int(unsafe.Offsetof(d3d11BufferDesc{}.MiscFlags)),
				"StructureByteStride": int(unsafe.Offsetof(d3d11BufferDesc{}.StructureByteStride)),
			},
		},
		"D3D11_TEXTURE2D_DESC": {
			Size: int(unsafe.Sizeof(d3d11Texture2DDesc{})),
			Offsets: map[string]int{
				"Width":          int(unsafe.Offsetof(d3d11Texture2DDesc{}.Width)),
				"Height":         int(unsafe.Offsetof(d3d11Texture2DDesc{}.Height)),
				"MipLevels":      int(unsafe.Offsetof(d3d11Texture2DDesc{}.MipLevels)),
				"ArraySize":      int(unsafe.Offsetof(d3d11Texture2DDesc{}.ArraySize)),
				"Format":         int(unsafe.Offsetof(d3d11Texture2DDesc{}.Format)),
				"SampleDesc":     int(unsafe.Offsetof(d3d11Texture2DDesc{}.SampleDesc)),
				"Usage":          int(unsafe.Offsetof(d3d11Texture2DDesc{}.Usage)),
				"BindFlags":      int(unsafe.Offsetof(d3d11Texture2DDesc{}.BindFlags)),
				"CPUAccessFlags": int(unsafe.Offsetof(d3d11Texture2DDesc{}.CPUAccessFlags)),
				"MiscFlags":      int(unsafe.Offsetof(d3d11Texture2DDesc{}.MiscFlags)),
			},
		},
		"D3D11_SUBRESOURCE_DATA": {
			Size: int(unsafe.Sizeof(d3d11SubresourceData{})),
			Offsets: map[string]int{
				"pSysMem":          int(unsafe.Offsetof(d3d11SubresourceData{}.PSysMem)),
				"SysMemPitch":      int(unsafe.Offsetof(d3d11SubresourceData{}.SysMemPitch)),
				"SysMemSlicePitch": int(unsafe.Offsetof(d3d11SubresourceData{}.SysMemSlicePitch)),
			},
		},
		"D3D11_MAPPED_SUBRESOURCE": {
			Size: int(unsafe.Sizeof(d3d11MappedSubresource{})),
			Offsets: map[string]int{
				"pData":      int(unsafe.Offsetof(d3d11MappedSubresource{}.PData)),
				"RowPitch":   int(unsafe.Offsetof(d3d11MappedSubresource{}.RowPitch)),
				"DepthPitch": int(unsafe.Offsetof(d3d11MappedSubresource{}.DepthPitch)),
			},
		},
		"D3D11_BOX": {
			Size: int(unsafe.Sizeof(d3d11Box{})),
			Offsets: map[string]int{
				"left":   int(unsafe.Offsetof(d3d11Box{}.Left)),
				"top":    int(unsafe.Offsetof(d3d11Box{}.Top)),
				"front":  int(unsafe.Offsetof(d3d11Box{}.Front)),
				"right":  int(unsafe.Offsetof(d3d11Box{}.Right)),
				"bottom": int(unsafe.Offsetof(d3d11Box{}.Bottom)),
				"back":   int(unsafe.Offsetof(d3d11Box{}.Back)),
			},
		},
		"D3D11_VIEWPORT": {
			Size: int(unsafe.Sizeof(d3d11Viewport{})),
			Offsets: map[string]int{
				"TopLeftX": int(unsafe.Offsetof(d3d11Viewport{}.TopLeftX)),
				"TopLeftY": int(unsafe.Offsetof(d3d11Viewport{}.TopLeftY)),
				"Width":    int(unsafe.Offsetof(d3d11Viewport{}.Width)),
				"Height":   int(unsafe.Offsetof(d3d11Viewport{}.Height)),
				"MinDepth": int(unsafe.Offsetof(d3d11Viewport{}.MinDepth)),
				"MaxDepth": int(unsafe.Offsetof(d3d11Viewport{}.MaxDepth)),
			},
		},
		"D3D11_RECT": {
			Size: int(unsafe.Sizeof(d3d11Rect{})),
			Offsets: map[string]int{
				"left":   int(unsafe.Offsetof(d3d11Rect{}.Left)),
				"top":    int(unsafe.Offsetof(d3d11Rect{}.Top)),
				"right":  int(unsafe.Offsetof(d3d11Rect{}.Right)),
				"bottom": int(unsafe.Offsetof(d3d11Rect{}.Bottom)),
			},
		},
		"D3D11_INPUT_ELEMENT_DESC": {
			Size: int(unsafe.Sizeof(d3d11InputElementDesc{})),
			Offsets: map[string]int{
				"SemanticName":         int(unsafe.Offsetof(d3d11InputElementDesc{}.SemanticName)),
				"SemanticIndex":        int(unsafe.Offsetof(d3d11InputElementDesc{}.SemanticIndex)),
				"Format":               int(unsafe.Offsetof(d3d11InputElementDesc{}.Format)),
				"InputSlot":            int(unsafe.Offsetof(d3d11InputElementDesc{}.InputSlot)),
				"AlignedByteOffset":    int(unsafe.Offsetof(d3d11InputElementDesc{}.AlignedByteOffset)),
				"InputSlotClass":       int(unsafe.Offsetof(d3d11InputElementDesc{}.InputSlotClass)),
				"InstanceDataStepRate": int(unsafe.Offsetof(d3d11InputElementDesc{}.InstanceDataStepRate)),
			},
		},
		"D3D11_RENDER_TARGET_BLEND_DESC": {
			Size: int(unsafe.Sizeof(d3d11RenderTargetBlendDesc{})),
			Offsets: map[string]int{
				"BlendEnable":           int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendEnable)),
				"SrcBlend":              int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.SrcBlend)),
				"DestBlend":             int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.DestBlend)),
				"BlendOp":               int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendOp)),
				"SrcBlendAlpha":         int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.SrcBlendAlpha)),
				"DestBlendAlpha":        int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.DestBlendAlpha)),
				"BlendOpAlpha":          int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.BlendOpAlpha)),
				"RenderTargetWriteMask": int(unsafe.Offsetof(d3d11RenderTargetBlendDesc{}.RenderTargetWriteMask)),
			},
		},
		"D3D11_BLEND_DESC": {
			Size: int(unsafe.Sizeof(d3d11BlendDesc{})),
			Offsets: map[string]int{
				"AlphaToCoverageEnable":  int(unsafe.Offsetof(d3d11BlendDesc{}.AlphaToCoverageEnable)),
				"IndependentBlendEnable": int(unsafe.Offsetof(d3d11BlendDesc{}.IndependentBlendEnable)),
				"RenderTarget":           int(unsafe.Offsetof(d3d11BlendDesc{}.RenderTarget)),
			},
		},
		"D3D11_RASTERIZER_DESC": {
			Size: int(unsafe.Sizeof(d3d11RasterizerDesc{})),
			Offsets: map[string]int{
				"FillMode":              int(unsafe.Offsetof(d3d11RasterizerDesc{}.FillMode)),
				"CullMode":              int(unsafe.Offsetof(d3d11RasterizerDesc{}.CullMode)),
				"FrontCounterClockwise": int(unsafe.Offsetof(d3d11RasterizerDesc{}.FrontCounterClockwise)),
				"DepthBias":             int(unsafe.Offsetof(d3d11RasterizerDesc{}.DepthBias)),
				"DepthBiasClamp":        int(unsafe.Offsetof(d3d11RasterizerDesc{}.DepthBiasClamp)),
				"SlopeScaledDepthBias":  int(unsafe.Offsetof(d3d11RasterizerDesc{}.SlopeScaledDepthBias)),
				"DepthClipEnable":       int(unsafe.Offsetof(d3d11RasterizerDesc{}.DepthClipEnable)),
				"ScissorEnable":         int(unsafe.Offsetof(d3d11RasterizerDesc{}.ScissorEnable)),
				"MultisampleEnable":     int(unsafe.Offsetof(d3d11RasterizerDesc{}.MultisampleEnable)),
				"AntialiasedLineEnable": int(unsafe.Offsetof(d3d11RasterizerDesc{}.AntialiasedLineEnable)),
			},
		},
		"D3D11_DEPTH_STENCILOP_DESC": {
			Size: int(unsafe.Sizeof(d3d11DepthStencilOpDesc{})),
			Offsets: map[string]int{
				"StencilFailOp":      int(unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilFailOp)),
				"StencilDepthFailOp": int(unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilDepthFailOp)),
				"StencilPassOp":      int(unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilPassOp)),
				"StencilFunc":        int(unsafe.Offsetof(d3d11DepthStencilOpDesc{}.StencilFunc)),
			},
		},
		"D3D11_DEPTH_STENCIL_DESC": {
			Size: int(unsafe.Sizeof(d3d11DepthStencilDesc{})),
			Offsets: map[string]int{
				"DepthEnable":      int(unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthEnable)),
				"DepthWriteMask":   int(unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthWriteMask)),
				"DepthFunc":        int(unsafe.Offsetof(d3d11DepthStencilDesc{}.DepthFunc)),
				"StencilEnable":    int(unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilEnable)),
				"StencilReadMask":  int(unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilReadMask)),
				"StencilWriteMask": int(unsafe.Offsetof(d3d11DepthStencilDesc{}.StencilWriteMask)),
				"FrontFace":        int(unsafe.Offsetof(d3d11DepthStencilDesc{}.FrontFace)),
				"BackFace":         int(unsafe.Offsetof(d3d11DepthStencilDesc{}.BackFace)),
			},
		},
		"D3D11_SAMPLER_DESC": {
			Size: int(unsafe.Sizeof(d3d11SamplerDesc{})),
			Offsets: map[string]int{
				"Filter":         int(unsafe.Offsetof(d3d11SamplerDesc{}.Filter)),
				"AddressU":       int(unsafe.Offsetof(d3d11SamplerDesc{}.AddressU)),
				"AddressV":       int(unsafe.Offsetof(d3d11SamplerDesc{}.AddressV)),
				"AddressW":       int(unsafe.Offsetof(d3d11SamplerDesc{}.AddressW)),
				"MipLODBias":     int(unsafe.Offsetof(d3d11SamplerDesc{}.MipLODBias)),
				"MaxAnisotropy":  int(unsafe.Offsetof(d3d11SamplerDesc{}.MaxAnisotropy)),
				"ComparisonFunc": int(unsafe.Offsetof(d3d11SamplerDesc{}.ComparisonFunc)),
				"BorderColor":    int(unsafe.Offsetof(d3d11SamplerDesc{}.BorderColor)),
				"MinLOD":         int(unsafe.Offsetof(d3d11SamplerDesc{}.MinLOD)),
				"MaxLOD":         int(unsafe.Offsetof(d3d11SamplerDesc{}.MaxLOD)),
			},
		},
		"D3D11_SHADER_RESOURCE_VIEW_DESC": {
			Size: int(unsafe.Sizeof(d3d11ShaderResourceViewDesc{})),
			Offsets: map[string]int{
				"Format":                    int(unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.Format)),
				"ViewDimension":             int(unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.ViewDimension)),
				"Texture2D":                 int(unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.MostDetailedMip)),
				"Texture2D.MostDetailedMip": int(unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.MostDetailedMip)),
				"Texture2D.MipLevels":       int(unsafe.Offsetof(d3d11ShaderResourceViewDesc{}.MipLevels)),
			},
		},
		"D3D11_RENDER_TARGET_VIEW_DESC": {
			Size: int(unsafe.Sizeof(d3d11RenderTargetViewDesc{})),
			Offsets: map[string]int{
				"Format":             int(unsafe.Offsetof(d3d11RenderTargetViewDesc{}.Format)),
				"ViewDimension":      int(unsafe.Offsetof(d3d11RenderTargetViewDesc{}.ViewDimension)),
				"Texture2D":          int(unsafe.Offsetof(d3d11RenderTargetViewDesc{}.MipSlice)),
				"Texture2D.MipSlice": int(unsafe.Offsetof(d3d11RenderTargetViewDesc{}.MipSlice)),
			},
		},
		"DXGI_SWAP_CHAIN_DESC1": {
			Size: int(unsafe.Sizeof(dxgiSwapChainDesc1{})),
			Offsets: map[string]int{
				"Width":       int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Width)),
				"Height":      int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Height)),
				"Format":      int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Format)),
				"Stereo":      int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Stereo)),
				"SampleDesc":  int(unsafe.Offsetof(dxgiSwapChainDesc1{}.SampleDesc)),
				"BufferUsage": int(unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferUsage)),
				"BufferCount": int(unsafe.Offsetof(dxgiSwapChainDesc1{}.BufferCount)),
				"Scaling":     int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Scaling)),
				"SwapEffect":  int(unsafe.Offsetof(dxgiSwapChainDesc1{}.SwapEffect)),
				"AlphaMode":   int(unsafe.Offsetof(dxgiSwapChainDesc1{}.AlphaMode)),
				"Flags":       int(unsafe.Offsetof(dxgiSwapChainDesc1{}.Flags)),
			},
		},
		"DXGI_PRESENT_PARAMETERS": {
			Size: int(unsafe.Sizeof(dxgiPresentParameters{})),
			Offsets: map[string]int{
				"DirtyRectsCount": int(unsafe.Offsetof(dxgiPresentParameters{}.DirtyRectsCount)),
				"pDirtyRects":     int(unsafe.Offsetof(dxgiPresentParameters{}.PDirtyRects)),
				"pScrollRect":     int(unsafe.Offsetof(dxgiPresentParameters{}.PScrollRect)),
				"pScrollOffset":   int(unsafe.Offsetof(dxgiPresentParameters{}.PScrollOffset)),
			},
		},
		"DXGI_FRAME_STATISTICS": {
			Size: int(unsafe.Sizeof(dxgiFrameStatistics{})),
			Offsets: map[string]int{
				"PresentCount":        int(unsafe.Offsetof(dxgiFrameStatistics{}.PresentCount)),
				"PresentRefreshCount": int(unsafe.Offsetof(dxgiFrameStatistics{}.PresentRefreshCount)),
				"SyncRefreshCount":    int(unsafe.Offsetof(dxgiFrameStatistics{}.SyncRefreshCount)),
				"SyncQPCTime":         int(unsafe.Offsetof(dxgiFrameStatistics{}.SyncQPCTime)),
				"SyncGPUTime":         int(unsafe.Offsetof(dxgiFrameStatistics{}.SyncGPUTime)),
			},
		},
	}
}

func TestWindowsActiveCOMSlotsMatchOracle(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "abi_oracle_snapshot.json"))
	if err != nil {
		t.Fatalf("read oracle snapshot: %v", err)
	}
	var snap oracleSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode oracle snapshot: %v", err)
	}
	allowPending := os.Getenv("AMBI_ALLOW_PENDING_ABI_ORACLE") == "1"
	if snap.OracleStatus != "msvc_verified" && !(allowPending && snap.OracleStatus == "pending_msvc_ci") {
		t.Fatalf("oracle_status = %q, want msvc_verified", snap.OracleStatus)
	}
	if got := len(activeCOMSlotTable); got != 62 {
		t.Fatalf("activeCOMSlotTable has %d slots, want 62", got)
	}
	if got := len(activeCOMIIDTable); got != 12 {
		t.Fatalf("activeCOMIIDTable has %d IIDs, want 12", got)
	}
	for name, slot := range activeCOMSlotTable {
		want, ok := snap.Slots[name]
		if !ok {
			t.Fatalf("active slot %q missing from MSVC oracle snapshot", name)
		}
		if slot != want {
			t.Fatalf("active slot %q = %d, oracle = %d", name, slot, want)
		}
	}
	for name, guid := range activeCOMIIDTable {
		want, ok := snap.IIDs[name]
		if !ok {
			t.Fatalf("active IID %q missing from MSVC oracle snapshot", name)
		}
		got := strings.Trim(guid.String(), "{}")
		if !strings.EqualFold(got, want) {
			t.Fatalf("active IID %q = %s, oracle = %s", name, got, want)
		}
	}
	structs := activeStructLayoutTable()
	if len(structs) != 23 {
		t.Fatalf("activeStructLayoutTable has %d structs, want 23", len(structs))
	}
	for name, got := range structs {
		want, ok := snap.Structs[name]
		if !ok {
			t.Fatalf("struct %q missing from MSVC oracle snapshot", name)
		}
		if got.Size != want.Size {
			t.Fatalf("struct %q size = %d, oracle = %d", name, got.Size, want.Size)
		}
		for field, off := range got.Offsets {
			wantOff, ok := want.Offsets[field]
			if !ok {
				t.Fatalf("struct %q.%s missing from MSVC oracle snapshot", name, field)
			}
			if off != wantOff {
				t.Fatalf("struct %q.%s offset = %d, oracle = %d", name, field, off, wantOff)
			}
		}
	}
	wantConstants := map[string]uint64{
		"D3D11_FORMAT_SUPPORT_DISPLAY":                       uint64(d3d11FmtSupDisplay),
		"DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709":            uint64(dxgiColorSpaceRGBFullG22NoneP709),
		"DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709":            uint64(dxgiColorSpaceRGBFullG10NoneP709),
		"DXGI_SWAP_CHAIN_COLOR_SPACE_SUPPORT_FLAG_PRESENT":   uint64(dxgiSwapChainColorSpaceSupportFlagPresent),
		"D3D11_CREATE_DEVICE_BGRA_SUPPORT":                   uint64(d3d11CreateDeviceBGRA),
		"D3D11_FEATURE_D3D11_OPTIONS":                        uint64(d3d11FeatureOptions),
		"D3D11_SDK_VERSION":                                  uint64(d3d11SDKVersion),
		"DXGI_SWAP_CHAIN_FLAG_FRAME_LATENCY_WAITABLE_OBJECT": uint64(dxgiSwapChainFlagWaitableObject),
		"DXGI_MWA_NO_ALT_ENTER":                              uint64(dxgiMWANoAltEnter),
		"DXGI_PRESENT_TEST":                                  uint64(dxgiPresentTest),
		"DXGI_STATUS_OCCLUDED":                               uint64(dxgiStatusOccluded),
		"DXGI_ERROR_FRAME_STATISTICS_DISJOINT":               uint64(dxgiErrorFrameStatisticsDisjoint),
	}
	for name, want := range wantConstants {
		got, ok := snap.Constants[name]
		if !ok {
			t.Fatalf("constant %q missing from MSVC oracle snapshot", name)
		}
		if got != want {
			t.Fatalf("constant %q = %#x, want %#x", name, got, want)
		}
	}
}

func TestComABIWindowsNoForbiddenWrappersDLLsOrFloats(t *testing.T) {
	bannedLits := map[string]bool{
		"d3dcompiler_47.dll": true,
		"dcomp.dll":          true,
		"wgpu_native.dll":    true,
		"user32.dll":         true,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := gotoken.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		file, err := goparser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BasicLit:
				if node.Kind == gotoken.STRING {
					unq, err := strconv.Unquote(node.Value)
					if err != nil {
						t.Fatalf("unquote string in %s: %v", name, err)
					}
					if bannedLits[strings.ToLower(unq)] {
						t.Fatalf("%s must not reference forbidden DLL literal %q", name, unq)
					}
				}
			case *ast.Ident:
				if strings.HasPrefix(node.Name, "comCall") {
					t.Fatalf("%s must not define or call %q", name, node.Name)
				}
			}
			return true
		})
		if name != "com_abi_windows.go" {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Type.Params == nil {
				continue
			}
			for _, field := range fn.Type.Params.List {
				if id, ok := field.Type.(*ast.Ident); ok && (id.Name == "float32" || id.Name == "float64") {
					t.Fatalf("COM wrapper %s has scalar float parameter %s (prohibited on Win64 SyscallN)", fn.Name.Name, id.Name)
				}
			}
			if fn.Type.Results != nil {
				for _, field := range fn.Type.Results.List {
					if id, ok := field.Type.(*ast.Ident); ok && (id.Name == "float32" || id.Name == "float64") {
						t.Fatalf("COM wrapper %s has scalar float return %s (prohibited on Win64 SyscallN)", fn.Name.Name, id.Name)
					}
				}
			}
		}
	}
}
