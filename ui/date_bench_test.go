package ui

import (
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"
)

// BenchmarkDateControls measures date-control frames in a deterministic
// headless window. Discrete interaction includes event dispatch and the
// frame that presents its result.
func BenchmarkDateControls(b *testing.B) {
	date := DateOf(2026, time.January, 16)
	v := newView(func(*Cx) Element { return Calendar("dates", date) })
	options := HeadlessOptions{Width: 550, Height: 470, ManualClock: true}
	b.Run("CalendarRebuild", func(b *testing.B) {
		h := NewHeadless(v, options)
		defer h.Close()
		benchmarkDateFrames(b, func(int) {
			h.do(func() {
				h.w.invalidate(v)
				h.w.produceFrame(true)
			})
		})
	})
	b.Run("CalendarFlipMonth", func(b *testing.B) {
		h := NewHeadless(v, options)
		defer h.Close()
		focusCalendarDay(h)
		keys := [...]string{"pagedown", "pageup"}
		benchmarkDateFrames(b, func(i int) {
			if err := h.Press(keys[i%len(keys)]); err != nil {
				b.Fatal(err)
			}
		})
	})
	b.Run("SegmentTyping", func(b *testing.B) {
		value := date
		v := newView(func(*Cx) Element {
			return DateField("date", value).OnChange(func(_ *Cx, next Date) { value = next })
		})
		h := NewHeadless(v, options)
		defer h.Close()
		h.Focus("date/year")
		digits := [...]string{"2", "0", "2", "6", "2", "0", "2", "7"}
		benchmarkDateFrames(b, func(i int) { h.Type(digits[i%len(digits)]) })
	})
	for _, editing := range []bool{false, true} {
		name := "Form50Rebuild"
		if editing {
			name = "Form50SingleEdit"
		}
		b.Run(name, func(b *testing.B) {
			var values [50]Date
			for i := range values {
				values[i] = date.AddDays(i)
			}
			v := newView(func(*Cx) Element {
				form := Div().ID("form").Column().SizeFull().Gap(4).OverflowYScroll()
				for i, value := range values {
					form.Child(DateField("date-"+strconv.Itoa(i), value).
						OnChange(func(_ *Cx, next Date) { values[i] = next }))
				}
				return form
			})
			h := NewHeadless(v, options)
			defer h.Close()
			if h.Find("form/date-0") == nil || h.Find("form/date-49") == nil {
				b.Fatalf("date form did not build all fields: %v", h.Errors())
			}
			if editing {
				h.Focus("form/date-0/day")
				if err := h.Press("up"); err != nil || values[0] != date.AddDays(1) {
					b.Fatalf("date field did not change: %v, %v", values[0], err)
				}
				benchmarkDateFrames(b, func(i int) {
					if err := h.Press([...]string{"up", "down"}[i%2]); err != nil {
						b.Fatal(err)
					}
				})
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				return
			}
			benchmarkDateFrames(b, func(int) {
				h.do(func() {
					h.w.invalidate(v)
					h.w.produceFrame(true)
				})
			})
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
		})
	}
	b.Run("PopupOpenClose", func(b *testing.B) {
		v := newView(func(*Cx) Element { return DateField("date", date) })
		h := NewHeadless(v, options)
		defer h.Close()
		h.Focus("date/month")
		keys := [...]string{"alt-down", "escape"}
		benchmarkDateFrames(b, func(i int) {
			if err := h.Press(keys[i%len(keys)]); err != nil {
				b.Fatal(err)
			}
		})
	})
}

// BenchmarkRangeCalendarFlip measures dual-month RangeCalendar page flips,
// range hover previews, and DateRangeField popup toggles in headless mode.
func BenchmarkRangeCalendarFlip(b *testing.B) {
	start := DateOf(2026, time.January, 12)
	val := DateRangeOf(start, start.AddDays(5))
	options := HeadlessOptions{Width: 720, Height: 480, ManualClock: true}

	b.Run("DualMonthFlip", func(b *testing.B) {
		flips := 0
		v := newView(func(*Cx) Element {
			return RangeCalendar("rc", val).Months(2).PageByVisible(true).
				OnVisibleMonthChange(func(*Cx, Date) { flips++ })
		})
		h := NewHeadless(v, options)
		defer h.Close()
		focusRangeCalendarDay(h, "rc/")
		keys := [...]string{"pagedown", "pageup"}
		benchmarkDateFrames(b, func(i int) {
			if err := h.Press(keys[i%len(keys)]); err != nil {
				b.Fatal(err)
			}
		})
		if flips != b.N {
			b.Fatalf("expected %d month flips during DualMonthFlip, got %d", b.N, flips)
		}
	})

	b.Run("DualMonthRebuild", func(b *testing.B) {
		v := newView(func(*Cx) Element { return RangeCalendar("rc", val).Months(2) })
		h := NewHeadless(v, options)
		defer h.Close()
		benchmarkDateFrames(b, func(int) {
			h.do(func() {
				h.w.invalidate(v)
				h.w.produceFrame(true)
			})
		})
	})

	b.Run("HoverPreview", func(b *testing.B) {
		v := newView(func(*Cx) Element { return RangeCalendar("rc", DateRange{}).Months(2) })
		h := NewHeadless(v, options)
		defer h.Close()
		if err := h.Click("rc/grid/2026-01-12"); err != nil {
			b.Fatal(err)
		}
		targets := [...]string{"rc/grid/2026-01-20", "rc/grid-1/2026-02-14"}
		benchmarkDateFrames(b, func(i int) {
			if err := h.Hover(targets[i%len(targets)]); err != nil {
				b.Fatal(err)
			}
		})
	})

	b.Run("DateRangeFieldPopup", func(b *testing.B) {
		p1 := DateRangeOf(start, start.AddDays(6))
		v := newView(func(*Cx) Element {
			return DateRangeField("dr", val).Presets(DateRangePreset{Label: "Week", Range: p1})
		})
		h := NewHeadless(v, options)
		defer h.Close()
		h.Focus("dr/start/month")
		keys := [...]string{"alt-down", "escape"}
		benchmarkDateFrames(b, func(i int) {
			if err := h.Press(keys[i%len(keys)]); err != nil {
				b.Fatal(err)
			}
		})
	})
}

func benchmarkDateFrames(b *testing.B, run func(int)) {
	samples := make([]time.Duration, b.N)
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := range samples {
		start := time.Now()
		run(i)
		samples[i] = time.Since(start)
	}
	b.StopTimer()
	slices.Sort(samples)
	for _, metric := range []struct {
		percent int
		unit    string
	}{
		{50, "p50-ns/op"},
		{95, "p95-ns/op"},
		{99, "p99-ns/op"},
	} {
		index := (metric.percent*len(samples)+99)/100 - 1
		b.ReportMetric(float64(samples[index].Nanoseconds()), metric.unit)
	}
}
