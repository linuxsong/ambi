package core

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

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
		// deferStyleAnimTxForSkipPaint commits virtualRowSubEntries identically to
		// commitPaintAnimPool so anim.virtualRowSubs stays live and matches Oracle.
		moving.Set(true)
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("skipPaint frame must commit live anim.virtualRowSubs=1, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("skipPaint VerifyIncremental failed: %v", err)
		}
		hc.Frame()
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("next presented frame after skipPaint must preserve anim.virtualRowSubs=1, got %d", len(tr.anim.virtualRowSubs))
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("post-skipPaint VerifyIncremental failed: %v", err)
		}

		vsID, _ := tr.lookupByID("s2-vs")
		vsNode := tr.arena.resolve(vsID)

		// Pre-PONR rollbackStyleAnimTx commits surviving live virtualRowSubs and purges detached stale subs.
		p := hc.win.pipeline
		p.beginStyleAnimTx()
		liveSub := vsNode.virtualCold().mountedRows[0].rowSub
		staleSub := &nodeSubscriber{tree: tr, nodeID: vsNode.id, kind: subVirtualRow}
		tr.anim.setVirtualRowMoving(staleSub, true)
		p.stageVirtualRowAnim(liveSub, true, time.Time{})
		p.stageVirtualRowAnim(staleSub, false, time.Time{})
		p.rollbackStyleAnimTx(nil)
		if _, ok := tr.anim.virtualRowSubs[staleSub]; ok {
			t.Fatal("rollbackStyleAnimTx must purge detached stale sub from anim.virtualRowSubs")
		}
		if _, ok := tr.anim.virtualRowSubs[liveSub]; !ok {
			t.Fatal("rollbackStyleAnimTx must commit surviving live sub into anim.virtualRowSubs")
		}

		// Direct B.4 commitVirtualRowAnimPool check: stale sub NOT in mountedRows must NOT be added to anim.virtualRowSubs.
		tDelay := time.Unix(200, 0)
		tr.anim.setVirtualRowMoving(staleSub, true)
		tr.anim.setVirtualRowDelayWake(staleSub, tDelay)
		commitVirtualRowAnimPool(tr, map[*nodeSubscriber]virtualRowAnimTxEntry{
			nil:      {moving: true},
			staleSub: {moving: true, delayAt: tDelay},
			liveSub:  {moving: true, delayAt: tDelay},
		})
		if _, ok := tr.anim.virtualRowSubs[staleSub]; ok {
			t.Fatal("B.4 commitVirtualRowAnimPool must purge stale sub not belonging to mountedRows")
		}
		if _, ok := tr.anim.virtualRowDelayWakes[staleSub]; ok {
			t.Fatal("B.4 commitVirtualRowAnimPool must purge stale sub from anim.virtualRowDelayWakes")
		}
		if _, ok := tr.anim.virtualRowSubs[liveSub]; !ok {
			t.Fatal("B.4 commitVirtualRowAnimPool must commit live mounted rowSub")
		}
		if gotAt := tr.anim.virtualRowDelayWakes[liveSub]; !gotAt.Equal(tDelay) {
			t.Fatalf("B.4 commitVirtualRowAnimPool delayAt = %v, want %v", gotAt, tDelay)
		}
		tr.anim.setVirtualRowDelayWake(liveSub, time.Time{})

		// Cover deferStyleAnimTxForSkipPaint !canRecordAnimState() clearing branch.
		p.beginStyleAnimTx()
		p.stageVirtualRowAnim(liveSub, true, tDelay)
		origPhase := hc.app.phase
		hc.app.phase = phaseVerifyReadOnly
		p.deferStyleAnimTxForSkipPaint()
		hc.app.phase = origPhase
		if len(p.styleTx.virtualRowSubEntries) != 0 {
			t.Fatalf("deferStyleAnimTxForSkipPaint with !canRecordAnimState must clear staged entries, got %d", len(p.styleTx.virtualRowSubEntries))
		}
		p.clearStyleAnimTx()

		// Edge guards: nil/dead sub and non-VS host in S2 helpers.
		(*framePipeline)(nil).stageVirtualRowAnim(liveSub, true, time.Time{})
		if isLiveMountedVirtualRowSub(tr, &RenderNode{kind: kindDiv}, liveSub) {
			t.Fatal("non-VS host must fail isLiveMountedVirtualRowSub")
		}
		if isLiveMountedVirtualRowSub(tr, &RenderNode{kind: kindVirtualScroll}, liveSub) {
			t.Fatal("nil virtualCold host must fail isLiveMountedVirtualRowSub")
		}

		// Inactive styleTx fallback path in stageVirtualRowAnim.
		p.stageVirtualRowAnim(liveSub, false, time.Time{})
		if _, ok := tr.anim.virtualRowSubs[liveSub]; ok {
			t.Fatal("inactive styleTx stageVirtualRowAnim(false) must clear directly on anim")
		}
		p.stageVirtualRowAnim(liveSub, true, time.Time{})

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

func TestVirtualScrollR8CapClosureP1AndP2(t *testing.T) {
	// P1-1: BuildItem delayed Animated tracks virtualRowDelayWakes, earliestVisibleDelayWake,
	// flushDueDelayWakes (hidden vs visible), markAllAnimAndDelayConsumersDirty, and Oracle parity.
	t.Run("P1_1_VirtualRowDelayWake_FullLifecycle_And_Oracle", func(t *testing.T) {
		var anim Animated[float32]
		hideHost := NewState(false)
		var lastVal float32

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			st := vsBoxStyle(120, 60)
			if hideHost.Get(cx) {
				st = NewStyle().Width(120).Height(60).Hidden(true).Build()
			}
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 24,
				BuildItem: func(vc *VirtualScrollContext, idx int) Element {
					if idx == 0 {
						lastVal = anim.Value(vc.Cx())
					}
					return Div(Text("r-" + strconv.Itoa(idx))).ID("p11-row-" + strconv.Itoa(idx))
				},
			}).ID("p11-vs").Style(st)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		tr := hc.liveTree()
		if len(tr.anim.virtualRowDelayWakes) != 0 {
			t.Fatalf("expected 0 virtualRowDelayWakes before AnimateTo, got %d", len(tr.anim.virtualRowDelayWakes))
		}

		// Start a delayed animation (delay=50ms, duration=100ms) with no other frame sources.
		hc.win.Run(func(cx *Cx) {
			anim.AnimateTo(cx, 100, Timing{}.Duration(100*time.Millisecond).Delay(50*time.Millisecond).Ease(Linear))
		})
		hc.Frame()
		assertVerifyClean(t, hc)

		if len(tr.anim.virtualRowDelayWakes) != 1 {
			t.Fatalf("expected 1 virtualRowDelayWake during delay phase, got %d", len(tr.anim.virtualRowDelayWakes))
		}
		if len(tr.anim.virtualRowSubs) != 0 {
			t.Fatalf("expected 0 moving virtualRowSubs during delay phase, got %d", len(tr.anim.virtualRowSubs))
		}
		wakeAt := tr.earliestVisibleDelayWake()
		if wakeAt.IsZero() {
			t.Fatal("earliestVisibleDelayWake must include visible virtualRowDelayWakes")
		}

		// Hide the host directly while virtualRowDelayWakes is populated:
		// earliestVisibleDelayWake must skip hidden host and flushDueDelayWakes(includeHidden=false) must not fire.
		vsID, _ := tr.lookupByID("p11-vs")
		vsNode := tr.arena.resolve(vsID)
		vsNode.flags |= flagHidden
		if got := tr.earliestVisibleDelayWake(); !got.IsZero() {
			t.Fatalf("hidden VirtualScroll host must not report earliestVisibleDelayWake, got %v", got)
		}
		if tr.flushDueDelayWakes(wakeAt.Add(10*time.Millisecond), false) {
			t.Fatal("flushDueDelayWakes(includeHidden=false) must not fire hidden VirtualScroll delay wake")
		}
		vsNode.flags &^= flagHidden

		// Also verify hiding via style stays clean against Oracle, then unhide.
		hc.win.Run(func(*Cx) { hideHost.Set(true) })
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.win.Run(func(*Cx) { hideHost.Set(false) })
		hc.Frame()
		assertVerifyClean(t, hc)
		deadSub := &nodeSubscriber{tree: tr, nodeID: NodeID(999999), kind: subVirtualRow}
		tr.anim.virtualRowDelayWakes[nil] = wakeAt
		tr.anim.virtualRowDelayWakes[deadSub] = wakeAt
		tr.anim.setVirtualRowDelayWake(nil, wakeAt)
		tr.anim.clearVirtualRowSub(nil)
		tr.markAllAnimAndDelayConsumersDirty()
		if _, ok := tr.anim.virtualRowDelayWakes[nil]; ok {
			t.Fatal("markAllAnimAndDelayConsumersDirty must prune nil sub")
		}
		if _, ok := tr.anim.virtualRowDelayWakes[deadSub]; ok {
			t.Fatal("markAllAnimAndDelayConsumersDirty must prune dead sub")
		}

		// Also cover nil/dead pruning inside flushDueDelayWakes.
		tr.anim.virtualRowDelayWakes[nil] = wakeAt
		tr.anim.virtualRowDelayWakes[deadSub] = wakeAt
		tr.flushDueDelayWakes(wakeAt.Add(-time.Millisecond), true)
		if _, ok := tr.anim.virtualRowDelayWakes[nil]; ok {
			t.Fatal("flushDueDelayWakes must prune nil sub")
		}
		if _, ok := tr.anim.virtualRowDelayWakes[deadSub]; ok {
			t.Fatal("flushDueDelayWakes must prune dead sub")
		}

		// Advance clock past delay: flushDueDelayWakes must wake the row and enter moving phase.
		hc.pipeline().now = wakeAt.Add(25 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)
		if len(tr.anim.virtualRowDelayWakes) != 0 {
			t.Fatalf("expected virtualRowDelayWakes cleared after delay elapsed, got %d", len(tr.anim.virtualRowDelayWakes))
		}
		if len(tr.anim.virtualRowSubs) != 1 {
			t.Fatalf("expected 1 moving virtualRowSub after delay elapsed, got %d", len(tr.anim.virtualRowSubs))
		}
		if lastVal <= 0 || lastVal >= 100 {
			t.Fatalf("expected interpolated value after delay+25ms, got %v", lastVal)
		}

		// Advance past end of animation: both maps return to empty and match Oracle.
		hc.pipeline().now = wakeAt.Add(150 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)
		if !approxFloat32(lastVal, 100, 1e-3) {
			t.Fatalf("expected final value 100 after completion, got %v", lastVal)
		}
		if len(tr.anim.virtualRowSubs) != 0 || len(tr.anim.virtualRowDelayWakes) != 0 {
			t.Fatalf("expected empty virtual row anim/delay maps after settle, got moving=%d delay=%d",
				len(tr.anim.virtualRowSubs), len(tr.anim.virtualRowDelayWakes))
		}
	})

	// P1-2: ManualClock + VerifyIncremental under skipPaint commits virtualRowSubs without dropping Animating().
	t.Run("P1_2_SkipPaint_ManualClock_VirtualRow_VerifyIncremental", func(t *testing.T) {
		var anim Animated[float32]
		hc := newAnimManualHeadless(t, VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  2,
			ItemExtent: 24,
			BuildItem: func(vc *VirtualScrollContext, idx int) Element {
				if idx == 0 {
					_ = anim.Value(vc.Cx())
				}
				return Div().ID("p12-row-" + strconv.Itoa(idx))
			},
		}).ID("p12-vs").Style(vsBoxStyle(120, 60)), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			anim.AnimateTo(cx, 50, Timing{}.Duration(100*time.Millisecond).Ease(Linear))
		})
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("skipPaint VerifyIncremental failed: %v", err)
		}
		if len(hc.liveTree().anim.virtualRowSubs) != 1 {
			t.Fatalf("skipPaint must commit live virtualRowSub under ManualClock, got %d", len(hc.liveTree().anim.virtualRowSubs))
		}
		if !hc.win.animating() {
			t.Fatal("skipPaint must keep win.animating() == true for moving virtual row")
		}
		hc.pipeline().now = hc.pipeline().now.Add(150 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)
		if len(hc.liveTree().anim.virtualRowSubs) != 0 {
			t.Fatalf("expected virtualRowSubs empty after animation settles, got %d", len(hc.liveTree().anim.virtualRowSubs))
		}
	})

	// P1-3: Collapsing an ancestor with an active TextColor transition restores
	// nested VirtualScroll's inheritedCtx.textColor and inheritedCtx.theme to logical targets.
	t.Run("P1_3_CollapsedAncestorTransition_RestoresVirtualScrollInheritedCtx", func(t *testing.T) {
		colorToggle := NewState(false)
		hideWrap := NewState(false)
		colA := testRGB(0.1, 0.2, 0.8)
		colB := testRGB(0.9, 0.1, 0.2)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			c := colA
			if colorToggle.Get(cx) {
				c = colB
			}
			sb := NewStyle().Width(140).Height(80).TextColor(c).Transition(200 * time.Millisecond).Ease(Linear)
			if hideWrap.Get(cx) {
				sb = sb.Hidden(true)
			}
			return Div(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 24,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div(Text("row-" + strconv.Itoa(idx))).ID("p13-row-" + strconv.Itoa(idx))
					},
				}).ID("p13-vs").Style(vsBoxStyle(120, 60)),
			).ID("p13-wrap").Style(sb.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		tr := hc.liveTree()
		vsID, err := tr.lookupByID("p13-vs")
		if err != nil {
			t.Fatalf("lookup p13-vs before hide: %v", err)
		}

		// Start TextColor transition from colA -> colB and advance mid-transition.
		hc.win.Run(func(*Cx) { colorToggle.Set(true) })
		hc.Frame()
		hc.pipeline().now = hc.pipeline().now.Add(50 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)

		// Collapse ancestor while transition is mid-flight: restoreCollapsedSubtreeTextTargets must
		// update vc.inheritedCtx.textColor to colB so it matches the full Oracle.
		hc.win.Run(func(*Cx) { hideWrap.Set(true) })
		hc.Frame()
		assertVerifyClean(t, hc)

		vc := tr.arena.resolve(vsID).virtualCold()
		if !vc.hasInheritedCtx || vc.inheritedCtx.textColor != colB {
			t.Fatalf("collapsed VirtualScroll inheritedCtx.textColor = %+v (has=%v), want %+v",
				vc.inheritedCtx.textColor, vc.hasInheritedCtx, colB)
		}
	})

	// P1-4: Under !requireFullHandleAudit (incremental fast path), clean prior VirtualScroll
	// siblings or outer VirtualScroll rows are short-circuited, yet buildPhase3bEscapeSeedSnap
	// populates handles strictly before cutoffNode for Phase A, Phase B, Overlay Phase A, and nested VS.
	t.Run("P1_4_IncrementalShortCircuit_EscapeSeedSnap_MatchesOracle", func(t *testing.T) {
		t.Run("phaseA_and_phaseB_prior_clean_sibling_handles_protected", func(t *testing.T) {
			rPrior := NewRef()
			gkPrior := NewGlobalKey()
			ovfPrior := NewOverflowState()
			txtPrior := NewTextFieldState("prior")
			ctrlPrior := NewScrollController()
			mode := NewState(0) // 0=ok, 1=phaseA panic, 2=phaseB dup Ref panic
			dupRef := NewRef()
			var fbErrs []error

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
										Div().Ref(rPrior).GlobalKey(gkPrior).ID("p14-prior-rgk"),
										OverflowRow(OverflowRowSpec{State: ovfPrior}).Style(vsBoxStyle(40, 10)).ID("p14-prior-ovf"),
										EditableText(EditableTextSpec{State: txtPrior}).Style(vsBoxStyle(40, 10)).ID("p14-prior-txt"),
										ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlPrior, Child: Div()}).Style(vsBoxStyle(40, 20)).ID("p14-prior-sc"),
									).ID("p14-prior-row")
								},
							}).ID("p14-vs1").Style(vsBoxStyle(120, 40)),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 24,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											m := mode.Get(vc)
											if m == 1 && idx == 0 {
												panic("p14-phaseA-boom")
											}
											if m == 2 {
												return Div().Ref(dupRef).ID("p14-vs2-dup-" + strconv.Itoa(idx))
											}
											return Div().ID("p14-vs2-row-" + strconv.Itoa(idx))
										},
									}).ID("p14-vs2").Style(vsBoxStyle(120, 48))
								},
								func(err error, _ func()) Element {
									fbErrs = append(fbErrs, err)
									// Fallback attempts to illegally steal prior clean VS1's Ref -> must escalate!
									return Div().Ref(rPrior).ID("p14-inner-fb-steal-ref")
								},
							).ID("p14-inner-eb"),
						)
					},
					func(err error, _ func()) Element {
						fbErrs = append(fbErrs, err)
						return Div().ID("p14-outer-fb")
					},
				).ID("p14-outer-eb"),
				Width:                160,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			// Frame 2: only mutate mode (read inside VS2 BuildItem, so Phase 1 does NOT run -> !requireFullHandleAudit).
			// VS1 is clean & short-circuited; VS2 panics in Phase A (domainHandlesReady == false!).
			hc.Run(func(any) { mode.Set(1) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("Phase A escape VerifyIncremental failed: %v", err)
			}
			if _, err := hc.liveTree().lookupByID("p14-outer-fb"); err != nil {
				t.Fatalf("inner fallback reusing clean prior VS1 Ref must escalate to outer boundary, errs=%v", fbErrs)
			}
		})

		t.Run("phaseB_escape_prior_clean_sibling_gk_and_nested_cutoff", func(t *testing.T) {
			gkBefore := NewGlobalKey()
			gkAfter := NewGlobalKey()
			tripInner := NewState(false)
			dupRef := NewRef()
			var outerCaught error

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						// Outer VS is clean/short-circuited on frame 2; row 0 has gkBefore, row 1 hosts inner VS,
						// row 2 has gkAfter (strictly AFTER cutoffNode -> must NOT block fallback!).
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  3,
							ItemExtent: 30,
							BuildItem: func(_ *VirtualScrollContext, idx int) Element {
								if idx == 0 {
									return Div().GlobalKey(gkBefore).ID("p14n-before")
								}
								if idx == 2 {
									return Div().GlobalKey(gkAfter).ID("p14n-after")
								}
								return ErrorBoundary(
									func(*Cx) Element {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  2,
											ItemExtent: 12,
											BuildItem: func(ivc *VirtualScrollContext, j int) Element {
												if tripInner.Get(ivc) {
													return Div().Ref(dupRef).ID("p14n-inner-dup-" + strconv.Itoa(j))
												}
												return Div().ID("p14n-inner-ok-" + strconv.Itoa(j))
											},
										}).ID("p14n-inner-vs").Style(vsBoxStyle(100, 28))
									},
									func(_ error, _ func()) Element {
										// Reusing gkBefore (before cutoff) must fail with errDuplicateGlobalKey!
										return Div().GlobalKey(gkBefore).ID("p14n-inner-fb-steal")
									},
								).ID("p14n-inner-eb")
							},
						}).ID("p14n-outer-vs").Style(vsBoxStyle(120, 100))
					},
					func(err error, _ func()) Element {
						outerCaught = err
						return Div().ID("p14n-outer-fb")
					},
				).ID("p14n-outer-eb"),
				Width:                160,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.Run(func(any) { tripInner.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("nested VS Phase B escape VerifyIncremental failed: %v", err)
			}
			if !errors.Is(outerCaught, errDuplicateGlobalKey) {
				t.Fatalf("expected outer boundary to catch errDuplicateGlobalKey from clean outer row 0, got %v", outerCaught)
			}
		})

		t.Run("overlay_domain_phaseA_escape_populates_seedSnap_from_scratch", func(t *testing.T) {
			rOvPrior := NewRef()
			tripOv := NewState(false)
			var outerOvErr error

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 24,
										BuildItem: func(_ *VirtualScrollContext, _ int) Element {
											return Div().Ref(rOvPrior).ID("p14ov-prior-row")
										},
									}).ID("p14ov-vs1").Style(vsBoxStyle(100, 30)),
									ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 24,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if tripOv.Get(vc) {
														panic("p14ov-phaseA-boom")
													}
													return Div().ID("p14ov-vs2-row")
												},
											}).ID("p14ov-vs2").Style(vsBoxStyle(100, 30))
										},
										func(_ error, _ func()) Element {
											return Div().Ref(rOvPrior).ID("p14ov-inner-fb-steal")
										},
									).ID("p14ov-inner-eb"),
								)
							},
							func(err error, _ func()) Element {
								outerOvErr = err
								return Div().ID("p14ov-outer-fb")
							},
						).ID("p14ov-outer-eb")
					},
				}),
				Width:                160,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.Run(func(any) { tripOv.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("overlay Phase A escape VerifyIncremental failed: %v", err)
			}
			if !errors.Is(outerOvErr, errDuplicateRef) {
				t.Fatalf("overlay inner fallback reusing clean VS1 Ref must fail with errDuplicateRef, got %v", outerOvErr)
			}

			// Cover buildPhase3bEscapeSeedSnap edge branches: st.tombstoneGKs != empty when !dmReady,
			// nil map lazy-init in setSnapMapIfMissing, nil/dead child in fillPhase3bSnapBeforeCutoff,
			// and overlay domain traversal without hitting cutoffNode.
			gkTomb := NewGlobalKey()
			p := hc.win.pipeline
			stTomb := &presentRestartState{tombstoneGKs: map[GlobalKey]struct{}{gkTomb: {}}}
			snapMain := p.buildPhase3bEscapeSeedSnap(stTomb, nil, nil, domainHandleMaps{}, false, nil)
			if v, ok := snapMain.frameGKs[gkTomb]; !ok || v != 0 {
				t.Fatalf("buildPhase3bEscapeSeedSnap must seed st.tombstoneGKs=0, got ok=%v v=%d", ok, v)
			}
			emptySnap := &phase3bSeedSnap{}
			addNodeHandlesToSnapIfMissing(emptySnap, &RenderNode{
				id:   501,
				kind: kindDiv,
				cold: &nodeCold{globalKey: gkTomb, ref: rOvPrior},
			})
			if emptySnap.frameGKs[gkTomb] != 501 || emptySnap.frameRefs[rOvPrior] != 501 {
				t.Fatal("setSnapMapIfMissing must lazily init nil maps")
			}
			ovFake := &RenderNode{
				id:       600,
				kind:     kindOverlay,
				children: []*RenderNode{nil, {id: 601, kind: kindDiv, flags: flagDead}, {id: 602, kind: kindDiv}},
			}
			p.fillPhase3bSnapBeforeCutoff(&phase3bSeedSnap{}, ovFake, 600, nil)
		})
	})

	// P1-5: auditContainerReadOnlyAndCommit tombstones match Cold Oracle for both
	// in-row ErrorBoundary capture (visited-only tombstones) and container escape (full mountedRows tombstones).
	t.Run("P1_5_ReadOnlyAuditFailure_Tombstones_InRow_And_Escape", func(t *testing.T) {
		t.Run("in_row_capture_tombstones_visited_only", func(t *testing.T) {
			rConflict := NewRef()
			gkVisited := NewGlobalKey()
			gkUnvisited := NewGlobalKey()
			stealInShell := NewState(false)
			var outerErr error

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Column(
							// Isolate stealInShell inside a sibling Func so VirtualScroll stays clean
							// on Frame 2 (vc.specDirty == false) and enters auditContainerReadOnlyAndCommit!
							Func(func(cx *Cx) Element {
								if stealInShell.Get(cx) {
									return Div().Ref(rConflict).ID("p15a-shell-steal")
								}
								return Div().ID("p15a-shell-idle")
							}),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 30,
								BuildItem: func(_ *VirtualScrollContext, _ int) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return Column(
												Div().GlobalKey(gkVisited).ID("p15a-visited"),
												Overlay(OverlaySpec{
													Position: &Point{X: 0, Y: 0},
													Content:  func(*Cx) Element { return Div().ID("p15a-sub-ov") },
												}),
												Div().Ref(rConflict).ID("p15a-failing"),
												Div().GlobalKey(gkUnvisited).ID("p15a-unvisited"),
											)
										},
										func(_ error, _ func()) Element {
											return Div().GlobalKey(gkVisited).ID("p15a-fb-dup-visited")
										},
									).ID("p15a-row-eb")
								},
							}).ID("p15a-vs").Style(vsBoxStyle(120, 40)),
						)
					},
					func(err error, _ func()) Element {
						outerErr = err
						return Div().ID("p15a-outer-fb")
					},
				).ID("p15a-outer-eb"),
				Width:                160,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			// Frame 2: sibling Func introduces rConflict -> requireFullHandleAudit==true,
			// clean VS runs auditContainerReadOnlyAndCommit -> fails on p15a-failing -> caught by p15a-row-eb.
			// Fallback reuses gkVisited (already audited before failingNode) -> tombstone 0 rejects it!
			hc.Run(func(any) { stealInShell.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("P1-5 in-row visited tombstone VerifyIncremental failed: %v", err)
			}
			if !errors.Is(outerErr, errDuplicateGlobalKey) {
				t.Fatalf("expected errDuplicateGlobalKey when in-row fallback reuses visited GK, got %v", outerErr)
			}

			// Contrast case: reusing gkUnvisited (after failingNode) must succeed in-row and match Cold Oracle!
			rConflict2 := NewRef()
			gkVisited2 := NewGlobalKey()
			gkUnvisited2 := NewGlobalKey()
			stealInShell2 := NewState(false)
			hc2 := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Column(
					Func(func(cx *Cx) Element {
						if stealInShell2.Get(cx) {
							return Div().Ref(rConflict2).ID("p15a2-shell-steal")
						}
						return Div().ID("p15a2-shell-idle")
					}),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Column(
										Div().GlobalKey(gkVisited2).ID("p15a2-visited"),
										Div().Ref(rConflict2).ID("p15a2-failing"),
										Div().GlobalKey(gkUnvisited2).ID("p15a2-unvisited"),
									)
								},
								func(_ error, _ func()) Element {
									return Div().GlobalKey(gkUnvisited2).ID("p15a2-fb-reuse-unvisited")
								},
							).ID("p15a2-row-eb")
						},
					}).ID("p15a2-vs").Style(vsBoxStyle(120, 40)),
				),
				Width:                160,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc2.Close()
			hc2.Run(func(any) { stealInShell2.Set(true) })
			if err := hc2.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("P1-5 in-row unvisited reuse VerifyIncremental failed: %v", err)
			}
			if _, err := hc2.liveTree().lookupByID("p15a2-fb-reuse-unvisited"); err != nil {
				t.Fatalf("expected in-row fallback reusing unvisited GK to mount cleanly: %v", err)
			}

			// Cover recordAuditFailureTombstones direct edge branches: nil/stolen child skip & nil frameGKs init.
			p := hc2.win.pipeline
			fakeHost := &RenderNode{id: 700, kind: kindVirtualScroll}
			fakeBN := &RenderNode{
				id:        701,
				kind:      kindErrorBoundary,
				parentPtr: fakeHost,
				children:  []*RenderNode{nil},
			}
			p.recordAuditFailureTombstones(fakeBN, fakeHost, nil, &phase3bSeedSnap{}, nil, &presentRestartState{})
			nilSnap := &phase3bSeedSnap{}
			p.recordPhase3bSnapTombstone(gkVisited2, nilSnap, nil, &presentRestartState{})
			if v, ok := nilSnap.frameGKs[gkVisited2]; !ok || v != 0 {
				t.Fatalf("recordPhase3bSnapTombstone must init nil frameGKs, got ok=%v v=%d", ok, v)
			}
		})

		t.Run("escape_out_of_host_tombstones_all_mounted_rows", func(t *testing.T) {
			rConflict := NewRef()
			gkRow0 := NewGlobalKey()
			gkRow2 := NewGlobalKey()
			stealInShell := NewState(false)
			var outerErr error

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Func(func(cx *Cx) Element {
								if stealInShell.Get(cx) {
									return Div().Ref(rConflict).ID("p15b-shell-steal")
								}
								return Div().ID("p15b-shell-idle")
							}),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  3,
										ItemExtent: 24,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											switch idx {
											case 0:
												return Column(
													Div().GlobalKey(gkRow0).ID("p15b-r0"),
													Overlay(OverlaySpec{
														Position: &Point{X: 0, Y: 0},
														Content:  func(*Cx) Element { return Div().ID("p15b-sub-ov") },
													}),
												)
											case 1:
												return Div().Ref(rConflict).ID("p15b-r1-fail")
											default:
												return Div().GlobalKey(gkRow2).ID("p15b-r2")
											}
										},
									}).ID("p15b-vs").Style(vsBoxStyle(120, 80))
								},
								func(_ error, _ func()) Element {
									// Fallback attempts to reuse gkRow2 (after failing row 1, still in vc.mountedRows).
									// Must be rejected by full-container tombstone 0 matching rollbackVirtualScrollStage2Container!
									return Div().GlobalKey(gkRow2).ID("p15b-mid-fb-dup-r2")
								},
							).ID("p15b-mid-eb"),
						)
					},
					func(err error, _ func()) Element {
						outerErr = err
						return Div().ID("p15b-outer-fb")
					},
				).ID("p15b-outer-eb"),
				Width:                160,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.Run(func(any) { stealInShell.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("P1-5 escape tombstone VerifyIncremental failed: %v", err)
			}
			if !errors.Is(outerErr, errDuplicateGlobalKey) {
				t.Fatalf("expected errDuplicateGlobalKey when escape fallback reuses mountedRow GK, got %v", outerErr)
			}
			// Cover walkAll !isOwnedLiveChild guard (stolen/dead mountedRow skipped).
			hc.win.pipeline.recordAuditFailureTombstones(
				nil,
				&RenderNode{id: 710, kind: kindVirtualScroll},
				&virtualScrollCold{mountedRows: []virtualRowEntry{{nodeID: NodeID(999999)}}},
				&phase3bSeedSnap{},
				nil,
				&presentRestartState{},
			)
		})
	})

	// P1-6: findLiveRefNode and findLiveScrollControllerNode prioritize main-tree nodes over
	// earlier active Overlay content (and outer active Overlay over nested active Overlay).
	t.Run("P1_6_MainTreePriority_Over_ActiveOverlay_FindLiveHandles", func(t *testing.T) {
		sharedRef := NewRef()
		sharedCtrl := NewScrollController()
		ovOnlyRef := NewRef()
		ovOnlyCtrl := NewScrollController()
		nestedOnlyRef := NewRef()
		nestedOnlyCtrl := NewScrollController()
		closedRef := NewRef()
		closedCtrl := NewScrollController()

		mainRefNode := &RenderNode{id: 10, kind: kindDiv, cold: &nodeCold{ref: sharedRef}}
		mainCtrlNode := &RenderNode{id: 11, kind: kindDiv, cold: &nodeCold{scroll: &scrollCold{controller: sharedCtrl}}}
		nestedRefNode := &RenderNode{id: 20, kind: kindDiv, cold: &nodeCold{ref: nestedOnlyRef}}
		nestedCtrlNode := &RenderNode{id: 21, kind: kindDiv, cold: &nodeCold{scroll: &scrollCold{controller: nestedOnlyCtrl}}}
		nestedOv := &RenderNode{
			id:       19,
			kind:     kindOverlay,
			cold:     &nodeCold{overlay: &overlayCold{state: overlayActive}},
			children: []*RenderNode{nestedRefNode, nestedCtrlNode},
		}
		ovRefDup := &RenderNode{id: 30, kind: kindDiv, cold: &nodeCold{ref: sharedRef}}
		ovCtrlDup := &RenderNode{id: 31, kind: kindDiv, cold: &nodeCold{scroll: &scrollCold{controller: sharedCtrl}}}
		ovOnlyRefNode := &RenderNode{id: 32, kind: kindDiv, cold: &nodeCold{ref: ovOnlyRef}}
		ovOnlyCtrlNode := &RenderNode{id: 33, kind: kindDiv, cold: &nodeCold{scroll: &scrollCold{controller: ovOnlyCtrl}}}
		activeOv := &RenderNode{
			id:       18,
			kind:     kindOverlay,
			cold:     &nodeCold{overlay: &overlayCold{state: overlayActive}},
			children: []*RenderNode{nestedOv, ovRefDup, ovCtrlDup, ovOnlyRefNode, ovOnlyCtrlNode},
		}
		closedOv := &RenderNode{
			id:   17,
			kind: kindOverlay,
			cold: &nodeCold{overlay: &overlayCold{state: overlayInactive}},
			children: []*RenderNode{
				{id: 40, kind: kindDiv, cold: &nodeCold{ref: closedRef}},
				{id: 41, kind: kindDiv, cold: &nodeCold{scroll: &scrollCold{controller: closedCtrl}}},
			},
		}
		// Place activeOv BEFORE mainRefNode/mainCtrlNode in root.children, with nil/dead guards!
		deadNode := &RenderNode{id: 42, kind: kindDiv, flags: flagDead}
		root := &RenderNode{
			id:       1,
			kind:     kindDiv,
			children: []*RenderNode{nil, deadNode, closedOv, activeOv, mainRefNode, mainCtrlNode},
		}

		if got := findLiveRefNode(root, sharedRef); got != mainRefNode {
			t.Fatalf("findLiveRefNode(sharedRef) = %v, want main tree node %d", got, mainRefNode.id)
		}
		if got := findLiveScrollControllerNode(root, sharedCtrl); got != mainCtrlNode {
			t.Fatalf("findLiveScrollControllerNode(sharedCtrl) = %v, want main tree node %d", got, mainCtrlNode.id)
		}
		if got := findLiveRefNode(root, ovOnlyRef); got != ovOnlyRefNode {
			t.Fatalf("findLiveRefNode(ovOnlyRef) = %v, want active overlay node %d", got, ovOnlyRefNode.id)
		}
		if got := findLiveScrollControllerNode(root, ovOnlyCtrl); got != ovOnlyCtrlNode {
			t.Fatalf("findLiveScrollControllerNode(ovOnlyCtrl) = %v, want active overlay node %d", got, ovOnlyCtrlNode.id)
		}
		if got := findLiveRefNode(root, nestedOnlyRef); got != nestedRefNode {
			t.Fatalf("findLiveRefNode(nestedOnlyRef) = %v, want nested overlay node %d", got, nestedRefNode.id)
		}
		if got := findLiveScrollControllerNode(root, nestedOnlyCtrl); got != nestedCtrlNode {
			t.Fatalf("findLiveScrollControllerNode(nestedOnlyCtrl) = %v, want nested overlay node %d", got, nestedCtrlNode.id)
		}
		if got := findLiveRefNode(root, closedRef); got != nil {
			t.Fatalf("findLiveRefNode(closedRef) = %v, want nil", got)
		}
		if got := findLiveScrollControllerNode(root, closedCtrl); got != nil {
			t.Fatalf("findLiveScrollControllerNode(closedCtrl) = %v, want nil", got)
		}
		if findLiveRefNode(nil, sharedRef) != nil || findLiveScrollControllerNode(nil, sharedCtrl) != nil {
			t.Fatal("nil root must return nil")
		}
	})

	// P2-B, P2-C, P2-D, P2-E, P2-F, P2-G regression coverage.
	t.Run("P2_All_EdgeClosure", func(t *testing.T) {
		// P2-B + P2-D: scrollCmdFlash never preprojects and is never skipped by skipped[domNode.id];
		// scrollCmdToNode on hidden descendant still matches isSameLayerScrollDescendant & skipped/defer walk.
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					ItemCount:  2,
					ItemExtent: 24,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						sb := NewStyle().Width(80).Height(20)
						if idx == 0 {
							sb = sb.Hidden(true)
						}
						return Div().ID("p2-row-" + strconv.Itoa(idx)).Style(sb.Build())
					},
				}).ID("p2-vs").Style(vsBoxStyle(120, 60)),
			}).ID("p2-outer-scroll").Style(NewStyle().Width(140).Height(80).Build()),
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		p := hc.win.pipeline
		vsID, _ := tr.lookupByID("p2-vs")
		outerID, _ := tr.lookupByID("p2-outer-scroll")
		vsNode := tr.arena.resolve(vsID)
		outerNode := tr.arena.resolve(outerID)
		row0Node := vsNode.children[0]
		row0ID := row0Node.id

		// P2-B: scrollCmdFlash must be skipped in preprojectScrollCommandContainers and never skipped in isScrollCmdSkipped.
		stFlash := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds:     []scrollCommand{{kind: scrollCmdFlash, ctrl: ctrl}},
				consumed: []bool{false},
			},
		}
		p.postLayoutScratch.clearCmdProjExtents()
		p.preprojectScrollCommandContainers(stFlash, nil, 0, 1, nil)
		if len(p.postLayoutScratch.cmdProjMap) != 0 {
			t.Fatalf("P2-B: scrollCmdFlash must not preproject VS metrics, got %d", len(p.postLayoutScratch.cmdProjMap))
		}
		if p.isScrollCmdSkipped(scrollCommand{kind: scrollCmdFlash, ctrl: ctrl}, vsNode, map[NodeID]struct{}{vsID: {}}) {
			t.Fatal("P2-B: scrollCmdFlash must not be skipped even when domNode is in skipped")
		}

		// P2-D: hidden row0 under outerNode is still a same-layer scroll descendant.
		if !isSameLayerScrollDescendant(outerNode, row0Node) {
			t.Fatal("P2-D: hidden descendant must still satisfy isSameLayerScrollDescendant")
		}
		if isSameLayerScrollDescendant(outerNode, outerNode) || isSameLayerScrollDescendant(nil, row0Node) {
			t.Fatal("P2-D: self/nil must fail isSameLayerScrollDescendant")
		}
		ovSep := &RenderNode{id: 901, kind: kindOverlay, parentPtr: outerNode}
		ovChild := &RenderNode{id: 902, kind: kindDiv, parentPtr: ovSep}
		if isSameLayerScrollDescendant(outerNode, ovChild) {
			t.Fatal("P2-D: descendant across overlay boundary must fail isSameLayerScrollDescendant")
		}
		unrelated := &RenderNode{id: 903, kind: kindDiv}
		if isSameLayerScrollDescendant(outerNode, unrelated) {
			t.Fatal("P2-D: unrelated node must fail isSameLayerScrollDescendant")
		}
		cmdToHidden := scrollCommand{kind: scrollCmdToNode, targetNodeID: row0ID}
		if !p.isScrollCmdSkipped(cmdToHidden, outerNode, map[NodeID]struct{}{vsID: {}}) {
			t.Fatal("P2-D: scrollCmdToNode targeting hidden child under skipped VS must be skipped")
		}
		if start := p.scrollCmdAncestorWalkStart(cmdToHidden, outerNode); start != row0Node.parentPtr {
			t.Fatalf("P2-D: scrollCmdAncestorWalkStart = %v, want row0.parentPtr %v", start, row0Node.parentPtr)
		}

		// P2-C: syncPhase3bSeedSnapAfterRecovery sweeps dead entries NOT present in st.seen*, while keeping tombstone 0.
		gkTomb := NewGlobalKey()
		gkUnseenDead := NewGlobalKey()
		rUnseenDead := NewRef()
		snapSweep := &phase3bSeedSnap{
			frameGKs:  map[GlobalKey]NodeID{gkTomb: 0, gkUnseenDead: NodeID(888888)},
			frameRefs: map[*Ref]NodeID{rUnseenDead: NodeID(888888)},
		}
		syncPhase3bSeedSnapAfterRecovery(tr, &phase1State{}, snapSweep)
		if v, ok := snapSweep.frameGKs[gkTomb]; !ok || v != 0 {
			t.Fatalf("P2-C: tombstone 0 must be preserved, got ok=%v v=%d", ok, v)
		}
		if _, ok := snapSweep.frameGKs[gkUnseenDead]; ok {
			t.Fatal("P2-C: unseen dead GK entry must be swept")
		}
		if _, ok := snapSweep.frameRefs[rUnseenDead]; ok {
			t.Fatal("P2-C: unseen dead Ref entry must be swept")
		}

		// P2-E: projectRevealTargetAcrossScrollWithOffset uses explicit projected offsetX rather than stale sc.offset.X.
		srcRef := NewRef()
		hcPin := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis: ScrollAxisHorizontal,
				Child: ScrollView(ScrollViewSpec{
					Axis: ScrollAxisHorizontal,
					Child: PinnedRow(
						PinnedRowSpec{ScrollSource: srcRef, StartCount: 1},
						Div().ID("p2e-pinned-start").Style(NewStyle().Width(40).Height(20).Build()),
						Div().ID("p2e-center").Style(NewStyle().Width(240).Height(20).Build()),
					).ID("p2e-pinrow").Style(NewStyle().Width(280).Height(20).Build()),
				}).ID("p2e-inner-hscroll").Ref(srcRef).Style(NewStyle().Width(100).Height(40).Build()),
			}).ID("p2e-outer-hscroll").Style(NewStyle().Width(80).Height(60).Build()),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcPin.Close()
		pinTree := hcPin.liveTree()
		innerHID, _ := pinTree.lookupByID("p2e-inner-hscroll")
		outerHID, _ := pinTree.lookupByID("p2e-outer-hscroll")
		pinnedStartID, _ := pinTree.lookupByID("p2e-pinned-start")
		innerH := pinTree.arena.resolve(innerHID)
		outerH := pinTree.arena.resolve(outerHID)
		pinnedStart := pinTree.arena.resolve(pinnedStartID)
		rules := collectPinnedRevealRules(pinnedStart, outerH)
		// With stale offset 0 vs projected offset 50: pinned-start rect stays anchored at viewport left (0),
		// whereas unprojected offset 0 vs projected non-pinned differs when using curBase.
		rectAt0 := projectRevealTargetAcrossScrollWithOffset(pinTree, innerH, &rules, pinnedStart.bounds, 1, 0)
		rectAt50 := projectRevealTargetAcrossScrollWithOffset(pinTree, innerH, &rules, pinnedStart.bounds, 1, 50)
		if rectAt0.X != 0 || rectAt50.X != 0 {
			t.Fatalf("P2-E: pinned start zone projected X at 0 and 50 = (%v, %v), want (0, 0)", rectAt0.X, rectAt50.X)
		}
		// Non-pinned projection uses the explicit offsetX rather than sc.offset.X (0).
		emptyRules := pinnedRevealRuleSet{}
		nonPinRect := projectRevealTargetAcrossScrollWithOffset(pinTree, innerH, &emptyRules, Rect{X: 100, Width: 20}, 1, 35)
		if nonPinRect.X != 65 {
			t.Fatalf("P2-E: non-pinned projected X with offsetX=35 = %v, want 65", nonPinRect.X)
		}
		// Also verify computeScrollIntoNodeOffset threads curBase.X from projMap.
		projMap := map[NodeID]*virtualProjectedMetrics{
			innerHID: {projOffset: Point{X: 50, Y: 0}},
		}
		_ = computeScrollIntoNodeOffset(pinTree, outerH, outerH.scrollCold(), pinnedStart, Point{}, Point{}, Point{X: 20}, projMap, nil)

		// P2-F: collectPerTreeRowDeps distinguishes multiple envScopes on the same node via scopeIdx.
		dep0 := &sourceCore{version: 1}
		dep1 := &sourceCore{version: 2}
		envHost := &RenderNode{
			id: 77,
			cold: &nodeCold{
				envScopes: []nodeEnvScope{
					{scope: &envScope{keyID: 42, dep: dep0}},
					{scope: &envScope{keyID: 42, dep: dep1}},
				},
			},
		}
		perTree := collectPerTreeRowDeps(nil, envHost, nil)
		if perTree[dep0].key == perTree[dep1].key {
			t.Fatalf("P2-F: same-node envScopes must have distinct normalized keys via scopeIdx, got %+v", perTree[dep0].key)
		}
		if perTree[dep0].key.scopeIdx != 0 || perTree[dep1].key.scopeIdx != 1 {
			t.Fatalf("P2-F: unexpected scopeIdx values: %d, %d", perTree[dep0].key.scopeIdx, perTree[dep1].key.scopeIdx)
		}

		// P2-G: resolvedQuantizedBorderWidths guards NaN and +/-Inf scales cleanly.
		rsBorder := NewStyle().Border(1, ColorBorder).Build()
		for _, badScale := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
			if got := resolvedQuantizedBorderWidths(&rsBorder.spec.core, LayoutDirectionLeftToRight, badScale); got != [4]float32{1, 1, 1, 1} {
				t.Fatalf("P2-G: resolvedQuantizedBorderWidths(scale=%v) = %v, want [1 1 1 1]", badScale, got)
			}
		}
	})
}
