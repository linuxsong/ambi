package ui

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

type modelBenchItem struct {
	id    string
	label string
	right string
}

func makeModelBenchItems(count int) []modelBenchItem {
	items := make([]modelBenchItem, count)
	for i := range count {
		label := fmt.Sprint("row ", i)
		if i == 5 {
			label = "tick 0"
		}
		items[i] = modelBenchItem{
			id:    fmt.Sprint("r", i),
			label: label,
			right: fmt.Sprint(i * 7),
		}
	}
	return items
}

func newModelForEachBenchTree(m *Model[modelBenchItem]) View {
	return newView(func(*Cx) Element {
		col := observableColumn().Child(ForEach(m, func(_ *Cx, it modelBenchItem) Element {
			return Div().ID("row").Row().Gap(8).
				Child(Text(it.label).Grow(1)).
				Child(Text(it.right))
		}))
		return observableTreeElement(col, false)
	})
}

func BenchmarkModelRowUpdate(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			m := NewModel(func(it modelBenchItem) string { return it.id }, makeModelBenchItems(count)...)
			v := newModelForEachBenchTree(m)
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0 int
			h.do(func() { renders0 = h.w.renders })
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				h.do(func() {
					m.Set(5, modelBenchItem{id: "r5", label: fmt.Sprint("tick ", i+1), right: "35"})
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders1 int
			var label string
			h.do(func() {
				renders1 = h.w.renders
				if row := h.w.presented.byID.get("col/r5/row"); row != nil {
					label = row.children[0].text
				}
			})
			if want := fmt.Sprint("tick ", b.N); label != want {
				b.Fatalf("row 5 displays %q, want %q", label, want)
			}
			if renders1 != renders0 {
				b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
			}
		})
	}
}

func BenchmarkModelInsert(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			baseItems := makeModelBenchItems(count)
			m := NewModel(func(it modelBenchItem) string { return it.id }, baseItems...)
			v := newModelForEachBenchTree(m)
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0 int
			h.do(func() { renders0 = h.w.renders })
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if i > 0 && i%64 == 0 {
					b.StopTimer()
					h.do(func() {
						m.Reset(baseItems)
						h.w.produceFrame(true)
					})
					b.StartTimer()
				}
				h.do(func() {
					m.Prepend(modelBenchItem{
						id:    fmt.Sprint("ins", i+1),
						label: fmt.Sprint("inserted ", i+1),
						right: "1",
					})
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders1 int
			h.do(func() { renders1 = h.w.renders })
			if renders1 != renders0 {
				b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
			}
		})
	}
}

func TestModelForEachInitialHeap(t *testing.T) {
	kind := os.Getenv("AMBI_MODEL_HEAP")
	if kind == "" {
		t.Skip("set AMBI_MODEL_HEAP to plain or foreach for an isolated heap sample")
	}
	rows, err := strconv.Atoi(os.Getenv("AMBI_MODEL_ROWS"))
	if err != nil || (rows != 3000 && rows != 30000) {
		t.Fatal("set AMBI_MODEL_ROWS to 3000 or 30000")
	}

	h := headless(t, newView(func(*Cx) Element { return Text("host") }))
	before := memoLiveBytes()
	started := time.Now()

	var m *Model[modelBenchItem]
	var root View
	if kind == "plain" {
		items := makeModelBenchItems(rows)
		root = newView(func(*Cx) Element {
			col := observableColumn()
			for _, it := range items {
				col.Child(Div().ID(it.id).Row().Gap(8).
					Child(Text(it.label).Grow(1)).
					Child(Text(it.right)))
			}
			return observableTreeElement(col, false)
		})
	} else if kind == "foreach" {
		m = NewModel(func(it modelBenchItem) string { return it.id }, makeModelBenchItems(rows)...)
		root = newModelForEachBenchTree(m)
	} else {
		t.Fatalf("unknown AMBI_MODEL_HEAP %q (want plain or foreach)", kind)
	}

	targetID := "col/r5"
	if kind == "foreach" {
		targetID = "col/r5/row"
	}
	var window *windowRuntime
	var presentedTarget bool
	h.Run(func(a *App) {
		window = a.openHeadless(WindowOptions{Width: 800, Height: 600}, root)
	})
	first := time.Since(started)
	h.do(func() {
		presentedTarget = window != nil && window.presented != nil && window.presented.byID.get(targetID) != nil
	})

	if !presentedTarget {
		t.Fatalf("the first measured frame did not present %q", targetID)
	}
	live := memoLiveBytes()
	root = nil

	var remainReaders, remainForEaches int
	h.Run(func(*App) {
		window.closeRuntime()
		remainReaders = len(window.values.readers)
		remainForEaches = len(window.forEaches)
		window = nil
	})
	if remainReaders != 0 || remainForEaches != 0 {
		t.Fatalf("closed window retained readers=%d forEaches=%d", remainReaders, remainForEaches)
	}
	if m != nil && (len(m.notifier.rowBuckets) != 0 || m.notifier.lenSrc.hasReaders() || m.notifier.structSrc.hasReaders()) {
		t.Fatalf("model retained subscribers after close: buckets=%d len=%v struct=%v",
			len(m.notifier.rowBuckets), m.notifier.lenSrc.hasReaders(), m.notifier.structSrc.hasReaders())
	}
	closed := memoLiveBytes()
	noErrors(t, h)
	t.Logf("heap kind=%s rows=%d first_ns=%d before_B=%d live_B=%d closed_B=%d net_live_B=%d net_closed_B=%d",
		kind, rows, first.Nanoseconds(), before, live, closed, live-before, closed-before)
}
