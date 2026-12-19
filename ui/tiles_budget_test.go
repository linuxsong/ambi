package ui

import (
	"bytes"
	"image"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/uibridge"
)

func makeLargeUnfinishedTileOp(seed int) (*paint.Shape, image.Rectangle) {
	// Dense oscillating stroke across 1000x512 produces a > 1.2 MiB unionGrid
	// with > 100 tiles so drawing a single tile leaves todo > 0 and GeometryBytes > 0.
	var p paint.Path
	for i := range 2200 {
		x := float32(10 + float64(i)*0.45)
		y := float32(256 + 220*math.Sin(float64(i)*0.9+float64(seed)*0.17))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	op := paint.Operation{
		Path:      &p,
		Transform: paint.Transform{Scale: 1},
		Stroke:    &paint.StrokeStyle{Width: 3.0, Cap: paint.CapRound, Join: paint.JoinRound},
		Tolerance: 0.25,
	}
	lo, hi, ok := op.Bounds()
	if !ok {
		panic("bad bounds")
	}
	r, ok := paint.TileRegion(lo, hi)
	if !ok {
		panic("bad tile region")
	}
	s, ok := op.Shape()
	if !ok {
		panic("bad shape")
	}
	return s, r
}

func TestPathCacheGridMaxIdleBoundaries(t *testing.T) {
	c := newPathCache()
	s, r := makeLargeUnfinishedTileOp(1)
	tl := paint.NewTiles(s, r)
	defer tl.Discard()

	if !tl.HasGeometry() || tl.GeometryBytes() <= 0 {
		t.Fatalf("expected live geometry on unfinished tiles, hasGeom=%v geom=%d", tl.HasGeometry(), tl.GeometryBytes())
	}
	e := c.put(&pathEntry{key: 1, tiles: tl})
	firstTile := image.Rect(r.Min.X, r.Min.Y, r.Min.X+paint.TileSize, r.Min.Y+paint.TileSize)
	n, _ := tl.DrawOrRebuild(firstTile, nil, func(int, image.Point, *image.Alpha) {})
	if n > 0 {
		c.touchGrid(e)
		c.resize(e)
	}
	if !tl.HasGeometry() || c.gridBytes != tl.GeometryBytes() {
		t.Fatalf("expected retained geometry after partial draw: hasGeom=%v gridBytes=%d", tl.HasGeometry(), c.gridBytes)
	}
	c.endFrame() // frame 0 -> 1

	// Keep touching the entry on the hot path every frame up to idle-1 (frame 59).
	for f := 1; f < pathCacheGridMaxIdle; f++ {
		hit := c.get(1)
		if hit == nil {
			t.Fatalf("entry missing at frame %d", f)
		}
		nHot, rebuilt := hit.tiles.DrawOrRebuild(firstTile, nil, func(int, image.Point, *image.Alpha) {})
		if nHot != 0 || rebuilt {
			t.Fatalf("frame %d expected hot draw (0, false), got (%d, %v)", f, nHot, rebuilt)
		}
		c.endFrame()
		if !tl.HasGeometry() || c.gridBytes == 0 || c.gridReleases != 0 {
			t.Fatalf("frame %d (< idle=%d): geometry released prematurely: hasGeom=%v gridBytes=%d releases=%d",
				f, pathCacheGridMaxIdle, tl.HasGeometry(), c.gridBytes, c.gridReleases)
		}
	}

	// Frame pathCacheGridMaxIdle (60): c.frame - e.gridUsed == 60 -> release geometry while keeping masks.
	pxBefore := c.pixelBytes
	c.get(1)
	c.endFrame()
	if tl.HasGeometry() || c.gridBytes != 0 || c.gridReleases != 1 {
		t.Fatalf("at idle=%d expected geometry released: hasGeom=%v gridBytes=%d releases=%d",
			pathCacheGridMaxIdle, tl.HasGeometry(), c.gridBytes, c.gridReleases)
	}
	if c.pixelBytes != pxBefore || len(c.entries) != 1 {
		t.Fatalf("releasing geometry must retain masks and pixel entry: px %d->%d entries=%d",
			pxBefore, c.pixelBytes, len(c.entries))
	}

	// Frame pathCacheGridMaxIdle + 1 (61): remains released without double release.
	c.get(1)
	c.endFrame()
	if c.gridReleases != 1 || c.gridBytes != 0 || tl.HasGeometry() {
		t.Fatalf("at idle+1 unexpected change: releases=%d gridBytes=%d hasGeom=%v",
			c.gridReleases, c.gridBytes, tl.HasGeometry())
	}
}

func TestPathCacheGridBudgetCapAndOverBudgetEviction(t *testing.T) {
	c := newPathCache()
	s, r := makeLargeUnfinishedTileOp(2)
	var kept []*paint.Tiles
	defer func() {
		for _, tl := range kept {
			tl.Discard()
		}
	}()

	probe := paint.NewTiles(s, r)
	oneGridBytes := probe.GeometryBytes()
	probe.Discard()
	if oneGridBytes <= 0 {
		t.Fatal("invalid probe GeometryBytes")
	}
	capEntries := pathCacheGridBudget / oneGridBytes
	if capEntries < 2 {
		t.Fatalf("expected at least 2 entries to fit in grid budget (%d / %d)", pathCacheGridBudget, oneGridBytes)
	}

	for i := range capEntries {
		tl := paint.NewTiles(s, r)
		kept = append(kept, tl)
		c.put(&pathEntry{key: uint64(i + 1), tiles: tl})
		c.endFrame()
	}
	if c.gridBytes > pathCacheGridBudget || c.gridReleases != 0 {
		t.Fatalf("within cap (%d entries, %d/%d bytes): unexpected releases=%d",
			capEntries, c.gridBytes, pathCacheGridBudget, c.gridReleases)
	}

	// Add cap+1 entry pushing gridBytes > pathCacheGridBudget.
	// Current-frame entry (gridUsed == c.frame) stays protected; older gridUsed entries
	// must be released at endFrame even if pixel-touched (e.used == c.frame).
	tlExtra := paint.NewTiles(s, r)
	kept = append(kept, tlExtra)
	c.put(&pathEntry{key: uint64(capEntries + 1), tiles: tlExtra})
	if c.get(1) == nil {
		t.Fatal("expected entry #1 present")
	}
	if c.gridBytes <= pathCacheGridBudget {
		t.Fatalf("expected cap+1 to exceed grid budget before endFrame: %d <= %d", c.gridBytes, pathCacheGridBudget)
	}
	c.endFrame()
	if c.gridBytes > pathCacheGridBudget || c.gridReleases == 0 {
		t.Fatalf("expected over-budget grid releases down to <= %d: gridBytes=%d releases=%d",
			pathCacheGridBudget, c.gridBytes, c.gridReleases)
	}
	if !tlExtra.HasGeometry() {
		t.Fatal("current-frame cold entry should keep geometry across current endFrame")
	}
	if kept[0].HasGeometry() {
		t.Fatal("oldest gridUsed entry should have its geometry released despite hot pixel touch")
	}
	if len(c.entries) != capEntries+1 {
		t.Fatalf("pixel entries must survive geometry release: got %d, want %d", len(c.entries), capEntries+1)
	}

	c.discardAll()
	if c.pixelBytes != 0 || c.gridBytes != 0 || len(c.entries) != 0 {
		t.Fatalf("discardAll left residual state: px=%d grid=%d entries=%d", c.pixelBytes, c.gridBytes, len(c.entries))
	}
}

func TestPathCacheGridReleasePreservesGradientAndRebuilds(t *testing.T) {
	// Build two batches of dense oscillating stroke paths (> 32 MiB total unionGrid)
	// plus a gradient fill image.
	const batchSize = 14
	var batchA, batchB []*Path
	makeBatch := func(offset int) []*Path {
		out := make([]*Path, batchSize)
		for k := range batchSize {
			p := NewPath()
			for i := range 3600 {
				x := float32(i) * 0.9
				y := 80 + 70*float32(math.Sin(float64(i)*1.1+float64(k+offset)*0.23))
				if i == 0 {
					p.MoveTo(x, y)
				} else {
					p.LineTo(x, y)
				}
			}
			out[k] = p
		}
		return out
	}
	batchA = makeBatch(0)
	batchB = makeBatch(batchSize)

	gradPath := NewPath().MoveTo(0, 0).LineTo(800, 0).LineTo(800, 220).LineTo(0, 220).Close()
	// Use a 3-stop gradient to keep covering the CPU Images fallback path against unionGrid eviction.
	gradBrush := LinearGradient(0, 0, 0, 220, Stop(0, RGB(0x2563eb)), Stop(0.5, RGBA(0x3b82f6, 0.5)), Stop(1, RGBA(0x2563eb, 0)))

	showBatchB := false
	scrollX := float32(0)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(320).Height(320).OverflowHidden().Child(
			Canvas(func(p *Painter) {
				p.FillPath(gradPath, gradBrush)
				p.Save()
				p.Translate(-scrollX, 0)
				for _, dp := range batchA {
					p.StrokePath(dp, Stroke{Width: 3, Cap: CapRound, Join: JoinRound}, RGB(0x111827))
				}
				if showBatchB {
					for _, dp := range batchB {
						p.StrokePath(dp, Stroke{Width: 3, Cap: CapRound, Join: JoinRound}, RGB(0x374151))
					}
				}
				p.Restore()
			}).Width(3600).Height(320),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, Scale: 2})
	defer h.Close()

	st0 := uibridge.WindowPathCacheStats(h)
	if st0.GradientRasters != 1 || st0.TileRasters == 0 || st0.PathRasters != st0.GradientRasters+st0.TileRasters {
		t.Fatalf("unexpected initial raster split: %+v", st0)
	}
	if st0.GridBytes == 0 {
		t.Fatalf("expected non-zero initial GridBytes from batchA: %+v", st0)
	}

	// Frame 1: introduce batchB while batchA stays hot-drawn (used == frame, gridUsed != frame).
	// Total gridBytes exceeds 32 MiB so batchA's older grids must be released immediately at endFrame.
	update(h, v, func() { showBatchB = true })
	st1 := uibridge.WindowPathCacheStats(h)
	if st1.GridReleases == 0 || st1.GridBytes > pathCacheGridBudget {
		t.Fatalf("expected immediate grid releases to keep gridBytes <= %d: %+v", pathCacheGridBudget, st1)
	}
	if st1.GradientRasters != st0.GradientRasters || st1.Evictions != 0 {
		t.Fatalf("gradient image should not be re-rasterized or evicted by unionGrid bytes: st0=%+v st1=%+v", st0, st1)
	}

	// Frame 2: warm redraw hits released batchA tiles with 0 new rasters and 0 rebuilds.
	update(h, v, func() {})
	stWarm := uibridge.WindowPathCacheStats(h)
	if stWarm.GradientRasters != st1.GradientRasters || stWarm.TileRasters != st1.TileRasters || stWarm.GridRebuilds != st1.GridRebuilds {
		t.Fatalf("warm redraw should not rasterize or rebuild: before=%+v after=%+v", st1, stWarm)
	}

	// Frame 3: pan horizontally to expose unseen cold tiles of released batchA -> triggers GridRebuilds.
	update(h, v, func() { scrollX = 320 })
	stPan := uibridge.WindowPathCacheStats(h)
	if stPan.GridRebuilds <= stWarm.GridRebuilds || stPan.TileRasters <= stWarm.TileRasters {
		t.Fatalf("expected GridRebuilds and new TileRasters on cold exposure: warm=%+v pan=%+v", stWarm, stPan)
	}
	if stPan.GradientRasters != stWarm.GradientRasters {
		t.Fatalf("gradient image should survive pan without re-rasterization: warm=%+v pan=%+v", stWarm, stPan)
	}

	// Frame 4: pan back to 0 -> already-done tiles hit with 0 new rasters and 0 rebuilds.
	update(h, v, func() { scrollX = 0 })
	stBack := uibridge.WindowPathCacheStats(h)
	if stBack.TileRasters != stPan.TileRasters || stBack.GridRebuilds != stPan.GridRebuilds || stBack.GradientRasters != stPan.GradientRasters {
		t.Fatalf("pan back should reuse all cached masks: pan=%+v back=%+v", stPan, stBack)
	}

	// Close must discard all cached path entries cleanly.
	rt := h.w
	h.Close()
	if rt.paths != nil {
		t.Fatal("Headless.Close did not discard w.paths")
	}
}

func TestPathCacheClipPolysRebuildOnScroll(t *testing.T) {
	// Exercise rotated ClipRect (non-empty ClipPolys) combined with non-zero shift
	// d != (0, 0) when a released Tiles entry is rebuilt upon scrolling to cold tiles.
	polyPath := NewPath()
	polyPath.MoveTo(10, 40)
	for i := 1; i < 64; i++ {
		x := float32(10 + i*10)
		y := float32(40 + 25*math.Sin(float64(i)*0.3))
		polyPath.LineTo(x, y)
	}
	stroke := Stroke{Width: 3, Cap: CapRound, Join: JoinRound}

	makeClipView := func(offset *float32) View {
		return newView(func(cx *Cx) Element {
			return Div().ID("root").Width(240).Height(200).OverflowHidden().Child(
				Canvas(func(p *Painter) {
					// Rotated ClipRect centered identically relative to the panned path
					// so CoverageKey matches across integer shifts while ClipPolys != nil.
					p.Save()
					p.Translate(-*offset, 0)
					p.Translate(180, 100)
					p.Rotate(0.15)
					p.ClipRect(-170, -80, 720, 160, func() {
						p.Rotate(-0.15)
						p.Translate(-180, -100)
						p.StrokePath(polyPath, stroke, RGB(0x1e293b))
					})
					p.Restore()
				}).Width(900).Height(200),
			)
		})
	}
	renderOffset := float32(0)
	v := makeClipView(&renderOffset)
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, Scale: 2})
	defer h.Close()

	st0 := uibridge.WindowPathCacheStats(h)
	if st0.Entries == 0 || st0.GridBytes == 0 {
		t.Fatalf("expected clipped unfinished Tiles entry with live geometry: %+v", st0)
	}

	// Advance idle frames with hot redraws until gridMaxIdle releases geometry.
	for range pathCacheGridMaxIdle {
		update(h, v, func() {})
	}
	stIdle := uibridge.WindowPathCacheStats(h)
	if stIdle.GridReleases == 0 || stIdle.GridBytes != 0 {
		t.Fatalf("expected rotated-clip Tiles geometry released at idle: %+v", stIdle)
	}

	// Shift both path and ClipRect by integer pixels to expose cold tiles with d != (0, 0).
	update(h, v, func() { renderOffset = 128 })
	stRebuild := uibridge.WindowPathCacheStats(h)
	if stRebuild.GridRebuilds == 0 || stRebuild.TileRasters <= stIdle.TileRasters {
		t.Fatalf("expected GridRebuilds via shiftClipPolys on cold exposure: idle=%+v rebuild=%+v", stIdle, stRebuild)
	}

	// Render a fresh unshifted Headless window directly at renderOffset = 128 and
	// verify scene commands, clip polygons, and tile mask pixels match byte-for-byte.
	refOffset := float32(128)
	hRef := NewHeadless(makeClipView(&refOffset), HeadlessOptions{Width: 240, Height: 200, Scale: 2})
	defer hRef.Close()

	var diff string
	var maskCount int
	h.do(func() {
		scEn := h.w.presented.scene
		hRef.do(func() {
			scRef := hRef.w.presented.scene
			maskCount = len(scEn.Masks)
			switch {
			case scEn.Width != scRef.Width || scEn.Height != scRef.Height || scEn.Clear != scRef.Clear:
				diff = "scene header mismatch"
			case !slices.Equal(scEn.Cmds, scRef.Cmds):
				diff = "scene Cmds mismatch"
			case !slices.Equal(scEn.Clips, scRef.Clips):
				diff = "scene Clips mismatch"
			case !slices.Equal(scEn.ClipMasks, scRef.ClipMasks):
				diff = "scene ClipMasks mismatch"
			case !slices.Equal(scEn.Quads, scRef.Quads):
				diff = "scene Quads mismatch"
			case len(scEn.Masks) != len(scRef.Masks):
				diff = "scene Masks count mismatch"
			default:
				for i := range scEn.Masks {
					a, b := scEn.Masks[i], scRef.Masks[i]
					if a.X != b.X || a.Y != b.Y || a.Key != b.Key || a.Color != b.Color || a.Src.Rect != b.Src.Rect || !bytes.Equal(a.Src.Pix, b.Src.Pix) {
						diff = "scene mask pixel/geometry mismatch after shiftClipPolys rebuild"
						break
					}
				}
			}
		})
	})
	if diff != "" || maskCount == 0 {
		t.Fatalf("clip-poly rebuild pixel parity failed (masks=%d): %s", maskCount, diff)
	}
}

func TestPathCacheTwoStopGradientSharesTilesBudget(t *testing.T) {
	area := NewPath().MoveTo(0, 0).LineTo(240, 0).LineTo(240, 140).LineTo(0, 140).Close()
	c0, c1 := RGB(0x2563eb), RGBA(0x2563eb, 0)
	opacity := float32(1)
	useGrad := false

	v := newView(func(cx *Cx) Element {
		return Canvas(func(p *Painter) {
			if useGrad {
				p.FillPath(area, LinearGradient(0, 0, 0, 140, Stop(0, c0), Stop(1, c1)))
			} else {
				p.FillPath(area, c0)
			}
		}).Width(240).Height(140).Opacity(opacity)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 140, Scale: 2})
	defer h.Close()

	stSolid := uibridge.WindowPathCacheStats(h)
	if stSolid.TileRasters == 0 || stSolid.GradientRasters != 0 {
		t.Fatalf("solid warmup unexpected stats: %+v", stSolid)
	}

	// Switching the same path from solid to 2-stop linear gradient reuses A8 tiles with 0 new rasters.
	update(h, v, func() { useGrad = true })
	stGrad := uibridge.WindowPathCacheStats(h)
	if stGrad.TileRasters != stSolid.TileRasters || stGrad.GradientRasters != 0 {
		t.Fatalf("2-stop linear gradient did not reuse solid tiles: solid=%+v grad=%+v", stSolid, stGrad)
	}
	if len(sceneOf(h).GradMasks) == 0 || len(sceneOf(h).Images) != 0 {
		t.Fatalf("expected GradMasks only, got gradMasks=%d images=%d", len(sceneOf(h).GradMasks), len(sceneOf(h).Images))
	}

	// Changing stop colors and opacity reuses A8 tiles with 0 new rasters.
	update(h, v, func() {
		c0, c1 = RGB(0xef4444), RGBA(0x10b981, 0.25)
		opacity = 0.6
	})
	stRecolor := uibridge.WindowPathCacheStats(h)
	if stRecolor.TileRasters != stSolid.TileRasters || stRecolor.GradientRasters != 0 {
		t.Fatalf("recolor/opacity change unexpectedly rasterized: before=%+v after=%+v", stGrad, stRecolor)
	}
}
