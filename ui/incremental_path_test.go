package ui

import (
	"fmt"
	"maps"
	"runtime"
	"strings"
	"testing"
)

// Path rebuilds (ADR-016 §6.1, 2.3d): a view within a presented subtree is
// built again under copies of the nodes on its path; the rest is kept.

type pathCounts struct {
	path, rebuilt, renders, reused int
	passes                         uint64
}

func pathCountsOf(h *Headless) (c pathCounts) {
	h.do(func() { c = pathCounts{h.w.pathViews, h.w.rebuiltViews, h.w.renders, h.w.reusedViews, h.w.passSeq} })
	return c
}

// expectPath runs fn, which invalidates views within a presented subtree,
// and checks that the frame rebuilt paths views times, built rebuilt views
// anew and rendered as many.
func expectPath(t *testing.T, h *Headless, fn func(), paths, rebuilt int) {
	t.Helper()
	expectPathRenders(t, h, fn, paths, rebuilt, rebuilt)
}

// expectPathRenders is expectPath where views built anew from the elements
// they rendered before are not rendered again.
func expectPathRenders(t *testing.T, h *Headless, fn func(), paths, rebuilt, renders int) {
	t.Helper()
	before := pathCountsOf(h)
	h.do(fn)
	noErrors(t, h)
	after := pathCountsOf(h)
	if got := after.path - before.path; got != paths {
		t.Errorf("rebuilt %d views by paths, want %d", got, paths)
	}
	if got := after.rebuilt - before.rebuilt; got != rebuilt {
		t.Errorf("built %d views anew, want %d", got, rebuilt)
	}
	if got := after.renders - before.renders; got != renders {
		t.Errorf("rendered %d views, want %d", got, renders)
	}
	if got := after.passes - before.passes; got > 1 {
		t.Errorf("the frame took %d build passes", got)
	}
}

type pathRows struct {
	labels []string
	rows   []*viewFunc
	root   *viewFunc
}

// newPathRows has a root view with a column of row views, each a Div with a
// label.
func newPathRows(n int) *pathRows {
	p := &pathRows{labels: make([]string, n), rows: make([]*viewFunc, n)}
	for i := range p.rows {
		p.labels[i] = fmt.Sprint("row ", i)
		p.rows[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("r", i)).Row().Child(Text(p.labels[i]).ID("label"))
		})
	}
	p.root = newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for _, row := range p.rows {
			col.Child(Embed(row))
		}
		return Div().ID("root").Column().Child(Text("head"), col)
	})
	return p
}

func (p *pathRows) label(h *Headless, i int) string {
	var s string
	h.do(func() {
		if n := h.w.presented.byID.get(fmt.Sprintf("root/col/r%d/label", i)); n != nil {
			s = n.text
		}
	})
	return s
}

func TestIncrementalPathNestedMemoDeclarationIndex(t *testing.T) {
	for _, mode := range []string{"normal", "incremental", "notify"} {
		t.Run(mode, func(t *testing.T) {
			var left, right Value[string]
			nested := func(id string, value *Value[string]) Element {
				return Memo(id, func(cx *Cx) Element {
					label := id + value.Get(cx)
					return Memo(label, func(*Cx) Element { return Text(label).ID(id) })
				})
			}
			// The two boundaries are declarations 1 and 3 but produce children
			// 0 and 4. Neither the output index nor a default of zero is valid.
			rows := NewModel(func(s string) string { return s }, "a", "b", "c")
			root := newView(func(*Cx) Element {
				return Div().Column().Child(
					&nilComponent{},
					nested("left", &left),
					ForEach(rows, func(_ *Cx, s string) Element { return Text(s) }),
					nested("right", &right),
				)
			})
			h := NewHeadless(root, HeadlessOptions{
				Width: 200, Height: 200, verifyIncremental: mode == "incremental", verifyNotify: mode == "notify",
			})
			defer h.Close()
			noErrors(t, h)
			var slots map[skipSlotKey]*skipSlot
			h.do(func() { slots = maps.Clone(h.w.skipSlots) })
			before := pathCountsOf(h)
			h.Run(func(*App) {
				right.Set("-2")
				left.Set("-1")
			})
			noErrors(t, h)
			after := pathCountsOf(h)
			if after.path != before.path+1 || after.renders != before.renders {
				t.Fatalf("expected a path rebuild without Render, before %+v, after %+v", before, after)
			}
			h.do(func() {
				if !maps.Equal(slots, h.w.skipSlots) {
					t.Errorf("nested Memo slots changed from %v to %v", slots, h.w.skipSlots)
				}
				for id, want := range map[string]string{"left": "left-1", "right": "right-2"} {
					if n := h.w.presented.byID.get(id); n == nil || n.text != want {
						t.Errorf("expected %s to show %q", id, want)
					}
				}
			})
		})
	}
}

func TestIncrementalPathRebuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		p := newPathRows(8)
		h := NewHeadless(p.root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		var before *frame
		h.do(func() { before = h.w.presented })
		expectPath(t, h, func() {
			p.labels[3] = "changed"
			h.w.invalidate(p.rows[3])
		}, 1, 1)
		if got := p.label(h, 3); got != "changed" {
			t.Fatalf("the frame shows %q", got)
		}
		h.do(func() {
			f := h.w.presented
			for i := range p.rows {
				id := fmt.Sprintf("root/col/r%d", i)
				if same := f.byID.get(id) == before.byID.get(id); same != (i != 3) {
					t.Errorf("row %d kept: %v", i, same)
				}
			}
			for _, id := range []string{"root", "root/col"} {
				if f.byID.get(id) == before.byID.get(id) {
					t.Errorf("%s on the path was not copied", id)
				}
			}
		})
		// Two rows, notified in reverse tree order.
		expectPath(t, h, func() {
			p.labels[6], p.labels[1] = "six", "one"
			h.w.invalidate(p.rows[6])
			h.w.invalidate(p.rows[1])
		}, 1, 2)
		if p.label(h, 6) != "six" || p.label(h, 1) != "one" || p.label(h, 3) != "changed" {
			t.Fatal("the frame does not show the rows built again")
		}
		// The rebuilt root is reused whole after, and again by paths.
		expectPath(t, h, func() {}, 0, 0)
		expectPath(t, h, func() {
			p.labels[0] = "zero"
			h.w.invalidate(p.rows[0])
		}, 1, 1)
		if p.label(h, 0) != "zero" {
			t.Fatal("the frame does not show the row built again")
		}
	})
}

// A view rebuilt by paths within another, and a view whose output is that of
// the view within it.
func TestIncrementalPathNested(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		labels := []string{"a", "b", "c"}
		rows := make([]*viewFunc, len(labels))
		for i := range rows {
			rows[i] = newView(func(cx *Cx) Element { return Text(labels[i]).ID(fmt.Sprint("t", i)) })
		}
		mid := newView(func(cx *Cx) Element {
			d := Div().ID("mid").Column()
			for _, r := range rows {
				d.Child(Embed(r))
			}
			return d
		})
		inner := newView(func(cx *Cx) Element { return Div().ID("box").Child(Text(labels[0]).ID("label")) })
		wrapper := newView(func(cx *Cx) Element { return Embed(inner) })
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Text("head"), Embed(mid), Embed(wrapper))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		text := func(id string) (s string) {
			h.do(func() {
				if n := h.w.presented.byID.get(id); n != nil {
					s = n.text
				}
			})
			return s
		}
		expectPath(t, h, func() {
			labels[1] = "B"
			h.w.invalidate(rows[1])
		}, 2, 1)
		if text("root/mid/t1") != "B" || text("root/mid/t0") != "a" {
			t.Fatal("the frame does not show the nested view built again")
		}
		expectPath(t, h, func() {
			labels[0] = "A"
			h.w.invalidate(inner)
		}, 2, 1)
		if text("root/box/label") != "A" {
			t.Fatal("the frame does not show the view within a view's output")
		}
		h.do(func() {
			n := h.w.presented.byID.get("root/box")
			if h.w.views[wrapper].build.root != n || h.w.views[inner].build.root != n {
				t.Error("the builds' roots are not the presented output")
			}
		})
		// Both, and the nested row again.
		expectPath(t, h, func() {
			labels[0], labels[2] = "AA", "C"
			h.w.invalidate(inner)
			h.w.invalidate(rows[2])
			h.w.invalidate(rows[0])
		}, 3, 3)
		if text("root/box/label") != "AA" || text("root/mid/t2") != "C" || text("root/mid/t0") != "AA" {
			t.Fatal("the frame does not show the views built again")
		}
	})
}

// Paths through nodes whose construction depends on their children, and
// views within a Private node, are built whole.
func TestIncrementalPathFallbacks(t *testing.T) {
	cases := []struct {
		name string
		wrap func(*DivElement) *DivElement
		row  func(string) Element
	}{
		{"button", func(d *DivElement) *DivElement { return d.Role(RoleButton) }, nil},
		{"tooltip", func(d *DivElement) *DivElement { return d.Tooltip("tip") }, nil},
		{"presentational", func(d *DivElement) *DivElement { d.presentational = true; return d }, nil},
		{"private", nil, func(s string) Element { return Text(s).ID("label").Private() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eachVerifyMode(t, func(t *testing.T, verify bool) {
				labels := []string{"a", "b"}
				rows := make([]*viewFunc, len(labels))
				for i := range rows {
					rows[i] = newView(func(cx *Cx) Element {
						if tc.row != nil {
							return Div().ID(fmt.Sprint("r", i)).Child(tc.row(labels[i]))
						}
						return Div().ID(fmt.Sprint("r", i)).Child(Text(labels[i]).ID("label"))
					})
				}
				root := newView(func(cx *Cx) Element {
					d := Div().ID("wrap")
					if tc.wrap != nil {
						d = tc.wrap(d)
					}
					for _, r := range rows {
						d.Child(Embed(r))
					}
					return Div().ID("root").Child(d)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				// The root is built whole from the elements it rendered.
				expectPathRenders(t, h, func() {
					labels[1] = "B"
					h.w.invalidate(rows[1])
				}, 0, 2, 1)
				h.do(func() {
					if n := h.w.presented.byID.get("root/wrap/r1/label"); n == nil || n.text != "B" {
						t.Errorf("the frame shows %v", n)
					}
				})
			})
		})
	}
}

// A Private node in a view kept within one rebuilt by paths keeps the frame
// private.
func TestIncrementalPathPrivateSibling(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		label := "a"
		secret := newView(func(cx *Cx) Element { return Text("secret").ID("secret").Private() })
		row := newView(func(cx *Cx) Element { return Text(label).ID("label") })
		root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(secret), Embed(row)) })
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		for range 2 {
			expectPath(t, h, func() {
				label += "x"
				h.w.invalidate(row)
			}, 1, 1)
			h.do(func() {
				if !h.w.presented.private {
					t.Error("the frame lost a kept Private node")
				}
			})
		}
	})
}

// A view whose new output is empty changes the shape of the subtree kept
// around it: the pass is built again without keeping.
func TestIncrementalPathEmptyOutput(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		show := true
		row := newView(func(cx *Cx) Element {
			if !show {
				return nil
			}
			return Text("row").ID("row")
		})
		root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Text("head"), Embed(row), Text("tail").ID("tail")) })
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		for i := range 4 {
			before := pathCountsOf(h)
			update(h, row, func() { show = i%2 == 1 })
			noErrors(t, h)
			h.do(func() {
				f := h.w.presented
				if (f.byID.get("root/row") != nil) != show || f.byID.get("root/tail") == nil || len(f.byID.get("root").children) != map[bool]int{false: 2, true: 3}[show] {
					t.Errorf("frame %d: the frame does not show the row's output", i)
				}
			})
			// A view without output has no index in the subtree: it is
			// built whole when it has one again.
			if after := pathCountsOf(h); !show && after.passes-before.passes != 2 {
				t.Errorf("frame %d: took %d passes, want a restart", i, after.passes-before.passes)
			}
		}
	})
}

// A view without output makes the builds containing it unsafe (recordView),
// a view whose output is its own among them: none is reused, so none rebuilds
// paths to it.
func TestIncrementalPathEmptyOuterOutput(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		show := false
		inner := newView(func(cx *Cx) Element {
			if !show {
				return nil
			}
			return Text("inner").ID("inner")
		})
		wrapper := newView(func(cx *Cx) Element { return Embed(inner) })
		root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Text("head"), Embed(wrapper)) })
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectPathRenders(t, h, func() { h.w.invalidate(inner) }, 0, 3, 1)
		update(h, inner, func() { show = true })
		noErrors(t, h)
		h.do(func() {
			if h.w.presented.byID.get("root/inner") == nil {
				t.Error("the frame does not show the inner view's output")
			}
		})
	})
}

// A view rebuilt by paths with a duplicate of a node kept below a copy on
// its path, or of a node on its path: the frame reports it, as without
// keeping, and the next one shows the views as they are.
func TestIncrementalPathRejectDuplicates(t *testing.T) {
	cases := []struct {
		name string
		row  func(i int, label string, dup bool) Element
		want string
	}{
		// Anonymous rows: a row's label takes that of the next, kept.
		{"kept-descendant", func(i int, label string, dup bool) Element {
			d := Div().Row().Child(Text(label).ID(fmt.Sprint("l", i)))
			if dup {
				d.Child(Text("dup").ID(fmt.Sprint("l", i+1)))
			}
			return d
		}, `duplicate element ID "top/root/col/l4"`},
		{"kept-root", func(i int, label string, dup bool) Element {
			if dup {
				i++
			}
			return Div().ID(fmt.Sprint("r", i)).Row().Child(Text(label).ID("label"))
		}, `duplicate element ID "top/root/col/r4"`},
		// The view containing the rows builds a duplicate of the node on
		// the path before it.
		{"path", nil, `duplicate element ID "top/root"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eachVerifyMode(t, func(t *testing.T, verify bool) {
				p, dup := newPathRows(6), false
				if tc.row != nil {
					for i := range p.rows {
						p.rows[i] = newView(func(cx *Cx) Element { return tc.row(i, p.labels[i], dup && i == 3) })
					}
				}
				count := 0
				top := newView(func(cx *Cx) Element {
					d := Div().ID("top").Column()
					if tc.row == nil && dup {
						d.Child(Div().Child(Div().ID("root")))
					}
					return d.Child(Text(fmt.Sprint(count)), Embed(p.root))
				})
				h := NewHeadless(top, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				var old *frame
				h.do(func() { old = h.w.presented })
				h.do(func() {
					dup = true
					p.labels[3] = "three"
					h.w.invalidate(p.rows[3])
					if tc.row == nil {
						count++
						h.w.invalidate(top)
					}
				})
				errs := h.Errors()
				if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.want) {
					t.Fatalf("the duplicate was not reported: %v", errs)
				}
				h.do(func() {
					if h.w.presented != old {
						t.Error("the failed frame replaced the presented frame")
					}
				})
				h.do(func() {
					dup = false
					p.labels[3] = "3"
					h.w.invalidate(p.rows[3])
					if tc.row == nil {
						h.w.invalidate(top)
					}
				})
				if errs := h.Errors(); len(errs) != 1 {
					t.Fatalf("the frame after the failure failed: %v", errs[1:])
				}
				// The next frame, built without keeping, has the rows laid
				// out one below another.
				update(h, top, func() { count++ })
				h.do(func() {
					var texts []string
					y := float32(-1)
					var walk func(n *node)
					walk = func(n *node) {
						if n.kind == kindText && strings.HasPrefix(n.id, "top/root/col/") {
							texts = append(texts, n.text)
							if n.bounds.Y <= y {
								t.Errorf("%s at %v, above the row before", n.id, n.bounds.Y)
							}
							y = n.bounds.Y
						}
						for _, k := range n.children {
							walk(k)
						}
					}
					walk(h.w.presented.root)
					if got := strings.Join(texts, ","); got != "row 0,row 1,row 2,3,row 4,row 5" {
						t.Errorf("the frame shows %s", got)
					}
				})
			})
		})
	}
}

// A view built anew within one rebuilt by paths, notified while it is built,
// reaches the build containing them in this pass, itself built anew: the
// next frame builds the view again.
func TestIncrementalPathNotifyWithinNewOuter(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		p := newPathRows(4)
		renders, notify := 0, false
		p.rows[2] = newView(func(cx *Cx) Element {
			renders++
			if notify {
				notify = false
				cx.Notify()
			}
			return Div().ID("r2").Child(Text(fmt.Sprint("render ", renders)).ID("label"))
		})
		count := 0
		top := newView(func(cx *Cx) Element {
			return Div().ID("top").Column().Child(Text(fmt.Sprint(count)), Embed(p.root))
		})
		h := NewHeadless(top, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		before := pathCountsOf(h)
		h.do(func() {
			count++
			notify = true
			h.w.invalidate(top)
			h.w.invalidate(p.rows[2])
		})
		h.Settle()
		noErrors(t, h)
		if after := pathCountsOf(h); after.path == before.path {
			t.Error("the frame rebuilt no path")
		}
		h.do(func() {
			if n := h.w.presented.byID.get("top/root/col/r2/label"); n == nil || n.text != fmt.Sprint("render ", renders) || renders != 3 {
				t.Errorf("rendered %d times, the frame shows %v", renders, n)
			}
		})
	})
}

// A view whose output changes its root, or its size, under a node on the
// path: the copy's layout node has the new child, and the siblings that move
// are placed again.
func TestIncrementalPathLayout(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		id, height := "a", float32(10)
		row := newView(func(cx *Cx) Element { return Div().ID(id).Height(height).Width(50) })
		after := newView(func(cx *Cx) Element { return Div().ID("after").Height(10).Width(50) })
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Child(Div().Height(5), Embed(row), Embed(after))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		check := func(want float32) {
			t.Helper()
			h.do(func() {
				f := h.w.presented
				r, a := f.byID.get("root/"+id), f.byID.get("root/after")
				if r == nil || a == nil || r.bounds.Y != 5 || r.bounds.Height != height || a.bounds.Y != want {
					t.Errorf("rows at %v and %v, want the second at %v", r, a, want)
				}
			})
		}
		for _, step := range []struct {
			id     string
			height float32
		}{{"b", 10}, {"b", 30}, {"a", 20}, {"a", 20}} {
			expectPath(t, h, func() {
				id, height = step.id, step.height
				h.w.invalidate(row)
			}, 1, 1)
			check(5 + step.height)
			// The moved sibling is rebuilt by paths in turn.
			expectPath(t, h, func() { h.w.invalidate(after) }, 1, 1)
			check(5 + step.height)
		}
	})
}

// Views going stale during a pass that rebuilt the view containing them by
// paths: one the pass did not visit renders in that frame, built again; one
// it already built shows its new output in the next.
func TestIncrementalPathStaleDuringPass(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		p := newPathRows(8)
		poke := -1
		rows := p.rows
		p.rows[5] = newView(func(cx *Cx) Element {
			if poke >= 0 {
				p.labels[poke] += "!"
				cx.w.invalidate(rows[poke])
				poke = -1
			}
			return Div().ID("r5").Row().Child(Text(p.labels[5]).ID("label"))
		})
		h := NewHeadless(p.root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		for _, target := range []int{2, 7} {
			before := pathCountsOf(h)
			h.do(func() {
				poke = target
				h.w.invalidate(rows[5])
			})
			noErrors(t, h)
			if after := pathCountsOf(h); after.passes-before.passes != 2 {
				t.Errorf("row %d: the frame took %d passes, want a restart", target, after.passes-before.passes)
			}
			if got := p.label(h, target); got != p.labels[target] {
				t.Errorf("row %d shows %q, want %q", target, got, p.labels[target])
			}
		}
		// Row 4 is built before row 5 invalidates it: the frame shows its
		// output, and the next renders it again.
		before := pathCountsOf(h)
		h.do(func() {
			poke = 4
			h.w.invalidate(rows[4])
			h.w.invalidate(rows[5])
		})
		noErrors(t, h)
		if after := pathCountsOf(h); after.passes-before.passes != 2 || after.path-before.path != 2 {
			t.Errorf("took %d passes and %d path rebuilds, want 2 frames rebuilding paths", after.passes-before.passes, after.path-before.path)
		}
		if got := p.label(h, 4); got != p.labels[4] {
			t.Errorf("row 4 shows %q, want %q", got, p.labels[4])
		}
	})
}

// A Rich text kept below a copy on a path keeps its links in the index.
func TestIncrementalPathRichLinks(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		label := "a"
		row := newView(func(cx *Cx) Element { return Text(label).ID("label") })
		rich := newView(func(cx *Cx) Element {
			return Div().ID("box").Child(Rich(Span("x"), Span(" link").Link(func(cx *Cx) {})).ID("rich"))
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().
				Child(Rich(Span("y"), Span(" link").Link(func(cx *Cx) {})).ID("own"), Embed(rich), Embed(row))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		for range 2 {
			expectPath(t, h, func() {
				label += "x"
				h.w.invalidate(row)
			}, 1, 1)
			h.do(func() {
				f := h.w.presented
				for _, id := range []string{"root/own/link0", "root/box/rich/link0"} {
					if f.byID.get(id) == nil {
						t.Errorf("the index lost %s", id)
					}
				}
			})
		}
	})
}

// The views and states within the views kept by a path rebuild live on
// unvisited, and leave with the build holding them.
func TestIncrementalPathLiveness(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		showGrand, label := true, "a"
		grand := newView(func(cx *Cx) Element { return Button("hover", "Hover") })
		child := newView(func(cx *Cx) Element {
			d := Div().ID("child")
			if showGrand {
				d.Child(Embed(grand))
			}
			return d
		})
		row := newView(func(cx *Cx) Element { return Text(label).ID("label") })
		root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(child), Embed(row)) })
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		if err := h.Hover("root/child/hover"); err != nil {
			t.Fatal(err)
		}
		// The hover frame repaints: the next full frame builds again.
		update(h, root, func() {})
		for range 3 {
			expectPath(t, h, func() {
				label += "x"
				h.w.invalidate(row)
			}, 1, 1)
		}
		h.do(func() {
			if h.w.views[grand] == nil || h.w.states["root/child/hover"] == nil || !h.w.states["root/child/hover"].hovered {
				t.Error("a view or state within a kept view was released")
			}
		})
		// The pointer leaves, so the button leaving hovers nothing else.
		if err := h.Hover("root/label"); err != nil {
			t.Fatal(err)
		}
		update(h, root, func() {})
		expectPath(t, h, func() {
			showGrand = false
			h.w.invalidate(child)
		}, 1, 1)
		h.do(func() {
			if h.w.views[grand] != nil || h.w.states["root/child/hover"] != nil {
				t.Error("a view and its state that left the window survived")
			}
		})
	})
}

// A change in one row visits the views and makes the nodes on its path only,
// whatever the number of rows.
func TestIncrementalPathIndependentOfRows(t *testing.T) {
	type cost struct{ visited, born int }
	measure := func(n int) cost {
		p := newPathRows(n)
		h := NewHeadless(p.root, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		noErrors(t, h)
		before := pathCountsOf(h)
		update(h, p.rows[n/2], func() { p.labels[n/2] = "changed" })
		noErrors(t, h)
		after := pathCountsOf(h)
		c := cost{visited: after.reused - before.reused + after.rebuilt - before.rebuilt}
		h.do(func() {
			var walk func(x *node)
			walk = func(x *node) {
				if x.born == h.w.presented.pass {
					c.born++
				}
				for _, k := range x.children {
					walk(k)
				}
			}
			walk(h.w.presented.root)
		})
		return c
	}
	small, large := measure(20), measure(400)
	if small != large || small.visited != 2 {
		t.Errorf("20 rows cost %+v, 400 cost %+v", small, large)
	}
}

// Rebuilding the rows of nested groups in turn, by paths through copies of
// the groups' nodes, retains no earlier version of a group or a row.
func TestIncrementalPathLiveHeap(t *testing.T) {
	const groups, per = 20, 20
	tick := 0
	var rows []*viewFunc
	group := make([]*viewFunc, groups)
	for g := range group {
		mine := make([]*viewFunc, per)
		for i := range mine {
			mine[i] = newView(func(cx *Cx) Element {
				// Two labels in turn: text caches stop growing.
				return Div().ID(fmt.Sprint("r", i)).Row().Child(Text(fmt.Sprint("row ", g, ".", i, " ", tick%2)).ID("label"))
			})
		}
		rows = append(rows, mine...)
		group[g] = newView(func(cx *Cx) Element {
			d := Div().ID(fmt.Sprint("g", g)).Column()
			for _, r := range mine {
				d.Child(Embed(r))
			}
			return d
		})
	}
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column()
		for _, g := range group {
			d.Child(Embed(g))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)
	rotate := func() {
		for _, r := range rows {
			h.do(func() {
				tick++
				h.w.invalidate(r)
				h.w.produceFrame(true)
			})
		}
	}
	live := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	rotate()
	rotate()
	before, paths := live(), pathCountsOf(h).path
	for range 4 {
		rotate()
	}
	after := live()
	noErrors(t, h)
	if got := pathCountsOf(h).path - paths; got != 2*4*len(rows) {
		t.Fatalf("rebuilt %d views by paths, want the root and a group for each row", got)
	}
	if after > before+1<<20 {
		t.Errorf("rebuilding each row 4 times grew the live heap from %d to %d bytes", before, after)
	}
}

// Multiple stale views each have their own wrapper under the same parent.
// The replacements must land in tree order even for reversed notifications.
func TestIncrementalPathWideWrappers(t *testing.T) {
	p := newPathRows(100)
	p.root = newView(func(*Cx) Element {
		col := Div().ID("col").Column()
		for _, row := range p.rows {
			col.Child(Div().Child(Embed(row)))
		}
		return col
	})
	h := NewHeadless(p.root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := presentedNode(h, "col")
	expectPath(t, h, func() {
		for i := len(p.rows) - 1; i >= 0; i -= 2 {
			p.labels[i] = "new"
			h.w.invalidate(p.rows[i])
		}
	}, 1, len(p.rows)/2)
	after := presentedNode(h, "col")
	for i, old := range before.children {
		cur := after.children[i]
		if (old == cur) != (i%2 == 0) || cur.children[0].children[0].text != p.labels[i] ||
			old.children[0].children[0].text != fmt.Sprint("row ", i) {
			t.Fatalf("incorrect wrapper or mutated prior frame at %d", i)
		}
	}
}

func BenchmarkIncrementalPathWideCopies(b *testing.B) {
	for _, width := range []int{1000, 10000} {
		b.Run(fmt.Sprint(width), func(b *testing.B) {
			top := &node{nodeBuild: &nodeBuild{}, slot: &nodeSlot{}}
			top.slot.cur = top
			for range width {
				n := &node{nodeBuild: &nodeBuild{}, slot: &nodeSlot{}, up: top.slot}
				n.slot.cur = n
				top.children = append(top.children, n)
			}
			w := &windowRuntime{}
			b.ReportAllocs()
			for b.Loop() {
				w.passSeq++
				build := builder{w: w}
				for _, n := range top.children {
					if build.ensureCopy(n, top) == nil {
						b.Fatal("path collision")
					}
				}
				w.discardVersions()
			}
		})
	}
}
