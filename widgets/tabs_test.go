package widgets_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestTabsSelectionPanelCloseRovingAndReorder(t *testing.T) {
	t.Parallel()

	order := core.NewState("a,b,c")
	selected := core.NewState("a")
	var closed []string
	var reorders []string

	strs := widgets.NewStrings(widgets.Strings{
		CloseTab: func(title string) string { return "Shut " + title },
		MovedItemAnnouncement: func(label string, pos, total int) string {
			return label + " -> " + string(rune('0'+pos)) + "/" + string(rune('0'+total))
		},
	})

	tabsRef := core.NewRef()
	tabsGK := core.NewGlobalKey()
	h := dev.NewHeadless(
		widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
			keys := strings.Split(order.Get(cx), ",")
			tabs := widgets.Tabs(selected.Get(cx)).
				ID("tabs-main").
				ScopeID("tm").
				Key("tk").
				GlobalKey(tabsGK).
				Ref(tabsRef).
				Private().
				Label("Open docs").
				TabStyle(core.PartStyle{Selected: core.NewStyle().Bold().Build()}).
				TabCloseStyle(core.PartStyle{Base: core.NewStyle().Opacity(0.8).Build()}).
				IndicatorPosition(widgets.TabIndicatorTop).
				IndicatorThickness(3).
				IndicatorColor(core.ColorAccent).
				IndicatorWidth(widgets.TabIndicatorContentWidth).
				IndicatorRadius(1).
				Paint(core.PaintBindings{}).
				Style(core.NewStyle().Width(420).Height(160).Build()).
				OnSelect(func(_ *core.Cx, key string) { selected.Set(key) }).
				OnClose(func(_ *core.Cx, key string) { closed = append(closed, key) }).
				OnReorder(func(_ *core.Cx, key string, to int) {
					reorders = append(reorders, key+":"+string(rune('0'+to)))
					cur := strings.Split(order.Peek(), ",")
					from := slices.Index(cur, key)
					if from >= 0 && to >= 0 && to < len(cur) {
						cur = slices.Delete(cur, from, from+1)
						cur = slices.Insert(cur, to, key)
						order.Set(strings.Join(cur, ","))
					}
				})
			for _, k := range keys {
				te := widgets.Tab(k, strings.ToUpper(k)).
					ID("tab-" + k).
					Panel(core.Text("Panel " + strings.ToUpper(k)))
				if k == "a" {
					te.Icon(core.Div().Style(core.NewStyle().Width(10).Height(10).Build())).Pinned(true)
				}
				if k == "c" {
					te.Closable(false)
				}
				tabs.Add(te)
			}
			tabs.Add(widgets.Tab("dis", "Disabled").ID("tab-dis").Disabled(true))
			return tabs.Element()
		})),
		dev.WithSize(460, 200),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Verify RoleTabList, RoleTab, RoleTabPanel, and localized CloseTab button label.
	sem := h.SemanticTree()
	var sawList, sawPanel, sawClose bool
	var walk func(n core.SemNode)
	walk = func(n core.SemNode) {
		switch n.Role() {
		case core.RoleTabList:
			sawList = true
		case core.RoleTabPanel:
			sawPanel = n.Label() == "A"
		case core.RoleButton:
			if n.Label() == "Shut A" {
				sawClose = true
			}
		}
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(sem.Root())
	if !sawList || !sawPanel || !sawClose {
		t.Fatalf("semantics list=%v panel=%v close=%v", sawList, sawPanel, sawClose)
	}

	// Tab focuses active tab "a"; ArrowRight selects "b".
	h.Press(core.KeyTab)
	h.Press(core.KeyRight)
	h.Frame()
	if selected.Peek() != "b" {
		t.Fatalf("after Right selected = %q, want 'b'", selected.Peek())
	}

	// Alt+Left from unpinned "b" toward pinned "a" must be blocked by pinned boundary.
	h.Press(core.KeyLeft, core.ModifierAlt)
	h.Frame()
	if len(reorders) != 0 {
		t.Fatalf("pinned boundary violated: %v", reorders)
	}

	// Alt+Right moves "b" to index 2 and emits polite announcement.
	h.ClearAnnouncements()
	h.Press(core.KeyRight, core.ModifierAlt)
	h.Frame()
	if order.Peek() != "a,c,b" || !slices.Equal(reorders, []string{"b:2"}) {
		t.Fatalf("after Alt+Right order=%q reorders=%v", order.Peek(), reorders)
	}
	anns := h.Announcements()
	if len(anns) != 1 || anns[0].Text != "B -> 3/4" || anns[0].Politeness != core.LivePolite {
		t.Fatalf("announcements = %+v, want 'B -> 3/4' polite", anns)
	}

	// Delete closes selected closable tab "b".
	h.Press(core.KeyDelete)
	h.Frame()
	if !slices.Equal(closed, []string{"b"}) {
		t.Fatalf("after Delete closed = %v, want [b]", closed)
	}

	// Middle click on tab "a" closes "a".
	info, ok := h.Find("tm/tab-a")
	if !ok {
		t.Fatal("tm/tab-a not found")
	}
	rect := info.Bounds()
	pt := core.Point{X: rect.X + 12, Y: rect.Y + rect.Height/2}
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
		Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle, Position: pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
		Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsNone, Position: pt,
	})
	h.Frame()
	if !slices.Equal(closed, []string{"b", "a"}) {
		t.Fatalf("after middle click closed = %v, want [b a]", closed)
	}

	// Remove tab "b" from order to exercise pruneTabRefs and close button cleanup.
	order.Set("a,c")
	selected.Set("a")
	h.Frame()

	var nilTab *widgets.TabElement
	var nilTabs *widgets.TabsElement
	if nilTab.ID("x").Icon(nil).Content(nil).Panel(nil).Disabled(true).Closable(false).Pinned(true).Tooltip("t") != nil {
		t.Fatal("nil TabElement must stay nil")
	}
	if nilTabs.Tab("a", "A").Add(nil).OnSelect(nil).OnClose(nil).OnReorder(nil).MiddleClickClose(false).
		Vertical().Overflow(widgets.TabOverflowMenu).Disabled(true).Label("l").TabStyle(core.PartStyle{}).
		TabCloseStyle(core.PartStyle{}).IndicatorPosition(widgets.TabIndicatorStart).IndicatorThickness(1).
		IndicatorColor(core.ColorAccent).IndicatorWidth(widgets.TabIndicatorFullWidth).IndicatorRadius(1).
		IndicatorHidden(true).Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").
		Key("k").GlobalKey(core.NewGlobalKey()).Element() != nil {
		t.Fatal("nil TabsElement must stay nil")
	}
}

func TestTabsOverflowMenusBindVerticalAndRTL(t *testing.T) {
	t.Parallel()

	t.Run("overflow_scroll_menu_controlled", func(t *testing.T) {
		t.Parallel()
		selected := core.NewState("t1")
		strs := widgets.NewStrings(widgets.Strings{AllTabs: "Every tab"})
		h := dev.NewHeadless(
			widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs(selected.Get(cx)).
					ID("tabs-sm").
					OnSelect(func(_ *core.Cx, k string) { selected.Set(k) }).
					Overflow(widgets.TabOverflowScrollMenu).
					IndicatorHidden(true).
					Style(core.NewStyle().Width(180).Build())
				for _, k := range []string{"t1", "t2", "t3", "t4", "t5"} {
					tb.Tab(k, "TabLongName-"+k)
				}
				return tb.Element()
			})),
			dev.WithSize(200, 220),
		)
		defer h.Close()
		h.Frame()

		// Find "Every tab" trigger button in semantic tree and click its center.
		var trigNode core.SemNode
		var findTrig func(n core.SemNode)
		findTrig = func(n core.SemNode) {
			if n.Role() == core.RoleButton && n.Label() == "Every tab" {
				trigNode = n
			}
			for i := range n.ChildCount() {
				findTrig(n.Child(i))
			}
		}
		findTrig(h.SemanticTree().Root())
		if !trigNode.Valid() {
			t.Fatal("expected overflow 'Every tab' trigger button")
		}
		h.ClickAt(trigNode.Bounds().Center())
		h.Frame()

		var t4Item core.SemNode
		var findItem func(n core.SemNode)
		findItem = func(n core.SemNode) {
			if n.Role() == core.RoleMenuItemCheckbox && n.Label() == "TabLongName-t4" {
				t4Item = n
			}
			for i := range n.ChildCount() {
				findItem(n.Child(i))
			}
		}
		findItem(h.SemanticTree().Root())
		if !t4Item.Valid() {
			t.Fatalf("expected RoleMenuItemCheckbox for TabLongName-t4 in overlay menu; tree=%s", h.SemanticTree().Root().String())
		}
		h.ClickAt(t4Item.Bounds().Center())
		h.Frame()
		if selected.Peek() != "t4" {
			t.Fatalf("after picking from scroll menu selected = %q, want 't4'", selected.Peek())
		}

		// Reopen and dismiss via Escape; menu closes cleanly.
		h.ClickAt(trigNode.Bounds().Center())
		h.Frame()
		h.Press(core.KeyEscape)
		h.Frame()
		t4Item = core.SemNode{}
		findItem(h.SemanticTree().Root())
		if t4Item.Valid() {
			t.Fatal("expected Escape to dismiss overflow scroll menu")
		}
	})

	t.Run("overflow_row_menu_collapses_and_promotes_selected", func(t *testing.T) {
		t.Parallel()
		selected := core.NewState("t1")
		strs := widgets.NewStrings(widgets.Strings{MoreTabs: "Extra tabs"})
		h := dev.NewHeadless(
			widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs(selected.Get(cx)).
					ID("tabs-om").
					Overflow(widgets.TabOverflowMenu).
					OnSelect(func(_ *core.Cx, k string) { selected.Set(k) }).
					Style(core.NewStyle().Width(200).Build())
				for _, k := range []string{"t1", "t2", "t3", "t4"} {
					tb.Add(widgets.Tab(k, "LongTab-"+k).Content(core.Text("LongTab-" + k)))
				}
				return tb.Element()
			})),
			dev.WithSize(220, 240),
		)
		defer h.Close()
		h.Frame()

		var trig core.SemNode
		var findTrig func(n core.SemNode)
		findTrig = func(n core.SemNode) {
			if n.Role() == core.RoleButton && n.Label() == "Extra tabs" {
				trig = n
			}
			for i := range n.ChildCount() {
				findTrig(n.Child(i))
			}
		}
		findTrig(h.SemanticTree().Root())
		if !trig.Valid() {
			t.Fatal("expected 'Extra tabs' overflow trigger button")
		}
		h.ClickAt(trig.Bounds().Center())
		h.Frame()

		var hiddenItem core.SemNode
		var menuLabel string
		var findCollapsed func(n core.SemNode)
		findCollapsed = func(n core.SemNode) {
			if n.Role() == core.RoleMenu {
				menuLabel = n.Label()
			}
			if n.Role() == core.RoleMenuItem && n.Label() == "LongTab-t4" {
				hiddenItem = n
			}
			for i := range n.ChildCount() {
				findCollapsed(n.Child(i))
			}
		}
		findCollapsed(h.SemanticTree().Root())
		if menuLabel != "Extra tabs" {
			t.Fatalf("TabOverflowMenu menu label = %q, want 'Extra tabs'", menuLabel)
		}
		if !hiddenItem.Valid() {
			t.Fatalf("expected collapsed tab LongTab-t4 inside overflow menu; tree=%s", h.SemanticTree().Root().String())
		}
		h.ClickAt(hiddenItem.Bounds().Center())
		h.Frame()
		if selected.Peek() != "t4" {
			t.Fatalf("after picking collapsed tab selected = %q, want 't4'", selected.Peek())
		}
	})

	t.Run("vertical_and_rtl_navigation", func(t *testing.T) {
		t.Parallel()
		sel := core.NewState("a")
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Tabs(sel.Get(cx)).
					Vertical().
					IndicatorPosition(widgets.TabIndicatorStart).
					MiddleClickClose(false).
					OnSelect(func(_ *core.Cx, k string) { sel.Set(k) }).
					Tab("a", "A").Tab("b", "B").
					Element()
			}),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithSize(200, 160),
		)
		defer h.Close()

		h.Press(core.KeyTab)
		h.Press(core.KeyDown)
		h.Frame()
		if sel.Peek() != "b" {
			t.Fatalf("vertical KeyDown selected = %q, want 'b'", sel.Peek())
		}
	})

	t.Run("r1_p0_4_tab_bar_height_with_panel_not_50_50", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.Tabs("a").
				ID("tabs-h").
				Label("Docs").
				Style(core.NewStyle().Width(320).Height(300).Build()).
				Add(
					widgets.Tab("a", "A").Panel(core.Text("Panel A")),
					widgets.Tab("b", "B").Panel(core.Text("Panel B")),
				).Element(),
			dev.WithSize(360, 320),
		)
		defer h.Close()
		var listH, panelH float32
		var walk func(n core.SemNode)
		walk = func(n core.SemNode) {
			if n.Role() == core.RoleTabList {
				listH = n.Bounds().Height
			}
			if n.Role() == core.RoleTabPanel {
				panelH = n.Bounds().Height
			}
			for i := range n.ChildCount() {
				walk(n.Child(i))
			}
		}
		walk(h.SemanticTree().Root())
		if listH <= 0 || listH > 60 || panelH < 200 {
			t.Fatalf("unexpected 50/50 split: tablist height=%v panel height=%v", listH, panelH)
		}
	})

	t.Run("r1_p0_2_duplicate_tab_keys_no_panic_and_panel_state_isolation", func(t *testing.T) {
		t.Parallel()
		selected := core.NewState("a")
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				makePanel := func() core.Element {
					return core.Mount(func(*core.InitContext) *panelCounterComp {
						return &panelCounterComp{count: core.NewState(0)}
					})
				}
				return widgets.Tabs(selected.Get(cx)).
					OnSelect(func(_ *core.Cx, k string) { selected.Set(k) }).
					Add(
						widgets.Tab("a", "A1").Panel(makePanel()),
						widgets.Tab("a", "A2"),
						widgets.Tab("b", "B").Panel(makePanel()),
					).
					Style(core.NewStyle().Width(300).Height(180).Build()).
					Element()
			}),
			dev.WithSize(320, 200),
		)
		defer h.Close()

		// Increment counter in panel A, switch to B, verify counter starts at 0.
		if _, ok := h.Find("panel-inc"); !ok {
			t.Fatalf("panel-inc not found in semantic tree: %s", h.SemanticTree().Root().String())
		}
		if err := h.Click("panel-inc"); err != nil {
			t.Fatalf("click panel-inc: %v", err)
		}
		h.Frame()
		selected.Set("b")
		h.Frame()
		btn, ok := h.Find("panel-inc")
		if !ok || btn.Label() != "0" {
			t.Fatalf("panel B leaked panel A state: ok=%v label=%q, want '0'", ok, btn.Label())
		}
	})

	t.Run("r1_p1_5_overflow_menu_toggle_preserves_tab_bar_focus", func(t *testing.T) {
		t.Parallel()
		strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More"})
		h := dev.NewHeadless(
			widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs("t1").
					Overflow(widgets.TabOverflowMenu).
					Style(core.NewStyle().Width(180).Build())
				for _, k := range []string{"t1", "t2", "t3", "t4"} {
					tb.Add(widgets.Tab(k, "LongTab-"+k).ID("ot-" + k))
				}
				return tb.Element()
			})),
			dev.WithSize(200, 220),
		)
		defer h.Close()
		h.Frame()
		t1, ok := h.Find("ot-t1")
		if !ok {
			t.Fatal("ot-t1 not found")
		}
		var trig core.SemNode
		var findTrig func(n core.SemNode)
		findTrig = func(n core.SemNode) {
			if n.Role() == core.RoleButton && n.Label() == "More" {
				trig = n
			}
			for i := range n.ChildCount() {
				findTrig(n.Child(i))
			}
		}
		findTrig(h.SemanticTree().Root())
		if !trig.Valid() {
			t.Fatal("More trigger not found")
		}
		// Open and Escape-dismiss overflow menu; tab node identity must stay identical.
		h.ClickAt(trig.Bounds().Center())
		h.Frame()
		h.Press(core.KeyEscape)
		h.Frame()
		t1After, ok := h.Find("ot-t1")
		if !ok || t1After.NodeID() != t1.NodeID() {
			t.Fatalf("overflow menu toggle remounted tab bar: before=%v after=%v", t1.NodeID(), t1After.NodeID())
		}
	})

	t.Run("r1_p2_focused_tab_delete_and_vertical_panel_width", func(t *testing.T) {
		t.Parallel()
		var closed []string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Tabs("a").
					Vertical().
					OnClose(func(_ *core.Cx, k string) { closed = append(closed, k) }).
					Style(core.NewStyle().Width(360).Height(220).Build()).
					Add(
						widgets.Tab("a", "Alpha").ID("va").Panel(core.Text("PA")),
						widgets.Tab("b", "Beta").ID("vb").Panel(core.Text("PB")),
					).Element()
			}),
			dev.WithSize(400, 240),
		)
		defer h.Close()
		var listW, panelW float32
		var walk func(n core.SemNode)
		walk = func(n core.SemNode) {
			if n.Role() == core.RoleTabList {
				listW = n.Bounds().Width
			}
			if n.Role() == core.RoleTabPanel {
				panelW = n.Bounds().Width
			}
			for i := range n.ChildCount() {
				walk(n.Child(i))
			}
		}
		walk(h.SemanticTree().Root())
		if listW <= 0 || listW > 140 || panelW < 200 {
			t.Fatalf("vertical tabs 50/50 split: tablist width=%v panel width=%v", listW, panelW)
		}
		// Focus unselected tab "b" directly and press Delete -> closes "b", not "a".
		vb, ok := h.Find("vb")
		if !ok {
			t.Fatal("vb not found")
		}
		h.Focus(vb.NodeID())
		h.Frame()
		h.Press(core.KeyDelete)
		h.Frame()
		if !slices.Equal(closed, []string{"b"}) {
			t.Fatalf("Delete on focused tab closed %v, want [b]", closed)
		}
	})
}

type panelCounterComp struct {
	count *core.State[int]
}

func (p *panelCounterComp) Build(cx *core.Cx) core.Element {
	v := p.count.Get(cx)
	label := string(rune('0' + v))
	return widgets.Button(label).ID("panel-inc").OnClick(func(*core.Cx) {
		p.count.Set(p.count.Peek() + 1)
	}).Element()
}
