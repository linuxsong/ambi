package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGridViewCursorRingHandover(t *testing.T) {
	v := newView(func(*Cx) Element {
		return GridView("grid", gridTestModel([]string{"a", "b"}), gridTestText).Width(120).Height(40).CellSize(60, 40)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 140, Height: 60, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	theme := LightTheme()
	theme.DurationFast, theme.EasingExit = 80*time.Millisecond, Linear
	h.Run(func(a *App) { a.SetTheme(theme) })
	ring := func(id string) float32 {
		r := mustBounds(t, h, id)
		for _, q := range h.w.presented.scene.Quads {
			c := q.BorderColor
			if q.Bounds.X == r.X+1 && q.Bounds.Y == r.Y+1 && c.R == theme.Focus.R && c.G == theme.Focus.G && c.B == theme.Focus.B {
				return c.A
			}
		}
		return 0
	}
	h.Focus("grid")
	must(t, h.Press("right"))
	rev := h.Rev()
	for _, want := range []float32{1, 0.5, 0} {
		if old, next := ring("grid/a"), ring("grid/b"); !close01(old, want*theme.Focus.A) || next != theme.Focus.A {
			t.Fatalf("cursor handover: old %v, next %v; want %v, %v", old, next, want*theme.Focus.A, theme.Focus.A)
		}
		if !h.Find("grid/b").Focused || h.Rev() != rev {
			t.Fatal("cursor animation changed the published focus or semantic revision")
		}
		if want != 0 {
			h.Advance(40 * time.Millisecond)
		}
	}
	if h.Animating() {
		t.Fatal("cursor fade left the animation clock running")
	}
	noErrors(t, h)
}

func TestGridViewAutoHideScrollbarHit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cellWidth   float32
		items       int
		horizontal  bool
		vertical    bool
		pressedAxis scrollbarAxis
	}{
		{"vertical", 60, 12, false, true, scrollbarVertical},
		{"horizontal", 180, 2, true, false, scrollbarHorizontal},
		{"both/horizontal", 180, 12, true, true, scrollbarHorizontal},
		{"both/vertical", 180, 12, true, true, scrollbarVertical},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := -1
			v := newView(func(*Cx) Element {
				g := GridView("grid", gridTestModel(gridTestItems(tc.items)), gridTestText).Width(120).Height(72).
					CellSize(tc.cellWidth, 36).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i })
				if tc.horizontal {
					g.OverflowScroll()
				}
				return Div().Column().Child(g)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 150, Height: 100, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, platform.MotionInstant)
			h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
			_, bars, _ := scrollbarSamples(h, "grid")
			if (bars.horizontal.opacity == 1) != tc.horizontal || (bars.vertical.opacity == 1) != tc.vertical {
				t.Fatalf("initial scrollbar flash: horizontal %g, vertical %g", bars.horizontal.opacity, bars.vertical.opacity)
			}
			h.Advance(scrollbarIdle)
			_, bars, _ = scrollbarSamples(h, "grid")
			if bars.vertical.opacity != 0 || bars.horizontal.opacity != 0 {
				t.Fatalf("scrollbars still visible after idle: %+v", bars)
			}
			w, f := h.w, h.w.presented
			n := f.byID.get("grid")
			track, ok := n.scrollbarTrack(tc.pressedAxis, f.visible(n))
			if !ok {
				t.Fatal("test grid has no scroll track on the pressed axis")
			}
			p := track.Center()
			hit := f.gridCellOf(f.hitTest(p), nil)
			if hit == nil {
				t.Fatal("no cell beneath hidden scrollbar")
			}
			h.do(func() {
				// A click before proximity has produced a frame still sees
				// the hidden scrollbar of the last presentation.
				for _, phase := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
					var btn platform.PointerButton
					if phase == platform.PointerDown || phase == platform.PointerUp {
						btn = platform.PointerButtonPrimary
					}
					w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Clicks: 1})
				}
			})
			if selected != hit.attrs.index {
				t.Fatalf("hidden scrollbar intercepted click on cell %d: selection %d", hit.attrs.index, selected)
			}
			_, bars, _ = scrollbarSamples(h, "grid")
			if (bars.horizontal.opacity > 0) != (tc.pressedAxis == scrollbarHorizontal) ||
				(bars.vertical.opacity > 0) != (tc.pressedAxis == scrollbarVertical) {
				t.Fatalf("proximity revealed the wrong axes: horizontal %g, vertical %g", bars.horizontal.opacity, bars.vertical.opacity)
			}
			h.do(func() {
				w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
				if sd, sdX, _ := w.scrollDragTarget(); sd != "grid" || sdX != (tc.pressedAxis == scrollbarHorizontal) {
					t.Error("visible scrollbar did not capture on its own axis")
				}
				w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
			})
			noErrors(t, h)
		})
	}
}
