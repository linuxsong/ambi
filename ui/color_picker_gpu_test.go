//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"image"
	"image/color"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

// TestColorPickerRenderedPixels renders ColorPicker and ColorField offscreen
// on the GPU backend and verifies SV corners, the 6-vertex hue rainbow,
// alpha checkerboard behavior across DPI changes, light/dark themes, and
// unset slash vs. transparent black rendering.
func TestColorPickerRenderedPixels(t *testing.T) {
	// Start at Hue=240, S=0.5, V=0.5 so the center reticle stays clear of all SV corners,
	// then also check Hue=30 so the hue thumb stays clear of 0/60/120/180/240/300/360° stops.
	col := HSVA(240, 0.5, 0.5, 0.5)

	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Padding(16).Gap(12).Column().Child(
			ColorPicker("p", col).Alpha(true).ShowInputs(false).ShowPreview(false).
				OnChange(func(_ *Cx, next Color) { col = next }),
			Div().Row().Gap(12).Child(
				ColorField("cf_unset", Transparent).Unset(true).Alpha(true),
				ColorField("cf_zero", Transparent).Unset(false).Alpha(true),
			),
		)
	})

	const scale = float32(2)
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 340, Scale: scale})
	defer h.Close()

	shot := func() *image.RGBA {
		img, err := h.Screenshot()
		if errors.Is(err, ErrNoRenderer) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	sampleAt := func(img *image.RGBA, lx, ly, s float32) color.RGBA {
		return img.RGBAAt(int(lx*s+0.5), int(ly*s+0.5))
	}

	lightImg := shot()

	// 1. SV corners (H=240°, pure blue at top-right).
	areaB := mustBounds(t, h, "root/p/area")
	const inset = float32(colorThumbPad + 4)
	tl := sampleAt(lightImg, areaB.X+inset, areaB.Y+inset, scale)
	tr := sampleAt(lightImg, areaB.X+areaB.Width-inset, areaB.Y+inset, scale)
	bl := sampleAt(lightImg, areaB.X+inset, areaB.Y+areaB.Height-inset, scale)
	br := sampleAt(lightImg, areaB.X+areaB.Width-inset, areaB.Y+areaB.Height-inset, scale)
	if tl.R < 235 || tl.G < 235 || tl.B < 235 {
		t.Fatalf("SV top-left = %v, want ~white", tl)
	}
	if tr.R > 35 || tr.G > 35 || tr.B < 225 {
		t.Fatalf("SV top-right (Hue=240) = %v, want ~blue", tr)
	}
	if bl.R > 25 || bl.G > 25 || bl.B > 25 || br.R > 25 || br.G > 25 || br.B > 25 {
		t.Fatalf("SV bottom corners = (%v, %v), want ~black", bl, br)
	}

	// 2. Alpha checkerboard vs solid color: left edge alternates light/dark cells; right edge is solid opaque base color.
	checkAlphaChecker := func(img *image.RGBA, curScale float32) {
		t.Helper()
		alphaB := mustBounds(t, h, "root/p/alpha")
		// Left end (alpha ~ 0): sample within track (2px top/bottom border padding -> cell size 8).
		leftX := alphaB.X + colorThumbPad + 4
		topL := sampleAt(img, leftX, alphaB.Y+5, curScale)
		botL := sampleAt(img, leftX, alphaB.Y+14, curScale)
		nextL := sampleAt(img, leftX+8, alphaB.Y+5, curScale)
		lum := func(c color.RGBA) int { return int(c.R) + int(c.G) + int(c.B) }
		if absDiff(float32(lum(topL)), float32(lum(botL))) < 60 && absDiff(float32(lum(topL)), float32(lum(nextL))) < 60 {
			t.Fatalf("alpha left end did not show alternating checkerboard cells: top=%v bot=%v next=%v", topL, botL, nextL)
		}
		// Right end (alpha ~ 1): opaque blue (H=240, S=0.5, V=0.5 => ~#404080).
		rightX := alphaB.X + alphaB.Width - colorThumbPad - 4
		topR := sampleAt(img, rightX, alphaB.Y+5, curScale)
		botR := sampleAt(img, rightX, alphaB.Y+14, curScale)
		if absDiff(float32(topR.B), float32(botR.B)) > 15 || topR.B <= topR.R {
			t.Fatalf("alpha right end did not converge to opaque foreground: top=%v bot=%v", topR, botR)
		}
	}
	checkAlphaChecker(lightImg, scale)

	// Resize wider and re-render to ensure alpha checkerboard recomputes cleanly without stretching.
	h.Resize(540, 340, scale)
	checkAlphaChecker(shot(), scale)

	// 3. Hue 6-vertex rainbow (switch Hue to 30° so thumb does not overlap 0/60/120/180/240/300/360° stops).
	update(h, v, func() { col = HSVA(30, 1, 1, 0.5) })
	hueImg := shot()
	hueB := mustBounds(t, h, "root/p/hue")
	trackX0 := hueB.X + colorThumbPad + 2
	trackSpan := hueB.Width - 2*(colorThumbPad+2)
	trackY := hueB.Y + hueB.Height/2
	hueStops := []struct {
		frac float32
		name string
		ok   func(color.RGBA) bool
	}{
		{0.00, "0° red", func(c color.RGBA) bool { return c.R > 210 && c.G < 60 && c.B < 60 }},
		{1.0 / 6, "60° yellow", func(c color.RGBA) bool { return c.R > 210 && c.G > 210 && c.B < 60 }},
		{2.0 / 6, "120° green", func(c color.RGBA) bool { return c.R < 60 && c.G > 210 && c.B < 60 }},
		{3.0 / 6, "180° cyan", func(c color.RGBA) bool { return c.R < 60 && c.G > 210 && c.B > 210 }},
		{4.0 / 6, "240° blue", func(c color.RGBA) bool { return c.R < 60 && c.G < 60 && c.B > 210 }},
		{5.0 / 6, "300° magenta", func(c color.RGBA) bool { return c.R > 210 && c.G < 60 && c.B > 210 }},
		{1.00, "360° red", func(c color.RGBA) bool { return c.R > 210 && c.G < 60 && c.B < 60 }},
	}
	for _, stop := range hueStops {
		got := sampleAt(hueImg, trackX0+stop.frac*trackSpan, trackY, scale)
		if !stop.ok(got) {
			t.Fatalf("Hue %s pixel = %v out of expected range", stop.name, got)
		}
	}

	// 4. Unset slash swatch vs Transparent black checkerboard swatch in ColorField.
	unsetB := mustBounds(t, h, "root/cf_unset")
	zeroB := mustBounds(t, h, "root/cf_zero")
	// Scan inside the 18x18 swatch (starts at PaddingX(8)+3..24).
	var sawSlash, sawDiff bool
	for dx := float32(10); dx <= 24; dx++ {
		for dy := float32(-5); dy <= 5; dy++ {
			cu := sampleAt(hueImg, unsetB.X+dx, unsetB.Y+unsetB.Height/2+dy, scale)
			cz := sampleAt(hueImg, zeroB.X+dx, zeroB.Y+zeroB.Height/2+dy, scale)
			if int(cu.R)-int(cu.B) > 60 {
				sawSlash = true
			}
			if cu != cz {
				sawDiff = true
			}
		}
	}
	if !sawSlash || !sawDiff {
		t.Fatalf("Unset ColorField slash vs Transparent swatch did not render distinctly (sawSlash=%v sawDiff=%v)", sawSlash, sawDiff)
	}

	// 5. Light vs Dark theme shifts window background and ColorPicker surface brightness noticeably.
	rootB := mustBounds(t, h, "root")
	pB := mustBounds(t, h, "root/p")
	lightBg := sampleAt(hueImg, rootB.X+4, rootB.Y+4, scale)
	lightSurf := sampleAt(hueImg, pB.X+4, pB.Y+4, scale)
	h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
	darkImg := shot()
	darkBg := sampleAt(darkImg, rootB.X+4, rootB.Y+4, scale)
	darkSurf := sampleAt(darkImg, pB.X+4, pB.Y+4, scale)
	if int(darkBg.R)+int(darkBg.G)+int(darkBg.B) >= int(lightBg.R)+int(lightBg.G)+int(lightBg.B)-100 {
		t.Fatalf("Dark theme background %v not noticeably darker than Light %v", darkBg, lightBg)
	}
	if int(darkSurf.R)+int(darkSurf.G)+int(darkSurf.B) >= int(lightSurf.R)+int(lightSurf.G)+int(lightSurf.B)-100 {
		t.Fatalf("Dark theme ColorPicker surface %v not noticeably darker than Light %v", darkSurf, lightSurf)
	}
}

func TestColorPickerAndFieldGPUTextureNoLeak500(t *testing.T) {
	attachRecordingGPU := func(t *testing.T, h *Headless) (*gpu.Context, *webgputest.Device) {
		t.Helper()
		d := webgputest.New()
		d.Strict = true
		ctx, err := gpu.NewContextWithQuota(d, gpu.NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		var surfErr error
		h.do(func() {
			b := contextGPUBackend{ctx: ctx}
			s, err := b.newSurface(platform.SurfaceTarget{})
			if err != nil {
				surfErr = err
				return
			}
			if err := s.Configure(int(h.w.width*h.w.scale), int(h.w.height*h.w.scale)); err != nil {
				surfErr = err
				return
			}
			h.w.surface = s
		})
		if surfErr != nil {
			t.Fatal(surfErr)
		}
		t.Cleanup(func() {
			h.do(func() {
				if h.w.surface != nil {
					h.w.surface.Close()
					h.w.surface = nil
				}
			})
			ctx.Close()
			if len(d.Violations) > 0 {
				t.Fatalf("GPU device contract violations: %v", d.Violations)
			}
		})
		return ctx, d
	}

	t.Run("HueDrag500FramesReusesTextures", func(t *testing.T) {
		col := HSV(0, 0.8, 0.9)
		v := newView(func(*Cx) Element {
			return Div().Padding(16).Child(
				ColorPicker("p", col).Alpha(true).
					OnChange(func(_ *Cx, next Color) { col = next }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 480, ManualClock: true})
		defer h.Close()
		ctx, d := attachRecordingGPU(t, h)

		h.Focus("p/hue")
		for i := range 500 {
			hue := float32(i % 360)
			if i%2 == 0 {
				must(t, h.Press("right"))
			} else {
				update(h, v, func() { col = HSV(hue, 0.8, 0.9) })
			}
		}
		var createTex int
		for _, call := range d.Calls {
			if call.Method == "CreateTexture" {
				createTex++
			}
		}
		if stats := ctx.Stats(); stats.ImageUploads < 450 {
			t.Fatalf("ImageUploads = %d across 500 hue edits, expected >= 450 texture updates", stats.ImageUploads)
		}
		// SV and Alpha keys stay stable while only hue updates, so texture creations remain small constants.
		if createTex > 16 {
			t.Fatalf("CreateTexture = %d across 500 hue edits, expected <= 16 (texture leak)", createTex)
		}
	})

	t.Run("MountDestroy700CyclesConverges", func(t *testing.T) {
		gen := 0
		showPicker := true
		col := RGB(0x4488cc)
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Padding(16).Column().Gap(8)
			if showPicker {
				root.Child(ColorPicker("p-"+strconv.Itoa(gen), col).Alpha(true))
			} else {
				root.Child(ColorField("cf-"+strconv.Itoa(gen), col).Alpha(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 480, ManualClock: true})
		defer h.Close()
		ctx, _ := attachRecordingGPU(t, h)

		for i := range 700 {
			update(h, v, func() {
				gen = i
				showPicker = i%2 == 0
				col = HSV(float32((i*37)%360), 0.75, 0.85)
			})
			if !showPicker {
				must(t, h.Click("root/cf-"+strconv.Itoa(i)))
			}
		}
		var stale int
		h.do(func() {
			for id := range h.w.states {
				if strings.HasPrefix(id, "root/p-") || strings.HasPrefix(id, "root/cf-") {
					if !strings.HasPrefix(id, "root/p-"+strconv.Itoa(gen)) &&
						!strings.HasPrefix(id, "root/cf-"+strconv.Itoa(gen)) {
						stale++
					}
				}
			}
		})
		if stale != 0 {
			t.Fatalf("retained %d stale picker/field states after 700 mount/destroy cycles", stale)
		}
		if stats := ctx.Stats(); stats.ImageEvictions == 0 {
			t.Fatalf("ImageEvictions = 0 across 700 unique instances; idle image textures did not trim")
		}
	})
}
