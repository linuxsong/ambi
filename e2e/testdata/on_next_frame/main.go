// Command on_next_frame exercises Handle.OnNextFrame in a real native window
// across single-shot wakeup, continuous renewal, no-commit Wayland pacing,
// Canvas Value repaint, and post-stop idle recovery.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

const queryTimeout = 3 * time.Second

type report struct {
	OK                   bool                       `json:"ok"`
	Attention            bool                       `json:"attention,omitempty"`
	Stage                string                     `json:"stage,omitempty"`
	Error                string                     `json:"error,omitempty"`
	SingleDelta          uibridge.IdleProbeDelta    `json:"single_delta"`
	SinglePaintsDelta    int64                      `json:"single_paints_delta"`
	NoCommitCount        int64                      `json:"no_commit_count,omitempty"`
	NoCommitWallMS       float64                    `json:"no_commit_wall_ms,omitempty"`
	NoCommitCPUMS        float64                    `json:"no_commit_cpu_ms,omitempty"`
	NoCommitCPUAvailable bool                       `json:"no_commit_cpu_available,omitempty"`
	NoCommitDelta        uibridge.IdleProbeDelta    `json:"no_commit_delta,omitempty"`
	NoCommitPaintsDelta  int64                      `json:"no_commit_paints_delta,omitempty"`
	ChainTicks           int                        `json:"chain_ticks"`
	ChainPaintsDelta     int64                      `json:"chain_paints_delta"`
	ChainWidthAtTick7    uint32                     `json:"chain_width_at_tick7"`
	ChainLastWidth       uint32                     `json:"chain_last_width"`
	ChainDelta           uibridge.IdleProbeDelta    `json:"chain_delta"`
	IdleDelta            uibridge.IdleProbeDelta    `json:"idle_delta"`
	IdlePaintsDelta      int64                      `json:"idle_paints_delta"`
	FinalState           uibridge.IdleProbeAppState `json:"final_state"`
}

type testView struct {
	onRender func(*ui.Cx) ui.Element
}

func (v *testView) Render(cx *ui.Cx) ui.Element {
	return v.onRender(cx)
}

func main() {
	os.Exit(run())
}

func run() int {
	executor := flag.String("executor", "inline", "render executor: inline or threaded")
	nocommitDur := flag.Duration("nocommit-duration", 0, "duration of continuous no-commit OnNextFrame loop")
	idleDur := flag.Duration("idle-duration", 400*time.Millisecond, "quiet idle window after stopping renewal")
	settleTimeout := flag.Duration("settle-timeout", 10*time.Second, "max time to settle initial or post-phase state")
	flag.Parse()

	emit := func(r report, code int) int {
		b, _ := json.Marshal(r)
		fmt.Println(string(b))
		return code
	}

	if *executor != "inline" && *executor != "threaded" {
		return emit(report{Stage: "config", Error: fmt.Sprintf("invalid -executor %q", *executor)}, 1)
	}
	if !uibridge.IdleProbeAvailable() {
		return emit(report{Attention: true, Stage: "init", Error: "idle probe unavailable (build with -tags ambi_metrics)"}, 2)
	}

	renderThread := "0"
	if *executor == "threaded" {
		renderThread = "1"
	}
	_ = os.Setenv("AMBI_RENDER_THREAD", renderThread)
	_ = os.Setenv("AMBI_GPU_ERROR_DIALOG", "0")
	_ = os.Unsetenv("AMBI_PROFILE")
	_ = os.Unsetenv("AMBI_AGENT")

	if err := uibridge.IdleProbeSetActive(true); err != nil {
		return emit(report{Stage: "init", Error: fmt.Sprintf("IdleProbeSetActive: %v", err)}, 1)
	}
	defer func() { _ = uibridge.IdleProbeSetActive(false) }()

	firstPresent := make(chan struct{}, 1)
	_ = uibridge.IdleProbeOnFirstPresent(func() {
		select {
		case firstPresent <- struct{}{}:
		default:
		}
	})

	// Warm CPU accounting and OS sleep lookup before timing/allocation measurements.
	_, _, _ = readProcessCPU()
	osSleep(time.Millisecond)

	var (
		errMu          sync.Mutex
		firstEr        error
		canvasVal      ui.Value[float32]
		canvasPaints   atomic.Int64
		lastDrawnWidth atomic.Uint32
		hdl            atomic.Pointer[ui.Handle]
	)
	canvasVal.Set(24)

	startupErr := func() error {
		errMu.Lock()
		defer errMu.Unlock()
		return firstEr
	}

	view := &testView{
		onRender: func(cx *ui.Cx) ui.Element {
			hdl.Store(cx.Handle())
			return ui.Div().ID("root").Width(320).Height(240).
				Child(ui.Canvas(func(p *ui.Painter) {
					canvasPaints.Add(1)
					w := canvasVal.Get(p)
					lastDrawnWidth.Store(uint32(w))
					p.FillRect(0, 0, w, 16, ui.RGB(0x2563eb))
				}).Width(200).Height(24))
		},
	}

	appReady := make(chan *ui.App, 1)
	runDone := make(chan error, 1)
	resultCh := make(chan report, 1)

	go func() {
		r := measure(
			*nocommitDur, *idleDur, *settleTimeout,
			appReady, firstPresent, runDone, startupErr,
			&hdl, &canvasVal, &canvasPaints, &lastDrawnWidth,
		)
		resultCh <- r
	}()

	runErr := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OnError(func(err error) {
			errMu.Lock()
			if firstEr == nil {
				firstEr = err
			}
			errMu.Unlock()
		})
		app.OpenWindow(ui.WindowOptions{Title: "ADR-112 OnNextFrame", Width: 320, Height: 240}, view)
		appReady <- app
	})
	runDone <- runErr

	r := <-resultCh
	if !r.OK {
		if r.Attention {
			return emit(r, 2)
		}
		return emit(r, 1)
	}
	return emit(r, 0)
}

func queryState(app *ui.App, timeout time.Duration) (uibridge.IdleProbeAppState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return uibridge.IdleProbeQueryAppState(ctx, app)
}

func waitSettled(app *ui.App, timeout time.Duration, quiet time.Duration, requireZeroCounters bool) (uibridge.IdleProbeAppState, bool, string, bool) {
	deadline := time.Now().Add(timeout)
	var last uibridge.IdleProbeAppState
	for time.Now().Before(deadline) {
		st, err := queryState(app, min(queryTimeout, time.Until(deadline)))
		if err != nil {
			return last, false, fmt.Sprintf("query app state: %v", err), false
		}
		last = st
		if st.LastError != "" {
			return st, false, st.LastError, false
		}
		if st.Settled && st.VisibleUnoccluded && !st.AnyHidden {
			before, _ := uibridge.IdleProbeSnapshotNow()
			if requireZeroCounters {
				osSleep(quiet)
			} else {
				time.Sleep(quiet)
			}
			after, _ := uibridge.IdleProbeSnapshotNow()
			if requireZeroCounters {
				if after.CountersEqual(before) {
					return last, true, "", false
				}
				d := uibridge.DiffIdleProbeSnapshots(before, after)
				if d.ExternalEvents > 0 {
					continue
				}
			} else {
				d := uibridge.DiffIdleProbeSnapshots(before, after)
				if d.PlatformFrameCallbacks == 0 && d.FrameRequests == 0 && d.ProduceFrames == 0 &&
					d.WSIPresents == 0 && d.TimerWakeups == 0 && d.PostWakeups == 0 {
					return last, true, "", false
				}
				if d.ExternalEvents > 0 {
					continue
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if last.Snapshot.ExternalEvents > 0 || !last.VisibleUnoccluded || last.AnyHidden {
		return last, false, fmt.Sprintf("window did not settle (settled=%v visible=%v hidden=%v ext=%d)",
			last.Settled, last.VisibleUnoccluded, last.AnyHidden, last.Snapshot.ExternalEvents), true
	}
	return last, false, fmt.Sprintf("window did not settle (settled=%v visible=%v err=%q)",
		last.Settled, last.VisibleUnoccluded, last.LastError), false
}

func measure(
	nocommitDur, idleDur, settleTimeout time.Duration,
	appReady <-chan *ui.App,
	firstPresent <-chan struct{},
	runDone <-chan error,
	startupErr func() error,
	hdlPtr *atomic.Pointer[ui.Handle],
	canvasVal *ui.Value[float32],
	canvasPaints *atomic.Int64,
	lastDrawnWidth *atomic.Uint32,
) report {
	earlyExit := func(stage string, err error) report {
		sErr := startupErr()
		msg := fmt.Sprintf("ui.Run exited during %s: runErr=%v startupErr=%v", stage, err, sErr)
		if errors.Is(err, context.Canceled) {
			msg = fmt.Sprintf("canceled during %s: %v", stage, sErr)
		}
		return report{Stage: stage, Error: msg}
	}

	var app *ui.App
	select {
	case app = <-appReady:
	case err := <-runDone:
		return earlyExit("startup", err)
	case <-time.After(settleTimeout):
		return report{Stage: "startup", Error: "ui.Run setup did not complete"}
	}

	quit := func() {
		app.Post(app.Quit)
		select {
		case <-runDone:
		case <-time.After(3 * time.Second):
		}
	}

	select {
	case <-firstPresent:
	case err := <-runDone:
		return earlyExit("first_present", err)
	case <-time.After(settleTimeout):
		quit()
		return report{Attention: true, Stage: "first_present", Error: "first present timed out"}
	}

	st, ok, msg, attn := waitSettled(app, settleTimeout, 80*time.Millisecond, false)
	if !ok {
		quit()
		return report{Attention: attn, Stage: "initial_settle", Error: msg, FinalState: st}
	}
	h := hdlPtr.Load()
	if h == nil {
		quit()
		return report{Stage: "initial_settle", Error: "root Handle was not captured"}
	}

	// Stage 1: single zero-invalidation wakeup.
	beforeSingle, _ := uibridge.IdleProbeSnapshotNow()
	paints0 := canvasPaints.Load()
	singleDone := make(chan time.Time, 1)
	var singleFT time.Time
	cancelSingle := h.OnNextFrame(func(ft time.Time) {
		singleFT = ft
		close(singleDone)
	})
	select {
	case <-singleDone:
	case err := <-runDone:
		return earlyExit("single", err)
	case <-time.After(5 * time.Second):
		cancelSingle()
		quit()
		return report{Stage: "single", Error: "single OnNextFrame timed out"}
	}
	cancelSingle() // idempotent post-run cancel must not panic
	time.Sleep(100 * time.Millisecond)
	afterSingle, _ := uibridge.IdleProbeSnapshotNow()
	singleDelta := uibridge.DiffIdleProbeSnapshots(beforeSingle, afterSingle)
	singlePaintsDelta := canvasPaints.Load() - paints0
	if singleFT.IsZero() {
		quit()
		return report{Stage: "single", Error: "single OnNextFrame received zero frameTime", SingleDelta: singleDelta}
	}

	// Stage 2: optional continuous no-commit loop (Wayland pacing / non-spinning check).
	var (
		ncCount  int64
		ncWallMS float64
		ncCPUMS  float64
		ncCPUOK  bool
		ncDelta  uibridge.IdleProbeDelta
		ncPaints int64
	)
	if nocommitDur > 0 {
		if stNC, okNC, msgNC, attnNC := waitSettled(app, settleTimeout, 60*time.Millisecond, false); !okNC {
			quit()
			return report{Attention: attnNC, Stage: "nocommit_settle", Error: msgNC, FinalState: stNC, SingleDelta: singleDelta}
		}
		fmt.Fprintln(os.Stderr, "AMBI_ON_NEXT_FRAME_NOCOMMIT_BEGIN")
		var (
			ncActive atomic.Bool
			ncTicks  atomic.Int64
			mu       sync.Mutex
			cancelNC func()
			stopped  = make(chan struct{})
			doneOnce sync.Once
		)
		ncActive.Store(true)
		cpuU0, cpuS0, ok0 := readProcessCPU()
		beforeNC, _ := uibridge.IdleProbeSnapshotNow()
		paintsNC0 := canvasPaints.Load()
		startNC := time.Now()

		var ncStep func(time.Time)
		ncStep = func(time.Time) {
			ncTicks.Add(1)
			if !ncActive.Load() {
				doneOnce.Do(func() { close(stopped) })
				return
			}
			mu.Lock()
			active := ncActive.Load()
			var c func()
			if active {
				c = h.OnNextFrame(ncStep)
				cancelNC = c
			}
			mu.Unlock()
			if !active && c != nil {
				c()
				doneOnce.Do(func() { close(stopped) })
			}
		}
		mu.Lock()
		if ncActive.Load() {
			cancelNC = h.OnNextFrame(ncStep)
		}
		mu.Unlock()

		time.Sleep(nocommitDur)
		mu.Lock()
		ncActive.Store(false)
		c := cancelNC
		cancelNC = nil
		mu.Unlock()
		if c != nil {
			c()
		}
		// Freeze active loop metrics before waiting for in-flight tick drain.
		elapsedNC := time.Since(startNC)
		cpuU1, cpuS1, ok1 := readProcessCPU()
		afterNC, _ := uibridge.IdleProbeSnapshotNow()
		ncCount = ncTicks.Load()
		ncWallMS = float64(elapsedNC) / float64(time.Millisecond)
		if ok0 && ok1 {
			ncCPUOK = true
			ncCPUMS = float64((cpuU1-cpuU0)+(cpuS1-cpuS0)) / float64(time.Millisecond)
		}
		ncDelta = uibridge.DiffIdleProbeSnapshots(beforeNC, afterNC)
		ncPaints = canvasPaints.Load() - paintsNC0

		// Drain any in-flight tick silently before marking NOCOMMIT_END for WAYLAND_DEBUG parsing.
		select {
		case <-stopped:
		case <-time.After(150 * time.Millisecond):
		}
		time.Sleep(40 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "AMBI_ON_NEXT_FRAME_NOCOMMIT_END")
	}

	// Stage 3: 10-tick renewal chain + tick 6 Canvas Value mutation -> immediate same-frame paint.
	if st3, ok3, msg3, attn3 := waitSettled(app, settleTimeout, 60*time.Millisecond, false); !ok3 {
		quit()
		return report{Attention: attn3, Stage: "chain_settle", Error: msg3, FinalState: st3, SingleDelta: singleDelta}
	}
	beforeChain, _ := uibridge.IdleProbeSnapshotNow()
	paintsChain0 := canvasPaints.Load()
	var (
		chainTicks      int
		widthAtTick7    uint32
		prevFT          time.Time
		nonMonotonicErr string
		chainDone       = make(chan struct{})
		chainStep       func(time.Time)
	)
	chainStep = func(ft time.Time) {
		if ft.IsZero() && nonMonotonicErr == "" {
			nonMonotonicErr = "zero frameTime in chain"
		}
		if !prevFT.IsZero() && ft.Before(prevFT) && nonMonotonicErr == "" {
			nonMonotonicErr = fmt.Sprintf("non-monotonic frameTime: %v -> %v", prevFT, ft)
		}
		prevFT = ft
		chainTicks++
		if chainTicks == 7 {
			widthAtTick7 = lastDrawnWidth.Load()
		}
		if chainTicks == 6 {
			canvasVal.Set(96)
		}
		if chainTicks < 10 {
			h.OnNextFrame(chainStep)
			return
		}
		close(chainDone)
	}
	cancelChain := h.OnNextFrame(chainStep)
	select {
	case <-chainDone:
	case err := <-runDone:
		return earlyExit("chain", err)
	case <-time.After(5 * time.Second):
		cancelChain()
		quit()
		return report{Stage: "chain", Error: fmt.Sprintf("10-tick chain timed out at tick %d", chainTicks), ChainTicks: chainTicks}
	}
	if nonMonotonicErr != "" {
		quit()
		return report{Stage: "chain", Error: nonMonotonicErr, ChainTicks: chainTicks}
	}

	stChain, okChain, msgChain, attnChain := waitSettled(app, settleTimeout, 100*time.Millisecond, true)
	if !okChain {
		quit()
		return report{Attention: attnChain, Stage: "post_chain_settle", Error: msgChain, FinalState: stChain}
	}
	afterChain := stChain.Snapshot
	chainDelta := uibridge.DiffIdleProbeSnapshots(beforeChain, afterChain)
	chainPaintsDelta := canvasPaints.Load() - paintsChain0
	chainLastW := lastDrawnWidth.Load()

	// Stage 4: post-stop quiet idle verification.
	beforeIdle, _ := uibridge.IdleProbeSnapshotNow()
	paintsIdle0 := canvasPaints.Load()
	osSleep(idleDur)
	afterIdle, _ := uibridge.IdleProbeSnapshotNow()
	idleDelta := uibridge.DiffIdleProbeSnapshots(beforeIdle, afterIdle)
	idlePaintsDelta := canvasPaints.Load() - paintsIdle0

	finalState, _ := queryState(app, queryTimeout)
	quit()

	rep := report{
		OK:                   true,
		SingleDelta:          singleDelta,
		SinglePaintsDelta:    singlePaintsDelta,
		NoCommitCount:        ncCount,
		NoCommitWallMS:       ncWallMS,
		NoCommitCPUMS:        ncCPUMS,
		NoCommitCPUAvailable: ncCPUOK,
		NoCommitDelta:        ncDelta,
		NoCommitPaintsDelta:  ncPaints,
		ChainTicks:           chainTicks,
		ChainPaintsDelta:     chainPaintsDelta,
		ChainWidthAtTick7:    widthAtTick7,
		ChainLastWidth:       chainLastW,
		ChainDelta:           chainDelta,
		IdleDelta:            idleDelta,
		IdlePaintsDelta:      idlePaintsDelta,
		FinalState:           finalState,
	}
	if !idleDelta.NoActivity() || idlePaintsDelta != 0 || idleDelta.RuntimeErrors != 0 {
		rep.OK = false
		rep.Stage = "idle"
		if idleDelta.ExternalEvents > 0 && idleDelta.RuntimeErrors == 0 {
			rep.Attention = true
			rep.Error = fmt.Sprintf("external interference during idle (%s)", idleDelta.ExternalEventNames)
		} else {
			rep.Error = fmt.Sprintf("post-stop idle activity detected: delta=%+v paints=%d", idleDelta, idlePaintsDelta)
		}
	}
	return rep
}
