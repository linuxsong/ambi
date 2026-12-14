package text

import (
	"fmt"
	"image"
	"math"
	"testing"
)

func TestWindowsCaptionGlyphs(t *testing.T) {
	fs := &FontSystem{}
	for _, icons := range []struct {
		name                               string
		minimize, maximize, restore, close Icon
		rounded                            bool
	}{
		{"Windows10", IconWindows10Minimize, IconWindows10Maximize, IconWindows10Restore, IconWindows10Close, false},
		{"Windows11", IconWindows11Minimize, IconWindows11Maximize, IconWindows11Restore, IconWindows11Close, true},
	} {
		// The extra cases straddle geometry thresholds within the same rounded
		// icon size: 1.33/1.34 for the radius, 1.49/1.50 for stroke and offset.
		for _, scale := range []float32{1, 1.25, 1.33, 1.34, 1.49, 1.5, 1.75, 2} {
			t.Run(fmt.Sprintf("%s/%g", icons.name, scale), func(t *testing.T) {
				n := int(math.Round(10 * float64(scale)))
				stroke := int(math.Round(float64(scale)))
				offset := int(math.Floor(2 * float64(scale)))
				mask := func(icon Icon) *image.Alpha {
					t.Helper()
					key := CaptionGlyphKey(icon, scale)
					m, x, y, ok := fs.RasterizeGlyph(key)
					if !ok || x != 0 || y != 0 || key.Size != float32(n) || m.Bounds() != image.Rect(0, 0, n, n) {
						t.Fatalf("icon %v: key %+v, mask %v at %d,%d, ok=%t", icon, key, m, x, y, ok)
					}
					return m
				}
				pixel := func(m *image.Alpha, x, y int, filled bool) {
					t.Helper()
					var want uint8
					if filled {
						want = 255
					}
					if got := m.AlphaAt(x, y).A; got != want {
						t.Errorf("pixel (%d,%d) alpha %d, want %d", x, y, got, want)
					}
				}
				minimize, maximize := mask(icons.minimize), mask(icons.maximize)
				top := (n - stroke) / 2
				for y := range n {
					for x := range n {
						pixel(minimize, x, y, y >= top && y < top+stroke)
					}
					solid := y < stroke || y >= n-stroke
					pixel(maximize, n/2, y, solid)
					pixel(maximize, y, n/2, solid)
				}
				for _, x := range []int{0, n - 1} {
					for _, y := range []int{0, n - 1} {
						if a := maximize.AlphaAt(x, y).A; (a < 255) != icons.rounded {
							t.Errorf("maximize corner %d,%d alpha %d, rounded=%t", x, y, a, icons.rounded)
						}
					}
				}

				restore := mask(icons.restore)
				if icons.rounded && restore.AlphaAt(n-2, 0).A >= maximize.AlphaAt(n-2, 0).A {
					t.Error("restore rear upper-right radius must exceed the maximize radius")
				}
				for i := range n {
					// Center slices cross the front and rear frames clear of the corners.
					pixel(restore, n/2, i, i < stroke || (i >= offset && i < offset+stroke) || i >= n-stroke)
					pixel(restore, i, n/2, i < stroke || (i >= n-offset-stroke && i < n-offset) || i >= n-stroke)
				}
				// Immediately above and to the right of the front square, the
				// rear stroke touches on Windows 10. Windows 11 clips it back.
				pixel(restore, offset+stroke-1, offset-1, !icons.rounded)
				pixel(restore, n-offset, n-offset-stroke, !icons.rounded)

				closeIcon := mask(icons.close)
				// An isolated 45-degree stroke projects to stroke*sqrt(2) pixels
				// along a row. Sum coverage to include both antialiased edges.
				coverage, partial := 0, false
				for x := range n / 2 {
					a := closeIcon.AlphaAt(x, n/4).A
					coverage += int(a)
					partial = partial || a > 0 && a < 255
					if b := closeIcon.AlphaAt(n-x-1, n/4).A; b != a {
						t.Errorf("close diagonals differ at column %d: alpha %d and %d", x, a, b)
					}
				}
				if !partial || math.Abs(float64(coverage)/255-float64(stroke)*math.Sqrt2) > 0.13 {
					t.Errorf("close coverage %.3f for stroke %d, partial pixels=%t", float64(coverage)/255, stroke, partial)
				}
			})
		}
	}
}

// The two DPI values straddle the first two-pixel corner radius, but both
// round to a 13-pixel square with a one-pixel stroke and two-pixel offset.
func TestWindowsCaptionRadiusAtSameSize(t *testing.T) {
	fs := &FontSystem{}
	small := CaptionGlyphKey(IconWindows11Maximize, 1.33)
	large := CaptionGlyphKey(IconWindows11Maximize, 1.34)
	a, _, _, _ := fs.RasterizeGlyph(small)
	b, _, _, _ := fs.RasterizeGlyph(large)
	if small.Size != large.Size || a.AlphaAt(0, 0).A <= b.AlphaAt(0, 0).A {
		t.Errorf("the larger radius should leave less ink at the corner of the same box: keys %+v, %+v", small, large)
	}
}

func TestGNOMECaptionGlyphs(t *testing.T) {
	fs := &FontSystem{}
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			size := int(16 * scale)
			var counts [4]int
			for icon := IconGNOMEMinimize; icon <= IconGNOMEClose; icon++ {
				key := CaptionGlyphKey(icon, scale)
				m, x, y, ok := fs.RasterizeGlyph(key)
				if !ok || x != 0 || y != 0 || key.Size != float32(size) || m.Bounds() != image.Rect(0, 0, size, size) {
					t.Fatalf("icon %v: key %+v, mask %v at %d,%d, ok=%t", icon, key, m, x, y, ok)
				}
				var partial bool
				for _, alpha := range m.Pix {
					if alpha > 0 {
						counts[icon-IconGNOMEMinimize]++
						partial = partial || alpha < 255
					}
				}
				if partial != (icon == IconGNOMEClose) {
					t.Errorf("icon %d: partially covered pixels = %v", icon, partial)
				}
				center := m.AlphaAt(size/2, size/2).A
				if (center > 0) != (icon == IconGNOMEClose) {
					t.Errorf("icon %d: center coverage = %d", icon, center)
				}
			}
			if counts[0] == 0 || counts[0] >= counts[2] || counts[2] >= counts[1] {
				t.Errorf("dash, restore and maximize should cover increasing areas: %v", counts)
			}
		})
	}
}
