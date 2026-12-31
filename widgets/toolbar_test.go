package widgets_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestToolbarPriorityOverflowSeparatorAndRoving(t *testing.T) {
	t.Parallel()

	t.Run("dynamic_priority_overflow_separator_dedup_and_resize_recovery", func(t *testing.T) {
		t.Parallel()
		var invoked []string
		ref := core.NewRef()
		gk := core.NewGlobalKey()
		customStrings := widgets.NewStrings(widgets.Strings{MoreOptions: "Extra Commands"})
		width := core.NewState[float32](520)

		h := dev.NewHeadless(
			widgets.WithStrings(customStrings, core.Func(func(cx *core.Cx) core.Element {
				btn := func(id, text string) core.Element {
					return widgets.Button(text).ID(id).Style(core.NewStyle().Width(80).Build()).
						OnClick(func(*core.Cx) { invoked = append(invoked, "bar:"+id) }).Element()
				}
				return core.Div(
					widgets.Toolbar().
						ID("tb").ScopeID("ts").Key("tk").GlobalKey(gk).Ref(ref).Private().
						Label("Editor Actions").
						Style(core.NewStyle().Width(width.Get(cx)).Build()).
						Item(widgets.ToolbarItem(btn("cut", "Cut")).Priority(widgets.ToolbarPriorityHigh).
							Overflow(widgets.MenuItem{ID: "cut", Title: "Cut", OnSelect: func(*core.Cx) { invoked = append(invoked, "ov:cut") }})).
						Separator().
						Item(widgets.ToolbarItem(btn("copy", "Copy")).Priority(widgets.ToolbarPriorityDefault).
							Overflow(widgets.MenuSeparator, widgets.MenuItem{ID: "copy", Title: "Copy", OnSelect: func(*core.Cx) { invoked = append(invoked, "ov:copy") }})).
						Separator().
						Separator().
						Item(widgets.ToolbarItem(btn("paste", "Paste")).Priority(widgets.ToolbarPriorityLow).
							Overflow(widgets.MenuItem{ID: "paste", Title: "Paste", OnSelect: func(*core.Cx) { invoked = append(invoked, "ov:paste") }})).
						Spacer().
						Item(widgets.ToolbarItem(nil)).
						Item(widgets.ToolbarItem(btn("save", "Save")).Pin()).
						Paint(core.PaintBindings{}).
						Element(),
				).Style(core.NewStyle().WidthPercent(100).Build())
			})),
			dev.WithSize(600, 320),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		tbSem, ok := h.SemanticTree().Find("ts/tb")
		if !ok || tbSem.Role() != core.RoleToolbar || tbSem.Orientation() != core.OrientationHorizontal || tbSem.Label() != "Editor Actions" || !tbSem.Private() {
			t.Fatalf("toolbar sem mismatch: ok=%v role=%q orient=%v label=%q priv=%v", ok, tbSem.Role(), tbSem.Orientation(), tbSem.Label(), tbSem.Private())
		}
		if !ref.NodeID().Valid() {
			t.Fatal("toolbar Ref must bind to root OverflowRow")
		}

		// Wide: all items fit, overflow trigger stays hidden.
		if _, err := dev.InspectPath(h, "ts/tb/overflow"); err == nil {
			t.Fatal("overflow trigger must be hidden when all items fit")
		}

		// Narrow: Paste (low) and Copy (default) collapse; Save (pinned) and Cut (high) remain visible.
		width.Set(230)
		h.Settle()
		moreInfo, err := dev.InspectPath(h, "ts/tb/overflow")
		if err != nil {
			t.Fatalf("overflow trigger must appear when narrowed: %v", err)
		}
		moreSem, ok := h.SemanticTree().Find("ts/tb/overflow")
		if !ok || moreSem.Label() != "Extra Commands" || moreSem.HasPopup() != core.PopupMenu {
			t.Fatalf("overflow trigger sem mismatch: ok=%v label=%q popup=%v", ok, moreSem.Label(), moreSem.HasPopup())
		}
		moreWidthBefore := moreInfo.Bounds.Width

		if err := h.ClickPath("ts/tb/overflow"); err != nil {
			t.Fatalf("ClickPath(overflow): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("ts/tb/overflow/menu/paste"); !ok {
			t.Fatal("collapsed low-priority Paste must appear in overflow menu")
		}
		if err := h.ClickPath("ts/tb/overflow/menu/paste"); err != nil {
			t.Fatalf("ClickPath(ov:paste): %v", err)
		}
		h.Settle()
		if !slices.Equal(invoked, []string{"ov:paste"}) {
			t.Fatalf("invoked = %v, want [ov:paste]", invoked)
		}

		// Trigger main-axis width must remain stable across open/close/resize cycles.
		width.Set(220)
		h.Settle()
		moreAfter, err := dev.InspectPath(h, "ts/tb/overflow")
		if err != nil {
			t.Fatalf("InspectPath(overflow) after resize: %v", err)
		}
		if moreAfter.Bounds.Width != moreWidthBefore {
			t.Fatalf("overflow trigger width changed from %v to %v", moreWidthBefore, moreAfter.Bounds.Width)
		}

		// Widening back while menu is open closes menu automatically.
		if err := h.ClickPath("ts/tb/overflow"); err != nil {
			t.Fatalf("ClickPath(overflow) reopen: %v", err)
		}
		h.Settle()
		width.Set(520)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ts/tb/overflow/menu"); ok {
			t.Fatal("widening toolbar so nothing overflows must close overflow menu")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("static_overflow_items_vertical_roving_and_disabled", func(t *testing.T) {
		t.Parallel()
		var picked string
		disabled := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Toolbar(
					widgets.Button("One").ID("b1").Element(),
					widgets.Button("Two").ID("b2").Element(),
				).ID("vtb").Vertical().Label("Side Tools").Disabled(disabled.Get(cx)).
					OverflowItems(
						widgets.MenuItem{ID: "settings", Title: "Settings", OnSelect: func(*core.Cx) { picked = "settings" }},
					).Element()
			}),
			dev.WithSize(300, 400),
		)
		defer h.Close()

		tbSem, ok := h.SemanticTree().Find("vtb")
		if !ok || tbSem.Orientation() != core.OrientationVertical {
			t.Fatalf("vertical toolbar sem mismatch: ok=%v orient=%v", ok, tbSem.Orientation())
		}
		// AlwaysShowOverflow keeps trigger visible even with plenty of vertical space.
		moreInfo, err := dev.InspectPath(h, "vtb/overflow")
		if err != nil {
			t.Fatalf("static OverflowItems must keep overflow trigger visible: %v", err)
		}

		b1Info, err := dev.Inspect(h, "b1")
		if err != nil {
			t.Fatalf("Inspect(b1): %v", err)
		}
		b2Info, err := dev.Inspect(h, "b2")
		if err != nil {
			t.Fatalf("Inspect(b2): %v", err)
		}

		// Vertical RovingGroup: ArrowDown moves b1 -> b2 -> overflow, Wrap returns to b1.
		h.Focus(b1Info.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		if h.FocusedNode() != b2Info.NodeID {
			t.Fatalf("vertical roving Down moved to %d, want b2 %d", h.FocusedNode(), b2Info.NodeID)
		}
		h.Press(core.KeyDown)
		if h.FocusedNode() != moreInfo.NodeID {
			t.Fatalf("vertical roving Down moved to %d, want overflow %d", h.FocusedNode(), moreInfo.NodeID)
		}
		// On vertical toolbar, ArrowDown continues roving instead of opening menu.
		h.Press(core.KeyDown)
		if h.FocusedNode() != b1Info.NodeID {
			t.Fatalf("vertical roving Wrap moved to %d, want b1 %d", h.FocusedNode(), b1Info.NodeID)
		}
		if _, ok := h.SemanticTree().Find("vtb/overflow/menu"); ok {
			t.Fatal("vertical toolbar ArrowDown must rove instead of opening overflow menu")
		}

		// End jumps to overflow trigger; Enter opens menu and activates Settings.
		h.Press(core.KeyEnd)
		if h.FocusedNode() != moreInfo.NodeID {
			t.Fatalf("End moved to %d, want overflow %d", h.FocusedNode(), moreInfo.NodeID)
		}
		h.Press(core.KeyEnter)
		h.Press(core.KeyEnter)
		if picked != "settings" {
			t.Fatalf("picked = %q, want settings", picked)
		}

		// Disabling closes open overflow menu.
		h.Focus(moreInfo.NodeID)
		h.Settle()
		h.Press(core.KeySpace)
		disabled.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("vtb/overflow/menu"); ok {
			t.Fatal("disabling toolbar must close open overflow menu")
		}
	})

	t.Run("horizontal_overflow_none_no_panic_and_nil_receivers", func(t *testing.T) {
		t.Parallel()
		var nilTB *widgets.ToolbarElement
		if nilTB.Horizontal().Vertical().Label("x").Disabled(true).Child(nil).Item(nil).Items(nil).
			Separator().Spacer().OverflowMode(widgets.ToolbarOverflowNone).OverflowItems().
			Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").Key("k").
			GlobalKey(core.GlobalKey{}).Element() != nil {
			t.Fatal("nil ToolbarElement chain must return nil")
		}
		var nilItem *widgets.ToolbarItemElement
		if nilItem.Priority(1).Pin().Overflow() != nil {
			t.Fatal("nil ToolbarItemElement chain must return nil")
		}

		h := dev.NewHeadless(
			widgets.Toolbar().ID("plain").Horizontal().
				OverflowMode(widgets.ToolbarOverflowNone).
				Items(
					widgets.ToolbarItem(widgets.Button("A").ID("a").Element()).Priority(widgets.ToolbarPriorityLow),
					widgets.ToolbarSeparator(),
					widgets.ToolbarSpacer(),
					widgets.ToolbarItem(widgets.Button("B").ID("b").Element()).Priority(widgets.ToolbarPriorityHigh),
				).Element(),
			dev.WithSize(400, 120),
		)
		defer h.Close()

		if _, err := dev.InspectPath(h, "plain/overflow"); err == nil {
			t.Fatal("ToolbarOverflowNone without static OverflowItems must omit overflow trigger")
		}
		aInfo, err := dev.Inspect(h, "a")
		if err != nil {
			t.Fatalf("Inspect(a): %v", err)
		}
		bInfo, err := dev.Inspect(h, "b")
		if err != nil {
			t.Fatalf("Inspect(b): %v", err)
		}
		h.Focus(aInfo.NodeID)
		h.Settle()
		h.Press(core.KeyRight)
		if h.FocusedNode() != bInfo.NodeID {
			t.Fatalf("horizontal roving Right moved to %d, want b %d", h.FocusedNode(), bInfo.NodeID)
		}
		h.Press(core.KeyHome)
		if h.FocusedNode() != aInfo.NodeID {
			t.Fatalf("Home moved to %d, want a %d", h.FocusedNode(), aInfo.NodeID)
		}
	})

	t.Run("r1_shrink_entries_while_overflow_open_and_separator_only_static", func(t *testing.T) {
		t.Parallel()
		itemCount := core.NewState(5)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				n := itemCount.Get(cx)
				tb := widgets.Toolbar().ID("shrink").Style(core.NewStyle().Width(180).Build())
				for i := range n {
					id := "it" + string(rune('0'+i))
					tb.Item(widgets.ToolbarItem(
						widgets.Button(id).ID(id).Style(core.NewStyle().Width(70).Build()).Element(),
					).Priority(widgets.ToolbarPriority(10 - i)).Overflow(
						widgets.MenuItem{ID: "ov-" + id, Title: id},
					))
				}
				return core.Column(
					tb.Element(),
					widgets.Toolbar().ID("sep-only").OverflowItems(widgets.MenuSeparator).Element(),
				)
			}),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		// Separator-only static OverflowItems must not show overflow trigger.
		if _, err := dev.InspectPath(h, "sep-only/overflow"); err == nil {
			t.Fatal("separator-only OverflowItems must not keep overflow trigger visible")
		}
		if err := h.ClickPath("shrink/overflow"); err != nil {
			t.Fatalf("ClickPath(shrink/overflow): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("shrink/overflow/menu"); !ok {
			t.Fatal("expected overflow menu open before shrinking entries")
		}
		// Shrinking entries from 5 to 1 while overflow menu is open must not panic
		// on stale OverflowState.Collapsed indexes.
		itemCount.Set(1)
		h.Settle()
		if _, ok := h.SemanticTree().Find("shrink/overflow/menu"); ok {
			t.Fatal("overflow menu must close once narrowed entry list has no overflow")
		}
	})

	t.Run("r1_anonymous_sibling_toolbars_no_duplicate_id_and_vertical_beside", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Column(
				widgets.Toolbar(widgets.Button("A").Element()).OverflowItems(widgets.MenuItem{Title: "S1"}).Element(),
				widgets.Toolbar(widgets.Button("B").Element()).OverflowItems(widgets.MenuItem{Title: "S2"}).Element(),
				widgets.Toolbar(widgets.Button("V").Element()).ID("vert-tb").Vertical().
					OverflowItems(widgets.MenuItem{ID: "vs", Title: "Vert Item"}).Element(),
			),
			dev.WithSize(400, 400),
		)
		defer h.Close()

		if errs := h.Errors(); len(errs) > 0 {
			t.Fatalf("anonymous sibling toolbars must produce 0 errors, got %v", errs)
		}
		if err := h.ClickPath("vert-tb/overflow"); err != nil {
			t.Fatalf("ClickPath(vert-tb/overflow): %v", err)
		}
		h.Settle()
		moreInfo, err := dev.InspectPath(h, "vert-tb/overflow")
		if err != nil {
			t.Fatalf("InspectPath(vert-tb/overflow): %v", err)
		}
		menuInfo, err := dev.InspectPath(h, "vert-tb/overflow/menu")
		if err != nil {
			t.Fatalf("InspectPath(vert-tb/overflow/menu): %v", err)
		}
		if menuInfo.Bounds.X < moreInfo.Bounds.X+moreInfo.Bounds.Width-1 {
			t.Fatalf("vertical toolbar overflow menu should place beside trigger: menu=%+v trigger=%+v", menuInfo.Bounds, moreInfo.Bounds)
		}
	})

	t.Run("r3_unusable_overflow_entries_stay_pinned_without_dead_trigger", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.Toolbar().ID("tb-unusable").Style(core.NewStyle().Width(90).Build()).
				Item(widgets.ToolbarItem(
					widgets.Button("One").ID("u-one").Style(core.NewStyle().Width(70).Build()).Element(),
				).Priority(widgets.ToolbarPriorityLow).Overflow(widgets.MenuSeparator)).
				Item(widgets.ToolbarItem(
					widgets.Button("Two").ID("u-two").Style(core.NewStyle().Width(70).Build()).Element(),
				).Priority(widgets.ToolbarPriorityLow).Overflow(widgets.MenuRadioGroup("a").OnSelect(nil))).
				Element(),
			dev.WithSize(400, 200),
		)
		defer h.Close()

		if _, err := dev.InspectPath(h, "tb-unusable/overflow"); err == nil {
			t.Fatal("toolbar with only unusable per-item overflow entries must not display overflow trigger")
		}
		for _, id := range []string{"u-one", "u-two"} {
			info, err := dev.Inspect(h, id)
			if err != nil {
				t.Fatalf("item %q with unusable overflow entry must remain pinned and visible: %v", id, err)
			}
			if info.Hidden || info.Bounds.Width <= 0 {
				t.Fatalf("pinned item %q must remain visible with positive width, got hidden=%v bounds=%+v", id, info.Hidden, info.Bounds)
			}
		}
	})
}
