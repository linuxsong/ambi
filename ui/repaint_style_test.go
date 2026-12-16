package ui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
)

func evaluateTestDivStyle(fn func(*Style)) Style {
	var s Style
	fn(&s)
	return s
}

func TestResolveDivStyleStateOrder(t *testing.T) {
	var calls []string
	add := func(name string, color uint32) func(*Style) {
		return func(s *Style) {
			if s.set != ([2]uint64{}) {
				t.Error("state callback received a previous callback's style")
			}
			calls = append(calls, name)
			s.Background(RGB(color))
		}
	}
	defaults := Style{}
	defaults.Width(20).Height(30).Background(RGB(0x111111))
	d := Div().Width(40).Background(RGB(0x222222))
	d.defaults = &defaults
	d.defStates = stateStyles{
		hover:    []func(*Style){add("default hover", 1)},
		focus:    []func(*Style){add("default focus", 2)},
		active:   []func(*Style){add("default active", 3)},
		disabled: []func(*Style){add("default disabled", 4)},
	}
	d.st = stateStyles{
		hover:    []func(*Style){add("hover", 5), nil, add("last hover", 6)},
		focus:    []func(*Style){add("focus", 7)},
		active:   []func(*Style){add("active", 8)},
		disabled: []func(*Style){add("disabled", 9)},
		dragging: []func(*Style){add("dragging", 10)},
		dragOver: []func(*Style){add("drag over", 11)},
	}
	explicitBefore, defaultsBefore := d.style, defaults
	for _, tt := range []struct {
		name  string
		state divStyleState
		calls []string
		color Color
	}{
		{"all enabled", divStyleState{Hovered: true, Pressed: true, Focused: true, Dragging: true, DragOver: true},
			[]string{"default hover", "hover", "last hover", "default focus", "focus", "default active", "active", "dragging", "drag over"}, RGB(11)},
		{"disabled", divStyleState{Disabled: true, Hovered: true, Pressed: true, Focused: true, Dragging: true, DragOver: true},
			[]string{"default focus", "focus", "default disabled", "disabled", "dragging", "drag over"}, RGB(11)},
		{"pressed outside", divStyleState{Pressed: true}, nil, RGB(0x222222)},
		{"hover only", divStyleState{Hovered: true}, []string{"default hover", "hover", "last hover"}, RGB(6)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls = nil
			s := resolveDivStyle(d, nil, false, LightTheme(), tt.state, evaluateTestDivStyle)
			if !slices.Equal(calls, tt.calls) || s.bg != tt.color {
				t.Fatalf("state order %v / color %v, want %v / %v", calls, s.bg, tt.calls, tt.color)
			}
			if s.width != px(40) || s.height != px(30) || d.style != explicitBefore || defaults != defaultsBefore {
				t.Fatal("style resolution lost defaults, explicit precedence, or mutated its description")
			}
		})
	}
}

func TestResolveDivStyleLayoutContext(t *testing.T) {
	th := LightTheme()
	for _, direction := range []flexDirection{dirRow, dirRowReverse, dirColumn, dirColumnReverse} {
		d := Div()
		d.preset = divPresetDivider
		parent := Style{direction: direction}
		s := resolveDivStyle(d, &parent, false, th, divStyleState{}, evaluateTestDivStyle)
		if s.bg != th.Border || s.shrink != 0 || s.set[0]&sShrink == 0 {
			t.Fatal("divider defaults were lost")
		}
		if direction == dirRow || direction == dirRowReverse {
			if s.width != px(1) || s.alignSelf != Stretch || s.set[0]&sHeight != 0 {
				t.Fatalf("row divider is not vertical: %+v", s)
			}
		} else if s.height != px(1) || s.alignSelf != Stretch || s.set[0]&sWidth != 0 {
			t.Fatalf("column divider is not horizontal: %+v", s)
		}
	}
	for _, tt := range []struct {
		name     string
		preset   divPreset
		explicit func(*DivElement)
		wantTop  float32
		hasTop   bool
	}{
		{"form section header", divPresetSectionHeader, nil, 12, true},
		{"form section header override", divPresetSectionHeader, func(d *DivElement) { d.MarginTop(0).TextColor(RGB(0x112233)) }, 0, true},
		{"list section header", divPresetListSectionHeader, nil, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := Div()
			d.preset = tt.preset
			if tt.explicit != nil {
				tt.explicit(d)
			}
			s := resolveDivStyle(d, nil, false, th, divStyleState{}, evaluateTestDivStyle)
			ts := (textStyle{}).inherit(&s, th)
			if s.direction != dirRow || s.alignItems != Center || s.shrink != 0 ||
				s.set[1]&sTextRole == 0 || s.textRole != TextRoleBodyStrong || s.weight != Bold ||
				ts.size != th.FontSize || ts.weight != Bold || ts.lineHeight != 0 {
				t.Fatalf("section header defaults lost: style=%+v ts=%+v", s, ts)
			}
			if (s.set[0]&sMarTop != 0) != tt.hasTop || (tt.hasTop && s.margin[0] != tt.wantTop) {
				t.Fatalf("margin top = %v (has=%v), want %v (has=%v)", s.margin[0], s.set[0]&sMarTop != 0, tt.wantTop, tt.hasTop)
			}
			if tt.explicit == nil && s.textColor != th.TextMuted {
				t.Fatalf("text color = %v, want %v", s.textColor, th.TextMuted)
			}
		})
	}
	for _, tt := range []struct {
		name     string
		d        *DivElement
		fill     bool
		grow     float32
		basis    length
		hasBasis bool
	}{
		{"root scroll", Div().OverflowYScroll(), true, 1, px(0), true},
		{"explicit zero grow", Div().OverflowYScroll().Grow(0), true, 0, length{}, false},
		{"explicit basis", Div().OverflowXScroll().Basis(25), true, 1, px(25), true},
		{"nested scroll", Div().OverflowYScroll(), false, 0, length{}, false},
		{"nested growing scroll", Div().OverflowXScroll().Grow(2), false, 2, px(0), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := resolveDivStyle(tt.d, nil, tt.fill, th, divStyleState{}, evaluateTestDivStyle)
			if s.grow != tt.grow || s.basis != tt.basis || (s.set[0]&sBasis != 0) != tt.hasBasis {
				t.Fatalf("automatic grow/basis changed: %+v", s)
			}
		})
	}
	for _, tt := range []struct {
		name     string
		d        *DivElement
		grow     float32
		hasMinH  bool
		minH     length
		hasBasis bool
		basis    length
	}{
		{"fit root scroll preserves auto basis", Div().OverflowYScroll(), 1, true, px(0), false, length{}},
		{"fit root explicit minH basis grow preserved", Div().OverflowYScroll().Grow(0).MinHeight(80).Basis(25), 0, true, px(80), true, px(25)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := resolveDivStyleWithMask(tt.d, nil, rootSizingFitHeight, th, divStyleState{}, evaluateTestDivStyle)
			if s.grow != tt.grow || (s.set[0]&sMinH != 0) != tt.hasMinH || s.minH != tt.minH ||
				(s.set[0]&sBasis != 0) != tt.hasBasis || s.basis != tt.basis {
				t.Fatalf("fit root sizing mismatch: %+v", s)
			}
		})
	}
}

func TestDivStyleVerificationCallsOnce(t *testing.T) {
	calls := 0
	d := Div().HoverStyle(func(s *Style) { calls++; s.Background(RGB(0x123456)) })
	n := &node{nodeBuild: &nodeBuild{id: "control"}}
	st := &elemState{hovered: true}
	w := &windowRuntime{verify: newVerifyPass()}
	b := &builder{w: w, th: LightTheme()}
	want := b.divStyle(d, n, st)
	w.verify = w.verify.replay()
	if got := b.divStyle(d, n, st); got != want || calls != 1 {
		t.Fatalf("verification reran a style callback or changed its result: calls=%d", calls)
	}
}

func TestDivStyleFallbackReusesEvaluatedTarget(t *testing.T) {
	calls := 0
	d := Div().ID("control").HoverStyle(func(s *Style) {
		calls++
		s.Width(88).Background(RGB(0x123456)) // width forces a full build fallback
	})
	tree := layout.NewTree()
	w := &windowRuntime{tree: tree, gen: 1, passSeq: 1,
		states: map[string]*elemState{"control": {hovered: true}}, slots: make(map[layoutKey]*nodeSlot)}
	b := &builder{w: w, tree: tree, th: LightTheme()}
	probe := &node{nodeBuild: &nodeBuild{id: "control", sourceDiv: d}}
	target, stateMask := b.divStyleWithMask(d, probe, w.states["control"])
	w.paintStyles = map[string]preparedPaintStyle{"control": {
		source: probe.nodeBuild, base: d.style, state: w.verifyStyleState(probe), theme: b.th,
		style: target, stateMask: stateMask,
	}}
	for range 2 { // the full build can have a second List relayout pass
		b.ids = map[string]*node{}
		b.f = &frame{byID: nodeIndex{base: b.ids}}
		n := b.buildDiv(d, nil, nil, "", textStyle{}, false)
		if len(b.errs) != 0 || n == nil || n.style != target || n.sourceDiv != d || calls != 1 {
			t.Fatalf("fallback reran callback or lost evaluated target: calls=%d, errors=%v", calls, b.errs)
		}
	}
}

func TestRepaintFallbackRejectsStaleInputs(t *testing.T) {
	for _, change := range []string{"source", "base", "theme", "state", "output", "localCallback"} {
		t.Run(change, func(t *testing.T) {
			calls := 0
			d := Div().ID("x").HoverStyle(func(s *Style) { calls++; s.Width(80) })
			n := &node{nodeBuild: &nodeBuild{id: "x", sourceDiv: d}}
			w := &windowRuntime{
				states:              map[string]*elemState{"x": {hovered: true}},
				paintStyles:         make(map[string]preparedPaintStyle),
				verifyPaintFallback: map[string][]verifyCall{"x": {{value: Style{}}}},
				verify:              newVerifyPass(),
			}
			b := &builder{w: w, th: LightTheme()}
			w.paintStyles["x"] = preparedPaintStyle{source: n.nodeBuild, base: d.style, state: w.verifyStyleState(n), theme: b.th}
			switch change {
			case "source":
				copy := *d
				d = &copy
			case "base":
				d.Background(White)
			case "theme":
				b.th = DarkTheme()
			case "state":
				w.focus = "x"
			case "output":
				b.viewBuilds = []*viewBuildCache{{output: 1}}
			case "localCallback":
				b.localCallbackGen = 1
				b.localOutputFlags = outputFresh
			}
			got := b.divStyle(d, n, w.states["x"])
			if calls != 1 || got.width != px(80) || len(w.paintStyles) != 0 || len(w.verifyPaintFallback) != 0 || len(w.verify.calls["state style:x"]) != 1 {
				t.Fatalf("stale %s reused a target or its verification tape: calls=%d width=%v", change, calls, got.width)
			}
		})
	}
	t.Run("unrelatedViewOutput", func(t *testing.T) {
		calls := 0
		d := Div().ID("x").HoverStyle(func(s *Style) { calls++; s.Width(80) })
		ownerView := newView(func(*Cx) Element { return nil })
		sibView := newView(func(*Cx) Element { return nil })
		ownerEntry := &viewEntry{view: ownerView, output: 1}
		sibEntry := &viewEntry{view: sibView, output: 5}
		n := &node{nodeBuild: &nodeBuild{id: "x", owner: ownerView, sourceDiv: d}}
		w := &windowRuntime{
			views:               map[View]*viewEntry{ownerView: ownerEntry, sibView: sibEntry},
			states:              map[string]*elemState{"x": {hovered: true}},
			paintStyles:         make(map[string]preparedPaintStyle),
			verifyPaintFallback: map[string][]verifyCall{"x": {{value: Style{}}}},
			verify:              newVerifyPass(),
		}
		b := &builder{w: w, th: LightTheme(), viewBuilds: []*viewBuildCache{{output: 1}}}
		w.paintStyles["x"] = preparedPaintStyle{
			source: n.nodeBuild, outputs: 1, base: d.style, state: w.verifyStyleState(n), theme: b.th,
			style: Style{width: px(80)},
		}
		got := b.divStyle(d, n, w.states["x"])
		if calls != 0 || got.width != px(80) || len(w.paintStyles) != 1 || len(w.verify.calls["state style:x"]) != 1 {
			t.Fatalf("unrelated view advance invalidated reusable paint style: calls=%d width=%v", calls, got.width)
		}
	})
}

func TestRepaintFallbackSizeChangeReplacesDeclaration(t *testing.T) {
	for _, kind := range []string{"div", "text"} {
		t.Run(kind, func(t *testing.T) {
			eachVerifyMode(t, func(t *testing.T, verify bool) {
				before, after := RGB(0x112233), RGB(0x445566)
				bg := before
				var calls []Color
				root := newView(func(*Cx) Element {
					color := bg
					hover := func(s *Style) {
						calls = append(calls, color)
						s.Width(80)
					}
					var target Element
					if kind == "text" {
						target = Text("x").ID("target").Width(40).Height(24).Background(color).HoverStyle(hover)
					} else {
						target = Div().ID("target").Width(40).Height(24).Background(color).HoverStyle(hover)
					}
					return Div().Column().AlignItems(Start).Child(
						Div().ID("watch").OnSizeChange(func(_ *Cx, size Size) {
							if size.Width == 80 {
								bg = after
							}
						}).Child(target))
				})
				h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 60, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				must(t, h.Hover("watch/target"))
				assertStateRepaint(t, h, false)
				h.do(func() {
					f := h.w.presented
					n := f.byID.get("watch/target")
					if n.bounds.Width != 80 || f.effectiveStyle(n).bg != after || !slices.Equal(calls, []Color{before, after}) {
						t.Errorf("width=%v bg=%v calls=%v, want width 80, new background and one callback per declaration", n.bounds.Width, f.effectiveStyle(n).bg, calls)
					}
				})
			})
		})
	}
}

func TestPaintStateDoesNotStartInactiveIndicators(t *testing.T) {
	for _, offscreen := range []bool{false, true} {
		name := "headless static"
		if offscreen {
			name = "offscreen with clock"
		}
		t.Run(name, func(t *testing.T) {
			root := newView(func(cx *Cx) Element {
				spinner := Spinner().ID("spinner")
				if offscreen {
					spinner.Absolute().Top(500)
				}
				return Div().ID("root").Column().OverflowHidden().Child(
					Button("button", "Hover").Transition(0), spinner)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: offscreen, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			if h.Animating() {
				t.Fatal("fixture's indicator already drives frames")
			}
			if err := h.Hover("root/button"); err != nil {
				t.Fatal(err)
			}
			noErrors(t, h)
			// Paint culls the clipped spinner: it is not recorded either.
			nodes := 1
			if offscreen {
				nodes = 0
			}
			h.do(func() {
				f := h.w.presented
				if !f.repainted || f.animating || f.repaintable || f.indicatorAnimating || len(f.indNodes) != nodes {
					t.Errorf("paint-state frame started a static or clipped indicator: repaint=%v animating=%v indicator=%v nodes=%d",
						f.repainted, f.animating, f.indicatorAnimating, len(f.indNodes))
				}
			})
		})
	}
}

func TestPaintStateColorTransitionAlongsideIndicator(t *testing.T) {
	for _, tt := range motionModes {
		t.Run(tt.name, func(t *testing.T) {
			testPaintStateColorTransitionAlongsideIndicator(t, tt.mode)
		})
	}
}

func testPaintStateColorTransitionAlongsideIndicator(t *testing.T, mode platform.MotionMode) {
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Button("button", "Hover"), Spinner())
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, mode)
	noErrors(t, h)
	renders := h.Renders()
	var layouts int
	h.do(func() { layouts = h.w.layouts })
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	h.Advance(60 * time.Millisecond)
	noErrors(t, h)
	if mode == platform.MotionInstant {
		h.do(func() {
			f := h.w.presented
			if !f.repainted || !f.animating || !f.indicatorAnimating || len(f.colorTargets) != 0 {
				t.Error("instant color change did not leave the indicator animating alone")
			}
		})
		return
	}
	h.do(func() {
		f := h.w.presented
		if !f.repainted || !f.animating || !f.indicatorAnimating || f.repaintable || len(f.colorTargets) == 0 {
			t.Error("mixed indicator and color transition did not use a repaint frame")
		}
	})
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		if !f.repainted || !f.animating || !f.indicatorAnimating || !f.repaintable || len(f.colorTargets) != 0 {
			t.Error("completed color transition did not return to indicator-only animation")
		}
	})
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		if h.w.renders != renders || h.w.layouts != layouts {
			t.Error("mixed animation rebuilt or laid out the window")
		}
	})
}

// A visible Canvas rules out the color repaint frame (D222), so an indicator
// must not repaint the frame while a color transition out of view still
// moves: the repaint would keep its inherited text color (D1463).
func TestIndicatorRepaintWaitsForOffscreenColorTransition(t *testing.T) {
	light := false
	var root View
	root = newView(func(cx *Cx) Element {
		c := RGB(0x101010)
		if light {
			c = RGB(0xf0f0f0)
		}
		return Div().ID("root").Column().OverflowHidden().Child(
			Spinner(),
			Canvas(func(p *Painter) { p.FillRect(0, 0, 4, 4, RGB(0)) }).Size(8),
			Div().ID("far").Absolute().Top(500).TextColor(c).Transition(100*time.Millisecond).Child(Text("far")),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() { light = true })
	noErrors(t, h)
	var last Color
	for range 3 {
		h.Advance(30 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			f := h.w.presented
			c := f.effectiveTextColor(f.byID.get("root/far").children[0])
			if f.repainted || f.repaintable || c == last {
				t.Errorf("offscreen color transition: repainted %v repaintable %v color %v", f.repainted, f.repaintable, c)
			}
			last = c
		})
	}
	h.Advance(100 * time.Millisecond)
	h.Advance(30 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		if f := h.w.presented; !f.repainted || len(f.colorTargets) != 0 {
			t.Errorf("settled color transition: repainted %v targets %d", f.repainted, len(f.colorTargets))
		}
	})
}

// Hidden subtrees skip style transitions (display: none semantics) so they do
// not leave fading nodes in colorTargets or emit stale transitions when shown.
func TestHiddenStyleTransitionDoesNotBlockRepaint(t *testing.T) {
	hidden, disabled := false, false
	var root View
	root = newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Gap(8).Child(
			Button("hover", "Hover"),
			Div().ID("box").Hidden(hidden).Child(
				Button("a", "A").Disabled(disabled),
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	update(h, root, func() {
		hidden = true
		disabled = true
	})
	noErrors(t, h)
	var err error
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/box/a")
		if n == nil || !n.hidden || n.fading || len(f.colorTargets) != 0 {
			err = fmt.Errorf("after hiding: node=%v fading=%v colorTargets=%d", n, n != nil && n.fading, len(f.colorTargets))
		}
	})
	if err != nil {
		t.Error(err)
		err = nil
	}

	h.Advance(200 * time.Millisecond)
	must(t, h.Hover("root/hover"))
	noErrors(t, h)
	h.do(func() {
		if !h.w.presented.repainted {
			err = fmt.Errorf("hover while box is hidden did not take repaint path")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Advance(200 * time.Millisecond)
	noErrors(t, h)

	update(h, root, func() { hidden = false })
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/box/a")
		if n == nil || n.hidden || n.fading || len(f.colorTargets) != 0 {
			err = fmt.Errorf("after re-showing: node=%v hidden=%v fading=%v colorTargets=%d",
				n, n != nil && n.hidden, n != nil && n.fading, len(f.colorTargets))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestResolveDivStyleMinMaxCrossUnit(t *testing.T) {
	defaults := &Style{}
	defaults.MinWidth(100).MinHeight(80)

	// Default px minWidth/minHeight must NOT be clamped against percentage maxWidth/maxHeight.
	dPct := &DivElement{defaults: defaults}
	dPct.style.maxW = percent(50)
	dPct.style.maxH = percent(40)
	dPct.style.set[0] = sMaxW | sMaxH
	gotPct := resolveDivStyle(dPct, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if gotPct.minW != px(100) || gotPct.minH != px(80) {
		t.Errorf("percent max clamped px min: minW=%+v minH=%+v, want 100px / 80px", gotPct.minW, gotPct.minH)
	}

	// Default px minWidth/minHeight must NOT be clamped against lenAuto maxWidth/maxHeight.
	dAuto := &DivElement{defaults: defaults}
	dAuto.style.maxW = length{kind: lenAuto, v: 0}
	dAuto.style.maxH = length{kind: lenAuto, v: 0}
	dAuto.style.set[0] = sMaxW | sMaxH
	gotAuto := resolveDivStyle(dAuto, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if gotAuto.minW != px(100) || gotAuto.minH != px(80) {
		t.Errorf("auto max clamped px min: minW=%+v minH=%+v, want 100px / 80px", gotAuto.minW, gotAuto.minH)
	}

	// Default percent min must NOT be clamped against smaller numeric px max.
	defPct := &Style{minW: percent(80), minH: percent(70)}
	defPct.set[0] = sMinW | sMinH
	dPx := &DivElement{defaults: defPct}
	dPx.style.MaxWidth(40).MaxHeight(30)
	gotMixed := resolveDivStyle(dPx, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if gotMixed.minW != percent(80) || gotMixed.minH != percent(70) {
		t.Errorf("px max clamped percent min: minW=%+v minH=%+v, want 80%% / 70%%", gotMixed.minW, gotMixed.minH)
	}

	// Both lenPx: default min is clamped down to max.
	dBothPx := &DivElement{defaults: defaults}
	dBothPx.style.MaxWidth(60).MaxHeight(50)
	gotBothPx := resolveDivStyle(dBothPx, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if gotBothPx.minW != px(60) || gotBothPx.minH != px(50) {
		t.Errorf("both lenPx: minW=%+v minH=%+v, want 60px / 50px", gotBothPx.minW, gotBothPx.minH)
	}
}
