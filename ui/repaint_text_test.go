package ui

import (
	"testing"
	"time"
)

func TestTextColorRepaintInheritanceAndImmutability(t *testing.T) {
	base, hover, fixed := RGB(0x223344), RGB(0xaabbcc), RGB(0x887766)
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().TextColor(base).Child(
			Div().ID("target").Column().HoverStyle(func(s *Style) { s.TextColor(hover) }).Child(
				Div().ID("middle").Row().Child(Text("inherited").ID("label"), Icon(IconCheck).ID("icon")),
				Div().ID("fixed").TextColor(fixed).Child(Text("fixed").ID("label")),
				Text("transparent").ID("clear").TextColor(Transparent)))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var old *frame
	var oldSnapshot repaintFrameSnapshot
	h.do(func() {
		old = h.w.presented
		oldSnapshot = snapshotRepaintFrame(old)
		h.w.state("root/target").setHovered(true)
		h.w.markPaintState("root/target")
	})
	assertStateRepaint(t, h, true)
	h.do(func() {
		f := h.w.presented
		for id, want := range map[string]Color{
			"root/target/middle/label": hover,
			"root/target/middle/icon":  hover,
			"root/target/fixed/label":  fixed,
			"root/target/clear":        Transparent,
		} {
			n := f.byID.get(id)
			if n == nil || f.effectiveTextColor(n) != want {
				t.Errorf("%s did not resolve inherited color %v", id, want)
			}
		}
		n := f.byID.get("root/target/middle/label")
		if n != old.byID.get(n.id) || n.ts.color != base {
			t.Error("text repaint replaced or changed the immutable built node")
		}
		if len(f.paintTextColors) != 1 {
			t.Errorf("text overrides = %d, want one source declaration", len(f.paintTextColors))
		}
		assertRepaintSnapshot(t, oldSnapshot)
	})

	// A full build while hovered bakes the declaration into node.style.
	// Hover-leave must remove it and inherit the parent, not that old ts.
	update(h, root, func() {})
	assertStateRepaint(t, h, false)
	h.do(func() {
		h.w.state("root/target").setHovered(false)
		h.w.markPaintState("root/target")
	})
	assertStateRepaint(t, h, true)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/target/middle/label")
		if n.ts.color != hover || f.effectiveTextColor(n) != base {
			t.Error("removed declaration reused the full build's hovered text color")
		}
	})
}

func TestTextColorRepaintRichPriority(t *testing.T) {
	base, hover, explicit := RGB(0x223344), RGB(0xaabbcc), RGB(0x887766)
	var parentStyle Style
	parentStyle.TextColor(base)
	parent := &node{nodeBuild: &nodeBuild{style: parentStyle, ts: textStyle{color: base}}}
	n := &node{nodeBuild: &nodeBuild{kind: kindText, ts: textStyle{color: base}, spans: []TextSpan{
		Span("inherited").Underline().Strikethrough(),
		Span("explicit").TextColor(explicit).Underline(),
		Span("link").Link(func(*Cx) {}),
		Span("clear").Link(func(*Cx) {}).TextColor(Transparent),
	}}, up: testSlot(parent)}
	f := &frame{paintTextColors: map[*node]paintTextColor{parent: {color: hover, set: true}}}
	b := &builder{f: f, th: LightTheme(), w: &windowRuntime{}}
	for i, want := range []Color{hover, explicit, b.th.Accent, Transparent} {
		if got := b.spanColor(n, i, 0.5); got != toSceneColor(want, 0.5) {
			t.Errorf("span %d = %v, want %v", i, got, want)
		}
	}
	link := &node{nodeBuild: &nodeBuild{id: "link", role: RoleLink, linkSpan: 2}, up: testSlot(n)}
	n.children = []*node{link}
	b.w.interact.hover.chain = []string{"link"}
	if got := b.spanColor(n, 2, 1); got != toSceneColor(linkHoverColor(b.th), 1) {
		t.Error("inherited overlay replaced the hovered link accent")
	}
	if dark := DarkTheme(); linkHoverColor(dark) == dark.AccentHover {
		t.Fatal("linkHoverColor must be decoupled from solid-fill AccentHover")
	}
	n.disabled = true
	if got := b.spanColor(n, 2, 1); got != toSceneColor(hover, 1) {
		t.Error("disabled link did not use the inherited text color")
	}
}

func TestTextColorRepaintTransitionInterruptAndRebuild(t *testing.T) {
	base, hover := RGB(0x223344), RGB(0xaabbcc)
	label := "before"
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("target").TextColor(base).Transition(100 * time.Millisecond).Ease(Linear).
				HoverStyle(func(s *Style) { s.TextColor(hover) }).Child(Text(label).ID("label")))
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	setHover := func(value bool) {
		h.do(func() {
			h.w.state("root/target").setHovered(value)
			h.w.markPaintState("root/target")
		})
		assertStateRepaint(t, h, true)
	}
	color := func() (out Color) {
		h.do(func() { f := h.w.presented; out = f.effectiveTextColor(f.byID.get("root/target/label")) })
		return
	}
	setHover(true)
	h.Advance(40 * time.Millisecond)
	assertStateRepaint(t, h, true)
	if c := color(); c == base || c == hover {
		t.Fatalf("transition did not sample an intermediate text color: %v", c)
	}
	setHover(false)
	h.Advance(20 * time.Millisecond)
	setHover(true)
	h.Advance(200 * time.Millisecond)
	assertStateRepaint(t, h, true)
	if color() != hover || h.Animating() {
		t.Fatal("interrupted text transition did not finish at its latest target")
	}
	update(h, root, func() { label = "after" })
	assertStateRepaint(t, h, false)
	if color() != hover {
		t.Fatal("full rebuild lost the completed text color")
	}
	setHover(false)
	h.Advance(200 * time.Millisecond)
	if color() != base {
		t.Fatal("transition after a full rebuild did not return to its base")
	}
}

func TestTextColorRepaintLayerBoundaries(t *testing.T) {
	base, hover, explicit := RGB(0x223344), RGB(0xaabbcc), RGB(0x887766)
	for _, tc := range []struct {
		name        string
		independent bool
		explicit    bool
		remove      bool
		unrelated   bool
		want        bool
	}{
		{name: "inherited", want: false},
		{name: "explicit barrier", explicit: true, want: true},
		{name: "removed barrier", explicit: true, remove: true, want: false},
		{name: "independent caret", independent: true, want: true},
		{name: "independent removed barrier", independent: true, explicit: true, remove: true, want: true},
		{name: "unrelated", unrelated: true, want: true},
		{name: "unrelated removed barrier", unrelated: true, explicit: true, remove: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var initial, changed, local Style
			initial.TextColor(base)
			changed.TextColor(hover)
			anchor := &node{nodeBuild: &nodeBuild{style: initial, ts: textStyle{color: base}}}
			changedNode := anchor
			if tc.unrelated {
				changedNode = &node{nodeBuild: &nodeBuild{style: initial, ts: textStyle{color: base}}}
			}
			if tc.explicit {
				local.TextColor(explicit)
			}
			root := &node{nodeBuild: &nodeBuild{style: local, ts: textStyle{color: base}.inherit(&local, nil)}, up: testSlot(anchor)}
			prev := &frame{textColorLayers: map[*node]textColorLayer{root: {base: base, inherited: !tc.independent}}}
			next := *prev
			next.paintOverrides = map[*node]Style{changedNode: changed}
			if tc.remove {
				next.paintOverrides[root] = Style{}
			}
			w := &windowRuntime{}
			if got := w.prepareTextColors(prev, &next); got != tc.want {
				t.Fatalf("allowed = %v, want %v", got, tc.want)
			}
			if tc.want {
				want := base
				if tc.explicit && !tc.remove {
					want = explicit
				}
				if got := next.effectiveTextColor(root); got != want {
					t.Errorf("layer color = %v, want %v", got, want)
				}
			}
		})
	}
}

func TestTextColorRepaintFieldsAndDecorations(t *testing.T) {
	base, hover, explicit := RGB(0x223344), RGB(0xaabbcc), RGB(0x887766)
	for _, kind := range []string{"field", "area", "editor", "placeholder"} {
		t.Run(kind, func(t *testing.T) {
			value := "decorated body"
			if kind == "placeholder" {
				value = ""
			}
			hoverStyle := func(s *Style) { s.TextColor(hover) }
			root := newView(func(cx *Cx) Element {
				var field Element
				switch kind {
				case "field", "placeholder":
					field = TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).TextColor(base).Placeholder("hint").HoverStyle(hoverStyle)
				case "area":
					field = TextArea("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).TextColor(base).HoverStyle(hoverStyle)
				case "editor":
					field = Editor("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).TextColor(base).HoverStyle(hoverStyle).
						Decorations(func(string) []Decoration {
							return []Decoration{Decorate(0, 9).TextColor(explicit).Underline().Strikethrough()}
						})
				}
				return Div().ID("root").Column().Child(field)
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() { h.w.setFocus("root/field", false) })
			noErrors(t, h)
			var old *node
			var oldSnapshot repaintFrameSnapshot
			h.do(func() {
				old = h.w.presented.byID.get("root/field")
				oldSnapshot = snapshotRepaintFrame(h.w.presented)
				h.w.state("root/field").setHovered(true)
				h.w.markPaintState("root/field")
			})
			assertStateRepaint(t, h, true)
			h.do(func() {
				f := h.w.presented
				if f.effectiveTextColor(f.byID.get(old.id)) != hover {
					t.Error("field body/caret color did not change")
				}
				assertRepaintSnapshot(t, oldSnapshot)
			})
		})
	}
}

func TestTextColorRepaintFocusedField(t *testing.T) {
	base, hover := RGB(0x223344), RGB(0xaabbcc)
	value := "focused"
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).TextColor(base).HoverStyle(func(s *Style) { s.TextColor(hover) }),
			Div().ID("sibling").HoverStyle(func(s *Style) { s.TextColor(hover) }).Child(Text("sibling")))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw; h.w.setFocus("root/field", false) })
	noErrors(t, h)
	h.do(func() {
		h.w.state("root/sibling").setHovered(true)
		h.w.markPaintState("root/sibling")
	})
	assertStateRepaint(t, h, true)
	h.do(func() {
		h.w.state("root/field").setHovered(true)
		h.w.markPaintState("root/field")
	})
	assertStateRepaint(t, h, true)
	h.do(func() {
		f := h.w.presented
		if got := f.effectiveTextColor(f.byID.get("root/field")); got != hover {
			t.Errorf("focused field effective text color = %v, want %v", got, hover)
		}
	})
}

func TestTextColorRepaintAnchoredLayer(t *testing.T) {
	base, hover, fixed := RGB(0x223344), RGB(0xaabbcc), RGB(0x887766)
	for _, explicit := range []bool{false, true} {
		name := "inherited"
		if explicit {
			name = "explicit"
		}
		t.Run(name, func(t *testing.T) {
			root := newView(func(cx *Cx) Element {
				layer := Div().ID("layer").Child(Text("layer text").ID("label"))
				if explicit {
					layer.TextColor(fixed)
				}
				return Div().ID("root").Column().Child(Div().ID("anchor").TextColor(base).
					HoverStyle(func(s *Style) { s.TextColor(hover) }).Child(Text("anchor"), Anchored(layer).Position(0, 100)))
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				h.w.state("root/anchor").setHovered(true)
				h.w.markPaintState("root/anchor")
			})
			assertStateRepaint(t, h, explicit)
			h.do(func() {
				f := h.w.presented
				want := hover
				if explicit {
					want = fixed
				}
				if len(f.textColorLayers) != 1 {
					t.Fatalf("layer boundary index size = %d, want one", len(f.textColorLayers))
				}
				for layer := range f.textColorLayers {
					if got := f.effectiveTextColor(layer.children[0]); got != want {
						t.Errorf("layer child color = %v, want %v", got, want)
					}
				}
			})
		})
	}
}

func TestTextColorRepaintFieldAnimationOnlyTick(t *testing.T) {
	value := "focused"
	base, target := RGB(0x223344), RGB(0xaabbcc)
	root := newView(func(cx *Cx) Element {
		return TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).TextColor(base).Transition(160 * time.Millisecond).Ease(Linear).
			HoverStyle(func(s *Style) { s.TextColor(target) })
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	plat := &fakeWindow{}
	// The fake platform does not pace refreshes. Produce one real frame per
	// manual clock step and discard its next-refresh request before returning.
	drive := func(change func(*windowRuntime)) {
		h.do(func() {
			w := h.w
			w.plat = plat
			change(w)
			w.produceFrame(true)
			w.plat = nil
			w.needsFrame, w.paintOnly, w.repaint, w.animOnly = false, false, false, false
			w.paintIDs = nil
		})
	}
	drive(func(w *windowRuntime) { w.setFocus("field", true) })
	drive(func(w *windowRuntime) {
		w.state("field").setHovered(true)
		w.markPaintState("field")
	})
	// At the start of the transition the sampled text color is unchanged.
	assertStateRepaint(t, h, true)
	var prevColor Color
	h.do(func() {
		f := h.w.presented
		prevColor = f.effectiveTextColor(f.byID.get("field"))
	})
	for _, elapsed := range []time.Duration{40 * time.Millisecond, 200 * time.Millisecond} {
		var before repaintFrameSnapshot
		drive(func(w *windowRuntime) {
			before = snapshotRepaintFrame(w.presented)
			if len(w.presented.colorTargets) == 0 || len(w.paintIDs) != 0 {
				t.Error("fixture is not an animation-only target update")
			}
			*w.app.clock = w.app.clock.Add(elapsed)
			w.stepAnimation()
			if !w.paintOnly || len(w.paintIDs) != 0 {
				t.Error("animation tick did not request repaint without changed IDs")
			}
		})
		assertStateRepaint(t, h, true)
		h.do(func() {
			f := h.w.presented
			color := f.effectiveTextColor(f.byID.get("field"))
			if color == prevColor {
				t.Error("self-drawn text transition did not advance its effective color")
			}
			prevColor = color
			assertRepaintSnapshot(t, before)
		})
	}
	h.do(func() {
		f := h.w.presented
		if f.effectiveTextColor(f.byID.get("field")) != target || len(f.colorTargets) != 0 {
			t.Error("self-drawn text transition did not finish at its target")
		}
	})
}

func TestTextColorRepaintRichInlineBox(t *testing.T) {
	base, hover, boxBg, boxBorder := RGB(0x223344), RGB(0xcc3322), RGB(0xeef4ff), RGB(0x4477aa)
	var beforePara any
	var beforeBox *spanBox
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("target").TextColor(base).Transition(100 * time.Millisecond).Ease(Linear).
				HoverStyle(func(s *Style) { s.TextColor(hover) }).
				Child(Rich(
					Span("prefix "),
					Span("pill").Background(boxBg).Border(1, boxBorder).Radius(4).PaddingX(6).PaddingY(2),
				).ID("rich")),
		)
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		n := h.w.presented.byID.get("root/target/rich")
		if n == nil || n.para == nil || len(n.spans) != 2 {
			t.Fatalf("unexpected rich node state: %+v", n)
		}
		beforePara = n.para
		beforeBox = n.spans[1].box()
		if beforeBox == nil {
			t.Fatal("expected cold spanBox on span 1")
		}
	})

	h.do(func() {
		h.w.state("root/target").setHovered(true)
		h.w.markPaintState("root/target")
	})
	assertStateRepaint(t, h, true)
	h.Advance(40 * time.Millisecond)
	assertStateRepaint(t, h, true)

	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/target/rich")
		if n.para != beforePara || n.spans[1].box() != beforeBox {
			t.Error("text color repaint did not keep shared paragraph and cold spanBox")
		}
		c := f.effectiveTextColor(n)
		if c == base || c == hover {
			t.Errorf("expected animated intermediate text color, got %v", c)
		}
		wantBg := toSceneColor(boxBg, 1)
		foundBg := false
		for _, q := range f.scene.Quads {
			if q.Fill == wantBg {
				foundBg = true
				break
			}
		}
		if !foundBg {
			t.Error("decoration box fill disappeared during text-color repaint")
		}
	})

	h.Advance(120 * time.Millisecond)
	assertStateRepaint(t, h, true)
	h.do(func() {
		f := h.w.presented
		if got := f.effectiveTextColor(f.byID.get("root/target/rich")); got != hover {
			t.Errorf("final repainted text color = %v, want %v", got, hover)
		}
	})
	noErrors(t, h)
}

func TestRepaintAnchoredDynamicTextColor(t *testing.T) {
	for _, mode := range []string{"inherited", "explicit", "theme"} {
		t.Run(mode, func(t *testing.T) {
			var color Value[Color]
			color.Set(red)
			fixed := RGB(0x345678)
			root := newView(func(*Cx) Element {
				body := Div().ID("popup").Child(Text("popup").ID("text"))
				var layer Element = body
				switch mode {
				case "explicit":
					body.TextColor(fixed)
				case "theme":
					th := LightTheme()
					th.Text = fixed
					layer = WithTheme(th, func(*Cx) Element { return body })
				}
				return Div().ID("anchor").TextColorFrom(&color).Child(Anchored(layer).Position(0, 20))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 180, Height: 100, verifyIncremental: true})
			defer h.Close()
			for _, c := range []Color{red, blue} {
				h.do(func() { color.Set(c) })
				noErrors(t, h)
				want := c
				if mode != "inherited" {
					want = fixed
				}
				h.do(func() {
					f := h.w.presented
					if n := f.byID.get("anchor/popup/text"); n == nil || f.effectiveTextColor(n) != want {
						t.Errorf("expected popup text color %v", want)
					}
					if g := f.scene.Glyphs; len(g) == 0 || g[0].Color != toSceneColor(want, 1) {
						t.Errorf("expected popup glyphs in %v, got %v", want, g)
					}
				})
			}
		})
	}
}
