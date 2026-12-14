package ui

import (
	"fmt"
	"runtime"
	"testing"
)

type derivedBenchmarkLabelTree struct {
	Observed
	count int
	tick  Value[int]
	label *Derived[string]
}

func newDerivedBenchmarkLabelTree(count int, cutoff bool) *derivedBenchmarkLabelTree {
	tree := &derivedBenchmarkLabelTree{count: count}
	tree.label = Derive(func(at ReadContext) string {
		tick := tree.tick.Get(at)
		if cutoff {
			tick /= 10
		}
		return fmt.Sprint("tick ", tick)
	})
	return tree
}

func (v *derivedBenchmarkLabelTree) Render(*Cx) Element {
	col := observableColumn()
	for i := range v.count {
		row := &derivedBenchmarkLabelRow{index: i}
		if i == 5 {
			row.label = v.label
		}
		col.Child(row)
	}
	return observableTreeElement(col, false)
}

type derivedBenchmarkLabelRow struct {
	ComponentBase
	index int
	label *Derived[string]
}

func (r *derivedBenchmarkLabelRow) Build(cx *Cx) Element {
	if r.label == nil {
		return observableRow(r.index, 0, nil)
	}
	return Div().ID(fmt.Sprint("r", r.index)).Row().Gap(8).
		Child(Text(r.label.Get(cx)).Grow(1)).Child(Text(fmt.Sprint(r.index * 7)))
}

func BenchmarkLargeTreeLabelDerived(b *testing.B) {
	benchmarkDerivedLabel(b, false)
}

func BenchmarkLargeTreeLabelDerivedCutoff(b *testing.B) {
	benchmarkDerivedLabel(b, true)
}

func benchmarkDerivedLabel(b *testing.B, cutoff bool) {
	tree := newDerivedBenchmarkLabelTree(3000, cutoff)
	h := NewHeadless(tree, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	var first *frame
	var firstPass uint64
	h.do(func() { first, firstPass = h.w.presented, h.w.passSeq })
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		h.do(func() {
			tick := i + 1
			if cutoff {
				tick = 1 + i%9
			}
			tree.tick.Set(tick)
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	h.do(func() {
		tick := b.N
		if cutoff {
			tick = 0
			if h.w.presented != first || h.w.passSeq != firstPass {
				b.Error("cutoff built or presented a frame")
			}
		}
		if got, want := h.w.presented.byID.get("col/r5").children[0].text, fmt.Sprint("tick ", tick); got != want {
			b.Errorf("fifth row displays %q, want %q", got, want)
		}
	})
}

type derivedBenchmarkSelectionTree struct {
	Observed
	selected Value[int]
	rows     []*derivedBenchmarkSelectionRow
}

func newDerivedBenchmarkSelectionTree(count int) *derivedBenchmarkSelectionTree {
	v := &derivedBenchmarkSelectionTree{rows: make([]*derivedBenchmarkSelectionRow, count)}
	for i := range v.rows {
		selected := Derive(func(at ReadContext) bool { return v.selected.Get(at) == i })
		v.rows[i] = &derivedBenchmarkSelectionRow{index: i, selected: selected}
	}
	return v
}

func (v *derivedBenchmarkSelectionTree) Render(*Cx) Element {
	col := observableColumn()
	for _, row := range v.rows {
		col.Child(row)
	}
	return observableTreeElement(col, false)
}

type derivedBenchmarkSelectionRow struct {
	ComponentBase
	index    int
	selected *Derived[bool]
}

func (r *derivedBenchmarkSelectionRow) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.selected.Get(cx))
}

func BenchmarkLargeTreeSelectDerived(b *testing.B) {
	tree := newDerivedBenchmarkSelectionTree(selectBenchmarkRows)
	benchmarkLargeTreeSelection(b, selectBenchmarkRows, tree, func(_ *windowRuntime, _, next int) {
		tree.selected.Set(next)
	})
}

func BenchmarkDerivedChain(b *testing.B) {
	const depth = 10
	var input Value[int]
	var output ReadSource[int] = &input
	calls := 0
	for range depth {
		previous := output
		output = Derive(func(at ReadContext) int {
			calls++
			return previous.Get(at) + 1
		})
	}
	benchmarkDerivedGraph(b, &input, output, &calls, depth, func(x int) int { return x + depth })
}

func BenchmarkDerivedDiamond(b *testing.B) {
	var input Value[int]
	calls := 0
	shared := Derive(func(at ReadContext) int {
		calls++
		return input.Get(at) + 1
	})
	left := Derive(func(at ReadContext) int {
		calls++
		return shared.Get(at) + 2
	})
	right := Derive(func(at ReadContext) int {
		calls++
		return shared.Get(at) + 3
	})
	output := Derive(func(at ReadContext) int {
		calls++
		return left.Get(at) + right.Get(at)
	})
	benchmarkDerivedGraph(b, &input, output, &calls, 4, func(x int) int { return 2*x + 7 })
}

func benchmarkDerivedGraph(b *testing.B, input *Value[int], output ReadSource[int], calls *int, nodes int, want func(int) int) {
	var displayed int
	root := newView(func(cx *Cx) Element {
		displayed = output.Get(cx)
		return Div()
	})
	h := NewHeadless(root, HeadlessOptions{})
	defer h.Close()
	b.ReportAllocs()
	h.do(func() {
		// Warm the full graph so both read buffers and the pending queue
		// have been used before measuring stable dependencies.
		for i := 1; i <= 4; i++ {
			input.Set(i)
			h.w.stabilizeDerived()
		}
		before := *calls
		b.ResetTimer()
		for i := range b.N {
			input.Set(i + 5)
			h.w.stabilizeDerived()
		}
		b.StopTimer()
		if got := *calls - before; got != b.N*nodes {
			b.Errorf("computed %d derived nodes, want %d", got, b.N*nodes)
		}
		h.w.produceFrame(true)
		if expected := want(b.N + 4); displayed != expected {
			b.Errorf("displayed %d, want %d", displayed, expected)
		}
	})
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkDerivedLiveHeap varies only the graph behind one fixed view.
// Run each case in its own process when comparing live heaps. Subtract
// NoDerived from NoEdges for a Derived and its window subscription, and
// NoEdges from OneEdge (or OneEdge from TwoEdges) for a shared input edge.
func BenchmarkDerivedLiveHeap(b *testing.B) {
	for _, c := range []struct {
		name  string
		count int
		edges int
	}{
		{"NoDerived", 0, 0},
		{"NoEdges", 3000, 0},
		{"OneEdge", 3000, 1},
		{"TwoEdges", 3000, 2},
	} {
		b.Run(c.name, func(b *testing.B) {
			heap := func() int64 {
				runtime.GC()
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				return int64(m.HeapAlloc)
			}
			before := heap()
			inputs := new([2]Value[bool])
			values := make([]*Derived[bool], c.count)
			for i := range values {
				values[i] = Derive(func(at ReadContext) bool {
					value := false
					for j := range c.edges {
						if inputs[j].Get(at) {
							value = !value
						}
					}
					return value
				})
			}
			root := newView(func(cx *Cx) Element {
				for _, value := range values {
					value.Get(cx)
				}
				return Div()
			})
			h := NewHeadless(root, HeadlessOptions{})
			defer h.Close()
			// Warm the read sets and pending queue before taking the heap
			// snapshot, keeping the same empty output in every case.
			h.do(func() {
				for range 2 {
					for j := range c.edges {
						inputs[j].Update(func(value *bool) { *value = !*value })
					}
					h.w.invalidate(root)
					h.w.produceFrame(true)
				}
			})
			b.ResetTimer()
			h.do(func() {
				for range b.N {
					for j := range c.edges {
						inputs[j].Update(func(value *bool) { *value = !*value })
					}
					h.w.stabilizeDerived()
				}
			})
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			b.ReportMetric(float64(heap()-before), "live-B")
			runtime.KeepAlive(h)
		})
	}
}
