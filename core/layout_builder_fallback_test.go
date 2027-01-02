package core

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

// fallbackTestBody fails paint while on is set. A boundary that fails at 0x0 mounts its
// fallback without laying it out; the next frame does that.
func fallbackTestBody(side float32, on bool) Element {
	return Div(Canvas(func(*Painter) {
		if on {
			panic("body paint")
		}
	}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build())).Style(fixedBoxStyle(side, side, false))
}

// failPaintAndSettle fails paint and lets the following frame settle what paint left behind.
func failPaintAndSettle(t *testing.T, hc *headlessCore, fail *State[bool]) {
	t.Helper()
	hc.Run(func(any) { fail.Set(true) })
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("failing frame: oracle mismatch: %v", err)
	}
	hc.Frame()
	requireSettled(t, hc, "frame after the failure")
}

func requireFailedBoundary(t *testing.T, hc *headlessCore, label, boundaryID string) {
	t.Helper()
	boundary := findNodeByID(hc.win.pipeline.tree.rootNode(), boundaryID)
	if !isFailedErrorBoundary(boundary) {
		t.Fatalf("%s: boundary %q has not failed", label, boundaryID)
	}
}

func requireFallbackLeaf(t *testing.T, hc *headlessCore, label string) {
	t.Helper()
	if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 20 {
		t.Fatalf("%s: leaf = %+v, err=%v, want width 20", label, info.Bounds, err)
	}
}

// A fallback mounted at 0x0 is laid out once it has an area, whichever scope lays it
// out. The tree holds no LayoutBuilder.
func TestFallbackMountedAtZeroSizeIsLaidOutAfterEnlarging(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(content func() Element) Element{
		"main": func(content func() Element) Element { return Func(func(*Cx) Element { return content() }) },
		"overlay": func(content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return Div(content()).Style(fixedBoxStyle(120, 100, false))
				}}),
			)
		},
		"virtual row": func(content func() Element) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 100,
				BuildItem: func(*VirtualScrollContext, int) Element { return Div(content()) },
			}).Style(fixedBoxStyle(120, 100, false))
		},
	}
	for hostName, host := range hosts {
		for mode, verify := range verifyModes {
			t.Run(hostName+"/"+mode, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				root := host(func() Element {
					return Func(func(cx *Cx) Element {
						return Div(ErrorBoundary(func(cx *Cx) Element { return fallbackTestBody(side.Get(cx), fail.Get(cx)) },
							func(error, func()) Element { return Div(lbTestBox("leaf", 20)) }).ID("boundary")).
							Style(fixedBoxStyle(side.Get(cx), side.Get(cx), false))
					})
				})
				hc := newLBHeadless(t, Column(root).Style(fixedBoxStyle(240, 200, false)), 240, 200, verify)
				requireSettled(t, hc, "mount")
				failPaintAndSettle(t, hc, fail)
				requireFailedBoundary(t, hc, "fail at 0x0", "boundary")
				runSettled(t, hc, "enlarge", func() { side.Set(60) })
				requireFallbackLeaf(t, hc, "enlarge")
				if got := hc.win.pipeline.tree.layoutBuilderCount; got != 0 {
					t.Fatalf("layoutBuilderCount = %d, want a tree without LayoutBuilder", got)
				}
			})
		}
	}
}

// The same holds for a boundary inside the fallback of another failed boundary.
func TestFallbackInsideFallbackIsLaidOutAfterEnlarging(t *testing.T) {
	for _, withBuilder := range []bool{true, false} {
		for mode, verify := range verifyModes {
			name := "plain/" + mode
			if withBuilder {
				name = "builder/" + mode
			}
			t.Run(name, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				content := func() Element {
					if withBuilder {
						return plainLB(func(*Cx) Element { return lbTestBox("leaf", 20) })
					}
					return lbTestBox("leaf", 20)
				}
				root := Column(ErrorBoundary(func(*Cx) Element { panic("outer body") }, func(error, func()) Element {
					return Func(func(cx *Cx) Element {
						return Div(ErrorBoundary(func(cx *Cx) Element { return fallbackTestBody(side.Get(cx), fail.Get(cx)) },
							func(error, func()) Element { return content() }).ID("inner")).
							Style(fixedBoxStyle(side.Get(cx), side.Get(cx), false))
					})
				}).ID("outer")).Style(fixedBoxStyle(240, 200, false))
				hc := newLBHeadless(t, root, 240, 200, verify)
				requireSettled(t, hc, "mount")
				requireFailedBoundary(t, hc, "mount", "outer")
				failPaintAndSettle(t, hc, fail)
				requireFailedBoundary(t, hc, "fail at 0x0", "inner")
				runSettled(t, hc, "enlarge", func() { side.Set(60) })
				requireFallbackLeaf(t, hc, "enlarge")
			})
		}
	}
}

// A failed boundary can itself be the visual root of its layer. Nothing above it then
// has a layout box of its own.
func TestFallbackAtLayerRootIsLaidOut(t *testing.T) {
	anchorRef := NewRef()
	hosts := map[string]func(content Element) Element{
		"main": func(content Element) Element { return content },
		"overlay": func(content Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content }}),
			).Style(fixedBoxStyle(240, 200, false))
		},
	}
	for hostName, host := range hosts {
		for mode, verify := range verifyModes {
			t.Run(hostName+"/"+mode, func(t *testing.T) {
				side, fail := NewState[float32](0), NewState(false)
				hc := newLBHeadless(t, host(ErrorBoundary(
					func(cx *Cx) Element { return fallbackTestBody(side.Get(cx), fail.Get(cx)) },
					func(error, func()) Element { return plainLB(func(*Cx) Element { return lbTestBox("leaf", 20) }) },
				).ID("boundary")), 240, 200, verify)
				requireSettled(t, hc, "mount")
				failPaintAndSettle(t, hc, fail)
				requireFailedBoundary(t, hc, "settled fallback", "boundary")
				requireFallbackLeaf(t, hc, "settled fallback")
			})
		}
	}
}

// A LayoutBuilder inside a failed fallback gets the constraints, size and number of
// builds it would get as regular content, including while its box has no area.
func TestLayoutBuilderInFallbackMatchesRegularContent(t *testing.T) {
	pick := func(small bool, a, b float32) float32 {
		if small {
			return a
		}
		return b
	}
	boxes := map[string]func(small bool, content Element) Element{
		"zero size": func(small bool, content Element) Element {
			return Div(content).Style(NewStyle().Width(pick(small, 0, 60)).Height(pick(small, 0, 60)).Build())
		},
		"zero width with min width": func(small bool, content Element) Element {
			return Div(content).Style(NewStyle().Width(pick(small, 0, 150)).MinWidth(100).Height(40).Build())
		},
		"zero width with padding": func(small bool, content Element) Element {
			return Div(content).Style(NewStyle().Width(pick(small, 0, 60)).Padding(10).Height(40).Build())
		},
		"zero basis": func(small bool, content Element) Element {
			return Row(Div(content).Style(NewStyle().Basis(pick(small, 0, 100)).Height(40).Build()))
		},
		"grow to zero basis": func(small bool, content Element) Element {
			style := NewStyle().Flex1().Height(40).Build()
			if small {
				style = NewStyle().Basis(0).Height(40).Build()
			}
			return Row(Div(content).Style(style)).Style(NewStyle().Width(120).Build())
		},
		"zero width ancestor": func(small bool, content Element) Element {
			return Row(Row(Div(content).Style(NewStyle().Flex1().Build())).Style(NewStyle().Flex1().Height(40).Build())).
				Style(NewStyle().Width(pick(small, 0, 100)).Build())
		},
		"auto height": func(small bool, content Element) Element {
			return Column(content).Style(NewStyle().Width(pick(small, 100, 200)).Build())
		},
	}
	type outcome struct {
		constraints BoxConstraints
		builds      int
		lb, leaf    corebridge.Rect
	}
	run := func(t *testing.T, box func(bool, Element) Element, inFallback, verify bool) []outcome {
		t.Helper()
		var last BoxConstraints
		builds := 0
		small, fail := NewState(true), NewState(false)
		lb := func() Element {
			return LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					last = c
					builds++
				}
				return lbTestBox("leaf", 20)
			}).ID("lb")
		}
		hc := newLBHeadless(t, Func(func(cx *Cx) Element {
			content := lb()
			if inFallback {
				content = ErrorBoundary(func(cx *Cx) Element { return fallbackTestBody(0, fail.Get(cx)) },
					func(error, func()) Element { return lb() }).ID("boundary")
			}
			return Column(box(small.Get(cx), content)).Style(fixedBoxStyle(240, 200, false))
		}), 240, 200, verify)
		requireSettled(t, hc, "mount")
		if inFallback {
			failPaintAndSettle(t, hc, fail)
			requireFailedBoundary(t, hc, "fail", "boundary")
		}
		var got []outcome
		observe := func() {
			t.Helper()
			lbInfo, lbErr := hc.Inspect("lb")
			leafInfo, leafErr := hc.Inspect("leaf")
			if lbErr != nil || leafErr != nil {
				t.Fatalf("step %d: lb err=%v, leaf err=%v", len(got), lbErr, leafErr)
			}
			got = append(got, outcome{last, builds, lbInfo.Bounds, leafInfo.Bounds})
			builds = 0
		}
		observe()
		for _, next := range []bool{false, true, false} {
			runSettled(t, hc, "resize", func() { small.Set(next) })
			observe()
		}
		return got
	}
	for name, box := range boxes {
		for mode, verify := range verifyModes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				want := run(t, box, false, verify)
				got := run(t, box, true, verify)
				if !slices.Equal(got, want) {
					t.Fatalf("in fallback = %+v\nas content  = %+v", got, want)
				}
				if want[0].constraints == want[1].constraints {
					t.Fatalf("resizing did not change the constraints %+v", want[0].constraints)
				}
			})
		}
	}
}
