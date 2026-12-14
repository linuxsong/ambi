package ui

import (
	"math"
	"testing"
)

func TestGridViewGeometry(t *testing.T) {
	items := intKeys(5)
	width := float32(152)
	v := newView(func(*Cx) Element {
		return GridView("grid", Slice(items, rowKey), func(_ *Cx, item rowItem, index int) Element {
			if item.id != index {
				t.Errorf("cell got index %d for item %d", index, item.id)
			}
			return Div().ID("inside")
		}).CellSize(40, 25).GapX(8).GapY(6).Padding(8).Width(width).Height(100)
	})
	h := headless(t, v)
	for _, tc := range []struct {
		width   float32
		columns int
	}{{152, 3}, {151, 2}, {64, 1}, {35, 1}, {350, 7}} {
		update(h, v, func() { width = tc.width })
		root := h.w.presented.byID.get("grid")
		g := root.list.grid
		if g.columns != tc.columns || g.rowCount != (len(items)+tc.columns-1)/tc.columns {
			t.Fatalf("width %g: %d columns, %d rows", width, g.columns, g.rowCount)
		}
		for i, item := range items {
			id := "grid/" + rowKey(item)
			r := mustBounds(t, h, id)
			want := Rect{X: float32(i%tc.columns)*48 + 8, Y: float32(i/tc.columns)*31 + 8, Width: 40, Height: 25}
			if r != want || h.Find(id+"/inside") == nil {
				t.Fatalf("%s at width %g: %v, want %v", id, width, r, want)
			}
		}
		if tc.width < 40 {
			cell := h.w.presented.byID.get("grid/0")
			if cell.clip.X+cell.clip.Width > root.bounds.X+root.bounds.Width || root.scrollMax.X != 0 {
				t.Fatalf("narrow grid clip %v in %v, horizontal range %g", cell.clip, root.bounds, root.scrollMax.X)
			}
		}
	}
	update(h, v, func() { items = nil })
	if grid := h.w.presented.byID.get("grid"); grid.list.grid.rowCount != 0 || len(grid.children[0].children) != 0 {
		t.Fatal("empty grid built rows")
	}
	noErrors(t, h)
}

func TestGridViewHiDPIColumnThreshold(t *testing.T) {
	width := float32(151.5)
	v := newView(func(*Cx) Element {
		grid := GridView("grid", Slice(intKeys(5), rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			CellSize(40, 20).GapX(8).Padding(8).Width(width).Height(100)
		return Div().Column().Child(grid)
	})
	h := headless(t, v)
	h.Resize(400, 300, 2)
	if x := mustBounds(t, h, "grid/2").X; x != 8 {
		t.Fatalf("width 151.5: third cell at %g", x)
	}
	update(h, v, func() { width = 152 })
	if x := mustBounds(t, h, "grid/2").X; x != 104 {
		t.Fatalf("width 152: third cell at %g", x)
	}
	noErrors(t, h)
}

func TestGridViewAnchoredViewport(t *testing.T) {
	items := intKeys(100)
	width := float32(300)
	v := newView(func(*Cx) Element {
		grid := GridView("grid", Slice(items, rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			CellSize(100, 20).Width(width).Height(100)
		return Div().Child(Anchored(grid).Position(10, 10))
	})
	h := headless(t, v)
	check := func(columns, rows int) {
		t.Helper()
		n := h.w.presented.byID.get("grid")
		g := n.list.grid
		if g.columns != columns || g.rowCount != rows || n.children[0].bounds.Height != float32(rows*20) ||
			n.scrollMax.Y != float32(rows*20-100) || len(n.children[0].children) != 7 {
			t.Fatalf("width %g: %d columns, %d rows, content %v, max %v, built %d rows",
				width, g.columns, g.rowCount, n.children[0].bounds, n.scrollMax, len(n.children[0].children))
		}
	}
	check(3, 34)
	update(h, v, func() { width = 200 })
	check(2, 50)
	must(t, h.Scroll("grid", 1000))
	if last := mustBounds(t, h, "grid/99"); last.Y+last.Height != 110 {
		t.Fatalf("last cell %v not at the bottom of the layer grid", last)
	}
	noErrors(t, h)
}

func TestGridViewSizeDefaults(t *testing.T) {
	v := newView(func(*Cx) Element {
		return GridView("grid", Slice(intKeys(2), rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			Width(192).Height(96).CellSize(float32(math.NaN()), -2).GapX(-1).GapY(float32(math.Inf(1)))
	})
	h := headless(t, v)
	if r := mustBounds(t, h, "grid/1"); r != (Rect{X: 96, Width: 96, Height: 96}) {
		t.Fatalf("cell with invalid dimensions and gaps: %v", r)
	}
	noErrors(t, h)
}

func TestGridViewVirtualizationAndScrollRequests(t *testing.T) {
	items := intKeys(10000)
	var ref Ref
	built := 0
	hidden := false
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(GridView("grid", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
			built++
			return Text(rowKey(r))
		}).CellSize(40, 20).GapY(3).Width(200).Height(75).Ref(&ref).Hidden(hidden))
	})
	h := headless(t, v)
	checkVisible := func(i int) {
		t.Helper()
		r := mustBounds(t, h, "root/grid/"+rowKey(items[i]))
		if r.Y < 0 || (r.Y+r.Height) > 75 {
			t.Fatalf("cell %d not entirely in view: %v", i, r)
		}
	}
	if built > 80 {
		t.Fatalf("initial grid built %d cells of %d", built, len(items))
	}
	built = 0
	h.do(func() { cx := &Cx{w: h.w, view: v}; ref.ScrollToIndex(cx, 7537, ScrollOptions{}) })
	checkVisible(7537)
	if built > 90 || h.Find("root/grid/0") != nil {
		t.Fatalf("distant scroll built %d cells; first item %v", built, h.Find("root/grid/0"))
	}
	h.do(func() { cx := &Cx{w: h.w, view: v}; cx.ScrollToIndex("root/grid", 99999, ScrollOptions{}) })
	checkVisible(9999)
	h.do(func() { cx := &Cx{w: h.w, view: v}; ref.ScrollToIndex(cx, -1, ScrollOptions{}) })
	checkVisible(9999)
	root := h.w.presented.byID.get("root/grid")
	if got, want := root.children[0].bounds.Height, float32(2000*20+1999*3); got != want {
		t.Fatalf("content height %g, want %g", got, want)
	}
	update(h, v, func() { hidden = true })
	h.do(func() { cx := &Cx{w: h.w, view: v}; ref.ScrollToIndex(cx, 57, ScrollOptions{}) })
	update(h, v, func() { hidden = false })
	checkVisible(57)
	noErrors(t, h)
}

func TestGridViewReflowKeepsKeyAndOffset(t *testing.T) {
	items := intKeys(200)
	width := float32(132)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(GridView("grid", Slice(items, rowKey), func(*Cx, rowItem, int) Element { return Div() }).
			CellSize(40, 20).GapX(4).GapY(2).Width(width).Height(74))
	})
	h := headless(t, v)
	vlMust(t, h.Scroll("grid", 223))
	before := mustBounds(t, h, "grid/30")
	if before.Y != -3 {
		t.Fatalf("anchor before reflow %v", before)
	}
	// Move the anchor in the same frame as the width change. Its key wins
	// over its former index, including across the viewport correction pass.
	update(h, v, func() { width = 88; items[30], items[81] = items[81], items[30] })
	if got := mustBounds(t, h, "grid/30"); got.Y != before.Y || got.X != 44 {
		t.Fatalf("anchor after reflow %v", got)
	}
	// Now the first visible cell is index 80. Remove it as columns change;
	// the old index becomes the fallback.
	update(h, v, func() { width = 132; items = append(items[:80], items[81:]...) })
	if got := mustBounds(t, h, "grid/30"); got.Y != before.Y {
		t.Fatalf("removed anchor fallback %v", got)
	}
	h.do(func() {
		width = 176
		cx := &Cx{w: h.w, view: v}
		cx.Notify()
		cx.ScrollToIndex("grid", len(items)-1, ScrollOptions{})
	})
	r := mustBounds(t, h, "grid/"+rowKey(items[len(items)-1]))
	if r.Y < 0 || (r.Y+r.Height) > 74 {
		t.Fatalf("explicit scroll lost to reflow anchor: %v", r)
	}
	noErrors(t, h)
}
