//go:build ambi_metrics

package ui

import (
	"strconv"
	"testing"
)

// These tests count production work. The check's extra callback runs
// exercise different paths and are covered by the Derived correctness tests.
func TestDerivedLabelFrameWork(t *testing.T) {
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	type counts struct{ boundaries, built int }
	var reference [2]counts
	for _, rows := range []int{300, 3000, 30000} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			tree := newDerivedBenchmarkLabelTree(rows, false)
			h := NewHeadless(tree, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			var recorder *metricsRecorder
			h.do(func() { recorder = h.w.enableMetrics() })
			for cycle := range 2 {
				before := pathCountsOf(h)
				h.do(func() {
					tree.tick.Set(cycle + 1)
					h.w.produceFrame(true)
				})
				m := oneFrameMetric(t, h, recorder)
				after := pathCountsOf(h)
				got := counts{after.rebuilt - before.rebuilt + after.reused - before.reused, m.Built}
				if got.boundaries == 0 || got.built == 0 {
					t.Fatalf("update %d omitted the label build: %+v", cycle+1, got)
				}
				if rows == 300 {
					reference[cycle] = got
				}
				if got != reference[cycle] {
					t.Errorf("update %d: %d rows cost %+v, 300 rows cost %+v", cycle+1, rows, got, reference[cycle])
				}
				if m.DerivedComputes != 1 || m.DerivedCutoffs != 0 {
					t.Errorf("update %d: derived computed %d, cut off %d; want 1 and 0", cycle+1, m.DerivedComputes, m.DerivedCutoffs)
				}
				t.Logf("rows=%d update=%d boundaries=%d Built=%d DerivedComputes=%d DerivedCutoffs=%d",
					rows, cycle+1, got.boundaries, got.built, m.DerivedComputes, m.DerivedCutoffs)
			}
			noErrors(t, h)
		})
	}
}

func TestDerivedLabelCutoffFrameWork(t *testing.T) {
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	for _, rows := range []int{300, 3000, 30000} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			tree := newDerivedBenchmarkLabelTree(rows, true)
			h := NewHeadless(tree, HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			var recorder *metricsRecorder
			var initial *frame
			h.do(func() {
				recorder = h.w.enableMetrics()
				initial = h.w.presented
			})
			before := pathCountsOf(h)
			for next := 1; next <= 2; next++ {
				h.do(func() {
					tree.tick.Set(next)
					h.w.produceFrame(true)
					if h.w.presented != initial {
						t.Errorf("update %d presented a frame after the cutoff", next)
					}
				})
				if after := pathCountsOf(h); after != before {
					t.Errorf("update %d visited build boundaries after the cutoff: %+v → %+v", next, before, after)
				}
				for _, m := range drainFrameMetrics(h, recorder) {
					if m.Built != 0 || m.BuildPasses != 0 || m.Produced || m.Committed {
						t.Errorf("update %d recorded frame work after the cutoff: %+v", next, m)
					}
				}
				t.Logf("rows=%d update=%d boundaries=0 Built=0", rows, next)
			}
			noErrors(t, h)
		})
	}
}

func TestDerivedSelectionFrameWork(t *testing.T) {
	t.Setenv("AMBI_VERIFY_NOTIFY", "")
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	tree := newDerivedBenchmarkSelectionTree(selectBenchmarkRows)
	h := NewHeadless(tree, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	for next := 1; next <= 2; next++ {
		h.do(func() {
			tree.selected.Set(next)
			h.w.produceFrame(true)
		})
		frame := oneFrameMetric(t, h, recorder)
		var rebuilt int
		h.do(func() {
			for _, run := range recorder.DrainViews() {
				if run.Component {
					rebuilt += run.Runs
					if got := run.Cause.String(); got != "derived" {
						t.Errorf("row Build recorded cause %q, want derived", got)
					}
					if run.CauseID == "" {
						t.Error("row Build did not record the Derived source ID")
					}
				}
			}
		})
		if rebuilt != 2 || frame.DerivedComputes != selectBenchmarkRows || frame.DerivedCutoffs != selectBenchmarkRows-2 {
			t.Errorf("selection %d: built %d rows, derived computed %d and cut off %d; want 2, %d and %d",
				next, rebuilt, frame.DerivedComputes, frame.DerivedCutoffs, selectBenchmarkRows, selectBenchmarkRows-2)
		}
		t.Logf("rows=%d selection=%d rebuilt=%d Built=%d DerivedComputes=%d DerivedCutoffs=%d",
			selectBenchmarkRows, next, rebuilt, frame.Built, frame.DerivedComputes, frame.DerivedCutoffs)
	}
	noErrors(t, h)
}
