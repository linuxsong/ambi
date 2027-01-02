//go:build js && wasm

// Command web-image-smoke verifies browser-native image decoding, direct GPU
// upload, color conversion, cancellation, and teardown in a Module Worker.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/browser"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/imagepolicy"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/swrender"
)

const smokeCanvasID = 1

type smokeRunner struct {
	ctx     context.Context
	dev     *browser.Device
	gpuCtx  *gpu.Context
	queue   *gpu.ReadbackQueue
	nextKey uint64
	nextSeq uint64
}

func (r *smokeRunner) enqueue(sc *scene.Scene) (gpu.ReadbackResult, error) {
	r.nextSeq++
	var result gpu.ReadbackResult
	done := false
	if _, err := r.queue.Enqueue(sc, nil, r.nextSeq, func(res gpu.ReadbackResult) {
		result = res
		done = true
	}); err != nil {
		return result, err
	}
	wakeup := r.gpuCtx.ReadbackWakeup()
	for !done {
		r.gpuCtx.PollReadbacks()
		if done {
			break
		}
		select {
		case <-wakeup:
		case <-r.ctx.Done():
			return result, r.ctx.Err()
		}
	}
	if result.Outcome != gpu.ReadbackCompleted || result.Image == nil {
		return result, fmt.Errorf("readback outcome=%s err=%w", result.Outcome, result.Err)
	}
	return result, nil
}

func (r *smokeRunner) preupload(data []byte, opts browser.ExternalDecodeOptions, cs scene.ColorSpace) (webgpu.ExternalBitmapInfo, error) {
	r.nextKey++
	bitmap, err := r.dev.DecodeExternalBitmap(r.ctx, data, opts)
	if err != nil {
		return webgpu.ExternalBitmapInfo{}, fmt.Errorf("decode: %w", err)
	}
	defer r.dev.ReleaseExternalBitmap(bitmap.Bitmap)
	if err := r.gpuCtx.PreuploadExternalImage(r.nextKey, 1, bitmap, cs); err != nil {
		return webgpu.ExternalBitmapInfo{}, fmt.Errorf("preupload: %w", err)
	}
	return bitmap, nil
}

func (r *smokeRunner) renderEncoded(data []byte, opts browser.ExternalDecodeOptions, cs scene.ColorSpace) (*image.RGBA, webgpu.ExternalBitmapInfo, error) {
	bitmap, err := r.preupload(data, opts, cs)
	if err != nil {
		return nil, bitmap, err
	}
	var sc scene.Scene
	sc.Reset(int(bitmap.Width)*8, int(bitmap.Height)*8, scene.Color{})
	sc.AddImage(scene.Image{
		Bounds:     scene.Rect{W: float32(bitmap.Width * 8), H: float32(bitmap.Height * 8)},
		Key:        r.nextKey,
		Version:    1,
		Opacity:    1,
		Filter:     scene.FilterNearest,
		ColorSpace: cs,
	})
	result, err := r.enqueue(&sc)
	return result.Image, bitmap, err
}

func assertBlueRedPair(img *image.RGBA, vertical, reverse bool) error {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	first, second := image.Pt(w/4, h/2), image.Pt(3*w/4, h/2)
	if vertical {
		first, second = image.Pt(w/2, h/4), image.Pt(w/2, 3*h/4)
	}
	a, b := img.RGBAAt(first.X, first.Y), img.RGBAAt(second.X, second.Y)
	if reverse {
		a, b = b, a
	}
	if a.R < 200 || a.B > 70 || a.A != 255 {
		return fmt.Errorf("first pixel at %v = %+v, want red", first, a)
	}
	if b.B < 200 || b.R > 70 || b.A != 255 {
		return fmt.Errorf("second pixel at %v = %+v, want blue", second, b)
	}
	return nil
}

// jpegQuadrants lists the expected top-left, top-right, bottom-left and
// bottom-right colors of the quadrant JPEG fixture (source layout: red, green /
// blue, yellow) after each EXIF orientation 1..8 is applied. All eight
// arrangements differ, so mirrored/rotated pairs such as {1,4}, {2,3}, {5,6}
// and {7,8} cannot be confused.
var jpegQuadrants = [9][4]color.RGBA{
	1: {quadRed, quadGreen, quadBlue, quadYellow},
	2: {quadGreen, quadRed, quadYellow, quadBlue},
	3: {quadYellow, quadBlue, quadGreen, quadRed},
	4: {quadBlue, quadYellow, quadRed, quadGreen},
	5: {quadRed, quadBlue, quadGreen, quadYellow},
	6: {quadBlue, quadRed, quadYellow, quadGreen},
	7: {quadYellow, quadGreen, quadBlue, quadRed},
	8: {quadGreen, quadYellow, quadRed, quadBlue},
}

func assertQuadrants(img *image.RGBA, want [4]color.RGBA) error {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	points := [4]image.Point{{w / 4, h / 4}, {3 * w / 4, h / 4}, {w / 4, 3 * h / 4}, {3 * w / 4, 3 * h / 4}}
	names := [4]string{"top-left", "top-right", "bottom-left", "bottom-right"}
	for i, pt := range points {
		if got := img.RGBAAt(pt.X, pt.Y); !nearRGBA(got, want[i], 48) {
			return fmt.Errorf("%s quadrant at %v = %+v, want %+v", names[i], pt, got, want[i])
		}
	}
	return nil
}

func (r *smokeRunner) testJPEGs() error {
	for orientation := uint16(1); orientation <= 8; orientation++ {
		data, err := fourColorJPEG(orientation)
		if err != nil {
			return err
		}
		for _, ignore := range []bool{false, true} {
			img, bitmap, err := r.renderEncoded(data, browser.ExternalDecodeOptions{IgnoreOrientation: ignore}, scene.ColorSpaceSRGB)
			if err != nil {
				return fmt.Errorf("JPEG orientation=%d ignore=%v: %w", orientation, ignore, err)
			}
			applied := uint16(1)
			if !ignore {
				applied = orientation
			}
			wantW, wantH := uint32(64), uint32(32)
			if applied >= 5 {
				wantW, wantH = wantH, wantW
			}
			if bitmap.Width != wantW || bitmap.Height != wantH {
				return fmt.Errorf("JPEG orientation=%d ignore=%v dimensions=%dx%d, want %dx%d", orientation, ignore, bitmap.Width, bitmap.Height, wantW, wantH)
			}
			if err := assertQuadrants(img, jpegQuadrants[applied]); err != nil {
				return fmt.Errorf("JPEG orientation=%d ignore=%v: %w", orientation, ignore, err)
			}
		}
	}
	fmt.Println("SMOKE_STEP group_1_jpeg_orientations cases=16 PASS")
	return nil
}

func (r *smokeRunner) testPNGEXIF() error {
	data, err := orientationPNG()
	if err != nil {
		return err
	}
	img, bitmap, err := r.renderEncoded(data, browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB)
	if err != nil {
		return err
	}
	if bitmap.Width != 2 || bitmap.Height != 1 {
		return fmt.Errorf("PNG eXIf dimensions=%dx%d, want 2x1", bitmap.Width, bitmap.Height)
	}
	if err := assertBlueRedPair(img, false, false); err != nil {
		return err
	}
	fmt.Println("SMOKE_STEP group_2_png_exif orientation=6 PASS")
	return nil
}

func (r *smokeRunner) testWebP() error {
	if _, _, err := r.renderEncoded(simpleWebP(), browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB); err != nil {
		return fmt.Errorf("simple WebP control: %w", err)
	}
	if _, _, err := r.renderEncoded(staticWebP(0, false), browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB); err != nil {
		return fmt.Errorf("VP8X WebP control: %w", err)
	}
	data := staticWebP(6, false)
	img, bitmap, err := r.renderEncoded(data, browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB)
	if err != nil {
		return fmt.Errorf("static WebP: %w", err)
	}
	if bitmap.Width != 2 || bitmap.Height != 1 {
		return fmt.Errorf("neutralized WebP dimensions=%dx%d, want 2x1", bitmap.Width, bitmap.Height)
	}
	if got := img.RGBAAt(8, 4); got.R < 250 || got.G > 2 || got.B > 2 || got.A != 255 {
		return fmt.Errorf("static WebP pixel=%+v, want opaque red", got)
	}
	if _, err := r.dev.DecodeExternalBitmap(r.ctx, staticWebP(1, true), browser.ExternalDecodeOptions{}); !errors.Is(err, image.ErrFormat) || errors.Is(err, browser.ErrFallbackCPU) {
		return fmt.Errorf("animated WebP err=%w, want image.ErrFormat without CPU fallback", err)
	}
	fmt.Println("SMOKE_STEP group_3_webp exif_neutralized=1 animated_rejected=1 PASS")
	return nil
}

func maxFrameDiff(a, b *image.RGBA) int {
	maxDiff := 0
	for i, av := range a.Pix {
		d := int(av) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		if d > maxDiff {
			maxDiff = d
		}
	}
	return maxDiff
}

func (r *smokeRunner) testPremultipliedAlpha() error {
	data, src, err := translucentPNG()
	if err != nil {
		return err
	}
	_, err = r.preupload(data, browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB)
	if err != nil {
		return err
	}
	var sc scene.Scene
	sc.Reset(16, 16, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
	img := scene.Image{
		Bounds:  scene.Rect{X: 2, Y: 2, W: 12, H: 12},
		Key:     r.nextKey,
		Version: 1,
		Opacity: 1,
	}
	sc.AddImage(img)
	result, err := r.enqueue(&sc)
	if err != nil {
		return err
	}
	img.Src = src
	sc.Reset(16, 16, scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1})
	sc.AddImage(img)
	want, err := swrender.New().RenderImage(&sc, nil)
	if err != nil {
		return err
	}
	if diff := maxFrameDiff(result.Image, want); diff > 2 {
		return fmt.Errorf("premultiplied blend maxDiff=%d, want <=2", diff)
	}
	fmt.Println("SMOKE_STEP group_4_premultiplied_alpha max_diff<=2 PASS")
	return nil
}

func (r *smokeRunner) testGIF() error {
	data, err := offsetGIF()
	if err != nil {
		return err
	}
	img, bitmap, err := r.renderEncoded(data, browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB)
	if err != nil {
		return err
	}
	if bitmap.Width != 4 || bitmap.Height != 4 {
		return fmt.Errorf("GIF dimensions=%dx%d, want 4x4", bitmap.Width, bitmap.Height)
	}
	if got := img.RGBAAt(16, 16); got.R != 255 || got.A != 255 {
		return fmt.Errorf("GIF offset subframe center=%+v, want opaque red", got)
	}
	if got := img.RGBAAt(2, 2); got.A != 0 {
		return fmt.Errorf("GIF logical-screen corner=%+v, want transparent", got)
	}
	fmt.Println("SMOKE_STEP group_5_gif_offset_subframe PASS")
	return nil
}

func directUploadPNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 50), G: uint8(y * 50), B: uint8((x + y) * 20), A: 255})
		}
	}
	var out bytes.Buffer
	err := png.Encode(&out, img)
	return out.Bytes(), err
}

func (r *smokeRunner) waitMap(done *bool) error {
	wakeup := r.dev.Wakeup()
	for !*done {
		r.dev.PollCallbacks()
		if *done {
			return nil
		}
		select {
		case <-wakeup:
		case <-r.ctx.Done():
			return r.ctx.Err()
		}
	}
	return nil
}

func (r *smokeRunner) testSubrectangleUpload() error {
	data, err := directUploadPNG()
	if err != nil {
		return err
	}
	bitmap, err := r.dev.DecodeExternalBitmap(r.ctx, data, browser.ExternalDecodeOptions{})
	if err != nil {
		return err
	}
	defer r.dev.ReleaseExternalBitmap(bitmap.Bitmap)
	tex := r.dev.CreateTexture(webgpu.TextureDescriptor{
		Label:  "external-subrectangle",
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource | webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer r.dev.ReleaseTexture(tex)
	err = r.dev.UploadExternalBitmap(webgpu.ExternalBitmapCopy{
		Bitmap:      bitmap.Bitmap,
		Origin:      webgpu.Origin3D{X: 1, Y: 1},
		ColorSpace:  webgpu.SurfaceColorSpaceSRGB,
		Premultiply: true,
	}, tex, webgpu.Origin3D{}, webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	if err != nil {
		return err
	}
	buf := r.dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "external-subrectangle-readback",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  512,
	})
	defer r.dev.ReleaseBuffer(buf)
	enc := r.dev.CreateCommandEncoder()
	defer r.dev.ReleaseCommandEncoder(enc)
	r.dev.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 2}},
		webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1})
	cmd := r.dev.Finish(enc)
	defer r.dev.ReleaseCommandBuffer(cmd)
	r.dev.Submit(cmd)
	var mapped []byte
	var mapErr error
	done := false
	r.dev.MapRead(buf, 0, 512, func(raw []byte, err error) {
		mapped = append(mapped, raw...)
		mapErr = err
		done = true
	})
	if err := r.waitMap(&done); err != nil {
		return err
	}
	if mapErr != nil {
		return mapErr
	}
	if len(mapped) != 512 {
		return fmt.Errorf("subrectangle readback length=%d, want 512", len(mapped))
	}
	for y := range 2 {
		for x := range 2 {
			off := y*256 + x*4
			got := color.RGBA{R: mapped[off], G: mapped[off+1], B: mapped[off+2], A: mapped[off+3]}
			sx, sy := x+1, y+1
			want := color.RGBA{R: uint8(sx * 50), G: uint8(sy * 50), B: uint8((sx + sy) * 20), A: 255}
			if got != want {
				return fmt.Errorf("subrectangle pixel (%d,%d)=%+v, want %+v", x, y, got, want)
			}
		}
	}
	fmt.Println("SMOKE_STEP group_6_subrectangle_upload src_origin=1,1 PASS")
	return nil
}

func srgbToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func linearToSRGB(v float64) float64 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

func p3ToSRGB(c color.RGBA) color.RGBA {
	r := srgbToLinear(float64(c.R) / 255)
	g := srgbToLinear(float64(c.G) / 255)
	b := srgbToLinear(float64(c.B) / 255)
	channels := []float64{
		1.22494018*r - 0.22494018*g,
		-0.04205695*r + 1.04205695*g,
		-0.01963755*r - 0.07863605*g + 1.09827360*b,
	}
	out := color.RGBA{A: c.A}
	for i, v := range channels {
		v = max(0, min(1, linearToSRGB(v)))
		value := uint8(math.Round(v * 255))
		switch i {
		case 0:
			out.R = value
		case 1:
			out.G = value
		case 2:
			out.B = value
		}
	}
	return out
}

func nearRGBA(got, want color.RGBA, tolerance int) bool {
	channels := [][2]uint8{{got.R, want.R}, {got.G, want.G}, {got.B, want.B}, {got.A, want.A}}
	for _, pair := range channels {
		d := int(pair[0]) - int(pair[1])
		if d < 0 {
			d = -d
		}
		if d > tolerance {
			return false
		}
	}
	return true
}

func (r *smokeRunner) testColorSpace() error {
	source := color.RGBA{R: 128, G: 64, B: 32, A: 255}
	want := p3ToSRGB(source)
	cpuSource := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			cpuSource.SetRGBA(x, y, source)
		}
	}
	var referenceScene scene.Scene
	referenceScene.Reset(16, 16, scene.Color{})
	referenceScene.AddImage(scene.Image{
		Bounds: scene.Rect{W: 16, H: 16}, Src: cpuSource,
		Key: 9001, Version: 1, Opacity: 1, Filter: scene.FilterNearest, ColorSpace: scene.ColorSpaceDisplayP3,
	})
	reference, err := r.enqueue(&referenceScene)
	if err != nil {
		return err
	}
	if got := reference.Image.RGBAAt(8, 8); !nearRGBA(got, want, 3) {
		return fmt.Errorf("CPU Display P3 reference=%+v, want %+v", got, want)
	}
	p3Data, err := displayP3PNG()
	if err != nil {
		return err
	}
	// The host harness decodes this fixture with colorSpaceConversion
	// "default" as a positive control: the iCCP profile must really shift
	// (128,64,32), otherwise the "none" path above would pass vacuously.
	fmt.Printf("SMOKE_FIXTURE display_p3_png_base64=%s\n", base64.StdEncoding.EncodeToString(p3Data))
	img, _, err := r.renderEncoded(p3Data, browser.ExternalDecodeOptions{}, scene.ColorSpaceDisplayP3)
	if err != nil {
		return err
	}
	got := img.RGBAAt(8, 8)
	if !nearRGBA(got, want, 3) {
		return fmt.Errorf("display P3 iCCP readback=%+v, want %+v (+/-3)", got, want)
	}

	srgbData, err := solidColorPNG(source)
	if err != nil {
		return err
	}
	srgbInfo, err := r.preupload(srgbData, browser.ExternalDecodeOptions{}, scene.ColorSpaceSRGB)
	if err != nil {
		return err
	}
	srgbKey := r.nextKey
	p3Info, err := r.preupload(p3Data, browser.ExternalDecodeOptions{}, scene.ColorSpaceDisplayP3)
	if err != nil {
		return err
	}
	p3Key := r.nextKey
	surf, err := r.gpuCtx.NewSurface(platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: smokeCanvasID})
	if err != nil {
		return err
	}
	defer surf.Close()
	if err := surf.ConfigureColor(surf.Format(), webgpu.SurfaceColorSpaceDisplayP3); err != nil {
		return fmt.Errorf("configure Display P3 surface: %w", err)
	}
	if err := surf.Configure(64, 32); err != nil {
		return err
	}
	var sc scene.Scene
	sc.Reset(64, 32, scene.Color{})
	sc.AddImage(scene.Image{Bounds: scene.Rect{W: 32, H: 32}, Key: srgbKey, Version: 1, Opacity: 1, Filter: scene.FilterNearest, ColorSpace: scene.ColorSpaceSRGB})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 32, W: 32, H: 32}, Key: p3Key, Version: 1, Opacity: 1, Filter: scene.FilterNearest, ColorSpace: scene.ColorSpaceDisplayP3})
	if err := surf.Render(&sc, nil); err != nil {
		return err
	}
	r.dev.WaitIdle()
	fmt.Printf("SMOKE_STEP group_7_color_space p3_to_srgb=%d,%d,%d srgb_surface=%dx%d p3_surface=%dx%d PASS\n",
		got.R, got.G, got.B, srgbInfo.Width, srgbInfo.Height, p3Info.Width, p3Info.Height)
	return nil
}

func malformedEXIFJPEG() ([]byte, error) {
	data, err := fourColorJPEG(6)
	if err != nil {
		return nil, err
	}
	copy(data[12:16], "BAD!")
	return data, nil
}

// testInFlightCancel cancels a decode that is already inside the Worker. Go on
// js/wasm is single-threaded and only hands control to the JS event loop once
// every goroutine is blocked, so the goroutine started below always runs its
// cancel before the decode result can be delivered: the select inside
// DecodeExternalBitmap observes ctx.Done first, every time.
func (r *smokeRunner) testInFlightCancel() error {
	data, err := directUploadPNG()
	if err != nil {
		return err
	}
	callsBefore := r.dev.DecodeCallCount()
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	go cancel()
	info, err := r.dev.DecodeExternalBitmap(ctx, data, browser.ExternalDecodeOptions{})
	if !errors.Is(err, context.Canceled) {
		if err == nil {
			r.dev.ReleaseExternalBitmap(info.Bitmap)
		}
		return fmt.Errorf("in-flight cancel error=%w, want context.Canceled", err)
	}
	if got := r.dev.DecodeCallCount(); got != callsBefore+1 {
		return fmt.Errorf("in-flight cancel decode calls=%d, want %d (the request must reach the Worker)", got, callsBefore+1)
	}
	// Let the canceled decode settle in the Worker; it must close its bitmap
	// instead of publishing it.
	time.Sleep(50 * time.Millisecond)
	if live := r.dev.LiveExternalBitmaps(); live != 0 {
		return fmt.Errorf("live external bitmaps after in-flight cancel=%d, want 0", live)
	}
	// The device must stay healthy for the next request.
	healthy, err := r.dev.DecodeExternalBitmap(r.ctx, data, browser.ExternalDecodeOptions{})
	if err != nil {
		return fmt.Errorf("decode after in-flight cancel: %w", err)
	}
	r.dev.ReleaseExternalBitmap(healthy.Bitmap)
	return nil
}

func (r *smokeRunner) testAdmissionAndLifetime() error {
	before := r.dev.DecodeCallCount()
	if _, err := r.dev.DecodeExternalBitmap(r.ctx, oversizedPNGHeader(), browser.ExternalDecodeOptions{}); !errors.Is(err, imagepolicy.ErrImageTooLarge) || errors.Is(err, browser.ErrFallbackCPU) {
		return fmt.Errorf("oversized PNG err=%w, want ErrImageTooLarge without CPU fallback", err)
	}
	malformed, err := malformedEXIFJPEG()
	if err != nil {
		return err
	}
	if _, err := r.dev.DecodeExternalBitmap(r.ctx, malformed, browser.ExternalDecodeOptions{}); !errors.Is(err, browser.ErrFallbackCPU) {
		return fmt.Errorf("malformed EXIF error=%w, want ErrFallbackCPU", err)
	}
	cancelled, cancel := context.WithCancel(r.ctx)
	cancel()
	if _, err := r.dev.DecodeExternalBitmap(cancelled, staticWebP(1, false), browser.ExternalDecodeOptions{}); !errors.Is(err, context.Canceled) || errors.Is(err, browser.ErrFallbackCPU) {
		return fmt.Errorf("cancelled decode err=%w, want context.Canceled without CPU fallback", err)
	}
	if got := r.dev.DecodeCallCount(); got != before {
		return fmt.Errorf("rejected decode calls=%d, want %d", got, before)
	}
	if err := r.testInFlightCancel(); err != nil {
		return err
	}
	fmt.Printf("SMOKE_STEP group_8_admission decode_calls=0 live_bitmaps=0 PASS\n")
	return nil
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dev, err := browser.Open(ctx)
	if err != nil {
		return err
	}
	if err := dev.PushErrorScope("validation"); err != nil {
		dev.Close()
		return err
	}
	gpuCtx, err := gpu.NewContext(dev)
	if err != nil {
		dev.Close()
		return err
	}
	queue, err := gpuCtx.NewReadbackQueue(gpu.ReadbackOptions{Capacity: 2})
	if err != nil {
		gpuCtx.Close()
		return err
	}
	r := &smokeRunner{ctx: ctx, dev: dev, gpuCtx: gpuCtx, queue: queue, nextKey: 1000}
	tests := []struct {
		name string
		fn   func() error
	}{
		{"JPEG", r.testJPEGs},
		{"PNG EXIF", r.testPNGEXIF},
		{"WebP", r.testWebP},
		{"alpha", r.testPremultipliedAlpha},
		{"GIF", r.testGIF},
		{"subrectangle", r.testSubrectangleUpload},
		{"color space", r.testColorSpace},
		{"admission", r.testAdmissionAndLifetime},
	}
	for _, test := range tests {
		if err := test.fn(); err != nil {
			queue.Close()
			gpuCtx.Close()
			return fmt.Errorf("%s: %w", test.name, err)
		}
	}
	queue.Close()
	if err := dev.PopErrorScope(ctx); err != nil {
		gpuCtx.Close()
		return fmt.Errorf("validation scope: %w", err)
	}
	if err := dev.Fault(); err != nil {
		gpuCtx.Close()
		return err
	}
	if live := dev.LiveExternalBitmaps(); live != 0 {
		gpuCtx.Close()
		return fmt.Errorf("LiveExternalBitmaps before close=%d", live)
	}
	gpuCtx.Close()
	if live := dev.LiveJSFuncs(); live != 0 {
		return fmt.Errorf("LiveJSFuncs after close=%d", live)
	}
	fmt.Println("SMOKE_STEP validation_scope errors=0 PASS")
	fmt.Println("SMOKE_OK live_external_bitmaps=0 live_js_funcs=0")
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Printf("SMOKE_FAIL %v\n", err)
		os.Exit(1)
	}
}
