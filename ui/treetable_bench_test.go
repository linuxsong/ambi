package ui

import (
	"fmt"
	"strconv"
	"testing"
)

func BenchmarkTreeTable10kScroll(b *testing.B) {
	const count = 10000
	children := make([]*ttItem, count-1)
	for i := range children {
		children[i] = &ttItem{
			key:  fmt.Sprintf("r%d", i),
			name: fmt.Sprintf("node-%d", i),
			kind: "File",
			size: i * 3,
		}
	}
	roots := []*ttItem{{
		key: "root", name: "root", kind: "Folder", branch: true, children: children,
	}}
	model := TreeOf(roots, func(i *ttItem) string { return i.key }, func(i *ttItem) []*ttItem { return i.children })
	cols := []*TableColumn[*ttItem]{
		TextCol("name", "Name", func(i *ttItem) string { return i.name }).Width(160).Pin(ColumnPinStart),
		TextCol("kind", "Kind", func(i *ttItem) string { return i.kind }).Width(90),
		TextCol("size", "Size", func(i *ttItem) string { return strconv.Itoa(i.size) }).Width(90),
		TextCol("c3", "Col 3", func(i *ttItem) string { return i.kind }).Width(110),
		TextCol("c4", "Col 4", func(i *ttItem) string { return i.name }).Width(120),
		TextCol("c5", "Col 5", func(i *ttItem) string { return strconv.Itoa(i.size + 1) }).Width(110),
		TextCol("c6", "Col 6", func(i *ttItem) string { return "meta" }).Width(110),
		TextCol("end", "Actions", func(i *ttItem) string { return "Open" }).Width(90).Pin(ColumnPinEnd),
	}
	for _, axis := range []string{"Vertical", "Horizontal"} {
		b.Run(axis, func(b *testing.B) {
			view := newView(func(*Cx) Element {
				return TreeTable("tt", model, cols...).
					RowHeight(28).SizeFull().
					Expanded(func(string) bool { return true })
			})
			b.ReportAllocs()
			h := NewHeadless(view, HeadlessOptions{Width: 520, Height: 360})
			defer h.Close()
			for b.Loop() {
				h.do(func() {
					if axis == "Vertical" {
						st := h.w.state("tt/rows")
						next := st.scroll.Y + 56
						if maxY := h.w.presented.byID.get("tt/rows").scrollMax.Y; next > maxY {
							next = 0
						}
						st.setScrollY(next)
					} else {
						st := h.w.state("tt")
						next := st.scroll.X + 48
						if maxX := h.w.presented.byID.get("tt").scrollMax.X; next > maxX {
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
