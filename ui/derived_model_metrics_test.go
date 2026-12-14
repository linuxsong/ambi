//go:build ambi_metrics

package ui

import (
	"cmp"
	"fmt"
	"testing"
)

func TestDerivedModelForEachScalingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	for _, mode := range []string{"FilterRowUpdate", "SortInPlace", "SortReposition"} {
		baselineBuilt := -1
		baselineVisits := -1
		for _, count := range []int{300, 3000, 30000} {
			t.Run(fmt.Sprintf("%s/%d", mode, count), func(t *testing.T) {
				items := make([]dmItem, count)
				for i := range count {
					items[i] = dmItem{
						id:    fmt.Sprintf("r%d", i),
						name:  fmt.Sprintf("row %d", i),
						score: (i + 1) * 10,
					}
				}
				m := NewModel(func(it dmItem) string { return it.id }, items...)
				var listModel ListModel[dmItem]
				if mode == "FilterRowUpdate" {
					listModel = FilterModel(m, func(_ ReadContext, it dmItem) bool { return it.score > 0 })
				} else {
					listModel = SortModel(m, func(_ ReadContext, a, b dmItem) int { return cmp.Compare(a.score, b.score) })
				}

				renders := 0
				root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
					renders++
					col := observableColumn().Child(ForEach(listModel, func(_ *Cx, it dmItem) Element {
						return Div().ID("row").Row().Gap(8).
							Child(Text(it.name).Grow(1)).
							Child(Text(fmt.Sprint(it.score)))
					}))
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
					switch mode {
					case "FilterRowUpdate":
						m.Set(5, dmItem{id: "r5", name: "updated", score: 65})
					case "SortInPlace":
						m.Set(5, dmItem{id: "r5", name: "updated", score: 61})
					case "SortReposition":
						// Move item r0 from rank 0 all the way past the last element!
						m.Set(0, dmItem{id: "r0", name: "top", score: (count + 5) * 10})
					}
				})
				noErrors(t, h)
				metric := oneFrameMetric(t, h, rec)
				var visits int
				h.do(func() { visits = h.w.componentCacheVisits - visits0 })
				if renders != renders0 {
					t.Fatalf("%s/%d triggered root Render: %d -> %d", mode, count, renders0, renders)
				}
				if baselineBuilt < 0 {
					baselineBuilt = metric.Built
					baselineVisits = visits
				} else if metric.Built != baselineBuilt || visits != baselineVisits {
					t.Fatalf("%s/%d scaled with tree size: built=%d (want %d) visits=%d (want %d)",
						mode, count, metric.Built, baselineBuilt, visits, baselineVisits)
				}
			})
		}
	}
}

func TestDerivedModelNoopAndCutoffMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	m := NewModel(func(it dmItem) string { return it.id },
		dmItem{id: "a", name: "Alpha", score: 5},
		dmItem{id: "b", name: "Beta", score: 20},
		dmItem{id: "c", name: "Gamma", score: 30},
	)
	var minV Value[int]
	minV.Set(10)
	var descV Value[bool]
	fm := FilterModel(m, func(at ReadContext, it dmItem) bool { return it.score >= minV.Get(at) })
	sm := SortModel(fm, func(at ReadContext, a, b dmItem) int {
		if descV.Get(at) {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(a.score, b.score)
	})

	h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			ForEach(sm, func(_ *Cx, it dmItem) Element {
				return Text(fmt.Sprintf("%s:%d", it.name, it.score)).ID("lbl")
			}),
		)
	}}}, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)

	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })

	// 1. Mutating filtered-out item staying filtered-out emits 0 frames.
	h.Run(func(*App) { m.SetByKey("a", dmItem{id: "a", name: "Alpha2", score: 8}) })
	if frames := drainFrameMetrics(h, rec); len(frames) != 0 {
		t.Fatalf("filtered-out update produced frames: %+v", frames)
	}

	// 2. Predicate change cutting off to identical output emits 0 frames.
	h.Run(func(*App) { minV.Set(15) })
	if frames := drainFrameMetrics(h, rec); len(frames) != 0 {
		t.Fatalf("cutoff predicate change produced frames: %+v", frames)
	}

	// 3. Source Swap of unequal items does NOT alter SortModel order -> 0 frames.
	h.Run(func(*App) { m.Swap(1, 2) })
	if frames := drainFrameMetrics(h, rec); len(frames) != 0 {
		t.Fatalf("unequal Swap under SortModel produced frames: %+v", frames)
	}
}

func TestDerivedModelOperationsComplexityProof(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	// Part 1: FilterModel unchanged/filtered-out single-row updates MUST be strict O(1):
	// zero RB tree traversals (treeSteps == 0) and exact 1 match predicate call regardless of N.
	for _, count := range []int{300, 3000, 30000} {
		items := make([]dmItem, count)
		for i := range count {
			items[i] = dmItem{id: fmt.Sprintf("f%d", i), score: (i + 1) * 10}
		}
		items[1].score = -10 // stays filtered out
		m := NewModel(func(it dmItem) string { return it.id }, items...)
		matches := 0
		steps := 0
		fm := FilterModel(m, func(_ ReadContext, it dmItem) bool {
			matches++
			return it.score > 0
		})
		fm.core.stepCounter = &steps
		_ = fm.Len()

		// 1a. Filtered-out row staying filtered-out: O(1), 0 tree steps, 1 match.
		matches, steps = 0, 0
		m.SetByKey("f1", dmItem{id: "f1", name: "still-out", score: -20})
		_ = fm.Len()
		if steps != 0 || matches != 1 {
			t.Fatalf("FilterModel/N=%d filtered-out update not O(1): treeSteps=%d matches=%d", count, steps, matches)
		}

		// 1b. Included row staying included with content update: O(1), 0 tree steps, 1 match.
		matches, steps = 0, 0
		m.SetByKey("f5", dmItem{id: "f5", name: "still-in", score: 65})
		_ = fm.Len()
		if steps != 0 || matches != 1 {
			t.Fatalf("FilterModel/N=%d included-staying-in update not O(1): treeSteps=%d matches=%d", count, steps, matches)
		}
	}

	// Part 2: SortModel full-span repositioning total cost (including tree lookups/rotations,
	// rank calculations, order relabels, compare callbacks, and delta construction/publication)
	// scales as O(log n) in a live reactive application without O(n) UI loops masking it.
	var steps300, steps3000, steps30000 int
	for _, count := range []int{300, 3000, 30000} {
		items := make([]dmItem, count)
		for i := range count {
			items[i] = dmItem{id: fmt.Sprintf("s%d", i), score: (i + 1) * 10}
		}
		m := NewModel(func(it dmItem) string { return it.id }, items...)
		cmps := 0
		steps := 0
		sm := SortModel(m, func(_ ReadContext, a, b dmItem) int {
			return cmp.Compare(a.score, b.score)
		})
		sm.core.cmpCounter = &cmps
		sm.core.stepCounter = &steps

		// Subscribe via reactive Count + ByKey + structSrc so stabilizeDerived runs full
		// applySortIncremental, tree reposition, rank computation, and delta publication.
		h := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
			cnt := sm.Count(cx)
			s0, _ := sm.ByKey(cx, "s0")
			sm.core.notifier.trackSource(cx, &sm.core.notifier.structSrc, nil)
			return Text(fmt.Sprintf("%d:%d", cnt, s0.score)).ID("txt")
		}}}, HeadlessOptions{Width: 400, Height: 400})

		steps, cmps = 0, 0
		seqBefore := sm.core.notifier.logSeq
		h.Run(func(*App) {
			// Move first element across the entire sorted order past the tail.
			m.Set(0, dmItem{id: "s0", name: "tail", score: (count + 10) * 10})
		})
		noErrors(t, h)
		deltas, _, deltaOK := sm.core.notifier.deltasSince(seqBefore)
		if !deltaOK || len(deltas) != 1 || deltas[0].kind != modelDeltaMove || deltas[0].index != 0 || deltas[0].count != count-1 {
			h.Close()
			t.Fatalf("SortModel/N=%d unexpected emitted delta: ok=%v deltas=%+v", count, deltaOK, deltas)
		}
		h.Close()

		t.Logf("SortModel/N=%d reposition totalSteps=%d (cmps=%d)", count, steps, cmps)
		if count == 300 {
			steps300 = steps
		} else if count == 3000 {
			steps3000 = steps
		} else if count == 30000 {
			steps30000 = steps
		}
		// Upper bound well within O(log n): even counting every tree walk, rotation, rank,
		// and compare callback together, single reposition on 30,000 rows stays small (< 200 ops).
		if steps == 0 || steps > 200 {
			t.Fatalf("SortModel/N=%d reposition steps=%d (cmps=%d) exceeded O(log n) bound", count, steps, cmps)
		}
	}
	// Scaling factor from N=300 (log2≈8.23) to N=30000 (log2≈14.87): theoretical ~1.81x (must stay <= 2.5x).
	if steps3000 < steps300 || float64(steps30000) > float64(steps300)*2.5 {
		t.Fatalf("SortModel total steps did not scale as O(log n): N=300->%d N=3000->%d N=30000->%d",
			steps300, steps3000, steps30000)
	}
}
