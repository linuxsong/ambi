package ui

import (
	"fmt"
	"testing"
)

func TestDerivedResetAfterLastReader(t *testing.T) {
	for _, kind := range []string{"Model", "Filter", "NotifyReset", "Condition"} {
		t.Run(kind, func(t *testing.T) {
			item := dmItem{id: "a", score: 1}
			m := NewModel(func(it dmItem) string { return it.id }, item)
			read := m.ByKey
			reset := func(score int) {
				item.score = score
				m.Reset([]dmItem{item})
			}
			switch kind {
			case "Filter":
				read = FilterModel(m, func(ReadContext, dmItem) bool { return true }).ByKey
			case "NotifyReset":
				src := &customObservableSlice{items: []dmItem{item}}
				reset = func(score int) {
					src.items[0].score = score
					src.NotifyReset()
				}
				read = FilterModel(src, func(ReadContext, dmItem) bool { return true }).ByKey
			case "Condition":
				rows := NewModel(func(k string) string { return k }, "a", "b", "c", "d")
				f := FilterModel(rows, func(at ReadContext, k string) bool {
					it, _ := m.ByKey(at, "a")
					return int(k[0]-'a') < it.score
				})
				read = func(at ReadContext, _ string) (dmItem, bool) { return dmItem{score: f.Count(at)}, true }
			}
			leaf := Derive(func(at ReadContext) int {
				it, _ := read(at, "a")
				return it.score
			})
			total := Derive(func(at ReadContext) int { return leaf.Get(at) + 10 })
			var hide Value[bool]
			h := headless(t, newView(func(cx *Cx) Element {
				if hide.Get(cx) {
					return Div()
				}
				return Text(fmt.Sprint(total.Get(cx))).ID("out")
			}))
			assertDerivedText(t, h.w, "out", "11")
			h.Run(func(*App) { hide.Set(true) })
			if len(m.notifier.rowBuckets) != 0 || leaf.node.source.hasReaders() {
				t.Fatal("inactive graph retained its row or derived subscription")
			}
			before := h.w.presented
			var first, second int
			h.Run(func(*App) {
				// Refresh the sleep epoch before resetting. No other writes may
				// accidentally force validation of the detached row bucket.
				at := &Cx{w: h.w}
				total.Get(at)
				reset(2)
				first = total.Get(at)
				reset(3)
				second = total.Get(at)
			})
			if first != 12 || second != 13 || before != h.w.presented || len(m.notifier.rowBuckets) != 0 {
				t.Fatalf("sleeping reads = %d, %d, presented = %v, buckets = %d", first, second, before != h.w.presented, len(m.notifier.rowBuckets))
			}
			h.Run(func(*App) { hide.Set(false) })
			assertDerivedText(t, h.w, "out", "13")
			h.Run(func(*App) { reset(4) })
			assertDerivedText(t, h.w, "out", "14")
			noErrors(t, h)
		})
	}
}

func TestDerivedUnboundResetKeepsNoRowLog(t *testing.T) {
	m := NewModel(func(v int) string { return "a" }, 1)
	d := Derive(func(at ReadContext) int { v, _ := m.ByKey(at, "a"); return v })
	at := &Cx{w: &windowRuntime{app: &App{}}}
	for i := 1; i <= 3; i++ {
		m.Reset([]int{i})
		if got := d.Get(at); got != i {
			t.Fatalf("unbound read = %d, want %d", got, i)
		}
	}
	if m.notifier.app.Load() != nil || m.notifier.rowBuckets != nil || m.notifier.ext != nil && m.notifier.ext.changeRing != nil {
		t.Fatal("unbound reads bound the model or retained buckets or a change ring")
	}
}
