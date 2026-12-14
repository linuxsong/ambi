package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// point is a position on the 24-unit icon grid.
type point struct{ x, y float64 }

// shape mirrors text.iconShape: subpaths as one command byte per path
// command in ops, with the commands' arguments in order in args. The
// commands and their arguments are
//
//	M x y                start a subpath at (x, y)
//	L x y                line to (x, y)
//	A cx cy r sweep x y  circular arc around (cx, cy) to (x, y), turning
//	                     sweep degrees, clockwise on screen when positive
//	Q cx cy x y          quadratic Bézier curve to (x, y)
//	C x1 y1 x2 y2 x y    cubic Bézier curve to (x, y)
//	Z                    close the subpath
//	O cx cy r            circle, a closed subpath of its own
//
// All are stroked with round caps and joins, as SVG strokes them.
type shape struct {
	ops  string
	args []float64
}

// opArgs is the number of arguments of each command of shape.ops.
var opArgs = map[byte]int{'M': 2, 'L': 2, 'A': 6, 'Q': 4, 'C': 6, 'Z': 0, 'O': 3}

func (s *shape) op(op byte, args ...float64) {
	s.ops += string(op)
	s.args = append(s.args, args...)
}

// rootAttrs is the exact root element every Lucide icon has: a 24-unit grid
// stroked 2 units wide with round caps and joins, matching text.iconStroke.
var rootAttrs = map[string]string{
	"xmlns":           "http://www.w3.org/2000/svg",
	"width":           "24",
	"height":          "24",
	"viewBox":         "0 0 24 24",
	"fill":            "none",
	"stroke":          "currentColor",
	"stroke-width":    "2",
	"stroke-linecap":  "round",
	"stroke-linejoin": "round",
}

// convertSVG converts a Lucide SVG to a shape. Anything outside the supported
// subset (ADR-068 §15.5.3) is an error, so a Lucide upgrade cannot silently
// drop or distort a part of an icon.
func convertSVG(data []byte) (shape, error) {
	var s shape
	dec := xml.NewDecoder(bytes.NewReader(data))
	depth, roots := 0, 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return shape{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			attrs, err := attrMap(t)
			if err != nil {
				return shape{}, err
			}
			switch depth {
			case 1:
				roots++
				if t.Name.Local != "svg" {
					return shape{}, fmt.Errorf("root element <%s>, want <svg>", t.Name.Local)
				}
				if err := checkRoot(attrs); err != nil {
					return shape{}, err
				}
			case 2:
				if err := s.addElement(t.Name.Local, attrs); err != nil {
					return shape{}, fmt.Errorf("<%s>: %w", t.Name.Local, err)
				}
			default:
				return shape{}, fmt.Errorf("unsupported nested element <%s>", t.Name.Local)
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return shape{}, fmt.Errorf("unsupported text %q", bytes.TrimSpace(t))
			}
		case xml.Comment:
		default:
			return shape{}, fmt.Errorf("unsupported XML token %T", tok)
		}
	}
	if roots != 1 {
		return shape{}, fmt.Errorf("%d root elements, want one <svg>", roots)
	}
	return s, nil
}

func attrMap(t xml.StartElement) (map[string]string, error) {
	m := make(map[string]string, len(t.Attr))
	for _, a := range t.Attr {
		name := a.Name.Local
		if a.Name.Space != "" {
			name = a.Name.Space + ":" + name
		}
		if _, dup := m[name]; dup {
			return nil, fmt.Errorf("<%s>: duplicate attribute %s", t.Name.Local, name)
		}
		m[name] = a.Value
	}
	return m, nil
}

func checkRoot(attrs map[string]string) error {
	for k, v := range attrs {
		if want, ok := rootAttrs[k]; !ok {
			return fmt.Errorf("<svg>: unsupported attribute %s", k)
		} else if v != want {
			return fmt.Errorf("<svg>: %s=%q, want %q", k, v, want)
		}
	}
	for k := range rootAttrs {
		if _, ok := attrs[k]; !ok {
			return fmt.Errorf("<svg>: missing attribute %s", k)
		}
	}
	return nil
}

// addElement converts one child of the root element.
func (s *shape) addElement(name string, attrs map[string]string) error {
	switch name {
	case "path":
		if err := onlyAttrs(attrs, "d"); err != nil {
			return err
		}
		d, ok := attrs["d"]
		if !ok {
			return errors.New("missing attribute d")
		}
		p := pen{s: s}
		return p.path(d)
	case "line":
		if err := onlyAttrs(attrs, "x1", "y1", "x2", "y2"); err != nil {
			return err
		}
		v, err := numAttrs(attrs, "x1", "y1", "x2", "y2")
		if err != nil {
			return err
		}
		p := pen{s: s}
		p.moveTo(point{v[0], v[1]})
		return p.lineTo(point{v[2], v[3]})
	case "circle":
		if err := onlyAttrs(attrs, "cx", "cy", "r", "fill"); err != nil {
			return err
		}
		v, err := numAttrs(attrs, "cx", "cy", "r")
		if err != nil {
			return err
		}
		if !(v[2] > 0) {
			return fmt.Errorf("radius %v", v[2])
		}
		// A filled dot inside its stroke is the same as its stroked outline,
		// so it needs no fill primitive (ADR-068 §15.5.3). The stroke, rounded
		// to whole pixels, can be as thin as 1.5 units (text.iconStroke at
		// 16 px), and a circle of radius r strokes a hole when r is more
		// than half the stroke width, so only r <= 0.5 is always inside.
		if fill, ok := attrs["fill"]; ok && (fill != "currentColor" || v[2] > 0.5) {
			return fmt.Errorf("unsupported fill=%q with r=%v", fill, v[2])
		}
		s.op('O', v[0], v[1], v[2])
		return nil
	case "rect":
		if err := onlyAttrs(attrs, "x", "y", "width", "height", "rx", "ry"); err != nil {
			return err
		}
		return s.addRect(attrs)
	}
	return errors.New("unsupported element")
}

func onlyAttrs(attrs map[string]string, allowed ...string) error {
	for k := range attrs {
		found := false
		for _, a := range allowed {
			found = found || k == a
		}
		if !found {
			return fmt.Errorf("unsupported attribute %s", k)
		}
	}
	return nil
}

func numAttrs(attrs map[string]string, names ...string) ([]float64, error) {
	v := make([]float64, len(names))
	for i, n := range names {
		s, ok := attrs[n]
		if !ok {
			return nil, fmt.Errorf("missing attribute %s", n)
		}
		f, err := parseNumber(s)
		if err != nil {
			return nil, fmt.Errorf("attribute %s: %w", n, err)
		}
		v[i] = f
	}
	return v, nil
}

// addRect adds a rectangle whose rounded corners are quarter arcs.
func (s *shape) addRect(attrs map[string]string) error {
	v, err := numAttrs(attrs, "x", "y", "width", "height")
	if err != nil {
		return err
	}
	x, y, w, h := v[0], v[1], v[2], v[3]
	if !(w > 0 && h > 0) {
		return fmt.Errorf("size %vx%v", w, h)
	}
	var rx, ry float64
	_, hasRX := attrs["rx"]
	_, hasRY := attrs["ry"]
	if hasRX {
		r, err := numAttrs(attrs, "rx")
		if err != nil {
			return err
		}
		rx = r[0]
	}
	if hasRY {
		r, err := numAttrs(attrs, "ry")
		if err != nil {
			return err
		}
		ry = r[0]
	}
	switch {
	case hasRX && !hasRY:
		ry = rx
	case hasRY && !hasRX:
		rx = ry
	}
	if rx != ry || rx < 0 {
		return fmt.Errorf("unsupported corner radii rx=%v ry=%v", rx, ry)
	}
	r := min(rx, w/2, h/2)
	p := pen{s: s}
	if r == 0 {
		p.moveTo(point{x, y})
		for _, q := range []point{{x + w, y}, {x + w, y + h}, {x, y + h}} {
			if err := p.lineTo(q); err != nil {
				return err
			}
		}
		return p.close()
	}
	corner := func(edgeEnd, arcEnd point) error {
		if edgeEnd != p.cur {
			if err := p.lineTo(edgeEnd); err != nil {
				return err
			}
		}
		return p.arcTo(r, r, 0, false, true, arcEnd)
	}
	p.moveTo(point{x + r, y})
	steps := [][2]point{
		{{x + w - r, y}, {x + w, y + r}},
		{{x + w, y + h - r}, {x + w - r, y + h}},
		{{x + r, y + h}, {x, y + h - r}},
		{{x, y + r}, {x + r, y}},
	}
	for _, st := range steps {
		if err := corner(st[0], st[1]); err != nil {
			return err
		}
	}
	return p.close()
}

// pen turns path segments into shape commands. A subpath's M is written
// with its first segment, so a lone move-to draws nothing, as in SVG.
type pen struct {
	s          *shape
	cur, start point
	started    bool // the current subpath's M is written
}

func (p *pen) moveTo(q point) {
	p.cur, p.start, p.started = q, q, false
}

// begin writes the current subpath's M before its first segment.
func (p *pen) begin() {
	if !p.started {
		p.s.op('M', p.start.x, p.start.y)
		p.started = true
	}
}

func (p *pen) lineTo(q point) error {
	if q == p.cur {
		// SVG would draw a round dot here; Lucide draws dots as 0.01-long
		// segments instead, so a zero-length one is unexpected.
		return fmt.Errorf("zero-length segment at %v", q)
	}
	p.begin()
	p.s.op('L', q.x, q.y)
	p.cur = q
	return nil
}

// close closes the current subpath; the next one starts at its start
// point, as in SVG.
func (p *pen) close() error {
	if !p.started {
		// SVG would draw a dot for "M x y Z" as for a zero-length segment.
		return fmt.Errorf("zero-length subpath at %v", p.start)
	}
	p.s.op('Z')
	p.cur, p.started = p.start, false
	return nil
}

func (p *pen) cubicTo(c1, c2, q point) {
	p.begin()
	p.s.op('C', c1.x, c1.y, c2.x, c2.y, q.x, q.y)
	p.cur = q
}

func (p *pen) quadTo(c, q point) {
	p.begin()
	p.s.op('Q', c.x, c.y, q.x, q.y)
	p.cur = q
}

// arcTo adds an SVG elliptical arc from the current point to q (SVG 1.1
// F.6.5). Circular arcs become A commands; others become cubic Béziers.
func (p *pen) arcTo(rx, ry, rotation float64, large, sweep bool, q point) error {
	p0 := p.cur
	if q == p0 {
		return fmt.Errorf("zero-length arc at %v", q)
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx == 0 || ry == 0 {
		return fmt.Errorf("arc with zero radius at %v", q)
	}
	p.begin()
	if rx == ry && math.Mod(rotation, 360) == 0 {
		a := circularArc(p0, q, rx, large, sweep)
		p.s.op('A', a.cx, a.cy, a.r, a.sweep, q.x, q.y)
	} else {
		for _, c := range ellipticalArc(p0, q, rx, ry, rotation, large, sweep) {
			p.s.op('C', c[1].x, c[1].y, c[2].x, c[2].y, c[3].x, c[3].y)
		}
	}
	p.cur = q
	return nil
}

// arc is a circular arc: its center, radius, and the angle it turns in
// degrees, clockwise on screen (+y down) when positive.
type arc struct{ cx, cy, r, sweep float64 }

// circularArc returns the circular arc of radius r from p0 to p1, scaling r
// up when it cannot span the chord (SVG 1.1 F.6.6).
func circularArc(p0, p1 point, r float64, large, sweep bool) arc {
	hx, hy := (p0.x-p1.x)/2, (p0.y-p1.y)/2
	d2 := hx*hx + hy*hy
	if lambda := d2 / (r * r); lambda > 1 {
		r *= math.Sqrt(lambda)
	}
	k := math.Sqrt(max(0, (r*r-d2)/d2))
	if large == sweep {
		k = -k
	}
	cx := k*hy + (p0.x+p1.x)/2
	cy := -k*hx + (p0.y+p1.y)/2
	a0 := math.Atan2(p0.y-cy, p0.x-cx)
	d := sweepAngle(a0, math.Atan2(p1.y-cy, p1.x-cx), sweep)
	return arc{cx: round4(cx), cy: round4(cy), r: round4(r), sweep: round4(d * 180 / math.Pi)}
}

// sweepAngle returns a1-a0 normalized to the arc's direction: positive
// (clockwise on screen) with the sweep flag, negative without.
func sweepAngle(a0, a1 float64, sweep bool) float64 {
	d := a1 - a0
	if sweep && d < 0 {
		d += 2 * math.Pi
	} else if !sweep && d > 0 {
		d -= 2 * math.Pi
	}
	return d
}

// ellipticalArc approximates an elliptical arc with one cubic Bézier per
// quarter turn or less.
func ellipticalArc(p0, p1 point, rx, ry, rotation float64, large, sweep bool) [][4]point {
	phi := rotation * math.Pi / 180
	cos, sin := math.Cos(phi), math.Sin(phi)
	dx, dy := (p0.x-p1.x)/2, (p0.y-p1.y)/2
	x1, y1 := cos*dx+sin*dy, -sin*dx+cos*dy
	if lambda := x1*x1/(rx*rx) + y1*y1/(ry*ry); lambda > 1 {
		s := math.Sqrt(lambda)
		rx, ry = rx*s, ry*s
	}
	num := rx*rx*ry*ry - rx*rx*y1*y1 - ry*ry*x1*x1
	den := rx*rx*y1*y1 + ry*ry*x1*x1
	k := math.Sqrt(max(0, num/den))
	if large == sweep {
		k = -k
	}
	cxp, cyp := k*rx*y1/ry, -k*ry*x1/rx
	cx := cos*cxp - sin*cyp + (p0.x+p1.x)/2
	cy := sin*cxp + cos*cyp + (p0.y+p1.y)/2
	t0 := math.Atan2((y1-cyp)/ry, (x1-cxp)/rx)
	dt := sweepAngle(t0, math.Atan2((-y1-cyp)/ry, (-x1-cxp)/rx), sweep)
	n := int(math.Ceil(math.Abs(dt)/(math.Pi/2) - 1e-9))
	seg := dt / float64(n)
	kappa := 4.0 / 3 * math.Tan(seg/4)
	at := func(ux, uy float64) point {
		return point{
			round4(cx + rx*ux*cos - ry*uy*sin),
			round4(cy + rx*ux*sin + ry*uy*cos),
		}
	}
	out := make([][4]point, n)
	start := p0
	for i := range n {
		a := t0 + float64(i)*seg
		b := a + seg
		end := p1
		if i < n-1 {
			end = at(math.Cos(b), math.Sin(b))
		}
		out[i] = [4]point{
			start,
			at(math.Cos(a)-kappa*math.Sin(a), math.Sin(a)+kappa*math.Cos(a)),
			at(math.Cos(b)+kappa*math.Sin(b), math.Sin(b)-kappa*math.Cos(b)),
			end,
		}
		start = end
	}
	return out
}

// round4 rounds a computed coordinate or angle to 1e-4, which keeps generated
// numbers short and identical on every architecture.
func round4(v float64) float64 {
	v = math.Round(v*1e4) / 1e4
	if v == 0 {
		return 0 // no -0
	}
	return v
}

// path converts SVG path data. Coordinates are rounded to the 1e-3 grid
// Lucide uses, so relative steps do not accumulate float error.
func (p *pen) path(d string) error {
	sc := scanner{s: d}
	var cmd byte
	for {
		sc.skipSpace()
		if sc.done() {
			break
		}
		if c := sc.s[sc.i]; isCommand(c) {
			cmd = c
			sc.i++
		} else if cmd == 0 {
			return fmt.Errorf("path data %q does not start with a command", d)
		}
		rel := cmd >= 'a'
		abs := func(x, y float64) (point, error) {
			if rel {
				x, y = x+p.cur.x, y+p.cur.y
			}
			return gridPoint(x, y)
		}
		switch cmd {
		case 'M', 'm':
			v, err := sc.numbers(2)
			if err != nil {
				return err
			}
			q, err := abs(v[0], v[1])
			if err != nil {
				return err
			}
			p.moveTo(q)
			// Further coordinate pairs are implicit line-tos.
			cmd = map[byte]byte{'M': 'L', 'm': 'l'}[cmd]
		case 'L', 'l':
			v, err := sc.numbers(2)
			if err != nil {
				return err
			}
			q, err := abs(v[0], v[1])
			if err != nil {
				return err
			}
			if err := p.lineTo(q); err != nil {
				return err
			}
		case 'H', 'h':
			v, err := sc.numbers(1)
			if err != nil {
				return err
			}
			x := v[0]
			if rel {
				x += p.cur.x
			}
			q, err := gridPoint(x, p.cur.y)
			if err != nil {
				return err
			}
			if err := p.lineTo(q); err != nil {
				return err
			}
		case 'V', 'v':
			v, err := sc.numbers(1)
			if err != nil {
				return err
			}
			y := v[0]
			if rel {
				y += p.cur.y
			}
			q, err := gridPoint(p.cur.x, y)
			if err != nil {
				return err
			}
			if err := p.lineTo(q); err != nil {
				return err
			}
		case 'Z', 'z':
			if err := p.close(); err != nil {
				return err
			}
			cmd = 0 // Z takes no arguments
		case 'A', 'a':
			v, err := sc.numbers(3)
			if err != nil {
				return err
			}
			large, err := sc.flag()
			if err != nil {
				return err
			}
			sweep, err := sc.flag()
			if err != nil {
				return err
			}
			e, err := sc.numbers(2)
			if err != nil {
				return err
			}
			q, err := abs(e[0], e[1])
			if err != nil {
				return err
			}
			if err := p.arcTo(v[0], v[1], v[2], large, sweep, q); err != nil {
				return err
			}
		case 'C', 'c':
			v, err := sc.numbers(6)
			if err != nil {
				return err
			}
			c1, err := abs(v[0], v[1])
			if err != nil {
				return err
			}
			c2, err := abs(v[2], v[3])
			if err != nil {
				return err
			}
			q, err := abs(v[4], v[5])
			if err != nil {
				return err
			}
			p.cubicTo(c1, c2, q)
		case 'Q', 'q':
			v, err := sc.numbers(4)
			if err != nil {
				return err
			}
			c, err := abs(v[0], v[1])
			if err != nil {
				return err
			}
			q, err := abs(v[2], v[3])
			if err != nil {
				return err
			}
			p.quadTo(c, q)
		default:
			return fmt.Errorf("unsupported path command %q", cmd)
		}
		if cmd == 0 {
			sc.skipSpace()
			if !sc.done() && !isCommand(sc.s[sc.i]) {
				return fmt.Errorf("unexpected %q after Z", sc.s[sc.i:])
			}
		}
	}
	return nil
}

func isCommand(c byte) bool { return strings.IndexByte("MmLlHhVvZzAaCcQqSsTt", c) >= 0 }

// gridPoint rounds x, y to the 1e-3 grid of Lucide's coordinates. A value
// further off than float error means the source has more precision than
// expected.
func gridPoint(x, y float64) (point, error) {
	q := point{math.Round(x*1e3) / 1e3, math.Round(y*1e3) / 1e3}
	if math.Abs(q.x-x) > 1e-9 || math.Abs(q.y-y) > 1e-9 {
		return point{}, fmt.Errorf("coordinate (%v, %v) is off the 1e-3 grid", x, y)
	}
	return q, nil
}

// scanner reads SVG path data tokens.
type scanner struct {
	s string
	i int
}

func (sc *scanner) done() bool { return sc.i >= len(sc.s) }

func (sc *scanner) skipSpace() {
	for !sc.done() && strings.IndexByte(" \t\r\n,", sc.s[sc.i]) >= 0 {
		sc.i++
	}
}

func (sc *scanner) numbers(n int) ([]float64, error) {
	v := make([]float64, n)
	for i := range v {
		sc.skipSpace()
		start := sc.i
		if !sc.done() && (sc.s[sc.i] == '+' || sc.s[sc.i] == '-') {
			sc.i++
		}
		digits, dot := 0, false
		for !sc.done() {
			c := sc.s[sc.i]
			if c >= '0' && c <= '9' {
				digits++
			} else if c == '.' && !dot {
				dot = true
			} else {
				break
			}
			sc.i++
		}
		if digits == 0 {
			return nil, fmt.Errorf("expected a number at %q", sc.s[start:])
		}
		if !sc.done() && (sc.s[sc.i] == 'e' || sc.s[sc.i] == 'E') {
			return nil, fmt.Errorf("unsupported exponent at %q", sc.s[start:])
		}
		f, err := parseNumber(sc.s[start:sc.i])
		if err != nil {
			return nil, err
		}
		v[i] = f
	}
	return v, nil
}

// flag reads an arc flag, which may be written without a separator.
func (sc *scanner) flag() (bool, error) {
	sc.skipSpace()
	if !sc.done() {
		switch sc.s[sc.i] {
		case '0':
			sc.i++
			return false, nil
		case '1':
			sc.i++
			return true, nil
		}
	}
	return false, fmt.Errorf("expected an arc flag at %q", sc.s[sc.i:])
}

// parseNumber parses a coordinate with at most three decimals.
func parseNumber(s string) (float64, error) {
	if i := strings.IndexByte(s, '.'); i >= 0 && len(s)-i-1 > 3 {
		return 0, fmt.Errorf("number %q has more than three decimals", s)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, fmt.Errorf("invalid number %q", s)
	}
	return f, nil
}
