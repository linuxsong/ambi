package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func TestTextSpanColdBoxSizeAndCoW(t *testing.T) {
	if got := unsafe.Sizeof(TextSpan{}); got > 96 {
		t.Fatalf("sizeof(TextSpan) = %d, want <= 96", got)
	}
	if got := unsafe.Sizeof(TextElement{}); got != 600 {
		t.Fatalf("sizeof(TextElement) = %d, want 600", got)
	}

	plain := Span("plain")
	if plain.extra != nil || plain.hasVisibleBox() || plain.padXValue() != 0 {
		t.Fatalf("ordinary plain Span unexpectedly allocated cold box: %+v", plain)
	}

	bg1, bg2 := RGB(0x112233), RGB(0x445566)
	bd := RGB(0x778899)
	base := Span("tag").Background(bg1).Border(2, bd).Radius(6).Padding(4)
	derived := base.Background(bg2).PaddingX(12).PaddingY(3).Radius(float32(math.Inf(1))).Border(-5, bd)

	if base.box().bg != bg1 || base.box().padX != 4 || base.box().padY != 4 ||
		base.box().radius != 6 || base.box().borderWidth != 2 {
		t.Fatalf("copy-on-write mutated base span: %+v", base.box())
	}
	if derived.box().bg != bg2 || derived.box().padX != 12 || derived.box().padY != 3 ||
		!math.IsInf(float64(derived.box().radius), 1) || derived.box().borderWidth != 0 {
		t.Fatalf("derived span sanitization/values wrong: %+v", derived.box())
	}

	// Non-finite padding and negative/NaN radii sanitize safely.
	san := Span("nan").Padding(float32(math.NaN())).PaddingX(float32(math.Inf(1))).
		PaddingY(-3).Border(float32(math.NaN()), bd).Radius(float32(math.NaN()))
	if san.box().padX != 0 || san.box().padY != 0 || san.box().borderWidth != 0 || san.box().radius != 0 {
		t.Fatalf("non-finite values not sanitized to 0: %+v", san.box())
	}
}

func TestRichBoxZeroPaddingXSharesShapeAndLayout(t *testing.T) {
	baseSpans := []TextSpan{Span("alpha "), Span("beta").Bold()}
	boxZeroPadX := []TextSpan{
		Span("alpha "),
		Span("beta").Bold().Background(RGB(0xffeeaa)).Border(1, RGB(0xdd8800)).Radius(4).PaddingY(5),
	}

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(260).Child(
			Rich(baseSpans...).ID("base"),
			Rich(boxZeroPadX...).ID("boxed"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		b := &builder{f: h.w.presented, scale: h.w.presented.scale, fonts: h.app.fonts}
		nb := h.w.presented.byID.get("root/base")
		nx := h.w.presented.byID.get("root/boxed")
		if nb.para != nx.para {
			t.Error("PaddingX == 0 decoration box split Paragraph cache instead of sharing")
		}
		if nb.bounds.Width != nx.bounds.Width || nb.bounds.Height != nx.bounds.Height {
			t.Errorf("PaddingX == 0 box size %v != baseline %v", nx.bounds, nb.bounds)
		}
		sigB := b.measurementSignature(nb, b.textLeaf(nb))
		sigX := b.measurementSignature(nx, b.textLeaf(nx))
		if !sigB.equal(sigX) {
			t.Errorf("measurement signature changed on PaddingX==0: %+v != %+v", sigX, sigB)
		}
	})
}

func TestRichBoxOpenBordersClosedFastPathAndTwoPassOrder(t *testing.T) {
	bgFill := RGB(0xffe082)
	borderCol := RGB(0xe65100)
	textCol := RGB(0x111111)

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(140).Gap(12).TextColor(textCol).Child(
			// Closed single-line pill: must use plain AddQuad (no AddBorderQuad entry).
			Rich(
				Span("chip").Background(bgFill).Border(2, borderCol).Radius(6).PaddingX(6).PaddingY(2),
			).ID("closed"),
			// Multi-line wrapped decorated span with large PaddingY and underline:
			// wrapped open edges must use AddBorderQuad with 0 border width and 0 radii on cut side,
			// and ALL lines' decoration boxes must precede ALL glyphs and underlines.
			Rich(
				Span("yyyy firstword secondword gggg").
					Background(bgFill).Border(2, borderCol).Radius(8).PaddingX(6).PaddingY(10).Underline(),
			).ID("wrapped"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Scale: 2, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		sc := f.scene
		if f.byID.get("root/wrapped").para == nil || len(f.byID.get("root/wrapped").para.Lines) < 2 {
			t.Fatalf("expected wrapped rich paragraph >= 2 lines, got %+v", f.byID.get("root/wrapped").para)
		}

		// Verify closed quad didn't emit borderEdges, while wrapped lines did.
		wantFill := toSceneColor(bgFill, 1)
		wantBorder := toSceneColor(borderCol, 1)
		var closedQuads, openQuads []int
		for i, q := range sc.Quads {
			if q.Fill == wantFill && q.BorderColor == wantBorder {
				if _, isBorderQuad := sc.BorderWidths(i); isBorderQuad {
					openQuads = append(openQuads, i)
				} else {
					closedQuads = append(closedQuads, i)
				}
			}
		}
		if len(closedQuads) != 1 {
			t.Errorf("closed quad count without borderEdges = %d, want 1", len(closedQuads))
		}
		if len(openQuads) < 2 {
			t.Fatalf("expected >= 2 AddBorderQuad slices for wrapped box, got %d", len(openQuads))
		}
		firstW, _ := sc.BorderWidths(openQuads[0])
		lastW, _ := sc.BorderWidths(openQuads[len(openQuads)-1])
		// First line of LTR wrap closes left (index 3 > 0) and opens right (index 1 == 0).
		if firstW[3] == 0 || firstW[1] != 0 || sc.Quads[openQuads[0]].Radii[1] != 0 || sc.Quads[openQuads[0]].Radii[2] != 0 || sc.Quads[openQuads[0]].Radii[0] == 0 {
			t.Errorf("first wrapped line border/radii wrong: widths=%v radii=%v", firstW, sc.Quads[openQuads[0]].Radii)
		}
		// Last line opens left (index 3 == 0) and closes right (index 1 > 0).
		if lastW[3] != 0 || lastW[1] == 0 || sc.Quads[openQuads[len(openQuads)-1]].Radii[0] != 0 || sc.Quads[openQuads[len(openQuads)-1]].Radii[3] != 0 || sc.Quads[openQuads[len(openQuads)-1]].Radii[1] == 0 {
			t.Errorf("last wrapped line border/radii wrong: widths=%v radii=%v", lastW, sc.Quads[openQuads[len(openQuads)-1]].Radii)
		}

		// Verify two-pass command order within the wrapped node: every open decoration quad
		// is emitted strictly before ANY CmdGlyphs belonging to that paragraph, and underlines
		// appear strictly after glyphs.
		firstBoxCmd, lastBoxCmd := -1, -1
		for ci, c := range sc.Cmds {
			if c.Kind != scene.CmdQuads {
				continue
			}
			for qi := c.Start; qi < c.End; qi++ {
				if slices.Contains(openQuads, qi) {
					if firstBoxCmd < 0 {
						firstBoxCmd = ci
					}
					lastBoxCmd = ci
				}
			}
		}
		glyphInsideBoxes := -1
		if firstBoxCmd >= 0 && lastBoxCmd >= firstBoxCmd {
			for ci := firstBoxCmd; ci <= lastBoxCmd; ci++ {
				if sc.Cmds[ci].Kind == scene.CmdGlyphs {
					glyphInsideBoxes = ci
					break
				}
			}
		}
		glyphCmdCountAfterBoxes := 0
		if lastBoxCmd >= 0 {
			for ci := lastBoxCmd + 1; ci < len(sc.Cmds); ci++ {
				if sc.Cmds[ci].Kind == scene.CmdGlyphs {
					glyphCmdCountAfterBoxes++
				}
			}
		}
		if firstBoxCmd < 0 || lastBoxCmd < firstBoxCmd || glyphInsideBoxes >= 0 || glyphCmdCountAfterBoxes < 2 {
			t.Errorf("two-pass order broken: firstBoxCmd=%d lastBoxCmd=%d glyphInsideBoxes=%d glyphsAfter=%d",
				firstBoxCmd, lastBoxCmd, glyphInsideBoxes, glyphCmdCountAfterBoxes)
		}
	})
}

func TestRichBoxClipCullAndPrivateRedaction(t *testing.T) {
	boxBg := RGB(0xffee55)
	borderCol := RGB(0xcc2200)

	// Part 1: Direct Private + Ancestor Private with protruding PaddingY > 0 must be fully
	// covered in Scene.Redacted() without poking outside redaction placeholders.
	privRoot := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(16).Padding(20).Child(
			Rich(Span("direct").Background(boxBg).Border(2, borderCol).PaddingX(4).PaddingY(10)).
				ID("direct").Private(),
			Div().ID("parentPriv").Private().Child(
				Rich(Span("inside").Background(boxBg).Border(2, borderCol).PaddingX(4).PaddingY(10)).ID("child"),
			),
			Rich(Span("clipped").Background(boxBg).Border(2, borderCol).PaddingX(4).PaddingY(14)).
				ID("clipped").OverflowHidden().Height(24),
		)
	})
	hPriv := NewHeadless(privRoot, HeadlessOptions{Scale: 2, verifyIncremental: true})
	defer hPriv.Close()
	noErrors(t, hPriv)

	hPriv.do(func() {
		sc := hPriv.w.presented.scene
		red := sc.Redacted()
		wantFill := toSceneColor(boxBg, 1)

		var boxQuads []scene.Quad
		var redactQuads []scene.Quad
		for _, q := range sc.Quads {
			if q.Fill == wantFill {
				boxQuads = append(boxQuads, q)
			}
			if q.Redact {
				if q.Fill.A != 0 {
					t.Errorf("non-redacted placeholder leaked opacity: %+v", q)
				}
				redactQuads = append(redactQuads, q)
			}
		}
		if len(boxQuads) != 3 {
			t.Fatalf("expected 3 visible box quads across fixtures, got %d", len(boxQuads))
		}
		// Only direct & child are Private (protruding PaddingY adds coverage redaction quads).
		for _, bq := range boxQuads[:2] {
			covered := false
			for _, rq := range red.Quads {
				if rq.Redact && rq.Fill.A == 1 &&
					rq.Bounds.X <= bq.Bounds.X && rq.Bounds.Y <= bq.Bounds.Y &&
					rq.Bounds.X+rq.Bounds.W >= bq.Bounds.X+bq.Bounds.W &&
					rq.Bounds.Y+rq.Bounds.H >= bq.Bounds.Y+bq.Bounds.H {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("protruding Private inline box %+v not covered by any opaque Redact quad (%d redacts)", bq.Bounds, len(redactQuads))
			}
		}

		// Local OverflowHidden on Rich must wrap box + text in a PushClip before emitting its quads.
		clippedNode := hPriv.w.presented.byID.get("root/clipped")
		clipPhys := clippedNode.paddingBox()
		foundClip := false
		for _, c := range sc.Clips {
			if c.Rect.X == clipPhys.X*2 && c.Rect.Y == clipPhys.Y*2 && c.Rect.W == clipPhys.Width*2 && c.Rect.H == clipPhys.Height*2 {
				foundClip = true
				break
			}
		}
		if !foundClip {
			t.Errorf("OverflowHidden on Rich did not emit clip for paddingBox %v (clips=%+v)", clipPhys, sc.Clips)
		}
	})

	// Part 2: Ancestor scroll + ContentTransform zoom + big PaddingY must not mis-cull (verifyIncremental checks checkCulled).
	scrollVal := float32(0)
	scrollRoot := newView(func(cx *Cx) Element {
		return Div().ID("scroller").Column().Height(80).Width(200).OverflowScroll().Child(
			Div().Height(72),
			Div().ID("zoomWrap").ContentTransform(Transform{Scale: 1.5}).Child(
				Rich(Span("zoomed protruding").Background(boxBg).PaddingX(6).PaddingY(24)).ID("zoomed"),
			),
			Div().Height(200),
		)
	})
	hScroll := NewHeadless(scrollRoot, HeadlessOptions{Scale: 2, verifyIncremental: true})
	defer hScroll.Close()
	noErrors(t, hScroll)
	for _, dy := range []float32{20, 40, 80, -90} {
		scrollVal += dy
		_ = hScroll.Scroll("scroller", dy)
		noErrors(t, hScroll)
	}
	_ = scrollVal
}

func TestRichBoxLinksSelectionAndToolbarResize(t *testing.T) {
	clicked := 0
	padX := float32(10)
	var tbWidth = float32(200)

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(10).Width(260).Child(
			Rich(
				Span("go "),
				Span("click").Link(func(*Cx) { clicked++ }).PaddingX(10).Background(RGB(0xddeeff)),
				Span(" end"),
			).ID("linked").Selectable(),
			Toolbar("tb").Width(tbWidth).Child(
				ToolbarItem(Button("pin", "Pin")).Pin(),
				ToolbarItem(Rich(Span("item "), Span("badge").PaddingX(padX).Background(RGB(0xeeeeee))).ID("tb_rich")).
					Overflow(MenuItem{ID: "ov", Title: "Badge"}),
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Verify link hits match RunSegment (including PaddingX) and click in outer PaddingX activates link.
	var leftPadPt Point
	h.do(func() {
		f := h.w.presented
		rn := f.byID.get("root/linked")
		ln := linkFor(rn, 1)
		if ln == nil || len(ln.hits) != 1 {
			t.Fatalf("expected 1 link hit rect, got %+v", ln)
		}
		segs := rn.para.AppendRunSegments(nil, 0)
		var linkSeg text.RunSegment
		for _, sg := range segs {
			if sg.Run == 1 {
				linkSeg = sg
				break
			}
		}
		cb := rn.contentBox()
		lx := lineOffset(rn, cb.Width*f.scale, rn.zoom*rn.para.Lines[0].Width, rn.para.Lines[0].RightToLeft)
		wantX := cb.X + (lx+rn.zoom*linkSeg.Left)/f.scale
		wantW := rn.zoom * (linkSeg.Right - linkSeg.Left) / f.scale
		if ln.hits[0].X != wantX || ln.hits[0].Width != wantW {
			t.Errorf("link hit = %+v, want X=%v W=%v", ln.hits[0], wantX, wantW)
		}
		// Compare against RangeExtents of link span bytes.
		ext := rn.para.Lines[0].RangeExtents(len("go "), len("go click"))
		if len(ext) != 1 || ext[0].Left != linkSeg.Left || ext[0].Right != linkSeg.Right {
			t.Errorf("link RunSegment %+v != RangeExtents %+v", linkSeg, ext)
		}
		leftPadPt = Point{X: ln.hits[0].X + 2, Y: ln.hits[0].Y + ln.hits[0].Height/2}
	})
	h.ClickAt(leftPadPt.X, leftPadPt.Y)
	if clicked != 1 {
		t.Errorf("click inside link left PaddingX gave clicked=%d, want 1", clicked)
	}

	// Verify Toolbar updates natural width and overflows when TextSpan.PaddingX grows.
	var prevRichW float32
	h.do(func() {
		f := h.w.presented
		prevRichW = f.byID.get("root/tb/tb_rich").bounds.Width
		if f.byID.get("root/tb/tb_rich").isHidden() {
			t.Fatal("expected toolbar rich item visible before PaddingX expansion")
		}
	})
	update(h, root, func() {
		padX = 110
	})
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		// Either collapsed into overflow or widened if space remained; with padX=110 (220dp extra), 200dp toolbar must overflow!
		n := f.byID.get("root/tb/tb_rich")
		if n != nil && !n.isHidden() && n.bounds.Width <= prevRichW {
			t.Errorf("toolbar rich item neither overflowed nor grew: width=%v (prev=%v)", n.bounds.Width, prevRichW)
		}
	})
}

func TestRichBoxR1Regressions(t *testing.T) {
	boxBg := RGB(0xfff3cd)
	borderCol := RGB(0xd97706)

	t.Run("SingleRunTruncatedFirstLineKeepsLastLineClosed", func(t *testing.T) {
		const s = "very long overflowing first line\nok"
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(95).Child(
				Rich(Span(s).Background(boxBg).Border(2, borderCol).Radius(6).PaddingX(6)).ID("box").Width(95),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Scale: 1})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			rn := h.w.presented.byID.get("root/box")
			runs := richRuns(rn.spans, rn.ts, 1)
			st, _ := textOptions(1, rn.ts, 95)
			p := h.app.fonts.LayoutRuns(s, runs, st, text.LayoutOptions{MaxWidth: 95, Wrap: false, Ellipsis: true, MaxLines: 0})
			sc := &scene.Scene{Width: 200, Height: 100}
			b := &builder{f: h.w.presented, scale: 1, fonts: h.app.fonts}
			cb := rn.contentBox()
			b.paintRichBoxes(sc, rn, p, cb, cb.X, cb.Y, rn.zoom, 1)

			wantFill := toSceneColor(boxBg, 1)
			wantBorder := toSceneColor(borderCol, 1)
			var boxQuads []int
			for i, q := range sc.Quads {
				if q.Fill == wantFill && q.BorderColor == wantBorder {
					boxQuads = append(boxQuads, i)
				}
			}
			if len(boxQuads) != 2 {
				t.Fatalf("expected 2 line box quads, got %d", len(boxQuads))
			}
			w0, ok0 := sc.BorderWidths(boxQuads[0])
			w1, ok1 := sc.BorderWidths(boxQuads[1])
			q0, q1 := sc.Quads[boxQuads[0]], sc.Quads[boxQuads[1]]
			if !ok0 || w0[3] == 0 || w0[1] != 0 || q0.Radii[0] == 0 || q0.Radii[1] != 0 || q0.Radii[2] != 0 {
				t.Errorf("line 0 truncated border/radii wrong: ok=%v widths=%v radii=%v", ok0, w0, q0.Radii)
			}
			if !ok1 || w1[3] != 0 || w1[1] == 0 || q1.Radii[0] != 0 || q1.Radii[3] != 0 || q1.Radii[1] == 0 || q1.Radii[2] == 0 {
				t.Errorf("line 1 complete border/radii wrong: ok=%v widths=%v radii=%v", ok1, w1, q1.Radii)
			}
		})
	})

	t.Run("PrivateFractionalBoxRedactionExpandsForAA", func(t *testing.T) {
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Padding(16).Child(
				Rich(Span("secret fractional box").Background(boxBg).PaddingX(4.3).PaddingY(3.7)).
					ID("privFrac").Private(),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Scale: 1.5, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			red := sc.Redacted()
			wantFill := toSceneColor(boxBg, 1)
			var bq *scene.Quad
			for i := range sc.Quads {
				if sc.Quads[i].Fill == wantFill {
					bq = &sc.Quads[i]
					break
				}
			}
			if bq == nil {
				t.Fatal("missing private fractional decoration quad")
			}
			covered := false
			for _, rq := range red.Quads {
				if rq.Redact && rq.Fill.A == 1 &&
					rq.Bounds.X <= bq.Bounds.X-1 && rq.Bounds.Y <= bq.Bounds.Y-1 &&
					rq.Bounds.X+rq.Bounds.W >= bq.Bounds.X+bq.Bounds.W+1 &&
					rq.Bounds.Y+rq.Bounds.H >= bq.Bounds.Y+bq.Bounds.H+1 {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("Redact quad did not expand >= 1 physical px past fractional box %+v", bq.Bounds)
			}
		})
	})

	t.Run("TextOverflowHiddenEmitsSinglePreTextClip", func(t *testing.T) {
		sceneFor := func(nodeID string, el Element) (*scene.Scene, scene.Rect) {
			v := newView(func(cx *Cx) Element { return el })
			h := NewHeadless(v, HeadlessOptions{Scale: 1})
			defer h.Close()
			noErrors(t, h)
			var sc *scene.Scene
			var pb scene.Rect
			h.do(func() {
				sc = h.w.presented.scene
				r := h.w.presented.byID.get(nodeID).paddingBox()
				pb = scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
			})
			return sc, pb
		}
		// paintNode pushes exactly one OverflowHidden clip before paintText draws boxes or glyphs,
		// then PopClip restores the viewport clip after node draws.
		checkSinglePreTextClip := func(name string, sc *scene.Scene, pb scene.Rect) {
			t.Helper()
			if len(sc.Clips) != 2 {
				t.Fatalf("%s clips = %d, want 2 (1 push + 1 pop restore)", name, len(sc.Clips))
			}
			var active scene.Rect
			nodeClips, drawsInNodeClip := 0, 0
			for _, c := range sc.Cmds {
				switch c.Kind {
				case scene.CmdClip:
					active = sc.Clips[c.Start].Rect
					if active == pb {
						nodeClips++
					}
				case scene.CmdGlyphs, scene.CmdQuads:
					if active != pb {
						t.Errorf("%s emitted %v under clip %+v, want paddingBox %+v", name, c.Kind, active, pb)
					}
					drawsInNodeClip++
				}
			}
			viewport := scene.Rect{W: float32(sc.Width), H: float32(sc.Height)}
			if nodeClips != 1 || drawsInNodeClip == 0 || active != viewport {
				t.Errorf("%s clip bracket invariant failed: nodeClips=%d draws=%d endClip=%+v", name, nodeClips, drawsInNodeClip, active)
			}
		}
		plainHidden, pbPlain := sceneFor("r/t", Div().ID("r").Width(100).Child(Text("ordinary text").ID("t").OverflowHidden().Height(16)))
		boxlessRich, pbBoxless := sceneFor("r/t", Div().ID("r").Width(100).Child(Rich(Span("ordinary "), Span("rich")).ID("t").OverflowHidden().Height(16)))
		boxedRich, pbBoxed := sceneFor("r/t", Div().ID("r").Width(100).Child(Rich(Span("boxed").Background(boxBg).PaddingY(10)).ID("t").OverflowHidden().Height(16)))
		checkSinglePreTextClip("plain-text", plainHidden, pbPlain)
		checkSinglePreTextClip("boxless-rich", boxlessRich, pbBoxless)
		checkSinglePreTextClip("boxed-rich", boxedRich, pbBoxed)
	})
}

func TestRichBoxSegmentCapAndReuse(t *testing.T) {
	boxBg := RGB(0xe0f2fe)
	borderCol := RGB(0x0284c7)

	spanCount := 15
	clicked := -1
	makeSpans := func(n int) []TextSpan {
		spans := make([]TextSpan, 0, n+2)
		for i := 0; i < n; i++ {
			idx := i
			spans = append(spans,
				Span(fmt.Sprintf("%d", i%10)).
					Background(boxBg).
					Border(1, borderCol).
					PaddingX(3).
					Link(func(*Cx) { clicked = idx }),
			)
		}
		// Second line reuses segment scratch after line 0 exceeds inline cap cleanly.
		spans = append(spans,
			Span("\n"),
			Span("tail").Background(boxBg).PaddingX(4).Link(func(*Cx) { clicked = 999 }),
		)
		return spans
	}

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Width(800).Child(
			Rich(makeSpans(spanCount)...).ID("many"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkCount := func(n int) {
		t.Helper()
		var lastPt Point
		h.do(func() {
			f := h.w.presented
			rn := f.byID.get("root/many")
			if rn == nil || rn.para == nil || len(rn.para.Lines) != 2 {
				t.Fatalf("n=%d unexpected lines: %+v", n, rn)
			}
			// n links on line 0 + 1 tail link on line 1.
			if got := len(rn.children); got != n+1 {
				t.Fatalf("n=%d link children=%d, want %d", n, got, n+1)
			}
			segs0 := rn.para.AppendRunSegments(nil, 0)
			if len(segs0) != n {
				t.Fatalf("n=%d line 0 segs=%d, want %d", n, len(segs0), n)
			}
			ln := linkFor(rn, n-1)
			if ln == nil || len(ln.hits) != 1 || ln.bounds.Empty() {
				t.Fatalf("n=%d last link invalid: %+v", n, ln)
			}
			tailLn := linkFor(rn, n+1)
			if tailLn == nil || len(tailLn.hits) != 1 || tailLn.bounds.Empty() {
				t.Fatalf("n=%d tail link invalid: %+v", n, tailLn)
			}
			lastPt = Point{X: ln.hits[0].X + 1, Y: ln.hits[0].Y + ln.hits[0].Height/2}
		})
		clicked = -1
		h.ClickAt(lastPt.X, lastPt.Y)
		if clicked != n-1 {
			t.Errorf("n=%d click last link hit %d, want %d", n, clicked, n-1)
		}
	}

	// Exact inline cap (15+1 = 16 links, 16+1 = 17 links) -> segBuf slow path (17+1 = 18) -> shrink reuse (12+1 = 13).
	checkCount(15)
	update(h, root, func() { spanCount = 16 })
	noErrors(t, h)
	checkCount(16)
	update(h, root, func() { spanCount = 17 })
	noErrors(t, h)
	checkCount(17)
	update(h, root, func() { spanCount = 12 })
	noErrors(t, h)
	checkCount(12)

	// Multi-line single link smoke check for linear placeLinks.
	const lineCount = 300
	multiLineSrc := strings.Repeat("linkword\n", lineCount-1) + "end"
	longHit := 0
	longRoot := newView(func(cx *Cx) Element {
		return Div().ID("r").Width(300).Child(
			Rich(Span(multiLineSrc).Background(boxBg).PaddingX(4).Link(func(*Cx) { longHit++ })).ID("long"),
		)
	})
	hLong := NewHeadless(longRoot, HeadlessOptions{})
	defer hLong.Close()
	noErrors(t, hLong)
	hLong.do(func() {
		rn := hLong.w.presented.byID.get("r/long")
		if len(rn.children) != 1 || len(rn.children[0].hits) != lineCount {
			t.Fatalf("multi-line link hits = %d, want %d", len(rn.children[0].hits), lineCount)
		}
	})
}

func TestRichBoxR2Regressions(t *testing.T) {
	boxBg := RGB(0xff00aa)

	assertNoLeakedMagenta := func(t *testing.T, h *Headless) {
		t.Helper()
		res, err := hello(t, h, agent.CapRead).Screenshot(agent.ScreenshotParams{})
		if err != nil {
			if strings.Contains(err.Error(), ErrNoRenderer.Error()) {
				return
			}
			t.Fatal(err)
		}
		img, err := decodePNG(res.PNG)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := img.RGBAAt(x, y)
				if int(c.R) > int(c.G)+6 && int(c.B) > int(c.G)+4 {
					t.Fatalf("private decoration box color leaked at (%d,%d): %+v", x, y, c)
				}
			}
		}
	}

	t.Run("ScaleEffectPrivateRedactionExpandsByDevicePixel", func(t *testing.T) {
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Background(White).Padding(40).Child(
				Div().ID("scaled").ScaleEffect(0.25).Child(
					Rich(Span("scaled box").Background(boxBg).PaddingX(8).PaddingY(12)).ID("priv").Private(),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, Scale: 1, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			red := sc.Redacted()
			wantFill := toSceneColor(boxBg, 1)
			var bq *scene.Quad
			for i := range sc.Quads {
				if sc.Quads[i].Fill == wantFill {
					bq = &sc.Quads[i]
					break
				}
			}
			if bq == nil {
				t.Fatal("missing scaled private decoration box quad")
			}
			covered := false
			for _, rq := range red.Quads {
				if rq.Redact && rq.Fill.A == 1 &&
					rq.Bounds.X <= bq.Bounds.X-0.99 && rq.Bounds.Y <= bq.Bounds.Y-0.99 &&
					rq.Bounds.X+rq.Bounds.W >= bq.Bounds.X+bq.Bounds.W+0.99 &&
					rq.Bounds.Y+rq.Bounds.H >= bq.Bounds.Y+bq.Bounds.H+0.99 {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("scaled Redact quad did not expand >= 1 device px past box %+v", bq.Bounds)
			}
		})
		assertNoLeakedMagenta(t, h)
	})

	t.Run("ParentRoundedClipPrivateIsolatesLayerWithoutNonPrivateOverhead", func(t *testing.T) {
		build := func(priv bool) *Headless {
			v := newView(func(cx *Cx) Element {
				card := Div().ID("card").Background(RGB(0xf0f4f8)).Radius(16).OverflowHidden().Padding(0).Child(
					Rich(Span("rounded edge box").Background(boxBg).PaddingX(8).PaddingY(14)).ID("box"),
				)
				if priv {
					card = card.Private()
				}
				return Div().ID("root").Background(White).Padding(20).Child(card)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 160, Scale: 2, verifyIncremental: true})
			h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
			noErrors(t, h)
			return h
		}

		// Non-Private frame must push zero layers.
		hPub := build(false)
		defer hPub.Close()
		hPub.do(func() {
			if got := len(hPub.w.presented.scene.Layers); got != 0 {
				t.Errorf("non-Private Rich inside rounded OverflowHidden pushed %d layers, want 0", got)
			}
		})

		// Private frame must isolate box+redaction inside one Layer{Opacity:1, Scale:1}
		// with unmasked layer clip before parent rounded clip composites.
		hPriv := build(true)
		defer hPriv.Close()
		hPriv.do(func() {
			sc := hPriv.w.presented.scene
			if len(sc.Layers) != 1 {
				t.Fatalf("Private rounded-clip Rich layers = %d, want 1", len(sc.Layers))
			}
			lay := sc.Layers[0]
			if lay.Opacity != 1 || lay.Scale != 1 || lay.Transformed() {
				t.Errorf("isolation layer attrs = %+v, want Opacity=1 Scale=1 untransformed", lay)
			}
			red := sc.Redacted()
			inLayer, sawLayerClipUnmasked, sawBox, sawRedact := false, false, false, false
			wantFill := toSceneColor(boxBg, 1)
			var bqBounds, rqBounds scene.Rect
			for _, c := range red.Cmds {
				switch c.Kind {
				case scene.CmdLayer:
					inLayer = true
				case scene.CmdLayerEnd:
					inLayer = false
				case scene.CmdClip:
					if inLayer && red.Clips[c.Start].MaskIndex == -1 {
						sawLayerClipUnmasked = true
					}
				case scene.CmdQuads:
					if !inLayer {
						continue
					}
					for _, q := range red.Quads[c.Start:c.End] {
						if q.Fill == wantFill {
							sawBox = true
							bqBounds = q.Bounds
						}
						if q.Redact && q.Fill.A == 1 {
							sawRedact = true
							rqBounds = q.Bounds
						}
					}
				}
			}
			if !sawLayerClipUnmasked || !sawBox || !sawRedact {
				t.Fatalf("missing isolation commands inside Layer: unmaskedClip=%v box=%v redact=%v", sawLayerClipUnmasked, sawBox, sawRedact)
			}
			if rqBounds.X > bqBounds.X-1 || rqBounds.Y > bqBounds.Y-1 ||
				rqBounds.X+rqBounds.W < bqBounds.X+bqBounds.W+1 ||
				rqBounds.Y+rqBounds.H < bqBounds.Y+bqBounds.H+1 {
				t.Errorf("layer Redact %+v does not expand >= 1 px around box %+v", rqBounds, bqBounds)
			}
		})
		assertNoLeakedMagenta(t, hPriv)
	})

	t.Run("ToolbarRichSpanRangeShiftReturnsItemToMainBar", func(t *testing.T) {
		sigFor := func(spans []TextSpan) measureSignature {
			b := &builder{scale: 1}
			var sb strings.Builder
			for _, sp := range spans {
				sb.WriteString(sp.text)
			}
			n := &node{
				nodeBuild: &nodeBuild{
					kind:  kindText,
					text:  sb.String(),
					spans: spans,
					ts:    textStyle{size: 14},
				},
			}
			return b.measurementSignature(n, b.textLeaf(n))
		}
		if sigA, sigB := sigFor([]TextSpan{Span("X").PaddingX(40), Span(" YY")}), sigFor([]TextSpan{Span("").PaddingX(40), Span("X YY")}); sigA.equal(sigB) {
			t.Fatalf("measurementSignature collided across span range shift: %+v", sigA)
		}

		wideFirst := true
		root := newView(func(cx *Cx) Element {
			spans := []TextSpan{Span("X").PaddingX(40), Span(" YY")}
			if !wideFirst {
				spans = []TextSpan{Span("").PaddingX(40), Span("X YY")}
			}
			return Div().ID("root").Width(120).Child(
				Toolbar("tb").Width(120).Child(
					ToolbarItem(Button("p", "P")).Pin(),
					ToolbarItem(Rich(spans...).ID("tb_mig")).Overflow(MenuItem{ID: "ov", Title: "Mig"}),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			if n := h.w.presented.byID.get("root/tb/tb_mig"); n != nil && !n.isHidden() {
				t.Fatalf("expected wide padded span item to overflow on initial narrow toolbar, got visible bounds=%+v", n.bounds)
			}
		})
		update(h, root, func() { wideFirst = false })
		noErrors(t, h)
		h.do(func() {
			n := h.w.presented.byID.get("root/tb/tb_mig")
			if n == nil || n.isHidden() || n.bounds.Width <= 0 {
				t.Fatalf("narrowed empty-padX rich item stayed stuck in overflow instead of returning to main toolbar: %+v", n)
			}
		})
	})
}

func TestRichBoxR3Regressions(t *testing.T) {
	boxBg := RGB(0xff00aa)

	assertNoLeakedMagenta := func(t *testing.T, h *Headless) {
		t.Helper()
		res, err := hello(t, h, agent.CapRead).Screenshot(agent.ScreenshotParams{})
		if err != nil {
			if strings.Contains(err.Error(), ErrNoRenderer.Error()) {
				return
			}
			t.Fatal(err)
		}
		img, err := decodePNG(res.PNG)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := img.RGBAAt(x, y)
				if int(c.R) > int(c.G)+6 && int(c.B) > int(c.G)+4 {
					t.Fatalf("private decoration box color leaked at (%d,%d): %+v", x, y, c)
				}
			}
		}
	}

	t.Run("SelfRoundedOverflowHiddenPrivateClipLayerRedactOrder", func(t *testing.T) {
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Background(White).Padding(24).Child(
				Div().ID("scaled").ScaleEffect(0.5).Child(
					Rich(Span("self rounded box").Background(boxBg).PaddingX(8).PaddingY(12)).
						ID("priv").Radius(16).OverflowHidden().Private().Height(26),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 160, Scale: 2, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			if len(sc.Layers) != 1 {
				t.Fatalf("self-rounded OverflowHidden Private layers = %d, want 1", len(sc.Layers))
			}
			red := sc.Redacted()
			n := h.w.presented.byID.get("root/scaled/priv")
			pb := n.paddingBox()
			wantPad := float32(1) / max(float32(0.5), 1e-4) // local coords pre-ScaleEffect(0.5)
			wantMinW := pb.Width*2*0.5 + 2*wantPad*0.5 - 0.1

			sawOuterRoundedBeforeLayer := false
			inLayer, sawUnmaskedClip, sawBox, sawGlyphs, sawRedact := false, false, false, false, false
			wantFill := toSceneColor(boxBg, 1)
			var rqBounds scene.Rect
			for _, c := range red.Cmds {
				switch c.Kind {
				case scene.CmdClip:
					if !inLayer && red.Clips[c.Start].MaskIndex >= 0 {
						sawOuterRoundedBeforeLayer = true
					}
					if inLayer && red.Clips[c.Start].MaskIndex == -1 {
						sawUnmaskedClip = true
					}
				case scene.CmdLayer:
					if !sawOuterRoundedBeforeLayer {
						t.Error("expected node's rounded clip pushed BEFORE isolation layer")
					}
					inLayer = true
				case scene.CmdLayerEnd:
					if !sawBox || !sawGlyphs || !sawRedact {
						t.Errorf("layer ended before Redact/glyphs/box: box=%v glyphs=%v redact=%v", sawBox, sawGlyphs, sawRedact)
					}
					inLayer = false
				case scene.CmdGlyphs:
					if inLayer {
						sawGlyphs = true
					}
				case scene.CmdQuads:
					if !inLayer {
						continue
					}
					for _, q := range red.Quads[c.Start:c.End] {
						if q.Fill == wantFill {
							sawBox = true
						}
						if q.Redact && q.Fill.A == 1 {
							if !sawGlyphs || !sawBox {
								t.Errorf("Redact emitted before boxes/glyphs: box=%v glyphs=%v", sawBox, sawGlyphs)
							}
							sawRedact = true
							rqBounds = q.Bounds
						}
					}
				}
			}
			if !sawUnmaskedClip || !sawRedact || rqBounds.W < wantMinW {
				t.Fatalf("self-rounded isolation failed: unmasked=%v redact=%v rqBounds=%+v wantMinW=%v",
					sawUnmaskedClip, sawRedact, rqBounds, wantMinW)
			}
		})
		assertNoLeakedMagenta(t, h)
	})

	t.Run("SinglePreClipAndZeroIsolationLayerWhenNoVisibleBox", func(t *testing.T) {
		wantFill := toSceneColor(boxBg, 1)
		// Every OverflowHidden Private text node with no visible box inside CurrentClip pushes exactly
		// one pre-text node clip covering all glyphs and opens zero private isolation layers.
		checkSingleClipZeroLayer := func(name, nodeID string, el Element, wantGlyphs bool) {
			t.Helper()
			v := newView(func(cx *Cx) Element { return el })
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 160, Scale: 1, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
			noErrors(t, h)
			h.do(func() {
				sc := h.w.presented.scene
				if len(sc.Layers) != 0 {
					t.Errorf("%s opened %d unexpected layers", name, len(sc.Layers))
				}
				if len(sc.ClipMasks) != 1 {
					t.Errorf("%s ClipMasks = %d, want exactly 1 (single node clipInsideBorder)", name, len(sc.ClipMasks))
				}
				tn := h.w.presented.byID.get(nodeID)
				pb := tn.paddingBox()
				nb := tn.bounds
				wantPB := scene.Rect{X: pb.X, Y: pb.Y, W: pb.Width, H: pb.Height}
				if wantPB.X < nb.X || wantPB.Y < nb.Y || wantPB.X+wantPB.W > nb.X+nb.Width || wantPB.Y+wantPB.H > nb.Y+nb.Height {
					t.Errorf("%s paddingBox %+v extends outside bounds %+v", name, wantPB, nb)
				}
				wantClips := 1
				if wantGlyphs {
					wantClips = 2 // 1 active paddingBox clip + 1 PopClip restore before Private Redact
				}
				if len(sc.Clips) != wantClips {
					t.Errorf("%s clips = %d, want %d (clips=%+v)", name, len(sc.Clips), wantClips, sc.Clips)
				}
				var activeClip scene.Clip
				nodeClipCmds, glyphsInClip, boxQuads := 0, 0, 0
				for _, c := range sc.Cmds {
					switch c.Kind {
					case scene.CmdClip:
						activeClip = sc.Clips[c.Start]
						if activeClip.Rect == wantPB && activeClip.MaskIndex == 0 {
							nodeClipCmds++
						}
					case scene.CmdGlyphs:
						if activeClip.Rect != wantPB || activeClip.MaskIndex != 0 {
							t.Errorf("%s emitted CmdGlyphs under clip %+v, want paddingBox %+v mask=0", name, activeClip, wantPB)
						}
						glyphsInClip++
					case scene.CmdQuads:
						for _, q := range sc.Quads[c.Start:c.End] {
							if q.Fill == wantFill {
								boxQuads++
							}
						}
					}
				}
				if boxQuads != 0 {
					t.Errorf("%s emitted %d unexpected decoration box quads", name, boxQuads)
				}
				if wantGlyphs {
					if nodeClipCmds != 1 || glyphsInClip == 0 {
						t.Errorf("%s glyph clipping invariant failed: nodeClipCmds=%d glyphsInClip=%d", name, nodeClipCmds, glyphsInClip)
					}
					viewport := scene.Rect{W: float32(sc.Width), H: float32(sc.Height)}
					if activeClip.Rect != viewport || activeClip.MaskIndex != -1 {
						t.Errorf("%s clip not restored by PopClip: endClip=%+v", name, activeClip)
					}
				} else if glyphsInClip != 0 {
					t.Errorf("%s emitted %d unexpected glyphs", name, glyphsInClip)
				}
				red := sc.Redacted()
				covered := false
				for _, q := range red.Quads {
					if q.Redact && q.Fill.A == 1 &&
						q.Bounds.X <= nb.X && q.Bounds.Y <= nb.Y &&
						q.Bounds.X+q.Bounds.W >= nb.X+nb.Width &&
						q.Bounds.Y+q.Bounds.H >= nb.Y+nb.Height {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("%s missing Private Redact covering node bounds %+v", name, nb)
				}
			})
			assertNoLeakedMagenta(t, h)
		}

		// Empty span, empty-only span, newline span, truncated span, culled span, and overflowing plain text:
		// every OverflowHidden Private text node pushes exactly 1 clip wrapping all glyphs and opens 0 layers.
		checkSingleClipZeroLayer("empty-span", "r/t", Div().ID("r").Child(
			Rich(Span("plain "), Span("").Background(boxBg).Padding(6)).ID("t").Radius(10).OverflowHidden().Private().Height(24),
		), true)
		checkSingleClipZeroLayer("empty-only", "r/t", Div().ID("r").Child(
			Rich(Span("").Background(boxBg).Padding(6)).ID("t").Radius(10).OverflowHidden().Private().Height(24),
		), false)
		checkSingleClipZeroLayer("newline-span", "r/t", Div().ID("r").Child(
			Rich(Span("head\n"), Span("\n").Background(boxBg).Padding(6), Span("tail")).ID("t").Radius(10).OverflowHidden().Private().Height(60),
		), true)
		checkSingleClipZeroLayer("truncated-span", "r/t", Div().ID("r").Width(80).Child(
			Rich(Span("visible prefix "), Span("dropped tail").Background(boxBg).Padding(6)).ID("t").Truncate().Width(70).Radius(10).OverflowHidden().Private().Height(24),
		), true)
		checkSingleClipZeroLayer("culled-span", "r/t", Div().ID("r").Width(200).Child(
			Rich(Span("first line\n\n\n\n"), Span("below height clip").Background(boxBg).Padding(4)).ID("t").Radius(10).OverflowHidden().Private().Height(18),
		), true)
		checkSingleClipZeroLayer("plain-overflow-private", "r/t", Div().ID("r").Width(200).Child(
			Text("first line\nsecond overflow\nthird overflow").ID("t").Radius(10).OverflowHidden().Private().Height(16),
		), true)
	})

	t.Run("PlaceLinksManyLinksZeroAllocHangingAndBidiMinCluster", func(t *testing.T) {
		// Part A: Hanging trailing space included with PaddingX on wrapped link hit box.
		clickedHang := 0
		hHang := NewHeadless(newView(func(cx *Cx) Element {
			return Div().ID("r").Width(85).Child(
				Rich(
					Span("go "),
					Span("clickpad ").Background(RGB(0xeeeeee)).PaddingX(8).Link(func(*Cx) { clickedHang++ }),
					Span("nextlongword"),
				).ID("t").Width(85),
			)
		}), HeadlessOptions{Scale: 1, verifyIncremental: true})
		defer hHang.Close()
		noErrors(t, hHang)
		hHang.do(func() {
			rn := hHang.w.presented.byID.get("r/t")
			ln := linkFor(rn, 1)
			if len(rn.para.Lines) < 2 || ln == nil || len(ln.hits) != 1 {
				t.Fatalf("unexpected hanging link state: lines=%d ln=%+v", len(rn.para.Lines), ln)
			}
			boxSegs := rn.para.AppendRunSegments(nil, 0)
			hitSegs := rn.para.AppendLineRunSegments(nil, 0, true)
			if len(boxSegs) < 2 || len(hitSegs) < 2 || boxSegs[1].Run != 1 || !(hitSegs[1].Right > boxSegs[1].Right) {
				t.Fatalf("expected hanging space on line 0 link segment: box=%+v hit=%+v", boxSegs, hitSegs)
			}
			boxW := boxSegs[1].Right - boxSegs[1].Left
			if !(ln.hits[0].Width > boxW) {
				t.Errorf("link hit width %v did not include hanging space past box width %v", ln.hits[0].Width, boxW)
			}
		})

		// Part B: 20 links (>16 cap) including a Bidi split link -> verify MinCluster bounds & hanging hit.
		bidiClicked := 0
		spans20 := []TextSpan{
			Span("גג "),
			Span("בב aa").Background(RGB(0xeeeeee)).PaddingX(6).Link(func(*Cx) { bidiClicked++ }),
			Span(" dd\n"),
		}
		for i := 0; i < 19; i++ {
			spans20 = append(spans20, Span(fmt.Sprintf("k%d ", i)).PaddingX(2).Link(func(*Cx) {}))
		}
		h20 := NewHeadless(newView(func(cx *Cx) Element {
			return Div().ID("r").Width(600).Child(Rich(spans20...).ID("t20"))
		}), HeadlessOptions{Scale: 1, verifyIncremental: true})
		defer h20.Close()
		noErrors(t, h20)
		h20.do(func() {
			rn := h20.w.presented.byID.get("r/t20")
			if len(rn.children) != 20 {
				t.Fatalf("links = %d, want 20", len(rn.children))
			}
			bidiLn := rn.children[0]
			if len(bidiLn.hits) != 2 || bidiLn.hits[0].X+bidiLn.hits[0].Width >= bidiLn.hits[1].X {
				t.Fatalf("expected Bidi link split into 2 pieces, got %+v", bidiLn.hits)
			}
			// Logical start of "בב aa" is RTL "בב" on the right (hits[1]), even among >16 links.
			if bidiLn.bounds != bidiLn.hits[1] {
				t.Errorf("Bidi link bounds = %+v, want MinCluster reading-start piece %+v", bidiLn.bounds, bidiLn.hits[1])
			}

			// Verify 0 allocs/op inside placeLinks chunk loop when hits stay empty (>16 links across multiple lines).
			b := &builder{f: h20.w.presented, w: h20.w, scale: 1, fonts: h20.app.fonts}
			probePara := h20.app.fonts.LayoutRuns("aaa\nbbb", []text.Run{{End: 3}, {End: 7}}, text.Style{Size: 16}, text.LayoutOptions{})
			emptyLinks := make([]*node, 20)
			for i := range emptyLinks {
				emptyLinks[i] = &node{nodeBuild: &nodeBuild{kind: kindDiv, role: RoleLink, linkSpan: 100 + i}}
			}
			emptyNode := &node{
				nodeBuild: &nodeBuild{kind: kindText},
				nodeFrame: nodeFrame{para: probePara, zoom: 1},
				children:  emptyLinks,
			}
			allocs := testing.AllocsPerRun(50, func() {
				b.placeLinks(emptyNode, Rect{Width: 600, Height: 200}, false)
			})
			if allocs != 0 {
				t.Errorf("placeLinks(>16 links) allocs = %v, want 0 (leads spilled to heap?)", allocs)
			}
		})
	})

	t.Run("RichSelectionPaintsStrictlyBeforeGlyphs", func(t *testing.T) {
		selCol := RGB(0x11aa44)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Padding(10).Width(110).Child(
				Rich(
					Span("alpha beta "),
					Span("gamma delta").Background(RGB(0xfff0c2)).PaddingY(6),
				).ID("r").Selectable().Width(90),
			)
		})
		h := headless(t, v)
		theme := LightTheme()
		theme.Selection = selCol
		h.do(func() {
			h.app.SetTheme(theme)
			(*platformHandler)(h.w).FocusChanged(true)
		})
		noErrors(t, h)
		h.Focus("root/r")
		if err := h.Press("mod-a"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)

		h.do(func() {
			sc := h.w.presented.scene
			rn := h.w.presented.byID.get("root/r")
			if rn == nil || rn.para == nil || len(rn.para.Lines) < 2 {
				t.Fatalf("expected >= 2 wrapped lines, got %+v", rn)
			}
			wantSel := toSceneColor(selCol, 1)
			selQuads, lastSelCmd, firstGlyphCmd := 0, -1, -1
			for ci, c := range sc.Cmds {
				switch c.Kind {
				case scene.CmdQuads:
					for qi := c.Start; qi < c.End; qi++ {
						if sc.Quads[qi].Fill == wantSel {
							selQuads++
							lastSelCmd = ci
						}
					}
				case scene.CmdGlyphs:
					if firstGlyphCmd < 0 {
						firstGlyphCmd = ci
					}
				}
			}
			if selQuads < 2 || lastSelCmd < 0 || firstGlyphCmd < 0 || lastSelCmd > firstGlyphCmd {
				t.Errorf("Rich selection order wrong: selQuads=%d lastSelCmd=%d firstGlyphCmd=%d", selQuads, lastSelCmd, firstGlyphCmd)
			}
		})
	})

	t.Run("ExtremeTinyScalePrivateRedactionExpandsFullDevicePixel", func(t *testing.T) {
		const tinyScale = float32(1e-5)
		buildBoxed := func(clipSelf bool) Element {
			// Div("scaled") PaddingLeft/Top (45k) + EffectOrigin(0,0) + ScaleEffect(1e-5) puts
			// both the box edge and paddingBox edge at ~0.45 device px with ~8x6 px box coverage.
			r := Rich(
				Span("giant").Background(boxBg).PaddingX(400_000).PaddingY(300_000),
			).ID("priv").Width(1_200_000).PaddingTop(300_000).Private()
			if clipSelf {
				r = r.Height(700_000).OverflowHidden()
			}
			return Div().ID("root").Background(White).Child(
				Div().ID("scaled").Width(2_000_000).Height(1_500_000).
					PaddingLeft(45_000).PaddingTop(45_000).EffectOrigin(0, 0).ScaleEffect(tinyScale).Child(r),
			)
		}
		buildBoxless := func() Element {
			r := Rich(
				Span("giant").PaddingX(400_000).PaddingY(300_000),
			).ID("priv").Width(1_200_000).PaddingTop(300_000).Private()
			return Div().ID("root").Background(White).Child(
				Div().ID("scaled").Width(2_000_000).Height(1_500_000).
					PaddingLeft(45_000).PaddingTop(45_000).EffectOrigin(0, 0).ScaleEffect(tinyScale).Child(r),
			)
		}

		// 1. Boxless baseline at tinyScale: zero isolation layers.
		hBoxless := NewHeadless(newView(func(cx *Cx) Element { return buildBoxless() }), HeadlessOptions{Width: 120, Height: 80, Scale: 1, verifyIncremental: true})
		defer hBoxless.Close()
		hBoxless.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
		noErrors(t, hBoxless)
		hBoxless.do(func() {
			if got := len(hBoxless.w.presented.scene.Layers); got != 0 {
				t.Errorf("boxless tiny-scale Private opened %d layers, want 0", got)
			}
		})

		// 2. Unclipped and OverflowHidden boxed Private nodes at ScaleEffect(1e-5).
		wantFill := toSceneColor(boxBg, 1)
		for _, tc := range []struct {
			name     string
			clipSelf bool
		}{
			{"unclipped", false},
			{"overflow-hidden", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := NewHeadless(newView(func(cx *Cx) Element { return buildBoxed(tc.clipSelf) }), HeadlessOptions{Width: 120, Height: 80, Scale: 1, verifyIncremental: true})
				defer h.Close()
				h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
				noErrors(t, h)

				h.do(func() {
					sc := h.w.presented.scene
					if len(sc.Layers) != 1 {
						t.Fatalf("%s tiny-scale layers = %d, want 1", tc.name, len(sc.Layers))
					}
					var bq *scene.Quad
					for i := range sc.Quads {
						if sc.Quads[i].Fill == wantFill {
							bq = &sc.Quads[i]
							break
						}
					}
					if bq == nil {
						t.Fatalf("%s missing scaled decoration box quad", tc.name)
					}
					target := bq.Bounds
					if tc.clipSelf {
						pb := h.w.presented.byID.get("root/scaled/priv").paddingBox()
						target = scene.Rect{X: pb.X * tinyScale, Y: pb.Y * tinyScale, W: pb.Width * tinyScale, H: pb.Height * tinyScale}
					}
					if target.X < 0.4 || target.X > 0.5 || target.W < 7 || target.H < 5 {
						t.Fatalf("%s target bounds = %+v, want X near 0.45 and multi-pixel W/H", tc.name, target)
					}
					red := sc.Redacted()
					expanded := false
					for _, q := range red.Quads {
						if q.Redact && q.Fill.A == 1 &&
							q.Bounds.X <= target.X-0.999 && q.Bounds.Y <= target.Y-0.999 &&
							q.Bounds.X+q.Bounds.W >= target.X+target.W+0.999 &&
							q.Bounds.Y+q.Bounds.H >= target.Y+target.H+0.999 {
							expanded = true
							break
						}
					}
					if !expanded {
						t.Errorf("%s layer Redact quad did not expand >= 1.0 device px past %+v (redQuads=%+v)", tc.name, target, red.Quads)
					}
				})

				// Pixel checks only when a real GPU renderer is available; keep all geometry assertions above regardless.
				assertNoLeakedMagenta(t, h)
				if !tc.clipSelf {
					sensBoxed, errBoxed := hello(t, h, agent.CapSensitive).Screenshot(agent.ScreenshotParams{})
					if errBoxed == nil {
						sensBoxless, errBoxless := hello(t, hBoxless, agent.CapSensitive).Screenshot(agent.ScreenshotParams{})
						if errBoxless == nil {
							imgB, errB := decodePNG(sensBoxed.PNG)
							imgL, errL := decodePNG(sensBoxless.PNG)
							if errB != nil || errL != nil {
								t.Fatalf("decodePNG errB=%v errL=%v", errB, errL)
							}
							diffPixels := 0
							b := imgB.Bounds()
							for y := b.Min.Y; y < min(b.Max.Y, 16); y++ {
								for x := b.Min.X; x < min(b.Max.X, 16); x++ {
									if imgB.RGBAAt(x, y) != imgL.RGBAAt(x, y) {
										diffPixels++
									}
								}
							}
							if diffPixels < 16 {
								t.Errorf("expected foreground pixel diff between boxed and boxless tinyScale scenes, got %d px", diffPixels)
							}
						}
					}
				}
			})
		}
	})
}
