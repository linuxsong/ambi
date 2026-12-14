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
		Entries: [2]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	bgl1Tex := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 1,
		Entries: [2]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	bgl1TexSamp := d.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [2]webgpu.BindGroupLayoutEntry{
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
		{EntryCount: 3},
		{EntryCount: 1, Entries: [2]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStage(0x80), Buffer: webgpu.BufferBindingUniform}}},
		{EntryCount: 1, Entries: [2]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleType(3)}}},
		{EntryCount: 1, Entries: [2]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment}}},
		{EntryCount: 2, Entries: [2]webgpu.BindGroupLayoutEntry{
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
		{EntryCount: 1, Entries: [2]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: 0, Buffer: webgpu.BufferBindingUniform}}},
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
