package ui

import (
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func TestDirectionalRangeControls(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, more, less := controlDirection(rtl)
			slider, low, high, pane := float32(30), float32(20), float32(60), float32(80)
			root := newView(func(*Cx) Element {
				return Div().Column().Child(
					Slider("slider", slider, 0, 100).Width(216).Step(5).OnChange(func(_ *Cx, v float32) { slider = v }),
					RangeSlider("range", low, high, 0, 100).Width(216).Step(5).
						OnChange(func(_ *Cx, a, b float32) { low, high = a, b }),
					Split("split", Pane("first", Div()).Size(pane).MinSize(40).
						OnResize(func(_ *Cx, v float32) { pane = v }), Pane("second", Div()).MinSize(60)).
						Height(40).Width(240))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 380, Height: 200, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()
			client := hello(t, h, agent.CapMutate)
			set := func(id, value string) {
				t.Helper()
				_, err := client.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: []byte(strconv.Quote(value))})
				must(t, err)
			}
			check := func(id, value string, min, max float64) {
				t.Helper()
				n := h.Find(id)
				if n == nil || n.Value != value || n.Min == nil || *n.Min != min || n.Max == nil || *n.Max != max {
					t.Fatalf("%s semantics: %+v, want %s [%g, %g]", id, n, value, min, max)
				}
			}
			track := presentedNode(h, "slider")
			box, fill := track.bounds, track.children[0].bounds
			if (!rtl && fill.X != box.X) || (rtl && fill.X+fill.Width != box.X+box.Width) {
				t.Fatalf("slider track %v, fill %v", box, fill)
			}
			at := func(id string, value float32) Point {
				b := presentedNode(h, id).bounds
				if rtl {
					value = 100 - value
				}
				return Point{b.X + sliderKnob/2 + 2*value, b.Center().Y}
			}
			p := at("slider", 45)
			h.ClickAt(p.X, p.Y)
			pressKeys(t, h, more, more, less, "up", "down")
			check("slider", "50", 0, 100)
			q := at("slider", 70)
			h.Drag(p.X, p.Y, q.X, q.Y)
			check("slider", "70", 0, 100)
			pressKeys(t, h, "home")
			check("slider", "0", 0, 100)
			pressKeys(t, h, "end")
			check("slider", "100", 0, 100)
			set("slider", "55")
			axAction(h, "slider", "increment")
			check("slider", "60", 0, 100)
			axAction(h, "slider", "decrement")
			check("slider", "55", 0, 100)

			p, q = at("range", 60), at("range", 75)
			h.Drag(p.X, p.Y, q.X, q.Y)
			if h.Focused() != "range/end" {
				t.Fatalf("drag focused %q", h.Focused())
			}
			check("range/end", "75", 20, 100)
			pressKeys(t, h, less, "home")
			check("range/end", "20", 20, 100)
			p, q = at("range", 20), at("range", 10)
			h.Drag(p.X, p.Y, q.X, q.Y)
			if h.Focused() != "range/start" {
				t.Fatalf("overlapping thumbs picked %q", h.Focused())
			}
			check("range/start", "10", 0, 20)
			set("range/end", "95")
			axAction(h, "range/start", "increment")
			check("range/start", "15", 0, 95)
			axAction(h, "range/start", "decrement")
			check("range/start", "10", 0, 95)

			first, second := presentedNode(h, "split/first").bounds, presentedNode(h, "split/second").bounds
			if (first.X > second.X) != rtl {
				t.Fatalf("split pane order: %v, %v", first, second)
			}
			const divider = "split/first-divider"
			h.Focus(divider)
			pressKeys(t, h, more)
			if pane != 90 {
				t.Fatalf("divider key width %g, want 90", pane)
			}
			p = presentedNode(h, divider).bounds.Center()
			dx := float32(20)
			if rtl {
				dx = -dx
			}
			h.Drag(p.X, p.Y, p.X+dx, p.Y)
			if pane != 110 {
				t.Fatalf("divider drag width %g, want 110", pane)
			}
			set(divider, "100")
			axAction(h, divider, "increment")
			if pane != 110 {
				t.Fatalf("divider AX increase width %g", pane)
			}
			axAction(h, divider, "decrement")
			if n := h.Find(divider); pane != 100 || n.Value != "100" || n.Min == nil || *n.Min != 40 {
				t.Fatalf("divider semantics %+v, width %g", n, pane)
			}
			noErrors(t, h)
		})
	}
}

func controlDirection(rtl bool) (LayoutDirection, string, string) {
	if rtl {
		return LayoutDirectionRightToLeft, "left", "right"
	}
	return LayoutDirectionLeftToRight, "right", "left"
}

func directionName(rtl bool) string {
	if rtl {
		return "RTL"
	}
	return "LTR"
}

func TestDirectionalRadioSegmentedTabs(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, next, prev := controlDirection(rtl)
			radio, segment, tab := 0, "a", "a"
			root := newView(func(*Cx) Element {
				return Div().Column().Child(
					RadioGroup("radio", radio).Row().
						OnSelect(func(_ *Cx, value int) { radio = value }).
						Child(
							Radio("a", 0).Text("A"),
							Radio("b", 1).Text("B"),
							Radio("c", 2).Text("C")),
					Segmented("segment", segment).Option("a", "A").Option("b", "B").Option("c", "C").
						OnSelect(func(_ *Cx, key string) { segment = key }),
					Tabs("tabs", tab).Width(85).Tab("a", "First").Tab("b", "Second").Tab("c", "Last").
						OnSelect(func(_ *Cx, id string) { tab = id }))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 150, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()
			must(t, h.Click("radio/a"))
			pressKeys(t, h, next, "down")
			if n := h.Find("radio/c"); radio != 2 || h.Focused() != n.ID || n.Checked == nil || !*n.Checked {
				t.Fatalf("radio selection %d, node %+v", radio, n)
			}
			pressKeys(t, h, prev, "up")
			if radio != 0 {
				t.Fatalf("radio returned to %d", radio)
			}
			h.Focus(h.Find("segment").Children[0].ID)
			pressKeys(t, h, next, "down")
			if segment != "c" {
				t.Fatalf("segmented selection %s", segment)
			}
			pressKeys(t, h, prev, "up")
			if segment != "a" {
				t.Fatalf("segmented returned to %s", segment)
			}
			h.Focus("tabs")
			pressKeys(t, h, prev)
			if tab != "c" || !h.Find("tabs/c").Selected {
				t.Fatalf("tabs did not wrap to c: %s", tab)
			}
			pressKeys(t, h, next)
			if tab != "a" {
				t.Fatalf("tabs did not wrap to a: %s", tab)
			}
			pressKeys(t, h, "end")
			other, _, _ := controlDirection(!rtl)
			h.Run(func(*App) { h.Window().SetLayoutDirection(other) })
			h.Settle()
			bar, selected := windowBoundsOf(h, "tabs"), windowBoundsOf(h, "tabs/c")
			if tab != "c" || h.Focused() != "tabs" || selected.Intersect(bar) != selected {
				t.Fatalf("change direction and reveal: selected %s %v, bar %v focus %q", tab, selected, bar, h.Focused())
			}
			must(t, h.Press("home"))
			if tab != "a" {
				t.Fatalf("Home selected %s", tab)
			}
			noErrors(t, h)
		})
	}
}

func TestDirectionalProgressAndSwitch(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, _, _ := controlDirection(rtl)
			checked := false
			root := newView(func(*Cx) Element {
				return Div().Column().Child(
					Checkbox("switch", checked).Switch().OnToggle(func(_ *Cx, v bool) { checked = v }),
					ProgressBar(.25).ID("progress").Width(100), ProgressBar(0).Indeterminate().ID("busy").Width(100),
					Spinner().ID("spinner"))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 250, Height: 150, LayoutDirection: dir, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			track := presentedNode(h, "switch").children[0].contentBox()
			start := quadOf(t, h, White).Bounds.X
			if (start > track.X) != rtl {
				t.Fatalf("off knob X=%g, content %v", start, track)
			}
			h.Focus("switch")
			must(t, h.Press("space"))
			h.Advance(time.Second)
			end := quadOf(t, h, White).Bounds.X
			if (end < start) != rtl || !checked || h.Find("switch").Checked == nil || !*h.Find("switch").Checked {
				t.Fatalf("on knob X=%g from %g, checked=%t", end, start, checked)
			}
			must(t, h.Click("switch"))
			if checked {
				t.Fatal("pointer did not turn the switch off")
			}
			progress := presentedNode(h, "progress")
			fill := progress.children[0].bounds
			if fill.Width != 25 || (fill.X > progress.bounds.X) != rtl || h.Find("progress").Value != "0.25" {
				t.Fatalf("progress %v, fill %v, value %s", progress.bounds, fill, h.Find("progress").Value)
			}
			h.do(func() {
				f := h.w.presented
				busy := f.byID.get("busy")
				b := builder{w: h.w, scale: 1, now: time.Unix(0, int64(progressSweep/4))}
				parts := b.indicatorParts(busy, nil)
				if len(parts) != 1 || (parts[0].box.Center().X > busy.bounds.Center().X) != rtl {
					t.Errorf("sweep: %v, track %v", parts, busy.bounds)
				}
				spinner := f.byID.get("spinner")
				parts = b.indicatorParts(spinner, nil)
				if parts[2].color.A <= parts[1].color.A || parts[2].box.Center().X <= parts[1].box.Center().X {
					t.Errorf("spinner phase no longer goes clockwise: %v", parts)
				}
			})
			noErrors(t, h)
		})
	}
}

func TestDirectionalIconSceneAndMemo(t *testing.T) {
	mirror := false
	tick := 0
	root := newView(func(*Cx) Element {
		icon := Icon(IconChevronRight).ID("explicit").Label("Custom").RotationEffect(.2)
		if mirror {
			icon.MirrorInRightToLeft()
		}
		return Div().Column().Gap(4).Child(
			Text(strconv.Itoa(tick)).ID("tick"),
			Div().ID("icons").Row().Gap(6).Child(
				Icon(IconChevronLeft).ID("left"), Icon(IconChevronRight).ID("right"),
				Icon(IconChevronForward).ID("forward"), Icon(IconChevronBackward).ID("backward"),
				Icon(IconChevronForward).ID("once").MirrorInRightToLeft(),
				Icon(IconArrowLeft).ID("arrow-left"), Icon(IconArrowRight).ID("arrow-right"),
				Icon(IconArrowForward).ID("arrow-forward"), Icon(IconArrowBackward).ID("arrow-backward"),
				Icon(IconArrowForward).ID("arrow-once").MirrorInRightToLeft(),
				icon))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 120, verifyIncremental: true})
	defer h.Close()
	check := func(rtl bool, wantMirror bool) {
		t.Helper()
		h.do(func() {
			f := h.w.presented
			var keys []scene.GlyphKey
			for _, g := range f.scene.Glyphs {
				if g.Key.Face == text.IconFace {
					keys = append(keys, g.Key)
				}
			}
			sz := LightTheme().FontSize
			want := []scene.GlyphKey{
				text.IconGlyphKey(text.IconChevronLeft, sz, false),
				text.IconGlyphKey(text.IconChevronRight, sz, false),
				text.IconGlyphKey(text.IconChevronRight, sz, rtl),
				text.IconGlyphKey(text.IconChevronLeft, sz, rtl),
				text.IconGlyphKey(text.IconChevronRight, sz, rtl),
				text.IconGlyphKey(text.IconArrowLeft, sz, false),
				text.IconGlyphKey(text.IconArrowRight, sz, false),
				text.IconGlyphKey(text.IconArrowRight, sz, rtl),
				text.IconGlyphKey(text.IconArrowLeft, sz, rtl),
				text.IconGlyphKey(text.IconArrowRight, sz, rtl),
				text.IconGlyphKey(text.IconChevronRight, sz, wantMirror),
			}
			if len(keys) != len(want) {
				t.Errorf("glyph keys (%d): %v, want %d", len(keys), keys, len(want))
				return
			}
			for i := range keys {
				if keys[i].Face != want[i].Face || keys[i].Glyph != want[i].Glyph || keys[i].Size != want[i].Size {
					t.Errorf("glyph %d key %+v, want %+v", i, keys[i], want[i])
				}
			}
		})
	}
	check(false, false)
	// Unrelated sibling update in LTR reuses the memoized icons subtree.
	ltrNode := presentedNode(h, "icons")
	update(h, root, func() { tick++ })
	if got := presentedNode(h, "icons"); got != ltrNode {
		t.Error("LTR icons subtree was not reused by element memoization")
	}
	check(false, false)

	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	h.Settle()
	check(true, false)
	// Unrelated sibling update in RTL reuses the memoized RTL icons subtree.
	rtlNode := presentedNode(h, "icons")
	if rtlNode == ltrNode {
		t.Error("RTL direction switch did not rebuild icons subtree")
	}
	update(h, root, func() { tick++ })
	if got := presentedNode(h, "icons"); got != rtlNode {
		t.Error("RTL icons subtree was not reused by element memoization")
	}
	check(true, false)

	before := h.Find("icons/explicit")
	update(h, root, func() { mirror = true })
	check(true, true)
	after := h.Find("icons/explicit")
	if before.Bounds != after.Bounds || before.Label != after.Label {
		t.Fatalf("mirroring changed the icon box or label: %+v, %+v", before, after)
	}
	noErrors(t, h)
}

func TestDirectionalTree(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, enter, back := controlDirection(rtl)
			v := newTreeView()
			h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 300, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()
			const root = "root/tree/"
			must(t, h.Click(root+"docs"))
			pressKeys(t, h, enter)
			docs := h.Find(root + "docs")
			if docs.Expanded == nil || !*docs.Expanded || v.selected != "docs" {
				t.Fatalf("expanded row %+v, selected %s", docs, v.selected)
			}
			parent := presentedNode(h, root+"docs/disclosure").bounds
			child := presentedNode(h, root+"a.md/disclosure").bounds
			if (child.X < parent.X) != rtl || max(child.X-parent.X, parent.X-child.X) != treeIndent {
				t.Fatalf("indent from %v to %v", parent, child)
			}
			pressKeys(t, h, enter)
			if v.selected != "a.md" || *h.Find(root + "a.md").Index != 1 {
				t.Fatalf("descend selected %s", v.selected)
			}
			pressKeys(t, h, back, back)
			if v.selected != "docs" || *h.Find(root + "docs").Expanded {
				t.Fatalf("back selected %s, expanded %+v", v.selected, v.expanded)
			}
			p := presentedNode(h, root+"docs/disclosure").bounds.Center()
			h.ClickAt(p.X, p.Y)
			if !*h.Find(root + "docs").Expanded {
				t.Fatal("disclosure click did not expand")
			}
			client := hello(t, h, agent.CapInteract)
			_, err := client.Act(agent.ActParams{Rev: h.Rev(), Target: root + "docs", Op: agent.OpCollapse})
			must(t, err)
			axAction(h, root+"docs", "expand")
			if !*h.Find(root + "docs").Expanded {
				t.Fatal("AX expand did not expand")
			}
			noErrors(t, h)
		})
	}
}

func TestDirectionalTableScrollAndResize(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, away, toward := controlDirection(rtl)
			width := float32(100)
			resized, sorted, picked := "", "", -1
			items := []string{"zero", "one", "two"}
			model := Slice(items, func(s string) string { return s })
			root := newView(func(*Cx) Element {
				value := func(s string) string { return s }
				return Table("table", model, TextCol("first", "First", value).Width(width).Sortable(),
					TextCol("second", "Second", value).Width(100), TextCol("third", "Third", value).Width(100)).
					Width(190).Height(130).RowHeight(25).Selected(picked).OnSelect(func(_ *Cx, i int) { picked = i }).
					OnSort(func(_ *Cx, sorts []TableSort) {
						if len(sorts) > 0 {
							sorted = sorts[0].ColumnID
						}
					}).
					OnColumnResize(func(_ *Cx, colID string, w float32) { resized, width = colID, w })
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 150, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()
			const rows, header = "table/rows", "table/header/first"
			info := func() ScrollInfo { return presentedNode(h, "table").scrollInfo(1) }
			h.Focus(rows)
			x1 := float32(40)
			if rtl {
				x1 = -40
			}
			must(t, h.Press(away))
			if got := info(); got.X != x1 {
				t.Fatalf("first scroll step %+v", got)
			}
			pressKeys(t, h, away, away, away, away)
			if got := info(); (!rtl && (got.X != got.MaxX || got.MinX != 0)) ||
				(rtl && (got.X != got.MinX || got.MaxX != 0)) || got.MaxX-got.MinX < 100 {
				t.Fatalf("clamp away: %+v", got)
			}
			pressKeys(t, h, toward, toward, toward, toward, toward)
			if got := info(); got.X != 0 || h.Focused() != rows {
				t.Fatalf("return to start: %+v, focus %s", got, h.Focused())
			}
			col, handle := presentedNode(h, header).bounds, presentedNode(h, header+"/resize").bounds
			if (!rtl && handle.X+handle.Width != col.X+col.Width) || (rtl && handle.X != col.X) {
				t.Fatalf("handle %v, column %v", handle, col)
			}
			must(t, h.Click(header))
			p := handle.Center()
			h.Drag(p.X, p.Y, p.X+x1/2, p.Y)
			if width != 120 || resized != "first" || sorted != "first" {
				t.Fatalf("resize/sort: width %g, column %q, sort %q", width, resized, sorted)
			}
			const row = rows + "/one"
			must(t, h.Click(row+"/first"))
			if got := h.Find(row); picked != 1 || !got.Selected || got.Index == nil || *got.Index != 1 {
				t.Fatalf("model row selection %d, node %+v", picked, got)
			}
			noErrors(t, h)
		})
	}
}

func TestTabsRevealAfterStateDirectionChange(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Tabs("tabs", "c").Width(85).Tab("a", "First").Tab("b", "Second").Tab("c", "Last").
			FocusStyle(func(s *Style) { s.LayoutDirection(LayoutDirectionRightToLeft) })
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100,
		LayoutDirection: LayoutDirectionLeftToRight, verifyIncremental: true})
	defer h.Close()
	h.Focus("tabs")
	bar, selected := presentedNode(h, "tabs"), windowBoundsOf(h, "tabs/c")
	if bar.ts.layoutDirection != LayoutDirectionRightToLeft || bar.scroll.X >= 0 ||
		selected.Intersect(bar.bounds) != selected {
		t.Fatalf("state style direction is %v, scroll %v, selected %v in %v", bar.ts.layoutDirection, bar.scroll, selected, bar.bounds)
	}
	noErrors(t, h)
}
