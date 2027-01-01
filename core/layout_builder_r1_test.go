package core

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
)

func TestLayoutBuilderR1P1RetainedColdEditableAndLinkOracle(t *testing.T) {
	edState := NewTextFieldState("line 1\nline 2 longer text\nline 3")
	edCtrl := NewScrollController()
	sibW := NewState(float32(30))
	onChangeCalls := 0
	onScrollCalls := 0
	linkClicks := 0

	root := Column(
		LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
			return Column(
				EditableText(EditableTextSpec{
					State:            edState,
					Placeholder:      "Type notes...",
					ReadOnly:         true,
					LineLimits:       MultiLine(2, 3),
					ScrollController: edCtrl,
					ScrollChain:      ScrollChainContain,
					OnChange:         func(*Cx, string) { onChangeCalls++ },
					OnScroll:         func(*Cx, ScrollInfo) { onScrollCalls++ },
				}).ID("r1-p1-4-ed").Style(NewStyle().Width(180).Height(50).Build()),
				Rich(
					Span("See "),
					Span("documentation").Href("https://example.com/docs").Link(func(*Cx) { linkClicks++ }),
				).ID("r1-p1-4-rich").Style(NewStyle().Width(180).Height(24).Build()),
			).Style(NewStyle().Width(200).Height(90).Build())
		}).ID("r1-p1-4-lb").Style(NewStyle().Width(200).Height(90).Build()),
		Func(func(cx *Cx) Element {
			return Div().ID("r1-p1-4-sib").Style(NewStyle().Width(sibW.Get(cx)).Height(20).Build())
		}),
	).Style(NewStyle().Width(240).Height(160).Build())

	hc := newLBHeadless(t, root, 240, 160, true)
	tree := hc.win.pipeline.tree
	edNode := findNodeByID(tree.rootNode(), "r1-p1-4-ed")
	if edNode == nil || edNode.cold == nil || edNode.cold.editable == nil {
		t.Fatal("missing r1-p1-4-ed editable cold")
	}
	edNode.cold.editable.preferredX = editablePreferredX{x: 42.5, valid: true}

	// Frame 2: dirty unrelated sibling so LB is retained untouched and cloneRetainedLBDescendantCold runs under Oracle.
	hc.Run(func(any) { sibW.Set(65) })
	hc.Frame()
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors on retained LB cold clone frame: %v", errs)
	}

	// Direct assertion on clonePreFrameTree verifying editable spec/preferredX and textLink label/href survive.
	edNode.cold.editable.preferredX = editablePreferredX{x: 42.5, valid: true}
	cloned := clonePreFrameTree(tree)
	refEdID, ok := cloned.verifyMainToRef[edNode.id]
	if !ok {
		t.Fatal("cloned tree missing editable node mapping")
	}
	refEd := cloned.arena.resolve(refEdID)
	if refEd == nil || refEd.cold == nil || refEd.cold.editable == nil {
		t.Fatal("cloned editable node missing editableCold")
	}
	gotSpec := refEd.cold.editable.spec
	if gotSpec.Placeholder != "Type notes..." || !gotSpec.ReadOnly || gotSpec.ScrollController != edCtrl ||
		gotSpec.ScrollChain != ScrollChainContain || gotSpec.OnChange == nil || gotSpec.OnScroll == nil ||
		!refEd.cold.editable.preferredX.valid || refEd.cold.editable.preferredX.x != 42.5 {
		t.Fatalf("cloned editable cold mismatch: spec=%+v preferredX=%v", gotSpec, refEd.cold.editable.preferredX)
	}
	richNode := findNodeByID(tree.rootNode(), "r1-p1-4-rich")
	if richNode == nil || len(richNode.children) == 0 {
		t.Fatal("missing r1-p1-4-rich textLink child")
	}
	linkNode := richNode.children[0]
	refLink := cloned.arena.resolve(cloned.verifyMainToRef[linkNode.id])
	if refLink == nil || refLink.cold == nil || refLink.cold.textLink == nil {
		t.Fatal("cloned textLink node missing textLinkCold")
	}
	if refLink.cold.textLink.label != "documentation" || refLink.cold.textLink.href != "https://example.com/docs" {
		t.Fatalf("cloned textLink cold mismatch: label=%q href=%q", refLink.cold.textLink.label, refLink.cold.textLink.href)
	}
	_ = onChangeCalls
	_ = onScrollCalls
	_ = linkClicks
}

func TestLayoutBuilderR1P1SingleFrameHandoffAndNegative(t *testing.T) {
	t.Run("overlay_needBuild_true_handoff_ref_sc_gk", func(t *testing.T) {
		anchorRef := NewRef()
		sharedRef := NewRef()
		sharedSC := NewScrollController()
		sharedGK := NewGlobalKey()
		handoff := NewState(false)

		root := Column(
			Div().Ref(anchorRef).ID("p1-5-ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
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
		hc.Run(func(any) { handoff.Set(true) })
		hc.Frame()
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
			Div().Ref(anchorRef).ID("p1-5-clean-ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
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
		hc.Run(func(any) { handoff.Set(true) })
		hc.Frame()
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
				hc.Run(func(any) { handoff.Set(true) })
				hc.Frame()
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
									LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
										return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
											return Div().Style(NewStyle().Width(60).Height(20).Build())
										}).Style(NewStyle().MinWidth(20).Height(20).Build())
									}).Key("neg-cycle-driver").Style(NewStyle().Shrink(0).Height(20).Build()),
									LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
										return makeDupHolder("dup-inner")
									}).Key("neg-inner-lb").ID("neg-inner-lb").Style(NewStyle().Flex1().Height(20).Build()),
									sib,
								).Style(NewStyle().Width(200).Height(30).Build())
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
							hc.Run(func(any) {
								hc.win.pipeline.tree.markDirty(innerNode, dirtyPostLayout)
								takeDup.Set(true)
							})
						} else {
							hc.Run(func(any) { takeDup.Set(true) })
						}
						hc.Frame()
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
		hc.Run(func(any) { triggerDup.Set(true) })
		hc.Frame()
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

func TestLayoutBuilderR1P1EarlyAbortPreservesBlockedState(t *testing.T) {
	makeCyclePair := func(id string) Element {
		return Row(
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().Style(NewStyle().Width(80).Height(24).Build())
				}).Style(NewStyle().MinWidth(30).Height(24).Build())
			}).Style(NewStyle().Shrink(0).Height(24).Build()),
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().Style(NewStyle().Width(20).Height(24).Build())
			}).ID(id).Style(NewStyle().Flex1().Height(24).Build()),
		).Style(NewStyle().Width(220).Height(30).Build())
	}

	t.Run("overlay_sibling_measure_panic_preserves_lbDiagCycle", func(t *testing.T) {
		anchorRef := NewRef()
		boomMeasure := false
		var sibErr error
		var lbNode *RenderNode
		var blockedInFallback lbDiagKind

		root := Column(
			Div().Ref(anchorRef).ID("p1-6-ov-anchor").Style(NewStyle().Width(60).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Column(
						makeCyclePair("p1-6-ov-cycle-lb"),
						ErrorBoundary(func(*Cx) Element {
							return Text("probe").ID("p1-6-ov-leaf").Style(NewStyle().Height(20).Build())
						}, func(err error, _ func()) Element {
							sibErr = err
							if lbNode != nil {
								blockedInFallback = lbNode.layoutBuilderCold().lastFrameBlocked
							}
							return Div().ID("p1-6-ov-sib-fb").Style(NewStyle().Width(40).Height(20).Build())
						}),
					).Style(NewStyle().Width(220).Height(70).Build())
				},
			}),
		).Style(NewStyle().Width(280).Height(180).Build())

		hc := newLBHeadless(t, root, 280, 180, false)
		tree := hc.win.pipeline.tree
		lbNode = findNodeByID(tree.rootNode(), "p1-6-ov-cycle-lb")
		if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("expected p1-6-ov-cycle-lb blocked with lbDiagCycle, got %+v", lbNode)
		}
		wantC := lbNode.layoutBuilderCold().blockedConstraints
		leafNode := findNodeByID(tree.rootNode(), "p1-6-ov-leaf")
		if leafNode == nil {
			t.Fatal("missing p1-6-ov-leaf")
		}
		tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if boomMeasure && id == leafNode.id {
				panic("ov-sibling-measure-boom")
			}
			return layout.Size[float32]{}, false
		}

		boomMeasure = true
		tree.layout.MarkDirty(leafNode.layoutID)
		tree.markDirty(leafNode, dirtyLayout)
		hc.Frame()
		if sibErr == nil {
			t.Fatal("expected sibling ErrorBoundary to catch ov-sibling-measure-boom")
		}
		if blockedInFallback != lbDiagCycle {
			t.Fatalf("Overlay LB lastFrameBlocked already clobbered during Pass 1 abort: got %v, want lbDiagCycle", blockedInFallback)
		}
		if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("Overlay LB lastFrameBlocked clobbered after Measure panic abort: got %v, want lbDiagCycle", lbNode.layoutBuilderCold().lastFrameBlocked)
		}
		if lbNode.layoutBuilderCold().blockedConstraints != wantC {
			t.Fatalf("Overlay LB blockedConstraints clobbered: got %+v, want %+v", lbNode.layoutBuilderCold().blockedConstraints, wantC)
		}
	})

	t.Run("main_sibling_measure_panic_caught_and_uncaught_preserves_lbDiagCycle", func(t *testing.T) {
		boomMeasure := NewState(false)
		var sibErr error

		root := Column(
			makeCyclePair("p1-6-main-cycle-lb"),
			ErrorBoundary(func(cx *Cx) Element {
				boom := boomMeasure.Get(cx)
				label := "ok"
				if boom {
					label = "boom"
				}
				return Text(label).ID("p1-6-main-leaf").Style(NewStyle().Height(20).Build())
			}, func(err error, _ func()) Element {
				sibErr = err
				return Div().ID("p1-6-main-sib-fb").Style(NewStyle().Width(40).Height(20).Build())
			}),
		).Style(NewStyle().Width(240).Height(90).Build())

		hc := newLBHeadless(t, root, 240, 90, false)
		tree := hc.win.pipeline.tree
		lbNode := findNodeByID(tree.rootNode(), "p1-6-main-cycle-lb")
		if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("expected p1-6-main-cycle-lb blocked with lbDiagCycle, got %+v", lbNode)
		}
		wantC := lbNode.layoutBuilderCold().blockedConstraints
		tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := tree.arena.resolve(id)
			if boomMeasure.Peek() && n != nil && n.cold != nil && n.cold.explicitID == "p1-6-main-leaf" {
				panic("main-sibling-measure-boom")
			}
			return layout.Size[float32]{}, false
		}

		hc.Run(func(any) { boomMeasure.Set(true) })
		hc.Frame()
		if sibErr == nil {
			t.Fatal("expected sibling ErrorBoundary to catch main-sibling-measure-boom")
		}
		if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle || lbNode.layoutBuilderCold().blockedConstraints != wantC {
			t.Fatalf("Main LB blocked state lost across caught Measure panic: blocked=%v c=%+v wantC=%+v",
				lbNode.layoutBuilderCold().lastFrameBlocked, lbNode.layoutBuilderCold().blockedConstraints, wantC)
		}

		// Also verify uncaught fatal Measure panic preserves blocked state via settled==false defer guard.
		fatalBoom := NewState(false)
		rootFatal := Column(
			makeCyclePair("p1-6-fatal-cycle-lb"),
			Func(func(cx *Cx) Element {
				boom := fatalBoom.Get(cx)
				label := "ok"
				if boom {
					label = "boom"
				}
				return Text(label).ID("p1-6-fatal-leaf").Style(NewStyle().Height(20).Build())
			}),
		).Style(NewStyle().Width(240).Height(90).Build())
		hcFatal := newLBHeadless(t, rootFatal, 240, 90, false)
		fatalTree := hcFatal.win.pipeline.tree
		fatalLB := findNodeByID(fatalTree.rootNode(), "p1-6-fatal-cycle-lb")
		wantFatalC := fatalLB.layoutBuilderCold().blockedConstraints
		fatalTree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			n := fatalTree.arena.resolve(id)
			if fatalBoom.Peek() && n != nil && n.cold != nil && n.cold.explicitID == "p1-6-fatal-leaf" {
				panic("main-fatal-measure-boom")
			}
			return layout.Size[float32]{}, false
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hcFatal.Run(func(any) { fatalBoom.Set(true) })
		}()
		if caught == nil {
			t.Fatal("expected fatal Measure panic")
		}
		if fatalLB.layoutBuilderCold().lastFrameBlocked != lbDiagCycle || fatalLB.layoutBuilderCold().blockedConstraints != wantFatalC {
			t.Fatalf("Main LB blocked state clobbered on fatal abort: blocked=%v c=%+v wantC=%+v",
				fatalLB.layoutBuilderCold().lastFrameBlocked, fatalLB.layoutBuilderCold().blockedConstraints, wantFatalC)
		}
	})
}

func TestLayoutBuilderR1P1StrictDirtyPostLayoutCollapsedHiddenOracle(t *testing.T) {
	runCase := func(t *testing.T, inOverlay bool) {
		t.Helper()
		anchorRef := NewRef()
		rowW := NewState(float32(220))
		hideLB := NewState(false)
		ovState := NewOverflowState()
		builds := 0

		makeOverflow := func(cx *Cx) Element {
			w := rowW.Get(cx)
			hidden := hideLB.Get(cx)
			lbStyle := NewStyle().Width(80).Height(24)
			if hidden {
				lbStyle = lbStyle.Hidden(true)
			}
			return OverflowRow(OverflowRowSpec{
				State: ovState,
				Items: []OverflowItemSpec{
					{Pinned: true, Child: Div().ID("p1-7-pin").Style(NewStyle().Width(100).Height(24).Build())},
					{
						Child: LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if !IsVerifyReadOnly(cx) {
								builds++
							}
							return Div().ID("p1-7-lb-child").Style(NewStyle().Width(60).Height(20).Build())
						}).ID("p1-7-lb").Style(lbStyle.Build()),
					},
				},
			}).Style(NewStyle().Width(w).Height(30).Build())
		}

		var root Element
		if inOverlay {
			root = Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(60).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content:   makeOverflow,
				}),
			).Style(NewStyle().Width(280).Height(160).Build())
		} else {
			root = Func(makeOverflow)
		}

		hc := newLBHeadless(t, root, 280, 160, true)
		if builds != 1 {
			t.Fatalf("Frame 1 builds = %d, want 1", builds)
		}
		lbNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "p1-7-lb")
		if lbNode == nil || lbNode.flags&flagCollapsed != 0 {
			t.Fatalf("expected p1-7-lb visible on Frame 1: %+v", lbNode)
		}
		origC := lbNode.layoutBuilderCold().lastConstraints

		// Frame 2: narrow OverflowRow so LB collapses.
		hc.Run(func(any) { rowW.Set(110) })
		hc.Frame()
		if lbNode.flags&flagCollapsed == 0 {
			t.Fatal("expected p1-7-lb collapsed on narrow OverflowRow")
		}
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked on collapsed LB: %#x", lbNode.dirty)
		}

		// Frame 3: while collapsed, toggle Hidden(true).
		hc.Run(func(any) { hideLB.Set(true) })
		hc.Frame()
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked after Hidden(true) while collapsed: %#x", lbNode.dirty)
		}

		// Frame 4: while STILL collapsed, toggle Hidden(false) -> records lb.needsBuild=true, clears dirtyPostLayout, strict Oracle clean!
		hc.Run(func(any) { hideLB.Set(false) })
		hc.Frame()
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked after Hidden(false) while collapsed: %#x", lbNode.dirty)
		}
		if !lbNode.layoutBuilderCold().needsBuild {
			t.Fatal("expected lb.needsBuild=true after Hidden(true)->Hidden(false) while collapsed")
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("strict Oracle mismatch while collapsed/hidden toggling: %v", errs)
		}

		// Frame 5: widen OverflowRow back to exact original width (220) -> identical constraints must still rebuild cleanly!
		hc.Run(func(any) { rowW.Set(220) })
		hc.Frame()
		if lbNode.flags&flagCollapsed != 0 {
			t.Fatal("expected p1-7-lb uncollapsed after widening")
		}
		if lbNode.layoutBuilderCold().lastConstraints != origC {
			t.Fatalf("expected identical original constraints %+v, got %+v", origC, lbNode.layoutBuilderCold().lastConstraints)
		}
		if builds != 2 {
			t.Fatalf("expected rebuild on uncollapse after Hidden(true)->Hidden(false): builds=%d, want 2", builds)
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors after widening back: %v", errs)
		}
	}

	t.Run("main_overflow_row", func(t *testing.T) { runCase(t, false) })
	t.Run("overlay_overflow_row", func(t *testing.T) { runCase(t, true) })
}

func TestLayoutBuilderR1P1OracleTapeAndHostScopedKey(t *testing.T) {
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
		hc.Run(func(any) { raw.Set(1) })
		hc.Frame()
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
		hc.Run(func(any) { showInOverlay.Set(true) })
		hc.Frame()
		// Frame 3: pre-existing Overlay host LB has sub-reconcile dirty (exercises verifyRefToMain / preFrameMainToRef hit).
		hc.Run(func(any) { ovSubState.Set(1) })
		hc.Frame()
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

func TestLayoutBuilderR1P1FrozenComputedLogicalWorkAndStyleDirtyStop(t *testing.T) {
	// (a) Verify lbHasPath1LogicalWork frozen gate when subDirtyPostLayout is set by a Computed
	// whose value stays unchanged (false) vs changes (true).
	raw := NewState(0)
	parity := NewComputed(func(rc ReadContext) bool { return raw.Get(rc) >= 10 })
	root := Row(
		LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
			return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().Style(NewStyle().Width(80).Height(24).Build())
			}).Style(NewStyle().MinWidth(30).Height(24).Build())
		}).Style(NewStyle().Shrink(0).Height(24).Build()),
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			_ = parity.Get(cx)
			return Div().Style(NewStyle().Width(20).Height(24).Build())
		}).ID("frozen-comp-lb").Style(NewStyle().Flex1().Height(24).Build()),
	).Style(NewStyle().Width(220).Height(30).Build())

	hc := newLBHeadless(t, root, 220, 40, false)
	tree := hc.win.pipeline.tree
	lbNode := findNodeByID(tree.rootNode(), "frozen-comp-lb")
	if lbNode == nil || lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
		t.Fatalf("expected frozen-comp-lb blocked with lbDiagCycle, got %+v", lbNode)
	}
	// Mutate raw 0 -> 1: parity stays false, marks subDirtyPostLayout, frozen LB must NOT report logical work.
	raw.Set(1)
	if hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("frozen LB with unchanged Computed should not report logical work")
	}
	// Mutate raw 1 -> 10: parity flips to true, frozen LB MUST report logical work to unfreeze.
	raw.Set(10)
	if !hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("frozen LB with changed Computed should report logical work")
	}
	hc.Frame()
	if lbNode.layoutBuilderCold().lastFrameBlocked != lbDiagNone {
		t.Fatalf("expected frozen-comp-lb to unfreeze after Computed change, got %v", lbNode.layoutBuilderCold().lastFrameBlocked)
	}

	// (b) Direct check that clearSubDirtyStyleUpward clears cleanChild's subDirtyStyle,
	// climbs to parent, and stops when a sibling child still has dirtyStyle.
	app := NewApp()
	ut := newTreeStore(app)
	parent := ut.arena.alloc()
	parent.kind = kindDiv
	parent.dirty = subDirtyStyle
	cleanChild := ut.arena.alloc()
	cleanChild.kind = kindDiv
	cleanChild.parentPtr = parent
	cleanChild.dirty = subDirtyStyle
	dirtySib := ut.arena.alloc()
	dirtySib.kind = kindDiv
	dirtySib.parentPtr = parent
	dirtySib.dirty = dirtyStyle
	parent.children = []*RenderNode{cleanChild, dirtySib}
	clearSubDirtyStyleUpward(cleanChild)
	if cleanChild.dirty&subDirtyStyle != 0 {
		t.Fatal("clearSubDirtyStyleUpward failed to clear cleanChild subDirtyStyle")
	}
	if parent.dirty&subDirtyStyle == 0 {
		t.Fatal("clearSubDirtyStyleUpward cleared parent subDirtyStyle despite style-dirty sibling")
	}
}

func TestLayoutBuilderR1P2EnclosingOverlayExternalOwnership(t *testing.T) {
	anchorRef := NewRef()
	ovSibRef := NewRef()
	ovSibGK := NewGlobalKey()

	var outerErr error
	root := ErrorBoundary(func(*Cx) Element {
		return Column(
			Div().Ref(anchorRef).ID("u-p2-2-anchor").Style(NewStyle().Width(50).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Row(
						Div().Ref(ovSibRef).GlobalKey(ovSibGK).ID("u-p2-2-ov-sib").Style(NewStyle().Width(30).Height(20).Build()),
						ErrorBoundary(func(*Cx) Element {
							panic("enter-ov-fallback")
						}, func(_ error, _ func()) Element {
							// Fallback runs computeFallbackLayoutWithBuilders (scope.ovScratch==nil, seedMainOnly).
							// LB inside fallback must see enclosing Overlay sibling ownership (ovSibRef).
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().Ref(ovSibRef).ID("u-p2-2-fb-dup").Style(NewStyle().Width(20).Height(20).Build())
							}).Style(NewStyle().Width(40).Height(20).Build())
						}),
					).Style(NewStyle().Width(120).Height(30).Build())
				},
			}),
		).Style(NewStyle().Width(240).Height(160).Build())
	}, func(err error, _ func()) Element {
		outerErr = err
		return Div().ID("u-p2-2-outer-fb").Style(NewStyle().Width(30).Height(20).Build())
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

// runVerifiedFrame checks the mutation frame before a later idle frame can
// replace its verification result.
func runVerifiedFrame(t *testing.T, hc *headlessCore, stage string, mutate func()) {
	t.Helper()
	hc.Run(func(any) { mutate() })
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: unexpected errors after mutation frame: %v", stage, errs)
	}
	hc.Frame()
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: unexpected errors after idle frame: %v", stage, errs)
	}
}

func TestLayoutBuilderR8NonRootVirtualScrollCheckToDirtyLogicalWork(t *testing.T) {
	base := NewState(0)
	parity := NewComputed(func(rc ReadContext) int { return base.Get(rc) % 2 })
	builds := 0
	lastParity := -1
	root := Column(
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(10).Height(10).Build())
			},
		}),
		VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 30,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				val := parity.Get(vc)
				if !IsVerifyReadOnly(vc) {
					builds++
					lastParity = val
				}
				return Div().ID("r8-vs-row").Style(NewStyle().Width(40).Height(20).Build())
			},
		}).ID("r8-vs").Style(NewStyle().Width(100).Height(40).Build()),
	).Style(NewStyle().Width(120).Height(60).Build())

	hc := newLBHeadless(t, root, 120, 60, true)
	tree := hc.win.pipeline.tree
	if tree.rootNode().kind == kindVirtualScroll || findFirstVirtualScrollNode(tree.rootNode()) == nil {
		t.Fatal("expected a non-root VirtualScroll")
	}
	if builds != 1 || hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatalf("unexpected initial state: builds=%d", builds)
	}

	base.Set(2)
	if tree.rootNode().dirty&subDirtyPostLayout == 0 {
		t.Fatal("expected Check notification to bubble subDirtyPostLayout to root")
	}
	if hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("same-parity Check->Clean must not report logical work")
	}
	base.Set(3)
	if !hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("changed parity below a non-root VirtualScroll must report logical work")
	}
	hc.Frame()
	if builds != 2 || lastParity != 1 {
		t.Fatalf("row was not rebuilt: builds=%d lastParity=%d", builds, lastParity)
	}
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func TestLayoutBuilderR8RetainedEnvironmentIsolation(t *testing.T) {
	outerKey := NewEnvironmentKey("outer-default")
	midKey := NewEnvironmentKey("mid-default")
	innerKey := NewEnvironmentKey("inner-default")
	innerVal := NewState("i1")
	hasInner := NewState(true)
	sibW := NewState(float32(20))
	lbBuilds := 0
	lastSeen := ""
	root := WithEnvironment(outerKey, "o1", Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			leaf := Element(Div(Func(func(cx *Cx) Element {
				seen := ReadEnvironment(cx, outerKey) + "/" + ReadEnvironment(cx, midKey) + "/" + ReadEnvironment(cx, innerKey)
				if !IsVerifyReadOnly(cx) {
					lastSeen = seen
				}
				return Div().Style(NewStyle().Width(20).Height(10).Build())
			})).ID("r8-env-inner"))
			val := innerVal.Get(cx)
			if hasInner.Get(cx) {
				leaf = WithEnvironment(innerKey, val, leaf)
			}
			return WithEnvironment(midKey, "m1", Div(leaf).ID("r8-env-mid"))
		}).Style(NewStyle().Width(100).Height(40).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).ID("r8-env-outer"))

	hc := newLBHeadless(t, root, 120, 60, true)
	tree := hc.win.pipeline.tree
	scopeOf := func(id string) *envScope {
		t.Helper()
		node := findNodeByID(tree.rootNode(), id)
		if node == nil || node.cold == nil || len(node.cold.envScopes) != 1 {
			t.Fatalf("missing env scope on %s", id)
		}
		return node.cold.envScopes[0].scope
	}
	outer, mid, inner := scopeOf("r8-env-outer"), scopeOf("r8-env-mid"), scopeOf("r8-env-inner")
	assertMainChain := func(stage string) {
		t.Helper()
		if inner.parent != mid || mid.parent != outer || outer.parent != nil {
			t.Fatalf("%s: oracle polluted main env parent chain", stage)
		}
	}
	assertMainChain("initial")

	cloned := clonePreFrameTree(tree)
	refScopeOf := func(id string) *envScope {
		t.Helper()
		mainNode := findNodeByID(tree.rootNode(), id)
		return cloned.arena.resolve(cloned.verifyMainToRef[mainNode.id]).cold.envScopes[0].scope
	}
	refMid, refInner := refScopeOf("r8-env-mid"), refScopeOf("r8-env-inner")
	if refMid == mid || refInner == inner || refInner.parent != refMid || refMid.parent == nil || refMid.parent == outer {
		t.Fatal("cloned env scopes must form an isolated parent chain")
	}
	if refMid.dep == nil || refInner.dep == nil || refMid.dep == mid.dep || refInner.dep == inner.dep || refMid.parent.dep == outer.dep {
		t.Fatal("cloned env scopes must own isolated deps")
	}

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	assertMainChain("sibling only")
	if lbBuilds != 1 || inner.dep.version != 0 || mid.dep.version != 0 || outer.dep.version != 0 {
		t.Fatalf("sibling-only frame touched retained env: builds=%d inner=%d mid=%d outer=%d", lbBuilds, inner.dep.version, mid.dep.version, outer.dep.version)
	}

	runVerifiedFrame(t, hc, "value change", func() { innerVal.Set("i2") })
	assertMainChain("value change")
	if inner.dep.version != 1 || mid.dep.version != 0 || outer.dep.version != 0 {
		t.Fatalf("value change dep versions: inner=%d mid=%d outer=%d, want 1/0/0", inner.dep.version, mid.dep.version, outer.dep.version)
	}
	if lastSeen != "o1/m1/i2" {
		t.Fatalf("value change observed %q", lastSeen)
	}

	removedDep := inner.dep
	runVerifiedFrame(t, hc, "scope removal", func() { hasInner.Set(false) })
	if removedDep.version != 2 {
		t.Fatalf("removed scope dep version = %d, want 2", removedDep.version)
	}
	if mid.parent != outer || lastSeen != "o1/m1/inner-default" {
		t.Fatalf("scope removal: parent intact=%v observed=%q", mid.parent == outer, lastSeen)
	}
}

func TestLayoutBuilderR8RetainedThemeAndTextIsolation(t *testing.T) {
	sibW := NewState(float32(20))
	dark := NewState(false)
	lbBuilds := 0
	root := Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			th := LightTheme()
			if dark.Get(cx) {
				th = DarkTheme()
			}
			return WithTheme(th, Column(
				Text("styled text that is long enough to be truncated").ID("r8-text").Style(
					NewStyle().Width(120).FontSize(18).LineHeight(1.5).FontWeight(Bold).TextColor(RGB(0x3366cc)).
						Underline(UnderlineSolid).TextAlign(Center).MaxLines(1).Truncate().Build()),
				Rich(
					Span("plain "),
					Span("bold").FontWeight(Bold).TextColor(RGB(0xcc3366)).SemanticRole(SpanRoleStrong),
					Span(" link").Link(func(*Cx) {}),
				).ID("r8-rich").Style(NewStyle().Width(180).Height(24).Build()),
			).ID("r8-theme"))
		}).Style(NewStyle().Width(200).Height(100).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).Style(NewStyle().Width(220).Height(140).Build())

	hc := newLBHeadless(t, root, 220, 140, true)
	tree := hc.win.pipeline.tree
	themeCold := findNodeByID(tree.rootNode(), "r8-theme").cold.theme
	if themeCold == nil || themeCold.presentedOverride == nil || themeCold.dep == nil {
		t.Fatalf("expected presented theme scope, got %+v", themeCold)
	}
	dep := themeCold.dep

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	if lbBuilds != 1 || dep.version != 0 {
		t.Fatalf("sibling-only frame touched retained theme: builds=%d version=%d", lbBuilds, dep.version)
	}

	cloned := clonePreFrameTree(tree)
	refColdOf := func(id string) (*nodeCold, *nodeCold) {
		t.Helper()
		mainNode := findNodeByID(tree.rootNode(), id)
		return mainNode.cold, cloned.arena.resolve(cloned.verifyMainToRef[mainNode.id]).cold
	}
	mainTheme, refTheme := refColdOf("r8-theme")
	if refTheme.theme.presentedOverride != mainTheme.theme.presentedOverride || refTheme.theme.dep == nil || refTheme.theme.dep == dep {
		t.Fatalf("cloned theme scope lost presentedOverride or shares dep: %+v", refTheme.theme)
	}
	mainText, refText := refColdOf("r8-text")
	if mainText.text.para == nil || mainText.text.fontSize != 18 || mainText.text.maxLines != 1 || !mainText.text.truncate {
		t.Fatalf("main text style precondition failed: %+v", mainText.text)
	}
	want := *mainText.text
	want.para, want.leaf = nil, nil
	want.lastWidthMode, want.layoutW, want.lastScale, want.lastMaxWidth = 0, 0, 0, 0
	want.lastWrap, want.lastBreakWords, want.lastRTL = false, false, false
	want.lastEnv = textLayoutEnvSig{}
	if *refText.text != want {
		t.Fatalf("cloned text semantics = %+v, want %+v", *refText.text, want)
	}
	mainRich, refRich := refColdOf("r8-rich")
	mr, rr := mainRich.text.rich, refRich.text.rich
	if mr == nil || rr == nil || mr == rr || len(mr.spans) != 3 || len(mr.resolved) != 3 || !richTextColdEqual(mr, rr) {
		t.Fatalf("cloned rich text must be an equal isolated copy: main=%+v ref=%+v", mr, rr)
	}
	if &mr.spans[0] == &rr.spans[0] || &mr.resolved[0] == &rr.resolved[0] || rr.runsScratch != nil {
		t.Fatal("cloned rich text shares mutable backing arrays")
	}
	if len(mr.inlineSemantics) == 0 || &mr.inlineSemantics[0] == &rr.inlineSemantics[0] {
		t.Fatal("cloned rich text must isolate inlineSemantics")
	}

	runVerifiedFrame(t, hc, "theme switch", func() { dark.Set(true) })
	if dep.version != 1 {
		t.Fatalf("theme dep version = %d after one switch, want 1", dep.version)
	}
}

func TestLayoutBuilderR8RetainedReconcileFlags(t *testing.T) {
	sibW := NewState(float32(20))
	lbBuilds := 0
	boxStyle := NewStyle().Width(30).Height(10).Build()
	root := Column(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				lbBuilds++
			}
			return Column(
				IgnorePointer(Div().ID("r8-ignore").Style(boxStyle)),
				Div().BlockActivation(true).ID("r8-block").Style(boxStyle),
				Div(
					Div().InheritInteractionState(true).ID("r8-inherit").Style(boxStyle),
				).InteractionScope(true).ID("r8-scope"),
				Div(Div().ID("r8-private-child").Style(boxStyle)).Private().ID("r8-private"),
				Div().Disabled(true).ID("r8-disabled").Style(boxStyle),
				Div().ExcludeFocus(true).ID("r8-exclude").Style(boxStyle),
				Div().ID("r8-hidden").Style(boxStyle, NewStyle().Hidden(true).Build()),
				RovingGroup(RovingOptions{}, Row(
					RovingActive(Div().Focusable(true).ID("r8-roving-active").Style(boxStyle)),
					RovingExclude(Div().Focusable(true).ID("r8-roving-exclude").Style(boxStyle)),
				)),
				SelectionScope(Column(
					Text("scoped"),
					SelectionExcluded(Div(Text("excluded")).ID("r8-sel-excluded")),
				).ID("r8-sel-scope")),
				Text("selectable").Selectable().ID("r8-selectable"),
			)
		}).Style(NewStyle().Width(200).Height(200).Build()),
		Func(func(cx *Cx) Element {
			return Div().Style(NewStyle().Width(sibW.Get(cx)).Height(10).Build())
		}),
	).Style(NewStyle().Width(220).Height(240).Build())

	hc := newLBHeadless(t, root, 220, 240, true)
	tree := hc.win.pipeline.tree
	cloned := clonePreFrameTree(tree)
	for _, tc := range []struct {
		id   string
		flag nodeFlags
	}{
		{"r8-ignore", flagIgnorePointer},
		{"r8-block", flagBlockActivation},
		{"r8-scope", flagInteractionScope},
		{"r8-inherit", flagInheritInteraction},
		{"r8-private", flagOwnPrivate},
		{"r8-disabled", flagOwnDisabled},
		{"r8-exclude", flagOwnFocusExcluded},
		{"r8-hidden", flagOwnHidden},
		{"r8-roving-active", flagFocusable | flagRovingActive},
		{"r8-roving-exclude", flagFocusable | flagRovingExcluded},
		{"r8-sel-scope", flagSelectionScope},
		{"r8-sel-excluded", flagSelectionExcluded},
		{"r8-selectable", flagSelectableText},
	} {
		node := findNodeByID(tree.rootNode(), tc.id)
		if node == nil || node.flags&tc.flag != tc.flag {
			t.Fatalf("%s: main node missing flag %#x: %+v", tc.id, tc.flag, node)
		}
		if ref := cloned.arena.resolve(cloned.verifyMainToRef[node.id]); ref.flags&tc.flag != tc.flag {
			t.Fatalf("%s: clone dropped flag %#x: got %#x", tc.id, tc.flag, ref.flags)
		}
	}
	privateChild := findNodeByID(tree.rootNode(), "r8-private-child")
	if privateChild.flags&flagPrivate == 0 || privateChild.flags&flagOwnPrivate != 0 {
		t.Fatalf("expected inherited-only private flag, got %#x", privateChild.flags)
	}

	runVerifiedFrame(t, hc, "sibling only", func() { sibW.Set(50) })
	if lbBuilds != 1 {
		t.Fatalf("LayoutBuilder must stay retained: builds=%d", lbBuilds)
	}

	privateChild.flags &^= flagPrivate
	hc.Run(func(any) { sibW.Set(60) })
	errs := hc.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "flags main=") {
		t.Fatalf("oracle must detect a corrupted effective flag on a retained descendant, got %v", errs)
	}
}
