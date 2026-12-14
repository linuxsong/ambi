package ui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Color is a straight-alpha sRGB color with components in [0, 1].
type Color struct{ R, G, B, A float32 }

const hexDigits = "0123456789abcdef"

// RGB returns an opaque color from 0xRRGGBB.
func RGB(hex uint32) Color { return RGBA(hex, 1) }

// RGBA returns a color from 0xRRGGBB and an alpha in [0, 1].
func RGBA(hex uint32, alpha float32) Color {
	return Color{
		R: float32(hex>>16&0xff) / 255,
		G: float32(hex>>8&0xff) / 255,
		B: float32(hex&0xff) / 255,
		A: alpha,
	}
}

// Hex parses "#RGB", "#RRGGBB" or "#RRGGBBAA". It panics on malformed input
// because colors are written as literals; use ParseHex for untrusted input.
func Hex(s string) Color {
	c, err := ParseHex(s)
	if err != nil {
		panic(err)
	}
	return c
}

// ParseHex parses "#RGB", "#RRGGBB" or "#RRGGBBAA".
func ParseHex(s string) (Color, error) {
	h := strings.TrimPrefix(s, "#")
	if !isASCIIHex(h) {
		return Color{}, fmt.Errorf("ui: bad color %q", s)
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) != 6 && len(h) != 8 {
		return Color{}, fmt.Errorf("ui: bad color %q", s)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return Color{}, fmt.Errorf("ui: bad color %q", s)
	}
	if len(h) == 6 {
		return RGB(uint32(v)), nil
	}
	return RGBA(uint32(v>>8), float32(v&0xff)/255), nil
}

func isASCIIHex(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// HSV returns an opaque sRGB color from hue h (wrapped to [0, 360)),
// saturation s and value v (each clamped to [0, 1]).
func HSV(h, s, v float32) Color { return HSVA(h, s, v, 1) }

// HSVA returns an sRGB color from hue h (wrapped to [0, 360)), saturation s,
// value v, and alpha a (each clamped to [0, 1]).
func HSVA(h, s, v, a float32) Color {
	hd, sd, vd, ad := normalizeHue(h), clamp01f64(s), clamp01f64(v), clamp01f64(a)
	c := vd * sd
	hp := hd / 60
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	m := vd - c
	r1, g1, b1 := hueSector(hp, c, x)
	return Color{
		R: float32(r1 + m),
		G: float32(g1 + m),
		B: float32(b1 + m),
		A: float32(ad),
	}
}

// HSL returns an opaque sRGB color from hue h (wrapped to [0, 360)),
// saturation s and lightness l (each clamped to [0, 1]).
func HSL(h, s, l float32) Color { return HSLA(h, s, l, 1) }

// HSLA returns an sRGB color from hue h (wrapped to [0, 360)), saturation s,
// lightness l, and alpha a (each clamped to [0, 1]).
func HSLA(h, s, l, a float32) Color {
	hd, sd, ld, ad := normalizeHue(h), clamp01f64(s), clamp01f64(l), clamp01f64(a)
	c := (1 - math.Abs(2*ld-1)) * sd
	hp := hd / 60
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	m := ld - c/2
	r1, g1, b1 := hueSector(hp, c, x)
	return Color{
		R: float32(r1 + m),
		G: float32(g1 + m),
		B: float32(b1 + m),
		A: float32(ad),
	}
}

// HSV converts c's sRGB color channels to hue [0, 360), saturation [0, 1],
// and value [0, 1]. Achromatic colors return h = 0 and s = 0.
func (c Color) HSV() (h, s, v float32) {
	hd, maxC, _, d := rgbHueAndExtremes(c)
	var sd float64
	if maxC > 0 && d > 0 {
		sd = min(1, max(0, d/maxC))
	} else {
		hd = 0
	}
	return float32(hd), float32(sd), float32(maxC)
}

// HSL converts c's sRGB color channels to hue [0, 360), saturation [0, 1],
// and lightness [0, 1]. Achromatic colors return h = 0 and s = 0.
func (c Color) HSL() (h, s, l float32) {
	hd, maxC, minC, d := rgbHueAndExtremes(c)
	ld := (maxC + minC) / 2
	var sd float64
	if d > 0 {
		if denom := 1 - math.Abs(2*ld-1); denom > 0 {
			sd = min(1, max(0, d/denom))
		}
	} else {
		hd = 0
	}
	return float32(hd), float32(sd), float32(ld)
}

// HexString formats c's quantized 8-bit sRGB channels as lowercase "#rrggbb".
func (c Color) HexString() string {
	var buf [7]byte
	buf[0] = '#'
	writeHexByte(buf[1:3], quantize8(c.R))
	writeHexByte(buf[3:5], quantize8(c.G))
	writeHexByte(buf[5:7], quantize8(c.B))
	return string(buf[:])
}

// HexAlphaString formats c's quantized 8-bit sRGBA channels as lowercase "#rrggbbaa".
func (c Color) HexAlphaString() string {
	var buf [9]byte
	buf[0] = '#'
	writeHexByte(buf[1:3], quantize8(c.R))
	writeHexByte(buf[3:5], quantize8(c.G))
	writeHexByte(buf[5:7], quantize8(c.B))
	writeHexByte(buf[7:9], quantize8(c.A))
	return string(buf[:])
}

func normalizeHue(h float32) float64 {
	hd := float64(h)
	if math.IsNaN(hd) || math.IsInf(hd, 0) {
		return 0
	}
	m := math.Mod(hd, 360)
	if m < 0 {
		m += 360
	}
	if float32(m) >= 360 {
		return 0
	}
	return m
}

func clamp01f64(v float32) float64 {
	vd := float64(v)
	if math.IsNaN(vd) || vd <= 0 {
		return 0
	}
	if vd >= 1 {
		return 1
	}
	return vd
}

func quantize8(v float32) uint8 {
	return uint8(math.Round(clamp01f64(v) * 255))
}

func writeHexByte(dst []byte, v uint8) {
	dst[0] = hexDigits[v>>4]
	dst[1] = hexDigits[v&0x0f]
}

func hueSector(hp, c, x float64) (r1, g1, b1 float64) {
	switch int(hp) {
	case 0:
		return c, x, 0
	case 1:
		return x, c, 0
	case 2:
		return 0, c, x
	case 3:
		return 0, x, c
	case 4:
		return x, 0, c
	default:
		return c, 0, x
	}
}

func rgbHueAndExtremes(c Color) (h, maxC, minC, d float64) {
	r, g, b := clamp01f64(c.R), clamp01f64(c.G), clamp01f64(c.B)
	maxC = max(r, max(g, b))
	minC = min(r, min(g, b))
	d = maxC - minC
	if d == 0 {
		return 0, maxC, minC, 0
	}
	switch maxC {
	case r:
		h = 60 * math.Mod((g-b)/d, 6)
	case g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	if float32(h) >= 360 {
		h = 0
	}
	return h, maxC, minC, d
}

// WithAlpha returns c with alpha a.
func (c Color) WithAlpha(a float32) Color { c.A = a; return c }

// Mix linearly interpolates from c to o by t in [0, 1].
func (c Color) Mix(o Color, t float32) Color {
	return Color{c.R + (o.R-c.R)*t, c.G + (o.G-c.G)*t, c.B + (o.B-c.B)*t, c.A + (o.A-c.A)*t}
}

// Transparent is the zero color.
var Transparent = Color{}

// Opaque white and black.
var (
	White = RGB(0xffffff)
	Black = RGB(0x000000)
)
