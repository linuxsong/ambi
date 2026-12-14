// Package chart draws interactive charts with ui.Canvas: line, area, bar
// (category and time-bucket), pie/donut and sparkline charts with axes,
// grid, legend, tooltip, highlight, brushing, clicks, keyboard navigation
// and an Agent summary.
//
// EXPERIMENTAL: the API may change incompatibly before v1.0; notable changes
// are recorded in CHANGELOG.md.
//
// There are three levels:
//
//   - Ready-made charts: Line, Area, Bar and Sparkline return an *XYChart
//     with preset layers; Pie returns a *PieChart.
//
//     chart.Line("latency", chart.S("p50", p50), chart.S("p99", p99)).
//     XTime(ts).Curve(chart.Monotone).Legend(chart.Bottom)
//
//   - The XY container with layers, drawn in order: Grid, AxisLeft,
//     AxisBottom, Lines, Areas, Bars, Points, Highlight, Tooltip, Brush and
//     Draw. A ready-made chart is the same container, so Add appends layers
//     to it (a threshold line) and every container option still applies.
//
//   - Draw layers paint with a *ui.Painter and the chart's Scales.
//
// Charts are components (ui.ComponentBase): put them in .Child(...). Each
// chart keeps its hover, brush and keyboard state in a child view of its
// own, so hovering re-renders only the chart, and series paths do not
// change while hovering, so their rasterized pixels are reused.
//
// Style options on the container (Curve, LineWidth, Points, PointSize,
// FillOpacity, Gradient, BarRadius, Until) are defaults for its layers;
// a layer's own setting wins. Setting one that no layer uses is a frame
// error (chart "id": Curve has no effect: no Lines or Areas layer), as are
// options that do not fit the X data (Until without XTime).
//
// Zoom by setting XTimeDomain or XDomain and keeping the data: the series
// are clipped to the plot area, and the default Y range, hover, keyboard
// navigation and summary cover only the points inside the domain.
// YInclude keeps values such as a threshold inside the default Y range.
//
// Legends of XY charts are toggle buttons (Checked reflects visibility): a
// click shows only that series (again: all), Cmd- or Shift-click toggles one.
// Tooltip().Content replaces what the tooltip card shows; DefaultTooltip is
// the default content, to extend. Label names a chart for Agents and screen
// readers without a visible Title. SetStrings customizes chart summary and
// highlighted-point templates for an application.
//
// A build error in the first frame leaves the window empty: tests should
// check Headless.Errors.
//
// The package depends only on the standard library, ui, and an internal ui
// invalidation bridge.
package chart
