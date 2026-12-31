//go:build !wasm && !android && !ios

package wgpunative

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestStorageBufferConstantsMatchNative(t *testing.T) {
	if uint64(webgpu.BufferUsageStorage) != bufferUsageStorage || bufferUsageStorage != 0x80 {
		t.Fatalf("BufferUsageStorage=%#x native=%#x, want 0x80", uint64(webgpu.BufferUsageStorage), bufferUsageStorage)
	}
	if bufferBindingTypeReadOnlyStorage != 0x04 {
		t.Fatalf("bufferBindingTypeReadOnlyStorage=%#x, want 0x04", bufferBindingTypeReadOnlyStorage)
	}
}

func TestRGBA16FloatTextureFormatMapping(t *testing.T) {
	if len(textureFormats) != int(webgpu.TextureFormatRGBA16Float)+1 || textureFormats[webgpu.TextureFormatRGBA16Float] != 0x28 {
		t.Fatalf("RGBA16Float native mapping=%#x, len=%d", textureFormats[webgpu.TextureFormatRGBA16Float], len(textureFormats))
	}
	if got := formatTextureFormat(webgpu.TextureFormatRGBA16Float); got != "RGBA16Float" {
		t.Fatalf("formatTextureFormat=%q", got)
	}
}

func TestCreateBindGroupLayoutFourEntriesAndReadOnlyStorage(t *testing.T) {
	var called int
	var gotCount int
	var gotEntries []bindGroupLayoutEntry
	d := &Device{device: 1, fn: &procs{
		deviceCreateBindGroupLay: func(_ uintptr, desc *bindGroupLayoutDescriptor) uintptr {
			called++
			gotCount = int(desc.entryCount)
			gotEntries = append([]bindGroupLayoutEntry(nil), unsafe.Slice(desc.entries, gotCount)...)
			return 101
		},
	}}

	h := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "four-entry",
		EntryCount: 4,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageVertex | webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			{Binding: 2, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 3, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	if h != 101 || called != 1 || gotCount != 4 {
		t.Fatalf("CreateBindGroupLayout = (%d, called=%d, count=%d), want (101, 1, 4)", h, called, gotCount)
	}
	if gotEntries[0].buffer.bindingType != bufferBindingTypeUniform || gotEntries[0].visibility != shaderStageVertex {
		t.Fatalf("entry[0] = %+v", gotEntries[0])
	}
	if gotEntries[1].binding != 1 ||
		gotEntries[1].visibility != (shaderStageVertex|shaderStageFragment) ||
		gotEntries[1].buffer.bindingType != bufferBindingTypeReadOnlyStorage {
		t.Fatalf("entry[1] = %+v", gotEntries[1])
	}
	if gotEntries[2].texture.sampleType != textureSampleTypeFloat || gotEntries[2].texture.viewDimension != textureViewDimension2D {
		t.Fatalf("entry[2] = %+v", gotEntries[2])
	}
	if gotEntries[3].sampler.bindingType != samplerBindingTypeFiltering {
		t.Fatalf("entry[3] = %+v", gotEntries[3])
	}

	called = 0
	invalids := []webgpu.BindGroupLayoutDescriptor{
		{EntryCount: 5},
		{
			EntryCount: 4,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 1, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 2, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
				{Binding: 3, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
			},
		},
		{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingType(99)},
			},
		},
	}
	for i, desc := range invalids {
		if got := d.CreateBindGroupLayout(desc); got != 0 {
			t.Fatalf("invalid[%d] returned %d, want 0", i, got)
		}
	}
	if called != 0 {
		t.Fatalf("invalid descriptors called native create %d times", called)
	}
}

func TestCreateRenderPipelineVertexBufferOptional(t *testing.T) {
	var gotBufferCount uintptr
	var gotHasBuffers bool
	var gotStride uint64
	var gotAttrCount uintptr
	d := &Device{device: 1, fn: &procs{
		deviceCreatePipeline: func(_ uintptr, desc *renderPipelineDescriptor) uintptr {
			gotBufferCount = desc.vertex.bufferCount
			gotHasBuffers = desc.vertex.buffers != nil
			if desc.vertex.buffers != nil {
				gotStride = desc.vertex.buffers.arrayStride
				gotAttrCount = desc.vertex.buffers.attributeCount
			}
			return 202
		},
	}}

	// Zero stride and no attributes: vertex-pulling pipeline without a vertex buffer.
	h := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label:         "no-vb",
		Layout:        1,
		Module:        2,
		VertexEntry:   "vs_main",
		FragmentEntry: "fs_main",
		Format:        webgpu.TextureFormatRGBA8Unorm,
		WriteMask:     webgpu.ColorWriteAll,
	})
	if h != 202 || gotBufferCount != 0 || gotHasBuffers {
		t.Fatalf("no-vb pipeline = (%d, bufferCount=%d, hasBuffers=%v), want (202, 0, false)", h, gotBufferCount, gotHasBuffers)
	}

	// Instanced pipeline keeps one vertex buffer layout.
	h = d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label:         "instanced",
		Layout:        1,
		Module:        2,
		VertexEntry:   "vs_quad",
		FragmentEntry: "fs_quad",
		ArrayStride:   64,
		Attributes:    []webgpu.VertexAttribute{{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}},
		Format:        webgpu.TextureFormatRGBA8Unorm,
		WriteMask:     webgpu.ColorWriteAll,
	})
	if h != 202 || gotBufferCount != 1 || !gotHasBuffers || gotStride != 64 || gotAttrCount != 2 {
		t.Fatalf("instanced pipeline = (%d, count=%d, hasBuffers=%v, stride=%d, attrs=%d)", h, gotBufferCount, gotHasBuffers, gotStride, gotAttrCount)
	}
}
