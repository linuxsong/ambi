package core

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const hexDigits = "0123456789abcdef"

// Alpha modifier modes stored in Color.alphaMode for semantic theme colors.
const (
	alphaKeep    uint8 = 0
	alphaReplace uint8 = 1
	alphaScale   uint8 = 2
)

// Internal semantic color token IDs packed into Color.token and resolvedStyle.colorTokens (5 bits).
// Kept unexported so external code cannot depend on or mutate a public token enum.
const (
	colorTokenLiteral uint8 = iota
	colorTokenBackground
	colorTokenSurface
	colorTokenSurfaceHover
	colorTokenSurfaceActive
	colorTokenBorder
	colorTokenBorderStrong
	colorTokenText
	colorTokenTextMuted
	colorTokenAccent
	colorTokenAccentFill
	colorTokenAccentHover
	colorTokenAccentActive
	colorTokenAccentText
	colorTokenDanger
	colorTokenDangerFill
	colorTokenDangerHover
	colorTokenDangerActive
	colorTokenDangerText
	colorTokenSuccess
	colorTokenSuccessFill
	colorTokenWarning
	colorTokenWarningFill
	colorTokenFocus
	colorTokenSelection
	colorTokenSelectionInactive
	colorTokenScrim
	colorTokenKnob
)

const colorTokenCount = colorTokenKnob

// ResolvedColor is a concrete 16-byte straight-alpha sRGB color with normalized channels in [0, 1].
type ResolvedColor struct{ R, G, B, A float32 }

// Color converts r back into a literal Color with normalized channels.
func (r ResolvedColor) Color() Color {
	return Color{
		r: clamp01Finite(r.R),
		g: clamp01Finite(r.G),
		b: clamp01Finite(r.B),
		a: clamp01Finite(r.A),
	}
}

// WithAlpha returns r with normalized channels and alpha replaced by a clamped to [0, 1].
func (r ResolvedColor) WithAlpha(a float32) ResolvedColor {
	return ResolvedColor{
		R: clamp01Finite(r.R),
		G: clamp01Finite(r.G),
		B: clamp01Finite(r.B),
		A: clamp01Finite(a),
	}
}

// Mix linearly interpolates from r to other by t clamped to [0, 1].
func (r ResolvedColor) Mix(other ResolvedColor, t float32) ResolvedColor {
	k := clamp01Finite(t)
	r0, g0, b0, a0 := clamp01Finite(r.R), clamp01Finite(r.G), clamp01Finite(r.B), clamp01Finite(r.A)
	r1, g1, b1, a1 := clamp01Finite(other.R), clamp01Finite(other.G), clamp01Finite(other.B), clamp01Finite(other.A)
	return ResolvedColor{
		R: clamp01Finite(r0 + (r1-r0)*k),
		G: clamp01Finite(g0 + (g1-g0)*k),
		B: clamp01Finite(b0 + (b1-b0)*k),
		A: clamp01Finite(a0 + (a1-a0)*k),
	}
}

// HSV converts r's sRGB channels to hue [0, 360), saturation [0, 1], and value [0, 1].
// Achromatic colors return h = 0 and s = 0.
func (r ResolvedColor) HSV() (h, s, v float32) {
	hd, maxC, _, d := rgbHueAndExtremes(r)
	var sd float64
	if maxC > 0 && d > 0 {
		sd = min(1, max(0, d/maxC))
	} else {
		hd = 0
	}
	return float32(hd), float32(sd), float32(maxC)
}

// HSL converts r's sRGB channels to hue [0, 360), saturation [0, 1], and lightness [0, 1].
// Achromatic colors return h = 0 and s = 0.
func (r ResolvedColor) HSL() (h, s, l float32) {
	hd, maxC, minC, d := rgbHueAndExtremes(r)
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

// HexString formats r's quantized 8-bit sRGB channels as lowercase "#rrggbb".
func (r ResolvedColor) HexString() string {
	var buf [7]byte
	buf[0] = '#'
	writeHexByte(buf[1:3], quantize8(r.R))
	writeHexByte(buf[3:5], quantize8(r.G))
	writeHexByte(buf[5:7], quantize8(r.B))
	return string(buf[:])
}

// HexAlphaString formats r's quantized 8-bit sRGBA channels as lowercase "#rrggbbaa".
func (r ResolvedColor) HexAlphaString() string {
	var buf [9]byte
	buf[0] = '#'
	writeHexByte(buf[1:3], quantize8(r.R))
	writeHexByte(buf[3:5], quantize8(r.G))
	writeHexByte(buf[5:7], quantize8(r.B))
	writeHexByte(buf[7:9], quantize8(r.A))
	return string(buf[:])
}

// Color is a unified 20-byte pointer-free comparable color value that represents
// either a literal straight-alpha sRGB color or a semantic Theme color token
// with an optional alpha replacement or multiplier.
type Color struct {
	r, g, b, a float32
	token      uint8 // 0 = literal sRGB; 1..27 = internal semantic token ID
	alphaMode  uint8 // 0 = keep; 1 = replace (WithAlpha); 2 = scale (ScaleAlpha)
	_          uint16
}

// RGB returns an opaque literal color from 0xRRGGBB.
func RGB(hex uint32) Color { return RGBA(hex, 1) }

// RGBA returns a literal color from 0xRRGGBB and alpha clamped to [0, 1].
// RGB channels are preserved even when alpha is zero to prevent dark gradient fringes.
func RGBA(hex uint32, alpha float32) Color {
	return Color{
		r: float32((hex>>16)&0xff) / 255,
		g: float32((hex>>8)&0xff) / 255,
		b: float32(hex&0xff) / 255,
		a: clamp01Finite(alpha),
	}
}

// Hex parses "#RGB", "#RRGGBB", or "#RRGGBBAA". It panics on malformed input;
// use ParseHex for untrusted input.
func Hex(s string) Color {
	c, err := ParseHex(s)
	if err != nil {
		panic(err)
	}
	return c
}

// ParseHex parses "#RGB", "#RRGGBB", or "#RRGGBBAA".
func ParseHex(s string) (Color, error) {
	h := strings.TrimPrefix(s, "#")
	if !isASCIIHex(h) {
		return Color{}, fmt.Errorf("core: bad color %q", s)
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) != 6 && len(h) != 8 {
		return Color{}, fmt.Errorf("core: bad color %q", s)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return Color{}, fmt.Errorf("core: bad color %q", s)
	}
	if len(h) == 6 {
		return RGB(uint32(v)), nil
	}
	return RGBA(uint32(v>>8), float32(v&0xff)/255), nil
}

// HSV returns an opaque literal sRGB color from hue h (wrapped to [0, 360)),
// saturation s, and value v (each clamped to [0, 1]).
func HSV(h, s, v float32) Color { return HSVA(h, s, v, 1) }

// HSVA returns a literal sRGB color from hue h (wrapped to [0, 360)),
// saturation s, value v, and alpha a (each clamped to [0, 1]).
// RGB channels are preserved when alpha is zero.
func HSVA(h, s, v, a float32) Color {
	hd := normalizeHue(h)
	sd := float64(clamp01Finite(s))
	vd := float64(clamp01Finite(v))
	ad := clamp01Finite(a)
	chroma := vd * sd
	hp := hd / 60
	x := chroma * (1 - math.Abs(math.Mod(hp, 2)-1))
	m := vd - chroma
	r1, g1, b1 := hueSector(hp, chroma, x)
	return Color{
		r: clamp01Finite(float32(r1 + m)),
		g: clamp01Finite(float32(g1 + m)),
		b: clamp01Finite(float32(b1 + m)),
		a: ad,
	}
}

// HSL returns an opaque literal sRGB color from hue h (wrapped to [0, 360)),
// saturation s, and lightness l (each clamped to [0, 1]).
func HSL(h, s, l float32) Color { return HSLA(h, s, l, 1) }

// HSLA returns a literal sRGB color from hue h (wrapped to [0, 360)),
// saturation s, lightness l, and alpha a (each clamped to [0, 1]).
// RGB channels are preserved when alpha is zero.
func HSLA(h, s, l, a float32) Color {
	hd := normalizeHue(h)
	sd := float64(clamp01Finite(s))
	ld := float64(clamp01Finite(l))
	ad := clamp01Finite(a)
	chroma := (1 - math.Abs(2*ld-1)) * sd
	hp := hd / 60
	x := chroma * (1 - math.Abs(math.Mod(hp, 2)-1))
	m := ld - chroma/2
	r1, g1, b1 := hueSector(hp, chroma, x)
	return Color{
		r: clamp01Finite(float32(r1 + m)),
		g: clamp01Finite(float32(g1 + m)),
		b: clamp01Finite(float32(b1 + m)),
		a: ad,
	}
}

// WithAlpha returns c with alpha replaced by alpha clamped to [0, 1].
// For literal colors, RGB channels are preserved even when alpha is zero.
// For semantic colors, calling WithAlpha repeatedly replaces the previous modifier idempotently.
func (c Color) WithAlpha(alpha float32) Color {
	a := clamp01Finite(alpha)
	if c.token == colorTokenLiteral {
		return Color{
			r: clamp01Finite(c.r),
			g: clamp01Finite(c.g),
			b: clamp01Finite(c.b),
			a: a,
		}
	}
	return Color{a: a, token: c.token, alphaMode: alphaReplace}
}

// ScaleAlpha returns c with alpha multiplied by factor clamped to [0, 1].
// For literal colors, RGB channels are preserved even when the resulting alpha is zero.
// For semantic colors, scaling composes algebraically with any prior WithAlpha or ScaleAlpha modifier.
func (c Color) ScaleAlpha(factor float32) Color {
	f := clamp01Finite(factor)
	if c.token == colorTokenLiteral {
		return Color{
			r: clamp01Finite(c.r),
			g: clamp01Finite(c.g),
			b: clamp01Finite(c.b),
			a: clamp01Finite(clamp01Finite(c.a) * f),
		}
	}
	switch c.alphaMode {
	case alphaReplace:
		return Color{a: clamp01Finite(clamp01Finite(c.a) * f), token: c.token, alphaMode: alphaReplace}
	case alphaScale:
		return Color{a: clamp01Finite(clamp01Finite(c.a) * f), token: c.token, alphaMode: alphaScale}
	default:
		return Color{a: f, token: c.token, alphaMode: alphaScale}
	}
}

// IsSemantic reports whether c references a semantic Theme color token.
func (c Color) IsSemantic() bool {
	return c.token != colorTokenLiteral
}

// Resolve materializes c against th without heap allocations.
// If th is nil, semantic tokens fall back to the built-in LightTheme baseline.
// Self-referential or cyclic semantic theme entries break safely using a bitmask
// and fall back to the built-in LightTheme literal value for that token.
func (c Color) Resolve(th *Theme) ResolvedColor {
	if c.token == colorTokenLiteral {
		return literalResolved(c)
	}
	base := resolveTokenColor(th, c.token, 0)
	return applyAlphaMode(base, c.alphaMode, c.a)
}

func literalResolved(c Color) ResolvedColor {
	return ResolvedColor{
		R: clamp01Finite(c.r),
		G: clamp01Finite(c.g),
		B: clamp01Finite(c.b),
		A: clamp01Finite(c.a),
	}
}

func applyAlphaMode(base ResolvedColor, mode uint8, param float32) ResolvedColor {
	switch mode {
	case alphaReplace:
		base.A = clamp01Finite(param)
	case alphaScale:
		base.A = clamp01Finite(base.A * clamp01Finite(param))
	default:
	}
	return base
}

func sanitizeColor(c Color) Color {
	if c.token == colorTokenLiteral {
		return Color{
			r: clamp01Finite(c.r),
			g: clamp01Finite(c.g),
			b: clamp01Finite(c.b),
			a: clamp01Finite(c.a),
		}
	}
	switch c.alphaMode {
	case alphaReplace, alphaScale:
		return Color{a: clamp01Finite(c.a), token: c.token, alphaMode: c.alphaMode}
	default:
		return Color{token: c.token}
	}
}

func resolveTokenColor(th *Theme, tok uint8, visited uint32) ResolvedColor {
	if tok == colorTokenLiteral || tok > colorTokenCount {
		return ResolvedColor{}
	}
	if th == nil {
		return fallbackLiteralToken(tok)
	}
	bit := uint32(1) << tok
	if visited&bit != 0 {
		return fallbackLiteralToken(tok)
	}
	slot := tokenColorFromTheme(th, tok)
	if tok == colorTokenSelectionInactive && slot == (Color{}) {
		slot = th.Selection
	}
	if slot.token == colorTokenLiteral {
		return literalResolved(slot)
	}
	inner := resolveTokenColor(th, slot.token, visited|bit)
	return applyAlphaMode(inner, slot.alphaMode, slot.a)
}

func fallbackLiteralToken(tok uint8) ResolvedColor {
	return literalResolved(tokenColorFromTheme(&lightThemeBase, tok))
}

func tokenColorFromTheme(th *Theme, tok uint8) Color {
	switch tok {
	case colorTokenBackground:
		return th.Background
	case colorTokenSurface:
		return th.Surface
	case colorTokenSurfaceHover:
		return th.SurfaceHover
	case colorTokenSurfaceActive:
		return th.SurfaceActive
	case colorTokenBorder:
		return th.Border
	case colorTokenBorderStrong:
		return th.BorderStrong
	case colorTokenText:
		return th.Text
	case colorTokenTextMuted:
		return th.TextMuted
	case colorTokenAccent:
		return th.Accent
	case colorTokenAccentFill:
		return th.AccentFill
	case colorTokenAccentHover:
		return th.AccentHover
	case colorTokenAccentActive:
		return th.AccentActive
	case colorTokenAccentText:
		return th.AccentText
	case colorTokenDanger:
		return th.Danger
	case colorTokenDangerFill:
		return th.DangerFill
	case colorTokenDangerHover:
		return th.DangerHover
	case colorTokenDangerActive:
		return th.DangerActive
	case colorTokenDangerText:
		return th.DangerText
	case colorTokenSuccess:
		return th.Success
	case colorTokenSuccessFill:
		return th.SuccessFill
	case colorTokenWarning:
		return th.Warning
	case colorTokenWarningFill:
		return th.WarningFill
	case colorTokenFocus:
		return th.Focus
	case colorTokenSelection:
		return th.Selection
	case colorTokenSelectionInactive:
		return th.SelectionInactive
	case colorTokenScrim:
		return th.Scrim
	case colorTokenKnob:
		return th.Knob
	default:
		return Color{}
	}
}

func semanticColor(tok uint8) Color {
	return Color{token: tok}
}

// Common literal color constants.
var (
	Transparent = Color{}
	White       = RGB(0xffffff)
	Black       = RGB(0x000000)
)

// Semantic theme colors resolved dynamically against the active Theme.
var (
	ColorBackground        = semanticColor(colorTokenBackground)
	ColorSurface           = semanticColor(colorTokenSurface)
	ColorSurfaceHover      = semanticColor(colorTokenSurfaceHover)
	ColorSurfaceActive     = semanticColor(colorTokenSurfaceActive)
	ColorBorder            = semanticColor(colorTokenBorder)
	ColorBorderStrong      = semanticColor(colorTokenBorderStrong)
	ColorText              = semanticColor(colorTokenText)
	ColorTextMuted         = semanticColor(colorTokenTextMuted)
	ColorAccent            = semanticColor(colorTokenAccent)
	ColorAccentFill        = semanticColor(colorTokenAccentFill)
	ColorAccentHover       = semanticColor(colorTokenAccentHover)
	ColorAccentActive      = semanticColor(colorTokenAccentActive)
	ColorAccentText        = semanticColor(colorTokenAccentText)
	ColorDanger            = semanticColor(colorTokenDanger)
	ColorDangerFill        = semanticColor(colorTokenDangerFill)
	ColorDangerHover       = semanticColor(colorTokenDangerHover)
	ColorDangerActive      = semanticColor(colorTokenDangerActive)
	ColorDangerText        = semanticColor(colorTokenDangerText)
	ColorSuccess           = semanticColor(colorTokenSuccess)
	ColorSuccessFill       = semanticColor(colorTokenSuccessFill)
	ColorWarning           = semanticColor(colorTokenWarning)
	ColorWarningFill       = semanticColor(colorTokenWarningFill)
	ColorFocus             = semanticColor(colorTokenFocus)
	ColorSelection         = semanticColor(colorTokenSelection)
	ColorSelectionInactive = semanticColor(colorTokenSelectionInactive)
	ColorScrim             = semanticColor(colorTokenScrim)
	ColorKnob              = semanticColor(colorTokenKnob)
)

func clamp01Finite(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func isASCIIHex(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func normalizeHue(h float32) float64 {
	if !isFinite(h) || h == 0 {
		return 0
	}
	m := math.Mod(float64(h), 360)
	if m < 0 {
		m += 360
	}
	if float32(m) >= 360 || m == 0 {
		return 0
	}
	return m
}

func quantize8(v float32) uint8 {
	return uint8(math.Round(float64(clamp01Finite(v)) * 255))
}

func writeHexByte(dst []byte, v uint8) {
	dst[0] = hexDigits[v>>4]
	dst[1] = hexDigits[v&0x0f]
}

func hueSector(hp, chroma, x float64) (r1, g1, b1 float64) {
	switch int(hp) {
	case 0:
		return chroma, x, 0
	case 1:
		return x, chroma, 0
	case 2:
		return 0, chroma, x
	case 3:
		return 0, x, chroma
	case 4:
		return x, 0, chroma
	default:
		return chroma, 0, x
	}
}

func rgbHueAndExtremes(c ResolvedColor) (h, maxC, minC, d float64) {
	r, g, b := float64(clamp01Finite(c.R)), float64(clamp01Finite(c.G)), float64(clamp01Finite(c.B))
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

// blendColorOver composites straight-alpha foreground fg over background bg.
func blendColorOver(fg, bg ResolvedColor) ResolvedColor {
	if fg.A >= 1 {
		return ResolvedColor{R: clamp01Finite(fg.R), G: clamp01Finite(fg.G), B: clamp01Finite(fg.B), A: 1}
	}
	if fg.A <= 0 {
		return bg
	}
	a := float64(clamp01Finite(fg.A))
	ba := float64(clamp01Finite(bg.A))
	outA := a + ba*(1-a)
	if outA <= 0 {
		return ResolvedColor{}
	}
	return ResolvedColor{
		R: clamp01Finite(float32((float64(clamp01Finite(fg.R))*a + float64(clamp01Finite(bg.R))*ba*(1-a)) / outA)),
		G: clamp01Finite(float32((float64(clamp01Finite(fg.G))*a + float64(clamp01Finite(bg.G))*ba*(1-a)) / outA)),
		B: clamp01Finite(float32((float64(clamp01Finite(fg.B))*a + float64(clamp01Finite(bg.B))*ba*(1-a)) / outA)),
		A: clamp01Finite(float32(outA)),
	}
}

func srgbChannelLuminance(v float32) float64 {
	x := float64(clamp01Finite(v))
	if x <= 0.04045 {
		return x / 12.92
	}
	return math.Pow((x+0.055)/1.055, 2.4)
}

func relativeLuminance(c ResolvedColor) float64 {
	return 0.2126*srgbChannelLuminance(c.R) +
		0.7152*srgbChannelLuminance(c.G) +
		0.0722*srgbChannelLuminance(c.B)
}

func firstNonTransparent(colors ...Color) Color {
	for _, c := range colors {
		if c.token != colorTokenLiteral || c.a != 0 {
			return c
		}
	}
	return Color{}
}
