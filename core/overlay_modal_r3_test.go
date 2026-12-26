package core

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type r3StaticWrapComp struct {
	build func(*Cx) Element
}

func (c *r3StaticWrapComp) Build(cx *Cx) Element {
	return c.build(cx)
}

// TestModalTopologyBLazyFallbackPurePhase23cRecovery verifies 2c-R3-3 / 2c-R3-5:
//  1. Forced -> Hidden(true) -> Idle -> Hidden(false) runs strictly in Phase 2/3c (0 Renders increase)
//     via Focus(Hidden(true)) + settleFocusOnCommit auto-blur, covering normal v2 rebuild,
//     nil fallback (empty + centered closeBtn), and multi-element Fragment slotErr escalation to OuterEB.
//  2. Clean Component wrapping ErrorBoundary ensures first-frame Hidden(true) crash -> unhide
//     and active Idle -> Hidden(true) -> unhide both invoke makeLazyFaultModalFallbackContent
//     without re-entering reconcileErrorBoundary, with full Oracle parity.
func TestModalTopologyBLazyFallbackPurePhase23cRecovery(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	focusHideStyle := NewStyle().Width(120).Height(40).
		Focus(NewStyle().Hidden(true).Build()).
		Build()

	t.Run("forced_to_hidden_to_idle_to_unhide_zero_renders_all_lazy_branches", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"normal_v2", "nil_fallback", "multi_element_slot_err"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				fbStage := 1
				fbCalls := 0
				var innerFallback func(error, func()) Element
				if mode != "nil_fallback" {
					innerFallback = func(error, func()) Element {
						if !app.isVerifyReadOnly() {
							fbCalls++
						}
						if fbStage == 2 {
							if mode == "multi_element_slot_err" {
								return Fragment(Div().Style(plain), Div().Style(plain))
							}
							return Div().Style(plain).ID("lazy-fb-v2")
						}
						return Div().Style(plain).ID("lazy-fb-v1")
					}
				}
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  360,
					Height: 260,
					Root: ErrorBoundary(
						func(*Cx) Element {
							return Div().Focusable(true).Style(focusHideStyle).ID("focus-hide-wrap").Child(
								ErrorBoundary(
									func(*Cx) Element {
										return Overlay(OverlaySpec{
											Modal:   true,
											Scrim:   true,
											Content: func(*Cx) Element { panic("forced-lazy-boom") },
										})
									},
									innerFallback,
								),
							)
						},
						func(error, func()) Element { return Div().Style(plain).ID("outer-escalated-fb") },
					),
				})
				assertNoVerifyErr(t, hc)
				if !hc.ModalActive() {
					t.Fatal("expected initial Topology B fault modal active")
				}
				wrapInfo, err := hc.Inspect("focus-hide-wrap")
				if err != nil {
					t.Fatal(err)
				}
				wrapNode := hc.win.pipeline.tree.arena.resolve(NodeID(wrapInfo.NodeID))
				innerBN := findFirstKind(wrapNode, kindErrorBoundary)
				if innerBN == nil || innerBN.boundaryCold().faultModal == nil {
					t.Fatal("expected inner ErrorBoundary with faultModal")
				}

				// Step 1: Escape forces Topology B into Pending (discrete flush must see logical work),
				// then Frame settles Pending -> Forced (retaining 0-child inactive synth host).
				hc.win.sendKey(KeyEvent{Key: KeyEscape})
				if !hc.win.hasLogicalWorkForDiscreteFlush() {
					t.Fatal("Pending Topology B fault modal must report logical work for discrete flush")
				}
				hc.Frame()
				assertNoVerifyErr(t, hc)
				if hc.win.pipeline.hasFrameWork() {
					t.Fatal("Topology B Pending -> Forced must settle in 1 frame")
				}
				if hc.ModalActive() || innerBN.boundaryCold().faultModal.dismissPhase != faultDismissForced || len(innerBN.children) != 1 {
					t.Fatalf("expected Forced with 0-child inactive synth host: active=%v phase=%d children=%d",
						hc.ModalActive(), innerBN.boundaryCold().faultModal.dismissPhase, len(innerBN.children))
				}
				synth := innerBN.children[0]
				if synth.overlayCold().state != overlayInactive || len(synth.children) != 0 {
					t.Fatalf("expected 0-child overlayInactive host, got state=%v children=%d", synth.overlayCold().state, len(synth.children))
				}

				// Step 2: Exercise resolveSingleOverlayLogicalWork on Forced Topology B with non-spec dirty bit ->
				// silent clear returns false without scheduling discrete flush; theme switch also settles in 1 frame.
				hc.win.pipeline.tree.markDirty(synth, dirtyPaint)
				if hc.win.hasLogicalWorkForDiscreteFlush() {
					t.Fatal("non-spec paint dirtiness on Forced Topology B must not force discrete flush")
				}
				if synth.overlayCold().ovDirty != 0 || synth.dirty&subDirtyOverlay != 0 {
					t.Fatalf("resolveSingleOverlayLogicalWork must clear non-spec dirty on Forced Topology B: ovDirty=%v subOverlay=%v",
						synth.overlayCold().ovDirty, synth.dirty&subDirtyOverlay != 0)
				}
				rendersBefore := hc.Counters().Renders
				app.SetTheme(DarkTheme())
				hc.Frame()
				assertNoVerifyErr(t, hc)
				if hc.Counters().Renders != rendersBefore {
					t.Fatalf("theme switch under Forced Topology B must not run Phase 1: %d -> %d", rendersBefore, hc.Counters().Renders)
				}
				if hc.win.pipeline.hasFrameWork() {
					t.Fatal("non-spec dirty under Forced Topology B must settle in 1 frame")
				}

				// Step 3a (Frame A): Tab records pending focus intent -> first Frame settles focus onto focus-hide-wrap
				// and marks dirtyStyle for Frame B (pure Phase 2, 0 Renders).
				hc.win.sendKey(KeyEvent{Key: KeyTab})
				hc.Frame()
				if hc.Counters().Renders != rendersBefore {
					t.Fatalf("Tab focus settle must stay in pure Phase 2 (0 Renders): %d -> %d", rendersBefore, hc.Counters().Renders)
				}
				if hc.FocusedNode() != wrapInfo.NodeID {
					t.Fatalf("expected focus-hide-wrap (%d) focused after Frame A, got %d", wrapInfo.NodeID, hc.FocusedNode())
				}

				// Step 3b (Frame B): Focus(Hidden(true)) hides wrapper in pure Phase 2/3c (0 Renders) ->
				// deactivateOverlayCore clears Forced -> Idle and resets lazy provider; commit auto-blurs hidden focus
				// and schedules Frame C for unhide.
				hc.Frame()
				if hc.Counters().Renders != rendersBefore {
					t.Fatalf("Focus(Hidden(true)) must stay in pure Phase 2/3c (0 Renders): %d -> %d", rendersBefore, hc.Counters().Renders)
				}
				if innerBN.boundaryCold().faultModal.dismissPhase != faultDismissIdle {
					t.Fatalf("Hidden(true) on Forced Topology B must clear lock to Idle, got %d", innerBN.boundaryCold().faultModal.dismissPhase)
				}
				if hc.FocusedNode() != 0 {
					t.Fatalf("settleFocusOnCommit must auto-blur hidden focus-hide-wrap, got focused=%d", hc.FocusedNode())
				}
				if !hc.win.pipeline.hasFrameWork() {
					t.Fatal("expected auto-blur to schedule pending pure Phase 2/3c unhide work for Step 4")
				}

				// Step 4: Next frame applies auto-blur -> Hidden(false) in pure Phase 2/3c (0 Renders!) ->
				// triggers makeLazyFaultModalFallbackContent!
				fbStage = 2
				hc.Frame()
				assertNoVerifyErr(t, hc)
				if hc.Counters().Renders != rendersBefore {
					t.Fatalf("unhide via auto-blur must stay in pure Phase 2/3c (0 Renders): %d -> %d", rendersBefore, hc.Counters().Renders)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("VerifyIncremental after pure Phase 2/3c lazy restore: %v", err)
				}
				if !hc.ModalActive() {
					t.Fatal("modal must become active after pure Phase 2/3c unhide")
				}
				switch mode {
				case "normal_v2":
					if fbCalls != 2 {
						t.Fatalf("expected 2 fallback calls (init + lazy v2), got %d", fbCalls)
					}
					if _, err := hc.Inspect("lazy-fb-v2"); err != nil {
						t.Fatalf("expected lazy-fb-v2 rendered: %v", err)
					}
					if _, btn := activeFaultEscapeCloseNode(hc.win.pipeline.tree); btn == nil || btn.bounds.Empty() {
						t.Fatalf("expected closeBtn mounted on restored normal_v2 modal, got %v", btn)
					}
				case "nil_fallback":
					if _, btn := activeFaultEscapeCloseNode(hc.win.pipeline.tree); btn == nil || btn.bounds.Empty() {
						t.Fatalf("nil fallback restore must mount centered closeBtn, got %v", btn)
					}
				case "multi_element_slot_err":
					if _, err := hc.Inspect("outer-escalated-fb"); err != nil {
						t.Fatalf("multi-element Fragment slotErr in lazy fallback must escalate to OuterEB: %v", err)
					}
				}
			})
		}
	})

	t.Run("component_isolated_first_frame_hidden_crash_and_idle_hide_unhide", func(t *testing.T) {
		t.Parallel()
		for _, startHidden := range []bool{true, false} {
			name := "idle_hide_then_unhide"
			if startHidden {
				name = "first_frame_hidden_crash_then_unhide"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				hideAnc := NewState(startHidden)
				fbStage := 1
				fbCalls := 0
				// Clean Component isolates ErrorBoundary from outer Func Phase 1 rebuilds so
				// toggling hideAnc ONLY updates ancestor Div style (zero reconcileErrorBoundary reruns)!
				staticEB := Mount(func(*InitContext) *r3StaticWrapComp {
					return &r3StaticWrapComp{
						build: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Overlay(OverlaySpec{
										Modal:   true,
										Scrim:   true,
										Content: func(*Cx) Element { panic("comp-isolated-boom") },
									})
								},
								func(error, func()) Element {
									if !app.isVerifyReadOnly() {
										fbCalls++
									}
									if fbStage == 2 {
										return Div().Style(plain).ID("comp-lazy-v2")
									}
									return Div().Style(plain).ID("comp-lazy-v1")
								},
							)
						},
					}
				})
				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  360,
					Height: 260,
					Root: Func(func(cx *Cx) Element {
						st := NewStyle()
						if hideAnc.Get(cx) {
							st = st.Hidden(true)
						}
						return Div().Style(st.Build()).Child(staticEB)
					}),
				})
				assertNoVerifyErr(t, hc)
				if startHidden {
					if hc.ModalActive() {
						t.Fatal("first-frame crash under Hidden(true) ancestor must stay inactive")
					}
				} else {
					if !hc.ModalActive() {
						t.Fatal("active Idle modal expected initially")
					}
					hideAnc.Set(true)
					hc.Frame()
					assertNoVerifyErr(t, hc)
					if hc.ModalActive() {
						t.Fatal("hiding ancestor must deactivate Idle modal")
					}
				}
				callsBeforeUnhide := fbCalls
				fbStage = 2
				hideAnc.Set(false)
				hc.Frame()
				assertNoVerifyErr(t, hc)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("VerifyIncremental after Component-isolated unhide: %v", err)
				}
				if !hc.ModalActive() {
					t.Fatal("unhiding ancestor must activate lazy fallback modal")
				}
				if fbCalls != callsBeforeUnhide+1 {
					t.Fatalf("unhide must invoke makeLazyFaultModalFallbackContent once: calls %d -> %d", callsBeforeUnhide, fbCalls)
				}
				if _, err := hc.Inspect("comp-lazy-v2"); err != nil {
					t.Fatalf("expected fresh comp-lazy-v2 from lazy fallback: %v", err)
				}
			})
		}
	})
}

// TestModalR3Phase23cRecoveryTrackPreservesRetriedTopologyB verifies 2c-R3-1:
// When InnerEB inside ovGood has called retry() (failed=false) but has not rebuilt yet,
// a Phase 2/3c crash in a sibling (including recoverBoundaryCascadeTx cascade resetting capCtx)
// must still recognize InnerEB via tx.recoveredFaultBoundaries and migrate its active fault modal.
func TestModalR3Phase23cRecoveryTrackPreservesRetriedTopologyB(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	for _, cascade := range []bool{false, true} {
		name := "direct_phase3c_crash"
		if cascade {
			name = "cascade_reset_capctx_crash"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			innerBroken := NewState(true)
			crashSib := NewState(false)
			var innerRetry func()
			ovCrashPt := Point{X: 10, Y: 10}
			ovGoodPt := Point{X: 140, Y: 10}

			buildInner := func(*Cx) Element {
				return Column(
					// Declared BEFORE ovGood so Phase 3c processes ovCrash first, crashing BEFORE ovGood rebuilds InnerEB!
					Overlay(OverlaySpec{
						Position: &ovCrashPt,
						Content: func(cx *Cx) Element {
							if crashSib.Get(cx) {
								panic("sib-ov-phase3c-before-ovgood")
							}
							return Div().Style(plain)
						},
					}),
					Overlay(OverlaySpec{
						Position: &ovGoodPt,
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(cx *Cx) Element {
									if innerBroken.Get(cx) {
										return Overlay(OverlaySpec{
											Modal:   true,
											Scrim:   true,
											Content: func(*Cx) Element { panic("ovgood-inner-topo-b") },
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
							)
						},
					}),
				)
			}

			var root Element
			if cascade {
				root = ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							buildInner,
							func(error, func()) Element { panic("mid-eb-cascade-boom") },
						)
					},
					func(error, func()) Element { return Div().Style(plain).ID("outer-r3-1-fb") },
				)
			} else {
				root = ErrorBoundary(
					buildInner,
					func(error, func()) Element { return Div().Style(plain).ID("outer-r3-1-fb") },
				)
			}

			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Root:   root,
			})
			assertNoVerifyErr(t, hc)
			if !hc.ModalActive() || innerRetry == nil {
				t.Fatal("expected initial Topology B fault modal inside ovGood")
			}

			// Call innerRetry() (clears InnerEB.failed=false) + crash preceding sibling ovCrash in Phase 3c!
			// InnerEB has NOT rebuilt yet (absent from tx.recoveredFaultBoundaries) -> must migrate to OuterEB!
			innerBroken.Set(false)
			innerRetry()
			crashSib.Set(true)
			hc.Frame()
			assertNoVerifyErr(t, hc)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental failed: %v", err)
			}
			outerBN := hc.win.pipeline.tree.rootNode()
			if outerBN.boundaryCold().faultModal == nil || !outerBN.boundaryCold().faultModal.scrim || !hc.ModalActive() {
				t.Fatalf("Phase 3c OuterEB recovery (cascade=%v) must preserve unrebuilt retried Topology B modal: fm=%+v active=%v",
					cascade, outerBN.boundaryCold().faultModal, hc.ModalActive())
			}
		})
	}
}

// TestModalR3GlobalKeyMigrationParentOwnershipAndClaimedOrderCapture verifies 2c-R3-2:
//  1. Cross-sibling GlobalKey migration OUT of BN_source (both direct child and deep descendant)
//     before BN_source panics in Phase 1 must NOT ghost-capture the migrated modals or hijack their tombstones.
//  2. Cross-sibling GlobalKey migration INTO a newly created container inside BN_target
//     before a later sibling panics must capture the migrated modal via st.claimedOrder[claimMark:].
func TestModalR3GlobalKeyMigrationParentOwnershipAndClaimedOrderCapture(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("migrate_out_direct_and_deep_no_ghost_capture_or_tombstone_hijack", func(t *testing.T) {
		t.Parallel()
		gkDirect := NewGlobalKey()
		gkDeep := NewGlobalKey()
		rDirect := NewRef()
		rDeep := NewRef()
		moved := NewState(false)
		w1Pt := Point{X: 10, Y: 10}
		w2Pt := Point{X: 130, Y: 10}

		makeModalDirect := func() Element {
			return GlobalKeyed(gkDirect, Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return Div().Ref(rDirect).Style(plain).ID("migrated-direct-m")
				},
			}))
		}
		makeModalDeep := func() Element {
			return GlobalKeyed(gkDeep, Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return Div().Ref(rDeep).Style(plain).ID("migrated-deep-m")
				},
			}))
		}

		hostPt := Point{X: 0, Y: 0}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				isMoved := moved.Get(cx)
				var deepReceiver Element
				if isMoved {
					deepReceiver = makeModalDeep()
				} else {
					deepReceiver = Div().Style(plain)
				}
				return Column(
					// Direct-child migration inside a non-modal overlay: ensures enclosingOverlay(BN_direct) != nil
					// so callInBoundary runs BOTH captureFaultModalFromPhase1(oldChildren) AND
					// collectDirectOwnedPurgedFaultMeta(oldChildren, BN_direct) where oldChildren[0].parentPtr != BN_direct!
					Overlay(OverlaySpec{
						Position: &hostPt,
						Content: func(cx2 *Cx) Element {
							mv := moved.Get(cx2)
							var directReceiver Element
							if mv {
								directReceiver = makeModalDirect()
							} else {
								directReceiver = Div().Style(plain)
							}
							return Column(
								directReceiver,
								ErrorBoundary(
									func(*Cx) Element {
										if mv {
											panic("bn-direct-after-migrate-out")
										}
										return makeModalDirect()
									},
									func(error, func()) Element { return Div().Style(plain).ID("bn-direct-plain-fb") },
								),
							)
						},
					}),
					deepReceiver,
					ErrorBoundary(
						func(*Cx) Element {
							if isMoved {
								// BN_deep panics after its deep descendant gkDeep was migrated away!
								panic("bn-deep-after-migrate-out")
							}
							return Div().Style(plain).Child(makeModalDeep())
						},
						func(error, func()) Element { return Div().Style(plain).ID("bn-deep-plain-fb") },
					),
					Overlay(OverlaySpec{
						Modal:      true,
						TriggerRef: rDirect,
						Position:   &w1Pt,
						Content:    func(*Cx) Element { return Div().Style(plain).ID("watch-direct") },
					}),
					Overlay(OverlaySpec{
						Modal:      true,
						TriggerRef: rDeep,
						Position:   &w2Pt,
						Content:    func(*Cx) Element { return Div().Style(plain).ID("watch-deep") },
					}),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		moved.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after migrate-out: %v", err)
		}
		tree := hc.win.pipeline.tree
		// Both BN_direct and BN_deep must be failed with faultModal == nil (zero ghost capture).
		for _, fbID := range []string{"bn-direct-plain-fb", "bn-deep-plain-fb"} {
			info, err := hc.Inspect(fbID)
			if err != nil {
				t.Fatalf("expected plain fallback %s: %v", fbID, err)
			}
			bn := tree.arena.resolve(NodeID(info.NodeID)).parentPtr
			if bn == nil || bn.kind != kindErrorBoundary || !bn.boundaryCold().failed {
				t.Fatalf("expected failed ErrorBoundary parent for %s, got %v", fbID, bn)
			}
			if bn.boundaryCold().faultModal != nil {
				t.Fatalf("%s boundary must NOT ghost-capture migrated modal, got %+v", fbID, bn.boundaryCold().faultModal)
			}
		}
		// Both migrated modals must stay alive and healthy (not faultActive), and watchers must stay independent!
		for _, idName := range []string{"migrated-direct-m", "migrated-deep-m"} {
			info, err := hc.Inspect(idName)
			if err != nil {
				t.Fatalf("migrated modal %s must stay alive: %v", idName, err)
			}
			ov := enclosingOverlay(tree.arena.resolve(NodeID(info.NodeID)))
			if ov.overlayCold().faultActive || !ov.overlayCold().isIndependentModal() {
				t.Fatalf("migrated modal %s must remain healthy independent modal, got fault=%v indep=%v",
					idName, ov.overlayCold().faultActive, ov.overlayCold().isIndependentModal())
			}
		}
		for _, idName := range []string{"watch-direct", "watch-deep"} {
			info, err := hc.Inspect(idName)
			if err != nil {
				t.Fatalf("inspect %s: %v", idName, err)
			}
			ov := enclosingOverlay(tree.arena.resolve(NodeID(info.NodeID)))
			if !ov.overlayCold().isIndependentModal() || ov.overlayCold().ownerModalID.Valid() {
				t.Fatalf("watcher %s must NOT be hijacked by BN_source tombstones, got indep=%v owner=%d",
					idName, ov.overlayCold().isIndependentModal(), ov.overlayCold().ownerModalID)
			}
		}
	})

	t.Run("migrate_into_new_container_captured_via_claimed_order", func(t *testing.T) {
		t.Parallel()
		gkIn := NewGlobalKey()
		moveIn := NewState(false)
		makeMovedModal := func() Element {
			return GlobalKeyed(gkIn, Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return Div().Style(plain).ID("moved-in-modal")
				},
			}))
		}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				in := moveIn.Get(cx)
				var outerHolder Element
				if !in {
					outerHolder = makeMovedModal()
				}
				return Column(
					outerHolder,
					ErrorBoundary(
						func(*Cx) Element {
							if in {
								// Claims gkIn into a brand-new nested Div container (not yet attached to bn.children
								// and absent from oldChildren), then panics in a later sibling!
								return Column(
									Div().Style(plain).Child(makeMovedModal()),
									Func(func(*Cx) Element { panic("after-migrate-in-boom") }),
								)
							}
							return Div().Style(plain)
						},
						func(error, func()) Element { return Div().Style(plain).ID("bn-target-fb") },
					),
				)
			}),
		})
		assertNoVerifyErr(t, hc)
		moveIn.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after migrate-in: %v", err)
		}
		tree := hc.win.pipeline.tree
		bnTarget := findFirstKind(tree.rootNode(), kindErrorBoundary)
		if bnTarget == nil || bnTarget.boundaryCold().faultModal == nil || !bnTarget.boundaryCold().faultModal.scrim || !hc.ModalActive() {
			t.Fatalf("BN_target must capture modal migrated into new container via claimedOrder[claimMark:]: fm=%+v active=%v",
				bnTarget.boundaryCold().faultModal, hc.ModalActive())
		}
	})
}

// TestModalR3RollbackOverlayBuildDeepGlobalKeyTombstones verifies 2c-R3-4:
// rollbackOverlayBuild recursively records GlobalKey tombstones across untouched oldChildren
// and unvisited children of reused containers so reusing the same GlobalKey in the same frame
// raises errDuplicateGlobalKey (with full Oracle parity).
func TestModalR3RollbackOverlayBuildDeepGlobalKeyTombstones(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	for _, reuseContainer := range []bool{false, true} {
		name := "untouched_old_children_deep_gk"
		if reuseContainer {
			name = "reused_container_unvisited_child_gk"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gkDeep := NewGlobalKey()
			crashOv := NewState(false)
			ovPt := Point{X: 16, Y: 16}
			var guardErr error

			hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
				Width:  400,
				Height: 300,
				Root: ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Position: &ovPt,
									Content: func(cx *Cx) Element {
										if crashOv.Get(cx) {
											if reuseContainer {
												// Reuses the Column container, visits slot 0 which panics BEFORE
												// slot 1 (holding gkDeep) is visited -> gkDeep stays an unvisited
												// child of the claimed container and MUST still get a tombstone!
												return Column(
													Func(func(*Cx) Element { panic("panic-before-slot1-gk") }),
													Div().Style(plain),
												)
											}
											// Panics before replaceSingleChild -> oldChildren holds deep gkDeep untouched!
											panic("panic-before-replace-single-child")
										}
										return Column(
											Div().Style(plain),
											Div().Style(plain).Child(GlobalKeyed(gkDeep, Div().Style(plain))),
										)
									},
								})
							},
							func(error, func()) Element {
								// Attempt to reuse gkDeep in the same frame -> must collide with rollback tombstone!
								return GlobalKeyed(gkDeep, Div().Style(plain))
							},
						)
					},
					func(err error, _ func()) Element {
						if guardErr == nil {
							guardErr = err
						}
						return Div().Style(plain).ID("dup-gk-guard-fb")
					},
				),
			})
			assertNoVerifyErr(t, hc)
			crashOv.Set(true)
			hc.Frame()
			assertNoVerifyErr(t, hc)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental after rollbackOverlayBuild duplicate GlobalKey: %v", err)
			}
			if guardErr == nil || !strings.Contains(guardErr.Error(), "duplicate GlobalKey") {
				t.Fatalf("expected errDuplicateGlobalKey from rollbackOverlayBuild tombstone, got %v", guardErr)
			}
			if _, err := hc.Inspect("dup-gk-guard-fb"); err != nil {
				t.Fatalf("expected outer guard fallback rendered: %v", err)
			}
		})
	}
}
