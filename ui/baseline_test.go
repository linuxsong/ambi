package ui

import (
	"fmt"
	"math"
	"testing"
)

// baselineGlyphY returns the minimum Y coordinate of glyphs drawn in color c
// (the first line's baseline for non-empty Latin glyphs with Y offset 0).
func baselineGlyphY(t *testing.T, h *Headless, c Color) float32 {
	t.Helper()
	var y float32
	found := false
	h.do(func() {
		want := toSceneColor(c, 1)
		for _, g := range h.w.presented.scene.Glyphs {
			if g.Color != want {
				continue
			}
			if !found || g.Y < y {
				y = g.Y
				found = true
			}
		}
	})
	if !found {
		t.Fatalf("no glyphs found for color %#x", c)
	}
	return y
}

func baselineGlyphYInNode(t *testing.T, h *Headless, id string) float32 {
	t.Helper()
	var y float32
	found := false
	h.do(func() {
		n := h.w.presented.byID.get(id)
		if n == nil {
			t.Fatalf("node %q missing", id)
		}
		scale := h.w.scale
		cb := n.contentBox()
		x0, x1 := cb.X*scale-1, (cb.X+cb.Width)*scale+1
		y0, y1 := cb.Y*scale-1, (cb.Y+cb.Height)*scale+1
		for _, g := range h.w.presented.scene.Glyphs {
			if g.X < x0 || g.X > x1 || g.Y < y0 || g.Y > y1 {
				continue
			}
			if !found || g.Y < y {
				y = g.Y
				found = true
			}
		}
	})
	if !found {
		t.Fatalf("no glyphs found in node %q", id)
	}
	return y
}

// baselineOfNode computes the presented first-line baseline in physical pixels
// directly from the presented node's content box and laid-out paragraph or
// multi-line Blocks cache.
func baselineOfNode(t *testing.T, h *Headless, id string) float32 {
	t.Helper()
	var b float32
	h.do(func() {
		n := h.w.presented.byID.get(id)
		if n == nil {
			t.Fatalf("node %q missing", id)
		}
		scale := h.w.scale
		cb := n.contentBox()
		if n.multilineField() {
			if n.para != nil {
				t.Fatalf("multi-line node %q unexpectedly retains n.para", id)
			}
			var base float32
			if n.value == "" && n.tf.placeholder != "" {
				bld := &builder{w: h.w, fonts: h.w.app.fonts, scale: scale}
				base = bld.areaPlaceholderLayout(n, n.layoutContent(scale).Width).Baseline
			} else if st := h.w.states[id]; st != nil && st.area != nil && st.area.blocks != nil {
				base = st.area.blocks.Baseline()
			} else {
				t.Fatalf("multi-line node %q missing area.blocks", id)
			}
			b = cb.Y*scale + base
			return
		}
		if n.para == nil {
			t.Fatalf("node %q has nil paragraph", id)
		}
		if n.kind == kindTextField {
			b = cb.Y*scale + (cb.Height*scale-n.para.LineHeight)/2 + n.para.Baseline
			return
		}
		b = cb.Y*scale + n.para.Baseline
	})
	return b
}

func assertBaselinesClose(t *testing.T, label string, a, b, maxPhysicalDiff float32) {
	t.Helper()
	if diff := float32(math.Abs(float64(a - b))); diff > maxPhysicalDiff {
		t.Fatalf("%s baseline mismatch: %v vs %v (diff %v > %v physical px)", label, a, b, diff, maxPhysicalDiff)
	}
}

func TestBaselineAlignTextSizes(t *testing.T) {
	colSmall := RGB(0x210001)
	colLarge := RGB(0x210002)
	colMono := RGB(0x210003)
	colMulti := RGB(0x210004)
	colRTL := RGB(0x210005)

	for _, scale := range []float32{1, 1.5, 2} {
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			name := fmt.Sprintf("scale=%g/dir=%v", scale, dir)
			t.Run(name, func(t *testing.T) {
				v := newView(func(*Cx) Element {
					return Div().ID("root").Row().AlignItems(Baseline).Padding(12).Gap(8).
						Child(
							Text("Label").ID("small").FontSize(12).TextColor(colSmall),
							Text("Large").ID("large").FontSize(26).Bold().TextColor(colLarge),
							Text("Mono").ID("mono").FontSize(14).Mono().PaddingTop(7).BorderColor(RGB(0x333333)).BorderTopWidth(2).TextColor(colMono),
							Text("Line1\nLine2").ID("multi").FontSize(15).LineHeight(1.5).TextColor(colMulti),
							Text("").ID("empty").FontSize(16),
							Text("Top").ID("top").FontSize(12).AlignSelf(Start),
							Div().ID("plain").Width(24).Height(18),
							Text("Side").ID("side").FontSize(14).TextColor(colRTL),
						)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 240, Scale: scale, LayoutDirection: dir, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				refGlyph := baselineGlyphY(t, h, colLarge)
				refPara := baselineOfNode(t, h, "root/large")
				assertBaselinesClose(t, "large glyph vs para", refGlyph, refPara, 0.01)

				for _, tc := range []struct {
					id  string
					col Color
				}{
					{"root/small", colSmall},
					{"root/mono", colMono},
					{"root/multi", colMulti},
					{"root/side", colRTL},
				} {
					gy := baselineGlyphY(t, h, tc.col)
					py := baselineOfNode(t, h, tc.id)
					assertBaselinesClose(t, tc.id+" glyph vs large", gy, refGlyph, 1.0)
					assertBaselinesClose(t, tc.id+" para vs large", py, refPara, 1.0)
				}

				// Empty text retains a strut baseline and aligns on the same baseline as non-empty text.
				emptyY := baselineOfNode(t, h, "root/empty")
				assertBaselinesClose(t, "root/empty vs large", emptyY, refPara, 1.0)

				// AlignSelf(Start) and unbaselined Div do not participate in baseline alignment.
				h.do(func() {
					topNode := h.w.presented.byID.get("root/top")
					plainNode := h.w.presented.byID.get("root/plain")
					rootNode := h.w.presented.byID.get("root")
					contentTop := rootNode.contentBox().Y
					if math.Abs(float64(topNode.bounds.Y-contentTop)) > 1.0/float64(scale) {
						t.Fatalf("AlignSelf(Start) moved down: top.Y=%v, contentTop=%v", topNode.bounds.Y, contentTop)
					}
					// plain Div has no baseline; bottom edge aligns to the baseline.
					plainBottom := (plainNode.bounds.Y + plainNode.bounds.Height) * scale
					assertBaselinesClose(t, "plain box bottom vs baseline", plainBottom, refPara, 1.0)
				})
			})
		}
	}
}

func TestBaselineAlignField(t *testing.T) {
	colLabel := RGB(0x310001)
	colField := RGB(0x310002)
	colTallField := RGB(0x310003)
	colBtn := RGB(0x310004)

	for _, scale := range []float32{1, 1.5, 2} {
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			name := fmt.Sprintf("scale=%g/dir=%v", scale, dir)
			t.Run(name, func(t *testing.T) {
				val := "Alice"
				tallVal := "Tall"
				numVal := 42.0
				emptyVal := ""
				v := newView(func(*Cx) Element {
					return Div().ID("root").Row().AlignItems(Baseline).Padding(12).Gap(10).
						Child(
							Text("Name").ID("label").FontSize(13).TextColor(colLabel),
							TextField("field", val).OnChange(func(_ *Cx, s string) { val = s }).Width(120).FontSize(13).TextColor(colField),
							TextField("tall", tallVal).OnChange(func(_ *Cx, s string) { tallVal = s }).Width(100).Height(46).FontSize(14).LineHeight(2.0).TextColor(colTallField),
							TextField("empty", emptyVal).OnChange(func(_ *Cx, s string) { emptyVal = s }).Placeholder("Hint").Width(90).FontSize(13),
							NumberField("num", numVal).FontSize(13),
							Button("save", "Save").FontSize(13).TextColor(colBtn),
						)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 760, Height: 200, Scale: scale, LayoutDirection: dir, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				refGlyph := baselineGlyphY(t, h, colTallField)
				refPara := baselineOfNode(t, h, "root/tall")
				assertBaselinesClose(t, "tall field glyph vs para", refGlyph, refPara, 0.01)

				for _, tc := range []struct {
					id  string
					col Color
				}{
					{"root/label", colLabel},
					{"root/field", colField},
				} {
					assertBaselinesClose(t, tc.id+" glyph vs tall field", baselineGlyphY(t, h, tc.col), refGlyph, 1.0)
					assertBaselinesClose(t, tc.id+" para vs tall field", baselineOfNode(t, h, tc.id), refPara, 1.0)
				}
				assertBaselinesClose(t, "button text glyph vs tall field", baselineGlyphY(t, h, colBtn), refGlyph, 1.0)
				assertBaselinesClose(t, "numberfield glyph vs tall field", baselineGlyphYInNode(t, h, "root/num"), refGlyph, 1.0)
				assertBaselinesClose(t, "numberfield para vs tall field", baselineOfNode(t, h, "root/num"), refPara, 1.0)

				// Empty field (showing muted placeholder) still places its text at the same baseline.
				assertBaselinesClose(t, "empty field para vs tall field", baselineOfNode(t, h, "root/empty"), refPara, 1.0)

				// Focusing and typing into the empty field does not shift the row baseline.
				var beforeLabelY, beforeEmptyY float32
				h.do(func() {
					beforeLabelY = h.w.presented.byID.get("root/label").bounds.Y
					beforeEmptyY = h.w.presented.byID.get("root/empty").bounds.Y
				})
				h.Focus("root/empty")
				h.Type("Typed")
				noErrors(t, h)
				h.do(func() {
					afterLabelY := h.w.presented.byID.get("root/label").bounds.Y
					afterEmptyY := h.w.presented.byID.get("root/empty").bounds.Y
					if afterLabelY != beforeLabelY || afterEmptyY != beforeEmptyY {
						t.Fatalf("typing shifted baseline positions: label %v->%v, field %v->%v",
							beforeLabelY, afterLabelY, beforeEmptyY, afterEmptyY)
					}
				})
			})
		}
	}
}

func TestBaselineAlignTextArea(t *testing.T) {
	colLabel := RGB(0x410001)
	colArea := RGB(0x410002)
	colEditor := RGB(0x410003)

	t.Run("first_line_alignment_and_scroll_stability", func(t *testing.T) {
		notes := "First line\nSecond line\nThird line\nFourth line\nFifth line\nSixth line"
		emptyNotes := ""
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().AlignItems(Baseline).Padding(10).Gap(12).
				Child(
					Text("Notes").ID("label").FontSize(14).TextColor(colLabel),
					TextArea("area", notes).OnChange(func(_ *Cx, s string) { notes = s }).Rows(3).Width(180).FontSize(14).LineHeight(1.5).TextColor(colArea),
					TextArea("empty-area", emptyNotes).OnChange(func(_ *Cx, s string) { emptyNotes = s }).Placeholder("Enter notes").Rows(3).Width(140).FontSize(14),
				)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 260, Scale: 2, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		labelY := baselineGlyphY(t, h, colLabel)
		areaY := baselineGlyphY(t, h, colArea)
		assertBaselinesClose(t, "label vs TextArea first line glyph", labelY, areaY, 1.0)
		assertBaselinesClose(t, "label vs TextArea first line para", baselineOfNode(t, h, "root/label"), baselineOfNode(t, h, "root/area"), 1.0)
		assertBaselinesClose(t, "empty TextArea vs label", baselineOfNode(t, h, "root/empty-area"), baselineOfNode(t, h, "root/label"), 1.0)

		// Verify the label aligns to the FIRST line (top-aligned), not the vertical center or bottom of the 3-row area.
		var areaTop, areaHeight, labelTop float32
		h.do(func() {
			an := h.w.presented.byID.get("root/area")
			ln := h.w.presented.byID.get("root/label")
			areaTop, areaHeight = an.bounds.Y, an.bounds.Height
			labelTop = ln.bounds.Y
			// TextArea has Border(1)+Padding(8)=9 top inset; label has 0 -> label sits ~9px below areaTop.
			if labelTop <= areaTop || labelTop >= areaTop+areaHeight/2 {
				t.Fatalf("expected label near TextArea first line: labelTop=%v, areaTop=%v, areaHeight=%v", labelTop, areaTop, areaHeight)
			}
		})

		// Focus the TextArea and move the caret down so the text scrolls.
		h.Focus("root/area")
		for range 5 {
			if err := h.Press("down"); err != nil {
				t.Fatalf("Press(down): %v", err)
			}
		}
		noErrors(t, h)
		h.do(func() {
			if y := h.w.presented.byID.get("root/area").scroll.Y; y <= 0 {
				t.Fatalf("expected TextArea scroll offset > 0 after moving down, got %v", y)
			}
			if got := h.w.presented.byID.get("root/label").bounds.Y; got != labelTop {
				t.Fatalf("TextArea scroll shifted sibling label Y: %v -> %v", labelTop, got)
			}
		})
	})

	t.Run("auto_growing_editor", func(t *testing.T) {
		query := "SELECT 1"
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().AlignItems(Baseline).Padding(8).Gap(10).
				Child(
					Text("Query").ID("label").FontSize(14).TextColor(colLabel),
					Editor("ed", query).OnChange(func(_ *Cx, s string) { query = s }).Rows(1).MaxRows(4).Width(200).FontSize(14).TextColor(colEditor),
				)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 240, Scale: 1.5, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		assertBaselinesClose(t, "label vs Editor line 1", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colEditor), 1.0)
		var initialLabelY float32
		h.do(func() { initialLabelY = h.w.presented.byID.get("root/label").bounds.Y })

		// Grow the editor to 3 lines: first-line baseline must stay unchanged.
		update(h, v, func() { query = "SELECT 1\nFROM logs\nWHERE ok = true" })
		noErrors(t, h)
		assertBaselinesClose(t, "label vs grown Editor line 1", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colEditor), 1.0)
		h.do(func() {
			if got := h.w.presented.byID.get("root/label").bounds.Y; got != initialLabelY {
				t.Fatalf("Editor growth shifted label Y: %v -> %v", initialLabelY, got)
			}
		})
	})
}

func TestBaselineAlignRichText(t *testing.T) {
	colLabel := RGB(0x510001)
	colRich := RGB(0x510002)

	narrow := false
	v := newView(func(*Cx) Element {
		w := float32(260)
		if narrow {
			w = 55
		}
		return Div().ID("root").Row().AlignItems(Baseline).Padding(10).Gap(8).
			Child(
				Text("Latency:").ID("label").FontSize(13).TextColor(colLabel),
				Div().Width(w).Child(
					Rich(
						Span("small ").FontSize(13).TextColor(colRich),
						Span("BIG").FontSize(28).TextColor(colRich),
					).ID("rich").FontSize(13),
				),
			)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 200, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Wide box: "small " and "BIG" are on line 0, so first baseline rises to match 28px.
	wideLabel := baselineGlyphY(t, h, colLabel)
	wideRichPara := baselineOfNode(t, h, "root/rich")
	assertBaselinesClose(t, "wide rich vs label", wideLabel, wideRichPara, 1.0)

	// Narrow box: "BIG" wraps onto line 1; line 0 only has 13px text so baseline drops.
	update(h, v, func() { narrow = true })
	noErrors(t, h)
	narrowLabel := baselineGlyphY(t, h, colLabel)
	narrowRichPara := baselineOfNode(t, h, "root/rich")
	assertBaselinesClose(t, "narrow rich vs label", narrowLabel, narrowRichPara, 1.0)
	if narrowRichPara >= wideRichPara-2 {
		t.Fatalf("expected wrapping BIG onto line 2 to reduce first baseline: wide=%v, narrow=%v", wideRichPara, narrowRichPara)
	}
}

func TestBaselineIncrementalReuse(t *testing.T) {
	colLabel := RGB(0x610001)
	colValue := RGB(0x610002)
	colField := RGB(0x610003)

	fontSize := float32(14)
	lineHeight := float32(1.2)
	align := Baseline
	siblingTick := 0
	fieldVal := "abc"
	areaVal := "line1\nline2"

	childView := newView(func(*Cx) Element {
		return Div().ID("card").Row().AlignItems(align).Gap(8).Padding(8).
			Child(
				Text("Item").ID("item").FontSize(fontSize).LineHeight(lineHeight).TextColor(colLabel),
				Div().ID("memo").Row().AlignItems(Baseline).Gap(4).
					Child(
						Text("Value").ID("val").FontSize(fontSize+8).TextColor(colValue),
						TextField("tf", fieldVal).OnChange(func(_ *Cx, s string) { fieldVal = s }).Width(100).FontSize(fontSize).TextColor(colField),
					),
				TextArea("ta", areaVal).OnChange(func(_ *Cx, s string) { areaVal = s }).Rows(2).Width(120).FontSize(fontSize),
			)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).
			Child(
				Text(fmt.Sprintf("tick %d", siblingTick)).ID("tick"),
				Embed(childView),
			)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 260, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	assertBaselinesClose(t, "initial item vs val", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colValue), 1.0)
	assertBaselinesClose(t, "initial field vs val", baselineGlyphY(t, h, colField), baselineGlyphY(t, h, colValue), 1.0)

	// 1. Mutate unrelated sibling so childView takes the incremental reuse path.
	update(h, root, func() { siblingTick++ })
	noErrors(t, h)

	// 2. Mutate fontSize and lineHeight in childView.
	update(h, childView, func() {
		fontSize = 18
		lineHeight = 1.8
	})
	noErrors(t, h)
	assertBaselinesClose(t, "updated fontSize item vs val", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colValue), 1.0)
	assertBaselinesClose(t, "updated fontSize field vs val", baselineGlyphY(t, h, colField), baselineGlyphY(t, h, colValue), 1.0)

	// 3. Switch AlignItems Baseline -> Start -> Baseline.
	update(h, childView, func() { align = Start })
	noErrors(t, h)
	update(h, childView, func() { align = Baseline })
	noErrors(t, h)
	assertBaselinesClose(t, "restored baseline alignment", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colValue), 1.0)

	// 4. Scale change invalidates layout caches and keeps baseline alignment exact.
	h.Resize(640, 260, 2)
	noErrors(t, h)
	assertBaselinesClose(t, "scale=2 item vs val", baselineGlyphY(t, h, colLabel), baselineGlyphY(t, h, colValue), 1.0)
	assertBaselinesClose(t, "scale=2 field vs val", baselineGlyphY(t, h, colField), baselineGlyphY(t, h, colValue), 1.0)
}
