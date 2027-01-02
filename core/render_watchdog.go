package core

import (
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const defaultWatchdogThreshold = time.Second

type watchdogTimer interface {
	Stop() bool
	Reset(d time.Duration) bool
}

// renderWatchdog monitors blocking driver calls on a single render executor
// using one lazily allocated reusable timer and zero idle wakeups.
// Lock order: L4 (leaf lock; never acquires L1, L2, or L3).
type renderWatchdog struct {
	watch    gpu.RenderWatch
	busyFast atomic.Bool

	mu              sync.Mutex
	timer           watchdogTimer
	timerArmed      bool
	busy            bool
	stopped         bool
	busyGen         uint64
	tickSeq         uint64
	lastReportedSeq uint64
	threshold       time.Duration
	windowID        uint64
	driver          string
	presentMode     string

	afterFunc  func(d time.Duration, fn func()) watchdogTimer
	snapshotFn func() (gpu.CallStage, time.Duration, uint64)
	warnFn     func(stage gpu.CallStage, elapsed time.Duration, windowID uint64, driver, presentMode string)
}

func defaultWatchdogAfterFunc(d time.Duration, fn func()) watchdogTimer {
	return time.AfterFunc(d, fn)
}

func newRenderWatchdog() *renderWatchdog {
	return &renderWatchdog{
		threshold: defaultWatchdogThreshold,
		afterFunc: defaultWatchdogAfterFunc,
	}
}

func (w *renderWatchdog) stallThreshold() time.Duration {
	if w.threshold > 0 {
		return w.threshold
	}
	return defaultWatchdogThreshold
}

func (w *renderWatchdog) setBackendMeta(driver, presentMode string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.driver = driver
	w.presentMode = presentMode
	w.mu.Unlock()
}

func (w *renderWatchdog) markBusy(windowID uint64) {
	if w == nil {
		return
	}
	w.busyFast.Store(true)
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return
	}
	w.busy = true
	w.busyGen++
	w.windowID = windowID
	if w.timerArmed {
		w.mu.Unlock()
		return
	}
	wait := w.stallThreshold()
	if w.timer != nil {
		w.timer.Reset(wait)
		w.timerArmed = true
		w.mu.Unlock()
		return
	}
	gen := w.tickSeq
	after := w.afterFunc
	if after == nil {
		after = defaultWatchdogAfterFunc
	}
	w.mu.Unlock()

	t := after(wait, w.onTick)

	w.mu.Lock()
	if w.stopped || !w.busy || w.timer != nil {
		w.mu.Unlock()
		if t != nil {
			t.Stop()
		}
		return
	}
	w.timer = t
	w.timerArmed = true
	if w.tickSeq != gen && t != nil {
		t.Reset(wait)
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) markIdle() {
	if w == nil {
		return
	}
	w.busyFast.Store(false)
	w.mu.Lock()
	w.busy = false
	w.mu.Unlock()
}

func (w *renderWatchdog) disarmIfIdle() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.busy && w.timerArmed {
		if w.timer != nil {
			w.timer.Stop()
		}
		w.timerArmed = false
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) stop() {
	if w == nil {
		return
	}
	w.busyFast.Store(false)
	w.mu.Lock()
	w.busy = false
	w.timerArmed = false
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.mu.Unlock()
}

func (w *renderWatchdog) isInactiveLocked() bool {
	return w.stopped || !w.busy || !w.busyFast.Load()
}

func (w *renderWatchdog) onTick() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.tickSeq++
	if w.isInactiveLocked() {
		w.timerArmed = false
		w.mu.Unlock()
		return
	}
	gen := w.busyGen
	threshold := w.stallThreshold()
	snapshot := w.snapshotFn
	w.mu.Unlock()

	var stage gpu.CallStage
	var elapsed time.Duration
	var seq uint64
	if snapshot != nil {
		stage, elapsed, seq = snapshot()
	} else {
		stage, elapsed, seq = w.watch.Snapshot()
	}

	w.mu.Lock()
	if w.isInactiveLocked() {
		w.timerArmed = false
		w.mu.Unlock()
		return
	}
	if w.busyGen != gen {
		if w.timer != nil {
			w.timer.Reset(w.stallThreshold())
		} else {
			w.timerArmed = false
		}
		w.mu.Unlock()
		return
	}
	shouldWarn := stage != gpu.CallIdle && elapsed >= threshold && seq != 0 && seq != w.lastReportedSeq
	if shouldWarn {
		w.lastReportedSeq = seq
	}
	windowID := w.windowID
	driver := w.driver
	presentMode := w.presentMode
	warnFn := w.warnFn
	if w.timer != nil {
		nextWait := threshold
		if stage != gpu.CallIdle && elapsed < threshold {
			nextWait = threshold - elapsed
		}
		w.timer.Reset(nextWait)
	} else {
		w.timerArmed = false
	}
	w.mu.Unlock()

	if !shouldWarn {
		return
	}
	if warnFn != nil {
		warnFn(stage, elapsed, windowID, driver, presentMode)
		return
	}
	slog.Warn("core: render thread stalled",
		"stage", stage.String(),
		"elapsed", elapsed,
		"window_id", windowID,
		"driver", driver,
		"present_mode", presentMode,
	)
}

func formatAdapterDriver(info webgpu.AdapterInfo) string {
	var parts [3]string
	n := 0
	if b := info.Backend.String(); b != "" && b != "unknown" {
		parts[n] = b
		n++
	}
	if name := strings.TrimSpace(info.Name); name != "" {
		parts[n] = name
		n++
	}
	if drv := strings.TrimSpace(info.Driver); drv != "" {
		parts[n] = drv
		n++
	}
	if n == 0 {
		return "unknown"
	}
	return strings.Join(parts[:n], " / ")
}
