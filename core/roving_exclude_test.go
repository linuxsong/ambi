package core

import (
	"errors"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func rovingExcludeDiv(ref *Ref, id string) *DivElement {
	el := Div().Focusable(true).Style(NewStyle().Width(20).Height(20).Build())
	if ref != nil {
		el = el.Ref(ref)
	}
	if id != "" {
		el = el.ID(id)
	}
	return el
}

func rovingExcludeRoleButton(ref *Ref, id string) Element {
	return WithSemantics(
		NewSemantics().Role(RoleButton).Label(id).Build(),
		rovingExcludeDiv(ref, id),
	)
}

func rovingExcludeTextField(ref *Ref, id string) Element {
	return WithSemantics(
		NewSemantics().Role(RoleTextField).Label(id).Build(),
		rovingExcludeDiv(ref, id),
	)
}

func focusRefAndSettle(hc *headlessCore, ref *Ref) {
	hc.win.requestFocusRef(ref)
	hc.Settle()
}

func TestRovingExcludeWrapperAndSnapshotGuards(t *testing.T) {
	t.Parallel()

	// Hot struct size invariant: RenderNode must remain 168 B on 64-bit platforms.
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(RenderNode{}); got != 168 {
			t.Fatalf("sizeof(RenderNode) = %d, want 168", got)
		}
	}

	// Nil receiver contract.
	var nilWrap *rovingExcludeElement
	nilWrap.isElement()
	if !nilWrap.isNilElem() || nilWrap.wrappedChild() != nil {
		t.Fatal("nil *rovingExcludeElement contract violated")
	}

	// Empty subtree short-circuits to emptySlotSingleton.
	if RovingExclude(nil) != emptySlotSingleton ||
		RovingExclude(When(false, Div())) != emptySlotSingleton ||
		RovingExclude(&singleSlotGuard{child: nil}) != emptySlotSingleton {
		t.Fatal("empty RovingExclude subtree must return emptySlotSingleton")
	}

	// Direct multi-element fragment rejected.
	t.Run("multi element rejected", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		defer func() {
			r := recover()
			err, ok := r.(error)
			if !ok || !errors.Is(err, errMultiElementInSingleSlot) {
				t.Fatalf("got panic %v, want %v", r, errMultiElementInSingleSlot)
			}
		}()
		tree.runRoot(Column(RovingExclude(Fragment(Div(), Div()))), true)
	})

	// Non-group RovingExclude(More) keeps isActiveRovingGroup == false,
	// Overlay host clears flagRovingExcluded, and unwrap clears the flag.
	moreRef := NewRef()
	ovRef := NewRef()
	excluded := NewState(true)
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var more Element = rovingExcludeDiv(moreRef, "more")
			if excluded.Get(cx) {
				more = RovingExclude(more)
			}
			ov := RovingExclude(Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Div().Ref(ovRef).Style(NewStyle().Width(20).Height(20).Build())
				},
			}))
			return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(more, ov))
		}),
	})
	assertNoVerifyErr(t, hc)

	tree := hc.liveTree()
	moreNode := tree.arena.resolve(moreRef.NodeID())
	if moreNode.flags&flagRovingExcluded == 0 {
		t.Fatal("expected flagRovingExcluded on More")
	}
	if isActiveRovingGroup(moreNode) {
		t.Fatal("RovingExclude(More) without RovingGroup must not be an active roving group")
	}
	ovHost := findOverlayHost(tree.rootNode())
	if ovHost == nil || ovHost.flags&flagRovingExcluded != 0 {
		t.Fatalf("Overlay host must drop flagRovingExcluded, got %+v", ovHost)
	}

	excluded.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if tree.arena.resolve(moreRef.NodeID()).flags&flagRovingExcluded != 0 {
		t.Fatal("unwrapping RovingExclude must clear flagRovingExcluded")
	}

	// Guard checks: rovingRestoreOwner(nil), isStrictRovingDescendant nil,
	// normalizeTriggerNodeID invalid/verify miss, and fillPreFrameFocusSnapshot
	// with stale ID and cold == nil focused node.
	if rovingRestoreOwner(nil) != nil || isStrictRovingDescendant(nil, moreNode) || isStrictRovingDescendant(moreNode, nil) {
		t.Fatal("nil guards failed")
	}
	if isStrictRovingDescendant(ovHost, tree.rootNode()) {
		t.Fatal("isStrictRovingDescendant must not cross overlay host boundary")
	}
	if id, ok := normalizeTriggerNodeID(tree, 0); id != 0 || ok {
		t.Fatalf("normalizeTriggerNodeID(0) = (%d,%v), want (0,false)", id, ok)
	}
	refTree := newVerifyTreeStore(tree.app)
	refTree.arena.isVerifyArena = true
	refTree.verifyMainToRef = map[NodeID]NodeID{}
	if id, ok := normalizeTriggerNodeID(refTree, 999); id != 0 || ok {
		t.Fatalf("normalizeTriggerNodeID(missing ref) = (%d,%v), want (0,false)", id, ok)
	}

	noColdNode := tree.arena.alloc()
	noColdNode.kind = kindDiv
	noColdNode.flags |= flagFocusable
	noColdNode.parentPtr = tree.rootNode()
	origFocus := hc.win.focus.nodeID
	hc.win.focus.nodeID = noColdNode.id
	var snap preFrameFocusSnapshot
	fillPreFrameFocusSnapshot(hc.win, tree, &snap)
	if !snap.hasSnapshot || snap.prevFocusedID != noColdNode.id || snap.prevFocusedRef != nil {
		t.Fatalf("cold==nil snapshot mismatch: %+v", snap)
	}
	hc.win.focus.nodeID = 999999
	snap = preFrameFocusSnapshot{prevFocusedID: 1, prevFocusedRef: moreRef, focusedRestoreGroup: 2}
	fillPreFrameFocusSnapshot(hc.win, tree, &snap)
	if snap.prevFocusedID != 999999 || snap.prevFocusedRef != nil || snap.focusedRestoreGroup != 0 {
		t.Fatalf("stale focus snapshot mismatch: %+v", snap)
	}
	hc.win.focus.nodeID = origFocus
	noColdNode.flags |= flagDead
}

func TestRovingExcludeStrictBoundaryIsolation(t *testing.T) {
	t.Parallel()

	aRef, bRef, moreRef, exGrpRef, exItemRef, exInnerSubRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	outerRef := NewRef()
	exBtnRef := NewRef()
	useActiveEx := NewState(false)

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var ar *Ref
			if useActiveEx.Get(cx) {
				ar = exGrpRef
			}
			return RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: ar}, Column(
				rovingExcludeDiv(aRef, "tabA"),
				RovingExclude(rovingExcludeDiv(moreRef, "more")),
				RovingExclude(
					WithSemantics(
						NewSemantics().Role(RoleList).Label("ex-list").Build(),
						Div().Ref(exBtnRef).Style(NewStyle().Width(20).Height(20).Build()).Child(
							RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
								rovingExcludeDiv(exItemRef, "exItem"),
								rovingExcludeDiv(exInnerSubRef, "exInnerSub"),
							).Ref(exGrpRef)),
						),
					),
				),
				rovingExcludeDiv(bRef, "tabB"),
			).Ref(outerRef))
		}),
	})
	assertNoVerifyErr(t, hc)

	tree := hc.liveTree()
	outer := tree.arena.resolve(outerRef.NodeID())
	exGrp := tree.arena.resolve(exGrpRef.NodeID())
	exItem := tree.arena.resolve(exItemRef.NodeID())
	more := tree.arena.resolve(moreRef.NodeID())

	// Focus tabA: Right skips excluded More and excluded inner group, landing on tabB.
	focusRefAndSettle(hc, aRef)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
	expectFocusNode(t, hc, bRef, "Right must skip RovingExclude nodes")
	sendKeyAndSettle(hc, KeyEvent{Key: KeyHome})
	expectFocusNode(t, hc, aRef, "Home must stay on tabA")
	sendKeyAndSettle(hc, KeyEvent{Key: KeyEnd})
	expectFocusNode(t, hc, bRef, "End must stay on tabB")

	// Arrow/Home/End inside excluded non-group More must not be hijacked by outer RovingGroup.
	focusRefAndSettle(hc, moreRef)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
	expectFocusNode(t, hc, moreRef, "outer group must ignore Right from excluded More")
	sendKeyAndSettle(hc, KeyEvent{Key: KeyHome})
	expectFocusNode(t, hc, moreRef, "outer group must ignore Home from excluded More")
	sendKeyAndSettle(hc, KeyEvent{Key: KeyEnd})
	expectFocusNode(t, hc, moreRef, "outer group must ignore End from excluded More")

	// recordRovingFocus on More or exItem must not leak into outer.lastFocused.
	outer.cold.roving.lastFocused = aRef.NodeID()
	recordRovingFocus(tree, moreRef.NodeID())
	recordRovingFocus(tree, exItemRef.NodeID())
	if outer.cold.roving.lastFocused != aRef.NodeID() {
		t.Fatalf("outer.lastFocused polluted across RovingExclude: got %d, want %d", outer.cold.roving.lastFocused, aRef.NodeID())
	}

	// capturePreFrameRovingScopes on excluded nodes stops at the exclusion barrier.
	if scopes := capturePreFrameRovingScopes(tree, more, nil); len(scopes) != 0 {
		t.Fatalf("capturePreFrameRovingScopes(more) = %+v, want empty", scopes)
	}
	exScopes := capturePreFrameRovingScopes(tree, exItem, nil)
	if len(exScopes) != 1 || exScopes[0].groupID != exGrp.id {
		t.Fatalf("capturePreFrameRovingScopes(exItem) = %+v, want only exGrp(%d)", exScopes, exGrp.id)
	}

	// exemptRovingAncestor, directActiveSubRovingGroup, rovingDirectOwner reject crossing barrier.
	if got := exemptRovingAncestor(tree, outer, exItem); got != nil {
		t.Fatalf("exemptRovingAncestor crossed barrier: got %d", got.id)
	}
	if got := directActiveSubRovingGroup(outer, exItem); got != nil {
		t.Fatalf("directActiveSubRovingGroup crossed barrier: got %d", got.id)
	}
	if got := rovingDirectOwner(more); got != nil {
		t.Fatalf("rovingDirectOwner(more) = %d, want nil", got.id)
	}
	if got := rovingDirectOwner(exItem); got != exGrp {
		t.Fatalf("rovingDirectOwner(exItem) = %v, want exGrp(%d)", got, exGrp.id)
	}

	// bb0348 P0-2 counterexample: outer.ActiveRef = ref(E) and stale outer.lastFocused = E
	// where E = RovingExclude(RovingGroup(...)) must both be rejected by outer.
	outer.cold.roving.lastFocused = exGrp.id
	if stop := rovingStop(tree, outer); stop == exGrp || stop == exItem {
		t.Fatalf("stale outer.lastFocused = exGrp leaked into rovingStop: got %d", stop.id)
	}
	useActiveEx.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if stop := rovingStop(tree, outer); stop == exGrp || stop == exItem {
		t.Fatalf("outer.ActiveRef = exGrp leaked into rovingStop: got %d", stop.id)
	}

	// findFocusedTabStopIndex must not match an excluded stop before the group stop.
	exTabStops := []NodeID{moreRef.NodeID(), bRef.NodeID()}
	if idx := findFocusedTabStopIndex(tree, exTabStops, aRef.NodeID()); idx != 1 {
		t.Fatalf("findFocusedTabStopIndex matched wrong stop idx=%d, want 1", idx)
	}
}

func TestRovingExcludeLexicalTabOrderOverlayAndSubgroupEncapsulation(t *testing.T) {
	t.Parallel()

	t.Run("lexical_interleave_and_post_group_overlay", func(t *testing.T) {
		t.Parallel()
		prefixRef, tabARef, tabBRef, moreRef := NewRef(), NewRef(), NewRef(), NewRef()
		subPRef, subARef, subSRef := NewRef(), NewRef(), NewRef()
		ovItemRef := NewRef()
		outerRef, subGroupRef := NewRef(), NewRef()
		showOv := NewState(true)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if showOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						TriggerRef:   tabBRef,
						AnchorRef:    tabBRef,
						FocusOnOpen:  false,
						RestoreFocus: false,
						Content: func(*Cx) Element {
							return rovingExcludeDiv(ovItemRef, "ovItem")
						},
					})
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						RovingExclude(rovingExcludeDiv(prefixRef, "prefix")),
						rovingExcludeDiv(tabARef, "tabA"),
						RovingActive(rovingExcludeDiv(tabBRef, "tabB")),
						RovingExclude(rovingExcludeDiv(moreRef, "more")),
					).Ref(outerRef)),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						RovingExclude(rovingExcludeDiv(subPRef, "subP")),
						RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(rovingExcludeDiv(subARef, "subA")).Ref(subGroupRef)),
						RovingExclude(rovingExcludeDiv(subSRef, "subS")),
					)),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		tree := hc.liveTree()
		got := collectEligibleTabStops(tree, nil)
		want := []NodeID{
			prefixRef.NodeID(), tabBRef.NodeID(), moreRef.NodeID(), ovItemRef.NodeID(),
			subPRef.NodeID(), subARef.NodeID(), subSRef.NodeID(),
		}
		if !slices.Equal(got, want) {
			t.Fatalf("tab order = %v, want %v", got, want)
		}

		// Cursor on non-Tab group root when stop == nil records insertIdx cleanly.
		emptyGrpRef, emptyExRef := NewRef(), NewRef()
		hcEmpty := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
				RovingExclude(rovingExcludeDiv(emptyExRef, "emptyEx")),
			).Ref(emptyGrpRef)),
		})
		eTree := hcEmpty.liveTree()
		raw, matchedIdx, insertIdx := collectAllTabStopsWithCursorLookup(eTree, eTree.rootNode(), emptyGrpRef.NodeID(), nil, nil)
		if !slices.Equal(raw, []NodeID{emptyExRef.NodeID()}) || matchedIdx != -1 || insertIdx != 0 {
			t.Fatalf("stop==nil root cursor: raw=%v matched=%d insert=%d, want [%d] -1 0",
				raw, matchedIdx, insertIdx, emptyExRef.NodeID())
		}
	})

	t.Run("stop_equals_group_root", func(t *testing.T) {
		t.Parallel()
		gRef, moreRef := NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				Div().Ref(gRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build()).Child(
					RovingExclude(rovingExcludeDiv(moreRef, "more")),
				),
			),
		})
		assertNoVerifyErr(t, hc)
		got := collectEligibleTabStops(hc.liveTree(), nil)
		want := []NodeID{gRef.NodeID(), moreRef.NodeID()}
		if !slices.Equal(got, want) {
			t.Fatalf("stop==g tab order = %v, want %v", got, want)
		}
	})

	t.Run("excluded_trigger_overlay_emits_in_place", func(t *testing.T) {
		t.Parallel()
		tabARef, moreRef, tabBRef, ovItemRef := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					rovingExcludeDiv(tabARef, "tabA"),
					RovingExclude(rovingExcludeDiv(moreRef, "more")),
					rovingExcludeDiv(tabBRef, "tabB"),
				)),
				Overlay(OverlaySpec{
					TriggerRef:   moreRef,
					AnchorRef:    moreRef,
					FocusOnOpen:  false,
					RestoreFocus: false,
					Content: func(*Cx) Element {
						return rovingExcludeDiv(ovItemRef, "ovItem")
					},
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		got := collectEligibleTabStops(hc.liveTree(), nil)
		want := []NodeID{tabARef.NodeID(), moreRef.NodeID(), ovItemRef.NodeID()}
		if !slices.Equal(got, want) {
			t.Fatalf("excluded trigger overlay tab order = %v, want %v", got, want)
		}
	})

	t.Run("nested_active_subgroup_not_pierced", func(t *testing.T) {
		t.Parallel()
		subARef, subXRef, pRef := NewRef(), NewRef(), NewRef()
		hRef, outerRef := NewRef(), NewRef()
		mainPRef := NewRef()
		ovOpen := NewState(false)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if ovOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:     &Point{X: 0, Y: 0},
						FocusOnOpen:  true,
						RestoreFocus: false,
						Content: func(*Cx) Element {
							return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
								RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
									rovingExcludeDiv(subARef, "subA"),
									RovingExclude(rovingExcludeDiv(subXRef, "subX")),
								).Ref(hRef)),
								RovingActive(rovingExcludeDiv(pRef, "P")),
							).Ref(outerRef))
						},
					})
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
							rovingExcludeDiv(nil, "mainA"),
							RovingExclude(rovingExcludeDiv(nil, "mainX")),
						)),
						RovingActive(rovingExcludeDiv(mainPRef, "mainP")),
					)),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// Verify main tree Tab order does not pierce ordinary active subgroup H to expose X.
		mainStops := collectEligibleTabStops(hc.liveTree(), nil)
		if !slices.Equal(mainStops, []NodeID{mainPRef.NodeID()}) {
			t.Fatalf("mainStops = %v, want single stop [%d]", mainStops, mainPRef.NodeID())
		}

		// Verify Overlay initial focus and Tab order do not pierce H to expose subX.
		ovOpen.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, pRef, "overlay initial focus must land on P without piercing H")
		ovStops := collectEligibleTabStops(hc.liveTree(), nil)
		if !slices.Equal(ovStops, []NodeID{mainPRef.NodeID(), pRef.NodeID()}) {
			t.Fatalf("overlay stops = %v, want [%d %d]", ovStops, mainPRef.NodeID(), pRef.NodeID())
		}
	})

	t.Run("subgroup_excluded_child_tab_advances_to_after", func(t *testing.T) {
		t.Parallel()
		beforeRef, subARef, subMoreRef, afterRef := NewRef(), NewRef(), NewRef(), NewRef()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				rovingExcludeDiv(beforeRef, "before"),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
						rovingExcludeDiv(subARef, "subA"),
						RovingExclude(rovingExcludeDiv(subMoreRef, "subMore")),
					)),
					RovingExclude(rovingExcludeDiv(afterRef, "after")),
				)),
			),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, subMoreRef)
		sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
		expectFocusNode(t, hc, afterRef, "Tab from excluded child inside ordinary subgroup must advance to After without wrapping to Before")
	})
}

func TestRovingExcludeNestedActiveSubgroupCursorAndFKAContract(t *testing.T) {
	t.Parallel()

	// 1. Subgroup cursor insertIdx when outer stop == nil and cursor lies inside ordinary active subgroup.
	subGrpRef, subDisRef, exSibRef, outerGrpRef := NewRef(), NewRef(), NewRef(), NewRef()
	hcCur := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
			RovingGroup(RovingOptions{Orientation: RovingVertical},
				Column(Div().Ref(subDisRef).Style(NewStyle().Width(20).Height(20).Build())).Ref(subGrpRef),
			),
			RovingExclude(rovingExcludeDiv(exSibRef, "exSib")),
		).Ref(outerGrpRef)),
	})
	assertNoVerifyErr(t, hcCur)
	curTree := hcCur.liveTree()
	raw, matchedIdx, insertIdx := collectAllTabStopsWithCursorLookup(curTree, curTree.rootNode(), subDisRef.NodeID(), nil, nil)
	if !slices.Equal(raw, []NodeID{exSibRef.NodeID()}) || matchedIdx != -1 || insertIdx != 0 {
		t.Fatalf("subgroup stop==nil cursor: raw=%v matched=%d insert=%d, want [%d] -1 0",
			raw, matchedIdx, insertIdx, exSibRef.NodeID())
	}

	// 2. macOS non-FKA contract: plain excluded RoleButton is filtered out,
	// excluded TextField remains in Tab order, and outer rovingStopForFKA never hijacks it.
	tabARef, moreBtnRef, exFieldRef, outerFieldRef, outerRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	withOuterField := NewState(false)
	hcFKA := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var outerField Element
			if withOuterField.Get(cx) {
				outerField = rovingExcludeTextField(outerFieldRef, "outerField")
			}
			return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
				rovingExcludeRoleButton(tabARef, "tabA"),
				RovingExclude(rovingExcludeRoleButton(moreBtnRef, "more")),
				RovingExclude(rovingExcludeTextField(exFieldRef, "exField")),
				outerField,
			).Ref(outerRef))
		}),
	})
	hcFKA.win.app.SetFullKeyboardAccessOverride(false)
	hcFKA.Settle()
	assertNoVerifyErr(t, hcFKA)

	fkaTree := hcFKA.liveTree()
	outer := fkaTree.arena.resolve(outerRef.NodeID())
	if stop := rovingStopForFKA(fkaTree, outer); stop != nil {
		t.Fatalf("rovingStopForFKA hijacked excluded TextField: got %d", stop.id)
	}
	stops := collectEligibleTabStops(fkaTree, nil)
	if !slices.Equal(stops, []NodeID{exFieldRef.NodeID()}) {
		t.Fatalf("non-FKA stops = %v, want only excluded TextField(%d)", stops, exFieldRef.NodeID())
	}

	withOuterField.Set(true)
	hcFKA.Settle()
	assertNoVerifyErr(t, hcFKA)
	outer = fkaTree.arena.resolve(outerRef.NodeID())
	if stop := rovingStopForFKA(fkaTree, outer); stop == nil || stop.id != outerFieldRef.NodeID() {
		t.Fatalf("rovingStopForFKA with outerField = %v, want %d", stop, outerFieldRef.NodeID())
	}
	// Single-pass lexical FKA traversal preserves DOM order [exField, outerField]
	// instead of replacing the earlier non-exempt group stop tabA with outerField.
	stops2 := collectEligibleTabStops(fkaTree, nil)
	if !slices.Equal(stops2, []NodeID{exFieldRef.NodeID(), outerFieldRef.NodeID()}) {
		t.Fatalf("non-FKA stops with outerField = %v, want [%d %d]", stops2, exFieldRef.NodeID(), outerFieldRef.NodeID())
	}
	focusRefAndSettle(hcFKA, exFieldRef)
	sendKeyAndSettle(hcFKA, KeyEvent{Key: KeyTab})
	expectFocusNode(t, hcFKA, outerFieldRef, "non-FKA Tab from exField advances to outerField")
	sendKeyAndSettle(hcFKA, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
	expectFocusNode(t, hcFKA, exFieldRef, "non-FKA Shift+Tab from outerField returns to exField")

	// ActiveRef=tabA + focused tabB (both RoleButton) with outerField and trailing afterField:
	// Tab must advance past the group to afterField (never backwards to exField), Shift+Tab goes to exField,
	// and unmounting outerField while focused recovers to afterField.
	tabARef2, tabBRef2, exFieldRef2, outerFieldRef2, afterFieldRef2 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	showOuterField2 := NewState(true)
	hcFKANav := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var outerF Element
			if showOuterField2.Get(cx) {
				outerF = rovingExcludeTextField(outerFieldRef2, "outerField2")
			}
			return Column(
				RovingGroup(RovingOptions{Orientation: RovingHorizontal, ActiveRef: tabARef2}, Column(
					rovingExcludeRoleButton(tabARef2, "tabA2"),
					rovingExcludeRoleButton(tabBRef2, "tabB2"),
					RovingExclude(rovingExcludeTextField(exFieldRef2, "exField2")),
					outerF,
				)),
				rovingExcludeTextField(afterFieldRef2, "afterField2"),
			)
		}),
	})
	hcFKANav.win.app.SetFullKeyboardAccessOverride(false)
	hcFKANav.Settle()
	assertNoVerifyErr(t, hcFKANav)

	navStops := collectEligibleTabStops(hcFKANav.liveTree(), nil)
	wantNav := []NodeID{exFieldRef2.NodeID(), outerFieldRef2.NodeID(), afterFieldRef2.NodeID()}
	if !slices.Equal(navStops, wantNav) {
		t.Fatalf("non-FKA nav stops = %v, want %v", navStops, wantNav)
	}
	focusRefAndSettle(hcFKANav, tabBRef2)
	sendKeyAndSettle(hcFKANav, KeyEvent{Key: KeyTab})
	expectFocusNode(t, hcFKANav, afterFieldRef2, "non-FKA Tab from tabB must advance to afterField2")
	focusRefAndSettle(hcFKANav, tabBRef2)
	sendKeyAndSettle(hcFKANav, KeyEvent{Key: KeyTab, Modifiers: ModifierShift})
	expectFocusNode(t, hcFKANav, exFieldRef2, "non-FKA Shift+Tab from tabB must go to exField2")

	focusRefAndSettle(hcFKANav, outerFieldRef2)
	showOuterField2.Set(false)
	hcFKANav.Settle()
	assertNoVerifyErr(t, hcFKANav)
	expectFocusNode(t, hcFKANav, afterFieldRef2, "unmounting focused outerField2 under non-FKA recovers to afterField2")
}

func TestRovingExcludeNestedIndependentRenderNodeFixtures(t *testing.T) {
	t.Parallel()

	outerRef, midRef, innerRef, exInnerRef, dupInnerRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	aRef, bRef, cRef, dRef := NewRef(), NewRef(), NewRef(), NewRef()

	// Separate RenderNodes between Outer and Inner:
	// 1. Same-config group directly under RovingExclude(RovingGroup(...)) stays active (cross-domain independence).
	// 2. Same-config group under non-group RovingExclude(Div(...)) stays active (barrier root is non-group).
	// 3. Same-config nested group inside an excluded domain still deduplicates against its enclosing excluded group.
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
			rovingExcludeDiv(aRef, "a"),
			RovingExclude(
				Div().Ref(midRef).Style(NewStyle().Width(20).Height(20).Build()).Child(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						rovingExcludeDiv(bRef, "b").Ref(innerRef),
					),
				),
			),
			RovingExclude(
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					rovingExcludeDiv(cRef, "c"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						rovingExcludeDiv(dRef, "d").Ref(dupInnerRef),
					),
				).Ref(exInnerRef)),
			),
		).Ref(outerRef)),
	})
	assertNoVerifyErr(t, hc)

	tree := hc.liveTree()
	if !isActiveRovingGroup(tree.arena.resolve(innerRef.NodeID())) {
		t.Fatal("same-config group under non-group RovingExclude root must stay active")
	}
	if !isActiveRovingGroup(tree.arena.resolve(exInnerRef.NodeID())) {
		t.Fatal("same-config group at RovingExclude root must stay active")
	}
	if isActiveRovingGroup(tree.arena.resolve(dupInnerRef.NodeID())) {
		t.Fatal("same-config nested group inside excluded domain must still deduplicate")
	}
}

func TestRovingExcludeOverlayFocusRestoreMatrix(t *testing.T) {
	t.Parallel()

	t.Run("open_and_same_frame_hide_more", func(t *testing.T) {
		t.Parallel()
		tabARef, moreRef, ovBtnRef := NewRef(), NewRef(), NewRef()
		hideMore := NewState(false)
		openOv := NewState(false)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				more := RovingExclude(rovingExcludeDiv(moreRef, "more").Style(NewStyle().Width(20).Height(20).Hidden(hideMore.Get(cx)).Build()))
				var ov Element
				if openOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						TriggerRef:   moreRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(tabARef, "tabA"),
						more,
					)),
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, moreRef)
		// Open and hide More in the same commit.
		hideMore.Set(true)
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, ovBtnRef, "overlay opens focused")

		// Close overlay -> restores to TabA via rovingRestoreOwner.
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, tabARef, "closing overlay after same-frame hide restores TabA")
	})

	for _, useRef := range []bool{false, true} {
		mode := "TriggerNode"
		if useRef {
			mode = "TriggerRef"
		}
		t.Run("open_and_same_frame_unmount_"+mode, func(t *testing.T) {
			t.Parallel()
			tabARef, moreRef, ovBtnRef := NewRef(), NewRef(), NewRef()
			showMore := NewState(true)
			openOv := NewState(false)
			var pinnedTriggerID NodeID

			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					var more Element
					if showMore.Get(cx) {
						more = RovingExclude(rovingExcludeDiv(moreRef, "more"))
					}
					var ov Element
					if openOv.Get(cx) {
						spec := OverlaySpec{
							FocusOnOpen:  true,
							RestoreFocus: true,
							Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
						}
						if useRef {
							spec.TriggerRef = moreRef
						} else {
							spec.TriggerNode = pinnedTriggerID
						}
						ov = Overlay(spec)
					}
					return Column(
						RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
							rovingExcludeDiv(tabARef, "tabA"),
							more,
						)),
						ov,
					)
				}),
			})
			assertNoVerifyErr(t, hc)
			pinnedTriggerID = moreRef.NodeID()
			focusRefAndSettle(hc, moreRef)

			// Same-frame unmount More and open overlay.
			showMore.Set(false)
			openOv.Set(true)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			expectFocusNode(t, hc, ovBtnRef, "overlay opens focused")

			// Close overlay -> restores to TabA across both main and incremental Oracle trees.
			openOv.Set(false)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			expectFocusNode(t, hc, tabARef, mode+" same-frame unmount restores TabA")
		})
	}

	t.Run("stable_frame_hide_delayed_unmount_and_spec_change", func(t *testing.T) {
		t.Parallel()
		tabARef, moreRef, outsideRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef()
		showMore := NewState(true)
		hideMore := NewState(false)
		excludeMore := NewState(true)
		openOv := NewState(false)
		useOutsideTrig := NewState(false)
		inGroup := NewState(true)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var more Element
				if showMore.Get(cx) {
					var m Element = rovingExcludeDiv(moreRef, "more").Style(NewStyle().Width(20).Height(20).Hidden(hideMore.Get(cx)).Build())
					if excludeMore.Get(cx) {
						m = RovingExclude(m)
					}
					more = m
				}
				var grpContent Element
				var detachedMore Element
				if inGroup.Get(cx) {
					grpContent = more
				} else {
					detachedMore = more
				}
				var ov Element
				if openOv.Get(cx) {
					trig := moreRef
					if useOutsideTrig.Get(cx) {
						trig = outsideRef
					}
					ov = Overlay(OverlaySpec{
						TriggerRef:   trig,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})
				}
				return Column(
					rovingExcludeDiv(outsideRef, "outside"),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(tabARef, "tabA"),
						grpContent,
					)),
					detachedMore,
					ov,
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, moreRef)

		// Open and settle one stable frame.
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)

		// Hide More during stable frame (!specChanged) -> must retain triggerRovingGroup.
		hideMore.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if len(hc.win.focus.overlayStack) != 1 || !hc.win.focus.overlayStack[0].triggerRovingGroup.Valid() {
			t.Fatalf("stable frame hide cleared triggerRovingGroup: %+v", hc.win.focus.overlayStack)
		}

		// Delayed unmount More -> closing restores to TabA.
		showMore.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, tabARef, "delayed unmount restores TabA")

		// Re-open with More mounted, then switch trigger to outside (specChanged == true) -> clears triggerRovingGroup.
		hideMore.Set(false)
		showMore.Set(true)
		hc.Settle()
		openOv.Set(true)
		hc.Settle()
		useOutsideTrig.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if len(hc.win.focus.overlayStack) != 1 || hc.win.focus.overlayStack[0].triggerRovingGroup != 0 {
			t.Fatalf("specChanged must recompute triggerRovingGroup to 0, got %+v", hc.win.focus.overlayStack)
		}

		// Re-point back to More, then move More out of the RovingGroup (!specChanged) -> clears triggerRovingGroup.
		useOutsideTrig.Set(false)
		hc.Settle()
		if hc.win.focus.overlayStack[0].triggerRovingGroup == 0 {
			t.Fatal("expected triggerRovingGroup restored after re-pointing trigger to More")
		}
		inGroup.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if hc.win.focus.overlayStack[0].triggerRovingGroup != 0 {
			t.Fatalf("moving trigger out of group must clear triggerRovingGroup, got %+v", hc.win.focus.overlayStack)
		}
	})

	t.Run("disabled_excluded_trigger_restores_via_owner", func(t *testing.T) {
		t.Parallel()
		tabARef, moreRef, ovBtnRef := NewRef(), NewRef(), NewRef()
		disableMore := NewState(false)
		openOv := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(tabARef, "tabA"),
						RovingExclude(rovingExcludeDiv(moreRef, "more").Disabled(disableMore.Get(cx))),
					)),
					When(openOv.Get(cx), Overlay(OverlaySpec{
						TriggerRef:   moreRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, moreRef)
		openOv.Set(true)
		disableMore.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, tabARef, "disabled excluded trigger must restore TabA")
	})

	t.Run("unrelated_stale_triggerRef_does_not_bind_group", func(t *testing.T) {
		t.Parallel()
		tabARef, moreRef, staleRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef()
		showStale := NewState(true)
		openOv := NewState(false)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Column(
					When(showStale.Get(cx), rovingExcludeDiv(staleRef, "stale")),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(tabARef, "tabA"),
						RovingExclude(rovingExcludeDiv(moreRef, "more")),
					)),
					When(openOv.Get(cx), Overlay(OverlaySpec{
						TriggerRef:   staleRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, moreRef)
		showStale.Set(false)
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if len(hc.win.focus.overlayStack) != 1 || hc.win.focus.overlayStack[0].triggerRovingGroup != 0 {
			t.Fatalf("unrelated stale TriggerRef falsely bound group: %+v", hc.win.focus.overlayStack)
		}
	})

	t.Run("deleted_inner_excluded_group_does_not_jump_to_outer", func(t *testing.T) {
		t.Parallel()
		outerTabRef, innerTabRef, innerMoreRef, afterRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		showInner := NewState(true)
		openOv := NewState(false)

		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				var inner Element
				if showInner.Get(cx) {
					inner = RovingExclude(RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
						rovingExcludeDiv(innerTabRef, "innerTab"),
						RovingExclude(rovingExcludeDiv(innerMoreRef, "innerMore")),
					)))
				}
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(outerTabRef, "outerTab"),
						inner,
					)),
					rovingExcludeDiv(afterRef, "after"),
					When(openOv.Get(cx), Overlay(OverlaySpec{
						TriggerRef:   innerMoreRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, innerMoreRef)
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		showInner.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if got := hc.FocusedNode(); got == uint64(outerTabRef.NodeID()) {
			t.Fatalf("deleted inner excluded group must not fall back to unrelated outer group stop %d", got)
		}
	})

	t.Run("nested_non_excluded_mid_group_restores_to_outer_owner", func(t *testing.T) {
		t.Parallel()
		outerTabRef, midTabRef, midMoreRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef()
		openOv := NewState(false)
		hideMore := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						RovingActive(rovingExcludeDiv(outerTabRef, "outerTab")),
						RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
							rovingExcludeDiv(midTabRef, "midTab"),
							RovingExclude(rovingExcludeDiv(midMoreRef, "midMore").Style(NewStyle().Width(20).Height(20).Hidden(hideMore.Get(cx)).Build())),
						)),
					)),
					When(openOv.Get(cx), Overlay(OverlaySpec{
						TriggerRef:   midMoreRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})),
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		focusRefAndSettle(hc, midMoreRef)
		hideMore.Set(true)
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, outerTabRef, "nested non-excluded mid group must restore to outermost owner")
	})

	t.Run("disabled_or_hidden_inner_excluded_group_does_not_jump_to_outer", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name         string
			focusMore    bool
			hideOnStable bool
			disableClose bool
		}{
			{name: "innerMore_stable_hide", focusMore: true, hideOnStable: true},
			{name: "innerMore_stable_disable", focusMore: true, hideOnStable: false},
			{name: "innerMore_close_disable", focusMore: true, disableClose: true},
			{name: "innerTab_stable_hide", focusMore: false, hideOnStable: true},
			{name: "innerTab_stable_disable", focusMore: false, hideOnStable: false},
			{name: "innerTab_close_disable", focusMore: false, disableClose: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				outerTabRef, innerTabRef, innerMoreRef, afterRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
				trigRef := innerTabRef
				if tc.focusMore {
					trigRef = innerMoreRef
				}
				innerHidden := NewState(false)
				innerDisabled := NewState(false)
				openOv := NewState(false)

				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Root: Func(func(cx *Cx) Element {
						innerGrp := RovingExclude(
							RovingGroup(RovingOptions{Orientation: RovingVertical}, Column(
								rovingExcludeDiv(innerTabRef, "innerTab"),
								RovingExclude(rovingExcludeDiv(innerMoreRef, "innerMore")),
							).Disabled(innerDisabled.Get(cx)).Style(NewStyle().Width(40).Height(40).Hidden(innerHidden.Get(cx)).Build())),
						)
						return Column(
							RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
								rovingExcludeDiv(outerTabRef, "outerTab"),
								innerGrp,
							)),
							rovingExcludeDiv(afterRef, "after"),
							When(openOv.Get(cx), Overlay(OverlaySpec{
								TriggerRef:   trigRef,
								FocusOnOpen:  true,
								RestoreFocus: true,
								Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
							})),
						)
					}),
				})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				focusRefAndSettle(hc, trigRef)
				openOv.Set(true)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if tc.hideOnStable {
					innerHidden.Set(true)
					hc.Settle()
					assertNoVerifyErr(t, hc)
				} else if !tc.disableClose {
					innerDisabled.Set(true)
					hc.Settle()
					assertNoVerifyErr(t, hc)
				}
				if tc.disableClose {
					innerDisabled.Set(true)
				}
				openOv.Set(false)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if got := hc.FocusedNode(); got == uint64(outerTabRef.NodeID()) {
					t.Fatalf("%s: disabled/hidden inner excluded group escaped to outerTab(%d)", tc.name, outerTabRef.NodeID())
				}
			})
		}
	})

	t.Run("double_nested_roving_exclude_does_not_cross_two_barriers", func(t *testing.T) {
		t.Parallel()
		outerTabRef, midRef, innerMoreRef, afterRef, ovBtnRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		openOv := NewState(false)
		hideMore := NewState(false)
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						rovingExcludeDiv(outerTabRef, "outerTab"),
						RovingExclude(
							Div().Ref(midRef).Style(NewStyle().Width(40).Height(40).Build()).Child(
								RovingExclude(rovingExcludeDiv(innerMoreRef, "innerMore").Style(NewStyle().Width(20).Height(20).Hidden(hideMore.Get(cx)).Build())),
							),
						),
					)),
					rovingExcludeDiv(afterRef, "after"),
					When(openOv.Get(cx), Overlay(OverlaySpec{
						TriggerRef:   innerMoreRef,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
					})),
				)
			}),
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		tree := hc.liveTree()
		if owner := rovingRestoreOwner(tree.arena.resolve(innerMoreRef.NodeID())); owner != nil {
			t.Fatalf("double nested RovingExclude crossed two barriers: got %d", owner.id)
		}
		focusRefAndSettle(hc, innerMoreRef)
		hideMore.Set(true)
		openOv.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if len(hc.win.focus.overlayStack) != 1 || hc.win.focus.overlayStack[0].triggerRovingGroup != 0 {
			t.Fatalf("double nested RovingExclude falsely bound triggerRovingGroup: %+v", hc.win.focus.overlayStack)
		}
		openOv.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		expectFocusNode(t, hc, afterRef, "double nested RovingExclude must fall back to afterRef via global tab order, never outerTab")
	})
}

func TestRovingExcludeOverlayInitialFocus(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		build func(wantRef *Ref) Element
	}{
		{
			name: "excluded_more_before_disabled_tabA",
			build: func(wantRef *Ref) Element {
				return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					RovingExclude(rovingExcludeDiv(wantRef, "more")),
					rovingExcludeDiv(nil, "tabA").Disabled(true),
				))
			},
		},
		{
			name: "excluded_prefix_before_active_tabA",
			build: func(wantRef *Ref) Element {
				return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					RovingExclude(rovingExcludeDiv(wantRef, "prefix")),
					RovingActive(rovingExcludeDiv(nil, "tabA")),
				))
			},
		},
		{
			name: "focusable_excluded_visRoot_before_child_button",
			build: func(wantRef *Ref) Element {
				return RovingExclude(
					Div().Ref(wantRef).Focusable(true).Style(NewStyle().Width(60).Height(40).Build()).Child(
						rovingExcludeDiv(nil, "childW"),
					),
				)
			},
		},
		{
			name: "excluded_func_transparent_host_visRoot",
			build: func(wantRef *Ref) Element {
				return RovingExclude(Func(func(*Cx) Element {
					return Div().Ref(wantRef).Focusable(true).Style(NewStyle().Width(60).Height(40).Build()).Child(
						rovingExcludeDiv(nil, "funcChildBtn"),
					)
				}))
			},
		},
		{
			name: "plain_roving_group_fast_path_in_overlay",
			build: func(wantRef *Ref) Element {
				return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					rovingExcludeDiv(nil, "first"),
					RovingActive(rovingExcludeDiv(wantRef, "active")),
				))
			},
		},
		{
			name: "subgroup_holding_stop_in_slow_path",
			build: func(wantRef *Ref) Element {
				return RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					RovingActive(RovingGroup(RovingOptions{Orientation: RovingVertical},
						rovingExcludeDiv(wantRef, "subStop"),
					)),
					RovingExclude(rovingExcludeDiv(nil, "afterEx")),
				))
			},
		},
		{
			name: "all_disabled_fast_and_slow_groups_return_zero",
			build: func(wantRef *Ref) Element {
				return Column(
					RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						rovingExcludeDiv(nil, "fastDis").Disabled(true),
					),
					RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
						RovingExclude(rovingExcludeDiv(nil, "slowExDis").Disabled(true)),
						rovingExcludeDiv(nil, "slowDis").Disabled(true),
					)),
					rovingExcludeDiv(wantRef, "fallback"),
				)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wantRef := NewRef()
			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Root: Column(
					Overlay(OverlaySpec{
						Position:    &Point{X: 0, Y: 0},
						FocusOnOpen: true,
						Content:     func(*Cx) Element { return tc.build(wantRef) },
					}),
				),
			})
			hc.Settle()
			assertNoVerifyErr(t, hc)
			expectFocusNode(t, hc, wantRef, tc.name)
		})
	}
}

func TestRovingExcludeTruncatedSummaryPropagationWhiteBox(t *testing.T) {
	t.Parallel()

	excludeTrunc := NewState(true)
	excludeKeep := NewState(true)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			sibs := make([]Element, 257)
			for idx := range sibs {
				if idx == 256 {
					var vs Element = VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 4,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return Div().ID("trunc-257-item")
						},
					}).ID("vs-257-trunc").Style(vsBoxStyle(20, 4))
					if excludeTrunc.Get(cx) {
						vs = RovingExclude(vs)
					}
					sibs[idx] = vs
					continue
				}
				sib := VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return Div()
					},
				}).Style(vsBoxStyle(20, 4))
				if idx == 0 {
					var first Element = sib.ID("vs-keep-0")
					if excludeKeep.Get(cx) {
						first = RovingExclude(first)
					}
					sibs[idx] = first
					continue
				}
				sibs[idx] = sib
			}
			return Column(
				Text("outside"),
				Column(sibs...).ID("trunc-parent"),
			).ID("trunc-root")
		}),
		Width:                40,
		Height:               1200,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.liveTree()
	lookup := func(id string) *RenderNode {
		nid, err := tree.lookupByID(id)
		if err != nil {
			t.Fatalf("lookup %s: %v", id, err)
		}
		return tree.arena.resolve(nid)
	}

	truncHost := lookup("vs-257-trunc")
	keepSib := lookup("vs-keep-0")
	parent := lookup("trunc-parent")
	rootAncestor := lookup("trunc-root")

	if truncHost.dirty&dirtyPostLayout == 0 {
		t.Fatal("expected vs-257-trunc to be truncated on Frame 1")
	}
	if truncHost.sub&subRovingExcluded == 0 ||
		keepSib.sub&subRovingExcluded == 0 ||
		parent.below&subRovingExcluded == 0 ||
		parent.sub&subRovingExcluded == 0 ||
		rootAncestor.sub&subRovingExcluded == 0 {
		t.Fatalf("missing subRovingExcluded: trunc=%#x keep=%#x parent.below=%#x parent.sub=%#x root=%#x",
			truncHost.sub, keepSib.sub, parent.below, parent.sub, rootAncestor.sub)
	}

	// Converge Frame 2 and remove RovingExclude from keepSib only -> parent.below stays set via truncHost.
	hc.Frame()
	excludeKeep.Set(false)
	hc.Settle()
	truncHost = lookup("vs-257-trunc")
	keepSib = lookup("vs-keep-0")
	parent = lookup("trunc-parent")
	rootAncestor = lookup("trunc-root")
	if keepSib.sub&subRovingExcluded != 0 {
		t.Fatalf("keepSib kept stale subRovingExcluded: %#x", keepSib.sub)
	}
	if truncHost.sub&subRovingExcluded == 0 || parent.below&subRovingExcluded == 0 || rootAncestor.sub&subRovingExcluded == 0 {
		t.Fatalf("parent/root lost subRovingExcluded while truncHost remained excluded: trunc=%#x parent.below=%#x root=%#x",
			truncHost.sub, parent.below, rootAncestor.sub)
	}

	// Remove RovingExclude from truncHost -> bits clear and dirtySummary converges to 0.
	excludeTrunc.Set(false)
	hc.Settle()
	truncHost = lookup("vs-257-trunc")
	parent = lookup("trunc-parent")
	rootAncestor = lookup("trunc-root")
	if truncHost.sub&subRovingExcluded != 0 ||
		parent.below&subRovingExcluded != 0 ||
		parent.sub&subRovingExcluded != 0 ||
		rootAncestor.sub&subRovingExcluded != 0 {
		t.Fatalf("stale subRovingExcluded after removal: trunc=%#x parent.below=%#x parent.sub=%#x root=%#x",
			truncHost.sub, parent.below, parent.sub, rootAncestor.sub)
	}
	if (truncHost.dirty|parent.dirty|rootAncestor.dirty)&(dirtySummary|subDirtySummary) != 0 {
		t.Fatalf("dirtySummary did not converge: trunc=%#x parent=%#x root=%#x",
			truncHost.dirty, parent.dirty, rootAncestor.dirty)
	}
}

func TestRovingExcludeWrapperCollapseOrder(t *testing.T) {
	t.Parallel()

	colRef, tabARef, tabBRef := NewRef(), NewRef(), NewRef()
	exGrpRef, exARef, exBRef := NewRef(), NewRef(), NewRef()
	activeExRef := NewRef()

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			// Outer RovingGroup directly wrapping RovingExclude: outer roving metadata is cleared.
			RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				RovingExclude(Column(
					rovingExcludeDiv(tabARef, "tabA"),
					rovingExcludeDiv(tabBRef, "tabB"),
				).Ref(colRef)),
			),
			// RovingExclude wrapping RovingGroup: inner group re-applies its metadata independently.
			RovingExclude(
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					rovingExcludeDiv(exARef, "exA"),
					rovingExcludeDiv(exBRef, "exB"),
				).Ref(exGrpRef)),
			),
			// RovingActive wrapping RovingExclude: outer RovingActive metadata is cleared.
			RovingActive(RovingExclude(rovingExcludeDiv(activeExRef, "activeEx"))),
		),
	})
	assertNoVerifyErr(t, hc)

	tree := hc.liveTree()
	colNode := tree.arena.resolve(colRef.NodeID())
	if isActiveRovingGroup(colNode) || (colNode.cold != nil && colNode.cold.roving != nil) {
		t.Fatalf("RovingGroup(RovingExclude(col)) must clear roving metadata on col, got %+v", colNode.cold)
	}
	if !isActiveRovingGroup(tree.arena.resolve(exGrpRef.NodeID())) {
		t.Fatal("RovingExclude(RovingGroup(...)) must remain an active roving group")
	}
	activeExNode := tree.arena.resolve(activeExRef.NodeID())
	if activeExNode.flags&flagRovingActive != 0 || activeExNode.sub&subRovingActive != 0 {
		t.Fatalf("RovingActive(RovingExclude(more)) must clear flagRovingActive/subRovingActive: flags=%#x sub=%#x",
			activeExNode.flags, activeExNode.sub)
	}
	got := collectEligibleTabStops(tree, nil)
	want := []NodeID{tabARef.NodeID(), tabBRef.NodeID(), exARef.NodeID(), activeExRef.NodeID()}
	if !slices.Equal(got, want) {
		t.Fatalf("collapsed wrapper tab order = %v, want %v", got, want)
	}
	// Arrow keys on collapsed tabs must not move focus.
	focusRefAndSettle(hc, tabARef)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyRight})
	expectFocusNode(t, hc, tabARef, "collapsed RovingGroup(RovingExclude(col)) must ignore Right arrow")
}

func TestRovingExcludeVerifyOracleTriggerNodeWithReadOnlySelection(t *testing.T) {
	t.Parallel()

	// 1. EditableText group stop + active read-only selection + TriggerNode same-frame unmount and close.
	edState := NewTextFieldState("hello")
	edRef, moreRef, ovBtnRef, scopeRef := NewRef(), NewRef(), NewRef(), NewRef()
	showMore := NewState(true)
	openOv := NewState(false)
	var pinnedTrigID NodeID

	hc1 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var more Element
			if showMore.Get(cx) {
				more = RovingExclude(rovingExcludeDiv(moreRef, "more"))
			}
			var ov Element
			if openOv.Get(cx) {
				ov = Overlay(OverlaySpec{
					TriggerNode:  pinnedTrigID,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content:      func(*Cx) Element { return rovingExcludeDiv(ovBtnRef, "ovBtn") },
				})
			}
			return Column(
				SelectionScope(Div(Text("selectable read-only sample").ID("ro-sel-1")).Ref(scopeRef)),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					EditableText(EditableTextSpec{State: edState}).Ref(edRef).Style(NewStyle().Width(80).Height(24).Build()),
					more,
				)),
				ov,
			)
		}),
	})
	hc1.Settle()
	assertNoVerifyErr(t, hc1)
	pinnedTrigID = moreRef.NodeID()
	focusRefAndSettle(hc1, moreRef)
	hc1.Run(func(any) {
		cx := &Cx{app: hc1.win.app, win: hc1.win}
		scopeRef.SelectAllText(cx)
	})
	hc1.Settle()
	assertNoVerifyErr(t, hc1)
	if !hc1.win.textSel.active {
		t.Fatal("expected active read-only text selection")
	}

	showMore.Set(false)
	openOv.Set(true)
	hc1.Settle()
	assertNoVerifyErr(t, hc1)
	expectFocusNode(t, hc1, ovBtnRef, "overlay opens focused under active selection")

	openOv.Set(false)
	hc1.Settle()
	assertNoVerifyErr(t, hc1)
	expectFocusNode(t, hc1, edRef, "closing overlay restores EditableText stop under VerifyIncremental")

	// 2. Churn leading nodes so arena mainID diverges from Oracle refID (idMap[M] != M),
	// then open a live TriggerNode overlay and verify both stable and close frames.
	showLeading := NewState(true)
	showTail := NewState(false)
	showOv2 := NewState(false)
	ed2State := NewTextFieldState("world")
	ed2Ref, more2Ref, ov2BtnRef, scope2Ref := NewRef(), NewRef(), NewRef(), NewRef()
	var liveTrigID NodeID

	hc2 := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			var lead Element
			if showLeading.Get(cx) {
				lead = Column(
					rovingExcludeDiv(nil, "lead0"),
					rovingExcludeDiv(nil, "lead1"),
					rovingExcludeDiv(nil, "lead2"),
				)
			}
			var tail Element
			if showTail.Get(cx) {
				tail = rovingExcludeDiv(nil, "tail0")
			}
			var ov Element
			if showOv2.Get(cx) {
				ov = Overlay(OverlaySpec{
					TriggerNode:  liveTrigID,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content:      func(*Cx) Element { return rovingExcludeDiv(ov2BtnRef, "ov2Btn") },
				})
			}
			return Column(
				lead,
				SelectionScope(Div(Text("second read-only selection").ID("ro-sel-2")).Ref(scope2Ref)),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
					EditableText(EditableTextSpec{State: ed2State}).Ref(ed2Ref).Style(NewStyle().Width(80).Height(24).Build()),
					RovingExclude(rovingExcludeDiv(more2Ref, "more2")),
				)),
				tail,
				ov,
			)
		}),
	})
	hc2.Settle()
	showLeading.Set(false)
	showTail.Set(true)
	hc2.Settle()
	liveTrigID = more2Ref.NodeID()
	refClone := clonePreFrameTree(hc2.liveTree())
	mappedID, ok := refClone.verifyMainToRef[liveTrigID]
	if !ok || mappedID == liveTrigID {
		t.Fatalf("precondition failed: expected idMap[%d] != %d, got (%d, %v)", liveTrigID, liveTrigID, mappedID, ok)
	}
	focusRefAndSettle(hc2, more2Ref)
	hc2.Run(func(any) {
		cx := &Cx{app: hc2.win.app, win: hc2.win}
		scope2Ref.SelectAllText(cx)
	})
	hc2.Settle()
	showOv2.Set(true)
	hc2.Settle()
	assertNoVerifyErr(t, hc2)
	// Stable open frame with liveTrigger and active read-only selection must not report specChanged mismatch.
	hc2.Frame()
	assertNoVerifyErr(t, hc2)
	showOv2.Set(false)
	hc2.Settle()
	assertNoVerifyErr(t, hc2)
	expectFocusNode(t, hc2, more2Ref, "closing live TriggerNode overlay restores more2")
}

func TestRovingExcludeSteadyStateZeroAllocs(t *testing.T) {
	if allocs := testing.AllocsPerRun(200, func() {
		if RovingExclude(nil) != emptySlotSingleton {
			t.Fatal("RovingExclude(nil) must return emptySlotSingleton")
		}
	}); allocs != 0 {
		t.Fatalf("RovingExclude(nil) allocs = %v, want 0", allocs)
	}

	tabARef, moreRef, ovItemRef := NewRef(), NewRef(), NewRef()
	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			RovingGroup(RovingOptions{Orientation: RovingHorizontal}, Column(
				rovingExcludeDiv(tabARef, "tabA"),
				RovingExclude(rovingExcludeDiv(moreRef, "more")),
			)),
			Overlay(OverlaySpec{
				TriggerRef:   moreRef,
				AnchorRef:    moreRef,
				FocusOnOpen:  false,
				RestoreFocus: false,
				Content:      func(*Cx) Element { return rovingExcludeDiv(ovItemRef, "ovItem") },
			}),
		),
	})
	hc.Settle()
	tree := hc.liveTree()
	root := tree.rootNode()
	var buf [16]NodeID
	if got := collectAllTabStops(tree, root, buf[:0]); len(got) != 3 {
		t.Fatalf("warmup collectAllTabStops = %v, want 3 stops", got)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		got := collectAllTabStops(tree, root, buf[:0])
		if len(got) != 3 {
			t.Fatalf("collectAllTabStops = %v, want 3 stops", got)
		}
	}); allocs != 0 {
		t.Fatalf("collectAllTabStops with RovingExclude and active Overlay allocs = %v, want 0", allocs)
	}
}
