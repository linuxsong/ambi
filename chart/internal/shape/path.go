package shape

// Op is a path command kind.
type Op uint8

const (
	MoveTo Op = iota
	LineTo
	CubicTo
	Close
)

// Point is a 2D point.
type Point struct{ X, Y float64 }

// Cmd is one path command. P is the end point of MoveTo, LineTo and
// CubicTo; C1 and C2 are the control points of CubicTo. Close has no
// points and returns to the start of the subpath.
type Cmd struct {
	Op     Op
	C1, C2 Point
	P      Point
}

// path collects commands and tracks the current point like d3-path.
type path struct {
	cmds       []Cmd
	start, cur Point
	has        bool
}

func (p *path) moveTo(x, y float64) {
	p.start, p.cur, p.has = Point{x, y}, Point{x, y}, true
	p.cmds = append(p.cmds, Cmd{Op: MoveTo, P: p.cur})
}

func (p *path) lineTo(x, y float64) {
	p.cur, p.has = Point{x, y}, true
	p.cmds = append(p.cmds, Cmd{Op: LineTo, P: p.cur})
}

func (p *path) cubicTo(x1, y1, x2, y2, x, y float64) {
	p.cur, p.has = Point{x, y}, true
	p.cmds = append(p.cmds, Cmd{Op: CubicTo, C1: Point{x1, y1}, C2: Point{x2, y2}, P: p.cur})
}

func (p *path) close() {
	if p.has {
		p.cur = p.start
		p.cmds = append(p.cmds, Cmd{Op: Close})
	}
}
