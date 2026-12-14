package ui

import (
	"fmt"
	"testing"
	"time"
)

func TestPaintCullAnchoredMotionOnce(t *testing.T) {
	for _, rows := range []int{15, 16, 17} {
		t.Run(fmt.Sprint(rows), func(t *testing.T) {
			show := false
			root := newView(func(*Cx) Element {
				col := Div().ID("scroll").Column().Height(80).OverflowYScroll()
				for range rows {
					col.Child(Div().Height(20).Shrink(0))
				}
				if show {
					// The layer starts above its final position, inside the
					// scroll clip but outside the binary search range at rest.
					col.Child(Anchored(Div().ID("tip").Size(20).Background(red).
						Enter(Motion{Y: -60, Opacity: 1}).EnterTiming(Timing{Duration: time.Second, Easing: Linear})).
						Position(0, 110))
				}
				return Div().Column().Child(col)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			update(h, root, func() { show = true })
			noErrors(t, h)
			h.do(func() {
				f := h.w.presented
				if ordered := f.byID.get("scroll").order&orderMask == orderY; ordered != (rows >= orderMin) {
					t.Errorf("unexpected child order for %d rows", rows)
				}
				if len(f.motion) == 0 {
					t.Error("expected an active entrance")
				}
			})
			quadOf(t, h, red)
			h.Advance(100 * time.Millisecond)
			noErrors(t, h)
			quadOf(t, h, red)
		})
	}
}

func TestPaintCullExitOnlyGhostReturn(t *testing.T) {
	show, gap := true, float32(10)
	root := newView(func(*Cx) Element {
		col := Div().ID("col").Column().OverflowYScroll().Size(100).
			Child(Div().Height(gap).Shrink(0))
		if show {
			col.Child(Div().ID("box").Size(20).Shrink(0).Background(red).
				Exit(Fade).ExitTiming(Timing{Duration: time.Second, Easing: Linear}))
		}
		return col
	})
	h := NewHeadless(root, HeadlessOptions{Width: 100, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, root, func() { show = false })
	h.Advance(200 * time.Millisecond)
	ghost := quadOf(t, h, red)
	update(h, root, func() { show, gap = true, 120 })
	noErrors(t, h)
	assertGhostAppearance(t, quadOf(t, h, red), ghost)
}
