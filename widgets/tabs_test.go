package widgets_test

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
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
			sawPanel = n.Label() == "A" && n.LabelledByIDCount() == 1 && n.LabelledByID(0) == "tm/tab-a"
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
	if nilTab.ID("x").Icon(nil).Content(nil).Panel(nil).Disabled(true).Closable(false).Pinned(true) != nil {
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

func TestTabsR6AltReorderDisabledNeighbor(t *testing.T) {
	t.Parallel()

	order := core.NewState("a,b,c")
	var reorders []string
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			tb := widgets.Tabs("a").OnReorder(func(_ *core.Cx, key string, to int) {
				reorders = append(reorders, fmt.Sprintf("%s:%d", key, to))
				keys := strings.Split(order.Peek(), ",")
				from := slices.Index(keys, key)
				keys = slices.Delete(keys, from, from+1)
				keys = slices.Insert(keys, to, key)
				order.Set(strings.Join(keys, ","))
			})
			for key := range strings.SplitSeq(order.Get(cx), ",") {
				tab := widgets.Tab(key, strings.ToUpper(key)).ID("disabled-reorder-" + key)
				if key == "b" {
					tab.Disabled(true)
				}
				tb.Add(tab)
			}
			return tb.Element()
		}),
		dev.WithSize(400, 120),
	)
	defer h.Close()
	h.Settle()

	h.Press(core.KeyTab)
	h.Press(core.KeyRight, core.ModifierAlt)
	h.Settle()
	tabC, _ := h.Find("disabled-reorder-c")
	h.Focus(tabC.NodeID())
	h.Press(core.KeyLeft, core.ModifierAlt)
	h.Settle()
	if order.Peek() != "a,b,c" || len(reorders) != 0 {
		t.Fatalf("disabled neighbor reorder escaped: order=%q events=%v", order.Peek(), reorders)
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

	t.Run("r2_scroll_menu_auto_scrolls_selected_and_disabled_selected", func(t *testing.T) {
		t.Parallel()
		for _, disSelected := range []bool{false, true} {
			name := "enabled"
			if disSelected {
				name = "disabled"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				strs := widgets.NewStrings(widgets.Strings{AllTabs: "All"})
				h := dev.NewHeadless(
					widgets.WithStrings(strs, core.Func(func(_ *core.Cx) core.Element {
						tb := widgets.Tabs("t18").
							Overflow(widgets.TabOverflowScrollMenu).
							Style(core.NewStyle().Width(200).Build())
						for i := range 20 {
							key := fmt.Sprintf("t%d", i)
							tab := widgets.Tab(key, fmt.Sprintf("TabItem-%02d", i))
							if i == 18 && disSelected {
								tab.Disabled(true)
							}
							tb.Add(tab)
						}
						return tb.Element()
					})),
					dev.WithSize(240, 420),
					dev.WithVerifyIncremental(true),
				)
				defer h.Close()
				h.Settle()

				var trig core.SemNode
				var findTrig func(n core.SemNode)
				findTrig = func(n core.SemNode) {
					if n.Role() == core.RoleButton && n.Label() == "All" {
						trig = n
					}
					for i := range n.ChildCount() {
						findTrig(n.Child(i))
					}
				}
				findTrig(h.SemanticTree().Root())
				if !trig.Valid() {
					t.Fatal("All trigger button not found")
				}
				h.ClickAt(trig.Bounds().Center())
				h.Settle()

				var menuNode, targetNode core.SemNode
				var findMenu func(n core.SemNode)
				findMenu = func(n core.SemNode) {
					if n.Role() == core.RoleMenu {
						menuNode = n
					}
					if n.Role() == core.RoleMenuItemCheckbox && n.Label() == "TabItem-18" {
						targetNode = n
					}
					for i := range n.ChildCount() {
						findMenu(n.Child(i))
					}
				}
				findMenu(h.SemanticTree().Root())
				if !menuNode.Valid() || !targetNode.Valid() {
					t.Fatalf("menu/target missing: menu=%v target=%v", menuNode.Valid(), targetNode.Valid())
				}
				mb := menuNode.Bounds()
				var topLabel string
				var sawTargetInViewport bool
				nodeByID := make(map[core.NodeID]core.SemNode)
				parentByID := make(map[core.NodeID]core.NodeID)
				var indexTree func(n core.SemNode)
				indexTree = func(n core.SemNode) {
					nodeByID[n.NodeID()] = n
					for i := range n.ChildCount() {
						c := n.Child(i)
						parentByID[c.NodeID()] = n.NodeID()
						indexTree(c)
					}
				}
				indexTree(h.SemanticTree().Root())
				isInTarget := func(id core.NodeID) bool {
					for cur := id; cur.Valid(); cur = parentByID[cur] {
						if cur == targetNode.NodeID() {
							return true
						}
					}
					return false
				}
				if id, ok := h.HitTest(core.Point{X: mb.X + mb.Width/2, Y: mb.Y + 16}); ok {
					topLabel = nodeByID[id].Label()
				}
				// SemNode.Bounds reports unscrolled content coordinates, so verify scroll via HitTest across the menu viewport.
				var seenLabels []string
				for y := mb.Y + 4; y < mb.Y+mb.Height-2; y += 2 {
					id, ok := h.HitTest(core.Point{X: mb.X + mb.Width/2, Y: y})
					if !ok {
						continue
					}
					if isInTarget(id) {
						sawTargetInViewport = true
						break
					}
					if lbl := nodeByID[id].Label(); lbl != "" && (len(seenLabels) == 0 || seenLabels[len(seenLabels)-1] != lbl) {
						seenLabels = append(seenLabels, lbl)
					}
				}
				if topLabel == "TabItem-00" || !sawTargetInViewport {
					t.Fatalf("selected item TabItem-18 not scrolled into menu viewport: topLabel=%q sawTarget=%v seen=%v menu=%+v", topLabel, sawTargetInViewport, seenLabels, mb)
				}
			})
		}
	})

	t.Run("r2_disabled_bar_opacity_single_pass_and_panel_interactive", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []widgets.TabOverflowMode{widgets.TabOverflowMenu, widgets.TabOverflowScrollMenu} {
			name := "menu"
			if mode == widgets.TabOverflowScrollMenu {
				name = "scroll_menu"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				panelClicks := 0
				strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More", AllTabs: "All"})
				h := dev.NewHeadless(
					widgets.WithStrings(strs, core.Func(func(_ *core.Cx) core.Element {
						tb := widgets.Tabs("t1").
							ID("tabs-dis").
							Overflow(mode).
							Disabled(true).
							TabCloseStyle(core.PartStyle{Base: core.NewStyle().DisabledFunc(func(s *core.StyleBuilder) {
								s.Opacity(0.2)
							}).Build()}).
							OnClose(func(*core.Cx, string) {}).
							Style(core.NewStyle().Width(180).Height(160).Build())
						for _, k := range []string{"t1", "t2", "t3", "t4"} {
							tab := widgets.Tab(k, "LongTab-"+k).ID("dt-" + k)
							if k == "t1" {
								tab.Panel(widgets.Button("PanelAction").ID("panel-btn").OnClick(func(*core.Cx) {
									panelClicks++
								}).Element())
							}
							tb.Add(tab)
						}
						return tb.Element()
					})),
					dev.WithSize(220, 220),
				)
				defer h.Close()
				h.Settle()

				tabInfo, err := dev.Inspect(h, "dt-t1")
				if err != nil {
					t.Fatalf("Inspect dt-t1: %v", err)
				}
				if math.Abs(float64(tabInfo.Style.EffectiveOpacity-0.5)) > 0.01 {
					t.Fatalf("disabled tab EffectiveOpacity = %v, want 0.5", tabInfo.Style.EffectiveOpacity)
				}
				panelInfo, err := dev.Inspect(h, "panel-btn")
				if err != nil {
					t.Fatalf("Inspect panel-btn: %v", err)
				}
				if math.Abs(float64(panelInfo.Style.EffectiveOpacity-1.0)) > 0.01 {
					t.Fatalf("panel-btn EffectiveOpacity = %v, want 1.0", panelInfo.Style.EffectiveOpacity)
				}
				if err := h.Click("panel-btn"); err != nil {
					t.Fatalf("click panel-btn while tab bar disabled: %v", err)
				}
				if panelClicks != 1 {
					t.Fatalf("panelClicks = %d, want 1", panelClicks)
				}
			})
		}
	})

	t.Run("r2_mode_switch_content_isolation_more_key_cancel_and_repeat", func(t *testing.T) {
		t.Parallel()
		mode := core.NewState(widgets.TabOverflowScrollMenu)
		var closed []string
		var reordered []string
		contentClicks := 0
		strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More", AllTabs: "All"})
		cs := core.NewComponentStyles(core.ComponentStylesOptions{
			Tab: core.PartStyle{
				Base: core.NewStyle().HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDanger)
				}).Build(),
			},
		})
		h := dev.NewHeadless(
			core.WithComponentStyles(cs, widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs("t1").
					Overflow(mode.Get(cx)).
					OnClose(func(_ *core.Cx, k string) { closed = append(closed, k) }).
					OnReorder(func(_ *core.Cx, k string, to int) { reordered = append(reordered, fmt.Sprintf("%s:%d", k, to)) }).
					Style(core.NewStyle().Width(180).Build())
				tb.Add(
					widgets.Tab("t1", "LongTab-t1").ID("mt-t1").
						Content(widgets.Button("Inner").ID("inner-tab-btn").OnClick(func(*core.Cx) { contentClicks++ }).Element()).
						Panel(core.Text("Narrow panel")),
					widgets.Tab("t2", "LongTab-t2").ID("mt-t2"),
					widgets.Tab("t3", "LongTab-t3").ID("mt-t3"),
					widgets.Tab("t4", "LongTab-t4").ID("mt-t4"),
				)
				return tb.Element()
			}))),
			dev.WithSize(200, 220),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		h.Settle()

		// Tab.Content inner button must be hidden from semantics, focus, and pointer hits.
		if _, ok := h.Find("inner-tab-btn"); ok {
			t.Fatal("Tab.Content inner button leaked into semantic tree")
		}
		t1, ok := h.Find("mt-t1")
		if !ok {
			t.Fatal("mt-t1 not found")
		}
		h.ClickAt(t1.Bounds().Center())
		h.Frame()
		if contentClicks != 0 {
			t.Fatalf("Tab.Content inner button received %d clicks", contentClicks)
		}
		// Hovering selected tab must not leak Base.Hover danger background; verify paired with an unclipped unselected positive control.
		hHover := dev.NewHeadless(
			core.WithComponentStyles(cs, widgets.Tabs("t1").
				Style(core.NewStyle().Width(360).Build()).
				Add(
					widgets.Tab("t1", "Alpha").ID("hv-t1"),
					widgets.Tab("t2", "Beta").ID("hv-t2"),
				).Element()),
			dev.WithSize(400, 120),
		)
		defer hHover.Close()
		hHover.Settle()
		var wantDanger core.ResolvedColor
		hHover.Run(func(a *core.App) {
			wantDanger = core.ColorDanger.Resolve(a.Theme())
		})
		hv1, _ := hHover.Find("hv-t1")
		hv1Base, err := dev.Inspect(hHover, "hv-t1")
		if err != nil {
			t.Fatalf("Inspect hv-t1 baseline: %v", err)
		}
		if r1 := hv1.Bounds(); r1.X+r1.Width > 360 {
			t.Fatalf("hv-t1 unexpectedly clipped/overflowed: %+v", r1)
		}
		if _, hitOK := hHover.HitTest(hv1.Bounds().Center()); !hitOK {
			t.Fatal("hv-t1 center hit missed")
		}
		hHover.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Position: hv1.Bounds().Center(),
		})
		hHover.Frame()
		hv1Info, err := dev.Inspect(hHover, "hv-t1")
		if err != nil {
			t.Fatalf("Inspect hv-t1 hover: %v", err)
		}
		if hv1Info.Style.Background == wantDanger || hv1Info.Style.Background != hv1Base.Style.Background {
			t.Fatalf("selected tab leaked Base.Hover: hover=%+v base=%+v danger=%+v", hv1Info.Style.Background, hv1Base.Style.Background, wantDanger)
		}
		hv2, _ := hHover.Find("hv-t2")
		if r2 := hv2.Bounds(); r2.X+r2.Width > 360 {
			t.Fatalf("hv-t2 unexpectedly clipped/overflowed: %+v", r2)
		}
		if _, hitOK := hHover.HitTest(hv2.Bounds().Center()); !hitOK {
			t.Fatal("hv-t2 center hit missed")
		}
		hHover.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, Primary: true,
			Position: hv2.Bounds().Center(),
		})
		hHover.Frame()
		hv2Info, err := dev.Inspect(hHover, "hv-t2")
		if err != nil {
			t.Fatalf("Inspect hv-t2 hover: %v", err)
		}
		if hv2Info.Style.Background != wantDanger {
			t.Fatalf("unselected tab hover positive control got %+v, want danger %+v", hv2Info.Style.Background, wantDanger)
		}

		// Middle-click PointerCancel clears middleDownKey so a following PointerUp does not close.
		pt := t1.Bounds().Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle, Position: pt,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerCancel, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonNone, Position: pt,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
			Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsNone, Position: pt,
		})
		h.Frame()
		if len(closed) != 0 {
			t.Fatalf("middle-click cancel still closed tab: %v", closed)
		}

		// Repeat Delete and Repeat Alt+Right are ignored.
		h.Focus(t1.NodeID())
		h.Frame()
		h.SendKey(core.KeyEvent{Key: core.KeyDelete, Repeat: true})
		h.SendKey(core.KeyEvent{Key: core.KeyRight, Modifiers: core.ModifierAlt, Repeat: true})
		h.Frame()
		if len(closed) != 0 || len(reordered) != 0 {
			t.Fatalf("repeat Delete/Alt+Right acted: closed=%v reordered=%v", closed, reordered)
		}

		// Focus on "All" overflow button: Delete/Alt+Right must not close or reorder selected tab.
		var trig core.SemNode
		var findTrig func(n core.SemNode)
		findTrig = func(n core.SemNode) {
			if n.Role() == core.RoleButton && (n.Label() == "All" || n.Label() == "More") {
				trig = n
			}
			for i := range n.ChildCount() {
				findTrig(n.Child(i))
			}
		}
		findTrig(h.SemanticTree().Root())
		if !trig.Valid() {
			t.Fatal("All trigger button not found")
		}
		h.Focus(trig.NodeID())
		h.Frame()
		h.Press(core.KeyDelete)
		h.Press(core.KeyRight, core.ModifierAlt)
		h.Frame()
		if len(closed) != 0 || len(reordered) != 0 {
			t.Fatalf("keys on overflow trigger redirected to selected tab: closed=%v reordered=%v", closed, reordered)
		}

		// Open ScrollMenu, switch to TabOverflowScroll, then back -> menu must stay closed.
		h.ClickAt(trig.Bounds().Center())
		h.Settle()
		mode.Set(widgets.TabOverflowScroll)
		h.Settle()
		mode.Set(widgets.TabOverflowScrollMenu)
		h.Settle()
		var sawMenu bool
		var walkMenu func(n core.SemNode)
		walkMenu = func(n core.SemNode) {
			if n.Role() == core.RoleMenu {
				sawMenu = true
			}
			for i := range n.ChildCount() {
				walkMenu(n.Child(i))
			}
		}
		walkMenu(h.SemanticTree().Root())
		if sawMenu {
			t.Fatal("menuOpen leaked across overflow mode switch")
		}
	})

	t.Run("r3_roving_exclude_close_opacity_cursor_leave_modes_and_scroll_return", func(t *testing.T) {
		t.Parallel()
		t.Run("more_button_excluded_from_roving_group", func(t *testing.T) {
			t.Parallel()
			sel := core.NewState("t1")
			strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More"})
			h := dev.NewHeadless(
				widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs(sel.Get(cx)).
						Overflow(widgets.TabOverflowMenu).
						OnSelect(func(_ *core.Cx, k string) { sel.Set(k) }).
						Style(core.NewStyle().Width(200).Build())
					for _, k := range []string{"t1", "t2", "t3", "t4"} {
						tb.Add(widgets.Tab(k, "LongTab-"+k).ID("re-" + k))
					}
					return tb.Element()
				})),
				dev.WithSize(220, 200),
			)
			defer h.Close()
			h.Settle()

			var trig core.SemNode
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleButton && n.Label() == "More" {
					trig = n
				}
			}
			if !trig.Valid() {
				t.Fatal("More trigger not found")
			}

			// FocusOrder must expose the roving tab bar plus More as a separate Tab stop.
			order := h.FocusOrder()
			if len(order) != 2 || order[1] != trig.NodeID() {
				t.Fatalf("FocusOrder = %v, want [activeTab, More(%v)]", order, trig.NodeID())
			}

			// Arrow/Home/End roving must never focus More or auto-open the menu.
			h.Press(core.KeyTab)
			for range 5 {
				h.Press(core.KeyRight)
				h.Frame()
				if h.FocusedNode() == trig.NodeID() {
					t.Fatal("ArrowRight entered More button inside TabOverflowMenu")
				}
			}
			h.Press(core.KeyEnd)
			h.Frame()
			h.Press(core.KeyHome)
			h.Frame()
			if h.FocusedNode() == trig.NodeID() {
				t.Fatal("Home/End entered More button")
			}
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleMenu {
					t.Fatal("roving auto-opened overflow menu")
				}
			}

			// Tab lands on More button independently; Enter/Space toggles menu; Shift+Tab returns.
			h.Press(core.KeyTab)
			h.Frame()
			if h.FocusedNode() != trig.NodeID() {
				t.Fatalf("Tab did not land on More button: focused=%v want=%v", h.FocusedNode(), trig.NodeID())
			}
			h.Press(core.KeyEnter)
			h.Settle()
			var sawMenu bool
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleMenu {
					sawMenu = true
				}
			}
			if !sawMenu {
				t.Fatal("Enter on More button did not open menu")
			}
			h.Press(core.KeyEscape)
			h.Settle()
			h.Press(core.KeySpace)
			h.Settle()
			sawMenu = false
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleMenu {
					sawMenu = true
				}
			}
			if !sawMenu {
				t.Fatal("Space on More button did not open menu")
			}
			h.Press(core.KeyEscape)
			h.Settle()
			h.Press(core.KeyTab, core.ModifierShift)
			h.Frame()
			if h.FocusedNode() == trig.NodeID() {
				t.Fatal("Shift+Tab failed to leave More button")
			}
		})

		t.Run("single_disabled_close_button_no_opacity_stack_and_default_cursor", func(t *testing.T) {
			t.Parallel()
			strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More", CloseTab: func(s string) string { return "Close " + s }})
			h := dev.NewHeadless(
				widgets.WithStrings(strs, core.Func(func(_ *core.Cx) core.Element {
					return widgets.Tabs("a").
						Overflow(widgets.TabOverflowMenu).
						OnClose(func(*core.Cx, string) {}).
						TabCloseStyle(core.PartStyle{
							Base: core.NewStyle().
								Cursor(core.CursorPointer).
								DisabledFunc(func(s *core.StyleBuilder) {
									s.Background(core.RGB(0xFF0000)).Opacity(0.2)
								}).Build(),
						}).
						Add(
							widgets.Tab("a", "Alpha").ID("cl-a").Disabled(true),
							widgets.Tab("b", "Beta").ID("cl-b").Icon(widgets.Button("Icon").ID("tab-ico-btn").Element()),
						).
						Style(core.NewStyle().Width(240).Build()).
						Element()
				})),
				dev.WithSize(280, 120),
			)
			defer h.Close()
			h.Settle()

			// Decorative Tab.Icon must not leak into semantic tree or FocusOrder.
			if _, ok := h.Find("tab-ico-btn"); ok {
				t.Fatal("Tab.Icon leaked into semantic tree")
			}
			clB, _ := h.Find("cl-b")
			if order := h.FocusOrder(); len(order) != 1 || order[0] != clB.NodeID() {
				t.Fatalf("expected only enabled tab cl-b %v in FocusOrder (decorative icon excluded), got %v", clB.NodeID(), order)
			}

			tabAInfo, err := dev.Inspect(h, "cl-a")
			if err != nil {
				t.Fatalf("Inspect cl-a: %v", err)
			}
			if math.Abs(float64(tabAInfo.Style.EffectiveOpacity-0.5)) > 0.01 {
				t.Fatalf("single disabled tab EffectiveOpacity=%v, want 0.5", tabAInfo.Style.EffectiveOpacity)
			}

			// Hovering disabled close button must keep CursorDefault and skip DisabledFunc red background/opacity.
			var closeA core.SemNode
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleButton && n.Label() == "Close Alpha" {
					closeA = n
				}
			}
			if !closeA.Valid() {
				t.Fatal("Close Alpha button not found")
			}
			pt := closeA.Bounds().Center()
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt,
			})
			h.Frame()
			if h.Cursor() != core.CursorDefault {
				t.Fatalf("disabled close button leaked cursor %v, want CursorDefault", h.Cursor())
			}
			img, err := h.Screenshot()
			if err != nil {
				t.Fatalf("Screenshot: %v", err)
			}
			px := img.RGBAAt(int(pt.X), int(pt.Y))
			if int(px.R)-int(px.G) > 30 && int(px.R)-int(px.B) > 30 {
				t.Fatalf("disabled close button applied skipped DisabledFunc red background: %+v", px)
			}
		})

		t.Run("middle_leave_absent_cleanup_direct_overflow_switch_and_scroll_return", func(t *testing.T) {
			t.Parallel()
			mode := core.NewState(widgets.TabOverflowMenu)
			showA := core.NewState(true)
			var closed []string
			strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More", AllTabs: "All"})
			h := dev.NewHeadless(
				widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t1").
						Overflow(mode.Get(cx)).
						OnClose(func(_ *core.Cx, k string) { closed = append(closed, k) }).
						Style(core.NewStyle().Width(180).Build())
					if showA.Get(cx) {
						tb.Add(widgets.Tab("t1", "LongTab-t1").ID("ml-t1"))
					}
					for _, k := range []string{"t2", "t3", "t4"} {
						tb.Add(widgets.Tab(k, "LongTab-"+k).ID("ml-" + k))
					}
					return tb.Element()
				})),
				dev.WithSize(200, 200),
			)
			defer h.Close()
			h.Settle()

			// 1. Middle PointerDown -> PointerLeave (ButtonNone) -> PointerUp must NOT close tab.
			t1, _ := h.Find("ml-t1")
			pt := t1.Bounds().Center()
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle, Position: pt,
			})
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerLeave, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonNone, Position: pt,
			})
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsNone, Position: pt,
			})
			h.Frame()
			if len(closed) != 0 {
				t.Fatalf("middle PointerLeave did not clear middleDownKey: closed=%v", closed)
			}

			// 2. Middle PointerDown -> remove tab (Effect cleans dangling middleDownKey) -> re-add -> PointerUp.
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle, Position: pt,
			})
			showA.Set(false)
			h.Settle()
			showA.Set(true)
			h.Settle()
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsNone, Position: pt,
			})
			h.Frame()
			if len(closed) != 0 {
				t.Fatalf("removed tab leaked dangling middleDownKey: closed=%v", closed)
			}

			// 3. Direct TabOverflowMenu -> TabOverflowScrollMenu switch closes stale menu immediately.
			var trig core.SemNode
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleButton && n.Label() == "More" {
					trig = n
				}
			}
			if !trig.Valid() {
				t.Fatal("More trigger not found")
			}
			h.ClickAt(trig.Bounds().Center())
			h.Settle()
			mode.Set(widgets.TabOverflowScrollMenu)
			h.Settle()
			for n := range h.SemanticTree().Root().Descendants() {
				if n.Role() == core.RoleMenu {
					t.Fatal("menu stayed open after direct TabOverflowMenu -> TabOverflowScrollMenu switch")
				}
			}

			// 4. Scroll -> Menu -> Scroll round-trip re-reveals the selected trailing tab.
			rtMode := core.NewState(widgets.TabOverflowScroll)
			hRT := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t14").
						Overflow(rtMode.Get(cx)).
						Style(core.NewStyle().Width(200).Build())
					for i := range 15 {
						tb.Add(widgets.Tab(fmt.Sprintf("t%d", i), fmt.Sprintf("Tab-%02d", i)).ID(fmt.Sprintf("rt-t%d", i)))
					}
					return tb.Element()
				}),
				dev.WithSize(220, 120),
			)
			defer hRT.Close()
			hRT.Settle()
			rtMode.Set(widgets.TabOverflowMenu)
			hRT.Settle()
			rtMode.Set(widgets.TabOverflowScroll)
			hRT.Settle()
			// Verify trailing tab t14 is visible in the tab bar viewport via HitTest.
			var hitT14 bool
			t14, ok := hRT.Find("rt-t14")
			if !ok {
				t.Fatal("rt-t14 not found")
			}
			for x := float32(10); x < 195; x += 6 {
				if id, ok := hRT.HitTest(core.Point{X: x, Y: 16}); ok && id == t14.NodeID() {
					hitT14 = true
					break
				}
			}
			if !hitT14 {
				t.Fatal("selected tab rt-t14 was not re-revealed after Scroll -> Menu -> Scroll round-trip")
			}
		})

		t.Run("r4_ghost_menu_clear_2d_wrap_reveal_viewport_and_middle_disable", func(t *testing.T) {
			t.Parallel()
			// 1. Open overflow menu, widen container so overflow disappears, narrow again -> no ghost menu.
			for _, mode := range []widgets.TabOverflowMode{widgets.TabOverflowMenu, widgets.TabOverflowScrollMenu} {
				name := "menu"
				if mode == widgets.TabOverflowScrollMenu {
					name = "scroll_menu"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					width := core.NewState(float32(180))
					strs := widgets.NewStrings(widgets.Strings{MoreTabs: "More", AllTabs: "All"})
					h := dev.NewHeadless(
						widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
							tb := widgets.Tabs("t1").
								Overflow(mode).
								Style(core.NewStyle().Width(width.Get(cx)).Build())
							for _, k := range []string{"t1", "t2", "t3", "t4"} {
								tb.Tab(k, "LongTab-"+k)
							}
							return tb.Element()
						})),
						dev.WithSize(640, 200),
					)
					defer h.Close()
					h.Settle()

					var trig core.SemNode
					for n := range h.SemanticTree().Root().Descendants() {
						if n.Role() == core.RoleButton && (n.Label() == "More" || n.Label() == "All") {
							trig = n
						}
					}
					if !trig.Valid() {
						t.Fatalf("expected overflow trigger in mode %v", mode)
					}
					h.ClickAt(trig.Bounds().Center())
					h.Settle()
					menuCount := 0
					for n := range h.SemanticTree().Root().Descendants() {
						if n.Role() == core.RoleMenu {
							menuCount++
						}
					}
					if menuCount != 1 {
						t.Fatalf("overflow trigger opened %d menus, want exactly 1", menuCount)
					}
					// Widen so overflow disappears -> menuState must clear reactively.
					width.Set(600)
					h.Settle()
					// Narrow again -> menu must NOT reappear as a ghost overlay.
					width.Set(180)
					h.Settle()
					for n := range h.SemanticTree().Root().Descendants() {
						if n.Role() == core.RoleMenu {
							t.Fatalf("ghost menu reappeared after widen+narrow in mode %v", mode)
						}
					}
				})
			}

			// 2. Disabling middle-click close mid-press clears pending middleDownKey.
			midClose := core.NewState(true)
			var closed []string
			hMid := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					return widgets.Tabs("a").
						MiddleClickClose(midClose.Get(cx)).
						OnClose(func(_ *core.Cx, k string) { closed = append(closed, k) }).
						Add(widgets.Tab("a", "Alpha").ID("mc-a")).
						Element()
				}),
				dev.WithSize(200, 100),
			)
			defer hMid.Close()
			hMid.Settle()
			mcA, _ := hMid.Find("mc-a")
			pt := mcA.Bounds().Center()
			hMid.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsMiddle, Position: pt,
			})
			midClose.Set(false)
			hMid.Settle()
			midClose.Set(true)
			hMid.Settle()
			hMid.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, Primary: true,
				Button: core.PointerButtonMiddle, Buttons: core.PointerButtonsNone, Position: pt,
			})
			hMid.Frame()
			if len(closed) != 0 {
				t.Fatalf("middle-click disable/re-enable did not clear middleDownKey: %v", closed)
			}

			// 3. Viewport narrowing re-reveals the selected tab (tabsRevealKey.viewportMain).
			vpW := core.NewState(float32(500))
			hVP := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t9").
						Overflow(widgets.TabOverflowScrollMenu).
						Style(core.NewStyle().Width(vpW.Get(cx)).Build())
					for i := range 10 {
						tb.Add(widgets.Tab(fmt.Sprintf("t%d", i), fmt.Sprintf("Tab-%02d", i)).ID(fmt.Sprintf("vp-t%d", i)))
					}
					return tb.Element()
				}),
				dev.WithSize(560, 160),
			)
			defer hVP.Close()
			hVP.Settle()
			vpW.Set(200)
			hVP.Settle()
			t9, _ := hVP.Find("vp-t9")
			var hitT9 bool
			for x := float32(10); x < 170; x += 6 {
				if id, ok := hVP.HitTest(core.Point{X: x, Y: 16}); ok && id == t9.NodeID() {
					hitT9 = true
					break
				}
			}
			if !hitT9 {
				t.Fatal("selected tab vp-t9 not re-revealed after viewport narrowed")
			}

			// 4. A wide, short container must overflow only after switching to Vertical.
			vert := core.NewState(false)
			hVert := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t0").
						Overflow(widgets.TabOverflowScrollMenu).
						Style(core.NewStyle().Width(2000).Height(80).Build())
					if vert.Get(cx) {
						tb.Vertical()
					}
					for i := range 5 {
						tb.Add(widgets.Tab(fmt.Sprintf("t%d", i), fmt.Sprintf("T%d", i)))
					}
					return tb.Element()
				}),
				dev.WithSize(2100, 160),
			)
			defer hVert.Close()
			hVert.Settle()
			countMore := func() int {
				count := 0
				for n := range hVert.SemanticTree().Root().Descendants() {
					if n.Role() == core.RoleButton && (n.Label() == "More" || n.Label() == "All tabs") {
						count++
					}
				}
				return count
			}
			if got := countMore(); got != 0 {
				t.Fatalf("horizontal tabs produced %d overflow triggers, want 0", got)
			}
			vert.Set(true)
			hVert.Settle()
			if got := countMore(); got != 1 {
				t.Fatalf("vertical tabs produced %d overflow triggers, want 1; tree=%s", got, hVert.SemanticTree().Root().String())
			}
		})
	})
}

func TestTabsR5RevealAfterPureResizeAndExternalReorder(t *testing.T) {
	t.Parallel()

	hitTab := func(h *dev.Headless, id string, width float32) bool {
		tab, ok := h.Find(id)
		if !ok {
			t.Fatalf("tab %q not found", id)
		}
		for x := float32(4); x < width; x += 4 {
			if hit, ok := h.HitTest(core.Point{X: x, Y: 16}); ok && hit == tab.NodeID() {
				return true
			}
		}
		return false
	}

	for _, mode := range []widgets.TabOverflowMode{widgets.TabOverflowScroll, widgets.TabOverflowScrollMenu} {
		name := "scroll"
		if mode == widgets.TabOverflowScrollMenu {
			name = "scroll_menu"
		}
		t.Run("pure_resize_"+name, func(t *testing.T) {
			t.Parallel()
			h := dev.NewHeadless(
				core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t9").
						Overflow(mode).
						Style(core.NewStyle().WidthFull().Build())
					for i := range 10 {
						tb.Add(widgets.Tab(fmt.Sprintf("t%d", i), fmt.Sprintf("Tab-%02d", i)).ID(fmt.Sprintf("resize-%s-t%d", name, i)))
					}
					return tb.Element()
				}),
				dev.WithSize(500, 120),
			)
			defer h.Close()
			h.Settle()
			id := fmt.Sprintf("resize-%s-t9", name)
			if !hitTab(h, id, 500) {
				t.Fatal("selected tab was not revealed at initial width")
			}
			h.Resize(200, 120, 1)
			h.Settle()
			if !hitTab(h, id, 200) {
				t.Fatal("selected tab was not re-revealed after pure window resize with persistent overflow")
			}
		})
	}

	t.Run("external_reorder", func(t *testing.T) {
		t.Parallel()
		order := core.NewState("t0,t1,t2,t3,t4,t5,t6,t7,t8,t9")
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs("t9").
					Overflow(widgets.TabOverflowScroll).
					Style(core.NewStyle().Width(200).Build())
				for key := range strings.SplitSeq(order.Get(cx), ",") {
					tb.Add(widgets.Tab(key, "Tab-"+key).ID("reorder-" + key))
				}
				return tb.Element()
			}),
			dev.WithSize(240, 120),
		)
		defer h.Close()
		h.Settle()
		if !hitTab(h, "reorder-t9", 200) {
			t.Fatal("selected tab was not revealed before external reorder")
		}
		order.Set("t9,t0,t1,t2,t3,t4,t5,t6,t7,t8")
		h.Settle()
		if !hitTab(h, "reorder-t9", 200) {
			t.Fatal("selected tab was not revealed at its new position after external reorder")
		}
	})

	for _, vertical := range []bool{false, true} {
		name := "horizontal"
		if vertical {
			name = "vertical"
		}
		t.Run("scroll_menu_current_reveal_"+name, func(t *testing.T) {
			t.Parallel()
			h := dev.NewHeadless(
				widgets.WithStrings(widgets.NewStrings(widgets.Strings{AllTabs: "All"}), core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs("t4").
						Overflow(widgets.TabOverflowScrollMenu).
						Style(core.NewStyle().Width(180).Height(80).Build())
					if vertical {
						tb.Vertical()
					}
					for i := range 5 {
						key := fmt.Sprintf("t%d", i)
						tb.Add(widgets.Tab(key, "TabLongName-"+key).ID(name + "-current-" + key))
					}
					return tb.Element()
				})),
				dev.WithSize(240, 160),
			)
			defer h.Close()
			h.Settle()

			hitSelected := func() bool {
				tab, ok := h.Find(name + "-current-t4")
				if !ok {
					t.Fatal("selected tab not found")
				}
				for step := float32(4); step < 180; step += 4 {
					point := core.Point{X: step, Y: 40}
					if vertical {
						point = core.Point{X: 16, Y: step / 2}
					}
					if hit, ok := h.HitTest(point); ok && hit == tab.NodeID() {
						return true
					}
				}
				return false
			}
			h.SendWheel(core.WheelEvent{Position: core.Point{X: 20, Y: 40}, Delta: core.Point{X: -1000, Y: -1000}})
			h.Settle()
			if hitSelected() {
				t.Fatal("test setup did not scroll selected tab out of view")
			}

			findNode := func(role core.SemanticRole, label string) core.SemNode {
				var found core.SemNode
				var walk func(core.SemNode)
				walk = func(node core.SemNode) {
					if node.Role() == role && node.Label() == label {
						found = node
					}
					for i := range node.ChildCount() {
						walk(node.Child(i))
					}
				}
				walk(h.SemanticTree().Root())
				return found
			}
			trigger := findNode(core.RoleButton, "All")
			if !trigger.Valid() {
				t.Fatal("ScrollMenu trigger not found")
			}
			h.ClickAt(trigger.Bounds().Center())
			h.Settle()
			item := findNode(core.RoleMenuItemCheckbox, "TabLongName-t4")
			if !item.Valid() {
				t.Fatal("selected ScrollMenu item not found")
			}
			h.ClickAt(item.Bounds().Center())
			h.Settle()
			if !hitSelected() {
				selected, _ := h.Find(name + "-current-t4")
				t.Fatalf("picking the current ScrollMenu item did not reveal the selected tab: bounds=%+v menuOpen=%v", selected.Bounds(), findNode(core.RoleMenuItemCheckbox, "TabLongName-t4").Valid())
			}
		})
	}
}

func TestTabsR6RevealFingerprint(t *testing.T) {
	t.Parallel()

	hitTab := func(h *dev.Headless, id string, width float32) bool {
		tab, ok := h.Find(id)
		if !ok {
			t.Fatalf("tab %q not found", id)
		}
		minHit, maxHit := width, float32(0)
		for x := float32(2); x < width; x += 2 {
			if hit, ok := h.HitTest(core.Point{X: x, Y: 16}); ok && hit == tab.NodeID() {
				minHit = min(minHit, x)
				maxHit = max(maxHit, x)
			}
		}
		return maxHit >= minHit && maxHit-minHit+2 >= tab.Bounds().Width-3
	}
	type tabSpec struct {
		key   string
		width float32
	}
	buildFixedTabs := func(cx *core.Cx, changed *core.State[bool], initial, updated []tabSpec, idPrefix string) core.Element {
		specs := initial
		if changed.Get(cx) {
			specs = updated
		}
		tb := widgets.Tabs("b").Overflow(widgets.TabOverflowScroll).Style(core.NewStyle().Width(200).Build())
		for _, spec := range specs {
			tb.Add(widgets.Tab(spec.key, strings.ToUpper(spec.key)).ID(idPrefix + spec.key).Content(
				core.Div().Style(core.NewStyle().Width(spec.width).Height(20).Build()),
			))
		}
		return tb.Element()
	}

	t.Run("same_index_preceding_reorder", func(t *testing.T) {
		t.Parallel()
		changed := core.NewState(false)
		initial := []tabSpec{{key: "a", width: 100}, {key: "b", width: 100}, {key: "c", width: 200}}
		updated := []tabSpec{{key: "c", width: 200}, {key: "b", width: 100}, {key: "a", width: 100}}
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return buildFixedTabs(cx, changed, initial, updated, "preceding-")
			}),
			dev.WithSize(240, 120),
		)
		defer h.Close()
		h.Settle()
		changed.Set(true)
		h.Settle()
		if !hitTab(h, "preceding-b", 200) {
			t.Fatal("selected tab b was not revealed after preceding tabs reordered")
		}
	})

	t.Run("equal_total_width_redistribution", func(t *testing.T) {
		t.Parallel()
		changed := core.NewState(false)
		initial := []tabSpec{{key: "a", width: 100}, {key: "b", width: 100}, {key: "c", width: 100}}
		updated := []tabSpec{{key: "a", width: 150}, {key: "b", width: 100}, {key: "c", width: 50}}
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return buildFixedTabs(cx, changed, initial, updated, "redistribution-")
			}),
			dev.WithSize(240, 120),
		)
		defer h.Close()
		h.Settle()
		changed.Set(true)
		h.Settle()
		if !hitTab(h, "redistribution-b", 200) {
			t.Fatal("selected tab b was not revealed after equal-total-width redistribution")
		}
	})

	t.Run("same_count_replacement", func(t *testing.T) {
		t.Parallel()
		replaced := core.NewState(false)
		bWidth := core.NewState(float32(100))
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs("b").Overflow(widgets.TabOverflowScroll).Style(core.NewStyle().Width(200).Build())
				tb.Add(widgets.Tab("a", "A").ID("replacement-a").Content(
					core.Div().Style(core.NewStyle().Width(100).Height(20).Build()),
				))
				if replaced.Get(cx) {
					tb.Add(widgets.Tab("c", "C").ID("replacement-c").Content(
						core.Div().Style(core.NewStyle().Width(100).Height(20).Build()),
					))
				} else {
					tb.Add(widgets.Tab("b", "B").ID("replacement-b").Content(
						core.Div().Style(core.NewStyle().Width(bWidth.Get(cx)).Height(20).Build()),
					))
				}
				return tb.Element()
			}),
			dev.WithSize(240, 120),
		)
		defer h.Close()
		h.Settle()
		replaced.Set(true)
		h.Settle()
		replaced.Set(false)
		h.Settle()
		bWidth.Set(150)
		h.Settle()
		tab, _ := h.Find("replacement-b")
		if !hitTab(h, "replacement-b", 200) {
			t.Fatalf("selected tab b was not revealed after same-count replacement and resize: bounds=%+v", tab.Bounds())
		}
	})

	t.Run("runtime_direction_toggle", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				tb := widgets.Tabs("t9").Overflow(widgets.TabOverflowScroll).Style(core.NewStyle().Width(200).Build())
				for i := range 10 {
					key := fmt.Sprintf("t%d", i)
					tb.Add(widgets.Tab(key, "Tab-"+key).ID("direction-" + key))
				}
				return tb.Element()
			}),
			dev.WithSize(240, 120),
		)
		defer h.Close()
		h.Settle()
		if !hitTab(h, "direction-t9", 200) {
			t.Fatal("selected tab t9 was not revealed initially")
		}
		scrollAway := func() {
			h.SendWheel(core.WheelEvent{Position: core.Point{X: 20, Y: 16}, Delta: core.Point{X: -1000}})
			h.Settle()
			if hitTab(h, "direction-t9", 200) {
				t.Fatal("test setup did not scroll selected tab t9 out of view")
			}
		}
		scrollAway()
		h.Run(func(app *core.App) { app.SetLayoutDirection(core.LayoutDirectionRightToLeft) })
		h.Settle()
		if !hitTab(h, "direction-t9", 200) {
			t.Fatal("selected tab t9 was not revealed after switching to RTL")
		}
		h.Run(func(app *core.App) { app.SetLayoutDirection(core.LayoutDirectionLeftToRight) })
		h.Settle()
		if !hitTab(h, "direction-t9", 200) {
			t.Fatal("selected tab t9 was not revealed after switching back to LTR")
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

func TestTabsR8CloseSemanticIDsAndAgentAct(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		tabID    string
		scope    string
		nested   bool
		overflow widgets.TabOverflowMode
		wantTab  string
		want     string
	}{
		{name: "no_scope", tabID: "tab-a", wantTab: "tab-a", want: "tab-a/close"},
		{name: "tabs_scope", tabID: "tab-a", scope: "tabs", wantTab: "tabs/tab-a", want: "tabs/tab-a/close"},
		{name: "nested_scope", tabID: "tab-a", scope: "inner", nested: true, wantTab: "outer/inner/tab-a", want: "outer/inner/tab-a/close"},
		{name: "escaped_id", tabID: "tab/a%b", wantTab: "tab%2Fa%25b", want: "tab%2Fa%25b/close"},
		{name: "overflow_row", tabID: "tab-a", scope: "tabs", overflow: widgets.TabOverflowMenu, wantTab: "tabs/tab-a", want: "tabs/tab-a/close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var closed []string
			el := core.Func(func(*core.Cx) core.Element {
				tb := widgets.Tabs("a").ScopeID(tc.scope).Overflow(tc.overflow).
					Style(core.NewStyle().Width(180).Build()).
					OnClose(func(_ *core.Cx, key string) { closed = append(closed, key) })
				tb.Add(widgets.Tab("a", "Alpha").ID(tc.tabID))
				if tc.overflow == widgets.TabOverflowMenu {
					for _, key := range []string{"b", "c", "d"} {
						tb.Add(widgets.Tab(key, "LongTab-"+key).ID("overflow-" + key))
					}
				}
				return tb.Element()
			})
			if tc.nested {
				el = core.WithScopeID("outer", el)
			}
			h := dev.NewHeadless(el, dev.WithSize(240, 120), dev.WithVerifyIncremental(true))
			defer h.Close()
			tabsR8Settle(t, h)
			tab, ok := h.Find(tc.wantTab)
			if !ok || tab.Role() != core.RoleTab {
				t.Fatalf("tab %q not found: %+v, %v", tc.wantTab, tab, ok)
			}
			closeNode, ok := h.Find(tc.want)
			if !ok || closeNode.Role() != core.RoleButton {
				t.Fatalf("close %q not found: %+v, %v", tc.want, closeNode, ok)
			}
			h.App().SetAgentCapability(core.Mutate)
			client := h.Agent()
			defer client.Close()
			if _, err := client.Hello(agent.HelloParams{Client: "tabs-r8", Capabilities: []string{agent.CapMutate}}); err != nil {
				t.Fatalf("Hello: %v", err)
			}
			obs, err := client.Observe(agent.ObserveParams{})
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			res, err := client.Act(agent.ActParams{Rev: obs.Rev, Target: tc.want, Op: agent.OpActivate})
			if err != nil || !res.OK || !slices.Equal(closed, []string{"a"}) {
				t.Fatalf("Act(%q) = (%+v, %v), closed=%v", tc.want, res, err, closed)
			}
			tabsR8Settle(t, h)
		})
	}

	t.Run("anonymous_tabs_stay_anonymous", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.Tabs("").OnClose(func(*core.Cx, string) {}).Add(
				widgets.Tab("", "Empty"),
				widgets.Tab("named-key", "Named").ID("named-id"),
			).Element(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()
		tabsR8Settle(t, h)
		var anonymousTab, anonymousClose int
		tabsR8WalkSem(h.SemanticTree().Root(), func(n core.SemNode) {
			if n.Label() == "Empty" && n.Role() == core.RoleTab {
				anonymousTab++
				if n.ID() != "" {
					t.Fatalf("anonymous tab inherited key ID %q", n.ID())
				}
			}
			if n.Label() == "Close Empty" && n.Role() == core.RoleButton {
				anonymousClose++
				if n.ID() != "" {
					t.Fatalf("anonymous close inherited key ID %q", n.ID())
				}
			}
		})
		if anonymousTab != 1 || anonymousClose != 1 {
			t.Fatalf("anonymous tab/close count = %d/%d", anonymousTab, anonymousClose)
		}
		if _, ok := h.Find("named-id/close"); !ok {
			t.Fatal("explicit sibling close ID missing")
		}
	})
}

func TestTabsR8CloseIDSurvivesRekeyReorderAndDelete(t *testing.T) {
	t.Parallel()

	order := core.NewState("a,b")
	tabAID := core.NewState("a-1")
	var closed []string
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		tb := widgets.Tabs("a").OnClose(func(_ *core.Cx, key string) {
			closed = append(closed, key)
			keys := strings.Split(order.Peek(), ",")
			if idx := slices.Index(keys, key); idx >= 0 {
				order.Set(strings.Join(slices.Delete(keys, idx, idx+1), ","))
			}
		})
		for key := range strings.SplitSeq(order.Get(cx), ",") {
			id := "b"
			if key == "a" {
				id = tabAID.Get(cx)
			}
			tb.Add(widgets.Tab(key, strings.ToUpper(key)).ID(id))
		}
		return tb.Element()
	}), dev.WithVerifyIncremental(true))
	defer h.Close()
	tabsR8Settle(t, h)
	before, _ := h.Find("a-1")
	tabAID.Set("a-2")
	tabsR8Settle(t, h)
	after, ok := h.Find("a-2")
	if !ok || before.NodeID() != after.NodeID() {
		t.Fatalf("same key changed ID remounted tab: before=%v after=%v", before.NodeID(), after.NodeID())
	}
	if _, ok := h.Find("a-1/close"); ok {
		t.Fatal("stale close ID survived tab ID change")
	}
	if _, ok := h.Find("a-2/close"); !ok {
		t.Fatal("updated close ID missing")
	}
	order.Set("b,a")
	tabsR8Settle(t, h)
	reordered, _ := h.Find("a-2")
	if reordered.NodeID() != after.NodeID() {
		t.Fatal("reorder remounted stable tab key")
	}
	h.App().SetAgentCapability(core.Mutate)
	client := h.Agent()
	defer client.Close()
	if _, err := client.Hello(agent.HelloParams{Client: "tabs-r8", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatalf("Hello: %v", err)
	}
	obs, err := client.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	res, err := client.Act(agent.ActParams{Rev: obs.Rev, Target: "a-2/close", Op: agent.OpActivate})
	if err != nil || !res.OK {
		t.Fatalf("Act close = (%+v, %v)", res, err)
	}
	tabsR8Settle(t, h)
	if !slices.Equal(closed, []string{"a"}) || order.Peek() != "b" {
		t.Fatalf("close/delete = %v, order=%q", closed, order.Peek())
	}
	if _, ok := h.Find("a-2/close"); ok {
		t.Fatal("deleted tab close ID remains")
	}
	if _, ok := h.Find("b/close"); !ok {
		t.Fatal("surviving tab close ID missing")
	}
}

func TestTabsR8EmptyKeyMiddleClickAndReveal(t *testing.T) {
	t.Parallel()

	var closed []string
	mounted := core.NewState(true)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		if !mounted.Get(cx) {
			return core.Div()
		}
		tb := widgets.Tabs("").Style(core.NewStyle().Width(180).Build()).
			OnClose(func(_ *core.Cx, key string) { closed = append(closed, key) })
		for i := range 8 {
			key := fmt.Sprintf("t%d", i)
			tb.Add(widgets.Tab(key, "LongTab-"+key).ID("empty-reveal-" + key))
		}
		tb.Add(widgets.Tab("", "Empty").ID("empty-reveal-selected"))
		return tb.Element()
	}), dev.WithSize(220, 100), dev.WithVerifyIncremental(true))
	defer h.Close()
	tabsR8Settle(t, h)
	if !tabsR8HitNode(h, "empty-reveal-selected", 180, 16) {
		t.Fatal("selected empty-key tab was not revealed")
	}
	tab, _ := h.Find("empty-reveal-selected")
	pt := core.Point{X: tab.Bounds().X + 8, Y: tab.Bounds().Y + 8}
	if !tab.Bounds().Contains(pt) {
		t.Fatalf("invalid empty tab bounds %+v", tab.Bounds())
	}
	for x := float32(2); x < 180; x += 2 {
		if id, ok := h.HitTest(core.Point{X: x, Y: 16}); ok && id == tab.NodeID() {
			pt = core.Point{X: x, Y: 16}
			break
		}
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, Primary: true, Button: core.PointerButtonMiddle, Position: pt})
	tabsR8Settle(t, h)
	if len(closed) != 0 {
		t.Fatalf("empty key PointerUp without Down closed %v", closed)
	}
	middleEvent := func(phase core.PointerPhase, pointerID core.PointerID) core.PointerEvent {
		return core.PointerEvent{
			Phase: phase, Type: core.PointerPen, PointerID: pointerID,
			Button: core.PointerButtonMiddle, Position: pt,
		}
	}
	down := middleEvent(core.PointerDown, 7)
	down.Buttons = core.PointerButtonsMiddle
	h.SendPointer(down)
	h.SendPointer(middleEvent(core.PointerUp, 8))
	tabsR8Settle(t, h)
	if len(closed) != 0 {
		t.Fatalf("different pointer closed empty-key tab: %v", closed)
	}
	cancel := middleEvent(core.PointerCancel, 7)
	cancel.Button = core.PointerButtonNone
	h.SendPointer(cancel)
	h.SendPointer(middleEvent(core.PointerUp, 7))
	tabsR8Settle(t, h)
	if len(closed) != 0 {
		t.Fatalf("PointerCancel did not clear empty-key press: %v", closed)
	}
	h.SendPointer(down)
	mounted.Set(false)
	tabsR8Settle(t, h)
	if _, ok := h.Find("empty-reveal-selected"); ok {
		t.Fatal("empty-key tab remained mounted")
	}
	mounted.Set(true)
	tabsR8Settle(t, h)
	if _, ok := h.Find("empty-reveal-selected"); !ok {
		t.Fatal("empty-key tab did not remount")
	}
	h.SendPointer(middleEvent(core.PointerUp, 7))
	tabsR8Settle(t, h)
	if len(closed) != 0 {
		t.Fatalf("unmount did not clear empty-key press: %v", closed)
	}
	h.SendPointer(down)
	h.SendPointer(middleEvent(core.PointerUp, 7))
	tabsR8Settle(t, h)
	if !slices.Equal(closed, []string{""}) {
		t.Fatalf("valid empty-key middle click closed %v, want one empty key", closed)
	}
}

func TestTabsR8CloseSelectedStyle(t *testing.T) {
	t.Parallel()

	h := dev.NewHeadless(
		widgets.Tabs("a").OnClose(func(*core.Cx, string) {}).
			TabCloseStyle(core.PartStyle{Selected: core.NewStyle().Background(core.ColorDanger).Build()}).
			Add(widgets.Tab("a", "A").ID("style-a"), widgets.Tab("b", "B").ID("style-b")).Element(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()
	tabsR8Settle(t, h)
	selected, err := dev.InspectPath(h, "style-a/close")
	if err != nil {
		t.Fatalf("Inspect selected close: %v", err)
	}
	unselected, err := dev.InspectPath(h, "style-b/close")
	if err != nil {
		t.Fatalf("Inspect unselected close: %v", err)
	}
	var danger core.ResolvedColor
	h.Run(func(app *core.App) { danger = core.ColorDanger.Resolve(app.Theme()) })
	if selected.Style.Background != danger || unselected.Style.Background == danger {
		t.Fatalf("close selected style: selected=%+v unselected=%+v danger=%+v", selected.Style.Background, unselected.Style.Background, danger)
	}
}

func TestTabsR8ScrollMenuSelectedRefTracksDynamicItems(t *testing.T) {
	t.Parallel()

	selected := core.NewState("t18")
	reversed := core.NewState(false)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		tb := widgets.Tabs(selected.Get(cx)).Overflow(widgets.TabOverflowScrollMenu).
			Style(core.NewStyle().Width(180).Build())
		for i := range 20 {
			idx := i
			if reversed.Get(cx) {
				idx = 19 - i
			}
			key := fmt.Sprintf("t%d", idx)
			tb.Add(widgets.Tab(key, "DynamicItem-"+key).ID("dynamic-" + key))
		}
		return tb.Element()
	}), dev.WithSize(220, 420), dev.WithVerifyIncremental(true))
	defer h.Close()
	tabsR8Settle(t, h)
	openMenu := func() core.SemNode {
		t.Helper()
		trigger := tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool {
			return n.Role() == core.RoleButton && n.Label() == "All tabs"
		})
		if !trigger.Valid() {
			t.Fatal("All tabs trigger not found")
		}
		h.ClickAt(trigger.Bounds().Center())
		tabsR8Settle(t, h)
		return tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool { return n.Role() == core.RoleMenu })
	}
	assertSelectedVisible := func(label string) {
		t.Helper()
		menu := openMenu()
		target := tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool {
			return n.Role() == core.RoleMenuItemCheckbox && n.Label() == label
		})
		if !menu.Valid() || !target.Valid() || !tabsR8SemNodeVisible(h, menu, target) {
			t.Fatalf("selected dynamic item %q not visible: menu=%v target=%v", label, menu.Valid(), target.Valid())
		}
		h.Press(core.KeyEscape)
		tabsR8Settle(t, h)
	}
	assertSelectedVisible("DynamicItem-t18")
	selected.Set("t1")
	reversed.Set(true)
	tabsR8Settle(t, h)
	assertSelectedVisible("DynamicItem-t1")
}

func TestTabsR8ScrollMenuOpenSelectionChanges(t *testing.T) {
	t.Parallel()

	selected := core.NewState("t18")
	firstTitle := core.NewState("OpenItem-t0")
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		tb := widgets.Tabs(selected.Get(cx)).Overflow(widgets.TabOverflowScrollMenu).
			Style(core.NewStyle().Width(180).Build())
		for i := range 20 {
			key := fmt.Sprintf("t%d", i)
			title := "OpenItem-" + key
			if i == 0 {
				title = firstTitle.Get(cx)
			}
			tb.Add(widgets.Tab(key, title).ID("open-" + key))
		}
		return tb.Element()
	}), dev.WithSize(220, 420), dev.WithVerifyIncremental(true))
	defer h.Close()
	tabsR8Settle(t, h)

	findMenu := func() core.SemNode {
		return tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool { return n.Role() == core.RoleMenu })
	}
	findItem := func(label string) core.SemNode {
		return tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool {
			return n.Role() == core.RoleMenuItemCheckbox && n.Label() == label
		})
	}
	assertVisible := func(label string) {
		t.Helper()
		menu := findMenu()
		target := findItem(label)
		if !menu.Valid() || !target.Valid() || !tabsR8SemNodeVisible(h, menu, target) {
			t.Fatalf("open menu item %q not visible: menu=%v target=%v", label, menu.Valid(), target.Valid())
		}
	}

	trigger := tabsR8FindSem(h.SemanticTree().Root(), func(n core.SemNode) bool {
		return n.Role() == core.RoleButton && n.Label() == "All tabs"
	})
	if !trigger.Valid() {
		t.Fatal("All tabs trigger not found")
	}
	h.ClickAt(trigger.Bounds().Center())
	tabsR8Settle(t, h)
	assertVisible("OpenItem-t18")

	selected.Set("t1")
	tabsR8Settle(t, h)
	assertVisible("OpenItem-t1")

	selected.Set("missing")
	tabsR8Settle(t, h)
	if !findMenu().Valid() {
		t.Fatal("menu closed after selection became missing")
	}
	selected.Set("t18")
	tabsR8Settle(t, h)
	assertVisible("OpenItem-t18")

	menu := findMenu()
	h.SendWheel(core.WheelEvent{Position: menu.Bounds().Center(), Delta: core.Point{Y: -1000}})
	tabsR8Settle(t, h)
	if tabsR8SemNodeVisible(h, findMenu(), findItem("OpenItem-t18")) {
		t.Fatal("test setup did not scroll selected item out of view")
	}
	firstTitle.Set("RenamedItem-t0")
	tabsR8Settle(t, h)
	if !findMenu().Valid() {
		t.Fatal("menu closed after unrelated title change")
	}
	if tabsR8SemNodeVisible(h, findMenu(), findItem("OpenItem-t18")) {
		t.Fatal("unrelated title change hijacked manual menu scrolling")
	}

	selected.Set("t2")
	tabsR8Settle(t, h)
	assertVisible("OpenItem-t2")
}

func tabsR8Settle(t *testing.T, h *dev.Headless) {
	t.Helper()
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func tabsR8WalkSem(n core.SemNode, visit func(core.SemNode)) {
	visit(n)
	for i := range n.ChildCount() {
		tabsR8WalkSem(n.Child(i), visit)
	}
}

func tabsR8FindSem(root core.SemNode, match func(core.SemNode) bool) core.SemNode {
	if match(root) {
		return root
	}
	for i := range root.ChildCount() {
		if found := tabsR8FindSem(root.Child(i), match); found.Valid() {
			return found
		}
	}
	return core.SemNode{}
}

func tabsR8HitNode(h *dev.Headless, id string, width, y float32) bool {
	n, ok := h.Find(id)
	if !ok {
		return false
	}
	for x := float32(2); x < width; x += 2 {
		if hit, ok := h.HitTest(core.Point{X: x, Y: y}); ok && hit == n.NodeID() {
			return true
		}
	}
	return false
}

func tabsR8SemNodeVisible(h *dev.Headless, viewport, target core.SemNode) bool {
	ids := make(map[core.NodeID]struct{})
	tabsR8WalkSem(target, func(n core.SemNode) { ids[n.NodeID()] = struct{}{} })
	bounds := viewport.Bounds()
	for y := bounds.Y + 2; y < bounds.Y+bounds.Height-2; y += 2 {
		id, ok := h.HitTest(core.Point{X: bounds.X + bounds.Width/2, Y: y})
		if !ok {
			continue
		}
		if _, ok := ids[id]; ok {
			return true
		}
	}
	return false
}
