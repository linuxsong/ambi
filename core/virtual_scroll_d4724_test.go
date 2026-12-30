package core

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestVirtualScrollD4724ConvergenceMatrix(t *testing.T) {
	// 1. Full 144-cell matrix:
	//    {ctrl, intoView} x {Main, Overlay} x {0, 1, 2 outer VS} x {outerClean, outerDirty}
	//    x {tomb, tombEscape, inv, invEscape, cascade, row0panic}
	//    Every cell runs with VerifyIncremental: true and asserts exact end state + Hot == Cold.
	t.Run("Matrix144Cells", func(t *testing.T) {
		cmdKinds := []string{"ctrl", "intoView"}
		domains := []bool{false, true}
		outerDepths := []int{0, 1, 2}
		outerDirties := []bool{false, true}
		faults := []string{"tomb", "tombEscape", "inv", "invEscape", "cascade", "row0panic"}

		mkVS := func(n int, extent, h float32, overscan int, ctrl *ScrollController, build func(*VirtualScrollContext, int) Element) *VirtualScrollElement {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  n,
				ItemExtent: extent,
				Overscan:   overscan,
				Controller: ctrl,
				BuildItem:  build,
			}).Style(vsBoxStyle(100, h))
		}

		cellCount := 0
		for _, cmdKind := range cmdKinds {
			for _, inOverlay := range domains {
				for _, outerDepth := range outerDepths {
					for _, outerDirty := range outerDirties {
						for _, fault := range faults {
							cellCount++
							domName := "main"
							if inOverlay {
								domName = "ov"
							}
							dirtyName := "clean"
							if outerDirty {
								dirtyName = "dirty"
							}
							name := cmdKind + "_" + domName + "_o" + strconv.Itoa(outerDepth) + "_" + dirtyName + "_" + fault
							t.Run(name, func(t *testing.T) {
								runCell := func(hot bool) (tag string, offY float32) {
									g := NewGlobalKey()
									trip := NewState(!hot)
									outerTick := NewState(0)
									ctrl := NewScrollController()
									intoRef := NewRef()

									buildTargetVS := func() Element {
										overscan := 0
										itemCount := 12
										gkIdx := 5
										if cmdKind == "intoView" {
											// Height=40, ItemExtent=20, Overscan=2 -> row 2 (y=40..60) is offscreen in overscan at offset=0.
											overscan = 2
											gkIdx = 2
										}
										return mkVS(itemCount, 20, 40, overscan, ctrl, func(vc *VirtualScrollContext, idx int) Element {
											if fault == "row0panic" {
												if trip.Get(vc) && idx == 0 {
													panic("d4724-row0-panic")
												}
											}
											if fault == "inv" && idx == 0 {
												return ErrorBoundary(
													func(cx *Cx) Element {
														if trip.Get(cx) {
															panic("d4724-inrow-inv")
														}
														return Div().ID("m-row0-ok")
													},
													func(_ error, _ func()) Element { return Div().ID("m-row0-fb") },
												)
											}
											if idx == gkIdx {
												el := Div().GlobalKey(g).ID("m-target-gk")
												if cmdKind == "intoView" {
													el = el.Ref(intoRef)
												}
												return el
											}
											return Div().ID("m-row-" + strconv.Itoa(idx))
										})
									}

									wrapOuter := func(inner Element) Element {
										cur := inner
										for d := range outerDepth {
											child := cur
											level := d
											cur = mkVS(1, 40, 40, 0, nil, func(vc *VirtualScrollContext, _ int) Element {
												if outerDirty {
													_ = outerTick.Get(vc)
												}
												return Div(child).ID("m-outer-d" + strconv.Itoa(level))
											})
										}
										if outerDepth == 0 && outerDirty {
											return Func(func(cx *Cx) Element {
												_ = outerTick.Get(cx)
												return cur
											})
										}
										return cur
									}

									buildUpstream := func() Element {
										switch fault {
										case "tomb":
											// Upstream VS claims g then panics (D4724 #1: no frame tombstone leaks to downstream VS).
											return ErrorBoundary(
												func(*Cx) Element {
													return mkVS(2, 20, 40, 0, nil, func(vc *VirtualScrollContext, idx int) Element {
														if !trip.Get(vc) {
															return Div()
														}
														if idx == 0 {
															return Div().GlobalKey(g)
														}
														panic("d4724-up-tomb-boom")
													})
												},
												func(_ error, _ func()) Element { return Div().ID("m-up-fb").Style(vsBoxStyle(100, 40)) },
											)
										case "tombEscape":
											// Upstream EB_1 fallback tries to steal healthy downstream VS's g ->
											// D4724 #3 healthy-first arbitration escalates EB_1 to EB_top while downstream survives!
											return ErrorBoundary(
												func(*Cx) Element {
													return ErrorBoundary(
														func(*Cx) Element {
															return mkVS(1, 20, 20, 0, nil, func(vc *VirtualScrollContext, _ int) Element {
																if trip.Get(vc) {
																	panic("d4724-up-steal-boom")
																}
																return Div()
															})
														},
														func(_ error, _ func()) Element { return Div().GlobalKey(g).ID("m-up-steal-fb") },
													)
												},
												func(_ error, _ func()) Element { return Div().ID("m-up-top-fb").Style(vsBoxStyle(100, 40)) },
											)
										case "invEscape":
											return ErrorBoundary(
												func(*Cx) Element {
													return mkVS(1, 20, 20, 0, nil, func(vc *VirtualScrollContext, _ int) Element {
														if trip.Get(vc) {
															panic("d4724-up-invescape-boom")
														}
														return Div()
													})
												},
												func(_ error, _ func()) Element { return Div().ID("m-up-fb").Style(vsBoxStyle(100, 40)) },
											)
										case "cascade":
											return ErrorBoundary(
												func(*Cx) Element {
													return ErrorBoundary(
														func(*Cx) Element {
															return mkVS(1, 20, 20, 0, nil, func(vc *VirtualScrollContext, _ int) Element {
																if trip.Get(vc) {
																	panic("d4724-up-cascade-inner")
																}
																return Div()
															})
														},
														func(_ error, _ func()) Element { panic("d4724-up-cascade-fb-boom") },
													)
												},
												func(_ error, _ func()) Element { return Div().ID("m-up-top-fb").Style(vsBoxStyle(100, 40)) },
											)
										default:
											return Div().ID("m-up-noop").Style(vsBoxStyle(100, 20))
										}
									}

									targetSubtree := ErrorBoundary(
										func(*Cx) Element { return wrapOuter(buildTargetVS()) },
										func(_ error, _ func()) Element { return Div().ID("m-target-eb-fb").Style(vsBoxStyle(100, 40)) },
									)
									body := Column(buildUpstream(), targetSubtree)
									var root Element = body
									if inOverlay {
										root = Overlay(OverlaySpec{
											Position: &Point{X: 2, Y: 2},
											Content:  func(*Cx) Element { return body },
										})
									}
									hc := newHeadlessCore(corebridge.HeadlessConfig{
										Root:                 root,
										Width:                140,
										Height:               140,
										VerifyIncremental:    hot,
										VerifyIncrementalSet: true,
									})
									defer hc.Close()

									enqueueCmd := func(cx *Cx) {
										if cmdKind == "ctrl" {
											// Index 5 shifts offset to 80 (row 0 unmounted, rows 4..5 visible).
											ctrl.ScrollToIndex(cx, 5, ScrollOptions{})
										} else {
											intoRef.ScrollIntoView(cx, ScrollOptions{})
										}
									}

									if hot {
										if hc.win.pipeline.lastVerifyErr != nil {
											t.Fatalf("%s init VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
										}
										hc.win.Run(func(cx *Cx) {
											trip.Set(true)
											if outerDirty {
												outerTick.Set(1)
											}
											enqueueCmd(cx)
										})
										hc.Frame()
										if hc.win.pipeline.lastVerifyErr != nil {
											t.Fatalf("%s hot VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
										}
									} else {
										// Independent Cold reference with same command on post-init frame or single frame:
										// run command on fresh cold tree when fault != row0panic (row0panic panics before scroll
										// only for intoView where row 0 is still mounted at offset 0).
										hc.win.Run(func(cx *Cx) {
											if outerDirty {
												outerTick.Set(1)
											}
											enqueueCmd(cx)
										})
										hc.Frame()
									}

									if _, err := hc.Inspect("m-target-eb-fb"); err == nil {
										return "target-fb", ctrl.Offset().Y
									}
									if fault == "tombEscape" || fault == "cascade" {
										if _, err := hc.Inspect("m-up-top-fb"); err != nil {
											t.Fatalf("%s hot=%v expected m-up-top-fb mounted: %v", name, hot, err)
										}
									}
									if fault == "tomb" || fault == "invEscape" {
										if _, err := hc.Inspect("m-up-fb"); err != nil {
											t.Fatalf("%s hot=%v expected m-up-fb mounted: %v", name, hot, err)
										}
									}
									if fault == "inv" && cmdKind == "intoView" {
										if _, err := hc.Inspect("m-row0-fb"); err != nil {
											t.Fatalf("%s hot=%v expected in-row fallback m-row0-fb mounted: %v", name, hot, err)
										}
									}
									return "ok", ctrl.Offset().Y
								}

								hotTag, hotY := runCell(true)
								if fault == "row0panic" && cmdKind == "ctrl" {
									// Hot frame already ran VerifyIncremental: true (full single-frame Cold refTree with
									// the exact same scrollBatch) confirming Hot == Cold == ("ok", 80).
									if hotTag != "ok" || hotY != 80 {
										t.Fatalf("%s pull-on-visit must scroll past panicking row 0: tag=%q y=%v want (ok,80)", name, hotTag, hotY)
									}
									return
								}
								coldTag, coldY := runCell(false)
								if hotTag != coldTag || hotY != coldY {
									t.Fatalf("%s Hot vs Cold diverged: hot=(%q,y=%v) cold=(%q,y=%v)",
										name, hotTag, hotY, coldTag, coldY)
								}
								if fault != "row0panic" {
									wantY := float32(80)
									if cmdKind == "intoView" {
										wantY = 20
									}
									if hotTag != "ok" || hotY != wantY {
										t.Fatalf("%s unexpected outcome: tag=%q y=%v want (ok,%v)", name, hotTag, hotY, wantY)
									}
								}
							})
						}
					}
				}
			}
		}
		if cellCount != 144 {
			t.Fatalf("expected exactly 144 matrix cells, got %d", cellCount)
		}
	})

	// 2. StickToBottom cross-sibling restart matrix (B-R4-P2-1 naturally eliminated by D4724 #4):
	//    {panicBefore, panicAfter} x {Main, Overlay} x {ScrollToY, ScrollToIndex, ScrollBy} x {singleOuter, doubleOuter}
	t.Run("StickToBottomCrossSiblingRestart", func(t *testing.T) {
		for _, panicBefore := range []bool{true, false} {
			for _, inOverlay := range []bool{false, true} {
				for _, cmdKind := range []string{"ScrollToY", "ScrollToIndex", "ScrollBy"} {
					for _, doubleOuter := range []bool{false, true} {
						name := cmdKind
						if panicBefore {
							name += "_panicBefore"
						} else {
							name += "_panicAfter"
						}
						if inOverlay {
							name += "_ov"
						} else {
							name += "_main"
						}
						if doubleOuter {
							name += "_2outer"
						} else {
							name += "_1outer"
						}
						t.Run(name, func(t *testing.T) {
							ctrl := NewScrollController()
							count := NewState(10)
							trip := NewState(false)

							targetVS := Func(func(cx *Cx) Element {
								n := count.Get(cx)
								return VirtualScroll(VirtualScrollSpec{
									Axis:          ScrollAxisVertical,
									ItemCount:     n,
									ItemExtent:    20,
									Controller:    ctrl,
									StickToBottom: true,
									BuildItem:     func(_ *VirtualScrollContext, idx int) Element { return Div().ID("stb-r-" + strconv.Itoa(idx)) },
								}).Style(vsBoxStyle(100, 40))
							})
							wrapped := VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 40,
								BuildItem:  func(*VirtualScrollContext, int) Element { return targetVS },
							}).Style(vsBoxStyle(100, 40))
							if doubleOuter {
								innerWrap := wrapped
								wrapped = VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 40,
									BuildItem:  func(*VirtualScrollContext, int) Element { return innerWrap },
								}).Style(vsBoxStyle(100, 40))
							}
							sib := ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											if trip.Get(vc) {
												panic("stb-sibling-restart")
											}
											return Div().ID("stb-sib-ok")
										},
									}).Style(vsBoxStyle(100, 20))
								},
								func(_ error, _ func()) Element { return Div().ID("stb-sib-fb").Style(vsBoxStyle(100, 20)) },
							)
							var body Element
							if panicBefore {
								body = Column(sib, wrapped)
							} else {
								body = Column(wrapped, sib)
							}
							root := body
							if inOverlay {
								root = Overlay(OverlaySpec{
									Position: &Point{X: 2, Y: 2},
									Content:  func(*Cx) Element { return body },
								})
							}
							hc := newHeadlessCore(corebridge.HeadlessConfig{
								Root:                 root,
								Width:                140,
								Height:               120,
								VerifyIncremental:    true,
								VerifyIncrementalSet: true,
							})
							defer hc.Close()
							// Frame 1: StickToBottom pins offset to initial maxY = 10*20 - 40 = 160.
							if got := ctrl.Offset().Y; got != 160 {
								t.Fatalf("%s initial StickToBottom offset = %v, want 160", name, got)
							}

							// Frame 2: grow itemCount to 20 (new maxY = 360) + sibling panics/restarts + explicit scroll command.
							hc.win.Run(func(cx *Cx) {
								count.Set(20)
								trip.Set(true)
								switch cmdKind {
								case "ScrollToY":
									ctrl.ScrollToY(cx, 40, ScrollOptions{})
								case "ScrollToIndex":
									ctrl.ScrollToIndex(cx, 1, ScrollOptions{})
								case "ScrollBy":
									// Base is projected StickToBottom maxY (360); -120 => 240.
									ctrl.ScrollBy(cx, Point{Y: -120}, ScrollOptions{})
								}
							})
							hc.Frame()
							if hc.win.pipeline.lastVerifyErr != nil {
								t.Fatalf("%s VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
							}
							var wantY float32
							switch cmdKind {
							case "ScrollToY":
								wantY = 40
							case "ScrollToIndex":
								wantY = 20
							case "ScrollBy":
								wantY = 240
							}
							if got := ctrl.Offset().Y; got != wantY {
								t.Fatalf("%s StickToBottom overwrote explicit %s across restart: got=%v want=%v", name, cmdKind, got, wantY)
							}
							if _, err := hc.Inspect("stb-sib-fb"); err != nil {
								t.Fatalf("%s expected sibling fallback mounted: %v", name, err)
							}
						})
					}
				}
			}
		}
	})

	// 3. Hardening #1: pull == nil FIFO scrollCmdToIndex deferred projection (normal, ItemExtentAt panic isolation,
	//    uncatchable repanic, and truncatedVSIDs skip).
	t.Run("Hardening1_FIFOScrollToIndexProjectionAndPanicIsolation", func(t *testing.T) {
		// 1a: Front geometry command blocks pull-on-visit so variable-extent ScrollToIndex runs
		// through pull == nil FIFO resolveFIFOScrollToIndexProj -> projectVirtualScrollForFIFO.
		// Also test same-container ScrollIntoView followed by ScrollToIndex (sc.offset != proj.projOffset recompute).
		geomRef := NewRef()
		ctrlVar := NewScrollController()
		varVer := NewState(uint64(1))
		hc1a := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical,
					Child: Column(
						Div().Style(vsBoxStyle(80, 60)),
						Div().Ref(geomRef).Style(vsBoxStyle(80, 20)),
					),
				}).Style(vsBoxStyle(100, 40)),
				Func(func(cx *Cx) Element {
					v := varVer.Get(cx)
					return VirtualScroll(VirtualScrollSpec{
						Axis:        ScrollAxisVertical,
						ItemCount:   20,
						DataVersion: v,
						Controller:  ctrlVar,
						ItemExtentAt: func(idx int) float32 {
							if v > 1 {
								return 25
							}
							return 20
						},
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							return Div().ID("h1a-r-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(100, 50))
				}),
			),
			Width:                120,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc1a.Close()
		var okGeo, okIdxFirst, okIdx bool
		hc1a.win.Run(func(cx *Cx) {
			varVer.Set(2)
			geomRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okGeo = ok }})
			// Two ScrollToIndex commands on the same VS in one FIFO pass: the second hits fifoProjCache.find
			// and supersedes the first.
			ctrlVar.ScrollToIndex(cx, 4, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okIdxFirst = ok }})
			ctrlVar.ScrollToIndex(cx, 8, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { okIdx = ok }})
		})
		hc1a.Frame()
		hc1a.Settle()
		if hc1a.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("H1a VerifyIncremental failed: %v", hc1a.win.pipeline.lastVerifyErr)
		}
		// At extent=25, viewport=50: index 8 spans [200, 225], minimal reveal from 0 -> offset = 175.
		if !okGeo || okIdxFirst || !okIdx || ctrlVar.Offset().Y != 175 {
			t.Fatalf("H1a FIFO ScrollToIndex: okGeo=%v okIdxFirst=%v okIdx=%v offY=%v want (true,false,true,175)",
				okGeo, okIdxFirst, okIdx, ctrlVar.Offset().Y)
		}

		// Same-container ScrollIntoView -> ScrollToIndex in one FIFO batch hits proj.projOffset != entry.toIndexBase recompute:
		// ScrollIntoView(row 4: [80, 100]) moves viewport [0, 40] -> [60, 100] (offset=60);
		// then ScrollToIndex(row 1: [20, 40]) must recompute from updated base 60 -> 20 (old stale base 0 would stay at 0!).
		sameRowRef := NewRef()
		ctrlSame := NewScrollController()
		hcSame := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  20,
				ItemExtent: 20,
				Overscan:   4,
				Controller: ctrlSame,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					if idx == 4 {
						return Div().Ref(sameRowRef).ID("h1a-same-r4")
					}
					return Div().ID("h1a-same-r-" + strconv.Itoa(idx))
				},
			}).Style(vsBoxStyle(100, 40)),
			Width:                120,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hcSame.Close()
		hcSame.win.Run(func(cx *Cx) {
			sameRowRef.ScrollIntoView(cx, ScrollOptions{})
			ctrlSame.ScrollToIndex(cx, 1, ScrollOptions{})
		})
		hcSame.Frame()
		if hcSame.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("H1a same-container FIFO VerifyIncremental failed: %v", hcSame.win.pipeline.lastVerifyErr)
		}
		// Row 4 reveal moves offset to 60; then row 1 ([20, 40]) minimal reveal from 60 -> 20 (stale base 0 would yield 0).
		if ctrlSame.Offset().Y != 20 {
			t.Fatalf("H1a same-container FIFO offY=%v want 20", ctrlSame.Offset().Y)
		}

		// 1b: End-to-end check that a preceding geometry command (already-visible or moving) + dirty container
		// ItemExtentAt panic routes cleanly through DFS into ErrorBoundary and skips trailing ScrollToY
		// identically in Hot and Cold; 1c below directly exercises projectVirtualScrollForFIFO catch/release/re-dirty.
		for _, alreadyVisible := range []bool{true, false} {
			sub := "geo_moves"
			if alreadyVisible {
				sub = "geo_zero_delta"
			}
			t.Run(sub, func(t *testing.T) {
				runPanicCase := func(hot bool) (bool, error) {
					geoRef := NewRef()
					ctrlBoom := NewScrollController()
					boomVer := NewState(uint64(1))
					if !hot {
						boomVer.Set(2)
					}
					var caughtErr error
					var topPad float32 = 60
					if alreadyVisible {
						topPad = 0
					}
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root: Column(
							ScrollView(ScrollViewSpec{
								Axis: ScrollAxisVertical,
								Child: Column(
									Div().Style(vsBoxStyle(80, topPad)),
									Div().Ref(geoRef).Style(vsBoxStyle(80, 20)),
								),
							}).Style(vsBoxStyle(100, 40)),
							ErrorBoundary(
								func(*Cx) Element {
									return Func(func(cx *Cx) Element {
										v := boomVer.Get(cx)
										return VirtualScroll(VirtualScrollSpec{
											Axis:        ScrollAxisVertical,
											ItemCount:   10,
											DataVersion: v,
											Controller:  ctrlBoom,
											ItemExtentAt: func(idx int) float32 {
												if v > 1 && idx == 3 {
													panic("h1b-fifo-extent-boom")
												}
												return 20
											},
											BuildItem: func(_ *VirtualScrollContext, _ int) Element { return Div() },
										}).Style(vsBoxStyle(100, 40))
									})
								},
								func(_ error, _ func()) Element { return Div().ID("h1b-eb-fb") },
							).OnError(func(err error) { caughtErr = err }),
						),
						Width:                120,
						Height:               120,
						VerifyIncremental:    hot,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					if hot {
						hc.win.Run(func(cx *Cx) {
							boomVer.Set(2)
							geoRef.ScrollIntoView(cx, ScrollOptions{})
							ctrlBoom.ScrollToIndex(cx, 5, ScrollOptions{})
							ctrlBoom.ScrollToY(cx, 100, ScrollOptions{})
						})
						hc.Frame()
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("H1b(%s) VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
						}
					}
					_, errFB := hc.Inspect("h1b-eb-fb")
					return errFB == nil, caughtErr
				}
				hOK, hErr := runPanicCase(true)
				cOK, cErr := runPanicCase(false)
				if !hOK || hErr == nil || !strings.Contains(hErr.Error(), "h1b-fifo-extent-boom") || hOK != cOK || cErr == nil {
					t.Fatalf("H1b(%s) Hot vs Cold mismatch: hot=(%v,%v) cold=(%v,%v)", sub, hOK, hErr, cOK, cErr)
				}
			})
		}

		// 1c: Direct FIFO cache slow-path (>4 entries), truncatedVSIDs skip, and uncatchable repanic.
		trU := newTreeStore(NewApp())
		pU := newFramePipeline(trU, nil)
		var cache fifoProjCache
		for i := range 6 {
			n := trU.arena.alloc()
			n.kind = kindVirtualScroll
			cache.add(virtualProjectedMetrics{node: n, ownsProjectedExtents: true})
			if got := cache.find(n.id); got == nil || got.extentsPtr != &got.projectedExtents {
				t.Fatalf("fifoProjCache.find failed at i=%d", i)
			}
		}
		if cache.find(NodeID(99999)) != nil {
			t.Fatal("fifoProjCache.find must return nil for unknown NodeID")
		}
		cache.releaseAll()

		truncNode := trU.arena.alloc()
		truncNode.kind = kindVirtualScroll
		stTrunc := &presentRestartState{truncatedVSIDs: map[NodeID]struct{}{truncNode.id: {}}}
		var skipMap map[NodeID]struct{}
		if proj, skip, needDFS := pU.resolveFIFOScrollToIndexProj(stTrunc, truncNode, 1, &cache, &skipMap); proj != nil || !skip || needDFS {
			t.Fatalf("truncated VS must skip without requesting DFS, got proj=%v skip=%v needDFS=%v", proj != nil, skip, needDFS)
		}

		// Depth >= maxVirtualScrollNestDepth defensive guard in resolveFIFOScrollToIndexProj.
		var depthParent *RenderNode
		for range maxVirtualScrollNestDepth {
			anc := trU.arena.alloc()
			anc.kind = kindVirtualScroll
			anc.parentPtr = depthParent
			depthParent = anc
		}
		deepLeaf := trU.arena.alloc()
		deepLeaf.kind = kindVirtualScroll
		deepLeaf.parentPtr = depthParent
		if proj, skip, needDFS := pU.resolveFIFOScrollToIndexProj(&presentRestartState{}, deepLeaf, 1, &cache, &skipMap); proj != nil || !skip || needDFS {
			t.Fatalf("depth >= 16 VS must skip without requesting DFS, got proj=%v skip=%v needDFS=%v", proj != nil, skip, needDFS)
		}

		uncatchNode := trU.arena.alloc()
		uncatchNode.kind = kindVirtualScroll
		uncatchNode.layoutID = 1
		uncatchNode.bounds = Rect{Width: 100, Height: 40}
		scUncatch := uncatchNode.ensureScrollCold()
		scUncatch.axis = ScrollAxisVertical
		scUncatch.canScrollY = true
		vcUncatch := uncatchNode.ensureVirtualCold()
		vcUncatch.itemCount = 4
		vcUncatch.itemExtentAt = func(int) float32 {
			panic(lifecyclePhaseError{op: "fifo-proj", phase: "test"})
		}
		vcUncatch.buildItem = func(*VirtualScrollContext, int) Element { return Div() }
		var repanicked any
		func() {
			defer func() { repanicked = recover() }()
			var out virtualProjectedMetrics
			_ = pU.projectVirtualScrollForFIFO(uncatchNode, 1, &out)
		}()
		if _, ok := repanicked.(lifecyclePhaseError); !ok {
			t.Fatalf("projectVirtualScrollForFIFO must repanic lifecyclePhaseError, got %T (%v)", repanicked, repanicked)
		}

		// Direct processScrollCommandsForDomain(pull == nil) catchable ItemExtentAt panic isolation:
		// must NOT leak raw panic, must return cmdProgressed == true, mark node dirtyPostLayout,
		// and leave both ScrollToIndex and trailing same-container ScrollToY unconsumed for next DFS.
		panicCtrl := NewScrollController()
		panicNode := trU.arena.alloc()
		panicNode.kind = kindVirtualScroll
		panicNode.flags |= flagScrollable
		panicNode.layoutID = 1
		panicNode.bounds = Rect{Width: 100, Height: 40}
		scPanic := panicNode.ensureScrollCold()
		scPanic.axis = ScrollAxisVertical
		scPanic.canScrollY = true
		scPanic.controller = panicCtrl
		vcPanic := panicNode.ensureVirtualCold()
		vcPanic.itemCount = 6
		vcPanic.itemExtentAt = func(idx int) float32 {
			if idx == 2 {
				panic("fifo-catchable-extent-boom")
			}
			return 20
		}
		vcPanic.buildItem = func(*VirtualScrollContext, int) Element { return Div() }
		trU.scrollControllers = map[*ScrollController]NodeID{panicCtrl: panicNode.id}
		stPanic := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdToIndex, ctrl: panicCtrl, index: 3},
					{kind: scrollCmdToY, ctrl: panicCtrl, offset: Point{Y: 40}},
				},
				consumed: []bool{false, false},
			},
		}
		if progressed := pU.processScrollCommandsForDomain(stPanic, nil, 0, nil); !progressed {
			t.Fatal("FIFO catchable ItemExtentAt panic must return cmdProgressed == true to schedule next DFS")
		}
		if stPanic.scrollBatch.consumed[0] || stPanic.scrollBatch.consumed[1] {
			t.Fatalf("FIFO catchable panic must leave both ScrollToIndex and trailing ScrollToY unconsumed, got %v", stPanic.scrollBatch.consumed)
		}
		if panicNode.dirty&dirtyPostLayout == 0 {
			t.Fatal("FIFO catchable panic must mark target VirtualScroll dirtyPostLayout")
		}

		// domainHasUnconsumedScrollCmd skips RevealEditableCaret / zero kind and returns false when none belong to this domain.
		stOtherDom := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdRevealEditableCaret, targetNodeID: panicNode.id},
					{kind: scrollCmdToY, ctrl: panicCtrl, offset: Point{Y: 10}},
				},
				consumed: []bool{false, false},
			},
		}
		if pU.domainHasUnconsumedScrollCmd(stOtherDom, nil, NodeID(999)) {
			t.Fatal("domainHasUnconsumedScrollCmd must return false for other domain")
		}
	})

	// 4. Hardening #2: markPullableScrollTargets filters with hasPullableScrollCmd,
	//    avoiding spurious dirtying when blocked by a preceding or same-container geometry command.
	t.Run("Hardening2_MarkPullableScrollTargetsNoSpuriousDirtying", func(t *testing.T) {
		ctrl := NewScrollController()
		geoRef := NewRef()
		childRef := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Ref(geoRef).Style(vsBoxStyle(80, 20)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  5,
					ItemExtent: 20,
					Controller: ctrl,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						if idx == 0 {
							return Div().Ref(childRef).ID("h2-row0")
						}
						return Div()
					},
				}).ID("h2-clean-vs").Style(vsBoxStyle(80, 60)),
			),
			Width:                100,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		tr := hc.liveTree()
		p := hc.win.pipeline
		vsID, _ := tr.lookupByID("h2-clean-vs")
		row0ID, _ := tr.lookupByID("h2-row0")
		vsNode := tr.arena.resolve(vsID)

		// Case A: Preceding geometry command blocks clean VS -> must NOT mark dirtyPostLayout!
		stPreceding := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdIntoView, targetRef: geoRef},
					{kind: scrollCmdToY, ctrl: ctrl, offset: Point{Y: 20}},
				},
				consumed: []bool{false, false},
			},
		}
		vsNode.dirty &^= dirtyPostLayout
		p.markPullableScrollTargets(stPreceding, nil, 0, tr.rootNode())
		if vsNode.dirty&dirtyPostLayout != 0 {
			t.Fatal("H2 Case A: preceding geometry command must block markPullableScrollTargets")
		}

		// Case B: Trailing ScrollToNode targeting same VS -> must NOT mark dirtyPostLayout!
		stSameToNode := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdToY, ctrl: ctrl, offset: Point{Y: 20}},
					{kind: scrollCmdToNode, ctrl: ctrl, targetNodeID: row0ID},
				},
				consumed: []bool{false, false},
			},
		}
		p.markPullableScrollTargets(stSameToNode, nil, 0, tr.rootNode())
		if vsNode.dirty&dirtyPostLayout != 0 {
			t.Fatal("H2 Case B: same-container trailing ScrollToNode must block markPullableScrollTargets")
		}

		// Case C: Trailing ScrollIntoView targeting mounted descendant of same VS -> must NOT mark dirtyPostLayout!
		stSameInto := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdToY, ctrl: ctrl, offset: Point{Y: 20}},
					{kind: scrollCmdIntoView, targetRef: childRef},
				},
				consumed: []bool{false, false},
			},
		}
		p.markPullableScrollTargets(stSameInto, nil, 0, tr.rootNode())
		if vsNode.dirty&dirtyPostLayout != 0 {
			t.Fatal("H2 Case C: same-container descendant ScrollIntoView must block markPullableScrollTargets")
		}

		// Case D: Unblocked controller command -> MUST mark dirtyPostLayout!
		stEligible := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds:     []scrollCommand{{kind: scrollCmdToY, ctrl: ctrl, offset: Point{Y: 20}}},
				consumed: []bool{false},
			},
		}
		p.markPullableScrollTargets(stEligible, nil, 0, tr.rootNode())
		if vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatal("H2 Case D: unblocked pullable controller command must mark dirtyPostLayout")
		}
	})

	// 5. Hardening #3: Pull-on-visit consumes command in planVirtualScrollContainer, then
	//    Step 1 BuildItem panics and escapes out of vsNode -> Hot == Cold, OnSettled == false,
	//    no stale scroll offset or double replay into fallback!
	t.Run("Hardening3_PullThenStep1EscapeSettlementAndParity", func(t *testing.T) {
		for _, inOverlay := range []bool{false, true} {
			for _, fallbackReusesCtrl := range []bool{false, true} {
				name := "main"
				if inOverlay {
					name = "ov"
				}
				if fallbackReusesCtrl {
					name += "_fb_reuses_ctrl"
				} else {
					name += "_fb_plain"
				}
				t.Run(name, func(t *testing.T) {
					ctrl := NewScrollController()
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root: func() Element {
							body := ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  20,
										ItemExtent: 20,
										Controller: ctrl,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											if idx >= 8 {
												panic("h3-pull-then-step1-escape")
											}
											return Div().ID("h3-r-" + strconv.Itoa(idx))
										},
									}).Style(vsBoxStyle(100, 40))
								},
								func(_ error, _ func()) Element {
									if fallbackReusesCtrl {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  10,
											ItemExtent: 20,
											Controller: ctrl,
											BuildItem:  func(_ *VirtualScrollContext, idx int) Element { return Div().ID("h3-fb-vs-" + strconv.Itoa(idx)) },
										}).ID("h3-fb").Style(vsBoxStyle(100, 40))
									}
									return Div().ID("h3-fb").Style(vsBoxStyle(100, 40))
								},
							)
							if inOverlay {
								return Overlay(OverlaySpec{
									Position: &Point{X: 2, Y: 2},
									Content:  func(*Cx) Element { return body },
								})
							}
							return body
						}(),
						Width:                120,
						Height:               80,
						VerifyIncremental:    true,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()

					settledCalls := 0
					settledOK := true
					hc.win.Run(func(cx *Cx) {
						ctrl.ScrollToIndex(cx, 10, ScrollOptions{
							OnSettled: func(_ *Cx, ok bool) {
								settledCalls++
								settledOK = ok
							},
						})
					})
					hc.Frame()
					hc.Settle()
					if hc.win.pipeline.lastVerifyErr != nil {
						t.Fatalf("H3(%s) VerifyIncremental failed: %v", name, hc.win.pipeline.lastVerifyErr)
					}
					if _, err := hc.Inspect("h3-fb"); err != nil {
						t.Fatalf("H3(%s) expected h3-fb mounted: %v", name, err)
					}
					if settledCalls != 1 || settledOK {
						t.Fatalf("H3(%s) expected OnSettled called once with false after escape unmount, got calls=%d ok=%v",
							name, settledCalls, settledOK)
					}
					if fallbackReusesCtrl && ctrl.Offset().Y != 0 {
						t.Fatalf("H3(%s) fallback VS must start at offset 0 without stale replay, got %v", name, ctrl.Offset().Y)
					}
				})
			}
		}
	})

	// 6. D4724 #1 rollbackOverlayBuild stops at non-Overlay deferred hosts (VirtualScroll):
	//    Overlay shell GlobalKey IS tombstoned, while VirtualScroll row GlobalKey is NOT!
	t.Run("RollbackOverlayBuildStopsAtVirtualScroll", func(t *testing.T) {
		for _, reuseKind := range []string{"shell_gk", "vs_row_gk"} {
			t.Run(reuseKind, func(t *testing.T) {
				runCase := func(hot bool) (string, error) {
					gkShell := NewGlobalKey()
					gkVSRow := NewGlobalKey()
					trip := NewState(!hot)
					var topErr error
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root: ErrorBoundary(
							func(*Cx) Element {
								return ErrorBoundary(
									func(*Cx) Element {
										return Overlay(OverlaySpec{
											Position: &Point{X: 4, Y: 4},
											Content: func(cx *Cx) Element {
												return Column(
													Div().GlobalKey(gkShell).ID("rbov-shell-gk"),
													VirtualScroll(VirtualScrollSpec{
														Axis:       ScrollAxisVertical,
														ItemCount:  1,
														ItemExtent: 20,
														BuildItem: func(*VirtualScrollContext, int) Element {
															return Div().GlobalKey(gkVSRow).ID("rbov-vs-row-gk")
														},
													}).Style(vsBoxStyle(80, 20)),
													Func(func(cx *Cx) Element {
														if trip.Get(cx) {
															panic("rbov-content-boom")
														}
														return Div().ID("rbov-ok")
													}),
												)
											},
										})
									},
									func(_ error, _ func()) Element {
										if reuseKind == "shell_gk" {
											return Div().GlobalKey(gkShell).ID("rbov-inner-fb")
										}
										return Div().GlobalKey(gkVSRow).ID("rbov-inner-fb")
									},
								)
							},
							func(_ error, _ func()) Element { return Div().ID("rbov-top-fb") },
						).OnError(func(err error) { topErr = err }),
						Width:                120,
						Height:               100,
						VerifyIncremental:    hot,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					if hot {
						hc.Run(func(any) { trip.Set(true) })
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("RollbackOverlayBuild(%s) VerifyIncremental failed: %v", reuseKind, hc.win.pipeline.lastVerifyErr)
						}
					}
					if _, err := hc.Inspect("rbov-top-fb"); err == nil {
						return "top-fb", topErr
					}
					if _, err := hc.Inspect("rbov-inner-fb"); err == nil {
						return "inner-fb", topErr
					}
					return "other", topErr
				}
				hRes, hErr := runCase(true)
				cRes, cErr := runCase(false)
				wantRes := "inner-fb"
				if reuseKind == "shell_gk" {
					wantRes = "top-fb"
				}
				if hRes != wantRes || hRes != cRes {
					t.Fatalf("RollbackOverlayBuild(%s) mismatch: hot=(%q,%v) cold=(%q,%v) want %q",
						reuseKind, hRes, hErr, cRes, cErr, wantRes)
				}
				if reuseKind == "shell_gk" && (!errors.Is(hErr, errDuplicateGlobalKey) || !errors.Is(cErr, errDuplicateGlobalKey)) {
					t.Fatalf("RollbackOverlayBuild(shell_gk) expected errDuplicateGlobalKey, got hot=%v cold=%v", hErr, cErr)
				}
			})
		}
	})

	// 6. P1-4: Overlay shell tombstone in s.frameGKs vs:
	//    - inrow: Step 2 panic inside in-row EB triggers recoverBoundaryTx(inDeferredRow=true) -> skips shell tombstone 0
	//      at core/lifecycle.go:280 and mounts fallback reusing gkShellTomb!
	//    - shell: VS uncaught panic escapes to outer shell EB2 via finalizeContainerEscapeRecovery ->
	//      recoverBoundaryTx(seedLayerLive, inDeferredRow=false) -> preserves shell tombstone 0 at core/lifecycle.go:324
	//      in dropOwnLayerRowSeeds and escalates errDuplicateGlobalKey!
	t.Run("OverlayShellTombstoneIsolationVsInRowAndShellEB", func(t *testing.T) {
		for _, target := range []string{"inrow", "shell"} {
			t.Run(target, func(t *testing.T) {
				gkShellTomb := NewGlobalKey()
				trip := NewState(false)
				var topErr error
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: ErrorBoundary(
						func(*Cx) Element {
							return Overlay(OverlaySpec{
								Position: &Point{X: 0, Y: 0},
								Content: func(*Cx) Element {
									return Column(
										// 1. Overlay shell EB that records gkShellTomb then panics on trip -> writes s.frameGKs[gkShellTomb]=0.
										ErrorBoundary(
											func(cx *Cx) Element {
												if trip.Get(cx) {
													return Column(
														Div().GlobalKey(gkShellTomb).ID("ov-tomb-dead"),
														Func(func(*Cx) Element { panic("ov-shell-tomb-seed") }),
													)
												}
												return Div().ID("ov-tomb-idle")
											},
											func(_ error, _ func()) Element { return Div().ID("ov-tomb-fb") },
										),
										// 2. Overlay VS with an in-row EB whose child panics in Step 2 (PaintBindings.Style) when target=="inrow",
										//    entering recoverBoundaryTx(..., seedLayerLive, s, st) with inDeferredRow=true!
										VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 20,
											BuildItem: func(_ *VirtualScrollContext, _ int) Element {
												return ErrorBoundary(
													func(cx *Cx) Element {
														el := Div().ID("ov-inrow-ok")
														if target == "inrow" && trip.Get(cx) {
															el = el.Paint(PaintBindings{
																Style: func(FrameClock, *PaintStyleBuilder) {
																	panic("ov-inrow-step2-boom")
																},
															})
														}
														return el
													},
													func(_ error, _ func()) Element {
														return Div().GlobalKey(gkShellTomb).ID("ov-inrow-fb-ok")
													},
												)
											},
										}).Style(vsBoxStyle(80, 20)),
										// 3. Second overlay shell EB wrapping a VS that panics uncaught when target=="shell" ->
										//    escapes via finalizeContainerEscapeRecovery -> recoverBoundaryTx(seedLayerLive, s, st) ->
										//    dropOwnLayerRowSeeds preserves shell tombstone 0 so fallback reusing gkShellTomb escalates!
										ErrorBoundary(
											func(*Cx) Element {
												return VirtualScroll(VirtualScrollSpec{
													Axis:       ScrollAxisVertical,
													ItemCount:  1,
													ItemExtent: 20,
													BuildItem: func(vc *VirtualScrollContext, _ int) Element {
														if target == "shell" && trip.Get(vc) {
															panic("ov-shell-vs-escape-boom")
														}
														return Div().ID("ov-shell-eb2-ok")
													},
												}).Style(vsBoxStyle(80, 20))
											},
											func(_ error, _ func()) Element {
												return Div().GlobalKey(gkShellTomb).ID("ov-shell-eb2-fb")
											},
										),
									)
								},
							})
						},
						func(_ error, _ func()) Element { return Div().ID("ov-outer-top-fb") },
					).OnError(func(err error) { topErr = err }),
					Width:                120,
					Height:               120,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				hc.Run(func(any) { trip.Set(true) })
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("target=%s VerifyIncremental failed: %v", target, hc.win.pipeline.lastVerifyErr)
				}
				if target == "inrow" {
					if _, err := hc.Inspect("ov-inrow-fb-ok"); err != nil {
						t.Fatalf("inrow expected fallback reusing gkShellTomb mounted: %v", err)
					}
					if topErr != nil {
						t.Fatalf("inrow must NOT escalate shell tombstone, got %v", topErr)
					}
				} else {
					if !errors.Is(topErr, errDuplicateGlobalKey) {
						t.Fatalf("shell expected errDuplicateGlobalKey from preserved shell tombstone, got %v", topErr)
					}
					if _, err := hc.Inspect("ov-outer-top-fb"); err != nil {
						t.Fatalf("shell expected outer top fallback: %v", err)
					}
				}
			})
		}
	})

	// 7. P1-1: proj.projOffset is the sole offset SSOT for ScrollToIndex during pull-on-visit and FIFO.
	t.Run("R1_P1_1_ToIndexBaseProjectionTruth", func(t *testing.T) {
		t.Run("content_shrink_oversized_row0_idempotent", func(t *testing.T) {
			count := NewState(6)
			ctrl := NewScrollController()
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  count.Get(cx),
						ItemExtent: 300,
						Controller: ctrl,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							return Div().ID("shrink-r-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(100, 100))
				}),
				Width:                120,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			// Frame 1 -> scroll to Y=500 (maxY = 6*300 - 100 = 1700).
			hc.win.Run(func(cx *Cx) { ctrl.ScrollToY(cx, 500, ScrollOptions{}) })
			hc.Frame()
			if ctrl.Offset().Y != 500 {
				t.Fatalf("setup offset = %v, want 500", ctrl.Offset().Y)
			}
			// Frame 2: shrink to 1 oversized row (300px in 100px viewport -> projOffset clamps to 200)
			// + ScrollToIndex(0). Row 0 [0, 300] already covers [200, 300], so offset MUST stay idempotent at 200.
			hc.win.Run(func(cx *Cx) {
				count.Set(1)
				ctrl.ScrollToIndex(cx, 0, ScrollOptions{})
			})
			hc.Frame()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("shrink VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			if got := ctrl.Offset().Y; got != 200 {
				t.Fatalf("shrink oversized row0 ScrollToIndex(0) got=%v, want 200", got)
			}
		})

		t.Run("stick_to_bottom_growth_pull_vs_fifo_parity", func(t *testing.T) {
			cases := []struct {
				idx   int
				wantY float32
			}{
				{idx: 9, wantY: 180},
				{idx: 12, wantY: 240},
				{idx: 15, wantY: 300},
				{idx: 18, wantY: 360},
			}
			for _, tc := range cases {
				for _, withGeo := range []bool{false, true} {
					sub := "idx" + strconv.Itoa(tc.idx) + "_pull"
					if withGeo {
						sub = "idx" + strconv.Itoa(tc.idx) + "_fifo"
					}
					t.Run(sub, func(t *testing.T) {
						count := NewState(10)
						ctrl := NewScrollController()
						geoRef := NewRef()
						hc := newHeadlessCore(corebridge.HeadlessConfig{
							Root: Column(
								ScrollView(ScrollViewSpec{
									Axis: ScrollAxisVertical,
									Child: Column(
										Div().Style(vsBoxStyle(80, 40)),
										Div().Ref(geoRef).Style(vsBoxStyle(80, 20)),
									),
								}).Style(vsBoxStyle(100, 40)),
								Func(func(cx *Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:          ScrollAxisVertical,
										ItemCount:     count.Get(cx),
										ItemExtent:    20,
										StickToBottom: true,
										Controller:    ctrl,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											return Div().ID("stb-idx-" + strconv.Itoa(idx))
										},
									}).Style(vsBoxStyle(100, 40))
								}),
							),
							Width:                120,
							Height:               120,
							VerifyIncremental:    true,
							VerifyIncrementalSet: true,
						})
						defer hc.Close()
						if ctrl.Offset().Y != 160 {
							t.Fatalf("%s initial StickToBottom offset=%v, want 160", sub, ctrl.Offset().Y)
						}
						hc.win.Run(func(cx *Cx) {
							count.Set(20)
							if withGeo {
								geoRef.ScrollIntoView(cx, ScrollOptions{})
							}
							ctrl.ScrollToIndex(cx, tc.idx, ScrollOptions{})
						})
						hc.Frame()
						if hc.win.pipeline.lastVerifyErr != nil {
							t.Fatalf("%s VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
						}
						if got := ctrl.Offset().Y; got != tc.wantY {
							t.Fatalf("%s ScrollToIndex(%d) got=%v, want %v", sub, tc.idx, got, tc.wantY)
						}
					})
				}
			}
		})
	})

	// 8. P1-2: Overlay live node in-place handle transfer and abandonment (zero pendingUnmount).
	t.Run("R1_P1_2_OverlayInPlaceHandleTransferAndDrop", func(t *testing.T) {
		t.Run("transfer_ref_and_ctrl_n0_to_n1_zero_unmount", func(t *testing.T) {
			holder := NewState(0)
			r := NewRef()
			innerCtrl := NewScrollController()
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Column(
					Overlay(OverlaySpec{
						Position: &Point{X: 0, Y: 0},
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 30,
								ItemKey:    func(idx int) string { return "k-" + strconv.Itoa(idx) },
								BuildItem: func(vc *VirtualScrollContext, idx int) Element {
									h := holder.Get(vc)
									if idx == h {
										return ScrollView(ScrollViewSpec{
											Axis:       ScrollAxisVertical,
											Controller: innerCtrl,
											Child:      Div().Ref(r).ID("tr-held-" + strconv.Itoa(idx)).Style(vsBoxStyle(60, 80)),
										}).ID("tr-sv-" + strconv.Itoa(idx)).Style(vsBoxStyle(60, 30))
									}
									return ScrollView(ScrollViewSpec{
										Axis:  ScrollAxisVertical,
										Child: Div().ID("tr-idle-" + strconv.Itoa(idx)).Style(vsBoxStyle(60, 80)),
									}).ID("tr-sv-" + strconv.Itoa(idx)).Style(vsBoxStyle(60, 30))
								},
							}).Style(vsBoxStyle(80, 60))
						},
					}),
					Overlay(OverlaySpec{
						AnchorRef: r,
						Content: func(*Cx) Element {
							return Div().ID("ov2-anchored").Style(vsBoxStyle(20, 10))
						},
					}),
				),
				Width:                160,
				Height:               160,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			ov2Before, err := hc.Inspect("ov2-anchored")
			if err != nil {
				t.Fatalf("Frame 1 ov2-anchored missing: %v", err)
			}
			// Transfer Ref(r) & ScrollController from row 0 (Y=0..30) to row 1 (Y=30..60) in-place with zero unmounts,
			// and verify Ov2 relocates to row 1, innerCtrl.ScrollToY(25) settles true, and subsequent ScrollIntoView(r) settles true.
			var settledCtrl bool
			hc.win.Run(func(cx *Cx) {
				holder.Set(1)
				innerCtrl.ScrollToY(cx, 25, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledCtrl = ok }})
			})
			hc.Frame()
			hc.Settle()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("transfer VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			ov2After, err := hc.Inspect("ov2-anchored")
			if err != nil {
				t.Fatalf("Frame 2 ov2-anchored missing: %v", err)
			}
			if ov2After.Bounds.Y <= ov2Before.Bounds.Y {
				t.Fatalf("Ov2 did not relocate from row 0 to row 1: before=%+v after=%+v", ov2Before.Bounds, ov2After.Bounds)
			}
			if !settledCtrl || innerCtrl.Offset().Y != 25 {
				t.Fatalf("transfer controller command failed: settledCtrl=%v offY=%v", settledCtrl, innerCtrl.Offset().Y)
			}
			var settledInto bool
			hc.win.Run(func(cx *Cx) {
				r.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledInto = ok }})
			})
			hc.Frame()
			hc.Settle()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("post-transfer ScrollIntoView VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			if !settledInto {
				t.Fatal("post-transfer ScrollIntoView(r) expected settled true")
			}
		})

		t.Run("abandon_ref_zero_unmount_unanchors_ov2", func(t *testing.T) {
			attach := NewState(true)
			r := NewRef()
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Column(
					Overlay(OverlaySpec{
						Position: &Point{X: 0, Y: 0},
						Content: func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 30,
								ItemKey:    func(idx int) string { return "k-" + strconv.Itoa(idx) },
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									el := Div().ID("ab-row0").Style(vsBoxStyle(60, 30))
									if attach.Get(vc) {
										el = el.Ref(r)
									}
									return el
								},
							}).Style(vsBoxStyle(80, 40))
						},
					}),
					Overlay(OverlaySpec{
						AnchorRef: r,
						Content: func(*Cx) Element {
							return Div().ID("ov2-ab-anchored").Style(vsBoxStyle(20, 10))
						},
					}),
				),
				Width:                160,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			if _, err := hc.Inspect("ov2-ab-anchored"); err != nil {
				t.Fatalf("Frame 1 expected ov2-ab-anchored mounted: %v", err)
			}
			// Row 0 abandons Ref(r) in-place with zero unmounts -> Ov2 must NOT stay anchored to stale N0!
			hc.Run(func(any) { attach.Set(false) })
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("abandon VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			if _, err := hc.Inspect("ov2-ab-anchored"); err == nil {
				t.Fatal("Frame 2 expected ov2-ab-anchored unmounted after row 0 abandoned Ref(r) in-place")
			}
		})

		t.Run("whitebox_stale_live_owner_overwritten_and_purged_all_5_handles", func(t *testing.T) {
			tr := newTreeStore(NewApp())
			s := &overlayScratch{}
			s.ensureMaps()
			ov := tr.arena.alloc()
			ov.kind = kindOverlay
			nOld := tr.arena.alloc()
			nOld.kind = kindOverflowRow
			nOld.parentPtr = ov
			nNew := tr.arena.alloc()
			nNew.kind = kindOverflowRow
			nNew.parentPtr = ov
			nNewText := tr.arena.alloc()
			nNewText.kind = kindEditableText
			nNewText.parentPtr = ov

			gk := NewGlobalKey()
			ref := NewRef()
			ovState := NewOverflowState()
			tfState := NewTextFieldState("x")
			ctrl := NewScrollController()

			// nOld is LIVE (not flagDead), but no longer owns any of the 5 handles!
			s.frameGKs[gk] = nOld.id
			s.frameRefs[ref] = nOld.id
			s.ovPendingRefs[ref] = nOld.id
			s.frameOverflowStates[ovState] = nOld.id
			s.seenTextStates[tfState] = nOld.id
			s.frameScrollControllers[ctrl] = nOld.id
			s.ovPendingScrollControllers[ctrl] = nOld.id

			// 1. Live challengers owning all 5 handles must overwrite stale live nOld with conflict == false.
			nNew.ensureCold().globalKey = gk
			nNew.ensureCold().ref = ref
			nNew.ensureCold().overflow = &overflowCold{state: ovState}
			nNew.ensureCold().scroll = &scrollCold{controller: ctrl}
			nNewText.ensureCold().editable = &editableCold{state: tfState}
			if publishSingleNodeToOverlayMaps(tr, s, ov.id, nNew) || publishSingleNodeToOverlayMaps(tr, s, ov.id, nNewText) {
				t.Fatal("stale live previous owner must be overwritten without reporting conflict")
			}
			if s.frameGKs[gk] != nNew.id || s.frameRefs[ref] != nNew.id || s.ovPendingRefs[ref] != nNew.id ||
				s.frameOverflowStates[ovState] != nNew.id || s.seenTextStates[tfState] != nNewText.id ||
				s.frameScrollControllers[ctrl] != nNew.id || s.ovPendingScrollControllers[ctrl] != nNew.id {
				t.Fatal("expected all 5 handle maps updated to live new owners")
			}

			// 2. Abandon all 5 handles on live nodes -> purgeDeadOrUnmountedFromOverlayMaps(nil) must delete all 5.
			nNew.cold.globalKey = GlobalKey{}
			nNew.cold.ref = nil
			nNew.cold.overflow.state = nil
			nNew.cold.scroll.controller = nil
			nNewText.cold.editable.state = nil
			purgeDeadOrUnmountedFromOverlayMaps(tr, s, nil)
			if len(s.frameGKs) != 0 || len(s.frameRefs) != 0 || len(s.ovPendingRefs) != 0 ||
				len(s.frameOverflowStates) != 0 || len(s.seenTextStates) != 0 ||
				len(s.frameScrollControllers) != 0 || len(s.ovPendingScrollControllers) != 0 {
				t.Fatalf("expected all 5 abandoned handle maps empty after purge")
			}
		})
	})

	// 9. P1-3: Overlay nested VirtualScrolls (6 & 8 levels > maxTightBoxRoundsPerFrame=4)
	//    reach target index 5 across all levels in a single round via incremental row publish.
	t.Run("R1_P1_3_OverlayNestedVirtualScrollSingleRoundPull", func(t *testing.T) {
		for _, depth := range []int{6, 8} {
			for _, hot := range []bool{false, true} {
				sub := "depth" + strconv.Itoa(depth) + "_cold"
				if hot {
					sub = "depth" + strconv.Itoa(depth) + "_hot"
				}
				t.Run(sub, func(t *testing.T) {
					ctrls := make([]*ScrollController, depth)
					for i := range depth {
						ctrls[i] = NewScrollController()
					}
					var buildLevel func(d int) Element
					buildLevel = func(d int) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  10,
							ItemExtent: 20,
							Overscan:   0,
							Controller: ctrls[d],
							BuildItem: func(_ *VirtualScrollContext, idx int) Element {
								if idx == 5 && d+1 < depth {
									return buildLevel(d + 1)
								}
								return Div().ID("ovnest-d" + strconv.Itoa(d) + "-r" + strconv.Itoa(idx))
							},
						}).Style(vsBoxStyle(100, 20))
					}
					show := NewState(hot)
					root := Func(func(cx *Cx) Element {
						if !show.Get(cx) {
							return Div().ID("ovnest-empty")
						}
						return Overlay(OverlaySpec{
							Position: &Point{X: 0, Y: 0},
							Content:  func(*Cx) Element { return buildLevel(0) },
						})
					})
					settled := make([]bool, depth)
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root:                 root,
						Width:                140,
						Height:               100,
						VerifyIncremental:    true,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					hc.win.Run(func(cx *Cx) {
						if !hot {
							show.Set(true)
						}
						for i := range depth {
							k := i
							ctrls[k].ScrollToIndex(cx, 5, ScrollOptions{
								OnSettled: func(_ *Cx, ok bool) { settled[k] = ok },
							})
						}
					})
					hc.Frame()
					hc.Settle()
					if hc.win.pipeline.lastVerifyErr != nil {
						t.Fatalf("%s VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
					}
					if errs := hc.Errors(); len(errs) != 0 {
						t.Fatalf("%s unexpected overlay errors (rounds exceeded?): %v", sub, errs)
					}
					for i := range depth {
						if !settled[i] || ctrls[i].Offset().Y != 100 {
							t.Fatalf("%s level %d: settled=%v offY=%v want (true, 100)", sub, i, settled[i], ctrls[i].Offset().Y)
						}
					}
					leafID := "ovnest-d" + strconv.Itoa(depth-1) + "-r5"
					if _, err := hc.Inspect(leafID); err != nil {
						t.Fatalf("%s expected leaf %s mounted: %v", sub, leafID, err)
					}
				})
			}
		}
	})

	// 10. P2-A: Budget-truncated VS skips all non-Flash FIFO controller commands (settles false),
	//     and depth >= 16 VS skips FIFO ScrollToIndex projection without 4-round spin or errPostLayoutRoundsExceeded.
	t.Run("R1_P2_A_TruncatedAndDepth16FIFOCommands", func(t *testing.T) {
		t.Run("truncated_300_dirty_vs_scroll_to_bottom_and_by_settle_false", func(t *testing.T) {
			for _, cmdKind := range []string{"ScrollToBottom", "ScrollBy"} {
				t.Run(cmdKind, func(t *testing.T) {
					const totalVS = 270
					tick := NewState(0)
					geoRef := NewRef()
					tailCtrl := NewScrollController()
					var settledSeen, settledOK bool
					hc := newHeadlessCore(corebridge.HeadlessConfig{
						Root: Column(
							ScrollView(ScrollViewSpec{
								Axis: ScrollAxisVertical,
								Child: Column(
									// Already visible at offset=0 so geoRef.ScrollIntoView blocks pull-on-visit
									// without triggering a second post-layout round that would drain the remaining 14 VS.
									Div().Ref(geoRef).Style(vsBoxStyle(40, 20)),
									Div().Style(vsBoxStyle(40, 40)),
								),
							}).Style(vsBoxStyle(60, 20)),
							Func(func(cx *Cx) Element {
								tVal := tick.Get(cx)
								children := make([]Element, totalVS)
								for i := range totalVS {
									var c *ScrollController
									if i == totalVS-1 {
										c = tailCtrl
									}
									children[i] = VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  5 + tVal,
										ItemExtent: 10,
										Controller: c,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											return Div().ID("trunc-" + strconv.Itoa(tVal) + "-" + strconv.Itoa(idx))
										},
									}).Style(vsBoxStyle(40, 20))
								}
								return Column(children...)
							}),
						),
						Width:                100,
						Height:               100,
						VerifyIncremental:    false,
						VerifyIncrementalSet: true,
					})
					defer hc.Close()
					// Frame 2: dirty all 270 VS containers -> #269 is truncated (>256 budget).
					// Preceding geoRef.ScrollIntoView routes tailCtrl command to FIFO (pull == nil),
					// where isTruncatedVirtualScrollCmd MUST skip it so processRemainingScrollCommands settles false!
					hc.win.Run(func(cx *Cx) {
						tick.Set(1)
						geoRef.ScrollIntoView(cx, ScrollOptions{})
						opts := ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
							settledSeen = true
							settledOK = ok
						}}
						if cmdKind == "ScrollToBottom" {
							tailCtrl.ScrollToBottom(cx, opts)
						} else {
							tailCtrl.ScrollBy(cx, Point{Y: 20}, opts)
						}
					})
					hc.Frame()
					if !settledSeen || settledOK {
						t.Fatalf("%s on truncated VS: settledSeen=%v settledOK=%v, want (true, false)", cmdKind, settledSeen, settledOK)
					}
					if tailCtrl.Offset().Y != 0 {
						t.Fatalf("%s on truncated VS unexpectedly moved offset to %v", cmdKind, tailCtrl.Offset().Y)
					}
				})
			}
		})

		t.Run("depth16_fifo_scroll_to_index_skips_without_spin_or_rounds_exceeded", func(t *testing.T) {
			geoRef := NewRef()
			deepCtrl := NewScrollController()
			extentCalled := false
			var buildNest func(d int) Element
			buildNest = func(d int) Element {
				if d == maxVirtualScrollNestDepth {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  5,
						Controller: deepCtrl,
						ItemExtentAt: func(int) float32 {
							extentCalled = true
							panic("depth16-extent-must-not-run")
						},
						BuildItem: func(_ *VirtualScrollContext, _ int) Element { return Div() },
					}).Style(vsBoxStyle(40, 20))
				}
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 20,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return buildNest(d + 1) },
				}).Style(vsBoxStyle(40, 20))
			}
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Column(
					ScrollView(ScrollViewSpec{
						Axis: ScrollAxisVertical,
						Child: Column(
							Div().Style(vsBoxStyle(40, 40)),
							Div().Ref(geoRef).Style(vsBoxStyle(40, 20)),
						),
					}).Style(vsBoxStyle(60, 20)),
					buildNest(0),
				),
				Width:                100,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()
			beforeErrs := len(hc.Errors())
			var settledSeen, settledOK bool
			hc.win.Run(func(cx *Cx) {
				geoRef.ScrollIntoView(cx, ScrollOptions{})
				deepCtrl.ScrollToIndex(cx, 2, ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) {
						settledSeen = true
						settledOK = ok
					},
				})
			})
			hc.Frame()
			hc.Settle()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("depth16 VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			if extentCalled {
				t.Fatal("depth >= 16 FIFO ScrollToIndex must NOT invoke ItemExtentAt")
			}
			for _, e := range hc.Errors()[beforeErrs:] {
				if errors.Is(e, errPostLayoutRoundsExceeded) {
					t.Fatalf("depth >= 16 FIFO ScrollToIndex must NOT trigger errPostLayoutRoundsExceeded: %v", hc.Errors()[beforeErrs:])
				}
			}
			if !settledSeen || settledOK {
				t.Fatalf("depth >= 16 FIFO ScrollToIndex: settledSeen=%v settledOK=%v, want (true, false)", settledSeen, settledOK)
			}
		})
	})

	// 11. P2-B: Outer ScrollToNode targeting a descendant inside an inner VirtualScroll
	//     must block inner VS from pulling ahead and unmounting the target before FIFO runs.
	t.Run("R1_P2_B_OuterScrollToNodeBlocksInnerVSPull", func(t *testing.T) {
		outerCtrl := NewScrollController()
		innerCtrl := NewScrollController()
		targetRef := NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: outerCtrl,
				Child: Column(
					Div().Style(vsBoxStyle(80, 100)),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  20,
						ItemExtent: 20,
						Overscan:   0,
						Controller: innerCtrl,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							if idx == 10 {
								return Div().Ref(targetRef).ID("p2b-inner-r10")
							}
							return Div().ID("p2b-inner-r-" + strconv.Itoa(idx))
						},
					}).Style(vsBoxStyle(80, 40)),
				),
			}).Style(vsBoxStyle(100, 60)),
			Width:                120,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		// Setup: scroll inner VS to Y=200 so row 10 is mounted; outerCtrl remains at Y=0.
		hc.win.Run(func(cx *Cx) { innerCtrl.ScrollToY(cx, 200, ScrollOptions{}) })
		hc.Frame()
		targetID := targetRef.NodeID()
		if !targetID.Valid() {
			t.Fatal("setup: expected targetRef mounted in row 10")
		}
		// Direct predicate check: trailing outerCtrl.ScrollToNode(targetID) targeting a descendant of innerVS
		// must make hasPullableScrollCmd(innerVS) return false.
		innerVSNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		stCheck := &presentRestartState{
			scrollBatch: scrollCmdBatch{
				cmds: []scrollCommand{
					{kind: scrollCmdToY, ctrl: innerCtrl, offset: Point{Y: 0}},
					{kind: scrollCmdToNode, ctrl: outerCtrl, targetNodeID: targetID},
				},
				consumed: []bool{false, false},
			},
		}
		if hc.win.pipeline.hasPullableScrollCmd(stCheck, nil, innerVSNode) {
			t.Fatal("P2-B: outer ScrollToNode targeting inner VS descendant must block inner VS pull-on-visit")
		}

		var innerOK bool
		hc.win.Run(func(cx *Cx) {
			// Without P2-B, innerCtrl.ScrollToY(0) would pull-on-visit during DFS and unmount row 10
			// before outerCtrl.ScrollToNode(targetID) runs in FIFO, leaving outerCtrl.Offset().Y == 0!
			// With P2-B, both enter FIFO while row 10 is still alive, so outerCtrl scrolls to maxY=80.
			innerCtrl.ScrollToY(cx, 0, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { innerOK = ok }})
			outerCtrl.ScrollToNode(cx, targetID, ScrollOptions{})
		})
		hc.Frame()
		hc.Settle()
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("P2-B VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}
		if !innerOK || outerCtrl.Offset().Y != 80 || innerCtrl.Offset().Y != 0 {
			t.Fatalf("P2-B unexpected state: innerOK=%v outerY=%v (want 80) innerY=%v (want 0)",
				innerOK, outerCtrl.Offset().Y, innerCtrl.Offset().Y)
		}
	})

	// 12. R2 P1-1: After an intra-frame overlay restart clears overlayScratch s,
	//     pass 2 outer VS skipping/short-circuiting on descent MUST still publish its
	//     mounted row shells into s so nested VS_1 resolves ctrl1 identically in Hot and Cold.
	t.Run("R2_P1_1_OverlayRestartOuterVSSkipOrShortCircuitRepublishesRows", func(t *testing.T) {
		for _, hot := range []bool{true, false} {
			sub := "hot"
			if !hot {
				sub = "cold_fresh_overlay"
			}
			t.Run(sub, func(t *testing.T) {
				showOv := NewState(hot)
				trip := NewState(false)
				ctrl1 := NewScrollController()
				var settledOK bool

				buildOverlay := func() Element {
					return Overlay(OverlaySpec{
						Position: &Point{X: 0, Y: 0},
						Content: func(*Cx) Element {
							// Root VS_0 has 2 rows:
							//   Row 0 -> VS_0a -> EB(VS_bad) which panics and triggers intra-frame restart on trip;
							//   Row 1 -> EB(VS_1(ctrl1)) where VS_1 panics at idx==0 on trip, so ctrl1.ScrollToIndex(5)
							//            MUST resolve VS_1 on pass 2 even when outer VS_0 skips/short-circuits!
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  2,
								ItemExtent: 20,
								BuildItem: func(_ *VirtualScrollContext, outerIdx int) Element {
									if outerIdx == 0 {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 20,
											BuildItem: func(_ *VirtualScrollContext, _ int) Element {
												return ErrorBoundary(
													func(*Cx) Element {
														return VirtualScroll(VirtualScrollSpec{
															Axis:       ScrollAxisVertical,
															ItemCount:  1,
															ItemExtent: 20,
															BuildItem: func(vc *VirtualScrollContext, _ int) Element {
																if trip.Get(vc) {
																	panic("r2-p11-row0-restart")
																}
																return Div().ID("r2-p11-bad-ok")
															},
														}).Style(vsBoxStyle(80, 20))
													},
													func(_ error, _ func()) Element { return Div().ID("r2-p11-bad-fb") },
												)
											},
										}).Style(vsBoxStyle(80, 20))
									}
									return ErrorBoundary(
										func(*Cx) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  10,
												ItemExtent: 20,
												Overscan:   0,
												Controller: ctrl1,
												BuildItem: func(vc *VirtualScrollContext, idx int) Element {
													if trip.Get(vc) && idx == 0 {
														panic("r2-p11-vs1-row0-panic")
													}
													return Div().ID("r2-p11-vs1-r-" + strconv.Itoa(idx))
												},
											}).Style(vsBoxStyle(80, 20))
										},
										func(_ error, _ func()) Element { return Div().ID("r2-p11-vs1-fb") },
									)
								},
							}).Style(vsBoxStyle(100, 80))
						},
					})
				}

				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Func(func(cx *Cx) Element {
						if !showOv.Get(cx) {
							return Div().ID("r2-p11-hidden")
						}
						return buildOverlay()
					}),
					Width:                140,
					Height:               120,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				hc.win.Run(func(cx *Cx) {
					if !hot {
						showOv.Set(true)
					}
					trip.Set(true)
					ctrl1.ScrollToIndex(cx, 5, ScrollOptions{
						OnSettled: func(_ *Cx, ok bool) { settledOK = ok },
					})
				})
				hc.Frame()
				hc.Settle()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("%s VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
				}
				if !settledOK || ctrl1.Offset().Y != 100 {
					t.Fatalf("%s ctrl1: settledOK=%v offY=%v, want (true, 100)", sub, settledOK, ctrl1.Offset().Y)
				}
				if _, err := hc.Inspect("r2-p11-vs1-r-5"); err != nil {
					t.Fatalf("%s expected healthy VS_1 row 5 mounted: %v", sub, err)
				}
				if _, err := hc.Inspect("r2-p11-vs1-fb"); err == nil {
					t.Fatalf("%s VS_1 must NOT have fallen back to EB fallback", sub)
				}
				if _, err := hc.Inspect("r2-p11-bad-fb"); err != nil {
					t.Fatalf("%s expected VS_bad fallback mounted: %v", sub, err)
				}
			})
		}
	})

	// 13. R2 P1-2: Overlay handle publish strictly enforces D4724 #3 (same-layer healthy beats
	//     failed ErrorBoundary fallback) across DFS, shell publish, two-phase layer full publish,
	//     and canWriteOverlayHandle same-layer healthy overwrite.
	t.Run("R2_P1_2_OverlayHealthyFirstPublishAndOverwrite", func(t *testing.T) {
		// (1) Earlier VS_A in-row failed EB fallback steals ctrl (ScrollView or VirtualScroll);
		//     later healthy VS_B mounts VS_healthy(ctrl) -> healthy MUST win, scroll to 80, settle true,
		//     emit zero errScrollToIndexUnsupported, and arbitrate away the stealing fallback.
		for _, thiefKind := range []string{"ScrollView", "VirtualScroll"} {
			t.Run("inrow_failed_fallback_thief_"+thiefKind, func(t *testing.T) {
				ctrl := NewScrollController()
				trip := NewState(false)
				var settledOK bool
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Overlay(OverlaySpec{
						Position: &Point{X: 0, Y: 0},
						Content: func(*Cx) Element {
							return Column(
								ErrorBoundary(
									func(*Cx) Element {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  1,
											ItemExtent: 30,
											BuildItem: func(_ *VirtualScrollContext, _ int) Element {
												return ErrorBoundary(
													func(cx *Cx) Element {
														if trip.Get(cx) {
															panic("r2-p12-thief-boom")
														}
														return Div().ID("r2-p12-a-ok")
													},
													func(_ error, _ func()) Element {
														if thiefKind == "ScrollView" {
															return ScrollView(ScrollViewSpec{
																Axis:       ScrollAxisVertical,
																Controller: ctrl,
																Child:      Div().ID("r2-p12-thief-sv").Style(vsBoxStyle(60, 200)),
															}).Style(vsBoxStyle(60, 30))
														}
														return VirtualScroll(VirtualScrollSpec{
															Axis:       ScrollAxisVertical,
															ItemCount:  10,
															ItemExtent: 20,
															Controller: ctrl,
															BuildItem: func(_ *VirtualScrollContext, idx int) Element {
																return Div().ID("r2-p12-thief-vs-" + strconv.Itoa(idx))
															},
														}).Style(vsBoxStyle(60, 30))
													},
												)
											},
										}).Style(vsBoxStyle(80, 30))
									},
									func(_ error, _ func()) Element { return Div().ID("r2-p12-vsa-outer-fb") },
								),
								VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  1,
									ItemExtent: 20,
									BuildItem: func(_ *VirtualScrollContext, _ int) Element {
										return VirtualScroll(VirtualScrollSpec{
											Axis:       ScrollAxisVertical,
											ItemCount:  10,
											ItemExtent: 20,
											Overscan:   0,
											Controller: ctrl,
											BuildItem: func(_ *VirtualScrollContext, idx int) Element {
												return Div().ID("r2-p12-healthy-r-" + strconv.Itoa(idx))
											},
										}).Style(vsBoxStyle(80, 20))
									},
								}).Style(vsBoxStyle(80, 20)),
							)
						},
					}),
					Width:                120,
					Height:               100,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				hc.win.Run(func(cx *Cx) {
					trip.Set(true)
					ctrl.ScrollToIndex(cx, 4, ScrollOptions{
						OnSettled: func(_ *Cx, ok bool) { settledOK = ok },
					})
				})
				hc.Frame()
				hc.Settle()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("%s VerifyIncremental failed: %v", thiefKind, hc.win.pipeline.lastVerifyErr)
				}
				for _, e := range hc.Errors() {
					if errors.Is(e, errScrollToIndexUnsupported) {
						t.Fatalf("%s unexpected errScrollToIndexUnsupported: %v", thiefKind, hc.Errors())
					}
				}
				if !settledOK || ctrl.Offset().Y != 80 {
					t.Fatalf("%s healthy VS_B: settledOK=%v offY=%v want (true, 80)", thiefKind, settledOK, ctrl.Offset().Y)
				}
				if _, err := hc.Inspect("r2-p12-healthy-r-4"); err != nil {
					t.Fatalf("%s expected healthy row 4 mounted: %v", thiefKind, err)
				}
				if _, err := hc.Inspect("r2-p12-vsa-outer-fb"); err != nil {
					t.Fatalf("%s expected stealing fallback arbitrated to outer fallback: %v", thiefKind, err)
				}
			})
		}

		// (2) Earlier overlay shell failed EB fallback directly mounts VS_thief(ctrl),
		//     while later healthy VS_B mounts VS_healthy(ctrl) -> healthy MUST win and command is not stolen.
		t.Run("shell_failed_fallback_vs_thief", func(t *testing.T) {
			ctrl := NewScrollController()
			trip := NewState(false)
			var settledOK bool
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(cx *Cx) Element {
											if trip.Get(cx) {
												panic("r2-p12-shell-thief-boom")
											}
											return Div().ID("r2-p12-shell-ok")
										},
										func(_ error, _ func()) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  10,
												ItemExtent: 20,
												Controller: ctrl,
												BuildItem: func(_ *VirtualScrollContext, idx int) Element {
													return Div().ID("r2-p12-shell-thief-" + strconv.Itoa(idx))
												},
											}).Style(vsBoxStyle(60, 20))
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("r2-p12-shell-outer-fb") },
							),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(_ *VirtualScrollContext, _ int) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  10,
										ItemExtent: 20,
										Overscan:   0,
										Controller: ctrl,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											return Div().ID("r2-p12-shell-healthy-r-" + strconv.Itoa(idx))
										},
									}).Style(vsBoxStyle(80, 20))
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.win.Run(func(cx *Cx) {
				trip.Set(true)
				ctrl.ScrollToIndex(cx, 4, ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) { settledOK = ok },
				})
			})
			hc.Frame()
			hc.Settle()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("shell thief VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
			}
			if !settledOK || ctrl.Offset().Y != 80 {
				t.Fatalf("shell thief healthy VS_B: settledOK=%v offY=%v want (true, 80)", settledOK, ctrl.Offset().Y)
			}
			if _, err := hc.Inspect("r2-p12-shell-healthy-r-4"); err != nil {
				t.Fatalf("shell thief expected healthy row 4 mounted: %v", err)
			}
			if _, err := hc.Inspect("r2-p12-shell-outer-fb"); err != nil {
				t.Fatalf("shell thief expected stealing shell fallback arbitrated: %v", err)
			}
		})

		// (3) Legitimate conflict-free failed EB fallback mounting ScrollView(ctrl) + Ref(r)
		//     works both when virtualScrollCount == 0 and when virtualScrollCount > 0.
		for _, withVS := range []bool{false, true} {
			sub := "legit_fallback_no_vs"
			if withVS {
				sub = "legit_fallback_with_vs"
			}
			t.Run(sub, func(t *testing.T) {
				ctrl := NewScrollController()
				ref := NewRef()
				trip := NewState(false)
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Overlay(OverlaySpec{
						Position: &Point{X: 0, Y: 0},
						Content: func(*Cx) Element {
							children := []Element{
								ErrorBoundary(
									func(cx *Cx) Element {
										if trip.Get(cx) {
											panic("r2-p12-legit-fb")
										}
										return Div().ID("r2-p12-legit-ok")
									},
									func(_ error, _ func()) Element {
										return ScrollView(ScrollViewSpec{
											Axis:       ScrollAxisVertical,
											Controller: ctrl,
											Child: Column(
												Div().Style(vsBoxStyle(60, 60)),
												Div().Ref(ref).ID("r2-p12-legit-target").Style(vsBoxStyle(60, 20)),
											),
										}).Style(vsBoxStyle(60, 30))
									},
								),
							}
							if withVS {
								children = append(children, VirtualScroll(VirtualScrollSpec{
									Axis:       ScrollAxisVertical,
									ItemCount:  2,
									ItemExtent: 20,
									BuildItem:  func(_ *VirtualScrollContext, idx int) Element { return Div().ID("r2-p12-sib-" + strconv.Itoa(idx)) },
								}).Style(vsBoxStyle(60, 40)))
							}
							return Column(children...)
						},
					}),
					Width:                120,
					Height:               120,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				// Frame 2: trip EB into fallback and scroll its ScrollView via ctrl in the same frame!
				var ctrlOK bool
				hc.win.Run(func(cx *Cx) {
					trip.Set(true)
					ctrl.ScrollToY(cx, 30, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ctrlOK = ok }})
				})
				hc.Frame()
				hc.Settle()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("%s Frame 2 VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
				}
				if !ctrlOK || ctrl.Offset().Y != 30 {
					t.Fatalf("%s Frame 2 fallback ScrollView: ok=%v offY=%v want (true, 30)", sub, ctrlOK, ctrl.Offset().Y)
				}
				// Frame 3: ScrollIntoView on Ref inside legitimate fallback settles true.
				var refOK bool
				hc.win.Run(func(cx *Cx) {
					ref.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { refOK = ok }})
				})
				hc.Frame()
				hc.Settle()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("%s Frame 3 VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
				}
				if !refOK || ctrl.Offset().Y != 50 {
					t.Fatalf("%s Frame 3 fallback Ref.ScrollIntoView: ok=%v offY=%v want (true, 50)", sub, refOK, ctrl.Offset().Y)
				}
			})
		}

		// (4) Same-layer healthy overwrites failed-fallback owner in canWriteOverlayHandle (write=true, conflict=true),
		//     while cross-overlay earlier owner is preserved without overwrite (write=false, conflict=true).
		t.Run("canWriteOverlayHandle_same_layer_healthy_overwrite_vs_cross_layer_preserve", func(t *testing.T) {
			tr := newTreeStore(NewApp())
			s := &overlayScratch{}
			s.ensureMaps()
			ovA := tr.arena.alloc()
			ovA.kind = kindOverlay
			ovB := tr.arena.alloc()
			ovB.kind = kindOverlay
			ebA := tr.arena.alloc()
			ebA.kind = kindErrorBoundary
			ebA.parentPtr = ovA
			ebA.ensureCold().boundary = &errorBoundaryCold{failed: true}
			fallbackA := tr.arena.alloc()
			fallbackA.parentPtr = ebA
			healthyA := tr.arena.alloc()
			healthyA.parentPtr = ovA
			healthyB := tr.arena.alloc()
			healthyB.parentPtr = ovB

			gkSame := NewGlobalKey()
			refSame := NewRef()
			ctrlSame := NewScrollController()
			refCross := NewRef()

			fallbackA.ensureCold().globalKey = gkSame
			fallbackA.ensureCold().ref = refSame
			fallbackA.ensureCold().scroll = &scrollCold{controller: ctrlSame}
			s.frameGKs[gkSame] = fallbackA.id
			s.frameRefs[refSame] = fallbackA.id
			s.ovPendingRefs[refSame] = fallbackA.id
			s.frameScrollControllers[ctrlSame] = fallbackA.id
			s.ovPendingScrollControllers[ctrlSame] = fallbackA.id

			// Same-layer healthyA overwrites failed fallbackA and still reports conflict=true for layer arbitration.
			healthyA.ensureCold().globalKey = gkSame
			healthyA.ensureCold().ref = refSame
			healthyA.ensureCold().scroll = &scrollCold{controller: ctrlSame}
			if !publishSingleNodeToOverlayMaps(tr, s, ovA.id, healthyA) {
				t.Fatal("same-layer healthy overwrite must still report conflict=true to trigger arbitration")
			}
			if s.frameGKs[gkSame] != healthyA.id || s.frameRefs[refSame] != healthyA.id || s.ovPendingRefs[refSame] != healthyA.id ||
				s.frameScrollControllers[ctrlSame] != healthyA.id || s.ovPendingScrollControllers[ctrlSame] != healthyA.id {
				t.Fatal("same-layer healthy node must overwrite failed-boundary fallback in overlay maps")
			}

			// Cross-overlay healthyB must NOT overwrite earlier ovA failed fallback owner.
			fallbackA.cold.ref = refCross
			s.frameRefs[refCross] = fallbackA.id
			s.ovPendingRefs[refCross] = fallbackA.id
			healthyB.ensureCold().ref = refCross
			if !publishSingleNodeToOverlayMaps(tr, s, ovB.id, healthyB) {
				t.Fatal("cross-overlay duplicate Ref must report conflict=true")
			}
			if s.frameRefs[refCross] != fallbackA.id || s.ovPendingRefs[refCross] != fallbackA.id {
				t.Fatal("cross-overlay healthy node must preserve earlier overlay winner without overwrite")
			}
		})
	})

	// 14. R2 P1-3: In-place row content mutation (topoChanged == false && contentChanged == true)
	//     must mark tree.ids.dirty and tree.actionsDirty so anonymous newly added children get valid
	//     idIndex paths and appear in exported SemanticTree with VerifyIncremental parity.
	t.Run("R2_P1_3_InPlaceRowMutationMarksIDsAndActionsDirty", func(t *testing.T) {
		showHello := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if showHello.Get(vc) {
						return Column(Div(), Text("hello"))
					}
					return Column(Div())
				},
			}).Style(vsBoxStyle(120, 40)),
			Width:                140,
			Height:               60,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) { showHello.Set(true) })
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("in-place row mutation VerifyIncremental failed: %v", hc.win.pipeline.lastVerifyErr)
		}
		semStr := hc.win.pipeline.tree.sem.tree.String()
		if !strings.Contains(semStr, "hello") {
			t.Fatalf("expected exported SemanticTree to include anonymous Text(\"hello\"), got:\n%s", semStr)
		}
	})

	// 15. R2 P2-1: depth >= 16 VirtualScroll skips non-ScrollToIndex controller commands
	//     (ScrollToBottom / ScrollBy) cleanly -> settles false, keeps offset 0, zero errPostLayoutRoundsExceeded.
	t.Run("R2_P2_1_Depth16NonToIndexControllerCmdsSkipped", func(t *testing.T) {
		for _, cmdKind := range []string{"ScrollToBottom", "ScrollBy"} {
			t.Run(cmdKind, func(t *testing.T) {
				geoRef := NewRef()
				deepCtrl := NewScrollController()
				var buildNest func(d int) Element
				buildNest = func(d int) Element {
					if d == maxVirtualScrollNestDepth {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  5,
							ItemExtent: 20,
							Controller: deepCtrl,
							BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
						}).Style(vsBoxStyle(40, 20))
					}
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return buildNest(d + 1) },
					}).Style(vsBoxStyle(40, 20))
				}
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root: Column(
						ScrollView(ScrollViewSpec{
							Axis: ScrollAxisVertical,
							Child: Column(
								Div().Ref(geoRef).Style(vsBoxStyle(40, 20)),
								Div().Style(vsBoxStyle(40, 40)),
							),
						}).Style(vsBoxStyle(60, 20)),
						buildNest(0),
					),
					Width:                100,
					Height:               100,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				beforeErrs := len(hc.Errors())
				var settledSeen, settledOK bool
				hc.win.Run(func(cx *Cx) {
					geoRef.ScrollIntoView(cx, ScrollOptions{})
					opts := ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
						settledSeen = true
						settledOK = ok
					}}
					if cmdKind == "ScrollToBottom" {
						deepCtrl.ScrollToBottom(cx, opts)
					} else {
						deepCtrl.ScrollBy(cx, Point{Y: 20}, opts)
					}
				})
				hc.Frame()
				hc.Settle()
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("depth16 %s VerifyIncremental failed: %v", cmdKind, hc.win.pipeline.lastVerifyErr)
				}
				for _, e := range hc.Errors()[beforeErrs:] {
					if errors.Is(e, errPostLayoutRoundsExceeded) {
						t.Fatalf("depth16 %s must NOT trigger errPostLayoutRoundsExceeded: %v", cmdKind, hc.Errors()[beforeErrs:])
					}
				}
				if !settledSeen || settledOK {
					t.Fatalf("depth16 %s: settledSeen=%v settledOK=%v, want (true, false)", cmdKind, settledSeen, settledOK)
				}
				if deepCtrl.Offset().Y != 0 {
					t.Fatalf("depth16 %s unexpectedly moved offset to %v", cmdKind, deepCtrl.Offset().Y)
				}
			})
		}
	})
}

// TestD4724R2PreOverlayStyleFallbackDefer verifies that when an ErrorBoundary inside
// an Overlay panics during runOverlayStylePhaseInternal (in-place same-layer recovery
// without main restart), lifecycle.go passes bn.children into publishLiveSubtreeToOverlayMaps.
// When VirtualScroll containers exist, failed fallback roots (isInsideFailedBoundaryInLayer(r))
// MUST be skipped so a stealing VS_thief(ctrl) inside the fallback cannot write s before
// Round 0 DFS and permanently consume ctrl.ScrollToIndex ahead of healthy VS_outer -> VS_inner(ctrl).
func TestD4724R2PreOverlayStyleFallbackDefer(t *testing.T) {
	for _, hot := range []bool{false, true} {
		sub := "cold_fresh_overlay"
		if hot {
			sub = "hot"
		}
		t.Run(sub, func(t *testing.T) {
			showOv := NewState(hot)
			trip := NewState(false)
			ctrl := NewScrollController()
			var settledOK bool

			buildOverlay := func() Element {
				return Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return ErrorBoundary(
										func(cx *Cx) Element {
											el := Div().ID("r2pre-style-eb-ok").Style(vsBoxStyle(60, 20))
											if trip.Get(cx) {
												el = el.Paint(PaintBindings{
													Style: func(FrameClock, *PaintStyleBuilder) {
														panic("r2pre-overlay-style-boom")
													},
												})
											}
											return el
										},
										func(_ error, _ func()) Element {
											return VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  10,
												ItemExtent: 20,
												Controller: ctrl,
												BuildItem: func(_ *VirtualScrollContext, idx int) Element {
													return Div().ID("r2pre-thief-r-" + strconv.Itoa(idx))
												},
											}).Style(vsBoxStyle(60, 20))
										},
									)
								},
								func(_ error, _ func()) Element { return Div().ID("r2pre-outer-fb") },
							),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 20,
								BuildItem: func(_ *VirtualScrollContext, _ int) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  10,
										ItemExtent: 20,
										Overscan:   0,
										Controller: ctrl,
										BuildItem: func(_ *VirtualScrollContext, idx int) Element {
											return Div().ID("r2pre-healthy-r-" + strconv.Itoa(idx))
										},
									}).Style(vsBoxStyle(80, 20))
								},
							}).Style(vsBoxStyle(80, 20)),
						)
					},
				})
			}

			hc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					if !showOv.Get(cx) {
						return Div().ID("r2pre-hidden")
					}
					return buildOverlay()
				}),
				Width:                120,
				Height:               100,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
			})
			defer hc.Close()

			hc.win.Run(func(cx *Cx) {
				if !hot {
					showOv.Set(true)
				}
				trip.Set(true)
				ctrl.ScrollToIndex(cx, 4, ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) { settledOK = ok },
				})
			})
			hc.Frame()
			hc.Settle()
			if hc.win.pipeline.lastVerifyErr != nil {
				t.Fatalf("%s VerifyIncremental failed: %v", sub, hc.win.pipeline.lastVerifyErr)
			}
			if !settledOK || ctrl.Offset().Y != 80 {
				t.Fatalf("%s healthy VS_inner: settledOK=%v offY=%v want (true, 80)", sub, settledOK, ctrl.Offset().Y)
			}
			if _, err := hc.Inspect("r2pre-healthy-r-4"); err != nil {
				t.Fatalf("%s expected healthy row 4 mounted: %v", sub, err)
			}
			if _, err := hc.Inspect("r2pre-outer-fb"); err != nil {
				t.Fatalf("%s expected stealing style-phase fallback arbitrated to outer fallback: %v", sub, err)
			}
		})
	}
}
