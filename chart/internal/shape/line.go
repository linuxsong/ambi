package shape

import "math"

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Line returns the path through the points (xs[i], ys[i]) joined by curve
// c, like d3.line().defined(...). A point with a NaN or infinite coordinate
// is missing and splits the line into separate subpaths; an isolated point
// becomes MoveTo followed by Close (d3's "M x,y Z"), which only shows when
// stroked with round or square caps. Extra elements of the longer slice
// are ignored.
func Line(xs, ys []float64, c Curve) []Cmd {
	p := &path{}
	cv := newCurve(c, p)
	n := min(len(xs), len(ys))
	on := false
	for i := 0; i <= n; i++ {
		defined := i < n && finite(xs[i]) && finite(ys[i])
		if defined != on {
			if on = defined; on {
				cv.lineStart()
			} else {
				cv.lineEnd()
			}
		}
		if on {
			cv.point(xs[i], ys[i])
		}
	}
	return p.cmds
}

// Area returns the closed region between the top line (xs[i], y1[i]) and
// the baseline (xs[i], y0[i]) like d3.area().defined(...): the top line
// runs forward, the baseline backward, both through curve c. An index with
// any non-finite value is missing and splits the area into separate
// closed subpaths.
func Area(xs, y0, y1 []float64, c Curve) []Cmd {
	p := &path{}
	cv := newCurve(c, p)
	n := min(len(xs), len(y0), len(y1))
	on := false
	j := 0
	for i := 0; i <= n; i++ {
		defined := i < n && finite(xs[i]) && finite(y0[i]) && finite(y1[i])
		if defined != on {
			if on = defined; on {
				j = i
				cv.areaStart()
				cv.lineStart()
			} else {
				cv.lineEnd()
				cv.lineStart()
				for k := i - 1; k >= j; k-- {
					cv.point(xs[k], y0[k])
				}
				cv.lineEnd()
				cv.areaEnd()
			}
		}
		if on {
			cv.point(xs[i], y1[i])
		}
	}
	return p.cmds
}

// AreaBase is Area with a constant baseline y0.
func AreaBase(xs, ys []float64, y0 float64, c Curve) []Cmd {
	base := make([]float64, len(ys))
	for i := range base {
		base[i] = y0
	}
	return Area(xs, base, ys, c)
}
