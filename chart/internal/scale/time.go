package scale

import (
	"math"
	"sort"
	"time"
)

const (
	msSecond = 1000.0
	msMinute = 60 * msSecond
	msHour   = 60 * msMinute
	msDay    = 24 * msHour
	msWeek   = 7 * msDay
	msMonth  = 30 * msDay
	msYear   = 365 * msDay
)

// tickIntervals is d3-time's table of candidate tick intervals with their
// nominal durations in milliseconds.
var tickIntervals = []struct {
	unit Unit
	step int
	ms   float64
}{
	{Second, 1, msSecond},
	{Second, 5, 5 * msSecond},
	{Second, 15, 15 * msSecond},
	{Second, 30, 30 * msSecond},
	{Minute, 1, msMinute},
	{Minute, 5, 5 * msMinute},
	{Minute, 15, 15 * msMinute},
	{Minute, 30, 30 * msMinute},
	{Hour, 1, msHour},
	{Hour, 3, 3 * msHour},
	{Hour, 6, 6 * msHour},
	{Hour, 12, 12 * msHour},
	{Day, 1, msDay},
	{Day, 2, 2 * msDay},
	{Week, 1, msWeek},
	{Month, 1, msMonth},
	{Month, 3, 3 * msMonth},
	{Year, 1, msYear},
}

// Time maps a time domain to a continuous range like d3.scaleTime. Times
// map linearly by their Unix milliseconds; ticks and nice use calendar
// boundaries in Loc (nil means time.Local), including daylight-saving
// transitions.
type Time struct {
	Domain [2]time.Time
	Range  [2]float64
	Loc    *time.Location
}

// NewTime returns the scale mapping [t0, t1] to [r0, r1] in loc (nil means
// time.Local).
func NewTime(t0, t1 time.Time, r0, r1 float64, loc *time.Location) Time {
	return Time{Domain: [2]time.Time{t0, t1}, Range: [2]float64{r0, r1}, Loc: loc}
}

func (s Time) loc() *time.Location {
	if s.Loc == nil {
		return time.Local
	}
	return s.Loc
}

// UnixMs returns t as (fractional) milliseconds since the Unix epoch, the
// number d3 uses for a Date.
func UnixMs(t time.Time) float64 {
	return float64(t.UnixMilli()) + float64(t.Nanosecond()%int(time.Millisecond))/1e6
}

// FromUnixMs is the inverse of UnixMs, rounded to the nanosecond.
func FromUnixMs(ms float64, loc *time.Location) time.Time {
	whole, fraction := math.Modf(ms)
	return time.UnixMilli(int64(whole)).Add(time.Duration(math.Round(fraction * 1e6))).In(loc)
}

func (s Time) linear() Linear {
	return NewLinear(UnixMs(s.Domain[0]), UnixMs(s.Domain[1]), s.Range[0], s.Range[1])
}

// Map returns the range value of t.
func (s Time) Map(t time.Time) float64 { return s.linear().Map(UnixMs(t)) }

// Invert returns the time at range value px, in Loc. d3 truncates to whole
// milliseconds; this keeps nanoseconds.
func (s Time) Invert(px float64) time.Time { return FromUnixMs(s.linear().Invert(px), s.loc()) }

// TickInterval returns the interval d3 would use for about count ticks
// across the domain; ok is false when there is none (an empty or invalid
// domain, or count <= 0).
func (s Time) TickInterval(count int) (iv Interval, ok bool) {
	a, b := UnixMs(s.Domain[0]), UnixMs(s.Domain[1])
	if b < a {
		a, b = b, a
	}
	return tickInterval(a, b, float64(count), s.loc())
}

func tickInterval(start, stop, count float64, loc *time.Location) (Interval, bool) {
	target := math.Abs(stop-start) / count
	if math.IsNaN(target) {
		return Interval{}, false
	}
	// bisector.right: the number of intervals not longer than target.
	i := sort.Search(len(tickIntervals), func(i int) bool { return tickIntervals[i].ms > target })
	every := func(u Unit, step float64) (Interval, bool) {
		step = math.Floor(step)
		if math.IsInf(step, 0) || !(step > 0) || step > math.MaxInt32 {
			return Interval{}, false
		}
		return Interval{Unit: u, Step: int(step), Loc: loc}, true
	}
	switch i {
	case len(tickIntervals):
		return every(Year, TickStep(start/msYear, stop/msYear, count))
	case 0:
		return every(Millisecond, math.Max(TickStep(start, stop, count), 1))
	}
	if target/tickIntervals[i-1].ms < tickIntervals[i].ms/target {
		i--
	}
	return every(tickIntervals[i].unit, float64(tickIntervals[i].step))
}

// Ticks returns about count calendar-aligned times inside the domain, in
// domain order (d3 time.ticks).
func (s Time) Ticks(count int) []time.Time {
	a, b := s.Domain[0], s.Domain[1]
	if count > 0 && a.Equal(b) {
		return []time.Time{a.In(s.loc())}
	}
	iv, ok := s.TickInterval(count)
	if !ok {
		return nil
	}
	reverse := b.Before(a)
	if reverse {
		a, b = b, a
	}
	ticks := iv.Range(a, b)
	if reverse {
		for i, j := 0, len(ticks)-1; i < j; i, j = i+1, j-1 {
			ticks[i], ticks[j] = ticks[j], ticks[i]
		}
	}
	return ticks
}

// Nice returns a copy whose domain is extended to the boundaries of the
// tick interval for count ticks (d3 time.nice(count)).
func (s Time) Nice(count int) Time {
	iv, ok := s.TickInterval(count)
	if !ok {
		return s
	}
	i0, i1 := 0, 1
	if s.Domain[1].Before(s.Domain[0]) {
		i0, i1 = 1, 0
	}
	s.Domain[i0] = iv.Floor(s.Domain[i0])
	s.Domain[i1] = iv.Ceil(s.Domain[i1])
	return s
}
