package chart

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/core"
)

type recordedBarRect struct {
	x, y, w, h float32
}

type barRecordSurface struct {
	rects []recordedBarRect
}

func (s *barRecordSurface) MeasureText(str string, _ core.TextStyle) (w, h float32) {
	return float32(len([]rune(str))) * 7, 12
}
func (*barRecordSurface) DrawText(float32, float32, string, core.TextStyle)       {}
func (*barRecordSurface) fillRect(float32, float32, float32, float32, core.Color) {}
func (s *barRecordSurface) fillRoundedRect(x, y, w, h, _ float32, _ core.Color) {
	s.rects = append(s.rects, recordedBarRect{x: x, y: y, w: w, h: h})
}
func (*barRecordSurface) fillCircle(float32, float32, float32, core.Color)                       {}
func (*barRecordSurface) strokeLine(float32, float32, float32, float32, core.Stroke, core.Color) {}
func (*barRecordSurface) fill(*vpath, core.Color)                                                {}
func (*barRecordSurface) fillSeries(*vpath, core.Color)                                          {}
func (*barRecordSurface) fillSeriesGradient(*vpath, gradient)                                    {}
func (*barRecordSurface) strokeSeries(*vpath, core.Stroke, core.Color)                           {}
func (*barRecordSurface) ClipRect(_ float32, _ float32, _ float32, _ float32, draw func()) {
	draw()
}
func (*barRecordSurface) painter() *core.Painter { return nil }

func TestPlotBandXTimeDomainOrientation(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	at := func(minOffset int) time.Time {
		return t0.Add(time.Duration(minOffset) * time.Minute)
	}

	// Domain spans 100 minutes mapped onto [40, 240] (2 px/min).
	// Forward:  10:00 -> 40,  11:40 -> 240
	// Reversed: 11:40 -> 40,  10:00 -> 240
	makePlot := func(domFrom, domTo time.Time, starts []time.Time) *plot {
		xl := scale.NewLinear(scale.UnixMs(domFrom), scale.UnixMs(domTo), 40, 240)
		px := make([]float32, len(starts))
		for i, tm := range starts {
			px[i] = float32(xl.Map(scale.UnixMs(tm)))
		}
		return &plot{
			kind:  xTime,
			left:  40,
			right: 240,
			xl:    xl,
			px:    px,
		}
	}

	starts := []time.Time{
		at(-30), // 0: fully before domain
		at(-10), // 1: straddles t0 (start outside, end inside)
		at(20),  // 2: fully inside domain [20, 40]
		at(90),  // 3: straddles t100 (start inside, end outside)
		at(110), // 4: fully after domain
		at(50),  // 5: inverted bucket (end < start) inside domain
		at(60),  // 6: zero-width bucket (end == start) inside domain
	}
	ends := []time.Time{
		at(-10),
		at(10),
		at(40),
		at(120),
		at(130),
		at(30),
		at(60),
	}

	cases := []struct {
		name           string
		reversed       bool
		idx            int
		wantX0, wantX1 float32
		wantOK         bool
	}{
		// Forward domain [0, 100] -> [40, 240]
		{name: "forward_before_out", reversed: false, idx: 0, wantOK: false},
		{name: "forward_partial_left", reversed: false, idx: 1, wantX0: 40, wantX1: 60, wantOK: true},
		{name: "forward_inside", reversed: false, idx: 2, wantX0: 80, wantX1: 120, wantOK: true},
		{name: "forward_partial_right", reversed: false, idx: 3, wantX0: 220, wantX1: 240, wantOK: true},
		{name: "forward_after_out", reversed: false, idx: 4, wantOK: false},
		{name: "forward_inverted_bucket", reversed: false, idx: 5, wantOK: false},
		{name: "forward_zero_width_bucket", reversed: false, idx: 6, wantOK: false},
		// Reversed domain [100, 0] -> [40, 240]
		{name: "reversed_before_out", reversed: true, idx: 0, wantOK: false},
		{name: "reversed_partial_right_edge", reversed: true, idx: 1, wantX0: 220, wantX1: 240, wantOK: true},
		{name: "reversed_inside", reversed: true, idx: 2, wantX0: 160, wantX1: 200, wantOK: true},
		{name: "reversed_partial_left_edge", reversed: true, idx: 3, wantX0: 40, wantX1: 60, wantOK: true},
		{name: "reversed_after_out", reversed: true, idx: 4, wantOK: false},
		{name: "reversed_inverted_bucket", reversed: true, idx: 5, wantOK: false},
		{name: "reversed_zero_width_bucket", reversed: true, idx: 6, wantOK: false},
	}

	pFwd := makePlot(at(0), at(100), starts)
	pRev := makePlot(at(100), at(0), starts)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := pFwd
			if tc.reversed {
				p = pRev
			}
			gotX0, gotX1, gotOK := p.bandX(tc.idx, ends)
			if gotOK != tc.wantOK {
				t.Fatalf("bandX(%d) ok = %v, want %v (x0=%v x1=%v)", tc.idx, gotOK, tc.wantOK, gotX0, gotX1)
			}
			if !tc.wantOK {
				return
			}
			if math.Abs(float64(gotX0-tc.wantX0)) > 1e-4 || math.Abs(float64(gotX1-tc.wantX1)) > 1e-4 {
				t.Fatalf("bandX(%d) = (%v, %v), want (%v, %v)", tc.idx, gotX0, gotX1, tc.wantX0, tc.wantX1)
			}
		})
	}

	// Verify full resolve -> layout -> draw pipeline paints valid time-bucket
	// bars under a reversed XTimeDomain while skipping inverted (end < start)
	// and zero-width (end == start) buckets, preserving the reversed X axis.
	t1, t2 := at(30), at(60)
	c := Bar(S("buckets", []float64{10, 25, 15, 20})).
		XTime([]time.Time{t0, t1, t2, t1}).
		Until([]time.Time{t1, t2, t1, t1}).
		XTimeDomain(t2, t0).
		Padding(10, 10, 20, 40)

	m, err := c.freeze().resolve(core.LightTheme(), defaultStringSetData)
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	var rec barRecordSurface
	p := m.layout(&rec, 250, 120)
	if !(p.xl.Map(scale.UnixMs(t0)) > p.xl.Map(scale.UnixMs(t2))) {
		t.Fatalf("expected reversed X axis direction: x(t0)=%v x(t2)=%v", p.xl.Map(scale.UnixMs(t0)), p.xl.Map(scale.UnixMs(t2)))
	}
	m.draw(&rec, p, drawState{index: -1})
	if len(rec.rects) != 2 {
		t.Fatalf("expected 2 valid rendered time-bucket bars under reversed XTimeDomain, got %d (%+v)", len(rec.rects), rec.rects)
	}
	// Earlier bucket [t0, t1] sits to the right of later bucket [t1, t2] on a reversed axis.
	if !(rec.rects[0].x > rec.rects[1].x) || !(rec.rects[0].w > 0 && rec.rects[1].w > 0) {
		t.Fatalf("unexpected reversed bar geometry: bar0=%+v bar1=%+v", rec.rects[0], rec.rects[1])
	}
}
