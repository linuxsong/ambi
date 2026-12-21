package ui

import (
	"errors"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func placedScroll(h *Headless, id string) Point {
	var p Point
	h.do(func() { p = h.w.presented.byID.get(id).scroll })
	return p
}

func testScrollTo(h *Headless, v View, id string, y float32, options ScrollOptions) {
	h.do(func() { (&Cx{w: h.w, view: v}).ScrollTo(id, y, options) })
}

func TestScrollInputInterruptsFromPresentedOffset(t *testing.T) {
	for _, kind := range []string{"wheel", "touchpad", "scrollbar", "edge", "keyboard", "focus", "agent"} {
		t.Run(kind, func(t *testing.T) {
			settled := 0
			v := newView(func(*Cx) Element {
				return Div().Column().Child(Div().ID("scroll").Column().Height(100).Width(160).Shrink(0).OverflowYScroll().Focusable().Child(
					Div().Height(500).Shrink(0),
					Button("target", "Target").Height(20),
					Div().Height(480).Shrink(0),
				))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 150, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			if kind == "keyboard" {
				h.Focus("scroll")
			}
			testScrollTo(h, v, "scroll", 850, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
			if kind != "edge" {
				h.Advance(25 * time.Millisecond)
			}
			before := placedScroll(h, "scroll").Y
			if !h.Animating() || kind != "edge" && !(before > 0 && before < 420) {
				t.Fatalf("program scroll is not moving near the top: %v", before)
			}
			want := before
			switch kind {
			case "wheel", "touchpad", "edge":
				dy := float32(20)
				if kind == "edge" {
					dy = -20
				}
				h.do(func() {
					e := platform.ScrollEvent{X: 10, Y: 10, DY: dy}
					if kind == "touchpad" {
						h.w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Phase: platform.ScrollBegin, Precise: true})
						e.Phase, e.Precise = platform.ScrollUpdate, true
					}
					h.w.scrollEvent(e)
					h.w.scrollEvent(e)
				})
				want = max(0, before+2*dy)
			case "scrollbar":
				h.do(func() {
					p := h.w.presented.windowThumb(h.w.presented.byID.get("scroll")).Center()
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary})
				})
			case "keyboard":
				must(t, h.Press("pagedown"))
				if p := placedScroll(h, "scroll"); p.Y != before || !h.Animating() {
					t.Fatalf("keyboard takeover jumped from the last position: %v to %v", before, p.Y)
				}
				want = before + 90
				h.Advance(time.Second)
			case "focus":
				h.Focus("scroll/target")
				want = 420
			case "agent":
				c := h.Agent()
				_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
				must(t, err)
				obs, err := c.Observe(agent.ObserveParams{})
				must(t, err)
				_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "scroll/target", Op: agent.OpScrollTo})
				must(t, err)
				want = 420
			}
			if actual := placedScroll(h, "scroll").Y; absDiff(actual, want) > 0.05 {
				t.Fatalf("interruption applied to %v, got %v, want %v", before, actual, want)
			}
			h.Advance(time.Second)
			if actual := placedScroll(h, "scroll").Y; absDiff(actual, want) > 0.05 || h.Animating() || settled != 0 {
				t.Fatalf("interrupted motion survived: offset %v, animating %v, settled %d", actual, h.Animating(), settled)
			}
			noErrors(t, h)
		})
	}
}

func TestScrollInputIgnoresConsumedGesturesAndKeys(t *testing.T) {
	settled := false
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Column().Height(100).Width(160).Shrink(0).OverflowYScroll().Child(
			Div().ID("content").Height(800).Shrink(0).Focusable().
				OnKeyDown(func(*Cx, KeyEvent) bool { return true }).
				OnWheel(func(_ *Cx, e WheelEvent) bool { return e.Phase == WheelStart || e.Zoom != 1 }),
		))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 150, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Focus("scroll/content")
	testScrollTo(h, v, "scroll", 500, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled = true }})
	h.do(func() {
		w := h.w
		w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Precise: true, Phase: platform.ScrollUpdate})
		w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Precise: true, Pinch: true, Magnify: 0.1})
		w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Precise: true, Phase: platform.ScrollBegin})
		w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Precise: true, Phase: platform.ScrollMomentum, DY: 50})
		w.key(platform.KeyEvent{Key: "pagedown", Down: true})
	})
	h.Advance(time.Second)
	if p := placedScroll(h, "scroll"); p.Y != 500 || !settled {
		t.Fatalf("consumed input interrupted scroll: %v, settled %v", p, settled)
	}
	noErrors(t, h)
}

func TestFocusRevealUsesNestedFinalOffsets(t *testing.T) {
	v := newView(func(*Cx) Element {
		inner := Div().ID("inner").Column().Height(80).Shrink(0).OverflowYScroll().Child(
			Div().Height(240).Shrink(0),
			Button("target", "Target").Height(20),
			Div().Height(80).Shrink(0),
		)
		outer := Div().ID("outer").Column().Height(160).Shrink(0).OverflowYScroll().Child(
			Div().Height(100).Shrink(0), inner, Div().Height(200).Shrink(0),
		)
		return Div().Column().Child(outer)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Focus("outer/inner/target")
	if inner, outer := placedScroll(h, "outer/inner"), placedScroll(h, "outer"); inner.Y != 180 || outer.Y != 20 {
		t.Fatalf("nested immediate reveal: inner %v outer %v", inner, outer)
	}
	if h.Animating() {
		t.Fatal("focus reveal left an active scroll")
	}
	noErrors(t, h)
}

func TestKeyboardScrollAccumulatesAndBubblesAtTargetEdge(t *testing.T) {
	for _, mode := range motionModes {
		t.Run(mode.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return Div().Column().Child(Div().ID("outer").Column().Height(160).Shrink(0).OverflowYScroll().Child(
					Div().ID("inner").Column().Height(100).Shrink(0).OverflowYScroll().Focusable().Child(Div().Height(260).Shrink(0)),
					Div().Height(600).Shrink(0),
				))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, mode.mode)
			h.Focus("outer/inner")
			h.do(func() {
				h.w.key(platform.KeyEvent{Key: "down", Down: true})
				h.w.key(platform.KeyEvent{Key: "down", Down: true, Repeat: true})
			})
			if mode.mode == platform.MotionFull {
				h.Advance(25 * time.Millisecond)
				if p := placedScroll(h, "outer/inner"); !(p.Y > 0 && p.Y < 80) {
					t.Fatalf("keys did not interpolate: %v", p)
				}
			}
			h.Advance(time.Second)
			if p := placedScroll(h, "outer/inner"); p.Y != 80 {
				t.Fatalf("two Down events should add to the pending target: %v", p)
			}
			must(t, h.Press("space"))
			if p := placedScroll(h, "outer/inner"); p.Y != 80 || h.Animating() {
				t.Fatalf("space triggered scrolling: %v", p)
			}
			h.do(func() {
				h.w.key(platform.KeyEvent{Key: "end", Down: true})
				h.w.key(platform.KeyEvent{Key: "pagedown", Down: true})
			})
			h.Advance(time.Second)
			if inner, outer := placedScroll(h, "outer/inner"), placedScroll(h, "outer"); inner.Y != 160 || outer.Y != 144 {
				t.Fatalf("target-edge bubbling: inner %v outer %v", inner, outer)
			}
			must(t, h.Press("home"))
			h.Advance(time.Second)
			if p := placedScroll(h, "outer/inner"); p.Y != 0 || h.Animating() {
				t.Fatalf("home did not settle: %v", p)
			}
			noErrors(t, h)
		})
	}
}

func TestKeyboardScrollEdgeCancelsQueuedProgramScroll(t *testing.T) {
	for _, via := range []string{"id", "ref"} {
		t.Run(via, func(t *testing.T) {
			var ref Ref
			settled := 0
			v := newView(func(*Cx) Element {
				inner := Div().ID("inner").Ref(&ref).Column().Height(100).Shrink(0).OverflowYScroll().Focusable().
					Child(Div().Height(260).Shrink(0)).OnKeyDown(func(cx *Cx, e KeyEvent) bool {
					if e.Key == "pagedown" {
						opts := ScrollOptions{OnSettled: func(*Cx) { settled++ }}
						if via == "ref" {
							ref.ScrollTo(cx, 0, opts)
						} else {
							cx.ScrollTo("outer/inner", 0, opts)
						}
					}
					return false
				})
				return Div().Column().Child(Div().ID("outer").Column().Height(160).Shrink(0).OverflowYScroll().
					Child(inner, Div().Height(600).Shrink(0)))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
			defer h.Close()
			setTestMotionMode(h, platform.MotionFull)
			h.Focus("outer/inner")
			must(t, h.Press("end"))
			h.Advance(25 * time.Millisecond)
			if y := placedScroll(h, "outer/inner").Y; y <= 0 || y >= 160 {
				t.Fatalf("expected End to be in flight, got %v", y)
			}
			must(t, h.Press("pagedown"))
			h.Advance(time.Second)
			if inner, outer := placedScroll(h, "outer/inner"), placedScroll(h, "outer"); inner.Y != 160 || outer.Y != 144 || settled != 0 {
				t.Fatalf("inner %v, outer %v, settlements %d", inner, outer, settled)
			}
			noErrors(t, h)
		})
	}
}

func TestOnScrollWaitsForFinalPlacedFrame(t *testing.T) {
	bad, height := false, float32(500)
	var reports []ScrollInfo
	v := newView(func(*Cx) Element {
		n := Div().ID("scroll").Column().Height(100).Width(160).Shrink(0).OverflowYScroll().
			OnScroll(func(cx *Cx, info ScrollInfo) {
				reports = append(reports, info)
				f := cx.w.presented
				if n := f.byID.get("scroll"); n.scrollInfo(f.scale) != info {
					t.Errorf("OnScroll saw unplaced geometry: %+v", info)
				}
			}).Child(Div().Height(height).Shrink(0))
		if bad {
			n.Child(Fail(errors.New("scroll frame failed")))
		}
		return Div().Column().Child(n)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 150, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if len(reports) != 1 || reports[0].Y != 0 {
		t.Fatalf("first notification: %+v", reports)
	}
	h.do(func() {
		bad = true
		h.w.invalidate(v)
		e := platform.ScrollEvent{X: 10, Y: 10, DY: 20}
		h.w.scrollEvent(e)
		h.w.scrollEvent(e)
	})
	if len(h.Errors()) == 0 || len(reports) != 1 || placedScroll(h, "scroll").Y != 0 {
		t.Fatalf("failed frame published an offset or notification: %+v", reports)
	}
	update(h, v, func() { bad = false })
	if len(reports) != 2 || reports[1].Y != 40 {
		t.Fatalf("retry should publish both scroll steps once: %+v", reports)
	}
	update(h, v, func() { height = 600 })
	if len(reports) != 3 || reports[2].Y != 40 || reports[2].MaxY != 500 {
		t.Fatalf("range-only change did not notify once: %+v", reports)
	}
	testScrollTo(h, v, "scroll", 900, ScrollOptions{})
	if len(reports) != 4 || reports[3].Y != 500 {
		t.Fatalf("the immediate request must report only its clamped final offset: %+v", reports)
	}
}
