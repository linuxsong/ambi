package core

import (
	"errors"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestVirtualScrollR1P0GateBTwoSiblingRollback(t *testing.T) {
	trigger := NewState(false)
	c1Version := NewState(0)
	gkC1 := NewGlobalKey()
	refC1 := NewRef()
	gateROSeen := 0
	gateBPanicked := false
	tripped := false
	c1Stage2Runs := 0
	var caught error
	app := NewApp()

	c0Comp := NewComputed(func(rc ReadContext) int {
		if trigger.Get(rc) {
			if IsVerifyReadOnly(rc) && !tripped {
				gateROSeen++
				return 0 // Pass Phase A read-only check so C0 enters vBuildReuse + Gate B
			}
			tripped = true
			gateBPanicked = true
			panic("gate-b-c0-boom")
		}
		return 0
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Column(
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = c0Comp.Get(vc)
							return Div().ID("c0-row")
						},
					}).ID("c0").Style(vsBoxStyle(120, 20))
				},
				func(_ error, _ func()) Element { return Div().ID("c0-fb") },
			).OnError(func(err error) { caught = err }),
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					v := c1Version.Get(vc)
					if v > 0 {
						return Div(
							Func(func(cx *Cx) Element {
								if !app.isVerifyReadOnly() {
									c1Stage2Runs++
								}
								return Text("c1-v" + strconv.Itoa(v))
							}),
						).GlobalKey(gkC1).Ref(refC1).ID("c1-row")
					}
					return Div(Text("c1-v0")).ID("c1-row")
				},
			}).ID("c1").Style(vsBoxStyle(120, 20)),
		),
		Width:                160,
		Height:               80,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	hc.Run(func(any) {
		hc.app.Batch(func() {
			trigger.Set(true)
			c1Version.Set(1)
		})
	})

	if gateROSeen == 0 || !gateBPanicked {
		t.Fatalf("expected C0 to pass Phase A read-only check and panic in writable Gate B (roSeen=%d, panicked=%v)", gateROSeen, gateBPanicked)
	}
	if c1Stage2Runs != 1 {
		t.Fatalf("expected C1 Stage 2 to run exactly once without collateral rollback from C0 Gate B panic, got c1Stage2Runs=%d", c1Stage2Runs)
	}
	if caught == nil || !strings.Contains(caught.Error(), "gate-b-c0-boom") {
		t.Fatalf("expected C0 ErrorBoundary to catch gate-b-c0-boom, got %v", caught)
	}
	if _, err := hc.Inspect("c0-fb"); err != nil {
		t.Fatalf("expected c0-fb fallback rendered: %v", err)
	}
	if _, err := hc.Inspect("c1-row"); err != nil {
		t.Fatalf("expected C1 rebuilt cleanly on restart: %v", err)
	}
	tree := hc.liveTree()
	c1Node, err := tree.lookupByID("c1")
	if err != nil {
		t.Fatalf("c1 node not found: %v", err)
	}
	c1VS := tree.arena.resolve(c1Node)
	if len(c1VS.virtualCold().mountedRows) != 1 {
		t.Fatalf("c1 mountedRows = %d, want 1", len(c1VS.virtualCold().mountedRows))
	}
	liveRowID := c1VS.virtualCold().mountedRows[0].nodeID
	if refC1.NodeID() != liveRowID {
		t.Fatalf("refC1 owner = %d, want %d", refC1.NodeID(), liveRowID)
	}
	if got := tree.globalKeys[scopedGlobalKey{hostID: c1VS.id, key: gkC1}]; got != liveRowID {
		t.Fatalf("c1 globalKey owner = %d, want %d", got, liveRowID)
	}
	for sgk, id := range tree.globalKeys {
		if n := tree.arena.resolve(id); n == nil || n.flags&flagDead != 0 {
			t.Fatalf("leaked dead globalKey %+v -> %d", sgk, id)
		}
	}
	for r, id := range tree.refs {
		if n := tree.arena.resolve(id); n == nil || n.flags&flagDead != 0 {
			t.Fatalf("leaked dead ref %p -> %d", r, id)
		}
	}

	// Also verify C0 Stage 2 panic aborts untouched sibling C1 Stage 1 newSub (!txs[1].started).
	t.Run("c0_stage2_panic_aborts_untouched_c1_stage1_sub", func(t *testing.T) {
		tripS2 := NewState(false)
		c1Tick := NewState(0)
		var s2Caught error
		hcS2 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if tripS2.Get(vc) {
									return Func(func(*Cx) Element { panic("c0-stage2-boom") })
								}
								return Div().ID("s2-c0-ok")
							},
						}).Style(vsBoxStyle(80, 20))
					},
					func(_ error, _ func()) Element { return Div().ID("s2-c0-fb") },
				).OnError(func(err error) { s2Caught = err }),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						return Div(Text(strconv.Itoa(c1Tick.Get(vc)))).ID("s2-c1-row")
					},
				}).Style(vsBoxStyle(80, 20)),
			),
			Width:                100,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcS2.Close()

		hcS2.Run(func(any) {
			hcS2.app.Batch(func() {
				tripS2.Set(true)
				c1Tick.Set(1)
			})
		})
		if s2Caught == nil || !strings.Contains(s2Caught.Error(), "c0-stage2-boom") {
			t.Fatalf("expected c0-stage2-boom caught, got %v", s2Caught)
		}
		if _, err := hcS2.Inspect("s2-c0-fb"); err != nil {
			t.Fatalf("expected s2-c0-fb rendered: %v", err)
		}
		if _, err := hcS2.Inspect("s2-c1-row"); err != nil {
			t.Fatalf("expected s2-c1-row rebuilt cleanly: %v", err)
		}
	})
}

func TestVirtualScrollR1P0BudgetTruncationFullHandleAudit(t *testing.T) {
	t.Run("overlay_512_truncation_preserves_anchor_ref_and_detects_dup", func(t *testing.T) {
		anchorRef := NewRef()
		dupRef := NewRef()
		mainTick := NewState(0)
		ovTick := NewState(0)
		dupInMain := NewState(false)
		var ovCaught error
		var anchoredPlaced bool

		makeBatch := func(count int, tick *State[int], withRef, withDup bool) Element {
			children := make([]Element, count)
			for i := range count {
				idx := i
				children[i] = VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						_ = tick.Get(vc)
						if idx == 0 && withRef {
							return Div().Ref(anchorRef).ID("ov-anchor-target")
						}
						if idx == 1 && withDup {
							return Div().Ref(dupRef).ID("ov-dup-target")
						}
						return Div()
					},
				}).Style(vsBoxStyle(10, 4))
			}
			return Column(children...)
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					if dupInMain.Get(cx) {
						return Div().Ref(dupRef).ID("main-dup-ref")
					}
					return Div().ID("main-clean-ref")
				}),
				makeBatch(256, mainTick, false, false),
				Overlay(OverlaySpec{
					Position: &Point{X: 1, Y: 1},
					Content: func(*Cx) Element {
						return makeBatch(256, mainTick, false, false)
					},
				}),
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Position: &Point{X: 2, Y: 2},
							Content: func(*Cx) Element {
								return makeBatch(257, ovTick, true, true)
							},
						})
					},
					func(_ error, _ func()) Element { return Div().ID("ov-trunc-fb") },
				).OnError(func(err error) { ovCaught = err }),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					OnPlaced: func(_ *Cx, _ PlacedOverlay) {
						anchoredPlaced = true
					},
					Content: func(*Cx) Element {
						return Div().ID("anchored-popup").Style(vsBoxStyle(20, 10))
					},
				}),
			),
			Width:                200,
			Height:               200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Frame()
		hc.Frame()
		if !anchorRef.NodeID().Valid() || !anchoredPlaced {
			t.Fatalf("expected anchorRef bound and anchored popup placed: ref=%d placed=%v", anchorRef.NodeID(), anchoredPlaced)
		}

		anchoredPlaced = false
		hc.Run(func(any) {
			hc.app.Batch(func() {
				mainTick.Set(1)
				ovTick.Set(1)
			})
		})
		if !anchorRef.NodeID().Valid() {
			t.Fatal("Overlay >512 Stage 2 truncation dropped anchorRef from ovPendingRefs")
		}
		if _, err := hc.Inspect("anchored-popup"); err != nil {
			t.Fatalf("OverlayAnchorRef popup detached after >512 truncation: %v", err)
		}

		hc.Frame()
		hc.Frame()
		hc.Run(func(any) {
			hc.app.Batch(func() {
				mainTick.Set(2)
				ovTick.Set(2)
				dupInMain.Set(true)
			})
		})
		if !errors.Is(ovCaught, errDuplicateRef) {
			t.Fatalf("expected errDuplicateRef caught on truncated Overlay, got %v", ovCaught)
		}
	})

	t.Run("main_512_nested_truncation_shell_vs_leaving_row_conflict", func(t *testing.T) {
		sharedRef := NewRef()
		emitInShell := NewState(false)
		tick := NewState(0)
		var caught error
		ctrlLeaf := NewScrollController()
		ctrlGate2 := NewScrollController()
		ctrlGate3 := NewScrollController()

		makeGate := func(ctrl *ScrollController, id string) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  4,
				ItemExtent: 4,
				Controller: ctrl,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID(id).Style(vsBoxStyle(10, 4))
		}

		sibs := make([]Element, 512)
		for i := range 512 {
			idx := i
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					tv := tick.Get(vc)
					if idx == 0 && tv > 0 {
						return makeGate(ctrlGate2, "gate2-vs")
					}
					if idx == 256 && tv > 0 {
						return makeGate(ctrlGate3, "gate3-vs")
					}
					return Div()
				},
			}).Style(vsBoxStyle(10, 4))
		}

		leaf := ErrorBoundary(
			func(*Cx) Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  4,
					ItemExtent: 10,
					Controller: ctrlLeaf,
					BuildItem: func(vc *VirtualScrollContext, idx int) Element {
						if idx == 0 {
							return Div().Ref(sharedRef).ID("leaf-row0")
						}
						return Div()
					},
				}).ID("leaf-vs").Style(vsBoxStyle(20, 10))
			},
			func(_ error, _ func()) Element { return Div().ID("leaf-fb") },
		).OnError(func(err error) { caught = err })

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					if emitInShell.Get(cx) {
						return Div().Ref(sharedRef).ID("shell-dup-512")
					}
					return Div().ID("shell-ok-512")
				}),
				Column(sibs...),
				leaf,
			),
			Width:                100,
			Height:               2400,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		for range 4 {
			hc.Frame()
		}
		if !sharedRef.NodeID().Valid() {
			t.Fatal("expected leaf-row0 sharedRef mounted")
		}

		hc.Run(func(any) {
			hc.app.Batch(func() {
				emitInShell.Set(true)
				tick.Set(1)
				baseCx := hc.win.pipeline.tree.baseCx()
				ctrlGate2.ScrollToY(baseCx, 8, ScrollOptions{})
				ctrlGate3.ScrollToY(baseCx, 8, ScrollOptions{})
				ctrlLeaf.ScrollToY(baseCx, 30, ScrollOptions{})
			})
		})
		if !errors.Is(caught, errDuplicateRef) {
			t.Fatalf("expected Shell vs leavingRows conflict under >512 truncation to catch errDuplicateRef, got %v", caught)
		}
	})

	t.Run("overflow_256_audits_dirty_nested_virtual_scroll_handles", func(t *testing.T) {
		nestedRef := NewRef()
		dupInShell := NewState(false)
		tickAll := NewState(0)
		nestedTick := NewState(0)
		var caught error
		var anchoredPlaced bool

		sibs := make([]Element, 257)
		for i := range 257 {
			idx := i
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 10,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if idx == 0 {
						return ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 10,
									BuildItem: func(nvc *VirtualScrollContext, _ int) Element {
										_ = nestedTick.Get(nvc)
										return Div().Ref(nestedRef).ID("nested-under-256")
									},
								}).Style(vsBoxStyle(20, 10))
							},
							func(_ error, _ func()) Element { return Div().ID("nested-256-fb") },
						).OnError(func(err error) { caught = err })
					}
					_ = tickAll.Get(vc)
					return Div()
				},
			}).Style(vsBoxStyle(20, 10))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					if dupInShell.Get(cx) {
						return Div().Ref(nestedRef).ID("shell-nested-dup")
					}
					return Div().ID("shell-nested-ok")
				}),
				Column(sibs...),
				Overlay(OverlaySpec{
					AnchorRef: nestedRef,
					Placement: OverlayBelow,
					OnPlaced:  func(_ *Cx, _ PlacedOverlay) { anchoredPlaced = true },
					Content:   func(*Cx) Element { return Div().ID("nested-anchor-ov").Style(vsBoxStyle(10, 10)) },
				}),
			),
			Width:                100,
			Height:               100,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		for range 4 {
			hc.Frame()
		}
		if !nestedRef.NodeID().Valid() || !anchoredPlaced {
			t.Fatalf("expected nestedRef bound and anchored overlay placed: ref=%d placed=%v", nestedRef.NodeID(), anchoredPlaced)
		}

		hc.Run(func(any) {
			hc.app.Batch(func() {
				tickAll.Set(1)
				nestedTick.Set(1)
			})
		})
		if !nestedRef.NodeID().Valid() {
			t.Fatal(">256 overflow lost nested VirtualScroll Ref from domain handle maps")
		}
		hc.Frame()
		hc.Run(func(any) {
			hc.app.Batch(func() {
				tickAll.Set(2)
				nestedTick.Set(2)
				dupInShell.Set(true)
			})
		})
		if !errors.Is(caught, errDuplicateRef) {
			t.Fatalf("expected >256 overflow nested VirtualScroll Ref conflict caught, got %v", caught)
		}
	})

	t.Run("depth_16_truncation_audits_work_and_audit_only", func(t *testing.T) {
		deepRef := NewRef()
		dupInShell := NewState(false)
		var deepCaught error

		var makeNested func(level int) Element
		makeNested = func(level int) Element {
			if level == maxVirtualScrollNestDepth {
				return ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 10,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								return Div().Ref(deepRef).ID("deep-16-row")
							},
						}).Style(vsBoxStyle(20, 10))
					},
					func(_ error, _ func()) Element { return Div().ID("deep-16-fb") },
				).OnError(func(err error) { deepCaught = err })
			}
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return makeNested(level + 1)
				},
			}).Style(vsBoxStyle(20, 20))
		}

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					if dupInShell.Get(cx) {
						return Div().Ref(deepRef).ID("shell-deep-dup")
					}
					return Div().ID("shell-deep-ok")
				}),
				makeNested(0),
			),
			Width:                60,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { dupInShell.Set(true) })
		if deepCaught != nil {
			t.Fatalf("depth 16 unmounted container should not collide, got %v", deepCaught)
		}
		if !deepRef.NodeID().Valid() {
			t.Fatal("expected shell deepRef bound")
		}

		// Also verify depth >= 16 truncation audit conflict path when a depth-16 host has a live row.
		deepVS := hc.liveTree().rootNode()
		for range maxVirtualScrollNestDepth + 1 {
			nextVS := findFirstVirtualScrollNode(deepVS)
			if nextVS == nil {
				t.Fatal("expected depth-16 VirtualScroll host")
			}
			if nextVS == deepVS {
				if len(deepVS.children) == 0 {
					t.Fatal("expected nested row while descending to depth 16")
				}
				nextVS = findFirstVirtualScrollNode(deepVS.children[0])
			}
			deepVS = nextVS
		}
		fakeRow := hc.liveTree().arena.alloc()
		fakeRow.kind = kindDiv
		fakeRow.parentPtr = deepVS
		fakeRow.ensureCold().ref = deepRef
		deepVS.children = append(deepVS.children, fakeRow)
		deepVS.virtualCold().mountedRows = append(deepVS.virtualCold().mountedRows, virtualRowEntry{
			index:   0,
			rowKind: vRowInt,
			nodeID:  fakeRow.id,
		})
		hc.Run(func(any) {
			// Mark deepVS dirtyPostLayout so subDirtyPostLayout bubbles through depth 0..15
			// (all shortCircuit), advancing the level loop to depth == maxVirtualScrollNestDepth
			// where auditAndCommitTruncatedContainers runs and catches the conflict.
			hc.liveTree().markDirty(deepVS, dirtyPostLayout)
			hc.liveTree().markDirty(hc.liveTree().rootNode(), dirtyReconcile)
		})
		if !errors.Is(deepCaught, errDuplicateRef) {
			t.Fatalf("expected depth-16 live-row Ref conflict caught, got %v", deepCaught)
		}
	})
}

func TestVirtualScrollR1P0OverflowCheckOnlyComputedNoStarvation(t *testing.T) {
	src := NewState(1)
	derived := NewComputed(func(rc ReadContext) int {
		return src.Get(rc) * 10
	})
	lastVal := 0

	children := make([]Element, 257)
	for i := range 257 {
		idx := i
		children[i] = VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 4,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				val := derived.Get(vc)
				if idx == 256 && !IsVerifyReadOnly(vc) {
					lastVal = val
				}
				return Div(Text(strconv.Itoa(val))).ID("co-" + strconv.Itoa(idx))
			},
		}).Style(vsBoxStyle(40, 4))
	}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Column(children...),
		Width:                60,
		Height:               1200,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	if lastVal != 10 {
		t.Fatalf("initial V_256 lastVal = %d, want 10", lastVal)
	}

	hc.Run(func(any) { src.Set(2) })
	if !hc.win.pipeline.hasUnsettledFrameWork() {
		t.Fatal("expected hasUnsettledFrameWork() == true for 257th check-only overflow container")
	}
	if lastVal != 10 {
		t.Fatalf("expected V_256 deferred to next frame, got lastVal = %d", lastVal)
	}
	hc.Frame()
	if lastVal != 20 {
		t.Fatalf("V_256 starved on next frame: lastVal = %d, want 20", lastVal)
	}
	if hc.win.pipeline.hasUnsettledFrameWork() {
		t.Fatal("expected settled after second frame")
	}
}

func TestVirtualScrollR1P1SteadyWindowItemKeyAndMultiScrollCmds(t *testing.T) {
	t.Run("steady_window_evaluates_item_key_only_for_entering_rows", func(t *testing.T) {
		app := NewApp()
		ctrl := NewScrollController()
		keyCalls := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  50,
				ItemExtent: 10,
				Overscan:   0,
				Controller: ctrl,
				ItemKey: func(i int) string {
					if !app.isVerifyReadOnly() {
						keyCalls++
					}
					return "row-" + strconv.Itoa(i)
				},
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					return Div(Text(strconv.Itoa(i))).ID("r")
				},
			}).ID("vs-key").Style(vsBoxStyle(100, 200)),
			Width:                120,
			Height:               220,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if keyCalls != 20 {
			t.Fatalf("initial keyCalls = %d, want 20", keyCalls)
		}
		keyCalls = 0
		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 10, ScrollOptions{}) })
		if keyCalls != 1 {
			t.Fatalf("single-row forward scroll keyCalls = %d, want 1", keyCalls)
		}

		keyCalls = 0
		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{}) })
		if keyCalls != 1 {
			t.Fatalf("single-row backward scroll keyCalls = %d, want 1", keyCalls)
		}
	})

	t.Run("steady_window_duplicate_key_backward_scroll_matches_oracle", func(t *testing.T) {
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  10,
				ItemExtent: 20,
				Overscan:   0,
				Controller: ctrl,
				ItemKey: func(i int) string {
					if i == 0 || i == 2 {
						return "dup-key"
					}
					return "k-" + strconv.Itoa(i)
				},
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					return Div(Text(strconv.Itoa(i))).ID("r")
				},
			}).ID("vs-dup-back").Style(vsBoxStyle(100, 60)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 40, ScrollOptions{}) })
		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{}) })
		vs := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		rows := vs.virtualCold().mountedRows
		if rows[0].rowKind != vRowKey || rows[2].rowKind != vRowTempIdx {
			t.Fatalf("unexpected rowKinds after backward dup fallback: %+v", rows)
		}

		// Forward scroll entering duplicate key (prevIdx < i -> vRowTempIdx) and leaving-row key reuse.
		ctrlFwd := NewScrollController()
		hcFwd := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  6,
				ItemExtent: 20,
				Overscan:   0,
				Controller: ctrlFwd,
				ItemKey: func(i int) string {
					switch i {
					case 0, 2:
						return "reuse-leaving"
					case 3, 4:
						return "dup-fwd"
					default:
						return "u-" + strconv.Itoa(i)
					}
				},
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					return Div(Text(strconv.Itoa(i))).ID("rf-" + strconv.Itoa(i))
				},
			}).ID("vs-dup-fwd").Style(vsBoxStyle(100, 40)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcFwd.Close()

		// Window [0, 1] -> [1, 2]: row 0 leaves with "reuse-leaving", row 2 enters and reuses it.
		hcFwd.Run(func(any) { ctrlFwd.ScrollToY(hcFwd.win.pipeline.tree.baseCx(), 20, ScrollOptions{}) })
		// Window [1, 2] -> [2, 3] -> [3, 4]: row 3 kept with "dup-fwd", row 4 enters with duplicate "dup-fwd".
		hcFwd.Run(func(any) { ctrlFwd.ScrollToY(hcFwd.win.pipeline.tree.baseCx(), 40, ScrollOptions{}) })
		hcFwd.Run(func(any) { ctrlFwd.ScrollToY(hcFwd.win.pipeline.tree.baseCx(), 60, ScrollOptions{}) })
		vsFwd := findFirstVirtualScrollNode(hcFwd.liveTree().rootNode())
		fwdRows := vsFwd.virtualCold().mountedRows
		if len(fwdRows) != 2 || fwdRows[0].rowKind != vRowKey || fwdRows[1].rowKind != vRowTempIdx {
			t.Fatalf("unexpected rowKinds after forward dup fallback: %+v", fwdRows)
		}
	})

	t.Run("same_frame_multi_scroll_commands_compose_without_overwriting", func(t *testing.T) {
		ctrl := NewScrollController()
		refRow2 := NewRef()
		refRow4 := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  40,
				ItemExtent: 20,
				Overscan:   5,
				Controller: ctrl,
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					d := Div(Text(strconv.Itoa(i))).ID("m-" + strconv.Itoa(i))
					if i == 2 {
						d = d.Ref(refRow2)
					}
					if i == 4 {
						d = d.Ref(refRow4)
					}
					return d
				},
			}).ID("vs-multi").Style(vsBoxStyle(100, 60)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			refRow4.ScrollIntoView(cx, ScrollOptions{})
			ctrl.ScrollBy(cx, Point{Y: 15}, ScrollOptions{})
		})
		if got := ctrl.Offset().Y; got != 55 {
			t.Fatalf("ScrollIntoView + ScrollBy offset.Y = %v, want 55", got)
		}

		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToY(cx, 100, ScrollOptions{})
			refRow2.ScrollIntoView(cx, ScrollOptions{})
		})
		if got := ctrl.Offset().Y; got != 40 {
			t.Fatalf("ScrollTo + ScrollIntoView offset.Y = %v, want 40", got)
		}

		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToY(cx, 0, ScrollOptions{})
			refRow4.ScrollIntoView(cx, ScrollOptions{})
			ctrl.ScrollToIndex(cx, 10, ScrollOptions{})
		})
		if got := ctrl.Offset().Y; got != 160 {
			t.Fatalf("ScrollIntoView + ScrollToIndex(10) offset.Y = %v, want 160", got)
		}
	})
}

func TestVirtualScrollR1P1OverlayHostDomainAndNestedFailingHost(t *testing.T) {
	t.Run("p1_3_clean_v1_overlay_host_vs_dirty_v2_and_leaving_row_migration", func(t *testing.T) {
		gkInactive := NewGlobalKey()
		gkActive := NewGlobalKey()
		unboundRef := NewRef()
		v2Mode := NewState(0)
		ebReset := NewState(0)
		var caught []error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				rk := ebReset.Get(cx)
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								return Div(
									GlobalKeyed(gkInactive, Overlay(OverlaySpec{
										AnchorRef: unboundRef,
										Content:   func(*Cx) Element { return Div() },
									})),
								)
							}
							return Div(
								GlobalKeyed(gkActive, Overlay(OverlaySpec{
									Position: &Point{X: 10, Y: 10},
									Content:  func(*Cx) Element { return Div().Style(vsBoxStyle(10, 10)) },
								})),
							)
						},
					}).ID("v1-ov").Style(vsBoxStyle(100, 40)),
					ErrorBoundary(
						func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									switch v2Mode.Get(vc) {
									case 1:
										return Div().GlobalKey(gkInactive)
									case 2:
										return Div().GlobalKey(gkActive)
									default:
										return Div().ID("v2-ok")
									}
								},
							}).ID("v2-ov").Style(vsBoxStyle(100, 20))
						},
						func(_ error, _ func()) Element { return Div().ID("v2-ov-fb") },
					).Key("eb-"+strconv.Itoa(rk)).OnError(func(err error) { caught = append(caught, err) }),
				)
			}),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		rendersBefore := hc.Counters().Renders
		hc.Run(func(any) { v2Mode.Set(1) })
		if hc.Counters().Renders != rendersBefore {
			t.Fatalf("expected non-full-audit frame, renders %d -> %d", rendersBefore, hc.Counters().Renders)
		}
		if len(caught) != 1 || !errors.Is(caught[0], errDuplicateGlobalKey) {
			t.Fatalf("expected inactive Overlay host GK conflict, got %v", caught)
		}

		hc.Run(func(any) {
			hc.app.Batch(func() {
				v2Mode.Set(0)
				ebReset.Set(1)
			})
		})
		rendersBefore = hc.Counters().Renders
		hc.Run(func(any) { v2Mode.Set(2) })
		if hc.Counters().Renders != rendersBefore {
			t.Fatalf("expected non-full-audit frame, renders %d -> %d", rendersBefore, hc.Counters().Renders)
		}
		if len(caught) != 2 || !errors.Is(caught[1], errDuplicateGlobalKey) {
			t.Fatalf("expected active Overlay host GK conflict, got %v", caught)
		}

		gkMigrate := NewGlobalKey()
		ctrl := NewScrollController()
		hcMig := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  6,
				ItemExtent: 20,
				Overscan:   0,
				Controller: ctrl,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					if idx == 0 || idx == 3 {
						return Div(
							GlobalKeyed(gkMigrate, Overlay(OverlaySpec{
								Position: &Point{X: 15, Y: 15},
								Content:  func(*Cx) Element { return Div(Text("moved-" + strconv.Itoa(idx))).ID("mig-ov-content") },
							})),
						)
					}
					return Div()
				},
			}).ID("vs-mig").Style(vsBoxStyle(100, 40)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcMig.Close()

		vsMig := findFirstVirtualScrollNode(hcMig.liveTree().rootNode())
		origOvID := hcMig.liveTree().globalKeys[scopedGlobalKey{hostID: vsMig.id, key: gkMigrate}]
		if !origOvID.Valid() {
			t.Fatal("expected initial migrated overlay host registered")
		}
		hcMig.Run(func(any) { ctrl.ScrollToY(hcMig.win.pipeline.tree.baseCx(), 40, ScrollOptions{}) })
		if got := hcMig.liveTree().globalKeys[scopedGlobalKey{hostID: vsMig.id, key: gkMigrate}]; got != origOvID {
			t.Fatalf("leaving-row GlobalKeyed Overlay did not migrate: got=%d want=%d", got, origOvID)
		}
	})

	t.Run("p1_4_nested_failing_host_audit_only_and_gate_a_rebuild", func(t *testing.T) {
		for _, mode := range []string{"audit_only", "gate_a_rebuild"} {
			t.Run(mode, func(t *testing.T) {
				sharedRef := NewRef()
				emitShell := NewState(false)
				outerTick := NewState(0)
				var outerErr error
				var innerErr error

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						Func(func(cx *Cx) Element {
							if emitShell.Get(cx) {
								return Div().Ref(sharedRef).ID("shell-p14-dup")
							}
							return Div().ID("shell-p14-ok")
						}),
						ErrorBoundary(
							func(*Cx) Element {
								return VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 40,
									BuildItem: func(ovc *VirtualScrollContext, _ int) Element {
										_ = outerTick.Get(ovc)
										return ErrorBoundary(
											func(*Cx) Element {
												return VirtualScroll(VirtualScrollSpec{
													Axis:       ScrollAxisVertical,
													ItemCount:  1,
													ItemExtent: 20,
													BuildItem: func(_ *VirtualScrollContext, _ int) Element {
														return Div().Ref(sharedRef).ID("inner-vs-ref")
													},
												}).ID("v-inner").Style(vsBoxStyle(80, 30))
											},
											func(_ error, _ func()) Element { return Div().ID("eb-inner-fb") },
										).OnError(func(err error) { innerErr = err })
									},
								}).ID("v-outer").Style(vsBoxStyle(100, 40))
							},
							func(_ error, _ func()) Element { return Div().ID("eb-outer-fb") },
						).OnError(func(err error) { outerErr = err }),
					),
					Width:                120,
					Height:               100,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				hc.Run(func(any) {
					hc.app.Batch(func() {
						emitShell.Set(true)
						if mode == "gate_a_rebuild" {
							outerTick.Set(1)
						}
					})
				})
				if outerErr != nil {
					t.Fatalf("%s: expected EB_outer untouched, got %v", mode, outerErr)
				}
				if !errors.Is(innerErr, errDuplicateRef) {
					t.Fatalf("%s: expected EB_inner to catch errDuplicateRef, got %v", mode, innerErr)
				}
				if _, err := hc.Inspect("eb-inner-fb"); err != nil {
					t.Fatalf("%s: expected eb-inner-fb rendered: %v", mode, err)
				}
				if _, err := hc.Inspect("v-outer"); err != nil {
					t.Fatalf("%s: expected v-outer intact: %v", mode, err)
				}
			})
		}
	})

	t.Run("p1_5_short_circuit_registers_clean_nested_handles", func(t *testing.T) {
		sharedRef := NewRef()
		parentTick := NewState(0)
		nDirtyTick := NewState(0)
		c1Dup := NewState(false)
		var eb0Err error
		var eb1Err error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					_ = parentTick.Get(cx)
					return Div().ID("p15-shell-tick")
				}),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:        ScrollAxisVertical,
							ItemCount:   1,
							ItemExtent:  40,
							DataVersion: 1,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								return Column(
									VirtualScroll(VirtualScrollSpec{
										Axis:        ScrollAxisVertical,
										ItemCount:   1,
										ItemExtent:  20,
										DataVersion: 1,
										BuildItem: func(_ *VirtualScrollContext, _ int) Element {
											return Div().Ref(sharedRef).ID("n0-ref")
										},
									}).Style(vsBoxStyle(80, 20)),
									VirtualScroll(VirtualScrollSpec{
										Axis:        ScrollAxisVertical,
										ItemCount:   1,
										ItemExtent:  20,
										DataVersion: 1,
										BuildItem: func(nvc *VirtualScrollContext, _ int) Element {
											return Div(Text(strconv.Itoa(nDirtyTick.Get(nvc)))).ID("n-dirty-row")
										},
									}).Style(vsBoxStyle(80, 20)),
								)
							},
						}).ID("c0-sc").Style(vsBoxStyle(100, 40))
					},
					func(_ error, _ func()) Element { return Div().ID("eb0-fb") },
				).OnError(func(err error) { eb0Err = err }),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:        ScrollAxisVertical,
							ItemCount:   1,
							ItemExtent:  30,
							DataVersion: 1,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if c1Dup.Get(vc) {
									return Div().Ref(sharedRef).ID("c1-dup-ref")
								}
								return Div().ID("c1-clean")
							},
						}).ID("c1-sc").Style(vsBoxStyle(100, 30))
					},
					func(_ error, _ func()) Element { return Div().ID("eb1-fb") },
				).OnError(func(err error) { eb1Err = err }),
			),
			Width:                120,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) {
			hc.app.Batch(func() {
				parentTick.Set(1)
				nDirtyTick.Set(1)
				c1Dup.Set(true)
			})
		})
		if eb0Err != nil {
			t.Fatalf("expected EB0 intact, got %v", eb0Err)
		}
		if !errors.Is(eb1Err, errDuplicateRef) {
			t.Fatalf("expected EB1 to catch errDuplicateRef, got %v", eb1Err)
		}
		if _, err := hc.Inspect("eb1-fb"); err != nil {
			t.Fatalf("expected eb1-fb rendered: %v", err)
		}
	})
}

func TestVirtualScrollR1P1SubpixelReusePinFocusedUnmountAndStage2PendingOnError(t *testing.T) {
	t.Run("p1_6_subpixel_padding_change_relayouts_reused_row", func(t *testing.T) {
		rowBuilds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:        ScrollAxisVertical,
				ItemCount:   2,
				ItemExtent:  20,
				DataVersion: 1,
				BuildItem: func(vc *VirtualScrollContext, idx int) Element {
					if !IsVerifyReadOnly(vc) {
						rowBuilds++
					}
					return Div(
						Div().ID("subpix-child-" + strconv.Itoa(idx)).Style(NewStyle().Width(40).Height(8.4).Build()),
					).ID("subpix-row-" + strconv.Itoa(idx))
				},
			}).ID("vs-subpix").Focusable(true).Style(
				NewStyle().Width(100).Height(60).PaddingTop(0).FocusFunc(func(s *StyleBuilder) {
					s.PaddingTop(0.4)
				}).Build(),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		buildsBefore := rowBuilds
		before, err := hc.Inspect("subpix-child-0")
		if err != nil {
			t.Fatalf("Inspect before failed: %v", err)
		}
		vsID, err := hc.liveTree().lookupByID("vs-subpix")
		if err != nil {
			t.Fatalf("vs-subpix not found: %v", err)
		}
		hc.Focus(uint64(vsID))
		hc.Frame()
		hc.Frame()
		if rowBuilds != buildsBefore {
			t.Fatalf("expected reused rows without rebuild (vBuildReuse), builds %d -> %d", buildsBefore, rowBuilds)
		}
		after, err := hc.Inspect("subpix-child-0")
		if err != nil {
			t.Fatalf("Inspect after failed: %v", err)
		}
		if after.Bounds.Height == before.Bounds.Height {
			t.Fatalf("expected subpixel height rounding change on reused row: before=%v after=%v", before.Bounds, after.Bounds)
		}
	})

	t.Run("p1_7_pin_focused_unmount_dirties_virtual_scroll", func(t *testing.T) {
		for _, moveToExternal := range []bool{false, true} {
			name := "focus_to_zero"
			if moveToExternal {
				name = "focus_to_external"
			}
			t.Run(name, func(t *testing.T) {
				ctrl := NewScrollController()
				showBtn := NewState(true)
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						Div().ID("ext-focus").Focusable(true).Style(vsBoxStyle(40, 20)),
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  20,
							ItemExtent: 20,
							Overscan:   0,
							PinFocused: true,
							Controller: ctrl,
							BuildItem: func(vc *VirtualScrollContext, idx int) Element {
								if idx == 0 {
									return Div(
										Func(func(cx *Cx) Element {
											if showBtn.Get(cx) {
												return Div().ID("pin-btn").Focusable(true).Style(vsBoxStyle(40, 20))
											}
											return nil
										}),
									).ID("row-0")
								}
								return Div().ID("row-" + strconv.Itoa(idx))
							},
						}).ID("vs-pin").Style(vsBoxStyle(100, 40)),
					),
					Width:                120,
					Height:               100,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				btnID, err := hc.liveTree().lookupByID("pin-btn")
				if err != nil {
					t.Fatalf("pin-btn not found: %v", err)
				}
				extID, _ := hc.liveTree().lookupByID("ext-focus")
				hc.Focus(uint64(btnID))
				hc.Frame()

				hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 200, ScrollOptions{}) })
				vs := findFirstVirtualScrollNode(hc.liveTree().rootNode())
				if vs.virtualCold().pinnedFocusIdx != 0 {
					t.Fatalf("expected pinnedFocusIdx = 0, got %d", vs.virtualCold().pinnedFocusIdx)
				}

				hc.Run(func(any) {
					showBtn.Set(false)
					if moveToExternal {
						hc.Focus(uint64(extID))
					}
				})
				hc.Frame()
				if vs.virtualCold().pinnedFocusIdx != -1 {
					t.Fatalf("%s: expected pinnedFocusIdx cleared to -1 after focus unmount, got %d", name, vs.virtualCold().pinnedFocusIdx)
				}
			})
		}
	})

	t.Run("p1_8_stage2_rollback_drops_pending_on_error_without_ghost_or_double", func(t *testing.T) {
		for _, sharedOuter := range []bool{true, false} {
			name := "separate_outer"
			if sharedOuter {
				name = "shared_outer"
			}
			t.Run(name, func(t *testing.T) {
				trip := NewState(false)
				c0OnErrorCount := 0
				outerOnErrorCount := 0

				c0 := VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						tVal := trip.Get(vc)
						return ErrorBoundary(
							func(*Cx) Element {
								if tVal {
									return Func(func(*Cx) Element { panic("c0-row-boom") })
								}
								return Div().ID("c0-inner-ok")
							},
							func(_ error, _ func()) Element { return Div().ID("c0-inner-fb") },
						).OnError(func(error) { c0OnErrorCount++ })
					},
				}).Style(vsBoxStyle(80, 20))

				c1 := VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if trip.Get(vc) {
							return Func(func(*Cx) Element { panic("c1-stage2-boom") })
						}
						return Div().ID("c1-ok")
					},
				}).Style(vsBoxStyle(80, 20))

				var root Element
				if sharedOuter {
					root = ErrorBoundary(
						func(*Cx) Element { return Column(c0, c1) },
						func(_ error, _ func()) Element { return Div().ID("shared-outer-fb") },
					).OnError(func(error) { outerOnErrorCount++ })
				} else {
					root = Column(
						c0,
						ErrorBoundary(
							func(*Cx) Element { return c1 },
							func(_ error, _ func()) Element { return Div().ID("c1-outer-fb") },
						).OnError(func(error) { outerOnErrorCount++ }),
					)
				}

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root:                 root,
					Width:                120,
					Height:               80,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				hc.Run(func(any) { trip.Set(true) })
				if outerOnErrorCount != 1 {
					t.Fatalf("%s: outerOnErrorCount = %d, want 1", name, outerOnErrorCount)
				}
				wantC0 := 1
				if sharedOuter {
					wantC0 = 0
				}
				if c0OnErrorCount != wantC0 {
					t.Fatalf("%s: c0OnErrorCount = %d, want %d", name, c0OnErrorCount, wantC0)
				}
			})
		}
	})
}

func TestVirtualScrollR1P1ExpiredReadContextVerifyPropsImageFlushAndOverlayGuard(t *testing.T) {
	t.Run("p1_9_expired_context_cycle_detection_and_props_override", func(t *testing.T) {
		var capturedCx *Cx
		var capturedVSCx *VirtualScrollContext
		baseState := NewState(10)
		sel := NewSelector(func(rc ReadContext) int { return baseState.Get(rc) })
		tracker := NewReadTracker()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					capturedCx = cx
					_ = baseState.Get(cx)
					_ = sel.Is(cx, 10)
					tracker.Track(cx, func(rc ReadContext) { _ = baseState.Get(rc) })
					_ = tracker.Version(cx)
					return Div().ID("cap-cx")
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						capturedVSCx = vc
						capturedCx = vc.Cx()
						return Div()
					},
				}).Style(vsBoxStyle(60, 20)),
			),
			Width:                80,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		app := hc.app
		var selfExpiredCx *Computed[int]
		selfExpiredCx = NewComputed(func(rc ReadContext) int {
			_ = baseState.Get(rc)
			return selfExpiredCx.Get(capturedCx)
		})
		var cycleCxPanic any
		func() {
			defer func() { cycleCxPanic = recover() }()
			_ = selfExpiredCx.Get(capturedCx)
		}()
		if cycleCxPanic == nil || !strings.Contains(recoveredToError(cycleCxPanic).Error(), "cycle detected") {
			t.Fatalf("expected cycle panic via expired *Cx, got %v", cycleCxPanic)
		}

		var selfZeroVS *Computed[int]
		selfZeroVS = NewComputed(func(rc ReadContext) int {
			_ = baseState.Get(rc)
			return selfZeroVS.Get(&VirtualScrollContext{})
		})
		var cycleVSPanic any
		func() {
			defer func() { cycleVSPanic = recover() }()
			_ = selfZeroVS.Get(&VirtualScrollContext{})
		}()
		if cycleVSPanic == nil || !strings.Contains(recoveredToError(cycleVSPanic).Error(), "cycle detected") {
			t.Fatalf("expected cycle panic via zero VirtualScrollContext, got %v", cycleVSPanic)
		}

		ps := newPropsSlot(10)
		ps.src.ownerApp = app
		boundComp := NewComputed(func(rc ReadContext) int { return ps.Get(rc) })
		_ = boundComp.Peek()
		unboundComp := NewComputed(func(rc ReadContext) int { return ps.Get(rc) })
		vrc := &verifyReadContext{app: app}
		applyPropsOverride(ps, 99, false, vrc)
		// First exercise adoptActiveVerifyCtx with empty active.checks (returns early).
		unboundEmpty := NewComputed(func(rc ReadContext) int { return ps.Get(rc) })
		unboundSel := NewSelector(func(rc ReadContext) int { return ps.Get(rc) })
		cachedUnbound := NewComputed(func(rc ReadContext) int { return ps.Get(rc) + 1 })
		app.withVerifyReadOnly(vrc, func() {
			if got := unboundEmpty.Get(&VirtualScrollContext{}); got != 99 {
				t.Fatalf("unboundEmpty via zero VirtualScrollContext with empty checks = %d, want 99", got)
			}
			if !IsVerifyReadOnly(capturedCx) {
				t.Fatal("expected IsVerifyReadOnly(expired *Cx) == true during verifyReadOnly")
			}
			if !IsVerifyReadOnly(capturedVSCx) {
				t.Fatal("expected IsVerifyReadOnly(expired *VirtualScrollContext) == true during verifyReadOnly")
			}
			if got := boundComp.Get(capturedCx); got != 99 {
				t.Fatalf("boundComp via expired *Cx = %d, want 99", got)
			}
			if got := boundComp.Get(capturedVSCx); got != 99 {
				t.Fatalf("boundComp via expired *VirtualScrollContext = %d, want 99", got)
			}
			if got := boundComp.Get(&VirtualScrollContext{}); got != 99 {
				t.Fatalf("boundComp via zero VirtualScrollContext = %d, want 99", got)
			}
			if got := unboundComp.Get(&VirtualScrollContext{}); got != 99 {
				t.Fatalf("unboundComp via zero VirtualScrollContext = %d, want 99", got)
			}
			// Now active.checks is non-empty: unbound ReadTracker.Track via zero VirtualScrollContext
			// creates a fresh verifyReadContext with v.checks == nil and adopts active.checks + propsOverrides.
			unboundTracker := NewReadTracker()
			var trackedOverride int
			unboundTracker.Track(&VirtualScrollContext{}, func(rc ReadContext) {
				trackedOverride = ps.Get(rc)
			})
			if trackedOverride != 99 {
				t.Fatalf("unboundTracker.Track via zero VirtualScrollContext = %d, want 99", trackedOverride)
			}
			if got := ps.Get(&VirtualScrollContext{}); got != 99 {
				t.Fatalf("ps.Get via zero VirtualScrollContext = %d, want 99", got)
			}
			// unboundSel also adopts active checks/overrides.
			if !unboundSel.Is(&VirtualScrollContext{}, 99) {
				t.Fatal("unboundSel.Is via zero VirtualScrollContext failed to adopt active checks/overrides")
			}
			// Populate active.checks[&cachedUnbound.core] = 100 (cached result, not sentinel), then
			// evaluate cachedUnbound via zero VirtualScrollContext so adoptActiveVerifyCtx sees an
			// existing non-cycle entry and continues.
			if got := cachedUnbound.Get(vrc); got != 100 {
				t.Fatalf("cachedUnbound via active vrc = %d, want 100", got)
			}
			if got := cachedUnbound.Get(&VirtualScrollContext{}); got != 100 {
				t.Fatalf("cachedUnbound via zero VirtualScrollContext = %d, want 100", got)
			}
			if !sel.Is(capturedCx, 10) || !sel.Is(&VirtualScrollContext{}, 10) {
				t.Fatal("Selector.Is via expired/zero context failed under verifyReadOnly")
			}
			if tracker.Version(capturedCx) != tracker.Version(&VirtualScrollContext{}) {
				t.Fatal("ReadTracker.Version mismatch via expired vs zero context")
			}
		})
	})

	t.Run("p1_10_release_unbound_guard_flushes_pending_image_updates", func(t *testing.T) {
		rgba1 := image.NewRGBA(image.Rect(0, 0, 2, 2))
		rgba1.Set(0, 0, color.RGBA{R: 255, A: 255})
		rgba2 := image.NewRGBA(image.Rect(0, 0, 2, 2))
		rgba2.Set(0, 0, color.RGBA{G: 255, A: 255})
		img := NewImageBuffer(rgba1)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Canvas(func(p *Painter) {
				p.DrawImageBuffer(img, Rect{Width: 10, Height: 10})
			}).ID("img-canvas").Style(vsBoxStyle(20, 20)),
			Width:                40,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		boundState := NewState(1)
		hc.Run(func(any) {
			boundState.src.depBind(hc.app, "test")
		})
		comp := NewComputed(func(rc ReadContext) int {
			v := boundState.Get(rc)
			img.Update(rgba2)
			return v
		})
		canvasID, err := hc.liveTree().lookupByID("img-canvas")
		if err != nil {
			t.Fatalf("img-canvas not found: %v", err)
		}
		canvasNode := hc.liveTree().arena.resolve(canvasID)
		canvasNode.dirty &^= dirtyPaint

		_ = comp.Get(&VirtualScrollContext{})
		if len(hc.app.pendingImageUpdates) != 0 {
			t.Fatalf("pendingImageUpdates not flushed: len=%d", len(hc.app.pendingImageUpdates))
		}
		if canvasNode.dirty&dirtyPaint == 0 {
			t.Fatal("expected canvas node marked dirtyPaint after releaseUnboundGuard flush")
		}
	})

	t.Run("p1_11_resolve_overlay_logical_work_guards_error_boundary", func(t *testing.T) {
		boom := NewState(false)
		derived := NewComputed(func(rc ReadContext) int {
			if boom.Get(rc) {
				panic("check-only-ov-boom")
			}
			return 1
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 5, Y: 5},
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									return Div(Text(strconv.Itoa(derived.Get(vc)))).ID("ov-eb-row")
								},
							}).Style(vsBoxStyle(40, 20))
						},
					})
				},
				func(_ error, _ func()) Element { return Div().ID("ov-eb-fb") },
			),
			Width:                80,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		boom.Set(true)
		var flushPanic any
		var hasWork bool
		func() {
			defer func() { flushPanic = recover() }()
			hasWork = hc.win.hasLogicalWorkForDiscreteFlush()
		}()
		if flushPanic != nil {
			t.Fatalf("hasLogicalWorkForDiscreteFlush panicked instead of guarding ErrorBoundary: %v", flushPanic)
		}
		if !hasWork {
			t.Fatal("expected hasLogicalWorkForDiscreteFlush() == true under ErrorBoundary")
		}
		hc.Frame()
		if _, err := hc.Inspect("ov-eb-fb"); err != nil {
			t.Fatalf("expected ov-eb-fb fallback after Frame: %v", err)
		}
	})
}

func TestVirtualScrollR1P1Blueprint617OverflowPhaseAPanicZeroMutation(t *testing.T) {
	gkOv := NewGlobalKey()
	refOv := NewRef()
	ovfOv := NewOverflowState()
	txtOv := NewTextFieldState("ov-text")
	ctrlOv := NewScrollController()
	tripBatch0 := NewState(false)
	tickAll := NewState(0)
	var caught error

	sibs := make([]Element, 257)
	for i := range 257 {
		idx := i
		if idx == 0 {
			sibs[i] = ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 10,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = tickAll.Get(vc)
							if tripBatch0.Get(vc) {
								panic("batch0-phase-a-boom")
							}
							return Div().ID("b0-ok")
						},
					}).Style(vsBoxStyle(40, 10))
				},
				func(_ error, _ func()) Element { return Div().ID("b0-fb") },
			).OnError(func(err error) { caught = err })
			continue
		}
		sibs[i] = VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 10,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				_ = tickAll.Get(vc)
				if idx == 256 {
					return Column(
						Div().GlobalKey(gkOv).Ref(refOv).ID("ov256-gk-ref"),
						OverflowRow(OverflowRowSpec{State: ovfOv}).Style(vsBoxStyle(20, 4)),
						EditableText(EditableTextSpec{State: txtOv}).Style(vsBoxStyle(20, 4)),
						ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrlOv, Child: Div()}).Style(vsBoxStyle(20, 4)),
					)
				}
				return Div()
			},
		}).Style(vsBoxStyle(40, 10))
	}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Column(sibs...),
		Width:                80,
		Height:               100,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	hc.Frame()

	tree := hc.liveTree()
	if !refOv.NodeID().Valid() || !tree.scrollControllers[ctrlOv].Valid() {
		t.Fatal("expected overflow #256 handles mounted")
	}
	origGKLen := len(tree.globalKeys)
	origRefID := tree.refs[refOv]
	origOvfID := tree.overflowStates[ovfOv]
	origTxtID := tree.textFieldHosts[txtOv].nodeID
	origCtrlID := tree.scrollControllers[ctrlOv]

	p := hc.win.pipeline
	sc := &p.postLayoutScratch
	sc.resetDomain()
	dm := domainHandleMaps{
		frameGKs:        make(map[GlobalKey]NodeID),
		frameRefs:       make(map[*Ref]NodeID),
		ovPendingRefs:   make(map[*Ref]NodeID),
		frameOverflow:   make(map[*OverflowState]NodeID),
		frameText:       make(map[*TextFieldState]NodeID),
		frameScroll:     make(map[*ScrollController]NodeID),
		ovPendingScroll: make(map[*ScrollController]NodeID),
	}
	sc.domainHandles = dm
	sc.domainHandlesReady = true
	batch0 := findFirstVirtualScrollNode(tree.rootNode())
	if batch0 == nil {
		t.Fatal("expected first VirtualScroll node")
	}
	tripBatch0.Set(true)
	tickAll.Set(1)
	pass := vsDFSPassState{
		scopeRoot:              tree.rootNode(),
		scale:                  1,
		requireFullHandleAudit: true,
	}
	var plan virtualContainerPlan
	planCaught := p.planSingleContainerPhaseA(&pass, batch0, &plan)
	if planCaught != nil {
		t.Fatalf("expected planSingleContainerPhaseA to succeed before Stage 1 BuildItem panic, got %v", planCaught)
	}
	phaseACaught := p.buildSingleContainerStage1PhaseA(&plan)
	rollbackSingleVirtualScrollStage1(&plan)
	if phaseACaught == nil {
		t.Fatal("expected Phase A panic on batch0, got nil")
	}
	if len(dm.frameGKs) != 0 || len(dm.frameRefs) != 0 || len(dm.ovPendingRefs) != 0 ||
		len(dm.frameOverflow) != 0 || len(dm.frameText) != 0 || len(dm.frameScroll) != 0 || len(dm.ovPendingScroll) != 0 {
		t.Fatalf("Phase A panic mutated domain handle maps: gks=%d refs=%d ovRefs=%d ovf=%d txt=%d scroll=%d ovScroll=%d",
			len(dm.frameGKs), len(dm.frameRefs), len(dm.ovPendingRefs), len(dm.frameOverflow), len(dm.frameText), len(dm.frameScroll), len(dm.ovPendingScroll))
	}
	if len(tree.globalKeys) != origGKLen || tree.refs[refOv] != origRefID ||
		tree.overflowStates[ovfOv] != origOvfID || tree.textFieldHosts[txtOv].nodeID != origTxtID ||
		tree.scrollControllers[ctrlOv] != origCtrlID {
		t.Fatal("Phase A panic mutated authoritative handle tables")
	}
	sc.resetDomain()

	hc.Frame()
	if caught == nil || !strings.Contains(caught.Error(), "batch0-phase-a-boom") {
		t.Fatalf("expected batch[0] ErrorBoundary to recover Phase A panic, got %v", caught)
	}
}

func TestVirtualScrollR1P2FloatPrecisionFiniteWindowScrollbarDragAndZeroNudge(t *testing.T) {
	t.Run("p2_1_subtraction_budget_forward_and_tail_window", func(t *testing.T) {
		big64 := math.Ldexp(1, 52)
		pow52 := float32(big64)

		idx52Fwd := &blockedExtentIndex{}
		idx52Fwd.rebuild(4, func(i int) float32 {
			return []float32{pow52, 0.75, 0.25, 10}[i]
		})
		var res52 virtualWindowResult
		computeVariableVirtualWindow(&res52, idx52Fwd, 1.0, idx52Fwd.totalExtent(), pow52, float64(pow52), false, 0, nil)
		if len(res52.indices) != 3 || res52.indices[0] != 0 || res52.indices[1] != 1 || res52.indices[2] != 2 {
			t.Fatalf("forward 2^52 subtraction window = %v, want [0 1 2]", res52.indices)
		}

		idx52Rev := &blockedExtentIndex{}
		idx52Rev.rebuild(4, func(i int) float32 {
			return []float32{10, 0.25, 0.75, pow52}[i]
		})
		tail, trunc := idx52Rev.tailWindowFromEnd(big64+1, 10, nil)
		if trunc || len(tail) != 3 || tail[0] != 1 || tail[1] != 2 || tail[2] != 3 {
			t.Fatalf("tailWindowFromEnd(2^52+1) = (%v, %v), want ([1 2 3], false)", tail, trunc)
		}
	})

	t.Run("p2_2_block_prefix_rounding_remainder_continues_scan", func(t *testing.T) {
		pow52 := float32(math.Ldexp(1, 52))
		idx := &blockedExtentIndex{}
		idx.rebuild(66, func(i int) float32 {
			switch i {
			case 0:
				return pow52
			case 64:
				return 10
			case 65:
				return 20
			default:
				return 0.75
			}
		})
		gotIdx, gotRem := idx.firstPositiveAtWithRemain(math.Ldexp(1, 52) + 60)
		if gotIdx != 65 || gotRem != 17.25 {
			t.Fatalf("firstPositiveAtWithRemain(2^52+60) = (%d, %v), want (65, 17.25)", gotIdx, gotRem)
		}
	})

	t.Run("p2_3_non_finite_row_placement_filtered_fixed_and_variable", func(t *testing.T) {
		ctrl := NewScrollController()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  4,
				ItemExtent: 2e38,
				Controller: ctrl,
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					return Div(Text(strconv.Itoa(i))).ID("huge-" + strconv.Itoa(i))
				},
			}).ID("vs-huge").Style(vsBoxStyle(100, 100)),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 3e38, ScrollOptions{}) })
		vs := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		for _, r := range vs.virtualCold().mountedRows {
			rn := hc.liveTree().arena.resolve(r.nodeID)
			if !isFiniteFloat32(rn.bounds.X) || !isFiniteFloat32(rn.bounds.Y) || !isFiniteFloat32(rn.bounds.Width) || !isFiniteFloat32(rn.bounds.Height) {
				t.Fatalf("non-finite row bounds mounted: %+v", rn.bounds)
			}
		}

		vc := &virtualScrollCold{itemCount: 4}
		idx := &blockedExtentIndex{}
		idx.rebuild(4, func(i int) float32 {
			if i == 0 {
				return 1e38
			}
			return 2e38
		})
		win := computeVirtualWindow(vc, idx, 3.5e38, 7e38, 100, 0, 0, 0, false, 1, -1, nil)
		for _, rowIdx := range win.indices {
			if !isFiniteRowPlacement(0, idx.itemOffset(rowIdx), idx.itemExtent(rowIdx), false) {
				t.Fatalf("variable window included non-finite row %d", rowIdx)
			}
		}
		// Variable-extent window where all rows overflow float32 -> empty window.
		winEmpty := computeVirtualWindow(vc, idx, 5e38, 7e38, 100, 0, 0, 0, false, 1, -1, nil)
		if winEmpty.hasWindow || len(winEmpty.indices) != 0 {
			t.Fatalf("expected all-non-finite variable window empty, got %+v", winEmpty)
		}
		// Fixed-extent window trimming non-finite tail (winEnd--) while keeping finite winStart.
		fixedVC := &virtualScrollCold{itemCount: 4, itemExtent: 2e38}
		winFixedTrim := computeVirtualWindow(fixedVC, nil, 0, 8e38, 100, 0, 0, 0, false, 2, -1, nil)
		if !winFixedTrim.hasWindow || winFixedTrim.winEnd >= 2 {
			t.Fatalf("expected fixed window to trim non-finite tail, got %+v", winFixedTrim)
		}
	})

	t.Run("p2_5_scrollbar_drag_float64_no_overflow_ltr_and_rtl", func(t *testing.T) {
		ctrlV := NewScrollController()
		hcV := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  20,
				ItemExtent: 1e37,
				ScrollbarY: ScrollbarVisibilityVisible,
				Controller: ctrlV,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("vs-drag-v").Style(vsBoxStyle(100, 100)),
			Width:                120,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcV.Close()

		hcV.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 5))
		hcV.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 95, 55))
		hcV.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 55))
		hcV.Frame()
		if y := ctrlV.Offset().Y; !isFiniteFloat32(y) || y <= 0 || y >= float32(20)*1e37 {
			t.Fatalf("LTR vertical drag overflowed or stalled: offset.Y=%g", y)
		}
		// Also exercise clampScrollAxis64 low/high/NaN bounds during drag.
		hcV.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 55))
		hcV.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 95, 300))
		hcV.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 95, -200))
		hcV.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, -200))
		hcV.Frame()
		if clampScrollAxis64(math.NaN(), 5, 100) != 5 {
			t.Fatal("clampScrollAxis64(NaN) must clamp to lo")
		}

		ctrlH := NewScrollController()
		hcH := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisHorizontal,
				ItemCount:  20,
				ItemExtent: 1e37,
				ScrollbarX: ScrollbarVisibilityVisible,
				Controller: ctrlH,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("vs-drag-h").Style(NewStyle().Width(100).Height(100).LayoutDirection(LayoutDirectionRightToLeft).Build()),
			Width:                120,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcH.Close()

		hcH.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 95))
		hcH.win.sendPointer(mouseEv(PointerMove, PointerButtonPrimary, 45, 95))
		hcH.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 45, 95))
		hcH.Frame()
		if x := ctrlH.Offset().X; !isFiniteFloat32(x) || x >= 0 || x <= -float32(20)*1e37 {
			t.Fatalf("RTL horizontal drag overflowed or stalled: offset.X=%g", x)
		}
	})

	t.Run("p2_6_scroll_to_index_gt_2pow24_zero_extent_1ulp_nudge", func(t *testing.T) {
		ctrl := NewScrollController()
		const (
			basePos = 16_777_216
			upPos   = 16_777_219
			downPos = 16_777_317
		)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  6,
				Controller: ctrl,
				ItemExtentAt: func(i int) float32 {
					switch i {
					case 0:
						return float32(basePos)
					case 1:
						return float32(upPos - basePos) // exact float64 prefix = 16_777_219 (odd!)
					case 2:
						return 0
					case 3:
						return float32(downPos - upPos) // exact float64 prefix = 16_777_317 (odd!)
					case 4:
						return 0
					default:
						return 500
					}
				},
				BuildItem: func(_ *VirtualScrollContext, i int) Element {
					return Div(Text(strconv.Itoa(i))).ID("z-" + strconv.Itoa(i))
				},
			}).ID("vs-zero-ulp").Style(vsBoxStyle(100, 100)),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { ctrl.ScrollToIndex(hc.win.pipeline.tree.baseCx(), 4, ScrollOptions{}) })
		vs := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		offDown := float64(ctrl.Offset().Y)
		relDown := float64(downPos) - offDown
		if relDown < 0 || relDown > 100 {
			t.Fatalf("down zero-extent target outside [0,100]: off=%v rel=%v", offDown, relDown)
		}
		if vs.virtualCold().pinnedTargetIdx != 4 {
			t.Fatalf("expected pinnedTargetIdx=4, got %d", vs.virtualCold().pinnedTargetIdx)
		}

		// Scroll past upPos first so ScrollToIndex(2) genuinely scrolls upward (pos < viewStart)
		// and exercises the rel < 0 (-1 ULP) nudge branch.
		hc.Run(func(any) { ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 16_777_500, ScrollOptions{}) })
		hc.Run(func(any) { ctrl.ScrollToIndex(hc.win.pipeline.tree.baseCx(), 2, ScrollOptions{}) })
		offUp := float64(ctrl.Offset().Y)
		relUp := float64(upPos) - offUp
		if relUp < 0 || relUp > 100 {
			t.Fatalf("up zero-extent target outside [0,100]: off=%v rel=%v", offUp, relUp)
		}
		if vs.virtualCold().pinnedTargetIdx != 2 {
			t.Fatalf("expected pinnedTargetIdx=2, got %d", vs.virtualCold().pinnedTargetIdx)
		}
		// Edge checks: viewport < 1 ULP leaves target unnudged; cand > maxLogical stays clamped;
		// non-finite target or nextafter overflow returns target unchanged.
		if got := nudgeZeroExtentTargetIntoViewport32(16_777_217, 16_777_317, 16_777_217, 100, 0); got != 16_777_217 {
			t.Fatalf("expected maxLogical bound to prevent nudge, got %v", got)
		}
		if got := nudgeZeroExtentTargetIntoViewport32(16_777_217, 16_777_217.5, 16_777_500, 0.5, 0); got != 16_777_217 {
			t.Fatalf("expected sub-ULP viewport to keep target, got %v", got)
		}
		if got := nudgeZeroExtentTargetIntoViewport32(math.Inf(1), 10, math.Inf(1), 100, 0); !math.IsInf(got, 1) {
			t.Fatalf("expected non-finite target returned unchanged, got %v", got)
		}
		maxF := float64(math.MaxFloat32)
		if got := nudgeZeroExtentTargetIntoViewport32(maxF, maxF*2, maxF*2, 100, 0); got != maxF {
			t.Fatalf("expected non-finite Nextafter32 candidate to return target unchanged, got %v", got)
		}
	})
}

func TestVirtualScrollOracleRowSubDeps(t *testing.T) {
	envKey := NewEnvironmentKey("default-env")
	defaultOnlyKey := NewEnvironmentKey("only-default")
	st := NewState(1)
	comp := NewComputed(func(rc ReadContext) int { return st.Get(rc) + 10 })
	sel := NewSelector(func(rc ReadContext) int { return st.Get(rc) })
	tracker := NewReadTracker()
	themeVal := NewState(LightTheme())
	envVal := NewState("scoped-a")
	cs := NewComponentStyles(ComponentStylesOptions{})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			tracker.Track(cx, func(rc ReadContext) { _ = st.Get(rc) })
			return WithTheme(themeVal.Get(cx),
				WithEnvironment(envKey, envVal.Get(cx),
					WithControlSize(ControlSizeCompact,
						WithComponentStyles(cs,
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 25,
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									c := vc.Cx()
									v := st.Get(vc) + comp.Get(vc)
									if sel.Is(vc, 1) {
										v++
									}
									_ = tracker.Version(vc)
									_ = c.Theme()
									_ = c.LayoutDirection()
									_ = ReadEnvironment(vc, envKey)
									_ = ReadEnvironment(vc, defaultOnlyKey)
									_ = c.ControlSize()
									_ = c.ComponentStyles()
									_ = c.SafeAreaInsets()
									return Div(Text(strconv.Itoa(v + idx))).ID("dep-row-" + strconv.Itoa(idx))
								},
							}).ID("vs-deps").Style(vsBoxStyle(100, 50)),
						),
					),
				),
			)
		}),
		Width:                120,
		Height:               80,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	hc.Run(func(any) { st.Set(2) })
	hc.Run(func(any) { envVal.Set("scoped-b") })
	hc.Run(func(any) { themeVal.Set(DarkTheme()) })
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("live incremental Oracle failed: %v", err)
	}

	mainTree := hc.liveTree()
	refTree := clonePreFrameTree(mainTree)
	mainVS := findFirstVirtualScrollNode(mainTree.rootNode())
	refVS := findFirstVirtualScrollNode(refTree.rootNode())
	mainToRef := refTree.verifyMainToRef
	for k, md := range mainTree.defaultEnvDeps {
		if md != nil {
			refTree.defaultEnvDeps[k] = &sourceCore{ownerApp: mainTree.app, version: md.version}
		}
	}
	for mCur, rCur := mainVS, refVS; mCur != nil && rCur != nil; mCur, rCur = mCur.parentPtr, rCur.parentPtr {
		if mCur.cold == nil {
			continue
		}
		if mCur.cold.theme != nil && mCur.cold.theme.dep != nil {
			rCold := rCur.ensureCold()
			rCold.theme = &themeScopeCold{
				override: mCur.cold.theme.override,
				dep:      &sourceCore{ownerApp: mainTree.app, version: mCur.cold.theme.dep.version},
			}
		}
		if len(mCur.cold.envScopes) > 0 {
			rCold := rCur.ensureCold()
			rCold.envScopes = make([]nodeEnvScope, len(mCur.cold.envScopes))
			for j, entry := range mCur.cold.envScopes {
				if entry.scope != nil {
					var dep *sourceCore
					if entry.scope.dep != nil {
						dep = &sourceCore{ownerApp: mainTree.app, version: entry.scope.dep.version}
					}
					rCold.envScopes[j] = nodeEnvScope{
						scope: &envScope{keyID: entry.scope.keyID, val: entry.scope.val, dep: dep},
						equal: entry.equal,
					}
				}
			}
		}
	}
	mSub := mainVS.virtualCold().mountedRows[0].rowSub
	rSub := refVS.virtualCold().mountedRows[0].rowSub
	rSub.state = computedClean
	rSub.deps = append([]depRecord(nil), mSub.deps...)
	var refThemeScopeDep *sourceCore
	for i := range rSub.deps {
		d := rSub.deps[i].dep
		switch d {
		case mainTree.themeDep:
			rSub.deps[i] = depRecord{dep: refTree.themeDep, version: refTree.themeDep.version}
		case mainTree.layoutDirDep:
			rSub.deps[i] = depRecord{dep: refTree.layoutDirDep, version: refTree.layoutDirDep.version}
		default:
			for k, md := range mainTree.defaultEnvDeps {
				if d == md {
					if rd := refTree.defaultEnvDeps[k]; rd != nil {
						rSub.deps[i] = depRecord{dep: rd, version: rd.version}
					}
				}
			}
			for mCur, rCur := mainVS, refVS; mCur != nil && rCur != nil; mCur, rCur = mCur.parentPtr, rCur.parentPtr {
				if mCur.cold == nil || rCur.cold == nil {
					continue
				}
				if mCur.cold.theme != nil && mCur.cold.theme.dep == d && rCur.cold.theme != nil && rCur.cold.theme.dep != nil {
					rd := rCur.cold.theme.dep
					refThemeScopeDep = rd
					rSub.deps[i] = depRecord{dep: rd, version: rd.version}
				}
				for j := range mCur.cold.envScopes {
					if mCur.cold.envScopes[j].scope != nil && mCur.cold.envScopes[j].scope.dep == d && j < len(rCur.cold.envScopes) {
						rd := rCur.cold.envScopes[j].scope.dep
						rSub.deps[i] = depRecord{dep: rd, version: rd.version}
					}
				}
			}
		}
	}
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err != nil {
		t.Fatalf("clean baseline compareNormalizedRowSub failed: %v", err)
	}

	saved := append([]depRecord(nil), rSub.deps...)
	rSub.deps = rSub.deps[:len(rSub.deps)-1]
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
		t.Fatal("expected error for missing dep")
	}
	rSub.deps = saved

	extraState := NewState(99)
	rSub.deps = append(append([]depRecord(nil), saved...), depRecord{dep: &extraState.src, version: 0})
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
		t.Fatal("expected error for extra dep")
	}
	rSub.deps = saved

	swapped := append([]depRecord(nil), saved...)
	swapped[0] = depRecord{dep: &extraState.src, version: 0}
	rSub.deps = swapped
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
		t.Fatal("expected error for mismatched dep set of equal length")
	}
	rSub.deps = saved

	staleShared := append([]depRecord(nil), saved...)
	foundShared := false
	for i := range staleShared {
		if staleShared[i].dep == &st.src {
			staleShared[i].version++
			foundShared = true
			break
		}
	}
	if !foundShared {
		t.Fatal("expected shared State dep in rowSub.deps")
	}
	rSub.deps = staleShared
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
		t.Fatal("expected error for stale shared dep version")
	}
	rSub.deps = saved

	staleTheme := append([]depRecord(nil), saved...)
	foundTheme := false
	for i := range staleTheme {
		if staleTheme[i].dep == refTree.themeDep || (refThemeScopeDep != nil && staleTheme[i].dep == refThemeScopeDep) {
			staleTheme[i].version++
			foundTheme = true
			break
		}
	}
	if !foundTheme {
		t.Fatal("expected themeDep in rowSub.deps")
	}
	rSub.deps = staleTheme
	if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
		t.Fatal("expected error for stale themeDep version")
	}
	rSub.deps = saved

	// Duplicate dep in rSub.deps keeps len(deps) equal while shrinking len(rDeps).
	if len(saved) >= 2 {
		dupDeps := append([]depRecord(nil), saved...)
		dupDeps[len(dupDeps)-1] = dupDeps[0]
		rSub.deps = dupDeps
		if err := compareNormalizedRowSub("vs", 0, mSub, rSub, mainVS, refVS, mainToRef); err == nil {
			t.Fatal("expected error when normalized dep map lengths diverge")
		}
		rSub.deps = saved
	}
}

func TestVirtualScrollR1D3612BranchCoverage(t *testing.T) {
	t.Run("read_recorder_nil_and_dead_focus_invalid_id", func(t *testing.T) {
		var rec readRecorder
		rec.record(nil)
		if len(rec.reads) != 0 {
			t.Fatalf("record(nil) mutated reads: %d", len(rec.reads))
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Div().ID("noop-root"),
			Width:                40,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		markDeadFocusVirtualScrollAncestorsDirty(hc.liveTree(), 0)
	})

	t.Run("overlay_logical_work_check_branches_and_nested_overlay", func(t *testing.T) {
		// 1. Overlay.Content buildSub check-only under ErrorBoundary (overlayHasUnverifiedCheckWork buildSub branch)
		//    + clean child-check + false return + nested Overlay under ErrorBoundary.
		contentBoom := NewState(false)
		contentComp := NewComputed(func(rc ReadContext) int {
			if contentBoom.Get(rc) {
				panic("ov-content-check-boom")
			}
			return 1
		})
		nestedBoom := NewState(false)
		nestedComp := NewComputed(func(rc ReadContext) int {
			if nestedBoom.Get(rc) {
				panic("nested-ov-vs-boom")
			}
			return 2
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Position: &Point{X: 2, Y: 2},
							Content: func(cx *Cx) Element {
								return Div(Text(strconv.Itoa(contentComp.Get(cx)))).ID("ov-c-row")
							},
						})
					},
					func(_ error, _ func()) Element { return Div().ID("ov-c-fb") },
				),
				Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 2},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Overlay(OverlaySpec{
									Position: &Point{X: 22, Y: 22},
									Content: func(*Cx) Element {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 20,
											BuildItem: func(vc *VirtualScrollContext, _ int) Element {
												return Div(Text(strconv.Itoa(nestedComp.Get(vc)))).ID("nested-ov-row")
											},
										}).Style(vsBoxStyle(40, 20))
									},
								})
							},
							func(_ error, _ func()) Element { return Div().ID("nested-ov-fb") },
						)
					},
				}),
			),
			Width:                100,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Find first overlay host (under ErrorBoundary).
		var firstOV *RenderNode
		var findOV func(n *RenderNode)
		findOV = func(n *RenderNode) {
			if n == nil || firstOV != nil {
				return
			}
			if n.isOverlayHost() {
				firstOV = n
				return
			}
			for _, ch := range n.children {
				findOV(ch)
			}
		}
		findOV(hc.liveTree().rootNode())
		if firstOV == nil {
			t.Fatal("expected first overlay host")
		}

		// Clean overlay under ErrorBoundary -> overlayHasUnverifiedCheckWork returns false.
		if overlayHasUnverifiedCheckWork(firstOV, firstOV.overlayCold()) {
			t.Fatal("expected clean overlay to have no unverified check work")
		}

		// Dirty content child with ovDirty cleared -> hits child-loop return true.
		if len(overlayContentChildren(firstOV)) == 0 {
			t.Fatal("expected overlay content child")
		}
		ch0 := overlayContentChildren(firstOV)[0]
		ch0.dirty |= dirtyPostLayout
		if !overlayHasUnverifiedCheckWork(firstOV, firstOV.overlayCold()) {
			t.Fatal("expected dirty content child to report unverified check work")
		}
		ch0.dirty &^= dirtyPostLayout

		// Nested overlay under outer clean overlay -> hits recursive resolveOverlayLogicalWorkScoped.
		nestedBoom.Set(true)
		if !hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected nested overlay under ErrorBoundary to report logical work without panicking")
		}
		hc.Frame()
		if _, err := hc.Inspect("nested-ov-fb"); err != nil {
			t.Fatalf("expected nested-ov-fb fallback: %v", err)
		}

		// Overlay.Content buildSub check-only -> hits buildSub.state != computedClean branch.
		contentBoom.Set(true)
		if !hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected check-only overlay content under ErrorBoundary to report logical work without panicking")
		}
		hc.Frame()
		if _, err := hc.Inspect("ov-c-fb"); err != nil {
			t.Fatalf("expected ov-c-fb fallback: %v", err)
		}
	})

	t.Run("recompute_scroll_to_index_defensive_guards", func(t *testing.T) {
		n := &RenderNode{kind: kindVirtualScroll}
		sc := n.ensureScrollCold()
		vc := n.ensureVirtualCold()
		vc.itemCount = 4
		vc.itemExtent = 20

		if _, ok := recomputeVirtualScrollToIndexPos(n, sc, nil, Point{}, 0); ok {
			t.Fatal("expected ok=false when proj == nil")
		}
		proj := &virtualProjectedMetrics{
			vpMain:     60,
			maxLogical: 80,
		}
		if _, ok := recomputeVirtualScrollToIndexPos(n, sc, proj, Point{}, -1); ok {
			t.Fatal("expected ok=false for out-of-range index")
		}
		// Both canScrollX and canScrollY false -> physicalScrollOffset returns false.
		sc.canScrollX = false
		sc.canScrollY = false
		if _, ok := recomputeVirtualScrollToIndexPos(n, sc, proj, Point{}, 2); ok {
			t.Fatal("expected ok=false when neither scroll axis is enabled")
		}
	})

	t.Run("selector_verify_shadow_uncomparable_and_unseen_bucket", func(t *testing.T) {
		stAny := NewState[any](1)
		selAny := NewSelector(func(rc ReadContext) any { return stAny.Get(rc) })
		selInt := NewSelector(func(rc ReadContext) int { return stAny.Get(rc).(int) })

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					// Uncomparable slice key hits classifyKeyBucket uncomp == true in verifyShadow.
					_ = selAny.Is(vc, []int{1})
					_ = selInt.Is(vc, 1)
					return Div().ID("sel-shadow-row")
				},
			}).Style(vsBoxStyle(60, 20)),
			Width:                80,
			Height:               40,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Unseen key (no bucket created yet) under verifyReadOnly + verifyShadow records sel.core fallback.
		var rec readRecorder
		rec.verifyShadow = true
		shadowCx := *hc.win.pipeline.tree.baseCx()
		shadowCx.readTarget = &rec
		vrc := &verifyReadContext{app: hc.app}
		hc.app.withVerifyReadOnly(vrc, func() {
			if selInt.Is(&shadowCx, 9999) {
				t.Fatal("expected unseen key 9999 not to match")
			}
		})
		if len(rec.reads) != 1 || rec.reads[0].dep != &selInt.sel.core {
			t.Fatalf("expected unseen bucket fallback to record sel.core, got %+v", rec.reads)
		}
	})

	t.Run("filter_finite_fixed_window_raw_range_clamped_to_finite_overscan", func(t *testing.T) {
		fixedVC := &virtualScrollCold{itemCount: 4, itemExtent: 2e38}
		// viewStart=3.5e38 makes raw=[1..2] (both non-finite: 2e38+2e38=+Inf),
		// while overscan=1 includes finite row 0 (0+2e38=2e38) so rawStart > rawEnd triggers reset.
		win := computeVirtualWindow(fixedVC, nil, 3.5e38, 8e38, 100, 0, 0, 0, false, 1, -1, nil)
		if !win.hasWindow || win.winStart != 0 || win.winEnd != 0 || win.rawStart != 0 || win.rawEnd != 0 {
			t.Fatalf("expected fixed window clamped to finite overscan row 0, got %+v", win)
		}
	})

	t.Run("overflow_256_preserves_gate_b_retry_host_for_next_frame", func(t *testing.T) {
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
			return v * 10
		})
		retryTick := NewState(0)
		c0Builds := 0
		c256Builds := 0
		sibs := make([]Element, 257)
		for i := range 257 {
			idx := i
			sibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 4,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if idx == 0 {
						v := comp.Get(vc)
						if !IsVerifyReadOnly(vc) {
							c0Builds++
						}
						return Div(Text(strconv.Itoa(v))).ID("ov-retry-c0")
					}
					_ = retryTick.Get(vc)
					if idx == 256 && !IsVerifyReadOnly(vc) {
						c256Builds++
					}
					return Div()
				},
			}).Style(vsBoxStyle(40, 4))
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Column(sibs...),
			Width:                60,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Frame()
		c0Before := c0Builds
		c256Before := c256Builds

		hc.Run(func(any) {
			hc.app.Batch(func() {
				src.Set(1)
				retryTick.Set(1)
			})
		})
		if roSeen == 0 || !writableHit {
			t.Fatalf("expected C0 to trigger Gate B retry alongside >256 overflow (roSeen=%d, writableHit=%v)", roSeen, writableHit)
		}
		if !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected unsettled frame work for retryHost + overflow")
		}
		hc.Frame()
		if c0Builds != c0Before+1 {
			t.Fatalf("retryHost C0 starved after overflow frame: builds %d -> %d", c0Before, c0Builds)
		}
		if c256Builds != c256Before+1 {
			t.Fatalf("overflow #256 starved after overflow frame: builds %d -> %d", c256Before, c256Builds)
		}
	})

	t.Run("stage2_512_budget_exceeded_marks_pending_next_level_dirty", func(t *testing.T) {
		tickA := NewState(0)
		tickB := NewState(0)
		retrySrc := NewState(0)
		nestedTick := NewState(0)
		roSeen := 0
		writableHit := false
		retryComp := NewComputed(func(rc ReadContext) int {
			v := retrySrc.Get(rc)
			if v > 0 {
				if IsVerifyReadOnly(rc) && !writableHit {
					roSeen++
					return 0
				}
				writableHit = true
			}
			return v
		})
		nestedBuilds := 0

		makeSimpleBatch := func(n int, st *State[int]) Element {
			kids := make([]Element, n)
			for i := range n {
				kids[i] = VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						_ = st.Get(vc)
						return Div()
					},
				}).Style(vsBoxStyle(10, 4))
			}
			return Column(kids...)
		}

		// Two 255-container batches consume 510 Stage 2 units; third overlay has 2 containers:
		// C1 (Gate B retry -> attempt 0 consumes 511, retry attempt 1 consumes 512) followed by
		// C0 (contains nested N0) -> C0 hits 512+1 > 512 truncation and descends budgetTruncated
		// into nested N0, preserving both C0 and N0 dirty for next frame!
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				makeSimpleBatch(255, tickA),
				Overlay(OverlaySpec{
					Position: &Point{X: 1, Y: 1},
					Content:  func(*Cx) Element { return makeSimpleBatch(255, tickB) },
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 2, Y: 2},
					Content: func(*Cx) Element {
						return Column(
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 10,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									_ = retryComp.Get(vc)
									return Div().ID("retry-512-c1")
								},
							}).Style(vsBoxStyle(20, 10)),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									_ = tickB.Get(vc)
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 10,
										BuildItem: func(nvc *VirtualScrollContext, _ int) Element {
											_ = nestedTick.Get(nvc)
											if !IsVerifyReadOnly(nvc) {
												nestedBuilds++
											}
											return Div().ID("pending-next-512")
										},
									}).Style(vsBoxStyle(20, 10))
								},
							}).Style(vsBoxStyle(20, 20)),
						)
					},
				}),
			),
			Width:                100,
			Height:               100,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		hc.Frame()
		hc.Frame()
		nestedBefore := nestedBuilds

		hc.Run(func(any) {
			hc.app.Batch(func() {
				tickA.Set(1)
				tickB.Set(1)
				retrySrc.Set(1)
				nestedTick.Set(1)
			})
		})
		if roSeen == 0 || !writableHit {
			t.Fatalf("expected Gate B retry to push frameStage2Count over 512 (roSeen=%d, writableHit=%v)", roSeen, writableHit)
		}
		if !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected unsettled frame work after >512 budget exceeded with nested VirtualScroll")
		}
		hc.Frame()
		if nestedBuilds <= nestedBefore {
			t.Fatalf("nested VirtualScroll starved after >512 Stage 2 truncation: %d -> %d", nestedBefore, nestedBuilds)
		}
	})

	t.Run("truncated_audit_dead_host_and_uncatchable_repanic_plus_steady_fallback_and_built_overlays", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return Div(
						Overlay(OverlaySpec{
							Position: &Point{X: 4, Y: 4},
							Content:  func(*Cx) Element { return Div().ID("ov-in-row") },
						}),
					).ID("row-with-ov")
				},
			}).ID("vs-d3612-aux").Style(vsBoxStyle(60, 20)),
			Width:                80,
			Height:               40,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		p := hc.win.pipeline
		tree := hc.liveTree()
		vsNode := findFirstVirtualScrollNode(tree.rootNode())

		// 1. auditContainerReadOnlyAndCommit skips nil/dead hosts.
		deadHost := &RenderNode{flags: flagDead}
		auditSt := &presentRestartState{}
		auditPass := vsDFSPassState{scopeRoot: tree.rootNode(), requireFullHandleAudit: true}
		if p.auditContainerReadOnlyAndCommit(auditSt, nil, &auditPass, nil, true) || p.auditContainerReadOnlyAndCommit(auditSt, nil, &auditPass, deadHost, true) {
			t.Fatal("nil/dead hosts must not trigger restart")
		}
		p.postLayoutScratch.resetDomain()

		// 2. auditContainerReadOnlyAndCommit re-panics uncatchable cross-app OverflowState panic.
		otherApp := NewApp()
		foreignOvf := NewOverflowState()
		foreignOvf.ownerApp = otherApp
		rowNode := tree.arena.resolve(vsNode.virtualCold().mountedRows[0].nodeID)
		rowNode.kind = kindOverflowRow
		rowNode.ensureCold().overflow = &overflowCold{state: foreignOvf}
		var uncatchable any
		func() {
			defer func() { uncatchable = recover() }()
			_ = p.auditContainerReadOnlyAndCommit(auditSt, nil, &auditPass, vsNode, true)
		}()
		p.postLayoutScratch.resetDomain()
		rowNode.kind = kindDiv
		rowNode.cold.overflow = nil
		if !isUncatchablePanic(uncatchable) {
			t.Fatalf("expected uncatchable cross-app panic re-thrown, got %T(%v)", uncatchable, uncatchable)
		}

		// 3. assignRowKeysSteadyWindow returns false when a mounted row has rowKind != vRowKey.
		vc := vsNode.virtualCold()
		items := make([]virtualRowPlanItem, 1)
		matchedOld := make([]bool, len(vc.mountedRows))
		prepareRowKeyScratch(&p.postLayoutScratch, vc, 1)
		if p.assignRowKeysSteadyWindow(&p.postLayoutScratch, vc, &virtualProjectedMetrics{}, []int{0}, items, matchedOld) {
			t.Fatal("expected assignRowKeysSteadyWindow to return false when mounted row has vRowInt")
		}

		// 4. finalizeVirtualStage2LocalState purges unmounted overlay hosts from st.builtOverlays.
		var ovHost *RenderNode
		for _, ch := range rowNode.children {
			if ch != nil && ch.isOverlayHost() {
				ovHost = ch
				break
			}
		}
		if ovHost == nil {
			t.Fatal("expected overlay host inside VirtualScroll row")
		}
		st := &presentRestartState{}
		st.markBuiltOverlay(ovHost.id)
		localSt := &phase1State{detachedRoots: []*RenderNode{ovHost}}
		dm := domainHandleMaps{
			frameGKs:      make(map[GlobalKey]NodeID),
			frameRefs:     make(map[*Ref]NodeID),
			frameOverflow: make(map[*OverflowState]NodeID),
			frameText:     make(map[*TextFieldState]NodeID),
			frameScroll:   make(map[*ScrollController]NodeID),
		}
		p.finalizeVirtualStage2LocalState(st, nil, dm, localSt, nil)
		if st.hasBuiltOverlay(ovHost.id) {
			t.Fatalf("expected finalizeVirtualStage2LocalState to delete unmounted overlay %d from st.builtOverlays", ovHost.id)
		}
	})
}
