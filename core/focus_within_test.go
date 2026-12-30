package core

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func hasOuterFocusRingQuad(sc *scene.Scene, bounds Rect, wantColor Color, th *Theme) bool {
	wantRect := toSceneRect(expandRect(bounds, focusRingWidth))
	wantCol := toSceneColor(wantColor.Resolve(th))
	for _, q := range sc.Quads {
		if q.Bounds == wantRect && q.BorderWidth == focusRingWidth && q.BorderColor == wantCol {
			return true
		}
	}
	return false
}

func TestFocusWithinPseudoClassPrecedenceCursorPartStyleAndOverlayIsolation(t *testing.T) {
	t.Run("precedence_interaction_scope_cursor_and_part_style", func(t *testing.T) {
		cHover := RGB(0x110000)
		cWithin := RGB(0x220000)
		cFocus := RGB(0x330000)
		cActive := RGB(0x440000)
		cDisabled := RGB(0x550000)
		cDrag := RGB(0x660000)
		cOver := RGB(0x770000)

		st := NewStyle().
			Hover(NewStyle().Background(cHover).Build()).
			FocusWithin(NewStyle().Background(cWithin).Cursor(CursorText).Build()).
			FocusWithinFunc(func(sb *StyleBuilder) { sb.BorderColor(cWithin) }).
			Focus(NewStyle().Background(cFocus).Build()).
			Active(NewStyle().Background(cActive).Build()).
			Disabled(NewStyle().Background(cDisabled).Build()).
			Dragging(NewStyle().Background(cDrag).Build()).
			DragOver(NewStyle().Background(cOver).Build()).
			Build()

		// styleSpecEqual detects focusWithin differences.
		stOther := NewStyle().FocusWithin(NewStyle().Background(cHover).Build()).Build()
		if styleSpecEqual(st.spec, stOther.spec) || !styleSpecEqual(st.spec, st.spec) {
			t.Fatal("styleSpecEqual must compare focusWithin slot")
		}

		// mergePartStates preserves focusWithin even when skip flags are set.
		merged := PreparePartStyle(
			PartStyle{Base: st},
			PartStyle{},
			PartSkipHoverActive|PartSkipDisabled,
		)
		if merged.spec == nil || merged.spec.states == nil || merged.spec.states.focusWithin == nil {
			t.Fatal("PreparePartStyle must preserve focusWithin state slot")
		}

		// Verify precedence: Hover < FocusWithin < Focus < Active < Disabled < Dragging < DragOver.
		checkBg := func(flags nodeFlags, want Color) {
			t.Helper()
			n := &RenderNode{declaredStyle: st}
			var dst resolvedStyle
			foldNodeCoreAndStates(n, flags, &dst)
			if got := dst.bg; got != want.Resolve(LightTheme()) {
				t.Fatalf("flags=%#x bg=%+v, want %+v", flags, got, want)
			}
		}
		checkBg(flagHasHover, cHover)
		checkBg(flagHasHover|flagHasFocusWithin, cWithin)
		checkBg(flagHasFocusWithin|flagHasFocus, cFocus)
		checkBg(flagHasFocusWithin|flagHasFocus|flagHasActive, cActive)
		checkBg(flagHasFocusWithin|flagDisabled, cDisabled)
		checkBg(flagHasFocusWithin|flagDisabled|flagHasDragging, cDrag)
		checkBg(flagHasFocusWithin|flagDisabled|flagHasDragging|flagHasDragOver, cOver)

		// Cursor folds focusWithin state properly (both single declaredStyle and styleChain).
		nDecl := &RenderNode{declaredStyle: st}
		cur, hasCur, _, _ := foldCursorAndDisplay(nDecl, flagHasFocusWithin)
		if !hasCur || cur != CursorText {
			t.Fatalf("declaredStyle focusWithin cursor = (%v, %v), want (CursorText, true)", cur, hasCur)
		}
		nChain := &RenderNode{cold: &nodeCold{styleChain: styleChain{s0: st.spec}}}
		cur, hasCur, _, _ = foldCursorAndDisplay(nChain, flagHasFocusWithin)
		if !hasCur || cur != CursorText {
			t.Fatalf("styleChain focusWithin cursor = (%v, %v), want (CursorText, true)", cur, hasCur)
		}

		// flagHasFocusWithin stays in interactionStateMask and is not stripped when disabled or hidden.
		if interactionStateMask&flagHasFocusWithin == 0 {
			t.Fatal("flagHasFocusWithin must be in interactionStateMask")
		}
		if transientPointerStateFlags&flagHasFocusWithin != 0 || disabledStrippedStateFlags&flagHasFocusWithin != 0 {
			t.Fatal("flagHasFocusWithin must not be stripped by hidden or disabled")
		}
		scopeNode := &RenderNode{flags: flagHasFocusWithin | flagInteractionScope}
		if got := nodeScopeInteractionFlags(scopeNode, 0, true, true); got&flagHasFocusWithin == 0 {
			t.Fatalf("nodeScopeInteractionFlags stripped flagHasFocusWithin: %#x", got)
		}
	})

	t.Run("click_and_tab_activate_without_focusVisible_gate_and_stop_at_overlay", func(t *testing.T) {
		outerRef, childRef, ovChildRef := NewRef(), NewRef(), NewRef()
		showOv := NewState(false)
		disableOuter := NewState(false)
		ovColor := RGB(0x0055aa)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                320,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				children := []Element{
					Div().ID("child").Ref(childRef).Focusable(true).
						Style(NewStyle().Width(80).Height(30).Build()),
				}
				if showOv.Get(cx) {
					pos := Point{X: 10, Y: 10}
					children = append(children, Overlay(OverlaySpec{
						Position: &pos,
						Content: func(*Cx) Element {
							return Div().ID("ovChild").Ref(ovChildRef).Focusable(true).
								Style(NewStyle().Width(80).Height(30).Build())
						},
					}))
				}
				return Div().ID("outer").Ref(outerRef).Disabled(disableOuter.Get(cx)).
					InteractionScope(true).
					Style(NewStyle().Width(200).Height(120).
						FocusWithin(NewStyle().Background(ovColor).Cursor(CursorPointer).Build()).Build()).
					Children(children...)
			}),
		})
		defer hc.Close()
		hc.Frame()

		tree := hc.win.pipeline.tree
		outer := tree.arena.resolve(outerRef.NodeID())
		child := tree.arena.resolve(childRef.NodeID())
		if outer.flags&flagHasFocusWithin != 0 || child.flags&flagHasFocusWithin != 0 {
			t.Fatal("initial unfocused nodes must not have flagHasFocusWithin")
		}

		// Pointer click (focusVisible == false) activates :focus-within on child and outer.
		hc.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: child.bounds.X + 5, Y: child.bounds.Y + 5},
		})
		hc.win.sendPointer(PointerEvent{
			Phase:    PointerUp,
			Type:     PointerMouse,
			Button:   PointerButtonPrimary,
			Position: Point{X: child.bounds.X + 5, Y: child.bounds.Y + 5},
		})
		hc.Settle()
		if hc.win.focus.focusVisible {
			t.Fatal("pointer click expected focusVisible=false")
		}
		if outer.flags&flagHasFocusWithin == 0 || child.flags&flagHasFocusWithin == 0 {
			t.Fatalf("pointer click did not set flagHasFocusWithin: outer=%#x child=%#x", outer.flags, child.flags)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after click focus-within failed: %v", err)
		}

		// Disabling outer cascades effDisabled to child, which blurs child and clears focusWithinChain cleanly.
		disableOuter.Set(true)
		hc.Settle()
		if outer.flags&flagHasFocusWithin != 0 || len(tree.focusWithinChain) != 0 {
			t.Fatalf("disabling outer should blur child and clear focusWithin: flags=%#x chain=%v", outer.flags, tree.focusWithinChain)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after disabling outer failed: %v", err)
		}

		// Opening overlay and focusing inside overlay must NOT light up main-tree outer.
		disableOuter.Set(false)
		showOv.Set(true)
		hc.Settle()
		hc.Focus(uint64(ovChildRef.NodeID()))
		hc.Settle()
		if outer.flags&flagHasFocusWithin != 0 {
			t.Fatal("focus inside overlay leaked flagHasFocusWithin to main-tree ancestor")
		}
		if ovChild := tree.arena.resolve(ovChildRef.NodeID()); ovChild == nil || ovChild.flags&flagHasFocusWithin == 0 {
			t.Fatal("focused overlay child must have flagHasFocusWithin on itself")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after overlay focus-within failed: %v", err)
		}

		// Closing overlay drops ovChild from focusWithinChain; chain matches committed focus (and clears on Blur).
		oldOvChildID := ovChildRef.NodeID()
		showOv.Set(false)
		hc.Settle()
		for _, id := range tree.focusWithinChain {
			if id == oldOvChildID {
				t.Fatalf("closing overlay left unmounted ovChild %d in focusWithinChain: %v", oldOvChildID, tree.focusWithinChain)
			}
		}
		if hc.win.focus.nodeID == 0 && len(tree.focusWithinChain) != 0 {
			t.Fatalf("closing overlay with no focus left stale focusWithinChain: %v", tree.focusWithinChain)
		}
		if hc.win.focus.nodeID != 0 && (len(tree.focusWithinChain) == 0 || tree.focusWithinChain[0] != hc.win.focus.nodeID) {
			t.Fatalf("focusWithinChain %v does not match committed focus %d", tree.focusWithinChain, hc.win.focus.nodeID)
		}
		hc.Blur()
		hc.Settle()
		if len(tree.focusWithinChain) != 0 || outer.flags&flagHasFocusWithin != 0 {
			t.Fatalf("Blur left stale focusWithinChain=%v outerFlags=%#x", tree.focusWithinChain, outer.flags)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after overlay close failed: %v", err)
		}
	})
}

func TestFocusRingModeWithinInnermostDynamicThemeAndNoFallthrough(t *testing.T) {
	outerRef, midRef, innerRef, siblingAutoRef, emptyAutoRef, zeroAlphaWrapRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	midMode := NewState(FocusRingWithin)
	innerMode := NewState(FocusRingNone)
	customFocus := RGB(0xdd2266)
	useCustomTheme := NewState(false)
	zeroAlphaTheme := *LightTheme()
	zeroAlphaTheme.Focus = Transparent
	customTheme := *LightTheme()
	customTheme.Focus = customFocus

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                320,
		Height:               240,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			outerContent := Div().ID("outer").Ref(outerRef).Focusable(true).
				Style(NewStyle().Width(260).Height(120).FocusRing(FocusRingWithin).Build()).
				Children(
					Div().ID("mid").Ref(midRef).Focusable(true).
						Style(NewStyle().Width(200).Height(50).FocusRing(midMode.Get(cx)).Build()).
						Children(
							Div().ID("inner").Ref(innerRef).Focusable(true).
								Style(NewStyle().Width(80).Height(30).FocusRing(innerMode.Get(cx)).Build()),
						),
					Div().ID("sibAuto").Ref(siblingAutoRef).Focusable(true).
						Style(NewStyle().Width(80).Height(30).FocusRing(FocusRingAuto).Build()),
					Div().ID("emptyAuto").Ref(emptyAutoRef).Focusable(true).
						Style(NewStyle().Width(0).Height(0).FocusRing(FocusRingAuto).Build()),
					WithTheme(&zeroAlphaTheme, Div().ID("zeroAlpha").Ref(zeroAlphaWrapRef).Focusable(true).
						Style(NewStyle().Width(40).Height(20).FocusRing(FocusRingAuto).Build())),
				)
			if useCustomTheme.Get(cx) {
				return WithTheme(&customTheme, outerContent)
			}
			return outerContent
		}),
	})
	defer hc.Close()
	hc.Frame()

	tree := hc.win.pipeline.tree
	th := hc.app.Theme()
	outer := tree.arena.resolve(outerRef.NodeID())
	mid := tree.arena.resolve(midRef.NodeID())
	inner := tree.arena.resolve(innerRef.NodeID())
	sibAuto := tree.arena.resolve(siblingAutoRef.NodeID())
	emptyAuto := tree.arena.resolve(emptyAutoRef.NodeID())
	zeroAlpha := tree.arena.resolve(zeroAlphaWrapRef.NodeID())

	// 1. Nested FocusRingWithin -> FocusRingWithin -> FocusRingNone: only innermost (mid) gets ring!
	hc.Focus(uint64(innerRef.NodeID()))
	hc.Settle()
	sc := hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, mid.bounds, th.Focus, th) {
		t.Fatal("innermost FocusRingWithin (mid) missing 2px ring")
	}
	if hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, inner.bounds, th.Focus, th) {
		t.Fatal("double ring detected when mid owns FocusRingWithin")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental nested FocusRingWithin failed: %v", err)
	}

	// 2. Dynamically toggle mid from FocusRingWithin -> FocusRingAuto: outer takes over single ring immediately.
	midMode.Set(FocusRingAuto)
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, mid.bounds, th.Focus, th) {
		t.Fatal("switching mid to FocusRingAuto did not hand single ring to outer")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental mid mode change failed: %v", err)
	}

	// 3. Dynamically toggle inner from FocusRingNone -> FocusRingAuto: inner takes ring, outer clears immediately.
	innerMode.Set(FocusRingAuto)
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, inner.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) {
		t.Fatal("switching inner to FocusRingAuto did not clear outer ring")
	}
	// Back to FocusRingNone -> outer reclaims ring; then switch theme color -> outer ring recolors immediately.
	innerMode.Set(FocusRingNone)
	hc.Settle()
	useCustomTheme.Set(true)
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, outer.bounds, customFocus, &customTheme) {
		t.Fatal("local WithTheme change did not refresh FocusRingWithin outer ring color")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental theme switch on FocusRingWithin failed: %v", err)
	}

	// 4. Same-parent focus move None -> Auto clears outer ring; focusing outer (FocusRingWithin) itself draws on outer.
	useCustomTheme.Set(false)
	hc.Focus(uint64(siblingAutoRef.NodeID()))
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, sibAuto.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) {
		t.Fatal("moving focus to FocusRingAuto sibling did not clear outer ring")
	}
	hc.Focus(uint64(outerRef.NodeID()))
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if !hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) {
		t.Fatal("self-focused FocusRingWithin container must draw its own ring")
	}

	// 5. No fallthrough when FocusRingAuto has empty bounds or zero-alpha theme Focus color.
	hc.Focus(uint64(emptyAutoRef.NodeID()))
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, emptyAuto.bounds, th.Focus, th) {
		t.Fatal("empty-bounds FocusRingAuto must not fall through to outer FocusRingWithin")
	}
	hc.Focus(uint64(zeroAlphaWrapRef.NodeID()))
	hc.Settle()
	sc = hc.win.pipeline.render.presentedScene()
	if hasOuterFocusRingQuad(sc, outer.bounds, th.Focus, th) || hasOuterFocusRingQuad(sc, zeroAlpha.bounds, th.Focus, th) {
		t.Fatal("zero-alpha-theme FocusRingAuto must not fall through to outer FocusRingWithin")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental no-fallthrough checks failed: %v", err)
	}

	// Zero-allocation check on steady syncFocusWithinChain and resolveFocusRingOwner.
	fid := hc.win.focus.nodeID
	if allocs := testing.AllocsPerRun(100, func() {
		tree.syncFocusWithinChain(fid)
		_ = resolveFocusRingOwner(tree, fid)
	}); allocs != 0 {
		t.Fatalf("steady focusWithin/owner allocs/op = %v, want 0", allocs)
	}
}

func TestFocusWithinGlobalKeyReparentErrorBoundaryOverflowAndDeepChain(t *testing.T) {
	t.Run("global_key_reparent_updates_focusWithinChain_without_focus_change", func(t *testing.T) {
		moveToB := NewState(false)
		parentARef, parentBRef, targetRef := NewRef(), NewRef(), NewRef()
		gk := NewGlobalKey()
		withinBg := RGB(0x114488)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				item := Div().GlobalKey(gk).Ref(targetRef).Focusable(true).
					Style(NewStyle().Width(60).Height(24).FocusRing(FocusRingNone).Build())
				var aChildren, bChildren []Element
				if moveToB.Get(cx) {
					bChildren = []Element{item}
				} else {
					aChildren = []Element{item}
				}
				return Row(
					Div().ID("pA").Ref(parentARef).
						Style(NewStyle().Width(100).Height(60).FocusRing(FocusRingWithin).
							FocusWithin(NewStyle().Background(withinBg).Build()).Build()).
						Children(aChildren...),
					Div().ID("pB").Ref(parentBRef).
						Style(NewStyle().Width(100).Height(60).FocusRing(FocusRingWithin).
							FocusWithin(NewStyle().Background(withinBg).Build()).Build()).
						Children(bChildren...),
				)
			}),
		})
		defer hc.Close()
		hc.Frame()

		tree := hc.win.pipeline.tree
		hc.Focus(uint64(targetRef.NodeID()))
		hc.Settle()
		pA := tree.arena.resolve(parentARef.NodeID())
		pB := tree.arena.resolve(parentBRef.NodeID())
		if pA.flags&flagHasFocusWithin == 0 || pB.flags&flagHasFocusWithin != 0 {
			t.Fatalf("before reparent: pA=%#x pB=%#x", pA.flags, pB.flags)
		}

		moveToB.Set(true)
		hc.Settle()
		if pA.flags&flagHasFocusWithin != 0 || pB.flags&flagHasFocusWithin == 0 {
			t.Fatalf("after reparent: pA=%#x pB=%#x", pA.flags, pB.flags)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after GlobalKey reparent failed: %v", err)
		}
	})

	t.Run("error_boundary_fallback_and_overflow_collapse_and_deep_chain", func(t *testing.T) {
		boom := NewState(false)
		outerRef, itemRef := NewRef(), NewRef()
		hcEB := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				return Div().ID("ebOuter").Ref(outerRef).
					Style(NewStyle().Width(180).Height(80).FocusRing(FocusRingWithin).Build()).
					Children(ErrorBoundary(
						func(cx *Cx) Element {
							if boom.Get(cx) {
								panic(errors.New("q8-eb-boom"))
							}
							return Div().ID("ebItem").Ref(itemRef).Focusable(true).
								Style(NewStyle().Width(60).Height(30).FocusRing(FocusRingNone).Build())
						},
						func(error, func()) Element {
							return Div().ID("fb").Style(NewStyle().Width(60).Height(30).Build())
						},
					))
			}),
		})
		defer hcEB.Close()
		hcEB.Frame()
		hcEB.Focus(uint64(itemRef.NodeID()))
		hcEB.Settle()
		outerEB := hcEB.win.pipeline.tree.arena.resolve(outerRef.NodeID())
		if outerEB.flags&flagHasFocusWithin == 0 {
			t.Fatal("expected flagHasFocusWithin on ebOuter before ErrorBoundary panic")
		}
		boom.Set(true)
		hcEB.Settle()
		if len(hcEB.win.pipeline.tree.focusWithinChain) != 0 || outerEB.flags&flagHasFocusWithin != 0 {
			t.Fatalf("ErrorBoundary fallback left stale focusWithinChain=%v flags=%#x",
				hcEB.win.pipeline.tree.focusWithinChain, outerEB.flags)
		}
		if err := hcEB.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after ErrorBoundary fallback failed: %v", err)
		}

		// OverflowRow collapse clears ring on FocusRingWithin ancestor.
		st := NewOverflowState()
		ovOuterRef, ovChildRef := NewRef(), NewRef()
		hcOv := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(*Cx) Element {
				return OverflowRow(OverflowRowSpec{
					State: st,
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child: Div().ID("ovOuter").Ref(ovOuterRef).
								Style(NewStyle().Width(100).Height(30).FocusRing(FocusRingWithin).Build()).
								Children(
									Div().ID("ovChild").Ref(ovChildRef).Focusable(true).
										Style(NewStyle().Width(60).Height(24).FocusRing(FocusRingNone).Build()),
								),
						},
						{
							Priority: 1,
							Child:    Div().ID("ovB").Style(NewStyle().Width(100).Height(30).Build()),
						},
					},
				}).Style(NewStyle().Width(140).Height(40).Build())
			}),
		})
		defer hcOv.Close()
		hcOv.Frame()
		hcOv.Focus(uint64(ovChildRef.NodeID()))
		hcOv.Settle()
		ovOuter := hcOv.win.pipeline.tree.arena.resolve(ovOuterRef.NodeID())
		ovChild := hcOv.win.pipeline.tree.arena.resolve(ovChildRef.NodeID())
		hcOv.win.pipeline.syncNodeCollapsed(ovChild, true)
		if ovOuter.dirty&(dirtySummary|dirtyPaint) == 0 {
			t.Fatal("collapsing focused FocusRingNone child must dirty FocusRingWithin ancestor")
		}

		// Deep tree exceeding nodeChainStackCap exercises heap fallback in collectFocusWithinChain.
		const depth = nodeChainStackCap + 8
		deepLeafRef := NewRef()
		hcDeep := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                120,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(*Cx) Element {
				el := Element(Div().ID("leaf").Ref(deepLeafRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()))
				for range depth {
					el = Div().Style(NewStyle().Build()).Children(el)
				}
				return el
			}),
		})
		defer hcDeep.Close()
		hcDeep.Frame()
		hcDeep.Focus(uint64(deepLeafRef.NodeID()))
		hcDeep.Settle()
		// depth Div wrappers + leaf + Func root node = depth + 2.
		if got := len(hcDeep.win.pipeline.tree.focusWithinChain); got != depth+2 {
			t.Fatalf("deep focusWithinChain len = %d, want %d", got, depth+2)
		}
		if err := hcDeep.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on deep focusWithinChain failed: %v", err)
		}
	})
}
