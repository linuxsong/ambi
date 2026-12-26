package dev_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestOverflowRowBlackBoxResizeBadgeMenuAndCrossWindow(t *testing.T) {
	t.Parallel()

	t.Run("resize_fixed_width_badge_converges_and_overlay_menu_clicks", func(t *testing.T) {
		t.Parallel()
		ovState := core.NewOverflowState()
		menuOpen := core.NewState(false)
		trigRef := core.NewRef()
		clickedMenuItems := make([]int, 0, 4)

		itemStyle := core.NewStyle().Width(80).Height(28).Build()
		trigStyle := core.NewStyle().Width(48).Height(28).Build()
		rowStyle := core.NewStyle().WidthPercent(100).Height(32).Gap(4).Build()

		buildRoot := core.Func(func(cx *core.Cx) core.Element {
			items := make([]core.OverflowItemSpec, 5)
			for i := range items {
				idx := i
				items[i] = core.OverflowItemSpec{
					Kind:     core.OverflowItemNormal,
					Priority: 10 - idx,
					Child:    core.Div().ID(fmt.Sprintf("item-%d", idx)).Style(itemStyle).Focusable(true),
				}
			}
			trigger := core.Div().
				ID("more-trigger").
				Ref(trigRef).
				Style(trigStyle).
				Focusable(true).
				OnClick(func(*core.Cx) {
					menuOpen.Set(!menuOpen.Peek())
				}).
				Child(core.Func(func(cx *core.Cx) core.Element {
					return core.Text(fmt.Sprintf("+%d", ovState.OverflowCount(cx))).ID("more-badge")
				}))

			var menu core.Element
			if menuOpen.Get(cx) {
				menu = core.Overlay(core.OverlaySpec{
					AnchorRef:       trigRef,
					TriggerRef:      trigRef,
					Placement:       core.OverlayBelow,
					Gap:             4,
					DismissOnEscape: true,
					OnDismiss:       func(*core.Cx) { menuOpen.Set(false) },
					Content: func(cx *core.Cx) core.Element {
						collapsed := ovState.Collapsed(cx)
						rows := make([]core.Element, 0, len(collapsed))
						for _, idx := range collapsed {
							itemIdx := idx
							rows = append(rows, core.Div().
								ID(fmt.Sprintf("menu-item-%d", itemIdx)).
								Style(core.NewStyle().Width(100).Height(24).Build()).
								OnClick(func(*core.Cx) {
									clickedMenuItems = append(clickedMenuItems, itemIdx)
									menuOpen.Set(false)
								}).
								Child(core.Text(fmt.Sprintf("Item %d", itemIdx))))
						}
						return core.Column(rows...).ID("overflow-menu").Style(core.NewStyle().Width(100).Build())
					},
				})
			}

			return core.Column(
				core.OverflowRow(core.OverflowRowSpec{
					Items:           items,
					OverflowTrigger: trigger,
					State:           ovState,
				}).ID("toolbar").Style(rowStyle),
				menu,
			).Style(core.NewStyle().WidthPercent(100).HeightPercent(100).Build())
		})

		h := dev.NewHeadless(buildRoot, dev.WithSize(500, 240))
		defer h.Close()

		// Wide layout: all 5 items fit, trigger hidden (excluded from visible Inspect index), no overflow.
		if ovState.PeekHasOverflow() || ovState.PeekOverflowCount() != 0 || ovState.PeekCollapsed() != nil {
			t.Fatalf("wide state: has=%v count=%d collapsed=%v", ovState.PeekHasOverflow(), ovState.PeekOverflowCount(), ovState.PeekCollapsed())
		}
		if _, err := dev.Inspect(h, "more-trigger"); err == nil {
			t.Fatal("expected OverflowTrigger hidden and absent from Inspect when all items fit")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental wide: %v", err)
		}

		// Narrow layout: 240px fits two 80px items + 48px trigger + 2*4px gaps = 216px; items 2,3,4 collapse.
		paintsBefore := h.Counters().Paints
		h.Resize(240, 240, 1)
		h.Settle()
		if delta := h.Counters().Paints - paintsBefore; delta > 2 {
			t.Fatalf("fixed-width badge settle paints = %d, want <= 2", delta)
		}
		wantCollapsed := []int{2, 3, 4}
		if !slices.Equal(ovState.PeekCollapsed(), wantCollapsed) {
			t.Fatalf("collapsed = %v, want %v", ovState.PeekCollapsed(), wantCollapsed)
		}
		badge, err := dev.Inspect(h, "more-badge")
		if err != nil {
			t.Fatalf("Inspect(more-badge): %v", err)
		}
		if badge.Text == nil || badge.Text.Content != "+3" {
			t.Fatalf("badge text = %+v, want %q", badge.Text, "+3")
		}
		if _, err := dev.Inspect(h, "item-2"); err == nil {
			t.Fatal("collapsed item-2 must be hidden and absent from Inspect")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental narrow: %v", err)
		}

		// Open overflow menu by clicking trigger, then click collapsed item 3, then reopen and dismiss with Escape.
		if err := h.Click("more-trigger"); err != nil {
			t.Fatalf("Click(more-trigger): %v", err)
		}
		h.Settle()
		if _, err := dev.Inspect(h, "overflow-menu"); err != nil {
			t.Fatalf("Inspect(overflow-menu): %v", err)
		}
		if err := h.Click("menu-item-3"); err != nil {
			t.Fatalf("Click(menu-item-3): %v", err)
		}
		h.Settle()
		if !slices.Equal(clickedMenuItems, []int{3}) {
			t.Fatalf("clickedMenuItems = %v, want [3]", clickedMenuItems)
		}
		if err := h.Click("more-trigger"); err != nil {
			t.Fatalf("reopen Click(more-trigger): %v", err)
		}
		h.Settle()
		h.Press(core.KeyEscape)
		h.Settle()
		if _, err := dev.Inspect(h, "overflow-menu"); err == nil {
			t.Fatal("overflow-menu should be dismissed after Escape")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after menu workflow: %v", err)
		}
	})

	t.Run("shared_app_cross_window_reactive_update", func(t *testing.T) {
		t.Parallel()
		app := core.NewApp()
		ovState := core.NewOverflowState()
		itemStyle := core.NewStyle().Width(100).Height(24).Build()
		trigStyle := core.NewStyle().Width(40).Height(24).Build()

		w1 := dev.NewHeadlessApp(app,
			dev.WithRoot(core.OverflowRow(core.OverflowRowSpec{
				Items: []core.OverflowItemSpec{
					{Priority: 3, Child: core.Div().Style(itemStyle)},
					{Priority: 2, Child: core.Div().Style(itemStyle)},
					{Priority: 1, Child: core.Div().Style(itemStyle)},
				},
				OverflowTrigger: core.Div().Style(trigStyle),
				State:           ovState,
			}).Style(core.NewStyle().WidthPercent(100).Height(32).Build())),
			dev.WithSize(400, 100),
		)
		w2 := dev.NewHeadlessApp(app,
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Text(fmt.Sprintf("collapsed=%d", ovState.OverflowCount(cx))).ID("mirror")
			})),
			dev.WithSize(200, 100),
		)
		defer w2.Close()

		w1.Resize(160, 100, 1)
		w2.Settle()
		mirror, err := dev.Inspect(w2, "mirror")
		if err != nil {
			t.Fatalf("Inspect(mirror): %v", err)
		}
		if mirror.Text == nil || mirror.Text.Content != "collapsed=2" {
			t.Fatalf("mirror text = %+v, want %q", mirror.Text, "collapsed=2")
		}
		if err := w1.VerifyIncremental(); err != nil {
			t.Fatalf("w1 VerifyIncremental: %v", err)
		}
		if err := w2.VerifyIncremental(); err != nil {
			t.Fatalf("w2 VerifyIncremental: %v", err)
		}

		// Closing w1 unbinds ovState and updates w2 to collapsed=0.
		w1.Close()
		w2.Settle()
		mirror, err = dev.Inspect(w2, "mirror")
		if err != nil {
			t.Fatalf("Inspect(mirror) after w1 close: %v", err)
		}
		if mirror.Text == nil || mirror.Text.Content != "collapsed=0" {
			t.Fatalf("mirror text after close = %+v, want %q", mirror.Text, "collapsed=0")
		}
		if ovState.Attached() || ovState.NodeID() != 0 {
			t.Fatalf("ovState must be detached after w1 close: attached=%v id=%d", ovState.Attached(), ovState.NodeID())
		}
	})
}
