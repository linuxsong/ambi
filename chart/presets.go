package chart

// Line returns a line chart of the series: Grid().Y(), AxisLeft(),
// AxisBottom().Rule(), Lines(), Highlight() and Tooltip(). Set the X data
// with XTime, XValues or XCategories (default: the point index).
func Line(id string, series ...*Series) *XYChart {
	c := XY(id)
	c.series = series
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Lines(), Highlight(), Tooltip())
}

// Area returns an area chart of the series: like Line with an Areas()
// layer below the lines.
func Area(id string, series ...*Series) *XYChart {
	c := XY(id)
	c.series = series
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Areas(), Lines(), Highlight(), Tooltip())
}

// Bar returns a bar chart of one series: Grid().Y(), AxisLeft(),
// AxisBottom().Rule(), Bars(), Highlight() and Tooltip(). Set
// XCategories, or XTime with Until for time buckets.
func Bar(id string, series *Series) *XYChart {
	c := XY(id)
	c.series = []*Series{series}
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Bars(), Highlight(), Tooltip())
}

// Sparkline returns a small line of values without axes or tooltip,
// 24 pixels high: a Lines() layer of one series, named after the chart's
// Label ("value" without one). Area() adds a fill below the line. Its
// summary counts points ("60 points") since it has no X data.
func Sparkline(id string, values []float64) *XYChart {
	c := XY(id).Height(24)
	c.series = []*Series{S("", values)}
	c.spark = true
	return c.Layers(Lines())
}
