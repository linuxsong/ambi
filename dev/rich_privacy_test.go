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

func TestReadOnlySelectionRedactedPixelsAndTransparentHostRing(t *testing.T) {
	// 1. Mixed [Public A, Private P, Public B] under 0% / 50% / 100% selection of P:
	//    - Public A/B highlights stay visible in ScreenshotRedacted.
	//    - Private P highlight is removed and P's redacted black block stays pixel-identical
	//      across 0%, 50%, and 100% selection (zero side channel).
	renderWithPrivRatio := func(selectA bool, privPct int, selectB bool) (redPix, rawPix []byte) {
		var scopeRef core.Ref
		var trigger func(*core.Cx)
		root := core.Div(
			core.SelectionScope(
				core.Column(
					core.Text("PUBLIC-AAA").ID("pub_a").Style(core.NewStyle().Height(24).Build()),
					core.Text("SECRET-123456").Private().ID("priv_p").Style(core.NewStyle().Height(24).Build()),
					core.Text("PUBLIC-BBB").ID("pub_b").Style(core.NewStyle().Height(24).Build()),
				).ID("mix_scope").Ref(&scopeRef),
			),
			core.Div(core.Text("Go")).ID("btn_go").Focusable(true).OnClick(func(cx *core.Cx) {
				if trigger != nil {
					trigger(cx)
				}
			}),
		).Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(8).Build())

		h := dev.NewHeadless(root, dev.WithSize(260, 140), dev.WithManualClock(), dev.WithVerifyIncremental(true))
		defer h.Close()

		aInfo, err := dev.Inspect(h, "pub_a")
		if err != nil {
			t.Fatalf("Inspect pub_a failed: %v", err)
		}
		pInfo, err := dev.Inspect(h, "priv_p")
		if err != nil {
			t.Fatalf("Inspect priv_p failed: %v", err)
		}
		bInfo, err := dev.Inspect(h, "pub_b")
		if err != nil {
			t.Fatalf("Inspect pub_b failed: %v", err)
		}

		wantText := ""
		wantHasPrivate := false
		if selectA || privPct > 0 || selectB {
			trigger = func(cx *core.Cx) {
				var anc, foc core.TextSelectionBoundary
				switch {
				case selectA && selectB:
					anc = core.TextSelectionBoundary{NodeID: aInfo.NodeID, Offset: 0}
					foc = core.TextSelectionBoundary{NodeID: bInfo.NodeID, Offset: len("PUBLIC-BBB")}
				case privPct == 50:
					anc = core.TextSelectionBoundary{NodeID: pInfo.NodeID, Offset: 0}
					foc = core.TextSelectionBoundary{NodeID: pInfo.NodeID, Offset: 6}
				case privPct == 100:
					anc = core.TextSelectionBoundary{NodeID: pInfo.NodeID, Offset: 0}
					foc = core.TextSelectionBoundary{NodeID: pInfo.NodeID, Offset: len("SECRET-123456")}
				case selectA:
					anc = core.TextSelectionBoundary{NodeID: aInfo.NodeID, Offset: 0}
					foc = core.TextSelectionBoundary{NodeID: aInfo.NodeID, Offset: len("PUBLIC-AAA")}
				}
				scopeRef.SetReadOnlyTextSelection(cx, anc, foc)
			}
			switch {
			case selectA && selectB:
				wantText = "PUBLIC-AAA\nSECRET-123456\nPUBLIC-BBB"
				wantHasPrivate = true
			case privPct == 50:
				wantText = "SECRET"
				wantHasPrivate = true
			case privPct == 100:
				wantText = "SECRET-123456"
				wantHasPrivate = true
			case selectA:
				wantText = "PUBLIC-AAA"
			}
			if err := h.Click("btn_go"); err != nil {
				t.Fatal(err)
			}
			h.Settle()
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected headless errors (selectA=%v privPct=%d selectB=%v): %v", selectA, privPct, selectB, errs)
		}
		snap, ok := h.TextSelection()
		if wantText == "" {
			if ok {
				t.Fatalf("expected no active selection at 0%%, got %+v", snap)
			}
		} else if !ok || snap.PlainText != wantText || snap.HasPrivate != wantHasPrivate {
			t.Fatalf("TextSelection mismatch (selectA=%v privPct=%d selectB=%v): got ok=%v text=%q hasPriv=%v, want text=%q hasPriv=%v",
				selectA, privPct, selectB, ok, snap.PlainText, snap.HasPrivate, wantText, wantHasPrivate)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed (selectA=%v privPct=%d selectB=%v): %v", selectA, privPct, selectB, err)
		}
		redImg, err := h.ScreenshotRedacted()
		if err != nil {
			t.Fatalf("ScreenshotRedacted failed: %v", err)
		}
		rawImg, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot failed: %v", err)
		}
		return decodePNG(t, redImg).Pix, decodePNG(t, rawImg).Pix
	}

	pix0, raw0 := renderWithPrivRatio(false, 0, false)
	pix50, raw50 := renderWithPrivRatio(false, 50, false)
	pix100, raw100 := renderWithPrivRatio(false, 100, false)
	if bytes.Equal(raw0, raw50) || bytes.Equal(raw50, raw100) || bytes.Equal(raw0, raw100) {
		t.Fatal("unredacted Screenshot must differ across 0%/50%/100% private selection (precondition against false green)")
	}
	if !bytes.Equal(pix0, pix50) || !bytes.Equal(pix0, pix100) {
		t.Fatal("private text redacted pixels changed across 0%/50%/100% selection (side channel leak)")
	}

	pixPub, _ := renderWithPrivRatio(true, 0, false)
	if bytes.Equal(pix0, pixPub) {
		t.Fatal("public A selection highlight must remain visible in ScreenshotRedacted")
	}

	pixAll, _ := renderWithPrivRatio(true, 100, true)
	if bytes.Equal(pixPub, pixAll) {
		t.Fatal("public B selection highlight must remain visible in ScreenshotRedacted when spanning A+P+B")
	}

	// 2. Private transparent host focus ring must render in normal Screenshot
	// and be completely masked (0 non-black/white leaked pixels) in ScreenshotRedacted.
	var focusHost func(*core.Cx)
	hPrivHost := dev.NewHeadless(
		core.Column(
			core.Div(
				core.WithID("priv_func_host", core.SelectionScope(
					core.Func(func(*core.Cx) core.Element {
						return core.Column(
							core.Text("SECRET-RING").Style(core.NewStyle().Width(140).Height(22).Build()),
						)
					}),
				)),
			).Private().Style(core.NewStyle().Padding(10).Height(50).Build()),
			core.Div(core.Text("Trigger")).ID("btn_trig").Focusable(true).Style(core.NewStyle().MarginTop(20).Height(24).Build()).OnClick(func(cx *core.Cx) {
				if focusHost != nil {
					focusHost(cx)
				}
			}),
		).Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(10).Build()),
		dev.WithSize(240, 140),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer hPrivHost.Close()

	beforeRaw, err := hPrivHost.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot before focus: %v", err)
	}
	hostInfo, err := dev.Inspect(hPrivHost, "priv_func_host")
	if err != nil {
		t.Fatal(err)
	}
	focusHost = func(cx *core.Cx) {
		cx.Focus(hostInfo.NodeID)
	}
	if err := hPrivHost.Click("btn_trig"); err != nil {
		t.Fatal(err)
	}
	hPrivHost.Settle()

	rawRingImg, err := hPrivHost.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot(priv_func_host): %v", err)
	}
	if bytes.Equal(beforeRaw.Pix, rawRingImg.Pix) {
		t.Fatal("focusing private transparent host produced no visual change in Screenshot")
	}
	rawRingPix := rawRingImg.Pix
	hasFocusBlue := false
	for y := 0; y < 68 && !hasFocusBlue; y++ {
		for x := range 240 {
			off := (y*240 + x) * 4
			if int(rawRingPix[off+2])-int(rawRingPix[off]) > 40 {
				hasFocusBlue = true
				break
			}
		}
	}
	if !hasFocusBlue {
		t.Fatal("expected visible focus ring around private transparent host in unredacted Screenshot")
	}

	ringImg, err := hPrivHost.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("ScreenshotRedacted(priv_func_host): %v", err)
	}
	ringPix := decodePNG(t, ringImg).Pix
	hasBlackMask := false
	for y := range 68 {
		for x := range 240 {
			off := (y*240 + x) * 4
			r, g, b, a := ringPix[off], ringPix[off+1], ringPix[off+2], ringPix[off+3]
			isWhite := r == 255 && g == 255 && b == 255 && a == 255
			isBlack := r == 0 && g == 0 && b == 0 && a == 255
			if isBlack {
				hasBlackMask = true
			}
			if !isWhite && !isBlack {
				t.Fatalf("private transparent host focus ring leaked pixel %v at (%d,%d)", ringPix[off:off+4], x, y)
			}
		}
	}
	if !hasBlackMask {
		t.Fatal("expected opaque black redaction mask over private transparent host")
	}
}
