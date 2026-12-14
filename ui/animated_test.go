package ui

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// animatedAt runs fn on the UI thread with a Cx for v and the manual clock
// set to d after start, as an event handler would see it.
func animatedAt(h *Headless, v View, start time.Time, d time.Duration, fn func(cx *Cx)) {
	h.do(func() {
		*h.app.clock = start.Add(d)
		fn(&Cx{w: h.w, view: v})
	})
}

func animatedHeadless(t *testing.T) (*Headless, View, time.Time) {
	t.Helper()
	v := newView(func(cx *Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
	t.Cleanup(h.Close)
	var start time.Time
	h.do(func() { start = *h.app.clock })
	return h, v, start
}

func TestAnimatedAnimateTo(t *testing.T) {
	h, v, start := animatedHeadless(t)
	ms := time.Millisecond
	var a Animated[float32]
	linear := Timing{Duration: 100 * ms, Easing: Linear}
	at := func(d time.Duration) (x float32, moving bool) {
		animatedAt(h, v, start, d, func(cx *Cx) { x, moving = a.Value(cx), a.Animating(cx) })
		return x, moving
	}
	if x, m := at(0); x != 0 || m || a.Target() != 0 {
		t.Fatalf("zero value: %v moving %v target %v", x, m, a.Target())
	}
	animatedAt(h, v, start, 0, func(cx *Cx) { a.AnimateTo(cx, 100, linear) })
	if x, m := at(50 * ms); !close01(x, 50) || !m || a.Target() != 100 {
		t.Errorf("halfway: %v moving %v target %v", x, m, a.Target())
	}
	// A pure function of the clock: reading later, then earlier.
	if x, _ := at(75 * ms); !close01(x, 75) {
		t.Errorf("at 75ms: %v", x)
	}
	if x, _ := at(25 * ms); !close01(x, 25) {
		t.Errorf("at 25ms after 75ms: %v", x)
	}
	// The same target again does nothing, whatever the timing.
	animatedAt(h, v, start, 50*ms, func(cx *Cx) { a.AnimateTo(cx, 100, Timing{Duration: time.Second}) })
	if x, _ := at(75 * ms); !close01(x, 75) {
		t.Errorf("same target restarted: %v at 75ms", x)
	}
	// A new target starts from the current value.
	animatedAt(h, v, start, 50*ms, func(cx *Cx) { a.AnimateTo(cx, 0, linear) })
	if x, _ := at(100 * ms); !close01(x, 25) {
		t.Errorf("retarget from 50 to 0: %v halfway, want 25", x)
	}
	if x, m := at(150 * ms); x != 0 || m {
		t.Errorf("end: %v moving %v", x, m)
	}
	// Delay holds the start value.
	animatedAt(h, v, start, 200*ms, func(cx *Cx) { a.AnimateTo(cx, 10, Timing{Duration: 100 * ms, Delay: 50 * ms, Easing: Linear}) })
	if x, m := at(240 * ms); x != 0 || !m {
		t.Errorf("delayed: %v moving %v", x, m)
	}
	if x, _ := at(300 * ms); !close01(x, 5) {
		t.Errorf("after delay: %v, want 5", x)
	}
	// Set jumps and stops.
	a.Set(3)
	if x, m := at(300 * ms); x != 3 || m || a.Target() != 3 {
		t.Errorf("Set: %v moving %v target %v", x, m, a.Target())
	}
	// Non-finite values are ignored.
	animatedAt(h, v, start, 300*ms, func(cx *Cx) { a.AnimateTo(cx, float32(math.NaN()), linear) })
	a.Set(float32(math.Inf(1)))
	if x, m := at(400 * ms); x != 3 || m {
		t.Errorf("non-finite values: %v moving %v", x, m)
	}
}

func TestAnimatedDelayPredictedPaintKeepsRenderWake(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name string
		read func(*Animated[float32], *Painter)
		lead time.Duration
	}{
		{"value moving", func(a *Animated[float32], p *Painter) { a.Value(p) }, 150 * ms},
		{"animating settled", func(a *Animated[float32], p *Painter) { a.Animating(p) }, 210 * ms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Animated[float32]
			v := newView(func(cx *Cx) Element {
				a.AnimateTo(cx, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
				return Div().Column().Child(
					Div().Width(10+a.Value(cx)).Height(10).Background(red),
					Canvas(func(p *Painter) {
						// Predict the paint independently of the app's manual timer clock.
						predicted := &Painter{n: p.n, b: &builder{w: p.b.w, now: p.frameTime().Add(tc.lead)}}
						tc.read(&a, predicted)
						if predicted.moving {
							p.stillMoving()
						}
					}).Size(10),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
			defer h.Close()
			if h.Animating() != (tc.lead < 200*ms) || len(h.app.timers) != 1 {
				t.Fatalf("predicted paint moving=%v, shared timers=%d", h.Animating(), len(h.app.timers))
			}
			renders := h.Renders()
			h.Advance(100 * ms)
			if h.Renders() <= renders || !h.Animating() || len(h.app.timers) != 0 {
				t.Fatalf("render did not wake at deadline: renders=%d moving=%v timers=%d", h.Renders(), h.Animating(), len(h.app.timers))
			}
			h.Advance(50 * ms)
			if width := quadOf(t, h, red).Bounds.W; !close01(width, 60) {
				t.Fatalf("render width halfway = %v, want 60", width)
			}
			h.Advance(50 * ms)
			if width := quadOf(t, h, red).Bounds.W; width != 110 || h.Animating() {
				t.Fatalf("final render width=%v moving=%v", width, h.Animating())
			}
			noErrors(t, h)
		})
	}
}

func TestAnimatedDelayReducedMotionSettlesRender(t *testing.T) {
	var a Animated[float32]
	v := newView(func(cx *Cx) Element {
		a.AnimateTo(cx, 100, Timing{Delay: time.Second})
		return Div().Child(Div().Width(10 + a.Value(cx)).Height(10).Background(red))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
	defer h.Close()
	h.Advance(100 * time.Millisecond)
	if width := quadOf(t, h, red).Bounds.W; width != 10 || h.Animating() || len(h.app.timers) != 1 {
		t.Fatalf("during delay: width=%v moving=%v timers=%d", width, h.Animating(), len(h.app.timers))
	}
	h.Run(func(app *App) { app.SetReducedMotionOverride(true) })
	if width := quadOf(t, h, red).Bounds.W; width != 110 || h.Animating() || len(h.app.timers) != 0 {
		t.Fatalf("after suppression: width=%v moving=%v timers=%d", width, h.Animating(), len(h.app.timers))
	}
	renders := h.Renders()
	h.Advance(time.Second)
	if h.Renders() != renders {
		t.Fatal("suppressed delay woke the view again")
	}
	noErrors(t, h)
}

func TestAnimatedNegativeAdvanceDoesNotRewind(t *testing.T) {
	h, v, _ := animatedHeadless(t)
	var a Animated[float32]
	cx := &Cx{w: h.w, view: v}
	h.do(func() { a.AnimateTo(cx, 100, Timing{Duration: 100 * time.Millisecond, Easing: Linear}) })
	for _, step := range []struct {
		ms   int
		want float32
	}{{60, 60}, {-20, 60}, {0, 60}, {40, 100}} {
		h.Advance(time.Duration(step.ms) * time.Millisecond)
		var got float32
		h.do(func() { got = a.Value(cx) })
		if !close01(got, step.want) {
			t.Fatalf("Advance(%dms): value %v, want %v", step.ms, got, step.want)
		}
	}
}

func TestAnimatedSpring(t *testing.T) {
	h, v, start := animatedHeadless(t)
	ms := time.Millisecond
	var a Animated[float32]
	animatedAt(h, v, start, 0, func(cx *Cx) { a.AnimateTo(cx, 100, Timing{Easing: Spring}) })
	var vel vec4
	animatedAt(h, v, start, 60*ms, func(cx *Cx) {
		_, vel = a.current(cx.Now())
		a.AnimateTo(cx, 300, Timing{Easing: Spring})
	})
	if vel[0] <= 0 || a.ch.vel != vel {
		t.Errorf("retarget velocity %v, kept %v", vel, a.ch.vel)
	}
	end := a.ch.end.Sub(start)
	if end <= 60*ms || end > 3*time.Second {
		t.Fatalf("spring ends at %v", end)
	}
	animatedAt(h, v, start, end, func(cx *Cx) {
		if x, m := a.Value(cx), a.Animating(cx); x != 300 || m {
			t.Errorf("spring end: %v moving %v", x, m)
		}
	})
	// The threshold is relative: a tiny move settles as soon as a big one,
	// relative to its size.
	var small, big Animated[float32]
	animatedAt(h, v, start, 0, func(cx *Cx) {
		small.AnimateTo(cx, 0.01, Timing{Easing: Spring})
		big.AnimateTo(cx, 1000, Timing{Easing: Spring})
	})
	if s, b := small.ch.end.Sub(start), big.ch.end.Sub(start); (s - b).Abs() > time.Microsecond {
		t.Errorf("settling differs with scale: %v and %v", s, b)
	}
}

func TestAnimatedTypes(t *testing.T) {
	h, v, start := animatedHeadless(t)
	ms := time.Millisecond
	linear := Timing{Duration: 100 * ms, Easing: Linear}
	var p Animated[Point]
	var s Animated[Size]
	var r Animated[Rect]
	var c Animated[Color]
	var over Animated[Color]
	animatedAt(h, v, start, 0, func(cx *Cx) {
		p.AnimateTo(cx, Point{10, -20}, linear)
		s.AnimateTo(cx, Size{40, 80}, linear)
		r.AnimateTo(cx, Rect{2, 4, 6, 8}, linear)
		c.Set(Color{0, 0, 0, 1})
		c.AnimateTo(cx, Color{1, 0.5, 0, 0}, linear)
		over.AnimateTo(cx, Color{1, 1, 1, 1}, Timing{Easing: SpringBounce(0.9)})
	})
	animatedAt(h, v, start, 50*ms, func(cx *Cx) {
		if got := p.Value(cx); !close01(got.X, 5) || !close01(got.Y, -10) {
			t.Errorf("Point: %v", got)
		}
		if got := s.Value(cx); !close01(got.Width, 20) || !close01(got.Height, 40) {
			t.Errorf("Size: %v", got)
		}
		if got := r.Value(cx); !close01(got.X, 1) || !close01(got.Y, 2) || !close01(got.Width, 3) || !close01(got.Height, 4) {
			t.Errorf("Rect: %v", got)
		}
		if got := c.Value(cx); !close01(got.R, 0.5) || !close01(got.G, 0.25) || !close01(got.A, 0.5) {
			t.Errorf("Color: %v", got)
		}
	})
	// A bouncy spring overshoots; colors stay in range, as element color
	// transitions do.
	overshot := false
	for d := time.Duration(0); d < time.Second; d += 10 * ms {
		animatedAt(h, v, start, d, func(cx *Cx) {
			x, _, _ := over.ch.value(cx.Now())
			overshot = overshot || x[0] > 1
			if got := over.Value(cx); got.R > 1 || got.A > 1 {
				t.Errorf("color out of range at %v: %v", d, got)
			}
		})
	}
	if !overshot {
		t.Error("fixture spring does not overshoot")
	}
}

func TestAnimatedReadsDoNotAllocate(t *testing.T) {
	h, v, start := animatedHeadless(t)
	var f Animated[float32]
	var p Animated[Point]
	var c Animated[Color]
	var r Animated[Rect]
	animatedAt(h, v, start, 0, func(cx *Cx) {
		f.AnimateTo(cx, 1, Timing{})
		p.AnimateTo(cx, Point{1, 2}, Timing{Easing: Spring})
		c.AnimateTo(cx, Color{1, 1, 1, 1}, Timing{})
		r.Loop(cx, Timing{}, Rect{}, Rect{1, 2, 3, 4})
	})
	animatedAt(h, v, start, 50*time.Millisecond, func(cx *Cx) {
		n := testing.AllocsPerRun(100, func() {
			f.Value(cx)
			p.Value(cx)
			c.Value(cx)
			r.Value(cx)
		})
		if n != 0 {
			t.Errorf("Value allocates %v times", n)
		}
		x := float32(0)
		n = testing.AllocsPerRun(100, func() {
			x = 1 - x
			f.AnimateTo(cx, x, Timing{Easing: Spring})
		})
		if n != 0 {
			t.Errorf("AnimateTo allocates %v times", n)
		}
	})
}

func TestAnimatedKeyframes(t *testing.T) {
	h, v, start := animatedHeadless(t)
	ms := time.Millisecond
	var a Animated[float32]
	at := func(d time.Duration) (x float32, moving bool) {
		animatedAt(h, v, start, d, func(cx *Cx) { x, moving = a.Value(cx), a.Animating(cx) })
		return x, moving
	}
	// Three equal segments of 100ms.
	animatedAt(h, v, start, 0, func(cx *Cx) {
		a.Keyframes(cx, Timing{Duration: 300 * ms, Delay: 20 * ms, Easing: Linear}, 0, -8, 8, 2)
	})
	if a.Target() != 2 {
		t.Errorf("target %v, want the last value", a.Target())
	}
	for _, c := range []struct {
		d    time.Duration
		want float32
	}{{10 * ms, 0}, {70 * ms, -4}, {120 * ms, -8}, {170 * ms, 0}, {270 * ms, 5}} {
		if x, m := at(c.d); !close01(x, c.want) || !m {
			t.Errorf("at %v: %v moving %v, want %v", c.d, x, m, c.want)
		}
	}
	if x, m := at(320 * ms); x != 2 || m {
		t.Errorf("end: %v moving %v", x, m)
	}
	// Calling it again starts again; a spring eases in and out per segment.
	animatedAt(h, v, start, 400*ms, func(cx *Cx) { a.Keyframes(cx, Timing{Duration: 100 * ms, Easing: Spring}, 0, 8) })
	if x, _ := at(425 * ms); !close01(x, 8*0.0625) {
		t.Errorf("spring keyframes at a quarter: %v, want EaseInOut's %v", x, 8*0.0625)
	}
	// One value jumps there.
	animatedAt(h, v, start, 600*ms, func(cx *Cx) { a.Keyframes(cx, Timing{}, 7) })
	if x, m := at(600 * ms); x != 7 || m {
		t.Errorf("one keyframe: %v moving %v", x, m)
	}
	// No values do nothing.
	animatedAt(h, v, start, 600*ms, func(cx *Cx) { a.Keyframes(cx, Timing{}) })
	if a.Target() != 7 {
		t.Errorf("no keyframes changed the target to %v", a.Target())
	}
}

func TestAnimatedLoop(t *testing.T) {
	h, v, start := animatedHeadless(t)
	ms := time.Millisecond
	var a Animated[float32]
	at := func(d time.Duration) (x float32, moving bool) {
		animatedAt(h, v, start, d, func(cx *Cx) { x, moving = a.Value(cx), a.Animating(cx) })
		return x, moving
	}
	loop := Timing{Duration: 200 * ms, Delay: 50 * ms, Easing: Linear}
	animatedAt(h, v, start, 0, func(cx *Cx) { a.Loop(cx, loop, 0, 1, 0) })
	if a.Target() != 0 {
		t.Errorf("target %v, want the first value", a.Target())
	}
	// The delay applies to the first pass only.
	for _, c := range []struct {
		d    time.Duration
		want float32
	}{{25 * ms, 0}, {100 * ms, 0.5}, {150 * ms, 1}, {250 * ms, 0}, {300 * ms, 0.5}, {10050 * ms, 0}, {10150 * ms, 1}} {
		if x, m := at(c.d); !close01(x, c.want) || !m {
			t.Errorf("at %v: %v moving %v, want %v", c.d, x, m, c.want)
		}
	}
	// The same loop again keeps running; another one starts over.
	animatedAt(h, v, start, 300*ms, func(cx *Cx) { a.Loop(cx, loop, 0, 1, 0) })
	if x, _ := at(300 * ms); !close01(x, 0.5) {
		t.Errorf("same loop restarted: %v", x)
	}
	animatedAt(h, v, start, 300*ms, func(cx *Cx) { a.Loop(cx, loop, 0, 2, 0) })
	if x, _ := at(300 * ms); x != 0 {
		t.Errorf("new loop did not start over: %v", x)
	}
	// AnimateTo stops it, even toward its first value: from 1, halfway
	// up to 2.
	animatedAt(h, v, start, 400*ms, func(cx *Cx) { a.AnimateTo(cx, 0, Timing{Duration: 100 * ms, Easing: Linear}) })
	if x, m := at(450 * ms); !close01(x, 0.5) || !m {
		t.Errorf("stopping: %v moving %v, want 0.5", x, m)
	}
	if x, m := at(500 * ms); x != 0 || m {
		t.Errorf("stopped: %v moving %v", x, m)
	}
	// Set stops it too.
	animatedAt(h, v, start, 500*ms, func(cx *Cx) { a.Loop(cx, loop, 0, 1, 0) })
	a.Set(4)
	if x, m := at(600 * ms); x != 4 || m {
		t.Errorf("Set: %v moving %v", x, m)
	}
}

func TestAnimatedReducedMotion(t *testing.T) {
	h, v, start := animatedHeadless(t)
	h.do(func() { h.app.SetReducedMotionOverride(true) })
	var a, k, l Animated[float32]
	animatedAt(h, v, start, 0, func(cx *Cx) {
		a.AnimateTo(cx, 5, Timing{})
		k.Keyframes(cx, Timing{}, 0, 3, 6)
		l.Loop(cx, Timing{}, 2, 3, 4)
	})
	animatedAt(h, v, start, 0, func(cx *Cx) {
		for i, c := range []struct {
			a    *Animated[float32]
			want float32
		}{{&a, 5}, {&k, 6}, {&l, 2}} {
			if x, m := c.a.Value(cx), c.a.Animating(cx); x != c.want || m {
				t.Errorf("%d: %v moving %v, want %v", i, x, m, c.want)
			}
		}
	})
}

// Read in Render, a moving value renders the view again each frame and
// stops when it settles; event handlers only read it.
func TestAnimatedRenderFrames(t *testing.T) {
	ms := time.Millisecond
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var a Animated[float32]
		v := newView(func(cx *Cx) Element {
			return Div().Child(Div().Width(10 + a.Value(cx)).Height(10).Background(red))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			a.AnimateTo(cx, 100, Timing{Duration: 100 * ms, Easing: Linear})
			a.Value(cx)
			if n := len(h.w.animViews); n != 0 {
				t.Errorf("handler read requested %d frames", n)
			}
			h.w.invalidate(v)
		})
		if !h.Animating() {
			t.Fatal("not animating after start")
		}
		r0 := h.Renders()
		h.Advance(50 * ms)
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 60) || h.Renders() == r0 {
			t.Errorf("halfway: width %v, renders %d->%d", q.Bounds.W, r0, h.Renders())
		}
		h.Advance(50 * ms)
		if q := quadOf(t, h, red); q.Bounds.W != 110 || h.Animating() {
			t.Errorf("end: width %v animating %v", q.Bounds.W, h.Animating())
		}
		r1 := h.Renders()
		h.Advance(50 * ms)
		if h.Renders() != r1 {
			t.Errorf("settled value rendered again: %d->%d", r1, h.Renders())
		}
		noErrors(t, h)
	})
}

// Read in a Canvas, a moving value repaints the presented frame (D200,
// D1065): no view renders and nothing is laid out. A Canvas out of view
// does not read it and requests no frames.
func TestAnimatedCanvasRepaints(t *testing.T) {
	ms := time.Millisecond
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var a Animated[float32]
		away := false
		v := newView(func(cx *Cx) Element {
			c := Canvas(func(p *Painter) { p.FillRect(0, 0, 10+a.Value(p), 10, red) }).Width(200).Height(20)
			if away {
				c.Absolute().Top(500)
			}
			return Div().Column().OverflowHidden().Child(c)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		update(h, v, func() { a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Easing: Linear}) })
		r0, l0, _ := frameWork(h)
		h.Advance(50 * ms)
		if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 {
			t.Fatalf("halfway: repainted %v, renders %d->%d, layouts %d->%d", rp, r0, r, l0, l)
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 60) {
			t.Errorf("halfway: width %v", q.Bounds.W)
		}
		h.do(func() {
			if f := h.w.presented; !f.paintAnimating || !f.animating || !f.repaintable {
				t.Errorf("halfway frame: paint %v animating %v repaintable %v", f.paintAnimating, f.animating, f.repaintable)
			}
		})
		h.Advance(50 * ms)
		if r, _, rp := frameWork(h); !rp || r != r0 || h.Animating() {
			t.Errorf("end: repainted %v, renders %d->%d, animating %v", rp, r0, r, h.Animating())
		}
		if q := quadOf(t, h, red); q.Bounds.W != 110 {
			t.Errorf("end: width %v", q.Bounds.W)
		}
		update(h, v, func() {
			away = true
			a.AnimateTo(&Cx{w: h.w, view: v}, 0, Timing{Duration: 100 * ms})
		})
		if h.Animating() {
			t.Error("a Canvas out of view drives frames")
		}
		noErrors(t, h)
	})
}

// A Canvas animation goes on through a color transition, which a visible
// Canvas makes a full frame with views reused (colorUnsafe), returns to
// repainting after it, and stops alongside an indicator that goes on.
func TestAnimatedCanvasWithTransitionAndIndicator(t *testing.T) {
	ms := time.Millisecond
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		var a Animated[float32]
		spinner := false
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Child(
				Button("button", "Hover"),
				Canvas(func(p *Painter) { p.FillRect(0, 0, 10+a.Value(p), 10, red) }).Width(200).Height(20))
			if spinner {
				root.Child(Spinner())
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		update(h, v, func() { a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 300 * ms, Easing: Linear}) })
		r0 := h.Renders()
		if err := h.Hover("root/button"); err != nil {
			t.Fatal(err)
		}
		h.Advance(60 * ms)
		h.do(func() {
			if f := h.w.presented; !f.paintAnimating || !f.animating || f.repaintable || len(f.colorTargets) == 0 {
				t.Errorf("color transition: paint %v animating %v repaintable %v targets %d", f.paintAnimating, f.animating, f.repaintable, len(f.colorTargets))
			}
		})
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 30) || h.Renders() != r0 {
			t.Errorf("during color transition: width %v, want 30; renders %d->%d", q.Bounds.W, r0, h.Renders())
		}
		h.Advance(200 * ms)
		h.Advance(20 * ms)
		h.do(func() {
			if f := h.w.presented; !f.repainted || !f.paintAnimating || !f.repaintable || len(f.colorTargets) != 0 {
				t.Errorf("after the color transition: repainted %v paint %v repaintable %v targets %d", f.repainted, f.paintAnimating, f.repaintable, len(f.colorTargets))
			}
		})
		update(h, v, func() { spinner = true })
		h.Advance(100 * ms)
		h.do(func() {
			if f := h.w.presented; !f.repainted || f.paintAnimating || !f.animating || !f.indicatorAnimating || !f.repaintable {
				t.Errorf("after the Canvas animation: repainted %v paint %v animating %v", f.repainted, f.paintAnimating, f.animating)
			}
		})
		if q := quadOf(t, h, red); q.Bounds.W != 110 {
			t.Errorf("end: width %v", q.Bounds.W)
		}
		noErrors(t, h)
	})
}

func TestAnimatedOnSettled(t *testing.T) {
	ms := time.Millisecond
	var a Animated[float32]
	runs := 0
	var got []float32
	v := newView(func(cx *Cx) Element {
		a.AnimateTo(cx, 100, Timing{Duration: 100 * ms}).OnSettled(func(cx *Cx) {
			runs++
			got = append(got, a.Value(cx))
		})
		return Div().Child(Div().Width(10 + a.Value(cx)).Height(10).Background(red))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
	defer h.Close()
	h.Advance(50 * ms) // renders again: replaces, does not add
	if runs != 0 {
		t.Fatalf("ran %d times before the end", runs)
	}
	h.Advance(50 * ms)
	if runs != 1 || len(got) != 1 || got[0] != 100 {
		t.Fatalf("at the end: %d runs, values %v", runs, got)
	}
	h.Advance(time.Second)
	if runs != 1 {
		t.Errorf("ran %d times", runs)
	}

	// Superseded before the end, or a loop: not run.
	var b Animated[float32]
	other := 0
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		b.AnimateTo(cx, 1, Timing{Duration: 100 * ms}).OnSettled(func(*Cx) { other++ })
		b.AnimateTo(cx, 2, Timing{Duration: 100 * ms})
		b.OnSettled(func(*Cx) { other += 10 })
		b.Set(0)
		b.Loop(cx, Timing{}, 0, 1).OnSettled(func(*Cx) { other += 100 })
	})
	h.Advance(time.Second)
	if other != 0 {
		t.Errorf("superseded callbacks ran: %d", other)
	}

	// No animation: nothing to do. Asked after the end: runs once, later.
	var c Animated[float32]
	late := 0
	h.do(func() {
		c.OnSettled(func(*Cx) { late += 100 })
		c.AnimateTo(&Cx{w: h.w, view: v}, 1, Timing{Duration: 10 * ms})
	})
	h.Advance(20 * ms)
	h.do(func() {
		c.OnSettled(func(*Cx) { late++ })
		if late != 0 {
			t.Error("ran within OnSettled")
		}
	})
	h.Advance(0)
	h.do(func() { c.OnSettled(func(*Cx) { late += 10 }) }) // already ran
	h.Advance(time.Second)
	if late != 1 {
		t.Errorf("asked after the end: %d", late)
	}

	// Keyframes; reduced motion runs it later, not within the call.
	var k Animated[float32]
	h.do(func() {
		h.app.SetReducedMotionOverride(true)
		k.Keyframes(&Cx{w: h.w, view: v}, Timing{}, 0, 1, 0).OnSettled(func(*Cx) { other++ })
		if other != 0 {
			t.Error("ran within Keyframes")
		}
	})
	h.Advance(0)
	if other != 1 {
		t.Errorf("reduced motion: %d runs", other)
	}
}

func TestAnimatedOnSettledRealClock(t *testing.T) {
	// Without a manual clock event handlers read the live time, later at
	// each call, and Headless completes animations at once (D1464).
	var a, k Animated[float32]
	runs, within := 0, false
	v := newView(func(cx *Cx) Element {
		return Div().Child(
			Button("to", "To").OnClick(func(cx *Cx) {
				a.AnimateTo(cx, 1, Timing{Duration: 100 * time.Millisecond}).OnSettled(func(*Cx) { runs++ })
				within = within || runs != 0
			}),
			Button("keys", "Keys").OnClick(func(cx *Cx) {
				k.Keyframes(cx, Timing{Duration: 100 * time.Millisecond}, 0, 1, 0).OnSettled(func(*Cx) { runs += 10 })
				within = within || runs >= 10
			}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	for _, id := range []string{"to", "keys"} {
		if err := h.Click(id); err != nil {
			t.Fatal(err)
		}
	}
	got := 0
	for deadline := time.Now().Add(5 * time.Second); got != 11 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		h.do(func() { got = runs })
	}
	h.do(func() {
		if runs != 11 || within {
			t.Errorf("%d runs, within the handler %v", runs, within)
		}
	})
}

func TestAnimatedOnSettledAfterClose(t *testing.T) {
	var a Animated[float32]
	ran := false
	v := newView(func(cx *Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
	defer h.Close()
	h.do(func() {
		a.AnimateTo(&Cx{w: h.w, view: v}, 1, Timing{}).OnSettled(func(*Cx) { ran = true })
		h.w.closed = true
	})
	h.Advance(time.Second)
	if ran {
		t.Error("ran after the window closed")
	}
}

func TestAnimatedMotionModes(t *testing.T) {
	for _, tt := range motionModes {
		t.Run(tt.name, func(t *testing.T) {
			h, view, start := animatedHeadless(t)
			setTestMotionMode(h, tt.mode)
			var to, keys, loop Animated[Color]
			var number Animated[float32]
			runs := 0
			timing := Timing{Duration: 100 * time.Millisecond, Delay: 20 * time.Millisecond, Easing: Linear}
			animatedAt(h, view, start, 0, func(cx *Cx) {
				to.Set(Black)
				to.AnimateTo(cx, White, timing).OnSettled(func(*Cx) { runs++ })
				keys.Keyframes(cx, timing, Black, White)
				loop.Loop(cx, timing, Black, White)
				number.AnimateTo(cx, 1, timing).OnSettled(func(*Cx) { runs++ })
				if runs != 0 {
					t.Error("callback ran within AnimateTo")
				}
			})
			h.Advance(70 * time.Millisecond)
			animatedAt(h, view, start, 70*time.Millisecond, func(cx *Cx) {
				mid := vecColor(vec4{0.5, 0.5, 0.5, 1})
				want, moving := mid, true
				if tt.mode == platform.MotionInstant {
					want, moving = White, false
				}
				for _, a := range []*Animated[Color]{&to, &keys} {
					if a.Value(cx) != want || a.Animating(cx) != moving {
						t.Errorf("color %v, moving %v, want %v and %v", a.Value(cx), a.Animating(cx), want, moving)
					}
				}
				full := tt.mode == platform.MotionFull
				wantLoop, wantNumber := Black, float32(1)
				if full {
					wantLoop, wantNumber = mid, 0.5
				}
				if loop.Value(cx) != wantLoop || loop.Animating(cx) != full || number.Value(cx) != wantNumber || number.Animating(cx) != full {
					t.Errorf("loop %v, number %v", loop.Value(cx), number.Value(cx))
				}
			})
			want := 0
			switch tt.mode {
			case platform.MotionWithoutMovement:
				want = 1
			case platform.MotionInstant:
				want = 2
			}
			if runs != want {
				t.Errorf("callbacks before deadline %d, want %d", runs, want)
			}
			h.Advance(time.Second)
			if runs != 2 {
				t.Errorf("callbacks after deadline %d, want 2", runs)
			}
		})
	}
}

func TestAnimatedSettlesWhenMotionPreferenceChanges(t *testing.T) {
	h, view, start := animatedHeadless(t)
	var number Animated[float32]
	var color, loop Animated[Color]
	numberRuns, colorRuns := 0, 0
	timing := Timing{Duration: time.Second, Easing: Linear}
	animatedAt(h, view, start, 0, func(cx *Cx) {
		number.Keyframes(cx, timing, 0, 1).OnSettled(func(*Cx) { numberRuns++ })
		color.Set(Black)
		color.AnimateTo(cx, White, timing).OnSettled(func(*Cx) { colorRuns++ })
		loop.Loop(cx, timing, Black, White)
	})
	h.Advance(50 * time.Millisecond)
	setTestMotionMode(h, platform.MotionWithoutMovement)
	if numberRuns != 0 || colorRuns != 0 {
		t.Fatal("system change ran a callback synchronously")
	}
	h.Advance(0)
	if numberRuns != 1 || colorRuns != 0 {
		t.Fatalf("callbacks after suppressing movement: number %d, color %d", numberRuns, colorRuns)
	}
	animatedAt(h, view, start, 50*time.Millisecond, func(cx *Cx) {
		if number.Value(cx) != 1 || number.Animating(cx) || !color.Animating(cx) || loop.Value(cx) != Black || loop.Animating(cx) {
			t.Error("in-flight animations did not adopt the new preference")
		}
	})
	setTestMotionMode(h, platform.MotionInstant)
	h.Advance(0)
	setTestMotionMode(h, platform.MotionFull)
	animatedAt(h, view, start, 50*time.Millisecond, func(cx *Cx) {
		if colorRuns != 1 || color.Value(cx) != White || color.Animating(cx) || loop.Animating(cx) {
			t.Error("completed animations restarted after restoring motion")
		}
	})
	h.Advance(time.Second)
	if numberRuns != 1 || colorRuns != 1 {
		t.Errorf("duplicate callbacks: number %d, color %d", numberRuns, colorRuns)
	}
}
