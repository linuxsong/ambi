// Package chart renders static XY charts with core.Canvas: line, area, bar
// (category and time-bucket), and sparkline charts with axes, grid, read-only
// legend, custom Draw layers, and semantic summaries for screen readers and
// Agents.
//
// EXPERIMENTAL: the API may change incompatibly before v1.0.
//
// There are three levels:
//
//   - Ready-made presets: Line, Area, Bar, and Sparkline return an *XYChart
//     configured with static preset layers.
//
//     chart.Line(chart.S("p50", p50), chart.S("p99", p99)).
//         ID("latency").
//         XTime(ts).Curve(chart.Monotone).Legend(chart.Bottom).
//         Element()
//
//   - The XY container with composable layers drawn in declaration order:
//     Grid, AxisLeft, AxisBottom, Lines, Areas, Bars, Points, and Draw.
//     Presets return the same *XYChart container, so Add appends layers
//     (such as a threshold Draw layer) and every container option applies.
//
//   - Draw layers paint directly with a *core.Painter and the chart's Scales.
//
// Convert a configured *XYChart into a core.Element via Element. Reconciliation
// identity modifiers (Key, GlobalKey, ScopeID) attach to the outer mounted
// component shell, while ID, Private, and RoleChart semantics attach directly
// to the inner chart root container. Prefer XYChart.ID, XYChart.Label, and
// XYChart.Private over wrapping Element() with core.WithID or
// core.WithSemantics, which target the outer transparent component shell rather
// than replacing the chart's inner semantic root.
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
