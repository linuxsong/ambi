package main

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/loads/motion"
	"github.com/linuxsong/ambi/internal/loads/rebuild"
	"github.com/linuxsong/ambi/internal/loads/resize"
	"github.com/linuxsong/ambi/internal/loads/trading"
	"github.com/linuxsong/ambi/ui"
)

// stepper is the window content of a load that moves by itself.
type stepper struct {
	view    ui.View
	step    func(cx *ui.Cx) // one step, on the UI thread
	stop    func()          // ends the motion before the idle tail, on the UI thread; nil if none
	summary func() string
}

// selfDriven describes a load that moves by itself: a step every interval
// (D1176).
type selfDriven struct {
	name          string
	width, height float32
	interval      func(cfg config) time.Duration
	open          func(cfg config, onStart func(*ui.Handle)) stepper
}

var (
	motionLoad = selfDriven{"motion", motion.Width, motion.Height,
		func(config) time.Duration { return motion.StepInterval },
		func(cfg config, onStart func(*ui.Handle)) stepper {
			b := motion.New(motion.Options{Seed: cfg.seed, OnStart: onStart})
			return stepper{b, func(*ui.Cx) { b.Step() }, b.Stop, b.Summary}
		}}
	rebuildLoad = selfDriven{"rebuild", rebuild.Width, rebuild.Height,
		func(config) time.Duration { return rebuild.StepInterval },
		func(cfg config, onStart func(*ui.Handle)) stepper {
			ws := rebuild.New(rebuild.Options{Seed: cfg.seed, Windows: true, OnStart: onStart})
			return stepper{ws, ws.Step, ws.Stop, ws.Summary}
		}}
	resizeLoad = selfDriven{"resize", resize.MinSize.Width, resize.MinSize.Height,
		func(cfg config) time.Duration { return time.Second / time.Duration(cfg.refresh) },
		func(cfg config, onStart func(*ui.Handle)) stepper {
			v := resize.New(resize.Options{Seed: cfg.seed, OnStart: onStart})
			return stepper{v, v.Step, nil, v.Summary}
		}}
	// tradingLoad is the trading workstation at -cells for longrun; the
	// trading load proper has its own feed (runTrading).
	tradingLoad = selfDriven{"trading", 1440, 900,
		func(config) time.Duration { return trading.TickInterval },
		func(cfg config, onStart func(*ui.Handle)) stepper {
			perTick := max(1, (cfg.cells*cfg.refresh+100)/200)
			ws := trading.New(trading.Options{Seed: cfg.seed, StepInterval: trading.TickInterval, OnStart: onStart})
			var cells int64
			return stepper{ws, func(cx *ui.Cx) { cells += int64(ws.Step(cx, perTick).Cells()) }, nil,
				func() string { return fmt.Sprintf("trading: %d cells", cells) }}
		}}
)

// pacer steps a stepper from a goroutine, every interval. A busy UI thread
// gets one update for the ticks that arrived since its last, not a queue.
type pacer struct {
	s       stepper
	arrived atomic.Int64
	done    chan struct{}
	active  bool  // UI thread
	ticks   int64 // UI thread
	updates int64 // UI thread
}

// start starts stepping s every interval through h. It runs on the UI
// thread.
func (p *pacer) start(h *ui.Handle, interval time.Duration) {
	p.done, p.active = make(chan struct{}), true
	update := func(cx *ui.Cx) {
		if !p.active {
			return // an update posted before end
		}
		p.updates++
		for n := p.arrived.Swap(0); n > 0; n-- {
			p.ticks++
			p.s.step(cx)
		}
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.done:
				return
			case <-ticker.C:
				if p.arrived.Add(1) == 1 {
					h.Update(update)
				}
			}
		}
	}()
}

// end stops the stepping and the stepper's motion. It runs on the UI
// thread and reports whether the pacer was running.
func (p *pacer) end() bool {
	if !p.active {
		return false
	}
	p.active = false
	close(p.done)
	if p.s.stop != nil {
		p.s.stop()
	}
	return true
}

// paced returns the load that shows sd in a window and steps it for
// -duration; its measured interval starts with the first step. It then
// ends the motion for the idle tail.
func paced(sd selfDriven) load {
	return func(app *ui.App, cfg config) (func() string, error) {
		var p pacer
		var timer *time.Timer // UI thread
		finish := func() {
			if p.end() {
				phase(sd.name, "measure-end")
			}
		}
		p.s = sd.open(cfg, func(h *ui.Handle) {
			h.Update(func(*ui.Cx) {
				phase(sd.name, "measure")
				p.start(h, sd.interval(cfg))
				if cfg.duration > 0 {
					timer = time.AfterFunc(cfg.duration, func() {
						h.Update(func(*ui.Cx) {
							finish()
							phase(sd.name, "idle")
							timer = time.AfterFunc(idleTail, func() { app.Post(app.Quit) })
						})
					})
				}
			})
		})
		app.OpenWindow(ui.WindowOptions{Title: "Ambi load: " + sd.name, Width: sd.width, Height: sd.height}, p.s.view)
		return func() string {
			if timer != nil {
				timer.Stop()
			}
			finish()
			return fmt.Sprintf("%s; %d ticks in %d updates", p.s.summary(), p.ticks, p.updates)
		}, nil
	}
}

// longrunLoads are the loads longrun cycles through, one longrunCycle
// each, and longrunCycle is how long it shows each (D1177).
var longrunLoads = []selfDriven{tradingLoad, motionLoad, rebuildLoad, resizeLoad}

const longrunCycle = time.Minute

// runLongrun shows the self-driven loads in turn for -duration, each in a
// new window for longrunCycle with a new seed, closing the previous
// window: the measured interval is the whole run, for the memory item.
// It prints a "cycle" phase with the load's name at each switch.
func runLongrun(app *ui.App, cfg config) (func() string, error) {
	var (
		p      *pacer
		win    *ui.Window
		cycles int
		shown  []string
		timers [2]*time.Timer // the cycle and the duration timer, UI thread
		ended  bool
	)
	var next func()
	next = func() {
		if ended {
			return // a cycle timer that fired as the run ended
		}
		if p != nil {
			p.end()
		}
		sd := longrunLoads[cycles%len(longrunLoads)]
		c := cfg
		c.seed = cfg.seed + uint64(cycles)
		cycles++
		shown = append(shown, sd.name)
		np := &pacer{}
		first := p == nil
		np.s = sd.open(c, func(h *ui.Handle) {
			h.Update(func(*ui.Cx) {
				if ended || np != p {
					return
				}
				if first {
					phase("longrun", "measure")
				}
				fmt.Printf("longrun: phase=cycle at=%s load=%s\n", time.Now().Format(time.RFC3339Nano), sd.name)
				np.start(h, sd.interval(c))
				timers[0] = time.AfterFunc(longrunCycle, func() { app.Post(next) })
				if first && cfg.duration > 0 {
					timers[1] = time.AfterFunc(cfg.duration, func() {
						app.Post(func() {
							ended = true
							timers[0].Stop()
							p.end()
							phase("longrun", "measure-end")
							phase("longrun", "idle")
							time.AfterFunc(idleTail, func() { app.Post(app.Quit) })
						})
					})
				}
			})
		})
		p = np
		prev := win
		win = app.OpenWindow(ui.WindowOptions{
			Title: "Ambi load: longrun (" + sd.name + ")", Width: sd.width, Height: sd.height,
		}, np.s.view)
		prev.Close()
	}
	next()
	return func() string {
		for _, t := range timers {
			if t != nil {
				t.Stop()
			}
		}
		if !ended && p.end() {
			phase("longrun", "measure-end")
		}
		return fmt.Sprintf("longrun: %d cycles (%s)", cycles, strings.Join(shown, ", "))
	}, nil
}
