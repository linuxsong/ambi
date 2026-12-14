package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

// verifySceneMaskChainIntegrity asserts that every clip mask Parent reference
// and depth bound in sc is acyclic, in bounds, and within scene.MaxClipMaskDepth.
func verifySceneMaskChainIntegrity(t *testing.T, sc *scene.Scene) {
	t.Helper()
	for i, cl := range sc.Clips {
		if cl.MaskIndex < 0 {
			continue
		}
		if int(cl.MaskIndex) >= len(sc.ClipMasks) {
			t.Fatalf("clip[%d].MaskIndex = %d out of range (%d masks)", i, cl.MaskIndex, len(sc.ClipMasks))
		}
		depth := 0
		for cur := cl.MaskIndex; cur >= 0; cur = sc.ClipMasks[cur].Parent {
			if int(cur) >= len(sc.ClipMasks) {
				t.Fatalf("clipMask parent %d out of range (%d masks)", cur, len(sc.ClipMasks))
			}
			depth++
			if depth > scene.MaxClipMaskDepth {
				t.Fatalf("clip[%d] mask chain depth %d exceeds MaxClipMaskDepth %d", i, depth, scene.MaxClipMaskDepth)
			}
		}
	}
}

func TestNestedRoundedClipsSceneChainAndOverflow(t *testing.T) {
	t.Run("multiLevelPerCornerAndTextInputs", func(t *testing.T) {
		rgba := image.NewRGBA(image.Rect(0, 0, 16, 32))
		for i := 0; i < len(rgba.Pix); i += 4 {
			rgba.Pix[i], rgba.Pix[i+1], rgba.Pix[i+2], rgba.Pix[i+3] = 240, 60, 40, 255
		}
		img := NewImage(rgba)
		tfVal := "hello rounded input"
		sfVal := "search query"
		edVal := "line1\nline2"

		v := newView(func(*Cx) Element {
			return Div().ID("lvl1").Width(240).Height(220).OverflowHidden().
				RadiusTopLeft(32).RadiusBottomRight(24).
				BorderColor(RGB(0x222222)).BorderTopWidth(4).BorderLeftWidth(8).BorderRightWidth(6).BorderBottomWidth(4).
				Child(
					Div().ID("lvl2").Width(200).Height(180).OverflowHidden().
						RadiusTopRight(20).RadiusBottomLeft(16).Padding(6).
						Child(
							Div().ID("lvl3").Column().Gap(6).OverflowHidden().Radius(14).
								Child(
									Image(img).ID("cover_img").Width(160).Height(36).Fit(FitCover).
										BorderColor(Transparent).BorderTopWidth(2).BorderRightWidth(8).BorderBottomWidth(2).BorderLeftWidth(4).
										RadiusTopRight(16),
									TextField("tf", tfVal).Width(160).Height(32).Radius(16).
										OnChange(func(_ *Cx, s string) { tfVal = s }),
									SearchField("sf", sfVal).Width(160).Height(32).Radius(16).
										OnChange(func(_ *Cx, s string) { sfVal = s }),
									Editor("ed", edVal).Width(160).Height(40).Radius(12).
										OnChange(func(_ *Cx, s string) { edVal = s }),
								),
						),
				)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 280, Scale: 2, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			verifySceneMaskChainIntegrity(t, sc)
			maxChain := 0
			hasInsetChildWithParent := false
			for _, cl := range sc.Clips {
				if cl.MaskIndex < 0 {
					continue
				}
				d := 0
				for cur := cl.MaskIndex; cur >= 0; cur = sc.ClipMasks[cur].Parent {
					d++
				}
				if d > maxChain {
					maxChain = d
				}
				m := sc.ClipMasks[cl.MaskIndex]
				if m.Parent >= 0 && m.Insets != ([4]float32{}) {
					hasInsetChildWithParent = true
				}
			}
			// Outer nonuniform card -> lvl2 -> lvl3 -> inner rounded image/field/editor.
			if maxChain < 4 {
				t.Fatalf("max mask chain depth = %d, want >= 4", maxChain)
			}
			if !hasInsetChildWithParent {
				t.Fatalf("expected inset rounded clip chained to outer parent mask, ClipMasks=%+v", sc.ClipMasks)
			}
		})
	})

	t.Run("depthExceedingMaxClipMaskDepth", func(t *testing.T) {
		const totalDepth = scene.MaxClipMaskDepth + 4
		v := newView(func(*Cx) Element {
			var inner Element = Div().ID("leaf").Width(120).Height(120).Background(RGB(0x00ff00))
			for i := totalDepth - 1; i >= 0; i-- {
				d := Div().Width(120).Height(120).OverflowHidden()
				if i == 0 {
					d.ID("outer_tl").RadiusTopLeft(40)
				} else if i == totalDepth-1 {
					d.ID("inner_br").RadiusBottomRight(28)
				} else {
					d.RadiusBottomLeft(8)
				}
				inner = d.Child(inner)
			}
			return Div().Width(160).Height(160).Child(inner)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, Scale: 2, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			verifySceneMaskChainIntegrity(t, sc)
			if len(sc.Layers) == 0 {
				t.Fatalf("expected auto-inserted offscreen layer for depth %d > %d", totalDepth, scene.MaxClipMaskDepth)
			}
			hasLayerCmd := false
			for _, cmd := range sc.Cmds {
				if cmd.Kind == scene.CmdLayer {
					hasLayerCmd = true
					break
				}
			}
			if !hasLayerCmd {
				t.Fatal("expected CmdLayer in scene commands for > MaxClipMaskDepth nesting")
			}
		})
	})

	t.Run("scrollZoomOwnInkCullAndCopyFrom", func(t *testing.T) {
		showExit := true
		var v *viewFunc
		v = newView(func(*Cx) Element {
			list := Div().ID("scroller").Column().Width(100).Height(80).OverflowYScroll().
				RadiusTopLeft(24).RadiusBottomRight(24).
				Child(
					Div().Width(90).Height(85).Shrink(0).Background(RGB(0x111111)),
				)
			if showExit {
				list.Child(
					Div().ID("exit_card").Width(90).Height(40).Shrink(0).OverflowHidden().RadiusTopRight(16).
						Background(RGB(0x224466)).Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Width(90).Height(40).Background(RGB(0x336699))),
				)
			}
			list.Child(
				Div().Width(90).Height(40).Shrink(0).OverflowHidden().Radius(10).
					Child(Div().Width(90).Height(40).Background(RGB(0xff0000))),
			)
			return Div().Width(240).Height(220).ContentTransform(Transform{Scale: 2}).Child(list)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, Scale: 2, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		redScene := toSceneColor(RGB(0xff0000), 1)
		// Initially far_card lies below the 80-unit (160 after zoom=2) scroller box and is culled by ownInk.
		h.do(func() {
			sc := h.w.presented.scene
			verifySceneMaskChainIntegrity(t, sc)
			for _, q := range sc.Quads {
				if q.Fill == redScene {
					t.Fatalf("far_red quad unexpectedly painted before scroll: %+v", q)
				}
			}
		})

		// Scroll down so far_card enters the zoomed rounded scroller (130 window px = 65 local units).
		if err := h.Scroll("scroller", 130); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		h.do(func() {
			sc := h.w.presented.scene
			verifySceneMaskChainIntegrity(t, sc)
			foundRed := false
			for _, q := range sc.Quads {
				if q.Fill == redScene {
					foundRed = true
					break
				}
			}
			if !foundRed {
				t.Fatal("expected far_red quad inside zoomed rounded scroller after scroll")
			}
			// Zoom=2 * scale=2 => scroller radii 24 logical -> 96 physical.
			foundScaledRadius := false
			for _, m := range sc.ClipMasks {
				if m.Radii[0] == 96 && m.Radii[2] == 96 {
					foundScaledRadius = true
					break
				}
			}
			if !foundScaledRadius {
				t.Fatalf("expected zoomed scaled radius 96 in ClipMasks, got %+v", sc.ClipMasks)
			}
		})

		// Trigger Exit(Fade) inside the zoomed rounded scroller so scene.CopyFrom replays
		// the nested rounded clip mask chain for exiting ghost commands.
		update(h, v, func() { showExit = false })
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		if !h.Animating() {
			t.Fatal("expected exit animation to be active during CopyFrom ghost replay")
		}
		h.do(func() {
			verifySceneMaskChainIntegrity(t, h.w.presented.scene)
		})

		// Finish exit transition and verify incremental cleanliness.
		h.Advance(100 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			verifySceneMaskChainIntegrity(t, h.w.presented.scene)
		})
	})
}

func TestNestedRoundedClipsGPUPixels(t *testing.T) {
	const scale = 2.0
	redFill := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := 0; i < len(redFill.Pix); i += 4 {
		redFill.Pix[i], redFill.Pix[i+1], redFill.Pix[i+2], redFill.Pix[i+3] = 255, 0, 0, 255
	}
	redImg := NewImage(redFill)

	const deepLevels = scene.MaxClipMaskDepth + 3
	v := newView(func(*Cx) Element {
		var zoomedLeaf Element = Div().ID("zoom_leaf").Width(56).Height(56).Background(RGB(0x0000ff))
		for i := deepLevels - 1; i >= 0; i-- {
			d := Div().Width(56).Height(56).OverflowHidden()
			switch i {
			case 0:
				d.ID("zoom_outer").RadiusTopLeft(24) // * zoom(2) = 48 logical
			case deepLevels - 1:
				d.ID("zoom_inner").RadiusBottomRight(20) // * zoom(2) = 40 logical
			default:
				d.RadiusBottomLeft(4)
			}
			zoomedLeaf = d.Child(zoomedLeaf)
		}

		return Div().Row().Gap(20).Padding(16).SizeFull().Background(RGB(0x000000)).Child(
			// Block 1: Outer TL/BR r=56 nested over Inner TR/BL r=48 wrapping a FitCover red image
			// with nonuniform borders -> chains all 3 levels (outer -> inner -> image inset clip).
			Div().ID("card_outer").Width(120).Height(120).OverflowHidden().
				RadiusTopLeft(56).RadiusBottomRight(56).
				Child(
					Div().Width(120).Height(120).OverflowHidden().
						RadiusTopRight(48).RadiusBottomLeft(48).
						Child(
							Image(redImg).Width(120).Height(120).Fit(FitCover).
								BorderColor(Transparent).BorderTopWidth(2).BorderRightWidth(8).BorderBottomWidth(2).BorderLeftWidth(2),
						),
				),
			// Block 2: Zoom=2 + >32 deep nested layers testing automatic offscreen splitting + zoom.
			Div().Width(112).Height(112).ContentTransform(Transform{Scale: 2}).Child(
				zoomedLeaf,
			),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, Scale: scale, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	cardB := presentedNode(h, "card_outer").bounds
	zoomB := presentedNode(h, "zoom_outer").bounds

	atLogical := func(lx, ly float32) color.RGBA {
		px := int(math.Floor(float64(lx) * scale))
		py := int(math.Floor(float64(ly) * scale))
		return img.RGBAAt(px, py)
	}
	wantRGB := func(name string, got color.RGBA, r, g, b uint8) {
		t.Helper()
		if got.R != r || got.G != g || got.B != b || got.A != 255 {
			t.Errorf("%s: pixel = %v, want (%d,%d,%d,255)", name, got, r, g, b)
		}
	}

	// Block 1 assertions:
	// Center is bright red.
	wantRGB("card center", atLogical(cardB.X+60, cardB.Y+60), 255, 0, 0)
	// TL (8,8) and BR (112,112) lie inside card_inner straight corners, clipped only by card_outer r=56.
	wantRGB("card outer TL cut", atLogical(cardB.X+8, cardB.Y+8), 0, 0, 0)
	wantRGB("card outer BR cut", atLogical(cardB.X+112, cardB.Y+112), 0, 0, 0)
	// TR (112,8) and BL (8,112) lie inside card_outer straight corners, clipped by card_inner r=48.
	wantRGB("card inner TR cut", atLogical(cardB.X+112, cardB.Y+8), 0, 0, 0)
	wantRGB("card inner BL cut", atLogical(cardB.X+8, cardB.Y+112), 0, 0, 0)
	// Nonuniform transparent right border=8 clips out (115,60), while left border=2 keeps (4,60).
	wantRGB("card right inset cut", atLogical(cardB.X+115, cardB.Y+60), 0, 0, 0)
	wantRGB("card left inside inset", atLogical(cardB.X+4, cardB.Y+60), 255, 0, 0)
	// Smooth anti-aliased boundary pixel along the outer TL r=56 arc (dx = dy = 56*(1 - 1/sqrt(2))).
	arcOff := float32(56 * (1 - 1/math.Sqrt2))
	arcPx := atLogical(cardB.X+arcOff, cardB.Y+arcOff)
	if arcPx.R == 0 || arcPx.R == 255 || arcPx.G != 0 || arcPx.B != 0 || arcPx.A != 255 {
		t.Errorf("card outer TL arc pixel = %v, want smooth anti-aliased red", arcPx)
	}

	// Block 2 assertions (zoom=2 -> 112x112 box, TL=48, BR=40, >32 depth auto-layer):
	wantRGB("zoom deep center", atLogical(zoomB.X+56, zoomB.Y+56), 0, 0, 255)
	// TL (8,8) cut by depth-1 outer TL r=48 (after zoom*2), preserved across auto-layer.
	wantRGB("zoom deep outer TL cut", atLogical(zoomB.X+8, zoomB.Y+8), 0, 0, 0)
	// BR (104,104) cut by deepest level BR r=40 inside auto-layer.
	wantRGB("zoom deep inner BR cut", atLogical(zoomB.X+104, zoomB.Y+104), 0, 0, 0)
	// Straight TR (104,8) and BL (8,104) inside depth 1 & deepest stay blue.
	wantRGB("zoom deep TR keep", atLogical(zoomB.X+104, zoomB.Y+8), 0, 0, 255)
	wantRGB("zoom deep BL keep", atLogical(zoomB.X+8, zoomB.Y+104), 0, 0, 255)
}

func TestNestedRoundedClipsInputHitAndGPUPixels(t *testing.T) {
	const scale = 2.0
	tfVal := "abc"
	edVal := "def"

	v := newView(func(*Cx) Element {
		return Div().SizeFull().Background(RGB(0x000000)).Child(
			Div().ID("outer_clip").Width(200).Height(200).OverflowHidden().
				RadiusTopLeft(60).RadiusBottomRight(60).
				Child(
					Div().ID("inner_clip").SizeFull().OverflowHidden().
						RadiusTopRight(48).RadiusBottomLeft(48).Column().
						Child(
							TextField("tf_clip", tfVal).Width(200).Height(100).Radius(0).BorderWidth(0).Background(RGB(0xff0000)).
								OnChange(func(_ *Cx, s string) { tfVal = s }),
							Editor("ed_clip", edVal).Width(200).Height(100).Radius(0).BorderWidth(0).Background(RGB(0x0000ff)).
								OnChange(func(_ *Cx, s string) { edVal = s }),
						),
				),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 220, Scale: scale, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		sc := h.w.presented.scene
		verifySceneMaskChainIntegrity(t, sc)
		if len(sc.Layers) != 0 {
			t.Fatalf("expected 0 offscreen layers for nested Div input clip, got %d", len(sc.Layers))
		}
	})

	const tfID = "outer_clip/inner_clip/tf_clip"
	const edID = "outer_clip/inner_clip/ed_clip"
	tfB := presentedNode(h, tfID).bounds
	edB := presentedNode(h, edID).bounds

	// Hit-test isolation: corners inside TextField/Editor rectangular bounds but outside
	// ancestor rounded clip intersections must not focus or accept typed input.
	for _, tc := range []struct {
		name string
		x, y float32
	}{
		{"tf_outer_TL_corner", tfB.X + 8, tfB.Y + 8},
		{"tf_inner_TR_corner", tfB.X + 192, tfB.Y + 8},
		{"ed_inner_BL_corner", edB.X + 8, edB.Y + 92},
		{"ed_outer_BR_corner", edB.X + 192, edB.Y + 92},
	} {
		h.ClickAt(tc.x, tc.y)
		if got := h.Focused(); got != "" {
			t.Fatalf("%s click at (%.1f,%.1f) focused %q, want empty", tc.name, tc.x, tc.y, got)
		}
		h.Type("MISS")
		if tfVal != "abc" || edVal != "def" {
			t.Fatalf("%s typed unexpectedly altered text: tf=%q ed=%q", tc.name, tfVal, edVal)
		}
	}

	// Clicking inside the clipped intersection focuses each input and routes text properly.
	h.ClickAt(tfB.X+100, tfB.Y+50)
	if got := h.Focused(); got != tfID {
		t.Fatalf("inside tf focus = %q, want %s", got, tfID)
	}
	h.Type("_OK")
	if tfVal != "abc_OK" {
		t.Fatalf("tfVal after Type = %q, want abc_OK", tfVal)
	}

	h.ClickAt(edB.X+100, edB.Y+50)
	if got := h.Focused(); got != edID {
		t.Fatalf("inside ed focus = %q, want %s", got, edID)
	}
	h.Type("_ED")
	if edVal != "def_ED" {
		t.Fatalf("edVal after Type = %q, want def_ED", edVal)
	}

	// GPU pixel clipping of the raw TextField & Editor controls without any Image overlay.
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	atLogical := func(lx, ly float32) color.RGBA {
		return img.RGBAAt(int(math.Floor(float64(lx)*scale)), int(math.Floor(float64(ly)*scale)))
	}
	wantRGB := func(name string, got color.RGBA, r, g, b uint8) {
		t.Helper()
		if got.R != r || got.G != g || got.B != b || got.A != 255 {
			t.Errorf("%s: pixel = %v, want (%d,%d,%d,255)", name, got, r, g, b)
		}
	}
	wantRGB("tf outer TL clipped black", atLogical(tfB.X+8, tfB.Y+8), 0, 0, 0)
	wantRGB("tf inner TR clipped black", atLogical(tfB.X+192, tfB.Y+8), 0, 0, 0)
	wantRGB("tf sharp inside corner (BL of tf_clip)", atLogical(tfB.X+8, tfB.Y+92), 255, 0, 0)
	wantRGB("tf sharp inside corner (BR of tf_clip)", atLogical(tfB.X+192, tfB.Y+92), 255, 0, 0)
	wantRGB("ed inner BL clipped black", atLogical(edB.X+8, edB.Y+92), 0, 0, 0)
	wantRGB("ed outer BR clipped black", atLogical(edB.X+192, edB.Y+92), 0, 0, 0)
	wantRGB("ed sharp inside corner (TL of ed_clip)", atLogical(edB.X+8, edB.Y+8), 0, 0, 255)
	wantRGB("ed sharp inside corner (TR of ed_clip)", atLogical(edB.X+192, edB.Y+8), 0, 0, 255)
}

func TestNestedRoundedClipsCopyFromWithCanvasVerifyIncremental(t *testing.T) {
	// P2-5: An exiting container holding actual child geometry inside nested
	// OverflowHidden rounded clips runs PushLayer -> CopyFrom (updating copyMaskMap
	// and copyEpoch) when its host container finishes painting, strictly BEFORE the
	// later sibling Canvas runs verifyCanvas (Scene.Clone + firstFrameDifference).
	show := true
	tick := 0
	v := newView(func(*Cx) Element {
		host := Div().ID("ghost_host").Width(100).Height(100)
		if show {
			host.Child(
				Div().ID("exiting").Width(80).Height(80).OverflowHidden().Radius(16).
					Exit(Motion{X: 20, Scale: 0.5, Opacity: 0.5}).ExitTiming(Timing{Duration: 100 * time.Millisecond, Easing: Linear}).
					Child(
						Div().Width(80).Height(80).OverflowHidden().RadiusTopLeft(12).
							Child(Div().Width(80).Height(80).Background(RGB(0xff0000))),
					),
			)
		}
		return Div().ID("root").Column().SizeFull().Background(RGB(0x000000)).Child(
			host,
			Canvas(func(p *Painter) {
				_ = tick
				p.FillRect(4, 4, 24, 24, RGB(0x00ff00))
			}).ID("sibling_canvas").Width(40).Height(40),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Toggle show=false to start Exit animation -> ghost_host paints exiting ghost via
	// explicit PushLayer + CopyFrom (populating copyMaskMap/copyEpoch) strictly BEFORE sibling Canvas!
	update(h, v, func() { show = false })
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if !h.Animating() {
		t.Fatal("expected exit transition active during CopyFrom + Canvas verification")
	}
	h.do(func() {
		sc := h.w.presented.scene
		if len(sc.Layers) == 0 || len(sc.ClipMasks) < 2 {
			t.Fatalf("expected explicit compositing layer and copied rounded clip masks before Canvas, got layers=%d masks=%d",
				len(sc.Layers), len(sc.ClipMasks))
		}
		verifySceneMaskChainIntegrity(t, sc)
	})

	// Second incremental frame while ghost continues: Scene.Reset must clear copyMaskMap
	// & copyEpoch cleanly so Clone and incremental verification stay aligned.
	update(h, v, func() { tick++ })
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
}

// TestNestedRoundedClipsHitAtDepthBoundaries pairs hit testing with pixels
// at scene.MaxClipMaskDepth nested rounded clips, one more, twice as many
// and one more: past each multiple the scene draws through segment layers,
// and hits must still follow every level's corners.
func TestNestedRoundedClipsHitAtDepthBoundaries(t *testing.T) {
	const scale = 2
	for _, depth := range []int{scene.MaxClipMaskDepth, scene.MaxClipMaskDepth + 1, 2 * scene.MaxClipMaskDepth, 2*scene.MaxClipMaskDepth + 1} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			v := newView(func(*Cx) Element {
				var inner Element = Div().ID("leaf").Width(120).Height(120).Background(RGB(0x00ff00))
				for i := depth - 1; i >= 0; i-- {
					d := Div().Width(120).Height(120).OverflowHidden()
					switch i {
					case 0:
						d.RadiusTopLeft(40)
					case depth - 1:
						d.RadiusBottomRight(28)
					default:
						d.RadiusBottomLeft(float32(4 + i%8))
					}
					inner = d.Child(inner)
				}
				return Div().Width(160).Height(160).Background(RGB(0x000000)).Child(inner)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, Scale: scale})
			defer h.Close()
			noErrors(t, h)
			var leaf *node
			var layers int
			h.do(func() {
				var find func(n *node)
				find = func(n *node) {
					if strings.HasSuffix(n.id, "leaf") {
						leaf = n
					}
					for _, c := range n.children {
						find(c)
					}
				}
				find(h.w.presented.root)
				layers = len(h.w.presented.scene.Layers)
				verifySceneMaskChainIntegrity(t, h.w.presented.scene)
			})
			if leaf == nil {
				t.Fatal("no leaf")
			}
			if want := (depth - 1) / scene.MaxClipMaskDepth; layers != want {
				t.Fatalf("scene layers = %d, want %d segments", layers, want)
			}
			b := leaf.bounds
			img, err := h.Screenshot()
			if err != nil && !errors.Is(err, ErrNoRenderer) {
				t.Fatal(err)
			}
			if img == nil {
				t.Log("no renderer: hits only")
			}
			for _, p := range []struct {
				name string
				x, y float32
				in   bool
			}{
				{"center", b.X + 60, b.Y + 60, true},
				{"top right, never rounded", b.X + 118, b.Y + 2, true},
				{"top left, outermost level", b.X + 2, b.Y + 2, false},
				{"bottom left, middle levels", b.X + 1, b.Y + 119, false},
				{"bottom right, innermost level", b.X + 118, b.Y + 118, false},
			} {
				var hit *node
				h.do(func() { hit = h.w.presented.hitTest(Point{X: p.x, Y: p.y}) })
				if (hit == leaf) != p.in {
					t.Errorf("%s (%v,%v): hit %v, want leaf %v", p.name, p.x, p.y, describeNode(hit), p.in)
				}
				if img == nil {
					continue
				}
				px := img.RGBAAt(int(p.x*scale)+1, int(p.y*scale)+1)
				if green := px.G == 255 && px.R == 0; green != p.in {
					t.Errorf("%s: pixel %v, want leaf color %v", p.name, px, p.in)
				}
			}
		})
	}
}
