package ui

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type dragThresholdProbeWindow struct {
	platform.Window
	threshold float32
}

func (p *dragThresholdProbeWindow) DragThreshold() float32 { return p.threshold }

func TestWindowDragThresholdOverrideAndFallback(t *testing.T) {
	v := newView(func(*Cx) Element { return Div().SizeFull() })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	h.SetSystemPreferences(SystemPreferences{DragThreshold: 9, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	var got float32
	h.do(func() { got = h.w.dragThreshold() })
	if got != 9 {
		t.Fatalf("fallback dragThreshold = %v, want 9", got)
	}

	probe := &dragThresholdProbeWindow{Window: h.w.plat, threshold: 14}
	h.do(func() {
		orig := h.w.plat
		defer func() { h.w.plat = orig }()
		h.w.plat = probe

		if th := h.w.dragThreshold(); th != 14 {
			t.Errorf("window dragThreshold = %v, want 14", th)
		}
		probe.threshold = 200
		if th := h.w.dragThreshold(); th != maxDragThreshold {
			t.Errorf("clamped high dragThreshold = %v, want %v", th, maxDragThreshold)
		}
		probe.threshold = 0.25
		if th := h.w.dragThreshold(); th != minDragThreshold {
			t.Errorf("clamped low dragThreshold = %v, want %v", th, minDragThreshold)
		}
		for _, invalid := range []float32{0, -3, float32(math.NaN()), float32(math.Inf(1))} {
			probe.threshold = invalid
			if th := h.w.dragThreshold(); th != 9 {
				t.Errorf("invalid window dragThreshold(%v) = %v, want fallback 9", invalid, th)
			}
		}
	})
}

func TestTitleBarFirstPressClearedOnBlurAndContentClick(t *testing.T) {
	tb := &headlessTitleBar{}
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().
			Child(Div().ID("bar").Height(32).MovesWindow()).
			Child(Div().ID("content").Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{
		Width:        300,
		Height:       200,
		TitleBar:     TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: 32},
		titleBar:     tb,
	})
	defer h.Close()

	t0 := time.Now()
	down := func(x, y float32, clicks int, at time.Time) {
		(*platformHandler)(h.w).Pointer(platform.PointerEvent{
			Phase:  platform.PointerDown,
			Button: platform.PointerButtonPrimary,
			X:      x,
			Y:      y,
			Clicks: clicks,
			Time:   at,
		})
		(*platformHandler)(h.w).Pointer(platform.PointerEvent{
			Phase:  platform.PointerUp,
			Button: platform.PointerButtonPrimary,
			X:      x,
			Y:      y,
			Clicks: clicks,
			Time:   at.Add(10 * time.Millisecond),
		})
	}

	// 1. Clicking content between two title-bar presses breaks the pair.
	h.do(func() {
		down(50, 12, 1, t0)
		down(50, 100, 1, t0.Add(30*time.Millisecond))
		down(50, 12, 2, t0.Add(60*time.Millisecond))
	})
	if len(tb.gestures) != 0 {
		t.Fatalf("content click did not clear titleBar.firstPress: gestures=%+v", tb.gestures)
	}

	// 2. Losing window focus between two title-bar presses breaks the pair.
	h.do(func() {
		down(50, 12, 1, t0.Add(200*time.Millisecond))
		(*platformHandler)(h.w).FocusChanged(false)
		(*platformHandler)(h.w).FocusChanged(true)
		down(50, 12, 2, t0.Add(250*time.Millisecond))
	})
	if len(tb.gestures) != 0 {
		t.Fatalf("window blur did not clear titleBar.firstPress: gestures=%+v", tb.gestures)
	}

	// 3. Consecutive title-bar presses without interruption still double-click.
	h.do(func() {
		down(50, 12, 1, t0.Add(400*time.Millisecond))
		down(50, 12, 2, t0.Add(450*time.Millisecond))
	})
	if len(tb.gestures) != 1 || tb.gestures[0].kind != platform.TitleBarDoubleClick {
		t.Fatalf("consecutive title-bar double click gestures = %+v, want 1 double click", tb.gestures)
	}
}

func TestCloseWindowCancelsMotionSettlers(t *testing.T) {
	h, v, start := animatedHeadless(t)
	var childAnim Animated[float32]
	var settled int
	var child *Window
	childView := newView(func(cx *Cx) Element {
		return Div().ID("child").SizeFull()
	})

	h.do(func() {
		child = h.app.OpenWindow(WindowOptions{Width: 200, Height: 120}, childView)
		if child == nil || child.rt == nil {
			t.Fatal("OpenWindow returned closed window")
		}
	})
	animatedAt(h, v, start, 0, func(cx *Cx) {
		childCx := &Cx{w: child.rt}
		childAnim.AnimateTo(childCx, 1, Timing{Duration: time.Second}).OnSettled(func(*Cx) {
			settled++
		})
	})
	h.do(func() {
		if len(h.app.motionSettlers) != 1 {
			t.Fatalf("motionSettlers before child close = %d, want 1", len(h.app.motionSettlers))
		}
		child.Close()
		if len(h.app.motionSettlers) != 0 || childAnim.armed {
			t.Fatalf("motionSettlers after child close = %d (armed=%v), want 0", len(h.app.motionSettlers), childAnim.armed)
		}
	})
	h.Advance(time.Second)
	if settled != 0 {
		t.Fatalf("closed child window fired %d settled callbacks, want 0", settled)
	}
}
