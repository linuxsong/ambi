package webgputest

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestHandleValidation(t *testing.T) {
	var d Device
	b := d.CreateBuffer(webgpu.BufferDescriptor{Size: 16})
	d.ReleaseBuffer(b)
	d.WriteBuffer(b, 0, []byte{1})
	d.ReleaseBuffer(b)
	d.CreateTexture(webgpu.TextureDescriptor{})
	d.Close()
	if len(d.Violations) != 3 {
		t.Fatalf("want use after release, double release and leak, got %v", d.Violations)
	}
}

func TestStrictOrder(t *testing.T) {
	d := New()
	d.Strict = true
	s, _ := d.CreateSurface(platform.SurfaceTarget{})
	d.ConfigureSurface(s, webgpu.SurfaceConfiguration{})
	texture, _ := d.CurrentTexture(s)
	d.LoseDevice()
	// Check each operation independently, even with a device fault already latched.
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"submit", func() { d.Submit(0) }},
		{"configure", func() { d.ConfigureSurface(s, webgpu.SurfaceConfiguration{}) }},
		{"present", func() { d.Present(s) }},
		{"discard", func() { d.ReleaseTexture(texture) }},
		{"release surface", func() { d.ReleaseSurface(s) }},
	} {
		before := len(d.Violations)
		step.run()
		if len(d.Violations) == before {
			t.Errorf("%s after loss went unreported", step.name)
		}
	}
	if d.Abandoned[s] != texture {
		t.Fatalf("abandoned %v, want surface %d and texture %d", d.Abandoned, s, texture)
	}
	// Only the outstanding pair is excused at close, even after a fault.
	d.CreateBuffer(webgpu.BufferDescriptor{})
	before := len(d.Violations)
	d.Close()
	if len(d.Violations) != before+1 || !strings.Contains(d.Violations[before].Error(), "leaked Buffer") {
		t.Fatalf("close violations %v", d.Violations[before:])
	}
}

func TestFaultInjection(t *testing.T) {
	d := New()
	d.FailCreation, d.FailSubmission = 2, 1
	first := d.CreateBuffer(webgpu.BufferDescriptor{})
	if err := d.Fault(); err != nil {
		t.Fatal(err)
	}
	second := d.CreateBuffer(webgpu.BufferDescriptor{})
	firstError := d.Fault()
	if firstError == nil || second == 0 {
		t.Fatal("creation did not return an error object")
	}
	d.Submit(0)
	if d.Fault() != firstError {
		t.Fatal("first fault was replaced")
	}
	d.ReleaseBuffer(first)
	d.ReleaseBuffer(second)
	d.Close()
	d = New()
	d.FailSubmission = 2
	d.Submit(0)
	if err := d.Fault(); err != nil {
		t.Fatal(err)
	}
	d.Submit(0)
	if d.Fault() == nil {
		t.Fatal("second submission did not fault")
	}
	d.Close()
}

func TestMapReadLifetime(t *testing.T) {
	for _, mode := range []string{"synchronous", "deferred", "loss", "close"} {
		t.Run(mode, func(t *testing.T) {
			d := New()
			d.DeferredReads = mode != "synchronous"
			buffer := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead, Size: 4})
			source := []byte{1, 2, 3, 4}
			d.SetReadData(buffer, source)
			source[1] = 9
			calls := 0
			d.MapRead(buffer, 1, 2, func(data []byte, err error) {
				calls++
				if mode == "close" || mode == "loss" {
					if err == nil || data != nil {
						t.Errorf("cancelled read got %v, %v", data, err)
					}
				} else if err != nil || !bytes.Equal(data, []byte{2, 3}) {
					t.Errorf("read got %v, %v", data, err)
				}
			})
			if (calls == 0) != d.DeferredReads {
				t.Fatalf("callback count before release %d", calls)
			}
			d.ReleaseBuffer(buffer)
			switch mode {
			case "loss":
				d.LoseDevice()
			case "close":
				d.Close()
			default:
				d.Flush()
			}
			d.Flush()
			d.Close()
			if calls != 1 || len(d.Violations) != 0 {
				t.Fatalf("calls %d, violations %v", calls, d.Violations)
			}
		})
	}
}

func TestReentrantMapClose(t *testing.T) {
	d := New()
	d.DeferredReads = true
	calls := 0
	for range 2 {
		buffer := d.CreateBuffer(webgpu.BufferDescriptor{Size: 4})
		d.MapRead(buffer, 0, 4, func(_ []byte, err error) {
			calls++
			d.ReleaseBuffer(buffer)
			if calls == 1 {
				if err != nil {
					t.Fatal(err)
				}
				d.Close()
			} else if err == nil {
				t.Error("pending read survived close")
			}
		})
	}
	d.Flush()
	if calls != 2 || len(d.Violations) != 0 {
		t.Fatalf("calls %d, violations %v", calls, d.Violations)
	}
}

func TestValidationFaultDoesNotLoseDevice(t *testing.T) {
	d := New()
	err := errors.New("validation")
	d.InjectFault(err)
	if d.Fault() != err || d.DeviceLost() {
		t.Fatal("validation fault reported as device loss")
	}
}

func TestStrictPipelineLayoutValidation(t *testing.T) {
	d := New()
	d.Strict = true

	buf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
	tex := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm})
	view := d.CreateTextureView(tex)
	samp := d.CreateSampler(webgpu.SamplerDescriptor{})
	mod := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{})

	bgl0 := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	bgl1Tex := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	bgl1TexSamp := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})

	pl0 := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0}})
	pl1Tex := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1Tex}})
	pl1Samp := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1TexSamp}})

	pipe0 := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl0, Module: mod})
	pipe1Tex := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl1Tex, Module: mod})
	pipe1Samp := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl1Samp, Module: mod})

	bg0 := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl0,
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Size: 16}},
	})
	bg1Tex := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl1Tex,
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}},
	})
	bg1Samp := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl1TexSamp,
		EntryCount: 2,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}, {Binding: 1, Sampler: samp}},
	})

	enc := d.CreateCommandEncoder()
	rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view}})

	// Missing @group(0) triggers strict Draw violation.
	d.SetPipeline(rp, pipe0)
	d.Draw(rp, 6, 1, 0, 0)
	if len(d.Violations) != 1 || !strings.Contains(d.Violations[0].Error(), "missing @group(0)") {
		t.Fatalf("missing group(0) violations = %v", d.Violations)
	}

	// Valid shared @group(0) across pipe0 -> pipe1Tex -> pipe0 -> pipe1Samp.
	d.SetBindGroup(rp, 0, bg0)
	d.Draw(rp, 6, 1, 0, 0)
	d.SetPipeline(rp, pipe1Tex)
	d.SetBindGroup(rp, 1, bg1Tex)
	d.Draw(rp, 6, 1, 0, 0)
	if len(d.Violations) != 1 {
		t.Fatalf("valid shared draws added violations: %v", d.Violations[1:])
	}

	// Releasing pl1Samp before using pipe1Samp must keep strict validation active.
	d.ReleasePipelineLayout(pl1Samp)

	// Switching to pipe1Samp without rebinding @group(1) leaves bg1Tex in slot 1 (mismatch).
	before := len(d.Violations)
	d.SetPipeline(rp, pipe1Samp)
	d.Draw(rp, 6, 1, 0, 0)
	if len(d.Violations) != before+1 || !strings.Contains(d.Violations[before].Error(), "@group(1) layout mismatch") {
		t.Fatalf("mismatch violations = %v", d.Violations[before:])
	}
	d.SetBindGroup(rp, 1, bg1Samp)
	d.Draw(rp, 6, 1, 0, 0)
	if len(d.Violations) != before+1 {
		t.Fatalf("valid rebind added violations: %v", d.Violations[before+1:])
	}

	// Out-of-range SetBindGroup index triggers strict violation.
	beforeOOB := len(d.Violations)
	d.SetBindGroup(rp, 2, bg0)
	if len(d.Violations) != beforeOOB+1 || !strings.Contains(d.Violations[beforeOOB].Error(), "out of range") {
		t.Fatalf("out-of-range SetBindGroup violations = %v", d.Violations[beforeOOB:])
	}

	d.EndRenderPass(rp)
	cmd := d.Finish(enc)
	d.ReleaseCommandBuffer(cmd)
	d.ReleaseCommandEncoder(enc)

	// Invalid BindGroupLayout descriptors are rejected without leaking handles.
	invalidDescs := []webgpu.BindGroupLayoutDescriptor{
		{EntryCount: 5},
		{EntryCount: 1, Entries: [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStage(0x80), Buffer: webgpu.BufferBindingUniform}}},
		{EntryCount: 1, Entries: [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleType(3)}}},
		{EntryCount: 1, Entries: [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment}}},
		{EntryCount: 2, Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		}},
	}
	for i, desc := range invalidDescs {
		prev := len(d.Violations)
		if got := d.CreateBindGroupLayout(desc); got != 0 {
			t.Fatalf("invalidDesc[%d] returned handle %d, want 0", i, got)
		}
		if len(d.Violations) != prev+1 {
			t.Fatalf("invalidDesc[%d] violations = %v", i, d.Violations[prev:])
		}
	}

	// Empty layout and zero-visibility binding entries are valid per WebGPU on a clean device.
	clean := New()
	clean.Strict = true
	validDescs := []webgpu.BindGroupLayoutDescriptor{
		{EntryCount: 0},
		{EntryCount: 1, Entries: [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: 0, Buffer: webgpu.BufferBindingUniform}}},
	}
	for i, desc := range validDescs {
		bgl := clean.CreateBindGroupLayout(desc)
		if bgl == 0 || clean.Fault() != nil || len(clean.Violations) != 0 {
			t.Fatalf("validDesc[%d] got=%d fault=%v violations=%v", i, bgl, clean.Fault(), clean.Violations)
		}
		clean.ReleaseBindGroupLayout(bgl)
	}
	clean.Close()
	if len(clean.Violations) != 0 {
		t.Fatalf("clean close violations = %v", clean.Violations)
	}

	d.ReleaseBindGroup(bg0)
	d.ReleaseBindGroup(bg1Tex)
	d.ReleaseBindGroup(bg1Samp)
	d.ReleaseRenderPipeline(pipe0)
	d.ReleaseRenderPipeline(pipe1Tex)
	d.ReleaseRenderPipeline(pipe1Samp)
	// Deliberately omit ReleasePipelineLayout(pl0) to verify leak detection.
	d.ReleasePipelineLayout(pl1Tex)
	d.ReleaseBindGroupLayout(bgl0)
	d.ReleaseBindGroupLayout(bgl1Tex)
	d.ReleaseBindGroupLayout(bgl1TexSamp)
	d.ReleaseShaderModule(mod)
	d.ReleaseSampler(samp)
	d.ReleaseTextureView(view)
	d.ReleaseTexture(tex)
	d.ReleaseBuffer(buf)

	beforeClose := len(d.Violations)
	d.Close()
	if len(d.Violations) != beforeClose+1 || !strings.Contains(d.Violations[beforeClose].Error(), "leaked PipelineLayout") {
		t.Fatalf("close violations = %v", d.Violations[beforeClose:])
	}
}

func TestStorageBufferAndFourEntryBindGroupLayout(t *testing.T) {
	if webgpu.BufferUsageStorage != 0x80 {
		t.Fatalf("BufferUsageStorage = %#x, want 0x80", uint64(webgpu.BufferUsageStorage))
	}

	d := New()
	d.Strict = true

	ubuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
	sbuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination, Size: 64})
	tex := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	view := d.CreateTextureView(tex)
	rtTex := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	rtView := d.CreateTextureView(rtTex)
	samp := d.CreateSampler(webgpu.SamplerDescriptor{})
	mod := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{})

	bgl4 := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "four-entry",
		EntryCount: 4,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageVertex | webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			{Binding: 2, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 3, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	if bgl4 == 0 {
		t.Fatalf("4-entry CreateBindGroupLayout failed: %v", d.Violations)
	}
	pl := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl4}})
	pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: mod})

	bgFull := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl4,
		EntryCount: 4,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: ubuf, Size: 16},
			{Binding: 1, Buffer: sbuf, Offset: 0, Size: webgpu.WholeSize},
			{Binding: 2, TextureView: view},
			{Binding: 3, Sampler: samp},
		},
	})
	bgSliced := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     bgl4,
		EntryCount: 4,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: ubuf, Size: 16},
			{Binding: 1, Buffer: sbuf, Offset: 16, Size: 48},
			{Binding: 2, TextureView: view},
			{Binding: 3, Sampler: samp},
		},
	})
	if bgFull == 0 || bgSliced == 0 {
		t.Fatalf("valid storage BindGroups failed: %v", d.Violations)
	}

	enc := d.CreateCommandEncoder()
	rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView}})
	d.SetPipeline(rp, pipe)
	d.SetBindGroup(rp, 0, bgFull)
	d.Draw(rp, 6, 1, 0, 0)
	d.SetBindGroup(rp, 0, bgSliced)
	d.Draw(rp, 6, 1, 0, 0)
	d.EndRenderPass(rp)
	cmd := d.Finish(enc)
	d.Submit(cmd)
	d.ReleaseCommandBuffer(cmd)
	d.ReleaseCommandEncoder(enc)
	d.ReleaseBindGroup(bgFull)
	d.ReleaseBindGroup(bgSliced)
	d.ReleaseRenderPipeline(pipe)
	d.ReleasePipelineLayout(pl)
	d.ReleaseBindGroupLayout(bgl4)
	d.ReleaseShaderModule(mod)
	d.ReleaseSampler(samp)
	d.ReleaseTextureView(rtView)
	d.ReleaseTexture(rtTex)
	d.ReleaseTextureView(view)
	d.ReleaseTexture(tex)
	d.ReleaseBuffer(sbuf)
	d.ReleaseBuffer(ubuf)
	d.Close()
	if d.Fault() != nil || len(d.Violations) != 0 {
		t.Fatalf("valid storage bind group flow failed: fault=%v violations=%v", d.Fault(), d.Violations)
	}

	// Negative tests: invalid 4-entry layouts and mismatched/illegal storage bindings.
	neg := New()
	neg.Strict = true
	negU := neg.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
	negS := neg.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageStorage, Size: 32})
	negTex := neg.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	negView := neg.CreateTextureView(negTex)
	negSamp := neg.CreateSampler(webgpu.SamplerDescriptor{})

	bglStorageOnly := neg.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
		},
	})
	bglUniformOnly := neg.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	bglTwo := neg.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
		},
	})

	badLayouts := []struct {
		name string
		desc webgpu.BindGroupLayoutDescriptor
	}{
		{"entry_count_5", webgpu.BindGroupLayoutDescriptor{EntryCount: 5}},
		{"duplicate_0_and_3", webgpu.BindGroupLayoutDescriptor{
			EntryCount: 4,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 2, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingReadOnlyStorage},
				{Binding: 3, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
				{Binding: 2, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
			},
		}},
		{"storage_plus_sampler_kind", webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage, Sampler: webgpu.SamplerBindingFiltering},
			},
		}},
		{"invalid_buffer_binding_type", webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingType(99)},
			},
		}},
	}
	for _, tc := range badLayouts {
		before := len(neg.Violations)
		if got := neg.CreateBindGroupLayout(tc.desc); got != 0 {
			t.Fatalf("%s: got handle %d, want 0", tc.name, got)
		}
		if len(neg.Violations) != before+1 {
			t.Fatalf("%s: violations = %v", tc.name, neg.Violations[before:])
		}
	}

	badGroups := []struct {
		name string
		desc webgpu.BindGroupDescriptor
	}{
		{"uniform_buffer_in_storage_slot", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negU, Size: 16}},
		}},
		{"storage_buffer_in_uniform_slot", webgpu.BindGroupDescriptor{
			Layout: bglUniformOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 16}},
		}},
		{"texture_in_storage_slot", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: negView}},
		}},
		{"multiple_resources_in_entry", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 16, TextureView: negView}},
		}},
		{"duplicate_group_binding", webgpu.BindGroupDescriptor{
			Layout: bglTwo, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: negU, Size: 16},
				{Binding: 0, Buffer: negS, Size: 32},
			},
		}},
		{"unknown_binding_number", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 7, Buffer: negS, Size: 32}},
		}},
		{"zero_buffer_size", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 0}},
		}},
		{"offset_exceeds_buffer_wholesize", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Offset: 32, Size: webgpu.WholeSize}},
		}},
		{"range_exceeds_buffer_size", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Offset: 16, Size: 20}},
		}},
		{"entry_count_mismatch", webgpu.BindGroupDescriptor{
			Layout: bglTwo, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negU, Size: 16}},
		}},
	}
	for _, tc := range badGroups {
		before := len(neg.Violations)
		if got := neg.CreateBindGroup(tc.desc); got != 0 {
			t.Fatalf("%s: got handle %d, want 0", tc.name, got)
		}
		if len(neg.Violations) != before+1 {
			t.Fatalf("%s: violations = %v", tc.name, neg.Violations[before:])
		}
	}

	wantViolations := len(badLayouts) + len(badGroups)
	neg.ReleaseBindGroupLayout(bglTwo)
	neg.ReleaseBindGroupLayout(bglUniformOnly)
	neg.ReleaseBindGroupLayout(bglStorageOnly)
	neg.ReleaseSampler(negSamp)
	neg.ReleaseTextureView(negView)
	neg.ReleaseTexture(negTex)
	neg.ReleaseBuffer(negS)
	neg.ReleaseBuffer(negU)
	neg.Close()
	if len(neg.Violations) != wantViolations {
		t.Fatalf("unexpected close/leak violations: got %d (%v), want %d", len(neg.Violations), neg.Violations, wantViolations)
	}
}

func TestInferredAndEmptyExplicitBindGroupLayouts(t *testing.T) {
	// 1. Inferred BindGroupLayout(pipe, 0) allows valid non-empty BindGroup with zero violations.
	for _, strict := range []bool{false, true} {
		d := New()
		d.Strict = strict
		mod := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{})
		pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Module: mod})
		buf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
		bgl := d.BindGroupLayout(pipe, 0)
		bg := d.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout:     bgl,
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Size: 16}},
		})
		if bg == 0 {
			t.Fatalf("strict=%v: CreateBindGroup with inferred layout failed: %v", strict, d.Violations)
		}
		d.ReleaseBindGroup(bg)
		d.ReleaseBindGroupLayout(bgl)
		d.ReleaseBuffer(buf)
		d.ReleaseRenderPipeline(pipe)
		d.ReleaseShaderModule(mod)
		d.Close()
		if len(d.Violations) != 0 {
			t.Fatalf("strict=%v: violations = %v", strict, d.Violations)
		}
	}

	// 2. Explicit 0-entry BindGroupLayout rejects non-empty BindGroup with a violation.
	d := New()
	d.Strict = true
	emptyBGL := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{EntryCount: 0})
	buf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
	if bg := d.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout:     emptyBGL,
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: buf, Size: 16}},
	}); bg != 0 {
		t.Fatalf("non-empty BindGroup against explicit 0-entry layout returned %d, want 0", bg)
	}
	if len(d.Violations) != 1 || !strings.Contains(d.Violations[0].Error(), "layout expects 0") {
		t.Fatalf("violations = %v, want single count mismatch violation", d.Violations)
	}
	d.ReleaseBuffer(buf)
	d.ReleaseBindGroupLayout(emptyBGL)
	d.Close()
	if len(d.Violations) != 1 {
		t.Fatalf("close violations = %v, want only the 1 mismatch violation", d.Violations)
	}
}
