//go:build darwin && arm64 && !ios

package gpu

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func runMetalMultiSlotBenchmark(b *testing.B, k, width, height int, frame *scene.Scene, raster scene.GlyphRasterizer, check func(*Context)) {
	b.Helper()
	c, _ := newMetalContextWithInFlight(b, k)
	draw := benchmarkTarget(b, c, width, height)
	for range max(4, k) {
		draw(frame, raster)
	}
	if check != nil {
		check(c)
	}
	c.draw.WaitIdle()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		draw(frame, raster)
	}
	b.StopTimer()
	c.draw.WaitIdle()
}

// BenchmarkMetalRenderFrameMultiSlot measures continuous native Metal frame
// submissions without per-frame WaitIdle across queue depths K=1, 3, and 4.
func BenchmarkMetalRenderFrameMultiSlot(b *testing.B) {
	const width, height = 320, 240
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

	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			runMetalMultiSlotBenchmark(b, k, width, height, &frame, raster, nil)
		})
	}
}

// BenchmarkMetalLayerCompositeMultiSlot measures continuous native Metal
// submissions with compositing layers and layer viewport uniform uploads
// without per-frame WaitIdle across queue depths K=1, 3, and 4.
func BenchmarkMetalLayerCompositeMultiSlot(b *testing.B) {
	frame, raster := buildMotionLikeScene(true)
	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			runMetalMultiSlotBenchmark(b, k, frame.Width, frame.Height, frame, raster, func(c *Context) {
				if len(c.pages) == 0 {
					b.Fatal("expected active layer pages")
				}
			})
		})
	}
}

// BenchmarkMetalRoundedClipMultiSlot measures continuous native Metal
// submissions of a 200-tile grid with active rounded clip mask table uploads
// without per-frame WaitIdle across queue depths K=1, 3, and 4.
func BenchmarkMetalRoundedClipMultiSlot(b *testing.B) {
	const width, height = 1280, 800
	raster := newFakeRaster()
	for r := rune('0'); r <= '9'; r++ {
		raster.solid(uint32(r), 7, 10, 255)
	}
	raster.solid('M', 8, 12, 255)

	var frame scene.Scene
	frame.Reset(width, height, black)
	for i := range 6 {
		frame.AddGlyph(scene.Glyph{Key: key('M'), X: float32(16 + i*9), Y: 28, Color: white})
	}
	for i := range 48 {
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(120 + i*6), Y: 16, W: 4, H: 20}, Fill: blue})
	}
	frame.PushRoundedClip(scene.Rect{X: 8, Y: 48, W: 1264, H: 740}, scene.UniformRadii(24))
	for i := range 200 {
		col, row := i%20, i/20
		x, y := float32(16+col*60), float32(56+row*44)
		clipped := i%5 == 0
		if clipped {
			frame.PushRoundedClip(scene.Rect{X: x, Y: y, W: 56, H: 40}, scene.UniformRadii(10))
		}
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: 56, H: 40}, Radii: scene.UniformRadii(6), Fill: white})
		frame.AddGlyph(scene.Glyph{Key: key(uint32('0' + i%10)), X: x + 20, Y: y + 25, Color: black})
		frame.AddGlyph(scene.Glyph{Key: key(uint32('0' + (i/10)%10)), X: x + 28, Y: y + 25, Color: black})
		if clipped {
			frame.PopClip()
		}
	}
	frame.PopClip()

	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			runMetalMultiSlotBenchmark(b, k, width, height, &frame, raster, func(c *Context) {
				if len(c.clipMasks) == 0 {
					b.Fatal("expected active clip masks")
				}
			})
		})
	}
}
