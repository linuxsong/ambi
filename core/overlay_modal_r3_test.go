package core

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

// TestModalR3GlobalKeyMigrationParentOwnership verifies 2c-R3-2:
// Cross-sibling GlobalKey migration OUT of BN_source (both direct child and deep descendant)
// before BN_source panics in Phase 1 must keep migrated modals healthy and never hijack their tombstones.
func TestModalR3GlobalKeyMigrationParentOwnership(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("migrate_out_direct_and_deep_no_tombstone_hijack", func(t *testing.T) {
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
					// so callInBoundary runs collectDirectOwnedPurgedFaultMeta(oldChildren, BN_direct)
					// where oldChildren[0].parentPtr != BN_direct!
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
		// Both BN_direct and BN_deep must be failed with plain fallback rendered in place.
		for _, fbID := range []string{"bn-direct-plain-fb", "bn-deep-plain-fb"} {
			info, err := hc.Inspect(fbID)
			if err != nil {
				t.Fatalf("expected plain fallback %s: %v", fbID, err)
			}
			bn := tree.arena.resolve(NodeID(info.NodeID)).parentPtr
			if bn == nil || bn.kind != kindErrorBoundary || !bn.boundaryCold().failed {
				t.Fatalf("expected failed ErrorBoundary parent for %s, got %v", fbID, bn)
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
