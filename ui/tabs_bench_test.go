package ui

import (
	"fmt"
	"testing"
)

func BenchmarkTabsVerticalOverflow(b *testing.B) {
	selected := "t0"
	keys := make([]string, 40)
	titles := make([]string, 40)
	for i := range keys {
		keys[i] = fmt.Sprintf("t%d", i)
		titles[i] = fmt.Sprintf("Panel %d", i)
	}
	v := newView(func(*Cx) Element {
		bar := Tabs("tabs", selected).Vertical().Overflow(TabOverflowMenu).Width(180).Height(320).
			OnSelect(func(_ *Cx, key string) { selected = key })
		for i := range keys {
			tab := Tab(keys[i], titles[i])
			if i < 2 {
				tab.Pinned(true)
			}
			bar.Add(tab)
		}
		return Div().ID("root").Child(bar)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, ManualClock: true})
	defer h.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		selected = keys[i%len(keys)]
		h.do(func() { h.w.invalidate(v) })
		h.Advance(0)
	}
}
