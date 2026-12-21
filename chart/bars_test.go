package chart

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func TestBarWidthAndHit(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{"dense", 1440}, {"one-pixel", 600}, {"ordinary", 6},
	} {
		for _, kind := range []string{"time", "category"} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				values := make([]float64, tc.n)
				for i := range values {
					values[i] = 1
				}
				c := XY("bars").Padding(0, 10, 0, 10).Layers(Bars(S("n", values)))
				step := float32(600) / float32(tc.n)
				want := step
				if kind == "time" {
					c.XTime(times(t0, time.Minute, tc.n)).Until(times(t0.Add(time.Minute), time.Minute, tc.n))
					if step >= 2 {
						want--
					}
				} else {
					c.XCategories(make([]string, tc.n))
					want *= 1 - bandInner
				}
				r, p, m := render(t, c, 620, 100, drawState{index: -1})
				bars := r.of("rect")
				if len(bars) != tc.n {
					t.Fatalf("drew %d of %d bars", len(bars), tc.n)
				}
				for i, b := range bars {
					if b.w <= 0 || !near(b.w, want) || b.h <= 0 || b.x < p.left || b.x+b.w > p.right {
						t.Fatalf("bar %d = %+v, want width %v inside plot", i, b, want)
					}
					for _, x := range []float32{b.x, b.x + b.w/2, b.x + b.w - 0.001} {
						if got, ok := p.index(m, x, 50); !ok || got != i {
							t.Fatalf("x=%v hit (%d, %v), want bar %d", x, got, ok, i)
						}
					}
					if want < step {
						for _, x := range []float32{b.x - 0.01, b.x + b.w + 0.01} {
							if got, ok := p.index(m, x, 50); ok {
								t.Fatalf("x=%v in gap hit bar %d", x, got)
							}
						}
					}
				}
				for _, x := range []float32{p.left - 0.1, p.right} {
					if _, ok := p.index(m, x, 50); ok {
						t.Fatalf("x=%v outside plot hit a bar", x)
					}
				}
			})
		}
	}
}

func TestBarsLayerUntil(t *testing.T) {
	starts := times(t0, 10*time.Minute, 2)
	short := times(t0.Add(4*time.Minute), 10*time.Minute, 2)
	long := times(t0.Add(8*time.Minute), 10*time.Minute, 2)
	for _, tc := range []struct {
		name           string
		defaults, ends []time.Time
	}{
		{"explicit", nil, short},
		{"default", short, nil},
		{"short-tail", long, short[:1]},
		{"empty", long, []time.Time{}},
		{"missing", nil, nil},
	} {
		for _, order := range []string{"short-first", "long-first"} {
			t.Run(tc.name+"/"+order, func(t *testing.T) {
				a := Bars(S("short", []float64{1, 1}).Color(lightPalette[0])).Until(tc.ends)
				b := Bars(S("long", []float64{2, 2}).Color(lightPalette[1])).Until(long)
				c := XY("bars").XTime(starts).Until(tc.defaults).Padding(0, 0, 0, 0).Layers(a, b)
				longIndex := 1
				if order == "long-first" {
					c.Layers(b, a)
					longIndex = 0
				}
				if tc.name == "missing" {
					if _, err := c.resolve(ui.LightTheme()); err == nil || !strings.Contains(err.Error(), "needs Until") {
						t.Fatalf("layer without Until borrowed its sibling's ends: %v", err)
					}
					return
				}
				r, p, m := render(t, c, 180, 100, drawState{index: -1})
				n := len(tc.ends)
				if tc.ends == nil {
					n = len(tc.defaults)
				}
				bars := r.of("rect")
				if len(bars) != n+2 {
					t.Fatalf("got %d bars, want %d", len(bars), n+2)
				}
				for _, bar := range bars {
					want := float32(79)
					if bar.color == lightPalette[0] {
						want = 39
					}
					if !near(bar.w, want) {
						t.Fatalf("bar %+v, want width %g", bar, want)
					}
				}
				onlyShort := m.withHidden(map[int]bool{longIndex: true})
				onlyLong := m.withHidden(map[int]bool{1 - longIndex: true})
				for i := range starts {
					check := func(model *model, offset float32, want bool) {
						t.Helper()
						x := float32(i*100) + offset
						if got, ok := p.index(model, x, 50); ok != want || ok && got != i {
							t.Fatalf("x=%v hit (%d, %v), want (%d, %v)", x, got, ok, i, want)
						}
					}
					check(m, 60, true)
					check(m, 79.75, false)
					check(onlyLong, 60, true)
					check(onlyShort, 20, i < n)
					check(onlyShort, 40, false)
					want := long[i]
					if i < n {
						want = short[i]
					}
					ends := p.bucketAt(m, i, float32(i*100+20))
					if len(ends) <= i || !ends[i].Equal(want) {
						t.Fatalf("bucket %d at shared x: got ends %v, want end %v", i, ends, want)
					}
				}
			})
		}
	}
}

func TestBarsPointerEnd(t *testing.T) {
	short, long := t0.Add(4*time.Minute), t0.Add(8*time.Minute)
	var tip, click Hover
	w, _ := headless(t, func() ui.Element {
		return XY("bars").XTime([]time.Time{t0}).Padding(0, 0, 0, 0).Layers(
			Bars(S("short", []float64{1})).Until([]time.Time{short}),
			Bars(S("long", []float64{2})).Until([]time.Time{long}),
			Tooltip().Content(func(_ *ui.Cx, h Hover) ui.Element {
				tip = h
				return ui.Text(h.Label)
			}),
		).OnClick(func(_ *ui.Cx, h Hover) { click = h })
	}, 400, 250)
	b := w.Find("root/bars/plot").Bounds
	x, y := b[0]+b[2]*0.75, b[1]+b[3]/2
	w.HoverAt(x, y)
	w.ClickAt(x, y)
	assertHoverEndExact(t, "long-only tooltip", tip.End, long)
	assertHoverEndExact(t, "long-only click", click.End, long)
	if tip.Label != click.Label || !strings.HasSuffix(tip.Label, "09:08") {
		t.Fatalf("tooltip %q, click %q", tip.Label, click.Label)
	}
}

func TestBarExtremeCoordinatesFinite(t *testing.T) {
	c := XY("extreme-bars").
		XCategories([]string{"a", "b"}).
		YDomain(0, 10).
		Layers(Bars(S("v", []float64{1e300, -1e300})).Radius(4))
	r, p, m := render(t, c, 200, 100, drawState{index: -1})
	bars := r.of("rect")
	if len(bars) != 2 {
		t.Fatalf("drew %d bars, want 2", len(bars))
	}
	for i, b := range bars {
		if !finite64(float64(b.x)) || !finite64(float64(b.y)) || !finite64(float64(b.w)) || !finite64(float64(b.h)) {
			t.Fatalf("bar %d has non-finite rect: %+v", i, b)
		}
	}
	if _, _, _, _, ok := m.layers[0].barRect(p, 0, math.Inf(1)); ok {
		t.Fatal("barRect accepted +Inf value")
	}

	starts := []time.Time{t0, t0.Add(time.Minute)}
	ends := []time.Time{t0.Add(10 * time.Minute), t0.Add(2 * time.Minute)}
	tc := XY("zoom-bars").
		XTime(starts).
		XTimeDomain(t0.Add(3*time.Minute), t0.Add(4*time.Minute)).
		Layers(Bars(S("n", []float64{1, 2})).Until(ends))
	_, tp, tm := render(t, tc, 200, 100, drawState{index: -1})
	x0, x1, ok := tp.bandX(0, tm.layers[0].ends)
	if !ok || !finite64(float64(x0)) || !finite64(float64(x1)) || x1 <= x0 {
		t.Fatalf("spanning bucket bandX = (%v, %v, %v)", x0, x1, ok)
	}
	tp.px[0] = float32(math.NaN())
	if _, _, ok := tp.bandX(0, tm.layers[0].ends); ok {
		t.Fatal("bandX accepted NaN start coordinate")
	}
}
