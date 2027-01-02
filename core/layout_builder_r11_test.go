package core

import (
	"slices"
	"testing"
)

func r11RowEntry(t *testing.T, hc *headlessCore) *virtualRowEntry {
	t.Helper()
	vc := findFirstKind(hc.win.pipeline.tree.rootNode(), kindVirtualScroll).virtualCold()
	if len(vc.mountedRows) != 1 {
		t.Fatalf("mounted rows = %d, want 1", len(vc.mountedRows))
	}
	return &vc.mountedRows[0]
}

func r11PanicPaint(on bool) PaintBindings {
	if !on {
		return PaintBindings{}
	}
	return PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("r11 fallback style") }}
}

// An in-row boundary that catches a builder panic builds its fallback between two
// layout rounds. The next round must see the fallback's own style and visibility.
func TestVirtualRowLBFallbackIsStyledBeforeRelayout(t *testing.T) {
	cases := []struct {
		name          string
		hideFallback  bool
		emptyFallback bool
		panicFallback bool
		wantLeaf      string
	}{
		{name: "fallback style", wantLeaf: "inner-leaf"},
		{name: "fallback style panics", panicFallback: true, wantLeaf: "outer-leaf"},
		{name: "fallback hidden", hideFallback: true},
		{name: "fallback empty", emptyFallback: true},
	}
	for _, tc := range cases {
		for mode, verify := range r10Modes {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				boom := NewState(false)
				root := VirtualScroll(VirtualScrollSpec{
					Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 30,
					BuildItem: func(*VirtualScrollContext, int) Element {
						return ErrorBoundary(func(*Cx) Element {
							return ErrorBoundary(func(*Cx) Element {
								return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
									if boom.Get(cx) {
										panic("r11 row builder")
									}
									return r9Box("body-leaf", 20)
								})
							}, func(error, func()) Element {
								if tc.emptyFallback {
									return nil
								}
								return Div(r9Box("inner-leaf", 30)).Style(r10BoxStyle(60, 30, tc.hideFallback)).Paint(r11PanicPaint(tc.panicFallback))
							})
						}, func(error, func()) Element { return Div(r9Box("outer-leaf", 30)) })
					},
				}).Style(NewStyle().Width(100).Height(40).Build())
				hc := newLBHeadless(t, root, 120, 60, verify)
				r10RequireSettled(t, hc, "mount")
				check := func(label string) {
					t.Helper()
					r10RequireSettled(t, hc, label)
					if errs := hc.Errors(); len(errs) != 0 {
						t.Fatalf("%s: errors = %v, want the row to recover in place", label, errs)
					}
					if entry := r11RowEntry(t, hc); entry.hasLayoutBox != (tc.wantLeaf != "") {
						t.Fatalf("%s: row layout box recorded = %v", label, entry.hasLayoutBox)
					}
					if tc.wantLeaf == "" {
						return
					}
					info, err := hc.Inspect(tc.wantLeaf)
					if err != nil || info.Bounds.Width != 30 || info.Bounds.Height != 10 {
						t.Fatalf("%s: %s = %+v, err=%v, want 30x10", label, tc.wantLeaf, info.Bounds, err)
					}
				}
				hc.Run(func(any) { boom.Set(true) })
				check("frame that panics")
				hc.Frame()
				check("idle frame")
			})
		}
	}
}

// r11GridHosts place content in every scope that reports a layout error of its own.
func r11GridHosts() map[string]func(content Element) Element {
	anchorRef := NewRef()
	return map[string]func(content Element) Element{
		"main": func(content Element) Element { return content },
		"overlay": func(content Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content }}),
			)
		},
	}
}

func r11GridStyle(bad bool) Style {
	if bad {
		return r10BadGridStyle()
	}
	return r10BoxStyle(120, 60, false)
}

// A builder can cause the layout error that takes away its constraints. Its next
// trigger must still rebuild it, or the error stays until something outside changes.
func TestLayoutBuilderRebuildsOutOfItsOwnLayoutError(t *testing.T) {
	envKey := NewEnvironmentKey(false)
	for hostName, host := range r11GridHosts() {
		sources := map[string]func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element{
			"state": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return reader(func(cx *Cx) bool { return bad.Get(cx) })
			},
			"computed": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				derived := NewComputed(func(rc ReadContext) bool { return bad.Get(rc) })
				return reader(func(cx *Cx) bool { return derived.Get(cx) })
			},
			"provider": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return Func(func(cx *Cx) Element {
					return WithEnvironment(envKey, bad.Get(cx), reader(func(cx *Cx) bool { return ReadEnvironment(cx, envKey) }))
				})
			},
			"closure": func(bad *State[bool], reader func(read func(cx *Cx) bool) Element) Element {
				return Func(func(cx *Cx) Element {
					isBad := bad.Get(cx)
					return reader(func(*Cx) bool { return isBad })
				})
			},
		}
		readers := map[string]func(read func(cx *Cx) bool) Element{
			"builder": func(read func(cx *Cx) bool) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					return Div(r9Box("leaf", 30)).Style(r11GridStyle(read(cx)))
				})
			},
			"content": func(read func(cx *Cx) bool) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					return Func(func(cx *Cx) Element { return Div(r9Box("leaf", 30)).Style(r11GridStyle(read(cx))) })
				})
			},
			"nil builder": func(read func(cx *Cx) bool) Element {
				return Func(func(cx *Cx) Element {
					if !read(cx) {
						return LayoutBuilder(nil).ID("leaf").Style(NewStyle().Width(30).Height(10).Build())
					}
					return LayoutBuilder(func(*Cx, BoxConstraints) Element { return Div().Style(r10BadGridStyle()) }).ID("leaf").
						Style(NewStyle().Width(30).Height(10).Build())
				})
			},
		}
		for srcName, source := range sources {
			for readerName, reader := range readers {
				t.Run(hostName+"/"+srcName+"/"+readerName, func(t *testing.T) {
					bad := NewState(false)
					hc := newLBHeadless(t, Column(host(source(bad, reader))).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
					r10RequireSettled(t, hc, "mount")
					for round := range 2 {
						hc.Run(func(any) { bad.Set(true) })
						r10RequireSettled(t, hc, "error")
						if errs := hc.Errors(); len(errs) != 1 {
							t.Fatalf("round %d: errors = %v, want the layout error once", round, errs)
						}
						hc.Frame()
						r10RequireSettled(t, hc, "idle error")
						hc.Run(func(any) { bad.Set(false) })
						r10RequireSettled(t, hc, "recovery")
						if errs := hc.Errors(); len(errs) != 0 {
							t.Fatalf("round %d: errors after recovery = %v", round, errs)
						}
						if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
							t.Fatalf("round %d: leaf = %+v, err=%v, want width 30", round, info.Bounds, err)
						}
					}
				})
			}
		}
	}
}

// A builder whose rebuild does not clear the layout error absorbs its trigger after
// one attempt, and a builder that is not triggered does not run at all.
func TestLayoutBuilderLayoutErrorRebuildIsBounded(t *testing.T) {
	for hostName, host := range r11GridHosts() {
		t.Run(hostName, func(t *testing.T) {
			bad, width := NewState(false), NewState[float32](20)
			triggered, idle := 0, 0
			count := func(cx *Cx, builds *int) {
				if !IsVerifyReadOnly(cx) {
					*builds++
				}
			}
			root := host(Func(func(cx *Cx) Element {
				return Div(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						count(cx, &triggered)
						return r9Box("leaf", width.Get(cx))
					}),
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						count(cx, &idle)
						return r9Box("idle-leaf", 10)
					}),
				).Style(r11GridStyle(bad.Get(cx)))
			}))
			hc := newLBHeadless(t, Column(root).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
			hc.Run(func(any) { bad.Set(true) })
			r10RequireSettled(t, hc, "error")
			triggered, idle = 0, 0
			r10RunSettled(t, hc, "change under error", func() { width.Set(30) })
			if triggered != 1 || idle != 0 {
				t.Fatalf("builds under the error: triggered=%d idle=%d, want 1 and 0", triggered, idle)
			}
			if errs := hc.Errors(); len(errs) != 1 {
				t.Fatalf("errors = %v, want the layout error", errs)
			}
			r10RunSettled(t, hc, "error cleared outside", func() { bad.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// A builder mounted under a layout error has no constraints yet. It must neither keep
// frames busy nor miss its first build once the error is gone.
func TestLayoutBuilderMountedUnderLayoutErrorBuildsLater(t *testing.T) {
	for hostName, host := range r11GridHosts() {
		t.Run(hostName, func(t *testing.T) {
			bad := NewState(true)
			root := host(Func(func(cx *Cx) Element {
				return Div(r10LB(func(*Cx) Element { return r9Box("leaf", 30) })).Style(r11GridStyle(bad.Get(cx)))
			}))
			hc := newLBHeadless(t, Column(root).Style(NewStyle().Width(240).Height(160).Build()), 240, 160, hostName != "main")
			r10RequireSettled(t, hc, "mount")
			if errs := hc.Errors(); len(errs) != 1 {
				t.Fatalf("errors = %v, want the layout error", errs)
			}
			r10RunSettled(t, hc, "error cleared", func() { bad.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// Hidden content can turn invalid without failing layout. Showing it in the frame that
// also fixes it fails the first round, and the row must settle it like any other scope.
func TestVirtualRowLBRecoversFromLayoutErrorInPlace(t *testing.T) {
	for mode, verify := range r10Modes {
		t.Run(mode, func(t *testing.T) {
			hidden, bad := NewState(false), NewState(false)
			root := VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 60,
				BuildItem: func(*VirtualScrollContext, int) Element {
					return Func(func(cx *Cx) Element {
						return Div(Div(LayoutBuilder(func(*Cx, BoxConstraints) Element {
							return Func(func(cx *Cx) Element { return Div(r9Box("leaf", 30)).Style(r11GridStyle(bad.Get(cx))) })
						})).Style(r10BoxStyle(120, 60, hidden.Get(cx))))
					})
				},
			}).Style(NewStyle().Width(120).Height(60).Build())
			hc := newLBHeadless(t, root, 160, 80, verify)
			r10RequireSettled(t, hc, "mount")
			r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })
			r10RunSettled(t, hc, "turn invalid while hidden", func() { bad.Set(true) })
			hc.Run(func(any) { hidden.Set(false); bad.Set(false) })
			r10RequireSettled(t, hc, "show fixed content")
			if errs := hc.Errors(); len(errs) != 0 {
				t.Fatalf("errors = %v, want the row to settle in place", errs)
			}
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

// A row whose layout error persists leaves through the nearest boundary.
func TestVirtualRowLBLayoutErrorReachesBoundary(t *testing.T) {
	for mode, verify := range r10Modes {
		t.Run(mode, func(t *testing.T) {
			bad := NewState(false)
			root := VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 60,
				BuildItem: func(*VirtualScrollContext, int) Element {
					return ErrorBoundary(func(*Cx) Element {
						return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							return Div(r9Box("leaf", 30)).Style(r11GridStyle(bad.Get(cx)))
						})
					}, func(error, func()) Element { return Div(r9Box("fallback-leaf", 40)) })
				},
			}).Style(NewStyle().Width(120).Height(60).Build())
			hc := newLBHeadless(t, root, 160, 80, verify)
			r10RequireSettled(t, hc, "mount")
			hc.Run(func(any) { bad.Set(true) })
			r10RequireSettled(t, hc, "row layout error")
			if info, err := hc.Inspect("fallback-leaf"); err != nil || info.Bounds.Width != 40 {
				t.Fatalf("fallback leaf = %+v, err=%v, want width 40", info.Bounds, err)
			}
		})
	}
}

// r11PaintFails fails paint while on is set. A 0x0 boundary that fails paint keeps its
// fallback paused until layout gives the fallback an area.
func r11PaintFails(side float32, on bool) Element {
	return Div(Canvas(func(*Painter) {
		if on {
			panic("r11 paint")
		}
	}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build())).Style(r10BoxStyle(side, side, false))
}

// r11FailPaint fails paint and lets the following frame settle what paint left behind.
func r11FailPaint(t *testing.T, hc *headlessCore, fail *State[bool]) {
	t.Helper()
	hc.Run(func(any) { fail.Set(true) })
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("failing frame: oracle mismatch: %v", err)
	}
	hc.Frame()
	r10RequireSettled(t, hc, "frame after the failure")
}

func r11RequirePaused(t *testing.T, hc *headlessCore, label, boundaryID string, want bool) {
	t.Helper()
	boundary := findNodeByID(hc.win.pipeline.tree.rootNode(), boundaryID)
	if !isFailedErrorBoundary(boundary) {
		t.Fatalf("%s: boundary %q has not failed", label, boundaryID)
	}
	if got := isPausedFallbackBoundary(boundary); got != want {
		t.Fatalf("%s: boundary %q paused = %v, want %v", label, boundaryID, got, want)
	}
}

// A paused fallback resumes once it has an area, whether or not the tree holds a
// LayoutBuilder and whichever scope lays the fallback out.
func TestPausedFallbackResumesWithoutLayoutBuilder(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(content func() Element) Element{
		"main": func(content func() Element) Element { return Func(func(*Cx) Element { return content() }) },
		"overlay": func(content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return Div(content()).Style(r10BoxStyle(120, 100, false))
				}}),
			)
		},
		"virtual row": func(content func() Element) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 100,
				BuildItem: func(*VirtualScrollContext, int) Element { return Div(content()) },
			}).Style(r10BoxStyle(120, 100, false))
		},
	}
	for hostName, host := range hosts {
		for mode, verify := range r10Modes {
			t.Run(hostName+"/"+mode, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				root := host(func() Element {
					return Func(func(cx *Cx) Element {
						return Div(ErrorBoundary(func(cx *Cx) Element { return r11PaintFails(side.Get(cx), fail.Get(cx)) },
							func(error, func()) Element { return Div(r9Box("leaf", 20)) }).ID("boundary")).
							Style(r10BoxStyle(side.Get(cx), side.Get(cx), false))
					})
				})
				hc := newLBHeadless(t, Column(root).Style(r10BoxStyle(240, 200, false)), 240, 200, verify)
				r10RequireSettled(t, hc, "mount")
				r11FailPaint(t, hc, fail)
				r11RequirePaused(t, hc, "fail at 0x0", "boundary", true)
				r10RunSettled(t, hc, "enlarge", func() { side.Set(60) })
				r11RequirePaused(t, hc, "enlarge", "boundary", false)
				if got := hc.win.pipeline.tree.layoutBuilderCount; got != 0 {
					t.Fatalf("layoutBuilderCount = %d, want a tree without LayoutBuilder", got)
				}
			})
		}
	}
}

// A failed outer boundary whose fallback is laid out normally must not keep the
// boundary inside that fallback paused.
func TestPausedFallbackResumesInsideRunningFallback(t *testing.T) {
	for _, withBuilder := range []bool{true, false} {
		for mode, verify := range r10Modes {
			name := "plain/" + mode
			if withBuilder {
				name = "builder/" + mode
			}
			t.Run(name, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				content := func() Element {
					if withBuilder {
						return r10LB(func(*Cx) Element { return r9Box("leaf", 20) })
					}
					return r9Box("leaf", 20)
				}
				root := Column(ErrorBoundary(func(*Cx) Element { panic("r11 outer body") }, func(error, func()) Element {
					return Func(func(cx *Cx) Element {
						return Div(ErrorBoundary(func(cx *Cx) Element { return r11PaintFails(side.Get(cx), fail.Get(cx)) },
							func(error, func()) Element { return content() }).ID("inner")).
							Style(r10BoxStyle(side.Get(cx), side.Get(cx), false))
					})
				}).ID("outer")).Style(r10BoxStyle(240, 200, false))
				hc := newLBHeadless(t, root, 240, 200, verify)
				r10RequireSettled(t, hc, "mount")
				r11RequirePaused(t, hc, "mount", "outer", false)
				r11FailPaint(t, hc, fail)
				r11RequirePaused(t, hc, "fail at 0x0", "inner", true)
				r10RunSettled(t, hc, "enlarge", func() { side.Set(60) })
				r11RequirePaused(t, hc, "enlarge", "inner", false)
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 20 {
					t.Fatalf("leaf = %+v, err=%v, want width 20", info.Bounds, err)
				}
			})
		}
	}
}

// A paused boundary can itself be the visual root of its layer. Nothing above it then
// has a layout box of its own.
func TestPausedFallbackResumesAtLayerRoot(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(content Element) Element{
		"main": func(content Element) Element { return content },
		"overlay": func(content Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content }}),
			).Style(r10BoxStyle(240, 200, false))
		},
	}
	for hostName, host := range hosts {
		for mode, verify := range r10Modes {
			t.Run(hostName+"/"+mode, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				hc := newLBHeadless(t, host(ErrorBoundary(
					func(cx *Cx) Element { return r11PaintFails(side.Get(cx), fail.Get(cx)) },
					func(error, func()) Element { return r10LB(func(*Cx) Element { return r9Box("leaf", 20) }) },
				).ID("boundary")), 240, 200, verify)
				r10RequireSettled(t, hc, "mount")
				r11FailPaint(t, hc, fail)
				r11RequirePaused(t, hc, "settled fallback", "boundary", false)
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 20 {
					t.Fatalf("leaf = %+v, err=%v, want width 20", info.Bounds, err)
				}
			})
		}
	}
}

// r11Nest wraps inner in depth nested builders.
func r11Nest(depth int, inner func() Element) Element {
	if depth == 0 {
		return inner()
	}
	return r10LB(func(*Cx) Element { return r11Nest(depth-1, inner) })
}

// r11CycleRow lays out a builder that needs more rounds than it is allowed.
func r11CycleRow(frozen Element) Element {
	driver := LayoutBuilder(func(*Cx, BoxConstraints) Element {
		return LayoutBuilder(func(*Cx, BoxConstraints) Element { return r9Box("driver-leaf", 80) }).
			Style(NewStyle().MinWidth(30).Height(20).Build())
	}).Style(NewStyle().Shrink(0).Height(20).Build())
	return Row(driver, frozen).Style(NewStyle().Width(100).Height(20).Build())
}

// A frozen builder keeps the constraints that blocked it, so its row has no pending
// work and a clean VirtualScroll can still skip it.
func TestVirtualRowFrozenLBKeepsShortCircuit(t *testing.T) {
	cases := map[string]struct {
		code lbDiagKind
		row  func(frozen Element) Element
	}{
		"max depth": {lbDiagMaxDepth, func(frozen Element) Element {
			return r11Nest(maxLayoutBuilderNestingDepth, func() Element { return frozen })
		}},
		"cycle": {lbDiagCycle, r11CycleRow},
	}
	for name, tc := range cases {
		for mode, verify := range r10Modes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				trigger, other := NewState(0), NewState[float32](10)
				root := Column(
					r10VS(1, func(int) Element {
						return tc.row(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							trigger.Get(cx)
							return r9Box("frozen-leaf", 20)
						}).ID("frozen").Style(NewStyle().Flex1().Height(20).Build()))
					}),
					r9Func("other", func(cx *Cx) float32 { return other.Get(cx) }),
				).Style(r10BoxStyle(200, 100, false))
				hc := newLBHeadless(t, root, 200, 100, verify)
				tree := hc.win.pipeline.tree
				frozen := func() *RenderNode { return findNodeByID(tree.rootNode(), "frozen") }
				requireIdle := func(label string) {
					t.Helper()
					r10RequireSettled(t, hc, label)
					if got := frozen().layoutBuilderCold().lastFrameBlocked; got != tc.code {
						t.Fatalf("%s: lastFrameBlocked = %v, want %v", label, got, tc.code)
					}
					vc := findFirstKind(tree.rootNode(), kindVirtualScroll).virtualCold()
					if !hc.win.pipeline.allMountedRowsCleanForShortCircuit(vc, Point{}) {
						t.Fatalf("%s: the frozen builder keeps its row busy", label)
					}
				}
				requireIdle("mount")
				hc.Run(func(any) { other.Set(30) })
				requireIdle("unrelated change")

				lb := frozen().layoutBuilderCold()
				if got := layoutBuilderRowNodeHasWork(tree, frozen(), maxLayoutBuilderNestingDepth, true); got != (tc.code == lbDiagMaxDepth) {
					t.Fatalf("work at an allowed depth = %v", got)
				}
				blocked := lb.blockedConstraints
				lb.blockedConstraints.MaxWidth++
				if !layoutBuilderRowNodeHasWork(tree, frozen(), maxLayoutBuilderNestingDepth+1, true) {
					t.Fatal("changed constraints did not unfreeze the row")
				}
				lb.blockedConstraints = blocked
				if !lb.hasBuilt {
					lb.lastFrameBlocked = lbDiagNone // as when the blocking frame did not settle
					if !layoutBuilderRowNodeHasWork(tree, frozen(), maxLayoutBuilderNestingDepth+1, true) {
						t.Fatal("a builder without content or a recorded block has no work")
					}
					return // it has read no state yet
				}
				hc.app.Batch(func() { trigger.Set(1) })
				if !layoutBuilderRowNodeHasWork(tree, frozen(), maxLayoutBuilderNestingDepth+1, true) {
					t.Fatal("a state change did not unfreeze the row")
				}
				hc.Frame()
				r10RequireSettled(t, hc, "trigger")
			})
		}
	}
}

// Blocking a builder drops the animation its last build asked for, because the build
// that would end it can no longer run.
func TestBlockedLayoutBuilderStopsItsAnimation(t *testing.T) {
	movingBuilder := func() *LayoutBuilderElement {
		return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			cx.stillMoving()
			return r9Box("moving-leaf", 20)
		}).ID("moving").Style(NewStyle().Flex1().Height(20).Build())
	}
	for mode, verify := range r10Modes {
		t.Run("cycle/"+mode, func(t *testing.T) {
			key, blocked := NewGlobalKey(), NewState(false)
			root := Func(func(cx *Cx) Element {
				moving := Element(movingBuilder().GlobalKey(key))
				if blocked.Get(cx) {
					moving = r11CycleRow(moving)
				} else {
					moving = Column(moving)
				}
				return Column(moving).Style(r10BoxStyle(200, 100, false))
			})
			hc := newLBHeadless(t, root, 200, 100, verify)
			if !hc.Animating() {
				t.Fatal("the mounted builder does not animate")
			}
			hc.Run(func(any) { blocked.Set(true) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("blocking frame: oracle mismatch: %v", err)
			}
			if got := findNodeByID(hc.win.pipeline.tree.rootNode(), "moving").layoutBuilderCold().lastFrameBlocked; got != lbDiagCycle {
				t.Fatalf("lastFrameBlocked = %v, want cycle", got)
			}
			if hc.Animating() {
				t.Fatal("the blocked builder still drives frames")
			}
			hc.Frame()
			r10RequireSettled(t, hc, "idle")
		})
	}

	// A GlobalKey is scoped to the enclosing builder, so no move can push a builder that
	// has already run past the depth limit. Only a direct call reaches that case.
	t.Run("max depth", func(t *testing.T) {
		hc := newLBHeadless(t, Column(movingBuilder()).Style(r10BoxStyle(200, 100, false)), 200, 100, false)
		pipe := hc.win.pipeline
		moving := findNodeByID(pipe.tree.rootNode(), "moving")
		if !pipe.tree.anim.active {
			t.Fatal("the mounted builder does not animate")
		}
		lb := moving.layoutBuilderCold()
		tx := &presentRestartState{}
		if !pipe.blockLBPath1IfLimited(moving, lb, lb.lastConstraints, maxLayoutBuilderNestingDepth+1, lbScopeSpec{kind: lbScopeMain}, tx) {
			t.Fatal("the depth limit did not block the builder")
		}
		pipe.tree.reconcileAnimatingState(pipe.tree.rootNode())
		if pipe.tree.anim.active {
			t.Fatal("the blocked builder still drives frames")
		}
	})
}

// Hidden builders run Path 2 without dirtying layout. When the scope limit stops them,
// subDirtyPostLayout is the only thing that brings the next frame back to the rest.
func TestHiddenNestedLBPath2SurvivesScopeLimit(t *testing.T) {
	const levels = 3
	hidden, version := NewState(false), NewState(1)
	var seen [levels]int
	var level func(idx int) Element
	level = func(idx int) Element {
		return r10LB(func(*Cx) Element {
			return Func(func(cx *Cx) Element {
				seen[idx] = version.Get(cx)
				if idx+1 == levels {
					return r9Box("leaf", 20)
				}
				return level(idx + 1)
			})
		})
	}
	root := Func(func(cx *Cx) Element {
		return Column(Div(level(0)).Style(r10BoxStyle(120, 60, hidden.Get(cx)))).Style(r10BoxStyle(200, 100, false))
	})
	hc := newLBHeadless(t, root, 200, 100, false)
	r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })

	pipe := hc.win.pipeline
	hc.app.Batch(func() { version.Set(2) })
	tx := &presentRestartState{
		width: 200, height: 100, scale: 1,
		baseTheme:    pipe.tree.app.Theme(),
		baseDir:      pipe.tree.effectiveLayoutDir(),
		lbScopeIters: map[NodeID]uint8{0: maxLayoutBuilderScopeIters},
	}
	rootNode := pipe.tree.rootNode()
	pipe.runMainLayoutWithBuildersTx(rootNode, 200, 100, 1, tx)
	pipe.runLayerPhase(tx, 0, false)
	if seen != [levels]int{2, 1, 1} {
		t.Fatalf("versions seen in the limited frame = %v, want only the outer level updated", seen)
	}
	if rootNode.dirty&(dirtyLayout|subDirtyLayout) != 0 {
		t.Fatalf("hidden Path 2 dirtied layout: %#x", rootNode.dirty)
	}
	hc.Frame()
	if seen != [levels]int{2, 2, 2} {
		t.Fatalf("versions seen in the next frame = %v, want every level updated", seen)
	}
	r10RunSettled(t, hc, "settle", func() {})
}

// r11Shield is a component that only its own reads can re-run, so content it returns is
// not reconciled when something above it rebuilds.
type r11Shield struct{ content Element }

func (c *r11Shield) Build(*Cx) Element { return c.content }

func r11Shielded(content Element) Element {
	return Mount(func(*InitContext) *r11Shield { return &r11Shield{content} })
}

// r11DeferringRow keeps a builder that encloses deep queued for 17 waves, so the scope
// limit stops the frame before it reaches deep. Seven enclosing builders run Path 1, most
// of them twice. Some grow late: their second Path 1 then changes the provider above an
// inner builder that may not run Path 1 again, which costs that builder a Path 2. The
// 17th wave is such a Path 2, because the limit refuses Path 1 by then.
func r11DeferringRow(epoch *State[int], wrapTop func(top Element) Element, deep Element) Element {
	room := NewEnvironmentKey[float32](0)
	var nest func(waves int, width float32) Element
	nest = func(waves int, width float32) Element {
		if waves == 0 {
			return r9Box("", width)
		}
		return LayoutBuilder(func(*Cx, BoxConstraints) Element { return nest(waves-1, width) }).
			Style(NewStyle().Height(20).Build())
	}
	growerDelays := [...]int{2, 0, 2, 0, 3, 2, 0}
	growingRow := func(level int, rest Element) Element {
		grower := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			return nest(growerDelays[level], float32(20*epoch.Get(cx)))
		}).Style(NewStyle().Shrink(0).Height(20).Build())
		return Row(grower, rest).Style(NewStyle().Width(200).Height(20).Build())
	}
	content := r11Shielded(deep)
	for level := len(growerDelays) - 1; level >= 0; level-- {
		inner := content
		if level+1 < len(growerDelays) {
			inner = growingRow(level+1, content)
		}
		content = LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			return Func(func(cx *Cx) Element {
				epoch.Get(cx)
				ReadEnvironment(cx, room)
				return WithEnvironment(room, constraints.MaxWidth, inner)
			})
		}).Style(NewStyle().Flex1().Height(20).Build())
	}
	return growingRow(0, wrapTop(content))
}

// A frame that stops at the scope limit leaves deep builders waiting. The reference
// tree must derive the same waiting work from providers outside any LayoutBuilder.
func TestOracleDeferredLBFollowsProvidersOutsideBuilders(t *testing.T) {
	same := func(_ bool, el Element) Element { return el }
	bodies := map[string]func(read func(cx *Cx) float32) Element{
		"descendant reads": func(read func(cx *Cx) float32) Element {
			leaf := r9Func("leaf", read)
			return LayoutBuilder(func(*Cx, BoxConstraints) Element { return leaf })
		},
		"builder reads": func(read func(cx *Cx) float32) Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return r9Box("leaf", read(cx)) })
		},
	}
	for _, tc := range r10ProviderCases() {
		for bodyName, body := range bodies {
			for _, onBuilder := range []bool{false, true} {
				if onBuilder && tc.name == "env shadowed" {
					continue // wraps the builder in a Div, which hides the growing sibling
				}
				outer, top, place := tc.wrap, same, "ancestor provides"
				if onBuilder {
					outer, top, place = same, tc.wrap, "top builder provides"
				}
				t.Run(tc.name+"/"+bodyName+"/"+place, func(t *testing.T) {
					epoch := NewState(0)
					deep := body(tc.read).(*LayoutBuilderElement).ID("deep").Style(NewStyle().Width(80).Height(20).Build())
					switched := func(wrap func(on bool, el Element) Element, el Element) Element {
						return Func(func(cx *Cx) Element { return wrap(epoch.Get(cx) > 0, el) })
					}
					root := switched(outer, r11DeferringRow(epoch, func(el Element) Element { return switched(top, el) }, deep))
					r11RunDeferred(t, root, epoch, func() {}, tc.want)
				})
			}
		}
	}
}

// r11RunDeferred changes epoch twice, so "deep" waits through two limited frames, and
// then lets it catch up.
func r11RunDeferred(t *testing.T, root Element, epoch *State[int], change func(), want float32) {
	t.Helper()
	hc := newLBHeadless(t, root, 240, 40, true)
	r10RequireSettled(t, hc, "mount")
	before, err := hc.Inspect("leaf")
	if err != nil || before.Bounds.Width == want {
		t.Fatalf("mounted leaf = %+v, err=%v", before.Bounds, err)
	}
	for frame := 1; frame <= 2; frame++ {
		hc.Run(func(any) {
			epoch.Set(frame)
			if frame == 1 {
				change()
			}
		})
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("limited frame %d: oracle mismatch: %v", frame, err)
		}
		if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
			t.Fatalf("limited frame %d: iteration-limit errors = %d, want 1 (errs=%v)", frame, got, hc.Errors())
		}
		if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != before.Bounds.Width {
			t.Fatalf("limited frame %d: leaf = %+v, err=%v, want it untouched", frame, info.Bounds, err)
		}
	}
	hc.Frame()
	r10RequireSettled(t, hc, "frame after the limit")
	if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
		t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
	}
}

// A builder's own State or Computed changes before the frame, so the waiting trigger
// reaches the reference tree only through the clone.
func TestOracleDeferredLBKeepsItsOwnStateTrigger(t *testing.T) {
	for _, name := range []string{"state", "computed"} {
		t.Run(name, func(t *testing.T) {
			epoch, width := NewState(0), NewState[float32](20)
			read := width.Get
			if name == "computed" {
				read = NewComputed(func(rc ReadContext) float32 { return width.Get(rc) }).Get
			}
			deep := LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return r9Box("leaf", read(cx)) }).
				ID("deep").Style(NewStyle().Width(80).Height(20).Build())
			root := r11DeferringRow(epoch, func(top Element) Element { return top }, deep)
			r11RunDeferred(t, root, epoch, func() { width.Set(30) }, 30)
		})
	}
}

// Content that re-runs inside a frame subscribes to what it read last. A provider that
// changes later in that frame must reach the same readers in both trees.
func TestOracleRetainedLBResubscribesWithinFrame(t *testing.T) {
	for _, tc := range r10ProviderCases() {
		for name, readsAt := range map[string]int{"stops reading": 0, "starts reading": 1} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				step := NewState(0)
				reader := r9Func("leaf", func(cx *Cx) float32 {
					if step.Get(cx) == readsAt {
						return tc.read(cx)
					}
					return 50
				})
				deep := r11Shielded(LayoutBuilder(func(*Cx, BoxConstraints) Element { return reader }).
					Style(NewStyle().Width(80).Height(20).Build()))
				root := Row(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return r9Box("", float32(20+60*step.Get(cx))) }).
						Style(NewStyle().Shrink(0).Height(20).Build()),
					LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
						return tc.wrap(constraints.MaxWidth < 150, deep)
					}).Style(NewStyle().Flex1().Height(20).Build()),
				).Style(NewStyle().Width(200).Height(20).Build())
				hc := newLBHeadless(t, root, 200, 20, true)
				r10RequireSettled(t, hc, "mount")
				r10RunSettled(t, hc, "step", func() { step.Set(1) })
				want := float32(50)
				if readsAt == 1 {
					want = tc.want
				}
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
					t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
				}
			})
		}
	}
}

// A frame that mounts the first builder clones no provider stand-ins. The reference tree
// must still track what the builder reads, on a source of its own.
func TestOracleTracksAppProviderReadsOnFirstLBMount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		keyID  uint32
		read   func(cx *Cx)
		shared func(app *App) *sourceCore
	}{
		{"control size", controlSizeEnvKey.id, func(cx *Cx) { cx.ControlSize() }, (*App).ensureControlSizeDep},
		{"component styles", componentStylesEnvKey.id, func(cx *Cx) { cx.ComponentStyles() }, (*App).ensureComponentStylesDep},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracks := func(cx *Cx, dep *sourceCore) bool {
				return slices.ContainsFunc(cx.readTarget.reads, func(rec depRecord) bool { return rec.dep == depNode(dep) })
			}
			mounted := NewState(false)
			var refCx *Cx
			hc := newLBHeadless(t, Func(func(cx *Cx) Element {
				if !mounted.Get(cx) {
					return r9Box("before", 10)
				}
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					tc.read(cx)
					shared := tc.shared(cx.app)
					if !cx.inReferenceTree() {
						if !tracks(cx, shared) {
							t.Error("the main tree does not track the App source")
						}
						return r9Box("leaf", 20)
					}
					refCx = cx
					standIn := cx.defaultEnvDeps[tc.keyID]
					if standIn == nil || standIn == shared || !tracks(cx, standIn) {
						t.Errorf("the reference tree does not track its stand-in %p", standIn)
					}
					if tracks(cx, shared) {
						t.Error("the reference tree subscribed to the App source")
					}
					return r9Box("leaf", 20)
				}).Style(NewStyle().Width(80).Height(20).Build())
			}), 200, 20, true)
			r10RunSettled(t, hc, "first builder mount", func() { mounted.Set(true) })
			if refCx == nil {
				t.Fatal("the reference tree did not run the builder")
			}
			// Only virtual rows give a Cx an expiry.
			delete(refCx.defaultEnvDeps, tc.keyID)
			refCx.liveness = &ctxLiveness{}
			tc.read(refCx)
			if refCx.defaultEnvDeps[tc.keyID] != nil {
				t.Fatal("an expired Cx created a stand-in")
			}
		})
	}
}

// A reader re-runs early in the frame, then the scope limit stops the frame right after
// a provider above it changed. Whether it waits must depend on its latest reads alone.
func TestOracleDeferredLBFollowsReadsMadeWithinFrame(t *testing.T) {
	cases := append(r10ProviderCases(), r10ProviderCase{"safe area added", func(on bool, el Element) Element {
		if on {
			return WithSafeAreaInsets(EdgeInsets{Left: 40}, el)
		}
		return el
	}, func(cx *Cx) float32 { return max(cx.SafeAreaInsets().Left, 20) }, 40})
	for _, tc := range cases {
		for name, readsAt := range map[string][2]bool{"keeps reading": {true, true}, "starts reading": {false, true}, "stops reading": {true, false}} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				epoch := NewState(0)
				hc := newLBHeadless(t, r10ScopeLimitRoot(epoch, tc.wrap, func() Element {
					return r9Func("leaf", func(cx *Cx) float32 {
						if readsAt[epoch.Get(cx)] {
							return tc.read(cx)
						}
						return 50
					})
				}), 400, 40, true)
				r10RequireSettled(t, hc, "mount")
				hc.Run(func(any) { epoch.Set(1) })
				if err := hc.win.pipeline.lastVerifyErr; err != nil {
					t.Fatalf("scope-limit frame: oracle mismatch: %v", err)
				}
				if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
					t.Fatalf("iteration-limit errors = %d, want 1 (errs=%v)", got, hc.Errors())
				}
				waits := findNodeByID(hc.win.pipeline.tree.rootNode(), "leaf").parentPtr.dirty&dirtyReconcile != 0
				if waits != readsAt[1] {
					t.Fatalf("reader waits = %v, want %v", waits, readsAt[1])
				}
				hc.Frame()
				r10RequireSettled(t, hc, "frame after the limit")
				want := float32(50)
				if readsAt[1] {
					want = tc.want
				}
				if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
					t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, want)
				}
			})
		}
	}
}

// A diagnostic code left over from an earlier block would silence the next report, so
// both trees have to agree on it.
func TestOracleCatchesStaleLayoutBuilderDiagnosticCode(t *testing.T) {
	width := NewState[float32](20)
	hc := newLBHeadless(t, r10LB(func(cx *Cx) Element { return r9Box("leaf", width.Get(cx)) }), 100, 40, true)
	r10RequireSettled(t, hc, "mount")
	pipe := hc.win.pipeline
	pipe.beforePublishStepHook = func(step int) {
		if step == 4 {
			findFirstKind(pipe.tree.rootNode(), kindLayoutBuilder).layoutBuilderCold().lastDiagCode = lbDiagCycle
		}
	}
	hc.Run(func(any) { width.Set(30) })
	pipe.beforePublishStepHook = nil
	mustOracleMismatch(t, "stale diagnostic code", pipe.lastVerifyErr, "layoutBuilderCold mismatch")
}

// A fallback laid out during paint has one round left when its builders reach the scope
// limit. Its caller must learn that the layout it got is already out of date.
func TestFallbackLayoutReportsUnsettledBuilders(t *testing.T) {
	width := NewState[float32](20)
	hc := newLBHeadless(t, ErrorBoundary(func(*Cx) Element { panic("r11 body") }, func(error, func()) Element {
		return r10LB(func(*Cx) Element { return r9Func("leaf", func(cx *Cx) float32 { return width.Get(cx) }) })
	}), 100, 40, false)
	pipe := hc.win.pipeline
	boundary := findFirstKind(pipe.tree.rootNode(), kindErrorBoundary)
	layoutAgain := func(rounds uint8) bool {
		t.Helper()
		tx := &presentRestartState{
			width: 100, height: 40, scale: 1,
			baseTheme:    pipe.tree.app.Theme(),
			baseDir:      pipe.tree.effectiveLayoutDir(),
			lbScopeIters: map[NodeID]uint8{boundary.id: rounds},
		}
		fallbackID, needsRestart, err := pipe.computeFallbackLayoutWithBuilders(boundary, Rect{Width: 100, Height: 40}, 1, tx)
		if err != nil || fallbackID == invalidLayoutID {
			t.Fatalf("fallback layout = %v, err=%v", fallbackID, err)
		}
		return needsRestart
	}
	hc.app.Batch(func() { width.Set(30) })
	if layoutAgain(0) {
		t.Fatal("a settled fallback asked for another layout")
	}
	hc.app.Batch(func() { width.Set(40) })
	if !layoutAgain(maxLayoutBuilderScopeIters) {
		t.Fatal("a fallback stopped at the scope limit reported a finished layout")
	}
}

// A provider key without a source has nothing to subscribe to in either tree.
func TestRetainedLBClonerSkipsMissingProviderSource(t *testing.T) {
	app := NewApp()
	t.Cleanup(app.closeApp)
	refTree := newTreeStore(app)
	cloner := newRetainedLBCloner(newTreeStore(app), refTree)
	const keyID = 1 << 30
	cloner.cloneDefaultDep(keyID, nil)
	if _, cloned := refTree.defaultEnvDeps[keyID]; cloned || cloner.deps[nil] != nil {
		t.Fatalf("missing source was cloned: env=%v dep=%v", cloned, cloner.deps[nil])
	}
}
