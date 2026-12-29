package core

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
)

func TestVirtualScrollR8CrossLinePortsS2ToS6(t *testing.T) {
	// S2 + S5: virtualRowSubs 2PC styleFrameTx staging, recycle cleanup, B.4 validation,
	// skipPaint deferral, pre-PONR rollback dirtying, and Oracle rowSubMap equivalence.
	t.Run("S2_S5_VirtualRowSub2PC_SkipPaint_Rollback_Recycle_And_Oracle", func(t *testing.T) {
		moving := NewState(true)
		itemCount := NewState(3)
		rebuildVer := NewState(uint64(1))
		showVS := NewState(true)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !showVS.Get(cx) {
					return Div().ID("s2-vs-unmounted")
				}
				return VirtualScroll(VirtualScrollSpec{
					Axis:        ScrollAxisVertical,
					ItemCount:   itemCount.Get(cx),
					ItemExtent:  24,
					DataVersion: rebuildVer.Get(cx),
					BuildItem: func(vc *VirtualScrollContext, idx int) Element {
						if idx == 0 && moving.Get(vc) {
							vc.Cx().stillMoving()
						}
						return Div(Text("row-" + strconv.Itoa(idx))).ID("s2-row-" + strconv.Itoa(idx))
					},
				}).ID("s2-vs").Style(vsBoxStyle(120, 72))
			}),
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("expected 1 moving virtualRowSub after frame 1, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("frame 1 VerifyIncremental failed: %v", err)
		}

		// Rebuild row 0 while moving (recycles oldSub and clears staged entry for oldSub).
		hc.Run(func(any) { rebuildVer.Set(2) })
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("expected 1 moving virtualRowSub after vBuildRebuild, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("rebuild VerifyIncremental failed: %v", err)
		}

		// Stop moving -> stageVirtualRowAnim(sub, false) clears virtualRowSubs at PONR B.4.
		hc.Run(func(any) { moving.Set(false) })
		if len(tr.anim.virtualRowSubs) != 0 {
			t.Fatalf("expected 0 virtualRowSubs after moving=false, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("settled VerifyIncremental failed: %v", err)
		}

		// skipPaint frame when row 0 resumes moving:
		// deferStyleAnimTxForSkipPaint must drop staged entry, keep anim.virtualRowSubs empty,
		// and mark host dirtyPostLayout + rowSub computedDirty so next presented frame restores clock!
		moving.Set(true)
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if len(tr.anim.virtualRowSubs) != 0 {
			t.Fatalf("skipPaint frame must NOT publish anim.virtualRowSubs, got %d", len(tr.anim.virtualRowSubs))
		}
		vsID, _ := tr.lookupByID("s2-vs")
		vsNode := tr.arena.resolve(vsID)
		if vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatal("skipPaint deferral must mark live VirtualScroll host dirtyPostLayout")
		}
		if len(vsNode.virtualCold().mountedRows) == 0 || vsNode.virtualCold().mountedRows[0].rowSub.state != computedDirty {
			t.Fatal("skipPaint deferral must mark staged live rowSub computedDirty")
		}
		hc.Frame()
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("next presented frame after skipPaint must restore anim.virtualRowSubs=1, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("post-skipPaint VerifyIncremental failed: %v", err)
		}

		// Pre-PONR rollbackStyleAnimTx drops staged virtualRowSubEntries and marks host dirtyPostLayout.
		p := hc.win.pipeline
		p.beginStyleAnimTx()
		liveSub := vsNode.virtualCold().mountedRows[0].rowSub
		staleSub := &nodeSubscriber{tree: tr, nodeID: vsNode.id, kind: subVirtualRow}
		p.stageVirtualRowAnim(liveSub, true)
		p.stageVirtualRowAnim(staleSub, true)
		// Covering clearStagedVirtualRowAnim + direct B.4 stale-sub rejection.
		p.clearStagedVirtualRowAnim(staleSub)
		p.rollbackStyleAnimTx(nil)
		if vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatal("rollbackStyleAnimTx must mark live VirtualScroll host dirtyPostLayout")
		}

		// Direct B.4 commitVirtualRowAnimPool check: stale sub NOT in mountedRows must NOT be added to anim.virtualRowSubs.
		tr.anim.setVirtualRowMoving(staleSub, true)
		commitVirtualRowAnimPool(tr, map[*nodeSubscriber]bool{
			nil:      true,
			staleSub: true,
			liveSub:  true,
		})
		if _, ok := tr.anim.virtualRowSubs[staleSub]; ok {
			t.Fatal("B.4 commitVirtualRowAnimPool must purge stale sub not belonging to mountedRows")
		}
		if _, ok := tr.anim.virtualRowSubs[liveSub]; !ok {
			t.Fatal("B.4 commitVirtualRowAnimPool must commit live mounted rowSub")
		}

		// Edge guards: nil/dead sub and non-VS host in S2 helpers.
		(*framePipeline)(nil).stageVirtualRowAnim(liveSub, true)
		(*framePipeline)(nil).clearStagedVirtualRowAnim(liveSub)
		if isLiveMountedVirtualRowSub(tr, &RenderNode{kind: kindDiv}, liveSub) {
			t.Fatal("non-VS host must fail isLiveMountedVirtualRowSub")
		}
		if isLiveMountedVirtualRowSub(tr, &RenderNode{kind: kindVirtualScroll}, liveSub) {
			t.Fatal("nil virtualCold host must fail isLiveMountedVirtualRowSub")
		}
		markDeferredVirtualRowSubHostsDirty(tr, map[*nodeSubscriber]bool{
			nil: true,
			{nodeID: NodeID(999999), kind: subVirtualRow}: true,
		})

		// Inactive styleTx fallback path in stageVirtualRowAnim.
		p.stageVirtualRowAnim(liveSub, false)
		if _, ok := tr.anim.virtualRowSubs[liveSub]; ok {
			t.Fatal("inactive styleTx stageVirtualRowAnim(false) must clear directly on anim")
		}
		p.stageVirtualRowAnim(liveSub, true)

		// Unmount entire VirtualScroll host while moving -> teardownOnDead clears styleTx + anim.virtualRowSubs.
		hc.Run(func(any) { showVS.Set(false) })
		if len(tr.anim.virtualRowSubs) != 0 {
			t.Fatalf("unmounting VirtualScroll must clear anim.virtualRowSubs, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("unmount VerifyIncremental failed: %v", err)
		}
	})

	// S3: Stage 2 rollback clears old mountedRows[i].rowSub deps, sets computedDirty,
	// clears styleTx.virtualRowSubEntries, and allows subsequent recovery frame to re-stage clock cleanly.
	t.Run("S3_Stage2Rollback_ResetsRowSubComputedDirty_And_RestoresClock", func(t *testing.T) {
		sharedRef := NewRef()
		tripEscape := NewState(false)
		var retryFn func()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 24,
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								vc.Cx().stillMoving()
								return Div().Ref(sharedRef).ID("s3-row0")
							}
							if tripEscape.Get(vc) {
								return Div().Ref(sharedRef).ID("s3-row1-dup")
							}
							return Div().ID("s3-row1-ok")
						},
					}).ID("s3-vs").Style(vsBoxStyle(120, 60))
				},
				func(_ error, retry func()) Element {
					if retryFn == nil {
						retryFn = retry
					}
					return Div().ID("s3-eb-fb")
				},
			),
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		vsID, _ := tr.lookupByID("s3-vs")
		oldSub0 := tr.arena.resolve(vsID).virtualCold().mountedRows[0].rowSub
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("expected 1 moving rowSub before escape, got %d", len(tr.anim.virtualRowSubs))
		}

		// Row 1 duplicates Ref -> rolls back VS Stage 2 container!
		hc.Run(func(any) { tripEscape.Set(true) })
		if oldSub0.state != computedDirty {
			t.Fatalf("S3: rolled-back rowSub must be computedDirty, got %v", oldSub0.state)
		}
		if len(tr.anim.virtualRowSubs) != 0 {
			t.Fatalf("S3: anim.virtualRowSubs must be empty after rollback, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("S3 escape VerifyIncremental failed: %v", err)
		}

		// Retry boundary -> VS remounts and re-stages FrameClock cleanly.
		hc.Run(func(any) {
			hc.app.Batch(func() {
				tripEscape.Set(false)
				retryFn()
			})
		})
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("S3: retry must re-register moving virtualRowSub, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("S3 retry VerifyIncremental failed: %v", err)
		}
	})

	// S4: ADR-137 Q5=A quantized border width at 1.3x scale for 1px border VirtualScroll.
	t.Run("S4_QuantizedBorderWidth_1_3x_1px_Border", func(t *testing.T) {
		const scale float32 = 1.3
		wantBorder, wantPhys := layout.QuantizeBorderWidth(1, scale)
		if wantPhys != 1 {
			t.Fatalf("QuantizeBorderWidth(1, 1.3) phys = %d, want 1", wantPhys)
		}
		// Cover scale <= 0 branch directly.
		rsUnquant := NewStyle().Border(1, ColorBorder).Build()
		if b0 := resolvedQuantizedBorderWidths(&rsUnquant.spec.core, LayoutDirectionLeftToRight, 0); b0 != [4]float32{1, 1, 1, 1} {
			t.Fatalf("scale=0 resolvedQuantizedBorderWidths = %v, want [1 1 1 1]", b0)
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  5,
				ItemExtent: 20,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					return Div().ID("s4-row-" + strconv.Itoa(idx))
				},
			}).ID("s4-vs").Style(
				NewStyle().Width(100).Height(60).Border(1, ColorBorder).Build(),
			),
			Width:                140,
			Height:               100,
			Scale:                scale,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		vsID, _ := tr.lookupByID("s4-vs")
		vsNode := tr.arena.resolve(vsID)
		placed := vsNode.virtualCold().placed
		wantVPW := vsNode.bounds.Width - 2*wantBorder
		wantVPH := vsNode.bounds.Height - 2*wantBorder
		if math.Abs(float64(placed.viewport.Width-wantVPW)) > 1e-5 ||
			math.Abs(float64(placed.viewport.Height-wantVPH)) > 1e-5 {
			t.Fatalf("S4 1.3x viewport = %+v, want (%v, %v) using quantized border %v",
				placed.viewport, wantVPW, wantVPH, wantBorder)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("S4 1.3x VerifyIncremental failed: %v", err)
		}
	})

	// S6: PinnedRow x VirtualScroll seam in both main tree and overlay domain:
	// (a) PinnedRow inside VirtualScroll row bound to nested horizontal ScrollView;
	// (b) PinnedRow inside horizontal VirtualScroll bound to the horizontal VirtualScroll itself.
	t.Run("S6_PinnedRow_Inside_VirtualScroll_MainAndOverlay", func(t *testing.T) {
		hRef := NewRef()
		hCtrl := NewScrollController()
		showOv := NewState(true)
		ovHRef := NewRef()
		ovHCtrl := NewScrollController()

		makePinnedRowInVS := func(prefix string, srcRef *Ref, ctrl *ScrollController) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  3,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					if idx != 0 {
						return Div().ID(prefix + "-plain-" + strconv.Itoa(idx))
					}
					return ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: ctrl,
						Child: PinnedRow(
							PinnedRowSpec{ScrollSource: srcRef, StartCount: 1, PinSurface: ColorSurface},
							Div().ID(prefix+"-pin-start").Style(NewStyle().Width(50).Height(36).Background(ColorSurface).Build()),
							Div().ID(prefix+"-pin-mid").Style(NewStyle().Width(240).Height(36).Build()),
							Div().ID(prefix+"-pin-end").Focusable(true).Style(NewStyle().Width(60).Height(36).Build()),
						).ID(prefix + "-pr"),
					}).Ref(srcRef).ID(prefix + "-hsv").Style(NewStyle().Width(140).Height(40).Build())
				},
			}).ID(prefix + "-vs").Style(vsBoxStyle(140, 120))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				makePinnedRowInVS("main", hRef, hCtrl),
				Func(func(cx *Cx) Element {
					if !showOv.Get(cx) {
						return nil
					}
					return Overlay(OverlaySpec{
						Position: &Point{X: 160, Y: 4},
						Content: func(*Cx) Element {
							return makePinnedRowInVS("ov", ovHRef, ovHCtrl)
						},
					})
				}),
			),
			Width:                340,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		for _, prefix := range []string{"main", "ov"} {
			prID, err := tr.lookupByID(prefix + "-pr")
			if err != nil {
				t.Fatalf("lookup %s-pr: %v", prefix, err)
			}
			hsvID, err := tr.lookupByID(prefix + "-hsv")
			if err != nil {
				t.Fatalf("lookup %s-hsv: %v", prefix, err)
			}
			if gotSrc := tr.arena.resolve(prID).pinnedRowCold().sourceID; gotSrc != hsvID {
				t.Fatalf("S6 %s PinnedRow sourceID = %d, want %d", prefix, gotSrc, hsvID)
			}
		}

		// ScrollIntoView target inside PinnedRow inside VirtualScroll row exercises sticky reveal + Oracle.
		endID, _ := tr.lookupByID("main-pin-end")
		hc.Run(func(any) {
			hCtrl.ScrollToNode(hc.liveTree().baseCx(), endID, ScrollOptions{})
		})
		if hCtrl.Offset().X <= 0 {
			t.Fatalf("S6 expected horizontal ScrollToNode inside VirtualScroll row to scroll X > 0, got %v", hCtrl.Offset().X)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("S6 ScrollToNode VerifyIncremental failed: %v", err)
		}
		// Direct ScrollIntoView on end target inside overlay PinnedRow exercises executeIntoViewCommand sticky reveal.
		ovEndID, _ := tr.lookupByID("ov-pin-end")
		hc.Run(func(any) {
			hc.win.scroll.commands = append(hc.win.scroll.commands, scrollCommand{
				kind:         scrollCmdIntoView,
				targetNodeID: ovEndID,
			})
		})
		hc.Frame()
		if ovHCtrl.Offset().X <= 0 {
			t.Fatalf("S6 expected overlay IntoView on PinnedRow inside VS row to scroll X > 0, got %v", ovHCtrl.Offset().X)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("S6 overlay IntoView VerifyIncremental failed: %v", err)
		}
	})
}

func TestVirtualScrollR8P1_1StrictAncestorDeferralAndStagedController(t *testing.T) {
	// (a) OuterVS (dirty) -> MidSV -> InnerSV (innerCtrl):
	// Queuing [innerCtrl.ScrollTo(120), outerCtrl.ScrollTo(60)] must defer BOTH via strict-ancestor
	// fixed-point closure, while standalone outerCtrl.ScrollTo on a dirty single-layer VS is NOT deferred.
	t.Run("StrictAncestor_ControllerCmd_FixedPointClosure_And_NoSelfDefer", func(t *testing.T) {
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		outerVer := NewState(uint64(1))
		innerOffsetOnOuterBuild := float32(-1)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:        ScrollAxisVertical,
					Controller:  outerCtrl,
					ItemCount:   10,
					ItemExtent:  60,
					DataVersion: outerVer.Get(cx),
					BuildItem: func(vc *VirtualScrollContext, idx int) Element {
						if idx == 0 {
							if !vc.Cx().tree.arena.isVerifyArena {
								innerOffsetOnOuterBuild = innerCtrl.Offset().Y
							}
							return ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: innerCtrl,
								Child:      Div().Style(vsBoxStyle(100, 300)),
							}).ID("p11-inner-sv").Style(vsBoxStyle(100, 60))
						}
						return Div().ID("p11-outer-row-" + strconv.Itoa(idx))
					},
				}).ID("p11-outer-vs").Style(vsBoxStyle(120, 120))
			}),
			Width:                160,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Dirty OuterVS AND issue innerCtrl.ScrollTo(120) followed by outerCtrl.ScrollTo(30):
		// innerCtrl MUST be deferred until after OuterVS Step B rebuilds row 0 (so innerOffsetOnOuterBuild == 0),
		// and outerCtrl MUST also join the deferred closure to preserve FIFO order!
		innerOffsetOnOuterBuild = -1
		hc.Run(func(any) {
			cx := hc.liveTree().baseCx()
			hc.app.Batch(func() {
				outerVer.Set(2)
				innerCtrl.ScrollTo(cx, Point{Y: 120}, ScrollOptions{})
				outerCtrl.ScrollTo(cx, Point{Y: 30}, ScrollOptions{})
			})
		})
		if innerOffsetOnOuterBuild != 0 {
			t.Fatalf("innerCtrl.ScrollTo must defer behind dirty ancestor OuterVS, saw offset=%v during OuterVS build", innerOffsetOnOuterBuild)
		}
		if innerCtrl.Offset().Y != 120 || outerCtrl.Offset().Y != 30 {
			t.Fatalf("expected final offsets inner=120 outer=30, got inner=%v outer=%v", innerCtrl.Offset().Y, outerCtrl.Offset().Y)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("strict-ancestor closure VerifyIncremental failed: %v", err)
		}

		// Standalone dirty single-layer OuterVS command must NOT self-defer (runs in Round 0 single-layer projection).
		p := hc.win.pipeline
		tr := hc.liveTree()
		outerID, _ := tr.lookupByID("p11-outer-vs")
		outerNode := tr.arena.resolve(outerID)
		tr.markDirty(outerNode, dirtyPostLayout)
		if p.scrollCmdHasDirtyVirtualAncestor(scrollCommand{kind: scrollCmdTo, ctrl: outerCtrl}, outerNode) {
			t.Fatal("dirty single-layer VirtualScroll must NOT self-defer its own ScrollTo command")
		}
		// Flash command never defers and is not skipped by ancestor skipped VS.
		innerID, _ := tr.lookupByID("p11-inner-sv")
		innerNode := tr.arena.resolve(innerID)
		if p.shouldDeferScrollCmd(scrollCommand{kind: scrollCmdFlash, ctrl: innerCtrl}, innerNode, []NodeID{innerID}) {
			t.Fatal("scrollCmdFlash must never defer")
		}
		skipped := map[NodeID]struct{}{outerID: {}}
		if p.isScrollCmdSkipped(scrollCommand{kind: scrollCmdFlash, ctrl: innerCtrl}, innerNode, skipped) {
			t.Fatal("scrollCmdFlash must not be skipped by skipped ancestor VS")
		}
		if !p.isScrollCmdSkipped(scrollCommand{kind: scrollCmdTo, ctrl: innerCtrl}, innerNode, skipped) {
			t.Fatal("non-flash controller cmd must be skipped when strict ancestor VS is in skipped set")
		}
	})

	// (b) OuterSV (outerCtrl) -> MidSV (midCtrl) -> InnerVS (dirty):
	// midCtrl.ScrollToNode(targetInInnerVS) must walk stop=nil past MidSV to include OuterSV in deferred closure,
	// AND must work with a staged controller whose ctrl.boundNode is still stale before PONR.
	t.Run("ScrollToNode_StopNil_IncludesOuterScrollable_And_StagedController", func(t *testing.T) {
		outerCtrl := NewScrollController()
		midCtrl := NewScrollController()
		leafCtrl := NewScrollController()
		useFreshOuterCtrl := NewState(false)
		freshOuterCtrl := NewScrollController()
		innerVer := NewState(uint64(1))
		targetRef := NewRef()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				activeOuter := outerCtrl
				if useFreshOuterCtrl.Get(cx) {
					activeOuter = freshOuterCtrl
				}
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: activeOuter,
					Child: Column(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: leafCtrl,
							Child:      Div().Style(vsBoxStyle(100, 120)),
						}).ID("p11b-leaf-sv").Style(vsBoxStyle(120, 60)),
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: midCtrl,
							Child: VirtualScroll(VirtualScrollSpec{
								Axis:        ScrollAxisVertical,
								ItemCount:   6,
								ItemExtent:  30,
								Overscan:    2,
								DataVersion: innerVer.Get(cx),
								BuildItem: func(_ *VirtualScrollContext, idx int) Element {
									el := Div().ID("p11b-row-" + strconv.Itoa(idx))
									if idx == 3 {
										el = el.Ref(targetRef)
									}
									return el
								},
							}).ID("p11b-inner-vs").Style(vsBoxStyle(100, 90)),
						}).ID("p11b-mid-sv").Style(vsBoxStyle(100, 60)),
					),
				}).ID("p11b-outer-sv").Style(vsBoxStyle(120, 80))
			}),
			Width:                160,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		row3ID, err := tr.lookupByID("p11b-row-3")
		if err != nil {
			t.Fatalf("lookup p11b-row-3: %v", err)
		}

		// Same frame: swap outer ScrollView to freshOuterCtrl (staged only, boundNode == 0 pre-PONR!),
		// dirty inner VS, and enqueue [midCtrl.ScrollToNode(row3ID), freshOuterCtrl.ScrollTo(40), leafCtrl.ScrollTo(20)].
		// Stop=nil closure must include live outerSV ID via domNode.parentPtr even though freshOuterCtrl.boundNode == 0,
		// and clean sibling leafSV must transitively join via its deferred ancestor outerSV!
		hc.Run(func(any) {
			cx := hc.liveTree().baseCx()
			hc.app.Batch(func() {
				useFreshOuterCtrl.Set(true)
				innerVer.Set(2)
				midCtrl.ScrollToNode(cx, row3ID, ScrollOptions{})
				freshOuterCtrl.ScrollTo(cx, Point{Y: 40}, ScrollOptions{})
				leafCtrl.ScrollTo(cx, Point{Y: 20}, ScrollOptions{})
			})
		})
		if freshOuterCtrl.Offset().Y != 40 || leafCtrl.Offset().Y != 20 {
			t.Fatalf("expected staged freshOuterCtrl=40 leafCtrl=20, got outer=%v leaf=%v", freshOuterCtrl.Offset().Y, leafCtrl.Offset().Y)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("staged controller + stop=nil VerifyIncremental failed: %v", err)
		}

		// Direct check: collectDeferredScrollCtrlNodes includes outerSV, midSV, and clean sibling leafSV via ancestor intersection.
		outerSVID, _ := tr.lookupByID("p11b-outer-sv")
		midSVID, _ := tr.lookupByID("p11b-mid-sv")
		leafSVID, _ := tr.lookupByID("p11b-leaf-sv")
		innerVSID, _ := tr.lookupByID("p11b-inner-vs")
		tr.markDirty(tr.arena.resolve(innerVSID), dirtyPostLayout)
		st := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdToNode, ctrl: midCtrl, targetNodeID: row3ID},
					{kind: scrollCmdTo, ctrl: freshOuterCtrl, offset: Point{Y: 10}},
					{kind: scrollCmdTo, ctrl: leafCtrl, offset: Point{Y: 15}},
				},
				consumed: []bool{false, false, false},
			},
		}
		var buf [4]NodeID
		deferred := hc.win.pipeline.collectDeferredScrollCtrlNodes(st, nil, 0, buf[:0])
		hasOuter, hasMid, hasLeaf := false, false, false
		for _, id := range deferred {
			if id == outerSVID {
				hasOuter = true
			}
			if id == midSVID {
				hasMid = true
			}
			if id == leafSVID {
				hasLeaf = true
			}
		}
		if !hasOuter || !hasMid || !hasLeaf {
			t.Fatalf("stop=nil closure must include midSV(%d), outerSV(%d), and sibling leafSV(%d), got %v", midSVID, outerSVID, leafSVID, deferred)
		}
	})
}

func TestVirtualScrollR8P1_2Phase3bSeedCheckpointSnapshot(t *testing.T) {
	// (a) Main-tree clean VirtualScroll auditContainerReadOnlyAndCommit conflict in row 1:
	// Row 0 already holds Ref r0 + GK gk0 + OverflowState + TextFieldState + ScrollController;
	// Row 1 has inner EB_row1 whose child conflicts on r0 AND whose fallback ALSO attempts to claim r0 ->
	// P1-2 seedSnap (captured after replayTo(lastGoodMark)) catches the fallback duplicate and cascades to EB_outer,
	// matching Cold Oracle!
	t.Run("MainDomain_AuditReadOnly_PrefixSnap_CatchesFallbackConflict_And_MatchesOracle", func(t *testing.T) {
		r0 := NewRef()
		gk0 := NewGlobalKey()
		ovf0 := NewOverflowState()
		txt0 := NewTextFieldState("row0")
		ctrl0 := NewScrollController()
		rRow2 := NewRef()
		tripMainSteal := NewState(false)
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					// Static sibling steals r0 on Frame 2 -> forces full handle audit of clean VS below!
					steal := tripMainSteal.Get(cx)
					var lead Element
					if steal {
						lead = Div().ID("p12-main-steal").Ref(r0)
					} else {
						lead = Div().ID("p12-main-idle")
					}
					return Column(
						lead,
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  3,
							ItemExtent: 20,
							BuildItem: func(_ *VirtualScrollContext, idx int) Element {
								switch idx {
								case 0:
									return Column(
										Div().ID("p12-r0-gk").GlobalKey(gk0),
										OverflowRow(OverflowRowSpec{State: ovf0}).Style(vsBoxStyle(40, 10)),
										EditableText(EditableTextSpec{State: txt0}).Style(vsBoxStyle(40, 10)),
										ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl0, Child: Div()}).Style(vsBoxStyle(40, 10)),
									)
								case 1:
									return ErrorBoundary(
										func(*Cx) Element {
											// Row 1 holds r0; on Frame 2 static sibling claims r0 first so row 1 fails read-only audit!
											return Div().ID("p12-r1-dup").Ref(r0)
										},
										func(_ error, _ func()) Element {
											// Fallback tries to reuse row 0's GlobalKey gk0 (present ONLY in committed VS row 0 prefix!).
											// Without P1-2 seedSnap, seedMainOnly would skip VS row 0 and silently miss gk0 conflict!
											return Div().ID("p12-r1-fb-conflict").GlobalKey(gk0)
										},
									).ID("p12-r1-eb")
								default:
									return Div().ID("p12-r2-ok").Ref(rRow2)
								}
							},
						}).ID("p12-vs").Style(vsBoxStyle(120, 60)),
					)
				},
				func(_ error, _ func()) Element { return Div().ID("p12-outer-fb") },
			).ID("p12-outer-eb").OnError(func(err error) { outerErr = err }),
			Width:                160,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { tripMainSteal.Set(true) })
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("P1-2: row1 fallback reusing row0 GlobalKey must be caught via seedSnap and cascade to outer EB, got %v", outerErr)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("P1-2 audit prefix VerifyIncremental failed: %v", err)
		}
	})

	// (b) Main-tree Phase B container escape (C0 committed -> C1 panics -> EB_C1 fallback conflicts with C0's Ref/GK/Overflow/Text/Scroll)
	// AND Phase A escape (C0 committed -> C1 ItemExtentAt panics -> EB_C1 fallback conflicts with C0).
	t.Run("MainDomain_PhaseB_And_PhaseA_Escape_SeedSnap_ProtectsCommittedSiblingVS", func(t *testing.T) {
		for _, mode := range []string{"phaseB", "phaseA"} {
			t.Run(mode, func(t *testing.T) {
				rC0 := NewRef()
				ovfC0 := NewOverflowState()
				txtC0 := NewTextFieldState("c0")
				ctrlC0 := NewScrollController()
				rDupC1 := NewRef()
				trip := NewState(false)
				var outerErr error

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: ErrorBoundary(
						func(*Cx) Element {
							return Column(
								VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 24,
									BuildItem: func(_ *VirtualScrollContext, _ int) Element {
										return Column(
											Div().ID("p12b-c0-ref-"+mode).Ref(rC0),
											OverflowRow(OverflowRowSpec{State: ovfC0}).Style(vsBoxStyle(40, 10)),
											EditableText(EditableTextSpec{State: txtC0}).Style(vsBoxStyle(40, 10)),
											ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlC0, Child: Div()}).Style(vsBoxStyle(40, 10)),
										)
									},
								}).ID("p12b-c0-"+mode).Style(vsBoxStyle(120, 30)),
								ErrorBoundary(
									func(cx *Cx) Element {
										tNow := trip.Get(cx)
										spec := VirtualScrollSpec{
											Axis:      ScrollAxisVertical,
											ItemCount: 2,
										}
										if mode == "phaseA" {
											spec.ItemExtentAt = func(int) float32 {
												if tNow {
													panic("p12b-phaseA-boom")
												}
												return 20
											}
											spec.BuildItem = func(_ *VirtualScrollContext, idx int) Element {
												return Div().ID("p12b-c1a-" + strconv.Itoa(idx))
											}
										} else {
											spec.ItemExtent = 20
											spec.BuildItem = func(_ *VirtualScrollContext, idx int) Element {
												if idx == 0 {
													return Div().Ref(rDupC1).ID("p12b-c1b-0")
												}
												if tNow {
													return Div().Ref(rDupC1).ID("p12b-c1b-1-dup")
												}
												return Div().ID("p12b-c1b-1-ok")
											}
										}
										return VirtualScroll(spec).ID("p12b-c1-" + mode).Style(vsBoxStyle(120, 40))
									},
									func(_ error, _ func()) Element {
										// Fallback attempts to reuse rC0 owned by committed sibling VirtualScroll C0!
										return Div().ID("p12b-c1-fb-" + mode).Ref(rC0)
									},
								).ID("p12b-c1-eb-"+mode),
							)
						},
						func(_ error, _ func()) Element { return Div().ID("p12b-outer-fb-" + mode) },
					).OnError(func(err error) { outerErr = err }),
					Width:                160,
					Height:               120,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				hc.Run(func(any) { trip.Set(true) })
				if !errors.Is(outerErr, errDuplicateRef) {
					t.Fatalf("mode=%s: C1 fallback reusing C0 Ref must cascade errDuplicateRef via seedSnap, got %v", mode, outerErr)
				}
				if err := hc.win.pipeline.lastVerifyErr; err != nil {
					t.Fatalf("mode=%s VerifyIncremental failed: %v", mode, err)
				}
			})
		}
	})

	// (c) Direct unit coverage of domainHandleUndoLog.mark()/replayTo() (0 allocs),
	// phase3bSeedSnap inner-recovery live-binding merge for subsequent outer cascade, and nil/edge guards.
	t.Run("UndoMark_ReplayTo_And_InnerLiveBindingMergeIntoSeedSnap", func(t *testing.T) {
		var nilUndo *domainHandleUndoLog
		if nilUndo.mark() != (domainHandleUndoMark{}) {
			t.Fatal("nil undo mark must be zero")
		}
		nilUndo.replayTo(nil, domainHandleUndoMark{})
		if (*phase3bSeedSnap)(nil).asDomainMaps().frameGKs != nil {
			t.Fatal("nil phase3bSeedSnap.asDomainMaps must be zero")
		}

		// Verify mark() + replayTo() rolls back [mark..len] while preserving [0..mark-1].
		gkA, gkB := NewGlobalKey(), NewGlobalKey()
		rA, rB := NewRef(), NewRef()
		ovfA, ovfB := NewOverflowState(), NewOverflowState()
		txtA, txtB := NewTextFieldState("a"), NewTextFieldState("b")
		ctrlA, ctrlB := NewScrollController(), NewScrollController()
		app := NewApp()
		tree := newTreeStore(app)
		dm := domainHandleMaps{
			frameGKs:        make(map[GlobalKey]NodeID),
			frameRefs:       make(map[*Ref]NodeID),
			frameOverflow:   make(map[*OverflowState]NodeID),
			frameText:       make(map[*TextFieldState]NodeID),
			frameScroll:     make(map[*ScrollController]NodeID),
			ovPendingRefs:   make(map[*Ref]NodeID),
			ovPendingScroll: make(map[*ScrollController]NodeID),
		}
		var u domainHandleUndoLog
		u.begin(dm)
		u.recordGlobalKeyBeforeWrite(tree, scopedGlobalKey{key: gkA})
		tree.globalKeys[scopedGlobalKey{key: gkA}] = 1
		u.undoSetFrameGK(gkA, 1)
		u.undoSetRef(rA, 1)
		u.undoSetOverflow(ovfA, 1)
		u.undoSetText(txtA, 1)
		u.undoSetScrollCtrl(ctrlA, 1)

		// Zero-allocation check on mark().
		allocs := testing.AllocsPerRun(100, func() {
			_ = u.mark()
		})
		if allocs != 0 {
			t.Fatalf("domainHandleUndoLog.mark() allocated %.1f allocs/op, want 0", allocs)
		}
		m := u.mark()

		// Speculative writes after checkpoint.
		u.recordGlobalKeyBeforeWrite(tree, scopedGlobalKey{key: gkB})
		tree.globalKeys[scopedGlobalKey{key: gkB}] = 2
		u.undoSetFrameGK(gkB, 2)
		u.undoSetRef(rB, 2)
		u.undoSetOverflow(ovfB, 2)
		u.undoSetText(txtB, 2)
		u.undoSetScrollCtrl(ctrlB, 2)

		u.replayTo(tree, m)
		if dm.frameGKs[gkA] != 1 || dm.frameRefs[rA] != 1 || dm.frameOverflow[ovfA] != 1 || dm.frameText[txtA] != 1 || dm.frameScroll[ctrlA] != 1 {
			t.Fatal("replayTo(m) must preserve prefix writes before checkpoint")
		}
		if _, ok := dm.frameGKs[gkB]; ok {
			t.Fatal("replayTo(m) must undo speculative gkB write")
		}
		if _, ok := dm.frameRefs[rB]; ok {
			t.Fatal("replayTo(m) must undo speculative rB write")
		}
		if _, ok := dm.frameScroll[ctrlB]; ok {
			t.Fatal("replayTo(m) must undo speculative ctrlB write")
		}
		if _, ok := tree.globalKeys[scopedGlobalKey{key: gkB}]; ok {
			t.Fatal("replayTo(m) must undo speculative tree.globalKeys write")
		}
		// Negative mark clamp branch.
		u.replayTo(tree, domainHandleUndoMark{gks: -1, frameGKs: -1, refs: -1, ovPendingRefs: -1, overflows: -1, texts: -1, scrollCtrls: -1, ovPendingScroll: -1})
		if len(dm.frameGKs) != 0 || len(dm.frameRefs) != 0 {
			t.Fatal("replayTo(negative) must clamp to 0 and revert all entries")
		}

		// Inner recovery merges surviving fallback bindings + tombstones into shared phase3bSeedSnap
		// so a subsequent outer recovery sees the inner surviving fallback Ref/GK and rejects conflict!
		rInnerFb := NewRef()
		gkInnerFb := NewGlobalKey()
		gkInnerOld := NewGlobalKey()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element { return Div().GlobalKey(gkInnerOld).ID("p12c-inner-body") },
					func(_ error, _ func()) Element { return Div().Ref(rInnerFb).GlobalKey(gkInnerFb).ID("p12c-inner-fb") },
				).ID("p12c-inner-eb"),
				ErrorBoundary(
					func(*Cx) Element { return Div().ID("p12c-sib-body") },
					func(_ error, _ func()) Element { return Div().Ref(rInnerFb).ID("p12c-sib-fb-dup") },
				).ID("p12c-sib-eb"),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		innerEBID, _ := tr.lookupByID("p12c-inner-eb")
		sibEBID, _ := tr.lookupByID("p12c-sib-eb")
		p := hc.win.pipeline
		tx := &presentRestartState{tombstoneGKs: map[GlobalKey]struct{}{gkA: {}}}
		seedSnap := &phase3bSeedSnap{
			frameGKs:  map[GlobalKey]NodeID{gkInnerOld: tr.arena.resolve(innerEBID).children[0].id, gkB: NodeID(999999)},
			frameRefs: map[*Ref]NodeID{rA: NodeID(999999)}, // dead ID pruned during sync
		}
		p.frameRecoveryRounds = 0
		if err := p.recoverBoundaryTxWithSeed(tr.arena.resolve(innerEBID), errors.New("inner-boom"), hc.app.Theme(), tr.effectiveLayoutDir(), seedMainOnly, nil, tx, nil, seedSnap); err != nil {
			t.Fatalf("inner recoverBoundaryTxWithSeed failed: %v", err)
		}
		if _, ok := seedSnap.frameRefs[rInnerFb]; !ok {
			t.Fatal("inner recovery must merge surviving fallback Ref into phase3bSeedSnap")
		}
		if _, ok := seedSnap.frameGKs[gkInnerFb]; !ok {
			t.Fatal("inner recovery must merge surviving fallback GlobalKey into phase3bSeedSnap")
		}
		if seedSnap.frameGKs[gkA] != 0 {
			t.Fatalf("seedSnap must preserve tombstone gkA=0, got %d", seedSnap.frameGKs[gkA])
		}
		// Subsequent recovery on sibling boundary using the same seedSnap must see rInnerFb and fail with errDuplicateRef!
		sibErr := p.recoverBoundaryTxWithSeed(tr.arena.resolve(sibEBID), errors.New("sib-boom"), hc.app.Theme(), tr.effectiveLayoutDir(), seedMainOnly, nil, tx, nil, seedSnap)
		if !errors.Is(sibErr, errDuplicateRef) {
			t.Fatalf("subsequent recovery sharing seedSnap must reject duplicate rInnerFb, got %v", sibErr)
		}

		// Also verify syncPhase3bSeedSnapAfterRecovery deletes dead GK/Ref entries and handles nil dst maps.
		deadSnap := &phase3bSeedSnap{
			frameGKs:  map[GlobalKey]NodeID{gkB: NodeID(999999)},
			frameRefs: map[*Ref]NodeID{rA: NodeID(999999)},
		}
		liveID := tr.arena.resolve(innerEBID).children[0].id
		syncSt := &phase1State{
			activeNodes: map[NodeID]struct{}{liveID: {}},
			seenGlobalKeys: map[GlobalKey]NodeID{
				gkB:       NodeID(999999),
				gkInnerFb: liveID,
			},
			seenRefs: map[*Ref]NodeID{
				rA:       NodeID(999999),
				rInnerFb: liveID,
			},
		}
		syncPhase3bSeedSnapAfterRecovery(tr, syncSt, deadSnap)
		if _, ok := deadSnap.frameGKs[gkB]; ok {
			t.Fatal("syncPhase3bSeedSnapAfterRecovery must delete dead GK entry")
		}
		if _, ok := deadSnap.frameRefs[rA]; ok {
			t.Fatal("syncPhase3bSeedSnapAfterRecovery must delete dead Ref entry")
		}
		if deadSnap.frameGKs[gkInnerFb] != liveID || deadSnap.frameRefs[rInnerFb] != liveID {
			t.Fatal("syncPhase3bSeedSnapAfterRecovery must merge live entries")
		}
		// Nil frameGKs / frameRefs live-entry init branches.
		emptySnap := &phase3bSeedSnap{}
		syncPhase3bSeedSnapAfterRecovery(tr, &phase1State{
			activeNodes:    map[NodeID]struct{}{liveID: {}},
			seenGlobalKeys: map[GlobalKey]NodeID{gkInnerFb: liveID},
			seenRefs:       map[*Ref]NodeID{rInnerFb: liveID},
		}, emptySnap)
		if emptySnap.frameGKs[gkInnerFb] != liveID || emptySnap.frameRefs[rInnerFb] != liveID {
			t.Fatalf("syncPhase3bSeedSnapAfterRecovery must init nil maps for live GK/Ref, got gk=%d ref=%d", emptySnap.frameGKs[gkInnerFb], emptySnap.frameRefs[rInnerFb])
		}
		emptyTombSnap := &phase3bSeedSnap{}
		syncPhase3bSeedSnapAfterRecovery(tr, &phase1State{
			seenGlobalKeys: map[GlobalKey]NodeID{gkA: 0},
		}, emptyTombSnap)
		if v, ok := emptyTombSnap.frameGKs[gkA]; !ok || v != 0 {
			t.Fatalf("syncPhase3bSeedSnapAfterRecovery must init frameGKs for tombstone, got ok=%v v=%d", ok, v)
		}
	})
}
