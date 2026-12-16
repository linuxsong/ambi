package ui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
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
							Select("helper", []string{"x"}, 0).Width(120).ValueContent(func(cx *Cx, _ int, _ OptionState) Element {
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

	// Failure 1 + Failure 2: F1 drops e.build; F2 re-runs WithTheme closure and rolls back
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
			preErr = fmt.Sprintf("post-F2 r0 state = %+v, want out=%d parent=%d dirty=true",
				r0Dirty, r0CommittedOutput, r0CommittedParentOutput)
			return
		}
		if !h.w.repaintBlocked || h.w.needsFrame {
			preErr = fmt.Sprintf("expected repaintBlocked=true needsFrame=false after F2, got blocked=%v needs=%v",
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

type v07PlainValueComp struct {
	ComponentBase
	val  *Value[string]
	ext  *string
	hits *int
}

func (c *v07PlainValueComp) Build(cx *Cx) Element {
	*c.hits++
	return Text(c.val.Get(cx) + ":" + *c.ext).ID("plain-lbl")
}

type v11SwapKeyedModel struct {
	ModelNotifier
	items []string
	vers  []uint64
}

func (m *v11SwapKeyedModel) Len() int                  { return len(m.items) }
func (m *v11SwapKeyedModel) Key(i int) string          { return m.items[i] }
func (m *v11SwapKeyedModel) Item(i int) string         { return m.items[i] }
func (m *v11SwapKeyedModel) rowVersionAt(i int) uint64 { return m.vers[i] }
func (m *v11SwapKeyedModel) indexByRowKey(k string, hint int) int {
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

type v11NotifierProxyModel struct {
	target ListModel[string]
}

func (p *v11NotifierProxyModel) Len() int          { return p.target.Len() }
func (p *v11NotifierProxyModel) Key(i int) string  { return p.target.Key(i) }
func (p *v11NotifierProxyModel) Item(i int) string { return p.target.Item(i) }
func (p *v11NotifierProxyModel) modelNotifier() *ModelNotifier {
	if om, ok := p.target.(observableListModel); ok {
		return om.modelNotifier()
	}
	return nil
}

func TestTruthIsolationRepaintVerifyRetryIsolation(t *testing.T) {
	t.Run("V05_PlainForEachDoubleFailZeroUnchangedRowRebuildOnRecover", func(t *testing.T) {
		m := NewModel(func(it string) string { return it }, "r0")
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		var failCanvas atomic.Bool
		r0Builds := 0

		canvasView := newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				if failCanvas.Load() {
					panic("boom v05 canvas")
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
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom v05 canvas" {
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

	t.Run("V07_WithThemeForEachNestedPlainValueComponentDoesNotMisuseCandidate", func(t *testing.T) {
		setupV07DoubleFail := func(t *testing.T) (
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
			plainComp := &v07PlainValueComp{val: &pv, ext: &extText, hits: &compHits}
			var failCv atomic.Bool

			canvasView := newView(func(*Cx) Element {
				return Canvas(func(p *Painter) {
					if failCv.Load() {
						panic("boom v07 plain")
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
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom v07 plain" {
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
			if len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom v07 plain" {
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
			h, _, paintColor, failCanvas, _, errCursor := setupV07DoubleFail(t)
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
			h, root, paintColor, failCanvas, presented0, errCursor := setupV07DoubleFail(t)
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

	t.Run("V08_NonValueViewExplicitInvalidateRejectsErroneousRepaint", func(t *testing.T) {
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

	t.Run("V10_UnnotifiedValueVersionBumpReportsObsoleteValueVersion", func(t *testing.T) {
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

	t.Run("V11_UnnotifiedModelNotifierKeysRowVersionRejectedOnRepaint", func(t *testing.T) {
		t.Run("UnnotifiedNotifierSwitch", func(t *testing.T) {
			mA := NewModel(func(it string) string { return it }, "r0")
			mB := NewModel(func(it string) string { return it }, "r0")
			proxy := &v11NotifierProxyModel{target: mA}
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
			km := &v11SwapKeyedModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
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
			km := &v11SwapKeyedModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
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
			km := &v11SwapKeyedModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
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
			km := &v11SwapKeyedModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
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
					km := &v11SwapKeyedModel{items: []string{"k0", "k1"}, vers: []uint64{1, 1}}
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

	t.Run("V12_AnomalousForEachFullRebuildDetected", func(t *testing.T) {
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
		{"windowRuntime", unsafe.Sizeof(windowRuntime{}), 4616},
		{"forEachRowEntry", unsafe.Sizeof(forEachRowEntry{}), 232},
		{"forEachSlot", unsafe.Sizeof(forEachSlot{}), 640},
		{"skipSlot", unsafe.Sizeof(skipSlot{}), 440},
	}
	for _, c := range checks {
		if c.got > c.baseline {
			t.Fatalf("unsafe.Sizeof(%s{}) = %d > baseline %d (+%d B bloat)", c.name, c.got, c.baseline, c.got-c.baseline)
		}
	}

	verifyMin := unsafe.Offsetof(windowRuntime{}.verify)
	verifyMax := verifyMin + unsafe.Sizeof(windowRuntime{}.verify)
	for _, end := range []uintptr{
		unsafe.Offsetof(windowRuntime{}.verifyIncremental) + unsafe.Sizeof(windowRuntime{}.verifyIncremental),
		unsafe.Offsetof(windowRuntime{}.verifyNotify) + unsafe.Sizeof(windowRuntime{}.verifyNotify),
		unsafe.Offsetof(windowRuntime{}.twins) + unsafe.Sizeof(windowRuntime{}.twins),
		unsafe.Offsetof(windowRuntime{}.rechecking) + unsafe.Sizeof(windowRuntime{}.rechecking),
		unsafe.Offsetof(windowRuntime{}.recheckingDerivedReuse) + unsafe.Sizeof(windowRuntime{}.recheckingDerivedReuse),
		unsafe.Offsetof(windowRuntime{}.direction) + unsafe.Sizeof(windowRuntime{}.direction),
		unsafe.Offsetof(windowRuntime{}.restyleOff) + unsafe.Sizeof(windowRuntime{}.restyleOff),
		unsafe.Offsetof(windowRuntime{}.building) + unsafe.Sizeof(windowRuntime{}.building),
	} {
		if end > verifyMax {
			verifyMax = end
		}
	}
	if span := verifyMax - verifyMin; span > 16 {
		t.Fatalf("windowRuntime verify/bool group span = %d B, want <= 16 B", span)
	}

	layoutStart := unsafe.Offsetof(windowRuntime{}.layoutStale)
	layoutEnd := unsafe.Offsetof(windowRuntime{}.repaintBlocked) + unsafe.Sizeof(windowRuntime{}.repaintBlocked)
	if unsafe.Offsetof(windowRuntime{}.repaintBlocked) < layoutStart {
		layoutStart = unsafe.Offsetof(windowRuntime{}.repaintBlocked)
	}
	if s := unsafe.Offsetof(windowRuntime{}.layoutStale) + unsafe.Sizeof(windowRuntime{}.layoutStale); s > layoutEnd {
		layoutEnd = s
	}
	if span := layoutEnd - layoutStart; span > 8 {
		t.Fatalf("windowRuntime layout flag group span = %d B, want <= 8 B", span)
	}

	t.Logf("hot structs (B): Style=%d node=%d nodeBuild=%d Div=%d Text=%d Icon=%d elemState=%d viewBuildCache=%d viewEntry=%d builtComponent=%d windowRuntime=%d forEachRowEntry=%d forEachSlot=%d skipSlot=%d",
		unsafe.Sizeof(Style{}), unsafe.Sizeof(node{}), unsafe.Sizeof(nodeBuild{}),
		unsafe.Sizeof(DivElement{}), unsafe.Sizeof(TextElement{}), unsafe.Sizeof(IconElement{}),
		unsafe.Sizeof(elemState{}), unsafe.Sizeof(viewBuildCache{}), unsafe.Sizeof(viewEntry{}),
		unsafe.Sizeof(builtComponent{}), unsafe.Sizeof(windowRuntime{}), unsafe.Sizeof(forEachRowEntry{}),
		unsafe.Sizeof(forEachSlot{}), unsafe.Sizeof(skipSlot{}))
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

			t.Run("R1_NotifyViewRenderPanicThenPaintValueAutoRebuilds", func(t *testing.T) {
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
						panic("boom r1 render panic")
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

			t.Run("R2_DirtyViewAFailsBeforeDirtyViewB_NextNaturalFrameRebuildsB", func(t *testing.T) {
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
							panic("boom r2 viewA build")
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

			t.Run("R3_OrdinaryValueComponentInvalidatedBeforeFailureAutoRebuilds", func(t *testing.T) {
				var compVal Value[string]
				compVal.Set("c1")
				extText := "init"
				compHits := 0
				plainComp := &v07PlainValueComp{val: &compVal, ext: &extText, hits: &compHits}
				failA := false
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				viewA := newView(func(cx *Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom r3 viewA build")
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

			t.Run("R4_HoverAnimationTickDelayWakeCannotBypassRepaintBlocked", func(t *testing.T) {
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
									panic("boom r4")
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

			t.Run("R5_ConsecutiveFailuresNeverSelfScheduleAndBlockPersistsUntilFullCommit", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0")
				failStyle := false
				builds := 0
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))

				faultView := newView(func(cx *Cx) Element {
					return Div().ID("fault-style").Size(16).PaintStyle(func(_ FrameClock, _ *Style) {
						if failStyle {
							panic("boom r5 style")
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
						f1Err = fmt.Sprintf("after F1 expected blocked=true needsFrame=false, got blocked=%v needs=%v",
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
					t.Fatalf("expected 1 error on F2, got %v", newErrs)
				}
				errCursor = len(h.Errors())
				h.do(func() {
					if !h.w.repaintBlocked || h.w.needsFrame {
						f1Err = fmt.Sprintf("after F2 expected blocked=true needsFrame=false, got blocked=%v needs=%v",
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

			t.Run("R6_CandidateOrphanViewAndUnmountedViewDirtyNeverBlockRepaint", func(t *testing.T) {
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
							panic("boom r6 style")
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
					h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 200, Y: 150}) })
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

			t.Run("A01_ForEachUnvisitedPreExistingDirtyRowAcrossEarlierFailure", func(t *testing.T) {
				var rowVal Value[string]
				rowVal.Set("v0")
				m := NewModel(func(it string) string { return it }, "r0", "r1")
				var r0Builds, r1Builds int
				failA := false

				viewA := newView(func(*Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom a01")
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
					t.Fatalf("unchanged sibling r1 rebuilt during A01 convergence: %d -> %d", r1Before, r1Builds)
				}
			})

			t.Run("A02_ForEachEmptyToNonEmptyAndDisjointSourceSwitchRollback", func(t *testing.T) {
				t.Run("EmptyToNonEmpty", func(t *testing.T) {
					m := NewModel(func(it string) string { return it })
					failStyle := false
					faultView := newView(func(*Cx) Element {
						return Div().ID("fault-style").Size(12).PaintStyle(func(_ FrameClock, _ *Style) {
							if failStyle {
								panic("boom a02 empty")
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
								panic("boom a02 disjoint")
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

			t.Run("A03_MemoInputChangeWithAndWithoutValueBlocksRepaintUntilFullCommit", func(t *testing.T) {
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
									panic("boom a03 memo")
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

						h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 200, Y: 150}) })
						h.Settle()
						assertStateRepaint(t, h, true)
					})
				}
			})

			t.Run("A04_PlainValueComponentFirstReadInFailedFrameBlocksRepaint", func(t *testing.T) {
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
							panic("boom a04 first read")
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

			t.Run("A05_ValueRowsStaleReadVersionBlocksRepaintAfterFailure", func(t *testing.T) {
				var rowVal Value[string]
				rowVal.Set("row-v0")
				failA := false

				viewA := newView(func(*Cx) Element {
					return &boundaryCallback{build: func(*Cx) Element {
						if failA {
							panic("boom a05")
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

			t.Run("A06_KeptSiblingDetectsForEachSwitchBeforePrecedingSiblingFailure", func(t *testing.T) {
				modelA := NewModel(func(it string) string { return it }, "a0")
				modelB := NewModel(func(it string) string { return it }, "b0")
				proxy := &v11NotifierProxyModel{target: modelA}
				failA := false
				var sibVal Value[int]
				sibVal.Set(0)

				viewA := newView(func(cx *Cx) Element {
					_ = sibVal.Get(cx)
					if failA {
						panic("boom a06 viewA")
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

			t.Run("A07_SharedComponentPointerMultiParentOutputPassesVerifyIncremental", func(t *testing.T) {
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
					h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 260, Y: 190}) })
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
					h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 260, Y: 190}) })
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
					h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 260, Y: 190}) })
					h.Settle()
					assertStateRepaint(t, h, true)
				})
			})

			t.Run("A08_ConsecutiveFailuresRecoverOnFullCommitAndRestoreRepaint", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0")
				var rowVal Value[string]
				rowVal.Set("v0")
				var paintColor Value[Color]
				paintColor.Set(RGB(0x112233))
				failCanvas := false

				canvasView := newView(func(*Cx) Element {
					return Canvas(func(p *Painter) {
						if failCanvas {
							panic("boom a08")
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
					t.Fatalf("F1 errors = %v", newErrs)
				}
				errCursor = len(h.Errors())

				h.do(func() {
					rowVal.Set("v1")
				})
				h.Settle()
				if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 {
					t.Fatalf("F2 errors = %v", newErrs)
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

			t.Run("A09_InterPassReplayWithoutResidualDirtyPreservesSiblingsRepaint", func(t *testing.T) {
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
									panic("boom a09 second")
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
							panic("boom a09 pass0")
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
				errCursor = 0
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
						sel := Select("sel", []string{"One", "Two"}, 0).Width(240).
							OptionContent(func(cx *Cx, i int, _ OptionState) Element {
								if !withValueContent && i == 0 {
									lastValVer = ver.Get(cx)
									return Div().ID("opt-wrap").Row().AlignItems(Center).Gap(4).Child(
										ForEach(innerItems, func(_ *Cx, k string) Element {
											return Text(fmt.Sprintf("%s:%s", tag, k)).ID("lbl")
										}).ID("fe"),
										triggerPop,
									)
								}
								if i == 0 {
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
							sel.ValueContent(func(cx *Cx, _ int, _ OptionState) Element {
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
					optFeID := "root/sel/options/opt0/opt-wrap/fe/item/lbl"
					if withValueContent {
						if n := truthFindNode(h, optFeID); n == nil || n.text != "opt:t2:item" {
							t.Fatalf("dropdown OptionContent ForEach node = %+v, want opt:t2:item", n)
						}
						optPopID := "root/sel/options/opt0/opt-wrap/opt-pop"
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
