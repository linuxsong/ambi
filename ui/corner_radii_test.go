package ui

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"runtime"
	"testing"
	"unique"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestCornerRadiiStyleAndRTL(t *testing.T) {
	// 1. Physical corner setters write hot Style.radii without touching paintRare.
	var p Style
	p.Radius(6).RadiusTopLeft(12).RadiusBottomRight(2)
	if p.radii != ([4]float32{12, 6, 2, 6}) {
		t.Fatalf("physical radii = %v, want [12 6 2 6]", p.radii)
	}
	if p.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatal("physical radii interned a paintRare handle")
	}

	// Single-corner refinement preserves untouched corners on base.
	var base, ref Style
	base.RadiusTopLeft(10).RadiusTopRight(8).RadiusBottomRight(6).RadiusBottomLeft(4)
	ref.RadiusTopRight(20)
	base.apply(&ref)
	if base.radii != ([4]float32{10, 20, 6, 4}) {
		t.Fatalf("single-corner refinement = %v, want [10 20 6 4]", base.radii)
	}

	// 2. Logical corners resolve against the box's OWN direction (not parent),
	// and override physical corners regardless of declaration order.
	for _, tc := range []struct {
		name  string
		own   LayoutDirection
		par   LayoutDirection
		setup func(*Style)
		want  [4]float32
	}{
		{
			name: "ltr_logical_only",
			own:  LayoutDirectionLeftToRight,
			par:  LayoutDirectionRightToLeft,
			setup: func(s *Style) {
				s.RadiusTopStart(1).RadiusTopEnd(2).RadiusBottomEnd(3).RadiusBottomStart(4)
			},
			want: [4]float32{1, 2, 3, 4},
		},
		{
			name: "rtl_logical_only",
			own:  LayoutDirectionRightToLeft,
			par:  LayoutDirectionLeftToRight,
			setup: func(s *Style) {
				s.RadiusTopStart(1).RadiusTopEnd(2).RadiusBottomEnd(3).RadiusBottomStart(4)
			},
			want: [4]float32{2, 1, 4, 3},
		},
		{
			name: "logical_overrides_physical_in_rtl_regardless_of_order",
			own:  LayoutDirectionRightToLeft,
			par:  LayoutDirectionLeftToRight,
			setup: func(s *Style) {
				s.RadiusTopStart(16).RadiusBottomEnd(12).Radius(4)
			},
			// In RTL: TopStart -> TR (16), BottomEnd -> BL (12); TL & BR keep 4.
			want: [4]float32{4, 16, 4, 12},
		},
		{
			name: "logical_zero_overrides_physical_nonzero",
			own:  LayoutDirectionLeftToRight,
			par:  LayoutDirectionLeftToRight,
			setup: func(s *Style) {
				s.Radius(10).RadiusTopStart(0)
			},
			want: [4]float32{0, 10, 10, 10},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Style
			tc.setup(&s)
			handleBefore := s.paintRare
			s.resolveEdges(tc.own, tc.par)
			if s.radii != tc.want {
				t.Fatalf("resolved radii = %v, want %v", s.radii, tc.want)
			}
			if s.paintRare != handleBefore {
				t.Fatal("resolveEdges mutated paintRare handle")
			}
		})
	}

	// 3. Merging orthogonal paintRare handles (shadow + logical radii) and clearing back to zero handle.
	var s1, s2, sClear Style
	s1.Shadow(shadowMdPreset).RadiusTopStart(8)
	s2.RadiusBottomEnd(12)
	s1.apply(&s2)
	if s1.shadowValue() == (BoxShadow{}) || s1.paintRareValues().radiiLogical != ([4]float32{8, 0, 12, 0}) {
		t.Fatalf("merged paintRare = shadow:%+v radiiLogical:%v", s1.shadowValue(), s1.paintRareValues().radiiLogical)
	}
	sClear.Shadow(BoxShadow{}).RadiusTopStart(0).RadiusBottomEnd(0)
	s1.apply(&sClear)
	if s1.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatalf("clearing paintRare fields left non-zero handle: %+v", s1.paintRareValues())
	}

	// 4. Invalid values (negative, NaN, -Inf, -0.0) normalize to +0.0 and preserve
	// Style equality without leaking unique handles; +Inf stays +Inf.
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	negZero := float32(math.Copysign(0, -1))
	var invA, invB Style
	invA.RadiusTopLeft(-5).RadiusTopRight(nan).RadiusBottomRight(negInf).RadiusBottomLeft(negZero).
		RadiusTopStart(nan).RadiusTopEnd(-2).RadiusBottomEnd(negZero).RadiusBottomStart(negInf)
	invB.Radius(0).RadiusTopStart(0).RadiusTopEnd(0).RadiusBottomEnd(0).RadiusBottomStart(0)
	if invA != invB {
		t.Fatalf("sanitized invalid radii differ from explicit zeros: %+v vs %+v", invA, invB)
	}
	if invA.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatal("sanitized zero logical radii allocated non-zero paintRare handle")
	}
	var pill Style
	pill.RadiusTopStart(inf)
	pill.resolveEdges(LayoutDirectionRightToLeft, LayoutDirectionLeftToRight)
	if !math.IsInf(float64(pill.radii[1]), 1) || pill.radii[0] != 0 {
		t.Fatalf("RTL +Inf TopStart resolved to %v, want TR=+Inf", pill.radii)
	}

	// 5. End-to-end RTL frame resolution including box-own direction override and state style.
	dir := LayoutDirectionLeftToRight
	v := newView(func(*Cx) Element {
		return Div().ID("root").LayoutDirection(dir).Row().Gap(8).Child(
			Div().ID("inherit").Size(60).Background(RGB(0x112233)).
				RadiusTopStart(16).RadiusBottomEnd(8).
				HoverStyle(func(s *Style) { s.RadiusTopEnd(10) }),
			Div().ID("override_rtl").LayoutDirection(LayoutDirectionRightToLeft).Size(60).Background(RGB(0x334455)).
				Radius(4).RadiusTopStart(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if got := presentedNode(h, "root/inherit").style.radii; got != ([4]float32{16, 0, 8, 0}) {
		t.Fatalf("LTR inherit radii = %v, want [16 0 8 0]", got)
	}
	if got := presentedNode(h, "root/override_rtl").style.radii; got != ([4]float32{4, 20, 4, 4}) {
		t.Fatalf("RTL override radii = %v, want [4 20 4 4]", got)
	}
	// Hover adds TopEnd(10) -> TR in LTR.
	must(t, h.Hover("root/inherit"))
	if got := presentedNode(h, "root/inherit").style.radii; got != ([4]float32{16, 10, 8, 0}) {
		t.Fatalf("LTR hover inherit radii = %v, want [16 10 8 0]", got)
	}
	// Switch root direction to RTL: the row mirrors, so re-hover at its new RTL position.
	// TopStart->TR(16), TopEnd->TL(10), BottomEnd->BL(8).
	update(h, v, func() { dir = LayoutDirectionRightToLeft })
	noErrors(t, h)
	if got := presentedNode(h, "root/inherit").style.radii; got != ([4]float32{0, 16, 0, 8}) {
		t.Fatalf("RTL unhovered inherit radii = %v, want [0 16 0 8]", got)
	}
	must(t, h.Hover("root/inherit"))
	if got := presentedNode(h, "root/inherit").style.radii; got != ([4]float32{10, 16, 0, 8}) {
		t.Fatalf("RTL hover inherit radii = %v, want [10 16 0 8]", got)
	}
}

func TestCornerRadiiPaintingFocusRingImageAndShadow(t *testing.T) {
	rgba := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+1], rgba.Pix[i+2], rgba.Pix[i+3] = 200, 100, 50, 255
	}
	img := NewImage(rgba)
	inf := float32(math.Inf(1))

	v := newView(func(*Cx) Element {
		return Div().ID("root").Row().Gap(10).Padding(10).Child(
			// Card with distinct corners, shadow, and focus ring.
			Div().ID("card").Focusable().Width(100).Height(40).
				Background(RGB(0x112233)).Shadow(shadowMdPreset).
				RadiusTopLeft(inf).RadiusTopRight(10).RadiusBottomRight(0).RadiusBottomLeft(6),
			// Image with uniform border + distinct corners (inner radii = max(0, norm(outer) - bw)).
			Image(img).ID("img_uni").Width(60).Height(60).Fit(FitFill).
				Border(4, RGB(0xff0000)).
				RadiusTopLeft(20).RadiusTopRight(2).RadiusBottomRight(12).RadiusBottomLeft(0),
			// Image with nonuniform border + distinct corners -> clipInsideBorder (PushInsetClip) & img.Radii == 0.
			Image(img).ID("img_nonuni").Width(60).Height(60).Fit(FitFill).
				BorderColor(RGB(0x00ff00)).BorderTopWidth(2).BorderRightWidth(6).BorderBottomWidth(4).BorderLeftWidth(8).
				RadiusTopLeft(24).RadiusBottomRight(16),
			// Zoomed focusable pill under ContentTransform to verify zoom scaling of focus ring.
			Div().ID("zoomwrap").Width(80).Height(40).ContentTransform(Transform{Scale: 2}).Child(
				Div().ID("zoompill").Focusable().Width(30).Height(16).Background(RGB(0x445566)).Radius(inf),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 200, Scale: 2, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Focus card with keyboard Tab so focus ring is visible.
	h.Press("tab")
	noErrors(t, h)
	h.do(func() {
		sc := h.w.presented.scene
		// Verify card shadow has per-corner radii (scaled by 2).
		foundShadow := false
		for _, sh := range sc.Shadows {
			if sh.Bounds.W == 200 && sh.Bounds.H == 80 {
				if !math.IsInf(float64(sh.Radii[0]), 1) || sh.Radii[1] != 20 || sh.Radii[2] != 0 || sh.Radii[3] != 12 {
					t.Errorf("card shadow radii = %v, want [+Inf 20 0 12]", sh.Radii)
				}
				foundShadow = true
			}
		}
		if !foundShadow {
			t.Error("card shadow not found in scene")
		}

		// Verify card focus ring: card is 100x40 with [+Inf, 10, 0, 6].
		// NormalizeRadii(100x40, [+Inf, 10, 0, 6]):
		//   +Inf -> 140; left sum = 140+6 = 146 > 40 -> f = 40/146 (top sum = 150 > 100 -> 100/150 > 40/146).
		// Outer ring adds +2 to each normalized corner, then * scale(2).
		wantOuter := scene.NormalizeRadii(scene.Rect{W: 100, H: 40}, [4]float32{inf, 10, 0, 6})
		var wantRing [4]float32
		for i, r := range wantOuter {
			wantRing[i] = (r + 2) * 2
		}
		focusColor := toSceneColor(h.app.theme.Focus, 1)
		foundRing := false
		for _, q := range sc.Quads {
			if q.BorderColor == focusColor && q.BorderWidth == 4 {
				for i := range 4 {
					if absDiff(q.Radii[i], wantRing[i]) > 1e-3 {
						t.Errorf("card focus ring radii = %v, want %v", q.Radii, wantRing)
						break
					}
				}
				foundRing = true
			}
		}
		if !foundRing {
			t.Error("card focus ring quad not found")
		}

		// Verify images: first image has per-corner inner radii [16, 0, 8, 0] * scale(2) = [32, 0, 16, 0];
		// second image uses clipInsideBorder so img.Radii == 0 and an inset clip was pushed.
		if len(sc.Images) != 2 {
			t.Fatalf("scene images = %d, want 2", len(sc.Images))
		}
		if got := sc.Images[0].Radii; got != ([4]float32{32, 0, 16, 0}) {
			t.Errorf("uniform-border image radii = %v, want [32 0 16 0]", got)
		}
		if got := sc.Images[1].Radii; got != ([4]float32{}) {
			t.Errorf("nonuniform-border image radii = %v, want zero (clipped via inset clip)", got)
		}
		foundInsetClip := false
		for _, cl := range sc.Clips {
			if cl.MaskIndex < 0 {
				continue
			}
			m := sc.ClipMasks[cl.MaskIndex]
			if m.Insets == ([4]float32{4, 12, 8, 16}) && m.Radii == ([4]float32{48, 0, 32, 0}) {
				foundInsetClip = true
			}
		}
		if !foundInsetClip {
			t.Errorf("expected nonuniform inset clip with per-corner radii [48 0 32 0], clips=%+v masks=%+v", sc.Clips, sc.ClipMasks)
		}
	})

	// P1-1 scene check: uniform border + large asymmetric corner (or padding) on Image and WebView
	// pushes a concentric PushInsetClip with zero inner image/placeholder radii.
	t.Run("uniform_border_large_corner_uses_concentric_inset_clip", func(t *testing.T) {
		cv := newView(func(*Cx) Element {
			return Div().Row().Gap(4).Child(
				Image(img).ID("img_large").Size(100).Fit(FitFill).Border(10, RGB(0xff0000)).RadiusTopLeft(100),
				Image(img).ID("img_inf").Width(100).Height(40).Fit(FitFill).Border(8, RGB(0xff0000)).RadiusTopLeft(inf),
				Image(img).ID("img_pad").Size(60).Fit(FitFill).Border(4, RGB(0xff0000)).Padding(6).Radius(20),
				WebView("wv_large").URL("https://example.com").Size(100).Border(10, RGB(0xff0000)).RadiusTopLeft(100),
				// 1x1 transparent anchored overlay over wv_large switches it to HostSnapshot.
				Anchored(Div().Size(1)).Position(320, 50).PassThrough(),
			)
		})
		ch := NewHeadless(cv, HeadlessOptions{Width: 420, Height: 120, Scale: 2, verifyIncremental: true})
		defer ch.Close()
		noErrors(t, ch)
		check := func(stage string, wantImages int) {
			ch.do(func() {
				sc := ch.w.presented.scene
				if len(sc.Images) != wantImages {
					t.Fatalf("%s: scene images = %d, want %d", stage, len(sc.Images), wantImages)
				}
				for i, im := range sc.Images {
					if im.Radii != ([4]float32{}) {
						t.Errorf("%s: image %d radii = %v, want zero (concentric inset clip)", stage, i, im.Radii)
					}
				}
				var foundLarge, foundInf, foundPad, foundWV bool
				for _, cl := range sc.Clips {
					if cl.MaskIndex < 0 {
						continue
					}
					m := sc.ClipMasks[cl.MaskIndex]
					if m.Insets == ([4]float32{20, 20, 20, 20}) && m.Radii == ([4]float32{200, 0, 0, 0}) && m.Rect.W == 200 && m.Rect.H == 200 {
						if m.Rect.X == 0 {
							foundLarge = true
						} else {
							foundWV = true
						}
					}
					if m.Insets == ([4]float32{16, 16, 16, 16}) && m.Radii == ([4]float32{80, 0, 0, 0}) && m.Rect.W == 200 && m.Rect.H == 80 {
						foundInf = true
					}
					// Border(4)+Padding(6)=10 logical -> 20 physical insets on 120x120 physical outer box.
					if m.Insets == ([4]float32{20, 20, 20, 20}) && m.Radii == ([4]float32{40, 40, 40, 40}) && m.Rect.W == 120 && m.Rect.H == 120 {
						foundPad = true
					}
				}
				if !foundLarge || !foundInf || !foundPad || !foundWV {
					t.Errorf("%s: missing concentric inset clips: large=%v inf=%v pad=%v wv=%v clips=%+v masks=%+v",
						stage, foundLarge, foundInf, foundPad, foundWV, sc.Clips, sc.ClipMasks)
				}
			})
		}
		// 1) WebView placeholder path (HostSnapshot with no snapshot image yet).
		check("placeholder", 3)
		// 2) WebView snapshot image path.
		ch.do(func() { ch.w.setHeadlessHostSnapshot("wv_large", rgba) })
		noErrors(t, ch)
		check("snapshot", 4)
	})

	// R2-P1-1 scene check: borderless Image/WebView with padding or FitContain + large
	// asymmetric corner must still push a concentric clip (no bw > 0 gate), while a plain
	// borderless/paddingless FitFill image stays on the fast unclipped path.
	t.Run("borderless_padding_and_fitcontain_uses_concentric_clip", func(t *testing.T) {
		tallRGBA := image.NewRGBA(image.Rect(0, 0, 4, 16))
		for i := 0; i < len(tallRGBA.Pix); i += 4 {
			tallRGBA.Pix[i], tallRGBA.Pix[i+1], tallRGBA.Pix[i+2], tallRGBA.Pix[i+3] = 0, 255, 0, 255
		}
		tallImg := NewImage(tallRGBA)
		bv := newView(func(*Cx) Element {
			return Div().Row().Child(
				// Fast unclipped path: borderless, no padding, FitFill.
				Image(img).ID("plain").Size(60).Fit(FitFill).RadiusTopLeft(20),
				// Borderless + PaddingRight(20) + TL=100 -> PushInsetClip with insets [0,20,0,0].
				Image(img).ID("pad_img").Size(100).Fit(FitFill).Background(RGB(0x0000ff)).PaddingRight(20).RadiusTopLeft(100),
				// Borderless + FitContain tall image + TL=100 -> PushRoundedClip on outer 100x100.
				Image(tallImg).ID("contain_img").Size(100).Fit(FitContain).Background(RGB(0x0000ff)).RadiusTopLeft(100),
				// Borderless WebView + PaddingRight(20) + TL=100 -> PushInsetClip with insets [0,20,0,0].
				WebView("pad_wv").URL("https://example.com").Size(100).Background(RGB(0x0000ff)).PaddingRight(20).RadiusTopLeft(100),
				Anchored(Div().Size(1)).Position(310, 50).PassThrough(),
			)
		})
		bh := NewHeadless(bv, HeadlessOptions{Width: 400, Height: 120, Scale: 2, verifyIncremental: true})
		defer bh.Close()
		noErrors(t, bh)
		verify := func(stage string, wantImages int) {
			bh.do(func() {
				sc := bh.w.presented.scene
				if len(sc.Images) != wantImages {
					t.Fatalf("%s: scene images = %d, want %d", stage, len(sc.Images), wantImages)
				}
				if got := sc.Images[0].Radii; got != ([4]float32{40, 0, 0, 0}) {
					t.Errorf("%s: plain borderless FitFill image radii = %v, want [40 0 0 0]", stage, got)
				}
				for i := 1; i < len(sc.Images); i++ {
					if sc.Images[i].Radii != ([4]float32{}) {
						t.Errorf("%s: clipped image %d radii = %v, want zero", stage, i, sc.Images[i].Radii)
					}
				}
				var foundPadImg, foundContain, foundPadWV bool
				for _, cl := range sc.Clips {
					if cl.MaskIndex < 0 {
						continue
					}
					m := sc.ClipMasks[cl.MaskIndex]
					if m.Insets == ([4]float32{0, 40, 0, 0}) && m.Radii == ([4]float32{200, 0, 0, 0}) && m.Rect.W == 200 && m.Rect.H == 200 {
						if m.Rect.X == 120 {
							foundPadImg = true
						} else if m.Rect.X == 520 {
							foundPadWV = true
						}
					}
					if m.Insets == ([4]float32{}) && m.Radii == ([4]float32{200, 0, 0, 0}) && m.Rect.X == 320 && m.Rect.W == 200 && m.Rect.H == 200 {
						foundContain = true
					}
				}
				if !foundPadImg || !foundContain || !foundPadWV {
					t.Errorf("%s: missing borderless concentric clips: padImg=%v contain=%v padWV=%v clips=%+v masks=%+v",
						stage, foundPadImg, foundContain, foundPadWV, sc.Clips, sc.ClipMasks)
				}
			})
		}
		verify("placeholder", 3)
		bh.do(func() { bh.w.setHeadlessHostSnapshot("pad_wv", rgba) })
		noErrors(t, bh)
		verify("snapshot", 4)
	})

	// Tab to zoomed pill: 30x16 at zoom=2 -> 60x32 window px, pill normalizes to 16 window px;
	// outer ring adds 2*zoom = 4 -> 20 window px -> 40 physical px at scale=2.
	h.Press("tab")
	noErrors(t, h)
	h.do(func() {
		focusColor := toSceneColor(h.app.theme.Focus, 1)
		found := false
		for _, q := range h.w.presented.scene.Quads {
			if q.BorderColor == focusColor && q.BorderWidth == 8 { // 2 * zoom(2) * scale(2)
				if q.Radii != scene.UniformRadii(40) {
					t.Errorf("zoomed pill focus ring radii = %v, want [40 40 40 40]", q.Radii)
				}
				found = true
			}
		}
		if !found {
			t.Error("zoomed pill focus ring quad not found")
		}
	})
}

func TestCornerRadiiHitTesting(t *testing.T) {
	t.Run("outer_contour_and_large_asymmetric_corners", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("bg").Size(260).Row().AlignItems(Start).Gap(20).Child(
				// 100x100 with TL=80, TR=20, BR=0, BL=0 (TL arc spans past midline x=50!).
				Div().ID("asym").Size(100).Background(RGB(0x224466)).
					RadiusTopLeft(80).RadiusTopRight(20),
				// 100x100 with opposite large corners TL=90, TR=10, BR=90, BL=10:
				// TL and BR corner boxes overlap in [10,90]x[10,90]; all 4 boxes must be tested.
				Div().ID("diag").Size(100).Background(RGB(0x664422)).
					RadiusTopLeft(90).RadiusTopRight(10).RadiusBottomRight(90).RadiusBottomLeft(10),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 260, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		hitID := func(x, y float32) string {
			var id string
			h.do(func() {
				if n := h.w.presented.hitTest(Point{x, y}); n != nil {
					id = n.id
				}
			})
			return id
		}

		// asym sits at (0,0)..(100,100).
		// At (50, 2): past x=50 midline, still outside TL r=80 arc (center (80,80), dist=hypot(30,78)=83.6 > 80) -> misses to bg!
		if got := hitID(50, 2); got != "bg" {
			t.Errorf("asym (50,2) hit %q, want \"bg\" (outside TL=80 arc past midline)", got)
		}
		// At (50, 10): dist=hypot(30,70)=76.2 < 80 -> hits asym!
		if got := hitID(50, 10); got != "bg/asym" {
			t.Errorf("asym (50,10) hit %q, want \"bg/asym\"", got)
		}
		// Sharp corners BR (98, 98) and BL (2, 98) hit asym; rounded TR (99, 1) misses to bg.
		if got := hitID(98, 98); got != "bg/asym" {
			t.Errorf("asym BR (98,98) hit %q, want \"bg/asym\"", got)
		}
		if got := hitID(2, 98); got != "bg/asym" {
			t.Errorf("asym BL (2,98) hit %q, want \"bg/asym\"", got)
		}
		if got := hitID(99, 1); got != "bg" {
			t.Errorf("asym TR (99,1) hit %q, want \"bg\"", got)
		}

		// diag sits at (120,0)..(220,100).
		// Local (89, 89) -> window (209, 89): inside TL circle (dist to (90,90) is 1.4 < 90),
		// but OUTSIDE BR circle (center (10,10), dist=hypot(79,79)=111.7 > 90) -> must miss to bg!
		if got := hitID(209, 89); got != "bg" {
			t.Errorf("diag (209,89) hit %q, want \"bg\" (outside opposite BR=90 arc)", got)
		}
		// Local (50, 50) -> window (170, 50): inside both TL and BR arcs -> hits diag!
		if got := hitID(170, 50); got != "bg/diag" {
			t.Errorf("diag center (170,50) hit %q, want \"bg/diag\"", got)
		}
	})

	t.Run("clipped_ancestor_border_ring_and_nested_clip", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("bg").Size(200).Padding(20).Child(
				// Outer clipped card at (20,20) size 120x120, border T=10 R=10 B=10 L=10,
				// TL=40, TR=0, BR=30, BL=0.
				Div().ID("outer").Size(120).OverflowHidden().
					Border(10, RGB(0xff0000)).Background(RGB(0xeeeeee)).
					RadiusTopLeft(40).RadiusBottomRight(30).
					Child(
						Div().ID("inner").SizeFull().Background(RGB(0x00ff00)),
					),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		hitID := func(x, y float32) string {
			var id string
			h.do(func() {
				if n := h.w.presented.hitTest(Point{x, y}); n != nil {
					id = n.id
				}
			})
			return id
		}

		// Outer box is [20,140] x [20,140].
		// TL circle center in window coords is (60, 60), outer r=40, inner r=30.
		// 1. Outside outer arc: (25, 25) -> dist to (60,60) is 49.5 > 40 -> hits bg!
		if got := hitID(25, 25); got != "bg" {
			t.Errorf("outside outer arc (25,25) hit %q, want \"bg\"", got)
		}
		// 2. ON THE BORDER RING along TL curved arc (D3326 Q7 regression!):
		//    (35, 35) -> dist to (60,60) is 35.35 in (30, 40) -> outside inner contour,
		//    inside outer contour -> must skip inner child AND still hit "bg/outer"!
		if got := hitID(35, 35); got != "bg/outer" {
			t.Errorf("TL curved border ring (35,35) hit %q, want \"bg/outer\"", got)
		}
		// 3. On the straight top border ring: (80, 25) -> hits "bg/outer"!
		if got := hitID(80, 25); got != "bg/outer" {
			t.Errorf("top border ring (80,25) hit %q, want \"bg/outer\"", got)
		}
		// 4. Inside inner contour: (42, 42) -> dist to (60,60) is 25.46 < 30 -> hits "bg/outer/inner"!
		if got := hitID(42, 42); got != "bg/outer/inner" {
			t.Errorf("inside TL inner arc (42,42) hit %q, want \"bg/outer/inner\"", got)
		}
		// 5. Sharp TR corner: (125, 35) inside inner -> hits inner; (135, 25) on border -> hits outer.
		if got := hitID(125, 35); got != "bg/outer/inner" {
			t.Errorf("sharp TR interior (125,35) hit %q, want \"bg/outer/inner\"", got)
		}
		if got := hitID(135, 25); got != "bg/outer" {
			t.Errorf("sharp TR border (135,25) hit %q, want \"bg/outer\"", got)
		}
		// 6. BR curved border ring: center is (110, 110), outer r=30, inner r=20.
		//    (128, 128) -> dist is 25.46 in (20, 30) -> hits "bg/outer"!
		//    (138, 138) -> dist is 39.6 > 30 -> hits "bg"!
		if got := hitID(128, 128); got != "bg/outer" {
			t.Errorf("BR curved border ring (128,128) hit %q, want \"bg/outer\"", got)
		}
		if got := hitID(138, 138); got != "bg" {
			t.Errorf("outside BR arc (138,138) hit %q, want \"bg\"", got)
		}
	})

	t.Run("nonuniform_border_elliptical_inner_hit_and_zoom", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("bg").Size(220).Child(
				Div().ID("zoom").Size(220).ContentTransform(Transform{Scale: 2}).Child(
					// Logical 80x80 at (0,0) -> window 160x160.
					// TL=40 (window 80), border T=2 (window 4), L=10 (window 20).
					// Window inner ellipse center = (80, 80), rx = 60, ry = 76.
					Div().ID("box").Size(80).OverflowHidden().
						BorderColor(RGB(0xff0000)).BorderTopWidth(2).BorderLeftWidth(10).
						RadiusTopLeft(40).
						Child(Div().ID("child").SizeFull().Background(RGB(0x00ff00))),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		hitID := func(x, y float32) string {
			var id string
			h.do(func() {
				if n := h.w.presented.hitTest(Point{x, y}); n != nil {
					id = n.id
				}
			})
			return id
		}

		// Point (30, 30): outer dist to (80,80) is hypot(50,50)=70.7 < 80 (inside outer),
		// inner ellipse: (50/60)^2 + (50/76)^2 = 0.694 + 0.433 = 1.127 > 1 (outside inner!) -> hits box border!
		if got := hitID(30, 30); got != "bg/zoom/box" {
			t.Errorf("zoomed elliptical border (30,30) hit %q, want \"bg/zoom/box\"", got)
		}
		// Point (45, 45): (35/60)^2 + (35/76)^2 = 0.340 + 0.212 = 0.552 < 1 -> hits child!
		if got := hitID(45, 45); got != "bg/zoom/box/child" {
			t.Errorf("zoomed elliptical interior (45,45) hit %q, want \"bg/zoom/box/child\"", got)
		}
		// Point (10, 10): outer dist is hypot(70,70)=99 > 80 -> misses to zoom!
		if got := hitID(10, 10); got != "bg/zoom" {
			t.Errorf("outside zoomed outer arc (10,10) hit %q, want \"bg/zoom\"", got)
		}
	})

	// A-P2-2 regression: scrollbarAt must ignore clicks/hovers outside a rounded
	// scroll container's inner contour even when the point lies in the raw track rect.
	t.Run("rounded_scrollbar_corner_clip", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("bg").Size(160).Child(
				Div().ID("scroller").Width(120).Height(120).
					Border(6, RGB(0xff0000)).RadiusTopRight(44).
					OverflowYScroll().ScrollbarVisibility(ScrollbarVisibilityVisible).
					Child(Div().ID("tall").Width(80).Height(400).Background(RGB(0x00ff00))),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var pRing, pMid Point
		var gotRingVis, gotRingAll, gotMidVis *node
		var ringHit, hoverAtRing string
		h.do(func() {
			f := h.w.presented
			sc := f.byID.get("bg/scroller")
			if sc == nil {
				t.Error("scroller node missing")
				return
			}
			track, ok := f.windowScrollbar(sc)
			if !ok {
				t.Error("vertical scrollbar track missing")
				return
			}
			// TR outer center=(76,44), outer r=44, inner r=38.
			// Find a point inside track that is on scroller's curved border ring
			// (inside outer arc -> hitTest returns scroller, outside inner arc -> clipped).
			pRing = Point{track.X + track.Width/2, track.Y + 12}
			if !track.Contains(pRing) {
				t.Errorf("test point %v not in track %v", pRing, track)
			}
			hit := f.hitTest(pRing)
			if hit != nil {
				ringHit = hit.id
			}
			gotRingVis, _ = f.scrollbarAt(hit, pRing, true)
			gotRingAll, _ = f.scrollbarAt(hit, pRing, false)

			pMid = Point{track.X + track.Width/2, track.Y + track.Height/2}
			gotMidVis, _ = f.scrollbarAt(f.hitTest(pMid), pMid, true)
		})
		if ringHit != "bg/scroller" {
			t.Fatalf("point on TR border ring %v hit %q, want \"bg/scroller\"", pRing, ringHit)
		}
		if gotRingVis != nil || gotRingAll != nil {
			t.Fatalf("scrollbarAt clipped TR corner returned (%v, %v), want (nil, nil)", gotRingVis, gotRingAll)
		}
		if gotMidVis == nil || gotMidVis.id != "bg/scroller" {
			t.Fatalf("scrollbarAt visible mid-track %v returned %v, want bg/scroller", pMid, gotMidVis)
		}
		h.HoverAt(pRing.X, pRing.Y)
		h.do(func() { hoverAtRing = h.w.scrollbarHover(h.w.presented).id })
		if hoverAtRing != "" {
			t.Fatalf("scrollbarHover at clipped TR corner = %q, want empty", hoverAtRing)
		}
	})
}

// BenchmarkRoundedCornersFrame measures 500 per-corner rounded cards with
// per-side borders, shadows, and logical corners (half LTR, half RTL) per ADR-057 §6.4.
func BenchmarkRoundedCornersFrame(b *testing.B) {
	const count = 500
	ids := make([]string, count)
	for i := range count {
		ids[i] = fmt.Sprintf("card-%d", i)
	}
	v := newView(func(cx *Cx) Element {
		th := cx.Theme()
		root := Div().ID("root").Row().FlexWrap().Gap(6).Padding(8)
		for i := range count {
			dir := LayoutDirectionLeftToRight
			if i%2 == 1 {
				dir = LayoutDirectionRightToLeft
			}
			card := Div().ID(ids[i]).LayoutDirection(dir).Width(96).Height(44).
				Background(th.Surface).BorderColor(th.Border).
				BorderTopWidth(1).BorderEndWidth(2).BorderBottomWidth(1).BorderStartWidth(3).
				RadiusTopStart(12).RadiusTopEnd(4).RadiusBottomEnd(8).RadiusBottomStart(2).
				Shadow(shadowSmPreset)
			root.Child(card)
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 1200, Height: 900, ManualClock: true})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs[0])
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
		})
	}
}

// Keep color package referenced cleanly if pixel assertions are added later.
var _ = color.RGBA{}
