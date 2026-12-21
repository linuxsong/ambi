package ui

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func setTestWindowDirection(h *Headless, dir LayoutDirection) {
	h.do(func() { h.Window().SetLayoutDirection(dir) })
	h.Settle()
}

func startEdge(r Rect, dir LayoutDirection) float32 {
	if dir == LayoutDirectionRightToLeft {
		return r.X + r.Width
	}
	return r.X
}

func rightClickAt(h *Headless, p Point) {
	for _, k := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: k, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonSecondary})
		})
	}
}

func TestDirectionalContextMenuPlacement(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	items := []MenuItem{{ID: "item", Title: "Inspect"}}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("canvas").Height(130).Focusable().ContextMenu(func(*Cx) []MenuItem { return items }).
				Child(Anchored(Div().ID("physical").Width(45).Height(24)).Position(130, 5).PassThrough()),
			testTable(tableRows(5)).Height(135).
				RowContextMenu(func(_ *Cx, row tableRow, index int) []MenuItem {
					return []MenuItem{{ID: "item", Title: row.name}}
				}),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 600, Height: 300, verifyIncremental: true})
	defer h.Close()
	h.do(func() { h.w.visible = visibleArea{Rect{40, 0, 520, 300}, true} })
	const canvasMenu = "root/canvas/menu"
	check := func(menu string, p Point, side LayoutDirection, clampX float32) {
		t.Helper()
		r := mustBounds(t, h, menu)
		wantX := p.X
		if side == rtl {
			wantX -= r.Width
		} else if clampX >= 0 {
			wantX = clampX
		}
		if !near(r.X, wantX) || !near(r.Y, p.Y) || !near(mustBounds(t, h, "root/canvas/physical").X, 130) {
			t.Fatalf("%s %v at %v, want x=%v and physical Position x=130", menu, r, p, wantX)
		}
	}
	for _, d := range []LayoutDirection{ltr, rtl} {
		setTestWindowDirection(h, d)
		h.Focus("root/canvas")
		p := Point{300, 65}
		rightClickAt(h, p)
		check(canvasMenu, p, d, -1)
		if h.Focused() != canvasMenu {
			t.Fatalf("context menu focus is %q", h.Focused())
		}
		other := ltr
		if d == ltr {
			other = rtl
		}
		setTestWindowDirection(h, other)
		check(canvasMenu, p, other, -1)
		if h.Focused() != canvasMenu {
			t.Fatalf("direction change lost context menu focus: %q", h.Focused())
		}
		must(t, h.Press("escape"))
		if h.Focused() != "root/canvas" {
			t.Fatalf("Escape restored focus to %q", h.Focused())
		}

		setTestWindowDirection(h, d)
		p.X = 550
		if d == rtl {
			p.X = 50
		}
		rightClickAt(h, p)
		check(canvasMenu, p, other, -1)
		must(t, h.Press("escape"))

		// The menu moves above a pointer near the bottom of the visible area.
		h.do(func() { h.w.visible = visibleArea{Rect{40, 0, 520, 100}, true} })
		rightClickAt(h, Point{300, 90})
		if r := mustBounds(t, h, canvasMenu); !near(r.Y+r.Height, 90) {
			t.Fatalf("context menu does not end above pointer: %v", r)
		}
		must(t, h.Press("escape"))

		// Neither side fits the visible area, so it clamps to the edge.
		h.do(func() { h.w.visible = visibleArea{Rect{40, 0, 140, 300}, true} })
		p.X = 110
		rightClickAt(h, p)
		check(canvasMenu, p, ltr, 40)
		must(t, h.Press("escape"))
		h.do(func() { h.w.visible = visibleArea{Rect{40, 0, 520, 300}, true} })

		// The row's popup uses the same pointer placement and the item in
		// the model, even though the columns switched visual order.
		const cell = "root/t/rows/file1/name"
		p = mustBounds(t, h, cell).Center()
		must(t, h.RightClick(cell))
		side := d
		if p.X+160 > 560 {
			side = rtl
		} else if p.X-160 < 40 {
			side = ltr
		}
		check(cell+"/menu", p, side, -1)
		if item := h.Find(cell + "/menu/item"); item == nil || item.Label != "file1" {
			t.Fatalf("context menu item: %+v", item)
		}
		must(t, h.Press("escape"))
	}
	noErrors(t, h)
}

func TestDirectionalSubmenuFlipAndFocus(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	x := float32(260)
	chosen := 0
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(Button("trigger", "Menu").Absolute().Left(x).Top(40).Width(80).Menu(
			MenuItem{ID: "parent", Title: "Parent", Items: []MenuItem{
				{ID: "first", Title: "First"},
				MenuCheckboxItem(true, MenuItem{ID: "choose", Title: "Choose", OnSelect: func(*Cx) { chosen++ }}),
			}},
		))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 280, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const trigger = "root/trigger"
	const menu = trigger + "/menu"
	const parent = menu + "/parent"
	const sub = parent + "/menu"
	check := func(side LayoutDirection) {
		t.Helper()
		p, s := mustBounds(t, h, parent), mustBounds(t, h, sub)
		gap := s.X - (p.X + p.Width)
		if side == rtl {
			gap = p.X - (s.X + s.Width)
		}
		if !near(gap, 2) || !near(s.Y, p.Y-2) || h.Focused() != menu {
			t.Fatalf("submenu %v beside %v in direction %v, gap %v focus %q", s, p, side, gap, h.Focused())
		}
		if n := h.Find(parent); n.Expanded == nil || !*n.Expanded {
			t.Fatalf("submenu opener is not expanded: %+v", n)
		}
	}
	h.Focus(trigger)
	must(t, h.Press("enter"))
	must(t, h.Press("right"))
	check(ltr)
	setTestWindowDirection(h, rtl)
	check(rtl)
	must(t, h.Press("right"))
	if h.Find(sub) != nil || h.Focused() != menu {
		t.Fatal("RTL Right did not return to the parent")
	}

	// At the left edge RTL must flip right; its keys retain their roles.
	update(h, root, func() { x = 10 })
	must(t, h.Press("left"))
	check(ltr)
	must(t, h.Press("down"))
	if n := h.Find(sub + "/choose"); !n.Selected || n.Role != string(RoleMenuItemCheckbox) || n.Checked == nil || !*n.Checked {
		t.Fatalf("submenu highlighted/checked item: %+v", n)
	}
	must(t, h.Press("enter"))
	if chosen != 1 || h.Find(menu) != nil || h.Focused() != trigger {
		t.Fatalf("choose from flipped submenu: count %d focus %q", chosen, h.Focused())
	}

	setTestWindowDirection(h, ltr)
	update(h, root, func() { x = 540 })
	must(t, h.Click(trigger))
	must(t, h.Hover(parent))
	h.Advance(menuSubOpenDelay)
	check(rtl)
	must(t, h.Click(sub+"/choose"))
	if chosen != 2 || h.Find(menu) != nil || h.Focused() != trigger {
		t.Fatalf("click from flipped submenu: count %d focus %q", chosen, h.Focused())
	}

	update(h, root, func() { x = 260 })
	h.do(func() { h.w.visible = visibleArea{Rect{255, 0, 125, 280}, true} })
	must(t, h.Press("enter"))
	must(t, h.Press("right"))
	if s := mustBounds(t, h, sub); s.X != 255 {
		t.Fatalf("submenu too wide for either side did not clamp to the visible edge: %v", s)
	}
	noErrors(t, h)
}

func TestDirectionalMenuBarKeys(t *testing.T) {
	h, calls := newMenuBarTest(t)
	const file = menuBarTestFirst + "/menu"
	const sub = file + "/more/menu"
	for _, rtl := range []bool{false, true} {
		d, enter, leave := controlDirection(rtl)
		setTestWindowDirection(h, d)
		first, second := mustBounds(t, h, menuBarTestFirst), mustBounds(t, h, menuBarTestSecond)
		if (second.X < first.X) != rtl {
			t.Fatalf("direction %v: File %v, Edit %v", d, first, second)
		}
		must(t, h.Press("f10"))
		must(t, h.Press(enter))
		checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", true)
		must(t, h.Press(leave))
		checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
		must(t, h.Press("down"))
		must(t, h.Press(enter))
		if h.Focused() != file || highlighted(h, sub) != sub+"/inspect" {
			t.Fatalf("direction %v: focus %q, sub highlight %q", d, h.Focused(), highlighted(h, sub))
		}
		must(t, h.Press(leave))
		if h.Find(sub) != nil || highlighted(h, file) != file+"/more" {
			t.Fatalf("direction %v: %s did not return to parent", d, leave)
		}
		for range 2 {
			must(t, h.Press("escape"))
		}
		if h.Focused() != menuBarTestFocus || len(*calls) > 0 {
			t.Fatalf("direction %v: restored focus %q; calls %v", d, h.Focused(), *calls)
		}
	}
	noErrors(t, h)
}

func TestDirectionalSelectTooltipAndToast(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	long := "A much wider choice than the field can show"
	selected := 0
	var toast string
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			SelectStrings("select", []string{"A", long, "C"}).SelectedKey([]string{"A", long, "C"}[selected]).Absolute().Left(230).Bottom(40).Width(90).
				OnSelect(func(_ *Cx, _ string, item string) {
					selected = slices.Index([]string{"A", long, "C"}, item)
				}),
			Button("help", "Help").Absolute().Left(190).Top(70).Width(55).Tooltip("A wider button tooltip"),
			Div().ID("divtip").Absolute().Left(272).Bottom(4).Width(35).Height(26).Tooltip("A wider div tooltip"),
			Button("toast", "Notify").LayoutDirection(ltr).Absolute().Left(65).Top(60).
				OnClick(func(cx *Cx) { toast = cx.Toast(Toast{Text: "Notification", Duration: -1}) }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 550, Height: 290, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	const selectID = "root/select"
	const options = selectID + "/options"
	checkSelect := func(dir LayoutDirection) {
		t.Helper()
		s, pop := mustBounds(t, h, selectID), mustBounds(t, h, options)
		if pop.Width <= s.Width || !near(startEdge(pop, dir), startEdge(s, dir)) || pop.Y+pop.Height >= s.Y {
			t.Fatalf("direction %v: dropdown %v, select %v", dir, pop, s)
		}
		h.do(func() {
			n := h.w.presented.byID.get(selectID)
			value, icon := n.children[0].bounds, n.children[1].bounds
			content := n.contentBox()
			if !near(startEdge(value, dir), startEdge(content, dir)) || value.Width >= content.Width/2 ||
				(dir == rtl && !near(icon.X, content.X)) ||
				(dir == ltr && !near(icon.X+icon.Width, content.X+content.Width)) {
				t.Errorf("direction %v: value %v, indicator %v, content %v", dir, value, icon, content)
			}
		})
		if n := h.Find(selectID); h.Focused() != selectID || n.Expanded == nil || !*n.Expanded {
			t.Fatalf("select focus=%q, semantics=%+v", h.Focused(), n)
		}
	}
	h.Focus(selectID)
	must(t, h.Press("enter"))
	for _, dir := range []LayoutDirection{ltr, rtl} {
		setTestWindowDirection(h, dir)
		checkSelect(dir)
		must(t, h.Press("down"))
		if selected != 0 {
			t.Fatalf("direction %v: open Down committed %d, want 0", dir, selected)
		}
		if ax := findAX(presentAX(t, h), selectID); ax == nil || ax.ActiveDescendantID == "" || h.Find(ax.ActiveDescendantID) == nil || h.Find(ax.ActiveDescendantID).Label != long {
			t.Fatalf("direction %v: open Down ActiveDescendantID = %+v, want %q", dir, ax, long)
		}
		must(t, h.Press("up"))
		if selected != 0 || h.Find(selectID).Value != "A" {
			t.Fatalf("direction %v: Up selected %d: %+v", dir, selected, h.Find(selectID))
		}
		if ax := findAX(presentAX(t, h), selectID); ax == nil || ax.ActiveDescendantID == "" || h.Find(ax.ActiveDescendantID) == nil || h.Find(ax.ActiveDescendantID).Label != "A" {
			t.Fatalf("direction %v: open Up ActiveDescendantID = %+v, want \"A\"", dir, ax)
		}
	}
	must(t, h.Press("escape"))
	if h.Find(options) != nil || h.Focused() != selectID {
		t.Fatalf("Escape left dropdown open or focus %q", h.Focused())
	}
	for _, dir := range []LayoutDirection{rtl, ltr} {
		setTestWindowDirection(h, dir)
		must(t, h.Click(selectID))
		h.Advance(defaultDurationFast)
		opts := h.Find(options)
		if opts == nil || len(opts.Children) < 3 {
			t.Fatalf("direction %v: missing options %+v", dir, opts)
		}
		must(t, h.Click(opts.Children[2].ID))
		if selected != 2 || h.Find(options) != nil || h.Focused() != selectID {
			t.Fatalf("direction %v: pointer selected %d, focus %q", dir, selected, h.Focused())
		}
	}
	h.Advance(defaultDurationFast)
	must(t, h.Click("root/toast"))
	tipID := "root/help//tooltip"
	must(t, h.Hover("root/help"))
	h.Advance(tooltipDelay + defaultDurationFast)
	for _, dir := range []LayoutDirection{rtl, ltr} {
		setTestWindowDirection(h, dir)
		tip, btn := mustBounds(t, h, tipID), mustBounds(t, h, "root/help")
		if !near(startEdge(tip, dir), startEdge(btn, dir)) || tip.Y <= btn.Y+btn.Height {
			t.Fatalf("direction %v: open tooltip %v, anchor %v", dir, tip, btn)
		}
	}
	for _, dir := range []LayoutDirection{rtl, ltr} {
		setTestWindowDirection(h, dir)
		h.Advance(defaultDurationMedium)
		for _, tipAnchor := range []string{"root/help", "root/divtip"} {
			must(t, h.Hover(tipAnchor))
			h.Advance(tooltipDelay + defaultDurationFast)
			h.do(func() {
				f := h.w.presented
				anchor, tip := f.byID.get(tipAnchor), f.byID.get(tipAnchor+"//tooltip")
				if tip == nil {
					t.Errorf("missing tooltip layer for %s", tipAnchor)
					return
				}
				isAbove := tip.bounds.Y+tip.bounds.Height < anchor.bounds.Y
				if !near(startEdge(tip.bounds, dir), startEdge(anchor.bounds, dir)) || isAbove != (tipAnchor == "root/divtip") {
					t.Errorf("direction %v: tooltip %v, anchor %v", dir, tip.bounds, anchor.bounds)
				}
				if tip.layer == nil || !tip.layer.passThrough {
					t.Error("tooltip can intercept pointer input")
				}
			})
		}
		if h.Focused() != "root/toast" {
			t.Fatalf("tooltip or toast stole focus: %q", h.Focused())
		}
		r := mustBounds(t, h, toast)
		close := mustBounds(t, h, toast+"/close")
		if r.Y+r.Height != 290-toastMargin || (dir == rtl && r.X != toastMargin) ||
			(dir == ltr && r.X+r.Width != 550-toastMargin) ||
			(close.X > r.Center().X) != (dir == ltr) {
			t.Fatalf("direction %v: toast %v, close %v", dir, r, close)
		}
	}
	must(t, h.Click(toast+"/close"))
	if h.Find(toast) != nil {
		t.Fatal("click did not dismiss toast")
	}

	// Clamp the tooltip when its preferred start alignment would leave
	// part of it outside the visible right edge.
	h.do(func() { h.w.visible = visibleArea{Rect{100, 0, 155, 290}, true} })
	must(t, h.Hover("root/help"))
	h.Advance(tooltipDelay + defaultDurationFast)
	if tip := mustBounds(t, h, "root/help//tooltip"); !near(tip.X+tip.Width, 255) {
		t.Fatalf("tooltip outside the visible area: %v", tip)
	}
	noErrors(t, h)
}

func TestDirectionalDialogButtonOrder(t *testing.T) {
	h := openDialog(t, &dialogView{dismiss: true})
	const confirm = "root/dlg/confirm"
	const cancel = "root/dlg/cancel"
	for _, rtl := range []bool{false, true} {
		dir, _, _ := controlDirection(rtl)
		setTestWindowDirection(h, dir)
		card := mustBounds(t, h, "root/dlg")
		first, second := mustBounds(t, h, confirm), mustBounds(t, h, cancel)
		if (first.X < second.X) != (dialogConfirmFirst != rtl) || card.X != 100 || card.Width != 400 || h.Focused() != confirm {
			t.Fatalf("direction %v: dialog %v, confirm %v, cancel %v, focus %q", dir, card, first, second, h.Focused())
		}
	}
	must(t, h.Press("escape"))
	if h.Find("root/dlg") != nil || h.Focused() != "root/open" {
		t.Fatalf("Escape left the dialog open or moved focus to %q", h.Focused())
	}
	noErrors(t, h)
}
