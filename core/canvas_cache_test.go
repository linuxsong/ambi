package core

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestPathCacheTwoTierEvictionADR119(t *testing.T) {
	t.Run("grid_release_on_budget_and_idle_while_retaining_masks_plus_rebuild", func(t *testing.T) {
		// Large curved path spanning multiple 64x64 tiles so we can expose a subset
		// first (leaving cold tiles), hit hot cache, trigger geometry release, then
		// expose a new tile to trigger geometry rebuild.
		clipW := NewState(float32(70))
		bg := NewState(RGB(0x101010))
		largePath := NewPath().
			MoveTo(4, 4).
			CubicTo(120, 20, 220, 140, 250, 250).
			LineTo(4, 250).
			Close()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  260,
			Height: 260,
			Root: Column(
				Div().Style(NewStyle().Width(20).Height(4).Build()).Paint(PaintBindings{Background: bg}),
				Canvas(func(p *Painter) {
					p.ClipRect(0, 0, clipW.Get(p), 256, func() {
						p.FillPath(largePath, RGB(0x2266cc))
					})
				}).Style(NewStyle().Width(260).Height(256).Build()),
			),
		})
		defer hc.Close()

		c := hc.win.pipeline.paths
		if c == nil || len(c.entries) != 1 {
			t.Fatalf("expected 1 pathCache entry, got %v", c)
		}
		var entry *pathEntry
		for _, e := range c.entries {
			entry = e
		}
		if !entry.hasGeometry() || entry.gridSize <= 0 {
			t.Fatalf("expected live regenerable Tiles geometry on partial rasterization, gridSize=%d hasGeom=%v", entry.gridSize, entry.hasGeometry())
		}
		initialGridUsed := entry.gridUsed

		// Frame 2: hot tile cache hit (n == 0) must NOT refresh gridUsed!
		// Set gridBudget = 1 byte so overBudget triggers on the very same frame even though e.used == c.frame.
		c.gridBudget = 1
		bg.Set(RGB(0x202020))
		hc.Frame()
		if entry.gridUsed != initialGridUsed {
			t.Fatalf("hot tile hit must not refresh gridUsed: got %d want %d", entry.gridUsed, initialGridUsed)
		}
		if entry.hasGeometry() || c.gridReleases == 0 {
			t.Fatalf("ADR-119 over-budget geometry release did not fire on hot-hit frame: hasGeom=%v releases=%d gridBytes=%d", entry.hasGeometry(), c.gridReleases, c.gridBytes)
		}
		if entry.pixelSize <= 0 || len(c.entries) != 1 {
			t.Fatalf("finished A8 tile masks must be retained after geometry release: pixelSize=%d entries=%d", entry.pixelSize, len(c.entries))
		}

		// Frame 3: widen clip to expose unrasterized tiles -> triggers DrawOrRebuild rebuild + touchGrid + resize.
		c.gridBudget = pathCacheGridBudget
		c.gridMaxIdle = 2
		rastersBefore := hc.Counters().PathRasterizations
		rebuildsBefore := c.gridRebuilds
		clipW.Set(180)
		hc.Frame()
		if c.gridRebuilds <= rebuildsBefore {
			t.Fatalf("exposing cold tiles after ReleaseGeometry did not rebuild geometry: rebuilds=%d", c.gridRebuilds)
		}
		if hc.Counters().PathRasterizations <= rastersBefore {
			t.Fatalf("exposing cold tiles did not increment PathRasterizations: %d -> %d", rastersBefore, hc.Counters().PathRasterizations)
		}
		// Still partial (clipW=180 < 256): geometry remains alive until gridMaxIdle frames pass without cold rasterization.
		if entry.hasGeometry() {
			releasesBefore := c.gridReleases
			for i := range 3 {
				bg.Set(RGB(uint32(0x303030 + i)))
				hc.Frame()
			}
			if c.gridReleases <= releasesBefore || entry.hasGeometry() {
				t.Fatalf("gridMaxIdle did not release idle geometry: releases %d->%d hasGeom=%v", releasesBefore, c.gridReleases, entry.hasGeometry())
			}
		}
	})

	t.Run("pixel_eviction_via_real_swaps_and_clearEmptyFrame_advances_once", func(t *testing.T) {
		showPath := NewState(true)
		showRoot := NewState(true)
		bg := NewState(RGB(0x111111))

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				if !showRoot.Get(cx) {
					return nil
				}
				return Column(
					Div().Style(NewStyle().Width(20).Height(10).Build()).Paint(PaintBindings{Background: bg}),
					Canvas(func(p *Painter) {
						if showPath.Get(p) {
							p.FillPath(NewPath().MoveTo(10, 10).CubicTo(40, 5, 80, 90, 110, 110).LineTo(10, 110).Close(), RGB(0x4488cc))
						}
					}).Style(NewStyle().Width(140).Height(140).Build()),
				)
			}),
		})
		defer hc.Close()

		c := hc.win.pipeline.paths
		if c == nil || len(c.entries) != 1 {
			t.Fatalf("expected 1 cached path entry")
		}
		c.maxIdle = 2
		c.pixelBudget = pathCacheBudget

		// Stop drawing the path, then drive real repaint swaps via unrelated Div background.
		showPath.Set(false)
		hc.Frame()
		for i := range 4 {
			bg.Set(RGB(uint32(0x222222 + i)))
			hc.Frame()
		}
		if c.evictions == 0 || len(c.entries) != 0 {
			t.Fatalf("pixel idle eviction did not fire on real swaps: evictions=%d entries=%d", c.evictions, len(c.entries))
		}

		// Re-populate path, then set pixelBudget = 1 and drive a swap without drawing the path to test budget eviction.
		showPath.Set(true)
		hc.Frame()
		if len(c.entries) != 1 {
			t.Fatalf("expected repopulated path entry, got %d", len(c.entries))
		}
		c.maxIdle = 600
		c.pixelBudget = 1
		evBefore := c.evictions
		showPath.Set(false)
		hc.Frame()
		if c.evictions <= evBefore || len(c.entries) != 0 {
			t.Fatalf("pixelBudget eviction did not fire: evictions %d->%d entries=%d", evBefore, c.evictions, len(c.entries))
		}

		// Independent clearEmptyFrame verification: real clear (needClear==true) advances paths.frame by 1;
		// subsequent unchanged empty frame (needClear==false) must NOT advance paths.frame.
		showPath.Set(true)
		hc.Frame()
		c.maxIdle = 0
		c.pixelBudget = pathCacheBudget
		frameBeforeEmpty := c.frame
		showRoot.Set(false)
		hc.Frame()
		if c.frame != frameBeforeEmpty+1 {
			t.Fatalf("real clearEmptyFrame swap must advance paths.frame by 1: %d -> %d", frameBeforeEmpty, c.frame)
		}
		// Unchanged empty frame: needClear==false -> must not advance paths.frame.
		hc.Frame()
		if c.frame != frameBeforeEmpty+1 {
			t.Fatalf("unchanged empty frame must not advance paths.frame: got %d want %d", c.frame, frameBeforeEmpty+1)
		}
	})

	t.Run("failed_unswapped_frame_does_not_advance_pathCache_frame", func(t *testing.T) {
		boom := NewState(false)
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  120,
			Height: 120,
			Root: Canvas(func(p *Painter) {
				p.FillPath(NewPath().MoveTo(5, 5).LineTo(60, 10).LineTo(20, 60).Close(), RGB(0x229944))
				if boom.Get(p) {
					panic("abort-before-swap")
				}
			}).Style(NewStyle().Width(100).Height(100).Build()),
		})
		defer hc.Close()
		frameBefore := hc.win.pipeline.paths.frame
		boom.Set(true)
		if !recoverPanic(func() { hc.Frame() }) {
			t.Fatal("expected panic")
		}
		if hc.win.pipeline.paths.frame != frameBefore {
			t.Fatalf("failed unswapped frame must not advance paths.frame: %d -> %d", frameBefore, hc.win.pipeline.paths.frame)
		}
	})
}

func TestCanvasPathRasterizationsFourExactSitesAndHashDeterminism(t *testing.T) {
	img := NewImage(makeTestRGBA(12, 12, 77))
	mode := NewState("quad")
	bg := NewState(RGB(0x101010))
	mutablePath := NewPath().MoveTo(5, 5).LineTo(45, 10).LineTo(15, 45).Close()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                220,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			Div().Style(NewStyle().Width(10).Height(4).Build()).Paint(PaintBindings{Background: bg}),
			Canvas(func(p *Painter) {
				switch mode.Get(p) {
				case "quad":
					// Axis-aligned Quad fast path: 0 PathRasterizations.
					p.FillRect(4, 4, 40, 20, RGB(0xcc2222))
					p.FillRoundedRect(50, 4, 40, 20, 4, RGB(0x22cc22))
					p.FillCircle(110, 14, 10, RGB(0x2222cc))
					p.StrokeLine(4, 30, 60, 30, Stroke{Width: 2}, RGB(0xffffff))
				case "tile":
					// Site 1: coverage tiles miss.
					p.FillPath(mutablePath, RGB(0x3377cc))
				case "grad":
					// Site 2: full-image radial / 3-stop gradient miss.
					rg := RadialGradient(50, 50, 40, Stop(0, RGB(0xff0000)), Stop(0.5, RGB(0x00ff00)), Stop(1, RGB(0x0000ff)))
					p.FillRect(10, 10, 80, 80, rg)
				case "clip_img":
					// Site 3: rotated polygon-clipped DrawImage miss.
					p.Save()
					p.Translate(60, 60)
					p.Rotate(0.4)
					p.ClipRect(-30, -30, 60, 60, func() {
						p.DrawImage(img, Rect{X: -25, Y: -25, Width: 50, Height: 50})
					})
					p.Restore()
				case "affine_text":
					// Site 4: anisotropic affine / clipped text miss.
					p.Save()
					p.Scale(1.8, 0.9)
					p.DrawText(10, 40, "SkewText", TextStyle{Size: 16})
					p.Restore()
				case "neg_zero":
					negZ := float32(math.Copysign(0, -1))
					p.Save()
					p.Translate(negZ, negZ)
					p.FillPath(mutablePath, RGB(0x3377cc))
					p.Restore()
				}
			}).Style(NewStyle().Width(200).Height(160).Build()),
		),
	})
	defer hc.Close()

	// Quad fast path: strictly 0 PathRasterizations.
	if got := hc.Counters().PathRasterizations; got != 0 {
		t.Fatalf("Quad fast path PathRasterizations = %d, want 0", got)
	}

	// Site 1: tile miss increments, repeat hit stays 0.
	mode.Set("tile")
	hc.Frame()
	rTile := hc.Counters().PathRasterizations
	if rTile == 0 {
		t.Fatal("Site 1 (tiles) must increment PathRasterizations")
	}
	bg.Set(RGB(0x111111))
	hc.Frame()
	if hc.Counters().PathRasterizations != rTile {
		t.Fatalf("Site 1 cache hit must not increment PathRasterizations: %d -> %d", rTile, hc.Counters().PathRasterizations)
	}

	// -0.0 translation hashes identically to +0.0 and hits the same tile cache entry!
	mode.Set("neg_zero")
	hc.Frame()
	if hc.Counters().PathRasterizations != rTile {
		t.Fatalf("-0.0 translation missed +0.0 tile cache: %d -> %d", rTile, hc.Counters().PathRasterizations)
	}

	// Mutating *Path invalidates content key (PathID == 0) and rasterizes anew.
	mutablePath.LineTo(90, 90)
	mode.Set("tile")
	hc.Frame()
	rMut := hc.Counters().PathRasterizations
	if rMut <= rTile {
		t.Fatalf("mutated *Path must miss old cache entry: %d -> %d", rTile, rMut)
	}

	// Site 2: radial/3-stop gradient image miss + hit.
	mode.Set("grad")
	hc.Frame()
	rGrad := hc.Counters().PathRasterizations
	if rGrad != rMut+1 {
		t.Fatalf("Site 2 (gradient image) PathRasterizations = %d, want %d", rGrad, rMut+1)
	}
	bg.Set(RGB(0x222222))
	hc.Frame()
	if hc.Counters().PathRasterizations != rGrad {
		t.Fatalf("Site 2 cache hit incremented PathRasterizations: %d -> %d", rGrad, hc.Counters().PathRasterizations)
	}

	// Site 3: rotated polygon-clipped image miss + hit.
	mode.Set("clip_img")
	hc.Frame()
	rClipImg := hc.Counters().PathRasterizations
	if rClipImg != rGrad+1 {
		t.Fatalf("Site 3 (clipped image) PathRasterizations = %d, want %d", rClipImg, rGrad+1)
	}
	bg.Set(RGB(0x333333))
	hc.Frame()
	if hc.Counters().PathRasterizations != rClipImg {
		t.Fatalf("Site 3 cache hit incremented PathRasterizations: %d -> %d", rClipImg, hc.Counters().PathRasterizations)
	}

	// Site 4: affine text miss + hit.
	mode.Set("affine_text")
	hc.Frame()
	rAffineText := hc.Counters().PathRasterizations
	if rAffineText != rClipImg+1 {
		t.Fatalf("Site 4 (affine text) PathRasterizations = %d, want %d", rAffineText, rClipImg+1)
	}
	bg.Set(RGB(0x444444))
	hc.Frame()
	if hc.Counters().PathRasterizations != rAffineText {
		t.Fatalf("Site 4 cache hit incremented PathRasterizations: %d -> %d", rAffineText, hc.Counters().PathRasterizations)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed after all 4 rasterization sites: %v", err)
	}
	// Verify canvasHash normalizes -0.0 and quiet/signaling NaN deterministically.
	var h1, h2 canvasHash
	h1.f32(float32(math.Copysign(0, -1)))
	h2.f32(0)
	h1.f64(math.Copysign(0, -1))
	h2.f64(0)
	h1.f32(float32(math.NaN()))
	h2.f32(math.Float32frombits(0x7fc01234))
	h1.f64(math.NaN())
	h2.f64(math.Float64frombits(0x7ff8123456789abc))
	if h1.sum() != h2.sum() {
		t.Fatal("canvasHash must normalize -0.0 and NaN payloads identically")
	}
}
