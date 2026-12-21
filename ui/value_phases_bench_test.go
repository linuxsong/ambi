//go:build ambi_metrics

package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// firstSameFrameClickMetric drains and validates the initial unfocused same-frame
// click sequence: PointerDown acquires focus (structural invalidation -> ADR-092
// discrete flush before PointerUp), followed by PointerUp's main frame.
func firstSameFrameClickMetric(tb testing.TB, h *Headless, recorder *metricsRecorder) frameMetrics {
	tb.Helper()
	frames := drainFrameMetrics(h, recorder)
	if len(frames) != 2 ||
		!frames[0].Produced || !frames[0].Committed || !frames[0].DiscreteFlush ||
		!frames[1].Produced || !frames[1].Committed || frames[1].DiscreteFlush {
		tb.Fatalf("want [discrete flush, main] committed frames on initial unfocused click, got %+v", frames)
	}
	return frames[1]
}

// Compare phase costs and construction visits with the same event stream in
// the same diagnostic binary. Default binaries supply the acceptance ratios.
func BenchmarkObservableFramePhases(b *testing.B) {
	for _, click := range []bool{false, true} {
		for _, useValue := range []bool{false, true} {
			name := "RowViews"
			if useValue {
				name = "Value"
			}
			if click {
				name += "/Click"
			} else {
				name += "/Label"
			}
			b.Run(name, func(b *testing.B) {
				var root View
				var tick int
				v := &observableBenchmarkTree{count: 3000, clickable: click}
				if useValue {
					root = v
				} else {
					root = referenceRowViews(v.count, &tick, click)
				}
				h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
				defer h.Close()
				var p Point
				if click {
					var err error
					p, err = h.center("col/r5/button")
					if err != nil {
						b.Fatal(err)
					}
					h.HoverAt(p.X, p.Y)
				}
				var recorder *metricsRecorder
				var row View
				h.do(func() {
					recorder = h.w.enableMetrics()
					row = h.w.presented.byID.get("col/r5").owner
				})
				update := func(next int) {
					h.do(func() {
						switch {
						case click:
							h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
							h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
						case useValue:
							v.tick.Set(next)
						default:
							tick = next
							h.w.invalidate(row)
						}
						h.w.produceFrame(true)
					})
				}
				initial := pathCountsOf(h)
				update(1) // the first update after the initial layout, reported separately
				if click {
					firstSameFrameClickMetric(b, h, recorder)
				} else {
					oneFrameMetric(b, h, recorder)
				}
				before := pathCountsOf(h)
				var phases [phaseCount]time.Duration
				b.ResetTimer()
				for i := range b.N {
					update(i + 2)
					m := oneFrameMetric(b, h, recorder)
					for phase, elapsed := range m.Phases {
						phases[phase] += elapsed
					}
				}
				b.StopTimer()
				after := pathCountsOf(h)
				b.ReportMetric(float64(before.rebuilt-initial.rebuilt+before.reused-initial.reused), "boundaries/first-frame")
				b.ReportMetric(float64(after.rebuilt-before.rebuilt+after.reused-before.reused)/float64(b.N), "boundaries/frame")
				for i, phase := range []string{"build", "layout", "summarize", "paint", "semantics", "render", "commit", "other"} {
					b.ReportMetric(float64(phases[i])/float64(b.N), "ns/"+phase)
				}
			})
		}
	}
}

// BenchmarkObservableClickFrameWork records the first and repeated gesture
// separately. Run it with -benchtime=1x to record one trace per case.
func BenchmarkObservableClickFrameWork(b *testing.B) {
	b.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	b.Setenv("AMBI_VERIFY_NOTIFY", "")
	for _, count := range []int{300, 3000, 30000} {
		for _, tree := range []struct {
			name    string
			fixture observableClickFixture
		}{{"RowViews", clickRowViews}, {"Value", clickValue}} {
			for _, scenario := range append([]string{"SameFrame"}, observableClickScenarios...) {
				b.Run(fmt.Sprintf("%d/%s/%s", count, tree.name, scenario), func(b *testing.B) {
					for range b.N {
						recordObservableClickFrameWork(b, count, tree.fixture, scenario)
					}
				})
			}
		}
	}
}

func recordObservableClickFrameWork(t testing.TB, count int, fixture observableClickFixture, scenario string) {
	t.Helper()
	root, tick := fixture(count, scenario != "SameFrame")
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	start, steps := observableClickSteps(t, h, scenario)
	var recorder *metricsRecorder
	var gen uint64
	h.do(func() {
		recorder = h.w.enableMetrics()
		gen = h.w.presented.gen
	})
	check := func(cycle int, step observableClickStep, wantTick int) {
		t.Helper()
		var m frameMetrics
		if cycle == 1 && scenario == "SameFrame" {
			m = firstSameFrameClickMetric(t, h, recorder)
		} else {
			m = oneFrameMetric(t, h, recorder)
		}
		if m.Gen <= gen {
			t.Fatalf("expected a newly presented frame after %s, got gen %d after %d", step.name, m.Gen, gen)
		}
		gen = m.Gen
		h.do(func() {
			w := h.w
			if w.presented.gen != gen {
				t.Errorf("%s: presented gen=%d, want %d", step.name, w.presented.gen, gen)
			}
			checkObservableClickResult(t, w, tick(w), wantTick)
			for _, id := range []string{"col", "col/r4", "col/r5", observableButtonID} {
				want := id == step.hover || strings.HasPrefix(step.hover, id+"/")
				if slices.Contains(w.interact.hover.chain, id) != want || w.states[id].hovered != want {
					t.Errorf("%s: hover %q=%t, chain=%v, want %t", step.name, id, w.states[id].hovered, w.interact.hover.chain, want)
				}
			}
			pressed := step.name == "Down"
			if w.states[observableButtonID].pressed != pressed || (w.captureID() == observableButtonID) != pressed {
				t.Errorf("%s: pressed=%t capture=%q, want pressed=%t", step.name, w.states[observableButtonID].pressed, w.captureID(), pressed)
			}
		})
		t.Logf("cycle=%d frame=%s Built=%d Placed=%d Summarized=%d SemanticNodes=%d Repainted=%t", cycle, step.name, m.Built, m.Placed, m.Summarized, m.SemanticNodes, m.Repainted)
	}
	h.HoverAt(start.X, start.Y)
	check(0, observableClickStep{name: "InitialHover", hover: observableButtonID}, 0)
	for cycle := 1; cycle <= 2; cycle++ {
		for i, step := range steps {
			step.present(h)
			want := cycle - 1
			if i == len(steps)-1 {
				want = cycle
			}
			check(cycle, step, want)
		}
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}
