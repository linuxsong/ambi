//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
)

func TestCanvasDrawImageGPULinearAtlasNoBleed(t *testing.T) {
	atlasRGBA := image.NewRGBA(image.Rect(0, 0, 4, 4))
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	yellow := color.RGBA{R: 255, G: 255, A: 255}
	fillTile := func(x0, y0 int, c color.RGBA) {
		for y := y0; y < y0+2; y++ {
			for x := x0; x < x0+2; x++ {
				atlasRGBA.SetRGBA(x, y, c)
			}
		}
	}
	fillTile(0, 0, red)
	fillTile(2, 0, green)
	fillTile(0, 2, blue)
	fillTile(2, 2, yellow)
	atlas := NewImage(atlasRGBA)

	v := newView(func(*Cx) Element {
		return Div().Background(Black).Size(120).Child(
			Canvas(func(p *Painter) {
				p.DrawImage(atlas, Rect{10, 10, 40, 40}, DrawImageOptions{Source: Rect{0, 0, 2, 2}})
				p.DrawImage(atlas, Rect{60, 10, 40, 40}, DrawImageOptions{Source: Rect{2, 0, 2, 2}})
				p.DrawImage(atlas, Rect{10, 60, 40, 40}, DrawImageOptions{Source: Rect{0, 2, 2, 2}})
				p.DrawImage(atlas, Rect{60, 60, 40, 40}, DrawImageOptions{Source: Rect{2, 2, 2, 2}})
				// 1x1 sub-tile adjacent to green/blue/yellow blocks.
				p.DrawImage(atlas, Rect{102, 10, 14, 14}, DrawImageOptions{Source: Rect{1, 1, 1, 1}})
			}).Size(120),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, Scale: 1})
	defer h.Close()

	shot := renderHeadlessOffscreen(t, h)
	checkTile := func(ox, oy, w, ht int, want color.RGBA, label string, allow func(color.RGBA) bool) {
		t.Helper()
		for y := oy; y < oy+ht; y++ {
			for x := ox; x < ox+w; x++ {
				got := shot.RGBAAt(x, y)
				if !allow(got) {
					t.Fatalf("%s outer/corner bleed at (%d,%d): got %+v, want %+v", label, x, y, got, want)
				}
				if x > ox && x < ox+w-1 && y > oy && y < oy+ht-1 && got != want {
					t.Fatalf("%s interior mismatch at (%d,%d): got %+v, want %+v", label, x, y, got, want)
				}
			}
		}
	}
	checkTile(10, 10, 40, 40, red, "TL red", func(g color.RGBA) bool { return g.R > 0 && g.G == 0 && g.B == 0 })
	checkTile(60, 10, 40, 40, green, "TR green", func(g color.RGBA) bool { return g.G > 0 && g.R == 0 && g.B == 0 })
	checkTile(10, 60, 40, 40, blue, "BL blue", func(g color.RGBA) bool { return g.B > 0 && g.R == 0 && g.G == 0 })
	checkTile(60, 60, 40, 40, yellow, "BR yellow", func(g color.RGBA) bool { return g.R > 0 && g.G > 0 && g.B == 0 })
	checkTile(102, 10, 14, 14, red, "1x1 sub-tile red", func(g color.RGBA) bool { return g.R > 0 && g.G == 0 && g.B == 0 })
}

func TestCanvasDrawImageGPUNearestCheckerboard(t *testing.T) {
	boardRGBA := image.NewRGBA(image.Rect(0, 0, 2, 2))
	black := color.RGBA{A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	boardRGBA.SetRGBA(0, 0, black)
	boardRGBA.SetRGBA(1, 0, white)
	boardRGBA.SetRGBA(0, 1, white)
	boardRGBA.SetRGBA(1, 1, black)
	board := NewImage(boardRGBA)

	v := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			p.DrawImage(board, Rect{10, 10, 20, 20}, DrawImageOptions{Filter: FilterNearest})
		}).Size(40)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 40, Height: 40, Scale: 1})
	defer h.Close()

	shot := renderHeadlessOffscreen(t, h)
	for y := 10; y < 30; y++ {
		for x := 10; x < 30; x++ {
			got := shot.RGBAAt(x, y)
			want := black
			if (x >= 20) != (y >= 20) {
				want = white
			}
			if got != want {
				t.Fatalf("nearest pixel at (%d,%d) = %+v, want %+v (no gray interpolation)", x, y, got, want)
			}
		}
	}
}

func TestCanvasDrawImageGPUPartialOOBAndEnlargeUpdate(t *testing.T) {
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	img := NewImage(drawImageTestRGBA(4, 4, red))

	var src Value[Rect]
	src.Set(Rect{100, 100, 4, 4}) // initially completely OOB
	bg := RGB(0x102030)

	v := newView(func(cx *Cx) Element {
		s := src.Get(cx)
		return Div().Background(bg).Size(100).Child(
			Canvas(func(p *Painter) {
				p.DrawImage(img, Rect{10, 10, 80, 80}, DrawImageOptions{Source: s, Filter: FilterNearest})
			}).Size(100),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, Scale: 1})
	defer h.Close()

	bgRGBA := color.RGBA{R: 0x10, G: 0x20, B: 0x30, A: 255}
	shot0 := renderHeadlessOffscreen(t, h)
	if got := shot0.RGBAAt(50, 50); got != bgRGBA {
		t.Fatalf("OOB shot center = %+v, want background %+v", got, bgRGBA)
	}

	// Enlarge image via Update; subscription must trigger redraw and show green now.
	img.Update(drawImageTestRGBA(120, 120, green))
	h.Settle()
	shot1 := renderHeadlessOffscreen(t, h)
	if got := shot1.RGBAAt(50, 50); got != green {
		t.Fatalf("after enlarging Update center = %+v, want %+v", got, green)
	}

	// Partial OOB: 4x4 red source mapped with Source {-2,-2,8,8} -> dst {10,10,80,80}.
	// Center [30,70)x[30,70) must be red; cropped-out ring [15,25) must remain bgRGBA (no stretch).
	img.Update(drawImageTestRGBA(4, 4, red))
	h.do(func() { src.Set(Rect{-2, -2, 8, 8}) })
	h.Settle()
	shot2 := renderHeadlessOffscreen(t, h)
	if got := shot2.RGBAAt(50, 50); got != red {
		t.Fatalf("partial OOB inside mapped region = %+v, want red %+v", got, red)
	}
	if got := shot2.RGBAAt(18, 50); got != bgRGBA {
		t.Fatalf("partial OOB outside cropped left region = %+v, want bg %+v (must not stretch)", got, bgRGBA)
	}
	if got := shot2.RGBAAt(82, 50); got != bgRGBA {
		t.Fatalf("partial OOB outside cropped right region = %+v, want bg %+v (must not stretch)", got, bgRGBA)
	}
}

func TestCanvasDrawImageGPUAffineMirrorAndRotatedClip(t *testing.T) {
	// 2x1 horizontal split: left=red, right=blue.
	splitRGBA := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	splitRGBA.SetRGBA(0, 0, red)
	splitRGBA.SetRGBA(1, 0, blue)
	split := NewImage(splitRGBA)
	clipTarget := NewImage(drawImageTestRGBA(4, 4, color.RGBA{G: 255, A: 255}))

	// 2x2 black/white checkerboard for FilterNearest inside rotated ClipRect.
	boardRGBA := image.NewRGBA(image.Rect(0, 0, 2, 2))
	black := color.RGBA{A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	boardRGBA.SetRGBA(0, 0, black)
	boardRGBA.SetRGBA(1, 0, white)
	boardRGBA.SetRGBA(0, 1, white)
	boardRGBA.SetRGBA(1, 1, black)
	board := NewImage(boardRGBA)

	bg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	v := newView(func(*Cx) Element {
		return Div().Background(White).Size(200).Child(
			Canvas(func(p *Painter) {
				// 1. Horizontal negative-scale mirror at [10,50) x [10,50).
				p.Save()
				p.Translate(50, 10)
				p.Scale(-1, 1)
				p.DrawImage(split, Rect{0, 0, 40, 40}, DrawImageOptions{Filter: FilterNearest})
				p.Restore()

				// 2. GPU rotated 45-deg DrawImage (no ClipRect -> GPU affine shader).
				p.Save()
				p.Translate(40, 110)
				p.Rotate(math.Pi / 4)
				p.DrawImage(clipTarget, Rect{-15, -15, 30, 30})
				p.Restore()

				// 3. Rotated 45-deg diamond ClipRect around (110, 60) over a large DrawImage.
				// Pixels inside diamond are clipTarget color; AABB corners outside diamond remain White.
				p.Save()
				p.Translate(110, 60)
				p.Rotate(math.Pi / 4)
				p.ClipRect(-20, -20, 40, 40, func() {
					p.DrawImage(clipTarget, Rect{-60, -60, 120, 120}, DrawImageOptions{Filter: FilterNearest})
				})
				p.Restore()

				// 4. FilterNearest inside rotated ClipRect verifies CPU clipped nearest fallback.
				p.Save()
				p.Translate(150, 140)
				p.Rotate(math.Pi / 6)
				p.ClipRect(-16, -16, 32, 32, func() {
					p.Rotate(-math.Pi / 6) // unrotate image inside rotated clip so grid aligns to screen
					p.DrawImage(board, Rect{-20, -20, 40, 40}, DrawImageOptions{Filter: FilterNearest})
				})
				p.Restore()
			}).Size(200),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, Scale: 1})
	defer h.Close()

	shot := renderHeadlessOffscreen(t, h)
	// Mirrored left half must be blue, right half red.
	if got := shot.RGBAAt(20, 30); got != blue {
		t.Fatalf("mirrored left = %+v, want blue %+v", got, blue)
	}
	if got := shot.RGBAAt(40, 30); got != red {
		t.Fatalf("mirrored right = %+v, want red %+v", got, red)
	}

	// GPU rotated 45-deg green square centered at (40, 110) with half-diagonal ~21.2:
	// center (40, 110) and vertex (40, 128) are green; AABB corner (53, 97) is outside diamond edges (13+13=26 > 21.2).
	green := color.RGBA{G: 255, A: 255}
	if got := shot.RGBAAt(40, 110); got != green {
		t.Fatalf("GPU rotated center (40,110) = %+v, want green", got)
	}
	if got := shot.RGBAAt(40, 128); got != green {
		t.Fatalf("GPU rotated vertex (40,128) = %+v, want green", got)
	}
	if got := shot.RGBAAt(53, 97); got != bg {
		t.Fatalf("GPU rotated AABB corner (53,97) = %+v, want bg %+v", got, bg)
	}

	// Inside 45-deg diamond clip centered at (110, 60) with half-diagonal ~28.28:
	if got := shot.RGBAAt(110, 60); got != green {
		t.Fatalf("inside rotated ClipRect = %+v, want green", got)
	}
	if got := shot.RGBAAt(132, 38); got != bg {
		t.Fatalf("diamond AABB corner (132,38) was NOT clipped by rotated ClipRect polygon: got %+v, want %+v", got, bg)
	}
	if got := shot.RGBAAt(130, 60); got != green {
		t.Fatalf("diamond axis point (130,60) = %+v, want green", got)
	}

	// FilterNearest checkerboard inside rotated ClipRect: quadrants around (150, 140) are crisp black/white.
	if got := shot.RGBAAt(145, 135); got != black {
		t.Fatalf("rotated clip nearest TL = %+v, want black", got)
	}
	if got := shot.RGBAAt(155, 135); got != white {
		t.Fatalf("rotated clip nearest TR = %+v, want white", got)
	}

	// Updating clipTarget must invalidate pathCache too and repaint rotated ClipRect cleanly.
	purple := color.RGBA{R: 180, B: 220, A: 255}
	clipTarget.Update(drawImageTestRGBA(4, 4, purple))
	h.Settle()
	shot2 := renderHeadlessOffscreen(t, h)
	if got := shot2.RGBAAt(110, 60); got != purple {
		t.Fatalf("after Update inside rotated ClipRect = %+v, want purple %+v", got, purple)
	}
	if got := shot2.RGBAAt(40, 110); got != purple {
		t.Fatalf("after Update GPU rotated = %+v, want purple %+v", got, purple)
	}
}

func TestCanvasDrawImageGPUAtlasBatching100Tiles(t *testing.T) {
	// 40x40 atlas containing 10x10 uniquely colored 4x4 source tiles.
	atlasRGBA := image.NewRGBA(image.Rect(0, 0, 40, 40))
	tileColor := func(col, row int) color.RGBA {
		return color.RGBA{
			R: uint8(15 + col*24),
			G: uint8(15 + row*24),
			B: uint8(50 + ((col*3 + row) % 5 * 40)),
			A: 255,
		}
	}
	for row := range 10 {
		for col := range 10 {
			c := tileColor(col, row)
			for dy := range 4 {
				for dx := range 4 {
					atlasRGBA.SetRGBA(col*4+dx, row*4+dy, c)
				}
			}
		}
	}
	atlas := NewImage(atlasRGBA)

	// Dedicated 12x4 atlas for distinguishable overlapping Linear -> Nearest -> Linear draw order verification.
	mixRGBA := image.NewRGBA(image.Rect(0, 0, 12, 4))
	fillMix := func(x0 int, col color.RGBA) {
		for y := range 4 {
			for x := x0; x < x0+4; x++ {
				mixRGBA.SetRGBA(x, y, col)
			}
		}
	}
	fillMix(0, color.RGBA{R: 255, A: 255})
	fillMix(4, color.RGBA{G: 128, A: 128})
	fillMix(8, color.RGBA{B: 128, A: 128})
	mixAtlas := NewImage(mixRGBA)

	var useMixed Value[bool]
	useMixed.Set(false)

	v := newView(func(cx *Cx) Element {
		mixed := useMixed.Get(cx)
		// Keep Div without Bg so DrawImage batches represent the only GPU draw calls.
		return Canvas(func(p *Painter) {
			if !mixed {
				for i := range 100 {
					col := float32(i % 10)
					row := float32(i / 10)
					sx := float32(int(col) * 4)
					sy := float32(int(row) * 4)
					p.DrawImage(atlas, Rect{col * 28, row * 28, 24, 24}, DrawImageOptions{Source: Rect{sx, sy, 4, 4}})
				}
				return
			}
			// Overlapping Linear -> Nearest -> Linear sequence must split into 3 draws in order.
			p.DrawImage(mixAtlas, Rect{10, 10, 50, 50}, DrawImageOptions{Source: Rect{0, 0, 4, 4}, Filter: FilterLinear})
			p.DrawImage(mixAtlas, Rect{25, 25, 50, 50}, DrawImageOptions{Source: Rect{4, 0, 4, 4}, Filter: FilterNearest})
			p.DrawImage(mixAtlas, Rect{40, 40, 50, 50}, DrawImageOptions{Source: Rect{8, 0, 4, 4}, Filter: FilterLinear})
		}).Size(300)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, Scale: 1})
	defer h.Close()

	// Frame 1: first upload (ImageUploads == 1) and single batched Draw Call (Draws == 1).
	shot1 := renderHeadlessOffscreen(t, h)
	var statsAfter1 gpu.Stats
	h.Run(func(a *App) {
		c := a.offscreen.(*gpu.Context)
		statsAfter1 = c.Stats()
		if statsAfter1.ImageUploads != 1 || statsAfter1.Draws != 1 {
			t.Fatalf("100 atlas tiles frame 1: ImageUploads=%d Draws=%d, want 1 upload & 1 draw",
				statsAfter1.ImageUploads, statsAfter1.Draws)
		}
	})
	for _, sample := range [][2]int{{0, 0}, {3, 7}, {9, 9}} {
		col, row := sample[0], sample[1]
		want := tileColor(col, row)
		if got := shot1.RGBAAt(col*28+12, row*28+12); got != want {
			t.Fatalf("10x10 tile (%d,%d) pixel = %+v, want %+v", col, row, got, want)
		}
	}

	// Frame 2: same cached image uploads 0 times and still renders in 1 Draw Call.
	_ = renderHeadlessOffscreen(t, h)
	h.Run(func(a *App) {
		c := a.offscreen.(*gpu.Context)
		statsAfter2 := c.Stats()
		if dUploads := statsAfter2.ImageUploads - statsAfter1.ImageUploads; dUploads != 0 {
			t.Fatalf("frame 2 ImageUploads = %d, want 0", dUploads)
		}
		if dDraws := statsAfter2.Draws - statsAfter1.Draws; dDraws != 1 {
			t.Fatalf("frame 2 Draws = %d, want 1", dDraws)
		}
		statsAfter1 = statsAfter2
	})

	// Interleaving FilterNearest with overlap splits draw calls into 3 and preserves paint order.
	h.do(func() { useMixed.Set(true) })
	h.Settle()
	shotMixed := renderHeadlessOffscreen(t, h)
	h.Run(func(a *App) {
		c := a.offscreen.(*gpu.Context)
		statsAfter3 := c.Stats()
		if dUploads := statsAfter3.ImageUploads - statsAfter1.ImageUploads; dUploads != 1 {
			t.Fatalf("mixed filter frame ImageUploads = %d, want 1 (mixAtlas first upload)", dUploads)
		}
		if dDraws := statsAfter3.Draws - statsAfter1.Draws; dDraws != 3 {
			t.Fatalf("mixed Linear->Nearest->Linear Draws = %d, want 3", dDraws)
		}
		statsAfter1 = statsAfter3
	})
	// Second mixed frame must upload 0 times and still issue 3 draws.
	_ = renderHeadlessOffscreen(t, h)
	h.Run(func(a *App) {
		c := a.offscreen.(*gpu.Context)
		statsAfter4 := c.Stats()
		if dUploads := statsAfter4.ImageUploads - statsAfter1.ImageUploads; dUploads != 0 {
			t.Fatalf("mixed filter repeat frame ImageUploads = %d, want 0", dUploads)
		}
		if dDraws := statsAfter4.Draws - statsAfter1.Draws; dDraws != 3 {
			t.Fatalf("mixed Linear->Nearest->Linear repeat Draws = %d, want 3", dDraws)
		}
	})
	if got := shotMixed.RGBAAt(15, 15); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("mixed layer 1 only (15,15) = %+v, want red", got)
	}
	l12 := shotMixed.RGBAAt(30, 30)
	if l12.R < 110 || l12.R > 145 || l12.G < 110 || l12.G > 145 || l12.B != 0 {
		t.Fatalf("mixed layers 1+2 (30,30) = %+v, want ~{127,128,0,255}", l12)
	}
	l123 := shotMixed.RGBAAt(50, 50)
	if l123.R < 45 || l123.R > 85 || l123.G < 45 || l123.G > 85 || l123.B < 110 || l123.B > 145 {
		t.Fatalf("mixed layers 1+2+3 (50,50) = %+v, want ~{63,64,128,255}", l123)
	}
}

func TestCanvasDrawImageGPUShrinkRotatedClipParity(t *testing.T) {
	// High-frequency 1px RGB stripes (18x18): 1/3 horizontal minification & anisotropic scale
	// under rotated ClipRect (CPU fallback) must match GPU affine pixel-center sampling,
	// without averaging stripes into gray, for both FilterLinear and FilterNearest.
	stripesRGBA := image.NewRGBA(image.Rect(0, 0, 18, 18))
	pal := [3]color.RGBA{
		{R: 255, A: 255},
		{G: 255, A: 255},
		{B: 255, A: 255},
	}
	for y := range 18 {
		for x := range 18 {
			stripesRGBA.SetRGBA(x, y, pal[x%3])
		}
	}
	stripes := NewImage(stripesRGBA)

	for _, filter := range []ImageFilter{FilterLinear, FilterNearest} {
		v := newView(func(*Cx) Element {
			return Div().Background(Black).Size(200).Child(
				Canvas(func(p *Painter) {
					// Left: unclipped GPU affine path at (40, 50).
					p.Save()
					p.Translate(40, 50)
					p.Rotate(math.Pi / 6)
					p.DrawImage(stripes, Rect{-3, -18, 6, 36}, DrawImageOptions{Filter: filter})
					p.Restore()

					// Right: identical affine transform + rotated ClipRect (CPU fallback) at (130, 50).
					p.Save()
					p.Translate(130, 50)
					p.Rotate(math.Pi / 6)
					p.ClipRect(-20, -25, 40, 50, func() {
						p.DrawImage(stripes, Rect{-3, -18, 6, 36}, DrawImageOptions{Filter: filter})
					})
					p.Restore()
				}).Size(200),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, Scale: 1})
		shot := renderHeadlessOffscreen(t, h)
		h.Close()

		// Compare interior region corresponding to the same local coordinates around centers (40,50) and (130,50).
		for dy := -2; dy <= 2; dy++ {
			for dx := -1; dx <= 1; dx++ {
				gpuPx := shot.RGBAAt(40+dx, 50+dy)
				cpuPx := shot.RGBAAt(130+dx, 50+dy)
				dr := max(int(gpuPx.R)-int(cpuPx.R), int(cpuPx.R)-int(gpuPx.R))
				dg := max(int(gpuPx.G)-int(cpuPx.G), int(cpuPx.G)-int(gpuPx.G))
				db := max(int(gpuPx.B)-int(cpuPx.B), int(cpuPx.B)-int(gpuPx.B))
				if dr > 4 || dg > 4 || db > 4 {
					t.Fatalf("filter=%v offset (%d,%d): GPU=%+v CPU-clipped=%+v diverge",
						filter, dx, dy, gpuPx, cpuPx)
				}
				if cpuPx.R > 60 && cpuPx.G > 60 && cpuPx.B > 60 {
					t.Fatalf("filter=%v offset (%d,%d): CPU-clipped averaged stripes to gray %+v",
						filter, dx, dy, cpuPx)
				}
			}
		}
	}
}
