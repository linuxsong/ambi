package ui

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// scrollRows returns a plain scroll container with n rows of height h,
// each reporting its ID to clicked.
func scrollRows(id string, n int, h float32, clicked *string) *DivElement {
	d := Div().ID(id).Column().Width(180).Height(100).OverflowYScroll()
	for i := range n {
		row := fmt.Sprint("row", i)
		d.Child(Div().ID(row).Height(h).Shrink(0).OnClick(func(*Cx) { *clicked = row }).Child(Text(row)))
	}
	return d
}

// wheelCenter sends a precise wheel event at the center of the element.
func wheelCenter(h *Headless, id string, dx, dy float32) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.do(func() { h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DX: dx, DY: dy, Precise: true}) })
	return nil
}

// A plain scroll container's offset moves none of its descendants
// (ADR-096): a scroll keeps the children slice, every child node and the
// semantic children, while window bounds, semantics and hit testing follow
// the offset, and a semantic tree taken before keeps its bounds.
func TestScrollOffsetKeepsSubtree(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var clicked string
		var builds int
		root := newView(func(*Cx) Element {
			return Div().ID("root").Child(scrollRows("scroll", 50, 30, &clicked), incrementalViewProbe(&builds))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: verify})
		defer h.Close()
		h.do(func() { h.w.markDirty() })
		noErrors(t, h)
		var kids, nodes []*node
		var semKids []*agent.Node
		var row Rect
		var groups, rebuilt int
		h.do(func() {
			f := h.w.presented
			kids = f.byID.get("root/scroll").children
			nodes = slices.Clone(kids)
			semKids = f.sem.Find("root/scroll").Children
			row = f.windowBounds(f.byID.get("root/scroll/row3"))
			groups, rebuilt = h.w.keptGroups, h.w.rebuiltViews
		})
		old := h.Tree()
		oldRow := old.Find("root/scroll/row3").Bounds
		renders, built := h.Renders(), builds
		if err := h.Scroll("root/scroll", 45); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if builds != built || h.Renders() != renders {
			t.Fatalf("scroll built views: probe builds %d -> %d, renders %d -> %d", built, builds, renders, h.Renders())
		}
		h.do(func() {
			f := h.w.presented
			s := f.byID.get("root/scroll")
			if s.scroll.Y != 45 {
				t.Fatalf("scroll offset %v, want 45", s.scroll.Y)
			}
			if h.w.rebuiltViews != rebuilt {
				t.Errorf("scroll rebuilt %d views", h.w.rebuiltViews-rebuilt)
			}
			if h.w.keptGroups == groups {
				t.Error("scroll placed the children one by one")
			}
			if !sameSlice(s.children, kids) {
				t.Fatal("scroll copied the scroller's children")
			}
			for i, c := range s.children {
				if c != nodes[i] {
					t.Fatalf("child %d is a new node %s", i, describeNode(c))
				}
			}
			sk := f.sem.Find("root/scroll").Children
			if len(sk) != len(semKids) || len(sk) == 0 || &sk[0] != &semKids[0] {
				t.Error("scroller semantic children were rebuilt")
			}
			if got := f.windowBounds(f.byID.get("root/scroll/row3")); got != row.translate(Point{0, -45}) {
				t.Errorf("row3 window bounds %v, want %v", got, row.translate(Point{0, -45}))
			}
		})
		if sem := h.Find("root/scroll/row3"); sem == nil || sem.Bounds[1] != row.Y-45 {
			t.Errorf("row3 semantics after the scroll: %+v, want y %v", sem, row.Y-45)
		}
		if got := old.Find("root/scroll/row3").Bounds; got != oldRow {
			t.Errorf("earlier semantic tree changed: row3 %v, was %v", got, oldRow)
		}
		// row3 is at 90..120 before the scroll, 45..75 after; 90 is in row4
		// (the viewport ends at 100).
		h.ClickAt(10, 60)
		if clicked != "row3" {
			t.Errorf("click at y 60 hit %q, want row3", clicked)
		}
		h.ClickAt(10, 90)
		if clicked != "row4" {
			t.Errorf("click at y 90 hit %q, want row4", clicked)
		}
	})
}

// windowGeometryLines lists f's geometry in window coordinates: each node's
// bounds and visible region, the semantic tree, and the node hit at each
// point of a grid with the spacing; nodes are named by ID, kind and paint
// order index.
func windowGeometryLines(f *frame, width, height, spacing float32) []string {
	nodes := frameNodes(f)
	index := make(map[*node]int, len(nodes))
	var out []string
	for i, n := range nodes {
		index[n] = i
		g := f.window(n)
		out = append(out, fmt.Sprintf("node %d %s %v bounds %v clip %v scroll %v", i, n.id, n.kind, g.rect(n.bounds), g.clip, n.scroll))
	}
	var walk func(n *agent.Node)
	walk = func(n *agent.Node) {
		out = append(out, fmt.Sprintf("sem %s %s %v", n.ID, n.Role, n.Bounds))
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(f.windowSem())
	for y := float32(0.5); y < height; y += spacing {
		for x := float32(0.5); x < width; x += spacing {
			if n := f.hitTest(Point{x, y}); n != nil {
				out = append(out, fmt.Sprintf("hit %v,%v %d %s", x, y, index[n], n.id))
			}
		}
	}
	return out
}

// diffLines returns the first lines where a and b differ.
func diffLines(a, b []string) string {
	if len(a) != len(b) {
		return fmt.Sprintf("%d lines, want %d", len(a), len(b))
	}
	var s string
	for i := range a {
		if a[i] != b[i] {
			s += fmt.Sprintf("\n  got  %s\n  want %s", a[i], b[i])
			if len(s) > 2000 {
				break
			}
		}
	}
	return s
}

// The window coordinates composed through content spaces equal those of a
// full build bit for bit (ADR-096): bounds, visible regions, semantics and
// hit testing, for nested scroll containers, a scroll container in a
// ContentTransform, fractional offsets and device scales.
func TestScrollWindowBoundsMatchFull(t *testing.T) {
	for _, scale := range []float32{1, 1.25} {
		t.Run(fmt.Sprint("scale=", scale), func(t *testing.T) {
			eachVerifyMode(t, func(t *testing.T, verify bool) {
				view := func() *viewFunc {
					return newView(func(*Cx) Element {
						outer := Div().ID("outer").Column().Width(300).Height(200).OverflowYScroll()
						for i := range 20 {
							if i == 4 {
								cells := Div().ID("hrow").Row().Width(250).Height(60).Shrink(0).OverflowXScroll()
								for j := range 12 {
									cells.Child(Div().ID(fmt.Sprint("cell", j)).Width(50).Height(40).Shrink(0).OnClick(func(*Cx) {}).Child(Text(fmt.Sprint(j))))
								}
								outer.Child(cells)
								continue
							}
							outer.Child(Div().ID(fmt.Sprint("row", i)).Height(30).Shrink(0).OnClick(func(*Cx) {}).Child(Text(fmt.Sprint("row ", i))))
						}
						inner := Div().ID("inner").Column().Width(150).Height(60).OverflowYScroll()
						for i := range 10 {
							inner.Child(Div().ID(fmt.Sprint("item", i)).Height(20).Shrink(0).OnClick(func(*Cx) {}).Child(Text(fmt.Sprint("item ", i))))
						}
						zoom := Div().ID("zoom").Width(200).Height(100).Shrink(0).OverflowHidden().
							ContentTransform(Transform{Scale: 1.25, X: 3.3, Y: 1.7}).Child(inner)
						return Div().ID("root").Column().Child(outer, zoom)
					})
				}
				const width, height = 400, 320
				incView, refView := view(), view()
				inc := NewHeadless(incView, HeadlessOptions{Width: width, Height: height, Scale: scale, verifyIncremental: verify})
				defer inc.Close()
				ref := NewHeadless(refView, HeadlessOptions{Width: width, Height: height, Scale: scale})
				defer ref.Close()
				var groups int
				inc.do(func() { groups = inc.w.keptGroups })
				steps := []struct {
					id     string
					dx, dy float32
				}{
					{"root/outer", 0, 37.5},
					{"root/outer/hrow", 33.25, 0},
					{"root/zoom/inner", 0, 13.3},
					{"root/outer", 0, -11.7},
					{"root/outer/hrow", -7.1, 0},
					{"root/outer", 0, 400},
				}
				for i, s := range steps {
					for _, h := range []*Headless{inc, ref} {
						if err := wheelCenter(h, s.id, s.dx, s.dy); err != nil {
							t.Fatalf("step %d: %v", i, err)
						}
					}
					update(ref, refView, func() {})
					noErrors(t, inc)
					noErrors(t, ref)
					var got, want []string
					inc.do(func() { got = windowGeometryLines(inc.w.presented, width, height, 7) })
					ref.do(func() { want = windowGeometryLines(ref.w.presented, width, height, 7) })
					if d := diffLines(got, want); d != "" {
						t.Fatalf("step %d (%s by %v,%v): geometry differs from a full build: %s", i, s.id, s.dx, s.dy, d)
					}
				}
				inc.do(func() {
					if inc.w.keptGroups-groups < len(steps) {
						t.Errorf("%d of %d scrolls kept their children as a group", inc.w.keptGroups-groups, len(steps))
					}
				})
			})
		})
	}
}

// A scroll changes one platform accessibility node, the scroll container's,
// whose children are the previous frame's (ADR-096): the bridge's mapper
// visits only the children at the viewport's edges (see the accesskit
// package's scroll tests).
func TestScrollAXSingleNodeUpdate(t *testing.T) {
	var clicked string
	root := newView(func(*Cx) Element { return Div().ID("root").Child(scrollRows("scroll", 50, 30, &clicked)) })
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200})
	defer h.Close()
	noErrors(t, h)
	p := &axWindow{}
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.markDirty()
		w.produceFrame(true)
		before := len(p.trees)
		s0 := findAX(w.presented.ax, "root/scroll")
		if s0 == nil || !s0.Scroller || s0.ShiftY != 0 || len(s0.Children) != 50 {
			t.Fatalf("scroller before the scroll: %+v", s0)
		}
		kids := slices.Clone(s0.Children)
		w.scrollEvent(platform.ScrollEvent{X: 90, Y: 50, DY: 45, Precise: true})
		w.produceFrame(true)
		if len(p.trees) != before+1 {
			t.Fatalf("scroll published %d trees, want 1", len(p.trees)-before)
		}
		s1 := findAX(p.trees[len(p.trees)-1], "root/scroll")
		if s1 == nil || s1 == s0 || !s1.Scroller || s1.ShiftY != -45 || s1.ShiftX != 0 {
			t.Fatalf("scroller after the scroll: %+v", s1)
		}
		if len(s1.Children) != len(s0.Children) || &s1.Children[0] != &s0.Children[0] {
			t.Fatal("scroll rebuilt the scroller's accessibility children")
		}
		for i, c := range s1.Children {
			if c != kids[i] {
				t.Fatalf("child %d is a new accessibility node", i)
			}
		}
		if s1.Y != s0.Y || s1.H != s0.H {
			t.Errorf("scroller moved: %v,%v -> %v,%v", s0.Y, s0.H, s1.Y, s1.H)
		}
	})
}

// A layer anchored in scrolled content follows the offset, where it is
// drawn, hit and described (ADR-096): layers are placed in window
// coordinates from their anchor's.
func TestScrollAnchoredLayerFollows(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var clicked string
		root := newView(func(*Cx) Element {
			d := Div().ID("scroll").Column().Width(180).Height(150).OverflowYScroll()
			for i := range 20 {
				id := fmt.Sprint("row", i)
				row := Div().ID(id).Height(30).Shrink(0).OnClick(func(*Cx) { clicked = id })
				if i == 3 {
					row.Child(Anchored(Div().ID("tip").Width(60).Height(20).OnClick(func(*Cx) { clicked = "tip" })))
				}
				d.Child(row)
			}
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		const tip = "root/scroll/row3/tip"
		before := h.Find(tip)
		if before == nil {
			t.Fatal("no tip")
		}
		b := before.Bounds
		if err := h.Scroll("root/scroll", 45); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		after := h.Find(tip)
		if after == nil || after.Bounds != [4]float32{b[0], b[1] - 45, b[2], b[3]} {
			t.Fatalf("tip after the scroll: %+v, want y %v", after, b[1]-45)
		}
		var drawn Rect
		h.do(func() {
			f := h.w.presented
			drawn = f.windowBounds(f.byID.get(tip))
		})
		if drawn.Y != b[1]-45 {
			t.Errorf("tip placed at %v, want y %v", drawn, b[1]-45)
		}
		h.ClickAt(b[0]+b[2]/2, b[1]-45+b[3]/2)
		if clicked != "tip" {
			t.Errorf("click on the moved tip hit %q", clicked)
		}
		h.ClickAt(b[0]+b[2]/2, b[1]+b[3]/2)
		if clicked == "tip" {
			t.Error("click where the tip was still hit it")
		}
	})
}

// A layer root is in window coordinates although its parent link names its
// anchor, so walks up from a node in a layer anchored in scrolled content
// end there or convert to the anchor's content (D3590): f.local, focus and
// ScrollIntoView, which leave a shown layer's anchor where it is, the
// WebView host rectangle and the scrollbar under the pointer.
func TestScrollLayerRootSpace(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		root := newView(func(*Cx) Element {
			d := Div().ID("scroll").Column().Width(180).Height(150).OverflowYScroll()
			for i := range 20 {
				row := Div().ID(fmt.Sprint("row", i)).Height(30).Shrink(0)
				if i == 3 {
					inner := Div().ID("inner").Column().Width(80).Height(40).OverflowYScroll().Child(Div().Height(100).Shrink(0))
					row.Child(Anchored(Div().ID("pop").Column().Child(
						Button("btn", "Go"), WebView("wv").Width(60).Height(30), inner)))
				}
				d.Child(row)
			}
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: verify})
		defer h.Close()
		h.do(func() { (&Cx{w: h.w, view: root}).ScrollTo("root/scroll", 100, ScrollOptions{}) })
		noErrors(t, h)
		const pop = "root/scroll/row3/pop/"
		offset := func() (y float32) {
			h.do(func() { y = h.w.presented.byID.get("root/scroll").scroll.Y })
			return y
		}
		if y := offset(); y != 100 {
			t.Fatalf("scrolled to %v, want 100", y)
		}
		h.do(func() {
			f := h.w.presented
			btn := f.byID.get(pop + "btn")
			if btn == nil {
				t.Error("no button in the layer")
				return
			}
			if got := f.windowBounds(btn); got != btn.bounds {
				t.Errorf("button in the layer at %v in the window, placed at %v", got, btn.bounds)
			}
			if got := f.local(btn, Point{btn.bounds.X + 3, btn.bounds.Y + 4}); got != (Point{3, 4}) {
				t.Errorf("local point %v, want {3 4}", got)
			}
			inner := f.byID.get(pop + "inner")
			track, ok := inner.scrollbar(inner.clip)
			if !ok {
				t.Error("no scrollbar in the layer")
				return
			}
			p := track.Center()
			if got, _ := f.scrollbarAt(f.hitTest(p), p, false); got != inner {
				t.Errorf("scrollbar at %v: %s, want %s", p, nodeName(got), nodeName(inner))
			}
		})
		var wv Rect
		var shift Point
		h.do(func() {
			n := h.w.presented.byID.get(pop + "wv")
			wv, shift = n.contentBox(), n.wv.shift
		})
		spec, ok := h.hostSpec(pop + "wv")
		if want := toPlatformRect(wv); !ok || spec.Rect != want || spec.Clip != want || shift != (Point{}) {
			t.Errorf("WebView in the layer: spec %+v (shift %v), want rect and clip %+v", spec, shift, want)
		}
		h.Focus(pop + "btn")
		noErrors(t, h)
		if y := offset(); y != 100 {
			t.Errorf("focusing the shown button scrolled to %v", y)
		}
		h.do(func() { (&Cx{w: h.w, view: root}).ScrollIntoView(pop+"btn", ScrollOptions{}) })
		noErrors(t, h)
		if y := offset(); y != 100 {
			t.Errorf("revealing the shown button scrolled to %v", y)
		}
	})
}

// runIncrementalScrollContent drives plain scroll containers in content
// spaces (ADR-096) in two windows: wheel scrolls interleaved with hover by
// the same pointer, rows inserted and removed, nested scroll containers in
// a zoomed container whose scale changes, resizes, device scales and RTL.
// After each step each window's geometry in window coordinates must equal
// that of a reference window that rebuilds everything, semantic trees taken
// earlier must not change, and scrolls must keep children as a group.
func runIncrementalScrollContent(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	type model struct {
		rows, cells, tipRow int
		zoom                float32
		// plain leaves rows and cells without hover styles and anchored
		// layers. An anchored layer builds the view again (noViewReuse);
		// hover styles no longer do (ADR-095): scrolls then move the
		// container alone.
		plain bool
	}
	models := [2]model{{rows: 30, cells: 10, tipRow: 3, zoom: 1.25}, {rows: 12, cells: 6, tipRow: -1, zoom: 1, plain: true}}
	// rows is embedded so that a change elsewhere keeps its build.
	makeViews := func(m *model) (root, rows *viewFunc) {
		rows = newView(func(*Cx) Element {
			outer := Div().ID("outer").Column().Width(260).Height(150).Shrink(0).OverflowYScroll()
			for i := range m.rows {
				if i == 2 {
					cells := Div().ID("hrow").Row().Width(220).Height(50).Shrink(0).OverflowXScroll()
					for j := range m.cells {
						cell := Div().ID(fmt.Sprint("cell", j)).Width(45).Height(36).Shrink(0).Child(Text(fmt.Sprint(j)))
						if !m.plain {
							cell.HoverStyle(func(s *Style) { s.Background(RGB(0xddeeff)) })
						}
						cells.Child(cell)
					}
					outer.Child(cells)
				}
				row := Div().ID(fmt.Sprint("row", i)).Height(24.5).Shrink(0).Child(Text(fmt.Sprint("row ", i)))
				if !m.plain {
					row.HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) })
				}
				if i == m.tipRow {
					row.Child(Anchored(Div().ID("tip").Width(50).Height(18).OnClick(func(*Cx) {})))
				}
				outer.Child(row)
			}
			return outer
		})
		root = newView(func(*Cx) Element {
			inner := Div().ID("inner").Column().Width(140).Height(60).OverflowYScroll()
			for i := range 8 {
				inner.Child(Div().ID(fmt.Sprint("item", i)).Height(17.25).Shrink(0).
					HoverStyle(func(s *Style) { s.Background(RGB(0xeeffee)) }).Child(Text(fmt.Sprint("item ", i))))
			}
			zoom := Div().ID("zoom").Width(200).Height(90).Shrink(0).OverflowHidden().
				ContentTransform(Transform{Scale: m.zoom, X: 2.5, Y: 1.25}).Child(inner)
			return Div().ID("root").Column().Child(Embed(rows), zoom)
		})
		return root, rows
	}
	type side struct {
		h          [2]*Headless
		root, rows [2]*viewFunc
	}
	var inc, ref side
	for _, s := range []*side{&inc, &ref} {
		for i := range 2 {
			s.root[i], s.rows[i] = makeViews(&models[i])
		}
	}
	inc.h[0] = NewHeadless(inc.root[0], HeadlessOptions{Width: 320, Height: 260, verifyIncremental: true})
	defer inc.h[0].Close()
	ref.h[0] = NewHeadless(ref.root[0], HeadlessOptions{Width: 320, Height: 260})
	defer ref.h[0].Close()
	for _, s := range []*side{&inc, &ref} {
		verify := s == &inc
		s.h[0].Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			peer := a.OpenWindow(WindowOptions{Title: "Peer", Width: 300, Height: 240}, s.root[1])
			peer.rt.verifyIncremental = verify
		})
		hs := s.h[0].Windows()
		if len(hs) != 2 {
			t.Fatalf("%d windows, want 2", len(hs))
		}
		s.h[1] = hs[1]
	}
	sizes := [2][3]float32{{320, 260, 1}, {300, 240, 1}}
	pointers := [2]Point{}
	type snapshot struct {
		tree *SemNode
		json []byte
	}
	var snapshots []snapshot
	var scrolls, eligible, grouped, semShared int
	var groupedIn [2]int
	both := func(fn func(s *side)) { fn(&inc); fn(&ref) }
	var kids []*node
	var semKids []*agent.Node
	var groups, rebuilt int
	var offset Point
	// wheel scrolls window wi at p in both sides, after recording the
	// outer container's children and the view counters.
	wheel := func(wi int, p Point, dx, dy float32) {
		inc.h[wi].do(func() {
			w := inc.h[wi].w
			if n := w.presented.byID.get("root/outer"); n != nil {
				kids, offset = n.children, n.scroll
				if sn := w.presented.sem.Find("root/outer"); sn != nil {
					semKids = sn.Children
				}
			}
			groups, rebuilt = w.keptGroups, w.rebuiltViews
		})
		both(func(s *side) {
			s.h[wi].do(func() { s.h[wi].w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DX: dx, DY: dy, Precise: true}) })
		})
		scrolls++
	}
	// kept checks the last wheel of window wi: a scroll that moved the
	// outer container and built no view again moves the container alone,
	// so its children are kept as a group.
	kept := func(wi, step int) {
		if kids == nil {
			return
		}
		inc.h[wi].do(func() {
			w := inc.h[wi].w
			n := w.presented.byID.get("root/outer")
			if n == nil || n.scroll == offset || w.rebuiltViews != rebuilt {
				return
			}
			eligible++
			if !sameSlice(n.children, kids) || w.keptGroups == groups {
				t.Errorf("seed %d step %d: a scroll building no view did not keep the children as a group", seed, step)
			} else {
				grouped++
				groupedIn[wi]++
			}
			if sn := w.presented.sem.Find("root/outer"); sn != nil && len(semKids) > 0 && len(sn.Children) == len(semKids) && &sn.Children[0] == &semKids[0] {
				semShared++
			}
		})
		kids = nil
	}
	// compare checks both windows against a full build.
	compare := func(step int) {
		for i := range 2 {
			update(ref.h[i], ref.root[i], func() { ref.h[i].w.invalidate(ref.rows[i]) })
			noErrors(t, inc.h[i])
			noErrors(t, ref.h[i])
			var got, want []string
			z := sizes[i]
			var walkErr error
			inc.h[i].do(func() {
				got = windowGeometryLines(inc.h[i].w.presented, z[0], z[1], 11)
				walkErr = checkWindowWalk(inc.h[i].w.presented)
			})
			if walkErr != nil {
				t.Fatalf("seed %d step %d window %d: %v", seed, step, i, walkErr)
			}
			ref.h[i].do(func() { want = windowGeometryLines(ref.h[i].w.presented, z[0], z[1], 11) })
			if d := diffLines(got, want); d != "" {
				t.Fatalf("seed %d step %d window %d: geometry differs from a full build: %s", seed, step, i, d)
			}
		}
	}
	for step := range steps {
		wi := rng.Intn(2)
		m := &models[wi]
		switch op := rng.Intn(10); op {
		case 0, 1, 2, 3:
			// Wheel at the pointer, or at a scroll container's center.
			dx, dy := float32(0), float32(rng.Intn(1201)-600)/10
			ids := []string{"root/outer", "root/outer/hrow", "root/zoom/inner"}
			if op == 3 {
				id := ids[rng.Intn(len(ids))]
				p, err := inc.h[wi].center(id)
				if err != nil {
					continue
				}
				pointers[wi] = p
			}
			if rng.Intn(3) == 0 {
				dx, dy = dy, 0
			}
			wheel(wi, pointers[wi], dx, dy)
		case 4, 5:
			// Hover: the same pointer, before and after scrolls.
			p := Point{float32(rng.Intn(int(sizes[wi][0]))) + 0.5, float32(rng.Intn(int(sizes[wi][1]))) + 0.5}
			pointers[wi] = p
			both(func(s *side) {
				s.h[wi].do(func() { s.h[wi].w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y}) })
			})
		case 6:
			// Insert or remove rows, move the anchored layer or change
			// the nested scroll container's cells.
			switch rng.Intn(3) {
			case 0:
				m.rows = max(3, min(60, m.rows+rng.Intn(9)-4))
			case 1:
				if !m.plain {
					m.tipRow = rng.Intn(m.rows+1) - 1
				}
			default:
				m.cells = rng.Intn(14)
			}
			both(func(s *side) { update(s.h[wi], s.rows[wi], func() {}) })
		case 7:
			m.zoom = []float32{1, 1.25, 0.8, 1.5}[rng.Intn(4)]
			both(func(s *side) { update(s.h[wi], s.root[wi], func() {}) })
		case 8:
			sizes[wi] = [3]float32{float32(260 + rng.Intn(140)), float32(200 + rng.Intn(120)), []float32{1, 1.25, 2}[rng.Intn(3)]}
			z := sizes[wi]
			both(func(s *side) { s.h[wi].Resize(z[0], z[1], z[2]) })
		case 9:
			both(func(s *side) {
				h := s.h[wi]
				h.do(func() {
					if h.w.resolvedDirection() == LayoutDirectionRightToLeft {
						h.Window().SetLayoutDirection(LayoutDirectionLeftToRight)
					} else {
						h.Window().SetLayoutDirection(LayoutDirectionRightToLeft)
					}
				})
			})
		}
		compare(step)
		kept(wi, step)
		if step%7 == 0 {
			tree := inc.h[rng.Intn(2)].Tree()
			b, err := json.Marshal(tree)
			if err != nil {
				t.Fatal(err)
			}
			snapshots = append(snapshots, snapshot{tree, b})
			if len(snapshots) > 8 {
				snapshots = snapshots[1:]
			}
		}
		for i, s := range snapshots {
			if b, _ := json.Marshal(s.tree); string(b) != string(s.json) {
				t.Fatalf("seed %d step %d: semantic tree snapshot %d changed", seed, step, i)
			}
		}
	}
	// The random steps may leave no such scroll, as when the plain
	// window's container cannot scroll or the pointer is elsewhere: end
	// with one in each window at the container's center. A row change
	// moves the range end, which no build reads (D3660): the scroll right
	// after it keeps the children as a group. Window 0 drops its anchored
	// layer, which keeps any view from being reused (noViewReuse,
	// FOLLOWUPS 40 (b)), and keeps its hover styles: the row the pointer
	// changes with the scroll without building the view again (ADR-095).
	models[0].tipRow = -1
	for wi := range 2 {
		models[wi].rows = 30
		both(func(s *side) { update(s.h[wi], s.rows[wi], func() {}) })
	}
	for _, wi := range []int{1, 0} {
		p, err := inc.h[wi].center("root/outer")
		if err != nil {
			t.Fatal(err)
		}
		both(func(s *side) {
			s.h[wi].do(func() { s.h[wi].w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y}) })
		})
		compare(steps)
		dy := float32(40)
		inc.h[wi].do(func() {
			if n := inc.h[wi].w.presented.byID.get("root/outer"); n != nil && n.scroll.Y > 0 {
				dy = -40
			}
		})
		before := eligible
		wheel(wi, p, 0, dy)
		compare(steps)
		kept(wi, steps)
		if eligible == before {
			t.Errorf("seed %d: the last scroll of window %d built a view again or did not move the container", seed, wi)
		}
	}
	if grouped == 0 || semShared == 0 || groupedIn[0] == 0 {
		t.Fatalf("seed %d: of %d scrolls, %d built no view, %d kept their children as a group (%d in window 0, which has hover styles), %d shared semantic children", seed, scrolls, eligible, grouped, groupedIn[0], semShared)
	}
	t.Logf("seed %d: %d scrolls, %d built no view, %d kept as a group (%d in window 0), %d shared semantic children", seed, scrolls, eligible, grouped, groupedIn[0], semShared)
}
