//go:build darwin && !ios && arm64

package e2e

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/chart"
	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

const darwinChartScrollChildEnv = "AMBI_DARWIN_CHART_SCROLL_CHILD"

const (
	darwinChartCount         = 9
	darwinChartSeriesPerPlot = 3
	darwinChartPathsPerChart = darwinChartSeriesPerPlot * 2                // 3 areas + 3 lines per chart
	darwinChartTotalPaths    = darwinChartCount * darwinChartPathsPerChart // 54 sealed paths
	darwinChartLineCmds      = 1000                                        // 1000-pt linear line: MoveTo + 999 LineTo
	darwinChartAreaCmds      = 2001                                        // 1000-pt linear area: 1000 top + 1000 baseline + Close
)

type chartScanPathCounts struct {
	boundsLines uint64
	boundsAreas uint64
	keyLines    uint64
	keyAreas    uint64
}

func computeChartScanBaseline(c chartScanPathCounts) uint64 {
	return (c.boundsLines+c.keyLines)*darwinChartLineCmds +
		(c.boundsAreas+c.keyAreas)*darwinChartAreaCmds
}

func TestDarwinChartScrollIndependentScanBaseline(t *testing.T) {
	const fullHalf = uint64(darwinChartCount * darwinChartSeriesPerPlot) // 27 lines + 27 areas per step
	// 1. Pure weighting assertions for identical kTotal=48 under different skipped subsets vs full 54.
	onlyLinesSkipped := computeChartScanBaseline(chartScanPathCounts{
		boundsLines: fullHalf,
		boundsAreas: fullHalf,
		keyLines:    fullHalf - 6, // 21 lines reached Key (6 lines culled)
		keyAreas:    fullHalf,     // 27 areas reached Key
	})
	if want := uint64((27+21)*darwinChartLineCmds + (27+27)*darwinChartAreaCmds); onlyLinesSkipped != want {
		t.Fatalf("only-lines-skipped baseline = %d, want %d", onlyLinesSkipped, want)
	}

	onlyAreasSkipped := computeChartScanBaseline(chartScanPathCounts{
		boundsLines: fullHalf,
		boundsAreas: fullHalf,
		keyLines:    fullHalf,     // 27 lines reached Key
		keyAreas:    fullHalf - 6, // 21 areas reached Key (6 areas culled)
	})
	if want := uint64((27+27)*darwinChartLineCmds + (27+21)*darwinChartAreaCmds); onlyAreasSkipped != want {
		t.Fatalf("only-areas-skipped baseline = %d, want %d", onlyAreasSkipped, want)
	}
	if diff := onlyLinesSkipped - onlyAreasSkipped; diff != 6*(darwinChartAreaCmds-darwinChartLineCmds) {
		t.Fatalf("line-vs-area skip weight delta = %d, want %d", diff, 6*(darwinChartAreaCmds-darwinChartLineCmds))
	}

	allExecuted := computeChartScanBaseline(chartScanPathCounts{
		boundsLines: fullHalf,
		boundsAreas: fullHalf,
		keyLines:    fullHalf,
		keyAreas:    fullHalf,
	})
	if allExecuted != 162054 {
		t.Fatalf("all-executed 1-step baseline = %d, want 162054", allExecuted)
	}
	tenStepAll := computeChartScanBaseline(chartScanPathCounts{
		boundsLines: fullHalf * 10,
		boundsAreas: fullHalf * 10,
		keyLines:    fullHalf * 10,
		keyAreas:    fullHalf * 10,
	})
	if tenStepAll != 1620540 {
		t.Fatalf("all-executed 10-step baseline = %d, want 1620540", tenStepAll)
	}

	// 2. Fixture Headless verification across the partial-clip scroll band (70..189):
	// observe actual bounds/key path counts at each offset in the fixed 9-chart layout.
	dash := &darwinDashView{}
	h := ui.NewHeadless(dash, ui.HeadlessOptions{Width: 960, Height: 600, Scale: 2})
	defer h.Close()

	// Replay the phase pre-steps leading into partial_expose_clip (net ~117) and probe up to 188.
	for _, dy := range []float32{2, 10, 2, 20, 2, 0, -10, 21, 70} {
		if err := h.Scroll("scroll", dy); err != nil {
			t.Fatal(err)
		}
	}
	for _, dy := range []float32{6, 6, 6, -6, 6, -6, 4, 4} {
		before := uibridge.WindowDerivedCacheStats(h)
		if err := h.Scroll("scroll", dy); err != nil {
			t.Fatal(err)
		}
		after := uibridge.WindowDerivedCacheStats(h)
		bTotal := (after.BoundsHits - before.BoundsHits) + (after.BoundsMisses - before.BoundsMisses) + (after.BoundsFallbacks - before.BoundsFallbacks)
		kTotal := (after.KeyHits - before.KeyHits) + (after.KeyMisses - before.KeyMisses) + (after.KeyFallbacks - before.KeyFallbacks)
		yCur, _, _, _, _ := dash.scrollSnapshot()
		if bTotal != darwinChartTotalPaths || kTotal != darwinChartTotalPaths {
			t.Fatalf("partial_expose_clip step dy=%v (scrollY=%.2f): expected all %d paths to intersect viewport, got bTotal=%d kTotal=%d",
				dy, yCur, darwinChartTotalPaths, bTotal, kTotal)
		}
	}
	// Verify full-intersection boundary at y<=170 and line-first culling once y>=175.
	for _, tc := range []struct {
		targetY    float32
		wantKTotal uint64
	}{
		{150, darwinChartTotalPaths},
		{165, darwinChartTotalPaths},
		{170, darwinChartTotalPaths},
		{175, darwinChartTotalPaths - 9}, // Row 0 lines culled above viewport while areas reach baseline
		{189, darwinChartTotalPaths - 18},
	} {
		yCur, _, _, _, _ := dash.scrollSnapshot()
		before := uibridge.WindowDerivedCacheStats(h)
		if err := h.Scroll("scroll", tc.targetY-yCur); err != nil {
			t.Fatal(err)
		}
		after := uibridge.WindowDerivedCacheStats(h)
		bTotal := (after.BoundsHits - before.BoundsHits) + (after.BoundsMisses - before.BoundsMisses) + (after.BoundsFallbacks - before.BoundsFallbacks)
		kTotal := (after.KeyHits - before.KeyHits) + (after.KeyMisses - before.KeyMisses) + (after.KeyFallbacks - before.KeyFallbacks)
		if bTotal != darwinChartTotalPaths || kTotal != tc.wantKTotal {
			t.Fatalf("scrollY=%.0f: got bTotal=%d kTotal=%d, want (%d, %d)",
				tc.targetY, bTotal, kTotal, darwinChartTotalPaths, tc.wantKTotal)
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(darwinChartScrollChildEnv) == "1" {
		if err := runDarwinChartScrollChild(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestDarwinChartScrollTrackpadPhases opens a real macOS window (1x on CI
// virtual displays, 2x on Retina hardware) with a 9-chart 1000-point dashboard
// and dispatches AppKit scrollWheel: trackpad events directly to its NSView
// across slow, medium, fast, momentum, partial-clip, and rounded-clip scroll
// scenarios without moving the OS cursor. Set AMBI_REQUIRE_RETINA=1 to require
// a 2x Retina backingScaleFactor.
func TestDarwinChartScrollTrackpadPhases(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run real macOS GUI trackpad scroll verification")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), darwinChartScrollChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("macOS chart scroll child failed: %v", err)
	}
}

type nsPoint struct{ X, Y float64 }
type nsRect struct{ X, Y, W, H float64 }

var (
	cgScrollInitOnce sync.Once
	cgCreateScrollEv func(source uintptr, units uint32, count uint32, w1, w2, w3 int32) uintptr
	cgSetIntField    func(event uintptr, field uint32, value int64)
	cgSetLocation    func(event uintptr, loc nsPoint)
	cgEventCFRelease func(uintptr)
)

func ensureDarwinScrollFuncs() {
	cgScrollInitOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&cgCreateScrollEv, cg, "CGEventCreateScrollWheelEvent2")
		purego.RegisterLibFunc(&cgSetIntField, cg, "CGEventSetIntegerValueField")
		purego.RegisterLibFunc(&cgSetLocation, cg, "CGEventSetLocation")

		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&cgEventCFRelease, cf, "CFRelease")
	})
}

func primaryScreenHeight() float64 {
	screens := objc.ID(objc.GetClass("NSScreen")).Send(objc.RegisterName("screens"))
	if screens == 0 || uint64(screens.Send(objc.RegisterName("count"))) == 0 {
		return 0
	}
	s0 := screens.Send(objc.RegisterName("objectAtIndex:"), uint64(0))
	frame := objc.Send[nsRect](s0, objc.RegisterName("frame"))
	return frame.H
}

func dispatchWindowScrollWheel(nsWin, nsView objc.ID, dyLogical int32, scrollPhase, momentumPhase int64) {
	ensureDarwinScrollFuncs()
	const (
		kCGScrollEventUnitPixel          = 0
		kCGScrollWheelEventIsContinuous  = 88
		kCGScrollWheelEventScrollPhase   = 99
		kCGScrollWheelEventMomentumPhase = 123
	)
	cgEv := cgCreateScrollEv(0, kCGScrollEventUnitPixel, 2, -dyLogical, 0, 0)
	if cgEv == 0 {
		panic("CGEventCreateScrollWheelEvent2 failed")
	}
	cgSetIntField(cgEv, kCGScrollWheelEventIsContinuous, 1)
	if scrollPhase != 0 {
		cgSetIntField(cgEv, kCGScrollWheelEventScrollPhase, scrollPhase)
	}
	if momentumPhase != 0 {
		cgSetIntField(cgEv, kCGScrollWheelEventMomentumPhase, momentumPhase)
	}

	bounds := objc.Send[nsRect](nsView, objc.RegisterName("bounds"))
	winRect := objc.Send[nsRect](nsWin, objc.RegisterName("convertRectToScreen:"), nsRect{X: bounds.W / 2, Y: bounds.H / 2, W: 0, H: 0})
	if h := primaryScreenHeight(); h > 0 {
		cgSetLocation(cgEv, nsPoint{X: winRect.X, Y: h - winRect.Y})
	}
	nsEv := objc.ID(objc.GetClass("NSEvent")).Send(objc.RegisterName("eventWithCGEvent:"), cgEv)
	cgEventCFRelease(cgEv)
	if nsEv == 0 {
		panic("NSEvent eventWithCGEvent: failed")
	}
	nsView.Send(objc.RegisterName("scrollWheel:"), nsEv)
}

func findNSWindowByTitle(title string) (objc.ID, float64) {
	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	windows := nsApp.Send(objc.RegisterName("windows"))
	count := uint64(windows.Send(objc.RegisterName("count")))
	selObjAt := objc.RegisterName("objectAtIndex:")
	selTitle := objc.RegisterName("title")
	selUTF8 := objc.RegisterName("UTF8String")
	selScale := objc.RegisterName("backingScaleFactor")
	for i := range count {
		nw := windows.Send(selObjAt, i)
		if nw == 0 {
			continue
		}
		tObj := nw.Send(selTitle)
		if tObj == 0 {
			continue
		}
		cstr := objc.Send[string](tObj, selUTF8)
		if cstr == title {
			scale := objc.Send[float64](nw, selScale)
			return nw, scale
		}
	}
	return 0, 0
}

type darwinDashView struct {
	ui.ComponentBase
	ui.Observed
	handleMu sync.Mutex
	handle   *ui.Handle
	rounded  ui.Value[bool]

	scrollMu     sync.Mutex
	scrollY      float32
	scrollMaxY   float32
	scrollEvents int
	phaseMinY    float32
	phaseMaxY    float32
	tracking     bool
}

func (v *darwinDashView) beginScrollPhase() (y, maxY float32, events int) {
	v.scrollMu.Lock()
	defer v.scrollMu.Unlock()
	v.phaseMinY = v.scrollY
	v.phaseMaxY = v.scrollY
	v.tracking = true
	return v.scrollY, v.scrollMaxY, v.scrollEvents
}

func (v *darwinDashView) scrollSnapshot() (y, maxY, minY, maxPhaseY float32, events int) {
	v.scrollMu.Lock()
	defer v.scrollMu.Unlock()
	return v.scrollY, v.scrollMaxY, v.phaseMinY, v.phaseMaxY, v.scrollEvents
}

func (v *darwinDashView) Render(cx *ui.Cx) ui.Element {
	v.handleMu.Lock()
	if v.handle == nil {
		v.handle = cx.Handle()
	}
	v.handleMu.Unlock()

	ts := make([]time.Time, 1000)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range ts {
		ts[i] = base.Add(time.Duration(i) * time.Second)
	}
	mkWave := func(phase float64) []float64 {
		out := make([]float64, 1000)
		for i := range out {
			out[i] = 50 + 30*math.Sin(float64(i)/1000*9+phase) + 10*math.Sin(float64(i)*0.37+phase)
		}
		return out
	}

	grid := ui.Div().Column().Gap(8).WidthFull().Shrink(0)
	for r := range 3 {
		row := ui.Div().Row().Gap(8).WidthFull().Shrink(0)
		for c := range 3 {
			idx := r*3 + c
			p := float64(idx) * 0.4
			s := []*chart.Series{
				chart.S("a", mkWave(p)),
				chart.S("b", mkWave(p+1)),
				chart.S("c", mkWave(p+2)),
			}
			var ch *chart.XYChart
			if idx%2 == 0 {
				ch = chart.Area(fmt.Sprintf("c%d", idx), s...).XTime(ts).Gradient()
			} else {
				ch = chart.Area(fmt.Sprintf("c%d", idx), s...).XTime(ts)
			}
			row.Child(ui.Div().Grow(1).MinWidth(0).Child(ch.Height(150)))
		}
		grid.Child(row)
	}

	sc := ui.Div().ID("scroll").Column().Width(920).Height(560).OverflowYScroll().
		OnScroll(func(_ *ui.Cx, info ui.ScrollInfo) {
			v.scrollMu.Lock()
			v.scrollY = info.Y
			v.scrollMaxY = info.MaxY
			v.scrollEvents++
			if v.tracking {
				if info.Y < v.phaseMinY {
					v.phaseMinY = info.Y
				}
				if info.Y > v.phaseMaxY {
					v.phaseMaxY = info.Y
				}
			}
			v.scrollMu.Unlock()
		}).
		Child(ui.Div().Height(56).Shrink(0)).
		Child(grid).
		Child(ui.Div().Height(400).Shrink(0))
	outer := ui.Div().Width(920).Height(560)
	if v.rounded.Get(cx) {
		outer.Radius(20).OverflowHidden()
	}
	return outer.Child(sc)
}

func runDarwinChartScrollChild() error {
	const (
		title           = "ambi-chart-scroll-darwin"
		cgScrollBegan   = 1
		cgScrollChanged = 2
		cgScrollEnded   = 4
		cgMomBegin      = 1
		cgMomContinue   = 2
		cgMomEnd        = 3
	)
	dash := &darwinDashView{}
	var win *ui.Window
	runErrCh := make(chan error, 1)

	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		win = app.OpenWindow(ui.WindowOptions{Title: title, Width: 960, Height: 600}, dash)
		go func() {
			defer func() {
				app.Post(app.Quit)
			}()

			var handle *ui.Handle
			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				dash.handleMu.Lock()
				handle = dash.handle
				dash.handleMu.Unlock()
				if handle != nil && win != nil {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			if handle == nil || win == nil {
				runErrCh <- fmt.Errorf("timed out waiting for window handle")
				return
			}

			waitFrames := func(n int) error {
				for i := range n {
					ch := make(chan struct{})
					handle.OnNextFrame(func(time.Time) { close(ch) })
					select {
					case <-ch:
					case <-time.After(3 * time.Second):
						return fmt.Errorf("waitFrames timed out on frame %d/%d", i+1, n)
					}
				}
				return nil
			}

			if err := waitFrames(3); err != nil {
				runErrCh <- err
				return
			}

			var nsWin, nsView objc.ID
			var backingScale float64
			var contentBounds nsRect
			scaleCh := make(chan struct{})
			app.Post(func() {
				nsWin, backingScale = findNSWindowByTitle(title)
				if nsWin != 0 {
					nsView = nsWin.Send(objc.RegisterName("contentView"))
					if nsView != 0 {
						contentBounds = objc.Send[nsRect](nsView, objc.RegisterName("bounds"))
					}
				}
				close(scaleCh)
			})
			select {
			case <-scaleCh:
			case <-time.After(3 * time.Second):
				runErrCh <- fmt.Errorf("timed out inspecting NSWindow")
				return
			}
			if nsWin == 0 || nsView == 0 {
				runErrCh <- fmt.Errorf("failed to find NSWindow %q", title)
				return
			}
			fmt.Printf("darwin-gui: NSWindow backingScaleFactor=%.2f content=%.0fx%.0f\n", backingScale, contentBounds.W, contentBounds.H)
			if contentBounds.H < 560 {
				runErrCh <- fmt.Errorf("NSWindow content height %.0f too small to expose all 9 charts cleanly (need >= 560)", contentBounds.H)
				return
			}
			if backingScale < 1 || math.Trunc(backingScale) != backingScale {
				runErrCh <- fmt.Errorf("expected integer NSWindow backingScaleFactor >= 1, got %.2f", backingScale)
				return
			}
			if os.Getenv("AMBI_REQUIRE_RETINA") == "1" && backingScale != 2 {
				runErrCh <- fmt.Errorf("expected 2x Retina backingScaleFactor, got %.2f", backingScale)
				return
			}

			type phaseSpec struct {
				name              string
				preStep           int32
				steps             []int32
				momentum          bool
				rounded           bool
				resetDerived      bool
				expectCleanWhole  bool
				expectPartialClip bool
				minSweep          float32
			}
			specs := []phaseSpec{
				{
					name:             "slow_1pt",
					preStep:          2,
					steps:            []int32{1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
					expectCleanWhole: true,
				},
				{
					name:             "medium_2pt",
					preStep:          2,
					steps:            []int32{2, 2, 2, 2, 2, 2, 2, 2, 2, 2},
					expectCleanWhole: true,
				},
				{
					name:             "fast_12pt",
					preStep:          2,
					steps:            []int32{12, -12, 12, -12, 12, -12, 12, -12, 12, -12},
					expectCleanWhole: true,
					minSweep:         10,
				},
				{
					name:             "momentum_decay",
					preStep:          -10,
					steps:            []int32{5, 4, 3, 2, 2, 1, 1, 1, 1, 1},
					momentum:         true,
					expectCleanWhole: true,
				},
				{
					name:              "partial_expose_clip",
					preStep:           70,
					steps:             []int32{6, 6, 6, -6, 6, -6, 4, 4},
					expectPartialClip: true,
					minSweep:          10,
				},
				{
					name:             "rounded_clip_scroll",
					preStep:          -110,
					steps:            []int32{2, 2, 2, 2, 2, 2, 2, 2, 2, 2},
					rounded:          true,
					resetDerived:     true,
					expectCleanWhole: true,
				},
			}

			type phaseResult struct {
				spec          phaseSpec
				total         uint64
				kTotal        uint64
				qualPct       float64
				hitPct        float64
				bHits         uint64
				bMiss         uint64
				bFall         uint64
				kHits         uint64
				kMiss         uint64
				kFall         uint64
				scans         uint64
				baselineScans uint64
				yStart        float32
				yEnd          float32
				minY          float32
				maxY          float32
				maxScrollY    float32
				events        int
				tileRasters   uint64
				gradRasters   uint64
				p95           time.Duration
			}
			results := make([]phaseResult, 0, len(specs))

			for _, sp := range specs {
				yBeforePre, _, _, _, evBeforePre := dash.scrollSnapshot()
				prep := make(chan struct{})
				app.Post(func() {
					dash.rounded.Set(sp.rounded)
					if sp.resetDerived {
						uibridge.WindowResetDerivedCache(win)
					}
					dispatchWindowScrollWheel(nsWin, nsView, sp.preStep, cgScrollBegan, 0)
					dispatchWindowScrollWheel(nsWin, nsView, 0, cgScrollEnded, 0)
					close(prep)
				})
				select {
				case <-prep:
				case <-time.After(3 * time.Second):
					runErrCh <- fmt.Errorf("%s preStep post timed out", sp.name)
					return
				}
				if err := waitFrames(2); err != nil {
					runErrCh <- fmt.Errorf("%s preStep waitFrames: %w", sp.name, err)
					return
				}

				yStart, maxScrollY, evStart := dash.beginScrollPhase()
				if sp.preStep > 0 && yStart <= yBeforePre+0.5 {
					runErrCh <- fmt.Errorf("%s preStep(+%d) did not advance ScrollInfo.Y: before=%.2f start=%.2f", sp.name, sp.preStep, yBeforePre, yStart)
					return
				}
				if sp.preStep < 0 && yStart >= yBeforePre-0.5 {
					runErrCh <- fmt.Errorf("%s preStep(%d) did not move ScrollInfo.Y back: before=%.2f start=%.2f (ev=%d->%d)", sp.name, sp.preStep, yBeforePre, yStart, evBeforePre, evStart)
					return
				}

				var before uibridge.PathDerivedStats
				var beforeCache uibridge.PathCacheStats
				bCh := make(chan struct{})
				app.Post(func() {
					before = uibridge.WindowDerivedCacheStats(win)
					beforeCache = uibridge.WindowPathCacheStats(win)
					close(bCh)
				})
				select {
				case <-bCh:
				case <-time.After(3 * time.Second):
					runErrCh <- fmt.Errorf("%s stats-before timed out", sp.name)
					return
				}
				if sp.resetDerived && (before.ActiveSlots < darwinChartTotalPaths || before.BoundsMisses < darwinChartTotalPaths || before.BoundsFallbacks != 0 || before.KeyFallbacks != 0) {
					runErrCh <- fmt.Errorf("%s expected cold rounded prewarm to populate >=%d slots with 0 fallbacks, got %+v", sp.name, darwinChartTotalPaths, before)
					return
				}

				frameDurs := make([]time.Duration, 0, len(sp.steps))
				var sumSteps int32
				for i, dy := range sp.steps {
					sumSteps += dy
					t0 := time.Now()
					doneStep := make(chan struct{})
					var sPhase, mPhase int64 = cgScrollChanged, 0
					if i == 0 {
						sPhase = cgScrollBegan
					}
					if sp.momentum {
						sPhase = 0
						mPhase = cgMomContinue
						if i == 0 {
							mPhase = cgMomBegin
						}
					}
					app.Post(func() {
						dispatchWindowScrollWheel(nsWin, nsView, dy, sPhase, mPhase)
						handle.OnNextFrame(func(time.Time) {
							handle.OnNextFrame(func(time.Time) {
								close(doneStep)
							})
						})
					})
					select {
					case <-doneStep:
					case <-time.After(5 * time.Second):
						runErrCh <- fmt.Errorf("%s step %d (dy=%d) timed out waiting for frame", sp.name, i, dy)
						return
					}
					frameDurs = append(frameDurs, time.Since(t0))
				}

				endCh := make(chan struct{})
				app.Post(func() {
					if sp.momentum {
						dispatchWindowScrollWheel(nsWin, nsView, 0, 0, cgMomEnd)
					} else {
						dispatchWindowScrollWheel(nsWin, nsView, 0, cgScrollEnded, 0)
					}
					close(endCh)
				})
				select {
				case <-endCh:
				case <-time.After(3 * time.Second):
					runErrCh <- fmt.Errorf("%s end gesture timed out", sp.name)
					return
				}
				if err := waitFrames(1); err != nil {
					runErrCh <- fmt.Errorf("%s post-end waitFrames: %w", sp.name, err)
					return
				}

				yEnd, _, minY, maxY, evEnd := dash.scrollSnapshot()
				scrollEvDelta := evEnd - evStart
				if scrollEvDelta < len(sp.steps) {
					runErrCh <- fmt.Errorf("%s missed OnScroll deliveries: got=%d want>=%d (y=%.2f->%.2f maxY=%.2f)",
						sp.name, scrollEvDelta, len(sp.steps), yStart, yEnd, maxScrollY)
					return
				}
				if sumSteps > 0 && yEnd-yStart < float32(sumSteps)*0.5 {
					runErrCh <- fmt.Errorf("%s ScrollInfo.Y advancement too small: y=%.2f->%.2f (sumSteps=%d, maxY=%.2f)",
						sp.name, yStart, yEnd, sumSteps, maxScrollY)
					return
				}
				if sp.minSweep > 0 && maxY-minY < sp.minSweep {
					runErrCh <- fmt.Errorf("%s ScrollInfo.Y sweep too small: range=[%.2f..%.2f] want>=%.2f",
						sp.name, minY, maxY, sp.minSweep)
					return
				}

				var after uibridge.PathDerivedStats
				var afterCache uibridge.PathCacheStats
				aCh := make(chan struct{})
				app.Post(func() {
					after = uibridge.WindowDerivedCacheStats(win)
					afterCache = uibridge.WindowPathCacheStats(win)
					close(aCh)
				})
				select {
				case <-aCh:
				case <-time.After(3 * time.Second):
					runErrCh <- fmt.Errorf("%s stats-after timed out", sp.name)
					return
				}

				bHits := after.BoundsHits - before.BoundsHits
				bMiss := after.BoundsMisses - before.BoundsMisses
				bFall := after.BoundsFallbacks - before.BoundsFallbacks
				kHits := after.KeyHits - before.KeyHits
				kMiss := after.KeyMisses - before.KeyMisses
				kFall := after.KeyFallbacks - before.KeyFallbacks
				scans := after.CommandScans - before.CommandScans
				total := bHits + bMiss + bFall
				kTotal := kHits + kMiss + kFall
				wantTotal := uint64(len(sp.steps) * darwinChartTotalPaths)
				if total != wantTotal {
					runErrCh <- fmt.Errorf("%s expected total=%d bounds evals across %d steps, got %d (y=%.2f->%.2f)",
						sp.name, wantTotal, len(sp.steps), total, yStart, yEnd)
					return
				}
				if kTotal != total {
					runErrCh <- fmt.Errorf("%s expected all %d paths to reach Key/CoverageKey, got kTotal=%d (y=%.2f->%.2f)",
						sp.name, total, kTotal, yStart, yEnd)
					return
				}
				slices.Sort(frameDurs)
				p95 := frameDurs[(95*(len(frameDurs)-1)+50)/100]
				qualPct := float64(bHits+bMiss) / float64(total) * 100
				hitPct := float64(bHits) / float64(total) * 100

				if sp.expectCleanWhole {
					if yEnd >= 56 || maxY >= 56 {
						runErrCh <- fmt.Errorf("%s exceeded full-exposure padding [0,56): yEnd=%.2f maxY=%.2f", sp.name, yEnd, maxY)
						return
					}
					if bHits != total || kHits != total || bMiss != 0 || bFall != 0 || kMiss != 0 || kFall != 0 || scans != 0 {
						runErrCh <- fmt.Errorf("%s expected 100%% clean hits & 0 scans, got bHit=%d kHit=%d bMiss=%d bFb=%d kMiss=%d kFb=%d scans=%d",
							sp.name, bHits, kHits, bMiss, bFall, kMiss, kFall, scans)
						return
					}
				}
				if sp.expectPartialClip {
					if yStart <= 70 || minY <= 70 || maxY >= 170 {
						runErrCh <- fmt.Errorf("%s did not hold ScrollInfo.Y inside full-intersection Row 0 partial clip band (70, 170): start=%.2f range=[%.2f..%.2f]",
							sp.name, yStart, minY, maxY)
						return
					}
					if bHits != total || kHits != total || bMiss != 0 || bFall != 0 || kMiss != 0 || kFall != 0 || scans != 0 {
						runErrCh <- fmt.Errorf("%s partial clip expected 100%% bounds & key hits with 0 misses, 0 fallbacks & 0 scans, got total=%d bHit=%d kHit=%d bMiss=%d bFb=%d kMiss=%d kFb=%d scans=%d",
							sp.name, total, bHits, kHits, bMiss, bFall, kMiss, kFall, scans)
						return
					}
				}
				halfPaths := uint64(len(sp.steps) * darwinChartCount * darwinChartSeriesPerPlot)
				baselineScans := computeChartScanBaseline(chartScanPathCounts{
					boundsLines: halfPaths,
					boundsAreas: halfPaths,
					keyLines:    halfPaths,
					keyAreas:    halfPaths,
				})
				if baselineScans == 0 {
					runErrCh <- fmt.Errorf("%s computed zero baseline scan denominator", sp.name)
					return
				}
				results = append(results, phaseResult{
					spec:          sp,
					total:         total,
					kTotal:        kTotal,
					qualPct:       qualPct,
					hitPct:        hitPct,
					bHits:         bHits,
					bMiss:         bMiss,
					bFall:         bFall,
					kHits:         kHits,
					kMiss:         kMiss,
					kFall:         kFall,
					scans:         scans,
					baselineScans: baselineScans,
					yStart:        yStart,
					yEnd:          yEnd,
					minY:          minY,
					maxY:          maxY,
					maxScrollY:    maxScrollY,
					events:        scrollEvDelta,
					tileRasters:   afterCache.TileRasters - beforeCache.TileRasters,
					gradRasters:   afterCache.GradientRasters - beforeCache.GradientRasters,
					p95:           p95,
				})
			}

			for _, res := range results {
				scanRedPct := (1.0 - float64(res.scans)/float64(res.baselineScans)) * 100.0
				fmt.Printf("darwin-gui phase %-22s scale=%.1f scrollY=%.1f->%.1f[%.1f..%.1f]/%.0f ev=%d total=%d kTotal=%d qual=%.1f%% hit=%.1f%% scanRed=%.1f%% bHit=%d bMiss=%d bFb=%d kHit=%d kMiss=%d kFb=%d scans=%d refScans=%d tileRasters=%d gradRasters=%d p95=%v\n",
					res.spec.name, backingScale, res.yStart, res.yEnd, res.minY, res.maxY, res.maxScrollY, res.events,
					res.total, res.kTotal, res.qualPct, res.hitPct, scanRedPct,
					res.bHits, res.bMiss, res.bFall, res.kHits, res.kMiss, res.kFall, res.scans, res.baselineScans, res.tileRasters, res.gradRasters, res.p95)
				if res.gradRasters != 0 {
					runErrCh <- fmt.Errorf("%s expected 0 CPU gradient image rasters for 2-stop chart areas, got %d", res.spec.name, res.gradRasters)
					return
				}
				if res.spec.expectCleanWhole && scanRedPct < 99.9 {
					runErrCh <- fmt.Errorf("%s expected >=99.9%% scan reduction, got %.2f%%", res.spec.name, scanRedPct)
					return
				}
				if res.spec.expectPartialClip && scanRedPct < 99.9 {
					runErrCh <- fmt.Errorf("%s expected >=99.9%% scan reduction, got %.2f%%", res.spec.name, scanRedPct)
					return
				}
			}
			runErrCh <- nil
		}()
	})
	if err != nil {
		return err
	}
	return <-runErrCh
}
