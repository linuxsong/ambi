package chart

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/chart/internal/scale"
	"github.com/linuxsong/ambi/ui"
)

// RoleChart is the semantic role of a chart: its Label is the chart's
// Title and its Value a summary of the data (or of the highlighted point).
const RoleChart ui.Role = "chart"

// Position places a legend.
type Position int

// Legend positions.
const (
	Top Position = iota + 1
	Bottom
	Right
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

// Series is a named sequence of values, one per X value; NaN marks a
// missing value. Create it with S.
type Series struct {
	name   string
	values []float64
	color  ui.Color
	hasCol bool
}

// S returns a series. values has one entry per X value (extra values are
// ignored, missing ones count as NaN); NaN is a missing value, which
// breaks lines and areas.
func S(name string, values []float64) *Series { return &Series{name: name, values: values} }

// Color sets the series color instead of the chart's palette color.
func (s *Series) Color(c ui.Color) *Series { s.color, s.hasCol = c, true; return s }

// Name returns the series name.
func (s *Series) Name() string { return s.name }

// at returns value i or NaN.
func (s *Series) at(i int) float64 {
	if i < 0 || i >= len(s.values) {
		return math.NaN()
	}
	return s.values[i]
}

// Hover describes the data point under the pointer, highlighted with the
// keyboard or clicked.
type Hover struct {
	// Index of the point in the X data (of the slice in a pie chart).
	Index int
	// X is the x value: the number for XValues, the Unix time in
	// milliseconds for XTime, the index for XCategories.
	X float64
	// Time is the x value of XTime charts (the bucket start for
	// time-bucket bars).
	Time time.Time
	// End is the end of this point's time bucket in time-bucket bars: the
	// Until entry at Index. It is the zero time.Time for points past the
	// end of Until and in charts without time-bucket bars.
	End time.Time
	// Label is the formatted x value, as in the tooltip title (the slice
	// label in a pie chart).
	Label string
	// Values has one entry per visible series (series hidden with the
	// legend are left out), in legend order, including missing (NaN)
	// values; one entry, the slice, in a pie chart.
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
	Color  ui.Color
}

// Range is the X range selected by brushing (OnBrush), From < To.
// Values are in X units: numbers for XValues, Unix milliseconds for XTime
// (use FromTime and ToTime), category indices for XCategories (the first
// and last category touched).
type Range struct {
	From, To float64
}

// FromTime returns From as a time (XTime charts), in time.Local.
func (r Range) FromTime() time.Time { return scale.FromUnixMs(r.From, time.Local) }

// ToTime returns To as a time (XTime charts), in time.Local.
func (r Range) ToTime() time.Time { return scale.FromUnixMs(r.To, time.Local) }

// Palettes: Tailwind 600 shades on light backgrounds, 400 shades on dark
// ones (the colors Welog's charts use).
var (
	lightPalette = []ui.Color{
		ui.RGB(0x2563eb), ui.RGB(0x059669), ui.RGB(0xd97706), ui.RGB(0xdb2777), ui.RGB(0x7c3aed),
		ui.RGB(0xea580c), ui.RGB(0x0d9488), ui.RGB(0xc026d3), ui.RGB(0x4f46e5), ui.RGB(0xdc2626),
	}
	darkPalette = []ui.Color{
		ui.RGB(0x60a5fa), ui.RGB(0x34d399), ui.RGB(0xfbbf24), ui.RGB(0xf472b6), ui.RGB(0xa78bfa),
		ui.RGB(0xfb923c), ui.RGB(0x2dd4bf), ui.RGB(0xe879f9), ui.RGB(0x818cf8), ui.RGB(0xf87171),
	}
)

// Palette returns a copy of the default series colors for a theme: ten colors, a
// darker set on light backgrounds and a lighter one on dark backgrounds.
func Palette(th *ui.Theme) []ui.Color {
	return slices.Clone(defaultPalette(th))
}

func defaultPalette(th *ui.Theme) []ui.Color {
	if isDark(th) {
		return darkPalette
	}
	return lightPalette
}

func isDark(th *ui.Theme) bool {
	c := th.Background
	return 0.2126*c.R+0.7152*c.G+0.0722*c.B < 0.5
}

// formatValue formats a tooltip or summary value: up to four decimals,
// trailing zeros dropped, thousands grouped; "–" when missing.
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
