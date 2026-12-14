//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"image"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
)

func TestIconSVGTemplateGPURepaintAndAlphaUnion(t *testing.T) {
	// Crossed opaque SVG strokes tinted with semi-transparent TextColor must
	// blend at uniform alpha across the intersection without double-darkening.
	plusSVG := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <path d="M2 12 H22" stroke="currentColor" stroke-width="6" fill="none"/>
  <path d="M12 2 V22" stroke="currentColor" stroke-width="6" fill="none"/>
</svg>`))

	lucideBadge := IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg")

	var liveTint Value[Color]
	liveTint.Set(RGBA(0x000000, 0.5))
	v := newView(func(cx *Cx) Element {
		return Div().Background(White).Padding(10).Row().Gap(12).Child(
			Icon(plusSVG).ID("plus").FontSize(48).TextColorFrom(&liveTint),
			Icon(lucideBadge).ID("badge").FontSize(48).TextColor(RGB(0x1e40af)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 80, Scale: 1})
	defer h.Close()
	h.Settle()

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

	img1 := shot()
	// Icon "plus" sits at x=10..58, y=10..58 (center 34,34; horizontal arm interior 20,34).
	arm := img1.RGBAAt(20, 34)
	center := img1.RGBAAt(34, 34)
	if arm.R >= 240 || center != arm {
		t.Fatalf("semi-transparent crossed strokes darkened/mismatch: arm=%v center=%v", arm, center)
	}

	// Recolor only TextColor via paint binding (paint-only fast path):
	// verify ZERO tree rebuild, ZERO CPU re-rasterization, and ZERO GPU mask re-uploads!
	var rasters0, uploads0 uint64
	var builds0 uint64
	h.Run(func(a *App) {
		rasters0 = a.icons.rasterCount
		if c, ok := a.offscreen.(*gpu.Context); ok {
			uploads0 = uint64(c.Stats().MaskUploads)
		}
	})
	h.do(func() {
		builds0 = h.w.passSeq
		liveTint.Set(RGB(0xff0000))
	})
	h.Settle()
	img2 := shot()
	var rasters1, uploads1, builds1 uint64
	var repainted bool
	h.Run(func(a *App) {
		rasters1 = a.icons.rasterCount
		if c, ok := a.offscreen.(*gpu.Context); ok {
			uploads1 = uint64(c.Stats().MaskUploads)
		}
	})
	h.do(func() {
		builds1 = h.w.passSeq
		repainted = h.w.presented.repainted
	})
	if !repainted || builds1 != builds0 {
		t.Fatalf("expected paint-only fast path without rebuild: repainted=%v pass=%d->%d", repainted, builds0, builds1)
	}
	if rasters1 != rasters0 {
		t.Fatalf("color change re-rasterized template %d times, want 0", rasters1-rasters0)
	}
	if uploads1 != uploads0 {
		t.Fatalf("color change uploaded %d GPU masks, want 0", uploads1-uploads0)
	}
	if got := img2.RGBAAt(34, 34); got.R < 245 || got.G > 10 || got.B > 10 {
		t.Fatalf("recolored center pixel = %v, want pure red", got)
	}

	// Simulate GPU device loss and verify clean recovery.
	h.Run(func(a *App) {
		if c, ok := a.offscreen.(*gpu.Context); ok {
			c.Close()
			a.offscreen = nil
		}
	})
	img3 := shot()
	if got := img3.RGBAAt(34, 34); got.R < 245 || got.G > 10 || got.B > 10 {
		t.Fatalf("after GPU recovery center pixel = %v, want pure red", got)
	}
}

func TestIconSVGOriginalGPUMulticolorAndCurrentColor(t *testing.T) {
	multi := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="12" height="24" fill="#ff0000"/>
  <rect x="12" y="0" width="12" height="24" fill="currentColor"/>
</svg>`)).WithRenderingMode(IconRenderingOriginal)

	staticOnly := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="24" height="24" fill="#00ff00"/>
</svg>`)).WithRenderingMode(IconRenderingOriginal)

	var liveTint Value[Color]
	liveTint.Set(RGB(0x0000ff))
	v := newView(func(cx *Cx) Element {
		return Div().Background(White).Padding(10).Row().Gap(10).Child(
			Icon(multi).ID("multi").FontSize(48).TextColorFrom(&liveTint),
			Icon(staticOnly).ID("static").FontSize(48).TextColorFrom(&liveTint),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 80, Scale: 1})
	defer h.Close()
	h.Settle()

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

	img1 := shot()
	// multi sits at x=10..58, y=10..58: left half red (20, 34), right half blue (46, 34).
	if got := img1.RGBAAt(20, 34); got.R < 245 || got.G > 10 || got.B > 10 {
		t.Fatalf("multi left pixel = %v, want red", got)
	}
	if got := img1.RGBAAt(46, 34); got.B < 245 || got.R > 10 || got.G > 10 {
		t.Fatalf("multi right currentColor pixel = %v, want blue", got)
	}
	// staticOnly sits at x=68..116, y=10..58: green (90, 34).
	if got := img1.RGBAAt(90, 34); got.G < 245 || got.R > 10 || got.B > 10 {
		t.Fatalf("static pixel = %v, want green", got)
	}

	// Change liveTint to yellow: paint-only fast path, only multi re-rasterizes (1 upload), staticOnly stays cached.
	var rasters0 uint64
	h.Run(func(a *App) { rasters0 = a.icons.rgbaRasterCount })
	h.do(func() { liveTint.Set(RGB(0xffff00)) })
	h.Settle()
	img2 := shot()
	var rasters1 uint64
	h.Run(func(a *App) { rasters1 = a.icons.rgbaRasterCount })
	if rasters1-rasters0 != 1 {
		t.Fatalf("recolor triggered %d RGBA rasters, want 1", rasters1-rasters0)
	}
	if got := img2.RGBAAt(46, 34); got.R < 245 || got.G < 245 || got.B > 10 {
		t.Fatalf("multi right after recolor = %v, want yellow", got)
	}
	if got := img2.RGBAAt(90, 34); got.G < 245 || got.R > 10 || got.B > 10 {
		t.Fatalf("static pixel after recolor = %v, want green", got)
	}
}
