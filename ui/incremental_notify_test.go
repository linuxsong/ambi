package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestStateFieldReaders(t *testing.T) {
	st := new(elemState)
	w := &windowRuntime{states: map[string]*elemState{"target": st}, verifyIncremental: true}
	unused := &viewBuildCache{safe: true}
	hover := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{unused}}
	b.readState("target", 0)
	w.register(unused)
	st.setHovered(true)
	if unused.stale || !st.hasReader() || !b.verifyNotified(unused) {
		t.Fatal("a read without consumed fields lost liveness or was invalidated")
	}
	b.viewBuilds[0] = hover
	b.readState("target", stateHover)
	st.setPressed(true)
	w.register(hover)
	if hover.stale || !b.verifyNotified(hover) {
		t.Fatal("an unrelated write between reading and registration invalidated the build")
	}
	st.setScrollY(12)
	if hover.stale || unused.stale || !b.verifyNotified(hover) {
		t.Fatal("an unrelated write invalidated one of the registered builds")
	}
	st.setHovered(false)
	if !hover.stale || st.hasReader() || !unused.stale {
		t.Fatal("a write to a consumed field did not invalidate all registered readers")
	}
}

func TestStateReadChangesBackBeforeRegistration(t *testing.T) {
	st := new(elemState)
	w := &windowRuntime{states: map[string]*elemState{"target": st}}
	c := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
	b.readState("target", stateHover)
	st.setHovered(true)
	st.setHovered(false)
	st.setPressed(true)
	w.register(c)
	if !c.stale || st.hasReader() {
		t.Fatal("register missed a consumed change that was reversed")
	}
}

func TestIncrementalNotifySubscriptions(t *testing.T) {
	w := &windowRuntime{states: map[string]*elemState{}}
	build := func(outer *viewBuildCache, ids ...string) *viewBuildCache {
		c := &viewBuildCache{safe: true, outer: outer}
		b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
		for _, id := range ids {
			b.state(id)
		}
		w.register(c)
		return c
	}
	root := build(nil, "a")
	first, second := build(root, "a", "b", "a"), build(nil, "b")
	a, bst := w.states["a"], w.states["b"]
	if a.reader != root || len(a.readers.views) != 1 || a.readers.views[0].build != first || bst.reader != first {
		t.Fatal("finished builds did not subscribe once to each state they read")
	}
	first.markStale()
	if root.stale || !slices.Equal(root.inner, []*viewBuildCache{first}) || a.reader != root || len(a.readers.views) != 0 ||
		bst.reader != nil || second.stale {
		t.Fatal("a stale build stayed subscribed or was not listed in its container")
	}
	bst.setHovered(true)
	if !second.stale || len(bst.readers.views) != 0 {
		t.Fatal("a change did not mark the remaining reader")
	}

	// A state changed after the build read it makes the build stale at once.
	c := &viewBuildCache{safe: true}
	b := &builder{w: w, viewBuilds: []*viewBuildCache{c}}
	b.state("c").setPressed(true)
	w.register(c)
	if !c.stale || w.states["c"].reader != nil {
		t.Fatal("a build that read a state before it changed was registered")
	}

	// A build reused in a second live container notifies both.
	inner, o1, o2 := &viewBuildCache{}, &viewBuildCache{}, &viewBuildCache{}
	w.linkOuter(inner, o1)
	w.linkOuter(inner, o2)
	w.linkOuter(inner, o2)
	if inner.outer != o1 || len(inner.more) != 1 {
		t.Fatal("a second container was not kept once")
	}
	inner.markStale()
	if !slices.Equal(o1.inner, []*viewBuildCache{inner}) || !slices.Equal(o2.inner, []*viewBuildCache{inner}) {
		t.Fatal("a stale build was not listed in every container")
	}

	// A build notifies its containers when it stops being current only, and
	// a stale container is not notified.
	top := &viewBuildCache{}
	mid := &viewBuildCache{outer: top}
	leaf1, leaf2 := &viewBuildCache{outer: mid}, &viewBuildCache{outer: mid}
	leaf1.markStale()
	leaf2.markStale()
	mid.markStale()
	if !slices.Equal(mid.inner, []*viewBuildCache{leaf1, leaf2}) || !slices.Equal(top.inner, []*viewBuildCache{mid}) {
		t.Fatalf("builds within were listed as %v and %v", mid.inner, top.inner)
	}
	gone := &viewBuildCache{outer: mid}
	gone.markStale()
	if len(mid.inner) != 2 {
		t.Fatal("a stale container listed a build within it")
	}
}

func TestIncrementalNotifyVerifyCatchesDirectWrite(t *testing.T) {
	setup := func(t *testing.T, target func() *DivElement) *Headless {
		child := newView(func(cx *Cx) Element {
			return target().ID("target").Size(20).Background(Black).HoverStyle(func(s *Style) { s.Background(White) })
		})
		root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child), Text("sibling")) })
		h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		return h
	}
	write := func(h *Headless, hovered bool) error {
		errs := len(h.Errors())
		h.do(func() {
			h.w.states["root/target"].hovered = hovered // bypasses setHovered
			h.w.markDirty()
		})
		if all := h.Errors(); len(all) > errs {
			return all[len(all)-1]
		}
		return nil
	}
	// A Canvas consumes its whole state in the build: the version check
	// names the write.
	t.Run("build reader", func(t *testing.T) {
		h := setup(t, func() *DivElement { return Canvas(func(*Painter) {}) })
		if err := write(h, true); err == nil || !strings.Contains(err.Error(), "without its setter") {
			t.Fatalf("verification did not report a write without its setter: %v", err)
		}
	})
	// A plain Div's hover style is a style read (ADR-095): the reference
	// build resolves the written state, which the reused build missed.
	for _, hovered := range []bool{true, false} {
		t.Run(fmt.Sprint("style reader hovered=", hovered), func(t *testing.T) {
			h := setup(t, Div)
			if !hovered {
				if err := h.Hover("root/target"); err != nil {
					t.Fatal(err)
				}
				h.do(func() { h.w.markDirty() })
				noErrors(t, h)
				var reader bool
				h.do(func() {
					p := h.w.presented
					n := p.byID.get("root/target")
					reader = n.styleReads != 0 && p.effectiveStyle(n).bg == White
				})
				if !reader {
					t.Fatal("the hovered target is not a style reader painted hovered")
				}
			}
			err := write(h, hovered)
			if err == nil {
				t.Fatal("verification missed a state style write without its setter")
			}
			if msg := err.Error(); !strings.Contains(msg, `"state style:root/target"`) && !strings.Contains(msg, "id:root/target.style") {
				t.Fatalf("the error does not point at the target's state style: %v", err)
			}
		})
	}
}

func TestIncrementalNotifyDuringOwnRender(t *testing.T) {
	renders := 0
	child := newView(func(cx *Cx) Element {
		renders++
		if renders == 1 {
			cx.Notify() // render again at the next frame
		}
		return Text("child")
	})
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child)) })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Settle()
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("a view invalidated by its own Render rendered %d times, want 2", renders)
	}
}

func TestIncrementalNotifyNilOutputView(t *testing.T) {
	renders := 0
	child := newView(func(cx *Cx) Element { renders++; return nil })
	root := newView(func(cx *Cx) Element { return Div().ID("root").Child(Embed(child), Text("sibling")) })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := renders
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	if renders == before {
		t.Fatal("a view containing a view without output was reused")
	}
}

func TestIncrementalNotifyRefFocusDuringBuild(t *testing.T) {
	var ref Ref
	show := false
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Div().ID("a").Focusable().Size(20).Background(Black).
			FocusStyle(func(s *Style) { s.Background(White) }))
		if show {
			d.Child(Div().ID("b").Focusable().Size(20).Ref(&ref))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Focus("root/a")
	noErrors(t, h)
	// Building b moves focus away from a, which the same build read.
	h.do(func() {
		show = true
		h.w.invalidate(root)
		ref.Focus(&Cx{w: h.w, view: root})
	})
	noErrors(t, h)
	if h.Focused() != "root/b" {
		t.Fatalf("focus = %q, want root/b", h.Focused())
	}
	h.do(func() { h.w.markDirty() })
	noErrors(t, h)
	h.do(func() {
		p := h.w.presented
		if bg := p.effectiveStyle(p.byID.get("root/a")).bg; bg != Black {
			t.Errorf("unfocused element kept its focus style: %v", bg)
		}
	})
}

func TestIncrementalNotifyFailedBuildsAreDropped(t *testing.T) {
	fail := false
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").HoverStyle(func(s *Style) { s.Background(White) }).Child(Div().ID("dup"))
		if fail {
			d.Child(Div().ID("dup"))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{})
	defer h.Close()
	noErrors(t, h)
	h.do(func() { fail = true; h.w.invalidate(root) })
	for range 5 {
		h.do(func() { h.w.markDirty() })
	}
	if len(h.Errors()) == 0 {
		t.Fatal("fixture did not fail")
	}
	h.do(func() {
		st := h.w.states["root"]
		if c := h.w.views[root].build; st.reader != nil && st.reader != c || st.readers != nil && len(st.readers.views) != 0 {
			t.Error("a build of a failed frame subscribed to state")
		}
	})
}
