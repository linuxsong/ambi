package ui

import (
	"fmt"
	"strings"
	"testing"
)

// Kept subtrees (ADR-016 §6.1, 2.3c) are not visited: these test the checks
// and the index that stand in for the visit.

func eachVerifyMode(t *testing.T, fn func(t *testing.T, verify bool)) {
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprint("verify=", verify), func(t *testing.T) { fn(t, verify) })
	}
}

func keptViews(h *Headless) (n int) {
	h.do(func() { n = h.w.keptViews })
	return n
}

// expectKept builds a frame that re-renders v and checks that it kept a view.
func expectKept(t *testing.T, h *Headless, v View, fn func()) {
	t.Helper()
	before := keptViews(h)
	update(h, v, fn)
	noErrors(t, h)
	if keptViews(h) == before {
		t.Fatal("the frame kept no view")
	}
}

func TestIncrementalKeptViewsRejectDuplicates(t *testing.T) {
	var ref Ref
	cases := []struct {
		name, want string
		dup        func() Element
	}{
		// An anonymous sibling's child takes the kept root's ID.
		{"root", "duplicate element ID", func() Element { return Div().Child(Div().ID("card")) }},
		{"descendant", "duplicate element ID", func() Element { return Div().Child(Text("new").ID("label")) }},
		{"layer-root", "duplicate element ID", func() Element { return Div().Width(9).Height(9).Child(Anchored(Div().ID("card"))) }},
		{"layer-descendant", "duplicate element ID", func() Element {
			return Div().Width(9).Height(9).Child(Anchored(Text("new").ID("label")))
		}},
		{"ref", "Ref attached to two elements", func() Element { return Button("other", "Other").Ref(&ref).Transition(0) }},
	}
	for _, tc := range cases {
		for _, at := range []struct{ moved, before bool }{{false, false}, {true, false}, {false, true}} {
			moved := at.moved
			t.Run(fmt.Sprintf("%s/moved=%v/before=%v", tc.name, moved, at.before), func(t *testing.T) {
				eachVerifyMode(t, func(t *testing.T, verify bool) {
					ref = Ref{}
					space, duplicate := float32(0), false
					card := newView(func(cx *Cx) Element {
						return Div().ID("card").Column().Child(Button("ok", "OK").Ref(&ref).Transition(0))
					})
					label := newView(func(cx *Cx) Element { return Div().Child(Text("kept").ID("label")) })
					root := newView(func(cx *Cx) Element {
						// Before the kept views, the duplicate goes within
						// the spacer: their indices stay.
						spacer := Div().Height(space)
						if duplicate && at.before {
							spacer.Child(tc.dup())
						}
						d := Div().ID("root").Column().AlignItems(Start).Child(spacer, Embed(card), Embed(label))
						if duplicate && !at.before {
							d.Child(tc.dup())
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)
					expectKept(t, h, root, func() {})
					var old *frame
					h.do(func() { old = h.w.presented })
					// Moving the kept views makes place copy them.
					update(h, root, func() {
						duplicate = true
						if moved {
							space = 20
						}
					})
					errs := h.Errors()
					if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.want) {
						t.Fatalf("duplicate of a kept node was not reported: %v", errs)
					}
					h.do(func() {
						if h.w.presented != old {
							t.Error("the failed frame replaced the presented frame")
						}
					})
					update(h, root, func() { duplicate = false })
					if got := h.Errors(); len(got) != 1 {
						t.Fatalf("the frame after the failure failed: %v", got[1:])
					}
					h.do(func() {
						f := h.w.presented
						if n := f.byID.get("root/card/ok"); n == nil || f.refs[&ref] != n || f.byID.get("root/label") == nil {
							t.Error("the frame after the failure lost kept nodes")
						}
					})
				})
			})
		}
	}
}

// A duplicate of a kept view's element, with a view of the kept view within,
// before the kept view: the view's build is reused there first. The frame
// reports the duplicate, as without keeping.
func TestIncrementalKeptViewsRejectDuplicateBuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		duplicate := false
		shared := newView(func(cx *Cx) Element { return Text("shared") })
		child := newView(func(cx *Cx) Element { return Div().Child(Div().ID("inner").Child(Embed(shared))) })
		count := 0
		root := newView(func(cx *Cx) Element {
			wrapper := Div()
			if duplicate {
				wrapper.Child(Div().ID("inner").Child(Embed(shared)))
			}
			return Div().ID("root").Column().Child(wrapper, Embed(child), Text(fmt.Sprint(count)))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() { count++ })
		update(h, root, func() { count++; duplicate = true })
		if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), `duplicate element ID "root/inner"`) {
			t.Fatalf("the duplicate was not reported: %v", errs)
		}
		update(h, root, func() { count++; duplicate = false })
		if errs := h.Errors(); len(errs) != 1 {
			t.Fatalf("the frame after the failure failed: %v", errs[1:])
		}
	})
}

// A Ref inside a kept subtree survives frames that keep, copy or rebuild
// around it, and a Ref moving between rebuilt elements is no duplicate.
func TestIncrementalKeptViewsCarryRefs(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var kept, moving Ref
		space, target := float32(0), "a"
		card := newView(func(cx *Cx) Element {
			return Div().ID("card").Child(Div().Child(Button("ok", "OK").Ref(&kept).Transition(0)))
		})
		root := newView(func(cx *Cx) Element {
			a, b := Button("a", "A").Transition(0), Button("b", "B").Transition(0)
			switch target {
			case "a":
				a.Ref(&moving)
			case "b":
				b.Ref(&moving)
			}
			return Div().ID("root").Column().AlignItems(Start).Child(Div().Height(space), Embed(card), a, b)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		check := func(movingID string) {
			t.Helper()
			h.do(func() {
				f := h.w.presented
				if n := f.refs[&kept]; n == nil || n != f.byID.get("root/card/ok") {
					t.Error("the kept Ref does not name the frame's node")
				}
				if n := f.refs[&moving]; movingID == "" && n != nil || movingID != "" && (n == nil || n.id != movingID) {
					t.Errorf("the moved Ref names %v, want %q", n, movingID)
				}
			})
		}
		expectKept(t, h, root, func() {})
		check("root/a")
		expectKept(t, h, root, func() { target = "b" })
		check("root/b")
		// The copy of the moved subtree carries the only Ref of the pass.
		expectKept(t, h, root, func() { target, space = "", 20 })
		check("")
		h.do(func() { kept.Focus(&Cx{w: h.w, view: root}) })
		noErrors(t, h)
		if got := h.Focused(); got != "root/card/ok" {
			t.Fatalf("Ref request targeted %q", got)
		}
	})
}

// The index drops the links of rich text the frame removes or rebuilds.
func TestIncrementalKeptViewsDropRichLinks(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		links, label := 2, "a"
		kept := newView(func(cx *Cx) Element { return Text("kept").ID("kept") })
		root := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Child(Embed(kept))
			if links != 0 {
				spans := []TextSpan{Span(label)}
				for range links {
					spans = append(spans, Span(" link").Link(func(cx *Cx) {}))
				}
				d.Child(Rich(spans...).ID("rich"))
			}
			return d
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		has := func(id string) (ok bool) {
			h.do(func() { ok = h.w.presented.byID.get(id) != nil })
			return ok
		}
		expectKept(t, h, root, func() { label = "b" })
		if !has("root/rich/link1") {
			t.Fatal("rebuilt rich text lost its links")
		}
		expectKept(t, h, root, func() { links = 1 })
		if !has("root/rich/link0") || has("root/rich/link1") {
			t.Error("the index kept a removed link")
		}
		expectKept(t, h, root, func() { links = 0 })
		if has("root/rich") || has("root/rich/link0") || !has("root/kept") {
			t.Error("the index kept removed rich text")
		}
	})
}

// A Private node and an image inside kept views: the frame records the
// former and lays out the latter at its current size (ImageData.Update needs
// no Render).
func TestIncrementalKeptViewsPrivateAndImages(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		data := NewImage(liveRepaintPixels(20, 30, 10))
		inner := newView(func(cx *Cx) Element {
			return Div().Child(Image(data).ID("img"), Text("secret").ID("secret").Private())
		})
		outer := newView(func(cx *Cx) Element { return Div().ID("outer").Child(Embed(inner)) })
		count := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Child(Text(fmt.Sprint(count)), Embed(outer))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() { count++ })
		h.do(func() {
			if !h.w.presented.private {
				t.Error("the frame lost a kept Private node")
			}
		})
		h.do(func() { data.Update(liveRepaintPixels(40, 50, 20)) })
		expectKept(t, h, root, func() { count++ })
		h.do(func() {
			f := h.w.presented
			if n := f.byID.get("root/outer/img"); n == nil || n.bounds.Width != 40 || n.bounds.Height != 50 {
				t.Errorf("kept image has stale bounds %+v", n.bounds)
			}
			if !f.private {
				t.Error("the frame lost a kept Private node")
			}
		})
	})
}

func TestIncrementalPathRebuildIgnoresUnrelatedImageResizes(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		tick := 0
		showImage := false
		var mounted *ImageData

		leaf := newView(func(cx *Cx) Element {
			if showImage {
				return Div().ID("leaf").Child(Image(mounted).ID("mounted"))
			}
			return Div().ID("leaf").Child(Text(fmt.Sprintf("leaf-%d", tick)))
		})
		sibling := newView(func(cx *Cx) Element {
			return Div().ID("sibling").Child(Text("static"))
		})
		outerCount := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Child(
				Text(fmt.Sprint(outerCount)),
				Div().Child(Embed(leaf)),
				Embed(sibling),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		// Creating an unmounted ImageData must not bump the global resize epoch.
		epochBeforeNew := imageResizes.Load()
		unrelated := NewImage(liveRepaintPixels(10, 10, 1))
		mounted = NewImage(liveRepaintPixels(20, 30, 2))
		if got := imageResizes.Load(); got != epochBeforeNew {
			t.Fatalf("NewImage bumped imageResizes from %d to %d", epochBeforeNew, got)
		}

		// Resizing an unrelated ImageData increments imageResizes, yet a
		// subtree without images must still use rebuildPath.
		unrelated.Update(liveRepaintPixels(32, 24, 3))
		if got := imageResizes.Load(); got <= epochBeforeNew {
			t.Fatalf("unrelated.Update resize did not bump imageResizes: before=%d after=%d", epochBeforeNew, got)
		}
		expectPath(t, h, func() {
			tick++
			h.w.invalidate(leaf)
			h.w.produceFrame(true)
		}, 1, 1)

		// Mount mounted via rebuildPath, then resize it and verify keepView on
		// root still refreshes the nested image layout because rebuildPath
		// propagated hasImages upward.
		expectPath(t, h, func() {
			showImage = true
			h.w.invalidate(leaf)
			h.w.produceFrame(true)
		}, 1, 1)
		h.do(func() {
			n := h.w.presented.byID.get("root/leaf/mounted")
			if n == nil || n.bounds.Width != 20 || n.bounds.Height != 30 {
				t.Fatalf("initial mounted image bounds = %+v, want 20x30", n)
			}
		})

		h.do(func() { mounted.Update(liveRepaintPixels(44, 56, 4)) })
		expectKept(t, h, root, func() { outerCount++ })
		h.do(func() {
			n := h.w.presented.byID.get("root/leaf/mounted")
			if n == nil || n.bounds.Width != 44 || n.bounds.Height != 56 {
				t.Fatalf("kept mounted image bounds = %+v, want 44x56", n.bounds)
			}
		})
	})
}

// Only the first pass after a commit keeps: a frame that was built but not
// presented (here as for errSkipped) laid out other versions in slots of
// a reusable build.
func TestIncrementalKeptViewsAfterAbandonedFrame(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		other := false
		box := func(w, h float32) Element { return Div().Width(w).Height(h).Child(Div().Width(w / 2).Height(h / 2)) }
		a := newView(func(cx *Cx) Element { return box(40, 40) })
		b := newView(func(cx *Cx) Element { return box(120, 90) })
		root := newView(func(cx *Cx) Element {
			// Both views' anonymous nodes take the same positional slots.
			if other {
				return Div().ID("root").AlignItems(Start).Child(Embed(b))
			}
			return Div().ID("root").AlignItems(Start).Child(Embed(a))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() {})
		size := func() (s Size) {
			h.do(func() {
				r := h.w.presented.byID.get("root")
				s = Size{r.children[0].children[0].bounds.Width, r.children[0].children[0].bounds.Height}
			})
			return s
		}
		want := size()
		h.do(func() {
			other = true
			h.w.invalidate(root)
			if _, err := h.w.buildFrame(); err != nil {
				t.Fatal(err)
			}
			h.w.discardVersions() // not presented
			other = false
			h.w.invalidate(root)
		})
		noErrors(t, h)
		if got := size(); got != want {
			t.Fatalf("the reused view has the abandoned frame's layout: %v, want %v", got, want)
		}
		expectKept(t, h, root, func() {})
		if got := size(); got != want {
			t.Fatalf("kept view lost its layout: %v, want %v", got, want)
		}
	})
}

// A list whose viewport changes builds the frame again: the passes after the
// first share the kept views through the full path.
func TestIncrementalKeptViewsWithRelayout(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		height := float32(60)
		kept := newView(func(cx *Cx) Element { return Div().ID("card").Child(Text("kept").ID("label")) })
		rows := make([]string, 40)
		for i := range rows {
			rows[i] = fmt.Sprint("row", i)
		}
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Embed(kept),
				Div().Height(height).Child(List("list", Slice(rows, func(s string) string { return s }),
					func(cx *Cx, item string, _ int) Element { return Text(item).ID("t") }).RowHeight(20).Grow(1)))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		for _, hgt := range []float32{140, 40, 200} {
			update(h, root, func() { height = hgt })
			noErrors(t, h)
			h.do(func() {
				f := h.w.presented
				last := fmt.Sprint("root/list/row", int(hgt/20)-1, "/t")
				if f.byID.get("root/card/label") == nil || f.byID.get(last) == nil {
					t.Errorf("height %v: missing kept label or row %q", hgt, last)
				}
			})
		}
	})
}

// The inherited index retains dropped nodes only until enough are dropped to
// pay for building it again: here a large subtree with a single ID.
func TestIncrementalKeptViewsBoundIndexRetention(t *testing.T) {
	big := false
	kept := newView(func(cx *Cx) Element { return Text("kept").ID("kept") })
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Embed(kept))
		if big {
			list := Div().ID("big")
			for range 300 {
				list.Child(Text("x"))
			}
			d.Child(list)
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)
	expectKept(t, h, root, func() { big = true })
	expectKept(t, h, root, func() { big = false })
	h.do(func() {
		x := h.w.presented.byID
		for id, o := range x.base {
			if x.get(id) != o {
				t.Errorf("the index retains dropped node %q", id)
			}
		}
	})
}

// The build hierarchy (ADR-016 §6.1, 2.3d): a kept subtree's views are not
// visited, so these test what stands in for the visit.

// A view invalidated, during a pass that kept the subtree containing it, by a
// later view's Render renders in that frame: the pass is built again without
// keeping, as the kept subtree is not the view's new output.
func TestIncrementalKeptViewsRestartOnStale(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		label, poke := "old", false
		grand := newView(func(cx *Cx) Element { return Text(label).ID("label") })
		child := newView(func(cx *Cx) Element { return Div().ID("child").Child(Embed(grand)) })
		sibling := newView(func(cx *Cx) Element {
			if poke {
				poke = false
				label = "new"
				cx.w.invalidate(grand)
			}
			return Text("sibling")
		})
		count := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Text(fmt.Sprint(count)), Embed(child), Embed(sibling))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() { count++ })
		before := keptViews(h)
		h.do(func() {
			poke = true
			count++
			h.w.invalidate(root)
			h.w.invalidate(sibling)
		})
		noErrors(t, h)
		h.do(func() {
			if h.w.keptViews == before {
				t.Error("the fixture kept no view")
			}
			if n := h.w.presented.byID.get("root/child/label"); n == nil || n.text != "new" {
				t.Errorf("the frame shows the kept output of a view rendered during it: %v", n)
			}
			if h.w.views[grand].dirty {
				t.Error("the view invalidated during the frame was not rendered")
			}
		})
	})
}

// A Ref request made during a pass that kept the element with the Ref is
// applied by that frame: the pass is built again, attaching every Ref.
func TestIncrementalKeptViewsRestartOnRefRequest(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var scroll Ref
		poke := false
		card := newView(func(cx *Cx) Element {
			return Div().ID("card").Child(Div().ID("scroll").Ref(&scroll).Column().Width(100).Height(50).OverflowYScroll().
				Child(Div().Height(500).Shrink(0)))
		})
		poker := newView(func(cx *Cx) Element {
			if poke {
				poke = false
				scroll.ScrollTo(cx, 40, ScrollOptions{})
			}
			return Text("poker")
		})
		count := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Text(fmt.Sprint(count)), Embed(card), Embed(poker))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() { count++ })
		before := keptViews(h)
		h.do(func() {
			poke = true
			count++
			h.w.invalidate(root)
			h.w.invalidate(poker)
		})
		noErrors(t, h)
		h.do(func() {
			if h.w.keptViews == before {
				t.Error("the fixture kept no view")
			}
			if n := h.w.presented.byID.get("root/card/scroll"); n == nil || n.scroll.Y != 40 {
				t.Errorf("the frame dropped the Ref request of its pass: %v", n)
			}
		})
	})
}

// A view embedded both within a kept view and elsewhere, before or after it,
// shows its output in both places.
func TestIncrementalKeptViewsEmbeddedTwice(t *testing.T) {
	for _, before := range []bool{false, true} {
		for _, scoped := range []bool{false, true} {
			t.Run(fmt.Sprintf("before=%v/scoped=%v", before, scoped), func(t *testing.T) {
				eachVerifyMode(t, func(t *testing.T, verify bool) {
					label, twice := "a", false
					shared := newView(func(cx *Cx) Element { return Text(label) })
					child := newView(func(cx *Cx) Element {
						d := Div()
						if scoped {
							d.ID("child")
						}
						return d.Child(Text("c"), Embed(shared))
					})
					count := 0
					root := newView(func(cx *Cx) Element {
						// Before the kept view, the view goes within a
						// wrapper: the kept view's index stays.
						wrapper := Div()
						if twice && before {
							wrapper.Child(Embed(shared))
						}
						d := Div().ID("root").Column().Child(Text(fmt.Sprint(count)), wrapper, Embed(child))
						if twice && !before {
							d.Child(Embed(shared))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)
					expectKept(t, h, root, func() { count++ })
					for i := range 4 {
						update(h, root, func() { count++; twice = i%2 == 0 })
						update(h, shared, func() { label += "x" })
						noErrors(t, h)
						h.do(func() {
							n := 0
							var walk func(x *node)
							walk = func(x *node) {
								if x.text == label {
									n++
								}
								for _, c := range x.children {
									walk(c)
								}
							}
							walk(h.w.presented.root)
							if want := map[bool]int{false: 1, true: 2}[twice]; n != want {
								t.Errorf("frame %d: %d nodes show %q, want %d", i, n, label, want)
							}
						})
					}
				})
			})
		}
	}
}

// A build left unfinished by a panic is stale: the builds reused within it
// keep no growing list of containers, and stay reusable.
func TestIncrementalPanicStalesUnfinishedBuilds(t *testing.T) {
	boom := false
	reused := newView(func(cx *Cx) Element { return Button("reused", "Reused") })
	failing := newView(func(cx *Cx) Element {
		if boom {
			panic("boom")
		}
		return Text("failing")
	})
	outer := newView(func(cx *Cx) Element { return Div().ID("outer").Child(Embed(reused), Embed(failing)) })
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(outer)) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)
	var before *viewBuildCache
	h.do(func() { before = h.w.views[reused].build })
	for range 5 {
		update(h, outer, func() { boom = true; h.w.invalidate(failing) })
	}
	failed := len(h.Errors())
	if failed == 0 {
		t.Fatal("fixture did not fail")
	}
	h.do(func() {
		if h.w.views[reused].build != nil {
			t.Errorf("expected failed frame resetBuildCaches to clear reused build, got %p", h.w.views[reused].build)
		}
		for _, o := range append([]*viewBuildCache{before.outer}, before.more...) {
			if o != nil && !o.stale && h.w.views[o.view].build != o {
				t.Errorf("a reused build is held by a build that was never installed")
			}
		}
		if len(before.more) > 1 {
			t.Errorf("a reused build kept %d more containers", len(before.more))
		}
	})
	update(h, outer, func() { boom = false; h.w.invalidate(failing) })
	if errs := h.Errors(); len(errs) != failed {
		t.Fatal(errs[failed:])
	}
}

// The views and states within a kept subtree live on unvisited, and leave
// with the build holding them; an unsafe build's states leave with it.
func TestIncrementalKeptViewsLiveness(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		showGrand, showField := true, true
		text := ""
		grand := newView(func(cx *Cx) Element { return Button("hover", "Hover") })
		field := newView(func(cx *Cx) Element { return TextField("field", text).OnChange(func(_ *Cx, s string) { text = s }) })
		child := newView(func(cx *Cx) Element {
			d := Div().ID("child")
			if showGrand {
				d.Child(Embed(grand))
			}
			return d
		})
		count := 0
		root := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Child(Text(fmt.Sprint(count)), Embed(child))
			if showField {
				d.Child(Embed(field))
			}
			return d
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		if err := h.Hover("root/child/hover"); err != nil {
			t.Fatal(err)
		}
		// The hover frame repaints: the next full frame builds again.
		update(h, root, func() { count++ })
		for range 3 {
			expectKept(t, h, root, func() { count++ })
		}
		h.do(func() {
			if h.w.views[grand] == nil || h.w.states["root/child/hover"] == nil || !h.w.states["root/child/hover"].hovered {
				t.Error("a view or state within a kept subtree was released")
			}
			if h.w.states["root/field"] == nil {
				t.Error("an unsafe build's state was released")
			}
		})
		update(h, child, func() { showGrand = false })
		noErrors(t, h)
		h.do(func() {
			if h.w.views[grand] != nil || h.w.states["root/child/hover"] != nil {
				t.Error("a view and its state that left the window survived")
			}
		})
		update(h, root, func() { showField = false })
		noErrors(t, h)
		h.do(func() {
			if h.w.views[field] != nil || h.w.states["root/field"] != nil {
				t.Error("an unsafe view and its state that left the window survived")
			}
		})
	})
}

// A kept view whose output is a view's: place copies the moved subtree, and
// both builds' roots follow, so the inner one stays reusable.
func TestIncrementalKeptViewsMoveNestedRoots(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		space := float32(0)
		inner := newView(func(cx *Cx) Element { return Div().ID("box").Child(Text("inner").ID("label")) })
		outer := newView(func(cx *Cx) Element { return Embed(inner) })
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().AlignItems(Start).Child(Div().Height(space), Embed(outer))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		expectKept(t, h, root, func() { space = 20 })
		var c *viewBuildCache
		h.do(func() {
			c = h.w.views[inner].build
			if n := h.w.presented.byID.get("root/box"); c.root != n || h.w.views[outer].build.root != n {
				t.Error("the builds' roots are not the moved subtree's")
			}
		})
		update(h, outer, func() {})
		noErrors(t, h)
		h.do(func() {
			if h.w.views[inner].build != c {
				t.Error("the view within a moved kept view was built again")
			}
		})
	})
}
