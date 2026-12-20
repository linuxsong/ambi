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

	var tlExtra *paint.Tiles
	for {
		tl := paint.NewTiles(s, r)
		gb := tl.GeometryBytes()
		if gb <= 0 {
			tl.Discard()
			t.Fatal("invalid Tiles GeometryBytes")
		}
		kept = append(kept, tl)
		if c.gridBytes+gb > pathCacheGridBudget {
			tlExtra = tl
			break
		}
		c.put(&pathEntry{key: uint64(len(kept)), tiles: tl})
		c.endFrame()
	}
	capEntries := len(kept) - 1
	if capEntries < 2 {
		t.Fatalf("expected at least 2 entries to fit in grid budget, got %d", capEntries)
	}
	if c.gridBytes > pathCacheGridBudget || c.gridReleases != 0 {
		t.Fatalf("within cap (%d entries, %d/%d bytes): unexpected releases=%d",
			capEntries, c.gridBytes, pathCacheGridBudget, c.gridReleases)
	}

	// Add cap+1 entry pushing gridBytes > pathCacheGridBudget.
	// Current-frame entries (used == c.frame), including hot-touched entry #1,
	// stay protected against active-frame thrashing; the oldest off-screen cold
	// entry (#2, used != c.frame) must be released at endFrame.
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
	if !kept[0].HasGeometry() {
		t.Fatal("hot-drawn current-frame entry #1 should stay protected from over-budget eviction")
	}
	if kept[1].HasGeometry() {
		t.Fatal("oldest off-screen entry #2 should have its geometry released over budget")
	}
	if len(c.entries) != capEntries+1 {
		t.Fatalf("pixel entries must survive geometry release: got %d, want %d", len(c.entries), capEntries+1)
	}

	// On the next frame, entry #1 goes off-screen (not touched) while new cold
	// entries push gridBytes over budget -> entry #1 must now be evicted cleanly.
	var nextFrame []*paint.Tiles
	for c.gridBytes <= pathCacheGridBudget {
		tl := paint.NewTiles(s, r)
		if tl.GeometryBytes() <= 0 {
			tl.Discard()
			t.Fatal("invalid Tiles GeometryBytes")
		}
		kept = append(kept, tl)
		nextFrame = append(nextFrame, tl)
		c.put(&pathEntry{key: uint64(len(kept)), tiles: tl})
	}
	c.endFrame()
	if c.gridBytes > pathCacheGridBudget {
		t.Fatalf("expected gridBytes <= %d after entry #1 went off-screen, got %d", pathCacheGridBudget, c.gridBytes)
	}
	if kept[0].HasGeometry() {
		t.Fatal("entry #1 should be released once off-screen and over budget")
	}
	for i, tl := range nextFrame {
		if !tl.HasGeometry() {
			t.Fatalf("current-frame entry #%d should keep geometry", capEntries+2+i)
		}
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

	showBatchA := true
	showBatchB := false
	scrollX := float32(0)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(320).Height(320).OverflowHidden().Child(
			Canvas(func(p *Painter) {
				p.FillPath(gradPath, gradBrush)
				p.Save()
				p.Translate(-scrollX, 0)
				if showBatchA {
					for _, dp := range batchA {
						p.StrokePath(dp, Stroke{Width: 3, Cap: CapRound, Join: JoinRound}, RGB(0x111827))
					}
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

	// Frame 1: introduce batchB while batchA stays actively drawn on screen (used == frame).
	// Total gridBytes exceeds 32 MiB, yet active on-screen entries must not thrash each other.
	update(h, v, func() { showBatchB = true })
	stActive := uibridge.WindowPathCacheStats(h)
	if stActive.GridReleases != 0 || stActive.GridBytes <= pathCacheGridBudget {
		t.Fatalf("active on-screen batchA+batchB should stay intact (> budget, 0 releases): %+v", stActive)
	}
	if stActive.GradientRasters != st0.GradientRasters || stActive.Evictions != 0 {
		t.Fatalf("gradient image should not be re-rasterized or evicted: st0=%+v stActive=%+v", st0, stActive)
	}

	// Frame 2: batchA leaves the viewport (off-screen cold) while batchB stays visible.
	// Off-screen batchA grids must be released immediately at endFrame to <= 32 MiB.
	update(h, v, func() { showBatchA = false })
	st1 := uibridge.WindowPathCacheStats(h)
	if st1.GridReleases == 0 || st1.GridBytes > pathCacheGridBudget {
		t.Fatalf("expected immediate off-screen grid releases to keep gridBytes <= %d: %+v", pathCacheGridBudget, st1)
	}
	if st1.GradientRasters != st0.GradientRasters || st1.Evictions != 0 {
		t.Fatalf("gradient image should not be re-rasterized or evicted by unionGrid bytes: st0=%+v st1=%+v", st0, st1)
	}

	// Frame 3: bring batchA back at warm position -> hits retained masks with 0 new rasters and 0 rebuilds.
	update(h, v, func() { showBatchA = true; showBatchB = false })
	stWarm := uibridge.WindowPathCacheStats(h)
	if stWarm.GradientRasters != st1.GradientRasters || stWarm.TileRasters != st1.TileRasters || stWarm.GridRebuilds != st1.GridRebuilds {
		t.Fatalf("warm redraw should not rasterize or rebuild: before=%+v after=%+v", st1, stWarm)
	}

	// Frame 4: pan horizontally to expose unseen cold tiles of released batchA -> triggers GridRebuilds.
	update(h, v, func() { scrollX = 320 })
	stPan := uibridge.WindowPathCacheStats(h)
	if stPan.GridRebuilds <= stWarm.GridRebuilds || stPan.TileRasters <= stWarm.TileRasters {
		t.Fatalf("expected GridRebuilds and new TileRasters on cold exposure: warm=%+v pan=%+v", stWarm, stPan)
	}
	if stPan.GradientRasters != stWarm.GradientRasters {
		t.Fatalf("gradient image should survive pan without re-rasterization: warm=%+v pan=%+v", stWarm, stPan)
	}

	// Frame 5: pan back to 0 -> already-done tiles hit with 0 new rasters and 0 rebuilds.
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

func TestPathCacheGridActiveScrollNoThrashAndColdEviction(t *testing.T) {
	// Construct an active set whose combined unionGrid exceeds 32 MiB (28 dense strokes)
	// inside a 320px viewport (640 physical px = 10 tiles at 2x scale), then pan in
	// small sub-tile steps (2 logical px = 4 physical px) that reuse already-rasterized
	// tiles before crossing into the next tile column.
	const nPaths = 28
	paths := make([]*Path, nPaths)
	for k := range nPaths {
		p := NewPath()
		for i := range 3600 {
			x := float32(i) * 0.9
			y := 80 + 70*float32(math.Sin(float64(i)*1.1+float64(k)*0.23))
			if i == 0 {
				p.MoveTo(x, y)
			} else {
				p.LineTo(x, y)
			}
		}
		paths[k] = p
	}

	scrollX := float32(0)
	showFirstHalf := true
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(320).Height(320).OverflowHidden().Child(
			Canvas(func(p *Painter) {
				p.Save()
				p.Translate(-scrollX, 0)
				start := 0
				if !showFirstHalf {
					start = nPaths / 2
				}
				for _, dp := range paths[start:] {
					p.StrokePath(dp, Stroke{Width: 3, Cap: CapRound, Join: JoinRound}, RGB(0x111827))
				}
				p.Restore()
			}).Width(3600).Height(320),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, Scale: 2})
	defer h.Close()

	stInit := uibridge.WindowPathCacheStats(h)
	if stInit.GridBytes <= pathCacheGridBudget {
		t.Fatalf("expected active set GridBytes > %d, got %+v", pathCacheGridBudget, stInit)
	}

	// Step 1: Pre-warm 1 tile column ahead (scrollX=32 => +64 physical px), then oscillate
	// in sub-tile steps [0..30] that reuse existing tiles (0 new cold tiles per frame).
	// None of the active on-screen geometries may be evicted or rebuilt.
	update(h, v, func() { scrollX = 32 })
	stPre := uibridge.WindowPathCacheStats(h)
	if stPre.GridReleases != 0 || stPre.GridRebuilds != 0 {
		t.Fatalf("crossing first tile boundary should not evict or rebuild active set: %+v", stPre)
	}

	for step := 1; step <= 10; step++ {
		nextX := float32((step * 2) % 30)
		update(h, v, func() { scrollX = nextX })
		st := uibridge.WindowPathCacheStats(h)
		if st.GridReleases != 0 || st.GridRebuilds != 0 || st.TileRasters != stPre.TileRasters {
			t.Fatalf("intermediate scroll step %d (scrollX=%v) thrashed active geometries: pre=%+v cur=%+v",
				step, nextX, stPre, st)
		}
	}

	// Step 2: Cross into a brand-new cold tile column (scrollX=96). All active geometries
	// must still be alive -> 0 GridRebuilds while rasterizing only the new cold tiles.
	update(h, v, func() { scrollX = 96 })
	stCross := uibridge.WindowPathCacheStats(h)
	if stCross.GridRebuilds != 0 || stCross.TileRasters <= stPre.TileRasters {
		t.Fatalf("crossing to cold column after intermediate steps should need 0 rebuilds: pre=%+v cross=%+v", stPre, stCross)
	}

	// Step 3: Take the first half off-screen while total GridBytes > 32 MiB.
	// Off-screen cold entries must be evicted immediately down to <= 32 MiB while
	// every active on-screen entry keeps its geometry intact.
	update(h, v, func() { showFirstHalf = false })
	stEvict := uibridge.WindowPathCacheStats(h)
	if stEvict.GridReleases == 0 || stEvict.GridBytes > pathCacheGridBudget {
		t.Fatalf("off-screen cold entries should be reclaimed to <= %d: %+v", pathCacheGridBudget, stEvict)
	}
	var activeCount, activeAlive, offscreenCount, offscreenReleased int
	h.do(func() {
		pc := h.w.paths
		lastFrame := pc.frame - 1
		for _, e := range pc.entries {
			if e.tiles == nil {
				continue
			}
			if e.used == lastFrame {
				activeCount++
				if e.tiles.HasGeometry() {
					activeAlive++
				}
			} else {
				offscreenCount++
				if !e.tiles.HasGeometry() {
					offscreenReleased++
				}
			}
		}
	})
	if activeCount != nPaths/2 || activeAlive != activeCount {
		t.Fatalf("active on-screen geometries must all survive mixed eviction: active=%d alive=%d",
			activeCount, activeAlive)
	}
	if offscreenCount != nPaths/2 || offscreenReleased == 0 {
		t.Fatalf("off-screen cold geometries must be evicted over budget: offscreen=%d released=%d",
			offscreenCount, offscreenReleased)
	}

	// Step 4: Stop scrolling and redraw on-screen entries for pathCacheGridMaxIdle frames.
	// Idle expiry must still reclaim remaining on-screen geometries down to 0 bytes.
	for range pathCacheGridMaxIdle {
		update(h, v, func() {})
	}
	stIdle := uibridge.WindowPathCacheStats(h)
	if stIdle.GridBytes != 0 {
		t.Fatalf("stopped on-screen entries should release geometries after %d idle frames: %+v",
			pathCacheGridMaxIdle, stIdle)
	}
}

func TestPathCacheMonotoneAreaNoUnionGridBudget(t *testing.T) {
	// A 10,080-point monotone area with 2-stop linear gradient flows through Tiles'
	// monotone direct path without building a unionGrid, keeping GridBytes tiny
	// (~160 KiB vs multi-MiB unionGrid) while scrolling cleanly with 0 rebuilds.
	const pts = 10080
	area := NewPath()
	for i := range pts {
		x := float32(10 + 700*float64(i)/float64(pts-1))
		y := float32(200 - 30)
		if i%173 == 0 {
			y = float32(200 - 150 + float64(i%29))
		} else if i%5 == 0 {
			y -= float32((43*i+7*(i/11))%13) * 1.5
		}
		if i == 0 {
			area.MoveTo(x, y)
		} else {
			area.LineTo(x, y)
		}
	}
	area.LineTo(710, 200).LineTo(10, 200).Close()
	brush := LinearGradient(0, 40, 0, 200, Stop(0, RGBA(0x2563eb, 0.35)), Stop(1, RGBA(0x2563eb, 0)))

	scrollX := float32(0)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(240).Height(220).OverflowHidden().Child(
			Canvas(func(p *Painter) {
				p.Save()
				p.Translate(-scrollX, 0)
				p.FillPath(area, brush)
				p.Restore()
			}).Width(740).Height(220),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 220, Scale: 2})
	defer h.Close()

	st0 := uibridge.WindowPathCacheStats(h)
	if st0.TileRasters == 0 || st0.GradientRasters != 0 {
		t.Fatalf("expected 2-stop gradient area to use tiled masks: %+v", st0)
	}
	// Directly inspect cached *paint.Tiles in h.w.paths to verify the entry actually
	// uses the monotone direct index (never a unionGrid) alongside compact GridBytes.
	const maxMonotoneGeomBytes = 512 << 10
	if st0.GridBytes == 0 || st0.GridBytes > maxMonotoneGeomBytes {
		t.Fatalf("expected compact monotone GridBytes in (0, %d], got %d (%+v)",
			maxMonotoneGeomBytes, st0.GridBytes, st0)
	}
	var tileEntries, monotoneEntries int
	h.do(func() {
		for _, e := range h.w.paths.entries {
			if e.tiles != nil {
				tileEntries++
				if e.tiles.UsesMonotoneFill() {
					monotoneEntries++
				}
			}
		}
	})
	if tileEntries != 1 || monotoneEntries != 1 {
		t.Fatalf("expected 1 cached monotone Tiles entry, got tileEntries=%d monotoneEntries=%d",
			tileEntries, monotoneEntries)
	}

	// Scroll across several steps and verify 0 unexpected releases/rebuilds.
	for _, x := range []float32{8, 16, 64, 128, 256} {
		update(h, v, func() { scrollX = x })
	}
	stEnd := uibridge.WindowPathCacheStats(h)
	if stEnd.GridRebuilds != 0 || stEnd.GradientRasters != 0 || stEnd.TileRasters <= st0.TileRasters {
		t.Fatalf("unexpected monotone area scroll stats: init=%+v end=%+v", st0, stEnd)
	}
}
