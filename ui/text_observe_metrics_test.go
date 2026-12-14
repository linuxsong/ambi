//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
)

func TestTextObserveScalingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	modes := []string{"TextFrom", "TextFunc", "Observe"}
	for _, mode := range modes {
		baselineBuilt := -1
		baselineVisits := -1
		for _, count := range []int{300, 3000, 30000} {
			t.Run(fmt.Sprintf("%s/%d", mode, count), func(t *testing.T) {
				var label Value[string]
				var tick Value[int]
				label.Set("tick 0")
				renders := 0
				root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
					renders++
					col := observableColumn()
					for i := range count {
						if i != 5 {
							col.Child(observableRow(i, 0, nil))
							continue
						}
						var row Element
						switch mode {
						case "TextFrom":
							row = Div().ID("r5").Row().Gap(8).
								Child(TextFrom(&label).Grow(1)).
								Child(Text(fmt.Sprint(5 * 7)))
						case "TextFunc":
							row = Div().ID("r5").Row().Gap(8).
								Child(TextFunc(func(at FrameClock) string {
									return fmt.Sprint("tick ", tick.Get(at))
								}).Grow(1)).
								Child(Text(fmt.Sprint(5 * 7)))
						case "Observe":
							row = Observe(func(cx *Cx) Element {
								return observableRow(5, tick.Get(cx), nil)
							})
						}
						col.Child(row)
					}
					return observableTreeElement(col, false)
				}}}
				h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				noErrors(t, h)

				var rec *metricsRecorder
				h.do(func() { rec = h.w.enableMetrics() })
				renders0 := renders
				var visits0 int
				h.do(func() { visits0 = h.w.componentCacheVisits })

				h.Run(func(*App) {
					if mode == "TextFrom" {
						label.Set("tick 1")
					} else {
						tick.Set(1)
					}
				})
				noErrors(t, h)
				m := oneFrameMetric(t, h, rec)
				var visits int
				h.do(func() { visits = h.w.componentCacheVisits - visits0 })
				if renders != renders0 {
					t.Fatalf("%s/%d triggered Render: %d -> %d", mode, count, renders0, renders)
				}
				if baselineBuilt < 0 {
					baselineBuilt = m.Built
					baselineVisits = visits
				} else if m.Built != baselineBuilt || visits != baselineVisits {
					t.Fatalf("%s/%d scaled with tree size: built=%d (want %d) visits=%d (want %d)",
						mode, count, m.Built, baselineBuilt, visits, baselineVisits)
				}
			})
		}
	}
}

func TestTextObserveDerivedCutoffMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	var raw Value[int]
	raw.Set(10)
	derived := Derive(func(at ReadContext) string {
		return fmt.Sprintf("b%d", raw.Get(at)/10)
	})
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextFrom(derived).ID("txt"),
		)
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 120})
	defer h.Close()
	noErrors(t, h)

	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })
	h.do(func() {
		raw.Set(17)
		h.w.produceFrame(true)
	})
	if frames := drainFrameMetrics(h, rec); len(frames) != 0 {
		t.Fatalf("cutoff produced %d frames, want 0", len(frames))
	}
}
