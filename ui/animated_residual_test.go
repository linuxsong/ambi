package ui

import (
	"math"
	"testing"
	"time"
)

func TestAnimatedMemoAdvances(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		v := newView(func(*Cx) Element {
			return Div().Child(Memo("fixed", func(cx *Cx) Element {
				a := KeyedState[Animated[float32]](cx, "width")
				a.AnimateTo(cx, 100, Timing{Duration: 100 * time.Millisecond, Easing: Linear})
				return Div().Width(10 + a.Value(cx)).Height(10).Background(red)
			}))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		for i, want := range []float32{10, 60, 110} {
			if i > 0 {
				h.Advance(50 * time.Millisecond)
			}
			noErrors(t, h)
			if got := quadOf(t, h, red).Bounds.W; got != want || h.Animating() != (i < 2) {
				t.Fatalf("step %d: width %v, want %v, animating %v", i, got, want, h.Animating())
			}
		}
	})
}

func TestAnimatedHiddenLoopResumes(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var a Animated[float32]
		hidden := true
		child := newView(func(cx *Cx) Element {
			a.Loop(cx, Timing{Duration: time.Second, Easing: Linear}, 0, 100)
			return Div().Width(10 + a.Value(cx)).Height(10).Background(red)
		})
		v := newView(func(*Cx) Element { return Div().Child(Div().Hidden(hidden).Child(Embed(child))) })
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		for i := range 2 {
			before := gen(h)
			h.Advance(200 * time.Millisecond)
			if h.Animating() || gen(h) != before {
				t.Fatalf("hidden loop drove frames: %v -> %v", before, gen(h))
			}
			update(h, v, func() { hidden = false })
			noErrors(t, h)
			if got := quadOf(t, h, red).Bounds.W; got != float32(30+i*30) || !h.Animating() {
				t.Fatalf("resume width %v, animating %v", got, h.Animating())
			}
			h.Advance(100 * time.Millisecond)
			if got := quadOf(t, h, red).Bounds.W; got != float32(40+i*30) {
				t.Fatalf("after resume width %v", got)
			}
			update(h, v, func() { hidden = true })
			noErrors(t, h)
		}
	})
}

func TestAnimatedFiniteExtremes(t *testing.T) {
	h, v, start := animatedHeadless(t)
	animatedAt(h, v, start, 0, func(cx *Cx) {
		const end float32 = 3e38
		var a Animated[float32]
		a.Set(-end)
		tm := Timing{Duration: time.Second, Easing: Linear}
		a.AnimateTo(cx, end, tm)
		mid := start.Add(time.Second / 2)
		if x, _, _ := a.ch.value(mid); x[0] != 0 {
			t.Errorf("linear midpoint %g", x[0])
		}
		a.Keyframes(cx, tm, -end, end)
		if x, _, _, _ := a.sampleState(mid); x[0] != 0 {
			t.Errorf("keyframe midpoint %g", x[0])
		}
		for _, e := range []Easing{SpringBounce(0), SpringBounce(0.8), CubicBezier(0, 2, 1, 2)} {
			a.Set(-end)
			a.AnimateTo(cx, end, Timing{Duration: time.Second, Easing: e})
			if !a.ch.end.After(mid) {
				t.Errorf("premature settling: %v", a.ch.end.Sub(start))
			}
			for i := range 11 {
				x, vel := a.current(start.Add(time.Duration(i) * time.Second / 10))
				if !finiteVec(x) || !finiteVec(vel) {
					t.Errorf("non-finite value %v, velocity %v", x, vel)
					break
				}
				if i == 5 && e == CubicBezier(0, 2, 1, 2) && x[0] != math.MaxFloat32 {
					t.Errorf("overshoot %g", x[0])
				}
			}
		}
	})
}

func TestAnimatedCancelWindowMotionSettlers(t *testing.T) {
	h, v, start := animatedHeadless(t)
	var first, other, last Animated[float32]
	var calls int
	animatedAt(h, v, start, 0, func(cx *Cx) {
		second := &windowRuntime{app: h.app}
		for i, a := range []*Animated[float32]{&first, &other, &last} {
			owner := cx
			if a == &other {
				owner = &Cx{w: second}
			}
			a.AnimateTo(owner, 1, Timing{Duration: time.Second}).OnSettled(func(*Cx) { calls += 1 << i })
		}
		h.app.cancelWindowMotionSettlers(h.w)
		h.app.cancelWindowMotionSettlers(h.w)
		if first.armed || last.armed || len(h.app.motionSettlers) != 1 || h.app.motionSettlers[0] != &other {
			t.Errorf("unexpected remaining callbacks: %v", h.app.motionSettlers)
		}
	})
	h.Advance(time.Second)
	if calls != 2 {
		t.Fatalf("settled callback mask %d, want 2", calls)
	}
}
