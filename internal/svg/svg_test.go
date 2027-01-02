package svg

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestParseAndRasterizePrimitives(t *testing.T) {
	svgSrc := `<?xml version="1.0" encoding="utf-8"?>
<!-- decorative comment -->
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24px" height="24px">
  <title>Ignored title</title>
  <desc>Ignored description</desc>
  <defs><linearGradient id="g"><stop offset="0" stop-color="red"/></linearGradient></defs>
  <script>alert(1)</script>
  <foreignObject width="10" height="10"><div>ignored</div></foreignObject>
  <g stroke="currentColor" stroke-width="2" fill="none">
    <rect x="2" y="2" width="20" height="20" rx="3" ry="3"/>
    <circle cx="12" cy="12" r="4" fill="black"/>
    <ellipse cx="12" cy="12" rx="8" ry="2" stroke="rebeccapurple"/>
    <line x1="2" y1="12" x2="22" y2="12"/>
    <polyline points="4 6 8 10 12 6"/>
    <polygon points="14,16 18,20 20,16" fill="rgb(255, 0, 0)"/>
  </g>
</svg>`

	v, err := Parse([]byte(svgSrc))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !v.UsesCurrentColor {
		t.Fatal("UsesCurrentColor = false, want true")
	}
	if nw, nh := v.NaturalSize(); nw != 24 || nh != 24 {
		t.Fatalf("NaturalSize = (%v,%v), want (24,24)", nw, nh)
	}
	if v.IsEmpty() {
		t.Fatal("IsEmpty = true, want false")
	}

	mask := v.RasterizeTemplate(48, 48, false)
	if mask == nil || mask.Rect != image.Rect(0, 0, 48, 48) {
		t.Fatalf("unexpected mask: %v", mask)
	}
	// Center circle filled opaque at (24,24).
	if got := mask.AlphaAt(24, 24).A; got != 255 {
		t.Fatalf("center alpha = %d, want 255", got)
	}
	// Corner outside rounded rect should stay 0.
	if got := mask.AlphaAt(0, 0).A; got != 0 {
		t.Fatalf("corner alpha = %d, want 0", got)
	}
}

func TestRectZeroAndOmittedRadii(t *testing.T) {
	for _, tc := range []struct {
		attrs  string
		corner uint8
	}{
		{`rx="0" ry="10"`, 255},
		{`rx="10" ry="0"`, 255},
		{`rx="10"`, 0},
		{`ry="10"`, 0},
		{"", 255},
	} {
		src := `<svg viewBox="0 0 20 20"><rect width="20" height="20" ` + tc.attrs + `/></svg>`
		v, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		m := v.RasterizeTemplate(20, 20, false)
		if got := m.AlphaAt(0, 0).A; got != tc.corner || m.AlphaAt(10, 10).A != 255 {
			t.Errorf("rect %s: corner=%d, want %d with opaque center", tc.attrs, got, tc.corner)
		}
	}
}

func TestPathCommandsAndCompactArcFlags(t *testing.T) {
	// Exercises M/m, L/l, H/h, V/v, C/c, S/s, Q/q, T/t, A/a (with compact 01 flags), Z/z, and zero-length dot.
	src := `<svg viewBox="0 0 32 32">
  <path d="M4,4 L10,4 H14 V10 l-2,2 h-2 v-2 C12,14 16,14 18,10 S24,6 26,10 Z" fill="black"/>
  <path d="M4,20 Q10,14 16,20 T28,20" fill="none" stroke="black" stroke-width="2"/>
  <path d="M16 12a6 6 0 0112 0" fill="none" stroke="black" stroke-width="2"/>
  <path d="M6 26z" stroke="black" stroke-width="4" stroke-linecap="round"/>
  <path d="M26 26A4 4 0 1022 30" fill="none" stroke="black" stroke-width="2"/>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(64, 64, false)
	// Round-cap zero-length dot at (6,26) scaled 2x -> (12,52).
	if got := m.AlphaAt(12, 52).A; got != 255 {
		t.Fatalf("zero-length round cap dot center alpha = %d, want 255", got)
	}
	// Path interior at SVG (12, 6) -> scaled 2x -> pixel (24, 12).
	if got := m.AlphaAt(24, 12).A; got == 0 {
		t.Fatalf("expected non-zero coverage inside path at (24,12), got %d", got)
	}
}

func TestTransformsAspectRatioAndMirroring(t *testing.T) {
	// Asymmetric shape shifted left: rect x=0..6 translated +2 => SVG x=2..8, y=8..16.
	// In 48x24 with xMinYMid meet (24x24 viewBox), LTR sits at px [2,8] (x=5),
	// RTL mirrors around centerline x=24 -> px [40,46] (x=43).
	src := `<svg viewBox="0 0 24 24" preserveAspectRatio="xMinYMid meet">
  <g transform="translate(2, 2) rotate(0) skewX(0) skewY(0)">
    <rect x="0" y="6" width="6" height="8" fill="black"/>
  </g>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	ltr := v.RasterizeTemplate(48, 24, false)
	rtl := v.RasterizeTemplate(48, 24, true)
	if ltr.AlphaAt(5, 12).A != 255 || ltr.AlphaAt(43, 12).A != 0 {
		t.Fatalf("unexpected LTR alignment: left=%d right=%d", ltr.AlphaAt(5, 12).A, ltr.AlphaAt(43, 12).A)
	}
	if rtl.AlphaAt(43, 12).A != 255 || rtl.AlphaAt(5, 12).A != 0 {
		t.Fatalf("unexpected RTL mirroring: right=%d left=%d", rtl.AlphaAt(43, 12).A, rtl.AlphaAt(5, 12).A)
	}

	// Non-uniform transform + matrix + skew.
	skewSrc := `<svg viewBox="0 0 24 24">
  <rect x="4" y="4" width="10" height="4" stroke="black" stroke-width="2" fill="none"
        transform="matrix(1 0 0 1 2 2) scale(1.5, 0.5) rotate(15, 5, 2) skewX(10) skewY(5)"/>
</svg>`
	vSkew, err := Parse([]byte(skewSrc))
	if err != nil {
		t.Fatalf("Parse skewed failed: %v", err)
	}
	sm := vSkew.RasterizeTemplate(48, 48, false)
	hasInk := false
	for _, px := range sm.Pix {
		if px > 0 {
			hasInk = true
			break
		}
	}
	if !hasInk {
		t.Fatal("non-uniform skewed rect produced no pixels")
	}
}

func TestFillRulesOpacityIsolationAndOverlapUnion(t *testing.T) {
	// Nested opposite winding or same winding under evenodd cuts out inner hole.
	eoSrc := `<svg viewBox="0 0 24 24">
  <path fill="black" fill-rule="evenodd" d="M2,2 H22 V22 H2 Z M8,8 H16 V16 H8 Z"/>
</svg>`
	vEO, err := Parse([]byte(eoSrc))
	if err != nil {
		t.Fatalf("Parse evenodd failed: %v", err)
	}
	mEO := vEO.RasterizeTemplate(24, 24, false)
	if mEO.AlphaAt(4, 4).A != 255 || mEO.AlphaAt(12, 12).A != 0 {
		t.Fatalf("evenodd outer=%d inner=%d, want 255/0", mEO.AlphaAt(4, 4).A, mEO.AlphaAt(12, 12).A)
	}

	// Crossing strokes inside an opacity="0.5" group must NOT double-darken at intersection.
	grpSrc := `<svg viewBox="0 0 24 24">
  <g opacity="0.5" stroke="black" stroke-width="4" fill="none">
    <line x1="4" y1="12" x2="20" y2="12"/>
    <line x1="12" y1="4" x2="12" y2="20"/>
  </g>
</svg>`
	vGrp, err := Parse([]byte(grpSrc))
	if err != nil {
		t.Fatalf("Parse opacity group failed: %v", err)
	}
	mGrp := vGrp.RasterizeTemplate(24, 24, false)
	arm := mGrp.AlphaAt(6, 12).A
	center := mGrp.AlphaAt(12, 12).A
	if arm < 120 || arm > 136 || center != arm {
		t.Fatalf("isolated opacity group arm=%d center=%d, want equal ~128", arm, center)
	}
}

func TestColorsStyleInheritanceDisplayAndVisibility(t *testing.T) {
	// Verify every named color parses cleanly.
	for name := range cssNamedColors {
		if spec, err := parsePaint(name); err != nil || spec.kind != paintColor {
			t.Fatalf("named color %q failed: %v", name, err)
		}
	}

	src := `<svg viewBox="0 0 20 20">
  <g style="fill: #0f0a; stroke: none; display: inline" visibility="hidden">
    <rect x="0" y="0" width="10" height="10" visibility="visible" fill="rgba(100%, 0%, 0%, 1)"/>
    <rect x="10" y="0" width="10" height="10" fill="black"/>
  </g>
  <g display="none"><rect x="0" y="10" width="20" height="10" fill="black"/></g>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(20, 20, false)
	if m.AlphaAt(5, 5).A != 255 {
		t.Fatalf("visibility=visible child alpha = %d, want 255", m.AlphaAt(5, 5).A)
	}
	if m.AlphaAt(15, 5).A != 0 || m.AlphaAt(5, 15).A != 0 {
		t.Fatalf("hidden/display=none pixels leaked: vis=%d disp=%d", m.AlphaAt(15, 5).A, m.AlphaAt(5, 15).A)
	}
}

func TestRegionMatchesFullRasterization(t *testing.T) {
	src := `<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="black"/></svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	full := v.RasterizeTemplate(128, 128, false)
	tileRect := image.Rect(32, 32, 96, 96)
	tile := v.RasterizeTemplateRegion(128, 128, false, tileRect)
	for y := range 64 {
		for x := range 64 {
			if got, want := tile.AlphaAt(x, y).A, full.AlphaAt(32+x, 32+y).A; got != want {
				t.Fatalf("region pixel (%d,%d) = %d, want %d", x, y, got, want)
			}
		}
	}
}

func TestLimitBoundariesCapAndCapPlusOne(t *testing.T) {
	// 1. Byte size limit: exactly DefaultMaxBytes passes; DefaultMaxBytes+1 returns ErrTooLarge.
	prefix := []byte(`<svg viewBox="0 0 24 24"><path d="M0 0 L24 24"/><!--`)
	suffix := []byte(`--></svg>`)
	padLen := DefaultMaxBytes - len(prefix) - len(suffix)
	exactBytes := append(append(append([]byte(nil), prefix...), bytes.Repeat([]byte{'a'}, padLen)...), suffix...)
	if len(exactBytes) != DefaultMaxBytes {
		t.Fatalf("test construction error: len=%d", len(exactBytes))
	}
	if _, err := Parse(exactBytes); err != nil {
		t.Fatalf("exactly DefaultMaxBytes failed: %v", err)
	}
	overBytes := append(append(append([]byte(nil), prefix...), bytes.Repeat([]byte{'a'}, padLen+1)...), suffix...)
	if _, err := Parse(overBytes); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("DefaultMaxBytes+1 err = %v, want ErrTooLarge", err)
	}

	// 2. Element count limit: DefaultMaxElements passes (1 root + 4095 empty <g>); +1 fails.
	buildElems := func(total int) []byte {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 24 24">`)
		for range total - 1 {
			b.WriteString(`<g/>`)
		}
		b.WriteString(`</svg>`)
		return []byte(b.String())
	}
	if _, err := Parse(buildElems(DefaultMaxElements)); err != nil {
		t.Fatalf("exactly DefaultMaxElements failed: %v", err)
	}
	if _, err := Parse(buildElems(DefaultMaxElements + 1)); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("DefaultMaxElements+1 err = %v, want ErrElementLimit", err)
	}

	// 3. Nesting depth limit: DefaultMaxDepth (32: 1 <svg> + 31 nested <g>) passes; 33 fails.
	buildDepth := func(depth int) []byte {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 24 24">`)
		for range depth - 1 {
			b.WriteString(`<g>`)
		}
		for range depth - 1 {
			b.WriteString(`</g>`)
		}
		b.WriteString(`</svg>`)
		return []byte(b.String())
	}
	if _, err := Parse(buildDepth(DefaultMaxDepth)); err != nil {
		t.Fatalf("exactly DefaultMaxDepth failed: %v", err)
	}
	if _, err := Parse(buildDepth(DefaultMaxDepth + 1)); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("DefaultMaxDepth+1 err = %v, want ErrDepthLimit", err)
	}

	// 4. Path command limit: DefaultMaxPathCommands (1 M + 8191 L = 8192) passes; +1 fails.
	buildPath := func(cmds int) []byte {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 24 24"><path d="M0 0`)
		for i := 1; i < cmds; i++ {
			b.WriteString(fmt.Sprintf(" L%d %d", i%24, (i+1)%24))
		}
		b.WriteString(`"/></svg>`)
		return []byte(b.String())
	}
	if _, err := Parse(buildPath(DefaultMaxPathCommands)); err != nil {
		t.Fatalf("exactly DefaultMaxPathCommands failed: %v", err)
	}
	if _, err := Parse(buildPath(DefaultMaxPathCommands + 1)); !errors.Is(err, ErrPathLimit) {
		t.Fatalf("DefaultMaxPathCommands+1 err = %v, want ErrPathLimit", err)
	}
}

func TestMaliciousAndInvalidInputsRejected(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want error
	}{
		{"xxe_entity", `<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg>&xxe;</svg>`, ErrUnsafeXML},
		{"doctype", `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg/>`, ErrUnsafeXML},
		{"not_svg_root", `<html><body>hi</body></html>`, ErrInvalidSVG},
		{"nan_viewbox", `<svg viewBox="0 0 NaN 24"><rect width="10" height="10"/></svg>`, ErrInvalidSVG},
		{"inf_coord", `<svg viewBox="0 0 24 24"><path d="M0 0 L1e999 0"/></svg>`, ErrInvalidSVG},
		{"skew90", `<svg viewBox="0 0 24 24"><rect width="10" height="10" transform="skewX(90)"/></svg>`, nil}, // tan(90deg) is large finite ~1.63e16
		{"bad_arc_flag", `<svg viewBox="0 0 24 24"><path d="M0 0 A5 5 0 20 10 10"/></svg>`, ErrInvalidSVG},
		{"empty", `   `, ErrInvalidSVG},
		{"bad_xml", `<svg><path`, ErrInvalidSVG},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := Parse([]byte(tc.src))
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				return
			}
			if err == nil && v != nil {
				_ = v.RasterizeTemplate(24, 24, false)
			}
		})
	}

	// Oversized raster dimensions safely return nil rather than panicking.
	v, err := Parse([]byte(`<svg viewBox="0 0 24 24"><rect x="0" y="0" width="24" height="24"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if m := v.RasterizeTemplate(paint.MaxSize+1, 24, false); m != nil {
		t.Fatalf("oversized RasterizeTemplate returned non-nil")
	}
	if m := v.RasterizeTemplate(0, 24, false); m != nil {
		t.Fatalf("zero-width RasterizeTemplate returned non-nil")
	}
}

func TestDefsUseForwardBackwardAndSymbol(t *testing.T) {
	// Exercises forward & backward #id lookup, <defs>, non-defs node reuse,
	// href & xlink:href (with and without xmlns:xlink), <symbol viewBox>,
	// nested <use> transforms, opacity isolation, and inherited currentColor.
	src := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 64 64">
  <g stroke="currentColor" stroke-width="2" fill="none">
    <use href="#cross" x="4" y="4"/>
  </g>
  <use xlink:href="#sym" x="32" y="0" width="32" height="32" fill="black"/>
  <use href="#raw-box" x="20" y="32" fill="red"/>
  <use href="#dup-pair" x="0" y="32" opacity="0.5"/>
  <rect id="raw-box" x="0" y="0" width="8" height="8" fill="blue"/>
  <defs>
    <g id="cross">
      <line x1="0" y1="6" x2="12" y2="6"/>
      <line x1="6" y1="0" x2="6" y2="12"/>
    </g>
    <symbol id="sym" viewBox="0 0 10 10">
      <rect x="2" y="2" width="6" height="6"/>
    </symbol>
    <g id="dup-pair">
      <line x1="2" y1="8" x2="14" y2="8" stroke="black" stroke-width="4"/>
      <line x1="8" y1="2" x2="8" y2="14" stroke="black" stroke-width="4"/>
    </g>
  </defs>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !v.UsesCurrentColor {
		t.Fatal("UsesCurrentColor = false, want true via <use> inheriting currentColor")
	}
	m := v.RasterizeTemplate(64, 64, false)
	if m == nil {
		t.Fatal("RasterizeTemplate returned nil")
	}

	// Forward <use href="#cross" x="4" y="4"/> -> center at (10, 10).
	if got := m.AlphaAt(10, 10).A; got != 255 {
		t.Fatalf("forward <use> cross center alpha = %d, want 255", got)
	}
	// <use xlink:href="#sym" x="32" y="0" width="32" height="32"/>:
	// rect [2..8] in 10x10 viewBox mapped to 32x32 at x=32 -> [38.4..57.6, 6.4..25.6].
	if got := m.AlphaAt(48, 16).A; got != 255 {
		t.Fatalf("symbol center alpha = %d, want 255", got)
	}
	if got := m.AlphaAt(34, 2).A; got != 0 {
		t.Fatalf("symbol outer margin alpha = %d, want 0", got)
	}
	// Non-defs #raw-box renders both at original (4, 4) and via <use x="20" y="32"> at (24, 36).
	if got := m.AlphaAt(4, 4).A; got != 255 {
		t.Fatalf("original #raw-box alpha = %d, want 255", got)
	}
	if got := m.AlphaAt(24, 36).A; got != 255 {
		t.Fatalf("reused #raw-box alpha = %d, want 255", got)
	}
	// Opacity-isolated <use opacity="0.5" href="#dup-pair" x="0" y="32">:
	// arm (4, 40) and crossing center (8, 40) must NOT double-darken.
	arm := m.AlphaAt(4, 40).A
	center := m.AlphaAt(8, 40).A
	if arm < 120 || arm > 136 || center != arm {
		t.Fatalf("isolated <use> opacity arm=%d center=%d, want equal ~128", arm, center)
	}

	// Verify un-namespaced xlink:href fallback, symbol zero size & nested transform.
	src2 := `<svg viewBox="0 0 24 24">
  <defs>
    <symbol id="s1" viewBox="0 0 10 10"><rect x="0" y="0" width="10" height="10" fill="black"/></symbol>
    <g id="g1" transform="translate(2, 0)"><rect x="0" y="0" width="4" height="4" fill="black"/></g>
  </defs>
  <use xlink:href="#s1" width="0" height="10"/>
  <use href="#missing"/>
  <g transform="scale(2)"><use xlink:href="#g1" x="3" y="4"/></g>
</svg>`
	v2, err := Parse([]byte(src2))
	if err != nil {
		t.Fatalf("Parse src2 failed: %v", err)
	}
	m2 := v2.RasterizeTemplate(24, 24, false)
	// scale(2) * translate(3, 4) * translate(2, 0) -> rect at [10..18, 8..16].
	if got := m2.AlphaAt(14, 12).A; got != 255 {
		t.Fatalf("nested <use> transform center = %d, want 255", got)
	}
	if got := m2.AlphaAt(2, 2).A; got != 0 {
		t.Fatalf("zero-width symbol leaked pixel: %d", got)
	}
}

func TestUseNestedSVGViewport(t *testing.T) {
	src := `<svg viewBox="0 0 100 40">
  <defs>
    <svg id="s" x="2" y="1" width="8" height="6" viewBox="0 0 4 4" preserveAspectRatio="none">
      <rect width="4" height="4"/>
    </svg>
    <clipPath id="c"><use href="#s" x="70" width="20" height="12"/></clipPath>
    <rect id="r" width="8" height="6"/>
  </defs>
  <use href="#s" x="1" width="20%" height="50%"/>
  <use href="#s" x="30" width="12" height="auto"/>
  <use href="#s" x="45" height="12"/>
  <use href="#s" x="60" width="0"/>
  <use href="#s" x="45" y="20" width="-1"/>
  <use href="#r" x="60" y="20" width="0" height="0"/>
  <rect width="100" height="40" clip-path="url(#c)"/>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	m := v.RasterizeTemplate(100, 40, false)
	for _, tc := range []struct {
		x, y int
		want uint8
	}{
		{2, 4, 0}, {22, 20, 255}, {23, 20, 0}, {22, 21, 0}, // Both overrides and target x/y.
		{43, 6, 255}, {43, 7, 0}, {54, 12, 255}, {55, 12, 0}, // Per-axis fallback.
		{63, 3, 0}, {63, 23, 255}, // Zero width only suppresses viewport targets.
		{54, 26, 255}, {55, 26, 0}, // Ignore a negative override.
		{91, 12, 255}, {92, 12, 0}, // Same sizing in clipping geometry.
	} {
		if got := m.AlphaAt(tc.x, tc.y).A; got != tc.want {
			t.Errorf("alpha at (%d,%d) = %d, want %d", tc.x, tc.y, got, tc.want)
		}
	}
}

func TestUseSecurityCyclesBombsAndLimits(t *testing.T) {
	// 1. External URIs rejected with ErrUnsafeXML.
	externalCases := []struct {
		name string
		src  string
	}{
		{"use_https", `<svg viewBox="0 0 24 24"><use href="https://example.com/icon.svg#x"/></svg>`},
		{"use_http", `<svg viewBox="0 0 24 24"><use href="http://example.com/icon.svg#x"/></svg>`},
		{"use_file", `<svg viewBox="0 0 24 24"><use xlink:href="file:///etc/passwd"/></svg>`},
		{"use_data", `<svg viewBox="0 0 24 24"><use href="data:image/svg+xml;base64,PHN2Zy8+"/></svg>`},
		{"use_rel", `<svg viewBox="0 0 24 24"><use href="other.svg#icon"/></svg>`},
		{"clip_https", `<svg viewBox="0 0 24 24"><rect width="10" height="10" clip-path="url(https://evil.com/#c)"/></svg>`},
		{"fill_file", `<svg viewBox="0 0 24 24"><rect width="10" height="10" fill="url(file:///a.svg#g)"/></svg>`},
	}
	for _, tc := range externalCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.src)); !errors.Is(err, ErrUnsafeXML) {
				t.Fatalf("err = %v, want ErrUnsafeXML", err)
			}
		})
	}

	// 2. Cyclic references rejected with ErrInvalidSVG.
	cycleCases := []struct {
		name string
		src  string
	}{
		{"self_use", `<svg viewBox="0 0 24 24"><defs><g id="a"><use href="#a"/></g></defs><use href="#a"/></svg>`},
		{"mutual_use", `<svg viewBox="0 0 24 24"><defs><g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g></defs><use href="#a"/></svg>`},
		{"root_self", `<svg id="r" viewBox="0 0 24 24"><use href="#r"/></svg>`},
		{"clip_self", `<svg viewBox="0 0 24 24"><defs><clipPath id="c"><rect width="10" height="10"/><use href="#g"/></clipPath><g id="g" clip-path="url(#c)"><rect width="10" height="10"/></g></defs><rect width="10" height="10" clip-path="url(#c)"/></svg>`},
		{"clip_parent_cycle", `<svg viewBox="0 0 24 24"><defs><clipPath id="c1" clip-path="url(#c2)"><rect width="10" height="10"/></clipPath><clipPath id="c2" clip-path="url(#c1)"><rect width="10" height="10"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c1)"/></svg>`},
	}
	for _, tc := range cycleCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.src)); !errors.Is(err, ErrInvalidSVG) {
				t.Fatalf("err = %v, want ErrInvalidSVG", err)
			}
		})
	}

	// 3. Exponential "Ten Billion Laughs" <use> bomb blocked by MaxElements.
	var bomb strings.Builder
	bomb.WriteString(`<svg viewBox="0 0 24 24"><defs><g id="g0"><rect width="1" height="1"/></g>`)
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&bomb, `<g id="g%d"><use href="#g%d"/><use href="#g%d"/></g>`, i, i-1, i-1)
	}
	bomb.WriteString(`</defs><use href="#g14"/></svg>`)
	if _, err := Parse([]byte(bomb.String())); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("<use> bomb err = %v, want ErrElementLimit", err)
	}

	// 4. Exact cap vs cap+1 during <use> expansion for MaxElements, MaxDepth, MaxPathCommands.
	// Raw XML: <svg>(1) + <defs>(1) + <g id="u">(1) + <rect/>(1) + <use/>(1) = 5 elements.
	// Expanding <use href="#u"/> adds 2 elements (<g> and <rect>) -> total 7.
	useElemDoc := []byte(`<svg viewBox="0 0 24 24"><defs><g id="u"><rect width="4" height="4"/></g></defs><use href="#u"/></svg>`)
	if _, err := ParseWithOptions(useElemDoc, Options{MaxElements: 7}); err != nil {
		t.Fatalf("exact expanded MaxElements=7 failed: %v", err)
	}
	if _, err := ParseWithOptions(useElemDoc, Options{MaxElements: 6}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("expanded MaxElements=6 err = %v, want ErrElementLimit", err)
	}

	// Depth via <use>: <svg>(1) -> <use>(2) -> <g id="u">(3) -> <rect>(4).
	if _, err := ParseWithOptions(useElemDoc, Options{MaxDepth: 4}); err != nil {
		t.Fatalf("exact expanded MaxDepth=4 failed: %v", err)
	}
	if _, err := ParseWithOptions(useElemDoc, Options{MaxDepth: 3}); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("expanded MaxDepth=3 err = %v, want ErrDepthLimit", err)
	}

	// Cumulative path commands across <use> instances: path has 3 cmds (M, L, Z), used 2 times = 6 cmds.
	usePathDoc := []byte(`<svg viewBox="0 0 24 24"><defs><path id="p" d="M0 0 L10 10 Z"/></defs><use href="#p"/><use href="#p" x="5"/></svg>`)
	if _, err := ParseWithOptions(usePathDoc, Options{MaxPathCommands: 6}); err != nil {
		t.Fatalf("exact cumulative MaxPathCommands=6 failed: %v", err)
	}
	if _, err := ParseWithOptions(usePathDoc, Options{MaxPathCommands: 5}); !errors.Is(err, ErrPathLimit) {
		t.Fatalf("cumulative MaxPathCommands=5 err = %v, want ErrPathLimit", err)
	}
}

func TestClipRuleDefinitionAncestors(t *testing.T) {
	for _, tc := range []struct {
		defs, clip, path string
		center           uint8
	}{
		{`clip-rule="evenodd"`, "", "", 0},
		{`class="hole"`, `clip-rule="inherit"`, "", 0},
		{`class="hole"`, `clip-rule="nonzero"`, "", 255},
		{`clip-rule="evenodd"`, "", `style="clip-rule:nonzero"`, 255},
	} {
		src := fmt.Sprintf(`<svg viewBox="0 0 20 20">
  <defs %s><g><clipPath id="c" %s>
    <path d="M0 0H20V20H0Z M5 5H15V15H5Z" %s/>
  </clipPath></g></defs>
  <rect width="20" height="20" clip-path="url(#c)" clip-rule="nonzero"/>
  <style>.hole { clip-rule: evenodd }</style>
</svg>`, tc.defs, tc.clip, tc.path)
		v, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		m := v.RasterizeTemplate(20, 20, false)
		if m.AlphaAt(2, 2).A != 255 || m.AlphaAt(10, 10).A != tc.center {
			t.Errorf("%+v: rim=%d center=%d", tc, m.AlphaAt(2, 2).A, m.AlphaAt(10, 10).A)
		}
	}
}

func TestClipPathUnitsNestingRulesAndFastPath(t *testing.T) {
	// 1. userSpaceOnUse, clip-rule="evenodd", <use> inside <clipPath>, and nested intersection.
	src := `<svg viewBox="0 0 40 40">
  <defs>
    <rect id="clip-shape" x="4" y="4" width="32" height="32"/>
    <clipPath id="outer">
      <use href="#clip-shape"/>
    </clipPath>
    <clipPath id="inner-eo" clip-rule="evenodd">
      <path d="M0,0 H40 V40 H0 Z M14,14 H26 V26 H14 Z"/>
    </clipPath>
  </defs>
  <g clip-path="url(#outer)">
    <rect x="0" y="0" width="40" height="40" fill="black" clip-path="url(#inner-eo)"/>
  </g>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(40, 40, false)
	// Outside #outer [0..4): clipped to 0.
	if got := m.AlphaAt(2, 2).A; got != 0 {
		t.Fatalf("outside outer clip alpha = %d, want 0", got)
	}
	// Inside #outer [4..36) and outside evenodd hole [14..26): 255.
	if got := m.AlphaAt(10, 10).A; got != 255 {
		t.Fatalf("inside outer & outside hole alpha = %d, want 255", got)
	}
	// Inside evenodd hole [14..26): clipped to 0.
	if got := m.AlphaAt(20, 20).A; got != 0 {
		t.Fatalf("inside evenodd hole alpha = %d, want 0", got)
	}

	// Verify region tiling matches full rasterization with clip-path active.
	tile := v.RasterizeTemplateRegion(40, 40, false, image.Rect(8, 8, 32, 32))
	for y := range 24 {
		for x := range 24 {
			if got, want := tile.AlphaAt(x, y).A, m.AlphaAt(8+x, 8+y).A; got != want {
				t.Fatalf("clipped tile pixel (%d,%d) = %d, want %d", x, y, got, want)
			}
		}
	}

	// 2. objectBoundingBox on leaf (curved path) and on <g> with transforms.
	obbSrc := `<svg viewBox="0 0 100 100">
  <defs>
    <clipPath id="obb-half" clipPathUnits="objectBoundingBox">
      <rect x="0.5" y="0" width="0.5" height="1"/>
    </clipPath>
    <clipPath id="obb-circle" clipPathUnits="objectBoundingBox">
      <circle cx="0.5" cy="0.5" r="0.5"/>
    </clipPath>
  </defs>
  <rect x="10" y="10" width="40" height="40" fill="black" clip-path="url(#obb-half)"/>
  <g transform="translate(50, 50)" clip-path="url(#obb-circle)">
    <rect x="0" y="0" width="40" height="40" fill="black"/>
  </g>
</svg>`
	vOBB, err := Parse([]byte(obbSrc))
	if err != nil {
		t.Fatalf("Parse OBB failed: %v", err)
	}
	mOBB := vOBB.RasterizeTemplate(100, 100, false)
	// First rect [10..50, 10..50] clipped to right half [30..50, 10..50].
	if got := mOBB.AlphaAt(20, 30).A; got != 0 {
		t.Fatalf("OBB left half alpha = %d, want 0", got)
	}
	if got := mOBB.AlphaAt(40, 30).A; got != 255 {
		t.Fatalf("OBB right half alpha = %d, want 255", got)
	}
	// Group at (50,50) size 40x40 clipped to inscribed circle center (70,70) r=20:
	// corner (52,52) outside circle -> 0; center (70,70) inside -> 255.
	if got := mOBB.AlphaAt(52, 52).A; got != 0 {
		t.Fatalf("OBB circle corner alpha = %d, want 0", got)
	}
	if got := mOBB.AlphaAt(70, 70).A; got != 255 {
		t.Fatalf("OBB circle center alpha = %d, want 255", got)
	}

	// 3. Empty <clipPath> clips everything out; unknown #id is ignored.
	edgeClipSrc := `<svg viewBox="0 0 24 24">
  <defs>
    <clipPath id="empty"/>
    <clipPath id="hidden-child"><rect width="24" height="24" visibility="hidden"/></clipPath>
  </defs>
  <rect x="0" y="0" width="24" height="24" fill="black" clip-path="url(#empty)"/>
  <rect x="0" y="0" width="24" height="24" fill="black" clip-path="url(#hidden-child)"/>
</svg>`
	vEmpty, err := Parse([]byte(edgeClipSrc))
	if err != nil {
		t.Fatalf("Parse empty clip failed: %v", err)
	}
	if !vEmpty.IsEmpty() {
		t.Fatal("shapes clipped by empty <clipPath> should leave Vector empty")
	}

	// 4. Verify ordinary SVG without clip-path incurs no extra temporary alpha allocations.
	noClipVec, err := Parse([]byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="black"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	clippedVec, err := Parse([]byte(`<svg viewBox="0 0 24 24"><defs><clipPath id="c"><rect x="4" y="4" width="16" height="16"/></clipPath></defs><rect x="2" y="2" width="20" height="20" fill="black" clip-path="url(#c)"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	// Warm up paint scratch pool before measuring allocations.
	_ = noClipVec.RasterizeTemplate(24, 24, false)
	_ = clippedVec.RasterizeTemplate(24, 24, false)
	noClipAllocs := testing.AllocsPerRun(50, func() {
		_ = noClipVec.RasterizeTemplate(24, 24, false)
	})
	clippedAllocs := testing.AllocsPerRun(50, func() {
		_ = clippedVec.RasterizeTemplate(24, 24, false)
	})
	if noClipAllocs >= clippedAllocs {
		t.Fatalf("expected unclipped fast path allocs (%v) < clipped allocs (%v)", noClipAllocs, clippedAllocs)
	}

	// 5. Nested <clipPath> on <clipPath>, <g clip-path> inside <clipPath>, <use href="#sym"> inside <clipPath>,
	// objectBoundingBox on quadratic/cubic Bézier curves, zero-size OBB, nested <svg viewBox>, and invalid clipPathUnits.
	advSrc := `<svg viewBox="0 0 80 40">
  <defs>
    <symbol id="clip-sym" viewBox="0 0 10 10">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <clipPath id="clip-sub">
      <rect x="0" y="0" width="16" height="16"/>
    </clipPath>
    <clipPath id="clip-parent">
      <rect x="4" y="4" width="16" height="16"/>
    </clipPath>
    <clipPath id="clip-nested" clip-path="url(#clip-parent)">
      <g clip-path="url(#clip-sub)">
        <use href="#clip-sym" width="20" height="20"/>
      </g>
    </clipPath>
    <clipPath id="obb-half2" clipPathUnits="objectBoundingBox">
      <rect x="0" y="0.5" width="1" height="0.5"/>
    </clipPath>
  </defs>
  <!-- Nested clip intersection: [0..16] x [4..20] -> [4..16, 4..16] -->
  <rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#clip-nested)"/>
  <!-- Curved quad + cubic path with OBB clip (bottom half): apex reaches y=30, base y=10 -->
  <path d="M30,10 Q35,0 40,10 C40,22 30,22 30,10 Z" fill="black" clip-path="url(#obb-half2)"/>
  <!-- Nested <svg> with viewport mapping -->
  <svg x="50" y="10" width="20" height="20" viewBox="0 0 10 10">
    <rect x="2" y="2" width="6" height="6" fill="black"/>
  </svg>
  <!-- Degenerate horizontal line clipped by objectBoundingBox produces empty clip -->
  <line x1="0" y1="35" x2="20" y2="35" stroke="black" stroke-width="2" clip-path="url(#obb-half2)"/>
</svg>`
	vAdv, err := Parse([]byte(advSrc))
	if err != nil {
		t.Fatalf("Parse advSrc failed: %v", err)
	}
	mAdv := vAdv.RasterizeTemplate(80, 40, false)
	// Nested clip intersection [4..16, 4..16]: (2, 2) -> 0, (10, 10) -> 255, (18, 10) -> 0.
	if mAdv.AlphaAt(2, 2).A != 0 || mAdv.AlphaAt(10, 10).A != 255 || mAdv.AlphaAt(18, 10).A != 0 {
		t.Fatalf("nested clip intersection mismatch: (2,2)=%d (10,10)=%d (18,10)=%d",
			mAdv.AlphaAt(2, 2).A, mAdv.AlphaAt(10, 10).A, mAdv.AlphaAt(18, 10).A)
	}
	// Nested <svg> at x=50..70, y=10..30, inner rect [2..8] => [54..66, 14..26].
	if mAdv.AlphaAt(60, 20).A != 255 || mAdv.AlphaAt(51, 11).A != 0 {
		t.Fatalf("nested <svg> mismatch: center=%d margin=%d", mAdv.AlphaAt(60, 20).A, mAdv.AlphaAt(51, 11).A)
	}
	// Curved path OBB bottom half: quad peak above y=10 clipped out, cubic belly below y=12 stays visible.
	if mAdv.AlphaAt(35, 7).A != 0 || mAdv.AlphaAt(35, 16).A != 255 {
		t.Fatalf("curved path OBB mismatch: top=%d bottom=%d", mAdv.AlphaAt(35, 7).A, mAdv.AlphaAt(35, 16).A)
	}
	// Degenerate zero-height OBB line clipped out.
	if mAdv.AlphaAt(10, 35).A != 0 {
		t.Fatalf("degenerate OBB line leaked pixel: %d", mAdv.AlphaAt(10, 35).A)
	}

	if _, err := Parse([]byte(`<svg viewBox="0 0 10 10"><defs><clipPath id="bad" clipPathUnits="invalid"><rect width="5" height="5"/></clipPath></defs><rect width="10" height="10" clip-path="url(#bad)"/></svg>`)); !errors.Is(err, ErrInvalidSVG) {
		t.Fatalf("invalid clipPathUnits did not fail with ErrInvalidSVG: %v", err)
	}
}

func TestStyleTagCSSCascadeSelectorsAndSafety(t *testing.T) {
	// Tests cascade precedence:
	// parent inherited < presentation attr < <style> (tag < .class < #id, source order) < inline style="..."
	// Also tests comma groups, comments, CDATA, skipping @import/@media/@keyframes/external url(),
	// and UsesCurrentColor detection through <style>.
	src := `<svg viewBox="0 0 40 20">
  <style type="text/css"><![CDATA[
    /* Ignored at-rules and external URLs */
    @import url("https://evil.com/x.css");
    @media (min-width: 1px) { rect { display: none; } }
    @keyframes spin { from { opacity: 0; } to { opacity: 1; } }
    .ext-bad { fill: url("https://evil.com/g.svg#a"); stroke: currentColor; }
    path > rect, :hover, [data-x] { display: none; }

    /* Tag < .class < #id, and source order */
    rect { fill: black; opacity: 0.5; }
    .a, .b { opacity: 1; }
    .a { fill: black; }
    .hidden { display: none; }
    #forced-visible { display: inline; fill: currentColor; }
  ]]></style>
  <!-- r1: presentation opacity=0.1 overridden by .a opacity=1, inline style fill=none kills fill -->
  <rect x="0" y="0" width="10" height="10" class="a" fill="black" opacity="0.1" style="fill: none"/>
  <!-- r2: polygon unaffected by rect rule; .ext-bad external url() skipped so fill=none holds, stroke=currentColor applies -->
  <polygon points="10,0 20,0 20,10 10,10" class="b ext-bad" fill="none" stroke-width="2"/>
  <!-- r3: #id beats .class; presentation fill=none overridden by #forced-visible currentColor -->
  <rect id="forced-visible" x="20" y="0" width="10" height="10" class="hidden" fill="none"/>
  <!-- r4: .hidden hides it -->
  <rect x="30" y="0" width="10" height="10" class="hidden" fill="black"/>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !v.UsesCurrentColor {
		t.Fatal("UsesCurrentColor = false, want true via <style> currentColor")
	}
	m := v.RasterizeTemplate(40, 20, false)
	// r1 has inline style="fill: none" -> transparent at (5, 5).
	if got := m.AlphaAt(5, 5).A; got != 0 {
		t.Fatalf("r1 inline fill:none alpha = %d, want 0", got)
	}
	// r2 has stroke-width=2 around [10..20, 0..10] -> edge at (10, 5) opaque, interior (15, 5) transparent.
	if got := m.AlphaAt(10, 5).A; got == 0 {
		t.Fatalf("r2 stroke edge alpha = %d, want > 0", got)
	}
	if got := m.AlphaAt(15, 5).A; got != 0 {
		t.Fatalf("r2 hollow interior alpha = %d, want 0", got)
	}
	// r3 #id beats .class (.hidden) for display, sets currentColor, and retains rect's opacity: 0.5 (~128).
	if got := m.AlphaAt(25, 5).A; got < 120 || got > 136 {
		t.Fatalf("r3 #id > .class alpha = %d, want ~128", got)
	}
	// r4 .hidden -> display:none -> 0 at (35, 5).
	if got := m.AlphaAt(35, 5).A; got != 0 {
		t.Fatalf("r4 .hidden alpha = %d, want 0", got)
	}

	// Test !important, source order tie-breaking, compound selectors, full CSS property list,
	// non-CSS <style type="text/javascript"> ignore, and backward <style> block.
	src2 := `<svg viewBox="0 0 24 24">
  <style type="text/javascript">ignored();</style>
  <path id="p1" class="c1 c2" d="M2 12 H22" style="stroke: black"/>
  <rect id="r-imp" x="2" y="2" width="10" height="10" style="fill: none"/>
  <style>
    path.c1.c2 {
      stroke: red;
      stroke-width: 4;
      stroke-linecap: round;
      stroke-linejoin: round;
      stroke-miterlimit: 2;
      stroke-dasharray: 4 2;
      stroke-dashoffset: 1;
      stroke-opacity: 1;
      fill-rule: nonzero;
      fill-opacity: 1;
      visibility: visible;
      color: blue;
    }
    #r-imp { fill: black !important; }
    #r-imp { fill: none; }
  </style>
</svg>`
	v2, err := Parse([]byte(src2))
	if err != nil {
		t.Fatalf("Parse src2 failed: %v", err)
	}
	m2 := v2.RasterizeTemplate(24, 24, false)
	if m2.AlphaAt(6, 6).A != 255 {
		t.Fatalf("!important rect fill alpha = %d, want 255", m2.AlphaAt(6, 6).A)
	}
}

func TestClipPathDAGBombAndExpansionBudgetCap(t *testing.T) {
	// 1. 14-level <clipPath> DAG bomb (0 path commands, depth <= 32) must be
	// blocked cleanly by MaxElements instead of expanding exponentially.
	var dag strings.Builder
	dag.WriteString(`<svg viewBox="0 0 24 24"><defs><clipPath id="c0"><rect x="0" y="0" width="10" height="10"/></clipPath>`)
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&dag, `<clipPath id="c%d"><g clip-path="url(#c%d)"/><g clip-path="url(#c%d)"/></clipPath>`, i, i-1, i-1)
	}
	dag.WriteString(`</defs><rect x="0" y="0" width="24" height="24" clip-path="url(#c14)"/></svg>`)
	if _, err := Parse([]byte(dag.String())); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("14-level <clipPath> <g> DAG bomb err = %v, want ErrElementLimit", err)
	}

	// Chained clip-path + child clip-path DAG bomb (0 path commands, depth <= 32).
	var chainDAG strings.Builder
	chainDAG.WriteString(`<svg viewBox="0 0 24 24"><defs><clipPath id="c0"><rect x="0" y="0" width="10" height="10"/></clipPath>`)
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&chainDAG, `<clipPath id="c%d" clip-path="url(#c%d)"><rect x="0" y="0" width="10" height="10" clip-path="url(#c%d)"/></clipPath>`, i, i-1, i-1)
	}
	chainDAG.WriteString(`</defs><rect x="0" y="0" width="24" height="24" clip-path="url(#c14)"/></svg>`)
	if _, err := Parse([]byte(chainDAG.String())); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("14-level chained <clipPath> DAG bomb err = %v, want ErrElementLimit", err)
	}

	// 2. Cap / cap+1 exact MaxElements and MaxDepth boundaries for <clipPath>.
	// Raw XML: <svg>(1) + <defs>(1) + <clipPath>(1) + <rect>(1) + <rect>(1) = 5.
	// Expanding clip-path="url(#c)" adds <clipPath>(1) + <rect>(1) -> 7 total.
	singleClipDoc := []byte(`<svg viewBox="0 0 24 24"><defs><clipPath id="c"><rect x="0" y="0" width="10" height="10"/></clipPath></defs><rect x="0" y="0" width="20" height="20" clip-path="url(#c)"/></svg>`)
	if _, err := ParseWithOptions(singleClipDoc, Options{MaxElements: 7}); err != nil {
		t.Fatalf("single clipPath MaxElements=7 failed: %v", err)
	}
	if _, err := ParseWithOptions(singleClipDoc, Options{MaxElements: 6}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("single clipPath MaxElements=6 err = %v, want ErrElementLimit", err)
	}
	// Depth: <svg>(1) -> <rect>(2) -> <clipPath>(3) -> <rect>(4).
	if _, err := ParseWithOptions(singleClipDoc, Options{MaxDepth: 4}); err != nil {
		t.Fatalf("single clipPath MaxDepth=4 failed: %v", err)
	}
	if _, err := ParseWithOptions(singleClipDoc, Options{MaxDepth: 3}); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("single clipPath MaxDepth=3 err = %v, want ErrDepthLimit", err)
	}

	// Chained <clipPath>: raw 7 + #c(2) + #p(2) = 11 elements; depth 5.
	chainClipDoc := []byte(`<svg viewBox="0 0 24 24"><defs><clipPath id="p"><rect width="10" height="10"/></clipPath><clipPath id="c" clip-path="url(#p)"><rect width="10" height="10"/></clipPath></defs><rect width="20" height="20" clip-path="url(#c)"/></svg>`)
	if _, err := ParseWithOptions(chainClipDoc, Options{MaxElements: 11}); err != nil {
		t.Fatalf("chained clipPath MaxElements=11 failed: %v", err)
	}
	if _, err := ParseWithOptions(chainClipDoc, Options{MaxElements: 10}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("chained clipPath MaxElements=10 err = %v, want ErrElementLimit", err)
	}
	if _, err := ParseWithOptions(chainClipDoc, Options{MaxDepth: 5}); err != nil {
		t.Fatalf("chained clipPath MaxDepth=5 failed: %v", err)
	}
	if _, err := ParseWithOptions(chainClipDoc, Options{MaxDepth: 4}); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("chained clipPath MaxDepth=4 err = %v, want ErrDepthLimit", err)
	}

	// display="none" <clipPath> must still consume element budget on each reference.
	// Raw 6 + 2 references = 8.
	dispNoneClipDoc := []byte(`<svg viewBox="0 0 24 24"><defs><clipPath id="d" display="none"><rect width="1" height="1"/></clipPath></defs><rect width="1" height="1" clip-path="url(#d)"/><rect width="1" height="1" clip-path="url(#d)"/></svg>`)
	if _, err := ParseWithOptions(dispNoneClipDoc, Options{MaxElements: 8}); err != nil {
		t.Fatalf("display=none clipPath MaxElements=8 failed: %v", err)
	}
	if _, err := ParseWithOptions(dispNoneClipDoc, Options{MaxElements: 7}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("display=none clipPath MaxElements=7 err = %v, want ErrElementLimit", err)
	}

	// <use href="#sym"> inside <clipPath>:
	// Raw 7 (<svg>, <defs>, <symbol>, <rect>, <clipPath>, <use>, <rect>) +
	// expanded: <clipPath>(1) + <use>(1) + <symbol>(1) + <rect>(1) = 11; depth 6.
	clipSymDoc := []byte(`<svg viewBox="0 0 24 24"><defs><symbol id="s" viewBox="0 0 10 10"><rect width="10" height="10"/></symbol><clipPath id="c"><use href="#s" width="10" height="10"/></clipPath></defs><rect width="20" height="20" clip-path="url(#c)"/></svg>`)
	if _, err := ParseWithOptions(clipSymDoc, Options{MaxElements: 11}); err != nil {
		t.Fatalf("clipPath <use symbol> MaxElements=11 failed: %v", err)
	}
	if _, err := ParseWithOptions(clipSymDoc, Options{MaxElements: 10}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("clipPath <use symbol> MaxElements=10 err = %v, want ErrElementLimit", err)
	}
	if _, err := ParseWithOptions(clipSymDoc, Options{MaxDepth: 6}); err != nil {
		t.Fatalf("clipPath <use symbol> MaxDepth=6 failed: %v", err)
	}
	if _, err := ParseWithOptions(clipSymDoc, Options{MaxDepth: 5}); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("clipPath <use symbol> MaxDepth=5 err = %v, want ErrDepthLimit", err)
	}

	// Empty <clipPath> or empty <g> inside <clipPath> with external URL must still be rejected.
	emptyWithExternal := []string{
		`<svg viewBox="0 0 10 10"><defs><clipPath id="c" clip-path="url(https://evil.com/#x)"/></defs><rect width="10" height="10" clip-path="url(#c)"/></svg>`,
		`<svg viewBox="0 0 10 10"><defs><clipPath id="c"><g clip-path="url(https://evil.com/#x)"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c)"/></svg>`,
	}
	for _, src := range emptyWithExternal {
		if _, err := Parse([]byte(src)); !errors.Is(err, ErrUnsafeXML) {
			t.Fatalf("empty container external clip-path err = %v, want ErrUnsafeXML", err)
		}
	}

	// Inline !important keeps precedence over later inline declarations and stylesheet !important.
	impDoc := `<svg viewBox="0 0 10 10">
  <style>#r { fill: none !important; }</style>
  <rect id="r" width="10" height="10" style="fill: black !important; fill: none"/>
</svg>`
	if vImp, err := Parse([]byte(impDoc)); err != nil {
		t.Fatalf("inline !important failed: %v", err)
	} else if mImp := vImp.RasterizeTemplate(10, 10, false); mImp.AlphaAt(5, 5).A != 255 {
		t.Fatalf("inline !important alpha = %d, want 255", mImp.AlphaAt(5, 5).A)
	}
	// 3. Direct leaf inside <clipPath> with own clip-path (and empty sub-clip pruning).
	// 4. Error unwind inside OBB <clipPath> and <symbol> restores enclosing viewport.
	leafClipDoc := `<svg viewBox="0 0 20 20">
  <defs>
    <clipPath id="sub"><rect x="5" y="5" width="10" height="10"/></clipPath>
    <clipPath id="empty"/>
    <clipPath id="outer">
      <rect x="0" y="0" width="20" height="20" clip-path="url(#sub)"/>
      <rect x="0" y="0" width="20" height="20" clip-path="url(#empty)"/>
    </clipPath>
  </defs>
  <rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#outer)"/>
</svg>`
	vLeafClip, err := Parse([]byte(leafClipDoc))
	if err != nil {
		t.Fatalf("leaf sub-clip failed: %v", err)
	}
	mLeafClip := vLeafClip.RasterizeTemplate(20, 20, false)
	if mLeafClip.AlphaAt(2, 2).A != 0 || mLeafClip.AlphaAt(10, 10).A != 255 {
		t.Fatalf("leaf sub-clip mismatch: out=%d in=%d", mLeafClip.AlphaAt(2, 2).A, mLeafClip.AlphaAt(10, 10).A)
	}

	// Malformed url(...) syntax in clip-path attribute triggers ErrInvalidSVG via parseURLFragment.
	for _, bad := range []string{
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" clip-path="url"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" clip-path="url(#unclosed"/></svg>`,
		`<svg viewBox="0 0 10 10"><defs><clipPath id="c" clipPathUnits="objectBoundingBox"><rect x="0" y="0" width="bad" height="1"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c)"/></svg>`,
		`<svg viewBox="0 0 10 10"><defs><symbol id="s" viewBox="0 0 10 10"><rect width="bad" height="10"/></symbol><clipPath id="c"><use href="#s" width="10" height="10"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c)"/></svg>`,
		`<svg viewBox="0 0 10 10"><defs><symbol id="s"><rect width="10" height="10"/></symbol></defs><use href="#s" width="0" height="10"/></svg>`,
	} {
		vBad, errBad := Parse([]byte(bad))
		if strings.Contains(bad, `width="0"`) {
			if errBad != nil || !vBad.IsEmpty() {
				t.Fatalf("zero-width symbol without viewBox got (%v, %v), want empty nil err", vBad, errBad)
			}
			continue
		}
		if !errors.Is(errBad, ErrInvalidSVG) {
			t.Fatalf("malformed case %s err = %v, want ErrInvalidSVG", bad, errBad)
		}
	}
}

func TestHasExternalCSSURLNonASCIIExpandingRune(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"İİurl(#a)", false},
		{"İİURL(\"#a\")", false},
		{"İİurl(https://evil.com/#a)", true},
		{"url(#İ)", false},
		{"url(#İ) url(http://x)", true},
		{"Kurl(#a)", false},
		{"url(#a)İİ", false},
		{"İurl(", true},
		{"İurl(#)", true},
	}
	for _, tc := range cases {
		if got := hasExternalCSSURL(tc.in); got != tc.want {
			t.Errorf("hasExternalCSSURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	if indexASCIIFold("abc", "") != 0 {
		t.Fatalf("indexASCIIFold empty needle != 0")
	}

	// End-to-end <style> parsing with length-expanding Unicode must not panic.
	// .unused exercises hasExternalCSSURL("İİurl(#a)") in parseStyleSheet;
	// .ext exercises skipping İİurl(https://evil.com/#g) while keeping stroke: currentColor.
	src := `<svg viewBox="0 0 20 20">
  <style>
    .unused { fill: İİurl(#g); }
    .ext { fill: İİurl(https://evil.com/#g); stroke: currentColor; }
  </style>
  <rect x="0" y="0" width="10" height="10" class="ext" fill="none" stroke-width="2"/>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse with Turkish İ CSS url failed: %v", err)
	}
	if !v.UsesCurrentColor {
		t.Fatal("UsesCurrentColor = false, want true")
	}
	m := v.RasterizeTemplate(20, 20, false)
	if m.AlphaAt(0, 5).A == 0 || m.AlphaAt(5, 5).A != 0 {
		t.Fatalf("unexpected mask values: edge=%d inner=%d", m.AlphaAt(0, 5).A, m.AlphaAt(5, 5).A)
	}
}

func TestClipPathEdgeCasesOBBUseOpacityAndChainedTransform(t *testing.T) {
	// 1. <g clip-path="url(#obb)"> inside <clipPath> uses actual subtree bounds.
	// 2. <use clip-path="url(#...)"> inside <clipPath> applies its own clip-path.
	// 3. opacity="0" inside <clipPath> (direct, <g>, <use>, <symbol>) retains silhouette; display="none" excludes.
	// 4. Chained <clipPath transform="..." clip-path="url(#parent)"> preserves & composes transform.
	src := `<svg viewBox="0 0 120 40">
  <defs>
    <!-- 1. OBB inside <g> inside <clipPath>: group spans [0..20, 0..20] -> OBB keeps right half [10..20, 0..20] -->
    <clipPath id="obb-right" clipPathUnits="objectBoundingBox">
      <rect x="0.5" y="0" width="0.5" height="1"/>
    </clipPath>
    <clipPath id="clip-g-obb">
      <g transform="translate(0, 0)" clip-path="url(#obb-right)">
        <rect x="0" y="0" width="10" height="20"/>
        <rect x="10" y="0" width="10" height="20"/>
      </g>
    </clipPath>

    <!-- 2. <use> with own clip-path inside <clipPath> (both shape and symbol) -->
    <rect id="u-rect" x="0" y="0" width="20" height="20"/>
    <clipPath id="u-clip" clipPathUnits="objectBoundingBox">
      <rect x="0" y="0.5" width="1" height="0.5"/>
    </clipPath>
    <symbol id="u-sym" viewBox="0 0 10 10" clip-path="url(#obb-right)">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <clipPath id="clip-use-self">
      <use href="#u-rect" x="20" y="0" clip-path="url(#u-clip)"/>
      <use href="#u-sym" x="20" y="20" width="20" height="20" clip-path="url(#u-clip)"/>
    </clipPath>

    <!-- 3. opacity="0" inside <clipPath> keeps geometry; display="none" removes it -->
    <symbol id="op0-sym" opacity="0" viewBox="0 0 10 10">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <symbol id="disp-sym" display="none" viewBox="0 0 10 10">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <clipPath id="clip-opacity-zero">
      <rect x="40" y="0" width="10" height="10" opacity="0"/>
      <g opacity="0"><rect x="50" y="0" width="10" height="10"/></g>
      <use href="#op0-sym" x="40" y="10" width="10" height="10" opacity="0"/>
      <rect x="40" y="20" width="10" height="10" display="none"/>
      <use href="#disp-sym" x="50" y="20" width="10" height="10"/>
    </clipPath>

    <!-- 4. Chained <clipPath> preserving and composing transform across 3 levels -->
    <!-- c-base [0..20, 0..20] -> c-mid translate(10, 5) => [10..30, 5..25] -> c-top translate(60, 0) => [70..90, 5..25] -->
    <!-- Intersection with c-top's own [65..85, 0..20] (at 60 + [5..25]) = [70..85, 5..20] -->
    <clipPath id="c-base">
      <rect x="0" y="0" width="20" height="20"/>
    </clipPath>
    <clipPath id="c-mid" transform="translate(10, 5)" clip-path="url(#c-base)">
      <rect x="0" y="0" width="20" height="20"/>
    </clipPath>
    <clipPath id="c-top" transform="translate(60, 0)" clip-path="url(#c-mid)">
      <rect x="5" y="0" width="20" height="20"/>
    </clipPath>

    <!-- Singular/empty edge cases -->
    <clipPath id="empty"/>
    <clipPath id="clip-singular-g">
      <g transform="scale(0)" clip-path="url(#obb-right)"><rect x="0" y="0" width="10" height="10"/></g>
      <use href="#u-rect" clip-path="url(#empty)"/>
    </clipPath>
  </defs>

  <rect x="0" y="0" width="20" height="40" fill="black" clip-path="url(#clip-g-obb)"/>
  <rect x="20" y="0" width="20" height="40" fill="black" clip-path="url(#clip-use-self)"/>
  <rect x="40" y="0" width="20" height="40" fill="black" clip-path="url(#clip-opacity-zero)"/>
  <rect x="60" y="0" width="40" height="40" fill="black" clip-path="url(#c-top)"/>
  <rect x="100" y="0" width="20" height="20" fill="black" clip-path="url(#clip-singular-g)"/>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(120, 40, false)

	// 1. <g clip-path="url(#obb-right)"> -> left [0..10) clipped out, right [10..20) kept.
	if m.AlphaAt(5, 10).A != 0 || m.AlphaAt(15, 10).A != 255 {
		t.Fatalf("<g OBB> in clipPath mismatch: left=%d right=%d", m.AlphaAt(5, 10).A, m.AlphaAt(15, 10).A)
	}
	// 2. <use clip-path="url(#u-clip)"> -> top [0..10) clipped out, bottom [10..20) kept;
	// symbol bottom-right [30..40, 30..40] kept while [25..29, 35] (clipped by #obb-right) is 0.
	if m.AlphaAt(30, 5).A != 0 || m.AlphaAt(30, 15).A != 255 {
		t.Fatalf("<use> clip-path in clipPath mismatch: top=%d bottom=%d", m.AlphaAt(30, 5).A, m.AlphaAt(30, 15).A)
	}
	if m.AlphaAt(25, 35).A != 0 || m.AlphaAt(35, 35).A != 255 {
		t.Fatalf("<use symbol> clip-path in clipPath mismatch: left=%d right=%d", m.AlphaAt(25, 35).A, m.AlphaAt(35, 35).A)
	}
	// 3. opacity="0" kept across rect/<g>/<use symbol>; display="none" excluded.
	if m.AlphaAt(45, 5).A != 255 || m.AlphaAt(55, 5).A != 255 || m.AlphaAt(45, 15).A != 255 {
		t.Fatalf("opacity=0 in clipPath discarded geometry: rect=%d g=%d sym=%d",
			m.AlphaAt(45, 5).A, m.AlphaAt(55, 5).A, m.AlphaAt(45, 15).A)
	}
	if m.AlphaAt(45, 25).A != 0 || m.AlphaAt(55, 25).A != 0 {
		t.Fatalf("display=none in clipPath leaked: rect=%d sym=%d", m.AlphaAt(45, 25).A, m.AlphaAt(55, 25).A)
	}
	// 4. Chained <clipPath> transform composition -> [70..85, 5..20].
	if m.AlphaAt(67, 10).A != 0 || m.AlphaAt(77, 2).A != 0 || m.AlphaAt(77, 12).A != 255 || m.AlphaAt(87, 12).A != 0 {
		t.Fatalf("chained clipPath transform mismatch: (67,10)=%d (77,2)=%d (77,12)=%d (87,12)=%d",
			m.AlphaAt(67, 10).A, m.AlphaAt(77, 2).A, m.AlphaAt(77, 12).A, m.AlphaAt(87, 12).A)
	}
	// 5. Singular <g> / empty <use> clip-path produces 0.
	if m.AlphaAt(105, 5).A != 0 {
		t.Fatalf("singular/empty clip-path leaked: %d", m.AlphaAt(105, 5).A)
	}
}

func TestPercentageViewportInSymbolNestedSVGAndOBB(t *testing.T) {
	src := `<svg viewBox="0 0 200 100">
  <defs>
    <!-- Symbol with non-square viewBox 10x20: 10% x = 1, 10% y = 2, 80% w = 8, 80% h = 16 -->
    <symbol id="sym-vb" viewBox="0 0 10 20" preserveAspectRatio="none">
      <rect x="10%" y="10%" width="80%" height="80%"/>
    </symbol>
    <!-- Symbol without viewBox: resolves % against <use> width/height (40x20) -->
    <symbol id="sym-novb">
      <rect x="25%" y="25%" width="50%" height="50%"/>
    </symbol>
    <!-- OBB clipPath using % lengths (relative to [0..1] unit box) + circle r=% -->
    <clipPath id="obb-pct" clipPathUnits="objectBoundingBox">
      <rect x="25%" y="25%" width="50%" height="50%"/>
    </clipPath>
    <clipPath id="obb-circle-pct" clipPathUnits="objectBoundingBox">
      <circle cx="50%" cy="50%" r="25%"/>
    </clipPath>
    <!-- OBB clipPath containing <use href="#sym-vb" width="100%" height="100%"> -->
    <clipPath id="obb-sym" clipPathUnits="objectBoundingBox">
      <use href="#sym-vb" width="100%" height="100%"/>
    </clipPath>
    <!-- Chained OBB referencing userSpaceOnUse parent with % (must restore root 200x100 viewport!) -->
    <clipPath id="root-right-half">
      <rect x="50%" y="0%" width="50%" height="100%"/>
    </clipPath>
    <clipPath id="obb-with-root-parent" clipPathUnits="objectBoundingBox" clip-path="url(#root-right-half)">
      <rect x="0%" y="0%" width="100%" height="100%"/>
    </clipPath>
  </defs>

  <!-- 1. <use href="#sym-vb" x="0" y="0" width="50" height="40"> => inner rect at [5..45, 4..36] -->
  <use href="#sym-vb" x="0" y="0" width="50" height="40" fill="black"/>
  <!-- 2. <use href="#sym-novb" x="0" y="50" width="40" height="20"> => inner rect at [10..30, 55..65] -->
  <use href="#sym-novb" x="0" y="50" width="40" height="20" fill="black"/>
  <!-- 3. OBB % rect on [60..100, 0..40] => clipped to [70..90, 10..30] -->
  <rect x="60" y="0" width="40" height="40" fill="black" clip-path="url(#obb-pct)"/>
  <!-- 4. OBB % circle r=25% on [60..100, 50..90] => center (80, 70), r=10 -->
  <rect x="60" y="50" width="40" height="40" fill="black" clip-path="url(#obb-circle-pct)"/>
  <!-- 5. OBB containing <use href="#sym-vb" width="100%" height="100%"> on [110..160, 0..40] => [115..155, 4..36] -->
  <rect x="110" y="0" width="50" height="40" fill="black" clip-path="url(#obb-sym)"/>
  <!-- 6. Chained OBB + userSpaceOnUse parent % on [80..120, 45..65] intersected with x>=100 => [100..120, 45..65] -->
  <rect x="80" y="45" width="40" height="20" fill="black" clip-path="url(#obb-with-root-parent)"/>
  <!-- 7. Nested <svg> with viewBox & without viewBox using % -->
  <svg x="160" y="0" width="40" height="40" viewBox="0 0 10 10">
    <rect x="25%" y="25%" width="50%" height="50%" fill="black"/>
  </svg>
  <svg x="160" y="50" width="40" height="40">
    <rect x="25%" y="25%" width="50%" height="50%" fill="black"/>
  </svg>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(200, 100, false)

	// 1. sym-vb: [5..45, 4..36]. (2, 20)=0, (10, 20)=255.
	if m.AlphaAt(2, 20).A != 0 || m.AlphaAt(10, 20).A != 255 {
		t.Fatalf("sym-vb %% mismatch: margin=%d inner=%d", m.AlphaAt(2, 20).A, m.AlphaAt(10, 20).A)
	}
	// 2. sym-novb: [10..30, 55..65]. (5, 60)=0, (20, 60)=255.
	if m.AlphaAt(5, 60).A != 0 || m.AlphaAt(20, 60).A != 255 {
		t.Fatalf("sym-novb %% mismatch: margin=%d inner=%d", m.AlphaAt(5, 60).A, m.AlphaAt(20, 60).A)
	}
	// 3. OBB % rect: [70..90, 10..30]. (65, 20)=0, (80, 20)=255.
	if m.AlphaAt(65, 20).A != 0 || m.AlphaAt(80, 20).A != 255 {
		t.Fatalf("OBB %% rect mismatch: out=%d in=%d", m.AlphaAt(65, 20).A, m.AlphaAt(80, 20).A)
	}
	// 4. OBB % circle r=25%: (65, 70)=0, (80, 70)=255.
	if m.AlphaAt(65, 70).A != 0 || m.AlphaAt(80, 70).A != 255 {
		t.Fatalf("OBB %% circle mismatch: out=%d in=%d", m.AlphaAt(65, 70).A, m.AlphaAt(80, 70).A)
	}
	// 5. OBB + sym-vb: [115..155, 4..36]. (112, 20)=0, (135, 20)=255.
	if m.AlphaAt(112, 20).A != 0 || m.AlphaAt(135, 20).A != 255 {
		t.Fatalf("OBB sym-vb %% mismatch: out=%d in=%d", m.AlphaAt(112, 20).A, m.AlphaAt(135, 20).A)
	}
	// 6. Chained OBB + userSpaceOnUse parent %: [100..120, 45..65]. (90, 55)=0, (110, 55)=255.
	if m.AlphaAt(90, 55).A != 0 || m.AlphaAt(110, 55).A != 255 {
		t.Fatalf("OBB + userSpaceOnUse parent %% mismatch: left=%d right=%d", m.AlphaAt(90, 55).A, m.AlphaAt(110, 55).A)
	}
	// 7. Nested <svg>: [170..190, 10..30] and [170..190, 60..80].
	if m.AlphaAt(165, 20).A != 0 || m.AlphaAt(180, 20).A != 255 ||
		m.AlphaAt(165, 70).A != 0 || m.AlphaAt(180, 70).A != 255 {
		t.Fatalf("nested <svg> %% mismatch: vb=(%d,%d) novb=(%d,%d)",
			m.AlphaAt(165, 20).A, m.AlphaAt(180, 20).A, m.AlphaAt(165, 70).A, m.AlphaAt(180, 70).A)
	}

	// Non-square viewport circle r=% and stroke-width=% on root <svg>.
	diagSrc := `<svg viewBox="0 0 30 40" stroke="black" stroke-width="10%">
  <circle cx="50%" cy="50%" r="20%" fill="black"/>
</svg>`
	if vDiag, err := Parse([]byte(diagSrc)); err != nil {
		t.Fatalf("non-square viewport %% failed: %v", err)
	} else if mDiag := vDiag.RasterizeTemplate(30, 40, false); mDiag.AlphaAt(15, 20).A != 255 {
		t.Fatalf("non-square circle center alpha = %d, want 255", mDiag.AlphaAt(15, 20).A)
	}
}

func TestStrokeDashArrayLengths(t *testing.T) {
	// The normalized diagonal of a 140 by 20 viewport is exactly 100.
	for _, pattern := range []string{"4px 2px", "4%, 1.5pt", "4 2%"} {
		src := `<svg viewBox="0 0 140 20"><g stroke="black" stroke-width="4" stroke-dasharray="` + pattern + `">
  <path d="M0 10H140"/>
</g></svg>`
		v, err := Parse([]byte(src))
		if err != nil {
			t.Fatalf("%s: %v", pattern, err)
		}
		m := v.RasterizeTemplate(140, 20, false)
		if m.AlphaAt(3, 10).A != 255 || m.AlphaAt(4, 10).A != 0 || m.AlphaAt(6, 10).A != 255 {
			t.Errorf("%s: expected four painted units and two blank units", pattern)
		}
	}
}

func TestInlineStyleCommentsFilteringAndInheritNumericProps(t *testing.T) {
	src := `<svg viewBox="0 0 60 20" stroke-width="4" stroke-miterlimit="3" stroke-dashoffset="2" fill-opacity="0.5" stroke-opacity="0.5">
  <!-- 1. Inline style with CSS comments, unsupported properties (width/height/unknown), and inherit -->
  <rect x="2" y="2" width="16" height="16"
        style="/* lead comment; */ width: auto; height: bogus; transform: invalid; enable-background: new; fill: /* mid */ black; fill-opacity: /* op */ inherit; opacity: INHERIT"/>

  <!-- 2. opacity: inherit inherits direct parent's opacity (0.5 * 0.5 = 0.25 -> ~64),
          while unstyled sibling uses 1.0 * 0.5 = ~128, and intermediate unstyled <g> resets direct parent to 1.0 -->
  <g fill-opacity="1" opacity="0.5">
    <rect x="20" y="0" width="10" height="10" fill="black" style="opacity: inherit"/>
    <rect x="30" y="0" width="10" height="10" fill="black"/>
    <g>
      <rect x="20" y="10" width="10" height="10" fill="black" opacity="inherit"/>
    </g>
  </g>

  <!-- 3. All numeric stroke/opacity presentation props accept CSS inherit -->
  <g fill="none" stroke="black" stroke-width="4" stroke-opacity="1" stroke-miterlimit="6" stroke-dashoffset="1" stroke-dasharray="6 2">
    <path d="M44 10 H58"
          style="stroke-width: inherit; stroke-opacity: inherit; stroke-miterlimit: inherit; stroke-dashoffset: inherit; stroke-dasharray: inherit; fill-opacity: inherit; opacity: inherit"/>
  </g>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(60, 20, false)

	// 1. Rect [2..18, 2..18] has fill: black and fill-opacity: inherit (0.5 -> ~128);
	// unsupported width:auto in inline style must not overwrite width="16".
	if a := m.AlphaAt(10, 10).A; a < 120 || a > 136 {
		t.Fatalf("inline comment/inherit rect alpha = %d, want ~128", a)
	}
	// 2. Direct opacity="inherit" under opacity=0.5 => ~64; unstyled sibling => ~128; intermediate <g> => ~128.
	aInherit := m.AlphaAt(25, 5).A
	aSibling := m.AlphaAt(35, 5).A
	aReset := m.AlphaAt(25, 15).A
	if aInherit < 56 || aInherit > 72 {
		t.Fatalf("opacity=inherit alpha = %d, want ~64", aInherit)
	}
	if aSibling < 120 || aSibling > 136 || aReset < 120 || aReset > 136 {
		t.Fatalf("sibling/reset opacity alpha = (%d, %d), want ~128", aSibling, aReset)
	}
	// 3. Path stroke with inherited numeric props rendered at (46, 10).
	if a := m.AlphaAt(46, 10).A; a == 0 {
		t.Fatalf("inherited stroke path alpha = 0, want > 0")
	}

	// Verify inline style with external url(...) still returns ErrUnsafeXML.
	if _, err := Parse([]byte(`<svg viewBox="0 0 10 10"><rect width="10" height="10" style="/* ok */ fill: url(https://evil.com/#a)"/></svg>`)); !errors.Is(err, ErrUnsafeXML) {
		t.Fatalf("inline external url err = %v, want ErrUnsafeXML", err)
	}

	// Verify invalid non-inherit numeric values still return ErrInvalidSVG.
	invalidProps := []string{
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" opacity="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" fill-opacity="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" stroke-opacity="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" stroke-width="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" stroke-miterlimit="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" stroke-dashoffset="bogus"/></svg>`,
		`<svg viewBox="0 0 10 10"><rect width="10" height="10" stroke-dasharray="4px 2bogus"/></svg>`,
	}
	for _, bad := range invalidProps {
		if _, err := Parse([]byte(bad)); !errors.Is(err, ErrInvalidSVG) {
			t.Fatalf("invalid numeric prop %s err = %v, want ErrInvalidSVG", bad, err)
		}
	}
}

func buildClipFanoutDAGSVG(levels, fanout int, useSharedSymbol bool) []byte {
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 24 24"><defs>`)
	if useSharedSymbol {
		b.WriteString(`<symbol id="s10" viewBox="0 0 24 24">`)
		for j := range fanout {
			fmt.Fprintf(&b, `<rect x="%d" y="0" width="12" height="24"/>`, j%2)
		}
		b.WriteString(`</symbol>`)
	}
	b.WriteString(`<clipPath id="c0"><rect x="4" y="4" width="16" height="16"/></clipPath>`)
	for lvl := 1; lvl <= levels; lvl++ {
		fmt.Fprintf(&b, `<clipPath id="c%d"><g clip-path="url(#c%d)">`, lvl, lvl-1)
		if useSharedSymbol {
			b.WriteString(`<use href="#s10" width="24" height="24"/>`)
		} else {
			for j := range fanout {
				fmt.Fprintf(&b, `<rect x="%d" y="0" width="12" height="24"/>`, j%2)
			}
		}
		b.WriteString(`</g></clipPath>`)
	}
	fmt.Fprintf(&b, `</defs><rect x="0" y="0" width="24" height="24" fill="black" clip-path="url(#c%d)"/></svg>`, levels)
	return []byte(b.String())
}

func TestClipPathRasterDAGBombAndMemoIsolation(t *testing.T) {
	// 1. 12-level x 10-<rect> fanout <g clip-path> DAG bomb (passes Parse within
	// DefaultMaxElements and DefaultMaxDepth, previously exploded to 10^12 raster calls).
	const (
		fanoutLevels = 12
		fanoutRects  = 10
	)
	for _, tc := range []struct {
		name      string
		useSymbol bool
	}{
		{"group_10_rects_12_levels", false},
		{"symbol_10_rects_12_levels", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := buildClipFanoutDAGSVG(fanoutLevels, fanoutRects, tc.useSymbol)
			v, err := Parse(src)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			vpMat, ok := v.ViewBoxTransform(0, 0, 24, 24, false)
			if !ok {
				t.Fatal("ViewBoxTransform failed")
			}
			clipCtx := newClipRasterCtx(defaultMaxClipRasterSteps)
			tcRender := templateRenderCtx{
				clipCtx: clipCtx,
				budget:  offscreenBudget{limit: defaultMaxOffscreenBytes},
			}
			dst := image.NewAlpha(image.Rect(0, 0, 24, 24))
			renderGroupTemplate(dst, &v.root, vpMat, 1.0, &tcRender)

			wantMemoEntries := fanoutLevels + 1
			// Linear O(levels * fanout) step bound (146 for <g>, 182 for <symbol>)
			// vs 10^12 exponential blow-up and 8192 defense-in-depth cap.
			maxLinearSteps := 2 + fanoutLevels*(fanoutRects+5)
			if clipCtx.budgetExhausted {
				t.Fatalf("12x10 clipPath fanout DAG exhausted step budget: steps=%d max=%d",
					clipCtx.steps, clipCtx.maxSteps)
			}
			if len(clipCtx.memo) != wantMemoEntries {
				t.Fatalf("12x10 clipPath fanout memo entries = %d, want %d", len(clipCtx.memo), wantMemoEntries)
			}
			if clipCtx.steps > maxLinearSteps {
				t.Fatalf("12x10 clipPath fanout DAG steps = %d, want <= %d (O(V+E))",
					clipCtx.steps, maxLinearSteps)
			}
			// Re-rendering with the same clipCtx must hit the top-level memo in a single step.
			stepsBeforeRepeat := clipCtx.steps
			dstRepeat := image.NewAlpha(image.Rect(0, 0, 24, 24))
			renderGroupTemplate(dstRepeat, &v.root, vpMat, 1.0, &tcRender)
			if delta := clipCtx.steps - stepsBeforeRepeat; delta != 1 {
				t.Fatalf("repeat top-level render took %d clip steps, want 1 (memo hit)", delta)
			}
			if !bytes.Equal(dst.Pix, dstRepeat.Pix) {
				t.Fatal("cached repeat render pixels diverged from initial render")
			}

			m := v.RasterizeTemplate(24, 24, false)
			if !bytes.Equal(dst.Pix, m.Pix) {
				t.Fatal("measured renderGroupTemplate pixels diverged from RasterizeTemplate")
			}
			// Intersection of [4..20, 4..20] and [0..13, 0..24] => [4..13, 4..20].
			if m.AlphaAt(8, 12).A != 255 || m.AlphaAt(2, 12).A != 0 || m.AlphaAt(16, 12).A != 0 {
				t.Fatalf("unexpected fanout mask pixels: in=%d left=%d right=%d",
					m.AlphaAt(8, 12).A, m.AlphaAt(2, 12).A, m.AlphaAt(16, 12).A)
			}
		})
	}

	// 2. Shared diamond DAG (each level references c_{k-1} twice via parent & child group):
	// compile-time clipCache shares *compiledClip pointers so raster memo turns 2^7 into O(V).
	const (
		diamondLevels   = 7
		diamondSiblings = 5
	)
	var diamond strings.Builder
	diamond.WriteString(`<svg viewBox="0 0 24 24"><defs><clipPath id="c0"><rect x="4" y="4" width="16" height="16"/></clipPath>`)
	for i := 1; i <= diamondLevels; i++ {
		fmt.Fprintf(&diamond, `<clipPath id="c%d" clip-path="url(#c%d)"><g clip-path="url(#c%d)"><rect x="2" y="2" width="20" height="20"/></g></clipPath>`, i, i-1, i-1)
	}
	diamond.WriteString(`</defs>`)
	// Reference c7 from multiple sibling rects (5 * 637 < 4096) to exercise top-level memo hits.
	for range diamondSiblings {
		diamond.WriteString(`<rect x="0" y="0" width="24" height="24" fill="black" clip-path="url(#c7)"/>`)
	}
	diamond.WriteString(`</svg>`)

	vDiamond, err := Parse([]byte(diamond.String()))
	if err != nil {
		t.Fatalf("Parse diamond DAG failed: %v", err)
	}
	vpDiamond, ok := vDiamond.ViewBoxTransform(0, 0, 24, 24, false)
	if !ok {
		t.Fatal("ViewBoxTransform diamond DAG failed")
	}
	diamondClipCtx := newClipRasterCtx(defaultMaxClipRasterSteps)
	diamondRender := templateRenderCtx{
		clipCtx: diamondClipCtx,
		budget:  offscreenBudget{limit: defaultMaxOffscreenBytes},
	}
	dstDiamond := image.NewAlpha(image.Rect(0, 0, 24, 24))
	renderGroupTemplate(dstDiamond, &vDiamond.root, vpDiamond, 1.0, &diamondRender)

	wantDiamondNodes := diamondLevels + 1
	// Unmemoized diamond DAG takes 5 * 637 = 3185 steps; memoized takes O(V + siblings) = 34 steps.
	maxDiamondSteps := wantDiamondNodes*4 + diamondSiblings
	if diamondClipCtx.budgetExhausted {
		t.Fatalf("diamond DAG exhausted step budget: steps=%d max=%d",
			diamondClipCtx.steps, diamondClipCtx.maxSteps)
	}
	if len(diamondClipCtx.memo) != wantDiamondNodes {
		t.Fatalf("diamond DAG memo entries = %d, want %d", len(diamondClipCtx.memo), wantDiamondNodes)
	}
	if diamondClipCtx.steps > maxDiamondSteps {
		t.Fatalf("diamond DAG raster steps = %d, want <= %d (unmemoized would be 3185)",
			diamondClipCtx.steps, maxDiamondSteps)
	}

	mDiamond := vDiamond.RasterizeTemplate(24, 24, false)
	if !bytes.Equal(dstDiamond.Pix, mDiamond.Pix) {
		t.Fatal("diamond DAG measured pixels diverged from RasterizeTemplate")
	}
	if mDiamond.AlphaAt(12, 12).A != 255 || mDiamond.AlphaAt(2, 2).A != 0 {
		t.Fatalf("diamond DAG pixels mismatch: in=%d out=%d", mDiamond.AlphaAt(12, 12).A, mDiamond.AlphaAt(2, 2).A)
	}

	// 3. Single-rasterization memo isolation across distinct viewMat and rect, plus nil-result caching.
	sharedClip := vDiamond.root.children[0].clip
	if sharedClip == nil {
		t.Fatal("expected non-nil shared clip")
	}
	rc := newClipRasterCtx(defaultMaxClipRasterSteps)
	m1 := rc.renderClipMask(sharedClip, identityMatrix(), image.Rect(0, 0, 24, 24))
	m1Again := rc.renderClipMask(sharedClip, identityMatrix(), image.Rect(0, 0, 24, 24))
	if m1 == nil || m1 != m1Again {
		t.Fatalf("expected identical cached mask pointer on same (clip, viewMat, rect)")
	}
	shifted := matrix{1, 0, 0, 1, 10, 0}
	mShifted := rc.renderClipMask(sharedClip, shifted, image.Rect(0, 0, 24, 24))
	if mShifted == nil || mShifted == m1 {
		t.Fatal("different viewMat wrongly reused previous clip mask")
	}
	// Shifted by +10 in x moves [4..20] to [14..30]: x=6 is outside, x=18 is inside.
	if mShifted.AlphaAt(6, 12).A != 0 || mShifted.AlphaAt(18, 12).A != 255 {
		t.Fatalf("shifted memo mask wrong: x6=%d x18=%d", mShifted.AlphaAt(6, 12).A, mShifted.AlphaAt(18, 12).A)
	}
	// Different rect must not reuse cached mask.
	subRect := image.Rect(4, 4, 14, 14)
	mRect := rc.renderClipMask(sharedClip, identityMatrix(), subRect)
	if mRect == nil || mRect.Rect != image.Rect(0, 0, 10, 10) || mRect.AlphaAt(5, 5).A != 255 {
		t.Fatalf("different rect produced wrong mask: %v", mRect)
	}
	// Off-screen empty clip caches nil result cleanly.
	offScreen := matrix{1, 0, 0, 1, 100, 100}
	if got := rc.renderClipMask(sharedClip, offScreen, image.Rect(0, 0, 24, 24)); got != nil {
		t.Fatalf("off-screen clip = %v, want nil", got)
	}
	if got := rc.renderClipMask(sharedClip, offScreen, image.Rect(0, 0, 24, 24)); got != nil {
		t.Fatalf("cached nil off-screen clip = %v, want nil", got)
	}
}

func TestClipPathGroupUnionBeforeIntersectionAntialiasing(t *testing.T) {
	// Verify CSS/SVG union-before-intersection semantics: (union(s_i)) & sub,
	// NOT union(s_i & sub).
	// Each of 10 overlapping child rects spans [0..10.5, 0..20], giving ~0.5 coverage
	// on pixel column x=10. Sub-clip spans [0..20, 0..10.5], giving ~0.5 coverage on
	// pixel row y=10.
	// Correct union-before-intersection at (10, 10): union <= 255, intersected with
	// sub(~128) MUST NOT exceed sub's own edge coverage (~128).
	// The old flattened intersection-then-union produced (0.25) blended 10 times => ~241!
	var grpSrc strings.Builder
	grpSrc.WriteString(`<svg viewBox="0 0 20 20"><defs>`)
	grpSrc.WriteString(`<clipPath id="sub"><rect x="0" y="0" width="20" height="10.5"/></clipPath>`)
	grpSrc.WriteString(`<clipPath id="grp"><g clip-path="url(#sub)">`)
	for range 10 {
		grpSrc.WriteString(`<rect x="0" y="0" width="10.5" height="20"/>`)
	}
	grpSrc.WriteString(`</g></clipPath></defs>`)
	grpSrc.WriteString(`<rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#grp)"/>`)
	grpSrc.WriteString(`</svg>`)

	vGrp, err := Parse([]byte(grpSrc.String()))
	if err != nil {
		t.Fatalf("Parse grp failed: %v", err)
	}
	mGrp := vGrp.RasterizeTemplate(20, 20, false)

	// Reference SVG with explicit sub coverage at row y=10 (full rect [0..20, 0..10.5]).
	subOnlyRef, err := Parse([]byte(`<svg viewBox="0 0 20 20"><rect x="0" y="0" width="20" height="10.5" fill="black"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	mSubRef := subOnlyRef.RasterizeTemplate(20, 20, false)
	subEdgeAlpha := mSubRef.AlphaAt(10, 10).A
	if subEdgeAlpha < 120 || subEdgeAlpha > 136 {
		t.Fatalf("expected sub edge alpha ~128, got %d", subEdgeAlpha)
	}
	gotEdge := mGrp.AlphaAt(10, 10).A
	if gotEdge > subEdgeAlpha {
		t.Fatalf("group union-before-intersection violated monotonicity bound: got %d > subEdge %d (old bug leaked ~241)", gotEdge, subEdgeAlpha)
	}
	if gotEdge < 115 {
		t.Fatalf("expected combined antialiased edge ~%d, got %d", subEdgeAlpha, gotEdge)
	}

	// Exact parity check with 2 overlapping shapes inside <g>, <use>, and <symbol> vs manual
	// union-then-intersect reference.
	for _, kind := range []string{"g", "use", "symbol"} {
		t.Run(kind, func(t *testing.T) {
			var body string
			switch kind {
			case "g":
				body = `<clipPath id="c"><g clip-path="url(#sub)"><rect x="0" y="0" width="10.5" height="20"/><rect x="0" y="0" width="10.5" height="20"/></g></clipPath>`
			case "use":
				body = `<g id="pair"><rect x="0" y="0" width="10.5" height="20"/><rect x="0" y="0" width="10.5" height="20"/></g><clipPath id="c"><use href="#pair" clip-path="url(#sub)"/></clipPath>`
			case "symbol":
				body = `<symbol id="sym" viewBox="0 0 20 20" clip-path="url(#sub)"><rect x="0" y="0" width="10.5" height="20"/><rect x="0" y="0" width="10.5" height="20"/></symbol><clipPath id="c"><use href="#sym" width="20" height="20"/></clipPath>`
			}
			doc := fmt.Sprintf(`<svg viewBox="0 0 20 20"><defs><clipPath id="sub"><rect x="0" y="0" width="20" height="10.5"/></clipPath>%s</defs><rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#c)"/></svg>`, body)
			v, err := Parse([]byte(doc))
			if err != nil {
				t.Fatalf("Parse %s failed: %v", kind, err)
			}
			m := v.RasterizeTemplate(20, 20, false)

			// Reference: clipPath #c0 with the two rects, intersected via clip-path="url(#sub)" on clipPath.
			refDoc := `<svg viewBox="0 0 20 20"><defs><clipPath id="sub"><rect x="0" y="0" width="20" height="10.5"/></clipPath><clipPath id="c" clip-path="url(#sub)"><rect x="0" y="0" width="10.5" height="20"/><rect x="0" y="0" width="10.5" height="20"/></clipPath></defs><rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#c)"/></svg>`
			vRef, err := Parse([]byte(refDoc))
			if err != nil {
				t.Fatal(err)
			}
			mRef := vRef.RasterizeTemplate(20, 20, false)
			for y := range 20 {
				for x := range 20 {
					if g, w := m.AlphaAt(x, y).A, mRef.AlphaAt(x, y).A; g != w {
						t.Fatalf("%s pixel (%d,%d) = %d, want %d (union-before-intersection)", kind, x, y, g, w)
					}
				}
			}
		})
	}
}

func TestClipPathRasterBudgetBoundariesCapAndCapPlusOne(t *testing.T) {
	// 1. End-to-end exact cap (8192) vs cap+1 (8193) through ParseWithOptions + RasterizeTemplate.
	// Single <clipPath> entry (1 step) + N <rect> clipShapes (N steps) => 1 + N total steps.
	buildBudgetSVG := func(numShapes int) []byte {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 10 10"><defs><clipPath id="c">`)
		for range numShapes {
			b.WriteString(`<rect x="0" y="0" width="10" height="10"/>`)
		}
		b.WriteString(`</clipPath></defs><rect x="0" y="0" width="10" height="10" fill="black" clip-path="url(#c)"/></svg>`)
		return []byte(b.String())
	}
	opts := Options{MaxBytes: 2 << 20, MaxElements: 32768}

	vCap, err := ParseWithOptions(buildBudgetSVG(defaultMaxClipRasterSteps-1), opts)
	if err != nil {
		t.Fatalf("Parse cap failed: %v", err)
	}
	if mCap := vCap.RasterizeTemplate(10, 10, false); mCap.AlphaAt(5, 5).A != 255 {
		t.Fatalf("exact clip raster step cap (%d) alpha = %d, want 255", defaultMaxClipRasterSteps, mCap.AlphaAt(5, 5).A)
	}

	vOver, err := ParseWithOptions(buildBudgetSVG(defaultMaxClipRasterSteps), opts)
	if err != nil {
		t.Fatalf("Parse cap+1 failed: %v", err)
	}
	if mOver := vOver.RasterizeTemplate(10, 10, false); mOver.AlphaAt(5, 5).A != 0 {
		t.Fatalf("clip raster step cap+1 (%d) alpha = %d, want 0 (clipped on budget exhaustion)", defaultMaxClipRasterSteps+1, mOver.AlphaAt(5, 5).A)
	}

	// 2. Budget exhaustion across nested group, parent clip, memo hits, and pre-exhausted ctx.
	nestedDoc := `<svg viewBox="0 0 10 10"><defs>
  <clipPath id="p"><rect x="0" y="0" width="10" height="10"/></clipPath>
  <clipPath id="sub"><rect x="0" y="0" width="10" height="10"/></clipPath>
  <clipPath id="c" clip-path="url(#p)"><g clip-path="url(#sub)"><rect x="0" y="0" width="10" height="10"/></g></clipPath>
</defs><rect x="0" y="0" width="10" height="10" fill="black" clip-path="url(#c)"/></svg>`
	vNested, err := Parse([]byte(nestedDoc))
	if err != nil {
		t.Fatal(err)
	}
	clipNode := vNested.root.children[0].clip
	fullRect := image.Rect(0, 0, 10, 10)
	// Exact steps needed for c(1) -> group(1) -> shape(1) + sub(1+1) + p(1+1) = 7 steps.
	// Test every budget 1..6 fails cleanly and 7 succeeds.
	for budget := 1; budget <= 6; budget++ {
		rc := newClipRasterCtx(budget)
		if got := rc.renderClipMask(clipNode, identityMatrix(), fullRect); got != nil || !rc.budgetExhausted {
			t.Fatalf("budget=%d got=(%v, exhausted=%v), want (nil, true)", budget, got, rc.budgetExhausted)
		}
		// Subsequent call on already-exhausted ctx short-circuits immediately.
		if got := rc.renderClipMask(clipNode, identityMatrix(), fullRect); got != nil {
			t.Fatalf("exhausted ctx did not short-circuit")
		}
	}
	rcOK := newClipRasterCtx(7)
	if got := rcOK.renderClipMask(clipNode, identityMatrix(), fullRect); got == nil || got.AlphaAt(5, 5).A != 255 {
		t.Fatalf("exact nested budget=7 failed: %v", got)
	}
	// Repeat hit on exact budget=8: 7 steps for first eval + 1 step for memo hit = 8 passes; 9th fails if maxSteps=8.
	rcHit := newClipRasterCtx(8)
	if got := rcHit.renderClipMask(clipNode, identityMatrix(), fullRect); got == nil {
		t.Fatal("initial eval with budget=8 failed")
	}
	if got := rcHit.renderClipMask(clipNode, identityMatrix(), fullRect); got == nil {
		t.Fatal("memo hit step=8 failed")
	}
	if got := rcHit.renderClipMask(clipNode, identityMatrix(), fullRect); got != nil || !rcHit.budgetExhausted {
		t.Fatal("memo hit step=9 > budget=8 did not exhaust")
	}

	// 3. Compile-time clipCache safety fallbacks: cyclic <use>/<clipPath> and limit boundaries
	// must NOT be bypassed by clipCache hits.
	cycleAfterCache := `<svg viewBox="0 0 10 10"><defs>
  <g id="u1"><rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/></g>
  <clipPath id="c1"><use href="#u1"/></clipPath>
</defs>
  <rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/>
  <use href="#u1"/>
</svg>`
	if _, err := Parse([]byte(cycleAfterCache)); !errors.Is(err, ErrInvalidSVG) {
		t.Fatalf("cached clip with later cyclic <use> err = %v, want ErrInvalidSVG", err)
	}

	// Second identical clip-path reference crossing MaxElements and MaxDepth must fail accurately.
	twoSameClips := []byte(`<svg viewBox="0 0 10 10"><defs><clipPath id="c"><rect width="5" height="5"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c)"/><g><rect width="10" height="10" clip-path="url(#c)"/></g></svg>`)
	// Raw: 7 + first #c (2) + second #c (2) = 11 elements; max depth = 5 (<svg> -> <g> -> <rect> -> <clipPath> -> <rect>).
	if _, err := ParseWithOptions(twoSameClips, Options{MaxElements: 11, MaxDepth: 5}); err != nil {
		t.Fatalf("twoSameClips exact bounds failed: %v", err)
	}
	if _, err := ParseWithOptions(twoSameClips, Options{MaxElements: 10}); !errors.Is(err, ErrElementLimit) {
		t.Fatalf("twoSameClips MaxElements=10 err = %v, want ErrElementLimit", err)
	}
	if _, err := ParseWithOptions(twoSameClips, Options{MaxDepth: 4}); !errors.Is(err, ErrDepthLimit) {
		t.Fatalf("twoSameClips MaxDepth=4 err = %v, want ErrDepthLimit", err)
	}

	// Second identical clip-path reference crossing MaxPathCommands must also fall back cleanly.
	twoSamePathClips := []byte(`<svg viewBox="0 0 10 10"><defs><clipPath id="c"><path d="M0 0 L10 0 L10 10 Z"/></clipPath></defs><rect width="10" height="10" clip-path="url(#c)"/><rect width="10" height="10" clip-path="url(#c)"/></svg>`)
	if _, err := ParseWithOptions(twoSamePathClips, Options{MaxPathCommands: 8}); err != nil {
		t.Fatalf("twoSamePathClips exact MaxPathCommands=8 failed: %v", err)
	}
	if _, err := ParseWithOptions(twoSamePathClips, Options{MaxPathCommands: 7}); !errors.Is(err, ErrPathLimit) {
		t.Fatalf("twoSamePathClips MaxPathCommands=7 err = %v, want ErrPathLimit", err)
	}

	// Empty parent clip on clipPath, offscreen parentMask == nil, and defensive helper checks.
	emptyParentClip := []byte(`<svg viewBox="0 0 10 10"><defs><clipPath id="e"/><clipPath id="c" clip-path="url(#e)"><rect width="10" height="10"/></clipPath><clipPath id="off"><rect x="100" y="100" width="10" height="10"/></clipPath><clipPath id="with-off" clip-path="url(#off)"><rect width="10" height="10"/></clipPath></defs><rect width="10" height="10" fill="black" clip-path="url(#c)"/><rect width="10" height="10" fill="black" clip-path="url(#with-off)"/></svg>`)
	vOff, err := Parse(emptyParentClip)
	if err != nil {
		t.Fatalf("Parse emptyParent/offscreen failed: %v", err)
	}
	if mOff := vOff.RasterizeTemplate(10, 10, false); mOff.AlphaAt(5, 5).A != 0 {
		t.Fatalf("empty/offscreen parent clip leaked pixel: %d", mOff.AlphaAt(5, 5).A)
	}
	rcDef := newClipRasterCtx(0)
	if rcDef.maxSteps != defaultMaxClipRasterSteps {
		t.Fatalf("default maxSteps = %d, want %d", rcDef.maxSteps, defaultMaxClipRasterSteps)
	}
	if got := rcDef.renderClipMask(clipNode, matrix{math.NaN(), 0, 0, 1, 0, 0}, fullRect); got != nil {
		t.Fatalf("NaN viewMat did not return nil")
	}
	if cloneAlphaMask(nil) != nil {
		t.Fatalf("cloneAlphaMask(nil) != nil")
	}
}

func TestNestedSVGAndSymbolViewportOverflowAndSlice(t *testing.T) {
	// 1. Default overflow:hidden clips nested <svg>, stroke outset, and preserveAspectRatio="... slice".
	src := `<svg viewBox="0 0 160 120">
  <defs>
    <!-- Symbol with slice: 10x10 mapped to 20x40 => scale=4, x overflows [-10..30], clipped to [0..20] -->
    <symbol id="sym-slice" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice">
      <rect x="0" y="0" width="10" height="10" fill="black"/>
    </symbol>
    <!-- Symbol without viewBox overflowing its 20x20 viewport -->
    <symbol id="sym-novb">
      <rect x="-10" y="-10" width="40" height="40" fill="black"/>
    </symbol>
    <!-- Symbol with explicit overflow="visible" -->
    <symbol id="sym-visible" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice" overflow="visible">
      <rect x="0" y="0" width="10" height="10" fill="black"/>
    </symbol>
    <!-- Symbol with overflow="inherit" inheriting from <use> -->
    <symbol id="sym-inh" viewBox="0 0 10 10" overflow="inherit">
      <rect x="-5" y="-5" width="20" height="20" fill="black"/>
    </symbol>
    <clipPath id="diag-clip">
      <rect x="10" y="70" width="30" height="30"/>
    </clipPath>
    <!-- Symbol inside clipPath: default overflow:hidden clips outer margin -->
    <symbol id="clip-sym-overflow" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <clipPath id="cp-with-sym">
      <use href="#clip-sym-overflow" x="60" y="70" width="20" height="40"/>
    </clipPath>
  </defs>

  <style>
    .css-visible { overflow: visible; }
  </style>

  <!-- A. Nested <svg> default overflow:hidden with overflowing rect & thick stroke -->
  <svg x="10" y="10" width="20" height="20">
    <rect x="-5" y="-5" width="30" height="30" fill="black"/>
    <line x1="2" y1="2" x2="18" y2="2" stroke="black" stroke-width="10"/>
  </svg>

  <!-- B. Nested <svg> with preserveAspectRatio="xMidYMid slice":
       10x10 into 40x20 => scale=4, y maps [-10..30], clipped to [10..50, 10..30] -->
  <svg x="40" y="10" width="40" height="20" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice">
    <rect x="0" y="0" width="10" height="10" fill="black"/>
  </svg>

  <!-- C. <use href="#sym-slice"> at (90, 10) size 20x40 => clipped to [90..110, 10..50] -->
  <use href="#sym-slice" x="90" y="10" width="20" height="40"/>

  <!-- D. <use href="#sym-novb"> at (120, 10) size 20x20 => clipped to [120..140, 10..30] -->
  <use href="#sym-novb" x="120" y="10" width="20" height="20"/>

  <!-- E. overflow="visible" on nested <svg> (inline style & CSS class) and <symbol> -->
  <svg x="10" y="45" width="10" height="10" viewBox="0 0 10 10" style="overflow: visible">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>
  <use href="#sym-visible" x="40" y="45" width="10" height="20"/>

  <!-- F. Parent <g overflow="visible"> does NOT leak into child <svg> unless overflow="inherit" -->
  <g overflow="visible">
    <svg x="70" y="45" width="10" height="10">
      <rect x="-5" y="0" width="20" height="10" fill="black"/>
    </svg>
    <svg x="95" y="45" width="10" height="10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </svg>
    <use href="#sym-inh" x="125" y="45" width="10" height="10"/>
  </g>

  <!-- G. Nested <svg> combining viewport clip and explicit clip-path -->
  <svg x="0" y="60" width="25" height="25" clip-path="url(#diag-clip)" class="css-visible" overflow="hidden">
    <rect x="0" y="0" width="30" height="30" fill="black"/>
  </svg>

  <!-- H. <clipPath> containing <use href="#symbol"> with slice overflow:hidden -->
  <rect x="50" y="65" width="40" height="50" fill="black" clip-path="url(#cp-with-sym)"/>
</svg>`

	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(160, 120, false)

	// A. Nested <svg> [10..30, 10..30].
	if m.AlphaAt(20, 20).A != 255 || m.AlphaAt(5, 20).A != 0 || m.AlphaAt(35, 20).A != 0 ||
		m.AlphaAt(20, 5).A != 0 || m.AlphaAt(20, 35).A != 0 {
		t.Fatalf("nested <svg> overflow:hidden mismatch: in=%d L=%d R=%d T=%d B=%d",
			m.AlphaAt(20, 20).A, m.AlphaAt(5, 20).A, m.AlphaAt(35, 20).A, m.AlphaAt(20, 5).A, m.AlphaAt(20, 35).A)
	}
	// B. Nested <svg slice> [40..80, 10..30].
	if m.AlphaAt(60, 20).A != 255 || m.AlphaAt(60, 5).A != 0 || m.AlphaAt(60, 35).A != 0 {
		t.Fatalf("nested <svg slice> clip mismatch: in=%d T=%d B=%d",
			m.AlphaAt(60, 20).A, m.AlphaAt(60, 5).A, m.AlphaAt(60, 35).A)
	}
	// C. <symbol slice> [90..110, 10..50].
	if m.AlphaAt(100, 30).A != 255 || m.AlphaAt(85, 30).A != 0 || m.AlphaAt(115, 30).A != 0 {
		t.Fatalf("<symbol slice> clip mismatch: in=%d L=%d R=%d",
			m.AlphaAt(100, 30).A, m.AlphaAt(85, 30).A, m.AlphaAt(115, 30).A)
	}
	// D. <symbol novb> [120..140, 10..30].
	if m.AlphaAt(130, 20).A != 255 || m.AlphaAt(115, 20).A != 0 || m.AlphaAt(145, 20).A != 0 {
		t.Fatalf("<symbol novb> clip mismatch: in=%d L=%d R=%d",
			m.AlphaAt(130, 20).A, m.AlphaAt(115, 20).A, m.AlphaAt(145, 20).A)
	}
	// E. overflow="visible" allows extension outside viewport.
	if m.AlphaAt(25, 50).A != 255 {
		t.Fatalf("inline style overflow:visible clipped: (25,50)=%d", m.AlphaAt(25, 50).A)
	}
	if m.AlphaAt(37, 55).A != 255 || m.AlphaAt(53, 55).A != 255 {
		t.Fatalf("<symbol overflow=visible slice> clipped: L=%d R=%d", m.AlphaAt(37, 55).A, m.AlphaAt(53, 55).A)
	}
	// F. Parent overflow=visible does NOT leak without inherit; inherit DOES follow parent.
	if m.AlphaAt(67, 50).A != 0 || m.AlphaAt(75, 50).A != 255 {
		t.Fatalf("uninherited child <svg> leaked: out=%d in=%d", m.AlphaAt(67, 50).A, m.AlphaAt(75, 50).A)
	}
	if m.AlphaAt(110, 50).A != 255 {
		t.Fatalf("nested <svg overflow=inherit> failed to inherit visible: %d", m.AlphaAt(110, 50).A)
	}
	if m.AlphaAt(122, 50).A != 255 || m.AlphaAt(138, 50).A != 255 {
		t.Fatalf("<symbol overflow=inherit> failed to inherit visible: L=%d R=%d", m.AlphaAt(122, 50).A, m.AlphaAt(138, 50).A)
	}
	// G. CSS class .css-visible beats presentation overflow="hidden" -> viewport [0..25, 60..85] does NOT clip x/y if visible,
	// Wait: here .css-visible has higher specificity than presentation attr, so viewport is visible and only #diag-clip [10..40, 70..100] clips!
	// Wait: #diag-clip is [10..40, 70..100] and rect is [0..30, 60..90] -> intersection is [10..30, 70..90]!
	// So (28, 75) is OUTSIDE viewport width 25, INSIDE #diag-clip => visible (255) proves CSS .css-visible beat presentation overflow="hidden"!
	if m.AlphaAt(28, 75).A != 255 || m.AlphaAt(5, 75).A != 0 {
		t.Fatalf("CSS overflow:visible + clip-path intersection mismatch: (28,75)=%d (5,75)=%d",
			m.AlphaAt(28, 75).A, m.AlphaAt(5, 75).A)
	}
	// H. <symbol slice> inside <clipPath>: [60..80, 70..110], sliced x outside [60..80] clipped out!
	if m.AlphaAt(70, 90).A != 255 || m.AlphaAt(55, 90).A != 0 || m.AlphaAt(85, 90).A != 0 {
		t.Fatalf("<clipPath><use symbol slice></clipPath> mismatch: in=%d L=%d R=%d",
			m.AlphaAt(70, 90).A, m.AlphaAt(55, 90).A, m.AlphaAt(85, 90).A)
	}

	// Verify RTL mirroring and overflow="auto"/"scroll"/"bogus" handling in non-overlapping regions.
	rtlDoc := `<svg viewBox="0 0 40 20">
  <svg x="0" y="0" width="10" height="8" overflow="scroll">
    <rect x="0" y="0" width="18" height="8" fill="black"/>
  </svg>
  <svg x="0" y="10" width="8" height="8" overflow="auto">
    <rect x="0" y="0" width="15" height="8" fill="black"/>
  </svg>
  <svg x="20" y="0" width="5" height="8" overflow="bogus">
    <rect x="0" y="0" width="12" height="8" fill="black"/>
  </svg>
</svg>`
	vRTL, err := Parse([]byte(rtlDoc))
	if err != nil {
		t.Fatal(err)
	}
	mRTL := vRTL.RasterizeTemplate(40, 20, true)
	// First svg [0..10, 0..8] mirrored => [30..40, 0..8]; overflow="scroll" clips (25, 4)=0, (35, 4)=255.
	// Second svg [0..8, 10..18] mirrored with rect w=15 => [25..40, 10..18]; overflow="auto" keeps (28, 14)=255.
	// Third svg [20..25, 0..8] mirrored => [15..20, 0..8]; overflow="bogus" defaults to hidden so (10, 4)=0, (17, 4)=255.
	if mRTL.AlphaAt(35, 4).A != 255 || mRTL.AlphaAt(25, 4).A != 0 ||
		mRTL.AlphaAt(28, 14).A != 255 || mRTL.AlphaAt(17, 4).A != 255 || mRTL.AlphaAt(10, 4).A != 0 {
		t.Fatalf("RTL/overflow modes mismatch: scroll=(%d,%d) auto=%d bogus=(%d,%d)",
			mRTL.AlphaAt(35, 4).A, mRTL.AlphaAt(25, 4).A, mRTL.AlphaAt(28, 14).A, mRTL.AlphaAt(17, 4).A, mRTL.AlphaAt(10, 4).A)
	}

	// <clipPath> containing <use href="#sym" overflow="visible"> releases viewport clip inside clipPath,
	// while empty <symbol> inside <clipPath> leaves clip empty.
	clipSymVis := `<svg viewBox="0 0 20 20">
  <defs>
    <symbol id="s-vis" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice" overflow="visible">
      <rect x="0" y="0" width="10" height="10"/>
    </symbol>
    <symbol id="s-empty" viewBox="0 0 10 10"/>
    <clipPath id="c-vis">
      <use href="#s-vis" x="5" y="0" width="5" height="10"/>
      <use href="#s-empty" x="0" y="0" width="10" height="10"/>
    </clipPath>
  </defs>
  <rect x="0" y="0" width="20" height="20" fill="black" clip-path="url(#c-vis)"/>
</svg>`
	vCSV, err := Parse([]byte(clipSymVis))
	if err != nil {
		t.Fatal(err)
	}
	mCSV := vCSV.RasterizeTemplate(20, 20, false)
	// s-vis 10x10 into 5x10 slice -> scale=1, width=10 centered at x=[2.5..12.5]; overflow="visible" lets x=3 be 255.
	if mCSV.AlphaAt(3, 5).A != 255 || mCSV.AlphaAt(7, 5).A != 255 || mCSV.AlphaAt(15, 5).A != 0 {
		t.Fatalf("<clipPath><use symbol overflow=visible> mismatch: x3=%d x7=%d x15=%d",
			mCSV.AlphaAt(3, 5).A, mCSV.AlphaAt(7, 5).A, mCSV.AlphaAt(15, 5).A)
	}
}

func TestClipMemoSharedFlagAndMaxMemoBytesBoundaries(t *testing.T) {
	// 1. One-shot viewportClipRect has shared==false and never enters rc.memo,
	//    while its parent <clipPath> has shared==true and caches normally.
	vpDoc := `<svg viewBox="0 0 20 20">
  <defs><clipPath id="cp"><rect x="2" y="2" width="16" height="16"/></clipPath></defs>
  <svg x="0" y="0" width="10" height="10"><rect x="-4" y="-4" width="20" height="20" fill="black"/></svg>
  <svg x="5" y="5" width="10" height="10" clip-path="url(#cp)"><rect x="0" y="0" width="20" height="20" fill="black"/></svg>
</svg>`
	vVP, err := Parse([]byte(vpDoc))
	if err != nil {
		t.Fatalf("Parse vpDoc failed: %v", err)
	}
	vpOnlyClip := vVP.root.children[0].clip
	vpWithParentClip := vVP.root.children[1].clip
	if vpOnlyClip == nil || vpOnlyClip.shared {
		t.Fatalf("viewport-only clip = %+v, want non-nil shared=false", vpOnlyClip)
	}
	if vpWithParentClip == nil || vpWithParentClip.shared || vpWithParentClip.parent == nil || !vpWithParentClip.parent.shared {
		t.Fatalf("viewport+clipPath flags mismatch: outer=%+v parent=%+v", vpWithParentClip, vpWithParentClip.parent)
	}
	rcVP := newClipRasterCtx(defaultMaxClipRasterSteps)
	full20 := image.Rect(0, 0, 20, 20)
	mVPOnly := rcVP.renderClipMask(vpOnlyClip, identityMatrix(), full20)
	if mVPOnly == nil || mVPOnly.AlphaAt(5, 5).A != 255 || mVPOnly.AlphaAt(15, 5).A != 0 {
		t.Fatalf("viewport-only mask mismatch: %v", mVPOnly)
	}
	if len(rcVP.memo) != 0 || rcVP.memoBytes != 0 {
		t.Fatalf("non-shared viewportClipRect entered memo: entries=%d bytes=%d", len(rcVP.memo), rcVP.memoBytes)
	}
	mVPWithParent := rcVP.renderClipMask(vpWithParentClip, identityMatrix(), full20)
	if mVPWithParent == nil || mVPWithParent.AlphaAt(10, 10).A != 255 || mVPWithParent.AlphaAt(1, 1).A != 0 {
		t.Fatalf("viewport+clipPath mask mismatch: %v", mVPWithParent)
	}
	// Only the shared parent <clipPath> should be cached (1 entry, 400 bytes).
	if len(rcVP.memo) != 1 || rcVP.memoBytes != 20*20 {
		t.Fatalf("expected only shared parent in memo: entries=%d bytes=%d", len(rcVP.memo), rcVP.memoBytes)
	}

	// Verify many nested <svg> viewports keep rc.memo empty end-to-end.
	var manyVP strings.Builder
	manyVP.WriteString(`<svg viewBox="0 0 20 20">`)
	for i := range 20 {
		fmt.Fprintf(&manyVP, `<svg x="%d" y="0" width="2" height="10"><rect x="0" y="0" width="5" height="10" fill="black"/></svg>`, i)
	}
	manyVP.WriteString(`</svg>`)
	vManyVP, err := Parse([]byte(manyVP.String()))
	if err != nil {
		t.Fatalf("Parse manyVP failed: %v", err)
	}
	dstMany := image.NewAlpha(full20)
	clipCtxMany := newClipRasterCtx(defaultMaxClipRasterSteps)
	tcMany := templateRenderCtx{clipCtx: clipCtxMany}
	renderGroupTemplate(dstMany, &vManyVP.root, identityMatrix(), 1.0, &tcMany)
	if len(clipCtxMany.memo) != 0 || clipCtxMany.memoBytes != 0 || dstMany.AlphaAt(10, 5).A != 255 {
		t.Fatalf("many nested <svg> leaked into memo or failed render: entries=%d bytes=%d px=%d",
			len(clipCtxMany.memo), clipCtxMany.memoBytes, dstMany.AlphaAt(10, 5).A)
	}

	// 2. maxMemoBytes exact cap, cap+1 (cap-1 budget forcing slow path), and single-mask over-cap.
	twoClipsDoc := `<svg viewBox="0 0 10 10">
  <defs>
    <clipPath id="c1"><rect x="0" y="0" width="5" height="10"/></clipPath>
    <clipPath id="c2"><rect x="5" y="0" width="5" height="10"/></clipPath>
  </defs>
  <rect x="0" y="0" width="10" height="10" fill="black" clip-path="url(#c1)"/>
  <rect x="0" y="0" width="10" height="10" fill="black" clip-path="url(#c2)"/>
</svg>`
	vTwo, err := Parse([]byte(twoClipsDoc))
	if err != nil {
		t.Fatalf("Parse twoClipsDoc failed: %v", err)
	}
	c1 := vTwo.root.children[0].clip
	c2 := vTwo.root.children[1].clip
	if !c1.shared || !c2.shared {
		t.Fatalf("expected <clipPath> clips to be shared: c1=%v c2=%v", c1.shared, c2.shared)
	}
	rect10 := image.Rect(0, 0, 10, 10)
	const singleMaskBytes = 10 * 10 // 100 bytes per 10x10 alpha mask

	// 2a. Exact cap (200 bytes = 2 masks): both c1 and c2 cache and return identical pointers on repeat.
	rcCap := newClipRasterCtxWithLimits(defaultMaxClipRasterSteps, 2*singleMaskBytes)
	m1 := rcCap.renderClipMask(c1, identityMatrix(), rect10)
	m2 := rcCap.renderClipMask(c2, identityMatrix(), rect10)
	if m1 == nil || m2 == nil || rcCap.memoBytes != 2*singleMaskBytes || len(rcCap.memo) != 2 {
		t.Fatalf("exact cap state mismatch: m1=%v m2=%v bytes=%d entries=%d", m1 != nil, m2 != nil, rcCap.memoBytes, len(rcCap.memo))
	}
	if rcCap.renderClipMask(c1, identityMatrix(), rect10) != m1 || rcCap.renderClipMask(c2, identityMatrix(), rect10) != m2 {
		t.Fatalf("exact cap failed to hit memo for both clips")
	}

	// 2b. cap+1 overflow (budget = 2*singleMaskBytes - 1 = 199): c1 caches (100 B), c2 exceeds budget (200 > 199),
	//     safely degrades to uncached evaluation without failing rendering.
	rcOver := newClipRasterCtxWithLimits(defaultMaxClipRasterSteps, 2*singleMaskBytes-1)
	m1Over := rcOver.renderClipMask(c1, identityMatrix(), rect10)
	m2OverFirst := rcOver.renderClipMask(c2, identityMatrix(), rect10)
	if m1Over == nil || m2OverFirst == nil {
		t.Fatalf("over-cap degraded unexpectedly to nil: m1=%v m2=%v", m1Over, m2OverFirst)
	}
	if m2OverFirst.AlphaAt(7, 5).A != 255 || m2OverFirst.AlphaAt(2, 5).A != 0 {
		t.Fatalf("uncached degraded c2 mask pixels wrong: in=%d out=%d", m2OverFirst.AlphaAt(7, 5).A, m2OverFirst.AlphaAt(2, 5).A)
	}
	if rcOver.memoBytes != singleMaskBytes || len(rcOver.memo) != 1 {
		t.Fatalf("over-cap memo exceeded limit: bytes=%d entries=%d, want 100 and 1", rcOver.memoBytes, len(rcOver.memo))
	}
	// Repeat c1 hits cache; repeat c2 recomputes (distinct pointer) and still renders identically.
	if rcOver.renderClipMask(c1, identityMatrix(), rect10) != m1Over {
		t.Fatalf("c1 should still hit memo")
	}
	m2OverSecond := rcOver.renderClipMask(c2, identityMatrix(), rect10)
	if m2OverSecond == nil || m2OverSecond == m2OverFirst || m2OverSecond.AlphaAt(7, 5).A != 255 {
		t.Fatalf("c2 degraded recompute mismatch: samePtr=%v px=%d", m2OverSecond == m2OverFirst, m2OverSecond.AlphaAt(7, 5).A)
	}
	if rcOver.memoBytes != singleMaskBytes || len(rcOver.memo) != 1 {
		t.Fatalf("over-cap memo grew on repeat: bytes=%d entries=%d", rcOver.memoBytes, len(rcOver.memo))
	}

	// 2c. Single tight-bounded mask (6x10 = 60 B with 1px AA pad) larger than
	//     maxMemoBytes (budget = 59 < 60): skips memo cleanly and renders full scene.
	rcSmall := newClipRasterCtxWithLimits(defaultMaxClipRasterSteps, 6*10-1)
	dstSmall := image.NewAlpha(rect10)
	tcSmall := templateRenderCtx{clipCtx: rcSmall}
	renderGroupTemplate(dstSmall, &vTwo.root, identityMatrix(), 1.0, &tcSmall)
	if rcSmall.memoBytes != 0 || len(rcSmall.memo) != 0 {
		t.Fatalf("single-mask over-cap entered memo: bytes=%d entries=%d", rcSmall.memoBytes, len(rcSmall.memo))
	}
	if dstSmall.AlphaAt(2, 5).A != 255 || dstSmall.AlphaAt(7, 5).A != 255 {
		t.Fatalf("single-mask over-cap disrupted valid rendering: left=%d right=%d",
			dstSmall.AlphaAt(2, 5).A, dstSmall.AlphaAt(7, 5).A)
	}

	// 2d. Defensive storeMemo / defaults checks (nil memo, duplicate key, zero limits).
	rcDefaults := newClipRasterCtxWithLimits(0, 0)
	if rcDefaults.maxSteps != defaultMaxClipRasterSteps || rcDefaults.maxMemoBytes != defaultMaxClipMemoBytes {
		t.Fatalf("defaults = (%d, %d), want (%d, %d)", rcDefaults.maxSteps, rcDefaults.maxMemoBytes, defaultMaxClipRasterSteps, defaultMaxClipMemoBytes)
	}
	dupKey := clipMaskCacheKey{clip: c1, viewMat: identityMatrix(), rect: rect10}
	rcCap.storeMemo(dupKey, m1)
	if rcCap.memoBytes != 2*singleMaskBytes {
		t.Fatalf("duplicate storeMemo double-counted bytes: %d", rcCap.memoBytes)
	}
	var nilMemoCtx clipRasterCtx
	nilMemoCtx.storeMemo(dupKey, m1)
	if nilMemoCtx.memoBytes != 0 {
		t.Fatalf("nil memo ctx mutated bytes: %d", nilMemoCtx.memoBytes)
	}
}

func TestClipCacheCyclicUseOrderIndependent(t *testing.T) {
	cases := []struct {
		name string
		defs string
		body []string // different reference orders; every order must reject the cycle
	}{
		{
			name: "line_in_use_referencing_clip",
			defs: `<g id="u1">
    <rect x="0" y="0" width="10" height="10"/>
    <line x1="0" y1="0" x2="10" y2="10" stroke="black" clip-path="url(#c1)"/>
  </g>
  <clipPath id="c1"><use href="#u1"/></clipPath>`,
			body: []string{
				`<rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/><use href="#u1"/>`,
				`<use href="#u1"/><rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/>`,
			},
		},
		{
			name: "line_only_empty_cached_clip",
			defs: `<g id="u1">
    <line x1="0" y1="0" x2="10" y2="10" stroke="black" clip-path="url(#c1)"/>
  </g>
  <clipPath id="c1"><use href="#u1"/></clipPath>`,
			body: []string{
				`<rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/><use href="#u1"/>`,
				`<use href="#u1"/><rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/>`,
			},
		},
		{
			name: "nested_svg_in_use_referencing_clip",
			defs: `<g id="u1">
    <rect x="0" y="0" width="10" height="10"/>
    <svg x="0" y="0" width="10" height="10" clip-path="url(#c1)"><rect width="5" height="5"/></svg>
  </g>
  <clipPath id="c1"><use href="#u1"/></clipPath>`,
			body: []string{
				`<rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/><use href="#u1"/>`,
				`<use href="#u1"/><rect x="0" y="0" width="10" height="10" clip-path="url(#c1)"/>`,
			},
		},
		{
			name: "nested_parent_clip_bubbles_cached_use_ids",
			defs: `<g id="u1">
    <rect x="0" y="0" width="10" height="10"/>
    <line x1="0" y1="0" x2="10" y2="10" stroke="black" clip-path="url(#cOuter)"/>
  </g>
  <clipPath id="cInner"><use href="#u1"/></clipPath>
  <clipPath id="cOuter" clip-path="url(#cInner)"><rect x="0" y="0" width="10" height="10"/></clipPath>`,
			body: []string{
				// Warm #cInner first, then #cOuter (hits #cInner cache and must bubble "u1" to #cOuter), then cycle via <use>.
				`<rect width="10" height="10" clip-path="url(#cInner)"/><rect width="10" height="10" clip-path="url(#cOuter)"/><use href="#u1"/>`,
				`<rect width="10" height="10" clip-path="url(#cOuter)"/><use href="#u1"/>`,
				`<use href="#u1"/><rect width="10" height="10" clip-path="url(#cOuter)"/>`,
			},
		},
		{
			name: "nested_group_clip_bubbles_cached_use_ids",
			defs: `<g id="u1">
    <rect x="0" y="0" width="10" height="10"/>
    <line x1="0" y1="0" x2="10" y2="10" stroke="black" clip-path="url(#cOuter)"/>
  </g>
  <clipPath id="cInner"><use href="#u1"/></clipPath>
  <clipPath id="cOuter"><g clip-path="url(#cInner)"><rect x="0" y="0" width="10" height="10"/></g></clipPath>`,
			body: []string{
				`<rect width="10" height="10" clip-path="url(#cInner)"/><rect width="10" height="10" clip-path="url(#cOuter)"/><use href="#u1"/>`,
				`<use href="#u1"/><rect width="10" height="10" clip-path="url(#cOuter)"/>`,
			},
		},
	}

	for _, tc := range cases {
		for idx, body := range tc.body {
			t.Run(fmt.Sprintf("%s/order_%d", tc.name, idx), func(t *testing.T) {
				doc := fmt.Sprintf(`<svg viewBox="0 0 10 10"><defs>%s</defs>%s</svg>`, tc.defs, body)
				if _, err := Parse([]byte(doc)); !errors.Is(err, ErrInvalidSVG) {
					t.Fatalf("Parse err = %v, want ErrInvalidSVG for cyclic <use> through cached <clipPath>", err)
				}
			})
		}
	}

	// Non-cyclic reuse of a cached <clipPath> containing <use href="#shape">, including
	// when invoked from inside a disjoint <use href="#wrapper"> (non-empty disjoint useStack).
	validDoc := `<svg viewBox="0 0 10 10"><defs>
  <rect id="shape" x="0" y="0" width="5" height="10"/>
  <clipPath id="cInner"><use href="#shape"/></clipPath>
  <clipPath id="cOuter" clip-path="url(#cInner)"><rect x="0" y="0" width="10" height="10"/></clipPath>
  <g id="wrapper"><rect width="10" height="10" fill="black" clip-path="url(#cOuter)"/></g>
</defs>
  <rect width="10" height="10" fill="black" clip-path="url(#cInner)"/>
  <rect width="10" height="10" fill="black" clip-path="url(#cOuter)"/>
  <use href="#wrapper"/>
  <use href="#shape" fill="black"/>
</svg>`
	vValid, err := Parse([]byte(validDoc))
	if err != nil {
		t.Fatalf("valid non-cyclic reuse failed: %v", err)
	}
	if m := vValid.RasterizeTemplate(10, 10, false); m.AlphaAt(2, 5).A != 255 || m.AlphaAt(7, 5).A != 0 {
		t.Fatalf("valid non-cyclic reuse pixels mismatch: in=%d out=%d", m.AlphaAt(2, 5).A, m.AlphaAt(7, 5).A)
	}
}

func TestOverflowNonInheritedResetAndPropagation(t *testing.T) {
	// Test matrix on 160x100 canvas (each cell is separated so overflows never collide):
	// Row 1 (y=5..15): <g> inheritance reset vs explicit overflow="inherit"
	// Row 2 (y=35..45): intermediate <svg> reset, root <svg> default vs <g> reset
	// Row 3 (y=65..75): <use> expanding <symbol overflow="inherit"> and <svg overflow="inherit">
	doc := `<svg viewBox="0 0 160 100">
  <defs>
    <symbol id="sym-inh" viewBox="0 0 10 10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </symbol>
    <svg id="svg-inh" width="10" height="10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </svg>
    <clipPath id="cp-sym-default">
      <use href="#sym-inh" x="120" y="65" width="10" height="10"/>
    </clipPath>
    <clipPath id="cp-sym-hidden">
      <use href="#sym-inh" x="120" y="82" width="10" height="10" overflow="hidden"/>
    </clipPath>
  </defs>

  <!-- 1A. <g overflow="hidden"> -> unstyled <g> (resets to visible!) -> <svg overflow="inherit"> => VISIBLE (x=24 is 255) -->
  <g overflow="hidden">
    <g>
      <svg x="10" y="5" width="10" height="10" overflow="inherit">
        <rect x="0" y="0" width="18" height="10" fill="black"/>
      </svg>
    </g>
  </g>

  <!-- 1B. <g overflow="hidden"> -> <g overflow="inherit"> -> <svg overflow="inherit"> => HIDDEN (x=54 is 0) -->
  <g overflow="hidden">
    <g overflow="inherit">
      <svg x="40" y="5" width="10" height="10" overflow="inherit">
        <rect x="0" y="0" width="18" height="10" fill="black"/>
      </svg>
    </g>
  </g>

  <!-- 1C. <g overflow="visible"> -> <svg overflow="inherit"> => VISIBLE (x=84 is 255) -->
  <g overflow="visible">
    <svg x="70" y="5" width="10" height="10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </svg>
  </g>

  <!-- 1D. <g overflow="visible"> -> intermediate <svg> (resets to hidden!) -> child <svg overflow="inherit"> => HIDDEN (x=114 is 0) -->
  <g overflow="visible">
    <svg x="100" y="5" width="30" height="20">
      <svg x="0" y="0" width="10" height="10" overflow="inherit">
        <rect x="0" y="0" width="18" height="10" fill="black"/>
      </svg>
    </svg>
  </g>

  <!-- 2A. Root <svg> (default hidden) -> direct child <svg overflow="inherit"> => HIDDEN (x=24 is 0) -->
  <svg x="10" y="35" width="10" height="10" overflow="inherit">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>

  <!-- 2B. Root <svg> (default hidden) -> unstyled <g> (resets to visible!) -> <svg overflow="inherit"> => VISIBLE (x=54 is 255) -->
  <g>
    <svg x="40" y="35" width="10" height="10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </svg>
  </g>

  <!-- 2C. Root <svg> (default hidden) -> <g overflow="inherit"> -> <svg overflow="inherit"> => HIDDEN (x=84 is 0) -->
  <g overflow="inherit">
    <svg x="70" y="35" width="10" height="10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </svg>
  </g>

  <!-- 3A. <g overflow="hidden"> -> unstyled <use href="#sym-inh"> (<use> resets to visible) => VISIBLE (x=24 is 255) -->
  <g overflow="hidden">
    <use href="#sym-inh" x="10" y="65" width="10" height="10"/>
  </g>

  <!-- 3B. <g overflow="hidden"> -> <use overflow="inherit" href="#sym-inh"> => HIDDEN (x=54 is 0) -->
  <g overflow="hidden">
    <use href="#sym-inh" x="40" y="65" width="10" height="10" overflow="inherit"/>
  </g>

  <!-- 3C. <g overflow="hidden"> -> unstyled <use href="#svg-inh"> => VISIBLE (x=84 is 255) -->
  <g overflow="hidden">
    <use href="#svg-inh" x="70" y="65"/>
  </g>

  <!-- 3D. <g overflow="hidden"> -> <use overflow="inherit" href="#svg-inh"> => HIDDEN (x=104 is 0) -->
  <g overflow="hidden">
    <use href="#svg-inh" x="90" y="65" overflow="inherit"/>
  </g>

  <!-- 3E/3F. <clipPath> containing <use href="#sym-inh"> without/with overflow="hidden" -->
  <rect x="120" y="65" width="20" height="10" fill="black" clip-path="url(#cp-sym-default)"/>
  <rect x="120" y="82" width="20" height="10" fill="black" clip-path="url(#cp-sym-hidden)"/>
</svg>`

	v, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	m := v.RasterizeTemplate(160, 100, false)

	check := func(label string, xIn, xOut, y int, wantOverflow uint8) {
		t.Helper()
		if gotIn := m.AlphaAt(xIn, y).A; gotIn != 255 {
			t.Fatalf("%s interior (%d,%d) = %d, want 255", label, xIn, y, gotIn)
		}
		if gotOut := m.AlphaAt(xOut, y).A; gotOut != wantOverflow {
			t.Fatalf("%s overflow (%d,%d) = %d, want %d", label, xOut, y, gotOut, wantOverflow)
		}
	}

	check("1A_g_hidden_g_reset_svg_inherit", 15, 24, 10, 255)
	check("1B_g_hidden_g_inherit_svg_inherit", 45, 54, 10, 0)
	check("1C_g_visible_svg_inherit", 75, 84, 10, 255)
	check("1D_g_visible_svg_default_svg_inherit", 105, 114, 10, 0)
	check("2A_root_default_direct_svg_inherit", 15, 24, 40, 0)
	check("2B_root_default_g_reset_svg_inherit", 45, 54, 40, 255)
	check("2C_root_default_g_inherit_svg_inherit", 75, 84, 40, 0)
	check("3A_g_hidden_use_reset_sym_inherit", 15, 24, 70, 255)
	check("3B_g_hidden_use_inherit_sym_inherit", 45, 54, 70, 0)
	check("3C_g_hidden_use_reset_svg_inherit", 75, 84, 70, 255)
	check("3D_g_hidden_use_inherit_svg_inherit", 95, 104, 70, 0)
	check("3E_clip_use_reset_sym_inherit", 125, 134, 70, 255)
	check("3F_clip_use_hidden_sym_inherit", 125, 134, 87, 0)

	// Root <svg overflow="visible"> propagates only to direct overflow="inherit",
	// while an unstyled nested <svg> still defaults to hidden.
	rootVisDoc := `<svg viewBox="0 0 60 20" overflow="visible">
  <svg x="0" y="0" width="10" height="10" overflow="inherit">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>
  <svg x="30" y="0" width="10" height="10">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>
</svg>`
	vRV, err := Parse([]byte(rootVisDoc))
	if err != nil {
		t.Fatalf("Parse rootVisDoc failed: %v", err)
	}
	mRV := vRV.RasterizeTemplate(60, 20, false)
	if mRV.AlphaAt(14, 5).A != 255 || mRV.AlphaAt(44, 5).A != 0 {
		t.Fatalf("root overflow=visible propagation mismatch: inherit=%d default=%d",
			mRV.AlphaAt(14, 5).A, mRV.AlphaAt(44, 5).A)
	}

	// CSS initial value of overflow is visible (false), so root <svg overflow="inherit">
	// and <clipPath overflow="inherit"> both resolve to visible while unstyled <svg>
	// still defaults to hidden per SVG UA stylesheet.
	rootInhDoc := `<svg viewBox="0 0 60 30" overflow="inherit">
  <defs>
    <symbol id="sym-inh2" viewBox="0 0 10 10" overflow="inherit">
      <rect x="0" y="0" width="18" height="10" fill="black"/>
    </symbol>
    <clipPath id="cp-inh" overflow="inherit">
      <use href="#sym-inh2" x="0" y="15" width="10" height="10" overflow="inherit"/>
    </clipPath>
  </defs>
  <svg x="0" y="0" width="10" height="10" overflow="inherit">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>
  <svg x="30" y="0" width="10" height="10">
    <rect x="0" y="0" width="18" height="10" fill="black"/>
  </svg>
  <rect x="0" y="15" width="20" height="10" fill="black" clip-path="url(#cp-inh)"/>
</svg>`
	vRI, err := Parse([]byte(rootInhDoc))
	if err != nil {
		t.Fatalf("Parse rootInhDoc failed: %v", err)
	}
	mRI := vRI.RasterizeTemplate(60, 30, false)
	if mRI.AlphaAt(14, 5).A != 255 || mRI.AlphaAt(44, 5).A != 0 || mRI.AlphaAt(14, 20).A != 255 {
		t.Fatalf("root/clipPath overflow=inherit CSS initial visible mismatch: childInh=%d childDef=%d clipInh=%d",
			mRI.AlphaAt(14, 5).A, mRI.AlphaAt(44, 5).A, mRI.AlphaAt(14, 20).A)
	}
}

func BenchmarkSVGParseLucide(b *testing.B) {
	lucide := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/></svg>`)
	b.ReportAllocs()
	for b.Loop() {
		v, err := Parse(lucide)
		if err != nil || v == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSVGParseDefsUseClipStyle(b *testing.B) {
	complexSVG := []byte(`<svg viewBox="0 0 24 24">
  <style>.s{fill:currentColor;stroke:none}.c{clip-path:url(#cp)}</style>
  <defs>
    <clipPath id="cp"><circle cx="12" cy="12" r="10"/></clipPath>
    <path id="p" d="M2 2h20v20H2z"/>
  </defs>
  <use href="#p" class="s c"/>
</svg>`)
	b.ReportAllocs()
	for b.Loop() {
		v, err := Parse(complexSVG)
		if err != nil || v == nil {
			b.Fatal(err)
		}
	}
}

// TestSVGStage2StrokeMatchesExactAndDistance verifies representative SVG
// primitives (including dashes, arcs, curves, caps, joins and fill+stroke)
// through both stroke geometry vs 16x16 distance at tol=0.02 and the production
// tol=0.25 RasterizeTemplate pipeline against exact analytic nonzero y-slabs,
// measuring strictly edge/mismatching pixels consistently with internal/paint.
func TestSVGStage2StrokeMatchesExactAndDistance(t *testing.T) {
	segDist := func(p, a, b paint.Pt) float64 {
		dx, dy := b.X-a.X, b.Y-a.Y
		t0 := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			t0 = max(0, min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l))
		}
		return math.Hypot(p.X-a.X-t0*dx, p.Y-a.Y-t0*dy)
	}
	sampledDist := func(cs []paint.Contour, hw float64, w, h, n int) []float64 {
		in := make([]bool, w*n*h*n)
		eachSeg := func(a, b paint.Pt) {
			x0 := max(0, int(math.Floor((min(a.X, b.X)-hw)*float64(n))))
			x1 := min(w*n, int(math.Ceil((max(a.X, b.X)+hw)*float64(n))))
			y0 := max(0, int(math.Floor((min(a.Y, b.Y)-hw)*float64(n))))
			y1 := min(h*n, int(math.Ceil((max(a.Y, b.Y)+hw)*float64(n))))
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					p := paint.Pt{X: (float64(sx) + 0.5) / float64(n), Y: (float64(sy) + 0.5) / float64(n)}
					if segDist(p, a, b) <= hw {
						in[sy*w*n+sx] = true
					}
				}
			}
		}
		for _, c := range cs {
			for i := 1; i < len(c.Pts); i++ {
				eachSeg(c.Pts[i-1], c.Pts[i])
			}
			if len(c.Pts) == 1 {
				eachSeg(c.Pts[0], c.Pts[0])
			}
			if c.Closed && len(c.Pts) > 1 {
				eachSeg(c.Pts[len(c.Pts)-1], c.Pts[0])
			}
		}
		out := make([]float64, w*h)
		inv := 255.0 / float64(n*n)
		for sy := range h * n {
			for sx := range w * n {
				if in[sy*w*n+sx] {
					out[(sy/n)*w+sx/n] += inv
				}
			}
		}
		return out
	}

	type slabEdge struct {
		x0, y0, x1, y1 float64
		dir            int
	}
	xAt := func(e slabEdge, y float64) float64 {
		if y <= e.y0 {
			return e.x0
		}
		if y >= e.y1 {
			return e.x1
		}
		return e.x0 + (y-e.y0)/(e.y1-e.y0)*(e.x1-e.x0)
	}
	exactYSlab := func(s *paint.Shape, w, h int) []float64 {
		cov := make([]float64, w*h)
		if s == nil {
			return cov
		}
		var edges []slabEdge
		for k := range s.Polygons() {
			poly := s.Polygon(k)
			if len(poly) < 2 {
				continue
			}
			prev := poly[len(poly)-1]
			for _, cur := range poly {
				a, b := prev, cur
				prev = cur
				if a.Y == b.Y || math.IsNaN(a.X) || math.IsNaN(a.Y) || math.IsNaN(b.X) || math.IsNaN(b.Y) {
					continue
				}
				dir := 1
				if a.Y > b.Y {
					a, b, dir = b, a, -1
				}
				if b.Y <= 0 || a.Y >= float64(h) {
					continue
				}
				edges = append(edges, slabEdge{a.X, a.Y, b.X, b.Y, dir})
			}
		}
		rowDiff := make([]float64, w+2)
		type activeSeg struct {
			xTop, xBot, xMid float64
			dir              int
		}
		var active []slabEdge
		var ys []float64
		var slab []activeSeg
		for row := range h {
			fy, fy1 := float64(row), float64(row+1)
			active = active[:0]
			for _, e := range edges {
				if e.y0 < fy1 && e.y1 > fy {
					active = append(active, e)
				}
			}
			if len(active) < 2 {
				continue
			}
			ys = append(ys[:0], fy, fy1)
			for _, e := range active {
				if e.y0 > fy && e.y0 < fy1 {
					ys = append(ys, e.y0)
				}
				if e.y1 > fy && e.y1 < fy1 {
					ys = append(ys, e.y1)
				}
			}
			for i := 0; i < len(active); i++ {
				for j := i + 1; j < len(active); j++ {
					lo := max(fy, max(active[i].y0, active[j].y0))
					hi := min(fy1, min(active[i].y1, active[j].y1))
					if !(lo < hi) {
						continue
					}
					dlo := xAt(active[i], lo) - xAt(active[j], lo)
					dhi := xAt(active[i], hi) - xAt(active[j], hi)
					if (dlo < 0 && dhi > 0) || (dlo > 0 && dhi < 0) {
						yInt := lo + (hi-lo)*dlo/(dlo-dhi)
						if yInt > fy && yInt < fy1 {
							ys = append(ys, yInt)
						}
					}
				}
			}
			addExactEdge := func(dy, x0, x1, dir float64) {
				sdy := dir * dy
				xLo, xHi := x0, x1
				if xLo > xHi {
					xLo, xHi = xHi, xLo
				}
				fw := float64(w)
				if xHi <= 0 {
					rowDiff[0] += sdy
					return
				}
				if xLo >= fw {
					return
				}
				if xHi-xLo <= 1e-15 {
					xm := 0.5 * (xLo + xHi)
					if xm <= 0 {
						rowDiff[0] += sdy
					} else if xm < fw {
						ix := int(math.Floor(xm))
						area := sdy * (float64(ix+1) - xm)
						rowDiff[ix] += area
						rowDiff[ix+1] += sdy - area
					}
					return
				}
				sDydx := sdy / (xHi - xLo)
				cx0 := xLo
				if cx0 < 0 {
					rowDiff[0] += sDydx * (0 - cx0)
					cx0 = 0
				}
				cx1 := min(xHi, fw)
				for ix := int(math.Floor(cx0)); float64(ix) < cx1 && ix < w; ix++ {
					px0, px1 := max(cx0, float64(ix)), min(cx1, float64(ix+1))
					subDy := sDydx * (px1 - px0)
					area := subDy * (float64(ix+1) - 0.5*(px0+px1))
					rowDiff[ix] += area
					rowDiff[ix+1] += subDy - area
				}
			}
			slices.Sort(ys)
			clear(rowDiff)
			for k := 0; k+1 < len(ys); k++ {
				sa, sb := ys[k], ys[k+1]
				if sb <= sa {
					continue
				}
				dy := sb - sa
				ym := 0.5 * (sa + sb)
				slab = slab[:0]
				for _, e := range active {
					if e.y0 <= sa && e.y1 >= sb {
						slab = append(slab, activeSeg{xAt(e, sa), xAt(e, sb), xAt(e, ym), e.dir})
					}
				}
				slices.SortFunc(slab, func(a, b activeSeg) int {
					if a.xMid < b.xMid {
						return -1
					}
					if a.xMid > b.xMid {
						return 1
					}
					return 0
				})
				wind := 0
				var left activeSeg
				for _, e := range slab {
					prevW := wind
					wind += e.dir
					if prevW == 0 && wind != 0 {
						left = e
					} else if prevW != 0 && wind == 0 {
						addExactEdge(dy, left.xTop, left.xBot, 1)
						addExactEdge(dy, e.xTop, e.xBot, -1)
					}
				}
			}
			acc := 0.0
			for x := range w {
				acc += rowDiff[x]
				cov[row*w+x] = max(0, min(1, acc)) * 255
			}
		}
		return cov
	}
	// edgeError matches internal/paint's edgeError: excludes matching solid 0/255 pixels.
	svgEdgeError := func(got *image.Alpha, want []float64, w, h int) (mean, worst float64, n int) {
		var sum float64
		for y := range h {
			for x := range w {
				wv := want[y*w+x]
				gv := float64(got.AlphaAt(x, y).A)
				if (gv == 0 && wv == 0) || (gv == 255 && wv == 255) {
					continue
				}
				d := math.Abs(gv - wv)
				sum += d
				if d > worst {
					worst = d
				}
				n++
			}
		}
		if n > 0 {
			mean = sum / float64(n)
		}
		return mean, worst, n
	}
	overCompose := func(dst, src []float64, opacity float64) {
		for i := range dst {
			a := dst[i] / 255.0
			b := (src[i] / 255.0) * opacity
			dst[i] = (a + b*(1-a)) * 255.0
		}
	}

	lucide := `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/></svg>`
	arcsAndCurves := `<svg viewBox="0 0 32 32">
  <path d="M4,20 Q10,14 16,20 T28,20" fill="none" stroke="black" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>
  <path d="M16 12a6 6 0 0112 0" fill="none" stroke="black" stroke-width="2" stroke-linecap="round"/>
  <path d="M6 26z" stroke="black" stroke-width="4" stroke-linecap="round"/>
  <path d="M26 26A4 4 0 1022 30" fill="none" stroke="black" stroke-width="2" stroke-linecap="round"/>
</svg>`
	roundedShapes := `<svg viewBox="0 0 24 24">
  <g stroke="black" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round">
    <rect x="2" y="2" width="20" height="20" rx="3" ry="3"/>
    <ellipse cx="12" cy="12" rx="8" ry="2"/>
    <circle cx="12" cy="12" r="5"/>
  </g>
</svg>`
	crossStrokes := `<svg viewBox="0 0 24 24">
  <g stroke="black" stroke-width="4" fill="none" stroke-linecap="round" stroke-linejoin="round">
    <line x1="4" y1="12" x2="20" y2="12"/>
    <line x1="12" y1="4" x2="12" y2="20"/>
    <circle cx="12" cy="12" r="6"/>
  </g>
</svg>`
	dashedAndFilled := `<svg viewBox="0 0 24 24">
  <path d="M4,18 L20,18 L12,6 Z" fill="black" fill-opacity="0.6" stroke="black" stroke-width="2" stroke-linejoin="round"/>
  <line x1="3" y1="5" x2="21" y2="5" fill="none" stroke="black" stroke-width="2" stroke-linecap="round" stroke-dasharray="4 2" stroke-dashoffset="1"/>
  <circle cx="12" cy="14" r="5" fill="black" fill-opacity="0.5" stroke="black" stroke-width="2" stroke-linecap="round" stroke-dasharray="3 2"/>
</svg>`
	dashSplit := func(cs []paint.Contour, dash []float64, offset float64) []paint.Contour {
		if len(dash) == 0 {
			return cs
		}
		pat := make([]float64, 0, len(dash)*2)
		var period float64
		for _, d := range dash {
			if d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
				return cs
			}
			pat = append(pat, d)
			period += d
		}
		if len(pat)%2 == 1 {
			pat = append(pat, pat...)
			period *= 2
		}
		if period <= 0 {
			return cs
		}
		var out []paint.Contour
		for _, c := range cs {
			pts := c.Pts
			if len(pts) < 2 {
				continue
			}
			if c.Closed {
				pts = append(slices.Clone(pts), pts[0])
			}
			idx, remain, on := 0, pat[0], true
			if offset != 0 {
				off := math.Mod(offset, period)
				if off < 0 {
					off += period
				}
				for off > 0 {
					if off < pat[idx] {
						remain = pat[idx] - off
						break
					}
					off -= pat[idx]
					on = !on
					idx = (idx + 1) % len(pat)
					remain = pat[idx]
				}
			}
			for pat[idx] == 0 {
				on = !on
				idx = (idx + 1) % len(pat)
				remain = pat[idx]
			}
			var cur []paint.Pt
			for i := 0; i+1 < len(pts); i++ {
				a, b := pts[i], pts[i+1]
				seg := math.Hypot(b.X-a.X, b.Y-a.Y)
				if seg == 0 {
					continue
				}
				pos := 0.0
				for pos < seg {
					step := min(remain, seg-pos)
					p0 := paint.Pt{X: a.X + (b.X-a.X)*(pos/seg), Y: a.Y + (b.Y-a.Y)*(pos/seg)}
					p1 := paint.Pt{X: a.X + (b.X-a.X)*((pos+step)/seg), Y: a.Y + (b.Y-a.Y)*((pos+step)/seg)}
					if on {
						if len(cur) == 0 {
							cur = append(cur, p0)
						}
						cur = append(cur, p1)
					} else if len(cur) >= 2 {
						out = append(out, paint.Contour{Pts: cur})
						cur = nil
					}
					pos += step
					remain -= step
					if remain <= 1e-12 {
						if len(cur) >= 2 {
							out = append(out, paint.Contour{Pts: cur})
							cur = nil
						}
						on = !on
						idx = (idx + 1) % len(pat)
						for pat[idx] == 0 {
							on = !on
							idx = (idx + 1) % len(pat)
						}
						remain = pat[idx]
					}
				}
			}
			if len(cur) >= 2 {
				out = append(out, paint.Contour{Pts: cur})
			}
		}
		return out
	}

	type leafEntry struct {
		leaf    *shapeLeaf
		opacity float64
	}
	var collect func(n *renderNode, opacity float64, out *[]leafEntry)
	collect = func(n *renderNode, opacity float64, out *[]leafEntry) {
		eff := opacity * n.opacity
		if eff <= 0 {
			return
		}
		if n.leaf != nil {
			*out = append(*out, leafEntry{n.leaf, eff})
		}
		for _, ch := range n.children {
			collect(ch, eff, out)
		}
	}

	for _, tc := range []struct {
		name string
		src  string
		size int
	}{
		{"lucide-24", lucide, 24},
		{"lucide-48", lucide, 48},
		{"arcsAndCurves-64", arcsAndCurves, 64},
		{"roundedShapes-48", roundedShapes, 48},
		{"crossStrokes-24", crossStrokes, 24},
		{"dashedAndFilled-24", dashedAndFilled, 24},
		{"dashedAndFilled-48", dashedAndFilled, 48},
	} {
		v, err := Parse([]byte(tc.src))
		if err != nil {
			t.Fatal(err)
		}
		vpMat, _ := v.ViewBoxTransform(0, 0, float64(tc.size), float64(tc.size), false)
		var leaves []leafEntry
		collect(&v.root, 1.0, &leaves)

		// Check 1: tol=0.02 vs 16x16 centerline distance reference (strictly edge pixels).
		refDist := make([]float64, tc.size*tc.size)
		gotDist := image.NewAlpha(image.Rect(0, 0, tc.size, tc.size))
		// Check 2: production RasterizeTemplate (tol=0.25) vs exact analytic y-slab of each leaf contour.
		refExact25 := make([]float64, tc.size*tc.size)
		rect := image.Rect(0, 0, tc.size, tc.size)
		for _, entry := range leaves {
			leaf := entry.leaf
			m := vpMat.mul(leaf.mat)
			if leaf.hasFill && entry.opacity*leaf.fillOpacity > 0 {
				pFill := leaf.geom.toPaintPath(m, false)
				if csFill02, ok := paint.Flatten(pFill, paint.Transform{Scale: 1}, 0.02); ok && len(csFill02) > 0 {
					shFill02 := paint.FillShapeWithRule(csFill02, leaf.fillRule)
					paint.BlendCoverage(gotDist, shFill02, gotDist.Rect, entry.opacity*leaf.fillOpacity)
					overCompose(refDist, exactYSlab(shFill02, tc.size, tc.size), entry.opacity*leaf.fillOpacity)
				}
				if csFill, ok := paint.Flatten(pFill, paint.Transform{Scale: 1}, 0.25); ok && len(csFill) > 0 {
					shFill := paint.FillShapeWithRule(csFill, leaf.fillRule)
					overCompose(refExact25, exactYSlab(shFill, tc.size, tc.size), entry.opacity*leaf.fillOpacity)
				}
			}
			if !leaf.hasStroke || entry.opacity*leaf.strokeOpacity <= 0 {
				continue
			}
			scale, _ := m.uniformScale()
			p := leaf.geom.toPaintPath(m, true)
			csFine, _ := paint.Flatten(p, paint.Transform{Scale: 1}, 0.002)
			var dash02 []float64
			if len(leaf.strokeDash) > 0 {
				dash02 = make([]float64, len(leaf.strokeDash))
				for i, d := range leaf.strokeDash {
					dash02[i] = d * scale
				}
			}
			csRef := dashSplit(csFine, dash02, leaf.strokeDashOffset*scale)
			dist := sampledDist(csRef, leaf.strokeWidth*scale/2, tc.size, tc.size, 16)
			overCompose(refDist, dist, entry.opacity*leaf.strokeOpacity)

			cs02, _ := paint.Flatten(p, paint.Transform{Scale: 1}, 0.02)
			sh02 := paint.Stroke(cs02, paint.StrokeStyle{
				Width:      leaf.strokeWidth * scale,
				Cap:        leaf.strokeCap,
				Join:       leaf.strokeJoin,
				Dash:       dash02,
				DashOffset: leaf.strokeDashOffset * scale,
				MiterLimit: leaf.strokeMiterLimit,
			}, 0.02)
			paint.BlendCoverage(gotDist, sh02, gotDist.Rect, entry.opacity*leaf.strokeOpacity)

			if sh25 := strokeShape(&leaf.geom, leaf, m, rect); sh25 != nil && sh25.Polygons() > 0 {
				overCompose(refExact25, exactYSlab(sh25, tc.size, tc.size), entry.opacity*leaf.strokeOpacity)
			}
		}

		meanD, worstD, nD := svgEdgeError(gotDist, refDist, tc.size, tc.size)
		t.Logf("%-18s (tol=0.02 vs distance): edges=%d mean=%.2f/255 max=%.2f/255", tc.name, nD, meanD, worstD)
		if meanD > 3 || worstD > 40 {
			t.Errorf("%s distance error mean=%.2f max=%.2f exceeds (3, 40)", tc.name, meanD, worstD)
		}

		tmpl := v.RasterizeTemplate(tc.size, tc.size, false)
		if tmpl == nil {
			t.Fatalf("%s RasterizeTemplate returned nil", tc.name)
		}
		mean25, worst25, n25 := svgEdgeError(tmpl, refExact25, tc.size, tc.size)
		t.Logf("%-18s (prod tol=0.25 vs exact y-slab): edges=%d mean=%.2f/255 max=%.2f/255", tc.name, n25, mean25, worst25)
		if mean25 > 3 || worst25 > 40 {
			t.Errorf("%s RasterizeTemplate y-slab error mean=%.2f max=%.2f exceeds (3, 40)", tc.name, mean25, worst25)
		}
	}
}

func TestArcNearlyCoincidentEndpoints(t *testing.T) {
	for _, large := range []int{0, 1} {
		for _, sweep := range []int{0, 1} {
			for exp := 3; exp <= 12; exp++ {
				end := 32 + math.Pow10(-exp)
				d := fmt.Sprintf("M16 32 A16 16 0 %d %d 16 %g Z", large, sweep, end)
				g, _, err := parsePathDataCount(d, 8)
				if err != nil || len(g.ops) != 3+3*large || g.ops[1] != opCubic || g.args[len(g.args)-1] != end {
					t.Fatalf("%s: ops=%v args=%v err=%v", d, g.ops, g.args, err)
				}
				// The two large arcs have centers at x=0 and x=32.
				v, err := Parse([]byte(`<svg viewBox="-16 0 64 64"><path d="` + d + `"/></svg>`))
				if err != nil {
					t.Fatal(err)
				}
				m := v.RasterizeTemplate(64, 64, false)
				if a, b := m.AlphaAt(16+sweep*32, 32).A, m.AlphaAt(48-sweep*32, 32).A; int(a) != 255*large || b != 0 {
					t.Fatalf("%s: near and opposite center alpha = %d, %d", d, a, b)
				}
			}
		}
	}
	for _, r := range [][2]float64{{0, 16}, {16, 0}} {
		var g geometry
		appendArcCubic(&g, 16, 32, r[0], r[1], 0, true, true, 16, 33)
		if !slices.Equal(g.ops, []pathOp{opLine}) || !slices.Equal(g.args, []float64{16, 33}) {
			t.Fatalf("zero radius: %+v", g)
		}
	}
	var g geometry
	appendArcCubic(&g, 16, 32, 16, 16, 0, true, true, 16, 32)
	if !g.empty() {
		t.Fatalf("coincident endpoints: %+v", g)
	}
}

// A short diagonal with square caps must form a diamond. In full-image
// float32 coordinates both endpoints would round to the very same point.
func shortStrokeVector(t *testing.T, size int) (*Vector, image.Rectangle) {
	t.Helper()
	x := 20
	if size >= 512 {
		x = 505 // The right tip crosses the offscreen tile seam.
	}
	src := fmt.Sprintf(`<svg viewBox="0 0 %[1]d %[1]d">
	<g opacity=".5"><rect width="1" height="1"/>
	<path d="M%[2]d.25 20.25 L%[2]d.2500008 20.2500008" fill="none" stroke="red" stroke-width="12" stroke-linecap="square"/>
	</g></svg>`, size, x)
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return v, image.Rect(x-4, 16, size, 32)
}

func TestShortStrokeTemplateRegion(t *testing.T) {
	for _, size := range []int{32, 512, 513} {
		v, r := shortStrokeVector(t, size)
		full := v.RasterizeTemplate(size, size, false)
		part := v.RasterizeTemplateRegion(size, size, false, r)
		if part.Rect != r.Sub(r.Min) {
			t.Fatalf("region bounds = %v", part.Rect)
		}
		for y := range r.Dy() {
			for x := range r.Dx() {
				a, b := full.AlphaAt(x+r.Min.X, y+r.Min.Y).A, part.AlphaAt(x, y).A
				if a != b {
					t.Fatalf("size %d at (%d,%d) full=%d region=%d", size, x, y, a, b)
				}
			}
		}
		if a, b := part.AlphaAt(4, 11).A, part.AlphaAt(9, 9).A; a != 128 || b != 0 {
			t.Fatalf("size %d diamond tip=%d corner=%d", size, a, b)
		}
	}
}

func TestLargeViewBoxOrigin(t *testing.T) {
	for _, w := range []int{32, 64} {
		// Nonuniform scaling also exercises stroking in SVG user space.
		base, err := Parse([]byte(`<svg viewBox="0 0 32 32" preserveAspectRatio="none"><rect x="4" y="6" width="12" height="18" stroke="red" stroke-width="2"/></svg>`))
		if err != nil {
			t.Fatal(err)
		}
		moved, err := Parse([]byte(`<svg viewBox="1000000003 -1000000007 32 32" preserveAspectRatio="none"><rect x="1000000007" y="-1000000001" width="12" height="18" stroke="red" stroke-width="2"/></svg>`))
		if err != nil {
			t.Fatal(err)
		}
		for _, mirror := range []bool{false, true} {
			if !bytes.Equal(base.RasterizeTemplate(w, 32, mirror).Pix, moved.RasterizeTemplate(w, 32, mirror).Pix) {
				t.Errorf("width=%d mirror=%v: translated viewBox changed template", w, mirror)
			}
			cur := scene.Color{A: 1}
			if !bytes.Equal(base.RasterizeRGBA(w, 32, mirror, cur).Pix, moved.RasterizeRGBA(w, 32, mirror, cur).Pix) {
				t.Errorf("width=%d mirror=%v: translated viewBox changed RGBA", w, mirror)
			}
		}
	}
}

func TestStrokeShapeSharedDashBudget(t *testing.T) {
	var g geometry
	g.moveTo(0, 0)
	g.lineTo(99996, 0)
	g.moveTo(0, 2)
	g.lineTo(5, 2)
	leaf := shapeLeaf{strokeWidth: 1, strokeDash: []float64{1, 1}}
	for _, m := range []matrix{identityMatrix(), {1, 0, 0, 2, 0, 0}} {
		s := strokeShape(&g, &leaf, m, image.Rect(0, 0, 8, 8))
		if s == nil || s.Polygons() != 49999 {
			t.Fatalf("transform %v: second subpath should be solid after the shared dash budget is exceeded", m)
		}
	}
}
