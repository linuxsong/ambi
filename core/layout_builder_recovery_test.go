package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
)

func TestBlockedLayoutBuilderSurvivesAbortedFrame(t *testing.T) {
	makeCyclePair := func(id string) Element {
		return lbFeedbackGrid(LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
			return Div().Style(NewStyle().Width(20).Height(24).Build())
		}).ID(id).Style(NewStyle().Flex1().Height(24).Build()))
	}

	t.Run("overlay_sibling_measure_panic_preserves_lbDiagCycle", func(t *testing.T) {
		anchorRef := NewRef()
		boomMeasure := false
		var sibErr error
		var lbNode *RenderNode
		var blockedInFallback lbDiagKind

		root := Column(
			Div().Ref(anchorRef).ID("ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Column(
						makeCyclePair("ov-cycle-lb"),
						ErrorBoundary(func(*Cx) Element {
							return Text("probe").ID("ov-leaf").Style(NewStyle().Height(20).Build())
						}, func(err error, _ func()) Element {
							sibErr = err
							if lbNode != nil {
								blockedInFallback = lbNode.layoutBuilderCold().lastFrameBlocked
							}
							return Div().ID("ov-sib-fb").Style(NewStyle().Width(40).Height(20).Build())
						}),
					).Style(NewStyle().Width(220).Height(70).Build())
				},
			}),
		).Style(NewStyle().Width(280).Height(180).Build())

		hc := newLBHeadless(t, root, 280, 180, false)
		tree := hc.win.pipeline.tree
		lbNode = findNodeByID(tree.rootNode(), "ov-cycle-lb")
		if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("expected ov-cycle-lb blocked with lbDiagCycle, got %+v", lbNode)
		}
		wantC := lbNode.layoutBuilderCold().blockedConstraints
		leafNode := findNodeByID(tree.rootNode(), "ov-leaf")
		if leafNode == nil {
			t.Fatal("missing ov-leaf")
		}
		tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if boomMeasure && id == leafNode.id {
				panic("ov-sibling-measure-boom")
			}
			return layout.Size[float32]{}, false
		}

		boomMeasure = true
		tree.layout.MarkDirty(leafNode.layoutID)
		tree.markDirty(leafNode, dirtyLayout)
		hc.Frame()
		if sibErr == nil {
			t.Fatal("expected sibling ErrorBoundary to catch ov-sibling-measure-boom")
		}
		if blockedInFallback != lbDiagCycle {
			t.Fatalf("Overlay LB lastFrameBlocked already clobbered during Pass 1 abort: got %v, want lbDiagCycle", blockedInFallback)
		}
		if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("Overlay LB lastFrameBlocked clobbered after Measure panic abort: got %v, want lbDiagCycle", lbNode.layoutBuilderCold().lastFrameBlocked)
		}
		if lbNode.layoutBuilderCold().blockedConstraints != wantC {
			t.Fatalf("Overlay LB blockedConstraints clobbered: got %+v, want %+v", lbNode.layoutBuilderCold().blockedConstraints, wantC)
		}
	})

	t.Run("main_sibling_measure_panic_caught_and_uncaught_preserves_lbDiagCycle", func(t *testing.T) {
		boomMeasure := NewState(false)
		var sibErr error

		root := Column(
			makeCyclePair("main-cycle-lb"),
			ErrorBoundary(func(cx *Cx) Element {
				boom := boomMeasure.Get(cx)
				label := "ok"
				if boom {
					label = "boom"
				}
				return Text(label).ID("main-leaf").Style(NewStyle().Height(20).Build())
			}, func(err error, _ func()) Element {
				sibErr = err
				return Div().ID("main-sib-fb").Style(NewStyle().Width(40).Height(20).Build())
			}),
		).Style(NewStyle().Width(240).Height(90).Build())

		hc := newLBHeadless(t, root, 240, 90, false)
		tree := hc.win.pipeline.tree
		lbNode := findNodeByID(tree.rootNode(), "main-cycle-lb")
		if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("expected main-cycle-lb blocked with lbDiagCycle, got %+v", lbNode)
		}
		wantC := lbNode.layoutBuilderCold().blockedConstraints
		tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := tree.arena.resolve(id)
			if boomMeasure.Peek() && n != nil && n.cold != nil && n.cold.explicitID == "main-leaf" {
				panic("main-sibling-measure-boom")
			}
			return layout.Size[float32]{}, false
		}

		runLBFrames(t, hc, func(any) { boomMeasure.Set(true) })
		if sibErr == nil {
			t.Fatal("expected sibling ErrorBoundary to catch main-sibling-measure-boom")
		}
		if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle || lbNode.layoutBuilderCold().blockedConstraints != wantC {
			t.Fatalf("Main LB blocked state lost across caught Measure panic: blocked=%v c=%+v wantC=%+v",
				lbNode.layoutBuilderCold().lastFrameBlocked, lbNode.layoutBuilderCold().blockedConstraints, wantC)
		}

		// Also verify uncaught fatal Measure panic preserves blocked state via settled==false defer guard.
		fatalBoom := NewState(false)
		rootFatal := Column(
			makeCyclePair("fatal-cycle-lb"),
			Func(func(cx *Cx) Element {
				boom := fatalBoom.Get(cx)
				label := "ok"
				if boom {
					label = "boom"
				}
				return Text(label).ID("fatal-leaf").Style(NewStyle().Height(20).Build())
			}),
		).Style(NewStyle().Width(240).Height(90).Build())
		hcFatal := newLBHeadless(t, rootFatal, 240, 90, false)
		fatalTree := hcFatal.win.pipeline.tree
		fatalLB := findNodeByID(fatalTree.rootNode(), "fatal-cycle-lb")
		wantFatalC := fatalLB.layoutBuilderCold().blockedConstraints
		fatalTree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := fatalTree.arena.resolve(id)
			if fatalBoom.Peek() && n != nil && n.cold != nil && n.cold.explicitID == "fatal-leaf" {
				panic("main-fatal-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hcFatal.Run(func(any) { fatalBoom.Set(true) })
		}()
		if caught == nil {
			t.Fatal("expected fatal Measure panic")
		}
		if fatalLB.layoutBuilderCold().lastFrameBlocked != lbDiagCycle || fatalLB.layoutBuilderCold().blockedConstraints != wantFatalC {
			t.Fatalf("Main LB blocked state clobbered on fatal abort: blocked=%v c=%+v wantC=%+v",
				fatalLB.layoutBuilderCold().lastFrameBlocked, fatalLB.layoutBuilderCold().blockedConstraints, wantFatalC)
		}
	})
}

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
								bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("body-style") }
							}
							return Div().ID("body").Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
						}, func(error, func()) Element {
							bindings := PaintBindings{}
							if current != 0 {
								bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("fallback-style") }
							}
							return Div().ID("inner-fallback").Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
						})
					})
				}).ID("lb").Style(NewStyle().Width(60).Shrink(0).Height(30).Build())
			}, func(err error, _ func()) Element {
				outerErr = err
				return Div().ID("outer-fallback").Style(NewStyle().Width(20).Height(20).Build())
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
			if _, err := hc.Inspect("outer-fallback"); err != nil {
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
						Div().Ref(oldRef).ID("old").Style(NewStyle().Width(20).Height(20).Build()),
						Overlay(OverlaySpec{
							AnchorRef: oldRef,
							Placement: OverlayBelow,
							Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(10).Height(10).Build()) },
						}),
					)
				}
				return ErrorBoundary(func(*Cx) Element {
					return Div().Paint(PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("body-style") }})
				}, func(error, func()) Element {
					panic("inner-fallback")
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
							}).ID("replace-lb").Style(NewStyle().Width(60).Height(30).Build())
						}, func(err error, _ func()) Element {
							outerErr = err
							return Div().ID("replace-outer-fallback")
						})
					},
				}),
			).Style(NewStyle().Width(160).Height(100).Build())
			hc := newLBHeadless(t, root, 160, 100, false)
			pipe := hc.win.pipeline
			lbNode := findNodeByID(pipe.tree.rootNode(), "replace-lb")
			hostOverlay := enclosingOverlay(lbNode)
			nestedOverlay := findFirstKind(lbNode, kindOverlay)
			oldNode := findNodeByID(lbNode, "old")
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
						bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("nested-body-style") }
					}
					return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(bindings)
				}, func(error, func()) Element {
					bindings := PaintBindings{}
					if current != 0 {
						bindings.Style = func(FrameClock, *PaintStyleBuilder) { panic("nested-fallback-style") }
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
			return Div().ID("overlay-outer-fallback")
		})
		hc := newLBHeadless(t, root, 100, 60, true)
		if outerErr == nil {
			t.Fatal("overlay post-commit failure did not reach outer boundary")
		}
		if _, err := hc.Inspect("overlay-outer-fallback"); err != nil {
			t.Fatalf("missing overlay outer fallback: %v", err)
		}
	})

	t.Run("fallback", func(t *testing.T) {
		mode := NewState(0)
		root := ErrorBoundary(func(*Cx) Element {
			return Fail(errors.New("fallback-host-build"))
		}, func(error, func()) Element {
			return ErrorBoundary(func(*Cx) Element {
				return newFailingLB(mode)
			}, func(error, func()) Element {
				return Div().ID("fallback-recovered").Style(NewStyle().Width(20).Height(20).Build())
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
		if _, err := hc.Inspect("fallback-recovered"); err != nil {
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
							}).ID("row-lb")
						}, func(error, func()) Element {
							panic("row-fallback-second-failure")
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
	lbNode := findNodeByID(rowNode, "row-lb")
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
		lbNode, errors.New("row-first-failure"), scope, tx,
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

// Path 2 under a layout error can request another layout round. The error belongs to
// the frame, so it is still reported once.
func TestLayoutBuilderLayoutErrorReportedOncePerFrame(t *testing.T) {
	bad, width, builds := NewState(false), NewState[float32](20), 0
	root := Func(func(cx *Cx) Element {
		style := fixedBoxStyle(200, 100, false)
		if bad.Get(cx) {
			style = invalidGridStyle()
		}
		return Div(countingLB(&builds, func(*Cx) Element {
			return Func(func(cx *Cx) Element {
				own := width.Get(cx)
				return plainLB(func(*Cx) Element { return lbTestBox("leaf", own) })
			})
		})).Style(style)
	})
	hc := newLBHeadless(t, root, 240, 160, false)
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("mount: errors = %v", errs)
	}
	hc.Run(func(any) { bad.Set(true); width.Set(30) })
	if errs := hc.Errors(); len(errs) != 1 {
		t.Fatalf("error and content change: errors = %v, want the layout error once", errs)
	}
}

// An in-row boundary that catches a builder panic builds its fallback between two
// layout rounds. The next round must see the fallback's own style and visibility.
func TestVirtualRowLBFallbackIsStyledBeforeRelayout(t *testing.T) {
	cases := []struct {
		name          string
		hideFallback  bool
		emptyFallback bool
		panicFallback bool
		wantLeaf      string
	}{
		{name: "fallback style", wantLeaf: "inner-leaf"},
		{name: "fallback style panics", panicFallback: true, wantLeaf: "outer-leaf"},
		{name: "fallback hidden", hideFallback: true},
		{name: "fallback empty", emptyFallback: true},
	}
	for _, tc := range cases {
		for mode, verify := range verifyModes {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				boom := NewState(false)
				root := VirtualScroll(VirtualScrollSpec{
					Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 30,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return ErrorBoundary(func(*Cx) Element {
							return ErrorBoundary(func(*Cx) Element {
								return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
									if boom.Get(cx) {
										panic("row builder")
									}
									return lbTestBox("body-leaf", 20)
								})
							}, func(error, func()) Element {
								if tc.emptyFallback {
									return nil
								}
								return Div(lbTestBox("inner-leaf", 30)).Style(fixedBoxStyle(60, 30, tc.hideFallback)).Paint(panicPaintWhen(tc.panicFallback))
							})
						}, func(error, func()) Element { return Div(lbTestBox("outer-leaf", 30)) })
					},
				}).Style(NewStyle().Width(100).Height(40).Build())
				hc := newLBHeadless(t, root, 120, 60, verify)
				requireSettled(t, hc, "mount")
				check := func(label string) {
					t.Helper()
					requireSettled(t, hc, label)
					if errs := hc.Errors(); len(errs) != 0 {
						t.Fatalf("%s: errors = %v, want the row to recover in place", label, errs)
					}
					if entry := firstRowEntry(t, hc); entry.hasLayoutBox != (tc.wantLeaf != "") {
						t.Fatalf("%s: row layout box recorded = %v", label, entry.hasLayoutBox)
					}
					if tc.wantLeaf == "" {
						return
					}
					info, err := hc.Inspect(tc.wantLeaf)
					if err != nil || info.Bounds.Width != 30 || info.Bounds.Height != 10 {
						t.Fatalf("%s: %s = %+v, err=%v, want 30x10", label, tc.wantLeaf, info.Bounds, err)
					}
				}
				hc.Run(func(any) { boom.Set(true) })
				check("frame that panics")
				hc.Frame()
				check("idle frame")
			})
		}
	}
}

// A builder can cause the layout error that takes away its constraints. Its next
// trigger must still rebuild it, or the error stays until something outside changes.
func TestLayoutBuilderRebuildsOutOfItsOwnLayoutError(t *testing.T) {
	envKey := NewEnvironmentKey(false)
	for hostName, host := range gridHosts() {
		sources := map[string]func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element{
			"state": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return reader(func(cx *Cx) bool { return bad.Get(cx) })
			},
			"computed": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				derived := NewComputed(func(rc ReadContext) bool { return bad.Get(rc) })
				return reader(func(cx *Cx) bool { return derived.Get(cx) })
			},
			"provider": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return Func(func(cx *Cx) Element {
					return WithEnvironment(envKey, bad.Get(cx), reader(func(cx *Cx) bool { return ReadEnvironment(cx, envKey) }))
				})
			},
			"closure": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return Func(func(cx *Cx) Element {
					isBad := bad.Get(cx)
					return reader(func(*Cx) bool { return isBad })
				})
			},
		}
		readers := map[string]func(read func(cx *Cx) bool) Element{
			"builder": func(read func(cx *Cx) bool) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					return Div(lbTestBox("leaf", 30)).Style(gridStyleInvalidWhen(read(cx)))
				})
			},
			"content": func(read func(cx *Cx) bool) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					return Func(func(cx *Cx) Element { return Div(lbTestBox("leaf", 30)).Style(gridStyleInvalidWhen(read(cx))) })
				})
			},
			"nil builder": func(read func(cx *Cx) bool) Element {
				return Func(func(cx *Cx) Element {
					if !read(cx) {
						return LayoutBuilder(nil).ID("leaf").Style(NewStyle().Width(30).Height(10).Build())
					}
					return LayoutBuilder(func(*Cx, BoxConstraints) Element { return Div().Style(invalidGridStyle()) }).ID("leaf").
						Style(NewStyle().Width(30).Height(10).Build())
				})
			},
		}
		for srcName, source := range sources {
			for readerName, reader := range readers {
				t.Run(hostName+"/"+srcName+"/"+readerName, func(t *testing.T) {
					bad := NewState(false)
					hc := newLBHeadless(t, Column(host(source(bad, reader))).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
					requireSettled(t, hc, "mount")
					for round := range 2 {
						hc.Run(func(any) { bad.Set(true) })
						requireSettled(t, hc, "error")
						if errs := hc.Errors(); len(errs) != 1 {
							t.Fatalf("round %d: errors = %v, want the layout error once", round, errs)
						}
						hc.Frame()
						requireSettled(t, hc, "idle error")
						hc.Run(func(any) { bad.Set(false) })
						requireSettled(t, hc, "recovery")
						if errs := hc.Errors(); len(errs) != 0 {
							t.Fatalf("round %d: errors after recovery = %v", round, errs)
						}
						if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
							t.Fatalf("round %d: leaf = %+v, err=%v, want width 30", round, info.Bounds, err)
						}
					}
				})
			}
		}
	}
}

// A builder whose rebuild does not clear the layout error absorbs its trigger after
// one attempt, and a builder that is not triggered does not run at all.
func TestLayoutBuilderLayoutErrorRebuildIsBounded(t *testing.T) {
	for hostName, host := range gridHosts() {
		t.Run(hostName, func(t *testing.T) {
			bad, width := NewState(false), NewState[float32](20)
			triggered, idle := 0, 0
			count := func(cx *Cx, builds *int) {
				if !IsVerifyReadOnly(cx) {
					*builds++
				}
			}
			root := host(Func(func(cx *Cx) Element {
				return Div(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						count(cx, &triggered)
						return lbTestBox("leaf", width.Get(cx))
					}),
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						count(cx, &idle)
						return lbTestBox("idle-leaf", 10)
					}),
				).Style(gridStyleInvalidWhen(bad.Get(cx)))
			}))
			hc := newLBHeadless(t, Column(root).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
			hc.Run(func(any) { bad.Set(true) })
			requireSettled(t, hc, "error")
			triggered, idle = 0, 0
			runSettled(t, hc, "change under error", func() { width.Set(30) })
			if triggered != 1 || idle != 0 {
				t.Fatalf("builds under the error: triggered=%d idle=%d, want 1 and 0", triggered, idle)
			}
			if errs := hc.Errors(); len(errs) != 1 {
				t.Fatalf("errors = %v, want the layout error", errs)
			}
			runSettled(t, hc, "error cleared outside", func() { bad.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// A builder mounted under a layout error has no constraints yet. It must neither keep
// frames busy nor miss its first build once the error is gone.
func TestLayoutBuilderMountedUnderLayoutErrorBuildsLater(t *testing.T) {
	for hostName, host := range gridHosts() {
		t.Run(hostName, func(t *testing.T) {
			bad := NewState(true)
			root := host(Func(func(cx *Cx) Element {
				return Div(plainLB(func(*Cx) Element { return lbTestBox("leaf", 30) })).Style(gridStyleInvalidWhen(bad.Get(cx)))
			}))
			hc := newLBHeadless(t, Column(root).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
			requireSettled(t, hc, "mount")
			if errs := hc.Errors(); len(errs) != 1 {
				t.Fatalf("errors = %v, want the layout error", errs)
			}
			runSettled(t, hc, "error cleared", func() { bad.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// Hidden content can turn invalid without failing layout. Showing it in the frame that
// also fixes it fails the first round, and the row must settle it like any other scope.
func TestVirtualRowLBRecoversFromLayoutErrorInPlace(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run(mode, func(t *testing.T) {
			hidden, bad := NewState(false), NewState(false)
			root := VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 60,
				BuildItem: func(*VirtualScrollContext, int) Element {
					return Func(func(cx *Cx) Element {
						return Div(Div(LayoutBuilder(func(*Cx, BoxConstraints) Element {
							return Func(func(cx *Cx) Element { return Div(lbTestBox("leaf", 30)).Style(gridStyleInvalidWhen(bad.Get(cx))) })
						})).Style(fixedBoxStyle(120, 60, hidden.Get(cx))))
					})
				},
			}).Style(NewStyle().Width(120).Height(60).Build())
			hc := newLBHeadless(t, root, 160, 80, verify)
			requireSettled(t, hc, "mount")
			runSettled(t, hc, "hide", func() { hidden.Set(true) })
			runSettled(t, hc, "turn invalid while hidden", func() { bad.Set(true) })
			hc.Run(func(any) { hidden.Set(false); bad.Set(false) })
			requireSettled(t, hc, "show fixed content")
			if errs := hc.Errors(); len(errs) != 0 {
				t.Fatalf("errors = %v, want the row to settle in place", errs)
			}
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// A row whose layout error persists leaves through the nearest boundary.
func TestVirtualRowLBLayoutErrorReachesBoundary(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run(mode, func(t *testing.T) {
			bad := NewState(false)
			root := VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 60,
				BuildItem: func(*VirtualScrollContext, int) Element {
					return ErrorBoundary(func(*Cx) Element {
						return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							return Div(lbTestBox("leaf", 30)).Style(gridStyleInvalidWhen(bad.Get(cx)))
						})
					}, func(error, func()) Element { return Div(lbTestBox("fallback-leaf", 40)) })
				},
			}).Style(NewStyle().Width(120).Height(60).Build())
			hc := newLBHeadless(t, root, 160, 80, verify)
			requireSettled(t, hc, "mount")
			hc.Run(func(any) { bad.Set(true) })
			requireSettled(t, hc, "row layout error")
			if info, err := hc.Inspect("fallback-leaf"); err != nil || info.Bounds.Width != 40 {
				t.Fatalf("fallback leaf = %+v, err=%v, want width 40", info.Bounds, err)
			}
		})
	}
}

// A fallback laid out during paint has one round left when its builders reach the scope
// limit. Its caller must learn that the layout it got is already out of date.
func TestFallbackLayoutReportsUnsettledBuilders(t *testing.T) {
	width := NewState[float32](20)
	hc := newLBHeadless(t, ErrorBoundary(func(*Cx) Element { panic("body") }, func(error, func()) Element {
		return plainLB(func(*Cx) Element { return lbTestFunc("leaf", func(cx *Cx) float32 { return width.Get(cx) }) })
	}), 100, 40, false)
	pipe := hc.win.pipeline
	boundary := findFirstKind(pipe.tree.rootNode(), kindErrorBoundary)
	layoutAgain := func(rounds uint8) bool {
		t.Helper()
		tx := &presentRestartState{
			width: 100, height: 40, scale: 1,
			baseTheme:    pipe.tree.app.Theme(),
			baseDir:      pipe.tree.effectiveLayoutDir(),
			lbScopeIters: map[NodeID]uint8{boundary.id: rounds},
		}
		fallbackID, needsRestart, err := pipe.computeFallbackLayoutWithBuilders(boundary, Rect{Width: 100, Height: 40}, 1, tx)
		if err != nil || fallbackID == invalidLayoutID {
			t.Fatalf("fallback layout = %v, err=%v", fallbackID, err)
		}
		return needsRestart
	}
	hc.app.Batch(func() { width.Set(30) })
	if layoutAgain(0) {
		t.Fatal("a settled fallback asked for another layout")
	}
	hc.app.Batch(func() { width.Set(40) })
	if !layoutAgain(maxLayoutBuilderScopeIters) {
		t.Fatal("a fallback stopped at the scope limit reported a finished layout")
	}
}

// A failure below a builder ends at the closest boundary whose fallback works, whatever
// layer the builder is in and whatever stage fails.
func TestLayoutBuilderFailureReachesWorkingBoundary(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(failing *State[bool], content func() Element) Element{
		"main": func(_ *State[bool], content func() Element) Element { return content() },
		"overlay": func(_ *State[bool], content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content() }}),
			)
		},
		"virtual row": func(_ *State[bool], content func() Element) Element {
			return lbTestRows(1, func(int) Element { return Div(content()) })
		},
		"fallback": func(failing *State[bool], content func() Element) Element {
			return ErrorBoundary(func(cx *Cx) Element { return fallbackTestBody(100, failing.Get(cx)) },
				func(error, func()) Element { return content() })
		},
		"fallback in overlay": func(failing *State[bool], content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return ErrorBoundary(func(cx *Cx) Element { return fallbackTestBody(100, failing.Get(cx)) },
						func(error, func()) Element { return content() })
				}}),
			)
		},
	}
	stages := map[string]func(failing bool) Element{
		"build": func(failing bool) Element {
			if failing {
				panic("content build")
			}
			return lbTestBox("leaf", 20)
		},
		"style": func(failing bool) Element {
			return Div().ID("leaf").Style(fixedBoxStyle(20, 10, false)).Paint(panicPaintWhen(failing))
		},
		"layout": func(bool) Element { return Text("text").ID("leaf") },
	}
	for hostName, host := range hosts {
		for stageName, stage := range stages {
			for _, innerWorks := range []bool{true, false} {
				for mode, verify := range verifyModes {
					if stageName == "layout" && verify {
						continue // the measure hook only exists in the production tree
					}
					t.Run(fmt.Sprintf("%s/%s/inner fallback works %v/%s", hostName, stageName, innerWorks, mode), func(t *testing.T) {
						failing := NewState(false)
						hc := newLBHeadless(t, host(failing, func() Element {
							return ErrorBoundary(func(*Cx) Element {
								return ErrorBoundary(func(*Cx) Element {
									return plainLB(func(*Cx) Element { return Func(func(cx *Cx) Element { return stage(failing.Get(cx)) }) })
								}, func(error, func()) Element {
									if !innerWorks {
										panic("inner fallback")
									}
									return lbTestBox("inner", 30)
								})
							}, func(error, func()) Element { return lbTestBox("outer", 30) })
						}), 200, 150, verify)
						tree := hc.win.pipeline.tree
						if stageName == "layout" {
							tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
								if n := tree.arena.resolve(id); failing.Peek() && n != nil && n.cold != nil && n.cold.explicitID == "leaf" {
									panic("content layout")
								}
								return layout.Size[float32]{}, false
							}
						}
						fail := func() {
							hc.Run(func(any) {
								failing.Set(true)
								if leaf := findNodeByID(tree.rootNode(), "leaf"); leaf != nil {
									tree.layout.MarkDirty(leaf.layoutID)
									tree.markDirty(leaf, dirtyLayout)
								}
							})
						}
						if strings.HasPrefix(hostName, "fallback") && !innerWorks {
							// Painting already used one of the recoveries a frame may make.
							defer func() {
								if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "inner fallback") {
									t.Fatalf("panic = %v, want the error of the inner fallback", r)
								}
							}()
							fail()
							return
						}
						fail()
						want, other := "inner", "outer"
						if !innerWorks {
							want, other = other, want
						}
						for _, label := range []string{"failing frame", "idle frame"} {
							requireSettled(t, hc, label)
							if info, err := hc.Inspect(want); err != nil || info.Bounds.Width != 30 || info.Bounds.Height != 10 {
								t.Fatalf("%s: %s = %+v, err=%v, want 30x10", label, want, info.Bounds, err)
							}
							if _, err := hc.Inspect(other); err == nil {
								t.Fatalf("%s: %s is mounted too", label, other)
							}
							if errs := hc.Errors(); len(errs) != 0 {
								t.Fatalf("%s: errors = %v", label, errs)
							}
							hc.Frame()
						}
					})
				}
			}
		}
	}
}
