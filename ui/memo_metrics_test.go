//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
)

func TestMemoScalingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	for _, count := range []int{300, 3000, 30000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			keys := make([]int, count)
			for i := range keys {
				keys[i] = i
			}
			parentTick := 0
			root := newView(func(*Cx) Element {
				col := observableColumn().Child(Text(fmt.Sprint(parentTick)).ID("tick"))
				for i := range count {
					idx := i
					k := keys[idx]
					col.Child(Memo(k, func(*Cx) Element {
						return Text(fmt.Sprintf("row %d:%d", idx, k)).ID(fmt.Sprintf("r%d", idx))
					}))
				}
				return observableTreeElement(col, false)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			memoNoErrors(t, h)

			var rec *metricsRecorder
			h.do(func() { rec = h.w.enableMetrics() })

			// Change 1 key while parent re-renders all children.
			h.Run(func(*App) {
				parentTick++
				keys[4]++
				h.w.invalidate(root)
			})
			memoNoErrors(t, h)

			var frames []frameMetrics
			h.do(func() { frames = rec.Drain() })
			if len(frames) != 1 {
				t.Fatalf("frames=%d, want 1", len(frames))
			}
			m := frames[0]
			t.Logf("rows=%d memo_skips=%d memo_rebuilds=%d built=%d reused=%d elapsed=%s",
				count, m.MemoSkips, m.MemoRebuilds, m.Built, m.Reused, m.FrameTime)
			if m.MemoSkips != count-1 || m.MemoRebuilds != 1 {
				t.Fatalf("rows=%d: MemoSkips=%d MemoRebuilds=%d, want %d and 1", count, m.MemoSkips, m.MemoRebuilds, count-1)
			}
		})
	}
}
