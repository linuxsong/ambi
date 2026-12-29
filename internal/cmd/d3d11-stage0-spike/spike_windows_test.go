//go:build windows && (amd64 || arm64)

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"unsafe"
	"weak"

	"golang.org/x/sys/windows"
)

type testHeapPayload struct {
	magic uint64
	pad   [56]byte
}

type testCallbackObj struct {
	vtable uintptr
}

var (
	testHeapEscapeSink          atomic.Pointer[any]
	testForeignPtrSink          unsafe.Pointer
	testActiveWeak              weak.Pointer[testHeapPayload]
	testCallbackInAddr          uintptr
	testCallbackAliveBeforeGrow bool
	testCallbackAliveAfterGrow  bool
	testCallbackRan             bool
)

const (
	testInputMagic  uint64 = 0x5A17_C0DE_1234_5678
	testOutputMagic uint64 = 0xCAFE_BABE_8765_4321
)

//go:noinline
func allocGuaranteedHeap[T any](v T) *T {
	p := new(T)
	*p = v
	var boxed any = p
	testHeapEscapeSink.Store(&boxed)
	testHeapEscapeSink.Store(nil)
	return p
}

//go:noinline
func consumeStack64K(depth int, salt byte) byte {
	var buf [4096]byte
	buf[0] = salt
	buf[len(buf)-1] = byte(depth)
	if depth <= 0 {
		return buf[0] ^ buf[len(buf)-1]
	}
	return buf[0] ^ consumeStack64K(depth-1, salt+1)
}

//go:noinline
func stackSlotAddr(p *uint64) uintptr {
	return uintptr(unsafe.Pointer(p))
}

var testCallbackStubVtable = sync.OnceValue(func() *[4]uintptr {
	cb := syscall.NewCallback(func(this, inAddr, outAddr uintptr) uintptr {
		// Force GC before stack growth, grow >=64 KiB to trigger copystack,
		// then run a second GC so the relocated stack slot must still be scanned.
		runtime.GC()
		testCallbackAliveBeforeGrow = testActiveWeak.Value() != nil
		if consumeStack64K(20, 0x33) == 0xFF {
			testCallbackRan = true
		}
		runtime.GC()
		testCallbackAliveAfterGrow = testActiveWeak.Value() != nil
		testCallbackRan = true
		testCallbackInAddr = inAddr
		in := (*testHeapPayload)(foreignPtr(inAddr))
		if in.magic == testInputMagic {
			out := (*uint64)(foreignPtr(outAddr))
			*out = testOutputMagic
		}
		return 0
	})
	tbl := &[4]uintptr{cb, cb, cb, cb}
	var boxed any = tbl
	testHeapEscapeSink.Store(&boxed)
	testHeapEscapeSink.Store(nil)
	return tbl
})

// TestD3D11SyscallNZeroAllocAndStackGrowth verifies zero heap allocations on
// foreignPtr and the non-reentrant D3D11 SyscallN hot path, plus real copystack
// relocation on a fresh goroutine. Run under default (non-checkptr=2) builds.
func TestD3D11SyscallNZeroAllocAndStackGrowth(t *testing.T) {
	t.Run("foreign_ptr_zero_alloc", func(t *testing.T) {
		allocs := testing.AllocsPerRun(50, func() {
			var x uintptr
			p := foreignPtr(x)
			if p != nil {
				testForeignPtrSink = p
			}
		})
		if allocs != 0 {
			t.Fatalf("expected 0 allocs/op on foreignPtr, got %v", allocs)
		}
	})

	t.Run("zero_alloc_non_reentrant_native_path", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		api := &winSpikeAPI{rt: newProbeRuntime()}
		report := &SpikeReport{}
		devHandle, err := selectAndCreateDevice(api, report)
		if err != nil {
			t.Fatalf("selectAndCreateDevice: %v", err)
		}
		defer devHandle.release()

		wd := devHandle.(*winDevice)
		heapFmtSupport := allocGuaranteedHeap[uint32](0)
		heapOpts := allocGuaranteedHeap(d3d11FeatureDataOptions{})
		var consumed uint32

		allocs := testing.AllocsPerRun(100, func() {
			var stackFmtSupport uint32
			var stackOpts d3d11FeatureDataOptions

			fl := wd.rt.devGetFeatureLevel(wd.dev)
			if fl < d3dFeatureLevel110 {
				t.Fatalf("unexpected feature level %#x", fl)
			}
			_ = wd.rt.devCheckFormatSupport(wd.dev, dxgiFormatB8G8R8A8Unorm, &stackFmtSupport)
			_ = wd.rt.devCheckFormatSupport(wd.dev, dxgiFormatB8G8R8A8Unorm, heapFmtSupport)
			_ = wd.rt.devCheckFeatureSupport(wd.dev, d3d11FeatureOptions, unsafe.Pointer(&stackOpts), uint32(unsafe.Sizeof(stackOpts)))
			_ = wd.rt.devCheckFeatureSupport(wd.dev, d3d11FeatureOptions, unsafe.Pointer(heapOpts), uint32(unsafe.Sizeof(*heapOpts)))
			consumed |= fl ^ stackFmtSupport ^ *heapFmtSupport ^ uint32(stackOpts.ConstantBufferOffsetting) ^ uint32(heapOpts.ConstantBufferOffsetting)
		})
		if consumed == 0 {
			t.Fatal("unexpected zero consumed native probe result")
		}
		if allocs != 0 {
			t.Fatalf("expected 0 allocs/op on native SyscallN hot path, got %v", allocs)
		}
	})

	t.Run("fresh_goroutine_copystack_moves_local_slot", func(t *testing.T) {
		var (
			stackBefore uintptr
			stackAfter  uintptr
			sinkByte    byte
		)
		done := make(chan struct{})
		go func() {
			defer close(done)
			stackBefore, stackAfter, sinkByte = runStackGrowthProbe()
		}()
		<-done
		_ = sinkByte
		if stackBefore == 0 || stackAfter == 0 || stackBefore == stackAfter {
			t.Fatalf("expected stack marker address to move after >=64 KiB growth: before=%#x after=%#x", stackBefore, stackAfter)
		}
	})
}

//go:noinline
func runStackGrowthProbe() (before, after uintptr, sink byte) {
	var stackMarker uint64 = 0x1122334455667788
	before = stackSlotAddr(&stackMarker)
	sink = consumeStack64K(20, 0x33)
	after = stackSlotAddr(&stackMarker)
	return before, after, sink
}

// TestD3D11SyscallNCallbackGCHeapSafety verifies Go 1.27 uintptrkeepalive
// semantics across synchronous callback GC -> copystack -> GC and stays 100%
// compatible with -d=checkptr=2.
func TestD3D11SyscallNCallbackGCHeapSafety(t *testing.T) {
	var (
		wp         weak.Pointer[testHeapPayload]
		origInAddr uintptr
		outVal     uint64
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		wp, origInAddr, outVal = runCallbackGCStackStep()
	}()
	<-done

	if !testCallbackRan {
		t.Fatal("callback stub did not execute")
	}
	if !testCallbackAliveBeforeGrow {
		t.Fatal("weak.Value() became nil on pre-growth GC inside synchronous SyscallN callback")
	}
	if !testCallbackAliveAfterGrow {
		t.Fatal("weak.Value() became nil on post-growth GC inside synchronous SyscallN callback")
	}
	if testCallbackInAddr != origInAddr {
		t.Fatalf("heap object address changed across copystack: got %#x want %#x", testCallbackInAddr, origInAddr)
	}
	if outVal != testOutputMagic {
		t.Fatalf("output sentinel mismatch: got %#x want %#x", outVal, testOutputMagic)
	}

	testActiveWeak = weak.Pointer[testHeapPayload]{}
	collected := false
	for range 12 {
		runtime.GC()
		if wp.Value() == nil {
			collected = true
			break
		}
	}
	if !collected {
		t.Fatal("weak.Value() remained non-nil after releasing all strong references")
	}
}

//go:noinline
func runCallbackGCStackStep() (wp weak.Pointer[testHeapPayload], origInAddr uintptr, outVal uint64) {
	inObj := allocGuaranteedHeap(testHeapPayload{magic: testInputMagic})
	outCell := allocGuaranteedHeap[uint64](0)
	stubObj := allocGuaranteedHeap(testCallbackObj{vtable: uintptr(unsafe.Pointer(&testCallbackStubVtable()[0]))})

	origInAddr = uintptr(unsafe.Pointer(inObj))
	wp = weak.Make(inObj)
	testActiveWeak = wp
	testCallbackRan = false
	testCallbackAliveBeforeGrow = false
	testCallbackAliveAfterGrow = false
	testCallbackInAddr = 0

	// Inline uintptr(unsafe.Pointer(...)) directly at the syscall.SyscallN call site
	// so Go's uintptrkeepalive keeps inObj, outCell, and stubObj live across callback GC.
	fn := comVtableFn(uintptr(unsafe.Pointer(stubObj)), 0)
	_, _, _ = syscall.SyscallN(fn, uintptr(unsafe.Pointer(stubObj)), uintptr(unsafe.Pointer(inObj)), uintptr(unsafe.Pointer(outCell)))

	outVal = *outCell
	return wp, origInAddr, outVal
}

func formatGUIDLower(g windows.GUID) string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

func winImplStructTable() map[string]structSnapshot {
	return map[string]structSnapshot{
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

func TestWindowsABIImplMatchesOracle(t *testing.T) {
	snap, err := loadEmbeddedABIOracleSnapshot()
	if err != nil {
		t.Fatalf("loadEmbeddedABIOracleSnapshot: %v", err)
	}

	gotStructs := winImplStructTable()
	if len(gotStructs) != len(expectedStructs) {
		t.Fatalf("winImplStructTable len=%d, want %d", len(gotStructs), len(expectedStructs))
	}
	for _, st := range expectedStructs {
		got, ok := gotStructs[st.Name]
		if !ok {
			t.Fatalf("missing Go struct layout entry for %s", st.Name)
		}
		if got.Size != st.Size {
			t.Fatalf("Go struct %s size=%d != expected %d", st.Name, got.Size, st.Size)
		}
		oracleSt, ok := snap.Structs[st.Name]
		if !ok {
			t.Fatalf("oracle snapshot missing struct %s", st.Name)
		}
		if got.Size != oracleSt.Size {
			t.Fatalf("Go struct %s size=%d != oracle %d", st.Name, got.Size, oracleSt.Size)
		}
		for _, f := range st.Fields {
			off, ok := got.Offsets[f.Name]
			if !ok {
				t.Fatalf("Go struct %s missing offset for field %s", st.Name, f.Name)
			}
			if off != f.Offset {
				t.Fatalf("Go struct %s.%s offset=%d != expected %d", st.Name, f.Name, off, f.Offset)
			}
			oracleOff, ok := oracleSt.Offsets[f.Name]
			if !ok {
				t.Fatalf("oracle struct %s missing offset for field %s", st.Name, f.Name)
			}
			if off != oracleOff {
				t.Fatalf("Go struct %s.%s offset=%d != oracle %d", st.Name, f.Name, off, oracleOff)
			}
		}
	}

	if len(winImplIIDTable) != 11 {
		t.Fatalf("winImplIIDTable len=%d, want 11", len(winImplIIDTable))
	}
	ifaceIID := make(map[string]string, len(comInterfaces))
	for _, iface := range comInterfaces {
		if iface.iid != "" {
			ifaceIID[iface.name] = iface.iid
		}
	}
	for name, g := range winImplIIDTable {
		got := formatGUIDLower(g)
		if want := ifaceIID[name]; got != want {
			t.Fatalf("Go IID %s=%q != comInterfaces %q", name, got, want)
		}
		if oracle := snap.IIDs[name]; got != oracle {
			t.Fatalf("Go IID %s=%q != oracle %q", name, got, oracle)
		}
	}

	whitelistSlot := make(map[string]int, len(comABIWhitelist))
	for _, m := range comABIWhitelist {
		if m.allowed {
			whitelistSlot[m.key()] = m.slot
		}
	}
	for key, gotSlot := range winImplSlotTable {
		wantSlot, ok := whitelistSlot[key]
		if !ok {
			t.Fatalf("winImplSlotTable entry %s missing from allowed comABIWhitelist", key)
		}
		if gotSlot != wantSlot {
			t.Fatalf("Go slot %s=%d != comABIWhitelist %d", key, gotSlot, wantSlot)
		}
		oracleSlot, ok := snap.Slots[key]
		if !ok {
			t.Fatalf("oracle snapshot missing slot %s", key)
		}
		if gotSlot != oracleSlot {
			t.Fatalf("Go slot %s=%d != oracle %d", key, gotSlot, oracleSlot)
		}
	}
	for key, m := range func() map[string]comMethodSpec {
		out := make(map[string]comMethodSpec)
		for _, spec := range comABIWhitelist {
			if spec.allowed && spec.requirement != slotDeferred {
				out[spec.key()] = spec
			}
		}
		return out
	}() {
		_ = m
		if _, ok := winImplSlotTable[key]; !ok {
			t.Fatalf("active whitelist slot %s missing from winImplSlotTable", key)
		}
	}
}

func TestD3D11Stage0EndToEndOnVM(t *testing.T) {
	requireDComp := os.Getenv("AMBI_GUI_TESTS") == "1"
	report, err := runPlatformSpike(requireDComp)
	if err != nil {
		t.Fatalf("runPlatformSpike(requireDComp=%v): %v", requireDComp, err)
	}
	if err := validateRequiredSlotHits(report, requireDComp); err != nil {
		t.Fatalf("validateRequiredSlotHits: %v", err)
	}
	if len(report.DXBCModules) != 13 {
		t.Fatalf("DXBCModules len=%d, want 13", len(report.DXBCModules))
	}
	if len(report.PipelineDraws) != 7 {
		t.Fatalf("PipelineDraws len=%d, want 7", len(report.PipelineDraws))
	}

	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if artDir := os.Getenv("AMBI_VM_ARTIFACTS"); artDir != "" {
		if err := os.MkdirAll(artDir, 0o755); err != nil {
			t.Fatalf("mkdir AMBI_VM_ARTIFACTS: %v", err)
		}
		outPath := filepath.Join(artDir, "d3d11-stage0-report-"+runtime.GOARCH+".json")
		if err := os.WriteFile(outPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatalf("write artifact %s: %v", outPath, err)
		}
		t.Logf("wrote Stage 0 report artifact: %s", outPath)
	}
	t.Logf("D3D11 Stage 0 PASS: adapter=%q luid=%s warp=%v fl=%#x dcomp=%s compiler=%s dxbc=13 draws=7 slots=%d",
		report.AdapterName, report.AdapterLUID, report.UsedWARP, report.FeatureLevel,
		report.DCompPath, report.D3DCompilerVersion, len(report.SlotHits))
}
