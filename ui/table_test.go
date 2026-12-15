package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

type tableRow struct {
	name string
	size int
}

func tableRows(n int) []tableRow {
	rows := make([]tableRow, n)
	for i := range rows {
		rows[i] = tableRow{name: fmt.Sprint("file", i), size: i * 10}
	}
	return rows
}

func tableKey(r tableRow) string { return r.name }

// testTable is a three-column table: flexible name (min 100), fixed size
// (80) and flexible notes (grow 2, min 60).
func testTable(rows []tableRow) *TableElement[tableRow] {
	return Table("t", Slice(rows, tableKey),
		TextCol("name", "Name", func(r tableRow) string { return r.name }).MinWidth(100).Sortable(),
		TextCol("size", "Size", func(r tableRow) string { return fmt.Sprint(r.size) }).Width(80).Align(End).Sortable(),
		Col("notes", "Notes", func(cx *Cx, r tableRow, i int) Element {
			return Div().Row().Gap(4).Child(Icon(IconFile)).Child(Text("note").Label(fmt.Sprint("note ", i)))
		}).Flex(2).MinWidth(60),
	).RowHeight(20).Grow(1)
}

func mustBounds(t *testing.T, h *Headless, id string) Rect {
	t.Helper()
	r, err := h.bounds(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1 }

// checkAligned verifies that the header cells and the cells of row key
// have the same x and width.
func checkAligned(t *testing.T, h *Headless, key string) {
	t.Helper()
	for _, c := range []string{"name", "size", "notes"} {
		hb, rb := mustBounds(t, h, "t/header/"+c), mustBounds(t, h, "t/rows/"+key+"/"+c)
		if !near(hb.X, rb.X) || !near(hb.Width, rb.Width) {
			t.Fatalf("column %s: header %v, row %v", c, hb, rb)
		}
	}
}

func TestTableNilColumns(t *testing.T) {
	var missing *TableColumn[tableRow]
	cols := []*TableColumn[tableRow]{missing, TextCol("name", "Name", tableKey).Sortable(), nil}
	sorted, clicked := -1, -1
	h := headless(t, newView(func(cx *Cx) Element {
		return Table("t", Slice(tableRows(2), tableKey), cols...).Grow(1).
			OnSelect(func(*Cx, int) {}).
			OnSort(func(_ *Cx, i int, _ bool) { sorted = i }).
			OnCellClick(func(_ *Cx, _, i int) { clicked = i })
	}))
	noErrors(t, h)
	if err := h.Click("t/header/name"); err != nil || sorted != 1 {
		t.Fatalf("sort: %v, column %d", err, sorted)
	}
	if err := h.Click("t/rows/file0/name"); err != nil || clicked != 1 {
		t.Fatalf("click: %v, column %d", err, clicked)
	}
	if cols[0] != nil || cols[1] == nil || cols[2] != nil {
		t.Fatal("table changed the supplied columns")
	}
	h.do(func() { cols = cols[:1]; h.w.invalidate(h.w.root) })
	noErrors(t, h)
	if h.Find("t/header") == nil || h.Find("t/header/name") != nil {
		t.Fatal("only nil columns should produce an empty header")
	}
}

func TestTableColumnLayout(t *testing.T) {
	rows := tableRows(50)
	h := headless(t, newView(func(cx *Cx) Element { return testTable(rows) }))
	noErrors(t, h)
	// 400px: the fixed column takes 80, the flexible ones share the rest
	// 1:2 beyond their padding (16 each, as in CSS flex: 1 1 0).
	name, size, notes := mustBounds(t, h, "t/header/name"), mustBounds(t, h, "t/header/size"), mustBounds(t, h, "t/header/notes")
	if !near(name.Width, 16+288.0/3) || !near(size.Width, 80) || !near(notes.Width, 16+2*288.0/3) || !near(size.X, name.X+name.Width) {
		t.Fatalf("name %v size %v notes %v", name, size, notes)
	}
	checkAligned(t, h, "file0")
	// Narrower than the minimum widths (100+80+60): columns keep their
	// minimums and the table scrolls horizontally.
	h.Resize(200, 300, 1)
	name, notes = mustBounds(t, h, "t/header/name"), mustBounds(t, h, "t/header/notes")
	if !near(name.Width, 100) || !near(notes.Width, 60) {
		t.Fatalf("narrow: name %v notes %v", name, notes)
	}
	var maxX float32
	h.do(func() { maxX = h.w.presented.byID.get("t").scrollMax.X })
	if !near(maxX, 40) {
		t.Fatalf("horizontal scroll range %v", maxX)
	}
	checkAligned(t, h, "file0")
	noErrors(t, h)
}

func TestTableHorizontalScrollSync(t *testing.T) {
	rows := tableRows(200)
	h := headless(t, newView(func(cx *Cx) Element { return testTable(rows).OnSelect(func(*Cx, int) {}) }))
	h.Resize(200, 300, 1)
	x0 := mustBounds(t, h, "t/header/name").X
	scroll := func(id string, dx, dy float32) {
		p, err := h.center(id)
		if err != nil {
			t.Fatal(err)
		}
		h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DX: dx, DY: dy, Precise: true}) })
	}
	// A diagonal gesture over the rows: the rows scroll vertically, header
	// and rows together horizontally.
	scroll("t/rows/file2/name", 25, 100)
	if hx := mustBounds(t, h, "t/header/name").X; !near(hx, x0-25) {
		t.Fatalf("header x %v, want %v", hx, x0-25)
	}
	if !near(mustBounds(t, h, "t/header").Y, 0) {
		t.Fatal("header scrolled vertically")
	}
	if h.Find("t/rows/file0") != nil && mustBounds(t, h, "t/rows/file0").Y > 0 {
		t.Fatal("rows did not scroll vertically")
	}
	checkAligned(t, h, "file10")
	// Clamped at the end of the range; over the header too.
	scroll("t/header/size", 1000, 0)
	if hx := mustBounds(t, h, "t/header/name").X; !near(hx, x0-40) {
		t.Fatalf("header x %v, want %v", hx, x0-40)
	}
	checkAligned(t, h, "file10")
	// Left/Right scroll horizontally while the rows have focus.
	h.Focus("t/rows")
	h.Press("left")
	if hx := mustBounds(t, h, "t/header/name").X; !near(hx, x0) {
		t.Fatalf("after left: header x %v, want %v", hx, x0)
	}
	checkAligned(t, h, "file10")
	noErrors(t, h)
}

func TestTableSort(t *testing.T) {
	col, desc := -1, false
	var calls []string
	h := headless(t, newView(func(cx *Cx) Element {
		return testTable(tableRows(5)).Sort(col, desc).OnSort(func(cx *Cx, c int, d bool) {
			calls = append(calls, fmt.Sprint(c, d))
			col, desc = c, d
		})
	}))
	if n := h.Find("t/header/size"); n.Value != "" || n.SortDirection != "" || len(n.Actions) == 0 {
		t.Fatalf("unsorted header %+v", n)
	}
	if n := h.Find("t/header/notes"); len(n.Actions) != 0 {
		t.Fatalf("non-sortable header has actions %v", n.Actions)
	}
	if err := h.Click("t/header/size"); err != nil {
		t.Fatal(err)
	}
	if n := h.Find("t/header/size"); n.SortDirection != "ascending" || n.Value != "" {
		t.Fatalf("sorted header sort=%q value=%q", n.SortDirection, n.Value)
	}
	if ax := findAX(presentAX(t, h), "t/header/size"); ax == nil || ax.SortDirection != "ascending" || ax.Value != "" {
		t.Fatalf("sorted header AX = %+v", ax)
	}
	h.Click("t/header/size")
	if n := h.Find("t/header/size"); n.SortDirection != "descending" || n.Value != "" {
		t.Fatalf("sorted header sort=%q value=%q", n.SortDirection, n.Value)
	}
	if ax := findAX(presentAX(t, h), "t/header/size"); ax == nil || ax.SortDirection != "descending" || ax.Value != "" {
		t.Fatalf("sorted header AX = %+v", ax)
	}
	h.Click("t/header/name")
	h.Click("t/header/notes") // not sortable
	// Agents sort by activating a header, with interact only.
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "t/header/name", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(calls); got != "[1 false 1 true 0 false 0 true]" {
		t.Fatalf("sort calls %s", got)
	}
	if nameH, sizeH := h.Find("t/header/name"), h.Find("t/header/size"); nameH.SortDirection != "descending" || nameH.Value != "" || sizeH.SortDirection != "" || sizeH.Value != "" {
		t.Fatalf("sort indicator not moved: name=%+v size=%+v", nameH, sizeH)
	}
	noErrors(t, h)
}

func TestTableColumnResize(t *testing.T) {
	sorts := 0
	h := headless(t, newView(func(cx *Cx) Element {
		return testTable(tableRows(5)).OnSort(func(*Cx, int, bool) { sorts++ })
	}))
	drag := func(id string, dx float32) {
		p, err := h.center(id)
		if err != nil {
			t.Fatal(err)
		}
		h.Drag(p.X, p.Y, p.X+dx, p.Y)
	}
	w0 := mustBounds(t, h, "t/header/name").Width
	// Resizing a flexible column fixes its width; the other flexible
	// column takes the rest.
	drag("t/header/name/resize", 30)
	if w := mustBounds(t, h, "t/header/name").Width; !near(w, w0+30) {
		t.Fatalf("name width %v, want %v", w, w0+30)
	}
	if w := mustBounds(t, h, "t/header/notes").Width; !near(w, 400-80-(w0+30)) {
		t.Fatalf("notes width %v", w)
	}
	checkAligned(t, h, "file0")
	// Not narrower than the minimum.
	drag("t/header/size/resize", -500)
	if w := mustBounds(t, h, "t/header/size").Width; !near(w, 40) {
		t.Fatalf("size width %v, want the minimum 40", w)
	}
	if sorts != 0 {
		t.Fatal("resizing sorted the column")
	}
	checkAligned(t, h, "file0")
	// Widths live in the table's element state: they survive re-renders.
	h.do(func() { h.w.invalidate(h.w.root) })
	if w := mustBounds(t, h, "t/header/name").Width; !near(w, w0+30) {
		t.Fatalf("after re-render name width %v", w)
	}
	noErrors(t, h)
}

func TestTableResizeRemembersZeroWidth(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Table("t", Slice(tableRows(3), tableKey),
			TextCol("name", "Name", tableKey).Width(80).MinWidth(0)).Grow(1)
	}))
	handle := mustBounds(t, h, "t/header/name/resize").Center()
	h.Drag(handle.X, handle.Y, handle.X-100, handle.Y)
	h.do(func() {
		h.w.invalidate(h.w.root)
	})
	h.do(func() {
		// The layout box still includes cell padding. Check the fixed width
		// supplied to layout, on both sides of the header divider.
		for _, id := range []string{"t/header/name", "t/rows/file0/name"} {
			if width := h.w.presentedNode(id).style.width; width != px(0) {
				t.Errorf("%s width rebounded to %v", id, width)
			}
		}
	})
	handle = mustBounds(t, h, "t/header/name/resize").Center()
	h.Drag(handle.X, handle.Y, handle.X+50, handle.Y)
	if w := mustBounds(t, h, "t/header/name").Width; w < 50 || w >= 80 {
		t.Fatalf("reopening the column gave width %v", w)
	}
	noErrors(t, h)
}

func TestTableControlledColumnWidths(t *testing.T) {
	width := float32(120)
	var got []float32
	h := headless(t, newView(func(cx *Cx) Element {
		return Table("t", Slice(tableRows(3), tableKey),
			TextCol("name", "Name", func(r tableRow) string { return r.name }).Width(width),
			TextCol("size", "Size", func(r tableRow) string { return fmt.Sprint(r.size) }),
		).Grow(1).OnColumnResize(func(cx *Cx, c int, w float32) {
			got = append(got, w)
			if c == 0 {
				width = w
			}
		})
	}))
	b := mustBounds(t, h, "t/header/name/resize")
	h.Drag(b.X+3, b.Y+5, b.X+23, b.Y+5)
	if len(got) == 0 || !near(got[len(got)-1], 140) || !near(mustBounds(t, h, "t/rows/file1/name").Width, 140) {
		t.Fatalf("resize calls %v, width %v", got, mustBounds(t, h, "t/rows/file1/name").Width)
	}
	noErrors(t, h)
}

func TestTableResizeColumnIdentityRTL(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		hidden, disabled    bool
		endIndex            int
	}{
		{"delete middle", "abc", "ac", false, false, -1},
		{"delete last", "ab", "a", false, false, -1},
		{"hide and reorder", "abc", "bac", true, false, -1},
		{"disable and reorder", "abc", "bac", false, true, -1},
		{"reorder", "abc", "bac", false, false, 0},
		{"release", "abc", "abc", false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order, hidden, disabled := tc.before, false, false
			var calls, column int
			var width float32
			h := headless(t, newView(func(cx *Cx) Element {
				var cols []*TableColumn[tableRow]
				for _, id := range order {
					cols = append(cols, TextCol(string(id), string(id), tableKey).Width(60))
				}
				return Div().Disabled(disabled).ContentTransform(Transform{Scale: 2}).Child(
					Table("t", Slice(tableRows(1), tableKey), cols...).Width(200).Height(120).
						Hidden(hidden).LayoutDirection(LayoutDirectionRightToLeft).
						OnColumnResize(func(_ *Cx, i int, w float32) {
							calls++
							column, width = i, w
						}))
			}))
			p := mustBounds(t, h, "t/header/b/resize").Center()
			h.PressAt(p.X, p.Y)
			h.MoveAt(p.X-20, p.Y)
			if calls != 1 || column != 1 || !near(width, 70) {
				t.Fatalf("move: calls %d, column %d, width %v", calls, column, width)
			}
			h.do(func() {
				order, hidden, disabled = tc.after, tc.hidden, tc.disabled
				h.w.invalidate(h.w.root)
			})
			h.ReleaseAt(p.X-30, p.Y)
			if tc.endIndex < 0 {
				if calls != 1 {
					t.Fatalf("cancelled resize reported column %d width %v", column, width)
				}
			} else if calls != 2 || column != tc.endIndex || !near(width, 75) {
				t.Fatalf("release: calls %d, column %d, width %v", calls, column, width)
			}
			noErrors(t, h)
		})
	}
}

func TestTableResizeCancelRestoresUncontrolledWidth(t *testing.T) {
	show := true
	h := headless(t, newView(func(cx *Cx) Element {
		cols := []*TableColumn[tableRow]{TextCol("a", "A", tableKey).Width(100)}
		if show {
			cols = append(cols, TextCol("b", "B", tableKey).Width(100))
		}
		return Table("t", Slice(tableRows(1), tableKey), cols...).Grow(1)
	}))
	p := mustBounds(t, h, "t/header/b/resize").Center()
	h.Drag(p.X, p.Y, p.X+10, p.Y)
	for _, cause := range []string{"remove", "modal", "aborted release"} {
		p = mustBounds(t, h, "t/header/b/resize").Center()
		h.PressAt(p.X, p.Y)
		h.MoveAt(p.X+20, p.Y)
		if w := mustBounds(t, h, "t/header/b").Width; !near(w, 130) {
			t.Fatalf("%s: during drag: width %v", cause, w)
		}
		h.do(func() {
			switch cause {
			case "remove":
				show = false
				h.w.invalidate(h.w.root)
			case "modal":
				h.app.OpenWindow(WindowOptions{Parent: h.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow}, emptyView()).Close()
			case "aborted release":
				// The input flush can release capture without delivering DragEnd.
				h.w.pointerUp(nil, Point{}, platform.PointerEvent{Button: platform.ButtonLeft}, false)
			}
		})
		h.ReleaseAt(p.X+20, p.Y)
		h.do(func() { show = true; h.w.invalidate(h.w.root) })
		if w := mustBounds(t, h, "t/header/b").Width; !near(w, 110) {
			t.Fatalf("%s: width %v, want prior override 110", cause, w)
		}
	}
	noErrors(t, h)
}

func TestTableSelectionKeys(t *testing.T) {
	sel, opened := -1, -1
	var menu []string
	rows := tableRows(100)
	h := headless(t, newView(func(cx *Cx) Element {
		return testTable(rows).Selected(sel).
			OnSelect(func(cx *Cx, i int) { sel = i }).
			OnActivate(func(cx *Cx, i int) { opened = i }).
			OnRowContextMenu(func(cx *Cx, r tableRow, i int, x, y float32) { menu = append(menu, r.name) })
	}))
	if err := h.Click("t/rows/file3/size"); err != nil || sel != 3 || h.Focused() != "t/rows" {
		t.Fatalf("click: %v sel %d focus %q", err, sel, h.Focused())
	}
	if !h.Find("t/rows/file3").Selected {
		t.Fatal("row not marked selected")
	}
	for _, k := range []string{"down", "down", "pageup", "end"} {
		h.Press(k)
	}
	if sel != 99 || h.Find("t/rows/file99") == nil {
		t.Fatalf("after keys sel %d", sel)
	}
	h.Press("home")
	h.Press("enter")
	if sel != 0 || opened != 0 {
		t.Fatalf("home/enter: sel %d opened %d", sel, opened)
	}
	if err := h.DoubleClick("t/rows/file2/name"); err != nil || opened != 2 || sel != 2 {
		t.Fatalf("double click: %v opened %d sel %d", err, opened, sel)
	}
	h.Press("shift-f10")
	if err := h.RightClick("t/rows/file4/notes"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(menu) != "[file2 file4]" {
		t.Fatalf("row menus %v", menu)
	}
	noErrors(t, h)
}

func TestTableVirtualized(t *testing.T) {
	rows := tableRows(100000)
	built := 0
	h := headless(t, newView(func(cx *Cx) Element {
		return Table("t", Slice(rows, tableKey),
			Col("name", "Name", func(cx *Cx, r tableRow, i int) Element { built++; return Text(r.name) }),
		).RowHeight(20).Grow(1)
	}))
	if built > 40 {
		t.Fatalf("built %d rows for a 300px viewport", built)
	}
	if err := h.Scroll("t/rows", 1e9); err != nil {
		t.Fatal(err)
	}
	if h.Find("t/rows/file99999/name") == nil || h.Find("t/rows/file0") != nil {
		t.Fatal("last row not built after scrolling to the end")
	}
	if b := mustBounds(t, h, "t/header"); !near(b.Y, 0) {
		t.Fatalf("header moved: %v", b)
	}
	noErrors(t, h)
}

func TestTableSemantics(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(testTable(tableRows(3)).Label("Files").Sort(1, true))
	}))
	tbl := h.Find("root/t")
	if tbl.Role != string(RoleTable) || tbl.Label != "Files" || len(tbl.Children) != 2 {
		t.Fatalf("table node %+v", tbl)
	}
	header, body := tbl.Children[0], tbl.Children[1]
	if header.Role != string(RoleRow) || header.Label != "" || len(header.Children) != 3 {
		t.Fatalf("header %+v", header)
	}
	for i, want := range []string{"Name", "Size", "Notes"} {
		if c := header.Children[i]; c.Role != string(RoleColumnHeader) || c.Label != want {
			t.Fatalf("header cell %d: %+v", i, c)
		}
	}
	if sep := header.Children[0].Children; len(sep) != 1 || sep[0].Role != string(RoleSeparator) || len(sep[0].Actions) != 0 {
		t.Fatalf("resize handle %+v", sep)
	}
	if header.Children[1].SortDirection != "descending" || header.Children[1].Value != "" {
		t.Fatalf("sort header: sort=%q value=%q", header.Children[1].SortDirection, header.Children[1].Value)
	}
	if body.ID != "root/t/rows" || len(body.Children) != 3 {
		t.Fatalf("body %+v", body)
	}
	row := body.Children[1]
	if row.Role != string(RoleRow) || row.Label != "file1 10 note 1" || len(row.Children) != 3 {
		t.Fatalf("row %+v", row)
	}
	var labels []string
	for _, c := range row.Children {
		if c.Role != string(RoleCell) || len(c.Children) != 0 {
			t.Fatalf("cell %+v", c)
		}
		labels = append(labels, c.Label)
	}
	if fmt.Sprint(labels) != "[file1 10 note 1]" {
		t.Fatalf("cell labels %q", labels)
	}
	noErrors(t, h)
}

// A table wider than its viewport shows the rows' vertical scrollbar at the
// right edge of the visible part, and a horizontal scrollbar whose thumb
// can be dragged.
func TestTableScrollbars(t *testing.T) {
	rows := tableRows(200)
	h := headless(t, newView(func(cx *Cx) Element { return testTable(rows) }))
	h.Resize(200, 300, 1)
	var vTrack, hTrack, hThumb Rect
	var vOK, hOK bool
	read := func() {
		h.do(func() {
			f := h.w.presented
			vTrack, vOK = f.windowScrollbar(f.byID.get("t/rows"))
			hTrack, hOK = f.windowHScrollbar(f.byID.get("t"))
			hThumb = f.windowHThumb(f.byID.get("t"))
		})
	}
	read()
	if !vOK || vTrack.X+vTrack.Width > 200 || vTrack.X < 150 {
		t.Fatalf("vertical track %v (ok %v) not at the visible right edge", vTrack, vOK)
	}
	if !hOK || hTrack.Y+hTrack.Height > 300 || hTrack.X != 0 {
		t.Fatalf("horizontal track %v (ok %v)", hTrack, hOK)
	}
	x0 := mustBounds(t, h, "t/header/name").X
	// Drag the horizontal thumb to the end: the header scrolls by the
	// whole range (40), the rows with it.
	cy := hThumb.Y + hThumb.Height/2
	h.Drag(hThumb.X+hThumb.Width/2, cy, hThumb.X+hThumb.Width/2+500, cy)
	if hx := mustBounds(t, h, "t/header/name").X; !near(hx, x0-40) {
		t.Fatalf("after dragging the thumb: header x %v, want %v", hx, x0-40)
	}
	checkAligned(t, h, "file0")
	// The vertical scrollbar still works.
	read()
	h.Drag(vTrack.X+5, vTrack.Y+5, vTrack.X+5, vTrack.Y+vTrack.Height)
	if h.Find("t/rows/file199") == nil {
		t.Fatal("dragging the vertical scrollbar did not reach the end")
	}
	noErrors(t, h)
}

func TestTableCellClick(t *testing.T) {
	var clicks [][2]int
	selected, activated := -1, -1
	h := headless(t, newView(func(*Cx) Element {
		return testTable(tableRows(100)).Selected(selected).
			OnSelect(func(_ *Cx, row int) { selected = row }).
			OnActivate(func(_ *Cx, row int) { activated = row }).
			OnCellClick(func(_ *Cx, row, col int) { clicks = append(clicks, [2]int{row, col}) })
	}))
	const cell = "t/rows/file2/size"
	if err := h.Click(cell); err != nil || h.Focused() != cell || selected != 2 {
		t.Fatalf("click: %v focus %q selected %d", err, h.Focused(), selected)
	}
	h.Press("enter")
	h.Press("tab")
	h.Press("space")
	if h.Focused() != "t/rows/file2/notes" || activated != -1 {
		t.Fatalf("cell keys: focus %q, row activated %d", h.Focused(), activated)
	}
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	target := "t/rows/file3/name"
	if n := h.Find(target); n == nil || n.Role != string(RoleCell) || n.Label != "file3" {
		t.Fatalf("semantic cell: %+v", n)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: target, Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(clicks); got != "[[2 1] [2 1] [2 2] [3 0]]" {
		t.Fatalf("cell calls: %s", got)
	}
	h.Focus("t/rows")
	h.Press("enter")
	if activated != 3 {
		t.Fatalf("row activation: %d", activated)
	}
	noErrors(t, h)
}

// wrapTable is a fixed ID column (60) and a flexible message column that
// wraps when *wrap; every third row has a long message.
func wrapTable(rows []tableRow, wrap *bool, maxLines int) *viewFunc {
	return newView(func(cx *Cx) Element {
		msg := TextCol("msg", "Message", func(r tableRow) string {
			if r.size%3 == 0 {
				return strings.Repeat("wrapped words ", 12)
			}
			return "short"
		})
		if *wrap {
			msg.Wrap(maxLines)
		}
		return Table("t", Slice(rows, tableKey),
			TextCol("id", "ID", func(r tableRow) string { return r.name }).Width(60), msg).Grow(1)
	})
}

func wrapRows(n int) []tableRow {
	rows := make([]tableRow, n)
	for i := range rows {
		rows[i] = tableRow{name: fmt.Sprint("r", i), size: i}
	}
	return rows
}

// firstVisibleRow returns the first row of table t shown in its viewport.
func firstVisibleRow(t *testing.T, h *Headless, rows []tableRow) (string, [4]float32) {
	t.Helper()
	list := h.Find("t/rows").Bounds
	for _, r := range rows {
		if n := h.Find("t/rows/" + r.name); n != nil && n.Bounds[1]+n.Bounds[3] > list[1]+0.5 {
			return r.name, n.Bounds
		}
	}
	t.Fatal("no visible row")
	return "", [4]float32{}
}

func TestTableWrap(t *testing.T) {
	rows, wrap := wrapRows(30), true
	h := headless(t, wrapTable(rows, &wrap, 0))
	rowH := mustBounds(t, h, "t/header").Height
	if b := mustBounds(t, h, "t/rows/r1"); !near(b.Height, rowH) {
		t.Fatalf("single-line row %v tall, want the row height %v", b.Height, rowH)
	}
	long := mustBounds(t, h, "t/rows/r0").Height
	if long < 2*rowH {
		t.Fatalf("wrapped row %v tall", long)
	}
	for _, c := range []string{"id", "msg"} {
		if b := mustBounds(t, h, "t/rows/r0/"+c); !near(b.Height, long) {
			t.Fatalf("cell %s %v tall in a %v row", c, b.Height, long)
		}
	}
	if b := mustBounds(t, h, "t/rows/r1"); !near(b.Y, mustBounds(t, h, "t/rows/r0").Y+long) {
		t.Fatalf("row r1 at %v, want below r0", b.Y)
	}
	h2 := headless(t, wrapTable(rows, &wrap, 2))
	if two := mustBounds(t, h2, "t/rows/r0").Height; two <= rowH || two >= long {
		t.Fatalf("2-line row %v tall (row height %v, unlimited %v)", two, rowH, long)
	}
	noErrors(t, h)
	noErrors(t, h2)
}

func TestTableWrapLongTokenStaysInCell(t *testing.T) {
	value := `{"request_id":"` + strings.Repeat("W\u0308", 80) + `"}`
	h := headless(t, newView(func(*Cx) Element {
		rows := Slice([]string{value}, func(string) string { return "row" })
		return Table("t", rows,
			TextCol("json", "JSON", func(s string) string { return s }).Width(104).Wrap(0),
			TextCol("status", "Status", func(string) string { return "200" }),
		).Grow(1)
	}))
	const id = "t/rows/row/json"
	cell := presentedNode(h, id)
	if cell == nil || len(cell.children) != 1 {
		t.Fatal("missing JSON cell text")
	}
	valueNode := cell.children[0]
	if p := valueNode.para; p == nil || len(p.Lines) < 5 || p.Width > valueNode.bounds.Width+1 {
		t.Fatal("JSON token did not wrap to the text width")
	}
	if valueNode.clip.X+valueNode.clip.Width > cell.bounds.X+cell.bounds.Width {
		t.Fatalf("text clip %v extends past the JSON cell %v", valueNode.clip, cell.bounds)
	}
	if h.Find(id).Label != value {
		t.Fatal("wrapping changed the text reported to accessibility")
	}
	noErrors(t, h)
}

// Resizing a column re-measures the rows: heights measured at the old
// widths are dropped and the first visible row stays in place.
func TestTableWrapColumnResize(t *testing.T) {
	rows, wrap := wrapRows(300), true
	h := headless(t, wrapTable(rows, &wrap, 0))
	for range 10 {
		vlMust(t, h.Scroll("t/rows", 300))
	}
	measured := func() (n int) {
		h.do(func() { n = len(h.w.states["t/rows"].rows.byKey) })
		return n
	}
	before := measured()
	key, b0 := firstVisibleRow(t, h, rows)
	p, err := h.center("t/header/id/resize")
	if err != nil {
		t.Fatal(err)
	}
	h.Drag(p.X, p.Y, p.X+100, p.Y)
	if b := mustBounds(t, h, "t/rows/"+key); !near(b.Y, b0[1]) {
		t.Fatalf("first visible row %s moved from %v to %v", key, b0[1], b.Y)
	}
	if after := measured(); after >= before || after > 20 {
		t.Fatalf("%d heights kept after the resize (%d before): stale widths", after, before)
	}
	noErrors(t, h)
}

// Turning wrapping off or on keeps the first visible row.
func TestTableWrapToggle(t *testing.T) {
	rows, wrap := wrapRows(300), true
	v := wrapTable(rows, &wrap, 0)
	h := headless(t, v)
	for range 10 {
		vlMust(t, h.Scroll("t/rows", 300))
	}
	rowH := mustBounds(t, h, "t/header").Height
	for _, on := range []bool{false, true} {
		key, _ := firstVisibleRow(t, h, rows)
		wrap = on
		h.do(func() { h.w.invalidate(v) })
		if got, b := firstVisibleRow(t, h, rows); got != key {
			t.Fatalf("wrap %v: first visible row %s, was %s", on, got, key)
		} else if !on && !near(b[3], rowH) {
			t.Fatalf("unwrapped row %v tall", b[3])
		}
	}
	noErrors(t, h)
}

func TestTableScrollbarVisibilityAndFlash(t *testing.T) {
	var ref Ref
	hideVertical := false
	rows := tableRows(200)
	v := newView(func(*Cx) Element {
		table := testTable(rows).Ref(&ref)
		table.role = RoleGroup
		return table.HoverStyle(func(s *Style) {
			if hideVertical {
				s.ScrollbarVisibilityY(ScrollbarVisibilityHidden)
			}
		})
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	cx := &Cx{w: h.w, view: v}
	for _, flash := range []func(){
		func() { cx.FlashScrollbars("t") },
		func() { cx.FlashScrollbars("t/rows") },
		func() { ref.FlashScrollbars(cx) },
	} {
		h.Advance(scrollbarIdle)
		h.do(flash)
		_, table, repainted := scrollbarSamples(h, "t")
		_, rows, _ := scrollbarSamples(h, "t/rows")
		if !repainted || table.horizontal.opacity != 1 || rows.vertical.opacity != 1 {
			t.Fatal("Table ID, rows ID and Table Ref must all flash both axes")
		}
	}
	h.do(func() {
		hideVertical = true
		h.w.invalidate(v)
	})
	must(t, h.Hover("t/header/name"))
	h.do(func() {
		f := h.w.presented
		if _, ok := f.windowScrollbar(f.byID.get("t/rows")); ok || f.repainted {
			t.Error("Table state style did not hide its rows scrollbar in a full frame")
		}
		if _, ok := f.windowHScrollbar(f.byID.get("t")); !ok {
			t.Error("Table lost its horizontal scrollbar when the rows were hidden")
		}
	})
	noErrors(t, h)
}

func TestTableSelectMutatesModelBeforeCellClickAndActivate(t *testing.T) {
	inModes(t, testTableSelectMutatesModelBeforeCellClickAndActivate)
}

func testTableSelectMutatesModelBeforeCellClickAndActivate(t *testing.T, headless func(*testing.T, View) *Headless) {
	keyFn := func(r tableRow) string { return r.name }

	for _, multi := range []bool{false, true} {
		mode := "single"
		if multi {
			mode = "multi"
		}
		t.Run(mode, func(t *testing.T) {
			model := NewModel(keyFn, tableRows(3)...) // file0, file1, file2
			var sel Selection
			selected := -1
			var clicks [][2]int
			var activated []int
			selectAction := "" // "swap", "remove-before", "remove-target"
			cellClickAction := ""
			var onTableKey func(*Cx, KeyEvent) bool

			applySelectMutation := func() {
				switch selectAction {
				case "swap":
					if model.Len() == 3 {
						model.Swap(1, 2) // file1 moves 1 -> 2
					}
				case "remove-before":
					if model.Len() == 3 {
						model.Remove(0, 1) // file1 moves 1 -> 0
					}
				case "remove-target":
					if model.Len() >= 2 {
						model.Remove(1, 1) // file1 deleted
					}
				}
			}

			v := newView(func(*Cx) Element {
				tb := Table("t", model,
					TextCol("name", "Name", func(r tableRow) string { return r.name }).Width(80),
					TextCol("size", "Size", func(r tableRow) string { return fmt.Sprint(r.size) }).Width(60),
				).Height(160).
					OnKeyDown(func(cx *Cx, e KeyEvent) bool {
						if onTableKey != nil {
							return onTableKey(cx, e)
						}
						return false
					}).
					OnCellClick(func(_ *Cx, row, col int) {
						clicks = append(clicks, [2]int{row, col})
						if cellClickAction == "swap" && model.Len() == 3 {
							model.Swap(1, 2) // moves row 1 -> 2 before OnDoubleClick
						} else if cellClickAction == "remove-target" && row >= 0 && row < model.Len() {
							model.Remove(row, 1)
						}
					}).
					OnActivate(func(_ *Cx, row int) { activated = append(activated, row) })
				if multi {
					tb.Selection(&sel).OnSelectionChange(func(*Cx) { applySelectMutation() })
				} else {
					tb.Selected(selected).OnSelect(func(_ *Cx, row int) {
						selected = row
						applySelectMutation()
					})
				}
				return tb
			})
			h := headless(t, v)

			reset := func(sa, ca string) {
				update(h, v, func() {
					model.Reset(tableRows(3))
					sel.Clear()
					sel.anchor, sel.cursor = "", ""
					selected = -1
					clicks = nil
					activated = nil
					selectAction = sa
					cellClickAction = ca
				})
			}

			doubleClickAt := func(id string) {
				t.Helper()
				p, err := h.center(id)
				if err != nil {
					t.Fatal(err)
				}
				h.do(func() {
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.ButtonLeft, Clicks: 2})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.ButtonLeft, Clicks: 2})
				})
			}

			// 0. Single click: OnSelect swaps file1 (1 -> 2), OnCellClick receives index 2.
			reset("swap", "")
			must(t, h.Click("t/rows/file1/size"))
			if !slices.Equal(clicks, [][2]int{{2, 1}}) || len(activated) != 0 {
				t.Fatalf("single click swap on select: clicks=%v activated=%v, want [[2 1]] []", clicks, activated)
			}

			// 1. OnSelect swaps file1 (1 -> 2): both OnCellClick and double-click OnActivate receive index 2.
			reset("swap", "")
			doubleClickAt("t/rows/file1/size")
			if !slices.Equal(clicks, [][2]int{{2, 1}}) || !slices.Equal(activated, []int{2}) {
				t.Fatalf("swap on select: clicks=%v activated=%v, want [[2 1]] [2]", clicks, activated)
			}

			// 2. OnSelect removes preceding row file0 (file1 moves 1 -> 0): both receive index 0.
			reset("remove-before", "")
			doubleClickAt("t/rows/file1/size")
			if !slices.Equal(clicks, [][2]int{{0, 1}}) || !slices.Equal(activated, []int{0}) {
				t.Fatalf("remove-before on select: clicks=%v activated=%v, want [[0 1]] [0]", clicks, activated)
			}

			// 3. OnSelect deletes target row file1: both OnCellClick and OnActivate are canceled (0 calls).
			reset("remove-target", "")
			doubleClickAt("t/rows/file1/size")
			if len(clicks) != 0 || len(activated) != 0 {
				t.Fatalf("remove-target on select: clicks=%v activated=%v, want empty", clicks, activated)
			}

			// 4. OnCellClick deletes target row: OnCellClick runs once, double-click OnActivate is canceled.
			reset("", "remove-target")
			doubleClickAt("t/rows/file1/size")
			if !slices.Equal(clicks, [][2]int{{1, 1}}) || len(activated) != 0 {
				t.Fatalf("remove-target on cell click: clicks=%v activated=%v, want [[1 1]] []", clicks, activated)
			}

			// 5. OnCellClick swaps target row: double-click OnActivate receives relocated index 2.
			reset("", "swap")
			doubleClickAt("t/rows/file1/size")
			if !slices.Equal(clicks, [][2]int{{1, 1}}) || !slices.Equal(activated, []int{2}) {
				t.Fatalf("swap on cell click: clicks=%v activated=%v, want [[1 1]] [2]", clicks, activated)
			}

			// 6. Focused cell Enter after OnKeyDown removes/swaps row: canceled on delete, relocated on swap.
			reset("", "")
			h.Focus("t/rows/file1/size")
			onTableKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyEnter && model.Len() == 3 {
					model.Remove(1, 1) // removes file1
				}
				return false
			}
			must(t, h.Press("enter"))
			if len(clicks) != 0 {
				t.Fatalf("focused cell Enter after keydown delete: clicks=%v, want empty", clicks)
			}
			onTableKey = nil
			reset("", "")
			h.Focus("t/rows/file1/size")
			onTableKey = func(_ *Cx, e KeyEvent) bool {
				if e.Key == KeyEnter && model.Len() == 3 {
					model.Swap(1, 2) // file1 moves 1 -> 2
				}
				return false
			}
			must(t, h.Press("enter"))
			if !slices.Equal(clicks, [][2]int{{2, 1}}) {
				t.Fatalf("focused cell Enter after keydown swap: clicks=%v, want [[2 1]]", clicks)
			}
			onTableKey = nil
			noErrors(t, h)
		})
	}
}

func TestTableColumnResizeSameIDSeparatorReplacementClearsTableDrag(t *testing.T) {
	replaced := false
	customDrags := 0
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Size(300)
		if !replaced {
			return root.Child(
				Table("t", Slice(tableRows(2), tableKey),
					TextCol("a", "A", tableKey).Width(100),
					TextCol("b", "B", tableKey).Width(100),
				).Height(120),
			)
		}
		return root.Child(
			Div().ID("t").Size(240).Child(
				Div().ID("header").Size(240).Child(
					Div().ID("a").Size(120).Child(
						Div().ID("resize").Size(120).Role(RoleSeparator).
							OnDrag(func(*Cx, DragEvent) { customDrags++ }),
					),
				),
			),
		)
	})
	h := headless(t, v)
	p := mustBounds(t, h, "root/t/header/a/resize").Center()
	h.PressAt(p.X, p.Y)
	h.MoveAt(p.X+20, p.Y)

	update(h, v, func() { replaced = true })
	h.do(func() {
		st := h.w.states["root/t"]
		if st == nil || st.table == nil || st.table.drag != (tableResize{}) {
			t.Fatalf("same-ID non-table separator replacement did not clear table drag lock: st=%+v", st)
		}
		if h.w.interact.captureID() != "" {
			t.Fatalf("same-ID non-table separator replacement retained capture=%q", h.w.interact.captureID())
		}
	})

	h.MoveAt(p.X+35, p.Y)
	h.ReleaseAt(p.X+35, p.Y)
	if customDrags != 0 {
		t.Fatalf("custom separator inherited cancelled table drag: customDrags=%d", customDrags)
	}
	noErrors(t, h)
}
