package core

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
)

func TestR1CleanAncestorPassThrough(t *testing.T) {
	t.Run("static, dynamic, and host ancestors pass inherited context to dirty child", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		hoverChild := NewStyle().Width(20).Height(20).Background(RGB(0x111111)).
			Hover(NewStyle().Background(RGB(0x222222)).Build()).Build()
		// Static ancestor carries TextColor/FontSize/LayoutDirection/Hidden; dynamic
		// ancestor adds sPadding + Hover so it owns resolved dynStyle + lastRawTextColor.
		dynCol := RGB(0x2288dd)
		dynStyle := NewStyle().Padding(2).TextColor(dynCol).
			Hover(NewStyle().Background(RGB(0x333333)).Build()).Build()
		staticStyle := NewStyle().FontSize(20).LayoutDirection(LayoutDirectionRightToLeft).Hidden(true).Build()

		ancDisabled := NewState(false)
		rootEl := Div(
			Func(func(cx *Cx) Element {
				return Div(
					Div(
						Text("leaf").Style(hoverChild),
					).Style(dynStyle),
				).Style(staticStyle).Private().Disabled(ancDisabled.Get(cx))
			}),
		)
		pipe.runSyncFrame(rootEl, 200, 120, 1)
		staticAnc := tree.rootNode().children[0].children[0]
		ancDisabled.Set(true)
		pipe.runSyncFrame(rootEl, 200, 120, 1)

		dynAnc := staticAnc.children[0]
		leaf := dynAnc.children[0]
		// Dirty ONLY the leaf so all ancestors execute inheritFromCleanNode.
		leaf.flags |= flagHasHover
		tree.markDirty(leaf, dirtyStyle)
		pipe.runSyncFrame(rootEl, 200, 120, 1)

		tc := leaf.cold.text
		if tc.color != dynCol.Resolve(app.Theme()) {
			t.Fatalf("dirty child lost dynamic ancestor TextColor: got %+v want %+v", tc.color, dynCol.Resolve(app.Theme()))
		}
		if tc.fontSize != 20 {
			t.Fatalf("dirty child lost static ancestor FontSize: got %v want 20", tc.fontSize)
		}
		if leaf.effectiveLayoutDir() != LayoutDirectionRightToLeft {
			t.Fatalf("dirty child lost static ancestor LayoutDirection: got %v", leaf.effectiveLayoutDir())
		}
		if leaf.flags&(flagHidden|flagPrivate|flagDisabled) != flagHidden|flagPrivate|flagDisabled {
			t.Fatalf("dirty child lost hidden/private/disabled flags: got %#x", leaf.flags)
		}
	})

	t.Run("static ancestor rawTextColor passes through when clean", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		dark := DarkTheme()
		rootEl := Div(
			WithTheme(dark, Text("child").Style(NewStyle().Hover(NewStyle().Background(RGB(0x444444)).Build()).Build())),
		).Style(NewStyle().TextColor(ColorTextMuted).Build())
		pipe.runSyncFrame(rootEl, 200, 100, 1)

		leaf := tree.rootNode().children[0]
		leaf.flags |= flagHasHover
		tree.markDirty(leaf, dirtyStyle)
		pipe.runSyncFrame(rootEl, 200, 100, 1)

		want := ColorTextMuted.Resolve(dark)
		if leaf.cold.text.color != want {
			t.Fatalf("dirty child lost static semantic TextColor: got %+v want %+v", leaf.cold.text.color, want)
		}
	})
}

type nilBodyComp struct{}

func (*nilBodyComp) Build(*Cx) Element { return nil }

func TestR1NewChildBubblesSubDirtyStyleAfterAttach(t *testing.T) {
	cases := []struct {
		name  string
		kind  nodeKind
		build func() Element
	}{
		{
			name:  "Div",
			kind:  kindDiv,
			build: func() Element { return Div() },
		},
		{
			name:  "Component",
			kind:  kindComponent,
			build: func() Element { return Mount(func(*InitContext) *nilBodyComp { return &nilBodyComp{} }) },
		},
		{
			name:  "Func",
			kind:  kindFunc,
			build: func() Element { return Func(func(*Cx) Element { return nil }) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, tree, pipe := newTestPipeline()
			show := NewState(false)
			rootEl := Div(
				Func(func(cx *Cx) Element {
					if !show.Get(cx) {
						return nil
					}
					return tc.build()
				}),
			).Private()
			pipe.runSyncFrame(rootEl, 200, 100, 1)
			if got := tree.rootNode().dirty &^ dirtySemantics; got != 0 {
				t.Fatalf("root dirty (excluding dirtySemantics) after frame 1 = %#x, want 0", got)
			}

			show.Set(true)
			// Run Phase 1 alone to assert the newly attached node bubbles subDirtyStyle to the root.
			tree.runRoot(rootEl, false)
			if tree.rootNode().dirty&subDirtyStyle == 0 {
				t.Fatalf("root dirty = %#x, expected subDirtyStyle after attaching %s", tree.rootNode().dirty, tc.name)
			}

			pipe.runSyncFrame(rootEl, 200, 100, 1)
			child := tree.rootNode().children[0].children[0]
			if child.kind != tc.kind {
				t.Fatalf("attached child kind = %v, want %v", child.kind, tc.kind)
			}
			if child.flags&flagPrivate == 0 {
				t.Fatalf("newly attached %s did not inherit flagPrivate in Phase 2 (flags=%#x)", tc.name, child.flags)
			}
		})
	}
}

func TestR1StyleResolveConvergence(t *testing.T) {
	t.Run("static node under disabled ancestor stays cold nil", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		childStyle := NewStyle().Width(20).Height(20).Background(ColorSurface).Build()
		pipe.runSyncFrame(Div(Div().Style(childStyle)), 200, 100, 1)
		root := tree.rootNode()
		child := root.children[0]
		tree.rootSub.state = computedDirty
		pipe.runSyncFrame(Div(Div().Style(childStyle)).Disabled(true), 200, 100, 1)
		if root.cold != nil {
			t.Fatal("disabled static root Div must keep cold == nil")
		}
		if child.cold != nil {
			t.Fatal("static child under disabled ancestor must keep cold == nil")
		}
		if child.flags&flagDisabled == 0 {
			t.Fatal("static child must inherit flagDisabled")
		}
	})

	t.Run("single interactive style early returns without clearing dyn.hasResolved", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		st := NewStyle().Width(30).Height(20).Background(RGB(0x111111)).
			Hover(NewStyle().Background(RGB(0x222222)).Build()).Build()
		rootEl := Div().Style(st)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		root := tree.rootNode()
		if !root.hasResolvedDynStyle() {
			t.Fatal("interactive node must have resolved dynStyle after frame 1")
		}
		tree.runRoot(rootEl, true)
		if !root.hasResolvedDynStyle() {
			t.Fatal("syncNodeStyle must early-return for unchanged single interactive style without clearing hasResolved")
		}
	})

	t.Run("first PaintBindings TextColor emits inhTextColor to clean child", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		attach := NewState(false)
		col := NewState(RGB(0xaa33cc))
		rootEl := Func(func(cx *Cx) Element {
			d := Div(Text("kid"))
			if attach.Get(cx) {
				d = d.Paint(PaintBindings{TextColor: col})
			}
			return d
		})
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		parent := tree.rootNode().children[0]
		leaf := parent.children[0]
		if parent.hasResolvedDynStyle() {
			t.Fatal("parent must not have resolved dynStyle before PaintBindings is attached")
		}
		if got := leaf.dirty &^ dirtySemantics; got != 0 {
			t.Fatalf("leaf dirty (excluding dirtySemantics) after frame 1 = %#x, want 0", got)
		}
		if leaf.inhDirtyMask() != 0 {
			t.Fatalf("leaf inhDirtyMask after frame 1 = %#x, want 0", leaf.inhDirtyMask())
		}
		if leaf.cold.text.color != ColorText.Resolve(app.Theme()) {
			t.Fatalf("initial leaf text color = %+v, want default %+v", leaf.cold.text.color, ColorText.Resolve(app.Theme()))
		}

		attach.Set(true)
		tree.runRoot(rootEl, false)
		if tree.rootNode().children[0] != parent || parent.children[0] != leaf {
			t.Fatal("expected parent and leaf RenderNode instances to be reused across attach")
		}
		if parent.dirty&subDirtyStyle != 0 {
			t.Fatalf("parent unexpectedly has subDirtyStyle before Phase 2: %#x", parent.dirty)
		}
		if leaf.dirty&(dirtyStyle|subDirtyStyle) != 0 {
			t.Fatalf("leaf unexpectedly has style dirty flags before Phase 2: %#x", leaf.dirty)
		}
		if leaf.inhDirtyMask() != 0 {
			t.Fatalf("leaf unexpectedly has inhDirtyMask before Phase 2: %#x", leaf.inhDirtyMask())
		}
		if parent.hasResolvedDynStyle() {
			t.Fatal("parent must enter dynamic path with no cached resolved dynStyle")
		}

		pipe.runSyncFrame(rootEl, 200, 100, 1)
		want := RGB(0xaa33cc).Resolve(app.Theme())
		if leaf.cold.text.color != want {
			t.Fatalf("clean Text child color = %+v, want %+v", leaf.cold.text.color, want)
		}
	})

	t.Run("WithTheme non-theme pass does not fan out inhTextStyle to clean sibling", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		dark := DarkTheme()
		dark.FontSize = 18
		rootEl := Div(
			WithTheme(dark, Column(
				Text("clean-sibling"),
				Text("dirty-sibling"),
			)),
		)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		col := tree.rootNode().children[0]
		cleanSib := col.children[0]
		dirtySib := col.children[1]
		// Reset cleanSib.cold.text.fontSize as a sentinel to prove Phase 2 skips it when no theme changed.
		cleanSib.cold.text.fontSize = 99
		dirtySib.flags |= flagOwnPrivate
		tree.markDirty(dirtySib, dirtyStyle)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if cleanSib.cold.text.fontSize != 99 {
			t.Fatalf("clean sibling was unexpectedly revisited on non-theme WithTheme pass: fontSize=%v", cleanSib.cold.text.fontSize)
		}
	})
}

func TestR1ClipModesTransparentBorderAndDynamicShadow(t *testing.T) {
	t.Run("border exceeding bounds degrades to PushClip with zero ClipMasks", func(t *testing.T) {
		_, _, pipe := newTestPipeline()
		el := Div(Div().Style(NewStyle().Width(40).Height(40).Background(RGB(0xff0000)).Build())).
			Style(NewStyle().Width(20).Height(20).Radius(8).BorderWidth(15).BorderColor(RGB(0x000000)).OverflowHidden().Build())
		pipe.runSyncFrame(el, 200, 100, 1)
		sc := pipe.render.presentedScene()
		if len(sc.ClipMasks) != 0 {
			t.Fatalf("expected 0 ClipMasks when border collapses inner box, got %d", len(sc.ClipMasks))
		}
		if len(sc.Clips) == 0 {
			t.Fatal("expected plain PushClip entry")
		}
	})

	t.Run("rounded clip with zero border uses PushRoundedClip and with border uses PushInsetClip", func(t *testing.T) {
		_, _, pipeNoBorder := newTestPipeline()
		elNoBorder := Div(Div().Style(NewStyle().Width(80).Height(80).Background(RGB(0x00ff00)).Build())).
			Style(NewStyle().Width(60).Height(40).Radius(8).OverflowHidden().Build())
		pipeNoBorder.runSyncFrame(elNoBorder, 200, 100, 1)
		sc1 := pipeNoBorder.render.presentedScene()
		if len(sc1.ClipMasks) != 1 || sc1.ClipMasks[0].Insets != ([4]float32{}) {
			t.Fatalf("expected PushRoundedClip with zero insets, got %+v", sc1.ClipMasks)
		}

		_, _, pipeBorder := newTestPipeline()
		elBorder := Div(Div().Style(NewStyle().Width(80).Height(80).Background(RGB(0x00ff00)).Build())).
			Style(NewStyle().Width(60).Height(40).Radius(8).BorderWidth(3).BorderColor(RGB(0x000000)).OverflowHidden().Build())
		pipeBorder.runSyncFrame(elBorder, 200, 100, 1)
		sc2 := pipeBorder.render.presentedScene()
		if len(sc2.ClipMasks) != 1 || sc2.ClipMasks[0].Insets != ([4]float32{3, 3, 3, 3}) {
			t.Fatalf("expected PushInsetClip with insets [3 3 3 3], got %+v", sc2.ClipMasks)
		}
	})

	t.Run("transparent uniform border leaves Quad.BorderWidth zero", func(t *testing.T) {
		_, _, pipe := newTestPipeline()
		el := Div().Style(NewStyle().Width(40).Height(30).
			Background(RGB(0xffffff)).
			Border(4, Transparent).Build())
		pipe.runSyncFrame(el, 200, 100, 1)
		sc := pipe.render.presentedScene()
		if len(sc.Quads) != 1 || sc.Quads[0].BorderWidth != 0 {
			t.Fatalf("transparent uniform border wrote BorderWidth != 0: %+v", sc.Quads)
		}
	})

	t.Run("static and dynamic semantic shadows update inkBounds on theme toggle", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		th := LightTheme()
		th.Accent = RGBA(0x000000, 0)
		app.SetTheme(th)

		shadow := BoxShadow{Blur: 10, Spread: 2, Color: ColorAccent}
		rootEl := Column(
			Div().Style(NewStyle().Width(30).Height(30).Shadow(shadow).Build()),
			Div().Style(NewStyle().Width(30).Height(30).Shadow(shadow).Hover(NewStyle().Background(RGB(0x111111)).Build()).Build()),
		)
		pipe.runSyncFrame(rootEl, 200, 200, 1)
		staticNode := tree.rootNode().children[0]
		dynNode := tree.rootNode().children[1]
		if staticNode.inkBounds != staticNode.bounds || dynNode.inkBounds != dynNode.bounds {
			t.Fatalf("transparent shadow must not expand inkBounds: static=%+v dyn=%+v", staticNode.inkBounds, dynNode.inkBounds)
		}

		opaque := LightTheme()
		opaque.Accent = RGBA(0x000000, 0.8)
		app.SetTheme(opaque)
		tree.onThemeChanged()
		pipe.runSyncFrame(rootEl, 200, 200, 1)
		if staticNode.inkBounds.Width <= staticNode.bounds.Width {
			t.Fatalf("static semantic shadow did not expand inkBounds: %+v vs %+v", staticNode.inkBounds, staticNode.bounds)
		}
		if dynNode.inkBounds.Width <= dynNode.bounds.Width {
			t.Fatalf("dynamic semantic shadow did not expand inkBounds: %+v vs %+v", dynNode.inkBounds, dynNode.bounds)
		}
		if staticNode.cold != nil {
			t.Fatal("static semantic shadow node must stay cold == nil")
		}
	})

	t.Run("hidden descendant clears summary fields and translucent clipped node preserves shadow layer", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		hide := NewState(false)
		rootEl := Func(func(cx *Cx) Element {
			st := NewStyle().Width(40).Height(40).Build()
			if hide.Get(cx) {
				st = NewStyle().Width(40).Height(40).Hidden(true).Build()
			}
			return Column(
				Div(Div().Style(NewStyle().Width(30).Height(20).Build()).Private()).Style(st).Private(),
				Div(Div().Style(NewStyle().Width(100).Height(100).Background(RGB(0x0000ff)).Build())).
					Style(NewStyle().Width(40).Height(40).Opacity(0.5).OverflowHidden().
						Shadow(BoxShadow{Offset: Point{X: 2, Y: 4}, Blur: 10, Spread: 4, Color: RGBA(0x000000, 0.5)}).Build()),
			).Style(NewStyle().Padding(20).Build())
		})
		pipe.runSyncFrame(rootEl, 300, 300, 1)
		col := tree.rootNode().children[0]
		hiddenParent := col.children[0]
		hiddenChild := hiddenParent.children[0]
		translucentClip := col.children[1]

		if len(pipe.render.presentedScene().Layers) != 1 {
			t.Fatalf("expected 1 layer, got %d", len(pipe.render.presentedScene().Layers))
		}
		layer := pipe.render.presentedScene().Layers[0]
		phys := toSceneRect(translucentClip.bounds)
		if layer.Scale != 1 || layer.Bounds.X >= phys.X || layer.Bounds.Y >= phys.Y ||
			layer.Bounds.X+layer.Bounds.W <= phys.X+phys.W || layer.Bounds.Y+layer.Bounds.H <= phys.Y+phys.H {
			t.Fatalf("translucent clipped layer %+v must enclose shadow beyond %+v", layer, phys)
		}

		hide.Set(true)
		pipe.runSyncFrame(rootEl, 300, 300, 1)
		if hiddenChild.clipRect != (Rect{}) || hiddenChild.inkBounds != (Rect{}) ||
			hiddenChild.hitExtent != (Rect{}) || hiddenChild.contentSize != (Size{}) ||
			hiddenChild.sub != 0 || hiddenChild.below != 0 {
			t.Fatalf("hidden descendant summary was not cleared: clip=%+v ink=%+v hit=%+v content=%+v sub=%#x below=%#x",
				hiddenChild.clipRect, hiddenChild.inkBounds, hiddenChild.hitExtent, hiddenChild.contentSize, hiddenChild.sub, hiddenChild.below)
		}
	})
}

func TestR1TextBaselineBreakWordEmptyRootAndHidden(t *testing.T) {
	t.Run("Row AlignItems Baseline aligns fixed-size Text via textLeaf.Baselines", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Row(
			Text("Base").Style(NewStyle().Width(80).Height(32).FontSize(14).Build()),
			Text("Big").Style(NewStyle().Width(80).Height(40).FontSize(24).Build()),
		).Style(NewStyle().AlignItems(Baseline).Build())
		pipe.runSyncFrame(el, 300, 100, 1)
		a := tree.rootNode().children[0]
		b := tree.rootNode().children[1]
		if a.cold.text.para == nil || b.cold.text.para == nil {
			t.Fatal("fixed-size baseline Text must lay out non-nil para")
		}
		if a.bounds.Y <= b.bounds.Y {
			t.Fatalf("expected smaller-font text shifted down by baseline alignment: a.Y=%v b.Y=%v", a.bounds.Y, b.bounds.Y)
		}
	})

	t.Run("definite zero width preserves OverflowWrapBreakWord while MinContent disables it", func(t *testing.T) {
		tc := &textCold{overflowWrap: OverflowWrapBreakWord}
		mode, layoutW, maxW, wrap, br := resolveTextWidthConstraint(0, layout.MaxContent(), 1, tc)
		if mode != textWidthDefinite || layoutW != 0 || maxW != 1 || !wrap || !br {
			t.Fatalf("knownW=0 break-word mismatch: mode=%v layoutW=%v maxW=%v wrap=%v br=%v", mode, layoutW, maxW, wrap, br)
		}
		mode, layoutW, maxW, wrap, br = resolveTextWidthConstraint(float32(math.NaN()), layout.MinContent(), 1, tc)
		if mode != textWidthMinContent || layoutW != 0 || maxW != 1 || !wrap || br {
			t.Fatalf("MinContent break-word mismatch: mode=%v layoutW=%v maxW=%v wrap=%v br=%v", mode, layoutW, maxW, wrap, br)
		}
		mode, layoutW, maxW, wrap, br = resolveTextWidthConstraint(float32(math.NaN()), layout.Definite(-5), 1, tc)
		if mode != textWidthDefinite || layoutW != 0 || maxW != 1 || !wrap || !br {
			t.Fatalf("Definite(-5) break-word mismatch: mode=%v layoutW=%v maxW=%v wrap=%v br=%v", mode, layoutW, maxW, wrap, br)
		}
		tcAny := &textCold{overflowWrap: OverflowWrapAnywhere}
		_, _, _, _, brAny := resolveTextWidthConstraint(float32(math.NaN()), layout.MinContent(), 1, tcAny)
		if !brAny {
			t.Fatal("MinContent with OverflowWrapAnywhere must keep breakWords true")
		}
	})

	t.Run("transparent empty root clears stale bounds and increments Layouts", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		show := NewState(true)
		rootEl := Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return nil
			}
			return Div().Style(NewStyle().Width(60).Height(30).Build())
		})
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		root := tree.rootNode()
		if root.bounds.Width != 60 || root.bounds.Height != 30 {
			t.Fatalf("initial transparent root bounds = %+v", root.bounds)
		}
		l0 := pipe.counters.Layouts
		show.Set(false)
		pipe.runSyncFrame(rootEl, 250, 150, 2)
		if root.bounds != (Rect{}) {
			t.Fatalf("empty transparent root kept stale bounds %+v", root.bounds)
		}
		if pipe.counters.Layouts != l0+1 {
			t.Fatalf("expected Layouts to increment on empty transparent root: %d -> %d", l0, pipe.counters.Layouts)
		}
		if pipe.lastWidth != 250 || pipe.lastHeight != 150 || pipe.lastScale != 2 {
			t.Fatalf("last viewport mismatch: (%v,%v,%v)", pipe.lastWidth, pipe.lastHeight, pipe.lastScale)
		}
	})

	t.Run("hidden Text skips layout paragraph shaping in placeNode", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Text("hidden").Style(NewStyle().Width(100).Height(30).Hidden(true).Build())
		pipe.runSyncFrame(el, 200, 100, 1)
		if tree.rootNode().cold.text.para != nil {
			t.Fatal("hidden Text must skip paragraph shaping in placeNode")
		}
	})

	t.Run("RTL OverflowHidden reports exact contentSize width 50", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		el := Div(
			Div().Style(NewStyle().Width(50).Height(20).Shrink(0).Build()),
		).Style(NewStyle().Width(80).Height(40).OverflowHidden().LayoutDirection(LayoutDirectionRightToLeft).Build())
		pipe.runSyncFrame(el, 200, 100, 1)
		box := tree.rootNode()
		if box.contentSize.Width != 50 {
			t.Fatalf("RTL OverflowHidden contentSize.Width = %v, want 50", box.contentSize.Width)
		}
	})
}

func TestR1EmptyRootClearPrevBoundsGateAndOverflowAlign(t *testing.T) {
	t.Run("root becoming nil clears presented scene and theme change clears empty scene", func(t *testing.T) {
		app, tree, pipe := newTestPipeline()
		rootEl := Div().Style(NewStyle().Width(50).Height(50).Background(RGB(0xff0000)).Build())
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if !pipe.render.hasPresented || len(pipe.render.presentedScene().Quads) != 1 {
			t.Fatal("expected presented non-empty scene")
		}

		// Clearing root to nil must present a blank scene and reset hasPresented.
		p0 := pipe.counters.Paints
		tree.runRoot(nil, true)
		pipe.runSyncFrame(nil, 200, 100, 1)
		if pipe.render.hasPresented {
			t.Fatal("hasPresented must be false after clearing empty frame")
		}
		if len(pipe.render.presentedScene().Quads) != 0 {
			t.Fatalf("expected 0 quads after root cleared, got %d", len(pipe.render.presentedScene().Quads))
		}
		if pipe.counters.Paints != p0+1 {
			t.Fatalf("expected Paints to increment on clear: %d -> %d", p0, pipe.counters.Paints)
		}

		// Steady empty frame does not repaint.
		pipe.runSyncFrame(nil, 200, 100, 1)
		if pipe.counters.Paints != p0+1 {
			t.Fatalf("steady empty frame repainted unexpectedly: %d -> %d", p0+1, pipe.counters.Paints)
		}

		// Changing App theme on empty root updates Clear color.
		dark := DarkTheme()
		app.SetTheme(dark)
		pipe.runSyncFrame(nil, 200, 100, 1)
		wantClear := toSceneColor(dark.Background.Resolve(dark))
		if pipe.render.presentedScene().Clear != wantClear {
			t.Fatalf("empty scene Clear = %+v, want dark %+v", pipe.render.presentedScene().Clear, wantClear)
		}
		if pipe.counters.Paints != p0+2 {
			t.Fatalf("expected Paints to increment on empty-root theme change: %d -> %d", p0+1, pipe.counters.Paints)
		}
	})

	t.Run("commitPrevBounds runs only when layout ran", func(t *testing.T) {
		_, tree, pipe := newTestPipeline()
		bg := NewState(RGB(0x111111))
		rootEl := Div().Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{Background: bg})
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		root := tree.rootNode()
		sentinel := Rect{X: 7, Y: 9, Width: 11, Height: 13}
		root.prevBounds = sentinel

		bg.Set(RGB(0x222222))
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		if root.prevBounds != sentinel {
			t.Fatalf("paint-only frame overwrote prevBounds: got %+v want sentinel %+v", root.prevBounds, sentinel)
		}
	})

	t.Run("overflowing line alignment preserves signed offset", func(t *testing.T) {
		cases := []struct {
			align Align
			rtl   bool
			want  float32
		}{
			{Start, false, 0},
			{Center, false, -20},
			{End, false, -40},
			{Start, true, -40},
			{Center, true, -20},
			{End, true, 0},
		}
		for _, tc := range cases {
			if got := alignedLineOffsetX(60, 100, tc.align, tc.rtl); got != tc.want {
				t.Fatalf("alignedLineOffsetX(60, 100, %v, rtl=%v) = %v, want %v", tc.align, tc.rtl, got, tc.want)
			}
		}
	})
}

func TestR1IndividualInheritanceChannelWithdrawals(t *testing.T) {
	cases := []struct {
		name  string
		style Style
		check func(t *testing.T, app *App, leaf *RenderNode, set bool)
	}{
		{
			name:  "Hidden",
			style: NewStyle().Hidden(true).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				if (leaf.flags&flagHidden != 0) != set {
					t.Fatalf("flagHidden = %v, want %v", leaf.flags&flagHidden != 0, set)
				}
			},
		},
		{
			name:  "TextColor",
			style: NewStyle().TextColor(RGB(0x33aa55)).Build(),
			check: func(t *testing.T, app *App, leaf *RenderNode, set bool) {
				t.Helper()
				want := ColorText.Resolve(app.Theme())
				if set {
					want = RGB(0x33aa55).Resolve(app.Theme())
				}
				if leaf.cold.text.color != want {
					t.Fatalf("color = %+v, want %+v", leaf.cold.text.color, want)
				}
			},
		},
		{
			name:  "FontSize",
			style: NewStyle().FontSize(22).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				want := float32(defaultFontSize)
				if set {
					want = 22
				}
				if leaf.cold.text.fontSize != want {
					t.Fatalf("fontSize = %v, want %v", leaf.cold.text.fontSize, want)
				}
			},
		},
		{
			name:  "Weight",
			style: NewStyle().FontWeight(Bold).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				want := Regular
				if set {
					want = Bold
				}
				if leaf.cold.text.weight != want {
					t.Fatalf("weight = %v, want %v", leaf.cold.text.weight, want)
				}
			},
		},
		{
			name:  "LineHeight",
			style: NewStyle().LineHeight(1.75).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				want := float32(0)
				if set {
					want = 1.75
				}
				if leaf.cold.text.lineHeight != want {
					t.Fatalf("lineHeight = %v, want %v", leaf.cold.text.lineHeight, want)
				}
			},
		},
		{
			name:  "FontFamily",
			style: NewStyle().Mono().Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				var want familyID
				if set {
					want = monoFamilyID()
				}
				if leaf.cold.text.family != want {
					t.Fatalf("family = %v, want %v", leaf.cold.text.family, want)
				}
			},
		},
		{
			name:  "TextAlign",
			style: NewStyle().TextAlign(End).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				var want Align
				if set {
					want = End
				}
				if leaf.cold.text.textAlign != want {
					t.Fatalf("textAlign = %v, want %v", leaf.cold.text.textAlign, want)
				}
			},
		},
		{
			name:  "LayoutDirection",
			style: NewStyle().LayoutDirection(LayoutDirectionRightToLeft).Build(),
			check: func(t *testing.T, _ *App, leaf *RenderNode, set bool) {
				t.Helper()
				want := LayoutDirectionLeftToRight
				if set {
					want = LayoutDirectionRightToLeft
				}
				if leaf.effectiveLayoutDir() != want {
					t.Fatalf("layoutDir = %v, want %v", leaf.effectiveLayoutDir(), want)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, tree, pipe := newTestPipeline()
			active := NewState(true)
			rootEl := Func(func(cx *Cx) Element {
				parent := Div(Div(Text("item")))
				if active.Get(cx) {
					parent.Style(tc.style)
				}
				return parent
			})
			pipe.runSyncFrame(rootEl, 200, 100, 1)
			leaf := tree.rootNode().children[0].children[0].children[0]
			tc.check(t, app, leaf, true)
			active.Set(false)
			pipe.runSyncFrame(rootEl, 200, 100, 1)
			tc.check(t, app, leaf, false)
		})
	}

	t.Run("ControlSize diffInheritedMask and inheritFromCleanNode", func(t *testing.T) {
		compact := NewStyle().ControlSize(ControlSizeCompact).Build()
		large := NewStyle().ControlSize(ControlSizeLarge).Build()
		if mask := diffInheritedMask(nil, false, Color{}, &compact.spec.core, false, Color{}); mask&inhControlSize == 0 {
			t.Fatalf("expected inhControlSize on set, got %#x", mask)
		}
		if mask := diffInheritedMask(&compact.spec.core, false, Color{}, &large.spec.core, false, Color{}); mask&inhControlSize == 0 {
			t.Fatalf("expected inhControlSize on change, got %#x", mask)
		}
		if mask := diffInheritedMask(&large.spec.core, false, Color{}, nil, false, Color{}); mask&inhControlSize == 0 {
			t.Fatalf("expected inhControlSize on withdrawal, got %#x", mask)
		}
		_, tree, pipe := newTestPipeline()
		rootEl := Div(Text("cs")).Style(compact)
		pipe.runSyncFrame(rootEl, 200, 100, 1)
		got := inheritFromCleanNode(tree.rootNode(), baseInheritedStyleCtx(LightTheme(), LayoutDirectionLeftToRight))
		if got.controlSize != ControlSizeCompact {
			t.Fatalf("inheritFromCleanNode controlSize = %v, want ControlSizeCompact", got.controlSize)
		}
	})
}
