package core

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func newTestPipeline() (*App, *treeStore, *framePipeline) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	return app, tree, pipe
}

func assertPanicsLifecycleError(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("%s: expected lifecyclePhaseError panic", name)
		}
		if _, ok := r.(lifecyclePhaseError); !ok {
			t.Fatalf("%s: recovered %T (%v), want lifecyclePhaseError", name, r, r)
		}
	}()
	fn()
}

func firstQuadFill(t *testing.T, sc *scene.Scene) scene.Color {
	t.Helper()
	if len(sc.Quads) == 0 {
		t.Fatal("expected at least one quad in scene")
	}
	return sc.Quads[0].Fill
}

func TestComputedPaintBindingsCheckCleanCutoff(t *testing.T) {
	app, tree, pipe := newTestPipeline()
	num := NewState(1)
	colorComp := NewComputed(func(rc ReadContext) Color {
		if num.Get(rc)%2 == 0 {
			return RGB(0x00ff00)
		}
		return RGB(0xff0000)
	})
	rootEl := Div().Style(NewStyle().Width(80).Height(40).Build()).Paint(PaintBindings{
		Background: colorComp,
	})

	pipe.runSyncFrame(rootEl, 200, 120, 1)
	if got := firstQuadFill(t, pipe.render.presentedScene()); got != toSceneColor(RGB(0xff0000).Resolve(app.Theme())) {
		t.Fatalf("initial fill = %+v, want red", got)
	}
	r0, l0, p0 := pipe.counters.Renders, pipe.counters.Layouts, pipe.counters.Paints

	// Same parity keeps Computed output equal: check-only signal must settle to 0 Paint.
	num.Set(3)
	pipe.runSyncFrame(rootEl, 200, 120, 1)
	if pipe.counters.Renders != r0 || pipe.counters.Layouts != l0 || pipe.counters.Paints != p0 {
		t.Fatalf("Check->Clean cutoff failed: renders %d->%d layouts %d->%d paints %d->%d",
			r0, pipe.counters.Renders, l0, pipe.counters.Layouts, p0, pipe.counters.Paints)
	}

	// Parity flips: triggers paint-only update (0 Reconcile / 0 Layout / +1 Paint).
	num.Set(2)
	pipe.runSyncFrame(rootEl, 200, 120, 1)
	if pipe.counters.Renders != r0 || pipe.counters.Layouts != l0 || pipe.counters.Paints != p0+1 {
		t.Fatalf("Computed change counters mismatch: renders %d->%d layouts %d->%d paints %d->%d",
			r0, pipe.counters.Renders, l0, pipe.counters.Layouts, p0, pipe.counters.Paints)
	}
	if got := firstQuadFill(t, pipe.render.presentedScene()); got != toSceneColor(RGB(0x00ff00).Resolve(app.Theme())) {
		t.Fatalf("updated fill = %+v, want green", got)
	}
	_ = tree
}

func TestPaintReadCtxGuards(t *testing.T) {
	t.Run("nil pointer safe", func(t *testing.T) {
		var nilPRC *paintReadCtx
		if !isNilReadContext(nilPRC) {
			t.Fatal("isNilReadContext((*paintReadCtx)(nil)) must be true")
		}
		if IsVerifyReadOnly(nilPRC) {
			t.Fatal("IsVerifyReadOnly((*paintReadCtx)(nil)) must be false")
		}
		app, vrc, track, isNil, expired := inspectReadContext(nilPRC)
		if app != nil || vrc != nil || track || !isNil || expired {
			t.Fatalf("inspectReadContext(nilPRC) = (%v, %v, %v, %v, %v)", app, vrc, track, isNil, expired)
		}
		nilPRC.recordRead(nil)
		nilPRC.stillMoving()
		if !nilPRC.frameTime().IsZero() {
			t.Fatal("nil paintReadCtx frameTime must be zero")
		}
	})

	t.Run("cross-app read panics", func(t *testing.T) {
		appA := NewApp()
		appB := NewApp()
		foreign := NewState(RGB(0x123456))
		_ = foreign.Get(newCx(appB))

		_, _, pipe := newTestPipeline()
		pipe.tree.app = appA
		pipe.tree.themeDep.ownerApp = appA
		pipe.tree.layoutDirDep.ownerApp = appA
		el := Div().Style(NewStyle().Width(50).Height(50).Build()).Paint(PaintBindings{
			Background: foreign,
		})
		assertPanicsLifecycleError(t, "cross-app PaintBindings read", func() {
			pipe.runSyncFrame(el, 200, 100, 1)
		})
	})

	t.Run("write inside PaintBindings panics", func(t *testing.T) {
		app, _, pipe := newTestPipeline()
		s := NewState(1)
		_ = s.Get(newCx(app)) // Bind s to app so checkWriteAllowed enforces phasePaint.
		el := Div().Style(NewStyle().Width(50).Height(50).Build()).Paint(PaintBindings{
			Style: func(_ FrameClock, _ *PaintStyleBuilder) {
				s.Set(2)
			},
		})
		assertPanicsLifecycleError(t, "write inside PaintBindings", func() {
			pipe.runSyncFrame(el, 200, 100, 1)
		})
	})

	t.Run("verifyReadOnly dual-tree isolation and live-pipeline guard", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		src := NewState(1)
		evals := 0
		comp := NewComputed(func(rc ReadContext) Color {
			evals++
			if src.Get(rc)%2 == 0 {
				return RGB(0x22cc44)
			}
			return RGB(0xcc2244)
		})
		buildEl := func() Element {
			return Column(
				Div().Style(NewStyle().Width(50).Height(50).Build()).Paint(PaintBindings{
					Background: comp,
				}),
				Div().Style(NewStyle().Width(40).Height(20).Background(RGB(0x111111)).
					Hover(NewStyle().Background(RGB(0x222222)).Build()).Build()),
				Div(Text("static")).Style(NewStyle().Width(40).Height(20).Build()),
			)
		}
		pipe.runSyncFrame(buildEl(), 200, 120, 1)
		mainRoot := tree.rootNode()
		boundNode := mainRoot.children[0]
		hoverNode := mainRoot.children[1]
		staticNode := mainRoot.children[2]
		sub := boundNode.cold.dynStyle.paintSub
		evalsAfterFrame := evals

		// Prepare an independent reference tree sharing the same App and FontSystem.
		refTree := newVerifyTreeStore(app)
		refPipe := newVerifyFramePipeline(refTree, pipe.fonts)
		refTree.runRoot(buildEl(), true)
		refRoot := refTree.rootNode()

		src.Set(2) // Marks computed dirty/stale and notifies main paintSub with dirtyStyle.
		// Snapshot live main tree AFTER src.Set(2) so we assert verifyReadOnly causes zero mutation.
		depsBefore := len(sub.deps)
		resolvedBefore := boundNode.cold.dynStyle.resolved
		hasResolvedBefore := boundNode.cold.dynStyle.hasResolved
		dirtyBefore := boundNode.dirty
		app.withPhase(phaseVerifyReadOnly, func() {
			if !IsVerifyReadOnly(&paintReadCtx{app: app}) {
				t.Fatal("IsVerifyReadOnly(&paintReadCtx) must be true under phaseVerifyReadOnly")
			}
			// Independent verify pipeline reads green strictly read-only.
			refPipe.runStylePhase(refRoot, app.Theme(), app.LayoutDirection(), true)
			refBound := refRoot.children[0]
			if got := refBound.cold.dynStyle.resolved.bg; got != RGB(0x22cc44).Resolve(app.Theme()) {
				t.Fatalf("verify pipeline resolved bg = %+v, want green", got)
			}
			if app.phase != phaseVerifyReadOnly {
				t.Fatalf("app.phase mutated to %v during verifyOnly eval", app.phase)
			}
			// Live production pipeline must panic at every entry before any early return.
			assertPanicsLifecycleError(t, "live pipe runSyncFrame in verifyReadOnly", func() {
				pipe.runSyncFrame(nil, 200, 120, 1)
			})
			assertPanicsLifecycleError(t, "live pipe runStylePhase in verifyReadOnly", func() {
				pipe.runStylePhase(mainRoot, app.Theme(), app.LayoutDirection(), false)
			})
			assertPanicsLifecycleError(t, "live pipe runLayoutPhase in verifyReadOnly", func() {
				pipe.runLayoutPhase(mainRoot, 200, 120, 1, false)
			})
			assertPanicsLifecycleError(t, "live pipe runSummaryPhase in verifyReadOnly", func() {
				pipe.runSummaryPhase(mainRoot, app.Theme(), Rect{Width: 200, Height: 120}, false)
			})
			assertPanicsLifecycleError(t, "live pipe runPaintPhase in verifyReadOnly", func() {
				pipe.runPaintPhase(mainRoot, app.Theme(), 200, 120, 1)
			})
			baseCtx := baseInheritedStyleCtx(app.Theme(), app.LayoutDirection())
			for _, tc := range []struct {
				name string
				node *RenderNode
			}{
				{"PaintBindings node", boundNode},
				{"Hover dynamic node", hoverNode},
				{"static Div node", staticNode},
				{"static Text node", staticNode.children[0]},
			} {
				assertPanicsLifecycleError(t, "live pipe resolveStyleNode on "+tc.name, func() {
					pipe.resolveStyleNode(tc.node, baseCtx, inhAll, true)
				})
			}
			// Defense-in-depth: passing a live node with paintSub into verifyOnly pipeline must panic.
			assertPanicsLifecycleError(t, "verify pipe resolveStyleNode on live paintSub node", func() {
				refPipe.resolveStyleNode(boundNode, baseCtx, inhAll, true)
			})
		})
		if boundNode.cold.dynStyle.resolved != resolvedBefore ||
			boundNode.cold.dynStyle.hasResolved != hasResolvedBefore ||
			boundNode.dirty != dirtyBefore ||
			len(sub.deps) != depsBefore {
			t.Fatal("verifyReadOnly mutated live main tree node state or paintSub")
		}
		if evals <= evalsAfterFrame {
			t.Fatal("expected verifyOnly pipeline to evaluate Computed read-only")
		}
		if comp.core.hasValue && comp.value == RGB(0x22cc44) {
			t.Fatal("verifyReadOnly mutated Computed cached value")
		}
		if !comp.core.depIsStale() {
			t.Fatal("Computed must remain stale after verifyReadOnly read")
		}

		// Restoring src to 1 keeps the main tree cleanly red.
		src.Set(1)
		pipe.runSyncFrame(buildEl(), 200, 120, 1)
		if got := firstQuadFill(t, pipe.render.presentedScene()); got != toSceneColor(RGB(0xcc2244).Resolve(app.Theme())) {
			t.Fatalf("main tree fill after restore = %+v, want red", got)
		}
	})
}

func TestTranslucentShadowLayerAutoShrink(t *testing.T) {
	_, tree, pipe := newTestPipeline()
	shadowStyle := NewStyle().Width(100).Height(60).
		Background(RGB(0xffffff)).
		Opacity(0.5).
		Shadow(BoxShadow{Offset: Point{X: 4, Y: 6}, Blur: 12, Spread: 4, Color: RGBA(0x000000, 0.4)}).
		Build()
	el := Column(Div().Style(shadowStyle)).Style(NewStyle().Padding(40).Build())
	pipe.runSyncFrame(el, 300, 240, 1)

	node := tree.rootNode().children[0]
	sc := pipe.render.presentedScene()
	if len(sc.Layers) != 1 {
		t.Fatalf("len(Scene.Layers) = %d, want 1", len(sc.Layers))
	}
	layer := sc.Layers[0]
	if layer.Scale != 1 {
		t.Fatalf("layer.Scale = %v, want 1", layer.Scale)
	}
	phys := toSceneRect(node.bounds)
	if layer.Bounds.X >= phys.X || layer.Bounds.Y >= phys.Y ||
		layer.Bounds.X+layer.Bounds.W <= phys.X+phys.W ||
		layer.Bounds.Y+layer.Bounds.H <= phys.Y+phys.H {
		t.Fatalf("layer.Bounds %+v does not expand beyond node bounds %+v to enclose shadow", layer.Bounds, phys)
	}
	if len(sc.Shadows) != 1 {
		t.Fatalf("len(Scene.Shadows) = %d, want 1", len(sc.Shadows))
	}
	ext := sc.Shadows[0].Extent()
	if layer.Bounds.X > ext.X || layer.Bounds.Y > ext.Y ||
		layer.Bounds.X+layer.Bounds.W < ext.X+ext.W ||
		layer.Bounds.Y+layer.Bounds.H < ext.Y+ext.H {
		t.Fatalf("layer.Bounds %+v does not enclose shadow extent %+v", layer.Bounds, ext)
	}
}

func TestDeepNestedLayoutAndRemovalRelease(t *testing.T) {
	_, tree, pipe := newTestPipeline()
	const depth = 20
	showExtra := NewState(true)
	buildTree := func(cx *Cx) Element {
		extra := When(showExtra.Get(cx), Div().Style(NewStyle().Width(20).Height(10).Build()))
		cur := Row(
			Div().Style(NewStyle().Width(10).Height(10).Build()),
			Div().Style(NewStyle().Width(15).Height(10).Build()),
			extra,
		)
		for range depth {
			children := []Element{
				cur,
				Div().Style(NewStyle().Width(4).Height(4).Build()),
			}
			cur = Column(children...).Style(NewStyle().Padding(1).Build())
		}
		return cur
	}
	rootEl := Func(buildTree)
	pipe.runSyncFrame(rootEl, 800, 800, 1)

	seen := make(map[uint32]bool)
	var verify func(n *RenderNode, expectX, expectY float32)
	verify = func(n *RenderNode, expectX, expectY float32) {
		if n.isTransparentHost() {
			for _, ch := range n.children {
				verify(ch, expectX, expectY)
			}
			return
		}
		if n.layoutID == invalidLayoutID {
			t.Fatalf("node %d has invalidLayoutID", n.id)
		}
		if seen[uint32(n.layoutID)] {
			t.Fatalf("duplicate layoutID %d", n.layoutID)
		}
		seen[uint32(n.layoutID)] = true
		if n.bounds.X != expectX || n.bounds.Y != expectY {
			t.Fatalf("node %d bounds=(%v,%v), want (%v,%v)", n.id, n.bounds.X, n.bounds.Y, expectX, expectY)
		}
		for i, ch := range n.children {
			if i == 0 && len(n.children) == 2 {
				verify(ch, n.bounds.X+1, n.bounds.Y+1)
			} else {
				verify(ch, ch.bounds.X, ch.bounds.Y)
			}
		}
	}
	verify(tree.rootNode(), 0, 0)
	liveBefore := tree.layout.Len()
	if liveBefore != len(seen) {
		t.Fatalf("layout.Tree.Len() = %d, want %d", liveBefore, len(seen))
	}

	showExtra.Set(false)
	pipe.runSyncFrame(rootEl, 800, 800, 1)
	if got := tree.layout.Len(); got != liveBefore-1 {
		t.Fatalf("layout.Tree.Len() after removing child = %d, want %d", got, liveBefore-1)
	}
}

func TestInheritanceChannelsAndWithdrawal(t *testing.T) {
	t.Run("all inherited channels propagate and reset cleanly", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		styled := NewState(true)
		ownPriv := NewState(true)
		dirRTL := NewState(true)
		ownDisabled := NewState(false)

		textStyle := NewStyle().
			Hidden(true).
			TextColor(RGB(0x11aa22)).
			FontSize(22).
			FontWeight(Bold).
			LineHeight(1.6).
			Mono().
			TextAlign(End).
			Build()

		build := func(cx *Cx) Element {
			parent := Div()
			if styled.Get(cx) {
				parent.Style(textStyle)
			}
			if ownPriv.Get(cx) {
				parent.Private()
			}
			if ownDisabled.Get(cx) {
				parent.Disabled(true)
			}
			if dirRTL.Get(cx) {
				parent.Style(NewStyle().LayoutDirection(LayoutDirectionRightToLeft).Build())
			}
			// Nested clean Text stays behind an intermediate unstyled Div.
			return parent.Child(Div(Text("child")))
		}
		rootEl := Func(build)
		pipe.runSyncFrame(rootEl, 300, 200, 1)

		parent := tree.rootNode().children[0]
		ownDisabled.Set(true)
		pipe.runSyncFrame(rootEl, 300, 200, 1)

		leaf := parent.children[0].children[0]
		tc := leaf.cold.text
		if leaf.flags&(flagHidden|flagPrivate|flagDisabled) != flagHidden|flagPrivate|flagDisabled {
			t.Fatalf("expected hidden|private|disabled inherited, got flags=%#x", leaf.flags)
		}
		if tc.color != RGB(0x11aa22).Resolve(app.Theme()) || tc.fontSize != 22 || tc.weight != Bold ||
			tc.lineHeight != 1.6 || tc.family != monoFamilyID() || tc.textAlign != End {
			t.Fatalf("unexpected inherited textCold: %+v", tc)
		}
		if leaf.effectiveLayoutDir() != LayoutDirectionRightToLeft {
			t.Fatalf("expected RTL inherited, got %v", leaf.effectiveLayoutDir())
		}

		// Withdraw every inherited setting and confirm clean descendant resets.
		styled.Set(false)
		ownPriv.Set(false)
		dirRTL.Set(false)
		ownDisabled.Set(false)
		pipe.runSyncFrame(rootEl, 300, 200, 1)

		if leaf.flags&(flagHidden|flagPrivate|flagDisabled) != 0 {
			t.Fatalf("expected hidden|private|disabled cleared, got flags=%#x", leaf.flags)
		}
		if tc.color != ColorText.Resolve(app.Theme()) || tc.fontSize != defaultFontSize || tc.weight != Regular ||
			tc.lineHeight != 0 || tc.family != 0 || tc.textAlign != 0 {
			t.Fatalf("expected inherited textCold reset, got %+v", tc)
		}
		if leaf.effectiveLayoutDir() != LayoutDirectionLeftToRight {
			t.Fatalf("expected LTR reset, got %v", leaf.effectiveLayoutDir())
		}
	})

	t.Run("hover exit withdraws TextColor on 0-reconcile path", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		hoverCol := RGB(0xdd2211)
		parentStyle := NewStyle().Hover(NewStyle().TextColor(hoverCol).Build()).Build()
		rootEl := Div(Text("label")).Style(parentStyle)

		pipe.runSyncFrame(rootEl, 200, 100, 1)
		root := tree.rootNode()
		leaf := root.children[0]
		if leaf.cold.text.color != ColorText.Resolve(app.Theme()) {
			t.Fatalf("initial color = %+v", leaf.cold.text.color)
		}

		r0 := pipe.counters.Renders
		root.flags |= flagHasHover
		tree.markDirty(root, dirtyStyle)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if pipe.counters.Renders != r0 {
			t.Fatalf("hover enter reconciled unexpectedly")
		}
		if leaf.cold.text.color != hoverCol.Resolve(app.Theme()) {
			t.Fatalf("hover text color = %+v, want %+v", leaf.cold.text.color, hoverCol.Resolve(app.Theme()))
		}

		root.flags &^= flagHasHover
		tree.markDirty(root, dirtyStyle)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if pipe.counters.Renders != r0 {
			t.Fatalf("hover exit reconciled unexpectedly")
		}
		if leaf.cold.text.color != ColorText.Resolve(app.Theme()) {
			t.Fatalf("post-hover text color = %+v, want default %+v", leaf.cold.text.color, ColorText.Resolve(app.Theme()))
		}
	})

	t.Run("PaintBindings removal clears deps and restores TextColor", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		bound := NewState(true)
		colorState := NewState(RGB(0x1144ee))
		rootEl := Func(func(cx *Cx) Element {
			d := Div(Text("hello"))
			if bound.Get(cx) {
				d.Paint(PaintBindings{TextColor: colorState})
			}
			return d
		})
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		div := tree.rootNode().children[0]
		leaf := div.children[0]
		if leaf.cold.text.color != RGB(0x1144ee).Resolve(app.Theme()) {
			t.Fatalf("bound text color = %+v", leaf.cold.text.color)
		}

		// Downgrade to plain static Div without PaintBindings.
		bound.Set(false)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if leaf.cold.text.color != ColorText.Resolve(app.Theme()) {
			t.Fatalf("restored text color = %+v, want default", leaf.cold.text.color)
		}

		// Old State.Set must no longer mark the node dirty or trigger repaint.
		p0 := pipe.counters.Paints
		colorState.Set(RGB(0xee00ee))
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if pipe.counters.Paints != p0 {
			t.Fatalf("old removed PaintBindings still triggered repaint: %d -> %d", p0, pipe.counters.Paints)
		}
	})

	t.Run("dynamic semantic TextColor resolves against inner WithTheme", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		dark := DarkTheme()
		s1 := NewStyle().Padding(2).Build()
		s2 := NewStyle().TextColor(ColorTextMuted.ScaleAlpha(0.6)).Build()
		rootEl := Div(
			WithTheme(dark, Text("themed")),
		).Style(s1, s2)
		pipe.runSyncFrame(rootEl, 200, 100, 1)

		leaf := tree.rootNode().children[0]
		want := ColorTextMuted.ScaleAlpha(0.6).Resolve(dark)
		if leaf.cold.text.color != want {
			t.Fatalf("inner themed text color = %+v, want %+v", leaf.cold.text.color, want)
		}
	})

	t.Run("WithTheme wraps Mount and Func transparently during paint", func(t *testing.T) {
		_, _, pipe := newTestPipeline()
		dark := DarkTheme()
		bgStyle := NewStyle().Width(40).Height(20).Background(ColorSurface).Build()

		compEl := Mount(func(*InitContext) *sampleThemeComp { return &sampleThemeComp{style: bgStyle} })
		pipe.runSyncFrame(WithTheme(dark, compEl), 200, 100, 1)
		if got := firstQuadFill(t, pipe.render.presentedScene()); got != toSceneColor(dark.Surface.Resolve(dark)) {
			t.Fatalf("WithTheme(dark, Mount) fill = %+v, want dark surface", got)
		}

		pipe2 := newFramePipeline(newTreeStore(NewApp()), nil)
		fnEl := Func(func(*Cx) Element { return Div().Style(bgStyle) })
		pipe2.runSyncFrame(WithTheme(dark, fnEl), 200, 100, 1)
		if got := firstQuadFill(t, pipe2.render.presentedScene()); got != toSceneColor(dark.Surface.Resolve(dark)) {
			t.Fatalf("WithTheme(dark, Func) fill = %+v, want dark surface", got)
		}
	})

	t.Run("flagOpaque and subHasOpaque sync across alpha opacity radius and theme", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		bg := NewState(ColorSurface)
		op := NewState(float32(1))
		rad := NewState(float32(0))
		rootEl := Func(func(cx *Cx) Element {
			return Div(
				Div().Style(NewStyle().Width(40).Height(40).Radius(rad.Get(cx)).Build()).
					Paint(PaintBindings{Background: bg, Opacity: op}),
			)
		})
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		root := tree.rootNode()
		outer := root.children[0]
		child := outer.children[0]
		if child.flags&flagOpaque == 0 || root.sub&subHasOpaque == 0 {
			t.Fatalf("expected opaque child and root.sub&subHasOpaque, flags=%#x sub=%#x", child.flags, root.sub)
		}

		// Translucent background clears flagOpaque & subHasOpaque.
		bg.Set(RGBA(0xffffff, 0.5))
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if child.flags&flagOpaque != 0 || root.sub&subHasOpaque != 0 {
			t.Fatalf("translucent bg must clear opaque bits, flags=%#x sub=%#x", child.flags, root.sub)
		}

		// Restore opaque bg via semantic token, then flip opacity < 1.
		bg.Set(ColorSurface)
		op.Set(0.8)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if child.flags&flagOpaque != 0 || root.sub&subHasOpaque != 0 {
			t.Fatalf("opacity < 1 must clear opaque bits, flags=%#x sub=%#x", child.flags, root.sub)
		}

		// Opacity back to 1 restores opaque, then positive radius clears it.
		op.Set(1)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if child.flags&flagOpaque == 0 || root.sub&subHasOpaque == 0 {
			t.Fatalf("opacity == 1 must restore opaque bits, flags=%#x sub=%#x", child.flags, root.sub)
		}
		rad.Set(6)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if child.flags&flagOpaque != 0 || root.sub&subHasOpaque != 0 {
			t.Fatalf("positive radius must clear opaque bits, flags=%#x sub=%#x", child.flags, root.sub)
		}

		// Theme surface becoming translucent clears opaque on a pure static semantic Div (cold == nil).
		rad.Set(0)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		staticTree := newTreeStore(app)
		staticPipe := newFramePipeline(staticTree, pipe.fonts)
		staticEl := Div(Div().Style(NewStyle().Width(40).Height(40).Background(ColorSurface).Build()))
		staticPipe.runSyncFrame(staticEl, 200, 100, 1)
		staticRoot := staticTree.rootNode()
		staticChild := staticRoot.children[0]
		if staticChild.cold != nil {
			t.Fatal("static semantic Div must keep cold == nil")
		}
		if staticChild.flags&flagOpaque == 0 || staticRoot.sub&subHasOpaque == 0 {
			t.Fatalf("expected opaque static semantic Div before theme change, flags=%#x sub=%#x", staticChild.flags, staticRoot.sub)
		}
		th := LightTheme()
		th.Surface = RGBA(0xffffff, 0.4)
		app.SetTheme(th)
		staticTree.onThemeChanged()
		staticPipe.runSyncFrame(staticEl, 200, 100, 1)
		if staticChild.cold != nil {
			t.Fatal("static semantic Div must keep cold == nil after theme change")
		}
		if staticChild.flags&flagOpaque != 0 || staticRoot.sub&subHasOpaque != 0 {
			t.Fatalf("translucent theme surface must clear opaque bits on static Div, flags=%#x sub=%#x", staticChild.flags, staticRoot.sub)
		}
	})
}

type sampleThemeComp struct {
	style Style
}

func (c *sampleThemeComp) Build(*Cx) Element {
	return Div().Style(c.style)
}

func TestTextFixedSizeAlignmentAndUnderline(t *testing.T) {
	t.Run("fixed-size and zero-content-width Text always lay out non-nil para", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Column(
			Text("Fixed Box").Style(NewStyle().Width(120).Height(30).Build()),
			Text("Narrow").Style(NewStyle().Width(8).Height(30).PaddingLeft(6).PaddingRight(6).Build()),
		)
		pipe.runSyncFrame(el, 300, 200, 1)

		fixedNode := tree.rootNode().children[0]
		narrowNode := tree.rootNode().children[1]
		if fixedNode.cold.text.para == nil {
			t.Fatal("fixed-size Text para must not be nil")
		}
		if narrowNode.cold.text.para == nil {
			t.Fatal("zero/negative content-width Text para must not be nil")
		}
		if narrowNode.cold.text.lastMaxWidth <= 0 {
			t.Fatalf("narrow Text lastMaxWidth = %v, want > 0 (must not pass unbounded 0)", narrowNode.cold.text.lastMaxWidth)
		}
		if len(pipe.render.presentedScene().Glyphs) == 0 {
			t.Fatal("expected rendered glyphs in scene")
		}
	})

	t.Run("logical padding/border offset, alignment (LTR/RTL), and underline", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Text("Hi").Style(NewStyle().
			Width(200).Height(40).
			PaddingStart(10).PaddingEnd(4).
			BorderStartWidth(6).BorderEndWidth(2).
			BorderColor(RGB(0x000000)).
			TextAlign(Center).
			Underline(UnderlineSolid).
			Build())
		pipe.runSyncFrame(el, 300, 200, 1)
		n := tree.rootNode()
		sc := pipe.render.presentedScene()
		if len(sc.Glyphs) == 0 {
			t.Fatal("expected glyphs")
		}
		lineW := n.cold.text.para.Lines[0].Width
		contentX := n.bounds.X + 10 + 6
		contentW := float32(200 - 10 - 4 - 6 - 2)
		wantStartX := contentX + (contentW-lineW)*0.5
		if math.Abs(float64(sc.Glyphs[0].X-wantStartX)) > 0.5 {
			t.Fatalf("centered LTR glyph X = %v, want ~%v", sc.Glyphs[0].X, wantStartX)
		}
		// At least border quad + underline quad.
		if len(sc.Quads) < 2 {
			t.Fatalf("expected border quad and underline quad, got %d", len(sc.Quads))
		}

		// Verify alignedLineOffsetX for both LTR and RTL.
		if got := alignedLineOffsetX(200, 60, Start, false); got != 0 {
			t.Fatalf("LTR Start = %v, want 0", got)
		}
		if got := alignedLineOffsetX(200, 60, End, false); got != 140 {
			t.Fatalf("LTR End = %v, want 140", got)
		}
		if got := alignedLineOffsetX(200, 60, Start, true); got != 140 {
			t.Fatalf("RTL Start = %v, want 140", got)
		}
		if got := alignedLineOffsetX(200, 60, End, true); got != 0 {
			t.Fatalf("RTL End = %v, want 0", got)
		}
		if got := alignedLineOffsetX(200, 60, Center, true); got != 70 {
			t.Fatalf("RTL Center = %v, want 70", got)
		}
		if got := alignedLineOffsetX(200, 60, 0, true); got != 140 {
			t.Fatalf("RTL unset Align = %v, want 140", got)
		}
	})

	t.Run("text re-layout on width mismatch and dotted/dashed underlines", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		w := NewState(float32(220))
		rootEl := Func(func(cx *Cx) Element {
			return Column(
				Text("alpha beta gamma delta epsilon").Style(NewStyle().Width(w.Get(cx)).Underline(UnderlineDotted).Build()),
				Text("one two three four").Style(NewStyle().Width(w.Get(cx)).Underline(UnderlineDashed).Build()),
			)
		})
		pipe.runSyncFrame(rootEl, 300, 300, 1)
		dotted := tree.rootNode().children[0].children[0]
		dashed := tree.rootNode().children[0].children[1]
		dottedID := dotted.id
		dashedID := dashed.id
		if dotted.cold.text.layoutW != 220 || len(dotted.cold.text.para.Lines) != 1 {
			t.Fatalf("initial dotted layoutW=%v lines=%d", dotted.cold.text.layoutW, len(dotted.cold.text.para.Lines))
		}
		if len(pipe.render.presentedScene().Quads) < 4 {
			t.Fatalf("expected multiple dotted/dashed underline quads, got %d", len(pipe.render.presentedScene().Quads))
		}
		w.Set(70)
		pipe.runSyncFrame(rootEl, 300, 300, 1)
		if cur := tree.rootNode().children[0].children[0]; cur.id != dottedID {
			t.Fatalf("dotted NodeID changed: %d -> %d", dottedID, cur.id)
		}
		if cur := tree.rootNode().children[0].children[1]; cur.id != dashedID {
			t.Fatalf("dashed NodeID changed: %d -> %d", dashedID, cur.id)
		}
		if dotted.cold.text.layoutW != 70 || len(dotted.cold.text.para.Lines) < 2 {
			t.Fatalf("narrowed dotted layoutW=%v lines=%d, want 70 and wrapped >=2 lines",
				dotted.cold.text.layoutW, len(dotted.cold.text.para.Lines))
		}
		if dashed.cold.text.layoutW != 70 {
			t.Fatalf("narrowed dashed layoutW=%v, want 70", dashed.cold.text.layoutW)
		}
	})

	t.Run("custom FontSystem and HiDPI scale 2 scene transform", func(t *testing.T) {
		fs, err := text.NewFontSystem(text.Options{System: false})
		if err != nil {
			t.Fatalf("NewFontSystem: %v", err)
		}
		defer fs.Close()
		app := NewApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, fs)
		el := Column(
			Div().Style(NewStyle().Width(100).Height(50).Background(RGB(0x336699)).Build()),
			Text("HiDPI").Style(NewStyle().Width(100).Height(30).Build()),
		)
		pipe.runSyncFrame(el, 200, 120, 2)
		sc := pipe.render.presentedScene()
		if sc.Width != 400 || sc.Height != 240 {
			t.Fatalf("scene size = (%d, %d), want (400, 240)", sc.Width, sc.Height)
		}
		if len(sc.Quads) == 0 || sc.Quads[0].Bounds.W != 200 || sc.Quads[0].Bounds.H != 100 {
			t.Fatalf("scaled quad bounds mismatch: %+v", sc.Quads)
		}
		if len(sc.Glyphs) == 0 {
			t.Fatal("expected HiDPI glyphs in scene")
		}
	})
}

func TestNegativeMarginLogicalBorderAndSummarize(t *testing.T) {
	t.Run("negative margin applies", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Column(
			Div().Style(NewStyle().Width(50).Height(30).Build()),
			Div().Style(NewStyle().Width(50).Height(30).MarginTop(-10).Build()),
		)
		pipe.runSyncFrame(el, 200, 200, 1)
		second := tree.rootNode().children[1]
		if second.bounds.Y != 20 {
			t.Fatalf("second child Y = %v, want 20 (30 - 10)", second.bounds.Y)
		}
	})

	t.Run("logical borders flip between LTR and RTL", func(t *testing.T) {
		_, _, pipeLTR := newTestPipeline()
		boxStyle := NewStyle().Width(80).Height(40).
			BorderStartWidth(8).BorderEndWidth(2).
			BorderColor(RGB(0x112233)).Build()
		pipeLTR.runSyncFrame(boxStyleDiv(LayoutDirectionLeftToRight, boxStyle), 200, 100, 1)
		wLTR, ok := pipeLTR.render.presentedScene().BorderWidths(0)
		if !ok || wLTR != [4]float32{0, 2, 0, 8} {
			t.Fatalf("LTR BorderWidths = %v (ok=%v), want [0 2 0 8]", wLTR, ok)
		}

		_, _, pipeRTL := newTestPipeline()
		pipeRTL.runSyncFrame(boxStyleDiv(LayoutDirectionRightToLeft, boxStyle), 200, 100, 1)
		wRTL, ok := pipeRTL.render.presentedScene().BorderWidths(0)
		if !ok || wRTL != [4]float32{0, 8, 0, 2} {
			t.Fatalf("RTL BorderWidths = %v (ok=%v), want [0 8 0 2]", wRTL, ok)
		}
	})

	t.Run("summarizeNode theme shadow, overflow contentSize, clipRect, hitExtent, subHasPrivate, prevBounds", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		outerTheme := LightTheme()
		outerTheme.Accent = RGBA(0x00ff00, 0) // Fully transparent outside so shadow expansion proves inner theme.
		app.SetTheme(outerTheme)
		customDark := DarkTheme()
		customDark.Accent = RGBA(0x00ff00, 0.9)
		shadowed := NewStyle().Width(40).Height(40).
			Shadow(BoxShadow{Blur: 10, Spread: 2, Color: ColorAccent}).Build()
		overflowChild := NewStyle().Width(180).Height(140).Shrink(0).Build()
		borderW := [4]float32{2, 4, 2, 6}
		overflowBox := NewStyle().Width(80).Height(60).
			BorderTopWidth(borderW[0]).BorderRightWidth(borderW[1]).
			BorderBottomWidth(borderW[2]).BorderLeftWidth(borderW[3]).
			OverflowHidden().Build()

		pos := NewState(float32(0))
		rootEl := Func(func(cx *Cx) Element {
			return Column(
				WithTheme(customDark, Div().Style(shadowed)),
				Div(Div().Style(overflowChild).Private()).Style(overflowBox),
				Div().Style(NewStyle().Width(20).Height(20).MarginLeft(pos.Get(cx)).Build()),
			)
		})
		pipe.runSyncFrame(rootEl, 400, 300, 1)
		root := tree.rootNode().children[0]
		shadowNode := root.children[0]
		clipNode := root.children[1]
		clippedChild := clipNode.children[0]
		moveNode := root.children[2]

		// Shadow inkBounds expands beyond bounds strictly via inner nodeTheme.
		if shadowNode.inkBounds.Width <= shadowNode.bounds.Width {
			t.Fatalf("expected shadow inkBounds %+v > bounds %+v", shadowNode.inkBounds, shadowNode.bounds)
		}
		if clipNode.contentSize.Width < 180 || clipNode.contentSize.Height < 140 {
			t.Fatalf("overflow contentSize = %+v, want >= (180, 140)", clipNode.contentSize)
		}
		wantViewport := Rect{Width: 400, Height: 300}
		if clipNode.clipRect != wantViewport {
			t.Fatalf("clipNode.clipRect = %+v, want ancestor viewport %+v", clipNode.clipRect, wantViewport)
		}
		wantChildClip := paddingBoxRect(clipNode.bounds, borderW)
		if clippedChild.clipRect != wantChildClip {
			t.Fatalf("clippedChild.clipRect = %+v, want padding box %+v", clippedChild.clipRect, wantChildClip)
		}
		if clipNode.hitExtent != clipNode.bounds {
			t.Fatalf("clipped hitExtent = %+v, want %+v", clipNode.hitExtent, clipNode.bounds)
		}
		if root.sub&subHasPrivate == 0 || clipNode.sub&subHasPrivate == 0 {
			t.Fatalf("expected subHasPrivate propagated up, root.sub=%#x clip.sub=%#x", root.sub, clipNode.sub)
		}
		if moveNode.prevBounds != moveNode.bounds {
			t.Fatalf("commitPrevBounds did not sync prevBounds=%+v bounds=%+v", moveNode.prevBounds, moveNode.bounds)
		}

		// Shrinking the viewport must propagate tighter clipRect down into clipNode and clippedChild.
		pipe.runSyncFrame(rootEl, 100, 60, 1)
		shrunkViewport := Rect{Width: 100, Height: 60}
		if clipNode.clipRect != shrunkViewport {
			t.Fatalf("shrunk clipNode.clipRect = %+v, want %+v", clipNode.clipRect, shrunkViewport)
		}
		wantShrunkChildClip := shrunkViewport.Intersect(paddingBoxRect(clipNode.bounds, borderW))
		if clippedChild.clipRect != wantShrunkChildClip {
			t.Fatalf("shrunk clippedChild.clipRect = %+v, want %+v", clippedChild.clipRect, wantShrunkChildClip)
		}

		// Move moveNode and verify its bounds and prevBounds advance together.
		pos.Set(25)
		pipe.runSyncFrame(rootEl, 400, 300, 1)
		if moveNode.bounds.X != 25 || moveNode.prevBounds != moveNode.bounds {
			t.Fatalf("after move bounds=%+v prevBounds=%+v", moveNode.bounds, moveNode.prevBounds)
		}

		// Switching OverflowHidden -> OverflowVisible restores child clipRect to viewport.
		vis := NewState(false)
		visEl := Func(func(cx *Cx) Element {
			st := overflowBox
			if vis.Get(cx) {
				st = NewStyle().Width(80).Height(60).Build()
			}
			return Div(Div().Style(overflowChild)).Style(st)
		})
		visTree := newTreeStore(NewApp())
		visPipe := newFramePipeline(visTree, pipe.fonts)
		visPipe.runSyncFrame(visEl, 400, 300, 1)
		visBox := visTree.rootNode().children[0]
		visChild := visBox.children[0]
		if visChild.clipRect != paddingBoxRect(visBox.bounds, borderW) {
			t.Fatalf("initial clipped child clipRect = %+v", visChild.clipRect)
		}
		vis.Set(true)
		visPipe.runSyncFrame(visEl, 400, 300, 1)
		if visChild.clipRect != wantViewport {
			t.Fatalf("restored visible child clipRect = %+v, want %+v", visChild.clipRect, wantViewport)
		}
	})
}

func boxStyleDiv(dir LayoutDirection, st Style) Element {
	return Div().Style(NewStyle().LayoutDirection(dir).Build(), st)
}

// T20: Plain Text bidirectional Solid <-> Wavy toggle expands and retracts inkBounds
// on the same frame without relayout or reshaping; Solid <-> Dashed keeps inkBounds unchanged.
func TestPlainTextWavyUnderlineSummaryDirtyToggle(t *testing.T) {
	t.Parallel()
	_, tree, pipe := newTestPipeline()
	ul := NewState(UnderlineSolid)
	rootEl := Text("hello wavy toggle").ID("plain-wavy").
		Style(NewStyle().Width(200).FontSize(14).Build()).
		Paint(PaintBindings{Style: func(fc FrameClock, ps *PaintStyleBuilder) {
			ps.Underline(ul.Get(fc))
		}})

	pipe.runSyncFrame(rootEl, 300, 120, 1)
	n := tree.rootNode()
	solidInk := n.inkBounds
	paraBefore := n.cold.text.para
	layoutsBefore := pipe.counters.Layouts
	if len(pipe.render.presentedScene().Masks) != 0 {
		t.Fatal("initial Solid frame unexpectedly emitted masks")
	}

	// Solid -> Wavy: same-frame inkBounds expansion, 0 relayout, 0 reshape.
	ul.Set(UnderlineWavy)
	pipe.runSyncFrame(rootEl, 300, 120, 1)
	wavyInk := n.inkBounds
	if wavyInk.Height <= solidInk.Height || wavyInk.Width <= solidInk.Width ||
		wavyInk.Y >= solidInk.Y || wavyInk.X >= solidInk.X {
		t.Fatalf("Solid->Wavy did not expand inkBounds on all sides: solid=%+v wavy=%+v", solidInk, wavyInk)
	}
	if pipe.counters.Layouts != layoutsBefore || n.cold.text.para != paraBefore {
		t.Fatalf("Solid->Wavy triggered relayout/reshape: layouts %d->%d paraChanged=%v",
			layoutsBefore, pipe.counters.Layouts, n.cold.text.para != paraBefore)
	}
	if len(pipe.render.presentedScene().Masks) == 0 {
		t.Fatal("Wavy frame emitted 0 masks")
	}

	// Wavy -> Solid: same-frame inkBounds retraction, 0 relayout, 0 reshape.
	ul.Set(UnderlineSolid)
	pipe.runSyncFrame(rootEl, 300, 120, 1)
	if n.inkBounds != solidInk {
		t.Fatalf("Wavy->Solid did not retract inkBounds: got %+v, want %+v", n.inkBounds, solidInk)
	}
	if pipe.counters.Layouts != layoutsBefore || n.cold.text.para != paraBefore {
		t.Fatalf("Wavy->Solid triggered relayout/reshape")
	}

	// Control: Solid -> Dashed does not dirty summary and keeps inkBounds identical.
	ul.Set(UnderlineDashed)
	pipe.runSyncFrame(rootEl, 300, 120, 1)
	if n.inkBounds != solidInk {
		t.Fatalf("Solid->Dashed altered inkBounds: got %+v, want %+v", n.inkBounds, solidInk)
	}
	if pipe.counters.Layouts != layoutsBefore || n.cold.text.para != paraBefore {
		t.Fatalf("Solid->Dashed triggered relayout/reshape")
	}
}
