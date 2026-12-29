package core

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestVirtualScrollRoute3Bug1DirtyNestedFiveHandlesRelease(t *testing.T) {
	t.Run("dirty_nested_releases_five_handles_same_frame_for_sibling", func(t *testing.T) {
		gk := NewGlobalKey()
		ref := NewRef()
		ovf := NewOverflowState()
		txt := NewTextFieldState("nested-init")
		ctrl := NewScrollController()
		owner := NewState(0) // 0: nested VS inside outer VS owns handles; 1: sibling VS takes all 5 handles

		makeFiveHandleSubtree := func(tag string) Element {
			return Column(
				Div().GlobalKey(gk).Ref(ref).ID(tag+"-gk-ref"),
				OverflowRow(OverflowRowSpec{State: ovf}).Style(vsBoxStyle(40, 10)),
				EditableText(EditableTextSpec{State: txt}).Style(vsBoxStyle(40, 10)),
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl, Child: Div()}).Style(vsBoxStyle(40, 10)),
			).ID(tag + "-wrap")
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 60,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 60,
							BuildItem: func(nvc *VirtualScrollContext, _ int) Element {
								if owner.Get(nvc) == 0 {
									return makeFiveHandleSubtree("nested")
								}
								return Div().ID("nested-released")
							},
						}).ID("vs-nested").Style(vsBoxStyle(100, 60))
					},
				}).ID("vs-outer").Style(vsBoxStyle(100, 60)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 60,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if owner.Get(vc) == 1 {
							return makeFiveHandleSubtree("sib")
						}
						return Div().ID("sib-idle")
					},
				}).ID("vs-sib").Style(vsBoxStyle(100, 60)),
			),
			Width:                140,
			Height:               140,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if _, err := hc.Inspect("nested-gk-ref"); err != nil {
			t.Fatalf("expected nested handles initially mounted: %v", err)
		}

		// Same-frame handoff across dirty nested VS -> sibling VS (Bug #1).
		hc.Run(func(any) { owner.Set(1) })
		if _, err := hc.Inspect("nested-released"); err != nil {
			t.Fatalf("expected nested row released: %v", err)
		}
		if _, err := hc.Inspect("sib-gk-ref"); err != nil {
			t.Fatalf("expected sibling row took over all 5 handles: %v", err)
		}
		tr := hc.liveTree()
		if !ref.NodeID().Valid() || tr.refs[ref] != ref.NodeID() {
			t.Fatalf("ref binding mismatch after handoff: ref=%d live=%d", ref.NodeID(), tr.refs[ref])
		}
		if !tr.overflowStates[ovf].Valid() || !tr.textFieldHosts[txt].nodeID.Valid() || !tr.scrollControllers[ctrl].Valid() {
			t.Fatalf("expected all 5 handle bindings live on sibling: ovf=%d txt=%d ctrl=%d",
				tr.overflowStates[ovf], tr.textFieldHosts[txt].nodeID, tr.scrollControllers[ctrl])
		}
	})

	t.Run("inplace_reuse_strips_old_five_handles_including_all_4_scroll_ctrl_sites", func(t *testing.T) {
		gk := NewGlobalKey()
		ref := NewRef()
		ovf1 := NewOverflowState()
		ovf2 := NewOverflowState()
		txt1 := NewTextFieldState("t1")
		txt2 := NewTextFieldState("t2")
		ctrlDiv := NewScrollController()
		ctrlSV := NewScrollController()
		ctrlVS := NewScrollController()
		ctrlEd := NewScrollController()
		phase := NewState(0)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 120,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						ph := phase.Get(vc)
						// Plain Div without GlobalKey so in-place reuse strips Ref and ScrollController
						// (hitting syncDivScrollConfig cfg.isEmpty() and removeSeenRefIfMatch).
						divEl := Div().ID("holder-div")
						if ph == 0 {
							divEl = divEl.Ref(ref).ScrollController(ctrlDiv)
						}
						gkEl := Div().ID("holder-gk-div")
						if ph == 0 {
							gkEl = gkEl.GlobalKey(gk)
						}
						curOvf := ovf1
						curTxt := txt1
						var curCtrlSV, curCtrlVS, curCtrlEd *ScrollController
						if ph == 0 {
							curCtrlSV = ctrlSV
							curCtrlVS = ctrlVS
							curCtrlEd = ctrlEd
						} else {
							curOvf = ovf2
							curTxt = txt2
						}
						return Column(
							divEl,
							gkEl,
							OverflowRow(OverflowRowSpec{State: curOvf}).Style(vsBoxStyle(40, 10)),
							ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: curCtrlSV, Child: Div()}).Style(vsBoxStyle(40, 10)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								Controller: curCtrlVS,
								ItemCount:  1,
								ItemExtent: 10,
								BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
							}).Style(vsBoxStyle(40, 10)),
							EditableText(EditableTextSpec{State: curTxt, ScrollController: curCtrlEd}).Style(vsBoxStyle(40, 10)),
						)
					},
				}).ID("vs-holder").Style(vsBoxStyle(120, 120)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 120,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if phase.Get(vc) == 0 {
							return Div().ID("taker-idle")
						}
						return Column(
							Div().GlobalKey(gk).Ref(ref).ScrollController(ctrlDiv).ID("taker-div"),
							OverflowRow(OverflowRowSpec{State: ovf1}).Style(vsBoxStyle(40, 10)),
							ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlSV, Child: Div()}).Style(vsBoxStyle(40, 10)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								Controller: ctrlVS,
								ItemCount:  1,
								ItemExtent: 10,
								BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
							}).Style(vsBoxStyle(40, 10)),
							EditableText(EditableTextSpec{State: txt1, ScrollController: ctrlEd}).Style(vsBoxStyle(40, 10)),
						)
					},
				}).ID("vs-taker").Style(vsBoxStyle(120, 120)),
			),
			Width:                140,
			Height:               260,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Swap/strip all 5 handle classes + all 4 ScrollController sites in-place on vs-holder,
		// and claim all freed handles in vs-taker in the same frame!
		hc.Run(func(any) { phase.Set(1) })
		if _, err := hc.Inspect("taker-div"); err != nil {
			t.Fatalf("expected vs-taker to claim all in-place stripped handles cleanly: %v", err)
		}
	})
}

func TestVirtualScrollRoute3Bug2InnerBoundaryPreservesOuter(t *testing.T) {
	sharedRef := NewRef()
	collide := NewState(false)
	var outerErr, innerErr error

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 40,
					BuildItem: func(vc *VirtualScrollContext, index int) Element {
						if index == 0 {
							return ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 30,
										BuildItem: func(_ *VirtualScrollContext, _ int) Element {
											return Div().Ref(sharedRef).ID("inner-ref-row")
										},
									}).ID("v-inner").Style(vsBoxStyle(100, 30))
								},
								func(_ error, _ func()) Element { return Div().ID("eb-inner-fb") },
							).OnError(func(err error) { innerErr = err })
						}
						if collide.Get(vc) {
							// Outer row 1 claims sharedRef in v-outer (which runs BEFORE nested v-inner in DFS!).
							return Div().Ref(sharedRef).ID("outer-row1-claim")
						}
						return Div().ID("outer-row1-clean")
					},
				}).ID("v-outer").Style(vsBoxStyle(120, 80))
			},
			func(_ error, _ func()) Element { return Div().ID("eb-outer-fb") },
		).OnError(func(err error) { outerErr = err }),
		Width:                140,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	if _, err := hc.Inspect("inner-ref-row"); err != nil {
		t.Fatalf("expected inner-ref-row initially mounted: %v", err)
	}

	// Row 1 of v-outer claims sharedRef (v-outer < v-inner in DFS).
	// v-outer commits cleanly and marks v-inner in forcedAuditHosts;
	// v-inner fails read-only audit -> EB_inner catches cleanly, v-outer stays alive!
	hc.Run(func(any) { collide.Set(true) })
	if outerErr != nil {
		t.Fatalf("v-outer must NOT be hit by collateral rollback: outerErr=%v", outerErr)
	}
	if !errors.Is(innerErr, errDuplicateRef) {
		t.Fatalf("expected EB_inner to catch errDuplicateRef, got %v", innerErr)
	}
	if _, err := hc.Inspect("outer-row1-claim"); err != nil {
		t.Fatalf("expected v-outer row 1 preserved intact: %v", err)
	}
	if _, err := hc.Inspect("eb-inner-fb"); err != nil {
		t.Fatalf("expected eb-inner-fb rendered: %v", err)
	}
}

func TestVirtualScrollRoute3BoundaryAttributionTypesABC(t *testing.T) {
	t.Run("type_a_row0_steals_row1_eb_child_caught_in_row1_without_harming_row0", func(t *testing.T) {
		gkStolen := NewGlobalKey()
		refSiblingAfter := NewRef()
		steal := NewState(false)
		var outerErr, ebRow1Err error
		ebRow1Count := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								if steal.Get(vc) {
									return Div(Div().GlobalKey(gkStolen).ID("stolen-now-in-row0")).ID("row0-stealer")
								}
								return Div().ID("row0-init")
							}
							// Row 1 stays vBuildReuse (does not subscribe to steal).
							// Nest stolen-target inside a wrapper Div so stripOwnedBoundarySubtreeInTx
							// also exercises the ch.parentPtr != u unlink branch on stolen grandchildren!
							return Column(
								ErrorBoundary(
									func(*Cx) Element {
										return Div(Div().GlobalKey(gkStolen).ID("stolen-target")).ID("row1-eb-wrap")
									},
									func(_ error, _ func()) Element { return Div().ID("eb-row1-fb") },
								).OnError(func(err error) {
									ebRow1Err = err
									ebRow1Count++
								}),
								Div().Ref(refSiblingAfter).ID("row1-sib-after-eb"),
							).ID("row1-root")
						},
					}).ID("vs-type-a").Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-type-a-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { steal.Set(true) })
		if outerErr != nil {
			t.Fatalf("expected container-level outerErr == nil (in-row EB_row1 catches Type A), got %v", outerErr)
		}
		if ebRow1Count != 1 || !errors.Is(ebRow1Err, errDuplicateGlobalKey) {
			t.Fatalf("expected EB_row1 to catch errDuplicateGlobalKey once, got count=%d err=%v", ebRow1Count, ebRow1Err)
		}
		if _, err := hc.Inspect("stolen-now-in-row0"); err != nil {
			t.Fatalf("expected row0 and stolen node preserved intact: %v", err)
		}
		if _, err := hc.Inspect("eb-row1-fb"); err != nil {
			t.Fatalf("expected eb-row1-fb rendered: %v", err)
		}
		if _, err := hc.Inspect("row1-sib-after-eb"); err != nil {
			t.Fatalf("expected row1 sibling after EB_row1 preserved: %v", err)
		}
		if !refSiblingAfter.NodeID().Valid() {
			t.Fatal("expected sibling after EB_row1 still audited and bound")
		}
	})

	t.Run("type_a_row0_steals_row1_root_escapes_to_outer", func(t *testing.T) {
		gkRoot := NewGlobalKey()
		steal := NewState(false)
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								if steal.Get(vc) {
									return Div(Div().GlobalKey(gkRoot).ID("stolen-root-in-row0")).ID("row0-root-stealer")
								}
								return Div().ID("row0-idle")
							}
							// Row 1 root itself carries gkRoot and is vBuildReuse.
							return Div().GlobalKey(gkRoot).ID("row1-gk-root")
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-root-steal-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { steal.Set(true) })
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("expected stolen row1 root to escape to outer EB, got %v", outerErr)
		}
		if _, err := hc.Inspect("outer-root-steal-fb"); err != nil {
			t.Fatalf("expected outer fallback rendered: %v", err)
		}
	})

	t.Run("type_b_eb_row_own_globalkey_conflict_escapes_exclusive_matching_oracle", func(t *testing.T) {
		gkEB := NewGlobalKey()
		collide := NewState(false)
		var outerErr, ebSelfErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								if collide.Get(vc) {
									return Div().GlobalKey(gkEB).ID("row0-dup-eb-gk")
								}
								return Div().ID("row0-clean")
							}
							// Row 1 is an ErrorBoundary whose OWN node holds gkEB (vBuildReuse!).
							return ErrorBoundary(
								func(*Cx) Element { return Div().ID("eb-own-gk-body") },
								func(_ error, _ func()) Element { return Div().ID("eb-own-gk-fb") },
							).GlobalKey(gkEB).OnError(func(err error) { ebSelfErr = err })
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-type-b-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { collide.Set(true) })
		if ebSelfErr != nil {
			t.Fatalf("EB_row must NOT catch its own GlobalKey conflict: ebSelfErr=%v", ebSelfErr)
		}
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("expected outer EB to catch EB_row's own GlobalKey conflict, got %v", outerErr)
		}
		if _, err := hc.Inspect("outer-type-b-fb"); err != nil {
			t.Fatalf("expected outer-type-b-fb rendered: %v", err)
		}
	})

	t.Run("type_c_style_layout_in_row_eb_sticky_onerror_modal_and_max_rounds", func(t *testing.T) {
		// (a) Single in-row style phaseErrorPanic -> sticky fallback, 1 OnError, row0 untouched,
		// Fault Modal captured, AND all 5 handle classes inside EB_row stripped via handleUndo + GK tombstone!
		boomStyle := NewState(false)
		gkRow1 := NewGlobalKey()
		refRow1 := NewRef()
		ovfRow1 := NewOverflowState()
		txtRow1 := NewTextFieldState("row1-txt")
		ctrlRow1 := NewScrollController()
		row0Builds := 0
		ebOnErrorCount := 0
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								if !IsVerifyReadOnly(vc) {
									row0Builds++
								}
								return Div().ID("untouched-row0")
							}
							shouldBoom := boomStyle.Get(vc)
							return ErrorBoundary(
								func(*Cx) Element {
									child := Div().GlobalKey(gkRow1).Ref(refRow1).ID("row1-style-target")
									if shouldBoom {
										child = child.Paint(PaintBindings{
											Style: func(FrameClock, *PaintStyleBuilder) {
												panic("row1-style-boom")
											},
										})
									}
									return Column(
										child,
										OverflowRow(OverflowRowSpec{State: ovfRow1}).Style(vsBoxStyle(20, 6)),
										EditableText(EditableTextSpec{State: txtRow1}).Style(vsBoxStyle(20, 6)),
										ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlRow1, Child: Div()}).Style(vsBoxStyle(20, 6)),
										Overlay(OverlaySpec{
											Modal:   true,
											Scrim:   true,
											Content: func(*Cx) Element { return Div().ID("row1-modal-content") },
										}),
									)
								},
								func(_ error, _ func()) Element { return Div().ID("row1-style-fb") },
							).ID("row1-eb").OnError(func(error) { ebOnErrorCount++ })
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-type-c-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		row0Before := row0Builds
		hc.Run(func(any) { boomStyle.Set(true) })
		if outerErr != nil {
			t.Fatalf("in-row style panic must not escape to outer EB: %v", outerErr)
		}
		if ebOnErrorCount != 1 {
			t.Fatalf("expected exactly 1 in-row OnError, got %d", ebOnErrorCount)
		}
		if row0Builds != row0Before {
			t.Fatalf("expected untouched row0 not rebuilt on row1 in-row recovery: %d -> %d", row0Before, row0Builds)
		}
		if _, err := hc.Inspect("row1-style-fb"); err != nil {
			t.Fatalf("expected row1-style-fb rendered: %v", err)
		}
		// Verify sticky failed + Fault Modal captured on row1-eb.
		tr := hc.liveTree()
		ebID, err := tr.lookupByID("row1-eb")
		if err != nil {
			t.Fatalf("row1-eb lookup failed: %v", err)
		}
		ebNode := tr.arena.resolve(ebID)
		if b := ebNode.boundaryCold(); b == nil || !b.failed || b.faultModal == nil {
			t.Fatalf("expected sticky failed=true and captured faultModal, got %+v", b)
		}
		// Subsequent frame stays sticky with no second OnError.
		hc.Frame()
		if ebOnErrorCount != 1 {
			t.Fatalf("expected sticky OnError count still 1, got %d", ebOnErrorCount)
		}

		// (b) Triple-nested in-row fallback style panics hit maxErrorRecoveryRounds (2) and escape to outer EB.
		tripTriple := NewState(false)
		var tripleOuterErr error
		makeBoomStyleDiv := func(msg string) Element {
			return Div().Paint(PaintBindings{
				Style: func(FrameClock, *PaintStyleBuilder) { panic(msg) },
			})
		}
		hcTriple := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if !tripTriple.Get(vc) {
								return Div().ID("triple-ok")
							}
							return ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return ErrorBoundary(
												func(*Cx) Element { return makeBoomStyleDiv("inner-style-1") },
												func(_ error, _ func()) Element { return makeBoomStyleDiv("inner-fb-2") },
											)
										},
										func(_ error, _ func()) Element { return makeBoomStyleDiv("mid-fb-3") },
									)
								},
								func(_ error, _ func()) Element { return Div().ID("eb3-should-not-catch") },
							)
						},
					}).Style(vsBoxStyle(120, 40))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-triple-fb") },
			).OnError(func(err error) { tripleOuterErr = err }),
			Width:                140,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcTriple.Close()

		var unhandled any
		func() {
			defer func() { unhandled = recover() }()
			hcTriple.Run(func(any) { tripTriple.Set(true) })
		}()
		// Round 1: inner EB catches inner-style-1; Round 2: mid EB catches inner-fb-2;
		// mid-fb-3 fails when frameRecoveryRounds == 2 >= maxErrorRecoveryRounds -> escapes all boundaries!
		if unhandled == nil {
			t.Fatalf("expected maxErrorRecoveryRounds (2) to stop 3rd cascade and propagate error (tripleOuterErr=%v)", tripleOuterErr)
		}
		if !strings.Contains(recoveredToError(unhandled).Error(), "mid-fb-3") {
			t.Fatalf("expected error chain to contain mid-fb-3, got %v", unhandled)
		}

		// (c) In-row style panic without in-row EB escapes C to outer EB.
		noRowEBBoom := NewState(false)
		var escapedOuterErr error
		hcEsc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if noRowEBBoom.Get(vc) {
								return makeBoomStyleDiv("no-inrow-eb-style-boom")
							}
							return Div().ID("no-inrow-ok")
						},
					}).Style(vsBoxStyle(100, 30))
				},
				func(_ error, _ func()) Element { return Div().ID("esc-outer-fb") },
			).OnError(func(err error) { escapedOuterErr = err }),
			Width:                120,
			Height:               50,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcEsc.Close()
		hcEsc.Run(func(any) { noRowEBBoom.Set(true) })
		if escapedOuterErr == nil || !strings.Contains(escapedOuterErr.Error(), "no-inrow-eb-style-boom") {
			t.Fatalf("expected style panic without in-row EB to escape to outer EB, got %v", escapedOuterErr)
		}

		// (d) Row 0 in-row EB recovers (emitting tombstone), then Row 1 panics uncaught ->
		// container rollback persists localSt.emittedTombstones!
		gkRow0EB := NewGlobalKey()
		tripCascade := NewState(false)
		var cascadeOuterErr error
		hcCasc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 25,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							trp := tripCascade.Get(vc)
							if index == 0 {
								return ErrorBoundary(
									func(*Cx) Element {
										el := Div().GlobalKey(gkRow0EB).ID("row0-eb-gk")
										if trp {
											el = el.Paint(PaintBindings{
												Style: func(FrameClock, *PaintStyleBuilder) { panic("row0-style-tombstone") },
											})
										}
										return el
									},
									func(_ error, _ func()) Element { return Div().ID("row0-eb-fb") },
								)
							}
							if trp {
								return Func(func(*Cx) Element { panic("row1-escape-after-row0-tombstone") })
							}
							return Div().ID("row1-ok")
						},
					}).Style(vsBoxStyle(100, 50))
				},
				func(_ error, _ func()) Element { return Div().ID("casc-outer-fb") },
			).OnError(func(err error) { cascadeOuterErr = err }),
			Width:                120,
			Height:               70,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcCasc.Close()
		hcCasc.Run(func(any) { tripCascade.Set(true) })
		if cascadeOuterErr == nil || !strings.Contains(cascadeOuterErr.Error(), "row1-escape-after-row0-tombstone") {
			t.Fatalf("expected row1 uncaught panic to roll back C cleanly after row0 tombstone, got %v", cascadeOuterErr)
		}

		// (e) vBuildReuse audit: fallback-panicking EB_row cascades to enclosing in-row EB_outer!
		gkStealFb := NewGlobalKey()
		stealFb := NewState(false)
		var ebRowOuterErr error
		hcReuseFb := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 30,
				BuildItem: func(vc *VirtualScrollContext, index int) Element {
					if index == 0 {
						if stealFb.Get(vc) {
							return Div().GlobalKey(gkStealFb).ID("row0-steal-fb")
						}
						return Div().ID("row0-fb-idle")
					}
					return ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { return Div().GlobalKey(gkStealFb).ID("row1-inner-target") },
								func(_ error, _ func()) Element { panic("reuse-eb-fb-boom") },
							)
						},
						func(_ error, _ func()) Element { return Div().ID("row1-outer-inrow-fb") },
					).OnError(func(err error) { ebRowOuterErr = err })
				},
			}).Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcReuseFb.Close()
		hcReuseFb.Run(func(any) { stealFb.Set(true) })
		if ebRowOuterErr == nil || !strings.Contains(ebRowOuterErr.Error(), "reuse-eb-fb-boom") {
			t.Fatalf("expected vBuildReuse fallback panic to cascade to enclosing in-row EB_outer, got %v", ebRowOuterErr)
		}
		if _, err := hcReuseFb.Inspect("row1-outer-inrow-fb"); err != nil {
			t.Fatalf("expected row1-outer-inrow-fb rendered: %v", err)
		}

		// (f) recoverPostLayoutPanic resolves live phaseErrorPanic.nodeID inclusive (including in Overlay).
		var pepCaught error
		hcPep := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 2, Y: 2},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { return Div().Private().ID("pep-priv-body") },
						func(_ error, _ func()) Element { return Div().ID("pep-eb-fb") },
					).ID("pep-eb").OnError(func(err error) { pepCaught = err })
				},
			}),
			Width:                80,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcPep.Close()
		trPep := hcPep.liveTree()
		ebPepID, _ := trPep.lookupByID("pep-eb")
		ebPepNode := trPep.arena.resolve(ebPepID)
		sPep := &overlayScratch{}
		sPep.ensureMaps()
		txPep := &presentRestartState{}
		hcPep.win.pipeline.recoverPostLayoutPanic(nil, faultModalCaptureCtx{}, phaseErrorPanic{nodeID: ebPepNode.id, err: errors.New("pep-live-eb")}, sPep, txPep)
		hcPep.Frame()
		if pepCaught == nil || !strings.Contains(pepCaught.Error(), "pep-live-eb") {
			t.Fatalf("expected recoverPostLayoutPanic to resolve live pep.nodeID inclusive onto pep-eb, got %v", pepCaught)
		}
	})

	t.Run("n_p0_1_reconcile_existing_stolen_row_root_rejected_no_dag", func(t *testing.T) {
		gkRow1Root := NewGlobalKey()
		steal := NewState(false)
		row1ChildTick := NewState(0)
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								if steal.Get(vc) {
									return Div(Div().GlobalKey(gkRow1Root).ID("stolen-row1-in-row0")).ID("row0-steal-existing")
								}
								return Div().ID("row0-existing-idle")
							}
							// Row 1 BuildItem does NOT read steal/row1ChildTick; its child Func reads row1ChildTick,
							// so when row1ChildTick changes, row 1 enters vBuildReconcileExisting!
							return Div(
								Func(func(cx *Cx) Element {
									return Text("r1-" + strconv.Itoa(row1ChildTick.Get(cx)))
								}),
							).GlobalKey(gkRow1Root).ID("row1-reconcile-existing-root")
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("outer-reconcile-existing-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Row 0 steals row 1's root via GlobalKey while row 1 is classified as vBuildReconcileExisting.
		// validateVirtualRowRootInTx MUST reject the stolen root (preventing a 2-parent DAG).
		hc.Run(func(any) {
			hc.app.Batch(func() {
				steal.Set(true)
				row1ChildTick.Set(1)
			})
		})
		if !errors.Is(outerErr, errDuplicateGlobalKey) {
			t.Fatalf("expected stolen vBuildReconcileExisting row root to panic errDuplicateGlobalKey, got %v", outerErr)
		}
		if _, err := hc.Inspect("outer-reconcile-existing-fb"); err != nil {
			t.Fatalf("expected outer-reconcile-existing-fb rendered: %v", err)
		}

		// Also cover nil/dead row root defense in validateVirtualRowRootInTx.
		for _, tc := range []struct {
			name string
			row  *RenderNode
		}{
			{name: "nil", row: nil},
			{name: "dead", row: &RenderNode{flags: flagDead}},
		} {
			var caught any
			func() {
				defer func() { caught = recover() }()
				validateVirtualRowRootInTx(&phase1State{}, &RenderNode{}, tc.row)
			}()
			if err, ok := caught.(error); !ok || !errors.Is(err, errDuplicateGlobalKey) {
				t.Fatalf("validateVirtualRowRootInTx(%s) panic = %v, want errDuplicateGlobalKey", tc.name, caught)
			}
		}
	})

	t.Run("p2_inner_retry_does_not_migrate_stale_fault_modal_to_outer", func(t *testing.T) {
		innerShowModal := NewState(true)
		innerBoom := NewState(false)
		outerStyleBoom := NewState(false)
		var retryInner func()
		var outerErr error
		innerRecoveredCount := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Column(
								ErrorBoundary(
									func(cx *Cx) Element {
										if innerBoom.Get(cx) {
											return Func(func(*Cx) Element { panic("inner-modal-boom") })
										}
										if innerShowModal.Get(cx) {
											return Column(
												Overlay(OverlaySpec{
													Modal:   true,
													Scrim:   true,
													Content: func(*Cx) Element { return Div().ID("inner-modal-body") },
												}),
												Div().ID("inner-modal-open"),
											)
										}
										innerRecoveredCount++
										return Div().ID("inner-recovered-no-modal")
									},
									func(_ error, retry func()) Element {
										// Guard against VerifyIncremental's Cold Oracle overwriting the live retry closure.
										if retryInner == nil {
											retryInner = retry
										}
										return Div().ID("inner-eb-fb")
									},
								).ID("inner-eb"),
								Func(func(cx *Cx) Element {
									el := Div().ID("outer-style-node")
									if outerStyleBoom.Get(cx) {
										el = el.Paint(PaintBindings{
											Style: func(FrameClock, *PaintStyleBuilder) { panic("outer-after-inner-retry") },
										})
									}
									return el
								}),
							)
						},
						func(_ error, _ func()) Element { return Div().ID("outer-eb-fb") },
					).ID("outer-eb").OnError(func(err error) { outerErr = err })
				},
			}).Style(vsBoxStyle(120, 50)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: trip inner-eb while its active modal overlay is live -> captures faultModal!
		hc.Run(func(any) { innerBoom.Set(true) })
		if retryInner == nil {
			t.Fatal("expected inner EB failed and captured retry callback")
		}
		tr := hc.liveTree()
		innerID, err := tr.lookupByID("inner-eb")
		if err != nil {
			t.Fatalf("lookup inner-eb: %v", err)
		}
		if b := tr.arena.resolve(innerID).boundaryCold(); b == nil || !b.failed || b.faultModal == nil {
			t.Fatalf("expected inner-eb failed with faultModal before retry, got %+v", b)
		}

		// Frame 3: retry inner-eb without any modal overlay (retains stale faultModal on inner-eb until commit
		// while recording inner-eb in localSt.recoveredFaultBoundaries) AND trigger outer-eb style panic!
		hc.Run(func(any) {
			hc.app.Batch(func() {
				innerShowModal.Set(false)
				innerBoom.Set(false)
				retryInner()
				outerStyleBoom.Set(true)
			})
		})
		if innerRecoveredCount == 0 {
			t.Fatal("expected inner-eb to actually rebuild its recovered body in Frame 3")
		}
		if outerErr == nil || !strings.Contains(outerErr.Error(), "outer-after-inner-retry") {
			t.Fatalf("expected outer-eb to catch style panic, got %v", outerErr)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental mismatch after inner retry + outer style panic: %v", err)
		}
		outerID, err := tr.lookupByID("outer-eb")
		if err != nil {
			t.Fatalf("lookup outer-eb: %v", err)
		}
		outerCold := tr.arena.resolve(outerID).boundaryCold()
		if outerCold == nil || !outerCold.failed {
			t.Fatalf("expected outer-eb failed, got %+v", outerCold)
		}
		if outerCold.faultModal != nil {
			t.Fatalf("outer-eb MUST NOT inherit stale faultModal from already-recovered inner-eb, got %+v", outerCold.faultModal)
		}

		// Directly exercise unionRecoveredFaultBoundaries with non-empty overlapping inputs.
		merged := unionRecoveredFaultBoundaries([]NodeID{10, 20}, []NodeID{20, 30})
		if len(merged) != 3 || merged[0] != 10 || merged[1] != 20 || merged[2] != 30 {
			t.Fatalf("unionRecoveredFaultBoundaries = %v, want [10 20 30]", merged)
		}
	})

	t.Run("p2_finalize_remaps_purged_ref_hosts_on_commit", func(t *testing.T) {
		prevRef := NewRef()
		outerBoom := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 40,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							boom := outerBoom.Get(vc)
							return ErrorBoundary(
								func(*Cx) Element {
									el := Div().ID("remap-trigger")
									if boom {
										el = el.Paint(PaintBindings{
											Style: func(FrameClock, *PaintStyleBuilder) { panic("remap-outer-boom") },
										})
									}
									return Column(
										el,
										ErrorBoundary(
											func(*Cx) Element { return Div().ID("dead-inner-body") },
											func(_ error, _ func()) Element { return Div().ID("dead-inner-fb") },
										).ID("dead-inner-eb"),
									)
								},
								func(_ error, _ func()) Element { return Div().ID("remap-outer-fb") },
							).ID("remap-outer-eb")
						},
					}).Style(vsBoxStyle(100, 40))
				},
			}),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		deadInnerID, err := tr.lookupByID("dead-inner-eb")
		if err != nil {
			t.Fatalf("lookup dead-inner-eb: %v", err)
		}
		outerID, err := tr.lookupByID("remap-outer-eb")
		if err != nil {
			t.Fatalf("lookup remap-outer-eb: %v", err)
		}
		outerNode := tr.arena.resolve(outerID)
		ovID := enclosingOverlayID(outerNode)

		// Exercise recoverSingleRowBoundaryInTx -> finalizeVirtualStage2LocalState remap on st.purgedRefHosts/NodeHosts.
		st := &presentRestartState{
			purgedRefHosts:  map[*Ref]purgedRefHost{prevRef: {hostOverlayID: ovID, hostBoundaryID: deadInnerID}},
			purgedNodeHosts: map[NodeID]purgedRefHost{NodeID(999): {hostOverlayID: ovID, hostBoundaryID: deadInnerID}},
		}
		localSt := newPhase1State(tr)
		localSt.baseCx = tr.baseCx()
		tx := &virtualContainerTx{localSt: localSt}
		if fbErr := hc.win.pipeline.recoverSingleRowBoundaryInTx(st, outerNode, errors.New("remap-outer-boom"), tx, faultModalCaptureCtx{}); fbErr != nil {
			t.Fatalf("recoverSingleRowBoundaryInTx failed: %v", fbErr)
		}
		// Global st MUST NOT be mutated before finalize commit.
		if st.purgedRefHosts[prevRef].hostBoundaryID != deadInnerID {
			t.Fatalf("st.purgedRefHosts mutated prematurely before commit: %+v", st.purgedRefHosts[prevRef])
		}
		if len(localSt.purgedHostRemaps) == 0 {
			t.Fatal("expected pending purgedHostRemaps recorded on phase1State")
		}
		dm := domainHandleMaps{
			frameGKs:      make(map[GlobalKey]NodeID),
			frameRefs:     make(map[*Ref]NodeID),
			frameOverflow: make(map[*OverflowState]NodeID),
			frameText:     make(map[*TextFieldState]NodeID),
			frameScroll:   make(map[*ScrollController]NodeID),
		}
		hc.win.pipeline.finalizeVirtualStage2LocalState(st, nil, dm, localSt)
		if got := st.purgedRefHosts[prevRef].hostBoundaryID; got != outerID {
			t.Fatalf("expected st.purgedRefHosts remapped to outerID=%d on commit, got %d", outerID, got)
		}
		if got := st.purgedNodeHosts[NodeID(999)].hostBoundaryID; got != outerID {
			t.Fatalf("expected st.purgedNodeHosts remapped to outerID=%d on commit, got %d", outerID, got)
		}
	})
}

func TestVirtualScrollRoute3IncrementalCrossContainerAndLeavingMigration(t *testing.T) {
	t.Run("shortcircuit_clean_vs_dirty_both_dfs_directions_no_visited_hosts", func(t *testing.T) {
		// Direction 1: C0 clean/shortCircuit holds Ref+GK; C1 (later) becomes dirty and claims same Ref -> C1 fails!
		ref1 := NewRef()
		c1Take := NewState(false)
		var c0Err, c1Err error
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								return Div().Ref(ref1).ID("dir1-c0-row")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("dir1-c0-fb") },
				).OnError(func(err error) { c0Err = err }),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if c1Take.Get(vc) {
									return Div().Ref(ref1).ID("dir1-c1-dup")
								}
								return Div().ID("dir1-c1-ok")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("dir1-c1-fb") },
				).OnError(func(err error) { c1Err = err }),
			),
			Width:                100,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc1.Close()

		// Mutate only row-level state -> main Round 0 incremental (!requireFullHandleAudit).
		hc1.Run(func(any) { c1Take.Set(true) })
		if c0Err != nil || !errors.Is(c1Err, errDuplicateRef) {
			t.Fatalf("direction 1: want c0Err=nil c1Err=errDuplicateRef, got c0=%v c1=%v", c0Err, c1Err)
		}

		// Direction 2: C0 (earlier) becomes dirty and claims GlobalKey held by clean C1 (later) ->
		// C0 < C1 marks C1 in forcedAuditHosts -> C0 wins, C1 fails!
		gk2 := NewGlobalKey()
		c0Take := NewState(false)
		var d2C0Err, d2C1Err error
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if c0Take.Get(vc) {
									return Div().GlobalKey(gk2).ID("dir2-c0-claim")
								}
								return Div().ID("dir2-c0-ok")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("dir2-c0-fb") },
				).OnError(func(err error) { d2C0Err = err }),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								return Div().GlobalKey(gk2).ID("dir2-c1-row")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("dir2-c1-fb") },
				).OnError(func(err error) { d2C1Err = err }),
			),
			Width:                100,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc2.Close()

		hc2.Run(func(any) { c0Take.Set(true) })
		if d2C0Err != nil || !errors.Is(d2C1Err, errDuplicateGlobalKey) {
			t.Fatalf("direction 2: want d2C0Err=nil d2C1Err=errDuplicateGlobalKey, got c0=%v c1=%v", d2C0Err, d2C1Err)
		}
		if _, err := hc2.Inspect("dir2-c0-claim"); err != nil {
			t.Fatalf("expected earlier C0 preserved after taking gk2: %v", err)
		}
		if _, err := hc2.Inspect("dir2-c1-fb"); err != nil {
			t.Fatalf("expected later C1 fallback rendered: %v", err)
		}

		// Direction 3: shortCircuit C1 (marked dirtyPostLayout so attempt==0 hits shortCircuit!)
		// is force-audited after C0 claims its OverflowState / TextFieldState / ScrollController!
		for _, kind := range []string{"overflow", "text", "scroll"} {
			t.Run("shortcircuit_forced_audit_"+kind, func(t *testing.T) {
				ovf := NewOverflowState()
				txt := NewTextFieldState("sc-txt")
				ctrl := NewScrollController()
				c1Scroll := NewScrollController()
				c0Claim := NewState(false)
				var scC0Err, scC1Err error

				makeHandleEl := func(id string) Element {
					switch kind {
					case "overflow":
						return OverflowRow(OverflowRowSpec{State: ovf}).Style(vsBoxStyle(40, 10)).ID(id)
					case "text":
						return EditableText(EditableTextSpec{State: txt}).Style(vsBoxStyle(40, 10)).ID(id)
					default:
						return ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl, Child: Div()}).Style(vsBoxStyle(40, 10)).ID(id)
					}
				}

				hc3 := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 20,
									BuildItem: func(vc *VirtualScrollContext, _ int) Element {
										if c0Claim.Get(vc) {
											return makeHandleEl("sc-c0-claim")
										}
										return Div().ID("sc-c0-idle")
									},
								}).Style(vsBoxStyle(80, 20))
							},
							func(_ error, _ func()) Element { return Div().ID("sc-c0-fb") },
						).OnError(func(err error) { scC0Err = err }),
						ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									Controller: c1Scroll,
									ItemCount:  5,
									ItemExtent: 40,
									BuildItem: func(_ *VirtualScrollContext, idx int) Element {
										if idx == 0 {
											return makeHandleEl("sc-c1-owner")
										}
										return Div().ID("sc-c1-r-" + strconv.Itoa(idx))
									},
								}).Style(vsBoxStyle(80, 40))
							},
							func(_ error, _ func()) Element { return Div().ID("sc-c1-fb") },
						).OnError(func(err error) { scC1Err = err }),
					),
					Width:                100,
					Height:               80,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc3.Close()

				// Trigger C0 dirty claim + mark C1 dirtyPostLayout with identical offset so C1 enters
				// attempt==0 shortCircuit while forcedAuditHosts[C1.id] == true!
				hc3.Run(func(any) {
					tr3 := hc3.liveTree()
					if c1Node := tr3.arena.resolve(tr3.scrollControllers[c1Scroll]); c1Node != nil {
						tr3.markDirty(c1Node, dirtyPostLayout)
					}
					c0Claim.Set(true)
				})
				if scC0Err != nil || scC1Err == nil {
					t.Fatalf("%s: want scC0Err=nil scC1Err!=nil on shortCircuit forced audit, got c0=%v c1=%v", kind, scC0Err, scC1Err)
				}
				if _, err := hc3.Inspect("sc-c1-fb"); err != nil {
					t.Fatalf("%s: expected sc-c1-fb rendered: %v", kind, err)
				}
			})
		}
	})

	t.Run("same_container_leaving_row_globalkey_migration_matches_oracle", func(t *testing.T) {
		gkLeave := NewGlobalKey()
		ctrl := NewScrollController()
		migrated := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ItemCount:  10,
				ItemExtent: 30,
				Overscan:   0,
				BuildItem: func(vc *VirtualScrollContext, index int) Element {
					if migrated.Get(vc) {
						if index == 2 {
							return Div(Text("migrated-here")).GlobalKey(gkLeave).ID("gk-migrated-row2")
						}
						return Div().ID("row-" + strconv.Itoa(index))
					}
					if index == 0 {
						return Div(Text("initial-here")).GlobalKey(gkLeave).ID("gk-initial-row0")
					}
					return Div().ID("row-" + strconv.Itoa(index))
				},
			}).Style(vsBoxStyle(100, 60)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Scroll down so row 0 becomes a leavingRow while row 2 enters and claims gkLeave!
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			hc.app.Batch(func() {
				ctrl.ScrollTo(cx, Point{Y: 60}, ScrollOptions{})
				migrated.Set(true)
			})
		})
		if _, err := hc.Inspect("gk-migrated-row2"); err != nil {
			t.Fatalf("expected GlobalKey migrated cleanly from leavingRow 0 to entering row 2: %v", err)
		}
	})
}

func TestVirtualScrollRoute3PostGateBRetryOverlayAndBudget(t *testing.T) {
	t.Run("overlay_domain_post_gate_b_retry_strips_handles_without_self_conflict", func(t *testing.T) {
		gkOv := NewGlobalKey()
		refOv := NewRef()
		ovfOv := NewOverflowState()
		txtOv := NewTextFieldState("ov-retry")
		ctrlOv := NewScrollController()
		src := NewState(0)
		roSeen := 0
		writableHit := false
		comp := NewComputed(func(rc ReadContext) int {
			v := src.Get(rc)
			if v > 0 {
				if IsVerifyReadOnly(rc) && !writableHit {
					roSeen++
					return 0
				}
				writableHit = true
			}
			return v
		})
		var ovErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 4, Y: 4},
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 60,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									v := comp.Get(vc)
									return Column(
										Div(Text(strconv.Itoa(v))).GlobalKey(gkOv).Ref(refOv).ID("ov-retry-row-"+strconv.Itoa(v)),
										OverflowRow(OverflowRowSpec{State: ovfOv}).Style(vsBoxStyle(40, 10)),
										EditableText(EditableTextSpec{State: txtOv}).Style(vsBoxStyle(40, 10)),
										ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlOv, Child: Div()}).Style(vsBoxStyle(40, 10)),
										VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 10,
											BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
										}).Style(vsBoxStyle(40, 10)),
									)
								},
							}).Style(vsBoxStyle(80, 60))
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("ov-retry-fb") },
			).OnError(func(err error) { ovErr = err }),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { src.Set(1) })
		if ovErr != nil {
			t.Fatalf("overlay Gate B retry must not self-conflict on handles: %v", ovErr)
		}
		if roSeen == 0 || !writableHit {
			t.Fatalf("expected genuine Overlay Gate B retry (roSeen=%d, writableHit=%v)", roSeen, writableHit)
		}
		if _, err := hc.Inspect("ov-retry-row-1"); err != nil {
			t.Fatalf("expected updated row after Overlay Gate B retry: %v", err)
		}
	})
}

func TestVirtualScrollRoute3OverlayRound2NestedScrollAndChildOverlayReadiness(t *testing.T) {
	innerCtrl := NewScrollController()
	outerCtrl := NewScrollController()
	outerRef := NewRef()
	childOvRef := NewRef()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Overlay(OverlaySpec{
			Position: &Point{X: 2, Y: 2},
			Content: func(*Cx) Element {
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						Controller: outerCtrl,
						ItemCount:  4,
						ItemExtent: 40,
						Overscan:   0,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 2 {
								// Row 2 mounts a nested VirtualScroll bound to innerCtrl when scrolled into view!
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									Controller: innerCtrl,
									ItemCount:  20,
									ItemExtent: 20,
									BuildItem: func(_ *VirtualScrollContext, ni int) Element {
										return Div().ID("nested-ov-row-" + strconv.Itoa(ni))
									},
								}).ID("nested-ov-vs").Style(vsBoxStyle(80, 40))
							}
							return Div().ID("outer-ov-row-" + strconv.Itoa(index))
						},
					}).Ref(outerRef).ID("top-ov-vs").Style(vsBoxStyle(100, 40)),
					Overlay(OverlaySpec{
						Position: &Point{X: 12, Y: 12},
						Content:  func(*Cx) Element { return Div().Ref(childOvRef).ID("child-ov-body") },
					}),
				)
			},
		}),
		Width:                160,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	// Verify child overlay is mounted and ready.
	if _, err := hc.Inspect("child-ov-body"); err != nil {
		t.Fatalf("expected child overlay mounted: %v", err)
	}

	// Issue outer scroll to reveal row 2 (mounting nested-ov-vs in Round 0) AND
	// inner scroll targeting nested-ov-vs (consumed in Round 1 Step A via s.ovPendingScrollControllers)!
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		hc.app.Batch(func() {
			outerCtrl.ScrollTo(cx, Point{Y: 80}, ScrollOptions{})
			innerCtrl.ScrollTo(cx, Point{Y: 60}, ScrollOptions{})
		})
	})

	if got := innerCtrl.Offset().Y; got != 60 {
		t.Fatalf("expected D4477 nested overlay scroll offset Y=60 in Round 1, got %v", got)
	}
	if _, err := hc.Inspect("nested-ov-row-3"); err != nil {
		t.Fatalf("expected nested-ov-row-3 mounted after Round 1 scroll: %v", err)
	}
	if !outerRef.NodeID().Valid() || !childOvRef.NodeID().Valid() {
		t.Fatalf("expected top-level VS ref (%d) and child overlay ref (%d) preserved", outerRef.NodeID(), childOvRef.NodeID())
	}

	// White-box verification of purgeDomainVirtualRowsFromOverlayMaps:
	// preserves top-level VS host handles, does not penetrate child overlay children,
	// and does NOT clear child overlay placedReady/ovProcessed/cleanVerified!
	tr := hc.liveTree()
	if len(tr.overlays) < 2 {
		t.Fatalf("expected at least 2 overlays (parent + child), got %d", len(tr.overlays))
	}
	parentOv := tr.arena.resolve(tr.overlays[0])
	childOv := tr.arena.resolve(tr.overlays[1])
	topVSID := outerRef.NodeID()
	childBodyID := childOvRef.NodeID()
	rowNode := tr.arena.resolve(topVSID).virtualCold().mountedRows[0].nodeID
	rowNodePtr := tr.arena.resolve(rowNode)
	rowDummyRef := NewRef()
	rowNodePtr.ensureCold().ref = rowDummyRef
	// Also test a child Overlay host INSIDE the mounted row:
	// purgeVirtualRowSubtreeFromDomainMaps clears the host's own handle, stops (does NOT penetrate children),
	// and does NOT clear placedReady/ovProcessed/cleanVerified!
	inRowOvHost := tr.arena.alloc()
	inRowOvHost.kind = kindOverlay
	inRowOvHost.parentPtr = rowNodePtr
	inRowOvHostRef := NewRef()
	inRowOvHost.ensureCold().ref = inRowOvHostRef
	inRowOvChild := tr.arena.alloc()
	inRowOvChild.kind = kindDiv
	inRowOvChild.parentPtr = inRowOvHost
	inRowOvChildRef := NewRef()
	inRowOvChild.ensureCold().ref = inRowOvChildRef
	inRowOvHost.children = []*RenderNode{inRowOvChild}
	rowNodePtr.children = append(rowNodePtr.children, inRowOvHost)

	s := &overlayScratch{}
	s.ensureMaps()
	s.frameRefs[outerRef] = topVSID
	s.frameRefs[childOvRef] = childBodyID
	s.frameRefs[rowDummyRef] = rowNode
	s.ovPendingRefs[rowDummyRef] = rowNode
	s.frameRefs[inRowOvHostRef] = inRowOvHost.id
	s.frameRefs[inRowOvChildRef] = inRowOvChild.id
	s.placedReady[childOv.id] = struct{}{}
	s.ovProcessed[childOv.id] = struct{}{}
	s.cleanVerified[childOv.id] = struct{}{}
	s.placedReady[inRowOvHost.id] = struct{}{}
	s.ovProcessed[inRowOvHost.id] = struct{}{}
	s.cleanVerified[inRowOvHost.id] = struct{}{}

	hc.win.pipeline.purgeDomainVirtualRowsFromOverlayMaps(parentOv, s)
	rowNodePtr.cold.ref = nil
	rowNodePtr.children = rowNodePtr.children[:len(rowNodePtr.children)-1]
	inRowOvHost.children = nil
	markNodeDead(tr, inRowOvChild)
	markNodeDead(tr, inRowOvHost)

	if _, ok := s.frameRefs[rowDummyRef]; ok {
		t.Fatal("expected mounted row ref purged from s.frameRefs")
	}
	if _, ok := s.ovPendingRefs[rowDummyRef]; ok {
		t.Fatal("expected mounted row ref purged from s.ovPendingRefs")
	}
	if _, ok := s.frameRefs[inRowOvHostRef]; ok {
		t.Fatal("expected in-row child overlay host's own handle purged from s.frameRefs")
	}
	if s.frameRefs[inRowOvChildRef] != inRowOvChild.id {
		t.Fatal("in-row child overlay's children must NOT be penetrated or purged")
	}
	if _, ok := s.placedReady[inRowOvHost.id]; !ok {
		t.Fatal("in-row child overlay placedReady must NOT be cleared")
	}
	if _, ok := s.ovProcessed[inRowOvHost.id]; !ok {
		t.Fatal("in-row child overlay ovProcessed must NOT be cleared")
	}
	if _, ok := s.cleanVerified[inRowOvHost.id]; !ok {
		t.Fatal("in-row child overlay cleanVerified must NOT be cleared")
	}
	if s.frameRefs[outerRef] != topVSID {
		t.Fatal("top-level VS host handle must NOT be purged by purgeDomainVirtualRowsFromOverlayMaps")
	}
	if s.frameRefs[childOvRef] != childBodyID {
		t.Fatal("child overlay content handle must NOT be penetrated or purged")
	}
	if _, ok := s.placedReady[childOv.id]; !ok {
		t.Fatal("child overlay placedReady must NOT be cleared")
	}
	if _, ok := s.ovProcessed[childOv.id]; !ok {
		t.Fatal("child overlay ovProcessed must NOT be cleared")
	}
	if _, ok := s.cleanVerified[childOv.id]; !ok {
		t.Fatal("child overlay cleanVerified must NOT be cleared")
	}
}

func TestVirtualScrollRoute3DeepCmdAppliedAndDepth18Settle(t *testing.T) {
	t.Run("deep_clean_cmd_applied_reaches_step_b_via_forced_audit_ancestors", func(t *testing.T) {
		deepCtrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:          ScrollAxisVertical,
						Controller:    deepCtrl,
						StickToBottom: true,
						ItemCount:     5,
						ItemExtent:    20,
						BuildItem: func(_ *VirtualScrollContext, i int) Element {
							return Div().ID("deep-cmd-row-" + strconv.Itoa(i))
						},
					}).ID("deep-cmd-vs").Style(vsBoxStyle(80, 40))
				},
			}).ID("outer-cmd-vs").Style(vsBoxStyle(100, 40)),
			Width:                120,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Both outer and deep VS are completely clean; ScrollTo(0) clamps to same offset (no dirtyPostLayout set),
		// yet cmdAppliedNodes records deep-cmd-vs and Step A writes forcedAuditAncestors so Step B visits it cleanly.
		hc.Run(func(any) {
			deepCtrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{Y: 0}, ScrollOptions{})
		})
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected settled after deep cmdApplied pass")
		}
		// Now issue real scroll offset change on clean nested VS.
		hc.Run(func(any) {
			deepCtrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{Y: 40}, ScrollOptions{})
		})
		if got := deepCtrl.Offset().Y; got != 40 {
			t.Fatalf("expected deep nested VS scrolled to 40, got %v", got)
		}
	})

	t.Run("depth_18_clean_depth_16_wrapping_dirty_depth_17_settles_cleanly", func(t *testing.T) {
		deepTick := NewState(0)
		var buildLevel func(depth int) Element
		buildLevel = func(depth int) Element {
			if depth == 17 {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 10,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						_ = deepTick.Get(vc)
						return Div().ID("depth-17-leaf")
					},
				}).ID("vs-depth-17").Style(vsBoxStyle(20, 10))
			}
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 10,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return buildLevel(depth + 1)
				},
			}).ID("vs-depth-" + strconv.Itoa(depth)).Style(vsBoxStyle(20, 10))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 buildLevel(0),
			Width:                40,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Initial settle.
		hc.Settle()

		// Artificially construct a depth-17 dirty node under depth-16 (which is clean itself,
		// holding only subDirtyPostLayout) and verify depth >= 16 clears subDirtyPostLayout and settles!
		tr := hc.liveTree()
		d16ID, err := tr.lookupByID("vs-depth-16")
		if err != nil {
			t.Fatalf("lookup vs-depth-16: %v", err)
		}
		d16Node := tr.arena.resolve(d16ID)
		// Attach a synthetic depth-17 VS child inside d16Node and mark ONLY depth-17 dirtyPostLayout.
		d17Node := tr.arena.alloc()
		d17Node.kind = kindVirtualScroll
		d17Node.parentPtr = d16Node
		d17Node.ensureScrollCold()
		d17Node.ensureVirtualCold()
		d16Node.children = append(d16Node.children, d17Node)
		tr.virtualScrollCount++
		d16Node.dirty &^= dirtyPostLayout
		tr.markDirty(d17Node, dirtyPostLayout)
		if d16Node.dirty&subDirtyPostLayout == 0 {
			t.Fatal("expected d16Node to have subDirtyPostLayout bubbled from depth-17")
		}
		var settleErr error
		hc.app.onError = func(err error) { settleErr = err }
		hc.Settle()
		if settleErr != nil {
			t.Fatalf("expected depth-18 clean depth-16 wrapping dirty depth-17 to settle cleanly without ErrDidNotSettle: %v", settleErr)
		}
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected hasUnsettledFrameWork() == false after depth-18 settle")
		}
		if d16Node.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 || d17Node.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			t.Fatalf("expected depth >= 16 dirty bits cleared: d16=%#x d17=%#x", d16Node.dirty, d17Node.dirty)
		}
		// Clean up synthetic node before Close.
		// Also test auditSubtreeHandlesReadOnly with penetrateNestedVirtual=true and incAudit!=nil!
		d17Row := tr.arena.alloc()
		d17Row.kind = kindDiv
		d17Row.parentPtr = d17Node
		d17Row.ensureCold().ref = NewRef()
		d17Node.children = []*RenderNode{d17Row}
		d16Node.virtualCold().mountedRows = []virtualRowEntry{{index: 0, rowKind: vRowInt, nodeID: d17Node.id}}
		penPass := vsDFSPassState{scopeRoot: tr.rootNode(), requireFullHandleAudit: false}
		if hc.win.pipeline.auditContainerReadOnlyAndCommit(&presentRestartState{}, nil, &penPass, d16Node, true) {
			t.Fatal("penetrating read-only audit on clean nested synthetic node should not trigger restart")
		}
		hc.win.pipeline.postLayoutScratch.resetDomain()
		d16Node.virtualCold().mountedRows = nil
		d17Node.children = nil
		markNodeDead(tr, d17Row)
		d16Node.children = nil
		markNodeDead(tr, d17Node)
	})

	t.Run("budget_truncated_depth_lt_16_does_not_starve_nested_vs", func(t *testing.T) {
		tick := NewState(0)
		nestedBuilds := 0
		sibs := make([]Element, 257)
		for i := range 257 {
			idx := i
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = tick.Get(vc)
					if idx == 256 {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 4,
							BuildItem: func(nvc *VirtualScrollContext, _ int) Element {
								_ = tick.Get(nvc)
								if !IsVerifyReadOnly(nvc) {
									nestedBuilds++
								}
								return Div().ID("trunc-nested-256")
							},
						}).Style(vsBoxStyle(20, 4))
					}
					return Div()
				},
			}).Style(vsBoxStyle(30, 4))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Column(sibs...),
			Width:                40,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()
		before := nestedBuilds
		hc.Run(func(any) { tick.Set(1) })
		hc.Settle()
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected budget-truncated container + nested VS settled")
		}
		if nestedBuilds <= before {
			t.Fatalf("nested VS inside budget-truncated #256 starved: %d -> %d", before, nestedBuilds)
		}
	})
}

func TestVirtualScrollRoute3DiagnosticsRestartNoSwallowAndOnErrorPanic(t *testing.T) {
	t.Run("surviving_c0_duplicate_item_key_not_swallowed_after_c1_restart", func(t *testing.T) {
		app := NewApp()
		var diags []error
		app.onError = func(err error) { diags = append(diags, err) }

		phase := NewState(0)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				ph := phase.Get(cx)
				c0Count := 1
				if ph > 0 {
					c0Count = 2
				}
				return Column(
					// C0 lives OUTSIDE EB(C1) so C0 survives when C1 triggers needMainRestart!
					// On ph=1, C0 expands 1->2 with duplicate ItemKey (row 1 becomes vRowTempIdx, specDirty->false),
					// then C1 panics -> needMainRestart reverts C0.diagSig.duplicateItemKey=false and marks dirtyPostLayout.
					// On restart Pass 2, C0 has specDirty==false and same indices [0,1], exercising N-P1-2 guards!
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  c0Count,
						ItemExtent: 20,
						ItemKey: func(_ int) string {
							return "dup-key"
						},
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div().ID("c0-dk-" + strconv.Itoa(index))
						},
					}).ID("c0-dk").Style(vsBoxStyle(80, 40)),
					ErrorBoundary(
						func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									if phase.Get(vc) == 1 {
										panic("c1-restart-boom")
									}
									return Div().ID("c1-dk-ok")
								},
							}).Style(vsBoxStyle(80, 20))
						},
						func(_ error, _ func()) Element { return Div().ID("c1-dk-fb") },
					),
				)
			}),
			Width:                100,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		diags = nil
		hc.Run(func(any) { phase.Set(1) })
		dupCount := 0
		for _, err := range diags {
			if errors.Is(err, errVirtualScrollDuplicateItemKey) {
				dupCount++
			}
		}
		if dupCount != 1 {
			t.Fatalf("expected surviving C0 to emit duplicateItemKey exactly once after C1 restart (no short-circuit swallow), got %d (diags=%v)", dupCount, diags)
		}
		// Verify C0 row 1 actually holds vRowTempIdx and diagSig.duplicateItemKey == true.
		tr := hc.liveTree()
		c0ID, _ := tr.lookupByID("c0-dk")
		vc0 := tr.arena.resolve(c0ID).virtualCold()
		if !vc0.diagSig.duplicateItemKey || !mountedRowsHaveTempIdx(vc0.mountedRows) {
			t.Fatalf("expected C0 diagSig.duplicateItemKey=true and vRowTempIdx mounted, got sig=%+v rows=%+v", vc0.diagSig, vc0.mountedRows)
		}
	})

	t.Run("eb_common_unmounting_c0_drops_ghost_diagnostic", func(t *testing.T) {
		app := NewApp()
		var diags []error
		app.onError = func(err error) { diags = append(diags, err) }

		trip := NewState(false)
		c0ItemKeyCalls := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					trp := trip.Get(cx)
					cnt := 1
					if trp {
						cnt = 2
					}
					return Column(
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  cnt,
							ItemExtent: 20,
							ItemKey: func(_ int) string {
								c0ItemKeyCalls++
								return "ghost-dup"
							},
							BuildItem: func(_ *VirtualScrollContext, index int) Element {
								return Div().ID("ghost-c0-" + strconv.Itoa(index))
							},
						}).Style(vsBoxStyle(80, 40)),
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if trip.Get(vc) {
									panic("c1-common-boom")
								}
								return Div().ID("ghost-c1-ok")
							},
						}).Style(vsBoxStyle(80, 20)),
					)
				},
				func(_ error, _ func()) Element { return Div().ID("common-eb-fb") },
			),
			Width:                100,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		diags = nil
		callsBefore := c0ItemKeyCalls
		hc.Run(func(any) { trip.Set(true) })
		if c0ItemKeyCalls <= callsBefore {
			t.Fatal("expected C0 to genuinely evaluate duplicate ItemKey before C1 triggered EB_common")
		}
		for _, err := range diags {
			if errors.Is(err, errVirtualScrollDuplicateItemKey) {
				t.Fatalf("unmounted C0 under EB_common must NOT emit ghost diagnostic, got %v", diags)
			}
		}
		if _, err := hc.Inspect("common-eb-fb"); err != nil {
			t.Fatalf("expected common-eb-fb rendered: %v", err)
		}
	})

	t.Run("app_on_error_panic_during_flush_does_not_revert_diag_sig", func(t *testing.T) {
		app := NewApp()
		panicOnDiag := false
		app.onError = func(err error) {
			if panicOnDiag && errors.Is(err, errVirtualScrollDuplicateItemKey) {
				panic("app-onerror-boom")
			}
		}
		dup := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				cnt := 1
				if dup.Get(cx) {
					cnt = 2
				}
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  cnt,
					ItemExtent: 20,
					ItemKey:    func(_ int) string { return "same" },
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						return Div().ID("oe-row-" + strconv.Itoa(index))
					},
				}).ID("vs-onerror-panic").Style(vsBoxStyle(80, 40))
			}),
			Width:                100,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		panicOnDiag = true
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Run(func(any) { dup.Set(true) })
		}()
		if caught != "app-onerror-boom" {
			t.Fatalf("expected App.OnError panic propagated, got %v", caught)
		}
		// Because flushSurvivingPostLayoutDiagnostics snapshotted and cleared pendingDiagSigUndo
		// BEFORE calling App.OnError, vc.diagSig.duplicateItemKey MUST remain true (not reverted)!
		tr := hc.liveTree()
		vsID, err := tr.lookupByID("vs-onerror-panic")
		if err != nil {
			t.Fatalf("lookup vs-onerror-panic: %v", err)
		}
		if !tr.arena.resolve(vsID).virtualCold().diagSig.duplicateItemKey {
			t.Fatal("App.OnError panic must NOT revert vc.diagSig.duplicateItemKey")
		}
	})

	t.Run("overlay_fast_path_rejects_shortcircuit_for_reverted_duplicate_item_key_temp_idx", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 2, Y: 2},
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 20,
						ItemKey:    func(_ int) string { return "ov-dup" },
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div().ID("ov-fp-dup-" + strconv.Itoa(index))
						},
					}).ID("ov-vs-dup").Style(vsBoxStyle(80, 40))
				},
			}),
			Width:                100,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		vsID, err := tr.lookupByID("ov-vs-dup")
		if err != nil {
			t.Fatalf("lookup ov-vs-dup: %v", err)
		}
		vsNode := tr.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		if !mountedRowsHaveTempIdx(vc.mountedRows) {
			t.Fatal("expected vRowTempIdx mounted in Overlay VirtualScroll")
		}
		// Simulate reverted diagSig.duplicateItemKey -> Overlay fast-path MUST reject short-circuit!
		vc.diagSig.duplicateItemKey = false
		if hc.win.pipeline.canShortCircuitSingleOverlayVirtualScroll(vsNode, 1) {
			t.Fatal("Overlay fast-path must NOT short-circuit when vRowTempIdx exists with !diagSig.duplicateItemKey")
		}
	})

	t.Run("r_p1_1_sibling_unwind_preserves_committed_c0_on_error", func(t *testing.T) {
		trip := NewState(false)
		c0OnErrorCount := 0
		c1Panic := true

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				// C0 commits an in-row EB recovery and queues its OnError callback in domain scratch.
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						trp := trip.Get(vc)
						return ErrorBoundary(
							func(*Cx) Element {
								if trp {
									return Func(func(*Cx) Element { panic("c0-committed-eb-boom") })
								}
								return Div().ID("r-p1-1-c0-ok")
							},
							func(_ error, _ func()) Element { return Div().ID("r-p1-1-c0-fb") },
						).OnError(func(error) { c0OnErrorCount++ })
					},
				}).Style(vsBoxStyle(80, 20)),
				// C1 has NO enclosing ErrorBoundary -> panics and unwinds the domain abnormally!
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if trip.Get(vc) && c1Panic {
							return Func(func(*Cx) Element { panic("c1-unhandled-unwind") })
						}
						return Div().ID("r-p1-1-c1-ok")
					},
				}).Style(vsBoxStyle(80, 20)),
			),
			Width:                100,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		var unwound any
		func() {
			defer func() { unwound = recover() }()
			hc.Run(func(any) { trip.Set(true) })
		}()
		if unwound == nil || !strings.Contains(recoveredToError(unwound).Error(), "c1-unhandled-unwind") {
			t.Fatalf("expected unhandled C1 panic unwind, got %v", unwound)
		}
		// Abnormal defer MUST have flushed surviving committed C0's OnError into p.lifecycle.pendingOnError!
		if len(hc.win.pipeline.lifecycle.pendingOnError) != 1 {
			t.Fatalf("expected committed C0 OnError preserved in lifecycle.pendingOnError after C1 unwind, got len=%d",
				len(hc.win.pipeline.lifecycle.pendingOnError))
		}
		// Next clean frame drains C0's OnError exactly once without double-firing.
		c1Panic = false
		hc.Frame()
		if c0OnErrorCount != 1 {
			t.Fatalf("expected committed C0 OnError fired exactly once after recovery frame, got %d", c0OnErrorCount)
		}
	})
}

func TestVirtualScrollRoute3BudgetShortCircuitAnd512ZeroBuildItem(t *testing.T) {
	t.Run("256_shortcircuit_plus_257th_real_dirty_not_truncated", func(t *testing.T) {
		app := NewApp()
		var diags []error
		app.onError = func(err error) { diags = append(diags, err) }

		dirtyLast := NewState(0)
		lastBuilt := 0
		sibs := make([]Element, 257)
		for i := range 257 {
			idx := i
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if idx == 256 {
						v := dirtyLast.Get(vc)
						if !IsVerifyReadOnly(vc) {
							lastBuilt = v
						}
						return Div(Text(strconv.Itoa(v))).ID("sc256-real-257")
					}
					return Div()
				},
			}).ID("sc-vs-" + strconv.Itoa(idx)).Style(vsBoxStyle(30, 4))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:                  app,
			Root:                 Column(sibs...),
			Width:                40,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()

		diags = nil
		// Mark all first 256 containers dirtyPostLayout (they have unchanged window/state -> shortCircuit!)
		// AND make container #257 genuinely dirty -> must converge in 1 frame with zero truncation!
		hc.Run(func(any) {
			tr := hc.liveTree()
			for i := range 256 {
				if id, err := tr.lookupByID("sc-vs-" + strconv.Itoa(i)); err == nil {
					if n := tr.arena.resolve(id); n != nil {
						tr.markDirty(n, dirtyPostLayout)
					}
				}
			}
			dirtyLast.Set(42)
		})
		if lastBuilt != 42 {
			t.Fatalf("expected 257th real dirty container built in same frame after 256 short-circuits, got lastBuilt=%d", lastBuilt)
		}
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected settled in 1 frame without false 256 truncation")
		}
		for _, err := range diags {
			if errors.Is(err, errVirtualScrollNestBudgetExceeded) {
				t.Fatalf("256 short-circuit containers must NOT consume 256 budget or emit nestBudgetExceeded: %v", diags)
			}
		}
	})

	t.Run("512_budget_exceeded_zero_build_item_invocations", func(t *testing.T) {
		tick := NewState(0)
		build513Calls := 0
		makeBatch := func(n int) Element {
			kids := make([]Element, n)
			for i := range n {
				kids[i] = VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						_ = tick.Get(vc)
						return Div()
					},
				}).Style(vsBoxStyle(10, 4))
			}
			return Column(kids...)
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				makeBatch(256),
				Overlay(OverlaySpec{
					Position: &Point{X: 1, Y: 1},
					Content:  func(*Cx) Element { return makeBatch(256) },
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 2, Y: 2},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 10,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								_ = tick.Get(vc)
								if !IsVerifyReadOnly(vc) {
									build513Calls++
								}
								return Div().ID("vs-513-row")
							},
						}).Style(vsBoxStyle(20, 10))
					},
				}),
			),
			Width:                40,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Settle()

		callsBefore := build513Calls
		hc.Run(func(any) { tick.Set(1) })
		// Container #513 hit 512 frameStage2Count cap BEFORE buildSingleContainerStage1PhaseA -> 0 BuildItem calls!
		if build513Calls != callsBefore {
			t.Fatalf("expected 0 BuildItem calls on 512-truncated #513 container, got %d -> %d", callsBefore, build513Calls)
		}
		if !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected unsettled frame work for deferred #513 container")
		}
		// Next frame converges #513 cleanly.
		hc.Frame()
		if build513Calls != callsBefore+1 {
			t.Fatalf("expected #513 container built on next frame, got %d -> %d", callsBefore, build513Calls)
		}
	})
}

func TestVirtualScrollRoute3Perf4HiDPIAndHiddenRows(t *testing.T) {
	t.Run("hidpi_fractional_extent_steady_reuse_zero_extra_layout_and_oracle_parity", func(t *testing.T) {
		row0Tick := NewState(0)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  20,
				ItemExtent: 33.3,
				Overscan:   1,
				BuildItem: func(vc *VirtualScrollContext, index int) Element {
					if index == 0 {
						return Div(Text(strconv.Itoa(row0Tick.Get(vc)))).ID("hidpi-row-0")
					}
					return Div(Text("static-" + strconv.Itoa(index))).ID("hidpi-row-" + strconv.Itoa(index))
				},
			}).ID("vs-hidpi").Style(vsBoxStyle(120, 100)),
			Width:                140,
			Height:               120,
			Scale:                1.5,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Prime.
		hc.Frame()
		tr := hc.liveTree()
		vsID, err := tr.lookupByID("vs-hidpi")
		if err != nil {
			t.Fatalf("lookup vs-hidpi: %v", err)
		}
		vc := tr.arena.resolve(vsID).virtualCold()
		if len(vc.mountedRows) < 3 {
			t.Fatalf("expected at least 3 mounted rows, got %d", len(vc.mountedRows))
		}
		for i, e := range vc.mountedRows {
			if !e.hasLayoutBox || e.lastLayoutH != 33.3 {
				t.Fatalf("row %d expected hasLayoutBox=true lastLayoutH=33.3, got %+v", i, e)
			}
		}

		// Record layoutIDs / counters while updating ONLY row 0 (rows 1..N are vBuildReuse at fractional HiDPI!).
		row1Node := tr.arena.resolve(vc.mountedRows[1].nodeID)
		row1BeforeBounds := row1Node.bounds
		hc.Run(func(any) { row0Tick.Set(1) })
		if row1Node.bounds != row1BeforeBounds {
			t.Fatalf("reused row1 bounds shifted unexpectedly: %+v -> %+v", row1BeforeBounds, row1Node.bounds)
		}
		// Pure sub-row wheel scroll at Scale 1.5 with ItemExtent 33.3 must perform 0 layouts.
		beforeLayouts := hc.Counters().Layouts
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 3})
		hc.Frame()
		if hc.Counters().Layouts != beforeLayouts {
			t.Fatalf("HiDPI fractional sub-row scroll triggered Layouts: %d -> %d", beforeLayouts, hc.Counters().Layouts)
		}
	})

	t.Run("hidden_row_toggle_and_steady_reuse_zeros_layout_box_matching_oracle", func(t *testing.T) {
		hideRow1 := NewState(false)
		row0Tick := NewState(0)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  3,
				ItemExtent: 33.3,
				BuildItem: func(vc *VirtualScrollContext, index int) Element {
					if index == 0 {
						return Div(Text(strconv.Itoa(row0Tick.Get(vc)))).ID("vis-row-0")
					}
					if index == 1 {
						st := NewStyle().Hidden(hideRow1.Get(vc)).Build()
						return Div().Style(st).ID("toggle-hidden-row-1")
					}
					return Div().ID("vis-row-2")
				},
			}).ID("vs-hidden-rows").Style(vsBoxStyle(100, 100)),
			Width:                120,
			Height:               120,
			Scale:                1.5,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Hide row 1 -> hasLayoutBox=false and all 4 float32s == 0 (verified against Cold Oracle).
		hc.Run(func(any) { hideRow1.Set(true) })
		tr := hc.liveTree()
		vsID, _ := tr.lookupByID("vs-hidden-rows")
		e1 := tr.arena.resolve(vsID).virtualCold().mountedRows[1]
		if e1.hasLayoutBox || e1.lastLayoutW != 0 || e1.lastLayoutH != 0 || e1.lastPlacedX != 0 || e1.lastPlacedY != 0 {
			t.Fatalf("hidden row must clear hasLayoutBox and all 4 floats, got %+v", e1)
		}

		// Update row 0 while row 1 remains hidden (vBuildReuse on hidden row!) -> stays zeroed, Oracle parity.
		hc.Run(func(any) { row0Tick.Set(1) })
		e1 = tr.arena.resolve(vsID).virtualCold().mountedRows[1]
		if e1.hasLayoutBox || e1.lastLayoutW != 0 || e1.lastLayoutH != 0 || e1.lastPlacedX != 0 || e1.lastPlacedY != 0 {
			t.Fatalf("steady reused hidden row must keep zeroed layoutBox, got %+v", e1)
		}

		// Show row 1 again -> restores hasLayoutBox=true and logical dims.
		hc.Run(func(any) { hideRow1.Set(false) })
		e1 = tr.arena.resolve(vsID).virtualCold().mountedRows[1]
		if !e1.hasLayoutBox || e1.lastLayoutH != 33.3 {
			t.Fatalf("re-shown row expected hasLayoutBox=true lastLayoutH=33.3, got %+v", e1)
		}
	})
}

func TestVirtualScrollRoute3CompareTreeDFSOrderAndSlowPath33(t *testing.T) {
	// Build a tree with depth 32 (stack path) and depth 36 (>= 33 heap fallback slow path).
	buildChain := func(parent *RenderNode, startID NodeID, length int) (*RenderNode, NodeID) {
		cur := parent
		nextID := startID
		for range length {
			n := &RenderNode{id: nextID, parentPtr: cur}
			nextID++
			if cur != nil {
				cur.children = append(cur.children, n)
			}
			cur = n
		}
		return cur, nextID
	}

	root := &RenderNode{id: 1}
	// Left branch: total chain length from leaf to root == 32 (fits exactly in [32]*RenderNode stack buffer).
	leftLeaf, nextID := buildChain(root, 2, 31)
	// Right branch: total chain length from leaf to root == 36 (triggers >= 33 heap fallback!).
	rightLeaf, nextID := buildChain(root, nextID, 35)
	// Give leftLeaf a child so rightLeaf vs leftLeaf's ancestor also tests strict ancestor < descendant at depth >= 33.
	rightMid := rightLeaf.parentPtr.parentPtr

	if got := compareTreeDFSOrder(leftLeaf, leftLeaf); got != 0 {
		t.Fatalf("compareTreeDFSOrder(self, self) = %d, want 0", got)
	}
	if got := compareTreeDFSOrder(leftLeaf, rightLeaf); got >= 0 {
		t.Fatalf("expected leftLeaf (depth 32) < rightLeaf (depth 36), got %d", got)
	}
	if got := compareTreeDFSOrder(rightLeaf, leftLeaf); got <= 0 {
		t.Fatalf("expected rightLeaf > leftLeaf, got %d", got)
	}
	if got := compareTreeDFSOrder(rightMid, rightLeaf); got >= 0 {
		t.Fatalf("expected strict ancestor rightMid < rightLeaf, got %d", got)
	}
	if got := compareTreeDFSOrder(rightLeaf, rightMid); got <= 0 {
		t.Fatalf("expected descendant rightLeaf > rightMid, got %d", got)
	}
	// Disconnected roots fallback compares NodeID deterministically.
	orphan := &RenderNode{id: nextID}
	if got := compareTreeDFSOrder(root, orphan); got >= 0 {
		t.Fatalf("expected disconnected root(1) < orphan(%d), got %d", orphan.id, got)
	}
}

func TestVirtualScrollPrepB38aSeams(t *testing.T) {
	t.Run("expired_virtual_scroll_cx_guards_dispatch_and_ref_activate", func(t *testing.T) {
		act := NewAction("vs.seam.ping", Mutate)
		btnRef := NewRef()
		var staleCx *Cx
		dispatched := 0
		clicked := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: OnAction(
				act.Handle(func(*Cx) error {
					dispatched++
					return nil
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if staleCx == nil {
							staleCx = vc.Cx()
						}
						return Div().
							ID("vs-btn").
							Ref(btnRef).
							Focusable(true).
							OnClick(func(*Cx) { clicked++ }).
							Style(vsBoxStyle(80, 30))
					},
				}).Style(vsBoxStyle(100, 40)),
			),
			Width:                120,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if staleCx == nil || !staleCx.isExpired() {
			t.Fatal("expected captured BuildItem Cx to be non-nil and expired after frame")
		}
		var staleErr error
		hc.Run(func(any) {
			staleErr = staleCx.Dispatch(act)
			btnRef.Activate(staleCx)
		})
		if !errors.Is(staleErr, context.Canceled) {
			t.Fatalf("expired Cx.Dispatch err = %v, want context.Canceled", staleErr)
		}
		if dispatched != 0 || clicked != 0 {
			t.Fatalf("expired Cx must not dispatch or activate: dispatched=%d clicked=%d", dispatched, clicked)
		}

		// Contrast: live Cx dispatches and activates cleanly.
		var liveErr error
		hc.Run(func(any) {
			liveCx := hc.liveTree().baseCx()
			liveErr = liveCx.Dispatch(act)
			btnRef.Activate(liveCx)
		})
		if liveErr != nil {
			t.Fatalf("live Cx.Dispatch err = %v, want nil", liveErr)
		}
		if dispatched != 1 || clicked != 1 {
			t.Fatalf("live Cx expected dispatched=1 clicked=1, got dispatched=%d clicked=%d", dispatched, clicked)
		}
	})

	t.Run("exclude_focus_and_interaction_scope_propagate_through_virtual_scroll_rows", func(t *testing.T) {
		exclude := NewState(true)
		rowRef := NewRef()
		baseBg := ColorSurface
		hoverBg := ColorAccent
		rowStyle := NewStyle().Width(80).Height(30).Background(baseBg).
			Hover(NewStyle().Background(hoverBg).Build()).Build()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Div(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							el := Div().
								ID("vs-row-" + strconv.Itoa(idx)).
								Focusable(true).
								InheritInteractionState(true).
								Style(rowStyle)
							if idx == 0 {
								el = el.Ref(rowRef)
							}
							return el
						},
					}).ID("vs-host").Style(vsBoxStyle(100, 60)),
				).ID("scope-host").ExcludeFocus(exclude.Get(cx)).InteractionScope(true).Style(vsBoxStyle(120, 80))
			}),
			Width:                140,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		row0ID, err := tr.lookupByID("vs-row-0")
		if err != nil {
			t.Fatalf("lookup vs-row-0: %v", err)
		}
		vsHostID, err := tr.lookupByID("vs-host")
		if err != nil {
			t.Fatalf("lookup vs-host: %v", err)
		}
		row0Bg := func() ResolvedColor {
			rs, _ := tr.arena.resolve(row0ID).effectiveResolvedStyle()
			return rs.bg
		}
		wantBase := baseBg.Resolve(hc.app.Theme())
		wantHover := hoverBg.Resolve(hc.app.Theme())
		if got := row0Bg(); got != wantBase {
			t.Fatalf("initial row0 bg = %+v, want base %+v", got, wantBase)
		}

		// Hover on outer InteractionScope host (x=110, y=10, outside VirtualScroll width 100):
		// interactionFlags must propagate through vc.inheritedCtx into reused VirtualScroll rows!
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 110, Y: 10}})
		hc.Frame()
		if got := tr.arena.resolve(vsHostID).virtualCold().inheritedCtx.interactionFlags; got == 0 {
			t.Fatal("expected non-zero interactionFlags cached on VirtualScroll host when outer InteractionScope is hovered")
		}
		if got := row0Bg(); got != wantHover {
			t.Fatalf("row0 bg while outer InteractionScope hovered = %+v, want hover %+v", got, wantHover)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after InteractionScope hover failed: %v", err)
		}

		// Move pointer outside scope-host (x=135, y=95): interactionFlags & row hover style must clear!
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 135, Y: 95}})
		hc.Frame()
		if got := tr.arena.resolve(vsHostID).virtualCold().inheritedCtx.interactionFlags; got != 0 {
			t.Fatalf("expected interactionFlags cleared after pointer leave, got %#x", got)
		}
		if got := row0Bg(); got != wantBase {
			t.Fatalf("row0 bg after pointer leave = %+v, want base %+v", got, wantBase)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after InteractionScope leave failed: %v", err)
		}

		if tr.arena.resolve(row0ID).flags&flagFocusExcluded == 0 {
			t.Fatal("expected ancestor ExcludeFocus(true) to propagate flagFocusExcluded into mounted VirtualScroll row")
		}
		hc.Run(func(any) {
			rowRef.Focus(hc.liveTree().baseCx())
		})
		if hc.win.focus.nodeID.Valid() {
			t.Fatalf("focus-excluded VirtualScroll row must not acquire focus, got %v", hc.win.focus.nodeID)
		}

		// Toggle ExcludeFocus(false): reused VirtualScroll row must clear flagFocusExcluded and accept focus.
		hc.Run(func(any) {
			exclude.Set(false)
		})
		if tr.arena.resolve(row0ID).flags&flagFocusExcluded != 0 {
			t.Fatal("expected reused VirtualScroll row to clear flagFocusExcluded after ancestor toggle")
		}
		hc.Run(func(any) {
			rowRef.Focus(hc.liveTree().baseCx())
		})
		if hc.win.focus.nodeID != row0ID {
			t.Fatalf("expected row0 (%v) focused after ExcludeFocus cleared, got %v", row0ID, hc.win.focus.nodeID)
		}
		// Settle the focus-style dirty frame so VerifyIncremental runs on a clean post-focus tree.
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestVirtualScrollR4FinalClosureP1AndP2(t *testing.T) {
	t.Run("p1_1_phase_b_escape_preserves_inner_modal_private_and_enclosing_modal_private", func(t *testing.T) {
		// Case A: Active Modal Overlay with .Private() inside VirtualScroll row 0; row 1 escapes Phase B via errDuplicateRef.
		sharedRef := NewRef()
		escapeNow := NewState(false)
		var outerErr error

		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								return Column(
									Div().ID("p1-1a-row0-ref").Ref(sharedRef),
									Overlay(OverlaySpec{
										Modal: true,
										Scrim: true,
										Content: func(*Cx) Element {
											return Div().ID("p1-1a-modal-body").Private()
										},
									}),
								)
							}
							if escapeNow.Get(vc) {
								return Div().ID("p1-1a-row1-dup").Ref(sharedRef)
							}
							return Div().ID("p1-1a-row1-clean")
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("p1-1a-fb") },
			).ID("p1-1a-outer-eb").OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()

		hcA.Run(func(any) { escapeNow.Set(true) })
		if !errors.Is(outerErr, errDuplicateRef) {
			t.Fatalf("Case A expected errDuplicateRef escape to outer-eb, got %v", outerErr)
		}
		trA := hcA.liveTree()
		outerIDA, err := trA.lookupByID("p1-1a-outer-eb")
		if err != nil {
			t.Fatalf("lookup p1-1a-outer-eb: %v", err)
		}
		fmA := trA.arena.resolve(outerIDA).boundaryCold().faultModal
		if fmA == nil || !fmA.scrim || !fmA.private {
			t.Fatalf("Case A outer-eb MUST preserve faultModal(scrim=true, private=true) across Phase B escape rollback, got %+v", fmA)
		}
		if err := hcA.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("Case A escape-frame VerifyIncremental failed: %v", err)
		}
		if !hcA.ModalActive() {
			t.Fatal("Case A expected synthesized fault modal active")
		}
		hcA.Frame()
		if err := hcA.VerifyIncremental(); err != nil {
			t.Fatalf("Case A post-settle VerifyIncremental failed: %v", err)
		}

		// Case B: Enclosing Modal Overlay wraps VirtualScroll whose row has .Private() (no inner modal);
		// row 1 escapes Phase B -> outer-eb outside modal MUST preserve private=true on captured faultModal!
		sharedRefB := NewRef()
		escapeB := NewState(false)
		var outerErrB error

		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 30,
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									if idx == 0 {
										return Div().ID("p1-1b-priv-row").Private().Ref(sharedRefB)
									}
									if escapeB.Get(vc) {
										return Div().ID("p1-1b-dup-row").Ref(sharedRefB)
									}
									return Div().ID("p1-1b-ok-row")
								},
							}).Style(vsBoxStyle(100, 60))
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("p1-1b-fb") },
			).ID("p1-1b-outer-eb").OnError(func(err error) { outerErrB = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()

		hcB.Run(func(any) { escapeB.Set(true) })
		if !errors.Is(outerErrB, errDuplicateRef) {
			t.Fatalf("Case B expected errDuplicateRef escape to outer-eb, got %v", outerErrB)
		}
		trB := hcB.liveTree()
		outerIDB, err := trB.lookupByID("p1-1b-outer-eb")
		if err != nil {
			t.Fatalf("lookup p1-1b-outer-eb: %v", err)
		}
		fmB := trB.arena.resolve(outerIDB).boundaryCold().faultModal
		if fmB == nil || !fmB.scrim || !fmB.private {
			t.Fatalf("Case B outer-eb MUST preserve enclosing modal private=true from rolled-back VS rows, got %+v", fmB)
		}
		if err := hcB.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("Case B escape-frame VerifyIncremental failed: %v", err)
		}
		if !hcB.ModalActive() {
			t.Fatal("Case B expected synthesized fault modal active")
		}
		hcB.Frame()
		if err := hcB.VerifyIncremental(); err != nil {
			t.Fatalf("Case B post-settle VerifyIncremental failed: %v", err)
		}

		// Case C (R5 P2-5 hardened): Enclosing surviving Modal Overlay wraps VirtualScroll; row 0 trips an in-row
		// style panic (exercising recoverSingleRowBoundaryInTx -> localSt.purgedHostRemaps & localSt.purgedRefHosts
		// end-to-end), then row 1 escapes Phase B -> outer-eb outside modal preserves private=true & VerifyIncremental!
		sharedRefC := NewRef()
		row0DeadRefC := NewRef()
		row0TripC := NewState(false)
		escapeC := NewState(false)
		var outerErrC error

		hcC := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 30,
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									if idx == 0 {
										trip := row0TripC.Get(vc)
										return Column(
											Div().Ref(sharedRefC),
											ErrorBoundary(
												func(*Cx) Element {
													el := Div().ID("p1-1c-style-trigger").Ref(row0DeadRefC).Private()
													if trip {
														el = el.Paint(PaintBindings{
															Style: func(FrameClock, *PaintStyleBuilder) { panic("row0-style-in-row-eb-trip") },
														})
													}
													return Column(
														el,
														ErrorBoundary(
															func(*Cx) Element { return Div().ID("p1-1c-deep-eb-child") },
															func(_ error, _ func()) Element { return Div() },
														).ID("p1-1c-deep-eb"),
													)
												},
												func(_ error, _ func()) Element { return Div().ID("p1-1c-row0-fb") },
											).ID("p1-1c-row0-eb"),
										)
									}
									if escapeC.Get(vc) {
										return Div().Ref(sharedRefC)
									}
									return Div().ID("p1-1c-row1-ok")
								},
							}).Style(vsBoxStyle(120, 60))
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("p1-1c-outer-fb") },
			).ID("p1-1c-outer-eb").OnError(func(err error) { outerErrC = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcC.Close()

		hcC.Run(func(any) {
			hcC.app.Batch(func() {
				row0TripC.Set(true)
				escapeC.Set(true)
			})
		})
		if !errors.Is(outerErrC, errDuplicateRef) {
			t.Fatalf("Case C expected errDuplicateRef escape, got %v", outerErrC)
		}
		trC := hcC.liveTree()
		outerIDC, err := trC.lookupByID("p1-1c-outer-eb")
		if err != nil {
			t.Fatalf("lookup p1-1c-outer-eb: %v", err)
		}
		if fmC := trC.arena.resolve(outerIDC).boundaryCold().faultModal; fmC == nil || !fmC.scrim || !fmC.private {
			t.Fatalf("Case C expected faultModal(scrim=true, private=true), got %+v", fmC)
		}
		if err := hcC.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("Case C escape-frame VerifyIncremental failed: %v", err)
		}
		if !hcC.ModalActive() {
			t.Fatal("Case C expected synthesized fault modal active")
		}
		hcC.Frame()
		if err := hcC.VerifyIncremental(); err != nil {
			t.Fatalf("Case C post-settle VerifyIncremental failed: %v", err)
		}

		// Directly exercise localStHasPrivateUnderOverlay claimed/detached branches, nil guard,
		// AND nested child overlay non-penetration (enclosingOverlay(u) == ovNode isomorphism).
		if localStHasPrivateUnderOverlay(nil, nil) {
			t.Fatal("localStHasPrivateUnderOverlay(nil, nil) must be false")
		}
		ovStub := &RenderNode{id: 1, kind: kindOverlay}
		ovNestedChild := &RenderNode{id: 4, kind: kindOverlay, parentPtr: ovStub}
		privClaimed := &RenderNode{id: 2, kind: kindDiv, parentPtr: ovStub, flags: flagOwnPrivate}
		if !localStHasPrivateUnderOverlay(ovStub, &phase1State{claimedOrder: []*RenderNode{privClaimed}}) {
			t.Fatal("expected claimed private descendant directly under overlay to return true")
		}
		privUnderNestedOv := &RenderNode{id: 5, kind: kindDiv, parentPtr: ovNestedChild, flags: flagOwnPrivate}
		if localStHasPrivateUnderOverlay(ovStub, &phase1State{claimedOrder: []*RenderNode{privUnderNestedOv}}) {
			t.Fatal("claimed private node inside nested child overlay MUST NOT leak to outer overlay")
		}
		privDetached := &RenderNode{id: 3, kind: kindDiv, parentPtr: ovStub, flags: flagPrivate}
		if !localStHasPrivateUnderOverlay(ovStub, &phase1State{detachedRoots: []*RenderNode{privDetached}}) {
			t.Fatal("expected detached private descendant directly under overlay to return true")
		}
		if localStHasPrivateUnderOverlay(ovStub, &phase1State{detachedRoots: []*RenderNode{privUnderNestedOv}}) {
			t.Fatal("detached private node inside nested child overlay MUST NOT leak to outer overlay")
		}
		if localStHasPrivateUnderOverlay(ovStub, &phase1State{}) {
			t.Fatal("expected empty localSt to return false")
		}
		// Directly cover mergePurgedHostRemapsIntoMeta with both deadBoundaryIDs and deadOverlayIDs.
		var metaTest purgedFaultMeta
		mergePurgedHostRemapsIntoMeta([]pendingPurgedHostRemap{{
			deadBoundaryIDs: []NodeID{11},
			deadOverlayIDs:  []NodeID{22},
		}}, &metaTest)
		if len(metaTest.deadBoundaryIDs) != 1 || metaTest.deadBoundaryIDs[0] != 11 ||
			len(metaTest.deadOverlayIDs) != 1 || metaTest.deadOverlayIDs[0] != 22 {
			t.Fatalf("mergePurgedHostRemapsIntoMeta mismatch: %+v", metaTest)
		}

		// Directly cover faultModalCollector.mergeCandidate tier upgrade preserving higher priority.
		var col faultModalCollector
		col.mergeCandidate(faultModalCandidate{
			nodeID: 50, isOverlay: true, tier: 2,
			priority: overlayPriorityKey{modalRank: 1, openSeq: 1},
			state:    faultModalState{private: true},
		})
		col.mergeCandidate(faultModalCandidate{
			nodeID: 50, isOverlay: true, tier: 4,
			priority: overlayPriorityKey{modalRank: 2, openSeq: 9},
			state:    faultModalState{scrim: true},
		})
		if len(col.items) != 1 || col.items[0].tier != 4 || col.items[0].priority.openSeq != 9 ||
			!col.items[0].state.scrim || !col.items[0].state.private {
			t.Fatalf("mergeCandidate tier upgrade mismatch: %+v", col.items)
		}

		// Case D: Last VirtualScroll inside an Overlay escapes into an in-overlay ErrorBoundary ->
		// virtualScrollCount drops to 0 and clearStalePostLayoutDirtyWhenEmpty clears ovDirtyPostLayout!
		sharedRefD := NewRef()
		escapeD := NewState(false)
		var ovEBErr error
		hcD := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									if idx == 0 {
										return Div().ID("p1-1d-row0").Ref(sharedRefD)
									}
									if escapeD.Get(vc) {
										return Div().ID("p1-1d-row1-dup").Ref(sharedRefD)
									}
									return Div().ID("p1-1d-row1-ok")
								},
							}).Style(vsBoxStyle(80, 40))
						},
						func(_ error, _ func()) Element { return Div().ID("p1-1d-ov-eb-fb") },
					).OnError(func(err error) { ovEBErr = err })
				},
			}),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcD.Close()

		hcD.Run(func(any) { escapeD.Set(true) })
		if !errors.Is(ovEBErr, errDuplicateRef) {
			t.Fatalf("Case D expected errDuplicateRef caught in overlay EB, got %v", ovEBErr)
		}
		if err := hcD.VerifyIncremental(); err != nil {
			t.Fatalf("Case D VerifyIncremental after clearing ovDirtyPostLayout failed: %v", err)
		}
		// Exercise clearStalePostLayoutDirtyWhenEmpty dead/nil scopeRoot guard.
		hcD.win.pipeline.clearStalePostLayoutDirtyWhenEmpty(NodeID(999999))
	})

	t.Run("p1_2_nested_pin_focused_live_blur_unpins_outer_and_matches_oracle", func(t *testing.T) {
		outerCtrl := NewScrollController()
		innerBtnRef := NewRef()
		outsideBtnRef := NewRef()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().ID("outside-focus-btn").Ref(outsideBtnRef).Focusable(true).Style(vsBoxStyle(120, 20)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  20,
					ItemExtent: 40,
					Overscan:   0,
					PinFocused: true,
					Controller: outerCtrl,
					BuildItem: func(_ *VirtualScrollContext, outerIdx int) Element {
						if outerIdx == 0 {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  3,
								ItemExtent: 20,
								Overscan:   0,
								BuildItem: func(_ *VirtualScrollContext, innerIdx int) Element {
									el := Div().ID("inner-row-" + strconv.Itoa(innerIdx)).Focusable(true).Style(vsBoxStyle(100, 20))
									if innerIdx == 0 {
										el = el.Ref(innerBtnRef)
									}
									return el
								},
							}).ID("vs-inner").Style(vsBoxStyle(100, 40))
						}
						return Div().ID("outer-row-" + strconv.Itoa(outerIdx)).Style(vsBoxStyle(100, 40))
					},
				}).ID("vs-outer").Style(vsBoxStyle(120, 80)),
			),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		outerVSID, err := tr.lookupByID("vs-outer")
		if err != nil {
			t.Fatalf("lookup vs-outer: %v", err)
		}

		// Frame 2: Focus inner-row-0 inside nested VS_inner.
		hc.Run(func(any) { innerBtnRef.Focus(hc.liveTree().baseCx()) })
		hc.Frame()
		if hc.win.focus.nodeID != innerBtnRef.NodeID() {
			t.Fatalf("expected inner-row-0 focused, got %v", hc.win.focus.nodeID)
		}

		// Frame 3: Scroll VS_outer to bottom -> outer row 0 MUST be pinned out-of-viewport via PinFocused.
		hc.Run(func(any) { outerCtrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 600}, ScrollOptions{}) })
		hc.Frame()
		vcOuter := tr.arena.resolve(outerVSID).virtualCold()
		if vcOuter.pinnedFocusIdx != 0 {
			t.Fatalf("expected vs-outer pinnedFocusIdx == 0 while nested row focused, got %d", vcOuter.pinnedFocusIdx)
		}
		if _, err := tr.lookupByID("inner-row-0"); err != nil {
			t.Fatalf("expected pinned inner-row-0 still mounted: %v", err)
		}

		// Frame 4: Move focus to outside-focus-btn while inner-row-0 is STILL ALIVE!
		// markFocusVirtualScrollAncestorsDirty MUST dirty outer VS_outer despite VS_inner absorbing subDirtyStyle.
		hc.Run(func(any) { outsideBtnRef.Focus(hc.liveTree().baseCx()) })
		hc.Frame()
		if vcOuter.pinnedFocusIdx != -1 {
			t.Fatalf("expected vs-outer pinnedFocusIdx == -1 after live blur from nested VS, got %d", vcOuter.pinnedFocusIdx)
		}
		if _, err := tr.lookupByID("inner-row-0"); err == nil {
			t.Fatal("expected previously pinned outer row 0 (inner-row-0) to unmount after live blur")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after nested PinFocused live blur failed: %v", err)
		}
	})

	t.Run("p1_3_call_in_boundary_uses_ssot_prior_recovered_and_records_purged_host_remaps", func(t *testing.T) {
		// Part A: callInBoundary (reconcile-time panic in VS row) must observe st.priorRecoveredFaultBoundaries
		// seeded from presentRestartState (e.g. from an earlier recovered boundary in the same frame) so it does
		// NOT migrate stale faultModal!
		innerShowModal := NewState(true)
		innerBoom := NewState(false)
		outerBuildBoom := NewState(false)
		var retryInner func()
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Column(
								ErrorBoundary(
									func(cx *Cx) Element {
										if innerBoom.Get(cx) {
											return Func(func(*Cx) Element { panic("p1-3-inner-boom") })
										}
										if innerShowModal.Get(cx) {
											return Overlay(OverlaySpec{
												Modal:   true,
												Scrim:   true,
												Content: func(*Cx) Element { return Div().ID("p1-3-inner-modal") },
											})
										}
										return Div().ID("p1-3-inner-ok")
									},
									func(_ error, retry func()) Element {
										if retryInner == nil {
											retryInner = retry
										}
										return Div().ID("p1-3-inner-fb")
									},
								).ID("p1-3-inner-eb"),
								Func(func(cx *Cx) Element {
									if outerBuildBoom.Get(cx) {
										panic("p1-3-outer-reconcile-boom")
									}
									return Div().ID("p1-3-sib")
								}),
							)
						},
						func(_ error, _ func()) Element { return Div().ID("p1-3-outer-fb") },
					).ID("p1-3-outer-eb").OnError(func(err error) { outerErr = err })
				},
			}).Style(vsBoxStyle(120, 50)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: trip inner-eb while active modal is live.
		hc.Run(func(any) { innerBoom.Set(true) })
		if retryInner == nil {
			t.Fatal("expected inner-eb retry callback")
		}
		// Frame 3: retry inner-eb AND panic sibling during reconcile (hits callInBoundary -> captureFaultModalFromPhase1).
		hc.Run(func(any) {
			hc.app.Batch(func() {
				innerShowModal.Set(false)
				innerBoom.Set(false)
				retryInner()
				outerBuildBoom.Set(true)
			})
		})
		if outerErr == nil || !strings.Contains(outerErr.Error(), "p1-3-outer-reconcile-boom") {
			t.Fatalf("expected outer-eb to catch reconcile panic via callInBoundary, got %v", outerErr)
		}
		tr := hc.liveTree()
		outerID, err := tr.lookupByID("p1-3-outer-eb")
		if err != nil {
			t.Fatalf("lookup p1-3-outer-eb: %v", err)
		}
		if fm := tr.arena.resolve(outerID).boundaryCold().faultModal; fm != nil {
			t.Fatalf("callInBoundary MUST NOT migrate stale faultModal from recovered inner-eb, got %+v", fm)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Part A VerifyIncremental failed: %v", err)
		}

		// Part B: callInBoundary inside an Overlay records purgedHostRemaps on phase1State, and
		// st.importPhase1FaultTracking(localSt) replays them onto st.purgedRefHosts/st.purgedNodeHosts.
		prevRef := NewRef()
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 40,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element { return Div().ID("p1-3b-dead-inner-body") },
										func(_ error, _ func()) Element { return Div() },
									).ID("p1-3b-dead-inner-eb")
								},
								func(_ error, _ func()) Element { return Div().ID("p1-3b-outer-fb") },
							).ID("p1-3b-outer-eb")
						},
					}).Style(vsBoxStyle(100, 40))
				},
			}),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()

		trB := hcB.liveTree()
		deadInnerID, err := trB.lookupByID("p1-3b-dead-inner-eb")
		if err != nil {
			t.Fatalf("lookup p1-3b-dead-inner-eb: %v", err)
		}
		outerIDB, err := trB.lookupByID("p1-3b-outer-eb")
		if err != nil {
			t.Fatalf("lookup p1-3b-outer-eb: %v", err)
		}
		outerNodeB := trB.arena.resolve(outerIDB)
		ovIDB := enclosingOverlayID(outerNodeB)

		st := &presentRestartState{
			recoveredFaultBoundaries: []NodeID{deadInnerID},
			purgedRefHosts:           map[*Ref]purgedRefHost{prevRef: {hostOverlayID: ovIDB, hostBoundaryID: deadInnerID}},
			purgedNodeHosts:          map[NodeID]purgedRefHost{NodeID(777): {hostOverlayID: ovIDB, hostBoundaryID: deadInnerID}},
		}
		localSt := newPhase1State(trB)
		localSt.baseCx = trB.baseCx()
		localSt.priorRecoveredFaultBoundaries = st.recoveredFaultBoundaries
		if eff := localSt.effectiveRecoveredFaultBoundaries(); len(eff) != 1 || eff[0] != deadInnerID {
			t.Fatalf("effectiveRecoveredFaultBoundaries = %v, want [%d]", eff, deadInnerID)
		}
		if (*phase1State)(nil).effectiveRecoveredFaultBoundaries() != nil {
			t.Fatal("nil phase1State.effectiveRecoveredFaultBoundaries must return nil")
		}
		trB.callInBoundary(localSt, outerNodeB, trB.baseCx(), "", func() {
			panic("p1-3b-call-in-boundary-boom")
		})
		if len(localSt.purgedHostRemaps) == 0 {
			t.Fatal("expected callInBoundary to record purgedHostRemaps on phase1State")
		}
		if st.purgedRefHosts[prevRef].hostBoundaryID != deadInnerID {
			t.Fatal("st.purgedRefHosts must not be mutated before importPhase1FaultTracking commit")
		}
		st.importPhase1FaultTracking(localSt)
		if got := st.purgedRefHosts[prevRef].hostBoundaryID; got != outerIDB {
			t.Fatalf("expected st.purgedRefHosts remapped to outerIDB=%d, got %d", outerIDB, got)
		}
		if got := st.purgedNodeHosts[NodeID(777)].hostBoundaryID; got != outerIDB {
			t.Fatalf("expected st.purgedNodeHosts remapped to outerIDB=%d, got %d", outerIDB, got)
		}
	})

	t.Run("p2_1_stage1_build_item_panic_aborts_pooled_new_sub_record", func(t *testing.T) {
		count := NewState(1)
		boom := NewState(false)
		dep := NewState(10)
		var capturedSub *nodeSubscriber
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					n := count.Get(cx)
					shouldBoom := boom.Get(cx)
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  n,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = dep.Get(vc)
							if shouldBoom {
								panic("stage1-build-panic")
							}
							return Div().ID("p2-1-row")
						},
					}).ID("p2-1-vs").Style(vsBoxStyle(100, 40))
				},
				func(_ error, _ func()) Element { return Div().ID("p2-1-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                120,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		vsID, err := tr.lookupByID("p2-1-vs")
		if err != nil {
			t.Fatalf("lookup p2-1-vs: %v", err)
		}
		vc := tr.arena.resolve(vsID).virtualCold()
		if len(vc.mountedRows) != 1 || vc.mountedRows[0].rowSub == nil {
			t.Fatalf("expected 1 mounted row with rowSub, got %+v", vc.mountedRows)
		}
		capturedSub = vc.mountedRows[0].rowSub

		// Frame 2: empty list recycles capturedSub into vc.freeRowSubs pool.
		hc.Run(func(any) { count.Set(0) })
		if len(vc.freeRowSubs) == 0 || vc.freeRowSubs[len(vc.freeRowSubs)-1] != capturedSub {
			t.Fatalf("expected capturedSub recycled into vc.freeRowSubs, got len=%d", len(vc.freeRowSubs))
		}

		// Direct pre-teardown check (R5 P2-2 anti-false-green): run Stage 1 plan + panic + rollbackSingleVirtualScrollStage1
		// directly while the VirtualScroll container is still live (zero teardownOnDead assistance) and verify
		// capturedSub was immediately aborted and cleared!
		vsNode := tr.arena.resolve(vsID)
		savedCount := vc.itemCount
		savedBuild := vc.buildItem
		vc.itemCount = 1
		vc.buildItem = func(vctx *VirtualScrollContext, _ int) Element {
			_ = dep.Get(vctx)
			panic("direct-stage1-boom")
		}
		var directPlan virtualContainerPlan
		hc.win.pipeline.planVirtualScrollContainer(vsNode, 1, &directPlan)
		var directCaught any
		func() {
			defer func() { directCaught = recover() }()
			hc.win.pipeline.planVirtualScrollStage1(hc.win.pipeline.buildPostLayoutBaseCx(), &directPlan)
		}()
		if directCaught == nil {
			t.Fatal("expected direct Stage 1 BuildItem panic")
		}
		if len(directPlan.items) != 1 || directPlan.items[0].newSub != capturedSub {
			t.Fatalf("expected item.newSub assigned to pooled capturedSub BEFORE BuildItem panic, got %+v", directPlan.items)
		}
		rollbackSingleVirtualScrollStage1(&directPlan)
		vc.itemCount = savedCount
		vc.buildItem = savedBuild
		if directPlan.items[0].newSub != nil || capturedSub.recording || len(capturedSub.nextReads.reads) != 0 || len(capturedSub.deps) != 0 {
			t.Fatalf("rollbackSingleVirtualScrollStage1 failed to abort pooled newSub prior to teardown: newSub=%v recording=%v nextReads=%d deps=%d",
				directPlan.items[0].newSub, capturedSub.recording, len(capturedSub.nextReads.reads), len(capturedSub.deps))
		}

		// Frame 3: re-grow to 1 row and panic inside BuildItem after reading dep (end-to-end verification).
		hc.Run(func(any) {
			hc.app.Batch(func() {
				count.Set(1)
				boom.Set(true)
			})
		})
		if outerErr == nil || !strings.Contains(outerErr.Error(), "stage1-build-panic") {
			t.Fatalf("expected outer ErrorBoundary to catch stage1-build-panic, got %v", outerErr)
		}
		if capturedSub.recording || len(capturedSub.nextReads.reads) != 0 {
			t.Fatalf("pooled subscriber leaked active recording after Stage 1 BuildItem panic: recording=%v nextReads=%d",
				capturedSub.recording, len(capturedSub.nextReads.reads))
		}
	})
}

func TestVirtualScrollR5FinalClosureP1AndP2(t *testing.T) {
	t.Run("p1_1_surviving_outer_overlay_not_added_to_dead_overlay_ids", func(t *testing.T) {
		// Surviving outer Overlay O hosts:
		//  - Sibling BN_sib (purges rSib on failure -> st.purgedRefHosts[rSib] = {hostOverlayID: O, hostBoundaryID: BN_sib})
		//  - Sibling BN_catch -> VirtualScroll (row 0 in-row EB purges rRow0 under O; row 1 escapes to BN_catch)
		// mergePurgedHostMapsIntoMeta MUST NOT add surviving O to meta.deadOverlayIDs, so BN_catch MUST NOT hijack
		// BN_sib's tombstone or steal ownership of M2 (triggered by rSib)!
		rSib := NewRef()
		rRow0 := NewRef()
		sharedRef := NewRef()
		sibTrip := NewState(false)
		row0Trip := NewState(false)
		vsEscape := NewState(false)
		var catchErr error
		var retrySib, retryCatch func()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(cx *Cx) Element {
									if sibTrip.Get(cx) {
										panic("bn-sib-trip")
									}
									return Div().ID("r5-sib-anchor").Ref(rSib)
								},
								func(_ error, retry func()) Element {
									if retrySib == nil {
										retrySib = retry
									}
									return Div().ID("r5-bn-sib-fb")
								},
							).ID("r5-bn-sib"),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 24,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											if idx == 0 {
												trip := row0Trip.Get(vc)
												return Column(
													Div().Ref(sharedRef),
													ErrorBoundary(
														func(*Cx) Element {
															el := Div().ID("r5-row0-inner").Ref(rRow0)
															if trip {
																el = el.Paint(PaintBindings{
																	Style: func(FrameClock, *PaintStyleBuilder) { panic("r5-row0-style-boom") },
																})
															}
															return el
														},
														func(_ error, _ func()) Element { return Div().ID("r5-row0-fb") },
													).ID("r5-row0-eb"),
												)
											}
											if vsEscape.Get(vc) {
												return Div().Ref(sharedRef)
											}
											return Div().ID("r5-row1-ok")
										},
									}).ID("r5-p1-1-vs").Style(vsBoxStyle(100, 50))
								},
								func(_ error, retry func()) Element {
									if retryCatch == nil {
										retryCatch = retry
									}
									return Div().ID("r5-bn-catch-fb")
								},
							).ID("r5-bn-catch").OnError(func(err error) { catchErr = err }),
						).Style(vsBoxStyle(110, 70))
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					Scrim:      true,
					TriggerRef: rSib,
					Position:   &Point{X: 10, Y: 10},
					Content:    func(*Cx) Element { return Div().ID("r5-m2-body") },
				}),
			),
			Width:                140,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tr := hc.liveTree()
		bnSibID, err := tr.lookupByID("r5-bn-sib")
		if err != nil {
			t.Fatalf("lookup r5-bn-sib: %v", err)
		}
		outerOvID := enclosingOverlayID(tr.arena.resolve(bnSibID))
		if !outerOvID.Valid() {
			t.Fatal("expected valid enclosing outer overlay ID for r5-bn-sib")
		}
		bnCatchID, err := tr.lookupByID("r5-bn-catch")
		if err != nil {
			t.Fatalf("lookup r5-bn-catch: %v", err)
		}
		row0EBID, err := tr.lookupByID("r5-row0-eb")
		if err != nil {
			t.Fatalf("lookup r5-row0-eb: %v", err)
		}

		// Unit-level SSOT check on mergePurgedHostMapsIntoMeta: surviving outerOvID MUST NOT enter deadOverlayIDs!
		var meta purgedFaultMeta
		mergePurgedHostMapsIntoMeta(
			map[*Ref]purgedRefHost{rRow0: {hostOverlayID: outerOvID, hostBoundaryID: row0EBID}},
			map[NodeID]purgedRefHost{NodeID(1234): {hostOverlayID: outerOvID, hostBoundaryID: row0EBID}},
			&meta,
		)
		if len(meta.deadOverlayIDs) != 0 {
			t.Fatalf("mergePurgedHostMapsIntoMeta MUST NOT add surviving hostOverlayID to deadOverlayIDs, got %v", meta.deadOverlayIDs)
		}
		if len(meta.deadBoundaryIDs) != 1 || meta.deadBoundaryIDs[0] != row0EBID {
			t.Fatalf("mergePurgedHostMapsIntoMeta deadBoundaryIDs = %v, want [%d]", meta.deadBoundaryIDs, row0EBID)
		}

		// Simulate recoverBoundaryTx(bnCatch) with pre-existing st.purgedRefHosts[rSib] owned by BN_sib under surviving O:
		// remapPurgedHosts MUST NOT hijack rSib's hostBoundaryID to bnCatchID!
		stCheck := &presentRestartState{
			purgedRefHosts: map[*Ref]purgedRefHost{
				rSib:  {hostOverlayID: outerOvID, hostBoundaryID: bnSibID},
				rRow0: {hostOverlayID: outerOvID, hostBoundaryID: row0EBID},
			},
			purgedNodeHosts: map[NodeID]purgedRefHost{
				NodeID(555): {hostOverlayID: outerOvID, hostBoundaryID: bnSibID},
			},
		}
		remapPurgedHosts(meta.deadBoundaryIDs, meta.deadOverlayIDs, outerOvID, bnCatchID, stCheck.purgedRefHosts, stCheck.purgedNodeHosts)
		if got := stCheck.purgedRefHosts[rSib]; got.hostBoundaryID != bnSibID || got.hostOverlayID != outerOvID {
			t.Fatalf("sibling rSib tombstone was hijacked by BN_catch: got %+v, want {ov:%d bn:%d}", got, outerOvID, bnSibID)
		}
		if got := stCheck.purgedNodeHosts[NodeID(555)]; got.hostBoundaryID != bnSibID || got.hostOverlayID != outerOvID {
			t.Fatalf("sibling node tombstone was hijacked by BN_catch: got %+v, want {ov:%d bn:%d}", got, outerOvID, bnSibID)
		}
		if got := stCheck.purgedRefHosts[rRow0]; got.hostBoundaryID != bnCatchID {
			t.Fatalf("expected dead row0EB tombstone remapped to bnCatchID=%d, got %+v", bnCatchID, got)
		}

		// End-to-end: same frame BN_sib fails (purging rSib) AND BN_catch's VirtualScroll row 0 recovers then row 1 escapes!
		hc.Run(func(any) {
			hc.app.Batch(func() {
				sibTrip.Set(true)
				row0Trip.Set(true)
				vsEscape.Set(true)
			})
		})
		if !errors.Is(catchErr, errDuplicateRef) {
			t.Fatalf("expected BN_catch to catch errDuplicateRef escape, got %v", catchErr)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("escape-frame VerifyIncremental failed: %v", err)
		}
		// Outer overlay O MUST remain live and M2 MUST NOT be hijacked into BN_catch's faultModal.
		if ovNode := tr.arena.resolve(outerOvID); ovNode == nil || ovNode.flags&flagDead != 0 {
			t.Fatal("surviving outer overlay O must remain live")
		}
		if fmCatch := tr.arena.resolve(bnCatchID).boundaryCold().faultModal; fmCatch != nil {
			t.Fatalf("BN_catch MUST NOT hijack M2 (owned by BN_sib via rSib), got faultModal=%+v", fmCatch)
		}
		// M2 stays independently alive (managed by its own modal lifecycle, not stolen by BN_catch).
		if _, err := tr.lookupByID("r5-m2-body"); err != nil {
			t.Fatalf("expected M2 modal body still live and un-hijacked: %v", err)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-settle VerifyIncremental failed: %v", err)
		}

		// Also exercise reconcileOverlayContent escape explicitly adding dying ovNode.id to meta.deadOverlayIDs.
		ovContentBoom := NewState(false)
		var ovOuterErr error
		hcOv := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(cx *Cx) Element {
							if ovContentBoom.Get(cx) {
								panic("r5-ov-content-escape")
							}
							return Div().ID("r5-ov-content-ok")
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("r5-ov-outer-fb") },
			).OnError(func(err error) { ovOuterErr = err }),
			Width:                100,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcOv.Close()
		hcOv.Run(func(any) { ovContentBoom.Set(true) })
		if ovOuterErr == nil || !strings.Contains(ovOuterErr.Error(), "r5-ov-content-escape") {
			t.Fatalf("expected reconcileOverlayContent escape, got %v", ovOuterErr)
		}
	})

	t.Run("p1_2_cascade_preserves_failing_overlay_and_private_across_inner_eb", func(t *testing.T) {
		// Subcase A: First-frame modal overlay -> bnInner (fallback panics) -> VirtualScroll (Private row 0 + row 1 escape).
		// bnInner is INSIDE failingOverlay, so cascade to bnOuter MUST preserve failingOverlay & failingPrivate!
		sharedA := NewRef()
		var outerErrA error
		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 24,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											if idx == 0 {
												return Div().ID("r5-p1-2a-priv").Private().Ref(sharedA)
											}
											return Div().ID("r5-p1-2a-dup").Ref(sharedA)
										},
									}).Style(vsBoxStyle(90, 50))
								},
								func(_ error, _ func()) Element { panic("r5-p1-2a-inner-fb-boom") },
							).ID("r5-p1-2a-inner-eb")
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("r5-p1-2a-outer-fb") },
			).ID("r5-p1-2a-outer-eb").OnError(func(err error) { outerErrA = err }),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()

		if outerErrA == nil {
			t.Fatal("Subcase A expected cascaded error on bnOuter")
		}
		trA := hcA.liveTree()
		outerIDA, err := trA.lookupByID("r5-p1-2a-outer-eb")
		if err != nil {
			t.Fatalf("lookup r5-p1-2a-outer-eb: %v", err)
		}
		fmA := trA.arena.resolve(outerIDA).boundaryCold().faultModal
		if fmA == nil || !fmA.scrim || !fmA.private {
			t.Fatalf("Subcase A bnOuter MUST preserve first-frame modal FaultModal(scrim=true, private=true) across bnInner cascade, got %+v", fmA)
		}
		if !hcA.ModalActive() {
			t.Fatal("Subcase A expected synthesized fault modal active")
		}
		hcA.Frame()
		if err := hcA.VerifyIncremental(); err != nil {
			t.Fatalf("Subcase A VerifyIncremental failed: %v", err)
		}

		// Subcase B: Already-active modal overlay -> bnInner (fallback panics) -> VirtualScroll with .Private() row;
		// Frame 2 triggers Phase B escape -> rolls back .Private() row before cascade -> bnOuter MUST preserve private=true!
		sharedB := NewRef()
		escapeB := NewState(false)
		var outerErrB error
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 24,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											if idx == 0 {
												return Div().ID("r5-p1-2b-priv").Private().Ref(sharedB)
											}
											if escapeB.Get(vc) {
												return Div().ID("r5-p1-2b-dup").Ref(sharedB)
											}
											return Div().ID("r5-p1-2b-ok")
										},
									}).Style(vsBoxStyle(90, 50))
								},
								func(_ error, _ func()) Element { panic("r5-p1-2b-inner-fb-boom") },
							).ID("r5-p1-2b-inner-eb")
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("r5-p1-2b-outer-fb") },
			).ID("r5-p1-2b-outer-eb").OnError(func(err error) { outerErrB = err }),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()

		hcB.Run(func(any) { escapeB.Set(true) })
		if outerErrB == nil {
			t.Fatal("Subcase B expected cascaded error on bnOuter")
		}
		trB := hcB.liveTree()
		outerIDB, err := trB.lookupByID("r5-p1-2b-outer-eb")
		if err != nil {
			t.Fatalf("lookup r5-p1-2b-outer-eb: %v", err)
		}
		fmB := trB.arena.resolve(outerIDB).boundaryCold().faultModal
		if fmB == nil || !fmB.scrim || !fmB.private {
			t.Fatalf("Subcase B bnOuter MUST preserve active modal private=true after rolled-back VS rows + bnInner cascade, got %+v", fmB)
		}
		if err := hcB.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("Subcase B escape-frame VerifyIncremental failed: %v", err)
		}
		if !hcB.ModalActive() {
			t.Fatal("Subcase B expected synthesized fault modal active")
		}
		hcB.Frame()
		if err := hcB.VerifyIncremental(); err != nil {
			t.Fatalf("Subcase B post-settle VerifyIncremental failed: %v", err)
		}

		// Subcase C: Cascade AFTER crossing failingOverlay (bnMid encloses modal and its fallback panics -> bnGrand catches).
		// Exercises the else branch (isDescendantOrSelf(failingOverlay, bnMid) == true) resetting capCtx while migrating via bnMid.
		sharedC := NewRef()
		var grandErr error
		hcC := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Modal: true,
								Scrim: true,
								Content: func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 24,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											if idx == 0 {
												return Div().Private().Ref(sharedC)
											}
											return Div().Ref(sharedC)
										},
									}).Style(vsBoxStyle(90, 50))
								},
							})
						},
						func(_ error, _ func()) Element { panic("r5-p1-2c-mid-fb-boom") },
					)
				},
				func(_ error, _ func()) Element { return Div().ID("r5-p1-2c-grand-fb") },
			).ID("r5-p1-2c-grand-eb").OnError(func(err error) { grandErr = err }),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcC.Close()
		if grandErr == nil {
			t.Fatal("Subcase C expected cascaded error on bnGrand")
		}
		trC := hcC.liveTree()
		grandID, _ := trC.lookupByID("r5-p1-2c-grand-eb")
		fmC := trC.arena.resolve(grandID).boundaryCold().faultModal
		if fmC == nil || !fmC.scrim || !fmC.private {
			t.Fatalf("Subcase C bnGrand expected migrated FaultModal(scrim=true, private=true), got %+v", fmC)
		}
		hcC.Frame()
		if err := hcC.VerifyIncremental(); err != nil {
			t.Fatalf("Subcase C VerifyIncremental failed: %v", err)
		}
	})

	t.Run("p2_prior_recovered_cross_tx_e2e_production_seeding", func(t *testing.T) {
		// 100% end-to-end production seeding (zero manual localSt.priorRecoveredFaultBoundaries writes!):
		// Root Column (height=100):
		//   - Child 0: VS_outer (FlexGrow(1) -> height 80 initially, shrinks to 60 after Child 1 restarts)
		//       Row 0: outer-eb -> Column(VS_inner(inner-eb with modal), Func(panics when VS_outer viewport height < 70))
		//   - Child 1: ErrorBoundary (height 20 normal, height 40 fallback) -> VS_trigger (escapes in Frame 3)
		// Frame 3 Batch(retryInner, triggerEscape):
		//   - Pass 1: VS_outer is clean (vp=80) -> descends into VS_inner (Tx 1) which recovers inner-eb and commits
		//     inner-eb.id into presentRestartState.recoveredFaultBoundaries (while inner-eb.b.faultModal stays non-nil!).
		//     Then sibling VS_trigger escapes -> Child 1 EB switches to height-40 fallback -> triggers needMainRestart!
		//   - Pass 2 (same frame, same presentRestartState): main relayout shrinks VS_outer vp 80->60 -> VS_outer (Tx 2)
		//     runs a fresh localSt seeded via production priorRecoveredFaultBoundaries -> Row 0 panics inside callInBoundary!
		//     captureFaultModalFromPhase1 sees inner-eb's un-cleared faultModal, recognizes inner-eb as already recovered
		//     via production-seeded priorRecoveredFaultBoundaries, and MUST NOT migrate stale faultModal onto outer-eb!
		innerShowModal := NewState(true)
		innerBoom := NewState(false)
		triggerEscape := NewState(false)
		dupRef := NewRef()
		var retryInner func()
		var outerErr error
		innerRecoveredBuilds := 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 50,
					BuildItem: func(vcOuter *VirtualScrollContext, _ int) Element {
						shrunk := vcOuter.Viewport().Height < 70
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 30,
										BuildItem: func(_ *VirtualScrollContext, _ int) Element {
											return ErrorBoundary(
												func(cx *Cx) Element {
													if innerBoom.Get(cx) {
														return Func(func(*Cx) Element { panic("r5-cross-inner-boom") })
													}
													if innerShowModal.Get(cx) {
														return Overlay(OverlaySpec{
															Modal:   true,
															Scrim:   true,
															Content: func(*Cx) Element { return Div().ID("r5-cross-inner-modal") },
														})
													}
													innerRecoveredBuilds++
													return Div().ID("r5-cross-inner-recovered").Style(vsBoxStyle(80, 30))
												},
												func(_ error, retry func()) Element {
													if retryInner == nil {
														retryInner = retry
													}
													return Div().ID("r5-cross-inner-fb")
												},
											).ID("r5-cross-inner-eb")
										},
									}).ID("r5-cross-vs-inner").Style(vsBoxStyle(90, 30)),
									Func(func(*Cx) Element {
										if shrunk {
											panic("r5-cross-outer-pass2-call-in-boundary")
										}
										return Div().ID("r5-cross-sib-ok")
									}),
								)
							},
							func(_ error, _ func()) Element { return Div().ID("r5-cross-outer-fb") },
						).ID("r5-cross-outer-eb").OnError(func(err error) { outerErr = err })
					},
				}).ID("r5-cross-vs-outer").Style(NewStyle().Width(110).Grow(1).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  2,
							ItemExtent: 10,
							BuildItem: func(vc *VirtualScrollContext, idx int) Element {
								if idx == 0 {
									return Div().Ref(dupRef)
								}
								if triggerEscape.Get(vc) {
									return Div().Ref(dupRef)
								}
								return Div().ID("r5-cross-trig-ok")
							},
						}).Style(vsBoxStyle(110, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("r5-cross-trig-fb").Style(vsBoxStyle(110, 40)) },
				).ID("r5-cross-trig-eb"),
			).Style(vsBoxStyle(110, 100)),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: trip inner-eb while modal active -> captures faultModal.
		hc.Run(func(any) { innerBoom.Set(true) })
		if retryInner == nil {
			t.Fatal("expected retryInner captured")
		}
		tr := hc.liveTree()
		innerID, err := tr.lookupByID("r5-cross-inner-eb")
		if err != nil {
			t.Fatalf("lookup r5-cross-inner-eb: %v", err)
		}
		if fm := tr.arena.resolve(innerID).boundaryCold().faultModal; fm == nil {
			t.Fatal("expected inner-eb to hold faultModal before retry")
		}

		// Frame 3: Pass 1 recovers inner-eb in VS_inner (Tx 1), sibling VS_trigger escapes & shrinks VS_outer,
		// Pass 2 runs VS_outer (Tx 2) with production-seeded priorRecoveredFaultBoundaries -> callInBoundary panic!
		hc.Run(func(any) {
			hc.app.Batch(func() {
				innerShowModal.Set(false)
				innerBoom.Set(false)
				retryInner()
				triggerEscape.Set(true)
			})
		})
		if innerRecoveredBuilds == 0 {
			t.Fatal("expected inner-eb to rebuild its recovered body in Pass 1 (Tx 1)")
		}
		if outerErr == nil || !strings.Contains(outerErr.Error(), "r5-cross-outer-pass2-call-in-boundary") {
			t.Fatalf("expected outer-eb to catch Pass 2 callInBoundary panic, got %v", outerErr)
		}
		outerID, err := tr.lookupByID("r5-cross-outer-eb")
		if err != nil {
			t.Fatalf("lookup r5-cross-outer-eb: %v", err)
		}
		if fm := tr.arena.resolve(outerID).boundaryCold().faultModal; fm != nil {
			t.Fatalf("Pass 2 callInBoundary MUST NOT inherit stale faultModal from Pass 1 recovered inner-eb, got %+v", fm)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("escape-frame VerifyIncremental failed: %v", err)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-settle VerifyIncremental failed: %v", err)
		}
	})

	t.Run("p2_dual_modal_presample_priority_order_matches_oracle", func(t *testing.T) {
		// Two active modal overlays inside escaping VirtualScroll rows with distinct (openSeq, declIdx, scrim, private, dismissOnEscape):
		//  - Row 0 Modal A (opened Frame 1 -> lower openSeq & declIdx): Scrim=true, DismissOnEscape=true, Private=false
		//  - Row 1 Modal B (opened Frame 2 -> higher openSeq & declIdx): Scrim=false, DismissOnEscape=false, Private=true
		// Frame 3: Row 2 escapes Phase B via errDuplicateRef -> outer-eb MUST pick higher-priority Modal B's primary
		// policy (dismissOnEscape=false) while merging scrim=true (from A) and private=true (from B), matching Oracle!
		showModalB := NewState(false)
		escapeNow := NewState(false)
		sharedRef := NewRef()
		var outerErr error
		dismissA := func(*Cx) {}
		dismissB := func(*Cx) {}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  3,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							switch idx {
							case 0:
								return Column(
									Div().Ref(sharedRef),
									Overlay(OverlaySpec{
										Modal:           true,
										Scrim:           true,
										DismissOnEscape: true,
										OnDismiss:       dismissA,
										Content:         func(*Cx) Element { return Div().ID("r5-dual-modal-a") },
									}),
								)
							case 1:
								if showModalB.Get(vc) {
									return Overlay(OverlaySpec{
										Modal:           true,
										Scrim:           false,
										DismissOnEscape: false,
										OnDismiss:       dismissB,
										Content:         func(*Cx) Element { return Div().ID("r5-dual-modal-b").Private() },
									})
								}
								return Div().ID("r5-dual-row1-idle")
							default:
								if escapeNow.Get(vc) {
									return Div().Ref(sharedRef)
								}
								return Div().ID("r5-dual-row2-ok")
							}
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("r5-dual-outer-fb") },
			).ID("r5-dual-outer-eb").OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: open Modal B so it gets strictly higher openSeq & declIdx than Modal A.
		hc.Run(func(any) { showModalB.Set(true) })
		if _, err := hc.liveTree().lookupByID("r5-dual-modal-b"); err != nil {
			t.Fatalf("expected Modal B mounted on Frame 2: %v", err)
		}

		// Frame 3: escape VS Phase B -> pre-samples BOTH Modal A and Modal B via overlayPriorityKey!
		hc.Run(func(any) { escapeNow.Set(true) })
		if !errors.Is(outerErr, errDuplicateRef) {
			t.Fatalf("expected errDuplicateRef escape, got %v", outerErr)
		}
		tr := hc.liveTree()
		outerID, err := tr.lookupByID("r5-dual-outer-eb")
		if err != nil {
			t.Fatalf("lookup r5-dual-outer-eb: %v", err)
		}
		fm := tr.arena.resolve(outerID).boundaryCold().faultModal
		if fm == nil {
			t.Fatal("expected non-nil faultModal on outer-eb")
		}
		if fm.dismissOnEscape {
			t.Fatalf("expected higher-priority Modal B selected (dismissOnEscape=false), got %+v", fm)
		}
		if !fm.scrim || !fm.private {
			t.Fatalf("expected merged scrim=true (Modal A) and private=true (Modal B), got %+v", fm)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("escape-frame VerifyIncremental failed: %v", err)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-settle VerifyIncremental failed: %v", err)
		}
	})
}

func TestVirtualScrollR6FinalClosure(t *testing.T) {
	plain := NewStyle().Width(120).Height(80).Build()

	// P1-1: Cx.WindowScale() must record verifyShadow read in verifyArena so Cold Oracle matches.
	t.Run("P1_1_WindowScale_VerifyIncremental", func(t *testing.T) {
		var observedScale float32
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  4,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, idx int) Element {
					sc := vc.Cx().WindowScale()
					if idx == 0 {
						observedScale = sc
					}
					return Div().ID("r6-scale-row-" + strconv.Itoa(idx) + "-" + strconv.Itoa(int(sc)))
				},
			}).Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			Scale:                1,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		if observedScale != 1 {
			t.Fatalf("initial WindowScale = %v, want 1", observedScale)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial VerifyIncremental failed: %v", err)
		}

		hc.Resize(140, 80, 2)
		if observedScale != 2 {
			t.Fatalf("resized WindowScale = %v, want 2", observedScale)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("resize-frame VerifyIncremental failed: %v", err)
		}
		if _, err := hc.Inspect("r6-scale-row-0-2"); err != nil {
			t.Fatalf("expected row rebuilt for scale 2: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-resize VerifyIncremental failed: %v", err)
		}
	})

	// P1-2: Topology A modal in faultDismissRetrying whose VS in-row ErrorBoundary refails
	// during runPostLayoutPhaseForDomain must force-dismiss the modal instead of leaving it active.
	t.Run("P1_2_TopologyA_Retrying_VS_InRow_Boundary_Refail", func(t *testing.T) {
		var retryFn func()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Modal:           true,
				Scrim:           true,
				DismissOnEscape: true,
				OnDismiss: func(*Cx) {
					if retryFn != nil {
						retryFn()
					}
				},
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  3,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								return ErrorBoundary(
									func(*Cx) Element { panic("r6-vs-inrow-persistent-boom") },
									func(_ error, retry func()) Element {
										if retryFn == nil {
											retryFn = retry
										}
										return Div().ID("r6-vs-inrow-fb")
									},
								)
							}
							return Div().ID("r6-vs-ok-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(120, 60))
				},
			}),
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		if !hc.ModalActive() {
			t.Fatal("expected initial Topology A fault modal active")
		}
		ovNode := findOverlayHost(hc.liveTree().rootNode())
		if ovNode == nil || ovNode.overlayCold() == nil || !ovNode.overlayCold().faultActive {
			t.Fatalf("expected active fault overlay, got %v", ovNode)
		}
		if retryFn == nil {
			t.Fatal("expected in-row ErrorBoundary retry callback captured")
		}

		// Pressing Escape calls OnDismiss -> retryFn() -> faultDismissRetrying.
		// On next frame VS row 0 refails inside runPostLayoutPhaseForDomain -> must force-dismiss.
		hc.win.sendKey(KeyEvent{Key: KeyEscape})
		hc.Frame()
		if hc.ModalActive() || ovNode.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("expected Topology A modal force-dismissed after VS in-row refail: active=%v phase=%d",
				hc.ModalActive(), ovNode.overlayCold().faultDismiss)
		}
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("force-dismiss VerifyIncremental failed: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-dismiss VerifyIncremental failed: %v", err)
		}
	})

	// P1-3: Overlay failure entries (Style / Layout / Paint / CleanDescendant) and
	// recoverBoundaryTxCascade must preserve .Private() from both bn.children and panicking fallback.
	t.Run("P1_3_OverlayFault_PrivatePreserved_Style_Layout_Paint_CleanScan", func(t *testing.T) {
		// (a) Style cascade: M1 -> BN_mid(fallback creates .Private() then panics) -> BN_outer.
		crashStyle := NewState(false)
		hcStyle := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(plain).Paint(PaintBindings{
										Background: NewComputed(func(rc ReadContext) Color {
											if crashStyle.Get(rc) {
												panic("r6-style-mid-boom")
											}
											return ColorSurface
										}),
									})
								},
								func(error, func()) Element {
									return Column(
										Div().Private().Style(plain),
										Func(func(*Cx) Element { panic("r6-style-mid-fb-boom") }),
									)
								},
							)
						},
					})
				},
				func(error, func()) Element { return Div().ID("r6-style-outer-fb") },
			).ID("r6-style-outer-eb"),
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcStyle.Close()
		hcStyle.Run(func(any) { crashStyle.Set(true) })
		outerStyleID, err := hcStyle.liveTree().lookupByID("r6-style-outer-eb")
		if err != nil {
			t.Fatalf("lookup r6-style-outer-eb: %v", err)
		}
		if fm := hcStyle.liveTree().arena.resolve(outerStyleID).boundaryCold().faultModal; fm == nil || !fm.private {
			t.Fatalf("style cascade must preserve .Private() from panicking fallback, got %+v", fm)
		}
		if err := hcStyle.VerifyIncremental(); err != nil {
			t.Fatalf("style cascade VerifyIncremental failed: %v", err)
		}

		// (b) Layout panic inside .Private() modal overlay (layoutAndPlaceOverlay),
		// with .Private() inside a failing mid ErrorBoundary so only entry pre-sampling preserves Private.
		crashLayout := NewState(false)
		hcLayout := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(cx *Cx) Element {
							txt := "measure-target"
							if crashLayout.Get(cx) {
								txt = "measure-boom"
							}
							return ErrorBoundary(
								func(*Cx) Element {
									return Column(
										Div().Private().Style(vsBoxStyle(40, 20)),
										Text(txt).ID("r6-layout-ov-leaf"),
									)
								},
								func(error, func()) Element {
									panic("r6-layout-mid-fb-boom")
								},
							)
						},
					})
				},
				func(error, func()) Element { return Div().ID("r6-layout-outer-fb") },
			).ID("r6-layout-outer-eb"),
			Width:                200,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcLayout.Close()
		hcLayout.liveTree().leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if crashLayout.Peek() {
				if n := hcLayout.liveTree().arena.resolve(id); n != nil && n.cold != nil && n.cold.explicitID == "r6-layout-ov-leaf" {
					panic("r6-layout-ov-boom")
				}
			}
			return layout.Size[float32]{}, false
		}
		hcLayout.Run(func(any) {
			crashLayout.Set(true)
		})
		outerLayoutID, err := hcLayout.liveTree().lookupByID("r6-layout-outer-eb")
		if err != nil {
			t.Fatalf("lookup r6-layout-outer-eb: %v", err)
		}
		if fm := hcLayout.liveTree().arena.resolve(outerLayoutID).boundaryCold().faultModal; fm == nil || !fm.private {
			t.Fatalf("layout panic in modal must preserve .Private(), got %+v", fm)
		}

		// (c) Paint cascade: M1 -> BN_mid(Paint panics -> fallback builds .Private() whose PaintBindings panics
		// during runFallbackStyleScoped -> runFallbackInPaintTxCascade defer marks failingPrivate ->
		// bubbles to paintOverlayLayerTx -> BN_outer).
		crashPaint := NewState(false)
		hcPaint := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Canvas(func(*Painter) {
										if crashPaint.Peek() {
											panic("r6-paint-mid-boom")
										}
									}).Style(vsBoxStyle(40, 20))
								},
								func(error, func()) Element {
									return Column(
										Div().Private().Style(vsBoxStyle(20, 10)),
										Div().Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
											Background: NewComputed(func(ReadContext) Color {
												panic("r6-paint-mid-fb-style-boom")
											}),
										}),
									)
								},
							)
						},
					})
				},
				func(error, func()) Element { return Div().ID("r6-paint-outer-fb") },
			).ID("r6-paint-outer-eb"),
			Width:                200,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcPaint.Close()
		hcPaint.Run(func(any) {
			crashPaint.Set(true)
			ov := findOverlayHost(hcPaint.liveTree().rootNode())
			ov.overlayCold().ovDirty |= ovDirtyPaint
			hcPaint.liveTree().markOverlaySubDirty(ov)
			hcPaint.win.pipeline.render.visualStale = true
		})
		outerPaintID, err := hcPaint.liveTree().lookupByID("r6-paint-outer-eb")
		if err != nil {
			t.Fatalf("lookup r6-paint-outer-eb: %v", err)
		}
		if fm := hcPaint.liveTree().arena.resolve(outerPaintID).boundaryCold().faultModal; fm == nil || !fm.private {
			t.Fatalf("paint cascade must preserve .Private() from fallback defer, got %+v", fm)
		}

		// (d) verifyCleanOverlayDescendants: clean modal M1 has .Private() + Ref rDup;
		// main tree steals rDup on Frame 2 -> verifyCleanOverlayDescendants fails -> BN_outer captures Private.
		rDup := NewRef()
		stealDup := NewState(false)
		hcClean := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					if stealDup.Get(cx) {
						return Div().Ref(rDup).ID("r6-clean-steal")
					}
					return Div().ID("r6-clean-idle")
				}),
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Content: func(*Cx) Element {
								return Div().Private().Ref(rDup).Style(vsBoxStyle(40, 20))
							},
						})
					},
					func(error, func()) Element { return Div().ID("r6-clean-outer-fb") },
				).ID("r6-clean-outer-eb"),
			),
			Width:                200,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcClean.Close()
		hcClean.Run(func(any) { stealDup.Set(true) })
		outerCleanID, err := hcClean.liveTree().lookupByID("r6-clean-outer-eb")
		if err != nil {
			t.Fatalf("lookup r6-clean-outer-eb: %v", err)
		}
		if fm := hcClean.liveTree().arena.resolve(outerCleanID).boundaryCold().faultModal; fm == nil || !fm.private {
			t.Fatalf("verifyCleanOverlayDescendants must preserve .Private(), got %+v", fm)
		}
		if err := hcClean.VerifyIncremental(); err != nil {
			t.Fatalf("verifyCleanOverlayDescendants VerifyIncremental failed: %v", err)
		}
	})

	// P1-4: Main-tree non-modal mid boundary (recordedPurged == false) must preserve purgedFaultMeta
	// across Style, Layout, and Paint cascades so outer modal-owning boundary suppresses TriggerRef.
	t.Run("P1_4_MainTree_NonModal_MidBoundary_PurgedFaultMeta_Preserved", func(t *testing.T) {
		for _, mode := range []string{"style", "layout", "paint"} {
			t.Run(mode, func(t *testing.T) {
				rOrig := NewRef()
				rFb := NewRef()
				crash := NewState(false)
				m2Pt := Point{X: 16, Y: 16}
				m3Pt := Point{X: 120, Y: 16}
				useVerify := mode == "style"
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						ErrorBoundary(
							func(*Cx) Element {
								return Column(
									Overlay(OverlaySpec{
										Modal: true,
										Scrim: true,
										Content: func(*Cx) Element {
											return Div().Style(vsBoxStyle(60, 30)).ID("r6-p14-m1-" + mode)
										},
									}),
									// Main-tree mid boundary with NO modal inside (recordedPurged == false).
									ErrorBoundary(
										func(cx *Cx) Element {
											switch mode {
											case "style":
												return Div().Ref(rOrig).Style(vsBoxStyle(40, 20)).Paint(PaintBindings{
													Background: NewComputed(func(rc ReadContext) Color {
														if crash.Get(rc) {
															panic("r6-p14-style-boom")
														}
														return ColorSurface
													}),
												})
											case "layout":
												txt := "p14-layout-leaf"
												if crash.Get(cx) {
													txt = "p14-layout-leaf-boom"
												}
												return Column(
													Div().Ref(rOrig).Style(vsBoxStyle(20, 10)),
													Text(txt).ID("r6-p14-layout-leaf"),
												).ID("r6-p14-layout-mid")
											default:
												return Column(
													Div().Ref(rOrig).Style(vsBoxStyle(20, 10)),
													Canvas(func(*Painter) {
														if crash.Peek() {
															panic("r6-p14-paint-boom")
														}
													}).Style(vsBoxStyle(20, 10)),
												).ID("r6-p14-paint-mid")
											}
										},
										func(error, func()) Element {
											if mode == "paint" {
												// Succeeds in recoverBoundaryTxCascade, then panics in runFallbackStyleScoped
												// so runFallbackInPaintTxCascade defer captures rFb into capCtx.
												return Column(
													Div().Ref(rFb).Style(vsBoxStyle(20, 10)),
													Div().Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
														Background: NewComputed(func(ReadContext) Color {
															panic("r6-p14-paint-fb-style-boom")
														}),
													}),
												)
											}
											return Column(
												Div().Ref(rFb).Style(vsBoxStyle(20, 10)),
												Func(func(*Cx) Element { panic("r6-p14-mid-fb-boom") }),
											)
										},
									),
								)
							},
							func(error, func()) Element { return Div().ID("r6-p14-outer-fb-" + mode) },
						),
						Overlay(OverlaySpec{
							Modal:      true,
							TriggerRef: rOrig,
							Position:   &m2Pt,
							Content:    func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)).ID("r6-p14-m2-" + mode) },
						}),
						Overlay(OverlaySpec{
							Modal:      true,
							TriggerRef: rFb,
							Position:   &m3Pt,
							Content:    func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)).ID("r6-p14-m3-" + mode) },
						}),
					),
					Width:                300,
					Height:               200,
					VerifyIncremental:    useVerify,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				if mode == "layout" {
					hc.liveTree().leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
						if crash.Peek() {
							n := hc.liveTree().arena.resolve(id)
							if n != nil && n.cold != nil && n.cold.explicitID == "r6-p14-layout-leaf" {
								panic("r6-p14-layout-boom")
							}
						}
						return layout.Size[float32]{}, false
					}
				}

				hc.Run(func(any) {
					crash.Set(true)
					switch mode {
					case "layout":
						id, _ := hc.liveTree().lookupByID("r6-p14-layout-leaf")
						hc.liveTree().markDirty(hc.liveTree().arena.resolve(id), dirtyLayout)
					case "paint":
						id, _ := hc.liveTree().lookupByID("r6-p14-paint-mid")
						hc.liveTree().markDirty(hc.liveTree().arena.resolve(id), dirtyPaint)
						hc.win.pipeline.render.visualStale = true
					}
				})

				tr := hc.liveTree()
				top := activeModalNode(tr)
				if top == nil || !top.overlayCold().faultBoundaryID.Valid() {
					t.Fatalf("mode=%s: expected outer synthetic fault modal active, got %v", mode, top)
				}
				for _, idName := range []string{"r6-p14-m2-" + mode, "r6-p14-m3-" + mode} {
					info, err := hc.Inspect(idName)
					if err != nil {
						t.Fatalf("mode=%s inspect %s: %v", mode, idName, err)
					}
					host := enclosingOverlay(tr.arena.resolve(NodeID(info.NodeID)))
					if host.overlayCold().isIndependentModal() || host.overlayCold().ownerModalID != top.id {
						t.Fatalf("mode=%s: %s must be suppressed by outer fault modal %d, got indep=%v owner=%d",
							mode, idName, top.id, host.overlayCold().isIndependentModal(), host.overlayCold().ownerModalID)
					}
				}
				if useVerify {
					if err := hc.VerifyIncremental(); err != nil {
						t.Fatalf("mode=%s VerifyIncremental failed: %v", mode, err)
					}
				}
			})
		}
	})

	// P1-5: Opt-in VirtualScrollContext.ScrollOffset() row tracking (main + overlay fast path + Oracle).
	t.Run("P1_5_ScrollOffset_OptIn_Rebuild_MainAndOverlay", func(t *testing.T) {
		ctrl := NewScrollController()
		readRow0 := NewState(true)
		var builds [4]int
		var lastRow0OffY float32
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ItemCount:  20,
				ItemExtent: 30,
				Overscan:   0,
				BuildItem: func(vc *VirtualScrollContext, idx int) Element {
					if idx < len(builds) && !vc.Cx().tree.arena.isVerifyArena {
						builds[idx]++
					}
					if idx == 0 && readRow0.Get(vc) {
						off := vc.ScrollOffset()
						lastRow0OffY = off.Y
						return Div().ID("r6-off-row0-" + strconv.Itoa(int(off.Y)))
					}
					return Div().ID("r6-off-row-" + strconv.Itoa(idx))
				},
			}).Style(vsBoxStyle(120, 90)),
			Width:                140,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		if lastRow0OffY != 0 {
			t.Fatalf("initial row0 offset = %v, want 0", lastRow0OffY)
		}
		// Move to Y=5 first so mountedRows = [0, 1, 2, 3] is established; then scroll 5 -> 10
		// keeping the exact same 4-row window so tryShortCircuitMountedWindow hits the readScrollOffset guard!
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 5}, ScrollOptions{}) })
		if lastRow0OffY != 5 {
			t.Fatalf("after scroll 5, row0 offset = %v, want 5", lastRow0OffY)
		}
		b0Before, b1Before := builds[0], builds[1]

		// Sub-row scroll within identical 4-row window [0..3]: ONLY row 0 (opt-in) rebuilds; row 1 has 0 rebuilds.
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 10}, ScrollOptions{}) })
		if lastRow0OffY != 10 {
			t.Fatalf("after scroll 10, row0 offset = %v, want 10", lastRow0OffY)
		}
		if builds[0] <= b0Before {
			t.Fatalf("row0 must rebuild when ScrollOffset changed: before=%d after=%d", b0Before, builds[0])
		}
		if builds[1] != b1Before {
			t.Fatalf("row1 (not reading ScrollOffset) must NOT rebuild: before=%d after=%d", b1Before, builds[1])
		}
		if _, err := hc.Inspect("r6-off-row0-10"); err != nil {
			t.Fatalf("expected updated row0 ID: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after opt-in rebuild failed: %v", err)
		}

		// Opt out row 0, then scroll again by 5px: neither row 0 nor row 1 rebuilds.
		hc.Run(func(any) { readRow0.Set(false) })
		b0OptOut, b1OptOut := builds[0], builds[1]
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 15}, ScrollOptions{}) })
		if builds[0] != b0OptOut || builds[1] != b1OptOut {
			t.Fatalf("after opting out ScrollOffset, neither row should rebuild: row0 %d->%d row1 %d->%d",
				b0OptOut, builds[0], b1OptOut, builds[1])
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after opt-out failed: %v", err)
		}

		// Overlay single-VS fast path must also reject short-circuit when entry.readScrollOffset && offset changed.
		ovCtrl := NewScrollController()
		var ovRow0Off float32
		hcOv := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						Controller: ovCtrl,
						ItemCount:  20,
						ItemExtent: 30,
						Overscan:   0,
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								off := vc.ScrollOffset()
								ovRow0Off = off.Y
								return Div().ID("r6-ov-off0-" + strconv.Itoa(int(off.Y)))
							}
							return Div().ID("r6-ov-off-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(120, 90))
				},
			}),
			Width:                160,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcOv.Close()
		// First wheel establishes 4-row window [0..3]; second sub-row wheel keeps identical [0..3] window
		// so canShortCircuitSingleOverlayVirtualScroll directly hits entry.readScrollOffset != sc.offset!
		hcOv.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 45, DeltaY: 5})
		hcOv.Frame()
		off1 := ovRow0Off
		hcOv.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 45, DeltaY: 5})
		hcOv.Frame()
		if ovRow0Off <= off1 {
			t.Fatalf("overlay VS row0 must rebuild on sub-row wheel within same window: off1=%v off2=%v", off1, ovRow0Off)
		}
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatalf("overlay VS ScrollOffset VerifyIncremental failed: %v", err)
		}
	})

	// P1-6: Round 0 must defer geometric scroll commands (IntoView / RevealFocus / ToNode + same-ctrl To)
	// when a dirty ancestor VirtualScroll has not yet placed Frame-N rows.
	t.Run("P1_6_Round0_Defer_DirtyAncestor_VS_Geometric_ScrollCmds", func(t *testing.T) {
		spacerH := NewState(float32(0))
		ctrl := NewScrollController()
		row2Ref := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					return Div().Style(vsBoxStyle(120, spacerH.Get(cx)))
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					ItemCount:  20,
					ItemExtent: 30,
					Overscan:   1,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						d := Div().ID("r6-defer-row-" + strconv.Itoa(idx)).Focusable(true)
						if idx == 2 {
							d = d.Ref(row2Ref)
						}
						return d
					},
				}).Style(vsBoxStyle(120, 60)),
			),
			Width:                140,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: shift VS host down by 80px (marks VS dirtyPostLayout) AND queue isolated
		// ScrollTo(300) + ScrollToNode(row2) (with NO compensating ScrollIntoView!) on the same ctrl.
		// Round 0 must defer both ctrl commands (keeping supersede order) until Round 1,
		// after Step B places rows at their new Frame-2 Y coordinates!
		toNodeSettled := false
		toSuperseded := true
		hc.Run(func(any) {
			cx := hc.liveTree().baseCx()
			spacerH.Set(80)
			ctrl.ScrollTo(cx, Point{Y: 300}, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { toSuperseded = ok },
			})
			row2ID, _ := hc.liveTree().lookupByID("r6-defer-row-2")
			ctrl.ScrollToNode(cx, row2ID, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { toNodeSettled = ok },
			})
		})
		// Viewport is 60px tall, row 2 spans [60, 90] in VS content space -> minimal reveal offset is 30 (NOT 110!).
		if !toNodeSettled || toSuperseded {
			t.Fatalf("expected ScrollTo superseded=false and ScrollToNode settled=true, got to=%v toNode=%v", toSuperseded, toNodeSettled)
		}
		if got := ctrl.Offset().Y; got != 30 {
			t.Fatalf("after same-frame host shift + isolated ScrollToNode, offset.Y = %v, want 30", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-6 isolated ScrollToNode VerifyIncremental failed: %v", err)
		}

		// Reset offset back to 0, then mark VS dirtyPostLayout (without geometry change so Round 0 Step B
		// hits short-circuit with stepProgressed==false) while firing ScrollIntoView(row2):
		// cmdDeferred must force Round 1 so offset genuinely moves 0 -> 30!
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 0}, ScrollOptions{}) })
		if got := ctrl.Offset().Y; got != 0 {
			t.Fatalf("reset offset.Y = %v, want 0", got)
		}
		intoViewSettled := false
		hc.Run(func(any) {
			cx := hc.liveTree().baseCx()
			vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
			hc.liveTree().markDirty(vsNode, dirtyPostLayout)
			row2Ref.ScrollIntoView(cx, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { intoViewSettled = ok },
			})
		})
		if !intoViewSettled || ctrl.Offset().Y != 30 {
			t.Fatalf("short-circuit dirty VS defer must advance offset 0 -> 30 and settle true, got settled=%v offset.Y=%v",
				intoViewSettled, ctrl.Offset().Y)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-6 short-circuit VerifyIncremental failed: %v", err)
		}

		// Also exercise hasDeferredScrollAncestor (both true & false) and FlashScrollbars non-deferral.
		outerWrapCtrl := NewScrollController()
		sibRef := NewRef()
		indepRef := NewRef()
		vsRowRef := NewRef()
		hcMix := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Ref(indepRef).ID("r6-defer-indep").Style(vsBoxStyle(40, 10)),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerWrapCtrl,
					Child: Column(
						Div().Ref(sibRef).ID("r6-defer-sib").Style(vsBoxStyle(100, 20)),
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  6,
							ItemExtent: 20,
							BuildItem: func(_ *VirtualScrollContext, idx int) Element {
								d := Div().ID("r6-mix-row-" + strconv.Itoa(idx))
								if idx == 0 {
									d = d.Ref(vsRowRef)
								}
								return d
							},
						}).Style(vsBoxStyle(100, 40)),
					),
				}).Style(vsBoxStyle(100, 50)),
			),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcMix.Close()
		hcMix.Run(func(any) {
			cx := hcMix.liveTree().baseCx()
			vsNode := findFirstVirtualScrollNode(hcMix.liveTree().rootNode())
			hcMix.liveTree().markDirty(vsNode, dirtyPostLayout)
			vsRowRef.ScrollIntoView(cx, ScrollOptions{})
			sibRef.ScrollIntoView(cx, ScrollOptions{})
			indepRef.ScrollIntoView(cx, ScrollOptions{})
			outerWrapCtrl.FlashScrollbars(cx)
		})
		if err := hcMix.VerifyIncremental(); err != nil {
			t.Fatalf("P1-6 mixed-defer VerifyIncremental failed: %v", err)
		}
	})

	// P1-7: scrollCmdToNode must preproject intermediate VirtualScroll ancestors and skip on intermediate panic.
	t.Run("P1_7_ScrollToNode_Intermediate_VS_Preproject_And_PanicSkip", func(t *testing.T) {
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		innerCount := NewState(20)
		innerPanic := NewState(false)
		var outerErr error
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					cnt := innerCount.Get(cx)
					boom := innerPanic.Get(cx)
					return ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: outerCtrl,
						Child: Column(
							Div().Style(vsBoxStyle(120, 40)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								Controller: innerCtrl,
								ItemCount:  cnt,
								ItemExtentAt: func(i int) float32 {
									if boom {
										panic("r6-p17-inter-vs-boom")
									}
									return 20
								},
								BuildItem: func(_ *VirtualScrollContext, idx int) Element {
									return Div().ID("r6-p17-inner-row-" + strconv.Itoa(idx))
								},
							}).Style(vsBoxStyle(120, 80)),
							Div().Style(vsBoxStyle(120, 120)),
						),
					}).Style(vsBoxStyle(120, 100))
				},
				func(error, func()) Element { return Div().ID("r6-p17-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Scroll inner VS to 200 so row 10 is mounted; then issue outerCtrl.ScrollToNode(row10)
		// -> preprojects intermediate inner VS!
		hc.Run(func(any) { innerCtrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 200}, ScrollOptions{}) })
		row10ID, err := hc.liveTree().lookupByID("r6-p17-inner-row-10")
		if err != nil {
			t.Fatalf("lookup r6-p17-inner-row-10: %v", err)
		}
		// Keep inner VS clean while firing outerCtrl.ScrollToNode so Round 0 preprojects intermediate inner VS directly.
		hc.Run(func(any) { outerCtrl.ScrollToNode(hc.liveTree().baseCx(), row10ID, ScrollOptions{}) })
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-7 preproject VerifyIncremental failed: %v", err)
		}

		// Now arm intermediate inner VS ItemExtentAt panic WITHOUT dirtying inner VS via specDirty
		// (only invalidating extentsValid so Round 0 does NOT defer outerCtrl.ScrollToNode, forcing
		// preprojectScrollCommandContainers -> cmdSkippedNodes -> isScrollCmdSkipped(scrollCmdToNode)
		// -> hasSkippedVirtualAncestor!).
		innerVSNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		hc.Run(func(any) {
			innerPanic.Set(true)
		})
		if outerErr == nil || !strings.Contains(outerErr.Error(), "r6-p17-inter-vs-boom") {
			t.Fatalf("expected outer ErrorBoundary to catch intermediate VS panic, got %v", outerErr)
		}
		if _, err := hc.Inspect("r6-p17-fb"); err != nil {
			t.Fatalf("expected fallback mounted after intermediate VS panic: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-7 panic-skip VerifyIncremental failed: %v", err)
		}

		// Dedicated direct check for clean intermediate VS panic during Round 0 preproject + isScrollCmdSkipped:
		_ = innerVSNode
		var boomExtent bool
		outerCtrl2 := NewScrollController()
		innerCtrl2 := NewScrollController()
		row0SkipRef := NewRef()
		var outerErr2 error
		hcSkip := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: outerCtrl2,
						Child: Column(
							Div().Style(vsBoxStyle(120, 40)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								Controller: innerCtrl2,
								ItemCount:  20,
								ItemExtentAt: func(int) float32 {
									if boomExtent {
										panic("r6-p17-clean-inter-boom")
									}
									return 20
								},
								BuildItem: func(_ *VirtualScrollContext, idx int) Element {
									d := Div().ID("r6-p17-skip-row-" + strconv.Itoa(idx))
									if idx == 0 {
										d = d.Ref(row0SkipRef)
									}
									return d
								},
							}).Style(vsBoxStyle(120, 80)),
							Div().Style(vsBoxStyle(120, 120)),
						),
					}).Style(vsBoxStyle(120, 100))
				},
				func(error, func()) Element { return Div().ID("r6-p17-skip-fb") },
			).OnError(func(err error) { outerErr2 = err }),
			Width:                140,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcSkip.Close()
		row0SkipID, err := hcSkip.liveTree().lookupByID("r6-p17-skip-row-0")
		if err != nil {
			t.Fatalf("lookup r6-p17-skip-row-0: %v", err)
		}
		// Keep innerVS clean (no dirtyPostLayout / specDirty) while invalidating extentsValid so Round 0
		// Step A preprojects innerVS, catches boomExtent into cmdSkippedNodes, and isScrollCmdSkipped
		// skips outerCtrl2.ScrollToNode(row0SkipID) (leaving outerCtrl2 unscrolled and settling false).
		innerVS2 := findFirstVirtualScrollNode(hcSkip.liveTree().rootNode())
		boomExtent = true
		innerVS2.virtualCold().extentsValid = false
		settled := true
		settledCalled := false
		hcSkip.Run(func(any) {
			cx := hcSkip.liveTree().baseCx()
			outerCtrl2.ScrollToNode(cx, row0SkipID, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) {
					settledCalled = true
					settled = ok
				},
			})
			// Exercise isIntoViewCmdKind, non-ScrollToNode, and !same branches in isScrollCmdSkipped while skipped is non-empty.
			row0SkipRef.ScrollIntoView(cx, ScrollOptions{})
			outerCtrl2.ScrollToNode(cx, NodeID(999999), ScrollOptions{})
			outerCtrl2.FlashScrollbars(cx)
		})
		if !settledCalled || settled {
			t.Fatalf("expected skipped scrollCmdToNode to settle false, got called=%v settled=%v", settledCalled, settled)
		}
		if outerCtrl2.Offset().Y != 0 {
			t.Fatalf("expected skipped outerCtrl2 offset unchanged (0), got %v", outerCtrl2.Offset().Y)
		}
		_ = outerErr2
	})

	// P2-1: Main-domain Phase A (planSingleContainerPhaseA and projectVirtualScrollMetricsForCmd)
	// must run ItemExtentAt / ItemKey inside phaseBuild so Signal writes panic with lifecyclePhaseError.
	t.Run("P2_1_MainDomain_PhaseA_PhaseBuild_Guard", func(t *testing.T) {
		for _, sub := range []string{"plan_ItemExtentAt", "plan_ItemKey", "cmd_preproject_ItemExtentAt"} {
			t.Run(sub, func(t *testing.T) {
				sig := NewState(0)
				triggerWrite := NewState(false)
				ctrl := NewScrollController()
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						ItemCount:  10,
						ItemExtentAt: func(int) float32 {
							if (sub == "plan_ItemExtentAt" || sub == "cmd_preproject_ItemExtentAt") && triggerWrite.Peek() {
								sig.Set(1)
							}
							return 20
						},
						ItemKey: func(i int) string {
							if sub == "plan_ItemKey" && triggerWrite.Peek() {
								sig.Set(1)
							}
							return "k-" + strconv.Itoa(i)
						},
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								_ = sig.Get(vc)
							}
							return Div().ID("r6-p21-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(120, 60)),
					Width:                140,
					Height:               80,
					VerifyIncremental:    false,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				var caught any
				func() {
					defer func() { caught = recover() }()
					hc.Run(func(any) {
						triggerWrite.Set(true)
						vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
						vsNode.virtualCold().specDirty = true
						hc.liveTree().markDirty(vsNode, dirtyPostLayout)
						if sub == "cmd_preproject_ItemExtentAt" {
							ctrl.ScrollToIndex(hc.liveTree().baseCx(), 5, ScrollOptions{})
						}
					})
				}()
				if _, ok := caught.(lifecyclePhaseError); !ok {
					t.Fatalf("sub=%s: expected uncatchable lifecyclePhaseError, got %T (%v)", sub, caught, caught)
				}
			})
		}
	})

	// P2-2: Private content inside a nested non-modal child Overlay must NOT pollute outer non-private modal.
	t.Run("P2_2_NestedNonModalPrivate_NoOuterModalPollution", func(t *testing.T) {
		escapeNow := NewState(false)
		rDup := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 25,
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									if idx == 0 {
										return Column(
											Div().Ref(rDup),
											Overlay(OverlaySpec{
												Modal: false,
												Content: func(*Cx) Element {
													return Div().Private().ID("r6-p22-nested-nonmodal-priv")
												},
											}),
										)
									}
									if escapeNow.Get(vc) {
										return Div().Ref(rDup)
									}
									return Div().ID("r6-p22-row1")
								},
							}).Style(vsBoxStyle(120, 60))
						},
					})
				},
				func(error, func()) Element { return Div().ID("r6-p22-outer-fb") },
			).ID("r6-p22-outer-eb"),
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Run(func(any) { escapeNow.Set(true) })
		outerID, err := hc.liveTree().lookupByID("r6-p22-outer-eb")
		if err != nil {
			t.Fatalf("lookup r6-p22-outer-eb: %v", err)
		}
		fm := hc.liveTree().arena.resolve(outerID).boundaryCold().faultModal
		if fm == nil {
			t.Fatal("expected faultModal captured on outer-eb")
		}
		if fm.private {
			t.Fatalf("nested non-modal .Private() must NOT pollute outer non-private modal: %+v", fm)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-2 VerifyIncremental failed: %v", err)
		}

		// Direct white-box verification of localStHasPrivateInLayer with nested-layer .Private() nodes
		// present in claimedOrder / detachedRoots (cannot pollute outer host layer).
		outerOv := &RenderNode{kind: kindOverlay}
		vsHost := &RenderNode{kind: kindVirtualScroll, parentPtr: outerOv}
		nestedOv := &RenderNode{kind: kindOverlay, parentPtr: vsHost}
		nestedPriv := &RenderNode{kind: kindDiv, parentPtr: nestedOv, flags: flagOwnPrivate}
		outerPriv := &RenderNode{kind: kindDiv, parentPtr: vsHost, flags: flagOwnPrivate}
		stNestedClaimed := &phase1State{claimedOrder: []*RenderNode{nestedPriv}}
		if localStHasPrivateInLayer(outerOv, vsHost, stNestedClaimed) {
			t.Fatal("localStHasPrivateInLayer must ignore nested-layer .Private() in claimedOrder for outerOv")
		}
		if !localStHasPrivateInLayer(nestedOv, nestedOv, stNestedClaimed) {
			t.Fatal("localStHasPrivateInLayer must detect nested-layer .Private() for nestedOv itself")
		}
		stNestedDetached := &phase1State{detachedRoots: []*RenderNode{nestedPriv}}
		if localStHasPrivateInLayer(outerOv, vsHost, stNestedDetached) {
			t.Fatal("localStHasPrivateInLayer must ignore nested-layer .Private() in detachedRoots for outerOv")
		}
		stOuterDetached := &phase1State{detachedRoots: []*RenderNode{outerPriv}}
		if !localStHasPrivateInLayer(outerOv, vsHost, stOuterDetached) {
			t.Fatal("localStHasPrivateInLayer must detect same-layer .Private() in detachedRoots")
		}
	})

	// P2-3: Huge totalMain > math.MaxFloat32 keeps un-clamped maxLogical64 so atBottom is not falsely triggered.
	t.Run("P2_3_HugeTotalExtent_MaxLogical64_NoFalseAtBottom", func(t *testing.T) {
		vc := newVirtualScrollCold()
		vc.itemCount = 1_000_000
		vc.itemExtent = 1e35 // totalMain = 1e41 >> math.MaxFloat32 (~3.4e38)
		sc := &scrollCold{canScrollY: true}
		placed := virtualScrollPlacedSnapshot{
			viewport: Size{Width: 100, Height: 100},
		}
		geom := computeVirtualAxisGeom(vc, sc, placed, nil)
		if geom.maxLogical <= float64(math.MaxFloat32) {
			t.Fatalf("geom.maxLogical = %g, want > math.MaxFloat32 (%g)", geom.maxLogical, float64(math.MaxFloat32))
		}
		if geom.maxMain32 != math.MaxFloat32 {
			t.Fatalf("geom.maxMain32 = %g, want math.MaxFloat32", geom.maxMain32)
		}
		// At logical offset == math.MaxFloat32, atBottom must be false (not clamped to last items with huge blank gap).
		win := computeVirtualWindow(vc, nil, float64(math.MaxFloat32), geom.maxLogical, 100, 0, 0, 0, false, 0, -1, nil)
		if win.hasWindow && win.winEnd == vc.itemCount-1 {
			t.Fatalf("at offset MaxFloat32 < maxLogical64, must not falsely snap to last item: %+v", win)
		}
	})

	// P2-4: firstVisualRowNode must skip Overlay roots and leading Overlay children inside transparent hosts.
	t.Run("P2_4_FirstVisualRowNode_OverlayRoot_And_TransparentHostLeadingOverlay", func(t *testing.T) {
		tick := NewState(0)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  3,
				ItemExtent: 25,
				BuildItem: func(vc *VirtualScrollContext, idx int) Element {
					switch idx {
					case 0:
						return Overlay(OverlaySpec{
							Content: func(*Cx) Element { return Div().ID("r6-p24-ov0") },
						})
					case 1:
						return ErrorBoundary(
							func(*Cx) Element {
								return Fragment(
									Overlay(OverlaySpec{
										Content: func(*Cx) Element { return Div().ID("r6-p24-ov1") },
									}),
									Div().ID("r6-p24-vis1").Style(vsBoxStyle(100, 25)),
								)
							},
							func(error, func()) Element { return Div() },
						)
					default:
						return Div().ID("r6-p24-row2-" + strconv.Itoa(tick.Get(vc)))
					}
				},
			}).Style(vsBoxStyle(120, 80)),
			Width:                140,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		rows := vsNode.virtualCold().mountedRows
		if len(rows) != 3 {
			t.Fatalf("mountedRows = %d, want 3", len(rows))
		}
		if rows[0].hasLayoutBox {
			t.Fatal("Overlay-only row 0 must have hasLayoutBox=false")
		}
		if !rows[1].hasLayoutBox {
			t.Fatal("transparent host row 1 with leading Overlay + Div must locate Div and set hasLayoutBox=true")
		}

		// Trigger non-short-circuit reuse of rows 0 & 1 by dirtying only row 2.
		hc.Run(func(any) { tick.Set(1) })
		rowsAfter := vsNode.virtualCold().mountedRows
		if rowsAfter[0].hasLayoutBox || !rowsAfter[1].hasLayoutBox {
			t.Fatalf("reuse broke layoutBox state: row0=%v row1=%v", rowsAfter[0].hasLayoutBox, rowsAfter[1].hasLayoutBox)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-4 VerifyIncremental failed: %v", err)
		}
	})

	// P2-6: ScrollToNode / ScrollIntoView / RevealFocus targeting a zero-extent pinned row must preserve pinnedTargetIdx.
	t.Run("P2_6_ZeroExtentRow_PinPreserved_On_ScrollCmds", func(t *testing.T) {
		ctrl := NewScrollController()
		zeroRef := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				ItemCount:  10,
				ItemExtentAt: func(i int) float32 {
					if i == 5 {
						return 0
					}
					return 20
				},
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					d := Div().ID("r6-p26-row-" + strconv.Itoa(idx)).Focusable(true)
					if idx == 5 {
						d = d.Ref(zeroRef)
					}
					return d
				},
			}).Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Pin zero-extent row 5 via ScrollToIndex(5).
		hc.Run(func(any) { ctrl.ScrollToIndex(hc.liveTree().baseCx(), 5, ScrollOptions{}) })
		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if got := vsNode.virtualCold().pinnedTargetIdx; got != 5 {
			t.Fatalf("after ScrollToIndex(5), pinnedTargetIdx = %d, want 5", got)
		}
		row5ID, err := hc.liveTree().lookupByID("r6-p26-row-5")
		if err != nil {
			t.Fatalf("row 5 not mounted: %v", err)
		}

		// 1. ScrollToNode targeting row 5 must preserve pinnedTargetIdx == 5.
		hc.Run(func(any) { ctrl.ScrollToNode(hc.liveTree().baseCx(), row5ID, ScrollOptions{}) })
		if got := vsNode.virtualCold().pinnedTargetIdx; got != 5 {
			t.Fatalf("after ScrollToNode(row5), pinnedTargetIdx = %d, want 5", got)
		}
		if _, err := hc.Inspect("r6-p26-row-5"); err != nil {
			t.Fatalf("row 5 unmounted after ScrollToNode: %v", err)
		}

		// 2. ScrollIntoView targeting row 5 must preserve pinnedTargetIdx == 5.
		hc.Run(func(any) { zeroRef.ScrollIntoView(hc.liveTree().baseCx(), ScrollOptions{}) })
		if got := vsNode.virtualCold().pinnedTargetIdx; got != 5 {
			t.Fatalf("after ScrollIntoView(row5), pinnedTargetIdx = %d, want 5", got)
		}
		if _, err := hc.Inspect("r6-p26-row-5"); err != nil {
			t.Fatalf("row 5 unmounted after ScrollIntoView: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-6 VerifyIncremental failed: %v", err)
		}
	})

	// P2-7: PinFocused must retain a focused vRowTempIdx row (and preserve its NodeID & focus)
	// even after its duplicate-key partner scrolls out of the viewport.
	t.Run("P2_7_PinFocused_TempIdxRow_Retained", func(t *testing.T) {
		ctrl := NewScrollController()
		row4Ref := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				PinFocused: true,
				ItemCount:  40,
				ItemExtent: 20,
				Overscan:   0,
				ItemKey: func(i int) string {
					if i == 1 || i == 4 {
						return "dup-key"
					}
					return "k-" + strconv.Itoa(i)
				},
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					d := Div().ID("r6-p27-row-" + strconv.Itoa(idx)).Focusable(true)
					if idx == 4 {
						d = d.Ref(row4Ref)
					}
					return d
				},
			}).Style(vsBoxStyle(120, 100)),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		row4ID, err := hc.liveTree().lookupByID("r6-p27-row-4")
		if err != nil {
			t.Fatalf("lookup row 4: %v", err)
		}
		if hc.liveTree().arena.resolve(row4ID).cold.virtualRowKind != vRowTempIdx {
			t.Fatalf("expected row 4 to be vRowTempIdx, got %d", hc.liveTree().arena.resolve(row4ID).cold.virtualRowKind)
		}

		// Focus row 4 and settle its reveal command on Frame 2.
		hc.Run(func(any) { row4Ref.Focus(hc.liveTree().baseCx()) })
		hc.Frame()
		if got := hc.win.pipeline.currentFocusedNodeID(); got != row4ID {
			t.Fatalf("expected focus on row 4 (%d), got %d", row4ID, got)
		}

		// Step 1: Scroll to Y=80 so duplicate partner row 1 leaves viewport while focused vRowTempIdx row 4 stays inside.
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 80}, ScrollOptions{}) })
		if got := hc.win.pipeline.currentFocusedNodeID(); got != row4ID {
			t.Fatalf("partner scroll-out while focused row 4 stays visible must preserve exact NodeID (%d), got %d", row4ID, got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-7 partner-scroll-out VerifyIncremental failed: %v", err)
		}

		// Step 2: Scroll far away to Y=400 so both row 1 and row 4 leave the visible window (row 4 pinned via PinFocused).
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 400}, ScrollOptions{}) })
		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if got := hc.win.pipeline.currentFocusedNodeID(); got != row4ID {
			t.Fatalf("scrolling away must preserve focus on vRowTempIdx row 4 (%d), got %d pinnedFocusIdx=%d",
				row4ID, got, vsNode.virtualCold().pinnedFocusIdx)
		}
		if vsNode.virtualCold().pinnedFocusIdx != 4 {
			t.Fatalf("pinnedFocusIdx = %d, want 4", vsNode.virtualCold().pinnedFocusIdx)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-7 scroll-away VerifyIncremental failed: %v", err)
		}

		// Step 3: Steady frame while still scrolled away (row 4 remains pinned as vRowTempIdx).
		hc.Frame()
		if got := hc.win.pipeline.currentFocusedNodeID(); got != row4ID {
			t.Fatalf("steady frame lost focus on pinned vRowTempIdx row 4: got %d", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-7 steady VerifyIncremental failed: %v", err)
		}

		// Step 4: Scroll back to top (row 1 and row 4 both visible again) -> row 4 seamlessly retains same NodeID & focus.
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 0}, ScrollOptions{}) })
		if got := hc.win.pipeline.currentFocusedNodeID(); got != row4ID {
			t.Fatalf("scrolling back lost focus on vRowTempIdx row 4: got %d", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P2-7 scroll-back VerifyIncremental failed: %v", err)
		}
	})
}

func TestVirtualScrollR7FinalClosure(t *testing.T) {
	// R7 P1-1: tx.paintCascadeCap must NOT leak across a committed errOverlayTopologyRestart
	// (neither stale main-tree purgedRefs nor stale modal failingPrivate).
	t.Run("P1_1_PaintCascadeCap_NoLeakAcrossOverlayTopologyRestart", func(t *testing.T) {
		// (a) BN1 has Div().Ref(r1) + deferred Overlay host -> Paint recovery succeeds & returns
		// errOverlayTopologyRestart; sibling BN2 owns modal M2 and panics in Paint on next pass ->
		// independent modal M_indep(TriggerRef: r1) must stay independent (NOT suppressed by BN2!).
		r1 := NewRef()
		crash1 := NewState(false)
		crash2 := NewState(false)
		indepPt := Point{X: 160, Y: 16}
		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Div().Ref(r1).Style(vsBoxStyle(20, 10)),
							Overlay(OverlaySpec{
								Modal:   false,
								Content: func(*Cx) Element { return Div().Style(vsBoxStyle(10, 10)) },
							}),
							Canvas(func(*Painter) {
								if crash1.Peek() {
									panic("r7-p11a-bn1-paint-boom")
								}
							}).Style(vsBoxStyle(20, 10)),
						).ID("r7-p11a-bn1-body")
					},
					func(error, func()) Element { return Div().Style(vsBoxStyle(20, 10)).ID("r7-p11a-bn1-fb") },
				),
				ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Overlay(OverlaySpec{
								Modal:   true,
								Scrim:   true,
								Content: func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)).ID("r7-p11a-m2") },
							}),
							Canvas(func(*Painter) {
								if crash2.Peek() {
									panic("r7-p11a-bn2-paint-boom")
								}
							}).Style(vsBoxStyle(20, 10)),
						).ID("r7-p11a-bn2-body")
					},
					func(error, func()) Element { return Div().Style(vsBoxStyle(20, 10)).ID("r7-p11a-bn2-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: r1,
					Position:   &indepPt,
					Content:    func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)).ID("r7-p11a-indep") },
				}),
			),
			Width:                260,
			Height:               140,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()
		hcA.Run(func(any) {
			crash1.Set(true)
			crash2.Set(true)
			id1, _ := hcA.liveTree().lookupByID("r7-p11a-bn1-body")
			id2, _ := hcA.liveTree().lookupByID("r7-p11a-bn2-body")
			hcA.liveTree().markDirty(hcA.liveTree().arena.resolve(id1), dirtyPaint)
			hcA.liveTree().markDirty(hcA.liveTree().arena.resolve(id2), dirtyPaint)
			hcA.win.pipeline.render.visualStale = true
		})
		infoIndep, err := hcA.Inspect("r7-p11a-indep")
		if err != nil {
			t.Fatalf("inspect r7-p11a-indep: %v", err)
		}
		trA := hcA.liveTree()
		indepOv := enclosingOverlay(trA.arena.resolve(NodeID(infoIndep.NodeID)))
		if !indepOv.overlayCold().isIndependentModal() {
			t.Fatalf("M_indep(TriggerRef: r1) must remain independent after BN1 committed restart, got owner=%d",
				indepOv.overlayCold().ownerModalID)
		}

		// (b) Inside modal M1: BN_in_M1 recovers from .Private() into non-private fallback (triggering
		// errOverlayTopologyRestart), then sibling non-private Canvas panics on next paint pass ->
		// outer fault modal must have private == false (no leaked failingPrivate across restart!).
		crashPriv := NewState(false)
		crashSib := NewState(false)
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Modal: true,
						Content: func(*Cx) Element {
							return Column(
								ErrorBoundary(
									func(*Cx) Element {
										return Column(
											Div().Private().Style(vsBoxStyle(20, 10)),
											Canvas(func(*Painter) {
												if crashPriv.Peek() {
													panic("r7-p11b-priv-boom")
												}
											}).Style(vsBoxStyle(20, 10)),
										)
									},
									func(error, func()) Element {
										return Div().Style(vsBoxStyle(20, 10)).ID("r7-p11b-nonpriv-fb")
									},
								),
								Canvas(func(*Painter) {
									if crashSib.Peek() {
										panic("r7-p11b-sib-boom")
									}
								}).Style(vsBoxStyle(20, 10)),
							)
						},
					})
				},
				func(error, func()) Element { return Div().ID("r7-p11b-outer-fb") },
			).ID("r7-p11b-outer-eb"),
			Width:                200,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()
		hcB.Run(func(any) {
			crashPriv.Set(true)
			crashSib.Set(true)
			ov := findOverlayHost(hcB.liveTree().rootNode())
			ov.overlayCold().ovDirty |= ovDirtyPaint
			hcB.liveTree().markOverlaySubDirty(ov)
			hcB.win.pipeline.render.visualStale = true
		})
		outerBID, err := hcB.liveTree().lookupByID("r7-p11b-outer-eb")
		if err != nil {
			t.Fatalf("lookup r7-p11b-outer-eb: %v", err)
		}
		fmB := hcB.liveTree().arena.resolve(outerBID).boundaryCold().faultModal
		if fmB == nil {
			t.Fatal("expected faultModal on r7-p11b-outer-eb")
		}
		if fmB.private {
			t.Fatalf("outer faultModal must keep private=false after BN_in_M1 committed restart into non-private, got %+v", fmB)
		}
	})

	// R7 P1-2: runFallbackInPaintTxCascade must thread inner capCtx through scoped Style, Layout, and Paint.
	t.Run("P1_2_FallbackInPaint_ScopedStyleLayoutPaint_CapCtxPropagation", func(t *testing.T) {
		// (a) Modal overlay fallback-style inner .Private() cascade -> runOverlayStylePhaseInternal merges
		// inner capCtx (failingPrivate == true) out into outer capCtx so BN_top captures private == true.
		// Also test non-modal overlay fallback-layout inner .Private() cascade through computeFallbackLayoutScoped.
		for _, tc := range []struct {
			name      string
			modal     bool
			innerMode string
		}{
			{name: "modal_fallback_style_private", modal: true, innerMode: "style"},
			{name: "overlay_fallback_layout_private", modal: false, innerMode: "layout"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Modal: tc.modal,
								Content: func(*Cx) Element {
									return Column(
										ErrorBoundary(
											func(*Cx) Element {
												return Div().Style(vsBoxStyle(40, 20)).ID("r7-p12-ov-mid-body")
											},
											func(error, func()) Element {
												return ErrorBoundary(
													func(*Cx) Element {
														if tc.innerMode == "style" {
															return Div().Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
																Background: NewComputed(func(ReadContext) Color {
																	panic("r7-p12-ov-inner-style-boom")
																}),
															})
														}
														return Text("r7-p12-ov-inner-measure").ID("r7-p12-ov-inner-leaf")
													},
													func(error, func()) Element {
														return Column(
															Div().Private().Style(vsBoxStyle(10, 10)),
															Func(func(*Cx) Element { panic("r7-p12-ov-inner-fb-boom") }),
														)
													},
												)
											},
										).ID("r7-p12-ov-mid-eb"),
									)
								},
							})
						},
						func(error, func()) Element { return Div().ID("r7-p12-ov-top-fb") },
					).ID("r7-p12-ov-top-eb"),
					Width:                200,
					Height:               120,
					VerifyIncremental:    false,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				if tc.innerMode == "layout" {
					hc.liveTree().leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
						if n := hc.liveTree().arena.resolve(id); n != nil && n.cold != nil && n.cold.explicitID == "r7-p12-ov-inner-leaf" {
							panic("r7-p12-ov-inner-layout-boom")
						}
						return layout.Size[float32]{}, false
					}
				}
				p := hc.win.pipeline
				midID, err := hc.liveTree().lookupByID("r7-p12-ov-mid-eb")
				if err != nil {
					t.Fatalf("lookup r7-p12-ov-mid-eb: %v", err)
				}
				midBN := hc.liveTree().arena.resolve(midID)
				tx := &presentRestartState{}
				var capCtx faultModalCaptureCtx
				p.frameRecoveryRounds = 0
				fbErr := p.runFallbackInPaintTxCascade(
					p.render.workBuffer(),
					midBN,
					errors.New("r7-p12-ov-outer-paint-boom"),
					hc.app.Theme(),
					1,
					Rect{Width: 200, Height: 120},
					1,
					midBN.bounds,
					Rect{Width: 200, Height: 120},
					tx,
					&capCtx,
				)
				if fbErr == nil {
					t.Fatalf("%s: expected inner cascade error from runFallbackInPaintTxCascade", tc.name)
				}
				if !capCtx.failingPrivate {
					t.Fatalf("%s: expected capCtx.failingPrivate=true after inner %s cascade, got %+v", tc.name, tc.innerMode, capCtx)
				}
				if tc.modal {
					topID, _ := hc.liveTree().lookupByID("r7-p12-ov-top-eb")
					topBN := hc.liveTree().arena.resolve(topID)
					p.frameRecoveryRounds = 0
					if topErr := p.recoverBoundaryTxCascade(topBN, fbErr, hc.app.Theme(), hc.liveTree().effectiveLayoutDir(), seedAllActiveOverlays, nil, tx, &capCtx); topErr != nil {
						t.Fatalf("%s: top boundary recovery failed: %v", tc.name, topErr)
					}
					fm := topBN.boundaryCold().faultModal
					if fm == nil || !fm.private {
						t.Fatalf("%s: expected top faultModal.private=true, got %+v", tc.name, fm)
					}
				}
			})
		}

		// (a2) Overlay fallback-layout inner healthy recovery followed by style panic (hits layout_phase.go:167)
		// AND modal fallback-style hitting maxErrorRecoveryRounds cap (hits overlay_phase.go:3011).
		t.Run("overlay_layout_post_recovery_style_and_max_rounds_cap", func(t *testing.T) {
			hcPost := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: false,
							Content: func(*Cx) Element {
								return Column(
									ErrorBoundary(
										func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)) },
										func(error, func()) Element {
											return ErrorBoundary(
												func(*Cx) Element {
													return Text("r7-p12-post-meas").ID("r7-p12-post-leaf")
												},
												func(error, func()) Element {
													// Inner boundary recovers healthy in layout, then its fallback style panics!
													return Div().Private().Style(vsBoxStyle(10, 10)).Paint(PaintBindings{
														Background: NewComputed(func(ReadContext) Color {
															panic("r7-p12-post-style-boom")
														}),
													})
												},
											)
										},
									).ID("r7-p12-post-mid-eb"),
								)
							},
						})
					},
					func(error, func()) Element { return Div() },
				),
				Width:                200,
				Height:               120,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			defer hcPost.Close()
			hcPost.liveTree().leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
				if n := hcPost.liveTree().arena.resolve(id); n != nil && n.cold != nil && n.cold.explicitID == "r7-p12-post-leaf" {
					panic("r7-p12-post-layout-boom")
				}
				return layout.Size[float32]{}, false
			}
			pPost := hcPost.win.pipeline
			midID, _ := hcPost.liveTree().lookupByID("r7-p12-post-mid-eb")
			midBN := hcPost.liveTree().arena.resolve(midID)
			var capPost faultModalCaptureCtx
			pPost.frameRecoveryRounds = 0
			if err := pPost.runFallbackInPaintTxCascade(
				pPost.render.workBuffer(), midBN, errors.New("orig"), hcPost.app.Theme(), 1,
				Rect{Width: 200, Height: 120}, 1, midBN.bounds, Rect{Width: 200, Height: 120}, &presentRestartState{}, &capPost,
			); err == nil || !capPost.failingPrivate {
				t.Fatalf("expected post-layout style escape preserving failingPrivate=true, err=%v cap=%+v", err, capPost)
			}

			// Direct maxErrorRecoveryRounds cap path in runOverlayStylePhaseInternal merges outCapCtx.
			hcCap := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return Column(
							Div().Private().Style(vsBoxStyle(20, 10)),
							ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
										Background: NewComputed(func(ReadContext) Color {
											panic("r7-p12-cap-style-boom")
										}),
									})
								},
								func(error, func()) Element { return Div() },
							).ID("r7-p12-cap-inner-eb"),
						)
					},
				}),
				Width:                200,
				Height:               120,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			defer hcCap.Close()
			ovCap := findOverlayHost(hcCap.liveTree().rootNode())
			innerCapID, _ := hcCap.liveTree().lookupByID("r7-p12-cap-inner-eb")
			innerCapBN := hcCap.liveTree().arena.resolve(innerCapID)
			innerCapBN.boundaryCold().failed = false
			var outCap faultModalCaptureCtx
			hcCap.win.pipeline.frameRecoveryRounds = maxErrorRecoveryRounds
			// Force style panic inside innerCapBN with frameRecoveryRounds already at cap -> merges outCap!
			_, _, capErr := hcCap.win.pipeline.runOverlayStylePhaseInternal(
				ovCap, nil, overlayInheritedCtx(ovCap.overlayCold(), hcCap.liveTree()),
				seedAllActiveOverlays, nil, &presentRestartState{}, true, &outCap,
			)
			_ = capErr
			// Ensure a live unfailed boundary panicked under maxErrorRecoveryRounds:
			hcCap2 := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { return Div().Private().Style(vsBoxStyle(20, 10)) },
							func(error, func()) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Div().Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
											Background: NewComputed(func(ReadContext) Color {
												panic("r7-p12-cap2-style-boom")
											}),
										})
									},
									func(error, func()) Element { return Div() },
								)
							},
						).ID("r7-p12-cap2-mid-eb")
					},
				}),
				Width:                200,
				Height:               120,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			defer hcCap2.Close()
			midCap2ID, _ := hcCap2.liveTree().lookupByID("r7-p12-cap2-mid-eb")
			midCap2BN := hcCap2.liveTree().arena.resolve(midCap2ID)
			var outCap2 faultModalCaptureCtx
			hcCap2.win.pipeline.frameRecoveryRounds = maxErrorRecoveryRounds
			if err := hcCap2.win.pipeline.runFallbackInPaintTxCascade(
				hcCap2.win.pipeline.render.workBuffer(), midCap2BN, errors.New("orig"), hcCap2.app.Theme(), 1,
				Rect{Width: 200, Height: 120}, 1, midCap2BN.bounds, Rect{Width: 200, Height: 120}, &presentRestartState{}, &outCap2,
			); err == nil || !outCap2.failingPrivate {
				t.Fatalf("expected maxErrorRecoveryRounds cap path to preserve failingPrivate=true, err=%v cap=%+v", err, outCap2)
			}
		})

		// (b) Main-tree fallback-style / fallback-layout / fallback-paint inner boundary cascade
		// must propagate rOrig, rInner, and rInnerFb through capCtx to outer modal-owning boundary!
		for _, mode := range []string{"style", "layout", "paint"} {
			t.Run("main_fallback_"+mode+"_purged_meta", func(t *testing.T) {
				rOrig := NewRef()
				rInner := NewRef()
				rInnerFb := NewRef()
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: ErrorBoundary(
						func(*Cx) Element {
							return Column(
								Overlay(OverlaySpec{
									Modal:   true,
									Scrim:   true,
									Content: func(*Cx) Element { return Div().Style(vsBoxStyle(40, 20)).ID("r7-p12-m1-" + mode) },
								}),
								ErrorBoundary(
									func(*Cx) Element {
										return Div().Ref(rOrig).Style(vsBoxStyle(40, 40)).ID("r7-p12-mid-body-" + mode)
									},
									func(error, func()) Element {
										return ErrorBoundary(
											func(*Cx) Element {
												switch mode {
												case "style":
													return Div().Ref(rInner).Style(vsBoxStyle(20, 10)).Paint(PaintBindings{
														Background: NewComputed(func(ReadContext) Color {
															panic("r7-p12-inner-style-boom")
														}),
													})
												case "layout":
													return Column(
														Div().Ref(rInner).Style(vsBoxStyle(10, 10)),
														Text("r7-p12-inner-measure").ID("r7-p12-inner-leaf"),
													)
												default:
													return Column(
														Div().Ref(rInner).Style(vsBoxStyle(10, 10)),
														Canvas(func(*Painter) {
															panic("r7-p12-inner-paint-boom")
														}).Style(vsBoxStyle(10, 10)),
													)
												}
											},
											func(error, func()) Element {
												return Column(
													Div().Ref(rInnerFb).Style(vsBoxStyle(10, 10)),
													Func(func(*Cx) Element { panic("r7-p12-inner-fb-boom") }),
												)
											},
										)
									},
								).ID("r7-p12-mid-eb-"+mode),
							)
						},
						func(error, func()) Element { return Div().ID("r7-p12-top-fb-" + mode) },
					).ID("r7-p12-top-eb-" + mode),
					Width:                260,
					Height:               160,
					VerifyIncremental:    false,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				if mode == "layout" {
					hc.liveTree().leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
						if n := hc.liveTree().arena.resolve(id); n != nil && n.cold != nil && n.cold.explicitID == "r7-p12-inner-leaf" {
							panic("r7-p12-inner-layout-boom")
						}
						return layout.Size[float32]{}, false
					}
				}
				p := hc.win.pipeline
				midID, err := hc.liveTree().lookupByID("r7-p12-mid-eb-" + mode)
				if err != nil {
					t.Fatalf("mode=%s lookup mid-eb: %v", mode, err)
				}
				midBN := hc.liveTree().arena.resolve(midID)
				tx := &presentRestartState{}
				var capCtx faultModalCaptureCtx
				p.frameRecoveryRounds = 0
				sc := p.render.workBuffer()
				sc.Reset(260, 160, scene.Color{})
				origRect := midBN.bounds
				if origRect.Width <= 0 || origRect.Height <= 0 {
					origRect = Rect{Width: 40, Height: 40}
				}
				fbErr := p.runFallbackInPaintTxCascade(
					sc,
					midBN,
					errors.New("r7-p12-mid-paint-boom"),
					hc.app.Theme(),
					1,
					Rect{Width: 260, Height: 160},
					1,
					origRect,
					Rect{Width: 260, Height: 160},
					tx,
					&capCtx,
				)
				if fbErr == nil {
					t.Fatalf("mode=%s: expected inner cascade error from runFallbackInPaintTxCascade", mode)
				}
				topID, _ := hc.liveTree().lookupByID("r7-p12-top-eb-" + mode)
				topBN := hc.liveTree().arena.resolve(topID)
				p.frameRecoveryRounds = 0
				if topErr := p.recoverBoundaryTxCascade(topBN, fbErr, hc.app.Theme(), hc.liveTree().effectiveLayoutDir(), seedAllActiveOverlays, nil, tx, &capCtx); topErr != nil {
					t.Fatalf("mode=%s: top boundary recovery failed: %v", mode, topErr)
				}
				if topBN.boundaryCold().faultModal == nil {
					t.Fatalf("mode=%s: expected outer faultModal captured on top-eb", mode)
				}
				for name, ref := range map[string]*Ref{"rOrig": rOrig, "rInner": rInner, "rInnerFb": rInnerFb} {
					host, ok := tx.purgedRefHosts[ref]
					if !ok || host.hostBoundaryID != topBN.id {
						t.Fatalf("mode=%s: %s must be recorded under top boundary %d in tx.purgedRefHosts, got ok=%v host=%+v",
							mode, name, topBN.id, ok, host)
					}
				}
			})
		}
	})

	// R7 P1-3: Round-0 deferral dependency set must close to a fixed point across ScrollToNode
	// intermediate scrollable ancestors and transitive IntoView chains.
	t.Run("P1_3_Round0_Defer_FixedPointClosure", func(t *testing.T) {
		// (a1) outer ScrollView + dirty inner VirtualScroll (PinFocused=false):
		// [outerCtrl.ScrollToNode(row1), innerCtrl.ScrollTo(400)] must defer BOTH so outerCtrl.ScrollToNode(row1)
		// runs BEFORE innerCtrl.ScrollTo(400) unmounts row1 (revealing row1 -> outerCtrl.Offset().Y == 50, NOT 0!).
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		row1Ref := NewRef()
		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					Div().Style(vsBoxStyle(120, 90)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerCtrl,
						PinFocused: true,
						ItemCount:  30,
						ItemExtent: 20,
						Overscan:   0,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							d := Div().ID("r7-p13a-row-" + strconv.Itoa(idx)).Focusable(true)
							if idx == 1 {
								d = d.Ref(row1Ref)
							}
							return d
						},
					}).Style(vsBoxStyle(120, 60)),
					Div().Style(vsBoxStyle(120, 120)),
				),
			}).Style(vsBoxStyle(120, 80)),
			Width:                140,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()

		row1ID, err := hcA.liveTree().lookupByID("r7-p13a-row-1")
		if err != nil {
			t.Fatalf("lookup r7-p13a-row-1: %v", err)
		}
		// Focus row1 (PinFocused=true) so row1 remains mounted at commit after innerCtrl.ScrollTo(400)
		// and verifySettlementLiveness settles outerCtrl.ScrollToNode(_, true) AND outerCtrl moves to exact Y=50!
		hcA.Run(func(any) { row1Ref.Focus(hcA.liveTree().baseCx()) })
		hcA.Frame()
		hcA.Run(func(any) { outerCtrl.ScrollTo(hcA.liveTree().baseCx(), Point{Y: 0}, ScrollOptions{}) })
		toNodeOK := false
		innerOK := false
		hcA.Run(func(any) {
			cx := hcA.liveTree().baseCx()
			vsNode := findFirstVirtualScrollNode(hcA.liveTree().rootNode())
			hcA.liveTree().markDirty(vsNode, dirtyPostLayout)
			outerCtrl.ScrollToNode(cx, row1ID, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { toNodeOK = ok },
			})
			innerCtrl.ScrollTo(cx, Point{Y: 400}, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { innerOK = ok },
			})
		})
		if !toNodeOK || !innerOK {
			t.Fatalf("expected outerCtrl.ScrollToNode and innerCtrl.ScrollTo both settled true, got toNode=%v inner=%v", toNodeOK, innerOK)
		}
		// row1 sits at [90+20, 90+40] = [110, 130] inside outer viewport [0, 80] -> minimal reveal is 130-80 = 50.
		if got := outerCtrl.Offset().Y; got != 50 {
			t.Fatalf("expected outerCtrl.ScrollToNode ran before innerCtrl.ScrollTo(400) -> offset.Y=50, got %v", got)
		}
		if innerCtrl.Offset().Y != 400 {
			t.Fatalf("expected innerCtrl scrolled to 400 after outerCtrl, got offset.Y=%v", innerCtrl.Offset().Y)
		}
		if err := hcA.VerifyIncremental(); err != nil {
			t.Fatalf("P1-3(a) VerifyIncremental failed: %v", err)
		}

		// (b) Transitive fixed-point chain: [vsRow.ScrollIntoView, childInInner.ScrollIntoView, innerCtrl.ScrollTo(10)]
		// under a shared outer ScrollView -> innerCtrl must be transitively deferred so innerCtrl.ScrollTo(10)
		// runs AFTER childInInner.ScrollIntoView and final innerCtrl.Offset().Y == 10!
		outerCtrlB := NewScrollController()
		innerCtrlB := NewScrollController()
		vsRowRef := NewRef()
		childInInnerRef := NewRef()
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrlB,
				Child: Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  8,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							d := Div().ID("r7-p13b-vs-" + strconv.Itoa(idx))
							if idx == 0 {
								d = d.Ref(vsRowRef)
							}
							return d
						},
					}).Style(vsBoxStyle(120, 40)),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerCtrlB,
						Child: Column(
							Div().Ref(childInInnerRef).ID("r7-p13b-inner-top").Style(vsBoxStyle(100, 20)),
							Div().Style(vsBoxStyle(100, 180)),
						),
					}).Style(vsBoxStyle(120, 40)),
				),
			}).Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()
		// Start innerCtrlB at Y=60 so childInInnerRef (at Y=0..20) would pull innerCtrlB back to 0 if run AFTER ScrollTo(10)!
		hcB.Run(func(any) { innerCtrlB.ScrollTo(hcB.liveTree().baseCx(), Point{Y: 60}, ScrollOptions{}) })
		if got := innerCtrlB.Offset().Y; got != 60 {
			t.Fatalf("setup innerCtrlB offset.Y = %v, want 60", got)
		}
		// Queue in order: [vsRow.ScrollIntoView, childInInner.ScrollIntoView, innerCtrlB.ScrollTo(10)],
		// plus an outerCtrlB.ScrollToNode targeting childInInner (exercises scrollCmdToNode intermediate intersection).
		childID, _ := hcB.liveTree().lookupByID("r7-p13b-inner-top")
		hcB.Run(func(any) {
			cx := hcB.liveTree().baseCx()
			vsNode := findFirstVirtualScrollNode(hcB.liveTree().rootNode())
			hcB.liveTree().markDirty(vsNode, dirtyPostLayout)
			vsRowRef.ScrollIntoView(cx, ScrollOptions{})
			childInInnerRef.ScrollIntoView(cx, ScrollOptions{})
			innerCtrlB.ScrollTo(cx, Point{Y: 10}, ScrollOptions{})
			outerCtrlB.ScrollToNode(cx, childID, ScrollOptions{})
		})
		if got := innerCtrlB.Offset().Y; got != 10 {
			t.Fatalf("transitive fixed-point defer must keep FIFO order -> innerCtrlB.Offset().Y = %v, want 10", got)
		}
		if err := hcB.VerifyIncremental(); err != nil {
			t.Fatalf("P1-3(b) VerifyIncremental failed: %v", err)
		}

		// (c) Intermediate-ancestor ScrollToNode intersection in geometricCmdIntersectsDeferred:
		// outerCtrlC wraps midCtrlC which wraps BOTH a dirty VirtualScroll and a non-VS sibling node.
		// [midCtrlC.ScrollToNode(vsRow), outerCtrlC.ScrollToNode(nonVSSibInMid), outerCtrlC.ScrollTo(15)]:
		// cmd0 puts [midCtrlC, innerVS] in deferredCtrls (outerCtrlC NOT yet in dst);
		// cmd1 has no dirty VS ancestor & outerCtrlC not in dst, so geometricCmdIntersectsDeferred walks
		// intermediate scrollable ancestor midCtrlC -> intersects dst -> pulls outerCtrlC into dst!
		// cmd2 (outerCtrlC.ScrollTo(15)) is transitively deferred so it runs LAST and wins (offset.Y == 15)!
		outerCtrlC := NewScrollController()
		midCtrlC := NewScrollController()
		hcC := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrlC,
				Child: Column(
					Div().Style(vsBoxStyle(120, 40)),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: midCtrlC,
						Child: Column(
							Div().ID("r7-p13c-nonvs-sib").Style(vsBoxStyle(100, 20)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  6,
								ItemExtent: 20,
								BuildItem: func(_ *VirtualScrollContext, idx int) Element {
									return Div().ID("r7-p13c-vs-" + strconv.Itoa(idx))
								},
							}).Style(vsBoxStyle(100, 40)),
						),
					}).Style(vsBoxStyle(120, 50)),
					Div().Style(vsBoxStyle(120, 120)),
				),
			}).Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcC.Close()
		vsRow0ID, _ := hcC.liveTree().lookupByID("r7-p13c-vs-0")
		nonVSSibID, _ := hcC.liveTree().lookupByID("r7-p13c-nonvs-sib")
		hcC.Run(func(any) { outerCtrlC.ScrollTo(hcC.liveTree().baseCx(), Point{Y: 50}, ScrollOptions{}) })
		hcC.Run(func(any) {
			cx := hcC.liveTree().baseCx()
			vsNode := findFirstVirtualScrollNode(hcC.liveTree().rootNode())
			hcC.liveTree().markDirty(vsNode, dirtyPostLayout)
			midCtrlC.ScrollToNode(cx, vsRow0ID, ScrollOptions{})
			outerCtrlC.ScrollToNode(cx, nonVSSibID, ScrollOptions{})
			outerCtrlC.ScrollTo(cx, Point{Y: 15}, ScrollOptions{})
		})
		if got := outerCtrlC.Offset().Y; got != 15 {
			t.Fatalf("intermediate-ancestor ScrollToNode fixed-point defer must preserve FIFO -> outerCtrlC.Offset().Y = %v, want 15", got)
		}
		if err := hcC.VerifyIncremental(); err != nil {
			t.Fatalf("P1-3(c) VerifyIncremental failed: %v", err)
		}
	})

	// R7 P1-4: vRowTempIdx must record and verify rowKey in both isPinnedFocusIdentityValid
	// and matchExistingTempIdxRow so changing the key at that index NEVER reuses the old node/state.
	t.Run("P1_4_TempIdx_KeyChange_NoStaleNodeReuse", func(t *testing.T) {
		ctrl := NewScrollController()
		row4Key := NewState("dup-key")
		row4Ref := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				k4 := row4Key.Get(cx)
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					PinFocused: true,
					ItemCount:  40,
					ItemExtent: 20,
					Overscan:   0,
					ItemKey: func(i int) string {
						switch i {
						case 1:
							return "dup-key"
						case 4:
							return k4
						default:
							return "k-" + strconv.Itoa(i)
						}
					},
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						d := Div().ID("r7-p14-row-" + strconv.Itoa(idx)).Focusable(true)
						if idx == 4 {
							d = d.Ref(row4Ref)
						}
						return d
					},
				}).Style(vsBoxStyle(120, 100))
			}),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		oldRow4ID, err := hc.liveTree().lookupByID("r7-p14-row-4")
		if err != nil {
			t.Fatalf("lookup initial row 4: %v", err)
		}
		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if vsNode.virtualCold().mountedRows[4].rowKind != vRowTempIdx || vsNode.virtualCold().mountedRows[4].rowKey != "dup-key" {
			t.Fatalf("expected row 4 mounted as vRowTempIdx with rowKey=dup-key, got %+v", vsNode.virtualCold().mountedRows[4])
		}

		// Focus row 4 and scroll far away so duplicate partner row 1 leaves and row 4 is pinned.
		hc.Run(func(any) { row4Ref.Focus(hc.liveTree().baseCx()) })
		hc.Frame()
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 400}, ScrollOptions{}) })
		if vsNode.virtualCold().pinnedFocusIdx != 4 || hc.win.pipeline.currentFocusedNodeID() != oldRow4ID {
			t.Fatalf("expected row 4 pinned with oldRow4ID=%d, got pinned=%d focus=%d",
				oldRow4ID, vsNode.virtualCold().pinnedFocusIdx, hc.win.pipeline.currentFocusedNodeID())
		}

		// Now change index 4's ItemKey from "dup-key" -> "new4":
		// isPinnedFocusIdentityValid must reject the stale vRowTempIdx entry and unmount oldRow4ID!
		hc.Run(func(any) { row4Key.Set("new4") })
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("P1-4 key-change frame VerifyIncremental failed: %v", err)
		}
		if vsNode.virtualCold().pinnedFocusIdx != -1 {
			t.Fatalf("after key change dup-key->new4, pinnedFocusIdx = %d, want -1", vsNode.virtualCold().pinnedFocusIdx)
		}
		if oldNode := hc.liveTree().arena.resolve(oldRow4ID); oldNode != nil && oldNode.flags&flagDead == 0 {
			t.Fatalf("stale vRowTempIdx node %d must be unmounted after key change", oldRow4ID)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-4 key-change unpin VerifyIncremental failed: %v", err)
		}

		// Scroll back to top: row 4 with new key "new4" must mount a brand-new NodeID (never reusing oldRow4ID).
		hc.Run(func(any) { ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 0}, ScrollOptions{}) })
		newRow4ID, err := hc.liveTree().lookupByID("r7-p14-row-4")
		if err != nil {
			t.Fatalf("lookup remounted row 4: %v", err)
		}
		if newRow4ID == oldRow4ID {
			t.Fatalf("new key 'new4' must not reuse stale vRowTempIdx NodeID %d", oldRow4ID)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-4 scroll-back VerifyIncremental failed: %v", err)
		}

		// Also exercise in-viewport duplicate-to-different-duplicate key change (hits matchExistingTempIdxRow key mismatch).
		dupKey := NewState("dup-a")
		hcDup := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				dk := dupKey.Get(cx)
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  5,
					ItemExtent: 20,
					ItemKey: func(i int) string {
						if i == 0 || i == 2 {
							return dk
						}
						return "u-" + strconv.Itoa(i)
					},
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div().ID("r7-p14-dup-" + strconv.Itoa(idx))
					},
				}).Style(vsBoxStyle(120, 100))
			}),
			Width:                140,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcDup.Close()
		oldDup2ID, _ := hcDup.liveTree().lookupByID("r7-p14-dup-2")
		hcDup.Run(func(any) { dupKey.Set("dup-b") })
		newDup2ID, _ := hcDup.liveTree().lookupByID("r7-p14-dup-2")
		if newDup2ID == oldDup2ID {
			t.Fatalf("duplicate key change dup-a->dup-b must not reuse stale vRowTempIdx NodeID %d", oldDup2ID)
		}
		if err := hcDup.VerifyIncremental(); err != nil {
			t.Fatalf("P1-4 dup-key-change VerifyIncremental failed: %v", err)
		}
	})

	// R7 P2-A: planSingleContainerPhaseA defer must unwind releasePhaseAROVRC BEFORE tok.leave (LIFO)
	// so outer App.Batch activeUIApp stack remains intact after a Phase A panic.
	t.Run("P2_A_PhaseA_Defer_LIFO_OuterAppBatch", func(t *testing.T) {
		boom := NewState(false)
		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					shouldBoom := boom.Get(cx)
					return VirtualScroll(VirtualScrollSpec{
						Axis:      ScrollAxisVertical,
						ItemCount: 4,
						ItemExtentAt: func(int) float32 {
							if shouldBoom {
								panic("r7-p2a-phasea-boom")
							}
							return 20
						},
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							return Div().ID("r7-p2a-row-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(error, func()) Element { return Div().ID("r7-p2a-fb") },
			),
			Width:                140,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()

		appOuter := NewApp()
		defer appOuter.closeApp()
		var afterActive *App
		var afterOK bool
		appOuter.Batch(func() {
			hcA.Run(func(any) { boom.Set(true) })
			afterActive, afterOK = currentActiveUIApp(currentGoroutineID())
		})
		if !afterOK || afterActive != appOuter {
			t.Fatalf("after Phase A panic inside outer App.Batch, currentActiveUIApp = (%p, %v), want (%p, true)",
				afterActive, afterOK, appOuter)
		}
		if _, err := hcA.Inspect("r7-p2a-fb"); err != nil {
			t.Fatalf("expected fallback mounted after Phase A panic: %v", err)
		}
	})
}
