package ui

import (
	"testing"
	"time"
)

func TestAnimationVisibleThroughAncestorScale(t *testing.T) {
	c := red
	v := newView(func(*Cx) Element {
		return Div().ScaleEffect(0.5).EffectOrigin(0, 0).Child(
			Div().ID("box").Absolute().Top(120).Size(20).Background(c).Transition(100 * time.Millisecond).Ease(Linear))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if got := quadOf(t, h, red).Bounds.Y; got != 60 {
		t.Fatalf("scaled y = %v", got)
	}
	update(h, v, func() { c = blue })
	noErrors(t, h)
	if !h.Animating() {
		t.Fatal("visible color transition stalled")
	}
	h.Advance(100 * time.Millisecond)
	quadOf(t, h, blue)
	if h.Animating() {
		t.Fatal("transition still running")
	}
	noErrors(t, h)
}

func TestExitGhostVisibleShadow(t *testing.T) {
	show := true
	v := newView(func(*Cx) Element {
		root := Div().ID("root")
		if show {
			root.Child(Div().ID("box").Absolute().Top(105).Size(20).Shadow(BoxShadow{Offset: Point{Y: -20}, Blur: 2, Color: red}).Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { show = false })
	noErrors(t, h)
	h.do(func() {
		if len(h.w.presented.scene.Shadows) == 0 {
			t.Error("no shadow in ghost scene")
		}
	})
	if !h.Animating() {
		t.Fatal("visible ghost shadow stalled")
	}
	h.Advance(100 * time.Millisecond)
	h.do(func() {
		if len(h.w.presented.scene.Shadows) != 0 {
			t.Error("ghost shadow remains")
		}
	})
	noErrors(t, h)
}
