package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestNestedRevealRechecksAlignedAncestor(t *testing.T) {
	for _, callback := range []bool{false, true} {
		t.Run(fmt.Sprintf("callback=%v", callback), func(t *testing.T) {
			spacer := float32(0)
			settled := 0
			v := newView(func(*Cx) Element {
				leaf := Div().ID("leaf").Size(20).Absolute().Top(260)
				inner := Div().ID("inner").Width(120).Height(100).Shrink(0).OverflowYScroll().
					Child(Div().Width(120).Height(500).Shrink(0).Child(leaf))
				outer := Div().ID("outer").Column().Height(160).Width(130).Shrink(0).OverflowYScroll().
					Child(Div().Height(spacer).Shrink(0), inner, Div().Height(300).Shrink(0))
				return Div().Column().Child(outer)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 190, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			opts := ScrollOptions{Smooth: true}
			if callback {
				opts.OnSettled = func(*Cx) { settled++ }
			}
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollIntoView("outer/inner/leaf", opts) })
			h.Advance(30 * time.Millisecond)
			if inner, outer := placedScroll(h, "outer/inner"), placedScroll(h, "outer"); inner.Y <= 0 || outer.Y != 0 || settled != 0 {
				t.Fatalf("initial inner movement %v, outer %v, settlements %d", inner, outer, settled)
			}
			update(h, v, func() { spacer = 120 })
			for i := 0; i < 100 && h.Animating(); i++ {
				h.Advance(10 * time.Millisecond)
			}
			noErrors(t, h)
			h.do(func() {
				leaf := h.w.presentedNode("outer/inner/leaf")
				outer := h.w.presentedNode("outer")
				if leaf.bounds.Intersect(leaf.clip) != leaf.bounds || outer.scroll.Y != 60 {
					t.Errorf("outer Y=%v: target %+v outside clip %+v", outer.scroll.Y, leaf.bounds, leaf.clip)
				}
			})
			if h.Animating() || callback && settled != 1 {
				t.Fatalf("nested reveal did not settle after geometry changed, callbacks %d", settled)
			}
		})
	}
}

func TestPendingScrollRefRebindSurvivesFormerContainerInput(t *testing.T) {
	moved := false
	var ref Ref
	settled := 0
	v := newView(func(*Cx) Element {
		before := Div().ID("old").Column().Width(90).Height(100).OverflowYScroll().Child(Div().Height(500).Shrink(0))
		after := Div().ID("new").Column().Width(90).Height(100).OverflowYScroll().Child(Div().Height(500).Shrink(0))
		if moved {
			after.Ref(&ref)
		} else {
			before.Ref(&ref)
		}
		return Div().Row().Child(before, after)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 140, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		moved = true
		h.w.invalidate(v)
		ref.ScrollTo(&Cx{w: h.w, view: v}, 300, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { settled++ }})
		h.w.scrollEvent(platform.ScrollEvent{X: 20, Y: 20, DY: 48})
	})
	h.Advance(time.Second)
	noErrors(t, h)
	if old, next := placedScroll(h, "old"), placedScroll(h, "new"); old.Y != 48 || next.Y != 300 || settled != 1 || ref.ID() != "new" {
		t.Fatalf("previous container %v, new container %v, settlements %d, Ref %q", old, next, settled, ref.ID())
	}
}

func TestScrollRelayoutDropsSupersededDraft(t *testing.T) {
	width := float32(20)
	oldSettled, newSettled := 0, 0
	replace := false
	v := newView(func(*Cx) Element {
		sized := Div().ID("sized").Width(width).Height(10).Shrink(0).OnSizeChange(func(cx *Cx, _ Size) {
			if replace {
				replace = false
				cx.ScrollTo("scroll", 50, ScrollOptions{Smooth: true, OnSettled: func(*Cx) { newSettled++ }})
			}
		})
		target := Div().ID("scroll").Column().Height(100).Shrink(0).OverflowYScroll().Child(Div().Height(800).Shrink(0))
		return Div().Column().Child(sized, target)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		width, replace = 80, true
		h.w.invalidate(v)
		(&Cx{w: h.w, view: v}).ScrollTo("scroll", 500, ScrollOptions{OnSettled: func(*Cx) { oldSettled++ }})
	})
	noErrors(t, h)
	if got := placedScroll(h, "scroll"); got.Y != 0 || oldSettled != 0 || newSettled != 0 {
		t.Errorf("earlier draft was presented: offset %v, settlements %d/%d", got, oldSettled, newSettled)
	}
	h.Advance(time.Second)
	if got := placedScroll(h, "scroll"); got.Y != 50 || oldSettled != 0 || newSettled != 1 {
		t.Fatalf("final offset %v, settlements %d/%d, want 50 and 0/1", got, oldSettled, newSettled)
	}
	noErrors(t, h)
}
