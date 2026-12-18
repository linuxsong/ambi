package ui

import (
	"errors"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

func debugSceneQuads(h *Headless) []scene.Quad {
	var out []scene.Quad
	h.do(func() {
		out = slices.Clone(h.w.presented.scene.Quads)
	})
	return out
}

func debugColorNear(a, b scene.Color) bool {
	const eps = 1e-4
	return math.Abs(float64(a.R-b.R)) < eps &&
		math.Abs(float64(a.G-b.G)) < eps &&
		math.Abs(float64(a.B-b.B)) < eps &&
		math.Abs(float64(a.A-b.A)) < eps
}

func findBorderQuad(quads []scene.Quad, bounds scene.Rect, col scene.Color) bool {
	for _, q := range quads {
		if q.Bounds == bounds && q.Fill.A == 0 && q.BorderWidth == debugBorderPx && debugColorNear(q.BorderColor, col) {
			return true
		}
	}
	return false
}

func findFillQuad(quads []scene.Quad, bounds scene.Rect, col scene.Color) bool {
	for _, q := range quads {
		if q.Bounds == bounds && q.BorderWidth == 0 && debugColorNear(q.Fill, col) {
			return true
		}
	}
	return false
}

func countQuadsWithColor(quads []scene.Quad, col scene.Color, isBorder bool) int {
	n := 0
	for _, q := range quads {
		if isBorder {
			if q.Fill.A == 0 && q.BorderWidth == debugBorderPx && debugColorNear(q.BorderColor, col) {
				n++
			}
		} else {
			if q.BorderWidth == 0 && debugColorNear(q.Fill, col) {
				n++
			}
		}
	}
	return n
}

func TestDebugLayoutParseEnv(t *testing.T) {
	t.Parallel()
	if debugLayoutOff != 0 || debugLayoutBounds != 1 || debugLayoutDefault != 0b111 || debugLayoutAll != 0b1111 {
		t.Fatalf("unexpected bitmask layout: off=%b bounds=%b default=%b all=%b",
			debugLayoutOff, debugLayoutBounds, debugLayoutDefault, debugLayoutAll)
	}
	cases := []struct {
		raw     string
		want    debugLayoutFlags
		wantErr bool
	}{
		{raw: "", want: debugLayoutOff},
		{raw: "   ", want: debugLayoutOff},
		{raw: "0", want: debugLayoutOff},
		{raw: "off", want: debugLayoutOff},
		{raw: " OFF ", want: debugLayoutOff},
		{raw: "1", want: debugLayoutDefault},
		{raw: "all", want: debugLayoutAll},
		{raw: "ALL", want: debugLayoutAll},
		{raw: "box", want: debugLayoutAll},
		{raw: "  BoX  ", want: debugLayoutAll},
		{raw: "bounds", want: debugLayoutBounds},
		{raw: "clip", want: debugLayoutClip},
		{raw: "zero", want: debugLayoutZeroSize},
		{raw: "padding", want: debugLayoutPadding},
		{raw: "bounds,padding", want: debugLayoutBounds | debugLayoutPadding},
		{raw: " Bounds , Clip , Zero ", want: debugLayoutDefault},
		{raw: "1,padding", want: debugLayoutAll},
		{raw: "true", want: debugLayoutOff, wantErr: true},
		{raw: "foo", want: debugLayoutOff, wantErr: true},
		{raw: "bounds,foo", want: debugLayoutOff, wantErr: true},
		{raw: ",", want: debugLayoutOff, wantErr: true},
		{raw: "bounds,", want: debugLayoutOff, wantErr: true},
		{raw: "0,bounds", want: debugLayoutOff, wantErr: true},
		{raw: "off,clip", want: debugLayoutOff, wantErr: true},
	}
	for _, tc := range cases {
		got, err := parseDebugLayoutEnv(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseDebugLayoutEnv(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("parseDebugLayoutEnv(%q) = %08b, want %08b", tc.raw, got, tc.want)
		}
		if tc.wantErr {
			msg := err.Error()
			for _, token := range []string{"1", "all", "bounds", "clip", "zero", "padding"} {
				if !strings.Contains(msg, token) {
					t.Errorf("parseDebugLayoutEnv(%q) error %q missing valid token %q", tc.raw, msg, token)
				}
			}
		}
	}
}

func TestDebugLayoutInvalidEnvWarnsOnceAndStarts(t *testing.T) {
	t.Setenv(debugLayoutEnv, "bogus")
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(100).Height(60)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	// Open a second window on the same App: warning must be deduplicated once per app.
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{Width: 160, Height: 100}, newView(func(cx *Cx) Element {
			return Div().ID("second").Size(50)
		}))
	})
	h.Settle()

	errs := h.Errors()
	if len(errs) != 1 {
		t.Fatalf("got %d errors (%v), want exactly 1 deduplicated warning", len(errs), errs)
	}
	if !strings.Contains(errs[0].Error(), debugLayoutEnv) || !strings.Contains(errs[0].Error(), "bounds") {
		t.Fatalf("unexpected warning message: %v", errs[0])
	}
	if got := len(debugSceneQuads(h)); got != 0 {
		t.Fatalf("invalid env must disable overlay, got %d quads", got)
	}
}

func TestDebugLayoutOffZeroOverhead(t *testing.T) {
	mkView := func() View {
		return newView(func(cx *Cx) Element {
			return Div().ID("root").Padding(10).Column().Gap(6).
				Child(Div().ID("box").Width(60).Height(30).Background(RGB(0x224466))).
				Child(Text("Hello").ID("label"))
		})
	}
	t.Setenv(debugLayoutEnv, "")
	base := NewHeadless(mkView(), HeadlessOptions{Width: 240, Height: 160})
	defer base.Close()
	var baseQuads []scene.Quad
	var baseCmds []scene.Cmd
	base.do(func() {
		baseQuads = slices.Clone(base.w.presented.scene.Quads)
		baseCmds = slices.Clone(base.w.presented.scene.Cmds)
	})

	for _, val := range []string{"0", "off", "OFF"} {
		t.Setenv(debugLayoutEnv, val)
		h := NewHeadless(mkView(), HeadlessOptions{Width: 240, Height: 160})
		var quads []scene.Quad
		var cmds []scene.Cmd
		h.do(func() {
			quads = slices.Clone(h.w.presented.scene.Quads)
			cmds = slices.Clone(h.w.presented.scene.Cmds)
		})
		h.Close()
		if !slices.Equal(quads, baseQuads) || !slices.Equal(cmds, baseCmds) {
			t.Fatalf("AMBI_DEBUG_LAYOUT=%q altered scene: quads=%d/%d cmds=%d/%d",
				val, len(quads), len(baseQuads), len(cmds), len(baseCmds))
		}
	}
}

func TestDebugLayoutVisualEncodingAndNoiseReduction(t *testing.T) {
	t.Run("flags and primitives", func(t *testing.T) {
		imgData := image.NewRGBA(image.Rect(0, 0, 2, 2))
		img := NewImage(imgData)
		mkView := func() View {
			return newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Padding(10).
					Child(Div().ID("card").Width(120).Height(40).Padding(6).
						Child(Text("Hi").ID("txt"))).
					Child(Div().ID("row").Row().Gap(4).
						Child(Image(img).ID("pic").Size(20)).
						Child(Icon(IconFile).ID("ico").Size(16)).
						Child(TextField("tf", "").Width(60).Height(24))).
					Child(Div().ID("clipped").Width(80).Height(30).Border(2, Black).OverflowHidden().
						Child(Div().ID("inside").Width(40).Height(20))).
					Child(Div().ID("zero_both").Size(0)).
					Child(Div().ID("zero_h").Width(50).Height(0)).
					Child(Div().ID("zero_w").Width(0).Height(20)).
					Child(Div().ID("thin").Width(40).Height(1)).
					Child(Div().ID("hidden_box").Size(30).Hidden(true)).
					Child(Div().ID("anchor").Size(20).
						Child(Anchored(Div().ID("popup").Width(60).Height(24).Child(Text("pop").ID("pop_txt")))))
			})
		}

		// Default "1" = bounds, clip, zero (no padding strips).
		t.Setenv(debugLayoutEnv, "1")
		hDef := NewHeadless(mkView(), HeadlessOptions{Width: 320, Height: 260})
		defer hDef.Close()
		defQuads := debugSceneQuads(hDef)
		if got := countQuadsWithColor(defQuads, debugColorPadding, false); got != 0 {
			t.Fatalf("AMBI_DEBUG_LAYOUT=1 must not emit padding strips, got %d", got)
		}
		if countQuadsWithColor(defQuads, debugColorContainer, true) == 0 {
			t.Fatal("missing container bounds quad")
		}
		if countQuadsWithColor(defQuads, debugColorLeaf, true) < 3 {
			t.Fatalf("expected leaf bounds quads for text/image/icon/field, got %d", countQuadsWithColor(defQuads, debugColorLeaf, true))
		}
		if countQuadsWithColor(defQuads, debugColorLayer, true) == 0 {
			t.Fatal("missing anchored layer bounds quad")
		}
		if countQuadsWithColor(defQuads, debugColorClip, true) == 0 {
			t.Fatal("missing clip viewport quad")
		}
		if countQuadsWithColor(defQuads, debugColorZero, false) != 3 {
			t.Fatalf("expected 3 zero-size markers (both, zero_h, zero_w), got %d", countQuadsWithColor(defQuads, debugColorZero, false))
		}

		// Full "all" adds padding strips and verifies exact coordinates.
		t.Setenv(debugLayoutEnv, "all")
		hAll := NewHeadless(mkView(), HeadlessOptions{Width: 320, Height: 260})
		defer hAll.Close()
		allQuads := debugSceneQuads(hAll)

		// Verify card bounds, padding 4-strips, clipped viewport, zero markers, sub-2px thin strip, and hidden skip.
		var cardBox, clipPad, insideBox, zeroBoth, zeroH, zeroW, thinBox, hiddenBox, layerBox, popupLeafBox Rect
		hAll.do(func() {
			f := hAll.w.presented
			cardBox = f.byID.get("root/card").bounds
			clipPad = f.byID.get("root/clipped").paddingBox()
			insideBox = f.byID.get("root/clipped/inside").bounds
			zeroBoth = f.byID.get("root/zero_both").bounds
			zeroH = f.byID.get("root/zero_h").bounds
			zeroW = f.byID.get("root/zero_w").bounds
			thinBox = f.byID.get("root/thin").bounds
			hiddenBox = f.byID.get("root/hidden_box").bounds
			for _, c := range f.root.children {
				if c.windowSpace() {
					layerBox = c.bounds
					if len(c.children) > 0 {
						popupLeafBox = c.children[0].bounds
					}
				}
			}
		})

		toSR := func(r Rect) scene.Rect { return scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height} }
		borderIndex := func(r scene.Rect, col scene.Color) int {
			for i, q := range allQuads {
				if q.Bounds == r && q.Fill.A == 0 && q.BorderWidth == debugBorderPx && debugColorNear(q.BorderColor, col) {
					return i
				}
			}
			return -1
		}
		if !findBorderQuad(allQuads, toSR(cardBox), debugColorContainer) {
			t.Errorf("missing container border at %v", cardBox)
		}
		clipIdx := borderIndex(toSR(clipPad), debugColorClip)
		insideIdx := borderIndex(toSR(insideBox), debugColorContainer)
		if clipIdx < 0 {
			t.Errorf("missing clip viewport border at %v", clipPad)
		} else if insideIdx < 0 || clipIdx <= insideIdx {
			t.Errorf("clip viewport border (idx=%d) must be emitted after child border (idx=%d)", clipIdx, insideIdx)
		}
		layerIdx := borderIndex(toSR(layerBox), debugColorLayer)
		if layerIdx < 0 {
			t.Errorf("missing layer root border at %v", layerBox)
		} else if !popupLeafBox.Empty() {
			if childIdx := borderIndex(toSR(popupLeafBox), debugColorLeaf); childIdx >= 0 && layerIdx <= childIdx {
				t.Errorf("layer root border (idx=%d) must be emitted after child border (idx=%d)", layerIdx, childIdx)
			}
		}
		if !findFillQuad(allQuads, scene.Rect{X: zeroBoth.X, Y: zeroBoth.Y, W: 4, H: 4}, debugColorZero) {
			t.Errorf("missing 4x4 zero-size marker at (%v,%v)", zeroBoth.X, zeroBoth.Y)
		}
		if !findFillQuad(allQuads, scene.Rect{X: zeroH.X, Y: zeroH.Y, W: zeroH.Width, H: 2}, debugColorZero) {
			t.Errorf("missing 2px horizontal zero-height strip at %v", zeroH)
		}
		if !findFillQuad(allQuads, scene.Rect{X: zeroW.X, Y: zeroW.Y, W: 2, H: zeroW.Height}, debugColorZero) {
			t.Errorf("missing 2px vertical zero-width strip at %v", zeroW)
		}
		if !findFillQuad(allQuads, toSR(thinBox), debugColorContainer) {
			t.Errorf("sub-2px thin container should emit filled strip at %v", thinBox)
		}
		if findBorderQuad(allQuads, toSR(hiddenBox), debugColorContainer) {
			t.Errorf("hidden node must not emit debug quad")
		}
		// Card has uniform padding=6 on 120x40: verify all 4 non-overlapping strips.
		wantStrips := []scene.Rect{
			{X: cardBox.X, Y: cardBox.Y, W: 120, H: 6},
			{X: cardBox.X, Y: cardBox.Y + 34, W: 120, H: 6},
			{X: cardBox.X, Y: cardBox.Y + 6, W: 6, H: 28},
			{X: cardBox.X + 114, Y: cardBox.Y + 6, W: 6, H: 28},
		}
		for _, sr := range wantStrips {
			if !findFillQuad(allQuads, sr, debugColorPadding) {
				t.Errorf("missing padding strip %v", sr)
			}
		}
	})

	t.Run("duplicate wrapper dedup, presentational dimming, and collapsed toolbar items", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "bounds,zero")
		v := newView(func(cx *Cx) Element {
			pres := Div().Width(80).Height(24).Child(Text("inner"))
			pres.presentational = true
			return Div().ID("root").Column().Gap(4).
				Child(Div().ID("outer").Width(90).Height(30).
					Child(Div().SizeFull().
						Child(Div().SizeFull()))).
				Child(Div().ID("named_outer").Width(90).Height(30).
					Child(Div().ID("named_inner").SizeFull())).
				Child(pres).
				Child(Toolbar("tb").Width(90).OverflowMode(ToolbarOverflowMenu).
					Child(
						ToolbarItem(Button("b1", "One").Width(50)),
						ToolbarItem(Button("b2", "Two").Width(50)),
						ToolbarItem(Button("b3", "Three").Width(50)),
					))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 200})
		defer h.Close()
		quads := debugSceneQuads(h)

		var outerBox, namedBox, presBox, presTextBox Rect
		var collapsedFound bool
		h.do(func() {
			f := h.w.presented
			outerBox = f.byID.get("root/outer").bounds
			namedBox = f.byID.get("root/named_outer").bounds
			for _, c := range f.byID.get("root").children {
				if c.presentational {
					presBox = c.bounds
					presTextBox = c.children[0].bounds
				}
			}
			for _, id := range []string{"root/tb/b3", "root/tb/b2"} {
				if n := f.byID.get(id); n != nil && n.collapsed {
					collapsedFound = true
					break
				}
			}
		})

		countAt := func(r Rect, col scene.Color) int {
			sr := scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
			c := 0
			for _, q := range quads {
				if q.Bounds == sr && q.BorderWidth == debugBorderPx && debugColorNear(q.BorderColor, col) {
					c++
				}
			}
			return c
		}
		// Anonymous coinciding pass-through wrappers deduplicate to 1 border quad.
		if got := countAt(outerBox, debugColorContainer); got != 1 {
			t.Errorf("coinciding anonymous wrappers drew %d border quads at %v, want 1", got, outerBox)
		}
		// Named inner container with coinciding bounds is kept (2 borders: outer + named_inner).
		if got := countAt(namedBox, debugColorContainer); got != 2 {
			t.Errorf("coinciding named container drew %d border quads at %v, want 2", got, namedBox)
		}
		// Presentational container and its descendant leaf dim alpha by 0.45.
		dimDiv := debugColorContainer
		dimDiv.A *= debugPresentationalAlphaScale
		dimLeaf := debugColorLeaf
		dimLeaf.A *= debugPresentationalAlphaScale
		if !findBorderQuad(quads, scene.Rect{X: presBox.X, Y: presBox.Y, W: presBox.Width, H: presBox.Height}, dimDiv) {
			t.Errorf("presentational container missing dimmed border at %v", presBox)
		}
		if !findBorderQuad(quads, scene.Rect{X: presTextBox.X, Y: presTextBox.Y, W: presTextBox.Width, H: presTextBox.Height}, dimLeaf) {
			t.Errorf("presentational child text missing dimmed border at %v", presTextBox)
		}
		if !collapsedFound {
			t.Fatal("expected at least one toolbar item to collapse under narrow width")
		}
		// Collapsed toolbar items have zero layout bounds and must be skipped by isHidden(),
		// never producing zero-size warning markers.
		if got := countQuadsWithColor(quads, debugColorZero, false); got != 0 {
			t.Errorf("collapsed toolbar items emitted %d zero-size markers, want 0", got)
		}
	})
}

func TestDebugLayoutThreePaintPaths(t *testing.T) {
	t.Run("full build and hover color-only repaint", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "1")
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(10).Padding(10).
				Child(Div().ID("hover_btn").Width(80).Height(28).Background(RGB(0xdddddd)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xcccccc)) })).
				Child(Text("Ready").ID("status"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 140, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected frame errors: %v", errs)
		}

		var btnBox Rect
		var rendersBeforeHover int
		h.do(func() {
			btnBox = h.w.presented.byID.get("root/hover_btn").bounds
			rendersBeforeHover = h.w.renders
		})
		btnSR := scene.Rect{X: btnBox.X, Y: btnBox.Y, W: btnBox.Width, H: btnBox.Height}

		// Path 1: full build.
		if !findBorderQuad(debugSceneQuads(h), btnSR, debugColorContainer) {
			t.Fatal("path 1 (full build): missing debug border")
		}

		// Path 2: hover color-only repaint (tryPaintFrame).
		if err := h.Hover("root/hover_btn"); err != nil {
			t.Fatal(err)
		}
		var rendersAfterHover int
		var repainted bool
		h.do(func() {
			rendersAfterHover = h.w.renders
			repainted = h.w.presented.repainted
		})
		if rendersAfterHover != rendersBeforeHover || !repainted {
			t.Fatalf("expected color-only repaint path (renders %d->%d, repainted=%v)",
				rendersBeforeHover, rendersAfterHover, repainted)
		}
		if !findBorderQuad(debugSceneQuads(h), btnSR, debugColorContainer) {
			t.Fatal("path 2 (color-only repaint): debug border disappeared")
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("incremental verification failed on color-only repaint: %v", errs)
		}
	})

	t.Run("indicator and lifted motion repaint", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "1")
		moved := false
		var handle *Handle
		v := newView(func(cx *Cx) Element {
			handle = cx.Handle()
			card := Div().ID("mover").Width(40).Height(20).Background(RGB(0x336699)).
				AnimateLayoutAs("shared-card").
				Transition(200 * time.Millisecond).Ease(Linear)
			top := Div().ID("slot_a").Width(120).Height(40)
			bot := Div().ID("slot_b").Width(120).Height(40)
			if !moved {
				top.Child(card)
			} else {
				bot.Child(card)
			}
			return Div().ID("root").Column().Gap(10).Padding(10).
				Child(Div().ID("static_box").Width(80).Height(28)).
				Child(Spinner().ID("spin")).
				Child(top, bot)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 220, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		var staticBox Rect
		h.do(func() { staticBox = h.w.presented.byID.get("root/static_box").bounds })
		staticSR := scene.Rect{X: staticBox.X, Y: staticBox.Y, W: staticBox.Width, H: staticBox.Height}

		// Path 3: indicator / motion repaint (repaintFrame) including cross-parent lifted motion.
		handle.Update(func(cx *Cx) { moved = true })
		h.Settle()
		h.Advance(100 * time.Millisecond)

		var moverBounds Rect
		var fx motionFx
		var hasFx, repainted bool
		h.do(func() {
			n := h.w.presented.byID.get("root/slot_b/mover")
			moverBounds = n.bounds
			fx, hasFx = h.w.presented.motionOf(n)
			repainted = h.w.presented.repainted
		})
		if !repainted {
			t.Fatal("expected indicator/motion repaintFrame path on clock advance")
		}
		if !hasFx || !fx.flip || !fx.lift {
			t.Fatalf("expected active lifted layout motion mid-flight, got hasFx=%v fx=%+v", hasFx, fx)
		}
		wantMoving := scene.Rect{
			X: float32(math.Round(float64(moverBounds.X + fx.layout.X))),
			Y: float32(math.Round(float64(moverBounds.Y + fx.layout.Y))),
			W: float32(math.Round(float64(fx.size.Width))),
			H: float32(math.Round(float64(fx.size.Height))),
		}
		quads := debugSceneQuads(h)
		if !findBorderQuad(quads, staticSR, debugColorContainer) {
			t.Fatal("path 3 (motion/indicator repaint): static debug border disappeared")
		}
		if !findBorderQuad(quads, wantMoving, debugColorContainer) {
			t.Fatalf("path 3 (lifted motion): missing debug border at animated rect %v (layout bounds %v, fx %+v)",
				wantMoving, moverBounds, fx)
		}
		// Ensure overlay did not mutate retained node.bounds and incremental verification passed.
		h.do(func() {
			if got := h.w.presented.byID.get("root/slot_b/mover").bounds; got != moverBounds {
				t.Fatalf("node.bounds mutated by debug overlay: %v != %v", got, moverBounds)
			}
		})
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("incremental verification failed on motion repaint: %v", errs)
		}
	})
}

func TestDebugLayoutScrollClipAndContentTransform(t *testing.T) {
	t.Run("plainScroller shift, culling, and 4-edge partial clip", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "1")
		v := newView(func(cx *Cx) Element {
			sc := Div().ID("scroller").Width(160).Height(100).OverflowYScroll().Column()
			for i := range 8 {
				sc.Child(Div().ID("item" + string(rune('0'+i))).Height(40).Shrink(0))
			}
			return Div().ID("root").Padding(20).Child(sc)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180})
		defer h.Close()

		// Scroll down by 60 logical px:
		// Viewport is y in [20, 120].
		// item0: content y [20, 60] -> window [-40, 0]   (fully offscreen, culled)
		// item1: content y [60, 100] -> window [0, 40]   (top clipped, visible [20, 40])
		// item2: content y [100, 140] -> window [40, 80] (fully inside viewport)
		// item3: content y [140, 180] -> window [80, 120] (fully inside viewport)
		// item4: content y [180, 220] -> window [120, 160] (fully offscreen, culled)
		if err := h.Scroll("root/scroller", 60); err != nil {
			t.Fatal(err)
		}

		quads := debugSceneQuads(h)
		// Viewport orange clip border at [20, 20, 160, 100].
		if !findBorderQuad(quads, scene.Rect{X: 20, Y: 20, W: 160, H: 100}, debugColorClip) {
			t.Fatal("missing orange clip viewport border for scroller")
		}
		// Fully visible item2 shifted to y=40.
		if !findBorderQuad(quads, scene.Rect{X: 20, Y: 40, W: 160, H: 40}, debugColorContainer) {
			t.Fatal("missing shifted border quad for visible item2 at y=40")
		}
		// Partially clipped item1 (y in [0, 40], clipped at y=20): must emit bottom, left, right strips
		// and MUST NOT emit a synthetic top border at y=20!
		if findFillQuad(quads, scene.Rect{X: 20, Y: 20, W: 160, H: 1}, debugColorContainer) {
			t.Fatal("partially clipped item drew synthetic closing border along clip top edge")
		}
		wantEdges := []scene.Rect{
			{X: 20, Y: 39, W: 160, H: 1}, // bottom
			{X: 20, Y: 20, W: 1, H: 19},  // left (clipped top)
			{X: 179, Y: 20, W: 1, H: 19}, // right (clipped top)
		}
		for _, e := range wantEdges {
			if !findFillQuad(quads, e, debugColorContainer) {
				t.Errorf("missing clipped edge strip %v for partially visible item1", e)
			}
		}
		// Offscreen item0 and item4..7 must not emit quads outside [20, 120].
		for _, q := range quads {
			if debugColorNear(q.BorderColor, debugColorContainer) || debugColorNear(q.Fill, debugColorContainer) {
				if q.Bounds.Y < 0 || q.Bounds.Y >= 120 {
					// root itself is at y=0..180; ignore root's own border
					if q.Bounds != (scene.Rect{X: 0, Y: 0, W: 240, H: 180}) {
						t.Errorf("offscreen item leaked debug quad %+v", q)
					}
				}
			}
		}
	})

	t.Run("ContentTransform does not double-multiply zoom under HiDPI", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "all")
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").
				Child(Div().ID("stage").Width(200).Height(150).
					ContentTransform(Transform{Scale: 2, X: 10, Y: 15}).
					Child(Div().ID("inner").Width(30).Height(20).Padding(5)))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, Scale: 2})
		defer h.Close()

		var innerBounds Rect
		h.do(func() {
			innerBounds = h.w.presented.byID.get("root/stage/inner").bounds
		})
		// inner logical size under zoom=2 is 60x40 at (10, 15); at scale=2 physical rect is (20, 30, 120, 80).
		wantPhys := scene.Rect{
			X: innerBounds.X * 2,
			Y: innerBounds.Y * 2,
			W: innerBounds.Width * 2,
			H: innerBounds.Height * 2,
		}
		quads := debugSceneQuads(h)
		if !findBorderQuad(quads, wantPhys, debugColorContainer) {
			t.Fatalf("missing ContentTransform border at %v (logical %v)", wantPhys, innerBounds)
		}
		// Padding=5 * zoom=2 * scale=2 = 20 physical px on top strip.
		wantTopPad := scene.Rect{X: wantPhys.X, Y: wantPhys.Y, W: wantPhys.W, H: 20}
		if !findFillQuad(quads, wantTopPad, debugColorPadding) {
			t.Fatalf("missing ContentTransform top padding strip %v", wantTopPad)
		}
	})

	t.Run("nested plainScroller accumulates shift and viewport clip", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "1")
		v := newView(func(cx *Cx) Element {
			inner := Div().ID("inner_sc").Width(140).Height(100).OverflowYScroll().Column().Shrink(0)
			for i := range 6 {
				inner.Child(Div().ID("row" + string(rune('0'+i))).Height(40).Shrink(0))
			}
			outer := Div().ID("outer_sc").Width(160).Height(120).OverflowYScroll().Column().
				Child(Div().ID("spacer").Height(40).Shrink(0)).
				Child(inner).
				Child(Div().ID("tail").Height(80).Shrink(0))
			return Div().ID("root").Padding(10).Child(outer)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, verifyIncremental: true})
		defer h.Close()

		// Outer viewport is y in [10, 130]. Scroll outer by 20 => inner sits at y in [30, 130].
		// Scroll inner by 30 => total shift on inner rows is -50 (row2 content y=130 -> window y=80).
		if err := h.Scroll("root/outer_sc", 20); err != nil {
			t.Fatal(err)
		}
		if err := h.Scroll("root/outer_sc/inner_sc", 30); err != nil {
			t.Fatal(err)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected frame errors: %v", errs)
		}
		quads := debugSceneQuads(h)
		if !findBorderQuad(quads, scene.Rect{X: 10, Y: 80, W: 140, H: 40}, debugColorContainer) {
			t.Fatal("missing nested plainScroller shifted border quad for row2 at y=80")
		}
		// row0 shifted to y=0..40 is clipped by inner viewport top y=30: must not emit synthetic top border at y=30.
		if findFillQuad(quads, scene.Rect{X: 10, Y: 30, W: 140, H: 1}, debugColorContainer) {
			t.Fatal("nested plainScroller drew synthetic top border on clipped row0")
		}
	})
}

func TestDebugLayoutPrivateBoundary(t *testing.T) {
	t.Setenv(debugLayoutEnv, "all")
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Padding(10).Column().Gap(10).
			Child(Div().ID("secret").Width(120).Height(80).Padding(12).Private().
				Child(Div().ID("inner_card").Width(60).Height(30).Padding(4).
					Child(Text("password123").ID("inner_text"))).
				Child(Div().ID("inner_zero").Size(0))).
			Child(Div().ID("public").Width(80).Height(30).Child(Text("visible").ID("pub_text")))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180})
	defer h.Close()

	var secretBox, innerCardBox, innerTextBox, innerZeroBox Rect
	var quads, redactedQuads []scene.Quad
	h.do(func() {
		f := h.w.presented
		secretBox = f.byID.get("root/secret").bounds
		innerCardBox = f.byID.get("root/secret/inner_card").bounds
		innerTextBox = f.byID.get("root/secret/inner_card/inner_text").bounds
		innerZeroBox = f.byID.get("root/secret/inner_zero").bounds
		quads = slices.Clone(f.scene.Quads)
		redactedQuads = slices.Clone(f.scene.Redacted().Quads)
	})

	toSR := func(r Rect) scene.Rect { return scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height} }
	// Private node itself gets its outer bounds quad.
	if !findBorderQuad(quads, toSR(secretBox), debugColorContainer) {
		t.Fatalf("private container should emit its own outer border at %v", secretBox)
	}
	// None of the private node's padding or descendants may emit debug quads.
	if findBorderQuad(quads, toSR(innerCardBox), debugColorContainer) {
		t.Fatal("private descendant container leaked debug border")
	}
	if findBorderQuad(quads, toSR(innerTextBox), debugColorLeaf) {
		t.Fatal("private descendant leaf leaked debug border")
	}
	if countQuadsWithColor(quads, debugColorZero, false) != 0 {
		t.Fatal("private descendant zero-size node leaked debug marker")
	}
	// Verify no debug quad sits strictly inside secretBox (neither padding nor children).
	for _, q := range redactedQuads {
		if q.Redact {
			continue
		}
		isDebug := debugColorNear(q.BorderColor, debugColorContainer) ||
			debugColorNear(q.BorderColor, debugColorLeaf) ||
			debugColorNear(q.BorderColor, debugColorClip) ||
			debugColorNear(q.Fill, debugColorPadding) ||
			debugColorNear(q.Fill, debugColorZero)
		if !isDebug {
			continue
		}
		if q.Bounds == toSR(secretBox) {
			continue
		}
		if q.Bounds.X >= secretBox.X && q.Bounds.Y >= secretBox.Y &&
			q.Bounds.X+q.Bounds.W <= secretBox.X+secretBox.Width &&
			q.Bounds.Y+q.Bounds.H <= secretBox.Y+secretBox.Height {
			t.Fatalf("debug quad %+v leaked inside redacted private region %v", q, secretBox)
		}
	}
	_ = innerZeroBox

	t.Run("private anchored layer and lifted descendant", func(t *testing.T) {
		t.Setenv(debugLayoutEnv, "all")
		moved := false
		var handle *Handle
		pv := newView(func(cx *Cx) Element {
			handle = cx.Handle()
			card := Div().ID("secret_mover").Width(40).Height(20).
				AnimateLayoutAs("private-shared").
				Transition(200 * time.Millisecond).Ease(Linear)
			slotA := Div().ID("a").Width(60).Height(24)
			slotB := Div().ID("b").Width(60).Height(24)
			if !moved {
				slotA.Child(card)
			} else {
				slotB.Child(card)
			}
			return Div().ID("root").Padding(10).Column().
				Child(Div().ID("secret_host").Width(120).Height(80).Padding(6).Private().
					Child(slotA, slotB).
					Child(Anchored(Div().ID("secret_pop").Width(80).Height(30).Padding(4).
						Child(Text("top-secret").ID("pop_text")))))
		})
		ph := NewHeadless(pv, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
		defer ph.Close()

		handle.Update(func(cx *Cx) { moved = true })
		ph.Settle()
		ph.Advance(100 * time.Millisecond)
		if errs := ph.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected frame errors: %v", errs)
		}

		var popLayerBox, popTextBox Rect
		var moverHasLift bool
		var pQuads []scene.Quad
		ph.do(func() {
			f := ph.w.presented
			pQuads = slices.Clone(f.scene.Quads)
			popTextBox = f.byID.get("root/secret_host/secret_pop/pop_text").bounds
			if n := f.byID.get("root/secret_host/b/secret_mover"); n != nil {
				fx, ok := f.motionOf(n)
				moverHasLift = ok && fx.lift
			}
			for _, c := range f.root.children {
				if c.windowSpace() {
					popLayerBox = c.bounds
				}
			}
		})
		if !moverHasLift {
			t.Fatal("expected lifted motion inside private subtree")
		}
		// Private anchored layer root gets its own outer amber border only.
		if !findBorderQuad(pQuads, toSR(popLayerBox), debugColorLayer) {
			t.Fatalf("missing outer amber border for private anchored layer at %v", popLayerBox)
		}
		// Private layer child text and lifted descendant inside private subtree must emit zero debug borders.
		if findBorderQuad(pQuads, toSR(popTextBox), debugColorLeaf) {
			t.Fatal("private anchored layer descendant leaked leaf debug border")
		}
		if got := countQuadsWithColor(pQuads, debugColorPadding, false); got != 4 {
			// Only root (Padding(10)) may emit padding strips; secret_host and secret_pop must emit none.
			t.Fatalf("expected 4 padding strips (root only), got %d", got)
		}
		// Container borders: only root and secret_host (2 total); slotA/slotB/lifted secret_mover must be suppressed.
		if got := countQuadsWithColor(pQuads, debugColorContainer, true); got != 2 {
			t.Fatalf("expected 2 container borders (root + secret_host), got %d", got)
		}
	})
}

func TestDebugLayoutSemanticsIdleAndConcurrency(t *testing.T) {
	mkView := func(clicks *int) View {
		return newView(func(cx *Cx) Element {
			return Div().ID("root").Padding(8).Column().Gap(6).
				Child(Button("inc", "Click").OnClick(func(cx *Cx) {
					if clicks != nil {
						*clicks++
					}
				})).
				Child(Text("Static").ID("label"))
		})
	}

	// Semantics & revision invariance + idle 0-frame guarantee.
	t.Setenv(debugLayoutEnv, "")
	hOff := NewHeadless(mkView(nil), HeadlessOptions{Width: 220, Height: 140, ManualClock: true})
	defer hOff.Close()

	t.Setenv(debugLayoutEnv, "all")
	hOn := NewHeadless(mkView(nil), HeadlessOptions{Width: 220, Height: 140, ManualClock: true})
	defer hOn.Close()

	if !reflect.DeepEqual(hOff.Tree(), hOn.Tree()) || hOff.Rev() != hOn.Rev() {
		t.Fatalf("semantic tree or revision drifted with debug layout enabled: rev %d vs %d", hOff.Rev(), hOn.Rev())
	}

	var genBefore uint64
	hOn.do(func() { genBefore = hOn.w.gen })
	hOn.Advance(10 * time.Second)
	var genAfter uint64
	hOn.do(func() { genAfter = hOn.w.gen })
	if genAfter != genBefore {
		t.Fatalf("debug layout must produce 0 idle frames, gen advanced %d -> %d", genBefore, genAfter)
	}

	// Concurrent multi-window isolation: each window captures its own flags at creation.
	var cOff, cBounds, cAll int
	t.Setenv(debugLayoutEnv, "0")
	wOff := NewHeadless(mkView(&cOff), HeadlessOptions{Width: 200, Height: 120})
	defer wOff.Close()
	t.Setenv(debugLayoutEnv, "bounds")
	wBounds := NewHeadless(mkView(&cBounds), HeadlessOptions{Width: 200, Height: 120})
	defer wBounds.Close()
	t.Setenv(debugLayoutEnv, "all")
	wAll := NewHeadless(mkView(&cAll), HeadlessOptions{Width: 200, Height: 120})
	defer wAll.Close()

	var wg sync.WaitGroup
	drive := func(h *Headless, wantBounds, wantPadding bool) {
		defer wg.Done()
		for range 5 {
			if err := h.Click("root/inc"); err != nil {
				t.Errorf("click failed: %v", err)
				return
			}
			quads := debugSceneQuads(h)
			hasBounds := countQuadsWithColor(quads, debugColorContainer, true) > 0
			hasPad := countQuadsWithColor(quads, debugColorPadding, false) > 0
			if hasBounds != wantBounds || hasPad != wantPadding {
				t.Errorf("isolation broken: got bounds=%v pad=%v, want bounds=%v pad=%v",
					hasBounds, hasPad, wantBounds, wantPadding)
				return
			}
		}
	}
	wg.Add(3)
	go drive(wOff, false, false)
	go drive(wBounds, true, false)
	go drive(wAll, true, true)
	wg.Wait()
}

func TestDebugLayoutScreenshot(t *testing.T) {
	t.Setenv(debugLayoutEnv, "all")
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Background(White).Column().Padding(16).Gap(12).
			Child(Div().ID("padded").Width(120).Height(44).Padding(10).Background(White).
				Child(Text("Leaf").ID("leaf").TextColor(White))).
			Child(Div().ID("clip_box").Width(100).Height(36).Border(4, White).OverflowHidden().Background(White)).
			Child(Div().ID("zero_dot").Size(0)).
			Child(Div().ID("secret").Width(80).Height(40).Padding(8).Background(RGB(0xeeeeee)).Private().
				Child(Div().ID("secret_inner").Width(30).Height(16).Background(RGB(0xff0000))))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 220})
	defer h.Close()

	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	saveFailedVMScreenshot(t, "debug_layout", img)

	var paddedBox, leafBox, clipPad, zeroBox, secretBox Rect
	h.do(func() {
		f := h.w.presented
		paddedBox = f.byID.get("root/padded").bounds
		leafBox = f.byID.get("root/padded/leaf").bounds
		clipPad = f.byID.get("root/clip_box").paddingBox()
		zeroBox = f.byID.get("root/zero_dot").bounds
		secretBox = f.byID.get("root/secret").bounds
	})

	// Check RGB blended over white background: channel shifts clearly match each overlay hue.
	px := func(x, y float32) (r, g, b uint8) {
		c := img.RGBAAt(int(math.Round(float64(x))), int(math.Round(float64(y))))
		return c.R, c.G, c.B
	}
	// Cyan container border at top edge of paddedBox (R << G, B).
	if r, g, b := px(paddedBox.X+20, paddedBox.Y); !(r < 120 && g > 180 && b > 200) {
		t.Errorf("container border pixel at (%v,%v) = (%d,%d,%d), want cyan over white", paddedBox.X+20, paddedBox.Y, r, g, b)
	}
	// Light-green padding strip inside paddedBox top band (G > R and G > B).
	if r, g, b := px(paddedBox.X+20, paddedBox.Y+5); !(g > r+15 && g > b+10) {
		t.Errorf("padding strip pixel at (%v,%v) = (%d,%d,%d), want green tint over white", paddedBox.X+20, paddedBox.Y+5, r, g, b)
	}
	// Magenta leaf border at top edge of leafBox (R > G+60 and B > G+40).
	if r, g, b := px(leafBox.X+5, leafBox.Y); !(r > g+60 && b > g+40) {
		t.Errorf("leaf border pixel at (%v,%v) = (%d,%d,%d), want magenta over white", leafBox.X+5, leafBox.Y, r, g, b)
	}
	// Orange clip viewport border at top edge of clipPad (R > G > B and R > 220, B < 100).
	if r, g, b := px(clipPad.X+20, clipPad.Y); !(r > 220 && g > 120 && g < 210 && b < 100) {
		t.Errorf("clip viewport pixel at (%v,%v) = (%d,%d,%d), want orange over white", clipPad.X+20, clipPad.Y, r, g, b)
	}
	// Red zero-size marker at zeroBox anchor (R > 220, G < 90, B < 90).
	if r, g, b := px(zeroBox.X+1, zeroBox.Y+1); !(r > 220 && g < 90 && b < 90) {
		t.Errorf("zero-size marker pixel at (%v,%v) = (%d,%d,%d), want red", zeroBox.X+1, zeroBox.Y+1, r, g, b)
	}

	// Non-sensitive Agent screenshot redacts private region with zero internal overlay lines.
	res, err := hello(t, h, agent.CapRead).Screenshot(agent.ScreenshotParams{})
	if err != nil {
		if strings.Contains(err.Error(), ErrNoRenderer.Error()) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	redactedImg, err := decodePNG(res.PNG)
	if err != nil {
		t.Fatal(err)
	}
	th := LightTheme()
	wantBlock := [3]uint8{uint8(th.Text.R*255 + 0.5), uint8(th.Text.G*255 + 0.5), uint8(th.Text.B*255 + 0.5)}
	// Sample interior of redacted secretBox (well inside its 1px outer border): every pixel must be uniform mask color.
	for y := int(secretBox.Y) + 4; y < int(secretBox.Y+secretBox.Height)-4; y += 4 {
		for x := int(secretBox.X) + 4; x < int(secretBox.X+secretBox.Width)-4; x += 4 {
			c := redactedImg.RGBAAt(x, y)
			if got := [3]uint8{c.R, c.G, c.B}; got != wantBlock {
				t.Fatalf("redacted private interior at (%d,%d) = %v, want uniform mask %v", x, y, got, wantBlock)
			}
		}
	}
}
