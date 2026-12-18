//go:build darwin && arm64 && !ios

package gpu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func newMetalContextWithInFlight(tb testing.TB, k int) (*Context, *metalnative.Device) {
	tb.Helper()
	dev, rep, err := metalnative.OpenWithOptions(metalnative.OpenOptions{MaxInFlight: k})
	if err != nil {
		tb.Fatalf("OpenWithOptions(MaxInFlight=%d): %v", k, err)
	}
	if rep == nil {
		dev.Close()
		tb.Fatalf("OpenWithOptions(MaxInFlight=%d) returned nil report", k)
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("newContext(metal): %v", err)
	}
	tb.Cleanup(func() {
		if err := c.DeviceError(); err != nil {
			tb.Errorf("device error: %v", err)
		}
		c.Close()
	})
	return c, dev
}

func assertChannelMaxDiff(tb testing.TB, name string, got, want *image.RGBA, maxTol int) {
	tb.Helper()
	if got.Rect != want.Rect {
		tb.Fatalf("%s rect = %v, want %v", name, got.Rect, want.Rect)
	}
	d, pt := maxDiff(got, want)
	if d > maxTol {
		tb.Fatalf("%s max channel diff = %d at %v (got %v, want %v), limit %d",
			name, d, pt, got.RGBAAt(pt.X, pt.Y), want.RGBAAt(pt.X, pt.Y), maxTol)
	}
}

func dynamicImageVersion(w, h, version int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			r := uint8((x*17 + version*41 + 13) & 0xff)
			g := uint8((y*23 + version*29 + 37) & 0xff)
			b := uint8(((x^y)*19 + version*53 + 7) & 0xff)
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func dynamicMaskVersion(w, h, version int) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.SetAlpha(x, y, color.Alpha{A: uint8(48 + ((x*11 + y*17 + version*31) % 200))})
		}
	}
	return m
}

func configureDynamicCacheBudgets(c *Context) {
	c.atlas.initial = 32
	c.atlas.max = 64
	c.cache.budget = 16 << 10
	c.cache.maxIdle = 1
	c.maskCache.budget = 0
	c.maskCache.max = 2
	c.maskCache.maxIdle = 1
}

func registerDynamicGlyphGroups(f *fakeRaster) {
	// 4 groups of 16x16 glyphs (64 glyphs total) to exercise atlas growth and eviction
	// when atlas max is constrained to 64x64.
	for gid := uint32(1); gid <= 64; gid++ {
		m := image.NewAlpha(image.Rect(0, 0, 14, 14))
		for y := range 14 {
			for x := range 14 {
				m.SetAlpha(x, y, color.Alpha{texel(gid, x%8, y%8)})
			}
		}
		f.masks[gid] = fakeGlyph{mask: m, ox: 0, oy: -14}
	}
}

func buildDynamicAlternatingFrame(imgs [8]*image.RGBA, frame, w, h int) *scene.Scene {
	var sc scene.Scene
	state := frame & 1
	bg := scene.Color{R: 0.06, G: 0.08, B: 0.12, A: 1}
	if state == 1 {
		bg = scene.Color{R: 0.12, G: 0.07, B: 0.09, A: 1}
	}
	sc.Reset(w, h, bg)

	// Two-state background layout + transformed layer.
	cardX := float32(12 + state*18)
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: cardX, Y: 14, W: float32(w) - 48, H: float32(h) - 28},
		Radii:  scene.UniformRadii(12),
		Blur:   8,
		Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.45},
	})
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: cardX, Y: 14, W: float32(w) - 48, H: float32(h) - 28},
		Fill:        scene.Color{R: 0.16, G: 0.22 + float32(state)*0.08, B: 0.31, A: 0.92},
		BorderColor: scene.Color{R: 0.75, G: 0.85, B: 0.95, A: 0.7},
		BorderWidth: 1.5,
		Radii:       scene.UniformRadii(10),
	})

	// 4 glyph groups cycling across frames to trigger atlas growth and eviction.
	group := frame % 4
	baseGlyph := uint32(group*16 + 1)
	sc.PushClip(scene.Rect{X: cardX + 4, Y: 18, W: float32(w) - 56, H: float32(h) - 36})
	for i := range 16 {
		gid := baseGlyph + uint32(i)
		sc.AddGlyph(scene.Glyph{
			Key:   key(gid),
			X:     cardX + 12 + float32(i*16%(max(w-80, 32))),
			Y:     float32(38 + (i/4)*18),
			Color: white,
		})
	}

	// Same-frame multi-version images + cross-frame same-key updates (8 versions total).
	vPrimary := frame % 8
	vSecondary := (frame + 3) % 8
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: cardX + 10, Y: 54, W: 28, H: 28},
		Src:     imgs[vPrimary],
		Key:     100 + uint64(frame%2), // Same-key overwrite with same or updated dimensions.
		Radii:   scene.UniformRadii(4),
		Opacity: 0.9,
	})
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: cardX + 46, Y: 54, W: 24, H: 24},
		Src:     imgs[vSecondary],
		Key:     200 + uint64(vSecondary),
		Opacity: 0.85,
	})

	// Rotating mask keys so maskCache.maxIdle=1 evicts old masks and reuses slots.
	maskVer := frame % 6
	sc.AddMask(scene.Mask{
		X:     cardX + 80,
		Y:     52,
		Src:   dynamicMaskVersion(24, 24, maskVer),
		Key:   uint64(300 + frame),
		Color: scene.Color{R: 0.95, G: 0.65, B: 0.25, A: 0.85},
	})
	sc.PopClip()

	// Dynamic transformed overlay layer.
	layerBounds := scene.Rect{X: cardX + 14, Y: float32(h) - 56, W: 64, H: 36}
	sc.PushLayer(scene.Layer{
		Bounds:   layerBounds,
		Opacity:  0.82,
		Scale:    0.92 + float32(state)*0.08,
		Rotation: float32(state) * 0.08,
		Origin:   scene.Point{X: layerBounds.X + 32, Y: layerBounds.Y + 18},
	})
	sc.AddQuad(scene.Quad{
		Bounds: layerBounds,
		Fill:   scene.Color{R: 0.3, G: 0.78, B: 0.45, A: 0.9},
		Radii:  scene.UniformRadii(6),
	})
	sc.PopLayer()
	return &sc
}

func runAlternatingSequence(t *testing.T, c *Context, frames int) []*image.RGBA {
	t.Helper()
	configureDynamicCacheBudgets(c)
	f := newFakeRaster()
	registerDynamicGlyphGroups(f)

	var imgs [8]*image.RGBA
	for v := range 8 {
		// Alternate sizes on odd/even versions so same-key updates exercise both
		// in-place overwrite and resized texture replacement.
		size := 24
		if v >= 4 {
			size = 32
		}
		imgs[v] = dynamicImageVersion(size, size, v)
	}

	out := make([]*image.RGBA, frames)
	for frame := range frames {
		sc := buildDynamicAlternatingFrame(imgs, frame, 160, 128)
		out[frame] = render(t, c, sc, f)
	}
	return out
}

func TestMetalMultiSlotAtlasImagesAndGlyphsConsistency(t *testing.T) {
	const totalFrames = 36

	wgpuCtx := newTestContext(t)
	wgpuFrames := runAlternatingSequence(t, wgpuCtx, totalFrames)

	k1Ctx, _ := newMetalContextWithInFlight(t, 1)
	k1Frames := runAlternatingSequence(t, k1Ctx, totalFrames)
	for i := range totalFrames {
		assertChannelMaxDiff(t, fmt.Sprintf("K1 vs wgpu frame %d", i), k1Frames[i], wgpuFrames[i], 1)
	}

	for _, k := range []int{3, 4} {
		t.Run(fmt.Sprintf("K=%d", k), func(t *testing.T) {
			c, _ := newMetalContextWithInFlight(t, k)
			got := runAlternatingSequence(t, c, totalFrames)
			for i := range totalFrames {
				if !bytes.Equal(got[i].Pix, k1Frames[i].Pix) {
					pt, a, b := firstDifference(got[i], k1Frames[i])
					t.Fatalf("K=%d frame %d differs from K=1 at %v: got=%v k1=%v", k, i, pt, a, b)
				}
				assertChannelMaxDiff(t, fmt.Sprintf("K=%d vs wgpu frame %d", k, i), got[i], wgpuFrames[i], 1)
			}
			st := c.Stats()
			if st.AtlasGrowths == 0 || st.AtlasEvictions == 0 || st.MaskEvictions == 0 {
				t.Fatalf("expected atlas growth, atlas eviction, and mask eviction; stats=%+v", st)
			}
		})
	}
}

func verifyAtlasPixelGrid(t *testing.T, img *image.RGBA, ids []uint32) {
	t.Helper()
	for idx, id := range ids {
		bx, by := (idx%8)*8, (idx/8)*8
		for y := range 8 {
			for x := range 8 {
				want := texel(id, x, y)
				got := img.RGBAAt(bx+x, by+y)
				if !near(got, color.RGBA{want, want, want, 255}, 1) {
					t.Fatalf("glyph %d (%d,%d) pixel (%d,%d) = %v, want gray(%d)", id, bx+x, by+y, x, y, got, want)
				}
			}
		}
	}
}

func runAtlasPixelSuites(t *testing.T, k int) [][]*image.RGBA {
	t.Helper()
	var snapshots [][]*image.RGBA

	// 1. Atlas growth suite.
	cGrow, _ := newMetalContextWithInFlight(t, k)
	cGrow.atlas.initial, cGrow.atlas.max = 32, 256
	f := newFakeRaster()
	var growImgs []*image.RGBA
	for _, n := range []uint32{9, 32, 64} {
		sc := gridScene(f, 0, n)
		img := render(t, cGrow, sc, f)
		verifyAtlasPixelGrid(t, img, ids(0, n))
		growImgs = append(growImgs, img)
	}
	if cGrow.Stats().AtlasGrowths == 0 {
		t.Fatalf("expected AtlasGrowths > 0, stats=%+v", cGrow.Stats())
	}
	snapshots = append(snapshots, growImgs)

	// 2. Atlas eviction suite.
	cEvictCtx, _ := newMetalContextWithInFlight(t, k)
	cEvictCtx.atlas.initial, cEvictCtx.atlas.max = 32, 32
	fEvict := newFakeRaster()
	_ = render(t, cEvictCtx, gridScene(fEvict, 0, 9), fEvict)
	scEvict := listScene(fEvict, 20, 6, 7, 8)
	imgEvict := render(t, cEvictCtx, scEvict, fEvict)
	verifyAtlasPixelGrid(t, imgEvict, []uint32{20, 6, 7, 8})
	if cEvictCtx.Stats().AtlasEvictions == 0 {
		t.Fatalf("expected AtlasEvictions > 0, stats=%+v", cEvictCtx.Stats())
	}
	snapshots = append(snapshots, []*image.RGBA{imgEvict})

	// 3. Atlas scrolling suite across sliding windows.
	cScroll, _ := newMetalContextWithInFlight(t, k)
	cScroll.atlas.initial, cScroll.atlas.max = 64, 64
	fScroll := newFakeRaster()
	var scrollImgs []*image.RGBA
	for start := uint32(0); start < 32; start += 4 {
		active := ids(start, start+8)
		img := render(t, cScroll, listScene(fScroll, active...), fScroll)
		verifyAtlasPixelGrid(t, img, active)
		scrollImgs = append(scrollImgs, img)
	}
	snapshots = append(snapshots, scrollImgs)

	// 4. Atlas reset suite clearing and rebuilding entries on an active context.
	cReset, _ := newMetalContextWithInFlight(t, k)
	cReset.atlas.initial, cReset.atlas.max = 32, 32
	fReset := newFakeRaster()
	_ = render(t, cReset, gridScene(fReset, 0, 8), fReset)
	cReset.resetAtlas()
	imgReset := render(t, cReset, listScene(fReset, 1, 2, 3, 4, 5), fReset)
	verifyAtlasPixelGrid(t, imgReset, []uint32{1, 2, 3, 4, 5})
	if cReset.Stats().AtlasResets == 0 {
		t.Fatalf("expected AtlasResets > 0, stats=%+v", cReset.Stats())
	}
	snapshots = append(snapshots, []*image.RGBA{imgReset})

	return snapshots
}

func pushRandomBatchClip(sc *scene.Scene, rng *rand.Rand, clipDepth *int) {
	if *clipDepth >= 3 {
		return
	}
	r := scene.Rect{
		X: float32(rng.IntN(220) - 20), Y: float32(rng.IntN(220) - 20),
		W: float32(20 + rng.IntN(160)), H: float32(20 + rng.IntN(160)),
	}
	switch rng.IntN(3) {
	case 0:
		sc.PushClip(r)
	case 1:
		sc.PushRoundedClip(r, [4]float32{float32(rng.IntN(18)), float32(rng.IntN(18)), float32(rng.IntN(18)), float32(rng.IntN(18))})
	case 2:
		sc.PushInsetClip(r, scene.UniformRadii(float32(rng.IntN(12))), [4]float32{2, 3, 2, 3})
	}
	*clipDepth++
}

func pushRandomBatchLayer(sc *scene.Scene, rng *rand.Rand, step int, layerDepth *int) {
	if *layerDepth >= 2 || step >= 75 {
		return
	}
	bx, by := float32(rng.IntN(180)-10), float32(rng.IntN(180)-10)
	bw, bh := float32(24+rng.IntN(72)), float32(24+rng.IntN(72))
	bounds := scene.Rect{X: bx, Y: by, W: bw, H: bh}
	origin := scene.Point{X: bx + bw*0.5, Y: by + bh*0.5}
	switch rng.IntN(3) {
	case 0:
		sc.PushLayer(scene.Layer{Bounds: bounds, Opacity: 0.75, Scale: 0.85, Rotation: 0.15, Origin: origin})
	case 1:
		lt := scene.NewLayerTransform(mul4(perspective4(500), rotateY4(deg(20+float64(rng.IntN(20))))), true)
		sc.PushTransformedLayer(scene.Layer{Bounds: bounds, Opacity: 0.85, Scale: 1, Origin: origin}, lt)
	case 2:
		sc.PushLayer(plainLayer(bounds, 0.7))
	}
	*layerDepth++
}

func buildRandomSeedScene(seed uint64) (*scene.Scene, scene.GlyphRasterizer) {
	f := newFakeRaster()
	for id := uint32(1); id <= 6; id++ {
		f.solid(id, int(4+id), int(5+id), uint8(160+id*15))
	}
	img1 := patternImage(12, 12)
	img2 := solidImage(8, 8, rgba(green))
	mask1 := coverageMask(10, 10)
	mask2 := coverageMask(8, 12)

	rng := rand.New(rand.NewPCG(seed, 0x6261746368))
	var sc scene.Scene
	const W, H = 256, 256
	sc.Reset(W, H, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})

	clipDepth := 0
	layerDepth := 0
	for step := range 85 {
		switch rng.IntN(12) {
		case 0:
			pushRandomBatchClip(&sc, rng, &clipDepth)
		case 1:
			if clipDepth > 0 {
				sc.PopClip()
				clipDepth--
			}
		case 2:
			pushRandomBatchLayer(&sc, rng, step, &layerDepth)
		case 3:
			if layerDepth > 0 {
				sc.PopLayer()
				layerDepth--
			}
		case 4, 5:
			x, y := float32(rng.IntN(280)-30), float32(rng.IntN(280)-30)
			w, h := float32(4+rng.IntN(50)), float32(4+rng.IntN(50))
			if rng.IntN(25) == 0 {
				x, y, w, h = -1e10, -1e10, 2e10, 2e10
			}
			sc.AddQuad(scene.Quad{
				Bounds:      scene.Rect{X: x, Y: y, W: w, H: h},
				Fill:        scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.3 + 0.7*rng.Float32()},
				BorderColor: scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.8},
				BorderWidth: float32(rng.IntN(3)),
				Radii:       scene.UniformRadii(float32(rng.IntN(10))),
			})
		case 6:
			sc.AddShadow(scene.Shadow{
				Bounds: scene.Rect{X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), W: float32(8 + rng.IntN(40)), H: float32(8 + rng.IntN(40))},
				Radii:  scene.UniformRadii(float32(rng.IntN(8))),
				Blur:   float32(rng.IntN(10)),
				Spread: float32(rng.IntN(7) - 3),
				Color:  scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.4 + 0.5*rng.Float32()},
			})
		case 7, 8:
			nGlyphs := 1 + rng.IntN(4)
			col := scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.4 + 0.6*rng.Float32()}
			for range nGlyphs {
				sc.AddGlyph(scene.Glyph{
					Key:   key(uint32(1 + rng.IntN(6))),
					X:     float32(rng.IntN(260) - 10),
					Y:     float32(rng.IntN(260) - 10),
					Color: col,
				})
			}
		case 9:
			k := uint64(1 + rng.IntN(2))
			src := img1
			if k == 2 {
				src = img2
			}
			sc.AddImage(scene.Image{
				Bounds:  scene.Rect{X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), W: float32(8 + rng.IntN(28)), H: float32(8 + rng.IntN(28))},
				Src:     src,
				Key:     k,
				Radii:   scene.UniformRadii(float32(rng.IntN(6))),
				Opacity: 0.4 + 0.6*rng.Float32(),
			})
		case 10:
			k := uint64(10 + rng.IntN(2))
			src := mask1
			if k == 11 {
				src = mask2
			}
			sc.AddMask(scene.Mask{
				X:     float32(rng.IntN(240) - 10),
				Y:     float32(rng.IntN(240) - 10),
				Src:   src,
				Key:   k,
				Color: scene.Color{R: rng.Float32(), G: rng.Float32(), B: rng.Float32(), A: 0.5 + 0.5*rng.Float32()},
			})
		case 11:
			sc.SetTransform(scene.Transform{Scale: 0.5 + 0.5*rng.Float32(), X: float32(rng.IntN(20) - 10), Y: float32(rng.IntN(20) - 10)})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(rng.IntN(200)), Y: float32(rng.IntN(200)), W: 24, H: 18}, Fill: scene.Color{R: 0.9, G: 0.4, B: 0.2, A: 0.7}})
			sc.SetTransform(scene.Identity)
		}
	}
	for layerDepth > 0 {
		sc.PopLayer()
		layerDepth--
	}
	for clipDepth > 0 {
		sc.PopClip()
		clipDepth--
	}
	return &sc, f
}

func TestMetalMultiSlotAtlasAndBatchConsistency(t *testing.T) {
	k1Ctx, _ := newMetalContextWithInFlight(t, 1)
	k1Atlas := runAtlasPixelSuites(t, 1)
	k1Seeds := make(map[uint64]*image.RGBA, 8)
	for seed := uint64(1); seed <= 8; seed++ {
		sc, f := buildRandomSeedScene(seed)
		assert2x2ZeroPixelDiff(t, k1Ctx, sc, f)
		k1Seeds[seed], _ = renderWithModes(t, k1Ctx, sc, f, false, false)
	}

	for _, k := range []int{3, 4} {
		t.Run(fmt.Sprintf("K=%d", k), func(t *testing.T) {
			c, _ := newMetalContextWithInFlight(t, k)
			gotAtlas := runAtlasPixelSuites(t, k)
			for sIdx := range k1Atlas {
				for fIdx := range k1Atlas[sIdx] {
					if !bytes.Equal(gotAtlas[sIdx][fIdx].Pix, k1Atlas[sIdx][fIdx].Pix) {
						t.Fatalf("K=%d atlas suite %d frame %d differed from K=1", k, sIdx, fIdx)
					}
				}
			}

			for seed := uint64(1); seed <= 8; seed++ {
				sc, f := buildRandomSeedScene(seed)
				assert2x2ZeroPixelDiff(t, c, sc, f)
				got, _ := renderWithModes(t, c, sc, f, false, false)
				if !bytes.Equal(got.Pix, k1Seeds[seed].Pix) {
					pt, a, b := firstDifference(got, k1Seeds[seed])
					t.Fatalf("K=%d seed=%d differs from K=1 at %v: got=%v want=%v", k, seed, pt, a, b)
				}
			}
		})
	}
}

func submitSceneFrameReadback(t *testing.T, c *Context, dev *metalnative.Device, rq *metalnative.ReadbackQueue,
	tex webgpu.Texture, view webgpu.TextureView, sc *scene.Scene, raster scene.GlyphRasterizer,
	format webgpu.TextureFormat, frameID uint64, onDone func(metalnative.ReadbackResult)) *metalnative.ReadbackTicket {
	t.Helper()
	w, h, err := c.validateOffscreenScene(sc)
	if err != nil {
		t.Fatalf("validateOffscreenScene frame %d: %v", frameID, err)
	}
	if err := c.prepareOffscreenScene(sc, raster, w, h, format); err != nil {
		t.Fatalf("prepareOffscreenScene frame %d: %v", frameID, err)
	}
	spec := metalnative.ReadbackTargetSpec{
		Width:    uint32(w),
		Height:   uint32(h),
		Format:   format,
		PackRGBA: true,
	}
	tk, err := rq.Begin(frameID, spec, onDone)
	if err != nil {
		t.Fatalf("ReadbackQueue.Begin frame %d: %v", frameID, err)
	}
	if err := c.encodeAndSubmitOffscreen(sc, tex, view, format, tk.Buffer(), int(tk.BytesPerRow())); err != nil {
		rq.Abort(tk, err)
		t.Fatalf("encodeAndSubmitOffscreen frame %d: %v", frameID, err)
	}
	rq.Commit(tk, dev.LastSubmittedSeq())
	return tk
}

func createRenderTargetRing(t *testing.T, dev *metalnative.Device, count, w, h int, format webgpu.TextureFormat) ([]webgpu.Texture, []webgpu.TextureView) {
	t.Helper()
	texs := make([]webgpu.Texture, count)
	views := make([]webgpu.TextureView, count)
	for i := range count {
		texs[i] = dev.CreateTexture(webgpu.TextureDescriptor{
			Label:  "multislot_target",
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1},
			Format: format,
		})
		views[i] = dev.CreateTextureView(texs[i])
	}
	t.Cleanup(func() {
		for i := range count {
			dev.ReleaseTextureView(views[i])
			dev.ReleaseTexture(texs[i])
		}
	})
	return texs, views
}

func TestMetalContextContinuousAsyncReadback(t *testing.T) {
	const totalBeats = 36
	const cancelBeat = 19
	const w, h = 160, 128

	for _, tc := range []struct {
		name   string
		k      int
		format webgpu.TextureFormat
	}{
		{name: "K3_RGBA8", k: 3, format: webgpu.TextureFormatRGBA8Unorm},
		{name: "K4_BGRA8", k: 4, format: webgpu.TextureFormatBGRA8Unorm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Compute synchronous Context reference images for all frames.
			refCtx, _ := newMetalContextWithInFlight(t, 1)
			configureDynamicCacheBudgets(refCtx)
			refRaster := newFakeRaster()
			registerDynamicGlyphGroups(refRaster)
			var imgs [8]*image.RGBA
			for v := range 8 {
				imgs[v] = dynamicImageVersion(28, 28, v)
			}
			wantDigests := make([][32]byte, totalBeats+1)
			wantPixels := make([][]byte, totalBeats+1)
			for beat := 1; beat <= totalBeats; beat++ {
				sc := buildDynamicAlternatingFrame(imgs, beat-1, w, h)
				img, err := refCtx.renderImage(sc, refRaster, tc.format)
				if err != nil {
					t.Fatalf("reference renderImage beat %d: %v", beat, err)
				}
				wantPixels[beat] = img.Pix
				wantDigests[beat] = sha256.Sum256(img.Pix)
			}

			// Run continuous async readback with Context + ReadbackQueue on K in-flight slots.
			c, dev := newMetalContextWithInFlight(t, tc.k)
			configureDynamicCacheBudgets(c)
			f := newFakeRaster()
			registerDynamicGlyphGroups(f)

			texs, views := createRenderTargetRing(t, dev, tc.k, w, h, tc.format)
			rq := metalnative.NewReadbackQueue(dev, metalnative.ReadbackOptions{
				Capacity:     tc.k,
				Backpressure: metalnative.BackpressureWait,
			})
			t.Cleanup(rq.Close)

			type captured struct {
				res    metalnative.ReadbackResult
				copyAt []byte
			}
			var delivered []captured
			seenIDs := make(map[uint64]int)
			deferRemaining := 0

			for beat := 1; beat <= totalBeats; beat++ {
				if beat%17 == 0 {
					deferRemaining = 2
				}
				sc := buildDynamicAlternatingFrame(imgs, beat-1, w, h)
				slot := (beat - 1) % tc.k
				tk := submitSceneFrameReadback(t, c, dev, rq, texs[slot], views[slot], sc, f, tc.format, uint64(beat), func(res metalnative.ReadbackResult) {
					seenIDs[res.RequestID]++
					delivered = append(delivered, captured{
						res:    res,
						copyAt: append([]byte(nil), res.Data...),
					})
				})
				if beat == cancelBeat {
					if !rq.Cancel(tk.RequestID()) {
						t.Fatalf("Cancel beat %d failed", beat)
					}
				}
				if deferRemaining > 0 {
					deferRemaining--
					continue
				}
				rq.Poll()
			}
			// Drain tail without any next logical frame.
			rq.Drain()

			if len(delivered) != totalBeats {
				t.Fatalf("delivered = %d, want %d", len(delivered), totalBeats)
			}
			var prevSeq uint64
			for i, item := range delivered {
				beat := i + 1
				if item.res.FrameID != uint64(beat) || item.res.RequestID != uint64(beat) {
					t.Fatalf("delivery %d out of order: got FrameID=%d ReqID=%d", i, item.res.FrameID, item.res.RequestID)
				}
				if seenIDs[item.res.RequestID] != 1 {
					t.Fatalf("RequestID %d delivered %d times", item.res.RequestID, seenIDs[item.res.RequestID])
				}
				if item.res.SubmitSeq <= prevSeq {
					t.Fatalf("non-monotonic SubmitSeq at %d: %d <= %d", i, item.res.SubmitSeq, prevSeq)
				}
				prevSeq = item.res.SubmitSeq
				if beat == cancelBeat {
					if !errors.Is(item.res.Err, metalnative.ErrReadbackCancelled) {
						t.Fatalf("cancelled beat %d err = %v, want ErrReadbackCancelled", beat, item.res.Err)
					}
					continue
				}
				if item.res.Err != nil {
					t.Fatalf("beat %d failed: %v", beat, item.res.Err)
				}
				if !bytes.Equal(item.copyAt, wantPixels[beat]) || !bytes.Equal(item.res.Data, wantPixels[beat]) {
					t.Fatalf("beat %d async pixels diverged from sync RenderImage", beat)
				}
				if sha256.Sum256(item.res.Data) != wantDigests[beat] {
					t.Fatalf("beat %d digest mismatch", beat)
				}
			}
		})
	}
}

func runLifetimeScenario(t *testing.T, k, w, h int, intermittent bool) {
	t.Helper()
	const totalFrames = 24
	const format = webgpu.TextureFormatRGBA8Unorm

	c, dev := newMetalContextWithInFlight(t, k)
	configureDynamicCacheBudgets(c)
	f := newFakeRaster()
	registerDynamicGlyphGroups(f)

	var imgs [8]*image.RGBA
	for v := range 8 {
		size := 64
		if v >= 4 {
			size = 96
		}
		imgs[v] = dynamicImageVersion(size, size, v)
	}

	texs, views := createRenderTargetRing(t, dev, k, w, h, format)
	rq := metalnative.NewReadbackQueue(dev, metalnative.ReadbackOptions{
		Capacity:     k,
		Backpressure: metalnative.BackpressureWait,
	})
	t.Cleanup(rq.Close)

	var delivered int
	for frame := 1; frame <= totalFrames; frame++ {
		sc := buildDynamicAlternatingFrame(imgs, frame-1, w, h)
		slot := (frame - 1) % k
		submitSceneFrameReadback(t, c, dev, rq, texs[slot], views[slot], sc, f, format, uint64(frame), func(res metalnative.ReadbackResult) {
			delivered++
			if res.Err != nil {
				t.Errorf("frame %d failed: %v", res.FrameID, res.Err)
				return
			}
			if len(res.Data) != w*h*4 {
				t.Errorf("frame %d payload len = %d, want %d", res.FrameID, len(res.Data), w*h*4)
			}
		})
		if intermittent && frame%k == 0 {
			time.Sleep(15 * time.Millisecond)
			rq.Poll()
		}
	}

	// Independent drain with no subsequent frame.
	rq.Drain()
	if delivered != totalFrames {
		t.Fatalf("delivered = %d, want %d", delivered, totalFrames)
	}
	stAfterDrain := rq.Stats()
	if stAfterDrain.Pending != 0 || stAfterDrain.PeakPooledStaging > rq.Capacity() ||
		dev.CompletedSeq() != dev.LastSubmittedSeq() {
		t.Fatalf("post-drain state invalid: stats=%+v completed=%d submitted=%d",
			stAfterDrain, dev.CompletedSeq(), dev.LastSubmittedSeq())
	}

	// Stop readback, ensure pooled staging buffers release immediately, then continue normal rendering.
	rq.Stop()
	stAfterStop := rq.Stats()
	if stAfterStop.PooledStaging != 0 || stAfterStop.StagingReleased != stAfterStop.StagingCreated {
		t.Fatalf("Stop did not release all staging buffers: %+v", stAfterStop)
	}
	for frame := range 10 {
		sc := buildDynamicAlternatingFrame(imgs, totalFrames+frame, w, h)
		if _, err := c.RenderImage(sc, f); err != nil {
			t.Fatalf("post-Stop RenderImage %d failed: %v", frame, err)
		}
	}

	rq.Close()
	dev.WaitIdle()
	stClose := rq.Stats()
	if stClose.PooledStaging != 0 || stClose.Pending != 0 || stClose.StagingReleased != stClose.StagingCreated {
		t.Fatalf("post-Close readback leak: %+v", stClose)
	}
	t.Logf("K=%d %dx%d intermittent=%v: accepted=%d delivered=%d stagingCreated=%d stagingReused=%d stagingReleased=%d peakPool=%d",
		k, w, h, intermittent, stClose.Accepted, stClose.Delivered, stClose.StagingCreated,
		stClose.StagingReused, stClose.StagingReleased, stClose.PeakPooledStaging)
}

func TestMetalMultiSlotLifetimeAndBalance(t *testing.T) {
	resolutions := [][2]int{{1024, 640}, {2560, 1440}}
	for _, k := range []int{1, 3, 4} {
		for _, res := range resolutions {
			for _, intermittent := range []bool{false, true} {
				name := fmt.Sprintf("K=%d_%dx%d_intermittent=%v", k, res[0], res[1], intermittent)
				t.Run(name, func(t *testing.T) {
					runLifetimeScenario(t, k, res[0], res[1], intermittent)
				})
			}
		}
	}
}
