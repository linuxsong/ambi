//go:build !wasm && !android && !ios

package gpu

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func buildTextSceneAtScale(fs *text.FontSystem, scale float32, viaInvScale bool) *scene.Scene {
	var sc scene.Scene
	w := max(64, int(math.Ceil(240*float64(scale))))
	h := max(48, int(math.Ceil(72*float64(scale))))
	sc.Reset(w, h, black)
	invScale := float32(1) / scale
	if viaInvScale {
		sc.SetTransform(scene.Transform{Scale: scale})
	}
	lines := []struct {
		text    string
		logical float32
		y       float32
	}{
		{"Mixed DPI 0123456789", 12, 16},
		{"Glyph Atlas Snapping", 14, 36},
		{"Subpixel iiii llll Ww", 16, 58},
	}
	for _, spec := range lines {
		physSize := spec.logical * scale
		para := fs.Layout(spec.text, text.Style{Size: physSize}, text.LayoutOptions{})
		if len(para.Lines) == 0 {
			continue
		}
		for _, g := range para.Lines[0].Glyphs {
			if viaInvScale {
				sc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size * invScale},
					X:     (4 + g.X*invScale),
					Y:     (spec.y + g.Y*invScale),
					Color: white,
				})
			} else {
				sc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size},
					X:     4*scale + g.X,
					Y:     spec.y*scale + g.Y,
					Color: white,
				})
			}
		}
	}
	if viaInvScale {
		sc.SetTransform(scene.Identity)
	}
	return &sc
}

func TestGlyphAtlasSizeSnapRoundTripConvergence(t *testing.T) {
	c, _ := recordingContext(t)
	fs := newFonts(t)
	r := &countingRaster{GlyphRasterizer: fs, calls: map[scene.GlyphKey]int{}}

	logicalSizes := []float32{10, 12, 13, 14, 16, 20}
	scales := []float32{1, 1.25, 1.5, 1.75, 2, 2.625, 3, float32(140) / 120, float32(160) / 120, float32(200) / 120}

	driftPairs := 0
	for _, logical := range logicalSizes {
		for _, scale := range scales {
			para := fs.Layout("Ag0", text.Style{Size: logical * scale}, text.LayoutOptions{})
			glyphs := para.Lines[0].Glyphs
			invScale := float32(1) / scale

			var directSc scene.Scene
			directSc.Reset(256, 96, black)
			for _, g := range glyphs {
				directSc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size},
					X:     10 + g.X,
					Y:     48 + g.Y,
					Color: white,
				})
			}
			prepareFrame(t, c, &directSc, r)
			afterDirect := c.Stats()
			entriesAfterDirect := len(c.atlas.entries)
			callsAfterDirect := len(r.calls)

			var roundTripSc scene.Scene
			roundTripSc.Reset(256, 96, black)
			for _, g := range glyphs {
				rtSize := (g.Size * invScale) * scale
				if rtSize != g.Size {
					driftPairs++
				}
				roundTripSc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: rtSize},
					X:     10 + g.X,
					Y:     48 + g.Y,
					Color: white,
				})
			}
			prepareFrame(t, c, &roundTripSc, r)
			afterRT := c.Stats()
			if afterRT.GlyphUploads != afterDirect.GlyphUploads {
				t.Fatalf("logical=%v scale=%v: round-trip caused %d duplicate uploads",
					logical, scale, afterRT.GlyphUploads-afterDirect.GlyphUploads)
			}
			if len(c.atlas.entries) != entriesAfterDirect || len(r.calls) != callsAfterDirect {
				t.Fatalf("logical=%v scale=%v: round-trip split atlas entry (entries %d->%d, keys %d->%d)",
					logical, scale, entriesAfterDirect, len(c.atlas.entries), callsAfterDirect, len(r.calls))
			}

			// Also verify via Scene.SetTransform(Scale) which multiplies Key.Size by scale.
			var xfSc scene.Scene
			xfSc.Reset(256, 96, black)
			xfSc.SetTransform(scene.Transform{Scale: scale})
			for _, g := range glyphs {
				xfSc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: g.Size * invScale},
					X:     (10 + g.X) * invScale,
					Y:     (48 + g.Y) * invScale,
					Color: white,
				})
			}
			xfSc.SetTransform(scene.Identity)
			prepareFrame(t, c, &xfSc, r)
			if got := c.Stats().GlyphUploads; got != afterDirect.GlyphUploads {
				t.Fatalf("logical=%v scale=%v: transformed scene caused %d duplicate uploads",
					logical, scale, got-afterDirect.GlyphUploads)
			}
		}
	}
	if driftPairs == 0 {
		t.Fatal("expected ULP round-trip drift on at least one logicalSize x scale pair")
	}
	for k := range c.atlas.entries {
		if snapped := scene.SnapGlyphSize(k.Size); math.Float32bits(k.Size) != math.Float32bits(snapped) {
			t.Fatalf("unsnapped atlas key size %v (want %v)", k.Size, snapped)
		}
	}
}

func TestGlyphAtlasMixedDPIHotMigrationAndDualDisplaySteadyState(t *testing.T) {
	t.Run("seven_dpi_hot_migration", func(t *testing.T) {
		c, _ := recordingContext(t)
		fs := newFonts(t)
		r := &countingRaster{GlyphRasterizer: fs, calls: map[scene.GlyphKey]int{}}
		scales := []float32{1, 1.25, 1.5, 1.75, 2, 2.625, 3}

		// Warm all 7 DPI tiers using the inverse-scale scene transform path.
		for _, scale := range scales {
			prepareFrame(t, c, buildTextSceneAtScale(fs, scale, true), r)
		}
		warm := c.Stats()
		warmCalls := len(r.calls)
		if warm.GlyphUploads == 0 {
			t.Fatal("expected glyph uploads during warm-up")
		}
		if warm.AtlasEvictions != 0 || warm.AtlasResets != 0 {
			t.Fatalf("unexpected eviction/reset during 7-DPI warm-up: %+v", warm)
		}

		// Migrate back and forth across all 7 DPI tiers (both direct and inverse-scaled).
		sequence := []float32{
			3, 2.625, 2, 1.75, 1.5, 1.25, 1,
			1.5, 3, 1.25, 2.625, 1, 2, 1.75,
			2, 1, 1.5, 2.625, 1.25, 3, 1.75,
		}
		for i, scale := range sequence {
			sc := buildTextSceneAtScale(fs, scale, i%2 == 0)
			prepareFrame(t, c, sc, r)
		}
		after := c.Stats()
		if after.GlyphUploads != warm.GlyphUploads {
			t.Fatalf("hot migration uploaded %d extra glyphs (want 0)", after.GlyphUploads-warm.GlyphUploads)
		}
		if after.AtlasEvictions != 0 || after.AtlasResets != 0 {
			t.Fatalf("hot migration triggered eviction=%d reset=%d (want 0, 0)", after.AtlasEvictions, after.AtlasResets)
		}
		if len(r.calls) != warmCalls {
			t.Fatalf("hot migration rasterized %d extra keys (want 0)", len(r.calls)-warmCalls)
		}
	})

	t.Run("dual_display_alternating_steady_state", func(t *testing.T) {
		runDual := func(t *testing.T, c *Context, readback bool) {
			t.Helper()
			fs := newFonts(t)
			r := &countingRaster{GlyphRasterizer: fs, calls: map[scene.GlyphKey]int{}}

			sc1xDirect := buildTextSceneAtScale(fs, 1, false)
			sc1xInv := buildTextSceneAtScale(fs, 1, true)
			sc2xDirect := buildTextSceneAtScale(fs, 2, false)
			sc2xInv := buildTextSceneAtScale(fs, 2, true)

			var ref1x, ref2x *image.RGBA
			if readback {
				ref1x = render(t, c, sc1xDirect, r)
				ref2x = render(t, c, sc2xDirect, r)
			} else {
				prepareFrame(t, c, sc1xDirect, r)
				prepareFrame(t, c, sc2xDirect, r)
			}
			warm := c.Stats()
			warmCalls := len(r.calls)
			if warm.AtlasEvictions != 0 || warm.AtlasResets != 0 {
				t.Fatalf("unexpected eviction/reset during dual-display warm-up: %+v", warm)
			}

			for i := range 20 {
				s1, s2 := sc1xInv, sc2xInv
				if i%2 == 1 {
					s1, s2 = sc1xDirect, sc2xDirect
				}
				if readback {
					if img := render(t, c, s1, r); !bytes.Equal(img.Pix, ref1x.Pix) {
						t.Fatalf("iter %d (1x): rendered pixels diverged from reference", i)
					}
					if img := render(t, c, s2, r); !bytes.Equal(img.Pix, ref2x.Pix) {
						t.Fatalf("iter %d (2x): rendered pixels diverged from reference", i)
					}
				} else {
					prepareFrame(t, c, s1, r)
					prepareFrame(t, c, s2, r)
				}
			}
			after := c.Stats()
			if after.GlyphUploads != warm.GlyphUploads {
				t.Fatalf("dual-display steady state uploaded %d extra glyphs (want 0)", after.GlyphUploads-warm.GlyphUploads)
			}
			if after.AtlasEvictions != 0 || after.AtlasResets != 0 {
				t.Fatalf("dual-display steady state: evictions=%d resets=%d (want 0, 0)", after.AtlasEvictions, after.AtlasResets)
			}
			if len(r.calls) != warmCalls {
				t.Fatalf("dual-display steady state rasterized %d extra keys (want 0)", len(r.calls)-warmCalls)
			}
		}

		c, _ := recordingContext(t)
		runDual(t, c, false)
		t.Run("pixels", func(t *testing.T) { runDual(t, newTestContext(t), true) })
	})
}

// sizedPatternRaster synthesizes size-dependent masks with unique per-texel
// coverage fingerprints so any atlas packing or copy misplacement is visible.
type sizedPatternRaster struct {
	calls map[scene.GlyphKey]int
}

func newSizedPatternRaster() *sizedPatternRaster {
	return &sizedPatternRaster{calls: map[scene.GlyphKey]int{}}
}

func patternDims(size float32) (w, h int) {
	snapped := scene.SnapGlyphSize(size)
	w = max(8, min(28, int(math.Round(float64(snapped)*0.75))))
	h = max(10, min(36, int(math.Round(float64(snapped)))))
	return w, h
}

func patternTexel(id uint32, size float32, x, y int) uint8 {
	q := uint32(math.Round(float64(scene.SnapGlyphSize(size)) * 64))
	return uint8(32 + (id*37+q*13+uint32(y*29+x*7))%215)
}

func (r *sizedPatternRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	r.calls[k]++
	w, h := patternDims(k.Size)
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.SetAlpha(x, y, color.Alpha{A: patternTexel(k.Glyph, k.Size, x, y)})
		}
	}
	return m, 0, -h, true
}

func TestGlyphAtlasContinuousZoomEvictionAndPixelIntegrity(t *testing.T) {
	runZoom := func(t *testing.T, c *Context, readback bool) {
		t.Helper()
		c.atlas.initial, c.atlas.max = 64, 256
		r := newSizedPatternRaster()

		const (
			canvasW     = 256
			canvasH     = 64
			glyphCount  = 6
			logicalSize = float32(12)
		)

		scales := make([]float32, 0, 68)
		for step := range 67 {
			scales = append(scales, 1.0+float32(step)*0.03)
		}
		scales = append(scales, 3.0)

		for step, scale := range scales {
			gSize := scene.SnapGlyphSize(logicalSize * scale)
			invScale := float32(1) / scale
			rtSize := (gSize * invScale) * scale
			w, h := patternDims(gSize)

			var sc scene.Scene
			sc.Reset(canvasW, canvasH, black)
			for i := range glyphCount {
				id := uint32(i + 1)
				sc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 1, Glyph: id, Size: rtSize},
					X:     float32(8 + i*40),
					Y:     48,
					Color: white,
				})
			}

			if readback {
				img := render(t, c, &sc, r)
				for i := range glyphCount {
					id := uint32(i + 1)
					x0, y0 := 8+i*40, 48-h
					for ly := range h {
						for lx := range w {
							got := img.RGBAAt(x0+lx, y0+ly)
							want := gray(patternTexel(id, gSize, lx, ly))
							if got != want {
								t.Fatalf("step %d scale %.2f glyph %d pixel (%d,%d) = %v, want %v",
									step, scale, id, x0+lx, y0+ly, got, want)
							}
						}
					}
					// Verify adjacent guard pixels stay background black.
					if got := img.RGBAAt(x0-1, y0); got != rgba(black) {
						t.Fatalf("step %d scale %.2f glyph %d left guard = %v, want black", step, scale, id, got)
					}
				}
			} else {
				prepareFrame(t, c, &sc, r)
				if len(c.glyphData) != glyphCount {
					t.Fatalf("step %d scale %.2f: glyphData=%d, want %d", step, scale, len(c.glyphData), glyphCount)
				}
				for i, inst := range c.glyphData {
					k := scene.GlyphKey{Face: 1, Glyph: uint32(i + 1), Size: gSize}
					e, ok := c.atlas.entries[k]
					if !ok || !e.ink {
						t.Fatalf("step %d scale %.2f: missing atlas entry for %+v", step, scale, k)
					}
					if inst.uv[0] != float32(e.x) || inst.uv[1] != float32(e.y) ||
						int(e.x)+int(e.w) > c.atlas.size || int(e.y)+int(e.h) > c.atlas.size {
						t.Fatalf("step %d scale %.2f: invalid UV %v for entry %+v in %dx%d atlas",
							step, scale, inst.uv, e, c.atlas.size, c.atlas.size)
					}
				}
			}

			// Immediate re-render with exact snapped size must hit cache with 0 uploads.
			uploadsAfterRT := c.Stats().GlyphUploads
			var exactSc scene.Scene
			exactSc.Reset(canvasW, canvasH, black)
			for i := range glyphCount {
				exactSc.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 1, Glyph: uint32(i + 1), Size: gSize},
					X:     float32(8 + i*40),
					Y:     48,
					Color: white,
				})
			}
			prepareFrame(t, c, &exactSc, r)
			if c.Stats().GlyphUploads != uploadsAfterRT {
				t.Fatalf("step %d scale %.2f: exact-size repeat uploaded %d glyphs (want 0)",
					step, scale, c.Stats().GlyphUploads-uploadsAfterRT)
			}
		}

		stats := c.Stats()
		if stats.AtlasEvictions == 0 {
			t.Fatalf("expected forced atlas evictions during zoom sweep, got %+v", stats)
		}
		if stats.AtlasResets != 0 {
			t.Fatalf("expected 0 atlas resets during single-frame-fittable zoom sweep, got %+v", stats)
		}
		if stats.GlyphEvictions == 0 {
			t.Fatalf("expected GlyphEvictions > 0, got %+v", stats)
		}
	}

	t.Run("device_eviction", func(t *testing.T) {
		c, _ := recordingContext(t)
		runZoom(t, c, false)
	})
	t.Run("pixels", func(t *testing.T) {
		runZoom(t, newTestContext(t), true)
	})
}

func TestGlyphAtlasEvictionSkipsEmptyRedraw(t *testing.T) {
	t.Run("all_unplaceable_skips_redraw", func(t *testing.T) {
		c, d := recordingContext(t)
		c.atlas.initial, c.atlas.max = 32, 64
		f := newFakeRaster()
		f.solid(1, 8, 8, 255)
		if _, err := c.glyph(key(1), f); err != nil {
			t.Fatal(err)
		}
		// Replace the cached glyph dimensions so cellSize(32, 16) = (33, 17)
		// cannot fit in the current 32x32 packer while remaining in keep.
		entry := c.atlas.entries[key(1)]
		entry.w, entry.h = 32, 16
		c.atlas.entries[key(1)] = entry

		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.AddGlyph(scene.Glyph{Key: key(1), X: 4, Y: 20, Color: white})

		oldTex, oldView, oldGen := c.atlas.texture, c.atlas.view, c.atlas.gen
		callsBefore := len(d.Calls)
		c.cache.frame++
		if err := c.evictGlyphsMode(&sc, nil, nil, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("evictGlyphsMode: %v", err)
		}
		if len(c.glyphData) != 0 {
			t.Fatalf("glyphData len = %d, want 0", len(c.glyphData))
		}
		for _, call := range d.Calls[callsBefore:] {
			if call.Method == "Draw" || call.Method == "CreateTexture" || call.Method == "Submit" {
				t.Fatalf("unexpected GPU redraw call %q when 0 kept glyphs were placed", call.Method)
			}
		}
		if c.atlas.texture != oldTex || c.atlas.view != oldView || c.atlas.gen != oldGen {
			t.Fatalf("atlas texture/gen changed when redraw was skipped")
		}
		if len(c.atlas.entries) != 0 {
			t.Fatalf("unplaceable kept entry remained in atlas: %+v", c.atlas.entries)
		}
		if c.atlas.packer.nextY != 0 || len(c.atlas.packer.shelves) != 0 {
			t.Fatalf("atlas packer not reset: %+v", c.atlas.packer)
		}
		stats := c.Stats()
		if stats.AtlasEvictions != 1 || stats.GlyphEvictions != 1 {
			t.Fatalf("stats = %+v, want AtlasEvictions=1 GlyphEvictions=1", stats)
		}

		// Subsequent normal frames continue uploading and rendering cleanly.
		prepareFrame(t, c, &sc, f)
		if !c.atlas.entries[key(1)].ink || len(c.glyphData) != 1 {
			t.Fatalf("atlas did not recover after skipped redraw: entries=%+v glyphData=%d", c.atlas.entries, len(c.glyphData))
		}
	})

	t.Run("partial_placeable_redraws", func(t *testing.T) {
		c, d := recordingContext(t)
		c.atlas.initial, c.atlas.max = 32, 64
		f := newFakeRaster()
		f.solid(1, 8, 8, 255)
		f.solid(2, 8, 8, 255)
		if _, err := c.glyph(key(1), f); err != nil {
			t.Fatal(err)
		}
		if _, err := c.glyph(key(2), f); err != nil {
			t.Fatal(err)
		}
		unfit := c.atlas.entries[key(1)]
		unfit.w, unfit.h = 32, 16
		c.atlas.entries[key(1)] = unfit

		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.AddGlyph(scene.Glyph{Key: key(1), X: 4, Y: 20, Color: white})
		sc.AddGlyph(scene.Glyph{Key: key(2), X: 20, Y: 20, Color: white})

		callsBefore := len(d.Calls)
		c.cache.frame++
		if err := c.evictGlyphsMode(&sc, nil, nil, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatalf("evictGlyphsMode: %v", err)
		}
		draws := 0
		for _, call := range d.Calls[callsBefore:] {
			if call.Method == "Draw" {
				draws++
			}
		}
		if draws != 1 {
			t.Fatalf("Draw calls = %d, want 1", draws)
		}
		if _, ok := c.atlas.entries[key(1)]; ok {
			t.Fatal("unplaceable glyph 1 should have been dropped")
		}
		if !c.atlas.entries[key(2)].ink {
			t.Fatal("placeable glyph 2 should have been retained")
		}
		stats := c.Stats()
		if stats.AtlasEvictions != 1 || stats.GlyphEvictions != 1 {
			t.Fatalf("stats = %+v, want AtlasEvictions=1 GlyphEvictions=1", stats)
		}
	})
}
