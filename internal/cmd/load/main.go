// Command load shows a representative load in a window and drives it, for
// measuring and profiling the framework on a real display
// (docs/adr/草案-性能测量与剖析.md §4):
//
//	go run ./internal/cmd/load -load trading -cells 150 -duration 30s
//
// With frame metrics, AMBI_PROFILE records the run into a directory:
//
//	go build -tags ambi_metrics -o load ./internal/cmd/load
//	AMBI_PROFILE=prof ./load -load trading -cells 300
//
// The image loads use a seeded corpus with an ADR-045 fixed scroll trace:
//
//	AMBI_PROFILE=prof ./load -load image-hot -duration 30s
//	AMBI_PROFILE=prof-predecoded ./load -load image-hot -image-predecoded -duration 30s
//	AMBI_PROFILE=prof ./load -load image-cold -duration 30m
//	./load -write-image-fixtures /tmp/ambi-image-fixtures
//	AMBI_PROFILE=prof ./load -load image-cold -image-pair png -image-fixtures /tmp/ambi-image-fixtures
//
// Every load prints phase boundaries on stdout for profile-summary and the
// e2e load tests (D1170), one line per boundary:
//
//	<driver>: phase=<name> at=<RFC 3339 time>
//
// measure and measure-end bound the measured interval, idle starts the ten
// seconds of idle time sampled after it, and the runner prints
// "load: phase=done" when the application has quit. Before the quit, the
// runner prints idle-end with the exact allocations of the idle window
// profile-summary judges (idle.go). Loads may print further phases of
// their own (warmup, drain, ...). Run each measurement with its own
// AMBI_PROFILE directory, so a directory holds one run. All loads print what
// they drove when their window closes or the replay completes.
//
// The scrolling, hover, text editing and discrete operation loads
// (scroll-list, scroll-log, hover-tree, focus-form, textedit, discrete;
// D1172-D1175) do not move by themselves: a driver, such as the e2e load
// tests, sends platform input and prints its own phases, then invokes the
// load.finish action over the Agent protocol (AMBI_AGENT). The load prints
// idle and quits after the idle tail. These loads ignore -duration.
//
// The animation, whole-tree rebuild and window resize loads (motion,
// rebuild, resize; D1176) move by themselves for -duration: a step every
// interval from the first frame, then the motion stops for the idle tail.
// idle shows a static window, prints idle once it has rendered and quits
// after the idle tail. longrun (D1177) cycles through trading, motion,
// rebuild and resize for -duration, a minute each in a new window:
//
//	AMBI_PROFILE=prof ./load -load longrun -duration 30m
//
// AMBI_LOAD_CPUPROFILE=1 and AMBI_LOAD_IDLEALLOCS=1 add a CPU profile and
// idle allocation snapshots to the AMBI_PROFILE directory (pprof.go).
package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/loads/discrete"
	"github.com/linuxsong/ambi/internal/loads/hover"
	"github.com/linuxsong/ambi/internal/loads/images"
	"github.com/linuxsong/ambi/internal/loads/rebuild"
	"github.com/linuxsong/ambi/internal/loads/scroll"
	"github.com/linuxsong/ambi/internal/loads/textedit"
	"github.com/linuxsong/ambi/internal/loads/trading"
	"github.com/linuxsong/ambi/ui"
)

// config is the command line shared by the loads.
type config struct {
	cells           int           // cells to change per frame
	refresh         int           // display refresh rate the cell budget is per frame of, in Hz
	duration        time.Duration // 0 runs until the window closes
	seed            uint64
	imagePredecoded bool
	imagePair       string
	imageFixtures   string
	onPhaseError    func(error)
}

// idleTail is the idle time sampled after a load's measured interval.
const idleTail = 10 * time.Second

// phase prints a phase boundary in the format profile-summary and the e2e
// load tests read.
func phase(driver, name string) {
	fmt.Printf("%s: phase=%s at=%s\n", driver, name, time.Now().Format(time.RFC3339Nano))
	if name == "idle" {
		watchIdle()
	}
}

// A load opens its window on app and starts driving it. The returned
// function, called on the UI thread when the application quits, stops the
// driving and returns a summary.
type load func(app *ui.App, cfg config) (stop func() string, err error)

var loads = map[string]load{
	"trading":    runTrading,
	"image-hot":  imageLoad(true),
	"image-cold": imageLoad(false),
	"scroll-list": driven(scroll.Width, scroll.Height,
		func(cfg config) drivenView { return scroll.NewList(cfg.seed) }),
	"scroll-log": driven(scroll.Width, scroll.Height,
		func(cfg config) drivenView { return scroll.NewLog(cfg.seed, scroll.LogLines) }),
	"hover-tree": driven(hover.TreeWidth, hover.TreeHeight,
		func(cfg config) drivenView { return hover.NewTree(cfg.seed) }),
	"focus-form": driven(hover.FormWidth, hover.FormHeight,
		func(config) drivenView { return hover.NewForm() }),
	"textedit": driven(textedit.Width, textedit.Height,
		func(cfg config) drivenView { return textedit.NewDoc(cfg.seed, textedit.Lines) }),
	"discrete": driven(discrete.Width, discrete.Height,
		func(cfg config) drivenView { return discrete.NewPanel(cfg.seed) }),
	"motion":  paced(motionLoad),
	"rebuild": paced(rebuildLoad),
	"resize":  paced(resizeLoad),
	"idle":    runIdle,
	"longrun": runLongrun,
}

func main() {
	var cfg config
	names := strings.Join(slices.Sorted(maps.Keys(loads)), ", ")
	name := flag.String("load", "trading", "the load to run: "+names)
	flag.IntVar(&cfg.cells, "cells", 150, "cells changed per frame, on average")
	flag.IntVar(&cfg.refresh, "refresh", 120, "display refresh rate in Hz, which -cells is per frame of")
	flag.DurationVar(&cfg.duration, "duration", 30*time.Second, "quit after this long; 0 runs until the window closes")
	flag.Uint64Var(&cfg.seed, "seed", 1, "seed of the synthetic data")
	flag.BoolVar(&cfg.imagePredecoded, "image-predecoded", false, "image-hot only: display the same corpus with predecoded images")
	flag.StringVar(&cfg.imagePair, "image-pair", "", "image-cold only: large JPEG paired with png or tiff, alongside a hot list")
	flag.StringVar(&cfg.imageFixtures, "image-fixtures", "", "directory of generated large image fixtures")
	writeFixtures := flag.String("write-image-fixtures", "", "write the seeded large fixtures to this directory and exit")
	flag.Parse()
	run, ok := loads[*name]
	if !ok || flag.NArg() > 0 || cfg.cells <= 0 || cfg.refresh <= 0 || cfg.duration < 0 ||
		(cfg.imagePredecoded && *name != "image-hot") ||
		(cfg.imagePair != "" && (*name != "image-cold" || cfg.imageFixtures == "" || cfg.imagePair != "png" && cfg.imagePair != "tiff")) {
		if !ok {
			fmt.Fprintf(os.Stderr, "load: unknown load %q\n", *name)
		}
		flag.Usage()
		os.Exit(2)
	}
	if *writeFixtures != "" {
		if err := images.WriteLargeFixtures(*writeFixtures, cfg.seed); err != nil {
			fmt.Fprintln(os.Stderr, "load:", err)
			os.Exit(1)
		}
		return
	}
	stopDiagnostics, err := startDiagnostics()
	if err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(1)
	}
	var summary string
	var setupErr, phaseErr error
	cfg.onPhaseError = func(err error) { phaseErr = err }
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		stop, err := run(app, cfg)
		if err != nil {
			setupErr = err
			app.Quit()
			return
		}
		app.OnQuit(func() {
			snapshotQuitAllocs()
			summary = stop()
		})
	})
	stopDiagnostics()
	if code := report(summary, err, setupErr, phaseErr); code != 0 {
		os.Exit(code)
	}
}

func report(summary string, runErr, setupErr, phaseErr error) int {
	if summary != "" {
		fmt.Println(summary)
	}
	phase("load", "done")
	if err := errors.Join(runErr, setupErr, phaseErr); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		return 1
	}
	return 0
}

// drivenView is the window content of a load a driver moves.
type drivenView interface {
	ui.View
	Name() string
	Summary() string
}

// finish ends a driven load: its driver invokes it after its measured
// interval, and the load prints the idle phase and quits after the idle
// tail.
var finish = ui.NewAction("load.finish", ui.Interact)

// driven returns a load that shows a view of the given size and waits for
// its driver to invoke finish.
func driven(width, height float32, view func(config) drivenView) load {
	return func(app *ui.App, cfg config) (func() string, error) {
		v := view(cfg)
		var timer *time.Timer
		app.On(finish.Handle(func(*ui.Cx) error {
			if timer != nil {
				return errors.New("load.finish: the load has already finished")
			}
			phase("load", "idle")
			timer = time.AfterFunc(idleTail, func() { app.Post(app.Quit) })
			return nil
		}))
		app.OpenWindow(ui.WindowOptions{Title: "Ambi load: " + v.Name(), Width: width, Height: height}, v)
		return func() string {
			if timer != nil {
				timer.Stop()
			}
			return v.Summary()
		}, nil
	}
}

func imageLoad(hot bool) load {
	return func(app *ui.App, cfg config) (func() string, error) {
		stop, err := images.Run(app, images.Options{
			Hot: hot, Predecoded: cfg.imagePredecoded, Seed: cfg.seed, Duration: cfg.duration,
			Pair: cfg.imagePair, Fixtures: cfg.imageFixtures, OnIdle: watchIdle,
		})
		if err != nil {
			return nil, err
		}
		return func() string {
			summary, err := stop()
			if err != nil {
				cfg.onPhaseError(err)
			}
			return summary
		}, nil
	}
}

// runIdle shows the rebuild workspace's first page and leaves it: it
// prints idle once the window has rendered and quits after the idle tail.
func runIdle(app *ui.App, cfg config) (func() string, error) {
	var timer *time.Timer
	ws := rebuild.New(rebuild.Options{Seed: cfg.seed, OnStart: func(h *ui.Handle) {
		h.Update(func(*ui.Cx) {
			phase("idle", "idle")
			timer = time.AfterFunc(idleTail, func() { app.Post(app.Quit) })
		})
	}})
	app.OpenWindow(ui.WindowOptions{Title: "Ambi load: idle", Width: rebuild.Width, Height: rebuild.Height}, ws)
	return func() string {
		if timer != nil {
			timer.Stop()
		}
		return "idle: " + ws.Page().String()
	}, nil
}

// runTrading shows the trading workstation and feeds it market data at
// 200 Hz from a goroutine. Each tick is a Step of the workstation's market
// changing cells×refresh/200 cells, so a frame, which batches the ticks
// that arrived since the previous one, changes about -cells cells.
//
// The measured interval starts when the feed does and ends after -duration;
// the feed then stops for the idle tail.
func runTrading(app *ui.App, cfg config) (func() string, error) {
	perTick := max(1, (cfg.cells*cfg.refresh+100)/200)
	tickRate := int(time.Second / trading.TickInterval)
	done := make(chan struct{})
	var start, end time.Time
	measuring := false // UI thread
	var timer *time.Timer
	endMeasure := func() {
		if !measuring {
			return
		}
		measuring = false
		end = time.Now()
		close(done)
		phase("trading", "measure-end")
	}
	// The feed counts the ticks that arrived; an update applies those not
	// applied yet, so a busy UI thread gets one update, not a queue.
	var arrived atomic.Int64
	var ticks, updates, cells int64
	var ws *trading.Workstation
	update := func(cx *ui.Cx) {
		if !measuring {
			return // an update posted before the feed stopped
		}
		updates++
		for n := arrived.Swap(0); n > 0; n-- {
			ticks++
			cells += int64(ws.Step(cx, perTick).Cells())
		}
	}
	feed := func(h *ui.Handle) {
		h.Update(func(*ui.Cx) {
			start = time.Now()
			measuring = true
			phase("trading", "measure")
			if cfg.duration > 0 {
				timer = time.AfterFunc(cfg.duration, func() {
					app.Post(func() {
						endMeasure()
						phase("trading", "idle")
						timer = time.AfterFunc(idleTail, func() { app.Post(app.Quit) })
					})
				})
			}
		})
		ticker := time.NewTicker(trading.TickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if arrived.Add(1) == 1 {
					h.Update(update)
				}
			}
		}
	}
	ws = trading.New(trading.Options{Seed: cfg.seed, StepInterval: trading.TickInterval,
		OnStart: func(h *ui.Handle) { go feed(h) }})
	app.OpenWindow(ui.WindowOptions{Title: "Ambi load: trading", Width: 1440, Height: 900}, ws)
	return func() string {
		if timer != nil {
			timer.Stop()
		}
		endMeasure()
		if start.IsZero() {
			return "trading: quit before the feed started"
		}
		elapsed := end.Sub(start)
		perSecond := float64(cells) / elapsed.Seconds()
		return fmt.Sprintf("trading: %v, %d ticks (%.0f/s, target %d/s) in %d updates, %d cells per tick, "+
			"%.0f cells/s = %.0f per frame at %d Hz",
			elapsed.Round(time.Millisecond), ticks, float64(ticks)/elapsed.Seconds(), tickRate, updates, perTick,
			perSecond, perSecond/float64(cfg.refresh), cfg.refresh)
	}, nil
}
