package dev_test

import (
	"bytes"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessScreenshotPrivateRichCoversAllModesAndOverhang(t *testing.T) {
	cases := []struct {
		name  string
		scale float32
		build func(secret string) core.Element
	}{
		{
			name:  "plain-private-rich",
			scale: 1,
			build: func(secret string) core.Element {
				return core.Div().Style(core.NewStyle().Width(240).Height(80).Background(core.RGB(0xf0f4f8)).Padding(8).Build()).Child(
					core.Rich(core.Span(secret).Italic().TextColor(core.RGB(0x112233))).Private().Style(core.NewStyle().Width(200).Build()),
				)
			},
		},
		{
			name:  "boxed-italic-scale15-and-late-link-focus-ring",
			scale: 1.5,
			build: func(secret string) core.Element {
				return core.Div().Style(core.NewStyle().Width(240).Height(100).Background(core.RGB(0xf5f5f5)).Padding(10).Build()).Child(
					core.Rich(
						core.Span(secret).Italic().Background(core.RGB(0xffddcc)).Border(2, core.RGB(0xaa3311)).Padding(3).Link(func(*core.Cx) {}),
					).Private().Style(core.NewStyle().Width(110).Build()).ID("priv-link"),
				)
			},
		},
		{
			name:  "self-opacity-and-rounded-clip",
			scale: 1,
			build: func(secret string) core.Element {
				return core.Div().Style(core.NewStyle().Width(240).Height(90).Background(core.RGB(0x224466)).Padding(10).Build()).Child(
					core.Rich(
						core.Span(secret).Background(core.RGB(0xffee00)).TextColor(core.RGB(0xff00aa)),
					).Private().Style(core.NewStyle().Width(180).Height(40).Opacity(0.3).OverflowHidden().Radius(12).Build()),
				)
			},
		},
		{
			name:  "self-opacity-without-clip",
			scale: 1,
			build: func(secret string) core.Element {
				return core.Div().Style(core.NewStyle().Width(240).Height(90).Background(core.RGB(0x335577)).Padding(10).Build()).Child(
					core.Rich(
						core.Span(secret).TextColor(core.RGB(0x00ff88)),
					).Private().Style(core.NewStyle().Width(180).Height(40).Opacity(0.3).Build()),
				)
			},
		},
		{
			name:  "ancestor-rounded-clip-and-ancestor-opacity-with-upper-sibling",
			scale: 1,
			build: func(secret string) core.Element {
				return core.Column(
					core.Div().Style(core.NewStyle().Width(220).Height(70).Background(core.RGB(0xeeeeee)).OverflowHidden().Radius(10).Opacity(0.3).Padding(8).Build()).Child(
						core.Rich(
							core.Span(secret).Background(core.RGB(0xff4444)).TextColor(core.RGB(0x00ff00)),
						).Private().Style(core.NewStyle().Width(190).Build()),
					),
					core.Div().Style(core.NewStyle().Width(220).Height(20).Background(core.RGB(0x11aa44)).Build()),
				)
			},
		},
		{
			name:  "non-unit-scale2",
			scale: 2,
			build: func(secret string) core.Element {
				return core.Div().Style(core.NewStyle().Width(200).Height(70).Background(core.RGB(0xffffff)).Padding(6).Build()).Child(
					core.Rich(core.Span(secret).Bold().TextColor(core.RGB(0xaa00ff))).Private().Style(core.NewStyle().Width(160).Build()),
				)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runSecret := func(secret string) []byte {
				h := dev.NewHeadless(
					tc.build(secret),
					dev.WithSize(260, 120),
					dev.WithScale(tc.scale),
					dev.WithManualClock(),
					dev.WithVerifyIncremental(true),
				)
				defer h.Close()
				if _, ok := h.Find("priv-link/link0"); ok {
					h.Press(core.KeyTab)
					h.Frame()
					if !h.FocusVisible() {
						t.Fatal("expected priv-link/link0 focused with focusVisible")
					}
					h.Frame()
				}
				img, err := h.ScreenshotRedacted()
				if err != nil {
					t.Fatalf("%s: ScreenshotRedacted failed: %v", tc.name, err)
				}
				return decodePNG(t, img).Pix
			}
			// Identical outer glyphs with completely different interior glyphs verify 0 pixel diff across
			// rounded AA edges, opacity layers, scale=1.5/2 transforms, and late link focus rings.
			pixA := runSecret("S-ALPHA-9999-X")
			pixB := runSecret("S-OMEGA-0000-X")
			if !bytes.Equal(pixA, pixB) {
				t.Fatalf("%s: redacted pixel leak detected between two distinct secrets", tc.name)
			}
		})
	}

	// Scale=2 overhang proof: bold italic negative-InkLeft 'W' secret in bright magenta leaves 0 chromatic pixels.
	hOver := dev.NewHeadless(
		core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(6).Build()).Child(
			core.Rich(core.Span("WWW-SECRET-WWW-ITALIC").Bold().Italic().TextColor(core.RGB(0xff00ff))).Private().Style(core.NewStyle().Width(120).Build()),
		),
		dev.WithSize(260, 120),
		dev.WithScale(2),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer hOver.Close()
	overImg, err := hOver.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("overhang ScreenshotRedacted: %v", err)
	}
	overPix := decodePNG(t, overImg).Pix
	for i := 0; i < len(overPix); i += 4 {
		// Background is pure white and redaction mask is pure black, so every pixel must remain achromatic (R==G==B).
		if overPix[i] != overPix[i+1] || overPix[i+1] != overPix[i+2] {
			t.Fatalf("scale=2 overhang magenta secret leaked colored pixel %v at px %d", overPix[i:i+4], i/4)
		}
	}
}
