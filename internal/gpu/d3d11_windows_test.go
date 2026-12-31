//go:build windows && (amd64 || arm64)

package gpu

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func openD3D11TestDevice(tb testing.TB) *d3d11native.Device {
	tb.Helper()
	dev, err := d3d11native.Open()
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, d3d11native.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
			tb.Fatalf("D3D11 required but Open failed: %v", err)
		}
		tb.Skipf("D3D11 unavailable: %v", err)
	}
	if err != nil {
		tb.Fatalf("d3d11native.Open failed: %v", err)
	}
	tb.Cleanup(func() {
		if ferr := dev.Fault(); ferr != nil {
			tb.Errorf("d3d11native device fault: %v", ferr)
		}
		dev.Close()
	})
	return dev
}

func makeQuadInstanceBytes(x, y, w, h float32, fill, border, radii, params, edges [4]float32) []byte {
	var buf [96]byte
	vals := [6][4]float32{
		{x, y, w, h},
		fill,
		border,
		radii,
		params,
		edges,
	}
	for i := range vals {
		for j := range 4 {
			binary.LittleEndian.PutUint32(buf[(i*4+j)*4:], math.Float32bits(vals[i][j]))
		}
	}
	return buf[:]
}

func renderSingleQuadScene(t *testing.T, dev webgpu.RenderDevice, w, h uint32, fmt webgpu.TextureFormat, instances []byte, scissor [4]uint32, subMaskData []byte, maskLayout webgpu.TextureDataLayout, maskOrigin webgpu.Origin3D, maskExtent webgpu.Extent3D, secondDrawOffset uint64) []byte {
	t.Helper()
	mod := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "ambi", Code: shaderSource})
	if mod == 0 {
		t.Fatalf("CreateShaderModule failed: %v", dev.Fault())
	}
	defer dev.ReleaseShaderModule(mod)

	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	if bgl0 == 0 {
		t.Fatalf("CreateBindGroupLayout failed: %v", dev.Fault())
	}
	defer dev.ReleaseBindGroupLayout(bgl0)

	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	if pl == 0 {
		t.Fatalf("CreatePipelineLayout failed: %v", dev.Fault())
	}
	defer dev.ReleasePipelineLayout(pl)

	attrs := make([]webgpu.VertexAttribute, 6)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "quad", Layout: pl, Module: mod,
		VertexEntry: "vs_quad", FragmentEntry: "fs_quad",
		ArrayStride: 96, Attributes: attrs,
		Format: fmt, SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	})
	if pipe == 0 {
		t.Fatalf("CreateRenderPipeline(quad) failed: %v", dev.Fault())
	}
	defer dev.ReleaseRenderPipeline(pipe)

	vpBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "vp", Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16,
	})
	defer dev.ReleaseBuffer(vpBuf)
	var vpBytes [16]byte
	binary.LittleEndian.PutUint32(vpBytes[0:4], math.Float32bits(float32(w)))
	binary.LittleEndian.PutUint32(vpBytes[4:8], math.Float32bits(float32(h)))
	dev.WriteBuffer(vpBuf, 0, vpBytes[:])

	maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Label:  "mask",
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	defer dev.ReleaseTexture(maskTex)
	if len(subMaskData) > 0 {
		dev.WriteTexture(webgpu.TextureCopy{Texture: maskTex, Origin: maskOrigin}, subMaskData, maskLayout, maskExtent)
	}
	maskView := dev.CreateTextureView(maskTex)
	defer dev.ReleaseTextureView(maskView)

	bg0 := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Label: "bg0", Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: webgpu.WholeSize},
			{Binding: 1, TextureView: maskView},
		},
	})
	if bg0 == 0 {
		t.Fatalf("CreateBindGroup failed: %v", dev.Fault())
	}
	defer dev.ReleaseBindGroup(bg0)

	vb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "vb", Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: uint64(len(instances)),
	})
	defer dev.ReleaseBuffer(vb)
	dev.WriteBuffer(vb, 0, instances)

	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Label: "rt", Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size: webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1}, Format: fmt,
	})
	defer dev.ReleaseTexture(rt)
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)

	bpr := uint32(readbackStride(int(w)))
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "rb", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: uint64(bpr * h),
	})
	defer dev.ReleaseBuffer(rb)

	enc := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
			ClearValue: webgpu.Color{Red: 0.1, Green: 0.15, Blue: 0.2, Alpha: 1.0},
		},
	})
	dev.SetPipeline(pass, pipe)
	dev.SetBindGroup(pass, 0, bg0)
	dev.SetVertexBuffer(pass, 0, vb, 0, webgpu.WholeSize)
	dev.SetScissorRect(pass, scissor[0], scissor[1], scissor[2], scissor[3])
	dev.Draw(pass, 6, 1, 0, 0)
	if secondDrawOffset > 0 {
		// Exercise VB dirty-key offset change (same buffer handle and stride, different offset).
		dev.SetVertexBuffer(pass, 0, vb, secondDrawOffset, uint64(len(instances))-secondDrawOffset)
		dev.Draw(pass, 6, 1, 0, 0)
	}
	dev.EndRenderPass(pass)
	dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: rt},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: bpr, RowsPerImage: h}},
		webgpu.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1})
	cmd := dev.Finish(enc)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", dev.Fault())
	}
	dev.Submit(cmd)

	pixels := make([]byte, w*h*4)
	var readErr error
	dev.MapRead(rb, 0, uint64(bpr*h), func(data []byte, err error) {
		readErr = err
		if err != nil {
			return
		}
		for y := range h {
			copy(pixels[y*w*4:(y+1)*w*4], data[y*bpr:y*bpr+w*4])
		}
	})
	if readErr != nil {
		t.Fatalf("MapRead failed: %v", readErr)
	}
	return pixels
}

func TestD3D11QuadOffscreenAndParityAgainstWGPU(t *testing.T) {
	requireWGPUBackend(t)
	d3d := openD3D11TestDevice(t)
	wgpuDev := openWGPU(t)
	defer wgpuDev.Close()

	// Two overlapping quads: opaque rounded rect + translucent blend rect drawn via VB offset switch.
	q1 := makeQuadInstanceBytes(
		4, 4, 24, 16,
		[4]float32{0.9, 0.25, 0.2, 1.0},
		[4]float32{1.0, 0.9, 0.2, 1.0},
		[4]float32{4, 4, 4, 4},
		[4]float32{0, -1, 0, 0},
		[4]float32{2, 2, 2, 2},
	)
	q2 := makeQuadInstanceBytes(
		12, 8, 20, 18,
		[4]float32{0.2, 0.6, 0.95, 0.5},
		[4]float32{0, 0, 0, 0},
		[4]float32{2, 2, 2, 2},
		[4]float32{0, -1, 0, 0},
		[4]float32{0, 0, 0, 0},
	)
	instances := append(append([]byte(nil), q1...), q2...)

	// Upload a 2x2 sub-region at non-zero origin (1,1) with truncated last row (no trailing padding).
	subMask := make([]byte, 80+32) // row0 (32B) + 48B pad + row1 (32B, no trailing pad)
	for i := range 32 {
		subMask[i] = 0
		subMask[80+i] = 0
	}
	maskLayout := webgpu.TextureDataLayout{BytesPerRow: 80, RowsPerImage: 2}
	maskOrigin := webgpu.Origin3D{X: 1, Y: 1}
	maskExtent := webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1}

	const w, h = 40, 32
	// Narrow scissor clips the right edge of q1/q2 and the bottom edge of q2.
	scissor := [4]uint32{2, 2, 18, 16}
	gotD3D := renderSingleQuadScene(t, d3d, w, h, webgpu.TextureFormatBGRA8Unorm, instances, scissor, subMask, maskLayout, maskOrigin, maskExtent, 96)
	gotWGPU := renderSingleQuadScene(t, wgpuDev, w, h, webgpu.TextureFormatBGRA8Unorm, instances, scissor, subMask, maskLayout, maskOrigin, maskExtent, 96)

	maxDiff := 0
	for i := range gotD3D {
		d := int(gotD3D[i]) - int(gotWGPU[i])
		if d < 0 {
			d = -d
		}
		if d > maxDiff {
			maxDiff = d
		}
	}
	t.Logf("quad parity D3D11(%s) vs WGPU(%s): max channel diff = %d LSB",
		d3d.AdapterInfo().Name, wgpuDev.AdapterInfo().Name, maxDiff)
	if maxDiff > 1 {
		t.Fatalf("quad pixel diff %d LSB exceeds <= 1 LSB threshold", maxDiff)
	}
	pixelAt := func(px, py uint32) [4]byte {
		off := (py*w + px) * 4
		return [4]byte{gotD3D[off], gotD3D[off+1], gotD3D[off+2], gotD3D[off+3]}
	}
	clearPx := pixelAt(0, 0)
	insideQ1 := pixelAt(10, 10)
	insideOverlap := pixelAt(16, 12)
	clippedRight := pixelAt(24, 12)
	clippedBottom := pixelAt(14, 22)
	if insideQ1 == clearPx {
		t.Fatalf("inside scissor q1 pixel (10,10)=%v equals clear pixel %v", insideQ1, clearPx)
	}
	if insideOverlap == clearPx || insideOverlap == insideQ1 {
		t.Fatalf("inside scissor overlap pixel (16,12)=%v did not blend q2 over q1=%v (clear=%v)", insideOverlap, insideQ1, clearPx)
	}
	if clippedRight != clearPx {
		t.Fatalf("right-clipped pixel (24,12)=%v escaped scissor [2,2,18,16], want clear=%v", clippedRight, clearPx)
	}
	if clippedBottom != clearPx {
		t.Fatalf("bottom-clipped pixel (14,22)=%v escaped scissor [2,2,18,16], want clear=%v", clippedBottom, clearPx)
	}
}

func newD3D11TestContext(tb testing.TB) *Context {
	tb.Helper()
	dev := openD3D11TestDevice(tb)
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		tb.Fatalf("newContext(d3d11) failed: %v", err)
	}
	tb.Cleanup(func() {
		if ferr := c.DeviceError(); ferr != nil {
			tb.Errorf("d3d11 context device error: %v", ferr)
		}
		c.Close()
	})
	return c
}

type d3d11SynthRaster struct {
	w, h int
}

func (r d3d11SynthRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	img := image.NewAlpha(image.Rect(0, 0, r.w, r.h))
	id := k.Glyph
	for y := range r.h {
		for x := range r.w {
			v := uint8(64 + ((x*7 + y*13 + int(id)*37 + int(k.SubX)*19) % 191))
			img.SetAlpha(x, y, color.Alpha{A: v})
		}
	}
	return img, 0, r.h, true
}

func makeD3D11CheckerRGBA(w, h int, a, b color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := a
			if (x/4+y/4)%2 == 1 {
				c = b
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func buildD3D11ComparisonScenes(t *testing.T) []struct {
	name   string
	tol    int
	format webgpu.TextureFormat
	build  func(t *testing.T) *scene.Scene
	raster scene.GlyphRasterizer
	check  func(t *testing.T, d3dCtx *Context)
} {
	t.Helper()
	fonts := newFonts(t)
	fontRaster := fonts.NewGlyphRasterizer()
	linearTile := makeD3D11CheckerRGBA(32, 32, color.RGBA{220, 40, 40, 220}, color.RGBA{20, 180, 220, 255})
	nearestTile := makeD3D11CheckerRGBA(8, 8, color.RGBA{30, 240, 90, 255}, color.RGBA{240, 230, 40, 255})
	gradSuite := makeGradMaskSuite()

	return []struct {
		name   string
		tol    int
		format webgpu.TextureFormat
		build  func(t *testing.T) *scene.Scene
		raster scene.GlyphRasterizer
		check  func(t *testing.T, d3dCtx *Context)
	}{
		{
			name:   "QuadsBorderCircleClipAndScissor",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 8, Y: 8, W: 70, H: 46},
					Fill:        scene.Color{R: 0.9, G: 0.25, B: 0.2, A: 0.85},
					BorderColor: scene.Color{R: 0.98, G: 0.92, B: 0.3, A: 1},
					BorderWidth: 3,
					Radii:       [4]float32{12, 4, 16, 8},
				})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 90, Y: 10, W: 38, H: 38},
					Fill:        scene.Color{R: 0.2, G: 0.75, B: 0.95, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 0.9},
					BorderWidth: 2,
					Radii:       [4]float32{19, 19, 19, 19},
				})
				sc.PushClip(scene.Rect{X: 20, Y: 62, W: 110, H: 42})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 5, Y: 50, W: 150, H: 66},
					Fill:   scene.Color{R: 0.3, G: 0.85, B: 0.4, A: 0.75},
					Radii:  [4]float32{10, 10, 10, 10},
				})
				sc.PushClip(scene.Rect{X: 40, Y: 70, W: 50, H: 24})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 0, Y: 0, W: 160, H: 120},
					Fill:   scene.Color{R: 1, G: 0.1, B: 0.7, A: 0.6},
				})
				sc.PopClip()
				sc.PopClip()
				return &sc
			},
		},
		{
			name:   "GlyphsAndShadows",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			raster: fontRaster,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(180, 96, scene.Color{R: 0.95, G: 0.95, B: 0.92, A: 1})
				sc.AddShadow(scene.Shadow{
					Bounds: scene.Rect{X: 16, Y: 14, W: 140, H: 54},
					Radii:  [4]float32{10, 10, 10, 10},
					Blur:   10,
					Spread: 2,
					Color:  scene.Color{R: 0.05, G: 0.08, B: 0.15, A: 0.45},
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 16, Y: 14, W: 140, H: 54},
					Fill:   scene.Color{R: 1, G: 1, B: 1, A: 1},
					Radii:  [4]float32{10, 10, 10, 10},
				})
				for i := uint32(1); i <= 14; i++ {
					sc.AddGlyph(scene.Glyph{
						Key:   scene.GlyphKey{Face: 0, Glyph: i + 10, Size: 20},
						X:     22 + float32(i)*8.25,
						Y:     46,
						Color: scene.Color{R: 0.1, G: 0.15, B: 0.25, A: 0.95},
					})
				}
				return &sc
			},
		},
		{
			name:   "ImagesLinearNearestAffine",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 100, scene.Color{R: 0.12, G: 0.12, B: 0.12, A: 1})
				sc.AddImage(scene.Image{
					Bounds:  scene.Rect{X: 8, Y: 10, W: 56, H: 56},
					Src:     linearTile,
					Key:     101,
					Version: 1,
					Radii:   [4]float32{8, 8, 8, 8},
					Opacity: 0.9,
					Filter:  scene.FilterLinear,
				})
				sc.AddImage(scene.Image{
					Bounds:  scene.Rect{X: 72, Y: 10, W: 36, H: 36},
					Src:     nearestTile,
					Key:     102,
					Version: 1,
					Opacity: 1,
					Filter:  scene.FilterNearest,
				})
				angle := float64(0.35)
				cosA, sinA := float32(math.Cos(angle)), float32(math.Sin(angle))
				sc.AddImage(scene.Image{
					Bounds:    scene.Rect{X: 118, Y: 18, W: 34, H: 34},
					Src:       linearTile,
					Key:       101,
					Version:   1,
					Radii:     [4]float32{4, 4, 4, 4},
					Opacity:   0.85,
					HasAffine: true,
					Affine:    [4]float32{cosA, -sinA, sinA, cosA},
				})
				maskImg := image.NewAlpha(image.Rect(0, 0, 24, 24))
				for y := range 24 {
					for x := range 24 {
						if (x-12)*(x-12)+(y-12)*(y-12) <= 100 {
							maskImg.SetAlpha(x, y, color.Alpha{A: 220})
						}
					}
				}
				sc.AddMask(scene.Mask{
					X:     76,
					Y:     56,
					Src:   maskImg,
					Key:   9001,
					Color: scene.Color{R: 1.0, G: 0.4, B: 0.2, A: 0.9},
				})
				return &sc
			},
		},
		{
			name:   "LayersNestedPerspectiveAndDeepClip",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(160, 120, scene.Color{R: 0.05, G: 0.06, B: 0.09, A: 1})
				for d := range 8 {
					inset := float32(d * 2)
					sc.PushRoundedClip(
						scene.Rect{X: 6 + inset, Y: 6 + inset, W: 148 - inset*2, H: 108 - inset*2},
						[4]float32{14, 14, 14, 14},
					)
				}
				sc.PushLayer(scene.Layer{
					Bounds:   scene.Rect{X: 16, Y: 16, W: 90, H: 70},
					Opacity:  0.75,
					Scale:    1.1,
					Rotation: 0.15,
					Origin:   scene.Point{X: 50, Y: 50},
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 18, Y: 18, W: 70, H: 50},
					Fill:   scene.Color{R: 0.95, G: 0.45, B: 0.15, A: 1},
					Radii:  [4]float32{8, 8, 8, 8},
				})
				sc.PushLayer(scene.Layer{
					Bounds:  scene.Rect{X: 28, Y: 28, W: 48, H: 36},
					Opacity: 0.6,
					Scale:   1,
				})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 28, Y: 28, W: 48, H: 36},
					Fill:   scene.Color{R: 0.1, G: 0.85, B: 0.9, A: 1},
				})
				sc.PopLayer()
				sc.PopLayer()

				xf := scene.NewLayerTransform([16]float64{
					1.0, 0.08, 0, 0,
					-0.06, 0.95, 0, 0,
					0, 0, 1, 0,
					0.002, 0.001, 0, 1,
				}, false)
				sc.PushTransformedLayer(scene.Layer{
					Bounds:  scene.Rect{X: 70, Y: 35, W: 64, H: 60},
					Opacity: 0.88,
					Scale:   1,
					Origin:  scene.Point{X: 102, Y: 65},
				}, xf)
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 72, Y: 37, W: 60, H: 56},
					Fill:        scene.Color{R: 0.4, G: 0.5, B: 1.0, A: 0.9},
					BorderColor: scene.Color{R: 1, G: 1, B: 1, A: 1},
					BorderWidth: 2,
					Radii:       [4]float32{6, 6, 6, 6},
				})
				sc.PopLayer()
				for range 8 {
					sc.PopClip()
				}
				return &sc
			},
		},
		{
			name:   "OddSize13x17Readback",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(13, 17, scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 2, Y: 3, W: 9, H: 11},
					Fill:   scene.Color{R: 0.9, G: 0.6, B: 0.1, A: 0.8},
					Radii:  [4]float32{2, 2, 2, 2},
				})
				return &sc
			},
		},
		{
			name:   "GradMaskLinearAndRoundedClip",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build:  func(_ *testing.T) *scene.Scene { return gradSuite[2].sc },
		},
		{
			name:   "PerspectiveNearPlaneCrossing",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(128, 128, black)
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 128, H: 128}, Fill: scene.Color{R: 0.1, G: 0.2, B: 0.4, A: 1}})
				lt := scene.NewLayerTransform(mul4(perspective4(40), rotateY4(deg(65))), true)
				sc.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: 16, Y: 16, W: 96, H: 96}, Opacity: 0.9, Scale: 1, Origin: scene.Point{X: 64, Y: 64}}, lt)
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 88, H: 88}, Fill: green, Radii: scene.UniformRadii(8)})
				sc.PopLayer()
				return &sc
			},
		},
		{
			name:   "MaxClipDepth32",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(96, 96, scene.Color{R: 0.05, G: 0.05, B: 0.05, A: 1})
				for i := range scene.MaxClipMaskDepth {
					off := float32(i) * 0.75
					sc.PushRoundedClip(
						scene.Rect{X: 4 + off, Y: 4 + off, W: 88 - off*2, H: 88 - off*2},
						[4]float32{10, 10, 10, 10},
					)
				}
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 0, Y: 0, W: 96, H: 96},
					Fill:   scene.Color{R: 0.85, G: 0.3, B: 0.9, A: 1},
				})
				for range scene.MaxClipMaskDepth {
					sc.PopClip()
				}
				return &sc
			},
		},
		{
			name:   "BGRA8UnormTarget",
			tol:    1,
			format: webgpu.TextureFormatBGRA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				var sc scene.Scene
				sc.Reset(64, 64, scene.Color{R: 0.15, G: 0.25, B: 0.55, A: 1})
				sc.AddQuad(scene.Quad{
					Bounds:      scene.Rect{X: 10, Y: 10, W: 44, H: 44},
					Fill:        scene.Color{R: 0.9, G: 0.2, B: 0.3, A: 0.85},
					BorderColor: scene.Color{R: 0.2, G: 0.95, B: 0.4, A: 1},
					BorderWidth: 3,
					Radii:       [4]float32{8, 8, 8, 8},
				})
				return &sc
			},
		},
		{
			name:   "LayerViewsOver64KiB",
			tol:    1,
			format: webgpu.TextureFormatRGBA8Unorm,
			build: func(_ *testing.T) *scene.Scene {
				// 270 nested layers produce 270 distinct depth pages (270 * 256 B = 69120 B > 64 KiB),
				// exercising chunk 0 (pages 1..256) and chunk 1 (pages 257..270) through Context.
				const depth = 270
				var sc scene.Scene
				sc.Reset(48, 48, scene.Color{R: 0.05, G: 0.07, B: 0.1, A: 1})
				for range depth {
					sc.PushLayer(scene.Layer{
						Bounds:  scene.Rect{X: 4, Y: 4, W: 40, H: 40},
						Opacity: 1, // keeps every layer un-elided by Scene.tryElideLayer
						Scale:   1,
					})
				}
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: 10, Y: 10, W: 28, H: 28},
					Fill:   scene.Color{R: 0.9, G: 0.35, B: 0.2, A: 1},
					Radii:  scene.UniformRadii(6),
				})
				for range depth {
					sc.PopLayer()
				}
				return &sc
			},
			check: func(t *testing.T, d3dCtx *Context) {
				t.Helper()
				if len(d3dCtx.pages) <= 256 || d3dCtx.activeSlot().layerViews.size <= 65536 {
					t.Fatalf("expected >256 pages and layerViews > 65536 B, got pages=%d size=%d",
						len(d3dCtx.pages), d3dCtx.activeSlot().layerViews.size)
				}
			},
		},
	}
}

func TestD3D11MatchesWGPUOffscreenPixels(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	d3dCtx := newD3D11TestContext(t)

	for _, scSpec := range buildD3D11ComparisonScenes(t) {
		t.Run(scSpec.name, func(t *testing.T) {
			sc := scSpec.build(t)
			wgpuImg, err := wgpuCtx.renderImage(sc, scSpec.raster, scSpec.format)
			if err != nil {
				t.Fatalf("wgpu renderImage: %v", err)
			}
			d3dImg, err := d3dCtx.renderImage(sc, scSpec.raster, scSpec.format)
			if err != nil {
				t.Fatalf("d3d11 renderImage: %v", err)
			}
			if scSpec.check != nil {
				scSpec.check(t, d3dCtx)
			}
			if scSpec.name == "LayerViewsOver64KiB" {
				if center := d3dImg.RGBAAt(24, 24); center.R < 150 {
					t.Fatalf("LayerViewsOver64KiB center pixel (24,24)=%v, want non-background orange/red", center)
				}
			}
			d, at := maxDiff(wgpuImg, d3dImg)
			t.Logf("%s: max per-channel diff = %d at %v", scSpec.name, d, at)
			if d > scSpec.tol {
				p, wa, da := firstDifference(wgpuImg, d3dImg)
				t.Fatalf("%s pixel diff %d > %d at %v (first diff at %v: wgpu=%+v d3d11=%+v)",
					scSpec.name, d, scSpec.tol, at, p, wa, da)
			}
		})
	}
}

func TestD3D11GradMaskAndCPUParity(t *testing.T) {
	requireWGPUBackend(t)
	d3dCtx := newD3D11TestContext(t)
	wgpuCtx := newTestContext(t)
	for _, tc := range makeGradMaskSuite() {
		t.Run(tc.name, func(t *testing.T) {
			dBatched := renderWithBatchMode(t, d3dCtx, tc.sc, false)
			dUnbatched := renderWithBatchMode(t, d3dCtx, tc.sc, true)
			assertImagesByteEqual(t, fmt.Sprintf("d3d11 %s batched vs unbatched", tc.name), dBatched, dUnbatched)
			if tc.ref != nil {
				tol := 1
				if d3dCtx.Adapter().Software && tc.name == "rounded_clip_and_layer" {
					tol = 2
				}
				assertGradMaskChannelMaxDiff(t, fmt.Sprintf("d3d11 %s vs cpu", tc.name), dBatched, tc.ref, tol)
			}
			wBatched := renderWithBatchMode(t, wgpuCtx, tc.sc, false)
			assertGradMaskChannelMaxDiff(t, fmt.Sprintf("d3d11 vs wgpu %s", tc.name), dBatched, wBatched, 1)
		})
	}
}

func TestD3D11BatchMatchesUnbatched2x2Random(t *testing.T) {
	c := newD3D11TestContext(t)
	f := newFakeRaster()
	for id := uint32(1); id <= 6; id++ {
		f.solid(id, int(4+id), int(5+id), uint8(160+id*15))
	}
	img1 := patternImage(12, 12)
	img2 := solidImage(8, 8, rgba(green))
	mask1 := coverageMask(10, 10)
	mask2 := coverageMask(8, 12)

	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0x6261746368))
			var sc scene.Scene
			const W, H = 256, 256
			sc.Reset(W, H, scene.Color{R: 0.08, G: 0.1, B: 0.14, A: 1})

			clipDepth := 0
			layerDepth := 0
			pushRandClip := func() {
				if clipDepth >= 3 {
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
				clipDepth++
			}
			for step := range 85 {
				switch rng.IntN(12) {
				case 0:
					pushRandClip()
				case 1:
					if clipDepth > 0 {
						sc.PopClip()
						clipDepth--
					}
				case 2:
					if layerDepth < 2 && step < 75 {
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
						layerDepth++
					}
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
						gid := uint32(1 + rng.IntN(6))
						sc.AddGlyph(scene.Glyph{Key: key(gid), X: float32(rng.IntN(260) - 10), Y: float32(rng.IntN(260) - 10), Color: col})
					}
				case 9:
					k := uint64(1 + rng.IntN(2))
					src := img1
					if k == 2 {
						src = img2
					}
					sc.AddImage(scene.Image{
						Bounds: scene.Rect{X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), W: float32(8 + rng.IntN(28)), H: float32(8 + rng.IntN(28))},
						Src:    src, Key: k, Radii: scene.UniformRadii(float32(rng.IntN(6))), Opacity: 0.4 + 0.6*rng.Float32(),
					})
				case 10:
					k := uint64(10 + rng.IntN(2))
					src := mask1
					if k == 11 {
						src = mask2
					}
					sc.AddMask(scene.Mask{
						X: float32(rng.IntN(240) - 10), Y: float32(rng.IntN(240) - 10), Src: src, Key: k,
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
			assert2x2ZeroPixelDiff(t, c, &sc, f)
		})
	}
}

func TestD3D11AtlasGrowthEvictionAndMatchesWGPU(t *testing.T) {
	requireWGPUBackend(t)
	wgpuCtx := openTestContext(t)
	d3dCtx := newD3D11TestContext(t)
	raster := d3d11SynthRaster{w: 400, h: 400}

	drawBatch := func(ctx *Context, from, to uint32) *image.RGBA {
		var sc scene.Scene
		sc.Reset(420, 420, scene.Color{R: 0, G: 0, B: 0, A: 1})
		for id := from; id <= to; id++ {
			sc.AddGlyph(scene.Glyph{
				Key:   scene.GlyphKey{Glyph: id, Size: 64},
				X:     4,
				Y:     404,
				Color: scene.Color{R: 0.9, G: 0.8, B: 0.2, A: 1},
			})
		}
		img, err := ctx.RenderImage(&sc, raster)
		if err != nil {
			t.Fatalf("RenderImage glyphs [%d..%d]: %v", from, to, err)
		}
		return img
	}

	first := drawBatch(d3dCtx, 1, 1)
	uploads := d3dCtx.Stats().GlyphUploads
	_ = drawBatch(d3dCtx, 1, 1)
	if d3dCtx.Stats().GlyphUploads != uploads {
		t.Fatalf("cached glyph frame re-uploaded: %d -> %d", uploads, d3dCtx.Stats().GlyphUploads)
	}
	for batchStart := uint32(2); batchStart < 120; batchStart += 10 {
		dImg := drawBatch(d3dCtx, batchStart, batchStart+9)
		wImg := drawBatch(wgpuCtx, batchStart, batchStart+9)
		if d, at := maxDiff(wImg, dImg); d > 1 {
			t.Fatalf("atlas batch %d..%d wgpu vs d3d11 diff = %d at %v", batchStart, batchStart+9, d, at)
		}
	}
	st := d3dCtx.Stats()
	if st.AtlasGrowths == 0 || st.AtlasEvictions == 0 {
		t.Fatalf("expected AtlasGrowths and AtlasEvictions > 0, got %+v", st)
	}
	reImg := drawBatch(d3dCtx, 1, 1)
	if d, at := maxDiff(first, reImg); d != 0 {
		t.Fatalf("post-eviction redraw of glyph 1 diff = %d at %v, want 0", d, at)
	}
}

func TestD3D11AtlasCopyAllowsUnrelatedUnusedSlot01AndChecksMinSize(t *testing.T) {
	c := newD3D11TestContext(t)
	sm := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "atlas_unused_slot", Code: shaderSource})
	if sm == 0 {
		t.Fatalf("CreateShaderModule failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseShaderModule(sm)

	bgl0 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "g0_with_unused_sampler",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	defer c.draw.ReleaseBindGroupLayout(bgl0)
	bgl1 := c.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		Label:      "g1_atlas_tex",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	defer c.draw.ReleaseBindGroupLayout(bgl1)
	pl := c.draw.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		Label: "pl_atlas_unused_slot", BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0, bgl1},
	})
	defer c.draw.ReleasePipelineLayout(pl)
	pipe := c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
		Label: "atlas_copy_unused_01", Layout: pl, Module: sm,
		VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
		ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
		SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
		Attributes: []webgpu.VertexAttribute{
			{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
		},
	})
	if pipe == 0 {
		t.Fatalf("CreateRenderPipeline(fs_atlas with unused sampler at (0,1)) failed: %v", c.DeviceError())
	}
	defer c.draw.ReleaseRenderPipeline(pipe)

	srcTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer c.draw.ReleaseTexture(srcTex)
	srcView := c.draw.CreateTextureView(srcTex)
	defer c.draw.ReleaseTextureView(srcView)

	var srcPixels [64]byte
	for y := range 4 {
		for x := range 4 {
			srcPixels[(1+y)*8+(2+x)] = uint8(40 + y*31 + x*17)
		}
	}
	c.draw.WriteTexture(webgpu.TextureCopy{Texture: srcTex}, srcPixels[:],
		webgpu.TextureDataLayout{BytesPerRow: 8, RowsPerImage: 8},
		webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1})

	dstTex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	defer c.draw.ReleaseTexture(dstTex)
	dstView := c.draw.CreateTextureView(dstTex)
	defer c.draw.ReleaseTextureView(dstView)

	vpBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
	defer c.draw.ReleaseBuffer(vpBuf)
	vpData := [4]float32{8, 8, 0, 0}
	c.draw.WriteBuffer(vpBuf, 0, bytesOf(vpData[:]))
	samp := c.draw.CreateSampler(webgpu.SamplerDescriptor{})
	defer c.draw.ReleaseSampler(samp)
	bg0 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: vpBuf, Offset: 0, Size: 16},
			{Binding: 1, Sampler: samp},
		},
	})
	defer c.draw.ReleaseBindGroup(bg0)
	bg1 := c.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl1, EntryCount: 1,
		Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: srcView}},
	})
	defer c.draw.ReleaseBindGroup(bg1)

	instBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: glyphStride})
	defer c.draw.ReleaseBuffer(instBuf)
	inst := [1]glyphInstance{{rect: [4]float32{3, 2, 4, 4}, uv: [4]float32{2, 1, -1, 0}, color: [4]float32{1, 1, 1, 1}}}
	c.draw.WriteBuffer(instBuf, 0, bytesOf(inst[:]))

	readBuf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 8 * 256})
	defer c.draw.ReleaseBuffer(readBuf)

	enc := c.draw.CreateCommandEncoder()
	rp := c.draw.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: dstView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	c.draw.SetPipeline(rp, pipe)
	c.draw.SetBindGroup(rp, 0, bg0)
	c.draw.SetBindGroup(rp, 1, bg1)
	c.draw.SetVertexBuffer(rp, 0, instBuf, 0, glyphStride)
	c.draw.Draw(rp, 6, 1, 0, 0)
	c.draw.EndRenderPass(rp)
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: dstTex},
		webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 8}},
		webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1})
	cb := c.draw.Finish(enc)
	c.draw.ReleaseCommandEncoder(enc)
	c.draw.Submit(cb)
	c.draw.ReleaseCommandBuffer(cb)

	c.draw.MapRead(readBuf, 0, 8*256, func(data []byte, err error) {
		if err != nil {
			t.Fatalf("MapRead R8 atlas copy failed: %v", err)
		}
		for y := range 8 {
			for x := range 8 {
				got := data[y*256+x]
				var want uint8
				if x >= 3 && x < 7 && y >= 2 && y < 6 {
					want = srcPixels[(1+y-2)*8+(2+x-3)]
				}
				if got != want {
					t.Fatalf("dst(%d,%d) = %d, want %d", x, y, got, want)
				}
			}
		}
	})

	// Binding a viewport uniform smaller than 16 bytes (Size: 8) must be rejected at Draw
	// on an isolated device so the healthy cleanup above stays clean.
	t.Run("reject_short_viewport_uniform", func(t *testing.T) {
		rawDev, err := d3d11native.Open()
		if err != nil {
			t.Fatalf("d3d11native.Open failed: %v", err)
		}
		defer rawDev.Close()
		c2, err := newContext(rawDev, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatalf("newContext(d3d11) failed: %v", err)
		}
		defer c2.Close()

		sm2 := c2.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "atlas_short_vp", Code: shaderSource})
		defer c2.draw.ReleaseShaderModule(sm2)
		b0 := c2.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
			},
		})
		defer c2.draw.ReleaseBindGroupLayout(b0)
		b1 := c2.draw.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
			},
		})
		defer c2.draw.ReleaseBindGroupLayout(b1)
		pl2 := c2.draw.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{b0, b1},
		})
		defer c2.draw.ReleasePipelineLayout(pl2)
		p2 := c2.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Label: "atlas_short_vp", Layout: pl2, Module: sm2,
			VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
			ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
			SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
			Attributes: []webgpu.VertexAttribute{
				{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
			},
		})
		defer c2.draw.ReleaseRenderPipeline(p2)
		sTex := c2.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		defer c2.draw.ReleaseTexture(sTex)
		sView := c2.draw.CreateTextureView(sTex)
		defer c2.draw.ReleaseTextureView(sView)
		dTex := c2.draw.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatR8Unorm,
		})
		defer c2.draw.ReleaseTexture(dTex)
		dView := c2.draw.CreateTextureView(dTex)
		defer c2.draw.ReleaseTextureView(dView)
		vp2 := c2.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		defer c2.draw.ReleaseBuffer(vp2)
		samp2 := c2.draw.CreateSampler(webgpu.SamplerDescriptor{})
		defer c2.draw.ReleaseSampler(samp2)
		shortBG0 := c2.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: b0, EntryCount: 2,
			Entries: [4]webgpu.BindGroupEntry{
				{Binding: 0, Buffer: vp2, Offset: 0, Size: 8},
				{Binding: 1, Sampler: samp2},
			},
		})
		defer c2.draw.ReleaseBindGroup(shortBG0)
		bg12 := c2.draw.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: b1, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: sView}},
		})
		defer c2.draw.ReleaseBindGroup(bg12)
		vb2 := c2.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: glyphStride})
		defer c2.draw.ReleaseBuffer(vb2)
		enc2 := c2.draw.CreateCommandEncoder()
		rp2 := c2.draw.BeginRenderPass(enc2, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: dView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		c2.draw.SetPipeline(rp2, p2)
		c2.draw.SetBindGroup(rp2, 0, shortBG0)
		c2.draw.SetBindGroup(rp2, 1, bg12)
		c2.draw.SetVertexBuffer(rp2, 0, vb2, 0, glyphStride)
		c2.draw.Draw(rp2, 6, 1, 0, 0)
		c2.draw.EndRenderPass(rp2)
		c2.draw.ReleaseCommandEncoder(enc2)
		if err := c2.DeviceError(); err == nil {
			t.Fatal("expected DeviceError when viewport uniform binding size (8) < required 16")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
			t.Fatalf("short uniform stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
		}
	})
}

func TestD3D11MultipleOffscreenCommitsAndSceneContentErrorRecovery(t *testing.T) {
	c := newD3D11TestContext(t)
	var sc scene.Scene
	for frame := range 10 {
		sc.Reset(64, 64, scene.Color{R: float32(frame) / 10, G: 0.2, B: 0.4, A: 1})
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: float32(frame * 3), Y: 8, W: 20, H: 20},
			Fill:   scene.Color{R: 1, G: 1, B: 1, A: 0.9},
			Radii:  [4]float32{5, 5, 5, 5},
		})
		img, err := c.RenderImage(&sc, nil)
		if err != nil {
			t.Fatalf("frame %d RenderImage: %v", frame, err)
		}
		if got := img.RGBAAt(0, 0); got.A != 255 {
			t.Fatalf("frame %d background alpha = %d, want 255", frame, got.A)
		}
	}

	validTile := makeD3D11CheckerRGBA(8, 8, color.RGBA{240, 60, 40, 255}, color.RGBA{30, 120, 240, 255})
	var bad scene.Scene
	bad.Reset(32, 32, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
	bad.AddImage(scene.Image{Bounds: scene.Rect{X: 0, Y: 0, W: 8, H: 8}, Src: validTile, Key: 7001, Version: 1, Opacity: 1})
	bad.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 0, W: 8, H: 8}, Src: nil, Key: 7002, Version: 1, Opacity: 1})
	if _, err := c.RenderImage(&bad, nil); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("RenderImage(bad) err = %v, want ErrSceneContent", err)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatalf("Context faulted after ErrSceneContent flush: %v", err)
	}
	var good scene.Scene
	good.Reset(16, 16, scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1})
	good.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 12, H: 12}, Fill: scene.Color{R: 1, G: 0.5, B: 0.25, A: 1}})
	img, err := c.RenderImage(&good, nil)
	if err != nil {
		t.Fatalf("recovery RenderImage failed: %v", err)
	}
	if got := img.RGBAAt(8, 8); got.R < 250 || got.G < 120 || got.A != 255 {
		t.Fatalf("recovery pixel = %+v, want ~(255,128,64,255)", got)
	}
}

func TestD3D11CreateRenderPipelineWriteMaskAndSampleCompat(t *testing.T) {
	attrs := []webgpu.VertexAttribute{
		{Offset: 0, ShaderLocation: 0}, {Offset: 16, ShaderLocation: 1}, {Offset: 32, ShaderLocation: 2},
	}

	t.Run("reject_invalid_writemask_via_public_api", func(t *testing.T) {
		rawDev, err := d3d11native.Open()
		if err != nil {
			t.Fatalf("d3d11native.Open failed: %v", err)
		}
		defer rawDev.Close()
		var dev webgpu.RenderDevice = rawDev
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "wm", Code: shaderSource})
		defer dev.ReleaseShaderModule(sm)
		b0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform}},
		})
		defer dev.ReleaseBindGroupLayout(b0)
		b1 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat}},
		})
		defer dev.ReleaseBindGroupLayout(b1)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{b0, b1},
		})
		defer dev.ReleasePipelineLayout(pl)

		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Label: "bad_wm", Layout: pl, Module: sm, VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
			ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
			SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll | 0x10,
			Attributes: attrs,
		})
		if pipe != 0 {
			dev.ReleaseRenderPipeline(pipe)
			t.Fatal("CreateRenderPipeline accepted WriteMask | 0x10")
		}
		ferr := dev.Fault()
		if ferr == nil {
			t.Fatal("expected Fault() after invalid WriteMask")
		}
		if st, ok := webgpu.StageOf(ferr); !ok || st != webgpu.StageDevice {
			t.Fatalf("WriteMask fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, ferr)
		}
	})

	t.Run("accept_float_texture_for_unfilterable_slot_via_public_api", func(t *testing.T) {
		var dev webgpu.RenderDevice = openD3D11TestDevice(t)
		sm := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "compat", Code: shaderSource})
		defer dev.ReleaseShaderModule(sm)
		b0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 2,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
				{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}, // unused by fs_atlas
			},
		})
		defer dev.ReleaseBindGroupLayout(b0)
		b1 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}},
		})
		defer dev.ReleaseBindGroupLayout(b1)
		pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 2, BindGroupLayouts: [2]webgpu.BindGroupLayout{b0, b1},
		})
		defer dev.ReleasePipelineLayout(pl)

		pipe := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Label: "atlas_float_compat", Layout: pl, Module: sm, VertexEntry: "vs_glyph", FragmentEntry: "fs_atlas",
			ArrayStride: glyphStride, Format: webgpu.TextureFormatR8Unorm,
			SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
			Attributes: attrs,
		})
		if pipe == 0 {
			t.Fatalf("CreateRenderPipeline rejected TextureSampleFloat for UnfilterableFloat slot: %v", dev.Fault())
		}
		defer dev.ReleaseRenderPipeline(pipe)
	})
}
