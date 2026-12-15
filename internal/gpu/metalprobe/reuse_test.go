//go:build ambimetalbench && ((darwin && arm64) || linux) && !ios && !android

package metalprobe

import (
	"bytes"
	"image"
	"image/color"
	"runtime"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

type startup struct {
	Load, Device, Pipelines, FirstFrame, Total time.Duration
}

var openers = map[string]func(testing.TB, *startup) webgpu.Device{}
var framePool = func(testing.TB) func() { return func() {} }

// Track renderer-owned persistent handles on both paths. A handle balance
// does not measure driver-internal allocations or prove absence of leaks.
type counts struct{ Buffers, Textures, Pipelines, Samplers int }
type tracker struct {
	webgpu.Device
	live, created counts
}

func (d *tracker) CreateBuffer(v webgpu.BufferDescriptor) webgpu.Buffer {
	h := d.Device.CreateBuffer(v)
	if h != 0 {
		d.live.Buffers++
		d.created.Buffers++
	}
	return h
}
func (d *tracker) ReleaseBuffer(h webgpu.Buffer) { d.Device.ReleaseBuffer(h); d.live.Buffers-- }
func (d *tracker) CreateTexture(v webgpu.TextureDescriptor) webgpu.Texture {
	h := d.Device.CreateTexture(v)
	if h != 0 {
		d.live.Textures++
		d.created.Textures++
	}
	return h
}
func (d *tracker) ReleaseTexture(h webgpu.Texture) { d.Device.ReleaseTexture(h); d.live.Textures-- }
func (d *tracker) CreateRenderPipeline(v webgpu.RenderPipelineDescriptor) webgpu.RenderPipeline {
	h := d.Device.CreateRenderPipeline(v)
	if h != 0 {
		d.live.Pipelines++
		d.created.Pipelines++
	}
	return h
}
func (d *tracker) ReleaseRenderPipeline(h webgpu.RenderPipeline) {
	d.Device.ReleaseRenderPipeline(h)
	d.live.Pipelines--
}
func (d *tracker) CreateSampler(v webgpu.SamplerDescriptor) webgpu.Sampler {
	h := d.Device.CreateSampler(v)
	if h != 0 {
		d.live.Samplers++
		d.created.Samplers++
	}
	return h
}
func (d *tracker) ReleaseSampler(h webgpu.Sampler) { d.Device.ReleaseSampler(h); d.live.Samplers-- }

type session struct {
	d       *tracker
	ctx     *gpu.Context
	target  webgpu.Texture
	view    webgpu.TextureView
	staging webgpu.Buffer
	stride  int
	pixels  *image.RGBA
}

func openSession(t testing.TB, name string, times *startup) *session {
	open := openers[name]
	if open == nil {
		t.Fatalf("backend %q unavailable", name)
	}
	d := &tracker{Device: open(t, times)}
	start := time.Now()
	ctx, err := gpu.NewContext(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctx.PrepareProbePipelines(); err != nil {
		ctx.Close()
		t.Fatal(err)
	}
	times.Pipelines = time.Since(start)
	if d.live.Pipelines != 5 {
		t.Fatalf("expected five pipelines, got %+v", d.live)
	}
	return &session{d: d, ctx: ctx}
}

func (s *session) releaseTarget() {
	if s.view != 0 {
		s.d.ReleaseTextureView(s.view)
	}
	if s.target != 0 {
		s.d.ReleaseTexture(s.target)
	}
	if s.staging != 0 {
		s.d.ReleaseBuffer(s.staging)
	}
	s.target, s.view, s.staging = 0, 0, 0
	s.pixels = nil
}

func (s *session) resize(t testing.TB, w, h int) {
	if s.pixels != nil && s.pixels.Rect == image.Rect(0, 0, w, h) {
		return
	}
	s.releaseTarget()
	s.target = s.d.CreateTexture(webgpu.TextureDescriptor{Label: "probe", Size: webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource})
	if s.target == 0 {
		t.Fatal("target creation:", s.d.Fault())
	}
	s.view = s.d.CreateTextureView(s.target)
	s.stride = (w*4 + 255) &^ 255
	s.staging = s.d.CreateBuffer(webgpu.BufferDescriptor{Label: "probe readback", Size: uint64(s.stride * h), Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination})
	if s.view == 0 || s.staging == 0 {
		t.Fatal("probe resources:", s.d.Fault())
	}
	s.pixels = image.NewRGBA(image.Rect(0, 0, w, h))
}

type frameTime struct{ Submit, Complete, Total time.Duration }

// One frame in flight, including all scene preparation and uploads, on
// both paths. Complete is host-observed completion, not GPU execution time.
func (s *session) frame(t testing.TB, sc *scene.Scene, read bool) frameTime {
	start := time.Now()
	drain := framePool(t)
	s.resize(t, sc.Width, sc.Height)
	var dst webgpu.Buffer
	if read {
		dst = s.staging
	}
	if err := s.ctx.SubmitProbeFrame(sc, ink{}, s.target, s.view, dst, uint32(s.stride)); err != nil {
		t.Fatal(err)
	}
	submit := time.Since(start)
	s.d.WaitIdle()
	complete := time.Since(start)
	if err := s.d.Fault(); err != nil {
		t.Fatal(err)
	}
	if read {
		ok := false
		s.d.MapRead(dst, 0, uint64(s.stride*sc.Height), func(data []byte, err error) {
			if err != nil {
				t.Fatal(err)
			}
			for y := 0; y < sc.Height; y++ {
				copy(s.pixels.Pix[y*s.pixels.Stride:][:sc.Width*4], data[y*s.stride:][:sc.Width*4])
			}
			ok = true
		})
		if !ok {
			t.Fatal("readback unavailable")
		}
	}
	drain()
	return frameTime{submit, complete, time.Since(start)}
}

func (s *session) close(t testing.TB) {
	s.d.WaitIdle()
	s.releaseTarget()
	s.ctx.Close()
	if s.d.live != (counts{}) {
		t.Fatalf("unreleased resources %+v", s.d.live)
	}
}

// Two deterministic states keep the dimensions, counts and atlas keys
// constant but change vertex contents. Build outside every timed region.
func workload() [2]*scene.Scene {
	var states [2]*scene.Scene
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		src.SetRGBA(i%3, i/3, color.RGBA{R: uint8(i * 30), G: 80, B: 120, A: 195})
	}
	for i := range states {
		s := new(scene.Scene)
		s.Reset(1024, 640, scene.Color{})
		blue := scene.Color{B: 1, A: 0.8}
		for n := range 512 {
			s.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(n%32*32 + i), Y: float32(n / 32 * 32), W: 29, H: 28}, Fill: blue, Radii: [4]float32{4, 6, 2, 4}})
		}
		for n := range 128 {
			s.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: float32(8 * n), Y: 540, Color: blue})
		}
		for n := range 16 {
			s.AddShadow(scene.Shadow{Bounds: scene.Rect{X: float32(n * 64), Y: 560, W: 45, H: 42}, Blur: 8, Color: blue})
		}
		s.PushLayer(scene.Layer{Opacity: 0.7, Scale: 1})
		for n := range 16 {
			s.AddImage(scene.Image{Key: 42, Src: src, Bounds: scene.Rect{X: float32(n * 64), Y: 560, W: 45, H: 42}, Opacity: 1})
		}
		s.PopLayer()
		states[i] = s
	}
	return states
}

func TestPersistentFrames(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var sessions []*session
	for _, name := range []string{"metal", "wgpu"} {
		if openers[name] == nil {
			continue
		}
		s := openSession(t, name, new(startup))
		defer s.close(t)
		sessions = append(sessions, s)
	}
	if len(sessions) == 0 {
		t.Skip("no backend on this platform and tag combination")
	}
	cases := scenes()
	states := workload()
	cases["mixed0"], cases["mixed1"] = states[0], states[1]
	for _, name := range []string{"clear", "over", "reverse", "grid", "border", "nested", "glyph", "image", "shadow", "layer", "mixed0", "mixed1", "mixed0"} {
		sc := cases[name]
		for _, s := range sessions {
			s.frame(t, sc, false)
			s.frame(t, sc, true)
			if name == "mixed0" || name == "mixed1" {
				before := s.d.created
				original := bytes.Clone(s.pixels.Pix)
				s.frame(t, states[1], false)
				s.frame(t, states[0], true)
				if bytes.Equal(original, s.pixels.Pix) != (name == "mixed0") {
					t.Fatal("unexpected repeated pixels")
				}
				s.frame(t, sc, true)
				if before != s.d.created {
					t.Fatalf("resource churn %+v -> %+v", before, s.d.created)
				}
			} else if fixtures()[name] != nil {
				compare(t, name, s.pixels, reference(sc))
			} else {
				checkCoverage(t, name, s.pixels)
			}
		}
		if len(sessions) == 2 {
			compare(t, name+"/persistent", sessions[0].pixels, sessions[1].pixels)
		}
	}
}
