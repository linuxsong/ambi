package ui

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// BenchmarkListWheel3000AutoHide uses the same wheel workload with the
// effective desktop policy enabled.
func BenchmarkListWheel3000AutoHide(b *testing.B) {
	benchmarkListWheel3000(b, func(h *Headless) {
		h.do(func() { h.app.setScrollbarPreference(platform.ScrollbarAutoHide) })
	})
}

func BenchmarkScrollbarTransientFrame(b *testing.B) {
	b.Run("Deadline", func(b *testing.B) { benchmarkScrollbarTransientFrame(b, listScrollBenchView(false, false), false) })
	b.Run("Fade", func(b *testing.B) { benchmarkScrollbarTransientFrame(b, listScrollBenchView(false, false), true) })
}

func benchmarkScrollbarTransientFrame(b *testing.B, view View, midFade bool) {
	h := NewHeadless(view, HeadlessOptions{Width: 400, Height: 304, ManualClock: true})
	defer h.Close()
	var failure string
	h.do(func() {
		a, w := h.app, h.w
		b.ReportAllocs()
		b.ResetTimer()
		b.StopTimer()
		for range b.N {
			a.setScrollbarPreference(platform.ScrollbarAlways)
			w.produceFrame(true)
			a.setScrollbarPreference(platform.ScrollbarAutoHide)
			w.produceFrame(true)
			*a.clock = a.clock.Add(scrollbarIdle - time.Millisecond)
			a.runTimers()
			if w.needsFrame {
				failure = "scrollbar requested a frame before its deadline"
				return
			}
			*a.clock = a.clock.Add(time.Millisecond)
			a.runTimers()
			if midFade {
				w.produceFrame(true)
				*a.clock = a.clock.Add(a.theme.durationSlow() / 2)
				w.stepAnimation()
			}
			if !w.needsFrame {
				failure = "scrollbar did not request the measured frame"
				return
			}
			prior := w.presented
			b.StartTimer()
			w.produceFrame(true)
			b.StopTimer()
			if w.presented == prior || !w.presented.repainted {
				failure = "scrollbar did not produce a repaint"
				return
			}
		}
	})
	if failure != "" {
		b.Fatal(failure)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

func BenchmarkScrollbarFlashRepaint(b *testing.B) {
	h := NewHeadless(listScrollBenchView(false, false), HeadlessOptions{Width: 400, Height: 304, ManualClock: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	var failure string
	h.do(func() {
		a, w := h.app, h.w
		a.setScrollbarPreference(platform.ScrollbarAutoHide)
		w.produceFrame(true)
		cx := &Cx{w: w}
		b.ReportAllocs()
		b.ResetTimer()
		b.StopTimer()
		for range b.N {
			*a.clock = a.clock.Add(scrollbarIdle)
			a.runTimers()
			w.produceFrame(true)
			prior := w.presented
			cx.FlashScrollbars("root/list")
			b.StartTimer()
			w.produceFrame(true)
			b.StopTimer()
			if w.presented == prior || !w.presented.repainted || w.presented.scrollbars.axes["root/list"].vertical.opacity != 1 {
				failure = "flash did not show the scrollbar in a repaint"
				return
			}
		}
	})
	if failure != "" {
		b.Fatal(failure)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}
