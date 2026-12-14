package ui

import (
	"fmt"
	"runtime"
	"testing"
)

type valueOwnerBenchmarkRow struct {
	referenceComponentRow
	offset *Value[int]
}

func (r *valueOwnerBenchmarkRow) Build(cx *Cx) Element {
	props := r.referenceComponentRow
	if r.offset != nil {
		props.tick += r.offset.Get(cx)
	}
	return props.Build(cx)
}

// Both variants allocate one stable Value per row and use the same tree and
// hover styles as BenchmarkLargeTreeComponents/Owner. Every owner render
// supplies fresh component pointers; only row 5 receives a different tick.
// Run each subbenchmark in a separate process when comparing live heaps.
func BenchmarkLargeTreeValueOwner(b *testing.B) {
	for _, size := range []int{3000, 30000} {
		for _, kind := range []string{"Plain", "Reading"} {
			b.Run(fmt.Sprintf("%s/%d", kind, size), func(b *testing.B) {
				heap := func() int64 {
					runtime.GC()
					var m runtime.MemStats
					runtime.ReadMemStats(&m)
					return int64(m.HeapAlloc)
				}
				before := heap()
				offsets := make([]Value[int], size)
				tick := 0
				owner := newView(func(*Cx) Element {
					col := observableColumn()
					for i := range offsets {
						row := &valueOwnerBenchmarkRow{}
						row.index = i
						if i == 5 {
							row.tick = tick
						}
						if kind == "Reading" {
							row.offset = &offsets[i]
						}
						col.Child(row)
					}
					return Div().Column().Child(col)
				})
				h := NewHeadless(owner, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				frame := func() {
					tick++
					h.w.invalidate(owner)
					h.w.produceFrame(true)
				}
				h.do(frame)
				b.ReportAllocs()
				runtime.GC()
				b.ResetTimer()
				for range b.N {
					h.do(frame)
				}
				b.StopTimer()
				var label string
				h.do(func() {
					if row := h.w.presented.byID.get("col/r5"); row != nil {
						label = row.children[0].text
					}
				})
				if want := fmt.Sprint("tick ", b.N+1); label != want {
					b.Fatalf("row 5 displays %q, want %q", label, want)
				}
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
				b.ReportMetric(float64(heap()-before), "live-B")
				runtime.KeepAlive(offsets)
				runtime.KeepAlive(h)
			})
		}
	}
}
