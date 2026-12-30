package core

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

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
	vs257ID, err := hc.liveTree().lookupByID("vs-257-trunc")
	if err != nil {
		t.Fatalf("lookup vs-257-trunc: %v", err)
	}
	vs257Node := hc.liveTree().arena.resolve(vs257ID)
	if vs257Node.dirty&dirtyPostLayout == 0 || !vs257Node.virtualCold().diagSig.nestBudgetExceeded {
		t.Fatalf("expected #257 truncated on Frame 1 with dirtyPostLayout & nestBudgetExceeded, got dirty=0x%x diag=%+v",
			vs257Node.dirty, vs257Node.virtualCold().diagSig)
	}
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("Oracle truncation barrier failed on Frame 1: %v", hc.win.pipeline.lastVerifyErr)
	}

	// Frame 2 converges #257 automatically (because Frame 1 preserved dirtyPostLayout)
	// while keeping strict Oracle verification.
	hc.Frame()
	if buildCalls257 == 0 || extCalls257 == 0 || keyCalls257 == 0 {
		t.Fatalf("expected #257 to converge on Frame 2, got ext=%d key=%d build=%d",
			extCalls257, keyCalls257, buildCalls257)
	}
	if vs257Node.dirty&dirtyPostLayout != 0 {
		t.Fatalf("expected #257 dirtyPostLayout cleared after Frame 2 convergence, got 0x%x", vs257Node.dirty)
	}
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("Oracle verification failed on Frame 2 convergence: %v", hc.win.pipeline.lastVerifyErr)
	}

	// B-P1-7: Explicit hc.VerifyIncremental() and idle Oracle check pass nil mainTruncatedIDs
	// (zero stale cross-frame skip state!), and still catch outside-node mutations!
	outID, _ := hc.liveTree().lookupByID("outside-strict-node")
	outNode := hc.liveTree().arena.resolve(outID)
	outNode.opacity = 0.5
	if idleErr := hc.VerifyIncremental(); idleErr == nil || !strings.Contains(idleErr.Error(), "opacity") {
		t.Fatalf("B-P1-7: explicit VerifyIncremental after truncated Frame 1 must catch outside opacity mismatch, got %v", idleErr)
	}
	outNode.opacity = 1
	hc.win.pipeline.runIdleOracleCheck()
	if hc.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("B-P1-7: runIdleOracleCheck failed on clean converged tree: %v", hc.win.pipeline.lastVerifyErr)
	}

	// Negative checks on explicit per-frame compareTreesAndScenesWithTruncated:
	hcRef := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 makeRoot(false),
		Width:                40,
		Height:               1200,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcRef.Close()
	hcRef.Frame()

	mainPipe := hc.win.pipeline
	refPipe := hcRef.win.pipeline
	refVSID, _ := hcRef.liveTree().lookupByID("vs-257-trunc")
	refVS := hcRef.liveTree().arena.resolve(refVSID)
	mainTrunc := map[NodeID]struct{}{vs257ID: {}}
	refTrunc := map[NodeID]struct{}{refVSID: {}}

	// 1. Main-only truncation (ref NOT truncated) MUST be rejected!
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, nil); cmpErr == nil || !strings.Contains(cmpErr.Error(), "main-only truncated") {
		t.Fatalf("B-P1-7: main-only truncation must be rejected, got %v", cmpErr)
	}

	// 2. Truncated VS host's own bounds/style/spec/handles MUST still be checked!
	savedBounds := refVS.bounds
	refVS.bounds.Width += 5
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil || !strings.Contains(cmpErr.Error(), "geometry") {
		t.Fatalf("B-P1-7: truncated VS host bounds corruption must be caught, got %v", cmpErr)
	}
	refVS.bounds = savedBounds

	savedItemCount := refVS.virtualCold().itemCount
	refVS.virtualCold().itemCount = 999
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil || !strings.Contains(cmpErr.Error(), "spec mismatch") {
		t.Fatalf("B-P1-7: truncated VS host spec corruption must be caught, got %v", cmpErr)
	}
	refVS.virtualCold().itemCount = savedItemCount

	savedExplicitID := refVS.cold.explicitID
	refVS.cold.explicitID = "corrupted-id"
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil {
		t.Fatal("B-P1-7: truncated VS host identity/explicitID corruption must be caught")
	}
	refVS.cold.explicitID = savedExplicitID

	savedDeclStyle := refVS.declaredStyle
	refVS.declaredStyle = NewStyle().Width(20).Height(4).Background(ColorAccent).Build()
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil {
		t.Fatal("B-P1-7: truncated VS host style corruption must be caught")
	}
	refVS.declaredStyle = savedDeclStyle

	savedCtrl := refVS.scrollCold().controller
	refVS.scrollCold().controller = NewScrollController()
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil || !strings.Contains(cmpErr.Error(), "ScrollController") {
		t.Fatalf("B-P1-7: truncated VS host ScrollController mismatch must be caught, got %v", cmpErr)
	}
	refVS.scrollCold().controller = savedCtrl

	// 3. Outside node opacity mismatch MUST still fail comparison!
	refOutID, _ := hcRef.liveTree().lookupByID("outside-strict-node")
	refOut := hcRef.liveTree().arena.resolve(refOutID)
	refOut.opacity = 0.25
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr == nil || !strings.Contains(cmpErr.Error(), "opacity") {
		t.Fatalf("expected Oracle barrier to still catch outside-node opacity mismatch, got %v", cmpErr)
	}
	refOut.opacity = 1

	// 4. Children inside truncated VS skipped cleanly when BOTH truncated!
	savedChildren := refVS.children
	refVS.children = nil
	defer func() { refVS.children = savedChildren }()
	if cmpErr := compareTreesAndScenesWithTruncated(mainPipe, refPipe, nil, true, mainTrunc, refTrunc); cmpErr != nil {
		t.Fatalf("expected Oracle barrier to skip truncated VS subtree mismatch, got %v", cmpErr)
	}

	// 5. B-P1-7: depth-16 symmetric tree MUST NOT disable tree-wide Oracle verification!
	var buildDepth func(d int) Element
	buildDepth = func(d int) Element {
		if d >= maxVirtualScrollNestDepth {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem:  func(*VirtualScrollContext, int) Element { return Div().ID("depth16-leaf") },
			}).ID("depth16-host").Style(vsBoxStyle(20, 4))
		}
		return VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 4,
			BuildItem:  func(*VirtualScrollContext, int) Element { return buildDepth(d + 1) },
		}).Style(vsBoxStyle(20, 4))
	}
	hcD16 := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Column(buildDepth(0), Div().ID("depth16-outside").Style(vsBoxStyle(20, 4))),
		Width:                40,
		Height:               60,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcD16.Close()
	if hcD16.win.pipeline.lastVerifyErr != nil {
		t.Fatalf("B-P1-7 depth-16 symmetric Oracle failed: %v", hcD16.win.pipeline.lastVerifyErr)
	}
	// Mutate tree-wide virtualScrollCount to prove depth-16 did NOT short-circuit global aggregate checks.
	hcD16.liveTree().virtualScrollCount++
	if aggErr := hcD16.VerifyIncremental(); aggErr == nil || !strings.Contains(aggErr.Error(), "virtualScrollCount") {
		t.Fatalf("B-P1-7: depth-16 tree must NOT skip global virtualScrollCount check, got %v", aggErr)
	}
	hcD16.liveTree().virtualScrollCount--

	// 6. Overlay-hosted truncated VS barrier: ancestor overlay skips propagated ovDirtyPostLayout cleanly.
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
		// Sub-case 1 (B-P1-8 hardened): Outer VS is genuinely CLEAN (no dirty Func in its row!)
		// so visitVirtualScrollContainerDFS takes the clean-skip publish hook before descending
		// into the dirty nested inner VS whose EB fallback tries to reuse gkNestedOuter!
		gkNestedOuter := NewGlobalKey()
		boomInner := NewState(false)
		var outerRowErr, topOuterErr error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 30,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Column(
										Div().GlobalKey(gkNestedOuter).ID("ov-p1c-nested-outer-row").Style(vsBoxStyle(80, 10)),
										ErrorBoundary(
											func(*Cx) Element {
												return VirtualScroll(VirtualScrollSpec{
													Axis:       ScrollAxisVertical,
													ItemCount:  1,
													ItemExtent: 10,
													BuildItem: func(vc *VirtualScrollContext, _ int) Element {
														if boomInner.Get(vc) {
															panic("ov-p1c-nested-inner-fail")
														}
														return Div().ID("ov-p1c-inner-row")
													},
												}).Style(vsBoxStyle(80, 10))
											},
											func(_ error, _ func()) Element {
												// Reuses gkNestedOuter from clean outer VS row -> MUST collide with outer VS row!
												return Div().GlobalKey(gkNestedOuter).ID("ov-p1c-inner-dup-fb")
											},
										).OnError(func(err error) { outerRowErr = err }),
									)
								},
							}).ID("ov-p1c-clean-outer-vs").Style(vsBoxStyle(80, 30))
						},
						func(_ error, _ func()) Element { return Div().ID("ov-p1c-outer-fb") },
					).OnError(func(err error) { topOuterErr = err })
				},
			}),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 2: only nested inner VS is dirty; outer VS is clean -> visitVirtualScrollContainerDFS
		// publishes outer row's gkNestedOuter before descending, rejecting inner EB fallback!
		hc.Run(func(any) { boomInner.Set(true) })
		if outerRowErr == nil || !strings.Contains(outerRowErr.Error(), "ov-p1c-nested-inner-fail") {
			t.Fatalf("expected inner EB to see ov-p1c-nested-inner-fail, got %v", outerRowErr)
		}
		if !errors.Is(topOuterErr, errDuplicateGlobalKey) {
			t.Fatalf("expected clean outer VS prefix gkNestedOuter to reject inner fallback with errDuplicateGlobalKey, got %v", topOuterErr)
		}
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("Opus P1-C Overlay clean nested prefix VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}

		// Sub-case 2 (B-P1-8 hardened): Wrap clean VS_1 in its OWN ErrorBoundary (eb1) and assert
		// EB_2's fallback hits errDuplicateGlobalKey against VS_1's published prefix WITHOUT tripping eb1!
		gkCleanSib := NewGlobalKey()
		boomSib2 := NewState(false)
		var eb1Err, eb2Err, topErr error
		hcSib := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return Column(
								EditableText(EditableTextSpec{State: NewTextFieldState("seed-ts")}).Style(vsBoxStyle(40, 14)),
								ErrorBoundary(
									func(*Cx) Element {
										return Div(
											VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(*VirtualScrollContext, int) Element {
													return Div().GlobalKey(gkCleanSib).ID("ov-sib-vs1-gk")
												},
											}).Style(vsBoxStyle(80, 20)),
										)
									},
									func(_ error, _ func()) Element { return Div().ID("ov-sib-eb1-fb-must-not-run") },
								).OnError(func(err error) { eb1Err = err }),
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
								).OnError(func(err error) { eb2Err = err }),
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
		if eb1Err != nil {
			t.Fatalf("clean prefix VS_1 boundary must NOT trip, got %v", eb1Err)
		}
		if eb2Err == nil || !strings.Contains(eb2Err.Error(), "ov-sib-vs2-fail") {
			t.Fatalf("expected EB_2 to see ov-sib-vs2-fail first, got %v", eb2Err)
		}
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
		for _, nDirtySibs := range []int{255, 256, 257} {
			t.Run("dirty_sibs_"+strconv.Itoa(nDirtySibs), func(t *testing.T) {
				tick := NewState(0)
				sibs := make([]Element, nDirtySibs+1)
				for i := range nDirtySibs {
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
				sibs[nDirtySibs] = VirtualScroll(VirtualScrollSpec{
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
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("P2-1(%d) initial VerifyIncremental failed: %v", nDirtySibs, hc.win.pipeline.lastVerifyErr)
				}

				// Settle initial truncation so clean outer VS and dirty inner VS are both mounted and clean.
				hc.Frame()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("P2-1(%d) settle VerifyIncremental failed: %v", nDirtySibs, hc.win.pipeline.lastVerifyErr)
				}
				hc.Frame()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("P2-1(%d) settle-2 VerifyIncremental failed: %v", nDirtySibs, hc.win.pipeline.lastVerifyErr)
				}

				// Bump tick: 255 fits budget (total 256); 256 exhausts budget before dirty-inner-vs;
				// 257 sets pass.budgetTruncated=true at #257 so clean-outer-vs genuinely enters
				// handleVirtualScrollBudgetTruncated.
				hc.Run(func(any) { tick.Set(1) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("P2-1(%d) hot tick VerifyIncremental failed: %v", nDirtySibs, hc.win.pipeline.lastVerifyErr)
				}
				tr := hc.liveTree()
				outerID, _ := tr.lookupByID("p2-1-clean-outer-vs")
				innerID, _ := tr.lookupByID("p2-1-dirty-inner-vs")
				outerNode := tr.arena.resolve(outerID)
				innerNode := tr.arena.resolve(innerID)
				if outerNode.virtualCold().diagSig.nestBudgetExceeded || outerNode.dirty&dirtyPostLayout != 0 {
					t.Fatalf("P2-1(%d): clean outer VS must NOT be marked truncated/dirty, got diag=%+v dirty=0x%x",
						nDirtySibs, outerNode.virtualCold().diagSig, outerNode.dirty)
				}
				wantInnerTrunc := nDirtySibs >= 256
				gotInnerTrunc := innerNode.virtualCold().diagSig.nestBudgetExceeded && innerNode.dirty&dirtyPostLayout != 0
				if gotInnerTrunc != wantInnerTrunc {
					t.Fatalf("P2-1(%d): dirty inner VS truncated=%v, want %v (diag=%+v dirty=0x%x)",
						nDirtySibs, gotInnerTrunc, wantInnerTrunc, innerNode.virtualCold().diagSig, innerNode.dirty)
				}
				if nDirtySibs == 257 {
					// Directly verify st.truncatedVSIDs via handleVirtualScrollBudgetTruncated.
					stCheck := &presentRestartState{}
					passCheck := &vsDFSPassState{scale: 1, budgetTruncated: true}
					hc.win.pipeline.handleVirtualScrollBudgetTruncated(stCheck, nil, passCheck, outerNode, 0)
					if _, hasOuter := stCheck.truncatedVSIDs[outerID]; hasOuter {
						t.Fatalf("P2-1: clean outer VS (%d) must NOT be recorded in st.truncatedVSIDs", outerID)
					}
					if _, hasInner := stCheck.truncatedVSIDs[innerID]; !hasInner {
						t.Fatalf("P2-1: dirty nested inner VS (%d) MUST be recorded in st.truncatedVSIDs, got %v", innerID, stCheck.truncatedVSIDs)
					}
				}
			})
		}

		// Negative Oracle barrier test: main-only truncated VirtualScroll NOT covered by any
		// ancestor/self entry in refPaths MUST fail verification with "main-only truncated VirtualScroll".
		hcNeg := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem:  func(*VirtualScrollContext, int) Element { return Div().ID("neg-vs1-row") },
				}).ID("neg-vs1").Style(vsBoxStyle(40, 20)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem:  func(*VirtualScrollContext, int) Element { return Div().ID("neg-vs2-row") },
				}).ID("neg-vs2").Style(vsBoxStyle(40, 20)),
			),
			Width:                60,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcNeg.Close()
		trNeg := hcNeg.liveTree()
		vs1ID, _ := trNeg.lookupByID("neg-vs1")
		vs2ID, _ := trNeg.lookupByID("neg-vs2")
		errUncovered := compareTreesAndScenesWithTruncated(
			hcNeg.win.pipeline,
			hcNeg.win.pipeline,
			nil,
			true,
			map[NodeID]struct{}{vs2ID: {}},
			map[NodeID]struct{}{vs1ID: {}},
		)
		if errUncovered == nil || !strings.Contains(errUncovered.Error(), "main-only truncated VirtualScroll") {
			t.Fatalf("expected uncovered main-only truncated VirtualScroll error, got %v", errUncovered)
		}
		if errNilTree := checkMainTruncatedCoveredByRef(nil, map[NodeID]struct{}{vs2ID: {}}, nil); errNilTree != nil {
			t.Fatalf("expected nil error for nil mainTree, got %v", errNilTree)
		}
	})
}

func TestVirtualScrollD4720R2Closure(t *testing.T) {
	t.Run("B_P1_1_teardown_tombstone_prefix_matches_cold_oracle_all_4_cases", func(t *testing.T) {
		// Case 1: Main VS_1 Step 1 (Row 0 claimed GK_dup, Row 1 panics) + later clean sibling Main VS_2 (also holds GK_dup).
		// Both Hot and independent Cold must emit GK_dup tombstone on VS_1 Step 1 escape -> EB_outer fallback reusing GK_dup
		// MUST fail with errDuplicateGlobalKey and escalate to EB_top!
		runMainStep1LaterVS := func(hot bool) string {
			gkDup := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											tVal := trip.Get(vc)
											if idx == 0 {
												if tVal {
													return Div().GlobalKey(gkDup).ID("bp11-c1-r0-claimed")
												}
												return Div().ID("bp11-c1-r0-init")
											}
											if tVal {
												panic("bp11-c1-r1-step1-boom")
											}
											return Div().ID("bp11-c1-r1-init")
										},
									}).Style(vsBoxStyle(80, 40))
								},
								func(_ error, _ func()) Element {
									return Div().GlobalKey(gkDup).ID("bp11-c1-eb-outer-fb")
								},
							),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkDup).ID("bp11-c1-later-vs2-row")
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
					func(_ error, _ func()) Element { return Div().ID("bp11-c1-eb-top-fb") },
				),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-1 Case 1 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp11-c1-eb-top-fb"); err == nil {
				return "eb-top"
			}
			if _, err := hc.Inspect("bp11-c1-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			return "other"
		}
		if hot, cold := runMainStep1LaterVS(true), runMainStep1LaterVS(false); hot != "eb-top" || hot != cold {
			t.Fatalf("B-P1-1 Case 1 Hot vs Cold mismatch: hot=%q cold=%q want eb-top", hot, cold)
		}

		// Case 2: Main VS_1 Step 2 escape + later clean sibling Main VS_2 holding GK_dup.
		runMainStep2LaterVS := func(hot bool) string {
			gkDup := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											if idx == 0 {
												if trip.Get(vc) {
													return Div().GlobalKey(gkDup).ID("bp11-c2-r0-gk").Style(vsBoxStyle(60, 20))
												}
												return Div().ID("bp11-c2-r0-init").Style(vsBoxStyle(60, 20))
											}
											return Div().ID("bp11-c2-r1").Style(vsBoxStyle(60, 20)).Paint(PaintBindings{
												Background: NewComputed(func(rc ReadContext) Color {
													if trip.Get(rc) {
														panic("bp11-c2-r1-step2-boom")
													}
													return ColorSurface
												}),
											})
										},
									}).Style(vsBoxStyle(80, 40))
								},
								func(_ error, _ func()) Element {
									return Div().GlobalKey(gkDup).ID("bp11-c2-eb-outer-fb")
								},
							),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkDup).ID("bp11-c2-later-vs2-row")
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
					func(_ error, _ func()) Element { return Div().ID("bp11-c2-eb-top-fb") },
				),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-1 Case 2 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp11-c2-eb-top-fb"); err == nil {
				return "eb-top"
			}
			if _, err := hc.Inspect("bp11-c2-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			return "other"
		}
		if hot, cold := runMainStep2LaterVS(true), runMainStep2LaterVS(false); hot != "eb-top" || hot != cold {
			t.Fatalf("B-P1-1 Case 2 Hot vs Cold mismatch: hot=%q cold=%q want eb-top", hot, cold)
		}

		// Case 3: Main VS_1 Step 1 escape + unprocessed Overlay holding GK_dup in Frame 1 (and dropping it in Frame 2).
		runMainStep1UnprocessedOv := func(hot bool) string {
			gkDup := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  2,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, idx int) Element {
											tVal := trip.Get(vc)
											if idx == 0 {
												if tVal {
													return Div().GlobalKey(gkDup).ID("bp11-c3-r0-claimed")
												}
												return Div().ID("bp11-c3-r0-init")
											}
											if tVal {
												panic("bp11-c3-r1-step1-boom")
											}
											return Div().ID("bp11-c3-r1-init")
										},
									}).Style(vsBoxStyle(80, 40))
								},
								func(_ error, _ func()) Element {
									return Div().GlobalKey(gkDup).ID("bp11-c3-eb-outer-fb")
								},
							),
							Overlay(OverlaySpec{
								Position: &Point{X: 4, Y: 44},
								Content: func(cx *Cx) Element {
									if !trip.Get(cx) {
										return Div().GlobalKey(gkDup).ID("bp11-c3-ov-old")
									}
									return Div().ID("bp11-c3-ov-new")
								},
							}),
						)
					},
					func(_ error, _ func()) Element { return Div().ID("bp11-c3-eb-top-fb") },
				),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-1 Case 3 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp11-c3-eb-top-fb"); err == nil {
				return "eb-top"
			}
			if _, err := hc.Inspect("bp11-c3-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			return "other"
		}
		if hot, cold := runMainStep1UnprocessedOv(true), runMainStep1UnprocessedOv(false); hot != "eb-top" || hot != cold {
			t.Fatalf("B-P1-1 Case 3 Hot vs Cold mismatch: hot=%q cold=%q want eb-top", hot, cold)
		}

		// Case 4: Overlay A VS_1 Step 1 escape + unprocessed Overlay B holding GK_dup in Frame 1 (dropping in Frame 2).
		runOverlayAStep1UnprocessedOvB := func(hot bool) string {
			gkDup := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Column(
					Overlay(OverlaySpec{
						Position: &Point{X: 4, Y: 4},
						Content: func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  2,
												ItemExtent: 20,
												BuildItem: func(vc *VirtualScrollContext, idx int) Element {
													tVal := trip.Get(vc)
													if idx == 0 {
														if tVal {
															return Div().GlobalKey(gkDup).ID("bp11-c4-r0-claimed")
														}
														return Div().ID("bp11-c4-r0-init")
													}
													if tVal {
														panic("bp11-c4-r1-step1-boom")
													}
													return Div().ID("bp11-c4-r1-init")
												},
											}).Style(vsBoxStyle(80, 40))
										},
										func(_ error, _ func()) Element {
											return Div().GlobalKey(gkDup).ID("bp11-c4-eb-outer-fb")
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("bp11-c4-eb-top-fb") },
							)
						},
					}),
					Overlay(OverlaySpec{
						Position: &Point{X: 4, Y: 50},
						Content: func(cx *Cx) Element {
							if !trip.Get(cx) {
								return Div().GlobalKey(gkDup).ID("bp11-c4-ovB-old")
							}
							return Div().ID("bp11-c4-ovB-new")
						},
					}),
				),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-1 Case 4 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp11-c4-eb-top-fb"); err == nil {
				return "eb-top"
			}
			if _, err := hc.Inspect("bp11-c4-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			return "other"
		}
		if hot, cold := runOverlayAStep1UnprocessedOvB(true), runOverlayAStep1UnprocessedOvB(false); hot != "eb-top" || hot != cold {
			t.Fatalf("B-P1-1 Case 4 Hot vs Cold mismatch: hot=%q cold=%q want eb-top", hot, cold)
		}

		// Case 5 (prefix live-owner preservation): prefixHasOtherGlobalKeyOwner uses the exact
		// same domain-parameterized tree prefix as seedDomainPrefixMaps (never s.frameGKs shortcuts).
		gkMainKeep := NewGlobalKey()
		gkMainVSKeep := NewGlobalKey()
		gkUpOvShell := NewGlobalKey()
		gkUpOvVS := NewGlobalKey()
		gkUnreadyOv := NewGlobalKey()
		gkOvShellKeep := NewGlobalKey()
		gkOvPrevVSKeep := NewGlobalKey()
		gkUnmounted := NewGlobalKey()
		gkCurOvLaterVS := NewGlobalKey()
		hcKeep := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().GlobalKey(gkMainKeep).ID("bp11-keep-main"),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return Div().GlobalKey(gkMainVSKeep).ID("bp11-keep-main-vs-row")
					},
				}).Style(vsBoxStyle(80, 20)),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Column(
							Div().GlobalKey(gkUpOvShell).ID("bp11-keep-up-ov-shell"),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkUpOvVS).ID("bp11-keep-up-ov-vs-row")
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 28},
					Content: func(*Cx) Element {
						return Div().GlobalKey(gkUnreadyOv).ID("bp11-keep-unready-ov-shell")
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 52},
					Content: func(*Cx) Element {
						return Column(
							Div().GlobalKey(gkOvShellKeep).ID("bp11-keep-ov-shell"),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkOvPrevVSKeep).ID("bp11-keep-ov-prev-vs-row")
								},
							}).Style(vsBoxStyle(80, 20)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkUnmounted).ID("bp11-keep-ov-cur-vs-row")
								},
							}).ID("bp11-keep-cur-vs").Style(vsBoxStyle(80, 20)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().GlobalKey(gkCurOvLaterVS).ID("bp11-keep-ov-later-vs-row")
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
				}),
			),
			Width:                120,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcKeep.Close()
		trK := hcKeep.liveTree()
		upShellID, _ := trK.lookupByID("bp11-keep-up-ov-shell")
		unreadyShellID, _ := trK.lookupByID("bp11-keep-unready-ov-shell")
		curVSID, _ := trK.lookupByID("bp11-keep-cur-vs")
		curRowID, _ := trK.lookupByID("bp11-keep-ov-cur-vs-row")
		laterRowID, _ := trK.lookupByID("bp11-keep-ov-later-vs-row")
		curVSNode := trK.arena.resolve(curVSID)
		upOvID := enclosingOverlay(trK.arena.resolve(upShellID)).id
		unreadyOvID := enclosingOverlay(trK.arena.resolve(unreadyShellID)).id
		curOvID := enclosingOverlay(curVSNode).id
		excl := map[NodeID]struct{}{curRowID: {}}
		sKeep := &overlayScratch{}
		sKeep.ensureMaps()
		sKeep.placedOrder = []NodeID{upOvID, unreadyOvID, curOvID}
		sKeep.placedReady[upOvID] = struct{}{}
		// Deliberately seed sKeep.frameGKs with unready/later entries to prove frameGKs is never consulted!
		sKeep.frameGKs[gkCurOvLaterVS] = laterRowID
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkMainKeep, excl) {
			t.Fatal("expected Main shell prefix owner to return true")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkMainVSKeep, excl) {
			t.Fatal("expected Main VS prefix owner to return true")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkUpOvShell, excl) {
			t.Fatal("expected ready upstream Overlay shell prefix owner to return true")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkUpOvVS, excl) {
			t.Fatal("expected ready upstream Overlay VS prefix owner to return true")
		}
		if prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkUnreadyOv, excl) {
			t.Fatal("unready Overlay in placedOrder must NOT be seen as prefix owner")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkOvShellKeep, excl) {
			t.Fatal("expected current Overlay shell prefix owner to return true")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkOvPrevVSKeep, excl) {
			t.Fatal("expected preceding current-Overlay VS prefix owner to return true")
		}
		if prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkCurOvLaterVS, excl) {
			t.Fatal("later VS in unready current Overlay must NOT be seen even if present in s.frameGKs")
		}
		if prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkUnmounted, excl) {
			t.Fatal("excluded unmounted node must return false")
		}
		if !prefixHasOtherGlobalKeyOwner(trK, nil, curVSNode, gkMainKeep, excl) {
			t.Fatal("expected Main non-deferred shell owner (s==nil) to return true")
		}
		if prefixHasOtherGlobalKeyOwner(nil, sKeep, curVSNode, gkMainKeep, excl) {
			t.Fatal("nil tree must return false")
		}
		// Once curOvID is marked ready, full curOv layer (including later VS) becomes visible!
		sKeep.placedReady[curOvID] = struct{}{}
		if !prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, gkCurOvLaterVS, excl) {
			t.Fatal("ready current Overlay must see full layer including later VS")
		}
		// Dead/unknown key must return false.
		if prefixHasOtherGlobalKeyOwner(trK, sKeep, curVSNode, NewGlobalKey(), excl) {
			t.Fatal("absent GlobalKey must return false")
		}
	})

	t.Run("B_P1_2_step1_immediate_panic_does_not_tombstone_previous_frame_oldRoots", func(t *testing.T) {
		runCase := func(hot bool) string {
			gk0 := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 20,
									BuildItem: func(vc *VirtualScrollContext, _ int) Element {
										if trip.Get(vc) {
											panic("bp12-immediate-step1-boom")
										}
										return Div().GlobalKey(gk0).ID("bp12-old-row0")
									},
								}).Style(vsBoxStyle(80, 20))
							},
							func(_ error, _ func()) Element {
								// Reuses GK_0 from Frame 1 oldRoots (never claimed in Frame 2!).
								return Div().GlobalKey(gk0).ID("bp12-eb-outer-fb")
							},
						)
					},
					func(_ error, _ func()) Element { return Div().ID("bp12-eb-top-fb") },
				),
				Width:                120,
				Height:               60,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-2 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp12-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			if _, err := hc.Inspect("bp12-eb-top-fb"); err == nil {
				return "eb-top"
			}
			return "other"
		}
		if hot, cold := runCase(true), runCase(false); hot != "eb-outer" || hot != cold {
			t.Fatalf("B-P1-2 Hot vs Cold mismatch: hot=%q cold=%q want eb-outer", hot, cold)
		}
	})

	t.Run("B_P1_3_nested_overlay_host_own_globalKey_preserved_in_outer_overlay_publish", func(t *testing.T) {
		runCase := func(hot bool) (string, error) {
			gkOv := NewGlobalKey()
			trip := NewState(!hot)
			var topErr error
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									GlobalKeyed(gkOv, Overlay(OverlaySpec{
										Position: &Point{X: 40, Y: 4},
										Content:  func(*Cx) Element { return Div().ID("bp13-nested-ov-content") },
									})),
									ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if trip.Get(vc) {
														panic("bp13-vs2-boom")
													}
													return Div().ID("bp13-vs2-row")
												},
											}).Style(vsBoxStyle(80, 20))
										},
										func(_ error, _ func()) Element {
											// Reuses GK_ov held by nested Overlay host inside OV_outer -> MUST hit errDuplicateGlobalKey!
											return Div().GlobalKey(gkOv).ID("bp13-eb1-illegal-fb")
										},
									),
								)
							},
							func(_ error, _ func()) Element { return Div().ID("bp13-eb-top-fb") },
						).OnError(func(err error) { topErr = err })
					},
				}),
				Width:                120,
				Height:               80,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-3 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp13-eb-top-fb"); err == nil {
				return "eb-top", topErr
			}
			if _, err := hc.Inspect("bp13-eb1-illegal-fb"); err == nil {
				return "eb1", topErr
			}
			return "other", topErr
		}
		hotRes, hotErr := runCase(true)
		coldRes, coldErr := runCase(false)
		if hotRes != "eb-top" || hotRes != coldRes || !errors.Is(hotErr, errDuplicateGlobalKey) || !errors.Is(coldErr, errDuplicateGlobalKey) {
			t.Fatalf("B-P1-3 Hot vs Cold mismatch: hot=(%q,%v) cold=(%q,%v)", hotRes, hotErr, coldRes, coldErr)
		}
	})

	t.Run("B_P1_4_overlay_round1_recovery_uses_domain_prefix_without_leaking_later_vs2", func(t *testing.T) {
		// Hot path: Frame 1 mounts VS_1 placeholder + VS_2(Ref(r2)). Frame 2 mounts VS_inner
		// in Round 0 (while VS_2 also publishes Ref(r2) into s.frameRefs) and defers unbound
		// ctrlInner.ScrollToY(200) to Round 1, where VS_inner panics and escapes to EB_1.
		// Cold path: independent single-frame build where VS_inner panics immediately on Frame 1.
		runCase := func(hot bool) string {
			ctrlInner := NewScrollController()
			showInner := NewState(!hot)
			r2 := NewRef()
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 40,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if !showInner.Get(vc) {
														return Div().ID("bp14-vs1-placeholder")
													}
													return VirtualScroll(VirtualScrollSpec{
														Axis:       ScrollAxisVertical,
														ItemCount:  30,
														ItemExtent: 20,
														Controller: ctrlInner,
														BuildItem: func(_ *VirtualScrollContext, idx int) Element {
															if idx >= 8 || (!hot && idx == 0) {
																panic("bp14-round1-inner-vs-boom")
															}
															return Div().ID("bp14-inner-" + strconv.Itoa(idx))
														},
													}).Style(vsBoxStyle(80, 40))
												},
											}).Style(vsBoxStyle(80, 40))
										},
										func(_ error, _ func()) Element {
											return Div().Ref(r2).ID("bp14-eb1-fb")
										},
									),
									ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													_ = showInner.Get(vc)
													return Div().Ref(r2).ID("bp14-vs2-r2")
												},
											}).Style(vsBoxStyle(80, 20))
										},
										func(_ error, _ func()) Element { return Div().ID("bp14-eb2-fb") },
									),
								)
							},
							func(_ error, _ func()) Element { return Div().ID("bp14-eb-outer-fb") },
						)
					},
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.win.Run(func(cx *Cx) {
					showInner.Set(true)
					ctrlInner.ScrollToY(cx, 200, ScrollOptions{})
				})
				hc.Frame()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("B-P1-4 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("bp14-eb1-fb"); err == nil {
				if _, err2 := hc.Inspect("bp14-eb2-fb"); err2 == nil {
					return "eb1+eb2"
				}
				return "eb1"
			}
			if _, err := hc.Inspect("bp14-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			return "other"
		}
		if hot, cold := runCase(true), runCase(false); hot != "eb1+eb2" || hot != cold {
			t.Fatalf("B-P1-4 Hot vs Cold mismatch: hot=%q cold=%q want eb1+eb2", hot, cold)
		}

		// Overlay Step 2 in-row ErrorBoundary recovery exercises resolvePrefixOverlayHost
		// with a live (non-dead) prefixStopVS inside an active Overlay.
		inRowFailOv := NewState(false)
		hcOvInRow := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Overlay(OverlaySpec{
				Position: &Point{X: 4, Y: 4},
				Content: func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 24,
						BuildItem: func(*VirtualScrollContext, int) Element {
							return ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(vsBoxStyle(60, 24)).Paint(PaintBindings{
										Background: NewComputed(func(rc ReadContext) Color {
											if inRowFailOv.Get(rc) {
												panic("bp14-ov-step2-inrow-boom")
											}
											return ColorSurface
										}),
									})
								},
								func(_ error, _ func()) Element { return Div().ID("bp14-ov-inrow-fb").Style(vsBoxStyle(60, 24)) },
							)
						},
					}).Style(vsBoxStyle(80, 30))
				},
			}),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcOvInRow.Close()
		hcOvInRow.Run(func(any) { inRowFailOv.Set(true) })
		if _, err := hcOvInRow.Inspect("bp14-ov-inrow-fb"); err != nil {
			t.Fatalf("expected bp14-ov-inrow-fb mounted: %v", err)
		}
		if hcOvInRow.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("B-P1-4 Overlay Step 2 in-row VerifyIncremental failed: %v", hcOvInRow.win.pipeline.lastVerifyErr)
		}
	})

	t.Run("B_P1_5_overlay_publish_preserves_winners_and_arbitrates_before_downstream_overlays", func(t *testing.T) {
		// Counterexample A: Overlay1 shell holds Ref(r1) + EB1(VS1 Row0: Ref(r1)+Ref(r2)) + downstream Overlay2(EB2: Ref(r2)).
		// EB1 must fail cleanly and downstream legal Overlay2(EB2: Ref(r2)) must SURVIVE without being killed!
		r1 := NewRef()
		r2 := NewRef()
		tripA := NewState(false)
		var eb1Err, eb2Err error

		hcA := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Column(
							Div().Ref(r1).ID("bp15-ov1-shell-r1").Style(vsBoxStyle(40, 14)),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											if tripA.Get(vc) {
												return Column(
													Div().Ref(r1).ID("bp15-vs1-dup-r1"),
													Div().Ref(r2).ID("bp15-vs1-pollute-r2"),
												)
											}
											return Div().ID("bp15-vs1-clean")
										},
									}).Style(vsBoxStyle(80, 20))
								},
								func(_ error, _ func()) Element { return Div().ID("bp15-eb1-fb") },
							).OnError(func(err error) { eb1Err = err }),
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 44},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Ref(r2).ID("bp15-ov2-legal-r2").Style(vsBoxStyle(40, 14))
							},
							func(_ error, _ func()) Element { return Div().ID("bp15-eb2-fb-must-not-run") },
						).OnError(func(err error) { eb2Err = err })
					},
				}),
			),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcA.Close()

		hcA.Run(func(any) { tripA.Set(true) })
		if !errors.Is(eb1Err, errDuplicateRef) {
			t.Fatalf("B-P1-5 Case A: expected EB1 to catch errDuplicateRef, got %v", eb1Err)
		}
		if eb2Err != nil {
			t.Fatalf("B-P1-5 Case A: downstream legal Overlay2 EB2 must NOT be killed, got %v", eb2Err)
		}
		if _, err := hcA.Inspect("bp15-ov2-legal-r2"); err != nil {
			t.Fatalf("B-P1-5 Case A: expected bp15-ov2-legal-r2 surviving: %v", err)
		}
		if hcA.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("B-P1-5 Case A VerifyIncremental failed: %v", hcA.win.pipeline.lastVerifyErr)
		}

		// Counterexample B: Main live owner M(gk1, r1) + Overlay1(EB1: VS1(reusing gk1/r1) + VS2(panic)).
		// Rollback of EB1 MUST NOT erase Main live owner M from s.frameGKs/s.frameRefs!
		gk1 := NewGlobalKey()
		rMain := NewRef()
		tripB := NewState(false)
		var topOvErr error

		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().GlobalKey(gk1).Ref(rMain).ID("bp15-main-owner-M").Style(vsBoxStyle(40, 14)),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 24},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Column(
											VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if tripB.Get(vc) {
														return Div().GlobalKey(gk1).Ref(rMain).ID("bp15-vs1-steal")
													}
													return Div().ID("bp15-vs1-init")
												},
											}).Style(vsBoxStyle(80, 20)),
											VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if tripB.Get(vc) {
														panic("bp15-vs2-panic")
													}
													return Div().ID("bp15-vs2-init")
												},
											}).Style(vsBoxStyle(80, 20)),
										)
									},
									func(_ error, _ func()) Element {
										// If Main owner M was preserved in s.frame*, reusing gk1/rMain MUST be rejected!
										return Div().GlobalKey(gk1).Ref(rMain).ID("bp15-eb1-illegal-reuse")
									},
								)
							},
							func(_ error, _ func()) Element { return Div().ID("bp15-ov1-top-fb") },
						).OnError(func(err error) { topOvErr = err })
					},
				}),
			),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()

		hcB.Run(func(any) { tripB.Set(true) })
		if topOvErr == nil || (!errors.Is(topOvErr, errDuplicateGlobalKey) && !errors.Is(topOvErr, errDuplicateRef)) {
			t.Fatalf("B-P1-5 Case B: Main owner M must survive EB1 rollback and reject reuse, got %v", topOvErr)
		}
		if _, err := hcB.Inspect("bp15-main-owner-M"); err != nil {
			t.Fatalf("B-P1-5 Case B: Main owner M must remain live: %v", err)
		}
		if _, err := hcB.Inspect("bp15-ov1-top-fb"); err != nil {
			t.Fatalf("B-P1-5 Case B: expected bp15-ov1-top-fb mounted: %v", err)
		}
		if hcB.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("B-P1-5 Case B VerifyIncremental failed: %v", hcB.win.pipeline.lastVerifyErr)
		}

		// Direct coverage of all 5 handle categories in publishSingleNodeToOverlayMaps:
		// live winner is preserved (conflict=true), dead previous owner is cleanly replaced (conflict=false).
		trP := newTreeStore(NewApp())
		sP := &overlayScratch{}
		sP.ensureMaps()
		ovHost := trP.arena.alloc()
		ovHost.kind = kindOverlay
		nWinner := trP.arena.alloc()
		nWinner.parentPtr = ovHost
		nChallenger := trP.arena.alloc()
		nChallenger.parentPtr = ovHost
		nDeadPrev := trP.arena.alloc()
		nDeadPrev.parentPtr = ovHost
		markNodeDead(trP, nDeadPrev)
		osP := NewOverflowState()
		tsP := NewTextFieldState("p")
		scP := NewScrollController()
		refDead := NewRef()
		sP.frameOverflowStates[osP] = nWinner.id
		sP.seenTextStates[tsP] = nWinner.id
		sP.frameScrollControllers[scP] = nWinner.id
		sP.frameRefs[refDead] = nDeadPrev.id
		nChallenger.ensureCold().overflow = &overflowCold{state: osP}
		nChallenger.ensureCold().editable = &editableCold{state: tsP}
		nChallenger.ensureCold().scroll = &scrollCold{controller: scP}
		nChallenger.ensureCold().ref = refDead
		if !publishSingleNodeToOverlayMaps(trP, sP, ovHost.id, nChallenger) {
			t.Fatal("expected publishSingleNodeToOverlayMaps to report conflict on live Overflow/TextField/ScrollController winners")
		}
		if sP.frameOverflowStates[osP] != nWinner.id || sP.seenTextStates[tsP] != nWinner.id || sP.frameScrollControllers[scP] != nWinner.id {
			t.Fatal("expected live winners preserved without overwrite across Overflow/TextField/ScrollController")
		}
		if sP.frameRefs[refDead] != nChallenger.id {
			t.Fatal("expected dead previous Ref owner cleanly replaced by live challenger")
		}
	})

	t.Run("B_P1_6_transient_rowCx_blocked_at_resolveAsyncOwner_resolveTimerOwner_and_Animated", func(t *testing.T) {
		var escapedRowCx *Cx
		var liveAnimSettledCalls int
		liveAnim := &Animated[float32]{}
		expAnim := &Animated[float32]{}
		var liveBuildDone bool

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					escapedRowCx = vc.Cx()
					// Live BuildItem AnimateTo + OnSettled MUST NOT arm a window owner-0 settle timer!
					liveAnim.AnimateTo(vc.Cx(), 10, Timing{}.Duration(10*time.Millisecond)).OnSettled(func(*Cx) {
						liveAnimSettledCalls++
					})
					liveBuildDone = true
					return Div().ID("bp16-row")
				},
			}).Style(vsBoxStyle(80, 20)),
			Width:                100,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if !liveBuildDone || escapedRowCx == nil || !escapedRowCx.isExpired() {
			t.Fatalf("expected captured expired rowCx, got build=%v cx=%v", liveBuildDone, escapedRowCx != nil)
		}
		// Live BuildItem AnimateTo.OnSettled must NOT have bound window owner 0 settle timer!
		if liveAnim.settle != settleNone || liveAnimSettledCalls != 0 {
			t.Fatalf("B-P1-6: live BuildItem AnimateTo.OnSettled must not arm window owner-0 settle timer, got settle=%v calls=%d",
				liveAnim.settle, liveAnimSettledCalls)
		}

		// Start a real window-scoped task ("win-task") on ownerNodeID=0; escapedRowCx.CancelTask("win-task")
		// MUST NOT cancel it, and escapedRowCx.TaskRunning("win-task") MUST return false!
		taskRelease := make(chan struct{})
		defer close(taskRelease)
		hc.win.Run(func(cx *Cx) {
			cx.Task("win-task", func(tctx TaskContext) func(*Cx) {
				select {
				case <-taskRelease:
				case <-tctx.Done():
				}
				return nil
			})
		})
		if hc.win.async.tasks[taskKey{ownerNodeID: 0, key: "win-task"}] == nil {
			t.Fatal("expected window-scoped win-task to be active")
		}
		if escapedRowCx.TaskRunning("win-task") {
			t.Fatal("B-P1-6: escaped rowCx.TaskRunning must not observe window owner-0 task")
		}
		escapedRowCx.CancelTask("win-task")
		if hc.win.async.tasks[taskKey{ownerNodeID: 0, key: "win-task"}] == nil {
			t.Fatal("B-P1-6: escaped rowCx.CancelTask must NOT cancel window owner-0 task")
		}

		// Async service & clipboard entries on escapedRowCx must be no-ops and NEVER mint active window *Cx callbacks!
		var leakedCb int
		escapedRowCx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) { leakedCb++ })
		escapedRowCx.OpenURL(context.Background(), "https://example.com", func(*Cx, error) { leakedCb++ })
		escapedRowCx.RequestPermission(context.Background(), PermissionNotifications, func(*Cx, PermissionStatus, error) { leakedCb++ })
		if leakedCb != 0 {
			t.Fatalf("B-P1-6: escaped rowCx async services must not run callback, got %d", leakedCb)
		}

		// Expired rowCx.AnimateTo.OnSettled must skip without mutating targetRaw or arming settle timer!
		expAnim.AnimateTo(escapedRowCx, 42, Timing{}.Duration(10*time.Millisecond)).OnSettled(func(*Cx) { leakedCb++ })
		if expAnim.targetRaw != 0 || expAnim.settle != settleNone || leakedCb != 0 {
			t.Fatalf("B-P1-6: expired rowCx AnimateTo must be no-op, got target=%v settle=%v cb=%d",
				expAnim.targetRaw, expAnim.settle, leakedCb)
		}

		// Cross-App expired rowCx calls MUST still enforce cross-App panic!
		appB := NewApp()
		appB.Batch(func() {
			assertCrossAppPanic(t, "bp16-CancelTask", func() { escapedRowCx.CancelTask("win-task") })
			assertCrossAppPanic(t, "bp16-ReadClipboard", func() {
				escapedRowCx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) {})
			})
			assertCrossAppPanic(t, "bp16-OpenURL", func() {
				escapedRowCx.OpenURL(context.Background(), "https://example.com", func(*Cx, error) {})
			})
			assertCrossAppPanic(t, "bp16-RequestPermission", func() {
				escapedRowCx.RequestPermission(context.Background(), PermissionNotifications, func(*Cx, PermissionStatus, error) {})
			})
			assertCrossAppPanic(t, "bp16-AnimateTo", func() {
				expAnim.AnimateTo(escapedRowCx, 99, Timing{}.Duration(10*time.Millisecond))
			})
			assertCrossAppPanic(t, "bp16-resolveTimerOwner", func() {
				_, _ = resolveTimerOwner(escapedRowCx, hc.win)
			})
		})
		if _, ok := resolveTimerOwner(escapedRowCx, hc.win); ok {
			t.Fatal("B-P1-6: resolveTimerOwner on expired rowCx must return false")
		}

		// B-R2-P1-6: Animated bound to appB called with expired rowCx from appA MUST
		// enforce checkOwnerMatch (both on idle UI thread and inside appA.Batch) and
		// checkNotDisposing when appB is in phaseDisposing!
		animB := &Animated[float32]{}
		hcB := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Div().ID("bp16-appB-root"),
			Width:                40,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcB.Close()
		hcB.win.Run(func(cx *Cx) {
			animB.AnimateTo(cx, 1, Timing{}.Duration(10*time.Millisecond))
		})
		if animB.src.ownerApp != hcB.app {
			t.Fatalf("expected animB bound to hcB.app, got %p vs %p", animB.src.ownerApp, hcB.app)
		}
		// 1. Idle UI thread (outside any Batch): cross-App panic via checkOwnerMatch.
		assertCrossAppPanic(t, "bp16-animB-idle-ui", func() {
			animB.AnimateTo(escapedRowCx, 77, Timing{}.Duration(10*time.Millisecond))
		})
		// 2. Inside appA (hc.app) Batch: cross-App panic via checkOwnerMatch.
		hc.app.Batch(func() {
			assertCrossAppPanic(t, "bp16-animB-appA-batch", func() {
				animB.AnimateTo(escapedRowCx, 77, Timing{}.Duration(10*time.Millisecond))
			})
		})
		// 3. Disposing ownerApp (hcB.app in phaseDisposing): lifecyclePhaseError via checkNotDisposing.
		prevPhase := hcB.app.phase
		hcB.app.phase = phaseDisposing
		var disposePanic any
		func() {
			defer func() {
				hcB.app.phase = prevPhase
				disposePanic = recover()
			}()
			animB.AnimateTo(escapedRowCx, 77, Timing{}.Duration(10*time.Millisecond))
		}()
		lpe, ok := disposePanic.(lifecyclePhaseError)
		if !ok || lpe.phase != phaseDisposing.String() {
			t.Fatalf("B-R2-P1-6: expected Disposing lifecyclePhaseError, got %T (%v)", disposePanic, disposePanic)
		}
	})
}

func TestVirtualScrollD4720R3UnifiedPrimitives(t *testing.T) {
	t.Run("G1_step1_partial_reconcile_panic", func(t *testing.T) {
		runCase := func(hot bool) string {
			gk0 := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 40,
									BuildItem: func(vc *VirtualScrollContext, _ int) Element {
										shouldPanic := trip.Get(vc)
										return Column(
											Func(func(*Cx) Element {
												if shouldPanic {
													panic("g1-step1-partial-reconcile-boom")
												}
												return Div().ID("g1-1-f0-ok")
											}),
											Div().GlobalKey(gk0).ID("g1-1-gk0-child"),
										).ID("g1-1-row0")
									},
								}).Style(vsBoxStyle(80, 40))
							},
							func(_ error, _ func()) Element {
								// Reuses gk0, which was NEVER claimed in Frame 2 because F0 panicked first!
								return Div().GlobalKey(gk0).ID("g1-1-eb-outer-fb")
							},
						)
					},
					func(_ error, _ func()) Element { return Div().ID("g1-1-eb-top-fb") },
				),
				Width:                120,
				Height:               80,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G1_step1_partial_reconcile_panic VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("g1-1-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			if _, err := hc.Inspect("g1-1-eb-top-fb"); err == nil {
				return "eb-top"
			}
			return "other"
		}
		if hot, cold := runCase(true), runCase(false); hot != "eb-outer" || hot != cold {
			t.Fatalf("G1_step1_partial_reconcile_panic Hot vs Cold mismatch: hot=%q cold=%q want eb-outer", hot, cold)
		}
	})

	t.Run("G1_step1_reuse_row_nested_vs", func(t *testing.T) {
		runCase := func(hot bool) string {
			gkNested := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  2,
									ItemExtent: 24,
									BuildItem: func(vc *VirtualScrollContext, idx int) Element {
										if idx == 0 {
											// Clean reused row: reads NO state!
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(*VirtualScrollContext, int) Element {
													return Div().GlobalKey(gkNested).ID("g1-2-nested-gk")
												},
											}).Style(vsBoxStyle(80, 24))
										}
										if trip.Get(vc) {
											panic("g1-step1-reuse-row-nested-vs-boom")
										}
										return Div().ID("g1-2-row1-ok")
									},
								}).Style(vsBoxStyle(80, 60))
							},
							func(_ error, _ func()) Element {
								return Div().GlobalKey(gkNested).ID("g1-2-eb-outer-fb")
							},
						)
					},
					func(_ error, _ func()) Element { return Div().ID("g1-2-eb-top-fb") },
				),
				Width:                120,
				Height:               80,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G1_step1_reuse_row_nested_vs VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("g1-2-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			if _, err := hc.Inspect("g1-2-eb-top-fb"); err == nil {
				return "eb-top"
			}
			return "other"
		}
		if hot, cold := runCase(true), runCase(false); hot != "eb-outer" || hot != cold {
			t.Fatalf("G1_step1_reuse_row_nested_vs Hot vs Cold mismatch: hot=%q cold=%q want eb-outer", hot, cold)
		}
	})

	t.Run("G1_step2_committed_row_nested_vs", func(t *testing.T) {
		runCase := func(hot bool) string {
			gkNested := NewGlobalKey()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  2,
									ItemExtent: 24,
									BuildItem: func(vc *VirtualScrollContext, idx int) Element {
										if idx == 0 {
											return Div(
												VirtualScroll(VirtualScrollSpec{
													Axis:       ScrollAxisVertical,
													ItemCount:  1,
													ItemExtent: 20,
													BuildItem: func(*VirtualScrollContext, int) Element {
														return Div().GlobalKey(gkNested).ID("g1-3-nested-gk")
													},
												}).Style(vsBoxStyle(80, 24)),
											).Style(vsBoxStyle(80, 24))
										}
										_ = trip.Get(vc)
										return Div().ID("g1-3-row1").Style(vsBoxStyle(80, 24)).Paint(PaintBindings{
											Background: NewComputed(func(rc ReadContext) Color {
												if trip.Get(rc) {
													panic("g1-step2-committed-nested-vs-boom")
												}
												return ColorSurface
											}),
										})
									},
								}).Style(vsBoxStyle(80, 60))
							},
							func(_ error, _ func()) Element {
								return Div().GlobalKey(gkNested).ID("g1-3-eb-outer-fb")
							},
						)
					},
					func(_ error, _ func()) Element { return Div().ID("g1-3-eb-top-fb") },
				),
				Width:                120,
				Height:               80,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G1_step2_committed_row_nested_vs VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("g1-3-eb-outer-fb"); err == nil {
				return "eb-outer"
			}
			if _, err := hc.Inspect("g1-3-eb-top-fb"); err == nil {
				return "eb-top"
			}
			return "other"
		}
		if hot, cold := runCase(true), runCase(false); hot != "eb-outer" || hot != cold {
			t.Fatalf("G1_step2_committed_row_nested_vs Hot vs Cold mismatch: hot=%q cold=%q want eb-outer", hot, cold)
		}
	})

	t.Run("G2_P1_2_round1_prev_vs_winner_survives_and_later_nested_ov_host_tombstoned", func(t *testing.T) {
		// Subcase A: Overlay Round 1 VS_2(inner) claims gk1 (already owned by preceding VS_1)
		// and panics; preceding VS_1 live owner MUST survive without false tombstone or kill.
		runSubcaseA := func(hot bool) (bool, bool) {
			gk1 := NewGlobalKey()
			ctrl2 := NewScrollController()
			showInner := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Column(
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									_ = showInner.Get(vc)
									return Div().GlobalKey(gk1).ID("g2-p12-a-vs1-winner")
								},
							}).Style(vsBoxStyle(80, 20)),
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 40,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											if !showInner.Get(vc) {
												return Div().ID("g2-p12-a-vs2-init")
											}
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  30,
												ItemExtent: 20,
												Controller: ctrl2,
												BuildItem: func(_ *VirtualScrollContext, idx int) Element {
													if idx == 10 || (!hot && idx == 0) {
														return Div().GlobalKey(gk1).ID("g2-p12-a-dup-row")
													}
													if idx == 11 || (!hot && idx == 1) {
														panic("g2-p12-a-round1-vs2-boom")
													}
													return Div().ID("g2-p12-a-r-" + strconv.Itoa(idx))
												},
											}).Style(vsBoxStyle(80, 40))
										},
									}).Style(vsBoxStyle(80, 40))
								},
								func(_ error, _ func()) Element { return Div().ID("g2-p12-a-eb2-fb") },
							),
						)
					},
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.win.Run(func(cx *Cx) {
					showInner.Set(true)
					ctrl2.ScrollToY(cx, 200, ScrollOptions{})
				})
				hc.Frame()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G2_P1_2 Subcase A VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			_, errVS1 := hc.Inspect("g2-p12-a-vs1-winner")
			_, errEB2 := hc.Inspect("g2-p12-a-eb2-fb")
			return errVS1 == nil, errEB2 == nil
		}
		hotVS1, hotEB2 := runSubcaseA(true)
		coldVS1, coldEB2 := runSubcaseA(false)
		if !hotVS1 || !hotEB2 || hotVS1 != coldVS1 || hotEB2 != coldEB2 {
			t.Fatalf("G2_P1_2 Subcase A Hot vs Cold mismatch: hot=(vs1:%v,eb2:%v) cold=(vs1:%v,eb2:%v)",
				hotVS1, hotEB2, coldVS1, coldEB2)
		}

		// Subcase B: Later sibling VS_2 mounts GlobalKeyed(gkOv, Overlay(...)) in Round 0
		// (publishing gkOv into s.frameGKs). In Round 1, preceding VS_1(inner) claims gkOv
		// and panics; teardown MUST NOT treat later VS_2's nested Overlay host as a prefix
		// owner, so gkOv MUST be tombstoned and EB_1 fallback reusing gkOv MUST escalate to EB_top!
		runSubcaseB := func(hot bool) string {
			gkOv := NewGlobalKey()
			ctrl1 := NewScrollController()
			showInner := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Column(
									ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 40,
												BuildItem: func(vc *VirtualScrollContext, _ int) Element {
													if !showInner.Get(vc) {
														return Div().ID("g2-p12-b-vs1-init")
													}
													return VirtualScroll(VirtualScrollSpec{
														Axis:       ScrollAxisVertical,
														ItemCount:  30,
														ItemExtent: 20,
														Controller: ctrl1,
														BuildItem: func(_ *VirtualScrollContext, idx int) Element {
															if idx == 10 || (!hot && idx == 0) {
																return Div().GlobalKey(gkOv).ID("g2-p12-b-claimed-gkOv")
															}
															if idx == 11 || (!hot && idx == 1) {
																panic("g2-p12-b-round1-vs1-boom")
															}
															return Div().ID("g2-p12-b-r-" + strconv.Itoa(idx))
														},
													}).Style(vsBoxStyle(80, 40))
												},
											}).Style(vsBoxStyle(80, 40))
										},
										func(_ error, _ func()) Element {
											return Div().GlobalKey(gkOv).ID("g2-p12-b-eb1-fb")
										},
									),
									VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											_ = showInner.Get(vc)
											return GlobalKeyed(gkOv, Overlay(OverlaySpec{
												Position: &Point{X: 40, Y: 40},
												Content:  func(*Cx) Element { return Div().ID("g2-p12-b-later-nested-ov") },
											}))
										},
									}).Style(vsBoxStyle(80, 20)),
								)
							},
							func(_ error, _ func()) Element { return Div().ID("g2-p12-b-eb-top-fb") },
						)
					},
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.win.Run(func(cx *Cx) {
					showInner.Set(true)
					ctrl1.ScrollToY(cx, 200, ScrollOptions{})
				})
				hc.Frame()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G2_P1_2 Subcase B VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			if _, err := hc.Inspect("g2-p12-b-eb-top-fb"); err == nil {
				return "eb-top"
			}
			if _, err := hc.Inspect("g2-p12-b-eb1-fb"); err == nil {
				return "eb1"
			}
			return "other"
		}
		if hot, cold := runSubcaseB(true), runSubcaseB(false); hot != "eb-top" || hot != cold {
			t.Fatalf("G2_P1_2 Subcase B Hot vs Cold mismatch: hot=%q cold=%q want eb-top", hot, cold)
		}
	})

	t.Run("G2_P1_3_audit_domain_does_not_pierce_unprocessed_inner_overlay", func(t *testing.T) {
		for _, inOuterOverlay := range []bool{false, true} {
			domainName := "main_domain"
			if inOuterOverlay {
				domainName = "overlay_prefix_domain"
			}
			t.Run(domainName, func(t *testing.T) {
				runCase := func(hot bool) string {
					gkDup := NewGlobalKey()
					gkOv := NewGlobalKey()
					trip := NewState(!hot)
					buildBody := func() Element {
						return Column(
							Div().GlobalKey(gkDup).ID("g2-p13-winner"),
							ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  2,
												ItemExtent: 24,
												BuildItem: func(vc *VirtualScrollContext, idx int) Element {
													if idx == 0 {
														if trip.Get(vc) {
															return Div().GlobalKey(gkDup).ID("g2-p13-r0-dup")
														}
														return Div().ID("g2-p13-r0-init")
													}
													return Overlay(OverlaySpec{
														Position: &Point{X: 50, Y: 50},
														Content: func(cx *Cx) Element {
															if !trip.Get(cx) {
																return Div().GlobalKey(gkOv).ID("g2-p13-inner-ov-old")
															}
															return Div().ID("g2-p13-inner-ov-new")
														},
													})
												},
											}).Style(vsBoxStyle(80, 60))
										},
										func(_ error, _ func()) Element {
											// Reuses gkOv, which belongs ONLY to unprocessed OV_inner (not yet in audit domain)!
											return Div().GlobalKey(gkOv).ID("g2-p13-eb-outer-fb")
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("g2-p13-eb-top-fb") },
							),
						)
					}
					root := buildBody()
					if inOuterOverlay {
						root = Overlay(OverlaySpec{
							Position: &Point{X: 4, Y: 4},
							Content:  func(*Cx) Element { return buildBody() },
						})
					}
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root:                 root,
						Width:                120,
						Height:               100,
						VerifyIncremental:    hot,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					if hot {
						hc.Run(func(any) { trip.Set(true) })
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("G2_P1_3(%s) VerifyIncremental failed: %v", domainName, hc.win.pipeline.lastVerifyErr)
						}
					}
					if _, err := hc.Inspect("g2-p13-eb-outer-fb"); err == nil {
						return "eb-outer"
					}
					if _, err := hc.Inspect("g2-p13-eb-top-fb"); err == nil {
						return "eb-top"
					}
					return "other"
				}
				if hot, cold := runCase(true), runCase(false); hot != "eb-outer" || hot != cold {
					t.Fatalf("G2_P1_3(%s) Hot vs Cold mismatch: hot=%q cold=%q want eb-outer", domainName, hot, cold)
				}
			})
		}

		// Direct unit coverage for all canEnterOverlayInAuditDomain predicate arms.
		tr := newTreeStore(NewApp())
		ovActive := tr.arena.alloc()
		ovActive.kind = kindOverlay
		ovActive.ensureCold().overlay = &overlayCold{state: overlayActive}
		ovInactive := tr.arena.alloc()
		ovInactive.kind = kindOverlay
		ovInactive.ensureCold().overlay = &overlayCold{state: overlayInactive}
		s := &overlayScratch{}
		s.ensureMaps()
		s.placedReady[ovActive.id] = struct{}{}
		if !canEnterOverlayInAuditDomain(ovActive, s, 0, true) {
			t.Fatal("fullTree=true must allow overlayActive")
		}
		if canEnterOverlayInAuditDomain(ovInactive, s, 0, true) {
			t.Fatal("fullTree=true must reject non-active overlay")
		}
		if canEnterOverlayInAuditDomain(ovActive, s, 0, false) {
			t.Fatal("Main audit domain (curOvID==0) must reject all overlays")
		}
		if !canEnterOverlayInAuditDomain(ovInactive, s, ovInactive.id, false) {
			t.Fatal("Overlay audit domain must allow curOvID itself")
		}
		if canEnterOverlayInAuditDomain(ovActive, nil, ovInactive.id, false) {
			t.Fatal("Overlay audit domain with nil scratch must reject other overlays")
		}
		if !canEnterOverlayInAuditDomain(ovActive, s, ovInactive.id, false) {
			t.Fatal("Overlay audit domain must allow ready upstream overlay")
		}
		if canEnterOverlayInAuditDomain(ovInactive, s, ovActive.id, false) {
			t.Fatal("Overlay audit domain must reject unready inner overlay")
		}

		// Verify seedDomainPrefixMaps & scanOverlayListHandles enforce placedReady + skipID filtering,
		// and collectDirectOwnedNodes / collectShellOwnedNodes handle nil/foreign/duplicate edge cases.
		gkReady := NewGlobalKey()
		gkUnready := NewGlobalKey()
		gkCur := NewGlobalKey()
		hcFilter := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content:  func(*Cx) Element { return Div().GlobalKey(gkReady).ID("g2-filter-ready") },
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 24},
					Content:  func(*Cx) Element { return Div().GlobalKey(gkUnready).ID("g2-filter-unready") },
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 44},
					Content:  func(*Cx) Element { return Div().GlobalKey(gkCur).ID("g2-filter-cur") },
				}),
			),
			Width:                100,
			Height:               100,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcFilter.Close()
		trF := hcFilter.liveTree()
		readyShellID, _ := trF.lookupByID("g2-filter-ready")
		unreadyShellID, _ := trF.lookupByID("g2-filter-unready")
		curShellID, _ := trF.lookupByID("g2-filter-cur")
		readyOv := enclosingOverlay(trF.arena.resolve(readyShellID))
		unreadyOv := enclosingOverlay(trF.arena.resolve(unreadyShellID))
		curOv := enclosingOverlay(trF.arena.resolve(curShellID))

		sF := &overlayScratch{}
		sF.ensureMaps()
		sF.placedOrder = []NodeID{readyOv.id, unreadyOv.id, curOv.id}
		sF.placedReady[readyOv.id] = struct{}{}
		p1St := &phase1State{seenGlobalKeys: make(map[GlobalKey]NodeID)}
		hcFilter.win.pipeline.seedDomainPrefixMaps(p1St, trF.arena.resolve(curShellID), sF, nil, false)
		if _, ok := p1St.seenGlobalKeys[gkReady]; !ok {
			t.Fatal("seedDomainPrefixMaps must seed ready upstream overlay")
		}
		if _, ok := p1St.seenGlobalKeys[gkUnready]; ok {
			t.Fatal("seedDomainPrefixMaps must skip unready overlay in placedOrder")
		}
		if _, ok := p1St.seenGlobalKeys[gkCur]; !ok {
			t.Fatal("seedDomainPrefixMaps must seed current overlay shell")
		}

		scAudit := &postLayoutScratch{}
		if dupN, err := hcFilter.win.pipeline.scanOverlayListHandles(sF.placedOrder, scAudit, false, sF.placedReady, curOv.id); dupN != nil || err != nil {
			t.Fatalf("scanOverlayListHandles unexpected error: dup=%v err=%v", dupN, err)
		}
		if _, ok := scAudit.auditGKs[gkReady]; !ok {
			t.Fatal("scanOverlayListHandles must scan ready upstream overlay")
		}
		if _, ok := scAudit.auditGKs[gkUnready]; ok {
			t.Fatal("scanOverlayListHandles must skip unready overlay")
		}
		if _, ok := scAudit.auditGKs[gkCur]; ok {
			t.Fatal("scanOverlayListHandles must skip skipID (curOv)")
		}

		// collectDirectOwnedNodes / collectShellOwnedNodes defensive nil/foreign/duplicate checks.
		ownerN := trF.arena.alloc()
		ownedN := trF.arena.alloc()
		ownedN.parentPtr = ownerN
		foreignN := trF.arena.alloc()
		foreignN.parentPtr = trF.rootNode()
		directGot := collectDirectOwnedNodes(ownerN, []*RenderNode{nil, ownerN, foreignN, ownedN, ownedN})
		if len(directGot) != 1 || directGot[0] != ownedN {
			t.Fatalf("collectDirectOwnedNodes got %d nodes, want [ownedN]", len(directGot))
		}
		shellGot := collectShellOwnedNodes(ownerN, []*RenderNode{nil, ownedN, ownedN})
		if len(shellGot) != 1 || shellGot[0] != ownedN {
			t.Fatalf("collectShellOwnedNodes got %d nodes, want [ownedN]", len(shellGot))
		}
	})

	t.Run("G2_P1_4_nested_overlay_escape_to_ready_outer_overlay_sees_later_sibling", func(t *testing.T) {
		runCase := func(hot bool) (string, bool) {
			rLater := NewRef()
			trip := NewState(!hot)
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 4, Y: 4},
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											return Overlay(OverlaySpec{
												Position: &Point{X: 20, Y: 20},
												Content: func(*Cx) Element {
													return VirtualScroll(VirtualScrollSpec{
														Axis:       ScrollAxisVertical,
														ItemCount:  1,
														ItemExtent: 20,
														BuildItem: func(vc *VirtualScrollContext, _ int) Element {
															if trip.Get(vc) {
																panic("g2-p14-nested-ov-vs-boom")
															}
															return Div().ID("g2-p14-inner-ok")
														},
													}).Style(vsBoxStyle(60, 20))
												},
											})
										},
										func(_ error, _ func()) Element {
											// Reuses rLater held by later sibling VS_outer_later in ALREADY-READY OV_outer!
											return Div().Ref(rLater).ID("g2-p14-eb-outer-fb")
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("g2-p14-eb-top-fb") },
							),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(*VirtualScrollContext, int) Element {
									return Div().Ref(rLater).ID("g2-p14-vs-outer-later")
								},
							}).Style(vsBoxStyle(60, 20)),
						)
					},
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    hot,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if hot {
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("G2_P1_4 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
				}
			}
			_, laterErr := hc.Inspect("g2-p14-vs-outer-later")
			if _, err := hc.Inspect("g2-p14-eb-top-fb"); err == nil {
				return "eb-top", laterErr == nil
			}
			if _, err := hc.Inspect("g2-p14-eb-outer-fb"); err == nil {
				return "eb-outer", laterErr == nil
			}
			return "other", laterErr == nil
		}
		hotRes, hotLater := runCase(true)
		coldRes, coldLater := runCase(false)
		if hotRes != "eb-top" || !hotLater || hotRes != coldRes || hotLater != coldLater {
			t.Fatalf("G2_P1_4 Hot vs Cold mismatch: hot=(%q,later=%v) cold=(%q,later=%v) want (eb-top,true)",
				hotRes, hotLater, coldRes, coldLater)
		}
	})
}

func TestVirtualScrollD4720R4Closure(t *testing.T) {
	t.Run("B_R3_P1_1_step1_emittedTombstones_guards_prefix_live_owner", func(t *testing.T) {
		for _, inOverlay := range []bool{false, true} {
			for _, wrapWinnerEB := range []bool{false, true} {
				name := "main"
				if inOverlay {
					name = "overlay"
				}
				if wrapWinnerEB {
					name += "_with_eb_main"
				} else {
					name += "_no_eb_main"
				}
				t.Run(name, func(t *testing.T) {
					runCase := func(hot bool) (winnerOK, fbOK bool, winnerErr error) {
						gk1 := NewGlobalKey()
						trip := NewState(!hot)
						buildBody := func() Element {
							var winner Element = Div().GlobalKey(gk1).ID("br4-p11-winner").Style(vsBoxStyle(40, 20))
							if wrapWinnerEB {
								winner = ErrorBoundary(
									func(*Cx) Element { return Div().GlobalKey(gk1).ID("br4-p11-winner").Style(vsBoxStyle(40, 20)) },
									func(_ error, _ func()) Element { return Div().ID("br4-p11-winner-eb-fb") },
								).OnError(func(err error) { winnerErr = err })
							}
							vs := VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 30,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									boom := trip.Get(vc)
									return ErrorBoundary(
										func(*Cx) Element {
											if !boom {
												return Div().ID("br4-p11-row0-init")
											}
											return Column(
												Div().GlobalKey(gk1).ID("br4-p11-row0-steal"),
												Func(func(*Cx) Element {
													panic("br4-p11-row-eb-boom")
												}),
											)
										},
										func(_ error, _ func()) Element {
											return Div().ID("br4-p11-row-eb-fb")
										},
									)
								},
							}).Style(vsBoxStyle(80, 30))
							return Column(winner, vs)
						}
						root := buildBody()
						if inOverlay {
							root = Overlay(OverlaySpec{
								Position: &Point{X: 4, Y: 4},
								Content:  func(*Cx) Element { return buildBody() },
							})
						}
						hc := newHeadlessCore(corebridge.HeadlessConfig{
							Root:                 root,
							Width:                120,
							Height:               100,
							VerifyIncremental:    hot,
							VerifyIncrementalSet: true,
						})
						defer hc.Close()
						if hot {
							if hc.win.pipeline.lastVerifyErr != nil {
								t.Fatalf("B-R3-P1-1(%s) init VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
							}
							hc.Run(func(any) { trip.Set(true) })
							if hc.win.pipeline.lastVerifyErr != nil {
								t.Fatalf("B-R3-P1-1(%s) hot VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
							}
						}
						_, wErr := hc.Inspect("br4-p11-winner")
						_, fErr := hc.Inspect("br4-p11-row-eb-fb")
						return wErr == nil, fErr == nil, winnerErr
					}
					hW, hF, hErr := runCase(true)
					cW, cF, cErr := runCase(false)
					if !hW || !hF || hErr != nil || hW != cW || hF != cF || cErr != nil {
						t.Fatalf("B-R3-P1-1(%s) mismatch: hot=(w=%v,fb=%v,err=%v) cold=(w=%v,fb=%v,err=%v)",
							name, hW, hF, hErr, cW, cF, cErr)
					}
				})
			}

			// Control: no upstream live owner -> row EB rollback tombstone MUST still
			// broadcast and reject a later sibling VS_2 using gk1.
			ctrlName := "control_no_upstream_main"
			if inOverlay {
				ctrlName = "control_no_upstream_overlay"
			}
			t.Run(ctrlName, func(t *testing.T) {
				runCtrl := func(hot bool) (bool, bool, error) {
					gk1 := NewGlobalKey()
					trip := NewState(!hot)
					var vs2Err error
					buildBody := func() Element {
						vs1 := VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 30,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								boom := trip.Get(vc)
								return ErrorBoundary(
									func(*Cx) Element {
										if !boom {
											return Div().ID("br4-p11-ctrl-r0-init")
										}
										return Column(
											Div().GlobalKey(gk1).ID("br4-p11-ctrl-r0-claim"),
											Func(func(*Cx) Element { panic("br4-p11-ctrl-row-boom") }),
										)
									},
									func(_ error, _ func()) Element { return Div().ID("br4-p11-ctrl-eb1-fb") },
								)
							},
						}).Style(vsBoxStyle(80, 30))
						vs2 := ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 30,
									BuildItem: func(vc *VirtualScrollContext, _ int) Element {
										if trip.Get(vc) {
											return Div().GlobalKey(gk1).ID("br4-p11-ctrl-vs2-row")
										}
										return Div().ID("br4-p11-ctrl-vs2-init")
									},
								}).Style(vsBoxStyle(80, 30))
							},
							func(_ error, _ func()) Element { return Div().ID("br4-p11-ctrl-eb2-fb") },
						).OnError(func(err error) { vs2Err = err })
						return Column(vs1, vs2)
					}
					root := buildBody()
					if inOverlay {
						root = Overlay(OverlaySpec{
							Position: &Point{X: 4, Y: 4},
							Content:  func(*Cx) Element { return buildBody() },
						})
					}
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root:                 root,
						Width:                120,
						Height:               100,
						VerifyIncremental:    hot,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					if hot {
						hc.Run(func(any) { trip.Set(true) })
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("B-R3-P1-1(%s) hot VerifyIncremental failed: %v", ctrlName, hc.win.pipeline.lastVerifyErr)
						}
					}
					_, e1 := hc.Inspect("br4-p11-ctrl-eb1-fb")
					_, e2 := hc.Inspect("br4-p11-ctrl-eb2-fb")
					return e1 == nil, e2 == nil, vs2Err
				}
				h1, h2, hErr := runCtrl(true)
				c1, c2, cErr := runCtrl(false)
				if !h1 || !h2 || !errors.Is(hErr, errDuplicateGlobalKey) || h1 != c1 || h2 != c2 || !errors.Is(cErr, errDuplicateGlobalKey) {
					t.Fatalf("B-R3-P1-1(%s) mismatch: hot=(%v,%v,%v) cold=(%v,%v,%v)", ctrlName, h1, h2, hErr, c1, c2, cErr)
				}
			})
		}
	})

	t.Run("B_R3_P1_2_tombstone_forces_clean_and_shortcircuit_vs_step1", func(t *testing.T) {
		mkVS := func(n int, ctrl *ScrollController, build func(*VirtualScrollContext, int) Element) *VirtualScrollElement {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  n,
				ItemExtent: 20,
				Controller: ctrl,
				BuildItem:  build,
			}).Style(vsBoxStyle(80, 40))
		}

		// Matrix A: upstream VS_1 fails leaving tombstone g; downstream VS_2 across
		// clean / preflight-shortcircuit / window-shortcircuit / nested-in-clean-outer
		// x 4 k-placements x Main/Overlay domains.
		modes := []string{"clean", "preflight_sc", "window_sc", "nested_clean_outer"}
		kPlaces := []string{"later_row", "eb_shell", "nested_row", "unrelated"}
		for _, mode := range modes {
			for _, kPlace := range kPlaces {
				for _, inOverlay := range []bool{false, true} {
					name := mode + "_" + kPlace + "_main"
					if inOverlay {
						name = mode + "_" + kPlace + "_overlay"
					}
					t.Run(name, func(t *testing.T) {
						runCase := func(hot bool) string {
							g, k := NewGlobalKey(), NewGlobalKey()
							trip := NewState(!hot)
							ctrl2 := NewScrollController()
							up := ErrorBoundary(
								func(*Cx) Element {
									return mkVS(2, nil, func(vc *VirtualScrollContext, idx int) Element {
										if !trip.Get(vc) {
											return Div().ID("br4-p12-up-init-" + strconv.Itoa(idx))
										}
										if idx == 0 {
											return Div().GlobalKey(g).ID("br4-p12-up-claim-g")
										}
										panic("br4-p12-upstream-boom")
									})
								},
								func(_ error, _ func()) Element { return Div().ID("br4-p12-fb1").Style(vsBoxStyle(80, 40)) },
							)
							buildInnerVS := func() Element {
								var ctrl *ScrollController
								if mode == "window_sc" {
									ctrl = ctrl2
								}
								return mkVS(2, ctrl, func(_ *VirtualScrollContext, idx int) Element {
									if idx == 0 {
										return Div().GlobalKey(g).ID("br4-p12-down-g")
									}
									switch kPlace {
									case "later_row":
										return Div().GlobalKey(k).ID("br4-p12-down-k-row1")
									case "nested_row":
										return Div(mkVS(1, nil, func(*VirtualScrollContext, int) Element {
											return Div().GlobalKey(k).ID("br4-p12-down-k-nested")
										}))
									}
									return Div().ID("br4-p12-down-row1")
								}).ID("br4-p12-target-vs")
							}
							down := ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(*Cx) Element {
											vs := buildInnerVS()
											if mode == "nested_clean_outer" {
												innerVS := vs
												vs = VirtualScroll(VirtualScrollSpec{
													Axis:       ScrollAxisVertical,
													ItemCount:  1,
													ItemExtent: 40,
													BuildItem:  func(*VirtualScrollContext, int) Element { return innerVS },
												}).Style(vsBoxStyle(80, 40))
											}
											if kPlace == "eb_shell" {
												return Column(Div().GlobalKey(k).ID("br4-p12-eb-shell-k"), vs)
											}
											return Column(Div().ID("br4-p12-eb-shell-plain"), vs)
										},
										func(_ error, _ func()) Element {
											return Div().GlobalKey(k).ID("br4-p12-fb2")
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("br4-p12-fbtop") },
							)
							var root Element = Column(up, down)
							if inOverlay {
								root = Overlay(OverlaySpec{
									Position: &Point{X: 2, Y: 2},
									Content:  func(*Cx) Element { return Column(up, down) },
								})
							}
							hc := newHeadlessCore(corebridge.HeadlessConfig{
								Root:                 root,
								Width:                120,
								Height:               160,
								VerifyIncremental:    hot,
								VerifyIncrementalSet: true,
							})
							defer hc.Close()
							if hot {
								if hc.win.pipeline.lastVerifyErr != nil {
									t.Fatalf("B-R3-P1-2(%s) init VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
								}
								switch mode {
								case "preflight_sc":
									// Mark target VS dirtyPostLayout with unchanged window/spec so
									// tryShortCircuitFromExistingState would normally fire if forceStep1 were absent.
									tr := hc.liveTree()
									if vsID, err := tr.lookupByID("br4-p12-target-vs"); err == nil {
										tr.markDirty(tr.arena.resolve(vsID), dirtyPostLayout)
									}
									hc.Run(func(any) { trip.Set(true) })
								case "window_sc":
									// Enqueue no-op ScrollToY(0) so cmdAppliedNodes bypasses preflight
									// and tryShortCircuitMountedWindow would normally fire if forceStep1 were absent.
									hc.win.Run(func(cx *Cx) {
										trip.Set(true)
										ctrl2.ScrollToY(cx, 0, ScrollOptions{})
									})
									hc.Frame()
								default:
									hc.Run(func(any) { trip.Set(true) })
								}
								if hc.win.pipeline.lastVerifyErr != nil {
									t.Fatalf("B-R3-P1-2(%s) hot VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
								}
							}
							if _, err := hc.Inspect("br4-p12-fb1"); err != nil {
								t.Fatalf("B-R3-P1-2(%s) hot=%v expected fb1 mounted: %v", name, hot, err)
							}
							if _, err := hc.Inspect("br4-p12-fb2"); err == nil {
								return "fb2"
							}
							if _, err := hc.Inspect("br4-p12-fbtop"); err == nil {
								return "fbtop"
							}
							return "other"
						}
						hotRes, coldRes := runCase(true), runCase(false)
						if hotRes != "fb2" || hotRes != coldRes {
							t.Fatalf("B-R3-P1-2(%s) mismatch: hot=%q cold=%q want fb2", name, hotRes, coldRes)
						}
					})
				}
			}
		}

		// Matrix B: cross-domain clean Overlay (upstream Main VS_1 leaves tombstone g;
		// completely clean separate Overlay holds clean VS_2 with g -> runPostLayoutPhaseForDomain
		// must NOT early-return when hasTombstones==true).
		t.Run("cross_domain_main_tombstone_to_clean_overlay_vs", func(t *testing.T) {
			runCross := func(hot bool) string {
				g, k := NewGlobalKey(), NewGlobalKey()
				trip := NewState(!hot)
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						ErrorBoundary(
							func(*Cx) Element {
								return mkVS(2, nil, func(vc *VirtualScrollContext, idx int) Element {
									if !trip.Get(vc) {
										return Div()
									}
									if idx == 0 {
										return Div().GlobalKey(g)
									}
									panic("br4-p12-main-to-ov-boom")
								})
							},
							func(_ error, _ func()) Element { return Div().ID("br4-p12-cross-fb1").Style(vsBoxStyle(80, 40)) },
						),
						Overlay(OverlaySpec{
							Position: &Point{X: 4, Y: 50},
							Content: func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return ErrorBoundary(
											func(*Cx) Element {
												return mkVS(2, nil, func(_ *VirtualScrollContext, idx int) Element {
													if idx == 0 {
														return Div().GlobalKey(g)
													}
													return Div().GlobalKey(k)
												})
											},
											func(_ error, _ func()) Element { return Div().GlobalKey(k).ID("br4-p12-cross-fb2") },
										)
									},
									func(_ error, _ func()) Element { return Div().ID("br4-p12-cross-fbtop") },
								)
							},
						}),
					),
					Width:                120,
					Height:               140,
					VerifyIncremental:    hot,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				if hot {
					hc.Run(func(any) { trip.Set(true) })
					if hc.win.pipeline.lastVerifyErr != nil {
						t.Fatalf("B-R3-P1-2(cross_domain) hot VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
					}
				}
				if _, err := hc.Inspect("br4-p12-cross-fb2"); err == nil {
					return "fb2"
				}
				if _, err := hc.Inspect("br4-p12-cross-fbtop"); err == nil {
					return "fbtop"
				}
				return "other"
			}
			if h, c := runCross(true), runCross(false); h != "fb2" || h != c {
				t.Fatalf("B-R3-P1-2(cross_domain) mismatch: hot=%q cold=%q want fb2", h, c)
			}
		})

		// Matrix C: in-row EB_row catches same-frame tombstone g inside vBuildReuse and
		// commits Step 1 normally without escaping (hits rowChanged=true in reconcileVirtualRowStep1).
		for _, inOverlay := range []bool{false, true} {
			name := "inrow_eb_catches_tombstone_main"
			if inOverlay {
				name = "inrow_eb_catches_tombstone_overlay"
			}
			t.Run(name, func(t *testing.T) {
				runInRow := func(hot bool) (bool, bool) {
					g := NewGlobalKey()
					trip := NewState(!hot)
					buildBody := func() Element {
						up := ErrorBoundary(
							func(*Cx) Element {
								return mkVS(2, nil, func(vc *VirtualScrollContext, idx int) Element {
									if !trip.Get(vc) {
										return Div()
									}
									if idx == 0 {
										return Div().GlobalKey(g)
									}
									panic("br4-p12-inrow-up-boom")
								})
							},
							func(_ error, _ func()) Element { return Div().ID("br4-p12-inrow-fb1").Style(vsBoxStyle(80, 40)) },
						)
						down := mkVS(1, nil, func(*VirtualScrollContext, int) Element {
							return ErrorBoundary(
								func(*Cx) Element { return Div().GlobalKey(g).ID("br4-p12-inrow-g") },
								func(_ error, _ func()) Element { return Div().ID("br4-p12-inrow-rowfb") },
							)
						})
						return Column(up, down)
					}
					root := buildBody()
					if inOverlay {
						root = Overlay(OverlaySpec{
							Position: &Point{X: 4, Y: 4},
							Content:  func(*Cx) Element { return buildBody() },
						})
					}
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root:                 root,
						Width:                120,
						Height:               120,
						VerifyIncremental:    hot,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					if hot {
						hc.Run(func(any) { trip.Set(true) })
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("B-R3-P1-2(%s) hot VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
						}
					}
					_, errG := hc.Inspect("br4-p12-inrow-g")
					_, errFB := hc.Inspect("br4-p12-inrow-rowfb")
					return errG != nil, errFB == nil
				}
				hGone, hFB := runInRow(true)
				cGone, cFB := runInRow(false)
				if !hGone || !hFB || hGone != cGone || hFB != cFB {
					t.Fatalf("B-R3-P1-2(%s) mismatch: hot=(gone=%v,fb=%v) cold=(gone=%v,fb=%v)", name, hGone, hFB, cGone, cFB)
				}
			})
		}

		// Direct unit edge checks for virtualScrollDirectShellHitsTombstone / nonDeferredShellHitsTombstone.
		gkEdge := NewGlobalKey()
		tomb := map[GlobalKey]struct{}{gkEdge: {}}
		if virtualScrollDirectShellHitsTombstone(nil, nil, tomb) {
			t.Fatal("nil tree/node must return false")
		}
		trEdge := newTreeStore(NewApp())
		plainN := trEdge.arena.alloc()
		if virtualScrollDirectShellHitsTombstone(trEdge, plainN, tomb) {
			t.Fatal("non-VS node without virtualCold must return false")
		}
		if nonDeferredShellHitsTombstone(nil, tomb) {
			t.Fatal("nil node must return false")
		}
	})
}
