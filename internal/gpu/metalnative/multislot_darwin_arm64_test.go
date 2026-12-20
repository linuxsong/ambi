//go:build darwin && arm64 && !ios

package metalnative

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openDeviceWithInFlight(tb testing.TB, k int) *Device {
	tb.Helper()
	dev, rep, err := OpenWithOptions(OpenOptions{MaxInFlight: k})
	if err != nil {
		tb.Fatalf("OpenWithOptions(MaxInFlight=%d) failed: %v", k, err)
	}
	want := normalizeMaxInFlight(k)
	if dev.MaxInFlight() != want || rep == nil || rep.MaxInFlight != want {
		dev.Close()
		tb.Fatalf("MaxInFlight = (%d, report=%v), want %d", dev.MaxInFlight(), rep, want)
	}
	return dev
}

func submitClearAndCopyToBuffer(tb testing.TB, dev *Device, tex webgpu.Texture, view webgpu.TextureView, buf webgpu.Buffer, w, h, bpr uint32, c webgpu.Color) uint64 {
	tb.Helper()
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

func waitUntilDoneOrFatal(tb testing.TB, desc string, cond func() bool) {
	tb.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	tb.Fatalf("timed out waiting for %s", desc)
}

func setSplitSeqGateForTest(t *testing.T, dev *Device, gate1, arrived1, gateRest chan struct{}) {
	t.Helper()
	setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
		if devID != dev.id {
			return
		}
		if seq == 1 {
			if arrived1 != nil {
				select {
				case arrived1 <- struct{}{}:
				default:
				}
			}
			select {
			case <-gate1:
			case <-abort:
			}
			return
		}
		if gateRest != nil {
			select {
			case <-gateRest:
			case <-abort:
			}
		}
	})
}

func TestOpenMaxInFlightEpochAndClosedContract(t *testing.T) {
	var prevEpoch uint64
	for _, k := range []int{-2, 0, 1, 2, 3, 4, 99} {
		dev := openDeviceWithInFlight(t, k)
		if dev.Epoch() <= prevEpoch {
			dev.Close()
			t.Fatalf("epoch %d did not increase past %d", dev.Epoch(), prevEpoch)
		}
		if dev.Closed() {
			dev.Close()
			t.Fatalf("fresh device reported Closed()==true")
		}
		prevEpoch = dev.Epoch()
		dev.Close()
		if !dev.Closed() {
			t.Fatalf("closed device reported Closed()==false")
		}
	}

	var nilDev *Device
	if nilDev.MaxInFlight() != 0 || nilDev.Epoch() != 0 || nilDev.CompletedSeq() != 0 ||
		nilDev.LastSubmittedSeq() != 0 || nilDev.Wakeup() != nil || !nilDev.Closed() {
		t.Fatal("nil Device accessors returned unexpected values")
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

	// Overflow case 1: BytesPerRow product wrapping 64-bit / exceeding buffer size.
	t.Run("BytesPerRowOverflow", func(t *testing.T) {
		d := openRequiredDevice(t)
		defer d.Close()
		tx := d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		bf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 256})
		defer d.ReleaseTexture(tx)
		defer d.ReleaseBuffer(bf)

		encBad := d.CreateCommandEncoder()
		d.CopyTextureToBuffer(encBad,
			webgpu.TextureCopy{Texture: tx},
			webgpu.BufferCopy{Buffer: bf, Layout: webgpu.TextureDataLayout{BytesPerRow: 0xffff_ff00, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		)
		d.ReleaseCommandEncoder(encBad)
		if st, ok := webgpu.StageOf(d.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("overflow stage = (%v, %v), want StageDevice (fault=%v)", st, ok, d.Fault())
		}
	})

	// Overflow case 2: Offset near MaxUint64 where Offset + rowBytes would wrap in naive uint64 arithmetic.
	t.Run("OffsetPlusRowBytesUint64WrapOverflow", func(t *testing.T) {
		d := openRequiredDevice(t)
		defer d.Close()
		tx := d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 8, Height: 1, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		bf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 256})
		defer d.ReleaseTexture(tx)
		defer d.ReleaseBuffer(bf)

		encBad := d.CreateCommandEncoder()
		d.CopyTextureToBuffer(encBad,
			webgpu.TextureCopy{Texture: tx},
			webgpu.BufferCopy{Buffer: bf, Layout: webgpu.TextureDataLayout{Offset: math.MaxUint64 - 3, BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 8, Height: 1, DepthOrArrayLayers: 1},
		)
		d.ReleaseCommandEncoder(encBad)
		if st, ok := webgpu.StageOf(d.Fault()); !ok || st != webgpu.StageDevice {
			t.Fatalf("uint64 wrap stage = (%v, %v), want StageDevice (fault=%v)", st, ok, d.Fault())
		}
	})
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

	// Wrap dev.rt on this test-owned device instance to count exact Metal encoder emissions.
	origRT := dev.rt
	rtCopy := *origRT
	var scissorCalls, vsBufCalls, fsTexCalls, fsSampCalls int
	rtCopy.traceMsgSend = func(sel uintptr) {
		switch sel {
		case origRT.selSetScissorRect:
			scissorCalls++
		case origRT.selSetVertexBufferOffAt:
			vsBufCalls++
		case origRT.selSetFragmentTextureAt:
			fsTexCalls++
		case origRT.selSetFragmentSamplerAt:
			fsSampCalls++
		}
	}
	dev.rt = &rtCopy
	t.Cleanup(func() { dev.rt = origRT })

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
	dev.SetScissorRect(rp, 0, 0, 2, 2)
	dev.SetScissorRect(rp, 0, 0, 4, 4)
	dev.SetScissorRect(rp, 0, 0, 4, 4)
	dev.SetBindGroup(rp, 0, bg0)
	dev.SetBindGroup(rp, 1, bg1)
	dev.SetVertexBuffer(rp, 0, vbuf, 0, 16)

	// Draw 1 (initial): binds ubuf, vbuf, m0, t1, samp, scissor(0,0,4,4).
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	if scissorCalls != 1 || vsBufCalls != 2 || fsTexCalls != 2 || fsSampCalls != 1 {
		t.Fatalf("after Draw 1 counts = (scissor=%d, vsBuf=%d, fsTex=%d, fsSamp=%d), want (1,2,2,1)",
			scissorCalls, vsBufCalls, fsTexCalls, fsSampCalls)
	}

	// Hop 1: pipeTexVBuf -> pipeQuadVBuf -> pipeTexVBuf. Unchanged slots across hops must emit 0 Metal calls.
	dev.SetPipeline(rp, pipeQuadVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	if scissorCalls != 1 || vsBufCalls != 2 || fsTexCalls != 2 || fsSampCalls != 1 {
		t.Fatalf("Hop 1 emitted redundant bindings: scissor=%d vsBuf=%d fsTex=%d fsSamp=%d",
			scissorCalls, vsBufCalls, fsTexCalls, fsSampCalls)
	}

	// Hop 2: vbuf -> no-vbuf -> vbuf; same vertex buffer must skip rebind.
	dev.SetPipeline(rp, pipeNoVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.Draw(rp, 6, 1, 0, 0)
	if vsBufCalls != 2 {
		t.Fatalf("Hop 2 emitted redundant vsBuf call: vsBuf=%d, want 2", vsBufCalls)
	}

	// Hop 3: bg0Ov overwrites fsTex[1] (+1 fsTexCall), then restoring bg0 + pipeTexVBuf must rebind fsTex[1] (+1 fsTexCall) without rebinding fsSamp[0] or ubuf.
	dev.SetPipeline(rp, pipeOv)
	dev.SetBindGroup(rp, 0, bg0Ov)
	dev.Draw(rp, 6, 1, 0, 0)
	if fsTexCalls != 3 {
		t.Fatalf("after pipeOv fsTexCalls = %d, want 3", fsTexCalls)
	}
	dev.SetPipeline(rp, pipeTexVBuf)
	dev.SetBindGroup(rp, 0, bg0)
	dev.Draw(rp, 6, 1, 0, 0)
	if fsTexCalls != 4 || fsSampCalls != 1 || vsBufCalls != 2 || scissorCalls != 1 {
		t.Fatalf("after Hop 3 counts = (scissor=%d, vsBuf=%d, fsTex=%d, fsSamp=%d), want (1,2,4,1)",
			scissorCalls, vsBufCalls, fsTexCalls, fsSampCalls)
	}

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

func TestMultiSlotInFlightOverlapAndRingWrap(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		t.Run(fmt.Sprintf("%dSlots", k), func(t *testing.T) {
			dev := openDeviceWithInFlight(t, k)
			defer dev.Close()

			var mu sync.Mutex
			seqGates := make(map[uint64]chan struct{})
			for s := uint64(1); s <= uint64(k+2); s++ {
				seqGates[s] = make(chan struct{})
			}
			setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
				if devID != dev.id {
					return
				}
				mu.Lock()
				gate := seqGates[seq]
				mu.Unlock()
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

			// Submitting K+1 must block until slot 1 completes, then proceed while slots 2..K stay in flight.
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
				// Completed slot 1's resources can be written/mapped immediately without waiting for slots 2..K.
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

			for s := uint64(2); s <= uint64(k+2); s++ {
				close(seqGates[s])
			}
			dev.WaitIdle()
			if got := dev.snapshot(); got.inFlight != 0 || got.completedSeq != uint64(k+1) {
				t.Fatalf("after drain: %+v", got)
			}

			// Multi-wrap ring reuse: run >= 3*K+2 submissions reusing the K resources across frames.
			totalWraps := 3*k + 2
			setCompletionGateForTest(t, nil)
			for step := range totalWraps {
				idx := step % k
				wantR := uint8(20 + (step*17)%220)
				_ = submitClearAndCopyToBuffer(t, dev, texs[idx], views[idx], bufs[idx], w, h, bpr,
					webgpu.Color{Red: float64(wantR) / 255.0, Green: 0.25, Blue: 0.5, Alpha: 1})
				// Verify shared buffer MapRead waits only the minimal required submission seq and reads exact pixels.
				var gotR uint8
				dev.MapRead(bufs[idx], 0, 4, func(data []byte, err error) {
					if err != nil {
						t.Fatalf("wrap step %d MapRead failed: %v", step, err)
					}
					gotR = data[0]
				})
				if d := int(gotR) - int(wantR); d < -1 || d > 1 {
					t.Fatalf("wrap step %d pixel R = %d, want ~%d", step, gotR, wantR)
				}
			}
		})
	}
}

func TestSharedResourceWriteWaitsOnDelayedSubmissionGate(t *testing.T) {
	dev := openDeviceWithInFlight(t, 3)
	defer dev.Close()

	gate1 := make(chan struct{})
	arrived1 := make(chan struct{}, 1)
	setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
		if devID != dev.id || seq != 1 {
			return
		}
		select {
		case arrived1 <- struct{}{}:
		default:
		}
		select {
		case <-gate1:
		case <-abort:
		}
	})

	const w, h, bpr = 4, 4, 256
	sharedTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	sharedView := dev.CreateTextureView(sharedTex)
	sharedBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  h * bpr,
	})
	defer dev.ReleaseTextureView(sharedView)
	defer dev.ReleaseTexture(sharedTex)
	defer dev.ReleaseBuffer(sharedBuf)

	// Submission 1 clears to red and copies into sharedBuf while completion gate1 holds seq 1.
	seq1 := submitClearAndCopyToBuffer(t, dev, sharedTex, sharedView, sharedBuf, w, h, bpr, webgpu.Color{Red: 1, Alpha: 1})
	if seq1 != 1 {
		t.Fatalf("seq1 = %d, want 1", seq1)
	}
	<-arrived1

	// Attempting WriteBuffer / WriteTexture on resources touched by seq1 must wait until seq1 completes.
	writeDone := make(chan struct{})
	go func() {
		dev.WriteBuffer(sharedBuf, 0, []byte{9, 8, 7, 6})
		close(writeDone)
	}()

	select {
	case <-writeDone:
		close(gate1)
		t.Fatal("WriteBuffer proceeded before delayed seq 1 completed")
	case <-time.After(20 * time.Millisecond):
	}

	// Unblock seq 1: WriteBuffer completes cleanly with zero GPU overwrite corruption.
	close(gate1)
	select {
	case <-writeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("WriteBuffer hung after gate1 opened")
	}

	// Also verify WriteTexture on sharedTex after a delayed seq 2 clears to green, without corrupting pixels.
	gate2 := make(chan struct{})
	setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
		if devID != dev.id || seq != 2 {
			return
		}
		select {
		case <-gate2:
		case <-abort:
		}
	})
	_ = submitClearAndCopyToBuffer(t, dev, sharedTex, sharedView, sharedBuf, w, h, bpr, webgpu.Color{Green: 1, Alpha: 1})
	texWriteDone := make(chan struct{})
	pattern := make([]byte, w*h*4)
	for i := 0; i < len(pattern); i += 4 {
		pattern[i], pattern[i+1], pattern[i+2], pattern[i+3] = 42, 84, 126, 255
	}
	go func() {
		dev.WriteTexture(webgpu.TextureCopy{Texture: sharedTex}, pattern,
			webgpu.TextureDataLayout{BytesPerRow: w * 4, RowsPerImage: h},
			webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
		close(texWriteDone)
	}()
	select {
	case <-texWriteDone:
		close(gate2)
		t.Fatal("WriteTexture proceeded before delayed seq 2 completed")
	case <-time.After(20 * time.Millisecond):
	}
	close(gate2)
	<-texWriteDone

	got := readBackRGBA(t, dev, sharedTex, w, h)
	if got[0] != 42 || got[1] != 84 || got[2] != 126 || got[3] != 255 {
		t.Fatalf("sharedTex pixel after WriteTexture = %v, want [42 84 126 255]", got[:4])
	}
}

func TestWaitStepsTargetMinimalSeqWithoutWaitIdle(t *testing.T) {
	dev := openDeviceWithInFlight(t, 3)
	defer dev.Close()

	gate2 := make(chan struct{})
	setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
		if devID != dev.id || seq != 2 {
			return
		}
		select {
		case <-gate2:
		case <-abort:
		}
	})

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := dev.CreateTextureView(tex)
	buf1 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
	buf2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
	defer dev.ReleaseTextureView(view)
	defer dev.ReleaseTexture(tex)
	defer dev.ReleaseBuffer(buf1)
	defer dev.ReleaseBuffer(buf2)

	seq1 := submitClearAndCopyToBuffer(t, dev, tex, view, buf1, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
	waitUntilDoneOrFatal(t, "seq1 completion", func() bool { return dev.CompletedSeq() >= seq1 })

	seq2 := submitClearAndCopyToBuffer(t, dev, tex, view, buf2, 4, 4, 256, webgpu.Color{Blue: 1, Alpha: 1})
	if seq2 != 2 {
		close(gate2)
		t.Fatalf("seq2 = %d, want 2", seq2)
	}

	// buf1 (touched by seq1) can MapRead & WriteBuffer immediately while seq2 is still blocked in gate2.
	var got1 []byte
	dev.MapRead(buf1, 0, 4, func(data []byte, err error) {
		if err != nil {
			close(gate2)
			t.Fatalf("MapRead(buf1) while seq2 in flight failed: %v", err)
		}
		got1 = append([]byte(nil), data...)
	})
	if !bytes.Equal(got1, []byte{255, 0, 0, 255}) {
		close(gate2)
		t.Fatalf("buf1 pixel = %v, want [255 0 0 255]", got1)
	}

	// Unrelated fresh buffer also writes/maps without stalling on seq2.
	bufOther := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 16})
	defer dev.ReleaseBuffer(bufOther)
	dev.WriteBuffer(bufOther, 0, []byte{5, 6, 7, 8})
	dev.MapRead(bufOther, 0, 4, func(data []byte, err error) {
		if err != nil || !bytes.Equal(data, []byte{5, 6, 7, 8}) {
			close(gate2)
			t.Fatalf("bufOther MapRead = (%v, %v)", data, err)
		}
	})

	// Touching buf2 MUST block until gate2 releases seq2, proving exact minimal-seq waiting.
	map2Done := make(chan []byte, 1)
	go func() {
		dev.MapRead(buf2, 0, 4, func(data []byte, err error) {
			if err != nil {
				t.Errorf("MapRead(buf2): %v", err)
				return
			}
			map2Done <- append([]byte(nil), data...)
		})
	}()
	select {
	case <-map2Done:
		close(gate2)
		t.Fatal("MapRead(buf2) completed before seq2")
	case <-time.After(15 * time.Millisecond):
	}
	close(gate2)
	select {
	case got2 := <-map2Done:
		if !bytes.Equal(got2, []byte{0, 0, 255, 255}) {
			t.Fatalf("buf2 pixel = %v, want [0 0 255 255]", got2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MapRead(buf2) timed out after gate2 release")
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
		if snap.inFlight == 0 && snap.deferred == 0 && dev.CompletedSeq() == 3 {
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

	gate1 := make(chan struct{})
	gateRest := make(chan struct{})
	arrived1 := make(chan struct{}, 1)
	setSplitSeqGateForTest(t, dev, gate1, arrived1, gateRest)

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

	<-arrived1

	// While Metal completions for seq 1 (gate1) and seq 2..4 (gateRest) remain blocked,
	// drive out-of-order completion 4 -> 3 -> 2 directly via handleCompletion; prefix invariant
	// requires completedSeq == 0 and deferred retained.
	for _, s := range []uint64{4, 3, 2} {
		dev.handleCompletion(dev.Epoch(), s, mtlCommandBufferStatusCompleted, 0, "")
		waitUntilDoneOrFatal(t, fmt.Sprintf("slot %d marked done", s), func() bool {
			dev.inFlight.mu.Lock()
			slot := dev.inFlight.findLocked(s)
			done := slot != nil && slot.done
			dev.inFlight.mu.Unlock()
			return done
		})
	}

	snap := dev.snapshot()
	if dev.CompletedSeq() != 0 || snap.deferred == 0 || snap.inFlight != 4 {
		close(gate1)
		close(gateRest)
		t.Fatalf("reverse completion broke prefix invariant: %+v", snap)
	}

	// Unblock seq 1 and seq 2..4: completedSeq advances contiguously to 4, deferred releases to 0,
	// and real Metal callbacks for 2..4 arriving later remain strictly idempotent.
	close(gate1)
	close(gateRest)
	dev.WaitIdle()
	snap = dev.snapshot()
	if dev.CompletedSeq() != 4 || snap.deferred != 0 || snap.inFlight != 0 {
		t.Fatalf("after slot 1 completion: %+v", snap)
	}

	// Replay duplicate, unknown, stale-epoch, and nil-block callbacks: must be strict no-ops.
	onCmdBufCompleted(nil, 0)
	dev.handleCompletion(dev.Epoch()-1, 1, mtlCommandBufferStatusCompleted, 0, "")
	dev.handleCompletion(dev.Epoch(), 1, mtlCommandBufferStatusCompleted, 0, "")
	dev.handleCompletion(dev.Epoch(), 999, mtlCommandBufferStatusError, 1, "late unknown")
	if dev.Fault() != nil || dev.CompletedSeq() != 4 {
		t.Fatalf("stale/duplicate completion corrupted device: fault=%v completed=%d", dev.Fault(), dev.CompletedSeq())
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

func TestMultiSlotFaultsAndDroppedCompletion(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int64
		desc string
	}{
		{name: "AccessRevokedPromotionPreservesIncompleteSlots", code: int64(mtlCommandBufferErrorAccessRevoked), desc: "gpu access revoked"},
		{name: "DeviceRemovedPromotionPreservesIncompleteSlots", code: int64(mtlCommandBufferErrorDeviceRemoved), desc: "gpu removed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := openDeviceWithInFlight(t, 3)
			defer dev.Close()

			gate1 := make(chan struct{})
			gateRest := make(chan struct{})
			arrived1 := make(chan struct{}, 1)
			setSplitSeqGateForTest(t, dev, gate1, arrived1, gateRest)

			tex := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
				Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := dev.CreateTextureView(tex)
			buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})

			submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
			submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})
			dev.ReleaseBuffer(buf)
			dev.ReleaseTextureView(view)
			dev.ReleaseTexture(tex)

			<-arrived1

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
						runtime.Gosched()
					}
				}
			})

			// Slot 2 fails with a permanent device-loss code while real Metal callbacks for slot 1 (gate1) and slot 2 (gateRest) remain blocked.
			dev.handleCompletion(dev.Epoch(), 2, mtlCommandBufferStatusError, tc.code, tc.desc)
			waitUntilDoneOrFatal(t, "immediate StageDeviceLost promotion", func() bool {
				return dev.DeviceLost() && dev.Fault() != nil
			})
			close(stopPoll)
			pollWG.Wait()

			if lostWithoutFault.Load() {
				close(gate1)
				close(gateRest)
				t.Fatal("observed DeviceLost()==true while Fault()==nil")
			}
			if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDeviceLost {
				close(gate1)
				close(gateRest)
				t.Fatalf("fault stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, dev.Fault())
			}

			// WaitIdle (drainInFlight(false)) must return promptly without discarding incomplete slot 1.
			waitDone := make(chan struct{})
			go func() {
				dev.WaitIdle()
				close(waitDone)
			}()
			select {
			case <-waitDone:
			case <-time.After(2 * time.Second):
				close(gate1)
				close(gateRest)
				t.Fatalf("WaitIdle hung after error code %d while slot 1 blocked", tc.code)
			}
			if snapMid := dev.snapshot(); snapMid.inFlight == 0 {
				close(gate1)
				close(gateRest)
				t.Fatalf("drainInFlight(false) dropped incomplete in-flight slots: %+v", snapMid)
			}

			// Now unblock slot 1 and slot 2 gates: slot 1 + already-reported slot 2 both retire cleanly and drain deferred releases.
			close(gate1)
			close(gateRest)
			waitUntilDoneOrFatal(t, "deferred release after slot 1 finishes", func() bool {
				s := dev.snapshot()
				return s.inFlight == 0 && s.deferred == 0 && dev.CompletedSeq() == 2
			})
		})
	}

	t.Run("DeviceRemovedCloseWithUnfinishedSlotClearsAll", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)

		neverFinish := make(chan struct{})
		defer close(neverFinish)
		gateRest := make(chan struct{})
		defer close(gateRest)
		arrived1 := make(chan struct{}, 1)
		setSplitSeqGateForTest(t, dev, neverFinish, arrived1, gateRest)

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Blue: 1, Alpha: 1})
		dev.ReleaseBuffer(buf)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)

		<-arrived1
		dev.handleCompletion(dev.Epoch(), 2, mtlCommandBufferStatusError, int64(mtlCommandBufferErrorDeviceRemoved), "gpu removed")
		waitUntilDoneOrFatal(t, "DeviceLost latched", dev.DeviceLost)

		closedCh := make(chan struct{})
		go func() {
			dev.Close()
			close(closedCh)
		}()
		select {
		case <-closedCh:
		case <-time.After(3 * time.Second):
			t.Fatal("Close hung after DeviceRemoved with unfinished slot 1")
		}
		if s := dev.snapshot(); !s.closed || !s.closedFlag || s.inFlight != 0 || s.deferred != 0 || s.liveHandles != 0 {
			t.Fatalf("resource leak after Close: %+v", s)
		}
	})

	t.Run("NonDeviceRemovedErrorStrictFIFO_PendingHeadBlocksReport", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		gate1 := make(chan struct{})
		gateRest := make(chan struct{})
		arrived1 := make(chan struct{}, 1)
		setSplitSeqGateForTest(t, dev, gate1, arrived1, gateRest)

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})
		dev.ReleaseBuffer(buf)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)

		<-arrived1

		// Ordinary non-DeviceRemoved command buffer error (internal code 2) on seq 2 while seq 1 and seq 2 real callbacks are held.
		dev.handleCompletion(dev.Epoch(), 2, mtlCommandBufferStatusError, 2, "internal error")
		waitUntilDoneOrFatal(t, "slot 2 marked done", func() bool {
			dev.inFlight.mu.Lock()
			slot := dev.inFlight.findLocked(2)
			done := slot != nil && slot.done
			dev.inFlight.mu.Unlock()
			return done
		})

		if dev.Fault() != nil || dev.DeviceLost() || dev.CompletedSeq() != 0 {
			close(gate1)
			close(gateRest)
			t.Fatalf("ordinary error jumped ahead of seq 1: fault=%v lost=%v completed=%d",
				dev.Fault(), dev.DeviceLost(), dev.CompletedSeq())
		}

		// Releasing seq 1 and seq 2 gates advances completedSeq cleanly to 2, flushes deferred objects, and reports StageDevice (!DeviceLost).
		close(gate1)
		close(gateRest)
		dev.WaitIdle()
		snap := dev.snapshot()
		if dev.CompletedSeq() != 2 || snap.deferred != 0 || snap.inFlight != 0 {
			t.Fatalf("after releasing seq 1: %+v", snap)
		}
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice || dev.DeviceLost() {
			t.Fatalf("final fault = %v (stage=%v ok=%v) lost=%v, want StageDevice and lost=false",
				dev.Fault(), st, ok, dev.DeviceLost())
		}
	})

	t.Run("NonDeviceRemovedErrorStrictFIFO_HeadMapReadSucceedsBeforeTailFault", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		gate2 := make(chan struct{})
		arrived2 := make(chan struct{}, 1)
		setCompletionGateForTest(t, func(devID, _, seq uint64, abort <-chan struct{}) {
			if devID != dev.id || seq != 2 {
				return
			}
			select {
			case arrived2 <- struct{}{}:
			default:
			}
			select {
			case <-gate2:
			case <-abort:
			}
		})

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf1 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
		buf2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)
		defer dev.ReleaseBuffer(buf1)
		defer dev.ReleaseBuffer(buf2)

		submitClearAndCopyToBuffer(t, dev, tex, view, buf1, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		dev.injectNextCmdBufferError(2) // MTLCommandBufferErrorInternal
		submitClearAndCopyToBuffer(t, dev, tex, view, buf2, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})

		<-arrived2
		waitUntilDoneOrFatal(t, "healthy seq 1 completion", func() bool { return dev.CompletedSeq() >= 1 })

		// While seq 2 is still gated with an ordinary error, buf1 MapRead MUST succeed 100% with exact pixels.
		var gotPx []byte
		dev.MapRead(buf1, 0, 4, func(data []byte, err error) {
			if err != nil {
				close(gate2)
				t.Fatalf("MapRead(buf1) unexpectedly failed before seq 2 retired: %v", err)
			}
			gotPx = append([]byte(nil), data...)
		})
		if !bytes.Equal(gotPx, []byte{255, 0, 0, 255}) || dev.Fault() != nil || dev.DeviceLost() {
			close(gate2)
			t.Fatalf("unexpected mid state: px=%v fault=%v lost=%v", gotPx, dev.Fault(), dev.DeviceLost())
		}

		// Now let seq 2 retire: StageDevice fault must appear with !DeviceLost, and faulted MapRead calls done once.
		close(gate2)
		dev.WaitIdle()
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDevice || dev.DeviceLost() {
			t.Fatalf("after seq 2 fault=%v (stage=%v) lost=%v, want StageDevice and lost=false", dev.Fault(), st, dev.DeviceLost())
		}
		var errCalls int
		dev.MapRead(buf2, 0, 4, func(_ []byte, mapErr error) {
			errCalls++
			if mapErr == nil {
				t.Error("expected MapRead error on faulted device")
			}
		})
		if errCalls != 1 {
			t.Fatalf("faulted MapRead called done %d times, want 1", errCalls)
		}
	})

	t.Run("DroppedCompletionNeverHangsWaitIdleOrClose", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})

		dev.injectDropNextCompletion()
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		dev.ReleaseBuffer(buf)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)

		snapBefore := dev.snapshot()
		if snapBefore.inFlight != 1 || snapBefore.deferred == 0 {
			t.Fatalf("expected pending dropped slot and deferred resources, got %+v", snapBefore)
		}

		// LoseDevice must unblock WaitIdle promptly, and Close must clear all dropped slots/deferred handles cleanly.
		dev.LoseDevice()
		done := make(chan struct{})
		go func() {
			dev.WaitIdle()
			dev.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("WaitIdle/Close hung after dropped completion + LoseDevice")
		}

		snapAfter := dev.snapshot()
		if snapAfter.deferred != 0 || snapAfter.liveHandles != 0 || !snapAfter.closed || !snapAfter.closedFlag || snapAfter.inFlight != 0 {
			t.Fatalf("resource balance after Close with dropped completion: %+v", snapAfter)
		}
	})

	t.Run("CloseUnblocksWaitingRingSubmit", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 2)

		gate := make(chan struct{})
		defer close(gate)
		setCompletionGateForTest(t, func(devID, _, _ uint64, abort <-chan struct{}) {
			if devID != dev.id {
				return
			}
			select {
			case <-gate:
			case <-abort:
			}
		})

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})

		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})

		// Prepare cb3 explicitly so the blocked Submit waits directly in dev.Submit(cb3).
		enc3 := dev.CreateCommandEncoder()
		rp3 := dev.BeginRenderPass(enc3, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Blue: 1, Alpha: 1},
			},
		})
		dev.EndRenderPass(rp3)
		cb3 := dev.Finish(enc3)
		dev.ReleaseCommandEncoder(enc3)

		submitDone := make(chan struct{})
		go func() {
			dev.Submit(cb3)
			close(submitDone)
		}()

		select {
		case <-submitDone:
			t.Fatal("Submit(cb3) did not block while K=2 slots were full")
		case <-time.After(15 * time.Millisecond):
		}

		dev.Close()
		if !dev.Closed() {
			t.Fatal("dev.Closed() must be true immediately after Close")
		}
		select {
		case <-dev.Wakeup():
		case <-time.After(2 * time.Second):
			t.Fatal("Close did not signal Wakeup")
		}
		select {
		case <-submitDone:
		case <-time.After(3 * time.Second):
			t.Fatal("blocked Submit(cb3) hung after Close()")
		}

		dev.ReleaseCommandBuffer(cb3)
		dev.ReleaseBuffer(buf)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
		if s := dev.snapshot(); !s.closed || s.inFlight != 0 || s.deferred != 0 || s.liveHandles != 0 {
			t.Fatalf("leaked resources after Close while Submit waiting: %+v", s)
		}
	})
}

func runDeviceHighResLifetime(t *testing.T, k, w, h int, intermittent bool) {
	t.Helper()
	const totalFrames = 18
	const bprPad = 256
	bpr := uint32((w*4 + bprPad - 1) &^ (bprPad - 1))
	dev := openDeviceWithInFlight(t, k)

	// Dedicated per-slot render targets and staging buffers allow true multi-slot overlap.
	texs := make([]webgpu.Texture, k)
	views := make([]webgpu.TextureView, k)
	bufs := make([]webgpu.Buffer, k)
	for i := range k {
		texs[i] = dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		views[i] = dev.CreateTextureView(texs[i])
		bufs[i] = dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  uint64(h) * uint64(bpr),
		})
	}

	var peakInFlight int
	for frame := 1; frame <= totalFrames; frame++ {
		slot := (frame - 1) % k
		wantR := uint8(30 + (frame*13)%200)
		_ = submitClearAndCopyToBuffer(t, dev, texs[slot], views[slot], bufs[slot], uint32(w), uint32(h), bpr,
			webgpu.Color{Red: float64(wantR) / 255.0, Green: 0.4, Blue: 0.8, Alpha: 1})
		if cur := dev.snapshot().inFlight; cur > peakInFlight {
			peakInFlight = cur
		}

		if intermittent && frame%k == 0 {
			// Pause with no next logical frame and verify GPU callbacks advance completedSeq independently.
			waitUntilDoneOrFatal(t, fmt.Sprintf("intermittent frame %d completion", frame), func() bool {
				return dev.CompletedSeq() >= uint64(frame)
			})
			dev.MapRead(bufs[slot], 0, uint64(bpr), func(data []byte, err error) {
				if err != nil {
					t.Fatalf("frame %d MapRead failed: %v", frame, err)
				}
				if d := int(data[0]) - int(wantR); d < -1 || d > 1 || data[3] != 255 {
					t.Fatalf("frame %d pixel[0..3] = %v, want R~%d", frame, data[:4], wantR)
				}
			})
		}
	}

	// After stopping submissions, wait via Wakeup alone (no WaitIdle, no next frame) to confirm independent drain.
	deadline := time.After(3 * time.Second)
	for dev.CompletedSeq() < uint64(totalFrames) || dev.snapshot().inFlight != 0 {
		select {
		case <-dev.Wakeup():
		case <-deadline:
			t.Fatalf("timed out waiting for no-next-frame drain: %+v", dev.snapshot())
		}
	}

	// Validate the final frame buffer output after drain.
	lastSlot := (totalFrames - 1) % k
	wantLastR := uint8(30 + (totalFrames*13)%200)
	dev.MapRead(bufs[lastSlot], 0, uint64(bpr), func(data []byte, err error) {
		if err != nil {
			t.Fatalf("final MapRead failed: %v", err)
		}
		if d := int(data[0]) - int(wantLastR); d < -1 || d > 1 || data[3] != 255 {
			t.Fatalf("final pixel[0..3] = %v, want R~%d", data[:4], wantLastR)
		}
	})

	for i := range k {
		dev.ReleaseBuffer(bufs[i])
		dev.ReleaseTextureView(views[i])
		dev.ReleaseTexture(texs[i])
	}
	dev.WaitIdle()
	if s := dev.snapshot(); s.inFlight != 0 || s.deferred != 0 || s.liveHandles != 0 || s.completedSeq != uint64(totalFrames) {
		t.Fatalf("pre-Close leak: %+v", s)
	}
	dev.Close()
	if s := dev.snapshot(); !s.closed || !s.closedFlag || s.inFlight != 0 || s.deferred != 0 || s.liveHandles != 0 || s.leakedOnClose != 0 {
		t.Fatalf("post-Close leak: %+v", s)
	}
	t.Logf("device K=%d %dx%d intermittent=%v: frames=%d peakInFlight=%d completedSeq=%d liveHandles=0",
		k, w, h, intermittent, totalFrames, peakInFlight, totalFrames)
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

func TestWaitSeqHealthyAcquireFaultChecksAndWriteBufferRemapValidation(t *testing.T) {
	t.Run("CompletedFastPathStillRejectsFaultAndLostWithoutCorruptingData", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)
		defer dev.ReleaseBuffer(buf)

		// Healthy seq 1 writes identifiable red pixels into buf/tex.
		seq1 := submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		waitUntilDoneOrFatal(t, "seq1 completion", func() bool { return dev.CompletedSeq() >= seq1 })

		// Submit a separate failing seq 2 so CompletedSeq (2) >= buf.lastSubmitSeq (1) AND Fault != nil.
		bufOther := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})
		defer dev.ReleaseBuffer(bufOther)
		dev.injectNextCmdBufferError(2)
		_ = submitClearAndCopyToBuffer(t, dev, tex, view, bufOther, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})
		dev.WaitIdle()
		if dev.CompletedSeq() < 2 || dev.Fault() == nil {
			t.Fatalf("precondition failed: completed=%d fault=%v", dev.CompletedSeq(), dev.Fault())
		}

		// Even though seq1 <= CompletedSeq(), MapRead must return the fault error rather than nil.
		var gotErr error
		var gotBytes []byte
		dev.MapRead(buf, 0, 4, func(data []byte, err error) {
			gotErr = err
			gotBytes = data
		})
		if gotErr == nil || gotBytes != nil {
			t.Fatalf("MapRead on faulted device with completed seq returned (%v, %v), want error", gotBytes, gotErr)
		}

		// Direct acquire-order white-box verification of waitSeqHealthyLocked on completed fast-path & closed/faulted transitions.
		dev.mu.Lock()
		waited, err := dev.waitSeqHealthyLocked(seq1, "metal: MapRead on closed device")
		dev.mu.Unlock()
		if waited || err == nil {
			t.Fatalf("waitSeqHealthyLocked(completed, faulted) = (%v, %v), want (false, fault)", waited, err)
		}

		// WriteBuffer/WriteTexture on faulted state must abort before mutating buffer contents.
		dev.mu.Lock()
		resBuf, ok := lookup[*bufferRes](dev, uint64(buf), "test")
		var beforeBytes [4]byte
		if ok && resBuf.contents != nil {
			copy(beforeBytes[:], unsafe.Slice((*byte)(resBuf.contents), 4))
		}
		dev.mu.Unlock()
		dev.WriteBuffer(buf, 0, []byte{1, 2, 3, 4})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, make([]byte, 4*4*4),
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		dev.mu.Lock()
		resBuf2, ok2 := lookup[*bufferRes](dev, uint64(buf), "test")
		if ok2 && resBuf2.contents != nil {
			if after := unsafe.Slice((*byte)(resBuf2.contents), 4); !bytes.Equal(beforeBytes[:], after) {
				dev.mu.Unlock()
				t.Fatalf("WriteBuffer modified contents while faulted: %v -> %v", beforeBytes, after)
			}
		}
		dev.mu.Unlock()

		// Verify completed fast path on an explicit LoseDevice() device rejects operations
		// with StageDeviceLost without mutating buffer contents.
		devLost := openDeviceWithInFlight(t, 3)
		defer devLost.Close()

		texLost := devLost.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		viewLost := devLost.CreateTextureView(texLost)
		bufLost := devLost.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		defer devLost.ReleaseTextureView(viewLost)
		defer devLost.ReleaseTexture(texLost)
		defer devLost.ReleaseBuffer(bufLost)

		seqLost := submitClearAndCopyToBuffer(t, devLost, texLost, viewLost, bufLost, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		waitUntilDoneOrFatal(t, "seqLost completion", func() bool { return devLost.CompletedSeq() >= seqLost })

		devLost.mu.Lock()
		resLostBefore, okLostBefore := lookup[*bufferRes](devLost, uint64(bufLost), "test")
		var beforeLostBytes [4]byte
		if okLostBefore && resLostBefore.contents != nil {
			copy(beforeLostBytes[:], unsafe.Slice((*byte)(resLostBefore.contents), 4))
		}
		devLost.mu.Unlock()

		devLost.LoseDevice()

		var lostMapErr error
		var lostMapBytes []byte
		devLost.MapRead(bufLost, 0, 4, func(data []byte, err error) {
			lostMapBytes = data
			lostMapErr = err
		})
		if st, ok := webgpu.StageOf(lostMapErr); !ok || st != webgpu.StageDeviceLost || lostMapBytes != nil {
			t.Fatalf("MapRead on lost device with completed seq = (%v, %v, stage=%v/%v), want (nil, StageDeviceLost)", lostMapBytes, lostMapErr, st, ok)
		}

		devLost.mu.Lock()
		waitedLost, waitLostErr := devLost.waitSeqHealthyLocked(seqLost, "metal: MapRead on closed device")
		devLost.mu.Unlock()
		if st, ok := webgpu.StageOf(waitLostErr); waitedLost || !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("waitSeqHealthyLocked(completed, lost) = (%v, %v, stage=%v/%v), want (false, StageDeviceLost)", waitedLost, waitLostErr, st, ok)
		}

		devLost.WriteBuffer(bufLost, 0, []byte{5, 6, 7, 8})
		devLost.mu.Lock()
		resLostAfter, okLostAfter := lookup[*bufferRes](devLost, uint64(bufLost), "test")
		if okLostAfter && resLostAfter.contents != nil {
			if after := unsafe.Slice((*byte)(resLostAfter.contents), 4); !bytes.Equal(beforeLostBytes[:], after) {
				devLost.mu.Unlock()
				t.Fatalf("WriteBuffer modified contents after LoseDevice: %v -> %v", beforeLostBytes, after)
			}
		}
		devLost.mu.Unlock()
	})

	t.Run("WriteBufferWakeupMappedBufferCallsFailValidation", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		defer dev.Close()

		gate1 := make(chan struct{})
		arrived1 := make(chan struct{}, 1)
		setSplitSeqGateForTest(t, dev, gate1, arrived1, nil)

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		defer dev.ReleaseTextureView(view)
		defer dev.ReleaseTexture(tex)
		defer dev.ReleaseBuffer(buf)

		_ = submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		<-arrived1

		var gate1Once sync.Once
		releaseGate1 := func() { gate1Once.Do(func() { close(gate1) }) }
		defer releaseGate1()

		started := make(chan struct{})
		writeDone := make(chan struct{})
		go func() {
			close(started)
			dev.WriteBuffer(buf, 0, []byte{9, 9, 9, 9})
			close(writeDone)
		}()
		<-started

		// Deterministically wait until WriteBuffer has passed entry validation, released d.mu,
		// and is blocked inside waitForSeq's cond.Wait before mutating res.mappedCount.
		waitUntilDoneOrFatal(t, "WriteBuffer blocked in waitForSeq", func() bool {
			return goroutineStackMatchesAll(
				[]byte("(*Device).WriteBuffer("),
				[]byte("(*Device).waitForSeq("),
				[]byte("sync.(*Cond).Wait("),
			)
		})

		dev.mu.Lock()
		res := dev.handles[uint64(buf)].(*bufferRes)
		var beforeBytes [4]byte
		if res.contents != nil {
			copy(beforeBytes[:], unsafe.Slice((*byte)(res.contents), 4))
		}
		res.mappedCount = 1
		dev.mu.Unlock()
		defer func() {
			dev.mu.Lock()
			if r, ok := dev.handles[uint64(buf)].(*bufferRes); ok {
				r.mappedCount = 0
			}
			dev.mu.Unlock()
		}()

		select {
		case <-writeDone:
			t.Fatal("WriteBuffer returned before gate1 opened")
		default:
		}
		if err := dev.Fault(); err != nil {
			t.Fatalf("unexpected early fault before wakeup: %v", err)
		}

		releaseGate1()
		select {
		case <-writeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("WriteBuffer hung after gate1 opened")
		}

		if err := dev.Fault(); err == nil {
			t.Fatal("expected Fault via failValidation when buffer became mapped after WriteBuffer wait")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
			t.Fatalf("unexpected fault stage = (%v, %v), err=%v", st, ok, err)
		}

		dev.mu.Lock()
		var afterBytes [4]byte
		if res := dev.handles[uint64(buf)].(*bufferRes); res.contents != nil {
			copy(afterBytes[:], unsafe.Slice((*byte)(res.contents), 4))
		}
		dev.mu.Unlock()
		wantGPUBytes := [4]byte{255, 0, 0, 255}
		if bytes.Equal(afterBytes[:], []byte{9, 9, 9, 9}) || (!bytes.Equal(afterBytes[:], beforeBytes[:]) && !bytes.Equal(afterBytes[:], wantGPUBytes[:])) {
			t.Fatalf("WriteBuffer overwrote mapped buffer contents after wakeup: before=%v after=%v", beforeBytes, afterBytes)
		}
	})

	t.Run("WaitSeqHealthyRejectsCloseTransitionAfterSeqAdvance", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		seq1 := submitClearAndCopyToBuffer(t, dev, tex, view, buf, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		dev.WaitIdle()
		dev.Close()

		var gotErr error
		dev.MapRead(buf, 0, 4, func(_ []byte, err error) { gotErr = err })
		if gotErr == nil {
			t.Fatal("expected closed error on MapRead after Close")
		}
		dev.mu.Lock()
		waited, wErr := dev.waitSeqHealthyLocked(seq1, "metal: MapRead on closed device")
		dev.mu.Unlock()
		if waited || wErr == nil {
			t.Fatalf("waitSeqHealthyLocked after Close = (%v, %v), want (false, non-nil err)", waited, wErr)
		}
		if st, ok := webgpu.StageOf(wErr); !ok || st != webgpu.StageDevice {
			t.Fatalf("waitSeqHealthyLocked after Close stage = (%v, %v), err=%v", st, ok, wErr)
		}
		dev.ReleaseBuffer(buf)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex)
	})
}

func TestCloseLifecycleAwaitingReadsRaceSafety(t *testing.T) {
	t.Run("MapReadExitsBeforeGPUDrains", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)

		gate2 := make(chan struct{})
		var gate2Once sync.Once
		releaseGate2 := func() { gate2Once.Do(func() { close(gate2) }) }
		defer releaseGate2()
		arrived2 := make(chan struct{}, 1)
		setCompletionGateForTest(t, func(devID, _, seq uint64, _ <-chan struct{}) {
			if devID != dev.id || seq != 2 {
				return
			}
			select {
			case arrived2 <- struct{}{}:
			default:
			}
			<-gate2
		})

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf1 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
		buf2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination, Size: 4 * 256})

		seq1 := submitClearAndCopyToBuffer(t, dev, tex, view, buf1, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		waitUntilDoneOrFatal(t, "seq1 completion", func() bool { return dev.CompletedSeq() >= seq1 })

		_ = submitClearAndCopyToBuffer(t, dev, tex, view, buf2, 4, 4, 256, webgpu.Color{Green: 1, Alpha: 1})
		<-arrived2

		enteredRead := make(chan struct{})
		releaseRead := make(chan struct{})
		readDone := make(chan error, 1)
		go func() {
			var readErr error
			dev.MapRead(buf1, 0, 4, func(_ []byte, err error) {
				close(enteredRead)
				<-releaseRead
				readErr = err
			})
			readDone <- readErr
		}()
		<-enteredRead

		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		waitUntilDoneOrFatal(t, "Close entered deviceClosingDraining", func() bool {
			return dev.closeStateValue() == deviceClosingDraining
		})

		// Let MapRead exit while GPU completion for seq 2 is still blocked in gate2.
		close(releaseRead)
		if err := <-readDone; err != nil {
			t.Fatalf("MapRead err = %v", err)
		}

		// Close must NOT have released queue/device or called finishCloseLocked yet.
		select {
		case <-closeDone:
			t.Fatal("Close finished prematurely before GPU & handlers drained")
		default:
		}
		dev.mu.Lock()
		csMid, qMid, dMid := dev.closeStateValue(), dev.queue, dev.device
		dev.mu.Unlock()
		if csMid != deviceClosingDraining || qMid == 0 || dMid == 0 {
			t.Fatalf("premature teardown while GPU draining: state=%v queue=%#x dev=%#x", csMid, qMid, dMid)
		}

		// Now allow seq 2 to drain: Close completes cleanly exactly once with zero leaks.
		releaseGate2()
		select {
		case <-closeDone:
		case <-time.After(3 * time.Second):
			t.Fatal("Close hung after releasing gate2")
		}
		dev.mu.Lock()
		csEnd, qEnd, dEnd := dev.closeStateValue(), dev.queue, dev.device
		dev.mu.Unlock()
		if s := dev.snapshot(); csEnd != deviceClosed || qEnd != 0 || dEnd != 0 || s.liveHandles != 0 || s.deferred != 0 || s.inFlight != 0 {
			t.Fatalf("unexpected post-Close state: closeState=%v queue=%#x dev=%#x snap=%+v", csEnd, qEnd, dEnd, s)
		}
	})

	t.Run("GPUDrainsBeforeMapReadExits", func(t *testing.T) {
		dev := openDeviceWithInFlight(t, 3)

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(tex)
		buf1 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})
		buf2 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 4 * 256})

		_ = submitClearAndCopyToBuffer(t, dev, tex, view, buf1, 4, 4, 256, webgpu.Color{Red: 1, Alpha: 1})
		seq2 := submitClearAndCopyToBuffer(t, dev, tex, view, buf2, 4, 4, 256, webgpu.Color{Blue: 1, Alpha: 1})
		waitUntilDoneOrFatal(t, "seq1+seq2 completion", func() bool { return dev.CompletedSeq() >= seq2 })

		entered1, release1, done1 := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		entered2, release2, done2 := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			var err1 error
			dev.MapRead(buf1, 0, 4, func(_ []byte, err error) {
				close(entered1)
				<-release1
				err1 = err
			})
			done1 <- err1
		}()
		go func() {
			var err2 error
			dev.MapRead(buf2, 0, 4, func(_ []byte, err error) {
				close(entered2)
				<-release2
				err2 = err
			})
			done2 <- err2
		}()
		<-entered1
		<-entered2

		// With no blocked GPU work, Close drains GPU and transitions to deviceClosingAwaitingReads.
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(3 * time.Second):
			close(release1)
			close(release2)
			t.Fatal("Close hung draining idle device")
		}

		dev.mu.Lock()
		csAfterClose, qAfterClose, dAfterClose := dev.closeStateValue(), dev.queue, dev.device
		dev.mu.Unlock()
		if csAfterClose != deviceClosingAwaitingReads || qAfterClose == 0 || dAfterClose == 0 {
			close(release1)
			close(release2)
			t.Fatalf("after GPU drain with active reads: state=%v queue=%#x dev=%#x, want deviceClosingAwaitingReads", csAfterClose, qAfterClose, dAfterClose)
		}

		// Releasing only read 1 must keep queue/device intact until read 2 finishes.
		close(release1)
		if err := <-done1; err != nil {
			close(release2)
			t.Fatalf("MapRead 1 err = %v", err)
		}
		dev.mu.Lock()
		csAfter1, qAfter1, dAfter1 := dev.closeStateValue(), dev.queue, dev.device
		dev.mu.Unlock()
		if csAfter1 != deviceClosingAwaitingReads || qAfter1 == 0 || dAfter1 == 0 {
			close(release2)
			t.Fatalf("teardown ran while read 2 still active: state=%v queue=%#x dev=%#x", csAfter1, qAfter1, dAfter1)
		}

		// Releasing the final MapRead must run finishCloseLocked exactly once and reach deviceClosed.
		close(release2)
		if err := <-done2; err != nil {
			t.Fatalf("MapRead 2 err = %v", err)
		}
		dev.mu.Lock()
		csEnd, qEnd, dEnd := dev.closeStateValue(), dev.queue, dev.device
		dev.mu.Unlock()
		if s := dev.snapshot(); csEnd != deviceClosed || qEnd != 0 || dEnd != 0 || s.liveHandles != 0 || s.deferred != 0 || s.inFlight != 0 {
			t.Fatalf("after final MapRead exited: closeState=%v queue=%#x dev=%#x snap=%+v", csEnd, qEnd, dEnd, s)
		}
	})
}

func goroutineStackMatchesAll(patterns ...[]byte) bool {
	var raw []byte
	for size := 64 << 10; ; size *= 2 {
		buf := make([]byte, size)
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			raw = buf[:n]
			break
		}
	}
	for g := range bytes.SplitSeq(raw, []byte("\n\ngoroutine ")) {
		matched := true
		for _, p := range patterns {
			if !bytes.Contains(g, p) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
