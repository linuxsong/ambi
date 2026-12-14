//go:build ambi_metrics

package ui

import (
	"fmt"
	"testing"
)

type modelBenchRowItem struct {
	id    string
	label string
	count int
}

func TestModelForEachScalingMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	for _, op := range []string{"RowUpdate", "HeadInsert"} {
		baselineBuilt := -1
		baselineVisits := -1
		for _, count := range []int{300, 3000, 30000} {
			t.Run(fmt.Sprintf("%s/%d", op, count), func(t *testing.T) {
				items := make([]modelBenchRowItem, count)
				for i := range count {
					items[i] = modelBenchRowItem{
						id:    fmt.Sprint("r", i),
						label: fmt.Sprint("row ", i),
						count: i * 7,
					}
				}
				m := NewModel(func(it modelBenchRowItem) string { return it.id }, items...)
				renders := 0
				root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
					renders++
					col := observableColumn().Child(ForEach(m, func(_ *Cx, it modelBenchRowItem) Element {
						return Div().ID("row").Row().Gap(8).
							Child(Text(it.label).Grow(1)).
							Child(Text(fmt.Sprint(it.count)))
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
					if op == "RowUpdate" {
						m.Set(5, modelBenchRowItem{id: "r5", label: "tick 1", count: 35})
					} else {
						m.Prepend(modelBenchRowItem{id: "new0", label: "inserted", count: 99})
					}
				})
				noErrors(t, h)
				metric := oneFrameMetric(t, h, rec)
				var visits int
				h.do(func() { visits = h.w.componentCacheVisits - visits0 })
				if renders != renders0 {
					t.Fatalf("%s/%d triggered root Render: %d -> %d", op, count, renders0, renders)
				}
				if baselineBuilt < 0 {
					baselineBuilt = metric.Built
					baselineVisits = visits
				} else if metric.Built != baselineBuilt || visits != baselineVisits {
					t.Fatalf("%s/%d scaled with tree size: built=%d (want %d) visits=%d (want %d)",
						op, count, metric.Built, baselineBuilt, visits, baselineVisits)
				}
			})
		}
	}
}

func TestModelForEachNoopAndCutoffMetrics(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	m := NewModel(func(it modelBenchRowItem) string { return it.id },
		modelBenchRowItem{id: "a", label: "alpha", count: 10},
		modelBenchRowItem{id: "b", label: "beta", count: 25},
	)
	bucket := Derive(func(at ReadContext) string {
		if it, ok := m.ByKey(at, "a"); ok {
			return fmt.Sprintf("b%d", it.count/10)
		}
		return ""
	})
	root := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().
			Child(ForEach(m, func(_ *Cx, it modelBenchRowItem) Element {
				return Text(it.label).ID("lbl")
			})).
			Child(TextFrom(bucket).ID("bucket"))
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	noErrors(t, h)

	var rec *metricsRecorder
	h.do(func() { rec = h.w.enableMetrics() })

	// 1) Identical pure-value Set is a complete no-op.
	h.Run(func(*App) { m.Set(0, modelBenchRowItem{id: "a", label: "alpha", count: 10}) })
	if frames := drainFrameMetrics(h, rec); len(frames) != 0 {
		t.Fatalf("identical pure-value Set produced frames: %+v", frames)
	}

	// 2) Update within same Derive bucket: only row a rebuilds; TextFrom(bucket) cutoff stays silent.
	h.Run(func(*App) { m.Set(0, modelBenchRowItem{id: "a", label: "alpha", count: 15}) })
	metric := oneFrameMetric(t, h, rec)
	if metric.Built == 0 {
		t.Fatal("expected single row build on count change")
	}

	// 3) Unwatched key change in a Derived+TextFrom-only view produces zero frames.
	m2 := NewModel(func(it modelBenchRowItem) string { return it.id },
		modelBenchRowItem{id: "a", label: "alpha", count: 10},
		modelBenchRowItem{id: "b", label: "beta", count: 25},
	)
	derivedA := Derive(func(at ReadContext) string {
		if it, ok := m2.ByKey(at, "a"); ok {
			return fmt.Sprintf("b%d", it.count/10)
		}
		return ""
	})
	hDerived := NewHeadless(&obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("only").Child(TextFrom(derivedA).ID("bucket"))
	}}}, HeadlessOptions{Width: 200, Height: 100})
	defer hDerived.Close()
	noErrors(t, hDerived)

	var recDerived *metricsRecorder
	hDerived.do(func() { recDerived = hDerived.w.enableMetrics() })
	hDerived.Run(func(*App) { m2.Set(1, modelBenchRowItem{id: "b", label: "beta2", count: 99}) })
	noErrors(t, hDerived)
	if frames := drainFrameMetrics(hDerived, recDerived); len(frames) != 0 {
		t.Fatalf("unwatched ByKey mutation produced frames: %+v", frames)
	}
}
