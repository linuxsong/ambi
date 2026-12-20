package scale

import (
	"math"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestLocalDateDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	cases := []struct {
		y, mo, d, h, mi int
		want            string
	}{
		{2024, 3, 10, 2, 30, "2024-03-10T03:30:00-04:00"}, // skipped: after the gap, as JavaScript
		{2024, 11, 3, 1, 30, "2024-11-03T01:30:00-04:00"}, // repeated: the earlier instant
		{2024, 3, 10, 0, 0, "2024-03-10T00:00:00-05:00"},
		{2024, 3, 32, 0, 0, "2024-04-01T00:00:00-04:00"}, // overflow normalizes
	}
	for _, c := range cases {
		got := localDate(c.y, time.Month(c.mo), c.d, c.h, c.mi, 0, 0, ny).Format(time.RFC3339)
		if got != c.want {
			t.Errorf("localDate(%v) = %s, want %s", c, got, c.want)
		}
	}
}

func TestIntervalAcrossDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	day := Interval{Unit: Day, Step: 1, Loc: ny}
	noon := time.Date(2024, 3, 10, 12, 0, 0, 0, ny)
	f := day.Floor(noon)
	if got := f.Format(time.RFC3339); got != "2024-03-10T00:00:00-05:00" {
		t.Errorf("Floor = %s", got)
	}
	if got := day.Offset(f, 1).Sub(f); got != 23*time.Hour {
		t.Errorf("the spring-forward day lasts %v", got)
	}
	if got := day.Ceil(noon).Format(time.RFC3339); got != "2024-03-11T00:00:00-04:00" {
		t.Errorf("Ceil = %s", got)
	}
	if got := day.Ceil(f); !got.Equal(f) {
		t.Errorf("Ceil of a boundary = %v, want %v", got, f)
	}
	h3 := Interval{Unit: Hour, Step: 3, Loc: ny}
	got := h3.Range(time.Date(2024, 11, 2, 22, 0, 0, 0, ny), time.Date(2024, 11, 3, 7, 0, 0, 0, ny))
	var s []string
	for _, tk := range got {
		s = append(s, tk.Format("15-07"))
	}
	// Local hours divisible by three; the repeated 01:00 hour is not.
	want := []string{"00-04", "03-05", "06-05"}
	if len(s) != len(want) {
		t.Fatalf("3-hour ticks %v, want %v", s, want)
	}
	for i := range want {
		if s[i] != want[i] {
			t.Fatalf("3-hour ticks %v, want %v", s, want)
		}
	}
}

func TestTimeScaleDefaults(t *testing.T) {
	a := time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)
	s := NewTime(a, a.Add(10*time.Hour), 0, 100, time.UTC)
	if got := s.Map(a.Add(5 * time.Hour)); got != 50 {
		t.Errorf("Map = %v", got)
	}
	if got := s.Invert(25); !got.Equal(a.Add(150 * time.Minute)) {
		t.Errorf("Invert = %v", got)
	}
	if iv, ok := s.TickInterval(10); !ok || iv.Unit != Hour || iv.Step != 1 {
		t.Errorf("TickInterval = %+v, %v", iv, ok)
	}
	// Like d3, an empty domain has the single tick at its value.
	if got := NewTime(a, a, 0, 1, time.UTC).Ticks(10); len(got) != 1 || !got[0].Equal(a) {
		t.Errorf("empty domain ticks %v", got)
	}
	if got := len(NewTime(a, a.Add(time.Hour), 0, 1, nil).Ticks(0)); got != 0 {
		t.Errorf("count 0 gives %d ticks", got)
	}
}

func TestMillisecondBoundaries(t *testing.T) {
	iv := Interval{Unit: Millisecond, Step: 1, Loc: time.UTC}
	for _, year := range []int{1600, 1677, 1678, 2262, 2263, 2300} {
		a := time.Date(year, 12, 31, 23, 59, 59, 999000000, time.UTC)
		b := a.Add(time.Millisecond)
		if !iv.Floor(a.Add(time.Microsecond)).Equal(a) || !iv.Ceil(a).Equal(a) {
			t.Fatalf("misaligned millisecond at %v", a)
		}
		if !FromUnixMs(UnixMs(a), time.UTC).Equal(a) {
			t.Fatalf("millisecond round trip at %v", a)
		}
		for _, pair := range [][2]time.Time{{a, b}, {b, a}} {
			s := NewTime(pair[0], pair[1], 0, 1, time.UTC)
			if got := s.Ticks(10); len(got) != 2 || !got[0].Equal(pair[0]) || !got[1].Equal(pair[1]) {
				t.Fatalf("%v: got %v", pair, got)
			}
		}
		for _, point := range []time.Time{a, a.Add(123 * time.Nanosecond)} {
			if got := NewTime(point, point, 0, 1, time.UTC).Ticks(3); len(got) != 1 || !got[0].Equal(point) {
				t.Fatalf("%v: single tick %v", point, got)
			}
		}
		if got := iv.Range(a.Add(1), b); len(got) != 1 || !got[0].Equal(b) {
			t.Fatalf("open first millisecond at %v: %v", a, got)
		}
	}
	iv.Step = 5
	if got := iv.Floor(time.Unix(0, -1)); !got.Equal(time.UnixMilli(-5)) {
		t.Fatalf("negative floor %v", got)
	}
	iv.Step = 1_000_000_000
	at := time.Unix(0, 123)
	if got := iv.Offset(at, -100); !got.Equal(time.Unix(-100_000_000, 123)) {
		t.Fatalf("large offset %v", got)
	}
}

func TestTimeRangeBounds(t *testing.T) {
	a := time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC)
	b := time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)
	ticks := NewTime(a, b, 0, 1, time.UTC).Ticks(7)
	if len(ticks) != 8 {
		t.Fatalf("century ticks %v", ticks)
	}
	for i, tick := range ticks {
		if !tick.Equal(a.AddDate(i*100, 0, 0)) {
			t.Fatalf("tick %d = %v", i, tick)
		}
	}
	iv := Interval{Unit: Millisecond, Loc: time.UTC}
	last := a.Add((maxIntervalTicks - 1) * time.Millisecond)
	if got := iv.Range(a, last); len(got) != maxIntervalTicks || !got[len(got)-1].Equal(last) {
		t.Fatalf("at limit: %d ticks", len(got))
	}
	for _, stop := range []time.Time{last.Add(time.Millisecond), b, a.Add(-1)} {
		if got := iv.Range(a, stop); len(got) != 0 {
			t.Fatalf("unexpected partial range to %v: %d ticks", stop, len(got))
		}
	}
}

func TestBandIndex(t *testing.T) {
	b := Band{N: 4, Range: [2]float64{0, 100}, PaddingInner: 0.2, PaddingOuter: 0.5, Align: 0.5}
	step, bw := b.Step(), b.Bandwidth()
	for i := range b.N {
		x := b.Map(i)
		for _, px := range []float64{x, x + bw/2, x + bw - 1e-9, x - (step-bw)/2 + 1e-9, x + bw + (step-bw)/2 - 1e-9} {
			if got, ok := b.Index(px); !ok || got != i {
				t.Errorf("Index(%v) = %d, %v; want %d (band %v..%v)", px, got, ok, i, x, x+bw)
			}
		}
	}
	for _, px := range []float64{-1, 0.5, 99.5, 101, math.NaN()} {
		if i, ok := b.Index(px); ok {
			t.Errorf("Index(%v) = %d in the outer padding or outside", px, i)
		}
	}
	r := b
	r.Range = [2]float64{100, 0}
	if got, ok := r.Index(r.Map(0) + 1); !ok || got != 0 {
		t.Errorf("reversed Index = %d, %v", got, ok)
	}
	if _, ok := (Band{}).Index(0); ok {
		t.Error("empty band has an index")
	}
}

func TestNearestEdges(t *testing.T) {
	if Nearest(nil, 1) != -1 || Nearest([]float64{1}, math.NaN()) != -1 {
		t.Error("Nearest of nothing")
	}
	xs := []float64{5, math.NaN(), 1, 9, 3}
	for _, c := range []struct {
		x    float64
		want int
	}{{0, 2}, {2, 4}, {4, 0}, {7, 3}, {100, 3}, {math.NaN(), -1}} {
		if got := NearestScan(xs, c.x); got != c.want {
			t.Errorf("NearestScan(%v) = %d, want %d", c.x, got, c.want)
		}
	}
	if NearestScan([]float64{math.NaN()}, 1) != -1 {
		t.Error("NearestScan of only NaN")
	}
}

func TestFormatNumber(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want string
	}{
		{0, "0"}, {math.Copysign(0, -1), "0"}, {5, "5"}, {12, "12"}, {-950, "-950"}, {999, "999"},
		{999.6, "1k"}, {1000, "1k"}, {1200, "1.2k"}, {1234, "1.23k"}, {12000, "12k"}, {-12345, "-12.3k"},
		{3.4e6, "3.4M"}, {999999, "1M"}, {7.5e9, "7.5G"}, {2e12, "2T"}, {1e21, "1000E"},
		{0.05, "0.05"}, {0.123456, "0.123"}, {1.5, "1.5"}, {2.0004, "2"}, {0.000012345, "0.0000123"},
		{1.5e-7, "1.5e-07"}, {math.NaN(), "NaN"}, {math.Inf(1), "Inf"}, {math.Inf(-1), "-Inf"},
	} {
		if got := FormatNumber(c.v); got != c.want {
			t.Errorf("FormatNumber(%v) = %q, want %q", c.v, got, c.want)
		}
	}
}

func TestNumberTickFormat(t *testing.T) {
	check := func(lo, hi float64, count int, want ...string) {
		t.Helper()
		s := NewLinear(lo, hi, 0, 1)
		f := s.TickFormat(count)
		var got []string
		for _, v := range s.Ticks(count) {
			got = append(got, f(v))
		}
		if len(got) != len(want) {
			t.Fatalf("[%v, %v]: %q, want %q", lo, hi, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("[%v, %v]: %q, want %q", lo, hi, got, want)
			}
		}
	}
	check(0, 1, 5, "0", "0.2", "0.4", "0.6", "0.8", "1")
	check(0, 0.3, 3, "0", "0.1", "0.2", "0.3")
	check(0, 1500, 4, "0", "500", "1k", "1.5k")
	check(0, 2000, 10, "0", "200", "400", "600", "800", "1k", "1.2k", "1.4k", "1.6k", "1.8k", "2k")
	check(1001, 1005, 4, "1.001k", "1.002k", "1.003k", "1.004k", "1.005k")
	check(-2e6, 2e6, 4, "-2M", "-1M", "0", "1M", "2M")
	check(0, 1e-7, 2, "0", "0.00000005", "0.0000001")
	check(0.25, 0.25, 3, "0.25")
	check(-0.012345, -0.012345, 3, "-0.0123")
}

func TestFormatNumberOverflowAndLargeValues(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{
		{1e21, "1000E"},
		{1e24, "1e+24"},
		{-1e308, "-1e+308"},
		{1.23e25, "1.23e+25"},
	} {
		if got := FormatNumber(tc.v); got != tc.want {
			t.Errorf("FormatNumber(%g) = %q, want %q", tc.v, got, tc.want)
		}
	}
	for _, tc := range []struct {
		step, v float64
		want    string
	}{
		{1e-300, 1e300, "1e+300"},
		{1e-300, 1.5, "1.5"},
		{1e-300, 1000, "1k"},
		{1e-300, 1e-20, "1e-20"},
		{1e20, 1e24, "1e+24"},
		{1e308, 1e308, "1e+308"},
		{1e-323, math.SmallestNonzeroFloat64, "4.94e-324"},
	} {
		got := NumberTickFormat(tc.step)(tc.v)
		if got != tc.want {
			t.Errorf("NumberTickFormat(%g)(%g) = %q, want %q", tc.step, tc.v, got, tc.want)
		}
	}
	if got := roundTo(1.2345, 0); got != 1 {
		t.Errorf("roundTo(1.2345, 0) = %g, want 1", got)
	}
	if got := roundTo(1e250, 100); got != 1e250 {
		t.Errorf("roundTo overflow = %g, want 1e250", got)
	}
	if got := roundTo(1.5, 400); got != 1.5 {
		t.Errorf("roundTo inf pow10 = %g, want 1.5", got)
	}
}

func TestReversedOverflowingSpan(t *testing.T) {
	s := NewLinear(1e308, -1e308, 0, 100)
	for i, x := range []float64{1e308, 5e307, 0, -5e307, -1e308} {
		if got := s.Map(x); got != float64(25*i) {
			t.Fatalf("Map(%g) = %g, want %d", x, got, 25*i)
		}
	}
}

func TestOverflowingSpan(t *testing.T) {
	for _, a := range []float64{1e308, -1e308, math.MaxFloat64, -math.MaxFloat64} {
		s := NewLinear(a, -a, 0, 100)
		for i, x := range []float64{a, 0, -a} {
			px := float64(i * 50)
			if s.Map(x) != px || s.Invert(px) != x {
				t.Fatalf("domain %v: map(%g) = %g, invert(%g) = %g", s.Domain, x, s.Map(x), px, s.Invert(px))
			}
		}
		for _, n := range []int{1, 2, 5, 10} {
			nice := s.Nice(n)
			if math.IsInf(nice.Domain[0], 0) || math.IsInf(nice.Domain[1], 0) {
				t.Fatalf("nice(%d) overflowed: %v", n, nice.Domain)
			}
			ticks := s.Ticks(n)
			if len(ticks) < 2 {
				t.Fatalf("domain %v, count %d: ticks %v", s.Domain, n, ticks)
			}
			for i, x := range ticks {
				if !(s.Map(x) >= 0 && s.Map(x) <= 100) || i > 0 && !(s.Map(x) > s.Map(ticks[i-1])) {
					t.Fatalf("domain %v: ticks %v", s.Domain, ticks)
				}
			}
		}
	}
}

func TestFormatTimeTick(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{time.Date(2024, 3, 9, 10, 17, 23, 456e6, ny), "10:17:23.456"},
		{time.Date(2024, 3, 9, 10, 17, 23, 0, ny), "10:17:23"},
		{time.Date(2024, 3, 9, 10, 17, 0, 0, ny), "10:17"},
		{time.Date(2024, 3, 9, 10, 0, 0, 0, ny), "10:00"},
		{time.Date(2024, 3, 9, 0, 0, 0, 0, ny), "03-09"},
		{time.Date(2024, 3, 1, 0, 0, 0, 0, ny), "2024-03"},
		{time.Date(2024, 1, 1, 0, 0, 0, 0, ny), "2024"},
		{time.Date(2024, 1, 1, 5, 0, 0, 0, time.UTC), "2024"}, // midnight in ny
	} {
		if got := FormatTimeTick(c.t, ny); got != c.want {
			t.Errorf("FormatTimeTick(%v) = %q, want %q", c.t, got, c.want)
		}
	}
	a := time.Date(2024, 3, 9, 20, 0, 0, 0, ny)
	s := NewTime(a, a.Add(8*time.Hour), 0, 1, ny)
	var got []string
	for _, tk := range s.Ticks(4) {
		got = append(got, s.TickFormat()(tk))
	}
	want := "[21:00 03-10 03:00]"
	if g := fmtSlice(got); g != want {
		t.Errorf("hourly ticks %s, want %s", g, want)
	}
	if got := s.TitleFormat(4)(a.Add(90 * time.Minute)); got != "03-09 21:30" {
		t.Errorf("title %q", got)
	}
	for u, want := range map[Unit]string{Millisecond: LayoutMillisecond, Second: LayoutSecond, Minute: LayoutDayMinute,
		Hour: LayoutDayMinute, Day: LayoutDay, Week: LayoutDay, Month: LayoutMonth, Year: LayoutYear} {
		if got := TitleLayout(u); got != want {
			t.Errorf("TitleLayout(%v) = %q, want %q", u, got, want)
		}
	}
}

func fmtSlice(s []string) string {
	out := "["
	for i, v := range s {
		if i > 0 {
			out += " "
		}
		out += v
	}
	return out + "]"
}
