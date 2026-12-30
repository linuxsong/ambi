package chart_test

import (
	"bytes"
	"errors"
	"image"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

var testBaseTime = time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)

func makeMinuteTimes(start time.Time, n int) []time.Time {
	out := make([]time.Time, n)
	for i := range out {
		out[i] = start.Add(time.Duration(i) * time.Minute)
	}
	return out
}

func makeWave(n int, phase float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 50 + 30*math.Sin(float64(i)/float64(n)*9+phase) + 10*math.Sin(float64(i)*0.37+phase)
	}
	return out
}

func hoverAt(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  pt,
	})
	h.Settle()
}

func clickAtMod(h *dev.Headless, pt core.Point, mods core.Modifiers) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Modifiers: mods,
		Position:  pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerDown,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Modifiers: mods,
		Position:  pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerUp,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Modifiers: mods,
		Position:  pt,
	})
	h.Settle()
}

func nodeTexts(h *dev.Headless, path string) string {
	n, ok := h.Find(path)
	if !ok {
		return ""
	}
	var parts []string
	var walk func(s core.SemNode)
	walk = func(s core.SemNode) {
		if s.Role() == core.RoleText {
			parts = append(parts, s.Label())
		}
		for i := range s.ChildCount() {
			walk(s.Child(i))
		}
	}
	walk(n)
	return strings.Join(parts, "|")
}

func plotBounds(t *testing.T, h *dev.Headless, chartID string) core.Rect {
	t.Helper()
	info, err := dev.Inspect(h, "plot")
	if err != nil {
		// Fall back to canonical path when multiple charts exist.
		info, err = dev.InspectPath(h, chartID+"/plot")
		if err != nil {
			t.Fatalf("Inspect plot for %q failed: %v", chartID, err)
		}
	}
	return info.VisibleRect
}

func plotMidPointX(t *testing.T, h *dev.Headless, chartID string, fracX float32) core.Point {
	t.Helper()
	r := plotBounds(t, h, chartID)
	return core.Point{X: r.X + r.Width*fracX, Y: r.Y + r.Height*0.5}
}

func TestHoverTooltipAndHostRenderCount(t *testing.T) {
	// Disable incremental shadow-tree rebuilds while counting parent Func calls;
	// incremental equivalence is verified in the companion subtest below.
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	ts := makeMinuteTimes(testBaseTime, 5)
	parentBuilds := 0
	var lastSc chart.Scales
	root := core.Func(func(_ *core.Cx) core.Element {
		parentBuilds++
		return chart.Line(
			chart.S("p50", []float64{10, 20, math.NaN(), 40, 30}),
			chart.S("p99", []float64{50, 60, 70, 80, 90}),
		).ID("lat").XTime(ts).
			Add(
				chart.Tooltip().Sort(chart.Desc),
				chart.Draw(func(_ *core.Painter, sc chart.Scales) { lastSc = sc }),
			).Element()
	})
	h := dev.NewHeadless(root, dev.WithSize(600, 300), dev.WithVerifyIncremental(false))
	t.Cleanup(h.Close)
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	b0 := parentBuilds
	r := plotBounds(t, h, "lat")
	pt := core.Point{X: r.X + lastSc.XTime(ts[2]) + 2, Y: r.Y + lastSc.Y(70)}
	hoverAt(h, pt)

	got := nodeTexts(h, "lat/plot/tip")
	if got != "09:02:00|p99|70" {
		t.Fatalf("tooltip = %q, want %q", got, "09:02:00|p99|70")
	}
	// Hovering re-renders only the chart component, never the parent view.
	if parentBuilds != b0 {
		t.Fatalf("hover rebuilt parent view: %d -> %d", b0, parentBuilds)
	}
	// Moving to another point updates the tooltip.
	hoverAt(h, core.Point{X: r.X + lastSc.XTime(ts[4]) - 1, Y: pt.Y})
	if got4 := nodeTexts(h, "lat/plot/tip"); !strings.HasPrefix(got4, "09:04:00|p99|90|p50|30") {
		t.Fatalf("tooltip at point 4 = %q", got4)
	}
	h.LeaveWindow()
	h.Settle()
	if _, ok := h.Find("lat/plot/tip"); ok {
		t.Fatal("tooltip remained visible after LeaveWindow")
	}
	t.Run("incremental_verify", func(t *testing.T) {
		var sc chart.Scales
		hv := newHeadlessVerify(t, chart.Line(
			chart.S("p50", []float64{10, 20, math.NaN(), 40, 30}),
			chart.S("p99", []float64{50, 60, 70, 80, 90}),
		).ID("lat").XTime(ts).Add(chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s })).Element(), dev.WithSize(600, 300))
		rr := plotBounds(t, hv, "lat")
		hoverAt(hv, core.Point{X: rr.X + sc.XTime(ts[2]), Y: rr.Y + sc.Y(70)})
		mustVerifyIncremental(t, hv)
		hv.LeaveWindow()
		hv.Settle()
		mustVerifyIncremental(t, hv)
	})
}

func TestClickAndBrushAndReversedDomain(t *testing.T) {
	t.Run("click_and_brush", func(t *testing.T) {
		var clicked []int
		var brushed []chart.Range
		var sc chart.Scales
		ts := makeMinuteTimes(testBaseTime, 11)
		root := chart.Line(chart.S("a", makeWave(11, 0))).
			ID("l").
			XTime(ts).
			OnClick(func(_ *core.Cx, hv chart.Hover) { clicked = append(clicked, hv.Index) }).
			OnBrush(func(_ *core.Cx, r chart.Range) { brushed = append(brushed, r) }).
			Add(chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s })).
			Element()

		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		r := plotBounds(t, h, "l")
		p3 := core.Point{X: r.X + sc.XTime(ts[3]), Y: r.Y + (sc.Top()+sc.Bottom())/2}
		p7 := core.Point{X: r.X + sc.XTime(ts[7]), Y: p3.Y}

		h.ClickAt(p3)
		if !slices.Equal(clicked, []int{3}) || len(brushed) != 0 {
			t.Fatalf("click: clicked=%v brushed=%v", clicked, brushed)
		}
		// Movement under clickSlop (4px) stays a click.
		h.Drag(p3, core.Point{X: p3.X + 3, Y: p3.Y}, 3)
		if !slices.Equal(clicked, []int{3, 3}) || len(brushed) != 0 {
			t.Fatalf("small drag: clicked=%v brushed=%v", clicked, brushed)
		}
		// Right-to-left drag brushes [ts[3], ts[7]].
		h.Drag(p7, p3, 6)
		if len(brushed) != 1 || len(clicked) != 2 {
			t.Fatalf("brush: clicked=%v brushed=%v", clicked, brushed)
		}
		if d := brushed[0].FromTime().Sub(ts[3]); d < -time.Second || d > time.Second {
			t.Fatalf("from = %v, want %v", brushed[0].FromTime(), ts[3])
		}
		if d := brushed[0].ToTime().Sub(ts[7]); d < -time.Second || d > time.Second {
			t.Fatalf("to = %v, want %v", brushed[0].ToTime(), ts[7])
		}
		// Hover state refreshes on brush release (now at p3, not stale p7).
		if got := nodeTexts(h, "l/plot/tip"); !strings.HasPrefix(got, "11-10 09:03|") {
			t.Fatalf("hover tooltip after brush release to p3 = %q, want prefix 11-10 09:03|", got)
		}
		// Left-to-right drag refreshes hover tooltip to the release point (p7).
		h.Drag(p3, p7, 6)
		if got := nodeTexts(h, "l/plot/tip"); !strings.HasPrefix(got, "11-10 09:07|") {
			t.Fatalf("hover tooltip after brush release to p7 = %q, want prefix 11-10 09:07|", got)
		}
		// Dragging past the plot clamps to the domain end.
		h.Drag(p7, core.Point{X: r.X + r.Width + 50, Y: p3.Y}, 6)
		if got := brushed[2].ToTime(); !got.Equal(ts[10]) {
			t.Fatalf("clamped ToTime = %v, want %v", got, ts[10])
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("reversed_domain_brush", func(t *testing.T) {
		var got []chart.Range
		var sc chart.Scales
		root := chart.XY().ID("brush").XValues([]float64{0, 5, 10}).XDomain(10, 0).
			Padding(10, 10, 10, 10).Layers(chart.Brush(), chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s })).
			OnBrush(func(_ *core.Cx, r chart.Range) { got = append(got, r) }).
			Element()
		h := newHeadlessVerify(t, root, dev.WithSize(500, 300))
		r := plotBounds(t, h, "brush")
		left := core.Point{X: r.X + sc.X(10), Y: r.Y + (sc.Top()+sc.Bottom())/2}
		mid := core.Point{X: r.X + sc.X(5), Y: left.Y}
		right := core.Point{X: r.X + sc.X(0), Y: left.Y}
		h.Drag(left, core.Point{X: right.X + 30, Y: left.Y}, 5)
		h.Drag(right, mid, 5)
		if !slices.Equal(got, []chart.Range{{From: 0, To: 10}, {From: 0, To: 5}}) {
			t.Fatalf("reversed domain brush ranges = %v, want [{0 10} {0 5}]", got)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("escape_cancels_active_brush", func(t *testing.T) {
		var sc chart.Scales
		brushed := 0
		ts := makeMinuteTimes(testBaseTime, 11)
		root := chart.Line(chart.S("a", makeWave(11, 0))).ID("esc").XTime(ts).
			OnBrush(func(*core.Cx, chart.Range) { brushed++ }).
			Add(chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s })).
			Element()
		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		r := plotBounds(t, h, "esc")
		p2 := core.Point{X: r.X + sc.XTime(ts[2]), Y: r.Y + (sc.Top()+sc.Bottom())/2}
		p8 := core.Point{X: r.X + sc.XTime(ts[8]), Y: p2.Y}

		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: p2})
		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: p2})
		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Buttons: core.PointerButtonsPrimary, Position: p8})
		h.Settle()
		h.Press(core.KeyEscape)
		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Buttons: core.PointerButtonsPrimary, Position: core.Point{X: p8.X + 10, Y: p8.Y}})
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: p8.X + 10, Y: p8.Y}})
		h.Settle()
		if brushed != 0 {
			t.Fatalf("brushed = %d after Escape cancel, want 0", brushed)
		}
		h.Drag(p2, p8, 6)
		if brushed != 1 {
			t.Fatalf("subsequent brush after Escape = %d, want 1", brushed)
		}
		mustVerifyIncremental(t, h)
	})
}

func TestKeyboardNavigationAndSemanticActivateSeparation(t *testing.T) {
	// FOLLOWUPS #3:
	// 1. Enter/Space with no highlighted point does NOT swallow keys; ancestor receives them.
	// 2. Clicking title/margins while a point is highlighted does NOT fire OnClick.
	// 3. Semantic activate (PerformAction("activate")) fires OnClick for the highlighted point.
	var clicked []int
	var bubbled []core.KeyName
	chartEl := chart.Line(
		chart.S("a", []float64{1, 2, 3}),
		chart.S("b", []float64{4, math.NaN(), 6}),
	).ID("l").Title("Latency").XCategories([]string{"x", "y", "z"}).
		OnClick(func(_ *core.Cx, hv chart.Hover) { clicked = append(clicked, hv.Index) }).
		Element()
	root := core.Column(chartEl).Style(core.NewStyle().WidthFull().Height(260).Build()).
		OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
			if ev.Key == core.KeyEnter || ev.Key == core.KeySpace {
				bubbled = append(bubbled, ev.Key)
				return true
			}
			return false
		})

	h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
	info, err := dev.Inspect(h, "l")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(info.NodeID)

	// No highlighted point yet -> Enter and Space must bubble to ancestor.
	h.Press(core.KeyEnter)
	h.Press(core.KeySpace)
	if !slices.Equal(bubbled, []core.KeyName{core.KeyEnter, core.KeySpace}) || len(clicked) != 0 {
		t.Fatalf("no-highlight keys swallowed: bubbled=%v clicked=%v", bubbled, clicked)
	}

	value := func() string {
		n, _ := h.Find("l")
		return n.Value()
	}
	for _, step := range []struct {
		key  core.KeyName
		want string
	}{
		{core.KeyRight, "x: a 1, b 4"},
		{core.KeyRight, "y: a 2, b –"},
		{core.KeyEnd, "z: a 3, b 6"},
		{core.KeyRight, "z: a 3, b 6"},
		{core.KeyHome, "x: a 1, b 4"},
		{core.KeyLeft, "x: a 1, b 4"},
	} {
		h.Press(step.key)
		if got := value(); got != step.want {
			t.Fatalf("%s: value=%q, want %q", step.key, got, step.want)
		}
	}
	if _, ok := h.Find("l/plot/tip"); !ok {
		t.Fatal("expected keyboard tooltip overlay")
	}

	// Clicking title area (top strip inside chart root) must NOT fire OnClick for point 0.
	titlePt := core.Point{X: info.VisibleRect.X + 20, Y: info.VisibleRect.Y + 8}
	h.ClickAt(titlePt)
	if len(clicked) != 0 {
		t.Fatalf("clicking chart title falsely triggered OnClick: %v", clicked)
	}

	// Enter and Space on highlighted point consume locally and fire OnClick.
	h.Focus(info.NodeID)
	bubbled = nil
	h.Press(core.KeyEnter)
	h.Press(core.KeySpace)
	if !slices.Equal(clicked, []int{0, 0}) || len(bubbled) != 0 {
		t.Fatalf("highlighted Enter/Space: clicked=%v bubbled=%v", clicked, bubbled)
	}

	// Semantic activate fires OnClick for highlighted point.
	if !h.PerformAction("l", "activate", "") {
		t.Fatal("PerformAction(l, activate) returned false")
	}
	if !slices.Equal(clicked, []int{0, 0, 0}) {
		t.Fatalf("semantic activate clicked=%v, want [0 0 0]", clicked)
	}

	h.Press(core.KeyEscape)
	if !strings.HasPrefix(value(), "2 series") {
		t.Fatalf("after Escape value=%q", value())
	}
	if _, ok := h.Find("l/plot/tip"); ok {
		t.Fatal("tooltip remained after Escape")
	}
	mustVerifyIncremental(t, h)
}

func TestTooltipContentAndAllMissingAndBarsPointerEnd(t *testing.T) {
	t.Run("xy_custom_content_and_timeformat", func(t *testing.T) {
		ts := makeMinuteTimes(testBaseTime, 5)
		var sc chart.Scales
		content := func(cx *core.Cx, hv chart.Hover) core.Element {
			return core.Column(
				chart.DefaultTooltip(cx, hv),
				core.Text("extra").ID("extra"),
			).Style(core.NewStyle().Gap(6).Build())
		}
		root := chart.Line(
			chart.S("p50", []float64{10, 20, math.NaN(), 40, 30}),
			chart.S("p99", []float64{50, 60, 70, 80, 90}),
		).ID("lat").XTime(ts).
			YFormat(func(v float64) string { return formatNum(v) + " ms" }).
			Add(
				chart.Tooltip().Sort(chart.Asc).
					TimeFormat(func(tm time.Time) string { return tm.Format("15:04:05.000") }).
					Content(content),
				chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s }),
			).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		r := plotBounds(t, h, "lat")
		hoverAt(h, core.Point{X: r.X + sc.XTime(ts[1]), Y: r.Y + sc.Y(20)})
		if got := nodeTexts(h, "lat/plot/tip"); got != "09:01:00.000|p50|20 ms|p99|60 ms|extra" {
			t.Fatalf("tooltip = %q", got)
		}
		tipInfo, err := dev.Inspect(h, "tip")
		if err != nil {
			t.Fatal(err)
		}
		extraInfo, err := dev.Inspect(h, "extra")
		if err != nil {
			t.Fatal(err)
		}
		if d := extraInfo.VisibleRect.X - tipInfo.VisibleRect.X; d < 12 {
			t.Fatalf("card padding missing: extra offset %v", d)
		}
		// TimeFormat affects tooltip only, not keyboard semantic Value.
		h.LeaveWindow()
		latInfo, _ := dev.Inspect(h, "lat")
		h.Focus(latInfo.NodeID)
		h.Press(core.KeyRight)
		n, _ := h.Find("lat")
		if n.Value() != "09:00:00: p50 10 ms, p99 50 ms" {
			t.Fatalf("semantic value = %q", n.Value())
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("all_missing_skips_default_card", func(t *testing.T) {
		nan := math.NaN()
		ts := makeMinuteTimes(testBaseTime, 4)
		for _, custom := range []bool{false, true} {
			var sc chart.Scales
			ch := chart.Line(
				chart.S("a", []float64{1, nan, 3, 4}),
				chart.S("b", []float64{2, nan, nan, 5}),
			).ID("m").XTime(ts).Add(chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s }))
			if custom {
				ch.Add(chart.Tooltip().Content(func(_ *core.Cx, _ chart.Hover) core.Element { return core.Text("custom") }))
			}
			h := newHeadlessVerify(t, ch.Element(), dev.WithSize(600, 300))
			r := plotBounds(t, h, "m")
			hoverAt(h, core.Point{X: r.X + sc.XTime(ts[1]), Y: r.Y + 60})
			_, shown := h.Find("m/plot/tip")
			if shown != custom {
				t.Fatalf("custom=%v: tooltip shown=%v at all-missing point", custom, shown)
			}
			if !custom {
				hoverAt(h, core.Point{X: r.X + sc.XTime(ts[2]), Y: r.Y + 60})
				if got := nodeTexts(h, "m/plot/tip"); !strings.HasSuffix(got, "|a|3") {
					t.Fatalf("tooltip at point 2 = %q", got)
				}
			}
			mustVerifyIncremental(t, h)
		}
	})

	t.Run("bars_pointer_end_narrowest_bucket", func(t *testing.T) {
		short, long := testBaseTime.Add(4*time.Minute), testBaseTime.Add(8*time.Minute)
		var tipH, clickH chart.Hover
		root := chart.XY().ID("bars").XTime([]time.Time{testBaseTime}).Padding(0, 0, 0, 0).Layers(
			chart.Bars(chart.S("short", []float64{1})).Until([]time.Time{short}),
			chart.Bars(chart.S("long", []float64{2})).Until([]time.Time{long}),
			chart.Tooltip().Content(func(_ *core.Cx, hv chart.Hover) core.Element {
				tipH = hv
				return core.Text(hv.Label)
			}),
		).OnClick(func(_ *core.Cx, hv chart.Hover) { clickH = hv }).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(400, 250))
		pt := plotMidPointX(t, h, "bars", 0.75)
		hoverAt(h, pt)
		h.ClickAt(pt)
		if !tipH.End.Equal(long) || !clickH.End.Equal(long) {
			t.Fatalf("expected long bucket end %v, got tip=%v click=%v", long, tipH.End, clickH.End)
		}
		if tipH.Label != clickH.Label || !strings.HasSuffix(tipH.Label, "09:08") {
			t.Fatalf("tip label=%q click label=%q", tipH.Label, clickH.Label)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("overlapping_buckets_skip_paint_enter_uses_single_source", func(t *testing.T) {
		short, long := testBaseTime.Add(4*time.Minute), testBaseTime.Add(8*time.Minute)
		for _, tc := range []struct {
			name      string
			longFirst bool
		}{
			{"short_first", false},
			{"long_first", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var tipH, clickH chart.Hover
				shortLayer := chart.Bars(chart.S("short", []float64{1})).Until([]time.Time{short})
				longLayer := chart.Bars(chart.S("long", []float64{2})).Until([]time.Time{long})
				layers := []chart.Layer{shortLayer, longLayer}
				if tc.longFirst {
					layers = []chart.Layer{longLayer, shortLayer}
				}
				layers = append(layers, chart.Tooltip().Content(func(_ *core.Cx, hv chart.Hover) core.Element {
					tipH = hv
					return core.Text(hv.Label)
				}))
				root := chart.XY().ID("ov").XTime([]time.Time{testBaseTime}).Padding(0, 0, 0, 0).
					Layers(layers...).
					OnClick(func(_ *core.Cx, hv chart.Hover) { clickH = hv }).
					Element()
				h := newHeadlessVerify(t, root, dev.WithSize(400, 250))
				info, err := dev.Inspect(h, "ov")
				if err != nil {
					t.Fatal(err)
				}
				h.Focus(info.NodeID)
				pt := plotMidPointX(t, h, "ov", 0.25) // inside overlap [09:00, 09:04)
				// Send PointerMove without Settle so Enter runs through skipPaint=true
				// flush (new model built without Paint updating lastPlotModel).
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerMove,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Position:  pt,
				})
				h.SendKey(core.KeyEvent{Key: core.KeyEnter})
				h.Settle()
				if !clickH.End.Equal(short) || !tipH.End.Equal(short) {
					t.Fatalf("%s: expected narrow bucket end %v, got tip=%v click=%v", tc.name, short, tipH.End, clickH.End)
				}
				if tipH.Label != clickH.Label || !strings.HasSuffix(tipH.Label, "09:04") {
					t.Fatalf("%s: tip label=%q click label=%q", tc.name, tipH.Label, clickH.Label)
				}
				mustVerifyIncremental(t, h)
			})
		}
	})

	t.Run("bars_and_lines_hide_all_bars_preserves_endtimes", func(t *testing.T) {
		starts := []time.Time{testBaseTime, testBaseTime.Add(10 * time.Minute)}
		ends := []time.Time{testBaseTime.Add(4 * time.Minute), testBaseTime.Add(14 * time.Minute)}
		var tipH chart.Hover
		root := chart.XY().ID("bl").XTime(starts).Legend(chart.Bottom).Padding(0, 0, 0, 0).Layers(
			chart.Bars(chart.S("bars", []float64{1, 2})).Until(ends),
			chart.Lines(chart.S("line", []float64{3, 4})),
			chart.Tooltip().Content(func(_ *core.Cx, hv chart.Hover) core.Element {
				tipH = hv
				return core.Text(hv.Label)
			}),
		).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(400, 250))
		// Hide the sole bar series via Shift-click on legend/0 so only line remains.
		leg0, err := dev.InspectPath(h, "bl/legend/0")
		if err != nil {
			t.Fatal(err)
		}
		clickAtMod(h, leg0.VisibleRect.Center(), core.ModifierShift)
		info, err := dev.Inspect(h, "bl")
		if err != nil {
			t.Fatal(err)
		}
		h.Focus(info.NodeID)
		h.Press(core.KeyRight)
		if !tipH.End.Equal(ends[0]) {
			t.Fatalf("after hiding all bars, tooltip End = %v, want preserved %v", tipH.End, ends[0])
		}
		if !strings.Contains(tipH.Label, "09:04") {
			t.Fatalf("after hiding all bars, tooltip label = %q, want bucket end 09:04", tipH.Label)
		}
		if n, _ := h.Find("bl"); !strings.Contains(n.Value(), "09:04") {
			t.Fatalf("after hiding all bars, semantic value = %q, want bucket end 09:04", n.Value())
		}
		mustVerifyIncremental(t, h)
	})
}

func TestInteractiveLegendWithModifiersAndReset(t *testing.T) {
	names := core.NewCustomState([]string{"a", "b", "c"}, slices.Equal)
	root := core.Func(func(cx *core.Cx) core.Element {
		cur := names.Get(cx)
		ss := make([]*chart.Series, len(cur))
		for i, n := range cur {
			ss[i] = chart.S(n, []float64{float64(i + 1), float64(10 * (i + 1))})
		}
		return chart.Line(ss...).ID("l").Legend(chart.Bottom).Element()
	})
	h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
	value := func() string {
		n, _ := h.Find("l")
		return n.Value()
	}
	leg1, ok := h.Find("l/legend/1")
	if !ok || leg1.Role() != core.RoleButton || leg1.Label() != "b" || leg1.Checked() != core.TriStateTrue {
		t.Fatalf("legend/1 = ok:%v role:%q label:%q checked:%v", ok, leg1.Role(), leg1.Label(), leg1.Checked())
	}
	// Plain click solos series b.
	info1, err := dev.InspectPath(h, "l/legend/1")
	if err != nil {
		t.Fatal(err)
	}
	clickAtMod(h, info1.VisibleRect.Center(), core.ModifierNone)
	if v := value(); !strings.HasPrefix(v, "1 series (b; hidden: a, c), 2 points; b: min 2, max 20") {
		t.Fatalf("solo b value = %q", v)
	}
	if a, _ := h.Find("l/legend/0"); a.Checked() != core.TriStateFalse {
		t.Fatalf("legend/0 checked = %v, want false", a.Checked())
	}
	// Plain click again restores all.
	clickAtMod(h, info1.VisibleRect.Center(), core.ModifierNone)
	if v := value(); !strings.HasPrefix(v, "3 series (a, b, c),") {
		t.Fatalf("unsolo value = %q", v)
	}
	// Shift-click hides only series 1.
	clickAtMod(h, info1.VisibleRect.Center(), core.ModifierShift)
	if v := value(); !strings.HasPrefix(v, "2 series (a, c; hidden: b),") {
		t.Fatalf("shift-hide b value = %q", v)
	}
	// Command-click on series 0 hides it too, leaving only c.
	info0, err := dev.InspectPath(h, "l/legend/0")
	if err != nil {
		t.Fatal(err)
	}
	clickAtMod(h, info0.VisibleRect.Center(), core.ModifierCommand)
	if v := value(); !strings.HasPrefix(v, "1 series (c; hidden: a, b),") {
		t.Fatalf("cmd-hide a value = %q", v)
	}
	// Semantic activate on legend item runs legendAction (solo/unsolo).
	if !h.PerformAction("l/legend/2", "activate", "") {
		t.Fatal("PerformAction legend/2 activate returned false")
	}
	h.Settle()
	if v := value(); !strings.HasPrefix(v, "3 series (a, b, c),") {
		t.Fatalf("semantic unsolo value = %q", v)
	}
	// Hide c via legend, then change series names -> hidden set resets automatically.
	info2, err := dev.InspectPath(h, "l/legend/2")
	if err != nil {
		t.Fatal(err)
	}
	clickAtMod(h, info2.VisibleRect.Center(), core.ModifierNone)
	if v := value(); !strings.HasPrefix(v, "1 series (c;") {
		t.Fatalf("solo c value = %q", v)
	}
	h.Run(func(*core.App) { names.Set([]string{"a", "b", "d"}) })
	h.Settle()
	if v := value(); !strings.HasPrefix(v, "3 series (a, b, d),") {
		t.Fatalf("after series rename value = %q", v)
	}
	mustVerifyIncremental(t, h)
}

func TestXYKeyboardHighlightResize(t *testing.T) {
	// FOLLOWUPS #96: keyboard-highlighted XY tooltip follows resized plot bounds
	// immediately with zero stale geometry and passes VerifyIncremental.
	const w1, w2, winH = 360, 640, 260
	root := chart.Line(chart.S("cpu", []float64{10, 40, 80})).
		ID("xy-resize").
		Padding(10, 10, 20, 40).
		Height(220).
		Element()
	h := newHeadlessVerify(t, root, dev.WithSize(w1, winH))
	info, err := dev.Inspect(h, "xy-resize")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(info.NodeID)
	h.Press(core.KeyRight) // index 0
	h.Press(core.KeyRight) // index 1 (center X of plot)
	tip1, err := dev.Inspect(h, "tip")
	if err != nil {
		t.Fatalf("initial keyboard tooltip missing: %v", err)
	}
	mustVerifyIncremental(t, h)

	h.Resize(w2, winH, 1)
	h.Settle()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("resize errors: %v", errs)
	}
	tip2, err := dev.Inspect(h, "tip")
	if err != nil {
		t.Fatalf("resized keyboard tooltip missing: %v", err)
	}
	// With fixed padding [10,10,20,40], plot width grows by w2-w1 = 280px, so
	// midpoint index 1 shifts right by ~140px.
	deltaX := tip2.VisibleRect.X - tip1.VisibleRect.X
	if math.Abs(float64(deltaX-140)) > 2 {
		t.Fatalf("tooltip did not follow resize: oldX=%.2f newX=%.2f delta=%.2f (want ~140)", tip1.VisibleRect.X, tip2.VisibleRect.X, deltaX)
	}
	mustVerifyIncremental(t, h)
}

func TestPieInteractiveResizeRollbackAndReadOnlyLegend(t *testing.T) {
	t.Run("basic_donut_hover_click_keyboard_and_readonly_legend", func(t *testing.T) {
		var clicked []string
		root := chart.Pie(
			chart.Slice("200", 930),
			chart.Slice("500", 12).Color(core.RGB(0xff0000)),
			chart.Slice("none", 0),
		).ID("share").Donut(0.5).Title("Status").Label("HTTP Status").
			Colors(core.RGB(0x2563eb), core.RGB(0x059669)).
			OnClick(func(_ *core.Cx, hv chart.Hover) { clicked = append(clicked, hv.Label) }).
			Element()
		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		node, ok := h.Find("share")
		if !ok || node.Role() != chart.RoleChart {
			t.Fatalf("share node missing or wrong role: ok=%v role=%q", ok, node.Role())
		}
		summary := node.Value()
		if summary != "3 slices, total 942; 200: 930 (98.7%); 500: 12 (1.3%); none: 0 (0%)" {
			t.Fatalf("summary = %q", summary)
		}
		// Pie legend must stay read-only (no RoleButton).
		ax := h.AccessibilityTree()
		var walkAX func(*dev.AccessibilityNode)
		walkAX = func(n *dev.AccessibilityNode) {
			if n == nil {
				return
			}
			if n.Role == core.RoleButton {
				t.Fatalf("read-only pie legend exposed RoleButton: %+v", n)
			}
			for _, ch := range n.Children {
				walkAX(ch)
			}
		}
		walkAX(ax)

		plot := plotBounds(t, h, "share")
		cx, cy := plot.X+plot.Width/2, plot.Y+plot.Height/2
		outer := min(plot.Width, plot.Height)/2 - 2
		inner := outer * 0.5
		hitPt := core.Point{X: cx + (inner+outer)/2, Y: cy}

		hoverAt(h, hitPt)
		if got := nodeTexts(h, "share/plot/tip"); !strings.Contains(got, "200|930|98.7%") {
			t.Fatalf("hover tip = %q", got)
		}
		if curNode, _ := h.Find("share"); curNode.Value() != summary {
			t.Fatalf("hover changed summary value: %q", curNode.Value())
		}
		// Leaving window clears hover tooltip.
		h.LeaveWindow()
		h.Settle()
		if _, ok := h.Find("share/plot/tip"); ok {
			t.Fatal("tooltip shown after LeaveWindow on pie")
		}
		// Re-hovering slice then hole hides tooltip.
		hoverAt(h, hitPt)
		if got := nodeTexts(h, "share/plot/tip"); !strings.Contains(got, "200|930|98.7%") {
			t.Fatalf("re-hover tip = %q", got)
		}
		// Hole hides tooltip.
		hoverAt(h, core.Point{X: cx, Y: cy})
		if _, ok := h.Find("share/plot/tip"); ok {
			t.Fatal("tooltip shown inside donut hole")
		}
		h.ClickAt(hitPt)
		info, _ := dev.Inspect(h, "share")
		h.Focus(info.NodeID)
		h.Press(core.KeyEnd)
		if n, _ := h.Find("share"); n.Value() != "none: 0 (0%)" {
			t.Fatalf("end value = %q", n.Value())
		}
		h.Press(core.KeyLeft)
		h.Press(core.KeyEnter)
		if !slices.Equal(clicked, []string{"200", "500"}) {
			t.Fatalf("clicked = %v, want [200 500]", clicked)
		}
		if !h.PerformAction("share", "activate", "") {
			t.Fatal("PerformAction(share, activate) returned false")
		}
		if !slices.Equal(clicked, []string{"200", "500", "500"}) {
			t.Fatalf("after semantic activate clicked = %v", clicked)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("custom_tooltip_keeps_card", func(t *testing.T) {
		root := chart.Pie(chart.Slice("200", 930), chart.Slice("500", 12)).ID("share").
			Tooltip(func(cx *core.Cx, hv chart.Hover) core.Element {
				return core.Column(chart.DefaultTooltip(cx, hv), core.Text("more").ID("more"))
			}).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		plot := plotBounds(t, h, "share")
		hoverAt(h, core.Point{X: plot.X + plot.Width/2 + (min(plot.Width, plot.Height)/2-2)/2, Y: plot.Y + plot.Height/2})
		if got := nodeTexts(h, "share/plot/tip"); got != "200|930|98.7%|more" {
			t.Fatalf("pie custom tooltip = %q", got)
		}
		tipInfo, _ := dev.Inspect(h, "tip")
		moreInfo, _ := dev.Inspect(h, "more")
		if d := moreInfo.VisibleRect.X - tipInfo.VisibleRect.X; d < 12 {
			t.Fatalf("pie card padding missing: %v", d)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("keyboard_highlight_resize_and_height_rebuild", func(t *testing.T) {
		height := core.NewState[float32](180)
		title := core.NewState("Initial")
		sliceA := core.NewState[float64](25)
		root := core.Func(func(cx *core.Cx) core.Element {
			return chart.Pie(
				chart.Slice("Alpha-series-label", sliceA.Get(cx)),
				chart.Slice("Beta-series-label", 75),
			).ID("resize-pie").Height(height.Get(cx)).Title(title.Get(cx)).Element()
		})
		h := newHeadlessVerify(t, root, dev.WithSize(420, 360))
		info, _ := dev.Inspect(h, "resize-pie")
		h.Focus(info.NodeID)
		h.Press(core.KeyRight)
		tip1, err := dev.Inspect(h, "tip")
		if err != nil {
			t.Fatalf("initial pie tooltip missing: %v", err)
		}
		h.Resize(640, 360, 1)
		h.Settle()
		tip2, err := dev.Inspect(h, "tip")
		if err != nil {
			t.Fatalf("resized pie tooltip missing: %v", err)
		}
		if tip2.VisibleRect == tip1.VisibleRect {
			t.Fatalf("pie tooltip did not reposition on resize: %+v", tip2.VisibleRect)
		}
		h.Run(func(*core.App) {
			height.Set(280)
			title.Set("Updated")
			sliceA.Set(80)
		})
		h.Settle()
		if n, _ := h.Find("resize-pie"); n.Label() != "Updated" {
			t.Fatalf("pie label = %q, want Updated", n.Label())
		}
		if got := nodeTexts(h, "resize-pie/plot/tip"); !strings.Contains(got, "80") {
			t.Fatalf("updated pie tooltip = %q", got)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("readonly_pie_does_not_hijack_ancestor_and_short_height", func(t *testing.T) {
		cardClicks := 0
		root := core.Div(
			chart.Pie(chart.Slice("A", 50), chart.Slice("B", 50)).ID("ro").Donut(0.4).Element(),
			chart.Pie(chart.Slice("S", 1)).ID("short").Title("T").Height(20).Element(),
		).ID("card").Style(core.NewStyle().Width(400).Height(260).Build()).
			OnClick(func(*core.Cx) { cardClicks++ })
		h := newHeadlessVerify(t, root, dev.WithSize(400, 260))
		plot := plotBounds(t, h, "ro")
		outer := min(plot.Width, plot.Height)/2 - 2
		h.ClickAt(core.Point{X: plot.X + plot.Width/2 + outer*0.7, Y: plot.Y + plot.Height/2})
		if cardClicks != 1 {
			t.Fatalf("readonly pie hijacked ancestor click: got %d, want 1", cardClicks)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("short pie errors: %v", errs)
		}
		mustVerifyIncremental(t, h)
	})

	t.Run("pie_cross_view_same_id_swap_and_identity_split", func(t *testing.T) {
		gk := core.NewGlobalKey()
		showB := core.NewState(false)
		root := core.Func(func(cx *core.Cx) core.Element {
			if showB.Get(cx) {
				return chart.Pie(chart.Slice("Gamma", 60), chart.Slice("Delta", 40)).
					ScopeID("tabs").ID("shared-pie").Key("b").Height(200).Element()
			}
			return chart.Pie(chart.Slice("Alpha", 50), chart.Slice("Beta", 50)).
				ScopeID("tabs").ID("shared-pie").Key("a").GlobalKey(gk).Height(200).Element()
		})
		h := newHeadlessVerify(t, root, dev.WithSize(400, 240))
		info, _ := dev.InspectPath(h, "tabs/shared-pie")
		h.Focus(info.NodeID)
		h.Press(core.KeyRight)
		if got := nodeTexts(h, "tabs/shared-pie/plot/tip"); !strings.Contains(got, "Alpha") {
			t.Fatalf("tab A tooltip = %q, want Alpha", got)
		}
		h.Run(func(*core.App) { showB.Set(true) })
		infoB, _ := dev.InspectPath(h, "tabs/shared-pie")
		h.Focus(infoB.NodeID)
		h.Press(core.KeyRight)
		if got := nodeTexts(h, "tabs/shared-pie/plot/tip"); !strings.Contains(got, "Gamma") {
			t.Fatalf("tab B tooltip = %q, want Gamma", got)
		}
		mustVerifyIncremental(t, h)
	})
}

func TestErrorBoundaryRollbackAndRecoveryForXYAndPie(t *testing.T) {
	fail := core.NewState(false)
	var caught error
	root := core.Func(func(cx *core.Cx) core.Element {
		bad := fail.Get(cx)
		return core.ErrorBoundary(
			func(_ *core.Cx) core.Element {
				if bad {
					return core.Column(
						chart.Line(chart.S("a", []float64{1, 2})).ID("xy").YDomain(math.NaN(), 1).Element(),
						chart.Pie(chart.Slice("s", 1)).ID("pie").Height(0).Element(),
						core.Fail(errors.New("sibling fail")),
					)
				}
				return core.Column(
					chart.Line(chart.S("a", []float64{1, 2})).ID("xy").Height(100).Element(),
					chart.Pie(chart.Slice("s", 1)).ID("pie").Height(100).Element(),
				)
			},
			func(err error, _ func()) core.Element {
				caught = err
				return core.Text("fallback").ID("fb")
			},
		).ResetKey(bad)
	})
	h := newHeadlessVerify(t, root, dev.WithSize(400, 260))
	if _, ok := h.Find("xy"); !ok {
		t.Fatal("initial xy missing")
	}
	if _, ok := h.Find("pie"); !ok {
		t.Fatal("initial pie missing")
	}
	h.Run(func(*core.App) { fail.Set(true) })
	if caught == nil {
		t.Fatal("expected ErrorBoundary to catch invalid chart error")
	}
	if _, ok := h.Find("fb"); !ok {
		t.Fatal("expected fallback after failure")
	}
	h.Run(func(*core.App) { fail.Set(false) })
	if _, ok := h.Find("xy"); !ok {
		t.Fatal("xy failed to recover")
	}
	if _, ok := h.Find("pie"); !ok {
		t.Fatal("pie failed to recover")
	}
	mustVerifyIncremental(t, h)
}

func TestChartStringsPieAndXYPointLocalization(t *testing.T) {
	loc := chart.NewStrings(chart.Strings{
		XYPoint:    func(p chart.XYPoint) string { return "PT(" + p.X + ")" },
		PieSummary: func(p chart.PieSummary) string { return "SUM=" + p.Total },
		PieSlice:   func(sl chart.SliceSummary) string { return "SL=" + sl.Name + "/" + sl.Share },
	})
	root := chart.WithStrings(loc, core.Column(
		chart.Line(chart.S("a", []float64{1, 2})).ID("l").XCategories([]string{"k0", "k1"}).Height(100).Element(),
		chart.Pie(chart.Slice("ok", 3), chart.Slice("err", 1)).ID("p").Height(120).Element(),
	).Style(core.NewStyle().WidthFull().Build()))
	h := newHeadlessVerify(t, root, dev.WithSize(400, 260))
	pNode, _ := h.Find("p")
	if pNode.Value() != "SUM=4" {
		t.Fatalf("localized pie summary = %q, want SUM=4", pNode.Value())
	}
	lInfo, _ := dev.Inspect(h, "l")
	h.Focus(lInfo.NodeID)
	h.Press(core.KeyRight)
	if lNode, _ := h.Find("l"); lNode.Value() != "PT(k0)" {
		t.Fatalf("localized XY point = %q, want PT(k0)", lNode.Value())
	}
	pInfo, _ := dev.Inspect(h, "p")
	h.Focus(pInfo.NodeID)
	h.Press(core.KeyRight)
	if pNode, _ = h.Find("p"); pNode.Value() != "SL=ok/75%" {
		t.Fatalf("localized pie slice = %q, want SL=ok/75%%", pNode.Value())
	}
	mustVerifyIncremental(t, h)
}

func TestSoftwareRasterScreenshotsAndRedaction(t *testing.T) {
	t.Run("line_area_bar_pie_raster_non_blank_and_hover_diff", func(t *testing.T) {
		root := core.Column(
			chart.Line(chart.S("cpu", []float64{10, 80, 30, 90})).ID("line").Height(120).Element(),
			chart.Area(chart.S("mem", []float64{20, 60, 40, 75})).ID("area").Gradient().Height(120).Element(),
			chart.Bar(chart.S("req", []float64{15, 55, 35, 80})).ID("bar").XCategories([]string{"a", "b", "c", "d"}).Height(120).Element(),
			chart.Pie(chart.Slice("ok", 80), chart.Slice("err", 20)).ID("pie").Donut(0.5).Height(120).Element(),
		).Style(core.NewStyle().WidthFull().Height(520).Build())
		h := newHeadlessVerify(t, root, dev.WithSize(480, 520))
		img1, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot failed: %v", err)
		}
		if distinctColors(img1) < 4 {
			t.Fatalf("expected rich rasterized chart pixels, got %d distinct colors", distinctColors(img1))
		}
		// Hovering line chart must change software raster output (highlight + tooltip overlay).
		pt := plotMidPointX(t, h, "line", 0.5)
		hoverAt(h, pt)
		img2, err := h.Screenshot()
		if err != nil {
			t.Fatalf("hovered Screenshot failed: %v", err)
		}
		if bytes.Equal(img1.Pix, img2.Pix) {
			t.Fatal("hover highlight/tooltip produced zero pixel difference in software raster")
		}
	})

	t.Run("private_xy_pie_and_tooltip_redacted_in_screenshot", func(t *testing.T) {
		root := core.Column(
			chart.Line(chart.S("secret", []float64{10, 90, 20})).ID("secret-xy").Private().Height(120).Element(),
			chart.Pie(chart.Slice("secret", 70), chart.Slice("other", 30)).ID("secret-pie").Private().Height(120).Element(),
		).Style(core.NewStyle().WidthFull().Height(280).Build())
		h := newHeadlessVerify(t, root, dev.WithSize(480, 280))
		hoverAt(h, plotMidPointX(t, h, "secret-xy", 0.5))

		full, err := h.Screenshot()
		if err != nil {
			t.Fatalf("Screenshot failed: %v", err)
		}
		red, err := h.ScreenshotRedacted()
		if err != nil {
			t.Fatalf("ScreenshotRedacted failed: %v", err)
		}
		if bytes.Equal(full.Pix, red.Pix) {
			t.Fatal("ScreenshotRedacted must mask private charts and tooltip overlays")
		}
		for _, id := range []string{"secret-xy", "secret-pie"} {
			info, err := dev.Inspect(h, id)
			if err != nil {
				t.Fatal(err)
			}
			// Sample center pixel of each private chart; redacted image must paint opaque black.
			c := info.VisibleRect.Center()
			px := red.RGBAAt(int(c.X), int(c.Y))
			if px.R != 0 || px.G != 0 || px.B != 0 || px.A != 255 {
				t.Fatalf("private %s center pixel not redacted black: %+v", id, px)
			}
			redNode, ok := h.SemanticTree().Redacted().Find(id)
			if !ok || redNode.Label() != "" || redNode.Value() != "" {
				t.Fatalf("private %s semantic node leaked: ok=%v label=%q value=%q", id, ok, redNode.Label(), redNode.Value())
			}
		}
	})
}

func TestChartActionRegistrationAndUnmountDuringDrag(t *testing.T) {
	t.Run("action_registration", func(t *testing.T) {
		hNoBrush := newHeadlessVerify(t, chart.Line(chart.S("a", []float64{1, 2})).ID("nb").Element(), dev.WithSize(320, 200))
		for _, info := range hNoBrush.Actions() {
			if info.Name == "chart.brush" {
				t.Fatalf("chart without OnBrush must not register chart.brush: %+v", hNoBrush.Actions())
			}
		}
		hAll := newHeadlessVerify(t,
			chart.Line(chart.S("a", []float64{1, 2}), chart.S("b", []float64{3, 4})).
				ID("all").Legend(chart.Bottom).OnBrush(func(*core.Cx, chart.Range) {}).Element(),
			dev.WithSize(320, 240),
		)
		names := make([]string, 0, len(hAll.Actions()))
		for _, info := range hAll.Actions() {
			names = append(names, info.Name)
		}
		joined := strings.Join(names, ",")
		for _, want := range []string{"chart.brush", "chart.point", "chart.legend"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected action %q in %q", want, joined)
			}
		}
		mustVerifyIncremental(t, hAll)
	})

	for _, gesture := range []string{"click", "brush"} {
		t.Run("unmount_during_"+gesture, func(t *testing.T) {
			removed := core.NewState(false)
			clicks, brushes := 0, 0
			ch := chart.Line(chart.S("a", []float64{1, 2, 3})).
				ID("chart").
				OnClick(func(*core.Cx, chart.Hover) { clicks++ }).
				OnBrush(func(*core.Cx, chart.Range) { brushes++ }).
				Element()
			root := core.Func(func(cx *core.Cx) core.Element {
				if removed.Get(cx) {
					return core.Div().ID("gone")
				}
				return ch
			})
			h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
			pt := plotMidPointX(t, h, "chart", 0.5)
			h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
			h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
			if gesture == "brush" {
				pt.X += 40
				h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Buttons: core.PointerButtonsPrimary, Position: pt})
			}
			h.Settle()
			h.Run(func(*core.App) { removed.Set(true) })
			if _, ok := h.Find("gone"); !ok {
				t.Fatal("expected gone node after unmount")
			}
			h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
			h.Settle()
			if clicks != 0 || brushes != 0 || len(h.Errors()) != 0 {
				t.Fatalf("unmount during %s: clicks=%d brushes=%d errors=%v", gesture, clicks, brushes, h.Errors())
			}
			mustVerifyIncremental(t, h)
		})
	}
}

func TestScrollAndConcurrencyAndPieEscapeRegressions(t *testing.T) {
	t.Run("keyboard_tooltip_tracks_scroll_container", func(t *testing.T) {
		xyScroll := core.ScrollView(core.ScrollViewSpec{
			Child: core.Column(
				core.Div().Style(core.NewStyle().Height(140).Build()),
				chart.Line(chart.S("cpu", []float64{10, 40, 80})).ID("sxy").Height(140).Element(),
				core.Div().Style(core.NewStyle().Height(400).Build()),
			).Style(core.NewStyle().WidthFull().Build()),
		}).ID("sv-xy").Style(core.NewStyle().WidthFull().Height(360).Build())
		hxy := newHeadlessVerify(t, xyScroll, dev.WithSize(420, 360))
		infoXY, _ := dev.Inspect(hxy, "sxy")
		hxy.Focus(infoXY.NodeID)
		hxy.Press(core.KeyRight)
		tipXY1, err := dev.Inspect(hxy, "tip")
		if err != nil {
			t.Fatalf("initial XY tooltip missing: %v", err)
		}
		hxy.Scroll(200, 120, 0, 80)
		hxy.Settle()
		tipXY2, err := dev.Inspect(hxy, "tip")
		if err != nil {
			t.Fatalf("scrolled XY tooltip missing: %v", err)
		}
		if d := tipXY2.VisibleRect.Y - tipXY1.VisibleRect.Y; math.Abs(float64(d+80)) > 2 {
			t.Fatalf("XY tooltip did not follow scroll: oldY=%.2f newY=%.2f delta=%.2f (want ~-80)", tipXY1.VisibleRect.Y, tipXY2.VisibleRect.Y, d)
		}
		mustVerifyIncremental(t, hxy)

		pieScroll := core.ScrollView(core.ScrollViewSpec{
			Child: core.Column(
				core.Div().Style(core.NewStyle().Height(80).Build()),
				chart.Pie(chart.Slice("a", 60), chart.Slice("b", 40)).ID("spie").Height(180).Element(),
				core.Div().Style(core.NewStyle().Height(400).Build()),
			).Style(core.NewStyle().WidthFull().Build()),
		}).ID("sv-pie").Style(core.NewStyle().WidthFull().Height(240).Build())
		hp := newHeadlessVerify(t, pieScroll, dev.WithSize(420, 240))
		infoP, _ := dev.Inspect(hp, "spie")
		hp.Focus(infoP.NodeID)
		hp.Press(core.KeyRight)
		tipP1, err := dev.Inspect(hp, "tip")
		if err != nil {
			t.Fatalf("initial pie tooltip missing: %v", err)
		}
		hp.Scroll(200, 120, 0, 120)
		hp.Settle()
		tipP2, err := dev.Inspect(hp, "tip")
		if err != nil {
			t.Fatalf("scrolled pie tooltip missing: %v", err)
		}
		if d := tipP2.VisibleRect.Y - tipP1.VisibleRect.Y; math.Abs(float64(d+120)) > 2 {
			t.Fatalf("pie tooltip did not follow scroll: oldY=%.2f newY=%.2f delta=%.2f (want ~-120)", tipP1.VisibleRect.Y, tipP2.VisibleRect.Y, d)
		}
		mustVerifyIncremental(t, hp)
	})

	t.Run("xy_pie_concurrent_pointers_and_unrelated_legend_up", func(t *testing.T) {
		var brushed []chart.Range
		var sc chart.Scales
		ts := makeMinuteTimes(testBaseTime, 11)
		root := chart.Line(chart.S("a", makeWave(11, 0))).ID("mc").XTime(ts).
			OnBrush(func(_ *core.Cx, r chart.Range) { brushed = append(brushed, r) }).
			Add(chart.Draw(func(_ *core.Painter, s chart.Scales) { sc = s })).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(600, 300))
		r := plotBounds(t, h, "mc")
		p2 := core.Point{X: r.X + sc.XTime(ts[2]), Y: r.Y + 80}
		p8 := core.Point{X: r.X + sc.XTime(ts[8]), Y: r.Y + 80}

		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: p2})
		// Concurrent touch pointer and secondary cancel must not interfere.
		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 2, Button: core.PointerButtonPrimary, Position: p8})
		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerTouch, PointerID: 2, Buttons: core.PointerButtonsPrimary, Position: core.Point{X: r.X + r.Width, Y: p8.Y}})
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 2, Button: core.PointerButtonPrimary, Position: core.Point{X: r.X + r.Width, Y: p8.Y}})
		h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: p2})
		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Buttons: core.PointerButtonsPrimary, Position: p8})
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: p8})
		h.Settle()
		if len(brushed) != 1 || math.Abs(brushed[0].FromTime().Sub(ts[2]).Seconds()) > 1 || math.Abs(brushed[0].ToTime().Sub(ts[8]).Seconds()) > 1 {
			t.Fatalf("concurrent pointers corrupted brush: %v (want [%v, %v])", brushed, ts[2], ts[8])
		}

		// Pie concurrent touch pointer and secondary cancel must not interfere.
		pieClicks := 0
		pieRoot := chart.Pie(chart.Slice("a", 60), chart.Slice("b", 40)).ID("mp").
			OnClick(func(*core.Cx, chart.Hover) { pieClicks++ }).Element()
		hp := newHeadlessVerify(t, pieRoot, dev.WithSize(400, 240))
		pr := plotBounds(t, hp, "mp")
		ppt := core.Point{X: pr.X + pr.Width/2 + (min(pr.Width, pr.Height)/2-2)/2, Y: pr.Y + pr.Height/2}
		hp.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: ppt})
		hp.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: ppt})
		hp.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 2, Button: core.PointerButtonPrimary, Position: ppt})
		hp.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 2, Button: core.PointerButtonPrimary, Position: ppt})
		hp.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: ppt})
		hp.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: ppt})
		hp.Settle()
		if pieClicks != 1 {
			t.Fatalf("pie concurrent pointers corrupted click: got %d, want 1", pieClicks)
		}

		// Unrelated PointerUp (down started outside legend, released over legend item) must bubble to ancestor.
		ancestorUps := 0
		legRoot := core.Column(
			core.Div().Style(core.NewStyle().Height(20).Build()),
			chart.Line(chart.S("a", []float64{1, 2}), chart.S("b", []float64{3, 4})).ID("lu").Legend(chart.Bottom).Element(),
		).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
			if ev.Phase == core.PointerUp {
				ancestorUps++
			}
			return false
		})
		hl := newHeadlessVerify(t, legRoot, dev.WithSize(400, 260))
		leg0, err := dev.InspectPath(hl, "lu/legend/0")
		if err != nil {
			t.Fatal(err)
		}
		hl.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 10, Y: 10}})
		hl.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Buttons: core.PointerButtonsPrimary, Position: leg0.VisibleRect.Center()})
		hl.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: leg0.VisibleRect.Center()})
		hl.Settle()
		if ancestorUps != 1 {
			t.Fatalf("unrelated legend PointerUp was swallowed: ancestorUps=%d", ancestorUps)
		}
		if n, _ := hl.Find("lu"); !strings.HasPrefix(n.Value(), "2 series") {
			t.Fatalf("unrelated legend PointerUp toggled series: %q", n.Value())
		}
		mustVerifyIncremental(t, hl)
	})

	t.Run("pie_escape_cancels_active_press_and_nan_skips_default_card", func(t *testing.T) {
		clicks := 0
		root := chart.Pie(chart.Slice("a", 60), chart.Slice("b", 40)).ID("pesc").
			OnClick(func(*core.Cx, chart.Hover) { clicks++ }).Element()
		h := newHeadlessVerify(t, root, dev.WithSize(400, 240))
		plot := plotBounds(t, h, "pesc")
		pt := core.Point{X: plot.X + plot.Width/2 + (min(plot.Width, plot.Height)/2-2)/2, Y: plot.Y + plot.Height/2}

		h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
		h.Settle()
		h.Press(core.KeyEscape)
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: pt})
		h.Settle()
		if clicks != 0 {
			t.Fatalf("pie Escape did not cancel active press: clicks=%d", clicks)
		}
		// Subsequent click works normally.
		h.ClickAt(pt)
		if clicks != 1 {
			t.Fatalf("subsequent pie click after Escape: clicks=%d, want 1", clicks)
		}
		mustVerifyIncremental(t, h)

		// All-NaN pie skips default empty tooltip card, but keeps custom Tooltip.
		for _, custom := range []bool{false, true} {
			p := chart.Pie(chart.Slice("bad", math.NaN())).ID("pnan")
			if custom {
				p.Tooltip(func(*core.Cx, chart.Hover) core.Element { return core.Text("custom-nan") })
			}
			hn := newHeadlessVerify(t, p.Element(), dev.WithSize(320, 220))
			info, _ := dev.Inspect(hn, "pnan")
			hn.Focus(info.NodeID)
			hn.Press(core.KeyRight)
			_, shown := hn.Find("pnan/plot/tip")
			if shown != custom {
				t.Fatalf("pie all-NaN custom=%v: tooltip shown=%v", custom, shown)
			}
			mustVerifyIncremental(t, hn)
		}
	})
}

func distinctColors(img *image.RGBA) int {
	seen := make(map[uint32]struct{})
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y += 2 {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x += 2 {
			c := img.RGBAAt(x, y)
			key := uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.A)
			seen[key] = struct{}{}
			if len(seen) >= 16 {
				return len(seen)
			}
		}
	}
	return len(seen)
}

func formatNum(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
