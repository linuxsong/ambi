//go:build darwin && arm64 && !ios

package metalnative

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openDeviceWithInFlight(t *testing.T, k int) *Device {
	t.Helper()
	dev, rep, err := OpenWithOptions(OpenOptions{MaxInFlight: k})
	if err != nil {
		t.Fatalf("OpenWithOptions(MaxInFlight=%d) failed: %v", k, err)
	}
	want := normalizeMaxInFlight(k)
	if dev.MaxInFlight() != want || rep == nil || rep.MaxInFlight != want {
		dev.Close()
		t.Fatalf("MaxInFlight = (%d, report=%v), want %d", dev.MaxInFlight(), rep, want)
	}
	return dev
}

func submitClearAndCopyToBuffer(t *testing.T, dev *Device, tex webgpu.Texture, view webgpu.TextureView, buf webgpu.Buffer, w, h, bpr uint32, c webgpu.Color) uint64 {
	t.Helper()
	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     c,
		},
	})
	dev.EndRenderPass(rp)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
	)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)
	return dev.LastSubmittedSeq()
}

func TestOpenMaxInFlightAndEpochContract(t *testing.T) {
	var prevEpoch uint64
	for _, k := range []int{-2, 0, 1, 2, 3, 4, 99} {
		dev := openDeviceWithInFlight(t, k)
		if dev.Epoch() <= prevEpoch {
			dev.Close()
			t.Fatalf("epoch %d did not increase past %d", dev.Epoch(), prevEpoch)
		}
		prevEpoch = dev.Epoch()
		dev.Close()
	}

	var nilDev *Device
	if nilDev.MaxInFlight() != 0 || nilDev.Epoch() != 0 || nilDev.CompletedSeq() != 0 || nilDev.LastSubmittedSeq() != 0 || nilDev.Wakeup() != nil {
		t.Fatal("nil Device accessors returned non-zero values")
	}
}

func TestCopyTextureToBufferBlitLoopAndOverflowBoundaries(t *testing.T) {
	dev := openRequiredDevice(t)
	defer dev.Close()

	const texW, texH = 8, 8
	const copyW, copyH = 5, 4
	const bpr = 33024 // 256-byte aligned and > 32768 * 1 (R8Unorm)
	origin := webgpu.Origin3D{X: 2, Y: 3}
	const offset = 11

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer dev.ReleaseTexture(tex)

	src := make([]byte, texW*texH)
	for y := range texH {
		for x := range texW {
			src[y*texW+x] = byte(17 + y*23 + x*7)
		}
	}
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, src,
		webgpu.TextureDataLayout{BytesPerRow: texW, RowsPerImage: texH},
		webgpu.Extent3D{Width: texW, Height: texH, DepthOrArrayLayers: 1})

	bufSize := uint64(offset) + uint64(copyH-1)*bpr + copyW
	buf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  bufSize,
	})
	defer dev.ReleaseBuffer(buf)

	enc := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex, Origin: origin},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: offset, BytesPerRow: bpr, RowsPerImage: copyH}},
		webgpu.Extent3D{Width: copyW, Height: copyH, DepthOrArrayLayers: 1},
	)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	dev.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead failed: %v", err)
		}
		for y := range uint32(copyH) {
			for x := range uint32(copyW) {
				got := data[offset+uint64(y)*bpr+uint64(x)]
				want := src[(origin.Y+y)*texW+(origin.X+x)]
				if got != want {
					t.Fatalf("pixel (%d,%d) = %d, want %d", x, y, got, want)
				}
			}
		}
	})

	// Overflowing BytesPerRow multiplication must be rejected cleanly.
	encBad := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encBad,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 0xffff_ff00, RowsPerImage: 4}},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
	)
	dev.ReleaseCommandEncoder(encBad)
	if dev.Fault() == nil {
		t.Fatal("expected Fault on overflowing BytesPerRow layout")
	}
}

func TestBindingsMatchForGroupSymmetry(t *testing.T) {
	tA := metalBindingTarget{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex, minSize: 16}
	tB := metalBindingTarget{group: 0, binding: 1, kind: bindingTexture, index: 0, stages: webgpu.ShaderStageFragment}
	tC := metalBindingTarget{group: 1, binding: 0, kind: bindingTexture, index: 1, stages: webgpu.ShaderStageFragment}

	p1 := &pipelineRes{bindings: []metalBindingTarget{tA, tB, tC}}
	p2 := &pipelineRes{bindings: []metalBindingTarget{tB, tA}}
	pDup := &pipelineRes{bindings: []metalBindingTarget{tA, tA}}
	pSameDiffOrder := &pipelineRes{bindings: []metalBindingTarget{tB, tA, tC}}
	pDiffStage := &pipelineRes{bindings: []metalBindingTarget{
		{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageFragment},
		tB,
	}}

	if bindingsMatchForGroup(nil, p1, 0) || bindingsMatchForGroup(p1, nil, 0) {
		t.Fatal("nil pipeline must not match")
	}
	if !bindingsMatchForGroup(p1, p1, 0) {
		t.Fatal("same pipeline must match itself")
	}
	if !bindingsMatchForGroup(p1, pSameDiffOrder, 0) || !bindingsMatchForGroup(pSameDiffOrder, p1, 0) {
		t.Fatal("equal binding sets in different slice orders must match symmetrically")
	}
	if !bindingsMatchForGroup(p1, p2, 0) || !bindingsMatchForGroup(p2, p1, 0) {
		t.Fatal("matching group 0 must ignore group 1 differences symmetrically")
	}
	if bindingsMatchForGroup(p1, p2, 1) || bindingsMatchForGroup(p2, p1, 1) {
		t.Fatal("group 1 mismatch must be detected symmetrically")
	}
	if bindingsMatchForGroup(p2, pDup, 0) || bindingsMatchForGroup(pDup, p2, 0) {
		t.Fatal("duplicate entry in one pipeline must be asymmetric-free false in both directions")
	}
	if bindingsMatchForGroup(p2, pDiffStage, 0) || bindingsMatchForGroup(pDiffStage, p2, 0) {
		t.Fatal("different visibility stages must not match")
	}
}

func TestMultiHopPipelineSwitchZeroRedundantWarnings(t *testing.T) {
	const multiWGSL = "// multi-hop-pipeline-switch-test"
	const multiMSL = `
#include <metal_stdlib>
using namespace metal;
struct VIn { float4 col [[attribute(0)]]; };
struct VOut { float4 pos [[position]]; float4 col [[user(loc0)]]; };
vertex VOut vs_vbuf(uint vi [[vertex_id]], VIn in [[stage_in]], constant float4& u [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return VOut{float4(pts[vi], 0.0, 1.0), in.col * u};
}
vertex VOut vs_novb(uint vi [[vertex_id]], constant float4& u [[buffer(0)]]) {
	float2 pts[6] = {
		float2(-1.0, -1.0), float2(1.0, -1.0), float2(-1.0, 1.0),
		float2(-1.0,  1.0), float2(1.0, -1.0), float2(1.0,  1.0)
	};
	return VOut{float4(pts[vi], 0.0, 1.0), u};
}
fragment float4 fs_g0only(VOut in [[stage_in]], texture2d<float> m [[texture(0)]]) {
	return in.col * m.read(uint2(0, 0));
}
fragment float4 fs_g01tex(VOut in [[stage_in]], texture2d<float> m [[texture(0)]], texture2d<float> t [[texture(1)]], sampler s [[sampler(0)]]) {
	return in.col * m.read(uint2(0, 0)) * t.sample(s, float2(0.5, 0.5));
}
fragment float4 fs_overwrite1(VOut in [[stage_in]], texture2d<float> m [[texture(0)]], texture2d<float> ov [[texture(1)]]) {
	return in.col * m.read(uint2(0, 0)) * ov.read(uint2(0, 0));
}
`
	registerTestShader(t, multiWGSL, shaderModuleSpec{
		msl:               multiMSL,
		vertexBufferIndex: 1,
		resolveBindings: func(vs, fs string) ([]metalBindingTarget, bool) {
			u0 := metalBindingTarget{group: 0, binding: 0, kind: bindingBuffer, index: 0, stages: webgpu.ShaderStageVertex, minSize: 16}
			m0 := metalBindingTarget{group: 0, binding: 1, kind: bindingTexture, index: 0, stages: webgpu.ShaderStageFragment}
			t1 := metalBindingTarget{group: 1, binding: 0, kind: bindingTexture, index: 1, stages: webgpu.ShaderStageFragment}
			s0 := metalBindingTarget{group: 1, binding: 1, kind: bindingSampler, index: 0, stages: webgpu.ShaderStageFragment}
			ov1 := metalBindingTarget{group: 0, binding: 2, kind: bindingTexture, index: 1, stages: webgpu.ShaderStageFragment}
			switch fs {
			case "fs_g0only":
				return []metalBindingTarget{u0, m0}, true
			case "fs_g01tex":
				return []metalBindingTarget{u0, m0, t1, s0}, true
			case "fs_overwrite1":
				return []metalBindingTarget{u0, m0, ov1}, true
			default:
				return nil, false
			}
		},
	})

	dev := openRequiredDevice(t)
	defer dev.Close()

	sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: multiWGSL})
	defer dev.ReleaseShaderModule(sm)

	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0)
	bgl0Ov := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 3,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
			{Binding: 2, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl0Ov)
	bgl1 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	defer dev.ReleaseBindGroupLayout(bgl1)

	pl0 := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0}})
	pl01 := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1}})
	plOv := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0Ov}})
	defer dev.ReleasePipelineLayout(pl0)
	defer dev.ReleasePipelineLayout(pl01)
	defer dev.ReleasePipelineLayout(plOv)

	attrs := []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}}
	pipeTexVBuf := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl01, Module: sm, VertexEntry: "vs_vbuf", FragmentEntry: "fs_g01tex",
		ArrayStride: 16, Attributes: attrs, Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	})
	pipeQuadVBuf := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl0, Module: sm, VertexEntry: "vs_vbuf", FragmentEntry: "fs_g0only",
		ArrayStride: 16, Attributes: attrs, Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	})
	pipeNoVBuf := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: pl01, Module: sm, VertexEntry: "vs_novb", FragmentEntry: "fs_g01tex",
		Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	})
	pipeOv := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Layout: plOv, Module: sm, VertexEntry: "vs_novb", FragmentEntry: "fs_overwrite1",
		Format: webgpu.TextureFormatRGBA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	})
	defer dev.ReleaseRenderPipeline(pipeTexVBuf)
	defer dev.ReleaseRenderPipeline(pipeQuadVBuf)
	defer dev.ReleaseRenderPipeline(pipeNoVBuf)
	defer dev.ReleaseRenderPipeline(pipeOv)

	makeSolidTex := func(r, g, b, a uint8) (webgpu.Texture, webgpu.TextureView) {
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:  webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, []byte{r, g, b, a},
			webgpu.TextureDataLayout{BytesPerRow: 4, RowsPerImage: 1},
			webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		return tex, dev.CreateTextureView(tex)
	}
	texMask, viewMask := makeSolidTex(255, 255, 255, 255)
	texImg1, viewImg1 := makeSolidTex(255, 255, 255, 255)
	texOv, viewOv := makeSolidTex(0, 255, 0, 255)
	defer dev.ReleaseTextureView(viewMask)
	defer dev.ReleaseTexture(texMask)
	defer dev.ReleaseTextureView(viewImg1)
	defer dev.ReleaseTexture(texImg1)
	defer dev.ReleaseTextureView(viewOv)
	defer dev.ReleaseTexture(texOv)

	var one4 [16]byte
	for i, v := range [4]float32{1, 1, 1, 1} {
		binary.LittleEndian.PutUint32(one4[i*4:], math.Float32bits(v))
	}
	ubuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
	vbuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
	dev.WriteBuffer(ubuf, 0, one4[:])
	dev.WriteBuffer(vbuf, 0, one4[:])
	defer dev.ReleaseBuffer(ubuf)
	defer dev.ReleaseBuffer(vbuf)

	samp := dev.CreateSampler(webgpu.SamplerDescriptor{})
	defer dev.ReleaseSampler(samp)

	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubuf, Size: 16}, {Binding: 1, TextureView: viewMask}},
	})
	bg0Ov := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0Ov, EntryCount: 3,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ubuf, Size: 16}, {Binding: 1, TextureView: viewMask}, {Binding: 2, TextureView: viewOv}},
	})
	bg1 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl1, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: viewImg1}, {Binding: 1, Sampler: samp}},
	})
	defer dev.ReleaseBindGroup(bg0)
	defer dev.ReleaseBindGroup(bg0Ov)
	defer dev.ReleaseBindGroup(bg1)

	rtTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	rtView := dev.CreateTextureView(rtTex)
	defer dev.ReleaseTextureView(rtView)
	defer dev.ReleaseTexture(rtTex)

	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.SetScissorRect(rp, 0, 0, 2, 2) // Superseded before Draw; must not emit unused scissor warning.
	dev.SetScissorRect(rp, 0, 0, 4, 4)
	dev.SetScissorRect(rp, 0, 0, 4, 4) // Duplicate scissor must be skipped cleanly.
	dev.SetBindGroup(rp, 0, bg0)
	dev.SetBindGroup(rp, 1, bg1)
	dev.SetVertexBuffer(rp, 0, vbuf, 0, 16)

	// Hop 1: group0+group1+vbuf -> group0 only (drops group1) -> group0+group1+vbuf.
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeQuadVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)

	// Hop 2: vbuf -> no-vbuf -> vbuf (same vertex buffer must not trigger redundant warning).
	dev.SetPipeline(rp, pipeNoVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)

	// Hop 3: group0 overwrites fsTex[1] -> switching back to pipeTexVBuf must rebind bg1's fsTex[1].
	dev.SetPipeline(rp, pipeOv)
	dev.SetBindGroup(rp, 0, bg0Ov)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.SetBindGroup(rp, 0, bg0)
	dev.Draw(rp, 6, 1, 0, 0)

	dev.EndRenderPass(rp)
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)

	px := readBackRGBA(t, dev, rtTex, 4, 4)
	if dev.Fault() != nil {
		t.Fatalf("unexpected fault after multi-hop switch: %v", dev.Fault())
	}
	if px[0] != 255 || px[1] != 255 || px[2] != 255 || px[3] != 255 {
		t.Fatalf("final pixel = (%d,%d,%d,%d), want (255,255,255,255)", px[0], px[1], px[2], px[3])
	}
}

func TestMultiSlotInFlightOverlapAndExactSeqWait(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		t.Run(string(rune('0'+k))+"Slots", func(t *testing.T) {
			dev := openDeviceWithInFlight(t, k)
			defer dev.Close()

			var mu sync.Mutex
			seqGates := make(map[uint64]chan struct{})
			arrived := make(map[uint64]chan struct{})
			for s := uint64(1); s <= uint64(k+2); s++ {
				seqGates[s] = make(chan struct{})
				arrived[s] = make(chan struct{}, 1)
			}
			setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
				if devID != dev.id {
					return
				}
				mu.Lock()
				ch := arrived[seq]
				gate := seqGates[seq]
				mu.Unlock()
				if ch != nil {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
				if gate != nil {
					select {
					case <-gate:
					case <-abort:
					}
				}
			})

			const w, h, bpr = 4, 4, 256
			texs := make([]webgpu.Texture, k+1)
			views := make([]webgpu.TextureView, k+1)
			bufs := make([]webgpu.Buffer, k+1)
			for i := range k + 1 {
				texs[i] = dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
					Size:  webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				views[i] = dev.CreateTextureView(texs[i])
				bufs[i] = dev.CreateBuffer(webgpu.BufferDescriptor{
					Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
					Size:  h * bpr,
				})
			}
			defer func() {
				for i := range k + 1 {
					dev.ReleaseTextureView(views[i])
					dev.ReleaseTexture(texs[i])
					dev.ReleaseBuffer(bufs[i])
				}
			}()

			// Submit K frames without blocking while all completions are gated.
			for i := range k {
				seq := submitClearAndCopyToBuffer(t, dev, texs[i], views[i], bufs[i], w, h, bpr,
					webgpu.Color{Red: float64(i+1) * 0.2, Alpha: 1})
				if seq != uint64(i+1) {
					t.Fatalf("submit seq = %d, want %d", seq, i+1)
				}
			}
			snap := dev.snapshot()
			if snap.inFlight != k || snap.completedSeq != 0 {
				t.Fatalf("with K=%d gated in flight: %+v", k, snap)
			}

			// Submitting K+1 must block until slot 1 completes, then proceed even while slots 2..K remain in flight.
			submitDone := make(chan uint64, 1)
			go func() {
				submitDone <- submitClearAndCopyToBuffer(t, dev, texs[k], views[k], bufs[k], w, h, bpr,
					webgpu.Color{Green: 1, Alpha: 1})
			}()

			select {
			case s := <-submitDone:
				t.Fatalf("K+1 submit (%d) did not block while %d slots in flight", s, k)
			case <-time.After(15 * time.Millisecond):
			}

			// Release ONLY slot 1 (slots 2..K stay gated).
			close(seqGates[1])
			select {
			case s := <-submitDone:
				if s != uint64(k+1) {
					t.Fatalf("K+1 submit seq = %d, want %d", s, k+1)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("K+1 submit did not unblock after slot 1 completed")
			}

			if k > 1 {
				// Slot 1's buffer and texture must already be writable/readable without waiting for slots 2..K!
				dev.WriteBuffer(bufs[0], 0, []byte{1, 2, 3, 4})
				dev.WriteTexture(webgpu.TextureCopy{Texture: texs[0]}, make([]byte, w*h*4),
					webgpu.TextureDataLayout{BytesPerRow: w * 4, RowsPerImage: h},
					webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
				var mapped bool
				dev.MapRead(bufs[0], 0, 4, func(data []byte, err error) {
					mapped = true
					if err != nil || !bytes.Equal(data, []byte{1, 2, 3, 4}) {
						t.Fatalf("slot 1 MapRead after completion = (%v, %v)", data, err)
					}
				})
				if !mapped {
					t.Fatal("slot 1 MapRead did not run")
				}
				if got := dev.snapshot(); got.inFlight != k || got.completedSeq != 1 {
					t.Fatalf("expected slots 2..K+1 still in flight: %+v", got)
				}
			}

			// Release remaining slots cleanly.
			for s := uint64(2); s <= uint64(k+2); s++ {
				close(seqGates[s])
			}
			dev.WaitIdle()
			if got := dev.snapshot(); got.inFlight != 0 || got.completedSeq != uint64(k+1) {
				t.Fatalf("after drain: %+v", got)
			}
		})
	}
}

func TestNoNextFrameIndependentDrainAndDeferredRelease(t *testing.T) {
	dev := openDeviceWithInFlight(t, 3)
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

	for range 3 {
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
		dev.ReleaseBuffer(buf)
	}

	snap := dev.snapshot()
	if snap.inFlight != 3 || snap.deferred == 0 || snap.liveHandles != 0 {
		close(gate)
		t.Fatalf("before drain: %+v", snap)
	}

	// Unblock GPU completion and wait ONLY on Wakeup() — no new frame, no WaitIdle(), no Submit(0).
	close(gate)
	deadline := time.After(2 * time.Second)
	for {
		snap = dev.snapshot()
		if snap.inFlight == 0 && snap.deferred == 0 && snap.completedSeq == 3 {
			break
		}
		select {
		case <-dev.Wakeup():
		case <-deadline:
			t.Fatalf("timed out waiting for independent no-next-frame drain: %+v", dev.snapshot())
		}
	}
}

func TestReverseCompletionIdempotencyAndStaleEpoch(t *testing.T) {
	dev := openDeviceWithInFlight(t, 4)
	defer dev.Close()

	var gates [5]chan struct{}
	for i := 1; i <= 4; i++ {
		gates[i] = make(chan struct{})
	}
	setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
		if devID != dev.id || seq == 0 || seq > 4 {
			return
		}
		select {
		case <-gates[seq]:
		case <-abort:
		}
	})

	for range 4 {
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Blue: 1, Alpha: 1})
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
		dev.ReleaseBuffer(buf)
	}

	// Complete slots 4, 3, 2 in reverse order while slot 1 stays blocked.
	for _, s := range []uint64{4, 3, 2} {
		close(gates[s])
		// Poll until handler marks slot done.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			dev.inFlight.mu.Lock()
			slot := dev.inFlight.findLocked(s)
			done := slot != nil && slot.done
			dev.inFlight.mu.Unlock()
			if done {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}

	// Prefix invariant: completedSeq MUST stay 0 and deferred objects must remain unreleased until seq 1 completes.
	snap := dev.snapshot()
	if snap.completedSeq != 0 || snap.deferred == 0 || snap.inFlight != 4 {
		close(gates[1])
		t.Fatalf("reverse completion broke prefix invariant: %+v", snap)
	}

	// Release slot 1: completedSeq must advance contiguously to 4 and release all deferred objects.
	close(gates[1])
	dev.WaitIdle()
	snap = dev.snapshot()
	if snap.completedSeq != 4 || snap.deferred != 0 || snap.inFlight != 0 {
		t.Fatalf("after slot 1 completion: %+v", snap)
	}

	// Replay duplicate, unknown, stale-epoch, and nil-block callbacks: must be strict no-ops.
	onCmdBufCompleted(nil, 0)
	dev.handleCompletion(dev.Epoch()-1, 1, mtlCommandBufferStatusCompleted, 0, "")
	dev.handleCompletion(dev.Epoch(), 1, mtlCommandBufferStatusCompleted, 0, "")
	dev.handleCompletion(dev.Epoch(), 999, mtlCommandBufferStatusError, 1, "late unknown")
	if dev.Fault() != nil || dev.snapshot().completedSeq != 4 {
		t.Fatalf("stale/duplicate completion corrupted device: fault=%v snap=%+v", dev.Fault(), dev.snapshot())
	}

	// Old epoch callback directed at a fresh Device must be ignored.
	oldEpoch := dev.Epoch()
	dev2 := openDeviceWithInFlight(t, 3)
	defer dev2.Close()
	dev2.handleCompletion(oldEpoch, 1, mtlCommandBufferStatusError, int64(mtlCommandBufferErrorDeviceRemoved), "stale")
	if dev2.Fault() != nil || dev2.DeviceLost() {
		t.Fatalf("old device epoch faulted new device: %v", dev2.Fault())
	}
}

func TestReadbackQueueCapacityAndBackpressure(t *testing.T) {
	if (*ReadbackQueue)(nil).Capacity() != 0 || (*ReadbackQueue)(nil).Wakeup() != nil || (*ReadbackQueue)(nil).Poll() != 0 {
		t.Fatal("nil ReadbackQueue accessors must return zero")
	}
	(*ReadbackQueue)(nil).Commit(nil, 1)
	(*ReadbackQueue)(nil).Abort(nil, nil)
	if (*ReadbackQueue)(nil).Cancel(1) {
		t.Fatal("nil ReadbackQueue Cancel must return false")
	}
	(*ReadbackQueue)(nil).Drain()
	(*ReadbackQueue)(nil).Stop()
	(*ReadbackQueue)(nil).Close()

	// Capacity normalization and validation errors.
	devNorm := openDeviceWithInFlight(t, 3)
	defer devNorm.Close()
	if rqDef := NewReadbackQueue(devNorm, ReadbackOptions{}); rqDef.Capacity() != 3 {
		t.Fatalf("default ReadbackQueue capacity = %d, want 3", rqDef.Capacity())
	}
	if rqClamp := NewReadbackQueue(devNorm, ReadbackOptions{Capacity: 999}); rqClamp.Capacity() != maxReadbackCapacity {
		t.Fatalf("clamped ReadbackQueue capacity = %d, want %d", rqClamp.Capacity(), maxReadbackCapacity)
	} else {
		rqClamp.Close()
	}
	rqVal := NewReadbackQueue(devNorm, ReadbackOptions{Capacity: 1})
	for _, badSpec := range []ReadbackTargetSpec{
		{PackRGBA: false, Size: 0},
		{PackRGBA: false, Offset: math.MaxUint64, Size: 4},
		{PackRGBA: true, Width: 0, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm},
		{PackRGBA: true, Width: 4, Height: 4, Format: webgpu.TextureFormatR8Unorm},
		{PackRGBA: true, Width: 4, Height: 4, BytesPerRow: 16, Format: webgpu.TextureFormatRGBA8Unorm},
		{PackRGBA: true, Width: 4, Height: 4, Offset: math.MaxUint64, Format: webgpu.TextureFormatRGBA8Unorm},
	} {
		if _, err := rqVal.Begin(1, badSpec, nil); err == nil {
			t.Fatalf("expected validation error for spec %+v", badSpec)
		}
	}
	rqVal.Close()

	for _, k := range []int{1, 3, 4} {
		t.Run("RejectK"+string(rune('0'+k)), func(t *testing.T) {
			dev := openDeviceWithInFlight(t, k)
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

			rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: k, Backpressure: BackpressureReject})
			defer rq.Close()

			const w, h = 8, 8
			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
				Size:  webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := dev.CreateTextureView(tex)
			defer dev.ReleaseTextureView(view)
			defer dev.ReleaseTexture(tex)

			var results []ReadbackResult
			for i := range k {
				ticket, err := rq.Begin(uint64(i+1), ReadbackTargetSpec{
					Width: w, Height: h, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true,
				}, func(res ReadbackResult) {
					results = append(results, res)
				})
				if err != nil {
					close(gate)
					t.Fatalf("Begin(%d) failed: %v", i, err)
				}
				seq := submitClearAndCopyToBuffer(t, dev, tex, view, ticket.Buffer(), w, h, ticket.BytesPerRow(),
					webgpu.Color{Red: float64(i+1) * 0.2, Alpha: 1})
				rq.Commit(ticket, seq)
			}

			// K+1 must be rejected immediately under BackpressureReject.
			if _, err := rq.Begin(uint64(k+1), ReadbackTargetSpec{
				Width: w, Height: h, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true,
			}, nil); !errors.Is(err, ErrReadbackQueueFull) {
				close(gate)
				t.Fatalf("K+1 Begin err = %v, want ErrReadbackQueueFull", err)
			}

			close(gate)
			rq.Drain()

			// After drain, another request must succeed.
			ticketNext, err := rq.Begin(uint64(k+2), ReadbackTargetSpec{
				Width: w, Height: h, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true,
			}, func(res ReadbackResult) {
				results = append(results, res)
			})
			if err != nil {
				t.Fatalf("post-drain Begin failed: %v", err)
			}
			seqNext := submitClearAndCopyToBuffer(t, dev, tex, view, ticketNext.Buffer(), w, h, ticketNext.BytesPerRow(),
				webgpu.Color{Green: 1, Alpha: 1})
			rq.Commit(ticketNext, seqNext)
			rq.Drain()

			if len(results) != k+1 {
				t.Fatalf("delivered %d results, want %d", len(results), k+1)
			}
			st := rq.Stats()
			if st.Rejected != 1 || st.Delivered != uint64(k+1) {
				t.Fatalf("stats = %+v", st)
			}
		})
	}

	// BackpressureWait must reject if all K slots are unsubmitted rbRecording (prevents deadlock),
	// and must wait/succeed when active rbPending requests drain.
	t.Run("WaitBackpressureAndUncommittedDeadlockGuard", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()
		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureWait})
		defer rq.Close()

		spec := ReadbackTargetSpec{Width: 4, Height: 1, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		t1, err := rq.Begin(1, spec, nil)
		if err != nil {
			t.Fatalf("Begin 1: %v", err)
		}
		t2, err := rq.Begin(2, spec, nil)
		if err != nil {
			t.Fatalf("Begin 2: %v", err)
		}
		// Both are rbRecording (not committed): BackpressureWait must not hang.
		if _, err := rq.Begin(3, spec, nil); !errors.Is(err, ErrReadbackQueueFull) {
			t.Fatalf("Begin 3 while all recording err = %v, want ErrReadbackQueueFull", err)
		}

		// Commit t1 & t2 with real submissions while gate holds t1 slightly, then verify Begin 3 waits and succeeds.
		gate1 := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
			if devID == dev.id && seq == 1 {
				select {
				case <-gate1:
				case <-abort:
				}
			}
		})
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, tex, view, t1.Buffer(), 4, 1, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, tex, view, t2.Buffer(), 4, 1, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))

		go func() {
			time.Sleep(15 * time.Millisecond)
			close(gate1)
		}()
		t3, err := rq.Begin(3, spec, nil)
		if err != nil {
			t.Fatalf("Begin 3 after wait failed: %v", err)
		}
		rq.Commit(t3, submitClearAndCopyToBuffer(t, dev, tex, view, t3.Buffer(), 4, 1, t3.BytesPerRow(), webgpu.Color{Blue: 1, Alpha: 1}))
		rq.Drain()
	})
}

func TestReadbackQueueEvery17BeatsDeferTwoAndOrdering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		k      int
		format webgpu.TextureFormat
	}{
		{name: "K3_RGBA8", k: 3, format: webgpu.TextureFormatRGBA8Unorm},
		{name: "K4_BGRA8", k: 4, format: webgpu.TextureFormatBGRA8Unorm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := openDeviceWithInFlight(t, tc.k)
			defer dev.Close()

			const totalBeats = 55
			const w, h = 13, 7 // Odd dimensions to exercise row padding and BGRA swizzle.

			// Hold GPU completion for every 17th submission until two later frames submit,
			// proving out-of-order completion never breaks delivery order or data integrity.
			var gateMu sync.Mutex
			heldGates := make(map[uint64]chan struct{})
			for beat := uint64(17); beat <= totalBeats; beat += 17 {
				heldGates[beat] = make(chan struct{})
			}
			setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
				if devID != dev.id {
					return
				}
				gateMu.Lock()
				ch := heldGates[seq]
				gateMu.Unlock()
				if ch != nil {
					select {
					case <-ch:
					case <-abort:
					}
				}
			})

			rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: tc.k, Backpressure: BackpressureWait})
			defer rq.Close()

			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
				Size:  webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: tc.format,
			})
			view := dev.CreateTextureView(tex)
			defer dev.ReleaseTextureView(view)
			defer dev.ReleaseTexture(tex)

			type record struct {
				res    ReadbackResult
				digest [32]byte
				copyAt []byte
			}
			delivered := make([]record, 0, totalBeats)
			seenIDs := make(map[uint64]int, totalBeats)
			deferRemaining := 0

			for beat := 1; beat <= totalBeats; beat++ {
				if beat%17 == 0 {
					deferRemaining = 2
				}

				rByte := uint8((beat * 19) & 0xff)
				gByte := uint8((beat * 37) & 0xff)
				bByte := uint8((beat * 53) & 0xff)
				clearCol := webgpu.Color{
					Red:   float64(rByte) / 255.0,
					Green: float64(gByte) / 255.0,
					Blue:  float64(bByte) / 255.0,
					Alpha: 1.0,
				}
				// On BGRA8Unorm attachment, clearing with (R, G, B, A) writes R,G,B logically into RGBA channels,
				// and CopyTextureToBuffer returns BGRA which PackRGBA swaps back to (R, G, B, A).

				beatVal := beat
				ticket, err := rq.Begin(uint64(beatVal*10), ReadbackTargetSpec{
					Width: w, Height: h, Format: tc.format, PackRGBA: true,
				}, func(res ReadbackResult) {
					if res.Err != nil {
						t.Errorf("beat %d unexpected error: %v", beatVal, res.Err)
						return
					}
					sum := sha256.Sum256(res.Data)
					delivered = append(delivered, record{
						res:    res,
						digest: sum,
						copyAt: append([]byte(nil), res.Data...),
					})
					seenIDs[res.RequestID]++
				})
				if err != nil {
					t.Fatalf("beat %d Begin failed: %v", beat, err)
				}
				seq := submitClearAndCopyToBuffer(t, dev, tex, view, ticket.Buffer(), w, h, ticket.BytesPerRow(), clearCol)
				rq.Commit(ticket, seq)

				// Release the held 17th-beat completion after two additional submissions have occurred.
				if beat > 2 && (beat-2)%17 == 0 {
					gateMu.Lock()
					ch := heldGates[uint64(beat-2)]
					delete(heldGates, uint64(beat-2))
					gateMu.Unlock()
					if ch != nil {
						close(ch)
					}
				}

				if deferRemaining > 0 {
					deferRemaining--
					continue
				}
				rq.Poll()
			}

			// Release any tail gate and drain with NO next frame.
			gateMu.Lock()
			for seq, ch := range heldGates {
				close(ch)
				delete(heldGates, seq)
			}
			gateMu.Unlock()
			rq.Drain()

			if len(delivered) != totalBeats {
				t.Fatalf("delivered %d frames, want %d", len(delivered), totalBeats)
			}
			for i, rec := range delivered {
				wantReq := uint64(i + 1)
				wantFrame := uint64((i + 1) * 10)
				if rec.res.RequestID != wantReq || rec.res.FrameID != wantFrame || rec.res.DeviceEpoch != dev.Epoch() {
					t.Fatalf("idx %d got (req=%d frame=%d epoch=%d), want (%d,%d,%d)",
						i, rec.res.RequestID, rec.res.FrameID, rec.res.DeviceEpoch, wantReq, wantFrame, dev.Epoch())
				}
				if seenIDs[wantReq] != 1 {
					t.Fatalf("request %d delivered %d times, want 1", wantReq, seenIDs[wantReq])
				}
				// Verify caller's returned slice was NEVER overwritten by subsequent staging buffer reuse!
				if gotSum := sha256.Sum256(rec.res.Data); gotSum != rec.digest || !bytes.Equal(rec.res.Data, rec.copyAt) {
					t.Fatalf("request %d pixel slice mutated after subsequent frames!", wantReq)
				}
				wantR := uint8(((i + 1) * 19) & 0xff)
				wantG := uint8(((i + 1) * 37) & 0xff)
				wantB := uint8(((i + 1) * 53) & 0xff)
				if diffInt(rec.res.Data[0], wantR) > 1 || diffInt(rec.res.Data[1], wantG) > 1 || diffInt(rec.res.Data[2], wantB) > 1 || rec.res.Data[3] != 255 {
					t.Fatalf("request %d pixel = (%d,%d,%d,%d), want ~(%d,%d,%d,255)",
						wantReq, rec.res.Data[0], rec.res.Data[1], rec.res.Data[2], rec.res.Data[3], wantR, wantG, wantB)
				}
			}
			if st := rq.Stats(); st.StagingReused == 0 || st.Pending != 0 {
				t.Fatalf("expected staging reuse and zero pending after drain: %+v", st)
			}
		})
	}
}

func TestReadbackQueueCancelAbortStopAndClose(t *testing.T) {
	t.Run("CancelMiddleRequestAndAbortPreservesOrder", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 4)
		defer dev.Close()

		gate1 := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
			if devID == dev.id && seq == 1 {
				select {
				case <-gate1:
				case <-abort:
				}
			}
		})

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 4, Backpressure: BackpressureReject})
		defer rq.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		var out []ReadbackResult
		onDone := func(res ReadbackResult) { out = append(out, res) }

		t1, err := rq.Begin(1, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, tex, view, t1.Buffer(), 4, 4, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))

		t2, err := rq.Begin(2, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, tex, view, t2.Buffer(), 4, 4, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))

		t3, err := rq.Begin(3, ReadbackTargetSpec{Size: 16}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		abortErr := errors.New("encode failed")
		rq.Abort(t3, abortErr)

		t4, err := rq.Begin(4, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t4, submitClearAndCopyToBuffer(t, dev, tex, view, t4.Buffer(), 4, 4, t4.BytesPerRow(), webgpu.Color{Blue: 1, Alpha: 1}))

		// Cancel req 2 while req 1 is still gated: req 2 must NOT jump ahead of req 1.
		if !rq.Cancel(t2.RequestID()) {
			t.Fatal("Cancel(t2) returned false")
		}
		if rq.Cancel(t2.RequestID()) || rq.Cancel(0) {
			t.Fatal("duplicate/zero Cancel must return false")
		}
		if n := rq.Poll(); n != 0 {
			t.Fatalf("Poll while head req 1 gated delivered %d items, want 0", n)
		}

		close(gate1)
		rq.Drain()

		if len(out) != 4 {
			t.Fatalf("delivered %d items, want 4", len(out))
		}
		if out[0].RequestID != 1 || out[0].Err != nil || out[0].Data[0] != 255 {
			t.Fatalf("out[0] = %+v", out[0])
		}
		if out[1].RequestID != 2 || !errors.Is(out[1].Err, ErrReadbackCancelled) {
			t.Fatalf("out[1] = %+v, want ErrReadbackCancelled", out[1])
		}
		if out[2].RequestID != 3 || !errors.Is(out[2].Err, abortErr) {
			t.Fatalf("out[2] = %+v, want abortErr", out[2])
		}
		if out[3].RequestID != 4 || out[3].Err != nil || out[3].Data[2] != 255 {
			t.Fatalf("out[3] = %+v", out[3])
		}
	})

	t.Run("StopReleasesStagingAndAllowsContinuedDrawing", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 3, Backpressure: BackpressureWait})
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		// Warm pool with two readback cycles.
		for i := range 4 {
			tk, err := rq.Begin(uint64(i+1), ReadbackTargetSpec{
				Width: 16, Height: 16, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true,
			}, nil)
			if err != nil {
				t.Fatalf("Begin %d: %v", i, err)
			}
			rq.Commit(tk, submitClearAndCopyToBuffer(t, dev, tex, view, tk.Buffer(), 16, 16, tk.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))
		}
		rq.Drain()
		if st := rq.Stats(); st.PooledStaging == 0 {
			t.Fatalf("expected pooled staging before Stop: %+v", st)
		}

		// Stop reading back, verify pool drains to zero and new Begin is rejected.
		rq.Stop()
		if _, err := rq.Begin(99, ReadbackTargetSpec{Size: 16}, nil); !errors.Is(err, ErrReadbackStopped) {
			t.Fatalf("Begin after Stop err = %v, want ErrReadbackStopped", err)
		}
		dev.WaitIdle()
		st := rq.Stats()
		if st.PooledStaging != 0 || st.Pending != 0 || st.StagingReleased != st.StagingCreated {
			t.Fatalf("staging leak after Stop: %+v", st)
		}

		// Continue normal rendering on the same Device without readback.
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 16 * 256})
		defer dev.ReleaseBuffer(buf)
		for range 10 {
			submitClearAndCopyToBuffer(t, dev, tex, view, buf, 16, 16, 256, webgpu.Color{Green: 1, Alpha: 1})
		}
		dev.WaitIdle()
		if dev.Fault() != nil {
			t.Fatalf("continued drawing after Stop faulted: %v", dev.Fault())
		}
		rq.Close()
	})

	t.Run("CloseDeliversTerminalErrorOnceAndHandlesReentrancy", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		gate := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, _ uint64, abort <-chan struct{}) {
			if devID == dev.id {
				select {
				case <-gate:
				case <-abort:
				}
			}
		})

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 3, Backpressure: BackpressureReject})
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		var got []ReadbackResult
		var reentrantOnce sync.Once
		onDone := func(res ReadbackResult) {
			got = append(got, res)
			reentrantOnce.Do(func() {
				rq.Close()
			})
		}

		t1, err := rq.Begin(1, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, tex, view, t1.Buffer(), 4, 4, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))

		t2, err := rq.Begin(2, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, onDone)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, tex, view, t2.Buffer(), 4, 4, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))

		// Keep t3 uncommitted in rbRecording across Close().
		_, err = rq.Begin(3, ReadbackTargetSpec{Size: 16}, onDone)
		if err != nil {
			t.Fatal(err)
		}

		close(gate)
		rq.Close()
		dev.WaitIdle()

		if len(got) != 3 {
			t.Fatalf("delivered %d items on Close, want 3", len(got))
		}
		for i, res := range got {
			if res.RequestID != uint64(i+1) || !errors.Is(res.Err, ErrReadbackClosed) {
				t.Fatalf("got[%d] = %+v, want RequestID=%d ErrReadbackClosed", i, res, i+1)
			}
		}
		if st := rq.Stats(); st.StagingReleased != st.StagingCreated || st.PooledStaging != 0 || st.Pending != 0 {
			t.Fatalf("after Close stats = %+v", st)
		}
	})

	t.Run("StagingResizeShrinkAndPoolEvictionBound", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()
		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureReject})
		defer rq.Close()

		texSmall := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		viewSmall := dev.CreateTextureView(texSmall)
		defer dev.ReleaseTextureView(viewSmall)
		defer dev.ReleaseTexture(texSmall)

		smallSpec := ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		// Fill the bounded staging pool to capacity=2 concurrently.
		t1, err := rq.Begin(1, smallSpec, nil)
		if err != nil {
			t.Fatal(err)
		}
		t2, err := rq.Begin(2, smallSpec, nil)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, texSmall, viewSmall, t1.Buffer(), 4, 4, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, texSmall, viewSmall, t2.Buffer(), 4, 4, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))
		rq.Drain()

		if st := rq.Stats(); st.PooledStaging != 2 || st.StagingCreated != 2 {
			t.Fatalf("after filling pool: %+v", st)
		}

		// Reuse one pooled small staging buffer while keeping another pooled entry idle.
		tReuse, err := rq.Begin(3, smallSpec, nil)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(tReuse, submitClearAndCopyToBuffer(t, dev, texSmall, viewSmall, tReuse.Buffer(), 4, 4, tReuse.BytesPerRow(), webgpu.Color{Blue: 1, Alpha: 1}))
		rq.Drain()

		// Now occupy 2 concurrent big slots (> 2x small size) so pool evicts old mismatched entries instead of exceeding Cap.
		texBig := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		viewBig := dev.CreateTextureView(texBig)
		defer dev.ReleaseTextureView(viewBig)
		defer dev.ReleaseTexture(texBig)

		bigSpec := ReadbackTargetSpec{Width: 64, Height: 64, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		b1, err := rq.Begin(4, bigSpec, nil)
		if err != nil {
			t.Fatal(err)
		}
		b2, err := rq.Begin(5, bigSpec, nil)
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(b1, submitClearAndCopyToBuffer(t, dev, texBig, viewBig, b1.Buffer(), 64, 64, b1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))
		rq.Commit(b2, submitClearAndCopyToBuffer(t, dev, texBig, viewBig, b2.Buffer(), 64, 64, b2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))
		rq.Drain()

		st := rq.Stats()
		if st.StagingReused == 0 || st.PooledStaging > 2 || st.StagingCreated != 4 {
			t.Fatalf("unexpected pool resize/eviction stats: %+v", st)
		}
		rq.Close()
		dev.WaitIdle()
		st = rq.Stats()
		if st.StagingReleased != st.StagingCreated || st.PooledStaging != 0 {
			t.Fatalf("pool leak after Close: %+v", st)
		}
	})

	t.Run("ConcurrentWaitAndCancelWakesWithoutNextFrame", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		gate := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, _ uint64, abort <-chan struct{}) {
			if devID == dev.id {
				select {
				case <-gate:
				case <-abort:
				}
			}
		})

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureReject})
		defer rq.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		var got atomic.Int32
		tk, err := rq.Begin(1, ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}, func(res ReadbackResult) {
			if !errors.Is(res.Err, ErrReadbackCancelled) {
				t.Errorf("got err %v, want ErrReadbackCancelled", res.Err)
			}
			got.Add(1)
		})
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(tk, submitClearAndCopyToBuffer(t, dev, tex, view, tk.Buffer(), 4, 4, tk.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))

		go func() {
			time.Sleep(15 * time.Millisecond)
			rq.Cancel(tk.RequestID())
		}()
		rq.Drain()
		close(gate)
		if got.Load() != 1 {
			t.Fatalf("delivered = %d, want 1", got.Load())
		}
	})
}

func TestMultiSlotFaultsDroppedCompletionAndReadback(t *testing.T) {
	t.Run("CmdBufferErrorOnMiddleSlot_K3", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 3, Backpressure: BackpressureReject})
		defer rq.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		var results []ReadbackResult
		spec := ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}

		t1, err := rq.Begin(1, spec, func(res ReadbackResult) { results = append(results, res) })
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, tex, view, t1.Buffer(), 4, 4, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))

		t2, err := rq.Begin(2, spec, func(res ReadbackResult) { results = append(results, res) })
		if err != nil {
			t.Fatal(err)
		}
		dev.injectNextCmdBufferError(2) // MTLCommandBufferErrorInternal
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, tex, view, t2.Buffer(), 4, 4, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))

		// Uncommitted slot 3 after fault starts propagating: Commit(0) triggers rbFailed submission error path.
		rq.Drain()
		if dev.Fault() == nil {
			t.Fatal("expected non-nil device fault")
		}
		if len(results) != 2 || results[0].RequestID != 1 || results[1].RequestID != 2 || results[1].Err == nil {
			t.Fatalf("unexpected readback results = %+v", results)
		}
		if _, err := rq.Begin(3, spec, nil); err == nil {
			t.Fatal("expected Begin to fail after device fault")
		}
		// MapRead on a faulted device must invoke callback once with fault error.
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
		var mapCalls int
		dev.MapRead(buf, 0, 256, func(_ []byte, mapErr error) {
			mapCalls++
			if mapErr == nil {
				t.Error("expected MapRead error on faulted device")
			}
		})
		if mapCalls != 1 {
			t.Fatalf("MapRead callback count = %d, want 1", mapCalls)
		}
	})

	t.Run("DeviceRemovedCompletionMarksLostWithConcurrentPoll", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 3, Backpressure: BackpressureReject})
		defer rq.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)

		var lostWithoutFault atomic.Bool
		stopPoll := make(chan struct{})
		var pollWG sync.WaitGroup
		pollWG.Go(func() {
			for {
				select {
				case <-stopPoll:
					return
				default:
					if dev.DeviceLost() && dev.Fault() == nil {
						lostWithoutFault.Store(true)
					}
					time.Sleep(time.Millisecond)
				}
			}
		})

		var got ReadbackResult
		spec := ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		tk, err := rq.Begin(1, spec, func(res ReadbackResult) { got = res })
		if err != nil {
			t.Fatal(err)
		}
		dev.injectNextCmdBufferError(int64(mtlCommandBufferErrorDeviceRemoved))
		rq.Commit(tk, submitClearAndCopyToBuffer(t, dev, tex, view, tk.Buffer(), 4, 4, tk.BytesPerRow(), webgpu.Color{Blue: 1, Alpha: 1}))
		rq.Drain()
		close(stopPoll)
		pollWG.Wait()

		if lostWithoutFault.Load() {
			t.Fatal("observed DeviceLost()==true while Fault()==nil")
		}
		if !dev.DeviceLost() || dev.Fault() == nil {
			t.Fatalf("lost=%v fault=%v, want lost+fault", dev.DeviceLost(), dev.Fault())
		}
		if got.Err == nil {
			t.Fatalf("expected error on device removed readback, got %+v", got)
		}
		if st, ok := webgpu.StageOf(got.Err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("readback error stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, got.Err)
		}
	})

	t.Run("DroppedCompletionNeverHangsWaitIdleOrClose", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)

		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 3, Backpressure: BackpressureReject})
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)

		var delivered atomic.Int32
		spec := ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		tk, err := rq.Begin(1, spec, func(res ReadbackResult) {
			delivered.Add(1)
			if res.Err == nil {
				t.Errorf("expected error when device lost before completion, got nil")
			}
		})
		if err != nil {
			t.Fatal(err)
		}

		// Simulate a lost/dropped Metal completion callback on slot 1 with a deferred texture release.
		dev.injectDropNextCompletion()
		seq := submitClearAndCopyToBuffer(t, dev, tex, view, tk.Buffer(), 4, 4, tk.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1})
		rq.Commit(tk, seq)

		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
		snapBefore := dev.snapshot()
		if snapBefore.inFlight != 1 || snapBefore.deferred == 0 {
			t.Fatalf("expected pending dropped slot and deferred resources, got %+v", snapBefore)
		}

		// LoseDevice must immediately unblock Drain, WaitIdle, and Close without hanging.
		dev.LoseDevice()
		done := make(chan struct{})
		go func() {
			rq.Drain()
			dev.WaitIdle()
			rq.Close()
			dev.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("Drain/WaitIdle/Close hung after dropped completion + LoseDevice")
		}

		if delivered.Load() != 1 {
			t.Fatalf("delivered count = %d, want 1", delivered.Load())
		}
		snapAfter := dev.snapshot()
		if snapAfter.deferred != 0 || snapAfter.liveHandles != 0 || !snapAfter.closed {
			t.Fatalf("resource balance after Close with dropped completion: %+v", snapAfter)
		}
	})

	t.Run("CloseUnblocksWaitingRingSlotAndBackpressureWait", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 2)
		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureWait})

		gate := make(chan struct{})
		setCompletionGateForTest(t, func(devID, _, _ uint64, abort <-chan struct{}) {
			if devID == dev.id {
				select {
				case <-gate:
				case <-abort:
				}
			}
		})

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)

		spec := ReadbackTargetSpec{Width: 4, Height: 4, Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
		var delivered atomic.Int32
		t1, err := rq.Begin(1, spec, func(ReadbackResult) { delivered.Add(1) })
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t1, submitClearAndCopyToBuffer(t, dev, tex, view, t1.Buffer(), 4, 4, t1.BytesPerRow(), webgpu.Color{Red: 1, Alpha: 1}))

		t2, err := rq.Begin(2, spec, func(ReadbackResult) { delivered.Add(1) })
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(t2, submitClearAndCopyToBuffer(t, dev, tex, view, t2.Buffer(), 4, 4, t2.BytesPerRow(), webgpu.Color{Green: 1, Alpha: 1}))

		// Start a BackpressureWait Begin(3) in another goroutine that blocks while 2 slots are pending.
		beginErr := make(chan error, 1)
		go func() {
			_, err := rq.Begin(3, spec, nil)
			beginErr <- err
		}()
		time.Sleep(15 * time.Millisecond)

		// DestroyForTest simulates sudden device loss while waits are active.
		dev.DestroyForTest()
		select {
		case err := <-beginErr:
			if err == nil {
				t.Fatal("expected blocked Begin to fail on DestroyForTest")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("BackpressureWait Begin hung after DestroyForTest")
		}

		// Commit(0) path on aborted ticket before Close must fail cleanly and wake Drain/Close.
		tFake, err := NewReadbackQueue(dev, ReadbackOptions{}).Begin(1, spec, nil)
		if err == nil || tFake != nil {
			t.Fatalf("expected Begin on lost device to fail, ticket=%v err=%v", tFake, err)
		}

		close(gate)
		rq.Drain()
		if delivered.Load() != 2 {
			t.Fatalf("delivered = %d, want 2", delivered.Load())
		}
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
		rq.Close()
		dev.Close()
		if snap := dev.snapshot(); snap.deferred != 0 || snap.liveHandles != 0 {
			t.Fatalf("leaked handles after DestroyForTest close: %+v", snap)
		}
	})

	t.Run("CommitZeroTurnsTicketToSubmitFailure", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()
		rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureReject})
		defer rq.Close()

		var got ReadbackResult
		tk, err := rq.Begin(1, ReadbackTargetSpec{Size: 256}, func(res ReadbackResult) { got = res })
		if err != nil {
			t.Fatal(err)
		}
		rq.Commit(tk, 0)
		rq.Drain()
		if got.Err == nil {
			t.Fatal("expected error for Commit(ticket, 0)")
		}
		if st := rq.Stats(); st.Failed != 1 || st.Delivered != 1 {
			t.Fatalf("stats = %+v, want Failed=1 Delivered=1", st)
		}
	})
}

func TestReadbackTicketAndRawPayloadEdgeCases(t *testing.T) {
	var nilTicket *ReadbackTicket
	if nilTicket.RequestID() != 0 || nilTicket.FrameID() != 0 || nilTicket.DeviceEpoch() != 0 ||
		nilTicket.Buffer() != 0 || nilTicket.BytesPerRow() != 0 || nilTicket.CopySize() != 0 {
		t.Fatal("nil ReadbackTicket accessors must return zero")
	}
	dev := openDeviceWithInFlight(t, 3)
	defer dev.Close()
	if dev.rt.nsErrorString(0) != "" {
		t.Fatalf("nsErrorString(0) = %q, want empty", dev.rt.nsErrorString(0))
	}
	if code, desc := dev.rt.extractCmdBufferError(0); code != 0 || desc != "" {
		t.Fatalf("extractCmdBufferError(0) = (%d, %q), want (0, \"\")", code, desc)
	}
	rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: 2, Backpressure: BackpressureReject})
	defer rq.Close()

	// Unpacked copy spec deriving CopySize from BytesPerRow * Height.
	const bpr, h = uint32(256), uint32(2)
	const off = uint64(64)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: h, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(tex)
	defer dev.ReleaseTextureView(view)
	defer dev.ReleaseTexture(tex)

	var got ReadbackResult
	tk, err := rq.Begin(77, ReadbackTargetSpec{
		BytesPerRow: bpr,
		Height:      h,
		Offset:      off,
		PackRGBA:    false,
	}, func(res ReadbackResult) { got = res })
	if err != nil {
		t.Fatalf("Begin raw copy failed: %v", err)
	}
	if tk.FrameID() != 77 || tk.DeviceEpoch() != dev.Epoch() || tk.CopySize() != uint64(bpr)*uint64(h) {
		t.Fatalf("unexpected ticket fields: frame=%d epoch=%d copySize=%d", tk.FrameID(), tk.DeviceEpoch(), tk.CopySize())
	}

	enc := dev.CreateCommandEncoder()
	rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 1, Alpha: 1},
		},
	})
	dev.EndRenderPass(rp)
	dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: tk.Buffer(), Layout: webgpu.TextureDataLayout{Offset: off, BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: 4, Height: h, DepthOrArrayLayers: 1})
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	dev.Submit(cb)
	dev.ReleaseCommandBuffer(cb)
	rq.Commit(tk, dev.LastSubmittedSeq())
	rq.Drain()

	if got.Err != nil || uint64(len(got.Data)) != tk.CopySize() {
		t.Fatalf("raw readback = (len=%d, err=%v), want len=%d", len(got.Data), got.Err, tk.CopySize())
	}
	if got.Data[0] != 255 || got.Data[1] != 0 || got.Data[2] != 0 || got.Data[3] != 255 {
		t.Fatalf("unexpected raw pixel[0..3] = %v", got.Data[:4])
	}
}

func runDeviceHighResLifetime(t *testing.T, k, w, h int, intermittent bool) {
	t.Helper()
	const frames = 16
	dev := openDeviceWithInFlight(t, k)
	rq := NewReadbackQueue(dev, ReadbackOptions{Capacity: k, Backpressure: BackpressureWait})

	texs := make([]webgpu.Texture, k)
	views := make([]webgpu.TextureView, k)
	for i := range k {
		texs[i] = dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		views[i] = dev.CreateTextureView(texs[i])
	}

	var delivered int
	spec := ReadbackTargetSpec{Width: uint32(w), Height: uint32(h), Format: webgpu.TextureFormatRGBA8Unorm, PackRGBA: true}
	for frame := 1; frame <= frames; frame++ {
		slot := (frame - 1) % k
		tk, err := rq.Begin(uint64(frame), spec, func(res ReadbackResult) {
			delivered++
			if res.Err != nil || len(res.Data) != w*h*4 {
				t.Errorf("frame %d result err=%v len=%d", res.FrameID, res.Err, len(res.Data))
			}
		})
		if err != nil {
			t.Fatalf("Begin frame %d: %v", frame, err)
		}
		seq := submitClearAndCopyToBuffer(t, dev, texs[slot], views[slot], tk.Buffer(), uint32(w), uint32(h), tk.BytesPerRow(),
			webgpu.Color{Red: float64(frame%8) * 0.1, Green: 0.4, Blue: 0.8, Alpha: 1})
		rq.Commit(tk, seq)
		if intermittent && frame%k == 0 {
			time.Sleep(15 * time.Millisecond)
			rq.Poll()
		}
	}

	rq.Drain()
	if delivered != frames {
		t.Fatalf("delivered = %d, want %d", delivered, frames)
	}
	rq.Stop()
	if st := rq.Stats(); st.PooledStaging != 0 {
		t.Fatalf("after Stop PooledStaging = %d, want 0", st.PooledStaging)
	}

	// Continue normal offscreen work without readback, then release everything.
	extra := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 256})
	for frame := range 8 {
		_ = submitClearAndCopyToBuffer(t, dev, texs[frame%k], views[frame%k], extra, 4, 4, 256, webgpu.Color{Blue: 1, Alpha: 1})
	}
	dev.ReleaseBuffer(extra)
	for i := range k {
		dev.ReleaseTextureView(views[i])
		dev.ReleaseTexture(texs[i])
	}
	rq.Close()
	dev.WaitIdle()
	if st := rq.Stats(); st.PooledStaging != 0 || st.Pending != 0 || st.StagingReleased != st.StagingCreated {
		t.Fatalf("readback stats leak: %+v", st)
	}
	snapIdle := dev.snapshot()
	if snapIdle.inFlight != 0 || snapIdle.deferred != 0 || snapIdle.liveHandles != 0 {
		t.Fatalf("after WaitIdle + release: %+v", snapIdle)
	}
	dev.Close()
	snapClose := dev.snapshot()
	if snapClose.liveHandles != 0 || snapClose.deferred != 0 || snapClose.leakedOnClose != 0 {
		t.Fatalf("after Close leak: %+v", snapClose)
	}
}

func TestMultiSlotHighResLifetimeZeroBalance(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		for _, res := range [][2]int{{1024, 640}, {2560, 1440}} {
			for _, intermittent := range []bool{false, true} {
				t.Run(fmt.Sprintf("K=%d_%dx%d_intermittent=%v", k, res[0], res[1], intermittent), func(t *testing.T) {
					runDeviceHighResLifetime(t, k, res[0], res[1], intermittent)
				})
			}
		}
	}
}
