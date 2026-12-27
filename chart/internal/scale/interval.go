package scale

import (
	"math"
	"time"
)

// Unit is the calendar unit of a time Interval.
type Unit int

const (
	Millisecond Unit = iota
	Second
	Minute
	Hour
	Day
	Week // weeks start on Sunday, as d3.timeWeek
	Month
	Year
)

// Interval is a d3-time interval: every Step units in Loc. Steps greater
// than one count from the start of the enclosing unit (every 15 minutes
// is :00, :15, :30, :45 of each hour; every 2 days is the 1st, 3rd, ...
// of each month), years are multiples of Step, milliseconds are multiples
// of Step since the Unix epoch. A Step below 1, and any Week step, is
// treated as 1.
type Interval struct {
	Unit Unit
	Step int
	Loc  *time.Location
}

func (iv Interval) loc() *time.Location {
	if iv.Loc == nil {
		return time.Local
	}
	return iv.Loc
}

// Floor returns the latest interval boundary at or before t.
func (iv Interval) Floor(t time.Time) time.Time {
	t = t.In(iv.loc())
	if !iv.filtered() {
		return iv.floor1(t)
	}
	for {
		t = iv.floor1(t)
		if iv.test(t) {
			return t
		}
		t = t.Add(-time.Nanosecond)
	}
}

// Ceil returns the earliest interval boundary at or after t.
func (iv Interval) Ceil(t time.Time) time.Time {
	return iv.Floor(iv.Offset(iv.Floor(t.Add(-time.Nanosecond)), 1))
}

// Offset moves t by n intervals (n may be negative). t should be a
// boundary; otherwise the time of day (or sub-unit part) is kept as d3
// does.
func (iv Interval) Offset(t time.Time, n int) time.Time {
	t = t.In(iv.loc())
	if !iv.filtered() {
		return iv.offset1(t, n)
	}
	for ; n > 0; n-- {
		t = iv.offset1(t, 1)
		for !iv.test(t) {
			t = iv.offset1(t, 1)
		}
	}
	for ; n < 0; n++ {
		t = iv.offset1(t, -1)
		for !iv.test(t) {
			t = iv.offset1(t, -1)
		}
	}
	return t
}

// Limit even direct interval requests to 6 MiB of time values. Automatic
// chart ticks are normally bounded much earlier by the plot width.
const maxIntervalTicks = 1 << 18

// Range returns the boundaries in [start, stop] (stop inclusive, unlike
// d3's interval.range). An oversized range returns nil, never a partial axis.
func (iv Interval) Range(start, stop time.Time) []time.Time {
	var out []time.Time
	t := iv.Ceil(start)
	if t.Before(start) {
		return nil
	}
	for !t.After(stop) {
		if len(out) == maxIntervalTicks {
			return nil
		}
		out = append(out, t)
		prev := t
		t = iv.Floor(iv.Offset(t, 1))
		if !t.After(prev) {
			return nil
		}
	}
	return out
}

// filtered reports whether boundaries are a filtered subset of the unit's
// boundaries (d3 interval.every with a field test).
func (iv Interval) filtered() bool {
	return iv.Step > 1 && iv.Unit != Millisecond && iv.Unit != Year && iv.Unit != Week
}

func (iv Interval) test(t time.Time) bool {
	var f int
	switch iv.Unit {
	case Second:
		f = t.UTC().Second()
	case Minute:
		f = t.Minute()
	case Hour:
		f = t.Hour()
	case Day:
		f = t.Day() - 1
	case Month:
		f = int(t.Month()) - 1
	case Millisecond, Week, Year:
		return true
	}
	return f%iv.Step == 0
}

// floor1 floors to the unit (or, for milliseconds and years, to the step).
// t is already in the interval's location.
func (iv Interval) floor1(t time.Time) time.Time {
	loc := t.Location()
	switch iv.Unit {
	case Millisecond:
		// Unix nanoseconds wrap outside 1677..2262. UnixMilli already
		// floors sub-millisecond instants, including before the epoch.
		k, ms := int64(max(iv.Step, 1)), t.UnixMilli()
		r := ms % k
		if r < 0 {
			r += k
		}
		return time.UnixMilli(ms - r).In(loc)
	case Second:
		return t.Add(-time.Duration(t.Nanosecond()))
	case Minute:
		return t.Add(-time.Duration(t.Nanosecond()) - time.Duration(t.Second())*time.Second)
	case Hour:
		return t.Add(-time.Duration(t.Nanosecond()) - time.Duration(t.Second())*time.Second - time.Duration(t.Minute())*time.Minute)
	case Day:
		return localDate(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	case Week:
		return localDate(t.Year(), t.Month(), t.Day()-int(t.Weekday()), 0, 0, 0, 0, loc)
	case Month:
		return localDate(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	default: // Year
		k := max(iv.Step, 1)
		y := int(math.Floor(float64(t.Year())/float64(k))) * k
		return localDate(y, time.January, 1, 0, 0, 0, 0, loc)
	}
}

func (iv Interval) offset1(t time.Time, n int) time.Time {
	loc := t.Location()
	switch iv.Unit {
	case Millisecond:
		ms := t.UnixMilli() + int64(n)*int64(max(iv.Step, 1))
		return time.UnixMilli(ms).Add(time.Duration(t.Nanosecond()) % time.Millisecond).In(loc)
	case Second:
		return t.Add(time.Duration(n) * time.Second)
	case Minute:
		return t.Add(time.Duration(n) * time.Minute)
	case Hour:
		return t.Add(time.Duration(n) * time.Hour)
	case Day, Week, Month, Year:
	}
	y, mo, d := t.Date()
	h, mi, s := t.Clock()
	ns := t.Nanosecond()
	switch iv.Unit {
	case Day:
		d += n
	case Week:
		d += 7 * n
	case Month:
		mo += time.Month(n)
	default: // Year
		y += n * max(iv.Step, 1)
	}
	return localDate(y, mo, d, h, mi, s, ns, loc)
}

// localDate resolves a wall-clock time in loc the way JavaScript's Date
// setters do: a wall time skipped by a daylight-saving gap uses the offset
// before the transition (so it lands after the gap), and a repeated wall
// time resolves to the earlier instant. Overflowing fields normalize like
// time.Date. Go's time.Date does not guarantee either choice.
func localDate(y int, mo time.Month, d, h, mi, s, ns int, loc *time.Location) time.Time {
	w := time.Date(y, mo, d, h, mi, s, ns, time.UTC)
	offsetAt := func(t time.Time) int { _, off := t.In(loc).Zone(); return off }
	// At most one transition is assumed within a day of w.
	a := offsetAt(w.Add(-24 * time.Hour))
	b := offsetAt(w.Add(24 * time.Hour))
	ia := w.Add(-time.Duration(a) * time.Second)
	ib := w.Add(-time.Duration(b) * time.Second)
	okA, okB := offsetAt(ia) == a, offsetAt(ib) == b
	switch {
	case okA && okB:
		if ib.Before(ia) {
			return ib.In(loc)
		}
		return ia.In(loc)
	case okB:
		return ib.In(loc)
	default: // valid with a, or a gap: use the offset before the transition
		return ia.In(loc)
	}
}
