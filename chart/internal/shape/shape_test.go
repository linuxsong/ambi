package shape

import (
	"math"
	"testing"
)

func TestLineMissing(t *testing.T) {
	inf := math.Inf(1)
	got := Line([]float64{0, 1, 2, 3, 4}, []float64{0, 1, inf, 3, 4}, Linear)
	want := []Op{MoveTo, LineTo, MoveTo, LineTo}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].Op != want[i] {
			t.Fatalf("got %v", got)
		}
	}
	if got := Line(nil, nil, MonotoneX); len(got) != 0 {
		t.Errorf("empty line: %v", got)
	}
	// Extra elements of the longer slice are ignored.
	if got := Line([]float64{0, 1, 2}, []float64{0, 1}, Linear); len(got) != 2 {
		t.Errorf("mismatched lengths: %v", got)
	}
}

func TestAreaBase(t *testing.T) {
	xs, ys := []float64{0, 10, 20}, []float64{5, math.NaN(), 7}
	got := AreaBase(xs, ys, 100, StepAfter)
	want := Area(xs, []float64{100, 100, 100}, ys, StepAfter)
	if len(got) != len(want) {
		t.Fatalf("AreaBase %v, Area %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("AreaBase %v, Area %v", got, want)
		}
	}
}

func TestAreaFlatBaseAndFromTop(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		name  string
		xs    []float64
		ys    []float64
		baseY float64
	}{
		{
			name:  "multi_run_with_isolated",
			xs:    []float64{0, 10, 20, 30, 40, 50, 60, 70},
			ys:    []float64{5, nan, 10, 25, 15, nan, 12, 18},
			baseY: 100,
		},
		{
			name:  "isolated_only",
			xs:    []float64{5, 15, 25},
			ys:    []float64{30, nan, 40},
			baseY: 80,
		},
		{
			name:  "coincident_run",
			xs:    []float64{10, 10, 20, 30},
			ys:    []float64{20, 20, 35, 15},
			baseY: 90,
		},
		{
			name:  "empty",
			xs:    nil,
			ys:    nil,
			baseY: 50,
		},
	}

	for _, c := range []Curve{Linear, MonotoneX, StepAfter} {
		for _, tc := range cases {
			flat := AreaFlatBase(tc.xs, tc.ys, tc.baseY, c)
			fromTop := AreaFlatBaseFromTop(Line(tc.xs, tc.ys, c), tc.baseY)
			if len(flat) != len(fromTop) {
				t.Fatalf("curve=%v %s: len(flat)=%d != len(fromTop)=%d\nflat=%v\nfromTop=%v",
					c, tc.name, len(flat), len(fromTop), flat, fromTop)
			}
			for i := range flat {
				if flat[i] != fromTop[i] {
					t.Fatalf("curve=%v %s cmd[%d]: flat=%+v != fromTop=%+v", c, tc.name, i, flat[i], fromTop[i])
				}
			}
		}
	}

	if got := AreaFlatBase([]float64{0, 1}, []float64{2, 3}, math.NaN(), Linear); len(got) != 0 {
		t.Fatalf("non-finite baseY must return empty, got %v", got)
	}
	if got := AreaFlatBaseFromTop(Line([]float64{0, 1}, []float64{2, 3}, Linear), math.Inf(1)); len(got) != 0 {
		t.Fatalf("non-finite baseY in FromTop must return empty, got %v", got)
	}
	// Pre-closed multi-point subpaths passed into AreaFlatBaseFromTop stay intact.
	closed := []Cmd{{Op: MoveTo, P: Point{0, 10}}, {Op: LineTo, P: Point{10, 20}}, {Op: Close}}
	if got := AreaFlatBaseFromTop(closed, 100); len(got) != len(closed) {
		t.Fatalf("pre-closed subpath len=%d, want %d", len(got), len(closed))
	}
}

// TestSectorGeometry checks that every Bézier approximates its circle: the
// curve's points at several parameters stay within 0.03% of the radius.
func TestSectorGeometry(t *testing.T) {
	const cx, cy = 50, -20
	cases := [][5]float64{
		{0, 100, 0, math.Pi / 2, 0}, {60, 100, 0, 2 * math.Pi, 0}, {60, 100, 0.3, 2.1, 0.05},
		{20, 50, -1, 4, 0}, {0, 80, 5, 1, 0}, {30, 80, 0, 6.2, 0.01},
	}
	for _, c := range cases {
		cmds := Sector(cx, cy, c[0], c[1], c[2], c[3], c[4])
		var cur Point
		arcs := 0
		for _, cmd := range cmds {
			if cmd.Op == CubicTo {
				arcs++
				r := math.Hypot(cur.X-cx, cur.Y-cy)
				if re := math.Hypot(cmd.P.X-cx, cmd.P.Y-cy); math.Abs(re-r) > 1e-9 {
					t.Errorf("%v: cubic from radius %v to %v", c, r, re)
				}
				for _, u := range []float64{0.1, 0.25, 0.5, 0.75, 0.9} {
					v := 1 - u
					x := v*v*v*cur.X + 3*v*v*u*cmd.C1.X + 3*v*u*u*cmd.C2.X + u*u*u*cmd.P.X
					y := v*v*v*cur.Y + 3*v*v*u*cmd.C1.Y + 3*v*u*u*cmd.C2.Y + u*u*u*cmd.P.Y
					if d := math.Abs(math.Hypot(x-cx, y-cy) - r); d > 3e-4*r {
						t.Errorf("%v: radial error %v at radius %v", c, d, r)
					}
				}
			}
			if cmd.Op != Close {
				cur = cmd.P
			}
		}
		if arcs == 0 {
			t.Errorf("%v: no arcs in %v", c, cmds)
		}
	}
	// A slice narrower than its padding collapses to the line between the
	// edges' midpoints and has no area to fill.
	if got := Sector(0, 0, 60, 100, 1, 1.02, 0.05); got[0].Op != MoveTo || got[1].Op != LineTo {
		t.Errorf("collapsed sector: %v", got)
	}
}

func TestPieZeroSweep(t *testing.T) {
	got := Pie([]float64{1, 2}, 1, 1, 0.1, Unsorted)
	for _, s := range got {
		if s.StartAngle != 1 || s.EndAngle != 1 || s.PadAngle != 0 {
			t.Errorf("zero sweep slice %+v", s)
		}
	}
}

func TestPieOverflowingSum(t *testing.T) {
	for _, pad := range []float64{0, 0.02} {
		got := Pie([]float64{1e308, 1e308}, 0, tau, pad, Unsorted)
		for i, s := range got {
			if s.Value != 1e308 || !(math.Abs(s.EndAngle-s.StartAngle-math.Pi) < 1e-12) {
				t.Errorf("slice %d: %+v", i, s)
			}
		}
	}
}
