package metalprobe

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

//go:generate ./generate.sh

//go:embed ambi.metal
var msl string

//go:embed shader.sha256
var digests string

// Retain the write pitch in addition to the standard recorder's snapshot.
// All batching, instance packing, texture generation and scissoring are
// performed by the production renderer.
type recorder struct{ *webgputest.Device }

func (r *recorder) WriteTexture(dst webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	r.Device.WriteTexture(dst, data, layout, size)
	r.Calls[len(r.Calls)-1].Descriptor = layout
}

func capture(t testing.TB, sc *scene.Scene) []webgputest.Call {
	t.Helper()
	r := &recorder{webgputest.New()}
	r.Strict = true
	c, err := gpu.NewContext(r)
	if err != nil {
		t.Fatal(err)
	}
	// MapRead returns dummy bytes. Only the command stream feeds Metal.
	_, err = c.RenderImage(sc, ink{})
	c.Close()
	if err != nil || len(r.Violations) != 0 {
		t.Fatalf("record: %v, violations: %v", err, r.Violations)
	}
	return r.Calls
}

// A deterministic glyph exercises real atlas packing and R8 upload without
// depending on the machine's fonts or its text rasterizer.
type ink struct{}

func (ink) RasterizeGlyph(scene.GlyphKey) (*image.Alpha, int, int, bool) {
	mask := image.NewAlpha(image.Rect(0, 0, 7, 11))
	for y := 0; y < 11; y++ {
		for x := 0; x < 7; x++ {
			if y == 0 || x == 3 {
				mask.SetAlpha(x, y, color.Alpha{A: 255})
			} else if y == 1 || x == 2 || x == 4 {
				mask.SetAlpha(x, y, color.Alpha{A: 96})
			}
		}
	}
	return mask, 0, -10, true
}

func scenes() map[string]*scene.Scene {
	cases := fixtures()
	add := func(name string) *scene.Scene {
		sc := new(scene.Scene)
		sc.Reset(97, 63, scene.Color{})
		cases[name] = sc
		return sc
	}
	rect := scene.Rect{X: 3.25, Y: 4.5, W: 75, H: 50}
	radii := [4]float32{4, 15, 8, 19}
	red := scene.Color{R: 1, A: 1}
	blue := scene.Color{B: 1, A: 0.75}
	q := scene.Quad{Bounds: rect, Fill: blue, BorderWidth: 3, BorderColor: red, Radii: radii}
	add("border").AddQuad(q)
	clip := add("nested")
	clip.PushClip(scene.Rect{X: 7, Y: 5, W: 63, H: 51})
	clip.PushRoundedClip(scene.Rect{X: 10, Y: 4, W: 62, H: 43}, radii)
	clip.PushRoundedClip(scene.Rect{X: 5, Y: 9, W: 90, H: 43}, radii)
	clip.AddQuad(q)
	clip.PopClip()
	clip.PopClip()
	clip.PopClip()
	clip.AddQuad(scene.Quad{Bounds: scene.Rect{X: 72, Y: 55, W: 20, H: 6}, Fill: red})
	add("shadow").AddShadow(scene.Shadow{Bounds: rect, Radii: radii, Blur: 9, Color: blue})
	glyph := add("glyph")
	for x := 5; x < 80; x += 9 {
		glyph.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 12}, X: float32(x), Y: 26, Color: blue})
	}
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := 0; i < 6; i++ {
		src.SetRGBA(i%3, i/3, color.RGBA{R: uint8(30 * i), G: 90, B: 32, A: 192})
	}
	add("image").AddImage(scene.Image{Key: 1, Src: src, Opacity: 0.75, Bounds: rect, Radii: radii})
	layer := add("layer")
	layer.PushLayer(scene.Layer{Opacity: 0.5, Scale: 1})
	layer.AddQuad(q)
	layer.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 22, W: 66, H: 27}, Fill: red})
	layer.PopLayer()
	return cases
}

func TestProductionCapture(t *testing.T) {
	seen := map[string]bool{}
	for name, sc := range scenes() {
		var current string
		draws, passes, shaders := 0, 0, 0
		pipelines := map[uint64]string{}
		for _, op := range capture(t, sc) {
			switch op.Method {
			case "CreateShaderModule":
				shaders++
				wgsl := op.Descriptor.(webgpu.ShaderModuleDescriptor).Code
				if fmt.Sprintf("%x\n%x\n", sha256.Sum256([]byte(wgsl)), sha256.Sum256([]byte(msl))) != digests {
					t.Fatal("shader drift: run go generate ./internal/gpu/metalprobe")
				}
			case "CreateRenderPipeline":
				p := op.Descriptor.(webgpu.RenderPipelineDescriptor)
				if p.ArrayStride != uint64(len(p.Attributes))*16 || p.VertexEntry == "vs_quad" && p.ArrayStride != 96 {
					t.Fatalf("layout changed: %+v", p)
				}
				pipelines[op.Handle] = p.VertexEntry
			case "SetPipeline":
				current = pipelines[op.Arguments[0]]
			case "BeginRenderPass":
				passes++
			case "Draw":
				seen[current] = true
				draws++
				if op.Arguments[0] != 6 || op.Arguments[1] == 0 {
					t.Fatalf("%s: invalid draw: %+v", name, op)
				}
			}
		}
		if shaders != 1 || name != "clear" && draws == 0 || name == "layer" && passes < 2 {
			t.Fatalf("%s: shaders=%d passes=%d draws=%d", name, shaders, passes, draws)
		}
		t.Logf("%s passes=%d draws=%d", name, passes, draws)
	}
	for _, entry := range strings.Fields("vs_quad vs_shadow vs_glyph vs_image vs_layer") {
		if !seen[entry] {
			t.Errorf("missing %s", entry)
		}
	}
}

// Reject empty or uniformly filled targets even on a native-only machine.
func checkCoverage(t testing.TB, name string, img *image.RGBA) {
	t.Helper()
	var covered, partial int
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 {
			covered++
			if img.Pix[i] != 255 {
				partial++
			}
		}
	}
	if partial == 0 || covered == img.Rect.Dx()*img.Rect.Dy() {
		t.Fatalf("%s: unexpected coverage %d partial %d", name, covered, partial)
	}
	t.Logf("%s: covered=%d partial=%d", name, covered, partial)
}
