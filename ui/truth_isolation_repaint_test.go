package ui

import (
	"fmt"
	"strings"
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
						if k == "r0" && !cx.w.verifying() {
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

	// Insert r1 incrementally so r0 stays reused and its Component:.../r0 callback
	// is excluded from the committed verifyBuild tape.
	r0BeforeInsert := r0Builds
	h.do(func() {
		m.Insert(1, "r1")
	})
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && r0Builds != r0BeforeInsert {
		t.Fatalf("r0 rebuilt during incremental insert (%d -> %d)", r0BeforeInsert, r0Builds)
	}
	var verifyTapeMissingR0 bool
	var slot *forEachSlot
	h.do(func() {
		for _, s := range h.w.forEaches {
			slot = s
		}
		if h.w.presented == nil || h.w.presented.verifyBuild == nil {
			t.Fatal("missing presented verifyBuild tape")
		}
		_, verifyTapeMissingR0 = h.w.presented.verifyBuild.calls["Component:root/theme-wrap/fe/r0"]
	})
	if verifyTapeMissingR0 {
		t.Fatal("expected reused r0 callback to be excluded from verifyBuild tape")
	}

	// Trigger a one-shot Canvas panic in full-build path (clearing e.build & outerR.build).
	failCanvas.Store(true)
	h.do(func() {
		h.w.invalidate(canvasView)
	})
	h.Settle()
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom once canvas full build") {
		t.Fatalf("expected one-shot full build Canvas panic, got %v", errs)
	}
	failCanvas.Store(false)
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	var preRepaintErr string
	h.do(func() {
		e := h.w.views[root]
		if e == nil || e.build != nil {
			preRepaintErr = fmt.Sprintf("expected root e.build cleared on failed full build, got %v", e)
			return
		}
		if slot == nil {
			preRepaintErr = "missing forEachSlot"
			return
		}
		if r := e.comps[slot]; r.build != nil {
			preRepaintErr = fmt.Sprintf("expected slot outerR.build cleared on failed full build, got %v", r.build)
			return
		}
		if h.w.needsFrame {
			preRepaintErr = "expected idle needsFrame=false after clearing one-shot failure"
			return
		}
	})
	if preRepaintErr != "" {
		t.Fatal(preRepaintErr)
	}

	// Disarm failure and update ONLY the paint-phase Canvas Value -> must take repaintFrame
	// and pass incremental verification without falsely inferring local callback re-execution.
	beforePassSeq := uint64(0)
	h.do(func() {
		beforePassSeq = h.w.passSeq
		paintColor.Set(RGB(0x22cc44))
	})
	h.Settle()
	noErrors(t, h)

	if !h.w.verifyNotify && rootRenders != renders0 {
		t.Fatalf("root View unexpectedly re-rendered (%d -> %d)", renders0, rootRenders)
	}
	var repaintErr string
	h.do(func() {
		if h.w.presented == nil || !h.w.presented.repainted {
			repaintErr = fmt.Sprintf("expected repaintFrame after paint-only Value update, got repainted=%v",
				h.w.presented != nil && h.w.presented.repainted)
			return
		}
		if h.w.passSeq != beforePassSeq {
			repaintErr = fmt.Sprintf("unexpected full build pass during paint-only update: passSeq %d -> %d",
				beforePassSeq, h.w.passSeq)
			return
		}
		want := toSceneColor(RGB(0x22cc44), 1)
		foundColor := false
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == want {
				foundColor = true
				break
			}
		}
		if !foundColor {
			repaintErr = "repainted scene missing updated Canvas quad fill RGB(0x22cc44)"
		}
	})
	if repaintErr != "" {
		t.Fatal(repaintErr)
	}

	// Follow-up incremental ForEach update after full-build failure + repaint still succeeds.
	h.do(func() {
		m.Insert(2, "r2")
	})
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/theme-wrap/fe/r2/lbl").text; got != "r2-ok" {
		t.Fatalf("post-repaint incremental insert text = %q, want r2-ok", got)
	}
}
