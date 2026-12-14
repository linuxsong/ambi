package ui

import (
	"errors"
	"image"
	"image/color"
	"testing"
)

func TestRowColumn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		newBox   func(...Element) *DivElement
		first    Rect
		second   Rect
		override Rect
	}{
		{"Row", Row, Rect{X: 0, Y: 15, Width: 10, Height: 10}, Rect{X: 10, Y: 15, Width: 10, Height: 10},
			Rect{X: 0, Y: 30, Width: 10, Height: 10}},
		{"Column", Column, Rect{X: 0, Y: 0, Width: 80, Height: 10}, Rect{X: 0, Y: 10, Width: 80, Height: 10},
			Rect{X: 70, Y: 0, Width: 10, Height: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var typedNil *TextElement
			override := false
			v := newView(func(*Cx) Element {
				first, second := Div().ID("first").MinWidth(10).Height(10), Div().ID("second").MinWidth(10).Height(10)
				box := tc.newBox(first, nil, typedNil, second).ID("box").Width(80).Height(40)
				if override {
					box.AlignItems(End)
				}
				return Div().Child(box)
			})
			h := headless(t, v)
			if got := len(presentedNode(h, "box").children); got != 2 {
				t.Fatalf("child count = %d, want 2", got)
			}
			for id, want := range map[string]Rect{"box/first": tc.first, "box/second": tc.second} {
				if got := presentedNode(h, id).bounds; got != want {
					t.Errorf("%s bounds = %+v, want %+v", id, got, want)
				}
			}
			update(h, v, func() { override = true })
			if got := presentedNode(h, "box/first").bounds; got != tc.override {
				t.Errorf("AlignItems(End) bounds = %+v, want %+v", got, tc.override)
			}
			noErrors(t, h)
		})
	}
}

func TestLogicalEdgesCascade(t *testing.T) {
	const rtl, ltr = LayoutDirectionRightToLeft, LayoutDirectionLeftToRight
	logical := true
	v := newView(func(*Cx) Element {
		row := Div().ID("row").Flex1().Row().PaddingLeft(3).PaddingRight(8).BorderWidth(4).
			BorderLeftWidth(6).BorderRightWidth(9).MarginLeft(5).MarginRight(7).
			HoverStyle(func(s *Style) { s.PaddingRight(11).BorderRightWidth(12).MarginRight(13) }).
			Child(Div().ID("item").Size(10))
		if logical {
			row.PaddingStart(0).MarginStart(0).BorderStartWidth(0)
		}
		return Div().Child(row)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 50, LayoutDirection: rtl, verifyIncremental: true})
	defer h.Close()
	check := func(pad, margin, border [2]float32) {
		t.Helper()
		noErrors(t, h)
		h.do(func() {
			n := h.w.presented.byID.get("row")
			got := n.style
			if got.padding[3] != pad[0] || got.padding[1] != pad[1] ||
				got.margin[3] != margin[0] || got.margin[1] != margin[1] ||
				got.borderW[3] != border[0] || got.borderW[1] != border[1] {
				t.Errorf("physical left/right: padding %v, margin %v, border %v", got.padding, got.margin, got.borderW)
			}
		})
	}
	check([2]float32{3, 0}, [2]float32{5, 0}, [2]float32{6, 0})
	if err := h.Hover("row"); err != nil {
		t.Fatal(err)
	}
	check([2]float32{3, 0}, [2]float32{5, 0}, [2]float32{6, 0})
	h.Run(func(*App) { h.Window().SetLayoutDirection(ltr) })
	h.Settle()
	check([2]float32{0, 11}, [2]float32{0, 13}, [2]float32{0, 12})
	update(h, v, func() { logical = false })
	check([2]float32{3, 11}, [2]float32{5, 13}, [2]float32{6, 12})
	var base, state Style
	base.PaddingStart(2).PaddingEnd(3).BorderEndWidth(4).MarginEnd(5)
	state.PaddingStart(0).PaddingRight(20).PaddingEnd(8).BorderEndWidth(7).MarginEnd(0)
	base.apply(&state)
	base.resolveEdges(rtl, rtl)
	if base.padding != [4]float32{0, 0, 0, 8} || base.borderW[3] != 7 || base.margin[3] != 0 {
		t.Errorf("same-name state refinement: padding %v, border %v, margin %v", base.padding, base.borderW, base.margin)
	}
}

func TestLayoutDirectionFlexAxes(t *testing.T) {
	for _, tt := range []struct {
		name  string
		style func(*DivElement)
		want  [3]Point
	}{
		{"row", func(d *DivElement) { d.Row() }, [3]Point{{70, 0}, {40, 0}, {10, 0}}},
		{"reverse", func(d *DivElement) { d.RowReverse() }, [3]Point{{0, 0}, {30, 0}, {60, 0}}},
		{"reverse end", func(d *DivElement) { d.RowReverse().JustifyContent(End) }, [3]Point{{10, 0}, {40, 0}, {70, 0}}},
		{"column", func(d *DivElement) { d.Column().AlignItems(Start) }, [3]Point{{70, 0}, {70, 10}, {70, 20}}},
		{"column end", func(d *DivElement) { d.Column().AlignItems(End) }, [3]Point{{0, 0}, {0, 10}, {0, 20}}},
		{"wrapped row", func(d *DivElement) { d.Row().FlexWrap().GapX(10).AlignContent(Start) }, [3]Point{{70, 0}, {30, 0}, {70, 10}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				row := Div().SizeFull().LayoutDirection(LayoutDirectionRightToLeft)
				tt.style(row)
				for _, id := range []string{"a", "b", "c"} {
					row.Child(Div().ID(id).Width(30).Height(10))
				}
				return row
			})
			h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 40})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				for i, id := range []string{"a", "b", "c"} {
					n := h.w.presented.byID.get(id)
					if got := (Point{n.bounds.X, n.bounds.Y}); got != tt.want[i] {
						t.Errorf("%s origin %v, want %v", id, got, tt.want[i])
					}
				}
			})
		})
	}
}

func TestLogicalInsetContainingBlock(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().SizeFull().LayoutDirection(LayoutDirectionRightToLeft).BorderLeftWidth(10).BorderRightWidth(10).PaddingX(7).Child(
			Div().Absolute().ID("percent").LayoutDirection(LayoutDirectionLeftToRight).InsetStartPercent(25).Width(10).BorderStartWidth(2).Height(10),
			Div().Absolute().ID("both").LayoutDirection(LayoutDirectionLeftToRight).Left(5).Right(20).InsetStart(0).Width(10).Height(10),
			Div().Absolute().ID("auto").Right(12).InsetStartPercent(10).InsetEnd(5).Height(10),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 50, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		for _, tt := range []struct {
			id   string
			x, w float32
		}{{"percent", 75, 10}, {"both", 100, 10}, {"auto", 15, 85}} {
			n := h.w.presented.byID.get(tt.id)
			if n.bounds.X != tt.x || n.bounds.Width != tt.w {
				t.Errorf("%s got bounds %v, want x=%v width=%v", tt.id, n.bounds, tt.x, tt.w)
			}
		}
		n := h.w.presented.byID.get("percent")
		if c := n.contentBox(); c.X != 77 || c.Width != 8 {
			t.Errorf("box's own LTR border should inset its left side: %v", c)
		}
	})
}

func TestNonuniformRoundedBorder(t *testing.T) {
	v := newView(func(*Cx) Element {
		box := func(id string) *DivElement {
			return Div().ID(id).Size(40).Shrink(0).BorderColor(RGB(0xff0000)).
				BorderTopWidth(0).BorderLeftWidth(8).BorderBottomWidth(6).BorderRightWidth(2).Radius(12).OverflowHidden()
		}
		return Div().Row().AlignItems(Start).Background(RGB(0x0000ff)).Child(box("empty"), box("clip").Child(Div().Absolute().Inset(-20).Background(RGB(0x00ff00))))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 90, Height: 45, Scale: 2, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("clip")
		if got := n.paddingBox(); got != (Rect{48, 0, 30, 34}) {
			t.Errorf("padding box %v", got)
		}
		sc := h.w.presented.scene
		count := 0
		for i := range sc.Quads {
			if w, ok := sc.BorderWidths(i); ok {
				count++
				if w != [4]float32{0, 4, 12, 16} {
					t.Errorf("physical border widths %v", w)
				}
			}
		}
		if count != 2 {
			t.Errorf("%d nonuniform quads", count)
		}
	})
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	blue, red, green := color.RGBA{B: 255, A: 255}, color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}
	for _, tt := range []struct {
		x, y int
		want color.RGBA
	}{
		{40, 0, blue}, {40, 40, blue}, {2, 40, red}, {77, 40, red}, {40, 77, red}, {0, 0, blue},
		{120, 40, green}, {120, 0, green}, {82, 40, red}, {157, 40, red}, {120, 77, red},
		{96, 7, red}, {102, 7, green}, {80, 0, blue},
	} {
		if got := img.RGBAAt(tt.x, tt.y); got != tt.want {
			t.Errorf("pixel (%d,%d) = %v, want %v", tt.x, tt.y, got, tt.want)
		}
	}

	// Per-corner + large asymmetric corner radii (TL=40, TR=10 on 50x50 logical box = 100x100 physical px):
	// verifies nonuniform border and inset clip stay continuous past the x=50 midline.
	t.Run("per_corner_asymmetric", func(t *testing.T) {
		av := newView(func(*Cx) Element {
			return Div().Background(RGB(0x0000ff)).Child(
				Div().ID("asym").Size(50).BorderColor(RGB(0xff0000)).
					BorderTopWidth(2).BorderRightWidth(3).BorderBottomWidth(4).BorderLeftWidth(5).
					RadiusTopLeft(40).RadiusTopRight(10).RadiusBottomRight(0).RadiusBottomLeft(6).
					OverflowHidden().
					Child(Div().Absolute().Inset(-20).Background(RGB(0x00ff00))),
			)
		})
		ah := NewHeadless(av, HeadlessOptions{Width: 60, Height: 60, Scale: 2, verifyIncremental: true})
		defer ah.Close()
		noErrors(t, ah)
		aimg, err := ah.Screenshot()
		if errors.Is(err, ErrNoRenderer) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		// Physical box is [0,100)x[0,100), TL center=(80,80), outer r=80,
		// inner ellipse semi-axes rx=80-10=70, ry=80-4=76.
		// At x=50 (dx=30): outer arc y = 80 - sqrt(6400-900) = 5.84;
		// inner arc y = 80 - 76*sqrt(1 - (30/70)^2) = 11.34.
		for _, tt := range []struct {
			x, y int
			want color.RGBA
		}{
			{50, 2, blue},   // outside TL=80 arc past x=50 midline
			{50, 8, red},    // inside TL border ring past x=50 midline
			{50, 14, green}, // inside clipped interior past x=50 midline
			{99, 0, blue},   // TR rounded r=20 outside
			{98, 98, red},   // BR sharp border
			{90, 88, green}, // BR sharp interior
			{0, 99, blue},   // BL rounded r=12 outside
		} {
			if got := aimg.RGBAAt(tt.x, tt.y); got != tt.want {
				t.Errorf("asymmetric pixel (%d,%d) = %v, want %v", tt.x, tt.y, got, tt.want)
			}
		}
	})

	// P1-1 regression: uniform border + large asymmetric corner (Size(100), Border(10), TL=100)
	// on Image, WebView placeholder, and WebView snapshot must keep content strictly inside the
	// concentric inner arc without re-clamping inner radii to the 80x80 inner box (which would
	// bleed over the red border at (50,22)).
	t.Run("image_and_webview_uniform_border_large_corner", func(t *testing.T) {
		src := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := range 16 {
			for x := range 16 {
				src.SetRGBA(x, y, green)
			}
		}
		imgData := NewImage(src)
		iv := newView(func(*Cx) Element {
			return Div().Row().Background(RGB(0x0000ff)).Child(
				Image(imgData).ID("img").Size(100).Fit(FitFill).
					Border(10, RGB(0xff0000)).RadiusTopLeft(100),
				WebView("wv_ph").URL("https://example.com").Size(100).
					Border(10, RGB(0xff0000)).RadiusTopLeft(100),
				WebView("wv_snap").URL("https://example.com").Size(100).
					Border(10, RGB(0xff0000)).RadiusTopLeft(100),
				// Tiny transparent overlays force both WebViews into HostSnapshot mode.
				Anchored(Div().Size(1)).Position(180, 80).PassThrough(),
				Anchored(Div().Size(1)).Position(280, 80).PassThrough(),
			)
		})
		ih := NewHeadless(iv, HeadlessOptions{Width: 300, Height: 100, Scale: 1, verifyIncremental: true})
		defer ih.Close()
		ih.do(func() { ih.w.setHeadlessHostSnapshot("wv_snap", src) })
		noErrors(t, ih)
		pimg, err := ih.Screenshot()
		if errors.Is(err, ErrNoRenderer) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		// Outer TL center=(100,100), outer r=100, inner r=90.
		// At x=50.5 (dx=49.5): outer arc y=13.11, inner arc y=24.84.
		// So (50,10) is blue background, (50,22) is red border (no green/surface bleed!),
		// and (50,30) is interior content.
		surface := LightTheme().Surface
		surfRGBA := color.RGBA{
			R: uint8(surface.R*255 + 0.5),
			G: uint8(surface.G*255 + 0.5),
			B: uint8(surface.B*255 + 0.5),
			A: 255,
		}
		for _, tt := range []struct {
			x, y int
			want color.RGBA
		}{
			// Image at [0,100)x[0,100):
			{50, 10, blue},
			{50, 22, red},
			{50, 30, green},
			{95, 5, red},
			{85, 15, green},
			{5, 95, red},
			{95, 95, red},
			// WebView placeholder at [100,200)x[0,100):
			{150, 10, blue},
			{150, 22, red},
			{150, 30, surfRGBA},
			{195, 5, red},
			{105, 95, red},
			{195, 95, red},
			// WebView snapshot at [200,300)x[0,100):
			{250, 10, blue},
			{250, 22, red},
			{250, 30, green},
			{295, 5, red},
			{285, 15, green},
			{205, 95, red},
			{295, 95, red},
		} {
			if got := pimg.RGBAAt(tt.x, tt.y); got != tt.want {
				t.Errorf("uniform-border large-corner pixel (%d,%d) = %v, want %v", tt.x, tt.y, got, tt.want)
			}
		}
	})

	// R2-P1-1 regression: borderless Image/WebView with padding or FitContain + large
	// asymmetric corner (TL=100) must not bleed outside the element's outer rounded contour.
	t.Run("borderless_padding_and_fitcontain_large_corner", func(t *testing.T) {
		sqSrc := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := range 16 {
			for x := range 16 {
				sqSrc.SetRGBA(x, y, green)
			}
		}
		tallSrc := image.NewRGBA(image.Rect(0, 0, 4, 16))
		for y := range 16 {
			for x := range 4 {
				tallSrc.SetRGBA(x, y, green)
			}
		}
		sqImg := NewImage(sqSrc)
		tallImg := NewImage(tallSrc)
		bv := newView(func(*Cx) Element {
			return Div().Row().Background(RGB(0x000000)).Child(
				Image(sqImg).ID("pad_img").Size(100).Fit(FitFill).Background(RGB(0x0000ff)).PaddingRight(20).RadiusTopLeft(100),
				WebView("pad_wv_ph").URL("https://example.com").Size(100).Background(RGB(0x0000ff)).PaddingRight(20).RadiusTopLeft(100),
				WebView("pad_wv_snap").URL("https://example.com").Size(100).Background(RGB(0x0000ff)).PaddingRight(20).RadiusTopLeft(100),
				Image(tallImg).ID("contain_img").Size(100).Fit(FitContain).Background(RGB(0x0000ff)).RadiusTopLeft(100),
				Anchored(Div().Size(1)).Position(160, 80).PassThrough(),
				Anchored(Div().Size(1)).Position(260, 80).PassThrough(),
			)
		})
		bh := NewHeadless(bv, HeadlessOptions{Width: 400, Height: 100, Scale: 1, verifyIncremental: true})
		defer bh.Close()
		bh.do(func() { bh.w.setHeadlessHostSnapshot("pad_wv_snap", sqSrc) })
		noErrors(t, bh)
		bimg, err := bh.Screenshot()
		if errors.Is(err, ErrNoRenderer) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		black := color.RGBA{A: 255}
		surface := LightTheme().Surface
		surfRGBA := color.RGBA{
			R: uint8(surface.R*255 + 0.5),
			G: uint8(surface.G*255 + 0.5),
			B: uint8(surface.B*255 + 0.5),
			A: 255,
		}
		// Outer TL center=(100,100), r=100: at x=50.5 arc y=13.11; at x=60.5 arc y=8.13.
		// Without concentric clip, PaddingRight(20) re-clamps r=80 (y=2.41 at x=60.5) and
		// tall FitContain re-clamps r=25 (y=3.07 at x=50.5), bleeding green/surface outside.
		for _, tt := range []struct {
			x, y int
			want color.RGBA
		}{
			// Borderless PaddingRight(20) Image at [0,100):
			{50, 10, black},
			{60, 5, black},
			{50, 20, green},
			{90, 50, blue},
			// Borderless PaddingRight(20) WebView placeholder at [100,200):
			{150, 10, black},
			{160, 5, black},
			{150, 20, surfRGBA},
			{190, 50, blue},
			// Borderless PaddingRight(20) WebView snapshot at [200,300):
			{250, 10, black},
			{260, 5, black},
			{250, 20, green},
			{290, 50, blue},
			// Borderless FitContain tall Image (dst x=[337.5, 362.5)) at [300,400):
			{350, 5, black},
			{350, 10, black},
			{350, 20, green},
			{385, 50, blue},
		} {
			if got := bimg.RGBAAt(tt.x, tt.y); got != tt.want {
				t.Errorf("borderless large-corner pixel (%d,%d) = %v, want %v", tt.x, tt.y, got, tt.want)
			}
		}
	})
}
