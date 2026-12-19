package ui

import (
	"fmt"
	"strconv"
	"testing"
)

func BenchmarkTablePinnedScroll(b *testing.B) {
	items := make([]string, 10000)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}
	model := Slice(items, func(s string) string { return s })
	cols := make([]*TableColumn[string], 12)
	for i := range cols {
		id := fmt.Sprintf("c%d", i)
		col := TextCol(id, id, func(s string) string { return s }).Width(100)
		switch i {
		case 0:
			col.Pin(ColumnPinStart)
		case len(cols) - 1:
			col.Pin(ColumnPinEnd)
		}
		cols[i] = col
	}
	for _, axis := range []string{"Vertical", "Horizontal"} {
		b.Run(axis, func(b *testing.B) {
			view := newView(func(*Cx) Element {
				return Table("items", model, cols...).RowHeight(32).SizeFull()
			})
			b.ReportAllocs()
			h := NewHeadless(view, HeadlessOptions{Width: 640, Height: 360})
			defer h.Close()
			b.ResetTimer()
			for b.Loop() {
				h.do(func() {
					if axis == "Vertical" {
						st := h.w.state("items/rows")
						next := st.scroll.Y + 32
						if next > h.w.presented.byID.get("items/rows").scrollMax.Y {
							next = 0
						}
						st.setScrollY(next)
					} else {
						st := h.w.state("items")
						tbl := h.w.presented.byID.get("items")
						next := st.scroll.X + 40
						if next > tbl.scrollMax.X {
							next = 0
						}
						st.setScrollX(next)
					}
					h.w.markDirty()
					h.w.produceFrame(true)
				})
			}
		})
	}
}
