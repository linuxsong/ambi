package chart_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/core"
)

var (
	customStringsA = chart.NewStrings(chart.Strings{
		XYSummary: func(s chart.XYSummary) string {
			return fmt.Sprintf("LOC_A:%d/%d:%s:%s", s.Points, s.Total, s.Series[0].Name, s.Series[0].Latest)
		},
		XYPoint: func(p chart.XYPoint) string {
			return "PT:" + p.X
		},
		PieSummary: func(p chart.PieSummary) string {
			return "PIE:" + p.Total
		},
		PieSlice: func(sl chart.SliceSummary) string {
			return "SLICE:" + sl.Name
		},
		Missing: "MISSING_A",
	})
	customStringsB = chart.NewStrings(chart.Strings{
		XYSummary: func(s chart.XYSummary) string {
			return fmt.Sprintf("LOC_B:%d:%s:%s", len(s.Series), s.Series[0].Name, s.Series[0].Min)
		},
		Missing: "MISSING_B",
	})
)

func TestChartStringsImmutableHandleIsolationAndOracle(t *testing.T) {
	t.Run("default_strings_value_isolation", func(t *testing.T) {
		s1 := chart.DefaultStrings()
		if s1.Missing != "–" {
			t.Fatalf("DefaultStrings().Missing = %q, want U+2013", s1.Missing)
		}
		if s1.XYSummary != nil || s1.XYPoint != nil || s1.PieSummary != nil || s1.PieSlice != nil {
			t.Fatal("DefaultStrings() template must leave formatter function fields nil")
		}
		// Mutating the returned value must not affect subsequent calls.
		s1.Missing = "MUTATED"
		s1.XYSummary = func(chart.XYSummary) string { return "mutated" }
		s2 := chart.DefaultStrings()
		if s2.Missing != "–" || s2.XYSummary != nil {
			t.Fatalf("DefaultStrings() was mutated: %+v", s2)
		}
	})

	t.Run("zero_empty_and_default_string_sets_are_equivalent", func(t *testing.T) {
		mode := core.NewState(0)
		root := core.Func(func(cx *core.Cx) core.Element {
			var set chart.StringSet
			switch mode.Get(cx) {
			case 0:
				set = chart.StringSet{}
			case 1:
				set = chart.NewStrings(chart.Strings{})
			default:
				set = chart.NewStrings(chart.DefaultStrings())
			}
			return chart.WithStrings(set,
				chart.Line(chart.S("s", []float64{math.NaN()})).ID("eq-chart").Element(),
			)
		})

		h := newHeadlessVerify(t, root)
		wantVal := "1 series (s), 1 points; s: min –, max –, latest –"
		for _, m := range []int{0, 1, 2} {
			h.Run(func(_ *core.App) { mode.Set(m) })
			node, ok := h.Find("eq-chart")
			if !ok {
				t.Fatalf("mode %d: eq-chart missing", m)
			}
			if node.Value() != wantVal {
				t.Fatalf("mode %d: value = %q, want %q", m, node.Value(), wantVal)
			}
			mustVerifyIncremental(t, h)
		}
	})

	t.Run("missing_only_inline_new_strings_passes_oracle", func(t *testing.T) {
		missing := core.NewState("N/A")
		root := core.Func(func(cx *core.Cx) core.Element {
			// Constructing Missing-only StringSet inline inside Func is valid and Oracle-clean.
			inline := chart.NewStrings(chart.Strings{Missing: missing.Get(cx)})
			return chart.WithStrings(inline,
				chart.Line(chart.S("m", []float64{math.NaN()})).ID("missing-chart").Element(),
			)
		})

		h := newHeadlessVerify(t, root)
		node, ok := h.Find("missing-chart")
		if !ok || !strings.Contains(node.Value(), "min N/A, max N/A, latest N/A") {
			t.Fatalf("expected N/A missing text, got ok=%v value=%q", ok, node.Value())
		}
		mustVerifyIncremental(t, h)

		h.Run(func(_ *core.App) { missing.Set("none") })
		node, ok = h.Find("missing-chart")
		if !ok || !strings.Contains(node.Value(), "min none, max none, latest none") {
			t.Fatalf("expected updated missing text, got ok=%v value=%q", ok, node.Value())
		}
		mustVerifyIncremental(t, h)

		// Empty Missing normalizes back to default U+2013.
		h.Run(func(_ *core.App) { missing.Set("") })
		node, ok = h.Find("missing-chart")
		if !ok || !strings.Contains(node.Value(), "min –, max –, latest –") {
			t.Fatalf("expected empty Missing to normalize to –, got ok=%v value=%q", ok, node.Value())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("state_switched_prebuilt_custom_handles_refresh_and_pass_oracle", func(t *testing.T) {
		locale := core.NewState(customStringsA)
		root := core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				chart.WithStrings(locale.Get(cx),
					chart.Line(chart.S("cpu", []float64{math.NaN()})).ID("scoped-chart").Height(90).Element(),
				),
				chart.Line(chart.S("mem", []float64{math.NaN()})).ID("outer-chart").Height(90).Element(),
			).Style(core.NewStyle().WidthFull().Build())
		})

		h := newHeadlessVerify(t, root)
		scoped, ok := h.Find("scoped-chart")
		if !ok || scoped.Value() != "LOC_A:1/1:cpu:MISSING_A" {
			t.Fatalf("initial scoped value = %q, want LOC_A:1/1:cpu:MISSING_A", scoped.Value())
		}
		outer, ok := h.Find("outer-chart")
		if !ok || !strings.Contains(outer.Value(), "min –") {
			t.Fatalf("outer chart should keep default strings, got %q", outer.Value())
		}
		mustVerifyIncremental(t, h)

		h.Run(func(_ *core.App) { locale.Set(customStringsB) })
		scoped, ok = h.Find("scoped-chart")
		if !ok || scoped.Value() != "LOC_B:1:cpu:MISSING_B" {
			t.Fatalf("switched scoped value = %q, want LOC_B:1:cpu:MISSING_B", scoped.Value())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("with_strings_on_nil_child_is_safe", func(t *testing.T) {
		h := newHeadlessVerify(t, core.Column(
			chart.WithStrings(customStringsA, nil),
			core.Text("ok").ID("alive"),
		))
		if _, ok := h.Find("alive"); !ok {
			t.Fatal("expected sibling text node")
		}
		mustVerifyIncremental(t, h)
	})
}
