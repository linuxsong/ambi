package ui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func scrollbarSamples(h *Headless, id string) (generation uint64, pair scrollbarPair, repainted bool) {
	h.do(func() {
		f := h.w.presented
		generation, repainted = f.gen, f.repainted
		if f.scrollbars != nil {
			pair = f.scrollbars.axes[id]
		}
	})
	return
}

func scrollbarFixture(child Element) Element {
	return Div().Column().Child(Div().ID("scroll").Column().Width(150).Height(100).Shrink(0).
		OverflowScroll().Child(child))
}

func TestScrollbarDeadlineRepaintsAndStops(t *testing.T) {
	for _, mode := range motionModes {
		t.Run(mode.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return scrollbarFixture(Div().Width(400).Height(600).Shrink(0).Label("Scrollable content"))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, mode.mode)
			h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
			start, bars, _ := scrollbarSamples(h, "scroll")
			if bars.vertical.opacity != 1 || bars.horizontal.opacity != 1 || h.Animating() {
				t.Fatalf("overflow flash: %v/%v, animating %v", bars.vertical.opacity, bars.horizontal.opacity, h.Animating())
			}
			var views, layouts int
			var original *frame
			h.do(func() { views, layouts, original = h.w.renders, h.w.layouts, h.w.presented })
			rev := h.Rev()
			h.Advance(scrollbarIdle - time.Millisecond)
			if g, _, _ := scrollbarSamples(h, "scroll"); g != start {
				t.Fatalf("frame before cutoff: generation %d -> %d", start, g)
			}
			h.Advance(time.Millisecond)
			g, bars, repainted := scrollbarSamples(h, "scroll")
			want := float32(1)
			if mode.mode == platform.MotionInstant {
				want = 0
			}
			if g != start+1 || !repainted || bars.vertical.opacity != want || bars.horizontal.opacity != want {
				t.Fatalf("cutoff frame %d repainted=%v opacity %v/%v, target %v", g, repainted, bars.vertical.opacity, bars.horizontal.opacity, want)
			}
			if mode.mode != platform.MotionInstant {
				h.Advance(150 * time.Millisecond)
				_, bars, repainted = scrollbarSamples(h, "scroll")
				if !repainted || !close01(bars.vertical.opacity, 0.875) || !close01(bars.horizontal.opacity, 0.875) {
					t.Fatalf("ease-in fade: repainted=%v, opacity %v/%v", repainted, bars.vertical.opacity, bars.horizontal.opacity)
				}
				h.Advance(150 * time.Millisecond)
			}
			end, bars, repainted := scrollbarSamples(h, "scroll")
			if bars.vertical.opacity != 0 || bars.horizontal.opacity != 0 || !repainted || h.Animating() {
				t.Fatalf("fade endpoint: opacity %v/%v, repainted=%v, animating %v", bars.vertical.opacity, bars.horizontal.opacity, repainted, h.Animating())
			}
			h.Advance(2 * time.Second)
			if g, _, _ := scrollbarSamples(h, "scroll"); g != end || h.Rev() != rev {
				t.Fatalf("idle advanced: generation %d -> %d, semantic revision %d -> %d", end, g, rev, h.Rev())
			}
			h.do(func() {
				if h.w.renders != views || h.w.layouts != layouts || original.scrollbars.axes["scroll"].vertical.opacity != 1 || h.w.scrollbarTimer != nil {
					t.Error("fade changed build counters or old presentation, or left its wake armed")
				}
			})
			noErrors(t, h)
		})
	}
}

func TestScrollbarHeadlessActivationResumesDeadline(t *testing.T) {
	v := newView(func(*Cx) Element { return scrollbarFixture(Div().WidthFull().Height(600).Shrink(0)) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	start, _, _ := scrollbarSamples(h, "scroll")
	h.do(func() { h.w.handle.Hide() })
	h.Advance(scrollbarIdle / 2)
	h.do(func() { h.w.handle.Activate() })
	h.do(func() {
		if h.w.scrollbarTimer == nil {
			t.Error("activation before cutoff did not rearm the timer")
		}
	})
	if g, _, _ := scrollbarSamples(h, "scroll"); g != start {
		t.Fatalf("activation before cutoff produced a frame, generation %d -> %d", start, g)
	}
	h.do(func() { h.w.handle.Hide() })
	h.Advance(scrollbarIdle)
	if g, _, _ := scrollbarSamples(h, "scroll"); g != start {
		t.Fatalf("hidden window produced a frame, generation %d -> %d", start, g)
	}
	h.do(func() { h.w.handle.Activate() })
	g, bars, repainted := scrollbarSamples(h, "scroll")
	if g != start+1 || bars.vertical.opacity != 0 || !repainted || h.Animating() {
		t.Fatalf("activation after cutoff: generation %d, opacity %v, repainted %v, animating %v", g, bars.vertical.opacity, repainted, h.Animating())
	}
	noErrors(t, h)
}

func TestScrollbarRenderFailurePublishesHitSnapshot(t *testing.T) {
	clicked := 0
	v := newView(func(*Cx) Element {
		return scrollbarFixture(Div().ID("content").WidthFull().Height(600).Shrink(0).OnClick(func(*Cx) { clicked++ }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	var point Point
	var before *frame
	h.do(func() {
		before = h.w.presented
		point = before.windowThumb(before.byID.get("scroll")).Center()
		h.w.surface = &fakeSurface{err: errors.New("reject scrollbar visual frame")}
	})
	h.Advance(scrollbarIdle)
	h.do(func() {
		f := h.w.presented
		n, _ := f.scrollbarAt(f.hitTest(point), point, true)
		if f == before || n != nil || !h.w.scrollbarVisualPending {
			t.Error("render failure did not publish the new hit region and keep the visual request")
		}
		h.w.surface = nil
	})
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "reject scrollbar visual frame") {
		t.Fatalf("rejected frame errors %v", errs)
	}
	h.Advance(0)
	h.do(func() {
		w, f := h.w, h.w.presented
		if !f.repainted || f.scrollbarVisible(f.byID.get("scroll"), scrollbarVertical) || w.scrollbarVisualPending {
			t.Error("retry did not publish the hidden hit snapshot")
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: point.X, Y: point.Y})
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: point.X, Y: point.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		if sd, _, _ := w.scrollDragTarget(); sd != "" {
			t.Error("uncommitted reveal intercepted a click")
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: point.X, Y: point.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
	})
	if clicked != 1 {
		t.Fatalf("hidden track did not pass through, clicks=%d", clicked)
	}
	h.do(func() {
		w, f := h.w, h.w.presented
		if !f.scrollbarVisible(f.byID.get("scroll"), scrollbarVertical) {
			t.Error("committed reveal did not restore the track")
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: point.X, Y: point.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		if sd, _, _ := w.scrollDragTarget(); sd != "scroll" {
			t.Error("visible track did not capture the pointer")
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: point.X, Y: point.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
	})
	if clicked != 1 || len(h.Errors()) != 1 {
		t.Fatalf("visible track click: clicks %d errors %v", clicked, h.Errors())
	}
}

func TestScrollbarFadeReversesAndDragHolds(t *testing.T) {
	v := newView(func(*Cx) Element { return scrollbarFixture(Div().Width(400).Height(600).Shrink(0)) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.Advance(scrollbarIdle)
	h.Advance(200 * time.Millisecond)
	_, fading, _ := scrollbarSamples(h, "scroll")
	var point Point
	h.do(func() {
		point = h.w.presented.windowThumb(h.w.presented.byID.get("scroll")).Center()
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: point.X, Y: point.Y})
	})
	_, reversing, _ := scrollbarSamples(h, "scroll")
	if reversing.vertical.opacity != fading.vertical.opacity || !reversing.vertical.held {
		t.Fatalf("approach interrupted fade discontinuously: %v -> %v held=%v", fading.vertical.opacity, reversing.vertical.opacity, reversing.vertical.held)
	}
	h.Advance(60 * time.Millisecond)
	_, rising, _ := scrollbarSamples(h, "scroll")
	expected := fading.vertical.opacity + (1-fading.vertical.opacity)*0.875
	if !close01(rising.vertical.opacity, expected) {
		t.Fatalf("fade-in sample %v, want %v", rising.vertical.opacity, expected)
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: point.X, Y: point.Y, Button: platform.PointerButtonPrimary})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 75})
	})
	h.Advance(2 * time.Second)
	_, held, _ := scrollbarSamples(h, "scroll")
	if held.vertical.opacity != 1 || !held.vertical.held || !held.vertical.deadline.IsZero() || held.horizontal.opacity != 0 {
		t.Fatalf("drag held wrong axes: vertical %+v horizontal %+v", held.vertical, held.horizontal)
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 20, Y: 75, Button: platform.PointerButtonPrimary})
	})
	release, bars, _ := scrollbarSamples(h, "scroll")
	if bars.vertical.held || bars.vertical.deadline.IsZero() {
		t.Fatal("release did not restart idle timeout")
	}
	h.Advance(scrollbarIdle - time.Millisecond)
	if g, _, _ := scrollbarSamples(h, "scroll"); g != release {
		t.Fatal("release produced a frame before its idle cutoff")
	}
	noErrors(t, h)
}

func TestScrollbarUsesActualOffsetAndOverflow(t *testing.T) {
	height := float32(60)
	show := true
	v := newView(func(*Cx) Element {
		if !show {
			return Div()
		}
		return scrollbarFixture(Div().Width(400).Height(height).Shrink(0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	_, s, _ := scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 0 || s.horizontal.opacity != 1 {
		t.Fatal("incorrect initial overflowing axes")
	}
	h.Advance(scrollbarIdle)
	update(h, v, func() { height = 600 })
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 1 || s.horizontal.opacity != 0 {
		t.Fatal("only the newly overflowing axis should flash")
	}
	h.Advance(scrollbarIdle)
	update(h, v, func() {})
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 0 || s.horizontal.opacity != 0 {
		t.Fatal("unchanged overflow re-flashed on build")
	}
	testScrollTo(h, v, "scroll", 90, ScrollOptions{Smooth: true})
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 1 || s.horizontal.opacity != 0 {
		t.Fatal("the A1 offset should wake only its moving axis")
	}
	deadline := s.vertical.deadline
	h.Advance(600 * time.Millisecond)
	testScrollTo(h, v, "scroll", 90, ScrollOptions{})
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.deadline != deadline {
		t.Fatal("no-op program scroll postponed deadline")
	}
	update(h, v, func() { show = false })
	h.do(func() {
		if len(h.w.presented.scrollbars.axes) != 0 || h.w.scrollbarTimer != nil {
			t.Error("removed scroll container retained visibility or a timer")
		}
	})
	update(h, v, func() { show = true })
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 1 || s.horizontal.opacity != 1 {
		t.Fatal("re-created container inherited prior visibility")
	}
	noErrors(t, h)
}

func TestScrollbarClipKeepsOverflowHistory(t *testing.T) {
	v := newView(func(*Cx) Element {
		inner := Div().ID("inner").Column().Height(60).Shrink(0).OverflowYScroll().Child(Div().Height(380).Shrink(0))
		outer := Div().ID("outer").Column().Width(150).Height(100).Shrink(0).OverflowYScroll().
			Child(inner, Div().Height(350).Shrink(0))
		return Div().Column().Child(outer)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	_, initial, _ := scrollbarSamples(h, "outer/inner")
	if initial.vertical.opacity != 1 {
		t.Fatal("inner scrollbar did not appear")
	}
	testScrollTo(h, v, "outer", 200, ScrollOptions{})
	h.Advance(scrollbarIdle)
	testScrollTo(h, v, "outer", 0, ScrollOptions{})
	_, revealed, _ := scrollbarSamples(h, "outer/inner")
	if revealed.vertical.opacity != 0 || !revealed.vertical.fade.init {
		t.Fatalf("clipping changed overflow history: %+v", revealed.vertical)
	}
	noErrors(t, h)
}

func TestScrollbarPolicySwitchKeepsZoomedDrag(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ContentTransform(Transform{Scale: 1.5}).Child(
			scrollbarFixture(Div().WidthFull().Height(600).Shrink(0)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var p Point
	var viewport Size
	measureWidth := func(want float32) {
		t.Helper()
		h.do(func() {
			f := h.w.presented
			n := f.byID.get("scroll")
			th := h.w.app.theme.BorderStrong
			for _, q := range f.scene.Quads {
				if q.Fill.R == th.R && q.Fill.G == th.G && q.Fill.B == th.B && q.Fill.A > 0 {
					if !close01(q.Bounds.W, want*n.zoom*f.scale) {
						t.Errorf("thumb width %v, expected %v logical px at zoom %v", q.Bounds.W, want, n.zoom)
					}
					return
				}
			}
			t.Error("no zoomed thumb")
		})
	}
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("scroll")
		p, viewport = f.windowThumb(n).Center(), n.viewport(f.scale)
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
	})
	measureWidth(5) // unknown policy preserves the existing fallback
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAlways) })
	measureWidth(8)
	h.do(func() {
		w := h.w
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary})
		w.app.setScrollbarPreference(platform.ScrollbarAutoHide)
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 30, Y: 60})
	})
	h.Advance(2 * time.Second)
	measureWidth(8)
	h.do(func() {
		w := h.w
		f := w.presented
		if sd, _, _ := w.scrollDragTarget(); sd != "scroll" || w.scrollbarTimer != nil || f.byID.get("scroll").viewport(f.scale) != viewport {
			t.Error("auto policy interrupted drag or changed its viewport")
		}
		w.app.setScrollbarPreference(platform.ScrollbarAlways)
	})
	measureWidth(8)
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 30, Y: 60, Button: platform.PointerButtonPrimary})
	})
	measureWidth(5)
	start, _, _ := scrollbarSamples(h, "scroll")
	h.Advance(2 * time.Second)
	h.do(func() {
		if f := h.w.presented; f.gen != start || f.scrollbars != nil || !f.scrollbarVisible(f.byID.get("scroll"), scrollbarVertical) || h.w.scrollbarTimer != nil {
			t.Error("always policy left idle sampling or hid the overflowing axis")
		}
	})
	noErrors(t, h)
}

func TestScrollbarKeyboardAndAgentUsePlacedOffset(t *testing.T) {
	v := newView(func(*Cx) Element {
		leaf := Div().ID("target").Size(20).Absolute().Top(500).Label("Target")
		n := Div().ID("scroll").Column().Height(100).Width(150).Shrink(0).OverflowYScroll().Focusable().
			Child(Div().Height(680).WidthFull().Shrink(0).Child(leaf))
		return Div().Column().Child(n)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Focus("scroll")
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.Advance(scrollbarIdle + time.Second)
	must(t, h.Press("down"))
	_, s, _ := scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 0 || !s.vertical.deadline.IsZero() {
		t.Fatal("key intent woke a scrollbar before movement")
	}
	h.Advance(20 * time.Millisecond)
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.deadline.IsZero() || s.vertical.fade.to[0] != 1 || placedScroll(h, "scroll").Y <= 0 {
		t.Fatal("keyboard's placed offset did not start the fade-in")
	}
	h.Advance(time.Second)
	h.Advance(scrollbarIdle + time.Second)
	setTestMotionMode(h, platform.MotionInstant)
	c := h.Agent()
	_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "scroll/target", Op: agent.OpScrollTo})
	must(t, err)
	_, s, _ = scrollbarSamples(h, "scroll")
	if s.vertical.opacity != 1 || placedScroll(h, "scroll").Y != 420 {
		t.Fatal("Agent's placed offset did not reveal the scrollbar")
	}
	noErrors(t, h)
}

func TestScrollbarCutoffSharesColorRepaint(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().Row().Child(
			scrollbarFixture(Div().WidthFull().Height(600).Shrink(0)),
			Button("button", "Hover"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	p, err := h.center("button")
	must(t, err)
	var layouts int
	h.do(func() {
		w := h.w
		layouts = w.layouts
		*w.app.clock = w.app.clock.Add(scrollbarIdle)
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
		w.app.runTimers()
	})
	h.do(func() {
		f := h.w.presented
		if !f.repainted || h.w.layouts != layouts || len(f.colorTargets) == 0 || !f.scrollbars.moving {
			t.Error("the cutoff did not share the current color repaint")
		}
	})
	h.Advance(60 * time.Millisecond)
	_, s, painted := scrollbarSamples(h, "scroll")
	if !painted || s.vertical.opacity >= 1 || s.vertical.opacity <= 0 {
		t.Fatalf("running color repaint froze scrollbar, sample %v", s.vertical.opacity)
	}
	noErrors(t, h)
}

// windowScrollbar, windowHScrollbar, windowThumb and windowHThumb return
// n's tracks and thumbs in window coordinates (f: the presented frame).
func (f *frame) windowScrollbar(n *node) (Rect, bool) {
	g := f.window(n)
	r, ok := n.scrollbar(g.visible())
	return g.rect(r), ok
}

func (f *frame) windowHScrollbar(n *node) (Rect, bool) {
	g := f.window(n)
	r, ok := n.hScrollbar(g.visible())
	return g.rect(r), ok
}

func (f *frame) windowThumb(n *node) Rect {
	g := f.window(n)
	return g.rect(n.thumb(g.visible()))
}

func (f *frame) windowHThumb(n *node) Rect {
	g := f.window(n)
	return g.rect(n.hThumb(g.visible()))
}

func scrollbarThumbCount(h *Headless) (count int) {
	h.do(func() {
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == toSceneColor(h.app.theme.BorderStrong, 0.8) {
				count++
			}
		}
	})
	return
}

func TestTableScrollbarCorner(t *testing.T) {
	for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		rows := tableRows(200)
		hide := false
		v := newView(func(*Cx) Element {
			table := testTable(rows).ScrollbarVisibility(ScrollbarVisibilityVisible)
			if hide {
				table.ScrollbarVisibilityX(ScrollbarVisibilityHidden)
			}
			return table
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 300, LayoutDirection: dir})
		t.Cleanup(h.Close)
		x, dx := float32(195), float32(40)
		if dir == LayoutDirectionRightToLeft {
			x, dx = 5, -40
		}
		check := func(id string, axis scrollbarAxis) {
			t.Helper()
			h.do(func() {
				f, p := h.w.presented, Point{x, 295}
				for _, visibleOnly := range []bool{false, true} {
					n, a := f.scrollbarAt(f.hitTest(p), p, visibleOnly)
					if n == nil || n.id != id || a != axis {
						t.Errorf("at %v (visibleOnly=%t) got %s axis %d, want %s axis %d", p, visibleOnly, nodeName(n), a, id, axis)
					}
				}
			})
		}
		wheelAt(t, h, "t", 100, 100, platform.ScrollEvent{DX: dx, Precise: true})
		check("t", scrollbarHorizontal) // over the empty vertical track
		testScrollTo(h, v, "t/rows", 4000, ScrollOptions{})
		check("t", scrollbarHorizontal) // both thumbs, outer painted last
		h.Drag(x, 295, x-2*dx, 295)
		if p := placedScroll(h, "t"); p.X != 0 {
			t.Errorf("corner drag did not move the horizontal thumb: %v", p)
		}
		check("t/rows", scrollbarVertical) // over the empty horizontal track
		wheelAt(t, h, "t", 100, 100, platform.ScrollEvent{DX: dx, Precise: true})
		update(h, v, func() { hide = true })
		check("t/rows", scrollbarVertical)
		noErrors(t, h)
	}
}

func TestScrollbarVisibilityTracks(t *testing.T) {
	for _, direction := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		var x, y ScrollbarVisibility
		clicks := 0
		v := newView(func(*Cx) Element {
			content := Div().ID("content").Width(400).Height(600).Shrink(0).OnClick(func(*Cx) { clicks++ })
			scroll := Div().ID("scroll").Column().Width(150).Height(100).Shrink(0).OverflowScroll().
				ScrollbarVisibilityX(x).ScrollbarVisibilityY(y).Child(content)
			return Div().Column().LayoutDirection(direction).ContentTransform(Transform{Scale: 1.25}).Child(scroll)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, ManualClock: true, verifyIncremental: true})
		h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
		var verticalPoint, horizontalPoint Point
		h.do(func() {
			f := h.w.presented
			n := f.byID.get("scroll")
			verticalPoint, horizontalPoint = f.windowThumb(n).Center(), f.windowHThumb(n).Center()
		})
		rev, original := h.Rev(), h.Find("scroll")
		for _, axis := range []scrollbarAxis{scrollbarVertical, scrollbarHorizontal} {
			point := verticalPoint
			if axis == scrollbarHorizontal {
				point = horizontalPoint
			}
			h.do(func() {
				if axis == scrollbarVertical {
					x, y = ScrollbarVisibilityAutomatic, ScrollbarVisibilityHidden
				} else {
					x, y = ScrollbarVisibilityHidden, ScrollbarVisibilityAutomatic
				}
				h.w.invalidate(v)
			})
			if got := scrollbarThumbCount(h); got != 1 {
				t.Errorf("direction %v, hidden axis %v: drew %d thumbs, want 1", direction, axis, got)
			}
			h.do(func() {
				f := h.w.presented
				n := f.byID.get("scroll")
				vis := f.visible(n)
				if _, ok := n.scrollbarTrack(axis, vis); ok {
					t.Errorf("direction %v: hidden axis %v has a track", direction, axis)
				}
				if axis == scrollbarVertical {
					track, ok := n.hScrollbar(vis)
					visible := n.paddingBox().Intersect(vis)
					if !ok || track.Width != visible.Width || track.X != visible.X || track.Height != scrollbarSize*1.25 {
						t.Errorf("direction %v: horizontal corner or zoom is wrong: track %v vs box %v", direction, track, visible)
					}
				}
				for _, phase := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
					var btn platform.PointerButton
					if phase == platform.PointerDown || phase == platform.PointerUp {
						btn = platform.PointerButtonPrimary
					}
					h.w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: point.X, Y: point.Y, Button: btn, Clicks: 1})
				}
				if sd, _, _ := h.w.scrollDragTarget(); sd != "" || h.w.scrollbarHover(f).id != "" {
					t.Error("hidden track captured a press or proximity")
				}
			})
			n := h.Find("scroll")
			if h.Rev() != rev || n.Bounds != original.Bounds || n.Role != original.Role || !slices.Equal(n.Actions, original.Actions) {
				t.Error("scrollbar visibility changed the scroll container's semantics")
			}
		}
		if clicks != 2 {
			t.Errorf("direction %v: %d clicks reached content, want 2", direction, clicks)
		}
		noErrors(t, h)
		h.Close()
	}
}

func TestScrollbarVisibilityStateAndDrag(t *testing.T) {
	hide := false
	v := newView(func(*Cx) Element {
		return scrollbarFixture(Div().Width(400).Height(600).Shrink(0)).(*DivElement).
			Child(Div().ID("probe").Width(150).Height(100).Shrink(0).OverflowScroll().
				ScrollbarVisibilityX(ScrollbarVisibilityHidden).
				ScrollbarVisibilityY(ScrollbarVisibilityVisible).
				HoverStyle(func(s *Style) {
					if hide {
						s.ScrollbarVisibilityY(ScrollbarVisibilityHidden)
					}
				}).
				Child(Div().Width(400).Height(600).Shrink(0)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 230, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.do(func() {
		n := h.w.presented.byID.get("probe")
		p := h.w.presented.windowThumb(n).Center()
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary})
		if sd, _, _ := h.w.scrollDragTarget(); sd != n.id {
			t.Error("forced-visible axis could not start a drag")
		}
		hide = true
		h.w.invalidate(v)
	})
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("probe")
		if sd, _, _ := h.w.scrollDragTarget(); sd != "" || f.scrollbars.held(n.id, scrollbarVertical) || f.scrollbars.axes[n.id] != (scrollbarPair{}) {
			t.Error("switching to Hidden did not discard the drag, hover and fade")
		}
		if _, ok := f.windowHScrollbar(n); ok {
			t.Error("vertical state refinement lost the horizontal Hidden declaration")
		}
		if n.style.scrollbarVisibilityAt(scrollbarVertical) != ScrollbarVisibilityHidden {
			t.Error("vertical state refinement did not apply")
		}
	})
	noErrors(t, h)
}

func TestScrollbarVisibilityVisibleThenAutomatic(t *testing.T) {
	mode := ScrollbarVisibilityVisible
	v := newView(func(*Cx) Element {
		return Div().ID("scroll").Column().OverflowScroll().ScrollbarVisibility(mode).
			Child(Div().Width(400).Height(600).Shrink(0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	gen, state, _ := scrollbarSamples(h, "scroll")
	h.Advance(3 * time.Second)
	h.do(func() {
		if h.w.scrollbarTimer != nil {
			t.Error("forced-visible axes armed an idle timer")
		}
	})
	if now, _, _ := scrollbarSamples(h, "scroll"); now != gen || state != (scrollbarPair{}) || scrollbarThumbCount(h) != 2 {
		t.Fatal("forced-visible axes did not remain fully opaque without sampling or frames")
	}
	h.do(func() {
		mode = ScrollbarVisibilityAutomatic
		h.w.invalidate(v)
	})
	_, state, _ = scrollbarSamples(h, "scroll")
	if state.vertical.opacity != 1 || state.horizontal.opacity != 1 || state.vertical.deadline.IsZero() {
		t.Fatalf("return to Automatic did not begin the idle wait: %+v", state)
	}
	h.Advance(scrollbarIdle + time.Second)
	if scrollbarThumbCount(h) != 0 || h.Animating() {
		t.Fatal("Automatic did not fade after the idle wait")
	}
	h.do(func() { mode = ScrollbarVisibilityHidden; h.w.invalidate(v) })
	h.do(func() { mode = ScrollbarVisibilityAutomatic; h.w.invalidate(v) })
	if scrollbarThumbCount(h) != 2 {
		t.Fatal("return from Hidden did not display newly available tracks")
	}
	noErrors(t, h)
}

func TestScrollbarVisibilityHiddenScrollEntryPoints(t *testing.T) {
	var updates int
	var listRef Ref
	rows := tableRows(200)
	v := newView(func(*Cx) Element {
		content := Div().Height(700).WidthFull().Shrink(0).
			Child(Div().ID("end").Label("End").Absolute().Top(550).Size(20))
		return Div().Column().Child(
			Div().ID("scroll").Width(150).Height(100).Shrink(0).Column().Focusable().OverflowYScroll().
				ScrollbarVisibility(ScrollbarVisibilityHidden).Child(content).OnScroll(func(*Cx, ScrollInfo) { updates++ }),
			List("list", Slice(rows, tableKey), func(_ *Cx, r tableRow, _ int) Element { return Text(r.name) }).
				RowHeight(20).Height(80).Ref(&listRef).ScrollbarVisibilityY(ScrollbarVisibilityHidden),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	cx := &Cx{w: h.w, view: v}
	checkScroll := func(name string, action func()) {
		t.Helper()
		before := placedScroll(h, "scroll")
		notified := updates
		action()
		if after := placedScroll(h, "scroll"); after == before || updates == notified {
			t.Errorf("%s changed neither offset nor OnScroll as expected: %v -> %v, calls %d -> %d",
				name, before, after, notified, updates)
		}
		if _, state, _ := scrollbarSamples(h, "scroll"); state != (scrollbarPair{}) || scrollbarThumbCount(h) != 0 {
			t.Errorf("%s drew or sampled a Hidden scrollbar", name)
		}
	}
	checkScroll("wheel", func() { must(t, h.Scroll("scroll", 40)) })
	h.Focus("scroll")
	checkScroll("keyboard", func() { must(t, h.Press("down")) })
	checkScroll("ScrollTo", func() { h.do(func() { cx.ScrollTo("scroll", 120, ScrollOptions{}) }) })
	checkScroll("ScrollIntoView", func() { h.do(func() { cx.ScrollIntoView("scroll/end", ScrollOptions{}) }) })
	h.do(func() { listRef.ScrollToIndex(cx, 100, ScrollOptions{}) })
	if placedScroll(h, "list").Y <= 0 || scrollbarThumbCount(h) != 0 {
		t.Error("ScrollToIndex did not scroll the hidden List without drawing a thumb")
	}
	h.do(func() { cx.ScrollTo("scroll", 0, ScrollOptions{}) })
	checkScroll("Agent scroll_to", func() {
		c := h.Agent()
		_, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
		must(t, err)
		obs, err := c.Observe(agent.ObserveParams{})
		must(t, err)
		_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "scroll/end", Op: agent.OpScrollTo})
		must(t, err)
	})
	noErrors(t, h)
}

func TestFlashScrollbarsRepaintsAndStops(t *testing.T) {
	for _, mode := range motionModes {
		t.Run(mode.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				return scrollbarFixture(Div().Width(400).Height(600).Shrink(0))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, mode.mode)
			h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
			h.Advance(scrollbarIdle + time.Second)
			var renders, layouts int
			accepted := time.Time{}
			h.do(func() {
				renders, layouts = h.w.renders, h.w.layouts
				accepted = h.app.now()
				(&Cx{w: h.w, view: v}).FlashScrollbars("scroll")
			})
			_, flashed, repainted := scrollbarSamples(h, "scroll")
			if !repainted || !flashed.vertical.deadline.Equal(accepted.Add(scrollbarIdle)) || flashed.horizontal.deadline != flashed.vertical.deadline {
				t.Fatalf("flash did not repaint with the same deadline on both axes: %+v", flashed)
			}
			if mode.mode == platform.MotionInstant {
				if flashed.vertical.opacity != 1 || h.Animating() {
					t.Fatal("instant flash did not snap to opaque and wait")
				}
			} else {
				h.Advance(60 * time.Millisecond)
				_, rising, _ := scrollbarSamples(h, "scroll")
				if rising.vertical.opacity <= 0 || rising.vertical.opacity >= 1 || rising.horizontal.opacity != rising.vertical.opacity {
					t.Fatal("flash did not fade in on both axes")
				}
			}
			h.do(func() {
				*h.app.clock = accepted.Add(scrollbarIdle - time.Millisecond)
				h.app.runTimers()
			})
			prior, bars, _ := scrollbarSamples(h, "scroll")
			if bars.vertical.fade.to[0] != 1 {
				t.Fatal("flash began hiding before 800 ms")
			}
			h.Advance(time.Millisecond)
			gen, bars, repainted := scrollbarSamples(h, "scroll")
			if gen <= prior || bars.vertical.fade.to[0] != 0 || !repainted {
				t.Fatal("expiration did not start a repaint fade")
			}
			h.Advance(time.Second)
			gen, bars, _ = scrollbarSamples(h, "scroll")
			h.Advance(time.Second)
			if now, _, _ := scrollbarSamples(h, "scroll"); now != gen || bars.vertical.opacity != 0 || h.Animating() {
				t.Fatal("flash did not end at zero frames without rebuilding")
			}
			h.do(func() {
				if h.w.renders != renders || h.w.layouts != layouts {
					t.Error("flash rebuilt views or layout")
				}
			})
			noErrors(t, h)
		})
	}
}

func TestFlashScrollbarsNoEffect(t *testing.T) {
	for _, tc := range []struct {
		name       string
		preference platform.ScrollbarPreference
		visibility ScrollbarVisibility
		height     float32
		clipped    bool
	}{
		{name: "system always", preference: platform.ScrollbarAlways, height: 400},
		{name: "forced visible", preference: platform.ScrollbarAutoHide, visibility: ScrollbarVisibilityVisible, height: 400},
		{name: "hidden", preference: platform.ScrollbarAutoHide, visibility: ScrollbarVisibilityHidden, height: 400},
		{name: "no overflow", preference: platform.ScrollbarAutoHide, height: 30},
		{name: "clipped", preference: platform.ScrollbarAutoHide, height: 400, clipped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element {
				scroll := Div().ID("scroll").Width(150).Height(100).Shrink(0).Column().OverflowYScroll().
					ScrollbarVisibilityY(tc.visibility).Child(Div().Height(tc.height).WidthFull().Shrink(0))
				if tc.clipped {
					scroll.Absolute().Top(110)
				}
				return Div().Column().Child(Div().Column().Width(150).Height(100).Shrink(0).OverflowHidden().Child(scroll))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.setScrollbarPreference(tc.preference) })
			initial := scrollbarThumbCount(h)
			h.do(func() { (&Cx{w: h.w, view: v}).FlashScrollbars("scroll") })
			gen, _, _ := scrollbarSamples(h, "scroll")
			h.Advance(2 * time.Second)
			if now, _, _ := scrollbarSamples(h, "scroll"); now != gen || h.Animating() || scrollbarThumbCount(h) != initial {
				t.Fatalf("no-effect flash changed the picture or scheduled more frames: generation %d -> %d, thumbs %d -> %d", gen, now, initial, scrollbarThumbCount(h))
			}
			h.do(func() {
				if len(h.w.scrollbarFlashes) != 0 || h.w.scrollbarTimer != nil {
					t.Error("no-effect flash left a request or timer pending")
				}
			})
			noErrors(t, h)
		})
	}
}

func TestFlashScrollbarsNextFrameAndErrors(t *testing.T) {
	var ref, absent Ref
	shown := false
	v := newView(func(*Cx) Element {
		root := Div().Column().Child(
			Button("show", "Show").OnClick(func(cx *Cx) {
				shown = true
				ref.FlashScrollbars(cx)
			}),
			Button("errors", "Errors").OnClick(func(cx *Cx) {
				cx.FlashScrollbars("missing")
				cx.FlashScrollbars("show")
				absent.FlashScrollbars(cx)
			}),
		)
		if shown {
			root.Child(Div().ID("new").Ref(&ref).Column().Height(90).Shrink(0).OverflowYScroll().
				Child(Div().Height(300).Shrink(0)))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	must(t, h.Click("show"))
	noErrors(t, h)
	h.Advance(scrollbarIdle)
	h.do(func() { ref.FlashScrollbars(&Cx{w: h.w, view: v}) })
	if _, s, repainted := scrollbarSamples(h, "new"); s.vertical.opacity != 1 || !repainted {
		t.Fatalf("existing Ref did not flash the newly attached container: opacity %v, repainted %v", s.vertical.opacity, repainted)
	}
	must(t, h.Click("errors"))
	if errs := h.Errors(); len(errs) != 3 || !strings.Contains(errs[0].Error(), "FlashScrollbars:") ||
		!strings.Contains(errs[0].Error(), "missing") || !strings.Contains(errs[1].Error(), "not a scroll container") ||
		!strings.Contains(errs[2].Error(), "Ref") {
		t.Fatalf("invalid flash requests reported %v", errs)
	}
	h.Advance(time.Second)
	if len(h.Errors()) != 3 {
		t.Fatal("flash request errors were reported again")
	}
}

func TestFlashScrollbarsSurvivesRejectedFrame(t *testing.T) {
	for _, failure := range []string{"build", "present"} {
		t.Run(failure, func(t *testing.T) {
			broken := false
			v := newView(func(*Cx) Element {
				if broken {
					return Div().Child(Div().ID("duplicate"), Div().ID("duplicate"))
				}
				return scrollbarFixture(Div().Width(400).Height(600).Shrink(0))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, platform.MotionInstant)
			h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
			h.Advance(scrollbarIdle)
			var before *frame
			h.do(func() {
				w := h.w
				before = w.presented
				if failure == "build" {
					broken = true
					w.invalidate(v)
				} else {
					w.surface = &fakeSurface{err: errors.New("rejected flash")}
				}
				(&Cx{w: w, view: v}).FlashScrollbars("scroll")
			})
			h.do(func() {
				w := h.w
				if (w.presented == before) != (failure == "build") || len(w.scrollbarFlashes) != 1 || !w.scrollbarVisualPending {
					t.Error("failure published the wrong frame or consumed the flash")
				}
				if failure == "build" {
					broken = false
					w.invalidate(v)
				} else {
					w.surface = nil
				}
			})
			h.Advance(0)
			_, s, _ := scrollbarSamples(h, "scroll")
			if s.vertical.opacity != 1 || s.horizontal.opacity != 1 || len(h.Errors()) != 1 {
				t.Fatalf("retry failed to show both axes after one reported error: %+v, %v", s, h.Errors())
			}
			h.do(func() {
				if len(h.w.scrollbarFlashes) != 0 || h.w.scrollbarVisualPending {
					t.Error("retry did not consume the flash")
				}
			})
		})
	}
}

func TestFlashScrollbarsWhileHiddenQueuesOnce(t *testing.T) {
	v := newView(func(*Cx) Element {
		return scrollbarFixture(Div().Width(400).Height(600).Shrink(0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 170, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	h.Advance(scrollbarIdle)
	h.do(func() { h.w.surface, h.w.platHidden = &fakeSurface{}, true })
	for range 20 {
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			cx.FlashScrollbars("scroll")
			cx.FlashScrollbars("missing")
			h.w.invalidate(v)
		})
		h.Advance(0)
	}
	h.do(func() {
		if n := len(h.w.scrollbarFlashes); n != 2 {
			t.Errorf("hidden window queued %d flash requests, want 2", n)
		}
		h.w.surface, h.w.platHidden = nil, false
		h.w.resumeScrollbars()
	})
	h.Advance(0)
	if _, s, _ := scrollbarSamples(h, "scroll"); s.vertical.opacity != 1 || len(h.Errors()) != 1 {
		t.Fatalf("resume did not flash once with one reported error: %+v, %v", s, h.Errors())
	}
	h.do(func() {
		if len(h.w.scrollbarFlashes) != 0 {
			t.Error("resume did not consume the queued flashes")
		}
	})
}
