package ui

import "testing"

func BenchmarkGridViewFrames(b *testing.B) {
	benchmarkCollectionFrames(b, "items", func(model ListModel[string], selected int, choose func(*Cx, int)) Element {
		return GridView("items", model, func(_ *Cx, s string, _ int) Element { return Text(s) }).
			CellSize(80, 48).SizeFull().Selected(selected).OnSelect(choose)
	})
}

// BenchmarkGridViewScrollMotion measures moving and fading frames in the
// same 10,000-cell grid, excluding animation setup and clock advancement.
func BenchmarkGridViewScrollMotion(b *testing.B) {
	items := intKeys(10000)
	view := newView(func(*Cx) Element {
		return GridView("items", Slice(items, rowKey), func(_ *Cx, item rowItem, _ int) Element {
			return Text(rowKey(item))
		}).CellSize(80, 48).SizeFull()
	})
	b.Run("SmoothScrollToIndex", func(b *testing.B) {
		benchmarkSmoothFrames(b, view, "items", scrollBenchCrossRowStep, func(cx *Cx) {
			cx.ScrollToIndex("items", 250, ScrollOptions{Smooth: true})
		})
	})
	b.Run("ScrollbarFade", func(b *testing.B) {
		benchmarkScrollbarTransientFrame(b, view, true)
	})
}
