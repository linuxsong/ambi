package ui

import (
	"runtime"
	"testing"
)

// Start visible so a folded frame follows a real row measurement.
func BenchmarkEditorToolbarDemand(b *testing.B) {
	for _, mode := range []string{"visible", "folded", "toggle"} {
		b.Run(mode, func(b *testing.B) {
			width, calls := float32(320), 0
			decorate := func(string) []Decoration { calls++; return nil }
			root := newView(func(*Cx) Element {
				field := Editor("ed", "a line of text").Rows(1).MaxRows(3).Width(180).Decorations(decorate)
				return Toolbar("tb").Width(width).MinWidth(width).MaxWidth(width).Child(
					ToolbarItem(Div().Width(180).Child(field)).Overflow(MenuItem{ID: "m", Title: "More"}))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 200, ManualClock: true})
			defer h.Close()
			h.do(func() { calls = 0 })
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for i := range b.N {
				h.do(func() {
					width = 320
					if mode == "folded" || mode == "toggle" && i%2 == 0 {
						width = 80
					}
					h.w.invalidate(root)
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			b.ReportMetric(float64(calls)/float64(b.N), "callbacks/op")
			if errs := h.Errors(); len(errs) > 0 {
				b.Fatal(errs)
			}
		})
	}
}
