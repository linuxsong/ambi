package chart

import (
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"weak"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

const defaultMissingValue = "–"

// Strings holds the templates and fallback text that charts use to build
// semantic summaries and highlighted-point descriptions for screen readers and
// Agents. Nil function fields and an empty Missing field fall back to
// DefaultStrings.
type Strings struct {
	// XYSummary formats the semantic Value of an XYChart.
	XYSummary func(XYSummary) string
	// XYPoint formats the semantic Value of an XYChart while a point is
	// highlighted with the keyboard or an Agent.
	XYPoint func(XYPoint) string
	// PieSummary formats the semantic Value of a PieChart.
	PieSummary func(PieSummary) string
	// PieSlice formats the semantic Value of a PieChart while a slice is
	// highlighted with the keyboard or an Agent.
	PieSlice func(SliceSummary) string
	// Missing represents a missing (NaN) value, defaulting to "–".
	Missing string
}

// XYSummary is the structured input passed to Strings.XYSummary. Values are
// already formatted with the chart's YFormat, XFormat or XTimeFormat (or the
// default formatters).
type XYSummary struct {
	Series        []SeriesSummary // shown series, in legend order
	Hidden        []string        // names of series hidden via the legend
	Points, Total int             // points inside the X domain, and total points
	XFrom, XTo    string          // formatted X range; empty for index X
}

// SeriesSummary holds the formatted minimum, maximum and latest values of one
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

var defaultStringsValue = Strings{
	XYSummary:  defaultXYSummary,
	XYPoint:    defaultXYPoint,
	PieSummary: defaultPieSummary,
	PieSlice:   defaultPieSlice,
	Missing:    defaultMissingValue,
}

var (
	activeChartStrings atomic.Int64
	chartStringsStore  struct {
		mu    sync.RWMutex
		byApp map[weak.Pointer[ui.App]]*Strings
	}
)

// DefaultStrings returns the built-in English chart summary strings with every
// field populated.
func DefaultStrings() Strings {
	return defaultStringsValue
}

// SetStrings installs chart summary strings for app and re-renders all of its
// open windows. Like (*ui.App).SetStrings, it may be called before windows are
// built or at any time while running on app's UI thread (inside ui.Run's
// setup callback, event handlers, or app.Post); its per-App registry is safe
// for concurrent use across independent ui.App instances and automatically
// cleans up entries once app is garbage-collected. Nil function fields and an
// empty Missing field fall back to DefaultStrings. Passing a nil app is a
// no-op.
func SetStrings(app *ui.App, s Strings) {
	if app == nil {
		return
	}
	resolved := resolveChartStrings(s)
	wp := weak.Make(app)
	chartStringsStore.mu.Lock()
	if chartStringsStore.byApp == nil {
		chartStringsStore.byApp = make(map[weak.Pointer[ui.App]]*Strings)
	}
	_, existed := chartStringsStore.byApp[wp]
	chartStringsStore.byApp[wp] = &resolved
	if !existed {
		activeChartStrings.Add(1)
		runtime.AddCleanup(app, deleteAppStrings, wp)
	}
	chartStringsStore.mu.Unlock()
	uibridge.RerenderApp(app)
}

func deleteAppStrings(wp weak.Pointer[ui.App]) {
	chartStringsStore.mu.Lock()
	if _, ok := chartStringsStore.byApp[wp]; ok {
		delete(chartStringsStore.byApp, wp)
		activeChartStrings.Add(-1)
	}
	chartStringsStore.mu.Unlock()
}

func stringsFor(app *ui.App) *Strings {
	if app == nil || activeChartStrings.Load() == 0 {
		return &defaultStringsValue
	}
	wp := weak.Make(app)
	chartStringsStore.mu.RLock()
	s := chartStringsStore.byApp[wp]
	chartStringsStore.mu.RUnlock()
	if s == nil {
		return &defaultStringsValue
	}
	return s
}

func resolveChartStrings(s Strings) Strings {
	if s.XYSummary == nil {
		s.XYSummary = defaultXYSummary
	}
	if s.XYPoint == nil {
		s.XYPoint = defaultXYPoint
	}
	if s.PieSummary == nil {
		s.PieSummary = defaultPieSummary
	}
	if s.PieSlice == nil {
		s.PieSlice = defaultPieSlice
	}
	if s.Missing == "" {
		s.Missing = defaultMissingValue
	}
	return s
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
