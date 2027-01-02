package core

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestVirtualRowLayoutBuilderBuildsAndRebuilds(t *testing.T) {
	rowW := NewState(float32(80))
	builds := 0
	root := Func(func(cx *Cx) Element {
		return VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  2,
			ItemExtent: 30,
			BuildItem: func(_ *VirtualScrollContext, index int) Element {
				childID := "row-lb-child-0"
				if index == 1 {
					childID = "row-lb-child-1"
				}
				return LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						builds++
					}
					return Div().ID(childID).Style(NewStyle().Width(c.MaxWidth).Height(20).Build())
				}).ID("row-lb")
			},
		}).Style(NewStyle().Width(rowW.Get(cx)).Height(70).Build())
	})
	hc := newLBHeadless(t, root, 200, 100, true)
	if builds != 2 {
		t.Fatalf("initial row LB builds = %d, want 2", builds)
	}
	info, err := hc.Inspect("row-lb-child-0")
	if err != nil || info.Bounds.Width != 80 {
		t.Fatalf("initial row child bounds = %+v, err=%v", info.Bounds, err)
	}
	runLBFrames(t, hc, func(any) { rowW.Set(120) })
	if builds != 4 {
		t.Fatalf("row LB builds after width change = %d, want 4", builds)
	}
	info, err = hc.Inspect("row-lb-child-0")
	if err != nil || info.Bounds.Width != 120 {
		t.Fatalf("resized row child bounds = %+v, err=%v", info.Bounds, err)
	}
}

func TestVirtualRowLBPendingPrecheckAndHiddenState(t *testing.T) {
	raw := NewState(1)
	parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
	hidden := NewState(false)
	builds := 0
	root := Func(func(cx *Cx) Element {
		return VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 30,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						builds++
					}
					_ = parity.Get(cx)
					return Div().ID("row-lb-child")
				}).ID("row-lb").Style(NewStyle().Hidden(hidden.Get(vc)).Build())
			},
		}).Style(NewStyle().Width(100).Height(40).Build())
	})
	hc := newLBHeadless(t, root, 120, 60, true)
	tree := hc.win.pipeline.tree
	vsNode := findFirstVirtualScrollNode(tree.rootNode())
	lbNode := findNodeByID(tree.rootNode(), "row-lb")
	if vsNode == nil || lbNode == nil || builds != 1 {
		t.Fatalf("missing row LB or wrong initial builds: vs=%v lb=%v builds=%d", vsNode != nil, lbNode != nil, builds)
	}
	hc.app.Batch(func() { raw.Set(3) })
	if !rowSubtreeHasPendingLBWork(tree, lbNode, false) {
		t.Fatal("existing-state precheck must conservatively retain computedCheck work")
	}
	if builds != 1 {
		t.Fatalf("read-only precheck evaluated the builder: builds=%d", builds)
	}
	if resolveVirtualScrollRowsLogicalWork(tree, vsNode) {
		t.Fatal("same-parity Check->Clean must not report logical work")
	}
	hc.app.Batch(func() { raw.Set(4) })
	if !resolveVirtualScrollRowsLogicalWork(tree, vsNode) {
		t.Fatal("changed parity must report logical work")
	}
	hc.Frame()
	if builds != 2 {
		t.Fatalf("changed parity builds = %d, want 2", builds)
	}
	runLBFrames(t, hc, func(any) { hidden.Set(true) })
	lbNode = findNodeByID(tree.rootNode(), "row-lb")
	if builds != 2 {
		t.Fatalf("hidden row LB ran Path 1: builds=%d", builds)
	}
	if !lbNode.layoutBuilderCold().needsBuild || lbNode.dirty&dirtyPostLayout != 0 {
		t.Fatalf("hidden row LB cold state = needsBuild=%v dirty=%#x flags=%#x childHidden=%v", lbNode.layoutBuilderCold().needsBuild, lbNode.dirty, lbNode.flags, lbNode.layoutBuilderCold().childStyleCtx.hidden)
	}
	runLBFrames(t, hc, func(any) { hidden.Set(false) })
	if builds != 3 {
		t.Fatalf("visible row LB builds = %d, want 3", builds)
	}
}

func TestLBScopeLimitDiagnosticDedupePerScope(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	pipe := newFramePipeline(newTreeStore(app), nil)
	reports := 0
	app.OnError(func(err error) {
		if errors.Is(err, errLayoutBuilderIterationLimit) {
			reports++
		}
	})
	hitLimit := func(ids ...NodeID) {
		pipe.lb.advanceFrameEpoch()
		for _, id := range ids {
			pipe.reportLBScopeLimitDiagnostic(lbScopeSpec{scopeID: id})
		}
	}
	for _, step := range []struct {
		name        string
		ids         []NodeID
		wantReports int
		wantRecords int
	}{
		{name: "every scope reports once per frame", ids: []NodeID{0, 1, 2, 1, 0}, wantReports: 3, wantRecords: 3},
		{name: "a consecutive frame stays silent", ids: []NodeID{0, 1}, wantReports: 3, wantRecords: 3},
		{name: "a frame below the limit prunes the scope that recovered first", wantReports: 3, wantRecords: 2},
		{name: "a scope reports again after one clean frame", ids: []NodeID{1}, wantReports: 4, wantRecords: 1},
	} {
		hitLimit(step.ids...)
		if reports != step.wantReports || len(pipe.lb.limitEpochs) != step.wantRecords {
			t.Fatalf("%s: reports=%d records=%v, want %d reports and %d records", step.name, reports, pipe.lb.limitEpochs, step.wantReports, step.wantRecords)
		}
	}
}

func TestOracleComparesLBLimitedScopes(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	mainPipe := newFramePipeline(newTreeStore(app), nil)
	refPipe := newFramePipeline(newTreeStore(app), nil)
	refLive := refPipe.tree.arena.alloc().id
	mainLive, mainUnmapped := mainPipe.tree.arena.alloc().id, mainPipe.tree.arena.alloc().id
	mainDead := mainUnmapped + 1000
	mainToRef := map[NodeID]NodeID{mainLive: refLive}
	mainPipe.lb.frameEpoch, refPipe.lb.frameEpoch = 5, 5
	for _, tc := range []struct {
		name      string
		main, ref map[NodeID]uint64
		wantErr   bool
	}{
		{name: "no limited scope"},
		{name: "same scopes", main: map[NodeID]uint64{0: 5, mainLive: 5}, ref: map[NodeID]uint64{0: 5, refLive: 5}},
		{name: "record from an earlier frame", main: map[NodeID]uint64{0: 4, mainLive: 4}},
		{name: "main scope that died", main: map[NodeID]uint64{mainDead: 5}},
		{name: "reference scope that died", ref: map[NodeID]uint64{refLive + 1000: 5}},
		{name: "main tree only", main: map[NodeID]uint64{0: 5}, wantErr: true},
		{name: "main scope only", main: map[NodeID]uint64{mainLive: 5}, wantErr: true},
		{name: "live main scope without a reference node", main: map[NodeID]uint64{mainUnmapped: 5}, wantErr: true},
		{name: "reference tree only", ref: map[NodeID]uint64{0: 5}, wantErr: true},
		{name: "reference scope only", ref: map[NodeID]uint64{refLive: 5}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mainPipe.lb.limitEpochs, refPipe.lb.limitEpochs = tc.main, tc.ref
			if err := compareLBLimitedScopes(mainPipe, refPipe, mainToRef); (err != nil) != tc.wantErr {
				t.Fatalf("compareLBLimitedScopes = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}

func TestVirtualRowLBRecoveryAndEscape(t *testing.T) {
	for _, tc := range []struct {
		name    string
		innerEB bool
		wantID  string
	}{
		{name: "inner_boundary_recovers", innerEB: true, wantID: "row-inner-fallback"},
		{name: "escape_tears_down_and_recovers_outer", innerEB: false, wantID: "row-outer-fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outerErr := false
			root := ErrorBoundary(func(*Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						lb := LayoutBuilder(func(*Cx, BoxConstraints) Element {
							panic("row-lb-build")
						})
						if tc.innerEB {
							return ErrorBoundary(func(*Cx) Element { return lb }, func(error, func()) Element {
								return Div().ID("row-inner-fallback")
							})
						}
						return lb
					},
				}).Style(NewStyle().Width(100).Height(40).Build())
			}, func(error, func()) Element {
				outerErr = true
				return Div().ID("row-outer-fallback")
			})
			hc := newLBHeadless(t, root, 120, 60, true)
			if _, err := hc.Inspect(tc.wantID); err != nil {
				t.Fatalf("missing %s: %v (outerErr=%v)", tc.wantID, err, outerErr)
			}
			if tc.innerEB && outerErr {
				t.Fatal("inner recovery escaped to the outer boundary")
			}
		})
	}
}

func TestLayoutBuilderDefaultNodePath(t *testing.T) {
	hc := newLBHeadless(t, LayoutBuilder(func(*Cx, BoxConstraints) Element {
		return Div()
	}), 100, 40, true)
	if _, err := hc.InspectPath("~layout-builder[0]"); err != nil {
		t.Fatalf("default LayoutBuilder path: %v", err)
	}
}

func TestLBTapeTruncationScopeFilter(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	tree := newTreeStore(app)
	vsNode := tree.arena.alloc()
	vsNode.kind = kindVirtualScroll
	lbNode := tree.arena.alloc()
	lbNode.kind = kindLayoutBuilder
	lbNode.parentPtr = vsNode
	vsNode.children = []*RenderNode{lbNode}
	truncated := map[NodeID]struct{}{vsNode.id: {}}
	if !lbTapeKeyInTruncatedVS(oracleLBKey{hostID: lbNode.id}, truncated, nil, tree) {
		t.Fatal("hostID inside truncated VS must be exempt")
	}
	if lbTapeKeyInTruncatedVS(oracleLBKey{hostID: lbNode.id}, nil, nil, tree) {
		t.Fatal("empty truncation set must not exempt")
	}
	vsPath := canonicalPathOfNode(vsNode)
	pathKey := oracleLBKey{hostID: ^NodeID(0), path: vsPath + "/layout-builder@0"}
	if !lbTapeKeyInTruncatedVS(pathKey, truncated, nil, tree) {
		t.Fatal("canonical path inside truncated VS must be exempt")
	}
	pathKey.path = "div@0/layout-builder@0"
	if lbTapeKeyInTruncatedVS(pathKey, truncated, nil, tree) {
		t.Fatal("unrelated path must not be exempt")
	}

	mainTree := newTreeStore(app)
	var mainLB *RenderNode
	for range 4 {
		mainLB = mainTree.arena.alloc()
	}
	refTree := newTreeStore(app)
	refVS := refTree.arena.alloc()
	refVS.kind = kindVirtualScroll
	refOverlay := refTree.arena.alloc()
	refOverlay.kind = kindOverlay
	refOverlay.parentPtr = refVS
	refLB := refTree.arena.alloc()
	refLB.kind = kindLayoutBuilder
	refLB.parentPtr = refOverlay
	refTree.arena.alloc()
	mainToRef := map[NodeID]NodeID{mainLB.id: refLB.id}
	refTruncated := map[NodeID]struct{}{refVS.id: {}}
	key := oracleLBKey{hostID: mainLB.id}
	if lbTapeKeyInTruncatedVS(key, refTruncated, nil, refTree) {
		t.Fatal("unmapped ID must not accidentally exempt an unrelated reference node")
	}
	if !lbTapeKeyInTruncatedVS(key, refTruncated, mainToRef, refTree) {
		t.Fatal("mapped LB inside Overlay inside truncated VS must be exempt")
	}
	collisionKey := oracleLBKey{hostID: refVS.id, path: "main/unmapped"}
	if lbTapeKeyInTruncatedVS(collisionKey, refTruncated, mainToRef, refTree) {
		t.Fatal("unmapped main hostID colliding with a truncated reference VS must not be exempt")
	}
	tape := newVerifyBuildTape()
	tape.recordUnfrozenBlockedLBBit(key, lbUnfreezeReconciled)
	tape.recordLBReconciled(key, false)
	if summary := tape.unconsumedSummaryExcept(refTruncated, mainToRef, refTree); summary != "" {
		t.Fatalf("mapped truncated tape entries were not exempt: %s", summary)
	}
}

func TestLayoutBuilderDelayWakeUsesPostLayoutDirty(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	tree := newTreeStore(app)
	n := tree.arena.alloc()
	n.cold = &nodeCold{buildSub: &nodeSubscriber{tree: tree, nodeID: n.id, kind: subPostLayout}}
	tree.markDelayWakeRecDirty(n, delayWakeRec{reconcileAt: time.Now()})
	if n.dirty&dirtyPostLayout == 0 || n.dirty&dirtyReconcile != 0 {
		t.Fatalf("markDelayWakeRecDirty flags = %#x", n.dirty)
	}
	n.dirty = 0
	tree.flushDueNodeDelayWake(n, delayWakeRec{reconcileAt: time.Now().Add(-time.Second)}, time.Now())
	if n.dirty&dirtyPostLayout == 0 || n.dirty&dirtyReconcile != 0 {
		t.Fatalf("flushDueNodeDelayWake flags = %#x", n.dirty)
	}
}

func TestMergePurgedFaultMetaDeduplicates(t *testing.T) {
	ref := NewRef()
	left := &purgedFaultMeta{refs: []*Ref{ref}, nodeIDs: []NodeID{1}, deadOverlayIDs: []NodeID{9}}
	right := &purgedFaultMeta{refs: []*Ref{ref}, nodeIDs: []NodeID{1, 2}, deadOverlayIDs: []NodeID{9}}
	got := mergePurgedFaultMeta(left, right)
	if len(got.refs) != 1 || len(got.nodeIDs) != 2 || len(got.deadOverlayIDs) != 1 {
		t.Fatalf("merged metadata was not deduplicated: %+v", got)
	}
}

// A Computed read by a builder inside a row can panic while discrete input checks for
// pending work. The error belongs to the boundary in the row, not to the input.
func TestRowLayoutBuilderComputedPanicReachesItsBoundary(t *testing.T) {
	boom := NewState(false)
	value := NewComputed(func(rc ReadContext) int {
		if boom.Get(rc) {
			panic("computed panic")
		}
		return 1
	})
	hc := newLBHeadless(t, VirtualScroll(VirtualScrollSpec{
		Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 40,
		BuildItem: func(*VirtualScrollContext, int) Element {
			return Div(ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					value.Get(cx)
					return Div().ID("row-leaf").Style(NewStyle().Width(20).Height(10).Build())
				})
			}, func(error, func()) Element {
				return Div().ID("row-fallback").Style(NewStyle().Width(20).Height(10).Build())
			}))
		},
	}).Style(NewStyle().Width(100).Height(80).Build()), 100, 80, true)
	if _, err := hc.Inspect("row-leaf"); err != nil {
		t.Fatal(err)
	}
	hc.app.Batch(func() { boom.Set(true) })
	if !hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("the changed Computed reports no work")
	}
	mustOracleFrame(t, hc)
	if _, err := hc.Inspect("row-fallback"); err != nil {
		t.Fatalf("the boundary in the row did not catch the panic: %v", err)
	}
}

// A phase violation is no error a boundary may catch. In a row it still has to take down
// what the builder has moved so far before it reaches the caller.
func TestVirtualRowLBPhaseViolationReachesCaller(t *testing.T) {
	for _, inBuilder := range []bool{true, false} {
		t.Run(fmt.Sprintf("in builder %v", inBuilder), func(t *testing.T) {
			bad, key := NewState(false), NewGlobalKey()
			unmounts := 0
			content := func(cx *Cx) Element {
				violate := bad.Get(cx)
				moved := Element(Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onUnmount: func() { unmounts++ }}
				}).GlobalKey(key))
				if violate {
					moved = Div(moved)
				}
				return Row(lbTestBox("leaf", 20), moved, Func(func(*Cx) Element {
					if violate {
						panic(lifecyclePhaseError{op: "test", phase: phaseBuild.String()})
					}
					return nil
				}))
			}
			hc := newLBHeadless(t, ErrorBoundary(func(*Cx) Element {
				return lbTestRows(1, func(int) Element {
					return plainLB(func(cx *Cx) Element {
						if inBuilder {
							return content(cx)
						}
						return Func(content)
					})
				})
			}, func(error, func()) Element { return lbTestBox("fallback", 30) }), 200, 100, false)
			value := callRecover(func() { hc.Run(func(any) { bad.Set(true) }) })
			if !isUncatchablePanic(value) {
				t.Fatalf("panic = %v, want the phase violation", value)
			}
			if _, err := hc.Inspect("fallback"); err == nil {
				t.Fatal("a boundary caught the phase violation")
			}
			hc.Run(func(any) { bad.Set(false) })
			requireSettled(t, hc, "recovered")
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 20 || unmounts != 1 {
				t.Fatalf("leaf = %+v, err=%v after %d unmounts, want width 20 after 1", info.Bounds, err, unmounts)
			}
		})
	}
}
