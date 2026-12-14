package ui

import (
	"strconv"
	"testing"
)

// benchmarkCollectionFrames gives Table and GridView the same model, viewport
// and frame triggers. FirstVisible measures mounting the collection in an open
// window, with the empty frame between iterations outside the timer.
func benchmarkCollectionFrames(b *testing.B, scrollID string, render func(ListModel[string], int, func(*Cx, int)) Element) {
	items := make([]string, 10000)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}
	model := Slice(items, func(s string) string { return s })
	opts := HeadlessOptions{Width: 480, Height: 320}
	for _, load := range []string{"FirstVisible", "Scroll", "Selection"} {
		b.Run(load, func(b *testing.B) {
			selected := -1
			mounted := load != "FirstVisible"
			view := newView(func(*Cx) Element {
				if !mounted {
					return Div()
				}
				return render(model, selected, func(_ *Cx, i int) { selected = i })
			})
			b.ReportAllocs()
			h := NewHeadless(view, opts)
			defer h.Close()
			if load == "FirstVisible" {
				mount := func(show bool) {
					h.do(func() {
						mounted = show
						h.w.invalidate(view)
						h.w.produceFrame(true)
					})
				}
				b.ResetTimer()
				for range b.N {
					mount(true)
					b.StopTimer()
					mount(false)
					b.StartTimer()
				}
				return
			}
			for b.Loop() {
				h.do(func() {
					if load == "Scroll" {
						st := h.w.state(scrollID)
						next := st.scroll.Y + 48
						if next > h.w.presented.byID.get(scrollID).scrollMax.Y {
							next = 0
						}
						st.setScrollY(next)
						h.w.markDirty()
					} else {
						selected = (selected + 1) % 2
						h.w.invalidate(view)
					}
					h.w.produceFrame(true)
				})
			}
		})
	}
}

func BenchmarkTableCollectionFrames(b *testing.B) {
	benchmarkCollectionFrames(b, "items/rows", func(model ListModel[string], selected int, choose func(*Cx, int)) Element {
		return Table("items", model, TextCol("value", "Value", func(s string) string { return s })).
			RowHeight(48).SizeFull().Selected(selected).OnSelect(choose)
	})
}
