package core

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type d4720MountComp struct {
	onMount func()
}

func (c *d4720MountComp) Build(*Cx) Element { return Div().ID("d4720-step1-mount-cancelled") }
func (c *d4720MountComp) OnMount(*Cx) {
	if c.onMount != nil {
		c.onMount()
	}
}

func TestVirtualScrollD4720TeardownStep1AndStep2Separation(t *testing.T) {
	t.Run("step1_uncommitted_escape_resets_diag_scroll_pinned_and_tombstones", func(t *testing.T) {
		ctrl := NewScrollController()
		pinSrcRef := NewRef()
		gkMounted := NewGlobalKey()
		gkOtherLive := NewGlobalKey()
		boom := NewState(false)
		var outerErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().GlobalKey(gkOtherLive).ID("d4720-live-gk-owner"),
				ScrollView(ScrollViewSpec{
					Axis:  ScrollAxisHorizontal,
					Child: Div().Style(vsBoxStyle(200, 20)),
				}).Ref(pinSrcRef).Style(vsBoxStyle(80, 20)),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  5,
							ItemExtent: 20,
							Controller: ctrl,
							ItemKey: func(int) string {
								return "dup-k"
							},
							BuildItem: func(vc *VirtualScrollContext, idx int) Element {
								if boom.Get(vc) && idx == 2 {
									panic("step1-build-escape-boom")
								}
								if idx == 0 {
									return PinnedRow(
										PinnedRowSpec{ScrollSource: pinSrcRef, StartCount: 1},
										Div().GlobalKey(gkMounted).ID("d4720-pin-start").Style(vsBoxStyle(20, 20)),
										Div().ID("d4720-pin-center").Style(vsBoxStyle(100, 20)),
									).Style(vsBoxStyle(80, 20))
								}
								return Div().ID("d4720-row-" + strconv.Itoa(idx))
							},
						}).ID("d4720-step1-vs").Style(vsBoxStyle(80, 60))
					},
					func(_ error, _ func()) Element { return Div().ID("d4720-step1-fb") },
				).OnError(func(err error) { outerErr = err }),
			),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.win.Run(func(cx *Cx) {
			ctrl.ScrollToIndex(cx, 0, ScrollOptions{})
			boom.Set(true)
		})
		hc.Frame()
		if outerErr == nil || !strings.Contains(outerErr.Error(), "step1-build-escape-boom") {
			t.Fatalf("expected outer ErrorBoundary to catch step1-build-escape-boom, got %v", outerErr)
		}
		if _, err := hc.Inspect("d4720-step1-fb"); err != nil {
			t.Fatalf("expected d4720-step1-fb rendered: %v", err)
		}
		if _, err := hc.Inspect("d4720-live-gk-owner"); err != nil {
			t.Fatalf("unrelated live GlobalKey owner must survive Step 1 teardown: %v", err)
		}
		if len(hc.liveTree().pinnedRowIDs) != 0 {
			t.Fatalf("expected Step 1 teardown to prune dead pinnedRowIDs, got %v", hc.liveTree().pinnedRowIDs)
		}
	})

	t.Run("step2_committed_escape_and_in_row_cascade_recycles_only_committed_subs", func(t *testing.T) {
		boomStyle := NewState(false)
		inRowFail := NewState(false)
		var outerErr, rowErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								return ErrorBoundary(
									func(*Cx) Element {
										return Div().ID("d4720-s2-inrow").Style(vsBoxStyle(80, 30)).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if inRowFail.Get(rc) {
													panic("step2-inrow-style-boom")
												}
												return ColorSurface
											}),
										})
									},
									func(_ error, _ func()) Element { return Div().ID("d4720-s2-inrow-fb").Style(vsBoxStyle(80, 30)) },
								).OnError(func(err error) { rowErr = err })
							}
							return Div().ID("d4720-s2-escape").Style(vsBoxStyle(80, 30)).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if boomStyle.Get(rc) {
										panic("step2-escape-style-boom")
									}
									return ColorSurface
								}),
							})
						},
					}).ID("d4720-step2-vs").Style(vsBoxStyle(100, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("d4720-step2-outer-fb") },
			).OnError(func(err error) { outerErr = err }),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Step 2 in-row ErrorBoundary capture via standard recoverBoundaryTx (zero outerSt).
		hc.Run(func(any) { inRowFail.Set(true) })
		if rowErr == nil || !strings.Contains(rowErr.Error(), "step2-inrow-style-boom") {
			t.Fatalf("expected in-row ErrorBoundary to catch step2-inrow-style-boom, got %v", rowErr)
		}
		if outerErr != nil {
			t.Fatalf("in-row Step 2 capture must not escape to outer EB: %v", outerErr)
		}
		if _, err := hc.Inspect("d4720-s2-inrow-fb"); err != nil {
			t.Fatalf("expected d4720-s2-inrow-fb mounted: %v", err)
		}

		// Step 2 escape out of VirtualScroll triggers teardownCommittedContainer.
		hc.Run(func(any) { boomStyle.Set(true) })
		if outerErr == nil || !strings.Contains(outerErr.Error(), "step2-escape-style-boom") {
			t.Fatalf("expected outer ErrorBoundary to catch step2-escape-style-boom, got %v", outerErr)
		}
		if _, err := hc.Inspect("d4720-step2-outer-fb"); err != nil {
			t.Fatalf("expected d4720-step2-outer-fb mounted: %v", err)
		}
	})

	t.Run("step1_escape_clears_pendingMount_pendingOnError_emittedTombstone_and_overlay", func(t *testing.T) {
		dropRow0GK := NewState(false)
		gkEmitted := NewGlobalKey()
		var outerErr2 error
		var row0OnErrCalls, row0MountCalls int

		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  3,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, idx int) Element {
							drop := dropRow0GK.Get(vc)
							if idx == 0 {
								if !drop {
									return Column(
										Div().GlobalKey(gkEmitted).ID("d4720-emit-gk"),
										Overlay(OverlaySpec{
											Content: func(*Cx) Element { return Div().ID("d4720-step1-ov-content") },
										}),
									)
								}
								return Column(
									Mount(func(*InitContext) *d4720MountComp {
										return &d4720MountComp{onMount: func() { row0MountCalls++ }}
									}),
									ErrorBoundary(
										func(*Cx) Element { panic("row0-caught-before-row1-escape") },
										func(_ error, _ func()) Element { return Div().ID("d4720-row0-inner-fb") },
									).OnError(func(error) { row0OnErrCalls++ }),
								)
							}
							if idx == 1 && drop {
								panic("step1-row1-escape-after-row0-work")
							}
							return Div().ID("d4720-row-extra-" + strconv.Itoa(idx))
						},
					}).ID("d4720-step1-extra-vs").Style(vsBoxStyle(80, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("d4720-step1-extra-fb") },
			).OnError(func(err error) { outerErr2 = err }),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc2.Close()

		hc2.Run(func(any) { dropRow0GK.Set(true) })
		if outerErr2 == nil || !strings.Contains(outerErr2.Error(), "step1-row1-escape-after-row0-work") {
			t.Fatalf("expected outer EB to catch step1-row1-escape-after-row0-work, got %v", outerErr2)
		}
		if row0OnErrCalls != 0 || row0MountCalls != 0 {
			t.Fatalf("uncommitted Step 1 escape must suppress pendingOnError/pendingMount, got onErr=%d mount=%d",
				row0OnErrCalls, row0MountCalls)
		}
		if _, err := hc2.Inspect("d4720-step1-extra-fb"); err != nil {
			t.Fatalf("expected d4720-step1-extra-fb mounted: %v", err)
		}
	})

	t.Run("step2_nested_in_row_cascade_and_uncatchable_teardown", func(t *testing.T) {
		nestBoom := NewState(false)
		var outerRowErr error

		hcNest := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(vsBoxStyle(80, 30)).Paint(PaintBindings{
										Background: NewComputed(func(rc ReadContext) Color {
											if nestBoom.Get(rc) {
												panic("step2-inner-eb-boom")
											}
											return ColorSurface
										}),
									})
								},
								func(_ error, _ func()) Element {
									panic("step2-inner-fb-also-panics")
								},
							)
						},
						func(_ error, _ func()) Element {
							return Div().ID("d4720-step2-outer-inrow-fb").Style(vsBoxStyle(80, 30))
						},
					).OnError(func(err error) { outerRowErr = err })
				},
			}).Style(vsBoxStyle(100, 60)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcNest.Close()

		hcNest.Run(func(any) { nestBoom.Set(true) })
		if outerRowErr == nil || !strings.Contains(outerRowErr.Error(), "step2-inner-fb-also-panics") {
			t.Fatalf("expected outer in-row EB to catch inner fallback panic, got %v", outerRowErr)
		}
		if _, err := hcNest.Inspect("d4720-step2-outer-inrow-fb"); err != nil {
			t.Fatalf("expected d4720-step2-outer-inrow-fb mounted: %v", err)
		}

		// Step 2 uncatchable panic (lifecyclePhaseError) must still invoke teardownCommittedContainer and repanic.
		uncatchBoom := NewState(false)
		hcUncatch := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Div().Style(vsBoxStyle(80, 30)).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if uncatchBoom.Get(rc) {
										panic(lifecyclePhaseError{op: "step2", phase: "test"})
									}
									return ColorSurface
								}),
							})
						},
					}).Style(vsBoxStyle(100, 60))
				},
				func(_ error, _ func()) Element { return Div().ID("d4720-must-not-catch") },
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcUncatch.Close()

		var repanicked any
		func() {
			defer func() { repanicked = recover() }()
			hcUncatch.Run(func(any) { uncatchBoom.Set(true) })
		}()
		if repanicked == nil || !isUncatchablePanic(repanicked) {
			t.Fatalf("expected Step 2 uncatchable panic to propagate after teardownCommittedContainer, got %v", repanicked)
		}
	})
}

func TestVirtualScrollD4720FinalScanAllFiveHandleConflicts(t *testing.T) {
	// Exercise validateFinalLiveTreeUniqueHandles / validateMainDomainUniqueHandles
	// across all 5 handle categories colliding between INDEPENDENT VirtualScroll
	// containers (both Step 1 containers commit independently; only final scan catches them),
	// plus cross-layer Main VS vs Overlay VS conflict.
	cases := []struct {
		name      string
		wantErr   error
		inOverlay bool
		build     func(dup *State[bool]) Element
	}{
		{
			name:    "duplicate_GlobalKey_across_sibling_VS_containers",
			wantErr: errDuplicateGlobalKey,
			build: func(dup *State[bool]) Element {
				gk := NewGlobalKey()
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return Div().GlobalKey(gk).ID("dup-gk-vs1")
						},
					}).Style(vsBoxStyle(80, 20)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if dup.Get(vc) {
								return Div().GlobalKey(gk).ID("dup-gk-vs2")
							}
							return Div().ID("clean-gk-vs2")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
		},
		{
			name:    "duplicate_Ref_across_sibling_VS_containers",
			wantErr: errDuplicateRef,
			build: func(dup *State[bool]) Element {
				r := NewRef()
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return Div().Ref(r).ID("dup-ref-vs1")
						},
					}).Style(vsBoxStyle(80, 20)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if dup.Get(vc) {
								return Div().Ref(r).ID("dup-ref-vs2")
							}
							return Div().ID("clean-ref-vs2")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
		},
		{
			name:    "duplicate_OverflowState_across_sibling_VS_containers",
			wantErr: errDuplicateOverflowState,
			build: func(dup *State[bool]) Element {
				os := NewOverflowState()
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return OverflowRow(OverflowRowSpec{
								State: os,
								Items: []OverflowItemSpec{{Child: Div().Style(vsBoxStyle(20, 16))}},
							}).ID("dup-ovf-vs1")
						},
					}).Style(vsBoxStyle(80, 20)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if dup.Get(vc) {
								return OverflowRow(OverflowRowSpec{
									State: os,
									Items: []OverflowItemSpec{{Child: Div().Style(vsBoxStyle(20, 16))}},
								}).ID("dup-ovf-vs2")
							}
							return Div().ID("clean-ovf-vs2")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
		},
		{
			name:    "duplicate_TextFieldState_across_sibling_VS_containers",
			wantErr: errDupTextFieldState,
			build: func(dup *State[bool]) Element {
				ts := NewTextFieldState("hello")
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return EditableText(EditableTextSpec{State: ts}).ID("dup-tf-vs1").Style(vsBoxStyle(60, 18))
						},
					}).Style(vsBoxStyle(80, 20)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if dup.Get(vc) {
								return EditableText(EditableTextSpec{State: ts}).ID("dup-tf-vs2").Style(vsBoxStyle(60, 18))
							}
							return Div().ID("clean-tf-vs2")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
		},
		{
			name:    "duplicate_ScrollController_across_sibling_VS_containers",
			wantErr: errDuplicateScrollController,
			build: func(dup *State[bool]) Element {
				ctrl := NewScrollController()
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return ScrollView(ScrollViewSpec{
								Axis:       ScrollAxisVertical,
								Controller: ctrl,
								Child:      Div().Style(vsBoxStyle(40, 40)),
							}).ID("dup-sc-vs1").Style(vsBoxStyle(60, 18))
						},
					}).Style(vsBoxStyle(80, 20)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							if dup.Get(vc) {
								return ScrollView(ScrollViewSpec{
									Axis:       ScrollAxisVertical,
									Controller: ctrl,
									Child:      Div().Style(vsBoxStyle(40, 40)),
								}).ID("dup-sc-vs2").Style(vsBoxStyle(60, 18))
							}
							return Div().ID("clean-sc-vs2")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
		},
		{
			name:      "duplicate_Ref_cross_layer_Main_VS_and_Overlay_VS",
			wantErr:   errDuplicateRef,
			inOverlay: true,
			build: func(dup *State[bool]) Element {
				r := NewRef()
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return Div().Ref(r).ID("dup-cross-main-vs")
						},
					}).Style(vsBoxStyle(80, 20)),
					Overlay(OverlaySpec{
						Position: &Point{X: 4, Y: 4},
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									if dup.Get(vc) {
										return Div().Ref(r).ID("dup-cross-ov-vs")
									}
									return Div().ID("clean-cross-ov-vs")
								},
							}).Style(vsBoxStyle(80, 20))
						},
					}),
				)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dup := NewState(false)
			var caught error
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element { return tc.build(dup) },
					func(_ error, _ func()) Element { return Div().ID("d4720-five-handle-fb") },
				).OnError(func(err error) { caught = err }),
				Width:                120,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.Run(func(any) { dup.Set(true) })
			if !errors.Is(caught, tc.wantErr) {
				t.Fatalf("%s: expected error %v, got %v", tc.name, tc.wantErr, caught)
			}
			if _, err := hc.Inspect("d4720-five-handle-fb"); err != nil {
				t.Fatalf("%s: expected fallback mounted: %v", tc.name, err)
			}
		})
	}
}

func TestVirtualScrollD4720PaintFallbackRestartAndFinalScan(t *testing.T) {
	sharedRef := NewRef()
	paintBoom := NewState(false)
	var outerErr error

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Column(
					// Plain main-tree ErrorBoundary (NOT inside VirtualScroll, NO deferred host inside)
					// whose Paint fallback introduces a Ref colliding with sibling VirtualScroll row!
					ErrorBoundary(
						func(*Cx) Element {
							return Canvas(func(p *Painter) {
								if paintBoom.Get(p) {
									panic("paint-fallback-handle-restart-boom")
								}
								p.FillRect(0, 0, 20, 10, ColorSurface)
							}).ID("d4720-paint-canvas").Style(vsBoxStyle(40, 20))
						},
						func(_ error, _ func()) Element {
							return Div().Ref(sharedRef).ID("d4720-paint-fb-dup").Style(vsBoxStyle(40, 20))
						},
					),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Div().Ref(sharedRef).ID("d4720-vs-ref-owner")
						},
					}).Style(vsBoxStyle(80, 20)),
				)
			},
			func(_ error, _ func()) Element { return Div().ID("d4720-paint-outer-fb") },
		).OnError(func(err error) { outerErr = err }),
		Width:                120,
		Height:               80,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	// Duplicate Ref introduced in Paint fallback is rejected by seedAllLiveTree and caught by outer EB.
	hc.Run(func(any) { paintBoom.Set(true) })
	if !errors.Is(outerErr, errDuplicateRef) {
		t.Fatalf("expected errDuplicateRef from Paint fallback colliding with VirtualScroll row, got %v", outerErr)
	}
	if _, err := hc.Inspect("d4720-paint-outer-fb"); err != nil {
		t.Fatalf("expected d4720-paint-outer-fb mounted: %v", err)
	}

	// Non-colliding Paint fallback introducing a fresh Ref in a tree with VirtualScroll
	// triggers errOverlayTopologyRestart (crossLayerHandlesChanged) and converges cleanly.
	freshRef := NewRef()
	paintBoom2 := NewState(false)
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			ErrorBoundary(
				func(*Cx) Element {
					return Canvas(func(p *Painter) {
						if paintBoom2.Get(p) {
							panic("paint-fallback-fresh-ref-boom")
						}
						p.FillRect(0, 0, 20, 10, ColorSurface)
					}).Style(vsBoxStyle(40, 20))
				},
				func(_ error, _ func()) Element {
					return Div().Ref(freshRef).ID("d4720-paint-fb-fresh").Style(vsBoxStyle(40, 20))
				},
			),
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div().ID("d4720-vs-clean") },
			}).Style(vsBoxStyle(80, 20)),
		),
		Width:                120,
		Height:               80,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc2.Close()

	hc2.Run(func(any) { paintBoom2.Set(true) })
	if !freshRef.NodeID().Valid() {
		t.Fatal("expected freshRef bound after Paint fallback restart")
	}
	if hc2.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("VerifyIncremental failed after Paint fallback restart: %v", hc2.win.pipeline.lastVerifyErr)
	}
}

func TestVirtualScrollD4720ZeroCallbackBudgetPrecheckAndOracleBarrier(t *testing.T) {
	var extCalls257, keyCalls257, buildCalls257 int

	makeRoot := func(track bool) Element {
		sibs := make([]Element, 257)
		for i := range 257 {
			idx := i
			if idx == 256 {
				sibs[idx] = VirtualScroll(VirtualScrollSpec{
					Axis:        ScrollAxisVertical,
					ItemCount:   4,
					DataVersion: 0,
					ItemExtentAt: func(int) float32 {
						if track {
							extCalls257++
						}
						return 4
					},
					ItemKey: func(k int) string {
						if track {
							keyCalls257++
						}
						return "k-" + strconv.Itoa(k)
					},
					BuildItem: func(vc *VirtualScrollContext, k int) Element {
						if track && !IsVerifyReadOnly(vc) {
							buildCalls257++
						}
						return Div().ID("trunc-257-" + strconv.Itoa(k))
					},
				}).ID("vs-257-trunc").Style(vsBoxStyle(20, 4))
				continue
			}
			sibs[idx] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem: func(*VirtualScrollContext, int) Element {
					return Div()
				},
			}).Style(vsBoxStyle(20, 4))
		}
		return Column(
			Text("outside").ID("outside-strict-node"),
			Column(sibs...),
		)
	}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 makeRoot(true),
		Width:                40,
		Height:               1200,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	// Frame 1 truncated #257 BEFORE invoking ItemExtentAt/ItemKey/BuildItem,
	// AND VerifyIncremental passed cleanly via the pre-comparison Oracle truncation barrier!
	if extCalls257 != 0 || keyCalls257 != 0 || buildCalls257 != 0 {
		t.Fatalf("256-budget precheck must invoke 0 callbacks on #257, got ext=%d key=%d build=%d",
			extCalls257, keyCalls257, buildCalls257)
	}
	if len(hc.win.pipeline.lastTruncatedVSIDs) == 0 {
		t.Fatal("expected lastTruncatedVSIDs populated on truncated frame")
	}
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("Oracle truncation barrier failed on Frame 1: %v", hc.win.pipeline.lastVerifyErr)
	}

	// Frame 2 converges #257 automatically (because Frame 1 preserved dirtyPostLayout)
	// and clears lastTruncatedVSIDs while keeping strict Oracle verification.
	hc.Frame()
	if buildCalls257 == 0 || extCalls257 == 0 || keyCalls257 == 0 {
		t.Fatalf("expected #257 to converge on Frame 2, got ext=%d key=%d build=%d",
			extCalls257, keyCalls257, buildCalls257)
	}
	if len(hc.win.pipeline.lastTruncatedVSIDs) != 0 {
		t.Fatalf("expected lastTruncatedVSIDs cleared after convergence, got %v", hc.win.pipeline.lastTruncatedVSIDs)
	}
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("Oracle verification failed on Frame 2 convergence: %v", hc.win.pipeline.lastVerifyErr)
	}

	// Negative check: Oracle barrier skips ONLY the truncated VS subtree and STILL catches
	// mismatches on nodes outside the truncated container!
	hcRef := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 makeRoot(false),
		Width:                40,
		Height:               1200,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcRef.Close()
	hcRef.Frame()

	vs257ID, err := hc.liveTree().lookupByID("vs-257-trunc")
	if err != nil {
		t.Fatalf("lookup vs-257-trunc: %v", err)
	}
	mainPipe := hc.win.pipeline
	refPipe := hcRef.win.pipeline
	mainPipe.lastTruncatedVSIDs = map[NodeID]struct{}{vs257ID: {}}
	defer func() { mainPipe.lastTruncatedVSIDs = nil }()

	// Mutate an outside node's opacity on refTree -> must still fail comparison!
	refOutID, _ := hcRef.liveTree().lookupByID("outside-strict-node")
	refOut := hcRef.liveTree().arena.resolve(refOutID)
	refOut.opacity = 0.25
	if cmpErr := compareTreesAndScenesWithMode(mainPipe, refPipe, nil, true); cmpErr == nil || !strings.Contains(cmpErr.Error(), "opacity") {
		t.Fatalf("expected Oracle barrier to still catch outside-node opacity mismatch, got %v", cmpErr)
	}
	refOut.opacity = 1
	// Mutate children inside truncated VS on refTree -> must be skipped by truncation barrier!
	refVSID, _ := hcRef.liveTree().lookupByID("vs-257-trunc")
	refVS := hcRef.liveTree().arena.resolve(refVSID)
	savedChildren := refVS.children
	refVS.children = nil
	defer func() { refVS.children = savedChildren }()
	if cmpErr := compareTreesAndScenesWithMode(mainPipe, refPipe, nil, true); cmpErr != nil {
		t.Fatalf("expected Oracle barrier to skip truncated VS subtree mismatch, got %v", cmpErr)
	}

	// Overlay-hosted truncated VS barrier: ancestor overlay skips propagated ovDirty* bits cleanly.
	hcOv := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Overlay(OverlaySpec{
			Content: func(*Cx) Element {
				vsList := make([]Element, 513)
				for i := range 513 {
					vsList[i] = VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 2,
						BuildItem:  func(*VirtualScrollContext, int) Element { return Div() },
					}).Style(vsBoxStyle(20, 2))
				}
				return Column(vsList...)
			},
		}),
		Width:                40,
		Height:               1200,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcOv.Close()
	if len(hcOv.win.pipeline.lastTruncatedVSIDs) == 0 {
		t.Fatal("expected overlay 512-budget truncation to populate lastTruncatedVSIDs")
	}
	if hcOv.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("Overlay Oracle truncation barrier failed: %v", hcOv.win.pipeline.lastVerifyErr)
	}
}

func TestVirtualScrollD4720OverlayMapsAndRemainingFourSeams(t *testing.T) {
	t.Run("overlay_4_maps_purge_preserves_transferred_live_overlay_mapping_and_dead_node_cleanup", func(t *testing.T) {
		app := NewApp()
		tr := newTreeStore(app)
		ovA := tr.arena.alloc()
		ovA.kind = kindOverlay
		ovB := tr.arena.alloc()
		ovB.kind = kindOverlay
		nodeA := tr.arena.alloc()
		nodeA.kind = kindDiv
		nodeA.parentPtr = ovA
		nodeB := tr.arena.alloc()
		nodeB.kind = kindDiv
		nodeB.parentPtr = ovB
		deadNode := tr.arena.alloc()
		deadNode.kind = kindDiv
		deadNode.parentPtr = ovA

		rTransferred := NewRef()
		rDead := NewRef()
		cTransferred := NewScrollController()
		cUnmounted := NewScrollController()
		gkTomb := NewGlobalKey()
		gkLiveB := NewGlobalKey()

		nodeB.ensureCold().ref = rTransferred
		nodeB.ensureCold().globalKey = gkLiveB
		nodeB.ensureScrollCold().controller = cTransferred
		markNodeDead(tr, deadNode) // already dead before purge!

		s := &overlayScratch{}
		s.ensureMaps()
		s.frameGKs[gkTomb] = 0
		s.frameRefs[rTransferred] = nodeB.id
		s.ovPendingRefs[rTransferred] = nodeB.id
		s.frameRefs[rDead] = deadNode.id
		s.ovPendingRefs[rDead] = deadNode.id
		s.frameScrollControllers[cTransferred] = nodeB.id
		s.ovPendingScrollControllers[cTransferred] = nodeB.id
		s.frameScrollControllers[cUnmounted] = nodeA.id
		s.ovPendingScrollControllers[cUnmounted] = nodeA.id
		s.placedReady[ovB.id] = struct{}{}
		s.placedReady[deadNode.id] = struct{}{}

		purgeDeadOrUnmountedFromOverlayMaps(tr, s, []*RenderNode{nodeA, deadNode})

		if s.frameRefs[rTransferred] != nodeB.id || s.ovPendingRefs[rTransferred] != nodeB.id {
			t.Fatal("purge must preserve Ref mapping already transferred to live Overlay B")
		}
		if s.frameScrollControllers[cTransferred] != nodeB.id || s.ovPendingScrollControllers[cTransferred] != nodeB.id {
			t.Fatal("purge must preserve ScrollController mapping already transferred to live Overlay B")
		}
		if _, exists := s.frameRefs[rDead]; exists {
			t.Fatal("purge must delete entry targeting dead node even when dead before purge")
		}
		if _, exists := s.frameScrollControllers[cUnmounted]; exists {
			t.Fatal("purge must delete entry targeting actuallyUnmounted nodeA")
		}
		if v, exists := s.frameGKs[gkTomb]; !exists || v != 0 {
			t.Fatalf("purge must preserve GlobalKey tombstone 0, got exists=%v v=%d", exists, v)
		}
		if _, exists := s.placedReady[ovB.id]; !exists {
			t.Fatal("purge must preserve live ovB in placedReady")
		}
		if _, exists := s.placedReady[deadNode.id]; exists {
			t.Fatal("purge must delete dead node from placedReady")
		}

		// publishLiveSubtreeToOverlayMaps ignores mismatched ownerOverlayID and preserves tombstone 0.
		nodeB.ensureCold().globalKey = gkTomb
		publishLiveSubtreeToOverlayMaps(tr, s, ovA.id, []*RenderNode{nodeB})
		if s.frameGKs[gkTomb] != 0 {
			t.Fatal("publish must not overwrite GlobalKey tombstone 0")
		}
		publishLiveSubtreeToOverlayMaps(tr, s, ovB.id, []*RenderNode{nodeB})
		if s.frameGKs[gkTomb] != 0 {
			t.Fatal("publish must preserve GlobalKey tombstone 0 even in matching overlay")
		}
	})

	t.Run("seam1_resolvePendingScrollController_and_Ref_pendingBindingsSync_and_liveness", func(t *testing.T) {
		ctrl := NewScrollController()
		ref := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child:      Div().Ref(ref).Style(vsBoxStyle(40, 200)),
			}).Style(vsBoxStyle(40, 40)),
			Width:                60,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		p := hc.win.pipeline
		tr := hc.liveTree()
		wantCtrlID := tr.scrollControllers[ctrl]
		wantRefID := tr.refs[ref]
		// Clear authoritative map to prove p.pendingBindingsSync triggers live-tree lookup.
		delete(tr.scrollControllers, ctrl)
		delete(tr.refs, ref)
		p.pendingBindingsSync = true
		if got := p.resolvePendingScrollController(ctrl, &presentRestartState{}, nil); got != wantCtrlID {
			t.Fatalf("resolvePendingScrollController under pendingBindingsSync = %d, want %d", got, wantCtrlID)
		}
		if got := p.resolvePendingRef(ref, &presentRestartState{}, nil); got != wantRefID {
			t.Fatalf("resolvePendingRef under pendingBindingsSync = %d, want %d", got, wantRefID)
		}
		p.pendingBindingsSync = false

		// Dead ID in overlayScratch must be rejected by liveness check.
		dead := tr.arena.alloc()
		markNodeDead(tr, dead)
		s := &overlayScratch{}
		s.ensureMaps()
		s.ovPendingScrollControllers[ctrl] = dead.id
		s.ovPendingRefs[ref] = dead.id
		if got := p.resolvePendingScrollController(ctrl, nil, s); got != 0 {
			t.Fatalf("dead ScrollController target in ovPendingScrollControllers must not resolve, got %d", got)
		}
		if got := p.resolvePendingRef(ref, nil, s); got != 0 {
			t.Fatalf("dead Ref target in ovPendingRefs must not resolve, got %d", got)
		}
		// Invalid NodeID and phase1-pending main-layer suppression must return 0.
		if isLiveScrollControllerTarget(tr, 0, ctrl) || isLiveRefTarget(tr, 0, ref) {
			t.Fatal("invalid NodeID must fail liveness target check")
		}
		tr.scrollControllers[ctrl] = wantCtrlID
		tr.refs[ref] = wantRefID
		pendingSt := &presentRestartState{phase1ScrollPending: true, phase1RefsPending: true}
		if got := p.resolvePendingScrollController(ctrl, pendingSt, nil); got != 0 {
			t.Fatalf("phase1ScrollPending main-layer fallback must return 0, got %d", got)
		}
		if got := p.resolvePendingRef(ref, pendingSt, nil); got != 0 {
			t.Fatalf("phase1RefsPending main-layer fallback must return 0, got %d", got)
		}
	})

	t.Run("seam2_restoreScrollOffsetUndo_restores_pinnedTargetIdx_before_early_return", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  5,
				ItemExtent: 20,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("seam2-vs").Style(vsBoxStyle(60, 40)),
			Width:                80,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		p := hc.win.pipeline
		tr := hc.liveTree()
		vsID, _ := tr.lookupByID("seam2-vs")
		vsNode := tr.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		vc.pinnedTargetIdx = 3
		vsNode.dirty &^= dirtyPostLayout

		// 1. skipOffsets contains vsID -> must still restore pinnedTargetIdx and mark dirtyPostLayout.
		p.restoreScrollOffsetUndo(scrollOffsetUndo{
			nodeID:              vsID,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: 1,
		}, []NodeID{vsID})
		if vc.pinnedTargetIdx != 1 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("skipOffsets early-return failed to restore pinnedTargetIdx: pin=%d dirty=0x%x", vc.pinnedTargetIdx, vsNode.dirty)
		}

		// 2. flagScrollable cleared on live node -> must still restore pinnedTargetIdx before early-return.
		vc.pinnedTargetIdx = 4
		vsNode.dirty &^= dirtyPostLayout
		vsNode.flags &^= flagScrollable
		p.restoreScrollOffsetUndo(scrollOffsetUndo{
			nodeID:              vsID,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: -1,
		}, nil)
		vsNode.flags |= flagScrollable
		if vc.pinnedTargetIdx != -1 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("non-scrollable live node early-return failed to restore pinnedTargetIdx: pin=%d dirty=0x%x", vc.pinnedTargetIdx, vsNode.dirty)
		}

		// 3. Equal clamped offset early-return + nil scrollCold early-return + undoScrollOffsetAndPinForNode
		// hitting both inline offsetsBuf[0..3] and heap slow-path offsetsExt (cap+1 = 5).
		vc.pinnedTargetIdx = 2
		vsNode.dirty &^= dirtyPostLayout
		p.restoreScrollOffsetUndo(scrollOffsetUndo{
			nodeID:              vsID,
			offset:              vsNode.scrollCold().offset,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: 0,
		}, nil)
		if vc.pinnedTargetIdx != 0 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("equal-offset early-return failed to restore pinnedTargetIdx: pin=%d dirty=0x%x", vc.pinnedTargetIdx, vsNode.dirty)
		}

		savedSC := vsNode.cold.scroll
		vsNode.cold.scroll = nil
		vc.pinnedTargetIdx = 3
		vsNode.dirty &^= dirtyPostLayout
		p.restoreScrollOffsetUndo(scrollOffsetUndo{
			nodeID:              vsID,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: 1,
		}, nil)
		vsNode.cold.scroll = savedSC
		if vc.pinnedTargetIdx != 1 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("nil-scrollCold early-return failed to restore pinnedTargetIdx: pin=%d dirty=0x%x", vc.pinnedTargetIdx, vsNode.dirty)
		}

		// Exercise undoScrollOffsetAndPinForNode on inline buffer and offsetsExt slow path.
		stUndo := &presentRestartState{}
		for i := range 4 {
			stUndo.scrollUndo.offsetsBuf[i] = scrollOffsetUndo{nodeID: NodeID(9000 + i)}
		}
		stUndo.scrollUndo.offsetsLen = 4
		stUndo.scrollUndo.offsetsExt = []scrollOffsetUndo{{
			nodeID:              vsID,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: -1,
		}}
		vc.pinnedTargetIdx = 4
		p.undoScrollOffsetAndPinForNode(stUndo, vsID)
		if vc.pinnedTargetIdx != -1 {
			t.Fatalf("undoScrollOffsetAndPinForNode offsetsExt slow path failed, got pin=%d", vc.pinnedTargetIdx)
		}
		stUndo.scrollUndo.offsetsBuf[0] = scrollOffsetUndo{
			nodeID:              vsID,
			hasPrevPinnedTarget: true,
			prevPinnedTargetIdx: 2,
		}
		p.undoScrollOffsetAndPinForNode(stUndo, vsID)
		if vc.pinnedTargetIdx != 2 {
			t.Fatalf("undoScrollOffsetAndPinForNode offsetsBuf inline path failed, got pin=%d", vc.pinnedTargetIdx)
		}
	})

	t.Run("seam3_diffInheritedStyleCtx_bitmask_all_fields", func(t *testing.T) {
		thA := LightTheme()
		thB := DarkTheme()
		base := baseInheritedStyleCtx(thA, LayoutDirectionLeftToRight)
		if got := diffInheritedStyleCtx(base, base, true); got != 0 {
			t.Fatalf("identical inheritedStyleCtx diff = 0x%x, want 0", got)
		}
		if got := diffInheritedStyleCtx(base, base, false); got != inhAll {
			t.Fatalf("hadOld=false diff = 0x%x, want inhAll(0x%x)", got, inhAll)
		}
		allDiff := base
		allDiff.theme = thB
		allDiff.layoutDir = LayoutDirectionRightToLeft
		allDiff.textColor = ColorAccent
		allDiff.fontSize = base.fontSize + 4
		allDiff.disabled = true
		allDiff.hidden = true
		allDiff.private = true
		allDiff.inErrorFallback = true
		allDiff.interactionFlags = flagHasHover
		allDiff.focusExcluded = true
		if got := diffInheritedStyleCtx(base, allDiff, true); got != inhAll {
			t.Fatalf("diffInheritedStyleCtx all fields = 0x%x, want inhAll(0x%x)", got, inhAll)
		}
		// Exercise cacheVirtualScrollInheritedStyle with childInh=0 and changed inheritedCtx.
		vsNode := &RenderNode{kind: kindVirtualScroll}
		p := newFramePipeline(newTreeStore(NewApp()), nil)
		p.cacheVirtualScrollInheritedStyle(vsNode, base, 0, false, false)
		vsNode.virtualCold().pendingInhMask = 0
		nextCtx := base
		nextCtx.textColor = ColorAccent
		p.cacheVirtualScrollInheritedStyle(vsNode, nextCtx, 0, false, false)
		if vsNode.virtualCold().pendingInhMask != inhTextColor {
			t.Fatalf("cacheVirtualScrollInheritedStyle pendingInhMask = 0x%x, want inhTextColor(0x%x)",
				vsNode.virtualCold().pendingInhMask, inhTextColor)
		}
	})

	t.Run("seam4_enforceVirtualWindowRowBudget_4096_deterministic_eviction", func(t *testing.T) {
		// Fixed-extent full 4096 window with leading+trailing overscan + pinnedTargetIdx + pinFocusIdx -> 4098 -> evict 2.
		fixedRes := virtualWindowResult{
			hasWindow:        true,
			rawStart:         10,
			rawEnd:           4103,
			winStart:         9,
			winEnd:           4104, // 4104 - 9 + 1 = 4096 rows (1 leading overscan, 1 trailing overscan)
			hasPinnedTarget:  true,
			pinnedTargetIdx:  0,
			nextPinnedTarget: 0,
		}
		enforceVirtualWindowRowBudget(&fixedRes, 5000)
		if got := virtualWindowBaseRowCount(&fixedRes); got != maxVirtualWindowRows-2 {
			t.Fatalf("fixed joint budget base rows = %d, want %d", got, maxVirtualWindowRows-2)
		}
		if fixedRes.winStart != 10 || fixedRes.winEnd != 4103 || fixedRes.truncated {
			t.Fatalf("fixed eviction must evict trailing then leading overscan without truncating raw: %+v", fixedRes)
		}

		// Fixed-extent pure raw 4096 + pinFocusIdx -> evicts trailing raw and sets truncated + syncs rawEnd/winEnd.
		fixedRaw := virtualWindowResult{
			hasWindow: true,
			rawStart:  0,
			rawEnd:    maxVirtualWindowRows - 1,
			winStart:  0,
			winEnd:    maxVirtualWindowRows - 1,
		}
		enforceVirtualWindowRowBudget(&fixedRaw, 9000)
		if !fixedRaw.truncated || fixedRaw.rawEnd != maxVirtualWindowRows-2 || fixedRaw.winEnd != maxVirtualWindowRows-2 {
			t.Fatalf("fixed raw eviction failed to sync rawEnd/winEnd/truncated: %+v", fixedRaw)
		}

		// Variable-extent 4096 indices (1 trailing overscan, 1 leading overscan) + pinnedTargetIdx + pinFocusIdx -> evict 2.
		indices := make([]int, maxVirtualWindowRows)
		for i := range indices {
			indices[i] = 100 + i
		}
		varRes := virtualWindowResult{
			hasWindow:        true,
			rawStart:         101,
			rawEnd:           100 + maxVirtualWindowRows - 2,
			winStart:         100,
			winEnd:           100 + maxVirtualWindowRows - 1,
			indices:          indices,
			hasPinnedTarget:  true,
			pinnedTargetIdx:  5,
			nextPinnedTarget: 5,
		}
		enforceVirtualWindowRowBudget(&varRes, 9000)
		if len(varRes.indices) != maxVirtualWindowRows-2 || varRes.winStart != 101 || varRes.winEnd != 100+maxVirtualWindowRows-2 || varRes.truncated {
			t.Fatalf("variable overscan eviction mismatch: len=%d win=%d..%d trunc=%v",
				len(varRes.indices), varRes.winStart, varRes.winEnd, varRes.truncated)
		}

		// Variable-extent pure raw 4096 + pinFocusIdx -> evicts trailing raw and sets truncated.
		rawIndices := make([]int, maxVirtualWindowRows)
		for i := range rawIndices {
			rawIndices[i] = i
		}
		varRaw := virtualWindowResult{
			hasWindow: true,
			rawStart:  0,
			rawEnd:    maxVirtualWindowRows - 1,
			winStart:  0,
			winEnd:    maxVirtualWindowRows - 1,
			indices:   rawIndices,
		}
		enforceVirtualWindowRowBudget(&varRaw, 9000)
		if !varRaw.truncated || len(varRaw.indices) != maxVirtualWindowRows-1 || varRaw.rawEnd != maxVirtualWindowRows-2 || varRaw.winEnd != maxVirtualWindowRows-2 {
			t.Fatalf("variable raw eviction mismatch: len=%d raw=%d..%d win=%d..%d trunc=%v",
				len(varRaw.indices), varRaw.rawStart, varRaw.rawEnd, varRaw.winStart, varRaw.winEnd, varRaw.truncated)
		}

		// Evicting single-row windows to empty (fixed and variable).
		singleFixed := virtualWindowResult{hasWindow: true, rawStart: 3, rawEnd: 3, winStart: 3, winEnd: 3}
		evictOneVirtualWindowRow(&singleFixed)
		if singleFixed.hasWindow || virtualWindowBaseRowCount(&singleFixed) != 0 {
			t.Fatalf("expected single fixed row eviction to empty window: %+v", singleFixed)
		}
		singleVar := virtualWindowResult{hasWindow: true, rawStart: 3, rawEnd: 3, winStart: 3, winEnd: 3, indices: []int{3}}
		evictOneVirtualWindowRow(&singleVar)
		if singleVar.hasWindow || len(singleVar.indices) != 0 {
			t.Fatalf("expected single variable row eviction to empty window: %+v", singleVar)
		}
	})
}

func TestVirtualScrollD4720VerifyReadOnlyAndEmptyShortCircuit(t *testing.T) {
	tf := NewTextFieldState("v0")
	base := NewState(1)
	comp := NewComputed(func(rc ReadContext) int { return base.Get(rc) * 2 })
	parentW := NewState[float32](90)

	emptyBuildCalls := 0
	emptyRef := NewRef()
	emptyVS := Func(func(*Cx) Element {
		return VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  0,
			ItemExtent: 20,
			BuildItem: func(*VirtualScrollContext, int) Element {
				emptyBuildCalls++
				return Div()
			},
		}).Ref(emptyRef).ID("d4720-empty-hidden-vs").Style(NewStyle().Width(80).Height(40).Hidden(true).Build())
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = tf.Text(vc)
					return Func(func(cx *Cx) Element {
						return Text(strconv.Itoa(comp.Get(cx))).ID("d4720-ro-comp")
					})
				},
			}).ID("d4720-ro-vs").Style(vsBoxStyle(80, 40)),
			// Empty/hidden steady VirtualScroll inside a relayouting ancestor so Frame 2
			// marks dirtyPostLayout with specDirty==false and proves tryShortCircuitFromExistingState
			// -> isEmptyHiddenVirtualScrollSteady returns true with 0 Step 1 commits!
			Func(func(cx *Cx) Element {
				return Div(emptyVS).Style(NewStyle().Width(parentW.Get(cx)).Height(50).Build())
			}),
		),
		Width:                140,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	p := hc.win.pipeline
	tr := hc.liveTree()
	emptyNode := tr.arena.resolve(emptyRef.NodeID())
	if emptyNode == nil {
		t.Fatal("failed to locate d4720-empty-hidden-vs via Ref")
	}
	emptyVC := emptyNode.virtualCold()
	// Frame 2: relayout ancestor and mark dirtyPostLayout while keeping specDirty==false.
	hc.Run(func(any) {
		parentW.Set(110)
		tr.markDirty(emptyNode, dirtyPostLayout)
	})
	if emptyVC.specDirty {
		t.Fatal("expected empty/hidden VS to keep specDirty==false during ancestor relayout")
	}
	if emptyNode.dirty&dirtyPostLayout != 0 {
		t.Fatalf("expected tryShortCircuitFromExistingState to clear dirtyPostLayout on empty/hidden VS")
	}
	if !p.tryShortCircuitFromExistingState(emptyNode, 1) {
		t.Fatal("expected tryShortCircuitFromExistingState -> isEmptyHiddenVirtualScrollSteady to return true")
	}
	if emptyBuildCalls != 0 || len(emptyVC.mountedRows) != 0 || len(emptyNode.children) != 0 {
		t.Fatalf("expected 0 Step 1 commits on empty/hidden VS, got build=%d rows=%d children=%d",
			emptyBuildCalls, len(emptyVC.mountedRows), len(emptyNode.children))
	}

	// Directly exercise VerifyReadOnly branch in nodeSubscriberNeedsRunForVS +
	// subtreeNeedsVirtualRowReconcileReadOnly + TextFieldState/Computed depPeekVersionReadOnly.
	vsID, _ := tr.lookupByID("d4720-ro-vs")
	vsNode := tr.arena.resolve(vsID)
	vc := vsNode.virtualCold()
	rowNode := tr.arena.resolve(vc.mountedRows[0].nodeID)
	rowSub := vc.mountedRows[0].rowSub
	rowSub.state = computedCheck
	rowNode.dirty |= subDirtyReconcile
	funcNode := rowNode
	if funcNode.cold != nil && funcNode.cold.buildSub != nil {
		funcNode.cold.buildSub.state = computedCheck
	}

	vrc := &verifyReadContext{app: tr.app}
	tr.app.withVerifyReadOnly(vrc, func() {
		if p.nodeSubscriberNeedsRunForVS(rowSub) {
			t.Fatal("VerifyReadOnly clean rowSub (TextFieldState dep) must return false")
		}
		if p.subtreeNeedsVirtualRowReconcile(rowNode) {
			t.Fatal("VerifyReadOnly clean row subtree (Computed dep) must return false")
		}
	})
	// Fresh verifyReadContext avoids cached getReadOnly entries from the clean pass.
	tr.app.withVerifyReadOnly(&verifyReadContext{app: tr.app}, func() {
		// Bump version on TextFieldState source and verify depPeekVersionReadOnly detects it.
		tf.textDep.src.version++
		if !p.nodeSubscriberNeedsRunForVS(rowSub) {
			t.Fatal("VerifyReadOnly bumped TextFieldState version must return true")
		}
		tf.textDep.src.version--
		// Bump base State value+version and mark comp computedCheck to verify
		// subtreeNeedsVirtualRowReconcileReadOnly detects dirty Computed dep in VerifyReadOnly.
		base.value = 2
		base.src.version++
		comp.core.state = computedCheck
		if !p.subtreeNeedsVirtualRowReconcile(rowNode) {
			t.Fatal("VerifyReadOnly bumped Computed dep must return true")
		}
		base.value = 1
		base.src.version--
		comp.core.state = computedClean
	})
}

func TestVirtualScrollD4720R1PaintSchemeAPlus(t *testing.T) {
	t.Run("plain_tree_paint_fallback_mounts_new_handles_in_place_without_layout_restart", func(t *testing.T) {
		boom := NewState(false)
		newRef := NewRef()
		newGK := NewGlobalKey()
		newTF := NewTextFieldState("fb-edit")

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(p *Painter) {
							if boom.Get(p) {
								panic("plain-paint-boom")
							}
							p.FillRect(0, 0, 20, 10, ColorSurface)
						}).Style(vsBoxStyle(80, 40))
					},
					func(_ error, _ func()) Element {
						return Column(
							Div().Ref(newRef).GlobalKey(newGK).ID("plain-fb-ref-gk").Style(vsBoxStyle(60, 16)),
							EditableText(EditableTextSpec{State: newTF}).ID("plain-fb-tf").Style(vsBoxStyle(60, 18)),
						).Style(vsBoxStyle(80, 40))
					},
				),
			).Style(vsBoxStyle(80, 40)),
			Width:                100,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		layoutsBefore := hc.Counters().Layouts
		hc.Run(func(any) { boom.Set(true) })
		if hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("plain tree in-place paint fallback must not restart Phase 3a layout: %d -> %d",
				layoutsBefore, hc.Counters().Layouts)
		}
		if !newRef.NodeID().Valid() {
			t.Fatal("expected newRef committed after plain tree in-place paint fallback")
		}
		if _, err := hc.Inspect("plain-fb-ref-gk"); err != nil {
			t.Fatalf("expected plain-fb-ref-gk mounted: %v", err)
		}
		if _, err := hc.Inspect("plain-fb-tf"); err != nil {
			t.Fatalf("expected plain-fb-tf mounted: %v", err)
		}
		if _, ok := hc.liveTree().textFieldHosts[newTF]; !ok {
			t.Fatal("expected newTF committed into textFieldHosts")
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after plain tree in-place paint fallback failed: %v", err)
		}
	})

	t.Run("nested_paint_eb_cascade_sticky_restart_dismisses_orphan_overlay", func(t *testing.T) {
		rAnchor := NewRef()
		boom := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									Canvas(func(p *Painter) {
										if boom.Get(p) {
											panic("inner-paint-cascade-boom")
										}
										p.FillRect(0, 0, 10, 10, ColorSurface)
									}).Style(vsBoxStyle(20, 10)),
									Div().Ref(rAnchor).ID("sticky-anchor-div").Style(vsBoxStyle(40, 20)),
								).Style(vsBoxStyle(60, 40))
							},
							func(_ error, _ func()) Element {
								panic("inner-paint-fb-boom")
							},
						)
					},
					func(_ error, _ func()) Element {
						// Outer fallback has NO handles and NO deferred hosts!
						// Sticky p.overlayUnmountedInPaint set before inner recoverBoundaryTx
						// must force errOverlayTopologyRestart so orphan Overlay closes.
						return Div().ID("sticky-outer-plain-fb").Style(vsBoxStyle(60, 40))
					},
				),
				Overlay(OverlaySpec{
					AnchorRef: rAnchor,
					Content: func(*Cx) Element {
						return Div().ID("sticky-orphan-overlay").Style(vsBoxStyle(30, 20))
					},
				}),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if _, err := hc.Inspect("sticky-orphan-overlay"); err != nil {
			t.Fatalf("expected initial overlay mounted: %v", err)
		}
		hc.Run(func(any) { boom.Set(true) })
		if _, err := hc.Inspect("sticky-outer-plain-fb"); err != nil {
			t.Fatalf("expected sticky-outer-plain-fb mounted: %v", err)
		}
		if _, err := hc.Inspect("sticky-orphan-overlay"); err == nil {
			t.Fatal("expected orphan overlay dismissed after sticky paint cascade restart")
		}
	})

	t.Run("runPaintPhaseTx_in_tx_final_handle_audit_rolls_back_canvas_tx_cleanly", func(t *testing.T) {
		dupRef := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Div().Ref(dupRef).ID("paint-tx-ref-a").Style(vsBoxStyle(40, 20)),
						Div().ID("paint-tx-ref-b").Style(vsBoxStyle(40, 20)),
					)
				},
				func(_ error, _ func()) Element { return Div().ID("paint-tx-audit-fb").Style(vsBoxStyle(40, 20)) },
			),
			Width:                80,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		p := hc.win.pipeline
		tr := hc.liveTree()
		idB, _ := tr.lookupByID("paint-tx-ref-b")
		nodeB := tr.arena.resolve(idB)
		// Inject a duplicate Ref directly into nodeB so runPaintPhaseTx reaches its
		// in-transaction validateFinalLiveTreeUniqueHandles(tx) == true branch.
		nodeB.ensureCold().ref = dupRef
		p.render.visualStale = true
		tx := &presentRestartState{
			baseTheme:                 hc.app.Theme(),
			baseDir:                   tr.effectiveLayoutDir(),
			deferredHandleAuditNeeded: true,
		}
		restarted := p.runPaintPhaseTx(tr.rootNode(), hc.app.Theme(), 80, 60, 1, tx)
		if !restarted {
			t.Fatal("expected runPaintPhaseTx to return restarted=true on in-tx handle conflict")
		}
		if p.canvasPaintTxActive {
			t.Fatal("expected canvasPaintTxActive == false after in-tx rollback")
		}
		if !p.render.visualStale {
			t.Fatal("expected visualStale == true after in-tx rollback")
		}
		if tx.publishStage != publishStageNone {
			t.Fatalf("expected tx.publishStage == publishStageNone, got %v", tx.publishStage)
		}
	})
}

func TestVirtualScrollD4720R1ColdPrefixSeedsAndP1Cases(t *testing.T) {
	t.Run("DE1_CaseA_main_vs_escape_ignores_frame_n_minus_1_overlay_dropping_gk", func(t *testing.T) {
		oldOvGK := NewGlobalKey()
		step2 := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if step2.Get(vc) {
									panic("de1-caseA-main-vs-fail")
								}
								return Div().ID("de1-caseA-vs-row")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element {
						return Div().GlobalKey(oldOvGK).ID("de1-caseA-main-fb").Style(vsBoxStyle(80, 20))
					},
				),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 30},
					Content: func(cx *Cx) Element {
						if !step2.Get(cx) {
							return Div().GlobalKey(oldOvGK).ID("de1-caseA-ov-old")
						}
						return Div().ID("de1-caseA-ov-new")
					},
				}),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { step2.Set(true) })
		if _, err := hc.Inspect("de1-caseA-main-fb"); err != nil {
			t.Fatalf("Case A: expected de1-caseA-main-fb mounted: %v", err)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Case A VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}
	})

	t.Run("DE1_CaseB_overlayA_vs_escape_ignores_unprocessed_overlayB_dropping_gk", func(t *testing.T) {
		oldOvBGK := NewGlobalKey()
		step2 := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 20,
									BuildItem: func(vc *VirtualScrollContext, _ int) Element {
										if step2.Get(vc) {
											panic("de1-caseB-ovA-vs-fail")
										}
										return Div().ID("de1-caseB-ovA-row")
									},
								}).Style(vsBoxStyle(80, 20))
							},
							func(_ error, _ func()) Element {
								return Div().GlobalKey(oldOvBGK).ID("de1-caseB-ovA-fb").Style(vsBoxStyle(80, 20))
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 36},
					Content: func(cx *Cx) Element {
						if !step2.Get(cx) {
							return Div().GlobalKey(oldOvBGK).ID("de1-caseB-ovB-old")
						}
						return Div().ID("de1-caseB-ovB-new")
					},
				}),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { step2.Set(true) })
		if _, err := hc.Inspect("de1-caseB-ovA-fb"); err != nil {
			t.Fatalf("Case B: expected de1-caseB-ovA-fb mounted: %v", err)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Case B VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}
	})

	t.Run("DE1_CaseC_main_earlier_vs_escape_ignores_later_clean_sibling_vs_like_cold_oracle", func(t *testing.T) {
		gkLater := NewGlobalKey()
		boomVS1 := NewState(false)
		var eb1Err, eb2Err error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if boomVS1.Get(vc) {
									panic("de1-caseC-vs1-fail")
								}
								return Div().ID("de1-caseC-vs1-row")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element {
						// Claims gkLater owned by later CLEAN sibling VS_2.
						// Cold Oracle has not materialized VS_2 yet when EB_1 recovers, so EB_1
						// MUST succeed and VS_2's outer EB_2 fails during final scan!
						return Div().GlobalKey(gkLater).ID("de1-caseC-eb1-fb").Style(vsBoxStyle(80, 20))
					},
				).OnError(func(err error) { eb1Err = err }),
				ErrorBoundary(
					func(*Cx) Element {
						// Clean sibling VS_2 (reads NO state -> clean in Hot Frame 2, fresh in Cold Oracle).
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(*VirtualScrollContext, int) Element {
								return Div().GlobalKey(gkLater).ID("de1-caseC-vs2-row")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element {
						return Div().ID("de1-caseC-eb2-fb").Style(vsBoxStyle(80, 20))
					},
				).OnError(func(err error) { eb2Err = err }),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { boomVS1.Set(true) })
		if eb1Err == nil || !strings.Contains(eb1Err.Error(), "de1-caseC-vs1-fail") {
			t.Fatalf("Case C: expected EB_1 to catch vs1 fail, got %v", eb1Err)
		}
		if !errors.Is(eb2Err, errDuplicateGlobalKey) {
			t.Fatalf("Case C: expected later clean VS_2 boundary to catch errDuplicateGlobalKey, got %v", eb2Err)
		}
		if _, err := hc.Inspect("de1-caseC-eb1-fb"); err != nil {
			t.Fatalf("Case C: expected de1-caseC-eb1-fb mounted: %v", err)
		}
		if _, err := hc.Inspect("de1-caseC-eb2-fb"); err != nil {
			t.Fatalf("Case C: expected de1-caseC-eb2-fb mounted: %v", err)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Case C VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}
	})

	t.Run("Opus_P1C_overlay_clean_vs_prefix_matches_cold_rebuild", func(t *testing.T) {
		gkPrefix := NewGlobalKey()
		gkNestedOuter := NewGlobalKey()
		boomVS2 := NewState(false)
		relayoutShort := NewState[float32](80)
		var ovOuterErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Column(
								// 1. Completely clean sibling subtree containing VS_1 (pruned by shouldDescend -> publishLiveVirtualRowsInOverlayDFS).
								Div(
									VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(*VirtualScrollContext, int) Element {
											return Div().GlobalKey(gkPrefix).ID("ov-p1c-clean-vs1-row")
										},
									}).Style(vsBoxStyle(80, 20)),
								),
								// 2. Clean outer VS hosting dirty nested inner VS (visitVirtualScrollContainerDFS clean publish + short-circuit publish).
								VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 30,
									BuildItem: func(*VirtualScrollContext, int) Element {
										return Column(
											Div().GlobalKey(gkNestedOuter).ID("ov-p1c-nested-outer-row").Style(vsBoxStyle(80, 10)),
											Func(func(cx *Cx) Element {
												return Div(
													VirtualScroll(VirtualScrollSpec{
														Axis:       ScrollAxisVertical,
														ItemCount:  1,
														ItemExtent: 10,
														BuildItem: func(vc *VirtualScrollContext, _ int) Element {
															if boomVS2.Get(vc) {
																panic("ov-p1c-nested-inner-fail")
															}
															return Div().ID("ov-p1c-inner-row")
														},
													}).Style(vsBoxStyle(80, 10)),
												).Style(NewStyle().Width(relayoutShort.Get(cx)).Height(14).Build())
											}),
										)
									},
								}).Style(vsBoxStyle(80, 30)),
							)
						},
						func(_ error, _ func()) Element { return Div().ID("ov-p1c-outer-fb") },
					).OnError(func(err error) { ovOuterErr = err })
				},
			}),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: inner VS panics -> outer EB catches it cleanly (also hits clean outer VS publish in Overlay).
		hc.Run(func(any) {
			hc.app.Batch(func() {
				relayoutShort.Set(90)
				boomVS2.Set(true)
			})
		})
		if ovOuterErr == nil || !strings.Contains(ovOuterErr.Error(), "ov-p1c-nested-inner-fail") {
			t.Fatalf("expected ovOuterErr to catch ov-p1c-nested-inner-fail, got %v", ovOuterErr)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Opus P1-C Overlay prefix VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}

		// Second sub-case: Overlay clean prefix sibling VS_1(gkPrefix) vs dirty VS_2 failing into EB_2
		// whose fallback tries to reuse gkPrefix -> MUST collide with VS_1's gkPrefix just like Cold Oracle!
		gkCleanSib := NewGlobalKey()
		boomSib2 := NewState(false)
		var topErr error
		hcSib := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Column(
								EditableText(EditableTextSpec{State: NewTextFieldState("seed-ts")}).Style(vsBoxStyle(40, 14)),
								Div(
									VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(*VirtualScrollContext, int) Element {
											return Div().GlobalKey(gkCleanSib).ID("ov-sib-vs1-gk")
										},
									}).Style(vsBoxStyle(80, 20)),
								),
								ErrorBoundary(
									func(*Cx) Element {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 20,
											BuildItem: func(vc *VirtualScrollContext, _ int) Element {
												if boomSib2.Get(vc) {
													panic("ov-sib-vs2-fail")
												}
												return Div().ID("ov-sib-vs2-row")
											},
										}).Style(vsBoxStyle(80, 20))
									},
									func(_ error, _ func()) Element {
										return Div().GlobalKey(gkCleanSib).ID("ov-sib-eb2-dup-fb")
									},
								),
							)
						},
						func(_ error, _ func()) Element { return Div().ID("ov-sib-top-fb") },
					).OnError(func(err error) { topErr = err })
				},
			}),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcSib.Close()

		hcSib.Run(func(any) { boomSib2.Set(true) })
		if !errors.Is(topErr, errDuplicateGlobalKey) {
			t.Fatalf("expected clean Overlay VS_1 prefix gkCleanSib to reject EB_2 fallback with errDuplicateGlobalKey, got %v", topErr)
		}
		if _, err := hcSib.Inspect("ov-sib-top-fb"); err != nil {
			t.Fatalf("expected ov-sib-top-fb mounted: %v", err)
		}
		if hcSib.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Opus P1-C Overlay sibling prefix VerifyIncremental failed: %v", hcSib.win.pipeline.lastVerifyErr)
		}
	})

	t.Run("P1_1_scanMainLayerForOverlaySeed_arbitrates_main_only_and_keeps_deferredHandleAuditNeeded", func(t *testing.T) {
		rDup := NewRef()
		oldOvGK := NewGlobalKey()
		step2 := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return Div().Ref(rDup).ID("p1-1-vs1-owner")
					},
				}).Style(vsBoxStyle(80, 20)),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if step2.Get(vc) {
									return Div().Ref(rDup).ID("p1-1-vs2-dup")
								}
								return Div().ID("p1-1-vs2-clean")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element {
						// Reuses oldOvGK that Overlay drops in Frame 2!
						return Div().GlobalKey(oldOvGK).ID("p1-1-eb-outer-fb").Style(vsBoxStyle(80, 20))
					},
				),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 44},
					Content: func(cx *Cx) Element {
						if !step2.Get(cx) {
							return Div().GlobalKey(oldOvGK).ID("p1-1-ov-old")
						}
						return Div().ID("p1-1-ov-new")
					},
				}),
			),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { step2.Set(true) })
		if _, err := hc.Inspect("p1-1-eb-outer-fb"); err != nil {
			t.Fatalf("P1-1: expected p1-1-eb-outer-fb mounted without seeing Frame N-1 Overlay oldOvGK: %v", err)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("P1-1 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}

		// Direct invariant check: conflict-free validateMainDomainUniqueHandles MUST NOT clear deferredHandleAuditNeeded.
		st := &presentRestartState{deferredHandleAuditNeeded: true}
		if hc.win.pipeline.validateMainDomainUniqueHandles(st) {
			t.Fatal("expected clean tree validateMainDomainUniqueHandles == false")
		}
		if !st.deferredHandleAuditNeeded {
			t.Fatal("validateMainDomainUniqueHandles must NOT clear deferredHandleAuditNeeded when conflict-free")
		}
	})

	t.Run("P1_3_multi_level_cascade_retains_visited_auditGKs_tombstones", func(t *testing.T) {
		buildTree := func(trip *State[bool]) Element {
			rDup := NewRef()
			gkSib := NewGlobalKey()
			return Column(
				Div().Ref(rDup).ID("p1-3-main-ref-owner"),
				ErrorBoundary(
					func(*Cx) Element {
						return Column(
							Div().GlobalKey(gkSib).ID("p1-3-sib-gk"),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											if trip.Get(vc) {
												return Div().Ref(rDup).ID("p1-3-vs-dup-ref")
											}
											return Div().ID("p1-3-vs-clean")
										},
									}).Style(vsBoxStyle(80, 20))
								},
								func(_ error, _ func()) Element {
									panic("p1-3-inner-fb-boom")
								},
							),
						)
					},
					func(_ error, _ func()) Element {
						// Must hit errDuplicateGlobalKey against visited sibling Div(gkSib)!
						return Div().GlobalKey(gkSib).ID("p1-3-outer-fb-illegal-gk")
					},
				),
			)
		}

		// Hot incremental path: Frame 1 clean -> Frame 2 triggers duplicate Ref in VS ->
		// EB_inner fallback panics -> cascades to EB_outer whose fallback tries to reuse
		// visited sibling gkSib -> must fail with errDuplicateGlobalKey and propagate out.
		hotTrip := NewState(false)
		hcHot := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 buildTree(hotTrip),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcHot.Close()

		var hotPanic any
		func() {
			defer func() { hotPanic = recover() }()
			hcHot.Run(func(any) { hotTrip.Set(true) })
		}()
		hotErr, ok := hotPanic.(error)
		if !ok || !errors.Is(hotErr, errDuplicateGlobalKey) {
			t.Fatalf("P1-3 Hot: expected EB_outer fallback to hit errDuplicateGlobalKey, got %v", hotPanic)
		}

		// Cold Oracle equivalent: single cold frame with trip=true must likewise fail with errDuplicateGlobalKey.
		coldTrip := NewState(true)
		var coldPanic any
		func() {
			defer func() { coldPanic = recover() }()
			hcCold := newHeadlessCore(corebridge.HeadlessConfig{
				Root:                 buildTree(coldTrip),
				Width:                120,
				Height:               80,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			defer hcCold.Close()
		}()
		coldErr, ok := coldPanic.(error)
		if !ok || !errors.Is(coldErr, errDuplicateGlobalKey) {
			t.Fatalf("P1-3 Cold Oracle: expected errDuplicateGlobalKey, got %v", coldPanic)
		}
	})

	t.Run("P2_1_clean_outer_vs_not_recorded_as_truncated_when_nested_inner_vs_truncates", func(t *testing.T) {
		tick := NewState(0)
		// 256 dirty sibling VS containers fill the per-pass budget on Frame 2,
		// followed by a CLEAN outer VS hosting a DIRTY nested inner VS.
		sibs := make([]Element, 257)
		for i := range 256 {
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 2,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = tick.Get(vc)
					return Div()
				},
			}).Style(vsBoxStyle(20, 2))
		}
		sibs[256] = VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 10,
			BuildItem: func(*VirtualScrollContext, int) Element {
				// Clean outer VS row: reads NO state!
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						_ = tick.Get(vc)
						return Div().ID("p2-1-nested-inner-row")
					},
				}).ID("p2-1-dirty-inner-vs").Style(vsBoxStyle(20, 4))
			},
		}).ID("p2-1-clean-outer-vs").Style(vsBoxStyle(20, 10))

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Column(sibs...),
			Width:                40,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: settle #257 outer+inner first so outer is mounted and clean.
		hc.Frame()
		// Frame 3: bump tick so the 256 siblings + dirty-inner-vs are dirty, while clean-outer-vs itself is CLEAN!
		hc.Run(func(any) { tick.Set(1) })
		tr := hc.liveTree()
		outerID, _ := tr.lookupByID("p2-1-clean-outer-vs")
		innerID, _ := tr.lookupByID("p2-1-dirty-inner-vs")
		trunc := hc.win.pipeline.lastTruncatedVSIDs
		if _, hasOuter := trunc[outerID]; hasOuter {
			t.Fatalf("P2-1: clean outer VS (%d) must NOT be recorded in lastTruncatedVSIDs", outerID)
		}
		if _, hasInner := trunc[innerID]; !hasInner {
			t.Fatalf("P2-1: dirty nested inner VS (%d) MUST be recorded in lastTruncatedVSIDs, got %v", innerID, trunc)
		}
	})
}
