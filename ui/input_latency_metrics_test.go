//go:build ambi_metrics

package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type inputLatencyNoopSurface struct{}

func (*inputLatencyNoopSurface) Configure(int, int) error                         { return nil }
func (*inputLatencyNoopSurface) Render(*scene.Scene, scene.GlyphRasterizer) error { return nil }
func (*inputLatencyNoopSurface) Close()                                           {}

type inputLatencyFixture struct {
	h       *Headless
	handler *platformHandler
	rec     *metricsRecorder
	view    View
	clicks  int
	broken  bool // the next click duplicates an element ID
	dup     bool
	text    Value[string]
}

// newInputLatencyFixture opens a window whose elements each react to one
// kind of input, with metrics recording and the opening frames drained.
func newInputLatencyFixture(t *testing.T) *inputLatencyFixture {
	t.Helper()
	f := &inputLatencyFixture{}
	f.view = newView(func(cx *Cx) Element {
		root := Div().Column().Grow(1).Child(
			Div().ID("hover").Height(40).Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0x0000ff)) }),
			Button("button", "Button").Transition(0).OnClick(func(*Cx) {
				f.clicks++
				f.dup = f.broken
			}),
			Div().ID("scroll").Column().Height(80).OverflowYScroll().Child(Text("content").Height(400).Shrink(0)),
			TextField("field", "").Bind(&f.text),
		)
		if f.dup {
			root.Child(Button("button", "again"))
		}
		return root
	})
	f.h = NewHeadless(f.view, HeadlessOptions{Width: 400, Height: 300})
	t.Cleanup(f.h.Close)
	noErrors(t, f.h)
	f.handler = (*platformHandler)(f.h.w)
	f.h.do(func() {
		f.h.w.surface = &inputLatencyNoopSurface{}
		f.rec = f.h.w.enableMetrics()
	})
	f.drain()
	return f
}

func (f *inputLatencyFixture) drain() []frameMetrics { return drainFrameMetrics(f.h, f.rec) }

// inputs drains the recorded frames and returns the input of those that
// have any.
func (f *inputLatencyFixture) inputs() []inputMetrics {
	var out []inputMetrics
	for _, m := range f.drain() {
		if m.Input.Events != 0 {
			out = append(out, m.Input)
		}
	}
	return out
}

// one requires exactly one recorded frame with input and returns it.
func (f *inputLatencyFixture) one(t *testing.T) inputMetrics {
	t.Helper()
	in := f.inputs()
	if len(in) != 1 {
		t.Fatalf("want one frame with input, got %+v", in)
	}
	return in[0]
}

func (f *inputLatencyFixture) center(t *testing.T, id string) Point {
	t.Helper()
	p, err := f.h.center(id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *inputLatencyFixture) pointer(phase platform.PointerPhase, p Point, at time.Time) {
	var btn platform.PointerButton
	if phase == platform.PointerDown || phase == platform.PointerUp {
		btn = platform.PointerButtonPrimary
	}
	f.h.do(func() {
		f.handler.Pointer(platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Clicks: 1, Time: at})
	})
}

// wantLatency checks d against the time elapsed since the event: at least
// the event's age when dispatched, and well short of a hang.
func wantLatency(t *testing.T, what string, d time.Duration, has bool, age time.Duration) {
	t.Helper()
	if !has || d < age || d > age+5*time.Second {
		t.Fatalf("%s = %v (known %t), want at least %v", what, d, has, age)
	}
}

func TestInputLatencyPointer(t *testing.T) {
	f := newInputLatencyFixture(t)
	hover, button := f.center(t, "hover"), f.center(t, "button")
	const age = 5 * time.Millisecond

	// Hover on an element with a hover style is continuous input.
	f.pointer(platform.PointerMove, hover, time.Now().Add(-age))
	in := f.one(t)
	wantLatency(t, "hover", in.Continuous, in.HasContinuous, age)
	wantLatency(t, "hover wait", in.Wait, in.HasWait, age)
	if in.HasDiscrete || in.Events != 1 || in.Fallbacks != 0 {
		t.Fatalf("hover = %+v, want one continuous sample", in)
	}

	// A move that changes nothing requests no frame and has no sample.
	f.pointer(platform.PointerMove, Point{X: hover.X + 1, Y: hover.Y}, time.Now().Add(-age))
	if in := f.inputs(); len(in) != 0 {
		t.Fatalf("a move without effect was attributed: %+v", in)
	}

	// Two moves before a frame are one sample from the earlier event.
	f.h.do(func() {
		now := time.Now()
		f.handler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: button.X, Y: button.Y, Time: now.Add(-20 * time.Millisecond)})
		f.handler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hover.X, Y: hover.Y, Time: now.Add(-age)})
	})
	in = f.one(t)
	wantLatency(t, "merged moves", in.Continuous, in.HasContinuous, 20*time.Millisecond)
	wantLatency(t, "merged wait", in.Wait, in.HasWait, 20*time.Millisecond)
	if in.Events != 2 || in.HasDiscrete {
		t.Fatalf("merged moves = %+v, want two continuous events", in)
	}

	// A press and a release are discrete; the move that precedes the press
	// in the same frame keeps its own continuous sample.
	f.h.do(func() {
		now := time.Now()
		f.handler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: button.X, Y: button.Y, Time: now.Add(-age)})
		f.handler.Pointer(platform.PointerEvent{Phase: platform.PointerDown, X: button.X, Y: button.Y, Clicks: 1, Time: now.Add(-2 * age), Button: platform.PointerButtonPrimary})
	})
	in = f.one(t)
	wantLatency(t, "move before press", in.Continuous, in.HasContinuous, age)
	wantLatency(t, "press", in.Discrete, in.HasDiscrete, 2*age)
	if in.Events != 2 || in.Fallbacks != 0 {
		t.Fatalf("move and press = %+v, want two events", in)
	}

	// Without a native time, input starts at its dispatch and counts as a
	// fallback with an unknown wait.
	f.pointer(platform.PointerUp, button, time.Time{})
	in = f.one(t)
	if f.clicks != 1 || !in.HasDiscrete || in.HasContinuous || in.HasWait || in.Events != 1 || in.Fallbacks != 1 {
		t.Fatalf("release without a native time = %+v after %d clicks, want one discrete fallback", in, f.clicks)
	}
	noErrors(t, f.h)
}

func TestInputLatencyScrollAndAccessibility(t *testing.T) {
	f := newInputLatencyFixture(t)
	scroll := f.center(t, "scroll")
	const age = 5 * time.Millisecond

	f.h.do(func() {
		f.handler.Scroll(platform.ScrollEvent{X: scroll.X, Y: scroll.Y, DY: 25, Precise: true, Time: time.Now().Add(-age)})
	})
	in := f.one(t)
	wantLatency(t, "scroll", in.Continuous, in.HasContinuous, age)
	if in.HasDiscrete || in.Events != 1 {
		t.Fatalf("scroll = %+v, want one continuous sample", in)
	}
	f.drain() // the scroll bar's fade-out

	// An accessibility action has no native event: it starts at its
	// dispatch without counting as a fallback.
	f.h.do(func() { f.handler.AXAction("button", "press") })
	in = f.one(t)
	if f.clicks != 1 || !in.HasDiscrete || in.HasContinuous || in.HasWait || in.Events != 1 || in.Fallbacks != 0 {
		t.Fatalf("accessibility press = %+v after %d clicks, want one discrete sample without fallback", in, f.clicks)
	}
}

func TestInputLatencyKeysAndText(t *testing.T) {
	f := newInputLatencyFixture(t)
	const age = 5 * time.Millisecond
	key := func(name KeyName, mods Modifiers, repeat bool, at time.Time) {
		f.h.do(func() {
			f.handler.Key(platform.KeyEvent{Down: true, Key: string(name), Mods: platform.Modifiers(mods), Repeat: repeat, Time: at})
		})
	}

	// Outside a text field, keys are discrete unless they repeat.
	f.h.do(func() {
		w := f.h.w
		for _, c := range []struct {
			e    platform.KeyEvent
			want bool
		}{
			{platform.KeyEvent{Key: "left"}, true},
			{platform.KeyEvent{Key: "left", Repeat: true}, false},
		} {
			if got := w.keyInputDiscrete(c.e); got != c.want {
				t.Errorf("unfocused %+v discrete = %t, want %t", c.e, got, c.want)
			}
		}
	})

	f.h.Focus("field")
	f.drain()
	f.h.do(func() {
		w := f.h.w
		for _, c := range []struct {
			e    platform.KeyEvent
			want bool
		}{
			{platform.KeyEvent{Key: "a"}, false},
			{platform.KeyEvent{Key: "left", Mods: platform.Modifiers(ModShift)}, false},
			{platform.KeyEvent{Key: "a", Mods: platform.Modifiers(modKey())}, true},
			{platform.KeyEvent{Key: "a", Mods: platform.Modifiers(modKey()), Repeat: true}, false},
			{platform.KeyEvent{Key: "enter"}, true},
			{platform.KeyEvent{Key: "escape"}, true},
			{platform.KeyEvent{Key: "tab"}, true},
		} {
			if got := w.keyInputDiscrete(c.e); got != c.want {
				t.Errorf("text field %+v discrete = %t, want %t", c.e, got, c.want)
			}
		}
	})

	// Typing: the backend notes the key event's time while it delivers the
	// text it produced.
	f.h.do(func() {
		f.handler.NoteInputTime(time.Now().Add(-age))
		f.handler.Text("ab")
		f.handler.NoteInputTime(time.Time{})
	})
	in := f.one(t)
	wantLatency(t, "typing", in.Continuous, in.HasContinuous, age)
	if in.HasDiscrete || in.Events != 1 || in.Fallbacks != 0 {
		t.Fatalf("typing = %+v, want one continuous sample", in)
	}

	// Moving the caret is continuous; selecting all is a discrete command.
	key(KeyLeft, 0, false, time.Now().Add(-age))
	in = f.one(t)
	wantLatency(t, "caret", in.Continuous, in.HasContinuous, age)
	if in.HasDiscrete {
		t.Fatalf("caret = %+v, want continuous", in)
	}
	key("a", modKey(), false, time.Now().Add(-age))
	in = f.one(t)
	wantLatency(t, "select all", in.Discrete, in.HasDiscrete, age)
	if in.HasContinuous || in.Events != 1 {
		t.Fatalf("select all = %+v, want one discrete sample", in)
	}

	// Text without a noted time falls back to its dispatch.
	f.h.do(func() { f.handler.Text("c") })
	in = f.one(t)
	if !in.HasContinuous || in.HasWait || in.Fallbacks != 1 {
		t.Fatalf("text without a time = %+v, want a continuous fallback", in)
	}
	var text string
	f.h.do(func() { text = f.text.value })
	if text != "c" { // select all, then type over the selection
		t.Fatalf("field text = %q, want c", text)
	}
}

// TestInputLatencyFrameNotHandedOff keeps the input of a frame that failed
// to build counted without a latency, and does not move it to a later frame.
func TestInputLatencyFrameNotHandedOff(t *testing.T) {
	f := newInputLatencyFixture(t)
	button := f.center(t, "button")
	f.pointer(platform.PointerMove, button, time.Now())
	f.pointer(platform.PointerDown, button, time.Now())
	f.drain()

	f.broken = true
	f.pointer(platform.PointerUp, button, time.Now().Add(-5*time.Millisecond))
	if len(f.h.Errors()) == 0 {
		t.Fatal("the duplicate ID did not fail the build")
	}
	var failed, later []frameMetrics
	for _, m := range f.drain() {
		if m.Committed {
			later = append(later, m)
		} else {
			failed = append(failed, m)
		}
	}
	if len(failed) != 1 || failed[0].Input.Events != 1 || failed[0].Input.HasDiscrete || failed[0].Input.HasContinuous ||
		failed[0].Input.HasDiscreteGlass || failed[0].Input.HasContinuousGlass {
		t.Fatalf("failed frame input = %+v, want one event without latency", failed)
	}

	f.broken = false
	f.h.do(func() {
		f.dup = false
		f.h.w.invalidate(f.view)
	})
	for _, m := range append(later, f.drain()...) {
		if m.Input.Events != 0 {
			t.Fatalf("the failed frame's input moved to a later frame: %+v", m.Input)
		}
	}
}

// TestInputLatencyFrameDuringDispatch attributes an input to a frame produced
// while it is dispatched, such as a synchronous resize frame, and not again
// to the next one.
func TestInputLatencyFrameDuringDispatch(t *testing.T) {
	f := newInputLatencyFixture(t)
	const age = 5 * time.Millisecond
	f.h.do(func() {
		w := f.h.w
		in := w.metricInputBegin(true, time.Now().Add(-age))
		w.markDirty()
		w.produceFrame(true)
		w.markDirty() // more work after the nested frame still belongs to it
		w.metricInputEnd(in)
	})
	frames := f.drain()
	if len(frames) != 2 {
		t.Fatalf("want the nested frame and the one after it, got %d", len(frames))
	}
	in := frames[0].Input
	wantLatency(t, "nested frame", in.Discrete, in.HasDiscrete, age)
	if in.Events != 1 || frames[1].Input.Events != 0 {
		t.Fatalf("nested frame input %+v, next %+v; want the input once", in, frames[1].Input)
	}
}

// TestInputLatencyDerived attributes an input whose only effect is through a
// Derived value to the frame of that value's change, and drops it when the
// value cuts off.
func TestInputLatencyDerived(t *testing.T) {
	var source Value[int]
	tens := Derive(func(at ReadContext) int { return source.Get(at) / 10 })
	h := headless(t, newView(func(cx *Cx) Element {
		return Text(string(rune('0' + tens.Get(cx))))
	}))
	noErrors(t, h)
	var rec *metricsRecorder
	h.do(func() {
		h.w.surface = &inputLatencyNoopSurface{}
		rec = h.w.enableMetrics()
	})
	drainFrameMetrics(h, rec)
	const age = 5 * time.Millisecond
	set := func(v int) {
		h.do(func() {
			w := h.w
			in := w.metricInputBegin(true, time.Now().Add(-age))
			source.Set(v)
			w.metricInputEnd(in)
			if w.metricsState.input.parked.Events != 1 || w.metricsState.pending.Input.Events != 0 {
				t.Errorf("derived-only input was not parked: %+v", w.metricsState.input)
			}
		})
	}

	set(10)
	var with []inputMetrics
	for _, m := range drainFrameMetrics(h, rec) {
		if m.Input.Events != 0 {
			with = append(with, m.Input)
		}
	}
	if len(with) != 1 {
		t.Fatalf("derived change: want one frame with input, got %+v", with)
	}
	wantLatency(t, "derived change", with[0].Discrete, with[0].HasDiscrete, age)

	set(11) // tens stays 1
	h.do(func() { h.w.markDirty() })
	for _, m := range drainFrameMetrics(h, rec) {
		if m.Input.Events != 0 {
			t.Fatalf("a cut off derived input was attributed: %+v", m.Input)
		}
	}
	h.do(func() {
		if s := h.w.metricsState.input; s.parked.Events != 0 {
			t.Errorf("the cut off input stayed parked: %+v", s.parked)
		}
	})
	noErrors(t, h)
}

func TestInputLatencyPresentation(t *testing.T) {
	inside := Point{X: 10, Y: 10}

	// Hovering a static Div without visual hover subscription must neither
	// schedule a frame nor emit a presented input latency sample (D3569).
	staticH, staticHandler, _, _ := setupFeedbackMetricsWindow(t, true)
	staticW := staticH.w
	staticRec := staticW.metricsState.recorder
	staticGen := staticW.gen
	staticAt := time.Now().Add(-5 * time.Millisecond)
	staticHandler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: inside.X, Y: inside.Y, Time: staticAt})
	if staticW.needsFrame || len(staticW.styleDirty) != 0 {
		t.Fatalf("hovering static root unexpectedly dirtied window: needsFrame=%v styleDirty=%v", staticW.needsFrame, staticW.styleDirty)
	}
	staticHandler.Frame(platform.FrameInfo{Signal: time.Now()})
	if staticW.gen != staticGen {
		t.Fatalf("hovering static root produced frame %d -> %d", staticGen, staticW.gen)
	}
	if got := staticRec.Drain(); len(got) != 0 {
		t.Fatalf("hovering static root recorded unexpected metrics rows: %+v", got)
	}

	h, handler, dev, _ := setupFeedbackMetricsView(t, true, newView(func(*Cx) Element {
		return Div().ID("root").Size(320).Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0x112233)) })
	}))
	w := h.w
	rec := w.metricsState.recorder

	at := time.Now().Add(-5 * time.Millisecond)
	handler.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: inside.X, Y: inside.Y, Time: at})
	handler.Frame(platform.FrameInfo{Signal: time.Now()})
	handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), PresentedAt: at.Add(30 * time.Millisecond)})
	rows := rec.Drain()
	if len(rows) != 1 {
		t.Fatalf("want one row, got %+v", rows)
	}
	in := rows[0].Input
	if !in.HasContinuousGlass || in.ContinuousGlass != 30*time.Millisecond || !in.HasContinuous || in.HasDiscreteGlass {
		t.Fatalf("presented input = %+v, want 30ms continuous glass latency", in)
	}

	at = time.Now().Add(-5 * time.Millisecond)
	// The root has no press target, so the discrete input's effect is
	// spelled out.
	sample := w.metricInputBegin(true, at)
	w.markDirty()
	w.metricInputEnd(sample)
	handler.Frame(platform.FrameInfo{Signal: time.Now()})
	handler.Presented(platform.PresentationFeedback{FrameID: dev.lastAcquiredID(), Discarded: true})
	rows = rec.Drain()
	if len(rows) != 1 || !rows[0].NoFeedback {
		t.Fatalf("want one discarded row, got %+v", rows)
	}
	in = rows[0].Input
	if !in.HasDiscrete || in.HasDiscreteGlass || in.HasContinuousGlass {
		t.Fatalf("discarded input = %+v, want handoff latency without glass", in)
	}
}

func TestInputLatencyCSV(t *testing.T) {
	for _, c := range []struct {
		in   inputMetrics
		want string
	}{
		{inputMetrics{}, ",,,,,0,,0"},
		{inputMetrics{
			Continuous: 3 * time.Millisecond, HasContinuous: true,
			DiscreteGlass: 41500 * time.Microsecond, HasDiscreteGlass: true,
			Discrete: 12 * time.Millisecond, HasDiscrete: true,
			Wait: 250 * time.Microsecond, HasWait: true,
			Events: 3, Fallbacks: 1,
		}, ",3.000,12.000,,41.500,3,0.250,1"},
	} {
		if got := string(appendInputMetrics(nil, &c.in)); got != c.want {
			t.Errorf("appendInputMetrics(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}
