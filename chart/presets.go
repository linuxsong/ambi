package chart

// Line returns a static line chart of the series: Grid().Y(), AxisLeft(),
// AxisBottom().Rule(), and Lines(). Set the X data with XTime, XValues, or
// XCategories (default: the point index).
func Line(series ...*Series) *XYChart {
	c := XY()
	c.series = series
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Lines())
}

// Area returns a static area chart of the series: like Line with an Areas()
// layer below the lines.
func Area(series ...*Series) *XYChart {
	c := XY()
	c.series = series
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Areas(), Lines())
}

// Bar returns a static bar chart of one series: Grid().Y(), AxisLeft(),
// AxisBottom().Rule(), and Bars(). Set XCategories, or XTime with Until for
// time buckets.
func Bar(series *Series) *XYChart {
	c := XY()
	c.series = []*Series{series}
	return c.Layers(Grid().Y(), AxisLeft(), AxisBottom().Rule(), Bars())
}

// Sparkline returns a small line of values without axes, 24 pixels high: a
// Lines() layer of one series named after the chart's Label ("value" without
// one). Area() adds a fill below the line. Its summary counts points ("60
// points") since it has no X data.
func Sparkline(values []float64) *XYChart {
	c := XY().Height(24)
	c.series = []*Series{S("", values)}
	c.spark = true
	return c.Layers(Lines())
}
