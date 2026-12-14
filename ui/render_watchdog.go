package ui

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const defaultWatchdogThreshold = time.Second

type watchdogReport struct {
	Window      string
	Driver      string
	PresentMode string
	Call        string
	Elapsed     time.Duration
}

// renderWatchdog monitors blocking GPU driver calls across the single threaded
// renderer using one lazily allocated, reused timer.
type renderWatchdog struct {
	watch     gpu.RenderWatch
	threshold time.Duration

	busyFast     atomic.Bool
	timerCreates atomic.Int32

	mu              sync.Mutex
	timer           *time.Timer
	busy            bool
	lastReportedSeq uint64
	windowID        string
	driver          string
	presentMode     string
	onReport        func(watchdogReport)
}

func newRenderWatchdog() renderWatchdog {
	return renderWatchdog{threshold: defaultWatchdogThreshold}
}

func (w *renderWatchdog) thresholdOrDefault() time.Duration {
	if w.threshold <= 0 {
		return defaultWatchdogThreshold
	}
	return w.threshold
}

func (w *renderWatchdog) setTarget(windowID, driver, presentMode string) {
	w.mu.Lock()
	w.windowID = windowID
	w.driver = driver
	w.presentMode = presentMode
	w.mu.Unlock()
}

func (w *renderWatchdog) markBusy() {
	if w.busyFast.Load() {
		return
	}
	w.mu.Lock()
	if !w.busy {
		w.busy = true
		w.busyFast.Store(true)
		th := w.thresholdOrDefault()
		if w.timer == nil {
			w.timer = time.AfterFunc(th, w.check)
			w.timerCreates.Add(1)
		} else {
			w.timer.Reset(th)
		}
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) markIdle() {
	if !w.busyFast.Load() {
		return
	}
	w.mu.Lock()
	if w.busy {
		w.busy = false
		w.busyFast.Store(false)
		if w.timer != nil {
			w.timer.Stop()
		}
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) stop() {
	w.mu.Lock()
	w.busy = false
	w.busyFast.Store(false)
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) check() {
	if idleProbeEnabled {
		idleProbeRecordTimerWakeup()
	}
	w.mu.Lock()
	if !w.busy {
		w.mu.Unlock()
		return
	}
	stage, elapsed, seq := w.watch.Snapshot()
	th := w.thresholdOrDefault()
	var (
		hasReport bool
		rep       watchdogReport
		fn        func(watchdogReport)
	)
	if stage != gpu.CallIdle && elapsed >= th && seq != w.lastReportedSeq {
		w.lastReportedSeq = seq
		hasReport = true
		rep = watchdogReport{
			Window:      w.windowID,
			Driver:      w.driver,
			PresentMode: w.presentMode,
			Call:        stage.String(),
			Elapsed:     elapsed,
		}
		fn = w.onReport
	}
	next := th
	if stage != gpu.CallIdle && elapsed < th {
		next = max(th-elapsed, th/4)
	}
	if w.timer != nil {
		w.timer.Reset(next)
	}
	w.mu.Unlock()

	if !hasReport {
		return
	}
	if fn != nil {
		fn(rep)
		return
	}
	slog.Warn("ambi render watchdog: GPU call blocked",
		"window", rep.Window,
		"driver", rep.Driver,
		"presentMode", rep.PresentMode,
		"call", rep.Call,
		"elapsed", rep.Elapsed)
}

func formatAdapterDriver(info webgpu.AdapterInfo) string {
	var backend string
	switch info.Backend {
	case webgpu.BackendD3D12:
		backend = "D3D12"
	case webgpu.BackendMetal:
		backend = "Metal"
	case webgpu.BackendVulkan:
		backend = "Vulkan"
	}
	switch {
	case info.Name != "" && backend != "":
		return info.Name + " (" + backend + ")"
	case info.Name != "":
		return info.Name
	case backend != "":
		return backend
	default:
		return "unknown"
	}
}
