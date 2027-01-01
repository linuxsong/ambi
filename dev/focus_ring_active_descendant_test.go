package dev_test

import (
	"fmt"
	"image"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func activeDescendantFocusPixel(img *image.RGBA, x, y int) bool {
	if !image.Pt(x, y).In(img.Bounds()) {
		return false
	}
	off := img.PixOffset(x, y)
	r, g, b, a := img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3]
	return a == 255 && r >= 250 && g <= 2 && b >= 165 && b <= 175
}

func activeDescendantFocusInRegion(img *image.RGBA, x0, y0, x1, y1 int) bool {
	for y := max(0, y0); y < min(img.Bounds().Dy(), y1); y++ {
		for x := max(0, x0); x < min(img.Bounds().Dx(), x1); x++ {
			if activeDescendantFocusPixel(img, x, y) {
				return true
			}
		}
	}
	return false
}

func TestFocusRingActiveDescendantScreenshotScalesAndActivation(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 2} {
		t.Run(fmt.Sprintf("scale_%v", scale), func(t *testing.T) {
			th := *core.LightTheme()
			th.Focus = core.RGB(0xff00aa)
			th.Background = core.RGB(0xffffff)
			root := core.WithTheme(&th, core.WithSemantics(
				core.NewSemantics().Role(core.RoleListBox).Build(),
				core.Div().Focusable(true).Style(core.NewStyle().SizeFull().
					Background(core.RGB(0xffffff)).FocusRing(core.FocusRingActiveDescendant).Build()),
			))
			h := dev.NewHeadless(root,
				dev.WithSize(80, 60),
				dev.WithScale(scale),
				dev.WithManualClock(),
				dev.WithVerifyIncremental(true),
			)
			defer h.Close()
			h.Press(core.KeyTab)
			img, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			w, hgt := img.Bounds().Dx(), img.Bounds().Dy()
			midX, midY := w/2, hgt/2
			edge := max(2, int(4*scale))
			checks := []struct {
				name string
				x0   int
				y0   int
				x1   int
				y1   int
			}{
				{name: "left", x0: 0, y0: midY - edge, x1: edge + 1, y1: midY + edge},
				{name: "right", x0: w - edge - 1, y0: midY - edge, x1: w, y1: midY + edge},
				{name: "top", x0: midX - edge, y0: 0, x1: midX + edge, y1: edge + 1},
				{name: "bottom", x0: midX - edge, y0: hgt - edge - 1, x1: midX + edge, y1: hgt},
			}
			for _, check := range checks {
				if !activeDescendantFocusInRegion(img, check.x0, check.y0, check.x1, check.y1) {
					t.Fatalf("scale=%v missing %s root focus ring edge", scale, check.name)
				}
			}

			h.SetWindowActive(false)
			h.Frame()
			img, err = h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if activeDescendantFocusInRegion(img, 0, 0, w, hgt) {
				t.Fatalf("scale=%v focus ring remained visible while window inactive", scale)
			}
			h.SetWindowActive(true)
			h.Frame()
			img, err = h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if !activeDescendantFocusInRegion(img, 0, midY-edge, edge+1, midY+edge) {
				t.Fatalf("scale=%v focus ring did not recover on activation", scale)
			}
		})
	}
}

func TestFocusRingActiveDescendantScreenshotScrollbarLayer(t *testing.T) {
	th := *core.LightTheme()
	th.Focus = core.RGB(0xff00aa)
	th.Background = core.RGB(0xffffff)
	th.BorderStrong = core.RGB(0x202020)
	rowRef := core.NewRef()
	root := core.WithTheme(&th, core.WithSemantics(
		core.NewSemantics().Role(core.RoleListBox).ActiveDescendant(rowRef).Build(),
		core.Div().Focusable(true).Style(core.NewStyle().Width(80).Height(50).
			Background(core.RGB(0xffffff)).OverflowYScroll().
			ScrollbarVisibilityY(core.ScrollbarVisibilityVisible).
			FocusRing(core.FocusRingActiveDescendant).Build()).
			Child(core.Div().Ref(rowRef).Style(core.NewStyle().Width(80).Height(20).Build())).
			Child(core.Div().Style(core.NewStyle().Width(80).Height(160).Build())),
	))
	h := dev.NewHeadless(root,
		dev.WithSize(80, 50),
		dev.WithScale(1),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()
	h.Press(core.KeyTab)
	img, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	if !activeDescendantFocusInRegion(img, 0, 5, 5, 15) {
		t.Fatal("row focus ring left edge is missing")
	}
	if activeDescendantFocusInRegion(img, 74, 5, 80, 15) {
		t.Fatal("row focus ring painted over the vertical scrollbar thumb")
	}
}
