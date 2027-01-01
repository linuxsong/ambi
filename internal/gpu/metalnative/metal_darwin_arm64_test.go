//go:build darwin && arm64 && !ios

package metalnative

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openRequiredDevice(t *testing.T) *Device {
	t.Helper()
	dev, err := Open()
	if err != nil {
		t.Fatalf("metalnative.Open failed: %v", err)
	}
	return dev
}

func readBackRGBA(t *testing.T, dev *Device, tex webgpu.Texture, w, h uint32) []byte {
	t.Helper()
	bpr := (w*4 + 255) &^ 255
	bufSize := uint64(bpr) * uint64(h)
	buf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "readback",
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  bufSize,
	})
	if buf == 0 {
		t.Fatalf("CreateBuffer readback failed: %v", dev.Fault())
	}
	defer dev.ReleaseBuffer(buf)

	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
	)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	out := make([]byte, int(w*h*4))
	var mapErr error
	called := false
	dev.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		called = true
		mapErr = err
		if err != nil {
			return
		}
		for y := uint32(0); y < h; y++ {
			srcRow := int(y * bpr)
			dstRow := int(y * w * 4)
			copy(out[dstRow:dstRow+int(w*4)], data[srcRow:srcRow+int(w*4)])
		}
	})
	if !called || mapErr != nil {
		t.Fatalf("MapRead called=%v err=%v", called, mapErr)
	}
	return out
}

func TestOpenAdapterFilteringAndMetadata(t *testing.T) {
	if !Available() {
		t.Fatal("metalnative.Available returned false on darwin/arm64")
	}

	t.Run("SoftwareExplicitlyRejected", func(t *testing.T) {
		dev, rep, err := OpenWithOptions(OpenOptions{AdapterOverride: "software"})
		if dev != nil || err == nil {
			t.Fatalf("expected error for software adapter filter, got dev=%v err=%v", dev, err)
		}
		if stage, ok := webgpu.StageOf(err); !ok || stage != webgpu.StageAdapter {
			t.Fatalf("stage = (%v, %v), want StageAdapter (err=%v)", stage, ok, err)
		}
		if !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("err = %v, want ErrNoAdapter", err)
		}
		if rep == nil || len(rep.Candidates) == 0 || rep.ErrorStage != webgpu.StageAdapter {
			t.Fatalf("unexpected OpenReport: %+v", rep)
		}
	})

	t.Run("AdapterInfoContract", func(t *testing.T) {
		dev, rep, err := OpenWithOptions(OpenOptions{AdapterOverride: "hardware"})
		if err != nil {
			t.Fatalf("OpenWithOptions failed: %v", err)
		}
		defer dev.Close()

		info := dev.AdapterInfo()
		if info.Name == "" {
			t.Fatal("AdapterInfo.Name is empty")
		}
		if info.Backend != webgpu.BackendMetal {
			t.Fatalf("Backend = %v, want BackendMetal", info.Backend)
		}
		if info.DeviceID != 0 {
			t.Fatalf("DeviceID = %#x, want 0 (never spoof Metal registryID as PCI DeviceID)", info.DeviceID)
		}
		if info.MaxTextureDimension2D < 8192 {
			t.Fatalf("MaxTextureDimension2D = %d, want >= 8192", info.MaxTextureDimension2D)
		}
		if rep == nil || rep.Selected == nil || len(rep.Candidates) == 0 {
			t.Fatalf("incomplete OpenReport: %+v", rep)
		}
		reportTxt := rep.FormatDiagnosticReport("offscreen", []string{"AMBI_GPU_ADAPTER=hardware"})
		if !strings.Contains(reportTxt, "gpu_backend: Metal") {
			t.Fatalf("diagnostic report missing Metal backend:\n%s", reportTxt)
		}
	})
}

func TestShaderDigestRejection(t *testing.T) {
	dev := openRequiredDevice(t)
	defer dev.Close()

	if sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{
		Label: "tampered",
		Code:  "@vertex fn vs_main() -> @builtin(position) vec4<f32> { return vec4<f32>(0.0); }",
	}); sm != 0 {
		dev.ReleaseShaderModule(sm)
		t.Fatal("expected unknown WGSL to be rejected")
	}
	if err := dev.Fault(); err == nil {
		t.Fatal("expected Fault after unsupported shader source")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
	}
}

func TestReadOnlyStorageBufferAndNoVertexBufferGPU(t *testing.T) {
	const testWGSL = `
@group(0) @binding(0) var<storage, read> palette: array<vec4<f32>>;
struct Out { @builtin(position) pos: vec4<f32>, @location(0) color: vec4<f32> };
@vertex
fn vs_storage(@builtin(vertex_index) vi: u32) -> Out {
	var pts = array<vec2<f32>, 6>(
		vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(-1.0, 1.0),
		vec2<f32>(-1.0,  1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0,  1.0),
	);
	var o: Out;
	o.pos = vec4<f32>(pts[vi], 0.0, 1.0);
	o.color = palette[1u];
	return o;
}
@fragment
fn fs_storage(in: Out) -> @location(0) vec4<f32> {
	return in.color;
}
`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
struct Out {
	float4 pos [[position]];
	float4 color [[user(loc0)]];
};
vertex Out vs_storage(uint vi [[vertex_id]], device const float4* palette [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	Out o;
	o.pos = float4(pts[vi], 0.0, 1.0);
	o.color = palette[1u];
	return o;
}
fragment float4 fs_storage(Out in [[stage_in]]) {
	return in.color;
}
`

	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex},
		},
	})

	t.Run("PositiveRenderAndReadback", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "storage", Code: testWGSL})
		if sm == 0 {
			t.Fatalf("CreateShaderModule failed: %v", dev.Fault())
		}
		defer dev.ReleaseShaderModule(sm)

		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			Label:      "ro_storage",
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)

		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
		})
		defer dev.ReleasePipelineLayout(pl)

		// ArrayStride == 0 && Attributes == nil exercises no-vertex-buffer pipeline creation.
		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Label:         "storage_pipe",
			Layout:        pl,
			Module:        sm,
			VertexEntry:   "vs_storage",
			FragmentEntry: "fs_storage",
			Format:        webgpu.TextureFormatRGBA8Unorm,
			SourceFactor:  webgpu.BlendFactorOne,
			WriteMask:     webgpu.ColorWriteAll,
		})
		if pipe == 0 {
			t.Fatalf("CreateRenderPipeline failed: %v", dev.Fault())
		}
		defer dev.ReleaseRenderPipeline(pipe)

		storageBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Label: "palette",
			Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
			Size:  32,
		})
		defer dev.ReleaseBuffer(storageBuf)

		var raw [32]byte
		floats := [8]float32{
			0.1, 0.2, 0.3, 1.0, // slot 0
			0.2, 0.6, 0.8, 1.0, // slot 1 (drawn)
		}
		for i, f := range floats {
			binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(f))
		}
		dev.WriteBuffer(storageBuf, 0, raw[:])

		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout:     bgl,
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: storageBuf, Offset: 0, Size: 32},
			},
		})
		if bg == 0 {
			t.Fatalf("CreateBindGroup failed: %v", dev.Fault())
		}
		defer dev.ReleaseBindGroup(bg)

		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rtTex)
		rtView := dev.CreateTextureView(rtTex)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View:           rtView,
				LoadOperation:  webgpu.LoadOperationClear,
				StoreOperation: webgpu.StoreOperationStore,
			},
		})
		dev.SetPipeline(rp, pipe)
		dev.SetBindGroup(rp, 0, bg)
		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 4, 4)
		wantR, wantG, wantB, wantA := uint8(51), uint8(153), uint8(204), uint8(255)
		for i := 0; i < 16; i++ {
			off := i * 4
			if diffInt(px[off], wantR) > 1 || diffInt(px[off+1], wantG) > 1 || diffInt(px[off+2], wantB) > 1 || diffInt(px[off+3], wantA) > 1 {
				t.Fatalf("pixel %d = (%d,%d,%d,%d), want ~(%d,%d,%d,%d)", i, px[off], px[off+1], px[off+2], px[off+3], wantR, wantG, wantB, wantA)
			}
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
	})

	t.Run("UsageValidationRejectsMismatch", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		bglStorage := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		defer dev.ReleaseBindGroupLayout(bglStorage)

		uniformOnly := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageUniform,
			Size:  32,
		})
		defer dev.ReleaseBuffer(uniformOnly)

		if bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout:     bglStorage,
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: uniformOnly, Size: 32}},
		}); bg != 0 {
			dev.ReleaseBindGroup(bg)
			t.Fatal("expected Uniform-only buffer in ReadOnlyStorage binding to fail")
		}
		if dev.Fault() == nil {
			t.Fatal("expected Fault on buffer usage mismatch")
		}
	})

	t.Run("StorageBufferNonZeroOffsetAndCloseCleanup", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		// Test non-zero storage buffer offset (256-byte aligned slice into larger storage buffer).
		storageBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
			Size:  512,
		})
		var payload [32]byte
		floats := [8]float32{0, 0, 0, 0, 0.4, 0.8, 0.2, 1.0}
		for i, f := range floats {
			binary.LittleEndian.PutUint32(payload[i*4:], math.Float32bits(f))
		}
		dev.WriteBuffer(storageBuf, 256, payload[:])

		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout:     bgl,
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: storageBuf, Offset: 256, Size: 32}},
		})
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
		})
		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_storage", FragmentEntry: "fs_storage",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		rtView := dev.CreateTextureView(rtTex)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(rp, pipe)
		dev.SetBindGroup(rp, 0, bg)
		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 2, 2)
		if diffInt(px[0], 102) > 1 || diffInt(px[1], 204) > 1 || diffInt(px[2], 51) > 1 || px[3] != 255 {
			t.Fatalf("offset storage pixel = (%d,%d,%d,%d), want ~(102,204,51,255)", px[0], px[1], px[2], px[3])
		}
		// Leave resources intentionally un-released until dev.Close to verify finishCloseLocked cleanup order.
		dev.Close()
		snap := dev.snapshot()
		if !snap.closed || snap.liveHandles != 0 || snap.deferred != 0 || snap.leakedOnClose == 0 {
			t.Fatalf("close cleanup snapshot = %+v", snap)
		}
	})
}

func TestSubregionCopiesWriteMaskAndNonZeroOffsetsABI(t *testing.T) {
	const testWGSL = `
@vertex fn vs_solid(@builtin(vertex_index) vi: u32) -> @builtin(position) vec4<f32> {
	var pts = array<vec2<f32>, 6>(
		vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(-1.0, 1.0),
		vec2<f32>(-1.0,  1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0,  1.0),
	);
	return vec4<f32>(pts[vi], 0.0, 1.0);
}
@fragment fn fs_solid() -> @location(0) vec4<f32> {
	return vec4<f32>(1.0, 0.5, 0.25, 0.8);
}
`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
vertex float4 vs_solid(uint vi [[vertex_id]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return float4(pts[vi], 0.0, 1.0);
}
fragment float4 fs_solid() {
	return float4(1.0, 0.5, 0.25, 0.8);
}
`
	registerTestShader(t, testWGSL, shaderModuleSpec{msl: testMSL, vertexBufferIndex: 0})

	dev := openRequiredDevice(t)
	defer dev.Close()

	// 1. Subregion WriteTexture -> CopyTextureToTexture (non-zero origins) -> CopyTextureToBuffer (non-zero offset).
	srcTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	dstTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 20, Height: 20, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(srcTex)
	defer dev.ReleaseTexture(dstTex)

	// Upload a 5x3 patch with non-zero DataLayout.Offset=12 and stride=28 into srcTex at (3, 5).
	const bpr = 28
	const dataOffset = 12
	rawUpload := make([]byte, dataOffset+3*bpr)
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			off := dataOffset + y*bpr + x*4
			rawUpload[off+0] = uint8(10 + x*17)
			rawUpload[off+1] = uint8(20 + y*41)
			rawUpload[off+2] = uint8(100 + x + y*5)
			rawUpload[off+3] = 255
		}
	}
	dev.WriteTexture(
		webgpu.TextureCopy{Texture: srcTex, Origin: webgpu.Origin3D{X: 3, Y: 5}},
		rawUpload,
		webgpu.TextureDataLayout{Offset: dataOffset, BytesPerRow: bpr, RowsPerImage: 3},
		webgpu.Extent3D{Width: 5, Height: 3, DepthOrArrayLayers: 1},
	)

	// Blit 4x2 sub-patch from (4, 6) in srcTex to (9, 7) in dstTex.
	const bufOff = 64
	const outBPR = 256
	outBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  bufOff + 2*outBPR,
	})
	defer dev.ReleaseBuffer(outBuf)

	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToTexture(enc,
		webgpu.TextureCopy{Texture: srcTex, Origin: webgpu.Origin3D{X: 4, Y: 6}},
		webgpu.TextureCopy{Texture: dstTex, Origin: webgpu.Origin3D{X: 9, Y: 7}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1},
	)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: dstTex, Origin: webgpu.Origin3D{X: 9, Y: 7}},
		webgpu.BufferCopy{Buffer: outBuf, Layout: webgpu.TextureDataLayout{Offset: bufOff, BytesPerRow: outBPR, RowsPerImage: 2}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1},
	)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	dev.MapRead(outBuf, bufOff, webgpu.WholeSize, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead subregion failed: %v", err)
		}
		for y := 0; y < 2; y++ {
			for x := 0; x < 4; x++ {
				got := data[y*outBPR+x*4 : y*outBPR+x*4+4]
				sx, sy := x+1, y+1
				want := [4]byte{uint8(10 + sx*17), uint8(20 + sy*41), uint8(100 + sx + sy*5), 255}
				if got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
					t.Fatalf("subregion copy (%d,%d) = %v, want %v", x, y, got, want)
				}
			}
		}
	})

	// 2. ColorWriteMask transposition: write only Green (0x02) and Alpha (0x08).
	sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
	defer dev.ReleaseShaderModule(sm)
	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
	defer dev.ReleasePipelineLayout(pl)
	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout:        pl,
		Module:        sm,
		VertexEntry:   "vs_solid",
		FragmentEntry: "fs_solid",
		Format:        webgpu.TextureFormatRGBA8Unorm,
		SourceFactor:  webgpu.BlendFactorOne,
		WriteMask:     0x02 | 0x08, // Green + Alpha only
	})
	defer dev.ReleaseRenderPipeline(pipe)

	rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(rtTex)
	rtView := dev.CreateTextureView(rtTex)
	defer dev.ReleaseTextureView(rtView)

	enc2 := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           rtView,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.2, Green: 0.0, Blue: 0.6, Alpha: 0.0},
		},
	})
	dev.SetPipeline(rp, pipe)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.EndRenderPass(rp)
	cb2 := dev.Finish(enc2)
	dev.ReleaseCommandEncoder(enc2)
	dev.Submit(cb2)
	dev.ReleaseCommandBuffer(cb2)

	px := readBackRGBA(t, dev, rtTex, 4, 4)
	// R & B stay at ClearValue (~51, ~153); G & A take shader output (~128, ~204).
	if diffInt(px[0], 51) > 1 || diffInt(px[1], 128) > 1 || diffInt(px[2], 153) > 1 || diffInt(px[3], 204) > 1 {
		t.Fatalf("ColorWriteMask(G|A) pixel = (%d,%d,%d,%d), want ~(51,128,153,204)", px[0], px[1], px[2], px[3])
	}
}

func TestResourceLifecycleDeferredAndMapReadReentrancy(t *testing.T) {
	t.Run("ReleaseWhilePendingDefersUntilDrain", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		gate := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, _ uint64, abort <-chan struct{}) {
			if devID != dev.id {
				return
			}
			select {
			case <-gate:
			case <-abort:
			}
		})

		src := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: src},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)

		// Release everything immediately while completion is held in flight.
		dev.ReleaseCommandBuffer(cb)
		dev.ReleaseTexture(src)
		dev.ReleaseBuffer(buf)

		snap := dev.snapshot()
		if !snap.hasPending || snap.deferred == 0 || snap.liveHandles != 0 {
			close(gate)
			t.Fatalf("while pending: %+v", snap)
		}

		close(gate)
		dev.WaitIdle()
		snap = dev.snapshot()
		if snap.hasPending || snap.deferred != 0 || snap.liveHandles != 0 {
			t.Fatalf("after WaitIdle: %+v, want drained with zero leaks", snap)
		}
	})

	t.Run("MultipleSubmitsWithoutMapReadCleanedOnClose", func(t *testing.T) {
		dev := openRequiredDevice(t)
		for i := 0; i < 5; i++ {
			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
				Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			buf := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageCopyDestination,
				Size:  8 * 256,
			})
			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: tex},
				webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 8}},
				webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
			)
			cb := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			dev.Submit(cb)
			dev.ReleaseCommandBuffer(cb)
			dev.ReleaseTexture(tex)
			dev.ReleaseBuffer(buf)
		}
		dev.Close()
		// Close must be idempotent.
		dev.Close()

		snap := dev.snapshot()
		if !snap.closed || snap.hasPending || snap.deferred != 0 || snap.liveHandles != 0 || snap.leakedOnClose != 0 || snap.completedSeq != 5 {
			t.Fatalf("after Close: %+v", snap)
		}
	})

	t.Run("NestedMapReadLIFOAndReentrancyReleaseClose", func(t *testing.T) {
		dev := openRequiredDevice(t)

		bufA := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  16,
		})
		bufB := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  16,
		})
		dev.WriteBuffer(bufA, 0, []byte("AAAAAAAAAAAAAAAA"))
		dev.WriteBuffer(bufB, 0, []byte("BBBBBBBBBBBBBBBB"))

		outerDone := false
		innerDone := false
		dev.MapRead(bufA, 0, 16, func(a []byte, err error) {
			if err != nil {
				t.Fatalf("outer MapRead failed: %v", err)
			}
			dev.MapRead(bufB, 0, 16, func(b []byte, err error) {
				if err != nil {
					t.Fatalf("inner MapRead failed: %v", err)
				}
				if string(b) != "BBBBBBBBBBBBBBBB" {
					t.Fatalf("inner slice = %q", b)
				}
				// Reentrantly release both buffers and close device from the inner callback.
				dev.ReleaseBuffer(bufA)
				dev.Close()
				dev.ReleaseBuffer(bufB)
				innerDone = true
			})
			// Outer slice must stay valid until outer callback returns.
			if string(a) != "AAAAAAAAAAAAAAAA" {
				t.Fatalf("outer slice corrupted after nested Close/ReleaseBuffer: %q", a)
			}
			outerDone = true
		})

		if !outerDone || !innerDone {
			t.Fatalf("callbacks did not complete: outer=%v inner=%v", outerDone, innerDone)
		}
		snap := dev.snapshot()
		if !snap.closed || snap.closing || snap.liveHandles != 0 || snap.deferred != 0 || snap.leakedOnClose != 0 {
			t.Fatalf("post-reentrant close snapshot = %+v", snap)
		}
	})

	t.Run("WriteConflictWaitsForInFlightSubmission", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(tex)

		buf1 := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		defer dev.ReleaseBuffer(buf1)

		red := make([]byte, 4*4*4)
		blue := make([]byte, 4*4*4)
		for i := 0; i < 16; i++ {
			red[i*4+0], red[i*4+3] = 255, 255
			blue[i*4+2], blue[i*4+3] = 255, 255
		}

		// Upload red, copy to buf1 and submit WITHOUT draining.
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, red,
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: buf1, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		// Immediately overwrite the same tex with blue; Metal backend must drain in-flight work before replaceRegion.
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, blue,
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})

		dev.MapRead(buf1, 0, 4*256, func(data []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead buf1: %v", err)
			}
			if data[0] != 255 || data[1] != 0 || data[2] != 0 || data[3] != 255 {
				t.Fatalf("in-flight red overwritten by subsequent WriteTexture: got (%d,%d,%d,%d)", data[0], data[1], data[2], data[3])
			}
		})
	})
}

func TestCommandBufferErrorsDeviceLossAndConcurrentQueries(t *testing.T) {
	t.Run("SubmissionErrorLatchesFaultAndDrainsResources", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  16,
		})
		dev.injectNextCmdBufferError(1) // MTLCommandBufferErrorInternal
		enc := dev.CreateCommandEncoder()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)
		dev.WaitIdle()

		err := dev.Fault()
		if err == nil {
			t.Fatal("expected Fault after command buffer error")
		}
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
			t.Fatalf("stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
		}
		if dev.DeviceLost() {
			t.Fatal("internal error must not mark DeviceLost")
		}

		// MapRead on a faulted device must invoke done exactly once with the fault error.
		calls := 0
		dev.MapRead(buf, 0, 16, func(_ []byte, rerr error) {
			calls++
			if rerr == nil {
				t.Fatal("expected MapRead error on faulted device")
			}
		})
		if calls != 1 {
			t.Fatalf("MapRead callback calls = %d, want 1", calls)
		}
		dev.ReleaseBuffer(buf)
		if snap := dev.snapshot(); snap.liveHandles != 0 || snap.deferred != 0 {
			t.Fatalf("leaked resources after fault: %+v", snap)
		}
	})

	for _, tc := range []struct {
		name string
		code int64
	}{
		{name: "AccessRevokedMarksDeviceLostAndConcurrentPollSafe", code: int64(mtlCommandBufferErrorAccessRevoked)},
		{name: "DeviceRemovedMarksDeviceLostAndConcurrentPollSafe", code: int64(mtlCommandBufferErrorDeviceRemoved)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()

			var wg sync.WaitGroup
			var lostBeforeFault atomic.Bool
			stop := make(chan struct{})
			for range 4 {
				wg.Go(func() {
					for {
						select {
						case <-stop:
							return
						default:
							if dev.DeviceLost() && dev.Fault() == nil {
								lostBeforeFault.Store(true)
							}
							_ = dev.Fault()
						}
					}
				})
			}

			dev.injectNextCmdBufferError(tc.code)
			enc := dev.CreateCommandEncoder()
			cb := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			dev.Submit(cb)
			dev.ReleaseCommandBuffer(cb)
			dev.WaitIdle()
			close(stop)
			wg.Wait()

			if lostBeforeFault.Load() {
				t.Fatal("observed DeviceLost()==true while Fault()==nil")
			}

			if !dev.DeviceLost() {
				t.Fatalf("expected DeviceLost after error code %d", tc.code)
			}
			if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDeviceLost {
				t.Fatalf("stage = (%v, %v), want StageDeviceLost", st, ok)
			}
			// New resource allocation must return 0 once lost.
			if b := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16}); b != 0 {
				dev.ReleaseBuffer(b)
				t.Fatal("CreateBuffer succeeded after device loss")
			}
		})
	}

	t.Run("ResourceCreateReleaseChurn200", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		for i := 0; i < 200; i++ {
			b := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 64})
			tex := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm})
			tv := dev.CreateTextureView(tex)
			s := dev.CreateSampler(webgpu.SamplerDescriptor{Nearest: i%2 == 0})
			dev.ReleaseTextureView(tv)
			dev.ReleaseTexture(tex)
			dev.ReleaseSampler(s)
			dev.ReleaseBuffer(b)
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault during churn: %v", dev.Fault())
		}
		if snap := dev.snapshot(); snap.liveHandles != 0 || snap.deferred != 0 {
			t.Fatalf("leaks after churn: %+v", snap)
		}
	})

	t.Run("DestroyForTestAndLoseDeviceHelpers", func(t *testing.T) {
		d1 := openRequiredDevice(t)
		defer d1.Close()
		if d1.OpenReport() == nil || d1.OpenReport().Selected == nil {
			t.Fatalf("OpenReport missing Selected: %+v", d1.OpenReport())
		}
		if err := d1.DestroyForTest(); err != nil {
			t.Fatalf("DestroyForTest: %v", err)
		}
		if !d1.DeviceLost() {
			t.Fatal("DestroyForTest did not mark DeviceLost")
		}
		if st, ok := webgpu.StageOf(d1.Fault()); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("DestroyForTest stage = (%v, %v), want StageDeviceLost", st, ok)
		}

		d2 := openRequiredDevice(t)
		defer d2.Close()
		d2.LoseDevice()
		if !d2.DeviceLost() {
			t.Fatal("LoseDevice did not mark DeviceLost")
		}
	})

	t.Run("AdapterFiltersAndValidationBoundaries", func(t *testing.T) {
		if _, _, err := OpenWithOptions(OpenOptions{AdapterOverride: "nonexistent-metal-gpu"}); !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("name filter err = %v, want ErrNoAdapter", err)
		}
		if _, _, err := OpenWithOptions(OpenOptions{AdapterOverride: "0x106b:0x9999"}); !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("vendor:device filter err = %v, want ErrNoAdapter", err)
		}
		if _, _, err := OpenWithOptions(OpenOptions{AdapterOverride: "0xdead"}); !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("device hex filter err = %v, want ErrNoAdapter", err)
		}

		dev := openRequiredDevice(t)
		defer dev.Close()
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		tv := dev.CreateTextureView(tex)
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: tv, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		// Out-of-bounds scissor must fail validation.
		dev.SetScissorRect(rp, 2, 2, 4, 4)
		if dev.Fault() == nil {
			t.Fatal("expected Fault on out-of-bounds SetScissorRect")
		}
		// Finish with an unclosed render pass must close the pass safely and return 0.
		if cb := dev.Finish(enc); cb != 0 {
			dev.ReleaseCommandBuffer(cb)
			t.Fatal("Finish with open render pass returned non-zero handle")
		}
		dev.ReleaseCommandEncoder(enc)
		dev.ReleaseTextureView(tv)
		dev.ReleaseTexture(tex)
	})
}

func TestSubmitZeroFlushesWithoutFault(t *testing.T) {
	dev := openRequiredDevice(t)
	defer dev.Close()

	before := dev.snapshot()
	dev.Submit(0)
	dev.Submit(0)
	if dev.Fault() != nil {
		t.Fatalf("Submit(0) on healthy device faulted: %v", dev.Fault())
	}
	if after := dev.snapshot(); after.nextSeq != before.nextSeq || after.hasPending {
		t.Fatalf("Submit(0) mutated submission state: before=%+v after=%+v", before, after)
	}

	// Submit(0) while a real command buffer is in flight must stay healthy.
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(tex)
	tv := dev.CreateTextureView(tex)
	defer dev.ReleaseTextureView(tv)

	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           tv,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.5, Green: 0.25, Blue: 0.75, Alpha: 1},
		},
	})
	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)
	dev.Submit(0)

	if dev.Fault() != nil {
		t.Fatalf("Submit(0) while pending faulted: %v", dev.Fault())
	}
	px := readBackRGBA(t, dev, tex, 4, 4)
	if diffInt(px[0], 128) > 1 || diffInt(px[1], 64) > 1 || diffInt(px[2], 191) > 1 || px[3] != 255 {
		t.Fatalf("pixel after Submit(0) = (%d,%d,%d,%d)", px[0], px[1], px[2], px[3])
	}
}

func TestReleaseBoundResourcesBeforeDrawAndAcrossPipelineSwitch(t *testing.T) {
	const testWGSL = `// release-bound-resources-test
@group(0) @binding(0) var<uniform> tint: vec4<f32>;
@vertex fn vs_main(@location(0) inst: vec4<f32>) -> @builtin(position) vec4<f32> { return inst + tint; }
@fragment fn fs_a() -> @location(0) vec4<f32> { return tint; }
@fragment fn fs_b() -> @location(0) vec4<f32> { return tint; }
`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
struct VertIn {
	float4 inst [[attribute(0)]];
};
struct VertOut {
	float4 pos [[position]];
	float4 col [[user(loc0)]];
};
vertex VertOut vs_main(uint vi [[vertex_id]], VertIn in [[stage_in]], constant float4& tint [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	VertOut o;
	o.pos = float4(pts[vi], 0.0, 1.0);
	o.col = in.inst * tint;
	return o;
}
fragment float4 fs_a(VertOut in [[stage_in]]) { return in.col; }
fragment float4 fs_b(VertOut in [[stage_in]]) { return float4(in.col.zyx, in.col.w); }
`
	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex},
		},
	})

	packFloat4 := func(a, b, c, d float32) []byte {
		var raw [16]byte
		for i, v := range [4]float32{a, b, c, d} {
			binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(v))
		}
		return raw[:]
	}

	makeSetup := func(t *testing.T, dev *Device) (pipeA, pipeB webgpu.RenderPipeline, bg webgpu.BindGroup, vbuf, ubuf webgpu.Buffer, rtTex webgpu.Texture, rtView webgpu.TextureView) {
		t.Helper()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
		})
		attrs := []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}}
		pipeA = dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_main", FragmentEntry: "fs_a",
			ArrayStride: 16, Attributes: attrs, Format: webgpu.TextureFormatRGBA8Unorm,
			SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		pipeB = dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_main", FragmentEntry: "fs_b",
			ArrayStride: 16, Attributes: attrs, Format: webgpu.TextureFormatRGBA8Unorm,
			SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		dev.ReleasePipelineLayout(pl)
		dev.ReleaseShaderModule(sm)

		ubuf = dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.WriteBuffer(ubuf, 0, packFloat4(1.0, 0.5, 0.25, 1.0))
		vbuf = dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.WriteBuffer(vbuf, 0, packFloat4(0.8, 1.0, 1.0, 1.0))

		bg = dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubuf, Offset: 0, Size: 16}},
		})
		dev.ReleaseBindGroupLayout(bgl)

		rtTex = dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		rtView = dev.CreateTextureView(rtTex)
		if dev.Fault() != nil {
			t.Fatalf("setup failed: %v", dev.Fault())
		}
		return
	}

	t.Run("ReleaseAllBeforeDrawAndSelfRebind", func(t *testing.T) {
		dev := openRequiredDevice(t)
		pipeA, pipeB, bg, vbuf, ubuf, rtTex, rtView := makeSetup(t, dev)
		dev.ReleaseRenderPipeline(pipeB)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		// Rebind each handle twice to exercise self-assignment retain-before-release safety.
		dev.SetPipeline(rp, pipeA)
		dev.SetPipeline(rp, pipeA)
		dev.SetBindGroup(rp, 0, bg)
		dev.SetBindGroup(rp, 0, bg)
		dev.SetVertexBuffer(rp, 0, vbuf, 0, 16)
		dev.SetVertexBuffer(rp, 0, vbuf, 0, 16)

		// Release every bound handle BEFORE Draw so only renderPassRes snapshots keep Metal objects alive.
		dev.ReleaseRenderPipeline(pipeA)
		dev.ReleaseBindGroup(bg)
		dev.ReleaseBuffer(vbuf)
		dev.ReleaseBuffer(ubuf)
		dev.ReleaseTextureView(rtView)

		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 4, 4)
		dev.ReleaseTexture(rtTex)
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
		// Expected col = (0.8*1.0, 1.0*0.5, 1.0*0.25, 1.0) => ~(204, 128, 64, 255).
		if diffInt(px[0], 204) > 1 || diffInt(px[1], 128) > 1 || diffInt(px[2], 64) > 1 || px[3] != 255 {
			t.Fatalf("pixel = (%d,%d,%d,%d), want ~(204,128,64,255)", px[0], px[1], px[2], px[3])
		}
		dev.Close()
		if snap := dev.snapshot(); snap.liveHandles != 0 || snap.deferred != 0 || snap.leakedOnClose != 0 {
			t.Fatalf("close snapshot leaked: %+v", snap)
		}
	})

	t.Run("ReleaseBindGroupThenSwitchPipelineAndRedraw", func(t *testing.T) {
		dev := openRequiredDevice(t)
		pipeA, pipeB, bg, vbuf, ubuf, rtTex, rtView := makeSetup(t, dev)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(rp, pipeA)
		dev.SetBindGroup(rp, 0, bg)
		dev.SetVertexBuffer(rp, 0, vbuf, 0, 16)
		// Release bg immediately; second Draw after switching to pipeB re-applies bg from pass snapshot.
		dev.ReleaseBindGroup(bg)
		dev.ReleaseBuffer(ubuf)

		dev.Draw(rp, 6, 1, 0, 0)
		dev.SetPipeline(rp, pipeB)
		dev.ReleaseRenderPipeline(pipeA)
		dev.ReleaseRenderPipeline(pipeB)
		dev.ReleaseBuffer(vbuf)
		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.ReleaseTextureView(rtView)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 4, 4)
		dev.ReleaseTexture(rtTex)
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
		// fs_b draws (col.z, col.y, col.x, 1) with BlendFactorOne over fs_a (204,128,64) => saturated (255,255,255,255).
		// Using ClearValue=0 and BlendFactorOne over alpha=1: dst_factor = 1-1 = 0, so output = fs_b = ~(64, 128, 204, 255).
		if diffInt(px[0], 64) > 1 || diffInt(px[1], 128) > 1 || diffInt(px[2], 204) > 1 || px[3] != 255 {
			t.Fatalf("post-switch pixel = (%d,%d,%d,%d), want ~(64,128,204,255)", px[0], px[1], px[2], px[3])
		}
		dev.Close()
		if snap := dev.snapshot(); snap.liveHandles != 0 || snap.deferred != 0 || snap.leakedOnClose != 0 {
			t.Fatalf("close snapshot leaked: %+v", snap)
		}
	})

	t.Run("SwitchPipelineWithDifferentGroupBindingLayoutRebinds", func(t *testing.T) {
		const diffWGSL = "// switch-pipeline-different-group-bindings-test"
		const diffMSL = `
#include <metal_stdlib>
using namespace metal;
struct VOut { float4 pos [[position]]; float4 col [[user(loc0)]]; };
vertex VOut vs_only0(uint vi [[vertex_id]], constant float4& u0 [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return VOut{float4(pts[vi], 0.0, 1.0), u0};
}
fragment float4 fs_only0(VOut in [[stage_in]]) { return in.col; }
fragment float4 fs_use1(VOut in [[stage_in]], constant float4& u1 [[buffer(0)]]) { return u1; }
`
		registerTestShader(t, diffWGSL, shaderModuleSpec{
			msl:               diffMSL,
			vertexBufferIndex: 1,
			resolveBindings: func(vs, fs string) ([]metalBindingTarget, bool) {
				u0 := metalBindingTarget{
					group: 0, binding: 0, kind: bindingBuffer, index: 0,
					stages: webgpu.ShaderStageVertex, minSize: 16,
					bufferType: webgpu.BufferBindingUniform,
				}
				u1 := metalBindingTarget{
					group: 0, binding: 1, kind: bindingBuffer, index: 0,
					stages: webgpu.ShaderStageFragment, minSize: 16,
					bufferType: webgpu.BufferBindingUniform,
				}
				switch fs {
				case "fs_only0":
					return []metalBindingTarget{u0}, true
				case "fs_use1":
					return []metalBindingTarget{u0, u1}, true
				default:
					return nil, false
				}
			},
		})

		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: diffWGSL})
		defer dev.ReleaseShaderModule(sm)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl},
		})
		defer dev.ReleasePipelineLayout(pl)
		pipe0 := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_only0", FragmentEntry: "fs_only0",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		defer dev.ReleaseRenderPipeline(pipe0)
		pipe1 := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_only0", FragmentEntry: "fs_use1",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		defer dev.ReleaseRenderPipeline(pipe1)

		u0Buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(u0Buf)
		dev.WriteBuffer(u0Buf, 0, packFloat4(1.0, 0.0, 0.0, 1.0))
		u1Buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(u1Buf)
		dev.WriteBuffer(u1Buf, 0, packFloat4(0.2, 0.8, 0.6, 1.0))

		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: u0Buf, Offset: 0, Size: 16},
				{Binding: 1, Buffer: u1Buf, Offset: 0, Size: 16},
			},
		})
		defer dev.ReleaseBindGroup(bg)

		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rtTex)
		rtView := dev.CreateTextureView(rtTex)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetBindGroup(rp, 0, bg)
		dev.SetPipeline(rp, pipe0)
		dev.Draw(rp, 6, 1, 0, 0)
		// Switch to pipe1 whose @group(0) adds fragment @binding(1) without calling SetBindGroup again.
		dev.SetPipeline(rp, pipe1)
		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 2, 2)
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
		if diffInt(px[0], 51) > 1 || diffInt(px[1], 204) > 1 || diffInt(px[2], 153) > 1 || px[3] != 255 {
			t.Fatalf("rebound pipeline pixel = (%d,%d,%d,%d), want ~(51,204,153,255)", px[0], px[1], px[2], px[3])
		}
	})
}

func TestExplicitPipelineLayoutValidationMatchesShaderBindings(t *testing.T) {
	const testWGSL = `// explicit-layout-validation-test
@group(0) @binding(0) var<uniform> u: vec4<f32>;
@vertex fn vs_v() -> @builtin(position) vec4<f32> { return u; }
@fragment fn fs_v() -> @location(0) vec4<f32> { return vec4<f32>(1.0); }
`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
struct VOut { float4 pos [[position]]; float4 col [[user(loc0)]]; };
vertex VOut vs_v(uint vi [[vertex_id]], constant float4& u [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return VOut{float4(pts[vi], 0.0, 1.0), u};
}
fragment float4 fs_v(VOut in [[stage_in]]) { return in.col; }
`
	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex},
		},
	})

	rejectCases := []struct {
		name    string
		nilPL   bool
		entries []webgpu.BindGroupLayoutEntry
	}{
		{name: "ZeroPipelineLayout", nilPL: true},
		{name: "EmptyPipelineLayout", entries: nil},
		{
			name: "MismatchedKindTextureInsteadOfBuffer",
			entries: []webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, TextureSample: webgpu.TextureSampleFloat},
			},
		},
		{
			name: "MissingVertexVisibilityStage",
			entries: []webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingUniform},
			},
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()
			sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
			defer dev.ReleaseShaderModule(sm)

			var pl webgpu.PipelineLayout
			if !tc.nilPL {
				if len(tc.entries) == 0 {
					pl = dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
				} else {
					var desc webgpu.BindGroupLayoutDescriptor
					desc.EntryCount = uint32(len(tc.entries))
					copy(desc.Entries[:], tc.entries)
					bgl := dev.CreateBindGroupLayout(desc)
					defer dev.ReleaseBindGroupLayout(bgl)
					pl = dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
						BindGroupLayoutCount: 1,
						BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
					})
				}
				defer dev.ReleasePipelineLayout(pl)
			}

			pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
				Layout: pl, Module: sm, VertexEntry: "vs_v", FragmentEntry: "fs_v",
				Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
			})
			if pipe != 0 {
				dev.ReleaseRenderPipeline(pipe)
				t.Fatalf("case %s unexpectedly created pipeline", tc.name)
			}
			if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
				t.Fatalf("case %s fault stage = (%v, %v), want StageDevice (err=%v)", tc.name, st, ok, dev.Fault())
			}
		})
	}

	t.Run("SupersetVisibilityClampedToShaderStages", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		defer dev.ReleaseShaderModule(sm)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex | webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
		})
		defer dev.ReleasePipelineLayout(pl)
		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_v", FragmentEntry: "fs_v",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		if pipe == 0 {
			t.Fatalf("superset visibility layout rejected: %v", dev.Fault())
		}
		defer dev.ReleaseRenderPipeline(pipe)

		ubuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(ubuf)
		var raw [16]byte
		for i, v := range [4]float32{0.2, 0.8, 0.4, 1.0} {
			binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(v))
		}
		dev.WriteBuffer(ubuf, 0, raw[:])
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubuf, Offset: 0, Size: 16}},
		})
		defer dev.ReleaseBindGroup(bg)

		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rtTex)
		rtView := dev.CreateTextureView(rtTex)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(rp, pipe)
		dev.SetBindGroup(rp, 0, bg)
		dev.Draw(rp, 6, 1, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 2, 2)
		if diffInt(px[0], 51) > 1 || diffInt(px[1], 204) > 1 || diffInt(px[2], 102) > 1 || px[3] != 255 {
			t.Fatalf("superset pixel = (%d,%d,%d,%d), want ~(51,204,102,255)", px[0], px[1], px[2], px[3])
		}
	})

	t.Run("ResolvedBindingsCallbackValidation", func(t *testing.T) {
		const reqWGSL = "// resolved-bindings-validation-test"
		registerTestShader(t, reqWGSL, shaderModuleSpec{
			msl:               testMSL,
			vertexBufferIndex: 1,
			resolveBindings: func(vs, fs string) ([]metalBindingTarget, bool) {
				if vs != "vs_v" || fs != "fs_v" {
					return nil, false
				}
				return []metalBindingTarget{
					{
						group: 0, binding: 0, kind: bindingBuffer, index: 0,
						stages: webgpu.ShaderStageVertex, minSize: 16,
						bufferType: webgpu.BufferBindingUniform,
					},
					{
						group: 0, binding: 1, kind: bindingTexture, index: 0,
						stages:        webgpu.ShaderStageFragment,
						textureSample: webgpu.TextureSampleUnfilterableFloat,
					},
				}, true
			},
		})

		cases := []struct {
			name     string
			fsEntry  string
			entries  []webgpu.BindGroupLayoutEntry
			wantFail bool
		}{
			{
				name:     "UnknownEntryPoints",
				fsEntry:  "fs_missing",
				entries:  []webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
				wantFail: true,
			},
			{
				name:     "TooFewGroups",
				fsEntry:  "fs_v",
				entries:  nil,
				wantFail: true,
			},
			{
				name:     "MissingRequiredBinding",
				fsEntry:  "fs_v",
				entries:  []webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
				wantFail: true,
			},
			{
				name:    "MismatchedRequiredType",
				fsEntry: "fs_v",
				entries: []webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
					{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
				},
				wantFail: true,
			},
			{
				name:    "MissingRequiredStage",
				fsEntry: "fs_v",
				entries: []webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingUniform},
					{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
				},
				wantFail: true,
			},
			{
				name:    "FilterableFloatSatisfiesUnfilterableRequirement",
				fsEntry: "fs_v",
				entries: []webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
					{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
				},
				wantFail: false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dev := openRequiredDevice(t)
				defer dev.Close()
				sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: reqWGSL})
				defer dev.ReleaseShaderModule(sm)

				var pl webgpu.PipelineLayout
				if len(tc.entries) == 0 {
					pl = dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
				} else {
					var desc webgpu.BindGroupLayoutDescriptor
					desc.EntryCount = uint32(len(tc.entries))
					copy(desc.Entries[:], tc.entries)
					bgl := dev.CreateBindGroupLayout(desc)
					defer dev.ReleaseBindGroupLayout(bgl)
					pl = dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
						BindGroupLayoutCount: 1,
						BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
					})
				}
				defer dev.ReleasePipelineLayout(pl)

				pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
					Layout: pl, Module: sm, VertexEntry: "vs_v", FragmentEntry: tc.fsEntry,
					Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
				})
				if tc.wantFail {
					if pipe != 0 || dev.Fault() == nil {
						t.Fatalf("case %s expected rejection, got pipe=%d fault=%v", tc.name, pipe, dev.Fault())
					}
					return
				}
				if pipe == 0 || dev.Fault() != nil {
					t.Fatalf("case %s expected success, got pipe=%d fault=%v", tc.name, pipe, dev.Fault())
				}
				dev.ReleaseRenderPipeline(pipe)
			})
		}
	})
}

func TestCopyTextureToBufferMinSizeAndAlignmentValidation(t *testing.T) {
	t.Run("MinimalWebGPUBuffer784BytesSucceeds", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(tex)
		src := make([]byte, 4*4*4)
		for i := range src {
			src[i] = byte((i*13 + 7) & 0xff)
		}
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, src,
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})

		// Exact WebGPU minimum size for 4x4 RGBA8 with bpr=256: 3*256 + 16 = 784 bytes.
		const minSize = 3*256 + 16
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  minSize,
		})
		defer dev.ReleaseBuffer(buf)

		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		dev.MapRead(buf, 0, minSize, func(data []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead 784B failed: %v", err)
			}
			for y := 0; y < 4; y++ {
				gotRow := data[y*256 : y*256+16]
				wantRow := src[y*16 : y*16+16]
				for i := range wantRow {
					if gotRow[i] != wantRow[i] {
						t.Fatalf("row %d byte %d = %d, want %d", y, i, gotRow[i], wantRow[i])
					}
				}
			}
		})
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
	})

	t.Run("SingleRowZeroBytesPerRowSucceeds", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(tex)
		src := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, src,
			webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  16,
		})
		defer dev.ReleaseBuffer(buf)

		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 0}},
			webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1},
		)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		dev.MapRead(buf, 0, 16, func(data []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead single row failed: %v", err)
			}
			for i := range src {
				if data[i] != src[i] {
					t.Fatalf("byte %d = %d, want %d", i, data[i], src[i])
				}
			}
		})
	})

	t.Run("R8UnormBytesPerRowExceedsMetalBlitLimit", func(t *testing.T) {
		const bpr = 33024 // 256-byte aligned and > 32768 * bpp (1)
		for _, tc := range []struct {
			name   string
			height uint32
			origin webgpu.Origin3D
			offset uint64
		}{
			{name: "Height1", height: 1, origin: webgpu.Origin3D{X: 2, Y: 1}, offset: 3},
			{name: "Height2", height: 2, origin: webgpu.Origin3D{X: 1, Y: 2}, offset: 7},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dev := openRequiredDevice(t)
				defer dev.Close()
				const texW, texH = 8, 6
				const copyW = 5
				tex := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
					Size:   webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1},
					Format: webgpu.TextureFormatR8Unorm,
				})
				defer dev.ReleaseTexture(tex)

				src := make([]byte, texW*texH)
				for y := 0; y < texH; y++ {
					for x := 0; x < texW; x++ {
						src[y*texW+x] = byte(20 + y*29 + x*11)
					}
				}
				dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, src,
					webgpu.TextureDataLayout{BytesPerRow: texW, RowsPerImage: texH},
					webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1})

				bufSize := tc.offset + uint64(tc.height-1)*bpr + copyW
				buf := dev.CreateBuffer(webgpu.BufferDescriptor{
					Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
					Size:  bufSize,
				})
				defer dev.ReleaseBuffer(buf)

				enc := dev.CreateCommandEncoder()
				dev.CopyTextureToBuffer(enc,
					webgpu.TextureCopy{Texture: tex, Origin: tc.origin},
					webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: tc.offset, BytesPerRow: bpr, RowsPerImage: tc.height}},
					webgpu.Extent3D{Width: copyW, Height: tc.height, DepthOrArrayLayers: 1},
				)
				cb := dev.Finish(enc)
				dev.ReleaseCommandEncoder(enc)
				dev.Submit(cb)
				dev.ReleaseCommandBuffer(cb)

				dev.MapRead(buf, 0, bufSize, func(data []byte, err error) {
					if err != nil {
						t.Fatalf("MapRead failed: %v", err)
					}
					for y := uint32(0); y < tc.height; y++ {
						for x := uint32(0); x < copyW; x++ {
							got := data[tc.offset+uint64(y)*bpr+uint64(x)]
							want := src[(tc.origin.Y+y)*texW+(tc.origin.X+x)]
							if got != want {
								t.Fatalf("%s (%d,%d) = %d, want %d", tc.name, x, y, got, want)
							}
						}
					}
				})
				if dev.Fault() != nil {
					t.Fatalf("%s unexpected fault: %v", tc.name, dev.Fault())
				}
			})
		}
	})

	invalidCases := []struct {
		name    string
		height  uint32
		bufSize uint64
		layout  webgpu.TextureDataLayout
	}{
		{name: "UnalignedOffset1", height: 4, bufSize: 1024, layout: webgpu.TextureDataLayout{Offset: 1, BytesPerRow: 256, RowsPerImage: 4}},
		{name: "UnalignedBPR18", height: 1, bufSize: 256, layout: webgpu.TextureDataLayout{BytesPerRow: 18}},
		{name: "Non256ExplicitBPR16", height: 1, bufSize: 256, layout: webgpu.TextureDataLayout{BytesPerRow: 16}},
		{name: "BufferOneByteTooShort", height: 4, bufSize: 783, layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()
			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
				Size:  webgpu.Extent3D{Width: 4, Height: tc.height, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer dev.ReleaseTexture(tex)
			buf := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
				Size:  tc.bufSize,
			})
			defer dev.ReleaseBuffer(buf)

			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: tex},
				webgpu.BufferCopy{Buffer: buf, Layout: tc.layout},
				webgpu.Extent3D{Width: 4, Height: tc.height, DepthOrArrayLayers: 1},
			)
			dev.ReleaseCommandEncoder(enc)
			if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
				t.Fatalf("case %s fault stage = (%v, %v), want StageDevice (err=%v)", tc.name, st, ok, dev.Fault())
			}
		})
	}
}

func TestMapReadCallbackPanicAndReentrantBufferOpsRejected(t *testing.T) {
	t.Run("ReentrantOpsWhileMappedRejected", func(t *testing.T) {
		ops := []struct {
			name string
			act  func(dev *Device, buf webgpu.Buffer)
		}{
			{
				name: "WriteBuffer",
				act: func(dev *Device, buf webgpu.Buffer) {
					dev.WriteBuffer(buf, 0, []byte{1, 2, 3, 4})
				},
			},
			{
				name: "CopyTextureToBuffer",
				act: func(dev *Device, buf webgpu.Buffer) {
					tex := dev.CreateTexture(webgpu.TextureDescriptor{
						Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
					})
					defer dev.ReleaseTexture(tex)
					enc := dev.CreateCommandEncoder()
					dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
						webgpu.BufferCopy{Buffer: buf}, webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
					dev.ReleaseCommandEncoder(enc)
				},
			},
			{
				name: "SetVertexBuffer",
				act: func(dev *Device, buf webgpu.Buffer) {
					tex := dev.CreateTexture(webgpu.TextureDescriptor{
						Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
					})
					defer dev.ReleaseTexture(tex)
					tv := dev.CreateTextureView(tex)
					defer dev.ReleaseTextureView(tv)
					enc := dev.CreateCommandEncoder()
					rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
						ColorAttachment: webgpu.RenderPassColorAttachment{View: tv, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
					})
					dev.SetVertexBuffer(rp, 0, buf, 0, 16)
					dev.EndRenderPass(rp)
					dev.ReleaseCommandEncoder(enc)
				},
			},
			{
				name: "CreateBindGroup",
				act: func(dev *Device, buf webgpu.Buffer) {
					bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
						EntryCount: 1,
						Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
					})
					defer dev.ReleaseBindGroupLayout(bgl)
					if bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
						Layout: bgl, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Size: 16}},
					}); bg != 0 {
						dev.ReleaseBindGroup(bg)
					}
				},
			},
		}

		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				dev := openRequiredDevice(t)
				defer dev.Close()
				buf := dev.CreateBuffer(webgpu.BufferDescriptor{
					Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination | webgpu.BufferUsageVertex | webgpu.BufferUsageUniform,
					Size:  64,
				})
				defer dev.ReleaseBuffer(buf)

				dev.MapRead(buf, 0, 16, func(_ []byte, err error) {
					if err != nil {
						t.Fatalf("MapRead failed: %v", err)
					}
					op.act(dev, buf)
				})
				if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
					t.Fatalf("%s while mapped fault stage = (%v, %v), want StageDevice (err=%v)", op.name, st, ok, dev.Fault())
				}
			})
		}
	})

	t.Run("CallbackPanicCleansUpAndCloses", func(t *testing.T) {
		dev := openRequiredDevice(t)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
			Size:  16,
		})

		var caught any
		func() {
			defer func() { caught = recover() }()
			dev.MapRead(buf, 0, 16, func(_ []byte, err error) {
				if err != nil {
					t.Fatalf("MapRead failed: %v", err)
				}
				dev.ReleaseBuffer(buf)
				dev.Close()
				panic("mapread callback boom")
			})
		}()

		if caught != "mapread callback boom" {
			t.Fatalf("recovered panic = %v, want %q", caught, "mapread callback boom")
		}
		if snap := dev.snapshot(); !snap.closed || snap.closing || snap.liveHandles != 0 || snap.deferred != 0 || snap.leakedOnClose != 0 {
			t.Fatalf("snapshot after panicking MapRead callback = %+v", snap)
		}
	})
}

func TestPipelineAttributeOverflowInvalidUTF8AndVertexAlignment(t *testing.T) {
	const testWGSL = `// attr-overflow-and-utf8-test
@vertex fn vs_ok() -> @builtin(position) vec4<f32> { return vec4<f32>(0.0); }
@fragment fn fs_ok() -> @location(0) vec4<f32> { return vec4<f32>(1.0); }
`
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
vertex float4 vs_ok(uint vi [[vertex_id]]) { return float4(0.0, 0.0, 0.0, 1.0); }
fragment float4 fs_ok() { return float4(1.0, 0.0, 0.0, 1.0); }
`
	registerTestShader(t, testWGSL, shaderModuleSpec{msl: testMSL, vertexBufferIndex: 0})

	t.Run("AttributeOffsetOverflowRejected", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		defer dev.ReleaseShaderModule(sm)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
		defer dev.ReleasePipelineLayout(pl)

		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_ok", FragmentEntry: "fs_ok",
			ArrayStride: 16,
			Attributes:  []webgpu.VertexAttribute{{Offset: math.MaxUint64 - 7, ShaderLocation: 0}},
			Format:      webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		if pipe != 0 {
			dev.ReleaseRenderPipeline(pipe)
			t.Fatal("expected uint64-wrapping attribute offset to be rejected")
		}
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, dev.Fault())
		}
	})

	t.Run("InvalidUTF8EntryAndMSLRejected", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		defer dev.ReleaseShaderModule(sm)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
		defer dev.ReleasePipelineLayout(pl)

		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "\xffbad_utf8", FragmentEntry: "fs_ok",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		if pipe != 0 || dev.Fault() == nil {
			t.Fatalf("expected invalid UTF-8 entry name to fail, pipe=%d fault=%v", pipe, dev.Fault())
		}

		const badMSLWGSL = "// invalid-utf8-msl-test"
		registerTestShader(t, badMSLWGSL, shaderModuleSpec{msl: "\xff\xfeinvalid_utf8_msl"})
		dev2 := openRequiredDevice(t)
		defer dev2.Close()
		if sm2 := dev2.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: badMSLWGSL}); sm2 != 0 || dev2.Fault() == nil {
			t.Fatalf("expected invalid UTF-8 MSL to fail, sm=%d fault=%v", sm2, dev2.Fault())
		}
	})

	t.Run("UnalignedVertexBufferOffsetRejectedAndZeroDrawNoop", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		defer dev.ReleaseShaderModule(sm)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
		defer dev.ReleasePipelineLayout(pl)
		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_ok", FragmentEntry: "fs_ok",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		defer dev.ReleaseRenderPipeline(pipe)

		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rtTex)
		rtView := dev.CreateTextureView(rtTex)
		defer dev.ReleaseTextureView(rtView)

		// Zero vertex/instance draws should exit cleanly after validation without changing clear color.
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: 0, Green: 0.5, Blue: 0, Alpha: 1},
			},
		})
		dev.SetPipeline(rp, pipe)
		dev.Draw(rp, 0, 1, 0, 0)
		dev.Draw(rp, 6, 0, 0, 0)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		px := readBackRGBA(t, dev, rtTex, 2, 2)
		if px[0] != 0 || diffInt(px[1], 128) > 1 || px[2] != 0 || px[3] != 255 {
			t.Fatalf("zero draw altered clear color: (%d,%d,%d,%d)", px[0], px[1], px[2], px[3])
		}

		// Now check unaligned SetVertexBuffer offset fails validation.
		vbuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 32})
		defer dev.ReleaseBuffer(vbuf)
		enc2 := dev.CreateCommandEncoder()
		rp2 := dev.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetVertexBuffer(rp2, 0, vbuf, 2, 16)
		dev.EndRenderPass(rp2)
		dev.ReleaseCommandEncoder(enc2)
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("unaligned SetVertexBuffer fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, dev.Fault())
		}
	})

	t.Run("DrawRangeOverflowAndUint32LimitsRejected", func(t *testing.T) {
		const instWGSL = "// draw-instance-overflow-test"
		const instMSL = `
#include <metal_stdlib>
using namespace metal;
struct VertIn { float4 inst [[attribute(0)]]; };
vertex float4 vs_inst(uint vi [[vertex_id]], VertIn in [[stage_in]]) { return in.inst; }
vertex float4 vs_novb(uint vi [[vertex_id]]) { return float4(float(vi), 0.0, 0.0, 1.0); }
fragment float4 fs_inst() { return float4(1.0); }
`
		registerTestShader(t, instWGSL, shaderModuleSpec{msl: instMSL, vertexBufferIndex: 1})

		cases := []struct {
			name          string
			noVertexBuf   bool
			overrideStep  uint64
			vertexCount   uint32
			instanceCount uint32
			firstVertex   uint32
			firstInstance uint32
		}{
			{
				name:          "WithVBufFirstInstanceExceedsUint32",
				vertexCount:   6,
				instanceCount: 1,
				firstInstance: math.MaxUint32,
			},
			{
				name:          "NoVBufFirstInstanceExceedsUint32",
				noVertexBuf:   true,
				vertexCount:   6,
				instanceCount: 1,
				firstInstance: math.MaxUint32,
			},
			{
				name:          "WithVBufFirstVertexExceedsUint32",
				vertexCount:   6,
				instanceCount: 1,
				firstVertex:   math.MaxUint32,
			},
			{
				name:          "NoVBufFirstVertexExceedsUint32",
				noVertexBuf:   true,
				vertexCount:   6,
				instanceCount: 1,
				firstVertex:   math.MaxUint32,
			},
			{
				name:          "LargeStrideMultiplicationWrap",
				overrideStep:  uint64(1) << 62, // 4 * (1<<62) wraps uint64 to 0 if multiplied directly
				vertexCount:   6,
				instanceCount: 4,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dev := openRequiredDevice(t)
				defer dev.Close()
				sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: instWGSL})
				defer dev.ReleaseShaderModule(sm)
				pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
				defer dev.ReleasePipelineLayout(pl)
				desc := webgpu.RenderPipelineDescriptor{
					Layout: pl, Module: sm, VertexEntry: "vs_inst", FragmentEntry: "fs_inst",
					ArrayStride: 16, Attributes: []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}},
					Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
				}
				if tc.noVertexBuf {
					desc.VertexEntry = "vs_novb"
					desc.ArrayStride = 0
					desc.Attributes = nil
				}
				pipe := dev.CreateRenderPipeline(desc)
				defer dev.ReleaseRenderPipeline(pipe)
				if tc.overrideStep != 0 {
					dev.mu.Lock()
					dev.handles[uint64(pipe)].(*pipelineRes).arrayStride = tc.overrideStep
					dev.mu.Unlock()
				}
				var vbuf webgpu.Buffer
				if !tc.noVertexBuf {
					vbuf = dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 64})
					defer dev.ReleaseBuffer(vbuf)
				}
				rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				defer dev.ReleaseTexture(rtTex)
				rtView := dev.CreateTextureView(rtTex)
				defer dev.ReleaseTextureView(rtView)

				enc := dev.CreateCommandEncoder()
				rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				dev.SetPipeline(rp, pipe)
				if !tc.noVertexBuf {
					dev.SetVertexBuffer(rp, 0, vbuf, 0, 64)
				}
				dev.Draw(rp, tc.vertexCount, tc.instanceCount, tc.firstVertex, tc.firstInstance)
				dev.EndRenderPass(rp)
				dev.ReleaseCommandEncoder(enc)
				if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
					t.Fatalf("case %s fault stage = (%v, %v), want StageDevice (err=%v)", tc.name, st, ok, dev.Fault())
				}
			})
		}
	})
}

func TestBindGroupOffsetAlignmentAndMinBufferSizeValidation(t *testing.T) {
	const testWGSL = "// bg-align-minsize-test"
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
struct VOut { float4 pos [[position]]; float4 col [[user(loc0)]]; };
vertex VOut vs_bg(uint vi [[vertex_id]], constant float4& u [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return VOut{float4(pts[vi], 0.0, 1.0), u};
}
fragment float4 fs_bg(VOut in [[stage_in]]) { return in.col; }
`
	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{
				group: 0, binding: 0, kind: bindingBuffer, index: 0,
				stages: webgpu.ShaderStageVertex, minSize: 16,
				bufferType: webgpu.BufferBindingUniform,
			},
		},
	})

	t.Run("UnalignedOffset4Rejected", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 512})
		defer dev.ReleaseBuffer(buf)

		if bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Offset: 4, Size: 16}},
		}); bg != 0 {
			dev.ReleaseBindGroup(bg)
			t.Fatal("CreateBindGroup with offset=4 succeeded, want 256-byte alignment error")
		}
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, dev.Fault())
		}
	})

	t.Run("UndersizedBindingRejectedBeforeZeroDrawEarlyExit", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
		defer dev.ReleaseShaderModule(sm)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1,
			BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
		})
		defer dev.ReleasePipelineLayout(pl)
		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_bg", FragmentEntry: "fs_bg",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		defer dev.ReleaseRenderPipeline(pipe)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 256})
		defer dev.ReleaseBuffer(buf)
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Offset: 0, Size: 8}},
		})
		defer dev.ReleaseBindGroup(bg)
		rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(rtTex)
		rtView := dev.CreateTextureView(rtTex)
		defer dev.ReleaseTextureView(rtView)

		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetPipeline(rp, pipe)
		dev.SetBindGroup(rp, 0, bg)
		// Even with vertexCount==0, minSize validation must fail before early return.
		dev.Draw(rp, 0, 1, 0, 0)
		dev.EndRenderPass(rp)
		dev.ReleaseCommandEncoder(enc)
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("undersized binding fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, dev.Fault())
		}
	})
}

func TestSubmitPrerecordedCommandReferencingMappedBufferRejected(t *testing.T) {
	const testWGSL = "// submit-prerecorded-mapped-test"
	const testMSL = `
#include <metal_stdlib>
using namespace metal;
vertex float4 vs_map(uint vi [[vertex_id]], constant float4& u [[buffer(0)]]) { return u; }
fragment float4 fs_map() { return float4(1.0); }
`
	registerTestShader(t, testWGSL, shaderModuleSpec{
		msl:               testMSL,
		vertexBufferIndex: 1,
		bindings: []metalBindingTarget{
			{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex, minSize: 16},
		},
	})

	cases := []struct {
		name   string
		record func(dev *Device, buf webgpu.Buffer) (webgpu.CommandBuffer, func())
	}{
		{
			name: "CopyTextureToBuffer",
			record: func(dev *Device, buf webgpu.Buffer) (webgpu.CommandBuffer, func()) {
				tex := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageCopySource, Size: webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				enc := dev.CreateCommandEncoder()
				dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
					webgpu.BufferCopy{Buffer: buf}, webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
				cb := dev.Finish(enc)
				dev.ReleaseCommandEncoder(enc)
				return cb, func() {
					dev.ReleaseCommandBuffer(cb)
					dev.ReleaseTexture(tex)
				}
			},
		},
		{
			name: "BindGroupUniform",
			record: func(dev *Device, buf webgpu.Buffer) (webgpu.CommandBuffer, func()) {
				sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: testWGSL})
				bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
					EntryCount: 1,
					Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
				})
				pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
					BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl},
				})
				pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
					Layout: pl, Module: sm, VertexEntry: "vs_map", FragmentEntry: "fs_map",
					Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
				})
				bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
					Layout: bgl, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Size: 16}},
				})
				tex := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				tv := dev.CreateTextureView(tex)
				enc := dev.CreateCommandEncoder()
				rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: tv, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				dev.SetPipeline(rp, pipe)
				dev.SetBindGroup(rp, 0, bg)
				dev.Draw(rp, 6, 1, 0, 0)
				dev.EndRenderPass(rp)
				cb := dev.Finish(enc)
				dev.ReleaseCommandEncoder(enc)
				return cb, func() {
					dev.ReleaseCommandBuffer(cb)
					dev.ReleaseTextureView(tv)
					dev.ReleaseTexture(tex)
					dev.ReleaseBindGroup(bg)
					dev.ReleaseRenderPipeline(pipe)
					dev.ReleasePipelineLayout(pl)
					dev.ReleaseBindGroupLayout(bgl)
					dev.ReleaseShaderModule(sm)
				}
			},
		},
		{
			name: "VertexBuffer",
			record: func(dev *Device, buf webgpu.Buffer) (webgpu.CommandBuffer, func()) {
				tex := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				tv := dev.CreateTextureView(tex)
				enc := dev.CreateCommandEncoder()
				rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
					ColorAttachment: webgpu.RenderPassColorAttachment{View: tv, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
				})
				dev.SetVertexBuffer(rp, 0, buf, 0, 16)
				dev.EndRenderPass(rp)
				cb := dev.Finish(enc)
				dev.ReleaseCommandEncoder(enc)
				return cb, func() {
					dev.ReleaseCommandBuffer(cb)
					dev.ReleaseTextureView(tv)
					dev.ReleaseTexture(tex)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()
			buf := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination | webgpu.BufferUsageUniform | webgpu.BufferUsageVertex,
				Size:  64,
			})
			defer dev.ReleaseBuffer(buf)

			cb, cleanup := tc.record(dev, buf)
			defer cleanup()
			if cb == 0 || dev.Fault() != nil {
				t.Fatalf("prerecording %s failed: cb=%d fault=%v", tc.name, cb, dev.Fault())
			}

			dev.MapRead(buf, 0, 16, func(_ []byte, err error) {
				if err != nil {
					t.Fatalf("MapRead failed: %v", err)
				}
				dev.Submit(cb)
			})
			if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice {
				t.Fatalf("Submit prerecorded %s while mapped stage = (%v, %v), want StageDevice (err=%v)", tc.name, st, ok, dev.Fault())
			}
		})
	}
}

func TestWriteTextureUnalignedBytesPerRow(t *testing.T) {
	cases := []struct {
		name   string
		height uint32
		origin webgpu.Origin3D
		offset uint64
		bpr    uint32
	}{
		{name: "Height1UnalignedBPR18", height: 1, origin: webgpu.Origin3D{X: 2, Y: 1}, offset: 3, bpr: 18},
		{name: "Height2UnalignedBPR18", height: 2, origin: webgpu.Origin3D{X: 1, Y: 2}, offset: 5, bpr: 18},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := openRequiredDevice(t)
			defer dev.Close()

			const texW, texH = 8, 6
			const copyW = 4
			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
				Size:   webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			defer dev.ReleaseTexture(tex)

			// Zero-initialize texture first so we can verify untouched neighbors remain zero.
			zeros := make([]byte, texW*texH*4)
			dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, zeros,
				webgpu.TextureDataLayout{BytesPerRow: texW * 4, RowsPerImage: texH},
				webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1})

			rowBytes := uint64(copyW * 4)
			total := tc.offset + uint64(tc.height-1)*uint64(tc.bpr) + rowBytes
			src := make([]byte, total)
			for i := range src {
				src[i] = 0xee // sentinel padding bytes that must not leak into pixels
			}
			wantPixel := func(x, y uint32) [4]byte {
				return [4]byte{uint8(30 + x*29), uint8(50 + y*67), uint8(110 + x*11 + y*19), 255}
			}
			for y := uint32(0); y < tc.height; y++ {
				rowOff := tc.offset + uint64(y)*uint64(tc.bpr)
				for x := uint32(0); x < copyW; x++ {
					p := wantPixel(x, y)
					copy(src[rowOff+uint64(x*4):rowOff+uint64(x*4)+4], p[:])
				}
			}

			dev.WriteTexture(
				webgpu.TextureCopy{Texture: tex, Origin: tc.origin},
				src,
				webgpu.TextureDataLayout{Offset: tc.offset, BytesPerRow: tc.bpr, RowsPerImage: tc.height},
				webgpu.Extent3D{Width: copyW, Height: tc.height, DepthOrArrayLayers: 1},
			)
			if dev.Fault() != nil {
				t.Fatalf("WriteTexture(%s) faulted: %v", tc.name, dev.Fault())
			}

			got := readBackRGBA(t, dev, tex, texW, texH)
			for y := uint32(0); y < texH; y++ {
				for x := uint32(0); x < texW; x++ {
					off := (y*texW + x) * 4
					px := [4]byte{got[off], got[off+1], got[off+2], got[off+3]}
					var want [4]byte
					if x >= tc.origin.X && x < tc.origin.X+copyW && y >= tc.origin.Y && y < tc.origin.Y+tc.height {
						want = wantPixel(x-tc.origin.X, y-tc.origin.Y)
					}
					if px != want {
						t.Fatalf("%s pixel (%d,%d) = %v, want %v", tc.name, x, y, px, want)
					}
				}
			}
		})
	}
}

func diffInt(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestRGBA16FloatPixelFormatMapping(t *testing.T) {
	if mtlPixelFormatRGBA16Float != 115 {
		t.Fatalf("mtlPixelFormatRGBA16Float=%d, want 115", mtlPixelFormatRGBA16Float)
	}
	format, bpp, ok := toMetalPixelFormat(webgpu.TextureFormatRGBA16Float)
	if !ok || format != mtlPixelFormatRGBA16Float || bpp != 8 {
		t.Fatalf("RGBA16Float mapping=(%d,%d,%v), want (115,8,true)", format, bpp, ok)
	}
}
