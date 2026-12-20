package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestNextFrameTime(t *testing.T) {
	base := time.Unix(1000, 0)
	ms := func(n int) time.Time { return base.Add(time.Duration(n) * time.Millisecond) }
	const interval = 10 * time.Millisecond
	for _, tc := range []struct {
		name      string
		display   platform.FrameInfo
		last, now time.Time
		want      time.Time
	}{
		{"no prediction", platform.FrameInfo{}, time.Time{}, base, base},
		{"future target", platform.FrameInfo{Target: ms(7), Interval: interval}, time.Time{}, base, ms(7)},
		{"target now", platform.FrameInfo{Target: base, Interval: interval}, time.Time{}, base, base},
		{"late rounds up to the next refresh", platform.FrameInfo{Target: base, Interval: interval}, time.Time{}, ms(25), ms(30)},
		{"late across multiple intervals", platform.FrameInfo{Target: base, Interval: interval}, time.Time{}, ms(42), ms(50)},
		{"late on a refresh", platform.FrameInfo{Target: base, Interval: interval}, time.Time{}, ms(20), ms(20)},
		{"late without interval", platform.FrameInfo{Target: base}, time.Time{}, ms(25), ms(25)},
		{"target too far ahead", platform.FrameInfo{Target: ms(1001), Interval: interval}, time.Time{}, base, base},
		{"never before the last frame", platform.FrameInfo{}, ms(50), base, ms(50)},
		{"target before the last frame", platform.FrameInfo{Target: ms(5), Interval: interval}, ms(8), base, ms(8)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &windowRuntime{display: tc.display, frameTime: tc.last}
			if got := w.nextFrameTime(tc.now); !got.Equal(tc.want) {
				t.Errorf("nextFrameTime = %v, want %v", got.Sub(base), tc.want.Sub(base))
			}
		})
	}
}

// frameClockProbe builds a view that records every Cx.Now read while
// recording is on.
func frameClockProbe(opts HeadlessOptions) (*Headless, View, *[]time.Time, *bool) {
	var reads []time.Time
	recording := false
	v := newView(func(cx *Cx) Element {
		if recording {
			reads = append(reads, cx.Now(), cx.Now())
		}
		return Div().Size(100)
	})
	return NewHeadless(v, opts), v, &reads, &recording
}

func TestFrameClockUsesDisplayTarget(t *testing.T) {
	h, v, reads, recording := frameClockProbe(HeadlessOptions{})
	defer h.Close()
	h.do(func() {
		w := h.w
		*recording = true
		target := time.Now().Add(maxFrameLead / 2)
		frame := func(info platform.FrameInfo) {
			*reads = (*reads)[:0]
			w.invalidate(v)
			(*platformHandler)(w).Frame(info)
			if len(*reads) == 0 {
				t.Fatal("frame did not build the view")
			}
		}

		beforeWall := time.Now()
		frame(platform.FrameInfo{Target: target, Interval: 16 * time.Millisecond})
		for _, got := range *reads {
			if !got.Equal(target) {
				t.Fatalf("Cx.Now during the frame = %v, want the display target %v", got, target)
			}
		}
		if got := w.now(); got.Before(beforeWall) || !got.Before(target) {
			t.Errorf("Cx.Now outside the frame = %v, want wall clock between %v and future target %v", got, beforeWall, target)
		}

		// A frame without a prediction of its own reuses the last one.
		frame(platform.FrameInfo{})
		if got := (*reads)[0]; !got.Equal(target) {
			t.Errorf("Cx.Now of a frame without a prediction = %v, want %v", got, target)
		}
	})
}

func TestFrameClockWithoutPredictionIsCurrentTime(t *testing.T) {
	h, v, reads, recording := frameClockProbe(HeadlessOptions{})
	defer h.Close()
	h.do(func() {
		*recording = true
		before := time.Now()
		h.w.invalidate(v)
		(*platformHandler)(h.w).Frame(platform.FrameInfo{})
		after := time.Now()
		if len(*reads) != 2 || !(*reads)[0].Equal((*reads)[1]) {
			t.Fatalf("Cx.Now changed within one frame: %v", *reads)
		}
		if got := (*reads)[0]; got.Before(before) || got.After(after) {
			t.Errorf("Cx.Now = %v, want between %v and %v", got, before, after)
		}
	})
}

func TestManualClockOverridesDisplayTarget(t *testing.T) {
	h, v, reads, recording := frameClockProbe(HeadlessOptions{ManualClock: true})
	defer h.Close()
	h.do(func() {
		w := h.w
		*recording = true
		w.invalidate(v)
		(*platformHandler)(w).Frame(platform.FrameInfo{Target: w.app.clock.Add(time.Hour), Interval: time.Millisecond})
		if len(*reads) == 0 || !(*reads)[0].Equal(*w.app.clock) {
			t.Errorf("Cx.Now = %v, want the manual clock %v", *reads, *w.app.clock)
		}
		if got := w.now(); !got.Equal(*w.app.clock) {
			t.Errorf("Cx.Now after the frame = %v, want the manual clock %v", got, *w.app.clock)
		}
	})
}

func TestFrameClockRejectsNegativeAdvance(t *testing.T) {
	h, v, start := animatedHeadless(t)
	h.Advance(60 * time.Millisecond)
	runs := 0
	h.do(func() { h.app.after(0, func() { runs++ }) })
	h.Advance(-20 * time.Millisecond)
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "Advance") {
		t.Fatalf("negative Advance errors = %v", errs)
	}
	var now time.Time
	h.do(func() { now = (&Cx{w: h.w, view: v}).Now() })
	if !now.Equal(start.Add(60*time.Millisecond)) || runs != 0 {
		t.Fatalf("after rejected advance: elapsed %v, due callbacks %d", now.Sub(start), runs)
	}
	h.Advance(0)
	if runs != 1 || len(h.Errors()) != 1 {
		t.Fatalf("Advance(0): callbacks %d, errors %v", runs, h.Errors())
	}
}

func TestFrameClockResetPrediction(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{ManualClock: true})
	defer h.Close()
	h.do(func() {
		w := h.w
		start := w.app.now()
		at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
		step := func(ms int, info platform.FrameInfo, want int) {
			*w.app.clock = at(ms)
			w.markDirty()
			(*platformHandler)(w).Frame(info)
			if !w.frameTime.Equal(at(want)) {
				t.Errorf("at %d ms, info %+v: frame clock = %s, want %d ms", ms, info, w.frameTime.Sub(start), want)
			}
		}
		step(0, platform.FrameInfo{Target: at(10), Interval: 10 * time.Millisecond}, 10)
		step(5, platform.FrameInfo{ResetPrediction: true}, 10)
		step(17, platform.FrameInfo{}, 17)
		step(23, platform.FrameInfo{Interval: 5 * time.Millisecond}, 23)
		step(25, platform.FrameInfo{ResetPrediction: true, Target: at(28), Interval: 7 * time.Millisecond}, 28)
		step(30, platform.FrameInfo{}, 35)
	})
}
