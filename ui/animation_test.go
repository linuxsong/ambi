package ui

import (
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unique"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// update changes a view's state on the UI thread and re-renders it.
func update(h *Headless, v View, fn func()) {
	h.do(func() { fn(); h.w.invalidate(v) })
}

var (
	red  = RGB(0xff0000)
	blue = RGB(0x0000ff)
)

// quads returns the presented quads filled with c's color (any alpha).
// quads returns the quads of color c as they appear: placed and faded by
// the layers they are drawn in.
func quads(h *Headless, c Color) []scene.Quad {
	var out []scene.Quad
	h.do(func() {
		sc := h.w.presented.scene
		var open []scene.Layer
		for _, cmd := range sc.Cmds {
			switch cmd.Kind {
			case scene.CmdLayer:
				open = append(open, sc.Layers[cmd.Start])
			case scene.CmdLayerEnd:
				open = open[:len(open)-1]
			case scene.CmdQuads:
				for _, q := range sc.Quads[cmd.Start:cmd.End] {
					if q.Fill.R != c.R || q.Fill.G != c.G || q.Fill.B != c.B {
						continue
					}
					if q = seenQuad(q, open); q.Fill.A > 0 {
						out = append(out, q)
					}
				}
			}
		}
	})
	return out
}

// seenQuad returns q composited through the open layers, innermost last.
// Layers here only scale, so the corners stay a rectangle.
func seenQuad(q scene.Quad, open []scene.Layer) scene.Quad {
	for i := len(open) - 1; i >= 0; i-- {
		l := open[i]
		if l.Bounds.Empty() {
			q.Fill.A = 0
		}
		p := l.Map(scene.Point{X: q.Bounds.X, Y: q.Bounds.Y})
		q.Bounds = scene.Rect{X: p.X, Y: p.Y, W: q.Bounds.W * l.Scale, H: q.Bounds.H * l.Scale}
		q.Fill.A *= l.Opacity
	}
	return q
}

func quadOf(t *testing.T, h *Headless, c Color) scene.Quad {
	t.Helper()
	qs := quads(h, c)
	if len(qs) != 1 {
		t.Fatalf("%d quads of %v, want 1", len(qs), c)
	}
	return qs[0]
}

func close01(a, b float32) bool { return absDiff(a, b) < 0.01 }

// gen returns the generation of the last frame attempt.
func gen(h *Headless) uint64 {
	var g uint64
	h.do(func() { g = h.w.gen })
	return g
}

// swapView shows two 40px boxes, red above blue until swapped.
func swapView(style func(d *DivElement)) (*viewFunc, *bool, *int) {
	swapped := new(bool)
	clicks := new(int)
	v := newView(func(cx *Cx) Element {
		a := Div().ID("a").Height(40).Background(red).OnClick(func(cx *Cx) { *clicks++ })
		b := Div().ID("b").Height(40).Background(blue)
		style(a)
		style(b)
		col := Div().ID("col").Column()
		if *swapped {
			return col.Child(b).Child(a)
		}
		return col.Child(a).Child(b)
	})
	return v, swapped, clicks
}

func TestLayoutAnimationOnReorder(t *testing.T) {
	v, swapped, clicks := swapView(func(d *DivElement) { d.AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	if h.Animating() {
		t.Fatal("first frame animates")
	}
	update(h, v, func() { *swapped = true })
	if !h.Animating() {
		t.Fatal("reorder does not animate")
	}
	rev := h.Rev()
	// Painted where it was; laid out (semantics, hit testing) where it is.
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 0) {
		t.Fatalf("red painted at y=%v, want 0", q.Bounds.Y)
	}
	if b := h.Find("col/a").Bounds; !close01(b[1], 40) {
		t.Fatalf("semantic bounds y=%v, want the final 40", b[1])
	}
	h.ClickAt(100, 60) // final box of a, still painted as b
	if *clicks != 1 {
		t.Fatal("hit testing does not use the final box")
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 20) {
		t.Fatalf("red at y=%v halfway, want 20", q.Bounds.Y)
	}
	if q := quadOf(t, h, blue); !close01(q.Bounds.Y, 20) {
		t.Fatalf("blue at y=%v halfway, want 20", q.Bounds.Y)
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 40) {
		t.Fatalf("red at y=%v at the end", q.Bounds.Y)
	}
	if h.Animating() {
		t.Fatal("still animating at the end")
	}
	if h.Rev() != rev {
		t.Fatalf("animation frames changed the revision %d -> %d", rev, h.Rev())
	}
	// Idle: advancing the clock produces no frame.
	g := gen(h)
	h.Advance(time.Second)
	if gen(h) != g {
		t.Fatal("frames requested while idle")
	}
}

func TestSpringSettles(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(300 * time.Millisecond).Ease(Spring) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { *swapped = true })
	frames, over := 0, false
	for h.Animating() {
		if frames++; frames > 120 {
			t.Fatal("spring did not settle in 2s")
		}
		h.Advance(16 * time.Millisecond)
		if y := quadOf(t, h, red).Bounds.Y; y > 40.01 {
			over = true
		}
	}
	if !over {
		t.Error("spring did not overshoot")
	}
	if frames < 10 {
		t.Errorf("settled after %d frames", frames)
	}
	if q := quadOf(t, h, red); q.Bounds.Y != 40 {
		t.Fatalf("settled at y=%v, want exactly 40", q.Bounds.Y)
	}
	g := gen(h)
	h.Advance(time.Second)
	if gen(h) != g {
		t.Fatal("frames requested after the spring settled")
	}
}

// A spring retargeted mid-flight keeps its velocity instead of restarting.
func TestSpringRetargetKeepsVelocity(t *testing.T) {
	var c channel
	now := time.Unix(0, 0)
	cv := timing{curve: curve{ease: Spring, dur: 300 * time.Millisecond}}
	c.update(vec4{0}, now, cv, layoutEps)
	c.update(vec4{100}, now, cv, layoutEps)
	now = now.Add(50 * time.Millisecond)
	before, vel, _ := c.value(now)
	c.update(vec4{-100}, now, cv, layoutEps)
	after, vel2, _ := c.value(now)
	if !close01(before[0], after[0]) || !close01(vel[0], vel2[0]) || vel[0] <= 0 {
		t.Fatalf("retarget jumped: %v/%v -> %v/%v", before, vel, after, vel2)
	}
}

func TestEasingCurves(t *testing.T) {
	ease := func(e Easing, t float64) float64 { return e.resolve().at(t) }
	for i, e := range []Easing{EaseOut, EaseIn, EaseInOut, Linear, CubicBezier(0.25, 0.1, 0.25, 1)} {
		if ease(e, 0) != 0 || ease(e, 1) != 1 {
			t.Errorf("easing %d does not start at 0 and end at 1", i)
		}
	}
	if ease(EaseOut, 0.5) <= 0.5 || !close01(float32(ease(EaseInOut, 0.5)), 0.5) || ease(Linear, 0.25) != 0.25 {
		t.Error("easing shapes")
	}
	if got := ease(EaseIn, 0.5); got != 0.125 || math.Abs(ease(EaseIn, 0.3)-(1-ease(EaseOut, 0.7))) > 1e-12 {
		t.Errorf("EaseIn(0.5) = %v, want 0.125 and the reverse of EaseOut", got)
	}
}

func TestCubicBezier(t *testing.T) {
	at := func(e Easing, x float64) float64 { return e.resolve().at(x) }
	for _, c := range []struct {
		e    Easing
		x, y float64
	}{
		{CubicBezier(0.25, 0.1, 0.25, 1), 0.5, 0.802403387584857}, // CSS ease
		{CubicBezier(0.25, 0.1, 0.25, 1), 0.25, 0.40851059135539586},
		{CubicBezier(0.3, 1.5, 0.7, 1.5), 0.5, 1.25},        // overshoots
		{CubicBezier(1, 0, 0, 1), 0.5, 0.5},                 // dx/du = 0 at the middle
		{CubicBezier(1, 0, 0, 1), 0.3, 0.04739527520394201}, // Newton's start far off
	} {
		if got := at(c.e, c.x); math.Abs(got-c.y) > 1e-6 {
			t.Errorf("%v at %v = %v, want %v", c.e.resolve().p, c.x, got, c.y)
		}
	}
	// x(u) = y(u): the solved u must give back x, also where dx/du is 0.
	for i := 0; i <= 1000; i++ {
		x := float64(i) / 1000
		if got := at(CubicBezier(0, 0, 1, 1), x); math.Abs(got-x) > 1e-6 {
			t.Fatalf("CubicBezier(0, 0, 1, 1) at %v = %v", x, got)
		}
	}
	nan := float32(math.NaN())
	if CubicBezier(0.25, 0.1, 0.25, 1) != CubicBezier(0.25, 0.1, 0.25, 1) || CubicBezier(-1, 0, 2, 1) != CubicBezier(0, 0, 1, 1) ||
		CubicBezier(0, 0, 1, 1) == Linear || CubicBezier(nan, 0, 1, 1) != EaseOut || CubicBezier(0, float32(math.Inf(1)), 1, 1) != EaseOut {
		t.Error("CubicBezier equality, clamping or invalid arguments")
	}
}

func TestSpringBounce(t *testing.T) {
	if SpringBounce(0.25) != Spring || SpringBounce(2) != SpringBounce(0.9) || SpringBounce(-1) != SpringBounce(0) ||
		SpringBounce(float32(math.NaN())) != SpringBounce(0) || SpringBounce(0.5) == Spring {
		t.Error("SpringBounce equality or clamping")
	}
	start := time.Unix(0, 0)
	run := func(e Easing) (c channel) {
		c.retarget(vec4{0}, vec4{}, vec4{100}, start, timing{curve: curve{ease: e, dur: 300 * time.Millisecond}}, layoutEps)
		return c
	}
	// Critically damped: no overshoot, settles, and moves on from the
	// slightly underdamped neighbour without a jump.
	c := run(SpringBounce(0))
	if !newSpring(c.cv.ease.resolve(), c.cv.dur).critical {
		t.Fatal("SpringBounce(0) is not critically damped")
	}
	end := c.end.Sub(start)
	if end < 300*time.Millisecond || end > time.Second {
		t.Fatalf("SpringBounce(0) settles after %v", end)
	}
	near := run(SpringBounce(0.0011))
	prev := float32(0)
	for d := time.Duration(0); d < end; d += time.Millisecond {
		v, _, st := c.value(start.Add(d))
		if st != channelMoving || v[0] > 100+1e-3 || v[0] < prev-1e-3 {
			t.Fatalf("at %v: %v state %v, after %v", d, v[0], st, prev)
		}
		prev = v[0]
		if w, _, _ := near.value(start.Add(d)); math.Abs(float64(w[0]-v[0])) > 0.5 {
			t.Fatalf("at %v: critical %v, bounce 0.0011 %v", d, v[0], w[0])
		}
	}
	if math.Abs(float64(prev-100)) > 2*layoutEps {
		t.Errorf("SpringBounce(0) ends %v from the target", 100-prev)
	}
	// More bounce overshoots more.
	peak := func(e Easing) float32 {
		c := run(e)
		var top float32
		for d := time.Duration(0); d < c.end.Sub(start); d += time.Millisecond {
			v, _, _ := c.value(start.Add(d))
			top = max(top, v[0])
		}
		return top
	}
	if p, q := peak(Spring), peak(SpringBounce(0.6)); !(p > 101 && q > p+5) {
		t.Errorf("overshoot: Spring %v, SpringBounce(0.6) %v", p, q)
	}
}

// Delay holds every kind of animation at its start value, and restarts
// when the target changes meanwhile.
func TestDelay(t *testing.T) {
	t.Run("transition", func(t *testing.T) {
		faded := false
		v := newView(func(cx *Cx) Element {
			d := Div().ID("box").Width(100).Height(40).Background(red).Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear)
			if faded {
				d.Opacity(0)
			}
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		alpha := func(when string, want float32) {
			t.Helper()
			noErrors(t, h)
			var got float32
			if qs := quads(h, red); len(qs) == 1 {
				got = qs[0].Fill.A
			}
			if !close01(got, want) {
				t.Errorf("%s: alpha %v, want %v", when, got, want)
			}
		}
		update(h, v, func() { faded = true })
		if h.Animating() {
			t.Fatal("delayed transition should wait on a one-shot timer instead of spinning display-link frames")
		}
		genAfterStart := h.w.gen
		alpha("start", 1)
		h.Advance(25 * time.Millisecond)
		if h.w.gen != genAfterStart {
			t.Fatalf("delayed transition spun frames during Delay: gen %d -> %d", genAfterStart, h.w.gen)
		}
		alpha("delayed", 1)
		update(h, v, func() { faded = false }) // back while delayed: from 1, no motion
		update(h, v, func() { faded = true })  // a new delay from now
		genRestarted := h.w.gen
		h.Advance(40 * time.Millisecond)
		if h.w.gen != genRestarted {
			t.Fatalf("restarted delay spun frames during Delay: gen %d -> %d", genRestarted, h.w.gen)
		}
		alpha("delay restarted", 1)
		h.Advance(60 * time.Millisecond)
		alpha("halfway", 0.5)
		h.Advance(50 * time.Millisecond)
		alpha("end", 0)
		if h.Animating() {
			t.Error("still animating at the end")
		}
	})
	t.Run("effect", func(t *testing.T) {
		scaled := true
		v := newView(func(cx *Cx) Element {
			d := Div().ID("card").Width(100).Height(40).Background(red).EffectOrigin(0, 0).Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear)
			if scaled {
				d.ScaleEffect(0.5)
			}
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		width := func(when string, want float32) {
			t.Helper()
			noErrors(t, h)
			if got := quadOf(t, h, red).Bounds.W; !close01(got, want) {
				t.Errorf("%s: width %v, want %v", when, got, want)
			}
		}
		update(h, v, func() { scaled = false })
		if h.Animating() {
			t.Fatal("delayed effect should wait on a one-shot timer instead of spinning display-link frames")
		}
		genAfterStart := h.w.gen
		h.Advance(40 * time.Millisecond)
		if h.w.gen != genAfterStart {
			t.Fatalf("delayed effect spun frames during Delay: gen %d -> %d", genAfterStart, h.w.gen)
		}
		width("delayed", 50)
		h.Advance(60 * time.Millisecond)
		width("halfway", 75)
		h.Advance(50 * time.Millisecond)
		width("end", 100)
		if h.Animating() {
			t.Error("still animating at the end")
		}
	})
	t.Run("layout", func(t *testing.T) {
		v, swapped, _ := swapView(func(d *DivElement) {
			d.AnimateLayout().Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { *swapped = true })
		for _, c := range []struct {
			step time.Duration
			y    float32
		}{{0, 0}, {50 * time.Millisecond, 0}, {50 * time.Millisecond, 20}, {50 * time.Millisecond, 40}} {
			h.Advance(c.step)
			noErrors(t, h)
			if q := quadOf(t, h, red); !close01(q.Bounds.Y, c.y) {
				t.Fatalf("red at y=%v, want %v", q.Bounds.Y, c.y)
			}
		}
		if h.Animating() {
			t.Error("still animating at the end")
		}
	})
	t.Run("enter and exit", func(t *testing.T) {
		show := false
		v := newView(func(cx *Cx) Element {
			col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
			if show {
				col.Child(Div().ID("new").Height(40).Background(red).Enter(Motion{Y: 10}).Exit(Fade).Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { show = true })
		h.Advance(50 * time.Millisecond)
		if len(quads(h, red)) != 0 || !h.Animating() {
			t.Fatal("entering element visible while delayed")
		}
		h.Advance(50 * time.Millisecond)
		if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !close01(q.Bounds.Y, 45) {
			t.Fatalf("entering halfway: alpha %v y %v", q.Fill.A, q.Bounds.Y)
		}
		h.Advance(50 * time.Millisecond)
		update(h, v, func() { show = false })
		h.Advance(50 * time.Millisecond)
		if q := quadOf(t, h, red); q.Fill.A != 1 || !h.Animating() {
			t.Fatalf("exiting while delayed: alpha %v", q.Fill.A)
		}
		h.Advance(50 * time.Millisecond)
		if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) {
			t.Fatalf("exiting halfway: alpha %v", q.Fill.A)
		}
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		if len(quads(h, red)) != 0 || h.Animating() {
			t.Fatal("exit not done")
		}
	})
	t.Run("not delayed", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("col").Column().
				Child(Div().ID("src").Height(40).Background(red).Draggable(1).AnimateLayout().Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear)).
				Child(Div().ID("dst").Height(100).OnDrop(func(cx *Cx, e DropEvent) {})).
				Child(Div().ID("hover").Height(20).Background(blue).Delay(100 * time.Millisecond).HoverStyle(func(s *Style) { s.Opacity(0.5) }))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
		defer h.Close()
		must(t, h.DragTo("col/src", "col/dst"))
		h.Advance(50 * time.Millisecond)
		if q := quadOf(t, h, red); !close01(q.Bounds.Y, 35) {
			t.Fatalf("dropped element at y=%v halfway, want 35: its return is not delayed", q.Bounds.Y)
		}
		h.Advance(50 * time.Millisecond)
		must(t, h.Hover("col/hover"))
		if q := quadOf(t, h, blue); q.Fill.A != 0.5 || h.Animating() {
			t.Fatalf("change without Transition delayed: alpha %v animating %v", q.Fill.A, h.Animating())
		}
	})
	t.Run("reduced motion", func(t *testing.T) {
		v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(100 * time.Millisecond).Delay(50 * time.Millisecond) })
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetReducedMotionOverride(true) })
		update(h, v, func() { *swapped = true })
		if h.Animating() || quadOf(t, h, red).Bounds.Y != 40 {
			t.Fatal("delayed with reduced motion")
		}
	})
}

// A Delay in a state style applies to the change into that state only.
func TestStateStyleDelay(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Div().ID("box").Width(100).Height(40).Background(red).Transition(100 * time.Millisecond).Ease(Linear).
			HoverStyle(func(s *Style) { s.Opacity(0.5).Delay(100 * time.Millisecond) }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	must(t, h.Hover("root/box"))
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); q.Fill.A != 1 {
		t.Fatalf("hover delayed: alpha %v", q.Fill.A)
	}
	h.Advance(100 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.75) {
		t.Fatalf("hover halfway: alpha %v", q.Fill.A)
	}
	h.Advance(50 * time.Millisecond)
	must(t, h.Hover("root"))
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.75) {
		t.Fatalf("leaving hover not at once: alpha %v", q.Fill.A)
	}
}

// EnterTiming and ExitTiming replace Transition, Delay and Ease, with
// Timing's defaults for fields left zero.
func TestEnterExitTiming(t *testing.T) {
	show := false
	enter := Timing{Duration: 100 * time.Millisecond, Easing: Linear}
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
		if show {
			col.Child(Div().ID("new").Height(40).Background(red).Enter(Fade).Exit(Fade).Transition(400 * time.Millisecond).Delay(300 * time.Millisecond).Ease(Spring).
				EnterTiming(enter).ExitTiming(Timing{Delay: 50 * time.Millisecond}))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { show = true })
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) {
		t.Fatalf("entering halfway: alpha %v", q.Fill.A)
	}
	h.Advance(50 * time.Millisecond)
	update(h, v, func() { show = false })
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); q.Fill.A != 1 {
		t.Fatalf("exit delayed: alpha %v", q.Fill.A)
	}
	h.Advance(100 * time.Millisecond) // 200 ms with EaseOut, not 400 ms with a Spring
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.125) {
		t.Fatalf("exit halfway: alpha %v, want 1/8", q.Fill.A)
	}
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	if len(quads(h, red)) != 0 || h.Animating() {
		t.Fatal("exit not done")
	}
}

// List rows take the row element's Delay and timings (motionOnly).
func TestListRowTiming(t *testing.T) {
	items := []rowItem{{id: 1}}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
			c := red
			if r.id == 2 {
				c = blue
			}
			return Div().Height(20).Background(c).Enter(Fade).Delay(50 * time.Millisecond).EnterTiming(Timing{Duration: 100 * time.Millisecond, Delay: 20 * time.Millisecond, Easing: Linear})
		}).RowHeight(20).Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { items = append(items, rowItem{id: 2}) })
	h.Advance(20 * time.Millisecond)
	if len(quads(h, blue)) != 0 {
		t.Fatal("entering row visible while delayed")
	}
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if q := quadOf(t, h, blue); !close01(q.Fill.A, 0.5) {
		t.Fatalf("entering row halfway: alpha %v", q.Fill.A)
	}
}

// Styles with the same motion settings are equal however they were set.
func TestMotionStyleValues(t *testing.T) {
	custom := CubicBezier(0.2, 0, 0, 1)
	var a, b Style
	a.Ease(custom).ScaleEffect(0.5).EnterTiming(Timing{Duration: -1, Delay: -1})
	b.EnterTiming(Timing{}).ScaleEffect(0.5).Ease(custom)
	if a != b || a.easing() != custom {
		t.Fatal("equal settings, different styles")
	}
	// Back to a preset: no custom curve left behind.
	var c Style
	c.Ease(custom).Ease(Linear)
	if c.motion != (unique.Handle[motionStyle]{}) || c.easing() != Linear {
		t.Fatal("custom curve kept after Ease(Linear)")
	}
	var spring Style
	spring.Ease(Spring)
	if spring.motion != (unique.Handle[motionStyle]{}) {
		t.Fatal("a preset is interned")
	}
	// A state style's preset replaces a custom curve and keeps effects.
	var r Style
	r.Ease(Spring).ExitTiming(Timing{Easing: custom})
	a.apply(&r)
	m := a.motionValues()
	if a.easing() != Spring || m.ease != (Easing{}) || m.effect.scale != 0.5 || m.exit.Easing != custom || m.enter != (Timing{}) {
		t.Fatalf("apply: %+v", m)
	}
	// motionOnly keeps the timings and drops the effect.
	o := a.motionOnly()
	if mo := o.motionValues(); o.easing() != Spring || mo.effect != (effectStyle{}) || mo.exit.Easing != custom || o.set[0]&sScaleEffect != 0 {
		t.Fatalf("motionOnly: %+v", mo)
	}
}

func TestEnterAnimation(t *testing.T) {
	show := false
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
		if show {
			col.Child(Div().ID("new").Height(40).Background(red).Enter(Motion{Y: 10}).Transition(100 * time.Millisecond).Ease(Linear))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	rev := h.Rev()
	update(h, v, func() { show = true })
	if len(quads(h, red)) != 0 || !h.Animating() {
		t.Fatal("entering element starts visible")
	}
	if h.Find("col/new") == nil || h.Rev() == rev {
		t.Fatal("entering element not in the semantic tree at once")
	}
	rev = h.Rev()
	h.Advance(50 * time.Millisecond)
	q := quadOf(t, h, red)
	if !close01(q.Fill.A, 0.5) || !close01(q.Bounds.Y, 45) {
		t.Fatalf("halfway: alpha %v y %v, want 0.5 and 45", q.Fill.A, q.Bounds.Y)
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); q.Fill.A != 1 || q.Bounds.Y != 40 || h.Animating() {
		t.Fatalf("end: alpha %v y %v animating %v", q.Fill.A, q.Bounds.Y, h.Animating())
	}
	if h.Rev() != rev {
		t.Fatal("enter frames changed the revision")
	}
}

// Elements of the first frame, and those arriving inside a new container,
// do not animate in.
func TestEnterOnlyIntoShownContainer(t *testing.T) {
	show := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(Div().ID("x").Height(10).Background(blue).Enter(Fade))
		if show {
			root.Child(Div().ID("panel").Column().Child(Div().ID("y").Height(10).Background(red).Enter(Fade)))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	if h.Animating() || len(quads(h, blue)) != 1 {
		t.Fatal("first frame animates in")
	}
	update(h, v, func() { show = true })
	if h.Animating() || len(quads(h, red)) != 1 {
		t.Fatal("element inside a new container animates in")
	}
}

func TestExitGhostIsInert(t *testing.T) {
	show := true
	clicked := 0
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
		if show {
			col.Child(Div().ID("gone").Height(40).Background(red).Focusable().Label("Gone").
				OnClick(func(cx *Cx) { clicked++ }).
				Exit(Motion{X: 20}).Transition(100 * time.Millisecond).Ease(Linear))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	h.Focus("col/gone")
	update(h, v, func() { show = false })
	if h.Find("col/gone") != nil {
		t.Fatal("removed element still in the semantic tree")
	}
	if h.Focused() == "col/gone" {
		t.Fatal("removed element still focused")
	}
	if q := quadOf(t, h, red); q.Fill.A != 1 || q.Bounds.Y != 40 || !h.Animating() {
		t.Fatalf("ghost not painted in place: %+v", q)
	}
	h.ClickAt(10, 60)
	if clicked != 0 {
		t.Fatal("ghost is hit-testable")
	}
	if err := h.Press("tab"); err != nil {
		t.Fatal(err)
	}
	if h.Focused() == "col/gone" {
		t.Fatal("ghost is focusable")
	}
	rev := h.Rev()
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !close01(q.Bounds.X, 10) {
		t.Fatalf("ghost halfway: %+v", q)
	}
	h.Advance(50 * time.Millisecond)
	if len(quads(h, red)) != 0 || h.Animating() {
		t.Fatal("ghost not removed after the duration")
	}
	var ghosts int
	h.do(func() { ghosts = len(h.w.presented.exitGhosts()) })
	if ghosts != 0 || h.Rev() != rev {
		t.Fatalf("%d ghosts left, rev %d -> %d", ghosts, rev, h.Rev())
	}
}

// layerCount returns the compositing layers of the presented frame.
func layerCount(h *Headless) int {
	var n int
	h.do(func() { n = len(h.w.presented.scene.Layers) })
	return n
}

// rawQuad returns the one quad of color c as recorded, before layers.
func rawQuad(t *testing.T, h *Headless, c Color) scene.Quad {
	t.Helper()
	var out []scene.Quad
	h.do(func() {
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill.R == c.R && q.Fill.G == c.G && q.Fill.B == c.B {
				out = append(out, q)
			}
		}
	})
	if len(out) != 1 {
		t.Fatalf("%d quads of %v, want 1", len(out), c)
	}
	return out[0]
}

// Enter scales and fades the element and its children as one image, about
// its EffectOrigin, in a layer that exists only while it animates.
func TestEnterScalesInLayer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin func(d *DivElement)
		x, y   float32
	}{
		{"center", func(*DivElement) {}, 12.5, 45},
		{"top left", func(d *DivElement) { d.EffectOrigin(0, 0) }, 0, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			show := false
			v := newView(func(cx *Cx) Element {
				col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
				if show {
					d := Div().ID("new").Width(100).Height(40).Background(red).Child(Div().Size(10).Background(blue)).
						Enter(Motion{Opacity: 0.5, Scale: 0.5}).Transition(100 * time.Millisecond).Ease(Linear)
					tc.origin(d)
					col.Child(d)
				}
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			update(h, v, func() { show = true })
			h.Advance(50 * time.Millisecond)
			noErrors(t, h)
			q, c := quadOf(t, h, red), quadOf(t, h, blue)
			if !close01(q.Bounds.X, tc.x) || !close01(q.Bounds.Y, tc.y) || !close01(q.Bounds.W, 75) || !close01(q.Bounds.H, 30) {
				t.Errorf("halfway: %+v, want %v,%v 75x30", q.Bounds, tc.x, tc.y)
			}
			if !close01(q.Fill.A, 0.75) || !close01(c.Fill.A, 0.75) || !close01(c.Bounds.W, 7.5) {
				t.Errorf("halfway: alpha %v, child alpha %v width %v", q.Fill.A, c.Fill.A, c.Bounds.W)
			}
			if n, a := layerCount(h), rawQuad(t, h, red).Fill.A; n != 1 || a != 1 {
				t.Errorf("halfway: %d layers, recorded alpha %v; want 1 layer, alpha 1", n, a)
			}
			h.Advance(50 * time.Millisecond)
			if q := quadOf(t, h, red); layerCount(h) != 0 || q.Bounds != (scene.Rect{X: 0, Y: 40, W: 100, H: 40}) || q.Fill.A != 1 {
				t.Errorf("end: %d layers, %+v", layerCount(h), q)
			}
		})
	}
}

// Opacity fades the subtree as one composited group by default: overlapping
// descendants composite in a layer, while single or disjoint primitives elide
// the layer.
func TestOpacityGroupAndElision(t *testing.T) {
	t.Run("overlapping uses offscreen layer", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			d := Div().ID("card").Size(50).Background(red).Opacity(0.5).Child(Div().Size(10).Background(blue))
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		for _, c := range []Color{red, blue} {
			if raw, seen := rawQuad(t, h, c).Fill.A, quadOf(t, h, c).Fill.A; raw != 1 || !close01(seen, 0.5) {
				t.Errorf("%v: recorded alpha %v seen %v, want 1 and 0.5", c, raw, seen)
			}
		}
		if n := layerCount(h); n != 1 {
			t.Errorf("%d layers, want 1", n)
		}
	})
	t.Run("single primitive elides layer", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().ID("card").Size(50).Background(red).Border(2, blue).Opacity(0.5),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := layerCount(h); n != 0 {
			t.Fatalf("%d layers, want 0 (elided)", n)
		}
		if q := rawQuad(t, h, red); !close01(q.Fill.A, 0.5) || !close01(q.BorderColor.A, 0.5) {
			t.Errorf("elided quad alphas fill=%v border=%v, want 0.5", q.Fill.A, q.BorderColor.A)
		}
	})
	t.Run("disjoint children elide layer", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().Row().Opacity(0.5).
					Child(Div().Size(20).Background(red)).
					Child(Div().Size(20).Background(blue)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := layerCount(h); n != 0 {
			t.Fatalf("%d layers, want 0 (elided)", n)
		}
		for _, c := range []Color{red, blue} {
			if raw := rawQuad(t, h, c).Fill.A; !close01(raw, 0.5) {
				t.Errorf("%v: recorded alpha %v, want 0.5", c, raw)
			}
		}
	})
	t.Run("text keeps offscreen layer for opacity group", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Text("hello").Opacity(0.5))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := layerCount(h); n != 1 {
			t.Fatalf("%d layers, want 1 (glyphs keep offscreen layer)", n)
		}
		var layerOpacity, glyphAlpha float32
		h.do(func() {
			sc := h.w.presented.scene
			if len(sc.Layers) == 0 || len(sc.Glyphs) == 0 {
				t.Fatalf("missing layer/glyphs: layers=%d glyphs=%d", len(sc.Layers), len(sc.Glyphs))
			}
			layerOpacity = sc.Layers[0].Opacity
			glyphAlpha = sc.Glyphs[0].Color.A
		})
		if !close01(layerOpacity, 0.5) || !close01(glyphAlpha, 1) {
			t.Errorf("layerOpacity=%v glyphAlpha=%v, want 0.5 and 1", layerOpacity, glyphAlpha)
		}
	})
	t.Run("private opacity keeps offscreen layer for redact quad", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().ID("secret").Size(50).Background(red).Opacity(0.5).Private(),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := layerCount(h); n != 1 {
			t.Fatalf("%d layers, want 1 (Redact quad prevents elision)", n)
		}
	})
	t.Run("ui disjoint 8 elides and 9 falls back", func(t *testing.T) {
		for _, nChildren := range []int{8, 9} {
			t.Run(fmt.Sprint(nChildren), func(t *testing.T) {
				v := newView(func(cx *Cx) Element {
					row := Div().Row().Gap(4).Opacity(0.5)
					for range nChildren {
						row.Child(Div().Size(10).Background(red))
					}
					return Div().ID("root").Child(row)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 50, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)
				wantLayers := 0
				if nChildren > 8 {
					wantLayers = 1
				}
				if got := layerCount(h); got != wantLayers {
					t.Fatalf("%d children: layers=%d, want %d", nChildren, got, wantLayers)
				}
			})
		}
	})
	t.Run("outer rounded clip stays intact on elision", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().Size(60).Radius(12).OverflowHidden().Child(
					Div().Size(60).Background(red).Opacity(0.5),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if n := layerCount(h); n != 0 {
			t.Fatalf("%d layers, want 0", n)
		}
		var maskCount int
		var clipMaskIdx int32 = -1
		h.do(func() {
			sc := h.w.presented.scene
			maskCount = len(sc.ClipMasks)
			for k, cmd := range sc.Cmds {
				if cmd.Kind == scene.CmdQuads {
					for i := k - 1; i >= 0; i-- {
						if sc.Cmds[i].Kind == scene.CmdClip {
							clipMaskIdx = sc.Clips[sc.Cmds[i].Start].MaskIndex
							break
						}
					}
					break
				}
			}
		})
		if maskCount == 0 || clipMaskIdx < 0 {
			t.Fatalf("outer rounded mask dropped on elision: ClipMasks=%d MaskIndex=%d", maskCount, clipMaskIdx)
		}
	})
	t.Run("drag ghost keeps offscreen layer when DraggingStyle sets Opacity", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().ID("drag").Size(40).Background(red).Draggable("item").
					DraggingStyle(func(s *Style) { s.Opacity(0.4) }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
		defer h.Close()
		if err := h.StartDrag("root/drag"); err != nil {
			t.Fatal(err)
		}
		if err := h.DragOverAt("root/drag", 10, 10); err != nil {
			t.Fatal(err)
		}
		var qs []scene.Quad
		h.do(func() {
			qs = slices.Clone(h.w.presented.scene.Quads)
		})
		if len(qs) != 2 || layerCount(h) != 1 {
			t.Fatalf("quads=%d layers=%d, want 2 quads and 1 layer", len(qs), layerCount(h))
		}
		if !close01(qs[0].Fill.A, 1) || !close01(qs[1].Fill.A, 0.9) {
			t.Fatalf("quad alphas=%v, %v; want source raw=1 and drag ghost=0.9", qs[0].Fill.A, qs[1].Fill.A)
		}
	})
	t.Run("Exit preserves offscreen layer for multi-primitive opacity while single Quad or Image still elides", func(t *testing.T) {
		rgba := image.NewRGBA(image.Rect(0, 0, 10, 10))
		for i := 0; i < len(rgba.Pix); i += 4 {
			rgba.Pix[i], rgba.Pix[i+3] = 255, 255
		}
		imgData := NewImage(rgba)

		// Single Quad inside Exit still elides.
		vQuad := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().ID("one").Size(20).Background(red).Opacity(0.5).Exit(Motion{X: 10}).Transition(100 * time.Millisecond),
			)
		})
		hQuad := NewHeadless(vQuad, HeadlessOptions{Width: 100, Height: 100})
		defer hQuad.Close()
		if n := layerCount(hQuad); n != 0 {
			t.Fatalf("single Quad under Exit: layers=%d, want 0 (elided)", n)
		}

		// Single Image inside Exit still elides.
		vImg := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Image(imgData).ID("pic").Size(10).Opacity(0.5).Exit(Motion{X: 10}).Transition(100 * time.Millisecond),
			)
		})
		hImg := NewHeadless(vImg, HeadlessOptions{Width: 100, Height: 100})
		defer hImg.Close()
		if n := layerCount(hImg); n != 0 {
			t.Fatalf("single Image under Exit: layers=%d, want 0 (elided)", n)
		}

		// Multi-primitive abutting quads inside Exit must retain offscreen layer across steady and fractional CopyFrom frames.
		show := true
		vMulti := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(Div().ID("keep").Height(10))
			if show {
				col.Child(
					Div().ID("gone").Row().Opacity(0.5).Exit(Motion{Opacity: 1, X: 1}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(10).Background(red)).
						Child(Div().Size(10).Background(blue)),
				)
			}
			return col
		})
		hMulti := NewHeadless(vMulti, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
		defer hMulti.Close()
		if n := layerCount(hMulti); n != 1 {
			t.Fatalf("multi-primitive under Exit before leaving: layers=%d, want 1", n)
		}
		update(hMulti, vMulti, func() { show = false })
		hMulti.Advance(50 * time.Millisecond)
		if n := layerCount(hMulti); n != 1 {
			t.Fatalf("multi-primitive Exit ghost halfway (0.5px CopyFrom): layers=%d, want 1", n)
		}
		if r := rawQuad(t, hMulti, red); r.Fill.A != 1 || !close01(r.Bounds.X, 0.5) {
			t.Fatalf("copied red quad = %+v, want X~=0.5 and unelided Fill.A=1", r)
		}
	})
}

func TestDragOpacityGroupReplay(t *testing.T) {
	v := newView(func(*Cx) Element {
		pair := func() Element {
			return Div().Row().Opacity(0.5).
				Child(Div().Size(10).Background(red)).
				Child(Div().Size(10).Background(blue))
		}
		return Div().ID("root").Column().
			Child(Div().ID("drag").Width(20).Height(10).Draggable("item").Child(pair())).
			Child(pair())
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 50, verifyIncremental: true})
	defer h.Close()
	if got := layerCount(h); got != 0 {
		t.Fatalf("idle groups retained %d layers", got)
	}
	if err := h.StartDrag("root/drag"); err != nil {
		t.Fatal(err)
	}
	for _, dx := range []float32{24, 24.5} {
		if err := h.DragOverAt("root/drag", 10+dx, 5); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		var sc *scene.Scene
		h.do(func() { sc = h.w.presented.scene.Clone() })
		if len(sc.Layers) != 2 || len(sc.Quads) != 6 {
			t.Fatalf("dx=%v: layers=%d quads=%d, want source and ghost layers only, six quads", dx, len(sc.Layers), len(sc.Quads))
		}
		src, ghost := sc.Layers[0], sc.Layers[1]
		if src.Opacity != 0.5 || ghost.Opacity != 0.45 || ghost.Bounds.X != src.Bounds.X+dx {
			t.Fatalf("dx=%v: source=%+v ghost=%+v", dx, src, ghost)
		}
		for i := range 2 {
			q, sibling, preview := sc.Quads[i], sc.Quads[i+2], sc.Quads[i+4]
			if q.Fill.A != 1 || sibling.Fill.A != 0.5 || preview.Fill != q.Fill || preview.Bounds.X != q.Bounds.X+dx {
				t.Fatalf("dx=%v: source=%+v sibling=%+v ghost=%+v", dx, q, sibling, preview)
			}
		}
	}
	h.Drop()
	if got := layerCount(h); got != 0 {
		t.Fatalf("after drop: retained %d layers", got)
	}
}

// An exit ghost scales about its EffectOrigin and fades as one image.
func TestExitGhostScales(t *testing.T) {
	show := true
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
		if show {
			col.Child(Div().ID("gone").Width(100).Height(40).Background(red).Child(Div().Size(10).Background(blue)).
				Exit(Motion{Scale: 0.5}).EffectOrigin(0, 0).Transition(100 * time.Millisecond).Ease(Linear))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { show = false })
	if q := quadOf(t, h, red); layerCount(h) != 0 || q.Bounds.W != 100 || q.Fill.A != 1 {
		t.Fatalf("start: %d layers, %+v", layerCount(h), q)
	}
	h.Advance(50 * time.Millisecond)
	q, c := quadOf(t, h, red), quadOf(t, h, blue)
	if q.Bounds != (scene.Rect{X: 0, Y: 40, W: 75, H: 30}) || !close01(q.Fill.A, 0.5) {
		t.Errorf("halfway: %+v, want 0,40 75x30 alpha 0.5", q)
	}
	if !close01(c.Fill.A, 0.5) || !close01(c.Bounds.W, 7.5) || layerCount(h) != 1 {
		t.Errorf("halfway: child %+v, %d layers", c, layerCount(h))
	}
}

// A glide lifted out of an Opacity parent keeps the parent's opacity:
// it is painted after, and outside, the parent's layer.
func TestLiftedGlideKeepsOpacity(t *testing.T) {
	right := false
	v := newView(func(cx *Cx) Element {
		box := Div().ID("box").Height(20).Background(red).AnimateLayoutAs("box").Transition(100 * time.Millisecond).Ease(Linear)
		l := Div().ID("left").Column().Width(100).Height(100)
		r := Div().ID("right").Column().Width(100).Height(100).Background(blue).Opacity(0.5)
		if right {
			r.Child(box)
		} else {
			l.Child(box)
		}
		return Div().ID("root").Row().Child(l, r)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { right = true })
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !close01(q.Bounds.X, 50) {
		t.Fatalf("lifted glide: alpha %v x %v, want 0.5 and 50", q.Fill.A, q.Bounds.X)
	}
}

// Motion on a List row's element animates the row, about the element's
// EffectOrigin.
func TestListRowEnterEffectOrigin(t *testing.T) {
	items := []rowItem{{id: 1}}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
			c := red
			if r.id == 2 {
				c = blue
			}
			return Div().Height(20).Background(c).Enter(Motion{Opacity: 1, Scale: 0.5}).EffectOrigin(0, 0).Transition(100 * time.Millisecond).Ease(Linear)
		}).RowHeight(20).Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { items = append(items, rowItem{id: 2}) })
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if q := quadOf(t, h, blue); q.Bounds.X != 0 || !close01(q.Bounds.Y, 20) || !close01(q.Bounds.H, 15) {
		t.Fatalf("entering row: %+v, want 0,20 and height 15", q.Bounds)
	}
}

// Built-in popups scale in (D1125), also when wrapped in a new container:
// the dialog's scrim and MatchWidth's column.
func TestBuiltinPopupsEnter(t *testing.T) {
	t.Run("dialog", func(t *testing.T) {
		show := false
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().SizeFull()
			if show {
				root.Child(Dialog("dlg").Title("Title").Message("Message").Confirm("OK", nil))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { show = true })
		noErrors(t, h)
		// The first frame is fully transparent and draws nothing.
		h.Advance(50 * time.Millisecond)
		if !h.Animating() || layerCount(h) == 0 {
			t.Fatalf("dialog does not scale in: animating %v, %d layers", h.Animating(), layerCount(h))
		}
		h.Advance(time.Second)
		if h.Animating() || layerCount(h) != 0 {
			t.Fatalf("after the motion: animating %v, %d layers", h.Animating(), layerCount(h))
		}
	})
	t.Run("select", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(SelectStrings("fruit", []string{"Apple", "Banana", "Cherry"}).SelectedKey("Apple"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/fruit"))
		noErrors(t, h)
		if h.Find("root/fruit/options") == nil || len(h.Find("root/fruit/options").Children) != 3 {
			t.Fatal("the select did not open")
		}
		h.Advance(50 * time.Millisecond)
		if !h.Animating() || layerCount(h) == 0 {
			t.Fatalf("options do not scale in: animating %v, %d layers", h.Animating(), layerCount(h))
		}
		h.Advance(time.Second)
		if h.Animating() || layerCount(h) != 0 {
			t.Fatalf("after the motion: animating %v, %d layers", h.Animating(), layerCount(h))
		}
	})
}

// A native text island can neither fade nor scale: a focused field in an
// entering dialog is drawn and edited by the ui until the motion ends,
// and the island then continues from the ui's caret, without the ui's
// composition (the platform drops it too).
func TestTextFieldEditableDuringAndAfterEnter(t *testing.T) {
	show, name := false, "ab"
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().SizeFull()
		if show {
			root.Child(Dialog("dlg").Title("Rename").Content(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s })).Confirm("OK", nil))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	// The platform drives the frames, as on a desktop: the pump would spin
	// on animation frames under the frozen clock. t.Fatal cannot run on the
	// UI thread.
	h.do(func() {
		w, fw := h.w, &fakeWindow{}
		w.plat = fw
		defer func() { w.plat, w.needsFrame = nil, false }()
		frame := func(d time.Duration) {
			*w.app.clock = w.app.clock.Add(d)
			(*platformHandler)(w).Frame(platform.FrameInfo{})
		}
		show = true
		w.invalidate(v)
		frame(0)
		w.setFocus("root/dlg/body/name", true)
		frame(50 * time.Millisecond)
		if ti := fw.last(); ti == nil || ti.ID != "root/dlg/body/name" || len(w.presented.scene.Layers) == 0 {
			t.Errorf("while the dialog enters: text input %+v, %d layers", ti, len(w.presented.scene.Layers))
			return
		}
		w.textInput("c")
		frame(16 * time.Millisecond)
		if name != "abc" {
			t.Errorf("typing while the dialog enters: %q", name)
			return
		}
		glyphs := len(w.presented.scene.Glyphs)
		w.preeditInput("ü", len("ü"))
		frame(time.Second)
		ti := fw.last()
		if w.animating || !w.composing || ti == nil || ti.Text != "abc" {
			t.Errorf("after the motion: animating %v, composing %v, text input %+v", w.animating, w.composing, ti)
		}
		// Self-drawn field still renders glyphs for committed text and composition.
		if n := len(w.presented.scene.Glyphs); n < glyphs {
			t.Errorf("self-drawn composition glyphs = %d, want >= %d", n, glyphs)
		}
	})
	noErrors(t, h)
}

var green = RGB(0x00ff00)

// A static ScaleEffect draws its subtree at the scaled size, about its
// EffectOrigin, without a layer: glyphs are rasterized at the scaled size.
// Layout, hit testing, semantics and the elements after it are not scaled.
func TestScaleEffectDrawsDirectly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		origin    func(d *DivElement)
		card, kid scene.Rect
	}{
		{"center", func(*DivElement) {}, scene.Rect{X: 25, Y: 10, W: 50, H: 20}, scene.Rect{X: 25, Y: 10, W: 5, H: 5}},
		{"top left", func(d *DivElement) { d.EffectOrigin(0, 0) }, scene.Rect{W: 50, H: 20}, scene.Rect{W: 5, H: 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scale, clicks := float32(0.5), 0
			v := newView(func(cx *Cx) Element {
				d := Div().ID("card").Width(100).Height(40).Background(red).ScaleEffect(scale).
					OnClick(func(*Cx) { clicks++ }).Child(Div().Size(10).Background(blue), Text("Hi"))
				tc.origin(d)
				return Div().ID("root").Column().Child(d, Div().Width(100).Height(10).Background(green))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			glyphs := func() []scene.Glyph {
				var g []scene.Glyph
				h.do(func() { g = slices.Clone(h.w.presented.scene.Glyphs) })
				return g
			}
			if n := layerCount(h); n != 0 {
				t.Errorf("%d layers, want none", n)
			}
			if r := rawQuad(t, h, red).Bounds; r != tc.card {
				t.Errorf("card %+v, want %+v", r, tc.card)
			}
			if r := rawQuad(t, h, blue).Bounds; r != tc.kid {
				t.Errorf("child %+v, want %+v", r, tc.kid)
			}
			if r := rawQuad(t, h, green).Bounds; r != (scene.Rect{Y: 40, W: 100, H: 10}) {
				t.Errorf("next element %+v, want 0,40 100x10", r)
			}
			if b := h.Find("root/card").Bounds; b != [4]float32{0, 0, 100, 40} {
				t.Errorf("semantic bounds %v, want the layout box", b)
			}
			if h.ClickAt(95, 35); clicks != 1 {
				t.Error("a click in the layout box outside the drawing misses")
			}
			scaled := glyphs()
			update(h, v, func() { scale = 1 })
			noErrors(t, h)
			full := glyphs()
			if len(scaled) == 0 || len(scaled) != len(full) {
				t.Fatalf("%d glyphs scaled, %d unscaled", len(scaled), len(full))
			}
			for i := range scaled {
				if scaled[i].Key.Size != full[i].Key.Size/2 {
					t.Errorf("glyph %d: size %v, unscaled %v", i, scaled[i].Key.Size, full[i].Key.Size)
				}
			}
		})
	}
}

// RotationEffect, and ScaleEffect with Opacity, composite the subtree
// in a layer about the EffectOrigin; its content is recorded unscaled.
func TestEffectLayers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		style func(d *DivElement)
		want  scene.Layer
	}{
		{"rotation", func(d *DivElement) { d.RotationEffect(math.Pi / 2) },
			scene.Layer{Opacity: 1, Scale: 1, Rotation: math.Pi / 2, Origin: scene.Point{X: 50, Y: 20}}},
		{"scale and rotation", func(d *DivElement) { d.ScaleEffect(0.5).RotationEffect(1).EffectOrigin(0, 0) },
			scene.Layer{Opacity: 1, Scale: 0.5, Rotation: 1}},
		{"scale and opacity", func(d *DivElement) { d.ScaleEffect(0.5).Opacity(0.5) },
			scene.Layer{Opacity: 0.5, Scale: 0.5, Origin: scene.Point{X: 50, Y: 20}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				d := Div().ID("card").Width(100).Height(40).Background(red).Child(Div().Size(10).Background(blue))
				tc.style(d)
				return Div().ID("root").Child(d)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var layers []scene.Layer
			h.do(func() { layers = slices.Clone(h.w.presented.scene.Layers) })
			if len(layers) != 1 {
				t.Fatalf("%d layers, want 1", len(layers))
			}
			l := layers[0]
			l.Bounds = scene.Rect{}
			if l != tc.want {
				t.Errorf("layer %+v, want %+v", l, tc.want)
			}
			if r := rawQuad(t, h, red).Bounds; r != (scene.Rect{W: 100, H: 40}) {
				t.Errorf("recorded card %+v, want unscaled", r)
			}
		})
	}
}

// ScaleEffect transitions in a layer, from the value shown, and draws
// directly again when it settles; an element shown scaled does not
// animate in.
func TestScaleEffectTransition(t *testing.T) {
	scaled := true
	v := newView(func(cx *Cx) Element {
		d := Div().ID("card").Width(100).Height(40).Background(red).EffectOrigin(0, 0).Transition(100 * time.Millisecond).Ease(Linear)
		if scaled {
			d.ScaleEffect(0.5)
		}
		return Div().ID("root").Child(d)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if h.Animating() || layerCount(h) != 0 || rawQuad(t, h, red).Bounds != (scene.Rect{W: 50, H: 20}) {
		t.Fatalf("first frame: animating %v, %d layers, %+v", h.Animating(), layerCount(h), rawQuad(t, h, red).Bounds)
	}
	halfway := func(when string) {
		t.Helper()
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		raw, seen := rawQuad(t, h, red), quadOf(t, h, red)
		if n := layerCount(h); n != 1 || raw.Bounds.W != 100 || !close01(seen.Bounds.W, 75) || !close01(seen.Bounds.X, 0) {
			t.Errorf("%s: %d layers, recorded %+v, seen %+v; want 1 layer, width 100 seen 75", when, n, raw.Bounds, seen.Bounds)
		}
	}
	update(h, v, func() { scaled = false })
	halfway("scaling up")
	h.Advance(50 * time.Millisecond)
	if h.Animating() || layerCount(h) != 0 || rawQuad(t, h, red).Bounds != (scene.Rect{W: 100, H: 40}) {
		t.Errorf("settled: animating %v, %d layers, %+v", h.Animating(), layerCount(h), rawQuad(t, h, red).Bounds)
	}
	update(h, v, func() { scaled = true })
	halfway("scaling down")
	h.Advance(50 * time.Millisecond)
	if h.Animating() || layerCount(h) != 0 || rawQuad(t, h, red).Bounds != (scene.Rect{W: 50, H: 20}) {
		t.Errorf("settled again: animating %v, %d layers, %+v", h.Animating(), layerCount(h), rawQuad(t, h, red).Bounds)
	}
}

// A state style's effect transitions from the untransformed element.
func TestEffectInStateStyle(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Padding(50).Child(Div().ID("card").Width(100).Height(40).Background(red).
			EffectOrigin(0, 0).Transition(100 * time.Millisecond).Ease(Linear).HoverStyle(func(s *Style) { s.ScaleEffect(1.5) }))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	must(t, h.Hover("root/card"))
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if n, seen := layerCount(h), quadOf(t, h, red).Bounds; n != 1 || !close01(seen.W, 125) || !close01(seen.X, 50) {
		t.Errorf("hovering: %d layers, seen %+v; want 1 layer, 50,50 width 125", n, seen)
	}
	h.Advance(50 * time.Millisecond)
	if r := rawQuad(t, h, red).Bounds; h.Animating() || layerCount(h) != 0 || r != (scene.Rect{X: 50, Y: 50, W: 150, H: 60}) {
		t.Errorf("hovered: animating %v, %d layers, %+v", h.Animating(), layerCount(h), r)
	}
}

// Equal effects make equal styles: unchanged elements with effects are
// reused.
func TestEffectMemo(t *testing.T) {
	header := "a"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Text(header).ID("header"),
			Div().ID("row").Height(20).Background(red).ScaleEffect(0.9).RotationEffect(0.1).EffectOrigin(0, 0).Child(Text("row")))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	before := presentedNode(h, "root/row")
	update(h, v, func() { header = "b" })
	noErrors(t, h)
	if presentedNode(h, "root/row") != before {
		t.Error("the row with effects was built again")
	}
}

// ScaleEffect 0 or negative draws nothing; non-finite values are ignored.
func TestEffectSetterEdges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		style  func(d *DivElement)
		drawn  bool
		layers int
	}{
		{"zero", func(d *DivElement) { d.ScaleEffect(0) }, false, 0},
		{"negative", func(d *DivElement) { d.ScaleEffect(-2).RotationEffect(1) }, false, 0},
		{"NaN scale", func(d *DivElement) { d.ScaleEffect(float32(math.NaN())) }, true, 0},
		{"infinite scale", func(d *DivElement) { d.ScaleEffect(float32(math.Inf(1))) }, true, 0},
		{"infinite rotation", func(d *DivElement) { d.RotationEffect(float32(math.Inf(-1))) }, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				d := Div().ID("card").Width(100).Height(40).Background(red)
				tc.style(d)
				return Div().ID("root").Child(d)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			qs := quads(h, red)
			if drawn := len(qs) == 1 && qs[0].Bounds == (scene.Rect{W: 100, H: 40}); drawn != tc.drawn || layerCount(h) != tc.layers {
				t.Errorf("quads %+v, %d layers; want drawn %v unscaled, %d layers", qs, layerCount(h), tc.drawn, tc.layers)
			}
		})
	}
}

// Text islands cannot be scaled or rotated, like in a ContentTransform.
func TestEffectIslandErrors(t *testing.T) {
	text := ""
	for _, tc := range []struct {
		name string
		el   func() Element
	}{
		{"text field", func() Element {
			return Div().ScaleEffect(0.9).Child(TextField("f", text).OnChange(func(_ *Cx, s string) { text = s }))
		}},
		{"own effect", func() Element {
			return Div().Child(TextField("f", text).OnChange(func(_ *Cx, s string) { text = s }).RotationEffect(0.1))
		}},
		{"web view", func() Element { return Div().RotationEffect(0.1).Child(Div().Child(WebView("web").Size(50))) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(cx *Cx) Element { return tc.el() }), HeadlessOptions{Width: 200, Height: 200})
			defer h.Close()
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), "inside a ScaleEffect or RotationEffect") {
				t.Fatalf("errors = %v", errs)
			}
		})
	}
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ScaleEffect(0.9).RotationEffect(0.1).Child(Editor("ed", text).OnChange(func(_ *Cx, s string) { text = s }).Height(40))
	}))
	noErrors(t, h)
}

// Paint culling covers where effects paint: an element laid out below a
// clip but scaled or rotated into it is painted.
func TestEffectInk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		style func(d *DivElement)
	}{
		{"scale", func(d *DivElement) { d.ScaleEffect(3).EffectOrigin(0.5, 1) }},
		{"rotation", func(d *DivElement) { d.RotationEffect(math.Pi / 2) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				d := Div().ID("below").Width(100).Height(20).Shrink(0).Background(red)
				tc.style(d)
				return Div().Child(Div().ID("clip").Column().Width(100).Height(100).OverflowHidden().
					Child(Div().Height(110).Shrink(0), d))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			if qs := quads(h, red); len(qs) != 1 {
				t.Fatalf("%d quads, want the effect's", len(qs))
			}
		})
	}
}

// A rotated element whose ink misses the clip paints nothing even without
// culling (verification), though the clip inverse-rotated into its layer
// reaches its content.
func TestRotatedCull(t *testing.T) {
	for _, angle := range []float32{0.3, -0.3} {
		v := newView(func(cx *Cx) Element {
			r := Div().ID("r").Width(50).Height(30).Shrink(0).RotationEffect(angle).
				Child(Div().Width(50).Height(30).Background(red))
			return Div().Child(Div().ID("clip").Column().Width(400).Height(100).OverflowHidden().
				Child(Div().Height(110).Shrink(0), Div().Row().Shrink(0).Child(Div().Width(350).Shrink(0), r)))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 300, verifyIncremental: true})
		noErrors(t, h)
		if qs := quads(h, red); len(qs) != 0 {
			t.Errorf("angle %v: %d quads below the clip", angle, len(qs))
		}
		h.Close()
	}
}

// A Canvas in a static ScaleEffect rasterizes its paths at the scaled
// size.
func TestCanvasScaleEffect(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Canvas(func(p *Painter) {
			p.FillPath(NewPath().MoveTo(0, 0).LineTo(20, 0).LineTo(20, 10).LineTo(0, 10).Close(), Black)
		}).ID("cv").Width(50).Height(50).ScaleEffect(2).EffectOrigin(0, 0))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if b := maskCover(sceneOf(h).Masks, image.Rect(0, 0, 200, 200)); b != image.Rect(0, 0, 40, 20) {
		t.Errorf("fill covers %v, want 0,0-40,20", b)
	}
}

// Hidden(true) animates out like removal; a container removed with its
// Exit children leaves no ghosts.
func TestExitOnHideAndWithContainer(t *testing.T) {
	hide, drop := false, false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(Div().ID("h").Height(10).Background(blue).Hidden(hide).Exit(Fade))
		if !drop {
			root.Child(Div().ID("panel").Column().Child(Div().ID("y").Height(10).Background(red).Exit(Fade)))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { hide = true })
	if !h.Animating() || len(quads(h, blue)) != 1 {
		t.Fatal("hidden element does not animate out")
	}
	h.Advance(time.Second)
	update(h, v, func() { drop = true })
	if h.Animating() || len(quads(h, red)) != 0 {
		t.Fatal("child of a removed container animates out")
	}
}

func TestReducedMotion(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) {
		d.AnimateLayout().Enter(Fade).Exit(Fade).Transition(100 * time.Millisecond).HoverStyle(func(s *Style) { s.Opacity(0.5) })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetReducedMotionOverride(true) })
	if !h.App().ReducedMotion() {
		t.Fatal("ReducedMotion")
	}
	update(h, v, func() { *swapped = true })
	if h.Animating() || quadOf(t, h, red).Bounds.Y != 40 {
		t.Fatal("reorder animates with reduced motion")
	}
	if err := h.Hover("col/a"); err != nil {
		t.Fatal(err)
	}
	if h.Animating() || quadOf(t, h, red).Fill.A != 0.5 {
		t.Fatal("transition animates with reduced motion")
	}
	h.Run(func(a *App) { a.SetReducedMotionOverride(false) })
	update(h, v, func() { *swapped = false })
	if !h.Animating() {
		t.Fatal("reorder does not animate with motion back on")
	}
}

// Without a manual clock, headless windows show the final state at once.
func TestHeadlessWithoutClockIsStatic(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Enter(Fade).Exit(Fade) })
	h := headless(t, v)
	update(h, v, func() { *swapped = true })
	if h.Animating() || quadOf(t, h, red).Bounds.Y != 40 {
		t.Fatal("headless window without a manual clock animates")
	}
}

// Elements outside the visible area do not request frames.
func TestHiddenMotionRequestsNoFrames(t *testing.T) {
	swapped := false
	v := newView(func(cx *Cx) Element {
		a := Div().ID("a").Height(40).Background(red).AnimateLayout()
		b := Div().ID("b").Height(40).Background(blue).AnimateLayout()
		col := Div().ID("col").Column().Shrink(0)
		if swapped {
			col.Child(b).Child(a)
		} else {
			col.Child(a).Child(b)
		}
		return Div().ID("box").Height(50).OverflowYScroll().Column().
			Child(Div().Height(200).Shrink(0)).Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { swapped = true })
	if h.Animating() {
		t.Fatal("scrolled-out elements request frames")
	}
}

func TestHiddenListRowsStopLayoutMotion(t *testing.T) {
	hidden := false
	items := Slice([]string{"one", "two"}, func(s string) string { return s })
	v := newView(func(*Cx) Element {
		list := List("list", items, func(_ *Cx, item string, _ int) Element {
			return Div().ID("card").Height(24).AnimateLayout().Child(Text(item))
		}).Height(100).Hidden(hidden)
		return Div().Column().Child(
			Tabs("tabs", "a").Tab("a", "Selected").Tab("b", "Hover"),
			list,
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if n := presentedNode(h, "list/one/card"); n == nil || n.hidden {
		t.Fatal("the list row was not built and visible")
	}
	update(h, v, func() { hidden = true })
	h.do(func() {
		f := h.w.presented
		if n := f.byID.get("list/one/card"); n != nil && !n.hidden {
			t.Error("the list row did not inherit the list's hidden state")
		}
		if len(f.motion) != 0 {
			t.Errorf("hidden list left %d layout motion entries", len(f.motion))
		}
	})
	must(t, h.Hover("tabs/b"))
	if _, _, repainted := frameWork(h); !repainted {
		t.Fatal("the hidden list blocked tab hover repaint")
	}
	noErrors(t, h)
}

// Scrolling a container does not make AnimateLayout children glide.
func TestScrollDoesNotAnimate(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		box := Div().ID("box").Height(100).OverflowYScroll().Column()
		for i := range 10 {
			box.Child(Div().ID(string(rune('a' + i))).Height(40).Shrink(0).Background(red).AnimateLayout())
		}
		return box
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	if err := h.Scroll("box", 30); err != nil {
		t.Fatal(err)
	}
	if h.Animating() {
		t.Fatal("scrolling animates layout")
	}
}

// The Agent's wait for idle does not wait for animations to finish.
func TestAgentIdleIgnoresMotion(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(1000 * time.Millisecond) })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { *swapped = true })
	h.Advance(10 * time.Millisecond)
	var idle bool
	h.do(func() { idle = h.w.idle() })
	if !h.Animating() || !idle {
		t.Fatalf("animating %v idle %v", h.Animating(), idle)
	}
}

// AnimateLayoutAs glides an element to another parent, painted above both
// parents' clips, without exiting or entering.
func TestSharedLayoutAcrossParents(t *testing.T) {
	right := false
	v := newView(func(cx *Cx) Element {
		card := Div().ID("card").Height(40).Background(red).AnimateLayoutAs("card").
			Enter(Fade).Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear)
		l := Div().ID("left").Column().Width(100).Height(100).OverflowHidden()
		r := Div().ID("right").Column().Width(100).Height(100).OverflowHidden().Background(blue)
		if right {
			r.Child(card)
		} else {
			l.Child(card)
		}
		return Div().ID("root").Row().Child(l).Child(r)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	update(h, v, func() { right = true })
	if h.Find("root/right/card") == nil || h.Find("root/left/card") != nil || !h.Animating() {
		t.Fatal("move not animating")
	}
	last := func() scene.Quad {
		var q scene.Quad
		h.do(func() { q = h.w.presented.scene.Quads[len(h.w.presented.scene.Quads)-1] })
		return q
	}
	// One quad (no exit ghost), opaque (no enter), still in the left
	// column although the right column clips its children.
	if q := quadOf(t, h, red); q.Fill.A != 1 || q.Bounds.X != 0 || last() != q {
		t.Fatalf("start: %+v", q)
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Bounds.X, 50) || last() != q {
		t.Fatalf("halfway: %+v", q)
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); q.Bounds.X != 100 || h.Animating() {
		t.Fatalf("end: %+v animating %v", q, h.Animating())
	}
	h.do(func() {
		if len(h.w.shared) != 1 {
			t.Errorf("%d shared animations", len(h.w.shared))
		}
	})
	// Moved back, it glides back.
	update(h, v, func() { right = false })
	if q := quadOf(t, h, red); q.Bounds.X != 100 || !h.Animating() {
		t.Fatalf("moved back: %+v", q)
	}
	h.Advance(time.Second)
	h.do(func() {
		if s := h.w.shared["card"]; s == nil || s.id != "root/left/card" {
			t.Errorf("shared state %+v", s)
		}
	})
}

// Motion elements do not keep their view from being kept (ADR-020): full
// frames during the motion keep it and still move and enter its elements.
func TestMotionInKeptViews(t *testing.T) {
	green := RGB(0x00ff00)
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		space, extra := float32(0), false
		boxes := newView(func(cx *Cx) Element {
			col := Div().ID("col").Column().Child(
				Div().ID("a").Height(40).Background(red).AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear))
			if extra {
				col.Child(Div().ID("c").Height(40).Background(green).Enter(Motion{Y: 10}).Transition(100 * time.Millisecond).Ease(Linear))
			}
			return col
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Div().Height(space).Shrink(0), Embed(boxes))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 300, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		expectKept(t, h, root, func() { space = 20 })
		if q := quadOf(t, h, red); q.Bounds.Y != 0 || !h.Animating() {
			t.Fatalf("kept element moved by 20: y %v animating %v, want a glide from 0", q.Bounds.Y, h.Animating())
		}
		before := keptViews(h)
		advanceBuilt(h, 50*time.Millisecond)
		if q := quadOf(t, h, red); !close01(q.Bounds.Y, 10) || keptViews(h) == before {
			t.Fatalf("halfway: y %v, kept %d views, want 10 in a kept view", q.Bounds.Y, keptViews(h)-before)
		}
		h.Advance(50 * time.Millisecond)
		if q := quadOf(t, h, red); q.Bounds.Y != 20 || h.Animating() {
			t.Fatalf("end: y %v animating %v", q.Bounds.Y, h.Animating())
		}
		update(h, boxes, func() { extra = true })
		before = keptViews(h)
		advanceBuilt(h, 50*time.Millisecond)
		if q := quadOf(t, h, green); !close01(q.Fill.A, 0.5) || !close01(q.Bounds.Y, 65) || keptViews(h) == before {
			t.Fatalf("entering halfway: alpha %v y %v, kept %d views", q.Fill.A, q.Bounds.Y, keptViews(h)-before)
		}
		noErrors(t, h)
	})
}

// An element memo can hold a motion element (ADR-020): reused, it glides.
func TestMotionInElementMemo(t *testing.T) {
	space := float32(0)
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Div().Height(space).Shrink(0),
			Div().ID("card").Column().Child(Div().ID("box").Height(40).Background(red).AnimateLayout().Transition(100*time.Millisecond).Ease(Linear)))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	var reused int
	h.do(func() { reused = h.w.reusedElems })
	update(h, root, func() { space = 30 })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems == reused {
			t.Error("the card's memo was not reused")
		}
	})
	if q := quadOf(t, h, red); q.Bounds.Y != 0 || !h.Animating() {
		t.Fatalf("start: y %v animating %v", q.Bounds.Y, h.Animating())
	}
	h.Advance(50 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 15) {
		t.Fatalf("halfway: y %v, want 15", q.Bounds.Y)
	}
	noErrors(t, h)
}

// A shared-layout glide inside another one is lifted as well: both are
// painted above the clips of their old and new parents.
func TestNestedSharedLayoutLift(t *testing.T) {
	right := false
	v := newView(func(cx *Cx) Element {
		outer := Div().ID("outer").Column().Height(60).Background(red).AnimateLayoutAs("outer").Transition(100 * time.Millisecond).Ease(Linear).
			Child(Div().ID("inner").Height(20).Background(blue).AnimateLayoutAs("inner").Transition(100 * time.Millisecond).Ease(Linear))
		l := Div().ID("left").Column().Width(100).Height(100).OverflowHidden()
		r := Div().ID("right").Column().Width(100).Height(100).OverflowHidden()
		if right {
			r.Child(outer)
		} else {
			l.Child(outer)
		}
		return Div().ID("root").Row().Child(l).Child(r)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { right = true })
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	o, i := quadOf(t, h, red), quadOf(t, h, blue)
	if !close01(o.Bounds.X, 50) || !close01(i.Bounds.X, 50) {
		t.Fatalf("halfway: outer x %v inner x %v, want 50", o.Bounds.X, i.Bounds.X)
	}
	h.do(func() {
		qs := h.w.presented.scene.Quads
		if qs[len(qs)-1] != i {
			t.Error("the inner glide is not painted last")
		}
	})
}

// advanceBuilt advances the frame clock like Headless.Advance, but builds
// the frame in full, as after an input event during an animation.
func advanceBuilt(h *Headless, d time.Duration) {
	h.do(func() {
		*h.app.clock = h.app.clock.Add(d)
		h.w.markDirty()
	})
}

// frameWork returns the renders and layouts so far and whether the
// presented frame was repainted.
func frameWork(h *Headless) (renders, layouts int, repainted bool) {
	h.do(func() { renders, layouts, repainted = h.w.renders, h.w.layouts, h.w.presented.repainted })
	return renders, layouts, repainted
}

// Glides, enter animations and exit ghosts advance by repainting the
// presented frame (D1065): no view renders and nothing is laid out.
func TestMotionRepaints(t *testing.T) {
	green := RGB(0x00ff00)
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		moved := false
		v := newView(func(cx *Cx) Element {
			col := Div().ID("col").Column()
			if moved {
				col.Child(Div().ID("t").Height(20).Background(green).Enter(Motion{Y: 10}).Transition(100 * time.Millisecond).Ease(Linear))
			}
			col.Child(Div().ID("a").Height(40).Background(red).AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear))
			if !moved {
				col.Child(Div().ID("x").Height(30).Background(blue).Exit(Fade).Transition(100 * time.Millisecond).Ease(Linear))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: verify})
		defer h.Close()
		update(h, v, func() { moved = true })
		r0, l0, _ := frameWork(h)
		h.Advance(50 * time.Millisecond)
		if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 {
			t.Fatalf("halfway: repainted %v, renders %d->%d, layouts %d->%d", rp, r0, r, l0, l)
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.Y, 10) {
			t.Errorf("glide halfway: y %v, want 10", q.Bounds.Y)
		}
		if q := quadOf(t, h, green); !close01(q.Fill.A, 0.5) || !close01(q.Bounds.Y, 5) {
			t.Errorf("enter halfway: alpha %v y %v, want 0.5 and 5", q.Fill.A, q.Bounds.Y)
		}
		if q := quadOf(t, h, blue); !close01(q.Fill.A, 0.5) || q.Bounds.Y != 40 {
			t.Errorf("exit halfway: alpha %v y %v, want 0.5 and 40", q.Fill.A, q.Bounds.Y)
		}
		h.Advance(50 * time.Millisecond)
		if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 || h.Animating() {
			t.Fatalf("end: repainted %v, renders %d->%d, layouts %d->%d, animating %v", rp, r0, r, l0, l, h.Animating())
		}
		if q := quadOf(t, h, red); q.Bounds.Y != 20 || len(quads(h, blue)) != 0 {
			t.Fatalf("end: y %v, %d ghost quads", q.Bounds.Y, len(quads(h, blue)))
		}
		noErrors(t, h)
	})
}

// Motion advances by building while a color transition runs, even one out
// of view, as the motion can bring it into view; and while a WebView host
// has to follow it (D1065).
func TestMotionBuildsWithTransitionsAndHosts(t *testing.T) {
	t.Run("transition", func(t *testing.T) {
		moved := false
		v := newView(func(cx *Cx) Element {
			space, c := float32(0), RGB(0x202020)
			if moved {
				space, c = 300, RGB(0xe0e0e0)
			}
			return Div().ID("col").Column().Child(Div().Height(space).Shrink(0)).
				Child(Div().ID("a").Column().Height(40).Background(red).AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear).
					Child(Div().ID("c").Height(10).Background(c).Transition(100 * time.Millisecond)))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { moved = true })
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		if _, _, rp := frameWork(h); rp {
			t.Fatal("halfway frame repainted")
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.Y, 150) {
			t.Fatalf("halfway: y %v, want 150", q.Bounds.Y)
		}
	})
	t.Run("host", func(t *testing.T) {
		space := float32(0)
		v := newView(func(cx *Cx) Element {
			return Div().ID("col").Column().Child(Div().Height(space).Shrink(0)).
				Child(Div().ID("a").Column().AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear).
					Child(WebView("web").Width(100).Height(40)))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { space = 40 })
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			f := h.w.presented
			if f.repainted || len(f.hostSpecs) != 1 || !close01(f.hostSpecs[0].Rect.Y, 20) {
				t.Fatalf("halfway: repainted %v, host specs %+v", f.repainted, f.hostSpecs)
			}
		})
	})
}

// A spinner frame that looks the same is not skipped while motion moves
// (D202, D1065).
func TestMotionNotSkippedWithIndicator(t *testing.T) {
	space := float32(0)
	v := newView(func(cx *Cx) Element {
		return Div().ID("col").Column().Child(Spinner().ID("spin"), Div().Height(space).Shrink(0),
			Div().ID("a").Height(20).Background(red).AnimateLayout().Transition(100*time.Millisecond).Ease(Linear))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	update(h, v, func() { space = 40 })
	y0 := quadOf(t, h, red).Bounds.Y
	for i := 1; i <= 4; i++ {
		g := gen(h)
		h.Advance(10 * time.Millisecond) // too soon for the spinner to move
		if q := quadOf(t, h, red); gen(h) == g || !close01(q.Bounds.Y, y0+4*float32(i)) {
			t.Fatalf("frame %d: y %v, want %v (generation %d -> %d)", i, q.Bounds.Y, y0+4*float32(i), g, gen(h))
		}
	}
	noErrors(t, h)
}

// A dropped AnimateLayout element glides from where its preview was let go.
func TestDropGlidesFromPreview(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("col").Column().
			Child(Div().ID("src").Height(40).Background(red).Draggable(1).AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear).
				DraggingStyle(func(s *Style) { s.Opacity(0.4) })).
			Child(Div().ID("dst").Height(100).OnDrop(func(cx *Cx, e DropEvent) {}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true})
	defer h.Close()
	if err := h.DragTo("col/src", "col/dst"); err != nil {
		t.Fatal(err)
	}
	// Center 20 to center 90: the preview was 70px lower.
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 70) || q.Fill.A != 1 || !h.Animating() {
		t.Fatalf("after drop: %+v animating %v", q, h.Animating())
	}
	h.Advance(100 * time.Millisecond)
	if q := quadOf(t, h, red); q.Bounds.Y != 0 || h.Animating() {
		t.Fatalf("end: %+v", q)
	}
	// Cancelled with Escape, it glides back too.
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(h.StartDrag("col/src"))
	must(h.DragOver("col/dst"))
	must(h.Press("escape"))
	if q := quadOf(t, h, red); !close01(q.Bounds.Y, 70) || !h.Animating() {
		t.Fatalf("after cancel: %+v", q)
	}
}

// Toasts slide in, fade out when dismissed and the others glide.
func TestToastMotion(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, ManualClock: true})
	defer h.Close()
	var first string
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		first = cx.Toast(Toast{Text: "one", Duration: time.Second})
		cx.Toast(Toast{Text: "two", Duration: -1})
	})
	if !h.Animating() {
		t.Fatal("toasts do not animate in")
	}
	h.Advance(500 * time.Millisecond)
	if h.Animating() {
		t.Fatal("toasts still entering")
	}
	h.Advance(600 * time.Millisecond) // the first one times out
	ghosts := func() (n int) {
		h.do(func() { n = len(h.w.presented.exitGhosts()) })
		return n
	}
	if h.Find(first) != nil || ghosts() != 1 || !h.Animating() {
		t.Fatalf("dismissed toast: ghosts %d animating %v", ghosts(), h.Animating())
	}
	h.Advance(500 * time.Millisecond)
	if ghosts() != 0 || h.Animating() {
		t.Fatal("toast ghost not removed")
	}
}

// GPU check: a gliding box (with clipped text inside) is rendered at its
// painted place, not its laid-out one.
func TestScreenshotMotion(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) {
		d.AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear).OverflowHidden().Child(Text("glide").TextColor(Black))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, Scale: 2, ManualClock: true})
	defer h.Close()
	update(h, v, func() { *swapped = true })
	h.Advance(50 * time.Millisecond)
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	// Both boxes are 20px (40 physical) from their start: red covers
	// y 20..60 and blue 20..60 too, red painted last.
	at := func(x, y int) [3]uint8 {
		c := img.RGBAAt(x, y)
		return [3]uint8{c.R, c.G, c.B}
	}
	if got := at(180, 110); got != [3]uint8{255, 0, 0} {
		t.Errorf("gliding red box at %v", got)
	}
	if got := at(180, 20); got == [3]uint8{255, 0, 0} || got == [3]uint8{0, 0, 255} {
		t.Errorf("top strip still painted: %v", got)
	}
	dark := func(y0, y1 int) (n int) {
		for y := y0; y < y1; y++ {
			for x := 0; x < 120; x++ {
				if c := img.RGBAAt(x, y); c.R < 80 && c.G < 80 && c.B < 80 {
					n++
				}
			}
		}
		return n
	}
	// The text is at the top of the painted box, not of the laid-out one
	// (physical y 80 for red).
	if in, out := dark(40, 76), dark(80, 120); in < 20 || out > 0 {
		t.Errorf("text did not move with its box: %d dark pixels inside, %d below", in, out)
	}
}

func setTestMotionMode(h *Headless, mode platform.MotionMode) {
	h.Run(func(a *App) {
		before := a.motionMode()
		a.systemMotion = mode
		a.sysPrefs.ReducedMotion = mode != platform.MotionFull
		a.motionModeChanged(before)
	})
}

var motionModes = []struct {
	name string
	mode platform.MotionMode
}{
	{"full", platform.MotionFull},
	{"without movement", platform.MotionWithoutMovement},
	{"instant", platform.MotionInstant},
}

func TestMotionModesTransitions(t *testing.T) {
	for _, tt := range motionModes {
		t.Run(tt.name, func(t *testing.T) {
			changed := false
			root := newView(func(*Cx) Element {
				card := Div().ID("card").Size(80).Transition(100 * time.Millisecond).Delay(40 * time.Millisecond).Ease(Linear)
				if changed {
					return card.Background(White).Border(1, White).TextColor(White).Opacity(0.5).
						ScaleEffect(0.5).RotationEffect(1)
				}
				return card.Background(Black).Border(1, Black).TextColor(Black)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, tt.mode)
			update(h, root, func() { changed = true })
			check := func(fraction, scale, rotation float32) {
				t.Helper()
				h.do(func() {
					n := h.w.presented.byID.get("card")
					for _, c := range []Color{n.style.bg, n.style.borderC, n.style.textColor} {
						if c != vecColor(vec4{fraction, fraction, fraction, 1}) {
							t.Errorf("color %v at fraction %v", c, fraction)
						}
					}
					opacity := n.style.opacity
					if n.fading {
						opacity = n.fade
					}
					if want := 1 - 0.5*fraction; !close01(opacity, want) {
						t.Errorf("opacity %v, want %v", opacity, want)
					}
					s, r := n.style.effectTransform()
					if !close01(s, scale) || !close01(r, rotation) {
						t.Errorf("effect scale %v rotation %v, want %v and %v", s, r, scale, rotation)
					}
				})
			}
			switch tt.mode {
			case platform.MotionFull:
				check(0, 1, 0)
				h.Advance(90 * time.Millisecond)
				check(0.5, 0.75, 0.5)
			case platform.MotionWithoutMovement:
				check(0, 0.5, 1)
				h.Advance(90 * time.Millisecond)
				check(0.5, 0.5, 1)
			case platform.MotionInstant:
				check(1, 0.5, 1)
				if h.Animating() {
					t.Fatal("instant transitions requested a frame")
				}
			}
			noErrors(t, h)
		})
	}
}

func TestMotionModesEnterExit(t *testing.T) {
	for _, tt := range motionModes {
		t.Run(tt.name, func(t *testing.T) {
			show := false
			v := newView(func(*Cx) Element {
				root := Div().ID("root").Column()
				if show {
					timing := Timing{Duration: 100 * time.Millisecond, Delay: 20 * time.Millisecond, Easing: Linear}
					move := Motion{Y: 20, Scale: 0.5, Opacity: 1}
					root.Child(Div().ID("move").Size(40).Background(red).EffectOrigin(0, 0).
						Enter(move).Exit(move).EnterTiming(timing).ExitTiming(timing))
					move.Opacity = 0.5
					root.Child(Div().ID("fade").Size(40).Background(blue).EffectOrigin(0, 0).
						Enter(move).Exit(move).EnterTiming(timing).ExitTiming(timing))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, tt.mode)
			update(h, v, func() { show = true })
			check := func(color Color, y, width, opacity float32) {
				t.Helper()
				q := quadOf(t, h, color)
				if !close01(q.Bounds.Y, y) || !close01(q.Bounds.W, width) || !close01(q.Fill.A, opacity) {
					t.Errorf("quad %v, want y %v, width %v, opacity %v", q, y, width, opacity)
				}
			}
			switch tt.mode {
			case platform.MotionFull:
				check(red, 20, 20, 1)
			case platform.MotionWithoutMovement:
				if len(quads(h, red)) != 0 || h.Animating() {
					t.Fatalf("movement-only Enter should wait at opacity zero without spinning frames (quads=%d animating=%v)", len(quads(h, red)), h.Animating())
				}
				check(blue, 40, 40, 0.5)
			case platform.MotionInstant:
				check(red, 0, 40, 1)
			}
			h.Advance(70 * time.Millisecond)
			if tt.mode == platform.MotionWithoutMovement {
				check(red, 0, 40, 0.5)
				check(blue, 40, 40, 0.75)
			}
			h.Advance(50 * time.Millisecond)
			update(h, v, func() { show = false })
			if h.Find("root/move") != nil || h.Find("root/fade") != nil {
				t.Fatal("exit ghost is still in the semantic tree")
			}
			if tt.mode == platform.MotionInstant {
				if len(quads(h, red)) != 0 || h.Animating() {
					t.Fatal("instant exit left a ghost")
				}
			} else {
				check(red, 0, 40, 1)
				h.Advance(70 * time.Millisecond)
				if tt.mode == platform.MotionFull {
					check(red, 10, 30, 1)
				} else {
					check(red, 0, 40, 0.5)
					check(blue, 40, 40, 0.75)
				}
				h.Advance(50 * time.Millisecond)
				if h.Animating() || len(quads(h, red)) != 0 {
					t.Fatal("ghost outlasted declared timing")
				}
			}
			noErrors(t, h)
		})
	}
}

func TestMotionModesLayoutAndDrag(t *testing.T) {
	for _, tt := range motionModes {
		t.Run(tt.name, func(t *testing.T) {
			moved := false
			root := newView(func(*Cx) Element {
				left := Div().ID("left").Column().Width(100)
				right := Div().ID("right").Column().Width(100).Height(100).OnDrop(func(*Cx, DropEvent) {})
				local := Div().ID("local").Height(40).Background(blue).Draggable(1).AnimateLayout().Transition(100 * time.Millisecond).Delay(40 * time.Millisecond)
				shared := Div().ID("shared").Height(40).Background(red).AnimateLayoutAs("shared").Transition(100 * time.Millisecond).Delay(40 * time.Millisecond)
				if moved {
					left.Child(Div().Height(40), local)
					right.Child(shared)
				} else {
					left.Child(local, shared)
				}
				return Div().ID("root").Row().Child(left, right)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			setTestMotionMode(h, tt.mode)
			update(h, root, func() { moved = true })
			check := func(moving bool, x, y float32) {
				t.Helper()
				if h.Animating() != moving || quadOf(t, h, red).Bounds.X != x || quadOf(t, h, blue).Bounds.Y != y {
					t.Errorf("layout did not reach x=%v y=%v (animating=%v)", x, y, moving)
				}
			}
			full := tt.mode == platform.MotionFull
			if full {
				check(false, 0, 0)
				h.Advance(40 * time.Millisecond)
				check(true, 0, 0)
				h.Advance(100 * time.Millisecond)
			}
			check(false, 100, 40)
			must(t, h.DragTo("root/left/local", "root/right"))
			if !full {
				check(false, 100, 40)
			} else if !h.Animating() {
				t.Error("drag return did not animate")
			}
			noErrors(t, h)
		})
	}
}

type motionTestPlatform struct {
	platform.Platform
	mode    platform.MotionMode
	changed func()
}

func (p *motionTestPlatform) DarkAppearance() bool               { return false }
func (p *motionTestPlatform) WatchAppearance(changed func())     { p.changed = changed }
func (p *motionTestPlatform) DoubleClickInterval() time.Duration { return 0 }
func (p *motionTestPlatform) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction {
		return platform.MotionWithoutMovement
	}
	return p.mode
}

func TestSystemMotionPreferenceUpdatesIdleWindow(t *testing.T) {
	p := &motionTestPlatform{}
	reducedInRender := false
	renderCount := 0
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renderCount++
		}
		reducedInRender = cx.ReducedMotion()
		return Div()
	})
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
	defer h.Close()
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	withPlatform := func(fn func(*App)) {
		h.Run(func(a *App) {
			a.plat = p
			defer func() { a.plat = nil }()
			fn(a)
		})
	}
	withPlatform(func(a *App) { a.watchSystemPreferences() })
	for _, mode := range []platform.MotionMode{platform.MotionWithoutMovement, platform.MotionInstant, platform.MotionFull} {
		g := gen(h)
		prevRenders := renderCount
		prevReduced := reducedInRender
		withPlatform(func(*App) {
			p.mode = mode
			p.changed()
		})
		wantReduced := mode != platform.MotionFull
		if gen(h) != g+1 || reducedInRender != wantReduced {
			t.Fatalf("mode %v: change did not reach the next frame of an idle window", mode)
		}
		if !verifyNotify && wantReduced == prevReduced && renderCount != prevRenders {
			t.Fatalf("mode %v: unchanged ReducedMotion()=%v needlessly re-rendered view (%d -> %d)", mode, wantReduced, prevRenders, renderCount)
		}
	}
	withPlatform(func(a *App) {
		a.SetReducedMotionOverride(true)
		if a.motionMode() != platform.MotionWithoutMovement {
			t.Error("force reduction did not use the platform's reduced mode")
		}
		p.mode = platform.MotionInstant
		p.changed()
		if a.motionMode() != platform.MotionWithoutMovement {
			t.Error("system change replaced the override")
		}
		a.SetReducedMotionOverride(false)
		if a.ReducedMotion() {
			t.Error("force full motion did not override the system")
		}
		a.ClearReducedMotionOverride()
		if a.motionMode() != platform.MotionInstant || !a.ReducedMotion() {
			t.Error("clear override did not resume following system preference")
		}
	})
	noErrors(t, h)
}

func TestHeadlessInstantMotionIsNotASystemPreference(t *testing.T) {
	v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(100 * time.Millisecond).Delay(50 * time.Millisecond) })
	h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100})
	defer h.Close()
	h.Run(func(a *App) {
		if a.ReducedMotion() {
			t.Error("Headless without ManualClock reported a reduced-motion preference")
		}
		a.SetReducedMotionOverride(false)
	})
	update(h, v, func() { *swapped = true })
	if h.Animating() || quadOf(t, h, red).Bounds.Y != 40 {
		t.Fatal("Headless without ManualClock did not snap layout")
	}
	noErrors(t, h)
}

func TestExitInRoundedOverflowHiddenParentNoDoubleOrLostMask(t *testing.T) {
	hasParentMaskAt := func(sc *scene.Scene, x float32, radius float32) bool {
		for _, m := range sc.ClipMasks {
			if m.Radii == scene.UniformRadii(radius) && m.Rect.X == x {
				return true
			}
		}
		return false
	}

	t.Run("child with OverflowHidden and Opacity keeps offscreen layer and avoids parent mask duplication", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			p := Div().ID("parent").Size(100).Radius(16).OverflowHidden()
			if show {
				p.Child(
					Div().ID("child").Size(60).OverflowHidden().Opacity(0.5).Exit(Motion{Opacity: 1, X: 20}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(80).Background(red)),
				)
			}
			return Div().ID("root").Child(p)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		if n := layerCount(h); n != 1 {
			t.Fatalf("steady clipped Exit+Opacity child layers = %d, want 1", n)
		}
		update(h, v, func() { show = false })
		h.Advance(50 * time.Millisecond) // dx = 10 (integer shift)
		noErrors(t, h)
		h.do(func() {
			sc := h.w.presented.scene
			if len(sc.Layers) != 1 {
				t.Fatalf("ghost CopyInOuterClip layers = %d, want 1 preserved offscreen layer", len(sc.Layers))
			}
			if len(sc.ClipMasks) != 1 || hasParentMaskAt(sc, 10, 16) {
				t.Fatalf("parent rounded mask duplicated at ghost offset: ClipMasks=%+v", sc.ClipMasks)
			}
		})
	})

	t.Run("multi-quad Opacity Exit preserves offscreen layer across integer CopyInOuterClip shift", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			p := Div().ID("parent").Size(100).Radius(16).OverflowHidden()
			if show {
				p.Child(
					Div().ID("child").Row().Opacity(0.5).Exit(Motion{Opacity: 1, X: 20}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(10).Background(red)).
						Child(Div().Size(10).Background(blue)),
				)
			}
			return Div().ID("root").Child(p)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, ManualClock: true})
		defer h.Close()
		update(h, v, func() { show = false })
		h.Advance(50 * time.Millisecond) // dx = 10 (disjoint pixel footprints)
		noErrors(t, h)
		if n := layerCount(h); n != 1 {
			t.Fatalf("multi-quad integer-shifted Exit ghost layers = %d, want 1", n)
		}
		if r := rawQuad(t, h, red); r.Fill.A != 1 || r.Bounds.X != 10 {
			t.Fatalf("copied red quad = %+v, want X=10 Fill.A=1", r)
		}
	})

	t.Run("unlayered rounded child inside rounded parent skips parent mask copy while translating and fading", func(t *testing.T) {
		// Direct slide (Opacity: 1): child mask chains directly onto dst parent mask dst[0] without duplicating src[0].
		show := true
		v := newView(func(cx *Cx) Element {
			p := Div().ID("parent").Size(100).Radius(16).OverflowHidden()
			if show {
				p.Child(
					Div().ID("child").Size(60).Radius(8).OverflowHidden().Exit(Motion{Opacity: 1, X: 20}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(60).Background(red)),
				)
			}
			return Div().ID("root").Child(p)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		update(h, v, func() { show = false })
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			sc := h.w.presented.scene
			if len(sc.ClipMasks) != 2 || hasParentMaskAt(sc, 10, 16) {
				t.Fatalf("direct slide want [parent@0(R=16), child@10(R=8)] without duplicated parent@10: %+v", sc.ClipMasks)
			}
			if sc.ClipMasks[1].Parent != 0 || sc.ClipMasks[1].Radii != scene.UniformRadii(8) || sc.ClipMasks[1].Rect.X != 10 {
				t.Fatalf("direct slide child mask = %+v, want Parent=0 Radii=8 X=10", sc.ClipMasks[1])
			}
		})

		// Fade + slide (Opacity: 0): parent@0 clips outside fade layer while child@10 sits inside layer (Parent=-1), still no parent@10 copy.
		showFade := true
		vFade := newView(func(cx *Cx) Element {
			p := Div().ID("parent").Size(100).Radius(16).OverflowHidden()
			if showFade {
				p.Child(
					Div().ID("child").Size(60).Radius(8).OverflowHidden().Exit(Motion{Opacity: 0, X: 20}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(60).Background(red)),
				)
			}
			return Div().ID("root").Child(p)
		})
		hFade := NewHeadless(vFade, HeadlessOptions{Width: 120, Height: 120, ManualClock: true, verifyIncremental: true})
		defer hFade.Close()
		update(hFade, vFade, func() { showFade = false })
		hFade.Advance(50 * time.Millisecond)
		noErrors(t, hFade)
		hFade.do(func() {
			sc := hFade.w.presented.scene
			if len(sc.ClipMasks) != 2 || hasParentMaskAt(sc, 10, 16) {
				t.Fatalf("fading slide want [parent@0(R=16), child@10(R=8)] without duplicated parent@10: %+v", sc.ClipMasks)
			}
			if sc.ClipMasks[1].Parent != -1 || sc.ClipMasks[1].Radii != scene.UniformRadii(8) || sc.ClipMasks[1].Rect.X != 10 {
				t.Fatalf("fading slide child mask = %+v, want Parent=-1 Radii=8 X=10", sc.ClipMasks[1])
			}
		})
	})

	t.Run("anonymous rounded OverflowHidden wrapper between anchor and clipped exiting child is preserved", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			wrap := Div().Size(80).Radius(8).OverflowHidden() // intentionally no ID -> anchor is "root"
			if show {
				wrap.Child(
					Div().ID("child").Size(60).OverflowHidden().Exit(Motion{Opacity: 1, X: 20}).Transition(100 * time.Millisecond).Ease(Linear).
						Child(Div().Size(60).Background(red)),
				)
			}
			return Div().ID("root").Size(120).Radius(16).OverflowHidden().Child(wrap)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120, ManualClock: true})
		defer h.Close()
		update(h, v, func() { show = false })
		h.Advance(50 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			sc := h.w.presented.scene
			if !hasParentMaskAt(sc, 0, 16) || !hasParentMaskAt(sc, 10, 8) {
				t.Fatalf("expected parent R=16@0 and anonymous wrapper R=8@10: ClipMasks=%+v", sc.ClipMasks)
			}
			if hasParentMaskAt(sc, 10, 16) {
				t.Fatalf("root anchor mask R=16 unexpectedly duplicated at X=10: %+v", sc.ClipMasks)
			}
		})
	})
}

func TestExitInAnonymousOpacityWrapperPreservesAlpha(t *testing.T) {
	timing := Timing{Duration: 100 * time.Millisecond, Easing: Linear}

	t.Run("single primitive ghost preserves anonymous opacity without double multiplying root opacity", func(t *testing.T) {
		show := true
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Size(200).Opacity(0.8)
			if show {
				root.Child(Div().Opacity(0.5).Child(
					Div().ID("child").Size(40).Background(red).Exit(Fade).ExitTiming(timing),
				))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		if got := quadOf(t, h, red).Fill.A; !close01(got, 0.4) {
			t.Fatalf("initial alpha = %v, want 0.4 (0.8 * 0.5)", got)
		}

		update(h, v, func() { show = false })
		if !h.Animating() {
			t.Fatal("expected exit ghost to animate")
		}
		// Exit frame 0 must keep anonymous wrapper 0.5 and exclude persistent root 0.8 from EnclosingLayerOpacity.
		if got := quadOf(t, h, red).Fill.A; !close01(got, 0.4) {
			t.Fatalf("exit start alpha = %v, want 0.4 (must neither jump to 0.8 nor double-multiply to 0.32)", got)
		}

		h.Advance(50 * time.Millisecond)
		if got := quadOf(t, h, red).Fill.A; !close01(got, 0.2) {
			t.Fatalf("exit midpoint alpha = %v, want 0.2", got)
		}

		h.Advance(60 * time.Millisecond)
		if h.Animating() || len(quads(h, red)) != 0 {
			t.Fatalf("expected exit completion: animating=%v quads=%d", h.Animating(), len(quads(h, red)))
		}
		noErrors(t, h)
	})

	t.Run("overlapping primitives ghost keeps offscreen layer with enclosing anonymous opacity", func(t *testing.T) {
		show := true
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Size(200)
			if show {
				root.Child(Div().Opacity(0.5).Child(
					Div().ID("multi").Size(40).Background(red).Exit(Fade).ExitTiming(timing).
						Child(Div().Size(40).Background(blue)),
				))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		update(h, v, func() { show = false })
		hasLayerOpacity := func(want float32) bool {
			found := false
			h.do(func() {
				for _, l := range h.w.presented.scene.Layers {
					if close01(l.Opacity, want) {
						found = true
						break
					}
				}
			})
			return found
		}
		if !hasLayerOpacity(0.5) {
			t.Fatal("expected unelided offscreen ghost layer with Opacity 0.5")
		}
		if gotR, gotB := quadOf(t, h, red).Fill.A, quadOf(t, h, blue).Fill.A; !close01(gotR, 0.5) || !close01(gotB, 0.5) {
			t.Fatalf("exit start alphas = (%v, %v), want (0.5, 0.5)", gotR, gotB)
		}

		h.Advance(50 * time.Millisecond)
		if !hasLayerOpacity(0.25) {
			t.Fatal("expected unelided offscreen ghost layer at midpoint Opacity 0.25")
		}
		if gotR, gotB := quadOf(t, h, red).Fill.A, quadOf(t, h, blue).Fill.A; !close01(gotR, 0.25) || !close01(gotB, 0.25) {
			t.Fatalf("exit midpoint alphas = (%v, %v), want (0.25, 0.25)", gotR, gotB)
		}
		noErrors(t, h)
	})
}

func TestExitInterruptReturnInAnonymousOpacityWrapperNoDoubleMultiply(t *testing.T) {
	timing := Timing{Duration: 100 * time.Millisecond, Easing: Linear}
	show := false
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Size(200)
		if show {
			root.Child(Div().Opacity(0.5).Child(
				Div().ID("child").Size(40).Background(red).
					Enter(Fade).Exit(Fade).EnterTiming(timing).ExitTiming(timing),
			))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Enter halfway: child own opacity 0.6 inside anonymous 0.5 => seen alpha 0.30.
	update(h, v, func() { show = true })
	h.Advance(60 * time.Millisecond)
	if got := quadOf(t, h, red).Fill.A; !close01(got, 0.30) {
		t.Fatalf("mid-enter alpha = %v, want 0.30", got)
	}

	// Exit mid-enter: frame 0 stays continuous at 0.30, then after 20ms decays to 0.5*(0.6*0.8)=0.24.
	update(h, v, func() { show = false })
	if got := quadOf(t, h, red).Fill.A; !close01(got, 0.30) {
		t.Fatalf("exit frame 0 alpha = %v, want 0.30", got)
	}
	h.Advance(20 * time.Millisecond)
	if got := quadOf(t, h, red).Fill.A; !close01(got, 0.24) {
		t.Fatalf("mid-exit alpha = %v, want 0.24", got)
	}

	// Interrupt exit by showing again: ghostReturn uses unpolluted appearance.Opacity (0.6*0.8=0.48),
	// wrapped once by restored anonymous Opacity(0.5) => seen alpha stays continuous at 0.24.
	update(h, v, func() { show = true })
	if got := quadOf(t, h, red).Fill.A; !close01(got, 0.24) {
		t.Fatalf("re-enter frame 0 alpha = %v, want 0.24 (must not double-multiply wrapper opacity)", got)
	}

	h.Advance(100 * time.Millisecond)
	if got := quadOf(t, h, red).Fill.A; !close01(got, 0.50) {
		t.Fatalf("settled re-enter alpha = %v, want 0.50", got)
	}
	noErrors(t, h)
}
