// Package chart renders interactive charts with core.Canvas: line, area, bar
// (category and time-bucket), pie/donut, and sparkline charts with axes,
// grid, interactive legend toggles, hover/keyboard highlight, pass-through
// core.Overlay tooltips, pointer brushing, click/activate callbacks, keyboard
// navigation, and semantic summaries for screen readers and Agents.
//
// EXPERIMENTAL: the API may change incompatibly before v1.0.
//
// There are three levels:
//
//   - Ready-made presets: Line, Area, Bar, and Sparkline return an *XYChart
//     configured with preset layers; Pie returns a *PieChart.
//
//     chart.Line(chart.S("p50", p50), chart.S("p99", p99)).
//     ID("latency").
//     XTime(ts).Curve(chart.Monotone).Legend(chart.Bottom).
//     Element()
//
//   - The XY container with composable layers drawn in declaration order:
//     Grid, AxisLeft, AxisBottom, Lines, Areas, Bars, Points, Highlight,
//     Tooltip, Brush, and Draw. Presets return the same *XYChart container, so
//     Add appends layers (such as a threshold Draw layer or custom Tooltip)
//     and every container option applies.
//
//   - Draw layers paint directly with a *core.Painter and the chart's Scales
//     and may override hover lookup with Hit.
//
// Convert a configured *XYChart or *PieChart into a core.Element via Element.
// Reconciliation identity modifiers (Key, GlobalKey, ScopeID) attach to the
// outer mounted component shell, while ID, Private, and RoleChart semantics
// attach directly to the inner chart root container. Prefer chart ID, Label,
// and Private methods over wrapping Element() with core.WithID or
// core.WithSemantics, which target the outer transparent component shell
// rather than replacing the chart's inner semantic root.
//
// Pointer clicking/brushing uses OnPointer with explicit pointer capture
// (CapturePointer/ReleasePointer), while semantic activation attaches to
// SemanticsBuilder.OnActivate so pointer clicks on titles or margins do not
// activate the keyboard-highlighted point. XY chart legend items toggle solo
// visibility on plain click and individual visibility on Command- or
// Shift-click, keeping at least one series visible.
//
// Style options on *XYChart (Curve, LineWidth, Points, NoPoints, PointSize,
// FillOpacity, Gradient, BarRadius, Until) supply defaults for its layers; a
// layer's own setting wins. Options that no layer consumes, incompatible X axis
// combinations, unknown wrapped Layer implementations, or non-finite/invalid
// numeric parameters fail deterministically via core.Fail during reconciliation
// so an enclosing core.ErrorBoundary can handle and recover from them.
//
// Summary text is localized via immutable StringSet handles constructed with
// NewStrings and scoped down the tree with WithStrings.
//
// The package depends only on the Go standard library, core, and chart/internal
// packages. Production code in package chart and its subpackages must not
// import reflect.
package chart
