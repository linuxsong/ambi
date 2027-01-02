package core

import (
	"errors"
	"testing"
)

func TestFrozenLayoutBuilderIgnoresUnchangedComputed(t *testing.T) {
	// (a) Verify the frozen gate when subDirtyPostLayout is set by a Computed
	// whose value stays unchanged (false) vs changes (true).
	raw := NewState(0)
	parity := NewComputed(func(rc ReadContext) bool { return raw.Get(rc) >= 10 })
	root := lbFeedbackGrid(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
		_ = parity.Get(cx)
		return Div().Style(NewStyle().Width(20).Height(24).Build())
	}).ID("frozen-comp-lb").Style(NewStyle().Flex1().Height(24).Build()))

	hc := newLBHeadless(t, root, 220, 40, false)
	tree := hc.win.pipeline.tree
	lbNode := findNodeByID(tree.rootNode(), "frozen-comp-lb")
	if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
		t.Fatalf("expected frozen-comp-lb blocked with lbDiagCycle, got %+v", lbNode)
	}
	// Mutate raw 0 -> 1: parity stays false, marks subDirtyPostLayout, frozen LB must NOT report logical work.
	raw.Set(1)
	if hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("frozen LB with unchanged Computed should not report logical work")
	}
	// Mutate raw 1 -> 10: parity flips to true, frozen LB MUST report logical work to unfreeze.
	raw.Set(10)
	if !hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("frozen LB with changed Computed should report logical work")
	}
	hc.Frame()
	if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagNone {
		t.Fatalf("expected frozen-comp-lb to unfreeze after Computed change, got %v", lbNode.layoutBuilderCold().lastFrameBlocked)
	}

	// (b) Direct check that clearSubDirtyStyleUpward clears cleanChild's subDirtyStyle,
	// climbs to parent, and stops when a sibling child still has dirtyStyle.
	app := NewApp()
	ut := newTreeStore(app)
	parent := ut.arena.alloc()
	parent.kind = kindDiv
	parent.dirty = subDirtyStyle
	cleanChild := ut.arena.alloc()
	cleanChild.kind = kindDiv
	cleanChild.parentPtr = parent
	cleanChild.dirty = subDirtyStyle
	dirtySib := ut.arena.alloc()
	dirtySib.kind = kindDiv
	dirtySib.parentPtr = parent
	dirtySib.dirty = dirtyStyle
	parent.children = []*RenderNode{cleanChild, dirtySib}
	clearSubDirtyStyleUpward(cleanChild)
	if cleanChild.dirty&subDirtyStyle != 0 {
		t.Fatal("clearSubDirtyStyleUpward failed to clear cleanChild subDirtyStyle")
	}
	if parent.dirty&subDirtyStyle == 0 {
		t.Fatal("clearSubDirtyStyleUpward cleared parent subDirtyStyle despite style-dirty sibling")
	}
}

func buildOverlayScopeLimitRoot(epoch *State[int]) Element {
	slotStyle := NewStyle().MinWidth(20).Height(20).Shrink(0).Build()
	return Row(
		Div(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if epoch.Get(cx) == 0 {
				return Div()
			}
			return makeWaveChain(2, 7, 30)
		}).Style(NewStyle().Height(20).Shrink(0).Build())).Style(slotStyle),
		LayoutBuilder(func(_ *Cx, outer BoxConstraints) Element {
			chainSlot := Div().Style(slotStyle)
			if outer.MaxWidth < 375 {
				chainSlot = Div(makeWaveChain(2, 7, 30)).Style(slotStyle)
			}
			return Row(
				chainSlot,
				LayoutBuilder(func(_ *Cx, inner BoxConstraints) Element {
					return LayoutBuilder(func(*Cx, BoxConstraints) Element {
						if inner.MaxWidth < 335 {
							return LayoutBuilder(nil).ID("cap-tail").Style(NewStyle().Width(60).Height(20).Build())
						}
						return LayoutBuilder(func(*Cx, BoxConstraints) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						}).ID("cap-tail").Style(NewStyle().Width(60).Height(20).Build())
					}).Style(NewStyle().Width(80).Height(20).Build())
				}).Style(NewStyle().Flex1().Height(20).Build()),
			).Style(NewStyle().Width(360).Height(20).Build())
		}).Style(NewStyle().Flex1().Height(20).Build()),
	).Style(NewStyle().Width(400).Height(40).Build())
}

func TestLBVirtualRowScopeLimitEpochMatchesOracle(t *testing.T) {
	epoch := NewState(0)
	var refTree *treeStore
	root := VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  1,
		ItemExtent: 40,
		BuildItem: func(*VirtualScrollContext, int) Element {
			return Column(
				buildOverlayScopeLimitRoot(epoch),
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					_ = epoch.Get(cx)
					if IsVerifyReadOnly(cx) {
						refTree = cx.tree
					}
					return Div()
				}).Style(NewStyle().Width(10).Height(0).Build()),
			)
		},
	}).Style(NewStyle().Width(420).Height(40).Build())
	hc := newLBHeadless(t, root, 420, 40, true)
	pipe := hc.win.pipeline
	if pipe.lastVerifyErr != nil || len(hc.Errors()) != 0 {
		t.Fatalf("warm-up: verify=%v errors=%v", pipe.lastVerifyErr, hc.Errors())
	}
	vc := findFirstKind(pipe.tree.rootNode(), kindVirtualScroll).virtualCold()
	if len(vc.mountedRows) != 1 || len(pipe.lb.limitEpochs) != 0 {
		t.Fatalf("warm-up rows = %+v, want one row below the scope limit", vc.mountedRows)
	}
	rowID := vc.mountedRows[0].nodeID

	refTree = nil
	epoch.Set(1)
	hc.Frame()
	if pipe.lastVerifyErr != nil {
		t.Fatalf("scope-limit frame diverged from oracle: %v", pipe.lastVerifyErr)
	}
	if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 || len(hc.Errors()) != 1 {
		t.Fatalf("errors = %v, want exactly one iteration-limit error", hc.Errors())
	}
	if refTree == nil {
		t.Fatal("oracle did not replay the row builder")
	}
	refRows := findFirstKind(refTree.rootNode(), kindVirtualScroll).virtualCold().mountedRows
	if len(vc.mountedRows) != 1 || len(refRows) != 1 || vc.mountedRows[0].nodeID != rowID {
		t.Fatalf("rows: main=%+v ref=%+v, want the reused row %v", vc.mountedRows, refRows, rowID)
	}
	if got := pipe.lb.limitEpochs[rowID]; got == 0 || got != pipe.lb.frameEpoch {
		t.Fatalf("limitEpochs[row] = %d, want the current frame %d", got, pipe.lb.frameEpoch)
	}
}

func TestLBVirtualRowReusedAfterScopeLimitMatchesOracle(t *testing.T) {
	generation := NewState("gen-0")
	siblingWidth := NewState(float32(20))
	rowBuilds, leafBuilds := 0, 0
	root := Column(VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  2,
		ItemExtent: 40,
		BuildItem: func(vc *VirtualScrollContext, index int) Element {
			if index == 1 {
				return Div().Style(NewStyle().Width(siblingWidth.Get(vc)).Height(10).Build())
			}
			if !IsVerifyReadOnly(vc.Cx()) {
				rowBuilds++
			}
			return Column(Div(buildWave17ScopeRoot(&leafBuilds, nil, nil)).Key(generation.Get(vc)))
		},
	}).Style(NewStyle().Width(420).Height(80).Build()))
	hc := newLBHeadless(t, root, 420, 80, true)
	pipe := hc.win.pipeline
	vc := findFirstKind(pipe.tree.rootNode(), kindVirtualScroll).virtualCold()
	assertFrame := func(stage string, wantRowBuilds, wantReports int, wantLimitEpoch uint64) {
		t.Helper()
		if pipe.lastVerifyErr != nil {
			t.Fatalf("%s: frame diverged from oracle: %v", stage, pipe.lastVerifyErr)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("%s: VerifyIncremental: %v", stage, err)
		}
		if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != wantReports || len(hc.Errors()) != wantReports {
			t.Fatalf("%s: errors = %v, want %d iteration-limit errors", stage, hc.Errors(), wantReports)
		}
		if rowBuilds != wantRowBuilds || len(vc.mountedRows) != 2 {
			t.Fatalf("%s: row builds = %d rows = %d, want %d and 2", stage, rowBuilds, len(vc.mountedRows), wantRowBuilds)
		}
		if got := pipe.lb.limitEpochs[vc.mountedRows[0].nodeID]; got == 0 || got != wantLimitEpoch {
			t.Fatalf("%s: limitEpochs[row] = %d, want %d", stage, got, wantLimitEpoch)
		}
	}

	limitEpoch := pipe.lb.frameEpoch
	rowID := vc.mountedRows[0].nodeID
	assertFrame("limit frame", 1, 1, limitEpoch)

	hc.Run(func(any) { siblingWidth.Set(45) })
	if pipe.lb.frameEpoch != limitEpoch+1 || vc.mountedRows[0].nodeID != rowID {
		t.Fatalf("reuse frame: epoch=%d row=%v, want epoch %d and row %v", pipe.lb.frameEpoch, vc.mountedRows[0].nodeID, limitEpoch+1, rowID)
	}
	assertFrame("reuse frame", 1, 1, limitEpoch)

	for idx, next := range []string{"gen-1", "gen-2"} {
		hc.Run(func(any) { generation.Set(next) })
		if want := limitEpoch + uint64(idx) + 2; pipe.lb.frameEpoch != want {
			t.Fatalf("rebuild %d: frameEpoch = %d, want consecutive frame %d", idx+1, pipe.lb.frameEpoch, want)
		}
		assertFrame("rebuild frame", idx+2, idx+2, pipe.lb.frameEpoch)
	}
}

func TestLBRootVirtualScrollIdleFrameKeepsRowBlockedState(t *testing.T) {
	root := VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  1,
		ItemExtent: 40,
		BuildItem: func(*VirtualScrollContext, int) Element {
			return Column(Div(buildWave17ScopeRoot(nil, nil, nil)))
		},
	}).Style(NewStyle().Width(420).Height(40).Build())
	hc := newLBHeadless(t, root, 420, 40, true)
	pipe := hc.win.pipeline
	rootNode := pipe.tree.rootNode()
	if rootNode.kind != kindVirtualScroll {
		t.Fatalf("root kind = %v, want VirtualScroll as the tree root", rootNode.kind)
	}
	assertBlocked := func(stage string) {
		t.Helper()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("%s: VerifyIncremental: %v", stage, err)
		}
		blocked := 0
		walkLiveSubtreeExcluding([]*RenderNode{rootNode}, 0, func(n *RenderNode) {
			if lb := n.layoutBuilderCold(); lb != nil && lb.lastFrameBlocked != lbDiagNone {
				blocked++
			}
		})
		if blocked == 0 {
			t.Fatalf("%s: no row LayoutBuilder kept its blocked state", stage)
		}
		if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 || len(hc.Errors()) != 1 {
			t.Fatalf("%s: errors = %v, want exactly one iteration-limit error", stage, hc.Errors())
		}
	}
	assertBlocked("limit frame")
	for range 2 {
		hc.Frame()
		assertBlocked("idle frame")
	}
}

func TestLBNodeDiagnosticVerifyOnlyTracksLastCode(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	reports := 0
	app.OnError(func(error) { reports++ })
	pipe := newFramePipeline(newTreeStore(app), nil)
	lb := &layoutBuilderCold{}
	pipe.verifyOnly = true
	pipe.reportLBNodeDiagnostic(lb, lbDiagCycle, errLayoutBuilderCycle)
	if lb.lastDiagCode != lbDiagCycle || reports != 0 {
		t.Fatalf("verify-only: lastDiagCode=%v reports=%d, want cycle and no report", lb.lastDiagCode, reports)
	}
	pipe.verifyOnly = false
	pipe.reportLBNodeDiagnostic(lb, lbDiagMaxDepth, errLayoutBuilderMaxDepthExceeded)
	pipe.reportLBNodeDiagnostic(lb, lbDiagMaxDepth, errLayoutBuilderMaxDepthExceeded)
	if lb.lastDiagCode != lbDiagMaxDepth || reports != 1 {
		t.Fatalf("main: lastDiagCode=%v reports=%d, want max depth and one report", lb.lastDiagCode, reports)
	}
}

func TestLBUnsettledVirtualRowAndOverlayConvergeNextFrame(t *testing.T) {
	t.Run("virtual row", func(t *testing.T) {
		root := VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 40,
			BuildItem: func(_ *VirtualScrollContext, _ int) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					return Div().Style(NewStyle().Width(20).Height(20).Build())
				}).Style(NewStyle().Width(60).Shrink(0).Height(20).Build())
			},
		}).Style(NewStyle().Width(420).Height(40).Build())
		hc := newLBHeadless(t, root, 420, 40, true)
		pipe := hc.win.pipeline
		tree := pipe.tree
		vsNode := findFirstKind(tree.rootNode(), kindVirtualScroll)
		vc := vsNode.virtualCold()
		rowEntry := &vc.mountedRows[0]
		rowNode := tree.arena.resolve(rowEntry.nodeID)
		rowLB := findFirstKind(rowNode, kindLayoutBuilder)
		rowLB.layoutBuilderCold().subReconcileDirty = true
		rowNode.dirty |= dirtyPostLayout
		tx := &presentRestartState{
			width:        420,
			height:       40,
			scale:        1,
			baseTheme:    tree.app.Theme(),
			baseDir:      tree.effectiveLayoutDir(),
			lbScopeIters: map[NodeID]uint8{rowNode.id: maxLayoutBuilderScopeIters},
		}
		ctx := &virtualStep2Context{
			runStep2: true,
			vsNode:   vsNode,
			vc:       vc,
			sc:       vsNode.scrollCold(),
			scale:    1,
			styleCtx: virtualScrollInheritedCtx(vc, tree),
		}
		items := []virtualRowPlanItem{{
			action: vBuildReuse,
			rowW:   rowEntry.lastLayoutW,
			rowH:   rowEntry.lastLayoutH,
			rowX:   rowEntry.lastPlacedX,
			rowY:   rowEntry.lastPlacedY,
		}}
		pipe.runVirtualScrollStep2(tx, &vsDFSPassState{}, ctx, items)
		if vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatal("virtual scroll did not retain dirtyPostLayout after scope-limit mutation")
		}
		pipe.runVirtualScrollStep2(tx, &vsDFSPassState{}, ctx, items)
		if vsNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("virtual scroll did not converge on next frame: dirty=%#x", vsNode.dirty)
		}
	})

	t.Run("overlay", func(t *testing.T) {
		assertConverges := func(t *testing.T, hc *headlessCore) {
			t.Helper()
			pipe := hc.win.pipeline
			root := pipe.tree.rootNode()
			ov := findFirstKind(root, kindOverlay).overlayCold()
			if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 || len(hc.Errors()) != 1 {
				t.Fatalf("errors = %v, want exactly one iteration-limit error", hc.Errors())
			}
			if tail := findNodeByID(root, "cap-tail"); tail == nil || len(tail.children) != 0 {
				t.Fatalf("wave 17 did not unmount the tail builder's child: %+v", tail)
			}
			if ov.ovDirty&ovDirtyLayout == 0 || root.dirty&subDirtyOverlay == 0 {
				t.Fatalf("capped frame lost overlay layout dirt: ovDirty=%#x rootDirty=%#x", ov.ovDirty, root.dirty)
			}
			layoutsBefore := pipe.counters.Layouts
			hc.Frame()
			if pipe.counters.Layouts == layoutsBefore {
				t.Fatal("pending overlay layout dirt did not drive layout in the second frame")
			}
			if ov.ovDirty&ovDirtyLayout != 0 || root.dirty&subDirtyOverlay != 0 {
				t.Fatalf("second frame did not converge: ovDirty=%#x rootDirty=%#x", ov.ovDirty, root.dirty)
			}
			layoutsBefore = pipe.counters.Layouts
			hc.Frame()
			if pipe.counters.Layouts != layoutsBefore {
				t.Fatal("steady frame reran overlay layout slow path")
			}
			if len(hc.Errors()) != 1 {
				t.Fatalf("convergence reported further errors: %v", hc.Errors())
			}
		}
		assertWarm := func(t *testing.T, hc *headlessCore) {
			t.Helper()
			if len(hc.Errors()) != 0 {
				t.Fatalf("warm-up errors: %v", hc.Errors())
			}
			if tail := findNodeByID(hc.win.pipeline.tree.rootNode(), "cap-tail"); tail == nil || len(tail.children) != 1 {
				t.Fatalf("warm-up did not build the tail builder: %+v", tail)
			}
		}
		mount := func(t *testing.T, content func() Element) *headlessCore {
			t.Helper()
			anchorRef := NewRef()
			root := Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content:   func(*Cx) Element { return content() },
				}),
			).Style(NewStyle().Width(440).Height(240).Build())
			return newLBHeadless(t, root, 440, 240, false)
		}

		t.Run("plain", func(t *testing.T) {
			epoch := NewState(0)
			hc := mount(t, func() Element { return buildOverlayScopeLimitRoot(epoch) })
			assertWarm(t, hc)
			hc.Run(func(any) { epoch.Set(1) })
			assertConverges(t, hc)
		})

		t.Run("editable reveal", func(t *testing.T) {
			epoch := NewState(0)
			edState := NewTextFieldState(makeNumberedLines(40))
			hc := mount(t, func() Element {
				return Column(
					EditableText(EditableTextSpec{State: edState, LineLimits: MultiLine(2, 3)}).
						ID("overlay-editable").Style(NewStyle().Width(180).Height(60).Build()),
					buildOverlayScopeLimitRoot(epoch),
				).Style(NewStyle().Width(400).Height(120).Build())
			})
			tree := hc.win.pipeline.tree
			edID, err := tree.lookupByID("overlay-editable")
			if err != nil {
				t.Fatalf("missing overlay editable: %v", err)
			}
			hc.Focus(uint64(edID))
			hc.Frame()
			edState.SetSelection(CollapsedSelection(len(edState.text)))
			hc.Frame()
			assertWarm(t, hc)
			edNode := tree.arena.resolve(edID)
			if edNode.scrollCold().offset.Y != 0 {
				t.Fatalf("offset before typing = %v, want 0", edNode.scrollCold().offset)
			}
			hc.SendText("!")
			hc.Run(func(any) { epoch.Set(1) })
			if edNode.scrollCold().offset.Y <= 0 {
				t.Fatalf("editable caret reveal did not run: offset=%v", edNode.scrollCold().offset)
			}
			assertConverges(t, hc)
		})
	})
}

// scopeLimitRoot returns content whose 16th wave runs Path 2 for the builder
// "capped" on the frame that sets epoch. That Path 2 calls wrap with on=true around
// the inner builder "deep", and the scope limit then stops the frame.
func scopeLimitRoot(epoch *State[int], wrap func(on bool, deep Element) Element, leaf func() Element) Element {
	switchKey := NewEnvironmentKey(false)
	slotStyle := NewStyle().MinWidth(20).Height(20).Shrink(0).Build()
	fixed := NewStyle().Width(80).Height(20).Build()
	capped := func() Element {
		return LayoutBuilder(func(*Cx, BoxConstraints) Element {
			return Func(func(cx *Cx) Element {
				return wrap(ReadEnvironment(cx, switchKey), LayoutBuilder(func(*Cx, BoxConstraints) Element { return leaf() }).ID("deep").Style(fixed))
			})
		}).ID("capped").Style(fixed)
	}
	return Row(
		Div(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if epoch.Get(cx) == 0 {
				return Div()
			}
			return makeWaveChain(2, 7, 30)
		}).Style(NewStyle().Height(20).Shrink(0).Build())).Style(slotStyle),
		LayoutBuilder(func(_ *Cx, outer BoxConstraints) Element {
			chainSlot := Div().Style(slotStyle)
			if outer.MaxWidth < 375 {
				chainSlot = Div(makeWaveChain(2, 7, 30)).Style(slotStyle)
			}
			return Row(
				chainSlot,
				LayoutBuilder(func(_ *Cx, inner BoxConstraints) Element {
					return LayoutBuilder(func(*Cx, BoxConstraints) Element {
						return WithEnvironment(switchKey, inner.MaxWidth < 335, capped())
					}).Style(fixed)
				}).Style(NewStyle().Flex1().Height(20).Build()),
			).Style(NewStyle().Width(360).Height(20).Build())
		}).Style(NewStyle().Flex1().Height(20).Build()),
	).Style(NewStyle().Width(400).Height(40).Build())
}

// requireScopeLimitDeferral checks that the frame hit the limit and left Path 2
// pending on "deep", which is the state these cases exist for.
func requireScopeLimitDeferral(t *testing.T, hc *headlessCore) {
	t.Helper()
	if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
		t.Fatalf("iteration-limit errors = %d, want 1 (errs=%v)", got, hc.Errors())
	}
	if !findNodeByID(hc.win.pipeline.tree.rootNode(), "deep").layoutBuilderCold().subReconcileDirty {
		t.Fatal("the scope limit left no Path 2 pending")
	}
}

// The scope limit can stop a frame right after Path 2 changed a provider above a
// deeper builder. That builder keeps its Path 2 pending, and the reference tree must
// derive the same pending work from its own provider subscriptions.
func TestLayoutBuilderScopeLimitDefersPath2UnderChangedProvider(t *testing.T) {
	for _, tc := range providerCases() {
		t.Run(tc.name, func(t *testing.T) {
			epoch := NewState(0)
			root := scopeLimitRoot(epoch, tc.wrap, func() Element {
				readers := []Element{lbTestFunc("leaf", tc.read)}
				for range inlineSubCap {
					readers = append(readers, lbTestFunc("", tc.read))
				}
				return Column(readers...)
			})
			hc := newLBHeadless(t, root, 400, 40, true)
			requireSettled(t, hc, "mount")
			hc.Run(func(any) { epoch.Set(1) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("scope-limit frame: oracle mismatch: %v", err)
			}
			requireScopeLimitDeferral(t, hc)
			hc.Frame()
			requireSettled(t, hc, "frame after the limit")
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != tc.want {
				t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, tc.want)
			}
		})
	}
}

// Losing pending work below a deferred builder must fail on the frame that lost it,
// whether the descendant's own bit or the builder's claim on it went missing.
func TestOracleCatchesLostWorkBelowDeferredLayoutBuilder(t *testing.T) {
	cases := []struct {
		name, want string
		lose       func(deep, reader *RenderNode)
	}{
		{"descendant bit cleared", "dirty main=", func(_, reader *RenderNode) { reader.dirty &^= dirtyReconcile }},
		{"builder claim cleared", "its LayoutBuilder does not own", func(deep, _ *RenderNode) { deep.layoutBuilderCold().subReconcileDirty = false }},
	}
	tcProvider := providerCases()[0]
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			epoch := NewState(0)
			hc := newLBHeadless(t, scopeLimitRoot(epoch, tcProvider.wrap, func() Element { return lbTestFunc("leaf", tcProvider.read) }), 400, 40, true, withNoAutoVerifyAssert())
			pipe := hc.win.pipeline
			pipe.beforePublishStepHook = func(step int) {
				if step != 4 {
					return
				}
				requireScopeLimitDeferral(t, hc)
				reader := findNodeByID(pipe.tree.rootNode(), "leaf").parentPtr
				if reader.dirty&dirtyReconcile == 0 {
					t.Fatal("the deferred reader has no pending bit to lose")
				}
				tc.lose(findNodeByID(pipe.tree.rootNode(), "deep"), reader)
			}
			hc.Run(func(any) { epoch.Set(1) })
			pipe.beforePublishStepHook = nil
			mustOracleMismatch(t, tc.name, pipe.lastVerifyErr, tc.want)
		})
	}
}

// A frozen builder keeps the constraints that blocked it, so its row has no pending
// work and a clean VirtualScroll can still skip it.
func TestVirtualRowFrozenLBKeepsShortCircuit(t *testing.T) {
	cases := map[string]struct {
		code lbDiagKind
		row  func(frozen Element) Element
	}{
		"max depth": {lbDiagMaxDepth, func(frozen Element) Element {
			return nestPlainLBs(maxLayoutBuilderNestingDepth, func() Element { return frozen })
		}},
		"cycle": {lbDiagCycle, lbFeedbackGrid},
	}
	for name, tc := range cases {
		for mode, verify := range verifyModes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				trigger, other := NewState(0), NewState[float32](10)
				root := Column(
					lbTestRows(1, func(int) Element {
						return tc.row(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							trigger.Get(cx)
							return lbTestBox("frozen-leaf", 20)
						}).ID("frozen").Style(NewStyle().Flex1().Height(20).Build()))
					}),
					lbTestFunc("other", func(cx *Cx) float32 { return other.Get(cx) }),
				).Style(fixedBoxStyle(200, 100, false))
				hc := newLBHeadless(t, root, 200, 100, verify)
				tree := hc.win.pipeline.tree
				frozen := func() *RenderNode { return findNodeByID(tree.rootNode(), "frozen") }
				requireIdle := func(label string) {
					t.Helper()
					requireSettled(t, hc, label)
					if got := frozen().layoutBuilderCold().lastFrameBlocked; got != tc.code {
						t.Fatalf("%s: lastFrameBlocked = %v, want %v", label, got, tc.code)
					}
					vc := findFirstKind(tree.rootNode(), kindVirtualScroll).virtualCold()
					if !hc.win.pipeline.allMountedRowsCleanForShortCircuit(vc, Point{}) {
						t.Fatalf("%s: the frozen builder keeps its row busy", label)
					}
				}
				requireIdle("mount")
				hc.Run(func(any) { other.Set(30) })
				requireIdle("unrelated change")

				lb := frozen().layoutBuilderCold()
				hasWorkAtDepth := func(depth int) bool {
					subNeedsRun := frozen().cold.buildSub.state != computedClean
					return probeLBNodeWork(tree, frozen(), depth, true, subNeedsRun, lb.subReconcileDirty) != lbWorkNone
				}
				if got := hasWorkAtDepth(maxLayoutBuilderNestingDepth); got != (tc.code == lbDiagMaxDepth) {
					t.Fatalf("work at an allowed depth = %v", got)
				}
				blocked := lb.blockedConstraints
				lb.blockedConstraints.MaxWidth++
				if !hasWorkAtDepth(maxLayoutBuilderNestingDepth + 1) {
					t.Fatal("changed constraints did not unfreeze the row")
				}
				lb.blockedConstraints = blocked
				if !lb.hasBuilt {
					lb.lastFrameBlocked = lbDiagNone // as when the blocking frame did not settle
					if !hasWorkAtDepth(maxLayoutBuilderNestingDepth + 1) {
						t.Fatal("a builder without content or a recorded block has no work")
					}
					return // it has read no state yet
				}
				hc.app.Batch(func() { trigger.Set(1) })
				if !hasWorkAtDepth(maxLayoutBuilderNestingDepth + 1) {
					t.Fatal("a state change did not unfreeze the row")
				}
				hc.Frame()
				requireSettled(t, hc, "trigger")
			})
		}
	}
}

// Blocking a builder drops the animation its last build asked for, because the build
// that would end it can no longer run.
func TestBlockedLayoutBuilderStopsItsAnimation(t *testing.T) {
	movingBuilder := func() *LayoutBuilderElement {
		return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			cx.stillMoving()
			return lbTestBox("moving-leaf", 20)
		}).ID("moving").Style(NewStyle().Flex1().Height(20).Build())
	}
	for mode, verify := range verifyModes {
		t.Run("cycle/"+mode, func(t *testing.T) {
			key, blocked := NewGlobalKey(), NewState(false)
			root := Func(func(cx *Cx) Element {
				moving := Element(movingBuilder().GlobalKey(key))
				if blocked.Get(cx) {
					moving = lbFeedbackGrid(moving)
				} else {
					moving = Column(moving)
				}
				return Column(moving).Style(fixedBoxStyle(200, 100, false))
			})
			hc := newLBHeadless(t, root, 200, 100, verify)
			if !hc.Animating() {
				t.Fatal("the mounted builder does not animate")
			}
			hc.Run(func(any) { blocked.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("blocking frame: oracle mismatch: %v", err)
			}
			if got := findNodeByID(hc.win.pipeline.tree.rootNode(), "moving").layoutBuilderCold().lastFrameBlocked; got != lbDiagCycle {
				t.Fatalf("lastFrameBlocked = %v, want cycle", got)
			}
			if hc.Animating() {
				t.Fatal("the blocked builder still drives frames")
			}
			hc.Frame()
			requireSettled(t, hc, "idle")
		})
	}

	// A GlobalKey is scoped to the enclosing builder, so no move can push a builder that
	// has already run past the depth limit. Only a direct call reaches that case.
	t.Run("max depth", func(t *testing.T) {
		hc := newLBHeadless(t, Column(movingBuilder()).Style(fixedBoxStyle(200, 100, false)), 200, 100, false)
		pipe := hc.win.pipeline
		moving := findNodeByID(pipe.tree.rootNode(), "moving")
		if !pipe.tree.anim.active {
			t.Fatal("the mounted builder does not animate")
		}
		lb := moving.layoutBuilderCold()
		tx := &presentRestartState{}
		if !pipe.blockLBPath1IfLimited(moving, lb, lb.lastConstraints, maxLayoutBuilderNestingDepth+1, lbScopeSpec{kind: lbScopeMain}, tx) {
			t.Fatal("the depth limit did not block the builder")
		}
		pipe.tree.reconcileAnimatingState(pipe.tree.rootNode())
		if pipe.tree.anim.active {
			t.Fatal("the blocked builder still drives frames")
		}
	})
}

// Hidden builders run Path 2 without dirtying layout. When the scope limit stops them,
// subDirtyPostLayout is the only thing that brings the next frame back to the rest.
func TestHiddenNestedLBPath2SurvivesScopeLimit(t *testing.T) {
	const levels = 3
	hidden, version := NewState(false), NewState(1)
	var seen [levels]int
	var level func(idx int) Element
	level = func(idx int) Element {
		return plainLB(func(*Cx) Element {
			return Func(func(cx *Cx) Element {
				seen[idx] = version.Get(cx)
				if idx+1 == levels {
					return lbTestBox("leaf", 20)
				}
				return level(idx + 1)
			})
		})
	}
	root := Func(func(cx *Cx) Element {
		return Column(Div(level(0)).Style(fixedBoxStyle(120, 60, hidden.Get(cx)))).Style(fixedBoxStyle(200, 100, false))
	})
	hc := newLBHeadless(t, root, 200, 100, false)
	runSettled(t, hc, "hide", func() { hidden.Set(true) })

	pipe := hc.win.pipeline
	hc.app.Batch(func() { version.Set(2) })
	tx := &presentRestartState{
		width: 200, height: 100, scale: 1,
		baseTheme:    pipe.tree.app.Theme(),
		baseDir:      pipe.tree.effectiveLayoutDir(),
		lbScopeIters: map[NodeID]uint8{0: maxLayoutBuilderScopeIters},
	}
	rootNode := pipe.tree.rootNode()
	pipe.runMainLayoutWithBuildersTx(rootNode, 200, 100, 1, tx)
	pipe.runLayerPhase(tx, 0, false)
	if seen != [levels]int{2, 1, 1} {
		t.Fatalf("versions seen in the limited frame = %v, want only the outer level updated", seen)
	}
	if rootNode.dirty&(dirtyLayout|subDirtyLayout) != 0 {
		t.Fatalf("hidden Path 2 dirtied layout: %#x", rootNode.dirty)
	}
	hc.Frame()
	if seen != [levels]int{2, 2, 2} {
		t.Fatalf("versions seen in the next frame = %v, want every level updated", seen)
	}
	runSettled(t, hc, "settle", func() {})
}

// contentShield is a component that only its own reads can re-run, so content it returns is
// not reconciled when something above it rebuilds.
type contentShield struct{ content Element }

func (c *contentShield) Build(*Cx) Element { return c.content }

func shielded(content Element) Element {
	return Mount(func(*InitContext) *contentShield { return &contentShield{content} })
}

// deferringRow keeps a builder that encloses deep queued for 17 waves, so the scope
// limit stops the frame before it reaches deep. Seven enclosing builders run Path 1, most
// of them twice. Some grow late: their second Path 1 then changes the provider above an
// inner builder that may not run Path 1 again, which costs that builder a Path 2. The
// 17th wave is such a Path 2, because the limit refuses Path 1 by then.
func deferringRow(epoch *State[int], wrapTop func(top Element) Element, deep Element) Element {
	room := NewEnvironmentKey[float32](0)
	var nest func(waves int, width float32) Element
	nest = func(waves int, width float32) Element {
		if waves == 0 {
			return lbTestBox("", width)
		}
		return LayoutBuilder(func(*Cx, BoxConstraints) Element { return nest(waves-1, width) }).
			Style(NewStyle().Height(20).Build())
	}
	growerDelays := [...]int{2, 0, 2, 0, 3, 2, 0}
	growingRow := func(level int, rest Element) Element {
		grower := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			return nest(growerDelays[level], float32(20*epoch.Get(cx)))
		}).Style(NewStyle().Shrink(0).Height(20).Build())
		return Row(grower, rest).Style(NewStyle().Width(200).Height(20).Build())
	}
	content := shielded(deep)
	for level := len(growerDelays) - 1; level >= 0; level-- {
		inner := content
		if level+1 < len(growerDelays) {
			inner = growingRow(level+1, content)
		}
		content = LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			return Func(func(cx *Cx) Element {
				epoch.Get(cx)
				ReadEnvironment(cx, room)
				return WithEnvironment(room, constraints.MaxWidth, inner)
			})
		}).Style(NewStyle().Flex1().Height(20).Build())
	}
	return growingRow(0, wrapTop(content))
}

// A frame that stops at the scope limit leaves deep builders waiting. The reference
// tree must derive the same waiting work from providers outside any LayoutBuilder.
func TestOracleDeferredLBFollowsProvidersOutsideBuilders(t *testing.T) {
	same := func(_ bool, el Element) Element { return el }
	bodies := map[string]func(read func(cx *Cx) float32) Element{
		"descendant reads": func(read func(cx *Cx) float32) Element {
			leaf := lbTestFunc("leaf", read)
			return LayoutBuilder(func(*Cx, BoxConstraints) Element { return leaf })
		},
		"builder reads": func(read func(cx *Cx) float32) Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return lbTestBox("leaf", read(cx)) })
		},
	}
	for _, tc := range providerCases() {
		for bodyName, body := range bodies {
			for _, onBuilder := range []bool{false, true} {
				if onBuilder && tc.name == "env shadowed" {
					continue // wraps the builder in a Div, which hides the growing sibling
				}
				outer, top, place := tc.wrap, same, "ancestor provides"
				if onBuilder {
					outer, top, place = same, tc.wrap, "top builder provides"
				}
				t.Run(tc.name+"/"+bodyName+"/"+place, func(t *testing.T) {
					epoch := NewState(0)
					deep := body(tc.read).(*LayoutBuilderElement).ID("deep").Style(NewStyle().Width(80).Height(20).Build())
					switched := func(wrap func(on bool, el Element) Element, el Element) Element {
						return Func(func(cx *Cx) Element { return wrap(epoch.Get(cx) > 0, el) })
					}
					root := switched(outer, deferringRow(epoch, func(el Element) Element { return switched(top, el) }, deep))
					runDeferred(t, root, epoch, func() {}, tc.want)
				})
			}
		}
	}
}

// runDeferred changes epoch twice, so "deep" waits through two limited frames, and
// then lets it catch up.
func runDeferred(t *testing.T, root Element, epoch *State[int], change func(), want float32) {
	t.Helper()
	hc := newLBHeadless(t, root, 240, 40, true)
	requireSettled(t, hc, "mount")
	before, err := hc.Inspect("leaf")
	if err != nil || before.Bounds.Width == want {
		t.Fatalf("mounted leaf = %+v, err=%v", before.Bounds, err)
	}
	for frame := 1; frame <= 2; frame++ {
		hc.Run(func(any) {
			epoch.Set(frame)
			if frame == 1 {
				change()
			}
		})
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("limited frame %d: oracle mismatch: %v", frame, err)
		}
		if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
			t.Fatalf("limited frame %d: iteration-limit errors = %d, want 1 (errs=%v)", frame, got, hc.Errors())
		}
		if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != before.Bounds.Width {
			t.Fatalf("limited frame %d: leaf = %+v, err=%v, want it untouched", frame, info.Bounds, err)
		}
	}
	hc.Frame()
	requireSettled(t, hc, "frame after the limit")
	if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
		t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
	}
}

// A builder's own State or Computed changes before the frame, so the waiting trigger
// reaches the reference tree only through the clone.
func TestOracleDeferredLBKeepsItsOwnStateTrigger(t *testing.T) {
	for _, name := range []string{"state", "computed"} {
		t.Run(name, func(t *testing.T) {
			epoch, width := NewState(0), NewState[float32](20)
			read := width.Get
			if name == "computed" {
				read = NewComputed(func(rc ReadContext) float32 { return width.Get(rc) }).Get
			}
			deep := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return lbTestBox("leaf", read(cx)) }).
				ID("deep").Style(NewStyle().Width(80).Height(20).Build())
			root := deferringRow(epoch, func(top Element) Element { return top }, deep)
			runDeferred(t, root, epoch, func() { width.Set(30) }, 30)
		})
	}
}

// A reader re-runs early in the frame, then the scope limit stops the frame right after
// a provider above it changed. Whether it waits must depend on its latest reads alone.
func TestOracleDeferredLBFollowsReadsMadeWithinFrame(t *testing.T) {
	cases := append(providerCases(), providerCase{"safe area added", func(on bool, el Element) Element {
		if on {
			return WithSafeAreaInsets(EdgeInsets{Left: 40}, el)
		}
		return el
	}, func(cx *Cx) float32 { return max(cx.SafeAreaInsets().Left, 20) }, 40})
	for _, tc := range cases {
		for name, readsAt := range map[string][2]bool{"keeps reading": {true, true}, "starts reading": {false, true}, "stops reading": {true, false}} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				epoch := NewState(0)
				hc := newLBHeadless(t, scopeLimitRoot(epoch, tc.wrap, func() Element {
					return lbTestFunc("leaf", func(cx *Cx) float32 {
						if readsAt[epoch.Get(cx)] {
							return tc.read(cx)
						}
						return 50
					})
				}), 400, 40, true)
				requireSettled(t, hc, "mount")
				hc.Run(func(any) { epoch.Set(1) })
				if err := hc.win.pipeline.lastVerifyErr; err != nil {
					t.Fatalf("scope-limit frame: oracle mismatch: %v", err)
				}
				if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
					t.Fatalf("iteration-limit errors = %d, want 1 (errs=%v)", got, hc.Errors())
				}
				waits := findNodeByID(hc.win.pipeline.tree.rootNode(), "leaf").parentPtr.dirty&dirtyReconcile != 0
				if waits != readsAt[1] {
					t.Fatalf("reader waits = %v, want %v", waits, readsAt[1])
				}
				hc.Frame()
				requireSettled(t, hc, "frame after the limit")
				want := float32(50)
				if readsAt[1] {
					want = tc.want
				}
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
					t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
				}
			})
		}
	}
}

// The constraints of a blocked builder can still change in the frame that blocks it. The
// next frame has to compare against the last ones, or it builds again without a cause.
func TestBlockedLayoutBuilderKeepsLastConstraintsOfFrame(t *testing.T) {
	other := NewState[float32](10)
	builds := 0
	box := func(width, height float32) Element {
		return Div().Style(NewStyle().Width(width).Height(height).Shrink(0).Build())
	}
	root := Column(
		lbTestFunc("other", func(cx *Cx) float32 { return other.Get(cx) }),
		Grid(
			LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					builds++
				}
				if c.MaxWidth > 50 {
					return box(5, 80)
				}
				return box(5, 20)
			}).ID("blocked").Style(NewStyle().GridColumn(1).GridRow(0).Build()),
			LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
				width, nested := float32(20), float32(5)
				if c.MaxHeight < 50 {
					width, nested = 70, 15
				}
				return Row(box(width, 10), plainSizedLB(func() Element { return box(nested, 10) }))
			}).Style(NewStyle().GridColumn(0).GridRow(1).Build()),
		).Style(NewStyle().Width(100).Height(100).Shrink(0).
			GridColumns(TrackAuto, TrackFraction(1)).GridRows(TrackAuto, TrackFraction(1)).Build()),
	)
	hc := newLBHeadless(t, root, 200, 200, true)
	check := func(label string) {
		t.Helper()
		requireSettled(t, hc, label)
		lb := findNodeByID(hc.win.pipeline.tree.rootNode(), "blocked").layoutBuilderCold()
		if lb.lastFrameBlocked != lbDiagCycle || lb.blockedConstraints.MaxWidth != 15 || builds != 2 {
			t.Fatalf("%s: block %v at %+v after %d builds, want a cycle at width 15 after 2", label, lb.lastFrameBlocked, lb.blockedConstraints, builds)
		}
	}
	check("mount")
	hc.Run(func(any) { other.Set(20) })
	check("unrelated change")
}

// A layout error beside a blocked builder is not a change of its input. Once the error
// is gone the builder is still blocked, so it neither builds nor reports again.
func TestBlockedLayoutBuilderStaysBlockedAcrossLayoutError(t *testing.T) {
	bad := NewState(false)
	builds, cycles := 0, 0
	root := Column(
		Func(func(cx *Cx) Element { return Div().Style(gridStyleInvalidWhen(bad.Get(cx))) }),
		lbFeedbackGrid(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				builds++
			}
			return lbTestBox("leaf", 5)
		})),
	)
	hc := newLBHeadless(t, root, 300, 300, true, withNoAutoVerifyAssert(), withOnError(func(err error) {
		if errors.Is(err, errLayoutBuilderCycle) {
			cycles++
		}
	}))
	if cycles == 0 {
		t.Fatal("no builder is blocked")
	}
	builds, cycles = 0, 0
	// The Oracle does not model the geometry that the main tree keeps under an error.
	hc.Run(func(any) { bad.Set(true) })
	if errs := hc.Errors(); len(errs) == 0 {
		t.Fatal("no layout error")
	}
	hc.Run(func(any) { bad.Set(false) })
	requireSettled(t, hc, "recovery")
	if builds != 0 || cycles != 0 {
		t.Fatalf("builds = %d, reported cycles = %d after the error, want none", builds, cycles)
	}
}
