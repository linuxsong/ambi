//go:build darwin && arm64 && !ios

package metalnative

import (
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"sync"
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

	t.Run("InferredLayoutAndOffsetBinding", func(t *testing.T) {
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

		// Release everything immediately while cb is still in flight.
		dev.ReleaseCommandBuffer(cb)
		dev.ReleaseTexture(src)
		dev.ReleaseBuffer(buf)

		snap := dev.snapshot()
		if !snap.hasPending || snap.liveHandles != 0 {
			t.Fatalf("while pending: %+v", snap)
		}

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

	t.Run("DeviceRemovedMarksDeviceLostAndConcurrentPollSafe", func(t *testing.T) {
		dev := openRequiredDevice(t)
		defer dev.Close()

		var wg sync.WaitGroup
		stop := make(chan struct{})
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						_ = dev.Fault()
						_ = dev.DeviceLost()
					}
				}
			}()
		}

		dev.injectNextCmdBufferError(int64(mtlCommandBufferErrorDeviceRemoved))
		enc := dev.CreateCommandEncoder()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)
		dev.WaitIdle()
		close(stop)
		wg.Wait()

		if !dev.DeviceLost() {
			t.Fatal("expected DeviceLost after DeviceRemoved error")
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

func diffInt(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
