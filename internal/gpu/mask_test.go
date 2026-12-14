//go:build !wasm && !android && !ios

package gpu

import (
	"image"
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestRenderMasks(t *testing.T) {
	c := newTestContext(t)
	src := coverageMask(10, 6)
	// A sub-image: Rect does not start at 0 and Stride exceeds the width.
	big := coverageMask(12, 12)
	sub := big.SubImage(image.Rect(2, 3, 9, 8)).(*image.Alpha)
	col := scene.Color{R: 1, G: 0.5, A: 0.8}
	sc := maskScene(
		scene.Mask{X: 10.4, Y: 20.6, Src: src, Key: 1, Color: col}, // drawn at 10, 21
		scene.Mask{X: 30, Y: 40, Src: sub, Key: 2, Color: scene.Color{G: 1, B: 1, A: 1}},
	)
	before := c.Stats()
	img := render(t, c, sc, nil)
	s := c.Stats()
	if s.MaskUploads-before.MaskUploads != 2 || s.MaskBytes-before.MaskBytes != 10*6+7*5 || s.Draws-before.Draws != 1 || s.MasksCached != 2 || s.MaskPages != 1 {
		t.Errorf("uploads %d bytes %d draws %d cached %d pages %d", s.MaskUploads-before.MaskUploads,
			s.MaskBytes-before.MaskBytes, s.Draws-before.Draws, s.MasksCached, s.MaskPages)
	}
	over := func(c scene.Color, cov uint8) color.RGBA {
		a := c.A * float32(cov) / 255
		return rgba(scene.Color{R: c.R * a, G: c.G * a, B: c.B * a, A: 1})
	}
	for y := range 64 {
		for x := range 64 {
			want := rgba(black)
			switch {
			case x >= 10 && x < 20 && y >= 21 && y < 27:
				want = over(col, src.AlphaAt(x-10, y-21).A)
			case x >= 30 && x < 37 && y >= 40 && y < 45:
				want = over(scene.Color{G: 1, B: 1, A: 1}, sub.AlphaAt(x-30+2, y-40+3).A)
			}
			if got := img.RGBAAt(x, y); !near(got, want, 1) {
				t.Errorf("pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}

	// Cached keys are not uploaded again, and the same key twice in a frame
	// uploads once.
	again := maskScene(scene.Mask{X: 0, Y: 0, Src: src, Key: 1, Color: col}, scene.Mask{X: 40, Y: 0, Src: src, Key: 3, Color: col}, scene.Mask{X: 50, Y: 10, Src: src, Key: 3, Color: col})
	img = render(t, c, again, nil)
	if s2 := c.Stats(); s2.MaskUploads-s.MaskUploads != 1 {
		t.Errorf("second frame uploaded %d masks, want 1", s2.MaskUploads-s.MaskUploads)
	}
	expect(t, img, 1, map[[2]int]color.RGBA{{9, 5}: over(col, src.AlphaAt(9, 5).A), {59, 15}: over(col, src.AlphaAt(9, 5).A)})

	// Unknown keys without pixels and oversized masks fail the frame; the
	// Context stays usable.
	if _, err := c.RenderImage(&scene.Scene{Width: 4, Height: 4, Masks: []scene.Mask{{Key: 99, Color: col}}, Cmds: []scene.Cmd{{Kind: scene.CmdMasks, End: 1}}}, nil); err == nil {
		t.Error("uncached key without pixels: no error")
	}
	if _, err := c.RenderImage(maskScene(scene.Mask{Src: image.NewAlpha(image.Rect(0, 0, scene.MaskSize+1, 1)), Key: 98, Color: col}), nil); err == nil {
		t.Error("oversized mask: no error")
	}
	render(t, c, maskScene(scene.Mask{Src: src, Key: 1, Color: col}), nil)
}

// TestMaskPixelsAfterSlotReuse samples both a cached mask and a replacement.
func TestMaskPixelsAfterSlotReuse(t *testing.T) {
	c := newTestContext(t)
	c.maskCache.budget, c.maskCache.max = 1, 2
	dot := image.NewAlpha(image.Rect(0, 0, 1, 1))
	dot.Pix[0] = 255
	keys := func(from, to int) *scene.Scene {
		sc := maskScene()
		for k := from; k < to; k++ {
			sc.AddMask(scene.Mask{X: float32(k % 64), Y: float32(k / 64 % 64), Src: dot, Key: uint64(k), Color: white})
		}
		return sc
	}
	// Fill two pages, evict old slots and draw into their replacements.
	for _, frame := range []*scene.Scene{keys(0, maskPageSlots), keys(maskPageSlots, maskPageSlots+4), keys(0, maskPageSlots+1), keys(0, 1)} {
		render(t, c, frame, nil)
	}
	// Masks keep their pixels across slot reuse.
	ink := image.NewAlpha(image.Rect(0, 0, 2, 2))
	copy(ink.Pix, []byte{255, 128, 64, 0})
	img := render(t, c, maskScene(scene.Mask{X: 4, Y: 4, Src: ink, Key: 1 << 40, Color: white}, scene.Mask{X: 8, Y: 4, Src: dot, Key: 0, Color: white}), nil)
	expect(t, img, 1, map[[2]int]color.RGBA{{4, 4}: gray(255), {5, 4}: gray(128), {4, 5}: gray(64), {5, 5}: gray(0), {8, 4}: gray(255)})
}
