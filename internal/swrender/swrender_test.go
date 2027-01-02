package swrender

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

type stubGlyphRasterizer struct {
	calls int
	fn    func(key scene.GlyphKey) (*image.Alpha, int, int, bool)
}

func (s *stubGlyphRasterizer) RasterizeGlyph(key scene.GlyphKey) (*image.Alpha, int, int, bool) {
	s.calls++
	if s.fn != nil {
		return s.fn(key)
	}
	return nil, 0, 0, false
}

type toneStubRasterizer struct {
	stubGlyphRasterizer
	bucketFaces map[uint32]bool
}

func (t *toneStubRasterizer) GlyphToneBuckets(face uint32) bool {
	return t.bucketFaces[face]
}

func solidAlpha(w, h int, v uint8) *image.Alpha {
	img := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetAlpha(x, y, color.Alpha{A: v})
		}
	}
	return img
}

func solidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func nearRGBA(a, b color.RGBA, tol int) bool {
	diff := func(x, y uint8) bool {
		d := int(x) - int(y)
		return d >= -tol && d <= tol
	}
	return diff(a.R, b.R) && diff(a.G, b.G) && diff(a.B, b.B) && diff(a.A, b.A)
}

func TestValidationAndFrameBudgets(t *testing.T) {
	var nilR *Renderer
	if _, err := nilR.RenderImage(nil, nil); err == nil {
		t.Fatal("expected error for nil Renderer")
	}
	r := New()
	if _, err := r.RenderImage(nil, nil); err == nil {
		t.Fatal("expected error for nil scene")
	}

	// Oversized dimensions fail before allocating any buffer (safe on js/wasm).
	for _, dim := range [][2]int{{0, 10}, {10, 0}, {16385, 1}, {1, 16385}, {9000, 9000}} {
		var big scene.Scene
		big.Width, big.Height = dim[0], dim[1]
		if _, err := r.RenderImage(&big, nil); err == nil {
			t.Fatalf("expected error for dimensions %dx%d", dim[0], dim[1])
		}
	}
	if r.frame != 0 {
		t.Fatalf("failed validation bumped r.frame to %d", r.frame)
	}

	// Invalid clip masks (Parent=-2, forward parent, depth > MaxClipMaskDepth).
	t.Run("clip_mask_validation", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(16, 16, scene.Color{A: 1})
		sc.ClipMasks = []scene.ClipMask{{Parent: -2}}
		if _, err := r.RenderImage(&sc, nil); err == nil {
			t.Fatal("expected error for Parent=-2")
		}
		sc.ClipMasks = []scene.ClipMask{{Parent: 0}}
		if _, err := r.RenderImage(&sc, nil); err == nil {
			t.Fatal("expected error for self/forward Parent")
		}
		sc.ClipMasks = make([]scene.ClipMask, scene.MaxClipMaskDepth+1)
		for i := range sc.ClipMasks {
			sc.ClipMasks[i].Parent = int32(i - 1)
		}
		if _, err := r.RenderImage(&sc, nil); err == nil {
			t.Fatal("expected error for clip depth > MaxClipMaskDepth")
		}
	})

	// Invalid commands, ranges, filter, unended layers, malformed pixels.
	t.Run("commands_and_malformed_pixels", func(t *testing.T) {
		cases := []struct {
			name   string
			build  func() *scene.Scene
			raster scene.GlyphRasterizer
		}{
			{
				name: "bad_clip_index",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdClip, Start: 99}}
					return &sc
				},
			},
			{
				name: "bad_clip_mask_index",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Clips = []scene.Clip{{MaskIndex: 5}}
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdClip, Start: 0}}
					return &sc
				},
			},
			{
				name: "bad_layer_order",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Layers = []scene.Layer{{Bounds: scene.Rect{W: 4, H: 4}, Opacity: 1, Scale: 1}}
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdLayer, Start: 1}}
					return &sc
				},
			},
			{
				name: "bad_layer_transform_index",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Layers = []scene.Layer{{Bounds: scene.Rect{W: 4, H: 4}, Opacity: 1, Scale: 1, TransformPlusOne: 2}}
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdLayer, Start: 0}, {Kind: scene.CmdLayerEnd, Start: 0}}
					return &sc
				},
			},
			{
				name: "mismatched_layer_end",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdLayerEnd, Start: 0}}
					return &sc
				},
			},
			{
				name: "unended_layer",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Layers = []scene.Layer{{Bounds: scene.Rect{W: 4, H: 4}, Opacity: 1, Scale: 1}}
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdLayer, Start: 0}}
					return &sc
				},
			},
			{
				name: "unknown_cmd",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdKind(250)}}
					return &sc
				},
			},
			{
				name: "range_out_of_bounds",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdQuads, Start: 0, End: 5}}
					return &sc
				},
			},
			{
				name: "glyphs_nil_raster",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 1, Size: 12}, X: 2, Y: 12, Color: scene.Color{R: 1, A: 1}})
					return &sc
				},
			},
			{
				name: "invalid_image_filter",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.Images = []scene.Image{{Bounds: scene.Rect{W: 4, H: 4}, Opacity: 1, Filter: scene.ImageFilter(9)}}
					sc.Cmds = []scene.Cmd{{Kind: scene.CmdImages, Start: 0, End: 1}}
					return &sc
				},
			},
			{
				name: "malformed_image_pix",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddImage(scene.Image{
						Bounds:  scene.Rect{W: 4, H: 4},
						Src:     &image.RGBA{Pix: make([]byte, 4), Stride: 16, Rect: image.Rect(0, 0, 4, 4)},
						Key:     1,
						Opacity: 1,
					})
					return &sc
				},
			},
			{
				name: "malformed_mask_pix",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddMask(scene.Mask{
						Src:   &image.Alpha{Pix: make([]byte, 2), Stride: 4, Rect: image.Rect(0, 0, 4, 4)},
						Key:   2,
						Color: scene.Color{R: 1, A: 1},
					})
					return &sc
				},
			},
			{
				name: "oversized_mask_dim",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddMask(scene.Mask{
						Src:   solidAlpha(scene.MaskSize+1, 2, 255),
						Key:   3,
						Color: scene.Color{R: 1, A: 1},
					})
					return &sc
				},
			},
			{
				name: "malformed_image_stride_overflow",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddImage(scene.Image{
						Bounds:  scene.Rect{W: 4, H: 4},
						Src:     &image.RGBA{Pix: make([]byte, 32), Stride: math.MaxInt, Rect: image.Rect(0, 0, 2, 2)},
						Key:     101,
						Opacity: 1,
					})
					return &sc
				},
			},
			{
				name: "malformed_image_stride_half_overflow",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddImage(scene.Image{
						Bounds:  scene.Rect{W: 4, H: 4},
						Src:     &image.RGBA{Pix: make([]byte, 32), Stride: math.MaxInt/2 + 2, Rect: image.Rect(0, 0, 2, 3)},
						Key:     102,
						Opacity: 1,
					})
					return &sc
				},
			},
			{
				name: "malformed_mask_stride_overflow",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddMask(scene.Mask{
						Src:   &image.Alpha{Pix: make([]byte, 16), Stride: math.MaxInt, Rect: image.Rect(0, 0, 2, 2)},
						Key:   103,
						Color: scene.Color{R: 1, A: 1},
					})
					return &sc
				},
			},
			{
				name: "malformed_mask_stride_half_overflow",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddMask(scene.Mask{
						Src:   &image.Alpha{Pix: make([]byte, 16), Stride: math.MaxInt/2 + 2, Rect: image.Rect(0, 0, 2, 3)},
						Key:   104,
						Color: scene.Color{R: 1, A: 1},
					})
					return &sc
				},
			},
			{
				name: "image_zero_dim_src",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddImage(scene.Image{
						Bounds:  scene.Rect{W: 4, H: 4},
						Src:     &image.RGBA{},
						Key:     4,
						Opacity: 1,
					})
					return &sc
				},
			},
			{
				name: "image_miss_nil_src",
				build: func() *scene.Scene {
					var sc scene.Scene
					sc.Reset(16, 16, scene.Color{A: 1})
					sc.AddImage(scene.Image{Bounds: scene.Rect{W: 4, H: 4}, Key: 999, Opacity: 1})
					return &sc
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := r.RenderImage(tc.build(), tc.raster); err == nil {
					t.Fatalf("%s: expected error, got nil", tc.name)
				}
			})
		}
	})

	// Per-frame budgets (maxLayerDepth, maxFrameLayerPixels, maxFrameBandItems, maxFrameLoadBytes)
	// and defer cleanup returning borrowed layer buffers to layerPool on error.
	t.Run("frame_budgets_and_defer_release", func(t *testing.T) {
		rb := New()
		rb.maxLayerDepth = 2
		var depthSc scene.Scene
		depthSc.Reset(32, 32, scene.Color{A: 1})
		for range 3 {
			depthSc.PushLayer(scene.Layer{Bounds: scene.Rect{W: 16, H: 16}, Opacity: 0.9, Scale: 1, Rotation: 0.01, Origin: scene.Point{X: 8, Y: 8}})
			depthSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 8, H: 8}, Fill: scene.Color{R: 1, A: 1}})
		}
		for range 3 {
			depthSc.PopLayer()
		}
		if _, err := rb.RenderImage(&depthSc, nil); err == nil {
			t.Fatal("expected maxLayerDepth error")
		}
		if len(rb.layerPool) != 2 {
			t.Fatalf("expected 2 borrowed layers returned to pool on error, got %d", len(rb.layerPool))
		}

		rb2 := New()
		rb2.maxFrameLayerPixels = 100
		var pixSc scene.Scene
		pixSc.Reset(32, 32, scene.Color{A: 1})
		pixSc.PushLayer(scene.Layer{Bounds: scene.Rect{W: 12, H: 12}, Opacity: 0.9, Scale: 1, Rotation: 0.01, Origin: scene.Point{X: 6, Y: 6}})
		pixSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 8, H: 8}, Fill: scene.Color{R: 1, A: 1}})
		pixSc.PopLayer()
		if _, err := rb2.RenderImage(&pixSc, nil); err == nil {
			t.Fatal("expected maxFrameLayerPixels error")
		}

		rb3 := New()
		rb3.maxFrameBandItems = 2
		var bandSc scene.Scene
		bandSc.Reset(32, 200, scene.Color{A: 1})
		bandSc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 32, H: 190}, Fill: scene.Color{R: 1, A: 1}})
		if _, err := rb3.RenderImage(&bandSc, nil); err == nil {
			t.Fatal("expected maxFrameBandItems error")
		}

		rb4 := New()
		rb4.maxFrameLoadBytes = cacheEntryOverhead + 10
		var loadSc scene.Scene
		loadSc.Reset(32, 32, scene.Color{A: 1})
		loadSc.AddImage(scene.Image{Bounds: scene.Rect{W: 4, H: 4}, Src: solidRGBA(4, 4, color.RGBA{255, 0, 0, 255}), Key: 7, Opacity: 1})
		if _, err := rb4.RenderImage(&loadSc, nil); err == nil {
			t.Fatal("expected maxFrameLoadBytes error for image")
		}
		// Shared load budget also blocks glyph negative entries when full.
		rb5 := New()
		rb5.maxFrameLoadBytes = cacheEntryOverhead
		raster := &stubGlyphRasterizer{}
		var emptySc scene.Scene
		emptySc.Reset(16, 16, scene.Color{A: 1})
		emptySc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 1, Size: 12}, X: 2, Y: 10, Color: scene.Color{R: 1, A: 1}})
		emptySc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 2, Size: 12}, X: 4, Y: 10, Color: scene.Color{R: 1, A: 1}})
		if _, err := rb5.RenderImage(&emptySc, raster); err == nil {
			t.Fatal("expected maxFrameLoadBytes error on second negative glyph cache entry")
		}

		// Parallel and single-threaded offscreen layer band expansion share the exact same maxFrameBandItems accounting.
		makeLayerBandScene := func() *scene.Scene {
			var layBandSc scene.Scene
			layBandSc.Reset(640, 480, scene.Color{A: 1})
			layBandSc.PushLayer(scene.Layer{Bounds: scene.Rect{W: 640, H: 480}, Opacity: 0.9, Scale: 1})
			layBandSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 640, H: 480}, Fill: scene.Color{R: 1, A: 0.5}})
			layBandSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 100, H: 100}, Fill: scene.Color{G: 1, A: 0.5}})
			layBandSc.PopLayer()
			return &layBandSc
		}
		if runtime.GOOS != "js" && runtime.GOMAXPROCS(0) > 1 {
			rb6 := New()
			rb6.maxFrameBandItems = 3
			if _, err := rb6.RenderImage(makeLayerBandScene(), nil); err == nil {
				t.Fatal("expected maxFrameBandItems error on parallel offscreen layer expansion")
			}
			if len(rb6.layerPool) != 1 {
				t.Fatalf("expected failed offscreen layer returned to pool, got %d", len(rb6.layerPool))
			}
		}
		rb6st := New()
		rb6st.maxFrameBandItems = 3
		prevProcs := runtime.GOMAXPROCS(1)
		_, stErr := rb6st.RenderImage(makeLayerBandScene(), nil)
		runtime.GOMAXPROCS(prevProcs)
		if stErr == nil {
			t.Fatal("expected maxFrameBandItems error on single-threaded offscreen layer expansion")
		}
		if len(rb6st.layerPool) != 1 {
			t.Fatalf("expected failed single-threaded offscreen layer returned to pool, got %d", len(rb6st.layerPool))
		}

		// Duplicate CmdClip commands reuse interned entries; distinct dx/dy gets separate entries;
		// distinct chains enforce maxFrameClips.
		rb7 := New()
		rb7.maxFrameClips = 1
		var dupClipSc scene.Scene
		dupClipSc.Reset(32, 32, scene.Color{A: 1})
		dupClipSc.ClipMasks = []scene.ClipMask{{Rect: scene.Rect{W: 32, H: 32}, Radii: scene.UniformRadii(6), Parent: -1}}
		dupClipSc.Clips = []scene.Clip{{Rect: scene.Rect{W: 32, H: 32}, MaskIndex: 0}}
		for range 50 {
			dupClipSc.Cmds = append(dupClipSc.Cmds, scene.Cmd{Kind: scene.CmdClip, Start: 0})
		}
		if _, err := rb7.RenderImage(&dupClipSc, nil); err != nil {
			t.Fatalf("expected repeated CmdClip to deduplicate within maxFrameClips=1, got: %v", err)
		}
		rb7.maxFrameClips = 4
		fp := &framePlan{}
		id0, err := rb7.compileClipChain(fp, &dupClipSc, 0, 0, 0)
		if err != nil {
			t.Fatalf("compileClipChain(0,0) failed: %v", err)
		}
		id0Dup, err := rb7.compileClipChain(fp, &dupClipSc, 0, 0, 0)
		if err != nil || id0Dup != id0 || len(fp.clips) != 1 {
			t.Fatalf("same mask/dx/dy = (%d,%v,len=%d), want (%d,nil,1)", id0Dup, err, len(fp.clips), id0)
		}
		idOff, err := rb7.compileClipChain(fp, &dupClipSc, 0, 4, 8)
		if err != nil || idOff == id0 || len(fp.clips) != 2 {
			t.Fatalf("same mask different dx/dy = (%d,%v,len=%d), want distinct idx with len=2", idOff, err, len(fp.clips))
		}
		idOffDup, err := rb7.compileClipChain(fp, &dupClipSc, 0, 4, 8)
		if err != nil || idOffDup != idOff || len(fp.clips) != 2 {
			t.Fatalf("same mask/offset repeat = (%d,%v,len=%d), want (%d,nil,2)", idOffDup, err, len(fp.clips), idOff)
		}
		rb7.maxFrameClips = 1
		dupClipSc.ClipMasks = append(dupClipSc.ClipMasks, scene.ClipMask{Rect: scene.Rect{W: 20, H: 20}, Radii: scene.UniformRadii(4), Parent: -1})
		dupClipSc.Clips = append(dupClipSc.Clips, scene.Clip{Rect: scene.Rect{W: 20, H: 20}, MaskIndex: 1})
		dupClipSc.Cmds = append(dupClipSc.Cmds, scene.Cmd{Kind: scene.CmdClip, Start: 1})
		if _, err := rb7.RenderImage(&dupClipSc, nil); err == nil {
			t.Fatal("expected maxFrameClips error for distinct clip chain")
		}
	})
}

func TestQuadsAnalyticBorderAndDiagonalCorners(t *testing.T) {
	r := New()
	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{R: 0, G: 0, B: 0, A: 1})

	sc.AddBorderQuad(scene.Quad{
		Bounds:      scene.Rect{X: 8, Y: 8, W: 40, H: 30},
		Fill:        scene.Color{R: 0, G: 1, B: 0, A: 1},
		BorderColor: scene.Color{R: 1, G: 0, B: 0, A: 1},
	}, [4]float32{2, 6, 4, 8})

	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 60, Y: 10, W: 30, H: 30},
		Fill:        scene.Color{R: 0.2, G: 0.6, B: 1, A: 1},
		BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 1},
		BorderWidth: 3,
		Radii:       scene.UniformRadii(15),
	})

	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 10, Y: 50, W: 100, H: 60},
		Fill:   scene.Color{R: 1, G: 0, B: 0, A: 0.5},
		Radii:  [4]float32{80, 20, 80, 20},
	})

	img, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	if got := img.RGBAAt(12, 20); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("left border pixel (12,20) = %v, want red", got)
	}
	if got := img.RGBAAt(18, 20); !nearRGBA(got, color.RGBA{0, 255, 0, 255}, 1) {
		t.Fatalf("inside fill pixel (18,20) = %v, want green", got)
	}
	if got := img.RGBAAt(45, 20); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("right border pixel (45,20) = %v, want red", got)
	}
	if got := img.RGBAAt(25, 11); !nearRGBA(got, color.RGBA{0, 255, 0, 255}, 1) {
		t.Fatalf("top inside pixel (25,11) = %v, want green", got)
	}
	if got := img.RGBAAt(25, 36); !nearRGBA(got, color.RGBA{255, 0, 0, 255}, 1) {
		t.Fatalf("bottom border pixel (25,36) = %v, want red", got)
	}
	if got := img.RGBAAt(75, 25); !nearRGBA(got, color.RGBA{51, 153, 255, 255}, 1) {
		t.Fatalf("circle center = %v, want blue fill", got)
	}
	if got := img.RGBAAt(75, 11); !nearRGBA(got, color.RGBA{255, 255, 255, 255}, 1) {
		t.Fatalf("circle border = %v, want white", got)
	}
	if got := img.RGBAAt(60, 10); !nearRGBA(got, color.RGBA{0, 0, 0, 255}, 0) {
		t.Fatalf("circle outer corner = %v, want black", got)
	}
	for _, pt := range [][2]int{{60, 80}, {45, 80}, {75, 80}, {60, 65}, {60, 95}} {
		if got := img.RGBAAt(pt[0], pt[1]); !nearRGBA(got, color.RGBA{128, 0, 0, 255}, 1) {
			t.Fatalf("asymmetric quad interior %v = %v, want single-pass {128,0,0,255}", pt, got)
		}
	}

	var bleed scene.Scene
	bleed.Reset(32, 32, scene.Color{R: 0, G: 0, B: 0, A: 1})
	bleed.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 4.3, Y: 4.3, W: 20, H: 20},
		Fill:        scene.Color{R: 1, G: 0, B: 0, A: 1},
		BorderColor: scene.Color{R: 0, G: 0, B: 1, A: 1},
		BorderWidth: 2,
		Radii:       scene.UniformRadii(6),
	})
	bimg, err := r.RenderImage(&bleed, nil)
	if err != nil {
		t.Fatalf("bleed scene failed: %v", err)
	}
	if got := bimg.RGBAAt(14, 4); got.R != 0 || got.B == 0 {
		t.Fatalf("top border AA pixel (14,4) = %v, want pure blue AA with zero red bleed", got)
	}
}

func TestGlyphsMasksAndGradMasks(t *testing.T) {
	r := New()
	var seenKeys []scene.GlyphKey
	raster := &toneStubRasterizer{
		bucketFaces: map[uint32]bool{1: true},
	}
	raster.fn = func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
		seenKeys = append(seenKeys, k)
		if k.Glyph == 99 {
			return solidAlpha(maxGlyphDim+1, 2, 255), 0, 0, true
		}
		base := image.NewAlpha(image.Rect(0, 0, 10, 10))
		for y := 2; y < 6; y++ {
			for x := 3; x < 7; x++ {
				base.SetAlpha(x, y, color.Alpha{A: 255})
			}
		}
		return base.SubImage(image.Rect(3, 2, 7, 6)).(*image.Alpha), 2, -4, true
	}

	var sc scene.Scene
	sc.Reset(80, 60, scene.Color{A: 1})
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 1, Glyph: 1, Size: 16, SubX: 3, Tone: 0},
		X:     10.25,
		Y:     20.4,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 2, Size: 16, SubX: 2, Tone: 3},
		X:     24.75,
		Y:     20.4,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 99, Size: 16},
		X:     40,
		Y:     20,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 2, Glyph: 3, Size: float32(math.NaN())},
		X:     10,
		Y:     10,
		Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
	})

	tile := solidAlpha(10, 10, 255)
	sc.AddMask(scene.Mask{
		X:     4,
		Y:     30,
		Src:   tile,
		Key:   500,
		Color: scene.Color{R: 0, G: 1, B: 0, A: 1},
	})
	gmIdx := len(sc.GradMasks)
	sc.GradMasks = append(sc.GradMasks,
		scene.GradMask{
			X: 24, Y: 30, Src: nil, Key: 500,
			T0: 0, GX: 0.1, GY: 0, Opacity: 1,
			C0: scene.Color{R: 1, G: 0, B: 0, A: 1},
			C1: scene.Color{R: 0, G: 0, B: 1, A: 1},
		},
		scene.GradMask{X: 40, Y: 30, Src: nil, Key: 501, Opacity: 0, C0: scene.Color{R: 1, A: 1}},
		scene.GradMask{X: 40, Y: 30, Src: nil, Key: 502, T0: float32(math.NaN()), Opacity: 1, C0: scene.Color{R: 1, A: 1}},
	)
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdGradMasks, Start: gmIdx, End: len(sc.GradMasks)})

	img, err := r.RenderImage(&sc, raster)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	if len(seenKeys) != 3 || seenKeys[0].SubX != 1 || seenKeys[0].Tone != 3 || seenKeys[1].SubX != 3 || seenKeys[1].Tone != 0 {
		t.Fatalf("unexpected rasterized keys: %+v", seenKeys)
	}
	if got := img.RGBAAt(12, 16); got != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("glyph 1 origin (12,16) = %v, want white", got)
	}
	if got := img.RGBAAt(6, 32); got != (color.RGBA{0, 255, 0, 255}) {
		t.Fatalf("mask pixel (6,32) = %v, want green", got)
	}
	if got := img.RGBAAt(24, 32); !nearRGBA(got, color.RGBA{242, 0, 13, 255}, 1) {
		t.Fatalf("gradMask lx=0 = %v, want {242,0,13,255}", got)
	}
	callsBefore := raster.calls
	if _, err := r.RenderImage(&sc, raster); err != nil {
		t.Fatalf("second RenderImage failed: %v", err)
	}
	if raster.calls != callsBefore {
		t.Fatalf("expected 0 extra RasterizeGlyph calls on warm cache, got %d", raster.calls-callsBefore)
	}
}

func TestShadowsSeparableAndRoundedSafeGrid(t *testing.T) {
	r := New()
	var sc scene.Scene
	sc.Reset(220, 160, scene.Color{R: 1, G: 1, B: 1, A: 1})

	// Sharp rectangle shadow (exact 1D separable erf).
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: 14, Y: 14, W: 60, H: 40},
		Blur:   8,
		Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.6},
	})
	// Large rounded shadow triggering 9-grid + Blur > 6 downsampling across band y=64.
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: 90, Y: 20, W: 110, H: 90},
		Radii:  [4]float32{12, 2, 12, 0},
		Blur:   12,
		Spread: 4,
		Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.5},
	})
	// Small Blur (<= 6) full-resolution rounded shadow.
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: 14, Y: 74, W: 44, H: 34},
		Radii:  scene.UniformRadii(8),
		Blur:   4,
		Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.6},
	})
	// Degenerate pill / large-blur rounded shadow (inL >= inR fallback, zero double-draw).
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: 20, Y: 118, W: 36, H: 20},
		Radii:  scene.UniformRadii(10),
		Blur:   16,
		Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.5},
	})
	// Non-finite shadow must be skipped safely; NaN erf input returns 0.
	var zeroLUT [erfLUTSize]float32
	if got := evalErf(&zeroLUT, math.NaN()); got != 0 {
		t.Fatalf("evalErf(NaN) = %v, want 0", got)
	}
	// Huge finite shadow bounds must clamp in float64 before int conversion.
	var hugeShadow compiledShadow
	hugeShadow.hasRadii = true
	hugeShadow.x0, hugeShadow.y0 = -1e20, -1e20
	hugeShadow.x1, hugeShadow.y1 = 1e20, 1e20
	hugeShadow.sigma = 10
	hugeShadow.scissor = intRect{x0: 0, y0: 0, x1: 64, y1: 64}
	initShadowSafeGrid(&hugeShadow)
	if !hugeShadow.useNineGrid || hugeShadow.ix0 != 0 || hugeShadow.ix1 != 64 || hugeShadow.iy0 != 0 || hugeShadow.iy1 != 64 {
		t.Fatalf("huge shadow safe grid = %+v, want clamped [0,64)x[0,64)", hugeShadow)
	}
	// Verify rounded shadow downsampling admission rule (useNineGrid && Blur >= 8 && maxR <= 6*sigma^2).
	downCases := []struct {
		name           string
		w, h, r, blur  float32
		wantNineGrid   bool
		wantDownsample bool
	}{
		{"degenerate_circle_blur601", 300, 300, 150, 6.01, false, false},
		{"ninegrid_blur_below_8", 180, 180, 60, 6.01, true, false},
		{"ninegrid_w220_r100_blur6001", 220, 220, 100, 6.001, true, false},
		{"ninegrid_wide_r140_blur8_over_curv", 600, 340, 140, 8.0, true, false},
		{"ninegrid_huge_r1000_blur12_over_curv", 2000, 2000, 1000, 12.0, false, false},
		{"ninegrid_wide_r1000_blur12_over_curv", 2200, 2200, 1000, 12.0, true, false},
		{"ninegrid_critical_w240_r96_blur8", 240, 240, 96, 8.0, true, true},
		{"ninegrid_card_r14_blur12", 180, 120, 14, 12.0, true, true},
	}
	for _, tc := range downCases {
		cs, _, ok := compileShadow(&scene.Shadow{
			Bounds: scene.Rect{X: 20, Y: 20, W: tc.w, H: tc.h}, Radii: scene.UniformRadii(tc.r), Blur: tc.blur, Color: scene.Color{A: 1},
		}, 0, 0, intRect{x0: 0, y0: 0, x1: int(tc.w) + 60, y1: int(tc.h) + 60}, -1, nil)
		if !ok || cs.useNineGrid != tc.wantNineGrid || cs.downsample != tc.wantDownsample {
			t.Fatalf("%s: got (ok=%v useNineGrid=%v downsample=%v), want (true, %v, %v)",
				tc.name, ok, cs.useNineGrid, cs.downsample, tc.wantNineGrid, tc.wantDownsample)
		}
	}
	sc.Shadows = append(sc.Shadows, scene.Shadow{
		Bounds: scene.Rect{X: 10, Y: 10, W: 20, H: 20},
		Blur:   float32(math.NaN()),
		Color:  scene.Color{A: 1},
	})
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdShadows, Start: len(sc.Shadows) - 1, End: len(sc.Shadows)})

	img, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	// Sharp shadow interior is darkened cleanly; far corner stays white.
	if got := img.RGBAAt(44, 34); got.R > 110 {
		t.Fatalf("sharp shadow interior (44,34) = %v, want darkened", got)
	}
	if got := img.RGBAAt(0, 0); got != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("far pixel (0,0) = %v, want white", got)
	}
	// Rounded 9-grid shadow center matches single-pass alpha=0.5 over white (~128).
	if got := img.RGBAAt(145, 65); !nearRGBA(got, color.RGBA{128, 128, 128, 255}, 2) {
		t.Fatalf("rounded shadow center (145,65) = %v, want ~{128,128,128,255}", got)
	}
	// Degenerate pill shadow center must never be darker than full single-pass alpha=0.5 (~128).
	if got := img.RGBAAt(38, 128); got.R < 126 {
		t.Fatalf("degenerate pill shadow center (38,128) = %v, suspected double-draw", got)
	}
	// Verify smooth continuity across y=63 and y=64 band boundary.
	r63 := int(img.RGBAAt(102, 63).R)
	r64 := int(img.RGBAAt(102, 64).R)
	if abs := r63 - r64; abs < -6 || abs > 6 {
		t.Fatalf("shadow discontinuity across band boundary y=63..64: R=%d vs %d", r63, r64)
	}
}

func TestClipMasks4TapAndNestedLayerOwnership(t *testing.T) {
	r := New()
	var sc scene.Scene
	sc.Reset(160, 120, scene.Color{A: 1})

	// Zero-radius mask with non-zero insets must short-circuit to 1.0 (not empty inner).
	sc.ClipMasks = append(sc.ClipMasks, scene.ClipMask{
		Rect:   scene.Rect{X: 0, Y: 0, W: 20, H: 20},
		Radii:  [4]float32{0, 0, 0, 0},
		Insets: [4]float32{15, 15, 15, 15},
		Parent: -1,
	})
	sc.Clips = append(sc.Clips, scene.Clip{Rect: scene.Rect{W: 20, H: 20}, MaskIndex: 0})
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdClip, Start: 0})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 20, H: 20}, Fill: scene.Color{R: 1, A: 1}})

	// Inset elliptical rounded clip mask.
	sc.PushClip(scene.Rect{X: 0, Y: 0, W: 160, H: 120})
	sc.PushInsetClip(scene.Rect{X: 28, Y: 10, W: 40, H: 36}, [4]float32{14, 14, 14, 14}, [4]float32{4, 8, 4, 8})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 0, W: 60, H: 56}, Fill: scene.Color{G: 1, A: 1}})
	sc.PopClip()
	sc.PopClip()

	// Parent rounded clip must only apply at CmdLayerEnd (not clipped twice inside child).
	sc.PushRoundedClip(scene.Rect{X: 80, Y: 10, W: 60, H: 60}, scene.UniformRadii(16))
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 80, Y: 10, W: 60, H: 60}, Opacity: 1, Scale: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 80, Y: 10, W: 60, H: 60}, Fill: scene.Color{B: 1, A: 1}})
	// Nested layer (depth 2) returns its buffer immediately to layerPool after compositing.
	// Overlapping quads prevent scene.PopLayer elision so leaveLayer executes depth>=2 path.
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 90, Y: 20, W: 40, H: 40}, Opacity: 0.5, Scale: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 90, Y: 20, W: 40, H: 40}, Fill: scene.Color{R: 1, A: 1}})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 95, Y: 25, W: 30, H: 30}, Fill: scene.Color{R: 1, A: 1}})
	sc.PopLayer()
	sc.PopLayer()
	sc.PopClip()

	// Hidden layer with nested layer and CmdClip must not corrupt parent clip.
	sc.PushClip(scene.Rect{X: 10, Y: 60, W: 60, H: 50})
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 10, Y: 60, W: 40, H: 40}, Opacity: 0, Scale: 1})
	sc.PushClip(scene.Rect{X: 0, Y: 0, W: 1, H: 1})
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 10, Y: 60, W: 20, H: 20}, Opacity: 1, Scale: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 60, W: 20, H: 20}, Fill: scene.Color{R: 1, G: 1, A: 1}})
	sc.PopLayer()
	sc.PopClip()
	sc.PopLayer()
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 70, W: 30, H: 30}, Fill: scene.Color{G: 1, B: 1, A: 1}})
	sc.PopClip()

	// Non-perspective LayerTransform with translation H[2]/H[5] must use projective path.
	txf := scene.LayerTransform{
		H:           [9]float32{1, 0, 12, 0, 1, 6, 0, 0, 1},
		FrontFacing: true,
	}
	sc.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: 90, Y: 80, W: 20, H: 20},
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 100, Y: 90},
	}, txf)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 90, Y: 80, W: 20, H: 20}, Fill: scene.Color{R: 1, G: 1, A: 1}})
	sc.PopLayer()

	// Hand-built empty layer and singular LayerTransform are safely skipped without error.
	emptyLI := len(sc.Layers)
	sc.Layers = append(sc.Layers, scene.Layer{Bounds: scene.Rect{X: 10, Y: 10, W: 10, H: 10}, Opacity: 1, Scale: 1})
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdLayer, Start: emptyLI}, scene.Cmd{Kind: scene.CmdLayerEnd, Start: emptyLI})
	singular := scene.LayerTransform{
		H:           [9]float32{0, 0, 0, 0, 0, 0, 0, 0, 1},
		Perspective: true,
		FrontFacing: true,
	}
	sc.Layers = append(sc.Layers, scene.Layer{Bounds: scene.Rect{X: 10, Y: 10, W: 10, H: 10}, Opacity: 1, Scale: 1, TransformPlusOne: uint32(len(sc.LayerTransforms) + 1)})
	sc.LayerTransforms = append(sc.LayerTransforms, singular)
	li := len(sc.Layers) - 1
	sc.Cmds = append(sc.Cmds, scene.Cmd{Kind: scene.CmdLayer, Start: li}, scene.Cmd{Kind: scene.CmdLayerEnd, Start: li})

	img, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	if got := img.RGBAAt(10, 10); got != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("zero-radius inset clip short-circuit (10,10) = %v, want red", got)
	}
	if got := img.RGBAAt(28, 10); got.G != 0 {
		t.Fatalf("inset rounded clip corner (28,10) = %v, want clipped green=0", got)
	}
	if got := img.RGBAAt(80, 10); got.B != 0 {
		t.Fatalf("parent rounded clip corner (80,10) = %v, want clipped blue=0", got)
	}
	if got := img.RGBAAt(110, 40); !nearRGBA(got, color.RGBA{128, 0, 128, 255}, 2) {
		t.Fatalf("nested layer center (110,40) = %v, want ~{128,0,128,255}", got)
	}
	if got := img.RGBAAt(35, 85); got != (color.RGBA{0, 255, 255, 255}) {
		t.Fatalf("post-hidden-layer quad (35,85) = %v, want cyan (parent clip intact)", got)
	}
	// Translated layer moved [90..110, 80..100] by (+12, +6) -> [102..122, 86..106].
	if got := img.RGBAAt(116, 98); !nearRGBA(got, color.RGBA{255, 255, 0, 255}, 2) {
		t.Fatalf("translated H[2]/H[5] layer (116,98) = %v, want yellow", got)
	}
	// Verify layerRegion caps oversized layer dimensions to 8192 - 2*pad.
	pl, ok := layerRegion(&scene.Layer{Bounds: scene.Rect{W: 12000, H: 12000}, Opacity: 1, Scale: 2}, nil)
	if !ok || pl.pad != layerPadding || pl.w != maxLayerTexture-2*layerPadding || pl.h != maxLayerTexture-2*layerPadding {
		t.Fatalf("layerRegion cap = (%+v, %v), want %d with pad=%d", pl, ok, maxLayerTexture-2*layerPadding, layerPadding)
	}
}

func TestImagesAndCacheSlowPaths(t *testing.T) {
	// 1. Multi-version same Key deep-copy isolation, SubImage, FilterLinear span<=1 midpoint,
	// FilterNearest exact right boundary, float64 large stretch, affine 10x scale AA.
	r := New()
	v1 := solidRGBA(8, 8, color.RGBA{255, 0, 0, 255})
	v2Base := solidRGBA(12, 12, color.RGBA{0, 0, 255, 255})
	v2 := v2Base.SubImage(image.Rect(2, 2, 10, 10)).(*image.RGBA)

	// Degenerate linear subpixel source region <= 1 texel clamps to midpoint.
	cMin, cMax := clampAxisTexel(1.25, 1.75, false)
	if cMin != cMax || math.Abs(cMin-1.5) > 1e-9 {
		t.Fatalf("linear <=1px clamp = [%v, %v], want midpoint 1.5", cMin, cMax)
	}
	// Nearest exact integer right boundary stays strictly inside [s0, s1).
	_, nMax := clampAxisTexel(0, 2, true)
	if !(nMax < 2 && nMax > 1.99) {
		t.Fatalf("nearest [0,2] max = %v, want <2", nMax)
	}

	var sc scene.Scene
	sc.Reset(160, 100, scene.Color{A: 1})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 4, W: 20, H: 20}, Src: v1, Key: 10, Version: 1, Opacity: 1})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 30, Y: 4, W: 20, H: 20}, Src: v2, Key: 10, Version: 2, Opacity: 1})
	// Large stretch exercising float64 linear stepping without 16.16 drift.
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 4, Y: 32, W: 140, H: 20}, Src: v1, SrcRect: scene.Rect{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}, Key: 10, Version: 1, Opacity: 1, Filter: scene.FilterLinear})
	// 10x scaled affine image exercising target-space 1px AA.
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 64, Y: 60, W: 4, H: 3}, Src: v2, Key: 10, Version: 2, Opacity: 1, HasAffine: true, Affine: [4]float32{10, 0, 0, 10}})
	// Unsafe affine image skipped cleanly even with Src==nil.
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 10, H: 10}, Src: nil, Key: 777, Opacity: 1, HasAffine: true, Affine: [4]float32{1, 1, 1, 1}})

	img1, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("RenderImage failed: %v", err)
	}
	// Mutate caller's source buffer after frame 1; cached deep copy must stay untouched.
	v1.SetRGBA(0, 0, color.RGBA{0, 255, 0, 255})
	v1.SetRGBA(4, 4, color.RGBA{0, 255, 0, 255})
	img2, err := r.RenderImage(&sc, nil)
	if err != nil {
		t.Fatalf("second RenderImage failed: %v", err)
	}
	if !bytes.Equal(img1.Pix, img2.Pix) {
		t.Fatal("mutating caller source pixels changed cached render output")
	}
	if img1.RGBAAt(10, 10) != (color.RGBA{255, 0, 0, 255}) || img1.RGBAAt(36, 10) != (color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("multi-version same key pixels mismatch: v1=%v v2=%v", img1.RGBAAt(10, 10), img1.RGBAAt(36, 10))
	}

	// ReleaseImages drops all versions for single and multiple keys.
	r.ReleaseImages([]uint64{10})
	if len(r.images) != 0 || r.imageBytes != 0 {
		t.Fatalf("ReleaseImages(single) left len=%d bytes=%d", len(r.images), r.imageBytes)
	}
	if _, err := r.RenderImage(&sc, nil); err != nil {
		t.Fatalf("re-upload after ReleaseImages failed: %v", err)
	}
	r.ReleaseImages([]uint64{10, 11})
	if len(r.images) != 0 || r.imageBytes != 0 {
		t.Fatalf("ReleaseImages(multi) left len=%d bytes=%d", len(r.images), r.imageBytes)
	}

	// 2. Slow-path coverage for all 5 limits + peak > 2*maxEntries map rebuild + continuous working set cap.
	rc := New()
	rc.maxGlyphEntries = 2
	rc.maxGlyphBytes = (cacheEntryOverhead + 4) * 2
	rc.maxMaskEntries = 2
	rc.maxMaskBytes = (cacheEntryOverhead + 4) * 2
	rc.maxImageEntries = 2
	rc.maxImageBytes = (cacheEntryOverhead + 16) * 2
	rc.maxPooledLayers = 1
	rc.maxPooledLayerPixels = 64
	rc.maxBandBucketCap = 2

	glyphRaster := &stubGlyphRasterizer{
		fn: func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
			return solidAlpha(2, 2, 255), 0, 0, true
		},
	}
	maskTile := solidAlpha(2, 2, 255)
	imgTile := solidRGBA(2, 2, color.RGBA{255, 0, 0, 255})

	// Frame 1 inserts 5 (> 2*maxEntries=4) entries in every cache to trigger both
	// step-2 current-frame LRU eviction and Go map bucket rebuild.
	var burst scene.Scene
	burst.Reset(32, 32, scene.Color{A: 1})
	for i := uint32(1); i <= 5; i++ {
		burst.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: i, Size: 12}, X: float32(i * 4), Y: 10, Color: scene.Color{R: 1, A: 1}})
		burst.AddMask(scene.Mask{X: float32(i * 4), Y: 16, Src: maskTile, Key: uint64(i), Color: scene.Color{G: 1, A: 1}})
		burst.AddImage(scene.Image{Bounds: scene.Rect{X: float32(i * 4), Y: 22, W: 2, H: 2}, Src: imgTile, Key: uint64(i), Opacity: 1})
	}
	if _, err := rc.RenderImage(&burst, glyphRaster); err != nil {
		t.Fatalf("burst RenderImage failed: %v", err)
	}
	assertCacheBytes := func(label string) {
		t.Helper()
		var gSum, mSum, iSum int
		for _, v := range rc.glyphs {
			gSum += v.meta.bytes
		}
		for _, v := range rc.masks {
			mSum += v.meta.bytes
		}
		for _, v := range rc.images {
			iSum += v.meta.bytes
		}
		if rc.glyphBytes != gSum || rc.maskBytes != mSum || rc.imageBytes != iSum {
			t.Fatalf("%s: byte accounting mismatch glyphs=%d/%d masks=%d/%d images=%d/%d",
				label, rc.glyphBytes, gSum, rc.maskBytes, mSum, rc.imageBytes, iSum)
		}
	}
	assertCacheBytes("after_burst")
	if len(rc.glyphs) > rc.maxGlyphEntries || rc.glyphBytes > rc.maxGlyphBytes {
		t.Fatalf("glyph cache exceeded hard cap: len=%d bytes=%d", len(rc.glyphs), rc.glyphBytes)
	}
	if len(rc.masks) > rc.maxMaskEntries || rc.maskBytes > rc.maxMaskBytes {
		t.Fatalf("mask cache exceeded hard cap: len=%d bytes=%d", len(rc.masks), rc.maskBytes)
	}
	if len(rc.images) > rc.maxImageEntries || rc.imageBytes > rc.maxImageBytes {
		t.Fatalf("image cache exceeded hard cap: len=%d bytes=%d", len(rc.images), rc.imageBytes)
	}

	// Continuous multi-frame working set (reuse all previous entries + 1 new entry each frame)
	// must NEVER break hard caps (exercises step-1 previous-frame eviction + step-2 fallback).
	for f := uint32(1); f <= 6; f++ {
		var ws scene.Scene
		ws.Reset(32, 32, scene.Color{A: 1})
		for i := uint32(1); i <= 2+f; i++ {
			ws.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 100 + i, Size: 12}, X: 2, Y: 10, Color: scene.Color{R: 1, A: 1}})
			ws.AddMask(scene.Mask{X: 2, Y: 16, Src: maskTile, Key: uint64(100 + i), Color: scene.Color{G: 1, A: 1}})
			ws.AddImage(scene.Image{Bounds: scene.Rect{X: 2, Y: 22, W: 2, H: 2}, Src: imgTile, Key: uint64(100 + i), Opacity: 1})
		}
		if _, err := rc.RenderImage(&ws, glyphRaster); err != nil {
			t.Fatalf("working-set frame %d failed: %v", f, err)
		}
		if len(rc.glyphs) > rc.maxGlyphEntries || rc.glyphBytes > rc.maxGlyphBytes ||
			len(rc.masks) > rc.maxMaskEntries || rc.maskBytes > rc.maxMaskBytes ||
			len(rc.images) > rc.maxImageEntries || rc.imageBytes > rc.maxImageBytes {
			t.Fatalf("frame %d exceeded hard cache bounds", f)
		}
		assertCacheBytes("working_set")
	}

	// layerPool cap and pixel-limit discard slow paths + bandBuckets cap truncation slow path.
	bigBuf := rc.acquireLayer(16, 16)
	rc.releaseLayer(bigBuf) // exceeds maxPooledLayerPixels=64
	if len(rc.layerPool) != 0 {
		t.Fatalf("oversized layer buffer was pooled")
	}
	smallA := rc.acquireLayer(4, 4)
	smallB := rc.acquireLayer(4, 4)
	rc.releaseLayer(smallA)
	rc.releaseLayer(smallB) // exceeds maxPooledLayers=1
	if len(rc.layerPool) != 1 {
		t.Fatalf("layerPool exceeded maxPooledLayers=1: got %d", len(rc.layerPool))
	}
	_ = rc.acquireLayer(4, 4) // pool reuse hit

	var bucketSc scene.Scene
	bucketSc.Reset(32, 32, scene.Color{A: 1})
	for range 5 {
		bucketSc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 10, H: 10}, Fill: scene.Color{R: 1, A: 1}})
	}
	if _, err := rc.RenderImage(&bucketSc, nil); err != nil {
		t.Fatalf("bucket burst failed: %v", err)
	}
	var emptySc scene.Scene
	emptySc.Reset(32, 32, scene.Color{A: 1})
	if _, err := rc.RenderImage(&emptySc, nil); err != nil {
		t.Fatalf("bucket shrink frame failed: %v", err)
	}
	if rc.bandBuckets[0] != nil {
		t.Fatalf("expected oversized band bucket to be released to nil")
	}

	rc.Reset()
	if len(rc.glyphs) != 0 || len(rc.masks) != 0 || len(rc.images) != 0 || rc.layerPool != nil || rc.bandBuckets != nil {
		t.Fatal("Reset did not clear renderer state")
	}
}

func TestDeterministicBandConcurrency(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("js/wasm executes single-threaded")
	}
	tile := solidRGBA(16, 16, color.RGBA{200, 100, 40, 220})
	maskTile := solidAlpha(20, 20, 200)
	raster := &stubGlyphRasterizer{
		fn: func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
			return solidAlpha(8, 12, 210), 0, -10, true
		},
	}

	buildScene := func() *scene.Scene {
		var sc scene.Scene
		// 640x480 = 307,200 px >= parallelMinPixels (262,144).
		sc.Reset(640, 480, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})
		sc.PushRoundedClip(scene.Rect{X: 10, Y: 10, W: 620, H: 460}, scene.UniformRadii(18))
		// Crosses band boundary y=64.
		sc.AddShadow(scene.Shadow{
			Bounds: scene.Rect{X: 40, Y: 36, W: 220, H: 90},
			Radii:  scene.UniformRadii(14),
			Blur:   14,
			Spread: 3,
			Color:  scene.Color{R: 0, G: 0, B: 0, A: 0.55},
		})
		sc.AddQuad(scene.Quad{
			Bounds:      scene.Rect{X: 40, Y: 36, W: 220, H: 90},
			Fill:        scene.Color{R: 0.9, G: 0.3, B: 0.2, A: 0.85},
			BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 0.9},
			BorderWidth: 2,
			Radii:       [4]float32{20, 8, 20, 8},
		})
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 1, Size: 20}, X: 100.5, Y: 68, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
		sc.AddMask(scene.Mask{X: 280, Y: 56, Src: maskTile, Key: 1, Color: scene.Color{G: 1, A: 0.8}})
		sc.AddGradMask(scene.GradMask{
			X: 320, Y: 56, Src: maskTile, Key: 1,
			T0: 0, GX: 0.04, GY: 0.03, Opacity: 0.9,
			C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
		})
		sc.AddImage(scene.Image{
			Bounds: scene.Rect{X: 380, Y: 44, W: 50, H: 50}, Src: tile, Key: 1, Opacity: 0.9,
			HasAffine: true, Affine: [4]float32{0.86, -0.5, 0.5, 0.86},
		})
		xf := scene.NewLayerTransform([16]float64{
			1.0, 0.06, 0, 0,
			-0.04, 0.96, 0, 0,
			0, 0, 1, 0,
			0.0015, 0.001, 0, 1,
		}, false)
		sc.PushTransformedLayer(scene.Layer{
			Bounds: scene.Rect{X: 10, Y: 10, W: 620, H: 460}, Opacity: 0.85, Scale: 1, Origin: scene.Point{X: 320, Y: 240},
		}, xf)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 124, Y: 184, W: 272, H: 192}, Fill: scene.Color{R: 0.3, G: 0.7, B: 1, A: 1}, Radii: scene.UniformRadii(12)})
		sc.PopLayer()
		// Full-size unrotated layer (>= 262,144 px) exercises parallel flushLayerRefs and refRect.
		sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 0, Y: 0, W: 640, H: 480}, Opacity: 0.9, Scale: 1})
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 80, Y: 80, W: 140, H: 90}, Radii: scene.UniformRadii(10), Blur: 8, Color: scene.Color{A: 0.3}})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 640, H: 480}, Fill: scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 0.15}})
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Glyph: 2, Size: 20}, X: 140, Y: 210, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
		sc.AddMask(scene.Mask{X: 180, Y: 220, Src: maskTile, Key: 1, Color: scene.Color{R: 1, A: 0.7}})
		sc.AddGradMask(scene.GradMask{
			X: 220, Y: 220, Src: maskTile, Key: 1,
			T0: 0, GX: 0.05, GY: 0, Opacity: 0.8,
			C0: scene.Color{G: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
		})
		sc.AddImage(scene.Image{Bounds: scene.Rect{X: 260, Y: 220, W: 32, H: 32}, Src: tile, Key: 1, Opacity: 0.9})
		sc.PopLayer()
		sc.PopClip()
		return &sc
	}

	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)
	r1 := New()
	img1, err := r1.RenderImage(buildScene(), raster)
	if err != nil {
		t.Fatalf("GOMAXPROCS=1 failed: %v", err)
	}
	runtime.GOMAXPROCS(8)
	r8 := New()
	img8, err := r8.RenderImage(buildScene(), raster)
	if err != nil {
		t.Fatalf("GOMAXPROCS=8 failed: %v", err)
	}
	if !bytes.Equal(img1.Pix, img8.Pix) {
		t.Fatal("GOMAXPROCS=1 and GOMAXPROCS=8 outputs differ")
	}
}

func TestGlyphSizeSnapCacheConvergence(t *testing.T) {
	t.Run("scale_1_5x_ulp_drift", func(t *testing.T) {
		r := New()
		var seen []scene.GlyphKey
		raster := &stubGlyphRasterizer{
			fn: func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
				seen = append(seen, k)
				return solidAlpha(6, 8, 255), 0, -8, true
			},
		}

		// Runtime 1.5x inverse-scale round-trip produces +1 ULP drift on 28 px
		// (28.000002), and +1 ULP drift around 21 px (14 lp @ 1.5x -> 21.000002)
		// also collapses to the same cache key.
		scale := float32(1.5)
		invScale := float32(1) / scale
		direct28 := float32(28)
		drifted28 := (direct28 * invScale) * scale
		if drifted28 == direct28 {
			t.Fatalf("expected 28 px @ 1.5x round-trip to drift, got exact %v", drifted28)
		}
		direct21 := float32(14) * scale
		drifted21 := math.Nextafter32(direct21, float32(math.Inf(1)))

		var sc scene.Scene
		sc.Reset(64, 32, scene.Color{A: 1})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 65, Size: direct28},
			X:     4,
			Y:     12,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 65, Size: drifted28},
			X:     20,
			Y:     12,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 66, Size: direct21},
			X:     4,
			Y:     26,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 66, Size: drifted21},
			X:     20,
			Y:     26,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})

		img, err := r.RenderImage(&sc, raster)
		if err != nil {
			t.Fatalf("RenderImage failed: %v", err)
		}
		if raster.calls != 2 {
			t.Fatalf("RasterizeGlyph calls = %d, want 2 (one per glyph despite 1-ULP drift; seen=%+v)", raster.calls, seen)
		}
		if len(seen) != 2 ||
			math.Float32bits(seen[0].Size) != math.Float32bits(direct28) ||
			math.Float32bits(seen[1].Size) != math.Float32bits(direct21) {
			t.Fatalf("rasterized keys = %+v, want snapped sizes %v and %v", seen, direct28, direct21)
		}
		for _, pt := range [][2]int{{5, 6}, {21, 6}, {5, 20}, {21, 20}} {
			if got := img.RGBAAt(pt[0], pt[1]); got != (color.RGBA{255, 255, 255, 255}) {
				t.Fatalf("rendered glyph pixel %v = %v, want white", pt, got)
			}
		}
	})

	t.Run("mixed_scale_matrix", func(t *testing.T) {
		r := New()
		raster := &stubGlyphRasterizer{
			fn: func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
				return solidAlpha(4, 6, 255), 0, -6, true
			},
		}
		logicalSizes := []float32{10, 12, 13, 14, 16, 20}
		scales := []float32{1, 1.25, 1.5, 1.75, 2, 2.625, 3, float32(140) / 120, float32(160) / 120, float32(200) / 120}
		for _, logical := range logicalSizes {
			for _, scale := range scales {
				gSize := scene.SnapGlyphSize(logical * scale)
				drifted := (gSize * (float32(1) / scale)) * scale
				var scDirect, scDrifted scene.Scene
				scDirect.Reset(32, 24, scene.Color{A: 1})
				scDirect.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 2, Glyph: 7, Size: gSize},
					X:     4,
					Y:     16,
					Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
				})
				scDrifted.Reset(32, 24, scene.Color{A: 1})
				scDrifted.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 2, Glyph: 7, Size: drifted},
					X:     4,
					Y:     16,
					Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
				})
				img1, err := r.RenderImage(&scDirect, raster)
				if err != nil {
					t.Fatalf("direct (%v @ %v): %v", logical, scale, err)
				}
				callsAfterDirect := raster.calls
				img2, err := r.RenderImage(&scDrifted, raster)
				if err != nil {
					t.Fatalf("drifted (%v @ %v): %v", logical, scale, err)
				}
				if raster.calls != callsAfterDirect {
					t.Fatalf("logical=%v scale=%v: drifted size %v missed cache (calls %d -> %d)",
						logical, scale, drifted, callsAfterDirect, raster.calls)
				}
				if !bytes.Equal(img1.Pix, img2.Pix) {
					t.Fatalf("logical=%v scale=%v: direct and drifted pixel outputs differ", logical, scale)
				}
			}
		}
	})
}

type phaserStubRasterizer struct {
	stubGlyphRasterizer
	subpixel map[uint32]bool
}

func (p *phaserStubRasterizer) GlyphSubpixelPhases(face uint32) bool {
	if allow, ok := p.subpixel[face]; ok {
		return allow
	}
	return true
}

func TestGlyphSubpixelPhaserWholePixelSnapAndReuse(t *testing.T) {
	r := New()
	var seen []scene.GlyphKey
	raster := &phaserStubRasterizer{
		subpixel: map[uint32]bool{1: false, 2: true},
	}
	raster.fn = func(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
		seen = append(seen, k)
		return solidAlpha(2, 2, 255), 0, -2, true
	}

	xs := []float32{10.0, 10.25, 10.5, 10.75, 10.87}
	wantX := []int{10, 10, 11, 11, 11}
	white := color.RGBA{255, 255, 255, 255}
	black := color.RGBA{0, 0, 0, 255}

	for i, x := range xs {
		var sc scene.Scene
		sc.Reset(32, 16, scene.Color{A: 1})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 7, Size: 16, SubX: 3},
			X:     x,
			Y:     8,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
		img, err := r.RenderImage(&sc, raster)
		if err != nil {
			t.Fatalf("x=%v RenderImage: %v", x, err)
		}
		wx := wantX[i]
		if got := img.RGBAAt(wx, 6); got != white {
			t.Fatalf("x=%v pixel (%d,6) = %v, want white", x, wx, got)
		}
		if got := img.RGBAAt(wx-1, 6); got != black {
			t.Fatalf("x=%v pixel (%d,6) = %v, want black (left neighbor)", x, wx-1, got)
		}
		if got := img.RGBAAt(wx+2, 6); got != black {
			t.Fatalf("x=%v pixel (%d,6) = %v, want black (right neighbor)", x, wx+2, got)
		}
	}

	if raster.calls != 1 || len(r.glyphs) != 1 {
		t.Fatalf("fixed-bitmap face calls=%d cached=%d, want 1 and 1 (seen=%+v)", raster.calls, len(r.glyphs), seen)
	}
	if seen[0].SubX != 0 {
		t.Fatalf("fixed-bitmap cached SubX=%d, want 0", seen[0].SubX)
	}

	// Subpixel-enabled face still splits into distinct SubX entries.
	var scMixed scene.Scene
	scMixed.Reset(32, 16, scene.Color{A: 1})
	scMixed.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 7, Size: 16}, X: 10.25, Y: 8, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
	scMixed.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 2, Glyph: 7, Size: 16}, X: 10.75, Y: 8, Color: scene.Color{R: 1, G: 1, B: 1, A: 1}})
	if _, err := r.RenderImage(&scMixed, raster); err != nil {
		t.Fatalf("mixed RenderImage: %v", err)
	}
	if raster.calls != 3 || len(r.glyphs) != 3 {
		t.Fatalf("mixed calls=%d cached=%d, want 3 and 3 (seen=%+v)", raster.calls, len(r.glyphs), seen)
	}
	if seen[1].SubX != 1 || seen[2].SubX != 3 {
		t.Fatalf("subpixel face phases = (%d,%d), want (1,3)", seen[1].SubX, seen[2].SubX)
	}
}
