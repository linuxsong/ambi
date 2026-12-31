package core

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestVirtualScrollCommandsReadyFIFOAndSettlement(t *testing.T) {
	t.Run("StickToBottomAndShrinkUseProjectedBaseOffset", func(t *testing.T) {
		count := NewState(10)
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:          ScrollAxisVertical,
					Controller:    ctrl,
					StickToBottom: true,
					ItemCount:     count.Get(cx),
					ItemExtent:    40,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						return Div(Text(strconv.Itoa(index))).ID("r")
					},
				}).ID("vs").Style(vsBoxStyle(200, 120))
			}),
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		// Initial StickToBottom starts at bottom: 10*40 - 120 = 280.
		if got := ctrl.Offset().Y; got != 280 {
			t.Fatalf("initial StickToBottom offset.Y = %v, want 280", got)
		}

		// Grow 10 -> 20 (projected maxY = 680) + same-frame ScrollBy(0, -50):
		// Step A must start from projected 680 -> 630, and Step B must NOT snap back to 680!
		settled := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			count.Set(20)
			ctrl.ScrollBy(cx, Point{Y: -50}, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settled = ok }})
		})
		hc.Settle()
		if !settled {
			t.Fatal("ScrollBy did not settle true")
		}
		if got := ctrl.Offset().Y; got != 630 {
			t.Fatalf("StickToBottom + ScrollBy offset.Y = %v, want 630", got)
		}

		// Move back to bottom, then grow 20 -> 30 + same-frame ScrollToIndex(2):
		// Step A uses projected bottom 1080 -> reveals row 2 at 80; Step B must NOT re-stick to 1080!
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToBottom(cx, ScrollOptions{})
		})
		hc.Settle()
		idxSettled := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			count.Set(30)
			ctrl.ScrollToIndex(cx, 2, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { idxSettled = ok }})
		})
		hc.Settle()
		if !idxSettled || ctrl.Offset().Y != 80 {
			t.Fatalf("StickToBottom + ScrollToIndex(2): settled=%v offset.Y=%v, want true / 80", idxSettled, ctrl.Offset().Y)
		}

		// Shrink 30 -> 8 (maxY = 200) while at offset 600 + same-frame ScrollBy(0, -40):
		// Step A must start from clamped projected 200 -> 160!
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToY(cx, 600, ScrollOptions{})
		})
		hc.Settle()
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			count.Set(8)
			ctrl.ScrollBy(cx, Point{Y: -40}, ScrollOptions{})
		})
		hc.Settle()
		if got := ctrl.Offset().Y; got != 160 {
			t.Fatalf("shrink + ScrollBy offset.Y = %v, want 160", got)
		}
	})

	t.Run("OversizedIdempotenceAndNonFiniteRejection", func(t *testing.T) {
		ctrl := NewScrollController()
		extents := []float32{50, 300, 50, 50, 50}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:         ScrollAxisVertical,
				Controller:   ctrl,
				ItemCount:    len(extents),
				ItemExtentAt: func(i int) float32 { return extents[i] },
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return Div(Text(strconv.Itoa(index))).ID("r")
				},
			}).ID("vs").Style(vsBoxStyle(200, 100)),
			Width:                200,
			Height:               100,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		// Row 1 is [50, 350) (oversized > viewport 100). ScrollToIndex(1) aligns leading edge to 50.
		ok1 := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 1, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ok1 = ok }})
		})
		hc.Settle()
		if !ok1 || ctrl.Offset().Y != 50 {
			t.Fatalf("oversized ScrollToIndex(1): ok=%v offset.Y=%v, want true / 50", ok1, ctrl.Offset().Y)
		}

		// Scroll partway inside oversized row 1 ([150, 250) is strictly inside [50, 350)).
		// Calling ScrollToIndex(1) again must be idempotent (leave offset at 150)!
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToY(cx, 150, ScrollOptions{})
		})
		hc.Settle()
		ok2 := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 1, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ok2 = ok }})
		})
		hc.Settle()
		if !ok2 || ctrl.Offset().Y != 150 {
			t.Fatalf("oversized idempotent ScrollToIndex(1): ok=%v offset.Y=%v, want true / 150", ok2, ctrl.Offset().Y)
		}

		// Non-finite 4 x 2e38 target must be rejected cleanly WITHOUT superseding earlier valid ScrollToY!
		ctrlBig := NewScrollController()
		hcBig := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrlBig,
				ItemCount:  4,
				ItemExtent: 2e38,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).Style(vsBoxStyle(200, 100)),
			Width:                200,
			Height:               100,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hcBig.Close()
		validOK := false
		invalidOK := true
		outOfRangeOK := true
		hcBig.Run(func(any) {
			cx := hcBig.win.pipeline.tree.baseCx()
			ctrlBig.ScrollToY(cx, 100, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { validOK = ok }})
			ctrlBig.ScrollToIndex(cx, 3, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { invalidOK = ok }})
			ctrlBig.ScrollToIndex(cx, 99, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { outOfRangeOK = ok }})
		})
		hcBig.Settle()
		if !validOK || invalidOK || outOfRangeOK {
			t.Fatalf("non-finite/OOB supersession check failed: validOK=%v invalidOK=%v outOfRangeOK=%v", validOK, invalidOK, outOfRangeOK)
		}
		if ctrlBig.Offset().Y != 100 {
			t.Fatalf("earlier valid ScrollToY(100) lost: got offset.Y=%v", ctrlBig.Offset().Y)
		}
	})

	t.Run("RTLHorizontalInverseMap", func(t *testing.T) {
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: ctrl,
				ItemCount:  20,
				ItemExtent: 50,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return Div(Text(strconv.Itoa(index))).ID("h")
				},
			}).ID("vs-rtl").Style(vsBoxStyle(150, 80)),
			Width:                150,
			Height:               80,
			Scale:                1,
			Direction:            corebridge.LayoutDirectionRightToLeft,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		okMid := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okMid = ok }})
		})
		hc.Settle()
		// Item 10 is [500, 550); minimal reveal into viewport 150 -> logicalOffset = 400 -> physical X = -400.
		if !okMid || ctrl.Offset().X != -400 {
			t.Fatalf("RTL ScrollToIndex(10): ok=%v offset.X=%v, want true / -400", okMid, ctrl.Offset().X)
		}

		// Scroll back to index 0 -> logicalOffset = 0 -> physical X = +0 (not -0!).
		okZero := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 0, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okZero = ok }})
		})
		hc.Settle()
		offX := ctrl.Offset().X
		if !okZero || offX != 0 || math.Signbit(float64(offX)) {
			t.Fatalf("RTL ScrollToIndex(0): ok=%v offset.X=%v signbit=%v, want true / +0", okZero, offX, math.Signbit(float64(offX)))
		}
	})

	t.Run("ZeroExtentPinCleanupWheelKeyScrollbarDragAndTakeover", func(t *testing.T) {
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ScrollbarY: ScrollbarVisibilityVisible,
				ItemCount:  30,
				ItemExtentAt: func(i int) float32 {
					if i == 5 {
						return 0
					}
					return 40
				},
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return Div(Text(strconv.Itoa(index))).ID("r").Focusable(true)
				},
			}).ID("vs-pin").Style(vsBoxStyle(200, 120)),
			Width:                200,
			Height:               120,
			Scale:                1,
			ManualClock:          true,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		pinZeroRow := func() {
			t.Helper()
			ok := false
			hc.Run(func(any) {
				cx := hc.win.pipeline.tree.baseCx()
				ctrl.ScrollToIndex(cx, 5, ScrollOptions{OnSettled: func(_ *Cx, settled bool) { ok = settled }})
			})
			hc.Settle()
			if !ok {
				t.Fatal("ScrollToIndex(5) on zero-extent row did not settle true")
			}
			vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
			if vsNode.virtualCold().pinnedTargetIdx != 5 || !vsNode.virtualCold().hasMountedRow(5) {
				t.Fatalf("expected row 5 pinned & mounted, pin=%d hasMounted=%v",
					vsNode.virtualCold().pinnedTargetIdx, vsNode.virtualCold().hasMountedRow(5))
			}
		}

		// 1. Wheel scroll clears pin (scroll_input.go:157).
		pinZeroRow()
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 10})
		hc.Frame()
		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if vsNode.virtualCold().pinnedTargetIdx != -1 || vsNode.virtualCold().hasMountedRow(5) {
			t.Fatalf("wheel scroll did not clear pin: pin=%d hasMounted=%v",
				vsNode.virtualCold().pinnedTargetIdx, vsNode.virtualCold().hasMountedRow(5))
		}

		// 2. Keyboard scroll clears pin (scroll_input.go:257).
		pinZeroRow()
		rowInfo, err := hc.InspectPath("%i4/r")
		if err != nil {
			t.Fatalf("InspectPath(%%i4/r) err: %v", err)
		}
		hc.Focus(rowInfo.NodeID)
		hc.Frame()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyPageDown)})
		hc.Frame()
		if vsNode.virtualCold().pinnedTargetIdx != -1 {
			t.Fatalf("keyboard scroll did not clear pin: pin=%d", vsNode.virtualCold().pinnedTargetIdx)
		}

		// 3. M1.4c scrollbar drag clears pin (input_router.go commitDirectScrollOffset)
		// AND active scrollbar drag takeover blocks ScrollToIndex!
		pinZeroRow()
		snap := hc.win.pipeline.render.presentedScrollbars()
		if len(snap.axes) == 0 {
			t.Fatal("expected presented M1.4c scrollbar axis for VirtualScroll")
		}
		ax := snap.axes[0]
		thumbMidX := ax.winThumbRect.X + ax.winThumbRect.Width*0.5
		thumbMidY := ax.winThumbRect.Y + ax.winThumbRect.Height*0.5
		// Press thumb -> drag takeover active!
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: thumbMidX,
			PositionY: thumbMidY,
		})
		hc.Frame()
		if !hc.win.scroll.drag.active() {
			t.Fatal("expected active M1.4c scrollbar drag on VirtualScroll")
		}
		// While dragging scrollbar, ScrollToIndex must be blocked by takeover arbitration!
		blockedOK := true
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 25, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { blockedOK = ok }})
		})
		hc.Settle()
		if blockedOK {
			t.Fatal("ScrollToIndex was NOT blocked by active M1.4c scrollbar drag takeover")
		}
		// Drag thumb downward -> commitDirectScrollOffset moves offset and clears pin!
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Buttons:   corebridge.PointerButtonsPrimary,
			PointerID: int(MousePointerID),
			PositionX: thumbMidX,
			PositionY: thumbMidY + 30,
		})
		hc.Frame()
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    corebridge.PointerButtonPrimary,
			PointerID: int(MousePointerID),
			PositionX: thumbMidX,
			PositionY: thumbMidY + 30,
		})
		hc.Frame()
		if vsNode.virtualCold().pinnedTargetIdx != -1 {
			t.Fatalf("M1.4c scrollbar drag did not clear pin: pin=%d", vsNode.virtualCold().pinnedTargetIdx)
		}
	})

	t.Run("CmdSkippedPanicAndSiblingRollbackReplay", func(t *testing.T) {
		// Part A: ItemExtentAt panics during Step A pre-projection -> cmdSkippedNodes defers command ->
		// Phase A routes panic to ErrorBoundary -> command settles false cleanly.
		boomExt := NewState(false)
		dvA := NewState[uint64](1)
		ctrlA := NewScrollController()
		var caughtA error
		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:        ScrollAxisVertical,
						Controller:  ctrlA,
						DataVersion: dvA.Get(cx),
						ItemCount:   10,
						ItemExtentAt: func(i int) float32 {
							if boomExt.Get(cx) && i == 3 {
								panic("extent-boom")
							}
							return 30
						},
						BuildItem: func(_ *VirtualScrollContext, _ int) Element { return Div() },
					}).Style(vsBoxStyle(200, 90))
				},
				func(_ error, _ func()) Element { return Text("ext-fb").ID("ext-fb") },
			).OnError(func(err error) { caughtA = err }),
			Width:                200,
			Height:               90,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hcA.Close()
		settledA := true
		hcA.Run(func(any) {
			cx := hcA.win.pipeline.tree.baseCx()
			boomExt.Set(true)
			dvA.Set(2)
			ctrlA.ScrollToIndex(cx, 7, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledA = ok }})
		})
		hcA.Settle()
		if caughtA == nil || settledA {
			t.Fatalf("ItemExtentAt panic + ScrollToIndex: caught=%v settled=%v, want non-nil / false", caughtA, settledA)
		}

		// Part B: C0 gets ScrollToIndex(8) while sibling C1 panics in Stage 1 ->
		// rollbackScrollFrameMutations restores C0 offset, pin, and settlement slot ->
		// restarted frame replays ScrollToIndex(8) on C0 and settles true!
		failSib := NewState(false)
		dvB := NewState[uint64](1)
		ctrlB := NewScrollController()
		var caughtSib error
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				Func(func(cx *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:        ScrollAxisVertical,
						Controller:  ctrlB,
						DataVersion: dvB.Get(cx),
						ItemCount:   20,
						ItemExtent:  30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div(Text(strconv.Itoa(index))).ID("b")
						},
					}).Style(vsBoxStyle(200, 60))
				}),
				ErrorBoundary(
					func(_ *Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 30,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if failSib.Get(vc) {
									panic("sib-stage1-boom")
								}
								return Div()
							},
						}).Style(vsBoxStyle(200, 30))
					},
					func(_ error, _ func()) Element { return Text("sib-fb") },
				).OnError(func(err error) { caughtSib = err }),
			).Style(vsBoxStyle(200, 100)),
			Width:                200,
			Height:               100,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hcB.Close()
		settledB := false
		hcB.Run(func(any) {
			cx := hcB.win.pipeline.tree.baseCx()
			dvB.Set(2)
			failSib.Set(true)
			ctrlB.ScrollToIndex(cx, 8, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledB = ok }})
		})
		hcB.Settle()
		if caughtSib == nil || !settledB {
			t.Fatalf("sibling Stage 1 panic rollback + replay: caught=%v settled=%v, want non-nil / true", caughtSib, settledB)
		}
		// Row 8 is [240, 270), viewport 60 -> minimal reveal offset.Y = 210.
		if ctrlB.Offset().Y != 210 {
			t.Fatalf("replayed ScrollToIndex(8) offset.Y = %v, want 210", ctrlB.Offset().Y)
		}
	})

	t.Run("MultiRoundD4477AndDE3RoundsExceeded", func(t *testing.T) {
		// Round 0 ScrollToIndex(15) mounts row 15 with targetRef -> Round 1 executes ScrollIntoView(targetRef)
		// (same-container cross-round supersession demotes okIdx to false and settles okInto true).
		ctrl := NewScrollController()
		targetRef := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ItemCount:  30,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 15 {
						return Div(Text("target")).Ref(targetRef).ID("t15")
					}
					return Div(Text(strconv.Itoa(index)))
				},
			}).Style(vsBoxStyle(200, 120)),
			Width:                200,
			Height:               120,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()
		okIdx := true
		okInto := false
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToIndex(cx, 15, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okIdx = ok }})
			targetRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okInto = ok }})
		})
		hc.Settle()
		if okIdx || !okInto || ctrl.Offset().Y != 520 {
			t.Fatalf("D4477 multi-round ScrollToIndex -> ScrollIntoView: okIdx=%v okInto=%v offY=%v, want false/true/520",
				okIdx, okInto, ctrl.Offset().Y)
		}

		// Distinct-owner multi-round: outer ScrollToIndex(15) mounts inner VirtualScroll ->
		// Round 1 resolves innerCtrl.ScrollToIndex(8), and BOTH settle true!
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		hcPair := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				ItemCount:  20,
				ItemExtent: 60,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 15 {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							Controller: innerCtrl,
							ItemCount:  20,
							ItemExtent: 20,
							BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
						}).Style(vsBoxStyle(180, 60))
					}
					return Div()
				},
			}).Style(vsBoxStyle(200, 60)),
			Width:                200,
			Height:               60,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hcPair.Close()
		okOuter, okInner := false, false
		hcPair.Run(func(any) {
			cx := hcPair.win.pipeline.tree.baseCx()
			outerCtrl.ScrollToIndex(cx, 15, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okOuter = ok }})
			innerCtrl.ScrollToIndex(cx, 8, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okInner = ok }})
		})
		hcPair.Settle()
		if !okOuter || !okInner || outerCtrl.Offset().Y != 900 || innerCtrl.Offset().Y != 120 {
			t.Fatalf("distinct-owner multi-round: okOuter=%v okInner=%v outerY=%v innerY=%v",
				okOuter, okInner, outerCtrl.Offset().Y, innerCtrl.Offset().Y)
		}

		// D4724 #4: 5-level nested ScrollToIndex pulls on visit in a SINGLE DFS pass with ZERO errors!
		ctrls := make([]*ScrollController, 5)
		refs := make([]*Ref, 5)
		for i := range 5 {
			ctrls[i] = NewScrollController()
			refs[i] = NewRef()
		}
		var buildNested func(level int) Element
		buildNested = func(level int) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrls[level],
				ItemCount:  20,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 15 {
						if level+1 < 5 {
							return Div(buildNested(level + 1)).Ref(refs[level]).Style(vsBoxStyle(180, 40))
						}
						return Div(Text("leaf")).Ref(refs[level])
					}
					return Div()
				},
			}).Style(vsBoxStyle(180, 40))
		}
		hcPull5 := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 buildNested(0),
			Width:                200,
			Height:               60,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hcPull5.Close()
		hcPull5.Run(func(any) {
			cx := hcPull5.win.pipeline.tree.baseCx()
			for i := range 5 {
				ctrls[i].ScrollToIndex(cx, 15, ScrollOptions{})
			}
		})
		hcPull5.Settle()
		if hcPull5.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("D4724 5-level ScrollToIndex VerifyIncremental failed: %v", hcPull5.win.pipeline.lastVerifyErr)
		}
		if len(hcPull5.Errors()) != 0 {
			t.Fatalf("D4724 5-level ScrollToIndex must complete in 1 pass with 0 errors, got %v", hcPull5.Errors())
		}
		if ctrls[4].Offset().Y != 600 {
			t.Fatalf("D4724 5-level ScrollToIndex leaf offset.Y = %v, want 600", ctrls[4].Offset().Y)
		}

		// DE3 (D4724 #4): 5-level chained geometry commands (ScrollIntoView) exceed
		// maxTightBoxRoundsPerFrame (4) and report errPostLayoutRoundsExceeded.
		geoRefs := make([]*Ref, 5)
		for i := range 5 {
			geoRefs[i] = NewRef()
		}
		var buildGeoChain func(level int) Element
		buildGeoChain = func(level int) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  5,
				ItemExtent: 40,
				Overscan:   1,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					// With Height=40 and Overscan=1 at offset=0: row 0 (visible) + row 1 (offscreen
					// in overscan, holds geoRefs[level]) mount initially; scrolling row 1 into view
					// shifts offset to 40 and mounts row 2 (next level VirtualScroll)!
					if index == 1 {
						return Div().Ref(geoRefs[level]).Style(vsBoxStyle(180, 40))
					}
					if index == 2 && level+1 < 5 {
						return buildGeoChain(level + 1)
					}
					return Div().Style(vsBoxStyle(180, 40))
				},
			}).Style(vsBoxStyle(180, 40))
		}
		hcDE3 := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 buildGeoChain(0),
			Width:                200,
			Height:               60,
			Scale:                1,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hcDE3.Close()
		hcDE3.Run(func(any) {
			cx := hcDE3.win.pipeline.tree.baseCx()
			for i := range 5 {
				geoRefs[i].ScrollIntoView(cx, ScrollOptions{})
			}
		})
		hcDE3.Settle()
		foundDE3 := false
		for _, err := range hcDE3.Errors() {
			if errors.Is(err, errPostLayoutRoundsExceeded) {
				foundDE3 = true
			}
		}
		if !foundDE3 {
			t.Fatalf("expected errPostLayoutRoundsExceeded after 5-level ScrollIntoView chain, got errors=%v", hcDE3.Errors())
		}
		if hcDE3.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("5-level ScrollIntoView VerifyIncremental failed: %v", hcDE3.win.pipeline.lastVerifyErr)
		}
	})
}
