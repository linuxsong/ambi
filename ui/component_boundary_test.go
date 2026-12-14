package ui

import (
	"fmt"
	"testing"
)

type boundaryCallback struct {
	ComponentBase
	build func(*Cx) Element
}

func (c *boundaryCallback) Build(cx *Cx) Element { return c.build(cx) }

func TestComponentBoundaryVisitCount(t *testing.T) {
	// Measure incremental work; a full verification pass visits the whole tree.
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	for _, size := range []int{300, 3000, 30000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			opts := HeadlessOptions{Width: 800, Height: 600}
			tick := 0
			control := NewHeadless(referenceRowViews(size, &tick, false), opts)
			first := pathCountsOf(control)
			control.do(func() {
				tick++
				control.w.invalidate(control.w.presented.byID.get("col/r5").owner)
			})
			next := pathCountsOf(control)
			// The first placement writes the plain scroller's viewport and
			// range, which no build consumes (D3660): the first update
			// rebuilds only the changed row view.
			controlFirst := next.rebuilt - first.rebuilt + next.reused - first.reused
			if controlFirst != 2 {
				t.Fatalf("initial row-view update visited %d boundaries, want 2", controlFirst)
			}
			noErrors(t, control)
			control.Close()

			v := &observableBenchmarkTree{count: size}
			h := NewHeadless(v, opts)
			defer h.Close()
			first = pathCountsOf(h)
			visits := func() (build, life int) {
				h.do(func() { build, life = h.w.componentCacheVisits, h.w.componentLifeVisits })
				return
			}
			boundaries := 0
			h.do(func() {
				for _, record := range h.w.views[v].comps {
					if record.build != nil {
						boundaries++
					}
				}
			})
			if boundaries != 1 {
				t.Fatalf("%d pointer components became independent boundaries, want just row 5", boundaries)
			}
			build0, life0 := visits()
			// Initial placement publishes the viewport and range. The first
			// update must still take the direct path to the single reading row.
			h.do(func() { v.tick.Set(1) })
			before := pathCountsOf(h)
			build1, life1 := visits()
			localFirst := before.rebuilt - first.rebuilt + before.reused - first.reused
			if localFirst != 2 || localFirst > controlFirst {
				t.Errorf("first update visited %d boundaries, row views visited %d", localFirst, controlFirst)
			}
			h.do(func() { v.tick.Set(2) })
			after := pathCountsOf(h)
			build2, life2 := visits()
			if build1-build0 != 1 || life1-life0 != 0 || build2-build1 != 1 || life2-life1 != 0 {
				t.Errorf("callback cache visits (build/lifetime): first %d/%d, steady %d/%d",
					build1-build0, life1-life0, build2-build1, life2-life1)
			}
			if after.path-before.path != 1 || after.rebuilt-before.rebuilt != 1 ||
				after.reused-before.reused != 1 || after.renders != before.renders {
				t.Fatalf("boundary visits before %+v, after %+v; want a reused owner and one rebuilt component", before, after)
			}
			t.Logf("first update: boundaries %d, row views %d, component cache visits %d build/%d lifetime; steady: 2 boundaries, %d/%d cache visits",
				localFirst, controlFirst, build1-build0, life1-life0, build2-build1, life2-life1)
			noErrors(t, h)
		})
	}
}

func TestComponentBoundaryFallback(t *testing.T) {
	for _, tc := range []struct {
		name           string
		role           Role
		path, fallback int
	}{
		{"column", RoleGroup, 1, 0},
		{"button", RoleButton, 0, 1},
		{"cell", RoleCell, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var value Value[int]
			row := &boundaryCallback{build: func(cx *Cx) Element {
				return Text(fmt.Sprint(value.Get(cx))).ID("text")
			}}
			root := newView(func(*Cx) Element { return Div().ID("host").Role(tc.role).Child(row) })
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
			defer h.Close()
			h.do(func() { value.Set(2) })
			noErrors(t, h)
			h.do(func() {
				if h.w.componentPaths != tc.path || h.w.componentFallbacks != tc.fallback {
					t.Errorf("paths %d, fallbacks %d", h.w.componentPaths, h.w.componentFallbacks)
				}
				if got := h.w.presented.byID.get("host/text").text; got != "2" {
					t.Errorf("text %q", got)
				}
			})
		})
	}
}

func TestComponentBoundaryKeyedLifetime(t *testing.T) {
	var phase Value[int]
	var first, current *int
	child := &boundaryCallback{build: func(cx *Cx) Element {
		current = KeyedState[int](cx, "saved")
		return Text(fmt.Sprint(*current)).ID("label")
	}}
	parent := &boundaryCallback{build: func(cx *Cx) Element {
		n := phase.Get(cx)
		box := Div().ID("parent")
		if n < 2 {
			box.Child(child)
		}
		if n == 2 {
			box.Child(Text("a").ID("dup"), Text("b").ID("dup"))
		}
		return box
	}}
	v := newView(func(*Cx) Element { return Div().Child(parent) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	first = current
	h.do(func() { phase.Set(1) })
	noErrors(t, h)
	if current != first {
		t.Fatal("local rebuild lost keyed state")
	}
	h.do(func() { phase.Set(2) })
	if len(h.Errors()) != 1 {
		t.Fatalf("failed frame: %v", h.Errors())
	}
	h.do(func() {
		if got := len(h.w.keyed); got != 1 {
			t.Errorf("failed frame retained %d keys", got)
		}
		phase.Set(3)
	})
	h.do(func() {
		if len(h.w.keyed) != 0 || len(h.w.views[v].comps) != 1 {
			t.Errorf("committed removal kept %d keys and %d components", len(h.w.keyed), len(h.w.views[v].comps))
		}
		phase.Set(0)
	})
	if current == first {
		t.Error("new child reused state released on commit")
	}
	if len(h.Errors()) != 1 {
		t.Fatalf("retry: %v", h.Errors())
	}
}

func TestComponentBoundaryRepeatedPointer(t *testing.T) {
	var a, b, shape Value[int]
	shared := &boundaryCallback{build: func(cx *Cx) Element {
		v := &a
		if cx.ID("text") == "second/text" {
			v = &b
		}
		return Text(fmt.Sprint(v.Get(cx))).ID("text")
	}}
	v := newView(func(cx *Cx) Element {
		d := Div().Child(Div().ID("first").Child(shared))
		switch shape.Get(cx) {
		case 0:
			d.Child(Div().ID("second").Child(shared))
		case 1:
			d.Child(Text("x").ID("dup"), Text("y").ID("dup"))
		}
		return d
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	check := func(first, second string) {
		t.Helper()
		h.do(func() {
			for id, want := range map[string]string{"first/text": first, "second/text": second} {
				n := h.w.presented.byID.get(id)
				if want == "" && n != nil || want != "" && (n == nil || n.text != want) {
					t.Errorf("%s: want %q, node %v", id, want, n)
				}
			}
		})
	}
	h.do(func() { a.Set(1) })
	check("1", "0")
	h.do(func() { b.Set(2) })
	check("1", "2")
	noErrors(t, h)
	h.do(func() { shape.Set(1) })
	check("1", "2")
	if len(h.Errors()) != 1 {
		t.Fatalf("bad frame: %v", h.Errors())
	}
	h.do(func() { shape.Set(2) })
	check("1", "")
	h.do(func() { a.Set(3); b.Set(4) })
	check("3", "")
	if len(h.Errors()) != 1 {
		t.Fatalf("retry: %v", h.Errors())
	}
}

func TestComponentBoundaryInheritedInputs(t *testing.T) {
	var value Value[int]
	c := &boundaryCallback{build: func(cx *Cx) Element {
		return Text(fmt.Sprintf("%s %v %.0f %d", cx.ID("text"), cx.LayoutDirection(), cx.WindowSize().Width, value.Get(cx))).ID("text")
	}}
	v := newView(func(*Cx) Element {
		return Div().ID("scope").LayoutDirection(LayoutDirectionRightToLeft).FontSize(19).Disabled(true).Child(c)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: true})
	defer h.Close()
	h.do(func() { value.Set(9) })
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("scope/text")
		want := fmt.Sprintf("scope/text %v 320 9", LayoutDirectionRightToLeft)
		if n == nil || n.text != want || n.ts.size != 19 || !n.disabled {
			t.Errorf("expected disabled 19px text with %q, got %v", want, n)
		}
	})
}

func TestComponentBoundaryFirstReadAndRemoval(t *testing.T) {
	var render, value Value[int]
	mode := 0
	c := &boundaryCallback{build: func(cx *Cx) Element {
		if mode == 1 || mode == 2 {
			return Text(fmt.Sprint(value.Get(cx))).ID("value")
		}
		return Text("plain").ID("value")
	}}
	outer := &boundaryCallback{build: func(*Cx) Element { return Div().Child(c) }}
	v := newView(func(cx *Cx) Element {
		render.Get(cx)
		root := Div()
		if mode != 4 {
			root.Child(outer)
		}
		if mode == 1 {
			root.Child(Text("bad").ID("dup"), Text("bad").ID("dup"))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
	defer h.Close()
	set := func(n int) { h.do(func() { mode = n; render.Set(n) }) }
	check := func(present, hasBoundary bool) {
		t.Helper()
		h.do(func() {
			e := h.w.views[v]
			r, ok := e.comps[c]
			if ok != present || (r.build != nil) != hasBoundary || e.comps[outer].build != nil {
				t.Errorf("mode %d: child present %v, has boundary %v, non-reading parent has boundary %v", mode, ok, r.build != nil, e.comps[outer].build != nil)
			}
		})
	}
	check(true, false)
	set(1)
	if len(h.Errors()) != 1 {
		t.Fatalf("expected the failed frame: %v", h.Errors())
	}
	check(true, false)
	set(2)
	check(true, true)
	set(3)
	check(true, true)
	set(4)
	check(false, false)
	if len(h.Errors()) != 1 {
		t.Fatalf("subsequent frames: %v", h.Errors())
	}
}

// A plain scroller consumes its offset, viewport and range only in place
// (D3500, D3660): writing them leaves its build valid, with or without
// promoted components, while a full read of the same state still goes stale.
func TestComponentBoundaryPlainScrollerGeometry(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		boundaries            int
		fullBefore, fullAfter bool
	}{
		{"place-only", 0, false, false}, {"place-only-boundary", 1, false, false},
		{"full-before", 1, true, false}, {"full-after", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := new(elemState)
			w := &windowRuntime{states: map[string]*elemState{"s": st}, verifyIncremental: true}
			c := &viewBuildCache{safe: true, valueBoundaries: tc.boundaries}
			b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
			if tc.fullBefore {
				b.state("s")
			}
			b.scrollerState("s", 0)
			if tc.fullAfter {
				b.state("s")
			}
			w.register(c)
			st.setViewport(Size{Width: 10, Height: 20})
			st.setLastMaxY(50)
			if want := tc.fullBefore || tc.fullAfter; c.stale != want {
				t.Fatalf("geometry invalidated build = %v, want %v", c.stale, want)
			}
			if !c.stale {
				if !b.verifyNotified(c) {
					t.Fatal("verification rejected a geometry write the build does not consume")
				}
				st.setScrollY(4)
				if c.stale || !b.verifyNotified(c) {
					t.Fatal("offset write invalidated a plain scroller build (D3500)")
				}
			}
		})
	}
}

func TestComponentBoundaryDynamicRowsReleased(t *testing.T) {
	var hide Value[bool]
	var source Value[int]
	rows := make([]int, 200)
	for i := range rows {
		rows[i] = i
	}
	list := &boundaryCallback{build: func(cx *Cx) Element {
		source.Get(cx)
		return List("list", Slice(rows, func(i int) string { return fmt.Sprint(i) }),
			func(_ *Cx, item, _ int) Element { return &badge{text: fmt.Sprint(item)} }).RowHeight(20).Height(80)
	}}
	child := newView(func(*Cx) Element { return Div().ID("host").Column().SizeFull().Child(list) })
	root := newView(func(cx *Cx) Element {
		if hide.Get(cx) {
			return Div()
		}
		return Div().Column().SizeFull().Child(Embed(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if err := h.Scroll("host/list", 1500); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		e := h.w.views[child]
		for _, group := range h.w.componentChildren[e] {
			for c := range group {
				if _, ok := e.comps[c]; !ok {
					t.Error("an unchanged Build output retained a component from a removed row")
				}
			}
		}
		hide.Set(true)
	})
	h.do(func() {
		for build := range h.w.dynamicComponents {
			if build.view == child {
				t.Error("a dynamic component group retained the removed child view")
			}
		}
	})
	noErrors(t, h)
}

func TestComponentBoundaryScrollerFollowsNestedReader(t *testing.T) {
	var hidden Value[bool]
	var label Value[int]
	row := &boundaryCallback{build: func(cx *Cx) Element { return Text(fmt.Sprint(label.Get(cx))).ID("text") }}
	child := newView(func(cx *Cx) Element {
		d := Div().ID("row")
		if !hidden.Get(cx) {
			d.Child(row)
		}
		return d
	})
	root := newView(func(*Cx) Element { return Div().ID("scroll").Column().SizeFull().OverflowYScroll().Child(Embed(child)) })
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 150, verifyIncremental: true})
	defer h.Close()
	check := func(count int) {
		t.Helper()
		h.do(func() {
			c := h.w.views[root].build
			if c.valueBoundaries != count {
				t.Errorf("scroll build has %d promoted components, want %d", c.valueBoundaries, count)
			}
			if c.stale {
				t.Error("scroll build already stale before the geometry write")
				return
			}
			st := h.w.states["scroll"]
			original := st.viewport
			st.setViewport(Size{Width: original.Width + 1, Height: original.Height})
			st.setLastMaxY(st.lastMaxY + 1)
			if c.stale {
				t.Errorf("geometry change with %d promoted components invalidated the scroll build (D3660)", count)
			}
			st.setViewport(original)
			st.setLastMaxY(st.lastMaxY - 1)
		})
	}
	check(1)
	h.do(func() { hidden.Set(true) })
	check(0)
	h.do(func() { hidden.Set(false) })
	check(1)
	noErrors(t, h)
}
