package paint

import (
	"image"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

// series returns a 1000-point line chart path across a 1200×400 logical
// plot (2400×800 physical pixels at scale 2).
func series() *Path {
	rng := rand.New(rand.NewPCG(1, 2))
	p := &Path{}
	v := 200.0
	for i := range 1000 {
		v += rng.NormFloat64() * 12
		v = max(10, min(390, v))
		x := float32(i) * 1200 / 999
		y := float32(v + 60*math.Sin(float64(i)/40))
		y = max(1, min(399, y))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	return p
}

var benchClip = scene.Rect{W: 2400, H: 800}

func strokeSeries(b *testing.B, join Join) {
	p := series()
	st := StrokeStyle{Width: 3, Join: join, Cap: CapRound}
	b.ReportAllocs()
	o := &Operation{Path: p, Transform: Transform{Scale: 2}, Stroke: &st, Paint: black, Tolerance: 0.25}
	for b.Loop() {
		lo, hi, _ := o.Bounds()
		r := BoxRegion(lo, hi, benchClip)
		o.Key(r)
		s, _ := o.Shape()
		if Rasterize(s, r, black) == nil {
			b.Fatal("not rasterized")
		}
	}
}

// BenchmarkStroke1000 is the ADR-006 target: a 1000-point series stroked
// over 1200×400 logical pixels at scale 2, the full pipeline (flatten,
// stroke, region, key, rasterize and color) in at most 3 ms.
func BenchmarkStroke1000Miter(b *testing.B) { strokeSeries(b, JoinMiter) }

// BenchmarkStroke1000Round is the same with round joins and caps.
func BenchmarkStroke1000Round(b *testing.B) { strokeSeries(b, JoinRound) }

// BenchmarkTiles1000 is the series of BenchmarkStroke1000Round as coverage
// tiles (E1): the full pipeline with every touched tile rasterized.
func BenchmarkTiles1000(b *testing.B) {
	st := StrokeStyle{Width: 3, Join: JoinRound, Cap: CapRound}
	o := &Operation{Path: series(), Transform: Transform{Scale: 2}, Stroke: &st, Paint: black, Tolerance: 0.25}
	b.ReportAllocs()
	tiles := 0
	for b.Loop() {
		lo, hi, _ := o.Bounds()
		r, _ := TileRegion(lo, hi)
		o.CoverageKey(r)
		s, _ := o.Shape()
		t := NewTiles(s, r)
		t.Draw(r, func(int, image.Point, *image.Alpha) {})
		tiles = t.Touched()
	}
	b.ReportMetric(float64(tiles), "tiles")
}

// BenchmarkCacheHit1000 is the per-frame cost of a cache hit: bounds,
// region and key, without flattening or stroking (D156).
func BenchmarkCacheHit1000(b *testing.B) {
	st := StrokeStyle{Width: 3, Cap: CapRound}
	o := &Operation{Path: series(), Transform: Transform{Scale: 2}, Stroke: &st, Paint: black, Tolerance: 0.25}
	b.ReportAllocs()
	for b.Loop() {
		lo, hi, _ := o.Bounds()
		o.Key(BoxRegion(lo, hi, benchClip))
	}
}

// BenchmarkAreaGradient fills the area under the series with a vertical
// gradient.
func BenchmarkAreaGradient(b *testing.B) {
	p := series()
	p.LineTo(1200, 400)
	p.LineTo(0, 400)
	p.Close()
	g := &Gradient{X1: 0, Y1: 800, Stops: []Stop{{0, scene.Color{R: 0.2, G: 0.4, B: 0.9, A: 0.5}}, {1, scene.Color{R: 0.2, G: 0.4, B: 0.9}}}}
	b.ReportAllocs()
	for b.Loop() {
		cs, _ := Flatten(p, Transform{Scale: 2}, 0.25)
		s := FillShape(cs)
		r := Region(s, benchClip)
		Rasterize(s, r, Paint{Gradient: g})
	}
}

// BenchmarkFillEvenOdd rasterizes a multi-contour even-odd shape (concentric
// rings + pentagram star) via both full-region Rasterize and 64×64 Tiles.
func BenchmarkFillEvenOdd(b *testing.B) {
	p := &Path{}
	p.Arc(128, 128, 110, 0, 2*math.Pi)
	p.Close()
	p.Arc(128, 128, 60, 0, 2*math.Pi)
	p.Close()
	for k := range 5 {
		ang := -math.Pi/2 + float64(k)*4*math.Pi/5
		x, y := float32(128+95*math.Cos(ang)), float32(128+95*math.Sin(ang))
		if k == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	p.Close()
	o := &Operation{Path: p, Transform: Transform{Scale: 1}, FillRule: FillEvenOdd, Paint: black, Tolerance: 0.25}
	lo, hi, _ := o.Bounds()
	r := BoxRegion(lo, hi, scene.Rect{W: 256, H: 256})
	s, _ := o.Shape()

	b.Run("Rasterize", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if Rasterize(s, r, black) == nil {
				b.Fatal("not rasterized")
			}
		}
	})
	b.Run("Tiles", func(b *testing.B) {
		tr, _ := TileRegion(lo, hi)
		b.ReportAllocs()
		for b.Loop() {
			tl := NewTiles(s, tr)
			tl.Draw(tr, func(int, image.Point, *image.Alpha) {})
		}
	})
}

func denseRowShape(cubic bool) *Shape {
	p := new(Path)
	var u, v float32
	for i := 0; i < 2016; i++ {
		x, y := 8+654*float32(i)/2015, float32(300)
		if i%5 == 0 {
			y -= float32((43*i+7*(i/11))%13) / 2
		}
		if i%173 == 0 {
			y = 300 - 2*float32(100+i%29)
		}
		if i == 0 {
			p.MoveTo(x, y)
		} else if cubic {
			d := (x - u) / 3
			p.CubicTo(u+d, v, x-d, y, x, y)
		} else {
			p.LineTo(x, y)
		}
		u, v = x, y
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 4, Join: JoinRound, Cap: CapRound},
	}
	s, ok := op.Shape()
	if !ok {
		panic("denseRowShape failed")
	}
	return s
}

func benchDenseTileRow(b *testing.B, cubic bool) {
	s := denseRowShape(cubic)
	r := image.Rect(0, 0, 672, 320)
	top := image.Rect(0, 0, 672, 256)
	bottom := image.Rect(0, 256, 672, 320)
	draw := func(int, image.Point, *image.Alpha) {}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		tl := NewTiles(s, r)
		tl.Draw(top, draw)
		b.StartTimer()
		n := tl.Draw(bottom, draw)
		b.StopTimer()
		if n != 11 {
			b.Fatalf("rasterized %d tiles, want 11", n)
		}
		tl.Discard()
		b.StartTimer()
	}
}

// BenchmarkDenseTileRowPolyline benchmarks first-time bottom-row tiling on a
// 2,016-point stroked polyline across a 672x320 region.
func BenchmarkDenseTileRowPolyline(b *testing.B) { benchDenseTileRow(b, false) }

// BenchmarkDenseTileRowCubic benchmarks first-time bottom-row tiling on a
// 2,016-point stroked piecewise-cubic wave across a 672x320 region.
func BenchmarkDenseTileRowCubic(b *testing.B) { benchDenseTileRow(b, true) }
