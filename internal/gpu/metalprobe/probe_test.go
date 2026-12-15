// Package metalprobe compares a small, deliberately restricted subset of
// Ambi scenes. It is test-only and never participates in backend selection.
package metalprobe

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

// Only integer, axis-aligned, unmasked fills, in insertion order. Odd widths
// exercise the padded row copies on the wgpu side and tight Metal readback.
func fixtures() map[string]*scene.Scene {
	makeScene := func(w, h int, quads ...scene.Quad) *scene.Scene {
		var sc scene.Scene
		sc.Reset(w, h, scene.Color{})
		for _, q := range quads {
			sc.AddQuad(q)
		}
		return &sc
	}
	red := scene.Quad{Bounds: scene.Rect{X: 2, Y: 3, W: 19, H: 11}, Fill: scene.Color{R: 1, A: 1}}
	blue := scene.Quad{Bounds: scene.Rect{X: 10, Y: 7, W: 29, H: 12}, Fill: scene.Color{B: 1, A: 0.5}}
	edge := scene.Quad{Bounds: scene.Rect{X: -3, Y: 15, W: 9, H: 11}, Fill: scene.Color{G: 1, A: 1}}
	grid := makeScene(257, 129)
	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			grid.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(8 * x), Y: float32(8 * y), W: 7, H: 7}, Fill: scene.Color{R: float32(x % 2), G: float32(y % 2), B: 1, A: 1}})
		}
	}
	return map[string]*scene.Scene{
		"clear":   makeScene(1, 1),
		"over":    makeScene(37, 21, red, blue, edge),
		"reverse": makeScene(37, 21, blue, red, edge),
		"grid":    grid,
	}
}

func reference(sc *scene.Scene) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height))
	byteOf := func(v float32) uint8 { return uint8(v*255 + 0.5) }
	for _, q := range sc.Quads {
		b, c := q.Bounds, q.Fill
		rect := image.Rect(int(b.X), int(b.Y), int(b.X+b.W), int(b.Y+b.H))
		src := image.NewUniform(color.NRGBA{R: byteOf(c.R), G: byteOf(c.G), B: byteOf(c.B), A: byteOf(c.A)})
		draw.Draw(img, rect, src, image.Point{}, draw.Over)
	}
	return img
}

func compare(t *testing.T, label string, got, want *image.RGBA) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s bounds %v, want %v", label, got.Bounds(), want.Bounds())
	}
	maxDelta := 0
	for y := 0; y < want.Rect.Dy(); y++ {
		for x := 0; x < want.Rect.Dx(); x++ {
			gi, wi := got.PixOffset(x, y), want.PixOffset(x, y)
			for ch := 0; ch < 4; ch++ {
				d := int(got.Pix[gi+ch]) - int(want.Pix[wi+ch])
				maxDelta = max(maxDelta, d, -d)
				if maxDelta > 1 {
					t.Fatalf("%s (%d,%d): got %v, want %v ±1", label, x, y, got.RGBAAt(x, y), want.RGBAAt(x, y))
				}
			}
		}
	}
	t.Logf("%s pixels=%d max_channel_delta=%d", label, want.Rect.Dx()*want.Rect.Dy(), maxDelta)
}

func TestReference(t *testing.T) {
	cases := fixtures()
	for _, s := range []struct {
		name string
		x, y int
		want color.RGBA
	}{
		{"clear", 0, 0, color.RGBA{}},
		{"over", 10, 7, color.RGBA{R: 127, B: 128, A: 255}},
		{"reverse", 10, 7, color.RGBA{R: 255, A: 255}},
		{"over", 36, 18, color.RGBA{B: 128, A: 128}},
		{"over", 0, 20, color.RGBA{G: 255, A: 255}},
		{"grid", 254, 126, color.RGBA{R: 255, G: 255, B: 255, A: 255}},
		{"grid", 255, 127, color.RGBA{}},
	} {
		if got := reference(cases[s.name]).RGBAAt(s.x, s.y); got != s.want {
			t.Errorf("%s (%d,%d): %v, want %v", s.name, s.x, s.y, got, s.want)
		}
	}
}
