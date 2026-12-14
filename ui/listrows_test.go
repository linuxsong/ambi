package ui

import (
	"cmp"
	"fmt"
	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// vlHeight is the content height of row id in the variable-height tests.
func vlHeight(id int) float32 { return float32(20 + (id%4)*15) } // 20, 35, 50, 65

func vlList(items *[]rowItem, built *int, est float32, opts func(l *ListElement[rowItem])) *viewFunc {
	return newView(func(cx *Cx) Element {
		l := List("list", Slice(*items, rowKey), func(cx *Cx, r rowItem, i int) Element {
			if built != nil {
				*built++
			}
			return Div().ID("c").Height(vlHeight(r.id))
		}).EstimatedRowHeight(est).Grow(1)
		if opts != nil {
			opts(l)
		}
		return Div().ID("root").Column().SizeFull().Child(l)
	})
}

func vlBounds(t *testing.T, h *Headless, id string) [4]float32 {
	t.Helper()
	n := h.Find(id)
	if n == nil {
		t.Fatalf("no element %q", id)
	}
	return n.Bounds
}

// vlCheckRows verifies that the built rows from..to are stacked without gaps
// or overlaps and have their content heights.
func vlCheckRows(t *testing.T, h *Headless, items []rowItem, from, to int) {
	t.Helper()
	prev := vlBounds(t, h, "root/list/"+rowKey(items[from]))
	for i := from; i <= to; i++ {
		b := vlBounds(t, h, "root/list/"+rowKey(items[i]))
		if want := vlHeight(items[i].id); b[3] != want {
			t.Fatalf("row %d height %v, want %v", i, b[3], want)
		}
		if i > from && b[1] != prev[1]+prev[3] {
			t.Fatalf("row %d at y=%v, previous ends at %v", i, b[1], prev[1]+prev[3])
		}
		prev = b
	}
}

// vlVisible returns the indexes of the rows inside the list's viewport.
func vlVisible(h *Headless, items []rowItem) (first, last int) {
	list := h.Find("root/list").Bounds
	first, last = -1, -1
	for i, it := range items {
		n := h.Find("root/list/" + rowKey(it))
		if n == nil {
			continue
		}
		if b := n.Bounds; b[1]+b[3] > list[1] && b[1] < list[1]+list[3] {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	return first, last
}

func vlFullyVisible(h *Headless, id string) bool {
	list, n := h.Find("root/list"), h.Find(id)
	if list == nil || n == nil {
		return false
	}
	return n.Bounds[1] >= list.Bounds[1]-0.5 && n.Bounds[1]+n.Bounds[3] <= list.Bounds[1]+list.Bounds[3]+0.5
}

func TestHiddenAncestorRestoresListScroll(t *testing.T) {
	hidden := false
	items := intKeys(40)
	v := newView(func(cx *Cx) Element {
		list := List("list", Slice(items, rowKey), func(cx *Cx, item rowItem, index int) Element {
			return Div().Height(20)
		}).RowHeight(20).Height(100).StickToBottom()
		return Div().ID("parent").Column().Hidden(hidden).Child(list)
	})
	h := headless(t, v)
	hide := func(value bool) { update(h, v, func() { hidden = value }) }
	rowY := func(id string) float32 { return mustBounds(t, h, "parent/list/"+id).Y }

	// Detach from the bottom, then reopen at the same row.
	vlMust(t, h.Scroll("parent/list", -400))
	if y := rowY("15"); y != 0 {
		t.Fatalf("row 15 before hiding at %g, want 0", y)
	}
	hide(true)
	hide(false)
	if y := rowY("15"); y != 0 {
		t.Fatalf("restored row 15 at %g, want 0", y)
	}

	// The shorter content clamps the previous offset on expansion.
	hide(true)
	update(h, v, func() { items = items[:8] })
	hide(false)
	if y := rowY("7"); y != 80 {
		t.Fatalf("last row of shortened list at %g, want 80", y)
	}

	// An attached list follows new arrivals even while hidden.
	vlMust(t, h.Scroll("parent/list", 1000))
	hide(true)
	update(h, v, func() { items = intKeys(50) })
	hide(false)
	if y := rowY("49"); y != 80 {
		t.Fatalf("last row after hidden append at %g, want 80", y)
	}
	noErrors(t, h)
}

func TestVariableListMixedHeights(t *testing.T) {
	items := intKeys(1000)
	built := 0
	h := headless(t, vlList(&items, &built, 30, nil))
	if top := h.Find("root/list").Bounds[1]; vlBounds(t, h, "root/list/0")[1] != top {
		t.Fatal("first row not at the top")
	}
	vlCheckRows(t, h, items, 0, 8)
	if built > 40 {
		t.Fatalf("built %d rows", built)
	}
	// The content height counts measured rows and estimates the others.
	var sy, maxY, want float32
	h.do(func() {
		n := h.w.presented.byID.get("root/list")
		sy, maxY = n.scroll.Y, n.scrollMax.Y
		measured := h.w.states["root/list"].rows.byKey
		want = float32(1000-len(measured))*30 - 300
		for k := range measured {
			i, _ := strconv.Atoi(k)
			want += vlHeight(i)
		}
		if len(measured) < 10 || len(measured) > 16 {
			want = -1
		}
	})
	if sy != 0 || maxY != want {
		t.Fatalf("scroll range %v, want %v", maxY, want)
	}
	// Scrolling to the end lands at the end once its rows are measured.
	vlMust(t, h.Scroll("root/list", 1e9))
	if !vlFullyVisible(h, "root/list/999") || vlBounds(t, h, "root/list/999")[1]+65 != h.Find("root/list").Bounds[1]+300 {
		t.Fatalf("last row %v, list %v", vlBounds(t, h, "root/list/999"), h.Find("root/list").Bounds)
	}
	first, last := vlVisible(h, items)
	vlCheckRows(t, h, items, first, last)
	noErrors(t, h)
}

func vlMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestVariableListScrollToIndex(t *testing.T) {
	items := intKeys(10000)
	var target int
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().
			Child(Button("go", "Go").OnClick(func(cx *Cx) { cx.ScrollToIndex("root/list", target, ScrollOptions{}) })).
			Child(List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
				return Div().ID("c").Height(vlHeight(r.id))
			}).EstimatedRowHeight(30).Grow(1))
	})
	h := headless(t, v)
	for _, target = range []int{7000, 7003, 2, 9999, 5000} {
		vlMust(t, h.Click("root/go"))
		if !vlFullyVisible(h, "root/list/"+fmt.Sprint(target)) {
			t.Fatalf("row %d not visible after ScrollToIndex", target)
		}
		first, last := vlVisible(h, items)
		vlCheckRows(t, h, items, first, last)
	}
	noErrors(t, h)
}

// Layout rounds edges to device pixels from unrounded positions, so a
// list starting half a pixel down can get a scroll range a pixel shorter
// than its rows add up to. Scrolling to the last row is then clamped; this
// used to relayout every frame because each pass asked for the same offset.
func TestListScrollToIndexRoundedRange(t *testing.T) {
	for _, c := range []struct {
		variable            bool
		spacer, scale, rowH float32
		rows                int
	}{
		{false, 0.5, 1, 20.8, 37},
		{false, 0.4, 1.25, 21.7, 38},
		{true, 0.4, 1.25, 13.6, 40},
		{true, 1, 1.5, 24.8, 41},
	} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			items := intKeys(c.rows)
			v := newView(func(cx *Cx) Element {
				l := List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
					return Div().ID("c").Height(c.rowH)
				}).Grow(1).Basis(0).MinHeight(0)
				if c.variable {
					l.EstimatedRowHeight(25)
				} else {
					l.RowHeight(c.rowH)
				}
				return Div().ID("root").Column().SizeFull().Child(Div().Height(c.spacer).Shrink(0), l)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 211})
			h.Resize(300, 211, c.scale)
			done := make(chan struct{})
			go func() {
				h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/list", c.rows-1, ScrollOptions{}) })
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("ScrollToIndex never settles") // the frame loop never ends: leave h open
			}
			defer h.Close()
			if !vlFullyVisible(h, fmt.Sprint("root/list/", c.rows-1)) {
				t.Fatalf("last row %v not visible in %v", h.Find(fmt.Sprint("root/list/", c.rows-1)).Bounds, h.Find("root/list").Bounds)
			}
			noErrors(t, h)
		})
	}
}

// Rows above the viewport that are measured or change height do not move
// the first visible row; nor do rows inserted above it.
func TestVariableListAnchoring(t *testing.T) {
	items := intKeys(1000)
	h := headless(t, vlList(&items, nil, 60, nil)) // over-estimated
	vlMust(t, h.Scroll("root/list", 6000))
	first, _ := vlVisible(h, items)
	id := "root/list/" + rowKey(items[first])
	before := vlBounds(t, h, id)
	// Scrolling up measures rows above the anchor: each step moves the
	// content by exactly the wheel delta.
	for range 5 {
		vlMust(t, h.Scroll("root/list", -40))
		if got := vlBounds(t, h, id); got[1] != before[1]+40 {
			t.Fatalf("row moved to %v after scrolling 40px from %v", got[1], before[1])
		}
		before = vlBounds(t, h, id)
	}
	// Insert rows above: the visible rows stay.
	first, _ = vlVisible(h, items)
	id = "root/list/" + rowKey(items[first])
	before = vlBounds(t, h, id)
	more := make([]rowItem, 0, len(items)+50)
	for i := range 50 {
		more = append(more, rowItem{id: 100000 + i})
	}
	items = append(more, items...)
	h.do(func() { h.w.invalidate(h.w.root) })
	if got := vlBounds(t, h, id); got != before {
		t.Fatalf("row moved after inserting above: %v -> %v", before, got)
	}
	noErrors(t, h)
}

// Built rows above the viewport (the overscan) that change height do not
// move the visible rows.
func TestVariableListAnchorOnResize(t *testing.T) {
	items := intKeys(500)
	grow := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
				hh := vlHeight(r.id)
				if grow {
					hh += 30
				}
				return Div().ID("c").Height(hh)
			}).EstimatedRowHeight(40).Grow(1))
	})
	h := headless(t, v)
	vlMust(t, h.Scroll("root/list", 3000))
	first, last := vlVisible(h, items)
	id := "root/list/" + rowKey(items[first])
	before := vlBounds(t, h, id)
	if h.Find("root/list/"+rowKey(items[first-1])) == nil {
		t.Fatal("no overscan row above")
	}
	grow = true
	h.do(func() { h.w.invalidate(v) })
	if got := vlBounds(t, h, id); got[1] != before[1] {
		t.Fatalf("first visible row moved: %v -> %v", before, got)
	}
	_, last = vlVisible(h, items)
	if b := vlBounds(t, h, "root/list/"+rowKey(items[last-1])); b[3] != vlHeight(items[last-1].id)+30 {
		t.Fatalf("row not re-measured: %v", b)
	}
	noErrors(t, h)
}

// A chat: the list sticks to the bottom while messages arrive and while
// the last one grows.
func TestVariableListStickToBottom(t *testing.T) {
	type msg struct {
		id   int
		text string
	}
	msgs := []msg{{0, "hello"}}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			List("list", Slice(msgs, func(m msg) string { return fmt.Sprint(m.id) }), func(cx *Cx, m msg, i int) Element {
				return Div().Padding(4).Child(Text(m.text).ID("t"))
			}).EstimatedRowHeight(24).StickToBottom().Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 300})
	defer h.Close()
	atEnd := func() bool {
		list := h.Find("root/list").Bounds
		lastRow := h.Find("root/list/" + fmt.Sprint(len(msgs)-1))
		return lastRow != nil && absDiff(lastRow.Bounds[1]+lastRow.Bounds[3], list[1]+list[3]) < 0.5
	}
	for i := 1; i < 40; i++ {
		msgs = append(msgs, msg{i, strings.Repeat("word ", i)})
		h.do(func() { h.w.invalidate(v) })
		if i > 12 && !atEnd() {
			t.Fatalf("not at the bottom after message %d", i)
		}
	}
	// The last message grows (streaming): still at the bottom.
	for i := 0; i < 10; i++ {
		msgs[len(msgs)-1].text += strings.Repeat(" more", 8)
		h.do(func() { h.w.invalidate(v) })
		if !atEnd() {
			t.Fatalf("not at the bottom after the last message grew (%d)", i)
		}
	}
	// Scrolled up, growth does not move the visible rows.
	vlMust(t, h.Scroll("root/list", -200))
	first := h.Find("root/list").Children[0].ID
	before := vlBounds(t, h, first)
	msgs[len(msgs)-1].text += strings.Repeat(" more", 8)
	h.do(func() { h.w.invalidate(v) })
	if got := vlBounds(t, h, first); got != before || atEnd() {
		t.Fatalf("scrolled-up list moved: %v -> %v", before, got)
	}
	// Also when the scroll and the growth arrive in the same frame.
	vlMust(t, h.Scroll("root/list", 1e6))
	for i := range 10 {
		msgs = append(msgs, msg{len(msgs), fmt.Sprint("short ", i)})
	}
	h.do(func() { h.w.invalidate(v) })
	if !atEnd() {
		t.Fatal("not back at the bottom")
	}
	first = "root/list/" + fmt.Sprint(len(msgs)-4)
	before = vlBounds(t, h, first)
	p, _ := h.center("root/list")
	h.do(func() {
		h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DY: -40, Precise: true})
		msgs[len(msgs)-1].text += strings.Repeat(" more", 8)
		h.w.invalidate(v)
	})
	if got := vlBounds(t, h, first); got[1] != before[1]+40 {
		t.Fatalf("row moved to %v, want %v", got, before[1]+40)
	}
	noErrors(t, h)
}

func TestVariableListBuildsOnlyVisibleRows(t *testing.T) {
	items := intKeys(100000)
	built := 0
	h := headless(t, vlList(&items, &built, 40, nil))
	if built > 60 {
		t.Fatalf("built %d rows", built)
	}
	for _, dy := range []float32{1e6, 1e6, -5e5, 1e9} {
		built = 0
		vlMust(t, h.Scroll("root/list", dy))
		if built > 80 {
			t.Fatalf("built %d rows after scrolling %v", built, dy)
		}
	}
	if !vlFullyVisible(h, "root/list/99999") {
		t.Fatal("last row not visible at the end")
	}
	noErrors(t, h)
}

// Wrapped text gets taller when the list gets narrower: the measurements
// are redone and the rows stay stacked.
func TestVariableListWidthChange(t *testing.T) {
	text := strings.Repeat("lorem ipsum dolor ", 6)
	items := intKeys(200)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
				return Div().Child(Text(text).ID("t"))
			}).EstimatedRowHeight(30).Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 300})
	defer h.Close()
	vlMust(t, h.Scroll("root/list", 1500))
	first, _ := vlVisible(h, items)
	id := "root/list/" + rowKey(items[first])
	wide := vlBounds(t, h, id)
	h.Resize(250, 300, 1)
	narrow := vlBounds(t, h, id)
	if narrow[3] <= wide[3] {
		t.Fatalf("row did not get taller: %v -> %v", wide, narrow)
	}
	if narrow[1] != wide[1] {
		t.Fatalf("first visible row moved: %v -> %v", wide, narrow)
	}
	f, l := vlVisible(h, items)
	for i := f + 1; i <= l; i++ {
		a, b := vlBounds(t, h, "root/list/"+rowKey(items[i-1])), vlBounds(t, h, "root/list/"+rowKey(items[i]))
		if b[1] != a[1]+a[3] || b[3] != narrow[3] {
			t.Fatalf("rows %d, %d: %v %v", i-1, i, a, b)
		}
	}
	noErrors(t, h)
}

func TestVariableListSelectionKeys(t *testing.T) {
	items := intKeys(2000)
	sel := -1
	var menu []int
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
				return Div().ID("c").Height(vlHeight(r.id)).
					OnContextMenu(func(cx *Cx, x, y float32) { menu = append(menu, i) })
			}).EstimatedRowHeight(30).Selected(sel).OnSelect(func(cx *Cx, i int) { sel = i }).Grow(1))
	})
	h := headless(t, v)
	vlMust(t, h.Click("root/list/3"))
	if sel != 3 || h.Focused() != "root/list" {
		t.Fatalf("sel %d focus %q", sel, h.Focused())
	}
	for range 30 {
		prev := sel
		vlMust(t, h.Press("pagedown"))
		if sel <= prev || !vlFullyVisible(h, "root/list/"+fmt.Sprint(sel)) {
			t.Fatalf("pagedown from %d to %d", prev, sel)
		}
		// A page is about what fits in the viewport.
		if sel-prev > 300/20 {
			t.Fatalf("page of %d rows", sel-prev)
		}
	}
	vlMust(t, h.Press("end"))
	if sel != 1999 || !vlFullyVisible(h, "root/list/1999") {
		t.Fatalf("end: sel %d", sel)
	}
	vlMust(t, h.Press("pageup"))
	if !vlFullyVisible(h, "root/list/"+fmt.Sprint(sel)) {
		t.Fatalf("pageup: %d", sel)
	}
	vlMust(t, h.Press("home"))
	if sel != 0 || !vlFullyVisible(h, "root/list/0") {
		t.Fatalf("home: sel %d", sel)
	}
	vlMust(t, h.Press("shift-f10"))
	if len(menu) != 1 || menu[0] != 0 {
		t.Fatalf("context menu %v", menu)
	}
	// Agents see the built rows and select by activating one.
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
	vlMust(t, err)
	obs, err := c.Observe(agent.ObserveParams{Root: "root/list"})
	vlMust(t, err)
	if len(obs.Tree.Children) == 0 || obs.Tree.Children[1].ID != "root/list/1" {
		t.Fatalf("observed rows %+v", obs.Tree.Children)
	}
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/list/1", Op: agent.OpActivate})
	vlMust(t, err)
	if sel != 1 {
		t.Fatalf("agent activate: sel %d", sel)
	}
	noErrors(t, h)
}

// Scrollbar dragging reaches the measured end of the list.
func TestVariableListScrollbar(t *testing.T) {
	items := intKeys(3000)
	h := headless(t, vlList(&items, nil, 30, nil))
	var track Rect
	h.do(func() { track, _ = h.w.presented.windowScrollbar(h.w.presented.byID.get("root/list")) })
	top := Point{track.X + 5, track.Y + 5}
	h.do(func() { h.w.pointer(pe(pDown, top)) })
	h.do(func() { h.w.pointer(pe(pMove, Point{top.X, track.Y + track.Height/2})) })
	first, last := vlVisible(h, items)
	if first < 1000 || first > 2000 {
		t.Fatalf("half way down shows rows %d..%d", first, last)
	}
	vlCheckRows(t, h, items, first, last)
	h.do(func() { h.w.pointer(pe(pMove, Point{top.X, track.Y + track.Height + 50})) })
	h.do(func() { h.w.pointer(pe(pUp, Point{top.X, track.Y + track.Height + 50})) })
	if !vlFullyVisible(h, "root/list/2999") {
		t.Fatal("dragging the thumb to the bottom did not reach the last row")
	}
	noErrors(t, h)
}

// Auto-scrolling a variable-height List takes the dragged row out of the
// built rows; the drag goes on and drops.
func TestVariableListDragPastVirtualization(t *testing.T) {
	keys := make([]string, 300)
	for i := range keys {
		keys[i] = fmt.Sprint("k", i)
	}
	var drops []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(keys, func(k string) string { return k }), func(cx *Cx, k string, i int) Element {
				return Div().ID("card").Height(vlHeight(i)).Draggable(k).
					OnDrop(func(cx *Cx, e DropEvent) { drops = append(drops, fmt.Sprint(e.Data, "->", k)) })
			}).EstimatedRowHeight(40).Width(200).Height(100))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	vlMust(t, h.StartDrag("root/list/k0/card"))
	vlMust(t, h.DragOverAt("root/list", 100, 98))
	for i := 0; i < 20; i++ {
		h.Advance(50 * time.Millisecond)
	}
	if h.Find("root/list/k0") != nil {
		t.Fatal("did not scroll the source out of the built rows")
	}
	h.Drop()
	if len(drops) != 1 || !strings.HasPrefix(drops[0], "k0->") || drops[0] == "k0->k0" {
		t.Fatalf("drops %v", drops)
	}
	noErrors(t, h)
}

// BenchmarkListScroll measures a frame of a 100k-row list scrolled by 53px
// per frame: uniform rows, variable-height rows of wrapped text, and
// variable-height rows whose view re-renders every frame (an OnScroll
// handler, for example).
func BenchmarkListScroll(b *testing.B) {
	words := strings.Fields(strings.Repeat("lorem ipsum dolor sit amet consectetur ", 4))
	for _, mode := range []string{"uniform", "variable", "variable-rerender"} {
		b.Run(mode, func(b *testing.B) {
			items := intKeys(100000)
			v := newView(func(cx *Cx) Element {
				l := List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
					return Div().Padding(4).Child(Text(strings.Join(words[:1+r.id*7%len(words)], " ")).ID("t"))
				}).Grow(1)
				if mode == "uniform" {
					l.RowHeight(40)
				} else {
					l.EstimatedRowHeight(40)
				}
				return Div().ID("root").Column().SizeFull().Child(l)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 600})
			defer h.Close()
			h.do(func() {
				b.ReportAllocs()
				runtime.GC()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					st := h.w.state("root/list")
					if st.setScrollY(st.scroll.Y + 53); st.scroll.Y >= h.w.presented.byID.get("root/list").scrollMax.Y {
						st.setScrollY(0)
					}
					if mode == "variable-rerender" {
						h.w.invalidate(v)
					}
					h.w.markDirty()
					h.w.produceFrame(true)
				}
				b.StopTimer()
			})
		})
	}
}

// vlCovered checks that the rows built for list "root/list" over items
// 0..n-1 cover its viewport without gaps: the rows at the viewport edges
// reach past them unless they are the first or last row.
func vlCovered(t *testing.T, h *Headless, n int) {
	t.Helper()
	list := h.Find("root/list")
	type row struct {
		i    int
		y, h float32
	}
	var rows []row
	for _, c := range list.Children {
		i, _ := strconv.Atoi(c.ID[strings.LastIndexByte(c.ID, '/')+1:])
		rows = append(rows, row{i, c.Bounds[1], c.Bounds[3]})
	}
	if len(rows) == 0 {
		t.Fatal("no rows built")
	}
	slices.SortFunc(rows, func(a, b row) int { return cmp.Compare(a.y, b.y) })
	for k := 1; k < len(rows); k++ {
		if rows[k].y != rows[k-1].y+rows[k-1].h {
			t.Fatalf("gap or overlap between rows %d and %d: %+v", rows[k-1].i, rows[k].i, rows)
		}
	}
	top, bottom := rows[0], rows[len(rows)-1]
	edge := func(i int) bool { return i == 0 || i == n-1 }
	if top.y > list.Bounds[1]+0.5 && !edge(top.i) {
		t.Fatalf("viewport top %v not covered: top row %+v", list.Bounds[1], top)
	}
	if lb := list.Bounds[1] + list.Bounds[3]; bottom.y+bottom.h < lb-0.5 && !edge(bottom.i) {
		t.Fatalf("viewport bottom %v not covered: bottom row %+v", lb, bottom)
	}
}

func vlRowHeight(variable bool, id int) float32 {
	if variable {
		return vlHeight(id)
	}
	return 30
}

// A ColumnReverse List has row 0 at the bottom and scrolls up through the
// rows with negative offsets, as a ColumnReverse Div does; the selection
// keys move on screen.
func TestListColumnReverse(t *testing.T) {
	for _, variable := range []bool{false, true} {
		t.Run(fmt.Sprint("variable=", variable), func(t *testing.T) {
			items := intKeys(1000)
			var target int
			sel := -1
			built := 0
			v := newView(func(cx *Cx) Element {
				l := List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
					built++
					return Div().ID("c").Height(vlRowHeight(variable, r.id))
				}).ColumnReverse().Selected(sel).OnSelect(func(cx *Cx, i int) { sel = i }).Grow(1)
				if variable {
					l.EstimatedRowHeight(40)
				} else {
					l.RowHeight(30)
				}
				return Div().ID("root").Column().SizeFull().
					Child(Button("go", "Go").OnClick(func(cx *Cx) { cx.ScrollToIndex("root/list", target, ScrollOptions{}) })).
					Child(l)
			})
			h := headless(t, v)
			list := vlBounds(t, h, "root/list")
			if b := vlBounds(t, h, "root/list/0"); b[1]+b[3] != list[1]+list[3] {
				t.Fatalf("row 0 at %v, list %v", b, list)
			}
			if b0, b1 := vlBounds(t, h, "root/list/0"), vlBounds(t, h, "root/list/1"); b1[1]+b1[3] != b0[1] {
				t.Fatalf("row 1 %v not above row 0 %v", b1, b0)
			}
			vlCovered(t, h, 1000)
			if built > 40 {
				t.Fatalf("built %d rows", built)
			}
			var minY float32
			h.do(func() { minY = h.w.presented.byID.get("root/list").scrollMin.Y })
			if minY >= 0 {
				t.Fatalf("scroll range min %v", minY)
			}
			for _, dy := range []float32{-1000, -1000, 300} {
				vlMust(t, h.Scroll("root/list", dy))
				vlCovered(t, h, 1000)
			}
			vlMust(t, h.Scroll("root/list", -1e9))
			if b := vlBounds(t, h, "root/list/999"); b[1] != list[1] {
				t.Fatalf("last row %v not at the top %v", b, list[1])
			}
			for _, target = range []int{500, 3, 998, 0} {
				vlMust(t, h.Click("root/go"))
				if !vlFullyVisible(h, "root/list/"+fmt.Sprint(target)) {
					t.Fatalf("row %d not visible", target)
				}
				vlCovered(t, h, 1000)
			}
			vlMust(t, h.Click("root/list/0"))
			vlMust(t, h.Press("up")) // the row above
			if sel != 1 {
				t.Fatalf("up selected %d", sel)
			}
			vlMust(t, h.Press("pageup"))
			if sel <= 2 || !vlFullyVisible(h, "root/list/"+fmt.Sprint(sel)) {
				t.Fatalf("pageup selected %d", sel)
			}
			vlMust(t, h.Press("home")) // the top: the last row
			if sel != 999 || !vlFullyVisible(h, "root/list/999") {
				t.Fatalf("home selected %d", sel)
			}
			vlMust(t, h.Press("end"))
			if sel != 0 || !vlFullyVisible(h, "root/list/0") {
				t.Fatalf("end selected %d", sel)
			}
			noErrors(t, h)
		})
	}
}

// Padding of a List is part of its scroll range: the rows next to the
// padding are built, and scrolling to the first or last row shows it.
func TestListPadding(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, variable := range []bool{false, true} {
			t.Run(fmt.Sprint("reverse=", reverse, ",variable=", variable), func(t *testing.T) {
				items := intKeys(1000)
				var target int
				grow := float32(0)
				v := newView(func(cx *Cx) Element {
					l := List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
						return Div().ID("c").Height(vlRowHeight(variable, r.id) + grow)
					}).PaddingTop(100).PaddingBottom(70).Grow(1)
					if variable {
						l.EstimatedRowHeight(40)
					} else {
						l.RowHeight(30)
					}
					if reverse {
						l.ColumnReverse()
					}
					return Div().ID("root").Column().SizeFull().
						Child(Button("go", "Go").OnClick(func(cx *Cx) { cx.ScrollToIndex("root/list", target, ScrollOptions{}) })).
						Child(l)
				})
				h := headless(t, v)
				list := vlBounds(t, h, "root/list")
				lt, lb := list[1], list[1]+list[3]
				// Where row i sits when it is the first (or last) row in view.
				startEdge := func(i int) bool {
					b := vlBounds(t, h, "root/list/"+fmt.Sprint(i))
					if reverse {
						return b[1]+b[3] == lb-70
					}
					return b[1] == lt+100
				}
				endEdge := func(i int) bool {
					b := vlBounds(t, h, "root/list/"+fmt.Sprint(i))
					if reverse {
						return b[1] == lt+100
					}
					return b[1]+b[3] == lb-70
				}
				if !startEdge(0) {
					t.Fatal("row 0 not after the padding")
				}
				vlCovered(t, h, 1000)
				toEnd := float32(1e9)
				if reverse {
					toEnd = -1e9
				}
				vlMust(t, h.Scroll("root/list", toEnd))
				vlCovered(t, h, 1000)
				if !endEdge(999) {
					t.Fatalf("last row %v not before the end padding (list %v)", vlBounds(t, h, "root/list/999"), list)
				}
				for _, target = range []int{0, 999, 500, 0, 600} {
					vlMust(t, h.Click("root/go"))
					vlCovered(t, h, 1000)
					id := "root/list/" + fmt.Sprint(target)
					switch {
					case target == 0 && !startEdge(0), target == 999 && !endEdge(999):
						t.Fatalf("row %d does not show its padding: %v", target, vlBounds(t, h, id))
					case !vlFullyVisible(h, id):
						t.Fatalf("row %d not visible", target)
					}
				}
				if !variable {
					return
				}
				// Anchoring: all rows grow, the built ones before the first
				// visible row (the lowest index in view) too. That row's
				// edge on row 0's side stays.
				vlMust(t, h.Scroll("root/list", -toEnd/1e9*40))
				var first string
				for _, c := range h.Find("root/list").Children {
					if b := c.Bounds; (!reverse && b[1]+b[3] > lt) || (reverse && b[1] < lb) {
						first = c.ID
						break
					}
				}
				edge := func() float32 {
					b := vlBounds(t, h, first)
					if reverse {
						return b[1] + b[3]
					}
					return b[1]
				}
				before := edge()
				grow = 20
				h.do(func() { h.w.invalidate(v) })
				if got := edge(); got != before {
					t.Fatalf("row %s moved: %v -> %v", first, before, got)
				}
				vlCovered(t, h, 1000)
				noErrors(t, h)
			})
		}
	}
}

// BenchmarkVariableListUpdate measures a change near the start of a fully
// measured list, including a synthetic Table rows element on each rebuild.
func BenchmarkVariableListUpdate(b *testing.B) {
	model := NewModel(rowKey, intKeys(10000)...)
	for _, table := range []bool{false, true} {
		b.Run(fmt.Sprintf("table=%v", table), func(b *testing.B) {
			s := &listSpec{src: List("rows", model, nil), n: model.Len(), key: model.Key, est: 30, tableRows: table}
			r := &rowHeights{}
			r.sync(s)
			for i := range s.n {
				r.measure(i, s.key(i), false, vlHeight(i))
			}
			r.sync(s)
			s.rows = r
			b.ReportAllocs()
			for b.Loop() {
				if table {
					s.src = List("rows", model, nil)
				}
				r.measure(1, s.key(1), false, 75-r.h[1])
				r.sync(s)
				s.rowAt(s.rowTop(s.n / 2))
			}
		})
	}
}

func TestVariableListScaleAnchor(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%v", reverse), func(t *testing.T) {
			items := intKeys(3000)
			v := vlList(&items, nil, 30.4, func(l *ListElement[rowItem]) {
				if reverse {
					l.ColumnReverse()
				}
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, verifyIncremental: true})
			defer h.Close()
			dy := float32(42007)
			if reverse {
				dy = -dy
			}
			vlMust(t, h.Scroll("root/list", dy))
			first, _ := vlVisible(h, items)
			id := "root/list/" + rowKey(items[first])
			edge := func() float32 {
				b := vlBounds(t, h, id)
				if reverse {
					return b[1] + b[3]
				}
				return b[1]
			}
			want := edge()
			for _, scale := range []float32{2, 1, 2, 1} {
				h.do(func() {
					if scale == 1 {
						items = slices.Insert(items, 0, rowItem{id: len(items) + 1})
						h.w.invalidate(v)
					}
					(*platformHandler)(h.w).Resized(240, 180, scale)
				})
				if got := edge(); absDiff(got, want) > 1/scale {
					t.Fatalf("scale %v: %s moved from %v to %v", scale, id, want, got)
				}
				vlCovered(t, h, len(items))
			}
			noErrors(t, h)
		})
	}
}

func TestVariableListPrefixUpdates(t *testing.T) {
	model := NewModel(rowKey, intKeys(10000)...)
	calls := 0
	s := &listSpec{est: 20, tableRows: true, key: func(i int) string { calls++; return model.Key(i) }}
	r := &rowHeights{}
	s.rows = r
	heights := make(map[string]float32)
	syncRows := func() {
		s.src, s.n = List("rows", model, nil), model.Len()
		r.sync(s)
	}
	check := func(step string) {
		t.Helper()
		top := float32(0)
		for i := range s.n {
			key := model.Key(i)
			h, ok := heights[key]
			if !ok {
				h = s.est
			}
			if s.rowTop(i) != top || s.rowAt(top) != i || s.rowAt(top+h-0.5) != i {
				t.Fatalf("%s: index %d, key %q, offset %v want %v, inverse %d..%d", step, i, key, s.rowTop(i), top, s.rowAt(top), s.rowAt(top+h-0.5))
			}
			top += h
		}
		if s.rowTop(s.n) != top || s.rowAt(top) != s.n || s.rowAt(-1) != 0 {
			t.Fatalf("%s: total %v want %v, end index %d", step, s.rowTop(s.n), top, s.rowAt(top))
		}
	}
	syncRows()
	check("unmeasured")
	for start := 0; start < s.n; start += 25 {
		for i := start; i < start+25; i++ {
			key := model.Key(i)
			heights[key] = vlHeight(i) + 0.5
			r.measure(i, key, false, heights[key])
		}
		calls = 0
		syncRows()
		if calls != 0 {
			t.Fatalf("scroll at %d revisited %d keys", start, calls)
		}
	}
	check("measured")
	if r.uniformOffset(0, 32) != 0 || r.uniformOffset(s.rowTop(s.n)+3, 32) != float32(s.n)*32+3 {
		t.Fatal("uniform conversion changed the leading or trailing offset")
	}
	for _, i := range []int{0, 1, 63, 64, 65, 8191, 8192, 8193, 9999} {
		key := model.Key(i)
		heights[key] += 2
		r.measure(i, key, false, heights[key])
		check("changed")
	}
	model.Swap(1, 9000)
	syncRows()
	check("swapped")
	model.Insert(10, rowItem{id: 11000})
	syncRows()
	check("inserted")
	model.Remove(4, 200)
	syncRows()
	check("deleted")
	model.Append(rowItem{id: 12000}, rowItem{id: 12001})
	syncRows()
	check("appended")
	model.Remove(model.Len()-2, 2)
	syncRows()
	check("truncated")
	s.est = 19.5
	clear(heights)
	syncRows()
	check("new estimate")
	model.Clear()
	syncRows()
	check("empty")
}

func TestVariableListTableRowSource(t *testing.T) {
	owner := newView(func(*Cx) Element { return nil })
	b := &builder{w: &windowRuntime{}, componentOwner: owner, componentOutputID: 12}
	list := List("rows", Slice(intKeys(5), rowKey), nil)
	n := &node{nodeBuild: &nodeBuild{owner: owner, list: &listSpec{src: list, tableRows: true}}}
	b.tableRowSource(n)
	if n.list.src != uint64(12) {
		t.Fatal("wrapped table lost the component output identity")
	}
	n.list.src = list
	b.setDynamicLower(true)
	b.tableRowSource(n)
	if n.list.src != list {
		t.Fatal("dynamic rows must not share the component's output identity")
	}
	b.setDynamicLower(false)
	versioned := List("rows", NewModel(rowKey, intKeys(5)...), nil)
	n.list.src = versioned
	b.tableRowSource(n)
	if n.list.src != versioned {
		t.Fatal("observable rows must retain their structural version source")
	}
}

func TestVariableListWrappedTableRetainsMeasurements(t *testing.T) {
	items := wrapRows(1000)
	calls := 0
	v := newView(func(*Cx) Element {
		return Table("t", Slice(items, func(r tableRow) string {
			calls++
			return r.name
		}), TextCol("msg", "Message", func(r tableRow) string {
			return strings.Repeat("text ", 1+r.size%12)
		}).Width(140).Wrap(0)).Grow(1)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 240, verifyIncremental: true})
	defer h.Close()
	for range 30 {
		vlMust(t, h.Scroll("t/rows", 180))
	}
	var measured int
	h.do(func() {
		measured = len(h.w.states["t/rows"].rows.byKey)
		calls = 0
	})
	vlMust(t, h.Scroll("t/rows", 15))
	if measured < 50 || calls >= measured {
		t.Fatalf("scroll revisited %d keys with %d measured rows", calls, measured)
	}
	id, before := firstVisibleRow(t, h, items)
	update(h, v, func() { items[0], items[1] = items[1], items[0] })
	h.do(func() {
		r := h.w.states["t/rows"].rows
		if m, ok := r.byKey["r0"]; !ok || m.idx != 1 {
			t.Errorf("offscreen measurement did not follow reordered key: %+v", m)
		}
	})
	if got := vlBounds(t, h, "t/rows/"+id); got != before {
		t.Fatalf("reorder moved anchor %q from %v to %v", id, before, got)
	}
	noErrors(t, h)
}
