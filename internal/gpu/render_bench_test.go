//go:build !wasm && !android && !ios

package gpu

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

// BenchmarkRenderFrame submits the same display list to a persistent target.
// Both nested layers sample the same cached image and mask with different
// viewport slots. Glyph rasterization and initial uploads precede timing.
func BenchmarkRenderFrame(b *testing.B) {
	c := newTestContext(b)
	const width, height = 320, 240
	draw := benchmarkTarget(b, c, width, height)
	var frame scene.Scene
	frame.Reset(width, height, black)
	card := scene.Rect{X: 16, Y: 16, W: 288, H: 208}
	frame.AddShadow(scene.Shadow{Bounds: card, Radii: scene.UniformRadii(8), Blur: 12, Color: scene.Color{A: 0.6}})
	frame.AddQuad(scene.Quad{Bounds: card, Radii: scene.UniformRadii(8), Fill: white})
	frame.PushRoundedClip(card, scene.UniformRadii(8))
	raster := newFakeRaster()
	for i, letter := range "Render frame" {
		raster.solid(uint32(letter), 8, 12, 255)
		frame.AddGlyph(scene.Glyph{Key: key(uint32(letter)), X: float32(32 + 9*i), Y: 48, Color: black})
	}
	pixels, mask := patternImage(16, 16), coverageMask(16, 16)
	addContent := func(x, y float32) {
		frame.AddImage(scene.Image{Bounds: scene.Rect{X: x, Y: y, W: 32, H: 32}, Src: pixels, Key: 1, Opacity: 1})
		frame.AddMask(scene.Mask{X: x + 34, Y: y, Src: mask, Key: 2, Color: blue})
	}
	addContent(180, 32)
	frame.PushLayer(plainLayer(scene.Rect{X: 32, Y: 64, W: 240, H: 144}, 0.8))
	addContent(40, 72)
	frame.PushLayer(plainLayer(scene.Rect{X: 64, Y: 112, W: 144, H: 80}, 0.7))
	addContent(80, 128)
	frame.PopLayer()
	frame.PopLayer()
	frame.PopClip()

	for range 4 {
		draw(&frame, raster)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		draw(&frame, raster)
	}
	b.StopTimer()
}

// BenchmarkRenderBatchedGrid benchmarks a motion-like 200-tile grid with
// interleaved quads/glyphs, container clip, and 30 overlapping scale layers.
func BenchmarkRenderBatchedGrid(b *testing.B) {
	for _, tc := range []struct {
		name      string
		layered   bool
		unbatched bool
	}{
		{"batched_layered", true, false},
		{"unbatched_layered", true, true},
		{"batched_flat", false, false},
		{"unbatched_flat", false, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			prevBatch := disableBatching
			disableBatching = tc.unbatched
			defer func() { disableBatching = prevBatch }()

			c := newTestContext(b)
			const width, height = 1280, 800
			draw := benchmarkTarget(b, c, width, height)
			f := newFakeRaster()
			for r := rune('0'); r <= '9'; r++ {
				f.solid(uint32(r), 7, 10, 255)
			}
			f.solid('M', 8, 12, 255)
			var frame scene.Scene
			frame.Reset(width, height, black)
			for i := range 6 {
				frame.AddGlyph(scene.Glyph{Key: key('M'), X: float32(16 + i*9), Y: 28, Color: white})
			}
			for i := range 48 {
				frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(120 + i*6), Y: 16, W: 4, H: 20}, Fill: blue})
			}
			frame.PushRoundedClip(scene.Rect{X: 8, Y: 48, W: 1264, H: 740}, scene.UniformRadii(8))
			for i := range 200 {
				col, row := i%20, i/20
				x, y := float32(16+col*60), float32(56+row*44)
				layered := tc.layered && i < 30
				if layered {
					frame.PushLayer(scene.Layer{
						Bounds:  scene.Rect{X: x, Y: y, W: 56, H: 40},
						Opacity: 0.9, Scale: 0.75,
						Origin: scene.Point{X: x + 28, Y: y + 20},
					})
				}
				frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: 56, H: 40}, Radii: scene.UniformRadii(6), Fill: white})
				frame.AddGlyph(scene.Glyph{Key: key(uint32('0' + i%10)), X: x + 20, Y: y + 25, Color: black})
				frame.AddGlyph(scene.Glyph{Key: key(uint32('0' + (i/10)%10)), X: x + 28, Y: y + 25, Color: black})
				if layered {
					frame.PopLayer()
				}
			}
			frame.PopClip()

			for range 4 {
				draw(&frame, f)
				c.draw.WaitIdle()
			}
			before := c.Stats()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				draw(&frame, f)
				c.draw.WaitIdle()
			}
			b.StopTimer()
			after := c.Stats()
			b.ReportMetric(float64(after.Draws-before.Draws)/float64(b.N), "draws/op")
		})
	}
}

// BenchmarkRenderBatchedGridWebGPUTest measures batching draw and native call
// counts under webgputest without GPU driver variance.
func BenchmarkRenderBatchedGridWebGPUTest(b *testing.B) {
	for _, tc := range []struct {
		name      string
		layered   bool
		unbatched bool
	}{
		{"batched_layered", true, false},
		{"unbatched_layered", true, true},
		{"batched_flat", false, false},
		{"unbatched_flat", false, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			prevBatch := disableBatching
			disableBatching = tc.unbatched
			defer func() { disableBatching = prevBatch }()

			base := webgputest.New()
			base.Strict = true
			base.DiscardCalls = true
			d := &zeroAllocRecordDevice{Device: base}
			c, err := NewContext(d)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				c.Close()
				if len(base.Violations) > 0 {
					b.Errorf("device violations: %v", base.Violations)
				}
			})

			sc, f := buildMotionLikeScene(tc.layered)
			view := webgpu.TextureView(1)
			draw := func() {
				if err := c.prepare(sc, f, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
					b.Fatal(err)
				}
				enc := c.draw.CreateCommandEncoder()
				if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
					b.Fatal(err)
				}
				if err := c.submit(enc); err != nil {
					b.Fatal(err)
				}
				c.draw.ReleaseCommandEncoder(enc)
			}
			for range 4 {
				draw()
			}
			before := c.Stats()
			beforeCalls := d.callCount
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				draw()
			}
			b.StopTimer()
			after := c.Stats()
			b.ReportMetric(float64(after.Draws-before.Draws)/float64(b.N), "draws/op")
			b.ReportMetric(float64(d.callCount-beforeCalls)/float64(b.N), "calls/op")
		})
	}
}

// BenchmarkRenderNestedRoundedClips draws 2000 quads and 2000 glyphs under
// depth nested rounded clips with large distinct corners and waits for the
// GPU each frame. Past scene.MaxClipMaskDepth the content goes into segment
// layers. The fullchain variants turn the per-draw chain reduction off, so
// every instance evaluates the whole chain (the shader's worst case).
func BenchmarkRenderNestedRoundedClips(b *testing.B) {
	for _, full := range []bool{false, true} {
		prefix := ""
		if full {
			prefix = "fullchain/"
		}
		for _, depth := range []int{1, 3, 8, scene.MaxClipMaskDepth, scene.MaxClipMaskDepth + 1, 2*scene.MaxClipMaskDepth + 1} {
			b.Run(fmt.Sprintf("%sdepth=%d", prefix, depth), func(b *testing.B) {
				disableClipSkip = full
				defer func() { disableClipSkip = false }()
				c := newTestContext(b)
				const width, height = 1024, 768
				draw := benchmarkTarget(b, c, width, height)
				var frame scene.Scene
				frame.Reset(width, height, black)
				box := scene.Rect{X: 8, Y: 8, W: 960, H: 720}
				for i := range depth {
					frame.PushRoundedClip(box, [4]float32{180 + float32(i%17), 120 + float32(i%13), 180 + float32(i*3%19), 120 + float32(i*5%11)})
				}
				raster := newFakeRaster()
				raster.solid('A', 8, 12, 255)
				for i := range 2000 {
					col, row := float32(i%50), float32(i/50)
					frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16 + col*18, Y: 16 + row*17, W: 16, H: 14}, Fill: white, Radii: scene.UniformRadii(3)})
				}
				for i := range 2000 {
					col, row := float32(i%50), float32(i/50)
					frame.AddGlyph(scene.Glyph{Key: key('A'), X: 18 + col*18, Y: 28 + row*17, Color: blue})
				}
				for range depth {
					frame.PopClip()
				}
				for range 4 {
					draw(&frame, raster)
					c.draw.WaitIdle()
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					draw(&frame, raster)
					c.draw.WaitIdle()
				}
				b.StopTimer()
			})
		}
	}
}
