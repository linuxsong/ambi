//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
)

type obsScaleRow struct {
	ComponentBase
	Observed
	idx  int
	tick int
}

func (r *obsScaleRow) Build(*Cx) Element {
	return Text(fmt.Sprintf("row %d:%d", r.idx, r.tick)).ID(fmt.Sprintf("r%d", r.idx))
}

func TestObservedSkipScalingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	for _, count := range []int{300, 3000, 30000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ticks := make([]int, count)
			parentTick := 0
			root := newView(func(*Cx) Element {
				col := observableColumn().Child(Text(fmt.Sprint(parentTick)).ID("tick"))
				for i := range count {
					col.Child(&obsScaleRow{idx: i, tick: ticks[i]})
				}
				return observableTreeElement(col, false)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			obsNoErrors(t, h)

			var rec *metricsRecorder
			h.do(func() { rec = h.w.enableMetrics() })

			h.Run(func(*App) {
				parentTick++
				ticks[4]++
				h.w.invalidate(root)
			})
			obsNoErrors(t, h)

			var frames []frameMetrics
			h.do(func() { frames = rec.Drain() })
			if len(frames) != 1 {
				t.Fatalf("frames=%d, want 1", len(frames))
			}
			m := frames[0]
			t.Logf("rows=%d obs_skips=%d obs_rebuilds=%d obs_mut_keyed=%d built=%d reused=%d elapsed=%s",
				count, m.ObservedSkips, m.ObservedRebuilds, m.ObservedMutableKeyed, m.Built, m.Reused, m.FrameTime)
			if m.ObservedSkips != count-1 || m.ObservedRebuilds != 1 || m.ObservedMutableKeyed != 0 {
				t.Fatalf("rows=%d: skips=%d rebuilds=%d mutKeyed=%d, want (%d, 1, 0)",
					count, m.ObservedSkips, m.ObservedRebuilds, m.ObservedMutableKeyed, count-1)
			}
		})
	}
}

func TestObservedSkipMutableKeyedDiagnostic(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	resetObsCounts()

	root := newView(func(*Cx) Element {
		return &obsOuterKeyedAuditComp{useDirect: true, counterID: 0}
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	obsNoErrors(t, h)

	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)

	var frames []frameMetrics
	h.do(func() { frames = rec.Drain() })
	if len(frames) != 1 {
		t.Fatalf("frames=%d, want 1", len(frames))
	}
	m := frames[0]
	t.Logf("mutable_keyed_diag skips=%d rebuilds=%d mutKeyed=%d", m.ObservedSkips, m.ObservedRebuilds, m.ObservedMutableKeyed)
	if m.ObservedSkips != 0 || m.ObservedRebuilds != 1 || m.ObservedMutableKeyed != 1 {
		t.Fatalf("skips=%d rebuilds=%d mutKeyed=%d, want (0, 1, 1)",
			m.ObservedSkips, m.ObservedRebuilds, m.ObservedMutableKeyed)
	}
}
