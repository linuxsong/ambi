package ui

import (
	"fmt"
	"testing"
)

const selectBenchmarkRows = 3000

func BenchmarkLargeTreeSelectRowViews(b *testing.B) {
	benchmarkLargeTreeSelectRowViews(b, selectBenchmarkRows)
}

func BenchmarkLargeTreeSelectRowValue(b *testing.B) {
	benchmarkLargeTreeSelectRowValue(b, selectBenchmarkRows)
}

func BenchmarkLargeTreeSelect30000(b *testing.B) {
	b.Run("RowViews", func(b *testing.B) { benchmarkLargeTreeSelectRowViews(b, 30000) })
	b.Run("RowValue", func(b *testing.B) { benchmarkLargeTreeSelectRowValue(b, 30000) })
}

func benchmarkLargeTreeSelectRowViews(b *testing.B, count int) {
	selected := 0
	rows := make([]View, count)
	for i := range rows {
		rows[i] = newView(func(*Cx) Element { return selectionBenchmarkRow(i, i == selected) })
	}
	root := newView(func(*Cx) Element {
		col := observableColumn()
		for _, row := range rows {
			col.Child(Embed(row))
		}
		return observableTreeElement(col, false)
	})
	benchmarkLargeTreeSelection(b, count, root, func(w *windowRuntime, old, next int) {
		selected = next
		cx := Cx{w: w, view: root}
		cx.NotifyView(rows[old])
		cx.NotifyView(rows[next])
	})
}

func benchmarkLargeTreeSelectRowValue(b *testing.B, count int) {
	rows := make([]*selectionBenchmarkRowValue, count)
	for i := range rows {
		rows[i] = &selectionBenchmarkRowValue{index: i}
	}
	rows[0].selected.Set(true)
	root := newView(func(*Cx) Element {
		col := observableColumn()
		for _, row := range rows {
			col.Child(row)
		}
		return observableTreeElement(col, false)
	})
	benchmarkLargeTreeSelection(b, count, root, func(_ *windowRuntime, old, next int) {
		rows[old].selected.Set(false)
		rows[next].selected.Set(true)
	})
}

type selectionBenchmarkRowValue struct {
	ComponentBase
	index    int
	selected Value[bool]
}

func (r *selectionBenchmarkRowValue) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.selected.Get(cx))
}

func BenchmarkLargeTreeSelectValue(b *testing.B) {
	root := &selectionBenchmarkValueTree{}
	benchmarkLargeTreeSelection(b, selectBenchmarkRows, root, func(_ *windowRuntime, _, next int) {
		root.selected.Set(next)
	})
}

// Every component reads the same source; only two labels change per move.
type selectionBenchmarkValueTree struct {
	Observed
	selected Value[int]
}

func (v *selectionBenchmarkValueTree) Render(*Cx) Element {
	col := observableColumn()
	for i := range selectBenchmarkRows {
		col.Child(&selectionBenchmarkValueRow{index: i, selected: &v.selected})
	}
	return observableTreeElement(col, false)
}

type selectionBenchmarkValueRow struct {
	ComponentBase
	index    int
	selected *Value[int]
}

func (r *selectionBenchmarkValueRow) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.index == r.selected.Get(cx))
}

func selectionBenchmarkLabel(index int, selected bool) string {
	if selected {
		return fmt.Sprint("selected ", index)
	}
	return fmt.Sprint("row ", index)
}

func selectionBenchmarkRow(index int, selected bool) *DivElement {
	return Div().ID(fmt.Sprint("r", index)).Row().Gap(8).
		Child(Text(selectionBenchmarkLabel(index, selected)).Grow(1)).Child(Text(fmt.Sprint(index * 7)))
}

func benchmarkLargeTreeSelection(b *testing.B, count int, root View, move func(w *windowRuntime, old, next int)) {
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		h.do(func() {
			move(h.w, i%count, (i+1)%count)
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	var oldLabel, newLabel string
	old, next := (b.N-1)%count, b.N%count
	h.do(func() {
		if row := h.w.presented.byID.get(fmt.Sprint("col/r", old)); row != nil {
			oldLabel = row.children[0].text
		}
		if row := h.w.presented.byID.get(fmt.Sprint("col/r", next)); row != nil {
			newLabel = row.children[0].text
		}
	})
	if want := selectionBenchmarkLabel(old, false); oldLabel != want {
		b.Errorf("previous row %d displays %q, want %q", old, oldLabel, want)
	}
	if want := selectionBenchmarkLabel(next, true); newLabel != want {
		b.Errorf("selected row %d displays %q, want %q", next, newLabel, want)
	}
}
