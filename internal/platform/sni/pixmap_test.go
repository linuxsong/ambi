package sni

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// Pixmaps keep the aspect ratio and hold non-premultiplied ARGB32 in
// network byte order.
func TestPixmaps(t *testing.T) {
	if got := pixmaps(nil); got == nil || len(got) != 0 {
		t.Errorf("pixmaps(nil) = %#v, want an empty array", got)
	}
	for _, tc := range []struct {
		bounds image.Rectangle
		sizes  string
	}{
		{image.Rect(10, 20, 74, 52), "[16x8 22x11 24x12 32x16 48x24]"},
		{image.Rect(0, 0, 10, 40), "[4x16 5x22 6x24 8x32 12x48]"},
		{image.Rect(0, 0, 8, 8), "[16x16 22x22 24x24 32x32 48x48]"},
	} {
		img := image.NewNRGBA(tc.bounds)
		draw.Draw(img, img.Rect, image.NewUniform(color.NRGBA{R: 0x80, G: 0x40, B: 0x20, A: 0x80}), image.Point{}, draw.Src)
		pms := pixmaps(img)
		var sizes []string
		for _, pm := range pms {
			sizes = append(sizes, fmt.Sprintf("%dx%d", pm.Width, pm.Height))
			if len(pm.Data) != int(4*pm.Width*pm.Height) {
				t.Errorf("%v: %dx%d pixmap has %d bytes", tc.bounds, pm.Width, pm.Height, len(pm.Data))
				continue
			}
			for i := 0; i < len(pm.Data); i += 4 {
				if px := pm.Data[i : i+4]; !near(px, []byte{0x80, 0x80, 0x40, 0x20}) {
					t.Errorf("%v: %dx%d pixel %d = % x, want 80 80 40 20 (A R G B)", tc.bounds, pm.Width, pm.Height, i/4, px)
					break
				}
			}
		}
		if got := fmt.Sprint(sizes); got != tc.sizes {
			t.Errorf("%v: sizes %s, want %s", tc.bounds, got, tc.sizes)
		}
	}
}

// near allows the rounding of scaling and unpremultiplying.
func near(got, want []byte) bool {
	for i := range want {
		if d := int(got[i]) - int(want[i]); d < -1 || d > 1 {
			return false
		}
	}
	return true
}
