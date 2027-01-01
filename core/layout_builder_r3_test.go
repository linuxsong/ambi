package core

import (
	"errors"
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
	child := tree.arena.alloc()
	child.parentPtr = lbNode
	ref := NewRef()
	child.cold = &nodeCold{ref: ref}
	lbNode.children = []*RenderNode{child}
	meta := collectLBPostCommitPurgedFaultMeta(lbNode, make([]pendingLBStyleRecovery, 1))
	if meta == nil || len(meta.refs) != 1 || meta.refs[0] != ref || len(meta.nodeIDs) != 1 || meta.nodeIDs[0] != child.id {
		t.Fatalf("post-commit metadata = %+v, want child ref and ID", meta)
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
				hc.Run(func(any) { mode.Set(1) })
				hc.Frame()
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
		anchorRef := NewRef()
		root := Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content:   func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) },
			}),
		).Style(NewStyle().Width(440).Height(120).Build())
		hc := newLBHeadless(t, root, 440, 120, true)
		ovNode := findFirstKind(hc.win.pipeline.tree.rootNode(), kindOverlay)
		ovNode.overlayCold().ovDirty |= ovDirtyLayout
		hc.win.pipeline.restorePendingOverlayPostLayoutSubDirty()
		if hc.win.pipeline.tree.rootNode().dirty&subDirtyOverlay == 0 {
			t.Fatal("ovDirtyLayout did not restore subDirtyOverlay on ancestors")
		}
		if errors.Is(hc.win.pipeline.lastVerifyErr, errLayoutBuilderCycle) {
			t.Fatalf("unexpected cycle after convergence: %v", hc.win.pipeline.lastVerifyErr)
		}
	})
}
