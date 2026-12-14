package ui

import (
	"fmt"
	"testing"
)

type keySelectorBenchmarkTree struct {
	Observed
	selected *Value[SelectedKey[int]]
	selector *KeySelector[int]
	rows     []Element
}

type keySelectorBenchmarkRow struct {
	ComponentBase
	index    int
	selector *KeySelector[int]
}

func (r *keySelectorBenchmarkRow) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.selector.IsSelected(cx, r.index))
}

func newKeySelectorBenchmarkTree(count int) *keySelectorBenchmarkTree {
	tree := &keySelectorBenchmarkTree{
		selected: new(Value[SelectedKey[int]]),
		rows:     make([]Element, count),
	}
	initKey, err := NewSelectedKey(0)
	if err != nil {
		panic(err)
	}
	tree.selected.Set(initKey)
	tree.selector = NewKeySelector(tree.selected)
	for i := range tree.rows {
		tree.rows[i] = &keySelectorBenchmarkRow{index: i, selector: tree.selector}
	}
	return tree
}

func (v *keySelectorBenchmarkTree) Render(*Cx) Element {
	col := observableColumn()
	for _, row := range v.rows {
		col.Child(row)
	}
	return observableTreeElement(col, false)
}

func BenchmarkLargeTreeKeySelector(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		b.Run(fmt.Sprintf("RowViews/%d", count), func(b *testing.B) {
			benchmarkLargeTreeSelectRowViews(b, count)
		})
		b.Run(fmt.Sprintf("RowValue/%d", count), func(b *testing.B) {
			benchmarkLargeTreeSelectRowValue(b, count)
		})
		b.Run(fmt.Sprintf("Derived/%d", count), func(b *testing.B) {
			tree := newDerivedBenchmarkSelectionTree(count)
			benchmarkLargeTreeSelection(b, count, tree, func(_ *windowRuntime, _, next int) {
				tree.selected.Set(next)
			})
		})
		b.Run(fmt.Sprintf("KeySelector/%d", count), func(b *testing.B) {
			tree := newKeySelectorBenchmarkTree(count)
			benchmarkLargeTreeSelection(b, count, tree, func(_ *windowRuntime, _, next int) {
				sel, err := NewSelectedKey(next)
				if err != nil {
					b.Fatal(err)
				}
				tree.selected.Set(sel)
			})
		})
	}
}

func BenchmarkKeySelectorMixed(b *testing.B) {
	for _, active := range []bool{false, true} {
		name := "OrdinaryOnly"
		if active {
			name = "WithSelector"
		}
		b.Run(name, func(b *testing.B) {
			var selected Value[int]
			var anchorKey Value[SelectedKey[int]]
			if active {
				initKey, err := NewSelectedKey(0)
				if err != nil {
					b.Fatal(err)
				}
				anchorKey.Set(initKey)
			}
			s := NewKeySelector(&anchorKey)
			anchor := newView(func(cx *Cx) Element {
				shown := true
				if active {
					shown = s.IsSelected(cx, 0)
				}
				return Text(fmt.Sprint(shown))
			})
			root := newView(func(*Cx) Element {
				col := observableColumn()
				col.Child(Embed(anchor))
				for i := range selectBenchmarkRows {
					col.Child(&selectionBenchmarkValueRow{index: i, selected: &selected})
				}
				return observableTreeElement(col, false)
			})
			benchmarkLargeTreeSelection(b, selectBenchmarkRows, root, func(_ *windowRuntime, _, next int) {
				selected.Set(next)
			})
		})
	}
}
