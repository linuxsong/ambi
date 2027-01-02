package core

import (
	"errors"
	"testing"
)

func TestLayoutBuilderHandsOffHandlesWithinFrame(t *testing.T) {
	t.Run("overlay_needBuild_true_handoff_ref_sc_gk", func(t *testing.T) {
		anchorRef := NewRef()
		sharedRef := NewRef()
		sharedSC := NewScrollController()
		sharedGK := NewGlobalKey()
		handoff := NewState(false)

		root := Column(
			Div().Ref(anchorRef).ID("ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(cx *Cx) Element {
					moved := handoff.Get(cx)
					var sib Element
					if moved {
						sib = Row(
							Div().Ref(sharedRef).GlobalKey(sharedGK).ID("ov-sib-holder").Style(NewStyle().Width(20).Height(20).Build()),
							ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: sharedSC,
								Child:      Div().Style(NewStyle().Width(20).Height(80).Build()),
							}).ID("ov-sib-scroll").Style(NewStyle().Width(20).Height(20).Build()),
						).Style(NewStyle().Width(50).Height(20).Build())
					}
					return Row(
						LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if handoff.Get(cx) {
								return Div().ID("ov-inner-empty").Style(NewStyle().Width(20).Height(20).Build())
							}
							return Row(
								Div().Ref(sharedRef).GlobalKey(sharedGK).ID("ov-inner-holder").Style(NewStyle().Width(20).Height(20).Build()),
								ScrollView(ScrollViewSpec{
									Axis:       ScrollAxisVertical,
									Controller: sharedSC,
									Child:      Div().Style(NewStyle().Width(20).Height(80).Build()),
								}).ID("ov-inner-scroll").Style(NewStyle().Width(20).Height(20).Build()),
							).Style(NewStyle().Width(50).Height(20).Build())
						}).Key("ov-inner-lb").Style(NewStyle().Width(60).Height(24).Build()),
						sib,
					).Style(NewStyle().Width(140).Height(30).Build())
				},
			}),
		).Style(NewStyle().Width(240).Height(160).Build())

		hc := newLBHeadless(t, root, 240, 160, true)
		runLBFrames(t, hc, func(any) { handoff.Set(true) })
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("overlay single-frame handoff failed: %v", errs)
		}
		tree := hc.win.pipeline.tree
		sibHolder := findNodeByID(tree.rootNode(), "ov-sib-holder")
		sibScroll := findNodeByID(tree.rootNode(), "ov-sib-scroll")
		if sibHolder == nil || sharedRef.NodeID() != sibHolder.id ||
			sibScroll == nil || tree.scrollControllers[sharedSC] != sibScroll.id ||
			tree.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(sibHolder), key: sharedGK}] != sibHolder.id {
			t.Fatalf("overlay handoff live bindings wrong: holder=%v ref=%v sc=%v", sibHolder, sharedRef.NodeID(), tree.scrollControllers[sharedSC])
		}
	})

	t.Run("overlay_clean_needBuild_false_handoff_to_main", func(t *testing.T) {
		anchorRef := NewRef()
		sharedRef := NewRef()
		sharedSC := NewScrollController()
		sharedGK := NewGlobalKey()
		handoff := NewState(false)

		root := Column(
			Div().Ref(anchorRef).ID("clean-ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
			Func(func(cx *Cx) Element {
				if !handoff.Get(cx) {
					return Div().ID("main-idle").Style(NewStyle().Width(20).Height(20).Build())
				}
				return Row(
					Div().Ref(sharedRef).GlobalKey(sharedGK).ID("main-holder").Style(NewStyle().Width(20).Height(20).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: sharedSC,
						Child:      Div().Style(NewStyle().Width(20).Height(80).Build()),
					}).ID("main-scroll").Style(NewStyle().Width(20).Height(20).Build()),
				).Style(NewStyle().Width(60).Height(24).Build())
			}),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				// Content does NOT read handoff -> clean overlay (needBuild == false) on Frame 2!
				Content: func(*Cx) Element {
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						if handoff.Get(cx) {
							return Div().ID("clean-ov-lb-empty").Style(NewStyle().Width(20).Height(20).Build())
						}
						return Row(
							Div().Ref(sharedRef).GlobalKey(sharedGK).ID("clean-ov-lb-holder").Style(NewStyle().Width(20).Height(20).Build()),
							ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: sharedSC,
								Child:      Div().Style(NewStyle().Width(20).Height(80).Build()),
							}).ID("clean-ov-lb-scroll").Style(NewStyle().Width(20).Height(20).Build()),
						).Style(NewStyle().Width(50).Height(20).Build())
					}).Key("clean-ov-inner-lb").Style(NewStyle().Width(60).Height(24).Build())
				},
			}),
		).Style(NewStyle().Width(240).Height(160).Build())

		hc := newLBHeadless(t, root, 240, 160, true)
		runLBFrames(t, hc, func(any) { handoff.Set(true) })
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("clean overlay single-frame handoff to main failed: %v", errs)
		}
		tree := hc.win.pipeline.tree
		mainHolder := findNodeByID(tree.rootNode(), "main-holder")
		mainScroll := findNodeByID(tree.rootNode(), "main-scroll")
		if mainHolder == nil || sharedRef.NodeID() != mainHolder.id || mainScroll == nil || tree.scrollControllers[sharedSC] != mainScroll.id {
			t.Fatalf("clean overlay -> main handoff bindings wrong: ref=%v sc=%v", sharedRef.NodeID(), tree.scrollControllers[sharedSC])
		}
	})

	t.Run("nested_outer_lb_handoff_rebuilt_and_clean_outer", func(t *testing.T) {
		for _, cleanOuter := range []bool{false, true} {
			name := "rebuilt_outer_lb"
			if cleanOuter {
				name = "clean_outer_lb"
			}
			t.Run(name, func(t *testing.T) {
				sharedRef := NewRef()
				sharedSC := NewScrollController()
				sharedGK := NewGlobalKey()
				handoff := NewState(false)

				makeHolder := func(prefix string) Element {
					return Row(
						Div().Ref(sharedRef).GlobalKey(sharedGK).ID(prefix+"-holder").Style(NewStyle().Width(20).Height(20).Build()),
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: sharedSC,
							Child:      Div().Style(NewStyle().Width(20).Height(80).Build()),
						}).ID(prefix+"-scroll").Style(NewStyle().Width(20).Height(20).Build()),
					).Style(NewStyle().Width(50).Height(20).Build())
				}

				innerLB := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if handoff.Get(cx) {
						return Div().ID("nested-inner-empty").Style(NewStyle().Width(20).Height(20).Build())
					}
					return makeHolder("nested-inner")
				}).Key("nested-inner-lb").Style(NewStyle().Width(60).Height(24).Build())

				var root Element
				if cleanOuter {
					root = Row(
						LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
							return innerLB
						}).Key("clean-outer-lb").Style(NewStyle().Width(70).Height(30).Build()),
						Func(func(cx *Cx) Element {
							if handoff.Get(cx) {
								return makeHolder("outer-sib")
							}
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						}),
					).Style(NewStyle().Width(200).Height(60).Build())
				} else {
					root = LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						moved := handoff.Get(cx)
						var sib Element
						if moved {
							sib = makeHolder("outer-sib")
						}
						return Row(innerLB, sib).Style(NewStyle().Width(140).Height(30).Build())
					}).Key("rebuilt-outer-lb").Style(NewStyle().Width(150).Height(40).Build())
				}

				hc := newLBHeadless(t, root, 200, 60, true)
				runLBFrames(t, hc, func(any) { handoff.Set(true) })
				if errs := hc.Errors(); len(errs) != 0 {
					t.Fatalf("nested LB handoff (%s) failed: %v", name, errs)
				}
				tree := hc.win.pipeline.tree
				sibHolder := findNodeByID(tree.rootNode(), "outer-sib-holder")
				sibScroll := findNodeByID(tree.rootNode(), "outer-sib-scroll")
				if sibHolder == nil || sharedRef.NodeID() != sibHolder.id ||
					sibScroll == nil || tree.scrollControllers[sharedSC] != sibScroll.id ||
					tree.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(sibHolder), key: sharedGK}] != sibHolder.id {
					t.Fatalf("nested LB handoff (%s) bindings wrong: ref=%v sc=%v", name, sharedRef.NodeID(), tree.scrollControllers[sharedSC])
				}
			})
		}
	})

	t.Run("negative_hidden_and_frozen_inner_lb_in_overlay_and_outer_lb", func(t *testing.T) {
		for _, inOverlay := range []bool{true, false} {
			for _, freezeByCycle := range []bool{false, true} {
				for _, kind := range []string{"ref", "sc", "gk"} {
					label := "outerLB"
					if inOverlay {
						label = "overlay"
					}
					if freezeByCycle {
						label += "_frozen"
					} else {
						label += "_hidden"
					}
					label += "_" + kind
					t.Run(label, func(t *testing.T) {
						anchorRef := NewRef()
						dupRef := NewRef()
						dupSC := NewScrollController()
						dupGK := NewGlobalKey()
						takeDup := NewState(false)
						var caughtErr error
						var wantErr error
						makeDupHolder := func(id string) Element {
							switch kind {
							case "ref":
								wantErr = errDuplicateRef
								return Div().Ref(dupRef).ID(id).Style(NewStyle().Width(20).Height(20).Build())
							case "sc":
								wantErr = errDuplicateScrollController
								return ScrollView(ScrollViewSpec{
									Axis:       ScrollAxisVertical,
									Controller: dupSC,
									Child:      Div().Style(NewStyle().Width(20).Height(60).Build()),
								}).ID(id).Style(NewStyle().Width(20).Height(20).Build())
							default:
								wantErr = errDuplicateGlobalKey
								return Div().GlobalKey(dupGK).ID(id).Style(NewStyle().Width(20).Height(20).Build())
							}
						}

						makeScopeBody := func(cx *Cx) Element {
							dup := takeDup.Get(cx)
							var sib Element
							if dup {
								sib = makeDupHolder("dup-sib")
							}
							if freezeByCycle {
								// Cycle driver forces innerLB into lbDiagCycle freeze on Frame 1; on Frame 2 innerLB does NOT read takeDup
								// but gets reconciled (needsBuild=true? No: give innerLB a separate Component or style-hidden).
								// To test a pending-rebuild frozen LB: we mark dirtyPostLayout on Frame 2 while keeping constraints & state frozen!
								return Row(
									lbFeedbackGrid(LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
										return makeDupHolder("dup-inner")
									}).Key("neg-inner-lb").ID("neg-inner-lb").Style(NewStyle().Flex1().Height(20).Build())),
									sib,
								).Style(NewStyle().Width(200).Height(130).Build())
							}
							st := NewStyle().Width(40).Height(20)
							if dup {
								st = st.Hidden(true)
							}
							return Row(
								LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
									if takeDup.Get(cx) {
										return Div().ID("never-reached-when-hidden").Style(NewStyle().Width(10).Height(10).Build())
									}
									return makeDupHolder("dup-inner")
								}).Key("neg-inner-lb").ID("neg-inner-lb").Style(st.Build()),
								sib,
							).Style(NewStyle().Width(160).Height(30).Build())
						}

						var root Element
						if inOverlay {
							root = ErrorBoundary(func(*Cx) Element {
								return Column(
									Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
									Overlay(OverlaySpec{
										AnchorRef: anchorRef,
										Placement: OverlayBelow,
										Content:   makeScopeBody,
									}),
								).Style(NewStyle().Width(240).Height(160).Build())
							}, func(err error, _ func()) Element {
								caughtErr = err
								return Div().ID("neg-fb").Style(NewStyle().Width(20).Height(20).Build())
							})
						} else {
							root = ErrorBoundary(func(*Cx) Element {
								return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
									return makeScopeBody(cx)
								}).Style(NewStyle().Width(200).Height(40).Build())
							}, func(err error, _ func()) Element {
								caughtErr = err
								return Div().ID("neg-fb").Style(NewStyle().Width(20).Height(20).Build())
							})
						}

						hc := newLBHeadless(t, root, 240, 160, true)
						if freezeByCycle {
							innerNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "neg-inner-lb")
							if innerNode == nil || innerNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
								t.Fatalf("expected neg-inner-lb frozen with lbDiagCycle, got %v", innerNode)
							}
							// Trigger sibling duplicate while neg-inner-lb is frozen AND has dirtyPostLayout (skipped during Phase 1, stays frozen in Phase 3b).
							runLBFrames(t, hc, func(any) {
								hc.win.pipeline.tree.markDirty(innerNode, dirtyPostLayout)
								takeDup.Set(true)
							})
						} else {
							runLBFrames(t, hc, func(any) { takeDup.Set(true) })
						}
						if !errors.Is(caughtErr, wantErr) {
							t.Fatalf("%s: caughtErr = %v, want %v", label, caughtErr, wantErr)
						}
					})
				}
			}
		}
	})

	t.Run("negative_hidden_inner_lb_in_fallback_scope", func(t *testing.T) {
		dupRef := NewRef()
		triggerDup := NewState(false)
		var outerErr error

		root := ErrorBoundary(func(*Cx) Element {
			return ErrorBoundary(func(*Cx) Element {
				panic("enter-fallback")
			}, func(_ error, _ func()) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					dup := triggerDup.Get(cx)
					innerStyle := NewStyle().Width(30).Height(20)
					var sib Element
					if dup {
						innerStyle = innerStyle.Hidden(true)
						sib = Div().Ref(dupRef).ID("fb-dup-sib").Style(NewStyle().Width(20).Height(20).Build())
					}
					return Row(
						LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if triggerDup.Get(cx) {
								return Div().Style(NewStyle().Width(10).Height(10).Build())
							}
							return Div().Ref(dupRef).ID("fb-inner-holder").Style(NewStyle().Width(20).Height(20).Build())
						}).Key("fb-hidden-inner").Style(innerStyle.Build()),
						sib,
					).Style(NewStyle().Width(120).Height(30).Build())
				}).Style(NewStyle().Width(120).Height(30).Build())
			})
		}, func(err error, _ func()) Element {
			outerErr = err
			return Div().ID("fb-outer-caught").Style(NewStyle().Width(30).Height(20).Build())
		})

		hc := newLBHeadless(t, root, 160, 80, true)
		runLBFrames(t, hc, func(any) { triggerDup.Set(true) })
		if !errors.Is(outerErr, errDuplicateRef) {
			t.Fatalf("fallback hidden innerLB conflict err = %v, want errDuplicateRef", outerErr)
		}
	})

	t.Run("negative_hidden_inner_lb_conflict_in_paint_fallback_escalate_and_retry", func(t *testing.T) {
		for _, innerCatch := range []bool{false, true} {
			name := "escalate"
			if innerCatch {
				name = "inner_retry"
			}
			t.Run(name, func(t *testing.T) {
				dupRef := NewRef()
				var outerErr, innerErr error

				root := ErrorBoundary(func(*Cx) Element {
					return ErrorBoundary(func(*Cx) Element {
						return Canvas(func(*Painter) {
							panic("enter-paint-fallback-conflict")
						}).Style(NewStyle().Width(140).Height(40).Build())
					}, func(_ error, _ func()) Element {
						outerLB := LayoutBuilder(func(_ *Cx, c BoxConstraints) Element {
							if c.MaxWidth > 110 {
								return Row(
									LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
										return Div().Ref(dupRef).ID("fb-conf-holder").Style(NewStyle().Width(20).Height(20).Build())
									}).Key("fb-conf-inner").Style(NewStyle().Width(30).Height(20).Build()),
								).Style(NewStyle().Width(60).Height(30).Build())
							}
							var dupSib Element = Div().Ref(dupRef).ID("fb-conf-dup").Style(NewStyle().Width(20).Height(20).Build())
							if innerCatch {
								dupSib = ErrorBoundary(func(*Cx) Element {
									return Div().Ref(dupRef).ID("fb-conf-dup").Style(NewStyle().Width(20).Height(20).Build())
								}, func(err error, _ func()) Element {
									innerErr = err
									return Div().ID("fb-conf-inner-ok").Style(NewStyle().Width(20).Height(20).Build())
								})
							}
							return Row(
								LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
									return Div().Style(NewStyle().Width(10).Height(10).Build())
								}).Key("fb-conf-inner").Style(NewStyle().Width(30).Height(20).Hidden(true).Build()),
								dupSib,
							).Style(NewStyle().Width(60).Height(30).Build())
						}).Style(NewStyle().Flex1().MinWidth(0).Height(30).Build())

						driverLB := LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build())
							}).Style(NewStyle().Height(20).Build())
						}).Style(NewStyle().Shrink(0).Height(30).Build())

						return Row(outerLB, driverLB).Style(NewStyle().Width(140).Height(40).Build())
					})
				}, func(err error, _ func()) Element {
					outerErr = err
					return Div().ID("fb-conf-outer-ok").Style(NewStyle().Width(40).Height(20).Build())
				})

				hc := newLBHeadless(t, root, 160, 80, true)
				if innerCatch {
					if !errors.Is(innerErr, errDuplicateRef) || outerErr != nil {
						t.Fatalf("expected inner fallback boundary retry on errDuplicateRef: inner=%v outer=%v", innerErr, outerErr)
					}
					if _, err := hc.Inspect("fb-conf-inner-ok"); err != nil {
						t.Fatalf("missing fb-conf-inner-ok: %v", err)
					}
				} else {
					if !errors.Is(outerErr, errDuplicateRef) {
						t.Fatalf("expected outer escalation on errDuplicateRef: outer=%v", outerErr)
					}
					if _, err := hc.Inspect("fb-conf-outer-ok"); err != nil {
						t.Fatalf("missing fb-conf-outer-ok: %v", err)
					}
				}
			})
		}
	})
	t.Run("paint_fallback_with_hidden_main_lb_cold_wave", func(t *testing.T) {
		// Main tree has a hidden LayoutBuilder (layoutBuilderCount == 1) that never queues a wave,
		// The wave stays empty when a sibling ErrorBoundary fails in Paint and
		// enters computeFallbackLayoutWithBuilders.
		root := Column(
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().Style(NewStyle().Width(10).Height(10).Build())
			}).Style(NewStyle().Width(20).Height(20).Hidden(true).Build()),
			ErrorBoundary(func(*Cx) Element {
				return Canvas(func(*Painter) {
					panic("paint-boom-cold-waveset")
				}).Style(NewStyle().Width(60).Height(30).Build())
			}, func(_ error, _ func()) Element {
				return Div().ID("fb-cold-waveset-ok").Style(NewStyle().Width(60).Height(30).Build())
			}),
		).Style(NewStyle().Width(100).Height(80).Build())

		hc := newLBHeadless(t, root, 100, 80, true)
		if _, err := hc.Inspect("fb-cold-waveset-ok"); err != nil {
			t.Fatalf("missing fb-cold-waveset-ok: %v", err)
		}
	})
}

func TestLayoutBuilderHandoffsMatchOracle(t *testing.T) {
	// (a) Computed-driven retained LB handing off a GlobalKey + Ref to a sibling under VerifyIncremental=true.
	t.Run("a_computed_driven_retained_lb_gk_handoff_oracle", func(t *testing.T) {
		raw := NewState(0)
		moved := NewComputed(func(rc ReadContext) bool { return raw.Get(rc) > 0 })
		sharedGK := NewGlobalKey()
		sharedRef := NewRef()

		retainedLB := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if moved.Get(cx) {
				return Div().ID("comp-lb-empty").Style(NewStyle().Width(20).Height(20).Build())
			}
			return Div().GlobalKey(sharedGK).Ref(sharedRef).ID("comp-lb-holder").Style(NewStyle().Width(20).Height(20).Build())
		}).Key("comp-retained-lb").Style(NewStyle().Width(60).Height(24).Build())

		root := Func(func(cx *Cx) Element {
			var sib Element
			if raw.Get(cx) > 0 {
				sib = Div().GlobalKey(sharedGK).Ref(sharedRef).ID("comp-sib-holder").Style(NewStyle().Width(20).Height(20).Build())
			}
			return Row(retainedLB, sib).Style(NewStyle().Width(160).Height(40).Build())
		})

		hc := newLBHeadless(t, root, 160, 40, true)
		runLBFrames(t, hc, func(any) { raw.Set(1) })
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("Computed-driven retained LB handoff failed under Oracle: %v", errs)
		}
		sib := findNodeByID(hc.win.pipeline.tree.rootNode(), "comp-sib-holder")
		if sib == nil || sharedRef.NodeID() != sib.id {
			t.Fatalf("expected comp-sib-holder active with sharedRef: sib=%v ref=%v", sib, sharedRef.NodeID())
		}
	})

	// (b) Host-scoped oracleLBKey isolation for same-GlobalKey Main and Overlay blocked LBs
	// (including pre-frame ID drift, brand-new Frame-2 host, and unconsumedSummary coverage).
	t.Run("b_host_scoped_oracle_key_main_and_overlay_blocked_isolation", func(t *testing.T) {
		// Part 1: Live VerifyIncremental=true handoff of a GlobalKey from a Main blocked LB to a brand-new Overlay LB
		// and then back to a pre-existing Overlay host.
		anchorRef := NewRef()
		sharedLBKey := NewGlobalKey()
		showInOverlay := NewState(false)
		ovSubState := NewState(0)

		root := Column(
			Div().Ref(anchorRef).ID("rp2-1-anchor").Style(NewStyle().Width(50).Height(20).Build()),
			Func(func(cx *Cx) Element {
				if showInOverlay.Get(cx) {
					return Overlay(OverlaySpec{
						AnchorRef: anchorRef,
						Placement: OverlayBelow,
						Content: func(*Cx) Element {
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Func(func(cx *Cx) Element {
									_ = ovSubState.Get(cx)
									return Div().ID("rp2-1-ov-child").Style(NewStyle().Width(30).Height(20).Build())
								})
							}).GlobalKey(sharedLBKey).ID("rp2-1-ov-lb").Style(NewStyle().Width(60).Height(24).Build())
						},
					})
				}
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().ID("rp2-1-main-child").Style(NewStyle().Width(30).Height(20).Build())
				}).GlobalKey(sharedLBKey).ID("rp2-1-main-lb").Style(NewStyle().Width(60).Height(24).Build())
			}),
		).Style(NewStyle().Width(200).Height(120).Build())

		hc := newLBHeadless(t, root, 200, 120, true)
		// Frame 2: brand-new Overlay host mounts LB with same GlobalKey (exercises hostPath != "" branch).
		runLBFrames(t, hc, func(any) { showInOverlay.Set(true) })
		// Frame 3: pre-existing Overlay host LB has sub-reconcile dirty (exercises verifyRefToMain / preFrameMainToRef hit).
		runLBFrames(t, hc, func(any) { ovSubState.Set(1) })
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("live Main->Overlay same-GK LB transitions failed Oracle: %v", errs)
		}

		// Part 2: Direct isolation test with same-GlobalKey Main blocked LB and Overlay blocked LB where ONLY Overlay LB is sub-reconcile dirty.
		app := NewApp()
		mainTree := newTreeStore(app)
		_ = mainTree.arena.alloc() // offset mainTree NodeIDs so refTree IDs differ and verifyRefToMain is exercised
		rootDiv := mainTree.arena.alloc()
		rootDiv.kind = kindDiv
		mainTree.root = rootDiv.id

		mainLB := mainTree.arena.alloc()
		mainLB.kind = kindLayoutBuilder
		mainLB.parentPtr = rootDiv
		mainLB.ensureCold().globalKey = sharedLBKey
		mainLB.cold.layoutBuilder = &layoutBuilderCold{lastFrameBlocked: lbDiagCycle}

		ovHost := mainTree.arena.alloc()
		ovHost.kind = kindOverlay
		ovHost.parentPtr = rootDiv
		ovHost.ensureCold().overlay = &overlayCold{state: overlayActive}

		ovLB := mainTree.arena.alloc()
		ovLB.kind = kindLayoutBuilder
		ovLB.parentPtr = ovHost
		ovLB.ensureCold().globalKey = sharedLBKey
		ovLB.cold.layoutBuilder = &layoutBuilderCold{lastFrameBlocked: lbDiagCycle, subReconcileDirty: true}

		ovHost.children = []*RenderNode{ovLB}
		rootDiv.children = []*RenderNode{mainLB, ovHost}
		mainTree.overlays = []NodeID{ovHost.id}
		mainTree.overlayHostCount = 1
		mainTree.layoutBuilderCount = 2

		// Force distinct NodeIDs in refTree by pre-allocating a dummy slot before clonePreFrameTree? clonePreFrameTree allocates fresh IDs;
		// allocate an extra dead node first on mainTree so IDs differ cleanly, or verify through verifyRefToMain directly.
		refTree := clonePreFrameTree(mainTree)
		tape := newVerifyBuildTape()
		mainOracle := &frameOracleRun{tape: tape, preFrameMainToRef: refTree.verifyMainToRef}
		mainPipe := &framePipeline{tree: mainTree, oracle: mainOracle}

		mainKey := mainTree.makeNodeOracleLBKey(mainOracle, mainLB, "")
		ovKey := mainTree.makeNodeOracleLBKey(mainOracle, ovLB, "")
		if mainKey == ovKey || mainKey.hostID != 0 || ovKey.hostID != ovHost.id {
			t.Fatalf("expected distinct host-scoped keys: main=%+v ov=%+v", mainKey, ovKey)
		}

		// Record Main LB (not subReconcileDirty) and Overlay LB (subReconcileDirty=true) with checkBlockedUnfreeze=true.
		if mainPipe.lbHasSubReconcileDirty(mainLB, mainLB.layoutBuilderCold(), true) {
			t.Fatal("Main blocked LB should not be subReconcileDirty")
		}
		if !mainPipe.lbHasSubReconcileDirty(ovLB, ovLB.layoutBuilderCold(), true) {
			t.Fatal("Overlay blocked LB should be subReconcileDirty")
		}

		// Replay on refTree: ONLY Overlay LB must observe unfrozen sub-reconcile dirty; Main LB must stay frozen!
		replayTape := tape.cloneForReplay()
		refOracle := &frameOracleRun{tape: replayTape, preFrameMainToRef: refTree.verifyMainToRef}
		refPipe := &framePipeline{tree: refTree, oracle: refOracle, verifyOnly: true}
		refMainLB := refTree.arena.resolve(refTree.verifyMainToRef[mainLB.id])
		refOvLB := refTree.arena.resolve(refTree.verifyMainToRef[ovLB.id])
		if refTree.makeNodeOracleLBKey(refOracle, refMainLB, "") != mainKey ||
			refTree.makeNodeOracleLBKey(refOracle, refOvLB, "") != ovKey {
			t.Fatalf("refTree host-scoped keys drifted from mainTree")
		}
		if refPipe.lbHasSubReconcileDirty(refMainLB, refMainLB.layoutBuilderCold(), true) {
			t.Fatal("Overlay LB's unfrozenBlockedLB bit leaked into Main blocked LB with same GlobalKey!")
		}
		if !refPipe.lbHasSubReconcileDirty(refOvLB, refOvLB.layoutBuilderCold(), true) {
			t.Fatal("Overlay blocked LB failed to consume its host-scoped subReconcile/unfrozen bit")
		}
		if summary := replayTape.unconsumedSummary(); summary != "" {
			t.Fatalf("unexpected unconsumed tape summary: %s", summary)
		}

	})
}

func TestFallbackLayoutBuilderSeesHandlesOfItsOverlay(t *testing.T) {
	anchorRef := NewRef()
	ovSibRef := NewRef()
	ovSibGK := NewGlobalKey()

	var outerErr error
	root := ErrorBoundary(func(*Cx) Element {
		return Column(
			Div().Ref(anchorRef).ID("enclosing-anchor").Style(NewStyle().Width(50).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Row(
						Div().Ref(ovSibRef).GlobalKey(ovSibGK).ID("enclosing-ov-sib").Style(NewStyle().Width(30).Height(20).Build()),
						ErrorBoundary(func(*Cx) Element {
							panic("enter-ov-fallback")
						}, func(_ error, _ func()) Element {
							// Fallback runs computeFallbackLayoutWithBuilders (scope.ovScratch==nil, seedMainOnly).
							// LB inside fallback must see enclosing Overlay sibling ownership (ovSibRef).
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().Ref(ovSibRef).ID("enclosing-fb-dup").Style(NewStyle().Width(20).Height(20).Build())
							}).Style(NewStyle().Width(40).Height(20).Build())
						}),
					).Style(NewStyle().Width(120).Height(30).Build())
				},
			}),
		).Style(NewStyle().Width(240).Height(160).Build())
	}, func(err error, _ func()) Element {
		outerErr = err
		return Div().ID("enclosing-outer-fb").Style(NewStyle().Width(30).Height(20).Build())
	})

	hc := newLBHeadless(t, root, 240, 160, true)
	_ = hc
	if !errors.Is(outerErr, errDuplicateRef) {
		t.Fatalf("expected fallback LB inside Overlay to detect enclosing Overlay sibling Ref conflict, got %v", outerErr)
	}

	// Recovery seeding must rank an enclosing Overlay sibling ahead of the fallback.
	app := NewApp()
	tree := newTreeStore(app)
	pipe := &framePipeline{tree: tree}
	rootDiv := tree.arena.alloc()
	rootDiv.kind = kindDiv
	tree.root = rootDiv.id
	ovHost := tree.arena.alloc()
	ovHost.kind = kindOverlay
	ovHost.parentPtr = rootDiv
	ovHost.ensureCold().overlay = &overlayCold{state: overlayActive}
	sibNode := tree.arena.alloc()
	sibNode.kind = kindDiv
	sibNode.parentPtr = ovHost
	sibNode.ensureCold().globalKey = ovSibGK
	sibNode.cold.ref = ovSibRef
	fbBN := tree.arena.alloc()
	fbBN.kind = kindErrorBoundary
	fbBN.parentPtr = ovHost
	fbBN.ensureCold().boundary = &errorBoundaryCold{failed: true}
	ovHost.children = []*RenderNode{sibNode, fbBN}
	rootDiv.children = []*RenderNode{ovHost}

	localSt := newPhase1State(tree)
	pipe.seedRecovery(localSt, fbBN)
	if localSt.seenGlobalKeys[ovSibGK] != sibNode.id || localSt.seenRefs[ovSibRef] != sibNode.id {
		t.Fatalf("seedRecovery missed enclosing Overlay sibling: gk=%v ref=%v want=%v",
			localSt.seenGlobalKeys[ovSibGK], localSt.seenRefs[ovSibRef], sibNode.id)
	}
}
