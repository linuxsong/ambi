package chart

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

func hasChartNoRendererSentinel(err error) bool {
	if err == nil {
		return false
	}
	if err == ui.ErrNoRenderer {
		return true
	}
	type multiUnwrapper interface{ Unwrap() []error }
	if mu, ok := err.(multiUnwrapper); ok {
		for _, sub := range mu.Unwrap() {
			if hasChartNoRendererSentinel(sub) {
				return true
			}
		}
		return false
	}
	return hasChartNoRendererSentinel(errors.Unwrap(err))
}

func isChartGPUUnavailable(err error) bool {
	if !hasChartNoRendererSentinel(err) {
		return false
	}
	var ge *ui.GPUError
	return !errors.As(err, &ge) ||
		ge.Stage == ui.GPUStageLibrary || ge.Stage == ui.GPUStageAdapter || ge.Stage == ui.GPUStageDevice
}

func probeChartGPU(t *testing.T, w *ui.Headless) (bool, error) {
	t.Helper()
	_, err := w.Screenshot()
	if err == nil {
		return true, nil
	}
	if os.Getenv("AMBI_WGPU_LIB") != "" || os.Getenv("AMBI_REQUIRE_GPU") != "" {
		t.Fatalf("GPU renderer configured but Screenshot probe failed: %v", err)
	}
	if !isChartGPUUnavailable(err) {
		t.Fatalf("unexpected runtime GPU error during Screenshot probe: %v", err)
	}
	return false, err
}

func assertChartScreenshotsEqual(t *testing.T, label string, wEn, wDis *ui.Headless) {
	t.Helper()
	imgEn, errEn := wEn.Screenshot()
	if errEn != nil {
		t.Fatalf("%s enabled screenshot failed: %v", label, errEn)
	}
	imgDis, errDis := wDis.Screenshot()
	if errDis != nil {
		t.Fatalf("%s disabled screenshot failed: %v", label, errDis)
	}
	nonUniform := false
	if len(imgEn.Pix) >= 4 {
		r0, g0, b0, a0 := imgEn.Pix[0], imgEn.Pix[1], imgEn.Pix[2], imgEn.Pix[3]
		for i := 4; i+3 < len(imgEn.Pix); i += 4 {
			if imgEn.Pix[i] != r0 || imgEn.Pix[i+1] != g0 || imgEn.Pix[i+2] != b0 || imgEn.Pix[i+3] != a0 {
				nonUniform = true
				break
			}
		}
	}
	if !nonUniform {
		t.Fatalf("%s: rendered chart screenshot is uniformly blank", label)
	}
	if imgEn.Rect != imgDis.Rect || !bytes.Equal(imgEn.Pix, imgDis.Pix) {
		for y := imgEn.Rect.Min.Y; y < imgEn.Rect.Max.Y; y++ {
			for x := imgEn.Rect.Min.X; x < imgEn.Rect.Max.X; x++ {
				if c1, c2 := imgEn.RGBAAt(x, y), imgDis.RGBAAt(x, y); c1 != c2 {
					t.Fatalf("%s: RGBA mismatch at (%d,%d): enabled=%v disabled=%v", label, x, y, c1, c2)
				}
			}
		}
		t.Fatalf("%s: RGBA buffers differ", label)
	}
}

func newCleanChartPair(t *testing.T, w, h float32, scale float32, mk func(mounted bool) ui.Element) (wEn, wDis *ui.Headless, vEn, vDis *host, mount func()) {
	t.Helper()
	var mounted bool
	mkView := func() *host {
		return &host{mk: func() ui.Element {
			if !mounted {
				return ui.Div().Size(10)
			}
			return mk(true)
		}}
	}
	vEn = mkView()
	vDis = mkView()
	opts := ui.HeadlessOptions{Width: w, Height: h, Scale: scale}
	wEn = ui.NewHeadless(vEn, opts)
	t.Cleanup(wEn.Close)
	wDis = ui.NewHeadless(vDis, opts)
	t.Cleanup(wDis.Close)

	// Disable derived caching on wDis while both windows still hold only the
	// empty initial view so NewHeadless's initial Settle() never warms w.paths.
	uibridge.SetWindowDerivedCacheEnabled(wDis, false)

	mount = func() {
		mounted = true
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		wDis.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		if errs := wEn.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		if errs := wDis.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	return wEn, wDis, vEn, vDis, mount
}

func TestChartPathCacheFiveCountersHardAssertions(t *testing.T) {
	// Verify the exact 1000-pt linear command counts used as the independent e2e scan baseline.
	ts1000 := times(t0, time.Second, 1000)
	sampleArea := Area("cmd_check", S("a", wave(1000, 0))).XTime(ts1000)
	if m, err := sampleArea.resolve(ui.LightTheme()); err != nil {
		t.Fatal(err)
	} else {
		p := m.layout(&recorder{}, 300, 150)
		var areaCmds, lineCmds int
		for _, l := range m.layers {
			if l.kind == kAreas {
				areaCmds = len(p.areaPath(l.series[0], l.curve, l.bottomBase).cmds)
			} else if l.kind == kLines {
				lineCmds = len(m.linePath(p, l.series[0], l).cmds)
			}
		}
		if lineCmds != 1000 || areaCmds != 1003 {
			t.Fatalf("unexpected 1000-pt linear command counts: line=%d area=%d (want 1000, 1003)", lineCmds, areaCmds)
		}
	}

	wEn, wDis, vEn, _, mount := newCleanChartPair(t, 780, 460, 2, func(bool) ui.Element {
		return ui.Div().ID("scroll").Column().Width(740).Height(420).OverflowYScroll().
			Child(ui.Div().Height(24).Shrink(0)).
			Child(makeDashGridSized(3, 3, 1000, 0, true, 120)).
			Child(ui.Div().Height(120).Shrink(0))
	})
	mount()

	checkGPU, gpuSkipErr := probeChartGPU(t, wEn)
	if checkGPU {
		assertChartScreenshotsEqual(t, "dash_cold_first_frame", wEn, wDis)
	}

	// Scroll to an interior offset + warm up both positive and negative directions identically on both windows.
	for _, dy := range []float32{12, 2, -2} {
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", dy); err != nil {
				t.Fatal(err)
			}
		}
	}
	if checkGPU {
		assertChartScreenshotsEqual(t, "dash_warmup", wEn, wDis)
	}

	st0 := uibridge.WindowDerivedCacheStats(wEn)
	renders0 := wEn.Renders()
	hostRenders0 := vEn.renders
	rasters0 := wEn.PathRasterizations()

	const steps = 10
	for i := range steps {
		dy := float32(2)
		if i&1 == 1 {
			dy = -2
		}
		if err := wEn.Scroll("root/scroll", dy); err != nil {
			t.Fatal(err)
		}
	}

	st1 := uibridge.WindowDerivedCacheStats(wEn)
	if st1.CommandScans != st0.CommandScans {
		t.Fatalf("steady scroll scanned commands: %d -> %d", st0.CommandScans, st1.CommandScans)
	}
	wantHits := uint64(steps * 54) // 9 charts x 3 series x (area + line)
	if st1.BoundsHits-st0.BoundsHits != wantHits {
		t.Fatalf("BoundsHits delta = %d, want %d (before=%+v after=%+v)", st1.BoundsHits-st0.BoundsHits, wantHits, st0, st1)
	}
	if st1.KeyHits-st0.KeyHits != wantHits {
		t.Fatalf("KeyHits delta = %d, want %d (before=%+v after=%+v)", st1.KeyHits-st0.KeyHits, wantHits, st0, st1)
	}
	if st1.PathOutlines != st0.PathOutlines {
		t.Fatalf("steady scroll built new path outlines: %d -> %d", st0.PathOutlines, st1.PathOutlines)
	}
	if st1.PathRasters != st0.PathRasters {
		t.Fatalf("steady scroll rasterized paths in stats: %d -> %d", st0.PathRasters, st1.PathRasters)
	}
	if st1.BoundsMisses != st0.BoundsMisses || st1.KeyMisses != st0.KeyMisses ||
		st1.BoundsFallbacks != st0.BoundsFallbacks || st1.KeyFallbacks != st0.KeyFallbacks {
		t.Fatalf("steady integer pan suffered misses/fallbacks: before=%+v after=%+v", st0, st1)
	}
	if wEn.Renders() != renders0 || vEn.renders != hostRenders0 {
		t.Fatalf("steady scroll triggered view renders: window %d->%d, host %d->%d", renders0, wEn.Renders(), hostRenders0, vEn.renders)
	}
	if wEn.PathRasterizations() != rasters0 {
		t.Fatalf("steady scroll rasterized %d new paths", wEn.PathRasterizations()-rasters0)
	}
	if checkGPU {
		assertChartScreenshotsEqual(t, "dash_after_steps", wEn, wDis)
	}
	// Also compare after a non-zero net scroll displacement.
	if err := wEn.Scroll("root/scroll", 6); err != nil {
		t.Fatal(err)
	}
	if err := wDis.Scroll("root/scroll", 6); err != nil {
		t.Fatal(err)
	}
	if checkGPU {
		assertChartScreenshotsEqual(t, "dash_net_shift_6", wEn, wDis)
	}
	t.Run("gpu_rgba", func(t *testing.T) {
		if !checkGPU {
			t.Skipf("GPU offscreen RGBA check skipped (no renderer available): %v", gpuSkipErr)
		}
		assertChartScreenshotsEqual(t, "dash_net_shift_6_gpu_rgba", wEn, wDis)
	})
}

func TestChartPathCacheLifecycleAndIsolation(t *testing.T) {
	const pts = 120

	t.Run("discarded_outputs_and_reentrancy", func(t *testing.T) {
		ts := times(t0, time.Second, pts)
		mkChart := func(phase float64) *XYChart {
			return Area("xy", S("a", wave(pts, phase)), S("b", wave(pts, phase+1))).XTime(ts).Gradient().Height(240)
		}
		wEn, wDis, _, _, mount := newCleanChartPair(t, 560, 280, 1, func(bool) ui.Element {
			c := mkChart(0)
			return ui.Div().ID("scroll").Column().Width(540).Height(260).OverflowYScroll().
				Child(c).
				Child(ui.Observe(func(cx *ui.Cx) ui.Element {
					child := ui.KeyedState[chartView[*xyView]](cx, c.id)
					for range 3 {
						c.Build(cx)
						child.Render(cx)
					}
					return nil
				})).
				Child(ui.Div().Height(300).Shrink(0))
		})
		mount()

		checkGPU, gpuSkipErr := probeChartGPU(t, wEn)
		if checkGPU {
			assertChartScreenshotsEqual(t, "discarded_outputs_cold", wEn, wDis)
		}

		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", 10); err != nil {
				t.Fatal(err)
			}
		}
		st := uibridge.WindowDerivedCacheStats(wEn)
		if st.BoundsHits == 0 || st.KeyHits == 0 {
			t.Fatalf("expected hits after discarded build outputs: %+v", st)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "discarded_outputs", wEn, wDis)
		}
		t.Run("gpu_rgba", func(t *testing.T) {
			if !checkGPU {
				t.Skipf("GPU offscreen RGBA check skipped (no renderer available): %v", gpuSkipErr)
			}
			assertChartScreenshotsEqual(t, "discarded_outputs_gpu_rgba", wEn, wDis)
		})
	})

	t.Run("failed_build_and_failed_draw_recovery", func(t *testing.T) {
		ts := times(t0, time.Second, pts)
		reject := false
		var failDraw bool
		wEn, wDis, _, _, mount := newCleanChartPair(t, 560, 260, 2, func(bool) ui.Element {
			if reject {
				return ui.Div().Column().
					Child(Area("xy", S("bad", wave(pts, 4))).XTime(ts).Height(220)).
					Child(ui.Fail(errors.New("build fail")))
			}
			xy := Area("xy", S("a", wave(pts, 0)), S("b", wave(pts, 1))).XTime(ts).
				Add(Draw(func(*ui.Painter, Scales) {
					if failDraw {
						panic("draw fail")
					}
				})).Height(220)
			return ui.Div().ID("scroll").Column().Width(540).Height(240).OverflowYScroll().
				Child(xy).Child(ui.Div().Height(300).Shrink(0))
		})
		mount()
		checkGPU, gpuSkipErr := probeChartGPU(t, wEn)
		if checkGPU {
			assertChartScreenshotsEqual(t, "failed_recovery_cold", wEn, wDis)
		}

		if err := wEn.Scroll("root/scroll", 12); err != nil {
			t.Fatal(err)
		}
		if err := wDis.Scroll("root/scroll", 12); err != nil {
			t.Fatal(err)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "before_fail", wEn, wDis)
		}

		// 1. Sibling build failure clears transient derived cache cleanly and recovers.
		errBuildBefore := len(wEn.Errors())
		reject = true
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		if errs := wEn.Errors(); len(errs) != errBuildBefore+1 {
			t.Fatalf("expected build failure error count %d -> %d, got %v", errBuildBefore, errBuildBefore+1, errs)
		}
		if st := uibridge.WindowDerivedCacheStats(wEn); st.ActiveSlots != 0 {
			t.Fatalf("failed build should reset derived cache slots: %+v", st)
		}
		reject = false
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		hitsBeforeBuildRec := uibridge.WindowDerivedCacheStats(wEn)
		if err := wEn.Scroll("root/scroll", 10); err != nil {
			t.Fatal(err)
		}
		if err := wDis.Scroll("root/scroll", 10); err != nil {
			t.Fatal(err)
		}
		if st := uibridge.WindowDerivedCacheStats(wEn); st.BoundsHits <= hitsBeforeBuildRec.BoundsHits || st.KeyHits <= hitsBeforeBuildRec.KeyHits {
			t.Fatalf("expected cache recovery hits relative to pre-recovery baseline: before=%+v after=%+v", hitsBeforeBuildRec, st)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "after_failed_build", wEn, wDis)
		}

		// 2. Draw failure resets derived cache without poisoning shown frame; next scroll hits cleanly.
		errDrawBefore := len(wEn.Errors())
		failDraw = true
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		errsAfterDraw := wEn.Errors()
		if len(errsAfterDraw) != errDrawBefore+1 {
			t.Fatalf("expected draw failure error count %d -> %d, got %v", errDrawBefore, errDrawBefore+1, errsAfterDraw)
		}
		if gotErr := errsAfterDraw[len(errsAfterDraw)-1]; !bytes.Contains([]byte(fmt.Sprint(gotErr)), []byte("draw fail")) {
			t.Fatalf("expected draw fail panic message in latest error, got %v", gotErr)
		}
		if st := uibridge.WindowDerivedCacheStats(wEn); st.ActiveSlots != 0 {
			t.Fatalf("draw failure must clear derived cache active slots, got %+v", st)
		}
		failDraw = false
		// Recovery frame re-populates slots first; record baseline right before subsequent steady hit scroll.
		if err := wEn.Scroll("root/scroll", 8); err != nil {
			t.Fatal(err)
		}
		if err := wDis.Scroll("root/scroll", 8); err != nil {
			t.Fatal(err)
		}
		hitsBeforeDrawRec := uibridge.WindowDerivedCacheStats(wEn)
		if err := wEn.Scroll("root/scroll", 8); err != nil {
			t.Fatal(err)
		}
		if err := wDis.Scroll("root/scroll", 8); err != nil {
			t.Fatal(err)
		}
		if st := uibridge.WindowDerivedCacheStats(wEn); st.BoundsHits <= hitsBeforeDrawRec.BoundsHits || st.KeyHits <= hitsBeforeDrawRec.KeyHits {
			t.Fatalf("expected hits after draw failure recovery relative to recovery baseline: before=%+v after=%+v", hitsBeforeDrawRec, st)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "after_failed_draw", wEn, wDis)
		}
		t.Run("gpu_rgba", func(t *testing.T) {
			if !checkGPU {
				t.Skipf("GPU offscreen RGBA check skipped (no renderer available): %v", gpuSkipErr)
			}
			assertChartScreenshotsEqual(t, "after_failed_draw_gpu_rgba", wEn, wDis)
		})
	})

	t.Run("legend_toggle_data_replace_offscreen_scroll_rounded_and_scale_switch", func(t *testing.T) {
		ts := times(t0, time.Second, pts)
		const (
			clipNone    = 0
			clipRounded = 1
			clipInset   = 2
		)
		type state struct {
			phase    float64
			clipMode ui.Value[int]
		}
		stEn := &state{phase: 0}
		stDis := &state{phase: 0}
		var mounted bool
		mkStateWin := func(st *state) (*ui.Headless, *host) {
			v := &host{mk: func() ui.Element {
				if !mounted {
					return ui.Div().Size(10)
				}
				return ui.Observe(func(cx *ui.Cx) ui.Element {
					ch := Area("xy", S("a", wave(pts, st.phase)), S("b", wave(pts, st.phase+2))).
						XTime(ts).Gradient().Legend(Bottom).Height(200)
					sc := ui.Div().ID("scroll").Column().Width(540).Height(260).OverflowYScroll().
						Child(ui.Div().Height(24).Shrink(0)).
						Child(ch).Child(ui.Div().Height(500).Shrink(0))
					switch st.clipMode.Get(cx) {
					case clipRounded:
						return ui.Div().Width(540).Height(260).Radius(16).OverflowHidden().Child(sc)
					case clipInset:
						return ui.Div().Width(540).Height(260).Radius(16).Border(3, ui.RGB(0x334155)).Padding(4).OverflowHidden().Child(sc)
					default:
						return sc
					}
				})
			}}
			w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 580, Height: 300, Scale: 2})
			t.Cleanup(w.Close)
			return w, v
		}
		wEn, _ := mkStateWin(stEn)
		wDis, _ := mkStateWin(stDis)
		uibridge.SetWindowDerivedCacheEnabled(wDis, false)
		mounted = true
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		wDis.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })

		acEn := chartAgent(t, wEn)
		acDis := chartAgent(t, wDis)
		checkGPU, gpuSkipErr := probeChartGPU(t, wEn)
		if checkGPU {
			assertChartScreenshotsEqual(t, "lifecycle_cold_first_frame", wEn, wDis)
		}

		// Legend click hides series "b", rebuilds eff & sealed paths cleanly.
		if _, err := acEn.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/scroll/xy", Arg: json.RawMessage("0")}); err != nil {
			t.Fatal(err)
		}
		if _, err := acDis.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/scroll/xy", Arg: json.RawMessage("0")}); err != nil {
			t.Fatal(err)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "legend_toggle_hide", wEn, wDis)
		}

		// Restore both series, then replace data on same chart.
		if _, err := acEn.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/scroll/xy", Arg: json.RawMessage("0")}); err != nil {
			t.Fatal(err)
		}
		if _, err := acDis.Invoke(agent.InvokeParams{Action: "chart.legend", Target: "root/scroll/xy", Arg: json.RawMessage("0")}); err != nil {
			t.Fatal(err)
		}
		stEn.phase, stDis.phase = 3.5, 3.5
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		wDis.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		if checkGPU {
			assertChartScreenshotsEqual(t, "same_chart_data_replace", wEn, wDis)
		}

		// Scroll completely offscreen -> update data -> scroll back onscreen.
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", 360); err != nil {
				t.Fatal(err)
			}
		}
		stEn.phase, stDis.phase = 7.25, 7.25
		wEn.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		wDis.Run(func(app *ui.App) { app.SetTheme(ui.LightTheme()) })
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", -360); err != nil {
				t.Fatal(err)
			}
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "offscreen_update_scroll_back", wEn, wDis)
		}

		// Explicitly reset to physical integer offset before verifying rounded & inset clip hits.
		resetToTop := func() {
			for _, w := range []*ui.Headless{wEn, wDis} {
				if err := w.Scroll("root/scroll", -1000); err != nil {
					t.Fatal(err)
				}
			}
		}
		resetToTop()

		for _, tc := range []struct {
			name string
			mode int
		}{
			{"rounded_borderless", clipRounded},
			{"rounded_inset_border", clipInset},
		} {
			resetToTop()
			st0 := uibridge.WindowDerivedCacheStats(wEn)
			wEn.Run(func(app *ui.App) { stEn.clipMode.Set(tc.mode) })
			wDis.Run(func(app *ui.App) { stDis.clipMode.Set(tc.mode) })
			if checkGPU {
				assertChartScreenshotsEqual(t, tc.name+"_warmup", wEn, wDis)
			}
			stWarm := uibridge.WindowDerivedCacheStats(wEn)
			if stWarm.BoundsFallbacks != st0.BoundsFallbacks || stWarm.KeyFallbacks != st0.KeyFallbacks {
				t.Fatalf("%s unexpectedly triggered fallback on warmup: before=%+v after=%+v", tc.name, st0, stWarm)
			}
			// Warm scroll then measure continuous integer scrolling inside the active rounded mask.
			for _, dy := range []float32{2, -2} {
				for _, w := range []*ui.Headless{wEn, wDis} {
					if err := w.Scroll("root/scroll", dy); err != nil {
						t.Fatal(err)
					}
				}
			}
			pan0 := uibridge.WindowDerivedCacheStats(wEn)
			for i, dy := range []float32{4, 4, -4} {
				for _, w := range []*ui.Headless{wEn, wDis} {
					if err := w.Scroll("root/scroll", dy); err != nil {
						t.Fatal(err)
					}
				}
				if checkGPU {
					assertChartScreenshotsEqual(t, fmt.Sprintf("%s_pan_%d", tc.name, i), wEn, wDis)
				}
			}
			pan1 := uibridge.WindowDerivedCacheStats(wEn)
			if pan1.BoundsHits <= pan0.BoundsHits || pan1.KeyHits <= pan0.KeyHits ||
				pan1.BoundsMisses != pan0.BoundsMisses || pan1.KeyMisses != pan0.KeyMisses ||
				pan1.BoundsFallbacks != pan0.BoundsFallbacks || pan1.KeyFallbacks != pan0.KeyFallbacks ||
				pan1.CommandScans != pan0.CommandScans {
				t.Fatalf("%s integer scroll inside rounded mask expected clean hits: before=%+v after=%+v", tc.name, pan0, pan1)
			}
		}

		// Standalone fractional scroll check under rounded mask -> falls back cleanly without polluting subsequent scale switch.
		frac0 := uibridge.WindowDerivedCacheStats(wEn)
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", 0.25); err != nil {
				t.Fatal(err)
			}
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "rounded_frac_fallback", wEn, wDis)
		}
		frac1 := uibridge.WindowDerivedCacheStats(wEn)
		if frac1.BoundsFallbacks <= frac0.BoundsFallbacks || frac1.KeyFallbacks <= frac0.KeyFallbacks ||
			frac1.BoundsHits != frac0.BoundsHits || frac1.KeyHits != frac0.KeyHits {
			t.Fatalf("rounded fractional scroll expected dynamic fallback: before=%+v after=%+v", frac0, frac1)
		}
		resetToTop()

		// Restore unrounded layout first so 2 -> 1 -> 2 scale transition exercises distinct (id, scale) cache slots.
		wEn.Run(func(app *ui.App) { stEn.clipMode.Set(clipNone) })
		wDis.Run(func(app *ui.App) { stDis.clipMode.Set(clipNone) })
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", 4); err != nil {
				t.Fatal(err)
			}
		}
		st2Warm := uibridge.WindowDerivedCacheStats(wEn)
		if checkGPU {
			assertChartScreenshotsEqual(t, "unrounded_2x_warm", wEn, wDis)
		}

		// Scale transition 2 -> 1 creates independent (id, 1) slots without fallback, and hits on 1x pan.
		wEn.Resize(580, 300, 1)
		wDis.Resize(580, 300, 1)
		st1Cold := uibridge.WindowDerivedCacheStats(wEn)
		if st1Cold.BoundsFallbacks != st2Warm.BoundsFallbacks {
			t.Fatalf("2->1 scale transition fell back instead of using derived cache: before=%+v after=%+v", st2Warm, st1Cold)
		}
		if st1Cold.ActiveSlots <= st2Warm.ActiveSlots {
			t.Fatalf("expected independent scale=1 slots: before=%d after=%d", st2Warm.ActiveSlots, st1Cold.ActiveSlots)
		}
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", 2); err != nil {
				t.Fatal(err)
			}
		}
		st1Pan := uibridge.WindowDerivedCacheStats(wEn)
		if st1Pan.BoundsHits <= st1Cold.BoundsHits || st1Pan.KeyHits <= st1Cold.KeyHits || st1Pan.BoundsFallbacks != st1Cold.BoundsFallbacks {
			t.Fatalf("expected scale=1 pan hits with zero fallbacks: before=%+v after=%+v", st1Cold, st1Pan)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "resize_scale_1", wEn, wDis)
		}

		// Transition 1 -> 2 reuses previously warmed (id, 2) slots cleanly with zero new fallbacks or misses.
		wEn.Resize(580, 300, 2)
		wDis.Resize(580, 300, 2)
		st2Back := uibridge.WindowDerivedCacheStats(wEn)
		if st2Back.BoundsFallbacks != st1Pan.BoundsFallbacks || st2Back.BoundsMisses != st1Pan.BoundsMisses {
			t.Fatalf("expected scale=2 slot reuse without fallback/miss on Resize: before=%+v after=%+v", st1Pan, st2Back)
		}
		for _, w := range []*ui.Headless{wEn, wDis} {
			if err := w.Scroll("root/scroll", -2); err != nil {
				t.Fatal(err)
			}
		}
		st2BackPan := uibridge.WindowDerivedCacheStats(wEn)
		if st2BackPan.BoundsHits <= st2Back.BoundsHits || st2BackPan.KeyHits <= st2Back.KeyHits || st2BackPan.BoundsFallbacks != st2Back.BoundsFallbacks {
			t.Fatalf("expected scale=2 pan hits after return from 1x: before=%+v after=%+v", st2Back, st2BackPan)
		}
		if checkGPU {
			assertChartScreenshotsEqual(t, "resize_scale_2_back", wEn, wDis)
		}
		t.Run("gpu_rgba", func(t *testing.T) {
			if !checkGPU {
				t.Skipf("GPU offscreen RGBA check skipped (no renderer available): %v", gpuSkipErr)
			}
			assertChartScreenshotsEqual(t, "resize_scale_2_back_gpu_rgba", wEn, wDis)
		})
	})
}

func TestChartPieCustomDrawAndShortPathExclusion(t *testing.T) {
	t.Run("pie_chart_never_caches", func(t *testing.T) {
		slices := make([]*PieSlice, 18)
		for i := range slices {
			slices[i] = Slice(fmt.Sprintf("s%d", i), float64(i+1))
		}
		w, _ := headless(t, func() ui.Element {
			return ui.Div().ID("scroll").Column().Width(400).Height(220).OverflowYScroll().
				Child(Pie("pie", slices...).Donut(0.4).PadAngle(0.02).Height(200)).Child(ui.Div().Height(200).Shrink(0))
		}, 420, 240)
		for range 3 {
			if err := w.Scroll("root/scroll", 8); err != nil {
				t.Fatal(err)
			}
		}
		st := uibridge.WindowDerivedCacheStats(w)
		if st.Bytes != 0 || st.ActiveSlots != 0 || st.BoundsHits != 0 || st.KeyHits != 0 {
			t.Fatalf("PieChart must never populate derived cache: %+v", st)
		}
	})

	t.Run("custom_draw_layer_never_caches", func(t *testing.T) {
		longUser := ui.NewPath()
		for i := range 150 {
			x := float32(i) * 3
			y := 60 + 25*float32(math.Sin(float64(i)*0.2))
			if i == 0 {
				longUser.MoveTo(x, y)
			} else {
				longUser.LineTo(x, y)
			}
		}
		w, _ := headless(t, func() ui.Element {
			c := XY("custom").Height(200).Add(Draw(func(p *ui.Painter, s Scales) {
				p.StrokePath(longUser, ui.Stroke{Width: 2, Cap: ui.CapRound, Join: ui.JoinRound}, ui.RGB(0xef4444))
			}))
			return ui.Div().ID("scroll").Column().Width(480).Height(220).OverflowYScroll().
				Child(c).Child(ui.Div().Height(200).Shrink(0))
		}, 500, 240)
		for range 3 {
			if err := w.Scroll("root/scroll", 10); err != nil {
				t.Fatal(err)
			}
		}
		st := uibridge.WindowDerivedCacheStats(w)
		if st.Bytes != 0 || st.ActiveSlots != 0 || st.BoundsHits != 0 || st.KeyHits != 0 {
			t.Fatalf("custom DrawLayer must never populate derived cache: %+v", st)
		}
	})

	t.Run("short_chart_below_threshold_excluded_and_sparkline_60_cached", func(t *testing.T) {
		shortLineVals := wave(47, 0)
		wShort, _ := headless(t, func() ui.Element {
			c := Line("short", S("a", shortLineVals)).Height(180)
			return ui.Div().ID("scroll").Column().Width(420).Height(220).OverflowYScroll().
				Child(c).Child(ui.Div().Height(200).Shrink(0))
		}, 440, 240)
		for range 3 {
			if err := wShort.Scroll("root/scroll", 10); err != nil {
				t.Fatal(err)
			}
		}
		if st := uibridge.WindowDerivedCacheStats(wShort); st.Bytes != 0 || st.ActiveSlots != 0 || st.BoundsHits != 0 || st.KeyHits != 0 {
			t.Fatalf("47-cmd Line chart (< threshold) should stay excluded: %+v", st)
		}

		// 60-point Sparkline (>= calibrated 48-command threshold) gets cached cleanly.
		wSpark, _ := headless(t, func() ui.Element {
			sp := Sparkline("spark", wave(60, 0))
			return ui.Div().ID("scroll").Column().Width(420).Height(220).OverflowYScroll().
				Child(sp).Child(ui.Div().Height(200).Shrink(0))
		}, 440, 240)
		for range 3 {
			if err := wSpark.Scroll("root/scroll", 10); err != nil {
				t.Fatal(err)
			}
		}
		if st := uibridge.WindowDerivedCacheStats(wSpark); st.ActiveSlots != 1 || st.BoundsHits == 0 || st.KeyHits == 0 {
			t.Fatalf("60-pt Sparkline should hit derived cache: %+v", st)
		}
	})

	t.Run("mixed_long_and_63_short_paths_no_set_eviction", func(t *testing.T) {
		if minCmds := uibridge.PathDerivedMinCommands(); minCmds != 48 {
			t.Fatalf("PathDerivedMinCommands() = %d, want 48", minCmds)
		}
		mkShortBlock := func(name string) *XYChart {
			shortSeries := make([]*Series, 63)
			for i := range shortSeries {
				shortSeries[i] = S(fmt.Sprintf("s%d", i), wave(47, float64(i)*0.1))
			}
			return Line(name, shortSeries...).Height(40)
		}
		w, _ := headless(t, func() ui.Element {
			col := ui.Div().ID("scroll").Column().Width(600).Height(560).OverflowYScroll()
			for i := range 5 {
				col.Child(Line(fmt.Sprintf("long%d", i), S("a", wave(100, float64(i)))).Height(70))
				if i < 4 {
					col.Child(mkShortBlock(fmt.Sprintf("short%d", i)))
				}
			}
			col.Child(ui.Div().Height(100).Shrink(0))
			return col
		}, 640, 600)

		if err := w.Scroll("root/scroll", 12); err != nil {
			t.Fatal(err)
		}
		if err := w.Scroll("root/scroll", 2); err != nil {
			t.Fatal(err)
		}
		if err := w.Scroll("root/scroll", -2); err != nil {
			t.Fatal(err)
		}

		st0 := uibridge.WindowDerivedCacheStats(w)
		const steps = 6
		for i := range steps {
			dy := float32(2)
			if i&1 == 1 {
				dy = -2
			}
			if err := w.Scroll("root/scroll", dy); err != nil {
				t.Fatal(err)
			}
		}
		st1 := uibridge.WindowDerivedCacheStats(w)
		if st1.IDExhausted {
			t.Fatalf("unexpected IDExhausted: %+v", st1)
		}
		if st1.ActiveSlots != 5 || st1.Evictions != 0 {
			t.Fatalf("short paths interfered with 5 long paths: ActiveSlots=%d Evictions=%d (%+v)", st1.ActiveSlots, st1.Evictions, st1)
		}
		wantHits := uint64(steps * 5)
		if st1.BoundsHits-st0.BoundsHits != wantHits || st1.KeyHits-st0.KeyHits != wantHits ||
			st1.BoundsMisses != st0.BoundsMisses || st1.CommandScans != st0.CommandScans ||
			st1.PathOutlines != st0.PathOutlines {
			t.Fatalf("mixed long+63 short scroll missed/evicted/scanned: before=%+v after=%+v", st0, st1)
		}
	})
}

func TestChartTrackpadPhasesStatsAndP95(t *testing.T) {
	newDash := func(initOffset float32) *ui.Headless {
		v := &host{mk: func() ui.Element {
			return ui.Div().ID("scroll").Column().Width(740).Height(420).OverflowYScroll().
				Child(ui.Div().Height(24).Shrink(0)).
				Child(makeDashGridSized(3, 3, 1000, 0, true, 120)).
				Child(ui.Div().Height(120).Shrink(0))
		}}
		w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 780, Height: 460, Scale: 2})
		t.Cleanup(w.Close)
		if initOffset != 0 {
			if err := w.Scroll("root/scroll", initOffset); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}

	cases := []struct {
		name           string
		initOffset     float32
		steps          []float32
		expectHits     bool
		expectFallback bool
	}{
		{"slow_0.5pt_2x_integer", 10, []float32{0.5, 0.5, 0.5, 0.5, 0.5, 0.5}, true, false},
		{"medium_2pt_2x_integer", 10, []float32{2, 2, 2, 2, 2, 2}, true, false},
		{"fast_12pt_2x_integer", 10, []float32{12, -12, 12, -12, 12, -12}, true, false},
		{"inertia_decay_with_subgrid_tail", 10, []float32{4, 2, 1.5, 0.25, 0.125, 0.625}, true, true},
		{"frac_initial_0.125_phase", 10.125, []float32{2, 2, 2, 2, 2, 2}, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDash(tc.initOffset)
			// Warmup once so initial cold build doesn't skew steady-state phase telemetry.
			if err := w.Scroll("root/scroll", 1); err != nil {
				t.Fatal(err)
			}
			before := uibridge.WindowDerivedCacheStats(w)
			durs := make([]time.Duration, len(tc.steps))
			for i, dy := range tc.steps {
				t0 := time.Now()
				if err := w.Scroll("root/scroll", dy); err != nil {
					t.Fatal(err)
				}
				durs[i] = time.Since(t0)
			}
			after := uibridge.WindowDerivedCacheStats(w)
			bHits := after.BoundsHits - before.BoundsHits
			bMiss := after.BoundsMisses - before.BoundsMisses
			bFall := after.BoundsFallbacks - before.BoundsFallbacks
			kHits := after.KeyHits - before.KeyHits
			scans := after.CommandScans - before.CommandScans
			totalBounds := bHits + bMiss + bFall
			if totalBounds == 0 {
				t.Fatal("zero bounds evaluations observed")
			}
			qualRate := float64(bHits+bMiss) / float64(totalBounds) * 100
			hitRate := float64(bHits) / float64(totalBounds) * 100
			p95 := durs[0]
			// Sort copy for P95.
			sorted := append([]time.Duration(nil), durs...)
			for i := 1; i < len(sorted); i++ {
				for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
					sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
				}
			}
			idx95 := (95*(len(sorted)-1) + 50) / 100
			p95 = sorted[idx95]
			t.Logf("%s: qual=%.1f%% hit=%.1f%% bounds(hit=%d,miss=%d,fb=%d) keyHits=%d scans=%d p95=%v",
				tc.name, qualRate, hitRate, bHits, bMiss, bFall, kHits, scans, p95)

			if tc.expectHits && (bHits == 0 || kHits == 0) {
				t.Fatalf("expected hits on %s, got bHits=%d kHits=%d", tc.name, bHits, kHits)
			}
			if !tc.expectHits && (bHits != 0 || kHits != 0) {
				t.Fatalf("expected 0 hits on fractional phase %s, got bHits=%d kHits=%d", tc.name, bHits, kHits)
			}
			if !tc.expectFallback && (bFall != 0 || scans != 0) {
				t.Fatalf("expected 0 fallbacks and 0 scans on %s, got bFall=%d scans=%d", tc.name, bFall, scans)
			}
			if tc.expectFallback && bFall == 0 {
				t.Fatalf("expected fallbacks on %s, got 0", tc.name)
			}
		})
	}
}
