package ui

import (
	"math"
	"testing"
)

func TestColorHSVAndHSLConversions(t *testing.T) {
	cases := []struct {
		name    string
		c       Color
		h, s, v float32
		hs, l   float32
	}{
		{"black", Black, 0, 0, 0, 0, 0},
		{"white", White, 0, 0, 1, 0, 1},
		{"gray", RGB(0x808080), 0, 0, float32(128) / 255, 0, float32(128) / 255},
		{"red", RGB(0xff0000), 0, 1, 1, 1, 0.5},
		{"yellow", RGB(0xffff00), 60, 1, 1, 1, 0.5},
		{"green", RGB(0x00ff00), 120, 1, 1, 1, 0.5},
		{"cyan", RGB(0x00ffff), 180, 1, 1, 1, 0.5},
		{"blue", RGB(0x0000ff), 240, 1, 1, 1, 0.5},
		{"magenta", RGB(0xff00ff), 300, 1, 1, 1, 0.5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gh, gs, gv := tc.c.HSV()
			if absDiff(gh, tc.h) > 1e-4 || absDiff(gs, tc.s) > 1e-4 || absDiff(gv, tc.v) > 1e-4 {
				t.Fatalf("HSV() = (%g, %g, %g), want (%g, %g, %g)", gh, gs, gv, tc.h, tc.s, tc.v)
			}
			lh, ls, ll := tc.c.HSL()
			if absDiff(lh, tc.h) > 1e-4 || absDiff(ls, tc.hs) > 1e-4 || absDiff(ll, tc.l) > 1e-4 {
				t.Fatalf("HSL() = (%g, %g, %g), want (%g, %g, %g)", lh, ls, ll, tc.h, tc.hs, tc.l)
			}
			backHSV := HSV(gh, gs, gv)
			if !colorNear(backHSV, tc.c, 1e-5) {
				t.Fatalf("HSV round-trip = %+v, want %+v", backHSV, tc.c)
			}
			backHSL := HSL(lh, ls, ll)
			if !colorNear(backHSL, tc.c, 1e-5) {
				t.Fatalf("HSL round-trip = %+v, want %+v", backHSL, tc.c)
			}
		})
	}
}

func TestColorHSVAndHSLRoundTripGrid(t *testing.T) {
	steps := []uint8{0, 1, 17, 64, 127, 128, 191, 254, 255}
	for _, r := range steps {
		for _, g := range steps {
			for _, b := range steps {
				c := Color{R: float32(r) / 255, G: float32(g) / 255, B: float32(b) / 255, A: 0.42}
				h, s, v := c.HSV()
				if h < 0 || h >= 360 || s < 0 || s > 1 || v < 0 || v > 1 {
					t.Fatalf("out-of-range HSV for %+v: (%g, %g, %g)", c, h, s, v)
				}
				if got := HSVA(h, s, v, c.A); !colorNear(got, c, 1e-5) {
					t.Fatalf("HSVA round-trip failed for %+v: got %+v", c, got)
				}
				lh, ls, ll := c.HSL()
				if lh < 0 || lh >= 360 || ls < 0 || ls > 1 || ll < 0 || ll > 1 {
					t.Fatalf("out-of-range HSL for %+v: (%g, %g, %g)", c, lh, ls, ll)
				}
				if got := HSLA(lh, ls, ll, c.A); !colorNear(got, c, 1e-5) {
					t.Fatalf("HSLA round-trip failed for %+v: got %+v", c, got)
				}
			}
		}
	}
}

func TestColorNormalizationAndNaN(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	if got := HSV(-60, 1, 1); !colorNear(got, RGB(0xff00ff), 1e-5) {
		t.Fatalf("HSV(-60, 1, 1) = %+v", got)
	}
	if got := HSV(720+120, 2, 1.5); !colorNear(got, RGB(0x00ff00), 1e-5) {
		t.Fatalf("HSV(840, 2, 1.5) = %+v", got)
	}
	if got := HSVA(360, -1, 0.5, 2); !colorNear(got, Color{R: 0.5, G: 0.5, B: 0.5, A: 1}, 1e-5) {
		t.Fatalf("HSVA(360, -1, 0.5, 2) = %+v", got)
	}
	if got := HSLA(-1e-8, 1, 0.5, -0.5); !colorNear(got, Color{R: 1, G: 0, B: 0, A: 0}, 1e-5) {
		t.Fatalf("HSLA(-1e-8, 1, 0.5, -0.5) = %+v", got)
	}
	if got := HSVA(nan, nan, nan, nan); got != (Color{}) {
		t.Fatalf("HSVA(NaN...) = %+v, want zero", got)
	}
	if got := HSLA(inf, 1, 0.5, 1); !colorNear(got, RGB(0xff0000), 1e-5) {
		t.Fatalf("HSLA(+Inf, 1, 0.5, 1) = %+v", got)
	}
	if got := HSV(negInf, 0, 1); got != White {
		t.Fatalf("HSV(-Inf, 0, 1) = %+v, want White", got)
	}
	if h, s, v := (Color{R: nan, G: 0.5, B: nan, A: 1}).HSV(); math.IsNaN(float64(h)) || math.IsNaN(float64(s)) || math.IsNaN(float64(v)) {
		t.Fatalf("Color.HSV produced NaN: (%g, %g, %g)", h, s, v)
	}
	if h, s, l := (Color{R: nan, G: 0.5, B: nan, A: 1}).HSL(); math.IsNaN(float64(h)) || math.IsNaN(float64(s)) || math.IsNaN(float64(l)) {
		t.Fatalf("Color.HSL produced NaN: (%g, %g, %g)", h, s, l)
	}
}

func TestColorHexFormattingAndParsing(t *testing.T) {
	if got := RGB(0x2e5ce6).HexString(); got != "#2e5ce6" {
		t.Fatalf("HexString() = %q, want #2e5ce6", got)
	}
	if got := RGBA(0x2e5ce6, 0.5).HexAlphaString(); got != "#2e5ce680" {
		t.Fatalf("HexAlphaString() = %q, want #2e5ce680", got)
	}
	if got := Transparent.HexString(); got != "#000000" {
		t.Fatalf("Transparent.HexString() = %q", got)
	}
	if got := Transparent.HexAlphaString(); got != "#00000000" {
		t.Fatalf("Transparent.HexAlphaString() = %q", got)
	}
	if got := (Color{R: 2, G: -1, B: 0.5, A: 2}).HexAlphaString(); got != "#ff0080ff" {
		t.Fatalf("clamped HexAlphaString() = %q", got)
	}

	// Quantized 8-bit values round-trip cleanly through ParseHex.
	for _, s := range []string{"#000000", "#ffffff", "#2e5ce6", "#123456"} {
		c, err := ParseHex(s)
		if err != nil {
			t.Fatalf("ParseHex(%q): %v", s, err)
		}
		if c.HexString() != s {
			t.Fatalf("round-trip %q -> %q", s, c.HexString())
		}
	}
	for _, s := range []string{"#00000000", "#12345680", "#abcdef01", "#ffffffff"} {
		c, err := ParseHex(s)
		if err != nil {
			t.Fatalf("ParseHex(%q): %v", s, err)
		}
		if c.HexAlphaString() != s {
			t.Fatalf("alpha round-trip %q -> %q", s, c.HexAlphaString())
		}
	}

	for _, bad := range []string{"", "#", "#12", "#1234", "#12345", "#1234567", "#123456789", "#1_23456", "#+12345", "#zzzzzz", "red"} {
		if _, err := ParseHex(bad); err == nil {
			t.Errorf("ParseHex(%q) succeeded, want error", bad)
		}
	}
}

func colorNear(a, b Color, tol float32) bool {
	return absDiff(a.R, b.R) <= tol && absDiff(a.G, b.G) <= tol && absDiff(a.B, b.B) <= tol && absDiff(a.A, b.A) <= tol
}
