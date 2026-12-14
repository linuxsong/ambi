package ui

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"
)

type observableBenchmarkRow struct {
	ComponentBase
	index     int
	tick      *Value[int]
	clickable bool
}

func (r *observableBenchmarkRow) Build(cx *Cx) Element {
	tick := 0
	if r.tick != nil {
		tick = r.tick.Get(cx)
	}
	var click func(*Cx)
	if r.clickable {
		click = func(cx *Cx) { r.tick.Set(r.tick.Get(cx) + 1) }
	}
	return observableRow(r.index, tick, click)
}

type observableBenchmarkTree struct {
	Observed
	count            int
	clickable, share bool
	clickGutter      bool
	tick             Value[int]
}

func (v *observableBenchmarkTree) Render(*Cx) Element {
	col := observableColumn()
	for i := range v.count {
		row := &observableBenchmarkRow{index: i}
		if v.share || i == 5 {
			row.tick = &v.tick
		}
		row.clickable = i == 5 && v.clickable
		col.Child(row)
	}
	return observableTreeElement(col, v.clickGutter)
}

func BenchmarkLargeTreeLabelValue(b *testing.B) { benchmarkObservableLabel(b, false) }

// A shared value invalidates every reader even when few labels change.
func BenchmarkLargeTreeSharedValue(b *testing.B) { benchmarkObservableLabel(b, true) }

func benchmarkObservableLabel(b *testing.B, share bool) {
	v := &observableBenchmarkTree{count: 3000, share: share}
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := range b.N {
		h.do(func() {
			v.tick.Set(i + 1)
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	var label string
	h.do(func() {
		if row := h.w.presented.byID.get("col/r5"); row != nil {
			label = row.children[0].text
		}
	})
	if want := fmt.Sprint("tick ", b.N); label != want {
		b.Fatalf("fifth row displays %q, want %q", label, want)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

func clickValue(count int, gutter bool) (View, func(*windowRuntime) int) {
	v := &observableBenchmarkTree{count: count, clickable: true, clickGutter: gutter}
	return v, func(w *windowRuntime) int { return v.tick.Get(&Cx{w: w, view: v}) }
}

func BenchmarkLargeTreeClickValue(b *testing.B) { benchmarkObservableClickFrames(b, clickValue) }

func BenchmarkLargeTreeClickValueSameFrame(b *testing.B) {
	v := &observableBenchmarkTree{count: 3000, clickable: true}
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	benchmarkObservableClicks(b, h, func() int { return v.tick.Get(&Cx{w: h.w, view: v}) })
}

// Run each case in a separate process when comparing live heaps. The
// baseline is taken before constructing the root, including its row views.
func BenchmarkObservableTreeMemory(b *testing.B) {
	for _, size := range []int{3000, 30000} {
		for _, kind := range []string{"Value", "RowViews"} {
			b.Run(fmt.Sprintf("%s/%d", kind, size), func(b *testing.B) {
				heap := func() int64 {
					runtime.GC()
					var memory runtime.MemStats
					runtime.ReadMemStats(&memory)
					return int64(memory.HeapAlloc)
				}
				before := heap()
				var root View
				var tick int
				var values *observableBenchmarkTree
				if kind == "Value" {
					values = &observableBenchmarkTree{count: size}
					root = values
				} else {
					root = referenceRowViews(size, &tick, false)
				}
				h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				var row View
				h.do(func() { row = h.w.presented.byID.get("col/r5").owner })
				b.ResetTimer()
				for i := range b.N {
					h.do(func() {
						if values != nil {
							values.tick.Set(i + 1)
						} else {
							tick = i + 1
							h.w.invalidate(row)
						}
						h.w.produceFrame(true)
					})
				}
				b.StopTimer()
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				b.ReportMetric(float64(heap()-before), "live-B")
				b.ReportMetric(float64(unsafe.Sizeof(viewBuildCache{})), "B/build-cache")
				b.ReportMetric(float64(unsafe.Sizeof(builtComponent{})), "B/component-record")
				runtime.KeepAlive(h)
			})
		}
	}
}
