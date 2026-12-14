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

// TestDarwinChartScrollTrackpadPhases opens a real macOS 2x Retina window with
// a 9-chart 1000-point dashboard and dispatches AppKit scrollWheel: trackpad
// events directly to its NSView across slow, medium, fast, momentum, and
// rounded-clip fallback scenarios without moving the OS cursor.
func TestDarwinChartScrollTrackpadPhases(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run real macOS GUI trackpad scroll verification")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), darwinChartScrollChildEnv+"=1")
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatalf("macOS Retina chart scroll child failed: %v", err)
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
	handleMu sync.Mutex
	handle   *ui.Handle
	rounded  ui.Value[bool]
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
			row.Child(ui.Div().Grow(1).MinWidth(0).Child(ch.Height(220)))
		}
		grid.Child(row)
	}

	sc := ui.Div().ID("scroll").Column().Width(1160).Height(800).OverflowYScroll().
		Child(ui.Div().Height(56).Shrink(0)).
		Child(grid).
		Child(ui.Div().Height(260).Shrink(0))
	if v.rounded.Get(cx) {
		return ui.Div().Width(1160).Height(800).Radius(20).OverflowHidden().Child(sc)
	}
	return sc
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
		win = app.OpenWindow(ui.WindowOptions{Title: title, Width: 1200, Height: 840}, dash)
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

			waitFrames := func(n int) {
				for range n {
					ch := make(chan struct{})
					handle.OnNextFrame(func(time.Time) { close(ch) })
					select {
					case <-ch:
					case <-time.After(3 * time.Second):
						return
					}
				}
			}

			waitFrames(3)

			var nsWin, nsView objc.ID
			var backingScale float64
			scaleCh := make(chan struct{})
			app.Post(func() {
				nsWin, backingScale = findNSWindowByTitle(title)
				if nsWin != 0 {
					nsView = nsWin.Send(objc.RegisterName("contentView"))
				}
				close(scaleCh)
			})
			<-scaleCh
			if nsWin == 0 || nsView == 0 {
				runErrCh <- fmt.Errorf("failed to find NSWindow %q", title)
				return
			}
			fmt.Printf("darwin-gui: NSWindow backingScaleFactor=%.2f\n", backingScale)
			if backingScale != 2 {
				runErrCh <- fmt.Errorf("expected 2x Retina backingScaleFactor, got %.2f", backingScale)
				return
			}

			type phaseSpec struct {
				name           string
				preStep        int32
				steps          []int32
				momentum       bool
				rounded        bool
				expectHits     bool
				expectFallback bool
			}
			specs := []phaseSpec{
				{
					name:       "slow_1pt",
					preStep:    10,
					steps:      []int32{1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
					expectHits: true,
				},
				{
					name:       "medium_2pt",
					preStep:    4,
					steps:      []int32{2, 2, 2, 2, 2, 2, 2, 2, 2, 2},
					expectHits: true,
				},
				{
					name:       "fast_12pt",
					preStep:    4,
					steps:      []int32{12, -12, 12, -12, 12, -12, 12, -12, 12, -12},
					expectHits: true,
				},
				{
					name:       "momentum_decay",
					preStep:    2,
					steps:      []int32{8, 5, 3, 2, 2, 1, 1, 1, 1, 1},
					momentum:   true,
					expectHits: true,
				},
				{
					name:       "partial_expose_clip",
					preStep:    90,
					steps:      []int32{6, 6, 6, -6, 6, -6, 4, 4},
					expectHits: true,
				},
				{
					name:           "rounded_clip_fallback",
					preStep:        -130,
					steps:          []int32{2, 2, 2, 2, 2, 2, 2, 2, 2, 2},
					rounded:        true,
					expectHits:     false,
					expectFallback: true,
				},
			}

			type phaseResult struct {
				spec    phaseSpec
				total   uint64
				qualPct float64
				hitPct  float64
				bHits   uint64
				bMiss   uint64
				bFall   uint64
				kHits   uint64
				scans   uint64
				p95     time.Duration
			}
			results := make([]phaseResult, 0, len(specs))
			var refScansPerStep float64

			for _, sp := range specs {
				prep := make(chan struct{})
				app.Post(func() {
					dash.rounded.Set(sp.rounded)
					dispatchWindowScrollWheel(nsWin, nsView, sp.preStep, cgScrollBegan, 0)
					dispatchWindowScrollWheel(nsWin, nsView, 0, cgScrollEnded, 0)
					close(prep)
				})
				<-prep
				waitFrames(2)

				var before uibridge.PathDerivedStats
				bCh := make(chan struct{})
				app.Post(func() {
					before = uibridge.WindowDerivedCacheStats(win)
					close(bCh)
				})
				<-bCh

				frameDurs := make([]time.Duration, 0, len(sp.steps))
				for i, dy := range sp.steps {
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
					<-doneStep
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
				<-endCh
				waitFrames(1)

				var after uibridge.PathDerivedStats
				aCh := make(chan struct{})
				app.Post(func() {
					after = uibridge.WindowDerivedCacheStats(win)
					close(aCh)
				})
				<-aCh

				bHits := after.BoundsHits - before.BoundsHits
				bMiss := after.BoundsMisses - before.BoundsMisses
				bFall := after.BoundsFallbacks - before.BoundsFallbacks
				kHits := after.KeyHits - before.KeyHits
				scans := after.CommandScans - before.CommandScans
				total := bHits + bMiss + bFall
				if total == 0 {
					runErrCh <- fmt.Errorf("%s observed total=0 bounds evaluations at 2x Retina", sp.name)
					return
				}
				slices.Sort(frameDurs)
				p95 := frameDurs[(95*(len(frameDurs)-1)+50)/100]
				qualPct := float64(bHits+bMiss) / float64(total) * 100
				hitPct := float64(bHits) / float64(total) * 100

				if sp.expectHits && (bHits == 0 || kHits == 0) {
					runErrCh <- fmt.Errorf("%s expected hits at 2x Retina, got bHits=%d kHits=%d", sp.name, bHits, kHits)
					return
				}
				if sp.expectFallback && (bFall == 0 || scans == 0) {
					runErrCh <- fmt.Errorf("%s expected fallbacks & scans at 2x Retina, got bFall=%d scans=%d", sp.name, bFall, scans)
					return
				}
				if !sp.expectHits && (bHits != 0 || kHits != 0) {
					runErrCh <- fmt.Errorf("%s expected 0 hits, got bHit=%d kHit=%d", sp.name, bHits, kHits)
					return
				}
				if !sp.expectFallback && (bFall != 0 || bMiss != 0) {
					runErrCh <- fmt.Errorf("%s expected 0 misses/fallbacks in steady integer pan, got bMiss=%d bFall=%d", sp.name, bMiss, bFall)
					return
				}
				if sp.rounded {
					refScansPerStep = float64(scans) / float64(len(sp.steps))
				}
				results = append(results, phaseResult{
					spec:    sp,
					total:   total,
					qualPct: qualPct,
					hitPct:  hitPct,
					bHits:   bHits,
					bMiss:   bMiss,
					bFall:   bFall,
					kHits:   kHits,
					scans:   scans,
					p95:     p95,
				})
			}

			if !(refScansPerStep > 0) {
				runErrCh <- fmt.Errorf("rounded_clip_fallback produced invalid reference command scan rate: %v", refScansPerStep)
				return
			}
			for _, res := range results {
				baselineScans := refScansPerStep * float64(len(res.spec.steps))
				scanRedPct := (1.0 - float64(res.scans)/baselineScans) * 100.0
				fmt.Printf("darwin-gui phase %-22s scale=%.1f total=%d qual=%.1f%% hit=%.1f%% scanRed=%.1f%% bHit=%d bMiss=%d bFb=%d kHit=%d scans=%d refScans=%.0f p95=%v\n",
					res.spec.name, backingScale, res.total, res.qualPct, res.hitPct, scanRedPct,
					res.bHits, res.bMiss, res.bFall, res.kHits, res.scans, baselineScans, res.p95)
			}
			runErrCh <- nil
		}()
	})
	if err != nil {
		return err
	}
	return <-runErrCh
}
