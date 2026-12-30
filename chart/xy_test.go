package chart_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type wrappedGrid struct {
	*chart.GridLayer
}

type wrappedValueLayer struct {
	chart.Layer
}

func newHeadlessVerify(t *testing.T, root core.Element, extra ...dev.HeadlessOption) *dev.Headless {
	t.Helper()
	opts := make([]dev.HeadlessOption, 0, len(extra)+2)
	opts = append(opts, dev.WithSize(480, 260), dev.WithVerifyIncremental(true))
	opts = append(opts, extra...)
	h := dev.NewHeadless(root, opts...)
	t.Cleanup(h.Close)
	return h
}

func mustVerifyIncremental(t *testing.T, h *dev.Headless) {
	t.Helper()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestXYLayerTypedNilNoReflect(t *testing.T) {
	// Exercise nil-receiver safety on every Layer type, Series, XYChart, and zero Scales.
	var (
		nilGrid   *chart.GridLayer
		nilAxis   *chart.AxisLayer
		nilLines  *chart.LinesLayer
		nilAreas  *chart.AreasLayer
		nilBars   *chart.BarsLayer
		nilPoints *chart.PointsLayer
		nilDraw   *chart.DrawLayer
		nilSeries *chart.Series
		nilChart  *chart.XYChart
	)
	if nilGrid.X().Y() != nil {
		t.Fatal("nil GridLayer chain returned non-nil")
	}
	if nilAxis.Ticks(4).TickValues(1).TickTimes(time.Now()).Format(nil).TimeFormat(nil).Rule() != nil {
		t.Fatal("nil AxisLayer chain returned non-nil")
	}
	if nilLines.Curve(chart.Monotone).LineWidth(2).Points().NoPoints().PointSize(3) != nil {
		t.Fatal("nil LinesLayer chain returned non-nil")
	}
	if nilAreas.Curve(chart.Step).FillOpacity(0.5).Gradient().BaselineBottom().GradientInArea() != nil {
		t.Fatal("nil AreasLayer chain returned non-nil")
	}
	if nilBars.Until(nil).Radius(2) != nil {
		t.Fatal("nil BarsLayer chain returned non-nil")
	}
	if nilPoints.Size(4) != nil {
		t.Fatal("nil PointsLayer chain returned non-nil")
	}
	if nilSeries.Color(core.Black) != nil || nilSeries.Name() != "" {
		t.Fatal("nil Series methods failed nil-safety")
	}
	if nilChart.ID("x").ScopeID("s").Key("k").GlobalKey(core.NewGlobalKey()).Private().
		XTime(nil).XValues(nil).XCategories(nil).
		XTimeDomain(time.Time{}, time.Time{}).XDomain(0, 1).YDomain(0, 1).
		YMin(0).YFromZero().YInclude(1).Height(100).FillHeight().
		Padding(1, 1, 1, 1).Legend(chart.Top).Colors(core.Black).
		XFormat(nil).XTimeFormat(nil).YFormat(nil).OnClick(nil).OnBrush(nil).Title("t").Label("l").
		Layers().Add().Curve(chart.Linear).LineWidth(1).Points().NoPoints().
		PointSize(1).FillOpacity(0.5).Gradient().BarRadius(1).Until(nil).Area().
		Element() != nil {
		t.Fatal("nil XYChart chain or Element returned non-nil")
	}

	var zeroScales chart.Scales
	if zeroScales.Left() != 0 || zeroScales.Right() != 0 || zeroScales.Top() != 0 || zeroScales.Bottom() != 0 ||
		zeroScales.X(1) != 0 || zeroScales.XTime(time.Unix(0, 0)) != 0 || zeroScales.Y(1) != 0 ||
		zeroScales.InvertX(10) != 0 || zeroScales.InvertY(10) != 0 {
		t.Fatal("zero Scales returned unexpected non-zero value")
	}
	if bx, bw := zeroScales.Band(0); bx != 0 || bw != 0 {
		t.Fatalf("zero Scales.Band(0) = (%v, %v), want (0, 0)", bx, bw)
	}

	// Pass untyped nil and all 7 typed-nil concrete built-in layers to Layers and Add.
	s := chart.S("cpu", []float64{10, 20, 30})
	drawCalled := 0
	inputLayers := []chart.Layer{
		nil,
		nilGrid,
		nilAxis,
		nilLines,
		chart.Grid().Y(),
		chart.AxisLeft(),
		chart.Lines(s),
	}
	c := chart.XY().
		ID("typed-nil-chart").
		Title("Typed Nil Safe").
		Layers(inputLayers...).
		Add(nil, nilAreas, nilBars, nilPoints, nilDraw, chart.Draw(func(_ *core.Painter, sc chart.Scales) {
			drawCalled++
			if sc.Right() <= sc.Left() || sc.Bottom() <= sc.Top() {
				t.Errorf("invalid plot bounds: L=%v R=%v T=%v B=%v", sc.Left(), sc.Right(), sc.Top(), sc.Bottom())
			}
		}))

	// Calling Layers must not mutate the caller's slice.
	if inputLayers[0] != nil || inputLayers[1] != nilGrid {
		t.Fatal("Layers mutated caller input slice")
	}

	h := newHeadlessVerify(t, core.Column(
		c.Element(),
		chart.XY().
			ID("typed-nil-all7").
			XCategories([]string{"a", "b", "c"}).
			Height(60).
			Layers(chart.Areas(s), chart.Bars(s), chart.Points(s)).
			Element(),
	).Style(core.NewStyle().WidthFull().Build()))
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if drawCalled == 0 {
		t.Fatal("DrawLayer callback was not invoked")
	}
	node, ok := h.Find("typed-nil-chart")
	if !ok {
		t.Fatal("expected chart node by ID")
	}
	if node.Role() != chart.RoleChart || node.Label() != "Typed Nil Safe" {
		t.Fatalf("unexpected semantics: role=%q label=%q", node.Role(), node.Label())
	}
	if !strings.Contains(node.Value(), "1 series (cpu), 3 points") {
		t.Fatalf("unexpected summary: %q", node.Value())
	}
	mustVerifyIncremental(t, h)
}

func TestXYRejectsEmbeddedLayerWrappers(t *testing.T) {
	cases := []struct {
		name     string
		viaAdd   bool
		badLayer chart.Layer
		wantType string
	}{
		{
			name:     "non_nil_embedded_pointer_via_layers",
			badLayer: &wrappedGrid{GridLayer: chart.Grid()},
			wantType: "*chart_test.wrappedGrid",
		},
		{
			name:     "typed_nil_embedded_pointer_via_add",
			viaAdd:   true,
			badLayer: (*wrappedGrid)(nil),
			wantType: "*chart_test.wrappedGrid",
		},
		{
			name:     "value_embedded_wrapper_via_layers",
			badLayer: wrappedValueLayer{Layer: chart.Grid()},
			wantType: "chart_test.wrappedValueLayer",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recovered := core.NewState(false)
			var caughtErr error

			root := core.Func(func(cx *core.Cx) core.Element {
				fixed := recovered.Get(cx)
				return core.ErrorBoundary(
					func(_ *core.Cx) core.Element {
						if fixed {
							return chart.Line(chart.S("ok", []float64{1, 2})).ID("recovered-chart").Element()
						}
						if tc.viaAdd {
							return chart.Line(chart.S("bad", []float64{1, 2})).ID("bad-chart").Add(tc.badLayer).Element()
						}
						return chart.XY().ID("bad-chart").Layers(tc.badLayer).Element()
					},
					func(err error, _ func()) core.Element {
						caughtErr = err
						return core.Text(err.Error()).ID("fallback")
					},
				).ResetKey(fixed)
			})

			h := newHeadlessVerify(t, root)
			if caughtErr == nil {
				t.Fatal("expected ErrorBoundary to catch unknown wrapped layer error")
			}
			msg := caughtErr.Error()
			if !strings.Contains(msg, tc.wantType) {
				t.Fatalf("error %q does not contain caller type %q", msg, tc.wantType)
			}
			if strings.Contains(msg, "invalidLayer") {
				t.Fatalf("error %q leaked internal invalidLayer type name", msg)
			}
			if _, ok := h.Find("bad-chart"); ok {
				t.Fatal("failed chart ID must not remain active in semantic tree")
			}
			if _, ok := h.Find("fallback"); !ok {
				t.Fatal("expected fallback node")
			}
			mustVerifyIncremental(t, h)

			// Recover via ResetKey and confirm valid chart mounts cleanly.
			h.Run(func(_ *core.App) {
				recovered.Set(true)
			})
			node, ok := h.Find("recovered-chart")
			if !ok || node.Role() != chart.RoleChart {
				t.Fatalf("recovered chart missing or wrong role: ok=%v role=%q", ok, node.Role())
			}
			if _, ok := h.Find("fallback"); ok {
				t.Fatal("fallback should be gone after ResetKey recovery")
			}
			mustVerifyIncremental(t, h)
		})
	}
}

func TestXYSnapshotPreservesSharedSeriesIdentityAndFreezesMutations(t *testing.T) {
	t.Run("shared_series_pointer_deduplicates_and_distinct_pointers_stay_separate", func(t *testing.T) {
		shared := chart.S("latency", []float64{12, 24, 36}).Color(core.RGB(0x11aa22))
		dup1 := chart.S("dup", []float64{1, 2})
		dup2 := chart.S("dup", []float64{1, 2})

		root := core.Column(
			chart.Line(shared).ID("shared-chart").Legend(chart.Bottom).Add(chart.Points(shared)).Element(),
			chart.XY().ID("distinct-chart").Layers(chart.Lines(dup1), chart.Points(dup2)).Element(),
		).Style(core.NewStyle().WidthFull().Build())
		h := newHeadlessVerify(t, root)

		sharedNode, ok := h.Find("shared-chart")
		if !ok {
			t.Fatal("shared-chart not found")
		}
		if !strings.Contains(sharedNode.Value(), "1 series (latency)") {
			t.Fatalf("expected shared *Series to deduplicate to 1 series, got %q", sharedNode.Value())
		}

		distinctNode, ok := h.Find("distinct-chart")
		if !ok {
			t.Fatal("distinct-chart not found")
		}
		if !strings.Contains(distinctNode.Value(), "2 series (dup, dup)") {
			t.Fatalf("expected distinct *Series pointers to remain 2 series, got %q", distinctNode.Value())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("post_element_mutations_do_not_affect_frozen_snapshot", func(t *testing.T) {
		t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		t1 := t0.Add(time.Hour)
		t2 := t1.Add(time.Hour)
		fmtHHMM := func(tm time.Time) string { return tm.UTC().Format("15:04") }
		wantTicks := []time.Time{t0, t1}

		assertTimesEqual := func(label string, got, want []time.Time) {
			t.Helper()
			if len(got) != len(want) {
				t.Fatalf("%s: tick count = %d (%v), want %d (%v)", label, len(got), got, len(want), want)
			}
			for i := range want {
				if !got[i].Equal(want[i]) {
					t.Fatalf("%s: tick[%d] = %v, want %v (all=%v)", label, i, got[i], want[i], got)
				}
			}
		}

		type scalesSnap struct {
			painted                  bool
			left, right, top, bottom float32
			y50, xT0, xT2            float32
		}

		vals := []float64{10, 20}
		times := []time.Time{t0, t1}
		ends := []time.Time{t1, t2}
		yInc := []float64{50}
		cols := []core.Color{core.RGB(0x224466)}
		tickTimes := []time.Time{t0, t1}
		tickVals := []float64{0, 25, 50}

		var frozenTickTimes []time.Time
		var baseTickTimes []time.Time

		s := chart.S("reqs", vals)
		bars := chart.Bars(s).Until(ends)
		leftAxis := chart.AxisLeft().Ticks(5).TickValues(tickVals...)
		bottomAxis := chart.AxisBottom().TickTimes(tickTimes...).TimeFormat(func(tm time.Time) string {
			frozenTickTimes = append(frozenTickTimes, tm)
			return fmtHHMM(tm)
		})

		var frozenSc scalesSnap
		builder := chart.XY().
			ScopeID("frozen").
			ID("frozen-chart").
			Title("Frozen Title").
			Height(200).
			Legend(chart.Bottom).
			XTime(times).
			XTimeFormat(fmtHHMM).
			YInclude(10, 25).
			YInclude(yInc...).
			Colors(cols...).
			Layers(leftAxis, bottomAxis, bars, chart.Draw(func(_ *core.Painter, sc chart.Scales) {
				frozenSc = scalesSnap{
					painted: true,
					left:    sc.Left(),
					right:   sc.Right(),
					top:     sc.Top(),
					bottom:  sc.Bottom(),
					y50:     sc.Y(50),
					xT0:     sc.XTime(t0),
					xT2:     sc.XTime(t2),
				}
			}))

		frozenElem := builder.Element()

		// Construct an identical unmutated baseline chart for direct comparison.
		var baseSc scalesSnap
		baseElem := chart.XY().
			ScopeID("base").
			ID("base-chart").
			Title("Frozen Title").
			Height(200).
			Legend(chart.Bottom).
			XTime([]time.Time{t0, t1}).
			XTimeFormat(fmtHHMM).
			YInclude(10, 25).
			YInclude(50).
			Colors(core.RGB(0x224466)).
			Layers(
				chart.AxisLeft().Ticks(5).TickValues(0, 25, 50),
				chart.AxisBottom().TickTimes(t0, t1).TimeFormat(func(tm time.Time) string {
					baseTickTimes = append(baseTickTimes, tm)
					return fmtHHMM(tm)
				}),
				chart.Bars(chart.S("reqs", []float64{10, 20})).Until([]time.Time{t1, t2}),
				chart.Draw(func(_ *core.Painter, sc chart.Scales) {
					baseSc = scalesSnap{
						painted: true,
						left:    sc.Left(),
						right:   sc.Right(),
						top:     sc.Top(),
						bottom:  sc.Bottom(),
						y50:     sc.Y(50),
						xT0:     sc.XTime(t0),
						xT2:     sc.XTime(t2),
					}
				}),
			).Element()

		// Render once before caller mutations and verify consumed bottom-axis TickTimes.
		hBefore := newHeadlessVerify(t, core.Column(frozenElem, baseElem).Style(core.NewStyle().WidthFull().Build()), dev.WithSize(480, 480))
		assertTimesEqual("pre-mutation frozen TickTimes", frozenTickTimes, wantTicks)
		assertTimesEqual("pre-mutation baseline TickTimes", baseTickTimes, wantTicks)
		mustVerifyIncremental(t, hBefore)

		// Mutate every caller-owned slice, layer, series, and builder field after Element().
		vals[0] = 9999
		vals[1] = 8888
		times[0] = t0.Add(24 * time.Hour)
		ends[0] = t0.Add(48 * time.Hour)
		yInc[0] = 5000
		builder.YInclude(5000)
		cols[0] = core.RGB(0xff0000)
		tickTimes[0] = t0.Add(72 * time.Hour)
		tickVals[2] = 999999
		s.Color(core.RGB(0x00ff00))
		bars.Until([]time.Time{t0.Add(96 * time.Hour)})
		leftAxis.TickValues(100000, 200000, 300000)
		bottomAxis.TickTimes(t0.Add(96 * time.Hour))
		builder.Title("Mutated Title").Height(600).XCategories([]string{"mutated"})

		// Mount the same frozenElem in a fresh Headless after all mutations so
		// resolve -> layout -> draw runs from scratch against the frozen snapshot.
		frozenTickTimes = nil
		baseTickTimes = nil
		frozenSc = scalesSnap{}
		baseSc = scalesSnap{}

		tick := core.NewState(0)
		sibling := core.Func(func(cx *core.Cx) core.Element {
			return core.Text(fmt.Sprintf("tick=%d", tick.Get(cx)))
		})
		root := core.Column(sibling, frozenElem, baseElem).Style(core.NewStyle().WidthFull().Build())
		h := newHeadlessVerify(t, root, dev.WithSize(480, 480))
		if !frozenSc.painted || !baseSc.painted {
			t.Fatalf("expected both charts to paint: frozen=%v base=%v", frozenSc.painted, baseSc.painted)
		}
		assertTimesEqual("post-mutation frozen TickTimes", frozenTickTimes, wantTicks)
		assertTimesEqual("post-mutation baseline TickTimes", baseTickTimes, wantTicks)

		node, ok := h.Find("frozen/frozen-chart")
		if !ok {
			t.Fatal("frozen/frozen-chart not found")
		}
		baseNode, ok := h.Find("base/base-chart")
		if !ok {
			t.Fatal("base/base-chart not found")
		}
		if node.Label() != "Frozen Title" {
			t.Fatalf("title mutated after Element(): got %q", node.Label())
		}
		if node.Value() != baseNode.Value() {
			t.Fatalf("frozen summary diverged from unmutated baseline:\n got  %q\n want %q", node.Value(), baseNode.Value())
		}
		if !strings.Contains(node.Value(), "min 10, max 20, latest 20") {
			t.Fatalf("series values mutated after Element(): got %q", node.Value())
		}
		if !strings.Contains(node.Value(), "10:00") || !strings.Contains(node.Value(), "12:00") {
			t.Fatalf("frozen time range mutated after Element(): got %q", node.Value())
		}

		// yInclude=[10,25,50] must keep Y(50) at the top of the plot area, not scaled to 5000.
		if math.Abs(float64(frozenSc.y50-frozenSc.top)) > 1 {
			t.Fatalf("yInclude mutated: y50=%v top=%v bottom=%v", frozenSc.y50, frozenSc.top, frozenSc.bottom)
		}
		// times/ends/bars.Until must keep XTime(t0) at left and XTime(t2) at right.
		if math.Abs(float64(frozenSc.xT0-frozenSc.left)) > 1 || math.Abs(float64(frozenSc.xT2-frozenSc.right)) > 1 {
			t.Fatalf("time domain mutated: xT0=%v (left=%v), xT2=%v (right=%v)", frozenSc.xT0, frozenSc.left, frozenSc.xT2, frozenSc.right)
		}
		// Axis TickValues / TickTimes must match unmutated baseline plot box exactly.
		if frozenSc != baseSc {
			t.Fatalf("frozen plot scales diverged from unmutated baseline:\n got  %+v\n want %+v", frozenSc, baseSc)
		}

		// Colors and Series.Color mutations must not affect frozen legend swatch color (0x224466).
		frozenSwatch, err := dev.InspectPath(h, "frozen/frozen-chart/legend/~div[1]")
		if err != nil {
			t.Fatalf("InspectPath frozen swatch failed: %v", err)
		}
		baseSwatch, err := dev.InspectPath(h, "base/base-chart/legend/~div[1]")
		if err != nil {
			t.Fatalf("InspectPath base swatch failed: %v", err)
		}
		wantColor := core.RGB(0x224466).Resolve(core.LightTheme())
		if frozenSwatch.Style.Background != wantColor || frozenSwatch.Style.Background != baseSwatch.Style.Background {
			t.Fatalf("frozen swatch color mutated: got=%+v base=%+v want=%+v", frozenSwatch.Style.Background, baseSwatch.Style.Background, wantColor)
		}

		frozenTickTimes = nil
		baseTickTimes = nil
		h.Run(func(_ *core.App) { tick.Set(1) })
		assertTimesEqual("frame2 frozen TickTimes", frozenTickTimes, wantTicks)
		assertTimesEqual("frame2 baseline TickTimes", baseTickTimes, wantTicks)
		if frozenSc != baseSc {
			t.Fatalf("frozen chart scale drifted across frames: got=%+v want=%+v", frozenSc, baseSc)
		}
		mustVerifyIncremental(t, h)
	})
}

func TestXYTickTimesImmutable(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t1.Add(time.Hour)
	want := []time.Time{t0, t1}

	ticks := []time.Time{t0, t1}
	var gotFrozen, gotBase []time.Time
	axis := chart.AxisBottom().TickTimes(ticks...).TimeFormat(func(tm time.Time) string {
		gotFrozen = append(gotFrozen, tm)
		return tm.UTC().Format("15:04")
	})
	baseAxis := chart.AxisBottom().TickTimes(t0, t1).TimeFormat(func(tm time.Time) string {
		gotBase = append(gotBase, tm)
		return tm.UTC().Format("15:04")
	})

	frozenEl := chart.XY().
		XTime([]time.Time{t0, t2}).
		Height(120).
		Layers(axis, chart.Lines(chart.S("s", []float64{1, 2}))).
		Element()
	baseEl := chart.XY().
		XTime([]time.Time{t0, t2}).
		Height(120).
		Layers(baseAxis, chart.Lines(chart.S("s", []float64{1, 2}))).
		Element()

	assertTicks := func(phase string) {
		t.Helper()
		if len(gotFrozen) != len(want) || len(gotBase) != len(want) {
			t.Fatalf("%s: tick len frozen=%d (%v) base=%d (%v) want=%d", phase, len(gotFrozen), gotFrozen, len(gotBase), gotBase, len(want))
		}
		for i := range want {
			if !gotFrozen[i].Equal(want[i]) || !gotFrozen[i].Equal(gotBase[i]) {
				t.Fatalf("%s: tick[%d] frozen=%v base=%v want=%v", phase, i, gotFrozen[i], gotBase[i], want[i])
			}
		}
	}

	hBefore := newHeadlessVerify(t, core.Column(frozenEl, baseEl).Style(core.NewStyle().WidthFull().Build()), dev.WithSize(400, 260))
	assertTicks("before mutation")
	mustVerifyIncremental(t, hBefore)

	ticks[0] = t0.Add(72 * time.Hour)
	axis.TickTimes(t0.Add(96 * time.Hour))

	gotFrozen, gotBase = nil, nil
	hAfter := newHeadlessVerify(t, core.Column(frozenEl, baseEl).Style(core.NewStyle().WidthFull().Build()), dev.WithSize(400, 260))
	assertTicks("after mutation")
	mustVerifyIncremental(t, hAfter)
}

func TestXYIdentityKeyAndGlobalKeyOwnedByComponentShell(t *testing.T) {
	t.Run("key_reorder_and_explicit_empty_key", func(t *testing.T) {
		swapped := core.NewState(false)
		root := core.Func(func(cx *core.Cx) core.Element {
			a := chart.Line(chart.S("a", []float64{1, 2})).ID("chart-a").Key("ka").Height(80).Element()
			b := chart.Line(chart.S("b", []float64{3, 4})).ID("chart-b").Key("").Height(80).Element()
			if swapped.Get(cx) {
				return core.Column(b, a).Style(core.NewStyle().WidthFull().Build())
			}
			return core.Column(a, b).Style(core.NewStyle().WidthFull().Build())
		})
		h := newHeadlessVerify(t, root)
		na1, ok := h.Find("chart-a")
		if !ok {
			t.Fatal("chart-a missing")
		}
		nb1, ok := h.Find("chart-b")
		if !ok {
			t.Fatal("chart-b missing")
		}
		mustVerifyIncremental(t, h)

		h.Run(func(_ *core.App) { swapped.Set(true) })
		na2, ok := h.Find("chart-a")
		if !ok || na2.NodeID() != na1.NodeID() {
			t.Fatalf("chart-a NodeID changed across keyed reorder: %v -> %v", na1.NodeID(), na2.NodeID())
		}
		nb2, ok := h.Find("chart-b")
		if !ok || nb2.NodeID() != nb1.NodeID() {
			t.Fatalf("chart-b with explicit empty Key(\"\") NodeID changed across reorder: %v -> %v", nb1.NodeID(), nb2.NodeID())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("global_key_migrates_across_parents", func(t *testing.T) {
		gk := core.NewGlobalKey()
		inRight := core.NewState(false)
		root := core.Func(func(cx *core.Cx) core.Element {
			ch := chart.Line(chart.S("m", []float64{2, 5})).ID("migrating").GlobalKey(gk).Height(90).Element()
			paneStyle := core.NewStyle().Grow(1).MinWidth(0).Build()
			if inRight.Get(cx) {
				return core.Row(core.Div().ID("left").Style(paneStyle), core.Column(ch).ID("right").Style(paneStyle)).Style(core.NewStyle().WidthFull().Build())
			}
			return core.Row(core.Column(ch).ID("left").Style(paneStyle), core.Div().ID("right").Style(paneStyle)).Style(core.NewStyle().WidthFull().Build())
		})
		h := newHeadlessVerify(t, root)
		before, ok := h.Find("migrating")
		if !ok {
			t.Fatal("migrating chart missing before move")
		}
		mustVerifyIncremental(t, h)

		h.Run(func(_ *core.App) { inRight.Set(true) })
		after, ok := h.Find("migrating")
		if !ok {
			t.Fatal("migrating chart missing after move")
		}
		if after.NodeID() != before.NodeID() {
			t.Fatalf("GlobalKey chart did not preserve inner NodeID across reparent: %v -> %v", before.NodeID(), after.NodeID())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("id_scope_private_redaction_and_readonly_legend", func(t *testing.T) {
		root := chart.Line(chart.S("secret-a", []float64{10, 42}), chart.S("secret-b", []float64{5, 15})).
			ScopeID("finance").
			ID("revenue").
			Title("Confidential Revenue").
			Legend(chart.Bottom).
			Private().
			Element()

		h := newHeadlessVerify(t, root)
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors: %v", errs)
		}
		node, ok := h.Find("finance/revenue")
		if !ok {
			t.Fatal("expected scoped chart node finance/revenue")
		}
		if node.Role() != chart.RoleChart {
			t.Fatalf("role = %q, want %q", node.Role(), chart.RoleChart)
		}
		if !node.Private() {
			t.Fatal("expected Private() == true on inner RoleChart node")
		}
		if node.Label() != "Confidential Revenue" || !strings.Contains(node.Value(), "secret-a") {
			t.Fatalf("unexpected unredacted label/value: %q / %q", node.Label(), node.Value())
		}

		// Redacted semantic tree must strip private label and summary value on the same node.
		redNode, ok := h.SemanticTree().Redacted().Find("finance/revenue")
		if !ok {
			t.Fatal("expected finance/revenue node in redacted tree")
		}
		if redNode.Label() != "" || redNode.Value() != "" {
			t.Fatalf("Redacted() leaked private chart data: label=%q value=%q", redNode.Label(), redNode.Value())
		}

		// Verify interactive XY legend items expose toggle-button semantics with Checked=true,
		// while read-only pie legends stay non-interactive.
		leg0, ok := h.Find("finance/revenue/legend/0")
		if !ok || leg0.Role() != core.RoleButton || leg0.Label() != "secret-a" || leg0.Checked() != core.TriStateTrue {
			t.Fatalf("expected interactive legend button finance/revenue/legend/0: ok=%v role=%q label=%q checked=%v",
				ok, leg0.Role(), leg0.Label(), leg0.Checked())
		}
		leg1, ok := h.Find("finance/revenue/legend/1")
		if !ok || leg1.Role() != core.RoleButton || leg1.Label() != "secret-b" || leg1.Checked() != core.TriStateTrue {
			t.Fatalf("expected interactive legend button finance/revenue/legend/1: ok=%v role=%q label=%q checked=%v",
				ok, leg1.Role(), leg1.Label(), leg1.Checked())
		}

		info, err := dev.InspectPath(h, "finance/revenue")
		if err != nil {
			t.Fatalf("InspectPath failed: %v", err)
		}
		if !info.Private || info.Style.Cursor == core.CursorPointer {
			t.Fatalf("unexpected inspect info: private=%v cursor=%v", info.Private, info.Style.Cursor)
		}
		if bareInfo, err := dev.Inspect(h, "revenue"); err != nil || bareInfo.NodeID != info.NodeID {
			t.Fatalf("Inspect(revenue) mismatch: err=%v bare=%v path=%v", err, bareInfo.NodeID, info.NodeID)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("two_anonymous_charts_have_zero_duplicate_ids", func(t *testing.T) {
		root := core.Column(
			chart.Line(chart.S("a", []float64{1, 2, 3})).Title("First").Legend(chart.Top).Height(100).Element(),
			chart.Area(chart.S("b", []float64{4, 5, 6})).Title("Second").Legend(chart.Bottom).Height(100).Element(),
		).Style(core.NewStyle().WidthFull().Build())
		h := newHeadlessVerify(t, root)
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("two anonymous charts produced errors (possible duplicate internal IDs): %v", errs)
		}
		mustVerifyIncremental(t, h)
	})
}
