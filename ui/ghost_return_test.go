package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

func assertGhostAppearance(t *testing.T, got, want scene.Quad) {
	t.Helper()
	a, b := got.Bounds, want.Bounds
	if !close01(got.Fill.A, want.Fill.A) || !close01(a.X, b.X) || !close01(a.Y, b.Y) || !close01(a.W, b.W) || !close01(a.H, b.H) {
		t.Fatalf("appearance: alpha %v at %+v, want %v at %+v", got.Fill.A, a, want.Fill.A, b)
	}
}

func TestGhostReturn(t *testing.T) {
	for _, enter := range []bool{true, false} {
		name := "exit-only"
		if enter {
			name = "enter-and-exit"
		}
		t.Run(name, func(t *testing.T) {
			show, fail := true, false
			clicked := 0
			root := newView(func(cx *Cx) Element {
				col := Div().ID("root").Column().Child(Div().Height(40))
				if show {
					target := Div().ID("target").Width(100).Height(40).Background(red).Label("Target").Focusable().
						OnClick(func(cx *Cx) { clicked++ }).EffectOrigin(0.25, 0.75).
						Exit(Motion{X: 20, Y: -10, Scale: 0.5}).ExitTiming(Timing{Duration: 100 * time.Millisecond, Easing: Linear})
					if enter {
						target.Enter(Motion{X: -50, Scale: 0.2}).EnterTiming(Timing{Duration: 60 * time.Millisecond, Delay: 20 * time.Millisecond, Easing: Linear})
					}
					col.Child(target)
				}
				return col.Child(Canvas(func(p *Painter) {
					if fail {
						panic("fail after sampling")
					}
				}).Size(20))
			})
			th := LightTheme()
			th.EasingEnter = Linear
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.do(func() { h.app.SetTheme(th) })
			full := quadOf(t, h, red)
			update(h, root, func() { show = false })
			h.Advance(50 * time.Millisecond)
			ghost := quadOf(t, h, red)
			if !close01(ghost.Fill.A, 0.5) || ghost.Bounds.W != 75 || h.Find("root/target") != nil {
				t.Fatalf("halfway ghost: %+v", ghost)
			}
			noErrors(t, h)
			update(h, root, func() {
				// Sample the putative return at a time later than the most
				// recent presentation. Painting fails after motion sampling.
				*h.app.clock = h.app.clock.Add(10 * time.Millisecond)
				show, fail = true, true
			})
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "fail after sampling") {
				t.Fatalf("expected the deliberate paint failure, got %v", errs)
			}
			assertGhostAppearance(t, quadOf(t, h, red), ghost)
			if h.Find("root/target") != nil {
				t.Fatal("the failed frame published the returning element")
			}
			update(h, root, func() {
				*h.app.clock = h.app.clock.Add(10 * time.Millisecond)
				fail = false
			})
			assertGhostAppearance(t, quadOf(t, h, red), ghost)
			if h.Find("root/target") == nil {
				t.Fatal("returning appearance delayed semantics")
			}
			h.ClickAt(2, 42)
			if clicked != 1 {
				t.Fatal("returning appearance changed the final hit region")
			}
			if enter {
				h.Advance(20 * time.Millisecond)
				assertGhostAppearance(t, quadOf(t, h, red), ghost)
				h.Advance(30 * time.Millisecond)
			} else {
				h.Advance(50 * time.Millisecond)
			}
			halfway := quadOf(t, h, red)
			if !close01(halfway.Fill.A, 0.75) || !close01(halfway.Bounds.W, 87.5) {
				t.Fatalf("halfway return: %+v", halfway)
			}
			update(h, root, func() { show = false })
			assertGhostAppearance(t, quadOf(t, h, red), halfway)
			h.Advance(40 * time.Millisecond)
			secondGhost := quadOf(t, h, red)
			update(h, root, func() { show = true })
			assertGhostAppearance(t, quadOf(t, h, red), secondGhost)
			h.Advance(100 * time.Millisecond)
			assertGhostAppearance(t, quadOf(t, h, red), full)
			if h.Animating() || len(h.Errors()) != 1 {
				t.Fatalf("after return: animating %v, errors %v", h.Animating(), h.Errors())
			}
		})
	}
}

func TestGhostReturnListKey(t *testing.T) {
	rows := []rowItem{{id: 1}, {id: 2}, {id: 3}}
	v := newView(func(cx *Cx) Element {
		list := List("list", Slice(rows, rowKey), func(cx *Cx, row rowItem, i int) Element {
			item := Div().Height(36)
			if row.id == 2 {
				item.Background(red).Enter(Fade).Exit(Motion{X: 8, Scale: 0.8}).Transition(100 * time.Millisecond).Ease(Linear)
			}
			return item
		}).RowHeight(36).Grow(1)
		return Div().ID("root").Column().SizeFull().Child(list)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { rows = []rowItem{{id: 1}, {id: 3}} })
	h.Advance(40 * time.Millisecond)
	ghost := quadOf(t, h, red)
	update(h, v, func() { rows = []rowItem{{id: 1}, {id: 3}, {id: 2}} })
	assertGhostAppearance(t, quadOf(t, h, red), ghost)
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	if q := quadOf(t, h, red); q.Fill.A != 1 || q.Bounds.Y != 72 || h.Animating() {
		t.Fatalf("returned List row: %+v, animating %v", q, h.Animating())
	}
}
