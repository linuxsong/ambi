package svg

import (
	"fmt"
	"math"

	"github.com/linuxsong/ambi/internal/paint"
)

type pathOp uint8

const (
	opMove pathOp = iota
	opLine
	opQuad
	opCubic
	opClose
)

type geometry struct {
	ops  []pathOp
	args []float64
}

func (g *geometry) empty() bool { return len(g.ops) == 0 }

func (g *geometry) moveTo(x, y float64) {
	g.ops = append(g.ops, opMove)
	g.args = append(g.args, x, y)
}

func (g *geometry) lineTo(x, y float64) {
	g.ops = append(g.ops, opLine)
	g.args = append(g.args, x, y)
}

func (g *geometry) quadTo(cx, cy, x, y float64) {
	g.ops = append(g.ops, opQuad)
	g.args = append(g.args, cx, cy, x, y)
}

func (g *geometry) cubicTo(c1x, c1y, c2x, c2y, x, y float64) {
	g.ops = append(g.ops, opCubic)
	g.args = append(g.args, c1x, c1y, c2x, c2y, x, y)
}

func (g *geometry) closePath() {
	g.ops = append(g.ops, opClose)
}

// transformedBounds maps control points through m and pads X/Y by padX/padY.
func (g *geometry) transformedBounds(m matrix, padX, padY float64) (minX, minY, maxX, maxY float64, ok bool) {
	if len(g.args) < 2 {
		return 0, 0, 0, 0, false
	}
	x0, y0 := m.apply(g.args[0], g.args[1])
	minX, minY, maxX, maxY = x0, y0, x0, y0
	for i := 2; i+1 < len(g.args); i += 2 {
		x, y := m.apply(g.args[i], g.args[i+1])
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	return minX - padX, minY - padY, maxX + padX, maxY + padY, true
}

// tightBounds computes the exact transformed geometric bounding box of g
// including quadratic and cubic Bézier extrema.
func (g *geometry) tightBounds(m matrix) (minX, minY, maxX, maxY float64, ok bool) {
	if len(g.ops) == 0 || len(g.args) < 2 {
		return 0, 0, 0, 0, false
	}
	include := func(x, y float64) {
		if !ok {
			minX, minY, maxX, maxY = x, y, x, y
			ok = true
			return
		}
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	includeX := func(x float64) {
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
	}
	includeY := func(y float64) {
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}

	a := g.args
	var curX, curY, startX, startY float64
	for _, op := range g.ops {
		switch op {
		case opMove:
			tx, ty := m.apply(a[0], a[1])
			a = a[2:]
			curX, curY = tx, ty
			startX, startY = tx, ty
			include(tx, ty)
		case opLine:
			tx, ty := m.apply(a[0], a[1])
			a = a[2:]
			include(tx, ty)
			curX, curY = tx, ty
		case opQuad:
			cx, cy := m.apply(a[0], a[1])
			tx, ty := m.apply(a[2], a[3])
			a = a[4:]
			include(tx, ty)
			includeQuadExtrema(curX, cx, tx, includeX)
			includeQuadExtrema(curY, cy, ty, includeY)
			curX, curY = tx, ty
		case opCubic:
			c1x, c1y := m.apply(a[0], a[1])
			c2x, c2y := m.apply(a[2], a[3])
			tx, ty := m.apply(a[4], a[5])
			a = a[6:]
			include(tx, ty)
			includeCubicExtrema(curX, c1x, c2x, tx, includeX)
			includeCubicExtrema(curY, c1y, c2y, ty, includeY)
			curX, curY = tx, ty
		case opClose:
			curX, curY = startX, startY
		}
	}
	return minX, minY, maxX, maxY, ok
}

func includeQuadExtrema(p0, p1, p2 float64, add func(float64)) {
	den := p0 - 2*p1 + p2
	if math.Abs(den) <= 1e-12 {
		return
	}
	t := (p0 - p1) / den
	if t > 0 && t < 1 {
		u := 1 - t
		add(u*u*p0 + 2*u*t*p1 + t*t*p2)
	}
}

func includeCubicExtrema(p0, p1, p2, p3 float64, add func(float64)) {
	a := -p0 + 3*p1 - 3*p2 + p3
	b := 2 * (p0 - 2*p1 + p2)
	c := p1 - p0
	eval := func(t float64) {
		if t > 0 && t < 1 {
			u := 1 - t
			add(u*u*u*p0 + 3*u*u*t*p1 + 3*u*t*t*p2 + t*t*t*p3)
		}
	}
	if math.Abs(a) <= 1e-12 {
		if math.Abs(b) > 1e-12 {
			eval(-c / b)
		}
		return
	}
	disc := b*b - 4*a*c
	if disc < 0 {
		return
	}
	sq := math.Sqrt(disc)
	eval((-b + sq) / (2 * a))
	eval((-b - sq) / (2 * a))
}

func (g *geometry) toPaintPath(m matrix, forStroke bool) *paint.Path {
	return g.relativePath(m, forStroke, 0, 0)
}

func (g *geometry) relativePath(m matrix, forStroke bool, ox, oy float64) *paint.Path {
	p := &paint.Path{}
	a := g.args
	point := func(i int) (float64, float64) { return m.apply(a[i]-ox, a[i+1]-oy) }
	haveSubpath := false
	movedOnly := false
	var lastTX, lastTY float32
	flushZeroStroke := func() {
		if forStroke && haveSubpath && movedOnly {
			p.LineTo(lastTX, lastTY)
		}
		movedOnly = false
	}
	for _, op := range g.ops {
		switch op {
		case opMove:
			flushZeroStroke()
			tx, ty := point(0)
			a = a[2:]
			lastTX, lastTY = float32(tx), float32(ty)
			p.MoveTo(lastTX, lastTY)
			haveSubpath = true
			movedOnly = true
		case opLine:
			tx, ty := point(0)
			a = a[2:]
			p.LineTo(float32(tx), float32(ty))
			movedOnly = false
		case opQuad:
			cx, cy := point(0)
			tx, ty := point(2)
			a = a[4:]
			p.QuadTo(float32(cx), float32(cy), float32(tx), float32(ty))
			movedOnly = false
		case opCubic:
			c1x, c1y := point(0)
			c2x, c2y := point(2)
			tx, ty := point(4)
			a = a[6:]
			p.CubicTo(float32(c1x), float32(c1y), float32(c2x), float32(c2y), float32(tx), float32(ty))
			movedOnly = false
		case opClose:
			flushZeroStroke()
			p.Close()
			haveSubpath = false
		}
	}
	flushZeroStroke()
	return p
}

// kappa is 4*(sqrt(2)-1)/3 for 90-degree cubic Bézier quarter circles.
const kappa = 0.5522847498307936

func buildRectGeometry(x, y, w, h, rx, ry float64) geometry {
	var g geometry
	if w <= 0 || h <= 0 {
		return g
	}
	if rx <= 0 || ry <= 0 {
		g.moveTo(x, y)
		g.lineTo(x+w, y)
		g.lineTo(x+w, y+h)
		g.lineTo(x, y+h)
		g.closePath()
		return g
	}
	rx = min(rx, w/2)
	ry = min(ry, h/2)
	kx, ky := rx*kappa, ry*kappa

	g.moveTo(x+rx, y)
	g.lineTo(x+w-rx, y)
	g.cubicTo(x+w-rx+kx, y, x+w, y+ry-ky, x+w, y+ry)
	g.lineTo(x+w, y+h-ry)
	g.cubicTo(x+w, y+h-ry+ky, x+w-rx+kx, y+h, x+w-rx, y+h)
	g.lineTo(x+rx, y+h)
	g.cubicTo(x+rx-kx, y+h, x, y+h-ry+ky, x, y+h-ry)
	g.lineTo(x, y+ry)
	g.cubicTo(x, y+ry-ky, x+rx-kx, y, x+rx, y)
	g.closePath()
	return g
}

func buildEllipseGeometry(cx, cy, rx, ry float64) geometry {
	var g geometry
	if rx <= 0 || ry <= 0 {
		return g
	}
	kx, ky := rx*kappa, ry*kappa
	g.moveTo(cx+rx, cy)
	g.cubicTo(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry)
	g.cubicTo(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy)
	g.cubicTo(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry)
	g.cubicTo(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy)
	g.closePath()
	return g
}

// parsePointList counts one command per point, excluding the implicit close.
func parsePointList(points string, closed bool, maxCmds int) (geometry, int, error) {
	var g geometry
	p := pathParser{s: points}
	p.skipWSAndComma()
	for !p.eof() {
		x, err := p.readNumber()
		if err != nil {
			return geometry{}, 0, err
		}
		p.skipWSAndComma()
		if p.eof() {
			break // Ignore an unmatched final coordinate.
		}
		if p.cmds >= maxCmds {
			return geometry{}, 0, fmt.Errorf("%w: exceeded %d points", ErrPathLimit, maxCmds)
		}
		y, err := p.readNumber()
		if err != nil {
			return geometry{}, 0, err
		}
		if p.cmds == 0 {
			g.moveTo(x, y)
		} else {
			g.lineTo(x, y)
		}
		p.cmds++
		p.skipWSAndComma()
	}
	if closed && p.cmds >= 2 {
		g.closePath()
	}
	return g, p.cmds, nil
}

func parsePathDataCount(d string, maxCmds int) (geometry, int, error) {
	var g geometry
	p := pathParser{s: d, maxCmds: maxCmds}
	p.skipWSAndComma()
	if p.eof() {
		return g, 0, nil
	}
	var curX, curY float64
	var startX, startY float64
	var ctrlX, ctrlY float64
	var hasCubicCtrl, hasQuadCtrl bool
	var lastCmd byte

	countCmd := func() error {
		p.cmds++
		if p.cmds > p.maxCmds {
			return fmt.Errorf("%w: exceeded %d commands", ErrPathLimit, p.maxCmds)
		}
		return nil
	}

	for {
		p.skipWSAndComma()
		if p.eof() {
			break
		}
		ch := p.s[p.pos]
		var cmd byte
		if isPathCommand(ch) {
			cmd = ch
			p.pos++
		} else {
			if lastCmd == 0 {
				return geometry{}, 0, fmt.Errorf("%w: path must start with M/m command", ErrInvalidSVG)
			}
			cmd = lastCmd
			if cmd == 'M' {
				cmd = 'L'
			} else if cmd == 'm' {
				cmd = 'l'
			}
		}

		if p.cmds == 0 && cmd != 'M' && cmd != 'm' {
			return geometry{}, 0, fmt.Errorf("%w: path must begin with M/m", ErrInvalidSVG)
		}

		switch cmd {
		case 'M', 'm':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'm' && lastCmd != 0 {
				x += curX
				y += curY
			}
			curX, curY = x, y
			startX, startY = x, y
			g.moveTo(x, y)
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		case 'L', 'l':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'l' {
				x += curX
				y += curY
			}
			curX, curY = x, y
			g.lineTo(x, y)
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		case 'H', 'h':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x, err := p.readNumber()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'h' {
				x += curX
			}
			curX = x
			g.lineTo(curX, curY)
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		case 'V', 'v':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			y, err := p.readNumber()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'v' {
				y += curY
			}
			curY = y
			g.lineTo(curX, curY)
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		case 'C', 'c':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x1, y1, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			x2, y2, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'c' {
				x1 += curX
				y1 += curY
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			g.cubicTo(x1, y1, x2, y2, x, y)
			ctrlX, ctrlY = x2, y2
			curX, curY = x, y
			hasCubicCtrl, hasQuadCtrl = true, false
			lastCmd = cmd

		case 'S', 's':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x2, y2, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 's' {
				x2 += curX
				y2 += curY
				x += curX
				y += curY
			}
			x1, y1 := curX, curY
			if hasCubicCtrl {
				x1 = 2*curX - ctrlX
				y1 = 2*curY - ctrlY
			}
			g.cubicTo(x1, y1, x2, y2, x, y)
			ctrlX, ctrlY = x2, y2
			curX, curY = x, y
			hasCubicCtrl, hasQuadCtrl = true, false
			lastCmd = cmd

		case 'Q', 'q':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			qx, qy, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'q' {
				qx += curX
				qy += curY
				x += curX
				y += curY
			}
			g.quadTo(qx, qy, x, y)
			ctrlX, ctrlY = qx, qy
			curX, curY = x, y
			hasCubicCtrl, hasQuadCtrl = false, true
			lastCmd = cmd

		case 'T', 't':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 't' {
				x += curX
				y += curY
			}
			qx, qy := curX, curY
			if hasQuadCtrl {
				qx = 2*curX - ctrlX
				qy = 2*curY - ctrlY
			}
			g.quadTo(qx, qy, x, y)
			ctrlX, ctrlY = qx, qy
			curX, curY = x, y
			hasCubicCtrl, hasQuadCtrl = false, true
			lastCmd = cmd

		case 'A', 'a':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			rx, err := p.readNumber()
			if err != nil {
				return geometry{}, 0, err
			}
			ry, err := p.readNumber()
			if err != nil {
				return geometry{}, 0, err
			}
			xRot, err := p.readNumber()
			if err != nil {
				return geometry{}, 0, err
			}
			largeArc, err := p.readFlag()
			if err != nil {
				return geometry{}, 0, err
			}
			sweep, err := p.readFlag()
			if err != nil {
				return geometry{}, 0, err
			}
			x, y, err := p.readPair()
			if err != nil {
				return geometry{}, 0, err
			}
			if cmd == 'a' {
				x += curX
				y += curY
			}
			appendArcCubic(&g, curX, curY, rx, ry, xRot, largeArc, sweep, x, y)
			curX, curY = x, y
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		case 'Z', 'z':
			if err := countCmd(); err != nil {
				return geometry{}, 0, err
			}
			g.closePath()
			curX, curY = startX, startY
			hasCubicCtrl, hasQuadCtrl = false, false
			lastCmd = cmd

		default:
			return geometry{}, 0, fmt.Errorf("%w: unexpected path token %q", ErrInvalidSVG, ch)
		}
	}
	return g, p.cmds, nil
}

type pathParser struct {
	s       string
	pos     int
	cmds    int
	maxCmds int
}

func (p *pathParser) eof() bool { return p.pos >= len(p.s) }

func (p *pathParser) skipWSAndComma() {
	for p.pos < len(p.s) && isWSOrComma(p.s[p.pos]) {
		p.pos++
	}
}

func (p *pathParser) readNumber() (float64, error) {
	p.skipWSAndComma()
	if p.eof() {
		return 0, fmt.Errorf("%w: unexpected end of path data", ErrInvalidSVG)
	}
	v, next, ok := scanFloatToken(p.s, p.pos)
	if !ok || !finite64(v) {
		return 0, fmt.Errorf("%w: invalid path number at %d", ErrInvalidSVG, p.pos)
	}
	p.pos = next
	return v, nil
}

func (p *pathParser) readPair() (float64, float64, error) {
	x, err := p.readNumber()
	if err != nil {
		return 0, 0, err
	}
	y, err := p.readNumber()
	if err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

// readFlag parses a single SVG elliptical arc flag ('0' or '1'), supporting
// compact paths with no delimiter between flags and the following coordinate.
func (p *pathParser) readFlag() (bool, error) {
	p.skipWSAndComma()
	if p.eof() {
		return false, fmt.Errorf("%w: missing arc flag", ErrInvalidSVG)
	}
	b := p.s[p.pos]
	if b != '0' && b != '1' {
		return false, fmt.Errorf("%w: invalid arc flag %q", ErrInvalidSVG, b)
	}
	p.pos++
	return b == '1', nil
}

func isPathCommand(b byte) bool {
	switch b {
	case 'M', 'm', 'L', 'l', 'H', 'h', 'V', 'v', 'C', 'c', 'S', 's', 'Q', 'q', 'T', 't', 'A', 'a', 'Z', 'z':
		return true
	default:
		return false
	}
}

// appendArcCubic converts an SVG elliptical arc from (x1, y1) to (x2, y2) into
// cubic Bézier segments according to W3C SVG 1.1 Appendix F.6.5 / F.6.6.
func appendArcCubic(g *geometry, x1, y1, rx, ry, xAxisRot float64, largeArc, sweep bool, x2, y2 float64) {
	if !finite64(x1) || !finite64(y1) || !finite64(x2) || !finite64(y2) ||
		!finite64(rx) || !finite64(ry) || !finite64(xAxisRot) {
		return
	}
	if x1 == x2 && y1 == y2 {
		return
	}
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	if rx == 0 || ry == 0 {
		g.lineTo(x2, y2)
		return
	}

	phi := math.Mod(xAxisRot, 360) * math.Pi / 180
	cosPhi, sinPhi := math.Cos(phi), math.Sin(phi)
	dx2 := 0.5*x1 - 0.5*x2
	dy2 := 0.5*y1 - 0.5*y2
	x1p := cosPhi*dx2 + sinPhi*dy2
	y1p := -sinPhi*dx2 + cosPhi*dy2
	if !finite64(x1p) || !finite64(y1p) {
		g.lineTo(x2, y2)
		return
	}

	// Normalize with hypot instead of squaring radii directly so large radii
	// (e.g. 1e200) never overflow intermediate products to +Inf/NaN.
	qx, qy := x1p/rx, y1p/ry
	if !finite64(qx) || !finite64(qy) {
		g.lineTo(x2, y2)
		return
	}
	q := math.Hypot(qx, qy)
	if !finite64(q) || q == 0 {
		g.lineTo(x2, y2)
		return
	}
	if q > 1 {
		rx *= q
		ry *= q
		if !finite64(rx) || !finite64(ry) {
			g.lineTo(x2, y2)
			return
		}
		qx /= q
		qy /= q
		q = 1
	}

	rad := math.Sqrt(max(0, (1-q)*(1+q)))
	if largeArc == sweep {
		rad = -rad
	}
	nx, ny := qx/q, qy/q
	cxp := rad * rx * ny
	cyp := -rad * ry * nx

	cx := cosPhi*cxp - sinPhi*cyp + (0.5*x1 + 0.5*x2)
	cy := sinPhi*cxp + cosPhi*cyp + (0.5*y1 + 0.5*y2)
	if !finite64(cx) || !finite64(cy) {
		g.lineTo(x2, y2)
		return
	}

	ux, uy := qx-rad*ny, qy+rad*nx
	vx, vy := -qx-rad*ny, -qy+rad*nx
	theta1 := math.Atan2(uy, ux)
	// At nearly coincident endpoints the dot product can round to one.
	// Take the minor angle from both products, then select the requested
	// arc explicitly, even if the cross product rounded to signed zero.
	cross := float64(ux*vy) - float64(uy*vx)
	dot := float64(ux*vx) + float64(uy*vy)
	dTheta := math.Abs(math.Atan2(cross, dot))
	if largeArc {
		dTheta = 2*math.Pi - dTheta
	}
	if !sweep {
		dTheta = -dTheta
	}
	// When a minor arc's radius precision dwarfs both 1 px and the half-chord,
	// emit a straight segment so cos/sin rounding is not amplified by r.
	if !largeArc && max(rx, ry)*1e-12 > max(1.0, math.Hypot(dx2, dy2)) {
		g.lineTo(x2, y2)
		return
	}

	segs := max(1, min(4, int(math.Ceil(math.Abs(dTheta)/(math.Pi*0.5)))))
	step := dTheta / float64(segs)
	var cubics [4][6]float64
	for i := range segs {
		a0 := theta1 + float64(i)*step
		a1 := theta1 + float64(i+1)*step
		alpha := (4.0 / 3.0) * math.Tan((a1-a0)*0.25)

		sin0, cos0 := math.Sin(a0), math.Cos(a0)
		sin1, cos1 := math.Sin(a1), math.Cos(a1)

		c1px, c1py := cos0-alpha*sin0, sin0+alpha*cos0
		c2px, c2py := cos1+alpha*sin1, sin1-alpha*cos1

		toAbs := func(px, py float64) (float64, float64) {
			sx, sy := px*rx, py*ry
			return cx + cosPhi*sx - sinPhi*sy, cy + sinPhi*sx + cosPhi*sy
		}
		c1x, c1y := toAbs(c1px, c1py)
		c2x, c2y := toAbs(c2px, c2py)
		ex, ey := x2, y2
		if i < segs-1 {
			ex, ey = toAbs(cos1, sin1)
		}
		if !finite64(c1x) || !finite64(c1y) || !finite64(c2x) || !finite64(c2y) || !finite64(ex) || !finite64(ey) {
			g.lineTo(x2, y2)
			return
		}
		cubics[i] = [6]float64{c1x, c1y, c2x, c2y, ex, ey}
	}
	for i := range segs {
		c := cubics[i]
		g.cubicTo(c[0], c[1], c[2], c[3], c[4], c[5])
	}
}
