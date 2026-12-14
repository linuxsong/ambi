//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package chart

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

// showcase returns the five kinds of chart, each with data that exercises
// its features.
func showcase() []func() ui.Element {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	ts := times(t0, time.Minute, 120)
	p50, p99 := wave(120, 0), wave(120, 1)
	for i := range p99 {
		p99[i] += 40
	}
	p50[40], p50[41] = math.NaN(), math.NaN() // a gap
	starts := times(t0, 5*time.Minute, 24)
	ends := times(t0.Add(5*time.Minute), 5*time.Minute, 24)
	counts := make([]float64, 24)
	for i := range counts {
		counts[i] = float64(20 + (i*37)%90)
	}
	return []func() ui.Element{
		func() ui.Element {
			return Line("line", S("p50", p50), S("p99", p99)).XTime(ts).Curve(Monotone).YFromZero().
				Legend(Bottom).Title("Latency (ms)")
		},
		func() ui.Element {
			return Area("area", S("qps", wave(120, 2))).XTime(ts).Gradient().Title("Requests per second")
		},
		func() ui.Element {
			return Bar("bar", S("count", []float64{930, 120, 48, 12, 3})).
				XCategories([]string{"200", "301", "404", "500", "503"}).Title("Status codes")
		},
		func() ui.Element {
			return XY("hist").XTime(starts).Until(ends).Height(140).Layers(
				Grid().Y(), AxisLeft().Ticks(3), AxisBottom().TickTimes(t0, t0.Add(time.Hour), t0.Add(2*time.Hour)).Rule(),
				Bars(S("logs", counts)), Highlight(), Tooltip(), Brush()).
				OnBrush(func(cx *ui.Cx, r Range) {})
		},
		func() ui.Element {
			return Pie("pie", Slice("200", 930), Slice("301", 120), Slice("404", 48), Slice("500", 12)).
				Donut(0.6).PadAngle(0.02).Title("Share")
		},
		func() ui.Element {
			return ui.Div().Row().Gap(12).AlignItems(ui.Center).
				Child(ui.Text("CPU")).
				Child(ui.Div().Width(160).Child(Sparkline("cpu", wave(60, 3)).Area()))
		},
	}
}

func shot(t *testing.T, w *ui.Headless) *image.RGBA {
	t.Helper()
	img, err := w.Screenshot()
	if errors.Is(err, ui.ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func save(t *testing.T, img image.Image, name string) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestChartScreenshots renders every kind of chart with the GPU renderer
// offscreen, light and dark, hovering a point, and checks that series
// colors reach the pixels. With $AMBI_SCREENSHOT_DIR set it writes
// chart-*.png there for review.
func TestChartScreenshots(t *testing.T) {
	names := []string{"line", "area", "bar", "hist", "pie", "sparkline"}
	for i, mk := range showcase() {
		for _, dark := range []bool{false, true} {
			v := &host{mk: mk}
			w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 560, Height: 300, Scale: 2, SystemFonts: true})
			th := ui.LightTheme()
			if dark {
				th = ui.DarkTheme()
			}
			w.App().SetTheme(th)
			w.Settle()
			if errs := w.Errors(); len(errs) > 0 {
				t.Fatal(errs)
			}
			if names[i] == "pie" {
				// Sample before hovering: a tooltip can cover the ring.
				n := w.Find("root/pie/plot")
				if n == nil {
					t.Fatal("no pie plot")
				}
				checkDonut(t, shot(t, w), n.Bounds, Palette(th))
			}
			// Hover the middle of the plot so the highlight and tooltip show.
			if n := w.Find("root/" + names[i] + "/plot"); n != nil && names[i] != "sparkline" {
				x, y := n.Bounds[0]+n.Bounds[2]*0.55, n.Bounds[1]+n.Bounds[3]*0.5
				if names[i] == "pie" { // on the ring, left of 12 o'clock
					x, y = n.Bounds[0]+n.Bounds[2]*0.4, n.Bounds[1]+n.Bounds[3]*0.12
				}
				w.HoverAt(x, y)
			}
			img := shot(t, w)
			suffix := "-light.png"
			if dark {
				suffix = "-dark.png"
			}
			save(t, img, "chart-"+names[i]+suffix)
			want := Palette(th)[0]
			if names[i] != "pie" && !hasColor(img, want) {
				t.Errorf("%s%s: no pixel of the first series color", names[i], suffix)
			}
			w.Close()
		}
	}
}

func checkDonut(t *testing.T, img *image.RGBA, plot [4]float32, colors []ui.Color) {
	t.Helper()
	cx, cy := plot[0]+plot[2]/2, plot[1]+plot[3]/2
	outer := min(plot[2], plot[3])/2 - 2
	r := outer * 0.8 // halfway between the 60% hole and the rim
	hole := [4]float32{cx - outer*0.4, cy - outer*0.4, outer * 0.8, outer * 0.8}
	// Clockwise from noon, inside each of the 930/120/48/12 sectors.
	for i, degrees := range []float64{150, 319, 347, 357.5} {
		a := degrees * math.Pi / 180
		x, y := cx+r*float32(math.Sin(a)), cy-r*float32(math.Cos(a))
		if !regionHas(img, [4]float32{x - 1, y - 1, 2, 2}, 2, colors[i]) {
			t.Errorf("missing sector %d near (%g, %g)", i, x, y)
		}
		if regionHas(img, hole, 2, colors[i]) {
			t.Errorf("sector %d fills the donut hole", i)
		}
	}
}

// hasColor reports whether img has a pixel within 3/255 of c.
func hasColor(img *image.RGBA, c ui.Color) bool {
	r, g, b := uint8(c.R*255+0.5), uint8(c.G*255+0.5), uint8(c.B*255+0.5)
	d := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 3 }
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if d(img.Pix[i], r) && d(img.Pix[i+1], g) && d(img.Pix[i+2], b) {
			return true
		}
	}
	return false
}

// TestPrivateChartScreenshot checks that Agent screenshots below Sensitive
// mask a Private chart (D050).
func TestPrivateChartScreenshot(t *testing.T) {
	v := &host{mk: func() ui.Element {
		return Line("secret", S("revenue", wave(50, 0))).Private()
	}}
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 400, Height: 260})
	defer w.Close()
	w.Run(func(app *ui.App) { app.SetAgentCapability(ui.Sensitive) })
	for _, cp := range []string{agent.CapInteract, agent.CapSensitive} {
		c := w.Agent()
		if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{cp}}); err != nil {
			t.Fatal(err)
		}
		res, err := c.Screenshot(agent.ScreenshotParams{})
		if err != nil {
			if strings.Contains(err.Error(), ui.ErrNoRenderer.Error()) {
				t.Skip(err)
			}
			t.Fatal(err)
		}
		dec, err := png.Decode(bytes.NewReader(res.PNG))
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(dec.Bounds())
		draw.Draw(img, img.Bounds(), dec, image.Point{}, draw.Src)
		if shown := hasColor(img, lightPalette[0]); shown != (cp == agent.CapSensitive) {
			t.Errorf("%s: series color shown = %v", cp, shown)
		}
	}
}

// regionHas reports whether the window rectangle r (logical pixels) of img
// rendered at scale has a pixel within 3/255 of c.
func regionHas(img *image.RGBA, r [4]float32, scale float32, c ui.Color) bool {
	rect := image.Rect(int(r[0]*scale), int(r[1]*scale), int((r[0]+r[2])*scale), int((r[1]+r[3])*scale))
	sub, ok := img.SubImage(rect.Intersect(img.Bounds())).(*image.RGBA)
	if !ok || sub.Rect.Empty() {
		return false
	}
	cp := image.NewRGBA(sub.Rect)
	draw.Draw(cp, cp.Rect, sub, sub.Rect.Min, draw.Src)
	return hasColor(cp, c)
}

// TestUsageScreenshots covers the changes made after the first real uses
// (ADR-006 section 9): a legend with hidden series, isolated points,
// truncated category labels and a zoomed (clipped) chart.
func TestUsageScreenshots(t *testing.T) {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	ts := times(t0, time.Minute, 60)
	nan := math.NaN()
	open := func(mk func() ui.Element) *ui.Headless {
		w := ui.NewHeadless(&host{mk: mk}, ui.HeadlessOptions{Width: 560, Height: 300, Scale: 2, SystemFonts: true})
		t.Cleanup(w.Close)
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		return w
	}
	plotRect := func(w *ui.Headless, id string) [4]float32 {
		n := w.Find("root/" + id + "/plot")
		if n == nil {
			t.Fatalf("no %s/plot", id)
		}
		return n.Bounds
	}

	// Legend: clicking b shows only b; a's color is gone from the plot and
	// its swatch is hollow.
	var lc *XYChart
	w := open(func() ui.Element {
		lc = Line("legend", S("a", wave(60, 0)), S("b", wave(60, 1)), S("c", wave(60, 2))).XTime(ts).
			Legend(Bottom).Title("Legend: only b")
		return lc
	})
	if err := w.Click("root/legend/legend/1"); err != nil {
		t.Fatal(err)
	}
	img := shot(t, w)
	save(t, img, "usage-legend-solo.png")
	pr := plotRect(w, "legend")
	if regionHas(img, pr, 2, lightPalette[0]) || !regionHas(img, pr, 2, lightPalette[1]) {
		t.Error("legend solo: wrong series in the plot")
	}
	if !regionHas(img, w.Find("root/legend/legend/0").Bounds, 2, lightPalette[0]) {
		t.Error("hidden series has no (hollow) swatch")
	}

	// Isolated points at 10 and 50, plus a separate segment at 30–31.
	iso := make([]float64, 60)
	for i := range iso {
		iso[i] = nan
	}
	iso[10], iso[30], iso[31], iso[50] = 70, 40, 45, 20
	var scales Scales
	w = open(func() ui.Element {
		return Line("iso", S("a", wave(60, 0)), S("b", iso)).XTime(ts).Title("Isolated points").Legend(Bottom).
			Add(Draw(func(_ *ui.Painter, s Scales) { scales = s }))
	})
	img = shot(t, w)
	save(t, img, "usage-isolated.png")
	pr = plotRect(w, "iso")
	for _, i := range []int{10, 50} {
		x, y := pr[0]+scales.XTime(ts[i]), pr[1]+scales.Y(iso[i])
		// Inside the 3.25px dot but beyond a 1px round line cap.
		if !regionHas(img, [4]float32{x + 1.75, y - 0.5, 1, 1}, 2, lightPalette[1]) {
			t.Errorf("missing isolated marker at %d", i)
		}
	}
	for _, i := range []int{15, 35} {
		x0, x1 := scales.XTime(ts[i]), scales.XTime(ts[i+10])
		gap := [4]float32{pr[0] + x0, pr[1] + scales.Top(), x1 - x0, scales.Bottom() - scales.Top()}
		if regionHas(img, gap, 2, lightPalette[1]) {
			t.Errorf("series b drawn across missing values %d–%d", i, i+10)
		}
	}

	// Category labels truncated with an ellipsis.
	w = open(func() ui.Element {
		return Bar("cats", S("errors", []float64{12, 30, 7, 55, 3, 18, 9, 22})).
			XCategories([]string{"/api/orders/list", "/api/users/me", "/api/search/suggest", "/api/pay/confirm",
				"/api/login", "/healthz", "/api/cart/items", "/api/admin/reports"}).Title("Truncated categories")
	})
	save(t, shot(t, w), "usage-categories.png")

	// Zoomed with XTimeDomain: the line stops at the plot edges.
	var zc *XYChart
	w = open(func() ui.Element {
		zc = Line("zoom", S("a", wave(60, 0))).XTime(ts).XTimeDomain(ts[20], ts[35]).Points().Title("Zoomed 09:20 to 09:35")
		return zc
	})
	img = shot(t, w)
	save(t, img, "usage-zoom.png")
	pr = plotRect(w, "zoom")
	p := zc.view.plot
	left := [4]float32{pr[0], pr[1] + p.top, p.left - 1, p.bottom - p.top}
	right := [4]float32{pr[0] + p.right + 1, pr[1] + p.top, pr[2] - p.right - 1, p.bottom - p.top}
	if regionHas(img, left, 2, lightPalette[0]) || regionHas(img, right, 2, lightPalette[0]) {
		t.Error("zoomed series drawn outside the plot area")
	}
	if !regionHas(img, [4]float32{pr[0] + p.left, pr[1] + p.top, p.right - p.left, p.bottom - p.top}, 2, lightPalette[0]) {
		t.Error("zoomed series not drawn")
	}
}

// TestChartStyleOptionsScreenshots compares opt-in styles with the legacy
// defaults, including negative data and series with different peaks.
func TestChartStyleOptionsScreenshots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		v := &host{mk: func() ui.Element {
			series := []*Series{S("high", []float64{-8, 12, 38, 65, 40, 18}), S("low", []float64{8, 15, 20, 18, 12, 5})}
			makeChart := func(id, title string, bottom, local, fixed bool) ui.Element {
				a := Areas(series...).Curve(Monotone).FillOpacity(0.5)
				if bottom {
					a.BaselineBottom()
				}
				if local {
					a.GradientInArea()
				} else {
					a.Gradient()
				}
				c := XY(id).Title(title).Legend(Bottom).Height(290).Layers(Grid().Y(), AxisLeft(), AxisBottom(), a,
					Lines(series...).Curve(Monotone).Points().PointSize(3), Highlight().PointSize(8))
				if fixed {
					c.YMin(0)
				} else {
					c.YFromZero()
				}
				return ui.Div().Column().Grow(1).Basis(0).MinWidth(0).Child(c)
			}
			return ui.Div().Column().Gap(20).
				Child(ui.Div().Row().Gap(20).
					Child(makeChart("fixed", "Fixed minimum 0 / area gradient", true, true, true)).
					Child(makeChart("included", "Include zero / area gradient", true, true, false))).
				Child(ui.Div().Row().Gap(20).
					Child(makeChart("bottom", "Bottom baseline / area gradient", true, true, false)).
					Child(makeChart("legacy", "Zero baseline / plot gradient (default)", false, false, false)))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1000, Height: 660, Scale: 2, SystemFonts: true})
		th, suffix := ui.LightTheme(), "light"
		if dark {
			th, suffix = ui.DarkTheme(), "dark"
		}
		w.App().SetTheme(th)
		w.Settle()
		w.Focus("root/fixed")
		w.Press("end")
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		img := shot(t, w)
		if !hasColor(img, Palette(th)[0]) {
			t.Fatal("missing series color")
		}
		save(t, img, "chart-options-"+suffix+".png")
		w.Close()
	}
}
