//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
	"time"
)

type keySelectorMetricTree struct {
	Observed
	selected *Value[SelectedKey[int]]
	selector *KeySelector[int]
	rows     []Element
}

type keySelectorDirectRow struct {
	ComponentBase
	index    int
	selector *KeySelector[int]
}

func (r *keySelectorDirectRow) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.selector.IsSelected(cx, r.index))
}

type keySelectorDerivedRow struct {
	ComponentBase
	index    int
	selected *Derived[bool]
}

func (r *keySelectorDerivedRow) Build(cx *Cx) Element {
	return selectionBenchmarkRow(r.index, r.selected.Get(cx))
}

func newKeySelectorMetricTree(count, depth int, shared, initialEmpty bool) *keySelectorMetricTree {
	tree := &keySelectorMetricTree{selected: new(Value[SelectedKey[int]]), rows: make([]Element, count)}
	if !initialEmpty {
		tree.selected.Set(SelectedKey[int]{key: 0, present: true})
	}
	tree.selector = NewKeySelector(tree.selected)
	derive := func(key int) *Derived[bool] {
		current := Derive(func(at ReadContext) bool { return tree.selector.IsSelected(at, key) })
		for layer := 1; layer < depth; layer++ {
			input := current
			current = Derive(func(at ReadContext) bool { return input.Get(at) })
		}
		return current
	}
	var sharedSources [2]*Derived[bool]
	if shared {
		for key := range sharedSources {
			sharedSources[key] = derive(key)
		}
	}
	for i := range tree.rows {
		if depth == 0 {
			tree.rows[i] = &keySelectorDirectRow{index: i, selector: tree.selector}
			continue
		}
		var selected *Derived[bool]
		if shared {
			selected = sharedSources[i%len(sharedSources)]
		} else {
			selected = derive(i)
		}
		tree.rows[i] = &keySelectorDerivedRow{index: i, selected: selected}
	}
	return tree
}

func (v *keySelectorMetricTree) Render(*Cx) Element {
	col := observableColumn()
	for _, row := range v.rows {
		col.Child(row)
	}
	return observableTreeElement(col, false)
}

func TestKeySelectorRoutingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	modes := []struct {
		name   string
		depth  int
		shared bool
	}{
		{"direct", 0, false},
		{"per-row", 1, false},
		{"per-row-depth-three", 3, false},
		{"two-shared-keys-depth-three", 3, true},
	}

	for _, count := range []int{300, 3000, 30000} {
		for _, mode := range modes {
			t.Run(fmt.Sprintf("%s/%d", mode.name, count), func(t *testing.T) {
				tree := newKeySelectorMetricTree(count, mode.depth, mode.shared, false)
				h := headless(t, tree)
				noErrors(t, h)
				var recorder *metricsRecorder
				var counters keySelectorMetrics
				var elapsed time.Duration
				h.do(func() {
					recorder = h.w.enableMetrics()
					domain := h.w.app.values
					domain.derivedDomainMetrics.keySelector = &counters
					defer func() { domain.derivedDomainMetrics.keySelector = nil }()
					start := time.Now()
					tree.selected.Set(SelectedKey[int]{key: 1, present: true})
					h.w.produceFrame(true)
					elapsed = time.Since(start)
				})
				noErrors(t, h)
				m := oneFrameMetric(t, h, recorder)
				rebuilt := 0
				h.do(func() {
					for _, run := range recorder.DrainViews() {
						if run.Component {
							rebuilt += run.Runs
						}
					}
				})
				if counters[keySelectorKeyLookups] != 2 || counters[keySelectorInvalidations] != 2 {
					t.Fatalf("changed keys: lookups=%d, invalidations=%d",
						counters[keySelectorKeyLookups], counters[keySelectorInvalidations])
				}
				wantRebuilt := 2
				if mode.shared {
					wantRebuilt = count
				}
				if rebuilt != wantRebuilt || (mode.depth == 0 && m.Built != 7) {
					t.Fatalf("rebuilt=%d, Built=%d, want %d component rebuilds", rebuilt, m.Built, wantRebuilt)
				}
				for _, key := range []int{0, 1} {
					row := h.w.presented.byID.get(fmt.Sprintf("col/r%d", key))
					if row == nil || row.children[0].text != selectionBenchmarkLabel(key, key == 1) {
						t.Fatalf("wrong selection label for row %d", key)
					}
				}
				t.Logf("rows=%d mode=%s lookup=%d invalidated=%d mark-edges=%d upstream=%d downstream=%d rebuilt=%d Built=%d presented=%t elapsed=%s",
					count, mode.name, counters[keySelectorKeyLookups], counters[keySelectorInvalidations],
					counters[keySelectorMarkEdges], counters[keySelectorUpstreamComputes],
					m.DerivedComputes-counters[keySelectorUpstreamComputes], rebuilt, m.Built, m.Produced, elapsed)
			})
		}
	}

	t.Run("EmptySelectClearAndRoundTrip", func(t *testing.T) {
		tree := newKeySelectorMetricTree(300, 0, false, true)
		h := headless(t, tree)
		noErrors(t, h)
		measure := func(fn func()) (frameMetrics, keySelectorMetrics, int) {
			var recorder *metricsRecorder
			var counters keySelectorMetrics
			h.do(func() {
				recorder = h.w.enableMetrics()
				domain := h.w.app.values
				domain.derivedDomainMetrics.keySelector = &counters
				defer func() { domain.derivedDomainMetrics.keySelector = nil }()
				fn()
				h.w.produceFrame(true)
			})
			noErrors(t, h)
			frames := recorder.Drain()
			rebuilt := 0
			for _, run := range recorder.DrainViews() {
				if run.Component {
					rebuilt += run.Runs
				}
			}
			var fm frameMetrics
			if len(frames) != 0 {
				fm = frames[0]
			}
			return fm, counters, rebuilt
		}

		// Empty -> key 0: 1 lookup, 1 invalidation, 1 rebuilt.
		fm, c, rebuilt := measure(func() { tree.selected.Set(SelectedKey[int]{key: 0, present: true}) })
		if c[keySelectorKeyLookups] != 1 || c[keySelectorInvalidations] != 1 || rebuilt != 1 || !fm.Produced {
			t.Fatalf("empty->0: lookups=%d inv=%d rebuilt=%d produced=%t", c[keySelectorKeyLookups], c[keySelectorInvalidations], rebuilt, fm.Produced)
		}
		// 0 -> 1 -> 0 round trip in same frame: 0 lookups, 0 rebuilt, not produced.
		fm, c, rebuilt = measure(func() {
			tree.selected.Set(SelectedKey[int]{key: 1, present: true})
			tree.selected.Set(SelectedKey[int]{key: 0, present: true})
		})
		if c[keySelectorKeyLookups] != 0 || c[keySelectorInvalidations] != 0 || rebuilt != 0 || fm.Produced {
			t.Fatalf("round-trip: lookups=%d inv=%d rebuilt=%d produced=%t", c[keySelectorKeyLookups], c[keySelectorInvalidations], rebuilt, fm.Produced)
		}
		// Key 0 -> empty: 1 lookup, 1 invalidation, 1 rebuilt.
		fm, c, rebuilt = measure(func() { tree.selected.Set(SelectedKey[int]{}) })
		if c[keySelectorKeyLookups] != 1 || c[keySelectorInvalidations] != 1 || rebuilt != 1 || !fm.Produced {
			t.Fatalf("0->empty: lookups=%d inv=%d rebuilt=%d produced=%t", c[keySelectorKeyLookups], c[keySelectorInvalidations], rebuilt, fm.Produced)
		}
	})
}
