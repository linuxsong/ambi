package paint

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

var update = flag.Bool("update", false, "rewrite testdata/*.png golden images")

var paintRaceDetector = sync.OnceValue(func() bool {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if (s.Key == "-race" || s.Key == "race") && s.Value == "true" {
				return true
			}
		}
	}
	return false
})

var black = Paint{Color: scene.Color{A: 1}}

// render strokes (or, with st nil, fills) p at scale 1 into a w×h image
// and returns the alpha channel.
func render(t testing.TB, p *Path, st *StrokeStyle, w, h int) *image.RGBA {
	t.Helper()
	cs, ok := Flatten(p, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten rejected the path")
	}
	var s *Shape
	if st != nil {
		s = Stroke(cs, *st, 0.25)
	} else {
		s = FillShape(cs)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := Region(s, scene.Rect{W: float32(w), H: float32(h)})
	if r.Empty() {
		return img
	}
	out := Rasterize(s, r, black)
	for y := range r.Dy() {
		copy(img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):], out.Pix[y*out.Stride:y*out.Stride+r.Dx()*4])
	}
	return img
}

func alpha(img *image.RGBA, x, y int) uint8 { return img.RGBAAt(x, y).A }

func TestFillRect(t *testing.T) {
	p := &Path{}
	p.MoveTo(2, 2)
	p.LineTo(12, 2)
	p.LineTo(12, 8)
	p.LineTo(2, 8)
	p.Close()
	img := render(t, p, nil, 16, 16)
	for y := range 16 {
		for x := range 16 {
			want := uint8(0)
			if x >= 2 && x < 12 && y >= 2 && y < 8 {
				want = 255
			}
			if got := alpha(img, x, y); got != want {
				t.Fatalf("(%d,%d) = %d, want %d", x, y, got, want)
			}
		}
	}
}

func TestFillNonzero(t *testing.T) {
	// Two squares wound the same way overlap filled; an inner square wound
	// the other way cuts a hole.
	p := &Path{}
	sq := func(x0, y0, x1, y1 float32, rev bool) {
		p.MoveTo(x0, y0)
		if rev {
			p.LineTo(x0, y1)
			p.LineTo(x1, y1)
			p.LineTo(x1, y0)
		} else {
			p.LineTo(x1, y0)
			p.LineTo(x1, y1)
			p.LineTo(x0, y1)
		}
		p.Close()
	}
	sq(0, 0, 20, 20, false)
	sq(10, 10, 30, 30, false)
	sq(2, 2, 6, 6, true)
	img := render(t, p, nil, 32, 32)
	for _, c := range []struct {
		x, y int
		want uint8
	}{{15, 15, 255}, {1, 1, 255}, {4, 4, 0}, {25, 25, 255}, {25, 5, 0}} {
		if got := alpha(img, c.x, c.y); got != c.want {
			t.Errorf("(%d,%d) = %d, want %d", c.x, c.y, got, c.want)
		}
	}
}

func renderFill(t testing.TB, p *Path, rule FillRule, w, h int) *image.RGBA {
	t.Helper()
	cs, ok := Flatten(p, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten rejected the path")
	}
	s := FillShapeWithRule(cs, rule)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := Region(s, scene.Rect{W: float32(w), H: float32(h)})
	if r.Empty() {
		return img
	}
	out := Rasterize(s, r, black)
	for y := range r.Dy() {
		copy(img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):], out.Pix[y*out.Stride:y*out.Stride+r.Dx()*4])
	}
	return img
}

func TestFillEvenOdd(t *testing.T) {
	// 1. Concentric rectangles all wound clockwise: FillNonZero stays solid,
	// FillEvenOdd alternates filled / hollow / filled.
	rects := &Path{}
	addRect := func(x0, y0, x1, y1 float32) {
		rects.MoveTo(x0, y0)
		rects.LineTo(x1, y0)
		rects.LineTo(x1, y1)
		rects.LineTo(x0, y1)
		rects.Close()
	}
	addRect(2, 2, 30, 30)
	addRect(8, 8, 24, 24)
	addRect(12, 12, 20, 20)
	nzRect := renderFill(t, rects, FillNonZero, 32, 32)
	eoRect := renderFill(t, rects, FillEvenOdd, 32, 32)
	for _, c := range []struct {
		x, y     int
		nz, want uint8
	}{
		{0, 0, 0, 0},
		{5, 5, 255, 255},
		{10, 10, 255, 0},
		{16, 16, 255, 255},
	} {
		if got := alpha(nzRect, c.x, c.y); got != c.nz {
			t.Errorf("concentric rects nonzero (%d,%d) = %d, want %d", c.x, c.y, got, c.nz)
		}
		if got := alpha(eoRect, c.x, c.y); got != c.want {
			t.Errorf("concentric rects evenodd (%d,%d) = %d, want %d", c.x, c.y, got, c.want)
		}
	}

	// 2. Concentric circles wound the same way: annulus under FillEvenOdd.
	ring := &Path{}
	ring.Arc(32, 32, 24, 0, 2*math.Pi)
	ring.Close()
	ring.Arc(32, 32, 12, 0, 2*math.Pi)
	ring.Close()
	nzRing := renderFill(t, ring, FillNonZero, 64, 64)
	eoRing := renderFill(t, ring, FillEvenOdd, 64, 64)
	if alpha(nzRing, 32, 32) != 255 || alpha(nzRing, 50, 32) != 255 {
		t.Errorf("concentric circles nonzero center=%d ring=%d", alpha(nzRing, 32, 32), alpha(nzRing, 50, 32))
	}
	if alpha(eoRing, 32, 32) != 0 || alpha(eoRing, 50, 32) != 255 || alpha(eoRing, 4, 4) != 0 {
		t.Errorf("concentric circles evenodd center=%d ring=%d outside=%d",
			alpha(eoRing, 32, 32), alpha(eoRing, 50, 32), alpha(eoRing, 4, 4))
	}
	wantArea := math.Pi * (24*24 - 12*12)
	if got := sumAlpha(eoRing); math.Abs(got-wantArea)/wantArea > 0.025 {
		t.Errorf("concentric circles evenodd area = %.1f, want %.1f", got, wantArea)
	}
	partial := 0
	for i := 3; i < len(eoRing.Pix); i += 4 {
		if a := eoRing.Pix[i]; a > 0 && a < 255 {
			partial++
		}
	}
	if partial < 40 {
		t.Errorf("concentric circles evenodd anti-aliased edge pixels = %d, want >= 40", partial)
	}

	// 3. Five-pointed pentagram star: center has winding 2 (filled in nonzero,
	// hollow in even-odd) while all five tips are filled.
	star := &Path{}
	for k := range 5 {
		ang := -math.Pi/2 + float64(k)*4*math.Pi/5
		x, y := float32(32+26*math.Cos(ang)), float32(32+26*math.Sin(ang))
		if k == 0 {
			star.MoveTo(x, y)
		} else {
			star.LineTo(x, y)
		}
	}
	star.Close()
	nzStar := renderFill(t, star, FillNonZero, 64, 64)
	eoStar := renderFill(t, star, FillEvenOdd, 64, 64)
	if alpha(nzStar, 32, 32) != 255 {
		t.Errorf("star nonzero center = %d, want 255", alpha(nzStar, 32, 32))
	}
	if alpha(eoStar, 32, 32) != 0 {
		t.Errorf("star evenodd center = %d, want 0", alpha(eoStar, 32, 32))
	}
	for k := range 5 {
		ang := -math.Pi/2 + float64(k)*2*math.Pi/5
		x, y := int(math.Round(32+20*math.Cos(ang))), int(math.Round(32+20*math.Sin(ang)))
		if got := alpha(eoStar, x, y); got != 255 {
			t.Errorf("star evenodd tip %d (%d,%d) = %d, want 255", k, x, y, got)
		}
	}
	if alpha(eoStar, 2, 2) != 0 {
		t.Errorf("star evenodd outside = %d, want 0", alpha(eoStar, 2, 2))
	}

	// 4. Self-intersecting horizontal bowtie polygon (left and right triangles
	// with opposite winding, closed along x=4 and x=28).
	bowtie := &Path{}
	bowtie.MoveTo(4, 4)
	bowtie.LineTo(28, 28)
	bowtie.LineTo(28, 4)
	bowtie.LineTo(4, 28)
	bowtie.Close()
	eoBowtie := renderFill(t, bowtie, FillEvenOdd, 32, 32)
	for _, c := range []struct {
		x, y int
		want uint8
	}{
		{8, 16, 255},
		{24, 16, 255},
		{16, 8, 0},
		{16, 23, 0},
	} {
		if got := alpha(eoBowtie, c.x, c.y); got != c.want {
			t.Errorf("bowtie evenodd (%d,%d) = %d, want %d", c.x, c.y, got, c.want)
		}
	}
	// Reversing the contour winding yields identical even-odd coverage.
	bowtieRev := &Path{}
	bowtieRev.MoveTo(4, 4)
	bowtieRev.LineTo(4, 28)
	bowtieRev.LineTo(28, 4)
	bowtieRev.LineTo(28, 28)
	bowtieRev.Close()
	eoBowtieRev := renderFill(t, bowtieRev, FillEvenOdd, 32, 32)
	if !slices.Equal(eoBowtie.Pix, eoBowtieRev.Pix) {
		t.Error("bowtie evenodd differs under reversed contour winding")
	}

	// 5. Subpixel anti-aliasing accuracy on an even-odd cutout.
	sub := &Path{}
	sub.MoveTo(2.25, 2.5)
	sub.LineTo(10.75, 2.5)
	sub.LineTo(10.75, 8.25)
	sub.LineTo(2.25, 8.25)
	sub.Close()
	sub.MoveTo(5.5, 4.0)
	sub.LineTo(7.5, 4.0)
	sub.LineTo(7.5, 6.0)
	sub.LineTo(5.5, 6.0)
	sub.Close()
	eoSub := renderFill(t, sub, FillEvenOdd, 14, 12)
	for _, c := range []struct {
		x, y int
		want uint8
	}{
		{2, 4, 191}, // 0.75 * 255
		{10, 4, 191},
		{4, 2, 128}, // 0.50 * 255
		{4, 8, 64},  // 0.25 * 255
		{5, 4, 128}, // left half filled, right half cut out
		{6, 4, 0},   // inside cutout
		{7, 4, 128}, // left half cut out, right half filled
	} {
		got := alpha(eoSub, c.x, c.y)
		if d := int(got) - int(c.want); d < -1 || d > 1 {
			t.Errorf("subpixel evenodd (%d,%d) = %d, want %d±1", c.x, c.y, got, c.want)
		}
	}

	// 6. Full-image pixel accuracy against exact 64x64 even-odd sampling on
	// self-intersecting polygons (including crossing pixels).
	for _, tc := range []struct {
		name string
		p    *Path
		w, h int
	}{
		{"star", star, 64, 64},
		{"bowtie", bowtie, 32, 32},
	} {
		cs, ok := Flatten(tc.p, Transform{Scale: 1}, 0.25)
		if !ok {
			t.Fatalf("%s: flatten failed", tc.name)
		}
		s := FillShapeWithRule(cs, FillEvenOdd)
		img := renderFill(t, tc.p, FillEvenOdd, tc.w, tc.h)
		for y := range tc.h {
			for x := range tc.w {
				got := float64(alpha(img, x, y))
				want := exactCoverageEvenOdd(s, x, y)
				if math.Abs(got-want) > 3 {
					t.Errorf("%s (%d,%d) = %.0f, exact=%.1f", tc.name, x, y, got, want)
				}
			}
		}
	}
}

func TestFillEvenOddSubpixelOverlap(t *testing.T) {
	rect := func(p *Path, x0, y0, x1, y1 float32, cw bool) {
		p.MoveTo(x0, y0)
		if cw {
			p.LineTo(x1, y0)
			p.LineTo(x1, y1)
			p.LineTo(x0, y1)
		} else {
			p.LineTo(x0, y1)
			p.LineTo(x1, y1)
			p.LineTo(x1, y0)
		}
		p.Close()
	}

	// 1. Subpixel overlap: drawing the left half [0, 0.5] x [0, 1] twice with
	// the same winding covers every point in [0, 0.5] with winding 2: FillNonZero
	// counts the union once (~0.5 = 128), while FillEvenOdd treats parity 2 as
	// outside (0).
	doubleLeft := &Path{}
	rect(doubleLeft, 0, 0, 0.5, 1, true)
	rect(doubleLeft, 0, 0, 0.5, 1, true)
	if got := alpha(renderFill(t, doubleLeft, FillNonZero, 1, 1), 0, 0); got != 128 {
		t.Errorf("double left-half nonzero = %d, want 128", got)
	}
	if got := alpha(renderFill(t, doubleLeft, FillEvenOdd, 1, 1), 0, 0); got != 0 {
		t.Errorf("double left-half evenodd = %d, want 0", got)
	}

	full := &Path{}
	rect(full, 0, 0, 1, 1, true)
	if got := alpha(renderFill(t, full, FillEvenOdd, 1, 1), 0, 0); got != 255 {
		t.Errorf("full pixel evenodd = %d, want 255", got)
	}

	// 2. Subpixel cutout inside the same pixel: [0, 0.75] minus [0, 0.25] -> 0.5.
	cutout := &Path{}
	rect(cutout, 0, 0, 0.75, 1, true)
	rect(cutout, 0, 0, 0.25, 1, true)
	if got := alpha(renderFill(t, cutout, FillEvenOdd, 1, 1), 0, 0); got != 128 {
		t.Errorf("subpixel cutout evenodd = %d, want 128", got)
	}

	// 3. Three overlapping same-winding passes of [0, 1/3] -> parity 1, alpha 85.
	triple := &Path{}
	for range 3 {
		rect(triple, 0, 0, float32(1.0/3.0), 1, true)
	}
	if got := alpha(renderFill(t, triple, FillEvenOdd, 1, 1), 0, 0); got < 84 || got > 86 {
		t.Errorf("triple overlap evenodd = %d, want 85±1", got)
	}

	// 4. Adjacent opposite-winding halves inside one pixel: [0, 0.5] CW + [0.5, 1] CCW -> 255.
	opposite := &Path{}
	rect(opposite, 0, 0, 0.5, 1, true)
	rect(opposite, 0.5, 0, 1, 1, false)
	if got := alpha(renderFill(t, opposite, FillEvenOdd, 1, 1), 0, 0); got != 255 {
		t.Errorf("opposite-winding halves evenodd = %d, want 255", got)
	}

	// 5. Thin horizontal subpixel strip [0, 1] x [0, 0.03] -> alpha ~8.
	strip := &Path{}
	rect(strip, 0, 0, 1, 0.03, true)
	if got := alpha(renderFill(t, strip, FillEvenOdd, 1, 1), 0, 0); got < 7 || got > 9 {
		t.Errorf("thin strip evenodd = %d, want 8±1", got)
	}

	// 6. Clipped overlap extending beyond x < 0: [-5, 0.5] x [0, 1] drawn twice -> 0.
	clippedDouble := &Path{}
	rect(clippedDouble, -5, 0, 0.5, 1, true)
	rect(clippedDouble, -5, 0, 0.5, 1, true)
	cs, ok := Flatten(clippedDouble, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten failed")
	}
	out := Rasterize(FillShapeWithRule(cs, FillEvenOdd), image.Rect(0, 0, 1, 1), black)
	if got := alpha(out, 0, 0); got != 0 {
		t.Errorf("clipped double overlap evenodd = %d, want 0", got)
	}

	// 7. Many overlapping/crossing edges on the same scanline (> 24 slab edges
	// and > 16 distinct y-breakpoints) to exercise fallback sorting paths.
	many := &Path{}
	for i := range 20 {
		x0 := float32(i)*1.2 + 0.1
		x1 := x0 + 0.6
		y0 := float32(i) * 0.02
		y1 := float32(1) - float32(i)*0.02
		if i%2 == 0 {
			rect(many, x0, y0, x1, y1, true)
		} else {
			many.MoveTo(x0, y0)
			many.LineTo(x1, y1)
			many.LineTo(x1, y0)
			many.LineTo(x0, y1)
			many.Close()
		}
	}
	csMany, ok := Flatten(many, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten failed")
	}
	sMany := FillShapeWithRule(csMany, FillEvenOdd)
	imgMany := renderFill(t, many, FillEvenOdd, 28, 1)
	for x := range 28 {
		got := float64(alpha(imgMany, x, 0))
		want := exactCoverageEvenOdd(sMany, x, 0)
		// exactCoverageEvenOdd uses discrete 64x64 point sampling; allow ±4.
		if math.Abs(got-want) > 4 {
			t.Errorf("many edges (%d,0) = %.0f, exact=%.1f", x, got, want)
		}
	}
}

func hline(x0, x1, y float32) *Path {
	p := &Path{}
	p.MoveTo(x0, y)
	p.LineTo(x1, y)
	return p
}

func TestCaps(t *testing.T) {
	for _, c := range []struct {
		cap        Cap
		left, edge uint8 // alpha at x=1 (outside a butt end) and x=2 (first inside)
	}{
		{CapButt, 0, 255},
		{CapSquare, 255, 255},
	} {
		img := render(t, hline(2, 8, 5), &StrokeStyle{Width: 2, Cap: c.cap}, 12, 10)
		if got := alpha(img, 1, 4); got != c.left {
			t.Errorf("cap %d: alpha(1,4) = %d, want %d", c.cap, got, c.left)
		}
		if got := alpha(img, 2, 5); got != c.edge {
			t.Errorf("cap %d: alpha(2,5) = %d, want %d", c.cap, got, c.edge)
		}
		if got := alpha(img, 5, 3); got != 0 {
			t.Errorf("cap %d: above the line alpha = %d", c.cap, got)
		}
	}
	// A round cap half covers the pixel beyond the end.
	img := render(t, hline(2, 8, 5), &StrokeStyle{Width: 2, Cap: CapRound}, 12, 10)
	if a := alpha(img, 1, 4); a < 60 || a > 200 {
		t.Errorf("round cap alpha(1,4) = %d, want partial", a)
	}
	if a := alpha(img, 0, 4); a != 0 {
		t.Errorf("round cap reaches x=0: %d", a)
	}
}

func TestJoins(t *testing.T) {
	render := func(join Join) *image.RGBA {
		p := &Path{}
		p.MoveTo(2, 10)
		p.LineTo(10, 10)
		p.LineTo(10, 2)
		return renderT(t, p, &StrokeStyle{Width: 4, Join: join}, 16, 16)
	}
	// The outer corner square is (10..12, 10..12).
	if a := alpha(render(JoinMiter), 11, 11); a != 255 {
		t.Errorf("miter corner = %d, want 255", a)
	}
	if a := alpha(render(JoinBevel), 11, 11); a != 0 {
		t.Errorf("bevel corner = %d, want 0", a)
	}
	if a := alpha(render(JoinBevel), 10, 10); a != 255 {
		t.Errorf("bevel inner corner pixel = %d, want 255", a)
	}
	if a := alpha(render(JoinRound), 11, 11); a < 30 || a > 200 {
		t.Errorf("round corner = %d, want partial", a)
	}
}

func renderT(t *testing.T, p *Path, st *StrokeStyle, w, h int) *image.RGBA {
	return render(t, p, st, w, h)
}

func TestMiterLimit(t *testing.T) {
	// A 10 degree spike: the miter would reach about 23 px past the tip;
	// past the limit it is beveled.
	p := &Path{}
	a := 5 * math.Pi / 180
	p.MoveTo(float32(10+40*math.Cos(a)), float32(30-40*math.Sin(a)))
	p.LineTo(10, 30)
	p.LineTo(float32(10+40*math.Cos(a)), float32(30+40*math.Sin(a)))
	img := renderT(t, p, &StrokeStyle{Width: 4, Join: JoinMiter}, 60, 60)
	if got := alpha(img, 5, 30); got != 0 {
		t.Errorf("beyond the beveled tip alpha = %d", got)
	}
	if got := alpha(img, 11, 30); got != 255 {
		t.Errorf("at the tip alpha = %d", got)
	}
}

func TestDash(t *testing.T) {
	img := renderT(t, hline(0, 24, 5), &StrokeStyle{Width: 2, Dash: []float64{4, 4}}, 26, 10)
	for x := range 24 {
		want := uint8(255)
		if x%8 >= 4 {
			want = 0
		}
		if got := alpha(img, x, 5); got != want {
			t.Errorf("x=%d alpha %d want %d", x, got, want)
		}
	}
	// Odd patterns repeat: [3] is [3, 3].
	img = renderT(t, hline(0, 24, 5), &StrokeStyle{Width: 2, Dash: []float64{3}}, 26, 10)
	if alpha(img, 1, 5) != 255 || alpha(img, 4, 5) != 0 || alpha(img, 7, 5) != 255 {
		t.Errorf("odd dash pattern: %d %d %d", alpha(img, 1, 5), alpha(img, 4, 5), alpha(img, 7, 5))
	}
	// Invalid patterns draw solid.
	for _, d := range [][]float64{{0, 0}, {-1, 2}, {math.Inf(1), 1}, {math.NaN()}} {
		img = renderT(t, hline(0, 24, 5), &StrokeStyle{Width: 2, Dash: d}, 26, 10)
		if alpha(img, 5, 5) != 255 || alpha(img, 13, 5) != 255 {
			t.Errorf("dash %v should be solid", d)
		}
	}
	// A pattern far too fine for the line also draws solid (bounded work).
	img = renderT(t, hline(0, 24, 5), &StrokeStyle{Width: 2, Dash: []float64{1e-6, 1e-6}}, 26, 10)
	if alpha(img, 5, 5) != 255 {
		t.Error("too fine dash pattern should be solid")
	}
	// Dashes follow corners: a square of side 8 dashed [4, 4] starting at a
	// corner covers both sides of every other corner.
	p := &Path{}
	p.MoveTo(4, 4)
	p.LineTo(12, 4)
	p.LineTo(12, 12)
	p.LineTo(4, 12)
	p.Close()
	img = renderT(t, p, &StrokeStyle{Width: 2, Dash: []float64{4, 4}, Cap: CapButt}, 16, 16)
	// Side one: dash on x 4..8, gap 8..12; side two: dash y 4..8, gap 8..12.
	if alpha(img, 5, 4) != 255 || alpha(img, 9, 4) != 0 || alpha(img, 12, 6) != 255 || alpha(img, 12, 10) != 0 {
		t.Errorf("dashed square: %d %d %d %d", alpha(img, 5, 4), alpha(img, 9, 4), alpha(img, 12, 6), alpha(img, 12, 10))
	}
}

func TestZeroLengthSubpath(t *testing.T) {
	dot := func(c Cap) *image.RGBA {
		p := &Path{}
		p.MoveTo(5, 5)
		p.LineTo(5, 5)
		return renderT(t, p, &StrokeStyle{Width: 4, Cap: c}, 10, 10)
	}
	if a := alpha(dot(CapButt), 5, 5); a != 0 {
		t.Errorf("butt dot = %d", a)
	}
	if a := alpha(dot(CapSquare), 3, 3); a != 255 {
		t.Errorf("square dot = %d", a)
	}
	if a := alpha(dot(CapRound), 5, 5); a != 255 {
		t.Errorf("round dot = %d", a)
	}
	// A lone MoveTo draws nothing whatever the cap.
	p := &Path{}
	p.MoveTo(5, 5)
	if a := alpha(renderT(t, p, &StrokeStyle{Width: 4, Cap: CapRound}, 10, 10), 5, 5); a != 0 {
		t.Errorf("lone MoveTo = %d", a)
	}
}

func sumAlpha(img *image.RGBA) float64 {
	var s float64
	for i := 3; i < len(img.Pix); i += 4 {
		s += float64(img.Pix[i]) / 255
	}
	return s
}

func TestArc(t *testing.T) {
	p := &Path{}
	p.Arc(32, 32, 20, 0, 2*math.Pi)
	p.Close()
	img := renderT(t, p, nil, 64, 64)
	// Chords sag up to 0.25 px inside the circle: about 2% of this area.
	if got, want := sumAlpha(img), math.Pi*400; math.Abs(got-want)/want > 0.025 {
		t.Errorf("disc area %.1f, want %.1f", got, want)
	}
	// Half a turn clockwise from 0 covers the lower half (y down).
	p = &Path{}
	p.MoveTo(32, 32)
	p.Arc(32, 32, 20, 0, math.Pi)
	p.Close()
	img = renderT(t, p, nil, 64, 64)
	if alpha(img, 32, 42) != 255 || alpha(img, 32, 22) != 0 {
		t.Errorf("half disc: below %d above %d", alpha(img, 32, 42), alpha(img, 32, 22))
	}
	// A negative sweep goes the other way.
	p = &Path{}
	p.MoveTo(32, 32)
	p.Arc(32, 32, 20, 0, -math.Pi)
	p.Close()
	img = renderT(t, p, nil, 64, 64)
	if alpha(img, 32, 42) != 0 || alpha(img, 32, 22) != 255 {
		t.Errorf("negative sweep: below %d above %d", alpha(img, 32, 42), alpha(img, 32, 22))
	}
	// A stroked ring: the stroke is on the circle, the center is empty.
	p = &Path{}
	p.Arc(32, 32, 20, 0, 2*math.Pi)
	p.Close()
	img = renderT(t, p, &StrokeStyle{Width: 4}, 64, 64)
	if alpha(img, 52, 32) != 255 || alpha(img, 32, 32) != 0 || alpha(img, 32, 13) != 255 {
		t.Errorf("ring: %d %d %d", alpha(img, 52, 32), alpha(img, 32, 32), alpha(img, 32, 13))
	}
}

func TestCurvesFlattenWithinTolerance(t *testing.T) {
	p := &Path{}
	p.MoveTo(0, 0)
	p.CubicTo(0, 100, 100, 100, 100, 0)
	cs, ok := Flatten(p, Transform{Scale: 2}, 0.25)
	if !ok || len(cs) != 1 {
		t.Fatal(cs, ok)
	}
	pts := cs[0].Pts
	// Every chord midpoint is within tolerance of the true curve point at
	// the midpoint parameter (uniform steps).
	n := len(pts) - 1
	for i := range n {
		tt := (float64(i) + 0.5) / float64(n)
		u := 1 - tt
		y := 2 * (3*u*u*tt*100 + 3*u*tt*tt*100)
		mid := (pts[i].Y + pts[i+1].Y) / 2
		if math.Abs(mid-y) > 0.25 {
			t.Fatalf("segment %d of %d off by %.3f", i, n, math.Abs(mid-y))
		}
	}
	if n > 200 {
		t.Errorf("too many segments: %d", n)
	}
	q := &Path{}
	q.MoveTo(0, 0)
	q.QuadTo(50, 100, 100, 0)
	cs, _ = Flatten(q, Transform{Scale: 1}, 0.25)
	if last := cs[0].Pts[len(cs[0].Pts)-1]; last != (Pt{100, 0}) {
		t.Errorf("quad ends at %v", last)
	}
}

func TestLineWidthExtremes(t *testing.T) {
	// A hairline is faint but present.
	img := renderT(t, hline(0, 20, 5.5), &StrokeStyle{Width: 0.1}, 20, 10)
	if a := alpha(img, 10, 5); a == 0 || a > 60 {
		t.Errorf("hairline alpha = %d", a)
	}
	// A huge width covers the whole region without blowing up.
	start := time.Now()
	img = renderT(t, hline(0, 20, 5), &StrokeStyle{Width: 1e6, Join: JoinRound, Cap: CapRound}, 64, 64)
	if a := alpha(img, 63, 63); a != 255 {
		t.Errorf("huge width corner alpha = %d", a)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("huge width took %v", d)
	}
	// Non-positive and non-finite widths draw nothing.
	for _, w := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		cs, _ := Flatten(hline(0, 20, 5), Transform{Scale: 1}, 0.25)
		if s := Stroke(cs, StrokeStyle{Width: w}, 0.25); len(s.Pts) != 0 {
			t.Errorf("width %v produced %d points", w, len(s.Pts))
		}
	}
}

func TestInvalidAndHugeCoordinates(t *testing.T) {
	for _, bad := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		p := &Path{}
		p.MoveTo(0, 0)
		p.LineTo(bad, 5)
		if _, ok := Flatten(p, Transform{Scale: 1}, 0.25); ok {
			t.Errorf("LineTo(%v) accepted", bad)
		}
		p = &Path{}
		p.Arc(0, 0, bad, 0, 1)
		if _, ok := Flatten(p, Transform{Scale: 1}, 0.25); ok {
			t.Errorf("Arc radius %v accepted", bad)
		}
		p = &Path{}
		p.MoveTo(0, 0)
		p.CubicTo(1, 1, bad, 2, 3, 3)
		if _, ok := Flatten(p, Transform{Scale: 1}, 0.25); ok {
			t.Errorf("CubicTo control %v accepted", bad)
		}
	}
	// Huge but finite coordinates are clipped: a line across the float32
	// range draws its visible part quickly into a region the size of the
	// clip.
	start := time.Now()
	img := renderT(t, hline(-3e38, 3e38, 5), &StrokeStyle{Width: 2}, 100, 10)
	if alpha(img, 50, 4) != 255 || alpha(img, 50, 5) != 255 || alpha(img, 50, 7) != 0 {
		t.Errorf("huge line: %d %d %d", alpha(img, 50, 4), alpha(img, 50, 5), alpha(img, 50, 7))
	}
	p := &Path{}
	p.Arc(0, 0, 3e38, 0, 1)
	p.MoveTo(1, 1)
	p.CubicTo(-3e38, 3e38, 3e38, -3e38, 9, 9)
	cs, ok := Flatten(p, Transform{Scale: 2}, 0.25)
	if !ok {
		t.Fatal("finite huge path rejected")
	}
	s := Stroke(cs, StrokeStyle{Width: 3, Join: JoinRound}, 0.25)
	r := Region(s, scene.Rect{W: 100, H: 100})
	if r.Dx() > 100 || r.Dy() > 100 {
		t.Errorf("region %v exceeds the clip", r)
	}
	Rasterize(s, r, black)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("huge coordinates took %v", d)
	}
	// Regions larger than MaxSize are not rasterized.
	if img := Rasterize(s, image.Rect(0, 0, MaxSize+1, 10), black); img != nil {
		t.Error("oversized region rasterized")
	}
}

func TestGradient(t *testing.T) {
	p := &Path{}
	p.MoveTo(0, 0)
	p.LineTo(100, 0)
	p.LineTo(100, 4)
	p.LineTo(0, 4)
	p.Close()
	cs, _ := Flatten(p, Transform{Scale: 1}, 0.25)
	s := FillShape(cs)
	r := Region(s, scene.Rect{W: 200, H: 200})
	g := &Gradient{X0: 0, X1: 100, Stops: []Stop{{1, scene.Color{R: 1, G: 1, B: 1, A: 1}}, {0, scene.Color{A: 1}}}}
	img := Rasterize(s, r, Paint{Gradient: g})
	prev := -1
	for x := range 100 {
		c := img.RGBAAt(x, 2)
		if c.A != 255 || c.R != c.G || int(c.R) < prev {
			t.Fatalf("x=%d: %v (prev %d)", x, c, prev)
		}
		prev = int(c.R)
	}
	if c := img.RGBAAt(0, 2); c.R > 3 {
		t.Errorf("start %v", c)
	}
	if c := img.RGBAAt(99, 2); c.R < 252 {
		t.Errorf("end %v", c)
	}
	if c := img.RGBAAt(50, 2); c.R < 125 || c.R > 130 {
		t.Errorf("middle %v", c)
	}
	// Fading to transparent interpolates premultiplied: no dark fringe.
	g = &Gradient{X0: 0, X1: 100, Stops: []Stop{{0, scene.Color{R: 1, A: 1}}, {1, scene.Color{R: 1}}}}
	img = Rasterize(s, r, Paint{Gradient: g})
	if c := img.RGBAAt(50, 2); c.R != c.A || c.A < 125 || c.A > 130 {
		t.Errorf("fade middle %v", c)
	}
	// Arbitrary stop counts are supported; a degenerate line uses the last color.
	g = &Gradient{X0: 5, Y0: 5, X1: 5, Y1: 5, Stops: []Stop{{0, scene.Color{A: 1}}, {1, scene.Color{G: 1, A: 1}}}}
	img = Rasterize(s, r, Paint{Gradient: g})
	if c := img.RGBAAt(10, 2); c.G != 255 {
		t.Errorf("degenerate gradient %v", c)
	}
}

func TestOperationKey(t *testing.T) {
	path := func(dx float32) *Path {
		p := &Path{}
		p.MoveTo(10.3+dx, 10.7)
		p.LineTo(40.3+dx, 20.1)
		p.CubicTo(50+dx, 30, 20+dx, 40, 15.5+dx, 33)
		p.Arc(30+dx, 30, 5, 0, 2)
		return p
	}
	clip := scene.Rect{X: -1000, Y: -1000, W: 4000, H: 4000}
	op := func(dx float32, st *StrokeStyle, pt Paint) (*Operation, image.Rectangle) {
		o := &Operation{Path: path(dx), Transform: Transform{Scale: 2, DX: 0.37}, Stroke: st, Paint: pt, Tolerance: 0.25}
		lo, hi, ok := o.Bounds()
		if !ok {
			t.Fatal("no bounds")
		}
		return o, BoxRegion(lo, hi, clip)
	}
	st := &StrokeStyle{Width: 3}
	o0, r0 := op(0, st, black)
	o1, r1 := op(7, st, black) // 14 physical px
	k0 := o0.Key(r0)
	if o1.Key(r1) != k0 {
		t.Errorf("whole-pixel move changed the key")
	}
	if r1.Min.X-r0.Min.X != 14 {
		t.Errorf("regions %v %v", r0, r1)
	}
	if o, r := op(0.25, st, black); o.Key(r) == k0 {
		t.Error("subpixel move kept the key")
	}
	if o0.Key(r0.Inset(1)) == k0 {
		t.Error("region change kept the key")
	}
	if o0.Key(r0.Add(image.Pt(1, 0))) == k0 {
		t.Error("region move kept the key")
	}
	red := Paint{Color: scene.Color{R: 1, A: 1}}
	g := &Gradient{X1: 10, Stops: []Stop{{0, scene.Color{A: 1}}}}
	for name, o := range map[string]*Operation{
		"color":     {Path: o0.Path, Transform: o0.Transform, Stroke: st, Paint: red, Tolerance: 0.25},
		"gradient":  {Path: o0.Path, Transform: o0.Transform, Stroke: st, Paint: Paint{Gradient: g}, Tolerance: 0.25},
		"fill":      {Path: o0.Path, Transform: o0.Transform, Paint: black, Tolerance: 0.25},
		"width":     {Path: o0.Path, Transform: o0.Transform, Stroke: &StrokeStyle{Width: 3.5}, Paint: black, Tolerance: 0.25},
		"join":      {Path: o0.Path, Transform: o0.Transform, Stroke: &StrokeStyle{Width: 3, Join: JoinRound}, Paint: black, Tolerance: 0.25},
		"cap":       {Path: o0.Path, Transform: o0.Transform, Stroke: &StrokeStyle{Width: 3, Cap: CapSquare}, Paint: black, Tolerance: 0.25},
		"dash":      {Path: o0.Path, Transform: o0.Transform, Stroke: &StrokeStyle{Width: 3, Dash: []float64{4, 2}}, Paint: black, Tolerance: 0.25},
		"tolerance": {Path: o0.Path, Transform: o0.Transform, Stroke: st, Paint: black, Tolerance: 0.5},
	} {
		if o.Key(r0) == k0 {
			t.Errorf("%s change kept the key", name)
		}
	}
	// Equal keys promise equal pixels.
	s0, _ := o0.Shape()
	s1, _ := o1.Shape()
	a, b := Rasterize(s0, r0, black), Rasterize(s1, r1, black)
	if string(a.Pix) != string(b.Pix) {
		t.Error("operations with equal keys rasterize differently")
	}
}

// TestOperationBounds checks that Bounds contains the outline Shape
// computes, for every join and cap, dashes, curves and arcs, and that it
// rejects what draws nothing.
func TestOperationBounds(t *testing.T) {
	sharp := &Path{}
	sharp.MoveTo(0, 0)
	sharp.LineTo(40, 3)
	sharp.LineTo(0, 6) // a miter just under the limit would reach far right
	sharp.CubicTo(-30, 40, 50, 60, 10, 20)
	sharp.QuadTo(-20, -15, 5, -30)
	sharp.Arc(20, -20, 9, 1, 5.5)
	sharp.Close()
	tr := Transform{Scale: 2, DX: 3.3, DY: -1.7}
	check := func(name string, o *Operation) {
		t.Helper()
		lo, hi, ok := o.Bounds()
		if !ok {
			t.Fatalf("%s: no bounds", name)
		}
		s, ok := o.Shape()
		if !ok {
			t.Fatalf("%s: no shape", name)
		}
		slo, shi, ok := s.Bounds()
		if !ok {
			t.Fatalf("%s: empty shape", name)
		}
		if slo.X < lo.X || slo.Y < lo.Y || shi.X > hi.X || shi.Y > hi.Y {
			t.Errorf("%s: outline %v-%v outside bounds %v-%v", name, slo, shi, lo, hi)
		}
	}
	check("fill", &Operation{Path: sharp, Transform: tr, Paint: black, Tolerance: 0.25})
	for _, j := range []Join{JoinMiter, JoinRound, JoinBevel} {
		for _, c := range []Cap{CapButt, CapRound, CapSquare} {
			for _, dash := range [][]float64{nil, {7, 3}} {
				st := &StrokeStyle{Width: 9, Join: j, Cap: c, Dash: dash}
				check(fmt.Sprintf("join %d cap %d dash %v", j, c, dash), &Operation{Path: sharp, Transform: tr, Stroke: st, Paint: black, Tolerance: 0.25})
			}
		}
	}
	for _, angle := range []float64{0.3, 0.26, 0.2, 0.1} {
		// Miters between MiterLimit and just past it.
		p := &Path{}
		p.MoveTo(0, 0)
		p.LineTo(100, 0)
		p.LineTo(float32(100-100*math.Cos(angle)), float32(100*math.Sin(angle)))
		check(fmt.Sprintf("miter %.2f", angle), &Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 10}, Paint: black, Tolerance: 0.25})
	}
	none := []*Operation{
		{Path: &Path{}, Transform: tr, Paint: black},
		{Path: sharp, Transform: tr, Stroke: &StrokeStyle{}, Paint: black},
		{Path: sharp, Transform: tr, Stroke: &StrokeStyle{Width: math.Inf(1)}, Paint: black},
		{Path: sharp, Transform: Transform{Scale: math.NaN()}, Paint: black},
	}
	nan := &Path{}
	nan.MoveTo(0, 0)
	nan.LineTo(float32(math.NaN()), 1)
	bad := &Path{}
	bad.Arc(0, 0, 3, 0, float32(math.Inf(1)))
	none = append(none, &Operation{Path: nan, Transform: tr, Paint: black}, &Operation{Path: bad, Transform: tr, Paint: black})
	for i, o := range none {
		if _, _, ok := o.Bounds(); ok {
			t.Errorf("operation %d has bounds", i)
		}
	}
}

// tileCase is a shape for the tile tests: its tile region and outline.
func tileCase(t *testing.T, o *Operation) (image.Rectangle, *Shape) {
	t.Helper()
	lo, hi, ok := o.Bounds()
	if !ok {
		t.Fatal("no bounds")
	}
	r, ok := TileRegion(lo, hi)
	if !ok {
		t.Fatal("no tile region")
	}
	s, ok := o.Shape()
	if !ok {
		t.Fatal("no shape")
	}
	return r, s
}

// composeTiles draws the tiles meeting r into into and returns how many
// it rasterized.
func composeTiles(tl *Tiles, r image.Rectangle, into *image.Alpha) int {
	return tl.Draw(r, func(_ int, at image.Point, m *image.Alpha) { copyAlpha(into, at, m) })
}

func copyAlpha(into *image.Alpha, at image.Point, m *image.Alpha) {
	for y := range m.Rect.Dy() {
		i := into.PixOffset(at.X, at.Y+y)
		copy(into.Pix[i:i+m.Rect.Dx()], m.Pix[y*m.Stride:])
	}
}

// TestTilesMatchRasterize checks that tiles add up to the coverage of the
// whole region rasterized at once, that a tile does not depend on the
// order tiles are drawn in, and that each tile is rasterized once.
func TestTilesMatchRasterize(t *testing.T) {
	curve := &Path{}
	curve.MoveTo(3.3, 5.7)
	curve.CubicTo(400, -50, -100, 700, 620.5, 610.25)
	diag := &Path{}
	diag.MoveTo(0, 0)
	diag.LineTo(800, 700)
	blob := &Path{}
	blob.MoveTo(10, 10)
	blob.LineTo(500, 40)
	blob.LineTo(260, 470)
	blob.LineTo(240, 120)
	blob.Close()
	ring := &Path{}
	ring.Arc(300, 300, 280, 0, 2*math.Pi)
	ring.Arc(300, 300, 120, 0, -2*math.Pi)
	// Small enough for the whole region to rasterize with fixed point
	// math too: wider rasters switch to floating point math, which drifts
	// by tens of levels far from the left edge.
	tr := Transform{Scale: 0.5, DX: 17.25, DY: -9.5}
	ops := map[string]*Operation{
		"curve":      {Path: curve, Transform: tr, Stroke: &StrokeStyle{Width: 2.4}, Tolerance: 0.25},
		"wide":       {Path: curve, Transform: tr, Stroke: &StrokeStyle{Width: 100, Join: JoinRound, Cap: CapRound}, Tolerance: 0.25},
		"dashed":     {Path: diag, Transform: tr, Stroke: &StrokeStyle{Width: 3, Dash: []float64{9, 5}}, Tolerance: 0.25},
		"fill":       {Path: blob, Transform: tr, Tolerance: 0.25},
		"ring":       {Path: ring, Transform: tr, Tolerance: 0.25},
		"ring miter": {Path: ring, Transform: tr, Stroke: &StrokeStyle{Width: 20}, Tolerance: 0.25},
	}
	for name, o := range ops {
		region, s := tileCase(t, o)
		full := new(scratch).coverage(s, nil, region.Min.X, region.Min.Y, region.Dx(), region.Dy())
		whole, parts := NewTiles(s, region), NewTiles(s, region)
		got, again := image.NewAlpha(region), image.NewAlpha(region)
		if n := composeTiles(whole, region, got); n == 0 {
			t.Fatalf("%s: no tiles drawn", name)
		}
		// Parts in another order: a window in the middle, then everything.
		part := image.Rect(region.Min.X+region.Dx()/3, region.Min.Y+region.Dy()/4, region.Max.X-region.Dx()/5, region.Max.Y-region.Dy()/3)
		first := composeTiles(parts, part, again)
		if !slices.Equal(got.Pix, image.NewAlpha(region).Pix) && first == 0 {
			t.Errorf("%s: the window drew nothing", name)
		}
		n := 0
		rest := parts.Draw(region, func(i int, at image.Point, m *image.Alpha) {
			n++
			copyAlpha(again, at, m)
		})
		if first+rest != parts.Touched() {
			t.Errorf("%s: rasterized %d+%d tiles, touched %d", name, first, rest, parts.Touched())
		}
		if !slices.Equal(got.Pix, again.Pix) {
			t.Errorf("%s: tiles depend on the order they are drawn in", name)
		}
		if parts.Draw(region, func(int, image.Point, *image.Alpha) {}) != 0 {
			t.Errorf("%s: drawing again rasterized tiles", name)
		}
		var touched int
		for k := 0; k < len(parts.rows)-1; k++ {
			for _, sp := range parts.spans[parts.rows[k]:parts.rows[k+1]] {
				touched += int(sp.c1 - sp.c0 + 1)
			}
		}
		if touched != parts.Touched() {
			t.Errorf("%s: spans hold %d tiles, Touched %d", name, touched, parts.Touched())
		}
		if full.Rect.Dx() > 512 || full.Rect.Dy() > 512 {
			t.Fatalf("%s: region %v too large for fixed point math", name, region)
		}
		// Tiles and the whole region round differently. Where they differ
		// by more than a little, the tile must be the closer to the exact
		// coverage. (The whole region drifts: fixed point interiors at 251,
		// floating point by tens of levels on wider rasters.) Pixels where
		// overlapping stroke pieces add up their edges are off in both.
		ink, off := 0, 0
		for y := range region.Dy() {
			for x := range region.Dx() {
				w, g := float64(full.Pix[y*full.Stride+x]), float64(got.Pix[y*got.Stride+x])
				if w > 0 {
					ink++
				}
				if math.Abs(w-g) <= 4 {
					continue
				}
				if e := exactCoverage(s, region.Min.X+x, region.Min.Y+y); math.Abs(w-e) <= 8 && math.Abs(g-e) > math.Abs(w-e)+2 {
					t.Logf("%s: %d,%d: whole region %v, tile %v, exact %.1f", name, x, y, w, g, e)
					off++
				}
			}
		}
		if ink == 0 || off > 0 {
			t.Errorf("%s: %d of %d inked pixels differ", name, off, ink)
		}
		if parts.shape != nil || parts.boxes != nil {
			t.Errorf("%s: shape kept after rasterizing every tile", name)
		}
	}
	// A thin diagonal touches about three tiles a row, not its bounding box.
	region, s := tileCase(t, ops["dashed"])
	tl := NewTiles(s, region)
	rows := ceilDiv(region.Dy())
	if box := rows * ceilDiv(region.Dx()); tl.Touched() > 3*rows || tl.Touched() > box/3 {
		t.Errorf("diagonal touches %d tiles, %d rows, box %d", tl.Touched(), rows, box)
	}
}

// exactCoverage samples the coverage of pixel x, y of s on a 64 by 64 grid,
// with the nonzero rule, in levels.
func exactCoverage(s *Shape, x, y int) float64 {
	n := 0
	for i := range 64 {
		for j := range 64 {
			px, py := float64(x)+(float64(i)+0.5)/64, float64(y)+(float64(j)+0.5)/64
			wind := 0
			for k := range s.Polygons() {
				poly := s.Polygon(k)
				for e := range poly {
					a, b := poly[e], poly[(e+1)%len(poly)]
					cross := (b.X-a.X)*(py-a.Y) - (px-a.X)*(b.Y-a.Y)
					if a.Y <= py && b.Y > py && cross > 0 {
						wind++
					} else if a.Y > py && b.Y <= py && cross < 0 {
						wind--
					}
				}
			}
			if wind != 0 {
				n++
			}
		}
	}
	return float64(n) / 4096 * 255
}

func TestTileRegion(t *testing.T) {
	if r, ok := TileRegion(Pt{-0.5, 2.25}, Pt{100.1, 3}); !ok || r != image.Rect(-1, 2, 101, 3) {
		t.Errorf("region %v %v", r, ok)
	}
	for _, hi := range []Pt{{maxTileSpan*TileSize + 1, 1}, {1, math.Inf(1)}, {math.NaN(), 1}} {
		if _, ok := TileRegion(Pt{}, hi); ok {
			t.Errorf("TileRegion to %v ok", hi)
		}
	}
	if _, ok := TileRegion(Pt{1e15, 0}, Pt{1e15 + 1, 1}); ok {
		t.Error("far region ok")
	}
}

func TestCoverageKey(t *testing.T) {
	p := hline(1, 90, 5)
	st := &StrokeStyle{Width: 3}
	r := image.Rect(0, 0, 100, 10)
	a := &Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: st, Paint: Paint{Color: scene.Color{R: 1, A: 1}}, Tolerance: 0.25}
	b := *a
	b.Paint = Paint{Color: scene.Color{B: 1, A: 0.5}}
	if a.CoverageKey(r) != b.CoverageKey(r) {
		t.Error("coverage key depends on color")
	}
	if a.Key(r) == b.Key(r) || a.Key(r) == a.CoverageKey(r) {
		t.Error("key ignores color or equals the coverage key")
	}
	c := *a
	c.Stroke = &StrokeStyle{Width: 4}
	if a.CoverageKey(r) == c.CoverageKey(r) {
		t.Error("coverage key ignores the width")
	}
	if TileKey(1, 0) == TileKey(1, 1) || TileKey(1, 0) == TileKey(2, 0) {
		t.Error("tile keys collide")
	}
}

func TestFillRuleCacheKeys(t *testing.T) {
	p := &Path{}
	p.MoveTo(4, 4)
	p.LineTo(44, 4)
	p.LineTo(44, 44)
	p.LineTo(4, 44)
	p.Close()
	p.MoveTo(14, 14)
	p.LineTo(34, 14)
	p.LineTo(34, 34)
	p.LineTo(14, 34)
	p.Close()
	r := image.Rect(0, 0, 50, 50)
	nz := &Operation{Path: p, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: black, Tolerance: 0.25}
	eo := &Operation{Path: p, Transform: Transform{Scale: 1}, FillRule: FillEvenOdd, Paint: black, Tolerance: 0.25}
	if nz.Key(r) == eo.Key(r) {
		t.Error("Operation.Key collided across FillNonZero and FillEvenOdd")
	}
	if nz.CoverageKey(r) == eo.CoverageKey(r) {
		t.Error("Operation.CoverageKey collided across FillNonZero and FillEvenOdd")
	}
	// Changing paint color changes Key but preserves CoverageKey for FillEvenOdd.
	eoRed := *eo
	eoRed.Paint = Paint{Color: scene.Color{R: 1, A: 1}}
	if eo.CoverageKey(r) != eoRed.CoverageKey(r) {
		t.Error("FillEvenOdd CoverageKey depends on color")
	}
	if eo.Key(r) == eoRed.Key(r) {
		t.Error("FillEvenOdd Key ignores color")
	}
	// Whole-pixel translation preserves FillEvenOdd Key and CoverageKey.
	eoMoved := *eo
	eoMoved.Transform = Transform{Scale: 1, DX: 12, DY: -7}
	rMoved := r.Add(image.Pt(12, -7))
	if eo.Key(r) != eoMoved.Key(rMoved) || eo.CoverageKey(r) != eoMoved.CoverageKey(rMoved) {
		t.Error("whole-pixel move changed FillEvenOdd key")
	}
	// Operation.Shape propagates FillRule for fills and uses FillNonZero for strokes.
	sEO, ok := eo.Shape()
	if !ok || sEO.FillRule != FillEvenOdd {
		t.Fatalf("eo.Shape() = (%v, %v), want FillEvenOdd", sEO, ok)
	}
	st := &StrokeStyle{Width: 3}
	stNZ := &Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: st, FillRule: FillNonZero, Paint: black, Tolerance: 0.25}
	stEO := &Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: st, FillRule: FillEvenOdd, Paint: black, Tolerance: 0.25}
	sStroke, ok := stEO.Shape()
	if !ok || sStroke.FillRule != FillNonZero {
		t.Fatalf("stroked Shape FillRule = %v, want FillNonZero", sStroke.FillRule)
	}
	if stNZ.Key(r) != stEO.Key(r) || stNZ.CoverageKey(r) != stEO.CoverageKey(r) {
		t.Error("stroked operation keys should ignore FillRule")
	}
}

func TestTilesEvenOddMatchRasterize(t *testing.T) {
	// Same-winding concentric rings large enough to leave an entirely interior
	// hollow tile (testing left-edge carry-in and even-odd cancellation across
	// clipped tile edges).
	ring := &Path{}
	ring.Arc(130, 130, 115, 0, 2*math.Pi)
	ring.Close()
	ring.Arc(130, 130, 62, 0, 2*math.Pi)
	ring.Close()

	// Large self-intersecting 5-pointed star crossing multiple tile seams.
	star := &Path{}
	for k := range 5 {
		ang := -math.Pi/2 + float64(k)*4*math.Pi/5
		x, y := float32(130+110*math.Cos(ang)), float32(130+110*math.Sin(ang))
		if k == 0 {
			star.MoveTo(x, y)
		} else {
			star.LineTo(x, y)
		}
	}
	star.Close()

	// Three nested squares plus an overlapping diagonal.
	nested := &Path{}
	sq := func(x0, y0, x1, y1 float32) {
		nested.MoveTo(x0, y0)
		nested.LineTo(x1, y0)
		nested.LineTo(x1, y1)
		nested.LineTo(x0, y1)
		nested.Close()
	}
	sq(10, 10, 220, 220)
	sq(50, 50, 180, 180)
	sq(90, 90, 140, 140)
	nested.MoveTo(0, 115)
	nested.LineTo(115, 0)
	nested.LineTo(230, 115)
	nested.LineTo(115, 230)
	nested.Close()

	// Thin overlapping cutout straddling a 64x64 tile seam (x=64).
	seamOverlap := &Path{}
	addSeamSq := func(x0, y0, x1, y1 float32) {
		seamOverlap.MoveTo(x0, y0)
		seamOverlap.LineTo(x1, y0)
		seamOverlap.LineTo(x1, y1)
		seamOverlap.LineTo(x0, y1)
		seamOverlap.Close()
	}
	addSeamSq(10, 10, 110, 110)
	addSeamSq(63.25, 10, 64.75, 110)

	tr := Transform{Scale: 1, DX: 13.25, DY: -7.75}
	ops := map[string]*Operation{
		"ring":        {Path: ring, Transform: tr, FillRule: FillEvenOdd, Tolerance: 0.25},
		"star":        {Path: star, Transform: tr, FillRule: FillEvenOdd, Tolerance: 0.25},
		"nested":      {Path: nested, Transform: tr, FillRule: FillEvenOdd, Tolerance: 0.25},
		"seamOverlap": {Path: seamOverlap, Transform: Transform{Scale: 1}, FillRule: FillEvenOdd, Tolerance: 0.25},
	}
	for name, o := range ops {
		region, s := tileCase(t, o)
		full := new(scratch).coverage(s, nil, region.Min.X, region.Min.Y, region.Dx(), region.Dy())
		whole, parts := NewTiles(s, region), NewTiles(s, region)
		got, again := image.NewAlpha(region), image.NewAlpha(region)
		if n := composeTiles(whole, region, got); n == 0 {
			t.Fatalf("%s: no tiles drawn", name)
		}
		part := image.Rect(region.Min.X+region.Dx()/3, region.Min.Y+region.Dy()/4, region.Max.X-region.Dx()/5, region.Max.Y-region.Dy()/3)
		first := composeTiles(parts, part, again)
		rest := composeTiles(parts, region, again)
		if first+rest != parts.Touched() {
			t.Errorf("%s: rasterized %d+%d tiles, touched %d", name, first, rest, parts.Touched())
		}
		if !slices.Equal(got.Pix, again.Pix) {
			t.Errorf("%s: tiles depend on draw order", name)
		}
		if parts.Draw(region, func(int, image.Point, *image.Alpha) {}) != 0 {
			t.Errorf("%s: drawing again rasterized tiles", name)
		}
		if parts.shape != nil || parts.boxes != nil {
			t.Errorf("%s: shape kept after rasterizing every tile", name)
		}
		ink, off := 0, 0
		for y := range region.Dy() {
			for x := range region.Dx() {
				w, g := int(full.Pix[y*full.Stride+x]), int(got.Pix[y*got.Stride+x])
				if w > 0 {
					ink++
				}
				if d := w - g; d < -1 || d > 1 {
					if e := exactCoverageEvenOdd(s, region.Min.X+x, region.Min.Y+y); math.Abs(float64(g)-e) > 4 || math.Abs(float64(w)-e) > 4 {
						t.Logf("%s: %d,%d: whole=%d tile=%d exact=%.1f", name, x, y, w, g, e)
						off++
					}
				}
			}
		}
		if ink == 0 || off > 0 {
			t.Errorf("%s: %d of %d inked pixels differ between tiles and full rasterize", name, off, ink)
		}
	}
}

// exactCoverageEvenOdd samples pixel (x, y) of s on a 64×64 grid with the
// even-odd rule, in 8-bit alpha levels.
func exactCoverageEvenOdd(s *Shape, x, y int) float64 {
	n := 0
	for i := range 64 {
		for j := range 64 {
			px, py := float64(x)+(float64(i)+0.5)/64, float64(y)+(float64(j)+0.5)/64
			crossings := 0
			for k := range s.Polygons() {
				poly := s.Polygon(k)
				for e := range poly {
					a, b := poly[e], poly[(e+1)%len(poly)]
					if (a.Y <= py && b.Y > py) || (b.Y <= py && a.Y > py) {
						ix := a.X + (py-a.Y)*(b.X-a.X)/(b.Y-a.Y)
						if px < ix {
							crossings++
						}
					}
				}
			}
			if crossings&1 != 0 {
				n++
			}
		}
	}
	return float64(n) / 4096 * 255
}

// TestGolden compares a sheet of strokes, joins, caps, dashes, arcs and a
// gradient with testdata/golden.png (run with -update to rewrite it).
// Channels may differ by 2 for floating point differences across
// architectures (fused multiply-add).
func TestGolden(t *testing.T) {
	img := goldenSheet()
	path := filepath.Join("testdata", "golden.png")
	if *update {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if want.Bounds() != img.Bounds() {
		t.Fatalf("bounds %v, golden %v", img.Bounds(), want.Bounds())
	}
	bad := 0
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			r, g, b, a := want.At(x, y).RGBA()
			c := img.RGBAAt(x, y)
			for i, v := range []uint32{r >> 8, g >> 8, b >> 8, a >> 8} {
				got := []uint8{c.R, c.G, c.B, c.A}[i]
				if d := int(got) - int(v); d > 2 || d < -2 {
					bad++
				}
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d channels differ from the golden image (run go test -update and review testdata/golden.png)", bad)
	}
}

// goldenSheet draws the golden test sheet at scale 2 on white.
func goldenSheet() *image.RGBA {
	const w, h = 480, 260
	sheet := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range sheet.Pix {
		sheet.Pix[i] = 255
	}
	tr := Transform{Scale: 2, DX: 0.5}
	draw := func(p *Path, st *StrokeStyle, pt Paint) {
		cs, _ := Flatten(p, tr, 0.25)
		var s *Shape
		if st != nil {
			s = Stroke(cs, *st, 0.25)
		} else {
			s = FillShape(cs)
		}
		r := Region(s, scene.Rect{W: w, H: h})
		img := Rasterize(s, r, pt)
		if img == nil {
			return
		}
		// Source-over onto the sheet.
		for y := range r.Dy() {
			for x := range r.Dx() {
				c := img.RGBAAt(x, y)
				o := sheet.PixOffset(r.Min.X+x, r.Min.Y+y)
				inv := 255 - uint32(c.A)
				for k, v := range []uint8{c.R, c.G, c.B, c.A} {
					sheet.Pix[o+k] = uint8(uint32(v) + (uint32(sheet.Pix[o+k])*inv+127)/255)
				}
			}
		}
	}
	navy := Paint{Color: scene.Color{R: 0.1, G: 0.2, B: 0.6, A: 1}}
	red := Paint{Color: scene.Color{R: 0.9, G: 0.1, B: 0.1, A: 0.8}}
	zig := func(x, y float32) *Path {
		p := &Path{}
		p.MoveTo(x, y+20)
		p.LineTo(x+12, y)
		p.LineTo(x+24, y+20)
		p.LineTo(x+30, y+4)
		return p
	}
	for i, j := range []Join{JoinMiter, JoinRound, JoinBevel} {
		for k, c := range []Cap{CapButt, CapRound, CapSquare} {
			draw(zig(8+float32(i)*42, 6+float32(k)*28), &StrokeStyle{Width: 6, Join: j, Cap: c}, navy)
		}
	}
	dash := &Path{}
	dash.MoveTo(8, 112)
	dash.LineTo(232, 112)
	draw(dash, &StrokeStyle{Width: 3, Dash: []float64{12, 6, 2, 6}, Cap: CapRound}, red)
	ring := &Path{}
	ring.Arc(190, 32, 22, -math.Pi/2, math.Pi)
	draw(ring, &StrokeStyle{Width: 5, Cap: CapRound}, red)
	pie := &Path{}
	pie.MoveTo(190, 32)
	pie.Arc(190, 32, 14, 0, 2)
	pie.Close()
	draw(pie, nil, navy)
	area := &Path{}
	area.MoveTo(130, 100)
	area.QuadTo(150, 60, 180, 85)
	area.CubicTo(200, 95, 210, 70, 232, 75)
	area.LineTo(232, 100)
	area.Close()
	draw(area, nil, Paint{Gradient: &Gradient{X0: 0, Y0: 2 * 60, X1: 0, Y1: 2 * 100,
		Stops: []Stop{{0, scene.Color{R: 0.2, G: 0.6, B: 0.3, A: 0.9}}, {0.5, scene.Color{R: 0.9, G: 0.8, B: 0.1, A: 0.6}}, {1, scene.Color{R: 0.2, G: 0.6, B: 0.3, A: 0}}}}})
	hair := &Path{}
	hair.MoveTo(8, 124)
	hair.LineTo(232, 118)
	draw(hair, &StrokeStyle{Width: 0.5}, navy)
	return sheet
}

func TestCoverageAndBlendCoverage(t *testing.T) {
	p1 := &Path{}
	p1.MoveTo(2, 2)
	p1.LineTo(12, 2)
	p1.LineTo(12, 12)
	p1.LineTo(2, 12)
	p1.Close()
	cs1, ok := Flatten(p1, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten p1 failed")
	}
	s1 := FillShape(cs1)
	r := image.Rect(0, 0, 16, 16)
	m := Coverage(s1, r)
	if m == nil || m.Rect != image.Rect(0, 0, 16, 16) {
		t.Fatalf("unexpected coverage mask: %v", m)
	}
	if m.AlphaAt(6, 6).A != 255 || m.AlphaAt(0, 0).A != 0 {
		t.Fatalf("coverage interior=%d exterior=%d, want 255/0", m.AlphaAt(6, 6).A, m.AlphaAt(0, 0).A)
	}
	// Blend another opaque square overlapping (6, 6): interior stays 255 (no darkening).
	p2 := &Path{}
	p2.MoveTo(4, 4)
	p2.LineTo(14, 4)
	p2.LineTo(14, 14)
	p2.LineTo(4, 14)
	p2.Close()
	cs2, ok := Flatten(p2, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten p2 failed")
	}
	s2 := FillShape(cs2)
	BlendCoverage(m, s2, r, 1.0)
	if got := m.AlphaAt(6, 6).A; got != 255 {
		t.Fatalf("overlap interior = %d, want 255", got)
	}
	// Blend half-opacity over empty pixel (15, 15) twice: ~128 then ~191.
	p3 := &Path{}
	p3.MoveTo(13, 13)
	p3.LineTo(16, 13)
	p3.LineTo(16, 16)
	p3.LineTo(13, 16)
	p3.Close()
	cs3, ok := Flatten(p3, Transform{Scale: 1}, 0.25)
	if !ok {
		t.Fatal("flatten p3 failed")
	}
	s3 := FillShape(cs3)
	BlendCoverage(m, s3, r, 0.5)
	if got := m.AlphaAt(15, 15).A; got < 120 || got > 136 {
		t.Fatalf("first half-opacity alpha = %d, want ~128", got)
	}
	BlendCoverage(m, s3, r, 0.5)
	if got := m.AlphaAt(15, 15).A; got < 185 || got > 198 {
		t.Fatalf("second half-opacity alpha = %d, want ~191", got)
	}
}

func TestStrokeDashOffsetAndMiterLimit(t *testing.T) {
	p := &Path{}
	p.MoveTo(0, 4)
	p.LineTo(20, 4)
	// Dash [4, 4] with DashOffset 4 starts in a gap at x in [0, 4) and solid at [4, 8).
	img := render(t, p, &StrokeStyle{Width: 4, Dash: []float64{4, 4}, DashOffset: 4}, 24, 8)
	if got := alpha(img, 2, 4); got != 0 {
		t.Fatalf("offset gap pixel (2,4) = %d, want 0", got)
	}
	if got := alpha(img, 6, 4); got != 255 {
		t.Fatalf("offset dash pixel (6,4) = %d, want 255", got)
	}

	// Acute corner miter limit: half-angle sin ~ 0.30, miter ratio ~ 3.35.
	// MiterLimit=1 bevels while MiterLimit=10 extends the miter tip farther right.
	corner := &Path{}
	corner.MoveTo(4, 15)
	corner.LineTo(20, 10)
	corner.LineTo(4, 5)
	flat := render(t, corner, &StrokeStyle{Width: 6, Join: JoinMiter, MiterLimit: 1}, 36, 20)
	tall := render(t, corner, &StrokeStyle{Width: 6, Join: JoinMiter, MiterLimit: 10}, 36, 20)
	rightmost := func(im *image.RGBA) int {
		maxX := -1
		for y := range 20 {
			for x := range 36 {
				if alpha(im, x, y) > 0 && x > maxX {
					maxX = x
				}
			}
		}
		return maxX
	}
	if rightmost(tall) <= rightmost(flat) {
		t.Fatalf("tall miter rightmost=%d <= beveled rightmost=%d", rightmost(tall), rightmost(flat))
	}
}

func TestAffineTransformFlattenAndStroke(t *testing.T) {
	// Rotating an arc in [0, pi/2] (bottom-right quadrant) clockwise by pi/2
	// around (30, 30) moves it into the bottom-left quadrant [pi/2, pi].
	arcPath := &Path{}
	arcPath.MoveTo(0, 0)
	arcPath.Arc(0, 0, 15, 0, math.Pi/2)
	arcPath.Close()
	rot := AffineTransform(0, -1, 1, 0, 30, 30) // 90 deg clockwise around origin, then to (30, 30)
	opRot := &Operation{Path: arcPath, Transform: rot, FillRule: FillNonZero, Paint: black, Tolerance: 0.25}
	lo, hi, ok := opRot.Bounds()
	if !ok {
		t.Fatal("rot bounds failed")
	}
	r := BoxRegion(lo, hi, scene.Rect{W: 64, H: 64})
	sRot, ok := opRot.Shape()
	if !ok {
		t.Fatal("rot shape failed")
	}
	img := Rasterize(sRot, r, black)
	// Bottom-left quadrant (relative to (30,30)): (-5, +5) -> (25, 35) in world, inside r.
	if a := alpha(img, 25-r.Min.X, 35-r.Min.Y); a != 255 {
		t.Errorf("rotated arc bottom-left alpha = %d, want 255", a)
	}
	if p := (Pt{X: 35 - float64(r.Min.X), Y: 35 - float64(r.Min.Y)}); int(p.X) >= 0 && int(p.X) < r.Dx() && int(p.Y) >= 0 && int(p.Y) < r.Dy() {
		if a := alpha(img, int(p.X), int(p.Y)); a != 0 {
			t.Errorf("rotated arc old quadrant alpha = %d, want 0", a)
		}
	}

	// Non-uniform scaling of a circle produces an ellipse (x radius 20, y radius 10).
	circle := &Path{}
	circle.Arc(0, 0, 10, 0, 2*math.Pi)
	circle.Close()
	ellXF := AffineTransform(2, 0, 0, 1, 30, 30)
	opEll := &Operation{Path: circle, Transform: ellXF, Paint: black, Tolerance: 0.25}
	lo, hi, ok = opEll.Bounds()
	if !ok {
		t.Fatal("ellipse bounds failed")
	}
	re := BoxRegion(lo, hi, scene.Rect{W: 64, H: 64})
	se, ok := opEll.Shape()
	if !ok {
		t.Fatal("ellipse shape failed")
	}
	imgEll := Rasterize(se, re, black)
	// (30+17, 30) is inside the x=20 semi-axis; (30, 30+12) is outside y=10 semi-axis.
	if a := alpha(imgEll, 47-re.Min.X, 30-re.Min.Y); a != 255 {
		t.Errorf("ellipse major axis alpha = %d, want 255", a)
	}
	if 30+12 < re.Max.Y {
		if a := alpha(imgEll, 30-re.Min.X, 42-re.Min.Y); a != 0 {
			t.Errorf("ellipse outside minor axis alpha = %d, want 0", a)
		}
	}

	// StrokeInUserSpace under non-uniform scale (3, 1): vertical segment gets 3x horizontal width,
	// horizontal segment keeps 1x vertical width.
	rect := &Path{}
	rect.MoveTo(10, 10)
	rect.LineTo(20, 10)
	rect.LineTo(20, 20)
	stUser := &StrokeStyle{Width: 2, Cap: CapButt, Join: JoinMiter}
	opStroke := &Operation{
		Path:              rect,
		Transform:         AffineTransform(3, 0, 0, 1, 0, 0),
		Stroke:            stUser,
		StrokeInUserSpace: true,
		Paint:             black,
		Tolerance:         0.25,
	}
	lo, hi, ok = opStroke.Bounds()
	if !ok {
		t.Fatal("anisotropic stroke bounds failed")
	}
	rs := BoxRegion(lo, hi, scene.Rect{W: 80, H: 40})
	ss, ok := opStroke.Shape()
	if !ok {
		t.Fatal("anisotropic stroke shape failed")
	}
	imgSt := Rasterize(ss, rs, black)
	// Vertical leg is at x=60 with half-width 3 (x in [57, 63]); y=15 should cover x=58..61.
	if a := alpha(imgSt, 58-rs.Min.X, 15-rs.Min.Y); a != 255 {
		t.Errorf("vertical leg scaled horizontal thickness (58,15) = %d, want 255", a)
	}
	// Horizontal leg at y=10 with half-width 1 (y in [9, 11]); y=13 at x=45 should be 0.
	if a := alpha(imgSt, 45-rs.Min.X, 13-rs.Min.Y); a != 0 {
		t.Errorf("horizontal leg thickness leaked to y=13: %d", a)
	}

	// Non-finite transform safely yields false without panic.
	badXF := AffineTransform(math.NaN(), 0, 0, 1, 0, 0)
	if _, _, ok := (&Operation{Path: rect, Transform: badXF, Paint: black}).Bounds(); ok {
		t.Error("non-finite transform should fail Bounds")
	}
	if _, ok := Flatten(rect, badXF, 0.25); ok {
		t.Error("non-finite transform should fail Flatten")
	}

	// Singular transform (Scale(0, 1)) safely completes without NaN/panic.
	singOp := &Operation{
		Path:              rect,
		Transform:         AffineTransform(0, 0, 0, 1, 10, 10),
		Stroke:            stUser,
		StrokeInUserSpace: true,
		Paint:             black,
		Tolerance:         0.25,
	}
	if _, _, ok := singOp.Bounds(); !ok {
		t.Error("singular bounds should succeed")
	}
	if _, ok := singOp.Shape(); !ok {
		t.Error("singular shape should succeed")
	}
}

func TestOperationKeyAffineFillRuleAndGradient(t *testing.T) {
	p := &Path{}
	p.Arc(0, 0, 15, 0, math.Pi/2)
	p.Close()
	clip := scene.Rect{X: -200, Y: -200, W: 400, H: 400}

	keyFor := func(o *Operation) uint64 {
		lo, hi, ok := o.Bounds()
		if !ok {
			t.Fatal("bounds failed")
		}
		return o.Key(BoxRegion(lo, hi, clip))
	}

	kBase := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, FillRule: FillNonZero, Paint: black, Tolerance: 0.25})
	kShift := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 25, DY: 27}, FillRule: FillNonZero, Paint: black, Tolerance: 0.25})
	if kShift != kBase {
		t.Error("whole-pixel shift changed key")
	}
	kEvenOdd := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, FillRule: FillEvenOdd, Paint: black, Tolerance: 0.25})
	if kEvenOdd == kBase {
		t.Error("FillEvenOdd collided with FillNonZero")
	}
	kRot := keyFor(&Operation{Path: p, Transform: AffineTransform(0, -1, 1, 0, 20, 20), FillRule: FillNonZero, Paint: black, Tolerance: 0.25})
	if kRot == kBase {
		t.Error("rotated arc collided with unrotated arc")
	}
	kStretch := keyFor(&Operation{Path: p, Transform: AffineTransform(2, 0, 0, 1, 20, 20), FillRule: FillNonZero, Paint: black, Tolerance: 0.25})
	if kStretch == kBase {
		t.Error("non-uniform scale collided with uniform scale")
	}
	poly := [][]Pt{{{X: 18, Y: 18}, {X: 35, Y: 18}, {X: 35, Y: 35}, {X: 18, Y: 35}}}
	kClipped := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: black, Tolerance: 0.25, ClipPolys: poly})
	if kClipped == kBase {
		t.Error("ClipPolys collided with unclipped")
	}

	// Linear vs Radial gradient keys and >4 stop sensitivity.
	stops5 := []Stop{
		{0.0, scene.Color{R: 1, A: 1}},
		{0.25, scene.Color{G: 1, A: 1}},
		{0.5, scene.Color{B: 1, A: 1}},
		{0.75, scene.Color{R: 1, G: 1, A: 1}},
		{1.0, scene.Color{R: 1, G: 1, B: 1, A: 1}},
	}
	stops5Alt := slices.Clone(stops5)
	stops5Alt[4].Color = scene.Color{A: 1}

	lin := &Gradient{X0: 0, Y0: 0, X1: 20, Y1: 20, Stops: stops5}
	linXF := &Gradient{X0: 0, Y0: 0, X1: 20, Y1: 20, HasMatrix: true, A: 4, D: 1, Stops: stops5}
	linSkew := &Gradient{X0: 0, Y0: 0, X1: 20, Y1: 20, HasMatrix: true, A: 1, B: 1.5, C: 0, D: 1, Stops: stops5}
	rad := &Gradient{Radial: true, X0: 0, Y0: 0, Radius: 20, Stops: stops5}
	radAlt := &Gradient{Radial: true, X0: 0, Y0: 0, Radius: 20, Stops: stops5Alt}
	radXF := &Gradient{Radial: true, X0: 0, Y0: 0, Radius: 20, HasMatrix: true, A: 2, D: 1, Stops: stops5}

	kLin := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: lin}, Tolerance: 0.25})
	kLinXF := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: linXF}, Tolerance: 0.25})
	kLinSkew := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: linSkew}, Tolerance: 0.25})
	linXFShift := &Gradient{X0: 5, Y0: 7, X1: 25, Y1: 27, HasMatrix: true, A: 4, D: 1, Stops: stops5}
	kLinXFShift := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 25, DY: 27}, Paint: Paint{Gradient: linXFShift}, Tolerance: 0.25})
	kRad := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: rad}, Tolerance: 0.25})
	kRadAlt := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: radAlt}, Tolerance: 0.25})
	kRadXF := keyFor(&Operation{Path: p, Transform: Transform{Scale: 1, DX: 20, DY: 20}, Paint: Paint{Gradient: radXF}, Tolerance: 0.25})

	if kLin == kRad {
		t.Error("linear and radial gradient collided")
	}
	if kLin == kLinXF || kLin == kLinSkew || kLinXF == kLinSkew {
		t.Error("linear gradient matrix change did not change key")
	}
	if kLinXFShift != kLinXF {
		t.Error("whole-pixel shift changed matrix linear gradient key")
	}
	if kRad == kRadAlt {
		t.Error("5th stop change did not change key")
	}
	if kRad == kRadXF {
		t.Error("radial matrix change did not change key")
	}
}

func TestRadialGradientAndManyStops(t *testing.T) {
	boxPath := &Path{}
	boxPath.MoveTo(0, 0)
	boxPath.LineTo(120, 0)
	boxPath.LineTo(120, 120)
	boxPath.LineTo(0, 120)
	boxPath.Close()
	cs, _ := Flatten(boxPath, Transform{Scale: 1}, 0.25)
	s := FillShape(cs)
	r := Region(s, scene.Rect{W: 120, H: 120})

	// Basic circular radial gradient + premultiplied alpha fade.
	g := &Gradient{
		Radial: true,
		X0:     60,
		Y0:     60,
		Radius: 40,
		Stops: []Stop{
			{0, scene.Color{R: 1, A: 1}},
			{1, scene.Color{R: 1, A: 0}},
		},
	}
	img := Rasterize(s, r, Paint{Gradient: g})
	if c := img.RGBAAt(60, 60); c.R < 250 || c.G != 0 || c.B != 0 || c.A < 250 {
		t.Errorf("center pixel = %v, want opaque red", c)
	}
	// At r=20 (t=0.5), premultiplied alpha=0.5 -> R=A~128, no dark fringe.
	if c := img.RGBAAt(80, 60); c.R != c.A || c.A < 120 || c.A > 136 {
		t.Errorf("midpoint pixel = %v, want premultiplied ~128", c)
	}
	if c := img.RGBAAt(110, 60); c.A != 0 {
		t.Errorf("outside radius alpha = %d, want 0", c)
	}

	// Elliptical radial gradient under affine scale (2, 1): x radius 80, y radius 40.
	gEll := &Gradient{
		Radial:    true,
		X0:        60,
		Y0:        60,
		Radius:    40,
		HasMatrix: true,
		A:         2, D: 1,
		Stops: []Stop{
			{0, scene.Color{R: 1, A: 1}},
			{1, scene.Color{B: 1, A: 1}},
		},
	}
	imgEll := Rasterize(s, r, Paint{Gradient: gEll})
	// Along x: (60+40, 60) is t=0.5 (half red, half blue); along y: (60, 60+40) is t=1 (pure blue).
	if c := imgEll.RGBAAt(100, 60); c.R < 115 || c.R > 140 || c.B < 115 || c.B > 140 {
		t.Errorf("elliptical x-halfway = %v, want ~50/50 blend", c)
	}
	if c := imgEll.RGBAAt(60, 100); c.B < 245 || c.R > 10 {
		t.Errorf("elliptical y-edge = %v, want blue", c)
	}

	// Degenerate radial gradient (zero radius or singular matrix) uses last color without NaN/panic.
	for _, dg := range []*Gradient{
		{Radial: true, X0: 60, Y0: 60, Radius: 0, Stops: []Stop{{0, scene.Color{R: 1, A: 1}}, {1, scene.Color{G: 1, A: 1}}}},
		{Radial: true, X0: 60, Y0: 60, Radius: 20, HasMatrix: true, A: 0, D: 1, Stops: []Stop{{0, scene.Color{R: 1, A: 1}}, {1, scene.Color{G: 1, A: 1}}}},
	} {
		im := Rasterize(s, r, Paint{Gradient: dg})
		if c := im.RGBAAt(60, 60); c.G != 255 {
			t.Errorf("degenerate radial = %v, want green", c)
		}
	}

	// Test inline capacity (8 stops) and heap fallback slow path (9 and 16 stops)
	// for both linear and radial gradients, including unsorted stops and NaN offset.
	for _, count := range []int{2, 4, 5, inlineGradientStops, inlineGradientStops + 1, 16} {
		stops := make([]Stop, count)
		for i := range count {
			tVal := float64(count-1-i) / float64(count-1)
			col := scene.Color{R: float32(tVal), G: float32(1 - tVal), B: 0.25, A: 1}
			stops[i] = Stop{Offset: tVal, Color: col}
		}
		if count == inlineGradientStops+1 {
			// Also exercise NaN offset clamping to 0.
			stops[count-1].Offset = math.NaN()
		}
		lin := &Gradient{X0: 0, Y0: 60, X1: 120, Y1: 60, Stops: stops}
		rad := &Gradient{Radial: true, X0: 60, Y0: 60, Radius: 50, Stops: stops}
		imLin := Rasterize(s, r, Paint{Gradient: lin})
		imRad := Rasterize(s, r, Paint{Gradient: rad})
		c0, c1 := imLin.RGBAAt(1, 60), imLin.RGBAAt(119, 60)
		if !(c0.G > c1.G && c1.R > c0.R) {
			t.Errorf("linear %d stops: start=%v end=%v", count, c0, c1)
		}
		cr0, cr1 := imRad.RGBAAt(60, 60), imRad.RGBAAt(115, 60)
		if !(cr0.G > cr1.G && cr1.R > cr0.R) {
			t.Errorf("radial %d stops: center=%v edge=%v", count, cr0, cr1)
		}
	}
}

func TestRasterizeAndTilesClipped(t *testing.T) {
	boxPath := &Path{}
	boxPath.MoveTo(0, 0)
	boxPath.LineTo(64, 0)
	boxPath.LineTo(64, 64)
	boxPath.LineTo(0, 64)
	boxPath.Close()
	cs, _ := Flatten(boxPath, Transform{Scale: 1}, 0.25)
	s := FillShape(cs)
	r := image.Rect(0, 0, 64, 64)
	// Rotated diamond clip centered at (32, 32) with half-diagonal 16.
	clips := [][]Pt{{
		{X: 32, Y: 16},
		{X: 48, Y: 32},
		{X: 32, Y: 48},
		{X: 16, Y: 32},
	}}
	img := RasterizeClipped(s, r, black, clips)
	if img.RGBAAt(32, 32).A != 255 || img.RGBAAt(5, 5).A != 0 {
		t.Errorf("clipped raster center=%d corner=%d", img.RGBAAt(32, 32).A, img.RGBAAt(5, 5).A)
	}
	tl := NewTilesClipped(s, r, clips)
	var centerA, cornerA uint8
	tl.Draw(r, func(_ int, at image.Point, m *image.Alpha) {
		centerA = m.AlphaAt(32-at.X, 32-at.Y).A
		cornerA = m.AlphaAt(5-at.X, 5-at.Y).A
	})
	if centerA != 255 || cornerA != 0 {
		t.Errorf("clipped tiles center=%d corner=%d", centerA, cornerA)
	}
}

func TestLinearGradientAffineGeometry(t *testing.T) {
	stops := []Stop{
		{0, scene.Color{R: 1, A: 1}},
		{1, scene.Color{B: 1, A: 1}},
	}
	boxPath := &Path{}
	boxPath.MoveTo(0, 0)
	boxPath.LineTo(100, 0)
	boxPath.LineTo(100, 60)
	boxPath.LineTo(0, 60)
	boxPath.Close()
	cs, _ := Flatten(boxPath, Transform{Scale: 1}, 0.25)
	s := FillShape(cs)
	r := image.Rect(0, 0, 100, 60)

	// 1. Scale(4, 1) with LinearGradient(0, 0, 10, 10):
	// User (10, 0) -> phys (40, 0) must evaluate t = 0.5 (50/50 red+blue),
	// NOT 0.941 from orthogonal projection onto physical (40, 10).
	gScale := &Gradient{
		X0: 0, Y0: 0, X1: 40, Y1: 10,
		HasMatrix: true, A: 4, D: 1,
		Stops: stops,
	}
	imScale := Rasterize(s, r, Paint{Gradient: gScale})
	if c := imScale.RGBAAt(40, 0); c.R < 115 || c.R > 140 || c.B < 115 || c.B > 140 {
		t.Errorf("Scale(4,1) at phys(40,0) = %v, want ~50/50 blend (t=0.5)", c)
	}
	if c := imScale.RGBAAt(0, 10); c.R < 115 || c.R > 140 || c.B < 115 || c.B > 140 {
		t.Errorf("Scale(4,1) at phys(0,10) = %v, want ~50/50 blend (t=0.5)", c)
	}
	if c := imScale.RGBAAt(40, 10); c.B < 245 || c.R > 10 {
		t.Errorf("Scale(4,1) at phys(40,10) = %v, want blue (t=1.0)", c)
	}

	// 2. Shear [1 1.5; 0 1] with user gradient (0, 0) -> (20, 0):
	// User isoline u_x = 10 (t=0.5) maps to phys x = 10 + 1.5*y.
	gSkew := &Gradient{
		X0: 0, Y0: 0, X1: 20, Y1: 0,
		HasMatrix: true, A: 1, B: 1.5, C: 0, D: 1,
		Stops: stops,
	}
	imSkew := Rasterize(s, r, Paint{Gradient: gSkew})
	for _, pt := range []image.Point{{10, 0}, {25, 10}, {40, 20}} {
		if c := imSkew.RGBAAt(pt.X, pt.Y); c.R < 115 || c.R > 140 || c.B < 115 || c.B > 140 {
			t.Errorf("Skew at phys%v = %v, want ~50/50 blend (t=0.5)", pt, c)
		}
	}

	// 3. Rotate(pi/4) + Scale(4, 1) (A = 4*cos, B = -sin, C = 4*sin, D = cos):
	// User gradient (0, 0) -> (10, 0) places phys(P1) = (40*cos, 40*sin);
	// User (5, 20) -> phys(20*cos - 20*sin, 20*sin + 20*cos) stays at t = 0.5.
	sn, csRot := math.Sincos(math.Pi / 4)
	a, b, c, d := 4*csRot, -sn, 4*sn, csRot
	gRotScale := &Gradient{
		X0: 20, Y0: 20, X1: 20 + 10*a, Y1: 20 + 10*c,
		HasMatrix: true, A: a, B: b, C: c, D: d,
		Stops: stops,
	}
	imRotScale := Rasterize(s, r, Paint{Gradient: gRotScale})
	px := int(math.Round(20 + 5*a + 20*b))
	py := int(math.Round(20 + 5*c + 20*d))
	if got := imRotScale.RGBAAt(px, py); got.R < 115 || got.R > 140 || got.B < 115 || got.B > 140 {
		t.Errorf("Rotate+Scale at (%d,%d) = %v, want ~50/50 blend (t=0.5)", px, py, got)
	}

	// 4. Reflection Scale(-1, 1): (40, 20) -> (20, 20).
	gRefl := &Gradient{
		X0: 40, Y0: 20, X1: 20, Y1: 20,
		HasMatrix: true, A: -1, D: 1,
		Stops: stops,
	}
	imRefl := Rasterize(s, r, Paint{Gradient: gRefl})
	if got := imRefl.RGBAAt(30, 20); got.R < 115 || got.R > 140 || got.B < 115 || got.B > 140 {
		t.Errorf("Reflection midpoint (30,20) = %v, want ~50/50 blend", got)
	}

	// 5. Degenerate / singular / non-finite matrix linear gradients fall back safely to end stop.
	degStops := []Stop{{0, scene.Color{R: 1, A: 1}}, {1, scene.Color{G: 1, A: 1}}}
	for i, dg := range []*Gradient{
		{X0: 0, Y0: 0, X1: 40, Y1: 10, HasMatrix: true, A: 0, D: 1, Stops: degStops},
		{X0: 0, Y0: 0, X1: 40, Y1: 10, HasMatrix: true, A: 2, B: 1, C: 4, D: 2, Stops: degStops},
		{X0: 20, Y0: 20, X1: 20, Y1: 20, HasMatrix: true, A: 2, D: 1, Stops: degStops},
		{X0: 0, Y0: 0, X1: 40, Y1: 10, HasMatrix: true, A: math.NaN(), D: 1, Stops: degStops},
		{X0: 0, Y0: 0, X1: math.Inf(1), Y1: 10, HasMatrix: true, A: 2, D: 1, Stops: degStops},
	} {
		im := Rasterize(s, r, Paint{Gradient: dg})
		if got := im.RGBAAt(20, 20); got.G != 255 {
			t.Errorf("case %d: degenerate affine linear gradient = %v, want green", i, got)
		}
	}
}

func TestOperationBoundsClipPolysValidation(t *testing.T) {
	rect := &Path{}
	rect.MoveTo(0, 0)
	rect.LineTo(50, 0)
	rect.LineTo(50, 50)
	rect.LineTo(0, 50)
	rect.Close()

	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	badPolys := [][][]Pt{
		// Non-finite poly[0] (previously missed when poly[1:] were finite).
		{{{X: nan, Y: 10}, {X: 30, Y: 10}, {X: 30, Y: 30}}},
		{{{X: 10, Y: nan}, {X: 30, Y: 10}, {X: 30, Y: 30}}},
		{{{X: negInf, Y: negInf}, {X: 30, Y: 10}, {X: 30, Y: 30}}},
		{{{X: posInf, Y: 10}, {X: 30, Y: 10}, {X: 30, Y: 30}}},
		// Non-finite subsequent vertex.
		{{{X: 10, Y: 10}, {X: nan, Y: 10}, {X: 30, Y: 30}}},
		{{{X: 10, Y: 10}, {X: 30, Y: 10}, {X: 30, Y: posInf}}},
		// Too few vertices.
		{{{X: 10, Y: 10}, {X: 30, Y: 30}}},
	}
	for i, polys := range badPolys {
		op := &Operation{Path: rect, Transform: Transform{Scale: 1}, Paint: black, ClipPolys: polys}
		if _, _, ok := op.Bounds(); ok {
			t.Errorf("case %d: Operation.Bounds() succeeded for invalid ClipPolys %v", i, polys)
		}
		if _, _, ok := ClipBounds(polys, Pt{0, 0}, Pt{50, 50}); ok {
			t.Errorf("case %d: ClipBounds succeeded for invalid ClipPolys %v", i, polys)
		}
	}
}

func TestRasterizeSpritesClipped(t *testing.T) {
	// 4x4 solid alpha sprite, placed in a 32x32 target region.
	alphaSrc := image.NewAlpha(image.Rect(0, 0, 4, 4))
	for i := range alphaSrc.Pix {
		alphaSrc.Pix[i] = 255
	}
	// 1) Pure monochrome reflection + rotated diamond clip.
	r := image.Rect(0, 0, 32, 32)
	clip := [][]Pt{{{16, 4}, {28, 16}, {16, 28}, {4, 16}}}
	redCol := scene.Color{R: 1, A: 1}
	img, origin := RasterizeSpritesClipped([]AffineSprite{
		{Alpha: alphaSrc, Color: redCol, A: -2, B: 0, C: 0, D: 2, TX: 20, TY: 12},
	}, r, clip)
	if img == nil || origin.X < 4 || origin.Y < 4 {
		t.Fatalf("monochrome sprite raster failed: img=%v origin=%v", img, origin)
	}
	// Sprite covers x=[12..20], y=[12..20], inside the rotated diamond centered at (16,16).
	if px := img.RGBAAt(16-origin.X, 16-origin.Y); px.R != 255 || px.A != 255 {
		t.Errorf("reflected sprite center = %v, want opaque red", px)
	}

	// 2) Minification supersampling (step > 1.05, including cap=8) keeps a 1px line inside an 8x8 mask visible.
	thinMask := image.NewAlpha(image.Rect(0, 0, 10, 10))
	for x := range 10 {
		thinMask.SetAlpha(x, 5, color.Alpha{255})
	}
	thinImg, thinOrg := RasterizeSpritesClipped([]AffineSprite{
		{Alpha: thinMask, Color: redCol, A: 1, D: 0.1, TX: 4, TY: 10},
	}, r, nil)
	if thinImg == nil {
		t.Fatal("minified sprite dropped completely")
	}
	if a := thinImg.RGBAAt(8-thinOrg.X, 10-thinOrg.Y).A; a == 0 {
		t.Errorf("minified 1px line at y=10 vanished (alpha=0)")
	}

	// 3) Mixed RGBA + Alpha multi-color path with rotated clip.
	rgbaSrc := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			rgbaSrc.SetRGBA(x, y, color.RGBA{G: 200, B: 100, A: 255})
		}
	}
	blueCol := scene.Color{B: 1, A: 1}
	mixImg, mixOrg := RasterizeSpritesClipped([]AffineSprite{
		{RGBA: rgbaSrc, Color: scene.Color{A: 1}, A: 1, B: 0.5, C: 0, D: 1, TX: 12, TY: 12},
		{Alpha: alphaSrc, Color: blueCol, A: 1, D: 1, TX: 14, TY: 14},
	}, r, clip)
	if mixImg == nil {
		t.Fatal("mixed RGBA+Alpha sprite raster returned nil")
	}
	if px := mixImg.RGBAAt(16-mixOrg.X, 16-mixOrg.Y); px.B < 200 || px.A != 255 {
		t.Errorf("mixed sprite center = %v, want blue over green", px)
	}
	// Outside the diamond clip must stay transparent (or tight-cropped away).
	for y := mixOrg.Y; y < mixOrg.Y+mixImg.Rect.Dy(); y++ {
		for x := mixOrg.X; x < mixOrg.X+mixImg.Rect.Dx(); x++ {
			if math.Abs(float64(x)+0.5-16)+math.Abs(float64(y)+0.5-16) > 13.5 {
				if a := mixImg.RGBAAt(x-mixOrg.X, y-mixOrg.Y).A; a != 0 {
					t.Errorf("pixel (%d,%d) leaked outside diamond clip with alpha=%d", x, y, a)
				}
			}
		}
	}

	// 4) Degenerate / empty / oversized inputs safely return nil.
	if im, _ := RasterizeSpritesClipped(nil, r, nil); im != nil {
		t.Error("empty sprites should return nil")
	}
	if im, _ := RasterizeSpritesClipped([]AffineSprite{{Alpha: alphaSrc, Color: scene.Color{A: 0}, A: 1, D: 1}}, r, nil); im != nil {
		t.Error("zero alpha sprite should return nil")
	}
	if im, _ := RasterizeSpritesClipped([]AffineSprite{{Alpha: alphaSrc, Color: redCol, A: 0, D: 1}}, r, nil); im != nil {
		t.Error("singular matrix sprite should return nil")
	}
	if im, _ := RasterizeSpritesClipped([]AffineSprite{{Alpha: alphaSrc, Color: redCol, A: 1, D: 1}}, image.Rect(0, 0, MaxSize+1, 10), nil); im != nil {
		t.Error("oversized region should return nil")
	}
}

func TestRasterizeSpritesClippedExtremeAffineAndNaN(t *testing.T) {
	alphaSrc := image.NewAlpha(image.Rect(0, 0, 4, 4))
	for i := range alphaSrc.Pix {
		alphaSrc.Pix[i] = 255
	}
	rgbaSrc := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			rgbaSrc.SetRGBA(x, y, color.RGBA{G: 255, A: 255})
		}
	}
	r := image.Rect(0, 0, 16, 16)
	redCol := scene.Color{R: 1, A: 1}

	// 1) Extreme magnification (Scale 1e20) must clamp float64 bounds before int
	// conversion instead of overflowing to MinInt64 on amd64.
	hugeSp := AffineSprite{Alpha: alphaSrc, Color: redCol, A: 1e20, D: 1, TX: -1e20, TY: 4}
	m, ok := prepareSpriteMapping(hugeSp, 4, 4, r)
	if !ok || m.x0 != 0 || m.x1 != 16 || m.y0 < 0 || m.y1 > 16 {
		t.Fatalf("extreme magnification mapping failed: ok=%v m=%+v", ok, m)
	}
	if hugeImg, hugeOrg := RasterizeSpritesClipped([]AffineSprite{hugeSp}, r, nil); hugeImg == nil {
		t.Fatal("extreme magnification sprite was dropped")
	} else if px := hugeImg.RGBAAt(8-hugeOrg.X, 5-hugeOrg.Y); px.R != 255 || px.A != 255 {
		t.Errorf("extreme magnification pixel = %v, want opaque red", px)
	}
	if offscreen, _ := RasterizeSpritesClipped([]AffineSprite{
		{Alpha: alphaSrc, Color: redCol, A: 1e20, D: 1, TX: 1e20, TY: 4},
	}, r, nil); offscreen != nil {
		t.Errorf("offscreen extreme sprite should return nil, got %+v", offscreen.Rect)
	}

	// 2) Extreme minification/anisotropy (Scale 1e-20, 1e20) must clamp
	// supersample count to [1, 8] in float64 before int conversion.
	anisoSp := AffineSprite{Alpha: alphaSrc, Color: redCol, A: 1e-20, D: 1e20, TX: 4, TY: -1e20}
	am, ok := prepareSpriteMapping(anisoSp, 4, 4, r)
	if !ok || am.nx != 8 || am.ny != 1 {
		t.Fatalf("extreme anisotropic supersample = (%d, %d) ok=%v, want (8, 1)", am.nx, am.ny, ok)
	}
	if got := clampSubsamples(math.Inf(1), 8); got != 8 {
		t.Errorf("clampSubsamples(+Inf, 8) = %d, want 8", got)
	}

	// 3) NaN alpha must be blocked on both RGBA and Alpha sprite paths.
	nanAlpha := scene.Color{R: 1, A: float32(math.NaN())}
	if im, _ := RasterizeSpritesClipped([]AffineSprite{
		{RGBA: rgbaSrc, Color: nanAlpha, A: 1, D: 1, TX: 4, TY: 4},
	}, r, nil); im != nil {
		t.Errorf("NaN alpha RGBA sprite should return nil, got %+v", im.Rect)
	}
	if im, _ := RasterizeSpritesClipped([]AffineSprite{
		{Alpha: alphaSrc, Color: nanAlpha, A: 1, D: 1, TX: 4, TY: 4},
	}, r, nil); im != nil {
		t.Errorf("NaN alpha mono sprite should return nil, got %+v", im.Rect)
	}
	// Mixed path: blitSpriteOverRGBA Alpha branch must ignore NaN alpha sprite.
	rgbaOnly, orgOnly := RasterizeSpritesClipped([]AffineSprite{
		{RGBA: rgbaSrc, Color: scene.Color{A: 1}, A: 1, D: 1, TX: 4, TY: 4},
	}, r, nil)
	mixedNaN, orgMixed := RasterizeSpritesClipped([]AffineSprite{
		{RGBA: rgbaSrc, Color: scene.Color{A: 1}, A: 1, D: 1, TX: 4, TY: 4},
		{Alpha: alphaSrc, Color: nanAlpha, A: 1, D: 1, TX: 4, TY: 4},
	}, r, nil)
	if rgbaOnly == nil || mixedNaN == nil || orgOnly != orgMixed || !slices.Equal(rgbaOnly.Pix, mixedNaN.Pix) {
		t.Fatalf("NaN alpha sprite altered mixed RGBA composite")
	}
}

func TestParallelStripsTilesMatchRasterize(t *testing.T) {
	for _, rule := range []FillRule{FillNonZero, FillEvenOdd} {
		s := parallelStrips(rule)
		for _, width := range []int{127, 128, 129} {
			r := image.Rect(0, 0, width, 1)
			whole := Rasterize(s, r, black)
			tiles := image.NewAlpha(r)
			tl := NewTiles(s, r)
			composeTiles(tl, image.Rect(64, 0, width, 1), tiles)
			composeTiles(tl, r, tiles)
			for x := range width {
				a, b := whole.RGBAAt(x, 0).A, tiles.AlphaAt(x, 0).A
				if d := int(a) - int(b); d < -1 || d > 1 || x == 62 && (a != 64 || b != 64) {
					t.Fatalf("rule=%v width=%d x=%d whole=%d tiled=%d", rule, width, x, a, b)
				}
			}
		}
	}
}

func TestOperationKeyShortCappedStroke(t *testing.T) {
	const step = 1.0 / 256
	r := image.Rect(32, 32, 96, 96)
	line := func(x, dy float32, st *StrokeStyle) Operation {
		p := new(Path)
		p.MoveTo(x, 64.25)
		p.LineTo(x+step, 64.25+dy)
		return Operation{Path: p, Stroke: st, Transform: Transform{Scale: 1}, Paint: black, Tolerance: .25}
	}
	for _, cap := range []Cap{CapSquare, CapRound} {
		for _, dash := range [][]float64{nil, {2, 2}} {
			st := &StrokeStyle{Width: 32, Cap: cap, Join: JoinRound, Dash: dash}
			a, b := line(64.25, 0, st), line(64.25, step, st)
			if a.CoverageKey(r) == b.CoverageKey(r) || a.Key(r) == b.Key(r) {
				t.Fatalf("cap=%d dash=%v: horizontal and diagonal strokes alias", cap, dash)
			}
			sa, _ := a.Shape()
			sb, _ := b.Shape()
			ia, ib := Rasterize(sa, r, black), Rasterize(sb, r, black)
			if slices.Equal(ia.Pix, ib.Pix) {
				t.Fatalf("cap=%d dash=%v: expected distinct coverage", cap, dash)
			}
			moved := line(71.25, step, st)
			moved.Paint.Color.R = 1
			if moved.CoverageKey(r.Add(image.Pt(7, 0))) != b.CoverageKey(r) {
				t.Fatal("integer translation or recoloring changed coverage key")
			}
			if n := testing.AllocsPerRun(50, func() { b.CoverageKey(r); b.Key(r) }); n != 0 {
				t.Fatalf("key lookup allocated %v times", n)
			}
		}
	}
}

func TestOperationKeyShortVectors(t *testing.T) {
	const step = 1.0 / 256
	line := func(dy float32) Operation {
		p := new(Path)
		p.MoveTo(64.25, 64.25)
		p.LineTo(64.25+step, 64.25+dy)
		return Operation{Path: p, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 24, Cap: CapSquare}, Paint: black}
	}
	gradient := func(dx float64) Operation {
		p := new(Path)
		p.MoveTo(0, 0)
		p.LineTo(64, 0)
		p.LineTo(64, 64)
		p.LineTo(0, 64)
		p.Close()
		g := &Gradient{X0: 32, Y0: 32, X1: 32 + dx, Y1: 32, Stops: []Stop{{0, scene.Color{R: 1, A: 1}}, {1, scene.Color{B: 1, A: 1}}}}
		return Operation{Path: p, Transform: Transform{Scale: 1}, Paint: Paint{Gradient: g}}
	}
	for _, tc := range []struct {
		name string
		a, b Operation
	}{
		{"square caps", line(0), line(step)},
		{"gradient", gradient(step), gradient(-step)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := image.Rect(0, 0, 96, 96)
			key := func(o Operation, r image.Rectangle) uint64 {
				if o.Paint.Gradient == nil {
					return o.CoverageKey(r)
				}
				return o.Key(r)
			}
			render := func(o Operation, r image.Rectangle) []byte {
				s, ok := o.Shape()
				if !ok {
					t.Fatal("no shape")
				}
				if o.Paint.Gradient == nil {
					dst := image.NewAlpha(r)
					composeTiles(NewTiles(s, r), r, dst)
					return dst.Pix
				}
				return Rasterize(s, r, o.Paint).Pix
			}
			if slices.Equal(render(tc.a, r), render(tc.b, r)) {
				t.Fatal("different directions produced identical pixels")
			}
			for _, pair := range [][2]Operation{{tc.a, tc.b}, {tc.b, tc.a}} {
				cache := map[uint64][]byte{}
				for _, o := range pair {
					want := render(o, r)
					k := key(o, r)
					if got, hit := cache[k]; hit && !slices.Equal(got, want) {
						t.Errorf("warm cache returned pixels for the other direction")
					}
					cache[k] = want
					d := image.Pt(13, -7)
					o.Transform.DX, o.Transform.DY = float64(d.X), float64(d.Y)
					if g := o.Paint.Gradient; g != nil {
						moved := *g
						moved.X0, moved.X1 = g.X0+13, g.X1+13
						moved.Y0, moved.Y1 = g.Y0-7, g.Y1-7
						o.Paint.Gradient = &moved
					}
					if got := cache[key(o, r.Add(d))]; !slices.Equal(got, render(o, r.Add(d))) {
						t.Fatal("integer translation did not reuse the same pixels")
					}
				}
			}
			if tc.a.Key(r) == tc.b.Key(r) || (tc.a.CoverageKey(r) == tc.b.CoverageKey(r)) != (tc.a.Paint.Gradient != nil) {
				t.Error("paint and geometry not distinguished by the appropriate keys")
			}
		})
	}
}

func TestOperationMaxDashesAcrossSubpaths(t *testing.T) {
	check := func(user bool, tail float32, extra bool, want int) {
		t.Helper()
		var p Path
		p.MoveTo(0, 0)
		p.LineTo(maxDashes-4, 0)
		p.MoveTo(0, 2)
		p.LineTo(0, 2)
		p.LineTo(2, 2)
		p.LineTo(tail, 2)
		if extra {
			p.MoveTo(0, 4)
			p.LineTo(6, 4)
		}
		op := Operation{Path: &p, Transform: Transform{Scale: 1}, StrokeInUserSpace: user,
			Stroke: &StrokeStyle{Width: 1, Dash: []float64{1, 1}}, Tolerance: .25}
		sh, ok := op.Shape()
		if !ok || sh.Polygons() != want {
			t.Fatalf("user=%v tail=%v extra=%v: got %d polygons, want %d", user, tail, extra, sh.Polygons(), want)
		}
	}
	for _, user := range []bool{false, true} {
		check(user, 4, false, maxDashes/2)
		check(user, 5, false, maxDashes/2-1)
		check(user, 5, true, maxDashes/2)  // current and following contours are solid
		check(user, 4, false, maxDashes/2) // a new operation has a fresh budget
	}
}

func TestOperationKeyStrokeVsFillGradient(t *testing.T) {
	t.Parallel()
	p := &Path{}
	p.MoveTo(10, 10)
	p.LineTo(70, 10)
	p.LineTo(70, 70)
	p.LineTo(10, 70)
	p.Close()

	makeStops := func(n int) []Stop {
		st := make([]Stop, n)
		for i := range n {
			f := float64(i) / float64(n-1)
			st[i] = Stop{Offset: f, Color: scene.Color{R: float32(f), B: float32(1 - f), A: 1}}
		}
		return st
	}

	stops8 := makeStops(inlineGradientStops)
	stops9 := makeStops(inlineGradientStops + 1)
	stops9Alt := slices.Clone(stops9)
	stops9Alt[inlineGradientStops].Color = scene.Color{G: 1, A: 1}

	stops9AltAlpha := slices.Clone(stops9)
	stops9AltAlpha[0].Color.A = 0.5

	lin8 := &Gradient{X0: 0, Y0: 0, X1: 80, Y1: 80, Stops: stops8}
	lin9 := &Gradient{X0: 0, Y0: 0, X1: 80, Y1: 80, Stops: stops9}
	lin9Alt := &Gradient{X0: 0, Y0: 0, X1: 80, Y1: 80, Stops: stops9Alt}
	lin9AltAlpha := &Gradient{X0: 0, Y0: 0, X1: 80, Y1: 80, Stops: stops9AltAlpha}
	rad9 := &Gradient{Radial: true, X0: 40, Y0: 40, Radius: 40, Stops: stops9}
	rad9Alt := &Gradient{Radial: true, X0: 40, Y0: 40, Radius: 40, Stops: stops9Alt}

	r := image.Rect(0, 0, 80, 80)
	tr := Transform{Scale: 1}
	negZero := math.Copysign(0, -1)
	baseStroke := &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinMiter}
	negZeroStroke := &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinMiter, DashOffset: negZero, MiterLimit: negZero, Dash: []float64{6, 4}}
	posZeroStroke := &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinMiter, DashOffset: 0, MiterLimit: 0, Dash: []float64{6, 4}}

	fillLin9 := (&Operation{Path: p, Transform: tr, FillRule: FillNonZero, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}).Key(r)
	fillEOLin9 := (&Operation{Path: p, Transform: tr, FillRule: FillEvenOdd, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}).Key(r)
	strokeLin9 := (&Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}).Key(r)
	if fillLin9 == strokeLin9 || fillEOLin9 == strokeLin9 || fillLin9 == fillEOLin9 {
		t.Fatalf("gradient fill/evenodd/stroke keys collided on identical path & region: fill=%#x eo=%#x stroke=%#x", fillLin9, fillEOLin9, strokeLin9)
	}
	if kNeg, kPos := (&Operation{Path: p, Transform: tr, Stroke: negZeroStroke, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}).Key(r),
		(&Operation{Path: p, Transform: tr, Stroke: posZeroStroke, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}).Key(r); kNeg != kPos {
		t.Errorf("negative-zero stroke parameters failed to normalize key: neg=%#x pos=%#x", kNeg, kPos)
	}

	variants := []struct {
		name string
		op   Operation
	}{
		{"width", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 8, Cap: CapButt, Join: JoinMiter}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"cap", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 6, Cap: CapRound, Join: JoinMiter}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"join", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 6, Cap: CapButt, Join: JoinRound}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"dash", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 6, Dash: []float64{6, 4}}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"dashOffset", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 6, Dash: []float64{6, 4}, DashOffset: 2}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"miterLimit", Operation{Path: p, Transform: tr, Stroke: &StrokeStyle{Width: 6, MiterLimit: 8}, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"userSpace", Operation{Path: p, Transform: tr, Stroke: baseStroke, StrokeInUserSpace: true, Paint: Paint{Gradient: lin9}, Tolerance: 0.25}},
		{"8vs9stops", Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: lin8}, Tolerance: 0.25}},
		{"9thStopColor", Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: lin9Alt}, Tolerance: 0.25}},
		{"stopAlpha", Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: lin9AltAlpha}, Tolerance: 0.25}},
		{"radial9", Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: rad9}, Tolerance: 0.25}},
		{"radial9Alt", Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: rad9Alt}, Tolerance: 0.25}},
	}
	seen := map[uint64]string{
		fillLin9:   "fillLin9",
		fillEOLin9: "fillEOLin9",
		strokeLin9: "strokeLin9",
	}
	for _, tc := range variants {
		k := tc.op.Key(r)
		if prev, dup := seen[k]; dup {
			t.Errorf("%s key %#x collided with %s", tc.name, k, prev)
		}
		seen[k] = tc.name
	}

	// Verify RasterizeClipped produces non-empty shaded pixels and changing the 9th stop alters pixels.
	rasterStroke := func(g *Gradient) *image.RGBA {
		op := Operation{Path: p, Transform: tr, Stroke: baseStroke, Paint: Paint{Gradient: g}, Tolerance: 0.25}
		sh, ok := op.Shape()
		if !ok {
			t.Fatal("stroke Shape failed")
		}
		img := RasterizeClipped(sh, r, op.Paint, nil)
		if img == nil || img.RGBAAt(10, 40).A == 0 || img.RGBAAt(40, 40).A != 0 {
			t.Fatalf("9-stop gradient stroke pixels invalid: edgeA=%d centerA=%d",
				img.RGBAAt(10, 40).A, img.RGBAAt(40, 40).A)
		}
		return img
	}
	imgLin9 := rasterStroke(lin9)
	imgLin9Alt := rasterStroke(lin9Alt)
	if got9, gotAlt := imgLin9.RGBAAt(70, 70), imgLin9Alt.RGBAAt(70, 70); got9 == gotAlt {
		t.Errorf("9th stop color change did not alter output corner pixel (70,70): both=%v", got9)
	}
	_ = rasterStroke(rad9)
}

func TestStrokeCurveSubdivisionDegenerateCubicAndSmallRadiusArc(t *testing.T) {
	t.Parallel()
	// 1. Cubic with zero-length middle control segment (c1 == c2) turning 180 deg must subdivide smoothly.
	var cub Path
	cub.MoveTo(10, 40)
	cub.CubicTo(50, 40, 50, 40, 10, 40)
	opCub := Operation{Path: &cub, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 16, Join: JoinMiter}, Tolerance: 0.25}
	shCub, ok := opCub.Shape()
	if !ok || len(shCub.Pts) < 16 {
		t.Fatalf("180-deg degenerate cubic stroke failed to subdivide: ok=%v pts=%d", ok, len(shCub.Pts))
	}
	// Peak of symmetric curve at t=0.5 is x = 10*0.125 + 50*0.375 + 50*0.375 + 10*0.125 = 40.
	// With round bend of half-width 8 around peak x=40 (not sharp miter sticking way past 48), max X stays <= 49.
	_, hi, ok := shCub.Bounds()
	if !ok || hi.X > 49 {
		t.Errorf("degenerate cubic stroke bounds hi=%+v, expected smooth bend <= 49", hi)
	}

	// 2. Tiny radius circle (r=0.25) with wide stroke (hw=16) flattens arc cleanly without miter spikes.
	var tiny Path
	tiny.Arc(40, 40, 0.25, 0, 2*math.Pi)
	tiny.Close()
	opTiny := Operation{Path: &tiny, Transform: Transform{Scale: 1}, Stroke: &StrokeStyle{Width: 32, Join: JoinMiter}, Tolerance: 0.25}
	shTiny, ok := opTiny.Shape()
	if !ok {
		t.Fatal("tiny radius wide stroke failed")
	}
	loT, hiT, _ := shTiny.Bounds()
	if hiT.X-40 > 17 || 40-loT.X > 17 || hiT.Y-40 > 17 || 40-loT.Y > 17 {
		t.Errorf("tiny radius wide stroke spiked past r+hw=16.25: lo=%+v hi=%+v", loT, hiT)
	}
}

func TestLargeCircleStrokeFlatteningSegmentsAndSagitta(t *testing.T) {
	t.Parallel()
	const (
		cx, cy = 52040.0, 40.0
		r      = 52000.0
		tol    = 0.25
		hw     = 1.0
	)
	var p Path
	p.Arc(cx, cy, r, 0, 2*math.Pi)
	p.Close()
	if got := arcSteps(r, 2*math.Pi, tol, hw); got != 1014 {
		t.Fatalf("arcSteps(52000, 2pi, 0.25, 1) = %d, want 1014", got)
	}
	cs, ok := flatten(&p, Transform{Scale: 1}, tol, hw, false)
	if !ok || len(cs) != 1 {
		t.Fatalf("flatten failed: ok=%v contours=%d", ok, len(cs))
	}
	pts := cs[0].Pts
	if len(pts) < 1014 {
		t.Fatalf("large circle flattened to only %d pts, want >= 1014", len(pts))
	}
	maxSag := 0.0
	for i := range pts {
		a, b := pts[i], pts[(i+1)%len(pts)]
		mx, my := (a.X+b.X)*0.5, (a.Y+b.Y)*0.5
		if sag := math.Abs(r - math.Hypot(mx-cx, my-cy)); sag > maxSag {
			maxSag = sag
		}
	}
	if !(maxSag < tol) {
		t.Fatalf("large circle max chord sagitta = %v, want < %v", maxSag, tol)
	}
	op := Operation{
		Path:      &p,
		Transform: Transform{Scale: 1},
		Stroke:    &StrokeStyle{Width: 2, Cap: CapButt, Join: JoinMiter},
		Paint:     Paint{Color: scene.Color{B: 1, A: 1}},
		Tolerance: tol,
	}
	sh, ok := op.Shape()
	if !ok {
		t.Fatal("large circle op.Shape failed")
	}
	img := RasterizeClipped(sh, image.Rect(0, 0, 80, 80), op.Paint, nil)
	if img == nil || img.RGBAAt(40, 40).A == 0 || img.RGBAAt(39, 40).A == 0 || img.RGBAAt(36, 40).A != 0 {
		t.Fatalf("unexpected local pixels at (39,40)/(40,40)/(36,40)")
	}
}

func TestGradientColumnNormalizationExtremeAspectAndSingularity(t *testing.T) {
	t.Parallel()
	stops := []Stop{
		{Offset: 0, Color: scene.Color{R: 1, A: 1}},
		{Offset: 1, Color: scene.Color{B: 1, A: 1}},
	}
	// 1. Uniform tiny scale 0x1p-122 preserves heterogeneous linear & radial shading.
	tTiny := AffineTransform(0x1p-122, 0, 0, 0x1p-122, 0, 0)
	sCoord := float32(0x1p127) // scales to 32px without float32 overflow
	var rectTiny Path
	rectTiny.MoveTo(0, 0)
	rectTiny.LineTo(sCoord, 0)
	rectTiny.LineTo(sCoord, sCoord)
	rectTiny.LineTo(0, sCoord)
	rectTiny.Close()
	for _, radial := range []bool{false, true} {
		p0, p1 := tTiny.Apply(0, 0), tTiny.Apply(0, float64(sCoord))
		a, b, c, d, _, _ := tTiny.Matrix()
		g := &Gradient{X0: p0.X, Y0: p0.Y, X1: p1.X, Y1: p1.Y, Radius: float64(sCoord), Radial: radial, HasMatrix: true, A: a, B: b, C: c, D: d, Stops: stops}
		op := Operation{Path: &rectTiny, Transform: tTiny, FillRule: FillNonZero, Paint: Paint{Gradient: g}, Tolerance: 0.25}
		sh, ok := op.Shape()
		if !ok {
			t.Fatalf("tiny-scale radial=%v op.Shape failed", radial)
		}
		img := RasterizeClipped(sh, image.Rect(0, 0, 32, 32), op.Paint, nil)
		top, bot := img.RGBAAt(4, 4), img.RGBAAt(28, 28)
		if top.A != 255 || bot.A != 255 || top.R <= 180 || bot.B <= 180 || top == bot {
			t.Fatalf("tiny-scale radial=%v gradient collapsed: top=%v bot=%v", radial, top, bot)
		}
	}

	// 2. High-aspect invertible transform Scale(0x1p20, 0x1p-20) on (0,0,0x1p-14,0x1p26) -> 64x64px.
	tAspect := AffineTransform(0x1p20, 0, 0, 0x1p-20, 0, 0)
	wU, hU := float32(0x1p-14), float32(0x1p26)
	var rectAsp Path
	rectAsp.MoveTo(0, 0)
	rectAsp.LineTo(wU, 0)
	rectAsp.LineTo(wU, hU)
	rectAsp.LineTo(0, hU)
	rectAsp.Close()
	for _, radial := range []bool{false, true} {
		p0, p1 := tAspect.Apply(0, 0), tAspect.Apply(0, float64(hU))
		a, b, c, d, _, _ := tAspect.Matrix()
		g := &Gradient{X0: p0.X, Y0: p0.Y, X1: p1.X, Y1: p1.Y, Radius: float64(hU), Radial: radial, HasMatrix: true, A: a, B: b, C: c, D: d, Stops: stops}
		if !radial {
			if _, _, ok := linearGradientStep(g); !ok {
				t.Fatal("linearGradientStep falsely rejected invertible high-aspect matrix")
			}
		}
		op := Operation{Path: &rectAsp, Transform: tAspect, FillRule: FillNonZero, Paint: Paint{Gradient: g}, Tolerance: 0.25}
		sh, ok := op.Shape()
		if !ok {
			t.Fatalf("high-aspect radial=%v op.Shape failed", radial)
		}
		img := RasterizeClipped(sh, image.Rect(0, 0, 64, 64), op.Paint, nil)
		pxTop, pxBot := img.RGBAAt(32, 8), img.RGBAAt(32, 56)
		if pxTop.A != 255 || pxTop.R < 180 || pxTop.B > 100 || pxBot.B < 180 || pxBot.R > 100 {
			t.Fatalf("high-aspect radial=%v degraded: (32,8)=%v (32,56)=%v", radial, pxTop, pxBot)
		}
	}

	// 3. True singular & near-canceling singular matrices must degenerate cleanly to final stop (blue).
	var unitRect Path
	unitRect.MoveTo(0, 0)
	unitRect.LineTo(16, 0)
	unitRect.LineTo(16, 16)
	unitRect.LineTo(0, 16)
	unitRect.Close()
	shUnit, _ := (&Operation{Path: &unitRect, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Tolerance: 0.25}).Shape()
	for _, m := range [][4]float64{
		{1, 2, 2, 4},
		{1, 1, 1, 1 + 1e-13},
	} {
		gLin := &Gradient{X0: 0, Y0: 0, X1: 16, Y1: 16, HasMatrix: true, A: m[0], B: m[1], C: m[2], D: m[3], Stops: stops}
		if _, _, ok := linearGradientStep(gLin); ok {
			t.Errorf("singular matrix %v unexpectedly succeeded in linearGradientStep", m)
		}
		imgLin := RasterizeClipped(shUnit, image.Rect(0, 0, 16, 16), Paint{Gradient: gLin}, nil)
		if got := imgLin.RGBAAt(8, 8); got != (color.RGBA{0, 0, 255, 255}) {
			t.Errorf("singular linear matrix %v pixel = %v, want fallback last stop blue", m, got)
		}
		gRad := &Gradient{X0: 0, Y0: 0, Radius: 16, Radial: true, HasMatrix: true, A: m[0], B: m[1], C: m[2], D: m[3], Stops: stops}
		imgRad := RasterizeClipped(shUnit, image.Rect(0, 0, 16, 16), Paint{Gradient: gRad}, nil)
		if got := imgRad.RGBAAt(8, 8); got != (color.RGBA{0, 0, 255, 255}) {
			t.Errorf("singular radial matrix %v pixel = %v, want fallback last stop blue", m, got)
		}
	}
}

func TestLinearGradientHasUserDirZeroNoiseAndCacheKeys(t *testing.T) {
	t.Parallel()
	// Reproduce rotated + extreme-aspect transform:
	// M = Scale(3, 0x1p32) * Rotate(0x1p-30) * Scale(0x1p14, 0x1p-46).
	th := 0x1p-30
	cs, sn := math.Cos(th), math.Sin(th)
	a := 3 * cs * 0x1p14
	b := -3 * sn * 0x1p-46
	c := 0x1p32 * sn * 0x1p14
	d := 0x1p32 * cs * 0x1p-46
	ux, uy := 0x1p-10, 0.0
	tCompose := AffineTransform(a, b, c, d, 0, 0)
	p0, p1 := tCompose.Apply(0, 0), tCompose.Apply(ux, uy)
	stops := []Stop{
		{Offset: 0, Color: scene.Color{R: 1, A: 1}},
		{Offset: 1, Color: scene.Color{B: 1, A: 1}},
	}
	g := &Gradient{
		X0: p0.X, Y0: p0.Y, X1: p1.X, Y1: p1.Y,
		UX: ux, UY: uy, HasMatrix: true, HasUserDir: true,
		A: a, B: b, C: c, D: d, Stops: stops,
	}
	gx, gy, ok := linearGradientStep(g)
	if !ok {
		t.Fatal("linearGradientStep with HasUserDir=true failed")
	}
	if math.Abs(gx-1.0/48.0) > 1e-6 || math.Abs(gy) > 1e-6 {
		t.Fatalf("linearGradientStep = (%v, %v), want (~%v, ~0)", gx, gy, 1.0/48.0)
	}

	// Non-finite UX/UY under HasUserDir must safely reject.
	gBad := *g
	gBad.UX = math.NaN()
	if _, _, ok := linearGradientStep(&gBad); ok {
		t.Fatal("non-finite UX should fail linearGradientStep")
	}

	// Cache key must distinguish HasUserDir=false vs true, distinct UX/UY, and normalize -0.0 == +0.0.
	var rect Path
	rect.MoveTo(0, 0)
	rect.LineTo(0x1p-10, 0)
	rect.LineTo(0x1p-10, 0x1p20)
	rect.LineTo(0, 0x1p20)
	rect.Close()
	reg := image.Rect(0, 0, 128, 128)

	gNoDir := *g
	gNoDir.HasUserDir, gNoDir.UX, gNoDir.UY = false, 0, 0
	gAltDir := *g
	gAltDir.UX = ux * 2
	gNegZero := *g
	gNegZero.UY = math.Copysign(0, -1)

	kDir := (&Operation{Path: &rect, Transform: tCompose, FillRule: FillNonZero, Paint: Paint{Gradient: g}, Tolerance: 0.25}).Key(reg)
	kNoDir := (&Operation{Path: &rect, Transform: tCompose, FillRule: FillNonZero, Paint: Paint{Gradient: &gNoDir}, Tolerance: 0.25}).Key(reg)
	kAltDir := (&Operation{Path: &rect, Transform: tCompose, FillRule: FillNonZero, Paint: Paint{Gradient: &gAltDir}, Tolerance: 0.25}).Key(reg)
	kNegZero := (&Operation{Path: &rect, Transform: tCompose, FillRule: FillNonZero, Paint: Paint{Gradient: &gNegZero}, Tolerance: 0.25}).Key(reg)
	if kDir == kNoDir || kDir == kAltDir || kNoDir == kAltDir {
		t.Fatalf("HasUserDir cache keys collided: dir=%#x noDir=%#x altDir=%#x", kDir, kNoDir, kAltDir)
	}
	if kDir != kNegZero {
		t.Fatalf("negative zero UY key failed to normalize: pos=%#x neg=%#x", kDir, kNegZero)
	}
}

func TestUserStrokePowerOfTwoWorkScaleAndFallback(t *testing.T) {
	t.Parallel()
	// 1. Extreme high zoom anisotropic stroke: Scale(2^38, 2^37), r=2^-34, w=2^-36, translated to (40,40).
	var circle Path
	circle.Arc(0, 0, 0x1p-34, 0, 2*math.Pi)
	circle.Close()
	tHigh := AffineTransform(0x1p38, 0, 0, 0x1p37, 40, 40)
	opHigh := Operation{
		Path:              &circle,
		Transform:         tHigh,
		Stroke:            &StrokeStyle{Width: 0x1p-36, Cap: CapButt, Join: JoinRound},
		StrokeInUserSpace: true,
		Paint:             Paint{Color: scene.Color{B: 1, A: 1}},
		Tolerance:         0.25,
	}
	csHigh, okFHigh := flatten(&circle, Transform{Scale: 1}, max(math.SmallestNonzeroFloat64, 0.25/tHigh.MaxScale()), opHigh.Stroke.Width/2, false)
	if !okFHigh || len(csHigh) != 1 || len(csHigh[0].Pts) != 21 || csHigh[0].Pts[0] != csHigh[0].Pts[20] {
		t.Fatalf("high-scale circle flatten invalid: ok=%v pts=%d", okFHigh, len(csHigh[0].Pts))
	}
	shHigh, ok := opHigh.Shape()
	if !ok || shHigh.Polygons() != 2 {
		t.Fatalf("high-scale user stroke failed: ok=%v polys=%d pts=%d", ok, shHigh.Polygons(), len(shHigh.Pts))
	}
	lo, hi, okB := shHigh.Bounds()
	if !okB || lo.X < 21.5 || hi.X > 58.5 || lo.Y < 30.5 || hi.Y > 49.5 {
		t.Fatalf("high-scale user stroke bounds = [%v..%v], want ~[22..58]x[31..49]", lo, hi)
	}
	imgHigh := RasterizeClipped(shHigh, image.Rect(0, 0, 80, 80), opHigh.Paint, nil)
	if imgHigh == nil || imgHigh.RGBAAt(40, 40).A != 0 || imgHigh.RGBAAt(24, 40).A != 255 {
		t.Fatalf("high-scale ring pixels invalid: centerA=%d ringA=%d",
			imgHigh.RGBAAt(40, 40).A, imgHigh.RGBAAt(24, 40).A)
	}

	// 2. T04: Symmetric extreme shrink: Scale(2^-20, 2^-21), r=2^24, w=2^22 -> 19 segments, exact closure, identical pixels.
	var bigCircle Path
	bigCircle.Arc(0, 0, 0x1p24, 0, 2*math.Pi)
	bigCircle.Close()
	tLow := AffineTransform(0x1p-20, 0, 0, 0x1p-21, 40, 40)
	opLow := Operation{
		Path:              &bigCircle,
		Transform:         tLow,
		Stroke:            &StrokeStyle{Width: 0x1p22, Cap: CapButt, Join: JoinRound},
		StrokeInUserSpace: true,
		Paint:             Paint{Color: scene.Color{B: 1, A: 1}},
		Tolerance:         0.25,
	}
	csLow, okFLow := flatten(&bigCircle, Transform{Scale: 1}, max(math.SmallestNonzeroFloat64, 0.25/tLow.MaxScale()), opLow.Stroke.Width/2, false)
	if !okFLow || len(csLow) != 1 || len(csLow[0].Pts) != 21 || csLow[0].Pts[0] != csLow[0].Pts[20] {
		t.Fatalf("low-scale circle 19-seg closure failed: ok=%v pts=%d", okFLow, len(csLow[0].Pts))
	}
	dedupLow, _ := (&outliner{eps: opLow.strokeEps(tLow.MaxScale())}).dedup(csLow[0].Pts, nil, true)
	if len(dedupLow) != 19 {
		t.Fatalf("low-scale dedup left %d points (closing seam not eliminated), want 19", len(dedupLow))
	}
	shLow, ok := opLow.Shape()
	if !ok || shLow.Polygons() != 2 || len(shLow.Pts) != len(shHigh.Pts) {
		t.Fatalf("tiny-scale user stroke mismatch: ok=%v polys=%d pts=%d vs %d", ok, shLow.Polygons(), len(shLow.Pts), len(shHigh.Pts))
	}
	imgLow := RasterizeClipped(shLow, image.Rect(0, 0, 80, 80), opLow.Paint, nil)
	if imgLow == nil || !slices.Equal(imgLow.Pix, imgHigh.Pix) {
		t.Fatalf("tiny-scale shrunk ring differs from high-scale ring")
	}

	// 3. Dashed anisotropic extreme zoom preserves dashes and gaps cleanly.
	var dashLine Path
	dashLine.MoveTo(-0x1p-34, 0)
	dashLine.LineTo(0x1p-34, 0)
	opDash := Operation{
		Path:              &dashLine,
		Transform:         tHigh,
		Stroke:            &StrokeStyle{Width: 0x1p-36, Cap: CapButt, Dash: []float64{0x1p-35, 0x1p-35}, DashOffset: 0x1p-36},
		StrokeInUserSpace: true,
		Paint:             Paint{Color: scene.Color{B: 1, A: 1}},
		Tolerance:         0.25,
	}
	shDash, ok := opDash.Shape()
	if !ok {
		t.Fatal("dashed high-scale user stroke failed")
	}
	imgDash := RasterizeClipped(shDash, image.Rect(0, 0, 80, 80), opDash.Paint, nil)
	if imgDash == nil || imgDash.RGBAAt(26, 40).A != 255 || imgDash.RGBAAt(32, 40).A != 0 || imgDash.RGBAAt(40, 40).A != 255 || imgDash.RGBAAt(48, 40).A != 0 || imgDash.RGBAAt(54, 40).A != 255 {
		t.Fatalf("dashed high-scale pixels unexpected: x=26:%d x=32:%d x=40:%d x=48:%d x=54:%d",
			imgDash.RGBAAt(26, 40).A, imgDash.RGBAAt(32, 40).A, imgDash.RGBAAt(40, 40).A, imgDash.RGBAAt(48, 40).A, imgDash.RGBAAt(54, 40).A)
	}

	// 4. Rescale overflow/underflow guards fall back cleanly to k=1 without corrupting finite inputs.
	var tinyLine Path
	tinyLine.MoveTo(0, 0)
	tinyLine.LineTo(1, 0)
	// Width * k overflows float64 when Scale is large: falls back to k=1 and post.Apply hits finite/non-finite check cleanly.
	opOverflow := Operation{
		Path:              &tinyLine,
		Transform:         AffineTransform(0x1p20, 0, 0, 0x1p19, 0, 0),
		Stroke:            &StrokeStyle{Width: math.MaxFloat64 / 4, Cap: CapButt},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}
	if shOv, okOv := opOverflow.Shape(); okOv || shOv != nil {
		t.Fatalf("true float64 overflow stroke should return (nil, false), got ok=%v sh=%v", okOv, shOv)
	}

	// Positive dash underflowing to zero when multiplied by tiny k falls back cleanly to k=1 (preserves non-zero dashes).
	opDashUnder := Operation{
		Path:              &tinyLine,
		Transform:         AffineTransform(0x1p-20, 0, 0, 0x1p-21, 0, 0),
		Stroke:            &StrokeStyle{Width: 1, Cap: CapButt, Dash: []float64{0x1p-1060, 0x1p-1060}},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}
	shUnder, okUnder := opDashUnder.Shape()
	if !okUnder || shUnder.Polygons() == 0 {
		t.Fatalf("tiny non-zero dash returned empty: ok=%v polys=%d", okUnder, shUnder.Polygons())
	}
	if loU, hiU, okBU := shUnder.Bounds(); !okBU || hiU.Y <= loU.Y || loU.X != 0 || hiU.X <= 0 {
		t.Fatalf("tiny non-zero dash bounds invalid: ok=%v [%v..%v]", okBU, loU, hiU)
	}
}

func TestOperationUserSpaceEpsAndExactRectR5(t *testing.T) {
	const kappa = 4.0 * (math.Sqrt2 - 1.0) / 3.0
	cubicEllipse := func(rx, ry float32) *Path {
		var p Path
		kx, ky := float32(float64(rx)*kappa), float32(float64(ry)*kappa)
		p.MoveTo(rx, 0)
		p.CubicTo(rx, ky, kx, ry, 0, ry)
		p.CubicTo(-kx, ry, -rx, ky, -rx, 0)
		p.CubicTo(-rx, -ky, -kx, -ry, 0, -ry)
		p.CubicTo(kx, -ry, rx, -ky, rx, 0)
		p.Close()
		return &p
	}

	// T01: Scale(512, 1024) tiny ellipse (rx=2^-32, ry=2^-30, W=2^-5) -> 8x16 solid + heterochromatic gradient.
	t01Mat := AffineTransform(512, 0, 0, 1024, 40, 40)
	gradRB := &Gradient{
		X0: 32, Y0: 40, X1: 48, Y1: 40,
		Stops: []Stop{{Offset: 0, Color: scene.Color{R: 1, A: 1}}, {Offset: 1, Color: scene.Color{B: 1, A: 1}}},
	}
	shT01, okT01 := (&Operation{
		Path:              cubicEllipse(0x1p-32, 0x1p-30),
		Transform:         t01Mat,
		Stroke:            &StrokeStyle{Width: 0x1p-5, Join: JoinRound},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}).Shape()
	if !okT01 || shT01.Polygons() == 0 {
		t.Fatalf("T01 ellipse Shape failed: ok=%v polys=%d", okT01, shT01.Polygons())
	}
	imgT01S := RasterizeClipped(shT01, image.Rect(0, 0, 80, 80), Paint{Color: scene.Color{B: 1, A: 1}}, nil)
	imgT01G := RasterizeClipped(shT01, image.Rect(0, 0, 80, 80), Paint{Gradient: gradRB}, nil)
	if imgT01S.RGBAAt(40, 40).A != 255 || imgT01S.RGBAAt(45, 40).A != 255 || imgT01S.RGBAAt(40, 52).A != 255 || imgT01S.RGBAAt(55, 40).A != 0 {
		t.Fatalf("T01 solid pixels wrong: (40,40)=%v (45,40)=%v (40,52)=%v (55,40)=%v",
			imgT01S.RGBAAt(40, 40), imgT01S.RGBAAt(45, 40), imgT01S.RGBAAt(40, 52), imgT01S.RGBAAt(55, 40))
	}
	if pxL, pxR := imgT01G.RGBAAt(34, 40), imgT01G.RGBAAt(46, 40); !(pxL.R > pxL.B && pxR.B > pxR.R && pxL.A == 255 && pxR.A == 255) {
		t.Fatalf("T01 gradient direction lost: left=%v right=%v", pxL, pxR)
	}

	// T02: Scale(2, 1) super-flat ellipse (rx=2^-21, ry=2^-51, W=16) stays solid without spikes or center holes.
	shT02, okT02 := (&Operation{
		Path:              cubicEllipse(0x1p-21, 0x1p-51),
		Transform:         AffineTransform(2, 0, 0, 1, 40, 40),
		Stroke:            &StrokeStyle{Width: 16, Join: JoinRound},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}).Shape()
	if !okT02 || shT02.Polygons() == 0 {
		t.Fatalf("T02 flat ellipse Shape failed: ok=%v", okT02)
	}
	imgT02 := RasterizeClipped(shT02, image.Rect(0, 0, 80, 80), Paint{Color: scene.Color{B: 1, A: 1}}, nil)
	if imgT02.RGBAAt(40, 40).A != 255 || imgT02.RGBAAt(33, 40).A != 255 || imgT02.RGBAAt(47, 40).A != 255 || imgT02.RGBAAt(40, 52).A != 0 {
		t.Fatalf("T02 pixels wrong: (40,40)=%v (33,40)=%v (47,40)=%v (40,52)=%v",
			imgT02.RGBAAt(40, 40), imgT02.RGBAAt(33, 40), imgT02.RGBAAt(47, 40), imgT02.RGBAAt(40, 52))
	}

	// T03: Scale(2^-20, 2^-21) diagonal CapSquare keeps 45-degree tangent with ~(22.6274, 11.3137) half-projection.
	var diag Path
	diag.MoveTo(0, 0)
	diag.LineTo(0x1p-12, 0x1p-12)
	shT03, okT03 := (&Operation{
		Path:              &diag,
		Transform:         AffineTransform(0x1p-20, 0, 0, 0x1p-21, 40, 40),
		Stroke:            &StrokeStyle{Width: 0x1p25, Cap: CapSquare},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}).Shape()
	lo3, hi3, okB3 := shT03.Bounds()
	wantHX, wantHY := 16*math.Sqrt2, 8*math.Sqrt2
	if !okT03 || !okB3 || math.Abs((hi3.X-40)-wantHX) > 0.05 || math.Abs((hi3.Y-40)-wantHY) > 0.05 {
		t.Fatalf("T03 diagonal CapSquare bounds = [%v..%v], want ±(%v,%v) around 40", lo3, hi3, wantHX, wantHY)
	}
	if img3 := RasterizeClipped(shT03, image.Rect(0, 0, 80, 80), black, nil); img3.RGBAAt(58, 40).A != 255 || img3.RGBAAt(60, 40).A < 200 {
		t.Fatalf("T03 pixels (58,40)=%d (60,40)=%d, want 255 and >=200", img3.RGBAAt(58, 40).A, img3.RGBAAt(60, 40).A)
	}

	// T05: Tiny non-zero DashOffset (2^-1060) keeps initial gap on Dash=[0, 2^24] while offset=0 paints dot.
	var zeroSeg Path
	zeroSeg.MoveTo(0, 0)
	zeroSeg.LineTo(0, 0)
	opOff := Operation{
		Path:              &zeroSeg,
		Transform:         AffineTransform(0x1p-20, 0, 0, 0x1p-21, 40, 40),
		Stroke:            &StrokeStyle{Width: 0x1p25, Cap: CapRound, Dash: []float64{0, 0x1p24}, DashOffset: 0x1p-1060},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}
	if shOff, okOff := opOff.Shape(); !okOff || shOff.Polygons() != 0 {
		t.Fatalf("T05 positive DashOffset=2^-1060 should land in gap (0 polys), got ok=%v polys=%d", okOff, shOff.Polygons())
	}
	opZeroOff := opOff
	stZeroOff := *opOff.Stroke
	stZeroOff.DashOffset = 0
	opZeroOff.Stroke = &stZeroOff
	if shZ, okZ := opZeroOff.Shape(); !okZ || shZ.Polygons() != 1 {
		t.Fatalf("T05 DashOffset=0 should land in dash dot (1 poly), got ok=%v polys=%d", okZ, shZ.Polygons())
	}

	// T06 & T07: High vertical scale 2^960 (large Y=2^100) and CapSquare end extension at 2^1023 both stay finite.
	var v960 Path
	v960.MoveTo(0, 0)
	v960.LineTo(0, 0x1p100)
	if sh6, ok6 := (&Operation{Path: &v960, Transform: AffineTransform(0x1p960, 0, 0, 1, 0, 0), Stroke: &StrokeStyle{Width: 1}, StrokeInUserSpace: true, Tolerance: 0.25}).Shape(); !ok6 || sh6.Polygons() != 1 {
		t.Fatalf("T06 Scale(2^960,1) failed: ok=%v polys=%d", ok6, sh6.Polygons())
	}
	var v1023 Path
	v1023.MoveTo(0, 0)
	v1023.LineTo(0, 1.75)
	sh7, ok7 := (&Operation{Path: &v1023, Transform: AffineTransform(0x1p1023, 0, 0, 1, 0, 0), Stroke: &StrokeStyle{Width: 1, Cap: CapSquare, Join: JoinRound}, StrokeInUserSpace: true, Tolerance: 0.25}).Shape()
	if !ok7 || sh7.Polygons() != 1 {
		t.Fatalf("T07 Scale(2^1023,1) CapSquare failed: ok=%v polys=%d", ok7, sh7.Polygons())
	}

	// T08: Multi-subpath dashed path under Scale(2, 1) shares user eps across preflight and outliner without extra dash slice allocs.
	var multi Path
	multi.MoveTo(0, 40)
	multi.LineTo(20, 40)
	multi.MoveTo(0, 50)
	multi.LineTo(20, 50)
	evenDash := []float64{4, 4}
	opMulti := &Operation{
		Path:              &multi,
		Transform:         AffineTransform(2, 0, 0, 1, 0, 0),
		Stroke:            &StrokeStyle{Width: 2, Cap: CapButt, Dash: evenDash},
		StrokeInUserSpace: true,
		Tolerance:         0.25,
	}
	sh8, ok8 := opMulti.Shape()
	if !ok8 || sh8.Polygons() != 6 {
		t.Fatalf("T08 multi-subpath dash Shape got ok=%v polys=%d, want 6", ok8, sh8.Polygons())
	}
	if !slices.Equal(evenDash, []float64{4, 4}) {
		t.Fatalf("T08 Shape mutated caller Dash slice: %v", evenDash)
	}
	if !paintRaceDetector() {
		allocsUnit := testing.AllocsPerRun(20, func() {
			(&Operation{
				Path:              &multi,
				Transform:         AffineTransform(1, 0, 0, 1, 0, 0),
				Stroke:            &StrokeStyle{Width: 2, Cap: CapButt, Dash: evenDash},
				StrokeInUserSpace: true,
				Tolerance:         0.25,
			}).Shape()
		})
		allocsAniso := testing.AllocsPerRun(20, func() { opMulti.Shape() })
		if allocsAniso > allocsUnit {
			t.Fatalf("T08 Scale(2,1) added extra allocations: %v vs identity %v", allocsAniso, allocsUnit)
		}
	}

	// T16: Exact axis-aligned tiny rect (2^-34 x 2^-34 and 2^-34 x 32) preserves all 4 corners across Joins, Caps, Rotate, Aniso.
	mkRect := func(w, h float32) *Path {
		var p Path
		p.MoveTo(0, 0)
		p.LineTo(w, 0)
		p.LineTo(w, h)
		p.LineTo(0, h)
		p.Close()
		return &p
	}
	for _, rc := range []struct {
		name string
		w, h float32
		xf   Transform
		user bool
		offY float32
	}{
		{"dual_id", 0x1p-34, 0x1p-34, Transform{Scale: 1, DX: 40, DY: 40}, false, 32},
		{"thin_id", 0x1p-34, 32, Transform{Scale: 1, DX: 40, DY: 24}, false, 20},
		{"thin_aniso", 0x1p-34, 32, AffineTransform(2, 0, 0, 1, 40, 24), true, 20},
		{"thin_rot", 0x1p-34, 32, func() Transform {
			sn, cs := math.Sincos(0.7)
			return AffineTransform(cs, -sn, sn, cs, 40, 40)
		}(), true, 40},
	} {
		for _, join := range []Join{JoinMiter, JoinRound, JoinBevel} {
			for _, ccap := range []Cap{CapButt, CapRound, CapSquare} {
				op := Operation{
					Path:              mkRect(rc.w, rc.h),
					Transform:         rc.xf,
					Stroke:            &StrokeStyle{Width: 16, Cap: ccap, Join: join},
					StrokeInUserSpace: rc.user,
					Tolerance:         0.25,
				}
				sh, ok := op.Shape()
				if !ok || sh.Polygons() == 0 {
					t.Fatalf("T16 %s join=%d cap=%d failed: ok=%v polys=%d", rc.name, join, ccap, ok, sh.Polygons())
				}
				if rc.h == 32 && !rc.user && join == JoinMiter {
					if img := RasterizeClipped(sh, image.Rect(0, 0, 80, 80), black, nil); img.RGBAAt(40, int(rc.offY)).A != 255 {
						t.Fatalf("T16 %s JoinMiter missing end coverage at (40,%v)", rc.name, rc.offY)
					}
				}
			}
		}
	}

	// T17: True zero-length open segments preserve ADR-093 semantics (Butt empty, Round disc, Square box).
	for _, ccap := range []Cap{CapButt, CapRound, CapSquare} {
		sh17, ok17 := (&Operation{
			Path:              &zeroSeg,
			Transform:         AffineTransform(2, 0, 0, 1, 40, 40),
			Stroke:            &StrokeStyle{Width: 16, Cap: ccap},
			StrokeInUserSpace: true,
			Tolerance:         0.25,
		}).Shape()
		if !ok17 {
			t.Fatalf("T17 cap=%d failed", ccap)
		}
		wantPolys := 1
		if ccap == CapButt {
			wantPolys = 0
		}
		if sh17.Polygons() != wantPolys {
			t.Fatalf("T17 cap=%d polys=%d, want %d", ccap, sh17.Polygons(), wantPolys)
		}
	}

	// T18: Bounds strictly enclose Shape vertices for extreme ops, and Fill vs Stroke keys never collide.
	reg := image.Rect(0, 0, 80, 80)
	for _, op := range []*Operation{
		{Path: cubicEllipse(0x1p-32, 0x1p-30), Transform: t01Mat, Stroke: &StrokeStyle{Width: 0x1p-5, Join: JoinRound}, StrokeInUserSpace: true, Paint: Paint{Gradient: gradRB}, Tolerance: 0.25},
		{Path: mkRect(0x1p-34, 32), Transform: Transform{Scale: 1, DX: 40, DY: 24}, Stroke: &StrokeStyle{Width: 16, Join: JoinMiter}, Paint: Paint{Gradient: gradRB}, Tolerance: 0.25},
	} {
		bLo, bHi, okB := op.Bounds()
		sh, okS := op.Shape()
		if !okB || !okS {
			t.Fatalf("T18 Bounds/Shape failed: %v %v", okB, okS)
		}
		for _, pt := range sh.Pts {
			if pt.X < bLo.X-1e-6 || pt.X > bHi.X+1e-6 || pt.Y < bLo.Y-1e-6 || pt.Y > bHi.Y+1e-6 {
				t.Fatalf("T18 shape pt %v escaped Bounds [%v..%v]", pt, bLo, bHi)
			}
		}
		opFill := *op
		opFill.Stroke = nil
		if op.Key(reg) == opFill.Key(reg) {
			t.Fatal("T18 gradient fill vs stroke Key collided")
		}
	}
}
