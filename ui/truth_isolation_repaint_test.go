package ui

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestTryPaintFrameVerifyFailureZeroPollutionAndWakeup(t *testing.T) {
	var color Value[Color]
	color.Set(RGB(0x224466))
	var triggerFail atomic.Bool
	boxHover := []func(*Style){
		func(s *Style) { s.Background(RGB(0x883344)) },
	}

	transView := newView(func(*Cx) Element {
		return Div().ID("trans").Width(20).Height(20).Background(RGB(0x222222)).Transition(200 * time.Millisecond).
			HoverStyle(func(s *Style) { s.Background(RGB(0x552222)) })
	})
	root := newView(func(cx *Cx) Element {
		c := color.Get(cx)
		// "box" has no Transition so styleWatch handles hover without immediately
		// marking root's viewBuildCache stale on setHovered(true); "bind" has
		// PaintStyle+Transition so b.bindingAnims is exercised; "trans" in a child
		// view has Transition+HoverStyle so tryPaintFrame populates updates[st].
		d := Div().ID("box").Width(60).Height(30).Background(c)
		d.st.hover = boxHover
		return Div().ID("root").Column().Child(
			d,
			Div().ID("bind").Width(40).Height(20).Background(RGB(0x112233)).Transition(200*time.Millisecond).
				PaintStyle(func(at FrameClock, s *Style) {
					if at.frameTime().IsZero() {
						return
					}
					s.Background(RGB(0x334455))
				}),
			Embed(transView),
			Div().ID("drift").Width(20).Height(20).Background(RGB(0x102030)).
				HoverStyle(func(s *Style) { s.Background(RGB(0xa0b0c0)) }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	var (
		beforeFrame    *frame
		beforeBuild    *viewBuildCache
		beforeAnimPtr  *transitions
		beforeAnimVal  transitions
		hasBeforeAnim  bool
		beforeBindPtr  *transitions
		hasBeforeBind  bool
		beforeTransVal transitions
	)
	h.do(func() {
		beforeFrame = h.w.presented
		beforeBuild = h.w.views[root].build
		if st := h.w.states["root/box"]; st != nil && st.anim != nil {
			beforeAnimPtr = st.anim
			beforeAnimVal = *st.anim
			hasBeforeAnim = true
		}
		if st := h.w.states["root/trans"]; st == nil || st.anim == nil {
			t.Fatal("missing initial transition anim on root/trans")
		} else {
			beforeTransVal = *st.anim
		}
		if st := h.w.states["root/bind"]; st != nil && st.anim != nil {
			beforeBindPtr = st.anim
			hasBeforeBind = true
		}
		triggerFail.Store(true)
		// Unnotified state divergence on root/drift causes verification.finish(&rf) to fail compareFrames.
		h.w.state("root/drift").hovered = true
		h.w.state("root/trans").setHovered(true)
		h.w.state("root/box").setHovered(true)
		h.w.markPaintState("root/box")
		h.w.markPaintState("root/trans")
	})

	if len(appErrs) != 1 {
		t.Fatalf("expected 1 verification failure, got %v", appErrs)
	}
	h.do(func() {
		if h.w.presented != beforeFrame {
			t.Fatal("failed tryPaintFrame replaced presented frame")
		}
		if h.w.views[root].build != beforeBuild || beforeBuild == nil || beforeBuild.stale {
			t.Fatalf("failed tryPaintFrame dirtied or replaced view build: cur=%p before=%p", h.w.views[root].build, beforeBuild)
		}
		if st := h.w.states["root/box"]; st == nil {
			t.Fatal("missing box state")
		} else if hasBeforeAnim {
			if st.anim != beforeAnimPtr || *st.anim != beforeAnimVal {
				t.Fatalf("failed tryPaintFrame mutated st.anim: got %+v, want %+v", *st.anim, beforeAnimVal)
			}
		} else if st.anim != nil {
			t.Fatalf("failed tryPaintFrame allocated st.anim: %+v", *st.anim)
		}
		if st := h.w.states["root/trans"]; st == nil || st.anim == nil || *st.anim != beforeTransVal {
			t.Fatalf("failed tryPaintFrame mutated updates[st].anim:\ngot:  %+v\nwant: %+v", st.anim, beforeTransVal)
		}
		if st := h.w.states["root/bind"]; st != nil && !hasBeforeBind && st.anim != nil {
			t.Fatalf("failed tryPaintFrame committed bindingAnim: %+v", *st.anim)
		} else if hasBeforeBind && h.w.states["root/bind"].anim != beforeBindPtr {
			t.Fatal("failed tryPaintFrame replaced bindingAnim pointer")
		}
		if !h.w.paintIDs["root/box"] || !h.w.paintIDs["root/trans"] {
			t.Fatalf("failed tryPaintFrame dropped unconsumed paintIDs: %v", h.w.paintIDs)
		}
	})

	// Clear the unnotified divergence: the retained Value subscription and
	// style subscription must still wake the window and commit cleanly.
	triggerFail.Store(false)
	appErrs = nil
	h.do(func() {
		h.w.state("root/drift").hovered = false
		color.Set(RGB(0x446688))
	})
	if len(appErrs) != 0 {
		t.Fatalf("unexpected errors after recovery: %v", appErrs)
	}
	h.do(func() {
		if h.w.presented == beforeFrame {
			t.Fatal("old Value subscription failed to wake window after failed tryPaintFrame")
		}
		n := h.w.presented.byID.get("root/box")
		if n == nil || h.w.presented.effectiveStyle(n).bg == RGB(0x224466) {
			t.Fatalf("expected hovered/updated style to take effect after wakeup, bg=%v", h.w.presented.effectiveStyle(n).bg)
		}
	})
}

func TestRepaintFrameVerifyFailureKeepsMotionChannelsAndShared(t *testing.T) {
	var order atomic.Bool

	root := newView(func(cx *Cx) Element {
		a := Div().ID("a").Width(40).Height(24).Background(RGB(0x225588)).
			AnimateLayout().AnimateLayoutAs("card").Transition(200 * time.Millisecond)
		b := Div().ID("b").Width(40).Height(24).Background(RGB(0x558822)).
			Enter(Fade).EnterTiming(Timing{Duration: 200 * time.Millisecond})
		drift := Div().ID("drift").Width(16).Height(16).Background(RGB(0x222222)).
			HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) })
		if order.Load() {
			return Div().ID("root").Row().Gap(8).Child(
				Div().ID("wrap").Row().Child(a),
				b,
				drift,
			)
		}
		return Div().ID("root").Row().Gap(8).Child(
			Div().ID("left").Row().Child(a),
			drift,
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	h.do(func() {
		order.Store(true)
		h.w.invalidate(root)
	})
	if len(appErrs) != 0 {
		t.Fatalf("unexpected setup errors: %v", appErrs)
	}
	if !h.Animating() {
		t.Fatal("expected motion animation to start")
	}

	var (
		beforeFrame   *frame
		beforePassSeq uint64
		beforeAPtr    *transitions
		beforeA       transitions
		beforeBPtr    *transitions
		beforeB       transitions
		beforeShPtr   *sharedLayout
		beforeSh      sharedLayout
		wantTarget    vec4
	)
	h.do(func() {
		beforeFrame = h.w.presented
		beforePassSeq = h.w.passSeq
		n := h.w.presented.byID.get("root/wrap/a")
		if n == nil {
			t.Fatal("missing presented node root/wrap/a")
		}
		wantTarget, _, _ = h.w.presented.layoutTarget(n)
		if st := h.w.states["root/wrap/a"]; st == nil || st.anim == nil {
			t.Fatal("missing anim state for root/wrap/a")
		} else {
			beforeAPtr = st.anim
			beforeA = *st.anim
		}
		if st := h.w.states["root/b"]; st == nil || st.anim == nil {
			t.Fatal("missing anim state for root/b")
		} else {
			beforeBPtr = st.anim
			beforeB = *st.anim
		}
		sh := h.w.shared["card"]
		if sh == nil {
			t.Fatal("missing sharedLayout entry")
		}
		// Perturb the shared layout target before snapshots so a failing repaint that
		// writes in place cannot accidentally appear clean due to unchanged coordinates.
		sh.ch.to[0] = wantTarget[0] + 37
		if !sh.ch.init || sh.ch.to == wantTarget {
			t.Fatalf("expected non-zero shared drift precondition: init=%v to=%v target=%v", sh.ch.init, sh.ch.to, wantTarget)
		}
		beforeShPtr = sh
		beforeSh = *sh
		h.w.state("root/drift").hovered = true
	})

	h.Advance(16 * time.Millisecond)
	if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "incremental verification") {
		t.Fatalf("expected 1 repaint verification failure, got %v", appErrs)
	}
	h.do(func() {
		if h.w.presented != beforeFrame {
			t.Fatal("failed repaintFrame replaced presented frame")
		}
		if h.w.passSeq != beforePassSeq {
			t.Fatalf("expected repaint verification failure without full-build fallback: passSeq %d -> %d", beforePassSeq, h.w.passSeq)
		}
		if st := h.w.states["root/wrap/a"]; st == nil || st.anim != beforeAPtr || *st.anim != beforeA {
			t.Fatalf("failed repaintFrame mutated root/wrap/a st.anim:\ngot:  %p %+v\nwant: %p %+v", st.anim, st.anim, beforeAPtr, beforeA)
		}
		if st := h.w.states["root/b"]; st == nil || st.anim != beforeBPtr || *st.anim != beforeB {
			t.Fatalf("failed repaintFrame mutated root/b st.anim:\ngot:  %p %+v\nwant: %p %+v", st.anim, st.anim, beforeBPtr, beforeB)
		}
		if curSh := h.w.shared["card"]; curSh != beforeShPtr || *curSh != beforeSh {
			t.Fatalf("failed repaintFrame mutated sharedLayout:\ngot:  %p %+v\nwant: %p %+v", curSh, curSh, beforeShPtr, beforeSh)
		}
	})

	appErrs = nil
	h.do(func() {
		h.w.state("root/drift").hovered = false
	})
	h.Advance(16 * time.Millisecond)
	if len(appErrs) != 0 {
		t.Fatalf("unexpected recovery errors: %v", appErrs)
	}
	h.do(func() {
		if h.w.presented == beforeFrame || !h.w.presented.repainted {
			t.Fatalf("motion repaint failed to recover cleanly: sameFrame=%v repainted=%v",
				h.w.presented == beforeFrame, h.w.presented.repainted)
		}
		if curSh := h.w.shared["card"]; curSh == nil || curSh.ch.to != wantTarget {
			t.Fatalf("successful repaint did not correct shared layout target: got %v, want %v", curSh.ch.to, wantTarget)
		}
	})
}

func TestFullBuildBindingAnimsDelayedUntilAcceptedAndOpen(t *testing.T) {
	for _, tc := range []struct {
		name      string
		closeLate bool
	}{
		{name: "verify_failure"},
		{name: "window_closed", closeLate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var childVer Value[int]
			childVer.Set(1)
			child := newView(func(cx *Cx) Element {
				_ = childVer.Get(cx)
				return Div().ID("drift").Width(10).Height(10).Background(RGB(0x102030)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xa0b0c0)) })
			})
			targetColor := RGB(0x224466)
			bindCalls := 0
			closeDuringPaint := false
			var winRef *windowRuntime
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("bind").Width(40).Height(20).Background(RGB(0x112233)).Transition(200*time.Millisecond).
						PaintStyle(func(at FrameClock, s *Style) {
							_ = at.frameTime()
							bindCalls++
							s.Background(targetColor)
						}),
					Canvas(func(*Painter) {
						if closeDuringPaint {
							closeDuringPaint = false
							winRef.closed = true
						}
					}).Size(4),
					Embed(child),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: !tc.closeLate})
			defer h.Close()
			var appErrs []error
			h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

			h.do(func() {
				winRef = h.w
				st := h.w.states["root/bind"]
				if st == nil || st.anim == nil || !st.anim.bg.init {
					t.Fatalf("expected committed bg transition state on Frame 0, got %+v", st)
				}
				beforeAnimPtr := st.anim
				beforeAnimVal := *st.anim
				beforeFrame := h.w.presented
				callsBefore := bindCalls

				// Force a genuinely new target color during the aborted candidate frame.
				targetColor = RGB(0x88aa22)
				*h.app.clock = h.app.clock.Add(20 * time.Millisecond)
				h.w.invalidate(root)
				if tc.closeLate {
					closeDuringPaint = true
				} else {
					// Child stays reused cleanly while shadow pass rebuilds everything,
					// triggering compareFrames mismatch inside buildPassWithPending.
					h.w.state("root/drift").hovered = true
				}
				h.w.produceFrame(true)

				if bindCalls <= callsBefore {
					t.Fatalf("expected candidate PaintStyle evaluation before abort (%d -> %d)", callsBefore, bindCalls)
				}
				if tc.closeLate {
					if h.w.presented != beforeFrame {
						t.Fatal("closed window committed candidate frame")
					}
					h.w.closed = false
				}
				if got := h.w.states["root/bind"]; got == nil || got.anim != beforeAnimPtr || *got.anim != beforeAnimVal {
					t.Fatalf("aborted build mutated bindingAnim: ptr=%p (want %p) val=%+v (want %+v)",
						got.anim, beforeAnimPtr, got.anim, beforeAnimVal)
				}
			})
			if !tc.closeLate {
				if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "incremental verification") {
					t.Fatalf("expected 1 incremental verification failure, got %v", appErrs)
				}
			}
		})
	}
}

type testDelayedLayerComp struct {
	ComponentBase
	ver     *Value[int]
	lastVer int
	pop     *DivElement
	calls   *[]int
}

func (c *testDelayedLayerComp) Build(cx *Cx) Element {
	c.lastVer = c.ver.Get(cx)
	if c.pop == nil {
		c.pop = Div().ID("pop").Width(48).Height(24).Background(RGB(0x223344)).
			HoverStyle(func(s *Style) {
				*c.calls = append(*c.calls, c.lastVer)
				s.Width(96)
			}).
			OnSizeChange(func(_ *Cx, sz Size) {
				if sz.Width == 96 && c.ver.value == 10 {
					c.ver.Set(20)
				}
			})
	}
	return Div().ID("host").Width(48).Height(24).Child(
		Anchored(c.pop).Position(10, 10),
	)
}

func TestDelayedLayerPaintStylesRejectsUpdatedComponentOutput(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Run("ComponentDelayedLayer", func(t *testing.T) {
			var ver2 Value[int]
			ver2.Set(10)
			var calls2 []int
			var viewRenders2 int
			comp2 := &testDelayedLayerComp{ver: &ver2, calls: &calls2}
			root2 := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				viewRenders2++
				return Div().ID("root").Column().AlignItems(Start).Child(comp2)
			})}
			h2 := NewHeadless(root2, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: verify})
			defer h2.Close()
			noErrors(t, h2)
			rendersBefore := viewRenders2
			// Hover ONLY root/host/pop so tryPaintFrame deterministically records w.paintStyles["root/host/pop"]
			// with p.outputs == oldOutputs before falling back; Pass 0 OnSizeChange then bumps ver2=20, causing
			// comp2 to rebuild in Pass 1 with the exact same DivElement (samePaintDiv == true) and higher output.
			h2.do(func() {
				h2.w.state("root/host/pop").setHovered(true)
				h2.w.markPaintState("root/host/pop")
			})
			noErrors(t, h2)
			if !h2.w.verifyNotify && viewRenders2 != rendersBefore {
				t.Fatalf("root2 View unexpectedly rerendered (%d -> %d), want component-only rebuild", rendersBefore, viewRenders2)
			}
			if len(calls2) < 2 || calls2[0] != 10 || calls2[len(calls2)-1] != 20 {
				t.Fatalf("deferredLayer paintStyles reused stale component output or skipped tryPaintFrame record: calls=%v", calls2)
			}
			if !h2.w.verifyNotify && len(calls2) != 2 {
				t.Fatalf("unexpected HoverStyle evaluation count: calls=%v, want [10 20]", calls2)
			}
		})

		colorForVer := func(v int) Color {
			if v == 20 {
				return RGB(0x202020)
			}
			return RGB(0x101010)
		}

		t.Run("ListRowDirectDeclaration", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders int
			var lastVer int
			itemDiv := Div().ID("item").Width(48).Height(24).Background(RGB(0x223344)).
				HoverStyle(func(s *Style) {
					calls = append(calls, lastVer)
					s.Width(96).Background(colorForVer(lastVer))
				}).
				OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width == 96 && ver.value == 10 {
						ver.Set(20)
					}
				})
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					viewRenders++
				}
				return Div().ID("root").Column().AlignItems(Start).Child(
					List("lst", Slice([]string{"r0"}, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
						lastVer = ver.Get(cx)
						return Div().Row().AlignItems(Start).Child(itemDiv)
					}).RowHeight(32).Width(200).Height(80),
				)
			})}
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			rendersBefore := viewRenders

			const targetID = "root/lst/r0/item"
			h.do(func() {
				h.w.state(targetID).setHovered(true)
				h.w.markPaintState(targetID)
			})
			noErrors(t, h)
			if !h.w.verifyNotify && viewRenders != rendersBefore {
				t.Fatalf("Observed List host unexpectedly rerendered (%d -> %d)", rendersBefore, viewRenders)
			}
			if len(calls) == 0 || calls[len(calls)-1] != 20 {
				t.Fatalf("List direct row reused stale paintStyle across localCallbackGen advance: calls=%v", calls)
			}
			var bgErr string
			h.do(func() {
				n := h.w.presented.byID.get(targetID)
				if n == nil || n.style.bg != RGB(0x202020) {
					bgErr = fmt.Sprintf("List row background = %+v, want %+v", n, RGB(0x202020))
				}
			})
			if bgErr != "" {
				t.Fatal(bgErr)
			}
		})

		t.Run("ListRowDelayedLayer", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders int
			var lastVer int
			pop := Div().ID("pop").Width(48).Height(24).Background(RGB(0x223344)).
				HoverStyle(func(s *Style) {
					calls = append(calls, lastVer)
					s.Width(96).Background(colorForVer(lastVer))
				}).
				OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width == 96 && ver.value == 10 {
						ver.Set(20)
					}
				})
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					viewRenders++
				}
				return Div().ID("root").Column().AlignItems(Start).Child(
					List("lst", Slice([]string{"r0"}, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
						lastVer = ver.Get(cx)
						return Div().ID("anchor").Width(48).Height(24).Child(
							Anchored(pop).Position(10, 10),
						)
					}).RowHeight(32).Width(200).Height(80),
				)
			})}
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			rendersBefore := viewRenders

			const targetID = "root/lst/r0/anchor/pop"
			h.do(func() {
				h.w.state(targetID).setHovered(true)
				h.w.markPaintState(targetID)
			})
			noErrors(t, h)
			if !h.w.verifyNotify && viewRenders != rendersBefore {
				t.Fatalf("Observed List host unexpectedly rerendered (%d -> %d)", rendersBefore, viewRenders)
			}
			if len(calls) == 0 || calls[len(calls)-1] != 20 {
				t.Fatalf("List delayed layer reused stale paintStyle across localCallbackGen advance: calls=%v", calls)
			}
			var bgErr string
			h.do(func() {
				n := h.w.presented.byID.get(targetID)
				if n == nil || n.style.bg != RGB(0x202020) {
					bgErr = fmt.Sprintf("List delayed layer background = %+v, want %+v", n, RGB(0x202020))
				}
			})
			if bgErr != "" {
				t.Fatal(bgErr)
			}
		})

		assertLocalLayerCallback := func(
			t *testing.T,
			targetID string,
			lastVer *int,
			ver *Value[int],
			viewRenders *int,
			calls *[]int,
			buildRoot func() View,
			setup func(t *testing.T, h *Headless),
		) {
			t.Helper()
			h := NewHeadless(buildRoot(), HeadlessOptions{Width: 360, Height: 260, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if setup != nil {
				setup(t, h)
				noErrors(t, h)
			}
			rendersBefore := *viewRenders

			h.do(func() {
				if h.w.presented.byID.get(targetID) == nil {
					t.Errorf("missing target node %q", targetID)
					return
				}
				h.w.state(targetID).setHovered(true)
				h.w.markPaintState(targetID)
			})
			noErrors(t, h)
			if !h.w.verifyNotify && *viewRenders != rendersBefore {
				t.Fatalf("Observed host unexpectedly rerendered (%d -> %d)", rendersBefore, *viewRenders)
			}
			if len(*calls) == 0 || (*calls)[len(*calls)-1] != 20 {
				t.Fatalf("delayed layer reused stale paintStyle across localCallbackGen advance: calls=%v, lastVer=%d", *calls, *lastVer)
			}
			var bgErr string
			h.do(func() {
				n := h.w.presented.byID.get(targetID)
				if n == nil || n.style.bg != RGB(0x202020) {
					bgErr = fmt.Sprintf("delayed layer %q background = %+v, want %+v", targetID, n, RGB(0x202020))
				}
			})
			if bgErr != "" {
				t.Fatal(bgErr)
			}
		}

		makeMeasuredPop := func(id string, ver *Value[int], lastVer *int, calls *[]int) *DivElement {
			return Div().ID(id).Width(48).Height(24).Shrink(0).Background(RGB(0x223344)).
				HoverStyle(func(s *Style) {
					*calls = append(*calls, *lastVer)
					s.Width(96).Background(colorForVer(*lastVer))
				}).
				OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width == 96 && ver.value == 10 {
						ver.Set(20)
					}
				})
		}

		t.Run("ForEachUncachedDelayedLayer", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders, lastVer int
			pop := makeMeasuredPop("pop", &ver, &lastVer, &calls)
			m := Slice([]string{"r0"}, func(s string) string { return s })
			assertLocalLayerCallback(t, "root/anchor/panel/fe/r0/pop", &lastVer, &ver, &viewRenders, &calls,
				func() View {
					return &observedTestView{viewFunc: newView(func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							viewRenders++
						}
						return Div().ID("root").Column().AlignItems(Start).Child(
							Div().ID("anchor").Width(48).Height(24).Child(
								Anchored(Div().ID("panel").Column().AlignItems(Start).Child(
									ForEach(m, func(cx *Cx, _ string) Element {
										lastVer = ver.Get(cx)
										return Div().Row().AlignItems(Start).Child(pop)
									}).ID("fe"),
								)).Position(10, 10),
							),
						)
					})}
				}, nil)
		})

		t.Run("MemoUncachedDelayedLayer", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders, lastVer int
			pop := makeMeasuredPop("pop", &ver, &lastVer, &calls)
			assertLocalLayerCallback(t, "root/anchor/panel/pop", &lastVer, &ver, &viewRenders, &calls,
				func() View {
					return &observedTestView{viewFunc: newView(func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							viewRenders++
						}
						return Div().ID("root").Column().AlignItems(Start).Child(
							Div().ID("anchor").Width(48).Height(24).Child(
								Anchored(Div().ID("panel").Row().AlignItems(Start).Child(
									Memo("m", func(cx *Cx) Element {
										lastVer = ver.Get(cx)
										return pop
									}),
								)).Position(10, 10),
							),
						)
					})}
				}, nil)
		})

		for _, kind := range []string{"Combobox", "SearchField"} {
			t.Run(kind+"SuggestionContentDelayedLayer", func(t *testing.T) {
				var ver Value[int]
				ver.Set(10)
				var calls []int
				var viewRenders, lastVer int
				value := ""
				options := []string{"alpha", "beta"}
				pop := makeMeasuredPop("pop", &ver, &lastVer, &calls)
				content := func(cx *Cx, index int, _ OptionState) Element {
					if index == 0 {
						lastVer = ver.Get(cx)
						return Div().Row().AlignItems(Start).Child(pop)
					}
					return Text("beta")
				}
				assertLocalLayerCallback(t, "root/field/suggestions/0/pop", &lastVer, &ver, &viewRenders, &calls,
					func() View {
						return &observedTestView{viewFunc: newView(func(cx *Cx) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								viewRenders++
							}
							var field Element
							if kind == "SearchField" {
								field = SearchField("field", value).OnChange(func(cx *Cx, s string) { value = s; cx.Notify() }).
									Width(200).Suggestions(options).SuggestionContent(content)
							} else {
								field = Combobox("field", value, options).OnChange(func(cx *Cx, s string) { value = s; cx.Notify() }).
									Width(200).SuggestionContent(content)
							}
							return Div().ID("root").Column().AlignItems(Start).Child(field)
						})}
					},
					func(_ *testing.T, h *Headless) {
						h.Focus("root/field")
						h.Type("a")
					})
			})
		}

		t.Run("EditorCompletionRowDelayedLayer", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders, lastVer int
			q := "a"
			pop := makeMeasuredPop("pop", &ver, &lastVer, &calls)
			assertLocalLayerCallback(t, "root/ed/completions/0/pop", &lastVer, &ver, &viewRenders, &calls,
				func() View {
					return &observedTestView{viewFunc: newView(func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							viewRenders++
						}
						return Div().ID("root").Column().AlignItems(Start).Child(
							Editor("ed", q).OnChange(func(cx *Cx, s string) { q = s; cx.Notify() }).Width(240).
								Complete(func(_ *Cx, r *CompletionRequest) {
									r.Show([]Completion{{Label: "alpha", To: r.Caret}})
								}).
								CompletionRow(func(cx *Cx, _ Completion, _ bool) Element {
									lastVer = ver.Get(cx)
									return Div().Row().AlignItems(Start).Child(pop)
								}),
						)
					})}
				},
				func(_ *testing.T, h *Headless) {
					h.Click("root/ed")
				})
		})

		t.Run("EditorCompletionInfoDelayedLayer", func(t *testing.T) {
			var ver Value[int]
			ver.Set(10)
			var calls []int
			var viewRenders, lastVer int
			q := "a"
			pop := makeMeasuredPop("pop", &ver, &lastVer, &calls)
			assertLocalLayerCallback(t, "root/ed/completion-info/pop", &lastVer, &ver, &viewRenders, &calls,
				func() View {
					return &observedTestView{viewFunc: newView(func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							viewRenders++
						}
						return Div().ID("root").Column().AlignItems(Start).Child(
							SelectStrings("helper", []string{"x"}).SelectedKey("x").Width(120).ValueContent(func(cx *Cx, _ []string) Element {
								lastVer = ver.Get(cx)
								return Text("x")
							}),
							Editor("ed", q).OnChange(func(cx *Cx, s string) { q = s; cx.Notify() }).Width(240).
								Complete(func(_ *Cx, r *CompletionRequest) {
									r.Show([]Completion{{
										Label: "alpha",
										To:    r.Caret,
										Info:  func() Element { return Div().Row().AlignItems(Start).Child(pop) },
									}})
								}),
						)
					})}
				},
				func(t *testing.T, h *Headless) {
					h.Click("root/ed")
					var hasInfo bool
					h.do(func() {
						hasInfo = h.w.presented.byID.get("root/ed/completion-info/pop") != nil
					})
					if !hasInfo {
						h.Press("down")
					}
				})
		})
	})
}

func TestDiscreteInputFlushAfterProduceFrameFailure(t *testing.T) {
	t.Run("ProduceFrame_false_failure_repaired_by_OnError_flushes_on_next_discrete_input", func(t *testing.T) {
		var label Value[string]
		label.Set("init")
		var makeFail atomic.Bool
		var fixInOnError atomic.Bool

		v := newView(func(cx *Cx) Element {
			txt := label.Get(cx)
			if makeFail.Load() {
				return Div().ID("root").Column().Child(Div().ID("dup"), Div().ID("dup"))
			}
			return Div().ID("root").Column().Child(
				Text(txt).ID("lbl"),
				Button("btn", "Go").OnClick(func(*Cx) {
					makeFail.Store(true)
					label.Set("bad")
				}),
			)
		})
		h := headless(t, v)
		var appErrs []error
		h.app.OnError(func(err error) {
			appErrs = append(appErrs, err)
			if fixInOnError.Load() {
				makeFail.Store(false)
				label.Set("fixed")
			}
		})

		h.do(func() {
			w := h.w
			fixInOnError.Store(true)
			sendDiscreteClick(w, elementCenter(t, w, "root/btn"))
			gen0 := w.presented.gen
			if !w.needsFrame || !w.discreteInputPending {
				t.Fatalf("precondition failed: needs=%v pending=%v", w.needsFrame, w.discreteInputPending)
			}
			// Key2 triggers flushDiscreteInput -> produceFrame(false) -> fails -> OnError repairs & sets label="fixed".
			// Key2 is a noop key; next discrete Key3 MUST still flush the repaired dirty state.
			sendDiscreteKey(w, "f12", 0, false)
			if len(appErrs) != 1 || w.presented.gen != gen0 {
				t.Fatalf("unexpected state after failed produceFrame(false): errs=%v gen=%d->%d", appErrs, gen0, w.presented.gen)
			}
			if !w.needsFrame || !w.discreteInputPending {
				t.Fatalf("expected repaired dirty + discreteInputPending retained: needs=%v pending=%v", w.needsFrame, w.discreteInputPending)
			}
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen <= gen0 {
				t.Fatalf("next discrete key did not flush repaired state: gen %d->%d", gen0, w.presented.gen)
			}
			if n := w.presented.byID.get("root/lbl"); n == nil || n.text != "fixed" {
				t.Fatalf("expected fixed label after flush, got %+v", n)
			}
		})
	})

	t.Run("ProduceFrame_false_failure_without_dirty_clears_discretePending", func(t *testing.T) {
		makeFail := false
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().Child(discreteScrollBox())
			if makeFail {
				return col.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return col.Child(Button("fail", "Fail").OnClick(func(*Cx) { makeFail = true }))
		})
		h := headless(t, v)
		var appErrs []error
		h.app.OnError(func(err error) { appErrs = append(appErrs, err) })
		h.do(func() {
			w := h.w
			sendDiscreteClick(w, elementCenter(t, w, "root/fail"))
			gen0 := w.presented.gen
			sendDiscreteKey(w, "f12", 0, false) // flushes via produceFrame(false) and fails without re-dirty
			if len(appErrs) != 1 || w.needsFrame || w.discreteInputPending || w.presented.gen != gen0 {
				t.Fatalf("after failed flush: errs=%v needs=%v pending=%v gen=%d->%d",
					appErrs, w.needsFrame, w.discreteInputPending, gen0, w.presented.gen)
			}
			makeFail = false
			scPt := elementCenter(t, w, "root/sc")
			w.scrollEvent(platform.ScrollEvent{X: scPt.X, Y: scPt.Y, DY: 20})
			sendDiscreteKey(w, "f12", 0, false)
			if w.presented.gen != gen0 || !w.needsFrame || w.discreteInputPending {
				t.Fatalf("noop key flushed unrelated scroll after failed produceFrame(false): gen=%d->%d needs=%v pending=%v",
					gen0, w.presented.gen, w.needsFrame, w.discreteInputPending)
			}
		})
	})
}

func TestFullFrameAnimateLayoutAndPaintStyleDelayedCommitAndNoRestart(t *testing.T) {
	var tileW Value[float32]
	var tileCol Value[Color]
	tileW.Set(20)
	tileCol.Set(RGB(0x223344))
	failPaint := false
	showShared := false

	root := newView(func(cx *Cx) Element {
		col := Div().ID("root").Row().AlignItems(Start).Child(
			Div().ID("tile").
				Width(tileW.Get(cx)).Height(24).
				AnimateLayout().
				Transition(200*time.Millisecond).
				Background(RGB(0x111111)).
				PaintStyle(func(at FrameClock, s *Style) {
					s.Background(tileCol.Get(at))
				}),
			Canvas(func(*Painter) {
				if failPaint {
					panic("boom motion after stage")
				}
			}).Size(10),
		)
		if showShared {
			col.Child(Div().ID("shared-box").Width(16).Height(16).AnimateLayoutAs("shared-tile"))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Committed step 1: 20 -> 80 with active PaintStyle color transition + shared layout key.
	h.do(func() {
		showShared = true
		tileW.Set(80)
		tileCol.Set(RGB(0x446688))
		h.w.invalidate(root)
	})
	h.Settle()
	noErrors(t, h)

	var stPtr *elemState
	var animPtr80 *transitions
	var dst80, bgDst80 vec4
	h.do(func() {
		stPtr = h.w.states["root/tile"]
		if stPtr == nil || stPtr.anim == nil {
			t.Fatalf("expected transitions after AnimateLayout + PaintStyle commit, got %+v", stPtr)
		}
		if h.w.shared["shared-tile"] == nil {
			t.Fatal("expected shared-tile entry in w.shared after Step 1 commit")
		}
		animPtr80 = stPtr.anim
		dst80 = stPtr.anim.layout.to
		bgDst80 = stPtr.anim.bg.to
		if dst80[2] != 80 {
			t.Fatalf("committed layout dst width = %v, want 80 (must not be overwritten by PaintStyle)", dst80[2])
		}
		if bgDst80 != colorVec(RGB(0x446688)) {
			t.Fatalf("committed bg dst = %v, want %v (must not be overwritten by motionPass)", bgDst80, colorVec(RGB(0x446688)))
		}
	})

	// Failed candidate frame: 80 -> 140 + new color, drop shared-tile, set w.released, then Canvas panic.
	// Neither st.anim nor w.shared pruning nor w.released consumption may be committed.
	h.do(func() {
		showShared = false
		h.w.released = &releasedDrag{id: "root/tile", delta: Point{X: 10, Y: 5}}
		tileW.Set(140)
		tileCol.Set(RGB(0xaa2211))
		failPaint = true
		h.w.invalidate(root)
	})
	h.Settle()
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("expected Canvas panic on candidate 140")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	h.do(func() {
		if stPtr.anim != animPtr80 {
			t.Fatalf("failed full frame replaced st.anim pointer: %p -> %p", animPtr80, stPtr.anim)
		}
		if stPtr.anim.layout.to != dst80 || stPtr.anim.bg.to != bgDst80 {
			t.Fatalf("failed full frame corrupted st.anim channels: layout=%v (want %v) bg=%v (want %v)",
				stPtr.anim.layout.to, dst80, stPtr.anim.bg.to, bgDst80)
		}
		if h.w.shared["shared-tile"] == nil {
			t.Fatal("failed full frame pruned w.shared[\"shared-tile\"] prematurely")
		}
		if h.w.released == nil {
			t.Fatal("failed full frame consumed w.released prematurely")
		}
	})

	// Revert pending value targets back to 80 / 0x446688 and commit:
	// shared-tile must now be pruned, w.released consumed, and merged channels settle without restarting.
	h.do(func() {
		failPaint = false
		tileW.Set(80)
		tileCol.Set(RGB(0x446688))
		h.w.invalidate(root)
	})
	h.Settle()
	noErrors(t, h)
	h.do(func() {
		if h.w.shared["shared-tile"] != nil {
			t.Fatal("committed frame did not prune dropped w.shared[\"shared-tile\"]")
		}
		if h.w.released != nil {
			t.Fatal("committed frame did not consume w.released")
		}
	})
	for range 4 {
		h.Advance(100 * time.Millisecond)
		noErrors(t, h)
	}
	h.do(func() {
		if h.w.animating || (h.w.presented != nil && h.w.presented.animating) {
			t.Fatalf("merged AnimateLayout + PaintStyle kept animating after completion: w.animating=%v frame=%v layout.to=%v",
				h.w.animating, h.w.presented.animating, stPtr.anim.layout.to)
		}
	})
}

func TestInvalidateCanvasRepaintPreservesReturnedPaintIDs(t *testing.T) {
	var bFail Value[bool]
	var bCol Value[Color]
	bFail.Set(false)
	bCol.Set(RGB(0x334455))
	rootRenders := 0

	root := newView(func(cx *Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(
			Button("a", "A").Transition(0).HoverStyle(func(s *Style) {
				s.Background(RGB(0x11aa22))
			}),
			Div().ID("b").Width(30).Height(20).Background(RGB(0x111111)).
				PaintStyle(func(at FrameClock, s *Style) {
					if bFail.Get(at) {
						panic("boom paint B")
					}
					s.Background(bCol.Get(at))
				}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 160, verifyIncremental: false})
	defer h.Close()
	noErrors(t, h)
	renders0 := rootRenders

	var sawErr bool
	h.app.OnError(func(err error) {
		sawErr = true
		bFail.Set(false)
		bCol.Set(RGB(0x778899))
	})

	// Hover button A (queued into w.paintIDs with Transition(0), so not in styleWatch) while
	// node B's PaintStyle panics. On failure, A returns into w.paintIDs; OnError writes bFail/bCol
	// via invalidateCanvasRepaint() without touching root Render.
	h.do(func() {
		h.w.state("root/a").setHovered(true)
		h.w.markPaintState("root/a")
		bFail.Set(true)
	})
	h.Settle()
	if !sawErr {
		t.Fatal("expected OnError from PaintStyle B failure")
	}

	if !h.w.verifyNotify && rootRenders != renders0 {
		t.Fatalf("root View unexpectedly re-rendered (%d -> %d)", renders0, rootRenders)
	}
	var hasAHover, hasBCol bool
	h.do(func() {
		wantA := toSceneColor(RGB(0x11aa22), 1)
		wantB := toSceneColor(RGB(0x778899), 1)
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == wantA {
				hasAHover = true
			}
			if q.Fill == wantB {
				hasBCol = true
			}
		}
	})
	if !hasAHover {
		t.Fatal("node A lost returned paintIDs hover color after invalidateCanvasRepaint")
	}
	if !hasBCol {
		t.Fatal("node B did not paint repaired PaintStyle color RGB(0x778899)")
	}
}

func TestWithThemeForEachAfterFullBuildFailureAllowsRepaintVerify(t *testing.T) {
	m := NewModel(func(it string) string { return it }, "r0")
	var paintColor Value[Color]
	paintColor.Set(RGB(0x112233))
	var failCanvas atomic.Bool
	rootRenders := 0
	r0Builds := 0

	canvasView := newView(func(*Cx) Element {
		return Canvas(func(p *Painter) {
			if failCanvas.Load() {
				panic("boom once canvas full build")
			}
			p.FillRect(0, 0, 20, 20, paintColor.Get(p))
		}).ID("cv").Size(20)
	})
	root := newView(func(cx *Cx) Element {
		rootRenders++
		_ = cx.Theme()
		return Div().ID("root").Column().Child(
			WithTheme(DarkTheme(), func(cx *Cx) Element {
				return Div().ID("theme-wrap").Child(
					ForEach(m, func(cx *Cx, k string) Element {
						if k == "r0" && !cx.w.verifying() && !cx.w.rechecking {
							r0Builds++
						}
						return Text(fmt.Sprintf("%s-ok", k)).ID("lbl")
					}).ID("fe"),
				)
			}),
			Embed(canvasView),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	renders0 := rootRenders

	// Insert r1 incrementally so r0 stays reused and excluded from verifyBuild tape.
	r0BeforeInsert := r0Builds
	h.do(func() {
		m.Insert(1, "r1")
	})
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && r0Builds != r0BeforeInsert {
		t.Fatalf("r0 rebuilt during incremental insert (%d -> %d)", r0BeforeInsert, r0Builds)
	}

	var (
		slot                    *forEachSlot
		r0Comp                  Element
		r0CommittedOutput       uint64
		r0CommittedParentOutput uint64
		presentedBeforeFailures *frame
	)
	h.do(func() {
		for _, s := range h.w.forEaches {
			slot = s
		}
		if h.w.presented == nil || h.w.presented.verifyBuild == nil {
			t.Fatal("missing presented verifyBuild tape")
		}
		if _, present := h.w.presented.verifyBuild.calls["Component:root/theme-wrap/fe/r0"]; present {
			t.Fatal("expected reused r0 callback to be excluded from verifyBuild tape")
		}
		presentedBeforeFailures = h.w.presented
		row0 := slot.committedByKey["r0"]
		if row0 == nil {
			t.Fatal("missing committed r0 entry")
		}
		r0Comp = row0.comp
		r0CommittedOutput = row0.committedBuilt.output
		r0CommittedParentOutput = row0.committedBuilt.parentOutput
		if r0CommittedOutput == 0 || r0CommittedParentOutput != slot.committedBuilt.output {
			t.Fatalf("unexpected initial r0 outputs: out=%d parent=%d slotOut=%d",
				r0CommittedOutput, r0CommittedParentOutput, slot.committedBuilt.output)
		}
	})

	// Failure 1 + Failure 2: first failure drops e.build; second re-runs WithTheme closure and rolls back
	// conservative dirty state on ForEach/rows, activating repaintBlocked.
	failCanvas.Store(true)
	errCursor := 0
	for range 2 {
		h.do(func() { h.w.invalidate(canvasView) })
		h.Settle()
		errs := h.Errors()[errCursor:]
		if len(errs) != 1 || errs[0].Error() != "ui: panic while building frame: boom once canvas full build" {
			t.Fatalf("failure errors = %v, want exact single boom", errs)
		}
		errCursor += len(errs)
	}

	failCanvas.Store(false)
	var preErr string
	h.do(func() {
		if h.w.presented != presentedBeforeFailures {
			preErr = fmt.Sprintf("failures replaced presented frame: %p -> %p", presentedBeforeFailures, h.w.presented)
			return
		}
		e := h.w.views[root]
		if e == nil || e.build != nil {
			preErr = fmt.Sprintf("expected root e.build cleared on failed full build, got %v", e)
			return
		}
		r0Dirty := e.comps[r0Comp]
		if r0Dirty.output != r0CommittedOutput || r0Dirty.parentOutput != r0CommittedParentOutput || !r0Dirty.dirty {
			preErr = fmt.Sprintf("post-fail2 r0 state = %+v, want out=%d parent=%d dirty=true",
				r0Dirty, r0CommittedOutput, r0CommittedParentOutput)
			return
		}
		if !h.w.repaintBlocked || h.w.needsFrame {
			preErr = fmt.Sprintf("expected repaintBlocked=true needsFrame=false after fail2, got blocked=%v needs=%v",
				h.w.repaintBlocked, h.w.needsFrame)
		}
	})
	if preErr != "" {
		t.Fatal(preErr)
	}

	assertPaintQuad := func(wantColor Color, wantRepainted bool, wantPassBefore *uint64) {
		t.Helper()
		var checkErr string
		h.do(func() {
			if h.w.presented == nil || h.w.presented.repainted != wantRepainted {
				checkErr = fmt.Sprintf("repainted=%v, want %v",
					h.w.presented != nil && h.w.presented.repainted, wantRepainted)
				return
			}
			if wantPassBefore != nil && h.w.passSeq != *wantPassBefore {
				checkErr = fmt.Sprintf("unexpected pass advance: %d -> %d", *wantPassBefore, h.w.passSeq)
				return
			}
			want := toSceneColor(wantColor, 1)
			for _, q := range h.w.presented.scene.Quads {
				if q.Fill == want {
					return
				}
			}
			checkErr = fmt.Sprintf("scene missing Canvas quad fill %v", wantColor)
		})
		if checkErr != "" {
			t.Fatal(checkErr)
		}
	}

	// First PaintStyle Value update triggers automatic full convergence and clears repaintBlocked.
	h.do(func() { paintColor.Set(RGB(0x22cc44)) })
	h.Settle()
	if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
		t.Fatalf("unexpected errors on convergence: %v", newErrs)
	}
	assertPaintQuad(RGB(0x22cc44), false, nil)
	var postConvErr string
	h.do(func() {
		if h.w.repaintBlocked {
			postConvErr = "expected repaintBlocked=false after full convergence"
		}
	})
	if postConvErr != "" {
		t.Fatal(postConvErr)
	}

	// Subsequent PaintStyle Value updates stay on repaintFrame without advancing passSeq or re-rendering root.
	rendersBeforeRepaint := rootRenders
	var passBefore uint64
	h.do(func() { passBefore = h.w.passSeq })
	for _, col := range []Color{RGB(0x33aa55), RGB(0x448866)} {
		h.do(func() { paintColor.Set(col) })
		h.Settle()
		if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
			t.Fatalf("unexpected errors during repaint (%v): %v", col, newErrs)
		}
		if !h.w.verifyNotify && rootRenders != rendersBeforeRepaint {
			t.Fatalf("root View unexpectedly re-rendered (%d -> %d)", rendersBeforeRepaint, rootRenders)
		}
		assertPaintQuad(col, true, &passBefore)
	}
	if rootRenders < renders0 {
		t.Fatalf("invalid rootRenders=%d < %d", rootRenders, renders0)
	}

	// Following incremental Model mutations stay clean.
	h.do(func() { m.Insert(2, "r2") })
	h.Settle()
	if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
		t.Fatalf("unexpected errors on post-recovery insert: %v", newErrs)
	}
	if got := truthFindNode(h, "root/theme-wrap/fe/r2/lbl").text; got != "r2-ok" {
		t.Fatalf("post-recovery insert text = %q, want r2-ok", got)
	}
	h.do(func() { m.Set(0, "r0-next") })
	h.Settle()
	if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
		t.Fatalf("unexpected errors after subsequent r0 update: %v", newErrs)
	}
	if got := truthFindNode(h, "root/theme-wrap/fe/r0-next/lbl").text; got != "r0-next-ok" {
		t.Fatalf("post-recovery r0 update = %q, want r0-next-ok", got)
	}
}

type themeNestedPlainValueComp struct {
	ComponentBase
	val  *Value[string]
	ext  *string
	hits *int
}

func (c *themeNestedPlainValueComp) Build(cx *Cx) Element {
	*c.hits++
	return Text(c.val.Get(cx) + ":" + *c.ext).ID("plain-lbl")
}

type swapKeyedRowModel struct {
	ModelNotifier
	items []string
	vers  []uint64
}

func (m *swapKeyedRowModel) Len() int                  { return len(m.items) }
func (m *swapKeyedRowModel) Key(i int) string          { return m.items[i] }
func (m *swapKeyedRowModel) Item(i int) string         { return m.items[i] }
func (m *swapKeyedRowModel) rowVersionAt(i int) uint64 { return m.vers[i] }
func (m *swapKeyedRowModel) indexByRowKey(k string, hint int) int {
	if hint >= 0 && hint < len(m.items) && m.items[hint] == k {
		return hint
	}
	for i, it := range m.items {
		if it == k {
			return i
		}
	}
	return -1
}

type notifierProxyListModel struct {
	target ListModel[string]
}

func (p *notifierProxyListModel) Len() int          { return p.target.Len() }
func (p *notifierProxyListModel) Key(i int) string  { return p.target.Key(i) }
func (p *notifierProxyListModel) Item(i int) string { return p.target.Item(i) }
func (p *notifierProxyListModel) modelNotifier() *ModelNotifier {
	if om, ok := p.target.(observableListModel); ok {
		return om.modelNotifier()
	}
	return nil
}

func TestTruthIsolationRepaintVerifyRetryIsolation(t *testing.T) {
	t.Run("PlainForEachDoubleFailZeroUnchangedRowRebuildOnRecover", func(t *testing.T) {
		m := NewModel(func(it string) string { return it }, "r0")
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failCanvas atomic.Bool
		r0Builds := 0

		canvasView := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				if failCanvas.Load() {
					panic("boom plain foreach canvas")
				}
				p.FillRect(0, 0, 16, 16, paintColor.Get(p))
			}).ID("cv").Size(16)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, k string) Element {
					if k == "r0" && !cx.w.verifying() && !cx.w.rechecking {
						r0Builds++
					}
					return Text(k).ID("lbl")
				}).ID("fe"),
				Embed(canvasView),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Exclude r0 from verifyBuild tape.
		h.do(func() { m.Insert(1, "r1") })
		h.Settle()
		noErrors(t, h)
		r0Count0 := r0Builds
		errCursor := len(h.Errors())

		failCanvas.Store(true)
		for range 2 {
			h.do(func() { h.w.invalidate(canvasView) })
			h.Settle()
			newErrs := h.Errors()[errCursor:]
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom plain foreach canvas" {
				t.Fatalf("unexpected failure errors: %v", newErrs)
			}
			errCursor += len(newErrs)
		}
		if !h.w.verifyNotify && r0Builds != r0Count0 {
			t.Fatalf("plain ForEach double fail rebuilt r0 (%d -> %d)", r0Count0, r0Builds)
		}

		failCanvas.Store(false)
		h.do(func() {
			if !h.w.repaintBlocked {
				t.Fatal("expected repaintBlocked=true after staged ForEach double failure")
			}
			paintColor.Set(RGB(0x228833))
		})
		h.Settle()
		if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
			t.Fatalf("convergence after plain double fail errored: %v", newErrs)
		}
		h.do(func() {
			if h.w.presented.repainted || h.w.repaintBlocked {
				t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
					h.w.presented.repainted, h.w.repaintBlocked)
			}
		})
		if !h.w.verifyNotify && r0Builds != r0Count0 {
			t.Fatalf("convergence rebuilt unchanged KeyedModel row r0 (%d -> %d)", r0Count0, r0Builds)
		}

		// Subsequent paint-only update stays on repaintFrame with 0 row builds.
		h.do(func() { paintColor.Set(RGB(0x33aa44)) })
		h.Settle()
		if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
			t.Fatalf("post-convergence repaint errored: %v", newErrs)
		}
		h.do(func() {
			if !h.w.presented.repainted {
				t.Fatal("expected post-convergence paint-only update to take repaintFrame")
			}
		})
		if !h.w.verifyNotify && r0Builds != r0Count0 {
			t.Fatalf("post-convergence repaint rebuilt r0 (%d -> %d)", r0Count0, r0Builds)
		}
	})

	t.Run("WithThemeForEachNestedPlainValueComponentDoesNotMisuseCandidate", func(t *testing.T) {
		setupThemeNestedPlainDoubleFail := func(t *testing.T) (
			h *Headless,
			root View,
			paintColor *Value[Color],
			failCanvas *atomic.Bool,
			presented0 *frame,
			errCursor int,
		) {
			t.Helper()
			m := NewModel(func(it string) string { return it }, "r0")
			var paintCol Value[Color]
			var pv Value[string]
			pv.Set("INIT")
			paintCol.Set(RGB(0x112233))
			extText := "A"
			compHits := 0
			plainComp := &themeNestedPlainValueComp{val: &pv, ext: &extText, hits: &compHits}
			var failCv atomic.Bool

			canvasView := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					if failCv.Load() {
						panic("boom nested plain value")
					}
					p.FillRect(0, 0, 16, 16, paintCol.Get(p))
				}).ID("cv").Size(16)
			})
			rootView := newView(func(cx *Cx) Element {
				_ = cx.Theme()
				return Div().ID("root").Column().Child(
					WithTheme(DarkTheme(), func(*Cx) Element {
						return Div().ID("wrap").Child(
							ForEach(m, func(_ *Cx, k string) Element {
								if k == "r0" {
									return Div().ID("row-box").Child(plainComp)
								}
								return Text(k).ID("lbl")
							}).ID("fe"),
						)
					}),
					Embed(canvasView),
				)
			})

			hh := NewHeadless(rootView, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
			noErrors(t, hh)

			// Exclude r0 & plainComp from verifyBuild tape.
			hh.do(func() { m.Insert(1, "r1") })
			hh.Settle()
			noErrors(t, hh)
			if got := truthFindNode(hh, "root/wrap/fe/r0/row-box/plain-lbl").text; got != "INIT:A" {
				t.Fatalf("initial text = %q, want INIT:A", got)
			}
			var pres0 *frame
			hh.do(func() { pres0 = hh.w.presented })

			cursor := len(hh.Errors())
			failCv.Store(true)
			hh.do(func() {
				extText = "CAND"
				hh.w.invalidate(canvasView)
			})
			hh.Settle()
			newErrs := hh.Errors()[cursor:]
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom nested plain value" {
				t.Fatalf("expected failure 1 error, got %v", newErrs)
			}
			cursor += len(newErrs)

			// Failure 2: plainComp builds with candidate output "INIT:CAND" overwriting e.comps[plainComp]
			// under candidate row output, then panics; it lacks committedBuilt so must never get retry exemption.
			hh.do(func() {
				hh.w.invalidate(canvasView)
			})
			hh.Settle()
			newErrs = hh.Errors()[cursor:]
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom nested plain value" {
				t.Fatalf("expected failure 2 error, got %v", newErrs)
			}
			cursor += len(newErrs)
			var blocked bool
			hh.do(func() { blocked = hh.w.repaintBlocked })
			if !blocked {
				t.Fatal("expected repaintBlocked=true after candidate overwrite on plain Value component")
			}
			return hh, rootView, &paintCol, &failCv, pres0, cursor
		}

		t.Run("AutoConvergesViaBlockedRepaint", func(t *testing.T) {
			h, _, paintColor, failCanvas, _, errCursor := setupThemeNestedPlainDoubleFail(t)
			defer h.Close()

			// Natural paintColor update degrades via repaintBlocked to full build,
			// committing "INIT:CAND" cleanly with zero verification errors.
			failCanvas.Store(false)
			h.do(func() {
				paintColor.Set(RGB(0x44cc88))
			})
			h.Settle()
			if errs := h.Errors()[errCursor:]; len(errs) != 0 {
				t.Fatalf("unexpected errors on blocked auto-convergence: %v", errs)
			}
			var checkErr string
			h.do(func() {
				if h.w.presented.repainted {
					checkErr = "expected full build auto-convergence, got repainted=true"
				} else if h.w.repaintBlocked {
					checkErr = "expected repaintBlocked=false after successful full commit"
				}
			})
			if checkErr != "" {
				t.Fatal(checkErr)
			}
			if got := truthFindNode(h, "root/wrap/fe/r0/row-box/plain-lbl").text; got != "INIT:CAND" {
				t.Fatalf("auto-converged text = %q, want INIT:CAND", got)
			}
		})

		t.Run("VerifierRejectsBypassedRepaint", func(t *testing.T) {
			h, root, paintColor, failCanvas, presented0, errCursor := setupThemeNestedPlainDoubleFail(t)
			defer h.Close()

			// Whitebox bypass of repaintBlocked: verifier must still reject candidate "INIT:CAND"
			// and keep presented frame intact at "INIT:A".
			failCanvas.Store(false)
			h.do(func() {
				h.w.repaintBlocked = false
				paintColor.Set(RGB(0x44cc88))
			})
			h.Settle()
			repaintErrs := h.Errors()[errCursor:]
			if len(repaintErrs) == 0 || !strings.Contains(repaintErrs[0].Error(), "repaint full rebuild") {
				t.Fatalf("expected repaint verification rejection for overwritten plain Value component, got %v", repaintErrs)
			}
			errCursor += len(repaintErrs)
			h.do(func() {
				if h.w.presented != presented0 {
					t.Fatal("rejected repaint altered presented frame")
				}
			})
			if got := truthFindNode(h, "root/wrap/fe/r0/row-box/plain-lbl").text; got != "INIT:A" {
				t.Fatalf("presented frame leaked candidate text: %q", got)
			}

			// Clean full build commits latest valid state.
			h.do(func() { h.w.invalidate(root) })
			h.Settle()
			if recErrs := h.Errors()[errCursor:]; len(recErrs) != 0 {
				t.Fatalf("recovery error: %v", recErrs)
			}
			if got := truthFindNode(h, "root/wrap/fe/r0/row-box/plain-lbl").text; got != "INIT:CAND" {
				t.Fatalf("recovered text = %q, want INIT:CAND", got)
			}
		})
	})

	t.Run("NonValueViewExplicitInvalidateRejectsErroneousRepaint", func(t *testing.T) {
		runSubcase := func(t *testing.T, targetRenderInTape bool, useTryPaint bool) {
			extText := "old"
			var sibVal Value[int]
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))

			targetView := newView(func(*Cx) Element {
				return Text(extText).ID("tgt-txt")
			})
			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib-txt")
			})
			var extra Element
			if useTryPaint {
				extra = Div().ID("btn").Size(24).Background(RGB(0x333333)).HoverStyle(func(s *Style) { s.Background(RGB(0xaaaaaa)) })
			} else {
				canvasView := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16)
				})
				extra = Embed(canvasView)
			}
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("target-host").Child(Embed(targetView)),
					Embed(sibView),
					extra,
				)
			})

			h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			if !targetRenderInTape {
				// Re-build sibling incrementally so targetView is kept and omitted from verifyBuild.calls.
				h.do(func() { sibVal.Set(1) })
				h.Settle()
				noErrors(t, h)
			}

			var errMsg string
			h.do(func() {
				_, inTape := h.w.presented.verifyBuild.calls["Render:root/target-host"]
				if inTape != targetRenderInTape {
					errMsg = fmt.Sprintf("precondition tape Render presence=%v, want %v", inTape, targetRenderInTape)
					return
				}
				if useTryPaint && h.w.presented.colorUnsafe {
					errMsg = "expected !colorUnsafe for tryPaintFrame fixture"
				}
			})
			if errMsg != "" {
				t.Fatal(errMsg)
			}

			// Mutate external non-Value state, explicitly invalidate targetView, and simulate
			// erroneous repaint admission via the selected channel.
			errCursor := len(h.Errors())
			var presentedBefore *frame
			h.do(func() {
				presentedBefore = h.w.presented
				extText = "new-unrendered"
				h.w.invalidate(targetView)
				if useTryPaint {
					h.w.state("root/btn").setHovered(true)
					h.w.paintIDs = map[string]bool{"root/btn": true}
					h.w.paintOnly = true
					h.w.repaint = false
				} else {
					paintColor.Set(RGB(0x445566))
					h.w.values.repaint = true
					h.w.paintOnly = false
					h.w.repaint = true
				}
				h.w.needsFrame = true
				h.w.produceFrame(true)
			})
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "repaint full rebuild") ||
				!strings.Contains(errs[0].Error(), "repaint skipped invalidated view") {
				t.Fatalf("expected reference oracle to reject dirty non-Value view (tryPaint=%v, inTape=%v), got %v",
					useTryPaint, targetRenderInTape, errs)
			}
			var presentedErr string
			h.do(func() {
				if h.w.presented != presentedBefore {
					presentedErr = "erroneous repaint replaced presented frame"
				}
			})
			if presentedErr != "" {
				t.Fatal(presentedErr)
			}
			if got := truthFindNode(h, "root/target-host/tgt-txt").text; got != "old" {
				t.Fatalf("erroneous repaint leaked updated text %q", got)
			}
		}

		t.Run("TryPaintFrame_NoTargetRenderInVerifyTape", func(t *testing.T) { runSubcase(t, false, true) })
		t.Run("TryPaintFrame_TargetRenderPresentInVerifyTape", func(t *testing.T) { runSubcase(t, true, true) })
		t.Run("RepaintFrame_NoTargetRenderInVerifyTape", func(t *testing.T) { runSubcase(t, false, false) })
		t.Run("RepaintFrame_TargetRenderPresentInVerifyTape", func(t *testing.T) { runSubcase(t, true, false) })
	})

	t.Run("UnnotifiedValueVersionBumpReportsObsoleteValueVersion", func(t *testing.T) {
		var txt Value[string]
		txt.Set("v0")
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Text(txt.Get(cx)).ID("lbl"),
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 16, 16, paintColor.Get(p))
				}).ID("cv").Size(16),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		errCursor := len(h.Errors())
		h.do(func() {
			// Bypass invalidation: directly mutate underlying value + bump version.
			txt.value = "sneaky"
			txt.source.version++
			paintColor.Set(RGB(0x445566))
		})
		h.Settle()
		errs := h.Errors()[errCursor:]
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "obsolete Value version") {
			t.Fatalf("expected obsolete Value version error, got %v", errs)
		}
	})

	t.Run("UnnotifiedModelNotifierKeysRowVersionRejectedOnRepaint", func(t *testing.T) {
		t.Run("UnnotifiedNotifierSwitch", func(t *testing.T) {
			mA := NewModel(func(it string) string { return it }, "r0")
			mB := NewModel(func(it string) string { return it }, "r0")
			proxy := &notifierProxyListModel{target: mA}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))

			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[string](proxy, func(_ *Cx, k string) Element {
						return Text(k).ID("lbl")
					}).ID("fe"),
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			errCursor := len(h.Errors())
			h.do(func() {
				proxy.target = mB
				paintColor.Set(RGB(0x334455))
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
				t.Fatalf("expected unnotified notifier switch on repaint to be rejected, got %v", errs)
			}
		})

		t.Run("UnnotifiedKeyOrderChange", func(t *testing.T) {
			km := &swapKeyedRowModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[string](km, func(_ *Cx, k string) Element {
						return Text(k).ID("lbl")
					}).ID("fe"),
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			errCursor := len(h.Errors())
			h.do(func() {
				km.items[0], km.items[1] = km.items[1], km.items[0]
				paintColor.Set(RGB(0x334455))
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
				t.Fatalf("expected unnotified key swap on repaint to be rejected, got %v", errs)
			}
		})

		t.Run("UnnotifiedRowVersionChange", func(t *testing.T) {
			km := &swapKeyedRowModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[string](km, func(_ *Cx, k string) Element {
						return Text(k).ID("lbl")
					}).ID("fe"),
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			errCursor := len(h.Errors())
			h.do(func() {
				km.vers[0]++
				paintColor.Set(RGB(0x334455))
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
				t.Fatalf("expected unnotified rowVersion bump on repaint to be rejected, got %v", errs)
			}
		})

		t.Run("NilRowsUnnotifiedSwapOnRepaint", func(t *testing.T) {
			km := &swapKeyedRowModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[string](km, func(*Cx, string) Element { return nil }).ID("fe"),
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			errCursor := len(h.Errors())
			h.do(func() {
				km.items[0], km.items[1] = km.items[1], km.items[0]
				paintColor.Set(RGB(0x334455))
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
				t.Fatalf("expected nil-row unnotified swap on repaint to be rejected, got %v", errs)
			}
		})

		t.Run("NilRowsUnnotifiedRemoveOnRepaint", func(t *testing.T) {
			km := &swapKeyedRowModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[string](km, func(*Cx, string) Element { return nil }).ID("fe"),
					Canvas(func(p *Painter) {
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			errCursor := len(h.Errors())
			h.do(func() {
				km.items = km.items[:1]
				paintColor.Set(RGB(0x334455))
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
				t.Fatalf("expected nil-row unnotified remove on repaint to be rejected, got %v", errs)
			}
		})

		t.Run("NilRowsUnnotifiedMutationDuringFullBuild", func(t *testing.T) {
			for _, op := range []string{"swap", "remove"} {
				t.Run(op, func(t *testing.T) {
					km := &swapKeyedRowModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
					var sibVal Value[int]
					sibVal.Set(0)
					sibView := newView(func(cx *Cx) Element {
						return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
					})
					feView := newView(func(*Cx) Element {
						return Div().ID("fe-host").Child(
							ForEach[string](km, func(*Cx, string) Element { return nil }).ID("fe"),
						)
					})
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(Embed(sibView), Embed(feView))
					})
					h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
					defer h.Close()
					noErrors(t, h)

					errCursor := len(h.Errors())
					h.do(func() {
						if op == "swap" {
							km.items[0], km.items[1] = km.items[1], km.items[0]
						} else {
							km.items = km.items[:1]
						}
						sibVal.Set(1)
					})
					h.Settle()
					errs := h.Errors()[errCursor:]
					if len(errs) == 0 || !strings.Contains(errs[0].Error(), "incremental verification") {
						t.Fatalf("expected nil-row unnotified %s during incremental build to be rejected, got %v", op, errs)
					}
				})
			}
		})

		t.Run("NilRowsNotifiedSwapSucceeds", func(t *testing.T) {
			m := NewModel(func(it string) string { return it }, "k0", "k1")
			var sibVal Value[int]
			sibVal.Set(0)
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Text(fmt.Sprint(sibVal.Get(cx))).ID("sib"),
					ForEach(m, func(*Cx, string) Element { return nil }).ID("fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			h.do(func() { m.Swap(0, 1) })
			h.Settle()
			noErrors(t, h)

			h.do(func() { sibVal.Set(1) })
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/sib").text; got != "1" {
				t.Fatalf("sib text = %q, want 1", got)
			}
		})
	})

	t.Run("AnomalousForEachFullRebuildDetected", func(t *testing.T) {
		m := NewModel(func(it string) string { return it }, "r0", "r1")
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(_ *Cx, k string) Element {
					return Text(k).ID("lbl")
				}).ID("fe"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		errCursor := len(h.Errors())
		h.do(func() {
			for _, s := range h.w.forEaches {
				s.committedLocalGen = 99
			}
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		errs := h.Errors()[errCursor:]
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "ran full row rebuild while enclosing closure output was unchanged") {
			t.Fatalf("expected forEachFull anomaly error, got %v", errs)
		}
	})
}

func TestTruthIsolationHotStructSizesZeroBloat(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("64-bit non-metrics struct layout check")
	}
	checks := []struct {
		name     string
		got      uintptr
		baseline uintptr
	}{
		{"Style", unsafe.Sizeof(Style{}), 312},
		{"node", unsafe.Sizeof(node{}), 232},
		{"nodeBuild", unsafe.Sizeof(nodeBuild{}), 872},
		{"DivElement", unsafe.Sizeof(DivElement{}), 992},
		{"TextElement", unsafe.Sizeof(TextElement{}), 600},
		{"IconElement", unsafe.Sizeof(IconElement{}), 568},
		{"elemState", unsafe.Sizeof(elemState{}), 160},
		{"viewBuildCache", unsafe.Sizeof(viewBuildCache{}), 592},
		{"viewEntry", unsafe.Sizeof(viewEntry{}), 128},
		{"builtComponent", unsafe.Sizeof(builtComponent{}), 96},
		{"forEachRowEntry", unsafe.Sizeof(forEachRowEntry{}), 232},
		{"forEachSlot", unsafe.Sizeof(forEachSlot{}), 600},
		{"skipSlot", unsafe.Sizeof(skipSlot{}), 440},
		// builder embeds two scene.Pos values for dragGhost (+8 B each for gradMasks).
		{"builder", unsafe.Sizeof(builder{}), 1600},
		{"deferredLayer", unsafe.Sizeof(deferredLayer{}), 160},
	}
	for _, c := range checks {
		if c.got > c.baseline {
			t.Fatalf("unsafe.Sizeof(%s{}) = %d > baseline %d (+%d B bloat)", c.name, c.got, c.baseline, c.got-c.baseline)
		}
	}

	t.Logf("hot structs (B): Style=%d node=%d nodeBuild=%d Div=%d Text=%d Icon=%d elemState=%d viewBuildCache=%d viewEntry=%d builtComponent=%d windowRuntime=%d forEachRowEntry=%d forEachSlot=%d skipSlot=%d builder=%d deferredLayer=%d",
		unsafe.Sizeof(Style{}), unsafe.Sizeof(node{}), unsafe.Sizeof(nodeBuild{}),
		unsafe.Sizeof(DivElement{}), unsafe.Sizeof(TextElement{}), unsafe.Sizeof(IconElement{}),
		unsafe.Sizeof(elemState{}), unsafe.Sizeof(viewBuildCache{}), unsafe.Sizeof(viewEntry{}),
		unsafe.Sizeof(builtComponent{}), unsafe.Sizeof(windowRuntime{}), unsafe.Sizeof(forEachRowEntry{}),
		unsafe.Sizeof(forEachSlot{}), unsafe.Sizeof(skipSlot{}),
		unsafe.Sizeof(builder{}), unsafe.Sizeof(deferredLayer{}))
}

func TestTruthIsolationRepaintBlockProductionSchedulingRegressions(t *testing.T) {
	modes := []struct {
		name   string
		verify bool
	}{
		{"prod", false},
		{"verify", true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if !mode.verify {
				t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
			}

			t.Run("NotifyViewRenderPanicThenPaintValueAutoRebuilds", func(t *testing.T) {
				plat := &pcTestPlatform{}
				a := newApp(plat, pcTestFonts(t))
				a.SetQuitOnLastWindowClosed(false)
				var errs []error
				a.OnError(func(err error) { errs = append(errs, err) })

				extText := "v1"
				failRender := false
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				targetView := newView(func(cx *Cx) Element {
					if failRender {
						panic("boom render panic")
					}
					return Text(extText).ID("tgt")
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Child(
						Div().ID("paint-box").Size(24).PaintStyle(func(at FrameClock, s *Style) {
							s.Background(paintColor.Get(at))
						}),
						Embed(targetView),
					)
				})
				win := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, root)
				win.rt.verifyIncremental = mode.verify
				defer a.shutdown()
				pw := plat.windows[len(plat.windows)-1]

				pw.handler.Frame(platform.FrameInfo{})
				if len(errs) != 0 {
					t.Fatalf("unexpected initial errors: %v", errs)
				}
				if got := win.rt.presented.byID.get("root/tgt").text; got != "v1" {
					t.Fatalf("initial text = %q, want v1", got)
				}

				// NotifyView + Render panic on frame 2 -> targetView stays dirty and repaintBlocked=true.
				extText = "v2"
				failRender = true
				win.rt.invalidate(targetView)
				pw.handler.Frame(platform.FrameInfo{})
				if len(errs) != 1 {
					t.Fatalf("expected 1 render panic error, got %v", errs)
				}
				if !win.rt.repaintBlocked || !win.rt.views[targetView].dirty {
					t.Fatalf("expected repaintBlocked=true targetView.dirty=true, got blocked=%v dirty=%v",
						win.rt.repaintBlocked, win.rt.views[targetView].dirty)
				}
				if got := win.rt.presented.byID.get("root/tgt").text; got != "v1" {
					t.Fatalf("failed render altered presented text: %q", got)
				}

				// Disarm panic and perform pure PaintStyle Value update -> automatic full build recovers targetView.
				failRender = false
				paintColor.Set(RGB(0x2266aa))
				pw.handler.Frame(platform.FrameInfo{})
				if len(errs) != 1 {
					t.Fatalf("unexpected errors on recovery frame: %v", errs)
				}
				if win.rt.presented.repainted {
					t.Fatal("expected full build convergence, got repainted=true")
				}
				if win.rt.repaintBlocked {
					t.Fatal("expected repaintBlocked cleared after full build commit")
				}
				if got := win.rt.presented.byID.get("root/tgt").text; got != "v2" {
					t.Fatalf("recovered text = %q, want v2", got)
				}
			})

			t.Run("DirtyViewAFailsBeforeDirtyViewBNextNaturalFrameRebuildsB", func(t *testing.T) {
				extB := "b1"
				failA := false
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				viewB := newView(func(cx *Cx) Element {
					return Text(extB).ID("b-lbl")
				})
				viewA := newView(func(cx *Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom viewA build before B")
						}
						return Div().ID("a-ok").Size(10)
					}}
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Child(
						Button("trigger", "Trigger").OnClick(func(cx *Cx) {
							extB = "b2"
							failA = true
							cx.NotifyView(viewB)
							cx.NotifyView(viewA)
						}),
						Div().ID("paint-box").Size(24).PaintStyle(func(at FrameClock, s *Style) {
							s.Background(paintColor.Get(at))
						}),
						Embed(viewA),
						Embed(viewB),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				if err := h.Click("root/trigger"); err != nil {
					t.Fatal(err)
				}
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 failure from viewA, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				var postErr string
				h.do(func() {
					if !h.w.repaintBlocked {
						postErr = "expected repaintBlocked=true when dirty viewB went unvisited"
					} else if !h.w.views[viewB].dirty {
						postErr = "expected viewB.dirty=true preserved across viewA failure"
					} else if h.w.needsFrame {
						postErr = "expected idle needsFrame=false after Build panic"
					}
				})
				if postErr != "" {
					t.Fatal(postErr)
				}

				failA = false
				h.do(func() { paintColor.Set(RGB(0x11aa44)) })
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("unexpected recovery errors: %v", newErrs)
				}
				var checkErr string
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						checkErr = fmt.Sprintf("expected full convergence reset block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if checkErr != "" {
					t.Fatal(checkErr)
				}
				if got := truthFindNode(h, "root/b-lbl").text; got != "b2" {
					t.Fatalf("viewB text = %q, want b2", got)
				}
			})

			t.Run("OrdinaryValueComponentInvalidatedBeforeFailureAutoRebuilds", func(t *testing.T) {
				var compVal Value[string]
				compVal.Set("c1")
				extText := "init"
				compHits := 0
				plainComp := &themeNestedPlainValueComp{val: &compVal, ext: &extText, hits: &compHits}
				failA := false
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				viewA := newView(func(cx *Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom viewA nested plain build")
						}
						return Div().ID("a-ok").Size(10)
					}}
				})
				compHost := newView(func(cx *Cx) Element {
					return Div().ID("comp-host").Child(plainComp)
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Child(
						Button("trigger", "Trigger").OnClick(func(cx *Cx) {
							failA = true
							compVal.Set("c2")
							cx.NotifyView(viewA)
						}),
						Div().ID("paint-box").Size(24).PaintStyle(func(at FrameClock, s *Style) {
							s.Background(paintColor.Get(at))
						}),
						Embed(viewA),
						Embed(compHost),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				if err := h.Click("root/trigger"); err != nil {
					t.Fatal(err)
				}
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 failure from viewA, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				var postErr string
				h.do(func() {
					hc := h.w.views[compHost]
					r := hc.comps[plainComp]
					if !h.w.repaintBlocked || !r.dirty || !hc.committed {
						postErr = fmt.Sprintf("expected blocked dirty committed component: blocked=%v r=%+v", h.w.repaintBlocked, r)
					}
				})
				if postErr != "" {
					t.Fatal(postErr)
				}
				if got := truthFindNode(h, "root/comp-host/plain-lbl").text; got != "c1:init" {
					t.Fatalf("failed frame leaked component text: %q", got)
				}

				failA = false
				h.do(func() { paintColor.Set(RGB(0x3377bb)) })
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("unexpected recovery error: %v", newErrs)
				}
				var convErr string
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						convErr = fmt.Sprintf("expected full build reset block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if convErr != "" {
					t.Fatal(convErr)
				}
				if got := truthFindNode(h, "root/comp-host/plain-lbl").text; got != "c2:init" {
					t.Fatalf("rebuilt component text = %q, want c2:init", got)
				}
			})

			t.Run("HoverAnimationTickDelayWakeCannotBypassRepaintBlocked", func(t *testing.T) {
				for _, source := range []string{"hover", "animation_tick", "delay_wake"} {
					t.Run(source, func(t *testing.T) {
						extB := "before"
						failA := false
						var animCol Value[Color]
						var delayCol Value[Color]
						animCol.Set(RGB(0x111111))
						delayCol.Set(RGB(0x111111))

						viewA := newView(func(cx *Cx) Element {
							return &boundaryCallback{build: func(*Cx) Element {
								if failA {
									panic("boom inner row build")
								}
								return Div().ID("a-ok").Size(10)
							}}
						})
						viewB := newView(func(cx *Cx) Element {
							return Text(extB).ID("b-lbl")
						})
						root := newView(func(cx *Cx) Element {
							return Div().ID("root").Column().Child(
								Div().ID("hover-box").Size(28).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
									s.Background(RGB(0x999999))
								}),
								Div().ID("anim-box").Size(20).Background(animCol.Get(cx)).Transition(200*time.Millisecond),
								Div().ID("delay-box").Size(20).Background(delayCol.Get(cx)).Transition(100*time.Millisecond).Delay(100*time.Millisecond),
								Button("arm", "Arm").OnClick(func(cx *Cx) {
									extB = "after-" + source
									failA = true
									cx.NotifyView(viewB)
									cx.NotifyView(viewA)
								}),
								Embed(viewA),
								Embed(viewB),
							)
						})

						h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 240, ManualClock: true, verifyIncremental: mode.verify})
						defer h.Close()
						noErrors(t, h)

						switch source {
						case "animation_tick":
							h.do(func() { animCol.Set(RGB(0x22cc44)) })
							h.Settle()
							noErrors(t, h)
						case "delay_wake":
							h.do(func() { delayCol.Set(RGB(0x2288ff)) })
							h.Settle()
							noErrors(t, h)
						}

						errCursor := len(h.Errors())
						if err := h.Click("root/arm"); err != nil {
							t.Fatal(err)
						}
						h.Settle()
						if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
							t.Fatalf("expected 1 armed failure, got %v", newErrs)
						}
						errCursor = len(h.Errors())
						var blocked bool
						h.do(func() { blocked = h.w.repaintBlocked })
						if !blocked {
							t.Fatal("expected repaintBlocked=true")
						}
						if got := truthFindNode(h, "root/b-lbl").text; got != "before" {
							t.Fatalf("expected stale presented text before trigger, got %q", got)
						}

						failA = false
						switch source {
						case "hover":
							if err := h.Hover("root/hover-box"); err != nil {
								t.Fatal(err)
							}
						case "animation_tick":
							h.Advance(16 * time.Millisecond)
						case "delay_wake":
							h.Advance(120 * time.Millisecond)
						}
						h.Settle()
						if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
							t.Fatalf("trigger %s errored: %v", source, newErrs)
						}
						var resErr string
						h.do(func() {
							if h.w.presented.repainted || h.w.repaintBlocked {
								resErr = fmt.Sprintf("source %s bypassed block or retained flag: repainted=%v blocked=%v",
									source, h.w.presented.repainted, h.w.repaintBlocked)
							}
						})
						if resErr != "" {
							t.Fatal(resErr)
						}
						if got := truthFindNode(h, "root/b-lbl").text; got != "after-"+source {
							t.Fatalf("after %s trigger text = %q, want after-%s", source, got, source)
						}
					})
				}
			})

			t.Run("ConsecutiveFailuresNeverSelfScheduleAndBlockPersistsUntilFullCommit", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0")
				failStyle := false
				builds := 0
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				faultView := newView(func(cx *Cx) Element {
					return Div().ID("fault-style").Size(16).PaintStyle(func(_ FrameClock, _ *Style) {
						if failStyle {
							panic("boom paint style")
						}
					})
				})
				root := newView(func(cx *Cx) Element {
					if !cx.w.verifying() && !cx.w.rechecking {
						builds++
					}
					return Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0xcccccc))
						}),
						Div().ID("paint-box").Size(24).PaintStyle(func(at FrameClock, s *Style) {
							s.Background(paintColor.Get(at))
						}),
						ForEach(m, func(_ *Cx, k string) Element {
							return Text(k).ID("lbl")
						}).ID("fe"),
						Embed(faultView),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				failStyle = true
				h.do(func() {
					m.Insert(0, "ins1")
					h.w.invalidate(faultView)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 failure, got %v", newErrs)
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				errCursor = 0

				buildsAfterF1 := builds
				var f1Err string
				h.do(func() {
					if !h.w.repaintBlocked || h.w.needsFrame {
						f1Err = fmt.Sprintf("after fail1 expected blocked=true needsFrame=false, got blocked=%v needs=%v",
							h.w.repaintBlocked, h.w.needsFrame)
					}
				})
				if f1Err != "" {
					t.Fatal(f1Err)
				}
				h.Settle()
				if builds != buildsAfterF1 {
					t.Fatalf("unexpected self-scheduled builds after failure: %d -> %d", buildsAfterF1, builds)
				}

				// Consecutive failure keeps repaintBlocked=true and still schedules no extra idle frames.
				h.do(func() {
					m.Insert(0, "ins2")
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 error on fail2, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				h.do(func() {
					if !h.w.repaintBlocked || h.w.needsFrame {
						f1Err = fmt.Sprintf("after fail2 expected blocked=true needsFrame=false, got blocked=%v needs=%v",
							h.w.repaintBlocked, h.w.needsFrame)
					}
				})
				if f1Err != "" {
					t.Fatal(f1Err)
				}

				// Clear fault and commit via natural paintColor update -> full commit clears repaintBlocked.
				failStyle = false
				h.do(func() { paintColor.Set(RGB(0x558899)) })
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("unexpected recovery error: %v", newErrs)
				}
				var recErr string
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						recErr = fmt.Sprintf("expected full build commit reset block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if recErr != "" {
					t.Fatal(recErr)
				}

				// Subsequent hover must take normal repaint cleanly.
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				assertStateRepaint(t, h, true)
			})

			t.Run("CandidateOrphanViewAndUnmountedViewDirtyNeverBlockRepaint", func(t *testing.T) {
				showChild := false
				failStyle := false
				var orphanVal Value[string]
				orphanVal.Set("o0")
				var mountedVal Value[string]
				mountedVal.Set("m0")

				orphanView := newView(func(cx *Cx) Element {
					return Text(orphanVal.Get(cx)).ID("orphan-txt")
				})
				mountedView := newView(func(cx *Cx) Element {
					return Text(mountedVal.Get(cx)).ID("mounted-txt")
				})
				faultView := newView(func(cx *Cx) Element {
					return Div().ID("fault-style").Size(16).PaintStyle(func(_ FrameClock, _ *Style) {
						if failStyle {
							panic("boom transition paint style")
						}
					})
				})
				var showMounted bool
				root := newView(func(cx *Cx) Element {
					col := Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0xaaaaaa))
						}),
					)
					if showChild {
						col.Child(Embed(orphanView))
					}
					if showMounted {
						col.Child(Embed(mountedView))
					}
					col.Child(Embed(faultView))
					return col
				})

				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				// A) Candidate orphan view rendered directly on root candidate and marked dirty via
				// valueRender rollback must never set repaintBlocked (independent of Memo/ForEach).
				errCursor := len(h.Errors())
				h.do(func() {
					showChild = true
					failStyle = true
					h.w.invalidate(root)
					h.w.invalidate(faultView)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 orphan failure, got %v", newErrs)
				}
				showChild = false
				failStyle = false
				var aErr string
				h.do(func() {
					e := h.w.views[orphanView]
					if e == nil || e.committed || !e.dirty {
						aErr = fmt.Sprintf("expected uncommitted dirty orphanView, got %+v", e)
					} else if h.w.repaintBlocked {
						aErr = "uncommitted orphan candidate view triggered false repaintBlocked"
					}
				})
				if aErr != "" {
					t.Fatal(aErr)
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				errCursor = 0
				if !mode.verify {
					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					assertStateRepaint(t, h, true)
					h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 200, Y: 150}) })
					h.Settle()
					noErrors(t, h)
				} else {
					h.do(func() { h.w.invalidate(root) })
					h.Settle()
					noErrors(t, h)
				}

				// B) Mount and commit mountedView, unmount it cleanly, mutate its old Value & fail sibling -> must not block repaint.
				h.do(func() {
					showMounted = true
					h.w.invalidate(root)
				})
				h.Settle()
				noErrors(t, h)
				h.do(func() {
					showMounted = false
					h.w.invalidate(root)
				})
				h.Settle()
				noErrors(t, h)

				h.do(func() {
					mountedVal.Set("after-unmount")
					h.w.invalidate(mountedView)
					failStyle = true
					h.w.invalidate(faultView)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 unmount sibling failure, got %v", newErrs)
				}
				failStyle = false
				var bErr string
				h.do(func() {
					if h.w.repaintBlocked {
						bErr = "unmounted view triggered false repaintBlocked"
					}
				})
				if bErr != "" {
					t.Fatal(bErr)
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				assertStateRepaint(t, h, true)
			})

			t.Run("ForEachUnvisitedPreExistingDirtyRowAcrossEarlierFailure", func(t *testing.T) {
				var rowVal Value[string]
				rowVal.Set("v0")
				m := NewModel(func(it string) string { return it }, "r0", "r1")
				var r0Builds, r1Builds int
				failA := false

				viewA := newView(func(*Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom viewA convergence")
						}
						return Div().ID("a-ok").Size(10)
					}}
				})
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0x88ccaa))
						}),
						Embed(viewA),
						ForEach(m, func(cx *Cx, k string) Element {
							if k == "r0" {
								if !cx.w.verifying() && !cx.w.rechecking {
									r0Builds++
								}
								return Text(rowVal.Get(cx)).ID("lbl")
							}
							if !cx.w.verifying() && !cx.w.rechecking {
								r1Builds++
							}
							return Text(k).ID("lbl")
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				h.do(func() {
					rowVal.Set("v0-dirty")
					failA = true
					h.w.invalidate(viewA)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 viewA panic, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				var preErr string
				h.do(func() {
					if !h.w.repaintBlocked || h.w.needsFrame {
						preErr = fmt.Sprintf("expected blocked=true needsFrame=false, got %v/%v",
							h.w.repaintBlocked, h.w.needsFrame)
					}
				})
				if preErr != "" {
					t.Fatal(preErr)
				}

				failA = false
				r1Before := r1Builds
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				if errs := h.Errors()[errCursor:]; len(errs) != 0 {
					t.Fatalf("convergence errored: %v", errs)
				}
				var convErr string
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						convErr = fmt.Sprintf("expected full convergence clear block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if convErr != "" {
					t.Fatal(convErr)
				}
				if got := truthFindNode(h, "root/fe/r0/lbl").text; got != "v0-dirty" {
					t.Fatalf("r0 text = %q, want v0-dirty", got)
				}
				if !h.w.verifyNotify && r1Builds != r1Before {
					t.Fatalf("unchanged sibling r1 rebuilt during convergence: %d -> %d", r1Before, r1Builds)
				}
			})

			t.Run("ForEachEmptyToNonEmptyAndDisjointSourceSwitchRollback", func(t *testing.T) {
				t.Run("EmptyToNonEmpty", func(t *testing.T) {
					m := NewModel(func(it string) string { return it })
					failStyle := false
					faultView := newView(func(*Cx) Element {
						return Div().ID("fault-style").Size(12).PaintStyle(func(_ FrameClock, _ *Style) {
							if failStyle {
								panic("boom empty foreach style")
							}
						})
					})
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0xaaaaaa))
							}),
							ForEach(m, func(_ *Cx, k string) Element {
								return Text(k).ID("lbl")
							}).ID("fe"),
							Embed(faultView),
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					errCursor := len(h.Errors())
					failStyle = true
					h.do(func() {
						m.Insert(0, "k1")
						h.w.invalidate(faultView)
					})
					h.Settle()
					if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
						t.Fatalf("expected 1 failure, got %v", newErrs)
					}
					errCursor = len(h.Errors())
					var blocked bool
					h.do(func() { blocked = h.w.repaintBlocked })
					if !blocked {
						t.Fatal("expected repaintBlocked=true on empty->non-empty rollback")
					}
					if truthFindNode(h, "root/fe/k1/lbl") != nil {
						t.Fatal("failed empty->non-empty splice leaked row k1")
					}

					failStyle = false
					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
						t.Fatalf("convergence errored: %v", newErrs)
					}
					h.do(func() {
						if h.w.presented.repainted || h.w.repaintBlocked {
							t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
								h.w.presented.repainted, h.w.repaintBlocked)
						}
					})
					if got := truthFindNode(h, "root/fe/k1/lbl").text; got != "k1" {
						t.Fatalf("recovered row k1 = %q, want k1", got)
					}
				})

				t.Run("DisjointSourceSwitch", func(t *testing.T) {
					modelA := NewModel(func(it string) string { return it }, "a0", "a1")
					modelB := NewModel(func(it string) string { return it }, "b0", "b1")
					active := modelA
					failStyle := false
					faultView := newView(func(*Cx) Element {
						return Div().ID("fault-style").Size(12).PaintStyle(func(_ FrameClock, _ *Style) {
							if failStyle {
								panic("boom disjoint switch style")
							}
						})
					})
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0xaaaaaa))
							}),
							ForEach(active, func(_ *Cx, k string) Element {
								return Text(k).ID("lbl")
							}).ID("fe"),
							Embed(faultView),
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					errCursor := len(h.Errors())
					active = modelB
					failStyle = true
					h.do(func() {
						h.w.invalidate(root)
						h.w.invalidate(faultView)
					})
					h.Settle()
					if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
						t.Fatalf("expected 1 failure, got %v", newErrs)
					}
					errCursor = len(h.Errors())
					var blocked bool
					h.do(func() { blocked = h.w.repaintBlocked })
					if !blocked {
						t.Fatal("expected repaintBlocked=true on disjoint source switch rollback")
					}
					if got := truthFindNode(h, "root/fe/a0/lbl").text; got != "a0" {
						t.Fatalf("expected old modelA kept, got %q", got)
					}

					failStyle = false
					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
						t.Fatalf("convergence errored: %v", newErrs)
					}
					h.do(func() {
						if h.w.presented.repainted || h.w.repaintBlocked {
							t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
								h.w.presented.repainted, h.w.repaintBlocked)
						}
					})
					if got := truthFindNode(h, "root/fe/b0/lbl").text; got != "b0" {
						t.Fatalf("recovered modelB row = %q, want b0", got)
					}
				})
			})

			t.Run("MemoInputChangeWithAndWithoutValueBlocksRepaintUntilFullCommit", func(t *testing.T) {
				for _, withValue := range []bool{false, true} {
					name := "WithoutValue"
					if withValue {
						name = "WithValue"
					}
					t.Run(name, func(t *testing.T) {
						memoKey := 1
						var memoVal Value[string]
						memoVal.Set("mv0")
						failStyle := false
						var memoSlot *skipSlot

						faultView := newView(func(*Cx) Element {
							return Div().ID("fault-style").Size(12).PaintStyle(func(_ FrameClock, _ *Style) {
								if failStyle {
									panic("boom memo sibling style")
								}
							})
						})
						root := newView(func(*Cx) Element {
							return Div().ID("root").Column().Child(
								Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
									s.Background(RGB(0x99ccff))
								}),
								Memo(memoKey, func(cx *Cx) Element {
									if withValue {
										return Text(fmt.Sprintf("%s:%d", memoVal.Get(cx), memoKey)).ID("memo-txt")
									}
									return Text(fmt.Sprintf("static:%d", memoKey)).ID("memo-txt")
								}),
								Embed(faultView),
							)
						})
						h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
						defer h.Close()
						noErrors(t, h)
						h.do(func() {
							for _, sk := range h.w.skipSlots {
								memoSlot = sk
							}
						})

						errCursor := len(h.Errors())
						memoKey = 2
						failStyle = true
						h.do(func() {
							h.w.invalidate(root)
							h.w.invalidate(faultView)
						})
						h.Settle()
						if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
							t.Fatalf("expected 1 memo failure, got %v", newErrs)
						}
						h.mu.Lock()
						h.errs = nil
						h.mu.Unlock()
						errCursor = 0
						var preErr string
						h.do(func() {
							mr := h.w.views[root].comps[memoSlot]
							if !mr.dirty || !h.w.repaintBlocked {
								preErr = fmt.Sprintf("expected memo dirty=true blocked=true, got dirty=%v blocked=%v",
									mr.dirty, h.w.repaintBlocked)
							}
						})
						if preErr != "" {
							t.Fatal(preErr)
						}
						wantOld := "static:1"
						wantNew := "static:2"
						if withValue {
							wantOld = "mv0:1"
							wantNew = "mv0:2"
						}
						if got := truthFindNode(h, "root/memo-txt").text; got != wantOld {
							t.Fatalf("rolled-back memo text = %q, want %q", got, wantOld)
						}

						failStyle = false
						if err := h.Hover("root/hover-box"); err != nil {
							t.Fatal(err)
						}
						if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
							t.Fatalf("convergence errored: %v", newErrs)
						}
						h.do(func() {
							if h.w.presented.repainted || h.w.repaintBlocked {
								t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
									h.w.presented.repainted, h.w.repaintBlocked)
							}
						})
						if got := truthFindNode(h, "root/memo-txt").text; got != wantNew {
							t.Fatalf("converged memo text = %q, want %q", got, wantNew)
						}

						h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 200, Y: 150}) })
						h.Settle()
						assertStateRepaint(t, h, true)
					})
				}
			})

			t.Run("PlainValueComponentFirstReadInFailedFrameBlocksRepaint", func(t *testing.T) {
				useVal := false
				var compVal Value[string]
				compVal.Set("dyn1")
				failStyle := false
				firstReadComp := &boundaryCallback{}
				compHost := newView(func(*Cx) Element {
					return Div().ID("comp-host").Child(firstReadComp)
				})
				faultView := newView(func(*Cx) Element {
					return Div().ID("fault-style").Size(12).PaintStyle(func(_ FrameClock, _ *Style) {
						if failStyle {
							panic("boom first read style")
						}
					})
				})
				firstReadComp.build = func(cx *Cx) Element {
					if !useVal {
						return Text("static").ID("lbl")
					}
					return Text(compVal.Get(cx)).ID("lbl")
				}
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0x88aadd))
						}),
						Embed(compHost),
						Embed(faultView),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)
				if got := truthFindNode(h, "root/comp-host/lbl").text; got != "static" {
					t.Fatalf("initial text = %q, want static", got)
				}

				errCursor := len(h.Errors())
				useVal = true
				failStyle = true
				h.do(func() {
					h.w.invalidate(compHost)
					h.w.invalidate(faultView)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 failure, got %v", newErrs)
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				errCursor = 0
				var postErr string
				h.do(func() {
					e := h.w.views[compHost]
					r := e.comps[firstReadComp]
					if !h.w.repaintBlocked || !r.dirty {
						postErr = fmt.Sprintf("expected blocked=true dirty=true after first-read failure, got blocked=%v r=%+v",
							h.w.repaintBlocked, r)
					}
				})
				if postErr != "" {
					t.Fatal(postErr)
				}
				if got := truthFindNode(h, "root/comp-host/lbl").text; got != "static" {
					t.Fatalf("failed first read altered presented text: %q", got)
				}

				failStyle = false
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("convergence errored: %v", newErrs)
				}
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if got := truthFindNode(h, "root/comp-host/lbl").text; got != "dyn1" {
					t.Fatalf("converged text = %q, want dyn1", got)
				}
				h.do(func() { compVal.Set("dyn2") })
				h.Settle()
				noErrors(t, h)
				if got := truthFindNode(h, "root/comp-host/lbl").text; got != "dyn2" {
					t.Fatalf("post-recovery Value update = %q, want dyn2", got)
				}
			})

			t.Run("ValueRowsStaleReadVersionBlocksRepaintAfterFailure", func(t *testing.T) {
				var rowVal Value[string]
				rowVal.Set("row-v0")
				failA := false

				viewA := newView(func(*Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom stale host style")
						}
						return Div().ID("a-ok").Size(10)
					}}
				})
				hostView := newView(func(*Cx) Element {
					return Div().ID("row-host").Child(nonPtrRowValueComp{val: &rowVal})
				})
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0xaacc88))
						}),
						Embed(viewA),
						Embed(hostView),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)
				if got := truthFindNode(h, "root/row-host/row-val-lbl").text; got != "row-v0" {
					t.Fatalf("initial rowVal = %q, want row-v0", got)
				}

				errCursor := len(h.Errors())
				h.do(func() {
					rowVal.Set("row-v1")
					failA = true
					h.w.invalidate(viewA)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 viewA panic, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				var postErr string
				h.do(func() {
					if he := h.w.views[hostView]; he != nil && he.dirty {
						postErr = "expected hostView.dirty=false (dependency lives in valueRows)"
					} else if len(h.w.values.rows) == 0 {
						postErr = "expected valueRows subscription for non-pointer component"
					} else if !h.w.repaintBlocked {
						postErr = "expected repaintBlocked=true via stale valueRows read version"
					}
				})
				if postErr != "" {
					t.Fatal(postErr)
				}

				failA = false
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("convergence errored: %v", newErrs)
				}
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if got := truthFindNode(h, "root/row-host/row-val-lbl").text; got != "row-v1" {
					t.Fatalf("converged rowVal = %q, want row-v1", got)
				}
			})

			t.Run("KeptSiblingDetectsForEachSwitchBeforePrecedingSiblingFailure", func(t *testing.T) {
				modelA := NewModel(func(it string) string { return it }, "a0")
				modelB := NewModel(func(it string) string { return it }, "b0")
				proxy := &notifierProxyListModel{target: modelA}
				failA := false
				var sibVal Value[int]
				sibVal.Set(0)

				viewA := newView(func(cx *Cx) Element {
					_ = sibVal.Get(cx)
					if failA {
						panic("boom notifier proxy viewA")
					}
					return Div().ID("a-ok").Size(10)
				})
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0x88bbdd))
						}),
						Embed(viewA),
						ForEach[string](proxy, func(_ *Cx, it string) Element {
							return Text(it).ID("lbl")
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)
				if got := truthFindNode(h, "root/fe/a0/lbl").text; got != "a0" {
					t.Fatalf("initial text = %q, want a0", got)
				}

				errCursor := len(h.Errors())
				h.do(func() {
					proxy.target = modelB
					failA = true
					sibVal.Set(1)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("expected 1 viewA failure, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				var blocked bool
				h.do(func() { blocked = h.w.repaintBlocked })
				if !blocked {
					t.Fatal("expected repaintBlocked=true when kept-path detected switched ForEach before failure")
				}

				failA = false
				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("convergence errored: %v", newErrs)
				}
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						t.Fatalf("expected full convergence clear block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if got := truthFindNode(h, "root/fe/b0/lbl").text; got != "b0" {
					t.Fatalf("converged ForEach text = %q, want b0", got)
				}
			})

			t.Run("SharedComponentPointerMultiParentOutputPassesVerifyIncremental", func(t *testing.T) {
				t.Run("SameFrameAndSubView", func(t *testing.T) {
					subView := newView(func(*Cx) Element {
						return Text("sub-leaf").ID("sub-leaf")
					})
					shared := &boundaryCallback{build: func(*Cx) Element {
						return Div().ID("shared-box").Child(Embed(subView))
					}}
					wrapper := &boundaryCallback{build: func(*Cx) Element {
						return Div().ID("b-wrap").Child(shared)
					}}
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0x99bbff))
							}),
							Div().ID("direct-slot").Child(shared),
							wrapper,
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					assertStateRepaint(t, h, true)
					h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 260, Y: 190}) })
					h.Settle()
					assertStateRepaint(t, h, true)
				})

				t.Run("SameForEachRowSharedComp", func(t *testing.T) {
					m := NewModel(func(it string) string { return it }, "r0")
					shared := &boundaryCallback{build: func(*Cx) Element {
						return Text("shared-in-row").ID("s-txt")
					}}
					innerWrap := &boundaryCallback{build: func(*Cx) Element {
						return Div().ID("row-wrap").Child(shared)
					}}
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0xaaddaa))
							}),
							ForEach(m, func(_ *Cx, _ string) Element {
								return Div().ID("row-box").Column().Child(
									Div().ID("d").Child(shared),
									innerWrap,
								)
							}).ID("fe"),
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					assertStateRepaint(t, h, true)
				})

				t.Run("AfterPartialLocalUpdate", func(t *testing.T) {
					var valA, valB Value[string]
					valA.Set("a0")
					valB.Set("b0")
					shared := &boundaryCallback{build: func(*Cx) Element {
						return Text("shared-node").ID("sh")
					}}
					compA := &boundaryCallback{build: func(cx *Cx) Element {
						return Div().ID("a-box").Child(Text(valA.Get(cx)).ID("a-txt"), shared)
					}}
					compB := &boundaryCallback{build: func(cx *Cx) Element {
						return Div().ID("b-box").Child(Text(valB.Get(cx)).ID("b-txt"), shared)
					}}
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0xffbb88))
							}),
							compA,
							compB,
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					h.do(func() { valB.Set("b1") })
					h.Settle()
					noErrors(t, h)

					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					assertStateRepaint(t, h, true)

					h.do(func() { valA.Set("a1") })
					h.Settle()
					noErrors(t, h)
					h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 260, Y: 190}) })
					h.Settle()
					assertStateRepaint(t, h, true)
				})

				t.Run("SingleParentHundredLocalUpdatesThenHoverRepaint", func(t *testing.T) {
					var val Value[int]
					val.Set(0)
					childComp := &boundaryCallback{build: func(*Cx) Element {
						return Text("child-ok").ID("child-ok")
					}}
					parentComp := &boundaryCallback{build: func(cx *Cx) Element {
						return Div().ID("p-box").Child(
							Text(fmt.Sprint(val.Get(cx))).ID("single-val"),
							childComp,
						)
					}}
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0x66cc99))
							}),
							parentComp,
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: mode.verify})
					defer h.Close()
					noErrors(t, h)

					var prevParentOut uint64
					h.do(func() {
						re := h.w.views[root]
						prevParentOut = re.comps[parentComp].output
					})
					for i := 1; i <= 100; i++ {
						h.do(func() { val.Set(i) })
						h.Settle()
						noErrors(t, h)
						var stepErr string
						h.do(func() {
							re := h.w.views[root]
							rp := re.comps[parentComp]
							rc := re.comps[childComp]
							if rp.output <= prevParentOut {
								stepErr = fmt.Sprintf("step %d parentOutput did not advance (%d -> %d)", i, prevParentOut, rp.output)
								return
							}
							if rc.parentOutput != rp.output {
								stepErr = fmt.Sprintf("step %d child parentOutput = %d, want %d", i, rc.parentOutput, rp.output)
								return
							}
							if len(h.w.componentSites) != 0 {
								stepErr = fmt.Sprintf("step %d allocated unexpected componentSites: %d", i, len(h.w.componentSites))
								return
							}
							prevParentOut = rp.output
						})
						if stepErr != "" {
							t.Fatal(stepErr)
						}
					}
					if got := truthFindNode(h, "root/p-box/single-val").text; got != "100" {
						t.Fatalf("after 100 local updates text = %q, want 100", got)
					}
					if got := truthFindNode(h, "root/p-box/child-ok").text; got != "child-ok" {
						t.Fatalf("child component text = %q, want child-ok", got)
					}
					if err := h.Hover("root/hover-box"); err != nil {
						t.Fatal(err)
					}
					assertStateRepaint(t, h, true)
					h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 260, Y: 190}) })
					h.Settle()
					assertStateRepaint(t, h, true)
				})
			})

			t.Run("ConsecutiveFailuresRecoverOnFullCommitAndRestoreRepaint", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0")
				var rowVal Value[string]
				rowVal.Set("v0")
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))
				failCanvas := false

				canvasView := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						if failCanvas {
							panic("boom layout pass style")
						}
						p.FillRect(0, 0, 16, 16, paintColor.Get(p))
					}).ID("cv").Size(16)
				})
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(m, func(cx *Cx, k string) Element {
							if k == "r0" {
								return Text(rowVal.Get(cx)).ID("lbl")
							}
							return Text(k).ID("lbl")
						}).ID("fe"),
						Embed(canvasView),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: mode.verify})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				failCanvas = true
				h.do(func() {
					m.Insert(1, "r1")
					h.w.invalidate(canvasView)
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("fail1 errors = %v", newErrs)
				}
				errCursor = len(h.Errors())

				h.do(func() {
					rowVal.Set("v1")
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("fail2 errors = %v", newErrs)
				}
				errCursor = len(h.Errors())
				var blocked bool
				h.do(func() { blocked = h.w.repaintBlocked })
				if !blocked {
					t.Fatal("expected repaintBlocked=true across consecutive failures")
				}

				failCanvas = false
				h.do(func() { paintColor.Set(RGB(0x228855)) })
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("recovery errors: %v", newErrs)
				}
				h.do(func() {
					if h.w.presented.repainted || h.w.repaintBlocked {
						t.Fatalf("expected full build convergence reset block, got repainted=%v blocked=%v",
							h.w.presented.repainted, h.w.repaintBlocked)
					}
				})
				if got := truthFindNode(h, "root/fe/r0/lbl").text; got != "v1" {
					t.Fatalf("recovered r0 = %q, want v1", got)
				}
				if got := truthFindNode(h, "root/fe/r1/lbl").text; got != "r1" {
					t.Fatalf("recovered r1 = %q, want r1", got)
				}

				var pass0 uint64
				h.do(func() {
					pass0 = h.w.passSeq
					paintColor.Set(RGB(0x33aa77))
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 0 {
					t.Fatalf("post-recovery repaint errors: %v", newErrs)
				}
				h.do(func() {
					if !h.w.presented.repainted || h.w.passSeq != pass0 {
						t.Fatalf("expected post-recovery repaintFrame without pass advance (%d -> %d, repainted=%v)",
							pass0, h.w.passSeq, h.w.presented.repainted)
					}
				})
			})

			t.Run("InterPassReplayWithoutResidualDirtyPreservesSiblingsRepaint", func(t *testing.T) {
				if mode.verify {
					t.Skip("verifyIncremental enforces un-mutated viewEntry.el on repaint")
				}
				side := float32(6)
				fail := false
				second := false
				payload := "ok0"
				var root *viewFunc
				root = newView(func(*Cx) Element {
					if second {
						return Div().ID("root").Column().Child(
							Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
								s.Background(RGB(0xcccccc))
							}),
							Text(payload).ID("lbl"),
							Div().ID("fault").Size(10).PaintStyle(func(_ FrameClock, _ *Style) {
								if fail {
									panic("boom interpass second style")
								}
							}),
						)
					}
					col := Div().ID("root").Column().Child(
						Div().ID("hover-box").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
							s.Background(RGB(0xcccccc))
						}),
						Text(payload).ID("lbl"),
						Div().ID("watch").Size(side).OnSizeChange(func(cx *Cx, _ Size) {
							if fail && !second {
								second = true
								cx.w.invalidate(root)
							}
						}),
					)
					if fail {
						// Paint runs after w.sizeChanged (passRelayout), so Pass 0 triggers
						// OnSizeChange -> interPass replay before Pass 1 reaches the fault.
						col.Child(Canvas(func(*Painter) {
							panic("boom interpass initial canvas")
						}).ID("fault").Size(10))
					}
					return col
				})
				h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: false})
				defer h.Close()
				noErrors(t, h)

				errCursor := len(h.Errors())
				side = 12
				fail = true
				payload = "rejected"
				h.do(func() { h.w.invalidate(root) })
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 2 {
					t.Fatalf("expected 2 interPass failure errors, got %v", newErrs)
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()
				var blocked bool
				h.do(func() { blocked = h.w.repaintBlocked })
				if blocked {
					t.Fatal("expected repaintBlocked=false after Pass 2 consumed interPass dirty with no residual dirty state")
				}

				if err := h.Hover("root/hover-box"); err != nil {
					t.Fatal(err)
				}
				assertStateRepaint(t, h, true)
				if got := truthFindNode(h, "root/lbl").text; got != "ok0" {
					t.Fatalf("sibling hover leaked rejected payload: %q", got)
				}

				fail, second = false, false
				payload = "committed-next"
				h.do(func() { h.w.invalidate(root) })
				h.Settle()
				noErrors(t, h)
				if got := truthFindNode(h, "root/lbl").text; got != "committed-next" {
					t.Fatalf("recovery failed: got %q, want committed-next", got)
				}
			})
		})
	}
}

type nonPtrRowValueComp struct {
	val *Value[string]
}

func (nonPtrRowValueComp) isElement() {}
func (nonPtrRowValueComp) component() {}

func (c nonPtrRowValueComp) Build(cx *Cx) Element {
	return Text(c.val.Get(cx)).ID("row-val-lbl")
}

func TestLocalContentCallbackNestedForEachUpdates(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		colorForVer := func(v int) Color {
			if v == 20 {
				return RGB(0x202020)
			}
			return RGB(0x101010)
		}

		t.Run("SelectValueAndOptionContent", func(t *testing.T) {
			for _, withValueContent := range []bool{true, false} {
				name := "FallbackToOptionContent"
				if withValueContent {
					name = "ExplicitValueContent"
				}
				t.Run(name, func(t *testing.T) {
					var ver, optVer Value[int]
					ver.Set(10)
					optVer.Set(10)
					var hostTag Value[string]
					hostTag.Set("t1")
					var valCalls, optCalls []int
					var lastValVer, lastOptVer int
					innerItems := NewModel(func(s string) string { return s }, "item")

					triggerPop := Div().ID("val-pop").Width(24).Height(16).Shrink(0).Background(RGB(0x223344)).
						HoverStyle(func(s *Style) {
							valCalls = append(valCalls, lastValVer)
							s.Width(48).Background(colorForVer(lastValVer))
						}).
						OnSizeChange(func(_ *Cx, sz Size) {
							if sz.Width == 48 && ver.value == 10 {
								ver.Set(20)
							}
						})
					optionPop := Div().ID("opt-pop").Width(24).Height(16).Shrink(0).Background(RGB(0x223344)).
						HoverStyle(func(s *Style) {
							optCalls = append(optCalls, lastOptVer)
							s.Width(48).Background(colorForVer(lastOptVer))
						}).
						OnSizeChange(func(_ *Cx, sz Size) {
							if sz.Width == 48 && optVer.value == 10 {
								optVer.Set(20)
							}
						})

					root := newView(func(cx *Cx) Element {
						tag := hostTag.Get(cx)
						sel := SelectStrings("sel", []string{"One", "Two"}).SelectedKey("One").Width(240).
							OptionContent(func(cx *Cx, item string, _ OptionState) Element {
								if !withValueContent && item == "One" {
									lastValVer = ver.Get(cx)
									return Div().ID("opt-wrap").Row().AlignItems(Center).Gap(4).Child(
										ForEach(innerItems, func(_ *Cx, k string) Element {
											return Text(fmt.Sprintf("%s:%s", tag, k)).ID("lbl")
										}).ID("fe"),
										triggerPop,
									)
								}
								if item == "One" {
									lastOptVer = optVer.Get(cx)
									return Div().ID("opt-wrap").Row().AlignItems(Center).Gap(4).Child(
										ForEach(innerItems, func(_ *Cx, k string) Element {
											return Text(fmt.Sprintf("opt:%s:%s", tag, k)).ID("lbl")
										}).ID("fe"),
										optionPop,
									)
								}
								return Text("Two")
							})
						if withValueContent {
							sel.ValueContent(func(cx *Cx, _ []string) Element {
								lastValVer = ver.Get(cx)
								return Div().ID("val-wrap").Row().AlignItems(Center).Gap(4).Child(
									ForEach(innerItems, func(_ *Cx, k string) Element {
										return Text(fmt.Sprintf("val:%s:%s", tag, k)).ID("lbl")
									}).ID("fe"),
									triggerPop,
								)
							})
						}
						return Div().ID("root").Column().AlignItems(Start).Child(sel)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					wrapID := "root/sel/opt-wrap"
					wantPrefix := "t1:item"
					wantUpdatedPrefix := "t2:item"
					if withValueContent {
						wrapID = "root/sel/val-wrap"
						wantPrefix = "val:t1:item"
						wantUpdatedPrefix = "val:t2:item"
					}
					if n := truthFindNode(h, wrapID+"/fe/item/lbl"); n == nil || n.text != wantPrefix {
						t.Fatalf("initial trigger ForEach node = %+v, want %q", n, wantPrefix)
					}

					// Update host closure variable captured inside nested ForEach.
					h.do(func() { hostTag.Set("t2") })
					h.Settle()
					noErrors(t, h)
					if n := truthFindNode(h, wrapID+"/fe/item/lbl"); n == nil || n.text != wantUpdatedPrefix {
						t.Fatalf("updated trigger ForEach node = %+v, want %q", n, wantUpdatedPrefix)
					}

					// Hover trigger custom content element and verify paintStyle refresh across ver.Set(20).
					valPopID := wrapID + "/val-pop"
					h.do(func() {
						h.w.state(valPopID).setHovered(true)
						h.w.markPaintState(valPopID)
					})
					noErrors(t, h)
					if len(valCalls) == 0 || valCalls[len(valCalls)-1] != 20 {
						t.Fatalf("Select trigger reused stale paintStyle: calls=%v", valCalls)
					}
					var bgErr string
					h.do(func() {
						n := h.w.presented.byID.get(valPopID)
						if n == nil || n.style.bg != RGB(0x202020) {
							bgErr = fmt.Sprintf("Select trigger pop background = %+v, want %+v", n, RGB(0x202020))
						}
					})
					if bgErr != "" {
						t.Fatal(bgErr)
					}

					// Open dropdown options (Anchored layer) and verify OptionContent updates & HoverStyle refresh.
					optCalls = nil
					h.Click("root/sel")
					noErrors(t, h)
					opts := h.Find("root/sel/options")
					if opts == nil || len(opts.Children) == 0 {
						t.Fatal("missing options")
					}
					optRowID := opts.Children[0].ID
					optFeID := optRowID + "/opt-wrap/fe/item/lbl"
					if withValueContent {
						if n := truthFindNode(h, optFeID); n == nil || n.text != "opt:t2:item" {
							t.Fatalf("dropdown OptionContent ForEach node = %+v, want opt:t2:item", n)
						}
						optPopID := optRowID + "/opt-wrap/opt-pop"
						h.do(func() {
							h.w.state(optPopID).setHovered(true)
							h.w.markPaintState(optPopID)
						})
						noErrors(t, h)
						if len(optCalls) == 0 || optCalls[len(optCalls)-1] != 20 {
							t.Fatalf("Select dropdown option reused stale paintStyle: calls=%v", optCalls)
						}
						h.do(func() {
							n := h.w.presented.byID.get(optPopID)
							if n == nil || n.style.bg != RGB(0x202020) {
								bgErr = fmt.Sprintf("Select option pop background = %+v, want %+v", n, RGB(0x202020))
							}
						})
						if bgErr != "" {
							t.Fatal(bgErr)
						}
					} else {
						if n := truthFindNode(h, optFeID); n == nil || n.text != "t2:item" {
							t.Fatalf("dropdown fallback OptionContent ForEach node = %+v, want t2:item", n)
						}
					}
				})
			}
		})

		t.Run("CalendarAndRangeCalendarDayContent", func(t *testing.T) {
			targetDay := DateOf(2026, 6, 15)
			dayISO := targetDay.String()
			for _, isRange := range []bool{false, true} {
				name := "Calendar"
				popID := "root/cal/grid/" + dayISO + "/cell/pop"
				feTextID := "root/cal/grid/" + dayISO + "/cell/fe/d/lbl"
				if isRange {
					name = "RangeCalendar"
					popID = "root/rc/grid/" + dayISO + "/content/cell/pop"
					feTextID = "root/rc/grid/" + dayISO + "/content/cell/fe/d/lbl"
				}
				t.Run(name, func(t *testing.T) {
					var ver, optVer Value[int]
					ver.Set(10)
					optVer.Set(10)
					var hostTag Value[string]
					hostTag.Set("h1")
					var calls []int
					var viewRenders, lastVer int
					innerItems := NewModel(func(s string) string { return s }, "d")

					dayPop := Div().ID("pop").Width(12).Height(12).Shrink(0).Background(RGB(0x223344)).
						HoverStyle(func(s *Style) {
							calls = append(calls, lastVer)
							s.Width(24).Background(colorForVer(lastVer))
						}).
						OnSizeChange(func(_ *Cx, sz Size) {
							if sz.Width == 24 && ver.value == 15 {
								ver.Set(20)
							}
						})

					var ctrlElement Element
					outerHost := newView(func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							viewRenders++
						}
						tag := hostTag.Get(cx)
						if isRange {
							ctrlElement = RangeCalendar("rc", DateRange{Start: targetDay, End: targetDay}).
								DayContent(func(cx *Cx, d Date, _ RangeDayState) Element {
									if d != targetDay {
										return Text(fmt.Sprint(d.Day()))
									}
									v := ver.Get(cx)
									lastVer = v
									return Div().ID("cell").Row().AlignItems(Center).Child(
										ForEach(innerItems, func(_ *Cx, _ string) Element {
											return Text(fmt.Sprintf("%s:%d", tag, v)).ID("lbl")
										}).ID("fe"),
										dayPop,
									)
								})
						} else {
							ctrlElement = Calendar("cal", targetDay).
								DayContent(func(cx *Cx, d Date, _ DayState) Element {
									if d != targetDay {
										return Text(fmt.Sprint(d.Day()))
									}
									v := ver.Get(cx)
									lastVer = v
									return Div().ID("cell").Row().AlignItems(Center).Child(
										ForEach(innerItems, func(_ *Cx, _ string) Element {
											return Text(fmt.Sprintf("%s:%d", tag, v)).ID("lbl")
										}).ID("fe"),
										dayPop,
									)
								})
						}
						return Div().ID("root").Column().AlignItems(Start).Child(ctrlElement)
					})
					root := &observedTestView{viewFunc: outerHost}
					h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					if n := truthFindNode(h, feTextID); n == nil || n.text != "h1:10" {
						t.Fatalf("initial DayContent nested ForEach = %+v, want h1:10", n)
					}

					// Changing ver must update DayContent via valueRows without re-rendering Observed view.
					rendersBefore := viewRenders
					h.do(func() { ver.Set(15) })
					h.Settle()
					noErrors(t, h)
					if !h.w.verifyNotify && viewRenders != rendersBefore {
						t.Fatalf("%s Observed view unexpectedly rerendered on DayContent Value update (%d -> %d)", name, rendersBefore, viewRenders)
					}
					if n := truthFindNode(h, feTextID); n == nil || n.text != "h1:15" {
						t.Fatalf("DayContent Value update nested ForEach = %+v, want h1:15", n)
					}

					// Hovering dayPop changes Width 12 -> 24 and sets ver=20 without Observed rerender;
					// paintStyle cache must reject stale 15 and resolve 20.
					rendersBefore = viewRenders
					h.do(func() {
						h.w.state(popID).setHovered(true)
						h.w.markPaintState(popID)
					})
					noErrors(t, h)
					if !h.w.verifyNotify && viewRenders != rendersBefore {
						t.Fatalf("%s Observed view unexpectedly rerendered on hover repaint (%d -> %d)", name, rendersBefore, viewRenders)
					}
					if len(calls) == 0 || calls[len(calls)-1] != 20 {
						t.Fatalf("%s DayContent reused stale paintStyle: calls=%v, lastVer=%d", name, calls, lastVer)
					}
					var bgErr string
					h.do(func() {
						n := h.w.presented.byID.get(popID)
						if n == nil || n.style.bg != RGB(0x202020) {
							bgErr = fmt.Sprintf("%s dayPop background = %+v, want %+v", name, n, RGB(0x202020))
						}
					})
					if bgErr != "" {
						t.Fatal(bgErr)
					}

					// Updating host state must propagate outer closure capture into DayContent's nested ForEach.
					h.do(func() { hostTag.Set("h2") })
					h.Settle()
					noErrors(t, h)
					if n := truthFindNode(h, feTextID); n == nil || n.text != "h2:20" {
						t.Fatalf("%s host closure update nested ForEach = %+v, want h2:20", name, n)
					}
				})
			}
		})
	})
}

func truthFindAnyNode(h *Headless, id string) *node {
	var found *node
	h.do(func() {
		if h.w.presented != nil {
			found = h.w.presented.byID.get(id)
		}
	})
	return found
}

type localRowProbeComp struct {
	ComponentBase
	model  *Model[int]
	label  string
	noID   bool
	builds *int
}

func (c *localRowProbeComp) Build(cx *Cx) Element {
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	txt := c.label
	if c.model != nil {
		txt = fmt.Sprint(c.model.Item(0))
	}
	t := Text(txt)
	if !c.noID {
		t.ID("label")
	}
	return t
}

type localReactiveProbeComp struct {
	ComponentBase
	val    *Value[int]
	builds *int
}

func (c *localReactiveProbeComp) Build(cx *Cx) Element {
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(c.val.Get(cx))).ID("label")
}

type localSubItem struct {
	key  string
	text string
}

type localRowNestedComp struct {
	ComponentBase
	model      *Model[int]
	memoKey    *int
	subModel   *Model[localSubItem]
	outerBld   *int
	memoBld    *int
	subRowBlds map[string]*int
}

func (c *localRowNestedComp) Build(cx *Cx) Element {
	if c.outerBld != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.outerBld++
	}
	mv := *c.memoKey
	return Div().ID("nested").Column().Child(
		Text(fmt.Sprint(c.model.Item(0))).ID("row-val"),
		Memo(mv, func(cx *Cx) Element {
			if c.memoBld != nil && !cx.w.verifying() && !cx.w.rechecking {
				*c.memoBld++
			}
			return Div().ID("memo-box").Column().Child(
				Text(fmt.Sprintf("m:%d", mv)).ID("memo-lbl"),
				ForEach(c.subModel, func(cx *Cx, it localSubItem) Element {
					if cnt := c.subRowBlds[it.key]; cnt != nil && !cx.w.verifying() && !cx.w.rechecking {
						*cnt++
					}
					return Text(it.text).ID("sub-lbl")
				}).ID("sub-fe"),
			)
		}),
	)
}

var localObsCounters [16]atomic.Int64

type localObsMutableKeyState struct{ tag int }

type localObsProbeComp struct {
	ComponentBase
	Observed
	IDTag      string
	Count      int
	UseMutable bool
	MutableTag int
	CounterID  int
}

func (c *localObsProbeComp) Build(cx *Cx) Element {
	if !cx.w.verifying() && !cx.w.rechecking && c.CounterID >= 0 && c.CounterID < len(localObsCounters) {
		localObsCounters[c.CounterID].Add(1)
	}
	if c.UseMutable {
		st := KeyedState[localObsMutableKeyState](cx, "mut")
		st.tag = c.MutableTag
		return Text(fmt.Sprintf("%d:%d", c.Count, st.tag)).ID(c.IDTag)
	}
	return Text(fmt.Sprint(c.Count)).ID(c.IDTag)
}

func TestLocalOutputScopeAndConsumerRegressionMatrix(t *testing.T) {
	t.Run("CalendarDayContentMemo", func(t *testing.T) {
		targetDay := DateOf(2026, 6, 15)
		var ver Value[int]
		ver.Set(10)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Calendar("cal", targetDay).DayContent(func(cx *Cx, d Date, _ DayState) Element {
					if d != targetDay {
						return Text(fmt.Sprint(d.Day()))
					}
					v := ver.Get(cx)
					return Div().ID("cell").Child(
						Memo(v, func(*Cx) Element {
							return Text(fmt.Sprint(v)).ID("label")
						}),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		var hostOut0 uint64
		h.do(func() { hostOut0 = h.w.views[root].output })
		h.do(func() { ver.Set(15) })
		h.Settle()
		noErrors(t, h)
		var hostOut1 uint64
		h.do(func() { hostOut1 = h.w.views[root].output })
		if hostOut1 != hostOut0 {
			t.Fatalf("host output changed unexpectedly: %d -> %d", hostOut0, hostOut1)
		}
		if n := truthFindNode(h, "root/cal/grid/"+targetDay.String()+"/cell/label"); n == nil || n.text != "15" {
			t.Fatalf("label = %+v, want 15", n)
		}
	})

	t.Run("RangeCalendarDayContentMemo", func(t *testing.T) {
		targetDay := DateOf(2026, 6, 15)
		var ver Value[int]
		ver.Set(10)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				RangeCalendar("rc", DateRange{Start: targetDay, End: targetDay.AddDays(2)}).
					DayContent(func(cx *Cx, d Date, _ RangeDayState) Element {
						if d != targetDay {
							return Text(fmt.Sprint(d.Day()))
						}
						v := ver.Get(cx)
						return Div().ID("cell").Child(
							Memo(v, func(*Cx) Element {
								return Text(fmt.Sprint(v)).ID("label")
							}),
						)
					}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		var hostOut0 uint64
		h.do(func() { hostOut0 = h.w.views[root].output })
		h.do(func() { ver.Set(15) })
		h.Settle()
		noErrors(t, h)
		var hostOut1 uint64
		h.do(func() { hostOut1 = h.w.views[root].output })
		if hostOut1 != hostOut0 {
			t.Fatalf("host output changed unexpectedly: %d -> %d", hostOut0, hostOut1)
		}
		if n := truthFindNode(h, "root/rc/grid/"+targetDay.String()+"/content/cell/label"); n == nil || n.text != "15" {
			t.Fatalf("label = %+v, want 15", n)
		}
	})

	t.Run("WithThemeMemoKeyChanged", func(t *testing.T) {
		var ver Value[int]
		ver.Set(10)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					v := ver.Get(cx)
					return Memo(v, func(*Cx) Element {
						return Text(fmt.Sprint(v)).ID("label")
					})
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() { ver.Set(15) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/label"); n == nil || n.text != "15" {
			t.Fatalf("label = %+v, want 15", n)
		}
	})

	t.Run("WithThemeMemoKeySameSkips", func(t *testing.T) {
		var tick Value[int]
		memoBuilds := 0
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					tVal := tick.Get(cx)
					return Div().Column().Child(
						Text(fmt.Sprintf("t:%d", tVal)).ID("tick"),
						Memo("stable", func(cx *Cx) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								memoBuilds++
							}
							return Text("const").ID("memo")
						}),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := memoBuilds
		h.do(func() { tick.Set(1) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/tick"); n == nil || n.text != "t:1" {
			t.Fatalf("tick = %+v, want t:1", n)
		}
		if memoBuilds != b0 {
			t.Fatalf("Memo rebuilt with constant key: %d -> %d", b0, memoBuilds)
		}
	})

	t.Run("LocalContentObservedPropChanged", func(t *testing.T) {
		localObsCounters[0].Store(0)
		var ver Value[int]
		ver.Set(1)
		hostRenders := 0
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				hostRenders++
			}
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					return &localObsProbeComp{IDTag: "obs", Count: ver.Get(cx), CounterID: 0}
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		r0 := hostRenders
		b0 := localObsCounters[0].Load()
		h.do(func() { ver.Set(2) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && hostRenders != r0 {
			t.Fatalf("host Render re-ran unexpectedly: %d -> %d", r0, hostRenders)
		}
		if localObsCounters[0].Load() != b0+1 {
			t.Fatalf("Observed builds = %d, want %d", localObsCounters[0].Load(), b0+1)
		}
		if n := truthFindNode(h, "root/obs"); n == nil || n.text != "2" {
			t.Fatalf("obs node = %+v, want 2", n)
		}
	})

	t.Run("LocalContentObservedPropSameSkips", func(t *testing.T) {
		localObsCounters[1].Store(0)
		var tick Value[int]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					tv := tick.Get(cx)
					return Div().Column().Child(
						Text(fmt.Sprint(tv)).ID("tick"),
						&localObsProbeComp{IDTag: "obs", Count: 1, CounterID: 1},
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := localObsCounters[1].Load()
		h.do(func() { tick.Set(1) })
		h.Settle()
		noErrors(t, h)
		if localObsCounters[1].Load() != b0 {
			t.Fatalf("Observed component rebuilt with unchanged props: %d -> %d", b0, localObsCounters[1].Load())
		}
		if n := truthFindNode(h, "root/tick"); n == nil || n.text != "1" {
			t.Fatalf("tick = %+v, want 1", n)
		}
	})

	t.Run("LocalContentObservedMutableKeyedRebuilds", func(t *testing.T) {
		localObsCounters[2].Store(0)
		var tick Value[int]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					tv := tick.Get(cx)
					return &localObsProbeComp{
						IDTag:      "obs",
						Count:      1,
						UseMutable: true,
						MutableTag: tv,
						CounterID:  2,
					}
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := localObsCounters[2].Load()
		h.do(func() { tick.Set(5) })
		h.Settle()
		noErrors(t, h)
		if localObsCounters[2].Load() != b0+1 {
			t.Fatalf("mutable keyed Observed skipped erroneously: %d -> %d", b0, localObsCounters[2].Load())
		}
		if n := truthFindNode(h, "root/obs"); n == nil || n.text != "1:5" {
			t.Fatalf("obs node = %+v, want 1:5", n)
		}
	})

	t.Run("MultiPassStagedNotProvedByCommittedInput", func(t *testing.T) {
		var ver Value[int]
		ver.Set(10)
		switched := false
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					v := ver.Get(cx)
					return Div().Column().Child(
						Div().ID("sizer").Width(float32(100+v)).Height(20).OnSizeChange(func(_ *Cx, sz Size) {
							if sz.Width == 120 && !switched {
								switched = true
								ver.Set(10)
							}
						}),
						Memo(v, func(*Cx) Element {
							return Text(fmt.Sprint(v)).ID("label")
						}),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := truthFindNode(h, "root/label"); n == nil || n.text != "10" {
			t.Fatalf("initial label = %+v, want 10", n)
		}
		h.do(func() { ver.Set(20) })
		h.Settle()
		noErrors(t, h)
		if !switched {
			t.Fatal("expected first layout pass size change to trigger second layout pass")
		}
		if n := truthFindNode(h, "root/label"); n == nil || n.text != "10" {
			t.Fatalf("multi-pass settled label = %+v, want 10", n)
		}
	})

	t.Run("InheritedLocalTapeDoesNotDemandMissingComponentTape", func(t *testing.T) {
		localObsCounters[3].Store(0)
		var sibVal Value[int]
		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("s:%d", sibVal.Get(cx))).ID("sib")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					return &localObsProbeComp{
						IDTag:      "obs",
						Count:      1,
						UseMutable: true,
						MutableTag: 7,
						CounterID:  3,
					}
				}),
				Embed(sibView),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := localObsCounters[3].Load()
		h.do(func() { sibVal.Set(42) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && localObsCounters[3].Load() != b0 {
			t.Fatalf("inherited Observed component rebuilt during sibling update: %d -> %d", b0, localObsCounters[3].Load())
		}
		if n := truthFindNode(h, "root/sib"); n == nil || n.text != "s:42" {
			t.Fatalf("sib = %+v, want s:42", n)
		}
	})

	t.Run("PathRebuildInnerDirtyOuterSkipInherited", func(t *testing.T) {
		var innerVal Value[int]
		outerMemoBuilds := 0
		innerView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("in:%d", innerVal.Get(cx))).ID("inner")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					return Memo("outer", func(cx *Cx) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							outerMemoBuilds++
						}
						return Div().ID("box").Child(Embed(innerView))
					})
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := outerMemoBuilds
		h.do(func() { innerVal.Set(9) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && outerMemoBuilds != b0 {
			t.Fatalf("outer Memo rebuilt during inner path update: %d -> %d", b0, outerMemoBuilds)
		}
		if n := truthFindNode(h, "root/box/inner"); n == nil || n.text != "in:9" {
			t.Fatalf("inner = %+v, want in:9", n)
		}
	})

	t.Run("ListSingleRowFixedPointer", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		builds := 0
		p := &localRowProbeComp{model: m, builds: &builds}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				List("ls", m, func(cx *Cx, _ int, i int) Element {
					_ = m.At(cx, i)
					return p
				}).RowHeight(32).Width(200).Height(64),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		var out0 uint64
		h.do(func() { out0 = h.w.views[root].comps[p].output })
		b0 := builds
		h.do(func() { m.Set(0, 15) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/ls/k/label"); n == nil || n.text != "15" {
			t.Fatalf("row label = %+v, want 15", n)
		}
		var out1 uint64
		h.do(func() { out1 = h.w.views[root].comps[p].output })
		if out1 <= out0 {
			t.Fatalf("component output did not advance: %d -> %d", out0, out1)
		}
		if builds != b0+1 {
			t.Fatalf("component builds = %d, want %d", builds, b0+1)
		}
	})

	t.Run("ListRowRebuildWithoutHostRender", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		hostRenders := 0
		builds := 0
		p := &localRowProbeComp{model: m, builds: &builds}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				hostRenders++
			}
			return Div().ID("root").Column().Child(
				List("ls", m, func(cx *Cx, _ int, i int) Element {
					_ = m.At(cx, i)
					return p
				}).RowHeight(32).Width(200).Height(64),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		var hostOut0 uint64
		h.do(func() { hostOut0 = h.w.views[root].output })
		r0, b0 := hostRenders, builds
		h.do(func() { m.Set(0, 15) })
		h.Settle()
		noErrors(t, h)
		var hostOut1 uint64
		h.do(func() { hostOut1 = h.w.views[root].output })
		if !h.w.verifyNotify && (hostRenders != r0 || hostOut1 != hostOut0) {
			t.Fatalf("host re-rendered or changed output: renders=%d->%d out=%d->%d", r0, hostRenders, hostOut0, hostOut1)
		}
		if builds != b0+1 {
			t.Fatalf("fixed row component builds = %d, want %d", builds, b0+1)
		}
		if n := truthFindNode(h, "root/ls/k/label"); n == nil || n.text != "15" {
			t.Fatalf("label = %+v, want 15", n)
		}
	})

	t.Run("OrdinaryViewFixedPointerUninvalidatedSkipped", func(t *testing.T) {
		builds := 0
		p := &localRowProbeComp{label: "fixed", builds: &builds}
		var sibVal Value[int]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				p,
				WithTheme(nil, func(cx *Cx) Element {
					return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := builds
		h.do(func() { sibVal.Set(2) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && builds != b0 {
			t.Fatalf("fixed pointer in ordinary View rebuilt: %d -> %d", b0, builds)
		}
		if n := truthFindNode(h, "root/sib"); n == nil || n.text != "2" {
			t.Fatalf("sib = %+v, want 2", n)
		}
	})

	t.Run("CalendarAndWithThemeFixedPointerKeepCache", func(t *testing.T) {
		targetDay := DateOf(2026, 6, 15)
		calBuilds := 0
		themeBuilds := 0
		calComp := &localRowProbeComp{label: "cal-fixed", builds: &calBuilds}
		themeComp := &localRowProbeComp{label: "theme-fixed", builds: &themeBuilds}
		var tick Value[int]
		calCalls := 0
		themeCalls := 0
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Calendar("cal", targetDay).DayContent(func(cx *Cx, d Date, _ DayState) Element {
					if d != targetDay {
						return Text(fmt.Sprint(d.Day()))
					}
					_ = tick.Get(cx)
					if !cx.w.verifying() && !cx.w.rechecking {
						calCalls++
					}
					return calComp
				}),
				WithTheme(nil, func(cx *Cx) Element {
					_ = tick.Get(cx)
					if !cx.w.verifying() && !cx.w.rechecking {
						themeCalls++
					}
					return themeComp
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 460, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		cb0, tb0 := calBuilds, themeBuilds
		cc0, tc0 := calCalls, themeCalls
		h.do(func() { tick.Set(1) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && (calCalls <= cc0 || themeCalls <= tc0) {
			t.Fatalf("expected callbacks to re-evaluate: cal=%d->%d theme=%d->%d", cc0, calCalls, tc0, themeCalls)
		}
		if !h.w.verifyNotify && (calBuilds != cb0 || themeBuilds != tb0) {
			t.Fatalf("fixed pointer inside Calendar/WithTheme should retain cache: calBuilds=%d->%d themeBuilds=%d->%d", cb0, calBuilds, tb0, themeBuilds)
		}
	})

	t.Run("FixedPointerSubscribesOwnValueRebuilds", func(t *testing.T) {
		var selfVal Value[int]
		selfVal.Set(3)
		builds := 0
		p := &localReactiveProbeComp{val: &selfVal, builds: &builds}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element { return p }),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := builds
		h.do(func() { selfVal.Set(9) })
		h.Settle()
		noErrors(t, h)
		if builds != b0+1 {
			t.Fatalf("reactive fixed pointer builds = %d, want %d", builds, b0+1)
		}
		if n := truthFindNode(h, "root/label"); n == nil || n.text != "9" {
			t.Fatalf("label = %+v, want 9", n)
		}
	})

	t.Run("SamePassDuplicateAccessSharesBuild", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		builds := 0
		p := &localRowProbeComp{model: m, noID: true, builds: &builds}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				List("ls", m, func(cx *Cx, _ int, i int) Element {
					_ = m.At(cx, i)
					return Div().Column().Child(p, p)
				}).RowHeight(40).Width(200).Height(96),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := builds
		h.do(func() { m.Set(0, 22) })
		h.Settle()
		noErrors(t, h)
		if builds != b0+1 {
			t.Fatalf("same-pass shared component builds = %d, want %d (once per pass)", builds, b0+1)
		}
		if row := truthFindNode(h, "root/ls/k"); row == nil || len(row.children) != 1 || len(row.children[0].children) != 2 ||
			row.children[0].children[0].text != "22" || row.children[0].children[1].text != "22" {
			t.Fatalf("unexpected row children: %+v", row)
		}
	})

	t.Run("RepaintInheritsListRowWithoutBuild", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		builds := 0
		p := &localRowProbeComp{model: m, builds: &builds}
		var bg Value[Color]
		bg.Set(RGB(0x112233))
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				List("ls", m, func(cx *Cx, _ int, i int) Element {
					_ = m.At(cx, i)
					return p
				}).RowHeight(32).Width(200).Height(64),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, bg.Get(pt))
				}).ID("cv").Size(20),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		b0 := builds
		h.do(func() { bg.Set(RGB(0x445566)) })
		h.Settle()
		noErrors(t, h)
		if builds != b0 {
			t.Fatalf("repaint called list row Build: %d -> %d", b0, builds)
		}
	})

	t.Run("ListRowNestedMemoAndForEachKeepContracts", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		subModel := NewModel(func(it localSubItem) string { return it.key }, localSubItem{"s0", "v1"}, localSubItem{"s1", "ok"})
		memoKey := 100
		outerBld, memoBld := 0, 0
		subRowBlds := map[string]*int{"s0": new(int), "s1": new(int)}
		comp := &localRowNestedComp{
			model:      m,
			memoKey:    &memoKey,
			subModel:   subModel,
			outerBld:   &outerBld,
			memoBld:    &memoBld,
			subRowBlds: subRowBlds,
		}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				List("ls", m, func(cx *Cx, _ int, i int) Element {
					_ = m.At(cx, i)
					return comp
				}).RowHeight(80).Width(220).Height(120),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. List row model update rebuilds fixed component comp, while nested Memo and ForEach inside Memo keep their caches.
		o0, m0, s0b0, s1b0 := outerBld, memoBld, *subRowBlds["s0"], *subRowBlds["s1"]
		h.do(func() { m.Set(0, 15) })
		h.Settle()
		noErrors(t, h)
		if outerBld != o0+1 {
			t.Fatalf("outer row component did not rebuild: %d -> %d", o0, outerBld)
		}
		if memoBld != m0 || (!h.w.verifyNotify && (*subRowBlds["s0"] != s0b0 || *subRowBlds["s1"] != s1b0)) {
			t.Fatalf("nested Memo/ForEach rebuilt on outer model change: memo=%d->%d s0=%d->%d s1=%d->%d", m0, memoBld, s0b0, *subRowBlds["s0"], s1b0, *subRowBlds["s1"])
		}
		if n := truthFindNode(h, "root/ls/k/nested/row-val"); n == nil || n.text != "15" {
			t.Fatalf("row-val = %+v, want 15", n)
		}

		// 2. Updating a single row in nested ForEach updates only that row while keeping Memo and sibling row cached.
		m1, s0b, s1b := memoBld, *subRowBlds["s0"], *subRowBlds["s1"]
		h.do(func() { subModel.Set(0, localSubItem{"s0", "v2"}) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && memoBld != m1 {
			t.Fatalf("nested ForEach row edit rebuilt Memo: %d -> %d", m1, memoBld)
		}
		if *subRowBlds["s0"] != s0b+1 || (!h.w.verifyNotify && *subRowBlds["s1"] != s1b) {
			t.Fatalf("nested ForEach row update mismatch: s0=%d->%d s1=%d->%d", s0b, *subRowBlds["s0"], s1b, *subRowBlds["s1"])
		}
		if n := truthFindNode(h, "root/ls/k/nested/memo-box/sub-fe/s0/sub-lbl"); n == nil || n.text != "v2" {
			t.Fatalf("sub row s0 = %+v, want v2", n)
		}
	})

	t.Run("SelectClosedUnselectedValueContentSkippedHoverOnce", func(t *testing.T) {
		valCalls := 0
		hoverCalls := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				SelectStrings("sel", []string{"one"}).
					ValueContent(func(*Cx, []string) Element {
						valCalls++
						return Text("custom")
					}).
					HoverStyle(func(s *Style) {
						hoverCalls++
						s.Width(120)
					}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			h.w.state("root/sel").setHovered(true)
			h.w.markPaintState("root/sel")
		})
		h.Settle()
		noErrors(t, h)
		if valCalls != 0 {
			t.Fatalf("ValueContent calls = %d, want 0", valCalls)
		}
		if hoverCalls != 1 {
			t.Fatalf("HoverStyle calls = %d, want 1", hoverCalls)
		}
		if n := truthFindNode(h, "root/sel"); n == nil || n.bounds.Width != 120 {
			t.Fatalf("hovered select width = %+v, want 120", n)
		}
	})

	t.Run("SelectSelectedValueContentEvaluatedHoverOnce", func(t *testing.T) {
		valCalls := 0
		hoverCalls := 0
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				SelectStrings("sel", []string{"one", "two"}).SelectedKey("one").
					ValueContent(func(cx *Cx, selected []string) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							valCalls++
						}
						return Text("pick:" + selected[0]).ID("val-lbl")
					}).
					HoverStyle(func(s *Style) {
						hoverCalls++
						s.Width(130)
					}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if valCalls == 0 {
			t.Fatal("expected ValueContent to execute for selected item")
		}
		h.do(func() {
			h.w.state("root/sel").setHovered(true)
			h.w.markPaintState("root/sel")
		})
		h.Settle()
		noErrors(t, h)
		if hoverCalls != 1 {
			t.Fatalf("Select outer HoverStyle calls = %d, want 1", hoverCalls)
		}
		if n := truthFindNode(h, "root/sel"); n == nil || n.bounds.Width != 130 {
			t.Fatalf("hovered select = %+v, want width 130", n)
		}
	})

	t.Run("SelectOpenOptionContentStyleClosureUpdates", func(t *testing.T) {
		var tag Value[string]
		tag.Set("v1")
		root := newView(func(cx *Cx) Element {
			tStr := tag.Get(cx)
			return Div().ID("root").Column().Child(
				SelectStrings("sel", []string{"alpha", "beta"}).SelectedKey("alpha").
					OptionContent(func(_ *Cx, item string, st OptionState) Element {
						bg := RGB(0x223344)
						if st.Highlighted {
							bg = RGB(0x556677)
						}
						return Div().ID("opt-" + item).Background(bg).Child(Text(tStr + ":" + item))
					}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if err := h.Click("root/sel"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		opts := h.Find("root/sel/options")
		if opts == nil || len(opts.Children) == 0 {
			t.Fatal("missing options")
		}
		rowID := opts.Children[0].ID + "/opt-alpha"
		if n := truthFindAnyNode(h, rowID); n == nil || len(n.children) == 0 || n.children[0].text != "v1:alpha" {
			t.Fatalf("option 0 initial = %+v", n)
		}
		h.do(func() { tag.Set("v2") })
		h.Settle()
		noErrors(t, h)
		if n := truthFindAnyNode(h, rowID); n == nil || len(n.children) == 0 || n.children[0].text != "v2:alpha" {
			t.Fatalf("option 0 updated = %+v, want v2:alpha", n)
		}
	})

	t.Run("CalendarDefaultDayNoLocalScope", func(t *testing.T) {
		targetDay := DateOf(2026, 6, 15)
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Calendar("cal", targetDay).OnChange(func(*Cx, Date) {}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		cellID := "root/cal/grid/" + targetDay.String()
		cell := truthFindNode(h, cellID)
		if cell == nil || cell.sourceDiv == nil {
			t.Fatalf("missing default calendar cell node %s", cellID)
		}
		if cell.sourceDiv.flags&divLocalChildren != 0 {
			t.Fatal("default Calendar day cell should not mark divLocalChildren")
		}
		h.do(func() {
			h.w.state(cellID).setHovered(true)
			h.w.markPaintState(cellID)
		})
		h.Settle()
		noErrors(t, h)
	})

	t.Run("CalendarCustomDayContentSeparatesCellAndContent", func(t *testing.T) {
		targetDay := DateOf(2026, 6, 15)
		var val Value[int]
		val.Set(1)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Calendar("cal", targetDay).OnChange(func(*Cx, Date) {}).DayContent(func(cx *Cx, d Date, _ DayState) Element {
					if d != targetDay {
						return Text(fmt.Sprint(d.Day()))
					}
					return Text(fmt.Sprintf("custom:%d", val.Get(cx))).ID("day-txt")
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		customID := "root/cal/grid/" + targetDay.String()
		staticID := "root/cal/grid/" + DateOf(2026, 6, 16).String()
		cNode := truthFindNode(h, customID)
		if cNode == nil || cNode.sourceDiv == nil || cNode.sourceDiv.flags&divLocalChildren == 0 {
			t.Fatalf("custom Calendar day cell missing divLocalChildren: %+v", cNode)
		}
		sNode := truthFindNode(h, staticID)
		if sNode != nil && sNode.sourceDiv != nil && sNode.sourceDiv.flags&divLocalChildren == 0 {
			t.Fatalf("DayContent non-nil static fallback day unexpectedly omitted localChild or check: %+v", sNode)
		}
		h.do(func() { val.Set(2) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, customID+"/day-txt"); n == nil || n.text != "custom:2" {
			t.Fatalf("day-txt = %+v, want custom:2", n)
		}
	})

	t.Run("RangeCalendarNilAndTypedNilDayContentNoFalseScope", func(t *testing.T) {
		dNil := DateOf(2026, 6, 14)
		dTypedNil := DateOf(2026, 6, 15)
		dCustom := DateOf(2026, 6, 16)
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				RangeCalendar("rc", DateRange{Start: dCustom, End: dCustom}).DayContent(func(_ *Cx, d Date, _ RangeDayState) Element {
					switch d {
					case dNil:
						return nil
					case dTypedNil:
						var typedNil *DivElement
						return typedNil
					case dCustom:
						return Text("mark").ID("mark")
					default:
						return Text(fmt.Sprint(d.Day()))
					}
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		for _, day := range []Date{dNil, dTypedNil} {
			cellID := "root/rc/grid/" + day.String()
			cn := truthFindNode(h, cellID+"/content")
			if cn != nil && cn.sourceDiv != nil && cn.sourceDiv.flags&divLocalChildren != 0 {
				t.Fatalf("nil/typed-nil RangeCalendar day %s wrongly set divLocalChildren", day)
			}
		}
		if n := truthFindNode(h, "root/rc/grid/"+dCustom.String()+"/content/mark"); n == nil || n.text != "mark" {
			t.Fatalf("custom RangeCalendar day = %+v, want mark", n)
		}
	})

	t.Run("ComboboxEditorAndGridViewLocalContentBoundaries", func(t *testing.T) {
		t.Run("Combobox", func(t *testing.T) {
			hoverCalls := 0
			var tag Value[string]
			tag.Set("a")
			var textVal Value[string]
			root := newView(func(cx *Cx) Element {
				tVal := tag.Get(cx)
				return Div().ID("root").Column().Child(
					Combobox("cb", textVal.Get(cx), []string{"alpha", "beta"}).
						OnChange(func(_ *Cx, s string) { textVal.Set(s) }).
						SuggestionContent(func(_ *Cx, i int, _ OptionState) Element {
							return Text(fmt.Sprintf("%s:%d", tVal, i)).ID(fmt.Sprintf("sug-%d", i))
						}).
						HoverStyle(func(s *Style) {
							hoverCalls++
							s.Width(180)
						}),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 220, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				h.w.state("root/cb").setHovered(true)
				h.w.markPaintState("root/cb")
			})
			h.Settle()
			noErrors(t, h)
			if hoverCalls != 1 {
				t.Fatalf("Combobox outer HoverStyle calls = %d, want 1", hoverCalls)
			}
			h.Focus("root/cb")
			must(t, h.Press("down"))
			h.do(func() { tag.Set("b") })
			h.Settle()
			noErrors(t, h)
			if n := truthFindAnyNode(h, "root/cb/suggestions/0/sug-0"); n == nil || n.text != "b:0" {
				t.Fatalf("combobox custom suggestion = %+v, want b:0", n)
			}
		})

		t.Run("EditorCompletion", func(t *testing.T) {
			hoverCalls := 0
			var tag Value[string]
			tag.Set("c1")
			var q Value[string]
			root := newView(func(cx *Cx) Element {
				tVal := tag.Get(cx)
				return Div().ID("root").Column().Child(
					Editor("ed", q.Get(cx)).Width(240).
						OnChange(func(_ *Cx, s string) { q.Set(s) }).
						Complete(func(_ *Cx, r *CompletionRequest) {
							r.Show([]Completion{{Label: "item0", To: r.Caret}})
						}).
						CompletionRow(func(_ *Cx, it Completion, _ bool) Element {
							return Text(tVal + ":" + it.Label).ID("crow")
						}).
						HoverStyle(func(s *Style) {
							hoverCalls++
							s.Width(250)
						}),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				h.w.state("root/ed").setHovered(true)
				h.w.markPaintState("root/ed")
			})
			h.Settle()
			noErrors(t, h)
			if hoverCalls != 1 {
				t.Fatalf("Editor outer HoverStyle calls = %d, want 1", hoverCalls)
			}
			if err := h.Click("root/ed"); err != nil {
				t.Fatal(err)
			}
			h.do(func() { tag.Set("c2") })
			h.Settle()
			noErrors(t, h)
			if n := truthFindNode(h, "root/ed/completions/0/crow"); n == nil || n.text != "c2:item0" {
				t.Fatalf("completion custom row = %+v, want c2:item0", n)
			}
		})

		t.Run("GridView", func(t *testing.T) {
			m := NewModel(func(s string) string { return s }, "g0", "g1")
			var ver Value[int]
			ver.Set(1)
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					GridView("gv", m, func(cx *Cx, it string, _ int) Element {
						return Text(fmt.Sprintf("%s:%d", it, ver.Get(cx))).ID("lbl")
					}).CellSize(80, 40).Width(200).Height(100),
				)
			})}
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() { ver.Set(2) })
			h.Settle()
			noErrors(t, h)
			if n := truthFindNode(h, "root/gv/g0/lbl"); n == nil || n.text != "g0:2" {
				t.Fatalf("GridView cell = %+v, want g0:2", n)
			}
		})
	})

	t.Run("WithThemeMemoHoverStyleResetsLocalKeepsAncestorPeak", func(t *testing.T) {
		// 1. Direct scope verification: enterCached zeroes local while retaining enclosing ancestor peak H.
		calls := 0
		d := Div().ID("mbox").Width(80).Height(30).HoverStyle(func(s *Style) {
			calls++
			s.Width(120)
		})
		owner := newView(func(*Cx) Element { return nil })
		n := &node{nodeBuild: &nodeBuild{id: "mbox", owner: owner, sourceDiv: d}}
		w := &windowRuntime{
			passSeq: 1,
			outputs: 4,
			views:   map[View]*viewEntry{owner: {view: owner, output: 1}},
			states:  map[string]*elemState{"mbox": {hovered: true}},
			paintStyles: map[string]preparedPaintStyle{
				"mbox": {source: n.nodeBuild, outputs: 5, base: d.style, state: divStyleState{Hovered: true}, theme: LightTheme(), style: Style{width: px(120)}},
			},
		}
		b := &builder{w: w, th: LightTheme()}
		ancestorPrev := b.enterLocal(0, "theme", "root/theme") // outputs=5 -> local=5, peak=5
		memoPrev := b.enterCached(2)                           // local=0, peak stays 5
		if b.localCallbackGen != 0 || b.enclosingOutput < 5 {
			t.Fatalf("enterCached inside WithTheme = (local=%d, peak=%d), want local=0 peak>=5", b.localCallbackGen, b.enclosingOutput)
		}
		got := b.divStyle(d, n, w.states["mbox"])
		if calls != 0 || got.width != px(120) {
			t.Fatalf("reusable style at peak<=5 rejected: calls=%d width=%v", calls, got.width)
		}
		b.restoreOutputScope(memoPrev)
		b.restoreOutputScope(ancestorPrev)

		// Advancing ancestor WithTheme output past p.outputs=5 must still invalidate after enterCached zeroes local.
		ancestorPrev = b.enterLocal(0, "theme", "root/theme") // outputs=6 -> peak=6 > 5
		memoPrev = b.enterCached(2)                           // local=0, peak=6
		if b.localCallbackGen != 0 || b.outputPeak(owner) != 6 {
			t.Fatalf("advanced ancestor outputPeak = %d (local=%d), want peak=6 local=0", b.outputPeak(owner), b.localCallbackGen)
		}
		got = b.divStyle(d, n, w.states["mbox"])
		if calls != 1 || got.width != px(120) {
			t.Fatalf("stale style with ancestor H=6 > 5 was not invalidated: calls=%d", calls)
		}
		b.restoreOutputScope(memoPrev)
		b.restoreOutputScope(ancestorPrev)

		// 2. End-to-end headless: WithTheme re-running in fallback invalidates prepared HoverStyle inside Memo.
		var themeTick Value[int]
		var memoKey Value[int]
		memoKey.Set(1)
		liveCalls := 0
		boxEl := Div().ID("mbox").Width(80).Height(30).HoverStyle(func(s *Style) {
			liveCalls++
			s.Width(120)
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = themeTick.Get(cx)
					return Memo(memoKey.Get(cx), func(*Cx) Element {
						return boxEl
					})
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			h.w.state("root/mbox").setHovered(true)
			h.w.markPaintState("root/mbox")
		})
		h.Settle()
		noErrors(t, h)
		// Fallback full build re-evaluates uncached WithTheme (advancing ancestor H past repaint snapshot),
		// so HoverStyle must re-evaluate to 2 rather than falsely skipping via Memo's local=0.
		if liveCalls < 2 {
			t.Fatalf("expected ancestor WithTheme re-execution to invalidate prepared style across Memo: liveCalls=%d", liveCalls)
		}
		h.do(func() {
			themeTick.Set(1)
			memoKey.Set(2)
		})
		h.Settle()
		noErrors(t, h)
	})

	t.Run("SiblingLocalCallbacksDoNotCrossContaminate", func(t *testing.T) {
		var leftTick Value[int]
		rightHoverCalls := 0
		switched := false
		rightHover := Div().ID("right-box").Width(80).Height(30).HoverStyle(func(s *Style) {
			rightHoverCalls++
			s.Width(110)
		}).OnSizeChange(func(_ *Cx, sz Size) {
			// Force a second full layout pass inside the SAME fallback produceFrame
			// so preceding sibling WithTheme advances w.outputs twice before rightHover builds.
			if sz.Width == 110 && !switched {
				switched = true
				leftTick.Set(1)
			}
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					return Text(fmt.Sprintf("L:%d", leftTick.Get(cx))).ID("left-txt")
				}),
				rightHover,
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			h.w.state("root/right-box").setHovered(true)
			h.w.markPaintState("root/right-box")
		})
		h.Settle()
		noErrors(t, h)
		if !switched {
			t.Fatal("expected multi-pass fallback rebuild to re-run preceding WithTheme sibling")
		}
		if rightHoverCalls != 1 {
			t.Fatalf("preceding sibling local callback polluted following sibling prepared style: calls=%d, want 1", rightHoverCalls)
		}
		if n := truthFindNode(h, "root/left-txt"); n == nil || n.text != "L:1" {
			t.Fatalf("left-txt = %+v, want L:1", n)
		}
	})

	t.Run("UnrelatedSiblingViewRenderKeepsPreparedStyle", func(t *testing.T) {
		var aTick, bTick Value[int]
		hoverCallsA := 0
		triggered := false
		boxA := Div().ID("boxA").Width(80).Height(30).HoverStyle(func(s *Style) {
			hoverCallsA++
			s.Width(120)
		}).OnSizeChange(func(_ *Cx, sz Size) {
			// During repaint fallback's first pass, dirty sibling viewB and a sibling WithTheme in viewA
			// so pass 2 advances w.outputs past p.outputs while viewA's own output remains <= p.outputs.
			if sz.Width == 120 && !triggered {
				triggered = true
				bTick.Set(1)
				aTick.Set(1)
			}
		})
		viewA := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("va").Column().Child(
				boxA,
				WithTheme(nil, func(cx *Cx) Element {
					return Text(fmt.Sprint(aTick.Get(cx))).ID("a-lbl")
				}),
			)
		})}
		viewB := newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(bTick.Get(cx))).ID("b-lbl")
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(Embed(viewA), Embed(viewB))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			h.w.state("root/va/boxA").setHovered(true)
			h.w.markPaintState("root/va/boxA")
		})
		h.Settle()
		noErrors(t, h)
		if !triggered {
			t.Fatal("expected second pass in fallback produceFrame")
		}
		if hoverCallsA != 1 {
			t.Fatalf("unrelated sibling view invalidated boxA prepared style: hoverCallsA=%d, want 1", hoverCallsA)
		}
	})

	t.Run("WithThemeAnchoredContentStyleRestoresDecl", func(t *testing.T) {
		var tick Value[int]
		colors := []Color{RGB(0x224466), RGB(0x883344)}
		popup := Div().ID("pop").Width(60).Height(20)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					i := tick.Get(cx) % 2
					return Div().ID("anchor").Width(40).Height(20).Child(
						Anchored(
							Div().ID("pop-wrap").HoverStyle(func(s *Style) {
								s.Background(colors[i])
							}).Child(popup, Text(fmt.Sprint(tick.Get(cx))).ID("pop-txt")),
						).Position(10, 10),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			h.w.state("root/anchor/pop-wrap").setHovered(true)
			h.w.markPaintState("root/anchor/pop-wrap")
		})
		h.Settle()
		noErrors(t, h)
		var bg0, bg1 Color
		h.do(func() {
			if n := h.w.presented.byID.get("root/anchor/pop-wrap"); n != nil {
				bg0 = h.w.presented.effectiveStyle(n).bg
			}
		})
		if bg0 != colors[0] {
			t.Fatalf("initial popup effective bg = %+v, want %v", bg0, colors[0])
		}
		h.do(func() { tick.Set(1) })
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			if n := h.w.presented.byID.get("root/anchor/pop-wrap"); n != nil {
				bg1 = h.w.presented.effectiveStyle(n).bg
			}
		})
		if bg1 != colors[1] {
			t.Fatalf("updated popup effective bg = %+v, want %v", bg1, colors[1])
		}
	})

	t.Run("NestedLayersKeepRespectiveDeclSources", func(t *testing.T) {
		var outerVal, innerVal Value[int]
		outerVal.Set(1)
		innerVal.Set(10)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					ov := outerVal.Get(cx)
					return Div().ID("outer-anchor").Width(40).Height(20).Child(
						Anchored(
							Div().ID("outer-layer").Column().Child(
								Text(fmt.Sprintf("o:%d", ov)).ID("outer-txt"),
								WithTheme(nil, func(cx *Cx) Element {
									iv := innerVal.Get(cx)
									return Div().ID("inner-anchor").Width(30).Height(20).Child(
										Anchored(Text(fmt.Sprintf("i:%d", iv)).ID("inner-txt")).Position(10, 10),
									)
								}),
							),
						).Position(5, 5),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() { innerVal.Set(20) })
		h.Settle()
		h.do(func() { outerVal.Set(2) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindAnyNode(h, "root/outer-anchor/outer-layer/outer-txt"); n == nil || n.text != "o:2" {
			t.Fatalf("outer-txt = %+v, want o:2", n)
		}
		if n := truthFindAnyNode(h, "root/outer-anchor/outer-layer/inner-anchor/inner-txt"); n == nil || n.text != "i:20" {
			t.Fatalf("inner-txt = %+v, want i:20", n)
		}
	})

	t.Run("SiblingLayersLocalAndStaticIsolated", func(t *testing.T) {
		var localTick Value[int]
		staticHoverCalls := 0
		staticBox := Div().ID("static-pop").Width(70).Height(20).HoverStyle(func(s *Style) {
			staticHoverCalls++
			s.Width(110)
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					return Div().ID("a-local").Width(40).Height(20).Child(
						Anchored(Text(fmt.Sprint(localTick.Get(cx))).ID("local-pop")).Position(10, 40),
					)
				}),
				Div().ID("a-static").Width(40).Height(20).Child(Anchored(staticBox).Position(10, 10)),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		// Preceding local layer runs first in both main tree and buildLayers during hover fallback;
		// restoring scope after the local layer preserves prepared style reuse for static-pop.
		h.do(func() {
			h.w.state("root/a-static/static-pop").setHovered(true)
			h.w.markPaintState("root/a-static/static-pop")
		})
		h.Settle()
		noErrors(t, h)
		if staticHoverCalls != 1 {
			t.Fatalf("initial staticHoverCalls = %d, want 1", staticHoverCalls)
		}
		h.do(func() { localTick.Set(2) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindAnyNode(h, "root/a-local/local-pop"); n == nil || n.text != "2" {
			t.Fatalf("local-pop = %+v, want 2", n)
		}
	})

	t.Run("ToolbarOverflowPlaceholderPreservesDecl", func(t *testing.T) {
		dark := DarkTheme()
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(dark, func(*Cx) Element {
					return Div().ID("tb-box").Width(160).Child(
						Toolbar("tb").Label("Tools").Child(
							Button("b1", "AlphaLongAction"),
							Button("b2", "BetaLongAction"),
						),
					)
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if err := h.Click("root/tb-box/tb/overflow"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)

		var errMsg string
		h.do(func() {
			f := h.w.presented
			c := h.w.views[root].build
			tbNode := f.byID.get("root/tb-box/tb")
			moreNode := f.byID.get("root/tb-box/tb/overflow")
			ms := h.w.states[moreNode.id].menu
			placeholder := deferredLayer{
				owner:  root,
				anchor: moreNode,
				scope:  "root/tb-box/tb/overflow",
				ctx:    h.w.buildContextSet().root,
				theme:  f.rootTheme,
			}
			placeholder.setDeclScope(outputScope{peak: 42, local: 17, flags: outputFresh})
			cand := &frame{
				root:        f.root,
				rootTheme:   f.rootTheme,
				themeScopes: f.themeScopes,
				byID:        f.byID,
			}
			b := &builder{
				w:        h.w,
				tree:     h.w.tree,
				f:        cand,
				ids:      map[string]*node{},
				th:       f.rootTheme,
				ctx:      h.w.buildContextSet().root,
				toolbars: []builtToolbar{{meta: c.toolbars[0], tbNode: tbNode, openMS: ms}},
				layers:   []deferredLayer{placeholder},
			}
			b.enqueueOpenToolbarOverflowLayers(0, 0)
			if len(b.layers) != 1 {
				errMsg = fmt.Sprintf("layers=%d, want 1", len(b.layers))
				return
			}
			wantDecl := outputScope{peak: 42, local: 17, flags: outputFresh}
			if b.layers[0].declScope() != wantDecl {
				errMsg = fmt.Sprintf("replaced layer decl = %+v, want %+v", b.layers[0].declScope(), wantDecl)
			}
		})
		if errMsg != "" {
			t.Fatal(errMsg)
		}
	})

	t.Run("LayerUncachedMemoAndForEachKeyOrder", func(t *testing.T) {
		var memoVal Value[int]
		memoVal.Set(10)
		m := NewModel(func(s string) string { return s }, "a", "b")
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					mv := memoVal.Get(cx)
					return Div().ID("anchor").Width(40).Height(20).Child(
						Anchored(
							Div().ID("panel").Column().Child(
								Memo(mv, func(*Cx) Element { return Text(fmt.Sprintf("lm:%d", mv)).ID("lm") }),
								ForEach(m, func(_ *Cx, k string) Element { return Text(k).ID("k") }).ID("lfe"),
							),
						).Position(10, 10),
					)
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() {
			memoVal.Set(15)
			m.Swap(0, 1)
		})
		h.Settle()
		noErrors(t, h)
		if n := truthFindAnyNode(h, "root/anchor/panel/lm"); n == nil || n.text != "lm:15" {
			t.Fatalf("layer uncached memo = %+v, want lm:15", n)
		}
		if panel := truthFindAnyNode(h, "root/anchor/panel"); panel == nil || len(panel.children) < 3 || panel.children[1].text != "b" || panel.children[2].text != "a" {
			t.Fatalf("layer uncached ForEach rows = %+v", panel)
		}
	})

	t.Run("ElemMemoSamePointerDifferentLocalOutputAndLocalChildren", func(t *testing.T) {
		shared := Div().ID("card").Width(100).Height(24).Child(Text("fixed").ID("txt"))
		var tick Value[int]
		var targetDay = DateOf(2026, 6, 15)
		var dayVal Value[int]
		dayVal.Set(1)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = tick.Get(cx)
					return shared
				}),
				Div().ID("cal-wrap").Child(
					Calendar("cal", targetDay).DayContent(func(cx *Cx, d Date, _ DayState) Element {
						if d != targetDay {
							return Text(fmt.Sprint(d.Day()))
						}
						return Text(fmt.Sprint(dayVal.Get(cx))).ID("dlbl")
					}),
				),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 480, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		var memoOut0, memoOut1 uint64
		var wrapMemoNil bool
		h.do(func() {
			n := h.w.presented.byID.get("root/card")
			if n == nil || n.memo == nil {
				return
			}
			memoOut0 = n.memo.output
			wrap := h.w.presented.byID.get("root/cal-wrap")
			wrapMemoNil = wrap != nil && wrap.memo == nil
		})
		if memoOut0 == 0 {
			t.Fatal("expected card to create an elemMemo")
		}
		if !wrapMemoNil {
			t.Fatal("ancestor wrapping divLocalChildren must not create elemMemo")
		}
		h.do(func() {
			tick.Set(1)
			dayVal.Set(2)
		})
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			if n := h.w.presented.byID.get("root/card"); n != nil && n.memo != nil {
				memoOut1 = n.memo.output
			}
		})
		if memoOut1 == memoOut0 || memoOut1 == 0 {
			t.Fatalf("elemMemo did not update output across local callbacks: %d -> %d", memoOut0, memoOut1)
		}
		if n := truthFindNode(h, "root/cal-wrap/cal/grid/"+targetDay.String()+"/dlbl"); n == nil || n.text != "2" {
			t.Fatalf("dlbl = %+v, want 2", n)
		}
	})

	t.Run("WithThemeSliceTableSameLenDifferentOrderRemapsHeights", func(t *testing.T) {
		type rowItem struct {
			key string
			msg string
		}
		shortItem := rowItem{key: "short", msg: "hi"}
		tallItem := rowItem{key: "tall", msg: strings.Repeat("long wrapped message ", 10)}
		var flip Value[bool]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					items := []rowItem{shortItem, tallItem}
					if flip.Get(cx) {
						items[0], items[1] = items[1], items[0]
					}
					return Table("tbl", Slice(items, func(it rowItem) string { return it.key }),
						TextCol("msg", "Msg", func(it rowItem) string { return it.msg }).Width(120).Wrap(0),
					).Width(180).Height(220)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 260, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var hShort0, hTall0 float32
		h.do(func() {
			st := h.w.states["root/tbl/rows"]
			if st != nil && st.rows != nil {
				hShort0 = st.rows.byKey["short"].h
				hTall0 = st.rows.byKey["tall"].h
			}
		})
		if hShort0 <= 0 || hTall0 <= hShort0 {
			t.Fatalf("expected tall row > short row: short=%v tall=%v", hShort0, hTall0)
		}

		h.do(func() { flip.Set(true) })
		h.Settle()
		noErrors(t, h)

		var hRow0, hRow1, slotH0, slotH1 float32
		h.do(func() {
			nTall := h.w.presented.byID.get("root/tbl/rows/tall")
			nShort := h.w.presented.byID.get("root/tbl/rows/short")
			if nTall != nil {
				hRow0 = nTall.bounds.Height
			}
			if nShort != nil {
				hRow1 = nShort.bounds.Height
			}
			if st := h.w.states["root/tbl/rows"]; st != nil && st.rows != nil && len(st.rows.h) >= 2 {
				slotH0, slotH1 = st.rows.h[0], st.rows.h[1]
			}
		})
		if hRow0 != hTall0 || hRow1 != hShort0 || slotH0 != hTall0 || slotH1 != hShort0 {
			t.Fatalf("Slice Table row heights after flip = nodes(tall:%v, short:%v) slots(%v, %v), want (%v, %v)", hRow0, hRow1, slotH0, slotH1, hTall0, hShort0)
		}
	})

	t.Run("ControlledTextInWithThemeRejectsSameProp", func(t *testing.T) {
		var val Value[string]
		val.Set("ac")
		var trigger Value[int]
		accept := true
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = trigger.Get(cx)
					return TextField("tf", val.Get(cx)).Width(200).OnChange(func(_ *Cx, s string) {
						if accept {
							val.Set(s)
						} else {
							trigger.Set(trigger.value + 1)
						}
					})
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		const id = "root/tf"
		h.Focus(id)
		must(t, h.Press("left"))
		h.Type("b")
		if txt, caret, anchor := h.FieldText(id); txt != "abc" || caret != 2 || anchor != 2 || val.value != "abc" {
			t.Fatalf("mid-insert in WithTheme: text=%q caret=%d anchor=%d val=%q, want \"abc\" 2/2", txt, caret, anchor, val.value)
		}
		must(t, h.Press("right"))
		h.Type("!")
		must(t, h.Press("mod-z"))
		if txt, caret, _ := h.FieldText(id); txt != "abc" || caret != 3 {
			t.Fatalf("after undo in WithTheme: text=%q caret=%d, want \"abc\" 3", txt, caret)
		}
		must(t, h.Press("left"))
		accept = false
		h.Type("x")
		if txt, caret, anchor := h.FieldText(id); txt != "abc" || caret != 2 || anchor != 2 {
			t.Fatalf("after rejection in WithTheme: text=%q caret=%d anchor=%d, want \"abc\" 2/2", txt, caret, anchor)
		}
		h.do(func() {
			ed := h.w.states[id].edit
			if len(ed.undo) != 1 || len(ed.redo) != 1 {
				t.Errorf("undo=%d redo=%d, want 1/1", len(ed.undo), len(ed.redo))
			}
		})
		accept = true
		must(t, h.Press("mod-shift-z"))
		if txt, _, _ := h.FieldText(id); txt != "abc!" {
			t.Fatalf("redo after rejection = %q, want \"abc!\"", txt)
		}
		noErrors(t, h)
	})

	t.Run("RepaintAfterFailedCandidateUsesLastCommittedTape", func(t *testing.T) {
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failCandidate atomic.Bool
		themeCalls := 0

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					if !cx.w.verifying() && !cx.w.rechecking {
						themeCalls++
					}
					c := Div().ID("local-box").Column().Child(
						Memo("m", func(*Cx) Element { return Text("ok").ID("m-lbl") }),
					)
					if failCandidate.Load() {
						c.Child(Div().ID("dup"), Div().ID("dup"))
					}
					return c
				}),
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 20, 20, paintColor.Get(p))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var (
			prevPresented     *frame
			prevTape          *verifyBuildTape
			prevCommittedPass uint64
			prevOutput        uint64
		)
		h.do(func() {
			prevPresented = h.w.presented
			prevTape = prevPresented.verifyBuild
			prevCommittedPass = h.w.committedPass
			prevOutput = h.w.views[root].output
		})
		themeCalls0 := themeCalls

		// Inject duplicate ID failure while preserving Render output via dropViewBuild.
		h.do(func() {
			failCandidate.Store(true)
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()

		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate") {
			t.Fatalf("expected exactly 1 duplicate ID error, got %v", errs)
		}
		if themeCalls <= themeCalls0 {
			t.Fatalf("expected WithTheme callback to execute during failing build (%d -> %d)", themeCalls0, themeCalls)
		}

		var failedPassSeq uint64
		var failedCheckErr string
		h.do(func() {
			switch {
			case h.w.presented != prevPresented:
				failedCheckErr = "failed build replaced presented frame"
			case h.w.presented.verifyBuild != prevTape:
				failedCheckErr = "failed build replaced verifyBuild tape"
			case h.w.committedPass != prevCommittedPass:
				failedCheckErr = fmt.Sprintf("committedPass changed on failed build: %d -> %d", prevCommittedPass, h.w.committedPass)
			case h.w.views[root].output != prevOutput:
				failedCheckErr = fmt.Sprintf("root output changed on failed build: %d -> %d", prevOutput, h.w.views[root].output)
			case h.w.repaintBlocked:
				failedCheckErr = "unexpected repaintBlocked after non-component duplicate ID failure"
			case h.w.needsFrame:
				failedCheckErr = "unexpected needsFrame after failed build rollback"
			}
			failedPassSeq = h.w.passSeq
		})
		if failedCheckErr != "" {
			t.Fatal(failedCheckErr)
		}

		themeCallsAfterFail := themeCalls
		failCandidate.Store(false)
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()

		if errsAfter := h.Errors(); len(errsAfter) != 1 {
			t.Fatalf("expected no new errors on post-failure repaint, got %v", errsAfter[1:])
		}
		var repaintErr string
		h.do(func() {
			switch {
			case h.w.presented == prevPresented:
				repaintErr = "expected new presented frame after repaint"
			case !h.w.presented.repainted:
				repaintErr = "expected real repaint (repainted == true)"
			case h.w.passSeq != failedPassSeq:
				repaintErr = fmt.Sprintf("repaint unexpectedly advanced passSeq: %d -> %d", failedPassSeq, h.w.passSeq)
			case h.w.committedPass != prevCommittedPass:
				repaintErr = fmt.Sprintf("repaint unexpectedly advanced committedPass: %d -> %d", prevCommittedPass, h.w.committedPass)
			case h.w.presented.verifyBuild != prevTape:
				repaintErr = "repaint replaced initial verifyBuild tape"
			}
		})
		if repaintErr != "" {
			t.Fatal(repaintErr)
		}
		if themeCalls != themeCallsAfterFail {
			t.Fatalf("repaint unexpectedly re-evaluated WithTheme callback: %d -> %d", themeCallsAfterFail, themeCalls)
		}
		if n := truthFindNode(h, "root/local-box/m-lbl"); n == nil || n.text != "ok" {
			t.Fatalf("m-lbl = %+v, want ok", n)
		}
	})
}

type truthListComp struct {
	ComponentBase
	model  *Model[int]
	builds *int
}

func (c *truthListComp) Build(cx *Cx) Element {
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(c.model.Item(0))).ID("lbl")
}

type truthHostComp struct {
	ComponentBase
	text      *string
	builds    *int
	readTheme bool
}

func (c *truthHostComp) Build(cx *Cx) Element {
	if c.readTheme {
		_ = cx.Theme()
	}
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Text(*c.text).ID("lbl")
}

type truthKeyBox struct{ seq int }

type truthThemeKeyComp struct {
	ComponentBase
	failOnDark *atomic.Bool
	takeExtra  bool
	panicAfter bool
	seed       int
	ptrSeen    **truthKeyBox
	builds     *int
}

func (c *truthThemeKeyComp) Build(cx *Cx) Element {
	th := cx.Theme()
	isDark := themesEqual(th, DarkTheme())
	if isDark && c.failOnDark != nil && c.failOnDark.Load() {
		if c.takeExtra {
			ek := KeyedState[truthKeyBox](cx, "extra")
			ek.seq = 777
		}
		if c.panicAfter {
			ks := KeyedState[truthKeyBox](cx, "ks")
			ks.seq = c.seed
		}
		panic("pre-write panic in themed component")
	}
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	ks := KeyedState[truthKeyBox](cx, "ks")
	if ks.seq == 0 {
		ks.seq = c.seed
	}
	if c.ptrSeen != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.ptrSeen = ks
	}
	return Text(fmt.Sprintf("k:%d", ks.seq)).ID("lbl")
}

type truthOrphanKeyComp struct {
	ComponentBase
	doPanic *atomic.Bool
}

func (c *truthOrphanKeyComp) Build(cx *Cx) Element {
	st := KeyedState[truthKeyBox](cx, "newk")
	st.seq = 91
	if c.doPanic != nil && c.doPanic.Load() {
		panic("orphan component panic after KeyedState")
	}
	return Text("new-ok").ID("orphan-lbl")
}

type truthValSubComp struct {
	ComponentBase
	id     string
	val    *Value[int]
	builds *int
}

func (c *truthValSubComp) Build(cx *Cx) Element {
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprintf("%s:%d", c.id, c.val.Get(cx))).ID(c.id)
}

type truthValComp struct {
	id  string
	val *Value[int]
	seq *int
}

func (c truthValComp) isElement() {}
func (c truthValComp) component() {}
func (c truthValComp) Build(cx *Cx) Element {
	*c.seq++
	return Text(fmt.Sprintf("%s:%d", c.id, c.val.Get(cx))).ID(c.id)
}

type localScopeProbeComp struct {
	ComponentBase
	onBuild func(b *builder)
}

func (c *localScopeProbeComp) Build(cx *Cx) Element {
	if c.onBuild != nil && !cx.w.verifying() && !cx.w.rechecking && cx.w.activeBuilder != nil {
		c.onBuild(cx.w.activeBuilder)
	}
	return nil
}

type localNamedReactiveProbeComp struct {
	ComponentBase
	id     string
	val    *Value[int]
	builds *int
}

func (c *localNamedReactiveProbeComp) Build(cx *Cx) Element {
	if c.builds != nil && !cx.w.verifying() && !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprintf("%s:%d", c.id, c.val.Get(cx))).ID(c.id)
}

type localCallbackComp struct {
	ComponentBase
	buildFn func(cx *Cx) Element
}

func (c *localCallbackComp) Build(cx *Cx) Element {
	return c.buildFn(cx)
}

func TestLocalOutputLayerFailureAndScopeMatrix(t *testing.T) {
	t.Run("WithThemeMemoAnchoredLongWrapTableRemapsAndKeepsAnchor", func(t *testing.T) {
		type rowItem struct {
			key string
			msg string
		}
		items := make([]rowItem, 24)
		for i := range items {
			msg := fmt.Sprintf("short-%02d", i)
			if i == 1 || i >= 4 && i <= 14 {
				msg = strings.Repeat(fmt.Sprintf("wrapped-%02d ", i), 9)
			}
			items[i] = rowItem{key: fmt.Sprintf("r%02d", i), msg: msg}
		}
		var themeTick, memoKey Value[int]
		memoKey.Set(1)
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = themeTick.Get(cx)
					return Memo(memoKey.Get(cx), func(*Cx) Element {
						return Div().ID("anchor").Width(40).Height(20).Child(
							Anchored(
								Table("tbl", Slice(items, func(it rowItem) string { return it.key }),
									TextCol("msg", "Msg", func(it rowItem) string { return it.msg }).Width(120).Wrap(0),
								).Width(180).Height(120),
							).Position(10, 10),
						)
					})
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var hR0, hR1 float32
		h.do(func() {
			st := h.w.states["root/anchor/tbl/rows"]
			if st != nil && st.rows != nil {
				hR0 = st.rows.byKey["r00"].h
				hR1 = st.rows.byKey["r01"].h
			}
		})
		if hR0 <= 0 || hR1 <= hR0 {
			t.Fatalf("expected r01 wrapped taller than r00: r00=%v r01=%v", hR0, hR1)
		}

		for range 5 {
			if err := h.Scroll("root/anchor/tbl/rows", 60); err != nil {
				t.Fatal(err)
			}
		}
		noErrors(t, h)

		var anchorBefore string
		var scrollYBefore float32
		h.do(func() {
			st := h.w.states["root/anchor/tbl/rows"]
			anchorBefore = st.rows.anchor.key
			scrollYBefore = st.scroll.Y
		})
		if anchorBefore == "" || anchorBefore == "r00" || anchorBefore == "r01" {
			t.Fatalf("expected scroll anchor past r00/r01, got %q (scrollY=%v)", anchorBefore, scrollYBefore)
		}

		// Swap out-of-viewport measured rows r00 and r01 while updating WithTheme and Memo key.
		h.do(func() {
			items[0], items[1] = items[1], items[0]
			themeTick.Set(1)
			memoKey.Set(2)
		})
		h.Settle()
		noErrors(t, h)

		var hSlot0, hSlot1, scrollYAfter float32
		var anchorAfter string
		h.do(func() {
			st := h.w.states["root/anchor/tbl/rows"]
			hSlot0 = st.rows.h[0]
			hSlot1 = st.rows.h[1]
			anchorAfter = st.rows.anchor.key
			scrollYAfter = st.scroll.Y
		})
		if hSlot0 != hR1 || hSlot1 != hR0 {
			t.Fatalf("out-of-viewport row heights not remapped by key: got (%v, %v), want (%v, %v)", hSlot0, hSlot1, hR1, hR0)
		}
		if anchorAfter != anchorBefore || scrollYAfter != scrollYBefore {
			t.Fatalf("scroll anchor drifted: (%q, %v) -> (%q, %v)", anchorBefore, scrollYBefore, anchorAfter, scrollYAfter)
		}
	})

	t.Run("HighLowSiblingAndNestedLayersIndependentPeaks", func(t *testing.T) {
		type rowItem struct {
			key string
			msg string
		}
		highRows := []rowItem{{"a", "short"}, {"b", strings.Repeat("tall ", 8)}}
		lowRows := []rowItem{{"x", "short"}, {"y", strings.Repeat("tall ", 8)}}
		var highTick, nestedTick, highMemoKey, lowMemoKey Value[int]
		highMemoKey.Set(1)
		lowMemoKey.Set(1)
		lowHoverCalls := 0
		var lowProbePeak uint64
		var lowProbeLocal uint64
		var lowProbeDynamic bool
		lowBtn := Div().ID("low-hover").Width(80).Height(24).HoverStyle(func(s *Style) {
			lowHoverCalls++
			s.Width(100)
		})
		lowProbeComp := &localScopeProbeComp{onBuild: func(b *builder) {
			lowProbeLocal = b.localCallbackGen
			lowProbeDynamic = b.dynamicLower()
			lowProbePeak = b.outputPeak(nil)
		}}
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			hk := highMemoKey.Get(cx)
			lk := lowMemoKey.Get(cx)
			return Div().ID("root").Column().Child(
				Memo(hk, func(cx *Cx) Element {
					hv := highTick.Get(cx)
					return Div().ID("high-a").Width(40).Height(20).Child(
						Anchored(
							WithTheme(nil, func(cx *Cx) Element {
								return Div().ID("high-panel").Column().Child(
									Text(fmt.Sprint(hv)).ID("high-txt"),
									Div().ID("nested-a").Width(30).Height(20).Child(
										Anchored(
											Table("nh-tbl", Slice(highRows, func(it rowItem) string { return it.key }),
												TextCol("m", "M", func(it rowItem) string { return it.msg }).Width(100).Wrap(0),
											).Width(150).Height(100),
										).Position(15, 15),
									),
								)
							}),
						).Position(5, 5),
					)
				}),
				Memo(lk, func(*Cx) Element {
					return Div().ID("low-a").Width(40).Height(20).Child(
						Anchored(
							Div().ID("low-panel").Column().Child(
								lowBtn,
								lowProbeComp,
								Table("low-tbl", Slice(lowRows, func(it rowItem) string { return it.key }),
									TextCol("m", "M", func(it rowItem) string { return it.msg }).Width(100).Wrap(0),
								).Width(150).Height(100),
							),
						).Position(5, 60),
					)
				}),
				Div().ID("mid-a").Width(40).Height(20).Child(
					WithTheme(nil, func(cx *Cx) Element {
						return Anchored(Text(fmt.Sprint(nestedTick.Get(cx))).ID("mid-txt")).Position(5, 120)
					}),
				),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 260, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var lowSrc0 any
		var lowSrcU0 uint64
		var lowMemoOut0 uint64
		h.do(func() {
			lowSrc0 = h.w.states["root/low-a/low-panel/low-tbl/rows"].rows.src
			lowSrcU0, _ = lowSrc0.(uint64)
			for k, slot := range h.w.skipSlots {
				if k.owner == h.w.views[root] && k.index == 1 {
					lowMemoOut0 = slot.committedComp.output
				}
			}
			h.w.state("root/low-a/low-panel/low-hover").setHovered(true)
			h.w.markPaintState("root/low-a/low-panel/low-hover")
		})
		if lowProbeLocal != 0 || lowProbeDynamic {
			t.Fatalf("low sibling layer scope polluted: local=%d dynamic=%v, want local=0 dynamic=false", lowProbeLocal, lowProbeDynamic)
		}
		if lowMemoOut0 == 0 || lowSrcU0 != lowMemoOut0 || lowProbePeak == 0 || lowProbePeak > lowMemoOut0 {
			t.Fatalf("low Table src initial peak mismatch: src=%#v (%T) lowMemoOut=%d probePeak=%d", lowSrc0, lowSrc0, lowMemoOut0, lowProbePeak)
		}
		h.Settle()
		noErrors(t, h)
		if lowHoverCalls != 1 {
			t.Fatalf("low sibling layer HoverStyle calls = %d, want 1", lowHoverCalls)
		}

		h.do(func() {
			highTick.Set(3)
			nestedTick.Set(7)
		})
		h.Settle()
		noErrors(t, h)

		var lowSrc1 any
		h.do(func() {
			lowSrc1 = h.w.states["root/low-a/low-panel/low-tbl/rows"].rows.src
		})
		if lowSrc1 != lowSrc0 {
			t.Fatalf("high/nested layers polluted low sibling Table src: %v -> %v", lowSrc0, lowSrc1)
		}
		if n := truthFindAnyNode(h, "root/high-a/high-panel/high-txt"); n == nil || n.text != "3" {
			t.Fatalf("high layer text = %+v, want 3", n)
		}
		if n := truthFindAnyNode(h, "root/mid-a/mid-txt"); n == nil || n.text != "7" {
			t.Fatalf("mid layer text = %+v, want 7", n)
		}
		if nh := truthFindAnyNode(h, "root/high-a/high-panel/nested-a/nh-tbl/rows"); nh == nil {
			t.Fatalf("nested high layer Table missing")
		} else {
			var nhRowCount int
			h.do(func() {
				if st := h.w.states["root/high-a/high-panel/nested-a/nh-tbl/rows"]; st != nil && st.rows != nil {
					nhRowCount = len(st.rows.h)
				}
			})
			if nhRowCount != 2 {
				t.Fatalf("nested high Table row count = %d, want 2", nhRowCount)
			}
		}

		// Updating lowMemoKey updates low Table's Slice output peak without polluting or failing verify.
		h.do(func() { lowMemoKey.Set(2) })
		h.Settle()
		noErrors(t, h)
		var lowSrc2 any
		var lowSrcU2, lowMemoOut2 uint64
		h.do(func() {
			lowSrc2 = h.w.states["root/low-a/low-panel/low-tbl/rows"].rows.src
			lowSrcU2, _ = lowSrc2.(uint64)
			for k, slot := range h.w.skipSlots {
				if k.owner == h.w.views[root] && k.index == 1 {
					lowMemoOut2 = slot.committedComp.output
				}
			}
		})
		if lowMemoOut2 <= lowMemoOut0 || lowSrcU2 != lowMemoOut2 || lowProbePeak != lowMemoOut2 {
			t.Fatalf("low Memo update failed to advance Slice peak: old=%d newSrc=%v newMemo=%d probePeak=%d", lowSrcU0, lowSrc2, lowMemoOut2, lowProbePeak)
		}
		if lowProbeLocal != 0 || lowProbeDynamic {
			t.Fatalf("low sibling layer scope polluted after update: local=%d dynamic=%v", lowProbeLocal, lowProbeDynamic)
		}
	})

	t.Run("MainTreeElemMemoCrossVsSameOutputAndLayerNilMemo", func(t *testing.T) {
		crossCard := Div().ID("cross-card").Width(90).Height(20).Child(Text("cross").ID("ct"))
		sameCard := Div().ID("same-card").Width(90).Height(20).Child(Text("same").ID("st"))
		var wtTick, sibVal Value[int]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = wtTick.Get(cx)
					return Div().Column().Child(
						crossCard,
						Div().ID("anchor").Width(40).Height(20).Child(
							Anchored(Div().ID("layer-card").Width(80).Height(20).Child(Text("lc"))).Position(5, 5),
						),
					)
				}),
				sameCard,
				WithTheme(nil, func(cx *Cx) Element {
					return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var crossOut0, sameOut0 uint64
		var sameChild0 *node
		var layerMemoNil bool
		h.do(func() {
			cNode := h.w.presented.byID.get("root/cross-card")
			sNode := h.w.presented.byID.get("root/same-card")
			lNode := h.w.presented.byID.get("root/anchor/layer-card")
			if cNode != nil && cNode.memo != nil {
				crossOut0 = cNode.memo.output
			}
			if sNode != nil && sNode.memo != nil {
				sameOut0 = sNode.memo.output
				sameChild0 = sNode.children[0]
			}
			layerMemoNil = lNode != nil && lNode.memo == nil
		})
		if crossOut0 == 0 || sameOut0 == 0 {
			t.Fatalf("expected main tree elemMemo outputs, got cross=%d same=%d", crossOut0, sameOut0)
		}
		if !layerMemoNil {
			t.Fatal("Layer named Div must not create elemMemo")
		}

		h.do(func() {
			wtTick.Set(1)
			sibVal.Set(2)
		})
		h.Settle()
		noErrors(t, h)

		var crossOut1, sameOut1 uint64
		var sameChild1 *node
		h.do(func() {
			if cNode := h.w.presented.byID.get("root/cross-card"); cNode != nil && cNode.memo != nil {
				crossOut1 = cNode.memo.output
			}
			if sNode := h.w.presented.byID.get("root/same-card"); sNode != nil && sNode.memo != nil {
				sameOut1 = sNode.memo.output
				sameChild1 = sNode.children[0]
			}
		})
		if crossOut1 <= crossOut0 {
			t.Fatalf("cross-output WithTheme did not invalidate/update elemMemo: %d -> %d", crossOut0, crossOut1)
		}
		if sameOut1 != sameOut0 || sameChild1 != sameChild0 {
			t.Fatalf("same-output sibling elemMemo did not reuse memo node: out %d->%d samePtr=%v", sameOut0, sameOut1, sameChild1 == sameChild0)
		}
	})

	t.Run("CachedForEachComponentTapeMatching", func(t *testing.T) {
		type item struct {
			key string
			val int
		}
		m := NewModel(func(it item) string { return it.key }, item{"k0", 1}, item{"k1", 2})
		obsBuilds := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(_ *Cx, it item) Element {
					return &localRowProbeComp{label: fmt.Sprintf("%s=%d", it.key, it.val), builds: &obsBuilds}
				}).ID("fe"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		h.do(func() { m.Set(1, item{"k1", 22}) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/fe/k1/label"); n == nil || n.text != "k1=22" {
			t.Fatalf("row k1 = %+v, want k1=22", n)
		}
	})

	t.Run("SameScopePointerAndUncachedMultiInstancesAndLayers", func(t *testing.T) {
		var ptrVal1, ptrVal2, u1Val, u2Val, m1Val, m2Val, mainMemo1, mainMemo2 Value[int]
		ptrVal1.Set(1)
		ptrVal2.Set(2)
		u1Val.Set(10)
		u2Val.Set(20)
		m1Val.Set(100)
		m2Val.Set(200)
		mainMemo1.Set(1000)
		mainMemo2.Set(2000)
		type lfeItem struct {
			key string
			val string
		}
		fe1 := NewModel(func(s string) string { return s }, "row1")
		fe2 := NewModel(func(s string) string { return s }, "row2")
		lfe1 := NewModel(func(it lfeItem) string { return it.key }, lfeItem{"shared", "a1"})
		lfe2 := NewModel(func(it lfeItem) string { return it.key }, lfeItem{"shared", "b1"})
		var paintColor Value[Color]
		paintColor.Set(RGB(0x223344))
		ptrBuilds1, ptrBuilds2 := 0, 0
		ptrComp1 := &localNamedReactiveProbeComp{id: "p1", val: &ptrVal1, builds: &ptrBuilds1}
		ptrComp2 := &localNamedReactiveProbeComp{id: "p2", val: &ptrVal2, builds: &ptrBuilds2}
		uSeq1, uSeq2 := 0, 0

		root := newView(func(cx *Cx) Element {
			m1 := m1Val.Get(cx)
			m2 := m2Val.Get(cx)
			mm1 := mainMemo1.Get(cx)
			mm2 := mainMemo2.Get(cx)
			return Div().ID("root").Column().Child(
				Div().Column().Child(ptrComp1),
				Div().Column().Child(ptrComp2),
				truthValComp{id: "u1", val: &u1Val, seq: &uSeq1},
				truthValComp{id: "u2", val: &u2Val, seq: &uSeq2},
				Memo(mm1, func(*Cx) Element { return Text(fmt.Sprintf("mm1:%d", mm1)).ID("mm1") }),
				Memo(mm2, func(*Cx) Element { return Text(fmt.Sprintf("mm2:%d", mm2)).ID("mm2") }),
				ForEach(fe1, func(_ *Cx, s string) Element { return Text("f1:" + s).ID("fe1-lbl") }),
				ForEach(fe2, func(_ *Cx, s string) Element { return Text("f2:" + s).ID("fe2-lbl") }),
				Anchored(
					Div().Column().Child(
						Memo(m1, func(*Cx) Element { return Text(fmt.Sprintf("m1:%d", m1)).ID("lm1") }),
						ForEach(lfe1, func(_ *Cx, it lfeItem) Element { return Text("lf1:" + it.val).ID("lfe1-lbl") }),
					),
				).Position(10, 10),
				Anchored(
					Div().Column().Child(
						Memo(m2, func(*Cx) Element { return Text(fmt.Sprintf("m2:%d", m2)).ID("lm2") }),
						ForEach(lfe2, func(_ *Cx, it lfeItem) Element { return Text("lf2:" + it.val).ID("lfe2-lbl") }),
					),
				).Position(10, 60),
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 20, 20, paintColor.Get(p))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		type tapeSummary struct {
			ptrIDs     []string
			uncached   []string
			memoIDs    []string
			layerFeIDs []string
			skipEval   int
			feEval     int
			callsSnap  map[string][]verifyCall
		}
		collectTape := func() (ts tapeSummary) {
			h.do(func() {
				vb := h.w.presented.verifyBuild
				ts.callsSnap = make(map[string][]verifyCall, len(vb.calls))
				for k, v := range vb.calls {
					cp := make([]verifyCall, len(v))
					copy(cp, v)
					ts.callsSnap[k] = cp
				}
				for _, c := range vb.calls["Component:root"] {
					if tx, ok := c.value.(*TextElement); ok {
						ts.ptrIDs = append(ts.ptrIDs, tx.id)
					}
				}
				for _, c := range vb.calls["UncachedComponent:root"] {
					if tx, ok := c.value.(*TextElement); ok {
						ts.uncached = append(ts.uncached, tx.id)
					}
				}
				for _, c := range vb.calls["UncachedMemo:root"] {
					if tx, ok := c.value.(*TextElement); ok {
						ts.memoIDs = append(ts.memoIDs, tx.id)
					}
				}
				for _, c := range vb.calls["UncachedForEach:root/shared"] {
					if tx, ok := c.value.(*TextElement); ok {
						ts.layerFeIDs = append(ts.layerFeIDs, tx.id)
					}
				}
				for k, v := range vb.calls {
					if strings.HasPrefix(k, "SkipEval:root|") && len(v) > 0 {
						ts.skipEval += len(v)
					}
					if strings.HasPrefix(k, "ForEachEval:root|") && len(v) > 0 {
						ts.feEval += len(v)
					}
				}
			})
			return ts
		}
		assertSameQueue := func(name string, got, want []string) {
			t.Helper()
			if len(got) != len(want) {
				t.Fatalf("%s len = %d (%v), want %v", name, len(got), got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%s[%d] = %q, want %q (all=%v)", name, i, got[i], want[i], got)
				}
			}
		}

		// Force a full rebuild touching all conflicted queues simultaneously.
		h.do(func() {
			ptrVal1.Set(3)
			ptrVal2.Set(4)
			u1Val.Set(11)
			u2Val.Set(21)
			m1Val.Set(101)
			m2Val.Set(201)
			mainMemo1.Set(1001)
			mainMemo2.Set(2001)
			fe1.Set(0, "row1b")
			fe2.Set(0, "row2b")
			lfe1.Set(0, lfeItem{"shared", "shared-a"})
			lfe2.Set(0, lfeItem{"shared", "shared-b"})
		})
		h.Settle()
		noErrors(t, h)
		beforeRepaint := collectTape()
		assertSameQueue("Component:root", beforeRepaint.ptrIDs, []string{"p1", "p2", "mm1", "mm2"})
		assertSameQueue("UncachedComponent:root", beforeRepaint.uncached, []string{"u1", "u2"})
		assertSameQueue("UncachedMemo:root", beforeRepaint.memoIDs, []string{"lm1", "lm2"})
		assertSameQueue("UncachedForEach:root/shared", beforeRepaint.layerFeIDs, []string{"lfe1-lbl", "lfe2-lbl"})
		if beforeRepaint.skipEval != 2 || beforeRepaint.feEval != 2 {
			t.Fatalf("expected 2 main SkipEval and 2 main ForEachEval queues, got skip=%d fe=%d", beforeRepaint.skipEval, beforeRepaint.feEval)
		}

		// Replay consumption count verification for conflicted same-scope queues.
		rp := (&verifyPass{calls: beforeRepaint.callsSnap}).replay()
		for i, wantID := range []string{"p1", "p2", "mm1", "mm2"} {
			v := verifyValue(&windowRuntime{verify: rp}, "Component:root", func() Element { return nil })
			if tx, ok := v.(*TextElement); !ok || tx.id != wantID {
				t.Fatalf("Component:root consume[%d] = %#v, want id %q", i, v, wantID)
			}
		}
		for i, wantID := range []string{"u1", "u2"} {
			v := verifyValue(&windowRuntime{verify: rp}, "UncachedComponent:root", func() Element { return nil })
			if tx, ok := v.(*TextElement); !ok || tx.id != wantID {
				t.Fatalf("UncachedComponent:root consume[%d] = %#v, want id %q", i, v, wantID)
			}
		}
		for i, wantID := range []string{"lm1", "lm2"} {
			v := verifyValue(&windowRuntime{verify: rp}, "UncachedMemo:root", func() Element { return nil })
			if tx, ok := v.(*TextElement); !ok || tx.id != wantID {
				t.Fatalf("UncachedMemo:root consume[%d] = %#v, want id %q", i, v, wantID)
			}
		}
		for i, wantID := range []string{"lfe1-lbl", "lfe2-lbl"} {
			v := verifyValue(&windowRuntime{verify: rp}, "UncachedForEach:root/shared", func() Element { return nil })
			if tx, ok := v.(*TextElement); !ok || tx.id != wantID {
				t.Fatalf("UncachedForEach consume[%d] = %#v, want id %q", i, v, wantID)
			}
		}
		if rp.next["Component:root"] != 4 || rp.next["UncachedComponent:root"] != 2 || rp.next["UncachedMemo:root"] != 2 || rp.next["UncachedForEach:root/shared"] != 2 {
			t.Fatalf("unexpected consumption counts: %+v", rp.next)
		}

		// Pure repaint must preserve exact verifyBuild queues and compare before/after unchanged.
		u1SeqBefore, u2SeqBefore := uSeq1, uSeq2
		h.do(func() { paintColor.Set(RGB(0x556677)) })
		h.Settle()
		noErrors(t, h)
		if uSeq1 != u1SeqBefore || uSeq2 != u2SeqBefore {
			t.Fatalf("repaint unexpectedly invoked UncachedComponent callbacks: %d->%d, %d->%d", u1SeqBefore, uSeq1, u2SeqBefore, uSeq2)
		}

		var checkErr string
		h.do(func() {
			if !h.w.presented.repainted {
				checkErr = "expected pure repaint after consecutive full updates"
			}
		})
		if checkErr != "" {
			t.Fatal(checkErr)
		}
		afterRepaint := collectTape()
		assertSameQueue("afterRepaint Component:root", afterRepaint.ptrIDs, beforeRepaint.ptrIDs)
		assertSameQueue("afterRepaint UncachedComponent:root", afterRepaint.uncached, beforeRepaint.uncached)
		assertSameQueue("afterRepaint UncachedMemo:root", afterRepaint.memoIDs, beforeRepaint.memoIDs)
		assertSameQueue("afterRepaint UncachedForEach:root/shared", afterRepaint.layerFeIDs, beforeRepaint.layerFeIDs)
		if afterRepaint.skipEval != beforeRepaint.skipEval || afterRepaint.feEval != beforeRepaint.feEval {
			t.Fatalf("repaint changed Memo/ForEach eval queues: skip %d->%d fe %d->%d",
				beforeRepaint.skipEval, afterRepaint.skipEval, beforeRepaint.feEval, afterRepaint.feEval)
		}
		if n := truthFindNode(h, "root/u1"); n == nil || n.text != "u1:11" {
			t.Fatalf("u1 = %+v, want u1:11", n)
		}
		if n := truthFindNode(h, "root/u2"); n == nil || n.text != "u2:21" {
			t.Fatalf("u2 = %+v, want u2:21", n)
		}
		if n := truthFindAnyNode(h, "root/lm1"); n == nil || n.text != "m1:101" {
			t.Fatalf("lm1 = %+v, want m1:101", n)
		}
		if n := truthFindAnyNode(h, "root/shared/lfe2-lbl"); n == nil || n.text != "lf2:shared-b" {
			t.Fatalf("lfe2 = %+v, want lf2:shared-b", n)
		}
	})

	t.Run("ReuseSiblingPathSiblingAndDeferredLayerNoVerifyCrossPollution", func(t *testing.T) {
		var pathVal, layerVal, uncachedVal Value[int]
		reuseRenders := 0
		reuseSib := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				reuseRenders++
			}
			return WithTheme(nil, func(*Cx) Element {
				return Text("static-reused").ID("rs-txt")
			})
		})}
		pathInner := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("p:%d", pathVal.Get(cx))).ID("p-txt")
		})
		pathSib := newView(func(*Cx) Element {
			return Div().ID("ps-wrap").Child(Embed(pathInner))
		})
		seq := 0
		root := newView(func(cx *Cx) Element {
			lv := layerVal.Get(cx)
			return Div().ID("root").Column().Child(
				Embed(reuseSib),
				Embed(pathSib),
				Div().ID("anchor").Width(40).Height(20).Child(
					truthValComp{id: "u", val: &uncachedVal, seq: &seq},
					Anchored(Text(fmt.Sprintf("l:%d", lv)).ID("l-txt")).Position(10, 10),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		rr0 := reuseRenders
		var reused0, path0 int
		var reuseSibCache0, pathSibCache0, pathInnerCache0 *viewBuildCache
		h.do(func() {
			reused0 = h.w.reusedViews
			path0 = h.w.pathViews
			reuseSibCache0 = h.w.views[reuseSib].build
			pathSibCache0 = h.w.views[pathSib].build
			pathInnerCache0 = h.w.views[pathInner].build
		})

		h.do(func() { pathVal.Set(5) })
		h.Settle()
		noErrors(t, h)
		var dReused, dPath int
		var reuseSibCache1, pathSibCache1, pathInnerCache1 *viewBuildCache
		h.do(func() {
			dReused = h.w.reusedViews - reused0
			dPath = h.w.pathViews - path0
			reuseSibCache1 = h.w.views[reuseSib].build
			pathSibCache1 = h.w.views[pathSib].build
			pathInnerCache1 = h.w.views[pathInner].build
		})
		if dPath <= 0 || dReused <= dPath {
			t.Fatalf("expected delta reusedViews > delta pathViews > 0 on path update, got reused=%d path=%d", dReused, dPath)
		}
		if reuseSibCache1 != reuseSibCache0 || pathSibCache1 != pathSibCache0 || pathInnerCache1 == pathInnerCache0 {
			t.Fatalf("cache pointers mismatch after path update: reuseSame=%v pathSibSame=%v pathInnerSame=%v",
				reuseSibCache1 == reuseSibCache0, pathSibCache1 == pathSibCache0, pathInnerCache1 == pathInnerCache0)
		}

		h.do(func() {
			uncachedVal.Set(9)
			layerVal.Set(12)
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && reuseRenders != rr0 {
			t.Fatalf("reusable sibling re-rendered unexpectedly: %d -> %d", rr0, reuseRenders)
		}
		if n := truthFindNode(h, "root/ps-wrap/p-txt"); n == nil || n.text != "p:5" {
			t.Fatalf("path sibling = %+v, want p:5", n)
		}
		if n := truthFindAnyNode(h, "root/anchor/l-txt"); n == nil || n.text != "l:12" {
			t.Fatalf("deferred layer = %+v, want l:12", n)
		}
	})

	t.Run("ListFixedNonValueRowOverwriteThenCanvasPanicConverges", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		builds := 0
		p := &truthListComp{model: m, builds: &builds}
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failCanvas atomic.Bool
		canvasView := newView(func(*Cx) Element {
			return Canvas(func(pt *Painter) {
				if failCanvas.Load() {
					panic("boom canvas after list overwrite")
				}
				pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
			}).ID("cv").Size(20)
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				List("ls", m, func(_ *Cx, _ int, _ int) Element {
					return p
				}).RowHeight(32).Width(200).Height(64),
				Embed(canvasView),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := truthFindNode(h, "root/ls/k/lbl"); n == nil || n.text != "10" {
			t.Fatalf("initial label = %+v, want 10", n)
		}

		renders0 := h.Renders()
		builds0 := builds
		failCanvas.Store(true)
		var pendingRowsBefore int
		h.do(func() {
			m.Set(0, 15)
			pendingRowsBefore = len(h.w.values.rows)
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if errs := h.Errors(); len(errs) == 0 {
			t.Fatal("expected build failure after canvas panic")
		}
		if h.Renders() != renders0 {
			t.Fatalf("root unexpectedly re-rendered on non-subscribed list frame: %d -> %d", renders0, h.Renders())
		}
		if builds != builds0+1 {
			t.Fatalf("expected exactly +1 non-Value List row Build call on full frame without Render, got %d -> %d", builds0, builds)
		}

		var errAfterFail string
		h.do(func() {
			r, ok := h.w.views[root].comps[p]
			switch {
			case !ok || !r.overwritten || !r.dirty:
				errAfterFail = fmt.Sprintf("expected overwritten=true dirty=true on list row comp, got ok=%v %+v", ok, r)
			case h.w.compTx == nil || h.w.compTx.overwritten[componentUse{h.w.views[root], p}].output != r.output:
				errAfterFail = fmt.Sprintf("expected compTx overwritten entry matching r.output=%d, got %+v", r.output, h.w.compTx)
			case !h.w.repaintBlocked:
				errAfterFail = "expected repaintBlocked=true after overwriting committed comp before rollback"
			case h.w.needsFrame:
				errAfterFail = "unexpected needsFrame=true after rollback"
			case len(h.w.values.rows) != pendingRowsBefore:
				errAfterFail = fmt.Sprintf("unexpected row value reader count change: %d -> %d", pendingRowsBefore, len(h.w.values.rows))
			}
		})
		if errAfterFail != "" {
			t.Fatal(errAfterFail)
		}
		if n := truthFindNode(h, "root/ls/k/lbl"); n == nil || n.text != "10" {
			t.Fatalf("presented label after failed build = %+v, want 10", n)
		}

		// Clear failure and trigger paint-only update: must fall back to full convergence and clear block.
		failCanvas.Store(false)
		errBeforeConv := len(h.Errors())
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		if errs := h.Errors(); len(errs) != errBeforeConv {
			t.Fatalf("unexpected errors during convergence: %v", errs[errBeforeConv:])
		}
		var errAfterConv string
		h.do(func() {
			if h.w.repaintBlocked {
				errAfterConv = "repaintBlocked remained true after full convergence"
			}
		})
		if errAfterConv != "" {
			t.Fatal(errAfterConv)
		}
		if n := truthFindNode(h, "root/ls/k/lbl"); n == nil || n.text != "15" {
			t.Fatalf("converged label = %+v, want 15", n)
		}
	})

	t.Run("HostRenderResetTableRewriteAndMultiPassOverwriteRollback", func(t *testing.T) {
		t.Run("ResetTableRewrite", func(t *testing.T) {
			textVal := "v1"
			builds := 0
			p := &truthHostComp{text: &textVal, builds: &builds}
			var hostTick Value[int]
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			var failCanvas atomic.Bool

			root := newView(func(cx *Cx) Element {
				_ = hostTick.Get(cx)
				return Div().ID("root").Column().Child(
					p,
					Canvas(func(pt *Painter) {
						if failCanvas.Load() {
							panic("boom canvas after host render reset")
						}
						pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
					}).ID("cv").Size(20),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			failCanvas.Store(true)
			h.do(func() {
				textVal = "v2"
				hostTick.Set(1)
			})
			h.Settle()
			if len(h.Errors()) == 0 {
				t.Fatal("expected panic failure")
			}

			var chkErr string
			h.do(func() {
				r := h.w.views[root].comps[p]
				if !r.dirty || !h.w.repaintBlocked {
					chkErr = fmt.Sprintf("expected dirty & repaintBlocked after reset-table rewrite rollback: dirty=%v blocked=%v", r.dirty, h.w.repaintBlocked)
				}
			})
			if chkErr != "" {
				t.Fatal(chkErr)
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v1" {
				t.Fatalf("presented text after fail = %+v, want v1", n)
			}

			failCanvas.Store(false)
			errBefore := len(h.Errors())
			h.do(func() { paintColor.Set(RGB(0x556677)) })
			h.Settle()
			if errs := h.Errors(); len(errs) != errBefore {
				t.Fatalf("unexpected errors after convergence: %v", errs[errBefore:])
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v2" {
				t.Fatalf("converged text = %+v, want v2", n)
			}
		})

		t.Run("MultiPassOverwriteWithoutValueBlocksRepaint", func(t *testing.T) {
			textVal := "v1"
			builds := 0
			p := &truthHostComp{text: &textVal, builds: &builds}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			var failPass2 atomic.Bool
			var boxW float32 = 70
			triggered := false

			var root View
			root = newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					p,
					Div().ID("sz").Width(boxW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 90 && !triggered {
							triggered = true
							textVal = "v2"
							failPass2.Store(true)
							cx.w.invalidate(root)
						}
					}),
					Canvas(func(pt *Painter) {
						pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
						if failPass2.Load() {
							panic("boom pass 2 non-value overwrite")
						}
					}).ID("cv").Size(20),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				boxW = 90
				h.w.invalidate(root)
			})
			h.Settle()
			if !triggered || len(h.Errors()) == 0 {
				t.Fatalf("expected non-Value multi-pass overwrite failure, triggered=%v errs=%v", triggered, h.Errors())
			}

			var chkErr string
			h.do(func() {
				r, ok := h.w.views[root].comps[p]
				if !ok || !r.overwritten || !r.dirty || !h.w.repaintBlocked {
					chkErr = fmt.Sprintf("non-value multi-pass overwrite rollback mismatch: ok=%v %+v blocked=%v", ok, r, h.w.repaintBlocked)
				}
			})
			if chkErr != "" {
				t.Fatal(chkErr)
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v1" {
				t.Fatalf("presented text = %+v, want v1", n)
			}

			failPass2.Store(false)
			errBefore := len(h.Errors())
			h.do(func() { paintColor.Set(RGB(0x445566)) })
			h.Settle()
			if errs := h.Errors(); len(errs) != errBefore {
				t.Fatalf("unexpected errors after multi-pass convergence: %v", errs[errBefore:])
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v2" {
				t.Fatalf("multi-pass converged text = %+v, want v2", n)
			}
		})

		t.Run("MultiPassClearedBeforeWritebackPanicAllowsRepaint", func(t *testing.T) {
			textVal := "v1"
			builds := 0
			p := &truthHostComp{text: &textVal, builds: &builds}
			var paintColor Value[Color]
			paintColor.Set(RGB(0x112233))
			var failPreP atomic.Bool
			var boxW float32 = 70
			triggered := false

			var root View
			root = newView(func(*Cx) Element {
				col := Div().ID("root").Column()
				if failPreP.Load() {
					col.Child(Observe(func(*Cx) Element {
						panic("boom pass 2 before p writeback")
					}))
				}
				return col.Child(
					p,
					Div().ID("sz").Width(boxW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 90 && !triggered {
							triggered = true
							textVal = "v2"
							failPreP.Store(true)
							cx.w.invalidate(root)
						}
					}),
					Canvas(func(pt *Painter) {
						pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
					}).ID("cv").Size(20),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				boxW = 90
				h.w.invalidate(root)
			})
			h.Settle()
			if !triggered || len(h.Errors()) == 0 {
				t.Fatalf("expected pass-2 pre-writeback panic, triggered=%v errs=%v", triggered, h.Errors())
			}

			var stateErr string
			h.do(func() {
				e := h.w.views[root]
				_, hasP := e.comps[p]
				if hasP || h.w.repaintBlocked || h.w.compTx == nil {
					stateErr = fmt.Sprintf("expected cleared pre-writeback without blocking: hasP=%v blocked=%v compTx=%+v", hasP, h.w.repaintBlocked, h.w.compTx)
				}
				if _, cleared := h.w.compTx.cleared[componentUse{e, p}]; !cleared {
					stateErr = "expected cleared record preserved after pass-2 pre-writeback panic"
				}
			})
			if stateErr != "" {
				t.Fatal(stateErr)
			}

			// Legal repaint keeps presented v1 and zero extra builds.
			failPreP.Store(false)
			bBeforeRepaint := builds
			errBeforeRepaint := len(h.Errors())
			h.do(func() { paintColor.Set(RGB(0x334455)) })
			h.Settle()
			if errs := h.Errors(); len(errs) != errBeforeRepaint {
				t.Fatalf("unexpected repaint error: %v", errs[errBeforeRepaint:])
			}
			var repaintedOK bool
			h.do(func() { repaintedOK = h.w.presented.repainted && h.w.compTx != nil })
			if !repaintedOK || builds != bBeforeRepaint {
				t.Fatalf("expected real repaint keeping cleared state: repainted=%v builds=%d->%d", repaintedOK, bBeforeRepaint, builds)
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v1" {
				t.Fatalf("presented text after repaint = %+v, want v1", n)
			}

			// Final convergence updates to v2 and clears compTx.
			h.do(func() { h.w.invalidate(root) })
			h.Settle()
			if errs := h.Errors(); len(errs) != errBeforeRepaint {
				t.Fatalf("unexpected errors on final convergence: %v", errs[errBeforeRepaint:])
			}
			h.do(func() {
				if h.w.compTx != nil || h.w.repaintBlocked {
					t.Fatalf("expected compTx nil after final commit: compTx=%+v blocked=%v", h.w.compTx, h.w.repaintBlocked)
				}
			})
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v2" {
				t.Fatalf("converged text = %+v, want v2", n)
			}
		})
	})

	t.Run("KeyedStatePreWritePanicRestoresOldKeyAndCleansOrphan", func(t *testing.T) {
		t.Run("ExistingComponentPreWritePanic", func(t *testing.T) {
			var failOnDark atomic.Bool
			var ptrSeen *truthKeyBox
			builds := 0
			comp := &truthThemeKeyComp{failOnDark: &failOnDark, takeExtra: true, seed: 42, ptrSeen: &ptrSeen, builds: &builds}

			root := &observedTestView{viewFunc: newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(comp)
			})}
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(LightTheme()) })
			noErrors(t, h)
			ptr0 := ptrSeen
			b0 := builds
			if ptr0 == nil || ptr0.seq != 42 {
				t.Fatalf("initial KeyedState = %+v", ptr0)
			}

			// Switch theme to Dark without advancing root.output, causing comp.Build to rebuild and panic pre-write.
			failOnDark.Store(true)
			h.do(func() {
				h.w.app.theme = DarkTheme()
				h.w.dropViewBuild(h.w.views[root])
				h.w.markDirty()
			})
			h.Settle()
			if len(h.Errors()) == 0 {
				t.Fatal("expected themed component panic")
			}

			// Restore theme to Light without advancing root.output: comp hits cached r via component.go:248-256.
			failOnDark.Store(false)
			errBefore := len(h.Errors())
			h.do(func() {
				h.w.app.theme = LightTheme()
				h.w.dropViewBuild(h.w.views[root])
				h.w.markDirty()
			})
			h.Settle()
			if errs := h.Errors(); len(errs) != errBefore {
				t.Fatalf("unexpected errors on theme recovery: %v", errs[errBefore:])
			}
			if builds != b0 {
				t.Fatalf("expected old cached component hit on restored theme, builds %d -> %d", b0, builds)
			}

			var keyErr string
			h.do(func() {
				owner := keyedOwner{root, comp}
				usesMap := h.w.keyedUses[owner]
				if len(usesMap) != 1 {
					keyErr = fmt.Sprintf("keyedUses len = %d, want 1", len(usesMap))
					return
				}
				wantKS := keyedKey{view: root, id: "root/ks", typ: reflect.TypeFor[truthKeyBox]()}
				wantExtra := keyedKey{view: root, id: "root/extra", typ: reflect.TypeFor[truthKeyBox]()}
				if _, used := usesMap[wantKS]; !used {
					keyErr = fmt.Sprintf("expected keyedUses to contain %+v, got %+v", wantKS, usesMap)
					return
				}
				if _, hasExtra := h.w.keyed[wantExtra]; hasExtra {
					keyErr = fmt.Sprintf("orphan extra KeyedState survived commit: %+v", wantExtra)
					return
				}
				entry, hasKS := h.w.keyed[wantKS]
				if !hasKS || entry == nil || entry.uses != 1 || entry.val.(*truthKeyBox) != ptr0 {
					keyErr = fmt.Sprintf("restored key %+v mismatch: has=%v entry=%+v ptrMatch=%v", wantKS, hasKS, entry, entry != nil && entry.val.(*truthKeyBox) == ptr0)
					return
				}
				for k := range h.w.keyed {
					if strings.HasSuffix(k.id, "/extra") {
						keyErr = fmt.Sprintf("unexpected /extra key in w.keyed: %+v", k)
						return
					}
				}
			})
			if keyErr != "" {
				t.Fatal(keyErr)
			}
			if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "k:42" {
				t.Fatalf("recovered label = %+v, want k:42", n)
			}
		})

		t.Run("NewComponentOrphanKeyPanic", func(t *testing.T) {
			var showOrphan Value[bool]
			var doPanic atomic.Bool
			var tick Value[int]
			orphan := &truthOrphanKeyComp{doPanic: &doPanic}

			root := newView(func(cx *Cx) Element {
				_ = tick.Get(cx)
				col := Div().ID("root").Column().Child(Text("base").ID("base"))
				if showOrphan.Get(cx) {
					col.Child(orphan)
				}
				return col
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140})
			defer h.Close()
			noErrors(t, h)

			doPanic.Store(true)
			h.do(func() { showOrphan.Set(true) })
			h.Settle()
			if len(h.Errors()) == 0 {
				t.Fatal("expected orphan component panic")
			}

			var chkErr string
			h.do(func() {
				if uses := h.w.keyedUses[keyedOwner{root, orphan}]; len(uses) != 0 {
					chkErr = fmt.Sprintf("orphan component retained keyedUses after panic: %v", uses)
				}
			})
			if chkErr != "" {
				t.Fatal(chkErr)
			}

			// Commit a clean frame without the orphan component and verify orphan key entry is reaped.
			h.do(func() {
				showOrphan.Set(false)
				tick.Set(1)
			})
			h.Settle()
			var leakErr string
			h.do(func() {
				for k := range h.w.keyed {
					if strings.HasSuffix(k.id, "/newk") {
						leakErr = fmt.Sprintf("leaked orphan KeyedState in w.keyed: %+v", k)
					}
				}
			})
			if leakErr != "" {
				t.Fatal(leakErr)
			}
		})
	})

	t.Run("RetiredChildrenKeptVsRemovedSubscriptionsAndAliases", func(t *testing.T) {
		var keptVal, oldVal, newVal, parentVal Value[int]
		keptVal.Set(1)
		oldVal.Set(2)
		newVal.Set(3)
		parentVal.Set(0)
		keptBld, oldBld, newBld, aliasBld := 0, 0, 0, 0
		oldStaticBld, migratedStaticBld := 0, 0
		oldStaticTxt, migratedStaticTxt := "old-static", "mig-static"
		keptChild := &truthValSubComp{id: "kept", val: &keptVal, builds: &keptBld}
		oldChild := &truthValSubComp{id: "old", val: &oldVal, builds: &oldBld}
		newChild := &truthValSubComp{id: "new", val: &newVal, builds: &newBld}
		oldStaticChild := &localCallbackComp{buildFn: func(*Cx) Element {
			oldStaticBld++
			return Text(oldStaticTxt).ID("old-static")
		}}
		migratedStaticChild := &localCallbackComp{buildFn: func(*Cx) Element {
			migratedStaticBld++
			return Text(migratedStaticTxt).ID("mig-static")
		}}
		aliasComp := &truthHostComp{text: new("alias"), builds: &aliasBld}

		var swapChild atomic.Bool
		var failCandidate atomic.Bool
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))

		parentComp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			_ = parentVal.Get(cx)
			ch := Element(Div().Column().Child(oldChild, oldStaticChild, migratedStaticChild))
			if swapChild.Load() {
				ch = newChild
			}
			col := Div().Column().Child(
				keptChild,
				ch,
				Div().ID("a1").Child(aliasComp),
				Div().ID("a2").Child(aliasComp),
			)
			if failCandidate.Load() {
				col.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return col
		}}
		migratedHostComp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			_ = parentVal.Get(cx)
			if swapChild.Load() {
				return Div().Column().Child(migratedStaticChild)
			}
			return nil
		}}

		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				parentComp,
				migratedHostComp,
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var rootOut0, parentOut0 uint64
		h.do(func() {
			e := h.w.views[root]
			rootOut0 = e.output
			parentOut0 = e.comps[parentComp].output
			osr, hasOS := e.comps[oldStaticChild]
			msr, hasMS := e.comps[migratedStaticChild]
			if !hasOS || !hasMS || osr.parentOutput != parentOut0 || msr.parentOutput != parentOut0 ||
				h.w.isManagedComponent(e, oldStaticChild) || h.w.isManagedComponent(e, migratedStaticChild) {
				t.Fatalf("unexpected initial static children state: hasOS=%v(%d) hasMS=%v(%d) parentOut=%d",
					hasOS, osr.parentOutput, hasMS, msr.parentOutput, parentOut0)
			}
		})

		// Swap child in parentComp (keeping host e.output intact) and trigger consecutive candidate failures.
		swapChild.Store(true)
		failCandidate.Store(true)
		h.do(func() { parentVal.Set(1) })
		h.Settle()
		h.do(func() { parentVal.Set(2) })
		h.Settle()
		if len(h.Errors()) < 2 {
			t.Fatalf("expected 2 failure errors, got %v", h.Errors())
		}

		var siteDirty, sawRetiredOldStatic bool
		h.do(func() {
			e := h.w.views[root]
			if e.output != rootOut0 {
				t.Fatalf("host e.output changed without host Render: %d -> %d", rootOut0, e.output)
			}
			for k, r := range e.comps {
				if _, isSite := k.(*componentSite); isSite && r.dirty {
					siteDirty = true
				}
			}
			for _, grp := range h.w.retiredChildren {
				if grp.owner == e && grp.output == parentOut0 {
					if _, ok := grp.children[oldStaticChild]; ok {
						sawRetiredOldStatic = true
					}
				}
			}
		})
		if !siteDirty {
			t.Fatal("expected *componentSite alias component to be marked dirty after overwrite rollback")
		}
		if !sawRetiredOldStatic {
			t.Fatal("expected removed unmanaged static child in w.retiredChildren before commit")
		}

		// Recover and settle cleanly via paint-triggered convergence.
		failCandidate.Store(false)
		errBefore := len(h.Errors())
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		if errs := h.Errors(); len(errs) != errBefore {
			t.Fatalf("convergence failed: %v", errs[errBefore:])
		}

		// Verify post-commit truth: host output intact, retiredChildren drained, oldStatic gone, migrated retained under new parent.
		var subErr string
		h.do(func() {
			e := h.w.views[root]
			switch {
			case e.output != rootOut0:
				subErr = fmt.Sprintf("host e.output changed: %d -> %d", rootOut0, e.output)
			case len(h.w.retiredChildren) != 0:
				subErr = fmt.Sprintf("w.retiredChildren not drained on commit: len=%d", len(h.w.retiredChildren))
			case h.w.componentReadsValue(root, oldChild):
				subErr = "removed oldChild still has active reader in w.values"
			case oldVal.source.first != nil || len(oldVal.source.others) != 0:
				subErr = "oldVal still retains subscriber after child replacement"
			case !h.w.componentReadsValue(root, keptChild) || !h.w.componentReadsValue(root, newChild):
				subErr = "keptChild or newChild lost subscription after recovery"
			}
			if subErr != "" {
				return
			}
			if _, stillHasOldStatic := e.comps[oldStaticChild]; stillHasOldStatic {
				subErr = "removed unmanaged static child remained in e.comps after commit"
				return
			}
			mhOut := e.comps[migratedHostComp].output
			msr, hasMigrated := e.comps[migratedStaticChild]
			if !hasMigrated || msr.parentOutput != mhOut || !msr.committed || msr.overwritten || msr.dirty {
				subErr = fmt.Sprintf("migrated static child state mismatch: has=%v r=%+v mhOut=%d", hasMigrated, msr, mhOut)
			}
		})
		if subErr != "" {
			t.Fatal(subErr)
		}

		kb0, nb0, ob0 := keptBld, newBld, oldBld
		h.do(func() {
			oldVal.Set(99)
			keptVal.Set(10)
			newVal.Set(30)
		})
		h.Settle()
		if keptBld != kb0+1 || newBld != nb0+1 || oldBld != ob0 {
			t.Fatalf("subscription liveness mismatch: kept=%d->%d new=%d->%d old=%d->%d", kb0, keptBld, nb0, newBld, ob0, oldBld)
		}
		if n := truthFindNode(h, "root/kept"); n == nil || n.text != "kept:10" {
			t.Fatalf("kept = %+v, want kept:10", n)
		}
		if n := truthFindNode(h, "root/new"); n == nil || n.text != "new:30" {
			t.Fatalf("new = %+v, want new:30", n)
		}
	})

	t.Run("UncommittedOrphanViewClosedWindowAndPostCommitNoFalseBlock", func(t *testing.T) {
		// 1. Uncommitted orphan View building a component before failure must not trigger repaintBlocked.
		var showOrphan atomic.Bool
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		orphanComp := &truthHostComp{text: new("orphan-comp")}
		orphanView := newView(func(*Cx) Element {
			return Div().ID("ov").Column().Child(
				orphanComp,
				Div().ID("dup"),
				Div().ID("dup"),
			)
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					if showOrphan.Load() {
						return Embed(orphanView)
					}
					return Text("ok").ID("ok")
				}),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		showOrphan.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected duplicate ID error from orphan view")
		}
		showOrphan.Store(false)

		var orphanChkErr string
		h.do(func() {
			if h.w.repaintBlocked {
				orphanChkErr = "uncommitted orphan view caused false repaintBlocked"
			}
		})
		if orphanChkErr != "" {
			t.Fatal(orphanChkErr)
		}

		// Subsequent paint update still takes repaint path cleanly.
		errBefore := len(h.Errors())
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		if errs := h.Errors(); len(errs) != errBefore {
			t.Fatalf("repaint errored after uncommitted orphan view failure: %v", errs[errBefore:])
		}
		var repaintedOK bool
		h.do(func() { repaintedOK = h.w.presented.repainted })
		if !repaintedOK {
			t.Fatal("expected repaint after uncommitted orphan view failure")
		}

		// 2. Closed window paths (discardErrs true/false) and nil presented path skip overwrite blocking cleanly.
		dummyView := newView(func(*Cx) Element { return Div().ID("d") })
		newClosedRuntime := func() *windowRuntime {
			e := &viewEntry{
				view:      dummyView,
				committed: true,
				comps: map[Element]builtComponent{
					orphanComp: {output: 10, overwritten: true},
				},
			}
			return &windowRuntime{
				app:       &App{},
				closed:    true,
				presented: &frame{},
				views:     map[View]*viewEntry{dummyView: e},
				compTx: &compCommitState{
					overwritten: map[componentUse]compTxEntry{{e, orphanComp}: {output: 10}},
				},
			}
		}
		ip := interPassRecord{needsFrame: true}
		wClosedDiscard := newClosedRuntime()
		wClosedDiscard.rollbackFailedFullBuild(&ip, true)
		if wClosedDiscard.repaintBlocked || wClosedDiscard.needsFrame || wClosedDiscard.compTx != nil || wClosedDiscard.views[dummyView].comps[orphanComp].dirty {
			t.Fatalf("closed window discardErrs rollback leaked state: blocked=%v needsFrame=%v compTx=%+v dirty=%v",
				wClosedDiscard.repaintBlocked, wClosedDiscard.needsFrame, wClosedDiscard.compTx, wClosedDiscard.views[dummyView].comps[orphanComp].dirty)
		}
		wClosedKeep := newClosedRuntime()
		wClosedKeep.rollbackFailedFullBuild(&ip, false)
		if wClosedKeep.repaintBlocked || wClosedKeep.needsFrame || wClosedKeep.compTx != nil || wClosedKeep.views[dummyView].comps[orphanComp].dirty {
			t.Fatalf("closed window rollback leaked state: blocked=%v needsFrame=%v compTx=%+v dirty=%v",
				wClosedKeep.repaintBlocked, wClosedKeep.needsFrame, wClosedKeep.compTx, wClosedKeep.views[dummyView].comps[orphanComp].dirty)
		}
		eUnpresented := &viewEntry{
			view:      dummyView,
			committed: true,
			comps: map[Element]builtComponent{
				orphanComp: {output: 10, overwritten: true},
			},
		}
		wUnpresented := &windowRuntime{
			app:       &App{},
			presented: nil,
			views:     map[View]*viewEntry{dummyView: eUnpresented},
			compTx: &compCommitState{
				overwritten: map[componentUse]compTxEntry{{eUnpresented, orphanComp}: {output: 10}},
			},
		}
		wUnpresented.rollbackFailedFullBuild(&ip, false)
		if wUnpresented.repaintBlocked || !wUnpresented.needsFrame || wUnpresented.views[dummyView].comps[orphanComp].dirty {
			t.Fatalf("unpresented window rollback state mismatch: blocked=%v needsFrame=%v dirty=%v",
				wUnpresented.repaintBlocked, wUnpresented.needsFrame, wUnpresented.views[dummyView].comps[orphanComp].dirty)
		}
	})

	t.Run("CrossFailureHostResetBeforeComponentRebuild", func(t *testing.T) {
		textVal := "v1"
		builds := 0
		p := &truthHostComp{text: &textVal, builds: &builds}
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failPreP, failCanvas atomic.Bool

		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column()
			if failPreP.Load() {
				col.Child(Observe(func(*Cx) Element {
					panic("boom before reaching p")
				}))
			}
			return col.Child(
				p,
				Canvas(func(pt *Painter) {
					if failCanvas.Load() {
						panic("boom canvas after p rebuild")
					}
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. Re-render host to clear p from e.comps and panic before p is visited.
		failPreP.Store(true)
		h.do(func() { h.w.invalidate(root) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected 1 pre-component panic error, got %v", h.Errors())
		}
		var clearedRecorded bool
		h.do(func() {
			e := h.w.views[root]
			_, inComps := e.comps[p]
			if h.w.compTx != nil {
				_, clearedRecorded = h.w.compTx.cleared[componentUse{e, p}]
			}
			if inComps || !clearedRecorded || h.w.repaintBlocked {
				t.Fatalf("post-clear state: inComps=%v cleared=%v blocked=%v", inComps, clearedRecorded, h.w.repaintBlocked)
			}
		})

		// Intermediate repaint preserves cleared identity without losing committed state.
		failPreP.Store(false)
		h.do(func() { paintColor.Set(RGB(0x223344)) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected error during intermediate repaint: %v", h.Errors())
		}
		h.do(func() {
			if !h.w.presented.repainted || h.w.compTx == nil {
				t.Fatalf("expected repainted frame and retained cleared history, repainted=%v compTx=%v",
					h.w.presented.repainted, h.w.compTx)
			}
		})

		// 2. Rebuild p on next candidate frame and panic at Canvas -> must mark p.dirty & block repaint.
		textVal = "v2"
		failCanvas.Store(true)
		h.do(func() { h.w.invalidate(root) })
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("expected 2 errors after canvas panic, got %v", h.Errors())
		}
		var chkErr string
		h.do(func() {
			r, ok := h.w.views[root].comps[p]
			switch {
			case !ok || !r.overwritten || !r.dirty:
				chkErr = fmt.Sprintf("expected rebuilt cleared component overwritten & dirty: ok=%v %+v", ok, r)
			case !h.w.repaintBlocked:
				chkErr = "expected repaintBlocked=true after cross-failure cleared overwrite"
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
		if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v1" {
			t.Fatalf("presented text = %+v, want v1", n)
		}

		// 3. Full convergence restores presented text v2 and prunes compTx.
		failCanvas.Store(false)
		h.do(func() { paintColor.Set(RGB(0x556677)) })
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected errors on convergence: %v", h.Errors())
		}
		h.do(func() {
			if h.w.repaintBlocked || h.w.compTx != nil {
				t.Fatalf("expected cleared state after commit: blocked=%v compTx=%+v", h.w.repaintBlocked, h.w.compTx)
			}
		})
		if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v2" {
			t.Fatalf("converged text = %+v, want v2", n)
		}
	})

	t.Run("MissingComponentTapeAfterSiblingReuseAndHostResetPanicRepaint", func(t *testing.T) {
		textVal := "v1"
		builds := 0
		p := &truthHostComp{text: &textVal, builds: &builds}
		var sibVal Value[int]
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failPreP atomic.Bool

		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("s:%d", sibVal.Get(cx))).ID("sib")
		})
		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column()
			if failPreP.Load() {
				col.Child(Observe(func(*Cx) Element {
					panic("pre-p reset panic")
				}))
			}
			return col.Child(
				p,
				Embed(sibView),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. Incremental sibling update reuses p along path, leaving committed tape without Component: for p.
		b0 := builds
		h.do(func() { sibVal.Set(1) })
		h.Settle()
		noErrors(t, h)
		if builds != b0 {
			t.Fatalf("expected p reused across sibling update: builds %d -> %d", b0, builds)
		}
		var tapeHasComp bool
		h.do(func() {
			for k := range h.w.presented.verifyBuild.calls {
				if strings.HasPrefix(k, "Component:") {
					tapeHasComp = true
				}
			}
		})
		if tapeHasComp {
			t.Fatal("expected reused committed tape not to record Component: call for p")
		}

		// 2. Host re-renders, clears p via resetComponentOutput, then panics before p builds.
		failPreP.Store(true)
		h.do(func() { h.w.invalidate(root) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected pre-p failure error, got %v", h.Errors())
		}
		failPreP.Store(false)

		var postFailErr string
		h.do(func() {
			e := h.w.views[root]
			_, hasP := e.comps[p]
			switch {
			case hasP:
				postFailErr = "expected p dropped from e.comps after host reset panic"
			case h.w.repaintBlocked || h.w.needsFrame || e.dirty:
				postFailErr = fmt.Sprintf("unexpected block/dirty after pre-p reset panic: blocked=%v needs=%v dirty=%v",
					h.w.repaintBlocked, h.w.needsFrame, e.dirty)
			}
		})
		if postFailErr != "" {
			t.Fatal(postFailErr)
		}

		// 3. Immediate paint-only update must succeed on repaint & verification oracle with zero errors.
		h.do(func() { paintColor.Set(RGB(0x334455)) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("repaint verification failed after pre-p host reset panic: %v", h.Errors())
		}
		h.do(func() {
			if !h.w.presented.repainted {
				t.Fatal("expected immediate repaint after pre-p host reset panic")
			}
		})
		if n := truthFindNode(h, "root/lbl"); n == nil || n.text != "v1" {
			t.Fatalf("lbl = %+v, want v1", n)
		}
		if n := truthFindNode(h, "root/sib"); n == nil || n.text != "s:1" {
			t.Fatalf("sib = %+v, want s:1", n)
		}

		// Verify compTx non-nil before closing, close pump, then inspect saved rt directly.
		var rt *windowRuntime
		h.do(func() {
			rt = h.w
			if rt.compTx == nil {
				t.Fatal("expected non-nil compTx before Close")
			}
		})
		h.Close()
		if !rt.closed || rt.compTx != nil || len(rt.newComponents) != 0 || len(rt.managedComponents) != 0 ||
			len(rt.layerComponents) != 0 || len(rt.dynamicComponents) != 0 || len(rt.componentSites) != 0 ||
			len(rt.forEaches) != 0 || len(rt.stagedForEaches) != 0 {
			t.Fatalf("expected Close to release compTx and lifecycle tables, got closed=%v compTx=%+v new=%d managed=%d layer=%d dyn=%d sites=%d fe=%d staged=%d",
				rt.closed, rt.compTx, len(rt.newComponents), len(rt.managedComponents), len(rt.layerComponents),
				len(rt.dynamicComponents), len(rt.componentSites), len(rt.forEaches), len(rt.stagedForEaches))
		}
	})

	t.Run("UncommittedComponentAcrossUnvisitedCommitThenSubsequentFailure", func(t *testing.T) {
		uText := "u1"
		uBuilds := 0
		u := &truthHostComp{text: &uText, builds: &uBuilds, readTheme: true}
		var sibVal Value[int]
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var showU, failSibling, useDark atomic.Bool

		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("sib:%d", sibVal.Get(cx))).ID("sib")
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					th := LightTheme()
					if useDark.Load() {
						th = DarkTheme()
					}
					return WithTheme(th, func(*Cx) Element {
						if showU.Load() {
							col := Div().ID("u-wrap").Column().Child(u)
							if failSibling.Load() {
								col.Child(Div().ID("dup"), Div().ID("dup"))
							}
							return col
						}
						return Text("idle").ID("idle")
					})
				}),
				Embed(sibView),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. Frame 2 builds new uncommitted u inside WithTheme, then fails on duplicate ID sibling.
		showU.Store(true)
		failSibling.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected 1 duplicate ID error, got %v", h.Errors())
		}
		h.do(func() {
			e := h.w.views[root]
			r, ok := e.comps[u]
			if !ok || r.committed || r.overwritten || r.dirty || h.w.repaintBlocked {
				t.Fatalf("expected uncommitted u untriggered: ok=%v r=%+v blocked=%v", ok, r, h.w.repaintBlocked)
			}
			if h.w.compTx == nil || h.w.compTx.pending[componentUse{e, u}].output != r.output || len(h.w.compTx.overwritten) != 0 {
				t.Fatalf("expected u tracked in compTx.pending only: compTx=%+v", h.w.compTx)
			}
		})

		// 2. Frame 3 succeeds via full commit WITHOUT visiting u -> u remains uncommitted (r.committed == false) and compTx resets.
		showU.Store(false)
		failSibling.Store(false)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			sibVal.Set(1)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected error during unvisited commit: %v", h.Errors())
		}
		h.do(func() {
			if h.w.compTx != nil {
				t.Fatalf("expected compTx cleared after commit without visiting u, got %+v", h.w.compTx)
			}
		})

		// 3. Frame 4 changes theme so u rebuilds after Frame 3 commit, then fails again:
		// must NOT misclassify u as historical or block repaint.
		uText = "u2"
		bBeforeF4 := uBuilds
		useDark.Store(true)
		showU.Store(true)
		failSibling.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("expected 2nd failure error, got %v", h.Errors())
		}
		if uBuilds <= bBeforeF4 {
			t.Fatalf("expected u to rebuild on Frame 4 theme change: builds %d -> %d", bBeforeF4, uBuilds)
		}
		h.do(func() {
			e := h.w.views[root]
			r := e.comps[u]
			if r.committed || r.overwritten || r.dirty || h.w.repaintBlocked {
				t.Fatalf("misclassified uncommitted u as historical: r=%+v blocked=%v", r, h.w.repaintBlocked)
			}
			if h.w.compTx == nil || h.w.compTx.pending[componentUse{e, u}].output != r.output {
				t.Fatalf("expected u re-pending in compTx, got %+v", h.w.compTx)
			}
		})

		// 4. Subsequent paint-only update still takes repaint cleanly.
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected error on repaint after failed u: %v", h.Errors())
		}
		h.do(func() {
			if !h.w.presented.repainted {
				t.Fatal("expected repaint after uncommitted component failure")
			}
		})

		// 5. Real commit visiting u finally commits r.committed = true and clears compTx.
		failSibling.Store(false)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected error on final commit: %v", h.Errors())
		}
		h.do(func() {
			r := h.w.views[root].comps[u]
			if !r.committed || r.overwritten || h.w.compTx != nil {
				t.Fatalf("expected committed u and nil compTx after commit, r=%+v compTx=%+v", r, h.w.compTx)
			}
		})
		if n := truthFindNode(h, "root/u-wrap/lbl"); n == nil || n.text != "u2" {
			var got string
			if n != nil {
				got = n.text
			}
			t.Fatalf("committed u text = %q (node=%v), want u2", got, n != nil)
		}
	})
}

func TestLocalOutputScopeProductionZeroAllocs(t *testing.T) {
	w := &windowRuntime{passSeq: 1}
	b := &builder{w: w}
	allocs := testing.AllocsPerRun(200, func() {
		p1 := b.enterLocal(0, "theme", "root/theme")
		s := b.snapshotOutput()
		p2 := b.enterCached(s.peak)
		p3 := b.restoreDeclaredOutput(s)
		_ = b.freshLocalOutput()
		_ = b.freshListRow()
		_ = b.outputPeak(nil)
		_ = b.elementOutput()
		b.restoreOutputScope(p3)
		b.restoreOutputScope(p2)
		b.restoreOutputScope(p1)
	})
	if allocs != 0 {
		t.Fatalf("production outputScope operations allocs = %v, want 0", allocs)
	}
}

func TestOrdinaryComponentPureCacheHitZeroAllocs(t *testing.T) {
	comp := &truthHostComp{text: new("ok")}
	el := Text("ok").ID("lbl")
	parentCache := &viewBuildCache{safe: true, used: 2}
	root := newView(func(*Cx) Element { return comp })
	e := &viewEntry{
		view:      root,
		committed: true,
		output:    10,
		comps: map[Element]builtComponent{
			comp: {
				el:           el,
				scope:        "root",
				parentOutput: 10,
				output:       11,
				committed:    true,
				seen:         1,
				seenPass:     1,
			},
		},
	}
	w := &windowRuntime{
		views:   map[View]*viewEntry{root: e},
		gen:     2,
		passSeq: 2,
	}
	b := &builder{
		w:          w,
		viewBuilds: []*viewBuildCache{parentCache},
	}
	gotEl, gotOut, gotBuild := b.componentOutput(comp, comp, e, "root", LayoutDirectionLeftToRight, true, 10, false)
	if gotEl != el || gotOut != 11 || gotBuild != nil || w.compTx != nil {
		t.Fatalf("unexpected warm cache hit result: el=%v out=%d build=%v compTx=%+v", gotEl, gotOut, gotBuild, w.compTx)
	}
	var builds int
	comp.builds = &builds
	allocs := testing.AllocsPerRun(500, func() {
		w.gen++
		w.passSeq++
		_, _, _ = b.componentOutput(comp, comp, e, "root", LayoutDirectionLeftToRight, true, 10, false)
	})
	if allocs != 0 {
		t.Fatalf("pure committed ordinary component cache hit allocs = %v, want 0", allocs)
	}
	if builds != 0 {
		t.Fatalf("pure cache hit unexpectedly invoked Build %d times", builds)
	}
	if w.compTx != nil {
		t.Fatalf("pure cache hit unexpectedly allocated compTx: %+v", w.compTx)
	}
}

type panicSnapshotSkipEl struct{}

func (*panicSnapshotSkipEl) isElement()             {}
func (*panicSnapshotSkipEl) validateSkipKey()       {}
func (*panicSnapshotSkipEl) skipType() reflect.Type { return reflect.TypeFor[*panicSnapshotSkipEl]() }
func (*panicSnapshotSkipEl) sameSkipInput(any) bool { return false }
func (*panicSnapshotSkipEl) snapshotSkipInput() any { panic("boom in snapshotSkipInput") }
func (*panicSnapshotSkipEl) buildSkip(*Cx) Element  { return Text("never").ID("never") }

func TestTruthIsolationTransactionAndCloseMatrix(t *testing.T) {
	t.Run("UncommittedHostFailureHideThenThemeFailAndSameInputHitRecommit", func(t *testing.T) {
		var showChild, showTarget, useDark, failFrame atomic.Bool
		var childText atomic.Pointer[string]
		s1 := "v1"
		childText.Store(&s1)
		builds := 0
		comp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			_ = cx.Theme()
			if !cx.w.verifying() && !cx.w.rechecking {
				builds++
			}
			return Text(*childText.Load()).ID("c-lbl")
		}}
		childHost := newView(func(*Cx) Element {
			return WithTheme(nil, func(*Cx) Element {
				col := Div().ID("ch").Column()
				if showTarget.Load() {
					col.Child(comp)
				} else {
					col.Child(Text("hidden").ID("hidden"))
				}
				if failFrame.Load() {
					col.Child(Div().ID("dup"), Div().ID("dup"))
				}
				return col
			})
		})
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
				WithTheme(nil, func(*Cx) Element {
					if !showChild.Load() {
						return Text("no-child").ID("nc")
					}
					th := LightTheme()
					if useDark.Load() {
						th = DarkTheme()
					}
					return WithTheme(th, func(*Cx) Element {
						return Embed(childHost)
					})
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Subcase 1: Brand-new uncommitted childHost fails on its first frame while building comp,
		// then commits with comp hidden, then switches theme & fails building comp -> must NOT block repaint.
		showChild.Store(true)
		showTarget.Store(true)
		failFrame.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected initial childHost build failure, got %v", h.Errors())
		}
		var failErr string
		h.do(func() {
			if e := h.w.views[childHost]; e != nil && e.committed {
				failErr = "expected failed new childHost to remain uncommitted"
			}
		})
		if failErr != "" {
			t.Fatal(failErr)
		}

		showTarget.Store(false)
		failFrame.Store(false)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			if ce := h.w.views[childHost]; ce != nil {
				h.w.dropViewBuild(ce)
			}
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected error committing childHost with hidden comp: %v", h.Errors())
		}

		s2 := "v2"
		childText.Store(&s2)
		useDark.Store(true)
		showTarget.Store(true)
		failFrame.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			if ce := h.w.views[childHost]; ce != nil {
				h.w.dropViewBuild(ce)
			}
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("expected failure on themed show after hide, got %v", h.Errors())
		}
		var f3Err string
		h.do(func() {
			if h.w.repaintBlocked {
				f3Err = fmt.Sprintf("uncommitted component rebuilt under new theme must not block repaint: rootDirty=%v childDirty=%v comps=%+v compTx=%+v",
					h.w.views[root].dirty, h.w.views[childHost].dirty, h.w.views[childHost].comps, h.w.compTx)
				return
			}
			paintColor.Set(RGB(0x445566))
		})
		if f3Err != "" {
			t.Fatal(f3Err)
		}
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected error on legal repaint: %v", h.Errors())
		}
		var repOk bool
		h.do(func() { repOk = h.w.presented.repainted })
		if !repOk {
			t.Fatal("expected legal repaint when comp was never previously committed")
		}

		// Subcase 2: Same-input cache hit publishes r.committed = true, then subsequent overwrite failure blocks repaint.
		bBeforeHit := builds
		failFrame.Store(false)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			if ce := h.w.views[childHost]; ce != nil {
				h.w.dropViewBuild(ce)
			}
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected error on same-input recovery commit: %v", h.Errors())
		}
		if builds != bBeforeHit {
			t.Fatalf("expected same-input cache hit (0 Build calls), got %d -> %d", bBeforeHit, builds)
		}
		var hitErr string
		h.do(func() {
			r := h.w.views[childHost].comps[comp]
			if !r.committed || r.overwritten || h.w.compTx != nil {
				hitErr = fmt.Sprintf("expected same-input hit promoted to committed: r=%+v compTx=%+v", r, h.w.compTx)
			}
		})
		if hitErr != "" {
			t.Fatal(hitErr)
		}

		s3 := "v3"
		childText.Store(&s3)
		useDark.Store(false)
		failFrame.Store(true)
		h.do(func() {
			h.w.dropViewBuild(h.w.views[root])
			if ce := h.w.views[childHost]; ce != nil {
				h.w.dropViewBuild(ce)
			}
			h.w.markDirty()
		})
		h.Settle()
		if len(h.Errors()) != 3 {
			t.Fatalf("expected overwrite failure, got %v", h.Errors())
		}
		var owErr string
		h.do(func() {
			r := h.w.views[childHost].comps[comp]
			if !r.overwritten || !r.dirty || !h.w.repaintBlocked {
				owErr = fmt.Sprintf("expected dirty overwritten & repaintBlocked after real commit then overwrite failure: r=%+v blocked=%v", r, h.w.repaintBlocked)
				return
			}
			failFrame.Store(false)
			h.w.dropViewBuild(h.w.views[root])
			if ce := h.w.views[childHost]; ce != nil {
				h.w.dropViewBuild(ce)
			}
			h.w.markDirty()
		})
		if owErr != "" {
			t.Fatal(owErr)
		}
		h.Settle()
		if len(h.Errors()) != 3 {
			t.Fatalf("unexpected error on final convergence: %v", h.Errors())
		}
		if n := truthFindNode(h, "root/ch/c-lbl"); n == nil || n.text != "v3" {
			t.Fatalf("converged comp text = %+v, want v3", n)
		}
	})

	t.Run("Pass2ExitWholeTreeInheritanceStaleOuterAndTrackedRoundTrip", func(t *testing.T) {
		// 1. Safe outer committed tracked=false -> unsafe hit under SAME owner/output sets tracked=true
		// (without entering pending/overwritten) -> fail -> safe 2-pass reuseWhole keeps & resets tracked=false.
		// Also verifies downstream sibling staling outer cache does not block compTxReachedFinal commit.
		var unsafeMode, wrapInRow, showSubView, failBuild Value[bool]
		var boxW Value[float32]
		boxW.Set(60)
		staticTxt := "static-track"
		staticComp := &localCallbackComp{buildFn: func(*Cx) Element {
			return Text(staticTxt).ID("sc-lbl")
		}}
		subComp := &localCallbackComp{buildFn: func(*Cx) Element { return Text("sub-comp").ID("sc-inner") }}
		subView := newView(func(*Cx) Element { return Div().ID("sv").Child(subComp) })
		var sibTrigger Value[int]
		var pass2Hit atomic.Bool
		var outerHost View
		outerHost = newView(func(*Cx) Element {
			// Render runs once so outerHost.output == parentOutput stays constant across frames.
			// Memo (*skipSlot) is not an ordinary component and never enters compTx pending/overwritten.
			return Div().ID("oh").Column().Child(
				Memo(0, func(cx *Cx) Element {
					if unsafeMode.Get(cx) {
						return truthValueNoopComp{}
					}
					return Text("safe-gate").ID("gate")
				}),
				staticComp,
			)
		})
		sibView := newView(func(cx *Cx) Element {
			st := sibTrigger.Get(cx)
			if st > 0 && !cx.w.verifying() && !cx.w.rechecking {
				// Stale outerHost's current cache after outerHost was reused in pass 2 without marking invalidation failure.
				if oe := cx.w.views[outerHost]; oe != nil && oe.build != nil {
					cx.w.staleView(oe.build)
				}
			}
			return Text(fmt.Sprintf("sib:%d", st)).ID("sib-lbl")
		})
		root := newView(func(cx *Cx) Element {
			wrap := Div().ID("oh-wrap")
			if wrapInRow.Get(cx) {
				wrap.Row()
			} else {
				wrap.Column()
			}
			wrap.Child(Embed(outerHost))
			col := Div().ID("root").Column().Child(
				Div().ID("sizer").Width(boxW.Get(cx)).Height(20).OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width >= 90 && !pass2Hit.Swap(true) {
						sibTrigger.Set(1)
						showSubView.Set(false)
					}
				}),
				wrap,
				Embed(sibView),
			)
			if showSubView.Get(cx) {
				col.Child(Embed(subView))
			}
			if failBuild.Get(cx) {
				col.Child(Div().ID("dup"), Div().ID("dup"))
			}
			return col
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220})
		defer h.Close()
		noErrors(t, h)
		var out0 uint64
		var initErr string
		h.do(func() {
			r, ok := h.w.views[outerHost].comps[staticComp]
			if !ok || !r.committed || r.tracked || r.build != nil || r.output == 0 {
				initErr = fmt.Sprintf("expected initial committed staticComp under outerHost with tracked=false build=nil, got ok=%v %+v", ok, r)
				return
			}
			out0 = r.output
		})
		if initErr != "" {
			t.Fatal(initErr)
		}

		// Hit staticComp inside unsafe outerHost build under the same owner & output, then fail -> tracked=true only.
		h.do(func() {
			unsafeMode.Set(true)
			wrapInRow.Set(true)
			failBuild.Set(true)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure after unsafe dynamic hit")
		}
		var failChkErr string
		h.do(func() {
			oe := h.w.views[outerHost]
			if oe == nil {
				failChkErr = "missing outerHost viewEntry"
				return
			}
			r, ok := oe.comps[staticComp]
			if !ok || r.output != out0 || !r.committed || !r.tracked || r.overwritten {
				failChkErr = fmt.Sprintf("expected same owner/output tracked=true without overwrite after fail: ok=%v out=%d wantOut=%d r=%+v", ok, r.output, out0, r)
				return
			}
			tx := h.w.compTx
			if tx == nil || len(tx.pending) != 0 || len(tx.overwritten) != 0 {
				failChkErr = fmt.Sprintf("expected empty pending/overwritten around tracked staticComp hit, got compTx=%+v", tx)
			}
		})
		if failChkErr != "" {
			t.Fatal(failChkErr)
		}

		// Recover cleanly under safe 2-pass reuseWhole (subView exits in pass 2, outerHost stale after pass 2 reuse, comp keeps same output & resets tracked=false).
		errBefore := len(h.Errors())
		h.do(func() {
			unsafeMode.Set(false)
			wrapInRow.Set(false)
			failBuild.Set(false)
			showSubView.Set(true)
			boxW.Set(95)
		})
		h.Settle()
		if errs := h.Errors(); len(errs) != errBefore {
			t.Fatalf("unexpected errors on safe 2-pass recovery: %v", errs[errBefore:])
		}
		if !pass2Hit.Load() {
			t.Fatal("expected 2-pass OnSizeChange recovery")
		}
		var p2Err string
		h.do(func() {
			oe := h.w.views[outerHost]
			r, ok := oe.comps[staticComp]
			if !ok || r.output != out0 || !r.committed || r.tracked || h.w.compTx != nil {
				p2Err = fmt.Sprintf("expected staticComp preserved with same output=%d, committed, tracked reset=false, compTx=nil: ok=%v r=%+v compTx=%+v", out0, ok, r, h.w.compTx)
				return
			}
			if se := h.w.views[subView]; se != nil {
				if sr := se.comps[subComp]; sr.committed {
					p2Err = fmt.Sprintf("pass-2 exited subView child must not promote to committed: %+v", sr)
					return
				}
			}
		})
		if p2Err != "" {
			t.Fatal(p2Err)
		}
		// Advance one more frame (new generation) so liveness reaps pass-2 exited subView from w.views.
		h.do(func() { sibTrigger.Set(2) })
		h.Settle()
		var subExists bool
		h.do(func() { _, subExists = h.w.views[subView] })
		if subExists {
			t.Fatal("expected pass-2 exited subView to be released after next commit generation")
		}
	})

	t.Run("ExitedOverwrittenStaticParentEvictsManagedKeyedStateChildWithoutLeak", func(t *testing.T) {
		var parentBranch Value[bool]
		parentBranch.Set(true)
		var outerTick Value[int]
		var failNext atomic.Bool
		var initPtrs []*truthKeyBox
		mChild := &localCallbackComp{buildFn: func(cx *Cx) Element {
			// Managed only via KeyedState (reads NO Value -> r.build == nil).
			ks := KeyedState[truthKeyBox](cx, "evict-key")
			if ks.seq == 0 {
				ks.seq = len(initPtrs) + 1
				initPtrs = append(initPtrs, ks)
			}
			return Text(fmt.Sprintf("m:%d", ks.seq)).ID("m-lbl")
		}}
		sChild := &localCallbackComp{buildFn: func(*Cx) Element {
			return Text("s-unmanaged").ID("s-lbl")
		}}
		var staticProp = "s1"
		pStatic := &localCallbackComp{buildFn: func(*Cx) Element {
			return Div().ID("p-box").Child(mChild, sChild, Text(staticProp).ID("p-txt"))
		}}
		// Wrap pStatic in WithTheme so pStatic's parentOutput is a lexical local output
		// rather than outerComp's retired component output; only static eviction can release pStatic and sChild.
		outerComp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			_ = outerTick.Get(cx)
			if parentBranch.Get(cx) {
				col := Div().ID("o-wrap").Child(WithTheme(nil, func(*Cx) Element { return pStatic }))
				if failNext.Load() {
					col.Child(Div().ID("dup"), Div().ID("dup"))
				}
				return col
			}
			return Text("branch-off").ID("off")
		}}
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(outerComp)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if len(initPtrs) != 1 {
			t.Fatalf("expected 1 initial KeyedState init, got %d", len(initPtrs))
		}
		ptr0 := initPtrs[0]

		// Overwrite pStatic + fail so pStatic sits in tx.overwritten while still unmanaged (!isManagedComponent).
		staticProp = "s2"
		failNext.Store(true)
		h.do(func() { outerTick.Set(1) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected overwrite fail, got %v", h.Errors())
		}
		wantKey := keyedKey{view: root, id: "root/o-wrap/p-box/evict-key", typ: reflect.TypeFor[truthKeyBox]()}
		var preErr string
		h.do(func() {
			e := h.w.views[root]
			if h.w.isManagedComponent(e, pStatic) || h.w.isManagedComponent(e, sChild) {
				preErr = "pStatic and sChild must remain unmanaged static components"
				return
			}
			pr, pok := e.comps[pStatic]
			if !pok || !pr.overwritten || !pr.dirty {
				preErr = fmt.Sprintf("expected overwritten dirty pStatic before exit, got pok=%v %+v", pok, pr)
				return
			}
			mr, mok := e.comps[mChild]
			if !mok || mr.build != nil {
				preErr = fmt.Sprintf("expected Value-less KeyedState mChild present with nil build before exit, got mok=%v build=%p", mok, mr.build)
				return
			}
			sr, sok := e.comps[sChild]
			if !sok || sr.build != nil {
				preErr = fmt.Sprintf("expected static sChild present with nil build before exit, got sok=%v build=%p", sok, sr.build)
				return
			}
			if ke := h.w.keyed[wantKey]; ke == nil || ke.val != ptr0 {
				preErr = fmt.Sprintf("expected KeyedState original pointer before exit, got %+v", ke)
				return
			}
			for _, u := range h.w.newComponents {
				if u.owner == e && (u.component == pStatic || u.component == mChild || u.component == sChild) {
					preErr = fmt.Sprintf("unexpected component %+v in newComponents before exit", u)
					return
				}
			}
			for _, grp := range h.w.dynamicComponents {
				for u := range grp {
					if u.owner == e && (u.component == pStatic || u.component == mChild || u.component == sChild) {
						preErr = fmt.Sprintf("unexpected component %+v in dynamicComponents before exit", u)
						return
					}
				}
			}
		})
		if preErr != "" {
			t.Fatal(preErr)
		}

		// Switch outerComp branch off pStatic without re-rendering root -> overwritten static eviction must release pStatic, sChild & mChild.
		failNext.Store(false)
		h.do(func() { parentBranch.Set(false) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected errors switching branch off pStatic: %v", h.Errors())
		}
		var postErr string
		h.do(func() {
			e := h.w.views[root]
			if _, hasP := e.comps[pStatic]; hasP {
				postErr = "expected exited overwritten static parent pStatic to be evicted"
				return
			}
			if _, hasS := e.comps[sChild]; hasS {
				postErr = "expected static child sChild under evicted pStatic to be released in same commit"
				return
			}
			if _, hasM := e.comps[mChild]; hasM {
				postErr = "expected managed child mChild under evicted pStatic to be released in same commit"
				return
			}
			if _, exists := h.w.keyed[wantKey]; exists {
				postErr = fmt.Sprintf("expected KeyedState %+v deleted from w.keyed", wantKey)
				return
			}
			if len(h.w.retiredKeys) != 0 {
				postErr = fmt.Sprintf("expected w.retiredKeys empty after commit, len=%d", len(h.w.retiredKeys))
			}
		})
		if postErr != "" {
			t.Fatal(postErr)
		}

		// Switch back onto pStatic -> mChild must allocate a brand-new KeyedState instance!
		h.do(func() { parentBranch.Set(true) })
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected errors returning to pStatic branch: %v", h.Errors())
		}
		if len(initPtrs) != 2 || initPtrs[1] == ptr0 {
			t.Fatalf("expected fresh KeyedState object on re-entry, got ptrs=%+v", initPtrs)
		}
		if n := truthFindNode(h, "root/o-wrap/p-box/m-lbl"); n == nil || n.text != "m:2" {
			t.Fatalf("re-entered mChild text = %+v, want m:2", n)
		}
	})

	t.Run("NonManagedDynamicDialogHideFailRemove", func(t *testing.T) {
		var openDialog, hideDialog, failFrame Value[bool]
		var boxW Value[float32]
		boxW.Set(60)
		var pass2Hit atomic.Bool
		dlgText := "dlg-v1"
		dlgComp := &localCallbackComp{buildFn: func(*Cx) Element {
			return Text(dlgText).ID("dlg-txt")
		}}
		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(
				Div().ID("sz").Width(boxW.Get(cx)).Height(20).OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width >= 90 && !pass2Hit.Swap(true) {
						boxW.Set(90)
					}
				}),
				Text("base").ID("base"),
			)
			if openDialog.Get(cx) {
				dlg := Dialog("my-dlg").Title("Confirm").Content(dlgComp)
				if failFrame.Get(cx) {
					dlg.Content(Div().Column().Child(dlgComp, Div().ID("dup"), Div().ID("dup")))
				}
				if hideDialog.Get(cx) {
					col.Child(Div().Hidden(true).Child(dlg))
				} else {
					col.Child(dlg)
				}
			}
			return col
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220})
		defer h.Close()
		noErrors(t, h)

		// Step 1: open visible dialog in a failing frame -> dlgComp enters layerComponents/newComponents
		// and survives rollback in e.comps/w.layerComponents for the next frame.
		h.do(func() {
			openDialog.Set(true)
			hideDialog.Set(false)
			failFrame.Set(true)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected failed dialog frame error, got %v", h.Errors())
		}
		var hasDlg, inLayer, committed bool
		var rootChildren int
		inspectDlg := func() {
			h.do(func() {
				e := h.w.views[root]
				var bc builtComponent
				bc, hasDlg = e.comps[dlgComp]
				committed = bc.committed
				_, inLayer = h.w.layerComponents[componentUse{e, dlgComp}]
				rootChildren = len(h.w.presented.root.children)
			})
		}
		inspectDlg()
		if !hasDlg || !inLayer {
			t.Fatalf("step 1: expected failed visible dialog component tracked in e.comps and layerComponents, got hasDlg=%v inLayer=%v", hasDlg, inLayer)
		}

		// Step 2: recover visible dialog across a 2-pass OnSizeChange rebuild -> dlgComp commits and stays mounted.
		h.do(func() {
			failFrame.Set(false)
			boxW.Set(95)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("step 2: unexpected error recovering visible dialog frame: %v", h.Errors())
		}
		if !pass2Hit.Load() {
			t.Fatal("step 2: expected 2-pass OnSizeChange rebuild")
		}
		if h.Find("root/my-dlg/body/dlg-txt") == nil {
			t.Fatal("step 2: expected visible dialog component mounted at root/my-dlg/body/dlg-txt")
		}
		inspectDlg()
		if !hasDlg || !committed {
			t.Fatalf("step 2: expected visible dialog component committed after 2-pass recovery, got hasDlg=%v committed=%v", hasDlg, committed)
		}

		// Step 3: hide dialog ancestor while openDialog stays true -> layer unmounts and component is released.
		h.do(func() {
			hideDialog.Set(true)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("step 3: unexpected error hiding dialog ancestor: %v", h.Errors())
		}
		inspectDlg()
		if rootChildren != 1 || h.Find("root/my-dlg") != nil {
			t.Fatalf("step 3: hidden ancestor dialog must not mount a layer: rootChildren=%d found=%v", rootChildren, h.Find("root/my-dlg") != nil)
		}
		if hasDlg || inLayer {
			t.Fatalf("step 3: expected hidden ancestor dialog component released from e.comps and layerComponents, got hasDlg=%v inLayer=%v", hasDlg, inLayer)
		}

		// Step 4: failing content inside hidden ancestor dialog does not mount, error, or register component; cleanup stays clean.
		h.do(func() {
			failFrame.Set(true)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("step 4: hidden ancestor dialog with failing content must not error: %v", h.Errors())
		}
		inspectDlg()
		if rootChildren != 1 || h.Find("root/my-dlg") != nil || hasDlg || inLayer {
			t.Fatalf("step 4: hidden failing dialog leaked layer or component: rootChildren=%d found=%v hasDlg=%v inLayer=%v",
				rootChildren, h.Find("root/my-dlg") != nil, hasDlg, inLayer)
		}

		h.do(func() {
			openDialog.Set(false)
			hideDialog.Set(false)
			failFrame.Set(false)
		})
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("step 4 cleanup: unexpected error closing dialog: %v", h.Errors())
		}
		inspectDlg()
		if rootChildren != 1 || hasDlg || inLayer {
			t.Fatalf("step 4 cleanup: residual layer or component after close: rootChildren=%d hasDlg=%v inLayer=%v", rootChildren, hasDlg, inLayer)
		}
	})

	t.Run("RepaintVerifyCommittedSnapshotDirectionsAliasesOrphansAndDiagnostics", func(t *testing.T) {
		var panicMemoSnapshot atomic.Bool
		var createAliasOnFail atomic.Bool
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		feM := NewModel(func(s string) string { return s }, "a")
		aliasComp := &truthHostComp{text: new("alias"), readTheme: true}
		var hostDirBuilds atomic.Int32
		dirComp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			hostDirBuilds.Add(1)
			dir := cx.LayoutDirection()
			return Text(fmt.Sprint(dir)).ID("dir-lbl")
		}}
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					col := Div().ID("wrap").Column().Child(
						WithTheme(DarkTheme(), func(*Cx) Element {
							return Memo(1, func(*Cx) Element {
								return Text("memo-ok").ID("m-lbl")
							})
						}),
					)
					if createAliasOnFail.Load() {
						col.Child(
							WithTheme(LightTheme(), func(*Cx) Element { return Div().ID("fa1").Child(aliasComp) }),
							WithTheme(DarkTheme(), func(*Cx) Element { return Div().ID("fa2").Child(aliasComp) }),
						)
					}
					if panicMemoSnapshot.Load() {
						// Custom skipElement panics in snapshotSkipInput() AFTER validation to verify
						// no orphan slot is installed in w.skipSlots.
						col.Child(&panicSnapshotSkipEl{})
					}
					col.Child(
						dirComp,
						ForEach(feM, func(_ *Cx, s string) Element { return Text(s).ID("fe-lbl") }).ID("fe"),
					)
					return col
				}),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Verify presented.verifyBuild.views has all direct viewEntry.build & builtComponent.build == nil.
		var baseViewsSnapshot map[View]*viewEntry
		var committedPass0 uint64
		var skipCountBefore int
		var snapErr string
		h.do(func() {
			baseViewsSnapshot = h.w.presented.verifyBuild.views
			if baseViewsSnapshot == nil {
				snapErr = "missing verifyBuild.views snapshot on commit"
				return
			}
			for _, ve := range baseViewsSnapshot {
				if ve.build != nil {
					snapErr = fmt.Sprintf("verifyBuild.views entry retained non-nil viewEntry.build: %p", ve.build)
					return
				}
				for ck, cr := range ve.comps {
					if cr.build != nil {
						snapErr = fmt.Sprintf("verifyBuild.views comp %T retained non-nil builtComponent.build: %p", ck, cr.build)
						return
					}
				}
			}
			committedPass0 = h.w.committedPass
			skipCountBefore = len(h.w.skipSlots)
		})
		if snapErr != "" {
			t.Fatal(snapErr)
		}

		// Verify snapshotVerifyViews clones non-nil empty comps maps and preserves nil comps as nil.
		vEmpty := newView(func(*Cx) Element { return Text("empty") })
		vNil := newView(func(*Cx) Element { return Text("nil") })
		emptyComps := make(map[Element]builtComponent)
		snapSrc := map[View]*viewEntry{
			vEmpty: {view: vEmpty, comps: emptyComps},
			vNil:   {view: vNil, comps: nil},
		}
		snapOut := snapshotVerifyViews(snapSrc)
		emptyComps[&localCallbackComp{buildFn: func(*Cx) Element { return Text("x") }}] = builtComponent{output: 99}
		if snapOut[vEmpty].comps == nil || len(snapOut[vEmpty].comps) != 0 {
			t.Fatalf("snapshotVerifyViews aliased non-nil empty comps map: got %+v", snapOut[vEmpty].comps)
		}
		if snapOut[vNil].comps != nil {
			t.Fatalf("snapshotVerifyViews converted nil comps to non-nil: got %+v", snapOut[vNil].comps)
		}

		// Failed rebuild switches App/Window direction LTR->RTL, creates failing alias & panicking Skip snapshot.
		createAliasOnFail.Store(true)
		panicMemoSnapshot.Store(true)
		var orphanSkipCount int
		h.Run(func(a *App) {
			a.SetLayoutDirection(LayoutDirectionRightToLeft)
			h.w.handle.SetLayoutDirection(LayoutDirectionRightToLeft)
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected Skip snapshot panic failure")
		}
		h.do(func() { orphanSkipCount = len(h.w.skipSlots) })
		if orphanSkipCount != skipCountBefore {
			t.Fatalf("panicking snapshotSkipInput left orphan skip slot: %d -> %d", skipCountBefore, orphanSkipCount)
		}
		createAliasOnFail.Store(false)
		panicMemoSnapshot.Store(false)

		// Consecutive paint-only repaints must freeze presented LTR direction, ignore orphan fail alias, and keep baseViewsSnapshot unchanged.
		buildsBeforeRepaint := hostDirBuilds.Load()
		for i, col := range []Color{RGB(0x223344), RGB(0x334455)} {
			h.do(func() { paintColor.Set(col) })
			h.Settle()
			if len(h.Errors()) != 1 {
				t.Fatalf("consecutive repaint %d produced unexpected error: %v", i, h.Errors())
			}
			var repErr string
			h.do(func() {
				if !h.w.presented.repainted || h.w.committedPass != committedPass0 {
					repErr = fmt.Sprintf("repaint %d state mismatch: repainted=%v pass=%d vs %d", i, h.w.presented.repainted, h.w.committedPass, committedPass0)
					return
				}
				if h.w.presented.verifyBuild.views[root] != baseViewsSnapshot[root] {
					repErr = fmt.Sprintf("repaint %d mutated base.views entry pointer", i)
				}
			})
			if repErr != "" {
				t.Fatal(repErr)
			}
		}
		if hostDirBuilds.Load() != buildsBeforeRepaint {
			t.Fatalf("repaint re-ran dirComp Build: %d -> %d", buildsBeforeRepaint, hostDirBuilds.Load())
		}

		// Restore LTR direction and commit cleanly before independent diagnostic checks.
		h.Run(func(a *App) {
			a.SetLayoutDirection(LayoutDirectionLeftToRight)
			h.w.handle.SetLayoutDirection(LayoutDirectionLeftToRight)
			h.w.markDirty()
		})
		if len(h.Errors()) != 1 {
			t.Fatalf("unexpected error restoring LTR direction: %v", h.Errors()[1:])
		}

		// 1. Protected initErr diagnostic when committed skip slot is missing before repaint.
		var savedSkips map[skipSlotKey]*skipSlot
		errCur := len(h.Errors())
		h.do(func() {
			savedSkips = maps.Clone(h.w.skipSlots)
			clear(h.w.skipSlots)
			paintColor.Set(RGB(0x445566))
		})
		h.Settle()
		errsAfterSkipDel := h.Errors()[errCur:]
		if len(errsAfterSkipDel) == 0 || !strings.Contains(errsAfterSkipDel[0].Error(), "missing committed skip slot") {
			t.Fatalf("expected protected missing skip slot error from finish, got %v", errsAfterSkipDel)
		}
		h.do(func() { h.w.skipSlots = savedSkips })

		// 2. Protected initErr diagnostic when committed ForEach slot is missing before repaint.
		var savedFEs map[forEachSlotKey]*forEachSlot
		errCur = len(h.Errors())
		h.do(func() {
			savedFEs = maps.Clone(h.w.forEaches)
			clear(h.w.forEaches)
			paintColor.Set(RGB(0x556677))
		})
		h.Settle()
		errsAfterFEDel := h.Errors()[errCur:]
		if len(errsAfterFEDel) == 0 || !strings.Contains(errsAfterFEDel[0].Error(), "missing committed ForEach slot") {
			t.Fatalf("expected protected missing ForEach slot error from finish, got %v", errsAfterFEDel)
		}
		h.do(func() { h.w.forEaches = savedFEs })

		// 3. Real dirty negative check reaches verification.finish independently.
		errCur = len(h.Errors())
		h.do(func() {
			h.w.views[root].dirty = true
			paintColor.Set(RGB(0x667788))
		})
		h.Settle()
		if errsDirty := h.Errors()[errCur:]; len(errsDirty) == 0 || !strings.Contains(errsDirty[0].Error(), "repaint skipped invalidated view") {
			t.Fatalf("expected repaint dirty view verifier diagnostic, got %v", errsDirty)
		}
	})

	t.Run("KeyedPanicSafeAndTrayPanelInitFailureCleanup", func(t *testing.T) {
		// 1. KeyedState panic recovery with deleted w.keyed[k] leaves no nil panic and restores only existing keys.
		vPan := newView(func(*Cx) Element { return nil })
		kKeep := keyedKey{view: vPan, id: "root/keep", typ: reflect.TypeFor[truthKeyBox]()}
		kDrop := keyedKey{view: vPan, id: "root/drop", typ: reflect.TypeFor[truthKeyBox]()}
		wPan := &windowRuntime{
			app:   &App{},
			views: map[View]*viewEntry{},
			keyed: map[keyedKey]*keyedEntry{
				kKeep: {val: &truthKeyBox{seq: 1}, uses: 1},
				kDrop: {val: &truthKeyBox{seq: 2}, uses: 1},
			},
		}
		var compRef *localCallbackComp
		compRef = &localCallbackComp{buildFn: func(cx *Cx) Element {
			delete(wPan.keyed, kDrop)
			panic("boom after keyed delete")
		}}
		ePan := &viewEntry{view: vPan, committed: true}
		wPan.views[vPan] = ePan
		wPan.keyedUses = map[keyedOwner]map[keyedKey]struct{}{
			{vPan, compRef}: {kKeep: {}, kDrop: {}},
		}
		func() {
			defer func() { _ = recover() }()
			bPan := &builder{w: wPan}
			bPan.componentOutput(compRef, compRef, ePan, "root", LayoutDirectionLeftToRight, true, 1, false)
		}()
		restored := wPan.keyedUses[keyedOwner{vPan, compRef}]
		if len(restored) != 1 || func() bool { _, ok := restored[kKeep]; return !ok }() || wPan.keyed[kKeep].uses != 1 {
			t.Fatalf("expected only kKeep restored with uses=1, got map=%+v uses=%d", restored, wPan.keyed[kKeep].uses)
		}

		// 2. Real NewTrayPanel initialization failure cleans compTx, forEaches and staged candidates via clearComponentLifecycleOnClose.
		var capturedRT *windowRuntime
		platErr := &errTrayPanelPlatform{
			onNewPanel: func(h platform.Handler) error {
				ph, ok := h.(*platformHandler)
				if !ok {
					return errors.New("unexpected handler type")
				}
				capturedRT = ph.rt()
				vDummy := newView(func(*Cx) Element { return Text("tp") })
				eDummy := &viewEntry{view: vDummy, comps: map[Element]builtComponent{}}
				slot := &forEachSlot{slotKey: forEachSlotKey{owner: eDummy, scope: "tp-fe"}, staged: true, stagedFresh: true}
				eDummy.comps[slot] = builtComponent{}
				capturedRT.views[vDummy] = eDummy
				capturedRT.forEaches = map[forEachSlotKey]*forEachSlot{slot.slotKey: slot}
				capturedRT.stagedForEaches = []*forEachSlot{slot}
				capturedRT.compTx = &compCommitState{cleared: map[componentUse]struct{}{{}: {}}}
				return errors.New("mock tray panel create failure")
			},
		}
		aTray := newApp(platErr, nil)
		defer aTray.leaveUIThread(aTray.enterUIThread())
		var trayErrs []error
		aTray.OnError(func(err error) { trayErrs = append(trayErrs, err) })
		tr, err := aTray.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 200, Height: 120, Root: emptyView()},
		})
		if err != nil {
			t.Fatalf("NewTray failed: %v", err)
		}
		tr.OpenPanel()
		if capturedRT == nil {
			t.Fatal("expected NewTrayPanel mock callback to capture windowRuntime")
		}
		if !capturedRT.closed || capturedRT.compTx != nil || len(capturedRT.forEaches) != 0 || len(capturedRT.stagedForEaches) != 0 {
			t.Fatalf("NewTrayPanel init failure leaked lifecycle state: closed=%v compTx=%+v fe=%d stagedFE=%d",
				capturedRT.closed, capturedRT.compTx, len(capturedRT.forEaches), len(capturedRT.stagedForEaches))
		}
		if tr.PanelOpen() || len(trayErrs) != 1 {
			t.Fatalf("expected closed panel and 1 error, open=%v errs=%v", tr.PanelOpen(), trayErrs)
		}
	})

	t.Run("CrossFailureListRowOverwriteHostResetPrePanicConsecutiveFailRepaintConverge", func(t *testing.T) {
		m := NewModel(func(int) string { return "k" }, 10)
		builds := 0
		p := &truthListComp{model: m, builds: &builds}
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failPreList, triggered atomic.Bool
		var boxW float32 = 70
		canvasView := newView(func(*Cx) Element {
			return Canvas(func(pt *Painter) {
				pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
			}).ID("cv").Size(20)
		})
		var listHost View
		listHost = newView(func(*Cx) Element {
			col := Div().ID("lh").Column()
			if failPreList.Load() {
				col.Child(Observe(func(*Cx) Element {
					panic("boom pre-list after host reset")
				}))
			}
			return col.Child(
				List("ls", m, func(_ *Cx, _ int, _ int) Element { return p }).RowHeight(32).Width(200).Height(64),
			)
		})
		root := newView(func(*Cx) Element {
			return WithTheme(nil, func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("sz").Width(boxW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 90 && !triggered.Swap(true) {
							failPreList.Store(true)
							cx.w.invalidate(listHost)
						}
					}),
					Embed(listHost),
					Embed(canvasView),
				)
			})
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := truthFindNode(h, "root/lh/ls/k/lbl"); n == nil || n.text != "10" {
			t.Fatalf("initial list label = %+v, want 10", n)
		}

		// 1. Frame Pass 1 overwrites List row p (10 -> 15); OnSizeChange triggers Pass 2 where
		// listHost.Render resets comps (recording p into tx.cleared) and Observe panics before List.
		// replayInterPass then automatically drives a consecutive failed frame (total 2 errors)
		// without setting repaintBlocked.
		buildsBefore := builds
		boxW = 90
		h.do(func() {
			m.Set(0, 15)
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		if !triggered.Load() {
			t.Fatal("expected OnSizeChange to trigger Pass 2")
		}
		if builds != buildsBefore+1 {
			t.Fatalf("expected List row p to rebuild once in Pass 1 before Pass 2 clear: %d -> %d", buildsBefore, builds)
		}
		if len(h.Errors()) != 2 {
			t.Fatalf("expected 2 errors (Pass 2 + automatic replayInterPass retry), got %v", h.Errors())
		}
		var s2Err string
		h.do(func() {
			e := h.w.views[listHost]
			_, inComps := e.comps[p]
			var cleared bool
			if h.w.compTx != nil {
				_, cleared = h.w.compTx.cleared[componentUse{e, p}]
			}
			if inComps || !cleared || h.w.repaintBlocked {
				s2Err = fmt.Sprintf("post host-reset pre-panic state: inComps=%v cleared=%v blocked=%v", inComps, cleared, h.w.repaintBlocked)
			}
		})
		if s2Err != "" {
			t.Fatal(s2Err)
		}

		// 2. Legal repaint keeps presented "10" and cleared record before final convergence.
		failPreList.Store(false)
		h.do(func() { paintColor.Set(RGB(0x334455)) })
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected error on intermediate legal repaint: %v", h.Errors()[2:])
		}
		var repOk bool
		h.do(func() { repOk = h.w.presented.repainted && h.w.compTx != nil })
		if !repOk {
			t.Fatal("expected legal repaint keeping cleared compTx record")
		}
		if n := truthFindNode(h, "root/lh/ls/k/lbl"); n == nil || n.text != "10" {
			t.Fatalf("presented text after repaint = %+v, want 10", n)
		}

		// 3. Final convergence rebuilds List row p with "15" and prunes compTx.
		h.do(func() { h.w.invalidate(listHost) })
		h.Settle()
		if len(h.Errors()) != 2 {
			t.Fatalf("unexpected errors on final convergence: %v", h.Errors()[2:])
		}
		var convErr string
		h.do(func() {
			if h.w.compTx != nil || h.w.repaintBlocked {
				convErr = fmt.Sprintf("expected cleared compTx & unblocked after convergence: blocked=%v compTx=%+v", h.w.repaintBlocked, h.w.compTx)
			}
		})
		if convErr != "" {
			t.Fatal(convErr)
		}
		if n := truthFindNode(h, "root/lh/ls/k/lbl"); n == nil || n.text != "15" {
			t.Fatalf("converged list label = %+v, want 15", n)
		}
	})

	t.Run("ConsecutiveStaticDynamicFailuresZeroAccumulationAndAppShutdownCleanup", func(t *testing.T) {
		var dynMode atomic.Bool
		var failBuild atomic.Bool
		var roundKey Value[int]
		roundKey.Set(0)
		staticText := "st-1"
		staticComp := &localCallbackComp{buildFn: func(*Cx) Element { return Text(staticText).ID("st-lbl") }}
		dynComp := &localCallbackComp{buildFn: func(*Cx) Element { return Text("dyn").ID("dyn-lbl") }}
		feModel := NewModel(func(s string) string { return s }, "r0")
		var preOverwrittenSeen atomic.Bool
		var preOverwrittenOuterNonNil atomic.Bool
		var preOverwrittenOut atomic.Uint64

		var root View
		root = newView(func(cx *Cx) Element {
			return Memo(roundKey.Get(cx), func(*Cx) Element {
				col := Div().ID("root").Column().Child(
					staticComp,
					Observe(func(cx *Cx) Element {
						if failBuild.Load() && !cx.w.verifying() && !cx.w.rechecking && cx.w.compTx != nil {
							if re := cx.w.views[root]; re != nil {
								if ent, ok := cx.w.compTx.overwritten[componentUse{re, staticComp}]; ok {
									preOverwrittenSeen.Store(true)
									preOverwrittenOuterNonNil.Store(ent.outer != nil)
									preOverwrittenOut.Store(ent.output)
								}
							}
						}
						return Text("probe").ID("probe")
					}),
				)
				if dynMode.Load() {
					col.Child(ForEach(feModel, func(*Cx, string) Element { return dynComp }).ID("fe"))
				}
				if failBuild.Load() {
					col.Child(Div().ID("dup"), Div().ID("dup"))
				}
				return col
			})
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160})
		defer h.Close()
		noErrors(t, h)

		// Trigger two consecutive failures combining overwritten static + dynamic newComponents.
		staticText = "st-2"
		dynMode.Store(true)
		failBuild.Store(true)
		for round := 1; round <= 2; round++ {
			preOverwrittenSeen.Store(false)
			preOverwrittenOuterNonNil.Store(false)
			preOverwrittenOut.Store(0)
			staticText = fmt.Sprintf("st-fail-%d", round)
			h.do(func() {
				roundKey.Set(round)
			})
			h.Settle()
			if len(h.Errors()) != round {
				t.Fatalf("round %d expected %d errors, got %v", round, round, h.Errors())
			}
			if !preOverwrittenSeen.Load() || !preOverwrittenOuterNonNil.Load() || preOverwrittenOut.Load() == 0 {
				t.Fatalf("round %d failed to observe pre-rollback overwritten staticComp with non-nil outer: seen=%v outer=%v out=%d",
					round, preOverwrittenSeen.Load(), preOverwrittenOuterNonNil.Load(), preOverwrittenOut.Load())
			}
			wantOut := preOverwrittenOut.Load()
			var chkErr string
			h.do(func() {
				tx := h.w.compTx
				if tx == nil {
					chkErr = "expected active compTx after consecutive failures"
					return
				}
				if len(h.w.newComponents) > 1 {
					chkErr = fmt.Sprintf("newComponents accumulated duplicates across consecutive failures: len=%d %+v", len(h.w.newComponents), h.w.newComponents)
					return
				}
				seen := make(map[componentUse]bool, len(h.w.newComponents))
				for _, u := range h.w.newComponents {
					if seen[u] {
						chkErr = fmt.Sprintf("duplicate componentUse in newComponents: %+v", u)
						return
					}
					seen[u] = true
				}
				if tx.trackedOuter != nil {
					chkErr = fmt.Sprintf("expected trackedOuter cleared on rollback, got %+v", tx.trackedOuter)
					return
				}
				re := h.w.views[root]
				afterEnt, afterOk := tx.overwritten[componentUse{re, staticComp}]
				if !afterOk || afterEnt.output != wantOut || afterEnt.outer != nil {
					chkErr = fmt.Sprintf("expected preserved overwritten entry for staticComp with cleared outer and output=%d, got ok=%v ent=%+v", wantOut, afterOk, afterEnt)
					return
				}
				if sr := re.comps[staticComp]; !sr.overwritten || !sr.dirty || sr.output != wantOut {
					chkErr = fmt.Sprintf("expected dirty overwritten staticComp with output=%d, got %+v", wantOut, sr)
					return
				}
				for use, entry := range tx.pending {
					if entry.outer != nil {
						chkErr = fmt.Sprintf("pending entry %+v retained stale outer cache %p", use, entry.outer)
						return
					}
				}
				for use, entry := range tx.overwritten {
					if entry.outer != nil {
						chkErr = fmt.Sprintf("overwritten entry %+v retained stale outer cache %p", use, entry.outer)
						return
					}
				}
			})
			if chkErr != "" {
				t.Fatal(chkErr)
			}
		}

		// Verify App.shutdown() leftover window cleanup clears compTx & component tables via closeValues().
		a := &App{}
		dummyView := newView(func(*Cx) Element { return Text("s").ID("s") })
		dummyComp := &localCallbackComp{buildFn: func(*Cx) Element { return Text("dc").ID("dc") }}
		wLeft := &windowRuntime{
			app:   a,
			views: map[View]*viewEntry{dummyView: {view: dummyView}},
		}
		eLeft := wLeft.views[dummyView]
		wLeft.managedComponents = map[*viewEntry]map[Element]bool{eLeft: {dummyComp: true}}
		wLeft.newComponents = []componentUse{{eLeft, dummyComp}}
		wLeft.compTx = &compCommitState{
			pending: map[componentUse]compTxEntry{{eLeft, dummyComp}: {output: 3}},
		}
		a.windows = []*windowRuntime{wLeft}
		a.shutdown()
		if !wLeft.closed || wLeft.compTx != nil || len(wLeft.newComponents) != 0 || len(wLeft.managedComponents) != 0 {
			t.Fatalf("App.shutdown leftover window failed to clean component lifecycle state: closed=%v compTx=%+v new=%d managed=%d",
				wLeft.closed, wLeft.compTx, len(wLeft.newComponents), len(wLeft.managedComponents))
		}
		// Calling clearComponentLifecycleOnClose a second time must remain idempotent.
		wLeft.clearComponentLifecycleOnClose()
		if wLeft.compTx != nil {
			t.Fatalf("idempotent clearComponentLifecycleOnClose recreated compTx")
		}
	})
}

type truthValueNoopComp struct{}

func (truthValueNoopComp) isElement() {}
func (truthValueNoopComp) component() {}
func (truthValueNoopComp) Build(*Cx) Element {
	return Text("unsafe").ID("u")
}

type phaseGuardListModel struct {
	lenFn  func() int
	itemFn func(int) int
	count  int
}

func (m *phaseGuardListModel) Len() int {
	if m.lenFn != nil {
		return m.lenFn()
	}
	return m.count
}
func (m *phaseGuardListModel) Key(i int) string     { return fmt.Sprintf("pg-%d", i) }
func (m *phaseGuardListModel) Item(i int) int       { return m.itemFn(i) }
func (m *phaseGuardListModel) ModelVersion() uint64 { return 0 }

type errTrayPanelPlatform struct {
	fakeTrayPanelPlatform
	onNewPanel func(platform.Handler) error
	posts      []func()
}

func (p *errTrayPanelPlatform) Post(fn func()) { p.posts = append(p.posts, fn) }
func (p *errTrayPanelPlatform) Quit()          {}
func (p *errTrayPanelPlatform) NewTrayPanel(_ platform.Tray, _ platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if p.onNewPanel != nil {
		return nil, p.onNewPanel(h)
	}
	return nil, errors.New("mock NewTrayPanel failure")
}

type syncCfgFailPlat struct {
	fakeTrayPanelPlatform
	posts     []func()
	quitCount int
}

func (p *syncCfgFailPlat) Post(fn func()) { p.posts = append(p.posts, fn) }
func (p *syncCfgFailPlat) Quit()          { p.quitCount++ }
func (p *syncCfgFailPlat) drain() {
	for len(p.posts) > 0 {
		q := p.posts
		p.posts = nil
		for _, fn := range q {
			fn()
		}
	}
}

type syncCfgSurface struct {
	countingSurface
	configErr *error
	renders   *int
	closes    atomic.Int32
}

func (s *syncCfgSurface) Configure(int, int) error {
	if s.configErr != nil && *s.configErr != nil {
		return *s.configErr
	}
	return nil
}

func (s *syncCfgSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	if s.renders != nil {
		*s.renders++
	}
	return s.countingSurface.Render(sc, r)
}

func (s *syncCfgSurface) Close() {
	s.closes.Add(1)
}

type syncCfgFailGPU struct {
	configErr     *error
	failDevice    atomic.Bool
	abandonedOver atomic.Bool
	renders       *int
}

func (g *syncCfgFailGPU) newSurface(platform.SurfaceTarget) (gpuSurface, error) {
	return &syncCfgSurface{
		configErr: g.configErr,
		renders:   g.renders,
	}, nil
}
func (g *syncCfgFailGPU) failed() bool                  { return g.failDevice.Load() }
func (g *syncCfgFailGPU) reset()                        {}
func (g *syncCfgFailGPU) setOpenOptions(gpuOpenOptions) {}
func (g *syncCfgFailGPU) canFallbackSoftware() bool     { return false }
func (g *syncCfgFailGPU) usingSoftware() bool           { return false }
func (g *syncCfgFailGPU) abandonedOverflow() bool       { return g.abandonedOver.Load() }

type spyPhaseExecutor struct {
	renderExecutor
	revokes   atomic.Int32
	closes    atomic.Int32
	shutdowns atomic.Int32
}

func (s *spyPhaseExecutor) revokeWindow(w *windowRuntime) {
	s.revokes.Add(1)
	s.renderExecutor.revokeWindow(w)
}

func (s *spyPhaseExecutor) closeWindow(w *windowRuntime, releaseDestroy func()) {
	s.closes.Add(1)
	s.renderExecutor.closeWindow(w, releaseDestroy)
}

func (s *spyPhaseExecutor) shutdown(onDone func()) {
	s.shutdowns.Add(1)
	s.renderExecutor.shutdown(onDone)
}

func TestTruthIsolationTryPaintFrameDirectPanicCleanup(t *testing.T) {
	t.Run("ClassificationPanic", func(t *testing.T) {
		var armPanic atomic.Bool
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("pbox").Size(40).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
					if armPanic.Swap(false) {
						panic("classify phase boom")
					}
					s.Background(RGB(0x555555))
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var (
			retF       *frame
			retAcc     bool
			retErr     error
			genBefore  uint64
			genAfter   uint64
			closed     bool
			vfbNil     bool
			psNil      bool
			vfyRest    bool
			finalPhase valueAppPhase
		)
		h.do(func() {
			genBefore = h.w.gen
			prevVerify := &verifyPass{}
			h.w.verify = prevVerify
			h.w.state("root/pbox").setHovered(true)
			h.w.paintStyles = map[string]preparedPaintStyle{"pre": {}}
			h.w.verifyPaintFallback = map[string][]verifyCall{"pre": {{}}}
			armPanic.Store(true)
			var fb repaintFallback
			retF, retAcc, retErr = h.w.tryPaintFrame(map[string]bool{"root/pbox": true}, &fb)
			genAfter = h.w.gen
			closed = h.w.closed
			vfbNil = h.w.verifyPaintFallback == nil
			psNil = h.w.paintStyles == nil
			vfyRest = h.w.verify == prevVerify
			h.w.verify = nil
			finalPhase = h.w.app.values.phase
		})
		if closed || retF != nil || !retAcc || retErr == nil || !strings.Contains(retErr.Error(), "classify phase boom") {
			t.Fatalf("unexpected tryPaintFrame panic return: closed=%v f=%v accepted=%v err=%v", closed, retF, retAcc, retErr)
		}
		if !vfbNil || !psNil || !vfyRest || finalPhase != valueAppIdle || genAfter != genBefore+1 {
			t.Fatalf("merged defer failed cleanup: vfbNil=%v paintStylesNil=%v vfyRest=%v phase=%v gen %d->%d",
				vfbNil, psNil, vfyRest, finalPhase, genBefore, genAfter)
		}
	})

	t.Run("BeginVerifyRepaintInitPanic", func(t *testing.T) {
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("pbox").Size(40).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
					s.Background(RGB(0x555555))
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 160, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var (
			retF       *frame
			retAcc     bool
			retErr     error
			genBefore  uint64
			genAfter   uint64
			closed     bool
			vfbNil     bool
			psNil      bool
			vfyRest    bool
			finalPhase valueAppPhase
		)
		h.do(func() {
			genBefore = h.w.gen
			prevVerify := &verifyPass{}
			h.w.verify = prevVerify
			h.w.paintStyles = map[string]preparedPaintStyle{"pre": {}}
			h.w.verifyPaintFallback = map[string][]verifyCall{"pre": {{}}}
			nilView := newView(func(*Cx) Element { return nil })
			h.w.presented.verifyBuild.views[nilView] = nil
			defer delete(h.w.presented.verifyBuild.views, nilView)
			var fb repaintFallback
			retF, retAcc, retErr = h.w.tryPaintFrame(map[string]bool{"root/pbox": true}, &fb)
			genAfter = h.w.gen
			closed = h.w.closed
			vfbNil = h.w.verifyPaintFallback == nil
			psNil = h.w.paintStyles == nil
			vfyRest = h.w.verify == prevVerify
			h.w.verify = nil
			finalPhase = h.w.app.values.phase
		})
		if closed || retF != nil || !retAcc || retErr == nil {
			t.Fatalf("unexpected beginVerifyRepaint init panic return: closed=%v f=%v accepted=%v err=%v", closed, retF, retAcc, retErr)
		}
		if !vfbNil || !psNil || !vfyRest || finalPhase != valueAppIdle || genAfter != genBefore+1 {
			t.Fatalf("beginVerifyRepaint init panic failed cleanup: vfbNil=%v paintStylesNil=%v vfyRest=%v phase=%v gen %d->%d",
				vfbNil, psNil, vfyRest, finalPhase, genBefore, genAfter)
		}
	})
}

func TestTruthIsolationLifecyclePhaseGuardMatrix(t *testing.T) {
	t.Run("ActiveWindowFrameGuard", func(t *testing.T) {
		runTrigger := func(name string, verifyInc, manualClock bool, setupFn func(
			closeNow func(),
			tick *Value[int],
			sibCalls, row1Calls *atomic.Int32,
			h *Headless,
		) (buildRoot func() View, arm func(*Headless))) {
			t.Run(name, func(t *testing.T) {
				var tick Value[int]
				var sibCalls, row1Calls atomic.Int32
				var armed atomic.Bool
				var h *Headless
				closeNow := func() {
					if armed.Load() {
						h.Window().Close()
					}
				}
				var root View
				buildRoot, arm := setupFn(closeNow, &tick, &sibCalls, &row1Calls, nil)
				_ = arm
				baseView := buildRoot()
				root = newView(func(cx *Cx) Element {
					_ = cx.WindowActive()
					return Div().ID("root").Column().Child(Embed(baseView))
				})
				h = NewHeadless(root, HeadlessOptions{
					Width:             240,
					Height:            160,
					ManualClock:       manualClock,
					verifyIncremental: verifyInc,
				})
				defer h.Close()
				h.SetWindowActive(true)
				noErrors(t, h)

				var beforeFrame *frame
				var activeVal bool
				h.do(func() {
					beforeFrame = h.w.presented
					activeVal = h.w.winActive.value
				})
				if !activeVal {
					t.Fatal("expected winActive == true on active window")
				}

				sibCalls.Store(0)
				row1Calls.Store(0)
				_, armRun := setupFn(closeNow, &tick, &sibCalls, &row1Calls, h)
				armed.Store(true)
				errBefore := len(h.Errors())
				if armRun != nil {
					armRun(h)
				} else {
					h.do(func() { tick.Set(tick.value + 1) })
					h.Settle()
				}
				armed.Store(false)

				errs := h.Errors()[errBefore:]
				if len(errs) == 0 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "during build or paint") {
					t.Fatalf("%s: expected lifecycle phase error with Window.Close & during build or paint, got %v", name, errs)
				}
				var chkErr string
				h.do(func() {
					if h.w.closed || h.w.closing || !h.w.winActive.value {
						chkErr = fmt.Sprintf("window state damaged: closed=%v closing=%v winActive=%v", h.w.closed, h.w.closing, h.w.winActive.value)
						return
					}
					if h.w.presented != beforeFrame {
						chkErr = "failed guarded frame replaced presented frame"
						return
					}
					if h.w.verify != nil || h.app.values.phase != valueAppIdle {
						chkErr = fmt.Sprintf("uncleaned verifier or phase: verify=%p phase=%v", h.w.verify, h.app.values.phase)
					}
				})
				if chkErr != "" {
					t.Fatalf("%s: %s", name, chkErr)
				}
				if sibCalls.Load() != 0 || row1Calls.Load() != 0 {
					t.Fatalf("%s: subsequent callbacks ran after guard panic: sib=%d row1=%d", name, sibCalls.Load(), row1Calls.Load())
				}

				// Disarmed normal input commits cleanly onto a new presented frame.
				errRecBefore := len(h.Errors())
				h.do(func() {
					h.w.invalidate(root)
					tick.Set(tick.value + 10)
				})
				h.Settle()
				if recErrs := h.Errors()[errRecBefore:]; len(recErrs) != 0 {
					t.Fatalf("%s: unexpected errors recovering after phase guard: %v", name, recErrs)
				}
				var recovered bool
				h.do(func() { recovered = h.w.presented != beforeFrame && !h.w.closed })
				if !recovered {
					t.Fatalf("%s: failed to commit new frame after normal recovery", name)
				}
			})
		}

		runTrigger("ViewRender", false, false, func(closeNow func(), tick *Value[int], _, _ *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
			return func() View {
				return newView(func(cx *Cx) Element {
					if tick.Get(cx) > 0 {
						closeNow()
					}
					return Text(fmt.Sprintf("v:%d", tick.value)).ID("v")
				})
			}, nil
		})

		runTrigger("ComponentBuildAndZeroTrailingSibling", false, false, func(closeNow func(), tick *Value[int], sibCalls, _ *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
			c1 := &localCallbackComp{buildFn: func(cx *Cx) Element {
				if tick.Get(cx) > 0 {
					closeNow()
				}
				return Text("c1").ID("c1")
			}}
			c2 := &localCallbackComp{buildFn: func(cx *Cx) Element {
				if tick.value > 0 && !cx.w.rechecking {
					sibCalls.Add(1)
				}
				return Text("c2").ID("c2")
			}}
			return func() View {
				return newView(func(cx *Cx) Element {
					_ = tick.Get(cx)
					return Div().ID("cc").Column().Child(c1, c2)
				})
			}, nil
		})

		for _, mode := range []string{"Row", "Item", "Len"} {
			mode := mode
			runTrigger("List"+mode, false, false, func(closeNow func(), tick *Value[int], _, row1Calls *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
				m := &phaseGuardListModel{
					count: 2,
					lenFn: func() int {
						if mode == "Len" && tick.value > 0 {
							closeNow()
						}
						return 2
					},
					itemFn: func(i int) int {
						if mode == "Item" && tick.value > 0 && i == 0 {
							closeNow()
						}
						return i
					},
				}
				return func() View {
					return newView(func(cx *Cx) Element {
						v := tick.Get(cx)
						return List("ls", m, func(cx *Cx, _ int, i int) Element {
							if i == 0 && mode == "Row" && v > 0 {
								closeNow()
							} else if i > 0 && v > 0 {
								row1Calls.Add(1)
							}
							return Text(fmt.Sprintf("lr-%d-%d", v, i)).ID(fmt.Sprintf("lr-%d", i))
						}).RowHeight(24).Width(160).Height(80)
					})
				}, nil
			})
		}

		for _, mode := range []string{"Cell", "Item"} {
			mode := mode
			runTrigger("GridView"+mode, false, false, func(closeNow func(), tick *Value[int], _, row1Calls *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
				m := &phaseGuardListModel{
					count: 2,
					itemFn: func(i int) int {
						if mode == "Item" && tick.value > 0 && i == 0 {
							closeNow()
						}
						return i
					},
				}
				return func() View {
					return newView(func(cx *Cx) Element {
						v := tick.Get(cx)
						return Div().Width(160).Height(100).Child(
							GridView("gv", m, func(cx *Cx, _ int, i int) Element {
								if i == 0 && mode == "Cell" && v > 0 {
									closeNow()
								} else if i > 0 && v > 0 {
									row1Calls.Add(1)
								}
								return Text(fmt.Sprintf("gc-%d-%d", v, i)).ID(fmt.Sprintf("gc-%d", i))
							}).CellSize(60, 40),
						)
					})
				}, nil
			})
		}

		for _, mode := range []string{"Row", "Item", "Len"} {
			mode := mode
			runTrigger("ForEach"+mode, false, false, func(closeNow func(), tick *Value[int], _, row1Calls *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
				m := &phaseGuardListModel{
					count: 2,
					lenFn: func() int {
						if mode == "Len" && tick.value > 0 {
							closeNow()
						}
						return 2
					},
					itemFn: func(i int) int {
						if mode == "Item" && tick.value > 0 && i == 0 {
							closeNow()
						}
						return i
					},
				}
				return func() View {
					return newView(func(cx *Cx) Element {
						v := tick.Get(cx)
						return Div().ID("fe-box").Column().Child(
							ForEach[int](m, func(_ *Cx, idx int) Element {
								if idx == 0 && mode == "Row" && v > 0 {
									closeNow()
								} else if idx > 0 && v > 0 {
									row1Calls.Add(1)
								}
								return Text(fmt.Sprintf("fe-%d-%d", v, idx)).ID(fmt.Sprintf("fe-%d", idx))
							}).ID("fe"),
						)
					})
				}, nil
			})
		}

		runTrigger("CanvasDraw", false, false, func(closeNow func(), tick *Value[int], sibCalls, _ *atomic.Int32, _ *Headless) (func() View, func(*Headless)) {
			return func() View {
				return newView(func(cx *Cx) Element {
					v := tick.Get(cx)
					return Div().ID("cvs").Row().Child(
						Canvas(func(*Painter) {
							if v > 0 {
								closeNow()
							}
						}).ID("cv1").Size(24),
						Canvas(func(*Painter) {
							if v > 0 {
								sibCalls.Add(1)
							}
						}).ID("cv2").Size(24),
					)
				})
			}, nil
		})

		// ClassifyRestyle one-shot violation: must run exactly once and rethrow lifecyclePhaseError cleanly.
		t.Run("ClassifyRestyleOneShot", func(t *testing.T) {
			var armed atomic.Bool
			var clsCalls atomic.Int32
			var tick Value[int]
			var h *Headless
			root := newView(func(cx *Cx) Element {
				_ = cx.WindowActive()
				v := tick.Get(cx)
				return Div().ID("root").Column().Child(
					Div().ID("hcls").Width(60).Height(30).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
						clsCalls.Add(1)
						if armed.Swap(false) {
							h.Window().Close()
						}
						s.Background(RGB(0x555555))
					}),
					Text(fmt.Sprintf("k:%d", v)).ID("lbl"),
				)
			})
			h = NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
			defer h.Close()
			h.SetWindowActive(true)
			noErrors(t, h)
			var beforeFrame *frame
			h.do(func() { beforeFrame = h.w.presented })

			clsCalls.Store(0)
			armed.Store(true)
			h.do(func() {
				h.w.state("root/hcls").setHovered(true)
				h.w.markPaintState("root/hcls")
				h.w.invalidate(root)
			})
			h.Settle()
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "during build or paint") {
				t.Fatalf("expected 1 classifyRestyle phase error, got %v", errs)
			}
			if clsCalls.Load() != 1 {
				t.Fatalf("classifyRestyle callback ran %d times, want 1", clsCalls.Load())
			}
			var chkErr string
			h.do(func() {
				if h.w.closed || h.w.closing || !h.w.winActive.value || h.w.presented != beforeFrame {
					chkErr = fmt.Sprintf("window changed: closed=%v closing=%v active=%v sameFrame=%v", h.w.closed, h.w.closing, h.w.winActive.value, h.w.presented == beforeFrame)
					return
				}
				if h.w.verify != nil || h.app.values.phase != valueAppIdle {
					chkErr = fmt.Sprintf("verifier or phase leaked: verify=%p phase=%v", h.w.verify, h.app.values.phase)
				}
			})
			if chkErr != "" {
				t.Fatal(chkErr)
			}
		})

		// tryPaintFrame HoverStyle guard.
		t.Run("TryPaintFrameHoverStyle", func(t *testing.T) {
			var armed atomic.Bool
			var tick Value[int]
			var h *Headless
			root := newView(func(cx *Cx) Element {
				_ = cx.WindowActive()
				v := tick.Get(cx)
				return Div().ID("root").Column().Child(
					Div().ID("hpaint").Width(60).Height(30).Background(RGB(0x222222)).HoverStyle(func(s *Style) {
						if armed.Swap(false) {
							h.Window().Close()
						}
						s.Background(RGB(0x666666))
					}),
					Text(fmt.Sprintf("v:%d", v)).ID("lbl"),
				)
			})
			h = NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
			defer h.Close()
			h.SetWindowActive(true)
			noErrors(t, h)
			var beforeFrame *frame
			h.do(func() { beforeFrame = h.w.presented })
			armed.Store(true)
			h.do(func() {
				h.w.state("root/hpaint").setHovered(true)
				h.w.markPaintState("root/hpaint")
			})
			h.Settle()
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "during build or paint") {
				t.Fatalf("expected 1 tryPaintFrame phase error, got %v", errs)
			}
			var closed bool
			var sameFrame bool
			h.do(func() {
				closed = h.w.closed
				sameFrame = h.w.presented == beforeFrame
			})
			if closed || !sameFrame {
				t.Fatalf("tryPaintFrame failure mutated window/frame: closed=%v sameFrame=%v", closed, sameFrame)
			}
			h.do(func() { tick.Set(1) })
			h.Settle()
			if len(h.Errors()) != 1 {
				t.Fatalf("expected recovery frame with 0 new errors, got %v", h.Errors())
			}
		})

		// repaintFrame animation callback (PaintStyle) guard.
		t.Run("RepaintFrameAnimationCallback", func(t *testing.T) {
			var armed atomic.Bool
			var order Value[bool]
			var h *Headless
			root := newView(func(cx *Cx) Element {
				_ = cx.WindowActive()
				mover := Div().ID("mover").Width(40).Height(24).Background(RGB(0x225588)).
					AnimateLayout().AnimateLayoutAs("rg-card").Transition(200 * time.Millisecond)
				painter := Div().ID("anim-box").Width(40).Height(40).
					PaintStyle(func(_ FrameClock, s *Style) {
						if armed.Swap(false) {
							h.Window().Close()
						}
						s.Background(RGB(0x778899))
					})
				if order.Get(cx) {
					return Div().ID("root").Row().Gap(8).Child(
						painter,
						Div().ID("wrap").Row().Child(mover),
					)
				}
				return Div().ID("root").Row().Gap(8).Child(
					Div().ID("left").Row().Child(mover),
					painter,
				)
			})
			h = NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.SetWindowActive(true)
			noErrors(t, h)
			h.do(func() { order.Set(true) })
			h.Settle()
			if !h.Animating() {
				t.Fatal("expected active animation for repaintFrame")
			}
			var beforeFrame *frame
			h.do(func() { beforeFrame = h.w.presented })
			armed.Store(true)
			h.Advance(16 * time.Millisecond)
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "during build or paint") {
				t.Fatalf("expected repaintFrame phase error, got %v", errs)
			}
			var sameFrame, active, closed bool
			h.do(func() {
				sameFrame = h.w.presented == beforeFrame
				active = h.w.winActive.value
				closed = h.w.closed
			})
			if !sameFrame || !active || closed {
				t.Fatalf("repaintFrame guard failed: sameFrame=%v active=%v closed=%v", sameFrame, active, closed)
			}
		})

		// Same-App cross-window Close during Render of sibling window A targeting B.
		t.Run("SameAppCrossWindowClose", func(t *testing.T) {
			var triggerA Value[bool]
			var winB *Window
			viewA := newView(func(cx *Cx) Element {
				if triggerA.Get(cx) && winB != nil {
					winB.Close()
				}
				return Text("A").ID("a")
			})
			h := NewHeadless(viewA, HeadlessOptions{Width: 200, Height: 120})
			defer h.Close()
			noErrors(t, h)
			h.Run(func(a *App) {
				winB = a.OpenWindow(WindowOptions{Title: "B", Width: 160, Height: 100}, emptyView())
			})
			h.do(func() { triggerA.Set(true) })
			h.Settle()
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "during build or paint") {
				t.Fatalf("expected cross-window phase guard error, got %v", errs)
			}
			var bClosed bool
			h.do(func() { bClosed = winB.rt.closed })
			if bClosed {
				t.Fatal("cross-window Close in Render should not close winB")
			}
		})
	})

	t.Run("RemainingEightEntriesAndPreShortCircuitOrder", func(t *testing.T) {
		p := &fakeTrayPanelPlatform{}
		app := newApp(p, nil)
		app.gpu = &fakeGPUBackend{}
		defer app.leaveUIThread(app.enterUIThread())
		app.SetQuitOnLastWindowClosed(false)
		var appErrs []error
		app.OnError(func(err error) { appErrs = append(appErrs, err) })
		quitReqCalls := 0
		app.OnQuitRequest(func() bool { quitReqCalls++; return false })

		tr, err := app.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Width: 220, Height: 140, Root: emptyView()},
		})
		if err != nil {
			t.Fatalf("NewTray failed: %v", err)
		}
		noPanelTray, err := app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatalf("noPanelTray failed: %v", err)
		}
		closedTray, err := app.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatalf("closedTray failed: %v", err)
		}
		closedTray.Close()

		closedWin := app.OpenWindow(WindowOptions{Title: "Closed"}, emptyView())
		closedWin.Close()

		var action func()
		utilView := newView(func(*Cx) Element {
			if action != nil {
				action()
			}
			return Text("util").ID("u")
		})
		utilWin := app.OpenWindow(WindowOptions{Title: "Util", Kind: WindowKindUtility}, utilView)
		mainView := newView(func(*Cx) Element {
			if action != nil {
				action()
			}
			return Text("main").ID("m")
		})
		mainWin := app.OpenWindow(WindowOptions{Title: "Main"}, mainView)

		triggerRender := func(w *windowRuntime, v View, expectSub string, fn func()) {
			t.Helper()
			appErrs = nil
			action = fn
			w.invalidate(v)
			w.produceFrame(true)
			action = nil
			if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), expectSub) || !strings.Contains(appErrs[0].Error(), "during build or paint") {
				t.Fatalf("expected phase error containing %q, got %v", expectSub, appErrs)
			}
		}

		// Utility-only App attempting to open regular window inside Render.
		mainWin.Close()
		triggerRender(utilWin.rt, utilView, "App.OpenWindow", func() {
			app.OpenWindow(WindowOptions{Title: "Regular"}, emptyView())
		})
		if len(app.windows) != 1 || utilWin.rt.closed {
			t.Fatalf("utility-only OpenWindow mutated windows: len=%d utilClosed=%v", len(app.windows), utilWin.rt.closed)
		}

		// Tray panel open -> try opening application-modal window inside Render.
		tr.OpenPanel()
		if !tr.PanelOpen() {
			t.Fatal("expected tray panel open")
		}
		triggerRender(utilWin.rt, utilView, "App.OpenWindow", func() {
			app.OpenWindow(WindowOptions{Title: "Modal", Modal: WindowModalityApplication}, emptyView())
		})
		if !tr.PanelOpen() {
			t.Fatal("failed modal OpenWindow closed open tray panel")
		}

		// App.Quit & App.RequestQuit (OnQuitRequest 0 calls).
		triggerRender(utilWin.rt, utilView, "App.Quit", func() { app.Quit() })
		triggerRender(utilWin.rt, utilView, "App.RequestQuit", func() { app.RequestQuit() })
		if app.quitting || quitReqCalls != 0 {
			t.Fatalf("Quit/RequestQuit leaked during Render: quitting=%v quitReqCalls=%d", app.quitting, quitReqCalls)
		}

		// Tray.Close, Tray.SetPanel (valid & invalid non-nil &TrayPanelOptions{} with 0 validation OnError).
		triggerRender(utilWin.rt, utilView, "Tray.Close", func() { tr.Close() })
		if tr.closed {
			t.Fatal("Tray.Close during Render closed tray")
		}
		triggerRender(utilWin.rt, utilView, "Tray.SetPanel", func() {
			_ = tr.SetPanel(&TrayPanelOptions{Width: 180, Height: 120, Root: emptyView()})
		})
		triggerRender(utilWin.rt, utilView, "Tray.SetPanel", func() {
			_ = tr.SetPanel(&TrayPanelOptions{})
		})
		for _, e := range appErrs {
			if strings.Contains(e.Error(), "panel has no Root") {
				t.Fatalf("Tray.SetPanel validated options before lifecycle phase guard: %v", e)
			}
		}

		// Tray.TogglePanel (open == true -> must panic and stay open; open == false -> must panic and stay closed).
		triggerRender(utilWin.rt, utilView, "Tray.TogglePanel", func() { tr.TogglePanel() })
		if !tr.PanelOpen() {
			t.Fatal("TogglePanel(open=true) closed panel during Render")
		}
		triggerRender(utilWin.rt, utilView, "Tray.ClosePanel", func() { tr.ClosePanel() })
		if !tr.PanelOpen() {
			t.Fatal("ClosePanel closed panel during Render")
		}
		tr.ClosePanel()
		if tr.PanelOpen() {
			t.Fatal("idle ClosePanel failed")
		}
		triggerRender(utilWin.rt, utilView, "Tray.TogglePanel", func() { tr.TogglePanel() })
		if tr.PanelOpen() {
			t.Fatal("TogglePanel(open=false) opened panel during Render")
		}

		// Tray.OpenPanel with FitContent and with an open application-modal window.
		_ = tr.SetPanel(&TrayPanelOptions{Width: 200, FitContent: true, Root: emptyView()})
		triggerRender(utilWin.rt, utilView, "Tray.OpenPanel", func() { tr.OpenPanel() })
		modalWin := app.OpenWindow(WindowOptions{Title: "AppModal", Modal: WindowModalityApplication}, emptyView())
		triggerRender(utilWin.rt, utilView, "Tray.OpenPanel", func() { tr.OpenPanel() })
		modalWin.Close()

		// Invalid OpenWindow arguments reject via phase guard before parameter validation.
		triggerRender(utilWin.rt, utilView, "App.OpenWindow", func() {
			app.OpenWindow(WindowOptions{Title: "BadModal", Modal: WindowModalityWindow}, emptyView())
		})
		for _, e := range appErrs {
			if !strings.Contains(e.Error(), "during build or paint") {
				t.Fatalf("App.OpenWindow validated options before lifecycle phase guard: %v", e)
			}
		}

		// Pre-short-circuit priority negative tests during protected Render phase.
		triggerRender(utilWin.rt, utilView, "Window.Close", func() { closedWin.Close() })
		triggerRender(utilWin.rt, utilView, "Tray.Close", func() { closedTray.Close() })
		triggerRender(utilWin.rt, utilView, "Tray.SetPanel", func() { _ = closedTray.SetPanel(nil) })
		triggerRender(utilWin.rt, utilView, "Tray.OpenPanel", func() { closedTray.OpenPanel() })
		triggerRender(utilWin.rt, utilView, "Tray.ClosePanel", func() { closedTray.ClosePanel() })
		triggerRender(utilWin.rt, utilView, "Tray.TogglePanel", func() { closedTray.TogglePanel() })
		triggerRender(utilWin.rt, utilView, "Tray.OpenPanel", func() { noPanelTray.OpenPanel() })
		triggerRender(utilWin.rt, utilView, "Tray.ClosePanel", func() { noPanelTray.ClosePanel() })
		triggerRender(utilWin.rt, utilView, "Tray.TogglePanel", func() { noPanelTray.TogglePanel() })

		// App already quitting / fatalGPU still rejects phase violations before short-circuit.
		app.quitting = true
		triggerRender(utilWin.rt, utilView, "App.Quit", func() { app.Quit() })
		triggerRender(utilWin.rt, utilView, "App.RequestQuit", func() { app.RequestQuit() })
		triggerRender(utilWin.rt, utilView, "App.OpenWindow", func() { app.OpenWindow(WindowOptions{}, emptyView()) })
		triggerRender(utilWin.rt, utilView, "Tray.SetPanel", func() {
			_ = tr.SetPanel(&TrayPanelOptions{Width: 180, Height: 120, Root: emptyView()})
		})
		app.quitting = false

		app.gpuState = gpuStateFatal
		triggerRender(utilWin.rt, utilView, "App.Quit", func() { app.Quit() })
		triggerRender(utilWin.rt, utilView, "App.RequestQuit", func() { app.RequestQuit() })
		triggerRender(utilWin.rt, utilView, "App.OpenWindow", func() { app.OpenWindow(WindowOptions{}, emptyView()) })
		triggerRender(utilWin.rt, utilView, "Tray.SetPanel", func() {
			_ = tr.SetPanel(&TrayPanelOptions{Width: 180, Height: 120, Root: emptyView()})
		})
		app.gpuState = gpuStateReady
	})

	t.Run("SyncConfigureSurfacePostAndTeardownDecoupling", func(t *testing.T) {
		newFixture := func(t *testing.T) (plat *syncCfgFailPlat, app *App, spyExec *spyPhaseExecutor, gpu *syncCfgFailGPU, cfgErr *error, renders *int, appErrs *[]error) {
			t.Helper()
			plat = &syncCfgFailPlat{}
			app = newApp(plat, nil)
			spyExec = &spyPhaseExecutor{renderExecutor: inlineRenderExecutor{}}
			app.executor = spyExec
			cfgErr = new(error)
			renders = new(int)
			gpu = &syncCfgFailGPU{configErr: cfgErr, renders: renders}
			app.gpu = gpu
			app.SetGPUErrorDialog(false)
			errs := make([]error, 0, 4)
			appErrs = &errs
			app.OnError(func(err error) { errs = append(errs, err) })
			return
		}

		// 1a. valueAppFrame configureSurface failure revokes window, closes surface immediately, blocks inline renders, and recovers on drain.
		t.Run("ValueAppFrameConfigureFailBlocksRenderUntilDrain", func(t *testing.T) {
			plat, app, spyExec, gpu, cfgErr, renders, appErrs := newFixture(t)
			defer app.leaveUIThread(app.enterUIThread())
			defer app.shutdown()

			var win *Window
			var triggerInRender atomic.Bool
			var observedFramePhase bool
			winView := newView(func(*Cx) Element {
				if triggerInRender.Swap(false) && win != nil {
					observedFramePhase = app.values.phase == valueAppFrame && !computingDerived(app.values)
					win.rt.configureSurface()
				}
				return Div().ID("gpu").Size(80)
			})
			win = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, winView)
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 200, Height: 120, Root: emptyView()},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr.OpenPanel()
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if win.rt.surface == nil || !tr.PanelOpen() || *renders == 0 {
				t.Fatalf("expected active surface and open panel: surf=%v open=%v renders=%d", win.rt.surface, tr.PanelOpen(), *renders)
			}
			panelRT := tr.panel.rt

			brokenSurf, ok := win.rt.surface.(*syncCfgSurface)
			if !ok || brokenSurf == nil {
				t.Fatalf("expected *syncCfgSurface, got %T", win.rt.surface)
			}
			origState, origGen := win.rt.surfaceState, win.rt.surfaceGen

			*cfgErr = errors.New("sync frame configure boom")
			gpu.failDevice.Store(true)
			epoch0 := app.deviceEpoch
			posts0 := len(plat.posts)
			errs0 := len(*appErrs)
			triggerInRender.Store(true)
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)

			if !observedFramePhase || len(plat.posts) != posts0+1 || win.rt.surface != nil || brokenSurf.closes.Load() != 1 || win.rt.surfaceState != origState || win.rt.surfaceGen != origGen || win.rt.hasRenderSurface() || win.rt.canSubmitFrame(win.rt.presented, false) {
				t.Fatalf("valueAppFrame configureSurface post/disable mismatch: framePhase=%v posts=%d->%d surf=%v closes=%d state=%v/%v gen=%d/%d has=%v",
					observedFramePhase, posts0, len(plat.posts), win.rt.surface, brokenSurf.closes.Load(), win.rt.surfaceState, origState, win.rt.surfaceGen, origGen, win.rt.hasRenderSurface())
			}
			if len(*appErrs) != errs0 || app.deviceEpoch != epoch0 || win.rt.closed || tr.closed || panelRT.closed || spyExec.revokes.Load() < 1 {
				t.Fatalf("pre-drain unexpected side effects: errs=%v epoch=%d->%d closed=%v/%v/%v revokes=%d",
					*appErrs, epoch0, app.deviceEpoch, win.rt.closed, tr.closed, panelRT.closed, spyExec.revokes.Load())
			}

			// Logical frame build while broken surface awaits drain must not invoke inline surface.Render.
			rendersBefore := *renders
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders != rendersBefore {
				t.Fatalf("broken surface invoked Render before drain: %d -> %d", rendersBefore, *renders)
			}

			*cfgErr = nil
			gpu.failDevice.Store(false)
			plat.drain()
			if len(*appErrs) == errs0 || app.deviceEpoch != epoch0+1 || win.rt.surface == nil || win.rt.surfaceState != surfaceReady || win.rt.closed || tr.closed || panelRT.closed || panelRT.surface == nil {
				t.Fatalf("post-drain frame recovery mismatch: errs=%v epoch=%d->%d surf=%v state=%v closed=%v/%v panelSurf=%v",
					*appErrs, epoch0, app.deviceEpoch, win.rt.surface, win.rt.surfaceState, win.rt.closed, tr.closed, panelRT.surface)
			}
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders <= rendersBefore {
				t.Fatalf("expected resumed inline Render after device recovery: %d -> %d", rendersBefore, *renders)
			}
		})

		// 1b. valueAppIdle + stabilizeDerived() configureSurface failure blocks broken surface and posts applyRenderReceipt.
		t.Run("ValueAppIdleStabilizeDerivedConfigureFail", func(t *testing.T) {
			plat, app, spyExec, _, cfgErr, renders, appErrs := newFixture(t)
			now := time.Unix(6000, 0)
			app.clock = &now
			defer app.leaveUIThread(app.enterUIThread())
			defer app.shutdown()

			var win *Window
			var src Value[int]
			var observedIdleDerived bool
			dSync := Derive(func(at ReadContext) int {
				v := src.Get(at)
				if v > 0 && win != nil {
					observedIdleDerived = app.values.phase == valueAppIdle && computingDerived(app.values)
					(*platformHandler)(win.rt).Resized(420, 260, 1)
				}
				return v
			})
			winView := newView(func(cx *Cx) Element {
				_ = dSync.Get(cx)
				return Div().ID("gpu").Size(80)
			})
			win = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, winView)
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 200, Height: 120, Root: emptyView()},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr.OpenPanel()
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			panelRT := tr.panel.rt

			brokenSurf, ok := win.rt.surface.(*syncCfgSurface)
			if !ok || brokenSurf == nil {
				t.Fatalf("expected *syncCfgSurface, got %T", win.rt.surface)
			}
			origState, origGen := win.rt.surfaceState, win.rt.surfaceGen

			*cfgErr = errors.New("sync derived stabilize configure boom")
			epoch0 := app.deviceEpoch
			posts0 := len(plat.posts)
			errs0 := len(*appErrs)
			src.Set(1)
			win.rt.stabilizeDerived()

			if !observedIdleDerived || len(plat.posts) != posts0+1 || win.rt.surface != nil || brokenSurf.closes.Load() != 1 || win.rt.surfaceState != origState || win.rt.surfaceGen != origGen {
				t.Fatalf("stabilizeDerived configureSurface mismatch: observed=%v posts=%d->%d surf=%v closes=%d state=%v/%v gen=%d/%d",
					observedIdleDerived, posts0, len(plat.posts), win.rt.surface, brokenSurf.closes.Load(), win.rt.surfaceState, origState, win.rt.surfaceGen, origGen)
			}
			if len(*appErrs) != errs0 || app.deviceEpoch != epoch0 || win.rt.closed || tr.closed || panelRT.closed || spyExec.revokes.Load() < 1 {
				t.Fatalf("stabilizeDerived pre-drain side effect: errs=%v epoch=%d->%d closed=%v/%v/%v revokes=%d",
					*appErrs, epoch0, app.deviceEpoch, win.rt.closed, tr.closed, panelRT.closed, spyExec.revokes.Load())
			}
			rendersBefore := *renders
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders != rendersBefore {
				t.Fatalf("broken surface rendered before drain: %d -> %d", rendersBefore, *renders)
			}

			*cfgErr = nil
			plat.drain()
			if len(*appErrs) == errs0 || app.deviceEpoch != epoch0 || win.rt.surfaceState != surfaceRecovering || len(app.timers) == 0 {
				t.Fatalf("post-drain stabilizeDerived recreate schedule mismatch: errs=%v epoch=%d->%d state=%v timers=%d",
					*appErrs, epoch0, app.deviceEpoch, win.rt.surfaceState, len(app.timers))
			}
			now = now.Add(surfaceRetryDelays[0])
			app.runTimers()
			if win.rt.surface == nil || win.rt.surfaceState != surfaceReady || win.rt.closed || panelRT.closed {
				t.Fatalf("post-timer stabilizeDerived recovery mismatch: surf=%v state=%v closed=%v panelClosed=%v",
					win.rt.surface, win.rt.surfaceState, win.rt.closed, panelRT.closed)
			}
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders <= rendersBefore {
				t.Fatalf("expected resumed inline Render after surface recreate: %d -> %d", rendersBefore, *renders)
			}
		})

		// 1c. valueAppCheck (rerun) configureSurface failure closes surface, posts receipt, and blocks renders until drain.
		t.Run("ValueAppCheckConfigureFail", func(t *testing.T) {
			plat, app, spyExec, _, cfgErr, renders, appErrs := newFixture(t)
			now := time.Unix(7000, 0)
			app.clock = &now
			defer app.leaveUIThread(app.enterUIThread())
			defer app.shutdown()

			var win *Window
			var triggerInCheck atomic.Bool
			var observedCheckPhase bool
			winView := newView(func(cx *Cx) Element {
				if cx.w.rechecking && triggerInCheck.Swap(false) && win != nil {
					observedCheckPhase = app.values.phase == valueAppCheck
					win.rt.configureSurface()
				}
				return Div().ID("gpu").Size(80)
			})
			win = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, winView)
			win.rt.verifyNotify = true
			win.rt.twins = true
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)

			brokenSurf, ok := win.rt.surface.(*syncCfgSurface)
			if !ok || brokenSurf == nil {
				t.Fatalf("expected *syncCfgSurface, got %T", win.rt.surface)
			}
			origState, origGen := win.rt.surfaceState, win.rt.surfaceGen

			*cfgErr = errors.New("sync check configure boom")
			epoch0 := app.deviceEpoch
			posts0 := len(plat.posts)
			errs0 := len(*appErrs)
			triggerInCheck.Store(true)
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)

			if !observedCheckPhase || len(plat.posts) != posts0+1 || win.rt.surface != nil || brokenSurf.closes.Load() != 1 || win.rt.surfaceState != origState || win.rt.surfaceGen != origGen {
				t.Fatalf("valueAppCheck configureSurface mismatch: observed=%v posts=%d->%d surf=%v closes=%d state=%v/%v gen=%d/%d",
					observedCheckPhase, posts0, len(plat.posts), win.rt.surface, brokenSurf.closes.Load(), win.rt.surfaceState, origState, win.rt.surfaceGen, origGen)
			}
			if len(*appErrs) != errs0 || app.deviceEpoch != epoch0 || win.rt.closed || spyExec.revokes.Load() < 1 {
				t.Fatalf("valueAppCheck pre-drain side effect: errs=%v epoch=%d->%d closed=%v revokes=%d",
					*appErrs, epoch0, app.deviceEpoch, win.rt.closed, spyExec.revokes.Load())
			}
			rendersBefore := *renders
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders != rendersBefore {
				t.Fatalf("broken surface rendered during valueAppCheck test before drain: %d -> %d", rendersBefore, *renders)
			}

			*cfgErr = nil
			plat.drain()
			if len(*appErrs) == errs0 || win.rt.surfaceState != surfaceRecovering || len(app.timers) == 0 {
				t.Fatalf("post-drain check recreate schedule mismatch: errs=%v state=%v timers=%d",
					*appErrs, win.rt.surfaceState, len(app.timers))
			}
			now = now.Add(surfaceRetryDelays[0])
			app.runTimers()
			if win.rt.surface == nil || win.rt.surfaceState != surfaceReady || win.rt.closed {
				t.Fatalf("post-timer check recovery mismatch: surf=%v state=%v closed=%v", win.rt.surface, win.rt.surfaceState, win.rt.closed)
			}
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			if *renders <= rendersBefore {
				t.Fatalf("expected resumed inline Render after valueAppCheck recovery: %d -> %d", rendersBefore, *renders)
			}
		})

		// 2. Dual-window late configure receipts after source window closes or deviceEpoch advances.
		t.Run("DualWindowLateConfigureReceipts", func(t *testing.T) {
			// Scenario 1: Shared device failure when source window A closes before drain -> still recovers shared device for surviving B.
			t.Run("SharedDeviceFailWhenSourceClosesBeforeDrain", func(t *testing.T) {
				plat, app, _, gpu, cfgErr, _, appErrs := newFixture(t)
				defer app.leaveUIThread(app.enterUIThread())
				defer app.shutdown()
				app.SetQuitOnLastWindowClosed(false)

				var winA *Window
				var arm atomic.Bool
				viewA := newView(func(*Cx) Element {
					if arm.Swap(false) && winA != nil {
						winA.rt.configureSurface()
					}
					return Div().ID("a").Size(60)
				})
				winA = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, viewA)
				winB := app.OpenWindow(WindowOptions{Width: 200, Height: 140}, emptyView())
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)
				app.gpuState = gpuStateReady

				*cfgErr = errors.New("shared device lost configure")
				gpu.failDevice.Store(true)
				epoch0 := app.deviceEpoch
				arm.Store(true)
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				if len(plat.posts) != 1 || winA.rt.surface != nil || app.deviceEpoch != epoch0 || len(*appErrs) != 0 {
					t.Fatalf("pre-close mismatch: posts=%d surfA=%v epoch=%d/%d errs=%v",
						len(plat.posts), winA.rt.surface, app.deviceEpoch, epoch0, *appErrs)
				}
				winA.Close()
				if !winA.rt.closed || winB.rt.closed || app.deviceEpoch != epoch0 {
					t.Fatalf("closing A pre-drain affected B or epoch: aClosed=%v bClosed=%v epoch=%d/%d",
						winA.rt.closed, winB.rt.closed, app.deviceEpoch, epoch0)
				}

				*cfgErr = nil
				gpu.failDevice.Store(false)
				plat.drain()
				if app.deviceEpoch <= epoch0 || len(*appErrs) == 0 || winB.rt.closed || winB.rt.surface == nil {
					t.Fatalf("late shared device receipt did not recover B: epoch=%d->%d errs=%v bClosed=%v bSurf=%v",
						epoch0, app.deviceEpoch, *appErrs, winB.rt.closed, winB.rt.surface)
				}
			})

			// Scenario 2: Stale deviceEpoch receipt ignored cleanly on drain.
			t.Run("StaleDeviceEpochIgnoredOnDrain", func(t *testing.T) {
				plat, app, _, _, cfgErr, _, appErrs := newFixture(t)
				defer app.leaveUIThread(app.enterUIThread())
				defer app.shutdown()

				var winA *Window
				var arm atomic.Bool
				viewA := newView(func(*Cx) Element {
					if arm.Swap(false) && winA != nil {
						winA.rt.configureSurface()
					}
					return Div().ID("a").Size(60)
				})
				winA = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, viewA)
				winB := app.OpenWindow(WindowOptions{Width: 200, Height: 140}, emptyView())
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				*cfgErr = errors.New("stale epoch configure")
				arm.Store(true)
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				app.deviceEpoch++
				epochBefore := app.deviceEpoch
				errsBefore := len(*appErrs)
				plat.drain()
				if len(*appErrs) != errsBefore || app.deviceEpoch != epochBefore || winB.rt.closed {
					t.Fatalf("stale deviceEpoch receipt was not ignored: errs=%v epoch=%d->%d bClosed=%v",
						*appErrs, epochBefore, app.deviceEpoch, winB.rt.closed)
				}
			})

			// Scenario 3: Window-only surface error after source window A closes -> safely ignored, no device recovery or harm to B.
			t.Run("WindowOnlyErrorIgnoredWhenSourceClosed", func(t *testing.T) {
				plat, app, _, gpu, cfgErr, _, appErrs := newFixture(t)
				defer app.leaveUIThread(app.enterUIThread())
				defer app.shutdown()
				app.SetQuitOnLastWindowClosed(false)

				var winA *Window
				var arm atomic.Bool
				viewA := newView(func(*Cx) Element {
					if arm.Swap(false) && winA != nil {
						winA.rt.configureSurface()
					}
					return Div().ID("a").Size(60)
				})
				winA = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, viewA)
				winB := app.OpenWindow(WindowOptions{Width: 200, Height: 140}, emptyView())
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				*cfgErr = errors.New("window-only configure fail")
				gpu.failDevice.Store(false)
				arm.Store(true)
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				winA.Close()
				epochBefore := app.deviceEpoch
				errsBefore := len(*appErrs)
				bSurfBefore := winB.rt.surface
				plat.drain()
				if len(*appErrs) != errsBefore || app.deviceEpoch != epochBefore || winB.rt.closed || winB.rt.surface != bSurfBefore {
					t.Fatalf("closed window-only configure error leaked to device/B: errs=%v epoch=%d->%d bClosed=%v bSurfChanged=%v",
						*appErrs, epochBefore, app.deviceEpoch, winB.rt.closed, winB.rt.surface != bSurfBefore)
				}
			})

			// Scenario 4: Independent abandonedOverflow captured before source window A closes and backend flag resets.
			t.Run("SharedAbandonedOverflowWhenSourceClosesBeforeDrain", func(t *testing.T) {
				plat, app, _, gpu, cfgErr, _, appErrs := newFixture(t)
				defer app.leaveUIThread(app.enterUIThread())
				defer app.shutdown()
				app.SetQuitOnLastWindowClosed(false)

				var winA *Window
				var arm atomic.Bool
				viewA := newView(func(*Cx) Element {
					if arm.Swap(false) && winA != nil {
						winA.rt.configureSurface()
					}
					return Div().ID("a").Size(60)
				})
				winA = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, viewA)
				winB := app.OpenWindow(WindowOptions{Width: 200, Height: 140}, emptyView())
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)
				app.gpuState = gpuStateReady

				*cfgErr = errors.New("shared abandoned overflow configure")
				gpu.failDevice.Store(false)
				gpu.abandonedOver.Store(true)
				epoch0 := app.deviceEpoch
				arm.Store(true)
				winA.rt.invalidate(viewA)
				winA.rt.produceFrame(true)

				if len(plat.posts) != 1 || winA.rt.surface != nil || app.deviceEpoch != epoch0 || len(*appErrs) != 0 {
					t.Fatalf("abandonedOverflow pre-close mismatch: posts=%d surfA=%v epoch=%d/%d errs=%v",
						len(plat.posts), winA.rt.surface, app.deviceEpoch, epoch0, *appErrs)
				}

				// Reset backend flag and close source window A before drain so only captured receipt.abandonedOverflow remains.
				gpu.abandonedOver.Store(false)
				*cfgErr = nil
				winA.Close()
				if !winA.rt.closed || winB.rt.closed || app.deviceEpoch != epoch0 {
					t.Fatalf("closing A pre-drain affected B or epoch: aClosed=%v bClosed=%v epoch=%d/%d",
						winA.rt.closed, winB.rt.closed, app.deviceEpoch, epoch0)
				}

				plat.drain()
				if app.deviceEpoch <= epoch0 || len(*appErrs) == 0 || winB.rt.closed || winB.rt.surface == nil {
					t.Fatalf("late captured abandonedOverflow receipt did not recover B: epoch=%d->%d errs=%v bClosed=%v bSurf=%v",
						epoch0, app.deviceEpoch, *appErrs, winB.rt.closed, winB.rt.surface)
				}
			})
		})

		// 3. Internal teardown paths bypass public lifecycle phase guard cleanly even under valueAppFrame, plus fatal GPU teardown.
		t.Run("InternalTeardownBypassAndFatalGPUCleanup", func(t *testing.T) {
			plat1 := &syncCfgFailPlat{}
			app1 := newApp(plat1, nil)
			app1.gpu = &fakeGPUBackend{}
			defer app1.leaveUIThread(app1.enterUIThread())
			defer app1.shutdown()

			w1 := app1.OpenWindow(WindowOptions{Width: 160, Height: 120}, emptyView())
			tr1, err := app1.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 180, Height: 120, Root: emptyView()},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr1.OpenPanel()
			prevPhase := app1.valueDomain().enter(valueAppFrame)
			var guardedErr any
			func() {
				defer func() { guardedErr = recover() }()
				w1.Close()
			}()
			if guardedErr == nil {
				app1.valueDomain().restore(prevPhase)
				t.Fatal("expected public Window.Close to panic during valueAppFrame")
			}
			app1.syncModalState()
			tr1.closeInternal()
			w1.rt.closeTree()
			app1.valueDomain().restore(prevPhase)
			if !tr1.closed || !w1.rt.closed {
				t.Fatalf("internal teardown failed during protected phase: trayClosed=%v winClosed=%v", tr1.closed, w1.rt.closed)
			}

			// Complete fatal GPU teardown when failure persists across posted recoveries.
			plat, app, spyExec, gpu, cfgErr, _, appErrs := newFixture(t)
			defer app.leaveUIThread(app.enterUIThread())
			var win *Window
			var arm atomic.Bool
			winView := newView(func(*Cx) Element {
				if arm.Swap(false) && win != nil {
					(*platformHandler)(win.rt).Resized(380, 240, 1)
				}
				return Div().ID("gpu").Size(80)
			})
			win = app.OpenWindow(WindowOptions{Width: 200, Height: 140}, winView)
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 200, Height: 120, Root: emptyView()},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr.OpenPanel()
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			panelRT := tr.panel.rt
			panel := tr.panel

			*cfgErr = errors.New("fatal sync configure boom")
			gpu.failDevice.Store(true)
			arm.Store(true)
			win.rt.invalidate(winView)
			win.rt.produceFrame(true)
			plat.drain()
			if app.gpuState != gpuStateFatal || !win.rt.closed || !panelRT.closed || plat.quitCount < 1 || len(*appErrs) == 0 {
				t.Fatalf("fatal teardown incomplete: gpuState=%v winClosed=%v panelClosed=%v quitCount=%d errs=%v",
					app.gpuState, win.rt.closed, panelRT.closed, plat.quitCount, *appErrs)
			}
			app.shutdown()
			if !tr.closed || !panel.destroyed || tr.panel != nil || spyExec.shutdowns.Load() < 1 {
				t.Fatalf("App.shutdown after fatal GPU failed cleanup: trayClosed=%v destroyed=%v panelNil=%v shutdowns=%d",
					tr.closed, panel.destroyed, tr.panel == nil, spyExec.shutdowns.Load())
			}
		})
	})

	t.Run("DerivedSevenTriggerBreakdown", func(t *testing.T) {
		// 1. First Render d.Get() triggers Derived panic -> build fails cleanly.
		t.Run("1_InitialRenderDerivedGet", func(t *testing.T) {
			var src Value[int]
			src.Set(1)
			var useD Value[bool]
			var h *Headless
			d := Derive(func(at ReadContext) int {
				v := src.Get(at)
				h.Window().Close()
				return v
			})
			root := newView(func(cx *Cx) Element {
				if useD.Get(cx) {
					return Text(fmt.Sprintf("d:%d", d.Get(cx))).ID("d")
				}
				return Text("init").ID("d")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
			defer h.Close()
			noErrors(t, h)
			h.do(func() { useD.Set(true) })
			h.Settle()
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "Derived") {
				t.Fatalf("expected Derived panic on first Render Get, got %v", errs)
			}
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed {
				t.Fatal("window must remain open on Derived panic")
			}
		})

		// 2. verifyNotify second pure-value check inside recompute triggers Derived panic.
		t.Run("2_VerifyNotifyRecomputeSecondCheck", func(t *testing.T) {
			var src Value[int]
			src.Set(1)
			var armSecond atomic.Bool
			var calls atomic.Int32
			var h *Headless
			d := Derive(func(at ReadContext) int {
				v := src.Get(at)
				c := calls.Add(1)
				if armSecond.Load() && c%2 == 0 {
					h.Window().Close()
				}
				return v
			})
			root := newView(func(cx *Cx) Element {
				return Text(fmt.Sprintf("d:%d", d.Get(cx))).ID("d")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100, verifyNotify: true})
			defer h.Close()
			noErrors(t, h)
			calls.Store(0)
			armSecond.Store(true)
			h.do(func() { src.Set(2) })
			h.Settle()
			armSecond.Store(false)
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "Derived") {
				t.Fatalf("expected Derived panic on verifyNotify second check, got %v", errs)
			}
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed {
				t.Fatal("window must remain open")
			}
		})

		// 3. Derived compute inside w.rechecking rerun caught and reported unstable without closing window.
		t.Run("3_RecheckingDerivedComputeRerun", func(t *testing.T) {
			var src Value[int]
			src.Set(1)
			var tick Value[int]
			var armRecheck atomic.Bool
			var h *Headless
			d := Derive(func(at ReadContext) int {
				v := src.Get(at)
				if armRecheck.Load() && h != nil && h.w != nil && h.w.rechecking {
					h.Window().Close()
				}
				return v
			})
			root := newView(func(cx *Cx) Element {
				_ = tick.Get(cx)
				if armRecheck.Load() && cx.w.rechecking {
					return Text(fmt.Sprintf("re:%d", d.Get(cx))).ID("re")
				}
				return Text("ok").ID("ok")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100, verifyNotify: true})
			defer h.Close()
			noErrors(t, h)
			armRecheck.Store(true)
			h.do(func() { tick.Set(1) })
			h.Settle()
			armRecheck.Store(false)
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "AMBI_VERIFY_NOTIFY") || !strings.Contains(errs[0].Error(), "Window.Close") {
				t.Fatalf("expected rerun to catch Derived panic inside rechecking, got %v", errs)
			}
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed {
				t.Fatal("window must remain open on rerun Derived panic")
			}
		})

		// 4. valueAppCheck silent ignore in ordinary Render/Build (including nil values App).
		t.Run("4_VerifyNotifyValueAppCheckSilentIgnoreAndNilValues", func(t *testing.T) {
			var h *Headless
			nilValApp := &App{plat: &fakeTrayOnlyPlatform{}}
			root := newView(func(cx *Cx) Element {
				if cx.w.rechecking {
					cx.Window().Close()
					nilValApp.Quit()
					nilValApp.RequestQuit()
				}
				return Text("stay-open").ID("stay")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100, verifyNotify: true})
			defer h.Close()
			noErrors(t, h)
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed || nilValApp.quitting {
				t.Fatalf("valueAppCheck silent ignore mutated live targets: winClosed=%v nilValQuitting=%v", closed, nilValApp.quitting)
			}
		})

		// 5. stabilizeDerived persistent violation -> captured by stabilize, reader retry reports error, 0 side effects.
		t.Run("5_StabilizeDerivedPersistentViolation", func(t *testing.T) {
			var src Value[int]
			src.Set(1)
			var armStab atomic.Bool
			var stabCalls atomic.Int32
			var h *Headless
			d := Derive(func(at ReadContext) int {
				v := src.Get(at)
				stabCalls.Add(1)
				if armStab.Load() {
					h.Window().Close()
				}
				return v
			})
			root := newView(func(cx *Cx) Element {
				return Text(fmt.Sprintf("v:%d", d.Get(cx))).ID("lbl")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
			defer h.Close()
			noErrors(t, h)
			stabCalls.Store(0)
			armStab.Store(true)
			h.do(func() { src.Set(2) })
			h.Settle()
			armStab.Store(false)
			errs := h.Errors()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Window.Close") || !strings.Contains(errs[0].Error(), "Derived") {
				t.Fatalf("expected reader retry phase error after persistent stabilize violation, got %v", errs)
			}
			if stabCalls.Load() < 2 {
				t.Fatalf("expected both stabilize attempt and reader retry compute, got %d calls", stabCalls.Load())
			}
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed {
				t.Fatal("window must remain open on persistent stabilize failure")
			}
			if n := truthFindNode(h, "lbl"); n == nil || n.text != "v:1" {
				t.Fatalf("expected preserved presented v:1, got %+v", n)
			}
		})

		// 6. stabilizeDerived one-shot violation -> reader retry succeeds with 0 errors and 0 side effects.
		t.Run("6_StabilizeDerivedOneShotViolationRecovers", func(t *testing.T) {
			var src Value[int]
			src.Set(1)
			var armOnce atomic.Bool
			var h *Headless
			d := Derive(func(at ReadContext) int {
				v := src.Get(at)
				if armOnce.Swap(false) {
					h.Window().Close()
				}
				return v
			})
			root := newView(func(cx *Cx) Element {
				return Text(fmt.Sprintf("v:%d", d.Get(cx))).ID("lbl")
			})
			h = NewHeadless(root, HeadlessOptions{Width: 160, Height: 100})
			defer h.Close()
			noErrors(t, h)
			armOnce.Store(true)
			h.do(func() { src.Set(3) })
			h.Settle()
			noErrors(t, h)
			var closed bool
			h.do(func() { closed = h.w.closed })
			if closed {
				t.Fatal("window must remain open after one-shot stabilize violation")
			}
			if n := truthFindNode(h, "lbl"); n == nil || n.text != "v:3" {
				t.Fatalf("expected recovered v:3, got %+v", n)
			}
		})

		// 7. Unbound FilterModel/SortModel contextless read closing/quitting another App triggers stack Derived panic.
		t.Run("7_UnboundDerivedModelContextlessStackGuard", func(t *testing.T) {
			h := NewHeadless(emptyView(), HeadlessOptions{Width: 140, Height: 100})
			defer h.Close()
			noErrors(t, h)
			src := Slice([]int{1, 2}, func(v int) string { return fmt.Sprintf("%d", v) })
			fm := FilterModel(src, func(_ ReadContext, v int) bool {
				h.Window().Close()
				return v > 0
			})
			sm := SortModel(src, func(_ ReadContext, a, b int) int {
				h.app.Quit()
				return a - b
			})
			var recFilter, recSort any
			h.do(func() {
				func() {
					defer func() { recFilter = recover() }()
					_ = fm.Len()
				}()
				func() {
					defer func() { recSort = recover() }()
					_ = sm.Len()
				}()
			})
			if recFilter == nil || !strings.Contains(fmt.Sprint(recFilter), "Window.Close") || !strings.Contains(fmt.Sprint(recFilter), "Derived") {
				t.Fatalf("expected FilterModel contextless Close panic, got %v", recFilter)
			}
			if recSort == nil || !strings.Contains(fmt.Sprint(recSort), "App.Quit") || !strings.Contains(fmt.Sprint(recSort), "Derived") {
				t.Fatalf("expected SortModel contextless Quit panic, got %v", recSort)
			}
			var closed, quitting bool
			h.do(func() { closed = h.w.closed; quitting = h.app.quitting })
			if closed || quitting {
				t.Fatalf("unbound derived model violation mutated target app/window: closed=%v quitting=%v", closed, quitting)
			}
		})
	})

	t.Run("MultiHeadlessConcurrentDerivedCloseIsolationRace", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var enteredOnce sync.Once
		var triggerDerived Value[bool]
		dA := Derive(func(at ReadContext) int {
			if triggerDerived.Get(at) {
				enteredOnce.Do(func() { close(entered) })
				<-release
				return 2
			}
			return 1
		})
		rootA := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("a:%d", dA.Get(cx))).ID("a")
		})
		hA := NewHeadless(rootA, HeadlessOptions{Width: 160, Height: 100})
		defer hA.Close()
		hB := NewHeadless(emptyView(), HeadlessOptions{Width: 160, Height: 100})
		defer hB.Close()
		noErrors(t, hA)
		noErrors(t, hB)

		var aErrs, bErrs []error
		var bClosed, aClosed bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			hA.do(func() { triggerDerived.Set(true) })
			hA.Settle()
		}()
		<-entered
		hB.do(func() {
			hB.Window().Close()
			bClosed = hB.w.closed
		})
		close(release)
		wg.Wait()

		aErrs = hA.Errors()
		bErrs = hB.Errors()
		hA.do(func() { aClosed = hA.w.closed })
		if !bClosed || aClosed || len(aErrs) != 0 || len(bErrs) != 0 {
			t.Fatalf("concurrent Derived/Idle close isolation mismatch: bClosed=%v aClosed=%v aErrs=%v bErrs=%v",
				bClosed, aClosed, aErrs, bErrs)
		}
	})

	t.Run("ValidIdleBetweenPassAndCommitCloseZeroResidual", func(t *testing.T) {
		assertSlotsClean := func(t *testing.T, w *windowRuntime) {
			t.Helper()
			if !w.closed || w.needsFrame || w.compTx != nil {
				t.Fatalf("invalid post-close runtime state: closed=%v needsFrame=%v compTx=%+v", w.closed, w.needsFrame, w.compTx)
			}
			if w.motionStageScratch != nil || w.interPassScratch != nil || w.compTxScratch != nil {
				t.Fatalf("runtime scratch pools retained after close: motion=%p interPass=%p compTx=%p",
					w.motionStageScratch, w.interPassScratch, w.compTxScratch)
			}
			if len(w.notifyTwins) != 0 || len(w.compTwins) != 0 || len(w.compOrders) != 0 {
				t.Fatalf("diagnostic twin tables retained after close: notify=%d comp=%d orders=%d",
					len(w.notifyTwins), len(w.compTwins), len(w.compOrders))
			}
			if w.notifyReported != nil || w.notifyUnstable != nil {
				t.Fatalf("diagnostic report/unstable maps retained after close: reported=%v unstable=%v",
					w.notifyReported, w.notifyUnstable)
			}
			if len(w.stagedForEaches) != 0 || len(w.stagedSkips) != 0 || len(w.forEaches) != 0 || len(w.skipSlots) != 0 {
				t.Fatalf("unclosed slot tables: stagedFE=%d stagedSkip=%d fe=%d skip=%d",
					len(w.stagedForEaches), len(w.stagedSkips), len(w.forEaches), len(w.skipSlots))
			}
			for _, ve := range w.views {
				if ve == nil {
					continue
				}
				for ck, cr := range ve.comps {
					switch s := ck.(type) {
					case *forEachSlot:
						if !s.committedValid || s.stagedFresh {
							t.Fatalf("uncommitted/fresh forEachSlot leaked in e.comps after close: %+v", s)
						}
						if cr.build != nil || s.committedBuilt.build != nil || s.savedBuilt.build != nil || (s.committedBuilt.output != 0 && cr.output != s.committedBuilt.output) {
							t.Fatalf("forEachSlot e.comps/slot build residue: cr=%+v committed=%+v saved=%+v", cr, s.committedBuilt, s.savedBuilt)
						}
						if s.staged || s.stagedFresh || s.stagedRebuilt || s.stagedSpliced || s.stagedHasRange ||
							s.stagedAdapter != nil || s.stagedNotifier != nil || s.stagedSeq != 0 || s.stagedLocalGen != 0 ||
							s.stagedRows != nil || s.stagedByKey != nil || len(s.stagedAdded) != 0 {
							t.Fatalf("forEachSlot retained staged candidate state after close: %+v", s)
						}
						for _, row := range s.committedRows {
							if row != nil && (row.stagedValid || row.stagedPos != 0 || row.stagedVer != 0 || row.stagedNode != nil || row.stagedCache != nil ||
								row.committedCache != nil || row.committedBuilt.build != nil || row.committedNode != nil) {
								t.Fatalf("committed forEachRowEntry retained staged/build cache state after close: %+v", row)
							}
						}
					case *forEachRowComp:
						e := s.entry
						if e == nil || e.slot == nil || !e.slot.committedValid || e.slot.committedByKey[e.key] != e {
							t.Fatalf("uncommitted forEachRowComp leaked in e.comps after close: %+v", e)
						}
						if e.stagedValid || e.stagedPos != 0 || e.stagedVer != 0 || e.stagedNode != nil || e.stagedCache != nil {
							t.Fatalf("forEachRowComp entry retained staged state after close: %+v", e)
						}
						if cr.build != nil || cr.el != e.committedBuilt.el {
							t.Fatalf("forEachRowComp e.comps retained candidate build/el: cr=%+v committed=%+v", cr, e.committedBuilt)
						}
					case *skipSlot:
						if !s.committedValid || s.stagedFresh {
							t.Fatalf("uncommitted/fresh skipSlot leaked in e.comps after close: %+v", s)
						}
						if s.active != s.committedEl || cr.el != s.committedComp.el || cr.build != nil || s.committedComp.build != nil {
							t.Fatalf("skipSlot retained candidate active/comps/build state: active=%p committedEl=%p cr=%+v committedComp=%+v",
								s.active, s.committedEl, cr, s.committedComp)
						}
						if s.staged || s.stagedRebuilt || s.stagedFresh || s.stagedMutableKeyed || s.stagedPathMerge ||
							s.stagedPathMutableKeyed || s.stagedPathDeps != 0 || s.stagedInput != nil ||
							s.stagedEl != nil || s.stagedTwin != nil {
							t.Fatalf("skipSlot retained staged candidate state after close: %+v", s)
						}
					}
				}
			}
		}

		// 1a. OnSizeChange close with fresh uncommitted ForEach + Memo candidates & pre-pass needsFrame == true.
		t.Run("OnSizeChangeFreshSlotsZeroResidual", func(t *testing.T) {
			var boxW Value[float32]
			boxW.Set(60)
			var showFresh Value[bool]
			m := Slice([]string{"a", "b"}, func(s string) string { return s })
			var sawNeeds bool
			root := newView(func(cx *Cx) Element {
				sf := showFresh.Get(cx)
				if sf && !cx.w.verifying() && !cx.w.rechecking {
					cx.w.needsFrame = true
				}
				col := Div().ID("root").Column().Child(
					Div().ID("sizer").Width(boxW.Get(cx)).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 100 {
							sawNeeds = cx.w.needsFrame
							if !sawNeeds {
								return
							}
							cx.Window().Close()
						}
					}),
				)
				if sf {
					col.Child(
						ForEach(m, func(_ *Cx, s string) Element { return Text(s).ID(s) }).ID("fresh-fe"),
						Memo(1, func(*Cx) Element { return Text("fresh-m").ID("fm") }),
					)
				}
				return col
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140})
			defer h.Close()
			noErrors(t, h)
			rt := h.w
			h.do(func() {
				boxW.Set(110)
				showFresh.Set(true)
			})
			h.Settle()
			if errs := h.Errors(); len(errs) != 0 || !sawNeeds {
				t.Fatalf("OnSizeChange fresh close: errs=%v sawNeeds=%v", errs, sawNeeds)
			}
			assertSlotsClean(t, rt)
			for ck := range rt.views[root].comps {
				switch ck.(type) {
				case *forEachSlot, *skipSlot, *forEachRowComp:
					t.Fatalf("unexpected fresh slot %T remained in views[root].comps after close", ck)
				}
			}
		})

		// 1b. OnSizeChange close with committed ForEach row update/append + Memo key update -> clears candidate els & staged* before h.Close().
		t.Run("OnSizeChangeCommittedSlotsClearedZeroResidual", func(t *testing.T) {
			var boxW Value[float32]
			boxW.Set(60)
			var memoKey Value[int]
			memoKey.Set(1)
			var row0Ver Value[int]
			row0Ver.Set(1)
			m := NewModel(func(s string) string { return s }, "r0")
			elemA := Text("memo-A").ID("m-lbl")
			elemB := Text("memo-B").ID("m-lbl")
			row0A := Text("r0-A").ID("r0-lbl")
			row0B := Text("r0-B").ID("r0-lbl")
			var sawNeeds bool
			root := newView(func(cx *Cx) Element {
				mk := memoKey.Get(cx)
				if mk > 1 && !cx.w.verifying() && !cx.w.rechecking {
					cx.w.needsFrame = true
				}
				col := Div().ID("root").Column().Child(
					Div().ID("sizer").Width(boxW.Get(cx)).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 100 {
							sawNeeds = cx.w.needsFrame
							if !sawNeeds {
								return
							}
							cx.Window().Close()
						}
					}),
					ForEach(m, func(cx *Cx, s string) Element {
						if s == "r0" {
							if row0Ver.Get(cx) == 1 {
								return row0A
							}
							return row0B
						}
						return Text(s).ID(s)
					}).ID("comm-fe"),
					Memo(mk, func(*Cx) Element {
						if mk == 1 {
							return elemA
						}
						return elemB
					}),
				)
				if mk > 1 {
					col.Child(Memo("extra", func(*Cx) Element { return Text("extra").ID("ex") }))
				}
				return col
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 160})
			defer h.Close()
			noErrors(t, h)
			rt := h.w
			var committedFE *forEachSlot
			var committedSkip *skipSlot
			var committedRow0 *forEachRowEntry
			h.do(func() {
				for ck := range rt.views[root].comps {
					switch s := ck.(type) {
					case *forEachSlot:
						committedFE = s
					case *skipSlot:
						committedSkip = s
					}
				}
				if committedFE != nil && len(committedFE.committedRows) == 1 {
					committedRow0 = committedFE.committedRows[0]
				}
			})
			if committedFE == nil || committedSkip == nil || committedRow0 == nil {
				t.Fatalf("missing initial committed slots/row0: fe=%v skip=%v row0=%v", committedFE, committedSkip, committedRow0)
			}
			if crSkip := rt.views[root].comps[committedSkip]; crSkip.el != elemA {
				t.Fatalf("unexpected initial memo el: %p != %p", crSkip.el, elemA)
			}
			if crRow0 := rt.views[root].comps[committedRow0.comp]; crRow0.el != row0A {
				t.Fatalf("unexpected initial row0 el: %p != %p", crRow0.el, row0A)
			}

			h.do(func() {
				m.Append("r1")
				row0Ver.Set(2)
				memoKey.Set(2)
				boxW.Set(110)
			})
			h.Settle()
			if errs := h.Errors(); len(errs) != 0 || !sawNeeds {
				t.Fatalf("OnSizeChange committed close: errs=%v sawNeeds=%v", errs, sawNeeds)
			}
			assertSlotsClean(t, rt)
			if crSkip, ok := rt.views[root].comps[committedSkip]; !ok || crSkip.el != elemA || crSkip.el == elemB || crSkip.build != nil {
				t.Fatalf("committedSkip e.comps not restored to elemA before h.Close(): ok=%v cr=%+v", ok, crSkip)
			}
			if crRow0, ok := rt.views[root].comps[committedRow0.comp]; !ok || crRow0.el != row0A || crRow0.el == row0B || crRow0.build != nil {
				t.Fatalf("committedRow0 e.comps not restored to row0A before h.Close(): ok=%v cr=%+v", ok, crRow0)
			}
			feCnt, skipCnt, rowCnt := 0, 0, 0
			for ck := range rt.views[root].comps {
				switch ck.(type) {
				case *forEachSlot:
					feCnt++
				case *skipSlot:
					skipCnt++
				case *forEachRowComp:
					rowCnt++
				}
			}
			if feCnt != 1 || skipCnt != 1 || rowCnt != 1 {
				t.Fatalf("extra fresh slot or row leaked into e.comps: fe=%d skip=%d row=%d", feCnt, skipCnt, rowCnt)
			}
		})

		// 1b2. Incremental splice append of a new row that closes via OnSizeChange without re-rendering root.
		t.Run("ForEachSpliceAppendOnSizeChangeCloseZeroResidual", func(t *testing.T) {
			m := NewModel(func(s string) string { return s }, "r0")
			var rootRenders, r0Builds, r1Builds int
			var sawClose, sawSpliced atomic.Bool
			var committedFE *forEachSlot
			root := newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					rootRenders++
				}
				return Div().ID("root").Column().Child(
					ForEach(m, func(cx *Cx, s string) Element {
						if s == "r0" {
							if !cx.w.verifying() && !cx.w.rechecking {
								r0Builds++
							}
							return Div().ID("row0").Width(80).Height(20)
						}
						if !cx.w.verifying() && !cx.w.rechecking {
							r1Builds++
						}
						return Div().ID("row1").Width(100).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width >= 100 {
								if committedFE != nil && committedFE.stagedSpliced {
									sawSpliced.Store(true)
								}
								sawClose.Store(true)
								cx.Window().Close()
							}
						})
					}).ID("fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 160})
			defer h.Close()
			noErrors(t, h)
			rt := h.w
			var committedRow0 *forEachRowEntry
			h.do(func() {
				for ck := range rt.views[root].comps {
					if fe, ok := ck.(*forEachSlot); ok {
						committedFE = fe
					}
				}
				if committedFE != nil && len(committedFE.committedRows) == 1 {
					committedRow0 = committedFE.committedRows[0]
				}
			})
			if committedFE == nil || committedRow0 == nil {
				t.Fatalf("missing initial committed slot/row0: fe=%v row0=%v", committedFE, committedRow0)
			}
			rootBefore, r0Before, r1Before := rootRenders, r0Builds, r1Builds

			h.do(func() { m.Append("r1") })
			h.Settle()
			if errs := h.Errors(); len(errs) != 0 || !sawClose.Load() || !sawSpliced.Load() {
				t.Fatalf("splice append OnSizeChange close failed: errs=%v sawClose=%v sawSpliced=%v",
					errs, sawClose.Load(), sawSpliced.Load())
			}
			if rootRenders != rootBefore || r0Builds != r0Before || r1Builds != r1Before+1 {
				t.Fatalf("expected pure incremental splice append without root/r0 rebuild: root=%d->%d r0=%d->%d r1=%d->%d",
					rootBefore, rootRenders, r0Before, r0Builds, r1Before, r1Builds)
			}
			assertSlotsClean(t, rt)
			if committedFE.committedBuilt.build != nil || committedFE.savedBuilt.build != nil {
				t.Fatalf("committed ForEach slot retained build tree after splice close: committed=%p saved=%p",
					committedFE.committedBuilt.build, committedFE.savedBuilt.build)
			}
			if len(committedFE.committedRows) != 1 || committedFE.committedRows[0] != committedRow0 {
				t.Fatalf("committedRows mutated across failed splice close: %+v", committedFE.committedRows)
			}
			if committedRow0.committedCache != nil || committedRow0.committedBuilt.build != nil || committedRow0.committedNode != nil {
				t.Fatalf("committedRow0 retained regenerable cache/node after close: cache=%p build=%p node=%p",
					committedRow0.committedCache, committedRow0.committedBuilt.build, committedRow0.committedNode)
			}
			feCnt, rowCnt := 0, 0
			for ck, cr := range rt.views[root].comps {
				switch s := ck.(type) {
				case *forEachSlot:
					feCnt++
					if s != committedFE || cr.build != nil {
						t.Fatalf("unexpected/dirty forEachSlot in e.comps: s=%p cr=%+v", s, cr)
					}
				case *forEachRowComp:
					rowCnt++
					if s != committedRow0.comp || cr.build != nil {
						t.Fatalf("appended row or dirty build leaked into e.comps: key=%q comp=%p cr=%+v",
							s.entry.key, s, cr)
					}
				}
			}
			if feCnt != 1 || rowCnt != 1 {
				t.Fatalf("unexpected slot counts in e.comps after splice close: fe=%d row=%d", feCnt, rowCnt)
			}
		})

		// 1b3. verifyNotify enabled: Memo candidate switch closed synchronously via OnSizeChange leaves zero notifyTwins/compTwins.
		t.Run("VerifyNotifyCandidateSwitchOnSizeChangeCloseZeroTwinsResidual", func(t *testing.T) {
			var boxW Value[float32]
			boxW.Set(60)
			var memoKey Value[int]
			memoKey.Set(1)
			elemA := Text("memo-A").ID("m-lbl")
			elemB := Text("memo-B").ID("m-lbl")
			var sawClose atomic.Bool
			root := newView(func(cx *Cx) Element {
				mk := memoKey.Get(cx)
				return Div().ID("root").Column().Child(
					Div().ID("sizer").Width(boxW.Get(cx)).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width >= 100 {
							sawClose.Store(true)
							cx.Window().Close()
						}
					}),
					Memo(mk, func(*Cx) Element {
						if mk == 1 {
							return elemA
						}
						return elemB
					}),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyNotify: true})
			defer h.Close()
			noErrors(t, h)
			rt := h.w
			var committedSkip *skipSlot
			var initialTwins int
			var hadCommittedTwin bool
			h.do(func() {
				initialTwins = len(rt.notifyTwins)
				for ck := range rt.views[root].comps {
					if sk, ok := ck.(*skipSlot); ok {
						committedSkip = sk
					}
				}
				if committedSkip != nil {
					hadCommittedTwin = committedSkip.committedTwin != nil
				}
				rt.compTwins = map[compSlot]Element{{owner: rt.views[root], scope: "s", n: 0}: elemB}
				rt.compOrders = map[compOrder]int{{owner: rt.views[root], output: rt.views[root].output, scope: "s"}: 1}
			})
			if initialTwins == 0 || committedSkip == nil || !hadCommittedTwin {
				t.Fatalf("expected non-empty initial notifyTwins and committedTwin: twins=%d skip=%v hadCommittedTwin=%v",
					initialTwins, committedSkip, hadCommittedTwin)
			}

			h.do(func() {
				memoKey.Set(2)
				boxW.Set(110)
			})
			h.Settle()
			if errs := h.Errors(); len(errs) != 0 || !sawClose.Load() {
				t.Fatalf("verifyNotify OnSizeChange close failed: errs=%v sawClose=%v", errs, sawClose.Load())
			}
			assertSlotsClean(t, rt)
			if committedSkip.committedTwin != nil || rt.skipSlots != nil {
				t.Fatalf("committedTwin or skipSlots retained after close: twin=%v skipSlots=%v",
					committedSkip.committedTwin, rt.skipSlots)
			}
			if len(rt.notifyTwins) != 0 || len(rt.compTwins) != 0 || len(rt.compOrders) != 0 {
				t.Fatalf("diagnostic twins remained after verifyNotify close: notify=%d comp=%d orders=%d",
					len(rt.notifyTwins), len(rt.compTwins), len(rt.compOrders))
			}
			if cr, ok := rt.views[root].comps[committedSkip]; !ok || cr.el != elemA || cr.el == elemB || cr.build != nil {
				t.Fatalf("committedSkip not restored cleanly after verifyNotify close: ok=%v cr=%+v", ok, cr)
			}
		})

		// 1b4. verifyNotifyReuse stops checking subsequent views/components if OnError synchronously closes the window,
		// and releases populated notifyReported/notifyUnstable diagnostic maps cleanly on close.
		t.Run("VerifyNotifyReuseOnErrorSyncCloseStopsSubsequentChecks", func(t *testing.T) {
			for _, closeAt := range []string{"component", "view"} {
				t.Run(closeAt, func(t *testing.T) {
					extHost := "v0"
					extExtra := "e0"
					var sibTick Value[int]
					var c2Builds, extraViewRenders atomic.Int32

					c1 := &localCallbackComp{buildFn: func(*Cx) Element {
						return Text(extHost).ID("c1-lbl")
					}}
					c2 := &localCallbackComp{buildFn: func(*Cx) Element {
						c2Builds.Add(1)
						return Text(extHost).ID("c2-lbl")
					}}
					sibView := newView(func(cx *Cx) Element {
						return Text(fmt.Sprint(sibTick.Get(cx))).ID("sib")
					})
					var hostView View
					if closeAt == "component" {
						hostView = newView(func(*Cx) Element {
							return Div().ID("host-box").Column().Child(
								Div().ID("a").Child(c1),
								Div().ID("b").Child(c2),
							)
						})
					} else {
						hostView = newView(func(*Cx) Element {
							return Text(extHost).ID("host-lbl")
						})
					}
					extraView := newView(func(*Cx) Element {
						extraViewRenders.Add(1)
						return Text(extExtra).ID("extra-lbl")
					})
					root := newView(func(*Cx) Element {
						return Div().ID("root").Column().Child(
							Div().ID("aa-sib").Child(Embed(sibView)),
							Div().ID("bb-host").Child(Embed(hostView)),
							Div().ID("zz-extra").Child(Embed(extraView)),
						)
					})
					h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyNotify: true})
					defer h.Close()
					noErrors(t, h)
					rt := h.w

					var armClose atomic.Bool
					h.do(func() {
						prevOnErr := rt.app.onError
						rt.app.onError = func(err error) {
							if prevOnErr != nil {
								prevOnErr(err)
							}
							if armClose.Swap(false) {
								h.Window().Close()
							}
						}
					})

					// Frame 1: trigger an independent extraView mismatch first (without closing)
					// so notifyReported is populated while hostView/c1 remain unreported and clean of dedup.
					h.do(func() {
						extExtra = "e1"
						sibTick.Set(1)
					})
					h.Settle()

					var preReported, preUnstable int
					h.do(func() {
						preReported = len(rt.notifyReported)
						if rt.notifyUnstable == nil {
							rt.notifyUnstable = map[string]bool{}
						}
						rt.notifyUnstable["preexisting-unstable"] = true
						preUnstable = len(rt.notifyUnstable)
					})
					if rt.closed || preReported == 0 || preUnstable == 0 {
						t.Fatalf("frame 1 warmup failed: closed=%v preReported=%d preUnstable=%d errs=%v",
							rt.closed, preReported, preUnstable, h.Errors())
					}

					// Frame 2: trigger target component/view first mismatch -> OnError synchronously closes window.
					errBefore := len(h.Errors())
					c2Before := c2Builds.Load()
					extraBefore := extraViewRenders.Load()
					h.do(func() {
						extHost = "v1"
						armClose.Store(true)
						sibTick.Set(2)
					})
					h.Settle()

					newErrs := h.Errors()[errBefore:]
					if !rt.closed || len(newErrs) != 1 || !strings.Contains(newErrs[0].Error(), "AMBI_VERIFY_NOTIFY:") {
						t.Fatalf("expected sync close on first target AMBI_VERIFY_NOTIFY error with exactly 1 new error, got closed=%v newErrs=%v",
							rt.closed, newErrs)
					}
					msg := newErrs[0].Error()
					if closeAt == "component" {
						if !strings.Contains(msg, "built different") || !strings.Contains(msg, `under "root/bb-host/host-box/a"`) {
							t.Fatalf("component mismatch error missing built different or target scope: %q", msg)
						}
					} else {
						if !strings.Contains(msg, "rendered different") || !strings.Contains(msg, `under "root/bb-host"`) {
							t.Fatalf("view mismatch error missing rendered different or target scope: %q", msg)
						}
					}
					if c2Builds.Load() != c2Before || extraViewRenders.Load() != extraBefore {
						t.Fatalf("verifyNotifyReuse continued checking after window close: c2 %d->%d extraView %d->%d",
							c2Before, c2Builds.Load(), extraBefore, extraViewRenders.Load())
					}
					if rt.notifyReported != nil || rt.notifyUnstable != nil {
						t.Fatalf("diagnostic maps not cleared to nil on close: reported=%v unstable=%v",
							rt.notifyReported, rt.notifyUnstable)
					}
					assertSlotsClean(t, rt)
				})
			}
		})

		// 1c. FitContent TrayPanel handleFitResize synchronous close -> clears needsFrame & staged* candidates.
		t.Run("FitContentHandleFitResizeZeroResidual", func(t *testing.T) {
			plat := &syncCfgFailPlat{}
			app := newApp(plat, nil)
			app.gpu = &fakeGPUBackend{}
			defer app.leaveUIThread(app.enterUIThread())
			defer app.shutdown()
			var appErrs []error
			app.OnError(func(err error) { appErrs = append(appErrs, err) })

			m := NewModel(func(s string) string { return s }, "r0")
			var memoKey Value[int]
			memoKey.Set(1)
			var boxH Value[float32]
			boxH.Set(60)
			panelView := newView(func(cx *Cx) Element {
				bh := boxH.Get(cx)
				if bh >= 180 && !cx.w.verifying() && !cx.w.rechecking {
					cx.w.needsFrame = true
				}
				return Div().ID("p-root").Column().Child(
					Div().ID("fill").Width(160).Height(bh),
					ForEach(m, func(_ *Cx, s string) Element { return Div().ID(s).Width(80).Height(20) }).ID("pfe"),
					Memo(memoKey.Get(cx), func(*Cx) Element { return Div().ID("pm").Width(80).Height(20) }),
				)
			})
			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 200, FitContent: true, Root: panelView},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr.OpenPanel()
			if len(plat.panels) != 1 || !tr.PanelOpen() {
				t.Fatal("expected tray panel open")
			}
			pp := plat.panels[0]
			pRT := tr.panel.rt
			pRT.produceFrame(true)
			var committedFE *forEachSlot
			var committedSkip *skipSlot
			for ck := range pRT.views[panelView].comps {
				switch s := ck.(type) {
				case *forEachSlot:
					committedFE = s
				case *skipSlot:
					committedSkip = s
				}
			}
			if committedFE == nil || committedSkip == nil || len(appErrs) != 0 {
				t.Fatalf("expected initial committed slots on fit panel: fe=%v skip=%v errs=%v", committedFE, committedSkip, appErrs)
			}

			var sawNeeds bool
			pp.onResize = func(float32, float32) {
				sawNeeds = pRT.needsFrame
				if !sawNeeds {
					return
				}
				tr.Close()
			}
			m.Append("r1")
			memoKey.Set(2)
			boxH.Set(180)
			pRT.produceFrame(true)
			if len(appErrs) != 0 || !sawNeeds {
				t.Fatalf("FitContent resize close: errs=%v sawNeeds=%v", appErrs, sawNeeds)
			}
			assertSlotsClean(t, pRT)
		})

		// 1d. Direct handleFitResize call with pre-existing needsFrame == true closes synchronously and clears needsFrame.
		t.Run("FitContentDirectHandleFitResizeCloseZeroNeedsFrame", func(t *testing.T) {
			plat := &syncCfgFailPlat{}
			app := newApp(plat, nil)
			app.gpu = &fakeGPUBackend{}
			defer app.leaveUIThread(app.enterUIThread())
			defer app.shutdown()

			tr, err := app.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Width: 200, FitContent: true, Root: emptyView()},
			})
			if err != nil {
				t.Fatalf("NewTray failed: %v", err)
			}
			tr.OpenPanel()
			if len(plat.panels) != 1 || !tr.PanelOpen() {
				t.Fatal("expected tray panel open")
			}
			pp := plat.panels[0]
			pRT := tr.panel.rt
			panel := tr.panel
			pRT.needsFrame = true
			pp.onResize = func(float32, float32) {
				tr.Close()
			}
			ok := panel.handleFitResize(220)
			if ok || pRT.needsFrame || !pRT.closed || !panel.destroyed {
				t.Fatalf("direct handleFitResize synchronous close failed cleanup: ok=%v needsFrame=%v closed=%v destroyed=%v",
					ok, pRT.needsFrame, pRT.closed, panel.destroyed)
			}
		})

		// 2. verifyNotify + reused child view + commit-phase OnScroll close -> 0 extra child calls/errors.
		t.Run("VerifyNotifyReusedChildOnScrollCommitClose", func(t *testing.T) {
			var closedAt atomic.Bool
			var afterCloseCalls atomic.Int32
			childComp := &localCallbackComp{buildFn: func(*Cx) Element {
				if closedAt.Load() {
					afterCloseCalls.Add(1)
				}
				return Text("child-c").ID("cc")
			}}
			reusedChild := newView(func(*Cx) Element {
				if closedAt.Load() {
					afterCloseCalls.Add(1)
				}
				return Div().ID("rc").Child(childComp)
			})
			var scrollBoxH Value[float32]
			scrollBoxH.Set(200)
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Embed(reusedChild),
					Div().ID("log").Width(160).Height(80).OverflowYScroll().
						OnScroll(func(cx *Cx, _ ScrollInfo) {
							if cx.w.gen > 1 {
								closedAt.Store(true)
								cx.Window().Close()
							}
						}).
						Child(Div().ID("inner").Width(120).Height(scrollBoxH.Get(cx))),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 160, verifyNotify: true})
			noErrors(t, h)
			rt := h.w
			h.Scroll("root/log", 30)
			if !closedAt.Load() || !rt.closed || afterCloseCalls.Load() != 0 || len(h.Errors()) != 0 {
				t.Fatalf("OnScroll commit close leaked rerun or errors: closedAt=%v closed=%v afterCalls=%d errs=%v",
					closedAt.Load(), rt.closed, afterCloseCalls.Load(), h.Errors())
			}
			h.Close()
		})

		// 3. OnGeometryChange, OnActiveChange, App.Post clean idle closes -> 0 errors, 0 leaks (verified before defer h.Close()).
		t.Run("OnGeometryChangeActiveChangeAndAppPostClose", func(t *testing.T) {
			var armGeom atomic.Bool
			var geomCalls atomic.Int32
			hG := NewHeadless(emptyView(), HeadlessOptions{
				Width:  200,
				Height: 140,
				OnGeometryChange: func(cx *Cx) {
					if armGeom.Swap(false) {
						geomCalls.Add(1)
						cx.Window().Close()
					}
				},
			})
			defer hG.Close()
			armGeom.Store(true)
			hG.Resize(260, 180, 1)
			if geomCalls.Load() != 1 || len(hG.Errors()) != 0 || !hG.w.closed || hG.w.compTx != nil {
				t.Fatalf("OnGeometryChange close: calls=%d errs=%v closed=%v compTx=%+v",
					geomCalls.Load(), hG.Errors(), hG.w.closed, hG.w.compTx)
			}

			var armAct atomic.Bool
			var actCalls atomic.Int32
			hA := NewHeadless(emptyView(), HeadlessOptions{
				Width:  200,
				Height: 140,
				OnActiveChange: func(cx *Cx) {
					if armAct.Load() {
						actCalls.Add(1)
						cx.Window().Close()
					}
				},
			})
			defer hA.Close()
			hA.SetWindowActive(true)
			armAct.Store(true)
			hA.SetWindowActive(false)
			if actCalls.Load() != 1 || len(hA.Errors()) != 0 || !hA.w.closed || hA.w.compTx != nil {
				t.Fatalf("OnActiveChange close: calls=%d errs=%v closed=%v compTx=%+v",
					actCalls.Load(), hA.Errors(), hA.w.closed, hA.w.compTx)
			}

			var postCalls atomic.Int32
			hP := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 140})
			defer hP.Close()
			hP.Run(func(a *App) {
				win := hP.Window()
				a.Post(func() {
					postCalls.Add(1)
					win.Close()
				})
			})
			hP.Settle()
			if postCalls.Load() != 1 || len(hP.Errors()) != 0 || !hP.w.closed || hP.w.compTx != nil {
				t.Fatalf("App.Post close: calls=%d errs=%v closed=%v compTx=%+v",
					postCalls.Load(), hP.Errors(), hP.w.closed, hP.w.compTx)
			}
		})
	})
}

func TestTruthIsolationMotionStageCoW(t *testing.T) {
	t.Run("SlidingLayoutAndEnterSkipStageWriteOnClockOnlyFramesAndIsolateFailures", func(t *testing.T) {
		var xPos Value[float32]
		var showCard Value[bool]
		var hideCard Value[bool]
		var sibTick Value[int]
		var failBuild atomic.Bool

		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(sibTick.Get(cx))).ID("sib")
		})
		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Width(320).Height(200).Column().Child(
				Embed(sibView),
				Canvas(func(p *Painter) {
					if failBuild.Load() {
						panic("boom cow candidate")
					}
					p.FillRect(0, 0, 8, 8, blue)
				}).ID("fault").Size(8),
			)
			if showCard.Get(cx) {
				row := Div().ID("track").Row().Child(
					Div().ID("spacer").Width(xPos.Get(cx)).Height(10),
					Div().ID("card").Width(40).Height(40).Background(red).
						AnimateLayout().Transition(200*time.Millisecond).Ease(Linear).
						Enter(Fade).EnterTiming(Timing{Duration: 200 * time.Millisecond, Easing: Linear}).
						Hidden(hideCard.Get(cx)),
				)
				col.Child(row)
			}
			return col
		})

		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Frame 1 (t=0): show card -> enter starts, layout snaps at x=0.
		h.do(func() { showCard.Set(true) })
		h.Settle()
		noErrors(t, h)

		// Advance 20ms then change target X -> both Enter and AnimateLayout are now moving.
		h.Advance(20 * time.Millisecond)
		h.do(func() { xPos.Set(80) })
		h.Settle()
		noErrors(t, h)

		// Reset motionStageScratch capacity so we can verify zero writes happen during pure clock advance.
		var genBefore uint64
		h.do(func() {
			genBefore = h.w.gen
			h.w.motionStageScratch = nil
		})
		var chkErr string
		h.Advance(40 * time.Millisecond) // t=60ms -> layout elapsed=40ms/200ms => x=16
		noErrors(t, h)
		h.do(func() {
			ms := h.w.motionStageScratch
			if h.w.gen <= genBefore {
				chkErr = fmt.Sprintf("expected frame advance during sliding animation: gen %d->%d", genBefore, h.w.gen)
				return
			}
			if ms == nil || len(ms.anims) != 0 || cap(ms.anims) != 0 || ms.animIdx != nil {
				chkErr = fmt.Sprintf("clock-only repaintFrame wrote motionStage: ms=%+v cap=%d", ms, cap(ms.anims))
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.X, 16) {
			t.Fatalf("sliding card X at t=60ms = %v, want 16", q.Bounds.X)
		}

		// Also verify full buildPass via unrelated sibling invalidation + clock advance keeps zero stage writes.
		h.do(func() {
			genBefore = h.w.gen
			h.w.motionStageScratch = nil
			*h.app.clock = h.app.clock.Add(20 * time.Millisecond) // t=80ms -> x=24
			sibTick.Set(1)
		})
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			ms := h.w.motionStageScratch
			if h.w.gen <= genBefore {
				chkErr = fmt.Sprintf("expected build frame advance: gen %d->%d", genBefore, h.w.gen)
				return
			}
			if ms == nil || len(ms.anims) != 0 || cap(ms.anims) != 0 || ms.animIdx != nil {
				chkErr = fmt.Sprintf("clock-only buildPass wrote motionStage: ms=%+v cap=%d", ms, cap(ms.anims))
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.X, 24) {
			t.Fatalf("sliding card X at t=80ms = %v, want 24", q.Bounds.X)
		}

		// Target change writes to motionStage and commits new layout.to.
		h.do(func() {
			h.w.motionStageScratch = nil
			xPos.Set(120)
		})
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			ms := h.w.motionStageScratch
			st := h.w.states["root/track/card"]
			if ms == nil || cap(ms.anims) == 0 || ms.animIdx == nil || st == nil || st.anim == nil || st.anim.layout.to[0] != 120 {
				chkErr = fmt.Sprintf("target change did not stage/commit layout target=120: ms=%+v cap=%d anim=%+v", ms, cap(ms.anims), st)
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}

		// Resize (still=true) writes to motionStage and snaps layout.
		h.do(func() { h.w.motionStageScratch = nil })
		h.Resize(340, 220, 1)
		noErrors(t, h)
		h.do(func() {
			ms := h.w.motionStageScratch
			if ms == nil || cap(ms.anims) == 0 || ms.animIdx == nil {
				chkErr = fmt.Sprintf("resize still frame did not write motionStage: ms=%+v cap=%d", ms, cap(ms.anims))
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}

		// Hidden transition writes to motionStage and clears layout.init / enter.init.
		h.do(func() {
			h.w.motionStageScratch = nil
			hideCard.Set(true)
		})
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			ms := h.w.motionStageScratch
			st := h.w.states["root/track/card"]
			if ms == nil || cap(ms.anims) == 0 || ms.animIdx == nil || st == nil || st.anim == nil || st.anim.layout.init || st.anim.enter.init {
				chkErr = fmt.Sprintf("hidden transition did not reset inits via motionStage: ms=%+v cap=%d anim=%+v", ms, cap(ms.anims), st)
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}

		// Failed candidate frame must never pollute committed st.anim.
		h.do(func() { hideCard.Set(false) })
		h.Settle()
		noErrors(t, h)
		var committedCopy transitions
		h.do(func() {
			st := h.w.states["root/track/card"]
			if st == nil || st.anim == nil {
				chkErr = "expected committed st.anim after showing card"
				return
			}
			committedCopy = *st.anim
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
		errCursor := len(h.Errors())
		failBuild.Store(true)
		h.do(func() { xPos.Set(160) })
		h.Settle()
		failBuild.Store(false)
		if errs := h.Errors()[errCursor:]; len(errs) == 0 {
			t.Fatal("expected candidate build failure panic")
		}
		h.do(func() {
			st := h.w.states["root/track/card"]
			if st == nil || st.anim == nil || *st.anim != committedCopy {
				chkErr = fmt.Sprintf("failed candidate polluted committed st.anim: got=%+v want=%+v", st.anim, committedCopy)
				return
			}
			if ms := h.w.motionStageScratch; ms != nil && len(ms.anims) != 0 {
				chkErr = fmt.Sprintf("failed candidate left staged anims in scratch: %d", len(ms.anims))
			}
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
	})

	t.Run("HiddenOnFirstFrameThenShownPreservesScaleEffectTransitionMidpoint", func(t *testing.T) {
		var hide Value[bool]
		hide.Set(true)
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Width(200).Height(200).Child(
				Div().ID("fx-card").Width(100).Height(40).Background(red).
					EffectOrigin(0, 0).AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear).
					ScaleEffect(0.5).Hidden(hide.Get(cx)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Frame 0 was hidden: zero-value transitions must still exist so first show keeps fresh=false.
		var chkErr string
		h.do(func() {
			st := h.w.states["root/fx-card"]
			if st == nil || st.anim == nil {
				chkErr = fmt.Sprintf("expected non-nil st.anim after first hidden frame, got %+v", st)
				return
			}
			hide.Set(false)
		})
		if chkErr != "" {
			t.Fatal(chkErr)
		}
		h.Settle()
		noErrors(t, h)

		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 75) {
			t.Fatalf("scale midpoint width at +50ms = %v, want 75 (scale=0.75)", q.Bounds.W)
		}
	})
}
