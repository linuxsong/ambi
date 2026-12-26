package core

import (
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

type r2UnmountComp struct {
	ref       *Ref
	style     Style
	private   bool
	onUnmount func()
}

func (c *r2UnmountComp) Build(*Cx) Element {
	d := Div().Style(c.style)
	if c.ref != nil {
		d = d.Ref(c.ref)
	}
	if c.private {
		d = d.Private()
	}
	return d
}

func (c *r2UnmountComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

func TestModalFaultTombstoneDetachedRootsAndRollbackUnmount(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("phase1_reused_container_detached_roots_tombstone", func(t *testing.T) {
		t.Parallel()
		rDet := NewRef()
		phase2 := NewState(false)
		m2Pt := Point{X: 20, Y: 20}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(cx *Cx) Element {
						if phase2.Get(cx) {
							// Reuse the Column container while swapping keyed slot 0 so the old Div(Ref: rDet)
							// enters st.detachedRoots[detachMark:] (not in oldChildren directly), then panic!
							return Column(
								Keyed("new", Div().Style(plain)),
								Func(func(*Cx) Element { panic("detached-root-boom") }),
							)
						}
						return Column(
							Keyed("old", Div().Ref(rDet).Style(plain)),
							Overlay(OverlaySpec{
								Modal:   true,
								Scrim:   true,
								Content: func(*Cx) Element { return Div().Style(plain) },
							}),
						)
					},
					func(error, func()) Element { return Div().Style(plain).ID("det-p1-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rDet,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("det-p1-m2") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		phase2.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		tree := hc.win.pipeline.tree
		top := activeModalNode(tree)
		if top == nil || !top.overlayCold().faultBoundaryID.Valid() || !top.overlayCold().faultActive {
			t.Fatalf("expected outer synthetic fault modal active, got %v", top)
		}
		m2Info, err := hc.Inspect("det-p1-m2")
		if err != nil {
			t.Fatal(err)
		}
		m2Host := enclosingOverlay(tree.arena.resolve(NodeID(m2Info.NodeID)))
		if m2Host.overlayCold().isIndependentModal() || m2Host.overlayCold().ownerModalID != top.id {
			t.Fatalf("M2 must be suppressed via detachedRoots tombstone by %d, got indep=%v owner=%d",
				top.id, m2Host.overlayCold().isIndependentModal(), m2Host.overlayCold().ownerModalID)
		}
	})

	t.Run("overlay_rollback_detached_roots_unmount_private_and_local_purged_merge", func(t *testing.T) {
		t.Parallel()
		rOvDet := NewRef()
		rLocalSub := NewRef()
		gkDet := NewGlobalKey()
		triggerCrash := NewState(false)
		unmountCount := 0
		m2Pt := Point{X: 16, Y: 16}
		m3Pt := Point{X: 140, Y: 16}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(cx *Cx) Element {
								if triggerCrash.Get(cx) {
									// Reuse Column, detach the GlobalKeyed private+ref r2UnmountComp into localSt.detachedRoots,
									// also fail an inner ErrorBoundary (populating localSt.purgedRefHosts), then panic!
									return Column(
										Div().Style(plain),
										ErrorBoundary(
											func(*Cx) Element { panic("inner-local-purged-boom") },
											func(error, func()) Element { return Div().Style(plain) },
										),
										Func(func(*Cx) Element { panic("outer-overlay-rollback-boom") }),
									)
								}
								return Column(
									GlobalKeyed(gkDet, Mount(func(*InitContext) *r2UnmountComp {
										return &r2UnmountComp{
											ref:     rOvDet,
											style:   plain,
											private: true,
											onUnmount: func() {
												unmountCount++
											},
										}
									})),
									ErrorBoundary(
										func(*Cx) Element { return Div().Ref(rLocalSub).Style(plain) },
										func(error, func()) Element { return Div().Style(plain) },
									),
								)
							},
						})
					},
					func(error, func()) Element { return Div().Style(plain).ID("ov-rb-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rOvDet,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("ov-rb-m2") },
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rLocalSub,
					Position:   &m3Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("ov-rb-m3") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		triggerCrash.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		if unmountCount != 1 {
			t.Fatalf("rollbackOverlayBuild must unmount inactive localSt.detachedRoots once, got unmountCount=%d", unmountCount)
		}
		tree := hc.win.pipeline.tree
		bn := findFirstKind(tree.rootNode(), kindErrorBoundary)
		if bn == nil || bn.boundaryCold().faultModal == nil || !bn.boundaryCold().faultModal.private {
			t.Fatalf("failingPrivate must preserve .Private() from localSt.detachedRoots, got %+v", bn.boundaryCold().faultModal)
		}
		top := activeModalNode(tree)
		if top == nil || !top.overlayCold().faultBoundaryID.Valid() {
			t.Fatalf("expected outer synthetic fault modal active, got %v", top)
		}
		for _, idName := range []string{"ov-rb-m2", "ov-rb-m3"} {
			info, err := hc.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			host := enclosingOverlay(tree.arena.resolve(NodeID(info.NodeID)))
			if host.overlayCold().isIndependentModal() || host.overlayCold().ownerModalID != top.id {
				t.Fatalf("%s must be suppressed by synthetic fault modal %d, got indep=%v owner=%d",
					idName, top.id, host.overlayCold().isIndependentModal(), host.overlayCold().ownerModalID)
			}
		}
	})

	t.Run("match_purged_fault_host_penetrates_non_modal_nested_overlay", func(t *testing.T) {
		t.Parallel()
		// M1 (fault modal) -> P1 (healthy non-modal overlay) -> BN_inner (fails, unmounts rDeep).
		// hostOverlayID points to P1 (alive, !ownFault), so matchPurgedFaultHost must walk up to M1!
		rDeep := NewRef()
		crashInner := NewState(false)
		p1Pt := Point{X: 20, Y: 20}
		m2Pt := Point{X: 180, Y: 20}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element { panic("m1-own-fault") },
								func(error, func()) Element { return Div().Style(plain).ID("m1-own-fb") },
							),
							Overlay(OverlaySpec{
								Position: &p1Pt,
								Content: func(*Cx) Element {
									return ErrorBoundary(
										func(cx *Cx) Element {
											if crashInner.Get(cx) {
												panic("p1-inner-bn-boom")
											}
											return Div().Ref(rDeep).Style(plain)
										},
										func(error, func()) Element { return Div().Style(plain) },
									)
								},
							}),
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rDeep,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-penetrate") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		crashInner.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		tree := hc.win.pipeline.tree
		m1Info, err := hc.Inspect("m1-own-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Host := enclosingOverlay(tree.arena.resolve(NodeID(m1Info.NodeID)))
		m2Info, err := hc.Inspect("m2-penetrate")
		if err != nil {
			t.Fatal(err)
		}
		m2Host := enclosingOverlay(tree.arena.resolve(NodeID(m2Info.NodeID)))
		if tree.activeModalID != m1Host.id || !m1Host.overlayCold().faultActive ||
			m2Host.overlayCold().isIndependentModal() || m2Host.overlayCold().ownerModalID != m1Host.id {
			t.Fatalf("matchPurgedFaultHost must penetrate non-modal P1 to M1 %d: active=%d m2=(indep=%v owner=%d)",
				m1Host.id, tree.activeModalID, m2Host.overlayCold().isIndependentModal(), m2Host.overlayCold().ownerModalID)
		}
	})
}

func TestModalFaultCascadeDoubleErrorOverlayRemap(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("dual_key_remap_host_overlay_id_when_inner_modal_dies", func(t *testing.T) {
		t.Parallel()
		// BN_outer -> [M1 (Modal -> BN_inner unmounts r1 recording hostOverlayID=M1), SibOv crashes into BN_outer].
		// When BN_outer takes over and destroys M1, remapPurgedHosts matches deadOverlayIDs=[M1] and remaps r1 to BN_outer!
		r1 := NewRef()
		triggerBoth := NewState(false)
		sibPt := Point{X: 10, Y: 10}
		m2Pt := Point{X: 160, Y: 20}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Overlay(OverlaySpec{
								Modal: true,
								Scrim: true,
								Content: func(*Cx) Element {
									return ErrorBoundary(
										func(cx *Cx) Element {
											if triggerBoth.Get(cx) {
												panic("m1-inner-eb-boom")
											}
											return Div().Ref(r1).Style(plain)
										},
										func(error, func()) Element { return Div().Style(plain) },
									)
								},
							}),
							Overlay(OverlaySpec{
								Position: &sibPt,
								Content: func(cx *Cx) Element {
									if triggerBoth.Get(cx) {
										panic("sib-ov-escalates-to-bn-outer")
									}
									return Div().Style(plain)
								},
							}),
						)
					},
					func(error, func()) Element { return Div().Style(plain).ID("dual-outer-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: r1,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("dual-m2") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		triggerBoth.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		tree := hc.win.pipeline.tree
		top := activeModalNode(tree)
		if top == nil || !top.overlayCold().faultBoundaryID.Valid() || !top.overlayCold().faultActive {
			t.Fatalf("expected BN_outer synthetic fault modal active, got %v", top)
		}
		m2Info, err := hc.Inspect("dual-m2")
		if err != nil {
			t.Fatal(err)
		}
		m2Host := enclosingOverlay(tree.arena.resolve(NodeID(m2Info.NodeID)))
		if m2Host.overlayCold().isIndependentModal() || m2Host.overlayCold().ownerModalID != top.id {
			t.Fatalf("dual-key remap by deadOverlayIDs must suppress M2 via BN_outer %d, got indep=%v owner=%d",
				top.id, m2Host.overlayCold().isIndependentModal(), m2Host.overlayCold().ownerModalID)
		}

		// Also verify pure hostOverlayID-only remap (deadBoundaryIDs empty, hostOverlayID in deadOverlayIDs)
		// directly hits purgedHostMatchesDead's second-key branch.
		rOnlyOv := NewRef()
		refsMap := map[*Ref]purgedRefHost{rOnlyOv: {hostOverlayID: NodeID(42), hostBoundaryID: NodeID(99)}}
		nodesMap := map[NodeID]purgedRefHost{NodeID(7): {hostOverlayID: NodeID(42), hostBoundaryID: NodeID(99)}}
		remapPurgedHosts(nil, []NodeID{NodeID(42)}, NodeID(0), NodeID(100), refsMap, nodesMap)
		if refsMap[rOnlyOv] != (purgedRefHost{hostBoundaryID: NodeID(100)}) ||
			nodesMap[NodeID(7)] != (purgedRefHost{hostBoundaryID: NodeID(100)}) {
			t.Fatalf("hostOverlayID-only remap failed: refs=%+v nodes=%+v", refsMap[rOnlyOv], nodesMap[NodeID(7)])
		}
	})

	t.Run("recover_boundary_tx_fallback_detached_cascade_and_paint_defer_remap", func(t *testing.T) {
		t.Parallel()
		// 1. recoverBoundaryTx defer + cascade: BN_outer -> M1(Modal) -> BN_inner(rCas).
		// BN_inner crashes in Style (PaintBindings) -> recoverBoundaryTx(BN_inner) runs fallback directly
		// (enclosingOverlay(BN_inner) == M1 != nil, b.faultModal == nil!), which builds Column(rFb, panic)
		// so rFb enters st.detachedRoots inside recoverBoundaryTx(BN_inner) before cascading to BN_outer!
		rCas := NewRef()
		rFb := NewRef()
		crashCas := NewState(false)
		m2Pt := Point{X: 20, Y: 20}
		m3Pt := Point{X: 150, Y: 20}
		hcCas := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Div().Ref(rCas).Style(plain).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if crashCas.Get(rc) {
													panic("cas-inner-style-boom")
												}
												return ColorSurface
											}),
										})
									},
									func(error, func()) Element {
										// Runs synchronously inside recoverBoundaryTx(BN_inner) -> first child (rFb)
										// enters st.detachedRoots when second child panics, triggering lifecycle.go defer remap!
										return Column(
											Div().Ref(rFb).Style(plain),
											Func(func(*Cx) Element { panic("cas-mid-fb-reconcile-boom") }),
										)
									},
								)
							},
						})
					},
					func(error, func()) Element { return Div().Style(plain).ID("cas-outer-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rCas,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("cas-m2") },
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rFb,
					Position:   &m3Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("cas-m3") },
				}),
			),
		})
		assertNoVerifyErr(t, hcCas)
		crashCas.Set(true)
		hcCas.Frame()
		assertNoVerifyErr(t, hcCas)
		if err := hcCas.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental cascade failed: %v", err)
		}
		tCas := hcCas.win.pipeline.tree
		topCas := activeModalNode(tCas)
		if topCas == nil || !topCas.overlayCold().faultBoundaryID.Valid() {
			t.Fatalf("expected outer synthetic modal active after cascade, got %v", topCas)
		}
		for _, idName := range []string{"cas-m2", "cas-m3"} {
			info, err := hcCas.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			host := enclosingOverlay(tCas.arena.resolve(NodeID(info.NodeID)))
			if host.overlayCold().isIndependentModal() || host.overlayCold().ownerModalID != topCas.id {
				t.Fatalf("%s must be suppressed by BN_outer %d after recoverBoundaryTx defer cascade, got owner=%d",
					idName, topCas.id, host.overlayCold().ownerModalID)
			}
		}

		// 2. runFallbackInPaintTx defer remap: BN_outer -> M1(Modal) -> BN_inner(rPaintOrig2).
		// BN_inner crashes in Paint (enclosingOverlay(BN_inner) == M1 != nil), its fallback builds rPaintFb2
		// whose PaintBindings panics during runOverlayStylePhaseScoped -> runFallbackInPaintTx defer unmounts
		// BN_inner.children and records/remaps rPaintFb2 before cascading to BN_outer!
		rPaintOrig2 := NewRef()
		rPaintFb2 := NewRef()
		paintBoom2 := NewState(false)
		paintPt := Point{X: 16, Y: 16}
		hcPaint2 := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(*Cx) Element {
								return Div().Style(plain).Child(
									ErrorBoundary(
										func(cx *Cx) Element {
											_ = paintBoom2.Get(cx)
											return Div().Ref(rPaintOrig2).Style(plain)
										},
										func(error, func()) Element {
											return Div().Ref(rPaintFb2).Style(plain).Paint(PaintBindings{
												Style: func(FrameClock, *PaintStyleBuilder) {
													panic("paint-defer-fb-style-boom")
												},
											})
										},
									),
								)
							},
						})
					},
					func(error, func()) Element { return Div().Style(plain).ID("paint2-outer-fb") },
				),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rPaintFb2,
					Position:   &paintPt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("paint2-m2") },
				}),
			),
		})
		t.Cleanup(hcPaint2.Close)
		hcPaint2.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if paintBoom2.Peek() && n.cold != nil && n.cold.ref == rPaintOrig2 {
				panic("paint-defer-orig-boom")
			}
		}
		paintBoom2.Set(true)
		hcPaint2.Frame()
		tP2 := hcPaint2.win.pipeline.tree
		topP2 := activeModalNode(tP2)
		if topP2 == nil || !topP2.overlayCold().faultBoundaryID.Valid() || !topP2.overlayCold().faultActive {
			t.Fatalf("expected outer synthetic modal after runFallbackInPaintTx failure, got %v", topP2)
		}
		m2P2Info, err := hcPaint2.Inspect("paint2-m2")
		if err != nil {
			t.Fatal(err)
		}
		m2P2Host := enclosingOverlay(tP2.arena.resolve(NodeID(m2P2Info.NodeID)))
		if m2P2Host.overlayCold().isIndependentModal() || m2P2Host.overlayCold().ownerModalID != topP2.id {
			t.Fatalf("runFallbackInPaintTx defer must record/remap rPaintFb2 to outer fault modal %d, got owner=%d",
				topP2.id, m2P2Host.overlayCold().ownerModalID)
		}
	})
}

func TestModalFaultTopologyARetryMorphToTopologyBAndDeactivateClear(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("retry_refail_morphs_inner_boundary_to_topology_b_content_and_paint", func(t *testing.T) {
		t.Parallel()

		// 1. Build/Content refail morphs inner boundary into Topology B (b.failed && b.faultModal != nil).
		// subtreeHasAnyFailedBoundary must still detect the failure and force-dismiss M1 without leaking a second modal!
		morphMode := NewState(false)
		var retryBuild func()
		hcBuild := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				OnDismiss: func(*Cx) {
					morphMode.Set(true)
					if retryBuild != nil {
						retryBuild()
					}
				},
				Content: func(*Cx) Element {
					return Div().Style(plain).Child(
						ErrorBoundary(
							func(cx *Cx) Element {
								if morphMode.Get(cx) {
									return Overlay(OverlaySpec{
										Modal:   true,
										Scrim:   true,
										Content: func(*Cx) Element { panic("morph-topo-b-content-boom") },
									})
								}
								panic("initial-topo-a-boom")
							},
							func(_ error, retry func()) Element {
								if retryBuild == nil {
									retryBuild = retry
								}
								return Div().Style(plain)
							},
						),
					)
				},
			}),
		})
		assertNoVerifyErr(t, hcBuild)
		ovBuild := findOverlayHost(hcBuild.win.pipeline.tree.rootNode())
		if !hcBuild.ModalActive() || !ovBuild.overlayCold().faultActive {
			t.Fatal("expected initial Topology A fault modal active")
		}
		hcBuild.win.sendKey(KeyEvent{Key: KeyEscape})
		hcBuild.Settle()
		assertNoVerifyErr(t, hcBuild)
		if err := hcBuild.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Topology A -> B morph refail: %v", err)
		}
		if hcBuild.ModalActive() || ovBuild.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("retry refail morphing into Topology B must force-dismiss M1 without spawning second modal: active=%v phase=%d",
				hcBuild.ModalActive(), ovBuild.overlayCold().faultDismiss)
		}

		// 2. Phase 4a Paint refail morphing inner boundary into Topology B -> restarts and hits
		// handleOverlayFaultDismissGate (tx.hasRetriedFaultOverlay && subtreeHasAnyFailedBoundary) -> Forced!
		morphPaint := NewState(false)
		paintLeafRef := NewRef()
		var retryPaint func()
		hcPaint := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				OnDismiss: func(*Cx) {
					morphPaint.Set(true)
					if retryPaint != nil {
						retryPaint()
					}
				},
				Content: func(*Cx) Element {
					return Div().Style(plain).Child(
						ErrorBoundary(
							func(cx *Cx) Element {
								if morphPaint.Get(cx) {
									return Overlay(OverlaySpec{
										Modal:   true,
										Scrim:   true,
										Content: func(*Cx) Element { return Div().Ref(paintLeafRef).Style(plain) },
									})
								}
								panic("initial-topo-a-before-paint-morph")
							},
							func(_ error, retry func()) Element {
								if retryPaint == nil {
									retryPaint = retry
								}
								return Div().Style(plain)
							},
						),
					)
				},
			}),
		})
		t.Cleanup(hcPaint.Close)
		hcPaint.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if morphPaint.Peek() && n.cold != nil && n.cold.ref == paintLeafRef {
				panic("morph-topo-b-paint-boom")
			}
		}
		ovPaint := findOverlayHost(hcPaint.win.pipeline.tree.rootNode())
		hcPaint.win.sendKey(KeyEvent{Key: KeyEscape})
		hcPaint.Settle()
		if hcPaint.ModalActive() || ovPaint.overlayCold().faultDismiss != faultDismissForced {
			t.Fatalf("Phase 4a Paint refail morphing into Topology B must force-dismiss M1: active=%v phase=%d",
				hcPaint.ModalActive(), ovPaint.overlayCold().faultDismiss)
		}
	})

	t.Run("zero_frame_retry_before_escape_enters_retrying_and_stays_open", func(t *testing.T) {
		t.Parallel()
		broken := NewState(true)
		var retryFn func()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(cx *Cx) Element {
							if broken.Get(cx) {
								panic("zero-frame-boom")
							}
							return Div().Style(plain).ID("zero-frame-healed")
						},
						func(_ error, retry func()) Element {
							if retryFn == nil {
								retryFn = retry
							}
							return Div().Style(plain)
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		// Call retry() BEFORE Escape in the same unflushed turn!
		broken.Set(false)
		retryFn()
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		if ovNode.overlayCold().faultDismiss != faultDismissRetrying {
			t.Fatalf("dismissFaultModal after zero-frame retry must set faultDismissRetrying, got %d", ovNode.overlayCold().faultDismiss)
		}
		// Exercise resolveSingleOverlayLogicalWork for faultDismissRetrying too.
		if !resolveSingleOverlayLogicalWork(hc.win.pipeline.tree, ovNode) {
			t.Fatal("resolveSingleOverlayLogicalWork must return true for faultDismissRetrying")
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		if !hc.ModalActive() || ovNode.overlayCold().faultActive || ovNode.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("healed modal must stay open in Idle after zero-frame retry+Escape: active=%v fault=%v phase=%d",
				hc.ModalActive(), ovNode.overlayCold().faultActive, ovNode.overlayCold().faultDismiss)
		}
		if _, err := hc.Inspect("zero-frame-healed"); err != nil {
			t.Fatalf("expected healed content: %v", err)
		}
	})

	t.Run("retrying_deactivate_core_clears_lock_on_anchor_invalid_self_cycle_and_max_rounds", func(t *testing.T) {
		t.Parallel()
		// Legitimate end-to-end flow (no private field tampering):
		// active fault modal -> Escape -> OnDismiss calls retry() + switches to one of 4 deactivation/rejection
		// modes -> Retrying passes gate into anchor/classifyRemainingOverlays -> deactivateOverlayCore clears to Idle
		// -> exact ov.state and ov.lastDiagSig.code asserted -> valid anchor + healed content reopens cleanly!
		type deactCase struct {
			name      string
			wantState overlayState
			wantDiag  overlayRejectCode
		}
		cases := []deactCase{
			{name: "anchorInvalid", wantState: overlayInactive},
			{name: "anchorSelfRejected", wantState: overlayRejected, wantDiag: ovRejectSelfAnchor},
			{name: "anchorCycle", wantState: overlayRejected, wantDiag: ovRejectAnchorCycle},
			{name: "maxRounds", wantState: overlayRejected, wantDiag: ovRejectMaxRounds},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				broken := NewState(true)
				deactMode := NewState(0) // 0=active fault modal on valid anchor, 1=deactivation/rejection, 2=healed
				validAnchor := NewRef()
				selfRef := NewRef()
				cycRefA, cycRefB := NewRef(), NewRef()
				chainRefs := make([]*Ref, maxOverlayRounds+2)
				for i := range chainRefs {
					chainRefs[i] = NewRef()
				}
				rootPt := Point{X: 10, Y: 10}
				cycPt := Point{X: 160, Y: 10}
				var retryFn func()

				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  400,
					Height: 300,
					Root: Func(func(cx *Cx) Element {
						m := deactMode.Get(cx)
						var anchorHost Element
						if !(tc.name == "anchorInvalid" && m == 1) {
							anchorHost = Div().Ref(validAnchor).Style(NewStyle().Width(40).Height(20).Build())
						}
						spec := OverlaySpec{
							Modal:     true,
							AnchorRef: validAnchor,
							OnDismiss: func(*Cx) {
								if retryFn != nil {
									retryFn()
								}
								deactMode.Set(1)
							},
							Content: func(cx2 *Cx) Element {
								if tc.name == "anchorSelfRejected" {
									return Div().Ref(selfRef).Style(plain).Child(
										ErrorBoundary(
											func(cx3 *Cx) Element {
												if broken.Get(cx3) {
													panic("self-rej-boom")
												}
												return Div().Style(plain).ID("reopened-ok")
											},
											func(_ error, retry func()) Element {
												if retryFn == nil {
													retryFn = retry
												}
												return Div().Style(plain)
											},
										),
									)
								}
								if tc.name == "anchorCycle" {
									return Div().Ref(cycRefA).Style(plain).Child(
										ErrorBoundary(
											func(cx3 *Cx) Element {
												if broken.Get(cx3) {
													panic("cyc-boom")
												}
												return Div().Style(plain).ID("reopened-ok")
											},
											func(_ error, retry func()) Element {
												if retryFn == nil {
													retryFn = retry
												}
												return Div().Style(plain)
											},
										),
									)
								}
								return ErrorBoundary(
									func(cx3 *Cx) Element {
										if broken.Get(cx3) {
											panic("deact-clear-boom")
										}
										return Div().Style(plain).ID("reopened-ok")
									},
									func(_ error, retry func()) Element {
										if retryFn == nil {
											retryFn = retry
										}
										return Div().Style(plain)
									},
								)
							},
						}
						var extras []Element
						if tc.name == "anchorCycle" {
							// Keep partner overlay mounted from frame 1 so cycRefB is bound before switching to mutual cycle!
							partnerSpec := OverlaySpec{
								Content: func(*Cx) Element { return Div().Ref(cycRefB).Style(plain) },
							}
							if m == 1 {
								spec.AnchorRef = cycRefB
								partnerSpec.AnchorRef = cycRefA
							} else {
								partnerSpec.Position = &cycPt
							}
							extras = append(extras, Overlay(partnerSpec))
						}
						if m == 1 {
							switch tc.name {
							case "anchorSelfRejected":
								spec.AnchorRef = selfRef
							case "maxRounds":
								// Reverse declaration order forces 1 layer per round: chain[0..maxOverlayRounds-1] consume all
								// maxOverlayRounds=8 rounds so chainRefs[maxOverlayRounds-1] is bound & ready when the loop
								// ends, placing the modal in classifyRemainingOverlays' maxRoundsSet (ovRejectMaxRounds)!
								spec.AnchorRef = chainRefs[maxOverlayRounds-1]
								for i := maxOverlayRounds - 1; i >= 1; i-- {
									idx := i
									extras = append(extras, Overlay(OverlaySpec{
										AnchorRef: chainRefs[idx-1],
										Content:   func(*Cx) Element { return Div().Ref(chainRefs[idx]).Style(plain) },
									}))
								}
								extras = append(extras, Overlay(OverlaySpec{
									Position: &rootPt,
									Content:  func(*Cx) Element { return Div().Ref(chainRefs[0]).Style(plain) },
								}))
							}
						}
						children := make([]Element, 0, 2+len(extras))
						children = append(children, anchorHost, Overlay(spec))
						children = append(children, extras...)
						return Column(children...)
					}),
				})
				assertNoVerifyErr(t, hc)
				ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
				if !hc.ModalActive() || !ovNode.overlayCold().faultActive || retryFn == nil {
					t.Fatalf("%s: expected active fault modal with retryFn before Escape", tc.name)
				}
				// Step 1: Escape triggers OnDismiss -> retry() sets Retrying + switches to deactivation/rejection mode!
				hc.win.sendKey(KeyEvent{Key: KeyEscape})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s: VerifyIncremental after deactivation/rejection: %v", tc.name, err)
				}
				ov := ovNode.overlayCold()
				if ov.faultDismiss != faultDismissIdle {
					t.Fatalf("%s: deactivateOverlayCore must clear Retrying -> Idle, got %d", tc.name, ov.faultDismiss)
				}
				if ov.state != tc.wantState {
					t.Fatalf("%s: ov.state = %v, want %v", tc.name, ov.state, tc.wantState)
				}
				if tc.wantState == overlayRejected {
					if !ov.hasDiagSig || ov.lastDiagSig.code != tc.wantDiag {
						t.Fatalf("%s: ov.lastDiagSig = (has=%v code=%v), want code=%v", tc.name, ov.hasDiagSig, ov.lastDiagSig.code, tc.wantDiag)
					}
				} else if ov.hasDiagSig {
					t.Fatalf("%s: expected silent inactive without diagSig, got %+v", tc.name, ov.lastDiagSig)
				}
				// Step 2: restore valid anchor and healthy content -> modal reopens cleanly!
				broken.Set(false)
				deactMode.Set(2)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s: VerifyIncremental after reopen: %v", tc.name, err)
				}
				if !hc.ModalActive() {
					t.Fatalf("%s: modal must reopen healthy after deactivation cleared lock", tc.name)
				}
				if _, err := hc.Inspect("reopened-ok"); err != nil {
					t.Fatalf("%s: expected reopened-ok content: %v", tc.name, err)
				}
			})
		}
	})
}

func TestModalFaultTopologyBExplicitExitNestedOverlayAndReappear(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	hoverStyle := NewStyle().Width(60).Height(24).
		Background(ColorSurface).
		Hover(NewStyle().Background(ColorSurfaceHover).Build()).
		Build()

	for _, nested := range []bool{false, true} {
		name := "main_tree"
		if nested {
			name = "nested_non_modal_overlay"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			hideWrap := NewState(false)
			fbVer := NewState(1)
			fallbackCalls := 0
			outerPt := Point{X: 10, Y: 60}

			buildSubtree := func(cx *Cx) Element {
				st := NewStyle()
				if hideWrap.Get(cx) {
					st = st.Hidden(true)
				}
				return Div().Style(st.Build()).Child(
					ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Modal: true,
								Scrim: true,
								OnDismiss: func(*Cx) {
									hideWrap.Set(true)
								},
								Content: func(*Cx) Element { panic("nested-topo-b-boom") },
							})
						},
						func(error, func()) Element {
							if !app.isVerifyReadOnly() {
								fallbackCalls++
							}
							return Div().Style(plain).ID(fmt.Sprintf("fb-v%d", fbVer.Peek()))
						},
					),
				)
			}

			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				App:    app,
				Width:  360,
				Height: 260,
				Root: Column(
					Div().Style(hoverStyle).ID("main-hover-btn"),
					Func(func(cx *Cx) Element {
						if nested {
							return Overlay(OverlaySpec{
								Position: &outerPt,
								Content:  buildSubtree,
							})
						}
						return buildSubtree(cx)
					}),
				),
			})
			assertNoVerifyErr(t, hc)
			if !hc.ModalActive() || fallbackCalls != 1 {
				t.Fatalf("expected active Topology B modal with 1 fallback call, got active=%v calls=%d", hc.ModalActive(), fallbackCalls)
			}

			// Escape -> onDismiss synchronously hides ancestor wrapper -> 1-frame convergence, 0 extra fallback calls!
			hc.win.sendKey(KeyEvent{Key: KeyEscape})
			hc.Frame()
			assertNoVerifyErr(t, hc)
			if hc.win.pipeline.hasFrameWork() {
				t.Fatal("explicit hidden exit must converge in 1 frame with zero orphan dirty bits")
			}
			if fallbackCalls != 1 {
				t.Fatalf("explicit hidden exit must not rerun fallback: calls=%d want 1", fallbackCalls)
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental after hidden exit: %v", err)
			}

			// Follow-up pure main-tree hover frame (no Phase 1) must stay clean and pass Oracle!
			hoverInfo, err := hc.Inspect("main-hover-btn")
			if err != nil {
				t.Fatal(err)
			}
			hc.win.sendPointer(PointerEvent{
				Phase:     PointerMove,
				Type:      PointerMouse,
				PointerID: MousePointerID,
				Position:  Point{X: hoverInfo.Bounds.X + 10, Y: hoverInfo.Bounds.Y + 10},
			})
			hc.Frame()
			assertNoVerifyErr(t, hc)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental after pure main hover frame: %v", err)
			}

			// Unhide wrapper after bumping fallback version -> lazy closure must rebuild fresh fb-v2!
			fbVer.Set(2)
			hideWrap.Set(false)
			hc.Settle()
			assertNoVerifyErr(t, hc)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental after unhide reappear: %v", err)
			}
			if !hc.ModalActive() || fallbackCalls != 2 {
				t.Fatalf("unhide must restore modal via lazy fallback rebuild: active=%v calls=%d want 2", hc.ModalActive(), fallbackCalls)
			}
			if _, err := hc.Inspect("fb-v2"); err != nil {
				t.Fatalf("expected fresh lazy fallback fb-v2, got err=%v", err)
			}
			if _, btn := activeFaultEscapeCloseNode(hc.win.pipeline.tree); btn == nil || btn.bounds.Empty() {
				t.Fatalf("expected closeBtn restored after reappear, got %v", btn)
			}
		})
	}
}

func TestModalFaultCloseBtnThemeFocusAndRestartInheritance(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	th1 := *LightTheme()
	th2 := th1
	th2.Focus = RGBA(0xff0080, 0.9)

	app := NewApp()
	app.SetTheme(&th1)
	crashSibling := NewState(false)
	unrelated := NewState(0)
	sibPt := Point{X: 12, Y: 12}

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  360,
		Height: 260,
		Root: Column(
			Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("close-theme-boom") },
						func(error, func()) Element { return Div().Style(plain) },
					)
				},
			}),
			ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &sibPt,
						Content: func(cx *Cx) Element {
							if crashSibling.Get(cx) {
								panic("sib-restart-during-theme-focus")
							}
							return Div().Style(NewStyle().Width(30).Height(20).Build())
						},
					})
				},
				func(error, func()) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
			),
			Func(func(cx *Cx) Element {
				_ = unrelated.Get(cx)
				return Overlay(OverlaySpec{Content: nil})
			}),
		),
	})
	assertNoVerifyErr(t, hc)
	_, closeBtn := activeFaultEscapeCloseNode(hc.win.pipeline.tree)
	if closeBtn == nil {
		t.Fatal("expected closeBtn on fault modal")
	}
	// Focus closeBtn via keyboard Tab so focus ring is visible.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if hc.FocusedNode() != uint64(closeBtn.id) {
		t.Fatalf("expected closeBtn %d focused, got %d", closeBtn.id, hc.FocusedNode())
	}

	// Switch ONLY Theme.Focus AND trigger sibling Overlay crash (needMainRestart) in the same frame!
	// closeBtn.addInhDirtyMask(inhTheme) must survive the restart and repaint the focus ring in th2.Focus.
	paintsBeforeTheme := hc.Counters().Paints
	app.SetTheme(&th2)
	crashSibling.Set(true)
	hc.Frame()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Theme.Focus + sibling restart: %v", err)
	}
	if hc.Counters().Paints <= paintsBeforeTheme {
		t.Fatalf("expected focus ring repaint on Theme.Focus switch: paints %d -> %d", paintsBeforeTheme, hc.Counters().Paints)
	}
	if hc.FocusedNode() != uint64(closeBtn.id) {
		t.Fatalf("closeBtn %d must remain focused after Theme.Focus + sibling restart, got %d", closeBtn.id, hc.FocusedNode())
	}
	wantFocusCol := toSceneColor(th2.Focus.Resolve(&th2))
	wantFocusRect := toSceneRect(expandRect(closeBtn.bounds, focusRingWidth))
	foundFocusQuad := false
	for _, q := range hc.win.pipeline.render.presentedScene().Quads {
		if q.Bounds == wantFocusRect && q.BorderColor == wantFocusCol && q.BorderWidth == focusRingWidth {
			foundFocusQuad = true
			break
		}
	}
	if !foundFocusQuad {
		t.Fatalf("expected exact focus ring quad Bounds=%+v BorderColor=%+v BorderWidth=%v on closeBtn",
			wantFocusRect, wantFocusCol, focusRingWidth)
	}

	// Unrelated non-theme frame forcing runOverlaySlowPath must NOT repaint (visualStale == false)!
	paintsBeforeUnrelated := hc.Counters().Paints
	unrelated.Set(1)
	hc.Frame()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after unrelated slow-path frame: %v", err)
	}
	if hc.Counters().Paints != paintsBeforeUnrelated {
		t.Fatalf("non-theme unrelated slow-path frame must not repaint focused closeBtn: paints %d -> %d",
			paintsBeforeUnrelated, hc.Counters().Paints)
	}
}

func TestModalSiblingMultiCloseFocusRestore(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	showM1 := NewState(false)
	showM2 := NewState(false)

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  360,
		Height: 260,
		Root: Func(func(cx *Cx) Element {
			var m1, m2 Element
			if showM1.Get(cx) {
				m1 = Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Div().Focusable(true).Style(plain).ID("sib-m1-btn")
					},
				})
			}
			if showM2.Get(cx) {
				m2 = Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Div().Focusable(true).Style(plain).ID("sib-m2-btn")
					},
				})
			}
			return Column(
				Div().Focusable(true).Style(plain).ID("main-origin-btn"),
				m1,
				m2,
			)
		}),
	})
	assertNoVerifyErr(t, hc)

	mainInfo, err := hc.Inspect("main-origin-btn")
	if err != nil {
		t.Fatal(err)
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Settle()
	if hc.FocusedNode() != mainInfo.NodeID {
		t.Fatalf("expected main-origin-btn %d focused, got %d", mainInfo.NodeID, hc.FocusedNode())
	}

	// Open independent sibling modal M1 -> focuses sib-m1-btn, records returnFocus=main-origin-btn.
	showM1.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	m1Btn, err := hc.Inspect("sib-m1-btn")
	if err != nil {
		t.Fatal(err)
	}
	if hc.FocusedNode() != m1Btn.NodeID {
		t.Fatalf("expected sib-m1-btn %d focused, got %d", m1Btn.NodeID, hc.FocusedNode())
	}

	// Open independent sibling modal M2 -> focuses sib-m2-btn, records returnFocus=sib-m1-btn.
	showM2.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	m2Btn, err := hc.Inspect("sib-m2-btn")
	if err != nil {
		t.Fatal(err)
	}
	if hc.FocusedNode() != m2Btn.NodeID {
		t.Fatalf("expected sib-m2-btn %d focused, got %d", m2Btn.NodeID, hc.FocusedNode())
	}

	// Close BOTH sibling modals M1 and M2 in the same frame!
	// M2's prevFocusOverlays only contains M2 (whose returnFocus=sib-m1-btn is dead);
	// syncAndPruneOverlayStack must fall through closedEntries from prevActiveModalID to M1 and restore main-origin-btn!
	showM1.Set(false)
	showM2.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after sibling multi-close: %v", err)
	}
	if hc.FocusedNode() != mainInfo.NodeID {
		t.Fatalf("same-frame close of sibling modals M1+M2 must restore focus to main-origin-btn %d, got %d",
			mainInfo.NodeID, hc.FocusedNode())
	}
}

func TestModalTopologyBRetriedSubBoundaryOuterCrash(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	sibBeforeCrash := NewState(false)
	innerBroken := NewState(true)
	var innerRetry func()

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  360,
		Height: 260,
		Root: ErrorBoundary(
			func(cx *Cx) Element {
				crashBefore := sibBeforeCrash.Get(cx)
				return Column(
					// Preceding sibling panics BEFORE InnerEB gets a chance to rebuild after retry()!
					Func(func(*Cx) Element {
						if crashBefore {
							panic("preceding-sibling-boom")
						}
						return Div().Style(plain)
					}),
					ErrorBoundary(
						func(cx2 *Cx) Element {
							if innerBroken.Get(cx2) {
								return Overlay(OverlaySpec{
									Modal:   true,
									Scrim:   true,
									Content: func(*Cx) Element { panic("inner-topo-b-boom") },
								})
							}
							return Div().Style(plain)
						},
						func(_ error, retry func()) Element {
							if innerRetry == nil {
								innerRetry = retry
							}
							return Div().Style(plain)
						},
					),
				)
			},
			func(error, func()) Element { return Div().Style(plain).ID("outer-migrated-fb") },
		),
	})
	assertNoVerifyErr(t, hc)
	if !hc.ModalActive() {
		t.Fatal("expected inner Topology B fault modal active initially")
	}

	// Call innerRetry() (clears InnerEB.failed=false) AND crash preceding sibling in the same frame.
	// InnerEB has NOT rebuilt yet (not in st.recoveredFaultBoundaries), so OuterEB MUST preserve and migrate its active fault modal!
	innerBroken.Set(false)
	innerRetry()
	sibBeforeCrash.Set(true)
	hc.Frame()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
	outerBN := hc.win.pipeline.tree.rootNode()
	if outerBN.boundaryCold().faultModal == nil || !outerBN.boundaryCold().faultModal.scrim || !hc.ModalActive() {
		t.Fatalf("unrebuilt retried sub-boundary active fault modal must migrate to OuterEB: fm=%+v active=%v",
			outerBN.boundaryCold().faultModal, hc.ModalActive())
	}
}
