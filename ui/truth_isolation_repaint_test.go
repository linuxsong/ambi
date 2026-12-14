package ui

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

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
		beforeFrame *frame
		beforeA     transitions
		beforeB     transitions
		beforeSh    sharedLayout
	)
	h.do(func() {
		beforeFrame = h.w.presented
		if st := h.w.states["root/wrap/a"]; st == nil || st.anim == nil {
			t.Fatal("missing anim state for root/wrap/a")
		} else {
			beforeA = *st.anim
		}
		if st := h.w.states["root/b"]; st == nil || st.anim == nil {
			t.Fatal("missing anim state for root/b")
		} else {
			beforeB = *st.anim
		}
		if sh := h.w.shared["card"]; sh == nil {
			t.Fatal("missing sharedLayout entry")
		} else {
			beforeSh = *sh
		}
		h.w.state("root/drift").hovered = true
	})

	h.Advance(16 * time.Millisecond)
	if len(appErrs) != 1 {
		t.Fatalf("expected 1 repaint verification failure, got %v", appErrs)
	}
	h.do(func() {
		if h.w.presented != beforeFrame {
			t.Fatal("failed repaintFrame replaced presented frame")
		}
		if got := *h.w.states["root/wrap/a"].anim; got != beforeA {
			t.Fatalf("failed repaintFrame mutated root/wrap/a st.anim:\ngot:  %+v\nwant: %+v", got, beforeA)
		}
		if got := *h.w.states["root/b"].anim; got != beforeB {
			t.Fatalf("failed repaintFrame mutated root/b st.anim:\ngot:  %+v\nwant: %+v", got, beforeB)
		}
		if got := *h.w.shared["card"]; got != beforeSh {
			t.Fatalf("failed repaintFrame mutated sharedLayout:\ngot:  %+v\nwant: %+v", got, beforeSh)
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
		if h.w.presented == beforeFrame {
			t.Fatal("motion repaint failed to recover after verification failure")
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
			root := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("bind").Width(40).Height(20).Background(RGB(0x112233)).Transition(200*time.Millisecond).
						PaintStyle(func(at FrameClock, s *Style) {
							if !at.frameTime().IsZero() {
								s.Background(RGB(0x334455))
							}
						}),
					Embed(child),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: !tc.closeLate})
			defer h.Close()
			var appErrs []error
			h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

			h.do(func() {
				var beforeAnim transitions
				hasAnim := false
				if st := h.w.states["root/bind"]; st != nil && st.anim != nil {
					beforeAnim = *st.anim
					hasAnim = true
				}
				beforeFrame := h.w.presented
				*h.app.clock = h.app.clock.Add(20 * time.Millisecond)
				h.w.invalidate(root)
				if tc.closeLate {
					h.w.closed = true
				} else {
					// Child stays reused cleanly while shadow pass rebuilds everything,
					// triggering compareFrames mismatch inside buildPassWithPending.
					h.w.state("root/drift").hovered = true
				}
				h.w.produceFrame(true)
				if tc.closeLate {
					if h.w.presented != beforeFrame {
						t.Fatal("closed window committed candidate frame")
					}
					h.w.closed = false
				}
				if st := h.w.states["root/bind"]; st != nil {
					if hasAnim && (st.anim == nil || *st.anim != beforeAnim) {
						t.Fatalf("aborted build mutated bindingAnim: got %+v, want %+v", st.anim, beforeAnim)
					} else if !hasAnim && st.anim != nil {
						t.Fatalf("aborted build committed bindingAnim: %+v", *st.anim)
					}
				}
			})
			if !tc.closeLate && len(appErrs) != 1 {
				t.Fatalf("expected 1 verification failure, got %v", appErrs)
			}
		})
	}
}

type testDelayedLayerComp struct {
	ComponentBase
	ver   *Value[int]
	calls *[]int
	hover []func(*Style)
}

func (c *testDelayedLayerComp) Build(cx *Cx) Element {
	v := c.ver.Get(cx)
	hover := []func(*Style){
		func(s *Style) {
			*c.calls = append(*c.calls, v)
			s.Width(96)
		},
	}
	popDiv := Div().ID("pop").Width(48).Height(24).Background(RGB(0x223344))
	if c.hover != nil {
		popDiv.st.hover = c.hover
	} else {
		popDiv.st.hover = hover
	}
	return Div().ID("host").Width(48).Height(24).Child(
		Anchored(popDiv).Position(10, 10),
	)
}

func TestDelayedLayerPaintStylesRejectsUpdatedComponentOutput(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var ver2 Value[int]
		var latestVer atomic.Int32
		ver2.Set(10)
		latestVer.Store(10)
		var calls2 []int
		var viewRenders2 int
		hover2 := []func(*Style){
			func(s *Style) {
				calls2 = append(calls2, int(latestVer.Load()))
				s.Width(96)
			},
		}
		comp2 := &testDelayedLayerComp{ver: &ver2, calls: &calls2, hover: hover2}
		triggerView := newView(func(cx *Cx) Element {
			return Div().ID("trigger").Width(48).Height(20).HoverStyle(func(s *Style) {
				s.Width(96)
			}).OnSizeChange(func(_ *Cx, sz Size) {
				if sz.Width == 96 {
					latestVer.Store(20)
					ver2.Set(20)
				}
			})
		})
		root2 := newView(func(cx *Cx) Element {
			viewRenders2++
			return Div().ID("root").Column().AlignItems(Start).Child(
				Embed(triggerView),
				comp2,
			)
		})
		h2 := NewHeadless(root2, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: verify})
		defer h2.Close()
		noErrors(t, h2)
		rendersBefore := viewRenders2
		// Hover BOTH root/trigger (forcing width 96 fallback -> OnSizeChange bumps ver2=20 in Pass 0->Pass 1)
		// AND root/host/pop (staged in w.paintStyles during tryPaintFrame).
		// In Pass 1 only Component rebuilds while root2 View stays at output <= p.outputs.
		h2.do(func() {
			h2.w.state("root/trigger").setHovered(true)
			h2.w.state("root/host/pop").setHovered(true)
			h2.w.markPaintState("root/trigger")
			h2.w.markPaintState("root/host/pop")
		})
		noErrors(t, h2)
		if !h2.w.verifyNotify && viewRenders2 != rendersBefore {
			t.Fatalf("root2 View unexpectedly rerendered (%d -> %d), want component-only rebuild", rendersBefore, viewRenders2)
		}
		if !slices.Contains(calls2, 20) {
			t.Fatalf("deferredLayer paintStyles reused stale component output: calls=%v, want 20 present", calls2)
		}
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
