package core

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestLBReconcileAnimationAndFaultMetaHelpers(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	node := tree.arena.alloc()
	wake := time.Unix(123, 456)
	pipe.setLBReconcileAnimation(node.id, true, wake)
	if _, ok := tree.anim.reconcileIDs[node.id]; !ok {
		t.Fatal("moving state was not recorded")
	}
	if got := tree.anim.delayWakes[node.id].reconcileAt; !got.Equal(wake) {
		t.Fatalf("delay wake = %v, want %v", got, wake)
	}
	pipe.setLBReconcileAnimation(node.id, false, time.Time{})
	if _, ok := tree.anim.reconcileIDs[node.id]; ok {
		t.Fatal("moving state was not cleared")
	}
	if got := tree.anim.delayWakes[node.id].reconcileAt; !got.IsZero() {
		t.Fatalf("delay wake was not cleared: %v", got)
	}
	(&framePipeline{}).setLBReconcileAnimation(node.id, true, wake)

	lbNode := tree.arena.alloc()
	lbNode.kind = kindLayoutBuilder
	oldRef := NewRef()
	oldChild := tree.arena.alloc()
	oldChild.cold = &nodeCold{ref: oldRef}
	claimedRef := NewRef()
	claimedChild := tree.arena.alloc()
	claimedChild.cold = &nodeCold{ref: claimedRef}
	inactiveRef := NewRef()
	inactiveChild := tree.arena.alloc()
	inactiveChild.cold = &nodeCold{ref: inactiveRef}
	activeRef := NewRef()
	activeChild := tree.arena.alloc()
	activeChild.cold = &nodeCold{ref: activeRef}
	child := tree.arena.alloc()
	child.parentPtr = lbNode
	ref := NewRef()
	child.cold = &nodeCold{ref: ref}
	nestedOverlay := tree.arena.alloc()
	nestedOverlay.kind = kindOverlay
	nestedOverlay.parentPtr = child
	nestedOverlay.cold = &nodeCold{overlay: &overlayCold{}}
	child.children = []*RenderNode{nestedOverlay}
	lbNode.children = []*RenderNode{child}
	localSt := newPhase1State(tree)
	localSt.claimedOrder = []*RenderNode{claimedChild}
	localSt.detachedRoots = []*RenderNode{inactiveChild, activeChild}
	localSt.activeNodes[activeChild.id] = struct{}{}
	purgedRef := NewRef()
	purgedNode := tree.arena.alloc()
	purgedHost := tree.arena.alloc()
	localSt.purgedRefHosts = map[*Ref]NodeID{purgedRef: purgedHost.id}
	localSt.purgedNodeHosts = map[NodeID]NodeID{purgedNode.id: purgedHost.id}
	meta := collectLBBuildPurgedFaultMeta(localSt, lbNode, []*RenderNode{oldChild}, true)
	for name, want := range map[string]*Ref{"old": oldRef, "claimed": claimedRef, "inactive": inactiveRef, "current": ref, "purged": purgedRef} {
		if !slices.Contains(meta.refs, want) {
			t.Fatalf("post-commit metadata missing %s ref: %+v", name, meta)
		}
	}
	if slices.Contains(meta.refs, activeRef) {
		t.Fatal("active detached root must not be collected")
	}
	for _, id := range []NodeID{oldChild.id, claimedChild.id, inactiveChild.id, child.id, purgedNode.id} {
		if !slices.Contains(meta.nodeIDs, id) {
			t.Fatalf("post-commit metadata missing node %d: %+v", id, meta)
		}
	}
	if !slices.Contains(meta.deadOverlayIDs, nestedOverlay.id) || !slices.Contains(meta.deadOverlayIDs, purgedHost.id) {
		t.Fatalf("post-commit dead overlays = %v, want nested and purged hosts", meta.deadOverlayIDs)
	}
	withoutCurrent := collectLBBuildPurgedFaultMeta(localSt, lbNode, []*RenderNode{oldChild}, false)
	if slices.Contains(withoutCurrent.refs, ref) || slices.Contains(withoutCurrent.deadOverlayIDs, nestedOverlay.id) {
		t.Fatal("rollback metadata must not include current children")
	}
}

func TestLBPostCommitRecoveryPath1AndPath2(t *testing.T) {
	for _, path2 := range []bool{false, true} {
		name := "path1"
		if path2 {
			name = "path2"
		}
		t.Run(name, func(t *testing.T) {
			mode := NewState(0)
			if !path2 {
				mode.Set(1)
			}
			calls := 0
			var outerErr error
			root := ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						calls++
					}
					return Func(func(cx *Cx) Element {
						current := mode.Get(cx)
						return ErrorBoundary(func(*Cx) Element {
							bindings := PaintBindings{}
							if current != 0 {
								bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("r3-body-style") }
							}
							return Div().ID("r3-body").Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
						}, func(error, func()) Element {
							bindings := PaintBindings{}
							if current != 0 {
								bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("r3-fallback-style") }
							}
							return Div().ID("r3-inner-fallback").Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
						})
					})
				}).ID("r3-lb").Style(NewStyle().Width(60).Shrink(0).Height(30).Build())
			}, func(err error, _ func()) Element {
				outerErr = err
				return Div().ID("r3-outer-fallback").Style(NewStyle().Width(20).Height(20).Build())
			})
			hc := newLBHeadless(t, root, 100, 60, true)
			if path2 {
				if calls != 1 {
					t.Fatalf("initial calls = %d, want 1", calls)
				}
				runLBFrames(t, hc, func(any) { mode.Set(1) })
			}
			if outerErr == nil {
				t.Fatal("post-commit style failure did not reach outer boundary")
			}
			if calls != 1 {
				t.Fatalf("builder calls = %d, want 1 (Path 2 must reconcile existing children)", calls)
			}
			if _, err := hc.Inspect("r3-outer-fallback"); err != nil {
				t.Fatalf("missing outer fallback: %v", err)
			}
		})
	}
}

func TestLBPostCommitEscapeKeepsReplacedSubtreePurgedMeta(t *testing.T) {
	for _, path2 := range []bool{false, true} {
		name := "path1"
		if path2 {
			name = "path2"
		}
		t.Run(name, func(t *testing.T) {
			mode := NewState(0)
			anchorRef, oldRef := NewRef(), NewRef()
			content := func(cx *Cx) Element {
				if mode.Get(cx) == 0 {
					return Column(
						Div().Ref(oldRef).ID("r4-old").Style(NewStyle().Width(20).Height(20).Build()),
						Overlay(OverlaySpec{
							AnchorRef: oldRef,
							Placement: OverlayBelow,
							Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(10).Height(10).Build()) },
						}),
					)
				}
				return ErrorBoundary(func(*Cx) Element {
					return Div().Paint(PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("r4-body-style") }})
				}, func(error, func()) Element {
					panic("r4-inner-fallback")
				})
			}
			var outerErr error
			root := Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content: func(*Cx) Element {
						return ErrorBoundary(func(*Cx) Element {
							return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
								if path2 {
									return Func(content)
								}
								return content(cx)
							}).ID("r4-replace-lb").Style(NewStyle().Width(60).Height(30).Build())
						}, func(err error, _ func()) Element {
							outerErr = err
							return Div().ID("r4-replace-outer-fallback")
						})
					},
				}),
			).Style(NewStyle().Width(160).Height(100).Build())
			hc := newLBHeadless(t, root, 160, 100, false)
			pipe := hc.win.pipeline
			lbNode := findNodeByID(pipe.tree.rootNode(), "r4-replace-lb")
			hostOverlay := enclosingOverlay(lbNode)
			nestedOverlay := findFirstKind(lbNode, kindOverlay)
			oldNode := findNodeByID(lbNode, "r4-old")
			if nestedOverlay == nil || oldNode == nil {
				t.Fatal("warm-up did not build the replaced subtree")
			}
			priorRef := NewRef()
			ctx := overlayRunCtx{baseTheme: pipe.tree.app.Theme(), baseDir: pipe.tree.effectiveLayoutDir(), width: 160, height: 100, scale: 1}
			tx := &presentRestartState{
				width: 160, height: 100, scale: 1, baseTheme: ctx.baseTheme, baseDir: ctx.baseDir,
				purgedRefHosts: map[*Ref]NodeID{priorRef: nestedOverlay.id},
			}
			scope := lbScopeSpec{kind: lbScopeOverlay, scopeID: hostOverlay.id, root: hostOverlay, ovCtx: ctx}
			item := lbWaveItem{node: lbNode, constraints: lbNode.layoutBuilderCold().lastConstraints, depth: 1, allowPath1: true}
			mode.Set(1)
			build := pipe.buildSingleScopeLB
			if path2 {
				build = pipe.buildPath2ScopeLB
			}
			built, recovered, restart, fatalErr := build(item, scope, tx)
			if built || !recovered || restart || fatalErr != nil || outerErr == nil {
				t.Fatalf("build = (%v, %v, %v, %v), outerErr=%v; want recovery at the outer boundary", built, recovered, restart, fatalErr, outerErr)
			}
			if got := tx.purgedRefHosts[oldRef]; got != hostOverlay.id {
				t.Fatalf("replaced ref host = %d, want %d", got, hostOverlay.id)
			}
			if got := tx.purgedNodeHosts[oldNode.id]; got != hostOverlay.id {
				t.Fatalf("replaced node host = %d, want %d", got, hostOverlay.id)
			}
			if got := tx.purgedRefHosts[priorRef]; got != hostOverlay.id {
				t.Fatalf("host under replaced overlay = %d, want remap to %d", got, hostOverlay.id)
			}
		})
	}
}

func TestLBPostCommitRecoveryOverlayAndFallback(t *testing.T) {
	newFailingLB := func(mode *State[int]) Element {
		return LayoutBuilder(func(*Cx, BoxConstraints) Element {
			return Func(func(cx *Cx) Element {
				current := 1
				if mode != nil {
					current = mode.Get(cx)
				}
				return ErrorBoundary(func(*Cx) Element {
					bindings := PaintBindings{}
					if current != 0 {
						bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("r3-nested-body-style") }
					}
					return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
				}, func(error, func()) Element {
					bindings := PaintBindings{}
					if current != 0 {
						bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("r3-nested-fallback-style") }
					}
					return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
				})
			})
		}).Style(NewStyle().Width(60).Shrink(0).Height(30).Build())
	}

	t.Run("overlay", func(t *testing.T) {
		anchorRef := NewRef()
		var outerErr error
		root := ErrorBoundary(func(*Cx) Element {
			return Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content:   func(*Cx) Element { return newFailingLB(nil) },
				}),
			).Style(NewStyle().Width(100).Height(60).Build())
		}, func(err error, _ func()) Element {
			outerErr = err
			return Div().ID("r3-overlay-outer-fallback")
		})
		hc := newLBHeadless(t, root, 100, 60, true)
		if outerErr == nil {
			t.Fatal("overlay post-commit failure did not reach outer boundary")
		}
		if _, err := hc.Inspect("r3-overlay-outer-fallback"); err != nil {
			t.Fatalf("missing overlay outer fallback: %v", err)
		}
	})

	t.Run("fallback", func(t *testing.T) {
		mode := NewState(0)
		root := ErrorBoundary(func(*Cx) Element {
			return Fail(errors.New("r3-fallback-host-build"))
		}, func(error, func()) Element {
			return ErrorBoundary(func(*Cx) Element {
				return newFailingLB(mode)
			}, func(error, func()) Element {
				return Div().ID("r3-fallback-recovered").Style(NewStyle().Width(20).Height(20).Build())
			})
		})
		hc := newLBHeadless(t, root, 100, 60, true)
		mode.Set(1)
		pipe := hc.win.pipeline
		bn := findFirstKind(pipe.tree.rootNode(), kindErrorBoundary)
		tx := &presentRestartState{
			width:     100,
			height:    60,
			scale:     1,
			baseTheme: pipe.tree.app.Theme(),
			baseDir:   pipe.tree.effectiveLayoutDir(),
		}
		if _, _, err := pipe.computeFallbackLayoutWithBuilders(bn, Rect{Width: 60, Height: 30}, 1, tx); err != nil {
			t.Fatalf("fallback recovery failed: %v", err)
		}
		if _, err := hc.Inspect("r3-fallback-recovered"); err != nil {
			t.Fatalf("missing fallback recovery content: %v", err)
		}
	})
}

func TestVirtualRowLayoutOutcome(t *testing.T) {
	rowNode := &RenderNode{id: 42}
	fatal := errors.New("fatal")
	tests := []struct {
		name          string
		res           lbLoopResult
		wantLID       int
		wantUnsettled bool
		wantFailure   bool
		wantErr       error
	}{
		{name: "settled", res: lbLoopResult{fbLID: 7, hasUnsettledLayoutMutation: true}, wantLID: 7, wantUnsettled: true},
		{name: "main restart", res: lbLoopResult{needMainRestart: true}, wantLID: int(invalidLayoutID), wantFailure: true},
		{name: "fatal", res: lbLoopResult{fatalErr: fatal}, wantLID: int(invalidLayoutID), wantErr: fatal},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lid, unsettled, failure, err := virtualRowLayoutOutcome(rowNode, test.res, nil)
			if int(lid) != test.wantLID || unsettled != test.wantUnsettled || (failure != nil) != test.wantFailure || !errors.Is(err, test.wantErr) {
				t.Fatalf("outcome = (%v, %v, %v, %v)", lid, unsettled, failure, err)
			}
		})
	}
}

func TestLBVirtualRowFailureDoesNotReuseConsumedPurgedMeta(t *testing.T) {
	anchorRef := NewRef()
	root := Column(
		Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
		Overlay(OverlaySpec{
			AnchorRef: anchorRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return ErrorBoundary(func(*Cx) Element {
							return LayoutBuilder(func(*Cx, BoxConstraints) Element {
								return Div().Style(NewStyle().Width(20).Height(20).Build())
							}).ID("r4-row-lb")
						}, func(error, func()) Element {
							panic("r4-row-fallback-second-failure")
						})
					},
				}).Style(NewStyle().Width(100).Height(40).Build())
			},
		}),
	).Style(NewStyle().Width(160).Height(100).Build())
	hc := newLBHeadless(t, root, 160, 100, false)
	pipe := hc.win.pipeline
	vsNode := findFirstKind(pipe.tree.rootNode(), kindVirtualScroll)
	rowNode := pipe.tree.arena.resolve(vsNode.virtualCold().mountedRows[0].nodeID)
	lbNode := findNodeByID(rowNode, "r4-row-lb")
	ovNode := enclosingOverlay(vsNode)
	extraRef := NewRef()
	tx := &presentRestartState{
		width:     160,
		height:    100,
		scale:     1,
		baseTheme: pipe.tree.app.Theme(),
		baseDir:   pipe.tree.effectiveLayoutDir(),
	}
	var failure *virtualRowStep2Failure
	scope := lbScopeSpec{kind: lbScopeVirtualRow, scopeID: vsNode.id, root: rowNode, failure: &failure}
	recovered, restart, fatalErr := pipe.routeLBFailureVirtualRow(
		lbNode, errors.New("r4-row-first-failure"), scope, tx,
		&purgedFaultMeta{refs: []*Ref{extraRef}},
	)
	if recovered || !restart || fatalErr != nil || failure == nil {
		t.Fatalf("route result = (%v, %v, %v), failure=%+v", recovered, restart, fatalErr, failure)
	}
	if pipe.frameRecoveryRounds != 1 {
		t.Fatalf("recovery rounds = %d, want only the first in-row boundary", pipe.frameRecoveryRounds)
	}
	if got := tx.purgedRefHosts[extraRef]; got != ovNode.id {
		t.Fatalf("first recovery did not consume extraPurged: host=%d want=%d", got, ovNode.id)
	}
	if failure.extraPurged != nil {
		t.Fatalf("consumed extraPurged escaped to outer teardown: %+v", failure.extraPurged)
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
							return LayoutBuilder(nil).ID("r4-cap-tail").Style(NewStyle().Width(60).Height(20).Build())
						}
						return LayoutBuilder(func(*Cx, BoxConstraints) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						}).ID("r4-cap-tail").Style(NewStyle().Width(60).Height(20).Build())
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
	if len(vc.mountedRows) != 1 || vc.mountedRows[0].lbLimitEpoch != 0 {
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
	if got, ref := vc.mountedRows[0].lbLimitEpoch, refRows[0].lbLimitEpoch; got == 0 || got != ref {
		t.Fatalf("mountedRows[0].lbLimitEpoch main=%d ref=%d, want equal and > 0", got, ref)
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
		if got := vc.mountedRows[0].lbLimitEpoch; got == 0 || got != wantLimitEpoch {
			t.Fatalf("%s: lbLimitEpoch = %d, want %d", stage, got, wantLimitEpoch)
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
			if tail := findNodeByID(root, "r4-cap-tail"); tail == nil || len(tail.children) != 0 {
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
			if tail := findNodeByID(hc.win.pipeline.tree.rootNode(), "r4-cap-tail"); tail == nil || len(tail.children) != 1 {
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
						ID("r4-overlay-editable").Style(NewStyle().Width(180).Height(60).Build()),
					buildOverlayScopeLimitRoot(epoch),
				).Style(NewStyle().Width(400).Height(120).Build())
			})
			tree := hc.win.pipeline.tree
			edID, err := tree.lookupByID("r4-overlay-editable")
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
