package ui

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestReadContextAndReadSourceContracts(t *testing.T) {
	// Positive interface implementations (compile-time & runtime checks).
	readCtxType := reflect.TypeFor[ReadContext]()
	frameClockType := reflect.TypeFor[FrameClock]()
	if !frameClockType.Implements(readCtxType) {
		t.Fatal("FrameClock must embed ReadContext")
	}
	if readCtxType.Implements(frameClockType) {
		t.Fatal("ReadContext must not implement FrameClock")
	}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[*Cx](),
		reflect.TypeFor[*Painter](),
		reflect.TypeFor[*paintClock](),
	} {
		if !typ.Implements(readCtxType) || !typ.Implements(frameClockType) {
			t.Fatalf("%v must implement both ReadContext and FrameClock", typ)
		}
	}
	derivedClockType := reflect.TypeFor[*derivedClock]()
	if !derivedClockType.Implements(readCtxType) {
		t.Fatal("*derivedClock must implement ReadContext")
	}
	if derivedClockType.Implements(frameClockType) {
		t.Fatal("*derivedClock must NOT implement FrameClock")
	}

	// ReadSource embeds Source; Source does not imply ReadSource.
	if !reflect.TypeFor[ReadSource[int]]().Implements(reflect.TypeFor[Source[int]]()) {
		t.Fatal("ReadSource[T] must embed Source[T]")
	}
	if reflect.TypeFor[Source[int]]().Implements(reflect.TypeFor[ReadSource[int]]()) {
		t.Fatal("Source[T] must not implement ReadSource[T]")
	}

	// Value, Derived, and readOnlyValue implement both ReadSource[T] and Source[T].
	for _, typ := range []reflect.Type{
		reflect.TypeFor[*Value[Color]](),
		reflect.TypeFor[*Derived[Color]](),
		reflect.TypeFor[readOnlyValue[Color]](),
	} {
		if !typ.Implements(reflect.TypeFor[ReadSource[Color]]()) {
			t.Fatalf("%v must implement ReadSource[Color]", typ)
		}
		if !typ.Implements(reflect.TypeFor[Source[Color]]()) {
			t.Fatalf("%v must implement Source[Color]", typ)
		}
	}

	// Animated[T] implements Source[T], does NOT implement ReadSource[T], and has no Get method.
	checkAnimated := func(typ, srcTyp, readSrcTyp reflect.Type) {
		t.Helper()
		if !typ.Implements(srcTyp) {
			t.Fatalf("%v must implement %v", typ, srcTyp)
		}
		if typ.Implements(readSrcTyp) {
			t.Fatalf("%v must NOT implement %v", typ, readSrcTyp)
		}
		if _, hasGet := typ.MethodByName("Get"); hasGet {
			t.Fatalf("%v must not expose redundant Get method", typ)
		}
		valMethod, hasVal := typ.MethodByName("Value")
		if !hasVal {
			t.Fatalf("%v must expose Value(FrameClock)", typ)
		}
		if valMethod.Type.NumIn() != 2 || valMethod.Type.In(1) != frameClockType {
			t.Fatalf("%v.Value signature = %v, want func(FrameClock) T", typ, valMethod.Type)
		}
	}
	checkAnimated(reflect.TypeFor[*Animated[float32]](), reflect.TypeFor[Source[float32]](), reflect.TypeFor[ReadSource[float32]]())
	checkAnimated(reflect.TypeFor[*Animated[Point]](), reflect.TypeFor[Source[Point]](), reflect.TypeFor[ReadSource[Point]]())
	checkAnimated(reflect.TypeFor[*Animated[Size]](), reflect.TypeFor[Source[Size]](), reflect.TypeFor[ReadSource[Size]]())
	checkAnimated(reflect.TypeFor[*Animated[Color]](), reflect.TypeFor[Source[Color]](), reflect.TypeFor[ReadSource[Color]]())
	checkAnimated(reflect.TypeFor[*Animated[Rect]](), reflect.TypeFor[Source[Rect]](), reflect.TypeFor[ReadSource[Rect]]())

	// Public reactive signatures take ReadContext / ReadSource[T].
	if got := reflect.TypeOf(Derive[int]).In(0).In(0); got != readCtxType {
		t.Fatalf("Derive callback param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf(DeriveFunc[int]).In(0).In(0); got != readCtxType {
		t.Fatalf("DeriveFunc callback param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf(NewKeySelector[int]).In(0); got != reflect.TypeFor[ReadSource[SelectedKey[int]]]() {
		t.Fatalf("NewKeySelector param = %v, want ReadSource[SelectedKey[int]]", got)
	}
	if got := reflect.TypeOf((*KeySelector[int]).IsSelected).In(1); got != readCtxType {
		t.Fatalf("KeySelector.IsSelected param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf((*Model[int]).Count).In(1); got != readCtxType {
		t.Fatalf("Model.Count param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf((*Model[int]).At).In(1); got != readCtxType {
		t.Fatalf("Model.At param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf((*Model[int]).ByKey).In(1); got != readCtxType {
		t.Fatalf("Model.ByKey param = %v, want ReadContext", got)
	}
	if got := reflect.TypeOf((*Window).WindowStateSource).Out(0); got != reflect.TypeFor[ReadSource[WindowState]]() {
		t.Fatalf("Window.WindowStateSource return = %v, want ReadSource[WindowState]", got)
	}
	if got := reflect.TypeOf((*Window).WindowActiveSource).Out(0); got != reflect.TypeFor[ReadSource[bool]]() {
		t.Fatalf("Window.WindowActiveSource return = %v, want ReadSource[bool]", got)
	}

	// End-to-end: ReadSource[T] feeds both Derive(ReadContext) and zero-wrapper
	// TextFrom/BgFrom bindings, and Model works seamlessly inside Derive(ReadContext).
	type item struct {
		key   string
		score int
	}
	model := NewModel(func(it item) string { return it.key }, item{"a", 10}, item{"b", 20})
	var labelVal Value[string]
	labelVal.Set("init")
	var readLabel ReadSource[string] = readOnlyValue[string]{v: &labelVal}

	var selVal Value[SelectedKey[string]]
	selKey, err := NewSelectedKey("a")
	if err != nil {
		t.Fatal(err)
	}
	selVal.Set(selKey)
	var readSel ReadSource[SelectedKey[string]] = readOnlyValue[SelectedKey[string]]{v: &selVal}
	selector := NewKeySelector(readSel)

	var summary *Derived[string]
	var badgeColor *Derived[Color]
	v := newView(func(cx *Cx) Element {
		if summary == nil {
			stateSrc := cx.Window().WindowStateSource()
			activeSrc := cx.Window().WindowActiveSource()
			summary = Derive(func(at ReadContext) string {
				first := model.At(at, 0)
				b, _ := model.ByKey(at, "b")
				return fmt.Sprintf("%s:%v:%d:%d:%d:%v:%s",
					stateSrc.Get(at), activeSrc.Get(at),
					model.Count(at), first.score, b.score,
					selector.IsSelected(at, "a"), readLabel.Get(at))
			})
			badgeColor = Derive(func(at ReadContext) Color {
				if activeSrc.Get(at) {
					return red
				}
				return blue
			})
		}
		return Div().ID("root").Column().
			Child(Div().ID("badge").Width(40).Height(20).BackgroundFrom(badgeColor)).
			Child(TextFrom(readLabel).ID("direct-readsource")).
			Child(TextFrom(summary).ID("summary"))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 120, verifyIncremental: true})
	defer h.Close()

	assertDerivedText(t, h.w, "root/direct-readsource", "init")
	assertDerivedText(t, h.w, "root/summary", "normal:false:2:10:20:true:init")
	if q := quadOf(t, h, blue); q.Bounds.W != 40 {
		t.Fatalf("initial inactive badge = %+v", q)
	}

	h.SetWindowActive(true)
	h.SetWindowState(WindowStateMaximized)
	h.Run(func(*App) {
		labelVal.Set("next")
		model.SetByKey("b", item{"b", 99})
		nextKey, _ := NewSelectedKey("b")
		selVal.Set(nextKey)
	})
	assertDerivedText(t, h.w, "root/direct-readsource", "next")
	assertDerivedText(t, h.w, "root/summary", "maximized:true:2:10:99:false:next")
	if q := quadOf(t, h, red); q.Bounds.W != 40 {
		t.Fatalf("active badge = %+v", q)
	}
	noErrors(t, h)
}

func TestAnimatedDelayZeroSpinAndWake(t *testing.T) {
	ms := time.Millisecond

	t.Run("render AnimateTo", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			var a Animated[float32]
			settled := 0
			v := newView(func(cx *Cx) Element {
				a.AnimateTo(cx, 100, Timing{Duration: 100 * ms, Delay: 200 * ms, Easing: Linear}).OnSettled(func(*Cx) {
					settled++
				})
				return Div().Child(Div().Width(10 + a.Value(cx)).Height(10).Background(red))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
			defer h.Close()

			if h.Animating() {
				t.Fatal("delayed Animated in Render must not drive display-link frames")
			}
			var isAnim bool
			var timers int
			h.do(func() {
				isAnim = a.Animating(&Cx{w: h.w, view: v})
				timers = len(h.app.timers)
			})
			if !isAnim {
				t.Fatal("Animated.Animating(cx) = false during Delay, want true")
			}
			if timers != 2 { // one-shot Delay wake + OnSettled
				t.Fatalf("timers = %d during Delay with OnSettled, want 2", timers)
			}
			r0 := h.Renders()
			g0 := h.w.gen
			if r0 != 1 {
				t.Fatalf("initial renders = %d, want 1", r0)
			}

			// Multiple advances inside the Delay window must produce zero frames.
			for _, step := range []time.Duration{50 * ms, 50 * ms, 99 * ms} {
				h.Advance(step)
				if h.Renders() != r0 || h.w.gen != g0 {
					t.Fatalf("spun during Delay (%v): renders %d->%d, gen %d->%d", step, r0, h.Renders(), g0, h.w.gen)
				}
				if h.Animating() {
					t.Fatal("h.Animating() became true before Delay elapsed")
				}
				if q := quadOf(t, h, red); q.Bounds.W != 10 {
					t.Fatalf("width changed during Delay: %v", q.Bounds.W)
				}
			}

			// Reaching c.start wakes the first interpolation frame.
			h.Advance(1 * ms)
			if h.w.gen <= g0 || !h.Animating() {
				t.Fatalf("did not wake at Delay boundary: gen %d->%d, animating=%v", g0, h.w.gen, h.Animating())
			}
			if q := quadOf(t, h, red); q.Bounds.W != 10 {
				t.Fatalf("at Delay boundary: width = %v, want 10", q.Bounds.W)
			}
			if settled != 0 {
				t.Fatalf("OnSettled fired early: %d", settled)
			}

			h.Advance(50 * ms)
			if q := quadOf(t, h, red); !close01(q.Bounds.W, 60) || !h.Animating() {
				t.Fatalf("halfway: width = %v, animating = %v", q.Bounds.W, h.Animating())
			}
			h.Advance(50 * ms)
			if q := quadOf(t, h, red); q.Bounds.W != 110 || h.Animating() || settled != 1 {
				t.Fatalf("end: width = %v, animating = %v, settled = %d", q.Bounds.W, h.Animating(), settled)
			}
			h.do(func() {
				if len(h.app.timers) != 0 {
					t.Fatalf("leftover timers after settle: %d", len(h.app.timers))
				}
			})
			noErrors(t, h)
		})
	})

	t.Run("render Keyframes and Loop", func(t *testing.T) {
		var kf, lp Animated[float32]
		v := newView(func(cx *Cx) Element {
			return Div().Column().
				Child(Div().Width(10 + kf.Value(cx)).Height(10).Background(red)).
				Child(Div().Width(10 + lp.Value(cx)).Height(10).Background(blue))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			cx := &Cx{w: h.w, view: v}
			kf.Keyframes(cx, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear}, 0, 100)
			lp.Loop(cx, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear}, 0, 50, 0)
		})
		if h.Animating() {
			t.Fatal("delayed Keyframes/Loop spun frames")
		}
		g0 := h.w.gen
		h.Advance(99 * ms)
		if h.w.gen != g0 {
			t.Fatalf("Keyframes/Loop spun during Delay: gen %d->%d", g0, h.w.gen)
		}
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("Keyframes/Loop did not wake at Delay boundary")
		}
		h.Advance(50 * ms)
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 60) {
			t.Fatalf("Keyframes halfway width = %v, want 60", q.Bounds.W)
		}
		if q := quadOf(t, h, blue); !close01(q.Bounds.W, 60) {
			t.Fatalf("Loop peak width = %v, want 60", q.Bounds.W)
		}
		h.Advance(50 * ms) // kf finishes, lp wraps back to 0 without re-delaying
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 110) {
			t.Fatalf("Keyframes end width = %v, want 110", q.Bounds.W)
		}
		if !h.Animating() {
			t.Fatal("Loop stopped after first cycle")
		}
		h.Advance(25 * ms)
		if q := quadOf(t, h, blue); !close01(q.Bounds.W, 35) {
			t.Fatalf("Loop second cycle quarter width = %v, want 35", q.Bounds.W)
		}
		noErrors(t, h)
	})

	t.Run("canvas and paint bindings zero render wake", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			var canvasAnim Animated[float32]
			var colorAnim Animated[Color]
			var alphaAnim Animated[float32]
			colorAnim.Set(red)
			alphaAnim.Set(1)

			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().
					Child(Canvas(func(p *Painter) {
						p.FillRect(0, 0, 10+canvasAnim.Value(p), 10, green)
					}).Width(200).Height(20)).
					Child(Div().ID("box").Width(40).Height(20).BackgroundFrom(&colorAnim).OpacityFrom(&alphaAnim))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
			defer h.Close()

			h.do(func() {
				cx := &Cx{w: h.w, view: v}
				canvasAnim.AnimateTo(cx, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
				colorAnim.AnimateTo(cx, blue, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
				alphaAnim.AnimateTo(cx, 0.5, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			})
			if h.Animating() {
				t.Fatal("delayed Canvas/paintBindings spun frames")
			}
			r0, l0, _ := frameWork(h)
			g0 := h.w.gen

			h.Advance(50 * ms)
			h.Advance(49 * ms)
			if h.w.gen != g0 {
				t.Fatalf("Canvas/paintBindings spun during Delay: gen %d->%d", g0, h.w.gen)
			}

			// Expire Delay: must wake via repaint-only (0 renders, 0 layouts).
			h.Advance(1 * ms)
			if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 || !h.Animating() {
				t.Fatalf("Delay wake should repaint only: rp=%v renders %d->%d layouts %d->%d animating=%v", rp, r0, r, l0, l, h.Animating())
			}
			h.Advance(50 * ms)
			if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 {
				t.Fatalf("halfway should repaint only: rp=%v renders %d->%d layouts %d->%d", rp, r0, r, l0, l)
			}
			if q := quadOf(t, h, green); !close01(q.Bounds.W, 60) {
				t.Fatalf("canvas halfway width = %v, want 60", q.Bounds.W)
			}
			h.Advance(50 * ms)
			if q := quadOf(t, h, green); q.Bounds.W != 110 || h.Animating() {
				t.Fatalf("canvas end: width=%v animating=%v", q.Bounds.W, h.Animating())
			}
			h.do(func() {
				if len(h.app.timers) != 0 {
					t.Fatalf("leftover timers: %d", len(h.app.timers))
				}
			})
			noErrors(t, h)
		})
	})

	t.Run("kept sibling view preserves delay wake", func(t *testing.T) {
		var a Animated[float32]
		var counter Value[int]
		v1Renders := 0
		v1 := newView(func(cx *Cx) Element {
			if !cx.w.rechecking && !cx.w.verifying() {
				v1Renders++
			}
			return Div().ID("v1").Width(10 + a.Value(cx)).Height(10).Background(red)
		})
		v2 := newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(counter.Get(cx))).ID("v2")
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(Embed(v1), Embed(v2))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v1}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		v1Before := v1Renders
		// Advance partway into Delay and rebuild an unrelated sibling view (v1 is kept).
		h.Advance(40 * ms)
		h.Run(func(*App) { counter.Set(1) })
		if v1Renders != v1Before {
			t.Fatalf("unrelated sibling update re-rendered v1: %d->%d", v1Before, v1Renders)
		}
		// Delay expires at t=100ms (60ms remaining): v1 must still wake cleanly.
		h.Advance(60 * ms)
		if !h.Animating() {
			t.Fatal("v1 delay wake was lost after sibling incremental build")
		}
		h.Advance(100 * ms)
		if q := quadOf(t, h, red); q.Bounds.W != 110 || h.Animating() {
			t.Fatalf("v1 end after kept sibling: width=%v animating=%v", q.Bounds.W, h.Animating())
		}
		noErrors(t, h)
	})

	t.Run("retarget set offscreen reduced-motion and close cancel timers", func(t *testing.T) {
		var a Animated[float32]
		away := false
		v := newView(func(cx *Cx) Element {
			c := Canvas(func(p *Painter) { p.FillRect(0, 0, 10+a.Value(p), 10, red) }).Width(200).Height(20)
			if away {
				c.Absolute().Top(500)
			}
			return Div().Column().OverflowHidden().Child(c)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		// 1. Retarget mid-delay replaces the old timer cleanly.
		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		h.Advance(40 * ms)
		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 200, Timing{Duration: 100 * ms, Delay: 200 * ms, Easing: Linear})
		})
		h.do(func() {
			if len(h.app.timers) != 1 {
				t.Fatalf("after retarget: timers = %d, want 1", len(h.app.timers))
			}
		})
		gRetarget := h.w.gen
		h.Advance(100 * ms) // past old 100ms deadline, still inside new 240ms deadline
		if h.w.gen != gRetarget {
			t.Fatalf("old timer fired after retarget: gen %d->%d", gRetarget, h.w.gen)
		}

		// 2. Set() mid-delay cancels timer immediately.
		h.do(func() { a.Set(0) })
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("after Set: timers = %d, want 0", len(h.app.timers))
			}
		})

		// 3. Moving reader offscreen cancels timer immediately at commit.
		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		h.do(func() {
			if len(h.app.timers) != 1 {
				t.Fatalf("before offscreen: timers = %d, want 1", len(h.app.timers))
			}
		})
		update(h, v, func() { away = true })
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("after moving offscreen: timers = %d, want 0", len(h.app.timers))
			}
		})

		// 4. Reduced motion cancels timer immediately.
		update(h, v, func() { away = false })
		h.do(func() {
			a.Set(0)
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		h.do(func() { h.app.SetReducedMotionOverride(true) })
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("after SetReducedMotion(true): timers = %d, want 0", len(h.app.timers))
			}
		})
		if q := quadOf(t, h, red); q.Bounds.W != 110 {
			t.Fatalf("reduced motion did not snap to target: width=%v", q.Bounds.W)
		}

		// 5. Closing window cancels timer with zero leak.
		h.do(func() {
			h.app.SetReducedMotionOverride(false)
			a.Set(0)
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		h.do(func() {
			if len(h.app.timers) != 1 {
				t.Fatalf("before close: timers = %d, want 1", len(h.app.timers))
			}
			h.Window().Close()
			if len(h.app.timers) != 0 {
				t.Fatalf("after window close: timers = %d, want 0", len(h.app.timers))
			}
		})
	})

	t.Run("shared animated transfers wake when first window closes", func(t *testing.T) {
		var shared Animated[float32]
		makeView := func(value *float32) View {
			return newView(func(cx *Cx) Element {
				*value = shared.Value(cx)
				return Div().Width(10 + *value).Height(10).Background(red)
			})
		}
		var first, second float32
		var settled int
		v1, v2 := makeView(&first), makeView(&second)
		h := NewHeadless(v1, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
		defer h.Close()

		var w2 *windowRuntime
		h.do(func() {
			w2 = h.app.openHeadless(WindowOptions{Width: 200, Height: 100}, v2)
			shared.AnimateTo(&Cx{w: h.w, view: v1}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear}).
				OnSettled(func(*Cx) { settled++ })
		})
		h.Advance(40 * ms)
		// Close first window; timer must transfer to second window.
		h.do(func() {
			if len(h.app.timers) != 2 {
				t.Fatalf("before close: timers = %d, want wake and settlement", len(h.app.timers))
			}
			h.w.closeRuntime()
		})
		h.do(func() {
			if len(h.app.timers) != 1 || shared.wakeWindow != w2 {
				t.Fatalf("after first window close: timers = %d, want 1 transferred to w2", len(h.app.timers))
			}
		})
		h.Advance(60 * ms)
		h.Advance(50 * ms)
		h.do(func() {
			if !w2.animating || second != 50 {
				t.Fatalf("at 150ms: w2 animating=%v value=%v, want true and 50", w2.animating, second)
			}
		})
		h.Advance(50 * ms)
		h.do(func() {
			if w2.animating || second != 100 || settled != 0 {
				t.Fatalf("at 200ms: w2 animating=%v value=%v w1 callbacks=%d, want false, 100 and 0", w2.animating, second, settled)
			}
			w2.closeRuntime()
			if len(h.app.timers) != 0 {
				t.Fatalf("leftover timers after both windows closed: %d", len(h.app.timers))
			}
		})
	})
}

func TestStyleDelayZeroSpinAndWake(t *testing.T) {
	ms := time.Millisecond

	t.Run("hover color transition zero spin and cancel on unhover", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Child(
					Div().ID("btn").Width(100).Height(40).Background(red).Transition(100 * ms).Delay(100 * ms).Ease(Linear).
						HoverStyle(func(s *Style) { s.Background(blue) }),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: verify})
			defer h.Close()

			must(t, h.Hover("root/btn"))
			if h.Animating() {
				t.Fatal("delayed hover transition spun display-link frames")
			}
			g0 := h.w.gen
			h.do(func() {
				if len(h.app.timers) != 1 {
					t.Fatalf("timers = %d, want 1", len(h.app.timers))
				}
			})

			// Zero frames during Delay.
			h.Advance(50 * ms)
			if h.w.gen != g0 {
				t.Fatalf("spun during hover Delay: gen %d->%d", g0, h.w.gen)
			}

			// Unhover mid-delay cancels the pending wake timer cleanly.
			must(t, h.Hover("root"))
			h.do(func() {
				if len(h.app.timers) != 0 {
					t.Fatalf("timers after unhover cancel = %d, want 0", len(h.app.timers))
				}
			})

			// Hover again and let Delay expire -> wakes and completes via repaint.
			must(t, h.Hover("root/btn"))
			r0, l0, _ := frameWork(h)
			g1 := h.w.gen
			h.Advance(99 * ms)
			if h.w.gen != g1 {
				t.Fatalf("spun before hover Delay elapsed: gen %d->%d", g1, h.w.gen)
			}
			h.Advance(1 * ms)
			if !h.Animating() || h.w.gen <= g1 {
				t.Fatalf("hover Delay did not wake at 100ms: animating=%v gen %d->%d", h.Animating(), g1, h.w.gen)
			}
			if r, l, rp := frameWork(h); !rp || r != r0 || l != l0 {
				t.Fatalf("hover Delay wake should repaint only: rp=%v renders %d->%d layouts %d->%d", rp, r0, r, l0, l)
			}
			h.Advance(100 * ms)
			if h.Animating() {
				t.Fatal("hover transition still animating at end")
			}
			if len(quads(h, blue)) != 1 {
				t.Fatalf("hover color did not settle to blue")
			}
			noErrors(t, h)
		})
	})

	t.Run("staggered delays sleep between waves and close cleans timer", func(t *testing.T) {
		active := false
		v := newView(func(cx *Cx) Element {
			c1, c2 := red, red
			if active {
				c1, c2 = blue, green
			}
			return Div().ID("root").Column().
				Child(Div().ID("a").Width(60).Height(20).Background(c1).Transition(100 * ms).Delay(50 * ms).Ease(Linear)).
				Child(Div().ID("b").Width(60).Height(20).Background(c2).Transition(100 * ms).Delay(200 * ms).Ease(Linear))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		update(h, v, func() { active = true })
		g0 := h.w.gen
		if h.Animating() {
			t.Fatal("staggered delays spun during initial delay")
		}
		h.Advance(49 * ms)
		if h.w.gen != g0 {
			t.Fatalf("spun before first wave: gen %d->%d", g0, h.w.gen)
		}
		// Wave 1: 50ms -> 150ms.
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("first wave did not start at 50ms")
		}
		h.Advance(100 * ms) // t=150ms: wave 1 settles, wave 2 still waiting until 200ms
		if h.Animating() {
			t.Fatal("did not pause display-link between wave 1 and wave 2")
		}
		gPause := h.w.gen
		h.Advance(49 * ms) // t=199ms: still zero spin
		if h.w.gen != gPause {
			t.Fatalf("spun during inter-wave gap: gen %d->%d", gPause, h.w.gen)
		}
		// Wave 2: 200ms -> 300ms.
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("second wave did not start at 200ms")
		}
		h.Advance(100 * ms)
		if h.Animating() || len(quads(h, blue)) != 1 || len(quads(h, green)) != 1 {
			t.Fatalf("waves did not finish cleanly: animating=%v", h.Animating())
		}

		// Close mid-delay leaves zero timers.
		update(h, v, func() { active = false })
		h.do(func() {
			if len(h.app.timers) != 1 {
				t.Fatalf("expected 1 coalesced delay timer, got %d", len(h.app.timers))
			}
			h.Window().Close()
			if len(h.app.timers) != 0 {
				t.Fatalf("timers leaked after window close: %d", len(h.app.timers))
			}
		})
	})

	t.Run("paintBinding with Transition and Delay", func(t *testing.T) {
		var bg Value[Color]
		bg.Set(red)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Div().ID("box").Width(80).Height(30).BackgroundFrom(&bg).Transition(100 * ms).Delay(80 * ms).Ease(Linear),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.Run(func(*App) { bg.Set(blue) })
		if h.Animating() {
			t.Fatal("paintBinding Transition+Delay spun frames")
		}
		g0 := h.w.gen
		h.Advance(79 * ms)
		if h.w.gen != g0 {
			t.Fatalf("paintBinding Transition+Delay spun during Delay: gen %d->%d", g0, h.w.gen)
		}
		if len(quads(h, red)) != 1 {
			t.Fatal("paintBinding did not hold start color during Delay")
		}
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("paintBinding Transition+Delay did not wake at 80ms")
		}
		h.Advance(100 * ms)
		if h.Animating() || len(quads(h, blue)) != 1 {
			t.Fatalf("paintBinding Transition+Delay did not settle: animating=%v", h.Animating())
		}
		noErrors(t, h)
	})

	t.Run("offscreen Style.Delay arms no timer", func(t *testing.T) {
		changed := false
		v := newView(func(cx *Cx) Element {
			c := red
			if changed {
				c = blue
			}
			return Div().ID("root").OverflowHidden().Width(100).Height(100).Child(
				Div().ID("off").Absolute().Top(500).Width(40).Height(40).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		update(h, v, func() { changed = true })
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("offscreen Style.Delay armed %d timers, want 0", len(h.app.timers))
			}
		})
		if h.Animating() {
			t.Fatal("offscreen Style.Delay drove frames")
		}
		noErrors(t, h)
	})

	t.Run("switch decoration with Style.Delay zero spin", func(t *testing.T) {
		on := false
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Checkbox("sw", on).Switch().Delay(80 * ms).OnToggle(func(_ *Cx, next bool) { on = next }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		update(h, v, func() { on = true })
		if h.Animating() {
			t.Fatal("delayed Switch spun frames")
		}
		g0 := h.w.gen
		h.Advance(79 * ms)
		if h.w.gen != g0 {
			t.Fatalf("delayed Switch spun during Delay: gen %d->%d", g0, h.w.gen)
		}
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("delayed Switch did not wake at 80ms")
		}
		h.Advance(500 * ms)
		if h.Animating() {
			t.Fatal("delayed Switch still animating at end")
		}
		noErrors(t, h)
	})

	t.Run("WebView with Transition and Delay", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			changed := false
			v := newView(func(cx *Cx) Element {
				c := red
				if changed {
					c = blue
				}
				return Div().ID("root").Column().
					Child(Div().ID("btn").Width(60).Height(20).Background(green).HoverStyle(func(s *Style) { s.Background(White) })).
					Child(WebView("web").Width(120).Height(80).Background(c).Transition(100 * ms).Delay(80 * ms).Ease(Linear))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 150, ManualClock: true, verifyIncremental: verify})
			defer h.Close()

			update(h, v, func() { changed = true })
			if h.Animating() {
				t.Fatal("delayed WebView transition spun frames")
			}
			h.do(func() {
				if h.w.presented.delayWakeAt.IsZero() {
					t.Fatal("delayed WebView did not record delayWakeAt")
				}
				if h.w.presented.delayRepaintable {
					t.Fatal("delayed WebView must not mark frame delayRepaintable")
				}
				if len(h.app.timers) != 1 {
					t.Fatalf("timers = %d, want 1", len(h.app.timers))
				}
			})
			g0 := h.w.gen
			h.Advance(40 * ms)
			if h.w.gen != g0 {
				t.Fatalf("WebView spun during Delay: gen %d->%d", g0, h.w.gen)
			}
			// An unrelated hover mid-delay must not erase WebView's delay wake.
			must(t, h.Hover("root/btn"))
			g1 := h.w.gen
			h.Advance(39 * ms)
			if h.w.gen != g1 {
				t.Fatalf("WebView spun after unrelated hover during Delay: gen %d->%d", g1, h.w.gen)
			}
			if len(quads(h, red)) != 1 {
				t.Fatal("WebView did not hold start color during Delay")
			}

			// At t=80ms Delay expires -> wakes via full build, not repaintFrame.
			h.Advance(1 * ms)
			if !h.Animating() {
				t.Fatal("WebView did not wake at Delay boundary")
			}
			h.do(func() {
				if h.w.presented.repainted {
					t.Fatal("WebView delay wake must rebuild rather than repaint")
				}
			})
			h.Advance(50 * ms)
			if !h.Animating() {
				t.Fatal("WebView stopped animating halfway")
			}
			if len(quads(h, red.Mix(blue, 0.5))) != 1 {
				t.Fatal("WebView did not interpolate halfway color")
			}
			h.Advance(50 * ms)
			if h.Animating() {
				t.Fatal("WebView still animating at end")
			}
			if len(quads(h, blue)) != 1 {
				t.Fatal("WebView did not settle to target color")
			}
			h.do(func() {
				if len(h.app.timers) != 0 {
					t.Fatalf("leftover timers after WebView settle: %d", len(h.app.timers))
				}
			})
			noErrors(t, h)
		})
	})

	t.Run("WebView Delay concurrent with Indicator active BgFrom and static BgFrom.Set", func(t *testing.T) {
		eachVerifyMode(t, func(t *testing.T, verify bool) {
			// 1A: WebView + Transition + Delay alongside Spinner and active BgFrom(&anim).
			t.Run("concurrent Spinner and active BgFrom", func(t *testing.T) {
				var animBg Animated[Color]
				animBg.Set(green)
				webBlue := false
				showSpinner := true
				v := newView(func(cx *Cx) Element {
					c := red
					if webBlue {
						c = blue
					}
					col := Div().ID("root").Column().
						Child(Div().ID("dyn").Width(40).Height(20).BackgroundFrom(&animBg)).
						Child(WebView("web").Width(120).Height(80).Background(c).Transition(100 * ms).Delay(80 * ms).Ease(Linear))
					if showSpinner {
						col.Child(Spinner().ID("spin"))
					}
					return col
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: verify})
				defer h.Close()

				h.do(func() {
					animBg.AnimateTo(&Cx{w: h.w, view: v}, White, Timing{Duration: 200 * ms, Easing: Linear})
				})
				update(h, v, func() { webBlue = true })
				h.do(func() {
					if !h.w.presented.hasBuildStyleAnim || h.w.presented.repaintable || h.w.presented.delayRepaintable || h.w.presented.repaintSafe() {
						t.Fatalf("WebView delay must block repaintable/repaintSafe: hasBuild=%v repaintable=%v delayRepaintable=%v",
							h.w.presented.hasBuildStyleAnim, h.w.presented.repaintable, h.w.presented.delayRepaintable)
					}
				})
				// Advance during WebView's Delay while Spinner + active BgFrom drive frames.
				h.Advance(40 * ms)
				h.do(func() {
					if h.w.presented.repainted {
						t.Fatal("frame with delayed WebView must not run repaintFrame")
					}
					if h.w.presented.delayWakeAt.IsZero() {
						t.Fatal("delayed WebView lost delayWakeAt while Indicator/BgFrom animated")
					}
				})
				if len(quads(h, red)) != 1 {
					t.Fatal("WebView did not hold red during Delay")
				}
				// Reach Delay boundary (t=80ms) and midway (t=130ms).
				h.Advance(40 * ms)
				h.Advance(50 * ms)
				if len(quads(h, red.Mix(blue, 0.5))) != 1 {
					t.Fatal("WebView did not interpolate halfway after Delay alongside Indicator/BgFrom")
				}
				// Stop Spinner and finish transition (t=200ms).
				update(h, v, func() { showSpinner = false })
				h.Advance(70 * ms)
				if h.Animating() {
					t.Fatal("still animating after WebView and BgFrom settled")
				}
				if len(quads(h, blue)) != 1 {
					t.Fatal("WebView did not settle to blue")
				}
				noErrors(t, h)
			})

			// 1B: WebView + Transition + Delay alongside static BgFrom(&val).Set during Delay.
			t.Run("concurrent static BgFrom.Set", func(t *testing.T) {
				var badge Value[Color]
				badge.Set(green)
				webBlue := false
				v := newView(func(cx *Cx) Element {
					c := red
					if webBlue {
						c = blue
					}
					return Div().ID("root").Column().
						Child(Div().ID("badge").Width(40).Height(20).BackgroundFrom(&badge)).
						Child(WebView("web").Width(120).Height(80).Background(c).Transition(100 * ms).Delay(80 * ms).Ease(Linear))
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140, ManualClock: true, verifyIncremental: verify})
				defer h.Close()

				update(h, v, func() { webBlue = true })
				if h.Animating() {
					t.Fatal("delayed WebView spun frames")
				}
				h.Advance(40 * ms)
				// Mutate valuePaint binding mid-delay; must rebuild rather than repaintFrame so delayWakeAt survives.
				h.Run(func(*App) { badge.Set(White) })
				h.do(func() {
					if h.w.presented.repainted {
						t.Fatal("valuePaint invalidation during WebView Delay must not run repaintFrame")
					}
					if h.w.presented.delayWakeAt.IsZero() {
						t.Fatal("valuePaint invalidation erased WebView delayWakeAt")
					}
				})
				if len(quads(h, White)) != 1 || len(quads(h, red)) != 1 {
					t.Fatal("badge update or WebView held color mismatched mid-delay")
				}
				h.Advance(40 * ms) // t=80ms: Delay expires
				if !h.Animating() {
					t.Fatal("WebView did not wake at 80ms after mid-delay BgFrom.Set")
				}
				h.Advance(50 * ms)
				if len(quads(h, red.Mix(blue, 0.5))) != 1 {
					t.Fatal("WebView did not interpolate halfway after mid-delay BgFrom.Set")
				}
				h.Advance(50 * ms)
				if h.Animating() || len(quads(h, blue)) != 1 {
					t.Fatalf("WebView did not settle to blue: animating=%v", h.Animating())
				}
				noErrors(t, h)
			})

			// 1C: Static WebView + delayed Enter + BgFrom(&val).Set must not bypass computeHostSpecs.
			t.Run("static WebView with delayed Enter and BgFrom.Set", func(t *testing.T) {
				var badge Value[Color]
				badge.Set(green)
				showItem := false
				v := newView(func(cx *Cx) Element {
					col := Div().ID("root").Column().
						Child(Div().ID("badge").Width(40).Height(20).BackgroundFrom(&badge)).
						Child(WebView("web").Width(120).Height(60).Background(blue))
					if showItem {
						col.Child(Div().ID("enter").Width(60).Height(20).Background(red).
							Enter(Motion{Opacity: 1, Y: 20}).Transition(100 * ms).Delay(80 * ms).Ease(Linear))
					}
					return col
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, ManualClock: true, verifyIncremental: verify})
				defer h.Close()

				update(h, v, func() { showItem = true })
				h.do(func() {
					if h.w.presented.repaintSafe() || h.w.presented.delayRepaintable {
						t.Fatal("frame with WebView host and delayed Enter must not be repaintSafe")
					}
				})
				h.Advance(40 * ms)
				h.Run(func(*App) { badge.Set(White) })
				h.do(func() {
					if h.w.presented.repainted || h.w.presented.delayWakeAt.IsZero() {
						t.Fatalf("BgFrom.Set with WebView+Enter delay repainted=%v delayWakeAt=%v", h.w.presented.repainted, h.w.presented.delayWakeAt)
					}
				})
				h.Advance(40 * ms)
				if !h.Animating() {
					t.Fatal("delayed Enter alongside WebView did not wake at 80ms")
				}
				h.Advance(100 * ms)
				if h.Animating() {
					t.Fatal("delayed Enter alongside WebView still animating at end")
				}
				noErrors(t, h)
			})
		})
	})

	t.Run("ScaleEffect Style.Delay avoids offscreen layer while resting", func(t *testing.T) {
		scaled := true
		bgBlue := false
		v := newView(func(cx *Cx) Element {
			c := red
			if bgBlue {
				c = blue
			}
			d := Div().ID("card").Width(100).Height(40).Background(c).EffectOrigin(0, 0).Transition(100 * ms).Delay(80 * ms).Ease(Linear)
			if scaled {
				d.ScaleEffect(0.5)
			}
			return Div().ID("root").Child(d)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		layers := func() int {
			var n int
			h.do(func() { n = len(h.w.presented.scene.Layers) })
			return n
		}
		if layers() != 0 {
			t.Fatalf("initial static ScaleEffect created %d layers, want 0", layers())
		}
		update(h, v, func() { scaled = false })
		if h.Animating() {
			t.Fatal("delayed ScaleEffect spun frames")
		}
		if layers() != 0 {
			t.Fatalf("resting delayed ScaleEffect created %d offscreen layers, want 0", layers())
		}
		g0 := h.w.gen
		h.Advance(79 * ms)
		if h.w.gen != g0 || layers() != 0 {
			t.Fatalf("during Delay: gen %d->%d layers=%d", g0, h.w.gen, layers())
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 50) {
			t.Fatalf("during Delay width=%v, want 50", q.Bounds.W)
		}
		// Delay expires -> moving ScaleEffect promotes to compositing layer.
		h.Advance(1 * ms)
		if !h.Animating() {
			t.Fatal("ScaleEffect did not wake at 80ms")
		}
		h.Advance(50 * ms)
		if layers() == 0 {
			t.Fatal("actively moving ScaleEffect did not use offscreen layer")
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 75) {
			t.Fatalf("halfway width=%v, want 75", q.Bounds.W)
		}
		h.Advance(50 * ms)
		if h.Animating() || layers() != 0 {
			t.Fatalf("settled ScaleEffect: animating=%v layers=%d", h.Animating(), layers())
		}
		if q := quadOf(t, h, red); !close01(q.Bounds.W, 100) {
			t.Fatalf("settled width=%v, want 100", q.Bounds.W)
		}

		// Even while another channel (Bg) is actively moving on the same node,
		// a freshly delayed ScaleEffect must not prematurely promote a layer.
		update(h, v, func() { bgBlue = true })
		h.Advance(90 * ms) // Bg is actively moving (t=90ms of [80, 180])
		if !h.Animating() {
			t.Fatal("Bg transition not moving")
		}
		// Start ScaleEffect with a 80ms delay while Bg moves; ScaleEffect starts from 1 -> 0.5,
		// so first put it at resting 0.5 after settling, then start moving Bg and delay ScaleEffect.
		h.Advance(100 * ms)
		update(h, v, func() { scaled = true })
		h.Advance(180 * ms) // now resting at ScaleEffect(0.5), Bg=blue
		update(h, v, func() { bgBlue = false })
		h.Advance(100 * ms) // Bg actively moving (20ms into [80, 180]), ScaleEffect still static 0.5
		if !h.Animating() {
			t.Fatal("Bg reverse transition not moving")
		}
		update(h, v, func() { scaled = false }) // ScaleEffect delayed [now+80, now+180] while Bg moves
		if layers() != 0 {
			t.Fatalf("delayed ScaleEffect alongside moving Bg created %d offscreen layers, want 0", layers())
		}
		h.Advance(200 * ms)
		if h.Animating() || layers() != 0 {
			t.Fatalf("combined end: animating=%v layers=%d", h.Animating(), layers())
		}
		noErrors(t, h)
	})

	t.Run("Enter Exit AnimateLayout and TabIndicator delay zero spin", func(t *testing.T) {
		t.Run("Enter and Exit", func(t *testing.T) {
			show := false
			v := newView(func(cx *Cx) Element {
				col := Div().ID("col").Column().Child(Div().ID("first").Height(40))
				if show {
					col.Child(Div().ID("item").Width(80).Height(40).Background(red).
						Enter(Motion{Opacity: 1, Y: 20}).Exit(Fade).Transition(100 * ms).Delay(80 * ms).Ease(Linear))
				}
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()

			// Enter with Delay: zero spin until t=80ms.
			update(h, v, func() { show = true })
			if h.Animating() {
				t.Fatal("delayed Enter spun frames")
			}
			g0 := h.w.gen
			h.Advance(79 * ms)
			if h.w.gen != g0 {
				t.Fatalf("Enter spun during Delay: gen %d->%d", g0, h.w.gen)
			}
			if q := quadOf(t, h, red); !close01(q.Bounds.Y, 60) {
				t.Fatalf("Enter held start Y=%v, want 60", q.Bounds.Y)
			}
			h.Advance(1 * ms)
			if !h.Animating() {
				t.Fatal("Enter did not wake at 80ms")
			}
			h.Advance(100 * ms)
			if h.Animating() || !close01(quadOf(t, h, red).Bounds.Y, 40) {
				t.Fatalf("Enter did not settle: animating=%v", h.Animating())
			}

			// Exit with Delay: zero spin until t=80ms.
			update(h, v, func() { show = false })
			if h.Animating() {
				t.Fatal("delayed Exit spun frames")
			}
			gExit := h.w.gen
			h.Advance(79 * ms)
			if h.w.gen != gExit {
				t.Fatalf("Exit spun during Delay: gen %d->%d", gExit, h.w.gen)
			}
			if len(quads(h, red)) != 1 {
				t.Fatal("Exit ghost disappeared during Delay")
			}
			h.Advance(1 * ms)
			if !h.Animating() {
				t.Fatal("Exit did not wake at 80ms")
			}
			h.Advance(100 * ms)
			if h.Animating() || len(quads(h, red)) != 0 {
				t.Fatalf("Exit did not settle: animating=%v quads=%d", h.Animating(), len(quads(h, red)))
			}
			noErrors(t, h)
		})

		t.Run("AnimateLayout", func(t *testing.T) {
			v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(100 * ms).Delay(80 * ms).Ease(Linear) })
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()

			update(h, v, func() { *swapped = true })
			if h.Animating() {
				t.Fatal("delayed AnimateLayout spun frames")
			}
			g0 := h.w.gen
			h.Advance(79 * ms)
			if h.w.gen != g0 {
				t.Fatalf("AnimateLayout spun during Delay: gen %d->%d", g0, h.w.gen)
			}
			if q := quadOf(t, h, red); !close01(q.Bounds.Y, 0) {
				t.Fatalf("AnimateLayout moved during Delay: y=%v", q.Bounds.Y)
			}
			h.Advance(1 * ms)
			if !h.Animating() {
				t.Fatal("AnimateLayout did not wake at 80ms")
			}
			h.Advance(50 * ms)
			if q := quadOf(t, h, red); !close01(q.Bounds.Y, 20) {
				t.Fatalf("AnimateLayout halfway y=%v, want 20", q.Bounds.Y)
			}
			h.Advance(50 * ms)
			if h.Animating() || !close01(quadOf(t, h, red).Bounds.Y, 40) {
				t.Fatalf("AnimateLayout end: animating=%v", h.Animating())
			}
			noErrors(t, h)
		})

		t.Run("TabIndicator", func(t *testing.T) {
			selected := "short"
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Tabs("tabs", selected).Delay(80*ms).
						Tab("short", "One").
						Tab("long", "The wider tab").
						OnSelect(func(_ *Cx, key string) { selected = key }),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 100, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			theme := LightTheme()
			theme.EasingStandard, theme.DurationMedium = Linear, 100*ms
			h.Run(func(a *App) { a.SetTheme(theme) })

			line := func() scene.Rect { return quadOf(t, h, theme.Accent).Bounds }
			start := line()
			must(t, h.Click("root/tabs/long"))
			if h.Animating() {
				t.Fatal("delayed TabIndicator spun frames")
			}
			g0 := h.w.gen
			h.Advance(79 * ms)
			if h.w.gen != g0 || line() != start {
				t.Fatalf("TabIndicator moved or spun during Delay: gen %d->%d line=%+v", g0, h.w.gen, line())
			}
			h.Advance(1 * ms)
			if !h.Animating() {
				t.Fatal("TabIndicator did not wake at 80ms")
			}
			h.Advance(100 * ms)
			if h.Animating() || line() == start {
				t.Fatalf("TabIndicator did not settle: animating=%v line=%+v", h.Animating(), line())
			}
			noErrors(t, h)
		})
	})

	t.Run("ManualClock delay edge cases", func(t *testing.T) {
		// 1. Single large Advance skipping past Delay + Duration settles cleanly.
		var a Animated[float32]
		bgChanged := false
		v := newView(func(cx *Cx) Element {
			c := red
			if bgChanged {
				c = blue
			}
			return Div().ID("root").Column().
				Child(Div().ID("anim").Width(10 + a.Value(cx)).Height(10).Background(green)).
				Child(Div().ID("style").Width(40).Height(10).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		update(h, v, func() { bgChanged = true })
		h.Advance(500 * ms)
		if h.Animating() {
			t.Fatal("still animating after large Advance past Delay+Duration")
		}
		if q := quadOf(t, h, green); q.Bounds.W != 110 {
			t.Fatalf("Animated did not settle after large Advance: width=%v", q.Bounds.W)
		}
		if len(quads(h, blue)) != 1 {
			t.Fatal("Style.Delay did not settle after large Advance")
		}
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("leftover timers after large Advance: %d", len(h.app.timers))
			}
		})

		// 2. Negative Delay starts moving immediately without a delay timer.
		var neg Animated[float32]
		negStyle := false
		vNeg := newView(func(cx *Cx) Element {
			c := red
			if negStyle {
				c = blue
			}
			return Div().ID("root").Column().
				Child(Div().Width(10 + neg.Value(cx)).Height(10).Background(green)).
				Child(Div().ID("s").Width(40).Height(10).Background(c).Transition(100 * ms).Delay(-50 * ms).Ease(Linear))
		})
		hNeg := NewHeadless(vNeg, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer hNeg.Close()
		hNeg.do(func() {
			neg.AnimateTo(&Cx{w: hNeg.w, view: vNeg}, 100, Timing{Duration: 100 * ms, Delay: -50 * ms, Easing: Linear})
		})
		if !hNeg.Animating() {
			t.Fatal("negative Delay on Animated did not start immediately")
		}
		hNeg.Advance(100 * ms)
		update(hNeg, vNeg, func() { negStyle = true })
		if !hNeg.Animating() {
			t.Fatal("negative Style.Delay did not start immediately")
		}
		hNeg.Advance(100 * ms)
		if hNeg.Animating() || len(quads(hNeg, blue)) != 1 {
			t.Fatal("negative Style.Delay did not settle")
		}

		// 3. Duration == 0 && Delay > 0: Animated uses Theme.DurationMedium after
		// Delay; Style.Transition(0).Delay(100ms) snaps immediately with zero timers.
		var defDur Animated[float32]
		zeroStyle := false
		vZero := newView(func(cx *Cx) Element {
			c := red
			if zeroStyle {
				c = blue
			}
			return Div().ID("root").Column().
				Child(Div().Width(10 + defDur.Value(cx)).Height(10).Background(green)).
				Child(Div().ID("s").Width(40).Height(10).Background(c).Transition(0).Delay(100 * ms).Ease(Linear))
		})
		hZero := NewHeadless(vZero, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
		defer hZero.Close()
		th := LightTheme()
		th.DurationMedium = 100 * ms
		hZero.Run(func(app *App) { app.SetTheme(th) })

		update(hZero, vZero, func() { zeroStyle = true })
		if hZero.Animating() || len(quads(hZero, blue)) != 1 {
			t.Fatal("Transition(0).Delay(100ms) did not snap immediately")
		}
		hZero.do(func() {
			if len(hZero.app.timers) != 0 {
				t.Fatalf("Transition(0).Delay(100ms) armed %d timers, want 0", len(hZero.app.timers))
			}
			defDur.AnimateTo(&Cx{w: hZero.w, view: vZero}, 100, Timing{Duration: 0, Delay: 100 * ms, Easing: Linear})
		})
		if hZero.Animating() {
			t.Fatal("Animated Duration=0 Delay=100ms spun during Delay")
		}
		gZero := hZero.w.gen
		hZero.Advance(99 * ms)
		if hZero.w.gen != gZero {
			t.Fatalf("Animated Duration=0 spun during Delay: gen %d->%d", gZero, hZero.w.gen)
		}
		hZero.Advance(1 * ms)
		if !hZero.Animating() {
			t.Fatal("Animated Duration=0 did not wake at 100ms")
		}
		hZero.Advance(100 * ms)
		if hZero.Animating() || quadOf(t, hZero, green).Bounds.W != 110 {
			t.Fatal("Animated Duration=0 did not settle after Theme.DurationMedium")
		}
		noErrors(t, h)
		noErrors(t, hNeg)
		noErrors(t, hZero)
	})
}

func TestAnimatedDelayWindowLifecycleAndMultiWindow(t *testing.T) {
	ms := time.Millisecond

	t.Run("Hide Activate VisibilityChanged and Occlusion suspend and resume wakes", func(t *testing.T) {
		var a Animated[float32]
		bgBlue := false
		v := newView(func(cx *Cx) Element {
			c := red
			if bgBlue {
				c = blue
			}
			return Div().ID("root").Column().
				Child(Div().ID("anim").Width(10 + a.Value(cx)).Height(10).Background(green)).
				Child(Div().ID("style").Width(40).Height(10).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		// 1. Headless Hide cancels both timers; Activate before deadline re-arms them.
		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		update(h, v, func() { bgBlue = true })
		h.do(func() {
			if len(h.app.timers) != 2 {
				t.Fatalf("before Hide: timers = %d, want 2", len(h.app.timers))
			}
			h.Window().Hide()
			if len(h.app.timers) != 0 {
				t.Fatalf("after Hide: timers = %d, want 0", len(h.app.timers))
			}
		})
		gHidden := h.w.gen
		h.Advance(40 * ms)
		if h.w.gen != gHidden {
			t.Fatalf("spun while hidden: gen %d->%d", gHidden, h.w.gen)
		}
		h.do(func() {
			h.Window().Activate()
			if len(h.app.timers) != 2 {
				t.Fatalf("after Activate before deadline: timers = %d, want 2", len(h.app.timers))
			}
		})
		h.Advance(60 * ms) // t=100ms -> both wake
		if !h.Animating() {
			t.Fatal("did not wake after Activate before deadline")
		}
		h.Advance(100 * ms)
		if h.Animating() || quadOf(t, h, green).Bounds.W != 110 || len(quads(h, blue)) != 1 {
			t.Fatal("did not settle after Activate before deadline")
		}

		// 2. Headless Hide across the deadline; Activate after deadline wakes immediately.
		h.do(func() {
			a.AnimateTo(&Cx{w: h.w, view: v}, 0, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
		})
		update(h, v, func() { bgBlue = false })
		h.do(func() {
			h.Window().Hide()
			if len(h.app.timers) != 0 {
				t.Fatalf("after second Hide: timers = %d, want 0", len(h.app.timers))
			}
		})
		gHidden2 := h.w.gen
		h.Advance(150 * ms) // past 100ms delay, halfway through 100ms duration
		if h.w.gen != gHidden2 {
			t.Fatalf("spun while hidden past deadline: gen %d->%d", gHidden2, h.w.gen)
		}
		h.do(func() {
			h.Window().Activate()
		})
		if !h.Animating() {
			t.Fatal("Activate past deadline did not immediately wake animation")
		}
		h.Advance(100 * ms)
		if h.Animating() || quadOf(t, h, green).Bounds.W != 10 || len(quads(h, red)) != 1 {
			t.Fatal("did not settle after Activate past deadline")
		}

		// 3. Platform VisibilityChanged & Occlusion suspend and resume timers cleanly.
		h.do(func() {
			w := h.w
			probe := &occlusionFrameProbe{}
			w.plat, w.surface = probe, probe
			defer func() {
				w.stopOcclusionRetries()
				w.plat, w.surface, w.needsFrame = nil, nil, false
			}()

			// Arm both Animated.Delay and Style.Delay while visible and non-stale.
			a.AnimateTo(&Cx{w: w, view: v}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			bgBlue = true
			w.invalidate(v)
			w.produceFrame(true)
			w.visualStale = false
			if len(h.app.timers) != 2 || a.wakeCancel == nil || w.delayWakeTimer == nil {
				t.Fatalf("with platform visible: timers=%d wakeCancel=%v delayWakeTimer=%v, want 2 armed",
					len(h.app.timers), a.wakeCancel != nil, w.delayWakeTimer != nil)
			}

			// Entering occlusion without visualStale must still cancel BOTH delay timers on Frame().
			probe.covered = true
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if a.wakeCancel != nil || !a.wakePending || w.delayWakeTimer != nil || len(h.app.timers) != 0 {
				t.Fatalf("while occluded (non-stale): timers=%d wakeCancel=%v wakePending=%v delayWakeTimer=%v",
					len(h.app.timers), a.wakeCancel != nil, a.wakePending, w.delayWakeTimer != nil)
			}

			// Unocclude before deadline -> both re-arm; noteOccluded() must also cancel both timers.
			probe.covered = false
			w.wakeVisual()
			if len(h.app.timers) != 2 || a.wakeCancel == nil || w.delayWakeTimer == nil {
				t.Fatalf("after unocclude before deadline: timers=%d, want 2", len(h.app.timers))
			}
			probe.covered = true
			w.noteOccluded(false)
			if a.wakeCancel != nil || !a.wakePending || w.delayWakeTimer != nil {
				t.Fatalf("after noteOccluded: wakeCancel=%v wakePending=%v delayWakeTimer=%v",
					a.wakeCancel != nil, a.wakePending, w.delayWakeTimer != nil)
			}
			w.stopOcclusionRetries()
			if len(h.app.timers) != 0 {
				t.Fatalf("after noteOccluded without occlusion retry: timers=%d, want 0", len(h.app.timers))
			}

			// Unocclude past deadline via wakeVisual() fires immediately with exactly 1 RequestFrame.
			probe.covered = false
			*h.app.clock = h.app.clock.Add(150 * ms)
			reqsBefore := probe.requests
			w.wakeVisual()
			if !w.needsFrame || probe.requests-reqsBefore != 1 {
				t.Fatalf("wakeVisual past deadline: needsFrame=%v reqDelta=%d, want true and 1", w.needsFrame, probe.requests-reqsBefore)
			}
			w.stopOcclusionRetries()
			w.produceFrame(true)
			*h.app.clock = h.app.clock.Add(100 * ms)
			w.invalidate(v)
			w.produceFrame(true)

			// Occlusion window + VisibilityChanged(false -> true) past Style.Delay deadline only:
			// must send exactly 1 RequestFrame and preserve w.animOnly == true (both stale and non-stale).
			for _, stale := range []bool{false, true} {
				bgBlue = !bgBlue
				w.invalidate(v)
				w.produceFrame(true)
				w.visualStale = stale
				if w.delayWakeTimer == nil || len(h.app.timers) != 1 {
					t.Fatalf("stale=%v before VisibilityChanged(false): timers=%d delayWakeTimer=%v", stale, len(h.app.timers), w.delayWakeTimer != nil)
				}
				(*platformHandler)(w).VisibilityChanged(false)
				if w.delayWakeTimer != nil || len(h.app.timers) != 0 {
					t.Fatalf("stale=%v after VisibilityChanged(false): timers=%d", stale, len(h.app.timers))
				}
				*h.app.clock = h.app.clock.Add(150 * ms)
				reqsBefore = probe.requests
				(*platformHandler)(w).VisibilityChanged(true)
				if !w.needsFrame || !w.animOnly || probe.requests-reqsBefore != 1 {
					t.Fatalf("Occlusion VisibilityChanged(true) stale=%v: needsFrame=%v animOnly=%v reqDelta=%d, want true/true/1",
						stale, w.needsFrame, w.animOnly, probe.requests-reqsBefore)
				}
				w.stopOcclusionRetries()
				w.produceFrame(true)
				*h.app.clock = h.app.clock.Add(100 * ms)
				w.invalidate(v)
				w.produceFrame(true)
			}

			// Non-Occlusion platform window + VisibilityChanged(false -> true) past Style.Delay deadline
			// and past Animated.Delay deadline: exactly 1 RequestFrame each and animOnly preserved for Style.Delay.
			plainProbe := &webFrameProbe{}
			w.plat, w.surface = plainProbe, plainProbe
			bgBlue = !bgBlue
			w.invalidate(v)
			w.produceFrame(true)
			w.visualStale = true
			(*platformHandler)(w).VisibilityChanged(false)
			if len(h.app.timers) != 0 {
				t.Fatalf("plain platform after VisibilityChanged(false): timers=%d, want 0", len(h.app.timers))
			}
			*h.app.clock = h.app.clock.Add(150 * ms)
			reqsBefore = plainProbe.requests
			(*platformHandler)(w).VisibilityChanged(true)
			if !w.needsFrame || !w.animOnly || plainProbe.requests-reqsBefore != 1 {
				t.Fatalf("plain VisibilityChanged(true) Style.Delay: needsFrame=%v animOnly=%v reqDelta=%d, want true/true/1",
					w.needsFrame, w.animOnly, plainProbe.requests-reqsBefore)
			}
			w.produceFrame(true)
			*h.app.clock = h.app.clock.Add(100 * ms)
			w.invalidate(v)
			w.produceFrame(true)

			a.AnimateTo(&Cx{w: w, view: v}, 0, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			w.invalidate(v)
			w.produceFrame(true)
			(*platformHandler)(w).VisibilityChanged(false)
			if len(h.app.timers) != 0 {
				t.Fatalf("plain Animated after VisibilityChanged(false): timers=%d, want 0", len(h.app.timers))
			}
			*h.app.clock = h.app.clock.Add(150 * ms)
			reqsBefore = plainProbe.requests
			(*platformHandler)(w).VisibilityChanged(true)
			if !w.needsFrame || plainProbe.requests-reqsBefore != 1 {
				t.Fatalf("plain VisibilityChanged(true) Animated.Delay: needsFrame=%v reqDelta=%d, want true and 1",
					w.needsFrame, plainProbe.requests-reqsBefore)
			}
		})
		noErrors(t, h)
	})

	t.Run("tray panel freeze cancels timers and blocks valuePaint RequestFrame", func(t *testing.T) {
		var animVal Animated[float32]
		var bgVal Value[Color]
		bgVal.Set(red)
		styleBlue := false

		panelView := newView(func(cx *Cx) Element {
			c := green
			if styleBlue {
				c = blue
			}
			return Div().ID("panel").Column().
				Child(Canvas(func(p *Painter) {
					p.FillRect(0, 0, 10+animVal.Value(p), 10, red)
				}).Width(160).Height(20)).
				Child(Div().ID("bg").Width(40).Height(20).BackgroundFrom(&bgVal)).
				Child(Div().ID("styled").Width(40).Height(20).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
		})
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 200, Height: 120, ManualClock: true})
		defer h.Close()

		var tr *Tray
		h.Run(func(a *App) {
			var err error
			tr, err = a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Root: panelView},
			})
			if err != nil {
				t.Fatal(err)
			}
		})
		must(t, h.OpenTrayPanel(0))
		pw := tr.panel.rt

		// Start both Animated.Delay and Style.Delay inside the open panel.
		h.do(func() {
			animVal.AnimateTo(&Cx{w: pw, view: panelView}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			styleBlue = true
			pw.invalidate(panelView)
		})
		h.do(func() {
			if len(h.app.timers) != 2 {
				t.Fatalf("open panel timers = %d, want 2", len(h.app.timers))
			}
		})

		// Closing the tray panel freezes scheduling and cancels both timers.
		must(t, h.CloseTrayPanel(0))
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("closed tray panel leaked timers: %d", len(h.app.timers))
			}
			// Verify valuePaint with paintOnly=true respects frozenTrayPanel() and
			// never calls plat.RequestFrame().
			probe := &webFrameProbe{}
			pw.plat = probe
			pw.paintOnly = true
			pw.needsFrame = false
			bgVal.Set(blue)
			if probe.requests != 0 {
				t.Fatalf("frozen tray panel called RequestFrame %d times on valuePaint, want 0", probe.requests)
			}
			pw.plat = nil
			pw.paintOnly = false
			pw.needsFrame = false
		})

		// Advance partway while closed: zero frames, zero timers.
		gClosed := pw.gen
		h.Advance(40 * ms)
		if pw.gen != gClosed {
			t.Fatalf("closed tray panel rendered frames: gen %d->%d", gClosed, pw.gen)
		}

		// Reopen before deadline -> both timers resume and wake at t=100ms.
		must(t, h.OpenTrayPanel(0))
		h.do(func() {
			if len(h.app.timers) != 2 {
				t.Fatalf("reopened panel before deadline timers = %d, want 2", len(h.app.timers))
			}
		})
		h.Advance(60 * ms)
		h.do(func() {
			if !pw.animating {
				t.Fatal("reopened tray panel did not wake at 100ms")
			}
		})
		h.Advance(100 * ms)
		h.do(func() {
			if pw.animating {
				t.Fatal("tray panel still animating at end")
			}
		})

		// Close across deadline -> reopen wakes immediately.
		h.do(func() {
			animVal.AnimateTo(&Cx{w: pw, view: panelView}, 0, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			styleBlue = false
			pw.invalidate(panelView)
		})
		must(t, h.CloseTrayPanel(0))
		h.Advance(150 * ms)
		h.do(func() {
			if len(h.app.timers) != 0 {
				t.Fatalf("frozen panel timers after advancing past deadline = %d, want 0", len(h.app.timers))
			}
		})
		must(t, h.OpenTrayPanel(0))
		h.do(func() {
			if !pw.animating {
				t.Fatal("reopening tray panel past deadline did not immediately wake animations")
			}
		})
		h.Advance(100 * ms)
		h.do(func() {
			if pw.animating {
				t.Fatal("tray panel still animating after second transition")
			}
		})
		noErrors(t, h)
	})

	t.Run("shared Animated deadline-boundary close unsubscribe handoff and dual-hide resume", func(t *testing.T) {
		// Case A: Closing first window at or past wakeAt immediately wakes live second window.
		t.Run("deadline-boundary close wakes surviving window", func(t *testing.T) {
			var shared Animated[float32]
			makeView := func() View {
				return newView(func(cx *Cx) Element {
					return Div().Width(10 + shared.Value(cx)).Height(10).Background(red)
				})
			}
			v1, v2 := makeView(), makeView()
			h := NewHeadless(v1, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
			defer h.Close()

			var w2 *windowRuntime
			h.do(func() {
				w2 = h.app.openHeadless(WindowOptions{Width: 200, Height: 100}, v2)
				shared.AnimateTo(&Cx{w: h.w, view: v1}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			})
			// Move clock directly past c.start before timer fires, then close w1.
			h.do(func() {
				*h.app.clock = h.app.clock.Add(120 * ms)
				h.w.closeRuntime()
			})
			// Pump runs w2's invalidated frame at t=120ms -> w2 must be actively animating.
			h.do(func() {
				if !w2.animating {
					t.Fatal("surviving window w2 was dropped when w1 closed at/past wakeAt")
				}
			})
			h.Advance(100 * ms)
			h.do(func() {
				if w2.animating {
					t.Fatal("w2 still animating at end")
				}
				w2.closeRuntime()
				if len(h.app.timers) != 0 {
					t.Fatalf("leftover timers: %d", len(h.app.timers))
				}
			})
		})

		// Case B: First window stays open but unsubscribes -> wakeWindow immediately hands off to w2.
		t.Run("first window unsubscribe hands off wake immediately", func(t *testing.T) {
			var shared Animated[float32]
			w1Read := true
			v1 := newView(func(cx *Cx) Element {
				if !w1Read {
					return Div().Width(10).Height(10).Background(blue)
				}
				return Div().Width(10 + shared.Value(cx)).Height(10).Background(red)
			})
			v2 := newView(func(cx *Cx) Element {
				return Div().Width(10 + shared.Value(cx)).Height(10).Background(red)
			})
			h := NewHeadless(v1, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
			defer h.Close()

			var w2 *windowRuntime
			h.do(func() {
				w2 = h.app.openHeadless(WindowOptions{Width: 200, Height: 100}, v2)
				shared.AnimateTo(&Cx{w: h.w, view: v1}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			})
			h.Advance(30 * ms)
			// w1 stops reading shared while staying open.
			update(h, v1, func() { w1Read = false })
			h.do(func() {
				if shared.wakeWindow != w2 {
					t.Fatalf("wakeWindow = %p, want w2 (%p) immediately after w1 unsubscribed", shared.wakeWindow, w2)
				}
				if len(h.app.timers) != 1 {
					t.Fatalf("timers = %d, want 1", len(h.app.timers))
				}
				// Hiding w1 now must not affect w2's wake timer.
				h.Window().Hide()
				if len(h.app.timers) != 1 {
					t.Fatalf("hiding unsubscribed w1 affected w2 timer: timers = %d", len(h.app.timers))
				}
			})
			h.Advance(70 * ms) // t=100ms -> w2 wakes
			h.do(func() {
				if !w2.animating {
					t.Fatal("w2 did not wake after w1 unsubscribed and hid")
				}
			})
			h.Advance(100 * ms)
			h.do(func() {
				if w2.animating {
					t.Fatal("w2 still animating at end")
				}
				w2.closeRuntime()
			})
		})

		// Case C: Both windows hide (0 timers), then first window activates while w2 stays hidden.
		t.Run("dual hide suspends to zero timers and resumes when either window activates", func(t *testing.T) {
			var shared Animated[float32]
			makeView := func() View {
				return newView(func(cx *Cx) Element {
					return Div().Width(10 + shared.Value(cx)).Height(10).Background(red)
				})
			}
			v1, v2 := makeView(), makeView()
			h := NewHeadless(v1, HeadlessOptions{Width: 200, Height: 100, ManualClock: true})
			defer h.Close()

			var w2 *windowRuntime
			h.do(func() {
				w2 = h.app.openHeadless(WindowOptions{Width: 200, Height: 100}, v2)
				shared.AnimateTo(&Cx{w: h.w, view: v1}, 100, Timing{Duration: 100 * ms, Delay: 100 * ms, Easing: Linear})
			})
			h.do(func() {
				h.Window().Hide() // hands off from w1 to w2
				if len(h.app.timers) != 1 || shared.wakeWindow != w2 {
					t.Fatalf("after hiding w1: timers=%d wakeWindow=%p want w2=%p", len(h.app.timers), shared.wakeWindow, w2)
				}
				w2.handle.Hide() // both hidden -> zero active timers
				if len(h.app.timers) != 0 || shared.wakeWindow != nil || !shared.wakePending {
					t.Fatalf("after hiding both: timers=%d wakeWindow=%p wakePending=%v", len(h.app.timers), shared.wakeWindow, shared.wakePending)
				}
			})
			h.Advance(40 * ms)
			h.do(func() {
				if len(h.app.timers) != 0 {
					t.Fatalf("timers while both hidden = %d, want 0", len(h.app.timers))
				}
				// Activate w1 while w2 remains hidden -> w1 re-arms timer.
				h.Window().Activate()
				if len(h.app.timers) != 1 || shared.wakeWindow != h.w {
					t.Fatalf("after activating w1: timers=%d wakeWindow=%p want w1=%p", len(h.app.timers), shared.wakeWindow, h.w)
				}
			})
			h.Advance(60 * ms) // t=100ms -> w1 wakes
			if !h.Animating() {
				t.Fatal("w1 did not wake after resuming from dual-hide")
			}
			h.Advance(100 * ms)
			if h.Animating() || quadOf(t, h, red).Bounds.W != 110 {
				t.Fatalf("w1 did not settle after dual-hide resume: animating=%v", h.Animating())
			}
			h.do(func() {
				w2.closeRuntime()
				if len(h.app.timers) != 0 {
					t.Fatalf("leftover timers: %d", len(h.app.timers))
				}
			})
		})
	})
}

type backpressureTestExecutor struct {
	inlineRenderExecutor
	full bool
}

func (e *backpressureTestExecutor) pendingFull(*windowRuntime) bool { return e.full }

func TestStyleDelayBackpressureAndReentry(t *testing.T) {
	ms := time.Millisecond

	type delayScenario struct {
		name  string
		setup func(t *testing.T) (*Headless, func(w *windowRuntime))
	}
	scenarios := []delayScenario{
		{
			name: "colorTargets",
			setup: func(t *testing.T) (*Headless, func(*windowRuntime)) {
				changed := false
				v := newView(func(*Cx) Element {
					c := red
					if changed {
						c = blue
					}
					return Div().ID("root").Child(
						Div().ID("box").Width(80).Height(30).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
				return h, func(w *windowRuntime) {
					changed = true
					w.invalidate(v)
				}
			},
		},
		{
			name: "paintBinding_delayRepaintable",
			setup: func(t *testing.T) (*Headless, func(*windowRuntime)) {
				var bg Value[Color]
				bg.Set(red)
				v := newView(func(*Cx) Element {
					return Div().ID("root").Child(
						Div().ID("box").Width(80).Height(30).BackgroundFrom(&bg).Transition(100 * ms).Delay(100 * ms).Ease(Linear),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
				return h, func(*windowRuntime) {
					bg.Set(blue)
				}
			},
		},
		{
			name: "animateLayout_delayRepaintable",
			setup: func(t *testing.T) (*Headless, func(*windowRuntime)) {
				v, swapped, _ := swapView(func(d *DivElement) { d.AnimateLayout().Transition(100 * ms).Delay(100 * ms).Ease(Linear) })
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
				return h, func(w *windowRuntime) {
					*swapped = true
					w.invalidate(v)
				}
			},
		},
		{
			name: "webview_fullBuild",
			setup: func(t *testing.T) (*Headless, func(*windowRuntime)) {
				changed := false
				v := newView(func(*Cx) Element {
					c := red
					if changed {
						c = blue
					}
					return Div().ID("root").Child(
						WebView("web").Width(120).Height(60).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear),
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
				return h, func(w *windowRuntime) {
					changed = true
					w.invalidate(v)
				}
			},
		},
	}

	// 1. End-to-end platformHandler.Frame() reentry preserves animOnly and respects
	// ADR-040 pendingFull backpressure across all Style.Delay routing modes.
	for _, sc := range scenarios {
		t.Run("Frame_backpressure_"+sc.name, func(t *testing.T) {
			h, trigger := sc.setup(t)
			defer h.Close()

			h.do(func() {
				w := h.w
				probe := &occlusionFrameProbe{}
				exec := &backpressureTestExecutor{}
				origExec := h.app.executor
				w.plat, w.surface = probe, probe
				h.app.executor = exec
				defer func() {
					w.stopOcclusionRetries()
					w.plat, w.surface, w.needsFrame, w.animBackpressured = nil, nil, false, false
					h.app.executor = origExec
				}()

				trigger(w)
				w.produceFrame(true)
				w.visualStale = false
				if w.delayWakeTimer == nil || w.needsFrame {
					t.Fatalf("after starting Delay: delayWakeTimer=%v needsFrame=%v", w.delayWakeTimer != nil, w.needsFrame)
				}

				// Expire Delay timer -> arms pure-animation wake frame.
				reqsBefore := probe.requests
				*h.app.clock = h.app.clock.Add(100 * ms)
				h.app.runTimers()
				if !w.needsFrame || !w.animOnly || probe.requests-reqsBefore != 1 {
					t.Fatalf("on Delay expiry: needsFrame=%v animOnly=%v reqDelta=%d, want true/true/1",
						w.needsFrame, w.animOnly, probe.requests-reqsBefore)
				}

				// Render pending slot is full: platformHandler.Frame() re-enters
				// resumeDelayWake() -> requestDelayWakeFrame() before produceFrame().
				// animOnly must stay true so produceFrame() enforces ADR-040 backpressure.
				exec.full = true
				genBefore := w.presented.gen
				rendersBefore := probe.renders
				reqsBefore = probe.requests
				(*platformHandler)(w).Frame(platform.FrameInfo{})
				if !w.animOnly || !w.animBackpressured || !w.needsFrame {
					t.Fatalf("Frame() under pendingFull bypassed backpressure: animOnly=%v animBackpressured=%v needsFrame=%v",
						w.animOnly, w.animBackpressured, w.needsFrame)
				}
				if w.presented.gen != genBefore || probe.renders != rendersBefore || probe.requests != reqsBefore {
					t.Fatalf("Frame() under pendingFull committed or requested extra frame: gen %d->%d renders %d->%d reqs %d->%d",
						genBefore, w.presented.gen, rendersBefore, probe.renders, reqsBefore, probe.requests)
				}

				// Repeated resumeDelayWake(), wakeVisual(), and Frame() while already
				// animBackpressured must neither clear animBackpressured nor emit extra RequestFrames.
				w.resumeDelayWake()
				w.wakeVisual()
				(*platformHandler)(w).Frame(platform.FrameInfo{})
				if !w.animBackpressured || !w.animOnly || !w.needsFrame {
					t.Fatalf("reentry while animBackpressured mutated state: bp=%v animOnly=%v needsFrame=%v",
						w.animBackpressured, w.animOnly, w.needsFrame)
				}
				if w.presented.gen != genBefore || probe.renders != rendersBefore || probe.requests != reqsBefore {
					t.Fatalf("reentry while animBackpressured submitted or requested frame: gen %d->%d renders %d->%d reqs %d->%d",
						genBefore, w.presented.gen, rendersBefore, probe.renders, reqsBefore, probe.requests)
				}

				// Once pending slot frees, Frame() commits and starts the animation cleanly.
				exec.full = false
				w.animBackpressured = false
				(*platformHandler)(w).Frame(platform.FrameInfo{})
				if w.presented.gen <= genBefore || !w.animating || w.animBackpressured {
					t.Fatalf("after slot freed: gen %d->%d animating=%v bp=%v",
						genBefore, w.presented.gen, w.animating, w.animBackpressured)
				}
			})
			noErrors(t, h)
		})
	}

	// 2. Concurrent running pure animation + Style.Delay expiry, and VisibilityChanged(true)
	// followed immediately by wakeVisual(), both preserve animOnly == true without extra RequestFrames.
	t.Run("concurrent_pure_animation_and_VisibilityChanged_plus_wakeVisual_preserve_animOnly", func(t *testing.T) {
		changed := false
		showSpinner := true
		v := newView(func(*Cx) Element {
			c := red
			if changed {
				c = blue
			}
			col := Div().ID("root").Column().
				Child(Div().ID("box").Width(80).Height(30).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
			if showSpinner {
				col.Child(Spinner().ID("spin"))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			w := h.w
			probe := &occlusionFrameProbe{}
			exec := &backpressureTestExecutor{}
			origExec := h.app.executor
			w.plat, w.surface = probe, probe
			h.app.executor = exec
			defer func() {
				w.stopOcclusionRetries()
				w.plat, w.surface, w.needsFrame, w.animBackpressured = nil, nil, false, false
				h.app.executor = origExec
			}()

			// Spinner drives continuous pure-animation frames (needsFrame=true, animOnly=true).
			changed = true
			w.invalidate(v)
			w.produceFrame(true)
			if !w.needsFrame || !w.animOnly || w.delayWakeTimer == nil {
				t.Fatalf("expected running Spinner + armed Delay: needsFrame=%v animOnly=%v timer=%v",
					w.needsFrame, w.animOnly, w.delayWakeTimer != nil)
			}

			// Style.Delay expires while pure-animation frame is already pending.
			reqsBefore := probe.requests
			*h.app.clock = h.app.clock.Add(100 * ms)
			h.app.runTimers()
			if !w.animOnly || probe.requests != reqsBefore {
				t.Fatalf("Delay expiry during pure animation: animOnly=%v reqDelta=%d, want true and 0",
					w.animOnly, probe.requests-reqsBefore)
			}
			exec.full = true
			genBefore := w.presented.gen
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if !w.animBackpressured || !w.animOnly || w.presented.gen != genBefore {
				t.Fatalf("Frame() during concurrent pure animation + Delay bypassed backpressure: bp=%v animOnly=%v gen %d->%d",
					w.animBackpressured, w.animOnly, genBefore, w.presented.gen)
			}

			// Settle and stop Spinner, then test VisibilityChanged(true) followed immediately by wakeVisual().
			exec.full = false
			w.animBackpressured = false
			showSpinner = false
			*h.app.clock = h.app.clock.Add(200 * ms)
			w.invalidate(v)
			w.produceFrame(true)

			changed = false
			w.invalidate(v)
			w.produceFrame(true)
			w.visualStale = false
			(*platformHandler)(w).VisibilityChanged(false)
			*h.app.clock = h.app.clock.Add(150 * ms)
			reqsBefore = probe.requests
			(*platformHandler)(w).VisibilityChanged(true)
			if !w.needsFrame || !w.animOnly || probe.requests-reqsBefore != 1 {
				t.Fatalf("VisibilityChanged(true): needsFrame=%v animOnly=%v reqDelta=%d, want true/true/1",
					w.needsFrame, w.animOnly, probe.requests-reqsBefore)
			}
			// Immediate wakeVisual() re-enters requestDelayWakeFrame() while pending==true.
			reqsAfterVis := probe.requests
			w.wakeVisual()
			if !w.animOnly || probe.requests != reqsAfterVis {
				t.Fatalf("wakeVisual() after VisibilityChanged(true): animOnly=%v reqDelta=%d, want true and 0",
					w.animOnly, probe.requests-reqsAfterVis)
			}
			// Subsequent Frame() under pendingFull still enforces backpressure.
			exec.full = true
			genBefore = w.presented.gen
			(*platformHandler)(w).Frame(platform.FrameInfo{})
			if !w.animBackpressured || !w.animOnly || w.presented.gen != genBefore {
				t.Fatalf("Frame() after VisibilityChanged+wakeVisual bypassed backpressure: bp=%v animOnly=%v gen %d->%d",
					w.animBackpressured, w.animOnly, genBefore, w.presented.gen)
			}
		})
		noErrors(t, h)
	})

	// 3. Non-animation dirty frame (user input setting needsFrame=true, animOnly=false)
	// combined with Style.Delay expiry must keep animOnly == false and bypass animation backpressure.
	t.Run("user_input_dirty_frame_keeps_animOnly_false_across_Delay_expiry", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			webview bool
			paintID string
		}{
			{name: "markDirty_colorTargets", webview: false},
			{name: "markPaintState_colorTargets", webview: false, paintID: "root/btn"},
			{name: "markPaintState_upgraded_for_webview", webview: true, paintID: "root/btn"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				changed := false
				v := newView(func(*Cx) Element {
					c := red
					if changed {
						c = blue
					}
					col := Div().ID("root").Column().
						Child(Div().ID("btn").Width(60).Height(20).Background(green).HoverStyle(func(s *Style) { s.Background(White) }))
					if tc.webview {
						col.Child(WebView("web").Width(120).Height(60).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
					} else {
						col.Child(Div().ID("box").Width(80).Height(30).Background(c).Transition(100 * ms).Delay(100 * ms).Ease(Linear))
					}
					return col
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140, ManualClock: true, verifyIncremental: true})
				defer h.Close()

				h.do(func() {
					w := h.w
					probe := &occlusionFrameProbe{}
					exec := &backpressureTestExecutor{full: true}
					origExec := h.app.executor
					w.plat, w.surface = probe, probe
					h.app.executor = exec
					defer func() {
						w.stopOcclusionRetries()
						w.plat, w.surface, w.needsFrame, w.animBackpressured = nil, nil, false, false
						h.app.executor = origExec
					}()

					changed = true
					w.invalidate(v)
					w.produceFrame(true)
					if w.delayWakeTimer == nil || w.needsFrame {
						t.Fatalf("expected armed Delay and idle window: timer=%v needsFrame=%v", w.delayWakeTimer != nil, w.needsFrame)
					}

					// User input schedules a non-animation frame (animOnly == false).
					if tc.paintID != "" {
						w.markPaintState(tc.paintID)
					} else {
						w.markDirty()
					}
					if !w.needsFrame || w.animOnly {
						t.Fatalf("user input frame expected needsFrame=true animOnly=false, got %v/%v", w.needsFrame, w.animOnly)
					}

					// Delay expires on top of the pending non-animation frame.
					reqsBefore := probe.requests
					*h.app.clock = h.app.clock.Add(100 * ms)
					h.app.runTimers()
					if !w.needsFrame || w.animOnly || probe.requests != reqsBefore {
						t.Fatalf("Delay expiry over user input: needsFrame=%v animOnly=%v reqDelta=%d, want true/false/0",
							w.needsFrame, w.animOnly, probe.requests-reqsBefore)
					}

					// Entering Frame() even while pendingFull==true must commit because animOnly==false.
					genBefore := w.presented.gen
					(*platformHandler)(w).Frame(platform.FrameInfo{})
					if w.animBackpressured || w.presented.gen <= genBefore {
						t.Fatalf("non-animation user frame was backpressured: bp=%v gen %d->%d",
							w.animBackpressured, genBefore, w.presented.gen)
					}
				})
				noErrors(t, h)
			})
		}
	})
}
