package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func buildNestedMenuItems(depth int, onLeaf func(*Cx)) []MenuItem {
	items := []MenuItem{{ID: "leaf", Title: "Leaf", OnSelect: onLeaf}}
	for d := depth - 1; d >= 1; d-- {
		items = []MenuItem{
			{ID: fmt.Sprintf("sub%d", d), Title: fmt.Sprintf("Sub %d", d), Items: items},
			{ID: fmt.Sprintf("other%d", d), Title: fmt.Sprintf("Other %d", d)},
		}
	}
	return items
}

func TestMenuNestedEightLevelsAndTruncation(t *testing.T) {
	if sz := unsafe.Sizeof(menuState{}); sz > 96 {
		t.Fatalf("unsafe.Sizeof(menuState{}) = %d, want <= 96", sz)
	}
	var closed menuState
	if closed.stack != nil {
		t.Fatal("closed menuState must not allocate menuStack")
	}

	t.Run("eight levels keyboard navigation and escape unwind", func(t *testing.T) {
		hits := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(buildNestedMenuItems(maxMenuDepth, func(*Cx) { hits++ })...))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 1200, Height: 600, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/btn")
		must(t, h.Press("enter"))
		path := "root/btn/menu"
		for d := 1; d < maxMenuDepth; d++ {
			parentID := fmt.Sprintf("%s/sub%d", path, d)
			n := h.Find(parentID)
			if n == nil || n.HasPopup != "menu" || n.Expanded == nil || *n.Expanded {
				t.Fatalf("depth %d collapsed parent %q = %+v", d, parentID, n)
			}
			must(t, h.Press("right"))
			path = parentID + "/menu"
			n = h.Find(parentID)
			if n == nil || n.HasPopup != "menu" || n.Expanded == nil || !*n.Expanded {
				t.Fatalf("depth %d expanded parent %q = %+v", d, parentID, n)
			}
			if h.Find(path) == nil {
				t.Fatalf("depth %d submenu %q did not open", d, path)
			}
		}
		leaf := h.Find(path + "/leaf")
		if leaf == nil || leaf.HasPopup != "" || leaf.Expanded != nil {
			t.Fatalf("deepest leaf = %+v, want no HasPopup/Expanded", leaf)
		}

		// Escape unwinds one level at a time until focus returns to opener.
		for d := maxMenuDepth - 1; d >= 1; d-- {
			must(t, h.Press("escape"))
			if h.Find(path) != nil {
				t.Fatalf("Escape did not close depth %d (%q)", d, path)
			}
			path = strings.TrimSuffix(path, fmt.Sprintf("/sub%d/menu", d))
			if h.Find(path) == nil {
				t.Fatalf("Escape closed parent %q prematurely", path)
			}
		}
		must(t, h.Press("escape"))
		if h.Find("root/btn/menu") != nil || h.Focused() != "root/btn" {
			t.Fatalf("final Escape left menu open or wrong focus=%q", h.Focused())
		}
		h.do(func() {
			if st := h.w.states["root/btn"]; st != nil && st.menu != nil && st.menu.stack != nil {
				t.Fatal("closing menu leaked menuStack")
			}
		})

		// Re-open, drill to level 8, activate leaf.
		must(t, h.Press("enter"))
		for range maxMenuDepth - 1 {
			must(t, h.Press("enter"))
		}
		must(t, h.Press("enter"))
		if hits != 1 || h.Find("root/btn/menu") != nil {
			t.Fatalf("leaf activate hits=%d menuOpen=%v", hits, h.Find("root/btn/menu") != nil)
		}
		noErrors(t, h)
	})

	t.Run("nine levels popup truncates and reports error", func(t *testing.T) {
		hits := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(buildNestedMenuItems(maxMenuDepth+1, func(*Cx) { hits++ })...))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 1200, Height: 600, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/btn")
		must(t, h.Press("enter"))
		errs := h.Errors()
		if !slices.ContainsFunc(errs, func(err error) bool { return strings.Contains(err.Error(), "maximum depth") }) {
			t.Fatalf("expected maximum depth error, got %v", errs)
		}
		path := "root/btn/menu"
		for d := 1; d < maxMenuDepth; d++ {
			must(t, h.Press("right"))
			path = fmt.Sprintf("%s/sub%d/menu", path, d)
		}
		truncated := fmt.Sprintf("%s/sub%d", path, maxMenuDepth)
		n := h.Find(truncated)
		if n == nil || n.HasPopup != "" || n.Expanded != nil {
			t.Fatalf("truncated 9th level item = %+v, want leaf", n)
		}
		if h.Find(truncated+"/menu") != nil {
			t.Fatal("9th level submenu must not open")
		}
	})

	t.Run("menubar leaf right and root left switch top-level menus", func(t *testing.T) {
		h, _ := newMenuBarTest(t)
		setMenuBarTestMenus(t, h,
			Menu{Title: "First", Items: []MenuItem{
				MenuSubmenu("L1",
					MenuSubmenu("L2",
						MenuItem{ID: "leaf", Title: "Leaf", Action: menuBarTestChoose},
					),
				),
			}},
			Menu{Title: "Second", Items: []MenuItem{{Title: "Item"}}},
		)
		must(t, h.Press("f10"))
		must(t, h.Press("right"))
		must(t, h.Press("right"))
		if h.Find("menubar/menu0/menu/item0/menu/item0/menu/leaf") == nil {
			t.Fatal("3-level menubar submenu did not open")
		}
		// Right on leaf inside nested submenu advances to next top-level menu.
		must(t, h.Press("right"))
		checkMenuBarTitle(t, h, "menubar/menu1", "Second", true)
		// Left at focusDepth 0 moves back to previous top-level menu.
		must(t, h.Press("left"))
		checkMenuBarTitle(t, h, "menubar/menu0", "First", true)
		noErrors(t, h)
	})
}

func TestMenuNestedRTLAndFlipInheritance(t *testing.T) {
	t.Run("LTR flip propagates leftward across three levels", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(460).Top(20).Width(80).Menu(
					MenuItem{ID: "s1", Title: "Level 1", Items: []MenuItem{
						{ID: "s2", Title: "Level 2", Items: []MenuItem{
							{ID: "leaf", Title: "Leaf"},
						}},
					}},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 560, Height: 300, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/btn")
		must(t, h.Press("enter"))
		must(t, h.Press("right"))
		must(t, h.Press("right"))
		r0 := mustBounds(t, h, "root/btn/menu")
		r1 := mustBounds(t, h, "root/btn/menu/s1/menu")
		r2 := mustBounds(t, h, "root/btn/menu/s1/menu/s2/menu")
		if r1.X >= r0.X || r2.X >= r1.X {
			t.Fatalf("expected flipped chain moving left: r0=%+v r1=%+v r2=%+v", r0, r1, r2)
		}
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if !ms.level(1).flipped || !ms.level(2).flipped {
				t.Fatalf("expected levels 1 and 2 flipped: l1=%+v l2=%+v", ms.level(1), ms.level(2))
			}
		})
		noErrors(t, h)
	})

	t.Run("RTL mirrors navigation and propagates rightward flip", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(10).Top(20).Width(80).Menu(
					MenuItem{ID: "s1", Title: "Level 1", Items: []MenuItem{
						{ID: "s2", Title: "Level 2", Items: []MenuItem{
							{ID: "leaf", Title: "Leaf"},
						}},
					}},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 560, Height: 300, LayoutDirection: LayoutDirectionRightToLeft, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/btn")
		must(t, h.Press("enter"))
		must(t, h.Press("left"))
		must(t, h.Press("left"))
		r0 := mustBounds(t, h, "root/btn/menu")
		r1 := mustBounds(t, h, "root/btn/menu/s1/menu")
		r2 := mustBounds(t, h, "root/btn/menu/s1/menu/s2/menu")
		if r1.X <= r0.X || r2.X <= r1.X {
			t.Fatalf("expected RTL flipped chain moving right: r0=%+v r1=%+v r2=%+v", r0, r1, r2)
		}
		must(t, h.Press("right"))
		if h.Find("root/btn/menu/s1/menu/s2/menu") != nil || h.Find("root/btn/menu/s1/menu") == nil {
			t.Fatal("RTL Right did not close deepest submenu")
		}
		noErrors(t, h)
	})
}

func TestMenuSafeTriangleAimingCone(t *testing.T) {
	newAimTest := func(t *testing.T, dir LayoutDirection, btnX float32) *Headless {
		t.Helper()
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(btnX).Top(20).Width(120).Menu(
					MenuItem{ID: "parent", Title: "Parent", Items: []MenuItem{
						{ID: "c1", Title: "Child 1"},
						{ID: "c2", Title: "Child 2"},
						{ID: "c3", Title: "Child 3"},
						{ID: "c4", Title: "Child 4"},
					}},
					MenuItem{ID: "sib1", Title: "Sibling 1"},
					MenuItem{ID: "sib2", Title: "Sibling 2"},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 360, LayoutDirection: dir, ManualClock: true, verifyIncremental: true})
		t.Cleanup(h.Close)
		return h
	}

	t.Run("hover open delay and immediate click", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay - time.Millisecond)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("submenu opened before 100ms delay")
		}
		h.Advance(time.Millisecond)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("submenu did not open at 100ms delay")
		}
		// Clicking closes and re-opens immediately with zero delay.
		must(t, h.Click("root/btn/menu/parent"))
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("click did not close open submenu")
		}
		must(t, h.Click("root/btn/menu/parent"))
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("click did not open submenu with zero delay")
		}
		noErrors(t, h)
	})

	t.Run("diagonal move holds submenu until grace expires", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		// Move diagonally toward the submenu across the right edge of sib1.
		h.HoverAt(parent.X+parent.Width-12, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("aiming cone closed submenu during diagonal move")
		}
		if got := highlighted(h, "root/btn/menu"); got != "root/btn/menu/parent" {
			t.Fatalf("aiming cone switched highlight to %q", got)
		}
		h.Advance(menuAimGrace - time.Millisecond)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("submenu closed before 250ms grace expiry")
		}
		h.Advance(time.Millisecond)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("submenu stayed open after 250ms grace expiry")
		}
		if got := highlighted(h, "root/btn/menu"); got != "root/btn/menu/sib1" {
			t.Fatalf("after grace expiry highlighted %q, want sib1", got)
		}
		noErrors(t, h)
	})

	t.Run("reverse move cancels aiming cone immediately", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		xAim := parent.X + parent.Width - 12
		h.HoverAt(xAim, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("aiming cone did not hold submenu")
		}
		// Move left away from the submenu.
		h.HoverAt(xAim-10, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("moving away from submenu did not cancel aiming cone")
		}
		noErrors(t, h)
	})

	t.Run("returning from child cancels aiming cone immediately", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		child := mustBounds(t, h, "root/btn/menu/parent/menu")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		// Enter child submenu, traverse the 2px gap without wiping lastPointerDepth,
		// then return to sib1 along a path inside the original triangle.
		must(t, h.Hover("root/btn/menu/parent/menu/c2"))
		h.HoverAt((parent.X+parent.Width+child.X)/2, child.Y+20)
		h.do(func() {
			if h.w.menuAim.lastPointerDepth != 1 {
				t.Fatalf("crossing 2px gap overwrote lastPointerDepth=%d, want 1", h.w.menuAim.lastPointerDepth)
			}
		})
		h.HoverAt(sib.X+sib.Width-12, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("returning from child submenu across gap did not immediately cancel aiming cone")
		}
		noErrors(t, h)
	})

	t.Run("RTL aiming cone protects leftward diagonal move", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionRightToLeft, 460)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		h.HoverAt(parent.X+12, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("RTL aiming cone did not hold submenu")
		}
		// Moving rightward away from the leftward submenu cancels immediately.
		h.HoverAt(parent.X+22, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("RTL reverse move did not cancel aiming cone")
		}
		noErrors(t, h)
	})

	t.Run("moving outside triangle cancels aiming cone immediately", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib2 := mustBounds(t, h, "root/btn/menu/sib2")
		// Straight down from parent center lands outside the diagonal cone.
		h.HoverAt(parent.Center().X, sib2.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("moving outside aiming cone did not cancel submenu")
		}
		if got := highlighted(h, "root/btn/menu"); got != "root/btn/menu/sib2" {
			t.Fatalf("highlighted %q after leaving cone, want sib2", got)
		}
		noErrors(t, h)
	})

	t.Run("LTR flipped submenu aiming cone protects leftward move", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 480)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.Advance(menuSubOpenDelay)
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		h.do(func() {
			if !h.w.states["root/btn"].menu.level(1).flipped {
				t.Fatalf("expected LTR submenu flipped leftward: %+v", h.w.states["root/btn"].menu.level(1))
			}
		})
		h.HoverAt(parent.X+12, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("flipped LTR aiming cone did not hold submenu")
		}
		h.HoverAt(parent.X+22, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("moving right away from flipped LTR submenu did not cancel cone")
		}
		noErrors(t, h)
	})

	t.Run("keyboard mode disables aiming cone", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		// Pointer is genuinely inside parent triggerRect with pointerIn=true,
		// then keyboard opens the submenu before the pointer moves diagonally into sib1.
		must(t, h.Press("right"))
		if h.Find("root/btn/menu/parent/menu") == nil {
			t.Fatal("keyboard Right did not open submenu")
		}
		parent := mustBounds(t, h, "root/btn/menu/parent")
		sib := mustBounds(t, h, "root/btn/menu/sib1")
		h.HoverAt(parent.X+parent.Width-12, sib.Center().Y)
		if h.Find("root/btn/menu/parent/menu") != nil {
			t.Fatal("aiming cone engaged on exit from keyboard navigation")
		}
		noErrors(t, h)
	})

	t.Run("closing menu and window cancel pending timers", func(t *testing.T) {
		h := newAimTest(t, LayoutDirectionLeftToRight, 40)
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.do(func() {
			if h.w.menuAim.cancel == nil {
				t.Fatal("expected pending hover-open timer")
			}
		})
		must(t, h.Press("escape"))
		h.do(func() {
			if h.w.menuAim.cancel != nil {
				t.Fatal("closing menu leaked pending menu timer")
			}
		})
		h.Advance(menuSubOpenDelay + menuAimGrace)

		// Closing window with an active timer must clean up without panic.
		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/parent"))
		h.do(func() {
			h.w.closeRuntime()
			if h.w.menuAim.cancel != nil {
				t.Fatal("closing window leaked pending menu timer")
			}
		})
		h.Advance(menuSubOpenDelay + menuAimGrace)
	})
}

func TestMenuRichItemsColumnsAndSemantics(t *testing.T) {
	menuTitleX := func(t *testing.T, h *Headless, rowID, title string) float32 {
		t.Helper()
		row := presentedNode(h, rowID)
		if row == nil {
			t.Fatalf("missing row %q", rowID)
		}
		var found float32 = -1
		var walk func(*node)
		walk = func(n *node) {
			if n.kind == kindText && n.text == title {
				found = h.w.presented.windowBounds(n).X
				return
			}
			for _, c := range n.children {
				walk(c)
				if found >= 0 {
					return
				}
			}
		}
		walk(row)
		if found < 0 {
			t.Fatalf("missing title %q under %q", title, rowID)
		}
		return found
	}

	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Button("plain", "Plain").Menu(
				MenuItem{ID: "a", Title: "Alpha"},
				MenuItem{ID: "b", Title: "Beta"},
			),
			Button("checks", "Checks").Menu(
				MenuCheckboxItem(true, MenuItem{ID: "a", Title: "Alpha"}),
				MenuItem{ID: "b", Title: "Beta"},
			),
			Button("icons", "Icons").Menu(
				MenuItem{ID: "a", Title: "Alpha", Icon: IconFile},
				MenuItem{ID: "b", Title: "Beta"},
			),
			Button("both", "Both").Menu(
				MenuSection("First Group"),
				MenuCheckboxItem(true, MenuItem{ID: "a", Title: "Alpha", Icon: IconCopy, Subtitle: "Copy selection"}),
				MenuItem{ID: "b", Title: "Beta"},
				MenuSection("Danger Zone"),
				MenuItem{ID: "del", Title: "Delete", Icon: IconTrash, Destructive: true, Subtitle: "Permanent removal"},
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 420, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// 1. Plain menu has zero extra leading column.
	must(t, h.Click("root/plain"))
	plainRowX := mustBounds(t, h, "root/plain/menu/a").X
	plainTitleX := menuTitleX(t, h, "root/plain/menu/a", "Alpha")
	if plainTitleX-plainRowX != 10 {
		t.Fatalf("plain menu left inset = %g, want 10 (no extra check/icon column)", plainTitleX-plainRowX)
	}
	must(t, h.Press("escape"))

	// 2. Checks-only reserves 16px check column and aligns all titles.
	must(t, h.Click("root/checks"))
	if a, b := menuTitleX(t, h, "root/checks/menu/a", "Alpha"), menuTitleX(t, h, "root/checks/menu/b", "Beta"); a != b {
		t.Fatalf("checks-only titles misaligned: %g vs %g", a, b)
	}
	if a := menuTitleX(t, h, "root/checks/menu/a", "Alpha") - mustBounds(t, h, "root/checks/menu/a").X; a != 10+16+8 {
		t.Fatalf("checks-only title offset = %g, want 34", a)
	}
	must(t, h.Press("escape"))

	// 3. Icons-only reserves 16px icon column and aligns all titles.
	must(t, h.Click("root/icons"))
	if a, b := menuTitleX(t, h, "root/icons/menu/a", "Alpha"), menuTitleX(t, h, "root/icons/menu/b", "Beta"); a != b {
		t.Fatalf("icons-only titles misaligned: %g vs %g", a, b)
	}
	if a := menuTitleX(t, h, "root/icons/menu/a", "Alpha") - mustBounds(t, h, "root/icons/menu/a").X; a != 10+16+8 {
		t.Fatalf("icons-only title offset = %g, want 34", a)
	}
	must(t, h.Press("escape"))

	// 4. Both check and icon columns coexist without overlap; sections, subtitle, destructive.
	must(t, h.Click("root/both"))
	ax := presentAX(t, h)
	bothRowX := mustBounds(t, h, "root/both/menu/a").X
	bothTitleA := menuTitleX(t, h, "root/both/menu/a", "Alpha")
	bothTitleB := menuTitleX(t, h, "root/both/menu/b", "Beta")
	bothTitleDel := menuTitleX(t, h, "root/both/menu/del", "Delete")
	if bothTitleA != bothTitleB || bothTitleA != bothTitleDel {
		t.Fatalf("check+icon titles misaligned: %g / %g / %g", bothTitleA, bothTitleB, bothTitleDel)
	}
	if got := bothTitleA - bothRowX; got != 10+16+8+16+8 {
		t.Fatalf("check+icon title offset = %g, want 58", got)
	}

	// Subtitle exposed as semantic & AX description without polluting Label.
	semA := h.Find("root/both/menu/a")
	if semA == nil || semA.Label != "Alpha" || semA.Description != "Copy selection" {
		t.Fatalf("subtitle semantics = %+v", semA)
	}
	if axA := findAX(ax, "root/both/menu/a"); axA == nil || axA.Description != "Copy selection" || axA.Label != "Alpha" {
		t.Fatalf("subtitle AX = %+v", axA)
	}
	var sb semBuilder
	h1 := sb.hash(&agent.Node{ID: "a", Role: string(RoleMenuItem), Label: "Alpha"}, nil, "", 0, nil)
	h2 := sb.hash(&agent.Node{ID: "a", Role: string(RoleMenuItem), Label: "Alpha", Description: "Copy selection"}, nil, "", 0, nil)
	if h1.sem == h2.sem || h1.ax == h2.ax {
		t.Fatalf("semBuilder.hash did not change on Description: h1=%+v h2=%+v", h1, h2)
	}

	// Sections expose RoleHeading and are skipped by keyboard navigation.
	menuSem := h.Find("root/both/menu")
	var headings []*agent.Node
	for _, c := range menuSem.Children {
		if c.Role == string(RoleHeading) {
			headings = append(headings, c)
		}
	}
	if len(headings) != 2 || headings[0].Label != "First Group" || headings[1].Label != "Danger Zone" {
		t.Fatalf("section headings = %+v", headings)
	}
	firstSection := presentedNode(h, "root/both/menu").children[0]
	secondSection := presentedNode(h, "root/both/menu").children[3]
	if firstSection.style.padding[0] >= secondSection.style.padding[0] {
		t.Fatalf("first section top padding (%g) should be smaller than later section (%g)", firstSection.style.padding[0], secondSection.style.padding[0])
	}
	must(t, h.Press("home"))
	if got := highlighted(h, "root/both/menu"); got != "root/both/menu/a" {
		t.Fatalf("Home landed on %q, want a (skipping section)", got)
	}
	must(t, h.Press("end"))
	if got := highlighted(h, "root/both/menu"); got != "root/both/menu/del" {
		t.Fatalf("End landed on %q, want del", got)
	}

	// Destructive contrast in LightTheme & DarkTheme (normal and highlighted).
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		it := MenuItem{Title: "Delete", Destructive: true}
		fg, _, trailing := menuRowColors(tc.th, &it, true, false)
		if fg != tc.th.Danger || trailing != tc.th.Danger || contrastRatio(fg, tc.th.Surface) < 4.5 {
			t.Errorf("%s destructive default contrast = %.2f (fg=%v bg=%v)", tc.name, contrastRatio(fg, tc.th.Surface), fg, tc.th.Surface)
		}
		fgH, subH, trH := menuRowColors(tc.th, &it, true, true)
		if fgH != tc.th.DangerText || subH != tc.th.DangerText || trH != tc.th.DangerText || contrastRatio(fgH, tc.th.DangerFill) < 4.5 {
			t.Errorf("%s destructive hover contrast = %.2f (fg=%v bg=%v)", tc.name, contrastRatio(fgH, tc.th.DangerFill), fgH, tc.th.DangerFill)
		}
	}
	delNode := presentedNode(h, "root/both/menu/del")
	if delNode.style.bg != LightTheme().DangerFill || delNode.ts.color != LightTheme().DangerText {
		t.Fatalf("highlighted destructive row = bg:%v fg:%v, want %v/%v", delNode.style.bg, delNode.ts.color, LightTheme().DangerFill, LightTheme().DangerText)
	}
	var delIcon *node
	for _, c := range delNode.children {
		for _, gc := range c.children {
			if gc.kind == kindIcon {
				delIcon = gc
			}
		}
	}
	if delIcon == nil || delIcon.ts.color != LightTheme().DangerText {
		t.Fatalf("highlighted destructive icon = %+v, want color %v", delIcon, LightTheme().DangerText)
	}
	// Check non-highlighted destructive row and icon use th.Danger.
	must(t, h.Press("home"))
	delNode = presentedNode(h, "root/both/menu/del")
	if delNode.ts.color != LightTheme().Danger {
		t.Fatalf("default destructive row color = %v, want %v", delNode.ts.color, LightTheme().Danger)
	}
	delIcon = nil
	for _, c := range delNode.children {
		for _, gc := range c.children {
			if gc.kind == kindIcon {
				delIcon = gc
			}
		}
	}
	if delIcon == nil || delIcon.ts.color != LightTheme().Danger {
		t.Fatalf("default destructive icon = %+v, want color %v", delIcon, LightTheme().Danger)
	}
	noErrors(t, h)
}

func TestToolbarOverflowRichProjection(t *testing.T) {
	icon := IconFile
	destructive := true
	leafLabel := "Deep V1"
	hits := 0
	v := newView(func(*Cx) Element {
		dangerBtn := Button("danger", "Delete").Icon(icon)
		if destructive {
			dangerBtn.Destructive()
		}
		return Div().ID("root").Width(120).Child(
			Toolbar("tb").Width(120).Child(
				Button("keep", "Keep"),
				dangerBtn,
				Button("nested", "Nested").Icon(IconSettings).Menu(
					MenuSubmenu("L1",
						MenuSubmenu("L2",
							MenuItem{ID: "leaf", Title: leafLabel, OnSelect: func(*Cx) { hits++ }},
						),
					),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 280, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	must(t, h.Click("root/tb/overflow"))
	danger := presentedNode(h, "root/tb/overflow/menu/danger")
	if danger == nil || danger.ts.color != LightTheme().Danger {
		t.Fatalf("overflow destructive button color = %+v, want %v", danger, LightTheme().Danger)
	}
	must(t, h.Click("root/tb/overflow/menu/nested"))
	must(t, h.Click("root/tb/overflow/menu/nested/menu/item0"))
	must(t, h.Click("root/tb/overflow/menu/nested/menu/item0/menu/item0"))
	leaf := h.Find("root/tb/overflow/menu/nested/menu/item0/menu/item0/menu/leaf")
	if leaf == nil || leaf.Label != "Deep V1" {
		t.Fatalf("projected 3-level submenu leaf = %+v", leaf)
	}
	must(t, h.Click("root/tb/overflow/menu/nested/menu/item0/menu/item0/menu/leaf"))
	if hits != 1 {
		t.Fatalf("projected 3-level submenu hits = %d, want 1", hits)
	}

	// Same toolbar width: updating Icon, Destructive, and nested submenu updates overflow menu.
	update(h, v, func() {
		icon = IconCopy
		destructive = false
		leafLabel = "Deep V2"
	})
	must(t, h.Click("root/tb/overflow"))
	danger = presentedNode(h, "root/tb/overflow/menu/danger")
	if danger == nil || danger.ts.color != LightTheme().Text {
		t.Fatalf("updated non-destructive overflow item color = %+v, want %v", danger, LightTheme().Text)
	}
	var updatedIcon *node
	for _, c := range danger.children {
		for _, gc := range c.children {
			if gc.kind == kindIcon {
				updatedIcon = gc
			}
		}
	}
	if updatedIcon == nil || updatedIcon.icon != uint32(iconInfos[IconCopy].shape) {
		t.Fatalf("updated overflow icon = %+v, want IconCopy (%d)", updatedIcon, uint32(iconInfos[IconCopy].shape))
	}
	must(t, h.Click("root/tb/overflow/menu/nested"))
	must(t, h.Click("root/tb/overflow/menu/nested/menu/item0"))
	must(t, h.Click("root/tb/overflow/menu/nested/menu/item0/menu/item0"))
	if leaf := h.Find("root/tb/overflow/menu/nested/menu/item0/menu/item0/menu/leaf"); leaf == nil || leaf.Label != "Deep V2" {
		t.Fatalf("updated projected leaf = %+v, want Deep V2", leaf)
	}
	noErrors(t, h)
}

func TestMenuDepthAndCycleGuards(t *testing.T) {
	t.Run("all menu entries enforce max depth and break cycles", func(t *testing.T) {
		cycle := []MenuItem{{ID: "cyc", Title: "Cycle"}}
		cycle[0].Items = cycle
		sepCycle := []MenuItem{MenuSeparator}
		sepCycle[0].Items = sepCycle

		// ContextMenu & Button.Menu (including mountMenuItems with self-referential cycle).
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Button("btn", "Btn").Menu(cycle[0], sepCycle[0]),
				Div().ID("ctx").Width(60).Height(30).ContextMenu(func(*Cx) []MenuItem {
					return []MenuItem{cycle[0], sepCycle[0]}
				}),
				Toolbar("tb").Width(90).Child(
					Button("keep", "Keep"),
					Button("ov", "Ov").Menu(cycle[0], sepCycle[0]),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 1000, Height: 480, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/btn")
		must(t, h.Press("enter"))
		if !slices.ContainsFunc(h.Errors(), func(err error) bool { return strings.Contains(err.Error(), "maximum depth") }) {
			t.Fatalf("Button.Menu cycle missing max-depth error: %v", h.Errors())
		}
		path := "root/btn/menu"
		for d := 1; d < maxMenuDepth; d++ {
			must(t, h.Press("right"))
			path += "/cyc/menu"
		}
		if leaf := h.Find(path + "/cyc"); leaf == nil || leaf.HasPopup != "" {
			t.Fatalf("Button.Menu truncated leaf = %+v", leaf)
		}
		for range maxMenuDepth {
			must(t, h.Press("escape"))
		}

		must(t, h.RightClick("root/ctx"))
		if h.Find("root/ctx/menu/cyc") == nil {
			t.Fatal("ContextMenu cycle did not open")
		}
		must(t, h.Press("escape"))

		must(t, h.Click("root/tb/overflow"))
		if h.Find("root/tb/overflow/menu/ov") == nil {
			t.Fatal("Toolbar overflow cycle did not project")
		}
		must(t, h.Press("escape"))
	})

	t.Run("tray rejects cycle and disables empty submenu", func(t *testing.T) {
		var app App
		cycle := []MenuItem{{ID: "cyc", Title: "Cycle"}}
		cycle[0].Items = cycle
		if _, _, err := app.trayMenu(cycle, "tray"); err == nil || !strings.Contains(err.Error(), "maximum depth") {
			t.Fatalf("trayMenu cycle err = %v, want maximum depth", err)
		}

		sepCycle := []MenuItem{MenuSeparator}
		sepCycle[0].Items = sepCycle
		items, _, err := app.trayMenu([]MenuItem{
			sepCycle[0],
			MenuSubmenu("Empty"),
		}, "tray")
		if err != nil {
			t.Fatalf("trayMenu sepCycle+empty err = %v", err)
		}
		if !items[0].Separator || len(items[0].Items) != 0 {
			t.Fatalf("trayMenu separator cycle = %+v", items[0])
		}
		if !items[1].Disabled || len(items[1].Items) != 0 {
			t.Fatalf("trayMenu empty submenu should be disabled: %+v", items[1])
		}
	})

	t.Run("webview context menu truncates cycle without hanging", func(t *testing.T) {
		webCycle := []platform.WebViewContextMenuItem{{Action: 1, Label: "Loop"}}
		webCycle[0].Submenu = webCycle
		if hasWebContextLeaf(webCycle, 0) {
			t.Fatal("hasWebContextLeaf should return false when only cycle beyond max depth exists")
		}

		var wv *WebViewElement
		root := newView(func(*Cx) Element {
			wv = WebView("wv").Width(200).Height(120)
			return Div().ID("root").Child(wv)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		var got []MenuItem
		h.do(func() {
			b := &builder{w: h.w}
			got = b.webContextMenuItems(h.w.hosts["root/wv"], &webContextPopup{}, webCycle, 0)
		})
		if len(got) != 0 {
			t.Fatalf("webContextMenuItems should match hasWebContextLeaf and drop pure cycle, got %+v", got)
		}
	})

	t.Run("empty submenu beyond max depth is disabled", func(t *testing.T) {
		empty := MenuSubmenu("EmptyLeaf")
		items := []MenuItem{empty}
		for range maxMenuDepth - 1 {
			items = []MenuItem{{Title: "L", Items: items}}
		}
		var errs []error
		out := expandMenuItems(items, "m", menuExpandPopup, true, func(err error) { errs = append(errs, err) })
		cur := out[0]
		for range maxMenuDepth - 1 {
			cur = cur.Items[0]
		}
		if !cur.Disabled || cur.Items != nil || len(errs) == 0 {
			t.Fatalf("empty submenu beyond max depth = %+v errs=%v, want Disabled=true Items=nil err", cur, errs)
		}
	})

	t.Run("SetMenus enforces max depth and breaks cycles", func(t *testing.T) {
		cycle := []MenuItem{{ID: "cyc", Title: "Cycle"}}
		cycle[0].Items = cycle
		sepCycle := []MenuItem{MenuSeparator}
		sepCycle[0].Items = sepCycle
		emptyDeep := MenuSubmenu("EmptyLeaf")
		for range maxMenuDepth - 1 {
			emptyDeep = MenuItem{Title: "L", Items: []MenuItem{emptyDeep}}
		}
		var app App
		err := app.SetMenus(Menu{
			Title: "File",
			Items: []MenuItem{cycle[0], sepCycle[0], emptyDeep},
		})
		if err == nil || !strings.Contains(err.Error(), "maximum depth") {
			t.Fatalf("SetMenus err = %v, want maximum depth", err)
		}
		got := app.menus[0].Items
		curCycle := got[0]
		for range maxMenuDepth - 1 {
			if len(curCycle.Items) == 0 {
				t.Fatalf("SetMenus cycle truncated too early: %+v", got[0])
			}
			curCycle = curCycle.Items[0]
		}
		if curCycle.Items != nil {
			t.Fatalf("SetMenus cycle leaf kept Items at max depth: %+v", curCycle)
		}
		if !got[1].Separator || got[1].Items != nil {
			t.Fatalf("SetMenus separator cycle = %+v, want separator without Items", got[1])
		}
		curEmpty := got[2]
		for range maxMenuDepth - 1 {
			if len(curEmpty.Items) == 0 {
				t.Fatalf("SetMenus emptyDeep truncated too early: %+v", got[2])
			}
			curEmpty = curEmpty.Items[0]
		}
		if !curEmpty.Disabled || curEmpty.Items != nil {
			t.Fatalf("SetMenus empty submenu at max depth = %+v, want Disabled=true Items=nil", curEmpty)
		}
	})
}

func TestMenuSectionIgnoredByKeymap(t *testing.T) {
	sec := MenuSection("Heading")
	sec.Keys = "mod-k"
	sec.Action = NewAction("section.ignored", Interact)
	normal := MenuItem{
		Title:  "Run",
		Keys:   "mod-k",
		Action: NewAction("normal.run", Interact),
	}
	var app App
	if err := app.SetMenus(Menu{Title: "File", Items: []MenuItem{sec, normal}}); err != nil {
		t.Fatalf("SetMenus err = %v", err)
	}
	modK, err := ParseKeystroke("mod-k")
	if err != nil {
		t.Fatalf("ParseKeystroke err = %v", err)
	}
	uses := app.KeyUses(modK)
	if len(uses) != 1 || uses[0].Menu != "File > Run" {
		t.Fatalf("KeyUses(mod-k) = %+v, want single entry for File > Run", uses)
	}
	if conflicts := app.KeyConflicts(); len(conflicts) != 0 {
		t.Fatalf("KeyConflicts() = %v, want empty", conflicts)
	}
}

func TestMenuSectionPrivacyAndDedup(t *testing.T) {
	sec := MenuSection("Secret Section")
	sec.ID = "sec"
	sec.private = true
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(Button("btn", "Open").Menu(
			sec,
			MenuItem{ID: "item", Title: "Action"},
		))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 260, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	must(t, h.Click("root/btn"))
	menuSem := h.Find("root/btn/menu")
	if menuSem == nil || len(menuSem.Children) != 2 {
		t.Fatalf("menu children = %+v", menuSem)
	}
	heading := menuSem.Children[0]
	if heading.ID != "root/btn/menu/sec" || heading.Role != string(RoleHeading) || heading.Label != "Secret Section" || len(heading.Children) != 0 {
		t.Fatalf("section heading semantic node = %+v (want stable ID, RoleHeading, zero duplicate children)", heading)
	}
	if !heading.Private {
		t.Fatalf("section heading missing Private flag: %+v", heading)
	}
	h.do(func() {
		redacted := redactSem(heading)
		if redacted.Label != "" {
			t.Fatalf("private section heading leaked label after redaction: %q", redacted.Label)
		}
	})
	noErrors(t, h)
}

func TestMenuAimConeEdgeAndLifecycle(t *testing.T) {
	t.Run("vertex tolerance pad and degenerate guards", func(t *testing.T) {
		parent := Rect{X: 40, Y: 50, Width: 120, Height: 120}
		child := Rect{X: 162, Y: 50, Width: 120, Height: 100}
		ms := &menuState{open: true, stack: &menuStack{levels: []menuLevel{
			{panelRect: parent},
			{panelRect: child},
		}}}
		origin := Point{X: 100, Y: 64}
		// Near the expanded top edge (child.Y - menuAimPad = 46) at edgeX.
		if !menuAimProtected(ms, 0, origin, Point{X: 162, Y: 46}, origin, false) {
			t.Fatal("point on expanded top tolerance edge should be protected")
		}
		if menuAimProtected(ms, 0, origin, Point{X: 162, Y: 45.5}, origin, false) {
			t.Fatal("point outside expanded top tolerance edge must not be protected")
		}
		// Reverse degenerate origin past child edge must return false.
		if menuAimProtected(ms, 0, Point{X: 170, Y: 64}, Point{X: 165, Y: 64}, Point{X: 160, Y: 64}, false) {
			t.Fatal("origin past target edge must return false")
		}
		// Collinear triangle must return false.
		if pointInTriangle(Point{X: 5, Y: 5}, Point{X: 0, Y: 0}, Point{X: 10, Y: 10}, Point{X: 20, Y: 20}) {
			t.Fatal("collinear triangle must return false")
		}
	})

	t.Run("pointer click switch keeps aiming cone active", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(40).Top(20).Width(120).Menu(
					MenuItem{ID: "p1", Title: "Parent 1", Items: []MenuItem{{ID: "c1", Title: "C1"}, {ID: "c2", Title: "C2"}, {ID: "c3", Title: "C3"}}},
					MenuItem{ID: "sib", Title: "Sibling"},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 360, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/p1"))
		p1 := mustBounds(t, h, "root/btn/menu/p1")
		sib := mustBounds(t, h, "root/btn/menu/sib")
		// Set keyAt in place at p1.Center() without moving the pointer.
		must(t, h.Press("down"))
		must(t, h.Press("up"))
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if ms.keyAt == nil || *ms.keyAt != p1.Center() {
				t.Fatalf("expected keyAt at p1 center %v, got %v", p1.Center(), ms.keyAt)
			}
		})
		// In-place click must clear keyAt via OnClick rather than pointer motion.
		must(t, h.Click("root/btn/menu/p1"))
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if ms.keyAt != nil {
				t.Fatalf("in-place pointer click left keyAt set: %v", ms.keyAt)
			}
		})
		if h.Find("root/btn/menu/p1/menu") == nil {
			t.Fatal("click did not open p1 submenu")
		}
		h.HoverAt(p1.X+p1.Width-12, sib.Center().Y)
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if !ms.stack.aimActive || h.w.menuAim.cancel == nil {
				t.Fatalf("expected active aiming cone after in-place click: stack=%+v", ms.stack)
			}
		})
		if h.Find("root/btn/menu/p1/menu") == nil {
			t.Fatal("pointer click opening submenu failed to keep aiming cone active")
		}
		// Non-Escape submenu dismissal (clicking outside the submenu) leaves keyAt nil.
		must(t, h.Hover("root/btn/menu/p1"))
		must(t, h.Press("right"))
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if ms.keyAt == nil {
				t.Fatal("expected keyboard submenu entry to set keyAt")
			}
		})
		menuBox := mustBounds(t, h, "root/btn/menu")
		h.ClickAt(menuBox.X+menuBox.Width/2, menuBox.Y+2)
		if h.Find("root/btn/menu/p1/menu") != nil {
			t.Fatal("clicking parent padding did not dismiss submenu")
		}
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if ms.keyAt != nil {
				t.Fatalf("non-Escape submenu dismissal left keyAt set: %v", ms.keyAt)
			}
		})
		noErrors(t, h)
	})

	t.Run("escape clears aiming cone in 3-level menu and holds resting pointer", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(40).Top(20).Width(120).Menu(
					MenuItem{ID: "p1", Title: "Parent 1", Items: []MenuItem{
						{ID: "p2", Title: "Parent 2", Items: []MenuItem{
							{ID: "c1", Title: "C1"},
							{ID: "c2", Title: "C2"},
							{ID: "c3", Title: "C3"},
						}},
						{ID: "sib2", Title: "Sibling 2"},
					}},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		must(t, h.Click("root/btn"))
		must(t, h.Hover("root/btn/menu/p1"))
		h.Advance(menuSubOpenDelay)
		must(t, h.Hover("root/btn/menu/p1/menu/p2"))
		h.Advance(menuSubOpenDelay)
		p2 := mustBounds(t, h, "root/btn/menu/p1/menu/p2")
		sib2 := mustBounds(t, h, "root/btn/menu/p1/menu/sib2")
		h.HoverAt(p2.X+p2.Width-12, sib2.Center().Y)
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if !ms.stack.aimActive || h.w.menuAim.cancel == nil {
				t.Fatalf("expected active aiming cone before Escape: stack=%+v", ms.stack)
			}
		})
		must(t, h.Press("escape"))
		h.do(func() {
			ms := h.w.states["root/btn"].menu
			if ms.stack.aimActive || h.w.menuAim.cancel != nil {
				t.Fatalf("Escape left aiming cone or timer active: stack=%+v cancel=%v", ms.stack, h.w.menuAim.cancel != nil)
			}
			if ms.keyAt == nil {
				t.Fatal("Escape did not suppress resting pointer reopening submenu")
			}
		})
		if h.Find("root/btn/menu/p1/menu/p2/menu") != nil || highlighted(h, "root/btn/menu/p1/menu") != "root/btn/menu/p1/menu/p2" {
			t.Fatalf("Escape did not unwind to p2: open=%v highlight=%q", h.Find("root/btn/menu/p1/menu/p2/menu") != nil, highlighted(h, "root/btn/menu/p1/menu"))
		}
		h.Advance(menuSubOpenDelay + menuAimGrace)
		if h.Find("root/btn/menu/p1/menu/p2/menu") != nil {
			t.Fatal("resting pointer reopened submenu after Escape")
		}
		noErrors(t, h)
	})

	t.Run("deactivate hide and modal block clear timer and aiming cone", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				Button("btn", "Open").Absolute().Left(40).Top(20).Width(120).Menu(
					MenuItem{ID: "p1", Title: "Parent 1", Items: []MenuItem{{ID: "c1", Title: "C1"}, {ID: "c2", Title: "C2"}}},
					MenuItem{ID: "sib", Title: "Sibling"},
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 360, ManualClock: true})
		defer h.Close()

		armAim := func() {
			t.Helper()
			must(t, h.Click("root/btn"))
			must(t, h.Hover("root/btn/menu/p1"))
			h.Advance(menuSubOpenDelay)
			p1 := mustBounds(t, h, "root/btn/menu/p1")
			sib := mustBounds(t, h, "root/btn/menu/sib")
			h.HoverAt(p1.X+p1.Width-12, sib.Center().Y)
			h.do(func() {
				if !h.w.states["root/btn"].menu.stack.aimActive || h.w.menuAim.cancel == nil {
					t.Fatal("expected armed aiming cone")
				}
			})
		}

		// Deactivate -> reactivate must not resurrect aiming cone.
		armAim()
		h.do(func() { h.w.setActive(false) })
		h.do(func() {
			if h.w.menuAim.cancel != nil || h.w.states["root/btn"].menu.stack.aimActive {
				t.Fatal("deactivate left timer or aiming cone active")
			}
			h.w.setActive(true)
		})
		h.Advance(menuAimGrace)
		if h.Find("root/btn/menu/p1/menu") == nil {
			t.Fatal("submenu unexpectedly closed by stale timer after deactivate")
		}
		must(t, h.Press("escape"))
		must(t, h.Press("escape"))

		// Hide clears timer and aiming cone.
		armAim()
		h.do(func() {
			plan := h.w.retireAllInternal(retireHide)
			h.w.applyTeardownPaintOnly(&plan)
			if h.w.menuAim.cancel != nil || h.w.states["root/btn"].menu.stack.aimActive {
				t.Fatal("retireHide left timer or aiming cone active")
			}
		})
		must(t, h.Press("escape"))
		must(t, h.Press("escape"))

		// Window-level modal block clears timer and aiming cone via retireModalBlock.
		armAim()
		var modalWin *Window
		h.Run(func(a *App) {
			modalWin = a.OpenWindow(WindowOptions{Parent: h.Window(), Modal: WindowModalityWindow}, newView(func(*Cx) Element {
				return Text("Modal")
			}))
		})
		h.do(func() {
			if h.w.menuAim.cancel != nil || (h.w.states["root/btn"].menu.stack != nil && h.w.states["root/btn"].menu.stack.aimActive) {
				t.Fatal("modal block left timer or aiming cone active")
			}
		})
		h.Run(func(*App) { modalWin.Close() })
		noErrors(t, h)
	})
}

func TestMenuRichSubtitleNarrowAndDisabledDestructive(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").Width(200).Child(
			Button("btn", "Open").Menu(
				MenuItem{ID: "sub", Title: "Export", Subtitle: "Very long secondary description text that should truncate cleanly"},
				MenuItem{ID: "dis", Title: "Locked Delete", Destructive: true, Disabled: true, Icon: IconTrash},
			),
			Toolbar("tb").Width(90).Child(
				Button("keep", "Keep"),
				Button("rich", "Actions").Icon(IconSettings).Destructive().Menu(
					MenuSection("Group"),
					MenuItem{ID: "act", Title: "Purge", Subtitle: "Clear cached items", Icon: IconTrash, Destructive: true},
				),
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	must(t, h.Click("root/btn"))
	subBounds := mustBounds(t, h, "root/btn/menu/sub")
	disBounds := mustBounds(t, h, "root/btn/menu/dis")
	if subBounds.Height <= disBounds.Height {
		t.Fatalf("subtitle row height (%g) should exceed single-line row height (%g)", subBounds.Height, disBounds.Height)
	}
	disNode := presentedNode(h, "root/btn/menu/dis")
	if disNode.ts.color != LightTheme().TextMuted || !disNode.disabled {
		t.Fatalf("disabled destructive row = %+v, want muted disabled", disNode)
	}
	must(t, h.Press("escape"))

	must(t, h.Click("root/tb/overflow"))
	must(t, h.Click("root/tb/overflow/menu/rich"))
	act := h.Find("root/tb/overflow/menu/rich/menu/act")
	if act == nil || act.Description != "Clear cached items" {
		t.Fatalf("overflow nested rich item = %+v", act)
	}
	actNode := presentedNode(h, "root/tb/overflow/menu/rich/menu/act")
	if actNode.ts.color != LightTheme().Danger {
		t.Fatalf("overflow nested destructive color = %v, want %v", actNode.ts.color, LightTheme().Danger)
	}
	noErrors(t, h)
}

func BenchmarkMenuNestedOpen(b *testing.B) {
	items := buildNestedMenuItems(3, func(*Cx) {})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(Button("btn", "Open").Menu(items...))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 480, ManualClock: true})
	defer h.Close()

	b.ReportAllocs()
	for b.Loop() {
		h.Focus("root/btn")
		if err := h.Press("enter"); err != nil {
			b.Fatal(err)
		}
		if err := h.Press("right"); err != nil {
			b.Fatal(err)
		}
		if err := h.Press("right"); err != nil {
			b.Fatal(err)
		}
		if err := h.Press("escape"); err != nil {
			b.Fatal(err)
		}
		if err := h.Press("escape"); err != nil {
			b.Fatal(err)
		}
		if err := h.Press("escape"); err != nil {
			b.Fatal(err)
		}
	}
}
