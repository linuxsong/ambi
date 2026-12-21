package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestTabsHeight(t *testing.T) {
	for _, tc := range []struct {
		name            string
		height, minimum float32
		content, want   float32
		closable        bool
	}{
		{name: "default", want: 32},
		{name: "tall content", content: 48, want: 48},
		{name: "fixed tall", height: 44, want: 44},
		{name: "fixed compact", height: 20, content: 48, want: 20, closable: true},
		{name: "minimum", minimum: 40, want: 40},
		{name: "grow past minimum", minimum: 40, content: 48, want: 48},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				bar := Tabs("tabs", "a").Tab("a", "Title")
				tab := Tab("b", "Other")
				if tc.content != 0 {
					tab.Content(Div().Width(20).Height(tc.content).Background(red))
				}
				bar.Add(tab)
				if tc.height != 0 {
					bar.Height(tc.height)
				}
				if tc.minimum != 0 {
					bar.MinHeight(tc.minimum)
				}
				if tc.closable {
					bar.OnClose(func(*Cx, string) {})
				}
				return Div().Column().Child(bar)
			})
			h := headless(t, v)
			for _, id := range []string{"tabs", "tabs/a", "tabs/b"} {
				if got := presentedNode(h, id).bounds.Height; got != tc.want {
					t.Errorf("%s height = %g, want %g", id, got, tc.want)
				}
			}
			a := presentedNode(h, "tabs/a")
			if a.children[0].kind != kindText || a.children[0].text != "Title" {
				t.Fatal("plain title is no longer a direct text child")
			}
			if tc.closable {
				close := presentedNode(h, "tabs/b/close")
				if close.bounds.Height != 18 || close.bounds.Intersect(presentedNode(h, "tabs/b").bounds) != close.bounds {
					t.Fatalf("compact close button = %v", close.bounds)
				}
			}
			noErrors(t, h)
		})
	}
}

func TestTabsCloseInGridViewCell(t *testing.T) {
	for _, tc := range []struct {
		name              string
		unmount, neighbor bool
		want              string
	}{
		{"empty", false, true, "grid/cell/next"},
		{"removed", true, true, "grid/cell/next"},
		{"empty alone", false, false, "grid"},
		{"removed alone", true, false, "grid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := []string{"a", "b"}
			v := newView(func(*Cx) Element {
				grid := GridView("grid", gridTestModel([]string{"cell"}), func(*Cx, string, int) Element {
					col := Div().Column()
					if len(keys) != 0 || !tc.unmount {
						var selected string
						if len(keys) > 0 {
							selected = keys[0]
						}
						bar := Tabs("tabs", selected).OnClose(func(_ *Cx, key string) {
							keys = slices.DeleteFunc(keys, func(k string) bool { return k == key })
						})
						for _, k := range keys {
							bar.Tab(k, k)
						}
						col.Child(bar)
					}
					if tc.neighbor {
						col.Child(Button("next", "Next"))
					}
					return col
				}).CellSize(200, 100).Width(200).Height(100)
				return Div().Column().Child(grid, Button("outside", "Outside"))
			})
			h := headless(t, v)
			h.Focus("grid")
			must(t, h.Press("f2"))
			must(t, h.Press("delete"))
			if !slices.Equal(keys, []string{"b"}) || h.Focused() != "grid/cell/tabs" {
				t.Fatalf("first close: keys %v, focus %q", keys, h.Focused())
			}
			must(t, h.Press("delete"))
			if len(keys) != 0 || h.Focused() != tc.want {
				t.Fatalf("last close: keys %v, focus %q, want %q", keys, h.Focused(), tc.want)
			}
			noErrors(t, h)
		})
	}
}

func TestTabContent(t *testing.T) {
	selected := "first"
	var input Element
	var closed []string
	v := newView(func(*Cx) Element {
		first := Tab("first", "First title").Icon(IconFile).
			Content(Row(Text("Custom text").ID("caption"), Div().ID("marker").Absolute().Top(0).Size(4).Background(red)).AlignSelf(Stretch))
		second := Tab("second", "Second title").Content(Text("Unselected").ID("caption"))
		if selected == "second" {
			second = Tab("second", "Second title").Content(Text("Now selected").ID("caption"))
		}
		if input != nil {
			first.Content(Div().Child(input))
		}
		return Div().Column().Child(Tabs("tabs", selected).Add(first).Tab("plain", "Plain").Add(second).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnClose(func(_ *Cx, key string) { closed = append(closed, key) }).
			TabStyle(PartStyle{
				Selected: func(s *Style) { s.TextColor(blue).FontSize(17) },
			}))
	})
	h := headless(t, v)
	bar := h.Find("tabs")
	var ids []string
	for _, tab := range bar.Children {
		ids = append(ids, tab.ID)
	}
	if !slices.Equal(ids, []string{"tabs/first", "tabs/plain", "tabs/second"}) {
		t.Fatalf("tab order = %v", ids)
	}
	first := h.Find("tabs/first")
	if first.Role != "tab" || first.Label != "First title" || !first.Selected || len(first.Children) != 1 ||
		first.Children[0].Role != "button" || first.Children[0].Label != "Close First title" {
		t.Fatalf("first tab semantics = %+v, children = %+v", first, first.Children)
	}
	node := presentedNode(h, "tabs/first")
	text := presentedNode(h, "tabs/first/caption")
	marker := presentedNode(h, "tabs/first/marker")
	if node.children[0].builtInIcon() != IconFile || !node.children[1].presentational || node.children[2].id != "tabs/first/close" ||
		text.text != "Custom text" || text.ts.color != blue || text.ts.size != 17 || marker.bounds.Y != node.bounds.Y {
		t.Fatalf("content layout: tab=%v, caption=%v (%q, %+v), marker=%v", node.bounds, text.bounds, text.text, text.ts, marker.bounds)
	}
	p := presentedNode(h, "tabs/second/caption").bounds.Center()
	h.ClickAt(p.X, p.Y)
	if got := presentedNode(h, "tabs/second/caption"); selected != "second" || !h.Find("tabs/second").Selected || got.text != "Now selected" || got.ts.color != blue {
		t.Fatalf("selection = %q, caption = %q", selected, got.text)
	}
	must(t, h.Click("tabs/first/close"))
	must(t, h.MiddleClick("tabs/second"))
	if !slices.Equal(closed, []string{"first", "second"}) {
		t.Fatalf("closed = %v", closed)
	}
	noErrors(t, h)

	before := presentedNode(h, "tabs")
	for _, tc := range []struct {
		id string
		el Element
	}{
		{"more", Button("more", "More")},
		{"wheel", Div().ID("wheel").OnWheel(func(*Cx, WheelEvent) bool { return true })},
		{"pointer", Div().ID("pointer").OnPointerMove(func(*Cx, PointerEvent) {})},
		{"keys", Div().ID("keys").OnKeyDown(func(*Cx, KeyEvent) bool { return true })},
	} {
		update(h, v, func() { input = tc.el })
		errs := h.Errors()
		want := fmt.Sprintf(`contains "tabs/first/%s", which takes input`, tc.id)
		if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), want) || presentedNode(h, "tabs") != before {
			t.Fatalf("invalid content did not preserve the frame: %v", errs)
		}
	}
}

func TestTabContentTruncation(t *testing.T) {
	long := strings.Repeat("Long title ", 20)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Tabs("tabs", "a").Add(Tab("a", "Title").Content(
			Row(Text(long).ID("caption").Truncate(), Div().ID("dot").Size(10).Shrink(0).Radius(5).Background(red)))))
	})
	h := headless(t, v)
	noErrors(t, h)
	tab := presentedNode(h, "tabs/a")
	dot := presentedNode(h, "tabs/a/dot")
	text := presentedNode(h, "tabs/a/caption")
	if tab.bounds.Width != 220 || text.bounds.Width != 186 || dot.bounds.Width != 10 || dot.bounds.Height != 10 ||
		dot.bounds.X+dot.bounds.Width != tab.bounds.X+tab.bounds.Width-12 {
		t.Fatalf("tab = %v, caption = %v, dot = %v", tab.bounds, text.bounds, dot.bounds)
	}
	line := text.para.Lines[0]
	for _, glyph := range line.Glyphs {
		if glyph.Cluster >= line.End {
			return
		}
	}
	t.Fatal("the truncated title has no ellipsis")
}

func TestTabContentMarker(t *testing.T) {
	stretch := false
	v := newView(func(*Cx) Element {
		content := Row(Text("Title"), Div().ID("marker").Absolute().Top(0).Size(4).Background(red))
		if stretch {
			content.AlignSelf(Stretch)
		}
		return Div().Column().Child(Tabs("tabs", "a").Add(Tab("a", "Title").Content(content)))
	})
	h := headless(t, v)
	check := func(want float32) {
		t.Helper()
		tab := presentedNode(h, "tabs/a")
		marker := presentedNode(h, "tabs/a/marker")
		if got := marker.bounds.Y - tab.bounds.Y; got != want {
			t.Fatalf("marker offset = %g, want %g (stretch = %v)", got, want, stretch)
		}
	}
	check(8)
	update(h, v, func() { stretch = true })
	check(0)
	noErrors(t, h)
}

func TestTabContentReplacement(t *testing.T) {
	var content Element = Text("Replacement").ID("replacement")
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Tabs("tabs", "a").Add(Tab("a", "Title").
			Content(Text("Original").ID("original")).Content(content)))
	})
	h := headless(t, v)
	if presentedNode(h, "tabs/a/original") != nil || presentedNode(h, "tabs/a/replacement") == nil {
		t.Fatal("the second Content call did not replace the first")
	}
	var typedNil *TextElement
	for _, cleared := range []Element{nil, typedNil} {
		update(h, v, func() { content = cleared })
		tab := presentedNode(h, "tabs/a")
		if len(tab.children) != 1 || tab.children[0].kind != kindText || tab.children[0].text != "Title" {
			t.Fatal("cleared content did not restore the direct title text")
		}
	}
	noErrors(t, h)
}

func TestTabDisabledClosableTooltip(t *testing.T) {
	selected, allDisabled, barDisabled, outerDisabled, closeHandler := "b", false, false, false, true
	var closed []string
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Disabled(barDisabled).OnSelect(func(_ *Cx, key string) { selected = key }).
			Add(Tab("a", "Disabled first").Disabled(true), Tab("b", "Pinned").Disabled(allDisabled).Closable(false).Tooltip("Pinned document"),
				Tab("c", "Closable").Disabled(allDisabled).Closable(true), Tab("d", "Disabled last").Disabled(true))
		if closeHandler {
			bar.OnClose(func(_ *Cx, key string) { closed = append(closed, key) })
		}
		return Div().Column().Disabled(outerDisabled).Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 150, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	must(t, h.Click("tabs/a"))
	must(t, h.Click("tabs/a/close"))
	must(t, h.MiddleClick("tabs/a"))
	must(t, h.MiddleClick("tabs/b"))
	if selected != "b" || len(closed) > 0 || h.Find("tabs/b/close") != nil || !h.Find("tabs/a/close").Disabled {
		t.Fatalf("disabled or pinned action: selected %q, closed %v", selected, closed)
	}
	client, rev := agentHello(t, h, agent.CapInteract)
	for _, id := range []string{"tabs/a", "tabs/a/close"} {
		if _, err := client.Act(agent.ActParams{Rev: rev, Target: id, Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("activate %s: %v", id, err)
		}
	}
	h.Focus("tabs")
	for _, step := range []struct{ key, want string }{
		{"right", "c"}, {"right", "b"}, {"left", "c"}, {"home", "b"}, {"end", "c"},
	} {
		must(t, h.Press(step.key))
		if selected != step.want {
			t.Fatalf("%s = %q, want %q", step.key, selected, step.want)
		}
	}
	update(h, v, func() { selected = "a" })
	if tab := h.Find("tabs/a"); !tab.Selected || !tab.Disabled {
		t.Fatalf("controlled selection of disabled tab = %+v", tab)
	}
	must(t, h.Press("right"))
	if selected != "b" {
		t.Fatalf("right from disabled selection = %q", selected)
	}
	update(h, v, func() { allDisabled = true })
	pressKeys(t, h, "end", "right", "left", "home")
	if selected != "b" {
		t.Fatalf("all disabled: selected = %q", selected)
	}
	update(h, v, func() { allDisabled = false })
	h.HoverAt(590, 100)
	must(t, h.Hover("tabs/b"))
	h.Advance(tooltipDelay)
	h.do(func() {
		if h.w.tooltip != "tabs/b" {
			t.Errorf("tooltip anchor = %q", h.w.tooltip)
		}
	})
	if got := h.Find("tabs/b").Description; got != "Pinned document" {
		t.Errorf("tooltip description = %q", got)
	}
	// Only the bar fades, by itself or through an ancestor; no tab adds opacity.
	for _, disable := range []func(){func() { barDisabled = true }, func() { barDisabled, outerDisabled = false, true }} {
		update(h, v, disable)
		bar := presentedNode(h, "tabs")
		if bar.style.opacity != 0.5 {
			t.Fatalf("disabled bar opacity = %g", bar.style.opacity)
		}
		for _, id := range []string{"tabs/a", "tabs/c"} {
			if tab := presentedNode(h, id); !tab.disabled || tab.style.set[0]&sOpacity != 0 || tab.style.cursor != CursorDefault {
				t.Fatalf("%s in a disabled bar: opacity set = %t, cursor = %v", id, tab.style.set[0]&sOpacity != 0, tab.style.cursor)
			}
		}
	}
	update(h, v, func() { outerDisabled, closeHandler = false, false })
	if a := presentedNode(h, "tabs/a"); a.style.opacity != 0.5 {
		t.Fatalf("disabled tab in an enabled bar: opacity = %g", a.style.opacity)
	}
	if h.Find("tabs/c/close") != nil {
		t.Fatal("Closable(true) supplied a close button without OnClose")
	}
	must(t, h.MiddleClick("tabs/c"))
	if len(closed) != 0 {
		t.Fatalf("middle-click closed %v", closed)
	}
	noErrors(t, h)
}

func TestTabIndicatorAcrossHeights(t *testing.T) {
	selected := "a"
	v := newView(func(*Cx) Element {
		return Div().Column().ContentTransform(Transform{Scale: 1.5}).Child(
			Tabs("tabs", selected).Width(180).Height(44).
				Tab("a", "Short").Tab("b", "Tall").
				TabStyle(PartStyle{
					Selected: func(s *Style) {
						if selected == "a" {
							s.Height(20)
						}
					},
				}).
				IndicatorThickness(4).IndicatorColor(red))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.EasingStandard, theme.DurationMedium = Linear, 160*time.Millisecond
	h.Run(func(a *App) { a.SetTheme(theme) })
	start := quadOf(t, h, red).Bounds
	if start.H != 6 || start.Y != 24 {
		t.Fatalf("zoomed compact indicator = %+v", start)
	}
	update(h, v, func() { selected = "b" })
	h.Advance(80 * time.Millisecond)
	if got := quadOf(t, h, red).Bounds; got.H != 6 || got.Y != 42 {
		t.Fatalf("zoomed indicator midpoint = %+v", got)
	}
	h.Advance(time.Second)
	if got := quadOf(t, h, red).Bounds; got.H != 6 || got.Y != 60 {
		t.Fatalf("zoomed tall indicator = %+v", got)
	}
	noErrors(t, h)
}

func TestTabsAppearance(t *testing.T) {
	for _, changeLayout := range []bool{false, true} {
		t.Run(fmt.Sprintf("layout=%v", changeLayout), func(t *testing.T) {
			selected, barDisabled := "a", false
			v := newView(func(*Cx) Element {
				return Div().Column().Child(Tabs("tabs", selected).Disabled(barDisabled).
					Tab("a", "Selected").Tab("b", "Hover").Add(Tab("c", "Disabled").Disabled(true)).
					TabStyle(PartStyle{
						Base:     func(s *Style) { s.Background(red).Width(90).Radius(3) },
						Selected: func(s *Style) { s.Background(blue).Width(245) },
						Hover: func(s *Style) {
							s.Background(White)
							if changeLayout {
								s.Width(245).MaxWidth(235)
							}
						},
						Disabled: func(s *Style) { s.Background(Black).Opacity(0.3) },
					}))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 100, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			a, b, c := presentedNode(h, "tabs/a"), presentedNode(h, "tabs/b"), presentedNode(h, "tabs/c")
			if a.bounds.Width != 245 || a.style.bg != blue || b.style.bg != red || b.style.radii != scene.UniformRadii(3) ||
				c.style.bg != Black || c.style.opacity != 0.3 || c.style.cursor != CursorDefault {
				t.Fatalf("resolved styles: selected %v/%v, normal %v/%v, disabled %v/%v",
					a.bounds, a.style.bg, b.style.bg, b.style.radii, c.style.bg, c.style.opacity)
			}
			must(t, h.Hover("tabs/a"))
			if len(quads(h, blue)) != 1 {
				t.Fatal("hover changed selected tab's background")
			}
			must(t, h.Hover("tabs/b"))
			_, _, repainted := frameWork(h)
			if repainted == changeLayout || len(quads(h, White)) == 0 {
				t.Fatalf("hover repainted=%t, white quads=%v", repainted, quads(h, White))
			}
			if changeLayout && presentedNode(h, "tabs/b").bounds.Width != 235 {
				t.Fatalf("hover width = %g, want 235", presentedNode(h, "tabs/b").bounds.Width)
			}
			if b.bounds.Width != 90 || b.style.bg != red {
				t.Fatal("hover mutated the previous node")
			}
			update(h, v, func() { selected = "c" })
			if c := presentedNode(h, "tabs/c"); !c.selected || c.bounds.Width != 245 || c.style.bg != Black || c.style.opacity != 0.3 {
				t.Fatalf("selected and disabled: bounds=%v, background=%v, opacity=%g", c.bounds, c.style.bg, c.style.opacity)
			}
			update(h, v, func() { barDisabled = true })
			if c := presentedNode(h, "tabs/c"); c.style.bg != Black || c.style.opacity != 0.3 {
				t.Fatalf("TabStyle.Disabled in a disabled bar: background=%v, opacity=%g", c.style.bg, c.style.opacity)
			}
			noErrors(t, h)
		})
	}
}

func TestTabIndicatorOptions(t *testing.T) {
	selected, top, hidden := "a", true, false
	thickness := float32(3)
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Width(145).
			Add(Tab("a", "First").Icon(IconFile).Content(Div().Size(22).Background(blue)),
				Tab("b", "Second").Icon(IconFolder).Content(Div().Width(54).Height(42).Background(blue))).
			OnClose(func(*Cx, string) {}).
			IndicatorWidth(TabIndicatorContentWidth).IndicatorThickness(thickness).IndicatorColor(red).
			IndicatorRadius(1.5).IndicatorHidden(hidden)
		if top {
			bar.IndicatorPosition(TabIndicatorTop)
		}
		return Div().WidthFull().Column().Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 135, Scale: 2, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.EasingStandard, theme.DurationMedium = Linear, 160*time.Millisecond
	h.Run(func(a *App) { a.SetTheme(theme) })
	check := func(key string, atTop bool, height float32) scene.Quad {
		t.Helper()
		var tab, lead, content Rect
		h.do(func() {
			f := h.w.presented
			n := f.byID.get("tabs/" + key)
			tab, lead, content = f.windowBounds(n), f.windowBounds(n.children[0]), f.windowBounds(n.children[1])
		})
		x, end := min(lead.X, content.X), max(lead.X+lead.Width, content.X+content.Width)
		y := tab.Y + tab.Height - height
		if atTop {
			y = tab.Y
		}
		want := scene.Rect{X: x * 2, Y: y * 2, W: (end - x) * 2, H: height * 2}
		q := quadOf(t, h, red)
		if q.Bounds != want || q.Radii != scene.UniformRadii(3) {
			t.Fatalf("tab %s indicator = %+v, want bounds %+v and radius 3", key, q, want)
		}
		return q
	}
	start := check("a", true, 3)
	update(h, v, func() { selected = "b" })
	h.Advance(80 * time.Millisecond)
	if q := quadOf(t, h, red); q.Bounds.W <= start.Bounds.W || !h.Animating() {
		t.Fatalf("indicator did not slide between content widths: %+v", q)
	}
	if _, _, repainted := frameWork(h); !repainted {
		t.Fatal("indicator animation rebuilt the frame")
	}
	h.Advance(time.Second)
	check("b", true, 3)
	update(h, v, func() { top, thickness = false, 100 })
	check("b", false, presentedNode(h, "tabs/b").bounds.Height)
	if h.Animating() {
		t.Fatal("indicator parameter change scheduled animation")
	}
	update(h, v, func() { thickness = 3 })
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	before := presentedNode(h, "tabs").scroll.X
	must(t, h.Scroll("tabs", 32))
	if after := presentedNode(h, "tabs").scroll.X; after == before {
		t.Fatalf("RTL scroll did not move from %g", before)
	}
	check("b", false, 3)
	update(h, v, func() { selected, hidden = "a", true })
	if len(quads(h, red)) != 0 || h.Animating() || !h.Find("tabs/a").Selected {
		t.Fatal("hidden indicator painted or animated, or selection did not update")
	}
	update(h, v, func() { hidden, thickness = false, 0 })
	if len(quads(h, red)) != 0 || h.Animating() {
		t.Fatal("zero-thickness indicator painted or animated")
	}
	noErrors(t, h)
}

func TestTabsScrollbarVisibility(t *testing.T) {
	explicit := false
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", "first").Width(120).
			Tab("first", "The first long title").Tab("second", "The second long title")
		if explicit {
			bar.ScrollbarVisibilityX(ScrollbarVisibilityAutomatic)
		}
		return Div().Column().Child(bar)
	})
	h := headless(t, v)
	n := presentedNode(h, "tabs")
	if _, ok := n.hScrollbar(n.clip); n.scrollSpanX() <= 0 || ok {
		t.Fatal("overflowing Tabs should have no horizontal scrollbar by default")
	}
	plain := scrollbarThumbCount(h)
	h.do(func() { explicit = true; h.w.invalidate(v) })
	n = presentedNode(h, "tabs")
	if _, ok := n.hScrollbar(n.clip); !ok || scrollbarThumbCount(h) != plain+1 {
		t.Fatal("explicit Automatic did not restore the horizontal scrollbar")
	}
	noErrors(t, h)
}

func TestTabsMiddlePressRevokedAcrossFrame(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		closableA, closableB, hasOnClose := true, true, true
		var closed []string
		v := newView(func(*Cx) Element {
			bar := Tabs("tabs", "a").
				Add(Tab("a", "Alpha").Closable(closableA), Tab("b", "Beta").Closable(closableB))
			if hasOnClose {
				bar.OnClose(func(_ *Cx, key string) { closed = append(closed, key) })
			}
			return Div().Column().Child(bar)
		})
		h := headless(t, v)

		centerOf := func(id string) Point {
			t.Helper()
			var pt Point
			h.do(func() {
				n := h.w.presented.byID.get(id)
				if n == nil {
					t.Fatalf("missing node %q", id)
				}
				pt = h.w.presented.windowBounds(n).Center()
			})
			return pt
		}

		// 1. Middle press on tab A, revoke Closable(false) across frame, then release.
		ptA := centerOf("tabs/a")
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ptA.X, Y: ptA.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		update(h, v, func() { closableA = false })
		h.do(func() {
			if h.w.interact.middlePress != "" {
				t.Fatalf("expected middlePress cleared on commit, got %q", h.w.interact.middlePress)
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: ptA.X, Y: ptA.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		if len(closed) != 0 {
			t.Fatalf("revoked Closable still closed: %v", closed)
		}

		// 2. Revoke Closable(false) mid-press then restore Closable(true) before release: canceled press must stay canceled.
		update(h, v, func() { closableA = true })
		ptA = centerOf("tabs/a")
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ptA.X, Y: ptA.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		update(h, v, func() { closableA = false })
		update(h, v, func() { closableA = true })
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: ptA.X, Y: ptA.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		if len(closed) != 0 {
			t.Fatalf("restored Closable mid-press still closed: %v", closed)
		}

		// 3. Middle press on tab B, revoke OnClose(nil) across frame, then release.
		ptB := centerOf("tabs/b")
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ptB.X, Y: ptB.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		update(h, v, func() { hasOnClose = false })
		h.do(func() {
			if h.w.interact.middlePress != "" {
				t.Fatalf("expected middlePress cleared after OnClose removed, got %q", h.w.interact.middlePress)
			}
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: ptB.X, Y: ptB.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
		})
		if len(closed) != 0 {
			t.Fatalf("revoked OnClose still closed: %v", closed)
		}

		// 4. Direct pointerUp guard when onMiddle is nil on the presented node without an intervening commit.
		update(h, v, func() { hasOnClose = true })
		ptB = centerOf("tabs/b")
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: ptB.X, Y: ptB.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
			if h.w.interact.middlePress != "tabs/b" {
				t.Fatalf("middlePress = %q, want tabs/b", h.w.interact.middlePress)
			}
			// Simulate middlePress remaining armed while the node lost onMiddle.
			n := h.w.presented.byID.get("tabs/b")
			n.onMiddle = nil
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: ptB.X, Y: ptB.Y, Button: platform.PointerButtonMiddle, Clicks: 1})
			if h.w.interact.middlePress != "" {
				t.Fatalf("middlePress not cleared after guarded pointerUp: %q", h.w.interact.middlePress)
			}
		})
		if len(closed) != 0 {
			t.Fatalf("nil onMiddle guard still fired: %v", closed)
		}

		// 5. Rebuilding restores normal middle-click closing on tab B.
		update(h, v, func() { closableB = false })
		update(h, v, func() { closableB = true })
		must(t, h.MiddleClick("tabs/b"))
		if !slices.Equal(closed, []string{"b"}) {
			t.Fatalf("subsequent normal middle-click closed = %v, want [b]", closed)
		}
		noErrors(t, h)
	})
}

func TestTabsVerticalOrientationIndicatorAndKeys(t *testing.T) {
	selected := "a"
	dir := LayoutDirectionLeftToRight
	pos := TabIndicatorEnd
	explicitPos := false
	contentWidth := false
	var closed []string
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Vertical().Width(280).
			Add(
				Tab("a", "A very long vertical tab label that exceeds 220 logical pixels easily").Closable(true),
				Tab("b", "Short").Icon(IconFile).Content(Div().Width(20).Height(14).Background(blue)).Closable(true),
				Tab("c", "Disabled").Disabled(true),
				Tab("d", "Last").Closable(false),
			).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnClose(func(_ *Cx, key string) { closed = append(closed, key) }).
			MiddleClickClose(false).
			TabStyle(PartStyle{
				Base:     func(s *Style) { s.Background(RGB(0xf0f0f0)) },
				Selected: func(s *Style) { s.Background(RGB(0xddeeff)) },
			}).
			TabCloseStyle(PartStyle{
				Base: func(s *Style) { s.Radius(4) },
			})
		if explicitPos {
			bar.IndicatorPosition(pos)
		}
		if contentWidth {
			bar.IndicatorWidth(TabIndicatorContentWidth)
		}
		return Div().ID("root").LayoutDirection(dir).Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.EasingStandard, theme.DurationMedium = Linear, 160*time.Millisecond
	h.Run(func(a *App) { a.SetTheme(theme) })

	// Orientation exported as vertical and tab width stretches past horizontal MaxWidth(220).
	sem := h.Find("root/tabs")
	if sem.Orientation != "vertical" {
		t.Fatalf("Orientation = %q, want vertical", sem.Orientation)
	}
	tabA := presentedNode(h, "root/tabs/a")
	if tabA.bounds.Width != 280 {
		t.Fatalf("vertical tab width = %g, want full bar width 280 (no MaxWidth 220 cap)", tabA.bounds.Width)
	}
	if tabA.style.bg != RGB(0xddeeff) {
		t.Fatalf("TabStyle.Selected bg = %v, want #ddeeff", tabA.style.bg)
	}
	// Close button is aligned at the trailing edge of the stretched vertical tab.
	closeA := presentedNode(h, "root/tabs/a/close")
	if closeA.bounds.X+closeA.bounds.Width < tabA.bounds.X+tabA.bounds.Width-12 {
		t.Fatalf("vertical close button not trailing: close=%v tab=%v", closeA.bounds, tabA.bounds)
	}
	// MiddleClickClose(false) disables middle click closing on vertical tabs too.
	must(t, h.MiddleClick("root/tabs/a"))
	if len(closed) != 0 {
		t.Fatalf("MiddleClickClose(false) closed vertical tab: %v", closed)
	}

	// Default indicator in LTR is TabIndicatorEnd (right edge).
	ind := quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.bounds.X+tabA.bounds.Width-2) || !close01(ind.W, 2) || !close01(ind.H, tabA.bounds.Height) {
		t.Fatalf("default vertical LTR indicator = %+v, tab = %+v", ind, tabA.bounds)
	}

	// RTL mirrors default TabIndicatorEnd to the left edge.
	update(h, v, func() { dir = LayoutDirectionRightToLeft })
	tabA = presentedNode(h, "root/tabs/a")
	ind = quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.bounds.X) || !close01(ind.W, 2) {
		t.Fatalf("default vertical RTL indicator = %+v, tab = %+v", ind, tabA.bounds)
	}

	// Explicit TabIndicatorStart in RTL sits on the right edge.
	update(h, v, func() { explicitPos, pos = true, TabIndicatorStart })
	ind = quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.bounds.X+tabA.bounds.Width-2) {
		t.Fatalf("RTL TabIndicatorStart = %+v, tab = %+v", ind, tabA.bounds)
	}

	// Explicit TabIndicatorBottom(0) overrides vertical default End.
	update(h, v, func() { dir = LayoutDirectionLeftToRight; pos = TabIndicatorBottom })
	ind = quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.Y, tabA.bounds.Y+tabA.bounds.Height-2) || !close01(ind.W, tabA.bounds.Width) || !close01(ind.H, 2) {
		t.Fatalf("explicit vertical TabIndicatorBottom = %+v, tab = %+v", ind, tabA.bounds)
	}

	// Up/Down/Home/End navigation skips disabled tabs and does not mirror in RTL.
	h.Focus("root/tabs")
	update(h, v, func() { dir = LayoutDirectionRightToLeft; pos = TabIndicatorEnd; contentWidth = false })
	must(t, h.Press("down"))
	if selected != "b" {
		t.Fatalf("Down selected %q, want b", selected)
	}
	// Indicator animates vertically via paint-only control motion.
	startY := quadOf(t, h, theme.Accent).Bounds.Y
	must(t, h.Press("down")) // skips disabled c -> d
	if selected != "d" {
		t.Fatalf("Down skipped disabled? selected %q, want d", selected)
	}
	h.Advance(80 * time.Millisecond)
	midY := quadOf(t, h, theme.Accent).Bounds.Y
	destY := presentedNode(h, "root/tabs/d").bounds.Y
	if !(midY > startY && midY < destY) {
		t.Fatalf("vertical indicator did not interpolate: start=%g mid=%g dest=%g", startY, midY, destY)
	}
	h.Advance(120 * time.Millisecond)
	must(t, h.Press("up"))
	if selected != "b" {
		t.Fatalf("Up selected %q, want b", selected)
	}
	must(t, h.Press("home"))
	if selected != "a" {
		t.Fatalf("Home selected %q, want a", selected)
	}
	must(t, h.Press("end"))
	if selected != "d" {
		t.Fatalf("End selected %q, want d", selected)
	}

	// ContentWidth spans only non-button content height on vertical tabs.
	update(h, v, func() { selected = "b"; contentWidth = true })
	h.Advance(200 * time.Millisecond)
	tabB := presentedNode(h, "root/tabs/b")
	ind = quadOf(t, h, theme.Accent).Bounds
	if ind.H <= 0 || ind.H >= tabB.bounds.Height {
		t.Fatalf("vertical content-width indicator = %+v, tab = %+v", ind, tabB.bounds)
	}
	noErrors(t, h)
}

func TestTabsWheelAxisRouting(t *testing.T) {
	v := newView(func(*Cx) Element {
		vbar := Tabs("vtabs", "v0").Vertical().Width(120).Height(80)
		hbar := Tabs("htabs", "h0").Width(120)
		for i := range 8 {
			vbar.Tab(fmt.Sprint("v", i), fmt.Sprintf("Vertical Tab %d", i))
			hbar.Tab(fmt.Sprint("h", i), fmt.Sprintf("Horizontal Tab %d", i))
		}
		return Div().ID("root").Column().Gap(10).Child(vbar, hbar)
	})
	h := headless(t, v)

	must(t, h.Scroll("root/vtabs", 40))
	var vx, vy float32
	h.do(func() {
		st := h.w.states["root/vtabs"]
		vx, vy = st.scroll.X, st.scroll.Y
	})
	if vx != 0 || vy <= 0 {
		t.Fatalf("vertical Tabs wheel scroll = (%v, %v), want (0, >0)", vx, vy)
	}

	must(t, h.Scroll("root/htabs", 40))
	var hx, hy float32
	h.do(func() {
		st := h.w.states["root/htabs"]
		hx, hy = st.scroll.X, st.scroll.Y
	})
	if hx <= 0 || hy != 0 {
		t.Fatalf("horizontal Tabs wheel scroll = (%v, %v), want (>0, 0)", hx, hy)
	}
	noErrors(t, h)
}

func TestTabsOverflowScrollMenu(t *testing.T) {
	width := float32(600)
	selected := "t0"
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Overflow(TabOverflowScrollMenu).Width(width).
			OnSelect(func(_ *Cx, key string) { selected = key })
		for i := range 8 {
			tab := Tab(fmt.Sprint("t", i), fmt.Sprintf("D%d", i))
			if i == 5 {
				tab.Disabled(true)
			}
			bar.Add(tab)
		}
		return Div().ID("root").Column().Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	s := DefaultStrings()
	s.AllTabs = "All open tabs"
	h.Run(func(a *App) { a.SetStrings(s) })

	// Wide bar does not show the overflow button.
	if n := h.Find("root/tabs/overflow"); n != nil {
		t.Fatalf("wide TabOverflowScrollMenu unexpectedly showed overflow button: %+v", n)
	}

	// Narrowing reveals the sibling overflow button outside RoleTabList.
	update(h, v, func() { width = 220 })
	ov := h.Find("root/tabs/overflow")
	if ov == nil {
		t.Fatal("narrow TabOverflowScrollMenu did not reveal overflow button")
	}
	if ov.Label != "All open tabs" || ov.HasPopup != "menu" || ov.Expanded == nil || *ov.Expanded {
		t.Fatalf("overflow button semantics = %+v", ov)
	}
	if bar := h.Find("root/tabs"); len(bar.Children) != 8 {
		t.Fatalf("RoleTabList child count = %d, want 8 (overflow button must be sibling)", len(bar.Children))
	}

	// Open overflow menu and pick another tab.
	must(t, h.Click("root/tabs/overflow"))
	ov = h.Find("root/tabs/overflow")
	if ov.Expanded == nil || !*ov.Expanded {
		t.Fatalf("overflow button not expanded after click: %+v", ov)
	}
	if dis := h.Find("root/tabs/overflow/menu/t5"); dis == nil || !dis.Disabled {
		t.Fatalf("disabled tab in overflow menu = %+v", dis)
	}
	must(t, h.Click("root/tabs/overflow/menu/t7"))
	if selected != "t7" {
		t.Fatalf("selected after overflow menu pick = %q, want t7", selected)
	}

	// Widening hides the overflow button again.
	update(h, v, func() { width = 620 })
	if n := h.Find("root/tabs/overflow"); n != nil {
		t.Fatalf("widened TabOverflowScrollMenu kept overflow button: %+v", n)
	}
	noErrors(t, h)
}

func TestTabsOverflowMenuAndPinned(t *testing.T) {
	width, height := float32(260), float32(110)
	selected := "t5"
	vertical := false
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Overflow(TabOverflowMenu).
			OnSelect(func(_ *Cx, key string) { selected = key })
		if vertical {
			bar.Vertical().Width(140).Height(height)
		} else {
			bar.Width(width)
		}
		for i := range 7 {
			tab := Tab(fmt.Sprint("t", i), fmt.Sprintf("Tab %d", i))
			if i == 0 || i == 1 {
				tab.Pinned(true)
			}
			bar.Add(tab)
		}
		return Div().ID("root").Column().Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	s := DefaultStrings()
	s.MoreTabs = "More open tabs"
	h.Run(func(a *App) { a.SetStrings(s) })

	// Pinned tabs (t0, t1) and selected tab (t5) remain visible; trailing normal tabs collapse.
	ov := h.Find("root/tabs/overflow")
	if ov == nil || ov.Label != "More open tabs" || ov.HasPopup != "menu" {
		t.Fatalf("TabOverflowMenu trigger = %+v", ov)
	}
	if h.Find("root/tabs/t0") == nil || h.Find("root/tabs/t1") == nil || h.Find("root/tabs/t5") == nil {
		t.Fatal("pinned or selected tab collapsed into overflow menu")
	}
	bar := h.Find("root/tabs")
	if len(bar.Children) >= 7 {
		t.Fatalf("expected collapsed tabs, got %d visible", len(bar.Children))
	}
	must(t, h.Click("root/tabs/overflow"))
	if h.Find("root/tabs/overflow/menu/t6") == nil {
		t.Fatal("expected trailing tab t6 inside More tabs menu")
	}
	must(t, h.Click("root/tabs/overflow/menu/t6"))
	if selected != "t6" {
		t.Fatalf("selected = %q, want t6", selected)
	}
	if h.Find("root/tabs/t6") == nil {
		t.Fatal("newly selected tab t6 was not promoted back into visible bar")
	}

	// Widening restores all tabs and removes the overflow button.
	update(h, v, func() { width = 620 })
	if h.Find("root/tabs/overflow") != nil || len(h.Find("root/tabs").Children) != 7 {
		t.Fatalf("widened TabOverflowMenu did not restore all tabs: visible=%d overflow=%v",
			len(h.Find("root/tabs").Children), h.Find("root/tabs/overflow"))
	}

	// Vertical TabOverflowMenu collapses on height and keeps pinned + selected visible.
	update(h, v, func() { vertical = true; height = 110; selected = "t6" })
	if h.Find("root/tabs/overflow") == nil || h.Find("root/tabs/t0") == nil || h.Find("root/tabs/t1") == nil || h.Find("root/tabs/t6") == nil {
		t.Fatalf("vertical TabOverflowMenu state unexpected: visible=%d", len(h.Find("root/tabs").Children))
	}
	noErrors(t, h)

	// Explicit error when a tab key collides with the reserved "overflow" button ID.
	bad := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Tabs("tabs", "overflow").Overflow(TabOverflowScrollMenu).Tab("overflow", "Clash"),
		)
	})
	bh := NewHeadless(bad, HeadlessOptions{Width: 300, Height: 120})
	defer bh.Close()
	if errs := bh.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "overflow") {
		t.Fatalf("expected explicit ID conflict error for key 'overflow', got %v", errs)
	}
}

func TestTabsDragAndKeyboardReorder(t *testing.T) {
	type tabDef struct {
		key, title string
		pinned     bool
	}
	moveTab := func(items []tabDef, key string, to int) []tabDef {
		from := slices.IndexFunc(items, func(it tabDef) bool { return it.key == key })
		if from < 0 || to < 0 || to >= len(items) {
			return items
		}
		it := items[from]
		items = slices.Delete(items, from, from+1)
		return slices.Insert(items, to, it)
	}
	orderOf := func(items []tabDef) string {
		keys := make([]string, len(items))
		for i, it := range items {
			keys[i] = it.key
		}
		return strings.Join(keys, ",")
	}

	items := []tabDef{
		{key: "p0", title: "Pin 0", pinned: true},
		{key: "p1", title: "Pin 1", pinned: true},
		{key: "a", title: "Alpha"},
		{key: "b", title: "Beta"},
		{key: "c", title: "Gamma"},
	}
	selected := "a"
	vertical := false
	dir := LayoutDirectionLeftToRight
	var closed []string
	var reorders []string
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnClose(func(_ *Cx, key string) { closed = append(closed, key) }).
			OnReorder(func(_ *Cx, key string, toIndex int) {
				reorders = append(reorders, fmt.Sprintf("%s->%d", key, toIndex))
				items = moveTab(items, key, toIndex)
			})
		if vertical {
			bar.Vertical().Width(180)
		}
		for _, it := range items {
			bar.Add(Tab(it.key, it.title).Pinned(it.pinned))
		}
		return Div().ID("root").LayoutDirection(dir).Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	s := DefaultStrings()
	s.MovedItemAnnouncement = func(label string, pos, total int) string {
		return fmt.Sprintf("MOVED %s %d/%d", label, pos, total)
	}
	h.Run(func(a *App) { a.SetStrings(s) })

	// Close button is marked DragIgnore: dragging from it does not arm reorder.
	if err := h.StartDrag("root/tabs/a/close"); err == nil {
		t.Fatal("dragging from tab close button unexpectedly armed reorder drag")
	}
	if len(reorders) != 0 || !slices.Equal(closed, []string{"a"}) {
		t.Fatalf("close button drag: reorders=%v closed=%v", reorders, closed)
	}
	closed = nil

	// Forward horizontal drag: drag "a" (idx 2) to trailing half of "c" (idx 4) -> final index 4.
	must(t, h.StartDrag("root/tabs/a"))
	cBounds := h.Find("root/tabs/c").Bounds
	must(t, h.DragOverAt("root/tabs/c", cBounds[2]-4, cBounds[3]/2))
	var axis dragAxisLock
	var hasIndicator bool
	var preview *dragPreview
	h.do(func() {
		d := h.w.interact.dnd
		axis, hasIndicator, preview = d.axisLock, d.indicator.active, d.preview
	})
	if axis != dragAxisX || !hasIndicator || preview == nil || preview.label != "Alpha" || preview.count != 1 {
		t.Fatalf("mid-drag state: axis=%v indicator=%v preview=%+v", axis, hasIndicator, preview)
	}
	h.Drop()
	if got := orderOf(items); got != "p0,p1,b,c,a" {
		t.Fatalf("after dragging a past c: order=%s reorders=%v", got, reorders)
	}

	// Backward horizontal drag: drag "a" (idx 4) to leading half of "b" (idx 2) -> final index 2.
	must(t, h.StartDrag("root/tabs/a"))
	bBounds := h.Find("root/tabs/b").Bounds
	must(t, h.DragOverAt("root/tabs/b", 4, bBounds[3]/2))
	h.Drop()
	if got := orderOf(items); got != "p0,p1,a,b,c" {
		t.Fatalf("after dragging a before b: order=%s reorders=%v", got, reorders)
	}

	// Pinned isolation: dragging normal tab over pinned tab hides indicator and ignores drop.
	reorders = nil
	must(t, h.StartDrag("root/tabs/a"))
	must(t, h.DragOver("root/tabs/p0"))
	h.do(func() { hasIndicator = h.w.interact.dnd.indicator.active })
	if hasIndicator {
		t.Fatal("cross-zone drag over pinned tab showed indicator")
	}
	h.Drop()
	if len(reorders) != 0 || orderOf(items) != "p0,p1,a,b,c" {
		t.Fatalf("pinned isolation violated: reorders=%v order=%s", reorders, orderOf(items))
	}

	// Pinned tabs reorder within pinned zone.
	must(t, h.StartDrag("root/tabs/p0"))
	p1Bounds := h.Find("root/tabs/p1").Bounds
	must(t, h.DragOverAt("root/tabs/p1", p1Bounds[2]-4, p1Bounds[3]/2))
	h.Drop()
	if got := orderOf(items); got != "p1,p0,a,b,c" {
		t.Fatalf("pinned reorder failed: order=%s", got)
	}

	// Escape and focus loss cancel without firing OnReorder.
	reorders = nil
	must(t, h.StartDrag("root/tabs/a"))
	must(t, h.DragOver("root/tabs/c"))
	must(t, h.Press("escape"))
	h.Drop()
	must(t, h.StartDrag("root/tabs/a"))
	must(t, h.DragOver("root/tabs/c"))
	h.do(func() { (*platformHandler)(h.w).FocusChanged(false) })
	h.Drop()
	if len(reorders) != 0 {
		t.Fatalf("cancelled tab drag fired OnReorder: %v", reorders)
	}

	// Keyboard Alt+Right/Left in LTR (and mirrored in RTL) + polite announcement.
	h.Focus("root/tabs")
	must(t, h.Press("alt-right"))
	if got := orderOf(items); got != "p1,p0,b,a,c" {
		t.Fatalf("Alt+Right order = %s, want p1,p0,b,a,c", got)
	}
	// Alt+Left in RTL moves forward (+1).
	update(h, v, func() { dir = LayoutDirectionRightToLeft })
	must(t, h.Press("alt-left"))
	if got := orderOf(items); got != "p1,p0,b,c,a" {
		t.Fatalf("RTL Alt+Left order = %s, want p1,p0,b,c,a", got)
	}
	// Alt+Left at pinned boundary cannot cross into pinned zone.
	update(h, v, func() { dir = LayoutDirectionLeftToRight; selected = "b" })
	reorders = nil
	must(t, h.Press("alt-left"))
	if len(reorders) != 0 {
		t.Fatalf("Alt+Left crossed pinned boundary: %v", reorders)
	}

	// Vertical drag locks Y axis and Alt+Up/Down reorders vertically.
	update(h, v, func() { vertical = true; selected = "b" })
	must(t, h.StartDrag("root/tabs/b"))
	cBounds = h.Find("root/tabs/c").Bounds
	must(t, h.DragOverAt("root/tabs/c", cBounds[2]/2, cBounds[3]-4))
	h.do(func() {
		axis = h.w.interact.dnd.axisLock
		hasIndicator = h.w.interact.dnd.indicator.active
	})
	if axis != dragAxisY || !hasIndicator {
		t.Fatalf("vertical drag state: axis=%v indicator=%v", axis, hasIndicator)
	}
	h.Drop()
	if got := orderOf(items); got != "p1,p0,c,b,a" {
		t.Fatalf("vertical drag order = %s, want p1,p0,c,b,a", got)
	}
	h.Focus("root/tabs")
	must(t, h.Press("alt-down"))
	if got := orderOf(items); got != "p1,p0,c,a,b" {
		t.Fatalf("vertical Alt+Down order = %s, want p1,p0,c,a,b", got)
	}
	must(t, h.Press("alt-up"))
	if got := orderOf(items); got != "p1,p0,c,b,a" {
		t.Fatalf("vertical Alt+Up order = %s, want p1,p0,c,b,a", got)
	}

	gotAnn := h.Announcements()
	if len(gotAnn) == 0 || gotAnn[0] != (Announcement{Message: "MOVED Alpha 4/5", Politeness: LivePolite}) {
		t.Fatalf("reorder announcements = %+v", gotAnn)
	}
	noErrors(t, h)
}

func TestTabsDragAutoScrollLongBar(t *testing.T) {
	items := make([]string, 18)
	for i := range items {
		items[i] = fmt.Sprintf("tab%02d", i)
	}
	var moved string
	var movedTo int
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", items[0]).Width(200).
			OnReorder(func(_ *Cx, key string, to int) {
				moved, movedTo = key, to
			})
		for _, k := range items {
			bar.Tab(k, "Tab "+k)
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 120, ManualClock: true})
	defer h.Close()
	must(t, h.StartDrag("root/tabs/tab00"))
	must(t, h.DragOverAt("root/tabs", 196, 15))
	for range 12 {
		h.Advance(50 * time.Millisecond)
	}
	var sx float32
	var srcGone bool
	var preview *dragPreview
	h.do(func() {
		sx = h.w.states["root/tabs"].scroll.X
		srcGone = h.w.presented.byID.get("root/tabs/tab00") == nil
		if h.w.interact.dnd != nil {
			preview = h.w.interact.dnd.preview
		}
	})
	if sx <= 0 || preview == nil || preview.label != "Tab tab00" {
		t.Fatalf("tab drag auto-scroll sx=%v srcGone=%v preview=%+v", sx, srcGone, preview)
	}
	h.Drop()
	if moved != "tab00" || movedTo <= 0 {
		t.Fatalf("tab drag reorder after auto-scroll: moved=%q to=%d", moved, movedTo)
	}
	noErrors(t, h)
}

func TestTabsCloseButtonKeepsFocusAndMiddleClick(t *testing.T) {
	items := []string{"a", "b", "c"}
	selected := "a"
	var closed []string
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).
			OnSelect(func(_ *Cx, key string) { selected = key }).
			OnClose(func(_ *Cx, key string) { closed = append(closed, key) })
		for _, k := range items {
			bar.Tab(k, "Tab "+k)
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, verifyIncremental: true})
	defer h.Close()

	h.Focus("root/tabs")
	must(t, h.Click("root/tabs/b/close"))
	if h.Focused() != "root/tabs" {
		t.Fatalf("clicking DragIgnore close button blurred Tabs: focus=%q", h.Focused())
	}
	if !slices.Equal(closed, []string{"b"}) {
		t.Fatalf("close click closed=%v, want [b]", closed)
	}
	closed = nil
	must(t, h.MiddleClick("root/tabs/c/close"))
	if !slices.Equal(closed, []string{"c"}) {
		t.Fatalf("middle-clicking close button closed=%v, want [c]", closed)
	}
	noErrors(t, h)
}

func TestTabsOverflowInLayerAndFinalPass(t *testing.T) {
	width := float32(180)
	selected := "t0"
	v := newView(func(*Cx) Element {
		bar := Tabs("ptabs", selected).Overflow(TabOverflowScrollMenu).Width(width).
			OnSelect(func(_ *Cx, key string) { selected = key })
		for i := range 6 {
			bar.Tab(fmt.Sprint("t", i), fmt.Sprintf("Layer %d", i))
		}
		return Div().ID("root").Child(
			Anchored(Div().ID("pop").Width(width + 20).Child(bar)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if h.Find("root/pop/ptabs/overflow") == nil {
		t.Fatal("overflowing Tabs inside Anchored layer did not show overflow button")
	}
	// Exercise a real final build pass observing stale overflow state:
	// buildLayers(win, true) -> measureTabsOverflowRange(..., true) -> markDirty.
	h.do(func() {
		st := ensureTabsState(h.w.state("root/pop/ptabs"))
		st.overflowing = false
		st.relayoutGen = h.w.gen + 100
		st.relayoutCount = 0
		h.w.invalidate(v)
		h.w.needsFrame = false
		_, res, err := h.w.buildPassUnchecked(true)
		if err != nil || res != passDone || !st.overflowing || !h.w.needsFrame {
			t.Fatalf("final build pass result: err=%v res=%v overflowing=%v needsFrame=%v",
				err, res, st.overflowing, h.w.needsFrame)
		}
	})
	h.Advance(0)
	if h.Find("root/pop/ptabs/overflow") == nil {
		t.Fatal("follow-up frame after final-pass markDirty did not restore overflow button")
	}
	update(h, v, func() { width = 560 })
	if h.Find("root/pop/ptabs/overflow") != nil {
		t.Fatal("widened Tabs inside Anchored layer kept overflow button")
	}
	noErrors(t, h)
}

func TestTabsOverflowScrollMenuExitsHysteresis(t *testing.T) {
	width := float32(160)
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", "t0").Overflow(TabOverflowScrollMenu).Width(width)
		for i := range 4 {
			bar.Tab(fmt.Sprint("t", i), fmt.Sprintf("Tab %d", i))
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	if h.Find("root/tabs/overflow") == nil {
		t.Fatal("narrow bar should show overflow button")
	}
	var total float32
	h.do(func() {
		total = tabsContentMainSize(h.w.presented.byID.get("root/tabs"), false)
	})
	// Widen into [total, total+btnSize): must still exit overflowing state without deadlock.
	update(h, v, func() { width = total + 2 })
	if h.Find("root/tabs/overflow") != nil {
		t.Fatalf("TabOverflowScrollMenu stuck in hysteresis deadlock at width=%g (total=%g)", width, total)
	}
	noErrors(t, h)
}

func TestTabsWrappedStyleSplitAndPrivate(t *testing.T) {
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", "t0").Overflow(TabOverflowScrollMenu).
			Width(220).MaxHeight(24).FontSize(18).OverflowXScroll().Private().Disabled(true).
			FocusStyle(func(s *Style) { s.BorderColor(red) })
		for i := range 6 {
			bar.Tab(fmt.Sprint("t", i), fmt.Sprintf("Private %d", i))
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		bar := h.w.presented.byID.get("root/tabs")
		ov := h.w.presented.byID.get("root/tabs/overflow")
		wrap := h.w.presented.parent(bar)
		if bar == nil || ov == nil || wrap == nil {
			t.Fatalf("missing wrapped nodes: bar=%v ov=%v wrap=%v", bar, ov, wrap)
		}
		if !wrap.private || !bar.private || !ov.private {
			t.Fatalf("Private() did not propagate: wrap=%v bar=%v ov=%v", wrap.private, bar.private, ov.private)
		}
		if bar.ts.size != 18 || wrap.ts.size != 18 {
			t.Fatalf("FontSize(18) lost on wrapped Tabs: wrap=%g bar=%g", wrap.ts.size, bar.ts.size)
		}
		if wrap.bounds.Height > 24 || bar.bounds.Height > 24 {
			t.Fatalf("MaxHeight(24) ignored: wrap=%v bar=%v", wrap.bounds, bar.bounds)
		}
		if wrap.style.opacity == 0.5 {
			t.Fatal("wrapper applied disabled opacity on top of bar/button")
		}
		if wrap.style.overflowX == overflowScroll {
			t.Fatal("OverflowXScroll leaked onto anonymous wrapper")
		}
	})
	// FocusStyle remains on the identified bar.
	h.do(func() {
		bar := h.w.presented.byID.get("root/tabs")
		if len(bar.sourceDiv.st.focus) == 0 {
			t.Fatal("FocusStyle was stripped from wrapped Tabs bar")
		}
	})
}

func TestTabsDragNonContiguousPinnedAndInvalidSession(t *testing.T) {
	type tabDef struct {
		key, title       string
		pinned, disabled bool
	}
	items := []tabDef{
		{key: "n0", title: "Normal 0"},
		{key: "p0", title: "Pinned", pinned: true},
		{key: "n1", title: "Normal 1"},
	}
	vertical := false
	var reorders []string
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", "n0").OnReorder(func(_ *Cx, key string, to int) {
			reorders = append(reorders, fmt.Sprintf("%s->%d", key, to))
		})
		if vertical {
			bar.Vertical().Width(180)
		}
		for _, it := range items {
			bar.Add(Tab(it.key, it.title).Pinned(it.pinned).Disabled(it.disabled))
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Non-contiguous [N0, P0, N1]: dragging N0 over N1 crosses P0 and must be blocked.
	must(t, h.StartDrag("root/tabs/n0"))
	must(t, h.DragOver("root/tabs/n1"))
	var hasIndicator bool
	h.do(func() { hasIndicator = h.w.interact.dnd.indicator.active })
	if hasIndicator {
		t.Fatal("non-contiguous drag across pinned tab showed indicator")
	}
	h.Drop()
	if len(reorders) != 0 {
		t.Fatalf("non-contiguous drag across pinned tab fired OnReorder: %v", reorders)
	}

	// Changing axis mid-drag cancels the stale drag session (no dead capsule).
	must(t, h.StartDrag("root/tabs/n0"))
	update(h, v, func() { vertical = true })
	must(t, h.DragOver("root/tabs/n1"))
	var dndLeft bool
	h.do(func() { dndLeft = h.w.interact.dnd != nil })
	if dndLeft {
		t.Fatal("axis change mid-drag did not cancel drag session")
	}

	// Disabling source tab mid-drag also cancels the session.
	update(h, v, func() { vertical = false })
	must(t, h.StartDrag("root/tabs/n0"))
	update(h, v, func() { items[0].disabled = true })
	must(t, h.DragOver("root/tabs/n1"))
	h.do(func() { dndLeft = h.w.interact.dnd != nil })
	if dndLeft {
		t.Fatal("disabling dragged source tab did not cancel drag session")
	}
	noErrors(t, h)
}

func TestTabsHorizontalExplicitStartEndIndicator(t *testing.T) {
	dir := LayoutDirectionLeftToRight
	pos := TabIndicatorStart
	v := newView(func(*Cx) Element {
		return Div().ID("root").LayoutDirection(dir).Child(
			Tabs("tabs", "a").IndicatorPosition(pos).Tab("a", "Alpha").Tab("b", "Beta"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	h.Run(func(a *App) { a.SetTheme(theme) })

	tabA := presentedNode(h, "root/tabs/a").bounds
	ind := quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.X) || !close01(ind.W, 2) || !close01(ind.H, tabA.Height) {
		t.Fatalf("horizontal LTR TabIndicatorStart = %+v, tab = %+v", ind, tabA)
	}
	update(h, v, func() { dir = LayoutDirectionRightToLeft })
	tabA = presentedNode(h, "root/tabs/a").bounds
	ind = quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.X+tabA.Width-2) || !close01(ind.W, 2) {
		t.Fatalf("horizontal RTL TabIndicatorStart = %+v, tab = %+v", ind, tabA)
	}
	update(h, v, func() { pos = TabIndicatorEnd })
	tabA = presentedNode(h, "root/tabs/a").bounds
	ind = quadOf(t, h, theme.Accent).Bounds
	if !close01(ind.X, tabA.X) || !close01(ind.W, 2) {
		t.Fatalf("horizontal RTL TabIndicatorEnd = %+v, tab = %+v", ind, tabA)
	}
	noErrors(t, h)
}

func TestTabsScrollMenuSelectAlreadySelectedRevealsWithoutCallback(t *testing.T) {
	selectCalls := 0
	withOnSelect := true
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", "t0").Overflow(TabOverflowScrollMenu).Width(180)
		if withOnSelect {
			bar.OnSelect(func(_ *Cx, _ string) { selectCalls++ })
		}
		for i := range 8 {
			bar.Tab(fmt.Sprint("t", i), fmt.Sprintf("Doc %d", i))
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Scroll away from t0, then click already-selected t0 in the overflow menu.
	must(t, h.Scroll("root/tabs", 180))
	must(t, h.Click("root/tabs/overflow"))
	must(t, h.Click("root/tabs/overflow/menu/t0"))
	if selectCalls != 0 {
		t.Fatalf("selecting already-selected tab in scroll menu fired OnSelect %d times", selectCalls)
	}
	var sx float32
	h.do(func() { sx = h.w.states["root/tabs"].scroll.X })
	if sx > 1 {
		t.Fatalf("already-selected tab was not scrolled back into view: scroll.X=%g", sx)
	}

	// Same behavior even when OnSelect is nil.
	update(h, v, func() { withOnSelect = false })
	must(t, h.Scroll("root/tabs", 180))
	must(t, h.Click("root/tabs/overflow"))
	must(t, h.Click("root/tabs/overflow/menu/t0"))
	h.do(func() { sx = h.w.states["root/tabs"].scroll.X })
	if sx > 1 {
		t.Fatalf("already-selected tab with nil OnSelect was not revealed: scroll.X=%g", sx)
	}
	noErrors(t, h)
}

func TestTabsIncrementalCompareDragIgnoreAndReorder(t *testing.T) {
	fn := func(*Cx, string, int) {}
	a := &tabReorderSpec{vertical: false, tabs: []tabReorderEntry{{key: "a", pinned: true, disabled: false}}, onReorder: fn}
	b := &tabReorderSpec{vertical: false, tabs: []tabReorderEntry{{key: "a", pinned: true, disabled: false}}, onReorder: fn}
	if !a.equalValues(b) {
		t.Fatal("identical tabReorderSpecs reported unequal")
	}
	b.tabs[0].disabled = true
	if a.equalValues(b) {
		t.Fatal("tabReorderSpec.equalValues ignored disabled change")
	}
	b.tabs[0].disabled = false
	b.onReorder = nil
	if a.equalValues(b) {
		t.Fatal("tabReorderSpec.equalValues ignored onReorder presence")
	}
	var nilSpec *tabReorderSpec
	if !nilSpec.equalValues(nil) || a.equalValues(nil) {
		t.Fatal("tabReorderSpec.equalValues nil handling failed")
	}
}

func TestTabsSplitWrappedStyle(t *testing.T) {
	curve := CubicBezier(0.25, 0.1, 0.25, 1)
	enter := Motion{Opacity: 0.5, X: 4}
	var src Style
	src.ScaleEffect(1.05).
		Ease(curve).
		Enter(enter).
		Transition(120 * time.Millisecond).
		Gap(6).
		OverflowXScroll().
		FontSize(18).
		MaxHeight(24)

	gotWrap, gotBar := splitTabsWrappedStyle(&src)

	var wantWrap Style
	wantWrap.ScaleEffect(1.05).FontSize(18).MaxHeight(24)

	var wantBar Style
	wantBar.Ease(curve).Enter(enter).Transition(120 * time.Millisecond).Gap(6).OverflowXScroll()

	if gotWrap != wantWrap {
		t.Fatalf("split wrap style mismatch:\n got %+v\nwant %+v", gotWrap, wantWrap)
	}
	if gotBar != wantBar {
		t.Fatalf("split bar style mismatch:\n got %+v\nwant %+v", gotBar, wantBar)
	}
}
