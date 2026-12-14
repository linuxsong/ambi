package ui

import (
	"fmt"
	"testing"
)

func TestValueReadIndexBoundaries(t *testing.T) {
	for _, count := range []int{linearReadLimit, linearReadLimit + 1, 4096} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			w := &windowRuntime{app: &App{}}
			defer w.closeValues()
			at := &Cx{w: w, valuePhase: valueRender}
			key := valueReaderKey{phase: valueRender}
			values := make([]Value[int], count+1)
			read := func(n int) {
				for i := range n {
					values[i].Get(at)
				}
				for i := n - 1; i >= 0; i-- {
					values[i].Get(at)
				}
			}
			read(count)
			r := w.values.readers[key]
			idx := r.index
			if len(r.next) != count || (idx != nil) != (count > linearReadLimit) {
				t.Fatalf("got %d reads, indexed = %v", len(r.next), idx != nil)
			}
			if idx != nil {
				for i := range count {
					if j, ok := idx.sources[&values[i].source]; !ok || j != i {
						t.Fatalf("source %d indexed at %d, found = %v", i, j, ok)
					}
				}
			}
			w.commitValueReads()
			run := func() { read(count); w.commitValueReads() }
			run()
			if count == linearReadLimit {
				if got := testing.AllocsPerRun(100, run); got != 0 {
					t.Fatalf("warmed read set allocated %v times", got)
				}
			}
			read(count + 1)
			w.rollbackValueReads()
			if len(r.index.sources) != 0 || len(r.reads) != count || values[count].source.hasReaders() {
				t.Fatal("rollback retained tentative reads or replaced committed edges")
			}
			read(count + 1)
			w.beginValueReads(key)
			if len(r.index.sources) != 0 {
				t.Fatal("a second pass kept the previous index")
			}
			read(1)
			w.commitValueReads()
			if len(r.reads) != 1 || values[1].source.hasReaders() {
				t.Fatal("shrinking did not drop old edges")
			}
			run()
			if idx != nil && r.index != idx || len(r.reads) != count || len(r.index.sources) != 0 {
				t.Fatal("failed to reuse the index across commit, rollback and relayout")
			}
		})
	}
}

func TestDerivedReadIndexFailureUnion(t *testing.T) {
	const count = linearReadLimit + 1
	var inputs [count * 2]Value[int]
	var stage Value[int]
	d := Derive(func(at ReadContext) int {
		step := stage.Get(at)
		start := 0
		if step != 0 {
			start = count
		}
		sum := 0
		for i := range count {
			v := &inputs[start+i]
			sum += v.Get(at) + v.Get(at)
		}
		if step == 1 {
			panic("aborted read set")
		}
		return sum
	})
	h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(d.Get(cx))).ID("sum") }))
	noErrors(t, h)
	h.Run(func(*App) { stage.Set(1) })
	r := &d.node.reader
	if len(h.Errors()) == 0 || len(r.reads) != 2*count+1 || len(r.index.sources) != 0 {
		t.Fatalf("failed union has %d reads, errors %v", len(r.reads), h.Errors())
	}
	for i := range inputs {
		if valueSubscriberCount(&inputs[i].source) != 1 {
			t.Fatalf("failure lost or duplicated source %d", i)
		}
	}
	h.Run(func(*App) { stage.Set(2); inputs[count].Set(4) })
	assertDerivedText(t, h.w, "sum", "8")
	if len(r.reads) != count+1 || inputs[0].source.hasReaders() {
		t.Fatal("recovery kept obsolete dependencies")
	}
}

func TestKeySelectorUnboundReadIndex(t *testing.T) {
	for _, count := range []int{linearReadLimit, linearReadLimit + 1, 1024} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			var input Value[SelectedKey[int]]
			selector := NewKeySelector(&input)
			d := Derive(func(at ReadContext) int {
				selected := -1
				for range 2 {
					for i := range count {
						if selector.IsSelected(at, i) {
							selected = i
						}
					}
				}
				return selected
			})
			w := &windowRuntime{app: &App{}}
			defer w.closeValues()
			for _, key := range []int{0, count - 1} {
				mustSelectKey(t, &input, key)
				if got := d.Get(&Cx{w: w}); got != key {
					t.Fatalf("selected %d, want %d", got, key)
				}
				r := &d.node.reader
				if len(r.reads) != count || len(selector.entries) != 0 || (r.index != nil) != (count > linearReadLimit) {
					t.Fatalf("reads = %d, entries = %d, indexed = %v", len(r.reads), len(selector.entries), r.index != nil)
				}
				if r.index != nil && (len(r.index.selectors) != 0 || r.index.selectors == nil) {
					t.Fatal("temporary keys were not indexed and cleared")
				}
			}
			d.Get(&Cx{w: w, valuePhase: valueRender})
			w.commitValueReads()
			if len(selector.entries) != count {
				t.Fatalf("bound keys = %d, want %d", len(selector.entries), count)
			}
			w.closeValues()
			if len(selector.entries) != 0 || input.source.hasReaders() {
				t.Fatal("closing retained selector dependencies")
			}
		})
	}
}
