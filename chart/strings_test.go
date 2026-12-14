package chart

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/linuxsong/ambi/ui"
)

func TestSummaryStrings(t *testing.T) {
	t.Run("default_strings_fields_and_templates", func(t *testing.T) {
		def := DefaultStrings()
		if def.XYSummary == nil || def.XYPoint == nil || def.PieSummary == nil || def.PieSlice == nil || def.Missing != "–" {
			t.Fatalf("DefaultStrings incomplete: %+v", def)
		}
		gotXY := def.XYSummary(XYSummary{
			Series: []SeriesSummary{{Name: "p99", Min: "10", Max: "90", Latest: "50"}},
			Hidden: []string{"p50", "p95"},
			Points: 12,
			Total:  60,
			XFrom:  "09:00",
			XTo:    "09:11",
		})
		wantXY := "1 series (p99; hidden: p50, p95), 12 of 60 points; x 09:00 to 09:11; p99: min 10, max 90, latest 50"
		if gotXY != wantXY {
			t.Fatalf("default XYSummary = %q, want %q", gotXY, wantXY)
		}
		gotIdx := def.XYSummary(XYSummary{
			Series: []SeriesSummary{{Name: "v", Min: "–", Max: "–", Latest: "–"}},
			Points: 3,
			Total:  3,
		})
		if want := "1 series (v), 3 points; v: min –, max –, latest –"; gotIdx != want {
			t.Fatalf("default index XYSummary = %q, want %q", gotIdx, want)
		}
		gotPt := def.XYPoint(XYPoint{
			X:      "09:00",
			Values: []SeriesValue{{Series: "a", Value: "10 ms"}, {Series: "b", Value: "–"}},
		})
		if want := "09:00: a 10 ms, b –"; gotPt != want {
			t.Fatalf("default XYPoint = %q, want %q", gotPt, want)
		}
		gotPie := def.PieSummary(PieSummary{
			Slices: []SliceSummary{{Name: "200", Value: "930", Share: "98.7%"}, {Name: "500", Value: "12", Share: "1.3%"}},
			Total:  "942",
		})
		if want := "2 slices, total 942; 200: 930 (98.7%); 500: 12 (1.3%)"; gotPie != want {
			t.Fatalf("default PieSummary = %q, want %q", gotPie, want)
		}
		gotSlice := def.PieSlice(SliceSummary{Name: "500", Value: "12", Share: "1.3%"})
		if want := "500: 12 (1.3%)"; gotSlice != want {
			t.Fatalf("default PieSlice = %q, want %q", gotSlice, want)
		}
	})

	t.Run("custom_templates_missing_and_live_switch_with_memo", func(t *testing.T) {
		ts := times(t0, time.Minute, 4)
		var capturedXY XYSummary
		var capturedPt XYPoint
		var capturedPie PieSummary
		var capturedSlice SliceSummary

		v := &host{mk: func() ui.Element {
			return ui.Memo("charts", func(*ui.Cx) ui.Element {
				return ui.Div().Column().Gap(8).
					Child(Line("xy",
						S("a", []float64{10, math.NaN(), 30, 40}),
						S("b", []float64{math.NaN(), math.NaN(), math.NaN(), math.NaN()}),
					).XTime(ts).XTimeDomain(ts[0], ts[2]).
						YFormat(func(v float64) string { return formatValue(v) + " ms" }).
						Legend(Bottom).Height(180)).
					Child(Pie("pie", Slice("OK", 80), Slice("Err", 20), Slice("Missing", math.NaN())).Height(160))
			})
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 640, Height: 480})
		defer w.Close()

		wantDefaultXY := "2 series (a, b), 3 of 4 points; x 09:00:00 to 09:02:00; a: min 10 ms, max 30 ms, latest 30 ms; b: min –, max –, latest –"
		if got := w.Find("root/xy").Value; got != wantDefaultXY {
			t.Fatalf("default XY summary = %q, want %q", got, wantDefaultXY)
		}
		wantDefaultPie := "3 slices, total 100; OK: 80 (80%); Err: 20 (20%); Missing: – (0%)"
		if got := w.Find("root/pie").Value; got != wantDefaultPie {
			t.Fatalf("default Pie summary = %q, want %q", got, wantDefaultPie)
		}

		// Hide series b via legend so Hidden is populated too.
		if err := w.Click("root/xy/legend/0"); err != nil {
			t.Fatal(err)
		}

		custom := Strings{
			Missing: "无",
			XYSummary: func(s XYSummary) string {
				capturedXY = s
				return fmt.Sprintf("序列%d 隐藏%d 点%d/%d 范围[%s..%s] 首=%s(%s/%s/%s)",
					len(s.Series), len(s.Hidden), s.Points, s.Total, s.XFrom, s.XTo,
					s.Series[0].Name, s.Series[0].Min, s.Series[0].Max, s.Series[0].Latest)
			},
			XYPoint: func(p XYPoint) string {
				capturedPt = p
				return fmt.Sprintf("点@%s=%s:%s", p.X, p.Values[0].Series, p.Values[0].Value)
			},
			PieSummary: func(s PieSummary) string {
				capturedPie = s
				return fmt.Sprintf("饼图%d块 总计%s 缺=%s", len(s.Slices), s.Total, s.Slices[2].Value)
			},
			PieSlice: func(s SliceSummary) string {
				capturedSlice = s
				return fmt.Sprintf("切片[%s]=%s/%s", s.Name, s.Value, s.Share)
			},
		}
		w.Run(func(app *ui.App) { SetStrings(app, custom) })

		wantCustomXY := "序列1 隐藏1 点3/4 范围[09:00:00..09:02:00] 首=a(10 ms/30 ms/30 ms)"
		if got := w.Find("root/xy").Value; got != wantCustomXY {
			t.Fatalf("custom XY summary = %q, want %q", got, wantCustomXY)
		}
		wantCapturedXY := XYSummary{
			Series: []SeriesSummary{{Name: "a", Min: "10 ms", Max: "30 ms", Latest: "30 ms"}},
			Hidden: []string{"b"},
			Points: 3,
			Total:  4,
			XFrom:  "09:00:00",
			XTo:    "09:02:00",
		}
		if !reflect.DeepEqual(capturedXY, wantCapturedXY) {
			t.Fatalf("captured XYSummary = %+v, want %+v", capturedXY, wantCapturedXY)
		}

		wantCustomPie := "饼图3块 总计100 缺=无"
		if got := w.Find("root/pie").Value; got != wantCustomPie {
			t.Fatalf("custom Pie summary = %q, want %q", got, wantCustomPie)
		}
		if capturedPie.Total != "100" || len(capturedPie.Slices) != 3 || capturedPie.Slices[2].Value != "无" {
			t.Fatalf("captured PieSummary = %+v", capturedPie)
		}

		// Highlight point 1 (NaN for series a) and verify XYPoint + Missing update live.
		w.Focus("root/xy")
		w.Press("right")
		w.Press("right")
		if got := w.Find("root/xy").Value; got != "点@09:01:00=a:无" {
			t.Fatalf("custom XYPoint = %q, want %q", got, "点@09:01:00=a:无")
		}
		wantCapturedPt := XYPoint{X: "09:01:00", Values: []SeriesValue{{Series: "a", Value: "无"}}}
		if !reflect.DeepEqual(capturedPt, wantCapturedPt) {
			t.Fatalf("captured XYPoint = %+v, want %+v", capturedPt, wantCapturedPt)
		}

		// Highlight slice 1 of PieChart and verify PieSlice.
		w.Focus("root/pie")
		w.Press("right")
		w.Press("right")
		if got := w.Find("root/pie").Value; got != "切片[Err]=20/20%" {
			t.Fatalf("custom PieSlice = %q, want %q", got, "切片[Err]=20/20%")
		}
		if want := (SliceSummary{Name: "Err", Value: "20", Share: "20%"}); capturedSlice != want {
			t.Fatalf("captured SliceSummary = %+v, want %+v", capturedSlice, want)
		}

		// Live switch back to partial Strings: nil functions and empty Missing fall back to English.
		w.Run(func(app *ui.App) {
			SetStrings(app, Strings{Missing: "N/A"})
		})
		if got := w.Find("root/xy").Value; got != "09:01:00: a N/A" {
			t.Fatalf("partial fallback XYPoint = %q, want %q", got, "09:01:00: a N/A")
		}
		if got := w.Find("root/pie").Value; got != "Err: 20 (20%)" {
			t.Fatalf("partial fallback PieSlice = %q, want %q", got, "Err: 20 (20%)")
		}

		// Reset fully to defaults.
		w.Run(func(app *ui.App) { SetStrings(app, Strings{}) })
		if got := w.Find("root/xy").Value; got != "09:01:00: a –" {
			t.Fatalf("reset XYPoint = %q, want %q", got, "09:01:00: a –")
		}
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("nil_app_is_noop", func(t *testing.T) {
		SetStrings(nil, Strings{Missing: "N/A"})
	})

	t.Run("multi_app_concurrent_isolation", func(t *testing.T) {
		const workers = 4
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for id := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				w, _ := headless(t, func() ui.Element {
					return Line("c", S("s", []float64{1, math.NaN(), 3})).Height(140)
				}, 320, 200)
				if idx > 0 {
					prefix := fmt.Sprintf("APP%d:", idx)
					missing := fmt.Sprintf("M%d", idx)
					w.Run(func(app *ui.App) {
						SetStrings(app, Strings{
							Missing: missing,
							XYSummary: func(s XYSummary) string {
								return prefix + s.Series[0].Name + ":" + s.Series[0].Latest
							},
							XYPoint: func(p XYPoint) string {
								return prefix + p.Values[0].Value
							},
						})
					})
					if got, want := w.Find("root/c").Value, prefix+"s:3"; got != want {
						errs <- fmt.Errorf("worker %d summary = %q, want %q", idx, got, want)
						return
					}
					w.Focus("root/c")
					w.Press("right")
					w.Press("right")
					if got, want := w.Find("root/c").Value, prefix+missing; got != want {
						errs <- fmt.Errorf("worker %d point = %q, want %q", idx, got, want)
						return
					}
				} else {
					// Worker 0 never calls SetStrings and must keep English defaults.
					want := "1 series (s), 3 points; s: min 1, max 3, latest 3"
					if got := w.Find("root/c").Value; got != want {
						errs <- fmt.Errorf("default worker summary = %q, want %q", got, want)
						return
					}
				}
			}(id)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
	})

	t.Run("cleanup_releases_closed_app_entries", func(t *testing.T) {
		var wp weak.Pointer[ui.App]
		func() {
			w := ui.NewHeadless(&host{mk: func() ui.Element {
				return Line("tmp", S("v", []float64{1, 2})).Height(120)
			}}, ui.HeadlessOptions{Width: 300, Height: 160})
			var before int64
			w.Run(func(app *ui.App) {
				wp = weak.Make(app)
				SetStrings(app, Strings{Missing: "MISSING"})
				before = activeChartStrings.Load()
				// Setting twice on the same App must not add a second active slot.
				SetStrings(app, Strings{Missing: "MISSING2"})
				if got := activeChartStrings.Load(); got != before {
					t.Errorf("second SetStrings changed activeChartStrings from %d to %d", before, got)
				}
			})
			chartStringsStore.mu.RLock()
			entry := chartStringsStore.byApp[wp]
			chartStringsStore.mu.RUnlock()
			if entry == nil || entry.Missing != "MISSING2" {
				t.Fatalf("stored entry during lifetime = %+v, want Missing=MISSING2", entry)
			}
			w.Close()
		}()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			runtime.GC()
			runtime.Gosched()
			chartStringsStore.mu.RLock()
			_, exists := chartStringsStore.byApp[wp]
			remaining := len(chartStringsStore.byApp)
			chartStringsStore.mu.RUnlock()
			if !exists && activeChartStrings.Load() == int64(remaining) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("closed app entry was not removed after GC (activeChartStrings=%d)", activeChartStrings.Load())
	})

	t.Run("unsorted_x_missing_uses_custom_missing", func(t *testing.T) {
		w, _ := headless(t, func() ui.Element {
			return XY("u").XValues([]float64{math.NaN(), 2, 1}).
				Layers(Lines(S("a", []float64{1, 2, 3})), Highlight()).Height(150)
		}, 320, 180)
		w.Run(func(app *ui.App) {
			SetStrings(app, Strings{Missing: "NONE"})
		})
		w.Focus("root/u")
		w.Press("right")
		if got := w.Find("root/u").Value; got != "NONE: a 1" {
			t.Fatalf("NaN x point value = %q, want %q", got, "NONE: a 1")
		}
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})

	t.Run("time_bucket_and_xdomain_summary_fields", func(t *testing.T) {
		starts := times(t0, 5*time.Minute, 4)
		ends := times(t0.Add(5*time.Minute), 5*time.Minute, 4)
		var captured XYSummary
		w, _ := headless(t, func() ui.Element {
			return Bar("buckets", S("hits", []float64{5, 10, 20, 40})).
				XTime(starts).Until(ends).XTimeDomain(starts[1], ends[2]).Height(150)
		}, 360, 180)
		w.Run(func(app *ui.App) {
			SetStrings(app, Strings{
				XYSummary: func(s XYSummary) string {
					captured = s
					return fmt.Sprintf("buckets:%d/%d:%s..%s:%s-%s", s.Points, s.Total, s.XFrom, s.XTo, s.Series[0].Min, s.Series[0].Max)
				},
			})
		})
		if got := w.Find("root/buckets").Value; got != "buckets:2/4:11-10 09:05 – 09:10..11-10 09:10 – 09:15:10-20" {
			t.Fatalf("bucket summary = %q", got)
		}
		if captured.Points != 2 || captured.Total != 4 || len(captured.Series) != 1 || captured.Series[0].Latest != "20" {
			t.Fatalf("captured bucket XYSummary = %+v", captured)
		}
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
	})
}
