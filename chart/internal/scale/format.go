package scale

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// prefixes are the SI suffixes used by the compact number format, one per
// power of 1000 starting at 10^3. Values below 1000 get no suffix (no m,
// µ, ...).
var prefixes = []string{"k", "M", "G", "T", "P", "E"}

const (
	minFixedValue   = 1e-6
	maxPrefixValue  = 1e24 // keeps 1e21 formatted as "1000E" while bounding prefix expansion
	maxTickDecimals = 15
)

// FormatNumber formats v compactly with at most three significant digits
// and an SI suffix for thousands and up: 1.2k, 3.4M, 0.05, 12, -950.
// Trailing zeros are dropped, so integers have no decimals. Magnitudes
// below 1e-6 or at least 1e24 use exponent notation (1.5e-07, 1e+24); NaN and
// infinities are "NaN", "Inf" and "-Inf".
func FormatNumber(v float64) string {
	if s, ok := special(v); ok {
		return s
	}
	if a := math.Abs(v); a < minFixedValue || a >= maxPrefixValue {
		return strconv.FormatFloat(v, 'g', 3, 64)
	}
	e := prefixExp(v)
	for {
		scaled := v / math.Pow10(e)
		// Three significant digits of the scaled value.
		decimals := max(0, 2-int(floorLog10(math.Abs(scaled))))
		r := roundTo(scaled, decimals)
		if math.Abs(r) >= 1000 && e < 3*len(prefixes) {
			e += 3
			continue
		}
		return withPrefix(r, decimals, e)
	}
}

// NumberTickFormat returns the formatter for ticks spaced step apart: each
// value gets its own SI suffix (k, M, ...) and exactly the decimals the
// step needs, with trailing zeros dropped. For step 200 the labels are
// 0, 200, 400, ..., 1k, 1.2k; for step 0.05 they are 0, 0.05, 0.1, ...
func NumberTickFormat(step float64) func(float64) string {
	if step == 0 {
		return FormatNumber
	}
	step = math.Abs(step)
	stepExp := 0
	if step > 0 && !math.IsInf(step, 0) && !math.IsNaN(step) {
		stepExp = int(floorLog10(step))
	}
	return func(v float64) string {
		if s, ok := special(v); ok {
			return s
		}
		a := math.Abs(v)
		if a >= maxPrefixValue {
			return strconv.FormatFloat(v, 'g', 3, 64)
		}
		e := prefixExp(v)
		decimals := max(0, e-stepExp)
		if decimals > maxTickDecimals {
			if a < minFixedValue {
				return strconv.FormatFloat(v, 'g', 3, 64)
			}
			decimals = maxTickDecimals
		}
		return withPrefix(roundTo(v/math.Pow10(e), decimals), decimals, e)
	}
}

func special(v float64) (string, bool) {
	switch {
	case math.IsNaN(v):
		return "NaN", true
	case math.IsInf(v, 1):
		return "Inf", true
	case math.IsInf(v, -1):
		return "-Inf", true
	case v == 0:
		return "0", true
	}
	return "", false
}

// prefixExp returns the power of 1000 (as a power of ten, 0..18) whose SI
// suffix v is written with.
func prefixExp(v float64) int {
	a := math.Abs(v)
	if a < 1000 {
		return 0
	}
	return min(3*int(floorLog10(a)/3), 3*len(prefixes))
}

func roundTo(v float64, decimals int) float64 {
	if decimals <= 0 {
		return math.Round(v)
	}
	p := math.Pow10(decimals)
	if math.IsInf(p, 0) || math.IsNaN(p) || p == 0 {
		return v
	}
	scaled := v * p
	if math.IsInf(scaled, 0) || math.IsNaN(scaled) {
		return v
	}
	return math.Round(scaled) / p
}

func withPrefix(v float64, decimals, e int) string {
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	if e > 0 {
		s += prefixes[e/3-1]
	}
	return s
}

// Time layouts chosen by FormatTimeTick and TimeTitleFormat.
const (
	LayoutMillisecond = "15:04:05.000"
	LayoutSecond      = "15:04:05"
	LayoutMinute      = "15:04"
	LayoutDayMinute   = "01-02 15:04"
	LayoutDay         = "01-02"
	LayoutMonth       = "2006-01"
	LayoutYear        = "2006"
)

// FormatTimeTick formats an axis tick by the coarsest calendar boundary it
// falls on in loc (nil means time.Local), following d3's multi-scale time
// format:
//
//	not a whole second          15:04:05.000
//	not a whole minute          15:04:05
//	not midnight                15:04   (hours and minutes)
//	not the 1st of the month    01-02   (days and weeks)
//	not January 1st             2006-01
//	otherwise                   2006
//
// So an hourly axis shows 22:00, 23:00, 11-05, 01:00, ...: the day appears
// where it changes.
func FormatTimeTick(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	t = t.In(loc)
	h, m, s := t.Clock()
	var layout string
	switch {
	case t.Nanosecond() != 0:
		layout = LayoutMillisecond
	case s != 0:
		layout = LayoutSecond
	case h != 0 || m != 0:
		layout = LayoutMinute
	case t.Day() != 1:
		layout = LayoutDay
	case t.Month() != time.January:
		layout = LayoutMonth
	default:
		layout = LayoutYear
	}
	return t.Format(layout)
}

// TitleLayout returns the layout for a single time (a tooltip title) on
// an axis whose ticks use unit: milliseconds 15:04:05.000, seconds
// 15:04:05, minutes and hours 01-02 15:04, days and weeks 01-02, months
// 2006-01, years 2006. Unlike ticks the date is included for minute and
// hour axes, since a lone title has no neighbouring day label.
func TitleLayout(u Unit) string {
	switch u {
	case Millisecond:
		return LayoutMillisecond
	case Second:
		return LayoutSecond
	case Minute, Hour:
		return LayoutDayMinute
	case Day, Week:
		return LayoutDay
	case Month:
		return LayoutMonth
	default:
		return LayoutYear
	}
}

// TickFormat returns FormatTimeTick in the scale's location.
func (s Time) TickFormat() func(time.Time) string {
	loc := s.loc()
	return func(t time.Time) string { return FormatTimeTick(t, loc) }
}

// TitleFormat returns the tooltip-title formatter for an axis with about
// count ticks (see TitleLayout), in the scale's location.
func (s Time) TitleFormat(count int) func(time.Time) string {
	layout := LayoutDayMinute
	if iv, ok := s.TickInterval(count); ok {
		layout = TitleLayout(iv.Unit)
	}
	loc := s.loc()
	return func(t time.Time) string { return t.In(loc).Format(layout) }
}
