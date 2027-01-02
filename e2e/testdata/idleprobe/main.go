//go:build ambi_metrics

// Command idleprobe opens one static real window, waits for first presentation
// and steady-state quiescence, and verifies zero frames, framework wakeups, Go
// heap allocations, and GC cycles across the measurement window.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/idleprobe"
)

const (
	exitPass      = 0
	exitFail      = 1
	exitAttention = 2

	settlePoll = 50 * time.Millisecond
	quitGrace  = 3 * time.Second
)

type config struct {
	duration      time.Duration
	settleQuiet   time.Duration
	settleTimeout time.Duration
	fault         string
	jsonOut       bool
}

type report struct {
	Status         string             `json:"status"`
	ExitCode       int                `json:"exit_code"`
	Reason         string             `json:"reason"`
	Detail         string             `json:"detail,omitempty"`
	ExecutorActual string             `json:"executor_actual,omitempty"`
	Fault          string             `json:"fault"`
	Delta          idleprobe.Delta    `json:"delta"`
	FinalState     idleprobe.AppState `json:"final_state"`
}

// allocSink keeps the -fault=alloc 16 B negative-control object on the heap.
var allocSink *[2]uint64

func main() {
	// Purge diagnostic/profile/verification env vars that wake the app or
	// allocate per frame before any core or window state is initialized.
	_ = os.Unsetenv("AMBI_PROFILE")
	_ = os.Unsetenv("AMBI_PRESENT_PROBE")
	_ = os.Unsetenv("AMBI_AGENT")
	_ = os.Unsetenv("AMBI_VERIFY_INCREMENTAL")

	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("idleprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfg config
	fs.DurationVar(&cfg.duration, "duration", 10*time.Second, "idle measurement window")
	fs.DurationVar(&cfg.settleQuiet, "settle-quiet", 300*time.Millisecond, "quiet confirmation duration before measuring")
	fs.DurationVar(&cfg.settleTimeout, "settle-timeout", 15*time.Second, "limit for first present plus settling")
	fs.StringVar(&cfg.fault, "fault", "none", "negative control: none, redraw or alloc")
	fs.BoolVar(&cfg.jsonOut, "json", false, "print report as JSON")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	switch {
	case fs.NArg() != 0:
		return cfg, fmt.Errorf("unexpected arguments %q", fs.Args())
	case cfg.fault != "none" && cfg.fault != "redraw" && cfg.fault != "alloc":
		return cfg, fmt.Errorf("invalid -fault %q (want none, redraw or alloc)", cfg.fault)
	case cfg.duration <= 0 || cfg.settleQuiet <= 0 || cfg.settleTimeout <= 0:
		return cfg, errors.New("durations must be positive")
	}
	return cfg, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitPass
	}
	if err != nil {
		fmt.Fprintf(stderr, "idleprobe: %v\n", err)
		return exitFail
	}
	rep := probe(cfg)
	if cfg.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(rep)
	} else {
		fmt.Fprintf(stdout, "%s exit=%d reason=%s detail=%s\n", rep.Status, rep.ExitCode, rep.Reason, rep.Detail)
	}
	return rep.ExitCode
}

func newReport(cfg config, code int, reason, detail string) report {
	status := "pass"
	switch code {
	case exitFail:
		status = "fail"
	case exitAttention:
		status = "attention"
	}
	return report{
		Status:         status,
		ExitCode:       code,
		Reason:         reason,
		Detail:         detail,
		ExecutorActual: "inline",
		Fault:          cfg.fault,
	}
}

func setReportState(rep *report, st idleprobe.AppState) {
	rep.FinalState = st
	if st.ExecutorMode != "" {
		rep.ExecutorActual = st.ExecutorMode
	}
}

func validateWGPULibEnv() string {
	if !idleprobeUsesWGPU {
		return ""
	}
	if p := os.Getenv("AMBI_WGPU_LIB"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return fmt.Sprintf("AMBI_WGPU_LIB=%q: %v", p, err)
		}
	}
	return ""
}

func probe(cfg config) report {
	if !idleprobe.Available() {
		return newReport(cfg, exitAttention, "env_unavailable", "idleprobe requires -tags ambi_metrics")
	}
	if detail := validateWGPULibEnv(); detail != "" {
		return newReport(cfg, exitFail, "invalid_config", detail)
	}

	idleprobe.SetActive(true)
	defer idleprobe.SetActive(false)

	firstPresentCh := make(chan struct{})
	var firstOnce sync.Once
	idleprobe.OnFirstPresent(func() {
		firstOnce.Do(func() { close(firstPresentCh) })
	})
	defer idleprobe.OnFirstPresent(nil)

	var (
		errMu      sync.Mutex
		startupErr error
	)
	getStartupErr := func() error {
		errMu.Lock()
		defer errMu.Unlock()
		return startupErr
	}

	appReady := make(chan *core.App, 1)
	runDone := make(chan struct{})
	var runErr error
	result := make(chan report, 1)

	go func() {
		result <- measure(cfg, appReady, firstPresentCh, runDone, &runErr, getStartupErr)
	}()

	runErr = core.Run(core.AppOptions{}, func(app *core.App) error {
		app.OnError(func(err error) {
			errMu.Lock()
			if startupErr == nil {
				startupErr = err
			}
			errMu.Unlock()
		})
		root := core.Div().
			Style(core.NewStyle().Width(640).Height(480).Padding(24).Background(core.RGB(0xF6F7F9)).Build()).
			Child(core.Text("ambi idle window probe"))
		if _, err := app.OpenWindow(core.WindowOptions{
			Title:  "ambi idle probe",
			Width:  640,
			Height: 480,
		}, root); err != nil {
			return err
		}
		appReady <- app
		return nil
	})
	close(runDone)

	return <-result
}

func isRunDone(runDone <-chan struct{}) bool {
	select {
	case <-runDone:
		return true
	default:
		return false
	}
}

var (
	quitAppFn          = quitApp
	startupCleanupDone func()
)

func quitApp(app *core.App, runDone <-chan struct{}) {
	if app != nil {
		app.Quit()
	}
	select {
	case <-runDone:
	case <-time.After(quitGrace):
	}
}

func exitedEarlyReport(cfg config, runErr, startupErr error) report {
	detail := "core.Run exited before measurement completed"
	if startupErr != nil {
		detail = fmt.Sprintf("startup error: %v", startupErr)
	} else if runErr != nil {
		detail = fmt.Sprintf("run error: %v", runErr)
	}
	return newReport(cfg, exitFail, "exited_early", detail)
}

func measure(
	cfg config,
	appReady <-chan *core.App,
	firstPresentCh <-chan struct{},
	runDone <-chan struct{},
	runErrPtr *error,
	getStartupErr func() error,
) report {
	settleDeadline := time.Now().Add(cfg.settleTimeout)
	var app *core.App

	// Step 1: Wait for setup to hand over *core.App.
	select {
	case app = <-appReady:
	case <-runDone:
		return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
	case <-time.After(time.Until(settleDeadline)):
		doneHook := startupCleanupDone
		quitFn := quitAppFn
		go func() {
			if doneHook != nil {
				defer doneHook()
			}
			select {
			case lateApp := <-appReady:
				quitFn(lateApp, runDone)
			case <-runDone:
			}
		}()
		return newReport(cfg, exitFail, "startup_timeout", "core.Run setup did not complete")
	}

	// Step 2: Wait for first presentation.
	select {
	case <-firstPresentCh:
	case <-runDone:
		return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
	case <-time.After(max(time.Until(settleDeadline), time.Millisecond)):
		st, _ := idleprobe.QueryAppState()
		quitApp(app, runDone)
		if !st.VisibleUnoccluded || st.Snapshot.ExternalEvents > 0 {
			rep := newReport(cfg, exitAttention, "external_interference",
				fmt.Sprintf("first present timed out while window hidden/occluded or disturbed (visible=%v ext=%d)",
					st.VisibleUnoccluded, st.Snapshot.ExternalEvents))
			setReportState(&rep, st)
			return rep
		}
		detail := "timed out waiting for first presentation"
		if st.LastError != "" {
			detail += ": " + st.LastError
		}
		rep := newReport(cfg, exitFail, "first_present_timeout", detail)
		setReportState(&rep, st)
		return rep
	}

	// Step 3: Poll QueryAppState until settled and visible/unoccluded.
	var lastState idleprobe.AppState
	initialSnap := idleprobe.SnapshotNow()
	for {
		if isRunDone(runDone) {
			return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
		}
		st, err := idleprobe.QueryAppState()
		if err != nil {
			if isRunDone(runDone) {
				return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
			}
			quitApp(app, runDone)
			return newReport(cfg, exitFail, "query_state_failed", err.Error())
		}
		lastState = st
		if st.LastError != "" {
			quitApp(app, runDone)
			rep := newReport(cfg, exitFail, "runtime_error", st.LastError)
			setReportState(&rep, st)
			return rep
		}
		if st.Settled && st.VisibleUnoccluded {
			break
		}
		if !time.Now().Before(settleDeadline) {
			quitApp(app, runDone)
			diff := idleprobe.Diff(initialSnap, st.Snapshot)
			if !st.VisibleUnoccluded || diff.ExternalEvents > 0 {
				rep := newReport(cfg, exitAttention, "external_interference",
					fmt.Sprintf("settle timed out (visible=%v occluded=%v hidden=%v ext=%d:%s)",
						st.VisibleUnoccluded, st.AnyOccluded, st.AnyHidden, diff.ExternalEvents, diff.ExternalEventNames))
				setReportState(&rep, st)
				return rep
			}
			rep := newReport(cfg, exitFail, "settle_timeout",
				fmt.Sprintf("app did not settle before deadline (last_error=%q)", st.LastError))
			setReportState(&rep, st)
			return rep
		}
		time.Sleep(settlePoll)
	}

	// Step 4: Stop calling QueryAppState; confirm quiet counters on this same
	// goroutine to drain any pump tail and warm this P's timer heap (D3540).
	firstBase := idleprobe.SnapshotNow()
	lastCand := firstBase
	for {
		base := idleprobe.SnapshotNow()
		time.Sleep(cfg.settleQuiet)
		if isRunDone(runDone) {
			return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
		}
		cand := idleprobe.SnapshotNow()
		lastCand = cand
		if cand.CountersEqual(base) {
			break
		}
		if !time.Now().Before(settleDeadline) {
			lastDiff := idleprobe.Diff(firstBase, lastCand)
			st, _ := idleprobe.QueryAppState()
			quitApp(app, runDone)
			if lastDiff.ExternalEvents > 0 || !st.VisibleUnoccluded {
				rep := newReport(cfg, exitAttention, "external_interference",
					fmt.Sprintf("quiet settle disturbed (visible=%v ext=%d:%s)",
						st.VisibleUnoccluded, lastDiff.ExternalEvents, lastDiff.ExternalEventNames))
				rep.Delta = lastDiff
				setReportState(&rep, st)
				return rep
			}
			rep := newReport(cfg, exitFail, "settle_timeout",
				fmt.Sprintf("counters did not stabilize before deadline (delta=%+v last_error=%q)", lastDiff, st.LastError))
			rep.Delta = lastDiff
			setReportState(&rep, st)
			return rep
		}
	}

	// Step 5 & 6: Measurement window. Strictly zero QueryAppState or SetActive
	// calls between startSnap and endSnap.
	startSnap := idleprobe.SnapshotNow()
	if cfg.fault == "none" {
		time.Sleep(cfg.duration)
	} else {
		inject := min(200*time.Millisecond, cfg.duration/4)
		time.Sleep(inject)
		if !isRunDone(runDone) {
			if cfg.fault == "alloc" {
				allocSink = new([2]uint64)
				runtime.KeepAlive(allocSink)
			} else if err := idleprobe.TriggerRedraw(); err != nil {
				idleprobe.SetActive(false)
				quitApp(app, runDone)
				return newReport(cfg, exitFail, "fault_injection_failed", err.Error())
			}
			time.Sleep(cfg.duration - inject)
		}
	}
	endSnap := idleprobe.SnapshotNow()
	idleprobe.SetActive(false)

	if isRunDone(runDone) {
		return exitedEarlyReport(cfg, *runErrPtr, getStartupErr())
	}

	delta := idleprobe.Diff(startSnap, endSnap)
	finalState, _ := idleprobe.QueryAppState()
	if finalState.ExecutorMode == "" {
		finalState.ExecutorMode = lastState.ExecutorMode
	}

	// Step 7 & 8: Quit app and wait for core.Run to exit before returning report.
	quitApp(app, runDone)

	var rep report
	switch {
	case delta.RuntimeErrors > 0 || finalState.LastError != "":
		rep = newReport(cfg, exitFail, "runtime_error", finalState.LastError)
	case delta.ExternalEvents > 0:
		rep = newReport(cfg, exitAttention, "external_interference",
			fmt.Sprintf("external events during idle window: %d (%s)", delta.ExternalEvents, delta.ExternalEventNames))
	case !finalState.VisibleUnoccluded:
		rep = newReport(cfg, exitAttention, "window_occluded",
			fmt.Sprintf("window not visible/unoccluded at end (hidden=%v occluded=%v)", finalState.AnyHidden, finalState.AnyOccluded))
	case !delta.NoActivity():
		rep = newReport(cfg, exitFail, "idle_activity_detected",
			fmt.Sprintf("callbacks=%d requests=%d timers=%d posts=%d produce=%d present=%d alloc_bytes=%d mallocs=%d gc=%d",
				delta.PlatformFrameCallbacks, delta.FrameRequests, delta.TimerWakeups, delta.PostWakeups,
				delta.ProduceFrames, delta.WSIPresents, delta.AllocBytes, delta.Mallocs, delta.NumGC))
	default:
		rep = newReport(cfg, exitPass, "ok", "")
	}
	setReportState(&rep, finalState)
	rep.Delta = delta
	return rep
}
