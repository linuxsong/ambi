package ui

import (
	"testing"
	"time"
)

func TestThemeMotionTokens(t *testing.T) {
	for _, theme := range []*Theme{LightTheme(), DarkTheme()} {
		if theme.DurationFast != 120*time.Millisecond || theme.DurationMedium != 200*time.Millisecond ||
			theme.DurationSlow != 300*time.Millisecond || theme.EasingStandard != EaseOut ||
			theme.EasingEnter != EaseOut || theme.EasingExit != EaseIn {
			t.Fatalf("unexpected default motion tokens: %+v", theme)
		}
	}
	th := &Theme{DurationFast: -time.Millisecond, DurationMedium: 80 * time.Millisecond}
	if th.durationFast() != 120*time.Millisecond || th.durationMedium() != 80*time.Millisecond ||
		th.durationSlow() != 300*time.Millisecond || th.EasingExit != EaseOut {
		t.Fatalf("unexpected fallback motion tokens: %+v", th)
	}
	for _, duration := range []time.Duration{-1, 0, 40 * time.Millisecond} {
		want := th.durationMedium()
		if duration > 0 {
			want = duration
		}
		if got := (Timing{Duration: duration, Easing: Linear}).resolve(th); got.dur != want || got.ease != Linear {
			t.Fatalf("Timing.Duration %v resolved to %+v", duration, got)
		}
	}
}

func TestThemeMotionLayoutAndButton(t *testing.T) {
	moved := false
	th := LightTheme()
	th.DurationFast, th.DurationMedium, th.EasingStandard = 80*time.Millisecond, 160*time.Millisecond, Linear
	v := newView(func(cx *Cx) Element {
		x := float32(0)
		if moved {
			x = 40
		}
		return Div().ID("root").Column().Child(
			Div().ID("moving").MarginLeft(x).Size(30).Background(red).AnimateLayout(),
			Button("hover", "Hover").HoverStyle(func(s *Style) { s.Background(blue) }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 100, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.do(func() { h.app.SetTheme(th) })
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Millisecond)
	var bg Color
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/hover")
		bg = n.style.bg
		if s, ok := f.paintOverrides[n]; ok {
			bg = s.bg
		}
	})
	want := vecColor(vec4{(th.Surface.R + blue.R) / 2, (th.Surface.G + blue.G) / 2, (th.Surface.B + blue.B) / 2, 1})
	if !nearVec(colorVec(bg), colorVec(want), colorEps) {
		t.Fatalf("button fast transition halfway: %+v, want %+v", bg, want)
	}
	update(h, v, func() { moved = true })
	h.Advance(80 * time.Millisecond)
	if q := quadOf(t, h, red); q.Bounds.X != 20 {
		t.Fatalf("default layout timing halfway: x=%v, want 20", q.Bounds.X)
	}
	noErrors(t, h)
}

func TestThemeMotionKeepsRunningAnimatedTiming(t *testing.T) {
	var value, loop Animated[float32]
	v := newView(func(cx *Cx) Element {
		loop.Loop(cx, Timing{Easing: Linear}, 0, 1, 0)
		return Div().SizeFull()
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
	defer h.Close()
	first := LightTheme()
	first.DurationMedium = 80 * time.Millisecond
	h.do(func() { h.app.SetTheme(first) })
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		value.AnimateTo(cx, 1, Timing{Easing: Linear})
		loop.Set(0)
		h.w.invalidate(v)
	})
	h.Advance(20 * time.Millisecond)
	second := DarkTheme()
	second.DurationMedium = 400 * time.Millisecond
	h.do(func() { h.app.SetTheme(second) })
	h.Advance(10 * time.Millisecond)
	var position, looping float32
	h.do(func() {
		position = value.Value(&Cx{w: h.w, view: v})
		looping = loop.Value(&Cx{w: h.w, view: v})
	})
	if position != 0.375 || looping != 0.75 {
		t.Fatalf("active animations changed timing on theme switch: value %v, loop %v", position, looping)
	}
}
