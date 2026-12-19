package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestCompareIncrementalFrames(t *testing.T) {
	fixture := func() *frame {
		root := &node{nodeBuild: &nodeBuild{}, nodeFrame: nodeFrame{bounds: Rect{0, 0, 200, 100}}}
		item := &node{nodeBuild: &nodeBuild{id: "root/item"}, nodeFrame: nodeFrame{bounds: Rect{1, 2, 30, 40}, clip: Rect{0, 0, 200, 100}}}
		anonymous := &node{nodeBuild: &nodeBuild{}, nodeFrame: nodeFrame{bounds: Rect{3, 4, 10, 10}, clip: item.clip}}
		other := &node{nodeBuild: &nodeBuild{id: "root/other"}, nodeFrame: nodeFrame{bounds: Rect{50, 2, 30, 40}, clip: item.clip}}
		root.children, item.children = []*node{item, other}, []*node{anonymous}
		item.focusable, other.focusable = true, true
		linkTestTree(root)
		gmSrc := image.NewAlpha(image.Rect(0, 0, 2, 2))
		gmSrc.Pix[0] = 128
		f := &frame{
			root: root, byID: nodeIndex{base: map[string]*node{item.id: item, other.id: other}},
			semHash: 12, axHash: 34,
			scene: &scene.Scene{
				Glyphs:    []scene.Glyph{{X: 1, Y: 2}},
				GradMasks: []scene.GradMask{{X: 4, Y: 5, Src: gmSrc, Key: 9, T0: 0.25, GX: 0.1, Opacity: 1, C0: scene.Color{R: 1, A: 1}}},
				Cmds:      []scene.Cmd{{Kind: scene.CmdGlyphs, End: 1}},
			},
		}
		f.summarize(root, nil)
		return f
	}
	if err := compareFrames(fixture(), fixture()); err != nil {
		t.Fatalf("identical independent frames: %v", err)
	}
	for _, tc := range []struct {
		name, path string
		change     func(*frame)
	}{
		{"bounds", "id:root/item.bounds.X", func(f *frame) { f.byID.get("root/item").bounds.X = math.Nextafter32(1, 2) }},
		{"anonymous clip", "id:root/item/#0.clip.Y", func(f *frame) { f.root.children[0].children[0].clip.Y = math.SmallestNonzeroFloat32 }},
		{"hidden", "id:root/item.hidden", func(f *frame) { f.byID.get("root/item").hidden = true }},
		{"glyph", "window.scene.Glyphs[0].X", func(f *frame) { f.scene.Glyphs[0].X = math.Nextafter32(1, 2) }},
		{"gradMask T0", "window.scene.GradMasks[0].T0", func(f *frame) { f.scene.GradMasks[0].T0 = 0.5 }},
		{"gradMask pixel", "window.scene.GradMasks[0].Src.Pix[0]", func(f *frame) { f.scene.GradMasks[0].Src.Pix[0] = 129 }},
		{"command", "window.scene.Cmds[0].Kind", func(f *frame) { f.scene.Cmds[0].Kind = scene.CmdQuads }},
		{"semantic hash", "window.semHash", func(f *frame) { f.semHash++ }},
		{"accessibility hash", "window.axHash", func(f *frame) { f.axHash++ }},
		{"summary", "id:root/item.summary", func(f *frame) { f.byID.get("root/item").sub &^= subFocus }},
		{"below", "id:root/item.below", func(f *frame) { f.byID.get("root/item").below |= subFocus }},
		{"extent", "id:root/item/#0.extent.x1", func(f *frame) { f.root.children[0].children[0].extent.x1++ }},
		{"rounded hit", "id:root/item.radii[2]", func(f *frame) { f.byID.get("root/item").style.radii[2] = 7 }},
		{"inner hit", "id:root/item.borderW[3]", func(f *frame) { f.byID.get("root/item").style.borderW[3] = 2 }},
		{"empty hits", "id:root/item.hitsNil", func(f *frame) { f.byID.get("root/item").hits = []Rect{} }},
		{"tab order", "window.focusOrder[0]", func(f *frame) { f.root.children[0], f.root.children[1] = f.root.children[1], f.root.children[0] }},
		{"color unsafe", "window.colorUnsafe", func(f *frame) { f.colorUnsafe = true }},
		{"live sources", "window.paintLiveSources", func(f *frame) {
			f.paintLiveSources = append(f.paintLiveSources, paintLiveSource{n: f.byID.get("root/other")})
		}},
		{"IDs", "window.byID", func(f *frame) { delete(f.byID.base, "root/item") }},
		{"modal", "window.modal", func(f *frame) { f.modal = f.byID.get("root/item") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fixture()
			tc.change(got)
			if err := compareFrames(got, fixture()); err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("got %v, want first differing path %q", err, tc.path)
			}
		})
	}
}

func TestIncrementalVerifyHitOrder(t *testing.T) {
	fixture := func(first, last string) *frame {
		root := &node{nodeBuild: &nodeBuild{}}
		for _, id := range []string{first, last} {
			r := Rect{0, 0, 40, 20}
			root.children = append(root.children, &node{nodeBuild: &nodeBuild{id: id}, nodeFrame: nodeFrame{bounds: r, clip: r}})
		}
		linkTestTree(root)
		f := &frame{root: root}
		f.summarize(root, nil)
		return f
	}
	// Transparent, non-focusable siblings have identical geometry and no
	// scene or focus-order differences. The last sibling wins the hit.
	a, b := fixture("a", "b"), fixture("b", "a")
	if a.hitTest(Point{1, 1}).id != "b" || b.hitTest(Point{1, 1}).id != "a" {
		t.Fatal("expected different hit targets")
	}
	if err := compareFrames(a, b); err == nil || !strings.Contains(err.Error(), "hitOrder") {
		t.Fatalf("missed changed hit order: %v", err)
	}
}

func TestIncrementalVerifyRoundedAnonymousHit(t *testing.T) {
	fixture := func(radius float32) *frame {
		root := &node{nodeBuild: &nodeBuild{id: "root"}}
		r := Rect{0, 0, 40, 20}
		box := &node{nodeBuild: &nodeBuild{}, nodeFrame: nodeFrame{bounds: r, clip: r, zoom: 1}}
		box.style.Radius(radius)
		// "#0" is also a valid local ID, distinct from the anonymous box.
		root.children = []*node{box, {nodeBuild: &nodeBuild{id: "root/#0"}}}
		linkTestTree(root)
		f := &frame{root: root}
		f.summarize(root, nil)
		return f
	}
	a, b := fixture(0), fixture(10)
	if a.hitTest(Point{1, 1}) == nil || b.hitTest(Point{1, 1}) != nil {
		t.Fatal("expected the rounded corner to exclude the hit")
	}
	if err := compareFrames(a, b); err == nil || !strings.Contains(err.Error(), "id:root/#0.radii") {
		t.Fatalf("missed changed anonymous hit contour: %v", err)
	}
}

func TestIncrementalVerifyCulledBinding(t *testing.T) {
	var bg Value[Color]
	bg.Set(RGB(0x123456))
	scale := Derive(func(ReadContext) float32 { return 3 })
	d := Div().PaintStyle(func(at FrameClock, s *Style) {
		s.Background(bg.Get(at)).TextColor(White).ScaleEffect(scale.Get(at))
	})
	root := &node{nodeBuild: &nodeBuild{}}
	child := &node{nodeBuild: &nodeBuild{id: "row", attrs: d.baseRef().sem},
		nodeFrame: nodeFrame{bounds: Rect{10, 110, 20, 20}, zoom: 1}}
	child.style.Transition(time.Second)
	testSlot(child)
	root.children = []*node{child}
	linkTestTree(root)
	sc := &scene.Scene{}
	sc.Reset(100, 100, scene.Color{})
	f := &frame{root: root, scene: sc}
	w := &windowRuntime{app: &App{}, states: map[string]*elemState{"row": {}}, verifyIncremental: true}
	b := &builder{w: w, f: f, scale: 1, th: LightTheme(), groupAlpha: 1, motionStage: &motionStage{}}
	// Simulate an underestimated ink rectangle. Only the dynamic transform
	// reaches the viewport, and only when the state style does not mask it.
	child.ink = child.ownInk(1)
	f.setPaintStateMask(child, sScaleEffect)
	b.checkCulled(sc, root, 0, 1, b.cullRect(sc), 1, nil, false)
	if len(b.errs) != 0 {
		t.Fatalf("ignored state mask: %v", b.errs)
	}
	f.setPaintStateMask(child, 0)
	b.checkCulled(sc, root, 0, 1, b.cullRect(sc), 1, nil, false)
	if len(b.errs) != 1 || !strings.Contains(b.errs[0].Error(), "culled child") {
		t.Fatalf("missed a culled dynamic transform: %v", b.errs)
	}
	if len(sc.Quads) != 0 || len(sc.Cmds) != 0 || f.hasDynTextColors() || f.repainted ||
		len(b.motionStage.anims) != 0 || len(b.motionStage.shared) != 0 || b.paintNeedsRebuild || b.paintMoving || b.uncull ||
		len(w.values.canvases) != 0 || w.rechecking || scale.valid {
		t.Fatal("the uncull probe changed paint, animation or dependency state")
	}
	// Even a transparent child with no primitives must be found when its
	// ink overlaps the clip. Do not trust the binary search result.
	b.errs = nil
	child.attrs = nil
	child.ink = hitExtent{0, 0, 10, 10}
	b.checkCulled(sc, root, 0, 0, b.cullRect(sc), 1, nil, false)
	if len(b.errs) != 1 || !strings.Contains(b.errs[0].Error(), "outside search range") {
		t.Fatalf("missed a truncated search range: %v", b.errs)
	}
}

func TestIncrementalVerificationHasNoSideEffects(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	type snapshot struct {
		calls            [7]int // Render, Build, List key/row, state style, Canvas, decorations
		gen, pass        uint64
		renders, layouts int
		states           map[string]*elemState
		ghosts           int
		animating        bool
		shared           map[string]*sharedLayout
	}
	run := func(verify bool) []snapshot {
		var calls [7]int
		value := "edit me"
		show, wide := true, false
		items := make([]int, 30)
		for i := range items {
			items[i] = i
		}
		v := newView(func(cx *Cx) Element {
			calls[0]++
			root := Div().ID("root").Column().SizeFull().Child(
				&card{id: "component", builds: &calls[1]},
				Button("hover", "Hover").HoverStyle(func(s *Style) { calls[4]++; s.Background(RGB(0x336699)) }),
				Canvas(func(p *Painter) { calls[5]++; p.FillRect(1, 2, 10, 11, RGB(0x112233)) }).ID("canvas").Height(30),
				Editor("editor", value).OnChange(func(_ *Cx, s string) { value = s }).Width(250).Decorations(func(s string) []Decoration {
					calls[6]++
					return []Decoration{Decorate(0, 1).TextColor(RGB(0x663399))}
				}),
			)
			if show {
				width := float32(80)
				if wide {
					width = 150
				}
				root.Child(Div().ID("motion").Width(width).Height(20).Background(RGB(0x118833)).
					AnimateLayoutAs("moving").Enter(Fade).Exit(Fade))
			}
			return root.Child(List("list", Slice(items, func(i int) string { calls[2]++; return fmt.Sprint(i) }),
				func(cx *Cx, item, _ int) Element {
					calls[3]++
					return Div().Padding(2).Child(Text(fmt.Sprintf("row %d with wrapped words", item)))
				}).EstimatedRowHeight(30).Grow(1).MinHeight(0))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		var out []snapshot
		capture := func() {
			noErrors(t, h)
			h.do(func() {
				s := snapshot{calls: calls, gen: h.w.gen, pass: h.w.passSeq, renders: h.w.renders, layouts: h.w.layouts,
					states: cloneVerifyStates(h.w.states), ghosts: len(h.w.presented.exitGhosts()), animating: h.w.animating,
					shared: map[string]*sharedLayout{}}
				for _, st := range s.states {
					if st.rows != nil {
						st.rows.src = nil // Distinct windows have distinct List descriptors.
					}
				}
				for key, sh := range h.w.shared {
					c := *sh
					s.shared[key] = &c
				}
				out = append(out, s)
			})
		}
		capture()
		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		capture()
		h.Advance(45 * time.Millisecond)
		capture()
		h.Focus("root/editor")
		h.Type("x")
		capture()
		if err := h.Scroll("root/list", 57); err != nil {
			t.Fatal(err)
		}
		capture()
		update(h, v, func() { wide = true })
		h.Advance(35 * time.Millisecond)
		capture()
		update(h, v, func() { show = false })
		h.Advance(25 * time.Millisecond)
		capture()
		return out
	}
	want, got := run(false), run(true)
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) { //nolint:govet // deepequalerrors: verifies runtime snapshot equality between runs
			t.Fatalf("checkpoint %d: verification changed callbacks or runtime state\nverified: %+v\ncontrol: %+v", i, got[i], want[i])
		}
	}
	for i, calls := range want[len(want)-1].calls {
		if calls == 0 {
			t.Fatalf("callback %d was not exercised", i)
		}
	}
}

func TestIncrementalFramesPreservePresentedNodes(t *testing.T) {
	label := "before"
	child := newView(func(cx *Cx) Element { return Button("button", label) })
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(child), Text("unchanged").ID("text"))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	type nodeDataSnapshot struct {
		style               Style
		ts                  textStyle
		text                string
		para                any
		bounds, clip, caret Rect
		scroll              Point
		hidden, collapsed   bool
		hits                []Rect
		fading              bool
		fade                float32
		sub, below          subtreeFlags
		extent              hitExtent
	}
	type nodeSnapshot struct {
		up       *nodeSlot
		children []*node
		data     nodeDataSnapshot
	}
	snapshot := func(n *node) nodeSnapshot {
		return nodeSnapshot{
			up:       n.up,
			children: slices.Clone(n.children),
			data: nodeDataSnapshot{
				style: n.style, ts: n.ts, text: n.text, para: n.para,
				bounds: n.bounds, clip: n.clip, caret: n.caret, scroll: n.scroll,
				hidden: n.hidden, collapsed: n.collapsed, hits: slices.Clone(n.hits),
				fading: n.fading, fade: n.fade, sub: n.sub, below: n.below, extent: n.extent,
			},
		}
	}
	var old *frame
	var oldScene *scene.Scene
	var oldSem []byte
	before := map[*node]nodeSnapshot{}
	h.do(func() {
		old = h.w.presented
		oldScene = old.scene.Clone()
		oldSem, _ = json.Marshal(old.sem)
		for _, n := range frameNodes(old) {
			before[n] = snapshot(n)
		}
	})
	update(h, child, func() { label = "a much longer replacement" })
	if err := h.Hover("root/button"); err != nil {
		t.Fatal(err)
	}
	h.Advance(60 * time.Millisecond)
	h.Resize(500, 230, 1.5)
	noErrors(t, h)
	for n, want := range before {
		got := snapshot(n)
		if got.up != want.up || !sameSnapshotSlice(got.children, want.children) || !reflect.DeepEqual(got.data, want.data) {
			t.Errorf("presented node %q was mutated", n.id)
		}
	}
	if !reflect.DeepEqual(old.scene, oldScene) {
		t.Error("old scene was mutated")
	}
	if got, _ := json.Marshal(old.sem); string(got) != string(oldSem) {
		t.Error("old semantics were mutated")
	}
}

func TestIncrementalCanvasReplayChecksInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Painter)
	}{
		{"opacity", func(p *Painter) { p.opacity = 0.5 }},
		{"scale", func(p *Painter) { p.b.scale = 2 }},
		{"zoom", func(p *Painter) { p.n.zoom = 2 }},
		{"inherited text style", func(p *Painter) { p.n.ts.size = 24 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			makePainter := func(w *windowRuntime) *Painter {
				b := &builder{w: w, f: &frame{}, scale: 1}
				n := &node{nodeFrame: nodeFrame{bounds: Rect{0, 0, 100, 100}, zoom: 1}, nodeBuild: &nodeBuild{id: "canvas", canvas: func(p *Painter) {
					calls++
					p.FillRect(1, 2, 3, 4, RGB(0x112233))
				}}}
				return &Painter{b: b, sc: &scene.Scene{}, n: n, opacity: 1}
			}
			w := &windowRuntime{verify: newVerifyPass()}
			p := makePainter(w)
			p.b.verifyCanvas(p)
			q := makePainter(&windowRuntime{verify: w.verify.replay()})
			tc.change(q)
			q.b.verifyCanvas(q)
			if len(q.b.errs) != 1 || !strings.Contains(q.b.errs[0].Error(), "canvas.Canvas input") {
				t.Fatalf("changed Canvas input was not rejected: %v", q.b.errs)
			}
			if calls != 1 {
				t.Fatalf("Canvas callback ran %d times, want 1", calls)
			}
		})
	}
}

// Hidden lists have no scroll range. An ensure request must wait for a
// visible frame instead of repeatedly scrolling and being clamped to zero.
func TestIncrementalHiddenListEnsureDoesNotLoop(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	for _, verify := range []bool{false, true} {
		t.Run(fmt.Sprint(verify), func(t *testing.T) {
			hidden := true
			items := make([]int, 30)
			for i := range items {
				items[i] = i
			}
			v := newView(func(cx *Cx) Element {
				return Div().Column().SizeFull().Child(List("list", Slice(items, func(i int) string { return fmt.Sprint(i) }),
					func(cx *Cx, item, _ int) Element { return Text(fmt.Sprint(item)) }).RowHeight(32).Grow(1).Hidden(hidden))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, Scale: 1.25, verifyIncremental: verify})
			defer h.Close()
			var pending bool
			var waiting scrollMotion
			h.do(func() {
				(&Cx{w: h.w, view: v}).ScrollToIndex("list", 27, ScrollOptions{})
				h.w.produceFrame(true)
				pending, waiting = h.w.needsFrame, h.w.scrollMotions["list"]
				// Bound this regression test even when the automatic frame
				// loop would never settle; pending is asserted below.
				h.w.needsFrame = false
			})
			noErrors(t, h)
			if pending || waiting.started || waiting.advancing || !waiting.row.identified || waiting.row.index != 27 {
				t.Fatalf("hidden row request: frame pending=%v, request=%+v", pending, waiting)
			}
			update(h, v, func() { hidden = false })
			noErrors(t, h)
			h.do(func() {
				row := h.w.presented.byID.get("list/27")
				if _, waiting := h.w.scrollMotions["list"]; row == nil || row.bounds.Intersect(row.clip).Empty() || waiting {
					t.Errorf("deferred ensure did not reveal row 27")
				}
			})
		})
	}
}

func TestPopGroupPreservesLayerForGradMaskDuringExit(t *testing.T) {
	src := image.NewAlpha(image.Rect(0, 0, 8, 8))
	src.Pix[0] = 255
	for _, tc := range []struct {
		name    string
		addQuad bool
	}{
		{"single_grad_mask", false},
		{"quad_plus_grad_mask", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sc scene.Scene
			sc.Reset(64, 64, scene.Color{})
			b := &builder{scale: 1, exitDepth: 1, groupAlpha: 1}
			n := &node{nodeFrame: nodeFrame{bounds: Rect{0, 0, 32, 32}}}
			saved := b.pushGroup(&sc, n, &Style{}, 0.5, 1, 0)
			if tc.addQuad {
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 8, H: 8}, Fill: scene.Color{R: 1, A: 1}})
			}
			sc.AddGradMask(scene.GradMask{
				X: 16, Y: 0, Src: src, Key: 1,
				T0: 0, GX: 0.1, Opacity: 1,
				C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
			})
			b.popGroup(&sc, saved)
			if len(sc.Layers) != 1 {
				t.Fatalf("expected exit-recorded group with GradMask to retain layer, got %d layers", len(sc.Layers))
			}
		})
	}
}
