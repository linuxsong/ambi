//go:build windows && (amd64 || arm64)

package gpu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func newD3D11ContextWithInFlight(tb testing.TB, k int) (*Context, *d3d11native.Device) {
	tb.Helper()
	dev, rep, err := d3d11native.OpenWithOptions(d3d11native.OpenOptions{
		MaxInFlight:             k,
		SuppressDiagnosticPrint: true,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
			tb.Fatalf("D3D11 required but OpenWithOptions(K=%d) failed: %v", k, err)
		}
		tb.Skipf("D3D11 unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("d3d11native.OpenWithOptions(MaxInFlight=%d): %v", k, err)
	}
	if rep == nil || dev.MaxInFlight() != k {
		dev.Close()
		tb.Fatalf("unexpected D3D11 report/MaxInFlight: rep=%+v got=%d want=%d", rep, dev.MaxInFlight(), k)
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("newContext(d3d11): %v", err)
	}
	tb.Cleanup(func() {
		if ferr := c.DeviceError(); ferr != nil {
			tb.Errorf("d3d11 device error: %v", ferr)
		}
		c.Close()
	})
	return c, dev
}

func d3d11DynamicImageVersion(w, h, version int) *image.RGBA {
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

func d3d11DynamicMaskVersion(w, h, version int) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.SetAlpha(x, y, color.Alpha{A: uint8(48 + ((x*11 + y*17 + version*31) % 200))})
		}
	}
	return m
}

func d3d11ConfigureDynamicCacheBudgets(c *Context) {
	c.atlas.initial = 32
	c.atlas.max = 64
	c.cache.budget = 16 << 10
	c.cache.maxIdle = 1
	c.maskCache.budget = 0
	c.maskCache.max = 2
	c.maskCache.maxIdle = 1
}

func d3d11RegisterDynamicGlyphGroups(f *fakeRaster) {
	for gid := uint32(1); gid <= 64; gid++ {
		m := image.NewAlpha(image.Rect(0, 0, 14, 14))
		for y := range 14 {
			for x := range 14 {
				m.SetAlpha(x, y, color.Alpha{A: texel(gid, x%8, y%8)})
			}
		}
		f.masks[gid] = fakeGlyph{mask: m, ox: 0, oy: -14}
	}
}

func d3d11BuildDynamicAlternatingFrame(imgs [8]*image.RGBA, frame, w, h int) *scene.Scene {
	var sc scene.Scene
	state := frame & 1
	bg := scene.Color{R: 0.06, G: 0.08, B: 0.12, A: 1}
	if state == 1 {
		bg = scene.Color{R: 0.12, G: 0.07, B: 0.09, A: 1}
	}
	sc.Reset(w, h, bg)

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
	vPrimary := frame % 8
	vSecondary := (frame + 3) % 8
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: cardX + 10, Y: 54, W: 28, H: 28},
		Src:     imgs[vPrimary],
		Key:     100 + uint64(frame%2),
		Radii:   scene.UniformRadii(4),
		Opacity: 0.9,
	})
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: cardX + 46, Y: 54, W: 24, H: 24},
		Src:     imgs[vSecondary],
		Key:     200 + uint64(vSecondary),
		Opacity: 0.85,
	})
	sc.AddMask(scene.Mask{
		X:     cardX + 80,
		Y:     52,
		Src:   d3d11DynamicMaskVersion(24, 24, frame%6),
		Key:   uint64(300 + frame),
		Color: scene.Color{R: 0.95, G: 0.65, B: 0.25, A: 0.85},
	})
	sc.PopClip()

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

func d3d11VerifyAtlasPixelGrid(t *testing.T, img *image.RGBA, ids []uint32) {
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

func renderD3D11TargetReadback(t *testing.T, c *Context, width, height int, sc *scene.Scene, raster scene.GlyphRasterizer) *image.RGBA {
	t.Helper()
	if err := c.prepare(sc, raster, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	size := webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "d3d11 slot readback target",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		t.Fatalf("CreateTexture failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseTextureView(view)

	stride := readbackStride(width)
	bufSize := uint64(stride * height)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "d3d11 slot readback buf",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bufSize,
	})
	if buf == 0 {
		t.Fatalf("CreateBuffer failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseBuffer(buf)

	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(height)}, Buffer: buf},
		size)
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}

	var img *image.RGBA
	var mapErr error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		if err != nil {
			mapErr = err
			return
		}
		img, mapErr = copyReadbackRGBA(data, width, height, stride, webgpu.TextureFormatRGBA8Unorm)
	})
	if mapErr != nil {
		t.Fatalf("MapRead: %v", mapErr)
	}
	return img
}

func submitD3D11ContinuousFrame(t *testing.T, c *Context, view webgpu.TextureView, width, height int, sc *scene.Scene, raster scene.GlyphRasterizer) {
	t.Helper()
	if err := c.prepare(sc, raster, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := c.submit(enc); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

func TestD3D11MultiSlotSceneParity(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	specs := buildD3D11ComparisonScenes(t)
	k1Ctx, _ := newD3D11ContextWithInFlight(t, 1)
	k3Ctx, _ := newD3D11ContextWithInFlight(t, 3)
	k4Ctx, _ := newD3D11ContextWithInFlight(t, 4)

	for _, scSpec := range specs {
		t.Run(scSpec.name, func(t *testing.T) {
			sc := scSpec.build(t)
			wgpuImg, err := wgpuCtx.renderImage(sc, scSpec.raster, scSpec.format)
			if err != nil {
				t.Fatalf("wgpu renderImage: %v", err)
			}
			k1Img, err := k1Ctx.renderImage(sc, scSpec.raster, scSpec.format)
			if err != nil {
				t.Fatalf("K=1 renderImage: %v", err)
			}
			for _, tc := range []struct {
				k   int
				ctx *Context
			}{
				{3, k3Ctx},
				{4, k4Ctx},
			} {
				got, err := tc.ctx.renderImage(sc, scSpec.raster, scSpec.format)
				if err != nil {
					t.Fatalf("K=%d renderImage: %v", tc.k, err)
				}
				if !bytes.Equal(got.Pix, k1Img.Pix) {
					pt, a, b := firstDifference(got, k1Img)
					t.Fatalf("K=%d differs from K=1 at %v: got=%v want=%v", tc.k, pt, a, b)
				}
				if d, at := maxDiff(wgpuImg, got); d > scSpec.tol {
					t.Fatalf("K=%d vs wgpu diff %d > %d at %v", tc.k, d, scSpec.tol, at)
				}
			}
		})
	}
}

func TestD3D11UploadSlotsContinuousRenderParity(t *testing.T) {
	const width, height = 160, 128
	const frames = 20

	f := newFakeRaster()
	d3d11RegisterDynamicGlyphGroups(f)
	var imgs [8]*image.RGBA
	for v := range 8 {
		size := 24
		if v >= 4 {
			size = 32
		}
		imgs[v] = d3d11DynamicImageVersion(size, size, v)
	}

	renderLoop := func(t *testing.T, k int) []*image.RGBA {
		t.Helper()
		c, dev := newD3D11ContextWithInFlight(t, k)
		if c.slotCount != k {
			t.Fatalf("slotCount = %d, want %d", c.slotCount, k)
		}
		d3d11ConfigureDynamicCacheBudgets(c)
		targets := make([]struct {
			tex  webgpu.Texture
			view webgpu.TextureView
			buf  webgpu.Buffer
		}, frames)
		stride := readbackStride(width)
		bufSize := uint64(stride * height)
		size := webgpu.Extent3D{Width: width, Height: height, DepthOrArrayLayers: 1}
		for i := range frames {
			tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
				Size:   size,
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := c.draw.CreateTextureView(tex)
			buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
				Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
				Size:  bufSize,
			})
			targets[i].tex, targets[i].view, targets[i].buf = tex, view, buf
		}
		defer func() {
			c.draw.WaitIdle()
			for i := range frames {
				c.draw.ReleaseBuffer(targets[i].buf)
				c.draw.ReleaseTextureView(targets[i].view)
				c.draw.ReleaseTexture(targets[i].tex)
			}
		}()

		for i := range frames {
			sc := d3d11BuildDynamicAlternatingFrame(imgs, i, width, height)
			if err := c.prepare(sc, f, width, height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatalf("frame %d prepare: %v", i, err)
			}
			enc := c.draw.CreateCommandEncoder()
			if enc == 0 {
				t.Fatalf("frame %d CreateCommandEncoder failed: %v", i, c.DeviceError())
			}
			if err := c.encode(enc, targets[i].view, webgpu.TextureFormatRGBA8Unorm, width, height, sc); err != nil {
				c.draw.ReleaseCommandEncoder(enc)
				t.Fatalf("frame %d encode: %v", i, err)
			}
			c.draw.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: targets[i].tex},
				webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: height}, Buffer: targets[i].buf},
				size)
			err := c.submit(enc)
			c.draw.ReleaseCommandEncoder(enc)
			if err != nil {
				t.Fatalf("frame %d submit: %v", i, err)
			}
		}

		out := make([]*image.RGBA, frames)
		for i := range frames {
			var mapErr error
			c.draw.MapRead(targets[i].buf, 0, bufSize, func(data []byte, err error) {
				if err != nil {
					mapErr = err
					return
				}
				out[i], mapErr = copyReadbackRGBA(data, width, height, stride, webgpu.TextureFormatRGBA8Unorm)
			})
			if mapErr != nil {
				t.Fatalf("frame %d MapRead: %v", i, mapErr)
			}
		}
		if dev.CompletedSeq() != dev.LastSubmittedSeq() {
			t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		if st := c.Stats(); st.AtlasGrowths == 0 || st.AtlasEvictions == 0 || st.MaskEvictions == 0 {
			t.Fatalf("K=%d expected atlas growth/eviction and mask eviction; stats=%+v", k, st)
		}
		return out
	}

	want := renderLoop(t, 1)
	for _, k := range []int{3, 4} {
		t.Run(fmt.Sprintf("K=%d", k), func(t *testing.T) {
			got := renderLoop(t, k)
			for i := range frames {
				if !bytes.Equal(got[i].Pix, want[i].Pix) {
					pt, a, b := firstDifference(got[i], want[i])
					t.Fatalf("K=%d frame %d differs from K=1 at %v: got=%v want=%v", k, i, pt, a, b)
				}
			}
		})
	}
}

func TestD3D11UploadSlotsRedrawAtlasAndMaskGrowthIsolation(t *testing.T) {
	t.Run("redraw_atlas_same_frame", func(t *testing.T) {
		run := func(t *testing.T, k int) *image.RGBA {
			t.Helper()
			c, dev := newD3D11ContextWithInFlight(t, k)
			c.atlas.initial, c.atlas.max = 32, 32
			f := newFakeRaster()
			size := webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1}
			tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment,
				Size:   size,
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := c.draw.CreateTextureView(tex)
			defer func() {
				c.draw.WaitIdle()
				c.draw.ReleaseTextureView(view)
				c.draw.ReleaseTexture(tex)
			}()
			submitD3D11ContinuousFrame(t, c, view, 64, 64, gridScene(f, 0, 9), f)
			slotBefore := c.slotIdx
			img := renderD3D11TargetReadback(t, c, 64, 64, listScene(f, 20, 6, 7, 8), f)
			d3d11VerifyAtlasPixelGrid(t, img, []uint32{20, 6, 7, 8})
			if c.Stats().AtlasEvictions != 1 {
				t.Fatalf("K=%d AtlasEvictions = %d, want 1", k, c.Stats().AtlasEvictions)
			}
			if k > 1 {
				wantSlot := (slotBefore + 2) % k
				if c.slotIdx != wantSlot {
					t.Fatalf("K=%d slotIdx = %d, want %d", k, c.slotIdx, wantSlot)
				}
			}
			if dev.CompletedSeq() != dev.LastSubmittedSeq() {
				t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
			}
			return img
		}
		want := run(t, 1)
		got := run(t, 3)
		if !bytes.Equal(got.Pix, want.Pix) {
			pt, a, b := firstDifference(got, want)
			t.Fatalf("K=3 redrawAtlas mismatch at %v: got=%v want=%v", pt, a, b)
		}
	})

	t.Run("mask_tex_growth_isolation", func(t *testing.T) {
		buildBigClipScene := func() *scene.Scene {
			var sc scene.Scene
			sc.Reset(160, 128, black)
			sc.PushLayer(plainLayer(scene.Rect{W: 120, H: 100}, 0.8))
			for i := range clipMasksPerRow + 2 {
				x := float32(i % 10 * 10)
				sc.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
				sc.PopClip()
			}
			sc.PopLayer()
			return &sc
		}
		small, smallRaster := buildAllResourcesScene()
		big := buildBigClipScene()

		run := func(t *testing.T, k int) ([32]byte, [32]byte) {
			t.Helper()
			c, dev := newD3D11ContextWithInFlight(t, k)
			size := webgpu.Extent3D{Width: 160, Height: 128, DepthOrArrayLayers: 1}
			tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment,
				Size:   size,
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			view := c.draw.CreateTextureView(tex)
			defer func() {
				c.draw.WaitIdle()
				c.draw.ReleaseTextureView(view)
				c.draw.ReleaseTexture(tex)
			}()
			for range max(3, k) {
				submitD3D11ContinuousFrame(t, c, view, 160, 128, small, smallRaster)
			}
			bigImg := renderD3D11TargetReadback(t, c, 160, 128, big, nil)
			smallImg := renderD3D11TargetReadback(t, c, 160, 128, small, smallRaster)
			if dev.CompletedSeq() != dev.LastSubmittedSeq() {
				t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
			}
			return sha256.Sum256(bigImg.Pix), sha256.Sum256(smallImg.Pix)
		}
		wb, ws := run(t, 1)
		gb, gs := run(t, 3)
		if gb != wb || gs != ws {
			t.Fatalf("K=3 maskTex growth isolation mismatch: big=%v small=%v", gb == wb, gs == ws)
		}
	})
}

func TestD3D11MultiSlotContextSyncLifetime(t *testing.T) {
	run := func(t *testing.T, k int, intermittent bool) [32]byte {
		t.Helper()
		const w, h = 160, 128
		c, dev := newD3D11ContextWithInFlight(t, k)
		d3d11ConfigureDynamicCacheBudgets(c)
		f := newFakeRaster()
		d3d11RegisterDynamicGlyphGroups(f)
		var imgs [8]*image.RGBA
		for v := range 8 {
			sz := 24
			if v >= 4 {
				sz = 32
			}
			imgs[v] = d3d11DynamicImageVersion(sz, sz, v)
		}
		var final [32]byte
		for frame := range 12 {
			sc := d3d11BuildDynamicAlternatingFrame(imgs, frame, w, h)
			img, err := c.RenderImage(sc, f)
			if err != nil {
				t.Fatalf("frame %d RenderImage: %v", frame, err)
			}
			if frame == 11 {
				final = sha256.Sum256(img.Pix)
			}
			if intermittent && (frame+1)%k == 0 {
				time.Sleep(5 * time.Millisecond)
			}
		}
		if dev.CompletedSeq() != dev.LastSubmittedSeq() {
			t.Fatalf("K=%d completed=%d != submitted=%d", k, dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		c.Close()
		if !dev.Closed() {
			t.Fatal("dev.Closed() must be true after Context.Close")
		}
		return final
	}
	want := run(t, 1, false)
	for _, k := range []int{3, 4} {
		for _, intermittent := range []bool{false, true} {
			if got := run(t, k, intermittent); got != want {
				t.Fatalf("K=%d intermittent=%v digest differed from K=1", k, intermittent)
			}
		}
	}
}

func runD3D11MultiSlotBenchmark(b *testing.B, k, width, height int, frame *scene.Scene, raster scene.GlyphRasterizer, check func(*Context)) {
	b.Helper()
	c, _ := newD3D11ContextWithInFlight(b, k)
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
	c.draw.WaitIdle()
	b.StopTimer()
}

// BenchmarkD3D11RenderFrameMultiSlot measures continuous native D3D11 frame
// submissions across queue depths K=1, 3, and 4.
func BenchmarkD3D11RenderFrameMultiSlot(b *testing.B) {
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
			runD3D11MultiSlotBenchmark(b, k, width, height, &frame, raster, nil)
		})
	}
	b.Run("wgpu", func(b *testing.B) {
		requireWGPUBackend(b)
		c := openTestContext(b)
		draw := benchmarkTarget(b, c, width, height)
		for range 4 {
			draw(&frame, raster)
		}
		c.draw.WaitIdle()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			draw(&frame, raster)
		}
		c.draw.WaitIdle()
		b.StopTimer()
	})
}

// BenchmarkD3D11LayerCompositeMultiSlot measures continuous native D3D11
// compositing layers across queue depths K=1, 3, and 4.
func BenchmarkD3D11LayerCompositeMultiSlot(b *testing.B) {
	frame, raster := buildMotionLikeScene(true)
	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			runD3D11MultiSlotBenchmark(b, k, frame.Width, frame.Height, frame, raster, func(c *Context) {
				if len(c.pages) == 0 {
					b.Fatal("expected active layer pages")
				}
			})
		})
	}
}

// BenchmarkD3D11RoundedClipMultiSlot measures continuous native D3D11
// 200-tile rounded clip grid across queue depths K=1, 3, and 4.
func BenchmarkD3D11RoundedClipMultiSlot(b *testing.B) {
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
			runD3D11MultiSlotBenchmark(b, k, width, height, &frame, raster, func(c *Context) {
				if len(c.clipMasks) == 0 {
					b.Fatal("expected active clip masks")
				}
			})
		})
	}
}
