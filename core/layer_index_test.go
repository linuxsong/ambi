package core

import (
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

const (
	layerInMain = iota
	layerInOverlay
)

func layerDomainName(domain int) string {
	if domain == layerInOverlay {
		return "overlay"
	}
	return "main"
}

func wrapLayerDomain(domain int, content func(*Cx) Element) Element {
	if domain == layerInOverlay {
		return Overlay(OverlaySpec{Position: &Point{}, Content: content})
	}
	return Func(content)
}

func newLayerCore(t *testing.T, root Element) *headlessCore {
	t.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                240,
		Height:               240,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	return hc
}

func layerVS(n int, h float32, ctrl *ScrollController, build func(*VirtualScrollContext, int) Element) *VirtualScrollElement {
	return VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  n,
		ItemExtent: 20,
		Controller: ctrl,
		BuildItem:  build,
	}).Style(vsBoxStyle(80, h))
}

func layerPlainVS(prefix string) *VirtualScrollElement {
	return layerVS(2, 40, nil, func(_ *VirtualScrollContext, idx int) Element {
		return Div().ID(prefix + "-" + strconv.Itoa(idx))
	})
}

func layerPanicBuildEB(trip *State[bool], id string, fallback func() Element) *ErrorBoundaryElement {
	return ErrorBoundary(
		func(cx *Cx) Element {
			if trip.Get(cx) {
				panic(id + "-build-boom")
			}
			return Div().ID(id + "-ok").Style(vsBoxStyle(60, 10))
		},
		func(error, func()) Element { return fallback() },
	)
}

func layerPanicStyleEB(trip *State[bool], id string, fallback func() Element) *ErrorBoundaryElement {
	return ErrorBoundary(
		func(cx *Cx) Element {
			el := Div().ID(id + "-ok").Style(vsBoxStyle(60, 10))
			if trip.Get(cx) {
				el = el.Paint(PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic(id + "-style-boom") }})
			}
			return el
		},
		func(error, func()) Element { return fallback() },
	)
}

func layerGuard(id string, child Element) Element {
	return ErrorBoundary(
		func(*Cx) Element { return child },
		func(error, func()) Element { return Div().ID(id).Style(vsBoxStyle(60, 10)) },
	)
}

func assertLayerFrameOK(t *testing.T, hc *headlessCore, label string) {
	t.Helper()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("%s: VerifyIncremental failed: %v", label, err)
	}
	assertLiveTreeSingleParent(t, hc.liveTree(), label)
}

func assertLiveTreeSingleParent(t *testing.T, tree *treeStore, label string) {
	t.Helper()
	seen := make(map[NodeID]struct{})
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil {
			return
		}
		if n.flags&flagDead != 0 {
			t.Fatalf("%s: dead node %d still linked", label, n.id)
		}
		if _, dup := seen[n.id]; dup {
			t.Fatalf("%s: node %d linked from two parents", label, n.id)
		}
		seen[n.id] = struct{}{}
		for _, ch := range n.children {
			if ch != nil && ch.parentPtr != n {
				t.Fatalf("%s: child %d parentPtr does not match its physical parent %d", label, ch.id, n.id)
			}
			walk(ch)
		}
	}
	walk(tree.rootNode())
}

func assertLayerMounted(t *testing.T, hc *headlessCore, label, id string, want bool) {
	t.Helper()
	_, err := hc.Inspect(id)
	if got := err == nil; got != want {
		t.Fatalf("%s: mounted(%q) = %v, want %v", label, id, got, want)
	}
}

func mustLayerNode(t *testing.T, hc *headlessCore, id string) *RenderNode {
	t.Helper()
	nid, err := hc.liveTree().lookupByID(id)
	if err != nil {
		t.Fatalf("lookup %q: %v", id, err)
	}
	return hc.liveTree().arena.resolve(nid)
}

type layerHandleCase struct {
	name string
	mk   func() func(id string) Element
}

func layerHandleCases() []layerHandleCase {
	return []layerHandleCase{
		{name: "GlobalKey", mk: func() func(string) Element {
			gk := NewGlobalKey()
			return func(id string) Element { return Div().GlobalKey(gk).ID(id).Style(vsBoxStyle(60, 10)) }
		}},
		{name: "Ref", mk: func() func(string) Element {
			ref := NewRef()
			return func(id string) Element { return Div().Ref(ref).ID(id).Style(vsBoxStyle(60, 10)) }
		}},
		{name: "OverflowState", mk: func() func(string) Element {
			state := NewOverflowState()
			return func(id string) Element {
				return OverflowRow(OverflowRowSpec{
					State: state,
					Items: []OverflowItemSpec{{Child: Div().Style(vsBoxStyle(20, 16))}},
				}).ID(id)
			}
		}},
		{name: "TextFieldState", mk: func() func(string) Element {
			state := NewTextFieldState("x")
			return func(id string) Element {
				return EditableText(EditableTextSpec{State: state}).ID(id).Style(vsBoxStyle(60, 18))
			}
		}},
		{name: "ScrollController", mk: func() func(string) Element {
			ctrl := NewScrollController()
			return func(id string) Element {
				return ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical, Controller: ctrl, Child: Div().Style(vsBoxStyle(40, 60)),
				}).ID(id).Style(vsBoxStyle(60, 20))
			}
		}},
	}
}

// TestLayerIndexDoubleFailedBoundaries covers phenomenon A: two boundaries of
// one layer fail in either temporal order, and both fallbacks declare the same
// handle. The document-earlier boundary must win and no live node may be stolen.
func TestLayerIndexDoubleFailedBoundaries(t *testing.T) {
	const (
		vsNone = iota
		vsMainOnly
		vsSameLayer
	)
	for _, handle := range layerHandleCases() {
		for _, domain := range []int{layerInMain, layerInOverlay} {
			for _, firstFailsFirst := range []bool{true, false} {
				for vsPlace, vsName := range []string{"noVS", "vsMainOnly", "vsSameLayer"} {
					name := handle.name + "/" + layerDomainName(domain) + "/earlierFirst=" + strconv.FormatBool(firstFailsFirst) + "/" + vsName
					t.Run(name, func(t *testing.T) {
						mk := handle.mk()
						trip := NewState(false)
						build1, build2 := layerPanicBuildEB, layerPanicStyleEB
						if !firstFailsFirst {
							build1, build2 = layerPanicStyleEB, layerPanicBuildEB
						}
						layer := wrapLayerDomain(domain, func(*Cx) Element {
							kids := []Element{
								layerGuard("a-outer1", build1(trip, "a-eb1", func() Element { return mk("a-fb1") })),
								layerGuard("a-outer2", build2(trip, "a-eb2", func() Element { return mk("a-fb2") })),
							}
							if vsPlace == vsSameLayer {
								kids = append(kids, layerPlainVS("a-vs"))
							}
							return Column(kids...)
						})
						root := []Element{layer}
						if vsPlace == vsMainOnly {
							root = append(root, layerPlainVS("a-main-vs"))
						}
						hc := newLayerCore(t, Column(root...))
						hc.Run(func(any) { trip.Set(true) })
						hc.Settle()
						assertLayerFrameOK(t, hc, name)
						assertLayerMounted(t, hc, name, "a-fb1", true)
						assertLayerMounted(t, hc, name, "a-fb2", false)
						assertLayerMounted(t, hc, name, "a-outer2", true)
					})
				}
			}
		}
	}
}

// TestLayerIndexSameVirtualScrollRowGlobalKey covers gaps 1 and 2: a Step 2
// in-row fallback claims a sibling row's GlobalKey with the same or a different
// node kind. The earlier row keeps its node in this frame and in the next one.
func TestLayerIndexSameVirtualScrollRowGlobalKey(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		for _, sameKind := range []bool{true, false} {
			name := layerDomainName(domain) + "/sameKind=" + strconv.FormatBool(sameKind)
			t.Run(name, func(t *testing.T) {
				gk := NewGlobalKey()
				trip := NewState(false)
				tick := NewState(0)
				hc := newLayerCore(t, wrapLayerDomain(domain, func(*Cx) Element {
					return layerVS(2, 40, nil, func(vc *VirtualScrollContext, idx int) Element {
						if idx == 0 {
							return Div(Text(strconv.Itoa(tick.Get(vc)))).GlobalKey(gk).ID("g-row0")
						}
						return layerGuard("g-outer", layerPanicStyleEB(trip, "g-eb", func() Element {
							if sameKind {
								return Div().GlobalKey(gk).ID("g-fb")
							}
							return ScrollView(ScrollViewSpec{Child: Div()}).GlobalKey(gk).ID("g-fb")
						}))
					})
				}))
				before := mustLayerNode(t, hc, "g-row0").id
				hc.Run(func(any) { trip.Set(true) })
				hc.Settle()
				assertLayerFrameOK(t, hc, name+" conflict frame")
				assertLayerMounted(t, hc, name, "g-fb", false)
				assertLayerMounted(t, hc, name, "g-outer", true)
				if got := mustLayerNode(t, hc, "g-row0").id; got != before {
					t.Fatalf("%s: winner row remounted in the conflict frame: %d -> %d", name, before, got)
				}
				hc.Run(func(any) { tick.Set(1) })
				assertLayerFrameOK(t, hc, name+" next frame")
				if got := mustLayerNode(t, hc, "g-row0").id; got != before {
					t.Fatalf("%s: winner row lost its GlobalKey reuse entry: %d -> %d", name, before, got)
				}
			})
		}
	}
}

// TestLayerIndexPinnedRowInsideFallback covers phenomenon B: a PinnedRow and its
// scroll source both live inside a freshly failed boundary's fallback.
func TestLayerIndexPinnedRowInsideFallback(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		for _, vsInMain := range []bool{false, true} {
			name := layerDomainName(domain) + "/vsInMain=" + strconv.FormatBool(vsInMain)
			t.Run(name, func(t *testing.T) {
				src := NewRef()
				trip := NewState(false)
				tick := NewState(0)
				layer := wrapLayerDomain(domain, func(*Cx) Element {
					kids := []Element{layerPanicBuildEB(trip, "b-eb", func() Element {
						return ScrollView(ScrollViewSpec{
							Axis: ScrollAxisHorizontal,
							Child: PinnedRow(
								PinnedRowSpec{ScrollSource: src, StartCount: 1},
								Div().ID("b-pin").Style(vsBoxStyle(20, 20)),
								Div().Style(vsBoxStyle(200, 20)),
							).ID("b-pinned").Style(vsBoxStyle(220, 20)),
						}).Ref(src).ID("b-sv").Style(vsBoxStyle(80, 20))
					})}
					if !vsInMain {
						kids = append(kids, layerPlainVS("b-vs"))
					}
					return Column(kids...)
				})
				root := []Element{layer, Func(func(cx *Cx) Element { return Text(strconv.Itoa(tick.Get(cx))) })}
				if vsInMain {
					root = append(root, layerPlainVS("b-main-vs"))
				}
				hc := newLayerCore(t, Column(root...))
				assertBound := func(label string) {
					t.Helper()
					assertLayerFrameOK(t, hc, label)
					row := mustLayerNode(t, hc, "b-pinned")
					want := mustLayerNode(t, hc, "b-sv").id
					if got := row.pinnedRowCold().sourceID; got != want {
						t.Fatalf("%s: PinnedRow sourceID = %d, want %d", label, got, want)
					}
				}
				hc.Run(func(any) { trip.Set(true) })
				assertBound(name + " failing frame")
				hc.Run(func(any) { tick.Set(1) })
				assertBound(name + " next frame")
				hc.Settle()
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s idle VerifyIncremental: %v", name, err)
				}
			})
		}
	}
}

// TestLayerIndexShellBeatsRowForScrollCommand covers phenomenon C: a shell
// boundary and a document-earlier in-row boundary both fail and mount the same
// controller. The FIFO command must reach the arbitration winner directly.
func TestLayerIndexShellBeatsRowForScrollCommand(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		name := layerDomainName(domain)
		t.Run(name, func(t *testing.T) {
			ctrl := NewScrollController()
			trip := NewState(false)
			mkSV := func(id string) Element {
				return ScrollView(ScrollViewSpec{
					Axis: ScrollAxisVertical, Controller: ctrl, Child: Div().Style(vsBoxStyle(40, 100)),
				}).ID(id).Style(vsBoxStyle(60, 20))
			}
			hc := newLayerCore(t, wrapLayerDomain(domain, func(*Cx) Element {
				return Column(
					layerGuard("c-row-outer", layerVS(1, 20, nil, func(*VirtualScrollContext, int) Element {
						return layerPanicBuildEB(trip, "c-row", func() Element { return mkSV("c-row-sv") })
					})),
					layerPanicBuildEB(trip, "c-shell", func() Element { return mkSV("c-shell-sv") }),
				)
			}))
			settled := 0
			settledOK := false
			hc.win.Run(func(cx *Cx) {
				trip.Set(true)
				ctrl.ScrollToY(cx, 30, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
					settled++
					settledOK = ok
				}})
			})
			hc.Frame()
			hc.Settle()
			assertLayerFrameOK(t, hc, name)
			assertLayerMounted(t, hc, name, "c-row-outer", true)
			assertLayerMounted(t, hc, name, "c-shell-sv", true)
			if got := mustLayerNode(t, hc, "c-shell-sv").scrollCold().offset.Y; settled != 1 || !settledOK || got != 30 {
				t.Fatalf("%s: settled=%d ok=%v shell offset=%v, want (1, true, 30)", name, settled, settledOK, got)
			}
		})
	}
}

// TestLayerIndexPreviousFrameOwnerCannotSteal covers phenomenon D and gap 3: a
// failed fallback committed the controller last frame and is still alive while a
// healthy VirtualScroll mounts the same controller later in this frame.
func TestLayerIndexPreviousFrameOwnerCannotSteal(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		name := layerDomainName(domain)
		t.Run(name, func(t *testing.T) {
			ctrl := NewScrollController()
			trip := NewState(false)
			showHealthy := NewState(false)
			mkVS := func(prefix string) Element {
				return layerVS(10, 20, ctrl, func(_ *VirtualScrollContext, idx int) Element {
					return Div().ID(prefix + "-" + strconv.Itoa(idx))
				})
			}
			hc := newLayerCore(t, wrapLayerDomain(domain, func(*Cx) Element {
				return Column(
					layerGuard("d-outer", layerPanicBuildEB(trip, "d-eb", func() Element { return mkVS("d-thief") })),
					layerVS(1, 20, nil, func(vc *VirtualScrollContext, _ int) Element {
						if showHealthy.Get(vc) {
							return mkVS("d-healthy")
						}
						return Div().ID("d-empty")
					}),
				)
			}))
			hc.Run(func(any) { trip.Set(true) })
			assertLayerFrameOK(t, hc, name+" thief committed")
			assertLayerMounted(t, hc, name, "d-thief-0", true)

			settledOK := false
			hc.win.Run(func(cx *Cx) {
				showHealthy.Set(true)
				ctrl.ScrollToIndex(cx, 4, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledOK = ok }})
			})
			hc.Frame()
			hc.Settle()
			assertLayerFrameOK(t, hc, name+" healthy mounted")
			assertLayerMounted(t, hc, name, "d-outer", true)
			assertLayerMounted(t, hc, name, "d-healthy-4", true)
			if !settledOK || ctrl.Offset().Y != 80 {
				t.Fatalf("%s: settledOK=%v offset=%v, want (true, 80)", name, settledOK, ctrl.Offset().Y)
			}
		})
	}
}

// TestLayerIndexFallbackVirtualScrollPullsInPlace covers the second half of
// phenomenon D: a VirtualScroll freshly mounted by a legitimate fallback pulls
// its command during its first visit, so rows at offset 0 are never built.
func TestLayerIndexFallbackVirtualScrollPullsInPlace(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		name := layerDomainName(domain)
		t.Run(name, func(t *testing.T) {
			ctrl := NewScrollController()
			trip := NewState(false)
			row0Builds := 0
			hc := newLayerCore(t, wrapLayerDomain(domain, func(*Cx) Element {
				return Column(
					layerPanicBuildEB(trip, "p-eb", func() Element {
						return layerVS(20, 20, ctrl, func(_ *VirtualScrollContext, idx int) Element {
							if idx == 0 {
								row0Builds++
							}
							return Div().ID("p-row-" + strconv.Itoa(idx))
						})
					}),
					layerPlainVS("p-vs"),
				)
			}))
			settledOK := false
			hc.win.Run(func(cx *Cx) {
				trip.Set(true)
				ctrl.ScrollToIndex(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { settledOK = ok }})
			})
			hc.Frame()
			hc.Settle()
			assertLayerFrameOK(t, hc, name)
			assertLayerMounted(t, hc, name, "p-row-10", true)
			if !settledOK || ctrl.Offset().Y != 200 {
				t.Fatalf("%s: settledOK=%v offset=%v, want (true, 200)", name, settledOK, ctrl.Offset().Y)
			}
			if row0Builds != 0 {
				t.Fatalf("%s: row 0 built %d times, want 0 (command must be pulled on first visit)", name, row0Builds)
			}
		})
	}
}

// TestLayerIndexTruncatedCommandKeepsDirty covers phenomenon E: after the last
// command round only a command aimed at a budget-truncated container remains.
// That is not a round overflow, and the container must finish next frame.
func TestLayerIndexTruncatedCommandKeepsDirty(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		name := layerDomainName(domain)
		t.Run(name, func(t *testing.T) {
			const fillers = maxVirtualScrollContainersPerPass + 4
			ctrls := [maxTightBoxRoundsPerFrame]*ScrollController{}
			for i := range ctrls {
				ctrls[i] = NewScrollController()
			}
			tail := NewScrollController()
			never := NewRef()
			tick := NewState(0)
			var chain func(level int) Element
			chain = func(level int) Element {
				return layerVS(6, 20, ctrls[level], func(_ *VirtualScrollContext, idx int) Element {
					if idx != 5 {
						return Div()
					}
					if level+1 < len(ctrls) {
						return chain(level + 1)
					}
					kids := make([]Element, 0, fillers+1)
					for range fillers {
						kids = append(kids, layerVS(1, 1, nil, func(*VirtualScrollContext, int) Element { return Div() }))
					}
					kids = append(kids, layerVS(5, 20, tail, func(_ *VirtualScrollContext, row int) Element {
						return Div().ID("e-tail-" + strconv.Itoa(row))
					}))
					return Column(kids...)
				})
			}
			hc := newLayerCore(t, Column(
				wrapLayerDomain(domain, func(*Cx) Element { return chain(0) }),
				Func(func(cx *Cx) Element { return Text(strconv.Itoa(tick.Get(cx))) }),
			))
			before := len(hc.Errors())
			hc.win.Run(func(cx *Cx) {
				never.ScrollIntoView(cx, ScrollOptions{})
				for _, ctrl := range ctrls {
					ctrl.ScrollToIndex(cx, 5, ScrollOptions{})
				}
				tail.ScrollToIndex(cx, 3, ScrollOptions{})
			})
			hc.Frame()
			assertLayerFrameOK(t, hc, name)
			for _, err := range hc.Errors()[before:] {
				if errors.Is(err, errPostLayoutRoundsExceeded) {
					t.Fatalf("%s: truncated command misreported as round overflow: %v", name, err)
				}
			}
			hc.Run(func(any) { tick.Set(1) })
			hc.Settle()
			assertLayerFrameOK(t, hc, name+" follow-up")
			assertLayerMounted(t, hc, name, "e-tail-0", true)
		})
	}
}

// TestLayerIndexCleanOverlayConflictRecoversInside covers gap 4: a clean Overlay
// conflicting with a newly mounted Main handle must be caught by the boundary
// inside the Overlay, exactly like a cold rebuild.
func TestLayerIndexCleanOverlayConflictRecoversInside(t *testing.T) {
	for _, handle := range layerHandleCases() {
		t.Run(handle.name, func(t *testing.T) {
			mk := handle.mk()
			claimMain := NewState(false)
			hc := newLayerCore(t, Column(
				Func(func(cx *Cx) Element {
					if claimMain.Get(cx) {
						return mk("o-main")
					}
					return Div().ID("o-main-empty")
				}),
				layerGuard("o-host-outer", Overlay(OverlaySpec{Position: &Point{}, Content: func(*Cx) Element {
					return Column(
						Div().ID("o-sibling").Style(vsBoxStyle(20, 10)),
						layerGuard("o-inner-fb", mk("o-owner")),
					)
				}})),
			))
			assertLayerMounted(t, hc, handle.name, "o-owner", true)
			hc.Run(func(any) { claimMain.Set(true) })
			hc.Settle()
			assertLayerFrameOK(t, hc, handle.name)
			assertLayerMounted(t, hc, handle.name, "o-main", true)
			assertLayerMounted(t, hc, handle.name, "o-inner-fb", true)
			assertLayerMounted(t, hc, handle.name, "o-sibling", true)
			assertLayerMounted(t, hc, handle.name, "o-host-outer", false)
		})
	}
}

func layerPanicPaintEB(trip *State[bool], id string, fallback func() Element) *ErrorBoundaryElement {
	return ErrorBoundary(
		func(*Cx) Element {
			return Canvas(func(painter *Painter) {
				if trip.Get(painter) {
					panic(id + "-paint-boom")
				}
			}).Style(vsBoxStyle(60, 10))
		},
		func(error, func()) Element { return fallback() },
	)
}

// TestLayerIndexReusedOverlayConflictMatchesRebuild pins the frame history of a
// conflict found in Overlay content that nothing dirtied: it must leave the same
// GlobalKey tombstones and migrate the same nodes as a rebuild of that content.
func TestLayerIndexReusedOverlayConflictMatchesRebuild(t *testing.T) {
	newCase := func(t *testing.T, claimMain *State[bool], ref *Ref, overlay func(content Element) Element, content Element) *headlessCore {
		t.Helper()
		return newLayerCore(t, Column(
			Func(func(cx *Cx) Element {
				el := Div().ID("u-main").Style(vsBoxStyle(20, 10))
				if claimMain.Get(cx) {
					el = el.Ref(ref)
				}
				return el
			}),
			overlay(Overlay(OverlaySpec{Position: &Point{}, Content: func(*Cx) Element { return content }})),
		))
	}

	t.Run("rolled_back_key_is_tombstoned_for_outer_fallback", func(t *testing.T) {
		claimMain, ref, gk := NewState(false), NewRef(), NewGlobalKey()
		hc := newCase(t, claimMain, ref, func(content Element) Element {
			return layerGuard("u-outer", ErrorBoundary(
				func(*Cx) Element { return content },
				func(error, func()) Element { return Div().GlobalKey(gk).ID("u-fb").Style(vsBoxStyle(20, 10)) },
			))
		}, Div().GlobalKey(gk).Ref(ref).ID("u-owner").Style(vsBoxStyle(20, 10)))
		hc.Run(func(any) { claimMain.Set(true) })
		assertLayerFrameOK(t, hc, "tombstone")
		assertLayerMounted(t, hc, "tombstone", "u-main", true)
		assertLayerMounted(t, hc, "tombstone", "u-fb", false)
		assertLayerMounted(t, hc, "tombstone", "u-outer", true)
	})

	t.Run("inner_fallback_migrates_its_own_key", func(t *testing.T) {
		claimMain, ref, gk := NewState(false), NewRef(), NewGlobalKey()
		hc := newCase(t, claimMain, ref, func(content Element) Element {
			return layerGuard("u-outer", content)
		}, ErrorBoundary(
			func(*Cx) Element { return Div().GlobalKey(gk).Ref(ref).ID("u-owner").Style(vsBoxStyle(20, 10)) },
			func(error, func()) Element { return Div().GlobalKey(gk).ID("u-fb").Style(vsBoxStyle(20, 10)) },
		))
		before := mustLayerNode(t, hc, "u-owner").id
		hc.Run(func(any) { claimMain.Set(true) })
		assertLayerFrameOK(t, hc, "migrate")
		assertLayerMounted(t, hc, "migrate", "u-outer", false)
		if got := mustLayerNode(t, hc, "u-fb").id; got != before {
			t.Fatalf("fallback node = %d, want migrated owner %d", got, before)
		}
	})
}

// TestLayerIndexOverlayRollbackKeepsEarlierKeyOwner covers a GlobalKey moving to
// an earlier Overlay in the frame where its previous Overlay fails to build. The
// rollback must not tombstone the key under its new live owner.
func TestLayerIndexOverlayRollbackKeepsEarlierKeyOwner(t *testing.T) {
	gk := NewGlobalKey()
	moved := NewState(false)
	overlay := func(content func(cx *Cx) Element) Element {
		return Overlay(OverlaySpec{Position: &Point{}, Content: content})
	}
	hc := newLayerCore(t, Column(
		layerGuard("k-taker-outer", overlay(func(cx *Cx) Element {
			if moved.Get(cx) {
				return Div().GlobalKey(gk).ID("k-taker").Style(vsBoxStyle(20, 10))
			}
			return Div().ID("k-idle").Style(vsBoxStyle(20, 10))
		})),
		layerGuard("k-giver-outer", overlay(func(cx *Cx) Element {
			if moved.Get(cx) {
				panic("k-giver-boom")
			}
			return Div().GlobalKey(gk).ID("k-giver").Style(vsBoxStyle(20, 10))
		})),
	))
	assertLayerMounted(t, hc, "mount", "k-giver", true)
	hc.Run(func(any) { moved.Set(true) })
	assertLayerFrameOK(t, hc, "moved")
	assertLayerMounted(t, hc, "moved", "k-giver-outer", true)
	assertLayerMounted(t, hc, "moved", "k-taker", true)
	assertLayerMounted(t, hc, "moved", "k-taker-outer", false)
}

// TestLayerIndexPaintCascadeKeepsKeyOwner covers a Phase 4a cascade whose inner
// fallback borrows a live GlobalKey and then fails. The fallback never reaches a
// layer walk, so the owner must be restored when the outer fallback is absorbed.
func TestLayerIndexPaintCascadeKeepsKeyOwner(t *testing.T) {
	gk := NewGlobalKey()
	trip, always, tick := NewState(false), NewState(true), NewState(0)
	hc := newLayerCore(t, Column(
		layerPanicBuildEB(always, "w-eb", func() Element {
			return Func(func(cx *Cx) Element {
				return Div(Text(strconv.Itoa(tick.Get(cx)))).GlobalKey(gk).ID("w-owner").Style(vsBoxStyle(60, 10))
			})
		}),
		layerGuard("w-outer", layerPanicPaintEB(trip, "w-inner", func() Element {
			return Column(
				Div().GlobalKey(gk).ID("w-borrower").Style(vsBoxStyle(20, 10)),
				Func(func(*Cx) Element { panic("w-fallback-boom") }),
			)
		})),
	))
	before := mustLayerNode(t, hc, "w-owner").id
	hc.Run(func(any) { trip.Set(true) })
	assertLayerFrameOK(t, hc, "cascade")
	assertLayerMounted(t, hc, "cascade", "w-outer", true)
	hc.Run(func(any) { tick.Set(1) })
	assertLayerFrameOK(t, hc, "next frame")
	if got := mustLayerNode(t, hc, "w-owner").id; got != before {
		t.Fatalf("owner lost its GlobalKey entry: remounted %d -> %d", before, got)
	}
}

// TestLayerIndexMainPaintFallbackBeatsSealedOverlay covers hardening #H1: a Main
// fallback mounted during Paint takes a handle of an already sealed Overlay. Main
// ranks first, and the Overlay recovers inside its own boundary.
func TestLayerIndexMainPaintFallbackBeatsSealedOverlay(t *testing.T) {
	for _, handle := range layerHandleCases() {
		t.Run(handle.name, func(t *testing.T) {
			mk := handle.mk()
			trip := NewState(false)
			hc := newLayerCore(t, Column(
				layerGuard("m-main-outer", layerPanicPaintEB(trip, "m-eb", func() Element { return mk("m-main") })),
				layerGuard("m-host-outer", Overlay(OverlaySpec{Position: &Point{}, Content: func(*Cx) Element {
					return layerGuard("m-overlay-fb", mk("m-overlay"))
				}})),
			))
			assertLayerMounted(t, hc, handle.name, "m-overlay", true)
			hc.Run(func(any) { trip.Set(true) })
			assertLayerFrameOK(t, hc, handle.name)
			assertLayerMounted(t, hc, handle.name, "m-main", true)
			assertLayerMounted(t, hc, handle.name, "m-overlay", false)
			assertLayerMounted(t, hc, handle.name, "m-overlay-fb", true)
			assertLayerMounted(t, hc, handle.name, "m-host-outer", false)
		})
	}
}

// TestLayerIndexCommittedAliasAssertion covers hardening #H2: a committed table
// that drifts from the live tree without opening the index is reported.
func TestLayerIndexCommittedAliasAssertion(t *testing.T) {
	mount := func(t *testing.T) *headlessCore {
		t.Helper()
		kids := make([]Element, 0, len(layerHandleCases()))
		for _, handle := range layerHandleCases() {
			kids = append(kids, handle.mk()("alias-"+handle.name))
		}
		hc := newLayerCore(t, Column(kids...))
		if err := hc.win.pipeline.verifyCommittedAlias(); err != nil {
			t.Fatalf("clean tree reported alias drift: %v", err)
		}
		return hc
	}
	for _, drift := range []struct {
		name  string
		apply func(p *framePipeline, tree *treeStore)
	}{
		{"openIndex", func(p *framePipeline, _ *treeStore) { p.handleIndex.openFrame() }},
		{"globalKeys", func(_ *framePipeline, tree *treeStore) { clear(tree.globalKeys) }},
		{"refs", func(_ *framePipeline, tree *treeStore) { clear(tree.refs) }},
		{"textFieldHosts", func(_ *framePipeline, tree *treeStore) { clear(tree.textFieldHosts) }},
		{"scrollControllers", func(_ *framePipeline, tree *treeStore) { clear(tree.scrollControllers) }},
		{"overflowStates", func(_ *framePipeline, tree *treeStore) { clear(tree.overflowStates) }},
	} {
		t.Run(drift.name, func(t *testing.T) {
			hc := mount(t)
			drift.apply(hc.win.pipeline, hc.liveTree())
			if err := hc.win.pipeline.verifyCommittedAlias(); err == nil {
				t.Fatalf("%s drift was not reported", drift.name)
			}
		})
	}
}

// TestLayerIndexNestedDomainsSwitchHealth drives an Overlay in a VirtualScroll row
// that hosts another VirtualScroll, whose boundary swaps between a healthy handle
// and a fallback Overlay while Main takes and releases the same handle.
func TestLayerIndexNestedDomainsSwitchHealth(t *testing.T) {
	for _, handle := range layerHandleCases() {
		t.Run(handle.name, func(t *testing.T) {
			mk := handle.mk()
			trip, claimMain := NewState(false), NewState(false)
			var resets []func()
			overlay := func(content func() Element) Element {
				return Overlay(OverlaySpec{Position: &Point{}, Content: func(*Cx) Element { return content() }})
			}
			guard := func(id string, child func() Element) Element {
				return ErrorBoundary(
					func(*Cx) Element { return child() },
					func(_ error, reset func()) Element {
						resets = append(resets, reset)
						return Div().ID(id).Style(vsBoxStyle(20, 10))
					},
				)
			}
			hc := newLayerCore(t, Column(
				Func(func(cx *Cx) Element {
					if claimMain.Get(cx) {
						return mk("n-main")
					}
					return Div().ID("n-idle").Style(vsBoxStyle(20, 10))
				}),
				layerVS(1, 40, nil, func(*VirtualScrollContext, int) Element {
					return overlay(func() Element {
						return layerVS(1, 40, nil, func(*VirtualScrollContext, int) Element {
							return ErrorBoundary(
								func(cx *Cx) Element {
									if trip.Get(cx) {
										panic("n-boom")
									}
									return guard("n-healthy-fb", func() Element { return mk("n-healthy") })
								},
								func(_ error, reset func()) Element {
									resets = append(resets, reset)
									return overlay(func() Element {
										return guard("n-nested-fb", func() Element { return mk("n-nested") })
									})
								},
							)
						})
					})
				}),
			))
			assertLayerMounted(t, hc, "mount", "n-healthy", true)
			for _, step := range []struct {
				label           string
				trip, claimMain bool
				owner, loser    string
			}{
				{"fail", true, false, "n-nested", ""},
				{"fail with Main owner", true, true, "n-main", "n-nested-fb"},
				{"recover under Main owner", false, true, "n-main", "n-healthy-fb"},
				{"release", false, false, "n-healthy", ""},
				{"fail and claim together", true, true, "n-main", "n-nested-fb"},
				{"recover and release together", false, false, "n-healthy", ""},
			} {
				hc.Run(func(any) {
					trip.Set(step.trip)
					claimMain.Set(step.claimMain)
					for _, reset := range resets {
						reset()
					}
					resets = nil
				})
				assertLayerFrameOK(t, hc, step.label)
				for _, id := range []string{"n-main", "n-healthy", "n-nested"} {
					assertLayerMounted(t, hc, step.label, id, id == step.owner)
				}
				if step.loser != "" {
					assertLayerMounted(t, hc, step.label, step.loser, true)
				}
			}
		})
	}
}

// referenceLayerOrder spells out Order(L) from its definition with plain list
// concatenation, independently of layerWalk.
func referenceLayerOrder(roots []*RenderNode) []*RenderNode {
	var shell func(nodes []*RenderNode) []*RenderNode
	shell = func(nodes []*RenderNode) (order []*RenderNode) {
		for _, node := range nodes {
			order = append(order, node)
			if node.kind != kindVirtualScroll && node.kind != kindOverlay && !isFailedBoundary(node) {
				order = append(order, shell(node.children)...)
			}
		}
		return order
	}
	var healthy func(nodes []*RenderNode) []*RenderNode
	healthy = func(nodes []*RenderNode) []*RenderNode {
		order := shell(nodes)
		for _, node := range shell(nodes) {
			if node.kind == kindVirtualScroll {
				order = append(order, healthy(node.children)...)
			}
		}
		return order
	}
	order := healthy(roots)
	for i := 0; i < len(order); i++ {
		if isFailedBoundary(order[i]) {
			order = append(order, healthy(order[i].children)...)
		}
	}
	return order
}

// TestLayerIndexWalkMatchesReferenceOrder compares layerWalk with the definition
// of Order(L) on random trees. Two nodes share a Ref at a time, so the walk
// reveals which of them ranks first.
func TestLayerIndexWalkMatchesReferenceOrder(t *testing.T) {
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 0xD4727))
		var all []*RenderNode
		var grow func(depth int) *RenderNode
		grow = func(depth int) *RenderNode {
			node := &RenderNode{id: NodeID(len(all) + 1), cold: &nodeCold{}}
			all = append(all, node)
			switch rng.IntN(7) {
			case 0, 1:
				node.kind = kindVirtualScroll
			case 2, 3:
				node.kind = kindErrorBoundary
				node.cold.boundary = &errorBoundaryCold{failed: rng.IntN(3) != 0}
			case 4:
				node.kind = kindOverlay
			default:
				node.kind = kindDiv
			}
			for depth > 0 && len(all) < 24 && rng.IntN(4) != 0 {
				child := grow(depth - 1)
				child.parentPtr = node
				node.children = append(node.children, child)
			}
			return node
		}
		roots := []*RenderNode{grow(5), grow(5)}
		want := referenceLayerOrder(roots)
		rank := make(map[*RenderNode]int, len(want))
		for i, node := range want {
			if _, dup := rank[node]; dup {
				t.Fatalf("seed %d: reference visits node %d twice", seed, node.id)
			}
			rank[node] = i
		}
		shared := NewRef()
		first := func() *RenderNode {
			walk := layerWalk{visit: layerVisitFindRef, wantRef: shared}
			walk.layer(nil, roots)
			return walk.found
		}
		for i, nodeA := range all {
			nodeA.cold.ref = shared
			if _, visited := rank[nodeA]; (first() == nodeA) != visited {
				t.Fatalf("seed %d: node %d visited = %v, want %v", seed, nodeA.id, !visited, visited)
			}
			for _, nodeB := range all[i+1:] {
				rankA, visitedA := rank[nodeA]
				rankB, visitedB := rank[nodeB]
				if !visitedA || !visitedB {
					continue
				}
				wantFirst := nodeA
				if rankB < rankA {
					wantFirst = nodeB
				}
				nodeB.cold.ref = shared
				if got := first(); got != wantFirst {
					t.Fatalf("seed %d: node %d ranks before node %d, want node %d first", seed, got.id, nodeA.id+nodeB.id-got.id, wantFirst.id)
				}
				nodeB.cold.ref = nil
			}
			nodeA.cold.ref = nil
		}
	}
}

// TestLayerIndexContainerExecutesOncePerPass covers a clean frame in which the
// executed container itself opens the index. Claiming the layer afterwards must
// not execute the container again: its row lost the IntoView target that held
// back the controller command, so a second execution would scroll the owner of
// the GlobalKey away before the conflict is seen.
func TestLayerIndexContainerExecutesOncePerPass(t *testing.T) {
	for _, domain := range []int{layerInMain, layerInOverlay} {
		name := layerDomainName(domain)
		t.Run(name, func(t *testing.T) {
			gk, target, ctrl := NewGlobalKey(), NewRef(), NewScrollController()
			trip := NewState(false)
			hc := newLayerCore(t, wrapLayerDomain(domain, func(*Cx) Element {
				return layerVS(5, 40, ctrl, func(_ *VirtualScrollContext, idx int) Element {
					switch idx {
					case 0:
						return Div().GlobalKey(gk).ID("x-owner")
					case 1:
						return layerGuard("x-outer", ErrorBoundary(
							func(cx *Cx) Element {
								el := Div().Ref(target).Style(vsBoxStyle(20, 10))
								if trip.Get(cx) {
									el = el.Paint(PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("x-style-boom") }})
								}
								return el
							},
							func(error, func()) Element { return Div().GlobalKey(gk).ID("x-fb") },
						))
					default:
						return Div()
					}
				})
			}))
			hc.win.Run(func(cx *Cx) {
				trip.Set(true)
				ctrl.ScrollToY(cx, 30, ScrollOptions{})
				target.ScrollIntoView(cx, ScrollOptions{})
			})
			hc.Frame()
			assertLayerFrameOK(t, hc, name)
			if got := ctrl.Offset().Y; got != 30 {
				t.Fatalf("%s: offset = %v, want 30", name, got)
			}
			assertLayerMounted(t, hc, name, "x-fb", false)
			assertLayerMounted(t, hc, name, "x-outer", true)
		})
	}
}

// TestLayerIndexOverlayPaintFallbackYieldsToEarlierLayers covers the recovery
// seed of a later Overlay: a fallback mounted during Paint ranks after Main and
// after every Overlay placed before its own, so its boundary fails instead.
func TestLayerIndexOverlayPaintFallbackYieldsToEarlierLayers(t *testing.T) {
	for _, handle := range layerHandleCases() {
		for _, ownerDomain := range []int{layerInMain, layerInOverlay} {
			name := handle.name + "/" + layerDomainName(ownerDomain)
			t.Run(name, func(t *testing.T) {
				mk := handle.mk()
				trip := NewState(false)
				hc := newLayerCore(t, Column(
					layerGuard("s-owner-outer", wrapLayerDomain(ownerDomain, func(*Cx) Element { return mk("s-owner") })),
					Overlay(OverlaySpec{Position: &Point{}, Content: func(*Cx) Element {
						return layerGuard("s-late-outer", layerPanicPaintEB(trip, "s-eb", func() Element { return mk("s-late") }))
					}}),
				))
				before := mustLayerNode(t, hc, "s-owner").id
				hc.Run(func(any) { trip.Set(true) })
				assertLayerFrameOK(t, hc, name)
				if got := mustLayerNode(t, hc, "s-owner").id; got != before {
					t.Fatalf("%s: earlier owner remounted: %d -> %d", name, before, got)
				}
				assertLayerMounted(t, hc, name, "s-owner-outer", false)
				assertLayerMounted(t, hc, name, "s-late", false)
				assertLayerMounted(t, hc, name, "s-late-outer", true)
			})
		}
	}
}

// TestLayerIndexLiveConflictIsReported plants a duplicate handle in a committed
// tree. The rebuild outside a frame transaction must keep the committed owner,
// and the alias assertion must name the conflict.
func TestLayerIndexLiveConflictIsReported(t *testing.T) {
	ref := NewRef()
	hc := newLayerCore(t, Column(
		Div().Ref(ref).ID("l-owner").Style(vsBoxStyle(20, 10)),
		Div().Ref(NewRef()).ID("l-dup").Style(vsBoxStyle(20, 10)),
	))
	p, tree := hc.win.pipeline, hc.liveTree()
	if err := p.commitLiveHandles(); err != nil {
		t.Fatalf("conflict-free rebuild: %v", err)
	}
	if err := p.verifyCommittedAlias(); err != nil {
		t.Fatalf("conflict-free rebuild left alias drift: %v", err)
	}
	owner, dup := mustLayerNode(t, hc, "l-owner"), mustLayerNode(t, hc, "l-dup")
	planted := dup.cold.ref
	dup.cold.ref = ref
	if err := p.verifyCommittedAlias(); err == nil || !strings.Contains(err.Error(), errDuplicateRef.Error()) {
		t.Fatalf("alias assertion = %v, want %v", err, errDuplicateRef)
	}
	if err := p.commitLiveHandles(); !errors.Is(err, errDuplicateRef) {
		t.Fatalf("conflicting rebuild = %v, want %v", err, errDuplicateRef)
	}
	if len(tree.refs) != 1 || tree.refs[ref] != owner.id {
		t.Fatalf("committed refs = %v, want only the owner %d", tree.refs, owner.id)
	}
	dup.cold.ref = planted
	if err := p.commitLiveHandles(); err != nil {
		t.Fatalf("rebuild after the conflict is gone: %v", err)
	}
	if err := p.verifyCommittedAlias(); err != nil {
		t.Fatalf("rebuild left alias drift: %v", err)
	}
}
