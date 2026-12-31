package core

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func vsBoxStyle(w, h float32) Style {
	return NewStyle().Width(w).Height(h).Build()
}

func findFirstVirtualScrollNode(n *RenderNode) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if n.kind == kindVirtualScroll {
		return n
	}
	for _, ch := range n.children {
		if found := findFirstVirtualScrollNode(ch); found != nil {
			return found
		}
	}
	return nil
}

func TestVirtualScrollPhase3bFixedVariableSubRowAndDataVersion(t *testing.T) {
	// 1. Fixed-extent vertical list: sub-row wheel scroll does 0 Renders / 0 Layouts / 0 BuildItem calls.
	buildCalls := 0
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  200,
			ItemExtent: 40,
			Overscan:   1,
			BuildItem: func(_ *VirtualScrollContext, index int) Element {
				buildCalls++
				return Div(Text("row-" + strconv.Itoa(index))).ID("r")
			},
		}).ID("vs").Style(vsBoxStyle(200, 120)),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc.Close()

	vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
	if vsNode == nil {
		t.Fatal("VirtualScroll node not found")
	}
	vc := vsNode.virtualCold()
	if len(vc.mountedRows) != 4 || vc.windowStart != 0 || vc.windowEnd != 3 {
		t.Fatalf("mountedRows=%d [%d..%d], want 4 [0..3]", len(vc.mountedRows), vc.windowStart, vc.windowEnd)
	}
	if info, err := hc.Inspect("vs"); err != nil || info.Scroll.ContentHeight != 8000 || info.Scroll.MaxY != 7880 {
		t.Fatalf("Inspect(vs) = (%+v, %v), want contentH=8000 maxY=7880", info.Scroll, err)
	}
	if info, err := hc.InspectPath("%i2/r"); err != nil || info.Bounds != (corebridge.Rect{X: 0, Y: 80, Width: 200, Height: 40}) {
		t.Fatalf("InspectPath(%%i2/r) = (%+v, %v), want (0,80,200,40)", info.Bounds, err)
	}

	// Scroll 5px into row 0 so the window is [0..4] (crossing exact 120px boundary once).
	hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
	hc.Frame()

	// Now scroll another 5px strictly within row 0 (5px -> 10px): 0 builds, 0 Renders, 0 Layouts.
	buildsBefore := buildCalls
	cBefore := hc.Counters()
	hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
	hc.Frame()
	cAfter := hc.Counters()
	if buildCalls != buildsBefore || cAfter.Renders != cBefore.Renders || cAfter.Layouts != cBefore.Layouts {
		t.Fatalf("sub-row wheel scroll triggered work: builds %d->%d renders %d->%d layouts %d->%d",
			buildsBefore, buildCalls, cBefore.Renders, cAfter.Renders, cBefore.Layouts, cAfter.Layouts)
	}

	// 2. DataVersion == 0 vs != 0 rescan contract (Neon P0-4).
	parentTick := NewState(0)
	verState := NewState[uint64](0)
	labelPrefix := NewState("v0")
	extentCalls := 0
	varBuildCalls := 0
	hcVar := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = parentTick.Get(cx)
			dv := verState.Get(cx)
			pfx := labelPrefix.Get(cx)
			return VirtualScroll(VirtualScrollSpec{
				Axis:        ScrollAxisVertical,
				ItemCount:   20,
				DataVersion: dv,
				ItemExtentAt: func(_ int) float32 {
					extentCalls++
					return 30
				},
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					varBuildCalls++
					return Div(Text(pfx + "-" + strconv.Itoa(index))).ID("item")
				},
			}).ID("vsv").Style(vsBoxStyle(200, 90))
		}),
		Width:                200,
		Height:               90,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcVar.Close()

	if extentCalls != 20 {
		t.Fatalf("initial extentCalls = %d, want 20", extentCalls)
	}
	// Sub-row wheel with DataVersion == 0 must do 0 extent rescans.
	hcVar.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 45, DeltaY: 4})
	hcVar.Frame()
	if extentCalls != 20 {
		t.Fatalf("wheel scroll caused extent rescan: %d, want 20", extentCalls)
	}
	varBuildsBefore := varBuildCalls
	// Parent rebuild with DataVersion == 0 and same count rescans extents AND updates BuildItem closure.
	hcVar.Run(func(any) { labelPrefix.Set("v1") })
	hcVar.Frame()
	if extentCalls != 40 {
		t.Fatalf("DataVersion==0 parent rebuild extentCalls = %d, want 40", extentCalls)
	}
	if varBuildCalls <= varBuildsBefore {
		t.Fatalf("DataVersion==0 parent rebuild did not re-run BuildItem: %d -> %d", varBuildsBefore, varBuildCalls)
	}
	// Switch to DataVersion = 7 -> rebuilds once; unrelated parent rebuild must do 0 extent rescans!
	hcVar.Run(func(any) { verState.Set(7) })
	hcVar.Frame()
	if extentCalls != 60 {
		t.Fatalf("DataVersion=7 rebuild extentCalls = %d, want 60", extentCalls)
	}
	hcVar.Run(func(any) { parentTick.Set(1) })
	hcVar.Frame()
	if extentCalls != 60 {
		t.Fatalf("DataVersion!=0 unrelated parent rebuild rescanned extents: %d, want 60", extentCalls)
	}
}

func TestVirtualScrollPhase3bHandleIsolationAuditAndRollback(t *testing.T) {
	// 1. Shell vs clean VirtualScroll live row GlobalKey collision & shell ErrorBoundary rollback (Neon P0-1).
	// 1a. Phase 1 rollback of Shell's GlobalKey keeps {vsID, gk} isolated during Phase 1 (never stolen/clobbered)
	//     and propagates the same-frame rollback tombstone (tombstone_blocks_right) into Phase 3b matching Oracle.
	{
		gkP1 := NewGlobalKey()
		emitP1 := NewState(false)
		hcP1 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				ErrorBoundary(
					func(cx *Cx) Element {
						if emitP1.Get(cx) {
							return Div(
								Div().GlobalKey(gkP1).ID("p1-shell-dup"),
								Func(func(*Cx) Element { panic("p1-shell-boom") }),
							)
						}
						return Div().ID("p1-shell-ok")
					},
					func(_ error, _ func()) Element { return Text("p1-shell-fb").ID("p1-shell-fb") },
				),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						if index == 0 {
							return Div().GlobalKey(gkP1).ID("p1-vs-gk")
						}
						return Div().ID("p1-vs-row")
					},
				}).ID("p1-vs").Style(vsBoxStyle(200, 60)),
			).Style(vsBoxStyle(200, 100)),
			Width:                200,
			Height:               100,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		vsP1 := findFirstVirtualScrollNode(hcP1.liveTree().rootNode())
		row0P1 := vsP1.virtualCold().mountedRows[0].nodeID
		sgkP1 := scopedGlobalKey{hostID: vsP1.id, key: gkP1}
		emitP1.Set(true)
		p1 := hcP1.win.pipeline.tree.runRootPhase1(
			hcP1.win.pipeline.rootEl,
			hcP1.win.pipeline.tree.baseCx(),
			false,
			hcP1.win.pipeline.enqueueBoundaryError,
		)
		if p1.seenGlobalKeys[gkP1] != 0 {
			t.Fatalf("expected Phase 1 rollback tombstone 0 for gkP1, got %d", p1.seenGlobalKeys[gkP1])
		}
		if got := hcP1.liveTree().globalKeys[sgkP1]; got != row0P1 {
			t.Fatalf("Phase 1 shell rollback clobbered {vsID, gk}: got=%d want=%d", got, row0P1)
		}
		if _, leaked := hcP1.liveTree().globalKeys[scopedGlobalKey{hostID: 0, key: gkP1}]; leaked {
			t.Fatal("Phase 1 shell rollback leaked {0, gk}")
		}
		if n := hcP1.liveTree().arena.resolve(row0P1); n == nil || n.flags&flagDead != 0 {
			t.Fatalf("Phase 1 shell rollback killed clean VS live row %d", row0P1)
		}
		hcP1.Close()
	}

	gkShared := NewGlobalKey()
	emitInShell := NewState(false)
	var shellCaught error
	var vsRollbackCaught error
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					if emitInShell.Get(cx) {
						return Div(
							Div().GlobalKey(gkShared).ID("shell-dup"),
							Func(func(*Cx) Element { panic("shell-phase1-boom") }),
						)
					}
					return Div().ID("shell-ok")
				},
				func(_ error, _ func()) Element {
					return Text("shell-fb").ID("shell-fb")
				},
			).OnError(func(err error) { shellCaught = err }),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  3,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().GlobalKey(gkShared).ID("vs-gk")
							}
							return Div().ID("vs-row")
						},
					}).ID("vs-clean").Style(vsBoxStyle(200, 90))
				},
				func(_ error, _ func()) Element {
					return Text("vs-fb").ID("vs-fb")
				},
			).OnError(func(err error) { vsRollbackCaught = err }),
		).Style(vsBoxStyle(200, 120)),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    true,
	})
	defer hc.Close()

	vsClean := findFirstVirtualScrollNode(hc.liveTree().rootNode())
	row0ID := vsClean.virtualCold().mountedRows[0].nodeID
	sgkVS := scopedGlobalKey{hostID: vsClean.id, key: gkShared}
	if hc.liveTree().globalKeys[sgkVS] != row0ID {
		t.Fatalf("expected clean VS globalKey under hostID=%d", vsClean.id)
	}
	// Full frame with VerifyIncremental=true (D4724 #1): Phase 1 shell rollback tombstone
	// stops at the deferred VirtualScroll boundary; clean VS keeps its live row intact.
	hc.Run(func(any) { emitInShell.Set(true) })
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("VerifyIncremental failed after shell rollback: %v", hc.win.pipeline.lastVerifyErr)
	}
	if shellCaught == nil || !strings.Contains(shellCaught.Error(), "shell-phase1-boom") {
		t.Fatalf("expected shell ErrorBoundary to catch shell-phase1-boom, got %v", shellCaught)
	}
	if vsRollbackCaught != nil {
		t.Fatalf("D4724 #1: Phase 1 tombstone must stop at VirtualScroll boundary, got vsErr=%v", vsRollbackCaught)
	}
	if _, err := hc.Inspect("shell-fb"); err != nil {
		t.Fatalf("expected shell-fb fallback rendered: %v", err)
	}
	if _, err := hc.Inspect("vs-gk"); err != nil {
		t.Fatalf("expected clean VS row vs-gk to survive shell rollback: %v", err)
	}

	// Contrast (D4724 #2): a LIVE non-failing Shell holding the same GlobalKey as VS
	// MUST still be arbitrated at the layer boundary, rejecting the duplicate VS row.
	gkLiveDup := NewGlobalKey()
	stealLive := NewState(false)
	var liveDupVSErr error
	hcLiveDup := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			Func(func(cx *Cx) Element {
				if stealLive.Get(cx) {
					return Div().GlobalKey(gkLiveDup).ID("live-shell-winner")
				}
				return Div().ID("live-shell-idle")
			}),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().GlobalKey(gkLiveDup).ID("live-vs-dup")
							}
							return Div().ID("live-vs-other")
						},
					}).Style(vsBoxStyle(200, 60))
				},
				func(_ error, _ func()) Element { return Text("live-vs-fb").ID("live-vs-fb") },
			).OnError(func(err error) { liveDupVSErr = err }),
		).Style(vsBoxStyle(200, 100)),
		Width:                200,
		Height:               100,
		VerifyIncrementalSet: true,
		VerifyIncremental:    true,
	})
	defer hcLiveDup.Close()
	hcLiveDup.Run(func(any) { stealLive.Set(true) })
	if hcLiveDup.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("live shell vs VS dup VerifyIncremental failed: %v", hcLiveDup.win.pipeline.lastVerifyErr)
	}
	if !errors.Is(liveDupVSErr, errDuplicateGlobalKey) {
		t.Fatalf("expected live shell winner to reject duplicate VS row, got %v", liveDupVSErr)
	}
	if _, err := hcLiveDup.Inspect("live-shell-winner"); err != nil {
		t.Fatalf("expected live-shell-winner mounted: %v", err)
	}
	if _, err := hcLiveDup.Inspect("live-vs-fb"); err != nil {
		t.Fatalf("expected live-vs-fb mounted: %v", err)
	}

	// 1b. Shell emits the same Ref as clean VS live row then panics in Phase 1 ->
	//     Ref is rolled back without tombstone, preserving clean VS live row and Ref with zero vsErr.
	refShared := NewRef()
	emitRefInShell := NewState(false)
	var refShellCaught error
	var refVSCaught error
	hcRef := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					if emitRefInShell.Get(cx) {
						return Div(
							Div().Ref(refShared).ID("shell-ref-dup"),
							Func(func(*Cx) Element { panic("shell-ref-boom") }),
						)
					}
					return Div().ID("shell-ref-ok")
				},
				func(_ error, _ func()) Element { return Text("shell-ref-fb").ID("shell-ref-fb") },
			).OnError(func(err error) { refShellCaught = err }),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().Ref(refShared).ID("vs-ref-row")
							}
							return Div().ID("vs-ref-other")
						},
					}).ID("vs-ref-clean").Style(vsBoxStyle(200, 60))
				},
				func(_ error, _ func()) Element { return Text("vs-ref-fb").ID("vs-ref-fb") },
			).OnError(func(err error) { refVSCaught = err }),
		).Style(vsBoxStyle(200, 100)),
		Width:                200,
		Height:               100,
		VerifyIncrementalSet: true,
		VerifyIncremental:    true,
	})
	defer hcRef.Close()
	vsRefNode := findFirstVirtualScrollNode(hcRef.liveTree().rootNode())
	refRow0ID := vsRefNode.virtualCold().mountedRows[0].nodeID
	hcRef.Run(func(any) { emitRefInShell.Set(true) })
	if refShellCaught == nil || !strings.Contains(refShellCaught.Error(), "shell-ref-boom") {
		t.Fatalf("expected shell-ref-boom, got %v", refShellCaught)
	}
	if refVSCaught != nil {
		t.Fatalf("expected clean VS untouched after shell Ref rollback, got %v", refVSCaught)
	}
	if refShared.NodeID() != refRow0ID {
		t.Fatalf("shell Ref rollback corrupted live VS Ref: got=%d want=%d", refShared.NodeID(), refRow0ID)
	}

	// Shell emits the same GlobalKey as clean VS live row: Phase 3b full audit detects collision!
	var vsCaught error
	emitInShell2 := NewState(false)
	gk2 := NewGlobalKey()
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			Func(func(cx *Cx) Element {
				if emitInShell2.Get(cx) {
					return Div().GlobalKey(gk2).ID("shell-dup2")
				}
				return Div().ID("shell-ok2")
			}),
			ErrorBoundary(
				func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().GlobalKey(gk2).ID("vs2-gk")
							}
							return Div().ID("vs2-r")
						},
					}).Style(vsBoxStyle(200, 60))
				},
				func(_ error, _ func()) Element {
					return Text("vs-fb").ID("vs-fb")
				},
			).OnError(func(err error) { vsCaught = err }),
		).Style(vsBoxStyle(200, 120)),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc2.Close()
	hc2.Run(func(any) { emitInShell2.Set(true) })
	hc2.Frame()
	if !errors.Is(vsCaught, errDuplicateGlobalKey) {
		t.Fatalf("shell vs clean VS GlobalKey collision err = %v, want errDuplicateGlobalKey", vsCaught)
	}

	// 2. Non-full-audit main frame (!phase1Ran): clean VS A holds Ref R, dirty sibling VS B emits Ref R (Neon P0-2).
	sharedRef := NewRef()
	triggerB := NewState(false)
	var bCaught error
	hc3 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 25,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return Div().Ref(sharedRef).ID("a0")
					}
					return Div().ID("a1")
				},
			}).Style(vsBoxStyle(200, 50)),
			ErrorBoundary(
				func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 25,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 && triggerB.Get(vc) {
								return Div().Ref(sharedRef).ID("b0")
							}
							return Div().ID("b1")
						},
					}).Style(vsBoxStyle(200, 50))
				},
				func(_ error, _ func()) Element {
					return Text("b-fb").ID("b-fb")
				},
			).OnError(func(err error) { bCaught = err }),
		).Style(vsBoxStyle(200, 100)),
		Width:                200,
		Height:               100,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc3.Close()
	rendersBefore := hc3.Counters().Renders
	hc3.Run(func(any) { triggerB.Set(true) })
	hc3.Frame()
	if hc3.Counters().Renders != rendersBefore {
		t.Fatalf("expected non-Phase1 frame, renders %d->%d", rendersBefore, hc3.Counters().Renders)
	}
	if !errors.Is(bCaught, errDuplicateRef) {
		t.Fatalf("non-full-audit cross-sibling Ref collision err = %v, want errDuplicateRef", bCaught)
	}

	// 3. Gate A immediate per-container re-registration (Neon P0-5):
	// C0 has surviving nested VirtualScroll holding nestedRef; C1 (in ErrorBoundary) declares nestedRef -> caught on C1!
	nestedRef := NewRef()
	c0Tick := NewState(0)
	c1Dup := NewState(false)
	var c1Caught error
	hc4 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = c0Tick.Get(vc)
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Div().Ref(nestedRef).ID("inner")
						},
					}).Style(vsBoxStyle(200, 40))
				},
			}).Style(vsBoxStyle(200, 40)),
			ErrorBoundary(
				func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 40,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if c1Dup.Get(vc) {
								return Div().Ref(nestedRef).ID("c1-dup")
							}
							return Div().ID("c1-ok")
						},
					}).Style(vsBoxStyle(200, 40))
				},
				func(_ error, _ func()) Element {
					return Text("c1-fb").ID("c1-fb")
				},
			).OnError(func(err error) { c1Caught = err }),
		).Style(vsBoxStyle(200, 80)),
		Width:                200,
		Height:               80,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc4.Close()
	hc4.Run(func(any) {
		hc4.App().(*App).Batch(func() {
			c0Tick.Set(1)
			c1Dup.Set(true)
		})
	})
	hc4.Frame()
	if !errors.Is(c1Caught, errDuplicateRef) {
		t.Fatalf("Gate A DFS attribution err = %v, want errDuplicateRef on C1", c1Caught)
	}

	// 4. Stage 2 rollback sweepDeadUndoOwners (Neon P0-3):
	// C0 mutates GlobalKey on reused row from gkOld -> gkNew, then sibling C1 panics in Stage 2.
	// After rollback, neither gkOld nor gkNew may point to a dead node in t.globalKeys!
	gkOld := NewGlobalKey()
	gkNew := NewGlobalKey()
	gkSwap := NewState(false)
	sibFail := NewState(false)
	var sibCaught error
	hc5 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 30,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if gkSwap.Get(vc) {
						return Div().GlobalKey(gkNew).ID("swapped")
					}
					return Div().GlobalKey(gkOld).ID("orig")
				},
			}).Style(vsBoxStyle(200, 30)),
			ErrorBoundary(
				func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if sibFail.Get(vc) {
								return Func(func(_ *Cx) Element {
									panic("stage2-boom")
								})
							}
							return Div().ID("sib-ok")
						},
					}).Style(vsBoxStyle(200, 30))
				},
				func(_ error, _ func()) Element {
					return Text("sib-fb").ID("sib-fb")
				},
			).OnError(func(err error) { sibCaught = err }),
		).Style(vsBoxStyle(200, 60)),
		Width:                200,
		Height:               60,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc5.Close()
	hc5.Run(func(any) {
		hc5.App().(*App).Batch(func() {
			gkSwap.Set(true)
			sibFail.Set(true)
		})
	})
	hc5.Frame()
	if sibCaught == nil {
		t.Fatal("expected sibling Stage 2 panic caught by ErrorBoundary")
	}
	for sgk, id := range hc5.liveTree().globalKeys {
		n := hc5.liveTree().arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			t.Fatalf("dangling dead owner in t.globalKeys[%+v] = %d after Stage 2 rollback", sgk, id)
		}
	}
}

func TestVirtualScrollPhase3bBudgetsDiagnosticsPaintFallbackAndOverlay(t *testing.T) {
	// 1. 257 siblings (#0..#255 clean, #256 dirty) under phase1Ran full audit must NOT starve #256 (Codex P0-1).
	parentTick := NewState(0)
	dirtyLast := NewState(0)
	lastBuilt := 0
	sibChildren := make([]Element, 258)
	sibChildren[0] = Func(func(cx *Cx) Element {
		_ = parentTick.Get(cx)
		return Div().ID("shell-tick-257")
	})
	for i := range 257 {
		idx := i
		sibChildren[i+1] = VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 10,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				if idx == 256 {
					_ = dirtyLast.Get(vc)
					if !IsVerifyReadOnly(vc) {
						lastBuilt++
					}
				}
				return Div()
			},
		}).Style(vsBoxStyle(100, 10))
	}
	hc257 := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Div(sibChildren...).Style(vsBoxStyle(100, 2600)),
		Width:                100,
		Height:               2600,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc257.Close()
	// Initial frame converges 256; frame 2 converges #256 (257th container).
	hc257.Frame()
	if lastBuilt == 0 {
		t.Fatal("257th container did not converge in 2 frames")
	}
	before := lastBuilt
	// Trigger phase1Ran (parentTick) + #256 dirty while #0..#255 stay clean (auditOnlyContainers):
	// #256 must converge in the single frame with 0 starvation.
	hc257.Run(func(any) {
		hc257.App().(*App).Batch(func() {
			parentTick.Set(1)
			dirtyLast.Set(1)
		})
	})
	if lastBuilt != before+1 {
		t.Fatalf("dirty 257th container starved under phase1Ran full audit: built %d->%d", before, lastBuilt)
	}

	// 2. Out-of-tx diagnostic flush: OnError panic must NOT corrupt already-committed window snapshot (Codex P1-2).
	appDiag := NewApp()
	defer appDiag.closeApp()
	diagPanicked := false
	appDiag.OnError(func(err error) {
		if errors.Is(err, errVirtualScrollInvalidAxis) {
			diagPanicked = true
			panic("onerror-boom")
		}
	})
	var caughtDiag any
	var hcDiag *headlessCore
	func() {
		defer func() { caughtDiag = recover() }()
		hcDiag = newHeadlessCore(corebridge.HeadlessConfig{
			App: appDiag,
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisBoth,
				ItemCount:  3,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return Div(Text(strconv.Itoa(index))).ID("d")
				},
			}).Style(vsBoxStyle(200, 90)),
			Width:                200,
			Height:               90,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
	}()
	if hcDiag != nil {
		defer hcDiag.Close()
	}
	if !diagPanicked || caughtDiag != "onerror-boom" {
		t.Fatalf("expected OnError panic outside atomic commit, diagPanicked=%v caught=%v", diagPanicked, caughtDiag)
	}
	// Verify the window snapshot was already committed before OnError panicked.
	if len(appDiag.windows) > 0 {
		vsDiag := findFirstVirtualScrollNode(appDiag.windows[0].pipeline.tree.rootNode())
		if vsDiag == nil || len(vsDiag.virtualCold().mountedRows) != 3 {
			t.Fatalf("expected committed 3 mounted rows despite OnError panic, vsDiag=%v", vsDiag)
		}
	}

	// 3. Multi-container 1M variable-extent independent projectedExtents + rollback release (Codex P1-1).
	const smallN = 1000
	failThird := NewState(false)
	var thirdCaught error
	hcMulti := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:         ScrollAxisVertical,
				ItemCount:    smallN,
				ItemExtentAt: func(_ int) float32 { return 20 },
				BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("m1").Style(vsBoxStyle(100, 40)),
			VirtualScroll(VirtualScrollSpec{
				Axis:         ScrollAxisVertical,
				ItemCount:    smallN,
				ItemExtentAt: func(_ int) float32 { return 30 },
				BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("m2").Style(vsBoxStyle(100, 40)),
			ErrorBoundary(
				func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if failThird.Get(vc) {
								panic("m3-boom")
							}
							return Div()
						},
					}).Style(vsBoxStyle(100, 20))
				},
				func(_ error, _ func()) Element { return Text("m3-fb") },
			).OnError(func(err error) { thirdCaught = err }),
		).Style(vsBoxStyle(100, 120)),
		Width:                100,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcMulti.Close()
	info1, _ := hcMulti.Inspect("m1")
	info2, _ := hcMulti.Inspect("m2")
	if info1.Scroll.ContentHeight != 20000 || info2.Scroll.ContentHeight != 30000 {
		t.Fatalf("independent projectedExtents mismatch: m1=%v m2=%v", info1.Scroll.ContentHeight, info2.Scroll.ContentHeight)
	}
	hcMulti.Run(func(any) { failThird.Set(true) })
	hcMulti.Frame()
	if thirdCaught == nil {
		t.Fatal("expected third sibling panic caught")
	}

	// 4. Clean ErrorBoundary row root hits vBuildReuse without spurious rebuild (Neon P2-2).
	ebRowBuilds := 0
	hcEB := newHeadlessCore(corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  10,
			ItemExtent: 30,
			BuildItem: func(_ *VirtualScrollContext, index int) Element {
				ebRowBuilds++
				return ErrorBoundary(
					func(_ *Cx) Element { return Div(Text(strconv.Itoa(index))) },
					func(_ error, _ func()) Element { return Text("fb") },
				)
			},
		}).Style(vsBoxStyle(200, 90)),
		Width:                200,
		Height:               90,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcEB.Close()
	// First scroll 4px into row 0 (bringing row 3 into the 90px viewport).
	hcEB.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 45, DeltaY: 4})
	hcEB.Frame()
	// Second sub-row scroll (4px -> 8px): window [0..3] unchanged, clean ErrorBoundary row roots stay vBuildReuse.
	ebBefore := ebRowBuilds
	hcEB.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 45, DeltaY: 4})
	hcEB.Frame()
	if ebRowBuilds != ebBefore {
		t.Fatalf("clean ErrorBoundary row root rebuilt on sub-row scroll: %d -> %d", ebBefore, ebRowBuilds)
	}

	// 5. In-row Paint fallback restart (paint_phase.go:1320) applies inherited styles.
	panicPaint := NewState(false)
	var paintCaught error
	hcPaint := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return ErrorBoundary(
							func(_ *Cx) Element {
								return Canvas(func(p *Painter) {
									if panicPaint.Get(p) {
										panic("canvas-paint-boom")
									}
								}).Style(vsBoxStyle(100, 40))
							},
							func(_ error, _ func()) Element {
								return Text("paint-recovered").ID("paint-fb")
							},
						).OnError(func(err error) { paintCaught = err })
					}
					return Div().ID("ok-row")
				},
			}).Style(vsBoxStyle(200, 80)),
		).Style(NewStyle().Width(200).Height(80).TextColor(RGBA(0xff0000, 1)).Build()),
		Width:                200,
		Height:               80,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcPaint.Close()
	hcPaint.Run(func(any) { panicPaint.Set(true) })
	hcPaint.Frame()
	if paintCaught == nil {
		t.Fatal("expected in-row Canvas paint panic caught by ErrorBoundary")
	}
	if _, err := hcPaint.InspectPath("%i0/paint-fb"); err != nil {
		t.Fatalf("expected in-row paint fallback node mounted, err=%v", err)
	}

	// 6. Single Overlay zero-eval fast-path sub-row wheel scroll (0 Renders / 0 Layouts).
	ovBuilds := 0
	ovPos := Point{X: 10, Y: 10}
	hcOv := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			Overlay(OverlaySpec{
				Position: &ovPos,
				Content: func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  100,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							ovBuilds++
							return Div(Text(strconv.Itoa(index)))
						},
					}).ID("ov-vs").Style(vsBoxStyle(160, 90))
				},
			}),
		).Style(vsBoxStyle(200, 120)),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcOv.Close()
	// Prime 5px into row 0 so the window is [0..3], then scroll another 5px strictly sub-row.
	hcOv.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
	hcOv.Frame()
	ovInfoBefore, err := hcOv.Inspect("ov-vs")
	if err != nil {
		t.Fatalf("Inspect(ov-vs) before err: %v", err)
	}
	ovBuildsBefore := ovBuilds
	ovCountersBefore := hcOv.Counters()
	hcOv.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
	hcOv.Frame()
	ovCountersAfter := hcOv.Counters()
	ovInfoAfter, err := hcOv.Inspect("ov-vs")
	if err != nil {
		t.Fatalf("Inspect(ov-vs) after err: %v", err)
	}
	if ovInfoAfter.Scroll.OffsetY <= ovInfoBefore.Scroll.OffsetY {
		t.Fatalf("overlay sub-row wheel did not advance offset: %v -> %v", ovInfoBefore.Scroll.OffsetY, ovInfoAfter.Scroll.OffsetY)
	}
	if ovBuilds != ovBuildsBefore || ovCountersAfter.Renders != ovCountersBefore.Renders || ovCountersAfter.Layouts != ovCountersBefore.Layouts {
		t.Fatalf("overlay sub-row wheel triggered work: builds %d->%d renders %d->%d layouts %d->%d",
			ovBuildsBefore, ovBuilds, ovCountersBefore.Renders, ovCountersAfter.Renders, ovCountersBefore.Layouts, ovCountersAfter.Layouts)
	}

	// 7. resolvePostLayoutLogicalWork ErrorBoundary guard (Neon P1-2).
	ebTree := hcEB.liveTree()
	root := ebTree.rootNode()
	vs := findFirstVirtualScrollNode(root)
	ebNode := vs.children[0]
	if ebNode.kind != kindErrorBoundary {
		t.Fatalf("expected kindErrorBoundary, got %v", ebNode.kind)
	}
	if !resolvePostLayoutLogicalWork(ebTree, ebNode) {
		t.Fatal("resolvePostLayoutLogicalWork must return true on kindErrorBoundary")
	}

	// 8. Nested VirtualScroll descent alongside sibling check-only Computed rebuild:
	// C0 converges with nested VirtualScroll N0 while sibling C1 rebuilds via check-only Computed;
	// N0 must still be expanded in the same frame!
	src := NewState(0)
	derived := NewComputed(func(cx ReadContext) int {
		return src.Get(cx) * 2
	})
	n0Tick := NewState(0)
	n0Built := 0
	c1Built := 0
	hcRetry := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = n0Tick.Get(vc)
							if !IsVerifyReadOnly(vc) {
								n0Built++
							}
							return Div().ID("n0-row")
						},
					}).Style(vsBoxStyle(180, 40))
				},
			}).Style(vsBoxStyle(200, 40)),
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = derived.Get(vc)
					if !IsVerifyReadOnly(vc) {
						c1Built++
					}
					return Div().ID("c1-row")
				},
			}).Style(vsBoxStyle(200, 40)),
		).Style(vsBoxStyle(200, 80)),
		Width:                200,
		Height:               80,
		VerifyIncrementalSet: true,
		VerifyIncremental:    true,
	})
	defer hcRetry.Close()
	n0Before := n0Built
	c1Before := c1Built
	hcRetry.Run(func(any) {
		hcRetry.App().(*App).Batch(func() {
			n0Tick.Set(1)
			src.Set(1)
		})
	})
	if c1Built != c1Before+1 {
		t.Fatalf("C1 did not rebuild after check-only Computed update: %d -> %d", c1Before, c1Built)
	}
	if n0Built != n0Before+1 {
		t.Fatalf("nested N0 was not rebuilt in the same frame: n0Built %d -> %d", n0Before, n0Built)
	}
}
