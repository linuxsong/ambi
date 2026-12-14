package ui

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestGridViewColumnReverse(t *testing.T) {
	items := intKeys(100)
	width := float32(100)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(GridView("grid", Slice(items, rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			ColumnReverse().CellSize(100, 20).GapY(2).PaddingBottom(8).PaddingTop(6).Width(width).Height(100))
	})
	h := headless(t, v)
	check := func(index int, y float32) {
		t.Helper()
		r := mustBounds(t, h, "grid/"+rowKey(items[index]))
		if r.Y != y || r.Height != 20 {
			t.Fatalf("cell %d at %v, want y=%g height=20", index, r, y)
		}
	}
	check(0, 72)
	check(1, 50)
	h.Focus("grid")
	must(t, h.Press("up"))
	if !h.Find("grid/1").Focused {
		t.Fatal("Up did not move to the row above")
	}
	must(t, h.Scroll("grid", -448))
	check(20, 80)
	check(23, 14)
	if h.Find("grid/0") != nil {
		t.Fatal("row zero still built outside the virtual window")
	}
	update(h, v, func() { width = 200 })
	check(20, 80)
	check(21, 80)
	must(t, h.Press("ctrl-end"))
	check(99, 6)
	must(t, h.Press("ctrl-home"))
	check(0, 72)
	noErrors(t, h)
}

func TestGridViewDirectionGeometryAndInput(t *testing.T) {
	items := gridTestItems(8)
	var selection Selection
	var activated int
	var cellDirection LayoutDirection
	direction := LayoutDirectionAutomatic
	root := newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(GridView("grid", gridTestModel(items), func(cx *Cx, key string, i int) Element {
			cellDirection = cx.LayoutDirection()
			return Text(key)
		}).LayoutDirection(direction).Width(165).Height(95).PaddingStart(5).PaddingEnd(3).
			CellSize(45, 30).GapX(4).Selection(&selection).OnActivate(func(_ *Cx, i int) { activated = i }))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 210, Height: 100, verifyIncremental: true})
	defer h.Close()
	client := hello(t, h, agent.CapMutate)
	observe := func() *SemNode {
		t.Helper()
		o, err := client.Observe(agent.ObserveParams{})
		must(t, err)
		return o.Tree.Find("grid")
	}
	ltr := observe()
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	h.Settle()
	rtl := observe()
	if cellDirection != LayoutDirectionRightToLeft || *rtl.ColumnCount != 3 || len(rtl.Children) != 3 || len(rtl.Children[2].Children) != 2 {
		t.Fatalf("RTL cell builder direction %v, grid %+v", cellDirection, rtl)
	}
	for i, key := range items {
		cell := rtl.Children[i/3].Children[i%3]
		if cell.ID != "grid/"+key || *cell.Index != i || *cell.ColumnIndex != i%3 || *cell.RowIndex != i/3 {
			t.Fatalf("gridcell %d published as %+v", i, cell)
		}
		start := rtl.Bounds[0] + rtl.Bounds[2] - 5 - 45
		if want := start - float32(i%3)*49; cell.Bounds[0] != want {
			t.Fatalf("%s left %g want %g", cell.ID, cell.Bounds[0], want)
		}
		if old := ltr.Find(cell.ID); old.Bounds[0] != ltr.Bounds[0]+5+float32(i%3)*49 {
			t.Fatalf("old LTR bounds changed: %s %v", old.ID, old.Bounds)
		}
	}
	// Click a real physical point in the incomplete row, then walk and
	// extend a range across rows without changing the model's column order.
	tail := rtl.Find("grid/item06")
	h.ClickAt(tail.Bounds[0]+12, tail.Bounds[1]+12)
	if !slices.Equal(selection.Keys(), items[6:7]) || !observe().Find(tail.ID).Focused {
		t.Fatalf("pointer selected %v", selection.Keys())
	}
	must(t, h.Press("right"))
	if !observe().Find(tail.ID).Focused {
		t.Fatal("Right wrapped past the start of the last row")
	}
	must(t, h.Press("shift-left"))
	if !slices.Equal(selection.Keys(), items[6:]) || !observe().Find("grid/item07").Focused {
		t.Fatalf("RTL Shift-Left selected %v", selection.Keys())
	}
	must(t, h.Press("shift-left"))
	if !observe().Find("grid/item07").Focused {
		t.Fatal("Left left the incomplete row")
	}
	must(t, h.Press("shift-up"))
	if !slices.Equal(selection.Keys(), items[4:7]) || !observe().Find("grid/item04").Focused {
		t.Fatalf("RTL cross-row range %v", selection.Keys())
	}
	_, err := client.Act(agent.ActParams{Rev: h.Rev(), Target: tail.ID, Op: agent.OpActivate})
	must(t, err)
	if activated != 6 {
		t.Fatalf("Agent activated index %d", activated)
	}
	// With a window still in RTL, a grid override updates the builder,
	// its geometry, and the navigation direction of the presented frame.
	update(h, root, func() { direction = LayoutDirectionLeftToRight })
	if cellDirection != direction {
		t.Errorf("cell builder read window direction instead of grid override: %v", cellDirection)
	}
	local := observe()
	if local.Find(tail.ID).Bounds[0] >= local.Find("grid/item07").Bounds[0] {
		t.Fatal("LTR grid override did not reposition the tail cells")
	}
	must(t, h.Press("right"))
	if !observe().Find("grid/item05").Focused {
		t.Fatal("Right did not use the presented LTR grid override")
	}
	noErrors(t, h)
}

func TestGridViewDirectionalRevealAndFocusRing(t *testing.T) {
	items := gridTestItems(62)
	picked := -1
	root := newView(func(*Cx) Element {
		return GridView("grid", gridTestModel(items), func(_ *Cx, key string, _ int) Element { return Text(key) }).
			Width(150).Height(100).CellSize(45, 24).Gap(4).
			Selected(picked).OnSelect(func(_ *Cx, i int) { picked = i })
	})
	h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 170,
		LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: true})
	defer h.Close()
	h.Focus("grid")
	pressKeys(t, h, "ctrl-end")
	const previous, last = "grid/item60", "grid/item61"
	check := func(rtl bool, id string, index int) {
		t.Helper()
		h.do(func() {
			f := h.w.presented
			grid, cell := f.byID.get("grid"), f.byID.get(id)
			if cell == nil || cell.bounds.Intersect(grid.paddingBox()) != cell.bounds || grid.scroll.Y <= 0 ||
				f.byID.get("grid/item00") != nil || picked != index ||
				f.focusRings.shown.focus != "grid" || f.focusRings.shown.cursor != id {
				t.Errorf("reveal %s: cell %v, scroll %v, picked %d, rings %+v", id, cell != nil, grid.scroll, picked, f.focusRings.shown)
				return
			}
			a, b := f.byID.get(previous), f.byID.get(last)
			if (a.bounds.X > b.bounds.X) != rtl {
				t.Errorf("column order: %v, %v", a.bounds, b.bounds)
			}
			for _, q := range f.scene.Quads {
				box := cell.bounds
				if q.BorderColor == toSceneColor(h.w.app.theme.Focus, 1) &&
					q.Bounds == (scene.Rect{X: box.X + 1, Y: box.Y + 1, W: box.Width - 2, H: box.Height - 2}) {
					return
				}
			}
			t.Errorf("missing painted focus ring at %s %v", id, cell.bounds)
		})
	}
	check(true, last, 61)
	pressKeys(t, h, "right")
	check(true, previous, 60)
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionLeftToRight) })
	h.Settle()
	check(false, previous, 60)
	pressKeys(t, h, "right")
	check(false, last, 61)
	noErrors(t, h)
}
