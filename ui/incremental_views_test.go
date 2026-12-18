package ui

import (
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/text"
)

// A disabled style runs on every build of its view, independently of hover
// or focus. Verification replays it, so this counts only real subtree builds.
func incrementalViewProbe(builds *int) Element {
	return Div().ID("probe").Disabled(true).Width(1).Height(1).
		DisabledStyle(func(s *Style) { *builds++ })
}

func TestIncrementalViewsRebuildOnlyStateDependents(t *testing.T) {
	var builds [3]int
	views := make([]View, len(builds))
	for i := range views {
		views[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("row", i)).Column().Child(
				Button("button", fmt.Sprint("Row ", i)).Width(85).Transition(0).
					OnClick(func(cx *Cx) {}).FocusStyle(func(s *Style) { s.Border(2, RGB(0x336699)) }),
				incrementalViewProbe(&builds[i]))
		})
	}
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Gap(10).AlignItems(Start).Child(Embed(views[0]), Embed(views[1]), Embed(views[2]))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	renders := h.Renders()
	check := func(want [3]int, action func()) {
		t.Helper()
		before := builds
		action()
		// This tests build dependency reuse, independently of whether the
		// input first took the newer color-only repaint path.
		h.do(func() { h.w.markDirty() })
		noErrors(t, h)
		for i := range builds {
			if got := builds[i] - before[i]; got != want[i] {
				t.Errorf("view %d built %d times, want %d", i, got, want[i])
			}
		}
		if got := h.Renders(); got != renders {
			t.Fatalf("element-state change rendered a view: %d -> %d", renders, got)
		}
	}
	check([3]int{}, func() { h.do(func() { h.w.markDirty() }) })
	check([3]int{1, 0, 0}, func() {
		if err := h.Hover("root/row0/button"); err != nil {
			t.Fatal(err)
		}
	})
	check([3]int{1, 1, 0}, func() {
		if err := h.Hover("root/row1/button"); err != nil {
			t.Fatal(err)
		}
	})
	check([3]int{0, 1, 0}, func() { h.Focus("root/row1/button") })
	p, err := h.center("root/row1/button")
	if err != nil {
		t.Fatal(err)
	}
	check([3]int{0, 1, 0}, func() { h.do(func() { h.w.pointer(pe(pDown, p)) }) })
	check([3]int{0, 1, 0}, func() { h.HoverAt(390, 190) })
	check([3]int{0, 1, 0}, func() { h.do(func() { h.w.pointer(pe(pUp, Point{390, 190})) }) })
	h.do(func() {
		if h.w.reusedViews == 0 || h.w.rebuiltViews == 0 {
			t.Errorf("did not exercise reuse and rebuild: %d / %d", h.w.reusedViews, h.w.rebuiltViews)
		}
	})
}

// A plain scroller's offset is placed, not built (D3500): scrolling reuses
// the builds and re-places the subtree, so layout, semantics and hit testing
// follow the presented offset. Lists still build from it.
func TestIncrementalViewsScrollDependencies(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var builds [2]int
		var clicked string
		scroll := newView(func(cx *Cx) Element {
			d := Div().ID("scroll").Column().Width(180).Height(100).OverflowYScroll()
			for i := range 3 {
				id := fmt.Sprint("row", i)
				d.Child(Div().ID(id).Height(70).Shrink(0).OnClick(func(*Cx) { clicked = id }).Child(Text(id)))
			}
			return d.Child(incrementalViewProbe(&builds[0]))
		})
		sibling := newView(func(cx *Cx) Element {
			return Div().ID("sibling").Child(Text("stable"), incrementalViewProbe(&builds[1]))
		})
		root := newView(func(cx *Cx) Element { return Div().ID("root").Row().Child(Embed(scroll), Embed(sibling)) })
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		var rebuilt int
		var row Rect
		h.do(func() {
			rebuilt = h.w.rebuiltViews
			row = h.w.presented.windowBounds(h.w.presented.byID.get("root/scroll/row1"))
		})
		before, renders := builds, h.Renders()
		if err := h.Scroll("root/scroll", 35); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if builds != before || h.Renders() != renders {
			t.Fatalf("scroll rebuilt views or rendered: builds %v -> %v, renders %d -> %d", before, builds, renders, h.Renders())
		}
		h.do(func() {
			if h.w.rebuiltViews != rebuilt {
				t.Errorf("scroll rebuilt %d views", h.w.rebuiltViews-rebuilt)
			}
			f := h.w.presented
			if f.byID.get("root/scroll").scroll.Y != 35 {
				t.Error("reused scroll geometry was stale")
			}
			if got := f.windowBounds(f.byID.get("root/scroll/row1")); got.Y != row.Y-35 {
				t.Errorf("reused row placed at %v, want y %v", got, row.Y-35)
			}
		})
		if sem := h.Find("root/scroll/row1"); sem == nil || sem.Bounds[1] != row.Y-35 {
			t.Errorf("row semantics after the scroll: %+v, want y %v", sem, row.Y-35)
		}
		// Before the scroll this point was in row0.
		h.ClickAt(10, row.Y-20)
		if clicked != "row1" {
			t.Errorf("click after the scroll hit %q, want row1", clicked)
		}
		noErrors(t, h)
	})
}

func TestIncrementalViewsScrollRebuildsList(t *testing.T) {
	// A List's view build is never reused (noViewReuse), so a build count
	// cannot show that it consumes the offset; the rows it built can.
	t.Run("list", func(t *testing.T) {
		rows := make([]int, 50)
		for i := range rows {
			rows[i] = i
		}
		root := newView(func(cx *Cx) Element {
			return Div().Column().Child(List("scroll", Slice(rows, func(i int) string { return fmt.Sprint(i) }),
				func(_ *Cx, item, _ int) Element { return Text(fmt.Sprint(item)) }).RowHeight(20).Height(100))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
		defer h.Close()
		h.do(func() { h.w.markDirty() })
		noErrors(t, h)
		first := h.Find("scroll/0")
		if first == nil || h.Find("scroll/20") != nil {
			t.Fatalf("rows before the scroll: 0 %+v, 20 %+v", first, h.Find("scroll/20"))
		}
		if err := h.Scroll("scroll", 400); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if row := h.Find("scroll/20"); row == nil || row.Bounds[1] != first.Bounds[1] {
			t.Errorf("row 20 after the scroll: %+v, want y %v", row, first.Bounds[1])
		}
		if h.Find("scroll/0") != nil {
			t.Error("rows built for the old offset remain")
		}
	})
}

// A plain scroller's viewport and range are placed, not built (D3660): the
// writes of its first placement, of a content change and of a viewport change
// leave the build of the view containing the scroller valid, and the scroll
// after each keeps the scroller's children as a group. A sibling view changes
// the viewport: a window resize changes layoutVersion, which builds every view
// again regardless of what they read.
func TestIncrementalViewsScrollerGeometryKeepsBuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var builds [3]int // scroll, content, header
		rows, headerHeight := 10, float32(20)
		content := newView(func(*Cx) Element {
			d := Div().ID("content").Column()
			for i := range rows {
				d.Child(Div().ID(fmt.Sprint("row", i)).Height(30).Shrink(0).Child(Text(fmt.Sprint("row ", i))))
			}
			return d.Child(incrementalViewProbe(&builds[1]))
		})
		scroll := newView(func(*Cx) Element {
			return Div().ID("scroll").Column().Width(180).Grow(1).OverflowYScroll().
				Child(Embed(content), incrementalViewProbe(&builds[0]))
		})
		header := newView(func(*Cx) Element {
			return Div().ID("header").Height(headerHeight).Shrink(0).Child(incrementalViewProbe(&builds[2]))
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(Embed(header), Embed(scroll))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		const id = "root/scroll"
		var viewport Size
		var maxY float32
		geometry := func() (Size, float32) {
			var vp Size
			var y float32
			h.do(func() { st := h.w.states[id]; vp, y = st.viewport, st.lastMaxY })
			return vp, y
		}
		// kept runs a step that changes the scroller's geometry as moved
		// says, and checks that each view was built again built[i] times and
		// that the scroll view's build survived the geometry writes.
		kept := func(step string, fn func(), built [3]int, moved func(Size, float32) bool) {
			t.Helper()
			var rebuilt int
			h.do(func() { rebuilt = h.w.rebuiltViews })
			before := builds
			fn()
			noErrors(t, h)
			vp, y := geometry()
			if !moved(vp, y) {
				t.Errorf("%s: viewport %v, range end %v after %v, %v", step, vp, y, viewport, maxY)
			}
			viewport, maxY = vp, y
			want := before
			for i := range want {
				want[i] += built[i]
			}
			if builds != want {
				t.Errorf("%s: view builds %v -> %v, want %v", step, before, builds, want)
			}
			h.do(func() {
				if c := h.w.views[scroll].build; c == nil || c.stale {
					t.Errorf("%s: the geometry write invalidated the scroll view's build", step)
				}
				n := built[0] + built[1] + built[2]
				if got := h.w.rebuiltViews - rebuilt; got != n {
					t.Errorf("%s: rebuilt %d views, want %d", step, got, n)
				}
			})
		}
		// scrollKeepsGroup scrolls and checks that no view was built again
		// and the scroller's children were kept as a group.
		scrollKeepsGroup := func(step string, dy float32) {
			t.Helper()
			var kids []*node
			var offset Point
			var groups, rebuilt int
			h.do(func() {
				n := h.w.presented.byID.get(id)
				kids, offset, groups, rebuilt = n.children, n.scroll, h.w.keptGroups, h.w.rebuiltViews
			})
			before := builds
			if err := h.Scroll(id, dy); err != nil {
				t.Fatal(err)
			}
			noErrors(t, h)
			if builds != before {
				t.Errorf("%s: the scroll built views again: %v -> %v", step, before, builds)
			}
			h.do(func() {
				n := h.w.presented.byID.get(id)
				switch {
				case n.scroll == offset:
					t.Errorf("%s: the scroll did not move the container from %v", step, offset)
				case h.w.rebuiltViews != rebuilt:
					t.Errorf("%s: the scroll rebuilt %d views", step, h.w.rebuiltViews-rebuilt)
				case !sameSlice(n.children, kids) || h.w.keptGroups == groups:
					t.Errorf("%s: the scroll did not keep the children as a group", step)
				}
			})
		}
		viewport, maxY = geometry()
		if viewport.Height != 180 || maxY < 120 {
			t.Fatalf("first placement wrote viewport %v, range end %v", viewport, maxY)
		}
		if builds != [3]int{1, 1, 1} {
			t.Fatalf("first frame builds %v", builds)
		}
		unchanged := func(vp Size, y float32) bool { return vp == viewport && y == maxY }
		kept("second frame", func() { h.do(func() { h.w.markDirty() }) }, [3]int{}, unchanged)
		scrollKeepsGroup("first scroll", 40)

		kept("rows", func() { update(h, content, func() { rows = 14 }) }, [3]int{0, 1, 0},
			func(vp Size, y float32) bool { return vp == viewport && y == maxY+120 })
		scrollKeepsGroup("scroll after rows", 40)

		kept("viewport", func() { update(h, header, func() { headerHeight = 80 }) }, [3]int{0, 0, 1},
			func(vp Size, y float32) bool { return vp.Height == viewport.Height-60 && y == maxY+60 })
		scrollKeepsGroup("scroll after viewport", -40)
	})
}

// The control for TestIncrementalViewsScrollerGeometryKeepsBuild: List rows
// are built for the viewport, so a viewport change builds the List's view
// again with the rows for it (ADR-096 stage 3 is to place them instead).
func TestIncrementalViewsListViewportRebuilds(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var builds int
		headerHeight := float32(180)
		items := make([]int, 100)
		for i := range items {
			items[i] = i
		}
		list := newView(func(*Cx) Element {
			return Div().ID("host").Column().Grow(1).Child(
				List("list", Slice(items, func(i int) string { return fmt.Sprint(i) }),
					func(_ *Cx, item, _ int) Element { return Text(fmt.Sprint(item)) }).RowHeight(20).Grow(1),
				incrementalViewProbe(&builds))
		})
		header := newView(func(*Cx) Element { return Div().ID("header").Height(headerHeight).Shrink(0) })
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(Embed(header), Embed(list))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		const row = "root/host/list/9"
		if h.Find(row) != nil {
			t.Fatalf("row 9 built for a 20-pixel list")
		}
		before := builds
		update(h, header, func() { headerHeight = 0 })
		noErrors(t, h)
		if builds == before {
			t.Error("a viewport change kept the List's view build")
		}
		if h.Find(row) == nil {
			t.Error("List rows were not built for the new viewport")
		}
	})
}

// StickToBottom follows the content in placement (ADR-096 §4.3): scrolling
// reuses the build, and growth follows only while at the bottom.
func TestIncrementalViewsStickToBottomFollowsInPlace(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var builds int
		rows := 10
		// No OnScroll: a handler would make the view rebuild on scrolls.
		root := newView(func(cx *Cx) Element {
			d := Div().ID("scroll").Column().Height(100).OverflowYScroll().StickToBottom()
			for i := range rows {
				d.Child(Text(fmt.Sprint(i)).Height(20).Shrink(0))
			}
			return Div().Column().Child(d, incrementalViewProbe(&builds), Button("add", "Add").OnClick(func(*Cx) { rows++ }))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: verify})
		defer h.Close()
		h.do(func() { h.w.markDirty() })
		noErrors(t, h)
		var info ScrollInfo
		read := func() {
			h.do(func() { info = h.w.presented.byID.get("scroll").scrollInfo(h.w.presented.scale) })
		}
		if read(); info.Y != 100 || info.MaxY != 100 {
			t.Fatalf("starts at %+v, want the bottom", info)
		}
		before := builds
		if err := h.Scroll("scroll", -35); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if builds != before {
			t.Errorf("scroll rebuilt the view %d times", builds-before)
		}
		if err := h.Click("add"); err != nil {
			t.Fatal(err)
		}
		if read(); info.Y != 65 || info.MaxY != 120 {
			t.Errorf("scrolled up then grew: %+v, want detached at 65", info)
		}
		if err := h.Scroll("scroll", 1000); err != nil {
			t.Fatal(err)
		}
		if err := h.Click("add"); err != nil {
			t.Fatal(err)
		}
		if read(); info.Y != 140 || info.MaxY != 140 {
			t.Errorf("back at the bottom then grew: %+v, want stuck at 140", info)
		}
		noErrors(t, h)
	})
}

func TestIncrementalViewsKeepComponentAndKeyedState(t *testing.T) {
	type state struct{ value int }
	var saved *state
	builds, renders, tick, show := 0, 0, 0, true
	child := newView(func(cx *Cx) Element {
		renders++
		saved = KeyedState[state](cx, "state")
		return Div().ID("child").Child(&card{id: "component", builds: &builds})
	})
	sibling := newView(func(cx *Cx) Element { return Text(fmt.Sprint(tick)).ID("sibling") })
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Embed(sibling))
		if show {
			d.Child(Embed(child))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	first := saved
	h.do(func() { saved.value = 42; h.w.markDirty() })
	for range 3 {
		update(h, sibling, func() { tick++ })
	}
	if builds != 1 || renders != 1 || saved != first || saved.value != 42 {
		t.Fatalf("reuse lost component or keyed state: builds=%d renders=%d value=%+v", builds, renders, saved)
	}
	// A rebuild from cached elements must still find the component Build cache.
	if err := h.Hover("root/child/component/ok"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	if builds != 1 || renders != 1 {
		t.Fatalf("hover reran component Build or Render: %d / %d", builds, renders)
	}
	update(h, child, func() {})
	noErrors(t, h)
	if builds != 2 || renders != 2 || saved != first || saved.value != 42 {
		t.Fatal("explicit rendering did not preserve the requested keyed state")
	}
	update(h, root, func() { show = false })
	update(h, root, func() { show = true })
	noErrors(t, h)
	if saved == first || saved.value != 0 {
		t.Fatal("state survived removal of its owning view")
	}
}

func TestIncrementalViewsRespectInheritedInputs(t *testing.T) {
	scope, fontSize := "first", float32(14)
	disabled, private, hidden := false, false, false
	childRenders := 0
	child := newView(func(cx *Cx) Element {
		childRenders++
		return Div().ID("child").Column().Child(Text("secret").ID("text"), Button("button", "Button").Transition(0))
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID(scope).Column().FontSize(fontSize).Disabled(disabled).Hidden(hidden)
		if private {
			d.Private()
		}
		return d.Child(Embed(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, mutate := range []func(){
		func() { fontSize = 25 },
		func() { disabled = true },
		func() { private = true },
		func() { hidden = true },
		func() { hidden, disabled = false, false },
		func() { scope = "second" },
	} {
		update(h, root, mutate)
		noErrors(t, h)
		h.do(func() {
			n := h.w.presented.byID.get(scope + "/child/text")
			if n == nil || n.ts.size != fontSize || n.disabled != disabled || n.private != private || n.hidden != hidden {
				t.Errorf("stale inherited input for scope %q: %+v", scope, n)
			}
		})
	}
	if childRenders != 1 {
		t.Fatalf("inherited build inputs rendered the child %d times, want 1", childRenders)
	}
}

func TestIncrementalViewsRespectRootContext(t *testing.T) {
	wrapped := true
	child := newView(func(cx *Cx) Element { return Div().ID("child").Column().Child(Text("child")) })
	root := newView(func(cx *Cx) Element {
		if wrapped {
			return Div().Column().Child(Embed(child))
		}
		return Embed(child)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := h.Find("child").Bounds[3]
	update(h, root, func() { wrapped = false })
	noErrors(t, h)
	if got := h.Find("child").Bounds[3]; got <= before {
		t.Fatalf("moving under the window retained the nested view's natural height: %v <= %v", got, before)
	}
}

func TestIncrementalViewsRespectParentDirection(t *testing.T) {
	column := false
	child := newView(func(cx *Cx) Element { return Divider().ID("divider") })
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Width(200).Height(100)
		if column {
			d.Column()
		}
		return d.Child(Text("before"), Embed(child), Text("after"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() { column = true })
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/divider")
		if n.bounds.Height != 1 || n.bounds.Width <= 1 {
			t.Errorf("divider kept the row parent's vertical orientation: %v", n.bounds)
		}
	})
}

func TestIncrementalViewsRejectDuplicateReusedIDs(t *testing.T) {
	// The new element is built before or after the shared subtree registers
	// its IDs; either way the failed frame gives the shared root back.
	for _, before := range []bool{false, true} {
		t.Run(fmt.Sprint("before=", before), func(t *testing.T) {
			duplicate := false
			child := newView(func(cx *Cx) Element { return Div().Child(Button("same", "Cached").Transition(0)) })
			root := newView(func(cx *Cx) Element {
				d := Div().ID("root").Column()
				if duplicate && before {
					d.Child(Button("same", "New"))
				}
				d.Child(Embed(child))
				if duplicate && !before {
					d.Child(Button("same", "New"))
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() { h.w.markDirty() })
			var old *frame
			h.do(func() { old = h.w.presented })
			update(h, root, func() { duplicate = true })
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate") {
				t.Fatalf("reused ID was not checked: %v", errs)
			}
			h.do(func() {
				if h.w.presented != old {
					t.Error("duplicate-ID failure replaced the presented frame")
				}
				if n := old.byID.get("root/same"); old.parent(old.parent(n)) != old.byID.get("root") {
					t.Error("failed frame kept the shared root attached to its discarded parent")
				}
			})
		})
	}
}

// A shared subtree that moves is copied for the new frame; the presented
// nodes keep their geometry and parent, and the copies keep paragraphs whose
// width did not change.
func TestIncrementalViewsCopySharedSubtreesThatMove(t *testing.T) {
	space, width := float32(0), float32(120)
	child := newView(func(cx *Cx) Element {
		return Div().ID("card").Column().Child(Text("a paragraph that wraps over several lines").ID("text"))
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			Div().Height(space), Div().ID("box").Width(width).Child(Embed(child)))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	type snap struct {
		n     *node
		up    *nodeSlot
		frame nodeFrame
	}
	take := func() snap {
		var s snap
		h.do(func() {
			s.n = h.w.presented.byID.get("root/box/card/text")
			s.up, s.frame = s.n.up, s.n.nodeFrame
			if s.frame.para == nil {
				t.Fatal("text has no cached paragraph")
			}
		})
		return s
	}
	unchanged := func(s snap) {
		t.Helper()
		if s.n.up != s.up || !reflect.DeepEqual(s.n.nodeFrame, s.frame) {
			t.Error("a later frame changed a presented node")
		}
	}
	update(h, root, func() { space = 30 })
	first := take()
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	if again := take(); again.n != first.n {
		t.Error("an unmoved reused view was not shared")
	}
	update(h, root, func() { space = 50 })
	noErrors(t, h)
	moved := take()
	unchanged(first)
	if moved.n == first.n || moved.frame.bounds.Y != first.frame.bounds.Y+20 || moved.frame.para != first.frame.para {
		t.Errorf("moved text was not copied with its paragraph: %v -> %v", first.frame.bounds, moved.frame.bounds)
	}
	update(h, root, func() { width = 380 })
	noErrors(t, h)
	wider := take()
	unchanged(moved)
	if wider.n == moved.n || wider.frame.para == moved.frame.para || len(wider.frame.para.Lines) >= len(moved.frame.para.Lines) {
		t.Error("resized text kept the narrower paragraph")
	}
}

// Scroll containers inside a shared view keep their geometry and state effects.
func TestIncrementalViewsShareScrollContainers(t *testing.T) {
	label, height := "a", float32(120)
	child := newView(func(cx *Cx) Element {
		list := Div().ID("scroll").Column().Height(80).OverflowYScroll().OnScroll(func(*Cx, ScrollInfo) {})
		for i := range 20 {
			list.Child(Text(fmt.Sprint("line ", i)).Height(height / 6))
		}
		return list
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Text(label).ID("label"), Embed(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if err := h.Scroll("root/scroll", 60); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	var before *node
	h.do(func() { before = h.w.presented.byID.get("root/scroll") })
	update(h, root, func() { label = "b" })
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/scroll")
		if n != before || n.scroll.Y != 60 || !slices.Contains(f.scrollers, n) {
			t.Errorf("shared scroll container lost its scroll state: shared=%v scroll=%v", n == before, n.scroll)
		}
		if st := h.w.states["root/scroll"]; st.scroll.Y != 60 || st.viewport.Height != 80 {
			t.Errorf("scroll state = %v viewport %v", st.scroll, st.viewport)
		}
	})
	h.Resize(260, 300, 1)
	noErrors(t, h)
	if err := h.Scroll("root/scroll", 20); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		if n := h.w.presented.byID.get("root/scroll"); n.scroll.Y != 80 {
			t.Errorf("scroll after a resize = %v", n.scroll)
		}
	})
}

func TestIncrementalViewsPreserveNodeFrameData(t *testing.T) {
	space := float32(0)
	child := newView(func(cx *Cx) Element {
		return Div().ID("card").Column().Width(140).Child(
			Rich(Span("a long wrapping linked label").Link(func(cx *Cx) {})).ID("rich"),
			Text("plain paragraph").ID("text"))
	})
	motion := newView(func(cx *Cx) Element {
		return Div().ID("motion").AnimateLayout().Transition(200 * time.Millisecond).Child(Text("moving sibling"))
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Div().Height(space), Embed(child), Embed(motion))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() { h.w.markDirty() })
	update(h, root, func() { space = 50 })
	h.Advance(40 * time.Millisecond)
	noErrors(t, h)
	type snapshot struct {
		up       *nodeSlot
		children []*node
		sub      [2]subtreeFlags
		frame    nodeFrame
	}
	copyNode := func(n *node) snapshot {
		f := n.nodeFrame
		f.hits = slices.Clone(f.hits)
		return snapshot{n.up, slices.Clone(n.children), [2]subtreeFlags{n.sub, n.below}, f}
	}
	before := map[*node]snapshot{}
	var old *frame
	var oldMotion map[*node]motionFx
	h.do(func() {
		old = h.w.presented
		for _, n := range frameNodes(old) {
			before[n] = copyNode(n)
		}
		oldMotion = maps.Clone(old.motion)
		if _, ok := old.motion[old.byID.get("root/motion")]; !ok || len(old.byID.get("root/card/rich/link0").hits) == 0 || old.byID.get("root/card/text").para == nil {
			t.Error("snapshot did not cover effects, link hits and paragraphs")
		}
	})
	h.Advance(40 * time.Millisecond)
	h.Resize(450, 320, 1.5)
	noErrors(t, h)
	h.do(func() {
		for n, want := range before {
			got := copyNode(n)
			if got.up != want.up || !sameSnapshotSlice(got.children, want.children) ||
				got.sub != want.sub || !reflect.DeepEqual(got.frame, want.frame) {
				t.Errorf("old node %q changed its frame data or tree links", n.id)
			}
		}
		if !maps.Equal(old.motion, oldMotion) {
			t.Error("a later frame changed the old frame's motion table")
		}
		if h.w.presented.byID.get("root/card/text") == old.byID.get("root/card/text") {
			t.Error("successive frames shared a mutable text node")
		}
	})
}

// Every view build allocates its own node pages (D105). A view kept across
// frames must not pin the page of other nodes built in the same frame: with
// one page per pass, rebuilding each row once retained a full page per row.
func TestIncrementalViewsDoNotPinRebuiltPages(t *testing.T) {
	tick := 0
	rows := make([]*viewFunc, 200)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("r", i)).Row().Child(Text(fmt.Sprint("row ", i, " ", tick)))
		})
	}
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for _, r := range rows {
			col.Child(Embed(r))
		}
		return col
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)
	rebuild := func(v *viewFunc) {
		h.do(func() {
			tick++
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
	live := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	for range 20 {
		rebuild(rows[0])
	}
	before := live()
	for _, r := range rows {
		rebuild(r)
	}
	if after := live(); after > before+8<<20 {
		t.Errorf("rebuilding each row once grew the live heap from %d to %d bytes", before, after)
	}
	noErrors(t, h)
}

func TestIncrementalViewsShareOnlyImmutableBuildData(t *testing.T) {
	label, role := "before", RoleNone
	child := newView(func(cx *Cx) Element { return Text(label).ID("text") })
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Role(role).Child(Embed(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var first, reused *node
	var firstBuild nodeBuild
	var firstFrame nodeFrame
	h.do(func() {
		first = h.w.presented.byID.get("root/text")
		firstBuild, firstFrame = *first.nodeBuild, first.nodeFrame
		h.w.markDirty()
	})
	noErrors(t, h)
	h.do(func() {
		reused = h.w.presented.byID.get("root/text")
		// The reused view's subtree is shared (D106): only its root's parent
		// moves to the new frame.
		if reused != first || !reflect.DeepEqual(reused.nodeFrame, firstFrame) {
			t.Error("reuse did not share the presented subtree")
		}
		if p := h.w.presented.parent(reused); p != h.w.presented.byID.get("root") || p.children[0] != reused {
			t.Error("shared root was not attached to the new frame")
		}
	})
	// Controls mark descendant text after building their children. That marker
	// belongs to the frame wrapper, including when an embedded view is reused.
	update(h, root, func() { role = RoleButton })
	noErrors(t, h)
	var labelled *node
	h.do(func() {
		labelled = h.w.presented.byID.get("root/text")
		if !labelled.labelText || first.labelText || reused.labelText {
			t.Error("markLabelText changed a previously presented frame")
		}
	})
	update(h, child, func() { label = "after" })
	noErrors(t, h)
	h.do(func() {
		current := h.w.presented.byID.get("root/text")
		if current.text != "after" || current.nodeBuild == first.nodeBuild || labelled.text != "before" {
			t.Error("rebuilding a view overwrote shared construction data")
		}
		if !reflect.DeepEqual(*first.nodeBuild, firstBuild) { //nolint:govet // deepequalerrors: nodeBuild reaches *layout.Tree.err through layout fields
			t.Error("later builds changed the first frame's construction data")
		}
		if !reflect.DeepEqual(first.nodeFrame, firstFrame) {
			t.Error("later builds changed the first frame's drawing data")
		}
	})
}

func TestIncrementalIndicatorRepaintPreservesTextCaches(t *testing.T) {
	field, area, editor := "field value", "area value", "editor value"
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Text("plain text").ID("text"), TextField("field", field).OnChange(func(_ *Cx, s string) { field = s }),
			TextArea("area", area).OnChange(func(_ *Cx, s string) { area = s }).Rows(2), Editor("editor", editor).OnChange(func(_ *Cx, s string) { editor = s }), Spinner())
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 400, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, id := range []string{"root/field", "root/area", "root/editor"} {
		h.Focus(id)
		h.Advance(300 * time.Millisecond)
		noErrors(t, h)
		var old *frame
		var layouts int
		before := map[*node]nodeFrame{}
		beforeArea := map[string]*text.Blocks{}
		beforeAreaRev := map[string]uint64{}
		h.do(func() {
			old, layouts = h.w.presented, h.w.layouts
			for _, key := range []string{"root/text", "root/field", "root/area", "root/editor"} {
				n := old.byID.get(key)
				if key == "root/area" || key == "root/editor" {
					st := h.w.states[key]
					if n.para != nil {
						t.Errorf("%s unexpectedly set n.para", key)
					}
					if st == nil || st.area == nil || st.area.blocks == nil {
						t.Errorf("%s has no cached Blocks layout", key)
					} else {
						beforeArea[key] = st.area.blocks
						beforeAreaRev[key] = st.area.rev
					}
				} else if n.para == nil {
					t.Errorf("%s has no cached paragraph", key)
				}
				before[n] = n.nodeFrame
			}
			if old.byID.get(id).caret.Empty() {
				t.Errorf("%s has no painted caret", id)
			}
			// Other windows can evict this window's paragraphs from the shared
			// font cache. Use one shaped string at many widths to reproduce it.
			for range 4 {
				h.w.app.fonts.NextFrame()
			}
			for width := range 4100 {
				h.w.app.fonts.Layout("cache pressure", text.Style{Size: 14}, text.LayoutOptions{MaxWidth: float32(width + 1), Wrap: true})
			}
		})
		h.Advance(100 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			current := h.w.presented
			if current == old || !current.repainted || current.root != old.root || h.w.layouts != layouts {
				t.Error("indicator did not use the shared-node repaint path")
			}
			for n, want := range before {
				if n.para != want.para || n.caret != want.caret || !reflect.DeepEqual(n.nodeFrame, want) {
					t.Errorf("indicator repaint changed %s's previously presented text caches", n.id)
				}
			}
			for key, wantBlocks := range beforeArea {
				st := h.w.states[key]
				if st == nil || st.area == nil || st.area.blocks != wantBlocks || st.area.rev != beforeAreaRev[key] {
					t.Errorf("indicator repaint altered %s's multi-line Blocks cache", key)
				}
			}
			b := &builder{w: h.w, fonts: h.w.app.fonts, scale: h.w.scale}
			n := old.byID.get("root/text")
			if b.paragraph(n) == before[n].para {
				t.Error("font cache pressure did not force a fresh paragraph")
			}
		})
	}
}

func TestIncrementalViewsCollectRefsAndLayers(t *testing.T) {
	var ref Ref
	button := newView(func(cx *Cx) Element { return Button("button", "Button").Ref(&ref).Transition(0) })
	layer := newView(func(cx *Cx) Element {
		return Div().ID("anchor").Width(80).Height(20).Child(Anchored(Div().ID("layer").Child(Text("layer"))))
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(button), Embed(layer)) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for range 3 {
		h.do(func() { h.w.markDirty() })
		noErrors(t, h)
		h.do(func() {
			if h.w.presented.refs[&ref] != h.w.presented.byID.get("root/button") || h.w.presented.byID.get("root/anchor/layer") == nil {
				t.Error("reused frame lost its Ref or layer index")
			}
		})
	}
	h.do(func() { ref.Focus(&Cx{w: h.w, view: root}) })
	noErrors(t, h)
	if got := h.Focused(); got != "root/button" || ref.ID() != got {
		t.Fatalf("Ref request targeted %q (Ref %q)", got, ref.ID())
	}
}

func TestIncrementalAnonymousChildWarning(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprint(verify), func(t *testing.T) {
			anonymous, identified := 2, 2
			v := newView(func(cx *Cx) Element {
				dynamic, stable := Div().ID("dynamic"), Div().ID("stable")
				for i := range anonymous {
					dynamic.Child(Text(fmt.Sprint(i)))
				}
				for i := range identified {
					stable.Child(Text(fmt.Sprint(i)).ID(fmt.Sprint("item", i)))
				}
				return Div().ID("root").Column().Child(dynamic, stable)
			})
			h := NewHeadless(v, HeadlessOptions{verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			var messages []string
			h.do(func() {
				if verify {
					if h.w.anonymousWarnings == nil {
						t.Error("verification did not initialize anonymous-child diagnostics")
						return
					}
					h.w.anonymousWarnings.emit = func(s string) { messages = append(messages, s) }
				}
			})
			update(h, v, func() { anonymous = 3 })
			update(h, v, func() { anonymous = 1 })
			update(h, v, func() { identified = 4 })
			noErrors(t, h)
			if verify {
				if len(messages) != 1 || !strings.Contains(messages[0], "root/dynamic") ||
					!strings.Contains(messages[0], "docs/GUIDE.md#dynamic-child-ids") {
					t.Fatalf("expected one actionable warning per parent, got %v", messages)
				}
			} else {
				h.do(func() {
					if h.w.anonymousWarnings != nil {
						t.Error("production path allocated anonymous-child diagnostic state")
					}
				})
			}
		})
	}
}
