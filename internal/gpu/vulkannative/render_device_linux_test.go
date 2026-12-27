//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Minimal Vulkan 1.2 SPIR-V modules validated with spirv-val --target-env vulkan1.2.
// vs_main draws a fullscreen triangle using gl_VertexIndex with no vertex buffer;
// fs_main reads vec4 color from @group(0) @binding(0) readonly storage buffer.
var testStorageVS = []uint32{
	0x07230203, 0x00010500, 0x00070000, 0x00000019, 0x00000000, 0x00020011, 0x00000001, 0x0003000e,
	0x00000000, 0x00000001, 0x0007000f, 0x00000000, 0x00000001, 0x6d5f7376, 0x006e6961, 0x00000002,
	0x00000003, 0x00040047, 0x00000002, 0x0000000b, 0x0000002a, 0x00040047, 0x00000003, 0x0000000b,
	0x00000000, 0x00020013, 0x00000004, 0x00030021, 0x00000005, 0x00000004, 0x00040015, 0x00000006,
	0x00000020, 0x00000001, 0x00030016, 0x00000007, 0x00000020, 0x00040017, 0x00000008, 0x00000007,
	0x00000004, 0x00040020, 0x00000009, 0x00000001, 0x00000006, 0x00040020, 0x0000000a, 0x00000003,
	0x00000008, 0x0004003b, 0x00000009, 0x00000002, 0x00000001, 0x0004003b, 0x0000000a, 0x00000003,
	0x00000003, 0x0004002b, 0x00000007, 0x0000000b, 0x00000000, 0x0004002b, 0x00000007, 0x0000000c,
	0x3f800000, 0x0004002b, 0x00000007, 0x0000000d, 0xbf800000, 0x0004002b, 0x00000007, 0x0000000e,
	0x40400000, 0x0004002b, 0x00000006, 0x0000000f, 0x00000001, 0x0004002b, 0x00000006, 0x00000010,
	0x00000002, 0x00020014, 0x00000011, 0x00050036, 0x00000004, 0x00000001, 0x00000000, 0x00000005,
	0x000200f8, 0x00000012, 0x0004003d, 0x00000006, 0x00000013, 0x00000002, 0x000500aa, 0x00000011,
	0x00000014, 0x00000013, 0x0000000f, 0x000500aa, 0x00000011, 0x00000015, 0x00000013, 0x00000010,
	0x000600a9, 0x00000007, 0x00000016, 0x00000014, 0x0000000e, 0x0000000d, 0x000600a9, 0x00000007,
	0x00000017, 0x00000015, 0x0000000e, 0x0000000d, 0x00070050, 0x00000008, 0x00000018, 0x00000016,
	0x00000017, 0x0000000b, 0x0000000c, 0x0003003e, 0x00000003, 0x00000018, 0x000100fd, 0x00010038,
}

var testStorageFS = []uint32{
	0x07230203, 0x00010500, 0x00070000, 0x00000011, 0x00000000, 0x00020011, 0x00000001, 0x0003000e,
	0x00000000, 0x00000001, 0x0007000f, 0x00000004, 0x00000001, 0x6d5f7366, 0x006e6961, 0x00000002,
	0x00000003, 0x00030010, 0x00000001, 0x00000007, 0x00040047, 0x00000002, 0x0000001e, 0x00000000,
	0x00030047, 0x00000004, 0x00000002, 0x00050048, 0x00000004, 0x00000000, 0x00000023, 0x00000000,
	0x00040048, 0x00000004, 0x00000000, 0x00000018, 0x00040047, 0x00000003, 0x00000022, 0x00000000,
	0x00040047, 0x00000003, 0x00000021, 0x00000000, 0x00020013, 0x00000005, 0x00030021, 0x00000006,
	0x00000005, 0x00030016, 0x00000007, 0x00000020, 0x00040017, 0x00000008, 0x00000007, 0x00000004,
	0x00040015, 0x00000009, 0x00000020, 0x00000001, 0x0004002b, 0x00000009, 0x0000000a, 0x00000000,
	0x0003001e, 0x00000004, 0x00000008, 0x00040020, 0x0000000b, 0x0000000c, 0x00000004, 0x00040020,
	0x0000000c, 0x0000000c, 0x00000008, 0x00040020, 0x0000000d, 0x00000003, 0x00000008, 0x0004003b,
	0x0000000b, 0x00000003, 0x0000000c, 0x0004003b, 0x0000000d, 0x00000002, 0x00000003, 0x00050036,
	0x00000005, 0x00000001, 0x00000000, 0x00000006, 0x000200f8, 0x0000000e, 0x00050041, 0x0000000c,
	0x0000000f, 0x00000003, 0x0000000a, 0x0004003d, 0x00000008, 0x00000010, 0x0000000f, 0x0003003e,
	0x00000002, 0x00000010, 0x000100fd, 0x00010038,
}

func registerTestShader(t *testing.T, code string, spec shaderModuleSpec) {
	t.Helper()
	sum := sha256.Sum256([]byte(code))
	testShaderMu.Lock()
	if testShaders == nil {
		testShaders = make(map[[32]byte]shaderModuleSpec)
	}
	testShaders[sum] = spec
	testShaderMu.Unlock()
	t.Cleanup(func() {
		testShaderMu.Lock()
		delete(testShaders, sum)
		testShaderMu.Unlock()
	})
}

func testStorageShaderSpec() shaderModuleSpec {
	return shaderModuleSpec{
		maxVertexEnd: 3,
		bindings: []vkBindingTarget{
			{
				group: 0, binding: 0, kind: bindingBuffer,
				stages: webgpu.ShaderStageFragment, minSize: 16,
				bufferType: webgpu.BufferBindingReadOnlyStorage,
			},
		},
		resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
			if stage == webgpu.ShaderStageVertex && entry == "vs_main" {
				return testStorageVS, true
			}
			if stage == webgpu.ShaderStageFragment && entry == "fs_main" {
				return testStorageFS, true
			}
			return nil, false
		},
	}
}

func openValidatedLavapipe(t *testing.T) *Device {
	t.Helper()
	requireVulkanLoaderForTest(t, true)
	var diag bytes.Buffer
	dev, _, err := openWithOptionsWith(
		func() (vkProbeAPI, error) {
			loader, lerr := defaultVulkanLoader()
			if lerr != nil {
				return nil, lerr
			}
			return realVKProbeAPI{loader: loader}, nil
		},
		func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
		OpenOptions{SuppressDiagnosticPrint: true, MaxInFlight: 3},
		&diag,
		true,
	)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, true)
	}
	if errors.Is(err, errValidationLayerUnavailable) || errors.Is(err, errValidationFeaturesUnavailable) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" || os.Getenv(validationEnv) == "1" {
			t.Fatalf("validation layer/features required: %v", err)
		}
		t.Skipf("validation unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("open validated Lavapipe failed: %v", err)
	}
	t.Cleanup(func() {
		dev.Close()
		enabled, syncValEnabled, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncValEnabled || errs != 0 || warns != 0 {
			t.Errorf("validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s",
				enabled, syncValEnabled, errs, warns, detail)
		}
		if dev.memAlloc != nil && dev.memAlloc.allocCount != 0 {
			t.Errorf("allocCount after Close = %d, want 0", dev.memAlloc.allocCount)
		}
	})
	return dev
}

func float32SliceBytes(fs []float32) []byte {
	out := make([]byte, len(fs)*4)
	for i, f := range fs {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(f))
	}
	return out
}

func readbackTexPixel0(t *testing.T, dev *Device, tex webgpu.Texture, w uint32) []byte {
	t.Helper()
	const readH = 4
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  uint64(readH) * 256,
	})
	if rb == 0 {
		t.Fatalf("create readback buffer: %v", dev.Fault())
	}
	defer dev.ReleaseBuffer(rb)
	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: readH}},
		webgpu.Extent3D{Width: w, Height: readH, DepthOrArrayLayers: 1},
	)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	var out []byte
	var mapErr error
	dev.MapRead(rb, 0, uint64(readH)*256, func(data []byte, err error) {
		mapErr = err
		out = append([]byte(nil), data...)
	})
	if mapErr != nil {
		t.Fatalf("MapRead failed: %v", mapErr)
	}
	return out
}

func TestReadOnlyStorageNoVBWriteMaskZeroAndReleaseBeforeDraw(t *testing.T) {
	dev := openValidatedLavapipe(t)
	const code = "test-readonly-storage-no-vb"
	registerTestShader(t, code, testStorageShaderSpec())

	sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: code})
	bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
		},
	})
	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl},
	})
	pipeAll := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl, Module: sm, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	})
	pipeMaskZero := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl, Module: sm, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: 0,
	})
	if sm == 0 || bgl == 0 || pl == 0 || pipeAll == 0 || pipeMaskZero == 0 {
		t.Fatalf("pipeline setup failed: %v", dev.Fault())
	}

	ssbo := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
		Size:  16,
	})
	dev.WriteBuffer(ssbo, 0, float32SliceBytes([]float32{0.2, 0.8, 0.4, 1.0}))
	bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo, Offset: 0, Size: webgpu.WholeSize}},
	})

	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(rt)

	// Pass 1: Release handles BEFORE Draw and Submit (keep bgl alive for Pass 2).
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		},
	})
	dev.SetPipeline(rp, pipeAll)
	dev.SetBindGroup(rp, 0, bg)
	dev.ReleaseShaderModule(sm)
	dev.ReleasePipelineLayout(pl)
	dev.ReleaseRenderPipeline(pipeAll)
	dev.ReleaseBindGroup(bg)
	dev.ReleaseBuffer(ssbo)
	dev.ReleaseTextureView(view)
	dev.Draw(rp, 3, 1, 0, 0)
	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	px := readbackTexPixel0(t, dev, rt, 4)
	if px[0] < 45 || px[0] > 56 || px[1] < 199 || px[1] > 210 || px[2] < 97 || px[2] > 107 || px[3] != 255 {
		t.Fatalf("ReadOnlyStorage pixel = %v, want ~(51,204,102,255)", px[:4])
	}

	// Pass 2: WriteMask == 0 must preserve the clear color (blue).
	view2 := dev.CreateTextureView(rt)
	ssbo2 := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
		Size:  16,
	})
	dev.WriteBuffer(ssbo2, 0, float32SliceBytes([]float32{1, 0, 0, 1}))
	bg2 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo2, Offset: 0, Size: 16}},
	})
	enc2 := dev.CreateCommandEncoder()
	rp2 := dev.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: view2, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 0, Green: 0, Blue: 1, Alpha: 1},
		},
	})
	dev.SetPipeline(rp2, pipeMaskZero)
	dev.SetBindGroup(rp2, 0, bg2)
	dev.Draw(rp2, 3, 1, 0, 0)
	dev.EndRenderPass(rp2)
	cb2 := dev.Finish(enc2)
	dev.ReleaseCommandEncoder(enc2)
	dev.Submit(cb2)
	dev.ReleaseCommandBuffer(cb2)

	px2 := readbackTexPixel0(t, dev, rt, 4)
	if px2[0] != 0 || px2[1] != 0 || px2[2] != 255 || px2[3] != 255 {
		t.Fatalf("WriteMask=0 pixel = %v, want (0,0,255,255)", px2[:4])
	}

	dev.ReleaseBindGroup(bg2)
	dev.ReleaseBindGroupLayout(bgl)
	dev.ReleaseBuffer(ssbo2)
	dev.ReleaseRenderPipeline(pipeMaskZero)
	dev.ReleaseTextureView(view2)
	dev.ReleaseTexture(rt)
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault: %v", dev.Fault())
	}
}

func TestSyncValBarriersInterleavedEncodersAndBufferCopyToVertex(t *testing.T) {
	dev := openValidatedLavapipe(t)

	// 1. Overlapping repeated WriteTexture + non-overlapping same-texture CopyTextureToTexture.
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(tex)
	redPatch := bytes.Repeat([]byte{255, 0, 0, 255}, 4*4)
	greenPatch := bytes.Repeat([]byte{0, 255, 0, 255}, 4*4)
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 0}}, redPatch,
		webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	// Second overlapping write hits dirtyDstTextures WAW barrier path.
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 0}}, greenPatch,
		webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})

	// 2. Interleaved encoders submitted out of creation order + RenderPass->Copy WAW.
	rtA := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	rtB := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	viewA := dev.CreateTextureView(rtA)
	viewB := dev.CreateTextureView(rtB)
	defer dev.ReleaseTexture(rtA)
	defer dev.ReleaseTexture(rtB)
	defer dev.ReleaseTextureView(viewA)
	defer dev.ReleaseTextureView(viewB)

	enc1 := dev.CreateCommandEncoder()
	enc2 := dev.CreateCommandEncoder()

	rp1 := dev.BeginRenderPass(enc1, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: viewA, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 0.25, Green: 0.5, Blue: 0.75, Alpha: 1},
		},
	})
	dev.EndRenderPass(rp1)
	// RenderPass -> Copy WAW on rtA.
	dev.CopyTextureToTexture(enc1,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.TextureCopy{Texture: rtA, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
	)

	rp2 := dev.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: viewB, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 0, Green: 0, Blue: 1, Alpha: 1},
		},
	})
	dev.EndRenderPass(rp2)
	// Same-texture non-overlapping copy on tex (GREEN [0..4) -> [4..8)).
	dev.CopyTextureToTexture(enc2,
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 0, Y: 0}},
		webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 4, Y: 0}},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
	)

	cb2 := dev.Finish(enc2)
	dev.ReleaseCommandEncoder(enc2)
	dev.Submit(cb2)
	dev.ReleaseCommandBuffer(cb2)

	cb1 := dev.Finish(enc1)
	dev.ReleaseCommandEncoder(enc1)
	dev.Submit(cb1)
	dev.ReleaseCommandBuffer(cb1)

	gotTex := readbackTexPixel0(t, dev, tex, 8)
	if !bytes.Equal(gotTex[4*4:4*4+4], []byte{0, 255, 0, 255}) {
		t.Fatalf("same-texture copied pixel (4,0) = %v, want green", gotTex[16:20])
	}
	gotA := readbackTexPixel0(t, dev, rtA, 8)
	if !bytes.Equal(gotA[0:4], []byte{0, 255, 0, 255}) {
		t.Fatalf("rtA pixel (0,0) after RenderPass->Copy WAW = %v, want green", gotA[0:4])
	}

	// 3. CopyTextureToBuffer into CopyDestination|Vertex buffer and consume as vertex buffer in Draw.
	const quadCode = "test-copy-to-vertex"
	registerTestShader(t, quadCode, shaderModuleSpec{
		maxVertexEnd: 6,
		resolveBindings: func(vs, fs string) ([]vkBindingTarget, bool) {
			if vs == "vs_quad" && fs == "fs_quad" {
				return resolveAmbiBindings(vs, fs)
			}
			return nil, false
		},
		resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
			for i := range precompiledSPIRVModules {
				m := &precompiledSPIRVModules[i]
				if m.stage == stage && m.entry == entry {
					return m.words, true
				}
			}
			return nil, false
		},
	})
	sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: quadCode})
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{bgl0},
	})
	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl, Module: sm, VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: 96, Format: webgpu.TextureFormatRGBA8Unorm,
		SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
		Attributes: []webgpu.VertexAttribute{
			{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
			{Offset: 48, ShaderLocation: 3}, {Offset: 64, ShaderLocation: 4}, {Offset: 80, ShaderLocation: 5},
		},
	})
	defer dev.ReleaseShaderModule(sm)
	defer dev.ReleaseBindGroupLayout(bgl0)
	defer dev.ReleasePipelineLayout(pl)
	defer dev.ReleaseRenderPipeline(pipe)

	// Encode one 96-byte quad instance inside a 6x1 RGBA32Float texture.
	srcInstTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 6, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	defer dev.ReleaseTexture(srcInstTex)
	quadFloats := []float32{
		0, 0, 8, 4, // rect
		1, 0, 0, 1, // fill (red)
		0, 0, 0, 0, // border
		0, 0, 0, 0, // radii
		0, -1, 0, 0, // params (clipIndex = -1)
		0, 0, 0, 0, // edges
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: srcInstTex}, float32SliceBytes(quadFloats),
		webgpu.TextureDataLayout{BytesPerRow: 96, RowsPerImage: 1},
		webgpu.Extent3D{Width: 6, Height: 1, DepthOrArrayLayers: 1})

	vb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageVertex,
		Size:  256,
	})
	vpBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination,
		Size:  16,
	})
	dev.WriteBuffer(vpBuf, 0, float32SliceBytes([]float32{8, 4, 0, 0}))
	maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	maskView := dev.CreateTextureView(maskTex)
	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 16},
			{Binding: 1, TextureView: maskView},
		},
	})
	defer dev.ReleaseBuffer(vb)
	defer dev.ReleaseBuffer(vpBuf)
	defer dev.ReleaseTexture(maskTex)
	defer dev.ReleaseTextureView(maskView)
	defer dev.ReleaseBindGroup(bg0)

	enc3 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc3,
		webgpu.TextureCopy{Texture: srcInstTex},
		webgpu.BufferCopy{Buffer: vb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
		webgpu.Extent3D{Width: 6, Height: 1, DepthOrArrayLayers: 1},
	)
	rp3 := dev.BeginRenderPass(enc3, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: viewA, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		},
	})
	dev.SetPipeline(rp3, pipe)
	dev.SetBindGroup(rp3, 0, bg0)
	dev.SetVertexBuffer(rp3, 0, vb, 0, 96)
	dev.Draw(rp3, 6, 1, 0, 0)
	dev.EndRenderPass(rp3)
	cb3 := dev.Finish(enc3)
	dev.ReleaseCommandEncoder(enc3)
	dev.Submit(cb3)
	dev.ReleaseCommandBuffer(cb3)

	gotDraw := readbackTexPixel0(t, dev, rtA, 8)
	if !bytes.Equal(gotDraw[0:4], []byte{255, 0, 0, 255}) {
		t.Fatalf("pixel after CopyTextureToBuffer->Vertex Draw = %v, want red", gotDraw[0:4])
	}
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault: %v", dev.Fault())
	}
}

func TestUnflushedWriteTextureClosedCleanly(t *testing.T) {
	dev := openValidatedLavapipe(t)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	pixels := bytes.Repeat([]byte{10, 20, 30, 255}, 8*8)
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, pixels,
		webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 8},
		webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1})
	dev.ReleaseTexture(tex)
	// No Submit: Close() cleanup must discard pendingTransfer cleanly.
}

func TestMapReadCallbackReleaseCloseAndPanic(t *testing.T) {
	dev := openValidatedLavapipe(t)
	buf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  64,
	})
	dev.WriteBuffer(buf, 0, []byte{1, 2, 3, 4})

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		dev.MapRead(buf, 0, 4, func(data []byte, err error) {
			if err != nil || !bytes.Equal(data, []byte{1, 2, 3, 4}) {
				t.Errorf("MapRead got (%v, %v), want [1 2 3 4]", data, err)
			}
			dev.ReleaseBuffer(buf)
			dev.Close()
			if dev.closeState.Load() != uint32(deviceClosingAwaitingReads) {
				t.Errorf("expected deviceClosingAwaitingReads during active MapRead, got %d", dev.closeState.Load())
			}
			panic("callback-boom")
		})
	}()
	if recovered != "callback-boom" {
		t.Fatalf("recovered = %v, want callback-boom", recovered)
	}
	if dev.closeState.Load() != uint32(deviceClosed) {
		t.Fatalf("expected deviceClosed after panic unwind, got %d", dev.closeState.Load())
	}
	if dev.memAlloc.allocCount != 0 {
		t.Fatalf("allocCount after MapRead panic close = %d, want 0", dev.memAlloc.allocCount)
	}
}

func TestIndirectMappedBufferSubmitRejected(t *testing.T) {
	dev := openValidatedLavapipe(t)
	const code = "test-indirect-map-submit"
	registerTestShader(t, code, testStorageShaderSpec())

	buf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  16,
	})
	dev.WriteBuffer(buf, 0, float32SliceBytes([]float32{1, 0, 0, 1}))
	bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
		},
	})
	bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Offset: 0, Size: 16}},
	})
	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(rt)
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		},
	})
	dev.SetBindGroup(rp, 0, bg)
	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)

	dev.MapRead(buf, 0, 16, func(_ []byte, err error) {
		if err != nil {
			t.Errorf("MapRead failed: %v", err)
		}
		dev.Submit(cb)
	})
	if err := dev.Fault(); err == nil || !strings.Contains(err.Error(), "mapped") {
		t.Fatalf("expected indirect mapped buffer Submit rejection, got %v", err)
	}
	dev.ReleaseCommandBuffer(cb)
	dev.ReleaseTextureView(view)
	dev.ReleaseTexture(rt)
	dev.ReleaseBindGroup(bg)
	dev.ReleaseBindGroupLayout(bgl)
	dev.ReleaseBuffer(buf)
}

func TestDescPoolCapAndSlowPathExpansion(t *testing.T) {
	// Exercise real Lavapipe allocation at cap / cap+1 (drivers like Mesa
	// may allow soft over-allocation), and deterministically force both
	// VK_ERROR_OUT_OF_POOL_MEMORY and VK_ERROR_FRAGMENTED_POOL via fake API.
	t.Run("lavapipe_pool_roundtrip", func(t *testing.T) {
		dev := openValidatedLavapipe(t)
		dev.descQuota = descPoolQuota{
			maxSets: 2, uniformBuffers: 4, storageBuffers: 4, sampledImages: 4, samplers: 4,
		}
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		defer dev.ReleaseBindGroupLayout(bgl)
		ub := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination,
			Size:  256,
		})
		defer dev.ReleaseBuffer(ub)

		desc := webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ub, Offset: 0, Size: 16}},
		}
		bg1 := dev.CreateBindGroup(desc)
		bg2 := dev.CreateBindGroup(desc)
		bg3 := dev.CreateBindGroup(desc)
		if bg1 == 0 || bg2 == 0 || bg3 == 0 {
			t.Fatalf("CreateBindGroup failed: bg=(%d,%d,%d) fault=%v", bg1, bg2, bg3, dev.Fault())
		}
		t.Logf("Lavapipe descPools count after 3 sets (maxSets=2): %d", len(dev.descPools))
		dev.ReleaseBindGroup(bg1)
		dev.ReleaseBindGroup(bg2)
		dev.ReleaseBindGroup(bg3)
	})

	for _, tc := range []struct {
		name string
		code int32
	}{
		{"out_of_pool_memory", vkErrorOutOfPoolMemory},
		{"fragmented_pool", vkErrorFragmentedPool},
	} {
		t.Run("fake_"+tc.name, func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			t.Cleanup(fake.freeAllMapped)
			dev, _, err := openWithOptionsWith(
				func() (vkProbeAPI, error) { return fake, nil },
				func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
				OpenOptions{SuppressDiagnosticPrint: true},
				&bytes.Buffer{},
				false,
			)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
				EntryCount: 1,
				Entries: [4]webgpu.BindGroupLayoutEntry{
					{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				},
			})
			ub := dev.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination,
				Size:  256,
			})
			desc := webgpu.BindGroupDescriptor{
				Layout: bgl, EntryCount: 1,
				Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ub, Offset: 0, Size: 16}},
			}
			bg1 := dev.CreateBindGroup(desc)
			bg2 := dev.CreateBindGroup(desc)
			if bg1 == 0 || bg2 == 0 || len(dev.descPools) != 1 {
				t.Fatalf("at cap: bg1=%d bg2=%d pools=%d", bg1, bg2, len(dev.descPools))
			}
			fake.failAllocDescSetN = 3
			fake.allocDescSetErr = tc.code
			bg3 := dev.CreateBindGroup(desc)
			if bg3 == 0 || len(dev.descPools) != 2 {
				t.Fatalf("at cap+1 (%s): bg3=%d pools=%d fault=%v", tc.name, bg3, len(dev.descPools), dev.Fault())
			}
			dev.ReleaseBindGroup(bg1)
			dev.ReleaseBindGroup(bg2)
			dev.ReleaseBindGroup(bg3)
			dev.ReleaseBuffer(ub)
			dev.ReleaseBindGroupLayout(bgl)
		})
	}
}

func TestLavapipeSyncValMissingBarrierNegativeSelfTest(t *testing.T) {
	requireVulkanLoaderForTest(t, true)
	var diag bytes.Buffer
	dev, _, err := openWithOptionsWith(
		func() (vkProbeAPI, error) {
			loader, lerr := defaultVulkanLoader()
			if lerr != nil {
				return nil, lerr
			}
			return realVKProbeAPI{loader: loader}, nil
		},
		func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
		OpenOptions{SuppressDiagnosticPrint: true},
		&diag,
		true,
	)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, true)
	}
	if err != nil {
		t.Fatalf("open Lavapipe failed: %v", err)
	}

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	pixels := bytes.Repeat([]byte{1, 2, 3, 255}, 4*4)
	dev.mu.Lock()
	img := dev.handles[uint64(tex)].(*imageRes)
	staging, sErr := dev.createBufferInternalLocked(uint64(len(pixels)), vkBufferUsageTransferSrcBit, memPolicyHostUpload, uint64(len(pixels)), 0)
	if sErr != nil {
		dev.mu.Unlock()
		t.Fatal(sErr)
	}
	copy(staging.block.mapped, pixels)
	cb, _, cbErr := dev.vkAllocOneCommandBufferLocked()
	if cbErr != nil {
		dev.mu.Unlock()
		t.Fatal(cbErr)
	}
	_ = dev.vkBeginOneTimeCBLocked(cb)
	dev.cmdImageBarrierLocked(cb, img.vkImg, vkImageLayoutUndefined, vkImageLayoutTransferDstOptimal,
		vkPipelineStageTopOfPipeBit, 0, vkPipelineStageTransferBit, vkAccessTransferWriteBit)
	dev.cmdCopyBufferToImageLocked(cb, staging.vkBuf, img.vkImg, 0, webgpu.Origin3D{}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	// Deliberately omit the WAW barrier between the two copies to the same image.
	dev.cmdCopyBufferToImageLocked(cb, staging.vkBuf, img.vkImg, 0, webgpu.Origin3D{}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	_ = dev.devFn.endCommandBuffer(cb)
	var testFence uint64
	dev.scratch.reset()
	fInfo, fInfoAddr, _ := allocStruct[vkFenceCreateInfo](dev.scratch)
	*fInfo = vkFenceCreateInfo{sType: vkStructureTypeFenceCreateInfo}
	fOut, fOutAddr, _ := allocStruct[uint64](dev.scratch)
	if res := dev.devFn.createFence(dev.device, fInfoAddr, fOutAddr); res != vkSuccess {
		dev.mu.Unlock()
		t.Fatalf("createFence failed: %d", res)
	}
	testFence = *fOut
	_ = dev.vkQueueSubmitLocked([]uintptr{cb}, testFence)
	dev.scratch.reset()
	fPtr, fAddr, _ := allocStruct[uint64](dev.scratch)
	*fPtr = testFence
	_ = dev.devFn.waitForFences(dev.device, 1, fAddr, vkTrue, ^uint64(0))
	dev.devFn.destroyFence(dev.device, testFence)
	dev.vkFreeOneCommandBufferLocked(cb)
	dev.releaseRefLocked(staging)
	dev.mu.Unlock()
	dev.ReleaseTexture(tex)
	dev.Close()

	enabled, syncValEnabled, errs, _, detail := dev.ValidationSummary()
	if !enabled || !syncValEnabled || errs <= 0 || !strings.Contains(detail, "SYNC-HAZARD-WRITE-AFTER-WRITE") {
		t.Fatalf("expected SyncVal WAW hazard error, got enabled=%v syncVal=%v errs=%d detail=%s",
			enabled, syncValEnabled, errs, detail)
	}
	t.Logf("SyncVal negative self-test captured expected hazard: %s", detail)
}

func TestQuarantineAndControlledOrphanFakeAPI(t *testing.T) {
	openFake := func(fake *fakeVulkanState) *Device {
		t.Helper()
		dev, _, err := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			true,
		)
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}

	t.Run("wait_idle_oom_then_poll_success_drains_keeps_fault", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFake(fake)
		defer dev.Close()
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, bytes.Repeat([]byte{9}, 64),
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		texRes := dev.handles[uint64(tex)].(*imageRes)

		dev.Submit(0)
		// Per D4584, execLayout advances on vkQueueSubmit == VK_SUCCESS before completion.
		if texRes.execLayout != texRes.steadyLayout || dev.submitRing.inFlight.count != 1 {
			t.Fatalf("after submit: layout=%d want=%d inFlight=%d",
				texRes.execLayout, texRes.steadyLayout, dev.submitRing.inFlight.count)
		}

		fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
		polls := 0
		fake.setGetSemValHook(func(uint64) (uint64, int32, bool) {
			polls++
			if polls == 1 {
				return 0, vkSuccess, true
			}
			return 1, vkSuccess, true
		})
		dev.mu.Lock()
		now := time.Unix(0, 0)
		dev.timeline.nowHook = func() time.Time { return now }
		dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
		dev.mu.Unlock()

		dev.WaitIdle()
		if dev.Fault() == nil || dev.DeviceLost() || dev.submitRing.unresolvedInFlight || dev.submitRing.inFlight.count != 0 {
			t.Fatalf("unexpected state after poll success: fault=%v lost=%v unresolved=%v inFlight=%d",
				dev.Fault(), dev.DeviceLost(), dev.submitRing.unresolvedInFlight, dev.submitRing.inFlight.count)
		}
		if dev.CompletedSeq() != 1 || polls != 2 {
			t.Fatalf("expected completed=1 and 2 polls, got completed=%d polls=%d", dev.CompletedSeq(), polls)
		}
		dev.ReleaseTexture(tex)
	})

	t.Run("wait_idle_oom_then_poll_device_lost_no_completed_advance", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFake(fake)
		defer dev.Close()
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, bytes.Repeat([]byte{9}, 64),
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		texRes := dev.handles[uint64(tex)].(*imageRes)

		dev.Submit(0)
		if texRes.execLayout != texRes.steadyLayout {
			t.Fatalf("expected execLayout advanced on submit success, got %d", texRes.execLayout)
		}

		fake.setFailWaitIdle(vkErrorOutOfHostMemory)
		fake.setGetSemValHook(func(uint64) (uint64, int32, bool) { return 99, vkErrorDeviceLost, true })
		dev.WaitIdle()
		if !dev.DeviceLost() || dev.CompletedSeq() != 0 {
			t.Fatalf("unexpected state after poll DEVICE_LOST: lost=%v completed=%d",
				dev.DeviceLost(), dev.CompletedSeq())
		}
		dev.ReleaseTexture(tex)
	})

	t.Run("indeterminate_poll_quarantine_then_waitidle_drains_keeps_fault", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFake(fake)
		defer dev.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := dev.CreateCommandEncoder()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		orphanEnc := dev.CreateCommandEncoder()

		dev.Submit(cb)
		fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
		fake.setGetSemValHook(func(uint64) (uint64, int32, bool) { return 0, vkErrorUnknown, true })
		dev.mu.Lock()
		now := time.Unix(0, 0)
		dev.timeline.nowHook = func() time.Time { return now }
		dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
		dev.mu.Unlock()

		dev.WaitIdle()
		if !dev.submitRing.unresolvedInFlight || dev.Fault() == nil || dev.DeviceLost() {
			t.Fatalf("expected indeterminate quarantine: unresolved=%v fault=%v lost=%v",
				dev.submitRing.unresolvedInFlight, dev.Fault(), dev.DeviceLost())
		}

		// Releasing while unresolved must keep submitted CB owned by inFlight
		// (cmdBufRes is an ownerless tombstone), quarantine tex in retiredQuarantine,
		// and quarantine orphan encoder CB solely in quarantineCBs.
		texRes := dev.handles[uint64(tex)].(*imageRes)
		dev.mu.Lock()
		beforeFree := fake.freeCBCalls
		beforeFreeMem := fake.freeMemCalls
		beforeDestroyImg := fake.destroyImageCalls
		beforeDestroyBuf := fake.destroyBufferCalls
		dev.mu.Unlock()
		dev.ReleaseCommandBuffer(cb)
		dev.ReleaseTexture(tex)
		dev.ReleaseCommandEncoder(orphanEnc)
		if fake.freeCBCalls != beforeFree || fake.freeMemCalls != beforeFreeMem ||
			fake.destroyImageCalls != beforeDestroyImg || fake.destroyBufferCalls != beforeDestroyBuf {
			t.Fatalf("destroyed native resources while quarantined: freeCB %d->%d freeMem %d->%d destroyImg %d->%d destroyBuf %d->%d",
				beforeFree, fake.freeCBCalls, beforeFreeMem, fake.freeMemCalls,
				beforeDestroyImg, fake.destroyImageCalls, beforeDestroyBuf, fake.destroyBufferCalls)
		}
		// Under D4584, releasing the submitted tombstone cmdBufRes (vkCB==0) also
		// queues it into retiredQuarantine alongside tex (destroyLocked is a no-op
		// for tombstones), keeping native freeCB count unchanged at +3 on drain.
		if dev.submitRing.inFlight.count != 1 || len(dev.submitRing.quarantineCBs) != 1 || len(dev.submitRing.retiredQuarantine) != 2 {
			t.Fatalf("unexpected quarantine counts: inFlight=%d orphanCBs=%d retired=%d",
				dev.submitRing.inFlight.count, len(dev.submitRing.quarantineCBs), len(dev.submitRing.retiredQuarantine))
		}
		dev.mu.Lock()
		child := &bufferRes{vkBuf: 9999, refs: 1}
		qCmd := &cmdBufRes{vkCB: 8888, refs: []refCountedRes{child}, refsCount: 1}
		dev.releaseRefLocked(qCmd)
		dev.mu.Unlock()
		if len(dev.submitRing.quarantineCBs) != 1 || len(dev.submitRing.retiredQuarantine) != 3 || child.refs != 1 {
			t.Fatalf("cmdBufRes quarantine violated single-channel DAG rule: orphanCBs=%d retired=%d child.refs=%d",
				len(dev.submitRing.quarantineCBs), len(dev.submitRing.retiredQuarantine), child.refs)
		}

		// WaitIdle succeeds and drains quarantine without clearing sticky fault.
		stickyFault := dev.Fault()
		fake.setFailWaitIdle(vkSuccess)
		dev.WaitIdle()
		if dev.submitRing.unresolvedInFlight || dev.submitRing.inFlight.count != 0 || len(dev.submitRing.quarantineCBs) != 0 || len(dev.submitRing.retiredQuarantine) != 0 {
			t.Fatalf("WaitIdle did not drain submitRing: unresolved=%v inFlight=%d cbs=%d ret=%d",
				dev.submitRing.unresolvedInFlight, dev.submitRing.inFlight.count, len(dev.submitRing.quarantineCBs), len(dev.submitRing.retiredQuarantine))
		}
		if fake.destroyImageCalls != beforeDestroyImg+1 || fake.destroyBufferCalls != beforeDestroyBuf+1 || fake.freeCBCalls != beforeFree+3 {
			t.Fatalf("WaitIdle did not destroy quarantined resources: destroyImg=%d(+%d) destroyBuf=%d(+%d) freeCB=%d(+%d)",
				fake.destroyImageCalls, fake.destroyImageCalls-beforeDestroyImg,
				fake.destroyBufferCalls, fake.destroyBufferCalls-beforeDestroyBuf,
				fake.freeCBCalls, fake.freeCBCalls-beforeFree)
		}
		if texRes.vkImg != 0 || texRes.block != nil || child.vkBuf != 0 || child.refs != 0 || qCmd.vkCB != 0 || qCmd.refs != nil {
			t.Fatalf("quarantined resources retained handles after drain: tex=(%d,%v) child=(%d,%d) qCmd=(%d,%v)",
				texRes.vkImg, texRes.block, child.vkBuf, child.refs, qCmd.vkCB, qCmd.refs)
		}
		if !errors.Is(dev.Fault(), stickyFault) || dev.healthState.Load() != uint32(deviceFaulted) {
			t.Fatalf("WaitIdle cleared sticky fault or healthState: fault=%v health=%d", dev.Fault(), dev.healthState.Load())
		}
		dev.Close()
		if fake.destroyImageCalls != beforeDestroyImg+1 || fake.destroyBufferCalls != beforeDestroyBuf+1 {
			t.Fatalf("Close re-destroyed already drained quarantine resources: destroyImg=%d destroyBuf=%d",
				fake.destroyImageCalls, fake.destroyBufferCalls)
		}
	})

	t.Run("close_with_pending_submission_and_device_lost_drains_without_orphan", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFake(fake)
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := dev.CreateCommandEncoder()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)

		dev.Submit(cb)
		fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
		fake.setGetSemValHook(func(uint64) (uint64, int32, bool) { return 0, vkErrorUnknown, true })
		dev.mu.Lock()
		now := time.Unix(0, 0)
		dev.timeline.nowHook = func() time.Time { return now }
		dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
		dev.mu.Unlock()
		dev.WaitIdle()

		dev.ReleaseCommandBuffer(cb)
		dev.ReleaseTexture(tex)
		if !dev.submitRing.unresolvedInFlight {
			t.Fatal("expected unresolvedInFlight after OOM and unknown poll")
		}
		beforeDestroyImg := fake.destroyImageCalls
		beforeFreeCB := fake.freeCBCalls
		dev.recordDeviceLost(errors.New("lost while pending"))
		dev.Close()
		if dev.submitRing.completerOrphaned || dev.submitRing.unresolvedInFlight || dev.closeState.Load() != uint32(deviceClosed) {
			t.Fatalf("expected drain without orphan on lost Close: orphaned=%v unresolved=%v closeState=%d",
				dev.submitRing.completerOrphaned, dev.submitRing.unresolvedInFlight, dev.closeState.Load())
		}
		if fake.destroyImageCalls != beforeDestroyImg+1 || fake.freeCBCalls != beforeFreeCB+1 || fake.destroyDeviceCalls != 1 {
			t.Fatalf("unexpected teardown counts on lost Close: destroyImg=%d freeCB=%d destroyDev=%d",
				fake.destroyImageCalls-beforeDestroyImg, fake.freeCBCalls-beforeFreeCB, fake.destroyDeviceCalls)
		}
	})

	t.Run("controlled_orphan_skips_all_vulkan_teardown", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		beforeCol := activeDebugCollectorCount()
		dev := openFake(fake)
		enc := dev.CreateCommandEncoder()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)

		dev.Submit(cb)
		fake.setFailWaitIdle(vkErrorUnknown)
		fake.setGetSemValHook(func(uint64) (uint64, int32, bool) { return 0, vkErrorUnknown, true })
		dev.mu.Lock()
		now := time.Unix(0, 0)
		dev.timeline.nowHook = func() time.Time { return now }
		dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
		dev.mu.Unlock()
		dev.WaitIdle()

		fake.freeCBCalls = 0
		fake.freeMemCalls = 0
		fake.destroyDeviceCalls = 0
		fake.destroyInstCalls = 0
		fake.destroyPoolCalls = 0
		dev.Close()

		if !dev.submitRing.unresolvedInFlight || dev.closeState.Load() != uint32(deviceClosed) {
			t.Fatalf("expected controlled orphan teardown: unresolved=%v closeState=%d",
				dev.submitRing.unresolvedInFlight, dev.closeState.Load())
		}
		if fake.freeCBCalls != 0 || fake.freeMemCalls != 0 || fake.destroyDeviceCalls != 0 || fake.destroyInstCalls != 0 || fake.destroyPoolCalls != 0 {
			t.Fatalf("controlled orphan issued Vulkan destroy calls: cb=%d mem=%d dev=%d inst=%d pool=%d",
				fake.freeCBCalls, fake.freeMemCalls, fake.destroyDeviceCalls, fake.destroyInstCalls, fake.destroyPoolCalls)
		}
		if activeDebugCollectorCount() != beforeCol {
			t.Fatalf("collector token leaked on controlled orphan: before=%d after=%d", beforeCol, activeDebugCollectorCount())
		}
		if enabled, syncVal, _, _, _ := dev.ValidationSummary(); !enabled || !syncVal {
			t.Fatalf("ValidationSummary unavailable after controlled orphan: enabled=%v syncVal=%v", enabled, syncVal)
		}
	})

	t.Run("submit_failure_discards_pending_transfer_and_non_coherent_io", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.memTypeFlags = vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit // force non-coherent
		fake.nonCoherentAtom = 64
		t.Cleanup(fake.freeAllMapped)
		dev := openFake(fake)
		defer dev.Close()

		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  64,
		})
		dev.WriteBuffer(buf, 0, []byte{1, 2, 3, 4})
		if fake.flushCalls != 1 {
			t.Fatalf("WriteBuffer non-coherent flushCalls = %d, want 1", fake.flushCalls)
		}
		// readLen == 0 returns non-nil empty slice without calling invalidate.
		dev.MapRead(buf, 0, 0, func(data []byte, err error) {
			if err != nil || data == nil || len(data) != 0 {
				t.Errorf("MapRead(0) = (%#v, %v), want non-nil empty slice", data, err)
			}
		})
		if fake.invalidateCalls != 0 {
			t.Fatalf("MapRead(0) unexpectedly called invalidate %d times", fake.invalidateCalls)
		}
		dev.MapRead(buf, 0, 4, func(_ []byte, err error) {
			if err != nil {
				t.Errorf("MapRead(4) failed: %v", err)
			}
		})
		if fake.invalidateCalls != 1 {
			t.Fatalf("MapRead(4) non-coherent invalidateCalls = %d, want 1", fake.invalidateCalls)
		}

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		texRes := dev.handles[uint64(tex)].(*imageRes)
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, bytes.Repeat([]byte{7}, 64),
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		if fake.flushCalls != 2 {
			t.Fatalf("WriteTexture non-coherent flushCalls = %d, want 2", fake.flushCalls)
		}
		fake.failQueueSubmit = vkErrorOutOfDeviceMemory
		dev.Submit(0)
		if dev.submitRing.inFlight.count != 0 || texRes.execLayout != vkImageLayoutUndefined || dev.pendingTransfer.recording {
			t.Fatalf("Submit failure leaked pending transfer or advanced layout: inFlight=%d layout=%d rec=%v",
				dev.submitRing.inFlight.count, texRes.execLayout, dev.pendingTransfer.recording)
		}
		dev.ReleaseTexture(tex)
		dev.ReleaseBuffer(buf)
	})
}

func TestValidationEdgesFakeAPI(t *testing.T) {
	newDev := func(t *testing.T) *Device {
		t.Helper()
		fake := newDefaultFakeVulkan()
		t.Cleanup(fake.freeAllMapped)
		dev, _, err := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			false,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(dev.Close)
		return dev
	}

	t.Run("create_buffer_and_texture_guards", func(t *testing.T) {
		d := newDev(t)
		if d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsage(1 << 20), Size: 16}) != 0 {
			t.Fatal("accepted invalid buffer usage")
		}
		d.healthState.Store(uint32(deviceHealthy))
		d.fault = nil
		if d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead, Size: 0}) == 0 {
			t.Fatalf("rejected zero-sized pure MapRead buffer: %v", d.Fault())
		}
		if d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA32Float,
		}) != 0 {
			t.Fatal("accepted RGBA32Float RenderAttachment")
		}
	})

	t.Run("empty_bgl_and_float_rgba32_rejection", func(t *testing.T) {
		d := newDev(t)
		emptyBGL := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{})
		emptyBG := d.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: emptyBGL})
		if emptyBGL == 0 || emptyBG == 0 {
			t.Fatalf("empty BGL/BG failed: %v", d.Fault())
		}
		tex := d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA32Float,
		})
		view := d.CreateTextureView(tex)
		bgl := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			},
		})
		if d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}},
		}) != 0 {
			t.Fatal("accepted TextureSampleFloat with RGBA32Float view")
		}
	})

	t.Run("copy_tex_to_buf_and_scissor_and_draw_guards", func(t *testing.T) {
		d := newDev(t)
		tex := d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		buf := d.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4096,
		})
		enc := d.CreateCommandEncoder()
		// Bad offset alignment
		d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: 2, BytesPerRow: 256, RowsPerImage: 8}},
			webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
		if d.Fault() == nil {
			t.Fatal("accepted unaligned CopyTextureToBuffer offset")
		}
		d.healthState.Store(uint32(deviceHealthy))
		d.fault = nil
		enc2 := d.CreateCommandEncoder()
		// Bad BytesPerRow alignment
		d.CopyTextureToBuffer(enc2, webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 128, RowsPerImage: 8}},
			webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
		if d.Fault() == nil {
			t.Fatal("accepted non-256 BytesPerRow")
		}
		d.healthState.Store(uint32(deviceHealthy))
		d.fault = nil
		enc3 := d.CreateCommandEncoder()
		// Height == 1 -> bufRowLen == 0
		if rowLen, early, ok := d.validateCopyTexToBufLocked(
			d.handles[uint64(tex)].(*imageRes),
			d.handles[uint64(buf)].(*bufferRes),
			webgpu.Origin3D{},
			webgpu.TextureDataLayout{BytesPerRow: 0, RowsPerImage: 1},
			webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1},
		); !ok || early || rowLen != 0 {
			t.Fatalf("Height==1 validate = (%d, %v, %v), want (0, false, true)", rowLen, early, ok)
		}
		// Out-of-bounds scissor rejected without clamping
		view := d.CreateTextureView(tex)
		rp := d.BeginRenderPass(enc3, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			},
		})
		d.SetScissorRect(rp, 4, 4, 8, 8)
		if d.Fault() == nil {
			t.Fatal("accepted out-of-bounds SetScissorRect")
		}
		d.EndRenderPass(rp)
		d.ReleaseCommandEncoder(enc)
		d.ReleaseCommandEncoder(enc2)
		d.ReleaseCommandEncoder(enc3)
	})

	t.Run("encoder_inline_refs_cap_and_slow_path_map", func(t *testing.T) {
		d := newDev(t)
		enc := d.CreateCommandEncoder()
		encRes := d.handles[uint64(enc)].(*encoderRes)
		// Fill exact inlineEncRefsCap (64), then cap+1 (65) to trigger refsSet map.
		var bufs [inlineEncRefsCap + 1]webgpu.Buffer
		for i := range bufs {
			bufs[i] = d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 16})
			if bufs[i] == 0 {
				t.Fatalf("create buf[%d]: %v", i, d.Fault())
			}
			b := d.handles[uint64(bufs[i])].(*bufferRes)
			d.mu.Lock()
			encRes.addRefLocked(d, b)
			d.mu.Unlock()
			if i == inlineEncRefsCap-1 && encRes.refsSet != nil {
				t.Fatalf("refsSet allocated prematurely at cap=%d", inlineEncRefsCap)
			}
		}
		if encRes.refsSet == nil || len(encRes.refs) != inlineEncRefsCap+1 {
			t.Fatalf("at cap+1: refsSet=%v len=%d, want non-nil map and len=%d",
				encRes.refsSet != nil, len(encRes.refs), inlineEncRefsCap+1)
		}
		// Duplicate add in slow path must not grow slice.
		dup := d.handles[uint64(bufs[0])].(*bufferRes)
		d.mu.Lock()
		encRes.addRefLocked(d, dup)
		d.mu.Unlock()
		if len(encRes.refs) != inlineEncRefsCap+1 {
			t.Fatalf("duplicate ref grew slice to %d", len(encRes.refs))
		}
		for _, b := range bufs {
			d.ReleaseBuffer(b)
		}
		d.ReleaseCommandEncoder(enc)
		if len(d.handles) != 0 {
			t.Fatalf("live handles after encoder release = %d, want 0", len(d.handles))
		}
		for _, slabs := range d.memAlloc.buckets {
			for _, s := range slabs {
				if s.liveAllocs != 0 {
					t.Fatalf("slab %d still has %d live allocs after encoder release", s.mem, s.liveAllocs)
				}
			}
		}
	})

	t.Run("init_rollback_on_create_pool_and_semaphore_failure", func(t *testing.T) {
		// newVulkanDevice init failure must unwind only its own objects and leave
		// caller-owned scratch/VkDevice teardown without double-destroy.
		fakeInit := newDefaultFakeVulkan()
		fakeInit.failCreatePool = vkErrorOutOfDeviceMemory
		_, _, initErr := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fakeInit, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			false,
		)
		if initErr == nil || fakeInit.destroyDeviceCalls != 1 {
			t.Fatalf("init failure rollback mismatch (pool): err=%v destroyDeviceCalls=%d", initErr, fakeInit.destroyDeviceCalls)
		}

		// Second semaphore creation failure must destroy first semaphore and command pool.
		fakeSem := newDefaultFakeVulkan()
		fakeSem.failCreateSemN = 2
		fakeSem.failCreateSem = vkErrorOutOfDeviceMemory
		_, _, semErr := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fakeSem, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			false,
		)
		if semErr == nil || fakeSem.destroySemCalls != 1 || fakeSem.destroyDeviceCalls != 1 {
			t.Fatalf("init failure rollback mismatch (sem2): err=%v destroySem=%d destroyDev=%d",
				semErr, fakeSem.destroySemCalls, fakeSem.destroyDeviceCalls)
		}
	})

	t.Run("draw_zero_count_feedback_maxvertex_and_set_perturbation", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		d, _, err := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			true,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)

		const code = "test-draw-validation-edges"
		registerTestShader(t, code, testStorageShaderSpec())
		sm := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: code})
		bgl0 := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		pl := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
		})
		pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl, Module: sm, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		ssbo := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination, Size: 16})
		bg := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl0, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo, Offset: 0, Size: 16}},
		})
		rt := d.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageTextureBinding,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := d.CreateTextureView(rt)

		// Verify set 0/1 binding, compatible layout reuse, Vulkan §14.2.2 set 1
		// perturbation when rebinding set 0, and incompatible set 0/1 switches.
		const twoSetCode = "test-draw-two-set-perturb"
		registerTestShader(t, twoSetCode, shaderModuleSpec{
			maxVertexEnd: 3,
			bindings: []vkBindingTarget{
				{group: 0, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingReadOnlyStorage},
				{group: 1, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingReadOnlyStorage},
			},
			resolveSPIRV: testStorageShaderSpec().resolveSPIRV,
		})
		const twoSetIncompat1Code = "test-draw-two-set-incompat1"
		registerTestShader(t, twoSetIncompat1Code, shaderModuleSpec{
			maxVertexEnd: 3,
			bindings: []vkBindingTarget{
				{group: 0, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingReadOnlyStorage},
				{group: 1, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingUniform},
			},
			resolveSPIRV: testStorageShaderSpec().resolveSPIRV,
		})
		const twoSetIncompat0Code = "test-draw-two-set-incompat0"
		registerTestShader(t, twoSetIncompat0Code, shaderModuleSpec{
			maxVertexEnd: 3,
			bindings: []vkBindingTarget{
				{group: 0, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingUniform},
				{group: 1, binding: 0, kind: bindingBuffer, stages: webgpu.ShaderStageFragment, bufferType: webgpu.BufferBindingReadOnlyStorage},
			},
			resolveSPIRV: testStorageShaderSpec().resolveSPIRV,
		})
		sm2 := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: twoSetCode})
		sm2I1 := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: twoSetIncompat1Code})
		sm2I0 := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: twoSetIncompat0Code})
		bgl1 := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		bglUbo := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingUniform},
			},
		})
		pl2A := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1},
		})
		pl2A2 := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1},
		})
		pl2I1 := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bglUbo},
		})
		pl2I0 := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bglUbo, bgl1},
		})
		pipe2A := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl2A, Module: sm2, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		pipe2A2 := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl2A2, Module: sm2, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		pipe2I1 := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl2I1, Module: sm2I1, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		pipe2I0 := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: pl2I0, Module: sm2I0, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		ubo := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 256})
		bg0B := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl0, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo, Offset: 0, Size: 16}},
		})
		bg1A := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl1, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo, Offset: 0, Size: 16}},
		})
		bgUbo := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bglUbo, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubo, Offset: 0, Size: 256}},
		})

		encPert := d.CreateCommandEncoder()
		rpPert := d.BeginRenderPass(encPert, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		d.SetPipeline(rpPert, pipe2A)
		d.SetBindGroup(rpPert, 0, bg)
		d.SetBindGroup(rpPert, 1, bg1A)
		d.Draw(rpPert, 3, 1, 0, 0) // binds [0, 1]
		d.SetPipeline(rpPert, pipe2A2)
		d.Draw(rpPert, 3, 1, 0, 0) // compatible layout: binds nothing
		d.SetBindGroup(rpPert, 0, bg0B)
		d.Draw(rpPert, 3, 1, 0, 0) // rebinding set 0 perturbs set 1: binds [0, 1]
		d.SetPipeline(rpPert, pipe2I1)
		d.SetBindGroup(rpPert, 1, bgUbo)
		d.Draw(rpPert, 3, 1, 0, 0) // set 0 compatible, set 1 changed: binds [1]
		d.SetPipeline(rpPert, pipe2I0)
		d.SetBindGroup(rpPert, 0, bgUbo)
		d.SetBindGroup(rpPert, 1, bg1A)
		d.Draw(rpPert, 3, 1, 0, 0) // set 0 changed, perturbs set 1: binds [0, 1]
		d.EndRenderPass(rpPert)
		d.ReleaseCommandEncoder(encPert)
		wantSets := []uint32{0, 1, 0, 1, 1, 0, 1}
		if d.Fault() != nil || !slices.Equal(fake.boundDescSets, wantSets) {
			t.Fatalf("set perturbation boundDescSets = %v (fault=%v), want %v", fake.boundDescSets, d.Fault(), wantSets)
		}

		// Valid Draw with vertexCount=0 exits early cleanly.
		enc := d.CreateCommandEncoder()
		rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		d.SetPipeline(rp, pipe)
		d.SetBindGroup(rp, 0, bg)
		d.Draw(rp, 0, 1, 0, 0)
		if d.Fault() != nil {
			t.Fatalf("valid zero-vertex Draw faulted: %v", d.Fault())
		}
		// Exceeding maxVertexEnd (3) must fail validation.
		d.Draw(rp, 4, 1, 0, 0)
		if d.Fault() == nil || !strings.Contains(d.Fault().Error(), "vertex index limit") {
			t.Fatalf("expected maxVertexEnd rejection, got %v", d.Fault())
		}
		d.EndRenderPass(rp)
		d.ReleaseCommandEncoder(enc)

		// Reset health to verify feedback-loop detection (sampling active rtTex).
		d.healthState.Store(uint32(deviceHealthy))
		d.fault = nil
		const fbCode = "test-draw-feedback"
		registerTestShader(t, fbCode, shaderModuleSpec{
			maxVertexEnd: 3,
			bindings: []vkBindingTarget{
				{group: 0, binding: 0, kind: bindingTexture, stages: webgpu.ShaderStageFragment, textureSample: webgpu.TextureSampleUnfilterableFloat},
			},
			resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
				if stage == webgpu.ShaderStageVertex && entry == "vs_main" {
					return testStorageVS, true
				}
				if stage == webgpu.ShaderStageFragment && entry == "fs_main" {
					return testStorageFS, true
				}
				return nil, false
			},
		})
		fbSM := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: fbCode})
		fbBGL := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
			},
		})
		fbPL := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{fbBGL},
		})
		fbPipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: fbPL, Module: fbSM, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		fbBG := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: fbBGL, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}},
		})
		enc2 := d.CreateCommandEncoder()
		rp2 := d.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		d.SetPipeline(rp2, fbPipe)
		d.SetBindGroup(rp2, 0, fbBG)
		d.Draw(rp2, 3, 1, 0, 0)
		if d.Fault() == nil || !strings.Contains(d.Fault().Error(), "feedback loop") {
			t.Fatalf("expected feedback loop rejection, got %v", d.Fault())
		}
		d.EndRenderPass(rp2)
		d.ReleaseCommandEncoder(enc2)
	})

	t.Run("layout_compatibility_and_abort_encoder_on_open_pass", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		d, _, err := openWithOptionsWith(
			func() (vkProbeAPI, error) { return fake, nil },
			func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
			OpenOptions{SuppressDiagnosticPrint: true},
			&bytes.Buffer{},
			true,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		bglA := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		bglB := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		bglC := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			},
		})
		plA := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bglA},
		})
		plB := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bglB},
		})
		plC := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bglC},
		})
		plARes := d.handles[uint64(plA)].(*pipelineLayoutRes)
		plBRes := d.handles[uint64(plB)].(*pipelineLayoutRes)
		plCRes := d.handles[uint64(plC)].(*pipelineLayoutRes)
		if !layoutsCompatibleUpTo(plARes, plBRes, 0) {
			t.Fatal("expected structurally equal layouts to be compatible")
		}
		if layoutsCompatibleUpTo(plARes, plCRes, 0) {
			t.Fatal("expected different layouts to be incompatible")
		}
		if layoutsCompatibleUpTo(plARes, nil, 0) || layoutsCompatibleUpTo(plARes, plBRes, 1) {
			t.Fatal("expected nil or out-of-range set index to be incompatible")
		}

		// Finish while a render pass is still open must close the pass,
		// abort the encoder CB, and reject with a validation fault.
		rt := d.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := d.CreateTextureView(rt)
		enc := d.CreateCommandEncoder()
		_ = d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		if cb := d.Finish(enc); cb != 0 {
			t.Fatalf("Finish with open render pass returned %d, want 0", cb)
		}
		if fake.cmdEndRenderPassCalls != 0 {
			t.Fatalf("Finish(open pass) emitted cmdEndRenderPass %d times, want 0", fake.cmdEndRenderPassCalls)
		}
		if d.Fault() == nil || !strings.Contains(d.Fault().Error(), "render pass still open") {
			t.Fatalf("expected open render pass fault, got %v", d.Fault())
		}
		d.ReleaseCommandEncoder(enc)
		if len(d.handles) != 8 {
			t.Fatalf("live handles after Finish(open pass) + ReleaseCommandEncoder = %d, want 8", len(d.handles))
		}
		for _, v := range d.handles {
			if _, isRP := v.(*renderPassRes); isRP {
				t.Fatal("leaked renderPassRes handle after Finish with open pass")
			}
		}
	})
}
