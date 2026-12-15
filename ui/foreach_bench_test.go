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

func newForEachBenchCountedTree(m *Model[modelBenchItem], builds *int) View {
	return newView(func(*Cx) Element {
		col := observableColumn().Child(ForEach(m, func(_ *Cx, it modelBenchItem) Element {
			*builds++
			return Div().ID("row").Row().Gap(8).
				Child(Text(it.label).Grow(1)).
				Child(Text(it.right))
		}))
		return observableTreeElement(col, false)
	})
}

func BenchmarkForEachRowUpdate(b *testing.B) {
	for _, count := range []int{3000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			m := NewModel(func(it modelBenchItem) string { return it.id }, makeModelBenchItems(count)...)
			rowBuilds := 0
			v := newForEachBenchCountedTree(m, &rowBuilds)
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0, visits0 int
			h.do(func() {
				renders0 = h.w.renders
				visits0 = h.w.componentCacheVisits
				rowBuilds = 0
			})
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
			var renders1, visitsDelta int
			var label string
			h.do(func() {
				renders1 = h.w.renders
				visitsDelta = h.w.componentCacheVisits - visits0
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
			if rowBuilds != b.N {
				b.Fatalf("rowBuilds = %d, want %d (1 per row update)", rowBuilds, b.N)
			}
			b.ReportMetric(float64(rowBuilds)/float64(b.N), "rowbuilds/op")
			b.ReportMetric(float64(visitsDelta)/float64(b.N), "visits/op")
		})
	}
}

func BenchmarkForEachSpliceInsert(b *testing.B) {
	for _, count := range []int{3000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			baseItems := makeModelBenchItems(count)
			m := NewModel(func(it modelBenchItem) string { return it.id }, baseItems...)
			rowBuilds := 0
			v := newForEachBenchCountedTree(m, &rowBuilds)
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0, visits0 int
			h.do(func() {
				renders0 = h.w.renders
				visits0 = h.w.componentCacheVisits
				rowBuilds = 0
			})
			timedRowBuilds := 0
			timedVisits := 0
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if i > 0 && i%64 == 0 {
					b.StopTimer()
					h.do(func() {
						timedRowBuilds += rowBuilds
						timedVisits += h.w.componentCacheVisits - visits0
						m.Reset(baseItems)
						h.w.produceFrame(true)
						rowBuilds = 0
						visits0 = h.w.componentCacheVisits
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
			h.do(func() {
				renders1 = h.w.renders
				timedRowBuilds += rowBuilds
				timedVisits += h.w.componentCacheVisits - visits0
			})
			if renders1 != renders0 {
				b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
			}
			if timedRowBuilds != b.N {
				b.Fatalf("rowBuilds = %d, want %d (1 inserted row per splice)", timedRowBuilds, b.N)
			}
			b.ReportMetric(float64(timedRowBuilds)/float64(b.N), "rowbuilds/op")
			b.ReportMetric(float64(timedVisits)/float64(b.N), "visits/op")
		})
	}
}

func BenchmarkForEachSpliceRemove(b *testing.B) {
	const batch = 64
	for _, count := range []int{3000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			seed := make([]modelBenchItem, 0, count+batch)
			for i := range batch {
				seed = append(seed, modelBenchItem{
					id:    fmt.Sprint("rm", i),
					label: fmt.Sprint("extra ", i),
					right: "0",
				})
			}
			seed = append(seed, makeModelBenchItems(count)...)
			m := NewModel(func(it modelBenchItem) string { return it.id }, seed...)
			rowBuilds := 0
			v := newForEachBenchCountedTree(m, &rowBuilds)
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0, visits0 int
			h.do(func() {
				renders0 = h.w.renders
				visits0 = h.w.componentCacheVisits
				rowBuilds = 0
			})
			timedRowBuilds := 0
			timedVisits := 0
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if i > 0 && i%batch == 0 {
					b.StopTimer()
					h.do(func() {
						timedRowBuilds += rowBuilds
						timedVisits += h.w.componentCacheVisits - visits0
						m.Reset(seed)
						h.w.produceFrame(true)
						rowBuilds = 0
						visits0 = h.w.componentCacheVisits
					})
					b.StartTimer()
				}
				h.do(func() {
					m.Remove(0, 1)
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders1 int
			h.do(func() {
				renders1 = h.w.renders
				timedRowBuilds += rowBuilds
				timedVisits += h.w.componentCacheVisits - visits0
			})
			if renders1 != renders0 {
				b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
			}
			if timedRowBuilds != 0 {
				b.Fatalf("rowBuilds = %d, want 0 during splice remove", timedRowBuilds)
			}
			b.ReportMetric(float64(timedRowBuilds)/float64(b.N), "rowbuilds/op")
			b.ReportMetric(float64(timedVisits)/float64(b.N), "visits/op")
		})
	}
}

type benchCountedProxyModel struct {
	target        *Model[modelBenchItem]
	notifierCalls *int
}

func (p *benchCountedProxyModel) Len() int                  { return p.target.Len() }
func (p *benchCountedProxyModel) Key(i int) string          { return p.target.Key(i) }
func (p *benchCountedProxyModel) Item(i int) modelBenchItem { return p.target.Item(i) }
func (p *benchCountedProxyModel) modelNotifier() *ModelNotifier {
	*p.notifierCalls++
	return p.target.modelNotifier()
}

func BenchmarkForEachSparseNestedProxy(b *testing.B) {
	for _, tc := range []struct {
		name   string
		count  int
		nested bool
	}{
		{name: "Flat/3000", count: 3000, nested: false},
		{name: "Flat/10000", count: 10000, nested: false},
		{name: "SparseNested/3000", count: 3000, nested: true},
		{name: "SparseNested/10000", count: 10000, nested: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			m := NewModel(func(it modelBenchItem) string { return it.id }, makeModelBenchItems(tc.count)...)
			innerM := NewModel(func(it modelBenchItem) string { return it.id },
				modelBenchItem{id: "i0", label: "in0", right: "0"},
				modelBenchItem{id: "i1", label: "in1", right: "1"},
			)
			outerProbes, innerProbes, rowBuilds := 0, 0, 0
			outerProxy := &benchCountedProxyModel{target: m, notifierCalls: &outerProbes}
			innerProxy := &benchCountedProxyModel{target: innerM, notifierCalls: &innerProbes}
			v := newView(func(*Cx) Element {
				col := observableColumn().Child(ForEach[modelBenchItem](outerProxy, func(_ *Cx, it modelBenchItem) Element {
					rowBuilds++
					if tc.nested && it.id == "r0" {
						return Div().ID("row").Column().Child(
							Text(it.label),
							ForEach[modelBenchItem](innerProxy, func(_ *Cx, sub modelBenchItem) Element {
								return Div().ID("sub").Row().Child(Text(sub.label))
							}).ID("inner"),
						)
					}
					return Div().ID("row").Row().Gap(8).
						Child(Text(it.label).Grow(1)).
						Child(Text(it.right))
				}))
				return observableTreeElement(col, false)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			var renders0, visits0 int
			h.do(func() {
				renders0 = h.w.renders
				visits0 = h.w.componentCacheVisits
				outerProbes = 0
				innerProbes = 0
				rowBuilds = 0
			})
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
			var renders1, visitsDelta int
			h.do(func() {
				renders1 = h.w.renders
				visitsDelta = h.w.componentCacheVisits - visits0
			})
			if renders1 != renders0 {
				b.Fatalf("expected 0 root View renders, got %d -> %d", renders0, renders1)
			}
			if rowBuilds != b.N {
				b.Fatalf("rowBuilds = %d, want %d", rowBuilds, b.N)
			}
			totalProbes := outerProbes + innerProbes
			wantMaxProbesPerOp := 8.0
			if !tc.nested {
				wantMaxProbesPerOp = 6.0
			}
			if float64(totalProbes)/float64(b.N) > wantMaxProbesPerOp {
				b.Fatalf("unexpected per-op notifier probes: %.2f (outer=%d inner=%d b.N=%d)",
					float64(totalProbes)/float64(b.N), outerProbes, innerProbes, b.N)
			}
			b.ReportMetric(float64(rowBuilds)/float64(b.N), "rowbuilds/op")
			b.ReportMetric(float64(visitsDelta)/float64(b.N), "visits/op")
			b.ReportMetric(float64(totalProbes)/float64(b.N), "probes/op")
		})
	}
}
