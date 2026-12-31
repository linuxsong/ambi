package widgets_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func buildDeepSubmenu(levels int) widgets.MenuItem {
	leaf := widgets.MenuItem{ID: "leaf", Title: "Leaf"}
	cur := widgets.MenuSubmenu(fmt.Sprintf("Level %d", levels), leaf)
	cur.ID = fmt.Sprintf("lvl%d", levels)
	for i := levels - 1; i >= 1; i-- {
		next := widgets.MenuSubmenu(fmt.Sprintf("Level %d", i), cur)
		next.ID = fmt.Sprintf("lvl%d", i)
		cur = next
	}
	return cur
}

func TestMenuNestedEightLevelsAndTruncation(t *testing.T) {
	t.Parallel()
	h := dev.NewHeadless(
		widgets.MenuButton("Deep",
			buildDeepSubmenu(9),
			widgets.MenuSubmenu("Empty"),
		).ID("mb").Element(),
		dev.WithSize(1600, 600),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	btnInfo, err := dev.Inspect(h, "mb")
	if err != nil {
		t.Fatalf("Inspect(mb): %v", err)
	}
	h.Focus(btnInfo.NodeID)
	h.Settle()
	h.Press(core.KeyDown)

	// Depth 0 is root menu; opening 7 submenus reaches depth 7 (8th menu level total).
	path := "mb/menu/lvl1"
	for d := 1; d <= 7; d++ {
		h.Press(core.KeyRight)
		menuPath := path + "/menu"
		if _, ok := h.SemanticTree().Find(menuPath); !ok {
			t.Fatalf("expected submenu at depth %d (%s)", d, menuPath)
		}
		path = fmt.Sprintf("%s/lvl%d", menuPath, d+1)
	}

	// Attempting to open a 9th level must be truncated (lvl8 has no submenu).
	h.Press(core.KeyRight)
	if _, ok := h.SemanticTree().Find(path + "/menu"); ok {
		t.Fatalf("9th menu level (%s/menu) must be truncated", path)
	}

	// Empty submenu keeps HasPopup=PopupMenu, is Disabled, and clicking does not close root menu.
	for range 7 {
		h.Press(core.KeyEscape)
	}
	emptySem, ok := h.SemanticTree().Find("mb/menu/item1")
	if !ok || !emptySem.Disabled() || emptySem.HasPopup() != core.PopupMenu {
		t.Fatalf("empty submenu sem mismatch: ok=%v disabled=%v popup=%v", ok, emptySem.Disabled(), emptySem.HasPopup())
	}
	if err := h.ClickPath("mb/menu/item1"); err != nil {
		t.Fatalf("ClickPath(empty submenu): %v", err)
	}
	h.Settle()
	if _, ok := h.SemanticTree().Find("mb/menu"); !ok {
		t.Fatal("clicking disabled empty submenu must not close root menu")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestMenuNestedDepth7SeparatorOnlySubmenuDisabled(t *testing.T) {
	t.Parallel()
	sepLeaf := widgets.MenuSubmenu("SepOnly", widgets.MenuSeparator, widgets.MenuSeparator)
	sepLeaf.ID = "sep7"
	cur := sepLeaf
	for i := 7; i >= 1; i-- {
		next := widgets.MenuSubmenu(fmt.Sprintf("Level %d", i), cur)
		next.ID = fmt.Sprintf("lvl%d", i)
		cur = next
	}
	h := dev.NewHeadless(
		widgets.MenuButton("DeepSep", cur).ID("ds").Element(),
		dev.WithSize(1600, 600),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	btnInfo, err := dev.Inspect(h, "ds")
	if err != nil {
		t.Fatalf("Inspect(ds): %v", err)
	}
	h.Focus(btnInfo.NodeID)
	h.Settle()
	h.Press(core.KeyDown)
	path := "ds/menu/lvl1"
	for d := 1; d <= 6; d++ {
		h.Press(core.KeyRight)
		path = fmt.Sprintf("%s/menu/lvl%d", path, d+1)
	}
	h.Press(core.KeyRight)
	sep7Path := path + "/menu/sep7"
	sem, ok := h.SemanticTree().Find(sep7Path)
	if !ok || !sem.Disabled() || sem.HasPopup() != core.PopupNone {
		t.Fatalf("depth-7 separator-only submenu %q must be disabled without HasPopup, got ok=%v disabled=%v popup=%v", sep7Path, ok, sem.Disabled(), sem.HasPopup())
	}
	if err := h.ClickPath(sep7Path); err != nil {
		t.Fatalf("ClickPath(%s): %v", sep7Path, err)
	}
	h.Settle()
	if _, ok := h.SemanticTree().Find(path + "/menu"); !ok {
		t.Fatal("clicking disabled depth-7 separator-only submenu must not close its parent menu")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestMenuNestedRTLHoverDelayClickAndDynamicInvalidation(t *testing.T) {
	t.Parallel()

	t.Run("rtl_arrow_mirror_and_placement", func(t *testing.T) {
		t.Parallel()
		var picked string
		h := dev.NewHeadless(
			core.Div(
				widgets.MenuButton("Open",
					widgets.MenuItem{
						ID:    "export",
						Title: "Export",
						Items: []widgets.MenuItem{
							{ID: "pdf", Title: "PDF", OnSelect: func(*core.Cx) { picked = "pdf" }},
						},
					},
				).ID("mb").Element(),
			).Style(core.NewStyle().WidthPercent(100).Row().JustifyContent(core.Center).Padding(40).Build()),
			dev.WithSize(600, 360),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
		)
		defer h.Close()

		btnInfo, err := dev.Inspect(h, "mb")
		if err != nil {
			t.Fatalf("Inspect(mb): %v", err)
		}
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)

		// In RTL, ArrowLeft opens the trailing submenu toward the left.
		h.Press(core.KeyLeft)
		rootMenu, err := dev.InspectPath(h, "mb/menu")
		if err != nil {
			t.Fatalf("InspectPath(mb/menu): %v", err)
		}
		subMenu, err := dev.InspectPath(h, "mb/menu/export/menu")
		if err != nil {
			t.Fatalf("InspectPath(mb/menu/export/menu): %v", err)
		}
		if subMenu.Bounds.X >= rootMenu.Bounds.X {
			t.Fatalf("RTL submenu should open to the left of root menu: sub=%+v root=%+v", subMenu.Bounds, rootMenu.Bounds)
		}

		// ArrowRight closes the submenu in RTL.
		h.Press(core.KeyRight)
		if _, ok := h.SemanticTree().Find("mb/menu/export/menu"); ok {
			t.Fatal("RTL ArrowRight must close submenu")
		}

		// Re-open with Enter and activate leaf item.
		h.Press(core.KeyEnter)
		h.Press(core.KeyEnter)
		if picked != "pdf" {
			t.Fatalf("picked = %q, want pdf", picked)
		}
		if _, ok := h.SemanticTree().Find("mb/menu"); ok {
			t.Fatal("activating nested leaf must close entire menu tree")
		}
	})

	t.Run("hover_delay_sibling_switch_click_toggle_and_invalidation", func(t *testing.T) {
		t.Parallel()
		includeSub := core.NewState(true)
		var picked string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				items := []widgets.MenuItem{
					{ID: "plain", Title: "Plain"},
				}
				if includeSub.Get(cx) {
					items = append(items, widgets.MenuItem{
						ID:    "sub",
						Title: "Submenu",
						Items: []widgets.MenuItem{
							{ID: "child", Title: "Child Action", OnSelect: func(*core.Cx) { picked = "child" }},
						},
					})
				}
				return widgets.MenuButton("Menu", items...).ID("mb").Private().Element()
			}),
			dev.WithSize(600, 360),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("mb"); err != nil {
			t.Fatalf("Click(mb): %v", err)
		}
		h.Settle()

		// Hovering submenu row waits 100ms before opening.
		if err := h.HoverPath("mb/menu/sub"); err != nil {
			t.Fatalf("HoverPath(mb/menu/sub): %v", err)
		}
		h.Advance(50 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu/sub/menu"); ok {
			t.Fatal("submenu must not open before 100ms hover delay")
		}
		h.Advance(60 * time.Millisecond)
		h.Settle()
		subSem, ok := h.SemanticTree().Find("mb/menu/sub/menu")
		if !ok || !subSem.Private() {
			t.Fatalf("submenu must open after 100ms with inherited privacy, got ok=%v priv=%v", ok, subSem.Private())
		}

		// Outside click closes the entire nested menu tree.
		h.ClickAt(core.Point{X: 550, Y: 300})
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu"); ok {
			t.Fatal("outside click must dismiss nested menu tree")
		}

		// Re-open, click submenu row toggles open/closed.
		if err := h.Click("mb"); err != nil {
			t.Fatalf("Click(mb) #2: %v", err)
		}
		h.Settle()
		if err := h.ClickPath("mb/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) open: %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu/sub/menu"); !ok {
			t.Fatal("clicking submenu row must open it")
		}
		if err := h.ClickPath("mb/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) close: %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu/sub/menu"); ok {
			t.Fatal("clicking open submenu row must close it")
		}

		// Dynamic removal of active submenu item prunes submenu without crashing.
		if err := h.ClickPath("mb/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) reopen: %v", err)
		}
		h.Settle()
		includeSub.Set(false)
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu/sub/menu"); ok {
			t.Fatal("removed submenu item must prune open submenu")
		}
		includeSub.Set(true)
		h.Settle()
		if err := h.ClickPath("mb/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) final: %v", err)
		}
		h.Settle()
		if err := h.ClickPath("mb/menu/sub/menu/child"); err != nil {
			t.Fatalf("ClickPath(child): %v", err)
		}
		h.Settle()
		if picked != "child" {
			t.Fatalf("picked = %q, want child", picked)
		}
	})
}
