//go:build !wasm && !android && !ios

package gpu

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func cpuCompositeGradMask(dst *image.RGBA, m scene.GradMask, dx, dy float32) {
	if m.Src == nil {
		return
	}
	w, h := m.Src.Rect.Dx(), m.Src.Rect.Dy()
	x0 := int(math.Floor(float64(m.X)+0.5)) + int(dx)
	y0 := int(math.Floor(float64(m.Y)+0.5)) + int(dy)
	b := dst.Bounds()
	for ly := range h {
		py := y0 + ly
		if py < b.Min.Y || py >= b.Max.Y {
			continue
		}
		for lx := range w {
			px := x0 + lx
			if px < b.Min.X || px >= b.Max.X {
				continue
			}
			cov := float64(m.Src.AlphaAt(m.Src.Rect.Min.X+lx, m.Src.Rect.Min.Y+ly).A) / 255.0
			t := float64(m.T0) + (float64(lx)+0.5)*float64(m.GX) + (float64(ly)+0.5)*float64(m.GY)
			t = max(0, min(1, t))
			weight := cov * float64(m.Opacity)
			sr := (float64(m.C0.R) + (float64(m.C1.R)-float64(m.C0.R))*t) * weight
			sg := (float64(m.C0.G) + (float64(m.C1.G)-float64(m.C0.G))*t) * weight
			sb := (float64(m.C0.B) + (float64(m.C1.B)-float64(m.C0.B))*t) * weight
			sa := (float64(m.C0.A) + (float64(m.C1.A)-float64(m.C0.A))*t) * weight
			prev := dst.RGBAAt(px, py)
			dr := float64(prev.R) / 255.0
			dg := float64(prev.G) / 255.0
			db := float64(prev.B) / 255.0
			da := float64(prev.A) / 255.0
			inv := 1 - sa
			out := color.RGBA{
				R: uint8(math.Round(max(0, min(1, sr+dr*inv)) * 255)),
				G: uint8(math.Round(max(0, min(1, sg+dg*inv)) * 255)),
				B: uint8(math.Round(max(0, min(1, sb+db*inv)) * 255)),
				A: uint8(math.Round(max(0, min(1, sa+da*inv)) * 255)),
			}
			dst.SetRGBA(px, py, out)
		}
	}
}

func cpuRoundRectSDF4(px, py, sx, sy, r float64) float64 {
	r = max(0, min(r, max(min(sx, sy), 0)))
	ax, ay := max(-px, px-sx), max(-py, py-sy)
	d := math.Hypot(max(ax, 0), max(ay, 0)) + min(max(ax, ay), 0)
	if r <= 0 {
		return d
	}
	for _, q := range [4][2]float64{
		{r - px, r - py},
		{px - (sx - r), r - py},
		{px - (sx - r), py - (sy - r)},
		{r - px, py - (sy - r)},
	} {
		if q[0] > 0 && q[1] > 0 {
			d = max(d, math.Hypot(q[0], q[1])-r)
		}
	}
	return d
}

func cpuRoundedClipRGSS(px, py float64, clip scene.Rect, radius float64) float64 {
	ptx, pty := px-float64(clip.X), py-float64(clip.Y)
	sx, sy := float64(clip.W), float64(clip.H)
	d := cpuRoundRectSDF4(ptx, pty, sx, sy, radius)
	if d <= -0.55 {
		return 1
	}
	if d >= 0.55 {
		return 0
	}
	taps := [4][2]float64{{-0.375, -0.125}, {0.125, -0.375}, {0.375, 0.125}, {-0.125, 0.375}}
	sum := 0.0
	for _, o := range taps {
		sd := cpuRoundRectSDF4(ptx+o[0], pty+o[1], sx, sy, radius)
		sum += max(0, min(1, 0.5-4.0*sd))
	}
	return sum * 0.25
}

func cpuCompositeClippedLayer(dst, layer *image.RGBA, bounds, clip scene.Rect, radius, opacity float64) {
	x0, y0 := int(bounds.X), int(bounds.Y)
	x1, y1 := int(bounds.X+bounds.W), int(bounds.Y+bounds.H)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			src := layer.RGBAAt(x, y)
			if src.A == 0 {
				continue
			}
			cov := cpuRoundedClipRGSS(float64(x)+0.5, float64(y)+0.5, clip, radius)
			weight := opacity * cov
			if weight <= 0 {
				continue
			}
			sr := float64(src.R) / 255.0 * weight
			sg := float64(src.G) / 255.0 * weight
			sb := float64(src.B) / 255.0 * weight
			sa := float64(src.A) / 255.0 * weight
			prev := dst.RGBAAt(x, y)
			inv := 1 - sa
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(math.Round(max(0, min(1, sr+float64(prev.R)/255.0*inv)) * 255)),
				G: uint8(math.Round(max(0, min(1, sg+float64(prev.G)/255.0*inv)) * 255)),
				B: uint8(math.Round(max(0, min(1, sb+float64(prev.B)/255.0*inv)) * 255)),
				A: uint8(math.Round(max(0, min(1, sa+float64(prev.A)/255.0*inv)) * 255)),
			})
		}
	}
}

func makeGradMaskSuite() []struct {
	name string
	sc   *scene.Scene
	ref  *image.RGBA
} {
	solid := image.NewAlpha(image.Rect(0, 0, 32, 32))
	for i := range solid.Pix {
		solid.Pix[i] = 255
	}
	subBig := coverageMask(24, 24)
	sub := subBig.SubImage(image.Rect(4, 3, 20, 19)).(*image.Alpha)

	newRef := func(w, h int, bg scene.Color) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		c := rgba(bg)
		for y := range h {
			for x := range w {
				img.SetRGBA(x, y, c)
			}
		}
		return img
	}

	// 1. Vertical + horizontal + diagonal + sub-image + color->transparent + opacity.
	bg := scene.Color{R: 1, G: 1, B: 1, A: 1}
	scMain := &scene.Scene{}
	scMain.Reset(96, 96, bg)
	gms := []scene.GradMask{
		// Vertical red -> blue
		{X: 4, Y: 4, Src: solid, Key: 101, T0: 0, GX: 0, GY: 1.0 / 32.0, Opacity: 1,
			C0: scene.Color{R: 1, G: 0, B: 0, A: 1}, C1: scene.Color{R: 0, G: 0, B: 1, A: 1}},
		// Horizontal color -> transparent over white (must have zero dark fringe)
		{X: 44, Y: 4, Src: solid, Key: 101, T0: 0, GX: 1.0 / 32.0, GY: 0, Opacity: 1,
			C0: scene.Color{R: 0.2, G: 0.6, B: 1.0, A: 1}, C1: scene.Color{}},
		// Diagonal translucent sub-image
		{X: 12.4, Y: 48.6, Src: sub, Key: 102, T0: 0.1, GX: 0.03, GY: 0.03, Opacity: 0.7,
			C0: scene.Color{R: 0, G: 0.8, B: 0.2, A: 0.8}, C1: scene.Color{R: 0.9, G: 0.9, B: 0, A: 0.9}},
		// Shared key solid mask mixed alongside grad masks
		{X: 50, Y: 50, Src: solid, Key: 101, T0: 0, GX: 0.02, GY: 0.02, Opacity: 0.85,
			C0: scene.Color{R: 1, G: 0, B: 0, A: 1}, C1: scene.Color{}},
	}
	refMain := newRef(96, 96, bg)
	for _, gm := range gms {
		scMain.AddGradMask(gm)
		cpuCompositeGradMask(refMain, gm, 0, 0)
	}

	// 2. Color -> transparent on transparent target (premultiplied interpolation check).
	scTrans := &scene.Scene{}
	scTrans.Reset(64, 32, scene.Color{})
	gmTrans := scene.GradMask{
		X: 0, Y: 0, Src: solid, Key: 101, T0: 0, GX: 1.0 / 32.0, GY: 0, Opacity: 1,
		C0: scene.Color{R: 0.2, G: 0.6, B: 1.0, A: 1}, C1: scene.Color{},
	}
	scTrans.AddGradMask(gmTrans)
	refTrans := newRef(64, 32, scene.Color{})
	cpuCompositeGradMask(refTrans, gmTrans, 0, 0)

	// 3. Nested rounded clip + offscreen layer (clip cuts the corners of the
	// grad masks so RGSS 4-tap anti-aliasing is exercised and verified).
	layerClip := scene.Rect{X: 12, Y: 12, W: 48, H: 48}
	layerBounds := scene.Rect{X: 10, Y: 10, W: 60, H: 60}
	layerGMs := []scene.GradMask{
		{
			X: 12, Y: 12, Src: solid, Key: 101, T0: 0, GX: 1.0 / 32.0, GY: 0, Opacity: 1,
			C0: scene.Color{R: 1, G: 0.2, B: 0.1, A: 1}, C1: scene.Color{R: 0.1, G: 0.3, B: 1, A: 1},
		},
		{
			X: 28, Y: 28, Src: solid, Key: 101, T0: 0, GX: 0, GY: 1.0 / 32.0, Opacity: 0.9,
			C0: scene.Color{R: 0, G: 0.9, B: 0.3, A: 1}, C1: scene.Color{},
		},
	}
	scLayer := &scene.Scene{}
	scLayer.Reset(80, 80, bg)
	scLayer.PushRoundedClip(layerClip, scene.UniformRadii(14))
	scLayer.PushLayer(plainLayer(layerBounds, 0.75))
	layerBuf := newRef(80, 80, scene.Color{})
	for _, gm := range layerGMs {
		scLayer.AddGradMask(gm)
		cpuCompositeGradMask(layerBuf, gm, 0, 0)
	}
	scLayer.PopLayer()
	scLayer.PopClip()
	refLayer := newRef(80, 80, bg)
	cpuCompositeClippedLayer(refLayer, layerBuf, layerBounds, layerClip, 14, 0.75)

	// 4. Redacted() must fully cover GradMasks without modifying original scene.
	scRedact := &scene.Scene{}
	scRedact.Reset(64, 64, bg)
	gmRed := scene.GradMask{
		X: 8, Y: 8, Src: solid, Key: 101, T0: 0, GX: 1.0 / 32.0, GY: 0, Opacity: 1,
		C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
	}
	scRedact.AddGradMask(gmRed)
	scRedact.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 40, H: 40}, Fill: scene.Color{R: 0, G: 0, B: 0, A: 0}, Redact: true})
	redacted := scRedact.Redacted()
	refRedacted := newRef(64, 64, bg)
	for y := 4; y < 44; y++ {
		for x := 4; x < 44; x++ {
			refRedacted.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
		}
	}

	return []struct {
		name string
		sc   *scene.Scene
		ref  *image.RGBA
	}{
		{"linear_variants_and_subimage", scMain, refMain},
		{"premul_color_to_transparent", scTrans, refTrans},
		{"rounded_clip_and_layer", scLayer, refLayer},
		{"redacted_covers_grad_mask", redacted, refRedacted},
	}
}

func renderWithBatchMode(t *testing.T, c *Context, sc *scene.Scene, unbatched bool) *image.RGBA {
	t.Helper()
	prev := disableBatching
	disableBatching = unbatched
	defer func() { disableBatching = prev }()
	return render(t, c, sc, nil)
}

func assertImagesByteEqual(t *testing.T, label string, got, want *image.RGBA) {
	t.Helper()
	if got.Bounds() != want.Bounds() || !bytes.Equal(got.Pix, want.Pix) {
		pt, a, b := firstDifference(got, want)
		t.Fatalf("%s differs at %v: got=%v want=%v", label, pt, a, b)
	}
}

func assertGradMaskChannelMaxDiff(t *testing.T, label string, got, want *image.RGBA, maxTol int) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s bounds mismatch: got=%v want=%v", label, got.Bounds(), want.Bounds())
	}
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	b := got.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a, w := got.RGBAAt(x, y), want.RGBAAt(x, y)
			if max(abs(int(a.R)-int(w.R)), abs(int(a.G)-int(w.G)), abs(int(a.B)-int(w.B)), abs(int(a.A)-int(w.A))) > maxTol {
				t.Fatalf("%s channel diff > %d at (%d,%d): got=%v want=%v", label, maxTol, x, y, a, w)
			}
		}
	}
}

func TestGradMaskPipelineStrictAndRetrySafety(t *testing.T) {
	if gradMaskStride != 80 || unsafe.Sizeof(gradMaskInstance{}) != 80 {
		t.Fatalf("gradMaskStride = %d, want 80", gradMaskStride)
	}

	base := webgputest.New()
	base.Strict = true
	c, err := NewContext(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		if len(base.Violations) > 0 {
			t.Errorf("strict violations: %v", base.Violations)
		}
	})

	// Invalid CmdGradMasks range must be rejected.
	if err := validateSceneContent(&scene.Scene{
		Width: 4, Height: 4,
		GradMasks: []scene.GradMask{{}},
		Cmds:      []scene.Cmd{{Kind: scene.CmdGradMasks, Start: 0, End: 2}},
	}); err == nil {
		t.Fatal("expected out-of-range CmdGradMasks validation error")
	}

	// Same key shared across Mask and GradMask uploads exactly once.
	mask := coverageMask(8, 8)
	var shared scene.Scene
	shared.Reset(64, 64, black)
	shared.AddMask(scene.Mask{X: 0, Y: 0, Src: mask, Key: 77, Color: white})
	shared.AddGradMask(scene.GradMask{
		X: 16, Y: 0, Src: mask, Key: 77,
		T0: 0, GX: 0.125, Opacity: 1,
		C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
	})
	before := c.Stats()
	submitPreparedFrame(t, c, base, &shared, nil)
	if got := c.Stats().MaskUploads - before.MaskUploads; got != 1 {
		t.Fatalf("shared Mask+GradMask uploaded %d masks, want 1", got)
	}

	// errMaskPagesFull retry must clear gradMaskData/gradMaskRefs cleanly without duplicates.
	c.maskCache.budget, c.maskCache.max = 1, 1
	dotA := image.NewAlpha(image.Rect(0, 0, 1, 1))
	dotA.Pix[0] = 255
	var fillPage scene.Scene
	fillPage.Reset(64, 64, black)
	for k := range maskPageSlots - 1 {
		fillPage.AddMask(scene.Mask{X: float32(k % 64), Y: 0, Src: dotA, Key: uint64(1000 + k), Color: white})
	}
	submitPreparedFrame(t, c, base, &fillPage, nil)

	var retryScene scene.Scene
	retryScene.Reset(64, 64, black)
	retryScene.AddGradMask(scene.GradMask{X: 0, Y: 0, Src: dotA, Key: 9001, Opacity: 1, C0: scene.Color{R: 1, A: 1}})
	retryScene.AddGradMask(scene.GradMask{X: 4, Y: 0, Src: dotA, Key: 9002, Opacity: 1, C0: scene.Color{B: 1, A: 1}})
	if err := c.prepare(&retryScene, nil, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("expected errMaskPagesFull retry to succeed, got %v", err)
	}
	if len(c.gradMaskData) != 2 || len(c.gradMaskRefs) != 2 {
		t.Fatalf("after errMaskPagesFull retry: gradMaskData=%d gradMaskRefs=%d, want 2,2",
			len(c.gradMaskData), len(c.gradMaskRefs))
	}

	// Explicit validation error on missing pixels must return ErrSceneContent.
	missing := &scene.Scene{
		Width: 8, Height: 8,
		GradMasks: []scene.GradMask{{Key: 55555, Opacity: 1, C0: scene.Color{R: 1, A: 1}}},
		Cmds:      []scene.Cmd{{Kind: scene.CmdGradMasks, End: 1}},
	}
	if err := c.prepare(missing, nil, 8, 8, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("uncached GradMask without pixels err = %v, want ErrSceneContent", err)
	}
}

func TestGradMaskRenderWGPU(t *testing.T) {
	c := newTestContext(t)
	suite := makeGradMaskSuite()
	for _, tc := range suite {
		t.Run(tc.name, func(t *testing.T) {
			batched := renderWithBatchMode(t, c, tc.sc, false)
			unbatched := renderWithBatchMode(t, c, tc.sc, true)
			assertImagesByteEqual(t, fmt.Sprintf("wgpu %s batched vs unbatched", tc.name), batched, unbatched)
			if tc.ref != nil {
				// Software rasterizers pre-quantize two-pass RGBA8Unorm offscreen
				// layer compositing to UNORM8 and blend in 8-bit fixed point, which
				// can accumulate up to 2 LSB relative to the CPU reference.
				tol := 1
				if c.Adapter().Software && tc.name == "rounded_clip_and_layer" {
					tol = 2
				}
				assertGradMaskChannelMaxDiff(t, fmt.Sprintf("wgpu %s vs cpu", tc.name), batched, tc.ref, tol)
			}
			if tc.name == "rounded_clip_and_layer" {
				// Confirm rounded clip truly removed the corner pixel and left a blended edge pixel.
				if got := batched.RGBAAt(12, 12); got != rgba(scene.Color{R: 1, G: 1, B: 1, A: 1}) {
					t.Fatalf("expected clipped corner (12,12) to remain white, got %+v", got)
				}
				foundEdge := false
				for y := 12; y <= 26 && !foundEdge; y++ {
					for x := 12; x <= 26; x++ {
						cov := cpuRoundedClipRGSS(float64(x)+0.5, float64(y)+0.5, scene.Rect{X: 12, Y: 12, W: 48, H: 48}, 14)
						if cov > 0 && cov < 1 {
							foundEdge = true
							break
						}
					}
				}
				if !foundEdge {
					t.Fatal("expected rounded clip corner to exercise partial RGSS coverage")
				}
			}
		})
	}
}
