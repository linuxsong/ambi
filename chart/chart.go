package chart

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/core"
)

// RoleChart is the semantic role of a chart: its Label is the chart's Label or
// Title and its Value is a structured summary of the visible data.
const RoleChart core.SemanticRole = "chart"

// Position selects where a chart legend is placed. Unknown values fall back to
// NoLegend.
type Position int

// Legend positions.
const (
	NoLegend Position = 0
	Top      Position = 1
	Bottom   Position = 2
	Right    Position = 3
)

// Curve selects how consecutive points of a line or area are joined.
type Curve int

// Curves.
const (
	// Linear joins points with straight segments (the default).
	Linear Curve = iota
	// Monotone is a smooth curve that does not overshoot the data
	// (d3.curveMonotoneX).
	Monotone
	// Step holds each value until the next point (d3.curveStepAfter).
	Step
)

// Order sorts tooltip rows by value.
type Order int

// Orders. Missing values sort last.
const (
	Asc Order = iota + 1
	Desc
)

// Hover describes the data point under the pointer, highlighted with the
// keyboard or an Agent, or clicked.
type Hover struct {
	// Index of the point in the X data (of the slice in a pie chart).
	Index int
	// X is the x value: the number for XValues, the Unix time in milliseconds
	// for XTime, the index for XCategories (or slice index in a pie chart).
	X float64
	// Time is the x value of XTime charts (the bucket start for time-bucket
	// bars).
	Time time.Time
	// End is the end of this point's time bucket in time-bucket bars: the
	// Until entry at Index. It is the zero time.Time for points past the end
	// of Until and in charts without time-bucket bars.
	End time.Time
	// Label is the formatted x value, as in the tooltip title (the slice label
	// in a pie chart).
	Label string
	// Values has one entry per visible series (series hidden with the legend
	// are left out), in legend order, including missing (NaN) values; one
	// entry, the slice, in a pie chart.
	Values []Value

	tip *tipFormat // how DefaultTooltip writes values (nil: defaults)
}

// tipFormat carries a chart's tooltip options to DefaultTooltip.
type tipFormat struct {
	value func(float64) string // YFormat
	sort  Order
	share string // pie charts: the slice's share, shown as the value
}

// Value is one series' value at a hovered point.
type Value struct {
	Series string
	Value  float64 // NaN when missing
	Color  core.Color
}

// Range is the X range selected by brushing (OnBrush), From <= To.
// Values are in X units: numbers for XValues, Unix milliseconds for XTime
// (use FromTime and ToTime), category indices for XCategories (the first and
// last category touched).
type Range struct {
	From, To float64
}

// FromTime returns From as a time (XTime charts), in time.Local.
func (r Range) FromTime() time.Time { return scale.FromUnixMs(r.From, time.Local) }

// ToTime returns To as a time (XTime charts), in time.Local.
func (r Range) ToTime() time.Time { return scale.FromUnixMs(r.To, time.Local) }

// Series is a named sequence of values, one per X value; NaN marks a missing
// value. Create it with S.
type Series struct {
	name   string
	values []float64
	color  core.Color
	hasCol bool
}

// S returns a series. values has one entry per X value (extra values are
// ignored, missing ones count as NaN); NaN marks a missing value, which breaks
// lines and areas.
func S(name string, values []float64) *Series {
	return &Series{name: name, values: values}
}

// Color sets the series color instead of the chart's palette color.
// Calling Color on a nil *Series is a safe no-op returning nil.
func (s *Series) Color(c core.Color) *Series {
	if s == nil {
		return nil
	}
	s.color, s.hasCol = c, true
	return s
}

// Name returns the series name, or "" for a nil *Series.
func (s *Series) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// at returns value i or NaN.
func (s *Series) at(i int) float64 {
	if s == nil || i < 0 || i >= len(s.values) {
		return math.NaN()
	}
	return s.values[i]
}

// Palettes: Tailwind 600 shades on light backgrounds, 400 shades on dark ones.
var (
	lightPalette = []core.Color{
		core.RGB(0x2563eb), core.RGB(0x059669), core.RGB(0xd97706), core.RGB(0xdb2777), core.RGB(0x7c3aed),
		core.RGB(0xea580c), core.RGB(0x0d9488), core.RGB(0xc026d3), core.RGB(0x4f46e5), core.RGB(0xdc2626),
	}
	darkPalette = []core.Color{
		core.RGB(0x60a5fa), core.RGB(0x34d399), core.RGB(0xfbbf24), core.RGB(0xf472b6), core.RGB(0xa78bfa),
		core.RGB(0xfb923c), core.RGB(0x2dd4bf), core.RGB(0xe879f9), core.RGB(0x818cf8), core.RGB(0xf87171),
	}
)

// Palette returns a fresh 10-color slice of the default series colors for th:
// darker shades on light backgrounds and lighter shades on dark backgrounds.
// A nil th resolves against core.LightTheme().
func Palette(th *core.Theme) []core.Color {
	return slices.Clone(defaultPalette(th))
}

func defaultPalette(th *core.Theme) []core.Color {
	if isDark(th) {
		return darkPalette
	}
	return lightPalette
}

func isDark(th *core.Theme) bool {
	if th == nil {
		th = core.LightTheme()
	}
	c := th.Background.Resolve(th)
	return 0.2126*c.R+0.7152*c.G+0.0722*c.B < 0.5
}

// formatValue formats a summary value: up to four decimals, trailing zeros
// dropped, thousands grouped; "–" when missing.
func formatValue(v float64) string {
	return formatValueWithMissing(v, defaultMissingValue)
}

func formatValueWithMissing(v float64, missing string) string {
	switch {
	case math.IsNaN(v):
		return missing
	case math.IsInf(v, 1):
		return "Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}
	s := strconv.FormatFloat(v, 'f', 4, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" {
		s = "0"
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, hasFrac := strings.Cut(s, ".")
	if len(intPart) > 3 {
		var b strings.Builder
		for i, ch := range intPart {
			if i > 0 && (len(intPart)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(ch)
		}
		intPart = b.String()
	}
	s = intPart
	if hasFrac {
		s += "." + frac
	}
	if neg {
		s = "-" + s
	}
	return s
}
