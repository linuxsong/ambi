package ui

import (
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	scrollBenchID        = "root/list"
	scrollBenchWheelStep = 48
)

func listScrollBenchView(variable, notify bool) View {
	items := intKeys(3000)
	return newView(func(*Cx) Element {
		list := List("list", Slice(items, rowKey), func(cx *Cx, item rowItem, i int) Element {
			return Div().Height(float32(26 + i%5*6)).Padding(4).Child(Text("Row " + strconv.Itoa(item.id)))
		}).Grow(1)
		if variable {
			list.EstimatedRowHeight(38)
		} else {
			list.RowHeight(38)
		}
		if notify {
			list.OnScroll(func(*Cx, ScrollInfo) {})
		}
		return Div().ID("root").Column().SizeFull().Child(list)
	})
}

func listScrollBenchModes(b *testing.B, run func(*testing.B, bool, bool)) {
	for _, variable := range []bool{false, true} {
		name := "Fixed"
		if variable {
			name = "Estimated"
		}
		b.Run(name, func(b *testing.B) {
			b.Run("Plain", func(b *testing.B) { run(b, variable, false) })
			b.Run("OnScroll", func(b *testing.B) { run(b, variable, true) })
		})
	}
}

// BenchmarkListWheel3000 measures non-precise wheel input through commit
// for the same viewport and data as the smooth-scroll benchmark.
func BenchmarkListWheel3000(b *testing.B) {
	benchmarkListWheel3000(b, nil)
}

func benchmarkListWheel3000(b *testing.B, setup func(*Headless)) {
	listScrollBenchModes(b, func(b *testing.B, variable, notify bool) {
		v := listScrollBenchView(variable, notify)
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 304, ManualClock: true})
		defer h.Close()
		if setup != nil {
			setup(h)
		}
		h.do(func() {
			w := h.w
			p := w.presented.byID.get(scrollBenchID).bounds.Center()
			e := platform.ScrollEvent{X: p.X, Y: p.Y, DY: scrollBenchWheelStep}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				n := w.presented.byID.get(scrollBenchID)
				if n.scroll.Y >= n.scrollMax.Y-100 {
					b.StopTimer()
					w.state(n.id).setScrollY(0)
					w.markDirty()
					w.produceFrame(true)
					b.StartTimer()
				}
				w.scrollEvent(e)
				w.produceFrame(true)
			}
			b.StopTimer()
		})
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
	})
}
