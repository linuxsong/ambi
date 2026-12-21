package chart

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func chartAgent(t *testing.T, w *ui.Headless) *agent.Client {
	t.Helper()
	ac := w.Agent()
	if _, err := ac.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	return ac
}

type observedChartHost struct {
	ui.Observed
	*host
}

func TestChartRunInView(t *testing.T) {
	for _, action := range []string{"XYClick", "XYBrush", "PieClick"} {
		t.Run(action, func(t *testing.T) {
			var source ui.Value[string]
			source.Set("event")
			var calls int
			var id, value string
			var dir ui.LayoutDirection
			record := func(cx *ui.Cx) {
				calls++
				id = cx.ID("root/chart/plot")
				dir = cx.LayoutDirection()
				value = source.Get(cx)
			}
			xy := Line("chart", S("a", []float64{1, 2, 3}))
			pie := Pie("chart", Slice("a", 1), Slice("b", 1))
			owner := &observedChartHost{host: &host{mk: func() ui.Element {
				switch action {
				case "XYClick":
					return xy.OnClick(func(cx *ui.Cx, _ Hover) { record(cx) })
				case "XYBrush":
					return xy.OnBrush(func(cx *ui.Cx, _ Range) { record(cx) })
				default:
					return pie.OnClick(func(cx *ui.Cx, _ Hover) { record(cx) })
				}
			}}}
			w := ui.NewHeadless(owner, ui.HeadlessOptions{LayoutDirection: ui.LayoutDirectionLeftToRight})
			t.Cleanup(w.Close)
			oldXY, oldPie := xy.view, pie.view
			w.Run(func(*ui.App) { w.Window().SetLayoutDirection(ui.LayoutDirectionRightToLeft) })
			plot := w.Find("root/chart/plot")
			if plot == nil || xy.view != oldXY || pie.view != oldPie {
				t.Fatalf("direction change lost or rebuilt the chart: %v", w.Errors())
			}
			before := owner.renders
			if action == "PieClick" {
				g := pie.view.geom
				w.ClickAt(plot.Bounds[0]+g.cx+g.outer/2, plot.Bounds[1]+g.cy)
			} else {
				x, y := plotPoint(t, w, xy, 1)
				if action == "XYClick" {
					w.ClickAt(x, y)
				} else {
					w.Drag(x, y, x+40, y)
				}
			}
			if calls != 1 || id != plot.ID || dir != ui.LayoutDirectionRightToLeft || value != "event" {
				t.Fatalf("calls=%d id=%q direction=%v value=%q", calls, id, dir, value)
			}
			if owner.renders != before || len(w.Errors()) != 0 {
				t.Fatalf("owner renders %d -> %d, errors %v", before, owner.renders, w.Errors())
			}
			w.Close()

			// An event read must leave the first tracked read to the next app.
			next, _ := headless(t, func() ui.Element {
				return ui.TextFrom(&source).ID("value")
			}, 300, 160)
			next.Run(func(*ui.App) { source.Set("bound") })
			if n := next.Find("root/value"); n == nil || n.Label != "bound" || len(next.Errors()) != 0 {
				t.Fatalf("second app: %+v, errors %v", n, next.Errors())
			}
		})
	}
}

func TestXYUnmountDuringDrag(t *testing.T) {
	for _, gesture := range []string{"click", "brush"} {
		t.Run(gesture, func(t *testing.T) {
			var removed ui.Value[bool]
			var clicks, brushes int
			c := Line("chart", S("a", []float64{1, 2, 3})).
				OnClick(func(*ui.Cx, Hover) { clicks++ }).
				OnBrush(func(*ui.Cx, Range) { brushes++ })
			w, owner := headless(t, func() ui.Element {
				return ui.Observe(func(cx *ui.Cx) ui.Element {
					if removed.Get(cx) {
						return ui.Div().ID("gone")
					}
					return c
				})
			}, 600, 300)
			before := owner.renders
			x, y := plotPoint(t, w, c, 1)
			w.PressAt(x, y)
			if gesture == "brush" {
				x += 40
				w.MoveAt(x, y)
			}
			if c.view.drag != dragActive {
				t.Fatal("drag did not start")
			}
			w.Run(func(*ui.App) { removed.Set(true) })
			if w.Find("root/chart/plot") != nil || w.Find("root/gone") == nil || c.view.drag != dragNone {
				t.Fatalf("unmount did not cancel the drag: %v", w.Errors())
			}
			w.ReleaseAt(x, y)
			if clicks != 0 || brushes != 0 || owner.renders != before || len(w.Errors()) != 0 {
				t.Fatalf("clicks=%d brushes=%d renders=%d -> %d errors=%v", clicks, brushes, before, owner.renders, w.Errors())
			}
		})
	}
}

func TestDiscardedChartOutputs(t *testing.T) {
	c := Line("xy", S("a", []float64{1, 2}), S("b", []float64{3, 4})).Legend(Bottom)
	w, _ := headless(t, func() ui.Element {
		// The chart has rendered but the frame has not committed. Repeat
		// both calls without building any of their results.
		return ui.Div().Column().Child(c).Child(ui.Observe(func(cx *ui.Cx) ui.Element {
			child := ui.KeyedState[chartView[*xyView]](cx, c.id)
			for range 3 {
				c.Build(cx)
				child.Render(cx)
			}
			return nil
		}))
	}, 600, 300)
	if err := w.Click("root/xy/legend/1"); err != nil {
		t.Fatal(err)
	}
	w.Focus("root/xy")
	if err := w.Press("end"); err != nil {
		t.Fatal(err)
	}
	w.Run(func(app *ui.App) {
		c = Line("xy", S("a", []float64{5, 6}), S("b", []float64{7, 8})).Legend(Bottom)
		app.SetTheme(ui.LightTheme())
	})
	if got := w.Find("root/xy").Value; got != "1: b 8" || len(w.Errors()) != 0 {
		t.Fatalf("rebuilt chart: %q, errors %v", got, w.Errors())
	}
}

func TestXYAfterFailedBuild(t *testing.T) {
	bad := errors.New("reject chart sibling")
	var clicks []Hover
	var brushes []Range
	var wrong int
	shown := Line("xy", S("a", []float64{1, 2, 3}), S("b", []float64{4, 5, 6})).
		Legend(Bottom).OnClick(func(_ *ui.Cx, h Hover) { clicks = append(clicks, h) }).
		OnBrush(func(_ *ui.Cx, r Range) { brushes = append(brushes, r) })
	other := Line("xy", S("other", []float64{9})).
		OnClick(func(*ui.Cx, Hover) { wrong++ })
	var reject bool
	w, _ := headless(t, func() ui.Element {
		if reject {
			return ui.Div().Column().Child(other).Child(ui.Fail(bad))
		}
		return ui.Div().Column().Child(shown)
	}, 600, 300)
	ac := chartAgent(t, w)
	invoke := func(action, arg string) {
		t.Helper()
		_, err := ac.Invoke(agent.InvokeParams{Action: action, Target: "root/xy", Arg: json.RawMessage(arg)})
		if reject {
			if agent.ErrorCode(err) != agent.ErrFailed {
				t.Fatalf("%s during rejected build: got %v, want %s", action, err, agent.ErrFailed)
			}
			return
		}
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	activateRejected := func(target string) {
		t.Helper()
		obs, err := ac.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ac.Act(agent.ActParams{Rev: obs.Rev, Op: agent.OpActivate, Target: target}); agent.ErrorCode(err) != agent.ErrFailed {
			t.Fatalf("activate %s during rejected build: got %v, want %s", target, err, agent.ErrFailed)
		}
	}
	x, y := plotPoint(t, w, shown, 1)
	left, _ := plotPoint(t, w, shown, 0)
	rebuild := func(fail bool) {
		t.Helper()
		n := len(w.Errors())
		w.Run(func(app *ui.App) { reject = fail; app.SetTheme(ui.LightTheme()) })
		if errs := w.Errors()[n:]; fail && (len(errs) == 0 || !strings.Contains(errs[0].Error(), bad.Error())) || !fail && len(errs) != 0 {
			t.Fatalf("reject=%v: %v", fail, errs)
		}
	}
	rebuild(true)
	if other.view == nil || !strings.HasPrefix(w.Find("root/xy").Value, "2 series") {
		t.Fatal("candidate did not build or replaced the presented chart")
	}
	invoke("chart.brush", `{"from":2,"to":1}`)
	invoke("chart.legend", "1")
	invoke("chart.point", "2")
	activateRejected("root/xy")
	// The legend selection cannot reach the screen until the sibling succeeds.
	if got := w.Find("root/xy").Value; !strings.HasPrefix(got, "2 series (a, b)") {
		t.Fatalf("changed the presented chart: %q", got)
	}
	if len(clicks) != 1 || clicks[0].Index != 2 || len(clicks[0].Values) != 2 ||
		clicks[0].Values[0].Series != "a" || clicks[0].Values[1].Series != "b" {
		t.Fatalf("activation used the wrong chart: %+v", clicks)
	}

	other.OnBrush(func(*ui.Cx, Range) { wrong++ })
	rebuild(true)
	invoke("chart.brush", `{"from":0,"to":2}`)
	w.ClickAt(x, y)
	w.Drag(left, y, x, y)
	if wrong != 0 || len(clicks) != 2 || clicks[1].Index != 1 || len(clicks[1].Values) != 2 ||
		clicks[1].Values[0].Series != "a" || clicks[1].Values[1].Series != "b" || len(brushes) != 3 ||
		brushes[0] != (Range{1, 2}) || brushes[1] != (Range{0, 2}) || brushes[2] != (Range{0, 1}) {
		t.Fatalf("wrong=%d, clicks=%+v, brushes=%v", wrong, clicks, brushes)
	}
	invoke("chart.point", "2")
	rebuild(false)
	if got := w.Find("root/xy").Value; got != "2: b 6" {
		t.Fatalf("lost interaction state on recovery: %q", got)
	}
	shown = other
	rebuild(false)
	invoke("chart.brush", `{"from":1,"to":2}`)
	if wrong != 1 || len(brushes) != 3 {
		t.Fatalf("replacement callback: %d, %v", wrong, brushes)
	}
}

func TestXYHitAfterFailedDraw(t *testing.T) {
	for _, failAt := range []string{"plot", "sibling"} {
		t.Run(failAt, func(t *testing.T) {
			var reject, small bool
			var hitY float64
			var hits int
			c := XY("xy").Legend(Bottom).Layers(
				Lines(S("small", []float64{1, 2}), S("large", []float64{100, 200})),
				Draw(func(_ *ui.Painter, s Scales) {
					small = s.InvertY(s.Top()) < 10
					if reject && small && failAt == "plot" {
						panic("reject plot")
					}
				}).Hit(func(s Scales, x, y float32) (int, bool) {
					hits++
					hitY = s.InvertY(y)
					if hitY > 50 {
						return 1, true
					}
					return 0, true
				}))
			w, parent := headless(t, func() ui.Element {
				return ui.Div().Column().Child(c, ui.Canvas(func(*ui.Painter) {
					if reject && small && failAt == "sibling" {
						panic("reject sibling")
					}
				}).Height(12).WidthFull())
			}, 600, 300)
			ac := chartAgent(t, w)
			x, y := plotPoint(t, w, c, 0)
			hit := func(want int) float64 {
				t.Helper()
				before := hits
				w.HoverAt(x+20, y)
				if hits == before || !c.view.hovering || c.view.hoverIdx != want {
					t.Fatalf("hit calls %d -> %d, hovered point %d, want %d", before, hits, c.view.current(), want)
				}
				return hitY
			}
			old := hit(1)
			summary, renders := w.Find("root/xy").Value, parent.renders
			reject = true
			_, err := ac.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/xy", Arg: json.RawMessage("0")})
			errs := w.Errors()
			if agent.ErrorCode(err) != agent.ErrFailed || len(errs) == 0 || !strings.Contains(errs[0].Error(), "reject "+failAt) {
				t.Fatalf("expected a rejected draw, got %v, errors %v", err, errs)
			}
			if got := hit(1); got != old || w.Find("root/xy").Value != summary || parent.renders != renders {
				t.Fatalf("failed redraw: hit %v -> %v, summary %q, parent renders %d -> %d", old, got, w.Find("root/xy").Value, renders, parent.renders)
			}
			reject = false
			// The first move still hits the old picture, then commits the legend.
			if got := hit(1); got != old || !strings.HasPrefix(w.Find("root/xy").Value, "1 series (small; hidden: large)") {
				t.Fatalf("recovery: hit %v, summary %q, errors %v", got, w.Find("root/xy").Value, w.Errors())
			}
			if got := hit(0); got < 1 || got > 2 {
				t.Fatalf("committed hit = %v, want the small series scale", got)
			}
		})
	}
}

func TestXYPointAfterOffscreenUpdate(t *testing.T) {
	var draws int
	values := []float64{1}
	w, _ := headless(t, func() ui.Element {
		c := Line("xy", S("data", values)).Height(180).
			Add(Draw(func(*ui.Painter, Scales) { draws++ }))
		return ui.Div().ID("scroll").Column().Height(200).OverflowYScroll().
			Child(c, ui.Div().Height(400).Shrink(0))
	}, 600, 300)
	ac := chartAgent(t, w)
	if draws == 0 {
		t.Fatal("missing initial draw")
	}
	if err := w.Scroll("root/scroll", 250); err != nil {
		t.Fatal(err)
	}
	before := draws
	w.Run(func(app *ui.App) {
		values = []float64{1, 2}
		app.SetTheme(ui.LightTheme())
	})
	_, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/scroll/xy", Arg: json.RawMessage("1")})
	if err != nil || len(w.Errors()) != 0 || draws != before {
		t.Fatalf("offscreen highlight: %v, frame errors %v, draws %d -> %d", err, w.Errors(), before, draws)
	}
	if got := w.Find("root/scroll/xy").Value; got != "1: data 2" || w.Find("root/scroll/xy/plot/tip") != nil {
		t.Fatalf("offscreen value %q, want a semantic highlight without a tooltip", got)
	}
	if err := w.Scroll("root/scroll", -250); err != nil {
		t.Fatal(err)
	}
	p := w.Find("root/scroll/xy/plot")
	tip := w.Find("root/scroll/xy/plot/tip")
	if draws == before || tip == nil || tipText(tip) != "1|data|2" || tip.Bounds[0] < p.Bounds[0]+p.Bounds[2]/2 || len(w.Errors()) != 0 {
		t.Fatalf("restored plot: draws %d -> %d, tooltip %+v, errors %v", before, draws, tip, w.Errors())
	}
}

func TestPieAfterFailedBuild(t *testing.T) {
	var clicks []string
	shown := Pie("pie", Slice("a", 1), Slice("b", 1)).
		OnClick(func(_ *ui.Cx, h Hover) { clicks = append(clicks, h.Label) })
	other := Pie("pie", Slice("other", 1)).OnClick(func(*ui.Cx, Hover) { clicks = append(clicks, "wrong") })
	var reject bool
	w, _ := headless(t, func() ui.Element {
		if reject {
			return ui.Div().Column().Child(other).Child(ui.Fail(errors.New("reject pie sibling")))
		}
		return ui.Div().Column().Child(shown)
	}, 500, 300)
	ac := chartAgent(t, w)
	plot, g := w.Find("root/pie/plot"), shown.view.geom
	w.Run(func(app *ui.App) { reject = true; app.SetTheme(ui.LightTheme()) })
	if errs := w.Errors(); other.view == nil || len(errs) == 0 || !strings.Contains(errs[0].Error(), "reject pie sibling") {
		t.Fatalf("expected a rejected candidate: %v", errs)
	}
	if _, err := ac.Invoke(agent.InvokeParams{Action: "chart.point", Target: "root/pie", Arg: json.RawMessage("1")}); agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("chart.point during rejected build: got %v, want %s", err, agent.ErrFailed)
	}
	obs, err := ac.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Act(agent.ActParams{Rev: obs.Rev, Op: agent.OpActivate, Target: "root/pie"}); agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("activate root/pie during rejected build: got %v, want %s", err, agent.ErrFailed)
	}
	w.ClickAt(plot.Bounds[0]+g.cx-g.outer/2, plot.Bounds[1]+g.cy)
	if got := strings.Join(clicks, ","); got != "b,b" {
		t.Fatalf("wrong slices %q", got)
	}
}

func TestMissingBrushHandler(t *testing.T) {
	m := &model{id: "plain"}
	if err := m.agentBrush(nil, brushArg{From: json.RawMessage("0"), To: json.RawMessage("1")}); !errors.Is(err, ui.ErrInvalidInput) {
		t.Fatalf("missing callback: %v", err)
	}
}

// A value component rebuilds without invalidating the parent. Clearing
// err lets the next child-only render commit after one rejected frame.
type transientSibling struct {
	*ui.ComponentBase
	err *error
}

func (s transientSibling) Build(*ui.Cx) ui.Element { return ui.Fail(*s.err) }

func TestChartHandleRedrawAfterFailedBuild(t *testing.T) {
	var handle *ui.Handle
	shown := Line("chart", S("a", []float64{1, 2})).Add(Tooltip().Content(func(cx *ui.Cx, h Hover) ui.Element {
		handle = cx.Handle()
		return ui.Text(h.Label)
	}))
	other := Line("chart", S("other", []float64{9}))
	current := shown
	var err error
	w, parent := headless(t, func() ui.Element {
		return ui.Div().Column().Child(current).Child(transientSibling{err: &err})
	}, 600, 300)
	w.Focus("root/chart")
	if pressErr := w.Press("end"); pressErr != nil || handle == nil {
		t.Fatalf("highlight: %v, handle %v", pressErr, handle)
	}
	w.Run(func(app *ui.App) {
		current, err = other, errors.New("reject sibling")
		app.SetTheme(ui.LightTheme())
	})
	if errs := w.Errors(); other.view == nil || len(errs) != 1 || !strings.Contains(errs[0].Error(), err.Error()) {
		t.Fatalf("expected a rejected candidate: %v", errs)
	}
	w.Run(func(*ui.App) { current, err = shown, nil })
	// First redraw fulfills the pending SetTheme dirty flag (re-rendering both
	// parent and the chart child view) without leaking other; a subsequent
	// handle.Update must re-render only the chart child view.
	before, renders := parent.renders, w.Renders()
	handle.Update(func(*ui.Cx) {})
	w.Settle()
	if got := w.Find("root/chart").Value; got != "1: a 2" || parent.renders != before+1 || w.Renders() != renders+2 || len(w.Errors()) != 1 {
		t.Fatalf("first redraw: %q, parent %d -> %d, total %d -> %d, errors %v", got, before, parent.renders, renders, w.Renders(), w.Errors())
	}
	settled, settledTotal := parent.renders, w.Renders()
	handle.Update(func(*ui.Cx) {})
	w.Settle()
	if got := w.Find("root/chart").Value; got != "1: a 2" || parent.renders != settled || w.Renders() != settledTotal+1 || len(w.Errors()) != 1 {
		t.Fatalf("second redraw: %q, parent %d -> %d, total %d -> %d, errors %v", got, settled, parent.renders, settledTotal, w.Renders(), w.Errors())
	}
}

func rejectOnce(t *testing.T, shown, other ui.Element) (*ui.Headless, *host) {
	t.Helper()
	var err error
	current := shown
	w, h := headless(t, func() ui.Element {
		return ui.Div().Column().Child(current).Child(transientSibling{err: &err})
	}, 600, 300)
	w.Focus("root/chart")
	w.Run(func(app *ui.App) {
		current, err = other, errors.New("transient sibling failure")
		app.SetTheme(ui.LightTheme())
	})
	if errs := w.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), err.Error()) {
		t.Fatalf("expected one failed build: %v", errs)
	}
	w.Run(func(*ui.App) { current, err = shown, nil })
	return w, h
}

func TestChildRedrawAfterFailedBuild(t *testing.T) {
	for _, kind := range []string{"xy", "pie"} {
		t.Run(kind, func(t *testing.T) {
			var clicks []string
			click := func(_ *ui.Cx, h Hover) { clicks = append(clicks, h.Values[0].Series) }
			var w *ui.Headless
			var parent *host
			var x, y float32
			var want string
			if kind == "xy" {
				a := Line("chart", S("a", []float64{1, 2, 3}), S("b", []float64{4, 5, 6})).Legend(Bottom).OnClick(click)
				b := Line("chart", S("other", []float64{9})).OnClick(click)
				w, parent = rejectOnce(t, a, b)
				if b.view == nil {
					t.Fatal("missing XY candidate")
				}
				x, y = plotPoint(t, w, a, 1)
				want = "2: a 3, b 6"
			} else {
				a := Pie("chart", Slice("a", 1), Slice("b", 1)).OnClick(click)
				b := Pie("chart", Slice("other", 1)).OnClick(click)
				w, parent = rejectOnce(t, a, b)
				if b.view == nil {
					t.Fatal("missing pie candidate")
				}
				p, g := w.Find("root/chart/plot"), a.view.geom
				x, y = p.Bounds[0]+g.cx-g.outer/2, p.Bounds[1]+g.cy
				want = "b: 1 (50%)"
			}
			before := parent.renders
			summary := w.Find("root/chart").Value
			w.HoverAt(x, y)
			if got := w.Find("root/chart").Value; got != summary || strings.Contains(got, "other") || w.Find("root/chart/plot/tip") == nil {
				t.Fatalf("hover: %q, errors %v", got, w.Errors())
			}
			// Hover fulfills the pending SetTheme dirty flag once; subsequent local
			// interactions must not re-render parent.
			if parent.renders != before+1 || len(w.Errors()) != 1 {
				t.Fatalf("first recovery render: parent %d -> %d, errors %v", before, parent.renders, w.Errors())
			}
			settled := parent.renders
			if err := w.Press("end"); err != nil {
				t.Fatal(err)
			}
			if got := w.Find("root/chart").Value; got != want {
				t.Fatalf("keyboard: %q, want %q", got, want)
			}
			if kind == "xy" {
				if err := w.Click("root/chart/legend/1"); err != nil {
					t.Fatal(err)
				}
				if got := w.Find("root/chart").Value; got != "2: b 6" {
					t.Fatalf("legend: %q", got)
				}
			}
			if parent.renders != settled || len(w.Errors()) != 1 {
				t.Fatalf("parent renders %d -> %d, errors %v", settled, parent.renders, w.Errors())
			}
			w.ClickAt(x, y)
			if got := strings.Join(clicks, ","); got != "b" {
				t.Fatalf("clicked %q", got)
			}
		})
	}
}

func TestChartConsecutiveFailedBuildsKeepShown(t *testing.T) {
	for _, kind := range []string{"xy", "pie"} {
		t.Run(kind, func(t *testing.T) {
			var err error
			var handle *ui.Handle
			var shown, current, other1, other2 ui.Element
			var x, y float32
			var want string

			if kind == "xy" {
				xyShown := Line("chart", S("a", []float64{1, 2, 3}), S("b", []float64{4, 5, 6})).Add(
					Tooltip().Content(func(cx *ui.Cx, h Hover) ui.Element {
						handle = cx.Handle()
						return ui.Text(h.Label)
					}),
				)
				shown = xyShown
				other1 = Line("chart", S("other1", []float64{9}))
				other2 = Line("chart", S("other2", []float64{8}))
				current = shown
				w, parent := headless(t, func() ui.Element {
					return ui.Div().Column().Child(current).Child(transientSibling{err: &err})
				}, 600, 300)
				w.Focus("root/chart")
				x, y = plotPoint(t, w, xyShown, 1)
				want = "2: a 3, b 6"

				w.Run(func(app *ui.App) {
					current, err = other1, errors.New("fail 1")
					app.SetTheme(ui.LightTheme())
				})
				w.Run(func(app *ui.App) {
					current, err = other2, errors.New("fail 2")
					app.SetTheme(ui.DarkTheme())
				})
				if errs := w.Errors(); len(errs) != 2 {
					t.Fatalf("expected 2 failed candidate errors, got %v", errs)
				}

				w.Run(func(*ui.App) { current, err = shown, nil })
				before, renders := parent.renders, w.Renders()
				summary := w.Find("root/chart").Value
				w.HoverAt(x, y)
				if got := w.Find("root/chart").Value; got != summary || strings.Contains(got, "other") || w.Find("root/chart/plot/tip") == nil || handle == nil {
					t.Fatalf("hover after 2 failures: %q, handle=%v, errors %v", got, handle, w.Errors())
				}
				if parent.renders != before+1 || len(w.Errors()) != 2 {
					t.Fatalf("first recovery render after 2 failures: parent %d->%d, errors %v", before, parent.renders, w.Errors())
				}
				settled := parent.renders
				if pressErr := w.Press("end"); pressErr != nil {
					t.Fatal(pressErr)
				}
				if got := w.Find("root/chart").Value; got != want {
					t.Fatalf("keyboard after 2 failures: %q, want %q", got, want)
				}
				rendersBeforeHandle := w.Renders()
				handle.Update(func(*ui.Cx) {})
				w.Settle()
				if got := w.Find("root/chart").Value; got != want || parent.renders != settled || w.Renders() != rendersBeforeHandle+1 || rendersBeforeHandle <= renders || len(w.Errors()) != 2 {
					t.Fatalf("handle redraw after 2 failures: %q, parent %d->%d, renders %d->%d->%d, errors %v",
						got, settled, parent.renders, renders, rendersBeforeHandle, w.Renders(), w.Errors())
				}
			} else {
				pieShown := Pie("chart", Slice("a", 1), Slice("b", 1))
				shown = pieShown
				other1 = Pie("chart", Slice("other1", 1))
				other2 = Pie("chart", Slice("other2", 1))
				current = shown
				w, parent := headless(t, func() ui.Element {
					return ui.Div().Column().Child(current).Child(transientSibling{err: &err})
				}, 600, 300)
				w.Focus("root/chart")
				p, g := w.Find("root/chart/plot"), pieShown.view.geom
				x, y = p.Bounds[0]+g.cx-g.outer/2, p.Bounds[1]+g.cy
				want = "b: 1 (50%)"

				w.Run(func(app *ui.App) {
					current, err = other1, errors.New("fail 1")
					app.SetTheme(ui.LightTheme())
				})
				w.Run(func(app *ui.App) {
					current, err = other2, errors.New("fail 2")
					app.SetTheme(ui.DarkTheme())
				})
				if errs := w.Errors(); len(errs) != 2 {
					t.Fatalf("expected 2 failed candidate errors, got %v", errs)
				}

				w.Run(func(*ui.App) { current, err = shown, nil })
				before := parent.renders
				summary := w.Find("root/chart").Value
				w.HoverAt(x, y)
				if got := w.Find("root/chart").Value; got != summary || strings.Contains(got, "other") || w.Find("root/chart/plot/tip") == nil {
					t.Fatalf("pie hover after 2 failures: %q, errors %v", got, w.Errors())
				}
				if parent.renders != before+1 || len(w.Errors()) != 2 {
					t.Fatalf("pie first recovery render after 2 failures: parent %d->%d, errors %v", before, parent.renders, w.Errors())
				}
				settled := parent.renders
				if pressErr := w.Press("end"); pressErr != nil {
					t.Fatal(pressErr)
				}
				if got := w.Find("root/chart").Value; got != want || parent.renders != settled || len(w.Errors()) != 2 {
					t.Fatalf("pie after 2 failures: %q, parent %d->%d, errors %v", got, settled, parent.renders, w.Errors())
				}
			}
		})
	}
}

type chartChildView struct {
	render func(*ui.Cx) ui.Element
}

func (v *chartChildView) Render(cx *ui.Cx) ui.Element { return v.render(cx) }

func TestChartCleanParentZeroRerunAfterChildFailure(t *testing.T) {
	var handle *ui.Handle
	var trigger ui.Value[int]
	var err error
	useOther := false
	shown := Line("chart", S("a", []float64{1, 2, 3}), S("b", []float64{4, 5, 6})).Add(
		Tooltip().Content(func(cx *ui.Cx, h Hover) ui.Element {
			handle = cx.Handle()
			return ui.Text(h.Label)
		}),
	)
	other := Line("chart", S("other", []float64{9}))
	child := &chartChildView{render: func(cx *ui.Cx) ui.Element {
		_ = trigger.Get(cx)
		cur := shown
		if useOther {
			cur = other
		}
		return ui.Div().Column().Child(cur).Child(transientSibling{err: &err})
	}}
	w, parent := headless(t, func() ui.Element {
		return ui.Div().Column().Child(ui.Embed(child))
	}, 600, 300)
	w.Focus("root/chart")
	if pressErr := w.Press("end"); pressErr != nil || handle == nil {
		t.Fatalf("initial highlight: %v, handle %v", pressErr, handle)
	}
	x, y := plotPoint(t, w, shown, 1)
	before := parent.renders

	// Dirty only the nested child view (never calling app.SetTheme), so parent stays clean.
	w.Run(func(*ui.App) {
		useOther, err = true, errors.New("child failure")
		trigger.Set(1)
	})
	if errs := w.Errors(); other.view == nil || len(errs) != 1 || !strings.Contains(errs[0].Error(), "child failure") {
		t.Fatalf("expected single rejected child build: %v", errs)
	}
	w.Run(func(*ui.App) { useOther, err = false, nil })

	// Follow-up handle.Update, hover, and keyboard interactions must keep parent at zero reruns.
	handle.Update(func(*ui.Cx) {})
	w.Settle()
	if got := w.Find("root/chart").Value; got != "2: a 3, b 6" || parent.renders != before || len(w.Errors()) != 1 {
		t.Fatalf("handle redraw after child failure: %q, parent %d -> %d, errors %v", got, before, parent.renders, w.Errors())
	}
	w.HoverAt(x, y)
	if got := w.Find("root/chart").Value; strings.Contains(got, "other") || w.Find("root/chart/plot/tip") == nil || parent.renders != before {
		t.Fatalf("hover after child failure: %q, parent %d -> %d, errors %v", got, before, parent.renders, w.Errors())
	}
	if pressErr := w.Press("home"); pressErr != nil {
		t.Fatal(pressErr)
	}
	if got := w.Find("root/chart").Value; got != "0: a 1, b 4" || parent.renders != before || len(w.Errors()) != 1 {
		t.Fatalf("keyboard after child failure: %q, parent %d -> %d, errors %v", got, before, parent.renders, w.Errors())
	}
}
