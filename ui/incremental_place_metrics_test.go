//go:build ambi_metrics

package ui

import (
	"fmt"
	"slices"
	"testing"
)

// Place's fast path for kept subtrees (2.3e-2): these run with verification,
// which checks every kept placement against a full visit and the frame
// against a full build, and count which path each shared subtree took.

// placeCounts enables metrics; the returned function sums the shared
// subtrees placement kept without a visit, and those it checked, over the
// frames since its last call.
func placeCounts(h *Headless) func() (skipped, rechecked int) {
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	return func() (skipped, rechecked int) {
		for _, m := range drainFrameMetrics(h, recorder) {
			skipped += m.PlaceSkipped
			rechecked += m.Rechecked
		}
		return skipped, rechecked
	}
}

func expectPlaceCounts(t *testing.T, counts func() (int, int), step string, skipped, rechecked int) {
	t.Helper()
	if s, r := counts(); s != skipped || r != rechecked {
		t.Errorf("%s: %d subtrees kept and %d checked, want %d and %d", step, s, r, skipped, rechecked)
	}
}

// A row that grows moves the rows after it: the rows before it are kept
// without a visit, the rows after it and a subtree whose parent moved are
// checked and copied.
func TestPlaceSkipRowsAroundGrowingRow(t *testing.T) {
	const count = 6
	tall := false
	rows := make([]*viewFunc, count)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			height := float32(20)
			if i == 2 && tall {
				height = 50
			}
			return Div().ID(fmt.Sprint("r", i)).Height(height).Child(Text(fmt.Sprint("row ", i)).ID("t"))
		})
	}
	footer := newView(func(cx *Cx) Element { return Text("footer").ID("footer") })
	label := "a"
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for _, r := range rows {
			col.Child(Embed(r))
		}
		// The anonymous wrapper is built again, at its new position; the
		// footer within keeps its position relative to it.
		return Div().ID("root").Column().Child(col, Div().Child(Text(label), Embed(footer)))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	before := map[string]*node{}
	for i := range count {
		id := fmt.Sprint("root/col/r", i, "/t")
		before[id] = presentedNode(h, id)
	}
	h.do(func() { tall = true; label = "b"; h.w.invalidate(rows[2]); h.w.invalidate(root) })
	noErrors(t, h)
	expectPlaceCounts(t, counts, "row 2 grows", 2, count-3+1)
	for i := range count {
		id := fmt.Sprint("root/col/r", i, "/t")
		n := presentedNode(h, id)
		if want := float32(20*i + 30*min(1, max(0, i-2))); n.bounds.Y != want {
			t.Errorf("%s at y=%v, want %v", id, n.bounds.Y, want)
		}
		if (n == before[id]) != (i < 2) {
			t.Errorf("%s shared=%v", id, n == before[id])
		}
	}
	if n := presentedNode(h, "root/footer"); n.bounds.Y < 150 {
		t.Errorf("footer at y=%v", n.bounds.Y)
	}
	// The other rows, row 4's reused element and the footer's wrapper.
	update(h, rows[4], func() {})
	noErrors(t, h)
	expectPlaceCounts(t, counts, "row 4 renders again", count+1, 0)
}

// Scroll containers in kept subtrees: the fast path lists them for OnScroll,
// checks their scroll geometry and applies place's state writes.
func TestPlaceSkipScrollContainers(t *testing.T) {
	const id = "root/box/scroll"
	label, request := "a", float32(-1)
	var infos []ScrollInfo
	child := newView(func(cx *Cx) Element {
		list := Div().ID("scroll").Column().Height(80).OverflowYScroll().OnScroll(func(_ *Cx, s ScrollInfo) { infos = append(infos, s) })
		for i := range 20 {
			list.Child(Text(fmt.Sprint("line ", i)).Height(20))
		}
		return Div().ID("box").Child(list)
	})
	poker := newView(func(cx *Cx) Element {
		if request >= 0 {
			cx.ScrollTo(id, request, ScrollOptions{})
			request = -1
		}
		return Text(label).ID("label")
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(child), Embed(poker)) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	var max float32
	h.do(func() { max = h.w.presented.byID.get(id).scrollMax.Y })
	check := func(step string, y float32) {
		t.Helper()
		h.do(func() {
			f := h.w.presented
			n := f.byID.get(id)
			st := h.w.states[id]
			if n.scroll.Y != y || st.scroll.Y != y || st.viewport.Height != 80 || st.lastMaxY != max || !slices.Contains(f.scrollers, n) {
				t.Errorf("%s: scroll %v, state %v, viewport %v, max %v, listed %v", step, n.scroll.Y, st.scroll.Y, st.viewport, st.lastMaxY, slices.Contains(f.scrollers, n))
			}
		})
		if n := len(infos); n == 0 || infos[n-1].Y != y || infos[n-1].MaxY != max {
			t.Errorf("%s: OnScroll calls %v", step, infos)
		}
	}
	notified := len(infos)
	update(h, poker, func() { label = "b" })
	noErrors(t, h)
	expectPlaceCounts(t, counts, "sibling changes", 1, 0)
	check("sibling changes", 0)
	if len(infos) != notified {
		t.Errorf("OnScroll ran for a kept container: %v", infos)
	}

	// A later sibling scrolls the container while the pass keeps it. The
	// container's view read the state, so the pass is built again.
	update(h, poker, func() { request = 100 })
	noErrors(t, h)
	counts()
	check("sibling scrolls", 100)
}

// A Render later in the pass scrolls a container within elements reused
// earlier in it: placement finds the new offset, and clamps one past the end
// on the fast path.
func TestPlaceSkipMemoScrolledLater(t *testing.T) {
	const id = "root/memo/scroll"
	tick, request := 0, float32(-1)
	child := newView(func(cx *Cx) Element {
		list := Div().ID("scroll").Column().Height(80).OverflowYScroll()
		for i := range 20 {
			list.Child(Text(fmt.Sprint("line ", i)).Height(20))
		}
		return Div().Column().Child(Text(fmt.Sprint(tick)), Div().ID("memo").Child(list))
	})
	poker := newView(func(cx *Cx) Element {
		if request >= 0 {
			cx.ScrollTo(id, request, ScrollOptions{})
			request = -1
		}
		return Text("poker")
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(child), Embed(poker)) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	var max float32
	h.do(func() { max = h.w.presented.byID.get(id).scrollMax.Y })
	step := func(name string, y, want float32, kept bool) {
		t.Helper()
		var reused int
		var errs []string
		check := func(when string) {
			if n, st := h.w.presented.byID.get(id), h.w.states[id]; n.scroll.Y != want || st.scroll.Y != want {
				errs = append(errs, fmt.Sprintf("%s: %s: scroll %v, state %v, want %v", name, when, n.scroll.Y, st.scroll.Y, want))
			}
		}
		h.do(func() {
			reused = h.w.reusedElems
			tick++
			request = y
			h.w.invalidate(child)
			h.w.invalidate(poker)
			h.w.produceFrame(true)
			if h.w.reusedElems == reused {
				errs = append(errs, name+": no element reused")
			}
			// The scroll made the child stale: the next frame builds it
			// again and places the container anew. Before it, the state
			// holds what this frame placed.
			check("placed")
		})
		noErrors(t, h)
		s, r := counts()
		h.do(func() { check("settled") })
		for _, e := range errs {
			t.Error(e)
		}
		if kept && (s == 0 || r != 0) || !kept && r == 0 {
			t.Errorf("%s: %d subtrees kept and %d checked", name, s, r)
		}
	}
	// The first placement set the state the memo read: build it again.
	update(h, child, func() { tick++ })
	noErrors(t, h)
	counts()
	step("scrolled", 100, 100, false)
	step("scrolled past the end", 1000, max, false)
	step("scrolled past the end again", 1000, max, true)
}

// Window size and scale changes reach kept subtrees through their layouts
// and clips; afterwards they are kept again.
func TestPlaceSkipWindowChanges(t *testing.T) {
	const count = 4
	rows := make([]*viewFunc, count)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			// Fractional text heights round differently at each scale
			// within rows of a fixed size.
			return Div().ID(fmt.Sprint("r", i)).Width(200).Height(30).Child(Text(fmt.Sprint("row ", i)).ID("t").FontSize(13.3))
		})
	}
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().AlignItems(Start)
		for _, r := range rows {
			col.Child(Embed(r))
		}
		return col
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	steady := func(step string) {
		t.Helper()
		counts()
		update(h, rows[0], func() {})
		noErrors(t, h)
		// The other rows and row 0's reused element.
		expectPlaceCounts(t, counts, step, count, 0)
	}
	steady("initial")
	for _, size := range [][3]float32{{300, 300, 1}, {260, 300, 1}, {260, 300, 1.5}, {260, 300, 1}} {
		h.Resize(size[0], size[1], size[2])
		noErrors(t, h)
		steady(fmt.Sprint("after resizing to ", size))
	}
}

// A kept subtree moved by a fraction of a pixel can keep its rounded bounds
// while a node within rounds to another size: the subtree's layouts changed,
// so place checks it and copies it.
func TestPlaceSkipSubpixelShift(t *testing.T) {
	gap := float32(10.3)
	row := newView(func(cx *Cx) Element {
		return Div().ID("row").Column().Height(20).Child(Div().ID("bar").Height(5.15))
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(Div().Width(10).Height(gap), Embed(row))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	before := presentedNode(h, "root/row")
	// The row's edges stay at y=10 and 30 (10.3/10.4 and 30.3/30.4); the
	// bar's bottom edge moves from 15.45 to 15.55, from y=15 to 16.
	update(h, root, func() { gap = 10.4 })
	noErrors(t, h)
	expectPlaceCounts(t, counts, "shifted", 0, 1)
	r, bar := presentedNode(h, "root/row"), presentedNode(h, "root/row/bar")
	if r == nil || bar == nil {
		t.Fatal("missing the row")
	}
	if r == before || r.bounds != before.bounds || bar.bounds.Height != 6 {
		t.Errorf("row copied=%v at %v, was %v; bar %v", r != before, r.bounds, before.bounds, bar.bounds)
	}
	update(h, root, func() {})
	noErrors(t, h)
	expectPlaceCounts(t, counts, "steady", 1, 0)
}

// Passes that are built again: a list's viewport change lays the frame out
// again, and a stale kept subtree restarts the pass. Kept subtrees are
// checked against the presented frame's layouts, whatever the passes did.
func TestPlaceSkipRepeatedPasses(t *testing.T) {
	height := float32(60)
	kept := newView(func(cx *Cx) Element { return Div().ID("card").Child(Text("kept").ID("label")) })
	rows := make([]string, 40)
	for i := range rows {
		rows[i] = fmt.Sprint("row", i)
	}
	label, poke := "old", false
	grand := newView(func(cx *Cx) Element { return Text(label).ID("grand") })
	stale := newView(func(cx *Cx) Element { return Div().ID("stale").Child(Embed(grand)) })
	sibling := newView(func(cx *Cx) Element {
		if poke {
			poke = false
			label = "new"
			cx.w.invalidate(grand)
		}
		return Text("sibling")
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(kept), Embed(stale), Embed(sibling),
			Div().Height(height).Child(List("list", Slice(rows, func(s string) string { return s }),
				func(cx *Cx, item string, _ int) Element { return Text(item).ID("t") }).RowHeight(20).Grow(1)))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	for _, hgt := range []float32{140, 40, 200} {
		update(h, root, func() { height = hgt })
		noErrors(t, h)
		if s, r := counts(); s == 0 {
			t.Errorf("height %v: %d subtrees kept, %d checked", hgt, s, r)
		}
		if presentedNode(h, fmt.Sprint("root/list/row", int(hgt/20)-1, "/t")) == nil {
			t.Errorf("height %v: missing the last row", hgt)
		}
	}
	h.do(func() { poke = true; height++; h.w.invalidate(root); h.w.invalidate(sibling) })
	noErrors(t, h)
	counts()
	if n := presentedNode(h, "root/stale/grand"); n == nil || n.text != "new" {
		t.Error("the restarted pass kept the stale subtree")
	}
}

// Views and elements within anchored layers are built anew (their builds
// are not reused), so no shared subtree is placed in the layer tree; the
// main tree's are kept.
func TestPlaceSkipLayers(t *testing.T) {
	label := "a"
	inner := newView(func(cx *Cx) Element { return Div().ID("inner").Child(Text("in the layer")) })
	layer := newView(func(cx *Cx) Element {
		return Div().ID("anchor").Width(80).Height(20).Child(Anchored(Div().ID("layer").Child(Text(label), Embed(inner))))
	})
	kept := newView(func(cx *Cx) Element { return Text("kept").ID("kept") })
	root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(kept), Embed(layer)) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	counts := placeCounts(h)
	before := presentedNode(h, "root/anchor/layer/inner")
	update(h, layer, func() { label = "b" })
	noErrors(t, h)
	expectPlaceCounts(t, counts, "layer content changes", 1, 0)
	if n := presentedNode(h, "root/anchor/layer/inner"); n == nil || n == before {
		t.Errorf("layer subtree shared=%v", n == before)
	}
}
