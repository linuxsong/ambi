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
	cfg := webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 800, Height: 600}
	d.ConfigureSurface(s, cfg)
	texture, _ := d.CurrentTexture(s)
	d.LoseDevice()
	// Check each operation independently, even with a device fault already latched.
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"submit", func() { d.Submit(0) }},
		{"configure", func() { d.ConfigureSurface(s, cfg) }},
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
	d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 16})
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
	tex := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm})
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

	pipe0 := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl0, Module: mod, Format: webgpu.TextureFormatR8Unorm})
	pipe1Tex := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl1Tex, Module: mod, Format: webgpu.TextureFormatR8Unorm})
	pipe1Samp := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl1Samp, Module: mod, Format: webgpu.TextureFormatR8Unorm})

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
	sbuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination, Size: 304})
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
	pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: mod, Format: webgpu.TextureFormatRGBA8Unorm})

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
			{Binding: 1, Buffer: sbuf, Offset: 256, Size: 48},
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
	negS := neg.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageStorage, Size: 256})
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
		want string
	}{
		{"uniform_buffer_in_storage_slot", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negU, Size: 16}},
		}, "requires usage"},
		{"storage_buffer_in_uniform_slot", webgpu.BindGroupDescriptor{
			Layout: bglUniformOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 16}},
		}, "requires usage"},
		{"texture_in_storage_slot", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: negView}},
		}, "expects read-only storage buffer"},
		{"multiple_resources_in_entry", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 16, TextureView: negView}},
		}, "multiple resources"},
		{"duplicate_group_binding", webgpu.BindGroupDescriptor{
			Layout: bglTwo, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: negU, Size: 16},
				{Binding: 0, Buffer: negS, Size: 32},
			},
		}, "duplicate binding"},
		{"unknown_binding_number", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 7, Buffer: negS, Size: 32}},
		}, "not present in layout"},
		{"zero_buffer_size", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Size: 0}},
		}, "non-zero"},
		{"unaligned_storage_offset", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Offset: 16, Size: 16}},
		}, "multiple of 256"},
		{"offset_exceeds_buffer_wholesize", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Offset: 256, Size: webgpu.WholeSize}},
		}, "out of range"},
		{"range_exceeds_buffer_size", webgpu.BindGroupDescriptor{
			Layout: bglStorageOnly, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negS, Offset: 256, Size: 20}},
		}, "exceeds buffer size"},
		{"entry_count_mismatch", webgpu.BindGroupDescriptor{
			Layout: bglTwo, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: negU, Size: 16}},
		}, "layout expects"},
	}
	for _, tc := range badGroups {
		before := len(neg.Violations)
		if got := neg.CreateBindGroup(tc.desc); got != 0 {
			t.Fatalf("%s: got handle %d, want 0", tc.name, got)
		}
		if len(neg.Violations) != before+1 || !strings.Contains(neg.Violations[before].Error(), tc.want) {
			t.Fatalf("%s: violations = %v, want substring %q", tc.name, neg.Violations[before:], tc.want)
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

func TestEmptyExplicitBindGroupLayout(t *testing.T) {
	// Explicit 0-entry BindGroupLayout rejects non-empty BindGroup with a violation.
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

func assertViolation(t *testing.T, d *Device, want string, fn func()) {
	t.Helper()
	before := len(d.Violations)
	fn()
	if len(d.Violations) != before+1 || !strings.Contains(d.Violations[before].Error(), want) {
		t.Fatalf("violations = %v, want 1 violation containing %q", d.Violations[before:], want)
	}
}

func TestStrictResourceCreationAndTextureLayouts(t *testing.T) {
	d := New()
	d.Strict = true

	// CreateBuffer rejections return 0 and do not leak.
	assertViolation(t, d, "non-zero usage and size", func() {
		if d.CreateBuffer(webgpu.BufferDescriptor{Size: 16}) != 0 {
			t.Fatal("accepted zero usage buffer")
		}
	})
	assertViolation(t, d, "non-zero usage and size", func() {
		if d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform}) != 0 {
			t.Fatal("accepted zero size buffer")
		}
	})
	assertViolation(t, d, "allows only CopyDestination", func() {
		if d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageUniform, Size: 16}) != 0 {
			t.Fatal("accepted MapRead|Uniform buffer")
		}
	})
	readBuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 512})
	vertBuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 64})
	uBuf := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 64})

	// CreateTexture format/bpp/usage/extent checks.
	for _, tc := range []webgpu.TextureDescriptor{
		{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatUndefined},
		{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormat(99)},
		{Usage: 0, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm},
		{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 0, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm},
	} {
		assertViolation(t, d, "CreateTexture", func() {
			if d.CreateTexture(tc) != 0 {
				t.Fatalf("accepted invalid texture %+v", tc)
			}
		})
	}
	texRGBA := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	texR8 := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatR8Unorm})
	texF32 := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float})
	texDstOnly := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	texRT := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	if bppOf(webgpu.TextureFormatRGBA32Float) != 16 || bppOf(webgpu.TextureFormatRGBA16Float) != 8 || bppOf(webgpu.TextureFormatR8Unorm) != 1 || bppOf(webgpu.TextureFormatBGRA8Unorm) != 4 {
		t.Fatal("unexpected bppOf results")
	}

	// WriteTexture must NOT require 256-byte aligned BytesPerRow.
	beforeValid := len(d.Violations)
	d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 4*16), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	d.WriteTexture(webgpu.TextureCopy{Texture: texF32}, make([]byte, 2*2*16), webgpu.TextureDataLayout{BytesPerRow: 32}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	// Single-row zero BytesPerRow and zero extent with offset <= len are valid.
	d.WriteTexture(webgpu.TextureCopy{Texture: texR8}, make([]byte, 4), webgpu.TextureDataLayout{}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	d.WriteTexture(webgpu.TextureCopy{Texture: texR8}, make([]byte, 4), webgpu.TextureDataLayout{Offset: 4}, webgpu.Extent3D{Width: 0, Height: 0, DepthOrArrayLayers: 1})
	if len(d.Violations) != beforeValid {
		t.Fatalf("valid WriteTexture calls added violations: %v", d.Violations[beforeValid:])
	}

	// WriteTexture and layout error cases.
	assertViolation(t, d, "TextureUsageCopyDestination", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRT}, make([]byte, 16), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "out of bounds", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA, Origin: webgpu.Origin3D{X: 2}}, make([]byte, 16), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "non-zero BytesPerRow", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 64), webgpu.TextureDataLayout{}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "< rowBytes", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 64), webgpu.TextureDataLayout{BytesPerRow: 8}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "RowsPerImage", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 64), webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 1}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "exceeds byte count", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 4), webgpu.TextureDataLayout{Offset: 8, BytesPerRow: 16}, webgpu.Extent3D{Width: 0, Height: 0, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "exceeds byte count", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 8), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "layout exceeds byte count", func() {
		d.WriteTexture(webgpu.TextureCopy{Texture: texRGBA}, make([]byte, 30), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	})

	// WriteBuffer checks.
	assertViolation(t, d, "BufferUsageCopyDestination", func() { d.WriteBuffer(uBuf, 0, make([]byte, 4)) })
	assertViolation(t, d, "multiples of 4", func() { d.WriteBuffer(vertBuf, 2, make([]byte, 4)) })
	assertViolation(t, d, "multiples of 4", func() { d.WriteBuffer(vertBuf, 0, make([]byte, 3)) })
	assertViolation(t, d, "exceeds buffer size", func() { d.WriteBuffer(vertBuf, 60, make([]byte, 8)) })

	// CopyTextureToTexture and CopyTextureToBuffer checks.
	enc := d.CreateCommandEncoder()
	beforeCopy := len(d.Violations)
	d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.TextureCopy{Texture: texDstOnly}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	if len(d.Violations) != beforeCopy {
		t.Fatalf("valid copies added violations: %v", d.Violations[beforeCopy:])
	}
	assertViolation(t, d, "must differ", func() {
		d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.TextureCopy{Texture: texRGBA}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "missing CopySource/CopyDestination", func() {
		d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRT}, webgpu.TextureCopy{Texture: texDstOnly}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "format mismatch", func() {
		d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.TextureCopy{Texture: texR8}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "CopyTextureToTexture source", func() {
		d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRGBA, Origin: webgpu.Origin3D{X: 4}}, webgpu.TextureCopy{Texture: texDstOnly}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "CopyTextureToTexture destination", func() {
		d.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.TextureCopy{Texture: texDstOnly, Origin: webgpu.Origin3D{Y: 4}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "TextureUsageCopySource", func() {
		d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: texDstOnly}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "BufferUsageCopyDestination", func() {
		d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.BufferCopy{Buffer: uBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, d, "multiple of 256", func() {
		d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: texRGBA}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 128}}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	})
	d.ReleaseCommandEncoder(enc)

	// MapRead strict checks invoke callback exactly once and record violations.
	md := New()
	md.Strict = true
	md.DeferredReads = true
	mReadBuf := md.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 512})
	mUBuf := md.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 64})
	mVertBuf := md.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 64})
	mTex := md.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	mView := md.CreateTextureView(mTex)
	mBGL := md.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
	})
	mBGLTex := md.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}},
	})
	mRT := md.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm})
	mRTView := md.CreateTextureView(mRT)

	// Start and complete a valid MapRead on a clean (unfaulted) device first.
	var okCalls int
	md.MapRead(mReadBuf, 0, 64, func(_ []byte, err error) {
		okCalls++
		if err != nil {
			t.Fatalf("valid MapRead failed: %v", err)
		}
	})
	md.Flush()
	if okCalls != 1 || len(md.Violations) != 0 {
		t.Fatalf("valid MapRead: okCalls=%d violations=%v", okCalls, md.Violations)
	}

	// Now start a second deferred map and verify mapped-buffer rejections and release-while-mapped.
	var mappedCalls int
	md.MapRead(mReadBuf, 0, 64, func(_ []byte, err error) {
		mappedCalls++
		if err == nil {
			t.Fatalf("expected faulted deferred map callback to receive error")
		}
	})
	checkMapErr := func(buf webgpu.Buffer, off, sz uint64, want string) {
		t.Helper()
		calls := 0
		var cbErr error
		assertViolation(t, md, want, func() {
			md.MapRead(buf, off, sz, func(data []byte, err error) {
				calls++
				cbErr = err
				if data != nil {
					t.Fatalf("expected nil data on failed MapRead")
				}
			})
		})
		if calls != 1 || cbErr == nil {
			t.Fatalf("MapRead(%q): calls=%d err=%v, want 1 non-nil err", want, calls, cbErr)
		}
	}
	checkMapErr(mReadBuf, 0, 64, "already mapped")
	assertViolation(t, md, "currently mapped", func() { md.WriteBuffer(mReadBuf, 0, make([]byte, 4)) })
	assertViolation(t, md, "currently mapped", func() {
		md.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: mBGL, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: mReadBuf, Size: 16}}})
	})
	assertViolation(t, md, "TextureUsageTextureBinding", func() {
		md.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: mBGLTex, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: mRTView}}})
	})
	encMap := md.CreateCommandEncoder()
	assertViolation(t, md, "currently mapped", func() {
		md.CopyTextureToBuffer(encMap, webgpu.TextureCopy{Texture: mTex}, webgpu.BufferCopy{Buffer: mReadBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	md.ReleaseCommandEncoder(encMap)

	// Releasing a mapped buffer remains allowed while Flush completes the callback.
	beforeRel := len(md.Violations)
	md.ReleaseBuffer(mReadBuf)
	md.Flush()
	if mappedCalls != 1 || len(md.Violations) != beforeRel {
		t.Fatalf("mapped buffer release: mappedCalls=%d violations=%v", mappedCalls, md.Violations[beforeRel:])
	}

	mReadBuf2 := md.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 512})
	checkMapErr(mUBuf, 0, 4, "BufferUsageMapRead")
	checkMapErr(mReadBuf2, 4, 4, "multiple of 8")
	checkMapErr(mReadBuf2, 0, 6, "multiple of 4")
	checkMapErr(mReadBuf2, 512, 4, "exceeds buffer size")

	md.ReleaseBuffer(mReadBuf2)
	md.ReleaseBuffer(mVertBuf)
	md.ReleaseBuffer(mUBuf)
	md.ReleaseBindGroupLayout(mBGLTex)
	md.ReleaseBindGroupLayout(mBGL)
	md.ReleaseTextureView(mRTView)
	md.ReleaseTexture(mRT)
	md.ReleaseTextureView(mView)
	md.ReleaseTexture(mTex)
	beforeMDClose := len(md.Violations)
	md.Close()
	if len(md.Violations) != beforeMDClose {
		t.Fatalf("unexpected md close violations: %v", md.Violations[beforeMDClose:])
	}

	// Clean up primary device.
	d.ReleaseTexture(texRT)
	d.ReleaseTexture(texDstOnly)
	d.ReleaseTexture(texF32)
	d.ReleaseTexture(texR8)
	d.ReleaseTexture(texRGBA)
	d.ReleaseBuffer(uBuf)
	d.ReleaseBuffer(vertBuf)
	d.ReleaseBuffer(readBuf)
	beforeClose := len(d.Violations)
	d.Close()
	if len(d.Violations) != beforeClose {
		t.Fatalf("unexpected close violations: %v", d.Violations[beforeClose:])
	}
}

func TestStrictEncoderPassPipelineDrawAndSurfaceLifecycle(t *testing.T) {
	d := New()
	d.Strict = true

	s, err := d.CreateSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	// Isolate invalid ConfigureSurface negative test on its own Device so d stays clean.
	cfgDev := New()
	cfgDev.Strict = true
	cfgSurf, err := cfgDev.CreateSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	assertViolation(t, cfgDev, "invalid config", func() {
		cfgDev.ConfigureSurface(cfgSurf, webgpu.SurfaceConfiguration{Width: 800, Height: 600, Format: webgpu.TextureFormatUndefined, Usage: webgpu.TextureUsageRenderAttachment})
	})
	if tex, st := cfgDev.CurrentTexture(cfgSurf); tex != 0 || st != webgpu.SurfaceStatusError {
		t.Fatalf("CurrentTexture after invalid configure = (%d, %v), want (0, Error)", tex, st)
	}
	cfgDev.ReleaseSurface(cfgSurf)
	cfgDev.Close()

	d.ConfigureSurface(s, webgpu.SurfaceConfiguration{Width: 16, Height: 16, Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment})
	surfTex, st := d.CurrentTexture(s)
	if surfTex == 0 || st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("CurrentTexture = (%d, %v)", surfTex, st)
	}
	surfView := d.CreateTextureView(surfTex)
	nonRT := d.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageTextureBinding, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
	nonRTView := d.CreateTextureView(nonRT)

	mod := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{})
	bgl := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{})
	pl := d.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl}})
	assertViolation(t, d, "non-zero Layout", func() {
		if d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Module: mod, Format: webgpu.TextureFormatBGRA8Unorm}) != 0 {
			t.Fatal("accepted zero Layout pipeline")
		}
	})
	assertViolation(t, d, "defined color Format", func() {
		if d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: mod}) != 0 {
			t.Fatal("accepted Undefined format pipeline")
		}
	})
	pipeVert := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: mod, Format: webgpu.TextureFormatBGRA8Unorm, ArrayStride: 16})
	pipeRGBA := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Layout: pl, Module: mod, Format: webgpu.TextureFormatRGBA8Unorm})
	bgEmpty := d.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: bgl})
	vb := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 32})
	ub := d.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform, Size: 32})

	enc := d.CreateCommandEncoder()
	assertViolation(t, d, "TextureUsageRenderAttachment", func() {
		if d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: nonRTView}}) != 0 {
			t.Fatal("accepted non-RT attachment")
		}
	})
	rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: surfView}})
	assertViolation(t, d, "is active", func() {
		if d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: surfView}}) != 0 {
			t.Fatal("accepted nested pass")
		}
	})
	assertViolation(t, d, "is active", func() {
		if d.Finish(enc) != 0 {
			t.Fatal("accepted Finish during active pass")
		}
	})
	assertViolation(t, d, "mismatches render pass format", func() { d.SetPipeline(rp, pipeRGBA) })
	d.SetPipeline(rp, pipeVert)
	d.SetBindGroup(rp, 0, bgEmpty)
	assertViolation(t, d, "requires bound vertex buffer", func() { d.Draw(rp, 6, 1, 0, 0) })
	assertViolation(t, d, "slot 1 unsupported", func() { d.SetVertexBuffer(rp, 1, vb, 0, webgpu.WholeSize) })
	assertViolation(t, d, "BufferUsageVertex", func() { d.SetVertexBuffer(rp, 0, ub, 0, 16) })
	assertViolation(t, d, "multiple of 4", func() { d.SetVertexBuffer(rp, 0, vb, 2, 16) })
	assertViolation(t, d, "exceeds buffer size", func() { d.SetVertexBuffer(rp, 0, vb, 40, webgpu.WholeSize) })
	assertViolation(t, d, "exceeds buffer size", func() { d.SetVertexBuffer(rp, 0, vb, 16, 24) })

	// Valid WholeSize binding persists across SetPipeline; instanced range check handles overflow.
	d.SetVertexBuffer(rp, 0, vb, 0, webgpu.WholeSize)
	d.SetPipeline(rp, pipeVert)
	beforeDraw := len(d.Violations)
	d.Draw(rp, 6, 2, 0, 0)
	if len(d.Violations) != beforeDraw {
		t.Fatalf("valid draw added violations: %v", d.Violations[beforeDraw:])
	}
	assertViolation(t, d, "exceed vertex buffer capacity", func() { d.Draw(rp, 6, 2, 0, 1) })
	assertViolation(t, d, "exceed vertex buffer capacity", func() { d.Draw(rp, 6, 1, 0, ^uint32(0)) })
	assertViolation(t, d, "out of render target bounds", func() { d.SetScissorRect(rp, 8, 0, 9, 16) })

	d.EndRenderPass(rp)
	cmd := d.Finish(enc)
	assertViolation(t, d, "finished CommandEncoder", func() {
		if d.Finish(enc) != 0 {
			t.Fatal("accepted Finish on finished encoder")
		}
	})

	// Clean device verifies duplicate Submit, Submit(0), Present retirement, and fault cleanup.
	cd := New()
	cd.Strict = true
	cs, err := cd.CreateSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	cd.ConfigureSurface(cs, webgpu.SurfaceConfiguration{
		Width: 16, Height: 16, Format: webgpu.TextureFormatBGRA8Unorm,
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
	})
	cSurfTex, _ := cd.CurrentTexture(cs)
	cSurfView := cd.CreateTextureView(cSurfTex)
	cOtherTex := cd.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
	cReadBuf := cd.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
	cBGLTex := cd.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}},
	})
	cEnc := cd.CreateCommandEncoder()
	cRP := cd.BeginRenderPass(cEnc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: cSurfView}})
	cd.EndRenderPass(cRP)
	cCmd := cd.Finish(cEnc)
	cd.Submit(cCmd)
	cd.Submit(0)
	if len(cd.Violations) != 0 {
		t.Fatalf("clean Submit(cmd)+Submit(0) violations: %v", cd.Violations)
	}
	if got := cd.Present(cs); got != webgpu.SurfaceStatusOptimal {
		t.Fatalf("Present = %v, want Optimal", got)
	}
	if len(cd.Violations) != 0 {
		t.Fatalf("clean Present violations: %v", cd.Violations)
	}
	// Duplicate Submit reports exactly one violation.
	assertViolation(t, cd, "duplicate Submit", func() { cd.Submit(cCmd) })
	// Retired surface texture is blocked across view/bindgroup/write/copy, while Release remains allowed.
	assertViolation(t, cd, "retired texture", func() { cd.CreateTextureView(cSurfTex) })
	assertViolation(t, cd, "is retired", func() {
		cd.CreateBindGroup(webgpu.BindGroupDescriptor{Layout: cBGLTex, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: cSurfView}}})
	})
	assertViolation(t, cd, "retired texture", func() {
		cd.WriteTexture(webgpu.TextureCopy{Texture: cSurfTex}, make([]byte, 16*4), webgpu.TextureDataLayout{BytesPerRow: 16 * 4}, webgpu.Extent3D{Width: 16, Height: 1, DepthOrArrayLayers: 1})
	})
	cEnc2 := cd.CreateCommandEncoder()
	assertViolation(t, cd, "retired texture", func() {
		cd.CopyTextureToTexture(cEnc2, webgpu.TextureCopy{Texture: cSurfTex}, webgpu.TextureCopy{Texture: cOtherTex}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	assertViolation(t, cd, "retired texture", func() {
		cd.CopyTextureToBuffer(cEnc2, webgpu.TextureCopy{Texture: cSurfTex}, webgpu.BufferCopy{Buffer: cReadBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	})
	beforeRel := len(cd.Violations)
	cd.ReleaseTexture(cSurfTex)
	if len(cd.Violations) != beforeRel {
		t.Fatalf("ReleaseTexture after Present violated: %v", cd.Violations[beforeRel:])
	}
	// A view whose texture was already released still reports retired via viewTexRes.
	assertViolation(t, cd, "is retired", func() {
		if cd.BeginRenderPass(cEnc2, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: cSurfView}}) != 0 {
			t.Fatal("accepted retired view after texture release")
		}
	})
	// Releasing encoder with an active pass reports a violation but still releases it.
	cRT := cd.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
	cRTView := cd.CreateTextureView(cRT)
	cRPActive := cd.BeginRenderPass(cEnc2, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: cRTView}})
	assertViolation(t, cd, "while RenderPassEncoder", func() { cd.ReleaseCommandEncoder(cEnc2) })
	cd.EndRenderPass(cRPActive)

	// After a fault, UnconfigureSurface, ReleaseSurface (when not abandoned), and Release* remain allowed.
	cd.InjectFault(errors.New("synthetic fault"))
	beforeCleanup := len(cd.Violations)
	cd.ReleaseTextureView(cSurfView)
	cd.ReleaseTextureView(cRTView)
	cd.ReleaseTexture(cRT)
	cd.ReleaseBindGroupLayout(cBGLTex)
	cd.ReleaseBuffer(cReadBuf)
	cd.ReleaseTexture(cOtherTex)
	cd.ReleaseCommandBuffer(cCmd)
	cd.ReleaseCommandEncoder(cEnc)
	cd.UnconfigureSurface(cs)
	cd.ReleaseSurface(cs)
	cd.Close()
	if len(cd.Violations) != beforeCleanup {
		t.Fatalf("cleanup after fault added violations: %v", cd.Violations[beforeCleanup:])
	}

	// Clean up primary device.
	d.ReleaseTextureView(surfView)
	d.ReleaseTexture(surfTex)
	d.ReleaseTextureView(nonRTView)
	d.ReleaseTexture(nonRT)
	d.ReleaseCommandBuffer(cmd)
	d.ReleaseCommandEncoder(enc)
	d.ReleaseBindGroup(bgEmpty)
	d.ReleaseRenderPipeline(pipeRGBA)
	d.ReleaseRenderPipeline(pipeVert)
	d.ReleasePipelineLayout(pl)
	d.ReleaseBindGroupLayout(bgl)
	d.ReleaseShaderModule(mod)
	d.ReleaseBuffer(ub)
	d.ReleaseBuffer(vb)
	d.UnconfigureSurface(s)
	d.ReleaseSurface(s)
	beforeDClose := len(d.Violations)
	d.Close()
	if len(d.Violations) != beforeDClose {
		t.Fatalf("primary device close violations: %v", d.Violations[beforeDClose:])
	}
}

func TestNonStrictCompatibilityAndMappedVertexBuffer(t *testing.T) {
	// Strict=false keeps legacy permissive behavior for creation, mapping, and commands.
	d := New()
	b := d.CreateBuffer(webgpu.BufferDescriptor{Size: 16})
	var badMapErr error
	d.MapRead(b, 20, 4, func(_ []byte, err error) { badMapErr = err })
	if badMapErr == nil || len(d.Violations) != 0 {
		t.Fatalf("non-strict invalid MapRead range: err=%v violations=%v", badMapErr, d.Violations)
	}
	tex := d.CreateTexture(webgpu.TextureDescriptor{})
	view := d.CreateTextureView(tex)
	mod := d.CreateShaderModule(webgpu.ShaderModuleDescriptor{})
	pipe := d.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Module: mod})
	enc := d.CreateCommandEncoder()
	rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view}})
	d.SetPipeline(rp, pipe)
	d.SetVertexBuffer(rp, 0, b, 0, 16)
	d.SetScissorRect(rp, 0, 0, 100, 100)
	d.Draw(rp, 3, 1, 0, 0)
	d.EndRenderPass(rp)
	d.ReleaseCommandEncoder(enc)
	d.ReleaseRenderPipeline(pipe)
	d.ReleaseShaderModule(mod)
	d.ReleaseTextureView(view)
	d.ReleaseTexture(tex)
	d.ReleaseBuffer(b)
	d.Close()
	if len(d.Violations) != 0 {
		t.Fatalf("non-strict compatibility added violations: %v", d.Violations)
	}

	// Mapped buffer rejection in SetVertexBuffer under Strict=true (transitioned via non-strict setup).
	sd := New()
	sd.DeferredReads = true
	vb := sd.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageMapRead, Size: 32})
	sd.MapRead(vb, 0, 16, func([]byte, error) {})
	sd.Strict = true
	rt := sd.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
	rtView := sd.CreateTextureView(rt)
	sEnc := sd.CreateCommandEncoder()
	sRP := sd.BeginRenderPass(sEnc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView}})
	assertViolation(t, sd, "currently mapped", func() { sd.SetVertexBuffer(sRP, 0, vb, 0, 16) })
	sd.EndRenderPass(sRP)
	sd.ReleaseCommandEncoder(sEnc)
	sd.ReleaseTextureView(rtView)
	sd.ReleaseTexture(rt)
	sd.ReleaseBuffer(vb)
	sd.Flush()
	beforeClose := len(sd.Violations)
	sd.Close()
	if len(sd.Violations) != beforeClose {
		t.Fatalf("unexpected close violations: %v", sd.Violations[beforeClose:])
	}
}

func TestStrictCopyAlignmentAndDrawWithoutPipeline(t *testing.T) {
	d := New()
	d.Strict = true

	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	view := d.CreateTextureView(tex)
	buf := d.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  512,
	})
	enc := d.CreateCommandEncoder()

	// CopyTextureToBuffer single-row BytesPerRow == 0 and zero-height copies pass.
	d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex}, webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 0}}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex}, webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 0}}, webgpu.Extent3D{Width: 4, Height: 0, DepthOrArrayLayers: 1})
	if len(d.Violations) != 0 {
		t.Fatalf("valid single-row/zero-height CopyTextureToBuffer violations: %v", d.Violations)
	}

	// Single-row non-zero unaligned BytesPerRow must be rejected to match metalnative.
	assertViolation(t, d, "multiple of 256", func() {
		d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex}, webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: 0, BytesPerRow: 16}}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
	})
	// CopyTextureToBuffer offset must be 4-byte aligned.
	for _, badOffset := range []uint64{1, 2} {
		assertViolation(t, d, "multiple of 4", func() {
			d.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex}, webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{Offset: badOffset, BytesPerRow: 256}}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		})
	}

	// Draw without bound RenderPipeline hits rp.boundPipeline == 0 guard.
	rp := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view}})
	assertViolation(t, d, "without bound RenderPipeline", func() {
		d.Draw(rp, 3, 1, 0, 0)
	})
	d.EndRenderPass(rp)

	d.ReleaseCommandEncoder(enc)
	d.ReleaseBuffer(buf)
	d.ReleaseTextureView(view)
	d.ReleaseTexture(tex)
	beforeClose := len(d.Violations)
	d.Close()
	if len(d.Violations) != beforeClose {
		t.Fatalf("unexpected close violations: %v", d.Violations[beforeClose:])
	}
}

func TestCreateTextureRespectsMaxTextureDimension2D(t *testing.T) {
	d := New()
	d.Strict = true
	d.MaxTextureDimension2D = 256
	if info := d.AdapterInfo(); info.MaxTextureDimension2D != 256 {
		t.Fatalf("AdapterInfo().MaxTextureDimension2D = %d, want 256", info.MaxTextureDimension2D)
	}
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 256, Height: 256, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 || len(d.Violations) != 0 {
		t.Fatalf("valid 256x256 texture rejected: tex=%d violations=%v", tex, d.Violations)
	}
	d.ReleaseTexture(tex)
	assertViolation(t, d, "exceeds MaxTextureDimension2D 256", func() {
		if got := d.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 257, Height: 16, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		}); got != 0 {
			t.Errorf("oversized texture returned handle %d, want 0", got)
		}
	})
	d.Close()
}
