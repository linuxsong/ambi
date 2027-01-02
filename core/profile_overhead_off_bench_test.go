//go:build !ambi_metrics

package core

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func buildProfileOverheadBenchTree(tick *State[int]) Element {
	return Func(func(cx *Cx) Element {
		n := tick.Get(cx)
		rows := make([]Element, 80)
		for i := range rows {
			rows[i] = Row(
				Text(fmt.Sprintf("item-%03d", i)),
				Text(fmt.Sprintf("v=%d", n+i)),
			).Style(NewStyle().Height(24).Padding(4).Build())
		}
		return Column(rows...).Style(NewStyle().Width(1280).Height(800).Build())
	})
}

func BenchmarkProfileOverhead(b *testing.B) {
	b.Run("rebuild", func(b *testing.B) {
		app := NewApp()
		tick := NewState(0)
		hc := corebridge.NewHeadless(corebridge.HeadlessConfig{
			App:         app,
			Root:        buildProfileOverheadBenchTree(tick),
			Width:       1280,
			Height:      800,
			Scale:       1,
			ManualClock: true,
		}).(*headlessCore)
		defer hc.Close()
		hc.Frame()

		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for i := range b.N {
			tick.Set(i + 1)
			hc.Frame()
		}
		b.StopTimer()
	})
}
