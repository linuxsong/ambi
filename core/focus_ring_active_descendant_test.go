package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestFocusRingActiveDescendantModeNormalization(t *testing.T) {
	if normalizeFocusRingMode(FocusRingActiveDescendant) != FocusRingActiveDescendant {
		t.Fatal("FocusRingActiveDescendant did not survive style normalization")
	}
	var nilPipeline *framePipeline
	if focus, visible := nilPipeline.predictSettledFocusState(&RenderNode{}); focus.Valid() || visible {
		t.Fatal("nil pipeline predicted a visible focus target")
	}
	withoutWindow := &framePipeline{tree: newTreeStore(NewApp())}
	if focus, visible := withoutWindow.predictSettledFocusState(&RenderNode{}); focus.Valid() || visible {
		t.Fatal("windowless pipeline predicted a visible focus target")
	}
}

func activeDescendantTestHeadless(t *testing.T, root Element) *headlessCore {
	t.Helper()
	return newOverlayOracleHeadless(t, corebridge.HeadlessConfig{Root: root, Width: 400, Height: 400})
}

func focusRingTargetForTest(n *RenderNode, isRoot bool) paintedFocusRingTarget {
	return paintedFocusRingTarget{nodeID: n.id, isRoot: isRoot}
}

func requireFrameFocusRing(t *testing.T, got frameFocusRing, want paintedFocusRingTarget, wantHandoff bool) {
	t.Helper()
	if got.target != want || got.handoff != wantHandoff {
		t.Fatalf("focus ring = %+v, want target=%+v handoff=%v", got, want, wantHandoff)
	}
}

func TestFocusRingActiveDescendantResolveTruthTable(t *testing.T) {
	hostRef, normalRef, noneRef := NewRef(), NewRef(), NewRef()
	disabledRef, semDisabledRef, emptyRef := NewRef(), NewRef(), NewRef()
	nestedRef, outsideRef := NewRef(), NewRef()
	rowStyle := NewStyle().Width(50).Height(20).Build()
	root := Column(
		WithSemantics(
			NewSemantics().Role(RoleListBox).ActiveDescendant(normalRef).Build(),
			Div().ID("ad-host").Ref(hostRef).Focusable(true).Style(
				NewStyle().Width(180).Height(300).FocusRing(FocusRingActiveDescendant).Build(),
			).Children(
				Div().Ref(normalRef).Style(rowStyle),
				Div().Ref(noneRef).Style(NewStyle().Width(50).Height(20).FocusRing(FocusRingNone).Build()),
				Div().Ref(disabledRef).Disabled(true).Style(rowStyle),
				WithSemantics(NewSemantics().Disabled(true).Build(), Div().Ref(semDisabledRef).Style(rowStyle)),
				Div().Ref(emptyRef).Style(NewStyle().Width(0).Height(0).Build()),
				Div().Style(NewStyle().Width(60).Height(30).Build()).Child(
					Div().Ref(nestedRef).Style(rowStyle),
				),
			),
		),
		Div().Ref(outsideRef).Focusable(true).Style(rowStyle),
	)
	hc := activeDescendantTestHeadless(t, root)
	p := hc.win.pipeline
	host := p.tree.arena.resolve(hostRef.NodeID())
	normal := p.tree.arena.resolve(normalRef.NodeID())
	outside := p.tree.arena.resolve(outsideRef.NodeID())
	spec := nodeSemSpec(host)
	hc.win.focus.nodeID = host.id
	hc.win.focus.focusVisible = true
	hc.win.active = true
	rootTarget := focusRingTargetForTest(host, true)
	lineTarget := focusRingTargetForTest(normal, false)

	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), lineTarget, false)
	spec.activeDescendant = nil
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), rootTarget, false)
	spec.activeDescendant = NewRef()
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	spec.activeDescendant = outsideRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), rootTarget, false)
	spec.activeDescendant = hostRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), rootTarget, false)
	spec.activeDescendant = disabledRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), rootTarget, false)
	spec.activeDescendant = semDisabledRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), focusRingTargetForTest(p.tree.arena.resolve(semDisabledRef.NodeID()), false), false)
	spec.activeDescendant = noneRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	spec.activeDescendant = emptyRef
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)

	spec.activeDescendant = normalRef
	normal.flags |= flagDead
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	normal.flags &^= flagDead
	normal.flags |= flagHidden
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	normal.flags &^= flagHidden
	normal.opacity = 0
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	normal.opacity = 1

	nested := p.tree.arena.resolve(nestedRef.NodeID())
	nestedParent := nested.parentPtr
	spec.activeDescendant = nestedRef
	nestedParent.flags |= flagHidden
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	nestedParent.flags &^= flagHidden
	nestedParent.opacity = 0
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	nestedParent.opacity = 1

	spec.activeDescendant = NewRef()
	hc.win.focus.nodeID = outside.id
	hc.win.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: host.id, visible: true}
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, true)
	spec.activeDescendant = nil
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), rootTarget, true)
	hc.win.focus.pending = pendingFocusIntent{}
	hc.win.focus.nodeID = host.id

	hc.win.active = false
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	hc.win.active = true
	hc.win.focus.focusVisible = false
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	hc.win.focus.focusVisible = true
	host.flags |= flagHidden
	requireFrameFocusRing(t, p.resolveFrameFocusRing(p.tree.rootNode()), paintedFocusRingTarget{}, false)
	host.flags &^= flagHidden
}

func TestPaintInsetFocusRingGeometry(t *testing.T) {
	th := *LightTheme()
	th.Focus = RGB(0x123456)
	for _, tc := range []struct {
		d       float32
		wantBW  float32
		wantLen int
	}{
		{d: 0, wantLen: 0},
		{d: 1, wantBW: 0.25, wantLen: 1},
		{d: 2, wantBW: 0.5, wantLen: 1},
		{d: 4, wantBW: 1, wantLen: 1},
		{d: 6, wantBW: 2, wantLen: 1},
	} {
		sc := &scene.Scene{Width: 200, Height: 200}
		base := Rect{X: 10, Y: 20, Width: tc.d, Height: 10}
		paintInsetFocusRing(sc, base, [4]float32{8, 0, 3, -2}, &th, false)
		if len(sc.Quads) != tc.wantLen {
			t.Fatalf("d=%v quad count=%d, want %d", tc.d, len(sc.Quads), tc.wantLen)
		}
		if tc.wantLen == 0 {
			continue
		}
		q := sc.Quads[0]
		inset := min(float32(1), tc.d/4)
		wantRect := toSceneRect(insetRect(base, inset))
		if q.Bounds != wantRect || q.BorderWidth != tc.wantBW {
			t.Fatalf("d=%v quad bounds=%+v bw=%v, want bounds=%+v bw=%v", tc.d, q.Bounds, q.BorderWidth, wantRect, tc.wantBW)
		}
		for i, radius := range q.Radii {
			if radius < 0 {
				t.Fatalf("d=%v radius[%d]=%v, want non-negative", tc.d, i, radius)
			}
		}
	}

	transparent := th
	transparent.Focus = Transparent
	sc := &scene.Scene{}
	paintInsetFocusRing(sc, Rect{Width: 20, Height: 20}, [4]float32{}, &transparent, false)
	paintInsetFocusRing(sc, Rect{Width: 20, Height: 20}, [4]float32{}, nil, false)
	if len(sc.Quads) != 0 {
		t.Fatal("nil or transparent theme must not emit a focus ring")
	}

	sc = &scene.Scene{Width: 200, Height: 200}
	base := Rect{Width: 20, Height: 20}
	paintInsetFocusRing(sc, base, [4]float32{6, 6, 6, 6}, &th, true)
	if len(sc.Quads) != 2 {
		t.Fatalf("private inset ring emitted %d quads, want visible ring and mask", len(sc.Quads))
	}
	if sc.Quads[0].Bounds != sc.Quads[1].Bounds || sc.Quads[0].Radii != sc.Quads[1].Radii {
		t.Fatalf("private mask geometry differs from ring: %+v vs %+v", sc.Quads[0], sc.Quads[1])
	}

	bounds := Rect{Width: 100, Height: 80}
	border := [4]float32{3, 5, 7, 11}
	radii := insetBorderFocusRingRadii(bounds, border, [4]float32{30, 20, 10, 4})
	for i, radius := range radii {
		if radius < 0 {
			t.Fatalf("inset border radius[%d]=%v, want non-negative", i, radius)
		}
	}
}

func TestShouldRevealFocusVisibleOnKey(t *testing.T) {
	plain := &RenderNode{kind: kindDiv}
	editable := &RenderNode{kind: kindEditableText}
	textDiv := &RenderNode{kind: kindDiv, cold: &nodeCold{interact: &interactCold{onTextInput: func(*Cx, string) {}}}}
	for _, tc := range []struct {
		name string
		ev   KeyEvent
		fn   *RenderNode
		want bool
	}{
		{name: "empty", ev: KeyEvent{}, fn: plain},
		{name: "invalid", ev: KeyEvent{Key: "not-a-key"}, fn: plain},
		{name: "escape", ev: KeyEvent{Key: KeyEscape}, fn: plain},
		{name: "nil target", ev: KeyEvent{Key: "a"}},
		{name: "editable", ev: KeyEvent{Key: KeyDown}, fn: editable},
		{name: "printable", ev: KeyEvent{Key: "a"}, fn: plain, want: true},
		{name: "shift printable", ev: KeyEvent{Key: "a", Modifiers: ModifierShift}, fn: plain, want: true},
		{name: "enter", ev: KeyEvent{Key: KeyEnter}, fn: plain, want: true},
		{name: "command shortcut", ev: KeyEvent{Key: "s", Modifiers: ModifierCommand}, fn: plain},
		{name: "control shortcut", ev: KeyEvent{Key: "c", Modifiers: ModifierControl}, fn: plain},
		{name: "control down", ev: KeyEvent{Key: KeyDown, Modifiers: ModifierControl}, fn: plain, want: true},
		{name: "alt right", ev: KeyEvent{Key: KeyRight, Modifiers: ModifierAlt}, fn: plain, want: true},
		{name: "command home", ev: KeyEvent{Key: KeyHome, Modifiers: ModifierCommand}, fn: plain, want: true},
		{name: "control space", ev: KeyEvent{Key: KeySpace, Modifiers: ModifierControl}, fn: textDiv, want: true},
		{name: "text div printable", ev: KeyEvent{Key: "a"}, fn: textDiv},
		{name: "text div shift printable", ev: KeyEvent{Key: "a", Modifiers: ModifierShift}, fn: textDiv},
		{name: "text div space", ev: KeyEvent{Key: KeySpace}, fn: textDiv},
		{name: "text div down", ev: KeyEvent{Key: KeyDown}, fn: textDiv, want: true},
		{name: "text div enter", ev: KeyEvent{Key: KeyEnter}, fn: textDiv, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRevealFocusVisibleOnKey(tc.ev, tc.fn); got != tc.want {
				t.Fatalf("shouldRevealFocusVisibleOnKey(%+v)=%v, want %v", tc.ev, got, tc.want)
			}
		})
	}
}

func paintedFocusRingQuadsForTest(p *framePipeline) []scene.Quad {
	return paintedFocusRingQuadsWithTheme(p, p.tree.app.Theme())
}

func paintedFocusRingQuadsWithTheme(p *framePipeline, th *Theme) []scene.Quad {
	focusColor := toSceneColor(th.Focus.Resolve(th))
	var out []scene.Quad
	for _, q := range p.render.presentedScene().Quads {
		if q.BorderWidth > 0 && q.BorderColor == focusColor {
			out = append(out, q)
		}
	}
	return out
}

func requireOnlyInsetFocusRing(t *testing.T, p *framePipeline, n *RenderNode, isRoot bool) {
	t.Helper()
	requireOnlyInsetFocusRingWithTheme(t, p, n, isRoot, p.tree.app.Theme())
}

func requireOnlyInsetFocusRingWithTheme(t *testing.T, p *framePipeline, n *RenderNode, isRoot bool, th *Theme) {
	t.Helper()
	quads := paintedFocusRingQuadsWithTheme(p, th)
	if len(quads) != 1 {
		t.Fatalf("painted focus ring count=%d, want 1: %+v", len(quads), quads)
	}
	rs, _ := n.effectiveResolvedStyle()
	radii := resolvedRadii(rs, n.effectiveLayoutDir())
	baseRect := n.bounds
	if isRoot {
		borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
		baseRect = paddingBoxRect(n.bounds, borderW)
		radii = insetBorderFocusRingRadii(n.bounds, borderW, radii)
	}
	d := min(baseRect.Width, baseRect.Height)
	inset := min(float32(1), d/4)
	bw := min(focusRingWidth, d/2-inset)
	wantRect := toSceneRect(insetRect(baseRect, inset))
	wantRadii := scene.NormalizeRadii(toSceneRect(baseRect), radii)
	for i := range wantRadii {
		wantRadii[i] = max(0, wantRadii[i]-inset)
	}
	if quads[0].Bounds != wantRect || quads[0].BorderWidth != bw || quads[0].Radii != wantRadii {
		t.Fatalf("inset focus ring = %+v, want bounds %+v bw %v radii %+v", quads[0], wantRect, bw, wantRadii)
	}
}

func requireNoPaintedFocusRing(t *testing.T, p *framePipeline) {
	t.Helper()
	if quads := paintedFocusRingQuadsForTest(p); len(quads) != 0 {
		t.Fatalf("unexpected painted focus rings: %+v", quads)
	}
}

func TestFocusRingActiveDescendantPaintSwitchRebindAndActivation(t *testing.T) {
	hostRef := NewRef()
	activeA, activeB := NewRef(), NewRef()
	active := NewState(activeA)
	rebind := NewState(false)
	hostStyle := NewStyle().Width(160).Height(100).FocusRing(FocusRingActiveDescendant).Build()
	rowStyle := NewStyle().Width(140).Height(30).Background(RGB(0x334455)).Build()
	root := Func(func(cx *Cx) Element {
		rowA := Div().ID("row-a").Style(rowStyle)
		rowB := Div().ID("row-b").Style(rowStyle)
		if rebind.Get(cx) {
			rowA.Ref(activeB)
		} else {
			rowA.Ref(activeA)
			rowB.Ref(activeB)
		}
		return WithSemantics(
			NewSemantics().Role(RoleListBox).ActiveDescendant(active.Get(cx)).Build(),
			Div().Ref(hostRef).Focusable(true).Style(hostStyle).Children(rowA, rowB),
		)
	})
	hc := activeDescendantTestHeadless(t, root)
	p := hc.win.pipeline
	rowA := findNodeByID(p.tree.rootNode(), "row-a")
	paints := p.counters.Paints
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	expectFocusNode(t, hc, hostRef, "initial Tab")
	if p.counters.Paints != paints+1 {
		t.Fatalf("initial focus paints %d -> %d, want one frame", paints, p.counters.Paints)
	}
	requireOnlyInsetFocusRing(t, p, rowA, false)
	if rowA.inkBounds != rowA.bounds {
		t.Fatalf("active descendant ring expanded ink bounds: ink=%+v bounds=%+v", rowA.inkBounds, rowA.bounds)
	}
	hc.Settle()
	paints = p.counters.Paints
	hc.Settle()
	if p.counters.Paints != paints {
		t.Fatalf("steady active descendant frame repainted %d -> %d", paints, p.counters.Paints)
	}

	active.Set(activeB)
	hc.Settle()
	if p.counters.Paints != paints+1 {
		t.Fatalf("A to B paints %d -> %d, want one frame", paints, p.counters.Paints)
	}
	rowB := findNodeByID(p.tree.rootNode(), "row-b")
	requireOnlyInsetFocusRing(t, p, rowB, false)
	paints = p.counters.Paints
	rebind.Set(true)
	hc.Settle()
	if p.counters.Paints != paints+1 {
		t.Fatalf("same Ref rebind paints %d -> %d, want one frame", paints, p.counters.Paints)
	}
	rowA = findNodeByID(p.tree.rootNode(), "row-a")
	requireOnlyInsetFocusRing(t, p, rowA, false)
	assertNoVerifyErr(t, hc)

	hc.SetWindowActive(false)
	hc.Settle()
	requireNoPaintedFocusRing(t, p)
	hc.SetWindowActive(true)
	hc.Settle()
	requireOnlyInsetFocusRing(t, p, rowA, false)
	assertNoVerifyErr(t, hc)
}

func TestFocusRingActiveDescendantHandoffSuppressesLegacyRing(t *testing.T) {
	autoRef, hostRef, missingRef := NewRef(), NewRef(), NewRef()
	root := Column(
		Div().Ref(autoRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
		WithSemantics(
			NewSemantics().Role(RoleListBox).ActiveDescendant(missingRef).Build(),
			Div().Ref(hostRef).Focusable(true).Style(
				NewStyle().Width(120).Height(60).FocusRing(FocusRingActiveDescendant).Build(),
			),
		),
	)
	hc := newTestCore(t, root, withSize(400, 400), withVerifyIncremental(true))
	p := hc.win.pipeline
	sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
	expectFocusNode(t, hc, autoRef, "initial Auto focus")
	if len(paintedFocusRingQuadsForTest(p)) != 1 || p.lastPaintedFocusRingSuppressed {
		t.Fatalf("initial Auto focus: rings=%d suppressed=%v, want 1 / false",
			len(paintedFocusRingQuadsForTest(p)), p.lastPaintedFocusRingSuppressed)
	}

	// Transition false -> true: immediate handoff frame (before focus settlement completes)
	// must repaint once to suppress the legacy focus ring even when old and new targets are zero.
	paints := p.counters.Paints
	hc.Focus(uint64(hostRef.NodeID()))
	hc.Frame()
	if p.counters.Paints != paints+1 || !p.lastPaintedFocusRingSuppressed {
		t.Fatalf("handoff frame false->true: paints %d->%d suppressed=%v, want +1 / true",
			paints, p.counters.Paints, p.lastPaintedFocusRingSuppressed)
	}
	requireNoPaintedFocusRing(t, p)
	assertInFrameVerifyClean(t, hc)

	// Settling completes focus transfer to hostRef; handoff ends and suppression resets to false.
	hc.Settle()
	expectFocusNode(t, hc, hostRef, "active descendant handoff")
	if p.lastPaintedFocusRingSuppressed {
		t.Fatal("settled active descendant frame should clear lastPaintedFocusRingSuppressed")
	}
	requireNoPaintedFocusRing(t, p)
	assertInFrameVerifyClean(t, hc)

	// Steady false -> false frame must not repaint.
	paints = p.counters.Paints
	hc.Frame()
	if p.counters.Paints != paints || p.lastPaintedFocusRingSuppressed {
		t.Fatalf("steady false->false repainted: paints %d->%d suppressed=%v",
			paints, p.counters.Paints, p.lastPaintedFocusRingSuppressed)
	}

	// Returning focus to the legacy Auto target restores the legacy focus ring cleanly.
	hc.Focus(uint64(autoRef.NodeID()))
	hc.Settle()
	expectFocusNode(t, hc, autoRef, "return to legacy Auto focus")
	if len(paintedFocusRingQuadsForTest(p)) != 1 || p.lastPaintedFocusRingSuppressed {
		t.Fatalf("return to Auto: rings=%d suppressed=%v, want 1 / false",
			len(paintedFocusRingQuadsForTest(p)), p.lastPaintedFocusRingSuppressed)
	}
	assertInFrameVerifyClean(t, hc)

	// Empty-root publish clears lastPaintedFocusRingSuppressed.
	hc.Focus(uint64(hostRef.NodeID()))
	hc.Frame()
	if !p.lastPaintedFocusRingSuppressed {
		t.Fatal("expected lastPaintedFocusRingSuppressed=true before empty-root publish")
	}
	p.rootEl = nil
	p.tree.rootSub.state = computedDirty
	p.runSyncFrame(nil, 400, 400, 1)
	if p.lastPaintedFocusRingSuppressed {
		t.Fatal("commitEmptyRootPublish must clear lastPaintedFocusRingSuppressed")
	}
	assertInFrameVerifyClean(t, hc)

	// Isolated latch-transition check (without other dirty flags) locking both
	// true->true zero-repaint and true->false repaint restoration directly to
	// overlay_phase.go's suppression comparison.
	t.Run("suppression_latch_transitions_without_other_dirty_flags", func(t *testing.T) {
		auto2, host2, missing2 := NewRef(), NewRef(), NewRef()
		hc2 := newTestCore(t, Column(
			Div().Ref(auto2).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			WithSemantics(
				NewSemantics().Role(RoleListBox).ActiveDescendant(missing2).Build(),
				Div().Ref(host2).Focusable(true).Style(
					NewStyle().Width(120).Height(60).FocusRing(FocusRingActiveDescendant).Build(),
				),
			),
		), withSize(400, 400), withVerifyIncremental(false))
		p2 := hc2.win.pipeline
		sendKeyAndSettle(hc2, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc2, auto2, "isolated initial Auto focus")

		// true -> true: already-suppressed latch with pending handoff to missing target
		// must not force an extra repaint when nothing else is dirty.
		p2.lastPaintedFocusRingSuppressed = true
		p2.render.visualStale = false
		p2.tree.rootNode().dirty = 0
		paintsBefore := p2.counters.Paints
		hc2.Focus(uint64(host2.NodeID()))
		hc2.Frame()
		if p2.counters.Paints != paintsBefore {
			t.Fatalf("true->true handoff repainted unnecessarily: paints %d->%d", paintsBefore, p2.counters.Paints)
		}

		// Reset focus back to auto2 and verify true -> false (cancelled handoff via
		// re-focusing the already-focused Auto target) enters executeFramePipeline
		// without any paint/tree dirty flags and forces a repaint solely via
		// lastPaintedFocusRingSuppressed != suppressesLegacyFocusRing.
		hc2.Focus(uint64(auto2.NodeID()))
		hc2.Settle()
		expectFocusNode(t, hc2, auto2, "isolated restored Auto focus")
		p2.lastPaintedFocusRingSuppressed = true
		p2.render.visualStale = false
		p2.tree.rootNode().dirty = 0
		paintsBefore = p2.counters.Paints
		hc2.Focus(uint64(auto2.NodeID()))
		hc2.Frame()
		if p2.counters.Paints != paintsBefore+1 || p2.lastPaintedFocusRingSuppressed {
			t.Fatalf("true->false latch mismatch failed to repaint/reset: paints %d->%d suppressed=%v",
				paintsBefore, p2.counters.Paints, p2.lastPaintedFocusRingSuppressed)
		}
		if len(paintedFocusRingQuadsForTest(p2)) != 1 {
			t.Fatalf("true->false repaint did not restore legacy Auto focus ring: rings=%d",
				len(paintedFocusRingQuadsForTest(p2)))
		}
	})
}

func TestCommittedRingVisibleAcrossLegacyModes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		root  Element
		focus func(*testing.T, *headlessCore)
	}{
		{
			name: "auto",
			root: Div().ID("auto").Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			focus: func(t *testing.T, hc *headlessCore) {
				t.Helper()
				sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
			},
		},
		{
			name: "within",
			root: Div().Style(NewStyle().Width(120).Height(60).FocusRing(FocusRingWithin).Build()).Child(
				Div().Focusable(true).Style(NewStyle().Width(80).Height(30).FocusRing(FocusRingNone).Build()),
			),
			focus: func(t *testing.T, hc *headlessCore) {
				t.Helper()
				sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
			},
		},
		{
			name: "transparent host",
			root: WithID("transparent", SelectionScope(Func(func(*Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			}))),
			focus: func(t *testing.T, hc *headlessCore) {
				t.Helper()
				info, err := hc.Inspect("transparent")
				if err != nil {
					t.Fatal(err)
				}
				hc.Focus(info.NodeID)
				hc.Settle()
			},
		},
		{
			name: "rich text link",
			root: Rich(Span("focused link").Link(func(*Cx) {})).Style(NewStyle().Width(180).Build()),
			focus: func(t *testing.T, hc *headlessCore) {
				t.Helper()
				sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc := activeDescendantTestHeadless(t, tc.root)
			tc.focus(t, hc)
			p := hc.win.pipeline
			if !hc.FocusVisible() || len(paintedFocusRingQuadsForTest(p)) == 0 {
				t.Fatal("focused mode did not paint its initial ring")
			}
			hc.SetWindowActive(false)
			hc.Settle()
			requireNoPaintedFocusRing(t, p)
			hc.SetWindowActive(true)
			hc.Settle()
			if len(paintedFocusRingQuadsForTest(p)) == 0 {
				t.Fatal("window activation did not restore focus ring")
			}
			assertNoVerifyErr(t, hc)
		})
	}
}

func TestMaybeRevealFocusVisibleOnKeyWithoutFocusTransaction(t *testing.T) {
	ref := NewRef()
	focusEvents, blurEvents := 0, 0
	root := Div().Ref(ref).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()).
		OnFocus(func(*Cx) { focusEvents++ }).
		OnBlur(func(*Cx) { blurEvents++ }).
		OnKeyDown(func(*Cx, KeyEvent) bool { return true })
	hc := activeDescendantTestHeadless(t, root)
	sendMouseClickNode(t, hc, ref)
	if hc.FocusVisible() {
		t.Fatal("pointer focus must start with focusVisible=false")
	}
	seq := hc.win.focus.pendingSeq
	renders := hc.win.pipeline.counters.Renders
	sendKeyAndSettle(hc, KeyEvent{Key: KeyDown})
	if !hc.FocusVisible() {
		t.Fatal("consumed L1 key did not restore focusVisible")
	}
	if hc.win.focus.pendingSeq != seq || hc.win.pipeline.counters.Renders != renders {
		t.Fatalf("key reveal changed focus transaction: seq %d->%d renders %d->%d", seq, hc.win.focus.pendingSeq, renders, hc.win.pipeline.counters.Renders)
	}
	if focusEvents != 1 || blurEvents != 0 {
		t.Fatalf("key reveal emitted focus callbacks: focus=%d blur=%d", focusEvents, blurEvents)
	}

	n := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
	hc.win.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: n.id}
	hc.win.maybeRevealFocusVisibleOnKey(KeyEvent{Key: KeyDown}, n)
	if !hc.win.focus.pending.visible {
		t.Fatal("visible keyboard focus did not upgrade its pending non-Blur intent")
	}
	hc.win.focus.focusVisible = false
	hc.win.focus.pending = pendingFocusIntent{kind: focusIntentNode, nodeID: n.id}
	hc.win.maybeRevealFocusVisibleOnKey(KeyEvent{Key: "a", Modifiers: ModifierShift}, n)
	if !hc.win.focus.focusVisible || !hc.win.focus.pending.visible {
		t.Fatal("key reveal did not upgrade current visibility and pending pointer intent")
	}
	const wantDirty = dirtyStyle | dirtyPaint | dirtySummary | dirtySemantics
	if n.dirty&wantDirty != wantDirty || n.dirty&dirtyReconcile != 0 {
		t.Fatalf("key reveal dirty mask=%#x, want visual bits without reconcile", n.dirty)
	}
	if hc.win.focus.pendingSeq != seq || focusEvents != 1 || blurEvents != 0 {
		t.Fatal("direct key reveal advanced focus sequence or callbacks")
	}

	hc.win.focus.focusVisible = false
	hc.win.focus.pending = pendingFocusIntent{kind: focusIntentBlur}
	hc.win.maybeRevealFocusVisibleOnKey(KeyEvent{Key: KeyDown}, n)
	if hc.win.focus.pending.visible {
		t.Fatal("key reveal must not upgrade a pending Blur intent")
	}
}

func TestMaybeRevealFocusVisibleOnKeyNegativeIntegration(t *testing.T) {
	for _, tc := range []struct {
		name string
		root func(*Ref) Element
		key  KeyEvent
		want bool
	}{
		{
			name: "command shortcut",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())
			},
			key: KeyEvent{Key: "s", Modifiers: ModifierCommand},
		},
		{
			name: "escape",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())
			},
			key: KeyEvent{Key: KeyEscape},
		},
		{
			name: "editable printable",
			root: func(ref *Ref) Element {
				return EditableText(EditableTextSpec{State: NewTextFieldState("text")}).Ref(ref).
					Style(NewStyle().Width(100).Height(30).Build())
			},
			key: KeyEvent{Key: "a"},
		},
		{
			name: "text input printable",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).OnTextInput(func(*Cx, string) {}).
					Style(NewStyle().Width(80).Height(30).Build())
			},
			key: KeyEvent{Key: "a"},
		},
		{
			name: "text input space",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).OnTextInput(func(*Cx, string) {}).
					Style(NewStyle().Width(80).Height(30).Build())
			},
			key: KeyEvent{Key: KeySpace},
		},
		{
			name: "text input navigation",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).OnTextInput(func(*Cx, string) {}).
					Style(NewStyle().Width(80).Height(30).Build())
			},
			key:  KeyEvent{Key: KeyDown},
			want: true,
		},
		{
			name: "text input control space",
			root: func(ref *Ref) Element {
				return Div().Ref(ref).Focusable(true).OnTextInput(func(*Cx, string) {}).
					Style(NewStyle().Width(80).Height(30).Build())
			},
			key:  KeyEvent{Key: KeySpace, Modifiers: ModifierControl},
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := NewRef()
			hc := activeDescendantTestHeadless(t, tc.root(ref))
			sendMouseClickNode(t, hc, ref)
			sendKeyAndSettle(hc, tc.key)
			if hc.FocusVisible() != tc.want {
				t.Fatalf("FocusVisible=%v after %+v, want %v", hc.FocusVisible(), tc.key, tc.want)
			}
		})
	}
}

func TestFocusRingActiveDescendantRootGeometryPrivacyAndScrollOrder(t *testing.T) {
	hostRef := NewRef()
	childColor := RGB(0x12ab34)
	th := *LightTheme()
	th.Focus = RGB(0xef0077)
	root := WithTheme(&th, WithSemantics(
		NewSemantics().Role(RoleListBox).Build(),
		Div().Ref(hostRef).Focusable(true).Private().Style(NewStyle().
			Width(120).Height(80).
			BorderTopWidth(2).BorderRightWidth(4).BorderBottomWidth(6).BorderLeftWidth(8).
			BorderColor(RGB(0x101010)).
			RadiusTopStart(20).RadiusTopEnd(4).RadiusBottomEnd(12).RadiusBottomStart(8).
			LayoutDirection(LayoutDirectionRightToLeft).
			OverflowScroll().ScrollbarVisibility(ScrollbarVisibilityVisible).
			FocusRing(FocusRingActiveDescendant).Build(),
		).Child(Div().Style(NewStyle().Width(200).Height(180).Background(childColor).Build())),
	))
	hc := activeDescendantTestHeadless(t, root)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
	p := hc.win.pipeline
	host := p.tree.arena.resolve(hostRef.NodeID())
	requireOnlyInsetFocusRingWithTheme(t, p, host, true, &th)
	sc := p.render.presentedScene()
	focusColor := toSceneColor(th.Focus.Resolve(&th))
	ringIdx, childIdx, scrollbarIdx := -1, -1, -1
	scrollbarColor := th.BorderStrong.Resolve(&th)
	scrollbarColor.A *= scrollbarBaseAlpha
	for i, q := range sc.Quads {
		if q.BorderColor == focusColor && q.BorderWidth > 0 {
			ringIdx = i
		}
		if q.Fill == toSceneColor(childColor.Resolve(&th)) {
			childIdx = i
		}
		if q.Fill == toSceneColor(scrollbarColor) {
			scrollbarIdx = i
		}
	}
	if childIdx < 0 || ringIdx < 0 || scrollbarIdx < 0 || !(childIdx < ringIdx && ringIdx < scrollbarIdx) {
		t.Fatalf("draw order child=%d root ring=%d scrollbar=%d, want child < ring < scrollbar", childIdx, ringIdx, scrollbarIdx)
	}
	ring := sc.Quads[ringIdx]
	foundMask := false
	for _, q := range sc.Quads[ringIdx+1:] {
		if q.Bounds == ring.Bounds && q.Radii == ring.Radii && q.Fill.A == 0 && q.BorderWidth == 0 {
			foundMask = true
			break
		}
	}
	if !foundMask {
		t.Fatal("private root ring is missing its matching rounded redaction mask")
	}
	assertNoVerifyErr(t, hc)
}

func TestFocusRingActiveDescendantScrollClipWithoutRootFallback(t *testing.T) {
	hostRef, rowRef := NewRef(), NewRef()
	ctrl := NewScrollController()
	root := WithSemantics(
		NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
		Div().Ref(hostRef).Focusable(true).ScrollController(ctrl).Style(NewStyle().
			Width(100).Height(60).OverflowYScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).
			FocusRing(FocusRingActiveDescendant).Build(),
		).Child(
			Div().Ref(rowRef).Style(NewStyle().Width(80).Height(30).Build()),
		).Child(
			Div().Style(NewStyle().Width(80).Height(160).Build()),
		),
	)
	hc := activeDescendantTestHeadless(t, root)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
	p := hc.win.pipeline
	row := p.tree.arena.resolve(rowRef.NodeID())
	requireOnlyInsetFocusRing(t, p, row, false)
	sc := p.render.presentedScene()
	ringIdx, scrollbarIdx := -1, -1
	focusColor := toSceneColor(p.tree.app.Theme().Focus.Resolve(p.tree.app.Theme()))
	scrollbarColor := p.tree.app.Theme().BorderStrong.Resolve(p.tree.app.Theme())
	scrollbarColor.A *= scrollbarBaseAlpha
	for i, q := range sc.Quads {
		if q.BorderColor == focusColor && q.BorderWidth > 0 {
			ringIdx = i
		}
		if q.Fill == toSceneColor(scrollbarColor) {
			scrollbarIdx = i
		}
	}
	if ringIdx < 0 || scrollbarIdx < 0 || ringIdx >= scrollbarIdx {
		t.Fatalf("row ring index=%d scrollbar index=%d, want ring below scrollbar", ringIdx, scrollbarIdx)
	}

	ctrl.ScrollToY(p.tree.baseCx(), 100, ScrollOptions{})
	hc.Settle()
	requireNoPaintedFocusRing(t, p)
	if got := p.lastPaintedFocusRing; got != focusRingTargetForTest(row, false) {
		t.Fatalf("clipped row changed committed target to %+v, want row target", got)
	}
	ctrl.ScrollToY(p.tree.baseCx(), 0, ScrollOptions{})
	hc.Settle()
	row = p.tree.arena.resolve(rowRef.NodeID())
	requireOnlyInsetFocusRing(t, p, row, false)
	assertNoVerifyErr(t, hc)
}

func TestFocusRingActiveDescendantWithinAndOverlay(t *testing.T) {
	t.Run("within ancestor does not take over", func(t *testing.T) {
		hostRef, rowRef := NewRef(), NewRef()
		root := Div().Style(NewStyle().Width(180).Height(100).FocusRing(FocusRingWithin).Build()).Child(
			WithSemantics(
				NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
				Div().Ref(hostRef).Focusable(true).Style(
					NewStyle().Width(140).Height(70).FocusRing(FocusRingActiveDescendant).Build(),
				).Child(Div().Ref(rowRef).Style(NewStyle().Width(100).Height(30).Build())),
			),
		)
		hc := activeDescendantTestHeadless(t, root)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		row := hc.win.pipeline.tree.arena.resolve(rowRef.NodeID())
		requireOnlyInsetFocusRing(t, hc.win.pipeline, row, false)
		assertNoVerifyErr(t, hc)
	})

	t.Run("cross overlay target falls back to root", func(t *testing.T) {
		hostRef, overlayRowRef := NewRef(), NewRef()
		position := Point{X: 200, Y: 10}
		root := WithSemantics(
			NewSemantics().Role(RoleListBox).ActiveDescendant(overlayRowRef).Build(),
			Div().Ref(hostRef).Focusable(true).Style(
				NewStyle().Width(140).Height(70).FocusRing(FocusRingActiveDescendant).Build(),
			).Child(Overlay(OverlaySpec{
				Position: &position,
				Content: func(*Cx) Element {
					return Div().Ref(overlayRowRef).Style(NewStyle().Width(60).Height(30).Build())
				},
			})),
		)
		hc := activeDescendantTestHeadless(t, root)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		host := hc.win.pipeline.tree.arena.resolve(hostRef.NodeID())
		requireOnlyInsetFocusRing(t, hc.win.pipeline, host, true)
		assertNoVerifyErr(t, hc)
	})

	t.Run("list inside overlay paints row", func(t *testing.T) {
		hostRef, rowRef := NewRef(), NewRef()
		position := Point{X: 20, Y: 20}
		root := Overlay(OverlaySpec{
			Position: &position,
			Content: func(*Cx) Element {
				return WithSemantics(
					NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
					Div().Ref(hostRef).Focusable(true).Style(
						NewStyle().Width(140).Height(70).FocusRing(FocusRingActiveDescendant).Build(),
					).Child(Div().Ref(rowRef).Style(NewStyle().Width(100).Height(30).Build())),
				)
			},
		})
		hc := activeDescendantTestHeadless(t, root)
		hc.Focus(uint64(hostRef.NodeID()))
		hc.Settle()
		row := hc.win.pipeline.tree.arena.resolve(rowRef.NodeID())
		requireOnlyInsetFocusRing(t, hc.win.pipeline, row, false)
		assertNoVerifyErr(t, hc)
	})
}

func TestFocusRingActiveDescendantErrorBoundaryRestart(t *testing.T) {
	hostRef, rowRef := NewRef(), NewRef()
	row := func() Element {
		return Div().Ref(rowRef).Style(NewStyle().Width(100).Height(30).Build())
	}
	root := WithSemantics(
		NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
		Div().Ref(hostRef).Focusable(true).Style(
			NewStyle().Width(150).Height(80).FocusRing(FocusRingActiveDescendant).Build(),
		).Child(ErrorBoundary(
			func(*Cx) Element { return row() },
			func(error, func()) Element { return row() },
		)),
	)
	hc := newTestCore(t, root, withSize(400, 400), withVerifyIncremental(true))
	p := hc.win.pipeline
	assertInFrameVerifyClean(t, hc)
	originalID := rowRef.NodeID()
	armed := true
	p.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if armed && n.id == originalID {
			armed = false
			panic("active descendant paint restart")
		}
	}
	defer func() { p.tree.beforePaintNode = nil }()
	// The one-shot white-box beforePaintNode hook only runs on the main tree,
	// so disable in-frame oracle strictly for the single fault-injection frame,
	// then re-enable it across all subsequent settlement frames.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	p.verifyIncremental = false
	hc.Frame()
	p.verifyIncremental = true
	hc.Settle()
	if armed {
		t.Fatal("paint fault did not hit the original active descendant")
	}
	if rowRef.NodeID() == originalID {
		t.Fatal("ErrorBoundary fallback did not rebind the active descendant Ref")
	}
	rowNode := p.tree.arena.resolve(rowRef.NodeID())
	requireOnlyInsetFocusRing(t, p, rowNode, false)
	assertInFrameVerifyClean(t, hc)
	assertVerifyClean(t, hc)
}

func TestFocusRingActiveDescendantErrorBoundaryFallbackHandleRestart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		initialRow func(*Ref, *State[bool]) Element
	}{
		{
			name: "unbound ref binds fallback row",
			initialRow: func(_ *Ref, trip *State[bool]) Element {
				return Canvas(func(p *Painter) {
					if trip.Get(p) {
						panic("active descendant fallback handle restart")
					}
				}).ID("initial-row").Style(NewStyle().Width(100).Height(30).Build())
			},
		},
		{
			name: "focus ring none rebinds fallback row",
			initialRow: func(rowRef *Ref, trip *State[bool]) Element {
				return Canvas(func(p *Painter) {
					if trip.Get(p) {
						panic("active descendant fallback handle restart")
					}
				}).ID("initial-row").Ref(rowRef).Style(NewStyle().Width(100).Height(30).FocusRing(FocusRingNone).Build())
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostRef, rowRef := NewRef(), NewRef()
			trip := NewState(false)
			root := WithSemantics(
				NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
				Div().Ref(hostRef).Focusable(true).Style(
					NewStyle().Width(150).Height(80).FocusRing(FocusRingActiveDescendant).Build(),
				).Child(ErrorBoundary(
					func(*Cx) Element { return tc.initialRow(rowRef, trip) },
					func(error, func()) Element {
						return Div().ID("fallback-row").Ref(rowRef).Style(NewStyle().Width(100).Height(30).Build())
					},
				)),
			)
			hc := activeDescendantTestHeadless(t, root)
			p := hc.win.pipeline
			sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
			expectFocusNode(t, hc, hostRef, "initial active descendant host focus")
			requireNoPaintedFocusRing(t, p)
			originalID := findNodeByID(p.tree.rootNode(), "initial-row").id
			paints := p.counters.Paints
			trip.Set(true)
			hc.Frame()
			if p.counters.Paints != paints+1 {
				t.Fatalf("fallback focus ring paints %d -> %d, want one same-frame restart", paints, p.counters.Paints)
			}
			fallback := findNodeByID(p.tree.rootNode(), "fallback-row")
			if fallback == nil || fallback.id == originalID || rowRef.NodeID() != fallback.id {
				t.Fatal("ErrorBoundary fallback did not mount and bind the active descendant row")
			}
			requireOnlyInsetFocusRing(t, p, fallback, false)
			assertNoVerifyErr(t, hc)
		})
	}
}
