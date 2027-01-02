package gpu

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func assertNoImplicitLayoutsAndCleanClose(t *testing.T, c *Context, d *webgputest.Device) {
	t.Helper()
	pipelines := 0
	for _, call := range d.Calls {
		if call.Method == "BindGroupLayout" {
			t.Fatalf("unexpected implicit BindGroupLayout call: %+v", call)
		}
		if call.Method == "CreateRenderPipeline" {
			pipelines++
			desc := call.Descriptor.(webgpu.RenderPipelineDescriptor)
			if desc.Layout == 0 {
				t.Fatalf("pipeline %q created with zero PipelineLayout", desc.VertexEntry)
			}
		}
	}
	if pipelines == 0 {
		t.Fatal("expected at least one CreateRenderPipeline call")
	}
	c.Close()
	if len(d.Violations) > 0 {
		t.Fatalf("Strict Close violations: %v", d.Violations)
	}
}

func TestAtlasCopyExplicitLayoutWithoutMaskAndAfterRender(t *testing.T) {
	t.Run("evict_without_mask_texture", func(t *testing.T) {
		d := webgputest.New()
		d.Strict = true
		c, err := NewContext(d)
		if err != nil {
			t.Fatal(err)
		}
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()
		f.solid(1, 32, 15, 255)
		f.solid(2, 32, 15, 255)
		for _, id := range []uint32{1, 2} {
			if _, err := c.glyph(key(id), f); err != nil {
				t.Fatal(err)
			}
		}
		if c.activeSlot().maskTexView != 0 {
			t.Fatalf("maskTexView = %d, want 0 before mask preparation", c.activeSlot().maskTexView)
		}
		c.cache.frame++
		if err := c.evictGlyphs(&scene.Scene{}, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("evictGlyphs without maskTexView: %v", err)
		}
		if c.activeSlot().maskTexView != 0 || c.Stats().AtlasEvictions != 1 {
			t.Fatalf("maskTexView=%d evictions=%d, want 0 and 1", c.activeSlot().maskTexView, c.Stats().AtlasEvictions)
		}
		assertNoImplicitLayoutsAndCleanClose(t, c, d)
	})

	t.Run("first_frame_prepare_evicts_before_mask_texture", func(t *testing.T) {
		d := webgputest.New()
		d.Strict = true
		c, err := NewContext(d)
		if err != nil {
			t.Fatal(err)
		}
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()
		for _, id := range ids(0, 9) {
			f.solid(id, 8, 8, 255)
			if _, err := c.glyph(key(id), f); err != nil {
				t.Fatal(err)
			}
		}
		if c.activeSlot().maskTexView != 0 {
			t.Fatalf("maskTexView = %d, want 0 before first prepare", c.activeSlot().maskTexView)
		}
		if err := c.prepare(listScene(f, 20, 6, 7, 8), f, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("prepare triggering eviction before maskTex: %v", err)
		}
		if c.Stats().AtlasEvictions != 1 {
			t.Fatalf("AtlasEvictions = %d, want 1", c.Stats().AtlasEvictions)
		}
		assertNoImplicitLayoutsAndCleanClose(t, c, d)
	})

	t.Run("evict_after_regular_render", func(t *testing.T) {
		d := webgputest.New()
		d.Strict = true
		c, err := NewContext(d)
		if err != nil {
			t.Fatal(err)
		}
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()

		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.PushClip(scene.Rect{X: 0, Y: 0, W: 64, H: 64})
		sc.PushRoundedClip(scene.Rect{X: 2, Y: 2, W: 60, H: 60}, scene.UniformRadii(6))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 32, H: 32}, Fill: red})
		for i, id := range ids(0, 9) {
			f.solid(id, 8, 8, 255)
			sc.AddGlyph(scene.Glyph{Key: key(id), X: float32(i * 4), Y: 20, Color: white})
		}
		sc.PopClip()
		sc.PopClip()
		if _, err := c.RenderImage(&sc, f); err != nil {
			t.Fatalf("initial RenderImage: %v", err)
		}
		if c.activeSlot().maskTexView == 0 || len(c.sets) == 0 {
			t.Fatalf("expected maskTexView and pipelines after RenderImage (mask=%d sets=%d)", c.activeSlot().maskTexView, len(c.sets))
		}
		if _, err := c.RenderImage(listScene(f, 20, 6, 7, 8), f); err != nil {
			t.Fatalf("eviction RenderImage: %v", err)
		}
		if c.Stats().AtlasEvictions != 1 {
			t.Fatalf("AtlasEvictions = %d, want 1", c.Stats().AtlasEvictions)
		}
		assertNoImplicitLayoutsAndCleanClose(t, c, d)
	})
}

type failAtlasCreationZeroDevice struct {
	*webgputest.Device
	armed     bool
	injectErr bool
	calls     int
	failAt    int
}

func (f *failAtlasCreationZeroDevice) failNext(method string) bool {
	if !f.armed {
		return false
	}
	f.calls++
	if f.calls == f.failAt {
		if f.injectErr {
			f.InjectFault(errors.New("injected zero creation failure: " + method))
		}
		return true
	}
	return false
}

func (f *failAtlasCreationZeroDevice) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	if f.failNext("CreateBuffer") {
		return 0
	}
	return f.Device.CreateBuffer(desc)
}

func (f *failAtlasCreationZeroDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	if f.failNext("CreateTexture") {
		return 0
	}
	return f.Device.CreateTexture(desc)
}

func (f *failAtlasCreationZeroDevice) CreateTextureView(tex webgpu.Texture) webgpu.TextureView {
	if f.failNext("CreateTextureView") {
		return 0
	}
	return f.Device.CreateTextureView(tex)
}

func (f *failAtlasCreationZeroDevice) CreateShaderModule(desc webgpu.ShaderModuleDescriptor) webgpu.ShaderModule {
	if f.failNext("CreateShaderModule") {
		return 0
	}
	return f.Device.CreateShaderModule(desc)
}

func (f *failAtlasCreationZeroDevice) CreateRenderPipeline(desc webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	if f.failNext("CreateRenderPipeline") {
		return 0
	}
	return f.Device.CreateRenderPipeline(desc)
}

func (f *failAtlasCreationZeroDevice) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	if f.failNext("CreateBindGroupLayout") {
		return 0
	}
	return f.Device.CreateBindGroupLayout(desc)
}

func (f *failAtlasCreationZeroDevice) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	if f.failNext("CreatePipelineLayout") {
		return 0
	}
	return f.Device.CreatePipelineLayout(desc)
}

func (f *failAtlasCreationZeroDevice) CreateBindGroup(desc webgpu.BindGroupDescriptor) webgpu.BindGroup {
	if f.failNext("CreateBindGroup") {
		return 0
	}
	return f.Device.CreateBindGroup(desc)
}

func (f *failAtlasCreationZeroDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	if f.failNext("CreateCommandEncoder") {
		return 0
	}
	return f.Device.CreateCommandEncoder()
}

func (f *failAtlasCreationZeroDevice) BeginRenderPass(enc webgpu.CommandEncoder, desc webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	if f.failNext("BeginRenderPass") {
		return 0
	}
	return f.Device.BeginRenderPass(enc, desc)
}

func (f *failAtlasCreationZeroDevice) Finish(enc webgpu.CommandEncoder) webgpu.CommandBuffer {
	if f.failNext("Finish") {
		return 0
	}
	return f.Device.Finish(enc)
}

func setupRedrawAtlasContext(t *testing.T, dev webgpu.Device) *Context {
	t.Helper()
	c, err := NewContext(dev)
	if err != nil {
		t.Fatal(err)
	}
	c.atlas.initial, c.atlas.max = 32, 32
	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	if _, err := c.glyph(key(1), f); err != nil {
		t.Fatal(err)
	}
	e := c.atlas.entries[key(1)]
	c.glyphData = append(c.glyphData[:0], glyphInstance{
		rect: [4]float32{0, 0, float32(e.w), float32(e.h)},
		uv:   [4]float32{float32(e.x), float32(e.y), 0, 0},
	})
	return c
}

func TestRedrawAtlasPartialFailureZeroLeak(t *testing.T) {
	// Measure total creation calls inside a cold redrawAtlas().
	probeBase := webgputest.New()
	probeBase.Strict = true
	probeCtx := setupRedrawAtlasContext(t, probeBase)
	before := probeBase.Creations
	if err := probeCtx.redrawAtlas(); err != nil {
		t.Fatalf("probe redrawAtlas: %v", err)
	}
	totalSteps := probeBase.Creations - before
	probeCtx.Close()
	if len(probeBase.Violations) > 0 {
		t.Fatalf("probe violations: %v", probeBase.Violations)
	}
	if totalSteps < 10 {
		t.Fatalf("unexpectedly small creation count %d in cold redrawAtlas", totalSteps)
	}

	modes := []struct {
		name       string
		zeroReturn bool
		injectErr  bool
	}{
		{"nonzero_with_fault", false, true},
		{"zero_with_fault", true, true},
		{"zero_without_fault", true, false},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			for failStep := 1; failStep <= totalSteps; failStep++ {
				base := webgputest.New()
				base.Strict = true
				fd := &failAtlasCreationZeroDevice{
					Device:    base,
					injectErr: mode.injectErr,
					failAt:    failStep,
				}
				var dev webgpu.Device = base
				if mode.zeroReturn {
					dev = fd
				}
				c := setupRedrawAtlasContext(t, dev)
				oldTex, oldView := c.atlas.texture, c.atlas.view
				if mode.zeroReturn {
					fd.armed = true
				} else {
					base.FailCreation = base.Creations + failStep
				}
				if err := c.redrawAtlas(); err == nil {
					t.Fatalf("failStep=%d: expected redrawAtlas error", failStep)
				}
				if c.atlas.texture != oldTex || c.atlas.view != oldView {
					t.Fatalf("failStep=%d: atlas replaced on failure", failStep)
				}
				c.Close()
				if len(base.Violations) > 0 {
					t.Fatalf("failStep=%d: violations/leaks: %v", failStep, base.Violations)
				}
			}
		})
	}
}
