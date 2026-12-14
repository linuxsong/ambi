package ui

import (
	"testing"
	"time"
)

// BenchmarkListSmooth3000 samples an active program request, with a 10 ms
// cross-row step matching the wheel benchmark's displacement. A 1 ms
// step usually stays inside one row. Start and reset frames are unmeasured.
func BenchmarkListSmooth3000(b *testing.B) {
	listScrollBenchModes(b, func(b *testing.B, variable, notify bool) {
		b.Run("Sample", func(b *testing.B) { benchmarkSmoothList(b, variable, notify, time.Millisecond) })
		b.Run("CrossRow", func(b *testing.B) { benchmarkSmoothList(b, variable, notify, scrollBenchCrossRowStep) })
	})
}

const (
	scrollBenchCrossRowStep = 10 * time.Millisecond
	scrollBenchDuration     = 400 * time.Millisecond
)

func benchmarkSmoothList(b *testing.B, variable, notify bool, step time.Duration) {
	view := listScrollBenchView(variable, notify)
	target := float32(scrollBenchWheelStep) * float32(scrollBenchDuration/scrollBenchCrossRowStep)
	benchmarkSmoothFrames(b, view, scrollBenchID, step, func(cx *Cx) {
		cx.ScrollTo(scrollBenchID, target, ScrollOptions{Smooth: true})
	})
}

func benchmarkSmoothFrames(b *testing.B, view View, id string, step time.Duration, start func(*Cx)) {
	h := NewHeadless(view, HeadlessOptions{Width: 400, Height: 304, ManualClock: true})
	defer h.Close()
	h.Run(func(app *App) {
		theme := LightTheme()
		theme.DurationFast, theme.DurationSlow = scrollBenchDuration, scrollBenchDuration
		theme.EasingStandard = Linear
		app.SetTheme(theme)
	})
	produced := 0
	h.do(func() {
		w := h.w
		cx := &Cx{w: w, view: view}
		b.ReportAllocs()
		b.ResetTimer()
		b.StopTimer()
		for done := 0; done < b.N; {
			cx.ScrollTo(id, 0, ScrollOptions{})
			w.produceFrame(true)
			start(cx)
			w.produceFrame(true)
			frames := min(32, b.N-done)
			for range frames {
				*h.app.clock = h.app.clock.Add(step)
				w.stepAnimation()
				prior := w.presented.byID.get(id).scroll.Y
				b.StartTimer()
				w.produceFrame(true)
				b.StopTimer()
				if w.presented.byID.get(id).scroll.Y > prior {
					produced++
				}
			}
			done += frames
		}
	})
	if produced != b.N {
		b.Fatalf("expected %d moving frames, got %d", b.N, produced)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkListSmoothCorrection3000 times the correction after the first
// measurement of a distant, estimated-height target. A fresh list makes
// each repetition encounter the same unseen rows.
func BenchmarkListSmoothCorrection3000(b *testing.B) {
	items := intKeys(3000)
	b.ReportAllocs()
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		view := newView(func(*Cx) Element {
			list := List("list", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
				height := float32(20)
				if item.id == 499 {
					height = 150
				}
				return Div().Height(height)
			}).ColumnReverse().PaddingTop(6).PaddingBottom(10).Border(1, red).EstimatedRowHeight(20).Height(100)
			return Div().ID("root").Column().Child(list)
		})
		h := NewHeadless(view, HeadlessOptions{Width: 400, Height: 304, ManualClock: true})
		corrected := false
		h.do(func() {
			w := h.w
			(&Cx{w: w, view: view}).ScrollToIndex(scrollBenchID, 499, ScrollOptions{Smooth: true})
			w.produceFrame(true)
			initial, ok := w.scrollMotions[scrollBenchID]
			if !ok || !initial.started {
				return
			}
			*h.app.clock = initial.segment.start.Add(initial.segment.duration)
			w.stepAnimation()
			w.produceFrame(true)
			if motion, ok := w.scrollMotions[scrollBenchID]; !ok || motion.segment.start != *h.app.clock {
				return
			}
			*h.app.clock = h.app.clock.Add(10 * time.Millisecond)
			w.stepAnimation()
			before := w.presented.byID.get(scrollBenchID).scroll.Y
			b.StartTimer()
			w.produceFrame(true)
			b.StopTimer()
			corrected = w.presented.byID.get(scrollBenchID).scroll.Y != before
		})
		errs := h.Errors()
		h.Close()
		if len(errs) != 0 || !corrected {
			b.Fatalf("estimated target produced no frame of correction: %v", errs)
		}
	}
}
