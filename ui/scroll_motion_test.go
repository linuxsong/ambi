package ui

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestProgramScrollRetargetsPositionAndVelocity(t *testing.T) {
	var first, last int
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Column().Height(100).Shrink(0).OverflowYScroll().Child(Div().Height(900).Shrink(0)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	testScrollTo(h, v, "scroll", 600, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { first++ }})
	h.Advance(25 * time.Millisecond)
	before := placedScroll(h, "scroll")
	var speed Point
	h.do(func() {
		_, speed = h.w.scrollMotions["scroll"].segment.sample(h.w.now())
	})
	if before.Y <= 0 || before.Y >= 600 || speed.Y <= 0 {
		t.Fatalf("no partial scroll with speed: %v at %v", before, speed)
	}
	testScrollTo(h, v, "scroll", 5, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { last++ }})
	if p := placedScroll(h, "scroll"); p != before {
		t.Fatalf("retarget jumped from %v to %v", before, p)
	}
	h.do(func() {
		m := h.w.scrollMotions["scroll"]
		if m.segment.velocity != speed {
			t.Errorf("retarget speed %v, want %v", m.segment.velocity, speed)
		}
	})
	h.Advance(time.Millisecond)
	if p := placedScroll(h, "scroll"); p.Y <= before.Y {
		t.Fatalf("reversal did not brake before returning: %v -> %v", before, p)
	}
	h.Advance(time.Second)
	if p := placedScroll(h, "scroll"); p.Y != 5 || first != 0 || last != 1 || h.Animating() {
		t.Fatalf("reversal result: %v, settlements %d/%d, animating %v", p, first, last, h.Animating())
	}
	noErrors(t, h)
}

func TestProgramScrollWaitsForSuccessfulPresentation(t *testing.T) {
	var ref Ref
	var failed bool
	var settled int
	v := newView(func(*Cx) Element {
		return Div().Column().Child(
			Div().ID("scroll").Ref(&ref).Column().Height(100).Shrink(0).OverflowYScroll().Child(Div().Height(900).Shrink(0)),
			Canvas(func(*Painter) {
				if failed {
					panic("paint rejected scroll trial")
				}
			}).Size(20),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		failed = true
		h.w.invalidate(v)
		ref.ScrollTo(&Cx{w: h.w, view: v}, 600, ScrollOptions{OnSettled: func(cx *Cx) {
			if cx.w.presented.byID.get("scroll").scroll.Y != 600 || cx.view != v {
				t.Error("settlement ran before placement or with the wrong view")
			}
			settled++
		}})
		if settled != 0 {
			t.Error("ScrollTo called its callback synchronously")
		}
	})
	if p := placedScroll(h, "scroll"); p.Y != 0 || settled != 0 {
		t.Fatalf("failed trial published %v, settlements %d", p, settled)
	}
	h.do(func() {
		if h.w.states["scroll"].scroll.Y != 0 || len(h.w.scrollCommands) != 1 {
			t.Error("failed trial did not restore the offset or retain its command")
		}
	})
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "paint rejected scroll trial") {
		t.Fatalf("expected deliberate trial error, got %v", errs)
	}
	update(h, v, func() { failed = false })
	if p := placedScroll(h, "scroll"); p.Y != 600 || settled != 1 || h.Animating() {
		t.Fatalf("retry result: %v, settlements %d, animating %v", p, settled, h.Animating())
	}
}

func TestNestedRevealUsesFinalInnerTarget(t *testing.T) {
	for _, override := range []bool{false, true} {
		name := "reveal"
		if override {
			name = "later-inner-target"
		}
		t.Run(name, func(t *testing.T) {
			var ref Ref
			var settled, moved int
			v := newView(func(*Cx) Element {
				leaf := Div().ID("leaf").Width(30).Height(20).Absolute().Left(250).Top(310).Label("target")
				inner := Div().ID("inner").Ref(&ref).Width(140).Height(100).Shrink(0).OverflowScroll().
					Child(Div().Width(600).Height(550).Shrink(0).Child(leaf))
				outer := Div().ID("outer").Column().Width(150).Height(100).Shrink(0).OverflowYScroll().
					Child(Div().Height(65).Shrink(0), inner, Div().Height(300).Shrink(0))
				return Div().Column().Child(outer)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.do(func() {
				cx := &Cx{w: h.w, view: v}
				cx.ScrollIntoView("outer/inner/leaf", ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
				if override {
					ref.ScrollTo(cx, 250, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { moved++ }})
				}
			})
			h.Advance(40 * time.Millisecond)
			if settled != 0 || moved != 0 || !h.Animating() {
				t.Fatal("nested request settled before either channel ended")
			}
			h.Advance(time.Second)
			noErrors(t, h)
			outer, inner := placedScroll(h, "outer"), placedScroll(h, "outer/inner")
			if override {
				if outer.Y != 45 || inner.Y != 250 || inner.X != 0 || settled != 0 || moved != 1 {
					t.Fatalf("nested supersession: outer %v, inner %v, settlement %d/%d", outer, inner, settled, moved)
				}
			} else if outer.Y != 65 || inner.Y != 230 || inner.X != 140 || settled != 1 {
				t.Fatalf("nested reveal: outer %v, inner %v, settlement %d", outer, inner, settled)
			}
		})
	}
}

func TestNestedRevealProjectsClippedOversizedTarget(t *testing.T) {
	settled := 0
	v := newView(func(*Cx) Element {
		leaf := Div().ID("leaf").Height(400).Shrink(0).Label("Target")
		inner := Div().ID("inner").Column().Height(60).Shrink(0).OverflowYScroll().
			Child(Div().Height(25).Shrink(0), leaf)
		outer := Div().ID("outer").Column().Height(100).Shrink(0).OverflowYScroll().
			Child(Div().Height(180).Shrink(0), inner, Div().Height(200).Shrink(0))
		return Div().Column().Child(outer)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		(&Cx{w: h.w, view: v}).ScrollIntoView("outer/inner/leaf", ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
	})
	h.Advance(time.Second)
	noErrors(t, h)
	if p := placedScroll(h, "outer"); p.Y != 140 || settled != 1 || h.Animating() {
		t.Fatalf("outer %v, settlements %d, animating %v", p, settled, h.Animating())
	}
}

func TestRevealScrollAxisNearest(t *testing.T) {
	// A 60 px viewport and a target spanning 100..140 or, oversized, 100..300.
	for _, c := range []struct {
		from, last, want float32
	}{
		{0, 140, 80}, {90, 140, 90}, {200, 140, 100},
		{0, 300, 100}, {150, 300, 150}, {280, 300, 240},
	} {
		if got := revealScrollAxis(c.from, 60, 100, c.last); got != c.want {
			t.Errorf("reveal 100..%v from %v = %v, want %v", c.last, c.from, got, c.want)
		}
	}
}

func TestProgramScrollOwnsStickToBottomDuringGrowth(t *testing.T) {
	height := float32(500)
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Column().Height(100).Shrink(0).OverflowYScroll().StickToBottom().
			Child(Div().Height(height).Shrink(0)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	before := placedScroll(h, "scroll")
	if before.Y != 400 {
		t.Fatalf("initial tail %v", before)
	}
	h.do(func() {
		height = 600
		h.w.invalidate(v)
		(&Cx{w: h.w, view: v}).ScrollTo("scroll", 0, ScrollOptions{Smooth: true})
	})
	if p := placedScroll(h, "scroll"); p != before {
		t.Fatalf("starting a request followed growth first: %v to %v", before, p)
	}
	h.Advance(time.Second)
	if p := placedScroll(h, "scroll"); p.Y != 0 {
		t.Fatalf("leaving tail ended at %v", p)
	}
	settled := 0
	testScrollTo(h, v, "scroll", float32(math.Inf(1)), ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
	h.Advance(40 * time.Millisecond)
	before = placedScroll(h, "scroll")
	update(h, v, func() { height = 750 })
	if p := placedScroll(h, "scroll"); p != before {
		t.Fatalf("growing while scrolling to bottom jumped: %v to %v", before, p)
	}
	h.Advance(time.Second)
	if p := placedScroll(h, "scroll"); p.Y != 650 {
		t.Fatalf("range growth did not update bottom: %v", p)
	}
	update(h, v, func() { height = 800 })
	if p := placedScroll(h, "scroll"); p.Y != 700 || h.Animating() || settled != 1 {
		t.Fatalf("follow after settled tail %v, animating %v, settlements %d", p, h.Animating(), settled)
	}
	noErrors(t, h)
}
