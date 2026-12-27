package chart

import (
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/core"
)

const defaultMissingValue = "–"

// Strings configures summary templates and fallback missing-value text for
// charts. Nil function fields and an empty Missing field fall back to the
// built-in English defaults when compiled via NewStrings.
type Strings struct {
	// XYSummary formats the semantic Value of an XYChart.
	XYSummary func(XYSummary) string
	// XYPoint formats the semantic Value of an XYChart while a point is
	// highlighted (reserved for interactive charts).
	XYPoint func(XYPoint) string
	// PieSummary formats the semantic Value of a PieChart (reserved for pie
	// charts).
	PieSummary func(PieSummary) string
	// PieSlice formats the semantic Value of a PieChart while a slice is
	// highlighted (reserved for pie charts).
	PieSlice func(SliceSummary) string
	// Missing represents a missing (NaN) value; empty normalizes to "–" (U+2013).
	Missing string
}

// XYSummary is the structured input passed to Strings.XYSummary. Values are
// already formatted with the chart's YFormat, XFormat, or XTimeFormat (or the
// default formatters).
type XYSummary struct {
	Series        []SeriesSummary // shown series, in legend order
	Hidden        []string        // names of series hidden via the legend
	Points, Total int             // points inside the X domain, and total points
	XFrom, XTo    string          // formatted X range; empty for index X
}

// SeriesSummary holds the formatted minimum, maximum, and latest values of one
// visible series inside the chart's X domain.
type SeriesSummary struct {
	Name, Min, Max, Latest string
}

// XYPoint is the structured input passed to Strings.XYPoint for one
// highlighted point.
type XYPoint struct {
	X      string
	Values []SeriesValue
}

// SeriesValue pairs a series name with its formatted value at a point.
type SeriesValue struct {
	Series, Value string
}

// PieSummary is the structured input passed to Strings.PieSummary.
type PieSummary struct {
	Slices []SliceSummary
	Total  string
}

// SliceSummary describes one slice of a PieChart with its formatted value and
// percentage share.
type SliceSummary struct {
	Name, Value, Share string
}

const (
	customXYSummary uint8 = 1 << iota
	customXYPoint
	customPieSummary
	customPieSlice
)

type stringSetData struct {
	xySummary   func(XYSummary) string
	xyPoint     func(XYPoint) string
	pieSummary  func(PieSummary) string
	pieSlice    func(SliceSummary) string
	missing     string
	customFuncs uint8
}

var defaultStringSetData = &stringSetData{
	xySummary:  defaultXYSummary,
	xyPoint:    defaultXYPoint,
	pieSummary: defaultPieSummary,
	pieSlice:   defaultPieSlice,
	missing:    defaultMissingValue,
}

var defaultStringSet = StringSet{data: defaultStringSetData}

var stringsEnvKey = core.NewCustomEnvironmentKey(defaultStringSet, stringSetEqual)

// StringSet is an immutable handle to chart summary templates.
// Its zero value is equivalent to NewStrings(DefaultStrings()).
//
// Stability contract: StringSets containing custom formatter functions MUST be
// constructed outside Build/Func/component evaluation (for example in a package
// variable, core.InitContext, or core.State[StringSet]) and reused stably
// across frames. Custom closures must not depend on mutable captured state
// without replacing the handle. StringSets that override only Missing (with all
// function fields nil) compare by value and may be constructed inline.
type StringSet struct {
	data *stringSetData
}

func (s StringSet) resolved() *stringSetData {
	if s.data == nil {
		return defaultStringSetData
	}
	return s.data
}

func stringSetEqual(a, b StringSet) bool {
	da, db := a.resolved(), b.resolved()
	if da == db {
		return true
	}
	if da.customFuncs == 0 && db.customFuncs == 0 {
		return da.missing == db.missing
	}
	return false
}

// DefaultStrings returns a fresh template value with Missing set to "–"
// (U+2013) and all four formatter fields nil. It is intended only as a
// configuration template passed to NewStrings; do not invoke its nil function
// fields directly.
func DefaultStrings() Strings {
	return Strings{Missing: defaultMissingValue}
}

// NewStrings compiles s into an immutable StringSet handle. Nil formatter
// fields fall back to the built-in English formatters and an empty Missing
// string normalizes to "–" (U+2013).
//
// StringSets containing custom formatter functions MUST be created outside
// render callbacks (Build/Func) and reused across frames so incremental
// verification and environment equality remain stable.
func NewStrings(s Strings) StringSet {
	d := *defaultStringSetData
	if s.XYSummary != nil {
		d.xySummary = s.XYSummary
		d.customFuncs |= customXYSummary
	}
	if s.XYPoint != nil {
		d.xyPoint = s.XYPoint
		d.customFuncs |= customXYPoint
	}
	if s.PieSummary != nil {
		d.pieSummary = s.PieSummary
		d.customFuncs |= customPieSummary
	}
	if s.PieSlice != nil {
		d.pieSlice = s.PieSlice
		d.customFuncs |= customPieSlice
	}
	if s.Missing != "" {
		d.missing = s.Missing
	}
	if d.customFuncs == 0 && d.missing == defaultMissingValue {
		return defaultStringSet
	}
	return StringSet{data: &d}
}

// WithStrings overrides the active chart summary StringSet for descendants of
// child without creating a RenderNode.
//
// If s contains custom formatter functions, pass a handle created outside
// Build/Func (e.g. a package variable, InitContext value, or
// core.State[StringSet]) so the handle remains stable across frames.
func WithStrings(s StringSet, child core.Element) core.Element {
	return core.WithEnvironment(stringsEnvKey, StringSet{data: s.resolved()}, child)
}

func defaultXYSummary(s XYSummary) string {
	var b strings.Builder
	b.Grow(64 + len(s.Series)*48)
	var numBuf [20]byte
	b.Write(strconv.AppendInt(numBuf[:0], int64(len(s.Series)), 10))
	b.WriteString(" series (")
	for i, sr := range s.Series {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(sr.Name)
	}
	if len(s.Hidden) > 0 {
		b.WriteString("; hidden: ")
		for i, name := range s.Hidden {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(name)
		}
	}
	b.WriteString("), ")
	if s.Points != s.Total {
		b.Write(strconv.AppendInt(numBuf[:0], int64(s.Points), 10))
		b.WriteString(" of ")
	}
	b.Write(strconv.AppendInt(numBuf[:0], int64(s.Total), 10))
	b.WriteString(" points")
	if s.XFrom != "" || s.XTo != "" {
		b.WriteString("; x ")
		b.WriteString(s.XFrom)
		b.WriteString(" to ")
		b.WriteString(s.XTo)
	}
	for _, sr := range s.Series {
		b.WriteString("; ")
		b.WriteString(sr.Name)
		b.WriteString(": min ")
		b.WriteString(sr.Min)
		b.WriteString(", max ")
		b.WriteString(sr.Max)
		b.WriteString(", latest ")
		b.WriteString(sr.Latest)
	}
	return b.String()
}

func defaultXYPoint(p XYPoint) string {
	var b strings.Builder
	b.Grow(len(p.X) + 1 + len(p.Values)*24)
	b.WriteString(p.X)
	b.WriteByte(':')
	for i, v := range p.Values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte(' ')
		b.WriteString(v.Series)
		b.WriteByte(' ')
		b.WriteString(v.Value)
	}
	return b.String()
}

func defaultPieSlice(s SliceSummary) string {
	var b strings.Builder
	b.Grow(len(s.Name) + len(s.Value) + len(s.Share) + 5)
	b.WriteString(s.Name)
	b.WriteString(": ")
	b.WriteString(s.Value)
	b.WriteString(" (")
	b.WriteString(s.Share)
	b.WriteByte(')')
	return b.String()
}

func defaultPieSummary(s PieSummary) string {
	var b strings.Builder
	b.Grow(32 + len(s.Slices)*32)
	var numBuf [20]byte
	b.Write(strconv.AppendInt(numBuf[:0], int64(len(s.Slices)), 10))
	b.WriteString(" slices, total ")
	b.WriteString(s.Total)
	for _, sl := range s.Slices {
		b.WriteString("; ")
		b.WriteString(sl.Name)
		b.WriteString(": ")
		b.WriteString(sl.Value)
		b.WriteString(" (")
		b.WriteString(sl.Share)
		b.WriteByte(')')
	}
	return b.String()
}
