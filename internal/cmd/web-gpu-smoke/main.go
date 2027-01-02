//go:build js && wasm

// Command web-gpu-smoke exercises internal/gpu/browser end to end inside a
// browser Module Worker with OffscreenCanvas across all 6 main pipelines plus
// atlasCopy, ReadbackQueue wakeup/polling, steady-state 1 flush/frame surface
// rendering, validation error scope checking, and clean teardown.
//
// It intentionally does not import syscall/js; coordination with the host
// Worker uses fixed CanvasID=1 and stdout markers.
package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/browser"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/sha256"
	"github.com/linuxsong/ambi/internal/swrender"
)

const (
	smokeCanvasID = 1
	smokeWidth    = 256
	smokeHeight   = 256
)

type smokeRaster struct {
	small         *image.Alpha
	bigOld        *image.Alpha
	bigNew        *image.Alpha
	bigGlyphCalls map[uint32]int
}

func newSmokeRaster() *smokeRaster {
	small := image.NewAlpha(image.Rect(0, 0, 48, 48))
	for i := range small.Pix {
		small.Pix[i] = 255
	}
	bigOld := image.NewAlpha(image.Rect(0, 0, 1024, 1024))
	for i := range bigOld.Pix {
		bigOld.Pix[i] = 200
	}
	bigNew := image.NewAlpha(image.Rect(0, 0, 1024, 1024))
	for i := range bigNew.Pix {
		bigNew.Pix[i] = 80
	}
	return &smokeRaster{small: small, bigOld: bigOld, bigNew: bigNew, bigGlyphCalls: make(map[uint32]int)}
}

func (r *smokeRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	if k.Face == 2 {
		r.bigGlyphCalls[k.Glyph]++
		if k.Glyph == 10 {
			return r.bigNew, 0, -1024, true
		}
		return r.bigOld, 0, -1024, true
	}
	return r.small, 0, -48, true
}

func solidRGBAImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func buildSixPipelineScene(raster *smokeRaster, greenImg *image.RGBA) *scene.Scene {
	var sc scene.Scene
	sc.Reset(smokeWidth, smokeHeight, scene.Color{R: 0, G: 0, B: 0, A: 1})

	// 1. Quad (solid red)
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 10, Y: 10, W: 48, H: 48},
		Fill:   scene.Color{R: 1, G: 0, B: 0, A: 1},
	})
	// 2. Shadow (blurred white box)
	sc.AddShadow(scene.Shadow{
		Bounds: scene.Rect{X: 80, Y: 20, W: 40, H: 40},
		Blur:   12,
		Color:  scene.Color{R: 1, G: 1, B: 1, A: 1},
	})
	// 3. Image (solid green)
	sc.AddImage(scene.Image{
		Bounds:  scene.Rect{X: 140, Y: 10, W: 48, H: 48},
		Src:     greenImg,
		Key:     101,
		Opacity: 1,
	})
	// 4. GradMask (solid blue)
	sc.AddGradMask(scene.GradMask{
		X:       10,
		Y:       80,
		Src:     raster.small,
		Key:     202,
		Opacity: 1,
		C0:      scene.Color{R: 0, G: 0, B: 1, A: 1},
		C1:      scene.Color{R: 0, G: 0, B: 1, A: 1},
	})
	// 5. Glyph (solid yellow)
	sc.AddGlyph(scene.Glyph{
		Key:   scene.GlyphKey{Face: 1, Glyph: 1, Size: 48},
		X:     80,
		Y:     128,
		Color: scene.Color{R: 1, G: 1, B: 0, A: 1},
	})
	// 6. Layer (solid magenta quad inside compositing layer)
	sc.PushLayer(scene.Layer{
		Bounds:  scene.Rect{X: 140, Y: 80, W: 48, H: 48},
		Opacity: 1,
		Scale:   1,
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 140, Y: 80, W: 48, H: 48},
		Fill:   scene.Color{R: 1, G: 0, B: 1, A: 1},
	})
	sc.PopLayer()
	return &sc
}

func buildBigGlyphScene(glyphIDs ...uint32) *scene.Scene {
	var sc scene.Scene
	sc.Reset(smokeWidth, smokeHeight, scene.Color{R: 0, G: 0, B: 0, A: 1})
	for i, id := range glyphIDs {
		x := float32(0)
		if i > 0 {
			// Place subsequent glyphs offscreen so the readback pixel check
			// observes only glyphIDs[0] copied through atlasCopy.
			x = smokeWidth + 64
		}
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 2, Glyph: id, Size: 1024},
			X:     x,
			Y:     1024,
			Color: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
	}
	return &sc
}

func buildQuadClipScene() *scene.Scene {
	var sc scene.Scene
	sc.Reset(smokeWidth, smokeHeight, scene.Color{R: 0, G: 0, B: 0, A: 1})

	// Top-left quadrant: red quad clipped to a smaller 48x48 box (verifies top-left origin + scissor).
	sc.PushClip(scene.Rect{X: 16, Y: 16, W: 48, H: 48})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 8, Y: 8, W: 100, H: 100},
		Fill:   scene.Color{R: 1, G: 0, B: 0, A: 1},
	})
	sc.PopClip()

	// Top-right quadrant: green quad under inset clip (insets > 0 elliptical inner contour).
	sc.PushInsetClip(scene.Rect{X: 144, Y: 16, W: 96, H: 96}, scene.UniformRadii(24), [4]float32{6, 6, 6, 6})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 144, Y: 16, W: 96, H: 96},
		Fill:   scene.Color{R: 0, G: 1, B: 0, A: 1},
	})
	sc.PopClip()

	// Bottom-left quadrant: blue quad (verifies R/B channel order and Y orientation).
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 16, Y: 144, W: 96, H: 96},
		Fill:   scene.Color{R: 0, G: 0, B: 1, A: 1},
	})

	// Bottom-right quadrant: yellow quad under rounded clip (verifies RGBA32F mask_tex + gl_FragCoord Y-flip).
	sc.PushRoundedClip(scene.Rect{X: 144, Y: 144, W: 96, H: 96}, scene.UniformRadii(24))
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 144, Y: 144, W: 96, H: 96},
		Fill:   scene.Color{R: 1, G: 1, B: 0, A: 1},
	})
	sc.PopClip()
	return &sc
}

// buildHDRPrecisionScene renders 4 solid quadrants in Extended sRGB for
// end-to-end verification of WebGPU rgba16float + colorSpace:"srgb-linear" +
// toneMapping:"extended":
//   - Top-left:     sRGB 0.5 mid-gray -> linear 0.214041 -> sRGB [128,128,128]
//   - Top-right:    sRGB pure red (1,0,0) -> sRGB [255,0,0], P3 [234,51,35]
//   - Bottom-left:  Display P3 pure red in Extended sRGB -> linear (1.22494,-0.04206,-0.01964) -> P3 [255,0,0]
//   - Bottom-right: HDR >1.0 in Extended sRGB -> linear (2.0,0.5,0.25) -> sRGB [255,188,137]
func buildHDRPrecisionScene() *scene.Scene {
	var sc scene.Scene
	sc.Reset(smokeWidth, smokeHeight, scene.Color{R: 0, G: 0, B: 0, A: 1})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 0, Y: 0, W: 128, H: 128},
		Fill:   scene.Color{R: 0.5, G: 0.5, B: 0.5, A: 1},
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 128, Y: 0, W: 128, H: 128},
		Fill:   scene.Color{R: 1.0, G: 0.0, B: 0.0, A: 1},
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 0, Y: 128, W: 128, H: 128},
		Fill:   scene.Color{R: 1.0931003, G: -0.2268409, B: -0.1500797, A: 1},
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 128, Y: 128, W: 128, H: 128},
		Fill:   scene.Color{R: 1.3532561, G: 0.7353569, B: 0.5370987, A: 1},
	})
	return &sc
}

func dumpFrameRGBA(name string, img *image.RGBA) {
	if os.Getenv("AMBI_SMOKE_DUMP_PIXELS") != "1" || img == nil {
		return
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	tight := make([]byte, w*h*4)
	for y := range h {
		copy(tight[y*w*4:(y+1)*w*4], img.Pix[y*img.Stride:y*img.Stride+w*4])
	}
	sum := sha256.Sum256(tight)
	fmt.Printf("AMBI_FRAME_DUMP %s %d %d %s %s\n", name, w, h, hex.EncodeToString(sum[:]), base64.StdEncoding.EncodeToString(tight))
}

func nearColor(got, want color.RGBA, tol int) bool {
	diff := func(a, b uint8) int {
		d := int(a) - int(b)
		if d < 0 {
			return -d
		}
		return d
	}
	return diff(got.R, want.R) <= tol &&
		diff(got.G, want.G) <= tol &&
		diff(got.B, want.B) <= tol &&
		diff(got.A, want.A) <= tol
}

func waitReadback(ctx context.Context, gpuCtx *gpu.Context, done *bool) error {
	wakeup := gpuCtx.ReadbackWakeup()
	if wakeup == nil {
		return errors.New("readback wakeup returned nil")
	}
	for !*done {
		if gpuCtx.PollReadbacks() > 0 && *done {
			return nil
		}
		select {
		case <-wakeup:
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for readback: %w", ctx.Err())
		}
	}
	return nil
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dev, err := browser.Open(ctx)
	if err != nil {
		return fmt.Errorf("browser.Open: %w", err)
	}
	fmt.Printf("SMOKE_STEP open epoch=%d inflight=%d sync=%v\n", dev.Epoch(), dev.MaxInFlight(), dev.SupportsSyncMapRead())

	if err := dev.PushErrorScope("validation"); err != nil {
		dev.Close()
		return fmt.Errorf("PushErrorScope: %w", err)
	}

	gpuCtx, err := gpu.NewContext(dev)
	if err != nil {
		dev.Close()
		return fmt.Errorf("gpu.NewContext: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			gpuCtx.Close()
		}
	}()

	raster := newSmokeRaster()
	greenImg := solidRGBAImage(8, 8, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	sixScene := buildSixPipelineScene(raster, greenImg)

	// Confirm synchronous RenderImage fast-fails cleanly without touching encoder.
	flushesBefore := dev.FlushCount()
	if _, err := gpuCtx.RenderImage(sixScene, raster); err == nil {
		return errors.New("expected RenderImage fast failure on browser backend")
	}
	if dev.FlushCount() != flushesBefore {
		return fmt.Errorf("RenderImage flushed %d -> %d despite !SupportsSyncMapRead", flushesBefore, dev.FlushCount())
	}

	// Read back the 6-pipeline scene via ReadbackQueue + Context.ReadbackWakeup.
	q, err := gpuCtx.NewReadbackQueue(gpu.ReadbackOptions{Capacity: 2})
	if err != nil {
		return fmt.Errorf("new readback queue: %w", err)
	}
	var rb1 gpu.ReadbackResult
	rb1Done := false
	if _, err := q.Enqueue(sixScene, raster, 1, func(res gpu.ReadbackResult) {
		rb1 = res
		rb1Done = true
	}); err != nil {
		return fmt.Errorf("enqueue sixScene: %w", err)
	}
	if err := waitReadback(ctx, gpuCtx, &rb1Done); err != nil {
		return fmt.Errorf("waitReadback sixScene: %w", err)
	}
	if rb1.Outcome != gpu.ReadbackCompleted || rb1.Image == nil {
		return fmt.Errorf("sixScene readback failed: outcome=%s err=%w", rb1.Outcome, rb1.Err)
	}

	checks := []struct {
		name string
		x, y int
		want color.RGBA
	}{
		{"quad", 34, 34, color.RGBA{R: 255, G: 0, B: 0, A: 255}},
		{"image", 164, 34, color.RGBA{R: 0, G: 255, B: 0, A: 255}},
		{"gradMask", 34, 104, color.RGBA{R: 0, G: 0, B: 255, A: 255}},
		{"glyph", 104, 104, color.RGBA{R: 255, G: 255, B: 0, A: 255}},
		{"layer", 164, 104, color.RGBA{R: 255, G: 0, B: 255, A: 255}},
		{"bg", 230, 230, color.RGBA{R: 0, G: 0, B: 0, A: 255}},
	}
	for _, tc := range checks {
		got := rb1.Image.RGBAAt(tc.x, tc.y)
		if !nearColor(got, tc.want, 2) {
			return fmt.Errorf("pixel %s (%d,%d) = %+v, want %+v (+/-2)", tc.name, tc.x, tc.y, got, tc.want)
		}
	}
	shadowPx := rb1.Image.RGBAAt(100, 40)
	if shadowPx.R < 100 || shadowPx.G < 100 || shadowPx.B < 100 || shadowPx.A < 253 {
		return fmt.Errorf("pixel shadow (100,40) = %+v, want bright grey/white", shadowPx)
	}
	fmt.Println("SMOKE_STEP readback_6_pipelines PASS")
	dumpFrameRGBA("six_gpu", rb1.Image)
	if os.Getenv("AMBI_SMOKE_DUMP_PIXELS") == "1" {
		sw := swrender.New()
		swImg, err := sw.RenderImage(sixScene, raster)
		if err != nil {
			return fmt.Errorf("swrender sixScene: %w", err)
		}
		dumpFrameRGBA("six_sw", swImg)
	}

	// Read back quadrant + PushClip + PushRoundedClip scene for Y-flip, scissor, and mask_tex verification.
	quadClipScene := buildQuadClipScene()
	var rbClip gpu.ReadbackResult
	rbClipDone := false
	if _, err := q.Enqueue(quadClipScene, raster, 10, func(res gpu.ReadbackResult) {
		rbClip = res
		rbClipDone = true
	}); err != nil {
		return fmt.Errorf("enqueue quadClipScene: %w", err)
	}
	if err := waitReadback(ctx, gpuCtx, &rbClipDone); err != nil {
		return fmt.Errorf("waitReadback quadClipScene: %w", err)
	}
	if rbClip.Outcome != gpu.ReadbackCompleted || rbClip.Image == nil {
		return fmt.Errorf("quadClipScene readback failed: outcome=%s err=%w", rbClip.Outcome, rbClip.Err)
	}
	clipChecks := []struct {
		name string
		x, y int
		want color.RGBA
	}{
		{"tl_red_inside_clip", 40, 40, color.RGBA{R: 255, G: 0, B: 0, A: 255}},
		{"tl_red_outside_clip", 80, 80, color.RGBA{R: 0, G: 0, B: 0, A: 255}},
		{"tr_green", 192, 64, color.RGBA{R: 0, G: 255, B: 0, A: 255}},
		{"tr_inset_corner_cut", 146, 18, color.RGBA{R: 0, G: 0, B: 0, A: 255}},
		{"bl_blue", 64, 192, color.RGBA{R: 0, G: 0, B: 255, A: 255}},
		{"br_yellow_center", 192, 192, color.RGBA{R: 255, G: 255, B: 0, A: 255}},
		{"br_rounded_corner_cut", 146, 146, color.RGBA{R: 0, G: 0, B: 0, A: 255}},
	}
	for _, tc := range clipChecks {
		got := rbClip.Image.RGBAAt(tc.x, tc.y)
		if !nearColor(got, tc.want, 2) {
			return fmt.Errorf("quadClip pixel %s (%d,%d) = %+v, want %+v (+/-2)", tc.name, tc.x, tc.y, got, tc.want)
		}
	}
	fmt.Println("SMOKE_STEP readback_quad_clip PASS")
	dumpFrameRGBA("quad_clip_gpu", rbClip.Image)
	if os.Getenv("AMBI_SMOKE_DUMP_PIXELS") == "1" {
		sw := swrender.New()
		swImg, err := sw.RenderImage(quadClipScene, raster)
		if err != nil {
			return fmt.Errorf("swrender quadClipScene: %w", err)
		}
		dumpFrameRGBA("quad_clip_sw", swImg)
	}

	// Fill 4096x4096 atlas with 9 x 1024x1024 glyphs (3x3 of 1025 cells), then
	// draw 1 old + 1 new glyph to force AtlasEvictions >= 1 via atlasCopy and
	// verify the copied old glyph coverage (200) without re-rasterizing it.
	fillScene := buildBigGlyphScene(1, 2, 3, 4, 5, 6, 7, 8, 9)
	evictScene := buildBigGlyphScene(1, 10)
	var rb2, rb3 gpu.ReadbackResult
	rb2Done, rb3Done := false, false
	if _, err := q.Enqueue(fillScene, raster, 2, func(res gpu.ReadbackResult) {
		rb2 = res
		rb2Done = true
	}); err != nil {
		return fmt.Errorf("enqueue fillScene: %w", err)
	}
	if err := waitReadback(ctx, gpuCtx, &rb2Done); err != nil {
		return fmt.Errorf("waitReadback fillScene: %w", err)
	}
	if rb2.Outcome != gpu.ReadbackCompleted {
		return fmt.Errorf("fillScene outcome=%s err=%w", rb2.Outcome, rb2.Err)
	}
	if _, err := q.Enqueue(evictScene, raster, 3, func(res gpu.ReadbackResult) {
		rb3 = res
		rb3Done = true
	}); err != nil {
		return fmt.Errorf("enqueue evictScene: %w", err)
	}
	if err := waitReadback(ctx, gpuCtx, &rb3Done); err != nil {
		return fmt.Errorf("waitReadback evictScene: %w", err)
	}
	if rb3.Outcome != gpu.ReadbackCompleted || rb3.Image == nil {
		return fmt.Errorf("evictScene outcome=%s err=%w", rb3.Outcome, rb3.Err)
	}
	evictions := gpuCtx.Stats().AtlasEvictions
	if evictions < 1 {
		return fmt.Errorf("atlas evictions = %d, want >= 1", evictions)
	}
	if raster.bigGlyphCalls[1] != 1 {
		return fmt.Errorf("old glyph 1 re-rasterized across eviction: calls=%d, want 1", raster.bigGlyphCalls[1])
	}
	copiedPx := rb3.Image.RGBAAt(128, 128)
	wantCopied := color.RGBA{R: 200, G: 200, B: 200, A: 255}
	if !nearColor(copiedPx, wantCopied, 2) {
		return fmt.Errorf("copied old glyph pixel (128,128) = %+v, want %+v (+/-2)", copiedPx, wantCopied)
	}
	fmt.Printf("SMOKE_STEP atlas_copy evictions=%d copied_px=%d old_glyph_calls=%d new_glyph_calls=%d PASS\n",
		evictions, copiedPx.R, raster.bigGlyphCalls[1], raster.bigGlyphCalls[10])
	dumpFrameRGBA("atlas_gpu", rb3.Image)
	if os.Getenv("AMBI_SMOKE_DUMP_PIXELS") == "1" {
		sw := swrender.New()
		swImg, err := sw.RenderImage(evictScene, raster)
		if err != nil {
			return fmt.Errorf("swrender evictScene: %w", err)
		}
		dumpFrameRGBA("atlas_sw", swImg)
	}
	q.Close()

	// Steady-state Surface.Render loop must issue strictly 1 flush/frame.
	surf, err := gpuCtx.NewSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: smokeCanvasID})
	if err != nil {
		return fmt.Errorf("NewSurface: %w", err)
	}
	if err := surf.Configure(smokeWidth, smokeHeight); err != nil {
		return fmt.Errorf("surf.Configure: %w", err)
	}
	for range 3 {
		if err := surf.Render(sixScene, raster); err != nil {
			return fmt.Errorf("warmup surf.Render: %w", err)
		}
	}
	const steadyFrames = 6
	startFlushes := dev.FlushCount()
	for range steadyFrames {
		if err := surf.Render(sixScene, raster); err != nil {
			return fmt.Errorf("steady surf.Render: %w", err)
		}
	}
	deltaFlushes := dev.FlushCount() - startFlushes
	if deltaFlushes != steadyFrames {
		return fmt.Errorf("steady-state flushes = %d for %d frames, want 1/frame", deltaFlushes, steadyFrames)
	}
	fmt.Printf("SMOKE_STEP steady_surface frames=%d flushes=%d PASS\n", steadyFrames, deltaFlushes)

	// Stage 4D-web HDR surface capability & precision check (default non-destructive
	// rejection, or full rgba16float + srgb-linear + toneMapping:"extended" path
	// when AMBI_SMOKE_HDR_MODE=1).
	origFmt := surf.Format()
	origCS := surf.ColorSpace()
	hdrMode := os.Getenv("AMBI_SMOKE_HDR_MODE") == "1"
	hdrErr := surf.ConfigureColor(webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	if !hdrMode {
		if !errors.Is(hdrErr, gpu.ErrUnsupportedSurfaceColor) {
			return fmt.Errorf("default HDR ConfigureColor err = %w, want ErrUnsupportedSurfaceColor", hdrErr)
		}
		if dev.Fault() != nil || dev.DeviceLost() {
			return fmt.Errorf("default HDR rejection poisoned device (lost=%v): %w", dev.DeviceLost(), dev.Fault())
		}
		if surf.Format() != origFmt || surf.ColorSpace() != origCS {
			return fmt.Errorf("default HDR rejection mutated surface: fmt=%v cs=%v", surf.Format(), surf.ColorSpace())
		}
		fmt.Println("SMOKE_STEP hdr_default_rejected PASS")
	} else {
		if hdrErr != nil {
			return fmt.Errorf("HDR ConfigureColor(RGBA16Float, ExtendedLinearSRGB) failed: %w", hdrErr)
		}
		if surf.Format() != webgpu.TextureFormatRGBA16Float || surf.ColorSpace() != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
			return fmt.Errorf("HDR surface state mismatch: fmt=%v cs=%v", surf.Format(), surf.ColorSpace())
		}
		if err := surf.Render(buildHDRPrecisionScene(), raster); err != nil {
			return fmt.Errorf("HDR surf.Render failed: %w", err)
		}
		// Sample the presented WebGPU OffscreenCanvas synchronously before WaitIdle
		// yields the task (WebGPU clears the swapchain texture at task end).
		fmt.Println("SMOKE_STEP hdr_frame_ready")
		dev.WaitIdle()
		if err := surf.ConfigureColor(origFmt, webgpu.SurfaceColorSpaceSRGB); err != nil {
			return fmt.Errorf("HDR->SDR fallback ConfigureColor failed: %w", err)
		}
		if surf.Format() != origFmt || surf.ColorSpace() != webgpu.SurfaceColorSpaceSRGB {
			return fmt.Errorf("HDR->SDR state mismatch: fmt=%v cs=%v", surf.Format(), surf.ColorSpace())
		}
		if err := surf.Render(quadClipScene, raster); err != nil {
			return fmt.Errorf("HDR->SDR quadClip surf.Render failed: %w", err)
		}
		dev.WaitIdle()
		fmt.Println("SMOKE_STEP hdr_fallback_srgb_ready")
	}

	// Render final asymmetric 4-quadrant + PushClip frame to default canvas for screenshot verification.
	if err := surf.Render(quadClipScene, raster); err != nil {
		return fmt.Errorf("final quadClip surf.Render: %w", err)
	}
	dev.WaitIdle()
	fmt.Println("SMOKE_STEP default_surface_quad_clip PASS")

	if err := dev.PopErrorScope(ctx); err != nil {
		return fmt.Errorf("PopErrorScope validation error: %w", err)
	}
	if err := dev.Fault(); err != nil {
		return fmt.Errorf("device fault: %w", err)
	}
	fmt.Println("SMOKE_STEP validation_scope errors=0 PASS")

	surf.Close()
	gpuCtx.Close()
	closed = true
	if live := dev.LiveJSFuncs(); live != 0 {
		return fmt.Errorf("LiveJSFuncs after Close = %d, want 0", live)
	}
	fmt.Println("SMOKE_OK live_js_funcs=0")
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Printf("SMOKE_FAIL %v\n", err)
		os.Exit(1)
	}
}
