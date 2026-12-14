//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64))

package ui

import (
	"errors"
	"image"
	"testing"
)

// After zoom steps, the window's caches (path tiles, glyphs, masks) draw
// what a fresh application draws at the final zoom: nothing stale or
// rasterized at an earlier scale shows.
func TestContentTransformScreenshotAfterZoomSteps(t *testing.T) {
	shot := func(h *Headless) *image.RGBA {
		t.Helper()
		img, err := h.Screenshot()
		if errors.Is(err, ErrNoRenderer) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	opts := HeadlessOptions{Width: 700, Height: 500, Scale: 2}
	v := &zoomViewport{tr: Transform{Scale: 1}, text: "zoomed editor"}
	h := NewHeadless(v, opts)
	defer h.Close()
	shot(h)
	for _, tr := range []Transform{
		{Scale: 0.37, X: 41.5, Y: 12.25},
		{Scale: 2.6, X: -310, Y: -95.5},
		{Scale: 0.08, X: 200, Y: 100}, // text drawn as bars
		{Scale: 1.25, X: -33.3, Y: 7.7},
	} {
		update(h, v, func() { v.tr = tr })
		noErrors(t, h)
		got := shot(h)
		fresh := NewHeadless(&zoomViewport{tr: tr, text: v.text}, opts)
		want := shot(fresh)
		fresh.Close()
		n, worst := 0, 0
		for i := range got.Pix {
			if d := int(got.Pix[i]) - int(want.Pix[i]); d != 0 {
				n++
				worst = max(worst, d, -d)
			}
		}
		if n != 0 {
			t.Errorf("Scale %g: %d channel values differ from a fresh render (by up to %d)", tr.Scale, n, worst)
		}
	}
}
