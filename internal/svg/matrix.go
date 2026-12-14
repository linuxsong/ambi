package svg

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/paint"
)

// matrix represents a 2D affine transform [a, b, c, d, e, f]:
//
//	x' = a*x + c*y + e
//	y' = b*x + d*y + f
type matrix [6]float64

func identityMatrix() matrix {
	return matrix{1, 0, 0, 1, 0, 0}
}

func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[2]*n[1],
		m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3],
		m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4],
		m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

func (m matrix) apply(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

// uniformScale reports the uniform linear scale factor when m preserves angles
// and aspect ratio (up to reflection), or (0, false) for non-uniform/skewed or
// degenerate matrices.
func (m matrix) uniformScale() (float64, bool) {
	return m.paintTransform().IsConformal()
}

func (m matrix) paintTransform() paint.Transform {
	return paint.AffineTransform(m[0], m[2], m[1], m[3], m[4], m[5])
}

// linearRadii returns the physical X and Y half-extents of a unit circle
// transformed by m's linear part (row norms: hypot(a, c), hypot(b, d)).
func (m matrix) linearRadii() (rx, ry float64) {
	return math.Hypot(m[0], m[2]), math.Hypot(m[1], m[3])
}

// Normalize each column independently so the determinant tests direction
// even when the product of the column lengths underflows or overflows.
func (m matrix) normalizedDet() (det, sx, sy float64) {
	sx = max(math.Abs(m[0]), math.Abs(m[1]))
	sy = max(math.Abs(m[2]), math.Abs(m[3]))
	if sx == 0 || sy == 0 {
		return 0, sx, sy
	}
	det = float64((m[0]/sx)*(m[3]/sy)) - float64((m[1]/sx)*(m[2]/sy))
	if !(math.Abs(det) > 1e-15) {
		return 0, sx, sy
	}
	return det, sx, sy
}

func (m matrix) isSingular() bool {
	det, _, _ := m.normalizedDet()
	return det == 0 || !finite64(m[4]) || !finite64(m[5])
}

func (m matrix) invert() (matrix, bool) {
	det, sx, sy := m.normalizedDet()
	if det == 0 {
		return matrix{}, false
	}
	inv := matrix{
		m[3] / sy / det / sx, -m[1] / sx / det / sy,
		-m[2] / sy / det / sx, m[0] / sx / det / sy,
	}
	inv[4], inv[5] = inv.apply(-m[4], -m[5])
	for _, v := range inv {
		if !finite64(v) {
			return matrix{}, false
		}
	}
	return inv, true
}

func finite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func parseTransform(spec string) (matrix, error) {
	cur := identityMatrix()
	s := strings.TrimSpace(spec)
	for len(s) > 0 {
		openIdx := strings.IndexByte(s, '(')
		if openIdx <= 0 {
			return matrix{}, fmt.Errorf("%w: invalid transform %q", ErrInvalidSVG, spec)
		}
		fn := strings.TrimSpace(s[:openIdx])
		rest := s[openIdx+1:]
		closeIdx := strings.IndexByte(rest, ')')
		if closeIdx < 0 {
			return matrix{}, fmt.Errorf("%w: unclosed transform %q", ErrInvalidSVG, spec)
		}
		args, err := parseFloatList(rest[:closeIdx])
		if err != nil {
			return matrix{}, err
		}
		op, err := buildTransformOp(fn, args)
		if err != nil {
			return matrix{}, err
		}
		cur = cur.mul(op)
		s = strings.TrimLeft(rest[closeIdx+1:], " \t\r\n,")
	}
	return cur, nil
}

func buildTransformOp(fn string, args []float64) (matrix, error) {
	switch fn {
	case "matrix":
		if len(args) != 6 {
			return matrix{}, fmt.Errorf("%w: matrix expects 6 args", ErrInvalidSVG)
		}
		return matrix{args[0], args[1], args[2], args[3], args[4], args[5]}, nil
	case "translate":
		if len(args) != 1 && len(args) != 2 {
			return matrix{}, fmt.Errorf("%w: translate expects 1 or 2 args", ErrInvalidSVG)
		}
		ty := 0.0
		if len(args) == 2 {
			ty = args[1]
		}
		return matrix{1, 0, 0, 1, args[0], ty}, nil
	case "scale":
		if len(args) != 1 && len(args) != 2 {
			return matrix{}, fmt.Errorf("%w: scale expects 1 or 2 args", ErrInvalidSVG)
		}
		sy := args[0]
		if len(args) == 2 {
			sy = args[1]
		}
		return matrix{args[0], 0, 0, sy, 0, 0}, nil
	case "rotate":
		if len(args) != 1 && len(args) != 3 {
			return matrix{}, fmt.Errorf("%w: rotate expects 1 or 3 args", ErrInvalidSVG)
		}
		rad := args[0] * math.Pi / 180
		cosA, sinA := math.Cos(rad), math.Sin(rad)
		rot := matrix{cosA, sinA, -sinA, cosA, 0, 0}
		if len(args) == 1 {
			return rot, nil
		}
		cx, cy := args[1], args[2]
		return matrix{1, 0, 0, 1, cx, cy}.mul(rot).mul(matrix{1, 0, 0, 1, -cx, -cy}), nil
	case "skewX":
		if len(args) != 1 {
			return matrix{}, fmt.Errorf("%w: skewX expects 1 arg", ErrInvalidSVG)
		}
		t := math.Tan(args[0] * math.Pi / 180)
		if !finite64(t) {
			return matrix{}, fmt.Errorf("%w: non-finite skewX", ErrInvalidSVG)
		}
		return matrix{1, 0, t, 1, 0, 0}, nil
	case "skewY":
		if len(args) != 1 {
			return matrix{}, fmt.Errorf("%w: skewY expects 1 arg", ErrInvalidSVG)
		}
		t := math.Tan(args[0] * math.Pi / 180)
		if !finite64(t) {
			return matrix{}, fmt.Errorf("%w: non-finite skewY", ErrInvalidSVG)
		}
		return matrix{1, t, 0, 1, 0, 0}, nil
	default:
		return matrix{}, fmt.Errorf("%w: unsupported transform %q", ErrInvalidSVG, fn)
	}
}

func parseFloatList(s string) ([]float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	var out []float64
	i := 0
	for i < len(s) {
		for i < len(s) && isWSOrComma(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}
		v, next, ok := scanFloatToken(s, i)
		if !ok || !finite64(v) {
			return nil, fmt.Errorf("%w: invalid number in %q", ErrInvalidSVG, s)
		}
		out = append(out, v)
		i = next
		if i < len(s) && !isWSOrComma(s[i]) && s[i] != '-' && s[i] != '+' && s[i] != '.' {
			return nil, fmt.Errorf("%w: unexpected token in %q", ErrInvalidSVG, s)
		}
	}
	return out, nil
}

func isWSOrComma(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == ','
}

// scanFloatToken parses a SVG number starting at s[pos], handling compact SVG
// concatenations like "10-5" or ".5.2" accurately.
func scanFloatToken(s string, pos int) (float64, int, bool) {
	n := len(s)
	i := pos
	if i < n && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := false
	for i < n && s[i] >= '0' && s[i] <= '9' {
		digits = true
		i++
	}
	if i < n && s[i] == '.' {
		i++
		for i < n && s[i] >= '0' && s[i] <= '9' {
			digits = true
			i++
		}
	}
	if !digits {
		return 0, pos, false
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		expPos := i
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := false
		for i < n && s[i] >= '0' && s[i] <= '9' {
			expDigits = true
			i++
		}
		if !expDigits {
			i = expPos
		}
	}
	v, err := strconv.ParseFloat(s[pos:i], 64)
	if err != nil || !finite64(v) {
		return 0, pos, false
	}
	return v, i, true
}
