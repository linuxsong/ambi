package ui

import (
	"reflect"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestPartStyleLayoutAndZeroAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		if got := unsafe.Sizeof(PartStyle{}); got != 64 {
			t.Fatalf("PartStyle size = %d, want 64", got)
		}
		if got := unsafe.Sizeof(ButtonElement{}); got > 632 {
			t.Fatalf("ButtonElement size = %d, want <= 632", got)
		}
	}

	tabs := Tabs("tabs", "a").Tab("a", "One")
	tabs.TabStyle(PartStyle{})
	tabs.TabCloseStyle(PartStyle{})
	if tabs.parts != nil {
		t.Fatal("zero PartStyle allocated TabsElement.parts")
	}
	tabs.TabStyle(PartStyle{Base: func(s *Style) { s.PaddingX(8) }})
	if tabs.parts == nil {
		t.Fatal("non-zero TabStyle did not allocate TabsElement.parts")
	}
	tabs.TabStyle(PartStyle{})
	if !tabs.parts.tab.isZero() {
		t.Fatal("zero PartStyle did not clear previous tab style")
	}

	// TabStyle/TabCloseStyle pre-build state slices once so repeated lowerings share backing arrays.
	hoverFn := func(s *Style) { s.Background(green) }
	tabs.TabStyle(PartStyle{Hover: hoverFn}).TabCloseStyle(PartStyle{Hover: hoverFn}).OnClose(func(*Cx, string) {})
	if len(tabs.parts.tabStates.hover) != 1 || len(tabs.parts.closeStates.hover) != 1 {
		t.Fatal("TabStyle/TabCloseStyle did not pre-populate state slices")
	}
	b := &builder{th: LightTheme()}
	tabs.Tab("b", "Two")
	d1, _ := tabs.lowerTabs(b, "", false)
	d2, _ := tabs.lowerTabs(b, "", false)
	tab1 := d1.children[1].(*DivElement)
	tab2 := d2.children[1].(*DivElement)
	if &tab1.st.hover[0] != &tab2.st.hover[0] {
		t.Fatal("repeated lowerTabs calls did not reuse pre-built tab hover slice")
	}
	close1 := tab1.children[len(tab1.children)-1].(*DivElement)
	close2 := tab2.children[len(tab2.children)-1].(*DivElement)
	if &close1.st.hover[0] != &close2.st.hover[0] {
		t.Fatal("repeated lowerTabs calls did not reuse pre-built close hover slice")
	}

	// appendStateSlice clamps capacity when adopting a shared slice into empty dst.
	src := make([]func(*Style), 1, 4)
	src[0] = hoverFn
	out := appendStateSlice(nil, src)
	if cap(out) != len(src) {
		t.Fatalf("appendStateSlice cap = %d, want %d", cap(out), len(src))
	}
	out = append(out, func(s *Style) { s.Background(red) })
	if len(out) != 2 || src[:2][1] != nil {
		t.Fatal("appending to slice returned by appendStateSlice mutated shared backing array")
	}
}

func TestApplyPartStyleOrderAndStates(t *testing.T) {
	var order []string
	ps := PartStyle{
		Base: func(s *Style) {
			order = append(order, "base")
			s.PaddingX(10).Background(red)
		},
		Checked: func(s *Style) {
			order = append(order, "checked")
			s.Background(green)
		},
		Selected: func(s *Style) {
			order = append(order, "selected")
			s.Background(blue)
		},
		Highlighted: func(s *Style) {
			order = append(order, "highlighted")
			s.Background(White)
		},
		Hover:    func(s *Style) { s.Background(RGB(0x111111)) },
		Active:   func(s *Style) { s.Background(RGB(0x222222)) },
		Focus:    func(s *Style) { s.Border(1, blue) },
		Disabled: func(s *Style) { s.Opacity(0.4) },
	}

	el := Div().PaddingLeft(2)
	applyPartStyle(nil, "part", el, ps, partChecked|partSelected|partHighlighted)
	wantOrder := []string{"base", "checked", "selected", "highlighted"}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("callback order = %v, want %v", order, wantOrder)
	}
	if el.style.bg != White || el.style.padding[3] != 10 {
		t.Fatalf("merged style = bg:%v padLeft:%g, want White/10", el.style.bg, el.style.padding[3])
	}
	if len(el.st.hover) != 1 || len(el.st.active) != 1 || len(el.st.focus) != 1 || len(el.st.disabled) != 1 {
		t.Fatalf("interaction slices = hover:%d active:%d focus:%d disabled:%d",
			len(el.st.hover), len(el.st.active), len(el.st.focus), len(el.st.disabled))
	}

	skipped := Div()
	applyPartStyle(nil, "part-skip", skipped, ps, partSkipHover|partSkipDisabled)
	if len(skipped.st.hover) != 0 || len(skipped.st.disabled) != 0 ||
		len(skipped.st.active) != 1 || len(skipped.st.focus) != 1 {
		t.Fatalf("skip flags unexpected slices: %+v", skipped.st)
	}

	untouched := Div()
	applyPartStyle(nil, "zero", untouched, PartStyle{}, partChecked|partSelected|partHighlighted)
	if untouched.style.set != ([2]uint64{}) || !noStateStyles(&untouched.st) {
		t.Fatal("zero PartStyle mutated element")
	}

	// Verify applyPartStyle evaluates build-time callbacks via verifyPureValue when a window exists.
	v := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 60, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		p := newVerifyPass()
		prev := h.w.verify
		h.w.verify = p
		defer func() { h.w.verify = prev }()
		order = nil
		d := Div()
		applyPartStyle(h.w, "verify-part", d, ps, partChecked|partSelected)
		if !slices.Equal(order, []string{"base", "checked", "selected"}) {
			t.Fatalf("verified order = %v", order)
		}
		for _, key := range []string{"verify-part", "verify-part checked", "verify-part selected"} {
			if _, ok := p.calls[key]; !ok {
				t.Errorf("missing verifyPureValue record for %q", key)
			}
		}
	})
}

type partStyleWatchElement struct {
	base
	ps    PartStyle
	flags partStyleFlags
}

func (*partStyleWatchElement) isElement() {}

func (p *partStyleWatchElement) lower(*Theme) *DivElement {
	d := &DivElement{base: p.base, focusable: true, onClick: func(*Cx) {}}
	def := &Style{}
	def.Width(80).Height(32).Background(RGB(0xeeeeee)).Border(2, RGB(0xcccccc)).Cursor(CursorDefault)
	d.defaults = def
	applyPartStyle(nil, "watch", d, p.ps, p.flags)
	return d
}

func TestPartStyleZeroRebuildWatchableDiv(t *testing.T) {
	ps := PartStyle{
		Base:   func(s *Style) { s.Radius(4) },
		Hover:  func(s *Style) { s.Background(green).Cursor(CursorPointer) },
		Active: func(s *Style) { s.Background(blue) },
		Focus:  func(s *Style) { s.BorderColor(red) },
	}
	for _, notify := range []bool{false, true} {
		name := "default"
		if notify {
			name = "verifyNotify"
		}
		t.Run(name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				el := &partStyleWatchElement{ps: ps}
				el.id = "item"
				return Div().ID("root").Child(el)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true, verifyNotify: notify})
			defer h.Close()
			noErrors(t, h)

			item := presentedNode(h, "root/item")
			if item == nil || item.styleReads == 0 {
				t.Fatalf("expected style-read watch on item, got styleReads=%d", item.styleReads)
			}
			renders := h.Renders()
			must(t, h.Hover("root/item"))
			if h.Renders() != renders || len(quads(h, green)) == 0 {
				t.Fatalf("hover rebuilt view or missed color: renders %d->%d, green=%d", renders, h.Renders(), len(quads(h, green)))
			}
			pt := presentedNode(h, "root/item").bounds.Center()
			h.PressAt(pt.X, pt.Y)
			if h.Renders() != renders || len(quads(h, blue)) == 0 {
				t.Fatalf("press rebuilt view or missed color: renders %d->%d, blue=%d", renders, h.Renders(), len(quads(h, blue)))
			}
			h.ReleaseAt(pt.X, pt.Y)
			renders = h.Renders()
			h.Focus("root/item")
			if h.Renders() != renders || presentedNode(h, "root/item") == nil {
				t.Fatalf("focus rebuilt view: renders %d->%d", renders, h.Renders())
			}
			noErrors(t, h)
		})
	}
}

func TestTabsPartStyleZeroRebuildAndCloseStyle(t *testing.T) {
	tabPS := PartStyle{
		Base:     func(s *Style) { s.Background(RGB(0xf0f0f0)).Radius(6).PaddingX(10) },
		Selected: func(s *Style) { s.Background(RGB(0xffffff)).TextColor(blue) },
		Hover:    func(s *Style) { s.Background(green).Cursor(CursorPointer) },
		Active:   func(s *Style) { s.Background(red) },
		Disabled: func(s *Style) { s.Opacity(0.35) },
	}
	closePS := PartStyle{
		Base:     func(s *Style) { s.Size(22).Radius(11).Background(RGB(0xdddddd)) },
		Hover:    func(s *Style) { s.Background(RGB(0x336699)) },
		Active:   func(s *Style) { s.Background(RGB(0x112233)) },
		Disabled: func(s *Style) { s.Opacity(0.25) },
	}

	for _, notify := range []bool{false, true} {
		name := "default"
		if notify {
			name = "verifyNotify"
		}
		t.Run(name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Div().Column().Child(
					Tabs("tabs", "a").
						Tab("a", "Active").
						Tab("b", "Other").
						Add(Tab("c", "Disabled").Disabled(true)).
						OnSelect(func(*Cx, string) {}).
						OnClose(func(*Cx, string) {}).
						TabStyle(tabPS).
						TabCloseStyle(closePS),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 120, verifyIncremental: true, verifyNotify: notify})
			defer h.Close()
			noErrors(t, h)

			closeB := presentedNode(h, "tabs/b/close")
			closeC := presentedNode(h, "tabs/c/close")
			if closeB.bounds.Width != 22 || closeB.bounds.Height != 22 || closeB.style.radii != scene.UniformRadii(11) {
				t.Fatalf("TabCloseStyle.Base did not override defaults: bounds=%v radii=%v", closeB.bounds, closeB.style.radii)
			}
			if closeC.style.opacity != 0.25 {
				t.Fatalf("TabCloseStyle.Disabled opacity = %g, want 0.25", closeC.style.opacity)
			}

			renders := h.Renders()
			must(t, h.Hover("tabs/b"))
			_, _, repainted := frameWork(h)
			if h.Renders() != renders || !repainted || len(quads(h, green)) == 0 {
				t.Fatalf("tab hover: renders %d->%d repainted=%v green=%d", renders, h.Renders(), repainted, len(quads(h, green)))
			}

			ptTab := presentedNode(h, "tabs/b").bounds.Center()
			h.Focus("tabs")
			must(t, h.Hover("tabs/b"))
			renders = h.Renders()
			h.PressAt(ptTab.X, ptTab.Y)
			_, layouts, repainted := frameWork(h)
			if h.Renders() != renders || !repainted || len(quads(h, red)) == 0 {
				t.Fatalf("tab active press: renders %d->%d layouts=%d repainted=%v red=%d", renders, h.Renders(), layouts, repainted, len(quads(h, red)))
			}
			h.ReleaseAt(ptTab.X, ptTab.Y)
			renders = h.Renders()

			must(t, h.Hover("tabs/b/close"))
			_, layouts, repainted = frameWork(h)
			if h.Renders() != renders || !repainted || len(quads(h, RGB(0x336699))) == 0 {
				t.Fatalf("close hover: renders %d->%d layouts=%d repainted=%v quads=%d", renders, h.Renders(), layouts, repainted, len(quads(h, RGB(0x336699))))
			}

			ptClose := presentedNode(h, "tabs/b/close").bounds.Center()
			h.PressAt(ptClose.X, ptClose.Y)
			_, layouts, repainted = frameWork(h)
			if h.Renders() != renders || !repainted || len(quads(h, RGB(0x112233))) == 0 {
				t.Fatalf("close active press: renders %d->%d layouts=%d repainted=%v quads=%d", renders, h.Renders(), layouts, repainted, len(quads(h, RGB(0x112233))))
			}
			h.ReleaseAt(ptClose.X, ptClose.Y)
			noErrors(t, h)
		})
	}
}

func TestTabsPartStyleSemanticEquivalence(t *testing.T) {
	build := func(styled bool) (*Headless, *agent.Client) {
		v := newView(func(*Cx) Element {
			bar := Tabs("tabs", "b").
				Add(
					Tab("a", "Overview").Icon(IconFile).Tooltip("Summary view"),
					Tab("b", "Logs").Content(Row(Text("Logs"), Text("4"))),
					Tab("c", "Locked").Disabled(true).Closable(false),
				).
				OnSelect(func(*Cx, string) {}).
				OnClose(func(*Cx, string) {})
			if styled {
				bar.IndicatorHidden(true).
					MiddleClickClose(false).
					TabStyle(PartStyle{
						Base:     func(s *Style) { s.Background(RGB(0x101820)).Radius(8).PaddingX(16).TextColor(White) },
						Selected: func(s *Style) { s.Background(RGB(0x284b63)).FontSize(15).Border(1, blue) },
						Hover:    func(s *Style) { s.Background(RGB(0x1f3647)) },
						Active:   func(s *Style) { s.Background(RGB(0x0b1218)) },
						Disabled: func(s *Style) { s.Opacity(0.3).Background(Black) },
					}).
					TabCloseStyle(PartStyle{
						Base:   func(s *Style) { s.Size(20).Radius(10).Background(RGB(0x334455)) },
						Hover:  func(s *Style) { s.Background(red) },
						Active: func(s *Style) { s.Background(Black) },
					})
			}
			return Div().ID("root").Column().Child(bar)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 120, verifyIncremental: true})
		c, _ := agentHello(t, h, agent.CapMutate)
		return h, c
	}

	hDef, cDef := build(false)
	defer hDef.Close()
	defer cDef.Close()
	hSty, cSty := build(true)
	defer hSty.Close()
	defer cSty.Close()

	obsDef, err := cDef.Observe(agent.ObserveParams{})
	must(t, err)
	obsSty, err := cSty.Observe(agent.ObserveParams{})
	must(t, err)

	stripBounds := func(n *agent.Node) *agent.Node {
		var walk func(*agent.Node)
		walk = func(cur *agent.Node) {
			if cur == nil {
				return
			}
			cur.Bounds = [4]float32{}
			for i := range cur.Children {
				walk(cur.Children[i])
			}
		}
		walk(n)
		return n
	}
	if !reflect.DeepEqual(stripBounds(obsDef.Tree), stripBounds(obsSty.Tree)) {
		t.Fatalf("Agent semantic trees differ:\ndefault: %+v\nstyled:  %+v", obsDef.Tree, obsSty.Tree)
	}

	var compareSem func(a, b *SemNode)
	compareSem = func(a, b *SemNode) {
		t.Helper()
		if a.ID != b.ID || a.Role != b.Role || a.Label != b.Label || a.Description != b.Description ||
			a.Selected != b.Selected || a.Disabled != b.Disabled || len(a.Children) != len(b.Children) {
			t.Fatalf("SemNode mismatch: default=%+v styled=%+v", a, b)
		}
		axA, axB := axNode(a, nil), axNode(b, nil)
		if axA.Role != axB.Role || axA.Label != axB.Label || axA.Selected != axB.Selected || axA.Disabled != axB.Disabled {
			t.Fatalf("AXNode mismatch for %s: default=%+v styled=%+v", a.ID, axA, axB)
		}
		for i := range a.Children {
			compareSem(a.Children[i], b.Children[i])
		}
	}
	compareSem(hDef.Tree(), hSty.Tree())
	noErrors(t, hDef)
	noErrors(t, hSty)
}

func TestTabsMiddleClickCloseAndCardTarget(t *testing.T) {
	middleEnabled := true
	selected := "overview"
	keys := []string{"overview", "logs", "metrics"}
	var closed, menuOpened []string

	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).
			Width(560).
			Height(40).
			MiddleClickClose(middleEnabled).
			IndicatorPosition(TabIndicatorTop).
			IndicatorColor(blue).
			IndicatorThickness(3).
			IndicatorRadius(1.5).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnClose(func(_ *Cx, key string) {
				closed = append(closed, key)
				idx := slices.Index(keys, key)
				if idx < 0 {
					return
				}
				keys = slices.Delete(keys, idx, idx+1)
				if selected == key && len(keys) > 0 {
					selected = keys[min(idx, len(keys)-1)]
				}
			}).
			TabContextMenu(func(_ *Cx, key string) []MenuItem {
				return []MenuItem{{ID: "pin", Title: "Pin", OnSelect: func(*Cx) { menuOpened = append(menuOpened, key) }}}
			}).
			TabStyle(PartStyle{
				Base: func(s *Style) {
					s.PaddingX(10).RadiusTopLeft(6).RadiusTopRight(6).Background(RGB(0xf2f4f7))
				},
				Selected: func(s *Style) {
					s.Background(White).TextColor(blue)
				},
				Hover:  func(s *Style) { s.Background(RGB(0xe6ebf2)) },
				Active: func(s *Style) { s.Background(RGB(0xd8e0ea)) },
			}).
			TabCloseStyle(PartStyle{
				Base:  func(s *Style) { s.Size(16).Radius(8) },
				Hover: func(s *Style) { s.Background(RGB(0xdce3ec)) },
			})
		for _, k := range keys {
			bar.Add(Tab(k, k).Icon(IconFile).Content(
				Row(Text(k), Text("badge").FontSize(10).PaddingX(4).Radius(4).Background(RGB(0xe0ecff))).Gap(6),
			))
		}
		return Div().ID("root").Column().Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1. Default MiddleClickClose(true) allows middle-click close.
	must(t, h.MiddleClick("root/tabs/metrics"))
	if !slices.Equal(closed, []string{"metrics"}) || !slices.Equal(keys, []string{"overview", "logs"}) {
		t.Fatalf("default middle-click close failed: closed=%v keys=%v", closed, keys)
	}

	// 2. Revoking MiddleClickClose mid-press cancels the armed middle press across frames.
	update(h, v, func() { keys = append(keys, "metrics") })
	pt := presentedNode(h, "root/tabs/metrics").bounds.Center()
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: pt.X, Y: pt.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
	})
	update(h, v, func() { middleEnabled = false })
	h.do(func() {
		if h.w.interact.middlePress != "" {
			t.Fatalf("middlePress not cleared after MiddleClickClose(false): %q", h.w.interact.middlePress)
		}
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: pt.X, Y: pt.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
	})
	if len(closed) != 1 {
		t.Fatalf("revoked middle-press closed tab: %v", closed)
	}

	// 3. With MiddleClickClose(false): middle-click is ignored, while selection, arrows, context menu, X button, and Delete work.
	must(t, h.MiddleClick("root/tabs/logs"))
	if len(closed) != 1 {
		t.Fatalf("middle-click closed tab when disabled: %v", closed)
	}

	must(t, h.Click("root/tabs/logs"))
	if selected != "logs" {
		t.Fatalf("click select got %q, want logs", selected)
	}

	h.Focus("root/tabs")
	must(t, h.Press("right"))
	if selected != "metrics" {
		t.Fatalf("arrow right got %q, want metrics", selected)
	}
	must(t, h.Press("left"))
	if selected != "logs" {
		t.Fatalf("arrow left got %q, want logs", selected)
	}

	must(t, h.RightClick("root/tabs/logs"))
	must(t, h.Click("root/tabs/logs/menu/pin"))
	if !slices.Equal(menuOpened, []string{"logs"}) {
		t.Fatalf("tab context menu opened = %v, want [logs]", menuOpened)
	}

	must(t, h.Click("root/tabs/metrics/close"))
	if !slices.Equal(closed, []string{"metrics", "metrics"}) || !slices.Equal(keys, []string{"overview", "logs"}) {
		t.Fatalf("close button with MiddleClickClose(false) failed: closed=%v keys=%v", closed, keys)
	}

	h.Focus("root/tabs")
	must(t, h.Press("delete"))
	if !slices.Equal(closed, []string{"metrics", "metrics", "logs"}) || !slices.Equal(keys, []string{"overview"}) || selected != "overview" {
		t.Fatalf("Delete close with MiddleClickClose(false) failed: closed=%v keys=%v selected=%q", closed, keys, selected)
	}
	noErrors(t, h)
}
