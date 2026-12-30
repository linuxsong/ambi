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

		// Same-container ScrollIntoView -> ScrollToIndex in one FIFO batch hits sc.offset != proj.projOffset recompute.
		sameRowRef := NewRef()
		ctrlSame := NewScrollController()
		hcSame := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  20,
				ItemExtent: 20,
				Overscan:   2,
				Controller: ctrlSame,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					if idx == 2 {
						return Div().Ref(sameRowRef).ID("h1a-same-r2")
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
			ctrlSame.ScrollToIndex(cx, 10, ScrollOptions{})
		})
		hcSame.Frame()
		if hcSame.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("H1a same-container FIFO VerifyIncremental failed: %v", hcSame.win.pipeline.lastVerifyErr)
		}
		// Index 10 spans [200, 220] with viewport=40 -> offset=180.
		if ctrlSame.Offset().Y != 180 {
			t.Fatalf("H1a same-container FIFO offY=%v want 180", ctrlSame.Offset().Y)
		}

		// 1b: Geometry command (both zero-delta already-visible AND moving) blocks pull-on-visit;
		// then FIFO ScrollToIndex triggers ItemExtentAt panic inside projectVirtualScrollForFIFO ->
		// MUST release owned extents, skip trailing ScrollToY on the same container, NEVER leak raw panic,
		// and route through next-round DFS into ErrorBoundary identically in Hot and Cold!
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

		// Overlay shell tombstone vs same-overlay VS in-row EB recovery (same frame: in-row EB skips shell tombstone 0
		// during recoverBoundaryTx; second shell EB preserves shell tombstone 0 in dropOwnLayerRowSeeds).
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
											// 1. Overlay shell EB that records gkShellTomb then panics on trip -> leaves tombstone 0 in s.frameGKs.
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
											// 2. Overlay VS with an in-row EB that panics when target=="inrow".
											VirtualScroll(VirtualScrollSpec{
												Axis:       ScrollAxisVertical,
												ItemCount:  1,
												ItemExtent: 20,
												BuildItem: func(_ *VirtualScrollContext, _ int) Element {
													return ErrorBoundary(
														func(cx *Cx) Element {
															if target == "inrow" && trip.Get(cx) {
																panic("ov-inrow-eb-boom")
															}
															return Div().ID("ov-inrow-ok")
														},
														func(_ error, _ func()) Element {
															return Div().ID("ov-inrow-fb-ok")
														},
													)
												},
											}).Style(vsBoxStyle(80, 20)),
											// 3. Second overlay shell EB that panics when target=="shell" and reuses gkShellTomb ->
											//    dropOwnLayerRowSeeds MUST preserve shell tombstone 0 so this escalates errDuplicateGlobalKey!
											ErrorBoundary(
												func(cx *Cx) Element {
													if target == "shell" && trip.Get(cx) {
														panic("ov-shell-eb2-boom")
													}
													return Div().ID("ov-shell-eb2-ok")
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
							t.Fatalf("inrow expected fallback mounted: %v", err)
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
	})
}
