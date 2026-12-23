package swrender_test

import (
	"image"
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/swrender"
	"github.com/linuxsong/ambi/internal/text"
)

func buildBenchScene(b *testing.B, width, height int, fs *text.FontSystem) *scene.Scene {
	b.Helper()
	sx := float32(width) / 1280.0
	sy := float32(height) / 800.0
	tile := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			tile.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 180, 255})
		}
	}
	para := fs.Layout("ambi software rasterizer benchmark", text.Style{Size: 16 * sx}, text.LayoutOptions{})

	var sc scene.Scene
	sc.Reset(width, height, scene.Color{R: 0.96, G: 0.96, B: 0.97, A: 1})

	// 8 shadows + cards
	for i := range 8 {
		col := float32(i % 4)
		row := float32(i / 4)
		bx := (24 + col*310) * sx
		by := (24 + row*360) * sy
		bw := 280 * sx
		bh := 320 * sy
		sc.AddShadow(scene.Shadow{
			Bounds: scene.Rect{X: bx, Y: by + 4*sy, W: bw, H: bh},
			Radii:  scene.UniformRadii(12 * sx),
			Blur:   12 * sx,
			Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.14},
		})
		sc.AddQuad(scene.Quad{
			Bounds:      scene.Rect{X: bx, Y: by, W: bw, H: bh},
			Fill:        scene.Color{R: 1, G: 1, B: 1, A: 1},
			BorderColor: scene.Color{R: 0.85, G: 0.87, B: 0.9, A: 1},
			BorderWidth: 1 * sx,
			Radii:       scene.UniformRadii(12 * sx),
		})
	}
	// ~300 quads
	for i := range 300 {
		col := float32(i % 20)
		row := float32(i / 20)
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: (30 + col*60) * sx, Y: (40 + row*48) * sy, W: 44 * sx, H: 24 * sy},
			Fill:   scene.Color{R: 0.2 + float32(i%5)*0.15, G: 0.45, B: 0.8, A: 0.22},
			Radii:  scene.UniformRadii(4 * sx),
		})
	}
	// 4 images
	for i := range 4 {
		sc.AddImage(scene.Image{
			Bounds:  scene.Rect{X: (40 + float32(i)*300) * sx, Y: 100 * sy, W: 160 * sx, H: 90 * sy},
			Src:     tile,
			Key:     uint64(1 + i),
			Version: 1,
			Radii:   scene.UniformRadii(8 * sx),
			Opacity: 0.95,
		})
	}
	// 3 layers
	for i := range 3 {
		lx := (60 + float32(i)*360) * sx
		ly := 460 * sy
		sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: lx, Y: ly, W: 220 * sx, H: 120 * sy}, Opacity: 0.85, Scale: 1})
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: lx, Y: ly, W: 220 * sx, H: 120 * sy},
			Fill:   scene.Color{R: 0.15, G: 0.55, B: 0.9, A: 0.75},
			Radii:  scene.UniformRadii(10 * sx),
		})
		sc.PopLayer()
	}
	// ~1,200 glyphs (hot cache after warmup)
	if len(para.Lines) > 0 {
		line := para.Lines[0]
		glyphs := 0
		for row := 0; glyphs < 1200; row++ {
			y := (60 + float32(row%30)*22) * sy
			for _, g := range line.Glyphs {
				if glyphs >= 1200 {
					break
				}
				sc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: 16 * sx},
					X:     (40+float32(row/30)*320)*sx + g.X,
					Y:     y,
					Color: scene.Color{R: 0.1, G: 0.12, B: 0.16, A: 0.95},
				})
				glyphs++
			}
		}
	}
	return &sc
}

func runSWRenderBench(b *testing.B, width, height int) {
	b.Helper()
	fs, err := text.NewFontSystem(text.Options{})
	if err != nil {
		b.Fatalf("text.NewFontSystem: %v", err)
	}
	raster := fs.NewGlyphRasterizer()
	defer raster.Close()
	r := swrender.New()
	sc := buildBenchScene(b, width, height, fs)
	if _, err := r.RenderImage(sc, raster); err != nil {
		b.Fatalf("warmup RenderImage: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := r.RenderImage(sc, raster); err != nil {
			b.Fatalf("RenderImage: %v", err)
		}
	}
}

func BenchmarkSWRender1280x800(b *testing.B) {
	runSWRenderBench(b, 1280, 800)
}

func BenchmarkSWRender2560x1600(b *testing.B) {
	runSWRenderBench(b, 2560, 1600)
}
