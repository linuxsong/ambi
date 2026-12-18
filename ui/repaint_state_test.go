package ui

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

func assertStateRepaint(t *testing.T, h *Headless, want bool) {
	t.Helper()
	noErrors(t, h)
	var got bool
	var overrides, targets int
	h.do(func() {
		f := h.w.presented
		got, overrides, targets = f.repainted, len(f.paintOverrides), len(f.colorTargets)
	})
	if got != want {
		t.Errorf("repainted = %v, want %v", got, want)
	}
	if overrides > 64 || targets > 64 {
		t.Errorf("unbounded paint state: overrides=%d targets=%d", overrides, targets)
	}
}

func TestStateRepaintStyleClassification(t *testing.T) {
	for _, tc := range []struct {
		name  string
		style func(*Style)
		fast  bool
	}{
		{"background", func(s *Style) { s.Background(RGB(0x335577)) }, true},
		{"border-color", func(s *Style) { s.BorderColor(RGB(0x335577)) }, true},
		{"cursor", func(s *Style) { s.Cursor(CursorText) }, true},
		{"text-color", func(s *Style) { s.TextColor(RGB(0x335577)) }, true},
		{"font-size", func(s *Style) { s.FontSize(25) }, false},
		{"border-width", func(s *Style) { s.Border(3, RGB(0x335577)) }, false},
		{"opacity", func(s *Style) { s.Opacity(0.5) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Child(Div().ID("target").Size(80).Background(RGB(0x112233)).Border(1, RGB(0x445566)).
					HoverStyle(func(s *Style) { calls++; tc.style(s) }).Child(Text("child")))
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			renders := h.Renders()
			if err := h.Hover("root/target"); err != nil {
				t.Fatal(err)
			}
			assertStateRepaint(t, h, tc.fast)
			if calls != 1 || h.Renders() != renders {
				t.Fatalf("state refinement or Render ran twice: callbacks=%d renders=%d->%d", calls, renders, h.Renders())
			}
		})
	}
}

// A style reader keeps its build through a state repaint (ADR-095, D3563).
// A node with paint bindings still reads its states while building, so the
// repaint leaves only its innermost build on the rebuild path.
func TestStateRepaintKeepsContainingBuilds(t *testing.T) {
	for _, reader := range []bool{true, false} {
		t.Run(fmt.Sprintf("reader=%v", reader), func(t *testing.T) {
			testStateRepaintKeepsContainingBuilds(t, reader)
		})
	}
}

func testStateRepaintKeepsContainingBuilds(t *testing.T, reader bool) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var outerValue, innerValue Value[int]
		var border Value[Color]
		inner := &boundaryCallback{build: func(cx *Cx) Element {
			d := Div().ID("target").Size(80).Background(RGB(0x112233)).
				HoverStyle(func(s *Style) { s.Background(RGB(0x335577)) }).
				Child(Text(fmt.Sprint(innerValue.Get(cx))).ID("label"))
			if !reader {
				d.BorderColorFrom(&border)
			}
			return d
		}}
		outer := &boundaryCallback{build: func(cx *Cx) Element {
			outerValue.Get(cx)
			return inner
		}}
		root := newView(func(*Cx) Element { return Div().Child(outer) })
		h := NewHeadless(root, HeadlessOptions{verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)

		var ownerBuild, outerBuild, innerBuild *viewBuildCache
		var initial *frame
		h.do(func() {
			e := h.w.views[root]
			ownerBuild, outerBuild, innerBuild = e.build, e.comps[outer].build, e.comps[inner].build
			initial = h.w.presented
		})
		if err := h.Hover("target"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		h.do(func() {
			e := h.w.views[root]
			if e.build != ownerBuild || ownerBuild.stale || e.comps[outer].build != outerBuild || outerBuild.stale {
				t.Error("repaint invalidated a containing build")
			}
			if reader && innerBuild.stale {
				t.Error("repaint invalidated a style reader's build")
			}
			if !reader && (!innerBuild.stale || !slices.Equal(outerBuild.inner, []*viewBuildCache{innerBuild})) {
				t.Error("repaint did not leave the innermost build on the rebuild path")
			}
			target := h.w.presented.byID.get("target")
			if initial.byID.get("target").style.bg != RGB(0x112233) || h.w.presented.paintOverrides[target].bg != RGB(0x335577) {
				t.Error("repaint did not preserve the initial node and present the hover color")
			}
		})
		expectPathRenders(t, h, func() { innerValue.Set(1) }, 2, 1, 0)
		h.do(func() {
			f := h.w.presented
			if f.byID.get("target/label").text != "1" || f.byID.get("target").style.bg != RGB(0x335577) {
				t.Error("rebuilding the innermost component lost the new label or hover color")
			}
		})
	})
}

func TestStateRepaintSameStyleKeepsBuild(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("static").Size(40).Background(RGB(0x112233)),
				Div().ID("target").Size(80).Background(RGB(0x112233)).HoverStyle(func(s *Style) { s.Background(RGB(0x112233)) }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		var before *viewBuildCache
		var beforeGen uint64
		h.do(func() {
			before = h.w.views[root].build
			beforeGen = h.w.gen
		})
		if err := h.Hover("root/static"); err != nil {
			t.Fatal(err)
		}
		h.do(func() {
			if h.w.gen != beforeGen || h.w.needsFrame || len(h.w.styleDirty) != 0 {
				t.Fatalf("hovering static Div produced frame or dirtied state: gen %d->%d needsFrame=%v styleDirty=%v",
					beforeGen, h.w.gen, h.w.needsFrame, h.w.styleDirty)
			}
		})
		if err := h.Hover("root/target"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		h.do(func() {
			st := h.w.states["root/target"]
			if h.w.views[root].build != before || before.stale || !st.hovered || !st.hasReader() {
				t.Error("a hover with the built style changed the cached build or lost its live state")
			}
		})
	})
}

func TestStateRepaintPressedAndFullInvalidation(t *testing.T) {
	label, private, modal := "before", false, false
	activeCalls := 0
	button := newView(func(cx *Cx) Element {
		return Button("button", "Button").Transition(0).ActiveStyle(func(s *Style) {
			activeCalls++
			s.Background(RGB(0xaabbcc))
		})
	})
	text := newView(func(cx *Cx) Element { return Text(label).ID("label") })
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Embed(button), Embed(text))
		if private {
			d.Private()
		}
		if modal {
			d.Child(Div().ID("modal").Modal().Child(Button("close", "Close")))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	h.do(func() { h.w.state("root/button").setPressed(true); h.w.markPaintState("root/button") })
	assertStateRepaint(t, h, true)
	if activeCalls != 1 {
		t.Fatalf("active callback called %d times", activeCalls)
	}
	// A full frame must rebuild the hovered view from current state, not from
	// its pre-repaint cache, even when only an unrelated label was invalidated.
	update(h, text, func() { label = "after" })
	assertStateRepaint(t, h, false)
	for _, mutate := range []func(){func() { private = true }, func() { modal = true }, func() { modal = false }} {
		h.do(func() {
			mutate()
			h.w.state("root/button").setPressed(!h.w.state("root/button").pressed)
			h.w.markPaintState("root/button")
			(&Cx{w: h.w, view: root}).Notify()
		})
		assertStateRepaint(t, h, false)
	}
}

func TestStateRepaintInheritedFontAndScroll(t *testing.T) {
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("ancestor").HoverStyle(func(s *Style) { s.FontSize(27) }).Child(Text("inherited").ID("text")),
			Div().ID("scroll").Column().Width(160).Height(80).OverflowYScroll().Child(
				Button("button", "Button").Transition(0), Text("content").Height(200).Shrink(0)))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	if err := h.Hover("root/ancestor/text"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, false)
	h.do(func() {
		if h.w.presented.byID.get("root/ancestor/text").ts.size != 27 {
			t.Error("ancestor font did not reach its child")
		}
	})
	var layouts int
	h.do(func() { layouts = h.w.layouts })
	if err := h.Hover("root/scroll/button"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		// Leaving the ancestor changes its height; that full frame can move
		// the button under the pointer and then schedule a hover-only frame.
		if h.w.layouts <= layouts || h.w.presented.byID.get("root/ancestor/text").ts.size == 27 {
			t.Error("leaving the ancestor did not rebuild inherited font geometry")
		}
		layouts = h.w.layouts
	})
	if err := h.Scroll("root/scroll", 25); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		// Scrolling moves the button away from the pointer. The full frame
		// can legitimately schedule a second, color-only hover-leave frame.
		if h.w.layouts <= layouts || h.w.presented.byID.get("root/scroll").scroll.Y != 25 {
			t.Error("scroll did not build updated layout and scroll geometry")
		}
	})
}

func TestStateRepaintTransitionInterruptEndAndRebuild(t *testing.T) {
	label, show := "before", true
	buttons := newView(func(cx *Cx) Element {
		d := Div().ID("buttons").Row().Child(Button("a", "A"))
		if show {
			d.Child(Button("b", "B"))
		}
		return d
	})
	text := newView(func(cx *Cx) Element { return Text(label).ID("label") })
	root := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(Embed(buttons), Embed(text)) })
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, id := range []string{"root/buttons/a", "root/buttons/b", "root/buttons/a"} {
		if err := h.Hover(id); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		if !h.Animating() {
			t.Fatal("default color transition did not start")
		}
		h.Advance(40 * time.Millisecond)
		assertStateRepaint(t, h, true)
	}
	h.Advance(200 * time.Millisecond)
	assertStateRepaint(t, h, true)
	h.do(func() {
		if len(h.w.presented.colorTargets) != 0 {
			t.Error("finished color transitions retained active targets")
		}
	})
	update(h, text, func() { label = "after" })
	assertStateRepaint(t, h, false)
	if err := h.Hover("root/buttons/b"); err != nil {
		t.Fatal(err)
	}
	h.Advance(24 * time.Millisecond)
	update(h, buttons, func() { show = false })
	assertStateRepaint(t, h, false)
	h.Advance(200 * time.Millisecond)
	noErrors(t, h)
}

func TestStateRepaintOverrideLimitFallsBack(t *testing.T) {
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column()
		for i := range 70 {
			d.Child(Div().ID(fmt.Sprint(i)).Height(2).Background(RGB(0x112233)).HoverStyle(func(s *Style) { s.Background(RGB(0xaabbcc)) }))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		for i := range 70 {
			id := fmt.Sprint("root/", i)
			h.w.state(id).setHovered(true)
			h.w.markPaintState(id)
		}
	})
	assertStateRepaint(t, h, false)
}

func TestStateRepaintListCallbacksAndHoverBaseline(t *testing.T) {
	keyCalls, rowCalls, hoverCalls := 0, 0, 0
	items := make([]int, 30)
	for i := range items {
		items[i] = i
	}
	root := newView(func(cx *Cx) Element {
		model := Slice(items, func(i int) string { keyCalls++; return fmt.Sprint(i) })
		return Div().ID("root").Column().Child(Spinner(),
			List("list", model, func(cx *Cx, item, index int) Element {
				rowCalls++
				return Button("button", fmt.Sprint(item)).Transition(0).HoverStyle(func(s *Style) {
					hoverCalls++
					s.Background(RGB(0x335577))
				})
			}).RowHeight(32).Height(120))
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	keys, rows := keyCalls, rowCalls
	if err := h.Hover("root/list/0/button"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	if keyCalls != keys || rowCalls != rows || hoverCalls != 1 {
		t.Fatalf("verified list hover reran application callbacks: keys %d->%d rows %d->%d hover=%d", keys, keyCalls, rows, rowCalls, hoverCalls)
	}
	// Make a full-build oracle baseline whose hovered style callback is
	// present. Leaving it must replace that group with an empty group, which
	// must remain empty during the following indicator-only repaint.
	h.do(func() { h.w.markDirty() })
	assertStateRepaint(t, h, false)
	keys, rows, calls := keyCalls, rowCalls, hoverCalls
	var before repaintFrameSnapshot
	h.do(func() { before = snapshotRepaintFrame(h.w.presented) })
	h.LeaveWindow()
	assertStateRepaint(t, h, true)
	h.Advance(100 * time.Millisecond)
	assertStateRepaint(t, h, true)
	if keyCalls != keys || rowCalls != rows || hoverCalls != calls {
		t.Fatalf("repaint replayed application callbacks: keys %d->%d rows %d->%d hover %d->%d", keys, keyCalls, rows, rowCalls, calls, hoverCalls)
	}
	h.do(func() { assertRepaintSnapshot(t, before) })
}

type repaintNodeSnapshot struct {
	up       *nodeSlot
	children []*node
	sub      [2]subtreeFlags
	style    Style
	text     textStyle
	frame    nodeFrame
}

type repaintFrameSnapshot struct {
	original *frame
	copy     frame
	semantic []byte
	nodes    map[*node]repaintNodeSnapshot
}

func snapshotRepaintFrame(f *frame) repaintFrameSnapshot {
	s := repaintFrameSnapshot{original: f, copy: *f, nodes: map[*node]repaintNodeSnapshot{}}
	s.copy.scene = f.scene.Clone()
	s.copy.byID.base, s.copy.byID.over = maps.Clone(f.byID.base), maps.Clone(f.byID.over)
	s.copy.refs = maps.Clone(f.refs)
	s.copy.paintOverrides, s.copy.colorTargets = maps.Clone(f.paintOverrides), maps.Clone(f.colorTargets)
	s.copy.paintTextColors, s.copy.textColorLayers = maps.Clone(f.paintTextColors), maps.Clone(f.textColorLayers)
	s.copy.paintLiveSources = slices.Clone(f.paintLiveSources)
	s.semantic, _ = json.Marshal(f.sem)
	// Paint-only layers and hidden nodes are not necessarily in the hit
	// order, but their cached state is still part of the retained frame.
	nodes := []*node{f.root}
	for len(nodes) != 0 {
		n := nodes[len(nodes)-1]
		nodes = append(nodes[:len(nodes)-1], n.children...)
		nf := n.nodeFrame
		nf.hits = slices.Clone(nf.hits)
		if nf.para != nil {
			para := *nf.para
			para.Lines = slices.Clone(para.Lines)
			for i := range para.Lines {
				para.Lines[i].Glyphs = slices.Clone(para.Lines[i].Glyphs)
			}
			nf.para = &para
		}
		s.nodes[n] = repaintNodeSnapshot{n.up, slices.Clone(n.children), [2]subtreeFlags{n.sub, n.below}, n.style, n.ts, nf}
	}
	return s
}

func sameSnapshotMap[K, V comparable](a, b map[K]V) bool {
	return (a == nil) == (b == nil) && maps.Equal(a, b)
}

func sameSnapshotSlice[E comparable](a, b []E) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

func sameNodeIndex(a, b nodeIndex) bool {
	return a.n == b.n && a.dropped == b.dropped &&
		sameSnapshotMap(a.base, b.base) && sameSnapshotMap(a.over, b.over)
}

func assertRepaintSnapshot(t *testing.T, s repaintFrameSnapshot) {
	t.Helper()
	f := s.original
	if err := compareFrames(f, &s.copy); err != nil {
		t.Error(err)
	}
	sem, _ := json.Marshal(f.sem)
	if !slices.Equal(sem, s.semantic) || !sameSnapshotMap(f.paintOverrides, s.copy.paintOverrides) ||
		!sameSnapshotMap(f.colorTargets, s.copy.colorTargets) || !sameNodeIndex(f.byID, s.copy.byID) ||
		!sameSnapshotMap(f.paintTextColors, s.copy.paintTextColors) || !sameSnapshotMap(f.textColorLayers, s.copy.textColorLayers) ||
		!sameSnapshotMap(f.refs, s.copy.refs) || !slices.Equal(f.paintLiveSources, s.copy.paintLiveSources) {
		t.Error("later frames changed a retained frame's semantic/index/paint state")
	}
	for n, want := range s.nodes {
		got := repaintNodeSnapshot{n.up, n.children, [2]subtreeFlags{n.sub, n.below}, n.style, n.ts, n.nodeFrame}
		if got.up != want.up || !sameSnapshotSlice(got.children, want.children) || got.sub != want.sub ||
			got.style != want.style || got.text != want.text || !reflect.DeepEqual(got.frame, want.frame) {
			t.Errorf("later frames mutated retained node %q", n.id)
		}
	}
}

func TestStateRepaintFailureKeepsPresentedFrame(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("target").Size(80).HoverStyle(func(s *Style) { panic("failed style") })
	})
	h := NewHeadless(v, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var before *frame
	var generation uint64
	h.do(func() { before, generation = h.w.presented, h.w.gen })
	_ = h.Hover("target")
	h.do(func() {
		if h.w.presented != before || h.w.gen != generation+1 {
			t.Error("failed repaint replaced the frame or reused its generation")
		}
	})
	if len(h.Errors()) == 0 {
		t.Fatal("failed state callback did not report its error")
	}
}

func TestStateRepaintInputIsNotAnimationOnly(t *testing.T) {
	w := &windowRuntime{animOnly: true, needsFrame: true, repaint: true}
	w.markPaintState("button")
	if w.animOnly || !w.paintOnly || w.repaint || !w.needsFrame {
		t.Fatal("input was classified as an ignorable animation frame")
	}
}

func TestStateRepaintCumulativeCapacityBoundary(t *testing.T) {
	const total = maxPaintOverrides + 1
	root := newView(func(*Cx) Element {
		d := Div().ID("root").Row()
		for i := range total {
			d.Child(Div().ID(fmt.Sprintf("d%d", i)).Size(10).Transition(0).HoverStyle(func(s *Style) {
				s.Background(RGB(0x445566))
			}))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	markHoveredRange := func(from, to int) {
		h.do(func() {
			for i := from; i < to; i++ {
				id := fmt.Sprintf("root/d%d", i)
				h.w.state(id).setHovered(true)
				h.w.markPaintState(id)
			}
		})
	}

	markHoveredRange(0, 35)
	assertStateRepaint(t, h, true)
	h.do(func() {
		if got := len(h.w.presented.paintOverrides); got != 35 {
			t.Fatalf("paintOverrides after frame 1 = %d, want 35", got)
		}
	})

	markHoveredRange(35, maxPaintOverrides)
	assertStateRepaint(t, h, true)
	h.do(func() {
		if got := len(h.w.presented.paintOverrides); got != maxPaintOverrides {
			t.Fatalf("paintOverrides at cap = %d, want %d", got, maxPaintOverrides)
		}
	})

	// 65th cumulative override pushes paintOverrides past maxPaintOverrides -> full rebuild fallback.
	markHoveredRange(maxPaintOverrides, total)
	assertStateRepaint(t, h, false)
	h.do(func() {
		if got := len(h.w.presented.paintOverrides); got != 0 {
			t.Fatalf("paintOverrides after fallback rebuild = %d, want 0", got)
		}
	})
}
