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

// AreaFlatBase is like AreaBase but closes each contiguous finite run with a
// single flat baseline segment instead of repeating intermediate x samples.
func AreaFlatBase(xs, ys []float64, baseY float64, c Curve) []Cmd {
	if !finite(baseY) {
		return nil
	}
	p := &path{}
	cv := newCurve(c, p)
	n := min(len(xs), len(ys))
	on := false
	var startX, endX float64
	for i := 0; i <= n; i++ {
		defined := i < n && finite(xs[i]) && finite(ys[i])
		if defined != on {
			if on = defined; on {
				startX = xs[i]
				cv.areaStart()
				cv.lineStart()
			} else {
				cv.lineEnd()
				closeFlatRun(p, startX, endX, baseY)
				cv.areaEnd()
			}
		}
		if on {
			endX = xs[i]
			cv.point(xs[i], ys[i])
		}
	}
	return p.cmds
}

func closeFlatRun(p *path, startX, endX, baseY float64) {
	p.lineTo(endX, baseY)
	if endX != startX {
		p.lineTo(startX, baseY)
	}
	p.close()
}

// AreaFlatBaseFromTop constructs a flat-baseline area path by reusing
// precomputed Line commands for the top edge.
func AreaFlatBaseFromTop(topCmds []Cmd, baseY float64) []Cmd {
	if !finite(baseY) || len(topCmds) == 0 {
		return nil
	}
	out := make([]Cmd, 0, len(topCmds)+4)
	var startX, curX float64
	inRun := false
	runLen := 0
	flush := func() {
		if !inRun {
			return
		}
		out = append(out, Cmd{Op: LineTo, P: Point{curX, baseY}})
		if curX != startX {
			out = append(out, Cmd{Op: LineTo, P: Point{startX, baseY}})
		}
		out = append(out, Cmd{Op: Close})
		inRun = false
	}
	for _, cmd := range topCmds {
		switch cmd.Op {
		case MoveTo:
			flush()
			startX, curX = cmd.P.X, cmd.P.X
			inRun, runLen = true, 1
			out = append(out, cmd)
		case LineTo, CubicTo:
			curX = cmd.P.X
			runLen++
			out = append(out, cmd)
		case Close:
			if inRun && runLen == 1 {
				flush()
			} else if inRun {
				out = append(out, cmd)
				inRun = false
			}
		}
	}
	flush()
	return out
}
